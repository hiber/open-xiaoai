package main

import (
	"path/filepath"
	"testing"
)

func TestMusicStoreMultiUserAndNetEaseSync(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "music_hub.db")
	store, err := OpenMusicStore(dbPath)
	if err != nil {
		t.Fatalf("OpenMusicStore: %v", err)
	}
	defer store.Close()

	err = store.SyncConfigUsers([]PWAUserConfig{
		{Username: "dad", Password: "p1", DisplayName: "爸爸", VoiceprintID: "vp-dad", VoiceprintName: "爸爸"},
		{Username: "kid", Password: "p2", DisplayName: "宝贝", VoiceprintName: "宝贝"},
	})
	if err != nil {
		t.Fatalf("SyncConfigUsers: %v", err)
	}

	dad, err := store.Authenticate("dad", "p1")
	if err != nil || dad.DisplayName != "爸爸" {
		t.Fatalf("Authenticate dad failed: %v, %+v", err, dad)
	}
	if _, err := store.Authenticate("dad", "wrong"); err == nil {
		t.Fatalf("expected wrong password error")
	}

	vpUser, err := store.ResolveVoiceprintUser("", "宝贝")
	if err != nil || vpUser.Username != "kid" {
		t.Fatalf("ResolveVoiceprintUser failed: %v, %+v", err, vpUser)
	}

	// Favorites isolation
	t1 := HubTrack{Source: "wy", SourceID: "66285", Name: "葡萄成熟时", Singer: "陈奕迅"}
	if _, err := store.AddFavorite(dad.ID, t1); err != nil {
		t.Fatalf("AddFavorite: %v", err)
	}
	dadFavs, _ := store.ListFavorites(dad.ID)
	kidFavs, _ := store.ListFavorites(vpUser.ID)
	if len(dadFavs) != 1 || len(kidFavs) != 0 {
		t.Fatalf("favorites not isolated: dad=%d kid=%d", len(dadFavs), len(kidFavs))
	}

	// NetEase playlist import + idempotent sync
	pl, err := store.UpsertExternalPlaylist(dad.ID, "wy", "3778678", "热歌榜", "", []HubTrack{
		t1,
		{Source: "wy", SourceID: "186016", Name: "晴天", Singer: "周杰伦"},
	})
	if err != nil || pl.TrackCount != 2 {
		t.Fatalf("UpsertExternalPlaylist: %v %+v", err, pl)
	}
	foundPl, tracks, err := store.FindPlaylistByName(dad.ID, "热歌")
	if err != nil || foundPl.ID != pl.ID || len(tracks) != 2 {
		t.Fatalf("FindPlaylistByName: %v %+v len=%d", err, foundPl, len(tracks))
	}
	// Playlists are strictly isolated per user (kid and admin cannot see dad's playlists)
	kidPls, _ := store.ListPlaylists(vpUser.ID)
	if len(kidPls) != 0 {
		t.Fatalf("expected kid to see 0 playlists, got %d", len(kidPls))
	}
	if _, _, err := store.GetPlaylistWithTracks(vpUser.ID, pl.ID); err == nil {
		t.Fatalf("expected kid to be denied access to dad's playlist")
	}

	// History
	if err := store.RecordHistory(dad.ID, "xiaoai", t1); err != nil {
		t.Fatalf("RecordHistory: %v", err)
	}
	hist, err := store.ListHistory(dad.ID, 10)
	if err != nil || len(hist) != 1 || hist[0].Device != "xiaoai" {
		t.Fatalf("ListHistory: %v %+v", err, hist)
	}

	// NetEase account binding per user
	b, err := store.UpsertNetEaseBinding(NetEaseBinding{
		UserID:     dad.ID,
		WYUID:      "12345",
		WYNickname: "老爸的网易云",
		WYCookie:   "MUSIC_U=secret_token",
	})
	if err != nil || b.WYUID != "12345" {
		t.Fatalf("UpsertNetEaseBinding: %v %+v", err, b)
	}
	gotB, err := store.GetNetEaseBinding(dad.ID)
	if err != nil || gotB.WYCookie != "MUSIC_U=secret_token" || gotB.WYNickname != "老爸的网易云" {
		t.Fatalf("GetNetEaseBinding dad: %v %+v", err, gotB)
	}
	if _, err := store.GetNetEaseBinding(vpUser.ID); err == nil {
		t.Fatalf("expected kid user to have no binding")
	}
	if err := store.DeleteNetEaseBinding(dad.ID); err != nil {
		t.Fatalf("DeleteNetEaseBinding: %v", err)
	}
	if _, err := store.GetNetEaseBinding(dad.ID); err == nil {
		t.Fatalf("expected binding deleted")
	}

	// NetEase QR account initialization & subsequent login
	newUser, newBind, isNew, err := store.CreateOrUpdateNetEaseUser("998877", "新成员", "https://example.com/a.jpg", "MUSIC_U=tok1")
	if err != nil || !isNew || newUser.Username != "wy_998877" || newUser.DisplayName != "新成员" || newBind.WYCookie != "MUSIC_U=tok1" {
		t.Fatalf("CreateOrUpdateNetEaseUser first: err=%v isNew=%v u=%+v b=%+v", err, isNew, newUser, newBind)
	}
	// Passwordless account must reject password login
	if _, err := store.Authenticate("wy_998877", ""); err == nil {
		t.Fatalf("expected passwordless user to reject empty password login")
	}
	// Duplicate wy_uid binding to another user must be rejected
	if _, err := store.UpsertNetEaseBinding(NetEaseBinding{
		UserID:     dad.ID,
		WYUID:      "998877",
		WYNickname: "冲突测试",
		WYCookie:   "MUSIC_U=tok_conflict",
	}); err == nil {
		t.Fatalf("expected duplicate wy_uid binding error")
	}
	// Second QR login with same wy_uid refreshes cookie & returns isNew=false
	againUser, againBind, isNew2, err := store.CreateOrUpdateNetEaseUser("998877", "新成员改名", "", "MUSIC_U=tok2")
	if err != nil || isNew2 || againUser.ID != newUser.ID || againBind.WYCookie != "MUSIC_U=tok2" {
		t.Fatalf("CreateOrUpdateNetEaseUser second: err=%v isNew=%v u=%+v b=%+v", err, isNew2, againUser, againBind)
	}
	// Self-service profile & voiceprint update (including Child Mode)
	updated, err := store.UpdateUserProfile(newUser.ID, "妈妈", "妈妈声纹", true)
	if err != nil || updated.DisplayName != "妈妈" || updated.VoiceprintName != "妈妈声纹" || !updated.IsChild {
		t.Fatalf("UpdateUserProfile: err=%v u=%+v", err, updated)
	}
	vpResolved, err := store.ResolveVoiceprintUser("", "妈妈声纹")
	if err != nil || vpResolved.ID != newUser.ID {
		t.Fatalf("ResolveVoiceprintUser for NetEase user: err=%v u=%+v", err, vpResolved)
	}

	// Default admin fallback for non-voiceprint requests & SQLite password change
	fallbackUser, err := store.ResolveVoiceprintUser("", "")
	if err != nil || fallbackUser.Username != "admin" || fallbackUser.Role != "admin" {
		t.Fatalf("expected non-voiceprint fallback to admin, got err=%v u=%+v", err, fallbackUser)
	}
	if err := store.ChangePassword(fallbackUser.ID, "open-xiaoai", "newpass123"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if _, err := store.Authenticate("admin", "newpass123"); err != nil {
		t.Fatalf("Authenticate with new password failed: %v", err)
	}
	// SyncConfigUsers with empty slice must NOT overwrite admin's changed password
	if err := store.SyncConfigUsers(nil); err != nil {
		t.Fatalf("SyncConfigUsers(nil): %v", err)
	}
	if _, err := store.Authenticate("admin", "newpass123"); err != nil {
		t.Fatalf("admin password overwritten by SyncConfigUsers: %v", err)
	}
}

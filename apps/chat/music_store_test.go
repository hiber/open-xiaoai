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
}

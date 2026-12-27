package music

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// BridgeTrack 为 PWA 与 pkg/music 之间共享的统一曲目结构。
type BridgeTrack struct {
	TrackKey   string `json:"track_key"`
	Source     string `json:"source"`
	SourceID   string `json:"source_id,omitempty"`
	Name       string `json:"name"`
	Singer     string `json:"singer"`
	ArtistID   string `json:"artist_id,omitempty"`
	Album      string `json:"album,omitempty"`
	AlbumID    string `json:"album_id,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	PicURL     string `json:"pic_url,omitempty"`
	LocalPath  string `json:"local_path,omitempty"`
}

// SpeakerPlaybackSnapshot 描述当前小爱音箱的播放状态（供 PWA 遥控栏轮询）。
type SpeakerPlaybackSnapshot struct {
	State      string       `json:"state"` // "idle" | "playing" | "paused"
	Current    *BridgeTrack `json:"current,omitempty"`
	QueueCount int          `json:"queue_count"`
}

// HubHooks 允许上层（apps/chat 的多用户 SQLite Hub）挂接语音歌单、收藏与历史回调。
type HubHooks struct {
	LookupPlaylist      func(name string) (playlistName string, tracks []BridgeTrack, ok bool)
	FetchDailyRecommend func() ([]BridgeTrack, error)
	OnTrackPlayed       func(track BridgeTrack)
	AddFavorite         func(track BridgeTrack) error
	ListFavorites       func() ([]BridgeTrack, error)
}

func (m *Module) SetHubHooks(hooks *HubHooks) {
	if m == nil {
		return
	}
	m.hubHooks = hooks
}

// SearchOnlineTracks 使用内嵌 lx-go 搜索多平台在线歌曲（只返回元数据，不预先解析直链）。
func (m *Module) SearchOnlineTracks(ctx context.Context, keyword string, limit int) ([]BridgeTrack, error) {
	if m == nil || m.lx == nil {
		return nil, fmt.Errorf("在线音乐源未启用")
	}
	emb, ok := m.lx.(*EmbeddedLX)
	if !ok || emb == nil || emb.registry == nil {
		return nil, fmt.Errorf("当前未启用内嵌 lx-go 引擎")
	}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 40 {
		limit = 20
	}
	groups, err := searchLXPlatforms(ctx, emb.sources, keyword, emb.searchPlatform(20))
	if err != nil {
		return nil, err
	}
	ranked := rankLXGroups(keyword, groups)
	out := make([]BridgeTrack, 0, min(len(ranked), limit))
	seen := make(map[string]struct{}, limit)
	for _, s := range ranked {
		src := stringField(s, "source")
		if src == "" && len(emb.sources) > 0 {
			src = emb.sources[0]
		}
		id := firstNonEmptyStr(stringField(s, "songmid"), stringField(s, "id"), stringField(s, "hash"))
		name := stringField(s, "name")
		singer := stringField(s, "singer")
		if name == "" || id == "" {
			continue
		}
		key := "lx:" + src + ":" + id
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, BridgeTrack{
			TrackKey:   key,
			Source:     src,
			SourceID:   id,
			Name:       name,
			Singer:     singer,
			ArtistID:   stringField(s, "artistId"),
			Album:      stringField(s, "albumName"),
			AlbumID:    firstNonEmptyStr(stringField(s, "albumId"), stringField(s, "albumMid")),
			DurationMs: parseIntervalMs(stringField(s, "interval")),
			PicURL:     stringField(s, "img"),
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ListLocalTracks 返回本地曲库歌曲（keyword 为空时返回前 limit 首）。
func (m *Module) ListLocalTracks(keyword string, limit int) []BridgeTrack {
	if m == nil || m.indexer == nil {
		return nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var songs []IndexedSong
	if strings.TrimSpace(keyword) != "" {
		songs = m.indexer.Search(keyword, limit)
	} else {
		songs = m.indexer.Songs()
		if len(songs) > limit {
			songs = songs[:limit]
		}
	}
	out := make([]BridgeTrack, 0, len(songs))
	for _, s := range songs {
		base := filepath.Base(s.Path)
		title := strings.TrimSuffix(base, filepath.Ext(base))
		out = append(out, BridgeTrack{
			TrackKey:   "local:" + s.Path,
			Source:     "local",
			Name:       title,
			Singer:     strings.TrimSpace(s.ArtistLower),
			Album:      strings.TrimSpace(s.AlbumLower),
			DurationMs: s.DurationMs,
			LocalPath:  s.Path,
		})
	}
	return out
}

// ResolveDirectURL 解析在线歌曲的真实音频直链（供 PWA 302 跳转及小爱懒加载播放）。
func (m *Module) ResolveDirectURL(ctx context.Context, source, sourceID, name, singer string) (string, error) {
	if m == nil || m.lx == nil {
		return "", fmt.Errorf("在线音乐源未启用")
	}
	if emb, ok := m.lx.(*EmbeddedLX); ok && emb != nil && emb.registry != nil && source != "" && sourceID != "" {
		song := lxSongInfo{
			"source":  source,
			"id":      sourceID,
			"songmid": sourceID,
			"name":    name,
			"singer":  singer,
		}
		if source == "kg" {
			song["hash"] = sourceID
		}
		if track, err := emb.resolveSong(ctx, song); err == nil && track != nil && track.URL != "" {
			return track.URL, nil
		}
	}
	// 兜底：按“歌手 歌名”搜索解析
	q := strings.TrimSpace(strings.TrimSpace(singer) + " " + strings.TrimSpace(name))
	if q == "" {
		return "", fmt.Errorf("缺少歌名或歌曲 ID")
	}
	track, err := m.lx.Resolve(ctx, q)
	if err != nil {
		return "", err
	}
	if track == nil || track.URL == "" {
		return "", fmt.Errorf("未获取到有效播放直链")
	}
	return track.URL, nil
}

// IsAllowedLocalPath 检查本地文件是否位于已配置的 music.dirs 白名单内。
func (m *Module) IsAllowedLocalPath(p string) bool {
	if m == nil || strings.TrimSpace(p) == "" {
		return false
	}
	clean := filepath.Clean(p)
	for _, dir := range m.config.Dirs {
		d := filepath.Clean(dir)
		if clean == d || strings.HasPrefix(clean, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// PlayTracksOnSpeaker 将曲目列表（支持本地与在线混合）直接推送到小爱音箱播放。
func (m *Module) PlayTracksOnSpeaker(tracks []BridgeTrack, startIndex int, announce string) error {
	if m == nil || m.player == nil {
		return fmt.Errorf("音乐播放器未就绪")
	}
	if len(tracks) == 0 {
		return fmt.Errorf("播放列表为空")
	}
	if startIndex < 0 || startIndex >= len(tracks) {
		startIndex = 0
	}
	ordered := tracks[startIndex:]
	items := make([]SongItem, 0, len(ordered))
	for _, tr := range ordered {
		t := tr
		if t.Source == "local" && t.LocalPath != "" {
			if m.fileSrv == nil {
				continue
			}
			m.fileSrv.AllowFile(t.LocalPath)
			items = append(items, SongItem{
				Path:       t.LocalPath,
				URL:        m.fileSrv.CreateFileURL(t.LocalPath),
				Title:      t.Name,
				Singer:     t.Singer,
				DurationMs: t.DurationMs,
			})
			continue
		}
		items = append(items, SongItem{
			Path:       t.TrackKey,
			Title:      t.Name,
			Singer:     t.Singer,
			DurationMs: t.DurationMs,
			Resolve: func() (string, error) {
				ctx := m.ctx
				if ctx == nil {
					ctx = context.Background()
				}
				return m.ResolveDirectURL(ctx, t.Source, t.SourceID, t.Name, t.Singer)
			},
		})
	}
	if len(items) == 0 {
		return fmt.Errorf("没有可播放的曲目")
	}

	go func() {
		m.maybeAbortXiaoAI()
		if strings.TrimSpace(announce) != "" {
			_ = m.player.Speak(announce)
		}
		m.player.SetExhaustedHandler(nil)
		m.player.SetQueue(items)
	}()
	return nil
}

// ControlSpeaker 供 PWA 远程控制小爱音箱播放状态。
func (m *Module) ControlSpeaker(action string) error {
	if m == nil || m.player == nil {
		return fmt.Errorf("音乐播放器未就绪")
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "pause":
		m.player.Pause()
		return nil
	case "resume", "play":
		m.player.Resume()
		return nil
	case "next":
		m.maybeAbortXiaoAI()
		m.player.Next()
		return nil
	case "prev", "previous":
		m.maybeAbortXiaoAI()
		m.player.Previous()
		return nil
	case "stop":
		m.player.Stop()
		return nil
	default:
		return fmt.Errorf("不支持的控制指令: %s", action)
	}
}

// SpeakerStatus 返回小爱音箱当前的播放快照。
func (m *Module) SpeakerStatus() SpeakerPlaybackSnapshot {
	if m == nil || m.player == nil {
		return SpeakerPlaybackSnapshot{State: "idle"}
	}
	snap, ok := m.player.Snapshot()
	if !ok {
		return SpeakerPlaybackSnapshot{State: "idle"}
	}
	state := "idle"
	if snap.Paused {
		state = "paused"
	} else if m.IsPlaying() {
		state = "playing"
	}
	res := SpeakerPlaybackSnapshot{
		State:      state,
		QueueCount: len(snap.Remaining),
	}
	if snap.Current.Path != "" || snap.Current.Title != "" {
		res.QueueCount++
		src := "local"
		if snap.Current.IsOnline() {
			src = "lx"
		}
		res.Current = &BridgeTrack{
			TrackKey:   snap.Current.Path,
			Source:     src,
			Name:       snap.Current.DisplayName(),
			Singer:     snap.Current.Singer,
			DurationMs: snap.Current.DurationMs,
		}
	}
	return res
}

// parsePlaylistVoiceQuery 识别 "歌单 xxx" / "我的歌单 xxx" 语音意图。
func parsePlaylistVoiceQuery(keyword string) (string, bool) {
	k := strings.TrimSpace(keyword)
	for _, prefix := range []string{"我的歌单", "歌单"} {
		if strings.HasPrefix(k, prefix) {
			name := strings.TrimSpace(strings.TrimPrefix(k, prefix))
			if name != "" {
				return name, true
			}
		}
	}
	return "", false
}

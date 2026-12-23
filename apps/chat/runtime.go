package main

import (
	"context"
	"strings"
	"sync"

	lxgo "github.com/cxjava/open-xiaoai/pkg/lx-go"
	"github.com/cxjava/open-xiaoai/pkg/music"
)

type ConnectedSpeakerInfo struct {
	Connected  bool   `json:"connected"`
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	RemoteAddr string `json:"remote_addr,omitempty"`
}

func friendlySpeakerModelName(model string) string {
	m := strings.ToUpper(strings.TrimSpace(model))
	switch m {
	case "LX06":
		return "小爱 Pro"
	case "LX04":
		return "小爱触屏"
	case "LX05", "L05B", "L05C":
		return "小爱 Play"
	case "L06A":
		return "小爱音箱"
	case "L09A", "L09B":
		return "小爱 Art"
	case "L15A":
		return "Sound"
	case "L16A":
		return "Sound Pro"
	case "S12", "S12A":
		return "小爱初代"
	default:
		if m != "" {
			return m
		}
		return "小爱音箱"
	}
}

type appRuntime struct {
	mu                 sync.RWMutex
	reloadMu           sync.Mutex
	configPath         string
	config             *AppConfig
	engine             *Engine
	speaker            *Speaker
	musicModule        *music.Module
	requestLogger      *RequestLogger
	musicStore         *MusicStore
	pwaServer          *pwaServer
	lastConnectionHost string
	speakerInfo        ConnectedSpeakerInfo
	speakerQueryName   string
}

func newAppRuntime(configPath string, cfg *AppConfig, speaker *Speaker, engine *Engine) *appRuntime {
	return &appRuntime{
		configPath:    configPath,
		config:        cfg,
		speaker:       speaker,
		engine:        engine,
		requestLogger: NewRequestLogger(cfg.RequestLog),
	}
}

func (a *appRuntime) OnSpeakerConnected(remoteAddr, queryName string) {
	a.mu.Lock()
	a.speakerQueryName = strings.TrimSpace(queryName)
	a.speakerInfo = ConnectedSpeakerInfo{
		Connected:  true,
		RemoteAddr: strings.TrimSpace(remoteAddr),
		Name:       a.resolveSpeakerDisplayNameLocked("", a.speakerQueryName),
	}
	a.mu.Unlock()
}

func (a *appRuntime) UpdateSpeakerModel(model string) {
	model = strings.TrimSpace(model)
	a.mu.Lock()
	if a.speakerInfo.Connected {
		a.speakerInfo.Model = model
		a.speakerInfo.Name = a.resolveSpeakerDisplayNameLocked(model, a.speakerQueryName)
	}
	a.mu.Unlock()
}

func (a *appRuntime) OnSpeakerDisconnected() {
	a.mu.Lock()
	a.speakerInfo.Connected = false
	a.mu.Unlock()
}

func (a *appRuntime) resolveSpeakerDisplayNameLocked(model, queryName string) string {
	if queryName != "" {
		return queryName
	}
	if a.config != nil && strings.TrimSpace(a.config.SpeakerName) != "" {
		return strings.TrimSpace(a.config.SpeakerName)
	}
	return friendlySpeakerModelName(model)
}

func (a *appRuntime) ConnectedSpeaker() ConnectedSpeakerInfo {
	a.mu.RLock()
	defer a.mu.RUnlock()
	info := a.speakerInfo
	info.Name = a.resolveSpeakerDisplayNameLocked(info.Model, a.speakerQueryName)
	return info
}

func (a *appRuntime) RequestLogger() *RequestLogger {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.requestLogger
}

func (a *appRuntime) InitPWA() error {
	cfg := a.Config()
	if !cfg.PWA.IsEnabled() {
		return nil
	}
	store, err := OpenMusicStore(cfg.PWA.ResolvedDBPath())
	if err != nil {
		return err
	}
	if err := store.SyncConfigUsers(cfg.PWA.Users); err != nil {
		_ = store.Close()
		return err
	}
	secret, err := store.GetOrCreateSessionSecret(cfg.PWA.SessionSecret)
	if err != nil {
		_ = store.Close()
		return err
	}
	a.mu.Lock()
	a.musicStore = store
	a.pwaServer = newPWAServer(a, store, secret)
	mod := a.musicModule
	a.mu.Unlock()
	if mod != nil {
		a.attachMusicHubHooks(mod)
	}
	return nil
}

func (a *appRuntime) ClosePWA() {
	a.mu.Lock()
	store := a.musicStore
	a.musicStore = nil
	a.pwaServer = nil
	a.mu.Unlock()
	if store != nil {
		_ = store.Close()
	}
}

func (a *appRuntime) PWAServer() *pwaServer {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.pwaServer
}

func (a *appRuntime) resolveActiveVoiceUser() (*HubUser, bool) {
	a.mu.RLock()
	store := a.musicStore
	logger := a.requestLogger
	a.mu.RUnlock()
	if store == nil {
		return nil, false
	}
	var vpID, vpName string
	if logger != nil {
		vpID, vpName = logger.LatestVoiceprint()
	}
	u, err := store.ResolveVoiceprintUser(vpID, vpName)
	if err != nil {
		return nil, false
	}
	return u, true
}

func (a *appRuntime) attachMusicHubHooks(mod *music.Module) {
	if mod == nil {
		return
	}
	mod.SetHubHooks(&music.HubHooks{
		LookupPlaylist: func(name string) (string, []music.BridgeTrack, bool) {
			u, ok := a.resolveActiveVoiceUser()
			if !ok {
				return "", nil, false
			}
			a.mu.RLock()
			store := a.musicStore
			pwa := a.pwaServer
			a.mu.RUnlock()
			if store == nil {
				return "", nil, false
			}
			if pwa != nil {
				pwa.syncUserWYPlaylists(context.Background(), u.ID, false)
			}
			pl, tracks, err := store.FindPlaylistByName(u.ID, name)
			if err != nil || pl == nil {
				return "", nil, false
			}
			if len(tracks) == 0 && pl.SourceType == "wy" && pl.SourceID != "" {
				cookie := ""
				if b, bErr := store.GetNetEaseBinding(u.ID); bErr == nil && b != nil {
					cookie = b.WYCookie
				}
				if detail, dErr := lxgo.FetchWYPlaylistDetail(context.Background(), pl.SourceID, cookie); dErr == nil {
					tracks = wyTracksToHub(detail.Tracks)
					_, _ = store.UpsertExternalPlaylist(u.ID, "wy", detail.ID, detail.Name, detail.CoverImgURL, tracks)
				}
			}
			if len(tracks) == 0 {
				return "", nil, false
			}
			return pl.Name, hubToBridgeTracks(tracks), true
		},
		FetchDailyRecommend: func() ([]music.BridgeTrack, error) {
			u, ok := a.resolveActiveVoiceUser()
			if !ok {
				return nil, nil
			}
			a.mu.RLock()
			store := a.musicStore
			a.mu.RUnlock()
			if store == nil {
				return nil, nil
			}
			b, err := store.GetNetEaseBinding(u.ID)
			if err != nil || b == nil || b.WYCookie == "" {
				return nil, err
			}
			tracks, err := lxgo.FetchWYDailyRecommend(context.Background(), b.WYCookie)
			if err != nil {
				return nil, err
			}
			return hubToBridgeTracks(wyTracksToHub(tracks)), nil
		},
		AddFavorite: func(tr music.BridgeTrack) error {
			u, ok := a.resolveActiveVoiceUser()
			if !ok {
				return nil
			}
			a.mu.RLock()
			store := a.musicStore
			a.mu.RUnlock()
			if store == nil {
				return nil
			}
			ht := bridgeToHubTracks([]music.BridgeTrack{tr})[0]
			if wyID := extractWYTrackID(ht, ht.TrackKey); wyID != "" {
				if b, bErr := store.GetNetEaseBinding(u.ID); bErr == nil && b != nil && b.WYCookie != "" {
					_ = lxgo.SetWYTrackLike(context.Background(), b.WYCookie, wyID, true)
				}
			}
			_, err := store.AddFavorite(u.ID, ht)
			return err
		},
		ListFavorites: func() ([]music.BridgeTrack, error) {
			u, ok := a.resolveActiveVoiceUser()
			if !ok {
				return nil, nil
			}
			a.mu.RLock()
			store := a.musicStore
			pwa := a.pwaServer
			a.mu.RUnlock()
			if store == nil {
				return nil, nil
			}
			if pwa != nil {
				pwa.syncUserWYFavorites(context.Background(), u.ID, false)
			}
			favs, err := store.ListFavorites(u.ID)
			if err != nil {
				return nil, err
			}
			return hubToBridgeTracks(favs), nil
		},
	})
}

func (a *appRuntime) Config() *AppConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.config
}

func (a *appRuntime) MusicModule() *music.Module {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.musicModule
}

func (a *appRuntime) OnConnectionHost(host string) {
	if host == "" {
		return
	}
	a.mu.Lock()
	a.lastConnectionHost = host
	module := a.musicModule
	a.mu.Unlock()
	if module != nil {
		module.SetBaseURLForConnection(host)
	}
}

func (a *appRuntime) StartInitialMusic(ctx context.Context) error {
	cfg := a.Config()
	if !cfg.Music.Enabled {
		return nil
	}
	module := music.New(&cfg.Music)
	if err := module.Start(ctx); err != nil {
		return err
	}
	a.attachMusicHubHooks(module)
	a.mu.Lock()
	a.musicModule = module
	a.mu.Unlock()
	return nil
}

func (a *appRuntime) StopMusic() {
	a.mu.Lock()
	module := a.musicModule
	a.musicModule = nil
	a.mu.Unlock()
	if module != nil {
		_ = module.Stop()
	}
}

func (a *appRuntime) ApplyConfig(cfg *AppConfig) (adminApplyResult, error) {
	a.reloadMu.Lock()
	defer a.reloadMu.Unlock()

	a.mu.Lock()
	oldConfig := a.config
	oldMusic := a.musicModule
	host := a.lastConnectionHost
	a.musicModule = nil
	a.mu.Unlock()

	if oldMusic != nil {
		_ = oldMusic.Stop()
	}

	var newMusic *music.Module
	if cfg.Music.Enabled {
		newMusic = music.New(&cfg.Music)
		if host != "" {
			newMusic.SetBaseURLForConnection(host)
		}
		if err := newMusic.Start(context.Background()); err != nil {
			rollbackMusic := startMusicBestEffort(oldConfig, host)
			a.mu.Lock()
			a.config = oldConfig
			a.musicModule = rollbackMusic
			a.engine.UpdateConfig(oldConfig)
			a.mu.Unlock()
			return adminApplyResult{MusicReloaded: false, RestartRequired: configRequiresRestart(oldConfig, cfg)}, err
		}
	}

	a.mu.Lock()
	a.config = cfg
	a.musicModule = newMusic
	a.engine.UpdateConfig(cfg)
	if a.requestLogger != nil {
		a.requestLogger.UpdateConfig(cfg.RequestLog)
	}
	store := a.musicStore
	a.mu.Unlock()
	if newMusic != nil {
		a.attachMusicHubHooks(newMusic)
	}
	if store != nil {
		_ = store.SyncConfigUsers(cfg.PWA.Users)
	}

	return adminApplyResult{
		MusicReloaded:   cfg.Music.Enabled,
		MusicStopped:    oldMusic != nil && !cfg.Music.Enabled,
		RestartRequired: configRequiresRestart(oldConfig, cfg),
	}, nil
}

func startMusicBestEffort(cfg *AppConfig, host string) *music.Module {
	if cfg == nil || !cfg.Music.Enabled {
		return nil
	}
	module := music.New(&cfg.Music)
	if host != "" {
		module.SetBaseURLForConnection(host)
	}
	if err := module.Start(context.Background()); err != nil {
		return nil
	}
	return module
}

func configRequiresRestart(oldConfig, newConfig *AppConfig) bool {
	if oldConfig == nil || newConfig == nil {
		return false
	}
	return oldConfig.Server != newConfig.Server ||
		oldConfig.Proxy != newConfig.Proxy ||
		oldConfig.LLM != newConfig.LLM
}

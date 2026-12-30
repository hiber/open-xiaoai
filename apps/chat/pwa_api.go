package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	lxgo "github.com/cxjava/open-xiaoai/pkg/lx-go"
	"github.com/cxjava/open-xiaoai/pkg/music"
	qrcode "github.com/skip2/go-qrcode"
)

//go:embed pwa/*
var pwaFS embed.FS

const (
	pwaSessionCookieName = "xiaoai_hub_session"
	pwaSessionTTL        = 365 * 24 * time.Hour
	discoverCacheTTL     = 10 * time.Minute
	wySyncCacheTTL       = 2 * time.Minute
)

type discoverCacheEntry struct {
	data      any
	expiresAt time.Time
}

type pwaServer struct {
	app           *appRuntime
	store         *MusicStore
	secret        string
	staticHandler http.Handler

	cacheMu       sync.RWMutex
	discoverCache map[string]discoverCacheEntry

	qrRateMu    sync.Mutex
	qrRateTimes []time.Time

	inviteRateMu    sync.Mutex
	inviteRateTimes []time.Time
}

func newPWAServer(app *appRuntime, store *MusicStore, secret string) *pwaServer {
	var staticHandler http.Handler
	if sub, err := fs.Sub(pwaFS, "pwa"); err == nil {
		staticHandler = http.FileServer(http.FS(sub))
	}
	return &pwaServer{
		app:           app,
		store:         store,
		secret:        secret,
		staticHandler: staticHandler,
		discoverCache: make(map[string]discoverCacheEntry),
	}
}

func (p *pwaServer) serveStatic(w http.ResponseWriter, r *http.Request) {
	if p == nil || p.staticHandler == nil {
		http.NotFound(w, r)
		return
	}
	// 防止 CDN（如 Cloudflare 默认 4h 缓存 .js/.css）导致新版 index.html 与旧版 app.js/sw.js 错配
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	p.staticHandler.ServeHTTP(w, r)
}

func (p *pwaServer) registerRoutes(mux *http.ServeMux) {
	// 旧入口 /app 301 重定向到根路径 /
	mux.HandleFunc("/app", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/app/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusMovedPermanently)
	})

	// 认证接口
	mux.HandleFunc("/api/v1/auth/config", p.handleAuthConfig)
	mux.HandleFunc("/api/v1/auth/login", p.handleLogin)
	mux.HandleFunc("/api/v1/auth/invite/verify", p.handleInviteVerify)
	mux.HandleFunc("/api/v1/auth/netease/qr/create", p.handleAuthNetEaseQRCreate)
	mux.HandleFunc("/api/v1/auth/netease/qr/check", p.handleAuthNetEaseQRCheck)
	mux.HandleFunc("/api/v1/auth/netease/cookie", p.handleAuthNetEaseCookie)
	mux.HandleFunc("/api/v1/auth/logout", p.handleLogout)
	mux.HandleFunc("/api/v1/auth/me", p.withAuth(p.handleMe))
	mux.HandleFunc("/api/v1/auth/password", p.withAuth(p.handleChangePassword))

	// 管理员专属成员管理接口
	mux.HandleFunc("/api/v1/admin/users", p.withAdmin(p.handleAdminUsers))
	mux.HandleFunc("/api/v1/admin/users/", p.withAdmin(p.handleAdminUserSub))

	// 发现页（官方榜单 + 精选歌单 + 歌单曲目预览 + 歌手/专辑详情）
	mux.HandleFunc("/api/v1/discover", p.withAuth(p.handleDiscover))
	mux.HandleFunc("/api/v1/discover/playlist/", p.withAuth(p.handleDiscoverPlaylist))
	mux.HandleFunc("/api/v1/artist", p.withAuth(p.handleArtist))
	mux.HandleFunc("/api/v1/album", p.withAuth(p.handleAlbum))

	// 搜索与本地曲库
	mux.HandleFunc("/api/v1/search", p.withAuth(p.handleSearch))
	mux.HandleFunc("/api/v1/search/playlists", p.withAuth(p.handleSearchPlaylists))
	mux.HandleFunc("/api/v1/local", p.withAuth(p.handleLocal))

	// 收藏与历史
	mux.HandleFunc("/api/v1/favorites", p.withAuth(p.handleFavorites))
	mux.HandleFunc("/api/v1/history", p.withAuth(p.handleHistory))

	// 歌单 CRUD 与同步
	mux.HandleFunc("/api/v1/playlists", p.withAuth(p.handlePlaylists))
	mux.HandleFunc("/api/v1/playlists/", p.withAuth(p.handlePlaylistSub))

	// 网易云扫码登录绑定与个性化日推
	mux.HandleFunc("/api/v1/netease/binding", p.withAuth(p.handleNetEaseBinding))
	mux.HandleFunc("/api/v1/netease/qr/create", p.withAuth(p.handleNetEaseQRCreate))
	mux.HandleFunc("/api/v1/netease/qr/check", p.withAuth(p.handleNetEaseQRCheck))
	mux.HandleFunc("/api/v1/netease/my-playlists", p.withAuth(p.handleNetEaseMyPlaylists))
	mux.HandleFunc("/api/v1/netease/daily", p.withAuth(p.handleNetEaseDaily))

	// 网易云歌单/用户导入
	mux.HandleFunc("/api/v1/import/netease/user", p.withAuth(p.handleImportWYUser))
	mux.HandleFunc("/api/v1/import/netease/playlist", p.withAuth(p.handleImportWYPlaylist))

	// 302 直连音频流（在线歌曲直跳 musicUrl，本地文件支持 Range；支持 ?tk= 兼容 iOS 10 CoreMedia 不带 Cookie）
	mux.HandleFunc("/api/v1/stream", p.withStreamAuth(p.handleStream))
	mux.HandleFunc("/api/v1/lyric", p.withAuth(p.handleLyric))

	// 小爱音箱遥控、状态与语音历史
	mux.HandleFunc("/api/v1/speaker/status", p.withAuth(p.handleSpeakerStatus))
	mux.HandleFunc("/api/v1/speaker/history", p.withAuth(p.handleSpeakerHistory))
	mux.HandleFunc("/api/v1/speaker/play", p.withAuth(p.handleSpeakerPlay))
	mux.HandleFunc("/api/v1/speaker/control", p.withAuth(p.handleSpeakerControl))
}

// --- Session Cookie ---

func (p *pwaServer) signToken(userID int64, exp int64) string {
	payload := fmt.Sprintf("%d.%d", userID, exp)
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(payload + "." + sig))
}

func (p *pwaServer) verifyToken(token string) (int64, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, false
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != 3 {
		return 0, false
	}
	uid, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || time.Now().Unix() > exp {
		return 0, false
	}
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return 0, false
	}
	return uid, true
}

func (p *pwaServer) currentUser(r *http.Request) (*HubUser, bool) {
	if c, err := r.Cookie(pwaSessionCookieName); err == nil && c.Value != "" {
		if uid, ok := p.verifyToken(c.Value); ok {
			if u, err := p.store.GetUserByID(uid); err == nil {
				return u, true
			}
		}
	}
	return nil, false
}

func (p *pwaServer) withAuth(next func(http.ResponseWriter, *http.Request, *HubUser)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := p.currentUser(r)
		if !ok {
			writePWAError(w, http.StatusUnauthorized, "请先登录")
			return
		}
		next(w, r, u)
	}
}

func (p *pwaServer) withStreamAuth(next func(http.ResponseWriter, *http.Request, *HubUser)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if u, ok := p.currentUser(r); ok {
			next(w, r, u)
			return
		}
		if tk := strings.TrimSpace(r.URL.Query().Get("tk")); tk != "" {
			if uid, ok := p.verifyToken(tk); ok {
				if u, err := p.store.GetUserByID(uid); err == nil {
					next(w, r, u)
					return
				}
			}
		}
		writePWAError(w, http.StatusUnauthorized, "请先登录")
	}
}

func (p *pwaServer) issueStreamToken(userID int64) string {
	return p.signToken(userID, time.Now().Add(pwaSessionTTL).Unix())
}

func (p *pwaServer) withAdmin(next func(http.ResponseWriter, *http.Request, *HubUser)) http.HandlerFunc {
	return p.withAuth(func(w http.ResponseWriter, r *http.Request, u *HubUser) {
		if u.Role != "admin" {
			writePWAError(w, http.StatusForbidden, "仅管理员可操作")
			return
		}
		next(w, r, u)
	})
}

func (p *pwaServer) setSessionCookie(w http.ResponseWriter, r *http.Request, userID int64) {
	exp := time.Now().Add(pwaSessionTTL).Unix()
	token := p.signToken(userID, exp)
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     pwaSessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(exp, 0),
		MaxAge:   int(pwaSessionTTL.Seconds()),
	})
}

func (p *pwaServer) pwaConfig() PWAConfig {
	if p.app == nil {
		return PWAConfig{}
	}
	return p.app.Config().PWA
}

func (p *pwaServer) allowPublicQRCreate() bool {
	p.qrRateMu.Lock()
	defer p.qrRateMu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	kept := p.qrRateTimes[:0]
	for _, ts := range p.qrRateTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= 30 {
		p.qrRateTimes = kept
		return false
	}
	p.qrRateTimes = append(kept, now)
	return true
}

const inviteGateCookieName = "xiaoai_invite_gate"
const inviteGateTTL = 365 * 24 * time.Hour

func (p *pwaServer) signGate(exp int64) string {
	payload := fmt.Sprintf("gate.%d", exp)
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload + "." + hex.EncodeToString(mac.Sum(nil))))
}

// hasInviteGate 未配置邀请码时恒为 true；否则校验设备邀请码闸门 Cookie。
func (p *pwaServer) hasInviteGate(r *http.Request) bool {
	if !p.pwaConfig().RequiresInviteCode() {
		return true
	}
	c, err := r.Cookie(inviteGateCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return false
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != 3 || parts[0] != "gate" {
		return false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	return hmac.Equal([]byte(parts[2]), []byte(hex.EncodeToString(mac.Sum(nil))))
}

func (p *pwaServer) requireInviteGate(w http.ResponseWriter, r *http.Request) bool {
	if p.hasInviteGate(r) {
		return true
	}
	writePWAError(w, http.StatusForbidden, "请先输入家庭邀请码")
	return false
}

func (p *pwaServer) allowInviteAttempt() bool {
	p.inviteRateMu.Lock()
	defer p.inviteRateMu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	kept := p.inviteRateTimes[:0]
	for _, ts := range p.inviteRateTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= 10 {
		p.inviteRateTimes = kept
		return false
	}
	p.inviteRateTimes = append(kept, now)
	return true
}

func (p *pwaServer) handleInviteVerify(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if !p.allowInviteAttempt() {
		writePWAError(w, http.StatusTooManyRequests, "尝试过于频繁，请稍后再试")
		return
	}
	var req struct {
		Code     string `json:"code"`
		Remember *bool  `json:"remember"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cfg := p.pwaConfig()
	if cfg.RequiresInviteCode() && !cfg.CheckInviteCode(req.Code) {
		writePWAError(w, http.StatusForbidden, "邀请码错误")
		return
	}
	remember := req.Remember == nil || *req.Remember
	ttl := inviteGateTTL
	if !remember {
		ttl = 6 * time.Hour
	}
	exp := time.Now().Add(ttl).Unix()
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     inviteGateCookieName,
		Value:    p.signGate(exp),
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(exp, 0),
		MaxAge:   int(ttl.Seconds()),
	})
	writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *pwaServer) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	cfg := p.pwaConfig()
	writePWAJSON(w, http.StatusOK, map[string]any{
		"netease_login":        true,
		"allow_netease_signup": cfg.IsNetEaseSignupAllowed(),
		"invite_code_required": cfg.RequiresInviteCode(),
		"invite_gate_passed":   p.hasInviteGate(r),
	})
}

func (p *pwaServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	u, err := p.store.Authenticate(req.Username, req.Password)
	if err != nil {
		writePWAError(w, http.StatusUnauthorized, err.Error())
		return
	}
	p.setSessionCookie(w, r, u.ID)
	writePWAJSON(w, http.StatusOK, map[string]any{"user": u, "stream_token": p.issueStreamToken(u.ID)})
}

func (p *pwaServer) handleAuthNetEaseQRCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	if !p.requireInviteGate(w, r) {
		return
	}
	if !p.allowPublicQRCreate() {
		writePWAError(w, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
		return
	}
	p.serveNetEaseQRCreate(w, r)
}

func (p *pwaServer) handleAuthNetEaseQRCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	if !p.requireInviteGate(w, r) {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	// 闸门已通过，视为邀请码正确
	inviteCode := strings.TrimSpace(p.pwaConfig().InviteCode)
	res, err := lxgo.CheckWYQRStatus(r.Context(), key)
	if err != nil {
		log.Printf("⚠️ [pwa/wy-qr] check error: %v", err)
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	if res.Code != 801 {
		log.Printf("🔑 [pwa/wy-qr] key=%.8s code=%d msg=%q cookie_len=%d", key, res.Code, res.Message, len(res.Cookie))
	}
	if res.Code != 803 {
		writePWAJSON(w, http.StatusOK, res)
		return
	}
	if strings.TrimSpace(res.Cookie) == "" {
		log.Printf("❌ [pwa/wy-qr] code=803 but empty cookie")
		writePWAError(w, http.StatusBadGateway, "登录成功但未获取到 Cookie，请重试")
		return
	}
	info, err := lxgo.FetchWYAccountInfo(r.Context(), res.Cookie)
	if err != nil {
		log.Printf("❌ [pwa/wy-qr] FetchWYAccountInfo error: %v", err)
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	cfg := p.pwaConfig()
	if !cfg.IsNetEaseUIDAllowed(info.UID) {
		log.Printf("⛔ [pwa/wy-qr] uid=%s not in whitelist", info.UID)
		writePWAError(w, http.StatusForbidden, "该网易云账号不在家庭白名单中")
		return
	}
	// 先检查是否已绑定过（已绑定账号可直接免邀请码登录）
	existingUser, _, lookupErr := p.store.GetUserByNetEaseUID(info.UID)
	if lookupErr != nil || existingUser == nil {
		if !cfg.IsNetEaseSignupAllowed() {
			log.Printf("⛔ [pwa/wy-qr] signup disabled for uid=%s", info.UID)
			writePWAError(w, http.StatusForbidden, "当前未开放新用户扫码注册，请联系管理员")
			return
		}
		if !cfg.CheckInviteCode(inviteCode) {
			log.Printf("⛔ [pwa/wy-qr] invalid invite_code for new uid=%s", info.UID)
			writePWAError(w, http.StatusForbidden, "首次扫码初始化账户需要正确的家庭邀请码")
			return
		}
	}
	u, b, isNew, err := p.store.CreateOrUpdateNetEaseUser(info.UID, info.Nickname, info.AvatarURL, res.Cookie)
	if err != nil {
		log.Printf("❌ [pwa/wy-qr] CreateOrUpdateNetEaseUser error: %v", err)
		writePWAError(w, http.StatusInternalServerError, "初始化账户失败: "+err.Error())
		return
	}
	log.Printf("✅ [pwa/wy-qr] login ok user=%s (id=%d) wy_uid=%s is_new=%v", u.Username, u.ID, info.UID, isNew)
	p.setSessionCookie(w, r, u.ID)
	msg := "登录成功"
	if isNew {
		msg = "已通过网易云初始化新账户并登录"
	}
	writePWAJSON(w, http.StatusOK, map[string]any{
		"code":         803,
		"message":      msg,
		"user":         u,
		"binding":      b,
		"is_new_user":  isNew,
		"stream_token": p.issueStreamToken(u.ID),
	})
}

func (p *pwaServer) handleAuthNetEaseCookie(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		Cookie     string `json:"cookie"`
		InviteCode string `json:"invite_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !p.requireInviteGate(w, r) {
		return
	}
	req.InviteCode = strings.TrimSpace(p.pwaConfig().InviteCode)
	cookie := lxgo.NormalizeWYCookie(req.Cookie)
	if cookie == "" {
		writePWAError(w, http.StatusBadRequest, "请输入网易云 MUSIC_U Cookie")
		return
	}
	info, err := lxgo.FetchWYAccountInfo(r.Context(), cookie)
	if err != nil {
		writePWAError(w, http.StatusUnauthorized, "Cookie 无效或已过期: "+err.Error())
		return
	}
	cfg := p.pwaConfig()
	if !cfg.IsNetEaseUIDAllowed(info.UID) {
		writePWAError(w, http.StatusForbidden, "该网易云账号不在家庭白名单中")
		return
	}
	existingUser, _, lookupErr := p.store.GetUserByNetEaseUID(info.UID)
	if lookupErr != nil || existingUser == nil {
		if !cfg.IsNetEaseSignupAllowed() {
			writePWAError(w, http.StatusForbidden, "当前未开放新用户注册，请联系管理员")
			return
		}
		if !cfg.CheckInviteCode(req.InviteCode) {
			writePWAError(w, http.StatusForbidden, "首次初始化账户需要正确的家庭邀请码")
			return
		}
	}
	u, b, isNew, err := p.store.CreateOrUpdateNetEaseUser(info.UID, info.Nickname, info.AvatarURL, cookie)
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, "初始化账户失败: "+err.Error())
		return
	}
	log.Printf("✅ [pwa/wy-cookie] login ok user=%s (id=%d) wy_uid=%s is_new=%v", u.Username, u.ID, info.UID, isNew)
	p.setSessionCookie(w, r, u.ID)
	writePWAJSON(w, http.StatusOK, map[string]any{
		"user":         u,
		"binding":      b,
		"is_new_user":  isNew,
		"stream_token": p.issueStreamToken(u.ID),
	})
}

func (p *pwaServer) handleLogout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     pwaSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *pwaServer) handleMe(w http.ResponseWriter, r *http.Request, u *HubUser) {
	switch r.Method {
	case http.MethodGet:
		// 滑动续期：每次打开应用自动续期会话（与已通过的设备闸门）365 天，实现长期免重登
		p.setSessionCookie(w, r, u.ID)
		if p.pwaConfig().RequiresInviteCode() && p.hasInviteGate(r) {
			exp := time.Now().Add(inviteGateTTL).Unix()
			isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
			http.SetCookie(w, &http.Cookie{
				Name:     inviteGateCookieName,
				Value:    p.signGate(exp),
				Path:     "/",
				HttpOnly: true,
				Secure:   isHTTPS,
				SameSite: http.SameSiteLaxMode,
				Expires:  time.Unix(exp, 0),
				MaxAge:   int(inviteGateTTL.Seconds()),
			})
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"user": u, "stream_token": p.issueStreamToken(u.ID)})
	case http.MethodPatch:
		var req struct {
			DisplayName    string `json:"display_name"`
			VoiceprintName string `json:"voiceprint_name"`
			IsChild        *bool  `json:"is_child"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePWAError(w, http.StatusBadRequest, "参数错误")
			return
		}
		isChild := u.IsChild
		if req.IsChild != nil {
			isChild = *req.IsChild
		}
		updated, err := p.store.UpdateUserProfile(u.ID, req.DisplayName, req.VoiceprintName, isChild)
		if err != nil {
			writePWAError(w, http.StatusBadRequest, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"user": updated})
	default:
		writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (p *pwaServer) handleChangePassword(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if err := p.store.ChangePassword(u.ID, req.OldPassword, req.NewPassword); err != nil {
		writePWAError(w, http.StatusBadRequest, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *pwaServer) handleAdminUsers(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	users, err := p.store.ListUsersWithBindings()
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (p *pwaServer) handleAdminUserSub(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodPatch {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 PATCH")
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), "/")
	uid, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || uid <= 0 {
		writePWAError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var req struct {
		DisplayName    string `json:"display_name"`
		VoiceprintName string `json:"voiceprint_name"`
		Role           string `json:"role"`
		IsChild        bool   `json:"is_child"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "参数错误")
		return
	}
	updated, err := p.store.UpdateUserByAdmin(uid, req.DisplayName, req.VoiceprintName, req.Role, req.IsChild)
	if err != nil {
		writePWAError(w, http.StatusBadRequest, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"user": updated})
}

// --- NetEase Cloud-First Sync Helpers ---

func extractWYTrackID(t HubTrack, trackKey string) string {
	if strings.EqualFold(strings.TrimSpace(t.Source), "wy") && strings.TrimSpace(t.SourceID) != "" {
		return strings.TrimSpace(t.SourceID)
	}
	if strings.HasPrefix(trackKey, "lx:wy:") {
		return strings.TrimSpace(strings.TrimPrefix(trackKey, "lx:wy:"))
	}
	if strings.HasPrefix(t.TrackKey, "lx:wy:") {
		return strings.TrimSpace(strings.TrimPrefix(t.TrackKey, "lx:wy:"))
	}
	return ""
}

func (p *pwaServer) syncUserWYFavorites(ctx context.Context, userID int64, force bool) bool {
	b, err := p.store.GetNetEaseBinding(userID)
	if err != nil || b == nil || b.WYCookie == "" {
		return false
	}
	cacheKey := fmt.Sprintf("wy_sync_fav:%d", userID)
	if !force {
		if _, ok := p.getDiscoverCache(cacheKey); ok {
			return true
		}
	}
	pls, err := lxgo.FetchWYUserPlaylists(ctx, b.WYUID, b.WYCookie)
	if err != nil {
		return false
	}
	var likedID string
	for _, pl := range pls {
		if pl.IsLiked {
			likedID = pl.ID
			break
		}
	}
	if likedID == "" && len(pls) > 0 {
		likedID = pls[0].ID
	}
	if likedID == "" {
		return false
	}
	detail, err := lxgo.FetchWYPlaylistDetail(ctx, likedID, b.WYCookie)
	if err != nil {
		return false
	}
	if err := p.store.ReplaceWYFavorites(userID, wyTracksToHub(detail.Tracks)); err != nil {
		return false
	}
	p.cacheMu.Lock()
	p.discoverCache[cacheKey] = discoverCacheEntry{data: true, expiresAt: time.Now().Add(wySyncCacheTTL)}
	p.cacheMu.Unlock()
	return true
}

func (p *pwaServer) syncUserWYPlaylists(ctx context.Context, userID int64, force bool) bool {
	b, err := p.store.GetNetEaseBinding(userID)
	if err != nil || b == nil || b.WYCookie == "" {
		return false
	}
	cacheKey := fmt.Sprintf("wy_sync_pls:%d", userID)
	if !force {
		if _, ok := p.getDiscoverCache(cacheKey); ok {
			return true
		}
	}
	pls, err := lxgo.FetchWYUserPlaylists(ctx, b.WYUID, b.WYCookie)
	if err != nil {
		return false
	}
	for _, pl := range pls {
		if pl.IsLiked {
			continue
		}
		_, _ = p.store.UpsertWYPlaylistMeta(userID, pl.ID, pl.Name, pl.CoverImgURL)
	}
	p.cacheMu.Lock()
	p.discoverCache[cacheKey] = discoverCacheEntry{data: true, expiresAt: time.Now().Add(wySyncCacheTTL)}
	p.cacheMu.Unlock()
	return true
}

func (p *pwaServer) recordAndScrobble(userID int64, device string, t HubTrack) {
	_ = p.store.RecordHistory(userID, device, t)
	wyID := extractWYTrackID(t, t.TrackKey)
	if wyID == "" {
		return
	}
	b, err := p.store.GetNetEaseBinding(userID)
	if err != nil || b == nil || b.WYCookie == "" {
		return
	}
	cookie := b.WYCookie
	durSec := int(t.DurationMs / 1000)
	if durSec <= 0 {
		durSec = 180
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := lxgo.ScrobbleWYTrack(ctx, cookie, wyID, "", durSec); err != nil {
			log.Printf("⚠️ [pwa/wy-scrobble] user=%d track=%s err=%v", userID, wyID, err)
		}
	}()
}

// --- Discover (Charts & Featured Playlists) ---

func (p *pwaServer) getDiscoverCache(key string) (any, bool) {
	p.cacheMu.RLock()
	defer p.cacheMu.RUnlock()
	ent, ok := p.discoverCache[key]
	if !ok || time.Now().After(ent.expiresAt) {
		return nil, false
	}
	return ent.data, true
}

func (p *pwaServer) setDiscoverCache(key string, data any) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	p.discoverCache[key] = discoverCacheEntry{
		data:      data,
		expiresAt: time.Now().Add(discoverCacheTTL),
	}
}

func (p *pwaServer) handleDiscover(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	isChild := u.IsChild || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mode")), "child")
	cat := strings.TrimSpace(r.URL.Query().Get("cat"))
	if cat == "" {
		cat = "全部"
	}
	if isChild {
		p.handleChildDiscover(w, r, cat)
		return
	}
	cacheKey := "discover:" + cat
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}

	var (
		charts   []lxgo.WYDiscoverItem
		featured []lxgo.WYDiscoverItem
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if c, ok := p.getDiscoverCache("charts"); ok {
			charts = c.([]lxgo.WYDiscoverItem)
			return
		}
		if res, err := lxgo.FetchWYToplists(r.Context(), 10); err == nil {
			charts = res
			p.setDiscoverCache("charts", res)
		}
	}()
	go func() {
		defer wg.Done()
		if res, err := lxgo.FetchWYFeaturedPlaylists(r.Context(), cat, 12); err == nil {
			featured = res
		}
	}()
	wg.Wait()

	if charts == nil {
		charts = []lxgo.WYDiscoverItem{}
	}
	if featured == nil {
		featured = []lxgo.WYDiscoverItem{}
	}
	payload := map[string]any{
		"is_child":     false,
		"cat":          cat,
		"categories":   []string{"全部", "华语", "粤语", "欧美", "轻音乐", "民谣", "儿歌"},
		"charts":       charts,
		"featured":     featured,
		"kids_stories": []lxgo.WYDiscoverItem{},
	}
	if len(charts) > 0 || len(featured) > 0 {
		p.setDiscoverCache(cacheKey, payload)
	}
	writePWAJSON(w, http.StatusOK, payload)
}

func (p *pwaServer) handleChildDiscover(w http.ResponseWriter, r *http.Request, cat string) {
	childCats := []string{"全部", "儿歌", "睡前故事", "绘本童话", "英文启蒙", "古诗国学", "轻音乐"}
	valid := false
	for _, c := range childCats {
		if c == cat {
			valid = true
			break
		}
	}
	if !valid {
		cat = "全部"
	}
	cacheKey := "discover_child:" + cat
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}

	musicQuery := "经典儿歌 宝宝儿歌"
	storyQuery := "儿童睡前故事大全"
	switch cat {
	case "儿歌":
		musicQuery = "经典儿歌大全"
		storyQuery = "宝宝儿歌 律动早教"
	case "睡前故事":
		musicQuery = "宝宝哄睡摇篮曲"
		storyQuery = "儿童睡前故事 睡眠故事"
	case "绘本童话":
		musicQuery = "童话配乐 儿童音乐"
		storyQuery = "幼儿绘本故事 格林安徒生童话"
	case "英文启蒙":
		musicQuery = "英文儿歌 磨耳朵"
		storyQuery = "儿童英文绘本故事 启蒙"
	case "古诗国学":
		musicQuery = "儿童古诗儿歌 唱古诗"
		storyQuery = "儿童国学故事 成语故事"
	case "轻音乐":
		musicQuery = "宝宝哄睡轻音乐 胎教"
		storyQuery = "睡前轻音乐 晚安故事"
	}

	var (
		kidsMusic   []lxgo.WYDiscoverItem
		kidsStories []lxgo.WYDiscoverItem
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if cat == "全部" {
			if res, err := lxgo.FetchWYFeaturedPlaylists(r.Context(), "儿童", 12); err == nil && len(res) > 0 {
				kidsMusic = res
				return
			}
		}
		if res, err := lxgo.SearchWYPlaylists(r.Context(), musicQuery, 12); err == nil {
			kidsMusic = res
		}
	}()
	go func() {
		defer wg.Done()
		if res, err := lxgo.SearchWYPlaylists(r.Context(), storyQuery, 12); err == nil {
			kidsStories = res
		}
	}()
	wg.Wait()

	if kidsMusic == nil {
		kidsMusic = []lxgo.WYDiscoverItem{}
	}
	if kidsStories == nil {
		kidsStories = []lxgo.WYDiscoverItem{}
	}
	payload := map[string]any{
		"is_child":     true,
		"cat":          cat,
		"categories":   childCats,
		"charts":       []lxgo.WYDiscoverItem{},
		"featured":     kidsMusic,
		"kids_stories": kidsStories,
	}
	if len(kidsMusic) > 0 || len(kidsStories) > 0 {
		p.setDiscoverCache(cacheKey, payload)
	}
	writePWAJSON(w, http.StatusOK, payload)
}

func (p *pwaServer) handleDiscoverPlaylist(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	pid := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/discover/playlist/"), "/")
	if pid == "" {
		writePWAError(w, http.StatusBadRequest, "缺少歌单 ID")
		return
	}
	cacheKey := "discover_pl:" + pid
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}
	detail, err := lxgo.FetchWYPlaylistDetail(r.Context(), pid, "")
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	payload := map[string]any{
		"playlist": map[string]any{
			"id":          detail.ID,
			"name":        detail.Name,
			"description": detail.Description,
			"cover_url":   detail.CoverImgURL,
			"track_count": detail.TrackCount,
			"source_type": "wy",
		},
		"tracks": wyTracksToHub(detail.Tracks),
	}
	p.setDiscoverCache(cacheKey, payload)
	writePWAJSON(w, http.StatusOK, payload)
}

func entitySourceOrder(preferred string) []string {
	switch strings.ToLower(strings.TrimSpace(preferred)) {
	case "tx":
		return []string{"tx", "kw", "wy"}
	case "kw":
		return []string{"kw", "tx", "wy"}
	default:
		return []string{"wy", "tx", "kw"}
	}
}

func fetchArtistBySource(ctx context.Context, src, id, name string) (map[string]any, error) {
	switch src {
	case "tx":
		if id == "" {
			resolved, err := lxgo.SearchTXArtistMid(ctx, name)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchTXArtistDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"artist": map[string]any{
				"source":     "tx",
				"id":         detail.ID,
				"name":       detail.Name,
				"avatar_url": detail.AvatarURL,
				"brief_desc": detail.BriefDesc,
			},
			"albums": detail.Albums,
			"tracks": entityTracksToHub(detail.HotSongs),
		}, nil
	case "kw":
		if id == "" {
			resolved, err := lxgo.SearchKWArtistID(ctx, name)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchKWArtistDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"artist": map[string]any{
				"source":     "kw",
				"id":         detail.ID,
				"name":       detail.Name,
				"avatar_url": detail.AvatarURL,
				"brief_desc": detail.BriefDesc,
			},
			"albums": detail.Albums,
			"tracks": entityTracksToHub(detail.HotSongs),
		}, nil
	default:
		if id == "" {
			resolved, err := lxgo.SearchWYArtistID(ctx, name)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchWYArtistDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		albums := make([]lxgo.EntityAlbumSummary, 0, len(detail.Albums))
		for _, a := range detail.Albums {
			albums = append(albums, lxgo.EntityAlbumSummary{
				Source:      "wy",
				ID:          a.ID,
				Name:        a.Name,
				ArtistName:  a.ArtistName,
				CoverURL:    a.CoverURL,
				PublishYear: a.PublishYear,
				Size:        a.Size,
			})
		}
		return map[string]any{
			"artist": map[string]any{
				"source":     "wy",
				"id":         detail.ID,
				"name":       detail.Name,
				"avatar_url": detail.AvatarURL,
				"brief_desc": detail.BriefDesc,
			},
			"albums": albums,
			"tracks": wyTracksToHub(detail.HotSongs),
		}, nil
	}
}

func fetchAlbumBySource(ctx context.Context, src, id, name, singer string) (map[string]any, error) {
	switch src {
	case "tx":
		if id == "" {
			resolved, err := lxgo.SearchTXAlbumMid(ctx, name, singer)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchTXAlbumDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"album": map[string]any{
				"source":       "tx",
				"id":           detail.ID,
				"name":         detail.Name,
				"artist_id":    detail.ArtistID,
				"artist_name":  detail.ArtistName,
				"cover_url":    detail.CoverURL,
				"description":  detail.Description,
				"publish_year": detail.PublishYear,
			},
			"tracks": entityTracksToHub(detail.Tracks),
		}, nil
	case "kw":
		if id == "" {
			resolved, err := lxgo.SearchKWAlbumID(ctx, name, singer)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchKWAlbumDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"album": map[string]any{
				"source":       "kw",
				"id":           detail.ID,
				"name":         detail.Name,
				"artist_id":    detail.ArtistID,
				"artist_name":  detail.ArtistName,
				"cover_url":    detail.CoverURL,
				"description":  detail.Description,
				"publish_year": detail.PublishYear,
			},
			"tracks": entityTracksToHub(detail.Tracks),
		}, nil
	default:
		if id == "" {
			resolved, err := lxgo.SearchWYAlbumID(ctx, name, singer)
			if err != nil {
				return nil, err
			}
			id = resolved
		}
		detail, err := lxgo.FetchWYAlbumDetail(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"album": map[string]any{
				"source":       "wy",
				"id":           detail.ID,
				"name":         detail.Name,
				"artist_id":    detail.ArtistID,
				"artist_name":  detail.ArtistName,
				"cover_url":    detail.CoverURL,
				"description":  detail.Description,
				"publish_year": detail.PublishYear,
			},
			"tracks": wyTracksToHub(detail.Tracks),
		}, nil
	}
}

func (p *pwaServer) handleArtist(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	src := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if id == "" && name == "" {
		writePWAError(w, http.StatusBadRequest, "缺少歌手 ID 或名称")
		return
	}
	cacheKey := "artist:" + src + ":" + id + ":" + strings.ToLower(name)
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}
	// 有显式 ID 时优先按指定源直查；失败且有名称时再走跨源兜底。
	var (
		payload map[string]any
		lastErr error
	)
	if id != "" {
		primary := src
		if primary != "tx" && primary != "kw" && primary != "wy" {
			primary = "wy"
		}
		payload, lastErr = fetchArtistBySource(r.Context(), primary, id, name)
	}
	if payload == nil && name != "" {
		for _, cand := range entitySourceOrder(src) {
			if id != "" && cand == src {
				continue
			}
			res, err := fetchArtistBySource(r.Context(), cand, "", name)
			if err == nil && res != nil {
				payload = res
				break
			}
			lastErr = err
		}
	}
	if payload == nil {
		msg := "未找到作者信息"
		if lastErr != nil {
			msg = lastErr.Error()
		}
		writePWAError(w, http.StatusNotFound, msg)
		return
	}
	p.setDiscoverCache(cacheKey, payload)
	writePWAJSON(w, http.StatusOK, payload)
}

func (p *pwaServer) handleAlbum(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	src := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	singer := strings.TrimSpace(r.URL.Query().Get("singer"))
	if id == "" && name == "" {
		writePWAError(w, http.StatusBadRequest, "缺少专辑 ID 或名称")
		return
	}
	cacheKey := "album:" + src + ":" + id + ":" + strings.ToLower(name) + ":" + strings.ToLower(singer)
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}
	var (
		payload map[string]any
		lastErr error
	)
	if id != "" {
		primary := src
		if primary != "tx" && primary != "kw" && primary != "wy" {
			primary = "wy"
		}
		payload, lastErr = fetchAlbumBySource(r.Context(), primary, id, name, singer)
	}
	if payload == nil && name != "" {
		for _, cand := range entitySourceOrder(src) {
			if id != "" && cand == src {
				continue
			}
			res, err := fetchAlbumBySource(r.Context(), cand, "", name, singer)
			if err == nil && res != nil {
				payload = res
				break
			}
			lastErr = err
		}
	}
	if payload == nil {
		msg := "未找到专辑信息"
		if lastErr != nil {
			msg = lastErr.Error()
		}
		writePWAError(w, http.StatusNotFound, msg)
		return
	}
	p.setDiscoverCache(cacheKey, payload)
	writePWAJSON(w, http.StatusOK, payload)
}

// --- Search & Local ---

func (p *pwaServer) handleSearch(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writePWAJSON(w, http.StatusOK, map[string]any{
			"local":     []HubTrack{},
			"online":    []HubTrack{},
			"playlists": []lxgo.WYDiscoverItem{},
			"albums":    []lxgo.EntityAlbumSummary{},
		})
		return
	}
	mod := p.app.MusicModule()
	if mod == nil {
		writePWAError(w, http.StatusServiceUnavailable, "音乐模块未启用")
		return
	}
	var playlistTotal int
	local := bridgeToHubTracks(mod.ListLocalTracks(q, 20))
	var (
		online    []HubTrack
		onlineErr error
		playlists []lxgo.WYDiscoverItem
		txAlbums  []lxgo.EntityAlbumSummary
		kwAlbums  []lxgo.EntityAlbumSummary
		wg        sync.WaitGroup
	)
	wg.Add(4)
	go func() {
		defer wg.Done()
		raw, err := mod.SearchOnlineTracks(r.Context(), q, 20)
		online = bridgeToHubTracks(raw)
		onlineErr = err
	}()
	go func() {
		defer wg.Done()
		if pls, total, err := lxgo.SearchWYPlaylistsPage(r.Context(), q, 10, 0); err == nil {
			playlists = pls
			playlistTotal = total
		}
	}()
	go func() {
		defer wg.Done()
		if als, err := lxgo.SearchTXAlbums(r.Context(), q, 6); err == nil {
			txAlbums = als
		}
	}()
	go func() {
		defer wg.Done()
		if als, err := lxgo.SearchKWAlbums(r.Context(), q, 6); err == nil {
			kwAlbums = als
		}
	}()
	wg.Wait()

	if playlists == nil {
		playlists = []lxgo.WYDiscoverItem{}
	}
	albums := mergeSearchAlbums(txAlbums, kwAlbums, 10)
	resp := map[string]any{
		"local":          local,
		"online":         online,
		"playlists":      playlists,
		"playlist_total": playlistTotal,
		"albums":         albums,
	}
	if onlineErr != nil {
		resp["online_error"] = onlineErr.Error()
	}
	writePWAJSON(w, http.StatusOK, resp)
}

func (p *pwaServer) handleSearchPlaylists(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 30 {
		limit = 20
	}
	pls, total, err := lxgo.SearchWYPlaylistsPage(r.Context(), q, limit, offset)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	if pls == nil {
		pls = []lxgo.WYDiscoverItem{}
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"playlists": pls, "playlist_total": total})
}

func (p *pwaServer) handleLocal(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	mod := p.app.MusicModule()
	if mod == nil {
		writePWAJSON(w, http.StatusOK, map[string]any{"tracks": []HubTrack{}})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	writePWAJSON(w, http.StatusOK, map[string]any{"tracks": bridgeToHubTracks(mod.ListLocalTracks(q, 100))})
}

// --- Favorites & History ---

func (p *pwaServer) handleFavorites(w http.ResponseWriter, r *http.Request, u *HubUser) {
	switch r.Method {
	case http.MethodGet:
		refresh := r.URL.Query().Get("refresh") == "1"
		synced := p.syncUserWYFavorites(r.Context(), u.ID, refresh)
		list, err := p.store.ListFavorites(u.ID)
		if err != nil {
			writePWAError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"tracks": list, "cloud_synced": synced})
	case http.MethodPost:
		var t HubTrack
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
			writePWAError(w, http.StatusBadRequest, "曲目格式错误")
			return
		}
		cloudSynced := false
		if wyID := extractWYTrackID(t, t.TrackKey); wyID != "" {
			if b, err := p.store.GetNetEaseBinding(u.ID); err == nil && b != nil && b.WYCookie != "" {
				if err := lxgo.SetWYTrackLike(r.Context(), b.WYCookie, wyID, true); err != nil {
					writePWAError(w, http.StatusBadGateway, err.Error())
					return
				}
				cloudSynced = true
			}
		}
		saved, err := p.store.AddFavorite(u.ID, t)
		if err != nil {
			writePWAError(w, http.StatusBadRequest, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"track": saved, "cloud_synced": cloudSynced})
	case http.MethodDelete:
		key := strings.TrimSpace(r.URL.Query().Get("track_key"))
		if key == "" {
			writePWAError(w, http.StatusBadRequest, "缺少 track_key")
			return
		}
		cloudSynced := false
		if wyID := extractWYTrackID(HubTrack{}, key); wyID != "" {
			if b, err := p.store.GetNetEaseBinding(u.ID); err == nil && b != nil && b.WYCookie != "" {
				if err := lxgo.SetWYTrackLike(r.Context(), b.WYCookie, wyID, false); err != nil {
					writePWAError(w, http.StatusBadGateway, err.Error())
					return
				}
				cloudSynced = true
			}
		}
		if err := p.store.RemoveFavorite(u.ID, key); err != nil {
			writePWAError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"ok": true, "cloud_synced": cloudSynced})
	default:
		writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (p *pwaServer) handleHistory(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	localItems, err := p.store.ListHistory(u.ID, 60)
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cloudSynced := false
	merged := make([]HubHistoryItem, 0, len(localItems)+50)
	seen := make(map[string]struct{}, len(localItems)+50)

	if b, bErr := p.store.GetNetEaseBinding(u.ID); bErr == nil && b != nil && b.WYCookie != "" {
		refresh := r.URL.Query().Get("refresh") == "1"
		cacheKey := fmt.Sprintf("wy_recent:%d", u.ID)
		var recent []lxgo.WYRecentSongItem
		if !refresh {
			if cached, ok := p.getDiscoverCache(cacheKey); ok {
				recent = cached.([]lxgo.WYRecentSongItem)
				cloudSynced = true
			}
		}
		if !cloudSynced {
			if fetched, fErr := lxgo.FetchWYRecentSongs(r.Context(), b.WYCookie, 60); fErr == nil {
				recent = fetched
				cloudSynced = true
				p.cacheMu.Lock()
				p.discoverCache[cacheKey] = discoverCacheEntry{data: fetched, expiresAt: time.Now().Add(wySyncCacheTTL)}
				p.cacheMu.Unlock()
			}
		}
		for _, it := range recent {
			ht := wyTracksToHub([]lxgo.WYTrack{it.Track})[0]
			ts := ""
			if it.PlayedAt > 0 {
				ts = time.UnixMilli(it.PlayedAt).Format(time.RFC3339)
			}
			merged = append(merged, HubHistoryItem{
				Device:   "netease",
				Track:    ht,
				PlayedAt: ts,
			})
			seen[ht.TrackKey] = struct{}{}
		}
	}
	for _, it := range localItems {
		if _, dup := seen[it.Track.TrackKey]; dup {
			continue
		}
		merged = append(merged, it)
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"items": merged, "cloud_synced": cloudSynced})
}

// --- Playlists ---

func (p *pwaServer) handlePlaylists(w http.ResponseWriter, r *http.Request, u *HubUser) {
	switch r.Method {
	case http.MethodGet:
		refresh := r.URL.Query().Get("refresh") == "1"
		synced := p.syncUserWYPlaylists(r.Context(), u.ID, refresh)
		list, err := p.store.ListPlaylists(u.ID)
		if err != nil {
			writePWAError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"playlists": list, "cloud_synced": synced})
	case http.MethodPost:
		var req struct {
			Name       string `json:"name"`
			Visibility string `json:"visibility"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePWAError(w, http.StatusBadRequest, "参数错误")
			return
		}
		if b, err := p.store.GetNetEaseBinding(u.ID); err == nil && b != nil && b.WYCookie != "" {
			created, err := lxgo.CreateWYPlaylist(r.Context(), b.WYCookie, req.Name, req.Visibility == "private")
			if err != nil {
				writePWAError(w, http.StatusBadGateway, err.Error())
				return
			}
			pl, err := p.store.UpsertWYPlaylistMeta(u.ID, created.ID, created.Name, created.CoverImgURL)
			if err != nil {
				writePWAError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writePWAJSON(w, http.StatusOK, map[string]any{"playlist": pl, "cloud_synced": true})
			return
		}
		pl, err := p.store.CreatePlaylist(u.ID, req.Name, "", "custom", "", req.Visibility)
		if err != nil {
			writePWAError(w, http.StatusBadRequest, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"playlist": pl, "cloud_synced": false})
	default:
		writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (p *pwaServer) handlePlaylistSub(w http.ResponseWriter, r *http.Request, u *HubUser) {
	rel := strings.TrimPrefix(r.URL.Path, "/api/v1/playlists/")
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writePWAError(w, http.StatusNotFound, "歌单不存在")
		return
	}
	pid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		writePWAError(w, http.StatusBadRequest, "无效的歌单 ID")
		return
	}

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			pl, tracks, err := p.store.GetPlaylistWithTracks(u.ID, pid)
			if err != nil {
				writePWAError(w, http.StatusNotFound, "歌单不存在")
				return
			}
			refresh := r.URL.Query().Get("refresh") == "1"
			if pl.SourceType == "wy" && pl.SourceID != "" && (len(tracks) == 0 || refresh) {
				cookie := ""
				if b, bErr := p.store.GetNetEaseBinding(u.ID); bErr == nil && b != nil {
					cookie = b.WYCookie
				}
				if detail, dErr := lxgo.FetchWYPlaylistDetail(r.Context(), pl.SourceID, cookie); dErr == nil {
					tracks = wyTracksToHub(detail.Tracks)
					if updated, uErr := p.store.UpsertExternalPlaylist(u.ID, "wy", detail.ID, detail.Name, detail.CoverImgURL, tracks); uErr == nil {
						pl = updated
					}
				}
			}
			writePWAJSON(w, http.StatusOK, map[string]any{"playlist": pl, "tracks": tracks})
		case http.MethodDelete:
			if pl, _, gErr := p.store.GetPlaylistWithTracks(u.ID, pid); gErr == nil && pl.SourceType == "wy" && pl.SourceID != "" {
				if b, bErr := p.store.GetNetEaseBinding(u.ID); bErr == nil && b != nil && b.WYCookie != "" {
					_ = lxgo.DeleteWYPlaylist(r.Context(), b.WYCookie, pl.SourceID)
				}
			}
			if err := p.store.DeletePlaylist(u.ID, pid); err != nil {
				writePWAError(w, http.StatusNotFound, "无法删除歌单")
				return
			}
			writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
		}
		return
	}

	switch parts[1] {
	case "tracks":
		switch r.Method {
		case http.MethodPost:
			var t HubTrack
			if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
				writePWAError(w, http.StatusBadRequest, "曲目格式错误")
				return
			}
			cloudSynced := false
			if pl, _, gErr := p.store.GetPlaylistWithTracks(u.ID, pid); gErr == nil && pl.SourceType == "wy" && pl.SourceID != "" {
				if wyID := extractWYTrackID(t, t.TrackKey); wyID != "" {
					if b, bErr := p.store.GetNetEaseBinding(u.ID); bErr == nil && b != nil && b.WYCookie != "" {
						if err := lxgo.ManipulateWYPlaylistTracks(r.Context(), b.WYCookie, "add", pl.SourceID, []string{wyID}); err != nil {
							writePWAError(w, http.StatusBadGateway, err.Error())
							return
						}
						cloudSynced = true
					}
				}
			}
			if err := p.store.AddTrackToPlaylist(u.ID, pid, t); err != nil {
				writePWAError(w, http.StatusBadRequest, err.Error())
				return
			}
			writePWAJSON(w, http.StatusOK, map[string]any{"ok": true, "cloud_synced": cloudSynced})
		case http.MethodDelete:
			key := strings.TrimSpace(r.URL.Query().Get("track_key"))
			cloudSynced := false
			if pl, _, gErr := p.store.GetPlaylistWithTracks(u.ID, pid); gErr == nil && pl.SourceType == "wy" && pl.SourceID != "" {
				if wyID := extractWYTrackID(HubTrack{}, key); wyID != "" {
					if b, bErr := p.store.GetNetEaseBinding(u.ID); bErr == nil && b != nil && b.WYCookie != "" {
						if err := lxgo.ManipulateWYPlaylistTracks(r.Context(), b.WYCookie, "del", pl.SourceID, []string{wyID}); err != nil {
							writePWAError(w, http.StatusBadGateway, err.Error())
							return
						}
						cloudSynced = true
					}
				}
			}
			if err := p.store.RemoveTrackFromPlaylist(u.ID, pid, key); err != nil {
				writePWAError(w, http.StatusBadRequest, err.Error())
				return
			}
			writePWAJSON(w, http.StatusOK, map[string]any{"ok": true, "cloud_synced": cloudSynced})
		default:
			writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
		}
	case "sync":
		if r.Method != http.MethodPost {
			writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
			return
		}
		var req struct {
			Cookie string `json:"cookie"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		pl, _, err := p.store.GetPlaylistWithTracks(u.ID, pid)
		if err != nil || pl.SourceType != "wy" || pl.SourceID == "" {
			writePWAError(w, http.StatusBadRequest, "仅支持同步网易云导入的歌单")
			return
		}
		cookie := strings.TrimSpace(req.Cookie)
		if cookie == "" {
			if b, err := p.store.GetNetEaseBinding(u.ID); err == nil && b != nil {
				cookie = b.WYCookie
			}
		}
		detail, err := lxgo.FetchWYPlaylistDetail(r.Context(), pl.SourceID, cookie)
		if err != nil {
			writePWAError(w, http.StatusBadGateway, err.Error())
			return
		}
		updated, err := p.store.UpsertExternalPlaylist(u.ID, "wy", detail.ID, detail.Name, detail.CoverImgURL, wyTracksToHub(detail.Tracks))
		if err != nil {
			writePWAError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"playlist": updated})
	default:
		writePWAError(w, http.StatusNotFound, "接口不存在")
	}
}

// --- NetEase QR Login, Binding & Daily Recommend ---

func (p *pwaServer) handleNetEaseBinding(w http.ResponseWriter, r *http.Request, u *HubUser) {
	switch r.Method {
	case http.MethodGet:
		b, err := p.store.GetNetEaseBinding(u.ID)
		if err != nil {
			writePWAJSON(w, http.StatusOK, map[string]any{"bound": false})
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"bound": true, "binding": b})
	case http.MethodDelete:
		if err := p.store.DeleteNetEaseBinding(u.ID); err != nil {
			writePWAError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writePWAError(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (p *pwaServer) serveNetEaseQRCreate(w http.ResponseWriter, r *http.Request) {
	unikey, qrURL, err := lxgo.CreateWYQRKey(r.Context())
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	pngBytes, err := qrcode.Encode(qrURL, qrcode.Medium, 260)
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, "生成二维码失败: "+err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{
		"key":    unikey,
		"qr_url": qrURL,
		"qr_img": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
	})
}

func (p *pwaServer) handleNetEaseQRCreate(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	p.serveNetEaseQRCreate(w, r)
}

func (p *pwaServer) handleNetEaseQRCheck(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	res, err := lxgo.CheckWYQRStatus(r.Context(), key)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	if res.Code == 803 {
		if strings.TrimSpace(res.Cookie) == "" {
			writePWAError(w, http.StatusBadGateway, "登录成功但未获取到 Cookie，请重试")
			return
		}
		info, err := lxgo.FetchWYAccountInfo(r.Context(), res.Cookie)
		if err != nil {
			writePWAError(w, http.StatusBadGateway, err.Error())
			return
		}
		saved, err := p.store.UpsertNetEaseBinding(NetEaseBinding{
			UserID:     u.ID,
			WYUID:      info.UID,
			WYNickname: info.Nickname,
			WYAvatar:   info.AvatarURL,
			WYCookie:   res.Cookie,
		})
		if err != nil {
			writePWAError(w, http.StatusInternalServerError, "保存绑定信息失败: "+err.Error())
			return
		}
		writePWAJSON(w, http.StatusOK, map[string]any{
			"code":    803,
			"message": "绑定成功",
			"binding": saved,
		})
		return
	}
	writePWAJSON(w, http.StatusOK, res)
}

func (p *pwaServer) handleNetEaseMyPlaylists(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	b, err := p.store.GetNetEaseBinding(u.ID)
	if err != nil {
		writePWAError(w, http.StatusBadRequest, "请先扫码绑定网易云账号")
		return
	}
	list, err := lxgo.FetchWYUserPlaylists(r.Context(), b.WYUID, b.WYCookie)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"binding": b, "playlists": list})
}

func (p *pwaServer) handleNetEaseDaily(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	b, err := p.store.GetNetEaseBinding(u.ID)
	if err != nil {
		writePWAError(w, http.StatusBadRequest, "请先扫码绑定网易云账号")
		return
	}
	tracks, err := lxgo.FetchWYDailyRecommend(r.Context(), b.WYCookie)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{
		"binding": b,
		"tracks":  wyTracksToHub(tracks),
	})
}

// --- NetEase Import ---

func (p *pwaServer) handleImportWYUser(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		UID    string `json:"uid"`
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "参数错误")
		return
	}
	list, err := lxgo.FetchWYUserPlaylists(r.Context(), req.UID, req.Cookie)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"playlists": list})
}

func (p *pwaServer) handleImportWYPlaylist(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	var req struct {
		PlaylistID string `json:"playlist_id"`
		Cookie     string `json:"cookie"`
		Target     string `json:"target"` // "playlist" (默认) 或 "favorites"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "参数错误")
		return
	}
	cookie := strings.TrimSpace(req.Cookie)
	if cookie == "" {
		if b, err := p.store.GetNetEaseBinding(u.ID); err == nil && b != nil {
			cookie = b.WYCookie
		}
	}
	detail, err := lxgo.FetchWYPlaylistDetail(r.Context(), req.PlaylistID, cookie)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, err.Error())
		return
	}
	tracks := wyTracksToHub(detail.Tracks)
	if strings.EqualFold(req.Target, "favorites") {
		added := 0
		for _, t := range tracks {
			if _, err := p.store.AddFavorite(u.ID, t); err == nil {
				added++
			}
		}
		writePWAJSON(w, http.StatusOK, map[string]any{
			"mode":        "favorites",
			"name":        detail.Name,
			"track_count": added,
		})
		return
	}
	pl, err := p.store.UpsertExternalPlaylist(u.ID, "wy", detail.ID, detail.Name, detail.CoverImgURL, tracks)
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{
		"mode":     "playlist",
		"playlist": pl,
	})
}

// --- 302 Direct Audio Stream ---

func (p *pwaServer) handleStream(w http.ResponseWriter, r *http.Request, u *HubUser) {
	mod := p.app.MusicModule()
	if mod == nil {
		writePWAError(w, http.StatusServiceUnavailable, "音乐模块未启用")
		return
	}
	trackKey := strings.TrimSpace(r.URL.Query().Get("track_key"))
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	sourceID := strings.TrimSpace(r.URL.Query().Get("source_id"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	singer := strings.TrimSpace(r.URL.Query().Get("singer"))
	localPath := strings.TrimSpace(r.URL.Query().Get("local_path"))

	if trackKey != "" {
		if saved, err := p.store.GetTrack(trackKey); err == nil && saved != nil {
			if source == "" {
				source = saved.Source
			}
			if sourceID == "" {
				sourceID = saved.SourceID
			}
			if name == "" {
				name = saved.Name
			}
			if singer == "" {
				singer = saved.Singer
			}
			if localPath == "" {
				localPath = saved.LocalPath
			}
		}
	}

	if source == "local" || localPath != "" {
		if localPath == "" && strings.HasPrefix(trackKey, "local:") {
			localPath = strings.TrimPrefix(trackKey, "local:")
		}
		if !mod.IsAllowedLocalPath(localPath) {
			writePWAError(w, http.StatusForbidden, "文件路径不在允许目录内")
			return
		}
		if r.Header.Get("Range") == "" || strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
			_ = p.store.RecordHistory(u.ID, "pwa", HubTrack{
				TrackKey:  "local:" + localPath,
				Source:    "local",
				Name:      name,
				Singer:    singer,
				LocalPath: localPath,
			})
		}
		http.ServeFile(w, r, localPath)
		return
	}

	// 在线曲目：直接返回 HTTP 302 跳转到 musicUrl，音频流量不经过 Cloudflare/OneCloud！
	directURL, err := mod.ResolveDirectURL(r.Context(), source, sourceID, name, singer)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, "获取播放直链失败: "+err.Error())
		return
	}
	parsedURL, err := url.ParseRequestURI(directURL)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, "无效的播放直链")
		return
	}
	// HTTPS 页面下对已知支持 HTTPS 的音乐 CDN 自动升级，避免 Safari / iOS 混合内容拦截
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	if isHTTPS && strings.EqualFold(parsedURL.Scheme, "http") && supportsHTTPSAudioHost(parsedURL.Hostname()) {
		parsedURL.Scheme = "https"
		directURL = parsedURL.String()
	}
	if r.Header.Get("Range") == "" || strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
		p.recordAndScrobble(u.ID, "pwa", HubTrack{
			TrackKey: trackKey,
			Source:   source,
			SourceID: sourceID,
			Name:     name,
			Singer:   singer,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	// 若仍为纯 HTTP 音频源且当前页面为 HTTPS，则透传代理避免浏览器混合内容阻断
	if isHTTPS && strings.EqualFold(parsedURL.Scheme, "http") {
		proxyHTTPStream(w, r, directURL)
		return
	}
	http.Redirect(w, r, directURL, http.StatusFound)
}

func supportsHTTPSAudioHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	for _, suf := range []string{".music.126.net", ".music.tc.qq.com", ".kuwo.cn", ".sycdn.kuwo.cn"} {
		if strings.HasSuffix(h, suf) {
			return true
		}
	}
	return false
}

func proxyHTTPStream(w http.ResponseWriter, r *http.Request, targetURL string) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, "音频代理请求构造失败")
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writePWAError(w, http.StatusBadGateway, "音频代理请求失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	for _, hdr := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *pwaServer) handleLyric(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	trackKey := strings.TrimSpace(r.URL.Query().Get("track_key"))
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	sourceID := strings.TrimSpace(r.URL.Query().Get("source_id"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	singer := strings.TrimSpace(r.URL.Query().Get("singer"))
	localPath := strings.TrimSpace(r.URL.Query().Get("local_path"))
	picURL := ""

	if trackKey != "" {
		if saved, err := p.store.GetTrack(trackKey); err == nil && saved != nil {
			if source == "" {
				source = saved.Source
			}
			if sourceID == "" {
				sourceID = saved.SourceID
			}
			if name == "" {
				name = saved.Name
			}
			if singer == "" {
				singer = saved.Singer
			}
			if localPath == "" {
				localPath = saved.LocalPath
			}
			picURL = saved.PicURL
		}
	}

	cacheKey := fmt.Sprintf("lyric:%s:%s:%s:%s:%s", source, sourceID, name, singer, localPath)
	if cached, ok := p.getDiscoverCache(cacheKey); ok {
		writePWAJSON(w, http.StatusOK, cached)
		return
	}

	var lrc, tlrc string
	// 1. 本地文件优先读取同目录同名 .lrc
	if localPath != "" {
		if mod := p.app.MusicModule(); mod != nil && mod.IsAllowedLocalPath(localPath) {
			lrcPath := strings.TrimSuffix(localPath, filepath.Ext(localPath)) + ".lrc"
			if data, err := os.ReadFile(lrcPath); err == nil && len(data) > 0 {
				lrc = string(data)
			}
		}
	}

	// 2. 确定网易云歌曲 ID（直取 wy ID 或按歌名+歌手补全）
	wyID := ""
	if strings.EqualFold(source, "wy") && sourceID != "" {
		wyID = sourceID
	} else if strings.HasPrefix(trackKey, "lx:wy:") {
		wyID = strings.TrimPrefix(trackKey, "lx:wy:")
	}
	if (wyID == "" || picURL == "") && name != "" {
		if matchedID, matchedPic, err := lxgo.SearchWYSongMeta(r.Context(), name, singer); err == nil {
			if wyID == "" && matchedID != "" {
				wyID = matchedID
			}
			if picURL == "" && matchedPic != "" {
				picURL = matchedPic
			}
		}
	}

	// 3. 若尚未有本地歌词且有网易云 ID，拉取官方 LRC + 翻译
	if lrc == "" && wyID != "" {
		if fetchedLrc, fetchedTlrc, err := lxgo.FetchWYLyric(r.Context(), wyID); err == nil {
			lrc = fetchedLrc
			tlrc = fetchedTlrc
		}
	}

	payload := map[string]any{
		"lrc":     lrc,
		"tlrc":    tlrc,
		"pic_url": picURL,
	}
	if lrc != "" || picURL != "" {
		p.setDiscoverCache(cacheKey, payload)
	}
	writePWAJSON(w, http.StatusOK, payload)
}

// --- Speaker Remote Cast & Control ---

func (p *pwaServer) handleSpeakerStatus(w http.ResponseWriter, _ *http.Request, _ *HubUser) {
	snap := music.SpeakerPlaybackSnapshot{State: "idle"}
	if mod := p.app.MusicModule(); mod != nil {
		snap = mod.SpeakerStatus()
	}
	dev := p.app.ConnectedSpeaker()
	writePWAJSON(w, http.StatusOK, map[string]any{
		"state":       snap.State,
		"current":     snap.Current,
		"queue_count": snap.QueueCount,
		"device":      dev,
	})
}

func (p *pwaServer) handleSpeakerHistory(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodGet {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 80
	}
	logger := p.app.RequestLogger()
	if logger == nil {
		writePWAJSON(w, http.StatusOK, map[string]any{"items": []RequestLogEntry{}, "scope": "all"})
		return
	}
	if u.Role != "admin" && strings.TrimSpace(u.VoiceprintID) == "" && strings.TrimSpace(u.VoiceprintName) == "" {
		writePWAJSON(w, http.StatusOK, map[string]any{
			"items": []RequestLogEntry{},
			"scope": "unbound",
			"hint":  "未绑定小爱声纹，点击顶部昵称设置声纹昵称后即可查看你的专属小爱历史",
		})
		return
	}
	raw, err := logger.ReadRecentRequests(300)
	if err != nil {
		writePWAError(w, http.StatusInternalServerError, "读取语音历史失败: "+err.Error())
		return
	}
	if u.Role == "admin" {
		if len(raw) > limit {
			raw = raw[:limit]
		}
		writePWAJSON(w, http.StatusOK, map[string]any{
			"items": raw,
			"scope": "all",
		})
		return
	}
	filtered := make([]RequestLogEntry, 0, limit)
	for _, ent := range raw {
		matchID := u.VoiceprintID != "" && ent.SpeakerID == u.VoiceprintID
		matchName := u.VoiceprintName != "" && strings.EqualFold(strings.TrimSpace(ent.SpeakerName), strings.TrimSpace(u.VoiceprintName))
		if matchID || matchName {
			filtered = append(filtered, ent)
			if len(filtered) >= limit {
				break
			}
		}
	}
	writePWAJSON(w, http.StatusOK, map[string]any{
		"items":           filtered,
		"scope":           "voiceprint",
		"voiceprint_name": u.VoiceprintName,
	})
}

func (p *pwaServer) handleSpeakerPlay(w http.ResponseWriter, r *http.Request, u *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	mod := p.app.MusicModule()
	if mod == nil {
		writePWAError(w, http.StatusServiceUnavailable, "音乐模块未启用")
		return
	}
	var req struct {
		Tracks     []HubTrack `json:"tracks"`
		StartIndex int        `json:"start_index"`
		Announce   string     `json:"announce"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tracks) == 0 {
		writePWAError(w, http.StatusBadRequest, "缺少播放曲目")
		return
	}
	idx := req.StartIndex
	if idx < 0 || idx >= len(req.Tracks) {
		idx = 0
	}
	p.recordAndScrobble(u.ID, "xiaoai", req.Tracks[idx])
	if err := mod.PlayTracksOnSpeaker(hubToBridgeTracks(req.Tracks), idx, req.Announce); err != nil {
		writePWAError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *pwaServer) handleSpeakerControl(w http.ResponseWriter, r *http.Request, _ *HubUser) {
	if r.Method != http.MethodPost {
		writePWAError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	mod := p.app.MusicModule()
	if mod == nil {
		writePWAError(w, http.StatusServiceUnavailable, "音乐模块未启用")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writePWAError(w, http.StatusBadRequest, "参数错误")
		return
	}
	if err := mod.ControlSpeaker(req.Action); err != nil {
		writePWAError(w, http.StatusBadRequest, err.Error())
		return
	}
	writePWAJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Helpers ---

func wyTracksToHub(in []lxgo.WYTrack) []HubTrack {
	out := make([]HubTrack, 0, len(in))
	for _, t := range in {
		out = append(out, HubTrack{
			TrackKey:   "lx:wy:" + t.ID,
			Source:     "wy",
			SourceID:   t.ID,
			Name:       t.Name,
			Singer:     t.Singer,
			Album:      t.Album,
			DurationMs: t.DurationMs,
			PicURL:     t.PicURL,
		})
	}
	return out
}

func entityTracksToHub(in []lxgo.EntityTrack) []HubTrack {
	out := make([]HubTrack, 0, len(in))
	for _, t := range in {
		src := t.Source
		if src == "" {
			src = "wy"
		}
		out = append(out, HubTrack{
			TrackKey:   "lx:" + src + ":" + t.ID,
			Source:     src,
			SourceID:   t.ID,
			Name:       t.Name,
			Singer:     t.Singer,
			ArtistID:   t.ArtistID,
			Album:      t.Album,
			AlbumID:    t.AlbumID,
			DurationMs: t.DurationMs,
			PicURL:     t.PicURL,
		})
	}
	return out
}

func mergeSearchAlbums(txList, kwList []lxgo.EntityAlbumSummary, limit int) []lxgo.EntityAlbumSummary {
	out := make([]lxgo.EntityAlbumSummary, 0, limit)
	seen := make(map[string]struct{}, limit)
	add := func(a lxgo.EntityAlbumSummary) {
		if len(out) >= limit || strings.TrimSpace(a.Name) == "" {
			return
		}
		k := strings.ToLower(strings.TrimSpace(a.Name)) + "|" + strings.ToLower(strings.TrimSpace(a.ArtistName))
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, a)
	}
	maxLen := len(txList)
	if len(kwList) > maxLen {
		maxLen = len(kwList)
	}
	for i := 0; i < maxLen && len(out) < limit; i++ {
		if i < len(txList) {
			add(txList[i])
		}
		if i < len(kwList) {
			add(kwList[i])
		}
	}
	return out
}

func bridgeToHubTracks(in []music.BridgeTrack) []HubTrack {
	out := make([]HubTrack, 0, len(in))
	for _, t := range in {
		out = append(out, HubTrack{
			TrackKey:   t.TrackKey,
			Source:     t.Source,
			SourceID:   t.SourceID,
			Name:       t.Name,
			Singer:     t.Singer,
			ArtistID:   t.ArtistID,
			Album:      t.Album,
			AlbumID:    t.AlbumID,
			DurationMs: t.DurationMs,
			PicURL:     t.PicURL,
			LocalPath:  t.LocalPath,
		})
	}
	return out
}

func hubToBridgeTracks(in []HubTrack) []music.BridgeTrack {
	out := make([]music.BridgeTrack, 0, len(in))
	for _, t := range in {
		nt := normalizeTrack(t)
		out = append(out, music.BridgeTrack{
			TrackKey:   nt.TrackKey,
			Source:     nt.Source,
			SourceID:   nt.SourceID,
			Name:       nt.Name,
			Singer:     nt.Singer,
			ArtistID:   nt.ArtistID,
			Album:      nt.Album,
			AlbumID:    nt.AlbumID,
			DurationMs: nt.DurationMs,
			PicURL:     nt.PicURL,
			LocalPath:  nt.LocalPath,
		})
	}
	return out
}

func writePWAJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writePWAError(w http.ResponseWriter, status int, msg string) {
	writePWAJSON(w, status, map[string]string{"error": msg})
}

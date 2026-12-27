package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const defaultMusicHubDBPath = "data/music_hub.db"

// PWAConfig 控制家庭音乐中心（PWA + 多用户 SQLite + 声纹共享）。
type PWAConfig struct {
	Enabled            *bool           `yaml:"enabled,omitempty"`
	DBPath             string          `yaml:"db_path,omitempty"`
	SessionSecret      string          `yaml:"session_secret,omitempty"`
	AllowNetEaseSignup *bool           `yaml:"allow_netease_signup,omitempty"`
	InviteCode         string          `yaml:"invite_code,omitempty"`
	AllowedNetEaseUIDs []string        `yaml:"allowed_netease_uids,omitempty"`
	Users              []PWAUserConfig `yaml:"users,omitempty"`
}

func (c PWAConfig) IsEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

func (c PWAConfig) IsNetEaseSignupAllowed() bool {
	if c.AllowNetEaseSignup == nil {
		return true
	}
	return *c.AllowNetEaseSignup
}

func (c PWAConfig) RequiresInviteCode() bool {
	return strings.TrimSpace(c.InviteCode) != ""
}

func (c PWAConfig) CheckInviteCode(code string) bool {
	want := strings.TrimSpace(c.InviteCode)
	if want == "" {
		return true
	}
	got := strings.TrimSpace(code)
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func (c PWAConfig) IsNetEaseUIDAllowed(uid string) bool {
	if len(c.AllowedNetEaseUIDs) == 0 {
		return true
	}
	uid = strings.TrimSpace(uid)
	for _, allowed := range c.AllowedNetEaseUIDs {
		if strings.TrimSpace(allowed) == uid {
			return true
		}
	}
	return false
}

func (c PWAConfig) ResolvedDBPath() string {
	if strings.TrimSpace(c.DBPath) == "" {
		return defaultMusicHubDBPath
	}
	return strings.TrimSpace(c.DBPath)
}

type PWAUserConfig struct {
	Username       string `yaml:"username"`
	Password       string `yaml:"password"`
	DisplayName    string `yaml:"display_name,omitempty"`
	Role           string `yaml:"role,omitempty"` // "admin" | "user"
	VoiceprintID   string `yaml:"voiceprint_id,omitempty"`
	VoiceprintName string `yaml:"voiceprint_name,omitempty"`
}

type HubUser struct {
	ID             int64  `json:"id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
	Role           string `json:"role"` // "admin" | "user"
	IsChild        bool   `json:"is_child"`
	VoiceprintID   string `json:"voiceprint_id,omitempty"`
	VoiceprintName string `json:"voiceprint_name,omitempty"`
}

type AdminUserItem struct {
	HubUser
	WYUID      string `json:"wy_uid,omitempty"`
	WYNickname string `json:"wy_nickname,omitempty"`
	WYAvatar   string `json:"wy_avatar,omitempty"`
}

type HubTrack struct {
	TrackKey   string `json:"track_key"` // "lx:wy:66285" 或 "local:/media/devmon/data/music/a.mp3"
	Source     string `json:"source"`    // "wy" | "tx" | "kw" | "kg" | "mg" | "local"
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

type HubPlaylist struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	Name       string `json:"name"`
	CoverURL   string `json:"cover_url,omitempty"`
	SourceType string `json:"source_type"` // "custom" | "wy"
	SourceID   string `json:"source_id,omitempty"`
	Visibility string `json:"visibility"` // "private" | "family"
	TrackCount int    `json:"track_count"`
	UpdatedAt  string `json:"updated_at"`
}

type HubHistoryItem struct {
	ID       int64    `json:"id"`
	Device   string   `json:"device"` // "xiaoai" | "pwa"
	PlayedAt string   `json:"played_at"`
	Track    HubTrack `json:"track"`
}

// NetEaseBinding 记录家庭成员绑定的网易云音乐账号（Cookie 仅存服务端，不对外序列化）。
type NetEaseBinding struct {
	UserID     int64  `json:"user_id"`
	WYUID      string `json:"wy_uid"`
	WYNickname string `json:"wy_nickname"`
	WYAvatar   string `json:"wy_avatar,omitempty"`
	WYCookie   string `json:"-"`
	UpdatedAt  string `json:"updated_at"`
}

type MusicStore struct {
	db *sql.DB
}

func OpenMusicStore(dbPath string) (*MusicStore, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite 单写连接最稳定，避免 BUSY 锁竞争
	if err := initMusicStoreSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &MusicStore{db: db}, nil
}

func (s *MusicStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func initMusicStoreSchema(db *sql.DB) error {
	stmts := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			display_name TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			is_child INTEGER NOT NULL DEFAULT 0,
			voiceprint_id TEXT NOT NULL DEFAULT '',
			voiceprint_name TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS tracks (
			track_key TEXT PRIMARY KEY,
			source TEXT NOT NULL,
			source_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			singer TEXT NOT NULL DEFAULT '',
			album TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			pic_url TEXT NOT NULL DEFAULT '',
			local_path TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS favorites (
			user_id INTEGER NOT NULL,
			track_key TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (user_id, track_key),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (track_key) REFERENCES tracks(track_key) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS playlists (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			cover_url TEXT NOT NULL DEFAULT '',
			source_type TEXT NOT NULL DEFAULT 'custom',
			source_id TEXT NOT NULL DEFAULT '',
			visibility TEXT NOT NULL DEFAULT 'family',
			updated_at TEXT NOT NULL,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS playlist_tracks (
			playlist_id INTEGER NOT NULL,
			position INTEGER NOT NULL,
			track_key TEXT NOT NULL,
			PRIMARY KEY (playlist_id, track_key),
			FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE,
			FOREIGN KEY (track_key) REFERENCES tracks(track_key) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS play_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			device TEXT NOT NULL,
			track_key TEXT NOT NULL,
			played_at TEXT NOT NULL,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (track_key) REFERENCES tracks(track_key) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_history_user_time ON play_history(user_id, id DESC);`,
		`CREATE TABLE IF NOT EXISTS user_netease_bindings (
			user_id INTEGER PRIMARY KEY,
			wy_uid TEXT NOT NULL,
			wy_nickname TEXT NOT NULL,
			wy_avatar TEXT NOT NULL DEFAULT '',
			wy_cookie TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_netease_bindings_wy_uid ON user_netease_bindings(wy_uid);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}
	// 兼容旧库迁移：为 users 表补加 role / is_child 列（已存在时静默忽略）
	_, _ = db.Exec(`ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`)
	_, _ = db.Exec(`ALTER TABLE users ADD COLUMN is_child INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`UPDATE users SET role = 'admin' WHERE username = 'admin' AND (role = '' OR role IS NULL)`)
	return nil
}

func hashPassword(username, password string) string {
	sum := sha256.Sum256([]byte("open-xiaoai-hub:" + username + ":" + password))
	return hex.EncodeToString(sum[:])
}

func (s *MusicStore) GetOrCreateSessionSecret(override string) (string, error) {
	if v := strings.TrimSpace(override); v != "" {
		return v, nil
	}
	var existing string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'session_secret'`).Scan(&existing)
	if err == nil && existing != "" {
		return existing, nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(buf)
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('session_secret', ?)`, secret); err != nil {
		return "", err
	}
	return secret, nil
}

// SyncConfigUsers 将 config.yaml 中的家庭成员同步到 SQLite，并确保默认 admin 账户存在（密码存储在 SQLite，支持在线修改）。
func (s *MusicStore) SyncConfigUsers(users []PWAUserConfig) error {
	now := time.Now().Format(time.RFC3339)
	for _, u := range users {
		uname := strings.TrimSpace(u.Username)
		if uname == "" {
			continue
		}
		display := strings.TrimSpace(u.DisplayName)
		if display == "" {
			display = uname
		}
		role := strings.TrimSpace(u.Role)
		if role == "" {
			if uname == "admin" {
				role = "admin"
			} else {
				role = "user"
			}
		}
		pwHash := hashPassword(uname, u.Password)
		_, err := s.db.Exec(`
			INSERT INTO users(username, password_hash, display_name, role, voiceprint_id, voiceprint_name, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(username) DO UPDATE SET
				password_hash = excluded.password_hash,
				display_name = excluded.display_name,
				role = excluded.role,
				voiceprint_id = excluded.voiceprint_id,
				voiceprint_name = excluded.voiceprint_name
		`, uname, pwHash, display, role, strings.TrimSpace(u.VoiceprintID), strings.TrimSpace(u.VoiceprintName), now)
		if err != nil {
			return err
		}
	}
	// 确保始终存在至少一个 admin 账户（若已存在则绝不覆盖其 SQLite 密码）
	var adminCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users WHERE role = 'admin' OR username = 'admin'`).Scan(&adminCount); err == nil && adminCount == 0 {
		pwHash := hashPassword("admin", "open-xiaoai")
		if _, err := s.db.Exec(`
			INSERT OR IGNORE INTO users(username, password_hash, display_name, role, voiceprint_id, voiceprint_name, created_at)
			VALUES('admin', ?, '管理员(公共)', 'admin', '', '', ?)
		`, pwHash, now); err != nil {
			return err
		}
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *MusicStore) Authenticate(username, password string) (*HubUser, error) {
	uname := strings.TrimSpace(username)
	var u HubUser
	var pwHash string
	var isChild int
	err := s.db.QueryRow(`
		SELECT id, username, password_hash, display_name, role, is_child, voiceprint_id, voiceprint_name
		FROM users WHERE username = ?
	`, uname).Scan(&u.ID, &u.Username, &pwHash, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
	if err != nil || pwHash == "" {
		return nil, errors.New("用户名或密码错误")
	}
	u.IsChild = isChild != 0
	expected := hashPassword(uname, password)
	if subtle.ConstantTimeCompare([]byte(pwHash), []byte(expected)) != 1 {
		return nil, errors.New("用户名或密码错误")
	}
	return &u, nil
}

func (s *MusicStore) ChangePassword(userID int64, oldPassword, newPassword string) error {
	newPassword = strings.TrimSpace(newPassword)
	if len(newPassword) < 4 {
		return errors.New("新密码长度至少 4 位")
	}
	var uname, pwHash string
	if err := s.db.QueryRow(`SELECT username, password_hash FROM users WHERE id = ?`, userID).Scan(&uname, &pwHash); err != nil {
		return errors.New("用户不存在")
	}
	if pwHash != "" {
		expected := hashPassword(uname, oldPassword)
		if subtle.ConstantTimeCompare([]byte(pwHash), []byte(expected)) != 1 {
			return errors.New("原密码错误")
		}
	}
	newHash := hashPassword(uname, newPassword)
	_, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, newHash, userID)
	return err
}

func (s *MusicStore) GetUserByID(id int64) (*HubUser, error) {
	var u HubUser
	var isChild int
	err := s.db.QueryRow(`
		SELECT id, username, display_name, role, is_child, voiceprint_id, voiceprint_name
		FROM users WHERE id = ?
	`, id).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
	if err != nil {
		return nil, err
	}
	u.IsChild = isChild != 0
	return &u, nil
}

// ResolveVoiceprintUser 根据小爱声纹 ID 或昵称匹配家庭成员，未命中时固定回退至 admin 公共账户。
func (s *MusicStore) ResolveVoiceprintUser(vpID, vpName string) (*HubUser, error) {
	vpID = strings.TrimSpace(vpID)
	vpName = strings.TrimSpace(vpName)
	var u HubUser
	var isChild int
	if vpID != "" {
		err := s.db.QueryRow(`
			SELECT id, username, display_name, role, is_child, voiceprint_id, voiceprint_name
			FROM users WHERE voiceprint_id = ? LIMIT 1
		`, vpID).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
		if err == nil {
			u.IsChild = isChild != 0
			return &u, nil
		}
	}
	if vpName != "" {
		err := s.db.QueryRow(`
			SELECT id, username, display_name, role, is_child, voiceprint_id, voiceprint_name
			FROM users WHERE voiceprint_name = ? OR display_name = ? LIMIT 1
		`, vpName, vpName).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
		if err == nil {
			u.IsChild = isChild != 0
			return &u, nil
		}
	}
	// 无声纹 / 未命中任何成员：优先回退到 admin（其绑定的网易云作为非声纹公共持久层）
	err := s.db.QueryRow(`
		SELECT id, username, display_name, role, is_child, voiceprint_id, voiceprint_name
		FROM users WHERE role = 'admin' ORDER BY id ASC LIMIT 1
	`).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
	if err == nil {
		u.IsChild = isChild != 0
		return &u, nil
	}
	err = s.db.QueryRow(`
		SELECT id, username, display_name, role, is_child, voiceprint_id, voiceprint_name
		FROM users ORDER BY id ASC LIMIT 1
	`).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName)
	if err != nil {
		return nil, err
	}
	u.IsChild = isChild != 0
	return &u, nil
}

func (s *MusicStore) ListUsersWithBindings() ([]AdminUserItem, error) {
	rows, err := s.db.Query(`
		SELECT u.id, u.username, u.display_name, u.role, u.is_child, u.voiceprint_id, u.voiceprint_name,
		       COALESCE(b.wy_uid, ''), COALESCE(b.wy_nickname, ''), COALESCE(b.wy_avatar, '')
		FROM users u
		LEFT JOIN user_netease_bindings b ON b.user_id = u.id
		ORDER BY CASE WHEN u.role = 'admin' THEN 0 ELSE 1 END, u.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AdminUserItem, 0)
	for rows.Next() {
		var it AdminUserItem
		var isChild int
		if err := rows.Scan(
			&it.ID, &it.Username, &it.DisplayName, &it.Role, &isChild, &it.VoiceprintID, &it.VoiceprintName,
			&it.WYUID, &it.WYNickname, &it.WYAvatar,
		); err != nil {
			return nil, err
		}
		it.IsChild = isChild != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *MusicStore) UpdateUserByAdmin(userID int64, displayName, voiceprintName, role string, isChild bool) (*HubUser, error) {
	displayName = strings.TrimSpace(displayName)
	voiceprintName = strings.TrimSpace(voiceprintName)
	role = strings.TrimSpace(role)
	if displayName == "" {
		return nil, errors.New("显示名称不能为空")
	}
	if role != "admin" && role != "user" {
		role = "user"
	}
	if _, err := s.db.Exec(`
		UPDATE users SET display_name = ?, voiceprint_name = ?, role = ?, is_child = ? WHERE id = ?
	`, displayName, voiceprintName, role, boolToInt(isChild), userID); err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

func normalizeTrack(t HubTrack) HubTrack {
	t.Source = strings.TrimSpace(t.Source)
	t.SourceID = strings.TrimSpace(t.SourceID)
	t.Name = strings.TrimSpace(t.Name)
	t.Singer = strings.TrimSpace(t.Singer)
	t.Album = strings.TrimSpace(t.Album)
	t.LocalPath = strings.TrimSpace(t.LocalPath)
	if strings.TrimSpace(t.TrackKey) == "" {
		if t.LocalPath != "" {
			t.Source = "local"
			t.TrackKey = "local:" + t.LocalPath
		} else if t.Source != "" && t.SourceID != "" {
			t.TrackKey = "lx:" + t.Source + ":" + t.SourceID
		} else {
			t.TrackKey = "lx:search:" + t.Singer + "-" + t.Name
		}
	}
	return t
}

func (s *MusicStore) UpsertTrack(t HubTrack) (HubTrack, error) {
	t = normalizeTrack(t)
	if t.TrackKey == "" || t.Name == "" {
		return t, errors.New("track_key and name are required")
	}
	_, err := s.db.Exec(`
		INSERT INTO tracks(track_key, source, source_id, name, singer, album, duration_ms, pic_url, local_path)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(track_key) DO UPDATE SET
			source = excluded.source,
			source_id = CASE WHEN excluded.source_id != '' THEN excluded.source_id ELSE tracks.source_id END,
			name = excluded.name,
			singer = CASE WHEN excluded.singer != '' THEN excluded.singer ELSE tracks.singer END,
			album = CASE WHEN excluded.album != '' THEN excluded.album ELSE tracks.album END,
			duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE tracks.duration_ms END,
			pic_url = CASE WHEN excluded.pic_url != '' THEN excluded.pic_url ELSE tracks.pic_url END,
			local_path = CASE WHEN excluded.local_path != '' THEN excluded.local_path ELSE tracks.local_path END
	`, t.TrackKey, t.Source, t.SourceID, t.Name, t.Singer, t.Album, t.DurationMs, t.PicURL, t.LocalPath)
	return t, err
}

func (s *MusicStore) GetTrack(trackKey string) (*HubTrack, error) {
	var t HubTrack
	err := s.db.QueryRow(`
		SELECT track_key, source, source_id, name, singer, album, duration_ms, pic_url, local_path
		FROM tracks WHERE track_key = ?
	`, trackKey).Scan(&t.TrackKey, &t.Source, &t.SourceID, &t.Name, &t.Singer, &t.Album, &t.DurationMs, &t.PicURL, &t.LocalPath)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *MusicStore) AddFavorite(userID int64, t HubTrack) (HubTrack, error) {
	t, err := s.UpsertTrack(t)
	if err != nil {
		return t, err
	}
	_, err = s.db.Exec(`
		INSERT OR IGNORE INTO favorites(user_id, track_key, created_at)
		VALUES(?, ?, ?)
	`, userID, t.TrackKey, time.Now().Format(time.RFC3339))
	return t, err
}

func (s *MusicStore) RemoveFavorite(userID int64, trackKey string) error {
	_, err := s.db.Exec(`DELETE FROM favorites WHERE user_id = ? AND track_key = ?`, userID, trackKey)
	return err
}

func (s *MusicStore) ListFavorites(userID int64) ([]HubTrack, error) {
	rows, err := s.db.Query(`
		SELECT t.track_key, t.source, t.source_id, t.name, t.singer, t.album, t.duration_ms, t.pic_url, t.local_path
		FROM favorites f
		JOIN tracks t ON t.track_key = f.track_key
		WHERE f.user_id = ?
		ORDER BY f.created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HubTrack, 0)
	for rows.Next() {
		var t HubTrack
		if err := rows.Scan(&t.TrackKey, &t.Source, &t.SourceID, &t.Name, &t.Singer, &t.Album, &t.DurationMs, &t.PicURL, &t.LocalPath); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *MusicStore) CreatePlaylist(userID int64, name, coverURL, sourceType, sourceID, visibility string) (*HubPlaylist, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("歌单名称不能为空")
	}
	if sourceType == "" {
		sourceType = "custom"
	}
	if visibility == "" {
		visibility = "family"
	}
	now := time.Now().Format(time.RFC3339)
	res, err := s.db.Exec(`
		INSERT INTO playlists(user_id, name, cover_url, source_type, source_id, visibility, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`, userID, name, coverURL, sourceType, sourceID, visibility, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &HubPlaylist{
		ID:         id,
		UserID:     userID,
		Name:       name,
		CoverURL:   coverURL,
		SourceType: sourceType,
		SourceID:   sourceID,
		Visibility: visibility,
		UpdatedAt:  now,
	}, nil
}

// UpsertExternalPlaylist 导入或刷新外部歌单（如网易云歌单），保持幂等并更新曲目顺序。
func (s *MusicStore) UpsertExternalPlaylist(userID int64, sourceType, sourceID, name, coverURL string, tracks []HubTrack) (*HubPlaylist, error) {
	now := time.Now().Format(time.RFC3339)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var pid int64
	err = tx.QueryRow(`
		SELECT id FROM playlists WHERE user_id = ? AND source_type = ? AND source_id = ? LIMIT 1
	`, userID, sourceType, sourceID).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := tx.Exec(`
			INSERT INTO playlists(user_id, name, cover_url, source_type, source_id, visibility, updated_at)
			VALUES(?, ?, ?, ?, ?, 'private', ?)
		`, userID, name, coverURL, sourceType, sourceID, now)
		if err != nil {
			return nil, err
		}
		pid, _ = res.LastInsertId()
	} else if err != nil {
		return nil, err
	} else {
		if _, err := tx.Exec(`
			UPDATE playlists SET name = ?, cover_url = ?, updated_at = ? WHERE id = ?
		`, name, coverURL, now, pid); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ?`, pid); err != nil {
			return nil, err
		}
	}

	inserted := 0
	for i, raw := range tracks {
		t := normalizeTrack(raw)
		if t.TrackKey == "" || t.Name == "" {
			continue
		}
		if _, err := tx.Exec(`
			INSERT INTO tracks(track_key, source, source_id, name, singer, album, duration_ms, pic_url, local_path)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(track_key) DO UPDATE SET
				name = excluded.name,
				singer = CASE WHEN excluded.singer != '' THEN excluded.singer ELSE tracks.singer END,
				album = CASE WHEN excluded.album != '' THEN excluded.album ELSE tracks.album END,
				duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE tracks.duration_ms END,
				pic_url = CASE WHEN excluded.pic_url != '' THEN excluded.pic_url ELSE tracks.pic_url END
		`, t.TrackKey, t.Source, t.SourceID, t.Name, t.Singer, t.Album, t.DurationMs, t.PicURL, t.LocalPath); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO playlist_tracks(playlist_id, position, track_key) VALUES(?, ?, ?)
		`, pid, i+1, t.TrackKey); err != nil {
			return nil, err
		}
		inserted++
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &HubPlaylist{
		ID:         pid,
		UserID:     userID,
		Name:       name,
		CoverURL:   coverURL,
		SourceType: sourceType,
		SourceID:   sourceID,
		Visibility: "private",
		TrackCount: inserted,
		UpdatedAt:  now,
	}, nil
}

func (s *MusicStore) ListPlaylists(userID int64) ([]HubPlaylist, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.user_id, p.name, p.cover_url, p.source_type, p.source_id, p.visibility, p.updated_at,
		       COUNT(pt.track_key) as track_count
		FROM playlists p
		LEFT JOIN playlist_tracks pt ON pt.playlist_id = p.id
		WHERE p.user_id = ?
		GROUP BY p.id
		ORDER BY p.updated_at DESC, p.id DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HubPlaylist, 0)
	for rows.Next() {
		var p HubPlaylist
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.CoverURL, &p.SourceType, &p.SourceID, &p.Visibility, &p.UpdatedAt, &p.TrackCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *MusicStore) GetPlaylistWithTracks(userID, playlistID int64) (*HubPlaylist, []HubTrack, error) {
	var p HubPlaylist
	err := s.db.QueryRow(`
		SELECT id, user_id, name, cover_url, source_type, source_id, visibility, updated_at
		FROM playlists
		WHERE id = ? AND user_id = ?
	`, playlistID, userID).Scan(&p.ID, &p.UserID, &p.Name, &p.CoverURL, &p.SourceType, &p.SourceID, &p.Visibility, &p.UpdatedAt)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db.Query(`
		SELECT t.track_key, t.source, t.source_id, t.name, t.singer, t.album, t.duration_ms, t.pic_url, t.local_path
		FROM playlist_tracks pt
		JOIN tracks t ON t.track_key = pt.track_key
		WHERE pt.playlist_id = ?
		ORDER BY pt.position ASC
	`, playlistID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	tracks := make([]HubTrack, 0)
	for rows.Next() {
		var t HubTrack
		if err := rows.Scan(&t.TrackKey, &t.Source, &t.SourceID, &t.Name, &t.Singer, &t.Album, &t.DurationMs, &t.PicURL, &t.LocalPath); err != nil {
			return nil, nil, err
		}
		tracks = append(tracks, t)
	}
	p.TrackCount = len(tracks)
	return &p, tracks, rows.Err()
}

func (s *MusicStore) FindPlaylistByName(userID int64, query string) (*HubPlaylist, []HubTrack, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil, sql.ErrNoRows
	}
	pls, err := s.ListPlaylists(userID)
	if err != nil {
		return nil, nil, err
	}
	var matchedID int64
	// 1. 精确匹配优先
	for _, p := range pls {
		if strings.ToLower(p.Name) == q {
			matchedID = p.ID
			break
		}
	}
	// 2. 子串包含匹配
	if matchedID == 0 {
		for _, p := range pls {
			ln := strings.ToLower(p.Name)
			if strings.Contains(ln, q) || strings.Contains(q, ln) {
				matchedID = p.ID
				break
			}
		}
	}
	if matchedID == 0 {
		return nil, nil, sql.ErrNoRows
	}
	return s.GetPlaylistWithTracks(userID, matchedID)
}

func (s *MusicStore) AddTrackToPlaylist(userID, playlistID int64, t HubTrack) error {
	if _, _, err := s.GetPlaylistWithTracks(userID, playlistID); err != nil {
		return err
	}
	t, err := s.UpsertTrack(t)
	if err != nil {
		return err
	}
	var maxPos int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(position), 0) FROM playlist_tracks WHERE playlist_id = ?`, playlistID).Scan(&maxPos)
	_, err = s.db.Exec(`
		INSERT OR IGNORE INTO playlist_tracks(playlist_id, position, track_key) VALUES(?, ?, ?)
	`, playlistID, maxPos+1, t.TrackKey)
	if err == nil {
		_, _ = s.db.Exec(`UPDATE playlists SET updated_at = ? WHERE id = ?`, time.Now().Format(time.RFC3339), playlistID)
	}
	return err
}

func (s *MusicStore) RemoveTrackFromPlaylist(userID, playlistID int64, trackKey string) error {
	if _, _, err := s.GetPlaylistWithTracks(userID, playlistID); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_key = ?`, playlistID, trackKey)
	return err
}

func (s *MusicStore) DeletePlaylist(userID, playlistID int64) error {
	res, err := s.db.Exec(`DELETE FROM playlists WHERE id = ? AND user_id = ?`, playlistID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *MusicStore) RecordHistory(userID int64, device string, t HubTrack) error {
	t, err := s.UpsertTrack(t)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO play_history(user_id, device, track_key, played_at)
		VALUES(?, ?, ?, ?)
	`, userID, device, t.TrackKey, time.Now().Format(time.RFC3339))
	return err
}

func (s *MusicStore) ListHistory(userID int64, limit int) ([]HubHistoryItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT h.id, h.device, h.played_at,
		       t.track_key, t.source, t.source_id, t.name, t.singer, t.album, t.duration_ms, t.pic_url, t.local_path
		FROM play_history h
		JOIN tracks t ON t.track_key = h.track_key
		WHERE h.user_id = ?
		ORDER BY h.id DESC
		LIMIT ?
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HubHistoryItem, 0)
	for rows.Next() {
		var item HubHistoryItem
		if err := rows.Scan(
			&item.ID, &item.Device, &item.PlayedAt,
			&item.Track.TrackKey, &item.Track.Source, &item.Track.SourceID,
			&item.Track.Name, &item.Track.Singer, &item.Track.Album,
			&item.Track.DurationMs, &item.Track.PicURL, &item.Track.LocalPath,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *MusicStore) UpsertNetEaseBinding(b NetEaseBinding) (*NetEaseBinding, error) {
	now := time.Now().Format(time.RFC3339)
	b.WYUID = strings.TrimSpace(b.WYUID)
	b.WYNickname = strings.TrimSpace(b.WYNickname)
	b.WYAvatar = strings.TrimSpace(b.WYAvatar)
	b.WYCookie = strings.TrimSpace(b.WYCookie)
	b.UpdatedAt = now

	var ownerID int64
	err := s.db.QueryRow(`SELECT user_id FROM user_netease_bindings WHERE wy_uid = ?`, b.WYUID).Scan(&ownerID)
	if err == nil && ownerID != b.UserID {
		return nil, errors.New("该网易云账号已绑定到其他家庭成员")
	}

	_, err = s.db.Exec(`
		INSERT INTO user_netease_bindings(user_id, wy_uid, wy_nickname, wy_avatar, wy_cookie, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			wy_uid = excluded.wy_uid,
			wy_nickname = excluded.wy_nickname,
			wy_avatar = excluded.wy_avatar,
			wy_cookie = excluded.wy_cookie,
			updated_at = excluded.updated_at
	`, b.UserID, b.WYUID, b.WYNickname, b.WYAvatar, b.WYCookie, now)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *MusicStore) GetNetEaseBinding(userID int64) (*NetEaseBinding, error) {
	var b NetEaseBinding
	err := s.db.QueryRow(`
		SELECT user_id, wy_uid, wy_nickname, wy_avatar, wy_cookie, updated_at
		FROM user_netease_bindings WHERE user_id = ?
	`, userID).Scan(&b.UserID, &b.WYUID, &b.WYNickname, &b.WYAvatar, &b.WYCookie, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *MusicStore) GetUserByNetEaseUID(wyUID string) (*HubUser, *NetEaseBinding, error) {
	wyUID = strings.TrimSpace(wyUID)
	if wyUID == "" {
		return nil, nil, sql.ErrNoRows
	}
	var u HubUser
	var b NetEaseBinding
	var isChild int
	err := s.db.QueryRow(`
		SELECT u.id, u.username, u.display_name, u.role, u.is_child, u.voiceprint_id, u.voiceprint_name,
		       b.user_id, b.wy_uid, b.wy_nickname, b.wy_avatar, b.wy_cookie, b.updated_at
		FROM user_netease_bindings b
		JOIN users u ON u.id = b.user_id
		WHERE b.wy_uid = ?
	`, wyUID).Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.Role, &isChild, &u.VoiceprintID, &u.VoiceprintName,
		&b.UserID, &b.WYUID, &b.WYNickname, &b.WYAvatar, &b.WYCookie, &b.UpdatedAt,
	)
	if err != nil {
		return nil, nil, err
	}
	u.IsChild = isChild != 0
	return &u, &b, nil
}

// CreateOrUpdateNetEaseUser 通过网易云扫码登录或初始化新用户：
// - 若该 wy_uid 已绑定到某个用户，则刷新其网易云 Cookie/昵称/头像并返回 isNew=false；
// - 若未绑定，则在事务中创建无密码新用户 (username="wy_"+wyUID) 并写入绑定记录，返回 isNew=true。
func (s *MusicStore) CreateOrUpdateNetEaseUser(wyUID, wyNickname, wyAvatar, wyCookie string) (*HubUser, *NetEaseBinding, bool, error) {
	wyUID = strings.TrimSpace(wyUID)
	wyNickname = strings.TrimSpace(wyNickname)
	wyAvatar = strings.TrimSpace(wyAvatar)
	wyCookie = strings.TrimSpace(wyCookie)
	if wyUID == "" || wyCookie == "" {
		return nil, nil, false, errors.New("缺少网易云账号信息")
	}
	if wyNickname == "" {
		wyNickname = "网易云用户_" + wyUID
	}

	if existingUser, _, err := s.GetUserByNetEaseUID(wyUID); err == nil && existingUser != nil {
		saved, err := s.UpsertNetEaseBinding(NetEaseBinding{
			UserID:     existingUser.ID,
			WYUID:      wyUID,
			WYNickname: wyNickname,
			WYAvatar:   wyAvatar,
			WYCookie:   wyCookie,
		})
		if err != nil {
			return nil, nil, false, err
		}
		return existingUser, saved, false, nil
	}

	now := time.Now().Format(time.RFC3339)
	username := "wy_" + wyUID
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, false, err
	}
	defer tx.Rollback()

	var userID int64
	err = tx.QueryRow(`SELECT id FROM users WHERE username = ?`, username).Scan(&userID)
	if err != nil {
		res, err := tx.Exec(`
			INSERT INTO users(username, password_hash, display_name, voiceprint_id, voiceprint_name, created_at)
			VALUES(?, '', ?, '', '', ?)
		`, username, wyNickname, now)
		if err != nil {
			return nil, nil, false, err
		}
		userID, err = res.LastInsertId()
		if err != nil {
			return nil, nil, false, err
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO user_netease_bindings(user_id, wy_uid, wy_nickname, wy_avatar, wy_cookie, updated_at)
		VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			wy_uid = excluded.wy_uid,
			wy_nickname = excluded.wy_nickname,
			wy_avatar = excluded.wy_avatar,
			wy_cookie = excluded.wy_cookie,
			updated_at = excluded.updated_at
	`, userID, wyUID, wyNickname, wyAvatar, wyCookie, now); err != nil {
		return nil, nil, false, err
	}

	if err := tx.Commit(); err != nil {
		return nil, nil, false, err
	}

	u, err := s.GetUserByID(userID)
	if err != nil {
		return nil, nil, false, err
	}
	b := &NetEaseBinding{
		UserID:     userID,
		WYUID:      wyUID,
		WYNickname: wyNickname,
		WYAvatar:   wyAvatar,
		WYCookie:   wyCookie,
		UpdatedAt:  now,
	}
	return u, b, true, nil
}

func (s *MusicStore) UpdateUserProfile(userID int64, displayName, voiceprintName string, isChild bool) (*HubUser, error) {
	displayName = strings.TrimSpace(displayName)
	voiceprintName = strings.TrimSpace(voiceprintName)
	if displayName == "" {
		return nil, errors.New("显示名称不能为空")
	}
	if _, err := s.db.Exec(`
		UPDATE users SET display_name = ?, voiceprint_name = ?, is_child = ? WHERE id = ?
	`, displayName, voiceprintName, boolToInt(isChild), userID); err != nil {
		return nil, err
	}
	return s.GetUserByID(userID)
}

func (s *MusicStore) DeleteNetEaseBinding(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM user_netease_bindings WHERE user_id = ?`, userID)
	return err
}

// ReplaceWYFavorites 用网易云「我喜欢的音乐」刷新本地缓存，保留本地硬盘/非网易云平台的补充收藏。
func (s *MusicStore) ReplaceWYFavorites(userID int64, tracks []HubTrack) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM favorites WHERE user_id = ? AND track_key LIKE 'lx:wy:%'`, userID); err != nil {
		return err
	}
	baseTime := time.Now()
	for i, t := range tracks {
		t = normalizeTrack(t)
		if t.TrackKey == "" || t.Name == "" {
			continue
		}
		if _, err := tx.Exec(`
			INSERT INTO tracks(track_key, source, source_id, name, singer, album, duration_ms, pic_url, local_path)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(track_key) DO UPDATE SET
				name = excluded.name,
				singer = CASE WHEN excluded.singer != '' THEN excluded.singer ELSE tracks.singer END,
				album = CASE WHEN excluded.album != '' THEN excluded.album ELSE tracks.album END,
				duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE tracks.duration_ms END,
				pic_url = CASE WHEN excluded.pic_url != '' THEN excluded.pic_url ELSE tracks.pic_url END
		`, t.TrackKey, t.Source, t.SourceID, t.Name, t.Singer, t.Album, t.DurationMs, t.PicURL, t.LocalPath); err != nil {
			return err
		}
		ts := baseTime.Add(-time.Duration(i) * time.Second).Format(time.RFC3339)
		if _, err := tx.Exec(`
			INSERT OR REPLACE INTO favorites(user_id, track_key, created_at) VALUES(?, ?, ?)
		`, userID, t.TrackKey, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertWYPlaylistMeta 缓存网易云歌单元数据（不清空已缓存曲目），供列表展示与小爱语音歌单模糊匹配。
func (s *MusicStore) UpsertWYPlaylistMeta(userID int64, sourceID, name, coverURL string) (*HubPlaylist, error) {
	now := time.Now().Format(time.RFC3339)
	sourceID = strings.TrimSpace(sourceID)
	name = strings.TrimSpace(name)
	if sourceID == "" || name == "" {
		return nil, errors.New("source_id and name required")
	}
	var existingID int64
	err := s.db.QueryRow(`
		SELECT id FROM playlists WHERE user_id = ? AND source_type = 'wy' AND source_id = ?
	`, userID, sourceID).Scan(&existingID)
	if err == nil && existingID > 0 {
		if _, err := s.db.Exec(`
			UPDATE playlists SET name = ?, cover_url = ?, updated_at = ? WHERE id = ?
		`, name, coverURL, now, existingID); err != nil {
			return nil, err
		}
		return &HubPlaylist{
			ID:         existingID,
			UserID:     userID,
			Name:       name,
			CoverURL:   coverURL,
			SourceType: "wy",
			SourceID:   sourceID,
			Visibility: "private",
			UpdatedAt:  now,
		}, nil
	}
	res, err := s.db.Exec(`
		INSERT INTO playlists(user_id, name, cover_url, source_type, source_id, visibility, updated_at)
		VALUES(?, ?, ?, 'wy', ?, 'private', ?)
	`, userID, name, coverURL, sourceID, now)
	if err != nil {
		return nil, err
	}
	pid, _ := res.LastInsertId()
	return &HubPlaylist{
		ID:         pid,
		UserID:     userID,
		Name:       name,
		CoverURL:   coverURL,
		SourceType: "wy",
		SourceID:   sourceID,
		Visibility: "private",
		UpdatedAt:  now,
	}, nil
}

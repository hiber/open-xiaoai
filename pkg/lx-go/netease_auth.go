package lxgo

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var wyEAPIKey = []byte("e82ckenh8dichen8")

const wyClientHeaderJSON = `{"os":"pc","appver":"3.1.3.203419","osver":"14.6.1","channel":"netease","deviceId":"openxiaoai-music-hub"}`

// NormalizeWYCookie 将用户粘贴的纯 MUSIC_U 值或完整 Cookie 字符串规整为标准 Cookie 请求头。
func NormalizeWYCookie(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "=") {
		return "MUSIC_U=" + s
	}
	return s
}

func encryptWYEAPI(apiPath string, payload map[string]any) (string, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["header"] = wyClientHeaderJSON
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("nobody%suse%smd5forencrypt", apiPath, string(rawJSON))
	sum := md5.Sum([]byte(msg))
	digest := hex.EncodeToString(sum[:])
	plain := []byte(fmt.Sprintf("%s-36cd479b6b5-%s-36cd479b6b5-%s", apiPath, string(rawJSON), digest))

	block, err := aes.NewCipher(wyEAPIKey)
	if err != nil {
		return "", err
	}
	bs := block.BlockSize()
	padLen := bs - (len(plain) % bs)
	padded := append(plain, bytes.Repeat([]byte{byte(padLen)}, padLen)...)
	out := make([]byte, len(padded))
	for i := 0; i < len(padded); i += bs {
		block.Encrypt(out[i:i+bs], padded[i:i+bs])
	}
	return strings.ToUpper(hex.EncodeToString(out)), nil
}

func doWYEAPI(ctx context.Context, apiPath string, payload map[string]any) ([]byte, []*http.Cookie, error) {
	paramsHex, err := encryptWYEAPI(apiPath, payload)
	if err != nil {
		return nil, nil, err
	}
	eapiURL := "https://interface.music.163.com/eapi" + strings.TrimPrefix(apiPath, "/api")
	form := url.Values{"params": {paramsHex}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, eapiURL, bytes.NewReader([]byte(form.Encode())))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://music.163.com/")
	req.Header.Set("Origin", "https://music.163.com")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", "os=pc; appver=3.1.3.203419; osver=14.6.1; channel=netease")

	resp, err := nativeHTTPClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, nil, err
	}
	return body, resp.Cookies(), nil
}

// WYQRCheckResult 网易云二维码扫码轮询结果。
type WYQRCheckResult struct {
	Code      int    `json:"code"` // 800=过期 801=等待扫码 802=已扫码待确认 803=登录成功
	Message   string `json:"message"`
	Nickname  string `json:"nickname,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Cookie    string `json:"-"` // 仅后端落库使用，绝不序列化返回前端
}

// WYAccountInfo 网易云已登录账号的基础信息。
type WYAccountInfo struct {
	UID       string `json:"uid"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

// CreateWYQRKey 申请网易云登录二维码 unikey（走 eapi 协议以降低 8821 风控），并拼装可扫码登录链接。
func CreateWYQRKey(ctx context.Context) (unikey string, qrURL string, err error) {
	body, _, err := doWYEAPI(ctx, "/api/login/qrcode/unikey", map[string]any{"type": 3})
	if err != nil {
		return "", "", fmt.Errorf("申请网易云二维码失败: %w", err)
	}
	var resp struct {
		Code   int    `json:"code"`
		Unikey string `json:"unikey"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", "", fmt.Errorf("解析网易云二维码失败: %w", err)
	}
	if resp.Code != 200 || strings.TrimSpace(resp.Unikey) == "" {
		return "", "", fmt.Errorf("申请网易云二维码返回异常 (code=%d)", resp.Code)
	}
	k := strings.TrimSpace(resp.Unikey)
	return k, "https://music.163.com/login?codekey=" + url.QueryEscape(k), nil
}

// CheckWYQRStatus 轮询网易云二维码登录状态，803 成功时提取 Set-Cookie（含 MUSIC_U）。
func CheckWYQRStatus(ctx context.Context, key string) (*WYQRCheckResult, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("缺少二维码 key")
	}
	body, cookies, err := doWYEAPI(ctx, "/api/login/qrcode/client/login", map[string]any{
		"type": 3,
		"key":  key,
	})
	if err != nil {
		return nil, fmt.Errorf("查询二维码状态失败: %w", err)
	}
	var parsed struct {
		Code      int    `json:"code"`
		Message   string `json:"message"`
		Nickname  string `json:"nickname"`
		AvatarURL string `json:"avatarUrl"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析二维码状态失败: %w", err)
	}
	msg := strings.TrimSpace(parsed.Message)
	if parsed.Code == 8821 || parsed.Code == -460 || parsed.Code == -462 {
		if msg == "" {
			msg = "网易云风控拦截，请改用「Cookie 登录」"
		} else {
			msg = fmt.Sprintf("%s (code=%d，可改用「Cookie 登录」)", msg, parsed.Code)
		}
	}
	res := &WYQRCheckResult{
		Code:      parsed.Code,
		Message:   msg,
		Nickname:  strings.TrimSpace(parsed.Nickname),
		AvatarURL: normalizeWYCover(parsed.AvatarURL),
	}
	if parsed.Code == 803 {
		kv := make([]string, 0, len(cookies))
		for _, c := range cookies {
			if c.Name != "" && c.Value != "" {
				kv = append(kv, c.Name+"="+c.Value)
			}
		}
		res.Cookie = strings.Join(kv, "; ")
	}
	return res, nil
}

// FetchWYAccountInfo 使用已登录 Cookie 获取网易云账号 UID、昵称和头像。
func FetchWYAccountInfo(ctx context.Context, cookie string) (*WYAccountInfo, error) {
	if strings.TrimSpace(cookie) == "" {
		return nil, fmt.Errorf("缺少网易云 Cookie")
	}
	var resp struct {
		Code    int `json:"code"`
		Account *struct {
			ID int64 `json:"id"`
		} `json:"account"`
		Profile *struct {
			UserID    int64  `json:"userId"`
			Nickname  string `json:"nickname"`
			AvatarURL string `json:"avatarUrl"`
		} `json:"profile"`
	}
	if err := nativeDo(ctx, "GET", "https://music.163.com/api/nuser/account/get", nil, wyHeaders(cookie), &resp); err != nil {
		return nil, fmt.Errorf("获取网易云账号信息失败: %w", err)
	}
	var uid int64
	var nick, avatar string
	if resp.Profile != nil {
		uid = resp.Profile.UserID
		nick = strings.TrimSpace(resp.Profile.Nickname)
		avatar = normalizeWYCover(resp.Profile.AvatarURL)
	}
	if uid == 0 && resp.Account != nil {
		uid = resp.Account.ID
	}
	if uid == 0 {
		return nil, fmt.Errorf("网易云登录状态已失效或未获取到账号信息")
	}
	if nick == "" {
		nick = "网易云用户" + strconv.FormatInt(uid, 10)
	}
	return &WYAccountInfo{
		UID:       strconv.FormatInt(uid, 10),
		Nickname:  nick,
		AvatarURL: avatar,
	}, nil
}

// FetchWYDailyRecommend 使用用户已绑定的网易云 Cookie 拉取个性化「每日推荐」曲目。
func FetchWYDailyRecommend(ctx context.Context, cookie string) ([]WYTrack, error) {
	if strings.TrimSpace(cookie) == "" {
		return nil, fmt.Errorf("请先绑定网易云账号")
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			DailySongs []wyRawTrack `json:"dailySongs"`
		} `json:"data"`
	}
	if err := nativeDo(ctx, "GET", "https://music.163.com/api/v3/discovery/recommend/songs", nil, wyHeaders(cookie), &resp); err != nil {
		return nil, fmt.Errorf("获取每日推荐失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("每日推荐返回异常 (code=%d)，可能登录已过期", resp.Code)
	}
	out := make([]WYTrack, 0, len(resp.Data.DailySongs))
	for _, rt := range resp.Data.DailySongs {
		if rt.ID == 0 {
			continue
		}
		t := convertWYTrack(rt)
		t.PicURL = normalizeWYCover(t.PicURL)
		if t.Name != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

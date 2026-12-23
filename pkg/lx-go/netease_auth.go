package lxgo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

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

// CreateWYQRKey 申请网易云登录二维码 unikey，并拼装可扫码登录链接。
func CreateWYQRKey(ctx context.Context) (unikey string, qrURL string, err error) {
	h := wyHeaders("")
	h["Content-Type"] = "application/x-www-form-urlencoded"
	var resp struct {
		Code   int    `json:"code"`
		Unikey string `json:"unikey"`
	}
	if err := nativeDo(ctx, "POST", "https://music.163.com/api/login/qrcode/unikey", []byte("type=3"), h, &resp); err != nil {
		return "", "", fmt.Errorf("申请网易云二维码失败: %w", err)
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
	form := url.Values{"type": {"3"}, "key": {key}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://music.163.com/api/login/qrcode/client/login", bytes.NewReader([]byte(form.Encode())))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://music.163.com/")
	req.Header.Set("Origin", "https://music.163.com")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := nativeHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("查询二维码状态失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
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
	res := &WYQRCheckResult{
		Code:      parsed.Code,
		Message:   strings.TrimSpace(parsed.Message),
		Nickname:  strings.TrimSpace(parsed.Nickname),
		AvatarURL: normalizeWYCover(parsed.AvatarURL),
	}
	if parsed.Code == 803 {
		cookies := resp.Cookies()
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

package lxgo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WYPlaylistSummary 网易云用户歌单摘要。
type WYPlaylistSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	TrackCount  int    `json:"track_count"`
	CoverImgURL string `json:"cover_url"`
	CreatorUID  string `json:"creator_uid"`
	CreatorName string `json:"creator_name"`
	SpecialType int    `json:"special_type"`
	IsLiked     bool   `json:"is_liked"`
	IsCreated   bool   `json:"is_created"`
}

// WYTrack 网易云歌单/专辑内的单曲元数据。
type WYTrack struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Singer     string `json:"singer"`
	Album      string `json:"album"`
	DurationMs int64  `json:"duration_ms"`
	PicURL     string `json:"pic_url"`
}

// WYPlaylistDetail 网易云歌单完整信息（含全部曲目）。
type WYPlaylistDetail struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CoverImgURL string    `json:"cover_url"`
	TrackCount  int       `json:"track_count"`
	Tracks      []WYTrack `json:"tracks"`
}

var (
	wyDigitsRe     = regexp.MustCompile(`^\d+$`)
	wyIDQueryRe    = regexp.MustCompile(`[?&]id=(\d+)`)
	wyPlaylistPath = regexp.MustCompile(`/playlist/(\d+)`)
	wyUserPath     = regexp.MustCompile(`/user(?:/home)?/(\d+)`)
)

// ParseWYPlaylistID 从纯数字 ID、网易云分享链接或带文字的分享口令中提取歌单 ID。
func ParseWYPlaylistID(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	if wyDigitsRe.MatchString(s) {
		return s
	}
	if m := wyIDQueryRe.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if m := wyPlaylistPath.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return ""
}

// ParseWYUserID 从纯数字 UID 或网易云个人主页链接中提取用户 UID。
func ParseWYUserID(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	if wyDigitsRe.MatchString(s) {
		return s
	}
	if m := wyIDQueryRe.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if m := wyUserPath.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return ""
}

func wyHeaders(cookie string) map[string]string {
	h := map[string]string{
		"Referer": "https://music.163.com/",
		"Origin":  "https://music.163.com",
	}
	if c := strings.TrimSpace(cookie); c != "" {
		if !strings.Contains(c, "=") {
			c = "MUSIC_U=" + c
		}
		h["Cookie"] = c
	}
	return h
}

// FetchWYUserPlaylists 拉取指定网易云用户的「喜欢的音乐」、自建歌单与收藏歌单。
func FetchWYUserPlaylists(ctx context.Context, uidOrURL, cookie string) ([]WYPlaylistSummary, error) {
	uid := ParseWYUserID(uidOrURL)
	if uid == "" {
		return nil, fmt.Errorf("无法解析网易云用户 UID: %q", uidOrURL)
	}
	u := fmt.Sprintf("https://music.163.com/api/user/playlist?uid=%s&limit=100&offset=0", url.QueryEscape(uid))
	var resp struct {
		Code     int `json:"code"`
		Playlist []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			TrackCount  int    `json:"trackCount"`
			CoverImgURL string `json:"coverImgUrl"`
			SpecialType int    `json:"specialType"`
			Creator     struct {
				UserID   int64  `json:"userId"`
				Nickname string `json:"nickname"`
			} `json:"creator"`
		} `json:"playlist"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(cookie), &resp); err != nil {
		return nil, fmt.Errorf("拉取网易云用户歌单失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("网易云返回异常状态码: %d", resp.Code)
	}
	out := make([]WYPlaylistSummary, 0, len(resp.Playlist))
	for _, p := range resp.Playlist {
		creatorUID := strconv.FormatInt(p.Creator.UserID, 10)
		out = append(out, WYPlaylistSummary{
			ID:          strconv.FormatInt(p.ID, 10),
			Name:        strings.TrimSpace(p.Name),
			TrackCount:  p.TrackCount,
			CoverImgURL: p.CoverImgURL,
			CreatorUID:  creatorUID,
			CreatorName: strings.TrimSpace(p.Creator.Nickname),
			SpecialType: p.SpecialType,
			IsLiked:     p.SpecialType == 5,
			IsCreated:   creatorUID == uid,
		})
	}
	return out, nil
}

type wyRawTrack struct {
	ID int64  `json:"id"`
	Name string `json:"name"`
	DT int64  `json:"dt"`
	AR []struct {
		Name string `json:"name"`
	} `json:"ar"`
	AL struct {
		Name   string `json:"name"`
		PicURL string `json:"picUrl"`
	} `json:"al"`
}

func convertWYTrack(t wyRawTrack) WYTrack {
	singers := make([]string, 0, len(t.AR))
	for _, a := range t.AR {
		if n := strings.TrimSpace(a.Name); n != "" {
			singers = append(singers, n)
		}
	}
	return WYTrack{
		ID:         strconv.FormatInt(t.ID, 10),
		Name:       strings.TrimSpace(t.Name),
		Singer:     strings.Join(singers, "、"),
		Album:      strings.TrimSpace(t.AL.Name),
		DurationMs: t.DT,
		PicURL:     t.AL.PicURL,
	}
}

// FetchWYPlaylistDetail 拉取网易云歌单详情及全部曲目（自动分批补齐超出首屏的 trackIds）。
func FetchWYPlaylistDetail(ctx context.Context, playlistIDOrURL, cookie string) (*WYPlaylistDetail, error) {
	pid := ParseWYPlaylistID(playlistIDOrURL)
	if pid == "" {
		return nil, fmt.Errorf("无法解析网易云歌单 ID: %q", playlistIDOrURL)
	}
	u := fmt.Sprintf("https://music.163.com/api/v6/playlist/detail?id=%s&n=1000&s=0", url.QueryEscape(pid))
	var resp struct {
		Code     int `json:"code"`
		Playlist struct {
			ID          int64        `json:"id"`
			Name        string       `json:"name"`
			Description string       `json:"description"`
			CoverImgURL string       `json:"coverImgUrl"`
			TrackCount  int          `json:"trackCount"`
			Tracks      []wyRawTrack `json:"tracks"`
			TrackIDs    []struct {
				ID int64 `json:"id"`
			} `json:"trackIds"`
		} `json:"playlist"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(cookie), &resp); err != nil {
		return nil, fmt.Errorf("拉取网易云歌单详情失败: %w", err)
	}
	if resp.Code != 200 || resp.Playlist.ID == 0 {
		return nil, fmt.Errorf("网易云歌单不可访问或不存在 (code=%d)", resp.Code)
	}

	known := make(map[int64]WYTrack, len(resp.Playlist.Tracks))
	for _, rt := range resp.Playlist.Tracks {
		if rt.ID != 0 {
			known[rt.ID] = convertWYTrack(rt)
		}
	}

	// 若 trackIds 比 tracks 多，按每批 200 首调用 song/detail 补全。
	var missing []int64
	if len(resp.Playlist.TrackIDs) > len(known) {
		for _, item := range resp.Playlist.TrackIDs {
			if item.ID != 0 {
				if _, ok := known[item.ID]; !ok {
					missing = append(missing, item.ID)
				}
			}
		}
	}
	for i := 0; i < len(missing); i += 200 {
		end := i + 200
		if end > len(missing) {
			end = len(missing)
		}
		batchTracks, err := fetchWYSongDetailsBatch(ctx, missing[i:end], cookie)
		if err != nil {
			// 容错：部分批次失败不影响已拿到的曲目
			continue
		}
		for _, bt := range batchTracks {
			if id, err := strconv.ParseInt(bt.ID, 10, 64); err == nil {
				known[id] = bt
			}
		}
	}

	var ordered []WYTrack
	if len(resp.Playlist.TrackIDs) > 0 {
		ordered = make([]WYTrack, 0, len(resp.Playlist.TrackIDs))
		for _, item := range resp.Playlist.TrackIDs {
			if t, ok := known[item.ID]; ok && t.Name != "" {
				ordered = append(ordered, t)
			}
		}
	} else {
		ordered = make([]WYTrack, 0, len(resp.Playlist.Tracks))
		for _, rt := range resp.Playlist.Tracks {
			t := convertWYTrack(rt)
			if t.Name != "" {
				ordered = append(ordered, t)
			}
		}
	}

	return &WYPlaylistDetail{
		ID:          strconv.FormatInt(resp.Playlist.ID, 10),
		Name:        strings.TrimSpace(resp.Playlist.Name),
		Description: strings.TrimSpace(resp.Playlist.Description),
		CoverImgURL: normalizeWYCover(resp.Playlist.CoverImgURL),
		TrackCount:  len(ordered),
		Tracks:      ordered,
	}, nil
}

// WYDiscoverItem 发现页榜单或精选歌单卡片项。
type WYDiscoverItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CoverURL   string `json:"cover_url"`
	Subtitle   string `json:"subtitle,omitempty"`
	PlayCount  int64  `json:"play_count,omitempty"`
	TrackCount int    `json:"track_count,omitempty"`
}

func normalizeWYCover(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "http://") {
		u = "https://" + strings.TrimPrefix(u, "http://")
	}
	if !strings.Contains(u, "param=") {
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "param=300y300"
	}
	return u
}

// FetchWYToplists 拉取网易云官方榜单列表（免登录）。
func FetchWYToplists(ctx context.Context, limit int) ([]WYDiscoverItem, error) {
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	var resp struct {
		Code int `json:"code"`
		List []struct {
			ID              int64  `json:"id"`
			Name            string `json:"name"`
			CoverImgURL     string `json:"coverImgUrl"`
			UpdateFrequency string `json:"updateFrequency"`
			PlayCount       int64  `json:"playCount"`
			TrackCount      int    `json:"trackCount"`
		} `json:"list"`
	}
	if err := nativeDo(ctx, "GET", "https://music.163.com/api/toplist", nil, wyHeaders(""), &resp); err != nil {
		return nil, fmt.Errorf("拉取官方榜单失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("官方榜单返回异常: %d", resp.Code)
	}
	out := make([]WYDiscoverItem, 0, min(len(resp.List), limit))
	for _, x := range resp.List {
		if x.ID == 0 || strings.TrimSpace(x.Name) == "" {
			continue
		}
		out = append(out, WYDiscoverItem{
			ID:         strconv.FormatInt(x.ID, 10),
			Name:       strings.TrimSpace(x.Name),
			CoverURL:   normalizeWYCover(x.CoverImgURL),
			Subtitle:   strings.TrimSpace(x.UpdateFrequency),
			PlayCount:  x.PlayCount,
			TrackCount: x.TrackCount,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// FetchWYFeaturedPlaylists 按分类拉取网易云热门精选歌单（免登录）。
func FetchWYFeaturedPlaylists(ctx context.Context, cat string, limit int) ([]WYDiscoverItem, error) {
	cat = strings.TrimSpace(cat)
	if cat == "" {
		cat = "全部"
	}
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	u := fmt.Sprintf("https://music.163.com/api/playlist/list?cat=%s&order=hot&limit=%d&offset=0", url.QueryEscape(cat), limit)
	var resp struct {
		Code      int `json:"code"`
		Playlists []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			CoverImgURL string `json:"coverImgUrl"`
			PlayCount   int64  `json:"playCount"`
			TrackCount  int    `json:"trackCount"`
			Creator     struct {
				Nickname string `json:"nickname"`
			} `json:"creator"`
		} `json:"playlists"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return nil, fmt.Errorf("拉取精选歌单失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("精选歌单返回异常: %d", resp.Code)
	}
	out := make([]WYDiscoverItem, 0, len(resp.Playlists))
	for _, x := range resp.Playlists {
		if x.ID == 0 || strings.TrimSpace(x.Name) == "" {
			continue
		}
		out = append(out, WYDiscoverItem{
			ID:         strconv.FormatInt(x.ID, 10),
			Name:       strings.TrimSpace(x.Name),
			CoverURL:   normalizeWYCover(x.CoverImgURL),
			Subtitle:   strings.TrimSpace(x.Creator.Nickname),
			PlayCount:  x.PlayCount,
			TrackCount: x.TrackCount,
		})
	}
	return out, nil
}

// SearchWYPlaylists 通过网易云公开云搜索接口按关键词搜索歌单（type=1000）。
func SearchWYPlaylists(ctx context.Context, keyword string, limit int) ([]WYDiscoverItem, error) {
	items, _, err := SearchWYPlaylistsPage(ctx, keyword, limit, 0)
	return items, err
}

// SearchWYPlaylistsPage 分页搜索网易云歌单，同时返回匹配总数。
func SearchWYPlaylistsPage(ctx context.Context, keyword string, limit, offset int) ([]WYDiscoverItem, int, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 12
	}
	if offset < 0 {
		offset = 0
	}
	u := fmt.Sprintf(
		"https://music.163.com/api/cloudsearch/pc?s=%s&type=1000&limit=%d&offset=%d",
		url.QueryEscape(keyword),
		limit,
		offset,
	)
	var resp struct {
		Code   int `json:"code"`
		Result struct {
			PlaylistCount int `json:"playlistCount"`
			Playlists []struct {
				ID          int64  `json:"id"`
				Name        string `json:"name"`
				CoverImgURL string `json:"coverImgUrl"`
				PlayCount   int64  `json:"playCount"`
				TrackCount  int    `json:"trackCount"`
				Creator     struct {
					Nickname string `json:"nickname"`
				} `json:"creator"`
			} `json:"playlists"`
		} `json:"result"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return nil, 0, fmt.Errorf("搜索网易云歌单失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, 0, fmt.Errorf("搜索网易云歌单返回异常: %d", resp.Code)
	}
	out := make([]WYDiscoverItem, 0, len(resp.Result.Playlists))
	for _, x := range resp.Result.Playlists {
		if x.ID == 0 || strings.TrimSpace(x.Name) == "" {
			continue
		}
		out = append(out, WYDiscoverItem{
			ID:         strconv.FormatInt(x.ID, 10),
			Name:       strings.TrimSpace(x.Name),
			CoverURL:   normalizeWYCover(x.CoverImgURL),
			Subtitle:   strings.TrimSpace(x.Creator.Nickname),
			PlayCount:  x.PlayCount,
			TrackCount: x.TrackCount,
		})
	}
	return out, resp.Result.PlaylistCount, nil
}

// FetchWYLyric 拉取网易云单曲的 LRC 歌词与中文翻译歌词（无需登录）。
func FetchWYLyric(ctx context.Context, songID string) (lrc string, tlrc string, err error) {
	songID = strings.TrimSpace(songID)
	if songID == "" {
		return "", "", fmt.Errorf("缺少歌曲 ID")
	}
	u := fmt.Sprintf("https://music.163.com/api/song/lyric?id=%s&lv=1&kv=1&tv=-1", url.QueryEscape(songID))
	var resp struct {
		Code int `json:"code"`
		Lrc  struct {
			Lyric string `json:"lyric"`
		} `json:"lrc"`
		Tlyric struct {
			Lyric string `json:"lyric"`
		} `json:"tlyric"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return "", "", fmt.Errorf("拉取歌词失败: %w", err)
	}
	if resp.Code != 200 {
		return "", "", fmt.Errorf("歌词接口返回异常: %d", resp.Code)
	}
	return resp.Lrc.Lyric, resp.Tlyric.Lyric, nil
}

// SearchWYSongMeta 按歌名与歌手在网易云公开接口匹配首条单曲的 ID 与专辑封面（用于补全非网易云/本地曲目的封面与歌词）。
func SearchWYSongMeta(ctx context.Context, name, singer string) (songID, picURL string, err error) {
	q := strings.TrimSpace(strings.TrimSpace(name) + " " + strings.TrimSpace(singer))
	if q == "" {
		return "", "", nil
	}
	u := fmt.Sprintf("https://music.163.com/api/cloudsearch/pc?s=%s&type=1&limit=1&offset=0", url.QueryEscape(q))
	var resp struct {
		Code   int `json:"code"`
		Result struct {
			Songs []wyRawTrack `json:"songs"`
		} `json:"result"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return "", "", err
	}
	if resp.Code != 200 || len(resp.Result.Songs) == 0 {
		return "", "", nil
	}
	s := resp.Result.Songs[0]
	if s.ID == 0 {
		return "", "", nil
	}
	t := convertWYTrack(s)
	return strconv.FormatInt(s.ID, 10), normalizeWYCover(t.PicURL), nil
}

// WYAlbumSummary 歌手页中的专辑摘要卡片。
type WYAlbumSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ArtistName  string `json:"artist_name,omitempty"`
	CoverURL    string `json:"cover_url"`
	PublishYear string `json:"publish_year,omitempty"`
	Size        int    `json:"size"`
}

// WYArtistDetail 网易云歌手详情（资料 + 热门单曲 + 专辑列表）。
type WYArtistDetail struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	AvatarURL string           `json:"avatar_url"`
	BriefDesc string           `json:"brief_desc,omitempty"`
	HotSongs  []WYTrack        `json:"hot_songs"`
	Albums    []WYAlbumSummary `json:"albums"`
}

// WYAlbumDetail 网易云专辑详情（资料 + 完整曲目表）。
type WYAlbumDetail struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ArtistID    string    `json:"artist_id,omitempty"`
	ArtistName  string    `json:"artist_name,omitempty"`
	CoverURL    string    `json:"cover_url"`
	Description string    `json:"description,omitempty"`
	PublishYear string    `json:"publish_year,omitempty"`
	Tracks      []WYTrack `json:"tracks"`
}

func formatWYYear(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("2006")
}

// SearchWYArtistID 按歌手名称搜索网易云歌手 ID。
func SearchWYArtistID(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("缺少歌手名称")
	}
	u := fmt.Sprintf("https://music.163.com/api/cloudsearch/pc?s=%s&type=100&limit=5&offset=0", url.QueryEscape(name))
	var resp struct {
		Code   int `json:"code"`
		Result struct {
			Artists []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"artists"`
		} `json:"result"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return "", fmt.Errorf("搜索歌手失败: %w", err)
	}
	if resp.Code != 200 || len(resp.Result.Artists) == 0 {
		return "", fmt.Errorf("未找到歌手「%s」", name)
	}
	for _, a := range resp.Result.Artists {
		if strings.EqualFold(strings.TrimSpace(a.Name), name) && a.ID > 0 {
			return strconv.FormatInt(a.ID, 10), nil
		}
	}
	if resp.Result.Artists[0].ID > 0 {
		return strconv.FormatInt(resp.Result.Artists[0].ID, 10), nil
	}
	return "", fmt.Errorf("未找到歌手「%s」", name)
}

// FetchWYArtistDetail 并发拉取网易云歌手详情、热门 50 首单曲与专辑列表。
func FetchWYArtistDetail(ctx context.Context, artistID string) (*WYArtistDetail, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return nil, fmt.Errorf("缺少歌手 ID")
	}
	var (
		detailErr error
		out       = &WYArtistDetail{
			ID:       artistID,
			HotSongs: []WYTrack{},
			Albums:   []WYAlbumSummary{},
		}
		wg sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		u := fmt.Sprintf("https://music.163.com/api/v1/artist/%s", url.PathEscape(artistID))
		var resp struct {
			Code   int `json:"code"`
			Artist struct {
				ID        int64  `json:"id"`
				Name      string `json:"name"`
				PicURL    string `json:"picUrl"`
				Img1v1URL string `json:"img1v1Url"`
				BriefDesc string `json:"briefDesc"`
			} `json:"artist"`
			HotSongs []wyRawTrack `json:"hotSongs"`
		}
		if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
			detailErr = fmt.Errorf("获取歌手信息失败: %w", err)
			return
		}
		if resp.Code != 200 {
			detailErr = fmt.Errorf("获取歌手信息返回异常: %d", resp.Code)
			return
		}
		out.Name = strings.TrimSpace(resp.Artist.Name)
		avatar := normalizeWYCover(resp.Artist.PicURL)
		if avatar == "" {
			avatar = normalizeWYCover(resp.Artist.Img1v1URL)
		}
		out.AvatarURL = avatar
		out.BriefDesc = strings.TrimSpace(resp.Artist.BriefDesc)
		songs := make([]WYTrack, 0, len(resp.HotSongs))
		for _, s := range resp.HotSongs {
			if s.ID == 0 {
				continue
			}
			t := convertWYTrack(s)
			t.PicURL = normalizeWYCover(t.PicURL)
			if t.Name != "" {
				songs = append(songs, t)
			}
		}
		out.HotSongs = songs
	}()
	go func() {
		defer wg.Done()
		u := fmt.Sprintf("https://music.163.com/api/artist/albums/%s?limit=24&offset=0", url.PathEscape(artistID))
		var resp struct {
			Code      int `json:"code"`
			HotAlbums []struct {
				ID          int64  `json:"id"`
				Name        string `json:"name"`
				PicURL      string `json:"picUrl"`
				PublishTime int64  `json:"publishTime"`
				Size        int    `json:"size"`
				Artist      struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"hotAlbums"`
		}
		if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil || resp.Code != 200 {
			return
		}
		albums := make([]WYAlbumSummary, 0, len(resp.HotAlbums))
		for _, a := range resp.HotAlbums {
			if a.ID == 0 || strings.TrimSpace(a.Name) == "" {
				continue
			}
			albums = append(albums, WYAlbumSummary{
				ID:          strconv.FormatInt(a.ID, 10),
				Name:        strings.TrimSpace(a.Name),
				ArtistName:  strings.TrimSpace(a.Artist.Name),
				CoverURL:    normalizeWYCover(a.PicURL),
				PublishYear: formatWYYear(a.PublishTime),
				Size:        a.Size,
			})
		}
		out.Albums = albums
	}()
	wg.Wait()
	if detailErr != nil {
		return nil, detailErr
	}
	return out, nil
}

// SearchWYAlbumID 按专辑名（与可选歌手名）搜索网易云专辑 ID。
func SearchWYAlbumID(ctx context.Context, albumName, singer string) (string, error) {
	albumName = strings.TrimSpace(albumName)
	singer = strings.TrimSpace(singer)
	if albumName == "" {
		return "", fmt.Errorf("缺少专辑名称")
	}
	q := albumName
	if singer != "" {
		q = albumName + " " + singer
	}
	u := fmt.Sprintf("https://music.163.com/api/cloudsearch/pc?s=%s&type=10&limit=5&offset=0", url.QueryEscape(q))
	var resp struct {
		Code   int `json:"code"`
		Result struct {
			Albums []struct {
				ID     int64  `json:"id"`
				Name   string `json:"name"`
				Artist struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"albums"`
		} `json:"result"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return "", fmt.Errorf("搜索专辑失败: %w", err)
	}
	if resp.Code != 200 || len(resp.Result.Albums) == 0 {
		return "", fmt.Errorf("未找到专辑「%s」", albumName)
	}
	for _, a := range resp.Result.Albums {
		if strings.EqualFold(strings.TrimSpace(a.Name), albumName) && a.ID > 0 {
			return strconv.FormatInt(a.ID, 10), nil
		}
	}
	if resp.Result.Albums[0].ID > 0 {
		return strconv.FormatInt(resp.Result.Albums[0].ID, 10), nil
	}
	return "", fmt.Errorf("未找到专辑「%s」", albumName)
}

// FetchWYAlbumDetail 拉取网易云专辑详情与完整曲目列表。
func FetchWYAlbumDetail(ctx context.Context, albumID string) (*WYAlbumDetail, error) {
	albumID = strings.TrimSpace(albumID)
	if albumID == "" {
		return nil, fmt.Errorf("缺少专辑 ID")
	}
	u := fmt.Sprintf("https://music.163.com/api/v1/album/%s", url.PathEscape(albumID))
	var resp struct {
		Code  int `json:"code"`
		Album struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			PicURL      string `json:"picUrl"`
			Description string `json:"description"`
			PublishTime int64  `json:"publishTime"`
			Artist      struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"album"`
		Songs []wyRawTrack `json:"songs"`
	}
	if err := nativeDo(ctx, "GET", u, nil, wyHeaders(""), &resp); err != nil {
		return nil, fmt.Errorf("获取专辑详情失败: %w", err)
	}
	if resp.Code != 200 {
		return nil, fmt.Errorf("获取专辑详情返回异常: %d", resp.Code)
	}
	cover := normalizeWYCover(resp.Album.PicURL)
	tracks := make([]WYTrack, 0, len(resp.Songs))
	for _, s := range resp.Songs {
		if s.ID == 0 {
			continue
		}
		t := convertWYTrack(s)
		t.PicURL = normalizeWYCover(t.PicURL)
		if t.PicURL == "" {
			t.PicURL = cover
		}
		if t.Album == "" {
			t.Album = strings.TrimSpace(resp.Album.Name)
		}
		if t.Name != "" {
			tracks = append(tracks, t)
		}
	}
	var artID string
	if resp.Album.Artist.ID > 0 {
		artID = strconv.FormatInt(resp.Album.Artist.ID, 10)
	}
	return &WYAlbumDetail{
		ID:          albumID,
		Name:        strings.TrimSpace(resp.Album.Name),
		ArtistID:    artID,
		ArtistName:  strings.TrimSpace(resp.Album.Artist.Name),
		CoverURL:    cover,
		Description: strings.TrimSpace(resp.Album.Description),
		PublishYear: formatWYYear(resp.Album.PublishTime),
		Tracks:      tracks,
	}, nil
}

func fetchWYSongDetailsBatch(ctx context.Context, ids []int64, cookie string) ([]WYTrack, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cItems := make([]map[string]int64, 0, len(ids))
	for _, id := range ids {
		cItems = append(cItems, map[string]int64{"id": id})
	}
	cJSON, err := json.Marshal(cItems)
	if err != nil {
		return nil, err
	}
	form := url.Values{"c": {string(cJSON)}}
	h := wyHeaders(cookie)
	h["Content-Type"] = "application/x-www-form-urlencoded"
	var resp struct {
		Code  int          `json:"code"`
		Songs []wyRawTrack `json:"songs"`
	}
	if err := nativeDo(ctx, "POST", "https://music.163.com/api/v3/song/detail", []byte(form.Encode()), h, &resp); err != nil {
		return nil, err
	}
	out := make([]WYTrack, 0, len(resp.Songs))
	for _, s := range resp.Songs {
		if s.ID != 0 {
			out = append(out, convertWYTrack(s))
		}
	}
	return out, nil
}

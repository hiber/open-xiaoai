package lxgo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

var (
	txMusicuURL     = "https://u.y.qq.com/cgi-bin/musicu.fcg"
	kwSearchBaseURL = "http://search.kuwo.cn/r.s"
)

// EntityTrack 为跨平台（wy/tx/kw）统一的专辑/作者详情单曲结构。
type EntityTrack struct {
	Source     string `json:"source"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Singer     string `json:"singer"`
	ArtistID   string `json:"artist_id,omitempty"`
	Album      string `json:"album,omitempty"`
	AlbumID    string `json:"album_id,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	PicURL     string `json:"pic_url,omitempty"`
}

// EntityAlbumSummary 为跨平台（wy/tx/kw）统一的专辑摘要结构。
type EntityAlbumSummary struct {
	Source      string `json:"source"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	ArtistName  string `json:"artist_name,omitempty"`
	CoverURL    string `json:"cover_url,omitempty"`
	PublishYear string `json:"publish_year,omitempty"`
	Size        int    `json:"size,omitempty"`
}

// EntityArtistDetail 为跨平台（wy/tx/kw）统一的歌手/作者详情。
type EntityArtistDetail struct {
	Source    string               `json:"source"`
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	AvatarURL string               `json:"avatar_url,omitempty"`
	BriefDesc string               `json:"brief_desc,omitempty"`
	HotSongs  []EntityTrack        `json:"hot_songs"`
	Albums    []EntityAlbumSummary `json:"albums"`
}

// EntityAlbumDetail 为跨平台（wy/tx/kw）统一的专辑详情。
type EntityAlbumDetail struct {
	Source      string        `json:"source"`
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	ArtistID    string        `json:"artist_id,omitempty"`
	ArtistName  string        `json:"artist_name,omitempty"`
	CoverURL    string        `json:"cover_url,omitempty"`
	Description string        `json:"description,omitempty"`
	PublishYear string        `json:"publish_year,omitempty"`
	Tracks      []EntityTrack `json:"tracks"`
}

func txAlbumCoverURL(albumMid string) string {
	albumMid = strings.TrimSpace(albumMid)
	if albumMid == "" {
		return ""
	}
	return "https://y.gtimg.cn/music/photo_new/T002R300x300M000" + albumMid + ".jpg"
}

func txSingerAvatarURL(singerMid string) string {
	singerMid = strings.TrimSpace(singerMid)
	if singerMid == "" {
		return ""
	}
	return "https://y.gtimg.cn/music/photo_new/T001R300x300M000" + singerMid + ".jpg"
}

func normalizeKWCover(raw, kind string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "https://") {
		return s
	}
	if strings.HasPrefix(s, "http://") {
		return "https://" + strings.TrimPrefix(s, "http://")
	}
	if kind == "starheads" {
		return "https://img4.kuwo.cn/star/starheads/" + strings.TrimLeft(s, "/")
	}
	return "https://img1.kuwo.cn/star/albumcover/" + strings.TrimLeft(s, "/")
}

func extractYear(dateStr string) string {
	s := strings.TrimSpace(dateStr)
	if len(s) >= 4 {
		y := s[:4]
		if _, err := strconv.Atoi(y); err == nil && y != "0000" {
			return y
		}
	}
	return ""
}

// ---------------- QQ 音乐 (tx) ----------------

type txRawSongInfo struct {
	ID       int64  `json:"id"`
	Mid      string `json:"mid"`
	Name     string `json:"name"`
	Interval int    `json:"interval"`
	Singer   []struct {
		Mid  string `json:"mid"`
		Name string `json:"name"`
	} `json:"singer"`
	Album struct {
		Mid  string `json:"mid"`
		Name string `json:"name"`
	} `json:"album"`
}

func convertTXSong(s txRawSongInfo, fallbackAlbum, fallbackAlbumMid string) EntityTrack {
	names := make([]string, 0, len(s.Singer))
	var artMid string
	for _, a := range s.Singer {
		if n := strings.TrimSpace(a.Name); n != "" {
			names = append(names, n)
		}
		if artMid == "" && strings.TrimSpace(a.Mid) != "" {
			artMid = strings.TrimSpace(a.Mid)
		}
	}
	alMid := strings.TrimSpace(s.Album.Mid)
	if alMid == "" {
		alMid = strings.TrimSpace(fallbackAlbumMid)
	}
	alName := strings.TrimSpace(s.Album.Name)
	if alName == "" {
		alName = strings.TrimSpace(fallbackAlbum)
	}
	return EntityTrack{
		Source:     "tx",
		ID:         strings.TrimSpace(s.Mid),
		Name:       cleanText(s.Name),
		Singer:     strings.Join(names, "、"),
		ArtistID:   artMid,
		Album:      cleanText(alName),
		AlbumID:    alMid,
		DurationMs: int64(s.Interval) * 1000,
		PicURL:     txAlbumCoverURL(alMid),
	}
}

func txHeaders() map[string]string {
	return map[string]string{
		"Content-Type": "application/json",
		"Referer":      "https://y.qq.com/",
	}
}

// SearchTXAlbums 按关键词搜索 QQ 音乐专辑列表。
func SearchTXAlbums(ctx context.Context, keyword string, limit int) ([]EntityAlbumSummary, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("缺少专辑关键词")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	payload, _ := json.Marshal(map[string]any{
		"comm": map[string]any{"ct": "19", "cv": "1859", "uin": "0"},
		"req": map[string]any{
			"method": "DoSearchForQQMusicDesktop",
			"module": "music.search.SearchCgiService",
			"param": map[string]any{
				"query":        keyword,
				"page_num":     1,
				"num_per_page": limit,
				"search_type":  2,
			},
		},
	})
	var resp struct {
		Req struct {
			Data struct {
				Body struct {
					Album struct {
						List []struct {
							AlbumMID   string `json:"albumMID"`
							AlbumName  string `json:"albumName"`
							SingerName string `json:"singerName"`
							PublicTime string `json:"publicTime"`
							SongCount  int    `json:"song_count"`
						} `json:"list"`
					} `json:"album"`
				} `json:"body"`
			} `json:"data"`
		} `json:"req"`
	}
	if err := nativeDo(ctx, "POST", txMusicuURL, payload, txHeaders(), &resp); err != nil {
		return nil, fmt.Errorf("QQ音乐搜索专辑失败: %w", err)
	}
	out := make([]EntityAlbumSummary, 0, len(resp.Req.Data.Body.Album.List))
	for _, a := range resp.Req.Data.Body.Album.List {
		mid := strings.TrimSpace(a.AlbumMID)
		name := cleanText(a.AlbumName)
		if mid == "" || name == "" {
			continue
		}
		out = append(out, EntityAlbumSummary{
			Source:      "tx",
			ID:          mid,
			Name:        name,
			ArtistName:  cleanText(a.SingerName),
			CoverURL:    txAlbumCoverURL(mid),
			PublishYear: extractYear(a.PublicTime),
			Size:        a.SongCount,
		})
	}
	return out, nil
}

// SearchTXAlbumMid 按专辑名（与可选歌手名）解析 QQ 音乐专辑 mid。
func SearchTXAlbumMid(ctx context.Context, albumName, singer string) (string, error) {
	albumName = strings.TrimSpace(albumName)
	singer = strings.TrimSpace(singer)
	if albumName == "" {
		return "", fmt.Errorf("缺少专辑名称")
	}
	q := albumName
	if singer != "" {
		q = albumName + " " + singer
	}
	list, err := SearchTXAlbums(ctx, q, 6)
	if err != nil || len(list) == 0 {
		if singer != "" {
			list, err = SearchTXAlbums(ctx, albumName, 6)
		}
		if err != nil || len(list) == 0 {
			return "", fmt.Errorf("未在QQ音乐找到专辑「%s」", albumName)
		}
	}
	for _, a := range list {
		if strings.EqualFold(a.Name, albumName) {
			return a.ID, nil
		}
	}
	return list[0].ID, nil
}

// FetchTXAlbumDetail 拉取 QQ 音乐专辑详情及曲目列表（最多 100 集）。
func FetchTXAlbumDetail(ctx context.Context, albumMid string) (*EntityAlbumDetail, error) {
	albumMid = strings.TrimSpace(albumMid)
	if albumMid == "" {
		return nil, fmt.Errorf("缺少QQ音乐专辑 ID")
	}
	payload, _ := json.Marshal(map[string]any{
		"comm": map[string]any{"ct": 24, "cv": 10000},
		"albumInfo": map[string]any{
			"module": "music.musichallAlbum.AlbumInfoServer",
			"method": "GetAlbumDetail",
			"param":  map[string]any{"albumMid": albumMid},
		},
		"albumSongs": map[string]any{
			"module": "music.musichallAlbum.AlbumSongList",
			"method": "GetAlbumSongList",
			"param":  map[string]any{"albumMid": albumMid, "begin": 0, "num": 100, "order": 2},
		},
	})
	var resp struct {
		AlbumInfo struct {
			Data struct {
				BasicInfo struct {
					AlbumName   string `json:"albumName"`
					PublishDate string `json:"publishDate"`
					Desc        string `json:"desc"`
				} `json:"basicInfo"`
				Singer struct {
					SingerList []struct {
						Mid  string `json:"mid"`
						Name string `json:"name"`
					} `json:"singerList"`
				} `json:"singer"`
			} `json:"data"`
		} `json:"albumInfo"`
		AlbumSongs struct {
			Data struct {
				SongList []struct {
					SongInfo txRawSongInfo `json:"songInfo"`
				} `json:"songList"`
			} `json:"data"`
		} `json:"albumSongs"`
	}
	if err := nativeDo(ctx, "POST", txMusicuURL, payload, txHeaders(), &resp); err != nil {
		return nil, fmt.Errorf("获取QQ音乐专辑详情失败: %w", err)
	}
	bi := resp.AlbumInfo.Data.BasicInfo
	alName := cleanText(bi.AlbumName)
	var artID, artName string
	if len(resp.AlbumInfo.Data.Singer.SingerList) > 0 {
		artID = strings.TrimSpace(resp.AlbumInfo.Data.Singer.SingerList[0].Mid)
		artName = cleanText(resp.AlbumInfo.Data.Singer.SingerList[0].Name)
	}
	tracks := make([]EntityTrack, 0, len(resp.AlbumSongs.Data.SongList))
	for _, item := range resp.AlbumSongs.Data.SongList {
		if strings.TrimSpace(item.SongInfo.Mid) == "" {
			continue
		}
		t := convertTXSong(item.SongInfo, alName, albumMid)
		if t.Name != "" {
			tracks = append(tracks, t)
		}
	}
	if alName == "" && len(tracks) == 0 {
		return nil, fmt.Errorf("未找到QQ音乐专辑(%s)", albumMid)
	}
	if alName == "" && len(tracks) > 0 {
		alName = tracks[0].Album
	}
	if artName == "" && len(tracks) > 0 {
		artName = tracks[0].Singer
		artID = tracks[0].ArtistID
	}
	return &EntityAlbumDetail{
		Source:      "tx",
		ID:          albumMid,
		Name:        alName,
		ArtistID:    artID,
		ArtistName:  artName,
		CoverURL:    txAlbumCoverURL(albumMid),
		Description: cleanText(bi.Desc),
		PublishYear: extractYear(bi.PublishDate),
		Tracks:      tracks,
	}, nil
}

// SearchTXArtistMid 按歌手/作者名解析 QQ 音乐 singerMid。
func SearchTXArtistMid(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("缺少作者名称")
	}
	payload, _ := json.Marshal(map[string]any{
		"comm": map[string]any{"ct": "19", "cv": "1859", "uin": "0"},
		"songs": map[string]any{
			"method": "DoSearchForQQMusicDesktop",
			"module": "music.search.SearchCgiService",
			"param":  map[string]any{"query": name, "page_num": 1, "num_per_page": 10, "search_type": 0},
		},
		"albums": map[string]any{
			"method": "DoSearchForQQMusicDesktop",
			"module": "music.search.SearchCgiService",
			"param":  map[string]any{"query": name, "page_num": 1, "num_per_page": 6, "search_type": 2},
		},
	})
	var resp struct {
		Songs struct {
			Data struct {
				Body struct {
					Song struct {
						List []txRawSongInfo `json:"list"`
					} `json:"song"`
				} `json:"body"`
			} `json:"data"`
		} `json:"songs"`
		Albums struct {
			Data struct {
				Body struct {
					Album struct {
						List []struct {
							SingerMID  string `json:"singerMID"`
							SingerName string `json:"singerName"`
						} `json:"list"`
					} `json:"album"`
				} `json:"body"`
			} `json:"data"`
		} `json:"albums"`
	}
	if err := nativeDo(ctx, "POST", txMusicuURL, payload, txHeaders(), &resp); err != nil {
		return "", fmt.Errorf("QQ音乐搜索作者失败: %w", err)
	}
	var fallbackMid string
	for _, s := range resp.Songs.Data.Body.Song.List {
		for _, a := range s.Singer {
			mid := strings.TrimSpace(a.Mid)
			an := cleanText(a.Name)
			if mid == "" {
				continue
			}
			if strings.EqualFold(an, name) {
				return mid, nil
			}
			if fallbackMid == "" && strings.Contains(strings.ToLower(an), strings.ToLower(name)) {
				fallbackMid = mid
			}
		}
	}
	for _, al := range resp.Albums.Data.Body.Album.List {
		mid := strings.TrimSpace(al.SingerMID)
		an := cleanText(al.SingerName)
		if mid == "" {
			continue
		}
		if strings.EqualFold(an, name) {
			return mid, nil
		}
		if fallbackMid == "" {
			fallbackMid = mid
		}
	}
	if fallbackMid != "" {
		return fallbackMid, nil
	}
	return "", fmt.Errorf("未在QQ音乐找到作者「%s」", name)
}

// FetchTXArtistDetail 拉取 QQ 音乐作者/歌手详情、热门曲目与专辑列表。
func FetchTXArtistDetail(ctx context.Context, singerMid string) (*EntityArtistDetail, error) {
	singerMid = strings.TrimSpace(singerMid)
	if singerMid == "" {
		return nil, fmt.Errorf("缺少QQ音乐作者 ID")
	}
	payload, _ := json.Marshal(map[string]any{
		"comm": map[string]any{"ct": 24, "cv": 10000},
		"detail": map[string]any{
			"module": "music.musichallSinger.SingerInfoInter",
			"method": "GetSingerDetail",
			"param":  map[string]any{"singer_mids": []string{singerMid}, "ex_singer": 1, "pic": 1},
		},
		"songs": map[string]any{
			"module": "musichall.song_list_server",
			"method": "GetSingerSongList",
			"param":  map[string]any{"singerMid": singerMid, "begin": 0, "num": 50, "order": 1},
		},
		"albums": map[string]any{
			"module": "music.musichallAlbum.AlbumListServer",
			"method": "GetAlbumList",
			"param":  map[string]any{"singerMid": singerMid, "order": 0, "begin": 0, "num": 30, "songNumTag": 0, "singerID": 0},
		},
	})
	var resp struct {
		Detail struct {
			Data struct {
				SingerList []struct {
					BasicInfo struct {
						Mid  string `json:"singer_mid"`
						Name string `json:"name"`
					} `json:"basic_info"`
					ExInfo struct {
						Desc string `json:"desc"`
					} `json:"ex_info"`
				} `json:"singer_list"`
			} `json:"data"`
		} `json:"detail"`
		Songs struct {
			Data struct {
				SongList []struct {
					SongInfo txRawSongInfo `json:"songInfo"`
				} `json:"songList"`
			} `json:"data"`
		} `json:"songs"`
		Albums struct {
			Data struct {
				AlbumList []struct {
					AlbumMid    string `json:"albumMid"`
					AlbumName   string `json:"albumName"`
					SingerName  string `json:"singerName"`
					PublishDate string `json:"publishDate"`
					TotalNum    int    `json:"totalNum"`
				} `json:"albumList"`
			} `json:"data"`
		} `json:"albums"`
	}
	if err := nativeDo(ctx, "POST", txMusicuURL, payload, txHeaders(), &resp); err != nil {
		return nil, fmt.Errorf("获取QQ音乐作者详情失败: %w", err)
	}
	var name, desc string
	if len(resp.Detail.Data.SingerList) > 0 {
		name = cleanText(resp.Detail.Data.SingerList[0].BasicInfo.Name)
		desc = cleanText(resp.Detail.Data.SingerList[0].ExInfo.Desc)
	}
	songs := make([]EntityTrack, 0, len(resp.Songs.Data.SongList))
	for _, item := range resp.Songs.Data.SongList {
		if strings.TrimSpace(item.SongInfo.Mid) == "" {
			continue
		}
		t := convertTXSong(item.SongInfo, "", "")
		if t.Name != "" {
			songs = append(songs, t)
		}
	}
	albums := make([]EntityAlbumSummary, 0, len(resp.Albums.Data.AlbumList))
	for _, a := range resp.Albums.Data.AlbumList {
		mid := strings.TrimSpace(a.AlbumMid)
		an := cleanText(a.AlbumName)
		if mid == "" || an == "" {
			continue
		}
		albums = append(albums, EntityAlbumSummary{
			Source:      "tx",
			ID:          mid,
			Name:        an,
			ArtistName:  cleanText(a.SingerName),
			CoverURL:    txAlbumCoverURL(mid),
			PublishYear: extractYear(a.PublishDate),
			Size:        a.TotalNum,
		})
	}
	if name == "" && len(songs) == 0 && len(albums) == 0 {
		return nil, fmt.Errorf("未找到QQ音乐作者(%s)", singerMid)
	}
	if name == "" && len(songs) > 0 {
		name = songs[0].Singer
	}
	return &EntityArtistDetail{
		Source:    "tx",
		ID:        singerMid,
		Name:      name,
		AvatarURL: txSingerAvatarURL(singerMid),
		BriefDesc: desc,
		HotSongs:  songs,
		Albums:    albums,
	}, nil
}

// ---------------- 酷我音乐 (kw) ----------------

func kwURL(params map[string]string) string {
	q := url.Values{}
	q.Set("encoding", "utf8")
	q.Set("rformat", "json")
	q.Set("mobi", "1")
	for k, v := range params {
		q.Set(k, v)
	}
	return kwSearchBaseURL + "?" + q.Encode()
}

// SearchKWAlbums 按关键词搜索酷我音乐专辑列表。
func SearchKWAlbums(ctx context.Context, keyword string, limit int) ([]EntityAlbumSummary, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("缺少专辑关键词")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	u := kwURL(map[string]string{
		"client": "kt",
		"ft":     "album",
		"all":    keyword,
		"pn":     "0",
		"rn":     strconv.Itoa(limit),
	})
	var resp struct {
		AlbumList []struct {
			AlbumID string `json:"albumid"`
			Name    string `json:"name"`
			Artist  string `json:"artist"`
			Pic     string `json:"pic"`
			HTSImg  string `json:"hts_pic"`
			Pub     string `json:"pub"`
			SongNum string `json:"musiccnt"`
		} `json:"albumlist"`
	}
	if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("酷我搜索专辑失败: %w", err)
	}
	out := make([]EntityAlbumSummary, 0, len(resp.AlbumList))
	for _, a := range resp.AlbumList {
		id := strings.TrimSpace(a.AlbumID)
		name := cleanText(a.Name)
		if id == "" || name == "" {
			continue
		}
		cover := normalizeKWCover(a.HTSImg, "albumcover")
		if cover == "" {
			cover = normalizeKWCover(a.Pic, "albumcover")
		}
		sz, _ := strconv.Atoi(strings.TrimSpace(a.SongNum))
		out = append(out, EntityAlbumSummary{
			Source:      "kw",
			ID:          id,
			Name:        name,
			ArtistName:  strings.ReplaceAll(cleanText(a.Artist), "&", "、"),
			CoverURL:    cover,
			PublishYear: extractYear(a.Pub),
			Size:        sz,
		})
	}
	return out, nil
}

// SearchKWAlbumID 按专辑名（与可选歌手名）解析酷我专辑 ID。
func SearchKWAlbumID(ctx context.Context, albumName, singer string) (string, error) {
	albumName = strings.TrimSpace(albumName)
	singer = strings.TrimSpace(singer)
	if albumName == "" {
		return "", fmt.Errorf("缺少专辑名称")
	}
	q := albumName
	if singer != "" {
		q = albumName + " " + singer
	}
	list, err := SearchKWAlbums(ctx, q, 6)
	if err != nil || len(list) == 0 {
		if singer != "" {
			list, err = SearchKWAlbums(ctx, albumName, 6)
		}
		if err != nil || len(list) == 0 {
			return "", fmt.Errorf("未在酷我找到专辑「%s」", albumName)
		}
	}
	for _, a := range list {
		if strings.EqualFold(a.Name, albumName) {
			return a.ID, nil
		}
	}
	return list[0].ID, nil
}

// FetchKWAlbumDetail 拉取酷我专辑详情及曲目列表（最多 100 集）。
func FetchKWAlbumDetail(ctx context.Context, albumID string) (*EntityAlbumDetail, error) {
	albumID = strings.TrimSpace(albumID)
	if albumID == "" {
		return nil, fmt.Errorf("缺少酷我专辑 ID")
	}
	u := kwURL(map[string]string{
		"stype":              "albuminfo",
		"albumid":            albumID,
		"pn":                 "0",
		"rn":                 "100",
		"show_copyright_off": "1",
	})
	var resp struct {
		AlbumID   string `json:"albumid"`
		Name      string `json:"name"`
		Artist    string `json:"artist"`
		ArtistID  string `json:"artistid"`
		Info      string `json:"info"`
		Pub       string `json:"pub"`
		Img       string `json:"img"`
		HTSImg    string `json:"hts_img"`
		MusicList []struct {
			ID       string `json:"id"`
			RID      string `json:"musicrid"`
			Name     string `json:"name"`
			Artist   string `json:"artist"`
			ArtistID string `json:"artistid"`
			Duration string `json:"duration"`
		} `json:"musiclist"`
	}
	if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
		return nil, fmt.Errorf("获取酷我专辑详情失败: %w", err)
	}
	cover := normalizeKWCover(resp.HTSImg, "albumcover")
	if cover == "" {
		cover = normalizeKWCover(resp.Img, "albumcover")
	}
	alName := cleanText(resp.Name)
	artName := strings.ReplaceAll(cleanText(resp.Artist), "&", "、")
	artID := strings.TrimSpace(resp.ArtistID)
	tracks := make([]EntityTrack, 0, len(resp.MusicList))
	for _, m := range resp.MusicList {
		mid := strings.TrimPrefix(strings.TrimSpace(m.RID), "MUSIC_")
		if mid == "" {
			mid = strings.TrimSpace(m.ID)
		}
		if mid == "" {
			continue
		}
		dur, _ := strconv.Atoi(strings.TrimSpace(m.Duration))
		singer := strings.ReplaceAll(cleanText(m.Artist), "&", "、")
		if singer == "" {
			singer = artName
		}
		aid := strings.TrimSpace(m.ArtistID)
		if aid == "" {
			aid = artID
		}
		tracks = append(tracks, EntityTrack{
			Source:     "kw",
			ID:         mid,
			Name:       cleanText(m.Name),
			Singer:     singer,
			ArtistID:   aid,
			Album:      alName,
			AlbumID:    albumID,
			DurationMs: int64(dur) * 1000,
			PicURL:     cover,
		})
	}
	if alName == "" && len(tracks) == 0 {
		return nil, fmt.Errorf("未找到酷我专辑(%s)", albumID)
	}
	return &EntityAlbumDetail{
		Source:      "kw",
		ID:          albumID,
		Name:        alName,
		ArtistID:    artID,
		ArtistName:  artName,
		CoverURL:    cover,
		Description: cleanText(resp.Info),
		PublishYear: extractYear(resp.Pub),
		Tracks:      tracks,
	}, nil
}

// SearchKWArtistID 按作者/歌手名解析酷我 artistid。
func SearchKWArtistID(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("缺少作者名称")
	}
	u := kwURL(map[string]string{
		"client": "kt",
		"ft":     "artist",
		"all":    name,
		"pn":     "0",
		"rn":     "6",
	})
	var resp struct {
		AbsList []struct {
			ArtistID string `json:"ARTISTID"`
			Artist   string `json:"ARTIST"`
		} `json:"abslist"`
	}
	if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
		return "", fmt.Errorf("酷我搜索作者失败: %w", err)
	}
	if len(resp.AbsList) == 0 {
		return "", fmt.Errorf("未在酷我找到作者「%s」", name)
	}
	for _, a := range resp.AbsList {
		if strings.EqualFold(cleanText(a.Artist), name) && strings.TrimSpace(a.ArtistID) != "" {
			return strings.TrimSpace(a.ArtistID), nil
		}
	}
	if id := strings.TrimSpace(resp.AbsList[0].ArtistID); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("未在酷我找到作者「%s」", name)
}

// FetchKWArtistDetail 并发拉取酷我作者/歌手详情、热门曲目与专辑列表。
func FetchKWArtistDetail(ctx context.Context, artistID string) (*EntityArtistDetail, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return nil, fmt.Errorf("缺少酷我作者 ID")
	}
	out := &EntityArtistDetail{
		Source:   "kw",
		ID:       artistID,
		HotSongs: []EntityTrack{},
		Albums:   []EntityAlbumSummary{},
	}
	var (
		wg      sync.WaitGroup
		infoErr error
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		u := kwURL(map[string]string{"stype": "artistinfo", "artistid": artistID})
		var resp struct {
			Name   string `json:"name"`
			Desc   string `json:"desc"`
			Pic    string `json:"pic"`
			HTSPic string `json:"hts_pic"`
		}
		if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
			infoErr = err
			return
		}
		out.Name = cleanText(resp.Name)
		out.BriefDesc = cleanText(resp.Desc)
		avatar := normalizeKWCover(resp.HTSPic, "starheads")
		if avatar == "" {
			avatar = normalizeKWCover(resp.Pic, "starheads")
		}
		out.AvatarURL = avatar
	}()
	go func() {
		defer wg.Done()
		u := kwURL(map[string]string{
			"stype":              "artist2music",
			"artistid":           artistID,
			"pn":                 "0",
			"rn":                 "50",
			"show_copyright_off": "1",
		})
		var resp struct {
			Artist    string `json:"artist"`
			MusicList []struct {
				RID      string `json:"musicrid"`
				Name     string `json:"name"`
				Artist   string `json:"artist"`
				Album    string `json:"album"`
				AlbumID  string `json:"albumid"`
				Duration string `json:"duration"`
				Pic      string `json:"web_albumpic_short"`
			} `json:"musiclist"`
		}
		if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
			return
		}
		if out.Name == "" {
			out.Name = cleanText(resp.Artist)
		}
		songs := make([]EntityTrack, 0, len(resp.MusicList))
		for _, m := range resp.MusicList {
			mid := strings.TrimPrefix(strings.TrimSpace(m.RID), "MUSIC_")
			if mid == "" {
				continue
			}
			dur, _ := strconv.Atoi(strings.TrimSpace(m.Duration))
			songs = append(songs, EntityTrack{
				Source:     "kw",
				ID:         mid,
				Name:       cleanText(m.Name),
				Singer:     strings.ReplaceAll(cleanText(m.Artist), "&", "、"),
				ArtistID:   artistID,
				Album:      cleanText(m.Album),
				AlbumID:    strings.TrimSpace(m.AlbumID),
				DurationMs: int64(dur) * 1000,
				PicURL:     normalizeKWCover(m.Pic, "albumcover"),
			})
		}
		out.HotSongs = songs
	}()
	go func() {
		defer wg.Done()
		u := kwURL(map[string]string{
			"stype":    "albumlist",
			"artistid": artistID,
			"pn":       "0",
			"rn":       "30",
		})
		var resp struct {
			AlbumList []struct {
				AlbumID string `json:"albumid"`
				Name    string `json:"name"`
				Artist  string `json:"artist"`
				Pic     string `json:"pic"`
				HTSImg  string `json:"hts_pic"`
				Pub     string `json:"pub"`
				SongNum string `json:"musiccnt"`
			} `json:"albumlist"`
		}
		if err := nativeDo(ctx, "GET", u, nil, nil, &resp); err != nil {
			return
		}
		albums := make([]EntityAlbumSummary, 0, len(resp.AlbumList))
		for _, a := range resp.AlbumList {
			id := strings.TrimSpace(a.AlbumID)
			an := cleanText(a.Name)
			if id == "" || an == "" {
				continue
			}
			cover := normalizeKWCover(a.HTSImg, "albumcover")
			if cover == "" {
				cover = normalizeKWCover(a.Pic, "albumcover")
			}
			sz, _ := strconv.Atoi(strings.TrimSpace(a.SongNum))
			albums = append(albums, EntityAlbumSummary{
				Source:      "kw",
				ID:          id,
				Name:        an,
				ArtistName:  strings.ReplaceAll(cleanText(a.Artist), "&", "、"),
				CoverURL:    cover,
				PublishYear: extractYear(a.Pub),
				Size:        sz,
			})
		}
		out.Albums = albums
	}()
	wg.Wait()
	if out.Name == "" && len(out.HotSongs) == 0 && len(out.Albums) == 0 {
		if infoErr != nil {
			return nil, fmt.Errorf("获取酷我作者详情失败: %w", infoErr)
		}
		return nil, fmt.Errorf("未找到酷我作者(%s)", artistID)
	}
	return out, nil
}

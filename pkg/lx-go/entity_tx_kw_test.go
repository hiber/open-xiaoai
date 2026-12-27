package lxgo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTXAlbumAndArtistDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if _, ok := body["albumInfo"]; ok {
			_, _ = w.Write([]byte(`{
				"albumInfo":{"data":{
					"basicInfo":{"albumName":"凯叔西游记 第二部","publishDate":"2018-08-11","desc":"经典儿童故事"},
					"singer":{"singerList":[{"mid":"004RS3O44bDPWX","name":"凯叔讲故事"}]}
				}},
				"albumSongs":{"data":{"songList":[
					{"songInfo":{"id":101,"mid":"001FFfr22R2YwC","name":"第二部01 三打白骨精（上）","interval":420,"singer":[{"mid":"004RS3O44bDPWX","name":"凯叔讲故事"}],"album":{"mid":"002EyxqT183G5P","name":"凯叔西游记 第二部"}}}
				]}}
			}`))
			return
		}
		if _, ok := body["detail"]; ok {
			_, _ = w.Write([]byte(`{
				"detail":{"data":{"singer_list":[{"basic_info":{"singer_mid":"004RS3O44bDPWX","name":"凯叔讲故事"},"ex_info":{"desc":"中国第一讲故事品牌"}}]}},
				"songs":{"data":{"songList":[{"songInfo":{"id":202,"mid":"000GeSCx3Wua6Q","name":"小绵羊","interval":180,"singer":[{"mid":"004RS3O44bDPWX","name":"凯叔讲故事"}],"album":{"mid":"001xSyjT4NhWre","name":"凯叔讲故事"}}}]}},
				"albums":{"data":{"albumList":[{"albumMid":"002EyxqT183G5P","albumName":"凯叔西游记 第二部","singerName":"凯叔讲故事","publishDate":"2018-08-11","totalNum":13}]}}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"req":{"data":{"body":{"album":{"list":[{"albumMID":"002EyxqT183G5P","albumName":"凯叔西游记 第二部","singerName":"凯叔讲故事","publicTime":"2018-08-11","song_count":13}]}}}}
		}`))
	}))
	defer srv.Close()

	old := txMusicuURL
	txMusicuURL = srv.URL
	defer func() { txMusicuURL = old }()

	ctx := context.Background()
	albums, err := SearchTXAlbums(ctx, "凯叔西游记", 5)
	if err != nil || len(albums) != 1 || albums[0].Source != "tx" || albums[0].ID != "002EyxqT183G5P" {
		t.Fatalf("SearchTXAlbums unexpected: %+v, err=%v", albums, err)
	}
	al, err := FetchTXAlbumDetail(ctx, "002EyxqT183G5P")
	if err != nil || al.Name != "凯叔西游记 第二部" || len(al.Tracks) != 1 || al.Tracks[0].Source != "tx" {
		t.Fatalf("FetchTXAlbumDetail unexpected: %+v, err=%v", al, err)
	}
	if !strings.HasPrefix(al.CoverURL, "https://y.gtimg.cn/") {
		t.Fatalf("expected https cover, got %s", al.CoverURL)
	}
	art, err := FetchTXArtistDetail(ctx, "004RS3O44bDPWX")
	if err != nil || art.Name != "凯叔讲故事" || len(art.HotSongs) != 1 || len(art.Albums) != 1 {
		t.Fatalf("FetchTXArtistDetail unexpected: %+v, err=%v", art, err)
	}
}

func TestKWAlbumAndArtistDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case q.Get("ft") == "album":
			_, _ = w.Write([]byte(`{"albumlist":[{"albumid":"22134209","name":"龙凯叔叔讲故事","artist":"龙凯叔叔","pic":"120/1/2/3.jpg","pub":"2021-08-10","musiccnt":"12"}]}`))
		case q.Get("ft") == "artist":
			_, _ = w.Write([]byte(`{"abslist":[{"ARTISTID":"8051227","ARTIST":"龙凯叔叔讲故事"}]}`))
		case q.Get("stype") == "albuminfo":
			_, _ = w.Write([]byte(`{"albumid":"22134209","name":"龙凯叔叔说寓言","artist":"龙凯叔叔讲故事","artistid":"8051227","info":"寓言故事集","pub":"2021-08-10","hts_img":"https://img1.kuwo.cn/star/albumcover/120/a.jpg","musiclist":[{"musicrid":"MUSIC_187799317","name":"船主与船夫","artist":"龙凯叔叔讲故事","artistid":"8051227","duration":"210"}]}`))
		case q.Get("stype") == "artistinfo":
			_, _ = w.Write([]byte(`{"name":"龙凯叔叔讲故事","desc":"儿童故事主播","hts_pic":"https://img4.kuwo.cn/star/starheads/240/a.jpg"}`))
		case q.Get("stype") == "artist2music":
			_, _ = w.Write([]byte(`{"artist":"龙凯叔叔讲故事","musiclist":[{"musicrid":"187799317","name":"船主与船夫","artist":"龙凯叔叔讲故事","album":"龙凯叔叔说寓言","albumid":"22134209","duration":"210","web_albumpic_short":"120/a.jpg"}]}`))
		case q.Get("stype") == "albumlist":
			_, _ = w.Write([]byte(`{"albumlist":[{"albumid":"22134209","name":"龙凯叔叔说寓言","artist":"龙凯叔叔讲故事","pic":"http://img1.kuwo.cn/star/albumcover/120/a.jpg","pub":"2021-08-10","musiccnt":"12"}]}`))
		}
	}))
	defer srv.Close()

	old := kwSearchBaseURL
	kwSearchBaseURL = srv.URL
	defer func() { kwSearchBaseURL = old }()

	ctx := context.Background()
	albums, err := SearchKWAlbums(ctx, "龙凯叔叔", 5)
	if err != nil || len(albums) != 1 || !strings.HasPrefix(albums[0].CoverURL, "https://img1.kuwo.cn/star/albumcover/") {
		t.Fatalf("SearchKWAlbums unexpected: %+v, err=%v", albums, err)
	}
	al, err := FetchKWAlbumDetail(ctx, "22134209")
	if err != nil || len(al.Tracks) != 1 || al.Tracks[0].ID != "187799317" || al.Tracks[0].Source != "kw" {
		t.Fatalf("FetchKWAlbumDetail unexpected: %+v, err=%v", al, err)
	}
	aid, err := SearchKWArtistID(ctx, "龙凯叔叔讲故事")
	if err != nil || aid != "8051227" {
		t.Fatalf("SearchKWArtistID unexpected: %s, err=%v", aid, err)
	}
	art, err := FetchKWArtistDetail(ctx, aid)
	if err != nil || art.Name != "龙凯叔叔讲故事" || len(art.HotSongs) != 1 || len(art.Albums) != 1 || !strings.HasPrefix(art.Albums[0].CoverURL, "https://") {
		t.Fatalf("FetchKWArtistDetail unexpected: %+v, err=%v", art, err)
	}
}

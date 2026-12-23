package lxgo

import "testing"

func TestParseWYPlaylistID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"3778678", "3778678"},
		{"https://music.163.com/#/playlist?id=3778678", "3778678"},
		{"https://y.music.163.com/m/playlist?id=12345678&userid=999", "12345678"},
		{"分享歌单 https://music.163.com/playlist?id=888999&uct2=abc (@网易云音乐)", "888999"},
		{"https://music.163.com/playlist/777666", "777666"},
		{"invalid", ""},
	}
	for _, tc := range cases {
		if got := ParseWYPlaylistID(tc.in); got != tc.want {
			t.Errorf("ParseWYPlaylistID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseWYUserID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"123456", "123456"},
		{"https://music.163.com/#/user/home?id=123456", "123456"},
		{"https://y.music.163.com/m/user?id=654321&dlt=0846", "654321"},
		{"https://music.163.com/user/home/998877", "998877"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ParseWYUserID(tc.in); got != tc.want {
			t.Errorf("ParseWYUserID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

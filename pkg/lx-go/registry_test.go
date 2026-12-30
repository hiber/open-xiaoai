package lxgo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestParseScriptName(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "bang comment",
			src:  "/*!\n * @name 墨澜聚合音源\n * @description xxx\n */\nconst a = 1",
			want: "墨澜聚合音源",
		},
		{
			name: "jsdoc comment",
			src:  "/**\n * @name HYWmusic_beta_公益测试\n * @version v0.74.0\n */\n'use strict'",
			want: "HYWmusic_beta_公益测试",
		},
		{
			name: "no name",
			src:  "const a = 1",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseScriptName(c.src); got != c.want {
				t.Fatalf("parseScriptName() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSelfTestSourcePassesWhenSearchReturnsResults(t *testing.T) {
	engine := mustEngine(t, "ok-search", `
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async ({ info }) => [{ name: info.keyword, source: 'wy' }]);
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['search'] } } });
	`)
	ok, info := selfTestSource(engine)
	if !ok {
		t.Fatalf("expected self-test to pass, got info: %s", info)
	}
}

func TestSelfTestSourceFailsWhenSearchErrors(t *testing.T) {
	engine := mustEngine(t, "bad-search", `
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async () => { throw new Error('upstream down'); });
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['search'] } } });
	`)
	ok, info := selfTestSource(engine)
	if ok {
		t.Fatalf("expected self-test to fail, got info: %s", info)
	}
	if info == "" {
		t.Fatal("expected a non-empty failure message")
	}
}

func TestSelfTestSourceFailsWhenSearchReturnsEmpty(t *testing.T) {
	engine := mustEngine(t, "empty-search", `
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async () => []);
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['search'] } } });
	`)
	ok, _ := selfTestSource(engine)
	if ok {
		t.Fatal("expected self-test to fail on empty result")
	}
}

func TestSelfTestSourceFallsBackToMusicURLForWY(t *testing.T) {
	engine := mustEngine(t, "musicurl-only", `
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async ({ info }) => 'https://example.com/' + info.musicInfo.id + '.mp3');
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['musicUrl'] } } });
	`)
	ok, info := selfTestSource(engine)
	if !ok {
		t.Fatalf("expected musicUrl fallback self-test to pass, got info: %s", info)
	}
}

func TestSelfTestSourceSkippedWhenNeitherActionSupported(t *testing.T) {
	engine := mustEngine(t, "no-testable-action", `
		const { send, EVENT_NAMES } = globalThis.lx;
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['lyric'] } } });
	`)
	ok, _ := selfTestSource(engine)
	if !ok {
		t.Fatal("expected self-test to be skipped (pass-through) when neither search nor wy musicUrl is supported")
	}
}

func TestResolveURLSkipsDead404AndFollowsRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dead":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>404</html>"))
		case "/redir":
			http.Redirect(w, r, "/real.mp3", http.StatusFound)
		case "/real.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("ID3"))
		}
	}))
	defer srv.Close()

	deadEng := mustEngine(t, "dead-src", fmt.Sprintf(`
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async () => %q);
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['musicUrl'] } } });
	`, srv.URL+"/dead"))
	goodEng := mustEngine(t, "good-src", fmt.Sprintf(`
		const { on, send, EVENT_NAMES } = globalThis.lx;
		on(EVENT_NAMES.request, async () => %q);
		send(EVENT_NAMES.inited, { sources: { wy: { actions: ['musicUrl'] } } });
	`, srv.URL+"/redir"))

	reg := &Registry{Sources: []*Source{
		{Name: "dead-src", Engine: deadEng},
		{Name: "good-src", Engine: goodEng},
	}}

	old := urlLivenessProbeEnabled
	urlLivenessProbeEnabled = true
	defer func() { urlLivenessProbeEnabled = old }()

	u, src, err := reg.ResolveURL(context.Background(), "wy", map[string]any{"id": "1"}, "320k")
	if err != nil {
		t.Fatalf("ResolveURL failed: %v", err)
	}
	if src != "good-src" {
		t.Fatalf("expected fallback to good-src, got %q", src)
	}
	if u != srv.URL+"/real.mp3" {
		t.Fatalf("expected resolved final url %q, got %q", srv.URL+"/real.mp3", u)
	}
}

func TestMain(m *testing.M) {
	nativeSearchEnabled = false
	urlLivenessProbeEnabled = false
	os.Exit(m.Run())
}

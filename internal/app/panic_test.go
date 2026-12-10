package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// brokenAdapter 在 at 这个方法里崩溃。
type brokenAdapter struct {
	fakeAdapter
	at string
}

func (b brokenAdapter) crash(method string) {
	if b.at == method {
		panic("broken adapter")
	}
}

func (brokenAdapter) Info() sdk.Info             { return sdk.Info{Name: "broken", Platform: "broken"} }
func (b brokenAdapter) Matches(_, _ string) bool { b.crash("Matches"); return true }
func (b brokenAdapter) OnRequest(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	b.crash("OnRequest")
	return nil, nil
}
func (b brokenAdapter) OnResponse(*http.Response, *goproxy.ProxyCtx) *http.Response {
	b.crash("OnResponse")
	return nil
}
func (b brokenAdapter) Fetch(context.Context, sdk.MediaInfo, string, string, func(string)) (string, bool, error) {
	b.crash("Fetch")
	return "", false, nil
}

// 一个适配器崩溃时, 浏览器照常收到网页, 后面的适配器照常工作。
func TestProxySurvivesAdapterPanic(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "origin "+r.URL.Path) }))
	defer origin.Close()
	for _, method := range []string{"Matches", "OnRequest", "OnResponse"} {
		a := newTestApp(t, brokenAdapter{at: method}, fakeAdapter{})
		srv := httptest.NewServer(newProxy(a.ca, func() []sdk.Plugin { return a.adapters }, a.uiHandler(), func() *url.URL { return nil }))
		proxyURL, _ := url.Parse(srv.URL)
		client := &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil }}}
		for path, want := range map[string]string{"/plain": "origin /plain", "/page": "rewritten /page"} {
			resp, err := client.Get(origin.URL + path)
			if err != nil {
				t.Fatalf("%s panics, GET %s: %v", method, path, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(body) != want {
				t.Errorf("%s panics, GET %s: %q", method, path, body)
			}
		}
		srv.Close()
	}
}

func TestSaveSurvivesAdapterPanic(t *testing.T) {
	a := newTestApp(t, brokenAdapter{at: "Fetch"})
	m := sdk.Complete(sdk.MediaInfo{Url: "https://example.com/a.mp4", Classify: sdk.Video, Suffix: ".mp4"}, a.adapters[0].Info())
	if _, err := a.saveMedia(context.Background(), m, t.TempDir(), "a", func(string) {}); err == nil {
		t.Error("a crash while downloading should be reported as a failure")
	}
}

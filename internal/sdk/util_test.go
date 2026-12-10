package sdk

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func gzipped(s string) string {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(s))
	_ = zw.Close()
	return b.String()
}

// 读没读成, 浏览器收到的都要与原来一样。
func TestReadBody(t *testing.T) {
	for name, c := range map[string]struct {
		raw, encoding string
		length        int64
		want          string
		fails         bool
	}{
		"plain":            {raw: "hello", length: 5, want: "hello"},
		"empty":            {},
		"unknown length":   {raw: "hello", length: -1, want: "hello"},
		"gzip":             {raw: gzipped("hello"), encoding: "gzip", length: -1, want: "hello"},
		"empty gzip":       {encoding: "gzip"},
		"broken gzip":      {raw: "\x1f\x8b\x08\x00broken", encoding: "gzip", length: -1, fails: true},
		"brotli":           {raw: "whatever", encoding: "br", length: 8, fails: true},
		"declared too big": {raw: strings.Repeat("x", 101), length: 101, fails: true},
		"too big":          {raw: strings.Repeat("x", 300), length: -1, fails: true},
		"expands too big":  {raw: gzipped(strings.Repeat("x", 5000)), encoding: "gzip", length: -1, fails: true},
	} {
		resp := &http.Response{ContentLength: c.length, Header: http.Header{"Content-Encoding": {c.encoding}}, Body: io.NopCloser(strings.NewReader(c.raw))}
		got, err := ReadBody(resp, 100)
		if string(got) != c.want || (err != nil) != c.fails {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
		if left, err := io.ReadAll(resp.Body); err != nil || string(left) != c.raw {
			t.Errorf("%s: browser gets %d bytes (%v), want %d", name, len(left), err, len(c.raw))
		}
		if resp.Header.Get("Content-Encoding") != c.encoding || resp.ContentLength != c.length {
			t.Errorf("%s: headers changed", name)
		}
	}

	// 读到一半断开: 已经收到的部分与错误都交给浏览器。
	broken := errors.New("connection reset")
	resp := &http.Response{ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(io.MultiReader(strings.NewReader("half"), iotest.ErrReader(broken)))}
	if _, err := ReadBody(resp, 100); !errors.Is(err, broken) {
		t.Errorf("interrupted: %v", err)
	}
	if left, err := io.ReadAll(resp.Body); string(left) != "half" || !errors.Is(err, broken) {
		t.Errorf("interrupted: browser gets %q, %v", left, err)
	}
}

func TestOnSite(t *testing.T) {
	for host, want := range map[string]bool{
		"example.com": true, "www.example.com": true, "WWW.Example.com:443": true, "b.org": true,
		"notexample.com": false, "example.com.evil.net": false, "com": false, "": false,
	} {
		if got := OnSite(host, "example.com", "b.org"); got != want {
			t.Errorf("OnSite(%q) = %v", host, got)
		}
	}
}

func TestComplete(t *testing.T) {
	info := Info{Name: "demo_video", Platform: "demo"}
	other := map[string]string{"k": "v"}
	m := Complete(MediaInfo{Url: "https://cdn.example.com/a.mp4", OtherData: other}, info)
	if m.UrlSign != Md5(m.Url) || m.Id != m.UrlSign || m.Domain != "example.com" || m.Status != DownloadStatusReady ||
		m.SourcePlatform != "demo" || m.OtherData[OtherKeyAdapter] != "demo_video" || m.OtherData["k"] != "v" {
		t.Errorf("not completed: %+v", m)
	}
	if len(other) != 1 {
		t.Errorf("the adapter's map was changed: %v", other)
	}
	// 适配器填了的不动。
	set := MediaInfo{Id: "id", Url: "https://a.example.com/", UrlSign: "sign", Domain: "d", Status: "s", SourcePlatform: "p"}
	if m := Complete(set, info); m.Id != "id" || m.UrlSign != "sign" || m.Domain != "d" || m.Status != "s" || m.SourcePlatform != "p" {
		t.Errorf("the adapter's values were replaced: %+v", m)
	}
	if a, b := Complete(MediaInfo{}, info), Complete(MediaInfo{}, info); a.Id == "" || a.Id == b.Id {
		t.Errorf("items without an address need their own ids: %q, %q", a.Id, b.Id)
	}
}

func TestIsNavigation(t *testing.T) {
	for _, c := range []struct {
		method, dest, mode, accept string
		want                       bool
	}{
		{"GET", "document", "navigate", "text/html", true},
		{"GET", "empty", "navigate", "text/html", true}, // 经 Service Worker 转发
		{"GET", "empty", "cors", "text/html", false},    // 脚本取来的网页片段
		{"GET", "iframe", "navigate", "text/html", false},
		{"GET", "image", "no-cors", "image/*", false},
		{"GET", "", "", "text/html,*/*", true},
		{"GET", "", "", "*/*", false},
		{"POST", "document", "navigate", "text/html", false},
	} {
		r := httptest.NewRequest(c.method, "https://example.com/", nil)
		r.Header = http.Header{"Sec-Fetch-Dest": {c.dest}, "Sec-Fetch-Mode": {c.mode}, "Accept": {c.accept}}
		if got := IsNavigation(r); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

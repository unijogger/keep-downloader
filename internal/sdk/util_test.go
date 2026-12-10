package sdk

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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

package adapters

import (
	"strings"
	"testing"
)

func TestErrHints(t *testing.T) {
	if h := youtubeErrHint("ERROR: Sign in to confirm you’re not a bot"); !strings.Contains(h, "登录 YouTube") {
		t.Errorf("youtube hint = %s", h)
	}
	if h := bilibiliErrHint("ERROR: code -352"); !strings.Contains(h, "风控") {
		t.Errorf("bilibili hint = %s", h)
	}
	// 认不出的错误不给提示, 由 fetch 写出 yt-dlp 自己的说明。
	if h := youtubeErrHint("ERROR: other") + bilibiliErrHint("ERROR: other"); h != "" {
		t.Errorf("unknown error gave a hint: %s", h)
	}
}

package fetch

import (
	"strings"
	"testing"
)

func TestSubtitleArgs(t *testing.T) {
	t.Cleanup(func() { Setup(Env{}) })
	Setup(Env{}) // 外壳没给出这一项时下载字幕
	got := strings.Join(subtitleArgs("zh"), " ")
	if !strings.Contains(got, "--write-subs") || !strings.Contains(got, "--sub-langs zh --sub-format srt/vtt/best") {
		t.Errorf("args: %s", got)
	}
	if strings.Contains(got, "--convert-subs") {
		t.Errorf("rolling captions repeat every line when converted: %s", got)
	}
	Setup(Env{Subtitles: func() bool { return false }})
	if got := subtitleArgs("zh"); got != nil {
		t.Errorf("turned off: %v", got)
	}
}

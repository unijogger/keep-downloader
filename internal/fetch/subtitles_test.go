package fetch

import (
	"strings"
	"testing"
)

func TestSubtitleArgs(t *testing.T) {
	t.Cleanup(func() { Setup(Env{}) })
	Setup(Env{}) // 外壳没给出这一项时下载字幕
	if got := strings.Join(subtitleArgs("zh", true), " "); !strings.Contains(got, "--sub-langs zh --sub-format srt/best --convert-subs srt") {
		t.Errorf("with ffmpeg: %s", got)
	}
	if got := strings.Join(subtitleArgs("zh", false), " "); !strings.Contains(got, "--write-subs") || strings.Contains(got, "--convert-subs") {
		t.Errorf("without ffmpeg: %s", got)
	}
	Setup(Env{Subtitles: func() bool { return false }})
	if got := subtitleArgs("zh", true); got != nil {
		t.Errorf("turned off: %v", got)
	}
}

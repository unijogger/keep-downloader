package fetch

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBundledToolLosesQuarantine(t *testing.T) {
	configured := ""
	_, bundled := toolEnv(t, &configured)
	p := writeTool(t, bundled, "ffmpeg", "bundled")
	if err := unix.Setxattr(p, "com.apple.quarantine", []byte("0083;00000000;Safari;"), 0); err != nil {
		t.Skipf("cannot set quarantine attribute here: %v", err)
	}

	if got := ffmpegPath(); got != p {
		t.Fatalf("ffmpegPath = %q, want %q", got, p)
	}
	if _, err := unix.Getxattr(p, "com.apple.quarantine", nil); !errors.Is(err, unix.ENOATTR) {
		t.Errorf("quarantine attribute still present (err %v)", err)
	}
}

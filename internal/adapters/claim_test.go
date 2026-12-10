package adapters

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 同一视频的几段流同时到达时只列出一条。
func TestConcurrentStreamsListOnce(t *testing.T) {
	h := http.Header{"User-Agent": {"x"}}
	wx := []byte(`{"id":"9","objectDesc":{"mediaType":4,"description":"d","media":[
		{"mediaType":4,"url":"https://finder.video.qq.com/251/20302/stodownload?encfilekey=K&token=t"}]}}`)
	for name, emitter := range map[string]func(*sdk.Bridge) func(){
		"youtube": func(b *sdk.Bridge) func() {
			b.Log = func(string) {}
			p, m := &YoutubePlugin{bridge: b}, &youtubeMeta{VideoID: "v", Title: "t", CanonicalURL: "https://www.youtube.com/watch?v=v"}
			return func() { p.emit(m, "https://x.googlevideo.com/videoplayback?id=1", h) }
		},
		"douyin": func(b *sdk.Bridge) func() {
			p, m := &DouyinPlugin{bridge: b}, &douyinMeta{AwemeID: "1"}
			return func() { p.emit(m, "https://v.douyinvod.com/a", h) }
		},
		"bilibili": func(b *sdk.Bridge) func() {
			b.Log = func(string) {}
			p, m := &BilibiliPlugin{bridge: b}, &bilibiliMeta{Bvid: "BV1"}
			return func() { p.emit(m, "https://upos.bilivideo.com/a", h) }
		},
		"wx_video": func(b *sdk.Bridge) func() {
			p := &WxVideoPlugin{bridge: b}
			return func() { p.handleMedia(wx, false) }
		},
	} {
		for range 50 {
			b, ch := recordingBridge()
			emit := emitter(b)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() { defer wg.Done(); <-start; emit() }()
			}
			close(start)
			wg.Wait()
			nextSent(t, ch)
			time.Sleep(time.Millisecond) // 视频号在后台发送
			if len(ch) != 0 {
				t.Fatalf("%s: the same video was listed %d times", name, 1+len(ch))
			}
		}
	}
}

// 同一条视频号视频换了签名地址时 ContentKey 不变, 独立程序据此换上新地址而不是再列一条。
// 传给宿主的数据里没有它, Id 也照旧每次不同: 宿主的列表按 Id 区分各行。
func TestWxVideoContentKey(t *testing.T) {
	b, ch := recordingBridge()
	p := &WxVideoPlugin{bridge: b}
	report := func(feed, key string) sdk.MediaInfo {
		p.handleMedia([]byte(`{"id":"`+feed+`","objectDesc":{"mediaType":4,"description":"d","media":[
			{"mediaType":4,"url":"https://finder.video.qq.com/251/20302/stodownload?encfilekey=`+key+`"}]}}`), false)
		_, m := nextSent(t, ch)
		return m
	}
	first, second, other := report("9", "one"), report("9", "two"), report("10", "three")
	if first.ContentKey == "" || first.ContentKey != second.ContentKey || first.ContentKey == other.ContentKey {
		t.Errorf("content keys %q %q %q", first.ContentKey, second.ContentKey, other.ContentKey)
	}
	if first.Id == second.Id {
		t.Error("ids should differ between reports")
	}
	if wire, err := json.Marshal(first); err != nil || strings.Contains(string(wire), "ContentKey") || strings.Contains(string(wire), "wx-video:") {
		t.Errorf("sent to the host: %s %v", wire, err)
	}
}

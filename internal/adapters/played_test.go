package adapters

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 「可下载」默认只列出看过的条目, 看没看过由报出条目的适配器判断: 条目的到达本身就说明用户
// 播放或打开了它时设 Played, 页面预载时报出的保持 false。抖音、哔哩哔哩、YouTube 在视频流
// 经过代理时才报出, LinkedIn 只看打开的个人主页, 各自的测试里已经检查; 这里检查其余的。

// recordingBridge 记下报出的条目与报出的方式; 有些适配器在后台 goroutine 里报出。
func recordingBridge() (*sdk.Bridge, chan [2]any) {
	ch := make(chan [2]any, 8)
	b := newTestBridge(new([]sdk.MediaInfo))
	b.Report = func(m sdk.MediaInfo) { ch <- [2]any{"Report", m} }
	b.ReportViewed = func(m sdk.MediaInfo) { ch <- [2]any{"ReportViewed", m} }
	return b, ch
}

func nextSent(t *testing.T, ch chan [2]any) (string, sdk.MediaInfo) {
	t.Helper()
	select {
	case v := <-ch:
		return v[0].(string), v[1].(sdk.MediaInfo)
	case <-time.After(3 * time.Second):
		t.Fatal("nothing sent")
		return "", sdk.MediaInfo{}
	}
}

// 网易云的歌曲只在播放地址接口给出地址后报出, 网页只在开始播放时请求它。
func TestNeteaseSongIsPlayed(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)
	p.handleSongDetail([]byte(sampleSongDetailBody))
	if len(sent) != 0 {
		t.Fatal("song detail alone must not list the song")
	}
	p.handlePlayerURL([]byte(samplePlayerURLBody))
	if len(sent) != 1 || !sent[0].Played {
		t.Fatalf("song reported by the player URL should count as played: %+v", sent)
	}
}

// 小红书的笔记详情接口只在点开笔记时请求, 图文与视频笔记都算打开过。
func TestXhsNoteIsPlayed(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &XiaohongshuPlugin{bridge: newTestBridge(&sent)}
	p.handleFeed([]byte(xhsImageNote))
	p.handleFeed([]byte(xhsVideoNote))
	if len(sent) != 2 {
		t.Fatalf("sent %d", len(sent))
	}
	for _, m := range sent {
		if !m.Played {
			t.Errorf("%s note should count as opened", m.Classify)
		}
	}
}

// 知乎只看回答与专栏文章的主文档。
func TestZhihuDocumentIsPlayed(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &ZhihuPlugin{bridge: newTestBridge(&sent)}
	p.emit(parseZhihuInitData([]byte(zhihuAnswerDoc), "answer", "1000000000000000001"))
	p.emit(parseZhihuInitData([]byte(zhihuArticleDoc), "article", "1000000000000000003"))
	if len(sent) != 2 || !sent[0].Played || !sent[1].Played {
		t.Fatalf("answers and articles should count as opened: %+v", sent)
	}
}

// 公众号文章是打开文章时加载的主文档。
func TestWxArticleIsPlayed(t *testing.T) {
	b, ch := recordingBridge()
	p := &WxArticlePlugin{bridge: b}
	req := httptest.NewRequest("GET", "https://mp.weixin.qq.com/s?__biz=MzA&mid=1&idx=1&sn=abc", nil)
	page := []byte(`<html><head><meta property="og:title" content="一篇文章" /></head><body>` +
		`<h1 id="activity-name">一篇文章</h1><div id="js_content"><p>正文</p></div></body></html>`)
	p.handleWechatArticle(req, page, page)
	event, m := nextSent(t, ch)
	if event != "Report" || m.Classify != "article" || !m.Played {
		t.Fatalf("article should count as opened: %s %+v", event, m)
	}
}

// 视频号的视频在渲染时就报出 (推荐流会预载), 不算看过, 播放时另由 MarkPlayed 标记;
// 图集预载时报出的不算看过, 图片播放器激活时的 ReportViewed 才算。
func TestWxVideoPlayedOnlyWhenViewed(t *testing.T) {
	b, ch := recordingBridge()
	p := &WxVideoPlugin{bridge: b}
	p.handleMedia([]byte(`{"objectDesc":{"mediaType":4,"description":"一段视频","media":[
		{"mediaType":4,"url":"https://finder.video.qq.com/251/20302/stodownload?encfilekey=K&token=t"}]}}`), false)
	if event, m := nextSent(t, ch); event != "Report" || m.Classify != "video" || m.Played {
		t.Fatalf("rendered video should not count as played yet: %s %+v", event, m)
	}

	gallery := []byte(`{"id":"1","shareUrl":"https://channels.weixin.qq.com/web/pages/feed?oid=g",
		"objectDesc":{"mediaType":2,"description":"图集","media":[
			{"mediaType":9,"url":"https://finder.video.qq.com/251/20304/stodownload?token=one"}]}}`)
	p.handleMedia(gallery, false)
	if event, m := nextSent(t, ch); event != "Report" || m.Played {
		t.Fatalf("preloaded gallery should not count as viewed: %s %+v", event, m)
	}
	p.handleMedia(gallery, true)
	if event, m := nextSent(t, ch); event != "ReportViewed" || !m.Played {
		t.Fatalf("viewed gallery should count as viewed: %s %+v", event, m)
	}
}

func TestWxVideoPlaybackBeforeMetadata(t *testing.T) {
	b, sent := recordingBridge()
	played := make(chan string, 1)
	b.TypeSuffix = func(string) (string, string) { return "video", ".mp4" }
	b.MarkPlayed = func(url string) { played <- url }
	p := &WxVideoPlugin{bridge: b}

	const playbackURL = "https://finder.video.qq.com/251/20302/stodownload?encfilekey=KEY&token=playback"
	resp := &http.Response{
		Request:    httptest.NewRequest(http.MethodGet, playbackURL, nil),
		StatusCode: http.StatusPartialContent,
		Header:     http.Header{"Content-Type": {"video/mp4"}},
	}
	if p.OnResponse(resp, nil) != resp {
		t.Fatal("playback response was not recognized")
	}
	select {
	case got := <-played:
		if got != playbackURL {
			t.Fatalf("playback event URL = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no playback event was sent")
	}

	for _, tc := range []struct {
		key    string
		played bool
	}{{"KEY", true}, {"KEY2", false}} {
		p.handleMedia([]byte(`{"objectDesc":{"mediaType":4,"media":[
			{"mediaType":4,"url":"https://finder.video.qq.com/251/20302/stodownload?encfilekey=`+tc.key+`&token=metadata"}]}}`), false)
		if event, media := nextSent(t, sent); event != "Report" || media.Played != tc.played {
			t.Errorf("key %s: event = %q, played = %v, want Report and %v", tc.key, event, media.Played, tc.played)
		}
	}
}

func TestWxVideoPlayerMarksPreviouslyListedVideo(t *testing.T) {
	b, sent := recordingBridge()
	played := make(chan string, 1)
	b.MarkPlayed = func(url string) { played <- url }
	p := &WxVideoPlugin{bridge: b}
	const mediaURL = "https://finder.video.qq.com/251/20302/stodownload?encfilekey=FIRST"
	const body = `{"id":"1","objectDesc":{"mediaType":4,"media":[{"mediaType":4,"url":"` + mediaURL + `"}]}}`

	p.handleMedia([]byte(body), false)
	if event, media := nextSent(t, sent); event != "Report" || media.Played {
		t.Fatalf("preloaded entry: event = %q, played = %v", event, media.Played)
	}
	req := httptest.NewRequest(http.MethodPost, "https://channels.weixin.qq.com/keep-downloader/wechat?type=1&viewed=1", strings.NewReader(body))
	if _, resp := p.OnRequest(req, nil); resp == nil {
		t.Fatal("player callback was not accepted")
	}
	select {
	case got := <-played:
		if got != mediaURL {
			t.Fatalf("played URL = %q, want %q", got, mediaURL)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("player callback did not mark the listed video as played")
	}
}

func TestWxFinderHomeViewHooks(t *testing.T) {
	const script = `const video={__name:"VideoPlayer",props:{feed:{},active:{type:Boolean}},emits:["play","playing"],setup(props,{emit:dispatch}){return dispatch;}};
const gallery={__name:"ImagePlayer",setup(g){return g.feed.feedImages;}};`
	p := &WxVideoPlugin{}
	resp := p.injectFinderHomeView(&http.Response{
		Body: io.NopCloser(strings.NewReader(script)),
		Header: http.Header{
			"Etag":          {`"old-player"`},
			"Last-Modified": {"Mon, 02 Jan 2006 15:04:05 GMT"},
		},
	})
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("ETag") != "" || resp.Header.Get("Last-Modified") != "" {
		t.Errorf("modified player retained cache validators: %v", resp.Header)
	}
	for _, hook := range []string{
		`const __keepdlVideoEmit = dispatch;`,
		`if (event === "playing") __keepdlReportVideoPlay(props);`,
		`(__keepdlReportGalleryView(g), g.feed.feedImages)`,
	} {
		if !strings.Contains(string(body), hook) {
			t.Errorf("missing player hook %q", hook)
		}
	}
}

func TestWxFinderInjectionRequestsRefreshCachedScripts(t *testing.T) {
	p := &WxVideoPlugin{}
	for _, tc := range []struct {
		url     string
		refresh bool
	}{
		{"https://channels.weixin.qq.com/web/pages/feed", true},
		{"https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/FinderHome.publishExample.js", true},
		{"https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publishExample.js", true},
		{"https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/Other.publishExample.js", false},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		req.Header.Set("If-None-Match", `"old"`)
		req.Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT")
		p.OnRequest(req, nil)
		if tc.refresh {
			if req.Header.Get("Cache-Control") != "no-cache" || req.Header.Get("If-None-Match") != "" || req.Header.Get("If-Modified-Since") != "" {
				t.Errorf("%s can still receive an unchanged cached response: %v", tc.url, req.Header)
			}
		} else if req.Header.Get("Cache-Control") != "" || req.Header.Get("If-None-Match") != `"old"` {
			t.Errorf("%s should keep its original cache headers: %v", tc.url, req.Header)
		}
	}
}

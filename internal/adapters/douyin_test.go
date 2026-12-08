package adapters

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 按抖音地址的格式构造。play_addr 来自 feed; stream 是实际播放流。
const (
	sampleDouyinCDNURL1   = "https://v11-weba.douyinvod.com/0123456789abcdef0123456789abcdef/6a000001/video/tos/cn/tos-cn-ve-15/oSampleTokenH264AAAAAAAAAAAAAAAAAAAAA/?a=6383&mime_type=video_mp4"
	sampleDouyinPlayURL   = "https://www.douyin.com/aweme/v1/play/?video_id=v0d00fg10000sample0000000000000a&line=0&file_id=00000000000000000000000000000001&sign=00000000000000000000000000000002&is_play_url=1"
	sampleDouyinStreamHvc = "https://v11-weba.douyinvod.com/fedcba9876543210fedcba9876543210/6a000002/video/tos/cn/tos-cn-ve-15/oSampleTokenHvc1BBBBBBBBBBBBBBBBBBBBB/media-video-hvc1/?a=6383&mime_type=video_mp4"
	sampleDouyinURI       = "v0d00fg10000sample0000000000000a"
	sampleDouyinToken1    = "oSampleTokenH264AAAAAAAAAAAAAAAAAAAAA"
	sampleDouyinTokenHvc  = "oSampleTokenHvc1BBBBBBBBBBBBBBBBBBBBB"
)

func TestDouyinMatches(t *testing.T) {
	p := &DouyinPlugin{}
	cases := []struct {
		host, path string
		want       bool
	}{
		{"v11-weba.douyinvod.com", "/abc/def/video/tos/cn/x/TOKEN/", true}, // 视频流
		{"www.douyin.com", "/aweme/v1/play/", true},                        // 播放回退
		{"www.douyin.com", "/aweme/v2/web/module/feed/", true},             // 首页流
		{"www.douyin.com", "/aweme/v1/web/aweme/detail/", true},
		{"www.douyin.com", "/aweme/v1/web/comment/list/", false},
		{"www.douyin.com", "/", false},
		{"www.youtube.com", "/aweme/v2/web/module/feed/", false},
	}
	for _, c := range cases {
		if got := p.Matches(c.host, c.path); got != c.want {
			t.Errorf("Matches(%q,%q)=%v want %v", c.host, c.path, got, c.want)
		}
	}
}

func TestDouyinCDNToken_RealURLs(t *testing.T) {
	if got := douyinCDNToken(sampleDouyinCDNURL1); got != sampleDouyinToken1 {
		t.Errorf("token1=%q want %q", got, sampleDouyinToken1)
	}
	if got := douyinCDNToken(sampleDouyinStreamHvc); got != sampleDouyinTokenHvc {
		t.Errorf("hvc token=%q want %q", got, sampleDouyinTokenHvc)
	}
	if got := douyinCDNToken("https://www.douyin.com/aweme/v1/play/?video_id=x"); got != "" {
		t.Errorf("非 CDN 链应无 token, got %q", got)
	}
}

func TestDouyinPlayVideoID_RealURL(t *testing.T) {
	if got := douyinPlayVideoID(sampleDouyinPlayURL); got != sampleDouyinURI {
		t.Errorf("video_id=%q want %q", got, sampleDouyinURI)
	}
	if got := douyinPlayVideoID(sampleDouyinCDNURL1); got != "" {
		t.Errorf("CDN 直链无 video_id, got %q", got)
	}
}

func TestExtractDouyinVideoIdentifiers_RealShape(t *testing.T) {
	// 主 play_addr (h264) + 一档 bit_rate (hvc1) —— 模拟真实多档结构。
	video := map[string]interface{}{
		"play_addr": map[string]interface{}{
			"uri":      sampleDouyinURI,
			"url_list": []interface{}{sampleDouyinCDNURL1, sampleDouyinPlayURL},
		},
		"bit_rate": []interface{}{
			map[string]interface{}{
				"play_addr": map[string]interface{}{
					"uri":      sampleDouyinURI,
					"url_list": []interface{}{sampleDouyinStreamHvc},
				},
			},
		},
	}
	uri, tokens := extractDouyinVideoIdentifiers(video)
	if uri != sampleDouyinURI {
		t.Errorf("uri=%q", uri)
	}
	// 两档 token 都要收 (浏览器可能播任一档)。
	hasTok1, hasHvc := false, false
	for _, tk := range tokens {
		if tk == sampleDouyinToken1 {
			hasTok1 = true
		}
		if tk == sampleDouyinTokenHvc {
			hasHvc = true
		}
	}
	if !hasTok1 || !hasHvc {
		t.Errorf("tokens=%v 应含 h264(%s) 与 hvc1(%s)", tokens, sampleDouyinToken1, sampleDouyinTokenHvc)
	}
}

// 核心: feed 缓存 → 播放流命中 → 发射带元数据, 且只发一次。覆盖 hvc1 档 (bit_rate) 与 play 回退两路。
func TestDouyinCacheThenStreamEmits(t *testing.T) {
	feed := map[string]interface{}{
		"aweme_list": []interface{}{
			map[string]interface{}{
				"desc":       "示例视频描述",
				"status":     map[string]interface{}{"aweme_id": "7000000000000000001"},
				"author":     map[string]interface{}{"nickname": "示例作者", "unique_id": "example_author"},
				"statistics": map[string]interface{}{"digg_count": float64(123)},
				"video": map[string]interface{}{
					"duration":  float64(600000),
					"play_addr": map[string]interface{}{"uri": sampleDouyinURI, "url_list": []interface{}{sampleDouyinCDNURL1}},
					"bit_rate":  []interface{}{map[string]interface{}{"play_addr": map[string]interface{}{"url_list": []interface{}{sampleDouyinStreamHvc}}}},
				},
			},
		},
	}
	body, _ := json.Marshal(feed)

	var sent []sdk.MediaInfo
	p := &DouyinPlugin{tokenIndex: map[string]*douyinMeta{}, uriIndex: map[string]*douyinMeta{}}
	p.bridge = newTestBridge(&sent)

	p.handleMeta(body)
	if len(sent) != 0 {
		t.Fatal("feed 只缓存不应发")
	}

	// 用户播放 hvc1 档 (bit_rate 里那条) → 命中 → 发射。
	if m := p.lookupStream(sampleDouyinStreamHvc, "/video/tos/.../"); m == nil {
		t.Fatal("hvc1 流应命中缓存 (bit_rate token)")
	} else {
		hdr := http.Header{"Referer": {"https://www.douyin.com/"}, "User-Agent": {"test-UA"}}
		p.emit(m, sampleDouyinStreamHvc, hdr)
	}
	if len(sent) != 1 {
		t.Fatalf("应发 1 条, got %d", len(sent))
	}
	got := sent[0]
	if got.SourcePlatform != "douyin" || got.ExternalID != "7000000000000000001" {
		t.Errorf("emitted=%+v", got)
	}
	if got.Author != "示例作者" || got.Description != "示例视频描述" {
		t.Errorf("meta author=%q desc=%q", got.Author, got.Description)
	}
	// 下载 URL 应是合并轨(含音频)play_addr, 而非用户实际播的 hvc1 DASH 纯视频轨(无声)。
	if got.Url != sampleDouyinCDNURL1 || !got.Played {
		t.Errorf("url=%q (应为合并轨 %q) played=%v", got.Url, sampleDouyinCDNURL1, got.Played)
	}
	// 原始请求头随 emit 落 OtherData["headers"], 供保存时重下带 Referer/UA。
	if h := got.OtherData["headers"]; !strings.Contains(h, "douyin.com") || !strings.Contains(h, "Referer") {
		t.Errorf("请求头未落 OtherData[headers]: %q", h)
	}

	// 同视频再来一段 (h264 档 / play 回退) 不应重复发。
	if m := p.lookupStream(sampleDouyinPlayURL, "/aweme/v1/play/"); m != nil {
		p.emit(m, sampleDouyinPlayURL, nil)
	}
	if len(sent) != 1 {
		t.Errorf("同 aweme 不应重复发, got %d", len(sent))
	}
}

// 视频要点(章节)解析: chapter_list[{desc,detail,timestamp(ms)}] + chapter_abstract。
func TestExtractDouyinChapters(t *testing.T) {
	d := map[string]interface{}{
		"aweme_id": "7000000000000000002",
		"desc":     "标题",
		"chapter_list": []interface{}{
			map[string]interface{}{"desc": "引言", "detail": "", "timestamp": float64(1000)},
			map[string]interface{}{"desc": "第一部分", "detail": "第一部分的要点。", "timestamp": float64(62000)},
			map[string]interface{}{"desc": "第二部分", "detail": "第二部分的要点。", "timestamp": float64(389500)},
			map[string]interface{}{"desc": "", "detail": "无标题应跳过", "timestamp": float64(999000)},
		},
		"chapter_abstract": "全片的概要。",
	}
	m := extractDouyinAweme(d)
	if m == nil {
		t.Fatal("nil meta")
	}
	if len(m.Chapters) != 3 { // 空标题那条被跳过
		t.Fatalf("chapters=%d want 3: %+v", len(m.Chapters), m.Chapters)
	}
	if m.Chapters[0].Title != "引言" || m.Chapters[0].TimeSec != 1 {
		t.Errorf("c0=%+v", m.Chapters[0])
	}
	if m.Chapters[1].TimeSec != 62 || m.Chapters[1].Detail == "" {
		t.Errorf("c1=%+v", m.Chapters[1])
	}
	if m.Chapters[2].TimeSec != 390 { // 389500ms 四舍五入 → 390s
		t.Errorf("c2 timeSec=%d want 390", m.Chapters[2].TimeSec)
	}
	if m.ChapterAbstract == "" {
		t.Error("abstract empty")
	}
}

func TestExtractDouyinAweme_Metadata(t *testing.T) {
	d := map[string]interface{}{
		"aweme_id":         "111",
		"desc":             "标题",
		"author":           map[string]interface{}{"nickname": "作者", "unique_id": "h"},
		"statistics":       map[string]interface{}{"digg_count": float64(1000), "comment_count": float64(30), "share_count": float64(10)},
		"prevent_download": false,
		"video_control": map[string]interface{}{
			"allow_download": false,
			"download_info":  map[string]interface{}{"fail_info": map[string]interface{}{"msg": "作品含AI生成内容暂不可下载"}},
		},
	}
	m := extractDouyinAweme(d)
	if m.LikeCount != 1000 || m.CommentCount != 30 || m.ShareCount != 10 {
		t.Errorf("stats %+v", m)
	}
	if m.DownloadAllowed || m.DownloadBlock != "作品含AI生成内容暂不可下载" {
		t.Errorf("download allowed=%v block=%q", m.DownloadAllowed, m.DownloadBlock)
	}
}

func TestExtractDouyinAweme_IDInStatus(t *testing.T) {
	// feed 里 aweme_id 在 status 下而非顶层。
	d := map[string]interface{}{"status": map[string]interface{}{"aweme_id": "999"}, "desc": "x"}
	if m := extractDouyinAweme(d); m == nil || m.AwemeID != "999" {
		t.Fatalf("status.aweme_id 回退失败: %+v", m)
	}
	if extractDouyinAweme(map[string]interface{}{"desc": "x"}) != nil {
		t.Error("无 aweme_id → nil")
	}
}

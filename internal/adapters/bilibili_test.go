package adapters

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 构造一份贴近真实的 videoData (与 __INITIAL_STATE__.videoData / view API data 同形):
// 主 cid + 两个分 P, owner/stat 齐全。
func sampleBilibiliVideoData() map[string]interface{} {
	return map[string]interface{}{
		"bvid":     "BV1xx411c7mD",
		"aid":      float64(2),
		"cid":      float64(62131),
		"title":    "字幕君交流场所",
		"desc":     "B 站第一个视频",
		"pic":      "//i1.hdslb.com/bfs/archive/cover.jpg",
		"duration": float64(1420),
		"pubdate":  float64(1246018000),
		"tname":    "动画",
		"owner": map[string]interface{}{
			"mid":  float64(9099524),
			"name": "碧诗",
			"face": "//i2.hdslb.com/bfs/face/up.jpg",
		},
		"stat": map[string]interface{}{
			"view":     float64(10000000),
			"danmaku":  float64(2000),
			"reply":    float64(6738),
			"like":     float64(88888),
			"favorite": float64(555),
			"coin":     float64(444),
			"share":    float64(333),
		},
		"pages": []interface{}{
			map[string]interface{}{"cid": float64(62131), "page": float64(1), "part": "P1"},
			map[string]interface{}{"cid": float64(62132), "page": float64(2), "part": "P2"},
		},
	}
}

func sampleBilibiliViewBody() []byte {
	b, _ := json.Marshal(map[string]interface{}{"code": float64(0), "message": "0", "data": sampleBilibiliVideoData()})
	return b
}

func TestBilibiliMatches(t *testing.T) {
	p := &BilibiliPlugin{}
	cases := []struct {
		host, path string
		want       bool
	}{
		{"upos-sz-mirror08c.bilivideo.com", "/upgcxcode/31/21/62131/62131-1-30032.m4s", true}, // DASH 视频轨
		{"cn-gdfs-cu-01-08.bilivideo.com", "/upgcxcode/31/21/62131/62131-1-30280.m4s", true},  // DASH 音频轨
		{"upos-hz-mirrorakam.akamaized.net", "/upgcxcode/31/21/62131/62131-1-64.flv", true},   // 海外镜像 flv
		{"upos-sz-mirror08c.bilivideo.com", "/live-bvc/123/stream.flv", false},                // 直播流不接
		{"api.bilibili.com", "/x/web-interface/view", true},                                   // view API
		{"api.bilibili.com", "/x/web-interface/wbi/view", true},                               // wbi 变体
		{"api.bilibili.com", "/x/web-interface/view/detail", true},                            // view/detail
		{"api.bilibili.com", "/x/web-interface/view/conclusion/judge", false},                 // 同前缀子路径无 videoData, 不接
		{"api.bilibili.com", "/x/web-interface/view/cards", false},                            // 同上
		{"api.bilibili.com", "/x/v2/reply/wbi/main", true},                                    // 评论主列表
		{"api.bilibili.com", "/x/v2/reply", true},                                             // 老评论接口
		{"api.bilibili.com", "/x/v2/reply/reply", false},                                      // 楼中楼不接
		{"api.bilibili.com", "/x/v2/reply/subject/description", false},                        // 非评论子路径不接
		{"api.bilibili.com", "/x/player/wbi/playurl", false},                                  // playurl 不需要 (cid 在流路径里)
		{"www.bilibili.com", "/video/BV1xx411c7mD", true},                                     // 视频页 HTML
		{"www.bilibili.com", "/", false},                                                      // 首页
		{"www.douyin.com", "/video/123", false},
	}
	for _, c := range cases {
		if got := p.Matches(c.host, c.path); got != c.want {
			t.Errorf("Matches(%q,%q)=%v want %v", c.host, c.path, got, c.want)
		}
	}
}

func TestBilibiliCidFromURL(t *testing.T) {
	cases := map[string]string{
		"/upgcxcode/31/21/62131/62131-1-30032.m4s": "62131",
		"/upgcxcode/31/21/62131/62131-1-64.flv":    "62131",
		"/live-bvc/123/stream.flv":                 "",
		"/upgcxcode/malformed":                     "",
	}
	for in, want := range cases {
		if got := bilibiliCidFromURL(in); got != want {
			t.Errorf("bilibiliCidFromURL(%q)=%q want %q", in, got, want)
		}
	}
}

func TestParseBilibiliView(t *testing.T) {
	m := parseBilibiliView(sampleBilibiliViewBody())
	if m == nil {
		t.Fatal("nil meta")
	}
	if m.Bvid != "BV1xx411c7mD" || m.Aid != "2" || m.Title != "字幕君交流场所" {
		t.Errorf("bvid/aid/title=%q/%q/%q", m.Bvid, m.Aid, m.Title)
	}
	if m.Owner != "碧诗" || m.OwnerMid != "9099524" {
		t.Errorf("owner=%q mid=%q", m.Owner, m.OwnerMid)
	}
	// 协议相对 URL 应补 https:
	if m.CoverURL != "https://i1.hdslb.com/bfs/archive/cover.jpg" {
		t.Errorf("cover=%q 应补协议", m.CoverURL)
	}
	if m.OwnerFace != "https://i2.hdslb.com/bfs/face/up.jpg" {
		t.Errorf("face=%q 应补协议", m.OwnerFace)
	}
	if m.DurationSec != 1420 || m.PublishSec != 1246018000 {
		t.Errorf("duration=%v pub=%v", m.DurationSec, m.PublishSec)
	}
	if m.ViewCount != 10000000 || m.ReplyCount != 6738 || m.LikeCount != 88888 {
		t.Errorf("view=%d reply=%d like=%d", m.ViewCount, m.ReplyCount, m.LikeCount)
	}
	// 主 cid + 分 P cid 去重合并 (62131 重复只留一份)。
	if len(m.Cids) != 2 || m.Cids[0] != "62131" || m.Cids[1] != "62132" {
		t.Errorf("cids=%v want [62131 62132]", m.Cids)
	}
	// tname 进 Topics。
	if len(m.Topics) != 1 || m.Topics[0] != "动画" {
		t.Errorf("topics=%v", m.Topics)
	}
	// code!=0 → nil。
	if parseBilibiliView([]byte(`{"code":-404,"data":null}`)) != nil {
		t.Error("code!=0 应返回 nil")
	}
}

// view/detail 形态: data.View + data.Tags。
func TestParseBilibiliViewDetail(t *testing.T) {
	b, _ := json.Marshal(map[string]interface{}{
		"code": float64(0),
		"data": map[string]interface{}{
			"View": sampleBilibiliVideoData(),
			"Tags": []interface{}{
				map[string]interface{}{"tag_name": "编程"},
				map[string]interface{}{"tag_name": "教程"},
			},
		},
	})
	m := parseBilibiliView(b)
	if m == nil || m.Bvid != "BV1xx411c7mD" {
		t.Fatalf("view/detail 未解析: %+v", m)
	}
	// Tags + tname 合并。
	if len(m.Topics) != 3 || m.Topics[0] != "编程" || m.Topics[2] != "动画" {
		t.Errorf("topics=%v want [编程 教程 动画]", m.Topics)
	}
}

// 视频页 HTML 内嵌的 window.__INITIAL_STATE__ 应被抠出并解析 (含 tags)。
func TestParseBilibiliInitialState(t *testing.T) {
	state := map[string]interface{}{
		"videoData": sampleBilibiliVideoData(),
		"tags": []interface{}{
			map[string]interface{}{"tag_name": "标签A"},
		},
	}
	sb, _ := json.Marshal(state)
	html := `<html><head><script>window.__INITIAL_STATE__=` + string(sb) + `;(function(){var x=1;})();</script></head></html>`
	m := parseBilibiliInitialState(html)
	if m == nil {
		t.Fatal("未抠出 __INITIAL_STATE__")
	}
	if m.Bvid != "BV1xx411c7mD" || len(m.Cids) != 2 {
		t.Errorf("bvid=%q cids=%v", m.Bvid, m.Cids)
	}
	if len(m.Topics) != 2 || m.Topics[0] != "标签A" || m.Topics[1] != "动画" {
		t.Errorf("topics=%v want [标签A 动画]", m.Topics)
	}
	if parseBilibiliInitialState("<html>no state</html>") != nil {
		t.Error("无 state 应返回 nil")
	}
}

// 核心：元数据缓存 → 播放流按 cid 命中 (分 P cid 也命中) → 发射带元数据, 只发一次。
func TestBilibiliCacheThenStreamEmits(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &BilibiliPlugin{cidIndex: map[string]*bilibiliMeta{}, aidToBvid: map[string]string{}, commentsSent: map[string]bool{}}
	p.bridge = newTestBridge(&sent)

	p.handleMeta(parseBilibiliView(sampleBilibiliViewBody()), "test")
	if len(sent) != 0 {
		t.Fatal("元数据只缓存不应发")
	}

	// 用户播放 P2 (cid=62132) 的视频轨 → 命中。
	m := p.lookupCid(bilibiliCidFromURL("/upgcxcode/32/21/62132/62132-1-30080.m4s"))
	if m == nil {
		t.Fatal("播放流应命中缓存 (分 P cid)")
	}
	hdr := http.Header{"Referer": {"https://www.bilibili.com/"}, "User-Agent": {"test-UA"}}
	p.emit(m, "https://upos-sz-mirror08c.bilivideo.com/upgcxcode/32/21/62132/62132-1-30080.m4s?e=sig", hdr)

	if len(sent) != 1 {
		t.Fatalf("应发 1 条, got %d", len(sent))
	}
	got := sent[0]
	if got.SourcePlatform != "bilibili" || got.ExternalID != "BV1xx411c7mD" {
		t.Errorf("emitted=%+v", got)
	}
	if got.Title != "字幕君交流场所" || got.Author != "碧诗" || got.AuthorHandle != "9099524" || !got.Played {
		t.Errorf("meta title=%q author=%q handle=%q played=%v", got.Title, got.Author, got.AuthorHandle, got.Played)
	}
	// 下载 URL 应是 canonical 页 URL —— B 站文件下载走 yt-dlp, 不用裸流 URL。
	if got.Url != "https://www.bilibili.com/video/BV1xx411c7mD" || got.CanonicalURL != got.Url {
		t.Errorf("url=%q canonical=%q 应为 canonical 页 URL", got.Url, got.CanonicalURL)
	}
	if got.CommentCount != 6738 || got.LikeCount != 88888 || got.FavCount != 555 || got.ShareCount != 333 {
		t.Errorf("counts=%d/%d/%d/%d", got.CommentCount, got.LikeCount, got.FavCount, got.ShareCount)
	}
	if got.OtherData["view_count"] != "10000000" || got.OtherData["danmaku_count"] != "2000" {
		t.Errorf("other=%v", got.OtherData)
	}

	// 同视频音频轨 (P1 cid=62131) 再到 → 按 bvid 去重不重复发。
	if m2 := p.lookupCid("62131"); m2 != nil {
		p.emit(m2, "https://cn-x.bilivideo.com/upgcxcode/31/21/62131/62131-1-30280.m4s", nil)
	}
	if len(sent) != 1 {
		t.Errorf("同 bvid 不应重复发, got %d", len(sent))
	}
}

// OnResponse 走真实 http.Response：命中缓存的流接管 (返回非 nil)；未缓存放行。
func TestBilibiliOnResponseStreamTakesOver(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &BilibiliPlugin{cidIndex: map[string]*bilibiliMeta{}, aidToBvid: map[string]string{}, commentsSent: map[string]bool{}}
	p.bridge = newTestBridge(&sent)
	p.handleMeta(parseBilibiliView(sampleBilibiliViewBody()), "test")

	req := httptest.NewRequest("GET", "https://upos-sz-mirror08c.bilivideo.com/upgcxcode/31/21/62131/62131-1-30032.m4s?e=sig", nil)
	resp := &http.Response{StatusCode: 200, Request: req, Header: http.Header{}}
	if out := p.OnResponse(resp, nil); out == nil {
		t.Error("命中缓存的流应接管 (返回非 nil), 避免重复列出")
	}

	req2 := httptest.NewRequest("GET", "https://upos-sz-mirror08c.bilivideo.com/upgcxcode/99/99/999999/999999-1-30032.m4s", nil)
	resp2 := &http.Response{StatusCode: 200, Request: req2, Header: http.Header{}}
	if out := p.OnResponse(resp2, nil); out != nil {
		t.Error("未缓存的流应放行 (返回 nil)")
	}
}

func sampleBilibiliReplyBody(withTop bool) []byte {
	reply := func(id, name, msg string, like, rcount, ctime float64) map[string]interface{} {
		return map[string]interface{}{
			"rpid":     float64(1),
			"rpid_str": id,
			"like":     like,
			"rcount":   rcount,
			"ctime":    ctime,
			"member":   map[string]interface{}{"uname": name, "avatar": "//i0.hdslb.com/face/" + id + ".jpg"},
			"content":  map[string]interface{}{"message": msg},
		}
	}
	data := map[string]interface{}{
		"cursor": map[string]interface{}{"all_count": float64(6738)},
		"replies": []interface{}{
			reply("r1", "观众甲", "名场面", float64(493), float64(10), float64(1246020000)),
			map[string]interface{}{"content": map[string]interface{}{}}, // 空评论 → 跳过
			reply("r2", "观众乙", "经典", float64(7), float64(0), float64(1246021000)),
		},
	}
	if withTop {
		data["top_replies"] = []interface{}{reply("top1", "UP主", "置顶说明", float64(999), float64(88), float64(1246019000))}
	}
	b, _ := json.Marshal(map[string]interface{}{"code": float64(0), "data": data})
	return b
}

func TestParseBilibiliReplies(t *testing.T) {
	got := parseBilibiliReplies(sampleBilibiliReplyBody(true))
	if len(got) != 3 {
		t.Fatalf("应得 3 条 (置顶+2 普通, 跳过空), got %d: %+v", len(got), got)
	}
	// 置顶在前。
	if got[0]["commentId"] != "top1" || got[0]["nickname"] != "UP主" {
		t.Errorf("top=%+v", got[0])
	}
	if got[1]["content"] != "名场面" || got[1]["likeCount"] != 493 || got[1]["replyCount"] != 10 {
		t.Errorf("r1=%+v", got[1])
	}
	if got[1]["headUrl"] != "https://i0.hdslb.com/face/r1.jpg" {
		t.Errorf("headUrl=%v 应补协议", got[1]["headUrl"])
	}
	if got[1]["createtime"] != int64(1246020000) {
		t.Errorf("createtime=%v", got[1]["createtime"])
	}
	if n := parseBilibiliReplyTotal(sampleBilibiliReplyBody(false)); n != 6738 {
		t.Errorf("total=%d want 6738", n)
	}
	// 老分页接口 data.page.count 兜底。
	legacy, _ := json.Marshal(map[string]interface{}{"code": float64(0), "data": map[string]interface{}{
		"page": map[string]interface{}{"count": float64(42)}, "replies": []interface{}{},
	}})
	if n := parseBilibiliReplyTotal(legacy); n != 42 {
		t.Errorf("legacy total=%d want 42", n)
	}
}

// handleComments: oid(=aid) → bvid 归属 + 只抓首屏一次 + type!=1 忽略。
func TestBilibiliCommentsEnrichOnce(t *testing.T) {
	var enriched []struct {
		id string
		e  sdk.CommentEnrichment
	}
	p := &BilibiliPlugin{cidIndex: map[string]*bilibiliMeta{}, aidToBvid: map[string]string{}, commentsSent: map[string]bool{}}
	p.bridge = newTestBridge(nil)
	p.bridge.EnrichBySession = func(id string, e sdk.CommentEnrichment) {
		enriched = append(enriched, struct {
			id string
			e  sdk.CommentEnrichment
		}{id, e})
	}
	body := sampleBilibiliReplyBody(false)

	// 无归属 (aidToBvid 空 + lastBvid 空) → 不 enrich。
	p.handleComments("2", "1", body)
	if len(enriched) != 0 {
		t.Fatal("无归属不应 enrich")
	}
	// view 流过建立 aid→bvid 后 → enrich 一次, 第二次 (翻页) 忽略。
	p.handleMeta(parseBilibiliView(sampleBilibiliViewBody()), "test")
	p.handleComments("2", "1", body)
	p.handleComments("2", "1", body)
	if len(enriched) != 1 {
		t.Fatalf("同视频首屏只 enrich 一次, got %d", len(enriched))
	}
	if enriched[0].id != "BV1xx411c7mD" || len(enriched[0].e.Comments) != 2 {
		t.Errorf("enrich=%+v", enriched[0])
	}
	if enriched[0].e.CommentCount == nil || *enriched[0].e.CommentCount != 6738 {
		t.Errorf("total=%v", enriched[0].e.CommentCount)
	}
	// type!=1 (非视频评论区) → 忽略。
	p.commentsSent = map[string]bool{}
	p.handleComments("2", "11", body)
	if len(enriched) != 1 {
		t.Error("type!=1 不应 enrich")
	}
}

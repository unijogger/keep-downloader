package adapters

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 构造一份贴近真实的 player response：videoDetails + microformat + streamingData
// (一档渐进式明文合并轨 + 一档 adaptiveFormats 加密视频轨，两者共享同一 googlevideo `id`)。
func sampleYoutubePlayer() []byte {
	progURL := "https://rr1---sn-x.googlevideo.com/videoplayback?expire=999&id=o-AbC123&itag=18&mime=video%2Fmp4"
	cipherInner := "url=" + url.QueryEscape("https://rr1---sn-x.googlevideo.com/videoplayback?expire=999&id=o-AbC123&itag=137&mime=video%2Fmp4") + "&s=SIG&sp=sig"
	root := map[string]interface{}{
		"videoDetails": map[string]interface{}{
			"videoId":          "dQw4w9WgXcQ",
			"title":            "Never Gonna Give You Up",
			"author":           "Rick Astley",
			"lengthSeconds":    "213",
			"viewCount":        "1600000000",
			"shortDescription": "官方 MV",
			"keywords":         []interface{}{"rick astley", "80s"},
			"thumbnail": map[string]interface{}{
				"thumbnails": []interface{}{
					map[string]interface{}{"url": "https://i.ytimg.com/small.jpg", "width": float64(120)},
					map[string]interface{}{"url": "https://i.ytimg.com/max.jpg", "width": float64(1280)},
				},
			},
		},
		"microformat": map[string]interface{}{
			"playerMicroformatRenderer": map[string]interface{}{
				"publishDate":      "2009-10-25",
				"ownerChannelName": "Rick Astley",
				"ownerProfileUrl":  "http://www.youtube.com/@RickAstleyYT",
			},
		},
		"streamingData": map[string]interface{}{
			"formats": []interface{}{
				map[string]interface{}{"itag": float64(18), "url": progURL, "bitrate": float64(500000), "mimeType": "video/mp4"},
			},
			"adaptiveFormats": []interface{}{
				map[string]interface{}{"itag": float64(137), "signatureCipher": cipherInner, "bitrate": float64(4000000), "mimeType": "video/mp4"},
			},
		},
	}
	b, _ := json.Marshal(root)
	return b
}

func TestYoutubeMatches(t *testing.T) {
	p := &YoutubePlugin{}
	cases := []struct {
		host, path string
		want       bool
	}{
		{"rr1---sn-x.googlevideo.com", "/videoplayback", true},   // 流
		{"www.youtube.com", "/youtubei/v1/player", true},         // player API
		{"youtubei.googleapis.com", "/youtubei/v1/player", true}, // 备用 host 上的 player API
		{"www.youtube.com", "/watch", true},                      // watch 页
		{"m.youtube.com", "/shorts/abc123", true},                // shorts
		{"www.youtube.com", "/youtubei/v1/next", true},           // 评论源, 接 (采样/未来解析)
		{"www.youtube.com", "/results", false},                   // 搜索
		{"www.douyin.com", "/watch", false},
	}
	for _, c := range cases {
		if got := p.Matches(c.host, c.path); got != c.want {
			t.Errorf("Matches(%q,%q)=%v want %v", c.host, c.path, got, c.want)
		}
	}
}

func TestParseYoutubePlayer(t *testing.T) {
	m := parseYoutubePlayer(sampleYoutubePlayer())
	if m == nil {
		t.Fatal("nil meta")
	}
	if m.VideoID != "dQw4w9WgXcQ" || m.Title != "Never Gonna Give You Up" {
		t.Errorf("id/title=%q/%q", m.VideoID, m.Title)
	}
	if m.Author != "Rick Astley" || m.AuthorHandle != "@RickAstleyYT" {
		t.Errorf("author=%q handle=%q", m.Author, m.AuthorHandle)
	}
	if m.DurationSec != 213 || m.ViewCount != 1600000000 {
		t.Errorf("duration=%v view=%d", m.DurationSec, m.ViewCount)
	}
	if m.PublishSec == 0 {
		t.Error("publishDate 未解析")
	}
	if m.CoverURL != "https://i.ytimg.com/max.jpg" {
		t.Errorf("cover 应取最大尺寸, got %q", m.CoverURL)
	}
	if len(m.Topics) != 2 {
		t.Errorf("topics=%v", m.Topics)
	}
	// 渐进式明文档做下载 URL；两档 (明文 itag18 + 加密 itag137) 共享同一 id → 只索引一个。
	if !strings.Contains(m.DownloadURL, "itag=18") {
		t.Errorf("downloadURL 应取渐进式明文档, got %q", m.DownloadURL)
	}
	if len(m.StreamIDs) != 1 || m.StreamIDs[0] != "o-AbC123" {
		t.Errorf("streamIDs=%v want [o-AbC123]", m.StreamIDs)
	}
}

// 核心：player 缓存 → 播放流命中 (加密档也能靠共享 id 命中) → 发射带元数据, 只发一次。
func TestYoutubeCacheThenStreamEmits(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &YoutubePlugin{idIndex: map[string]*youtubeMeta{}}
	p.bridge = newTestBridge(&sent)

	p.handlePlayer(sampleYoutubePlayer(), "test", "", "")
	if len(sent) != 0 {
		t.Fatal("player 只缓存不应发")
	}

	// 用户播放 1080p (adaptiveFormats itag137) → 其 googlevideo 流带同一 id=o-AbC123 → 命中。
	streamURL := "https://rr1---sn-x.googlevideo.com/videoplayback?id=o-AbC123&itag=137&range=0-100"
	m := p.lookupStream(streamURL)
	if m == nil {
		t.Fatal("播放流应命中缓存 (共享 id)")
	}
	hdr := http.Header{"Referer": {"https://www.youtube.com/"}, "User-Agent": {"test-UA"}}
	p.emit(m, streamURL, hdr)

	if len(sent) != 1 {
		t.Fatalf("应发 1 条, got %d", len(sent))
	}
	got := sent[0]
	if got.SourcePlatform != "youtube" || got.ExternalID != "dQw4w9WgXcQ" {
		t.Errorf("emitted=%+v", got)
	}
	if got.Title != "Never Gonna Give You Up" || got.Author != "Rick Astley" || !got.Played {
		t.Errorf("meta title=%q author=%q played=%v", got.Title, got.Author, got.Played)
	}
	// 下载 URL 应是 CanonicalURL (watch?v=…) —— YouTube 文件下载走 yt-dlp, 不用裸流 URL。
	if got.Url != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("url 应为 canonical watch URL, got %q", got.Url)
	}
	if got.CanonicalURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("canonical=%q", got.CanonicalURL)
	}
	// 原始请求头随 emit 落 OtherData["headers"], 供保存时重下带 Referer/UA。
	if h := got.OtherData["headers"]; !strings.Contains(h, "youtube.com") || !strings.Contains(h, "Referer") {
		t.Errorf("请求头未落 OtherData[headers]: %q", h)
	}
	if got.OtherData["view_count"] != "1600000000" {
		t.Errorf("view_count=%q", got.OtherData["view_count"])
	}

	// 同视频再来一段 (音频轨 / 另一档) 不应重复发。
	if m2 := p.lookupStream("https://x.googlevideo.com/videoplayback?id=o-AbC123&itag=140"); m2 != nil {
		p.emit(m2, "https://x.googlevideo.com/videoplayback?id=o-AbC123&itag=140", nil)
	}
	if len(sent) != 1 {
		t.Errorf("同 videoId 不应重复发, got %d", len(sent))
	}
}

// watch 页 HTML 内嵌的 ytInitialPlayerResponse 应被抠出并建索引。
func TestExtractYtInitialPlayerResponse(t *testing.T) {
	pr := string(sampleYoutubePlayer())
	html := `<html><head><script>var ytInitialPlayerResponse = ` + pr + `;var meta=1;</script></head></html>`
	got := extractYtInitialPlayerResponse(html)
	if got == nil {
		t.Fatal("未抠出 ytInitialPlayerResponse")
	}
	if m := parseYoutubePlayer(got); m == nil || m.VideoID != "dQw4w9WgXcQ" {
		t.Fatalf("抠出的 JSON 无法解析回原对象: %+v", m)
	}
}

// OnResponse 走真实 http.Response：googlevideo 流命中缓存 → 接管 (返回非 nil) + 异步发射。
func TestYoutubeOnResponseStreamTakesOver(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &YoutubePlugin{idIndex: map[string]*youtubeMeta{}}
	p.bridge = newTestBridge(&sent)
	p.handlePlayer(sampleYoutubePlayer(), "test", "", "")

	req := httptest.NewRequest("GET", "https://rr1---sn-x.googlevideo.com/videoplayback?id=o-AbC123&itag=18", nil)
	resp := &http.Response{StatusCode: 200, Request: req, Header: http.Header{}}
	if out := p.OnResponse(resp, nil); out == nil {
		t.Error("命中缓存的流应接管 (返回非 nil), 避免重复列出")
	}

	// 未缓存 id 的流应放行 (返回 nil, 让 generic 兜底)。
	req2 := httptest.NewRequest("GET", "https://rr1---sn-x.googlevideo.com/videoplayback?id=o-UNKNOWN&itag=18", nil)
	resp2 := &http.Response{StatusCode: 200, Request: req2, Header: http.Header{}}
	if out := p.OnResponse(resp2, nil); out != nil {
		t.Error("未缓存的流应放行 (返回 nil)")
	}
}

func TestParseYoutubeCount(t *testing.T) {
	cases := map[string]int{"493": 493, "1.3K": 1300, "1.2M": 1200000, "2B": 2000000000, "1,234": 1234, "": 0, "n/a": 0}
	for in, want := range cases {
		if got := parseYoutubeCount(in); got != want {
			t.Errorf("parseYoutubeCount(%q)=%d want %d", in, got, want)
		}
	}
}

// 头像路径 (已对照实际响应): ytInitialData.contents.twoColumnWatchNextResults.results.results
//
//	.contents[].videoSecondaryInfoRenderer.owner.videoOwnerRenderer.thumbnail.thumbnails[] (末位最大)。
func TestParseYoutubeOwner(t *testing.T) {
	data := map[string]interface{}{
		"contents": map[string]interface{}{"twoColumnWatchNextResults": map[string]interface{}{
			"results": map[string]interface{}{"results": map[string]interface{}{"contents": []interface{}{
				map[string]interface{}{"videoPrimaryInfoRenderer": map[string]interface{}{}}, // 干扰项
				map[string]interface{}{"videoSecondaryInfoRenderer": map[string]interface{}{
					"owner": map[string]interface{}{"videoOwnerRenderer": map[string]interface{}{
						"thumbnail": map[string]interface{}{"thumbnails": []interface{}{
							map[string]interface{}{"url": "https://yt3.ggpht.com/a=s48"},
							map[string]interface{}{"url": "https://yt3.ggpht.com/a=s176"},
						}},
						"navigationEndpoint": map[string]interface{}{"browseEndpoint": map[string]interface{}{"canonicalBaseUrl": "/@ExampleChannel"}},
					}},
				}},
			}}},
		}},
	}
	b, _ := json.Marshal(data)
	av, handle := parseYoutubeOwner(b)
	if av != "https://yt3.ggpht.com/a=s176" {
		t.Errorf("avatar=%q 应取最大档 s176", av)
	}
	if handle != "@ExampleChannel" {
		t.Errorf("handle=%q 应为 @ExampleChannel", handle)
	}
	if av, h := parseYoutubeOwner(nil); av != "" || h != "" {
		t.Errorf("nil 应空，got %q/%q", av, h)
	}
}

// 评论路径 (已对照实际响应): frameworkUpdates.entityBatchUpdate.mutations[].payload.commentEntityPayload。
func TestParseYoutubeComments(t *testing.T) {
	cep := func(id, name, text, likes, replies string, level int) map[string]interface{} {
		return map[string]interface{}{"payload": map[string]interface{}{"commentEntityPayload": map[string]interface{}{
			"properties": map[string]interface{}{
				"commentId":     id,
				"replyLevel":    float64(level),
				"publishedTime": "7 months ago",
				"content":       map[string]interface{}{"content": text},
			},
			"author":  map[string]interface{}{"displayName": name, "avatarThumbnailUrl": "https://yt3.ggpht.com/" + id, "isCreator": false},
			"toolbar": map[string]interface{}{"likeCountNotliked": likes, "replyCount": replies},
		}}}
	}
	root := map[string]interface{}{"frameworkUpdates": map[string]interface{}{"entityBatchUpdate": map[string]interface{}{
		"mutations": []interface{}{
			cep("c1", "@alice", "first sample comment", "493", "10", 0),
			cep("c2", "@bob", "a reply", "5", "0", 1),                   // replyLevel!=0 → 跳过
			map[string]interface{}{"payload": map[string]interface{}{}}, // 非评论 mutation → 跳过
			cep("c3", "@carol", "1.3K likes comment", "1.3K", "0", 0),
		},
	}}}
	b, _ := json.Marshal(root)
	got := parseYoutubeComments(b)
	if len(got) != 2 {
		t.Fatalf("应得 2 条顶层评论 (跳过 reply/非评论), got %d: %+v", len(got), got)
	}
	if got[0]["nickname"] != "@alice" || got[0]["content"] != "first sample comment" {
		t.Errorf("c1=%+v", got[0])
	}
	if got[0]["likeCount"] != 493 || got[0]["replyCount"] != 10 {
		t.Errorf("c1 counts like=%v reply=%v", got[0]["likeCount"], got[0]["replyCount"])
	}
	if got[0]["headUrl"] != "https://yt3.ggpht.com/c1" {
		t.Errorf("c1 headUrl=%v", got[0]["headUrl"])
	}
	if got[1]["likeCount"] != 1300 { // "1.3K" 缩写解析
		t.Errorf("c3 likeCount=%v want 1300", got[1]["likeCount"])
	}
}

// 评论总数路径 (已对照实际响应): commentsHeaderRenderer.countText.runs[0].text = "1,234"。
func TestParseYoutubeCommentTotal(t *testing.T) {
	root := map[string]interface{}{
		"onResponseReceivedEndpoints": []interface{}{
			map[string]interface{}{"reloadContinuationItemsCommand": map[string]interface{}{
				"continuationItems": []interface{}{
					map[string]interface{}{"commentsHeaderRenderer": map[string]interface{}{
						"countText": map[string]interface{}{"runs": []interface{}{
							map[string]interface{}{"text": "6,738"},
							map[string]interface{}{"text": " Comments"},
						}},
					}},
				},
			}},
		},
	}
	b, _ := json.Marshal(root)
	if got := parseYoutubeCommentTotal(b); got != 6738 {
		t.Errorf("comment total=%d want 6738", got)
	}
	if got := parseYoutubeCommentTotal([]byte(`{"x":1}`)); got != 0 {
		t.Errorf("no header → 0, got %d", got)
	}
}

// handleComments: 归属 lastVideoID + 只抓首屏一次 (第二次 next 忽略)。
func TestYoutubeCommentsEnrichOnce(t *testing.T) {
	root := map[string]interface{}{"frameworkUpdates": map[string]interface{}{"entityBatchUpdate": map[string]interface{}{
		"mutations": []interface{}{map[string]interface{}{"payload": map[string]interface{}{"commentEntityPayload": map[string]interface{}{
			"properties": map[string]interface{}{"commentId": "c1", "replyLevel": float64(0), "content": map[string]interface{}{"content": "hi"}},
			"author":     map[string]interface{}{"displayName": "@a"},
			"toolbar":    map[string]interface{}{"likeCountNotliked": "3"},
		}}}},
	}}}
	b, _ := json.Marshal(root)

	var enriched []struct {
		id string
		e  sdk.CommentEnrichment
	}
	p := &YoutubePlugin{idIndex: map[string]*youtubeMeta{}, commentsSent: map[string]bool{}}
	p.bridge = newTestBridge(nil)
	p.bridge.EnrichBySession = func(id string, e sdk.CommentEnrichment) {
		enriched = append(enriched, struct {
			id string
			e  sdk.CommentEnrichment
		}{id, e})
	}

	// 无 lastVideoID → 不 enrich。
	p.handleComments(b)
	if len(enriched) != 0 {
		t.Fatal("无 lastVideoID 不应 enrich")
	}
	// 设定当前视频后 → enrich 一次。
	p.lastVideoID = "vid123"
	p.handleComments(b)
	p.handleComments(b) // 第二次 (翻页) 应忽略
	if len(enriched) != 1 {
		t.Fatalf("同视频首屏只 enrich 一次, got %d", len(enriched))
	}
	if enriched[0].id != "vid123" || len(enriched[0].e.Comments) != 1 {
		t.Errorf("enrich=%+v", enriched[0])
	}
}

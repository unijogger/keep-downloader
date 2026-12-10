package adapters

import (
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 按 /api/sns/web/v1/feed 响应的结构构造 —— 图文笔记 (type=normal)。
const xhsImageNote = `{"data":{"items":[{"model_type":"note","note_card":{"type":"normal","note_id":"650000000000000000000001","title":"海边散步｜傍晚的蓝色","desc":"风停了，海面很静。\n#海边[话题]# #傍晚[话题]#","time":1767225600000,"ip_location":"四川","user":{"nickname":"示例作者📷","user_id":"650000000000000000000aaa","avatar":"https://sns-avatar-qc.xhscdn.com/avatar/a.jpg"},"interact_info":{"liked_count":"5","collected_count":"1","comment_count":"","share_count":""},"tag_list":[{"id":"1","name":"海边","type":"topic"},{"id":"2","name":"傍晚","type":"topic"}],"image_list":[{"width":1707,"height":2560,"url_default":"http://sns-webpic-qc.xhscdn.com/1.webp","info_list":[{"image_scene":"WB_PRV","url":"http://sns-webpic-qc.xhscdn.com/1_prv.webp"},{"image_scene":"WB_DFT","url":"http://sns-webpic-qc.xhscdn.com/1.webp"}]},{"width":1707,"height":2560,"info_list":[{"image_scene":"WB_DFT","url":"http://sns-webpic-qc.xhscdn.com/2.webp"}]}]}}]}}`

// 同上 —— 视频笔记 (type=video)，同笔记 h264 + h265 两路，应选 h264。
const xhsVideoNote = `{"data":{"items":[{"model_type":"note","note_card":{"type":"video","note_id":"650000000000000000000002","title":"海边的小餐馆","desc":"#小餐馆[话题]# #晚餐[话题]#","time":1767312000000,"ip_location":"湖北","user":{"nickname":"另一位作者","user_id":"650000bb","avatar":"https://sns-avatar-qc.xhscdn.com/avatar/b"},"interact_info":{"liked_count":"1200","collected_count":"300","comment_count":"40","share_count":"60"},"tag_list":[{"name":"小餐馆","type":"topic"},{"name":"晚餐","type":"topic"}],"image_list":[{"url_default":"http://sns-webpic-qc.xhscdn.com/cover.webp","width":1080,"height":1920,"info_list":[]}],"video":{"media":{"video":{"duration":12},"stream":{"h264":[{"master_url":"http://sns-video-v6.xhscdn.com/259.mp4?sign=x","size":3000000,"width":720,"height":1280,"duration":11350}],"h265":[{"master_url":"http://sns-video-v6.xhscdn.com/309.mp4","size":2000000,"width":720,"height":1280}]}}}}}]}}`

func TestParseXhsImageNote(t *testing.T) {
	notes := parseXhsFeed([]byte(xhsImageNote))
	if len(notes) != 1 {
		t.Fatalf("len=%d", len(notes))
	}
	n := notes[0]
	if n.Type != "normal" || n.NoteID != "650000000000000000000001" {
		t.Errorf("type=%q id=%q", n.Type, n.NoteID)
	}
	if n.Title != "海边散步｜傍晚的蓝色" {
		t.Errorf("title=%q", n.Title)
	}
	if !strings.Contains(n.Desc, "风停了") || n.Author != "示例作者📷" {
		t.Errorf("desc=%q author=%q", n.Desc, n.Author)
	}
	if n.LikedCount != 5 || n.CollectedCount != 1 || n.CommentCount != 0 {
		t.Errorf("counts liked=%d collected=%d comment=%d", n.LikedCount, n.CollectedCount, n.CommentCount)
	}
	if len(n.Tags) != 2 || n.Tags[0] != "海边" || n.Tags[1] != "傍晚" {
		t.Errorf("tags=%v", n.Tags)
	}
	if len(n.Images) != 2 {
		t.Fatalf("images=%d", len(n.Images))
	}
	// 第一张走 url_default, 第二张缺 url_default → 从 info_list WB_DFT 取。
	if n.Images[0].URL != "http://sns-webpic-qc.xhscdn.com/1.webp" || n.Images[1].URL != "http://sns-webpic-qc.xhscdn.com/2.webp" {
		t.Errorf("images=%v", n.Images)
	}
	if n.CoverURL != n.Images[0].URL {
		t.Errorf("cover=%q", n.CoverURL)
	}
	if n.PublishSec != 1767225600 {
		t.Errorf("publishSec=%d", n.PublishSec)
	}
}

func TestParseXhsVideoNote(t *testing.T) {
	notes := parseXhsFeed([]byte(xhsVideoNote))
	if len(notes) != 1 {
		t.Fatalf("len=%d", len(notes))
	}
	n := notes[0]
	if n.Type != "video" {
		t.Fatalf("type=%q", n.Type)
	}
	// h264 优先于 h265。
	if n.VideoURL != "http://sns-video-v6.xhscdn.com/259.mp4?sign=x" {
		t.Errorf("videoURL=%q (应选 h264)", n.VideoURL)
	}
	if n.VideoW != 720 || n.VideoH != 1280 || n.VideoSize != 3000000 {
		t.Errorf("w=%d h=%d size=%v", n.VideoW, n.VideoH, n.VideoSize)
	}
	if n.VideoDurationSec != 12 {
		t.Errorf("dur=%v (media.video.duration)", n.VideoDurationSec)
	}
	if n.CoverURL != "http://sns-webpic-qc.xhscdn.com/cover.webp" {
		t.Errorf("cover=%q", n.CoverURL)
	}
	if n.CommentCount != 40 || n.ShareCount != 60 || n.CollectedCount != 300 {
		t.Errorf("counts=%+v", n)
	}
}

func TestXhsBuildHTML(t *testing.T) {
	n := parseXhsFeed([]byte(xhsImageNote))[0]
	h := buildXhsHTML(xhsDisplayDesc(n.Desc), n.Images)
	// 正文不放 <h1> 标题: 标题走 MediaInfo.Title, 正文里不重复。
	if strings.Contains(h, "<h1>") {
		t.Errorf("正文不应含 <h1>: %s", h)
	}
	if !strings.Contains(h, "风停了") {
		t.Errorf("no body text: %s", h)
	}
	if strings.Count(h, "<img") != 2 {
		t.Errorf("img count: %s", h)
	}
}

func TestXhsDisplayDesc(t *testing.T) {
	// 话题标签 #xxx[话题]# 规整成 #xxx (保留话题, 去掉 [话题] 标记), 正文保留。
	got := xhsDisplayDesc("风停了，海面很静。\n#海边[话题]# #傍晚[话题]#")
	if got != "风停了，海面很静。\n#海边 #傍晚" {
		t.Errorf("xhsDisplayDesc=%q", got)
	}
}

func TestXhsCleanDesc(t *testing.T) {
	// cleanXhsDesc(仅用于标题派生): 剥掉 #xxx[话题]# 与 @提及。
	got := cleanXhsDesc("风停了，海面很静。\n#海边[话题]# #傍晚[话题]#")
	if got != "风停了，海面很静。" {
		t.Errorf("cleanXhsDesc=%q", got)
	}
	if cleanXhsDesc("#生活[话题]# #vlog[话题]# #日常[话题]#") != "" {
		t.Error("all-tags desc should clean to empty")
	}
}

// 显式标题优先: 全标签 desc 的视频笔记, 标题应取 note.title 而非标签拼接。
func TestXhsEmitPrefersExplicitTitle(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &XiaohongshuPlugin{bridge: newTestBridge(&sent)}
	// desc 全是话题标签, 但有真实 title。
	feed := `{"data":{"items":[{"model_type":"note","note_card":{"type":"video","note_id":"65000003","title":"一次徒步的记录","desc":"#生活[话题]# #vlog[话题]# #日常[话题]#","user":{"nickname":"张三"},"video":{"media":{"video":{"duration":30},"stream":{"h264":[{"master_url":"http://v/x.mp4","size":100,"width":720,"height":1280}]}}}}}]}}`
	p.handleFeed([]byte(feed))
	if len(sent) != 1 {
		t.Fatalf("len=%d", len(sent))
	}
	if sent[0].Title != "一次徒步的记录" {
		t.Errorf("Title=%q (应为显式 title, 不是标签拼接)", sent[0].Title)
	}
}

func TestParseXhsComments(t *testing.T) {
	body := []byte(`{"data":{"comments":[{"note_id":"6500","content":"好评","like_count":"5","user_info":{"nickname":"张三"}},{"content":"沙发"}]}}`)
	cs := parseXhsComments(body)
	if len(cs) != 2 {
		t.Fatalf("len=%d", len(cs))
	}
	if cs[0]["content"] != "好评" {
		t.Errorf("content=%v", cs[0]["content"])
	}
}

func TestXhsCommentEnrich(t *testing.T) {
	var gotID string
	var gotComments []map[string]interface{}
	p := &XiaohongshuPlugin{bridge: newTestBridge(nil)}
	p.bridge.EnrichBySession = func(externalID string, e sdk.CommentEnrichment) {
		gotID, gotComments = externalID, e.Comments
	}
	// note_id 来自 request query。
	p.handleComments("65000002", []byte(`{"data":{"comments":[{"content":"好"}]}}`))
	if gotID != "65000002" || len(gotComments) != 1 {
		t.Errorf("enrich id=%q comments=%d", gotID, len(gotComments))
	}
	// request 无 note_id → 从首条评论兜底取。
	gotID = ""
	p.handleComments("", []byte(`{"data":{"comments":[{"note_id":"fromcomment","content":"x"}]}}`))
	if gotID != "fromcomment" {
		t.Errorf("fallback note_id failed: %q", gotID)
	}
}

func TestXhsEmit(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &XiaohongshuPlugin{}
	p.bridge = newTestBridge(&sent)

	p.handleFeed([]byte(xhsImageNote))
	if len(sent) != 1 || sent[0].Classify != "article" || sent[0].SourcePlatform != "xiaohongshu" {
		t.Fatalf("image note → article emit failed: %+v", sent)
	}
	if sent[0].ExternalID != "650000000000000000000001" || len(sent[0].Topics) != 2 {
		t.Errorf("article meta: %+v", sent[0])
	}
	// 回归: article 结构必须带 Title + AuthorHandle (曾漏)。
	if sent[0].Title != "海边散步｜傍晚的蓝色" {
		t.Errorf("article Title 丢失: %q", sent[0].Title)
	}
	if sent[0].AuthorHandle != "650000000000000000000aaa" {
		t.Errorf("article AuthorHandle 丢失: %q", sent[0].AuthorHandle)
	}

	p.handleFeed([]byte(xhsVideoNote))
	if len(sent) != 2 || sent[1].Classify != "video" {
		t.Fatalf("video note → video emit failed: %+v", sent)
	}
	if sent[1].Url != "http://sns-video-v6.xhscdn.com/259.mp4?sign=x" || sent[1].Duration != 12 {
		t.Errorf("video meta: %+v", sent[1])
	}

	// 同一笔记再来一次不重复发 (按 note_id 去重)。
	p.handleFeed([]byte(xhsVideoNote))
	if len(sent) != 2 {
		t.Errorf("dedup by note_id failed, got %d", len(sent))
	}
}

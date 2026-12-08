package adapters

import (
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 按 www.zhihu.com/question/.../answer/... 保存页的结构构造 —— 主文档内嵌
// <script id="js-initialData"> 里的 entities.answers[<id>]。
const zhihuAnswerDoc = `<!DOCTYPE html><html><head><title>x</title></head><body><div id="root"></div><script id="js-initialData" type="text/json">{"initialState": {"entities": {"answers": {"1000000000000000001": {"id": "1000000000000000001", "content": "<p data-pid=\"p0000001\">第一段正文。</p><p>第二段正文。</p>", "excerpt": "第一段正文", "createdTime": 1767225600, "updatedTime": 1767225600, "voteupCount": 23, "commentCount": 2, "thanksCount": 1, "favlistsCount": 15, "ipInfo": "湖南", "author": {"id": "00000000000000000000000000000001", "name": "示例作者", "urlToken": "example-author", "avatarUrl": "https://picx.zhimg.com/v2-avatar1_l.jpg?source=x", "headline": "一句个人简介"}, "question": {"id": "1000000000000000002", "title": "怎样安排一个周末？", "type": "question"}}}, "articles": {}, "questions": {"1000000000000000002": {"id": "1000000000000000002", "detail": "<p>问题的补充说明。</p>"}}, "users": {}}}}</script></body></html>`

func TestParseZhihuAnswer(t *testing.T) {
	c := parseZhihuInitData([]byte(zhihuAnswerDoc), "answer", "1000000000000000001")
	if c == nil {
		t.Fatal("parse returned nil")
	}
	if c.Kind != "answer" || c.ID != "1000000000000000001" || c.QuestionID != "1000000000000000002" {
		t.Errorf("kind=%q id=%q qid=%q", c.Kind, c.ID, c.QuestionID)
	}
	if c.Title != "怎样安排一个周末？" {
		t.Errorf("title=%q", c.Title)
	}
	if c.Author != "示例作者" || c.AuthorToken != "example-author" {
		t.Errorf("author=%q token=%q", c.Author, c.AuthorToken)
	}
	if c.Avatar != "https://picx.zhimg.com/v2-avatar1_l.jpg?source=x" {
		t.Errorf("avatar=%q", c.Avatar)
	}
	if c.Location != "湖南" {
		t.Errorf("ipInfo=%q", c.Location)
	}
	if c.PublishSec != 1767225600 {
		t.Errorf("publishSec=%d", c.PublishSec)
	}
	if c.Voteup != 23 || c.CommentCnt != 2 || c.Thanks != 1 || c.Favlists != 15 {
		t.Errorf("counts voteup=%d comment=%d thanks=%d fav=%d", c.Voteup, c.CommentCnt, c.Thanks, c.Favlists)
	}
	if !strings.Contains(c.HTML, "<p") {
		t.Errorf("html missing <p>: %q", c.HTML)
	}
	if c.QuestionDetail == "" {
		t.Errorf("questionDetail empty, want entities.questions[qid].detail")
	}
	// 保存的正文顶部拼问题补充说明 + 分隔线。
	built := buildZhihuHTML(c)
	if !strings.Contains(built, `class="zhihu-question-detail"`) || !strings.Contains(built, "问题的补充说明") {
		t.Errorf("built html missing question detail section: %q", built)
	}
	if strings.Index(built, "zhihu-question-detail") > strings.Index(built, "第一段正文") {
		t.Errorf("question detail should precede answer body")
	}
}

// wrong targetID(SPA 软导航后 js-initialData 陈旧的模拟)→ 实体 id 对不上 → nil。
func TestParseZhihuAnswer_StaleGuard(t *testing.T) {
	if c := parseZhihuInitData([]byte(zhihuAnswerDoc), "answer", "9999999999"); c != nil {
		t.Errorf("expected nil for mismatched id, got id=%q", c.ID)
	}
}

// emit → 一条 article MediaInfo, 平台/规范链/去重正确。
func TestZhihuEmit(t *testing.T) {
	var sink []sdk.MediaInfo
	p := &ZhihuPlugin{bridge: newTestBridge(&sink)}
	c := parseZhihuInitData([]byte(zhihuAnswerDoc), "answer", "1000000000000000001")
	p.emit(c)
	p.emit(c) // 二次应被 MediaIsMarked 去重
	if len(sink) != 1 {
		t.Fatalf("emit count=%d, want 1 (dedup)", len(sink))
	}
	mi := sink[0]
	if mi.SourcePlatform != "zhihu" || mi.Classify != "article" || mi.Suffix != ".html" {
		t.Errorf("platform=%q classify=%q suffix=%q", mi.SourcePlatform, mi.Classify, mi.Suffix)
	}
	if mi.ExternalID != "1000000000000000001" || mi.Title != "怎样安排一个周末？" {
		t.Errorf("externalID=%q title=%q", mi.ExternalID, mi.Title)
	}
	if !strings.Contains(mi.CanonicalURL, "question/1000000000000000002/answer/1000000000000000001") {
		t.Errorf("canonical=%q", mi.CanonicalURL)
	}
	if mi.LikeCount != 23 || mi.OtherData["location"] != "湖南" {
		t.Errorf("like=%d location=%q", mi.LikeCount, mi.OtherData["location"])
	}
	if mi.OtherData["author_bio"] == "" {
		t.Errorf("author_bio empty, want author.headline propagated")
	}
}

// 按 zhuanlan.zhihu.com/p/<id> 保存页的结构构造 —— entities.articles[<id>]。
const zhihuArticleDoc = `<!DOCTYPE html><html><body><script id="js-initialData" type="text/json">{"initialState": {"entities": {"answers": {}, "articles": {"1000000000000000003": {"id": "1000000000000000003", "title": "一篇专栏文章", "content": "<p data-pid=\"p0000002\">专栏正文。</p><img src=\"https://pic3.zhimg.com/v2-x.jpg\"/>", "excerpt": "<img src=\"https://pic3.zhimg.com/v2-excerpt", "imageUrl": "https://picx.zhimg.com/v2-cover_720w.jpg?source=x", "ipInfo": "上海", "created": 1767225600, "updated": 1767312000, "voteupCount": 7, "commentCount": 3, "favlistsCount": 2, "topics": [{"url": "https://www.zhihu.com/api/v4/topics/19550447", "type": "topic", "id": "19550447", "name": "小说"}], "author": {"id": "00000000000000000000000000000002", "name": "专栏作者", "urlToken": "column-author", "avatarUrl": "https://pic1.zhimg.com/v2-avatar2_l.jpg?source=x"}}}, "questions": {}, "users": {}}}}</script></body></html>`

func TestParseZhihuArticle(t *testing.T) {
	c := parseZhihuInitData([]byte(zhihuArticleDoc), "article", "1000000000000000003")
	if c == nil {
		t.Fatal("parse returned nil")
	}
	if c.Kind != "article" || c.ID != "1000000000000000003" {
		t.Errorf("kind=%q id=%q", c.Kind, c.ID)
	}
	if c.Title != "一篇专栏文章" {
		t.Errorf("title=%q", c.Title)
	}
	if c.Author != "专栏作者" || c.AuthorToken != "column-author" {
		t.Errorf("author=%q token=%q", c.Author, c.AuthorToken)
	}
	if c.Cover != "https://picx.zhimg.com/v2-cover_720w.jpg?source=x" {
		t.Errorf("cover=%q", c.Cover)
	}
	if c.Location != "上海" {
		t.Errorf("ipInfo=%q", c.Location)
	}
	if c.PublishSec != 1767225600 || c.UpdatedSec != 1767312000 {
		t.Errorf("created=%d updated=%d", c.PublishSec, c.UpdatedSec)
	}
	if c.Voteup != 7 || c.CommentCnt != 3 || c.Favlists != 2 {
		t.Errorf("voteup=%d comment=%d fav=%d", c.Voteup, c.CommentCnt, c.Favlists)
	}
	if len(c.Tags) != 1 || c.Tags[0] != "小说" {
		t.Errorf("tags=%v", c.Tags)
	}
}

func TestZhihuArticleEmit(t *testing.T) {
	var sink []sdk.MediaInfo
	p := &ZhihuPlugin{bridge: newTestBridge(&sink)}
	p.emit(parseZhihuInitData([]byte(zhihuArticleDoc), "article", "1000000000000000003"))
	if len(sink) != 1 {
		t.Fatalf("emit count=%d", len(sink))
	}
	mi := sink[0]
	if mi.SourcePlatform != "zhihu" || mi.Classify != "article" {
		t.Errorf("platform=%q classify=%q", mi.SourcePlatform, mi.Classify)
	}
	if !strings.Contains(mi.CanonicalURL, "zhuanlan.zhihu.com/p/1000000000000000003") {
		t.Errorf("canonical=%q", mi.CanonicalURL)
	}
	if len(mi.Topics) != 1 || mi.FavCount != 2 {
		t.Errorf("topics=%v fav=%d", mi.Topics, mi.FavCount)
	}
	if strings.Contains(mi.Description, "<") {
		t.Errorf("caption still has HTML: %q", mi.Description)
	}
}

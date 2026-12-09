// zhihu.go —— 知乎适配器 (Category: Specific)。
//
// 知乎把回答/文章正文 SSR 进主文档的 <script id="js-initialData"> JSON 里
// (entities.answers[<id>] / entities.articles[<id>])。本插件拦主文档 text/html 响应,
// 从中 regex 抽出该段 JSON, 解出一个条目 (Classify=article)。
//
//   - 回答:   www.zhihu.com/question/<qid>/answer/<aid>  |  www.zhihu.com/answer/<aid>
//   - 专栏文章: zhuanlan.zhihu.com/p/<id>                  |  www.zhihu.com/p/<id>
//
// 与 wx_article 的异同:
//   - 同: 强制 Accept-Encoding: gzip (知乎主文档默认 Brotli, 我们不解); 拦主文档解 body。
//   - 异: **不改写响应**(不做离线优化/注入), 只旁路嗅探 → 把原始 body 原样 restore 给浏览器
//     (保留 Content-Encoding, 浏览器自解), 另拷一份解压副本供解析。返回非 nil resp 以"接管"
//     该文档(宿主不再调度后续插件, 同一文档不会被再报出一次)。
//   - 正文 <img>(zhimg.com)保留在 SaveContent 的 HTML 里, 由外壳保存时
//     下载到本地(防盗链 Referer 取文章页自身域名)。
//
// 评论: 知乎评论走独立 XHR(/api/v4/comment_v5/...), 不在 js-initialData
// (entities.comments 为空)。v1 不采评论, 留待后续(嗅探评论 API 后走 EnrichBySession)。
//
// 字段路径来自保存页 (entities.answers[<id>]):
//
//	{id(str), content(HTML str), excerpt, createdTime/updatedTime(int 秒), voteupCount/
//	 commentCount/thanksCount/favlistsCount(int), ipInfo(str),
//	 author{name,id,urlToken,avatarUrl,headline}, question{id,title}}
//
// 专栏文章 entities.articles[<id>] 字段(title/content/created/updated/voteupCount/
//
//	commentCount/imageUrl/author)按知乎既有 schema 写, 待一份真实 zhuanlan 保存页核对。
package adapters

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"
)

type ZhihuPlugin struct {
	bridge *sdk.Bridge
}

func init() { Register(&ZhihuPlugin{}) }

func (p *ZhihuPlugin) Name() string                 { return "zhihu" }
func (p *ZhihuPlugin) Category() sdk.Category       { return sdk.CategorySpecific }
func (p *ZhihuPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

var (
	zhihuAnswerRe  = regexp.MustCompile(`^/(?:question/\d+/)?answer/(\d+)`)
	zhihuArticleRe = regexp.MustCompile(`^/p/(\d+)`)
	// 抽主文档里的 js-initialData JSON(script 文本本身就是合法 JSON, 无需 HTML 反转义)。
	zhihuInitDataRe = regexp.MustCompile(`(?s)<script id="js-initialData"[^>]*>(.*?)</script>`)
	zhihuTagRe      = regexp.MustCompile(`<[^>]*>?`) // 去 HTML 标签(含末尾未闭合 <…; excerpt 转纯文本 caption)
)

// zhihuMatch 只认回答/文章主文档 URL —— 图片/API/静态资源请求不进本插件
// (Matches 同时决定 OnRequest 是否强制 gzip 与 OnResponse 是否处理)。
func (p *ZhihuPlugin) Matches(host, path string) bool {
	if !strings.Contains(host, "zhihu.com") {
		return false
	}
	return zhihuAnswerRe.MatchString(path) || zhihuArticleRe.MatchString(path)
}

func (p *ZhihuPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	// 强制 gzip 避免 Brotli(知乎主文档默认 br, 我们只解 gzip)。仅对回答/文章文档。
	if p.Matches(r.Host, r.URL.Path) {
		r.Header.Set("Accept-Encoding", "gzip")
	}
	return nil, nil
}

func (p *ZhihuPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || resp.StatusCode != 200 || resp.Body == nil {
		return nil
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	kind, targetID := zhihuKindFromPath(resp.Request.URL.Path)
	if kind == "" {
		return nil
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	// **原样 restore**: 保留原始(可能 gzip)字节 + Content-Encoding 头, 浏览器自解, 我们不改。
	resp.Body = io.NopCloser(bytes.NewReader(raw))

	// 解压一份副本供解析(gzip; 非 gzip 直接用 raw)。
	decoded := raw
	if strings.Contains(resp.Header.Get("Content-Encoding"), "gzip") {
		if gz, gerr := gzip.NewReader(bytes.NewReader(raw)); gerr == nil {
			if d, derr := io.ReadAll(gz); derr == nil {
				decoded = d
			}
			gz.Close()
		}
	}

	safeGo(func() { p.handleDoc(decoded, kind, targetID) })
	return resp // 接管该文档, 宿主不再调度后续插件, 不会被再报出一次
}

// zhihuKindFromPath 从路径判类型 + 抽目标 id。
func zhihuKindFromPath(path string) (kind, id string) {
	if m := zhihuAnswerRe.FindStringSubmatch(path); m != nil {
		return "answer", m[1]
	}
	if m := zhihuArticleRe.FindStringSubmatch(path); m != nil {
		return "article", m[1]
	}
	return "", ""
}

// ---- 纯解析 (可单测) --------------------------------------------------

type zhihuContent struct {
	Kind           string // "answer" | "article"
	ID             string
	QuestionID     string
	Title          string // 回答: 问题标题; 文章: 文章标题
	QuestionDetail string // 回答: 问题补充说明 HTML(entities.questions[qid].detail)
	HTML           string // 正文 HTML
	Excerpt        string
	Author         string
	AuthorToken    string // urlToken —— 稳定 handle
	Avatar         string
	Headline       string // 作者一句话简介(author.headline)
	Location       string
	PublishSec     int64
	UpdatedSec     int64
	Voteup         int
	CommentCnt     int
	Thanks         int
	Favlists       int
	Cover          string
	Tags           []string // 专栏文章 topics[].name(type=topic)
}

// zhihuEpoch 读时间戳字段, 兼容 JSON number 与数字字符串(知乎不同接口/版本两种都出现过)。
func zhihuEpoch(m map[string]interface{}, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

// parseZhihuInitData 从主文档字节抽 js-initialData → entities.{answers|articles}[id]。
func parseZhihuInitData(body []byte, kind, targetID string) *zhihuContent {
	m := zhihuInitDataRe.FindSubmatch(body)
	if m == nil {
		return nil
	}
	var root map[string]interface{}
	if err := json.Unmarshal(m[1], &root); err != nil {
		return nil
	}
	entities := jMap(jMap(root, "initialState"), "entities")
	if entities == nil {
		return nil
	}

	if kind == "answer" {
		e := jMap(jMap(entities, "answers"), targetID)
		if e == nil || jStr(e, "id") != targetID {
			return nil
		}
		c := &zhihuContent{
			Kind:       "answer",
			ID:         targetID,
			HTML:       jStr(e, "content"),
			Excerpt:    jStr(e, "excerpt"),
			Location:   jStr(e, "ipInfo"),
			PublishSec: zhihuEpoch(e, "createdTime"),
			UpdatedSec: zhihuEpoch(e, "updatedTime"),
			Voteup:     jInt(e, "voteupCount"),
			CommentCnt: jInt(e, "commentCount"),
			Thanks:     jInt(e, "thanksCount"),
			Favlists:   jInt(e, "favlistsCount"),
		}
		if q := jMap(e, "question"); q != nil {
			c.QuestionID = jStr(q, "id")
			c.Title = jStr(q, "title")
		}
		// 问题补充说明在 entities.questions[qid].detail(回答里的 question stub 无 detail)。
		if qe := jMap(jMap(entities, "questions"), c.QuestionID); qe != nil {
			c.QuestionDetail = jStr(qe, "detail")
		}
		if au := jMap(e, "author"); au != nil {
			c.Author, c.AuthorToken, c.Avatar = jStr(au, "name"), jStr(au, "urlToken"), jStr(au, "avatarUrl")
			c.Headline = jStr(au, "headline")
		}
		return c
	}

	// article (专栏) —— 字段名待 zhuanlan 样本核对。
	e := jMap(jMap(entities, "articles"), targetID)
	if e == nil || jStr(e, "id") != targetID {
		return nil
	}
	c := &zhihuContent{
		Kind:       "article",
		ID:         targetID,
		Title:      jStr(e, "title"),
		HTML:       jStr(e, "content"),
		Excerpt:    jStr(e, "excerpt"),
		Cover:      jStr(e, "imageUrl"),
		Location:   jStr(e, "ipInfo"),
		PublishSec: zhihuEpoch(e, "created"),
		UpdatedSec: zhihuEpoch(e, "updated"),
		Voteup:     jInt(e, "voteupCount"),
		CommentCnt: jInt(e, "commentCount"),
		Favlists:   jInt(e, "favlistsCount"),
	}
	for _, t := range jSlice(e, "topics") {
		if tm, ok := t.(map[string]interface{}); ok {
			if name := jStr(tm, "name"); name != "" && jStr(tm, "type") == "topic" {
				c.Tags = append(c.Tags, name)
			}
		}
	}
	if au := jMap(e, "author"); au != nil {
		c.Author, c.AuthorToken, c.Avatar = jStr(au, "name"), jStr(au, "urlToken"), jStr(au, "avatarUrl")
		c.Headline = jStr(au, "headline")
	}
	return c
}

// buildZhihuHTML 包一层 <article>(正文本身已是 HTML)。**不放 <h1> 标题** —— 标题走
// MediaInfo.Title, 正文里再放一次就重复了。
func buildZhihuHTML(c *zhihuContent) string {
	var b strings.Builder
	b.WriteString(`<article class="zhihu-` + c.Kind + `">`)
	// 回答: 问题补充说明拼在正文顶部 + <hr/> 分隔(标题就是问题, 这段是问题的补充说明)。
	if c.Kind == "answer" && c.QuestionDetail != "" {
		b.WriteString(`<section class="zhihu-question-detail">` + c.QuestionDetail + `</section><hr/>`)
	}
	b.WriteString(c.HTML)
	b.WriteString(`</article>`)
	return b.String()
}

func zhihuCanonical(c *zhihuContent) string {
	if c.Kind == "answer" {
		if c.QuestionID != "" {
			return "https://www.zhihu.com/question/" + c.QuestionID + "/answer/" + c.ID
		}
		return "https://www.zhihu.com/answer/" + c.ID
	}
	return "https://zhuanlan.zhihu.com/p/" + c.ID
}

// ---- 发射 ------------------------------------------------------------

func (p *ZhihuPlugin) handleDoc(body []byte, kind, targetID string) {
	c := parseZhihuInitData(body, kind, targetID)
	if c == nil || c.HTML == "" {
		return
	}
	p.emit(c)
}

func (p *ZhihuPlugin) emit(c *zhihuContent) {
	// 按 类型+id 去重(一条回答/文章只发一次, 经 MarkMedia 标记)。
	sign := sdk.Md5("zhihu-" + c.Kind + ":" + c.ID)
	if p.bridge.MediaIsMarked(sign) {
		return
	}

	// excerpt 在专栏文章里可能含 HTML(首图 <img> 等), caption 去标签留纯文本。
	caption := strings.TrimSpace(zhihuTagRe.ReplaceAllString(c.Excerpt, " "))
	if caption == "" {
		caption = c.Title
	}
	other := map[string]string{}
	if c.Location != "" {
		other["location"] = c.Location
	}
	if c.Headline != "" {
		other["author_bio"] = c.Headline
	}

	id, err := gonanoid.New()
	if err != nil {
		id = sign
	}

	res := sdk.MediaInfo{
		Id:             id,
		Url:            zhihuCanonical(c),
		UrlSign:        sign,
		CoverUrl:       c.Cover,
		Domain:         "zhihu.com",
		Classify:       "article",
		Suffix:         ".html",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "text/html",
		SourcePlatform: "zhihu",
		Title:          c.Title,
		Description:    caption,
		Author:         c.Author,
		AuthorHandle:   c.AuthorToken, // 稳定 handle(urlToken)
		AuthorAvatar:   c.Avatar,
		PublishTime:    c.PublishSec,
		ExternalID:     c.ID,
		CanonicalURL:   zhihuCanonical(c),
		Topics:         c.Tags,   // 专栏文章话题标签(回答暂无, 为空)
		LikeCount:      c.Voteup, // 知乎"赞同"数, 对齐 like 语义
		CommentCount:   c.CommentCnt,
		FavCount:       c.Favlists,
		// 只看回答与专栏文章的主文档, 它只在打开这一页时加载; 站内的推荐与列表走接口, 不经过这里。
		Played:    true,
		OtherData: other,
	}
	if p.bridge.SaveContent != nil {
		p.bridge.SaveContent(res.Id, []byte(buildZhihuHTML(c)))
	}
	p.bridge.MarkMedia(sign)
	p.bridge.Send("newResources", res)
}

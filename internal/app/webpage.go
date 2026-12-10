package app

// webpage.go —— 通用网页: 没有专门适配器的网站, 打开的网页提取正文后列出, 可以下载。
//
// 判断一个网页要不要列出:
//  1. 只看浏览器打开网页时的主文档 (sdk.IsNavigation) 且是 text/html 的响应;
//     iframe 里的广告、接口返回的 HTML 片段都不算。
//  2. 广告、追踪与搜索结果页一票否决 (adBlocklist)。
//  3. 按页面结构判断像不像一篇正文 (looksLikeArticle), 挡掉应用外壳、列表页等;
//     打开了「网页宽松」时放宽为 2 KB 以上的网页都算。
//
// 通过的页面用 Readability 提取正文。它是 Mozilla Readability.js 0.6.0 的 Go 移植;
// 对所有网页一视同仁, 不针对任何网站做专门解析。
// 提取在列出时就做, 只留下提取出的文章, 不在内存里留整页 HTML; 提取不出正文的页面不列出。
//
// 有专门适配器的网站 (adapterSites) 由各自的适配器处理, 这里跳过, 免得同一条内容出现两次。
// 例外是其中的文字页面 (textSites): 适配器读不出内容时不接管, 网页接着交到这里兜底。多半是网站
// 改版了, 用通用解析列出, 总比什么都没有好; 适配器读得出时已经接管, 不会走到这里。
//
// 这个适配器只在独立程序里用, 不放进 internal/adapters: 插件模式下, 宿主有自己的通用网页。

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"
	"golang.org/x/net/html/charset"
	"golang.org/x/net/publicsuffix"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

const (
	webpageName = "web"
	// maxWebpageBytes 以上的网页不看: 正文页面到不了这么大, 读进内存也不划算。
	maxWebpageBytes = 8 << 20
	// minWebpageText 是提取出的正文至少要有的字数, 少于它的多半是外壳或导航页。
	minWebpageText = 200
	// minFallbackText 是兜底时正文至少要有的字数。地址已经说明这是内容页, 不必挡列表页, 简短的资料也要。
	minFallbackText = 40
)

// adapterSites 是有专门适配器的网站。新增适配器时把它的网站加进来。
var adapterSites = []string{
	"weixin.qq.com", "douyin.com", "bilibili.com", "xiaohongshu.com",
	"youtube.com", "zhihu.com", "linkedin.com", "music.163.com",
}

// textSite 是有专门适配器、以文字为主的一类页面。
type textSite struct {
	adapter  string // 适配器的名字, 写日志用
	platform string // MediaInfo.SourcePlatform, 与适配器报的相同, 列表里归到同一个来源
	host     string
	path     *regexp.Regexp // 内容页的路径; 首页、列表页不兜底
	suffix   *regexp.Regexp // 网页标题末尾的网站名
}

var textSites = []textSite{
	{"linkedin_profile", "linkedin", "linkedin.com", regexp.MustCompile(`^/in/[^/]+/?$`), regexp.MustCompile(`\s*\|\s*(LinkedIn|领英)$`)},
	{"zhihu", "zhihu", "zhihu.com", regexp.MustCompile(`^/((question/\d+/)?answer|p)/\d+/?$`), regexp.MustCompile(`\s*-\s*知乎$`)},
	{"wx_article", "wechat", "mp.weixin.qq.com", regexp.MustCompile(`^/s(/[^/]+)?$`), nil},
}

// otherKeyFallback 标明条目是兜底的通用解析列出的, 界面据此提醒内容可能不全。
const otherKeyFallback = "fallback"

func textSiteOf(host, path string) *textSite {
	for i := range textSites {
		if s := &textSites[i]; onSite(host, []string{s.host}) && s.path.MatchString(path) {
			return s
		}
	}
	return nil
}

var (
	// unreadCount 是网页标题开头的未读消息数, 如「(3) 」「(3 封私信) 」。
	unreadCount = regexp.MustCompile(`^\(\d+[^)]*\)\s*`)
	// noticeText 是登录、验证与内容已删除的提示里的话。写成完整的说法: 只写「注册」「验证」, 会把
	// 注册会计师、芯片验证工程师的资料也当成提示。
	noticeText = regexp.MustCompile(`(?i)请.{0,4}登录|登录后|立即登录|扫码登录|注册账号|立即注册|环境异常|安全验证|完成验证|验证码|` +
		`被.{0,8}删除|因违规|无法查看|(页面|内容|链接|文章|用户|账号).{0,6}不存在|` +
		`\b(sign|log) ?in\b|\bsign ?up\b|\bjoin now\b|\bcaptcha\b|\bsecurity (check|verification)\b|\bverify (you|it)|` +
		`\bpage (not found|doesn.t exist)|\bno longer available\b`)
	loginTitle    = regexp.MustCompile(`(?i)登录|注册账号|\b(sign|log) ?(in|up)\b`)
	passwordInput = regexp.MustCompile(`(?i)type=["']?password`)
)

// isNotice 判断兜底的网页是不是登录、验证或内容已删除的提示, 这些不是改版, 不列出。
// 提示都很短; 登录页附带的条款可能较长, 按标题与密码框认。
func isNotice(body []byte, title, text string, length int) bool {
	password := passwordInput.Match(body)
	if password && loginTitle.MatchString(title) {
		return true
	}
	return length < minWebpageText && (password || noticeText.MatchString(title+" "+text))
}

// adBlocklist 是广告、追踪与搜索结果页, 每项是 host[/path]:
// host 可以是 *.example.com (含子域) 或 example.com; path 省略表示任意, 以 * 结尾表示前缀。
var adBlocklist = []string{
	"*.doubleclick.net",
	"*.googlesyndication.com",
	"*.googleadservices.com",
	"*.google-analytics.com",
	"*.googletagmanager.com",
	"*.adservice.google.com",
	"*.scorecardresearch.com",
	"*.adnxs.com",
	"*.adsystem.com",
	"*.criteo.com",
	"*.taboola.com",
	"*.outbrain.com",
	"*.aplus.aliyun.com",
	"*.hm.baidu.com",
	"*.cnzz.com",
	"*.umeng.com",
	"google.com/search",
	"www.google.com/search",
	"*.bing.com/search",
	"*.baidu.com/s",
}

type webpagePlugin struct {
	bridge *sdk.Bridge
	sem    chan struct{} // 同时提取的网页数
	relax  func() bool   // 「网页宽松」打开着; nil 表示关
}

func newWebpagePlugin() *webpagePlugin {
	return &webpagePlugin{sem: make(chan struct{}, 2)}
}

func (p *webpagePlugin) Name() string            { return webpageName }
func (p *webpagePlugin) Title() string           { return lang.T("其它网站", "Other sites") }
func (p *webpagePlugin) Category() sdk.Category  { return sdk.CategoryGeneric }
func (p *webpagePlugin) SetBridge(b *sdk.Bridge) { p.bridge = b }
func (p *webpagePlugin) Matches(host, path string) bool {
	if onSite(host, []string{"linkedin.com"}) && strings.HasPrefix(path, "/pulse/") {
		return true // LinkedIn 的适配器只管个人主页, 文章当作普通网页提取
	}
	if textSiteOf(host, path) != nil {
		return true
	}
	return !onSite(host, adapterSites) && !adBlocked(host, path)
}

func (p *webpagePlugin) OnRequest(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

// OnResponse 读出网页, 原样交还浏览器, 在后台提取正文。
func (p *webpagePlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	r := resp.Request
	if r == nil || resp.StatusCode != http.StatusOK || !sdk.IsNavigation(r) {
		return nil
	}
	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(strings.ToLower(contentType), "text/html") {
		return nil
	}
	// 代理转发时由 Go 的 Transport 要 gzip 并自动解压, 到这里一般已是原文; 仍压缩着的只认 gzip。
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if enc != "" && enc != "gzip" && enc != "identity" {
		return nil
	}
	pageURL := documentURL(r)
	if pageURL == "" || p.bridge.MediaIsMarked(webpageKey(pageURL)) {
		return nil
	}

	raw, complete := readUpTo(resp.Body, maxWebpageBytes)
	resp.Body = restoreReadBody(raw, resp.Body, complete)
	if !complete {
		return resp
	}
	body := raw
	if enc == "gzip" {
		if body, complete = gunzipUpTo(raw, 2*maxWebpageBytes); !complete {
			return resp
		}
	}
	site := textSiteOf(r.Host, r.URL.Path)
	if site == nil && !looksLikeArticle(body, p.relax != nil && p.relax()) {
		return resp
	}
	// 先记下这个网页, 同一网页重复打开时不再提取; 清空列表后会重新列出。
	p.bridge.MarkMedia(webpageKey(pageURL))
	go p.extract(body, contentType, pageURL, site)
	return resp
}

func (p *webpagePlugin) extract(body []byte, contentType, pageURL string, site *textSite) {
	p.sem <- struct{}{}
	defer func() { <-p.sem }()
	defer func() {
		// Readability 处理的是任意网页, 万一出错只丢掉这一页。
		if v := recover(); v != nil {
			log.Printf("[web] %s: extract panic: %v", pageURL, v)
		}
	}()
	m, page, ok := extractWebpage(body, contentType, pageURL, site)
	if site != nil {
		if ok {
			log.Printf("[web] %s 没有读出 %s, 可能是网站改版了, 已用通用解析列出", site.adapter, pageURL)
		} else {
			log.Printf("[web] %s 没有读出 %s, 通用解析也没有读出正文, 或者是登录、验证、已删除的提示", site.adapter, pageURL)
		}
	}
	if !ok {
		return
	}
	if id, err := gonanoid.New(); err == nil {
		m.Id = id
	}
	p.bridge.SaveContent(m.Id, page)
	p.bridge.Send("newResources", m)
}

// extractWebpage 用 Readability 提取正文, 返回列表里的条目与要保存的页面。提取不出正文时 ok 为 false。
// site 不为 nil 时是给专门适配器兜底。
func extractWebpage(body []byte, contentType, pageURL string, site *textSite) (m sdk.MediaInfo, page []byte, ok bool) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return m, nil, false
	}
	if site != nil {
		// 公众号文章的图片地址写在 data-src 里, 正文等脚本运行后才显示; Readability 会丢掉看不见的内容。
		body = bytes.ReplaceAll(body, []byte(` data-src="`), []byte(` src="`))
		body = bytes.ReplaceAll(body, []byte("visibility: hidden"), []byte("visibility: visible"))
	}
	// 网页不一定是 UTF-8 (不少中文网站仍用 GBK), 先按页面声明的编码转换。
	src, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return m, nil, false
	}
	art, err := readability.FromReader(src, u)
	if err != nil || art.Node == nil {
		return m, nil, false
	}
	var text strings.Builder
	if art.RenderText(&text) != nil {
		return m, nil, false
	}
	least := minWebpageText
	if site != nil {
		least = minFallbackText
	}
	length := utf8.RuneCountInString(strings.Join(strings.Fields(text.String()), ""))
	if length < least || site != nil && isNotice(body, art.Title(), text.String(), length) {
		return m, nil, false
	}
	var content bytes.Buffer
	if art.RenderHTML(&content) != nil {
		return m, nil, false
	}

	title := strings.TrimSpace(art.Title())
	if site != nil {
		title = unreadCount.ReplaceAllString(title, "")
		if site.suffix != nil {
			title = site.suffix.ReplaceAllString(title, "")
		}
	}
	title = clip(firstNonEmpty(title, u.Hostname()), 200)
	byline := clip(strings.TrimSpace(art.Byline()), 80)
	var published int64
	if t, err := art.PublishedTime(); err == nil && t.Year() > 1990 {
		published = t.Unix()
	}
	sum := md5.Sum([]byte(pageURL))
	m = sdk.MediaInfo{
		Id:           hex.EncodeToString(sum[:]),
		Url:          pageURL,
		UrlSign:      hex.EncodeToString(sum[:]),
		CoverUrl:     absoluteURL(u, art.ImageURL()),
		Domain:       siteOf(u.Hostname()),
		Classify:     "article",
		Suffix:       ".html",
		ContentType:  "text/html",
		Title:        title,
		Description:  clip(art.Excerpt(), 300),
		Author:       byline,
		CanonicalURL: pageURL,
		PublishTime:  published,
		// 只看浏览器打开网页时的主文档, 报出即打开过。
		Played:    true,
		OtherData: map[string]string{},
	}
	if site != nil {
		m.SourcePlatform = site.platform
		m.OtherData[otherKeyFallback] = "1"
	}
	page = readablePage(art, title, byline, pageURL, content.String(), published)
	m.Size = float64(len(page))
	return m, page, true
}

// readablePage 把提取出的正文排成一个可以直接打开的网页: 标题、作者、网站与原网页链接, 然后是正文。
func readablePage(art readability.Article, title, byline, pageURL, content string, published int64) []byte {
	var meta []string
	if byline != "" {
		meta = append(meta, html.EscapeString(byline))
	}
	if site := strings.TrimSpace(art.SiteName()); site != "" && site != byline {
		meta = append(meta, html.EscapeString(clip(site, 80)))
	}
	if published > 0 {
		meta = append(meta, time.Unix(published, 0).Format("2006-01-02"))
	}
	meta = append(meta, fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(pageURL), lang.T("原网页", "Original page")))
	lang := ""
	if l := strings.TrimSpace(art.Language()); l != "" {
		lang = fmt.Sprintf(` lang="%s"`, html.EscapeString(l))
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html>
<html%s>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>%s</style>
</head>
<body>
<article>
<header>
<h1>%s</h1>
<p class="meta">%s</p>
</header>
%s
</article>
</body>
</html>
`, lang, html.EscapeString(title), readableCSS, html.EscapeString(title), strings.Join(meta, " · "), content)
	return []byte(b.String())
}

const readableCSS = `
:root { color-scheme: light dark; }
body { margin: 0; background: #fff; color: #1f2328;
  font: 17px/1.8 -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif; }
article { max-width: 42em; margin: 0 auto; padding: 48px 24px 96px; overflow-wrap: break-word; }
h1 { margin: 0 0 .4em; font-size: 1.75em; line-height: 1.35; }
.meta { margin: 0 0 2.2em; color: #6b7280; font-size: .88em; }
.meta a { color: inherit; }
a { color: #0f7a66; }
img, video, svg, figure, iframe { max-width: 100%; height: auto; }
figure { margin: 1.5em 0; }
figcaption { color: #6b7280; font-size: .88em; }
blockquote { margin: 1.2em 0; padding: 0 1em; border-left: 3px solid #d0d7de; color: #4b5563; }
pre { overflow: auto; padding: 12px 14px; border-radius: 8px; background: #f3f4f6; font-size: .86em; line-height: 1.6; }
code { font-family: ui-monospace, "SF Mono", Menlo, Consolas, monospace; font-size: .92em; }
table { border-collapse: collapse; }
td, th { padding: 4px 8px; border: 1px solid #d0d7de; }
@media (prefers-color-scheme: dark) {
  body { background: #161a19; color: #e3e8e6; }
  .meta, figcaption { color: #9aa5a2; }
  a { color: #5fd1b2; }
  blockquote { border-color: #3a4441; color: #b8c2bf; }
  pre { background: #222927; }
  td, th { border-color: #3a4441; }
}
`

// looksLikeArticle 判断网页像不像一篇正文:
// 声明了 og:type=article、有 <article> 标签, 或者至少 3 KB 且有 3 个以上段落。
// relax 为 true (打开了「网页宽松」) 时, 至少 2 KB 的网页都算, 用来找回结构不典型的正文页;
// 提取出的正文仍要有 minWebpageText 个字才列出。
func looksLikeArticle(body []byte, relax bool) bool {
	if bytes.Contains(body, []byte(`og:type" content="article"`)) || bytes.Contains(body, []byte("<article")) {
		return true
	}
	if relax {
		return len(body) >= 2000
	}
	return len(body) >= 3000 && bytes.Count(body, []byte("<p")) >= 3
}

// documentURL 是网页或资源的完整地址, 去掉 # 之后的部分与默认端口。经 CONNECT 来的请求, 地址里
// 总带着 :443; 留着它就与适配器和网页里写的同一个地址对不上。
func documentURL(r *http.Request) string {
	u := *r.URL
	if u.Host == "" {
		u.Host = r.Host
	}
	if u.Scheme == "" {
		u.Scheme = "https" // 解密后的请求; 明文 HTTP 经代理时地址本来就是完整的
	}
	if u.Host == "" {
		return ""
	}
	if p := u.Port(); (u.Scheme == "https" && p == "443") || (u.Scheme == "http" && p == "80") {
		u.Host = strings.TrimSuffix(u.Host, ":"+p)
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

func webpageKey(pageURL string) string { return "web:" + pageURL }

// onSite 判断 host 是不是 sites 里的网站或它们的子域。
func onSite(host string, sites []string) bool {
	host = strings.ToLower(stripPort(host))
	for _, s := range sites {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}

// adBlocked 判断 host+path 是否在广告、追踪与搜索结果页名单里。
func adBlocked(host, path string) bool {
	host = strings.ToLower(stripPort(host))
	for _, rule := range adBlocklist {
		hostPat, pathPat := rule, ""
		if i := strings.Index(rule, "/"); i >= 0 {
			hostPat, pathPat = rule[:i], rule[i:]
		}
		if matchHost(host, hostPat) && matchPath(path, pathPat) {
			return true
		}
	}
	return false
}

func matchHost(host, pattern string) bool {
	if strings.HasPrefix(pattern, "*.") {
		d := pattern[2:]
		return host == d || strings.HasSuffix(host, "."+d)
	}
	return host == pattern
}

func matchPath(path, pattern string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(path, strings.TrimSuffix(pattern, "*"))
	}
	return path == pattern
}

// siteOf 是网页来自的网站, 取可注册的域名: news.example.com 与 www.example.com 都是 example.com。
func siteOf(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if net.ParseIP(host) != nil {
		return host
	}
	if s, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return s
	}
	return strings.TrimPrefix(host, "www.")
}

func absoluteURL(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.String()
}

// clip 截到 n 个字符, 多出的用省略号代替。
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// readUpTo 最多读 limit 字节。complete 为 false 表示正文更长, 没有读完。
func readUpTo(r io.Reader, limit int64) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return b, false
	}
	return b, int64(len(b)) <= limit
}

// restoreReadBody 把读出的部分接回正文前面, 浏览器收到的仍是完整的原样内容。
func restoreReadBody(read []byte, rest io.ReadCloser, complete bool) io.ReadCloser {
	if complete {
		_ = rest.Close()
		return io.NopCloser(bytes.NewReader(read))
	}
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), rest), rest}
}

func gunzipUpTo(b []byte, limit int64) ([]byte, bool) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	return readUpTo(zr, limit)
}

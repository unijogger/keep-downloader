package adapters

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"
	"github.com/unijogger/keep-downloader/internal/adapters/linkedinprofile"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 登录后的主页分几次送到浏览器, 三种响应都要看:
//
//   - /in/<用户>/ 直接打开主页时的网页, 有顶部卡片 (姓名、职业标题、所在地、头像), 多半没有栏目;
//   - /flagship-web/in/<用户>/ 从站内点进主页时的接口, 内容与上面的网页相当, 这时没有网页请求;
//   - /flagship-web/rsc-action/actions/component 滚动到某个栏目附近时, 取这个栏目的接口。
//
// 读到顶部卡片就列出, 之后每到一个栏目就补进同一条。只看浏览器自己发出的请求, 不拿用户的登录状态
// 另外去取, 所以没有滚动到的栏目读不到。没有登录时的主页是另一种网页, 所有内容都在第一种响应里。
const (
	linkedinMaxDocument = 8 << 20
	linkedinMaxProfiles = 50 // 记住最近打开的多少个主页, 等它们的栏目

	linkedinAppPrefix = "/flagship-web"
	linkedinComponent = linkedinAppPrefix + "/rsc-action/actions/component"
	// otherKeySections 是已经读到的栏目的名字; 登录后的主页才有, 一个都没有时是空串。
	otherKeySections = "sections"
)

type LinkedInPlugin struct {
	bridge   *sdk.Bridge
	mu       sync.Mutex
	profiles []*linkedinItem // 最近打开的在后
}

// linkedinItem 是列出的一个主页。
type linkedinItem struct {
	id      string // 条目的 Id
	profile *linkedinprofile.Profile
}

func init() { Register(&LinkedInPlugin{}) }

func (*LinkedInPlugin) Name() string                   { return "linkedin_profile" }
func (*LinkedInPlugin) Title() string                  { return "LinkedIn 个人主页" }
func (*LinkedInPlugin) Category() sdk.Category         { return sdk.CategorySpecific }
func (p *LinkedInPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }
func (*LinkedInPlugin) Matches(host, path string) bool {
	u := &url.URL{Scheme: "https", Host: host, Path: path}
	return linkedinprofile.CanonicalURL(u) != "" || linkedinScreen(u) != "" || linkedinSection(u)
}

// linkedinScreen 是从站内点进主页的接口对应的主页; 别的地址返回空串。
func linkedinScreen(u *url.URL) string {
	path, ok := strings.CutPrefix(u.Path, linkedinAppPrefix)
	if !ok {
		return ""
	}
	return linkedinprofile.CanonicalURL(&url.URL{Scheme: "https", Host: u.Host, Path: path})
}

// linkedinSection 判断 u 是不是取栏目的接口。
func linkedinSection(u *url.URL) bool {
	return u.Path == linkedinComponent &&
		linkedinprofile.CanonicalURL(&url.URL{Scheme: "https", Host: u.Host, Path: "/in/x/"}) != ""
}

func linkedinDocument(r *http.Request) bool {
	return sdk.IsNavigation(r) || r != nil && r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == ""
}

func (*LinkedInPlugin) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if linkedinDocument(r) && linkedinprofile.CanonicalURL(r.URL) != "" || linkedinScreen(r.URL) != "" || linkedinSection(r.URL) {
		if r.Header == nil {
			r.Header = make(http.Header)
		}
		r.Header.Set("Accept-Encoding", "gzip")
	}
	return nil, nil
}

// logf 把诊断信息写进外壳的日志; 没有 bridge.Log 时用标准库 log。
func (p *LinkedInPlugin) logf(format string, args ...interface{}) {
	msg := fmt.Sprintf("[linkedin] "+format, args...)
	if p.bridge != nil && p.bridge.Log != nil {
		p.bridge.Log(msg)
		return
	}
	log.Print(msg)
}

// OnResponse 把收到的主页和停在哪一步都记进日志。打开主页后日志里连「主页响应」都没有, 说明 LinkedIn
// 换了接口; 有「没有解析出资料」时, 收到的内容存在诊断目录的 linkedinDump 里。
func (p *LinkedInPlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil {
		return nil
	}
	u := resp.Request.URL
	if linkedinSection(u) {
		return p.onSection(resp)
	}
	p.logf("主页响应 method=%s path=%s status=%d dest=%q mode=%q type=%q encoding=%q length=%d", resp.Request.Method, u.Path, resp.StatusCode,
		resp.Request.Header.Get("Sec-Fetch-Dest"), resp.Request.Header.Get("Sec-Fetch-Mode"), resp.Header.Get("Content-Type"), resp.Header.Get("Content-Encoding"), resp.ContentLength)

	canonical, screen := linkedinprofile.CanonicalURL(u), linkedinScreen(u)
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if screen == "" && (canonical == "" || contentType != "text/html" || !linkedinDocument(resp.Request)) {
		return nil
	}
	body, ok := p.readBody(resp)
	if !ok {
		return nil
	}
	var profile *linkedinprofile.Profile
	if screen != "" {
		canonical = screen
		base, _ := url.Parse(canonical)
		root := linkedinprofile.ParseFlight(body)
		if profile = linkedinprofile.ParseTopCard(root, base, canonical); profile != nil {
			profile.AddSections(root, base)
		}
	} else {
		profile = linkedinprofile.Parse(bytes.NewReader(body), u, canonical)
	}
	if profile == nil {
		if len(body) > 0 {
			p.logf("没有解析出资料 %s (%d 字节: %s), 内容存在 %s", canonical, len(body), linkedinShape(body), dumpLinkedIn(body))
		}
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open(profile)
	return resp
}

// onSection 把取来的栏目补进它的主页。
func (p *LinkedInPlugin) onSection(resp *http.Response) *http.Response {
	component := resp.Request.URL.Query().Get("componentId")
	if !strings.Contains(component, ".profile.") {
		return nil
	}
	body, ok := p.readBody(resp)
	if !ok {
		return nil
	}
	component = component[strings.LastIndex(component, ".")+1:]
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, item := range p.profiles {
		profile := item.profile
		if !profile.Owns(body) {
			continue
		}
		base, _ := url.Parse(profile.Canonical)
		root := linkedinprofile.ParseFlight(body)
		if profile.AddSections(root, base) {
			p.publish(item)
		}
		p.logf("栏目 %s (%d 字节) %s, 已读到: %s; 这次没有读的: %s", component, len(body), profile.Canonical,
			strings.Join(profile.Titles(), "、"), strings.Join(profile.Unread(root), "、"))
		return resp
	}
	p.logf("栏目 %s (%d 字节) 不属于列出的主页", component, len(body))
	return nil
}

// readBody 读出解压后的正文, 响应原样留给浏览器。状态不对、太大或者解不开时 ok 为 false。
func (p *LinkedInPlugin) readBody(resp *http.Response) (body []byte, ok bool) {
	if resp.StatusCode != http.StatusOK || resp.Body == nil || resp.ContentLength > linkedinMaxDocument ||
		p.bridge == nil || p.bridge.SaveContent == nil || p.bridge.Send == nil {
		return nil, false
	}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" && encoding != "gzip" {
		p.logf("不认识的压缩方式 %q, 跳过", encoding)
		return nil, false
	}
	original := resp.Body
	raw, err := io.ReadAll(io.LimitReader(original, linkedinMaxDocument+1))
	if err != nil || len(raw) > linkedinMaxDocument {
		p.logf("没有读完或超过 %d 字节, 跳过: read=%d err=%v", linkedinMaxDocument, len(raw), err)
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), original), original}
		return nil, false
	}
	original.Close()
	resp.Body = restoreBody(raw)
	if encoding != "gzip" || len(raw) == 0 {
		return raw, true
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		p.logf("解压失败: %v", err)
		return nil, false
	}
	defer gz.Close()
	body, err = io.ReadAll(io.LimitReader(gz, linkedinMaxDocument+1))
	if err != nil || len(body) > linkedinMaxDocument {
		p.logf("解压后没有读完或超过 %d 字节, 跳过: read=%d err=%v", linkedinMaxDocument, len(body), err)
		return nil, false
	}
	return body, true
}

// open 记下打开的主页并列出; 最近打开过的并进原来那条, 之前读到的栏目还在。
func (p *LinkedInPlugin) open(profile *linkedinprofile.Profile) {
	i := slices.IndexFunc(p.profiles, func(x *linkedinItem) bool {
		return x.profile.Canonical == profile.Canonical || x.profile.ID != "" && x.profile.ID == profile.ID
	})
	if i < 0 {
		item := &linkedinItem{profile: profile}
		p.profiles = append(p.profiles, item)
		if len(p.profiles) > linkedinMaxProfiles {
			p.profiles = slices.Delete(p.profiles, 0, 1)
		}
		p.publish(item)
		return
	}
	item := p.profiles[i]
	p.profiles = append(slices.Delete(p.profiles, i, i+1), item)
	if item.profile.Merge(profile) || !p.listed(item) {
		p.publish(item)
	}
}

// listed 判断主页还在不在列表里; 用户清空列表后就不在了。
func (p *LinkedInPlugin) listed(item *linkedinItem) bool {
	return p.bridge.MediaIsMarked != nil && p.bridge.MediaIsMarked(sdk.Md5(item.profile.Canonical))
}

// publish 列出主页; 已经列出的换上新内容。
func (p *LinkedInPlugin) publish(item *linkedinItem) {
	profile := item.profile
	sign := sdk.Md5(profile.Canonical)
	listed := p.listed(item)
	if listed && item.id == "" {
		return // 很久以前列出过, 已经不记得是哪一条
	}
	if !listed {
		id, err := gonanoid.New()
		if err != nil {
			id = sign
		}
		item.id = id
	}
	page := []byte(`<!doctype html><html><head><meta charset="utf-8"><title>` + html.EscapeString(profile.Name) +
		`</title><style>body{max-width:42em;margin:2em auto;padding:0 1em;font-family:sans-serif;line-height:1.6}h3{margin:1.2em 0 0}p{margin:.2em 0}</style></head><body>` +
		profile.HTML() + `</body></html>`)
	entry := sdk.MediaInfo{
		Id: item.id, Url: profile.Canonical, UrlSign: sign, CanonicalURL: profile.Canonical, CoverUrl: profile.Image,
		Domain: "linkedin.com", Classify: "article", Suffix: ".html", ContentType: "text/html",
		Size: float64(len(page)), Status: sdk.DownloadStatusReady, Played: true, SourcePlatform: "linkedin",
		Title: profile.Name, Description: profile.Headline, Author: profile.Name, AuthorAvatar: profile.Image,
		OtherData: map[string]string{"author_bio": profile.Headline, "location": profile.Location},
	}
	if profile.ID != "" {
		entry.OtherData[otherKeySections] = strings.Join(profile.Titles(), lang.T("、", ", "))
	}
	p.bridge.SaveContent(item.id, page)
	if listed {
		if p.bridge.UpdateMedia != nil {
			p.bridge.UpdateMedia(entry)
		}
		return
	}
	p.logf("列出 %s, 职业标题=%v 所在地=%v 头像=%v, 栏目: %s", profile.Canonical,
		profile.Headline != "", profile.Location != "", profile.Image != "", strings.Join(profile.Titles(), "、"))
	p.bridge.Send("newResources", entry)
	if p.bridge.MarkMedia != nil {
		p.bridge.MarkMedia(sign)
	}
}

// linkedinShape 数出网页里几种标记各有多少, 看得出资料是写在网页里、嵌在数据里还是之后才加载;
// 只有个数, 没有内容, 可以放心发给别人看。
func linkedinShape(page []byte) string {
	var parts []string
	for _, mark := range []string{"<main", "<h1", "<h2", "<section", "componentkey=", "data-view-name=", "ld+json", "bpr-guid", "identity.profile", "<script", "/overlay/contact-info", "<template", "<div hidden", "profile.card.ref", "Topcard", "__como_rehydration__"} {
		parts = append(parts, fmt.Sprintf("%s=%d", strings.Trim(mark, "<="), bytes.Count(page, []byte(mark))))
	}
	return strings.Join(parts, " ")
}

const linkedinDump = "last_linkedin_profile.html"

// dumpLinkedIn 把没有解析出资料的网页存进诊断目录, 对照它修解析; 每次覆盖, 只留最近一份。
// 登录后的网页带有用户自己的信息, 只有本人可读。
func dumpLinkedIn(page []byte) string {
	dir, err := sdk.DiagDir()
	if err != nil {
		return err.Error()
	}
	path := filepath.Join(dir, linkedinDump)
	if err := os.WriteFile(path, page, 0o600); err != nil {
		return err.Error()
	}
	return path
}

// 保存时由宿主直接写出缓存的正文。缓存失效时，避免用重新请求的页面替代快照。
func (*LinkedInPlugin) Fetch(context.Context, sdk.MediaInfo, string, string, func(string)) (string, bool, error) {
	return "", true, errors.New(lang.T("LinkedIn 主页快照已失效，请清空「可下载」列表后刷新主页",
		"The LinkedIn profile snapshot has expired. Clear the Available list, then reload the profile."))
}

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
	"strings"
	"sync"

	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"
	"github.com/unijogger/keep-downloader/internal/adapters/linkedinprofile"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

const linkedinMaxDocument = 8 << 20

type LinkedInPlugin struct {
	bridge *sdk.Bridge
	mu     sync.Mutex
}

func init() { Register(&LinkedInPlugin{}) }

func (*LinkedInPlugin) Name() string                   { return "linkedin_profile" }
func (*LinkedInPlugin) Title() string                  { return "LinkedIn 个人主页" }
func (*LinkedInPlugin) Category() sdk.Category         { return sdk.CategorySpecific }
func (p *LinkedInPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }
func (*LinkedInPlugin) Matches(host, path string) bool {
	return linkedinprofile.CanonicalURL(&url.URL{Scheme: "https", Host: host, Path: path}) != ""
}

func linkedinDocument(r *http.Request) bool {
	return sdk.IsNavigation(r) || r != nil && r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == ""
}

func (*LinkedInPlugin) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if linkedinDocument(r) && linkedinprofile.CanonicalURL(r.URL) != "" {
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

// OnResponse 把收到的响应和停在哪一步都记进日志。打开主页后日志里连「主页响应」都没有, 说明这次是站内跳转,
// 浏览器没有加载主页的网页; 有「没有解析出资料」时, 收到的网页存在诊断目录的 linkedinDump 里。
func (p *LinkedInPlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	if resp != nil && resp.Request != nil {
		p.logf("主页响应 method=%s path=%s status=%d dest=%q mode=%q type=%q encoding=%q length=%d", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode,
			resp.Request.Header.Get("Sec-Fetch-Dest"), resp.Request.Header.Get("Sec-Fetch-Mode"), resp.Header.Get("Content-Type"), resp.Header.Get("Content-Encoding"), resp.ContentLength)
	}
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Body == nil ||
		!linkedinDocument(resp.Request) || resp.ContentLength > linkedinMaxDocument {
		return nil
	}
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	canonical := linkedinprofile.CanonicalURL(resp.Request.URL)
	if contentType != "text/html" || canonical == "" || p.bridge == nil ||
		p.bridge.SaveContent == nil || p.bridge.Send == nil {
		return nil
	}
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if encoding != "" && encoding != "identity" && encoding != "gzip" {
		p.logf("不认识的压缩方式 %q, 跳过", encoding)
		return nil
	}

	sign := sdk.Md5(canonical)
	if p.bridge.MediaIsMarked != nil && p.bridge.MediaIsMarked(sign) {
		return resp
	}
	original := resp.Body
	raw, err := io.ReadAll(io.LimitReader(original, linkedinMaxDocument+1))
	if err != nil || len(raw) > linkedinMaxDocument {
		p.logf("网页没有读完或超过 %d 字节, 跳过: read=%d err=%v", linkedinMaxDocument, len(raw), err)
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), original), original}
		return nil
	}
	original.Close()
	resp.Body = restoreBody(raw)

	var document io.Reader = bytes.NewReader(raw)
	if encoding == "gzip" {
		gz, err := gzip.NewReader(document)
		if err != nil {
			p.logf("解压失败: %v", err)
			return nil
		}
		defer gz.Close()
		document = gz
	}
	decoded, err := io.ReadAll(io.LimitReader(document, linkedinMaxDocument+1))
	if err != nil || len(decoded) > linkedinMaxDocument {
		p.logf("解压后的网页没有读完或超过 %d 字节, 跳过: read=%d err=%v", linkedinMaxDocument, len(decoded), err)
		return nil
	}
	profile := linkedinprofile.Parse(bytes.NewReader(decoded), resp.Request.URL, canonical)
	if profile == nil {
		p.logf("没有解析出资料 %s (%d 字节: %s), 网页存在 %s", canonical, len(decoded), linkedinShape(decoded), dumpLinkedIn(decoded))
		return nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bridge.MediaIsMarked != nil && p.bridge.MediaIsMarked(sign) {
		return resp
	}
	id, err := gonanoid.New()
	if err != nil {
		id = sign
	}
	page := []byte(`<!doctype html><html><head><meta charset="utf-8"><title>` +
		html.EscapeString(profile.Name) + `</title></head><body>` + profile.HTML + `</body></html>`)
	entry := sdk.MediaInfo{
		Id: id, Url: canonical, UrlSign: sign, CanonicalURL: canonical,
		Domain: "linkedin.com", Classify: "article", Suffix: ".html", ContentType: "text/html",
		Size: float64(len(page)), Status: sdk.DownloadStatusReady, Played: true, SourcePlatform: "linkedin",
		Title: profile.Name, Description: profile.Headline, Author: profile.Name, AuthorAvatar: profile.Image,
		OtherData: map[string]string{"author_bio": profile.Headline, "location": profile.Location},
	}
	p.logf("列出 %s, 栏目: %s", canonical, strings.Join(profile.Sections, " "))
	p.bridge.SaveContent(id, page)
	p.bridge.Send("newResources", entry)
	if p.bridge.MarkMedia != nil {
		p.bridge.MarkMedia(sign)
	}
	return resp
}

// linkedinShape 数出网页里几种标记各有多少, 看得出资料是写在网页里、嵌在数据里还是之后才加载;
// 只有个数, 没有内容, 可以放心发给别人看。
func linkedinShape(page []byte) string {
	var parts []string
	for _, mark := range []string{"<main", "<h1", "<h2", "<section", "componentkey=", "data-view-name=", "ld+json", "bpr-guid", "identity.profile", "<script", "/overlay/contact-info", "<template", "<div hidden"} {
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

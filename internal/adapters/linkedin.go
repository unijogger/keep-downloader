package adapters

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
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
	if r == nil || r.Method != http.MethodGet {
		return false
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	return dest == "" || dest == "document"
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

func (p *LinkedInPlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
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
		return nil
	}

	sign := sdk.Md5(canonical)
	if p.bridge.MediaIsMarked != nil && p.bridge.MediaIsMarked(sign) {
		return resp
	}
	original := resp.Body
	raw, err := io.ReadAll(io.LimitReader(original, linkedinMaxDocument+1))
	if err != nil || len(raw) > linkedinMaxDocument {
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
			return nil
		}
		defer gz.Close()
		document = gz
	}
	decoded, err := io.ReadAll(io.LimitReader(document, linkedinMaxDocument+1))
	if err != nil || len(decoded) > linkedinMaxDocument {
		return nil
	}
	profile := linkedinprofile.Parse(bytes.NewReader(decoded), resp.Request.URL, canonical)
	if profile == nil {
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
	p.bridge.SaveContent(id, page)
	p.bridge.Send("newResources", entry)
	if p.bridge.MarkMedia != nil {
		p.bridge.MarkMedia(sign)
	}
	return resp
}

// 保存时由宿主直接写出缓存的正文。缓存失效时，避免用重新请求的页面替代快照。
func (*LinkedInPlugin) Fetch(context.Context, sdk.MediaInfo, string, string, func(string)) (string, bool, error) {
	return "", true, errors.New(lang.T("LinkedIn 主页快照已失效，请清空「可下载」列表后刷新主页",
		"The LinkedIn profile snapshot has expired. Clear the Available list, then reload the profile."))
}

package app

// resources.go —— 其它资源: 列出网页里没有专门适配器认领的文件。图片列在「素材」里; 视频、音频、
// m3u8 播放列表与文档 (PDF、Word、Excel、PowerPoint) 列在「可下载」里。
//
// 判断一个响应要不要列出:
//  1. 是 GET 请求, 状态是 200 或 206。
//  2. 专门适配器认领的请求 (它们的 Matches) 不看, 由各自的适配器处理; 适配器已经报出的地址
//     (同一个去重标记) 不再列出。有适配器报出音视频的网站 (mediaSites), 音视频一律不看。
//     广告与追踪域名不看 (adBlocked)。
//  3. 按 Content-Type 分类 (resourceTypes)。网页不看, 交给通用网页; 认不出的类型不看;
//     application/octet-stream 按地址里的扩展名认。流媒体的分段 (.ts、.m4s) 不单独列出,
//     列出的是它们的 m3u8 播放列表。
//  4. 图片读出正文, 最多 maxPreviewBytes; 小于 minResourceImage 的当作追踪像素或占位图跳过。
//     读出的图片存进 store, 列表用它做缩略图, 下载时直接写出, 不再访问源站。
//     视频、音频与其余类型绝不读正文, 只记下地址和请求头, 下载时由通用下载器重放。
//  5. 同一地址只列出一次, 清空列表后重新列出。
//  6. 本程序的窗口显示条目的封面时, 请求也经过系统代理; 这些图片不是用户在看的网页里的, 不列出。
//
// 和通用网页一样只在独立程序里注册, 不放进插件包。

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

const (
	resourcesName = "resources"
	// minResourceImage 以下的图片不列出: 1×1 的追踪像素只有几十字节, 占位图几百字节,
	// 内容图片几乎都在 1 KB 以上。
	minResourceImage = 512
	// maxPlaylistBytes 以上的 m3u8 不保存: 播放列表是文本, 到不了这么大。
	maxPlaylistBytes = 4 << 20
)

// resourceType 是一类资源在列表里的类型与保存时的扩展名。类型与界面的类型筛选同一套。
type resourceType struct {
	classify string // image、video、audio、document
	suffix   string
	playlist bool // m3u8 播放列表
}

// resourceTypes 按 Content-Type 分类。站点图标 (image/x-icon) 不在其中: 每个网站都有, 不是内容。
var resourceTypes = map[string]resourceType{
	"image/jpeg":    {"image", ".jpg", false},
	"image/jpg":     {"image", ".jpg", false},
	"image/pjpeg":   {"image", ".jpg", false},
	"image/png":     {"image", ".png", false},
	"image/x-png":   {"image", ".png", false},
	"image/apng":    {"image", ".png", false},
	"image/gif":     {"image", ".gif", false},
	"image/webp":    {"image", ".webp", false},
	"image/avif":    {"image", ".avif", false},
	"image/heic":    {"image", ".heic", false},
	"image/heif":    {"image", ".heic", false},
	"image/bmp":     {"image", ".bmp", false},
	"image/tiff":    {"image", ".tiff", false},
	"image/svg+xml": {"image", ".svg", false},

	"video/mp4":        {"video", ".mp4", false},
	"video/webm":       {"video", ".webm", false},
	"video/ogg":        {"video", ".ogv", false},
	"video/quicktime":  {"video", ".mov", false},
	"video/x-matroska": {"video", ".mkv", false},
	"video/x-msvideo":  {"video", ".avi", false},
	"video/mpeg":       {"video", ".mpeg", false},
	"video/3gpp":       {"video", ".3gp", false},
	"video/x-flv":      {"video", ".flv", false},
	"video/x-ms-wmv":   {"video", ".wmv", false},

	"audio/mpeg":   {"audio", ".mp3", false},
	"audio/mp3":    {"audio", ".mp3", false},
	"audio/mp4":    {"audio", ".m4a", false},
	"audio/x-m4a":  {"audio", ".m4a", false},
	"audio/aac":    {"audio", ".aac", false},
	"audio/ogg":    {"audio", ".ogg", false},
	"audio/opus":   {"audio", ".opus", false},
	"audio/webm":   {"audio", ".weba", false},
	"audio/wav":    {"audio", ".wav", false},
	"audio/x-wav":  {"audio", ".wav", false},
	"audio/wave":   {"audio", ".wav", false},
	"audio/flac":   {"audio", ".flac", false},
	"audio/x-flac": {"audio", ".flac", false},

	"application/vnd.apple.mpegurl": {"video", ".m3u8", true},
	"application/x-mpegurl":         {"video", ".m3u8", true},
	"audio/mpegurl":                 {"video", ".m3u8", true},
	"audio/x-mpegurl":               {"video", ".m3u8", true},

	"application/pdf":               {"document", ".pdf", false},
	"application/msword":            {"document", ".doc", false},
	"application/vnd.ms-excel":      {"document", ".xls", false},
	"application/vnd.ms-powerpoint": {"document", ".ppt", false},
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   {"document", ".docx", false},
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         {"document", ".xlsx", false},
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": {"document", ".pptx", false},
	"application/epub+zip": {"document", ".epub", false},
}

// resourceExts 是地址里的扩展名对应的类型: 给 application/octet-stream 用, 也用来判断地址里的
// 扩展名与 Content-Type 是否相符。
var resourceExts = map[string]resourceType{}

// segmentExts 是流媒体分段的扩展名, 一个视频有成百上千段, 不单独列出。
var segmentExts = map[string]bool{".ts": true, ".m4s": true, ".m4f": true, ".cmfv": true, ".cmfa": true}

func init() {
	for _, t := range resourceTypes {
		resourceExts[t.suffix] = t
	}
	for ext, alias := range map[string]string{".jpeg": ".jpg", ".jpe": ".jpg", ".tif": ".tiff", ".m4v": ".mp4", ".oga": ".ogg", ".m3u": ".m3u8"} {
		resourceExts[ext] = resourceExts[alias]
	}
}

// classifyResource 按 Content-Type 与地址判断资源的类型与扩展名; 不列出的返回 false。
// 地址里的扩展名是同一格式的另一种写法时用地址里的 (.jpeg 不改成 .jpg), 存下的文件名与地址一致;
// 格式不同时 (地址写 .jpg, 实际给的是 WebP) 按 Content-Type。
func classifyResource(contentType, urlPath string) (resourceType, bool) {
	ct, _, _ := mime.ParseMediaType(contentType)
	ext := strings.ToLower(path.Ext(urlPath))
	if segmentExts[ext] || ct == "video/mp2t" || ct == "video/iso.segment" || ct == "audio/iso.segment" {
		return resourceType{}, false
	}
	t, ok := resourceTypes[ct]
	if !ok && (ct == "application/octet-stream" || ct == "binary/octet-stream") {
		t, ok = resourceExts[ext]
	}
	if !ok {
		return resourceType{}, false
	}
	if byExt, known := resourceExts[ext]; known && byExt.suffix == t.suffix {
		t.suffix = ext
	}
	return t, true
}

// mediaSites 是由专门适配器报出音视频的网站, 连同它们的媒体 CDN。播放时浏览器用的地址常与适配器
// 报出的不同 (换了 CDN 节点或编码), 按地址去重挡不住, 所以这些网站的音视频都不在这里列出。
// 新增会报出音视频的适配器时把它的网站加进来。
var mediaSites = []string{
	"channels.weixin.qq.com", "video.qq.com", "douyin.com", "douyinvod.com", "bilibili.com", "bilivideo.com",
	"xiaohongshu.com", "xhscdn.com", "youtube.com", "googlevideo.com", "music.163.com", "music.126.net", "vod.126.net",
}

type resourcePlugin struct {
	bridge  *sdk.Bridge
	claimed func(host, path string) bool // 由专门适配器认领的请求; nil 表示没有
	store   *store                       // 截下的图片存在这里
	client  func() *http.Client          // 保存 m3u8 时重新取播放列表
	mu      sync.Mutex                   // 去重的检查与标记一起做, 同一地址的并发响应只列出一次
}

func newResourcePlugin(claimed func(host, path string) bool, s *store, client func() *http.Client) *resourcePlugin {
	return &resourcePlugin{claimed: claimed, store: s, client: client}
}

func (p *resourcePlugin) Name() string            { return resourcesName }
func (p *resourcePlugin) Title() string           { return lang.T("其它资源", "Other resources") }
func (p *resourcePlugin) Category() sdk.Category  { return sdk.CategoryGeneric }
func (p *resourcePlugin) SetBridge(b *sdk.Bridge) { p.bridge = b }

func (p *resourcePlugin) Matches(host, path string) bool {
	return !adBlocked(host, path) && (p.claimed == nil || !p.claimed(host, path))
}

func (p *resourcePlugin) OnRequest(*http.Request, *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

// OnResponse 列出一个资源。不接管响应: 浏览器收到的内容不变。
func (p *resourcePlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	r := resp.Request
	if r == nil || r.Method != http.MethodGet || (resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent) {
		return nil
	}
	t, ok := classifyResource(resp.Header.Get("Content-Type"), r.URL.Path)
	if !ok {
		return nil
	}
	rawURL := documentURL(r)
	u, err := url.Parse(rawURL)
	if rawURL == "" || err != nil {
		return nil
	}
	isImage := t.classify == "image"
	page := pageHost(r)
	if (t.classify == "video" || t.classify == "audio") && (onSite(u.Hostname(), mediaSites) || onSite(page, mediaSites)) {
		return nil
	}
	size := resourceSize(resp)
	if isImage && size >= 0 && size < minResourceImage {
		return nil
	}
	// 窗口里的封面不带来源页。
	if isImage && page == "" && p.store != nil && p.store.isCover(rawURL) {
		return nil
	}
	sign := sdk.Md5(rawURL)
	key := sign
	if isImage {
		key = assetMark + sign
	}
	p.mu.Lock()
	seen := p.bridge.MediaIsMarked(sign) || p.bridge.MediaIsMarked(key)
	if !seen {
		p.bridge.MarkMedia(key)
	}
	p.mu.Unlock()
	if seen {
		return nil
	}

	// 只有完整的、没有压缩的图片才读出正文; 视频、音频与其余类型不读。
	var picture []byte
	enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if isImage && resp.StatusCode == http.StatusOK && (enc == "" || enc == "identity") {
		raw, complete := readUpTo(resp.Body, maxPreviewBytes)
		resp.Body = restoreReadBody(raw, resp.Body, complete)
		if complete {
			if len(raw) < minResourceImage {
				return nil
			}
			picture, size = raw, int64(len(raw))
		}
	}

	id, err := gonanoid.New()
	if err != nil {
		id = sign
	}
	other := map[string]string{}
	if h, err := json.Marshal(r.Header); err == nil {
		other[sdk.OtherKeyHeaders] = string(h)
	}
	if t.playlist {
		other["media_kind"] = "m3u8"
	}
	m := sdk.MediaInfo{
		Id:          id,
		Url:         rawURL,
		UrlSign:     sign,
		Domain:      siteOf(firstNonEmpty(page, u.Hostname())),
		Classify:    t.classify,
		Suffix:      t.suffix,
		ContentType: resp.Header.Get("Content-Type"),
		Status:      sdk.DownloadStatusReady,
		Played:      resourcePlayed(r),
		OtherData:   other,
	}
	if size > 0 {
		m.Size = float64(size)
	}
	if picture != nil {
		m.Width, m.Height = imageSize(picture)
		if p.store != nil {
			p.store.savePreview(id, picture)
		}
	}
	p.bridge.Send("newResources", m)
	return nil
}

// pageHost 是加载这个资源的网页的域名, 取自 Referer 或 Origin; 不知道时为空。
// 直接打开的文件没有所在的网页, 它的 Referer 是上一个网页。
func pageHost(r *http.Request) string {
	if sdk.IsNavigation(r) {
		return ""
	}
	for _, name := range []string{"Referer", "Origin"} {
		if u, err := url.Parse(r.Header.Get(name)); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	return ""
}

// imageSize 读出图片的宽高, 认不出时为 0。标准库不认识 WebP、AVIF 与 HEIC, 从文件头里取。
func imageSize(b []byte) (w, h int) {
	if c, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil {
		return c.Width, c.Height
	}
	if len(b) >= 30 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		le := binary.LittleEndian
		switch string(b[12:16]) {
		case "VP8X":
			return int(le.Uint32(b[24:])&0xffffff) + 1, int(le.Uint32(b[26:])>>8) + 1
		case "VP8L":
			n := le.Uint32(b[21:])
			return int(n&0x3fff) + 1, int(n>>14&0x3fff) + 1
		case "VP8 ":
			return int(le.Uint16(b[26:]) & 0x3fff), int(le.Uint16(b[28:]) & 0x3fff)
		}
		return 0, 0
	}
	if len(b) >= 12 && string(b[4:8]) == "ftyp" {
		// ispe 是图像的宽高。一个文件里可能有几个 (分块、缩略图), 取最大的。
		head := b[:min(len(b), 64<<10)]
		for {
			i := bytes.Index(head, []byte("ispe"))
			if i < 0 || len(head) < i+16 {
				break
			}
			iw, ih := int(binary.BigEndian.Uint32(head[i+8:])), int(binary.BigEndian.Uint32(head[i+12:]))
			if iw <= 1<<16 && ih <= 1<<16 && iw*ih > w*h {
				w, h = iw, ih
			}
			head = head[i+16:]
		}
	}
	return w, h
}

// resourcePlayed 判断资源报出时算不算看过: 浏览器直接打开的文件 (主文档) 与媒体元素正在拉取的
// 视频、音频算; 页面自己加载的图片, 脚本取来的播放列表与文档不算, 它们可能只是预载。
func resourcePlayed(r *http.Request) bool {
	dest := r.Header.Get("Sec-Fetch-Dest")
	return dest == "video" || dest == "audio" || sdk.IsNavigation(r)
}

// resourceSize 是资源的完整大小: 206 取 Content-Range 里的总长, 其余取 Content-Length; 不知道时为 -1。
func resourceSize(resp *http.Response) int64 {
	if resp.StatusCode == http.StatusPartialContent {
		cr := resp.Header.Get("Content-Range") // bytes 0-1023/4096
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if n, err := strconv.ParseInt(cr[i+1:], 10, 64); err == nil {
				return n
			}
		}
		return -1
	}
	if resp.ContentLength >= 0 {
		return resp.ContentLength
	}
	if n, err := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64); err == nil {
		return n
	}
	return -1
}

// Fetch 保存其它资源: 截下了正文的图片直接写出, 不再访问源站, 避开防盗链与登录限制;
// m3u8 播放列表重新取一次, 把其中的地址改成完整地址后存下。其余交给通用下载器。
func (p *resourcePlugin) Fetch(ctx context.Context, m sdk.MediaInfo, dir, fileName string, _ func(string)) (string, bool, error) {
	if m.Classify == "image" && p.store != nil {
		if data, ok := p.store.preview(m.Id); ok {
			dst := uniquePath(filepath.Join(dir, fileName))
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				_ = os.Remove(dst)
				return "", true, err
			}
			return dst, true, nil
		}
	}
	if m.OtherData["media_kind"] == "m3u8" {
		dst, err := p.savePlaylist(ctx, m, dir, fileName)
		return dst, true, err
	}
	return "", false, nil
}

// replayedHeader 判断播放列表的请求要不要带上浏览器当时的这个请求头: 描述那次连接本身的
// 与条件请求的不带, 登录状态、来源页这些带上。
func replayedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "range", "accept-encoding", "host", "connection", "keep-alive", "proxy-connection", "content-length",
		"transfer-encoding", "te", "upgrade", "if-none-match", "if-modified-since":
		return false
	}
	return true
}

func (p *resourcePlugin) savePlaylist(ctx context.Context, m sdk.MediaInfo, dir, fileName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.Url, nil)
	if err != nil {
		return "", err
	}
	for k, v := range fetch.HeadersFromOtherData(m.OtherData[sdk.OtherKeyHeaders]) {
		if replayedHeader(k) {
			req.Header.Set(k, v)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", userAgent)
	}
	client := http.DefaultClient
	if p.client != nil {
		client = p.client()
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf(lang.T("源站返回状态码 %d", "The site returned status %d"), resp.StatusCode)
	}
	body, complete := readUpTo(resp.Body, maxPlaylistBytes)
	if !complete {
		return "", errors.New(lang.T("播放列表没有读完", "The playlist couldn't be read completely"))
	}
	out, ok := absolutePlaylist(body, resp.Request.URL)
	if !ok {
		return "", errors.New(lang.T("源站返回的不是 m3u8 播放列表, 可能已经过期或需要登录",
			"The site didn't return an m3u8 playlist. It may have expired or need a login."))
	}
	dst := uniquePath(filepath.Join(dir, fileName))
	if err := os.WriteFile(dst, out, 0o644); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return dst, nil
}

var playlistURIAttr = regexp.MustCompile(`URI="([^"]*)"`)

// absolutePlaylist 把 m3u8 里的相对地址 (分段、子播放列表、密钥、初始化分段) 改成完整地址,
// 存下的文件交给播放器或 ffmpeg 就能播放。内容不是 m3u8 时返回 false。
func absolutePlaylist(body []byte, base *url.URL) ([]byte, bool) {
	text := string(bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})) // 去掉开头的 UTF-8 BOM
	if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
		return nil, false
	}
	abs := func(ref string) string {
		u, err := base.Parse(strings.TrimSpace(ref))
		if err != nil {
			return ref
		}
		return u.String()
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		l := strings.TrimRight(line, "\r")
		switch t := strings.TrimSpace(l); {
		case t == "":
		case strings.HasPrefix(t, "#"):
			l = playlistURIAttr.ReplaceAllStringFunc(l, func(attr string) string {
				return `URI="` + abs(attr[len(`URI="`):len(attr)-1]) + `"`
			})
		default:
			l = abs(t)
		}
		lines[i] = l
	}
	return []byte(strings.Join(lines, "\n")), true
}

// previewType 是截下的图片回给界面时的 Content-Type: 先按内容认, 认不出 (如 SVG) 时用源站
// 声明的; 两者都不是图片时不提供。
func previewType(data []byte, declared string) string {
	if ct := http.DetectContentType(data); strings.HasPrefix(ct, "image/") {
		return ct
	}
	if ct, _, err := mime.ParseMediaType(declared); err == nil && strings.HasPrefix(ct, "image/") {
		return ct
	}
	return ""
}

// loopbackAddr 判断请求的对端地址是不是本机的回环地址。
func loopbackAddr(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// claimedBySpecific 判断请求是否在某个专门适配器认领的范围里; 其它资源不看这些请求,
// 免得同一条内容既由专门适配器报出, 又被当作资源列出。
func (a *App) claimedBySpecific(host, path string) bool {
	for _, p := range a.adapters {
		if p.Category() == sdk.CategorySpecific && p.Matches(host, path) {
			return true
		}
	}
	return false
}

var _ sdk.Fetcher = (*resourcePlugin)(nil)

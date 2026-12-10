// douyin.go —— 抖音视频适配器: 元数据增强 + 列出播放过的视频.
//
// 设计 (已对照实际流量校验):
//  1. feed / detail JSON 流过 → 解析每个 aweme, 缓存 {元数据 + uri + 所有清晰度档的 CDN token}。
//     **只缓存不发**, 避免把刷过没看的视频灌进列表。
//  2. 用户真播放某视频 → 其视频流 (douyinvod CDN 或 /aweme/v1/play) 流过代理 →
//     用 token / uri 命中缓存 → 发射带元数据的 MediaInfo。**只有真播放的才进列表** =
//     天然的"已播放过滤", 比 wx_video 的 videoPlayed 标记更省。
//
// 关联 key (实测): 视频流 URL 与元数据共有的稳定标识。两条路:
//   - douyinvod CDN 直链: 路径 /video/tos/<region>/<region2>/<TOKEN>/ 里的 <TOKEN>。
//     同一视频每个清晰度/编码档 (h264/hvc1...) token 不同 → 必须缓存 play_addr + bit_rate[] 所有档。
//   - /aweme/v1/play/?video_id=<uri>: 回退播放链, 直接带 uri。
//     uri 本身 (v0d00fg10000...) 不在 CDN 直链里, 只在 url_key/file_cs/play 回退链 → 故双索引。
//
// 字段路径已对真实响应校验: aweme_id / desc / author.* / statistics.* /
// video.play_addr.{uri,url_list} / video.bit_rate[].play_addr.url_list /
// video_control.allow_download + prevent_download。
package adapters

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

type DouyinPlugin struct {
	bridge *sdk.Bridge

	mu         sync.Mutex
	tokenIndex map[string]*douyinMeta // CDN path token → 元数据
	uriIndex   map[string]*douyinMeta // play_addr.uri (=video_id) → 元数据
}

func init() {
	Register(&DouyinPlugin{
		tokenIndex: map[string]*douyinMeta{},
		uriIndex:   map[string]*douyinMeta{},
	})
}

var douyinInfo = sdk.Info{
	Name:     "douyin",
	Title:    sdk.Text{ZH: "抖音", EN: "Douyin"},
	Desc:     sdk.Text{ZH: "播放过的视频", EN: "Videos you play"},
	Platform: "douyin",
	Examples: []string{
		"https://www.douyin.com/aweme/v1/web/aweme/detail/",
		"https://v26-web.douyinvod.com/video/tos/x",
	},
	Sites:      []string{"douyin.com"},
	MediaSites: []string{"douyin.com", "douyinvod.com"},
}

func (*DouyinPlugin) Info() sdk.Info { return douyinInfo }

func (p *DouyinPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

func (p *DouyinPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

// Matches 接两类: ① 抖音元数据 JSON 接口 (缓存) ② 视频流 (douyinvod CDN / play 回退, 命中即发)。
func (p *DouyinPlugin) Matches(host, path string) bool {
	if sdk.OnSite(host, "douyinvod.com") {
		return true // 视频流
	}
	if !sdk.OnSite(host, "douyin.com", "iesdouyin.com") {
		return false
	}
	return strings.Contains(path, "/aweme/v1/play") || // 播放回退链 (带 video_id=uri)
		strings.Contains(path, "/web/module/feed") || // 首页流 (实测)
		strings.Contains(path, "/aweme/v1/web/aweme/detail") ||
		strings.Contains(path, "/aweme/v1/web/aweme/post")
}

func (p *DouyinPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || (resp.StatusCode != 200 && resp.StatusCode != 206) {
		return nil
	}
	host := resp.Request.Host
	path := resp.Request.URL.Path
	rawURL := resp.Request.URL.String()

	// 视频流: **不读 body** (视频可能上百 MB)。只用 URL 关联缓存的元数据。
	if sdk.OnSite(host, "douyinvod.com") || strings.Contains(path, "/aweme/v1/play") {
		if meta := p.lookupStream(rawURL, path); meta != nil {
			// 带上浏览器播放这段流时的原始请求头 (Referer/UA/Cookie/Range 等)。保存时
			// 重新下载签名 CDN 直链, 缺这些头会被 douyinvod 判非法来源退 403。
			// Clone 因 emit 走 goroutine 异步。
			reqHeader := resp.Request.Header.Clone()
			safeGo(func() { p.emit(meta, rawURL, reqHeader) })
			return resp // 接管: 宿主不再调度后续插件, 避免通用插件再报一条没有元数据的重复条目
		}
		return nil // 未缓存元数据: 不接管, 交给后续插件
	}

	// 元数据 JSON: feed / detail。读 body 并 restore。
	if resp.Body == nil || !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		return nil
	}
	body, err := sdk.ReadBody(resp, maxBody)
	if err == nil {
		safeGo(func() { p.handleMeta(body) })
	}
	return nil
}

// ---- 关联 key 提取 (纯, 可测) ----------------------------------------

// douyinCDNTokenRe 抓 douyinvod 直链路径里的稳定 token:
//
//	/video/tos/cn/tos-cn-ve-15/<TOKEN>/...  →  <TOKEN>
var douyinCDNTokenRe = regexp.MustCompile(`/video/tos/[^/]+/[^/]+/([A-Za-z0-9_-]+)`)

func douyinCDNToken(rawURL string) string {
	if m := douyinCDNTokenRe.FindStringSubmatch(rawURL); len(m) == 2 {
		return m[1]
	}
	return ""
}

// douyinPlayVideoID 从 /aweme/v1/play/?video_id=<uri> 取 uri。
func douyinPlayVideoID(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("video_id")
}

// extractDouyinVideoIdentifiers 从 aweme.video 取 (uri, 所有档 CDN token)。
// 遍历 play_addr + bit_rate[].play_addr 的 url_list, 各档 token 全收 (浏览器可能播任一档)。
func extractDouyinVideoIdentifiers(video map[string]interface{}) (string, []string) {
	if video == nil {
		return "", nil
	}
	pa := jMap(video, "play_addr")
	uri := jStr(pa, "uri")

	seen := map[string]bool{}
	var tokens []string
	collect := func(playAddr map[string]interface{}) {
		for _, u := range jSlice(playAddr, "url_list") {
			s, ok := u.(string)
			if !ok {
				continue
			}
			if t := douyinCDNToken(s); t != "" && !seen[t] {
				seen[t] = true
				tokens = append(tokens, t)
			}
		}
	}
	collect(pa)
	for _, br := range jSlice(video, "bit_rate") {
		if bm, ok := br.(map[string]interface{}); ok {
			collect(jMap(bm, "play_addr"))
		}
	}
	return uri, tokens
}

// pickDouyinMuxedURL 取顶层 play_addr 的合并轨(h264 video+audio)下载 URL。
//
// 关键: bit_rate[] 里的 hvc1/DASH 档常是 **纯视频轨**(CDN 路径含
// media-video-<codec>), 单独下下来无声; 而顶层 video.play_addr 是合并轨 progressive mp4
// (抖音自身"下载"按钮用的就是它, video+audio 一体, 且 h264 浏览器原生可播免转码)。浏览器可能
// 播 hvc1 DASH 档 → 流过代理的是纯视频轨, 故下载须改用合并轨。优先 douyinvod CDN 直链, 退回
// 首个 url(可能是 /aweme/v1/play 回退链, 亦为合并轨)。空 = 无 play_addr。
func pickDouyinMuxedURL(video map[string]interface{}) string {
	if video == nil {
		return ""
	}
	pa := jMap(video, "play_addr")
	var first string
	for _, u := range jSlice(pa, "url_list") {
		s, ok := u.(string)
		if !ok || s == "" {
			continue
		}
		if first == "" {
			first = s
		}
		if strings.Contains(s, "douyinvod.com") {
			return s // CDN 直链, 合并轨, 优先
		}
	}
	return first
}

// ---- 元数据缓存 + 已播放发射 ----------------------------------------

func (p *DouyinPlugin) handleMeta(body []byte) {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return
	}
	var awemes []map[string]interface{}
	if d := jMap(root, "aweme_detail"); d != nil {
		awemes = append(awemes, d)
	}
	for _, a := range jSlice(root, "aweme_list") {
		if am, ok := a.(map[string]interface{}); ok {
			awemes = append(awemes, am)
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range awemes {
		meta := extractDouyinAweme(d)
		if meta == nil {
			continue
		}
		uri, tokens := extractDouyinVideoIdentifiers(jMap(d, "video"))
		meta.URI = uri
		meta.DownloadURL = pickDouyinMuxedURL(jMap(d, "video")) // 合并轨(含音频), 下载用
		if uri != "" {
			p.uriIndex[uri] = meta
		}
		for _, t := range tokens {
			p.tokenIndex[t] = meta
		}
	}
}

// lookupStream 同步 (锁内) 按流 URL 找缓存元数据; 命中返回, 否则 nil。
func (p *DouyinPlugin) lookupStream(rawURL, path string) *douyinMeta {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.Contains(path, "/aweme/v1/play") {
		if vid := douyinPlayVideoID(rawURL); vid != "" {
			return p.uriIndex[vid]
		}
		return nil
	}
	if tok := douyinCDNToken(rawURL); tok != "" {
		return p.tokenIndex[tok]
	}
	return nil
}

func (p *DouyinPlugin) emit(m *douyinMeta, streamURL string, reqHeader http.Header) {
	if m.AwemeID == "" {
		return
	}
	sign := sdk.Md5("douyin:" + m.AwemeID) // 按 aweme 去重: 同视频多段/多档流只发一次
	if !claim(p.bridge, sign) {
		return
	}
	other := map[string]string{}
	if !m.DownloadAllowed {
		other["download_allowed"] = "false"
		if m.DownloadBlock != "" {
			other["download_block_reason"] = m.DownloadBlock
		}
	}
	// 原始请求头 JSON, 保存时由下载器回放 (Range 跳过, 由下载器自己管)。
	// 无头也不阻断: 下载器回退默认 UA, 以 URL origin 作 Referer。
	if len(reqHeader) > 0 {
		other[sdk.OtherKeyHeaders] = sdk.HeadersJSON(reqHeader)
	}
	// 视频要点(章节)+ 整片摘要 → OtherData["chapters"] / ["chapter_abstract"]。
	if len(m.Chapters) > 0 {
		if cb, err := json.Marshal(m.Chapters); err == nil {
			other["chapters"] = string(cb)
		}
	}
	if m.ChapterAbstract != "" {
		other["chapter_abstract"] = m.ChapterAbstract
	}
	// 下载地址优先用合并轨(含音频)而非浏览器碰巧播的 DASH 纯视频轨(无声); 无则回退 streamURL。
	downloadURL := streamURL
	if m.DownloadURL != "" {
		downloadURL = m.DownloadURL
	}
	res := sdk.MediaInfo{
		Id:             sdk.NewID(),
		Url:            downloadURL, // 合并轨下载地址(含音频); 回退实际流过的 streamURL
		UrlSign:        sign,
		CoverUrl:       m.CoverURL,
		Domain:         sdk.GetTopLevelDomain(downloadURL),
		Classify:       "video",
		Suffix:         ".mp4",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "video/mp4",
		SourcePlatform: "douyin",
		Description:    m.Title,
		Author:         m.Author,
		AuthorHandle:   m.AuthorHandle,
		AuthorAvatar:   m.AuthorAvatar,
		Duration:       m.DurationSec,
		ExternalID:     m.AwemeID,
		CanonicalURL:   m.CanonicalURL,
		Topics:         m.Topics,
		LikeCount:      m.LikeCount,
		CommentCount:   m.CommentCount,
		ShareCount:     m.ShareCount,
		Played:         true, // 流过代理 = 用户已播放
		OtherData:      other,
	}
	p.bridge.Report(res)
}

// ---- aweme 元数据解析 (纯, 可测) ------------------------------------

// douyinChapter 是抖音"视频要点"单个章节 (来自 aweme.chapter_list[])。
type douyinChapter struct {
	TimeSec int    `json:"time_sec"` // 章节起点 (秒; 源是毫秒 timestamp)
	Title   string `json:"title"`    // 源字段 desc
	Detail  string `json:"detail"`   // 源字段 detail (要点描述, 可空)
}

// douyinMeta 是解析输出 (不含 Id / 随机量)。
type douyinMeta struct {
	AwemeID         string
	URI             string
	DownloadURL     string // 顶层 play_addr 合并轨(含音频)下载地址; 空则回退实际流过的 streamURL
	CoverURL        string
	Title           string
	Author          string
	AuthorHandle    string
	AuthorAvatar    string
	CanonicalURL    string
	DurationSec     float64
	LikeCount       int
	CommentCount    int
	ShareCount      int
	Topics          []string
	DownloadAllowed bool
	DownloadBlock   string
	Chapters        []douyinChapter // 视频要点 (chapter_list; 长视频才有)
	ChapterAbstract string          // 整片摘要 (chapter_abstract)
}

// extractDouyinAweme 从单个 aweme 抽元数据 (纯)。aweme_id 优先取顶层, 回退 status.aweme_id。
func extractDouyinAweme(d map[string]interface{}) *douyinMeta {
	if d == nil {
		return nil
	}
	awemeID := jStr(d, "aweme_id")
	if awemeID == "" {
		awemeID = jStr(jMap(d, "status"), "aweme_id") // feed 里 aweme_id 在 status 下
	}
	if awemeID == "" {
		return nil
	}

	author := jMap(d, "author")
	vc := jMap(d, "video_control")
	m := &douyinMeta{
		AwemeID:         awemeID,
		CoverURL:        jFirstStr(jSlice(jMap(jMap(d, "video"), "cover"), "url_list")),
		Title:           strings.TrimSpace(jStr(d, "desc")),
		Author:          jStr(author, "nickname"),
		AuthorHandle:    jStr(author, "unique_id"),
		AuthorAvatar:    jFirstStr(jSlice(jMap(author, "avatar_thumb"), "url_list")),
		DurationSec:     jFloat(jMap(d, "video"), "duration") / 1000.0,
		CanonicalURL:    "https://www.douyin.com/video/" + awemeID,
		DownloadAllowed: !jBool(d, "prevent_download") && jBool(vc, "allow_download"),
	}
	if !m.DownloadAllowed {
		m.DownloadBlock = jStr(jMap(jMap(vc, "download_info"), "fail_info"), "msg")
	}
	if stats := jMap(d, "statistics"); stats != nil {
		m.LikeCount = jInt(stats, "digg_count")
		m.CommentCount = jInt(stats, "comment_count")
		m.ShareCount = jInt(stats, "share_count")
	}
	for _, te := range jSlice(d, "text_extra") {
		if tm, ok := te.(map[string]interface{}); ok {
			if h := jStr(tm, "hashtag_name"); h != "" {
				m.Topics = append(m.Topics, h)
			}
		}
	}
	// 视频要点 (chapter_list): {desc=标题, detail=描述, timestamp=毫秒}。长视频才有。
	for _, c := range jSlice(d, "chapter_list") {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		title := strings.TrimSpace(jStr(cm, "desc"))
		if title == "" {
			continue
		}
		m.Chapters = append(m.Chapters, douyinChapter{
			TimeSec: int(jFloat(cm, "timestamp")/1000.0 + 0.5), // ms → 秒 (四舍五入)
			Title:   title,
			Detail:  strings.TrimSpace(jStr(cm, "detail")),
		})
	}
	m.ChapterAbstract = strings.TrimSpace(jStr(d, "chapter_abstract"))
	if m.Title == "" {
		m.Title = lang.T("抖音视频", "Douyin video")
	}
	return m
}

// youtube.go —— YouTube 视频适配器 (Category: Specific): 列出播放过的视频 + 元数据。
//
// 播放时 googlevideo 流过代理, 本适配器截下签名流 URL 并关联元数据再报出。ExternalID 取 videoId。
//
// 设计 (仿 douyin.go)：
//  1. /youtubei/v1/player JSON (或 watch 页 HTML 里内嵌的 ytInitialPlayerResponse) 流过 →
//     解析 videoDetails/microformat/streamingData → 缓存 {元数据 + 各清晰度档的 googlevideo `id`}。
//     **只缓存不发**，避免把推荐位没看的视频灌进列表。
//  2. 用户真播放 → 视频/音频流 (*.googlevideo.com/videoplayback) 流过 → 用 `id` 命中缓存 →
//     发射带元数据的 MediaInfo，Played=true。**只有真播放的才进列表** = 天然"已播放过滤"。
//
// 关联 key：googlevideo videoplayback URL 与 streamingData 格式 URL 共有的 `id` query 参数
// (形如 o-AbC...)，同一视频所有 itag/清晰度共享，且 signatureCipher 档的 url= 分量里也带 —— 故
// 明文档与加密档都能建索引 (加密档仅供关联，不能直接下)。与 douyin 的 CDN token 双索引同理。
//
// 字段路径来源：YouTube player response 公开 schema (videoDetails/
// microformat 路径有单测覆盖)。**streamingData 与 googlevideo `id` 关联属私有
// 流量细节，真机抓一份 /youtubei/v1/player + 一条 googlevideo 流校正即可** (私有 API 字段会变，
// 路径集中在 parseYoutubePlayer / youtubeStreamID 顶部)。
//
// 下载 URL 取舍：优先渐进式合并轨 (streamingData.formats[]，audio+video 一体、明文 url、免转码)；
// 无明文合并轨则回退用户实际播的 googlevideo 流 (可能是 DASH 纯视频/纯音频轨 —— 单轨下下来可能
// 缺音/缺画，与 douyin hvc1 同问题)。DASH 分轨合流交给 yt-dlp (需要 ffmpeg)。
package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

type YoutubePlugin struct {
	bridge *sdk.Bridge

	mu           sync.Mutex
	idIndex      map[string]*youtubeMeta // googlevideo `id` → 元数据
	loggedStream map[string]bool         // 已记过日志的 stream id (去噪, 每视频只记一次)
	lastVideoID  string                  // 最近解析的 videoId; 评论源 /youtubei/v1/next 不带 videoId, 用它归属 (仿 netease lastSongID)
	commentsSent map[string]bool         // 已抓过首屏评论的 videoId (只取首屏, 忽略后续翻页, 与 wx_video 快照语义一致)
}

func init() {
	Register(&YoutubePlugin{idIndex: map[string]*youtubeMeta{}, commentsSent: map[string]bool{}})
}

// logf 把诊断信息写进外壳的日志; 无 bridge.Log 时回退 stdlib log。
func (p *YoutubePlugin) logf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	if p.bridge != nil && p.bridge.Log != nil {
		p.bridge.Log(msg)
		return
	}
	log.Printf("%s", msg)
}

func (p *YoutubePlugin) Name() string                 { return "youtube" }
func (p *YoutubePlugin) Category() sdk.Category       { return sdk.CategorySpecific }
func (p *YoutubePlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

func (p *YoutubePlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

// Matches 接两类：① googlevideo 视频/音频流 (命中即发) ② YouTube 元数据 (player API / watch 页 / shorts，缓存)。
func (p *YoutubePlugin) Matches(host, path string) bool {
	if strings.Contains(host, "googlevideo.com") {
		return true // 视频/音频流
	}
	// InnerTube player 端点可能落在 www.youtube.com 或备用 youtubei.googleapis.com —— 按 path 匹配, 不限 host。
	if strings.Contains(path, "/youtubei/v1/player") {
		return true
	}
	if strings.Contains(path, "/youtubei/v1/next") { // 评论源 (首屏 + continuation)
		return true
	}
	if strings.Contains(path, "/youtubei/v1/get_watch") { // SPA 切歌打包端点 (电台/Mix 接龙, 内嵌 playerResponse)
		return true
	}
	if !strings.Contains(host, "youtube.com") {
		return false
	}
	return path == "/watch" || // watch 页 HTML (首屏内嵌 ytInitialPlayerResponse, 实测元数据主来源)
		strings.HasPrefix(path, "/shorts/") // Shorts 页 HTML
}

func (p *YoutubePlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || (resp.StatusCode != 200 && resp.StatusCode != 206) {
		return nil
	}
	host := resp.Request.Host
	path := resp.Request.URL.Path
	rawURL := resp.Request.URL.String()

	// 视频/音频流：**不读 body** (可能上百 MB)。只用 URL 的 `id` 关联缓存的元数据。
	if strings.Contains(host, "googlevideo.com") {
		if !strings.Contains(path, "/videoplayback") {
			return nil
		}
		id := youtubeStreamID(rawURL)
		meta := p.lookupStream(rawURL)
		p.logStreamOnce(id, meta != nil, youtubeItag(rawURL)) // 诊断: 每 id 记一次 stream + hit/miss
		if meta != nil {
			// 带上浏览器播这段流时的原始请求头 (Referer/UA/Cookie/Range)。保存时重新下载
			// 签名 CDN 直链，缺这些头会被 googlevideo 判非法来源退 403 —— 与 douyin 同理。
			reqHeader := resp.Request.Header.Clone()
			safeGo(func() { p.emit(meta, rawURL, reqHeader) })
			return resp // 接管：宿主不再调度后续插件, 避免通用插件再报一条没有元数据的重复条目
		}
		return nil // 未缓存元数据：不接管, 交给后续插件
	}

	// 顺带把浏览器发往 youtube.com 的登录 cookie 刷进本地 cookies.txt (供 yt-dlp 下载过反爬)。
	// 内容变化才写; cookie 只存在本地文件里, 不进 MediaInfo。
	if strings.Contains(host, "youtube.com") && p.bridge != nil && p.bridge.SaveYouTubeCookies != nil {
		if c := resp.Request.Header.Get("Cookie"); ytCookieLooksAuthed(c) {
			p.bridge.SaveYouTubeCookies(c)
		}
	}

	// 元数据：读 body 并 restore 给浏览器。
	if resp.Body == nil {
		return nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	p.logf("[youtube] meta resp host=%s path=%s status=%d ct=%q", host, path, resp.StatusCode, ct) // 诊断: 看清哪些 youtube 请求流过

	// 评论源 /youtubei/v1/next：解析 commentEntityPayload → EnrichBySession 归属到 lastVideoID。
	if strings.Contains(path, "/youtubei/v1/next") {
		body, err := io.ReadAll(resp.Body)
		resp.Body = restoreBody(body)
		if err == nil {
			safeGo(func() { p.handleComments(body) })
		}
		return nil
	}

	// SPA 切歌打包端点 /youtubei/v1/get_watch：电台/Mix 自动接龙、队列切歌时的元数据来源之一
	// (实测: 切歌在 整页/watch、/v1/player、get_watch 三种形态间随机切换, 前两种
	// 已覆盖, 漏这种导致接龙歌曲列不出来)。响应打包 playerResponse (+watchNext), 深搜提取。
	if strings.Contains(path, "/youtubei/v1/get_watch") {
		body, err := io.ReadAll(resp.Body)
		resp.Body = restoreBody(body)
		if err == nil {
			safeGo(func() { p.handleGetWatch(body) })
		}
		return nil
	}

	isPlayer := strings.Contains(path, "/youtubei/v1/player")
	isHTML := strings.Contains(ct, "html")
	if !isPlayer && !isHTML {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body = restoreBody(body)
	if err != nil {
		return nil
	}
	if isPlayer {
		safeGo(func() { p.handlePlayer(body, "player-api", "", "") })
	} else if isHTML {
		// watch / shorts 页：抠出内嵌的 ytInitialPlayerResponse (元数据 + streamingData) 与 ytInitialData
		// (频道 owner 头像 + handle)。首屏加载常直接用内嵌 JSON、不再单发 /youtubei/v1/player, 故这是主来源。
		htmlStr := string(body)
		avatar, ownerHandle := parseYoutubeOwner(extractYtInitialData(htmlStr))
		if pr := extractYtInitialPlayerResponse(htmlStr); pr != nil {
			safeGo(func() { p.handlePlayer(pr, "watch-html", avatar, ownerHandle) })
		} else {
			p.logf("[youtube] watch/shorts HTML (path=%s len=%d) 未找到内嵌 ytInitialPlayerResponse", path, len(body))
		}
	}
	return nil // 旁路嗅探，不接管响应
}

// ---- 关联 key 提取 (纯，可测) --------------------------------------------

// ytCookieLooksAuthed 判断 Cookie 头是否含 YouTube 登录态标记 (匿名 cookie 过不了反爬, 不写)。
func ytCookieLooksAuthed(c string) bool {
	if c == "" {
		return false
	}
	return strings.Contains(c, "__Secure-3PSID") || strings.Contains(c, "LOGIN_INFO") || strings.Contains(c, "SAPISID")
}

// youtubeItag 取 googlevideo URL 的 `itag` (清晰度/编码档标识)，诊断用。无 → ""。
func youtubeItag(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		return u.Query().Get("itag")
	}
	return ""
}

// youtubeStreamID 从 googlevideo videoplayback URL 取 `id` query 参数 (video 级稳定标识，
// 同一视频所有 itag/清晰度共享)。非 googlevideo 链 / 无 id → ""。
func youtubeStreamID(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Query().Get("id")
}

// youtubeFormatURL 取单个 streamingData 格式档的 URL：明文 url 优先；否则从 signatureCipher/
// cipher (urlencoded "url=..&s=..&sp=sig") 解出 url= 分量。**cipher 分量缺签名，不可直接下载，
// 仅用于提取 `id` 建关联索引**；明文 url 才可下 (isPlain 标出)。
func youtubeFormatURL(f map[string]interface{}) (rawURL string, isPlain bool) {
	if u := jStr(f, "url"); u != "" {
		return u, true
	}
	cipher := jStr(f, "signatureCipher")
	if cipher == "" {
		cipher = jStr(f, "cipher")
	}
	if cipher == "" {
		return "", false
	}
	vals, err := url.ParseQuery(cipher)
	if err != nil {
		return "", false
	}
	return vals.Get("url"), false
}

// ---- player response 解析 (纯，可测) -------------------------------------

// youtubeMeta 是解析输出 (不含随机量)。
type youtubeMeta struct {
	VideoID      string
	Title        string
	Author       string
	AuthorHandle string
	AuthorAvatar string // 频道头像 (来自 watch HTML 的 ytInitialData，playerResponse 里没有)
	CoverURL     string
	CanonicalURL string
	Description  string
	DurationSec  float64
	PublishSec   int64
	ViewCount    int
	Topics       []string
	DownloadURL  string   // 渐进式合并轨明文 url (audio+video 一体)；"" = 只有 DASH/加密档
	StreamIDs    []string // 各档 googlevideo `id`，供流→元数据关联
}

// parseYoutubePlayer 从 player response JSON 抽元数据 + 流关联 id (纯)。无 videoId → nil。
func parseYoutubePlayer(body []byte) *youtubeMeta {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	vd := jMap(root, "videoDetails")
	videoID := jStr(vd, "videoId")
	if videoID == "" {
		return nil
	}
	micro := jMap(jMap(root, "microformat"), "playerMicroformatRenderer")

	m := &youtubeMeta{
		VideoID:      videoID,
		Title:        jStr(vd, "title"),
		Author:       jStr(vd, "author"),
		Description:  jStr(vd, "shortDescription"),
		CoverURL:     youtubeThumbnail(vd),
		CanonicalURL: "https://www.youtube.com/watch?v=" + videoID,
	}
	if m.Author == "" {
		m.Author = jStr(micro, "ownerChannelName")
	}
	m.AuthorHandle = youtubeHandle(jStr(micro, "ownerProfileUrl"))
	if secs, err := strconv.Atoi(jStr(vd, "lengthSeconds")); err == nil {
		m.DurationSec = float64(secs)
	}
	if vc, err := strconv.Atoi(jStr(vd, "viewCount")); err == nil {
		m.ViewCount = vc
	}
	m.PublishSec = parseYoutubePublish(jStr(micro, "publishDate"))
	for _, k := range jSlice(vd, "keywords") {
		if s, ok := k.(string); ok && s != "" {
			m.Topics = append(m.Topics, s)
		}
	}

	streaming := jMap(root, "streamingData")
	m.DownloadURL = pickYoutubeDownloadURL(streaming)
	m.StreamIDs = extractYoutubeStreamIDs(streaming)
	return m
}

// pickYoutubeDownloadURL 取渐进式合并轨 (streamingData.formats[]，audio+video 一体) 里码率最高的
// **明文** url。无明文合并轨 (常见：现代 YT 只给加密档或纯 DASH) → ""，emit 时回退实际播放流。
func pickYoutubeDownloadURL(streaming map[string]interface{}) string {
	best := ""
	bestBitrate := -1.0
	for _, f := range jSlice(streaming, "formats") {
		fm, ok := f.(map[string]interface{})
		if !ok {
			continue
		}
		u, plain := youtubeFormatURL(fm)
		if !plain || u == "" {
			continue // 加密档无签名不可直接下
		}
		if br := jFloat(fm, "bitrate"); br > bestBitrate {
			bestBitrate = br
			best = u
		}
	}
	return best
}

// extractYoutubeStreamIDs 收集 formats + adaptiveFormats 所有档的 googlevideo `id` (去重)，
// 供播放流→元数据关联。加密档也收 (其 url= 分量带 id)。
func extractYoutubeStreamIDs(streaming map[string]interface{}) []string {
	seen := map[string]bool{}
	var ids []string
	for _, key := range []string{"formats", "adaptiveFormats"} {
		for _, f := range jSlice(streaming, key) {
			fm, ok := f.(map[string]interface{})
			if !ok {
				continue
			}
			u, _ := youtubeFormatURL(fm)
			if id := youtubeStreamID(u); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	// SABR/UMP 模式 streamingData 可能只给 serverAbrStreamingUrl (格式档无 url/cipher),
	// 其 query 同样带 `id` (真机观测 itag="" 的 SABR 流与各档共享同一 id)。
	if id := youtubeStreamID(jStr(streaming, "serverAbrStreamingUrl")); id != "" && !seen[id] {
		ids = append(ids, id)
	}
	return ids
}

// youtubeThumbnail 取 videoDetails.thumbnail.thumbnails[] 里最后一张 (最大尺寸)。
func youtubeThumbnail(vd map[string]interface{}) string {
	thumbs := jSlice(jMap(vd, "thumbnail"), "thumbnails")
	for i := len(thumbs) - 1; i >= 0; i-- {
		if tm, ok := thumbs[i].(map[string]interface{}); ok {
			if u := jStr(tm, "url"); u != "" {
				return u
			}
		}
	}
	return ""
}

// youtubeHandle 从 ownerProfileUrl (如 http://www.youtube.com/@Veritasium) 取 @handle。无则 ""。
func youtubeHandle(profileURL string) string {
	if i := strings.Index(profileURL, "/@"); i >= 0 {
		h := profileURL[i+1:] // 保留 @
		if j := strings.IndexAny(h, "/?#"); j >= 0 {
			h = h[:j]
		}
		return h
	}
	return ""
}

// parseYoutubePublish 把 microformat.publishDate 解成 epoch 秒。支持纯日期与带时区两种形态；
// 无法解析 → 0 (不写)。
func parseYoutubePublish(s string) int64 {
	if s == "" {
		return 0
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// extractYtInitialPlayerResponse 从 watch/shorts 页 HTML 抠出内嵌的 ytInitialPlayerResponse。
func extractYtInitialPlayerResponse(html string) []byte {
	return extractAssignedJSONObject(html, "ytInitialPlayerResponse")
}

// extractYtInitialData 从 watch/shorts 页 HTML 抠出内嵌的 ytInitialData (含频道 owner/头像/评论骨架)。
func extractYtInitialData(html string) []byte {
	return extractAssignedJSONObject(html, "ytInitialData")
}

// extractAssignedJSONObject 从 HTML 里抠出赋给 varName 的 JSON 对象 (花括号配平，跳过字符串内括号)。
// 覆盖 `X = {…}` / `window["X"] = {…}` / `var X = {…}` / `"X":{…}` 几种内嵌写法。找不到 → nil。
func extractAssignedJSONObject(html, varName string) []byte {
	markers := []string{
		varName + " = ", varName + "=",
		`window["` + varName + `"] = `, `window['` + varName + `'] = `,
		"var " + varName + " = ",
		`"` + varName + `":`,
	}
	for _, marker := range markers {
		idx := strings.Index(html, marker)
		if idx < 0 {
			continue
		}
		start := idx + len(marker)
		for start < len(html) && (html[start] == ' ' || html[start] == '\t') {
			start++
		}
		if start >= len(html) || html[start] != '{' {
			continue
		}
		if obj := scanBalancedObject(html[start:]); obj != "" {
			return []byte(obj)
		}
	}
	return nil
}

// scanBalancedObject 从 s[0]=='{' 起返回配平的 JSON 对象子串 (含收尾 '}')；不配平返回 ""。
func scanBalancedObject(s string) string {
	depth := 0
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return ""
}

// parseYoutubeOwner 从 ytInitialData 抠频道 owner 头像(最大档) + @handle。字段路径 (已对照实际响应):
// contents.twoColumnWatchNextResults.results.results.contents[].videoSecondaryInfoRenderer.owner.videoOwnerRenderer:
//
//	.thumbnail.thumbnails[] (末位=最大) → avatar; .navigationEndpoint.browseEndpoint.canonicalBaseUrl (=/@Handle) → handle。
//
// handle 供 playerResponse 缺 ownerProfileUrl 时兜底 (handle 是作者的稳定标识)。
func parseYoutubeOwner(data []byte) (avatar, handle string) {
	if len(data) == 0 {
		return "", ""
	}
	var root map[string]interface{}
	if err := json.Unmarshal(data, &root); err != nil {
		return "", ""
	}
	results := jMap(jMap(jMap(jMap(root, "contents"), "twoColumnWatchNextResults"), "results"), "results")
	for _, c := range jSlice(results, "contents") {
		cm, ok := c.(map[string]interface{})
		if !ok {
			continue
		}
		vor := jMap(jMap(jMap(cm, "videoSecondaryInfoRenderer"), "owner"), "videoOwnerRenderer")
		if vor == nil {
			continue
		}
		for _, t := range jSlice(jMap(vor, "thumbnail"), "thumbnails") {
			if tm, ok := t.(map[string]interface{}); ok {
				if u := jStr(tm, "url"); u != "" {
					avatar = u // 末位=最大档
				}
			}
		}
		handle = youtubeHandle(jStr(jMap(jMap(vor, "navigationEndpoint"), "browseEndpoint"), "canonicalBaseUrl"))
		if avatar != "" || handle != "" {
			return avatar, handle
		}
	}
	return avatar, handle
}

// parseYoutubeComments 从 /youtubei/v1/next 抠首屏评论 (纯)。字段路径 (已对照实际响应):
// frameworkUpdates.entityBatchUpdate.mutations[].payload.commentEntityPayload。只取 replyLevel==0 顶层评论,
// 转成各平台通用的评论字段 (nickname/headUrl/content/likeCount/replyCount/commentId)。
// createtime 不填: YT 只给相对时间 ("7 months ago"), 无绝对 epoch, 不伪造。
func parseYoutubeComments(body []byte) []map[string]interface{} {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	muts := jSlice(jMap(jMap(root, "frameworkUpdates"), "entityBatchUpdate"), "mutations")
	var out []map[string]interface{}
	for _, m := range muts {
		mm, ok := m.(map[string]interface{})
		if !ok {
			continue
		}
		cep := jMap(jMap(mm, "payload"), "commentEntityPayload")
		if cep == nil {
			continue
		}
		props := jMap(cep, "properties")
		if jInt(props, "replyLevel") != 0 {
			continue // 只取顶层评论, 跳过 reply
		}
		content := jStr(jMap(props, "content"), "content")
		if content == "" {
			continue
		}
		author := jMap(cep, "author")
		toolbar := jMap(cep, "toolbar")
		out = append(out, map[string]interface{}{
			"commentId":     jStr(props, "commentId"),
			"nickname":      jStr(author, "displayName"), // YT 现以 @handle 作评论者名 (与页面一致)
			"headUrl":       jStr(author, "avatarThumbnailUrl"),
			"content":       content,
			"likeCount":     parseYoutubeCount(jStr(toolbar, "likeCountNotliked")),
			"replyCount":    parseYoutubeCount(jStr(toolbar, "replyCount")),
			"publishedTime": jStr(props, "publishedTime"), // 相对时间字符串 (存档备用)
			"isCreator":     jBool(author, "isCreator"),
			"isVerified":    jBool(author, "isVerified"),
		})
	}
	return out
}

// parseYoutubeCommentTotal 从 /youtubei/v1/next 抠评论总数。字段路径 (已对照实际响应):
// commentsHeaderRenderer.countText.runs[0].text = "6,738"。找不到 → 0。
func parseYoutubeCommentTotal(body []byte) int {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return 0
	}
	h := findYoutubeRenderer(root, "commentsHeaderRenderer")
	if h == nil {
		return 0
	}
	for _, r := range jSlice(jMap(h, "countText"), "runs") {
		if rm, ok := r.(map[string]interface{}); ok {
			if n := parseYoutubeCount(jStr(rm, "text")); n > 0 {
				return n
			}
		}
	}
	return 0
}

// findYoutubeRenderer 深度优先找第一个含 key 的嵌套 map (定位深埋 renderer)。
func findYoutubeRenderer(o interface{}, key string) map[string]interface{} {
	switch v := o.(type) {
	case map[string]interface{}:
		if inner, ok := v[key].(map[string]interface{}); ok {
			return inner
		}
		for _, val := range v {
			if r := findYoutubeRenderer(val, key); r != nil {
				return r
			}
		}
	case []interface{}:
		for _, val := range v {
			if r := findYoutubeRenderer(val, key); r != nil {
				return r
			}
		}
	}
	return nil
}

// derefIntOrZero 解指针, nil → 0 (仅日志用)。
func derefIntOrZero(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// parseYoutubeCount 把 YT 计数串转 int: 纯数字 "493" → 493; 缩写 "1.3K"/"1.2M"/"2B" → 1300/1200000/2e9;
// 逗号千分位剥除。无法解析 → 0。
func parseYoutubeCount(s string) int {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	mult := 1.0
	switch s[len(s)-1] {
	case 'K', 'k':
		mult, s = 1e3, s[:len(s)-1]
	case 'M', 'm':
		mult, s = 1e6, s[:len(s)-1]
	case 'B', 'b':
		mult, s = 1e9, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return int(f * mult)
}

// ---- 元数据缓存 + 已播放发射 --------------------------------------------

func (p *YoutubePlugin) handlePlayer(body []byte, src, avatar, ownerHandle string) {
	meta := parseYoutubePlayer(body)
	if meta == nil {
		p.logf("[youtube] %s: player 响应无 videoDetails.videoId (len=%d) → 忽略", src, len(body))
		return
	}
	meta.AuthorAvatar = avatar
	if meta.AuthorHandle == "" { // playerResponse 缺 ownerProfileUrl 时用 ytInitialData 的 handle 兜底
		meta.AuthorHandle = ownerHandle
	}
	// lastVideoID 立即置 (即便无 streamIDs): 评论源 /youtubei/v1/next 不带 videoId, 靠它归属当前视频。
	p.mu.Lock()
	p.lastVideoID = meta.VideoID
	p.mu.Unlock()
	if len(meta.StreamIDs) == 0 {
		// streamingData 缺 formats/adaptiveFormats (直播 HLS / 需登录 / DRM / player 响应被裁剪),
		// 无从关联播放流 → 即便用户播放也发不出。这是"抓不到视频链接"的头号原因。
		p.logf("[youtube] %s: video=%s %q 无 stream id (streamingData 缺 formats/adaptiveFormats) → 无法关联播放流", src, meta.VideoID, meta.Title)
		return
	}
	p.mu.Lock()
	for _, id := range meta.StreamIDs {
		p.idIndex[id] = meta
	}
	p.mu.Unlock()
	p.logf("[youtube] %s: cached video=%s %q ids=%d 渐进式合并轨=%v 头像=%v", src, meta.VideoID, meta.Title, len(meta.StreamIDs), meta.DownloadURL != "", meta.AuthorAvatar != "")
}

// handleGetWatch 处理 SPA 切歌打包端点 /youtubei/v1/get_watch：深搜响应里内嵌的 playerResponse
// (= 第一个含 videoDetails 的对象, 不依赖打包层具体路径 —— 私有 API 外层结构会变, videoDetails
// 这个锚稳定), 复用 handlePlayer 缓存元数据+流关联 id。
func (p *YoutubePlugin) handleGetWatch(body []byte) {
	var root interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		p.logf("[youtube] get_watch: 响应非 JSON (len=%d) → 忽略", len(body))
		return
	}
	pr := findYoutubeMapWithKey(root, "videoDetails")
	if pr == nil {
		p.logf("[youtube] get_watch: 未找到内嵌 playerResponse (len=%d) → 忽略", len(body))
		return
	}
	prBytes, err := json.Marshal(pr)
	if err != nil {
		return
	}
	p.handlePlayer(prBytes, "get_watch", "", "")
}

// findYoutubeMapWithKey 深度优先找第一个**含有** key 的嵌套 map (返回该 map 本身, 与
// findYoutubeRenderer 返回 value 不同)。用于按稳定锚字段定位外层对象。
func findYoutubeMapWithKey(o interface{}, key string) map[string]interface{} {
	switch v := o.(type) {
	case map[string]interface{}:
		if _, ok := v[key]; ok {
			return v
		}
		for _, val := range v {
			if r := findYoutubeMapWithKey(val, key); r != nil {
				return r
			}
		}
	case []interface{}:
		for _, val := range v {
			if r := findYoutubeMapWithKey(val, key); r != nil {
				return r
			}
		}
	}
	return nil
}

// handleComments 解析 /youtubei/v1/next 的 commentEntityPayload → 归属 lastVideoID → EnrichBySession。
// 只取每个视频首屏一次 (与 wx_video 快照语义一致): 后续翻页 continuation 忽略。
func (p *YoutubePlugin) handleComments(body []byte) {
	if p.bridge == nil || p.bridge.EnrichBySession == nil {
		return
	}
	comments := parseYoutubeComments(body)
	if len(comments) == 0 {
		return // 该 next 响应不含评论 (up-next / 其它 continuation)
	}
	p.mu.Lock()
	vid := p.lastVideoID
	if vid == "" || p.commentsSent[vid] {
		p.mu.Unlock()
		return // 无当前视频归属 / 首屏已抓 → 忽略
	}
	p.commentsSent[vid] = true
	p.mu.Unlock()

	// CommentCount = 评论总数 (commentsHeaderRenderer.countText, 与 next 首屏 20 条区分)。
	enr := sdk.CommentEnrichment{Comments: comments}
	if total := parseYoutubeCommentTotal(body); total > 0 {
		enr.CommentCount = &total
	}
	p.bridge.EnrichBySession(vid, enr)
	p.logf("[youtube] comments video=%s 首屏 %d 条 总数=%d → enrich", vid, len(comments), derefIntOrZero(enr.CommentCount))
}

// lookupStream 同步 (锁内) 按流 URL 的 `id` 找缓存元数据；命中返回，否则 nil。
func (p *YoutubePlugin) lookupStream(rawURL string) *youtubeMeta {
	id := youtubeStreamID(rawURL)
	if id == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.idIndex[id]
}

// logStreamOnce 记录"播放流到了 + 是否命中缓存"，每个 id 只记一次 (range 请求会重复到达)。
func (p *YoutubePlugin) logStreamOnce(id string, hit bool, itag string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	if p.loggedStream == nil {
		p.loggedStream = map[string]bool{}
	}
	if p.loggedStream[id] {
		p.mu.Unlock()
		return
	}
	p.loggedStream[id] = true
	p.mu.Unlock()
	if hit {
		p.logf("[youtube] 播放流 id=%s itag=%s → 命中缓存, 发射", id, itag)
	} else {
		p.logf("[youtube] 播放流 id=%s itag=%s 未命中缓存 (对应 player 响应没流过代理, 或其 streamingData 里无此 id) → 不发", id, itag)
	}
}

func (p *YoutubePlugin) emit(m *youtubeMeta, streamURL string, reqHeader http.Header) {
	if m.VideoID == "" {
		return
	}
	sign := sdk.Md5("youtube:" + m.VideoID) // 按 videoId 去重：同视频多档/音视频分轨流只发一次
	if p.bridge.MediaIsMarked(sign) {
		p.logf("[youtube] video=%s %q 已列出过(去重)→ 跳过。清空列表后重播可再列出", m.VideoID, m.Title)
		return
	}
	other := map[string]string{}
	if m.ViewCount > 0 {
		other["view_count"] = strconv.Itoa(m.ViewCount)
	}
	// 原始请求头 JSON, 保存时由下载器回放 (Range 跳过, 由下载器自己管)。
	if len(reqHeader) > 0 {
		if hb, err := json.Marshal(reqHeader); err == nil {
			other["headers"] = string(hb)
		}
	}
	// 下载地址: 用 CanonicalURL (watch?v=…) —— YouTube 文件下载走 yt-dlp (本适配器的 Fetch),
	// 由 yt-dlp 负责 SABR/403/DASH 合流。裸流 URL (streamURL=SABR /
	// progressive itag18=403) 均不可裸 HTTP 重放 (实测), 故 Url 存 canonical 供 yt-dlp。
	downloadURL := m.CanonicalURL
	if downloadURL == "" {
		downloadURL = streamURL
	}
	title := m.Title
	if title == "" {
		title = lang.T("YouTube 视频", "YouTube video")
	}
	res := sdk.MediaInfo{
		Id:             newID(sign),
		Url:            downloadURL,
		UrlSign:        sign,
		CoverUrl:       m.CoverURL,
		Domain:         sdk.GetTopLevelDomain(downloadURL),
		Classify:       "video",
		Suffix:         ".mp4",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "video/mp4",
		SourcePlatform: "youtube",
		Title:          title,
		Description:    m.Description,
		Author:         m.Author,
		AuthorHandle:   m.AuthorHandle,
		AuthorAvatar:   m.AuthorAvatar,
		Duration:       m.DurationSec,
		PublishTime:    m.PublishSec,
		ExternalID:     m.VideoID,
		CanonicalURL:   m.CanonicalURL,
		Topics:         m.Topics,
		Played:         true, // 流过代理 = 用户已播放
		OtherData:      other,
	}
	p.bridge.MarkMedia(sign)
	p.bridge.Send("newResources", res)
}

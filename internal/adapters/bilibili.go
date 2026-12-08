// bilibili.go —— B 站视频适配器 (Category: Specific): 列出播放过的视频 + 元数据。
//
// 播放时 upos CDN 流过代理, 本适配器把它关联到缓存的元数据再报出。ExternalID 取 bvid。
//
// 设计 (仿 youtube.go，国内站点无需 UpstreamProxy)：
//  1. 元数据流过 → 缓存 (只缓存不发，避免推荐位没看的视频灌进列表)。两个来源：
//     - /video/BVxx 页 HTML 内嵌 window.__INITIAL_STATE__ (首屏加载主来源)
//     - api.bilibili.com /x/web-interface/view (+wbi 变体; SPA 切视频时的元数据来源)
//  2. 用户真播放 → DASH 分轨流 (*.bilivideo.com 等 /upgcxcode/…/{cid}/{cid}-1-*.m4s) 流过 →
//     从 URL 路径抠 cid 命中缓存 → 发射 MediaInfo，Played=true。**只有真播放的才进列表**。
//
// 关联 key：upos CDN 路径固定形如 /upgcxcode/{xx}/{yy}/{cid}/{cid}-1-{track}.m4s，cid 是
// 视频分 P 级稳定标识；元数据侧 videoData.cid + pages[].cid 给出全部 cid → 建 cid→meta 索引。
// (对比 youtube: googlevideo `id` 需从 streamingData 各档 URL 提取；B 站 cid 直接在流路径里，更稳。)
//
// 字段路径来源：B 站 web 端公开 JSON 结构 (__INITIAL_STATE__.videoData / x/web-interface/view
// data / x/v2/reply)。**私有字段会变**——路径集中在各 parse* 顶部，
// 真机抓一份响应即可校正 (meta resp 诊断日志已埋，见 OnResponse)。
//
// 下载：走 yt-dlp (本适配器的 Fetch)。B 站 DASH 音视频
// 分轨必须 ffmpeg 合流，且流 URL 有时效签名 —— 与 YouTube 同理不裸 HTTP 重放，Url 存 canonical
// (https://www.bilibili.com/video/{bvid}) 供 yt-dlp。高清晰度 (>480p) 需登录 cookies，插件顺带
// 把浏览器 SESSDATA 刷进本地 bilibili_cookies.txt (bridge.SaveBilibiliCookies)。
package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

type BilibiliPlugin struct {
	bridge *sdk.Bridge

	mu           sync.Mutex
	cidIndex     map[string]*bilibiliMeta // 分 P cid → 视频元数据
	aidToBvid    map[string]string        // aid → bvid (评论源 oid=aid, 用它归属)
	lastBvid     string                   // 最近解析的 bvid; oid 归属失败时兜底
	commentsSent map[string]bool          // 已抓过首屏评论的 bvid (只取首屏, 与 youtube/wx_video 快照语义一致)
	loggedStream map[string]bool          // 已记过日志的 cid (去噪, 每分 P 只记一次)
}

func init() {
	Register(&BilibiliPlugin{cidIndex: map[string]*bilibiliMeta{}, aidToBvid: map[string]string{}, commentsSent: map[string]bool{}})
}

// logf 把诊断信息写进外壳的日志; 无 bridge.Log 时回退 stdlib log。
func (p *BilibiliPlugin) logf(format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	if p.bridge != nil && p.bridge.Log != nil {
		p.bridge.Log(msg)
		return
	}
	log.Printf("%s", msg)
}

func (p *BilibiliPlugin) Name() string                 { return "bilibili" }
func (p *BilibiliPlugin) Category() sdk.Category       { return sdk.CategorySpecific }
func (p *BilibiliPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

func (p *BilibiliPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

// Matches 接三类：① upos CDN 视频/音频流 (命中即发) ② view 元数据 API (缓存)
// ③ 视频页 HTML (内嵌 __INITIAL_STATE__, 缓存) + 评论 API。
func (p *BilibiliPlugin) Matches(host, path string) bool {
	// DASH/FLV 点播流: upos-sz-mirror*.bilivideo.com / cn-*.bilivideo.com / *.mcdn.bilivideo.cn /
	// upos-hz-mirrorakam.akamaized.net (海外镜像)。/upgcxcode/ 限定点播, 排除直播 /live-bvc/。
	if strings.Contains(host, "bilivideo") || strings.Contains(host, "akamaized.net") {
		return strings.Contains(path, "/upgcxcode/")
	}
	if strings.Contains(host, "api.bilibili.com") {
		return bilibiliIsViewPath(path) || bilibiliIsReplyMainPath(path)
	}
	if !strings.Contains(host, "bilibili.com") {
		return false
	}
	return strings.HasPrefix(path, "/video/") // 视频页 HTML (BV/av 号)
}

func (p *BilibiliPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || (resp.StatusCode != 200 && resp.StatusCode != 206) {
		return nil
	}
	host := resp.Request.Host
	path := resp.Request.URL.Path

	// 视频/音频流：**不读 body** (可能上百 MB)。只用 URL 路径里的 cid 关联缓存元数据。
	// DASH 分段用 range 请求, 同一 cid 会到达几十次 —— 只在**首次**发射 (emit 内的 bvid 去重
	// 本可挡住重复, 但每段都调 emit 会刷屏"已列出过"日志 + 白起 goroutine), 后续段照样接管
	// (return resp), 宿主不再调度后续插件, 不会重复列出。
	if strings.Contains(host, "bilivideo") || strings.Contains(host, "akamaized.net") {
		cid := bilibiliCidFromURL(path)
		meta := p.lookupCid(cid)
		first := p.markStreamSeen(cid, meta != nil)
		if meta != nil {
			if first {
				reqHeader := resp.Request.Header.Clone()
				rawURL := resp.Request.URL.String()
				safeGo(func() { p.emit(meta, rawURL, reqHeader) })
			}
			return resp // 接管每个命中分段：宿主不再调度后续插件, 避免重复条目
		}
		return nil // 未缓存元数据：不接管, 交给后续插件
	}

	// 顺带把浏览器发往 bilibili.com 的登录 cookie 刷进本地 bilibili_cookies.txt
	// (供 yt-dlp 下载高清晰度档; >480p 需登录态)。内容变化才写;
	// cookie 只存在本地文件里, 不进 MediaInfo。
	if p.bridge != nil && p.bridge.SaveBilibiliCookies != nil {
		if c := resp.Request.Header.Get("Cookie"); biliCookieLooksAuthed(c) {
			p.bridge.SaveBilibiliCookies(c)
		}
	}

	// 元数据/评论：读 body 并 restore 给浏览器。
	if resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body = restoreBody(body) // 务必 restore 给浏览器
	if err != nil {
		return nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	p.logf("[bilibili] meta resp host=%s path=%s status=%d ct=%q len=%d", host, path, resp.StatusCode, ct, len(body)) // 诊断: 看清哪些 bilibili 请求流过

	switch {
	case strings.Contains(path, "/x/v2/reply"):
		q := resp.Request.URL.Query()
		oid, typ := q.Get("oid"), q.Get("type")
		safeGo(func() { p.handleComments(oid, typ, body) })
	case strings.Contains(path, "/x/web-interface/view") || strings.Contains(path, "/x/web-interface/wbi/view"):
		safeGo(func() { p.handleMeta(parseBilibiliView(body), "view-api") })
	default: // /video/ 页 HTML
		if !strings.Contains(ct, "html") {
			return nil
		}
		safeGo(func() { p.handleMeta(parseBilibiliInitialState(string(body)), "video-html") })
	}
	return nil // 旁路嗅探，不接管响应
}

// ---- 关联 key 提取 (纯，可测) --------------------------------------------

// bilibiliCidRe 匹配 upos 点播路径 /upgcxcode/{xx}/{yy}/{cid}/{cid}-1-{track}.m4s|.flv|.mp4
// 里的目录级 cid (分 P 级稳定标识, DASH 视频轨/音频轨共享)。
var bilibiliCidRe = regexp.MustCompile(`/upgcxcode/\d+/\d+/(\d+)/`)

// bilibiliCidFromURL 从 upos CDN 流路径抠 cid。非点播路径 / 不匹配 → ""。
func bilibiliCidFromURL(path string) string {
	m := bilibiliCidRe.FindStringSubmatch(path)
	if m == nil {
		return ""
	}
	return m[1]
}

// biliCookieLooksAuthed 判断 Cookie 头是否含 B 站登录态标记 (SESSDATA 是 web 会话主凭证)。
func biliCookieLooksAuthed(c string) bool {
	return strings.Contains(c, "SESSDATA")
}

// bilibiliIsViewPath 只认真正带 videoData 的 view 接口: /x/web-interface/view、wbi/view、
// view/detail。**排除** /view/conclusion/judge、/view/uplikeimg、/view/cards 等同前缀子路径
// (它们 200 但无 videoData, 否则每条都白读 body + 打"未解析"噪音)。
func bilibiliIsViewPath(path string) bool {
	return strings.HasSuffix(path, "/x/web-interface/view") ||
		strings.HasSuffix(path, "/x/web-interface/wbi/view") ||
		strings.HasSuffix(path, "/x/web-interface/view/detail")
}

// bilibiliIsReplyMainPath 只认评论主列表: /x/v2/reply/wbi/main、/x/v2/reply/main、
// 老接口 /x/v2/reply。**排除** 楼中楼 /reply/reply 与非评论子路径 /reply/subject/description。
func bilibiliIsReplyMainPath(path string) bool {
	return strings.HasSuffix(path, "/x/v2/reply") ||
		(strings.Contains(path, "/x/v2/reply/") && strings.HasSuffix(path, "/main"))
}

// ---- 元数据解析 (纯，可测) -----------------------------------------------

// bilibiliMeta 是解析输出 (不含随机量)。
type bilibiliMeta struct {
	Bvid         string
	Aid          string
	Title        string
	Desc         string
	CoverURL     string
	DurationSec  float64
	PublishSec   int64
	Owner        string // UP 主昵称
	OwnerMid     string // UP 主 mid (稳定 handle)
	OwnerFace    string // UP 主头像 URL
	Tname        string // 分区名 (如 "科技")
	Topics       []string
	ViewCount    int
	DanmakuCount int
	ReplyCount   int
	LikeCount    int
	FavCount     int
	ShareCount   int
	Cids         []string // 全部分 P cid (含主 cid)，供流→元数据关联
}

// parseBilibiliVideoData 从 videoData 形态的 map 抽元数据 (纯)。字段路径与页面脚本
// 同源: bvid/aid/cid/title/desc/pic/duration(秒)/pubdate(epoch 秒)/owner{mid,name,face}/
// stat{view,danmaku,reply,like,favorite,share}/tname/pages[{cid}]。无 bvid → nil。
func parseBilibiliVideoData(vd map[string]interface{}, topics []string) *bilibiliMeta {
	bvid := jStr(vd, "bvid")
	if bvid == "" {
		return nil
	}
	owner := jMap(vd, "owner")
	stat := jMap(vd, "stat")
	m := &bilibiliMeta{
		Bvid:         bvid,
		Aid:          jsonNumStr(vd["aid"]),
		Title:        jStr(vd, "title"),
		Desc:         jStr(vd, "desc"),
		CoverURL:     normalizeBiliURL(jStr(vd, "pic")),
		DurationSec:  jFloat(vd, "duration"),
		PublishSec:   int64(jFloat(vd, "pubdate")),
		Owner:        jStr(owner, "name"),
		OwnerMid:     jsonNumStr(owner["mid"]),
		OwnerFace:    normalizeBiliURL(jStr(owner, "face")),
		Tname:        jStr(vd, "tname"),
		Topics:       topics,
		ViewCount:    jInt(stat, "view"),
		DanmakuCount: jInt(stat, "danmaku"),
		ReplyCount:   jInt(stat, "reply"),
		LikeCount:    jInt(stat, "like"),
		FavCount:     jInt(stat, "favorite"),
		ShareCount:   jInt(stat, "share"),
	}
	if m.Tname != "" {
		m.Topics = appendUnique(m.Topics, m.Tname)
	}
	seen := map[string]bool{}
	if cid := jsonNumStr(vd["cid"]); cid != "" {
		seen[cid] = true
		m.Cids = append(m.Cids, cid)
	}
	for _, pg := range jSlice(vd, "pages") {
		if pm, ok := pg.(map[string]interface{}); ok {
			if cid := jsonNumStr(pm["cid"]); cid != "" && !seen[cid] {
				seen[cid] = true
				m.Cids = append(m.Cids, cid)
			}
		}
	}
	return m
}

// parseBilibiliView 从 /x/web-interface/view (+wbi / view/detail) 响应抽元数据 (纯)。
// 形态: {code:0, data:{…videoData 同形…}} 或 view/detail 的 {data:{View:{…}, Tags:[{tag_name}]}}。
// code!=0 / 无 bvid → nil。
func parseBilibiliView(body []byte) *bilibiliMeta {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	if code, ok := root["code"].(float64); ok && code != 0 {
		return nil
	}
	data := jMap(root, "data")
	var topics []string
	if view := jMap(data, "View"); view != nil { // view/detail 形态
		for _, t := range jSlice(data, "Tags") {
			if tm, ok := t.(map[string]interface{}); ok {
				if n := jStr(tm, "tag_name"); n != "" {
					topics = append(topics, n)
				}
			}
		}
		data = view
	}
	return parseBilibiliVideoData(data, topics)
}

// parseBilibiliInitialState 从 /video/ 页 HTML 抠内嵌 window.__INITIAL_STATE__ 并解析 (纯)。
// 形态: {videoData:{…}, tags:[{tag_name}]}。找不到 / 无 videoData → nil。
func parseBilibiliInitialState(html string) *bilibiliMeta {
	raw := extractAssignedJSONObject(html, "__INITIAL_STATE__")
	if raw == nil {
		return nil
	}
	var root map[string]interface{}
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil
	}
	var topics []string
	for _, t := range jSlice(root, "tags") {
		if tm, ok := t.(map[string]interface{}); ok {
			if n := jStr(tm, "tag_name"); n != "" {
				topics = append(topics, n)
			}
		}
	}
	return parseBilibiliVideoData(jMap(root, "videoData"), topics)
}

// jsonNumStr 把 JSON number / string 统一成十进制字符串 (aid/mid/cid 数值大, 防精度写法同 neteaseID)。
func jsonNumStr(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	default:
		return ""
	}
}

// normalizeBiliURL 补协议: B 站 pic/face 常给协议相对形式 "//i1.hdslb.com/…"。
func normalizeBiliURL(u string) string {
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	return u
}

// appendUnique 尾插 s (若不存在)。
func appendUnique(list []string, s string) []string {
	for _, e := range list {
		if e == s {
			return list
		}
	}
	return append(list, s)
}

// ---- 评论解析 (纯，可测) --------------------------------------------------

// parseBilibiliReplies 从 /x/v2/reply(/wbi/main) 响应抠首屏评论 (纯)。字段路径:
// data.top_replies[] (置顶) + data.replies[]: rpid_str|rpid / member{uname,avatar} /
// content.message / like / rcount / ctime(epoch 秒)。转成各平台通用的评论字段
// (nickname/headUrl/content/likeCount/replyCount/commentId/createtime)。
func parseBilibiliReplies(body []byte) []map[string]interface{} {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	if code, ok := root["code"].(float64); ok && code != 0 {
		return nil
	}
	data := jMap(root, "data")
	var out []map[string]interface{}
	for _, key := range []string{"top_replies", "replies"} {
		for _, r := range jSlice(data, key) {
			rm, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			content := jStr(jMap(rm, "content"), "message")
			if content == "" {
				continue
			}
			member := jMap(rm, "member")
			id := jStr(rm, "rpid_str")
			if id == "" {
				id = jsonNumStr(rm["rpid"])
			}
			out = append(out, map[string]interface{}{
				"commentId":  id,
				"nickname":   jStr(member, "uname"),
				"headUrl":    normalizeBiliURL(jStr(member, "avatar")),
				"content":    content,
				"likeCount":  jInt(rm, "like"),
				"replyCount": jInt(rm, "rcount"),
				"createtime": int64(jFloat(rm, "ctime")), // epoch 秒, 与 wx 同单位
			})
		}
	}
	return out
}

// parseBilibiliReplyTotal 抠评论总数。路径: data.cursor.all_count (wbi/main)
// → data.page.count (老分页接口) 兜底。找不到 → 0。
func parseBilibiliReplyTotal(body []byte) int {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return 0
	}
	data := jMap(root, "data")
	if n := jInt(jMap(data, "cursor"), "all_count"); n > 0 {
		return n
	}
	return jInt(jMap(data, "page"), "count")
}

// ---- 元数据缓存 + 已播放发射 ----------------------------------------------

func (p *BilibiliPlugin) handleMeta(meta *bilibiliMeta, src string) {
	if meta == nil {
		p.logf("[bilibili] %s: 未解析出 videoData (bvid 缺失或结构变更) → 忽略", src)
		return
	}
	p.mu.Lock()
	p.lastBvid = meta.Bvid
	if meta.Aid != "" {
		p.aidToBvid[meta.Aid] = meta.Bvid
	}
	for _, cid := range meta.Cids {
		p.cidIndex[cid] = meta
	}
	p.mu.Unlock()
	if len(meta.Cids) == 0 {
		// cid 缺失 (结构变更/番剧等非普通视频页) → 无从关联播放流, 即便播放也发不出。
		p.logf("[bilibili] %s: video=%s %q 无 cid → 无法关联播放流 (需真机校正字段路径)", src, meta.Bvid, meta.Title)
		return
	}
	p.logf("[bilibili] %s: cached video=%s %q cids=%d up=%q", src, meta.Bvid, meta.Title, len(meta.Cids), meta.Owner)
}

// handleComments 解析评论首屏 → 按 oid(=aid) 归属 bvid → EnrichBySession。
// 只取每个视频首屏一次 (与 youtube/wx_video 快照语义一致): 后续翻页/重排忽略。
func (p *BilibiliPlugin) handleComments(oid, typ string, body []byte) {
	if p.bridge == nil || p.bridge.EnrichBySession == nil {
		return
	}
	if typ != "" && typ != "1" {
		return // type=1 才是视频评论区
	}
	comments := parseBilibiliReplies(body)
	if len(comments) == 0 {
		return
	}
	p.mu.Lock()
	bvid := p.aidToBvid[oid]
	if bvid == "" {
		bvid = p.lastBvid // oid 未知 (view 没流过) 用最近视频兜底
	}
	if bvid == "" || p.commentsSent[bvid] {
		p.mu.Unlock()
		return
	}
	p.commentsSent[bvid] = true
	p.mu.Unlock()

	enr := sdk.CommentEnrichment{Comments: comments}
	if total := parseBilibiliReplyTotal(body); total > 0 {
		enr.CommentCount = &total
	}
	p.bridge.EnrichBySession(bvid, enr)
	p.logf("[bilibili] comments video=%s 首屏 %d 条 总数=%d → enrich", bvid, len(comments), derefIntOrZero(enr.CommentCount))
}

// lookupCid 同步 (锁内) 按 cid 找缓存元数据；命中返回，否则 nil。
func (p *BilibiliPlugin) lookupCid(cid string) *bilibiliMeta {
	if cid == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cidIndex[cid]
}

// markStreamSeen 记录"播放流到了 + 是否命中缓存"，每个 cid 只记一次 (分段/双轨请求会重复到达)。
// 返回 true = 本次是该 cid 首次到达 (调用方据此只在首段发射)。
func (p *BilibiliPlugin) markStreamSeen(cid string, hit bool) bool {
	if cid == "" {
		return false
	}
	p.mu.Lock()
	if p.loggedStream == nil {
		p.loggedStream = map[string]bool{}
	}
	if p.loggedStream[cid] {
		p.mu.Unlock()
		return false
	}
	p.loggedStream[cid] = true
	p.mu.Unlock()
	if hit {
		p.logf("[bilibili] 播放流 cid=%s → 命中缓存, 发射", cid)
	} else {
		p.logf("[bilibili] 播放流 cid=%s 未命中缓存 (对应 view/HTML 元数据没流过代理) → 不发", cid)
	}
	return true
}

func (p *BilibiliPlugin) emit(m *bilibiliMeta, streamURL string, reqHeader http.Header) {
	if m.Bvid == "" {
		return
	}
	sign := sdk.Md5("bilibili:" + m.Bvid) // 按 bvid 去重：多分 P/视频音频分轨流只发一次
	if p.bridge.MediaIsMarked(sign) {
		p.logf("[bilibili] video=%s %q 已列出过(去重)→ 跳过。清空列表后重播可再列出", m.Bvid, m.Title)
		return
	}
	other := map[string]string{}
	if m.ViewCount > 0 {
		other["view_count"] = strconv.Itoa(m.ViewCount)
	}
	if m.DanmakuCount > 0 {
		other["danmaku_count"] = strconv.Itoa(m.DanmakuCount)
	}
	// 原始请求头 JSON: 仅当 canonical 缺失、回退裸流 URL 重放时才被消费 (防盗链需 Referer)。
	if len(reqHeader) > 0 {
		if hb, err := json.Marshal(reqHeader); err == nil {
			other["headers"] = string(hb)
		}
	}
	// 下载地址: 用 canonical 页 URL —— B 站文件下载走 yt-dlp (本适配器的 Fetch),
	// 由 yt-dlp 负责 DASH 分轨合流 + wbi 签名。裸流 URL 有
	// 时效签名且单轨缺音/缺画, 不裸 HTTP 重放 (与 youtube 同理)。
	canonical := "https://www.bilibili.com/video/" + m.Bvid
	title := m.Title
	if title == "" {
		title = lang.T("B 站视频", "Bilibili video")
	}
	res := sdk.MediaInfo{
		Id:             newID(sign),
		Url:            canonical,
		UrlSign:        sign,
		CoverUrl:       m.CoverURL,
		Domain:         sdk.GetTopLevelDomain(canonical),
		Classify:       "video",
		Suffix:         ".mp4",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "video/mp4",
		SourcePlatform: "bilibili",
		Title:          title,
		Description:    m.Desc,
		Author:         m.Owner,
		AuthorHandle:   m.OwnerMid, // 稳定 handle(mid)
		AuthorAvatar:   m.OwnerFace,
		Duration:       m.DurationSec,
		PublishTime:    m.PublishSec,
		ExternalID:     m.Bvid,
		CanonicalURL:   canonical,
		Topics:         m.Topics,
		CommentCount:   m.ReplyCount,
		LikeCount:      m.LikeCount,
		ShareCount:     m.ShareCount,
		FavCount:       m.FavCount,
		Played:         true, // 流过代理 = 用户已播放
		OtherData:      other,
	}
	p.bridge.MarkMedia(sign)
	p.bridge.Send("newResources", res)
}

// xiaohongshu.go —— 小红书适配器 (Category: Specific)。
//
// 旁路嗅探 `edith.xiaohongshu.com/api/sns/web/v1/feed`（SPA 内点进笔记时发的笔记详情
// JSON），一条 note = 一个条目，自成一体：
//   - 图文笔记 (type=normal) → article：正文 HTML(标题+desc+<img>) 交 SaveContent,
//     外壳保存文章时把远程图下载到本地并重写 <img src>。
//   - 视频笔记 (type=video) → video：取最佳 h264 master_url(签名 CDN 地址)，走下载器。
//
// 字段路径来自 /api/sns/web/v1/feed 的响应：
//
//	data.items[].note_card.{note_id,type,title,desc,time,ip_location,
//	  user{nickname,avatar,user_id}, interact_info{liked_count,collected_count,
//	  comment_count,share_count}, tag_list[]{name,type}, image_list[]{url_default,
//	  info_list[{image_scene,url}],width,height}, video.media{stream{h264,h265}[]
//	  {master_url,size,width,height,duration}, video{duration}}}
//
// 私有 API 字段路径会变——集中在 parseXhsFeed，真机抓一份响应即可校正。
package adapters

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
	gonanoid "github.com/matoous/go-nanoid/v2"
)

type XiaohongshuPlugin struct {
	bridge *sdk.Bridge
}

func init() { Register(&XiaohongshuPlugin{}) }

func (p *XiaohongshuPlugin) Name() string                 { return "xiaohongshu" }
func (p *XiaohongshuPlugin) Category() sdk.Category       { return sdk.CategorySpecific }
func (p *XiaohongshuPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

func (p *XiaohongshuPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

func (p *XiaohongshuPlugin) Matches(host, path string) bool {
	return strings.Contains(host, "xiaohongshu.com")
}

func (p *XiaohongshuPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || resp.StatusCode != 200 || resp.Body == nil {
		return nil
	}
	path := resp.Request.URL.Path
	isFeed := strings.Contains(path, "/api/sns/web/v1/feed")            // 笔记详情
	isComment := strings.Contains(path, "/api/sns/web/v2/comment/page") // 评论
	if !isFeed && !isComment {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body = restoreBody(body) // 务必 restore 给浏览器
	if err != nil {
		return nil
	}
	if isFeed {
		safeGo(func() { p.handleFeed(body) })
		return nil
	}
	// 评论: 每页都 enrich(后到的覆盖先到的); note_id 从 request query 取。
	// 不按 cursor 只取首屏——小红书首屏请求是否带 cursor 不确定, 宁可重复上报也别漏。
	noteID := resp.Request.URL.Query().Get("note_id")
	safeGo(func() { p.handleComments(noteID, body) })
	return nil // 旁路嗅探, 不接管响应
}

// ---- 纯解析 (可单测) --------------------------------------------------

type xhsImage struct {
	URL           string
	Width, Height int
}

type xhsNote struct {
	NoteID, Type, Title, Desc                            string
	Author, AuthorID, Avatar                             string
	Location                                             string
	PublishSec                                           int64
	Tags                                                 []string
	Images                                               []xhsImage
	VideoURL                                             string
	VideoW, VideoH                                       int
	VideoSize                                            float64
	VideoDurationSec                                     float64
	CoverURL                                             string
	LikedCount, CollectedCount, CommentCount, ShareCount int
}

// parseXhsFeed: {data:{items:[{model_type:"note", note_card:{...}}]}}
func parseXhsFeed(body []byte) []xhsNote {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	items := jSlice(jMap(root, "data"), "items")
	out := make([]xhsNote, 0, len(items))
	for _, it := range items {
		im, ok := it.(map[string]interface{})
		if !ok {
			continue
		}
		nc := jMap(im, "note_card")
		if nc == nil {
			continue
		}
		noteID := jStr(nc, "note_id")
		if noteID == "" {
			noteID = jStr(im, "id")
		}
		if noteID == "" {
			continue
		}
		n := xhsNote{
			NoteID:         noteID,
			Type:           jStr(nc, "type"),
			Title:          jStr(nc, "title"),
			Desc:           jStr(nc, "desc"),
			Location:       jStr(nc, "ip_location"),
			PublishSec:     int64(jFloat(nc, "time")) / 1000,
			LikedCount:     xhsAtoi(jStr(jMap(nc, "interact_info"), "liked_count")),
			CollectedCount: xhsAtoi(jStr(jMap(nc, "interact_info"), "collected_count")),
			CommentCount:   xhsAtoi(jStr(jMap(nc, "interact_info"), "comment_count")),
			ShareCount:     xhsAtoi(jStr(jMap(nc, "interact_info"), "share_count")),
		}
		if u := jMap(nc, "user"); u != nil {
			n.Author, n.AuthorID, n.Avatar = jStr(u, "nickname"), jStr(u, "user_id"), jStr(u, "avatar")
		}
		for _, t := range jSlice(nc, "tag_list") {
			if tm, ok := t.(map[string]interface{}); ok {
				if name := jStr(tm, "name"); name != "" && jStr(tm, "type") == "topic" {
					n.Tags = append(n.Tags, name)
				}
			}
		}
		for _, img := range jSlice(nc, "image_list") {
			if imgm, ok := img.(map[string]interface{}); ok {
				url := jStr(imgm, "url_default")
				if url == "" {
					url = xhsPickSceneURL(imgm, "WB_DFT")
				}
				if url != "" {
					n.Images = append(n.Images, xhsImage{URL: url, Width: jInt(imgm, "width"), Height: jInt(imgm, "height")})
				}
			}
		}
		if len(n.Images) > 0 {
			n.CoverURL = n.Images[0].URL
		}
		if n.Type == "video" {
			n.VideoURL, n.VideoW, n.VideoH, n.VideoSize, n.VideoDurationSec = xhsPickVideo(jMap(nc, "video"))
		}
		out = append(out, n)
	}
	return out
}

// xhsPickSceneURL 从 image_list[].info_list 里按 image_scene 取 url (WB_DFT=原图, WB_PRV=预览)。
func xhsPickSceneURL(imgm map[string]interface{}, scene string) string {
	for _, i := range jSlice(imgm, "info_list") {
		if info, ok := i.(map[string]interface{}); ok && jStr(info, "image_scene") == scene {
			return jStr(info, "url")
		}
	}
	return ""
}

// xhsPickVideo 从 note_card.video.media.stream 选最佳视频流：优先 h264(兼容性最好),
// 同编码内取 size 最大(最高清)；拿不到 h264 退回 h265。时长取 media.video.duration(秒)。
func xhsPickVideo(video map[string]interface{}) (url string, w, h int, size, durSec float64) {
	media := jMap(video, "media")
	stream := jMap(media, "stream")
	durSec = jFloat(jMap(media, "video"), "duration")
	for _, codec := range []string{"h264", "h265"} {
		var best map[string]interface{}
		var bestSize float64
		for _, s := range jSlice(stream, codec) {
			sm, ok := s.(map[string]interface{})
			if !ok || jStr(sm, "master_url") == "" {
				continue
			}
			if sz := jFloat(sm, "size"); best == nil || sz > bestSize {
				best, bestSize = sm, sz
			}
		}
		if best != nil {
			return jStr(best, "master_url"), jInt(best, "width"), jInt(best, "height"), jFloat(best, "size"), durSec
		}
	}
	return "", 0, 0, 0, durSec
}

func xhsAtoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// xhsTopicRe 匹配小红书 desc 里的内联话题标签 `#名字[话题]#`（脏 tag soup）；
// xhsMentionRe 匹配 `@某人` 提及。两者都是 desc 尾部装饰, 干净标签走 tag_list(Topics),
// 正文里这些去掉——否则纯标签/提及的笔记会把 "@生活薯 @VLOG薯" 当描述。
var (
	xhsTopicRe   = regexp.MustCompile(`#[^#]+\[话题\]#`)
	xhsMentionRe = regexp.MustCompile(`@[^\s@#]+`)
	xhsHSpaceRe  = regexp.MustCompile(`[^\S\n]{2,}`) // 2+ 连续的非换行空白
)

// xhsFirstLine 取正文第一行当标题(小红书网页对无 title 的笔记就是这么显示的)。截 40 rune。
func xhsFirstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// xhsTopicMarkRe 抓 `#名字[话题]#`, 取出名字(不含 # 与 [)。
var xhsTopicMarkRe = regexp.MustCompile(`#([^#\[]+)\[话题\]#`)

// xhsDisplayDesc 生成正文与描述文本：把 `#名字[话题]#` 规整成 `#名字`(保留话题,
// 只去掉难看的 `[话题]` 标记), 正文/换行/@提及原样保留 —— 展示完整内容含标签。
func xhsDisplayDesc(desc string) string {
	return strings.TrimSpace(xhsTopicMarkRe.ReplaceAllString(desc, "#$1"))
}

// cleanXhsDesc 去掉 desc 里的 `#xxx[话题]#` 内联标签与 `@提及`, 留干净正文；
// 折叠删除后留下的多余水平空白, 但保留换行。**仅用于无显式标题时派生标题的首行**,
// 不用于正文展示(正文用 xhsDisplayDesc 保留标签)。
func cleanXhsDesc(desc string) string {
	s := xhsTopicRe.ReplaceAllString(desc, "")
	s = xhsMentionRe.ReplaceAllString(s, "")
	s = xhsHSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// buildXhsHTML 把图文笔记拼成 article 正文：正文 <p>(换行转 <br>) + 每张图 <img>。
// **不放 <h1> 标题** —— 标题走 MediaInfo.Title, 正文里不重复。
// 外壳保存文章时会把 <img src> 的远程图下载到本地并重写为本地地址。
func buildXhsHTML(body string, images []xhsImage) string {
	var b strings.Builder
	b.WriteString("<article>")
	if body != "" {
		b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(body), "\n", "<br/>") + "</p>")
	}
	for _, img := range images {
		b.WriteString(`<img src="` + html.EscapeString(img.URL) + `"/>`)
	}
	b.WriteString("</article>")
	return b.String()
}

// ---- 合并 + 发射 ------------------------------------------------------

func (p *XiaohongshuPlugin) handleFeed(body []byte) {
	for _, n := range parseXhsFeed(body) {
		p.emitNote(n)
	}
}

// parseXhsComments: {data:{comments:[{user_info,content,like_count,create_time,
// ip_location,sub_comments,pictures,note_id},...]}} —— 原样保留 raw 对象, 使用方按需取。
func parseXhsComments(body []byte) []map[string]interface{} {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	raw := jSlice(jMap(root, "data"), "comments")
	out := make([]map[string]interface{}, 0, len(raw))
	for _, c := range raw {
		if m, ok := c.(map[string]interface{}); ok {
			out = append(out, m)
		}
	}
	return out
}

// normalizeXhsComments 把小红书评论对象映射成各平台通用的评论字段
// (nickname/headUrl/content/createtime(秒)/likeCount/replyCount/commentId),
// 使用方不必知道各平台的字段差异。
func normalizeXhsComments(raw []map[string]interface{}) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(raw))
	for _, c := range raw {
		nc := map[string]interface{}{"content": jStr(c, "content")}
		if ui := jMap(c, "user_info"); ui != nil {
			nc["nickname"] = jStr(ui, "nickname")
			nc["headUrl"] = jStr(ui, "image")
		}
		if id := jStr(c, "id"); id != "" {
			nc["commentId"] = id
		}
		if ct := jFloat(c, "create_time"); ct > 0 {
			nc["createtime"] = int64(ct) / 1000 // 小红书是毫秒, 统一转成秒
		}
		if lc := xhsAtoi(jStr(c, "like_count")); lc > 0 {
			nc["likeCount"] = lc
		}
		if rc := xhsAtoi(jStr(c, "sub_comment_count")); rc > 0 {
			nc["replyCount"] = rc
		} else if subs := jSlice(c, "sub_comments"); len(subs) > 0 {
			nc["replyCount"] = len(subs)
		}
		out = append(out, nc)
	}
	return out
}

// handleComments 把评论缝到同一条笔记 (按 note_id/externalID, 走 EnrichBySession)。
// 与 wx_video 同一机制。
func (p *XiaohongshuPlugin) handleComments(noteID string, body []byte) {
	if p.bridge.EnrichBySession == nil {
		return
	}
	raw := parseXhsComments(body)
	if noteID == "" {
		// 兜底: request 无 note_id 时从首条评论取。
		for _, c := range raw {
			if nid, ok := c["note_id"].(string); ok && nid != "" {
				noteID = nid
				break
			}
		}
	}
	if noteID == "" {
		return
	}
	// Comments 非 nil(空数组=确无评论); 累计数留 nil, 不改 /feed 报出的计数。
	p.bridge.EnrichBySession(noteID, sdk.CommentEnrichment{Comments: normalizeXhsComments(raw)})
}

func (p *XiaohongshuPlugin) emitNote(n xhsNote) {
	// 按 note_id 去重(一条笔记只发一次, 经 MarkMedia 标记)。
	noteSign := sdk.Md5("xhs-note:" + n.NoteID)
	if p.bridge.MediaIsMarked(noteSign) {
		return
	}

	// 正文文本: 保留完整内容 + 话题标签(规整成 #名字)。
	body := xhsDisplayDesc(n.Desc)
	// 标题: note_card.title 优先; 小红书很多笔记 title 为空 → 用正文第一行(去标签/提及后)
	// 当标题(与网页展示一致), 而不是让使用方从正文里截一句。
	title := strings.TrimSpace(n.Title)
	if title == "" {
		title = xhsFirstLine(cleanXhsDesc(n.Desc))
	}
	caption := body
	if caption == "" {
		caption = title // desc 清完为空时用标题占位
	}
	canonical := "https://www.xiaohongshu.com/explore/" + n.NoteID
	// /api/sns/web/v1/feed 是点开一条笔记时取详情的接口, 首页与搜索的推荐流走别的接口
	// (homefeed、search), 不经过这里。所以报出即打开过, 图文与视频笔记都一样。
	const played = true
	other := map[string]string{}
	if n.Location != "" {
		other["location"] = n.Location
	}

	id, err := gonanoid.New()
	if err != nil {
		id = noteSign
	}

	if n.Type == "video" && n.VideoURL != "" {
		res := sdk.MediaInfo{
			Id:             id,
			Url:            n.VideoURL,
			UrlSign:        sdk.Md5(n.VideoURL),
			CoverUrl:       n.CoverURL,
			Size:           n.VideoSize,
			Width:          n.VideoW,
			Height:         n.VideoH,
			Domain:         sdk.GetTopLevelDomain(n.VideoURL),
			Classify:       "video",
			Suffix:         ".mp4",
			Status:         sdk.DownloadStatusReady,
			ContentType:    "video/mp4",
			SourcePlatform: "xiaohongshu",
			Title:          title,
			Description:    caption,
			Author:         n.Author,
			AuthorHandle:   n.AuthorID, // 稳定 handle(xhs user_id)
			AuthorAvatar:   n.Avatar,
			Duration:       n.VideoDurationSec,
			PublishTime:    n.PublishSec,
			ExternalID:     n.NoteID,
			CanonicalURL:   canonical,
			Topics:         n.Tags,
			LikeCount:      n.LikedCount,
			ShareCount:     n.ShareCount,
			FavCount:       n.CollectedCount,
			CommentCount:   n.CommentCount,
			Played:         played,
			OtherData:      other,
		}
		p.bridge.MarkMedia(noteSign)
		p.bridge.Send("newResources", res)
		return
	}

	// 图文笔记 → article：正文 HTML 交 SaveContent，图片由外壳保存时下载。
	res := sdk.MediaInfo{
		Id:             id,
		Url:            canonical,
		UrlSign:        noteSign,
		CoverUrl:       n.CoverURL,
		Domain:         "xiaohongshu.com",
		Classify:       "article",
		Suffix:         ".html",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "text/html",
		SourcePlatform: "xiaohongshu",
		Title:          title,
		Description:    caption,
		Author:         n.Author,
		AuthorHandle:   n.AuthorID, // 稳定 handle(xhs user_id)
		AuthorAvatar:   n.Avatar,
		PublishTime:    n.PublishSec,
		ExternalID:     n.NoteID,
		CanonicalURL:   canonical,
		Topics:         n.Tags,
		LikeCount:      n.LikedCount,
		ShareCount:     n.ShareCount,
		FavCount:       n.CollectedCount,
		CommentCount:   n.CommentCount,
		Played:         played,
		OtherData:      other,
	}
	if p.bridge.SaveContent != nil {
		p.bridge.SaveContent(res.Id, []byte(buildXhsHTML(body, n.Images)))
	}
	p.bridge.MarkMedia(noteSign)
	p.bridge.Send("newResources", res)
}

// wx_article.go —— 微信公众号文章 plugin (Category: Specific).
//
// 职责:
//   - OnResponse: 拦 mp.weixin.qq.com 三类响应
//   - text/html 主文档 (`/s?__biz=...` 文章页) → handleWechatArticle (校验 + 优化 + 注入 fetcher)
//   - /mp/getappmsgext (stats JSON) → 解 stats 重注入到 cache HTML
//   - /mp/appmsg_comment?action=getcomment (评论 JSON) → demux → EnrichBySession 被动兜底
//   - OnRequest: /keep-downloader/wechat?type=3|4 是注入脚本回报端点
//   - type=3: stats 报告 (handleWechatStatsReport)
//   - type=4: 评论报告 (handleWechatArticleCommentReport)
//   - OnRequest: 强制 mp.weixin.qq.com Accept-Encoding: gzip (避免 Brotli 我们不解)
//
// 与 wx_video 互不交叠: 公众号 host (mp.weixin.qq.com) vs 视频号 host 集; /keep-downloader/wechat
// 路径下按 type 分发 (3/4 归本 plugin, 1/2 归 wx_video).
package adapters

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

type WxArticlePlugin struct {
	bridge *sdk.Bridge
}

func init() {
	Register(&WxArticlePlugin{})
}

func (p *WxArticlePlugin) Name() string                 { return "wx_article" }
func (p *WxArticlePlugin) Category() sdk.Category       { return sdk.CategorySpecific }
func (p *WxArticlePlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

// Matches 接公众号文章 host + 注入回报路径 /keep-downloader/wechat (按 type=3|4 路由).
// /keep-downloader/wechat 也会被 wx_video 接 (type=1|2), 两 plugin 按 type 互斥分发.
func (p *WxArticlePlugin) Matches(host, path string) bool {
	if host == "mp.weixin.qq.com" {
		return true
	}
	if strings.Contains(host, "qq.com") && strings.Contains(path, "/keep-downloader/wechat") {
		return true
	}
	return false
}

func (p *WxArticlePlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if strings.Contains(r.Host, "qq.com") && strings.Contains(r.URL.Path, "/keep-downloader/wechat") {
		switch r.URL.Query().Get("type") {
		case "3":
			return p.handleWechatStatsReport(r, ctx)
		case "4":
			return p.handleWechatArticleCommentReport(r, ctx)
		}
		// 非自家 type (1/2 已被 wx_video 处理), 落到 default short-circuit 兜底.
	}

	// Force Gzip for mp.weixin.qq.com to avoid Brotli which we don't handle.
	if strings.Contains(r.Host, "mp.weixin.qq.com") {
		r.Header.Set("Accept-Encoding", "gzip")
	}

	return nil, nil
}

func (p *WxArticlePlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return nil
	}

	host := resp.Request.Host
	Path := resp.Request.URL.Path

	if host == "mp.weixin.qq.com" && strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		var body []byte
		var err error

		// Handle Gzip
		if strings.Contains(resp.Header.Get("Content-Encoding"), "gzip") {
			gzReader, err := gzip.NewReader(resp.Body)
			if err != nil {
				return nil
			}
			body, err = io.ReadAll(gzReader)
			if err != nil {
				return nil
			}
			gzReader.Close()
			// Remove encoding header since we are returning decompressed body
			resp.Header.Del("Content-Encoding")
		} else {
			body, err = io.ReadAll(resp.Body)
			if err != nil {
				return nil
			}
		}

		// Validation: Ensure it looks like a real article (Positive Validation)
		bodyStr := string(body)
		// Standard WeChat articles have 'id="activity-name"' (title) or 'id="js_content"' (body)
		if !strings.Contains(bodyStr, "id=\"activity-name\"") && !strings.Contains(bodyStr, "id=\"js_content\"") {
			// Not an article (likely verification, login, or other redirect page)
			// Restore body for browser
			resp.Body = io.NopCloser(bytes.NewBuffer(body))
			return resp
		}

		resp.Body = io.NopCloser(bytes.NewBuffer(body))
		// Update Content-Length
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))

		// Optimize Content for Offline Viewing
		savedBodyStr := string(body)

		// 1. Fix Lazy Loading Images: Enable 'data-src' as 'src'
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "data-src=\"", "src=\"")

		// 2. Fix Protocol-Relative URLs: Force HTTPS
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "src=\"//", "src=\"https://")
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "href=\"//", "href=\"https://")

		// 3. Disable Scripts: Prevent slow loading/hanging locally
		// Simple regex replacement to comment out script tags to prevent execution
		scriptRegex := regexp.MustCompile(`(?s)<script.*?>.*?</script>`)
		savedBodyStr = scriptRegex.ReplaceAllString(savedBodyStr, "<!-- Script Removed for Offline Viewing -->")

		// 4. Force Visibility: WeChat hides body by default waiting for JS
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "</head>", "<style>body,#js_content{opacity:1!important;visibility:visible!important;}</style></head>")
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "opacity: 0", "opacity: 1")
		savedBodyStr = strings.ReplaceAll(savedBodyStr, "visibility: hidden", "visibility: visible")

		// body = 原始 HTML (含 <script> 全局 var nickname/ct/ip_wording); savedBodyStr = 已删脚本
		// 的离线版。元数据必须从原始 body 抽 (脚本里), 故两者都传。
		newBody := p.handleWechatArticle(resp.Request, []byte(savedBodyStr), body)

		resp.Body = io.NopCloser(bytes.NewBuffer(newBody))
		resp.ContentLength = int64(len(newBody))
		resp.Header.Set("Content-Length", strconv.Itoa(len(newBody)))

		// Remove CSP to allow injected script to run
		resp.Header.Del("Content-Security-Policy")
		resp.Header.Del("Content-Security-Policy-Report-Only")

		return resp
	}

	if host == "mp.weixin.qq.com" && strings.Contains(Path, "/mp/getappmsgext") {
		// Generic Stats Injection: Capture stats JSON and inject a script to render it
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil
		}
		// Restore body for browser
		resp.Body = io.NopCloser(bytes.NewBuffer(body))

		// 1. Identify valid article from Referer
		referer := resp.Request.Header.Get("Referer")
		if referer == "" {
			return resp
		}

		// 2. Calculate ID using robust helper (ignore dynamic params)
		id := p.getWechatId(referer)

		// 3. Get Cached Content
		if p.bridge.GetContent == nil || p.bridge.SaveContent == nil {
			return resp
		}

		contentBytes, ok := p.bridge.GetContent(id)
		if !ok || len(contentBytes) == 0 {
			// Try fallback if primary ID fails? (No, getWechatId is robust)
			return resp
		}

		// 4. Parse Stats to validate (optional, but good for grabbing raw JSON subsection)
		var statsMap map[string]interface{}
		if err := json.Unmarshal(body, &statsMap); err != nil {
			return resp
		}

		appmsgstat, ok := statsMap["appmsgstat"].(map[string]interface{})
		if !ok {
			return resp
		}

		statsJson, err := json.Marshal(appmsgstat)
		if err != nil {
			return resp
		}

		// 5. Inject Generic Script
		// Instead of replacing specific text, we inject a data block and a script to hydration.
		// This handles dynamic IDs more robustly and is "cleaner".
		contentStr := string(contentBytes)

		// Avoid double injection
		if strings.Contains(contentStr, "window.__WECHAT_STATS__") {
			return resp
		}

		injectionScript := fmt.Sprintf(`
<script>
(function() {
	// Injected stats hydrator
	var stats = %s;
	if (!stats) return;

	function set(id, val) {
		var el = document.getElementById(id);
		if (el) { el.innerText = val; el.style.display = 'inline'; }
	}

	// Update Read Count
	set('js_btm_temp_read_num', stats.read_num);
	set('js_temp_bar_read_num', '阅读 ' + stats.read_num); // Fallback text pattern

	// Update Like (Thumb)
	set('js_bar_oldlike_btn', stats.old_like_num > 0 ? stats.old_like_num : '赞');

	// Update Look (Star)
	set('js_bar_like_btn', stats.like_num > 0 ? stats.like_num : '在看');

    // Ensure visibility again just in case
    var content = document.getElementById('js_content');
    if(content) content.style.visibility = 'visible';
})();
</script>
</body>`, string(statsJson))

		contentStr = strings.Replace(contentStr, "</body>", injectionScript, 1)

		// 6. Update Cache
		p.bridge.SaveContent(id, []byte(contentStr))

		return resp
	}

	// 公众号文章评论 被动兜底: WX 文章评论区渲染时会调 mp/appmsg_comment?action=getcomment.
	// 与 OnRequest type=4 主动通道对称, 任一到达就上报. 不动 cache HTML, 只喂 enrichment.
	if host == "mp.weixin.qq.com" && strings.Contains(Path, "/mp/appmsg_comment") &&
		strings.Contains(resp.Request.URL.RawQuery, "action=getcomment") {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil
		}
		resp.Body = io.NopCloser(bytes.NewBuffer(body))

		referer := resp.Request.Header.Get("Referer")
		if referer == "" || p.bridge.EnrichBySession == nil {
			return resp
		}
		id := p.getWechatId(referer)
		enrichment, ok := parseArticleCommentEnrichment(body)
		if ok {
			p.bridge.EnrichBySession(id, enrichment)
		}
		return resp
	}

	return nil
}

// 公众号文章原始 HTML (JS 执行前) 里的结构化元数据。格式取自实际的 mp.weixin 响应:
// var nickname = htmlDecode("公众号名"); var ct = "epoch秒";
// var user_name = "gh_xxx"; ip_wording: { province_name: '北京' ... }(IP 属地在对象内)。
// og:image 走已有的 <meta property=...> 风格。全部 best-effort, 匹配不到留零值。
var (
	wxNicknameRe   = regexp.MustCompile(`var nickname\s*=\s*(?:htmlDecode\()?["']([^"']*)["']`)
	wxUserNameRe   = regexp.MustCompile(`var user_name\s*=\s*"([^"]*)"`)
	wxCtRe         = regexp.MustCompile(`var ct\s*=\s*"(\d+)"`)
	wxIpProvinceRe = regexp.MustCompile(`ip_wording:\s*\{[\s\S]{0,200}?province_name:\s*'([^']*)'`)
	wxOgImageRe    = regexp.MustCompile(`property="og:image" content="([^"]*)"`)
)

// parseWxArticleMeta 从原始文章 HTML 抽公众号名 / 稳定 handle / IP 属地 / 发布时间 / 封面。
// 适配器解析的是代理阶段的原始响应, 这些 JS 全局 / 对象都还在。
func parseWxArticleMeta(body []byte) (nickname, userName, province, cover string, publishTime int64) {
	s := string(body)
	if m := wxNicknameRe.FindStringSubmatch(s); len(m) > 1 {
		nickname = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := wxUserNameRe.FindStringSubmatch(s); len(m) > 1 {
		userName = strings.TrimSpace(m[1])
	}
	if m := wxIpProvinceRe.FindStringSubmatch(s); len(m) > 1 {
		province = strings.TrimSpace(m[1])
	}
	if m := wxOgImageRe.FindStringSubmatch(s); len(m) > 1 {
		cover = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := wxCtRe.FindStringSubmatch(s); len(m) > 1 {
		if ts, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			publishTime = ts
		}
	}
	return
}

// body = 离线优化版 (已删脚本, 用于 SaveContent / 返回给浏览器); rawBody = 原始 HTML
// (含 <script> 全局, 用于抽结构化元数据 —— 公众号名/时间/地点都在脚本里)。
func (p *WxArticlePlugin) handleWechatArticle(req *http.Request, body []byte, rawBody []byte) []byte {
	rawUrl := req.URL.String()
	urlSign := sdk.Md5(rawUrl)
	if p.bridge.MediaIsMarked(urlSign) {
		return body
	}

	// Double check user settings for "doc" or "all"
	isAll, _ := p.bridge.GetResType("all")
	isDoc, _ := p.bridge.GetResType("doc")
	if !isDoc && !isAll {
		return body
	}

	title := "Unknown Article"
	// Try to find title in meta tag
	// <meta property="og:title" content="Title here" />
	metaRegex := regexp.MustCompile(`property="og:title" content="(.*?)"`)
	matches := metaRegex.FindSubmatch(body)
	if len(matches) > 1 {
		title = string(matches[1])
	} else {
		// Fallback to title tag
		titleRegex := regexp.MustCompile(`<title>(.*?)</title>`)
		matchesTitle := titleRegex.FindSubmatch(body)
		if len(matchesTitle) > 1 {
			title = string(matchesTitle[1])
		}
	}

	// Decode HTML entities in title if necessary (simplified here)
	title = strings.TrimSpace(title)

	// Use robust deterministic ID
	id := p.getWechatId(rawUrl)

	// 结构化元数据 (只在原始 body 的脚本里, 不在正文里): 公众号名 / handle /
	// IP 属地 / 发布时间 / 封面。
	// 互动数字 (阅读/点赞/分享) 不在此 —— 那走 getappmsgext enrichment (见文件头 & applyStats)。
	nickname, userName, province, cover, publishTime := parseWxArticleMeta(rawBody)

	res := sdk.MediaInfo{
		Id:             id,
		Url:            rawUrl,
		UrlSign:        urlSign,
		CoverUrl:       cover,
		Size:           float64(len(body)), // Approximate size
		Domain:         "mp.weixin.qq.com",
		Classify:       "article",
		Suffix:         ".html",
		Status:         sdk.DownloadStatusReady,
		SavePath:       "",
		OtherData:      map[string]string{},
		Description:    title,
		ContentType:    "text/html",
		SourcePlatform: "wechat",
		Author:         nickname,    // 公众号名 (MediaInfo.Author 语义 = WX nickname 显示名)
		AuthorHandle:   userName,    // 稳定 handle (gh_xxx)
		PublishTime:    publishTime, // epoch 秒; 0 = 未抓到, 外壳判 >0 才写发布时间
		// ExternalID: 文章用 getWechatId(rawUrl) = md5(__biz|mid|idx|sn), 同一篇文章始终不变.
		// 阅读数与评论经 EnrichBySession 按它关联到同一篇文章.
		// 与视频 wrapper.id 不同源, 用法相同.
		ExternalID: id,
		// 只看 mp.weixin.qq.com 带正文标记的主文档, 它只在打开这篇文章时加载。所以报出即打开过。
		Played: true,
	}
	if province != "" {
		res.OtherData["location"] = province // 发布地点
	}

	if p.bridge.SaveContent != nil {
		p.bridge.SaveContent(res.Id, body)
	}

	p.bridge.MarkMedia(urlSign)
	go func(res sdk.MediaInfo) {
		p.bridge.Send("newResources", res)
	}(res)

	// Inject Client-Side Fetcher Script
	// This script runs in the browser immediately, ensuring a "Natural" request with full cookies/TLS.
	// It then reports the data back to us to be saved permanently.
	//
	// 双通道:
	//   - type=3: 调 mp/getappmsgext 拿 stats (read/like/old_like/share), 上报给代理,
	//     既注入 HTML 又经 EnrichBySession 上报 (read_count/like_count/share_count/fav_count).
	//   - type=4: 调 mp/appmsg_comment?action=getcomment 拿首屏顶级评论 + comment_count,
	//     上报给代理, 经 EnrichBySession 上报 (comment_count + 评论列表).
	//     window.comment_id 是 WX 文章页自带的全局变量; 没有时跳过 (依赖 OnResponse 被动兜底).
	fetcherScript := `
<script>
(function() {
    // 1. Natural Stats Fetch (Client-Side)
    try {
        var u = new URL(location.href);
        var u_stats = new URL("https://mp.weixin.qq.com/mp/getappmsgext");
        u.searchParams.forEach((v, k) => u_stats.searchParams.set(k, v));
        u_stats.searchParams.set("f", "json");

        fetch(u_stats, {
            method: "POST",
            headers: {
                "Content-Type": "application/x-www-form-urlencoded",
                "X-Requested-With": "XMLHttpRequest"
            },
            body: "is_only_read=1&is_temp_url=0&appmsg_type=9"
        })
        .then(r => r.json())
        .then(res => {
            var stats = res.appmsgstat;
            if(!stats) return;

            // 2. Render Locally (Immediate Feedback)
            function set(id, val) {
                var el = document.getElementById(id);
                if (el) { el.innerText = val; el.style.display = 'inline'; }
            }
            set('js_btm_temp_read_num', stats.read_num);
            set('js_temp_bar_read_num', '阅读 ' + stats.read_num);
            set('js_bar_oldlike_btn', stats.old_like_num > 0 ? stats.old_like_num : '赞');
            set('js_bar_like_btn', stats.like_num > 0 ? stats.like_num : '在看');
            set('js_bar_share_btn', stats.share_num > 0 ? stats.share_num : '分享');

            var content = document.getElementById('js_content');
            if(content) content.style.visibility = 'visible';

            var bottomBar = document.getElementById('js_article_bottom_bar');
            if(bottomBar) {
                bottomBar.classList.remove('hide');
                bottomBar.style.display = 'block';
            }

            // 3. Report to Backend (Save to Disk)
            fetch("/keep-downloader/wechat?type=3", {
                method: "POST",
                body: JSON.stringify({ url: location.href, stats: stats })
            }).then(() => console.log("Stats report sent"))
              .catch(e => fetch("/keep-downloader/wechat?type=3&error=" + encodeURIComponent("ReportFailed:" + e.message)));
        })
        .catch(e => {
            console.log("Stats fetch failed", e);
            fetch("/keep-downloader/wechat?type=3&error=" + encodeURIComponent("StatsFetchFailed:" + e.message));
        });
    } catch(e) {}

    // 4. Natural Comments Fetch (Client-Side, 主动通道).
    //    需要的 query: __biz / appmsgid (=mid) / idx / comment_id, 后两个从 WX 全局变量取.
    //    没拿到则 silently skip — OnResponse 被动兜底也会处理 WX 自己 fire 的请求.
    try {
        var u2 = new URL(location.href);
        var biz = u2.searchParams.get("__biz");
        var idx = u2.searchParams.get("idx");
        var mid = u2.searchParams.get("mid");
        var commentId = (typeof comment_id !== "undefined") ? comment_id
                     : (typeof window.comment_id !== "undefined" ? window.comment_id : null);

        if (!biz || !idx || !mid || !commentId) {
            return;
        }

        var u_cmt = new URL("https://mp.weixin.qq.com/mp/appmsg_comment");
        u_cmt.searchParams.set("action", "getcomment");
        u_cmt.searchParams.set("__biz", biz);
        u_cmt.searchParams.set("appmsgid", mid);
        u_cmt.searchParams.set("idx", idx);
        u_cmt.searchParams.set("comment_id", commentId);
        u_cmt.searchParams.set("offset", "0");
        u_cmt.searchParams.set("limit", "20");
        u_cmt.searchParams.set("f", "json");

        fetch(u_cmt, {
            method: "GET",
            headers: { "X-Requested-With": "XMLHttpRequest" },
            credentials: "include"
        })
        .then(r => r.json())
        .then(res => {
            if (!res || (res.base_resp && res.base_resp.ret !== 0)) return;
            fetch("/keep-downloader/wechat?type=4", {
                method: "POST",
                body: JSON.stringify({ url: location.href, comments: res })
            }).then(() => console.log("Comments report sent"))
              .catch(e => fetch("/keep-downloader/wechat?type=4&error=" + encodeURIComponent("CmtReportFailed:" + e.message)));
        })
        .catch(e => {
            console.log("Comments fetch failed", e);
            fetch("/keep-downloader/wechat?type=4&error=" + encodeURIComponent("CmtFetchFailed:" + e.message));
        });
    } catch(e) {}
})();
</script>
</body>`

	currentBodyStr := string(body)
	if !strings.Contains(currentBodyStr, "Natural Stats Fetch") {
		newBodyStr := strings.Replace(currentBodyStr, "</body>", fetcherScript, 1)

		if p.bridge.SaveContent != nil {
			p.bridge.SaveContent(res.Id, []byte(newBodyStr))
		}
		return []byte(newBodyStr)
	}

	return body
}

func (p *WxArticlePlugin) getWechatId(rawUrl string) string {
	u, err := url.Parse(rawUrl)
	if err != nil {
		return sdk.Md5(rawUrl)
	}
	q := u.Query()
	biz := q.Get("__biz")
	mid := q.Get("mid")
	idx := q.Get("idx")
	sn := q.Get("sn")

	if biz == "" || mid == "" || idx == "" || sn == "" {
		hash := sdk.Md5(rawUrl)
		return hash
	}

	// deterministic ID based on core content parameters
	val := fmt.Sprintf("%s|%s|%s|%s", biz, mid, idx, sn)
	hash := sdk.Md5(val)
	return hash
}

func (p *WxArticlePlugin) handleWechatStatsReport(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	// 0. Check for Client Errors
	if clientErr := r.URL.Query().Get("error"); clientErr != "" {
		fmt.Println("DEBUG: Client Report Error:", clientErr)
		return r, buildEmptyResponse(r)
	}

	// 1. Read Report
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return r, buildEmptyResponse(r)
	}

	var report map[string]interface{}
	if err := json.Unmarshal(body, &report); err != nil {
		return r, buildEmptyResponse(r)
	}

	// 2. Extract Data
	rawUrl, _ := report["url"].(string)
	stats, _ := report["stats"].(map[string]interface{})

	if rawUrl == "" || stats == nil {
		return r, buildEmptyResponse(r)
	}

	// 3. Update Cache
	// Calculate ID
	id := p.getWechatId(rawUrl)

	// 3a. 经 EnrichBySession 补到已保存的条目 (与视频 commentInfo 通道对称).
	//     read_num/like_num/old_like_num/share_num → ReadCount/FavCount/LikeCount/ShareCount.
	//     映射约定 (语义近似, 各平台共用同一组字段):
	//       read_num     → ReadCount  (阅读, 文章独有)
	//       old_like_num → LikeCount  (赞, 与视频 likeCount 同义)
	//       like_num     → FavCount   (在看 ≈ 视频 favCount 收藏, 都是 "标记偏好" 累计数)
	//       share_num    → ShareCount (分享 = 视频 forwardCount 转发)
	//     comment_count 不在 getappmsgext 里, 留给 handleWechatArticleCommentReport.
	if p.bridge.EnrichBySession != nil {
		enrichment := sdk.CommentEnrichment{}
		pick := func(key string) *int {
			if v, ok := stats[key].(float64); ok {
				iv := int(v)
				return &iv
			}
			return nil
		}
		enrichment.ReadCount = pick("read_num")
		enrichment.LikeCount = pick("old_like_num")
		enrichment.FavCount = pick("like_num")
		enrichment.ShareCount = pick("share_num")
		if enrichment.ReadCount != nil || enrichment.LikeCount != nil || enrichment.FavCount != nil || enrichment.ShareCount != nil {
			p.bridge.EnrichBySession(id, enrichment)
		}
	}

	if p.bridge.GetContent != nil && p.bridge.SaveContent != nil {
		contentBytes, ok := p.bridge.GetContent(id)
		if ok && len(contentBytes) > 0 {
			contentStr := string(contentBytes)

			// Prepare Injection
			statsJson, _ := json.Marshal(stats)

			// We only inject if not already injected (though update is fine)
			// Use a specialized marker for the final injection
			injectionMarker := "<!-- WECHAT_STATS_INJECTED -->"
			if !strings.Contains(contentStr, injectionMarker) {

				statsScript := fmt.Sprintf(`
<script>
(function() {
	var stats = %s;
	if (!stats) return;
	function set(id, val) {
		var el = document.getElementById(id);
		if (el) { el.innerText = val; el.style.display = 'inline'; }
	}
	set('js_btm_temp_read_num', stats.read_num);
	set('js_temp_bar_read_num', '阅读 ' + stats.read_num);
	set('js_bar_oldlike_btn', stats.old_like_num > 0 ? stats.old_like_num : '赞');
	set('js_bar_like_btn', stats.like_num > 0 ? stats.like_num : '在看');
	set('js_bar_share_btn', stats.share_num > 0 ? stats.share_num : '分享');

    var content = document.getElementById('js_content');
    if(content) content.style.visibility = 'visible';

	var bottomBar = document.getElementById('js_article_bottom_bar');
	if(bottomBar) {
		bottomBar.classList.remove('hide');
		bottomBar.style.display = 'block';
	}
})();
</script>
%s
</body>`, string(statsJson), injectionMarker)

				newContent := strings.Replace(contentStr, "</body>", statsScript, 1)

				p.bridge.SaveContent(id, []byte(newContent))
			}
		}
	}

	return r, buildEmptyResponse(r)
}

// handleWechatArticleCommentReport 是注入脚本主动通道 (type=4) 的接收端.
// 文章注入的 fetcher 把 mp/appmsg_comment 响应包成 {url, comments: <raw>} POST 上来.
// 与 OnResponse 中的 mp/appmsg_comment 被动兜底分支并行 — 任一到达即喂 EnrichBySession.
func (p *WxArticlePlugin) handleWechatArticleCommentReport(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if clientErr := r.URL.Query().Get("error"); clientErr != "" {
		fmt.Println("DEBUG: Article Comment Report Error:", clientErr)
		return r, buildEmptyResponse(r)
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return r, buildEmptyResponse(r)
	}

	var report map[string]interface{}
	if err := json.Unmarshal(body, &report); err != nil {
		return r, buildEmptyResponse(r)
	}

	rawUrl, _ := report["url"].(string)
	commentsRaw, ok := report["comments"]
	if rawUrl == "" || !ok || p.bridge.EnrichBySession == nil {
		return r, buildEmptyResponse(r)
	}

	commentsBytes, err := json.Marshal(commentsRaw)
	if err != nil {
		return r, buildEmptyResponse(r)
	}

	id := p.getWechatId(rawUrl)
	enrichment, ok := parseArticleCommentEnrichment(commentsBytes)
	if !ok {
		return r, buildEmptyResponse(r)
	}
	p.bridge.EnrichBySession(id, enrichment)

	return r, buildEmptyResponse(r)
}

// parseArticleCommentEnrichment 解析 mp/appmsg_comment?action=getcomment 响应 body.
// 字段约定 (WX 公开通用结构, 不同版本字段名漂移容忍):
//
//	elected_comment_total_cnt  (number)  累计精选评论数
//	elected_comment[]          (array)   首屏精选评论列表
//	  .nick_name / .logo_url / .content / .create_time / .like_num / .content_id / .reply
//
// 返回 (enrichment, true) 当至少拿到 commentCount 或 comments 列表; 否则 false.
// 与视频 commentInfo 通道不同: 文章评论无 share/like/fav 累计 (那批在 stats 通道).
func parseArticleCommentEnrichment(body []byte) (sdk.CommentEnrichment, bool) {
	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		return sdk.CommentEnrichment{}, false
	}

	enrichment := sdk.CommentEnrichment{}
	hasAny := false

	if v, ok := data["elected_comment_total_cnt"].(float64); ok {
		iv := int(v)
		enrichment.CommentCount = &iv
		hasAny = true
	}

	if raw, ok := data["elected_comment"].([]interface{}); ok {
		comments := make([]map[string]interface{}, 0, len(raw))
		for _, item := range raw {
			if m, ok := item.(map[string]interface{}); ok {
				comments = append(comments, m)
			}
		}
		enrichment.Comments = comments
		hasAny = true
	}

	return enrichment, hasAny
}

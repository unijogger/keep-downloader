// wx_video.go —— 微信视频号适配器。
//
// 职责:
//   - OnResponse: 拦 finder.video.qq.com (视频流) / channels.weixin.qq.com (页面壳) /
//     res.wx.qq.com (JS bundle) 三个 host, 注入两段 JS:
//     (1) 媒体与图集 getter 改写 — 渲染时通过 /keep-downloader/wechat?type=1 上报;
//     (2) JSBridge invoke 劫持 IIFE — 评论面板触发评论 endpoint 时, wrap callback 把 response
//     通过 /keep-downloader/wechat?type=2 上报 (见下方 jsBridgeHook 注释).
//   - OnRequest: /keep-downloader/wechat?type=1|2 是注入脚本回报的端点
//   - type=1: 视频或图集渲染或播放 → 报出条目 (handleWechatRequest → handleMedia)
//   - type=2: 评论面板点开触发评论 endpoint → 视频补 + 评论 enrichment (handleWechatCommentRequest → handleWechatComments)
//
// 评论 endpoint 名按 WX 版本漂移 (旧 findergetcommentdetail / 新 pc_findergetcommentlist),
// 同时 response schema 也变 (data.object 在新版被拿掉, externalID 改从 request.req_json.object_id 取).
// 双 schema 兼容细节见 handleWechatComments docstring.
//
// 与 wx_article 互不交叠: 视频号 host 集 (channels.weixin.qq.com / res.wx.qq.com /
// *.video.qq.com) vs 公众号 host (mp.weixin.qq.com); /keep-downloader/wechat 路径下按 type
// 分发 (1/2 归本 plugin, 3/4 归 wx_article).
package adapters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

// isWxCoverURL 判断一个 finder.video.qq.com URL 是否是**封面/缩略图**而非视频流。
// 视频号封面走图片 CDN, URL 带图片格式参数 (wxampicformat= / picformat=)、路径段常是
// /251/20304/; 视频流 (/251/20302/) 绝不带这些参数。把封面误当视频下会得到坏残片
// (见 handleMedia 处注释)。只认图片格式参数这一强特征, 不靠路径段 (段号可能漂移)。
func isWxCoverURL(u string) bool {
	return strings.Contains(u, "wxampicformat=") || strings.Contains(u, "picformat=")
}

var qqMediaRegex = regexp.MustCompile(`get\s*media\(\)\{`)
var wxGalleryGetter = regexp.MustCompile(`get\s+(?:images|feedImages)\(\)\{`)
var wxGalleryPlayerImages = regexp.MustCompile(`\b([\w$]+)\.feed\.feedImages\b`)
var wxVideoPlayerSetup = regexp.MustCompile(`(\b__name:\s*["']VideoPlayer["']\s*,\s*props:\s*\{[^;]{0,700}?\}\s*,\s*emits:\s*\[[^\]]{0,600}\]\s*,\s*setup\s*\(\s*([\w$]+)\s*,\s*\{\s*emit:\s*([\w$]+)\s*\}\s*\)\s*\{)`)

const (
	wxFinderEntryScript = "web/web-finder/res/js/virtual_svg-icons-register.publish"
	wxFinderHomeScript  = "web/web-finder/res/js/FinderHome.publish"
)

func wxFinderPage(host, path string) bool {
	return sdk.OnSite(host, "channels.weixin.qq.com") &&
		(strings.Contains(path, "/web/pages/feed") || strings.Contains(path, "/web/pages/home"))
}

// 注入后的内容与原站 ETag 不对应，也不能在下一次打开频道时复用。
func wxFinderNoStore(resp *http.Response) {
	resp.Header.Set("Cache-Control", "no-store")
	resp.Header.Del("ETag")
	resp.Header.Del("Last-Modified")
}

const wxGalleryReport = `
  if (this.isImage && this.objectDesc.media && this.objectDesc.media.length && !__keepdlReportedGalleries.has(this)) {
    try {
      const body = JSON.stringify(this);
      __keepdlReportedGalleries.add(this);
      fetch("/keep-downloader/wechat?type=1", { method: "POST", body })
        .catch(() => __keepdlReportedGalleries.delete(this));
    } catch (_) {
      __keepdlReportedGalleries.delete(this);
    }
  }
`

// 图集资源的 getter 也会用于预加载。只有 ImagePlayer 激活时才上报用户刚看到的图集。
const wxGalleryViewReport = `
let __keepdlLastViewedGallery;
function __keepdlReportGalleryView(player) {
  const feed = player.feed;
  if (!player.active || document.hidden || !feed?.isImage || !feed.id || feed.id === __keepdlLastViewedGallery) return;
  try {
    const body = JSON.stringify(feed);
    __keepdlLastViewedGallery = feed.id;
    fetch("/keep-downloader/wechat?type=1&viewed=1", { method: "POST", body }).catch(() => {
      if (__keepdlLastViewedGallery === feed.id) __keepdlLastViewedGallery = undefined;
    });
  } catch (_) {}
}
`

// 微信已运行时，播放可能复用旧代理上的连接。视频播放器开始播放时直接回报当前 feed。
const wxVideoViewReport = `
let __keepdlLastPlayedVideo;
async function __keepdlReportVideoPlay(player) {
  let id;
  try {
    const feed = player.feed;
    if (!player.active || document.hidden || !feed?.id || feed.isImage || feed.id === __keepdlLastPlayedVideo) return;
    id = feed.id;
    const body = JSON.stringify(feed);
    __keepdlLastPlayedVideo = id;
    const response = await fetch("/keep-downloader/wechat?type=1&viewed=1", { method: "POST", body });
    if (response.ok) return;
  } catch (_) {}
  if (__keepdlLastPlayedVideo === id) __keepdlLastPlayedVideo = undefined;
}
`

const wxVideoPlayerSetupHook = `${1}
  const __keepdlVideoEmit = ${3};
  ${3} = function(event, ...args) {
    if (event === "playing") __keepdlReportVideoPlay(${2});
    return __keepdlVideoEmit.call(this, event, ...args);
  };
`

// jsBridgeHook 是 type=2 (评论 API 拦截) 的新注入策略, 取代原先的 qqCommentRegex.
//
// 背景: 旧策略用正则替换 `async finderGetCommentDetail(t){return ...}` 函数体, 极度依赖
// WX bundle 的混淆压缩格式. 实测发现, 即便正则匹配成功, WX 视频号 web 端
// 评论入口走的是 `this.post()` → `ze.transfer()` → `IlinkJSBridge.invoke()` / `WeixinJSBridge.invoke()`
// 通过 native bridge 发请求, **不走 HTTPS**, MITM 看不到. 注入的 `fetch type=2` 虽然替换
// 进了底层 API client method, 但 webview 真实评论面板调用链路不一定经过该 method.
//
// 新策略: 追加 IIFE 到 bundle 末尾, 劫持 `bridge.invoke('finderH5ExtTransfer', params, callback)`,
// 当 params.url 含 `pc_findergetcommentlist` 时, wrap callback 在拿到响应后 `fetch /keep-downloader/wechat?type=2`
// 上报. 比正则替换鲁棒:
//   - 不依赖 bundle 内函数名 / 格式 / chunk 路径 (mangling 也不怕);
//   - JSBridge 接口是 PC 微信 webview ↔ native 唯一稳定通讯入口, 几乎不变;
//   - 只追加, 不替换内部代码, WX bundle 内部业务逻辑 0 影响.
//
// URL 关键字历史 (会继续漂):
//
//	旧 PC 微信发 `findergetcommentdetail` (单条详情 endpoint, 返回包含 commentInfo + feed wrapper).
//	新版 (~2026-05) 全量加 `pc_` 前缀并把单条详情拆为列表 + 异步 enrich:
//	  - pc_findergetcommentlist          首屏评论列表 (本 hook 接的就是这个)
//	  - pc_finderasyncgetcommentinfo     异步 enrich (累计数等, 暂未接)
//	  - pc_findergetbulletcomment        弹幕评论 (暂未接)
//	切到 pc_ 之后旧匹配 0 命中 (实证: <诊断目录>/invoke_trace.jsonl).
//	下次 WX 再改名: 1) 看点开评论区后是否还能拿到评论; 2) 看日志里的 `【wx_video/comments】 abort`
//	日志; 3) 看 <诊断目录>/invoke_trace.jsonl 抓新 URL → 改本 hook URL 匹配关键字 + 可能改 handleWechatComments.
//
// 数据格式: callback resp.jsapi_resp.resp_json 是 protobuf 原始 snake_case JSON,
// 在 JS 端做递归 snake→camel 转换后, wrap 成 {errCode, errMsg, data} 结构上报,
// 兼容旧 Go handleWechatComments 的 camelCase 字段访问 (commentInfo / object / etc.).
const jsBridgeHook = `
;(function(){
  if (window.__keepdl_jsbridge_hooked__) return;
  window.__keepdl_jsbridge_hooked__ = true;
  function s2c(o){
    if (Array.isArray(o)) return o.map(s2c);
    if (o !== null && typeof o === 'object') {
      var r = {};
      for (var k in o) {
        if (!Object.prototype.hasOwnProperty.call(o, k)) continue;
        r[k.replace(/_([a-z0-9])/g, function(m,c){return c.toUpperCase();})] = s2c(o[k]);
      }
      return r;
    }
    return o;
  }
  var hooked = new WeakSet();
  var traceSeen = {};
  function reportTrace(bridgeName, method, params){
    try {
      var urlStr = '';
      if (params && typeof params.url === 'string') urlStr = params.url;
      var key = bridgeName + '|' + method + '|' + urlStr.slice(0, 64);
      if (traceSeen[key]) return;
      traceSeen[key] = 1;
      var paramKeys = '';
      try {
        if (params && typeof params === 'object') {
          paramKeys = Object.keys(params).slice(0, 20).join(',');
        }
      } catch(e){}
      fetch('/keep-downloader/wechat?type=invoke_trace', {
        method: 'POST',
        body: JSON.stringify({
          bridge: bridgeName,
          method: String(method),
          url: urlStr,
          paramKeys: paramKeys,
          ts: Date.now()
        })
      }).catch(function(){});
    } catch(e){}
  }
  function hookBridge(bridge, bridgeName){
    if (!bridge || typeof bridge.invoke !== 'function' || hooked.has(bridge)) return;
    hooked.add(bridge);
    var orig = bridge.invoke;
    bridge.invoke = function(method, params, callback){
      try { reportTrace(bridgeName, method, params); } catch(e){}
      try {
        if (method === 'finderH5ExtTransfer' &&
            params && typeof params.url === 'string' &&
            params.url.toLowerCase().indexOf('pc_findergetcommentlist') !== -1) {
          var capturedReqJson = '';
          try {
            if (params && typeof params.req_json === 'string') capturedReqJson = params.req_json;
          } catch(e){}
          var wrappedCallback = function(resp){
            try {
              if (resp && resp.jsapi_resp && resp.jsapi_resp.resp_json) {
                var data = JSON.parse(resp.jsapi_resp.resp_json);
                var camel = s2c(data);
                fetch('/keep-downloader/wechat?type=2', {
                  method: 'POST',
                  body: JSON.stringify({ errCode: 0, errMsg: 'ok', data: camel, reqJson: capturedReqJson })
                }).catch(function(){});
              }
            } catch(e){}
            if (typeof callback === 'function') return callback.apply(this, arguments);
          };
          return orig.call(this, method, params, wrappedCallback);
        }
      } catch(e){}
      return orig.apply(this, arguments);
    };
  }
  function tryHook(){
    try { hookBridge(window.WeixinJSBridge, 'WeixinJSBridge'); } catch(e){}
    try { hookBridge(window.IlinkJSBridge, 'IlinkJSBridge'); } catch(e){}
    try { hookBridge(window.WeixinJSCore, 'WeixinJSCore'); } catch(e){}
    try { hookBridge(window.wx && window.wx._bridge, 'wx._bridge'); } catch(e){}
  }
  tryHook();
  // [诊断] hook 装载完毕的 self-ping. OnRequest 看到这个 URL 就写
  // <诊断目录>/hook_installed.txt 标记 — 用于区分 "hook 没装上" vs "hook 装上但没命中".
  try { fetch('/keep-downloader/wechat?type=hook_ping', { method: 'POST', body: 'installed' }).catch(function(){}); } catch(e){}
  if (typeof document !== 'undefined' && document.addEventListener) {
    document.addEventListener('WeixinJSBridgeReady', tryHook, false);
  }
  var tries = 0;
  var timer = setInterval(function(){
    tryHook();
    if (++tries > 100) clearInterval(timer);
  }, 100);
})();
`

// pickWxExternalID 按优先级从 WX wrapper 顶层提取 feed 稳定主键 (ExternalID).
//
// 优先级 (按实际数据订正):
//   - id            稳定 feed 主键; WX wrapper 顶层确认存在, 字符串或数字两种格式都吃.
//   - objectId      早期 WX 版本字段名; 现 dump 实证 wrapper 顶层不存在, 留作兼容.
//   - objectNonceId 请求级 **nonce**, 每次响应都变 — 不能做主键. 仅最末位 fallback,
//     命中即等于此次 capture 失锚 (去重 / 评论 enrichment 都会失配).
//
// 旧代码曾把 objectNonceId 排在 id 之前, 导致 mediaInfo.ExternalID 被填成 nonce,
// 评论 enrichment 永远关联不到对应的条目.
func pickWxExternalID(obj map[string]interface{}) string {
	if id := wxFeedID(obj); id != "" {
		return id
	}
	if v, ok := obj["objectNonceId"].(string); ok && v != "" {
		return v
	}
	return ""
}

// wxFeedID 取 feed 的稳定主键 (id 或 objectId), 没有时为空; 不取每次都变的 objectNonceId。
func wxFeedID(obj map[string]interface{}) string {
	if v, ok := obj["id"].(string); ok && v != "" {
		return v
	}
	if f, ok := obj["id"].(float64); ok {
		return strconv.FormatInt(int64(f), 10)
	}
	if v, ok := obj["objectId"].(string); ok {
		return v
	}
	return ""
}

// qqInjectionNonce 是 WX JS cache buster. 拼到注入 JS 的 URL: `.js?v=<nonce>`.
//
// 历史: v 曾取程序版本号 (固定字符串). 同一发行版下每次重启 v 不变 →
// WX webview 缓存 `/path/foo.js?v=1.0.1` 的响应不再回源 → MITM 修改的新 injection 永远
// 进不去 (典型: 改了 qqMediaRegex 替换内容, 重新编译后 WX 还在跑旧 JS).
//
// 改成 process 启动时一次性生成的纳秒 + 36 进制串. 重启 = 新 nonce = 新 URL = WX 必须
// 重新拉 JS = MITM 注入生效. 不影响 WX 业务 — 它对 query string 无依赖.
var qqInjectionNonce = strconv.FormatInt(time.Now().UnixNano(), 36)

type WxVideoPlugin struct {
	bridge    *sdk.Bridge
	galleryMu sync.Mutex // 串行处理同一图集并发上报时的检查与标记。
	videoMu   sync.Mutex // 串行写入播放标记和上报视频条目。
}

func init() {
	Register(&WxVideoPlugin{})
}

var wxVideoInfo = sdk.Info{
	Name:     "wx_video",
	Title:    sdk.Text{ZH: "微信视频号", EN: "WeChat Channels"},
	Desc:     sdk.Text{ZH: "视频与图集", EN: "Videos and image posts"},
	Platform: "wechat",
	Source:   sdk.Text{ZH: "微信", EN: "WeChat"},
	Examples: []string{
		"https://channels.weixin.qq.com/web/pages/feed",
		"https://finder.video.qq.com/251/20302/stodownload",
		"https://res.wx.qq.com/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publish.js",
	},
	Sites:      []string{"weixin.qq.com"},
	MediaSites: []string{"channels.weixin.qq.com", "video.qq.com"},
}

func (*WxVideoPlugin) Info() sdk.Info { return wxVideoInfo }

func (p *WxVideoPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

// Matches 接微信视频号生态 host + 注入回报路径 /keep-downloader/wechat (按 type=1|2 路由).
// /keep-downloader/wechat 也会被 wx_article 接 (type=3|4), 两 plugin 按 type 互斥分发.
func (p *WxVideoPlugin) Matches(host, path string) bool {
	if sdk.OnSite(host, "qq.com") && strings.Contains(path, "/keep-downloader/wechat") {
		return true
	}
	if strings.HasSuffix(host, ".video.qq.com") {
		return true
	}
	if host == "channels.weixin.qq.com" || strings.HasSuffix(host, ".channels.weixin.qq.com") {
		return true
	}
	if host == "res.wx.qq.com" {
		return true
	}
	return false
}

func (p *WxVideoPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	path := r.URL.Path
	if wxFinderPage(r.Host, path) || sdk.OnSite(r.Host, "res.wx.qq.com") &&
		(strings.Contains(path, wxFinderEntryScript) || strings.Contains(path, wxFinderHomeScript)) {
		r.Header.Set("Cache-Control", "no-cache")
		r.Header.Del("If-None-Match")
		r.Header.Del("If-Modified-Since")
	}
	if sdk.OnSite(r.Host, "qq.com") && strings.Contains(r.URL.Path, "/keep-downloader/wechat") {
		switch r.URL.Query().Get("type") {
		case "1":
			return p.handleWechatRequest(r, ctx)
		case "2":
			return p.handleWechatCommentRequest(r, ctx)
		case "hook_ping":
			// [诊断] JSBridge hook 装载自检. 文件存在 = hook 真在 webview 内执行了;
			// 文件不存在 = hook 根本没装上 (webview cache 旧 .js / IIFE 没跑 / etc).
			if home, derr := sdk.DiagDir(); derr == nil {
				_ = os.WriteFile(filepath.Join(home, "hook_installed.txt"),
					[]byte(time.Now().Format(time.RFC3339Nano)+"\n"), 0640)
			}
			return r, buildEmptyResponse(r)
		case "invoke_trace":
			// [诊断] hook 抓到的全部 bridge.invoke(method, params) 调用 (按 bridge|method|url 前缀去重).
			// 追加到 <诊断目录>/invoke_trace.jsonl, 用来判断 WX 新版评论 API 用什么 method / URL 模式.
			if body, err := io.ReadAll(r.Body); err == nil {
				if home, derr := sdk.DiagDir(); derr == nil {
					path := filepath.Join(home, "invoke_trace.jsonl")
					if f, ferr := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0640); ferr == nil {
						_, _ = f.Write(body)
						_, _ = f.Write([]byte("\n"))
						_ = f.Close()
					}
				}
			}
			return r, buildEmptyResponse(r)
		}
		// 非自家 type (3/4 等), 让 wx_article 接.
	}
	return nil, nil
}

func (p *WxVideoPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return nil
	}

	host := resp.Request.Host
	Path := resp.Request.URL.Path

	classify, _ := p.bridge.TypeSuffix(resp.Header.Get("Content-Type"))
	// 单张图片响应仍不单独报出。图集通过 feed 元数据作为一条条目报出。
	// 返回 resp (非 nil) = 接管, 宿主不再调度后续插件; 不报出即丢弃.
	if classify == "image" {
		return resp
	}
	if classify == "video" && strings.HasSuffix(host, "finder.video.qq.com") {
		if strings.Contains(resp.Request.Header.Get("Origin"), "mp.weixin.qq.com") {
			return nil
		}

		// 播放到的视频记为看过。
		videoUrl := resp.Request.URL.String()
		safeGo(func() { p.markVideoPlayed(videoUrl) })

		return resp
	}

	if wxFinderPage(host, Path) {
		return p.replaceWxJsContent(resp, ".js\"", ".js?v="+p.v()+"\"")
	}

	if sdk.OnSite(host, "res.wx.qq.com") {
		respTemp := resp
		is := false
		if strings.HasSuffix(respTemp.Request.URL.RequestURI(), ".js?v="+p.v()) {
			respTemp = p.replaceWxJsContent(respTemp, ".js\"", ".js?v="+p.v()+"\"")
			is = true
		}

		if strings.Contains(Path, wxFinderEntryScript) {
			body, err := io.ReadAll(respTemp.Body)
			if err != nil {
				return respTemp
			}
			bodyStr := string(body)

			// [诊断] 命中 virtual_svg JS 时 dump 原文 + 替换前后差值, 用于判断
			// qqMediaRegex / qqCommentRegex 是否真的匹配到了对应 WX 代码. 若 WX 升
			// 级 JS bundle 导致正则失配, 替换前后 body 完全一致 → 注入失效, type=2
			// 不会发出. 落到 <诊断目录>/last_wxfinder.js (原文) + _diag.txt (结论).
			if home, derr := sdk.DiagDir(); derr == nil {
				_ = os.WriteFile(filepath.Join(home, "last_wxfinder.js"), body, 0640)
			}

			// type=1 (播放器读 media getter): 经 dump 实证, this.objectDesc 只含视频内容
			// (description/media/topic), **没有** nickname/username/headUrl/createtime/
			// objectId/shareUrl 等作者与 feed 标识字段 — 它们在父级 `this`. 所以改发 `this`,
			// Go 端 handleMedia 双层感知, inner (objectDesc) 读内容, wrapper (this) 读作者.
			newBody := qqMediaRegex.
				ReplaceAllString(bodyStr, `
							get media(){
								if(this.objectDesc){
									fetch("/keep-downloader/wechat?type=1", {
									  method: "POST",
									  body: JSON.stringify(this),
									});
								};

			`)
			mediaMatched := newBody != bodyStr
			galleryBody := wxGalleryGetter.ReplaceAllStringFunc(newBody, func(getter string) string {
				return getter + wxGalleryReport
			})
			galleryMatched := galleryBody != newBody
			if galleryMatched {
				newBody = "const __keepdlReportedGalleries = new WeakSet();\n" + galleryBody
			}

			// type=2: 追加 JSBridge.invoke 劫持 IIFE 到 bundle 末尾 (取代旧 qqCommentRegex 正则替换).
			// 见 jsBridgeHook 注释. 纯追加, 不替换内部 finderGetCommentDetail 函数体.
			newBody = newBody + "\n" + jsBridgeHook

			if home, derr := sdk.DiagDir(); derr == nil {
				diag := fmt.Sprintf("ts=%s\npath=%s\nbody_len=%d\nqqMediaRegex_matched=%v\nwxGalleryGetter_matched=%v\njsBridgeHook_appended=true\n",
					time.Now().Format(time.RFC3339), Path, len(bodyStr), mediaMatched, galleryMatched)
				_ = os.WriteFile(filepath.Join(home, "last_wxfinder_diag.txt"), []byte(diag), 0640)
			}

			newBodyBytes := []byte(newBody)
			respTemp.Body = io.NopCloser(bytes.NewBuffer(newBodyBytes))
			respTemp.ContentLength = int64(len(newBodyBytes))
			respTemp.Header.Set("Content-Length", fmt.Sprintf("%d", len(newBodyBytes)))
			wxFinderNoStore(respTemp)
			return respTemp
		}
		if strings.Contains(Path, wxFinderHomeScript) {
			return p.injectFinderHomeView(respTemp)
		}
		if is {
			return respTemp
		}
	}

	return nil
}

// 播放地址和元数据地址可能带不同的令牌，用 encfilekey 认同一个视频。
// 标记由宿主管理，清空可下载列表时与普通视频标记一起清掉。
func wxVideoPlaybackMark(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	if key := u.Query().Get("encfilekey"); key != "" {
		return "wx-video-played:key:" + sdk.Md5(key)
	}
	return "wx-video-played:url:" + sdk.Md5(rawURL)
}

func (p *WxVideoPlugin) markVideoPlayed(rawURL string) {
	p.videoMu.Lock()
	defer p.videoMu.Unlock()
	if mark := wxVideoPlaybackMark(rawURL); mark != "" {
		p.bridge.MarkMedia(mark)
	}
	p.bridge.MarkPlayed(rawURL)
}

func (p *WxVideoPlugin) handleWechatRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return r, buildEmptyResponse(r)
	}

	viewed := r.URL.Query().Get("viewed") == "1"
	safeGo(func() { p.handleMedia(body, viewed) })

	return r, buildEmptyResponse(r)
}

// handleWechatCommentRequest 是 finderGetCommentDetail 注入的 POST 端点 (type=2).
// 与 handleWechatRequest 平行: 拿到 res.data 整包后异步 demux.
func (p *WxVideoPlugin) handleWechatCommentRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return r, buildEmptyResponse(r)
	}

	log.Printf("【wx_video/comments】 type=2 hit, body=%dB", len(body))

	// [诊断] type=2 入口命中标记. 注入 JS 在 webview 里执行后会 fetch 到这里,
	// 文件存在且时间戳新 = 注入彻底成功; 文件停留在旧时间 = 注入失败或评论面板未点开.
	if home, derr := sdk.DiagDir(); derr == nil {
		_ = os.WriteFile(filepath.Join(home, "last_wxfinder_type2_hit.txt"),
			[]byte(time.Now().Format(time.RFC3339Nano)+"\n"), 0640)
	}

	safeGo(func() { p.handleWechatComments(body) })

	return r, buildEmptyResponse(r)
}

// handleWechatComments 处理评论列表 endpoint 响应整包 (res).
//
// 数据布局 (按 WX 版本分两 schema, 都要兼容):
//
// 旧 schema —— findergetcommentdetail (~2026-05-22 之前):
//
//	res.data.commentInfo[]           首屏评论列表
//	res.data.object                  feed wrapper, .id = ExternalID;
//	                                 .commentCount/likeCount/forwardCount/favCount;
//	                                 .objectDesc.media[] 喂 handleMedia 兜底
//
// 新 schema —— pc_findergetcommentlist (~2026-05-22 起):
//
//	res.data.commentInfo[]           首屏评论列表 (字段不变)
//	res.data.object                  不再返回
//	res.reqJson                      hook 把请求 payload 字符串带回来 (snake_case),
//	                                 .object_id = ExternalID (单调主键, 不取 object_nonce_id)
//
// 新 schema 没 feed wrapper, 也没累计数 + 视频兜底 —— 这两块旧版本被拆到了
// pc_finderasyncgetcommentinfo / pc_finderbatchgetobjectasyncloadinfo, 暂未接.
// 评论列表 + ExternalID 已够 EnrichBySession 关联到对应条目.
//
// 评论 enrichment: commentInfo[] + 累计数 (旧 schema 有) → sdk.CommentEnrichment →
// Bridge.EnrichBySession (外壳按 externalID 找到对应条目).
func (p *WxVideoPlugin) handleWechatComments(body []byte) {
	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		log.Printf("【wx_video/comments】 json.Unmarshal failed: %v (body=%dB)", err, len(body))
		return
	}

	// Debug: 保留 dump (<诊断目录>/last_commentres.json). 后续若 WX 改 schema, 拿来对照.
	if home, err := sdk.DiagDir(); err == nil {
		if b, err := json.MarshalIndent(data, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(home, "last_commentres.json"), b, 0640)
		}
		// [诊断] 新版 pc_findergetcommentlist 响应里 data.object 不再存在, externalID 必须改从
		// request payload (params.req_json) 取. dump req_json 解析后的对象 → 看实际 key 名
		// (feedId / objectId / id / ?) 之后才能正式改 handleWechatComments.
		if reqJsonStr, ok := data["reqJson"].(string); ok && reqJsonStr != "" {
			var reqPayload map[string]interface{}
			if err := json.Unmarshal([]byte(reqJsonStr), &reqPayload); err == nil {
				if b, err := json.MarshalIndent(reqPayload, "", "  "); err == nil {
					_ = os.WriteFile(filepath.Join(home, "last_commentreq.json"), b, 0640)
				}
			}
		}
	}

	inner, _ := data["data"].(map[string]interface{})
	if inner == nil {
		log.Printf("【wx_video/comments】 abort: data.data 缺失 (response 顶层结构异常)")
		return
	}
	// obj 可能为 nil: 新 schema (pc_findergetcommentlist) 不再返回 data.object.
	// 后续所有 obj 访问都做 nil-safe; nil map 在 Go 里访问 key 安全返回零值 + false, 不 panic.
	obj, _ := inner["object"].(map[string]interface{})

	// 1. 视频条目兜底通道 (仅旧 schema 跑得到; 新 schema 没 feed wrapper, 也兜不了底).
	if obj != nil {
		if descBytes, err := json.Marshal(obj); err == nil {
			p.handleMedia(descBytes, false)
		}
	}

	// 2. ExternalID: 优先 obj (旧 schema, camelCase), 回退 reqJson.object_id (新 schema, snake_case).
	// 不能直接 pickWxExternalID(reqPayload): reqPayload 是请求 payload 不是 wrapper, 用 snake_case
	// object_id 而非 camelCase id/objectId, 优先级也不同 (req payload 一定有 object_id, 不需要回退).
	externalID := ""
	externalIDSource := ""
	if obj != nil {
		externalID = pickWxExternalID(obj)
		if externalID != "" {
			externalIDSource = "data.object"
		}
	}
	if externalID == "" {
		if reqJsonStr, ok := data["reqJson"].(string); ok && reqJsonStr != "" {
			var reqPayload map[string]interface{}
			if err := json.Unmarshal([]byte(reqJsonStr), &reqPayload); err == nil {
				if v, ok := reqPayload["object_id"].(string); ok && v != "" {
					externalID = v
					externalIDSource = "reqJson.object_id(string)"
				} else if f, ok := reqPayload["object_id"].(float64); ok {
					externalID = strconv.FormatInt(int64(f), 10)
					externalIDSource = "reqJson.object_id(number)"
				}
			} else {
				log.Printf("【wx_video/comments】 reqJson 字符串存在但 Unmarshal 失败: %v", err)
			}
		}
	}
	if externalID == "" {
		log.Printf("【wx_video/comments】 abort: externalID 取不到 (obj=%v, reqJson_present=%v) — WX 是不是又改了 schema?",
			obj != nil, data["reqJson"] != nil)
		return
	}
	enrichment := sdk.CommentEnrichment{}

	// 累计数: 仅旧 schema 拿得到 (obj 上). 优先 monotonicData.countInfo (带 dataVersion 单调),
	// 回退 obj flat 层. 新 schema obj 为 nil → counts 为 nil → pickCount 全返回 nil =
	// 不更新累计数 (CommentEnrichment 里 nil 表示不改). 累计数实时刷新需另接
	// pc_finderasyncgetcommentinfo 通道, 暂不做.
	counts := obj
	if obj != nil {
		if ext, ok := obj["objectExtend"].(map[string]interface{}); ok {
			if mono, ok := ext["monotonicData"].(map[string]interface{}); ok {
				if ci, ok := mono["countInfo"].(map[string]interface{}); ok && ci != nil {
					counts = ci
				}
			}
		}
	}
	pickCount := func(key string) *int {
		if v, ok := counts[key].(float64); ok {
			iv := int(v)
			return &iv
		}
		return nil
	}
	enrichment.CommentCount = pickCount("commentCount")
	enrichment.LikeCount = pickCount("likeCount")
	enrichment.ShareCount = pickCount("forwardCount")
	enrichment.FavCount = pickCount("favCount")

	// 首屏评论列表: commentInfo[]. 空数组 = 视频没有评论;
	// 缺字段 = nil (= 本次响应没拿到, 不覆盖已有的评论).
	commentsPresent := false
	if raw, ok := inner["commentInfo"].([]interface{}); ok {
		commentsPresent = true
		comments := make([]map[string]interface{}, 0, len(raw))
		for _, item := range raw {
			if m, ok := item.(map[string]interface{}); ok {
				comments = append(comments, m)
			}
		}
		enrichment.Comments = comments
	}

	log.Printf("【wx_video/comments】 enrich externalID=%s source=%s comments_present=%v comments=%d counts=[c=%v l=%v s=%v f=%v]",
		externalID, externalIDSource, commentsPresent, len(enrichment.Comments),
		formatPtrInt(enrichment.CommentCount), formatPtrInt(enrichment.LikeCount),
		formatPtrInt(enrichment.ShareCount), formatPtrInt(enrichment.FavCount))
	p.bridge.EnrichBySession(externalID, enrichment)
}

func formatPtrInt(p *int) string {
	if p == nil {
		return "nil"
	}
	return strconv.Itoa(*p)
}

func (p *WxVideoPlugin) handleMedia(body []byte, viewed bool) {
	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		return
	}

	// 双层兼容: type=1 注入 (改后) 发 `this` (feed wrapper), objectDesc 嵌套在 result.objectDesc.
	// 历史 / type=2 路径喂的是 flat objectDesc (result 本身就是内容层). 两种都要解.
	//   - inner: 视频内容字段 (description / media[] / spec / topic) 永远在这一层
	//   - result (wrapper): 作者 / feed 标识字段 (nickname / username / headUrl /
	//     objectId / shareUrl / createtime) 在这一层 (wrapper layout); flat 时与 inner 同
	inner := result
	isWrapper := false
	if od, ok := result["objectDesc"].(map[string]interface{}); ok && od != nil {
		inner = od
		isWrapper = true
	}

	mediaArr, ok := inner["media"].([]interface{})
	if !ok || len(mediaArr) == 0 {
		return
	}
	// FeedMediaType.image 在 objectDesc 上为 2。单个媒体项的 mediaType 使用另一套枚举。
	if jFloat(inner, "mediaType") == 2 {
		p.captureGallery(result, inner, mediaArr, viewed)
		return
	}

	// 选出真正的视频流媒体项。media[] 通常首项即视频, 但个别视频页 (page 状态异常 / 多媒
	// 体项) 首项 url 会是**封面图**——finder.video.qq.com/251/20304/stodownload?...wxampicformat=...
	// 是图片 CDN 路径 + 图片格式参数, 与视频流 (/251/20302/, 无 picformat 参数) 泾渭分明。
	// 把封面当视频下会得到 ~33KB/0.04s 的坏残片 (无音轨、放不出)。故扫描取首个 url 非封面图的媒体项; 全是封面则跳过——
	// 宁可不采并记原因, 也不落一条放不出的坏视频。
	var firstMedia map[string]interface{}
	var rawUrl string
	for _, m := range mediaArr {
		mm, ok := m.(map[string]interface{})
		if !ok {
			continue
		}
		u, _ := mm["url"].(string)
		if u == "" || isWxCoverURL(u) {
			continue
		}
		firstMedia, rawUrl = mm, u
		break
	}
	if firstMedia == nil {
		var seen []string
		for _, m := range mediaArr {
			if mm, ok := m.(map[string]interface{}); ok {
				if u, _ := mm["url"].(string); u != "" {
					if len(u) > 90 {
						u = u[:90] + "…"
					}
					seen = append(seen, u)
				}
			}
		}
		log.Printf("【wx_video】 media[] 无可下载视频流 url (全是封面图), 跳过采集; urls=%v", seen)
		return
	}

	urlSign := sdk.Md5(rawUrl)
	if !viewed && p.bridge.MediaIsMarked(urlSign) {
		return
	}

	id := sdk.NewID()
	// 同一条视频再次渲染时地址里的签名会变, 按地址去重挡不住, 另给出视频自己的主键。
	contentKey := ""
	if feedID := wxFeedID(result); feedID != "" {
		contentKey = "wx-video:" + feedID
	}

	// 推荐流会预载。报出前检查视频流是否已经经过代理。
	res := sdk.MediaInfo{
		Id:             id,
		Url:            rawUrl,
		UrlSign:        urlSign,
		ContentKey:     contentKey,
		CoverUrl:       "",
		Size:           0,
		Domain:         sdk.GetTopLevelDomain(rawUrl),
		Classify:       "video",
		Suffix:         ".mp4",
		Status:         sdk.DownloadStatusReady,
		SavePath:       "",
		OtherData:      map[string]string{},
		Description:    "",
		ContentType:    "video/mp4",
		SourcePlatform: "wechat",
	}

	// 单个媒体项的类型 9 不能按 MP4 保存。
	if mediaType, ok := firstMedia["mediaType"].(float64); ok && mediaType == 9 {
		return
	}

	isAll, _ := p.bridge.GetResType("all")
	isVideo, _ := p.bridge.GetResType("video")
	if res.Classify == "video" && !isVideo && !isAll {
		return
	}

	if urlToken, ok := firstMedia["urlToken"].(string); ok {
		res.Url += urlToken
	}
	// 页面确认播放时，即使这条视频此前作为预载项报出，也要补上播放标记。
	if viewed {
		p.markVideoPlayed(res.Url)
		if p.bridge.MediaIsMarked(urlSign) {
			return
		}
	}

	switch size := firstMedia["fileSize"].(type) {
	case float64:
		res.Size = size
	case string:
		if value, err := strconv.ParseFloat(size, 64); err == nil {
			res.Size = value
		}
	}

	if coverUrl, ok := firstMedia["coverUrl"].(string); ok {
		res.CoverUrl = coverUrl
	}

	if decodeKey, ok := firstMedia["decodeKey"].(string); ok {
		res.OtherData[wxOtherDecodeKey] = decodeKey
	}

	if desc, ok := inner["description"].(string); ok {
		res.Description = desc
	}

	if spec, ok := firstMedia["spec"].([]interface{}); ok {
		var fileFormats []string
		for _, item := range spec {
			if m, ok := item.(map[string]interface{}); ok {
				if format, ok := m["fileFormat"].(string); ok {
					fileFormats = append(fileFormats, format)
				}
			}
		}
		res.OtherData[wxOtherFileFormats] = strings.Join(fileFormats, "#")
	}

	// ============================================================
	// 双层读 helpers: wrapper (result) 优先, inner (objectDesc) 兜底.
	// wrapper layout 下用户字段在 result; flat 输入 (isWrapper=false) 时 inner==result,
	// 兜底分支也命中同一 map 不重复读 — 因此 flat 形态下不会因为 helper 多查一层而出错.
	// ============================================================
	pickStr := func(key string) string {
		if v, ok := result[key].(string); ok && v != "" {
			return v
		}
		if isWrapper {
			if v, ok := inner[key].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	pickFloat := func(key string) (float64, bool) {
		if v, ok := result[key].(float64); ok {
			return v, true
		}
		if isWrapper {
			if v, ok := inner[key].(float64); ok {
				return v, true
			}
		}
		return 0, false
	}
	pickMap := func(key string) map[string]interface{} {
		if v, ok := result[key].(map[string]interface{}); ok {
			return v
		}
		if isWrapper {
			if v, ok := inner[key].(map[string]interface{}); ok {
				return v
			}
		}
		return nil
	}

	// ============================================================
	// 作者信息: nickname (显示名) / username (稳定 handle) / headUrl (头像 CDN URL).
	// 经实际数据验证: 这三个字段嵌在 wrapper.contact 子对象里, 不在 wrapper
	// 顶层. (早前推测它们在 wrapper 顶层是错的; 实际 WX 把作者信息整合到 contact map.)
	// ============================================================
	var contactMap map[string]interface{}
	if c, ok := result["contact"].(map[string]interface{}); ok {
		contactMap = c
	} else if isWrapper {
		if c, ok := inner["contact"].(map[string]interface{}); ok {
			contactMap = c
		}
	}
	pickFromContact := func(key string) string {
		if contactMap != nil {
			if v, ok := contactMap[key].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	// nickname / username / headUrl: 优先 contact, 兜底 wrapper / inner 顶层
	// (兼容老 WX 版本可能直接放顶层的情况).
	if v := pickFromContact("nickname"); v != "" {
		res.Author = v
	} else if v := pickStr("nickname"); v != "" {
		res.Author = v
	}
	if v := pickFromContact("username"); v != "" {
		res.AuthorHandle = v
	} else if v := pickStr("username"); v != "" {
		res.AuthorHandle = v
	}
	if v := pickFromContact("headUrl"); v != "" {
		res.AuthorAvatar = v
	} else if v := pickStr("headUrl"); v != "" {
		res.AuthorAvatar = v
	} else if v := pickStr("avatar"); v != "" { // fallback
		res.AuthorAvatar = v
	}

	if createTime, ok := pickFloat("createtime"); ok {
		res.PublishTime = int64(createTime)
	}

	// 时长 — 经 dump 实证, WX 用的键是 firstMedia.videoPlayLen (秒整数). duration /
	// videoDuration 是文档里见到的旧名, 这里保留 fallback 兼容老版本.
	if dur, ok := firstMedia["videoPlayLen"].(float64); ok && dur > 0 {
		res.Duration = dur
	} else if dur, ok := firstMedia["duration"].(float64); ok && dur > 0 {
		res.Duration = dur
	} else if dur, ok := firstMedia["videoDuration"].(float64); ok && dur > 0 {
		res.Duration = dur
	}

	// 分辨率 — 来自 firstMedia (objectDesc.media[0])
	if w, ok := firstMedia["width"].(float64); ok {
		res.Width = int(w)
	}
	if h, ok := firstMedia["height"].(float64); ok {
		res.Height = int(h)
	}

	// 平台侧主键 (ExternalID): 去重的最稳锚点. 见 pickWxExternalID 注释.
	// 经 dump 实证, ExternalID 字段均在 wrapper 顶层 (`result`), 与 objectDesc 子层无关.
	res.ExternalID = pickWxExternalID(result)

	// 稳定分享链 (CanonicalURL): WX 自带的 shareUrl, 指向 channels.weixin.qq.com 的
	// 规范 feed 页. 比 CDN 视频流地址长期可用.
	if v := pickStr("shareUrl"); v != "" {
		res.CanonicalURL = v
	} else if v := pickStr("feedShareUrl"); v != "" {
		res.CanonicalURL = v
	}

	// ============================================================
	// topic[] — 作者打的 hashtag. 经 dump 实证, this.objectDesc.topic 在我们这版 WX 上是
	// 空对象 `{}` 不是数组, 即便有 hashtag 也拿不到结构化列表. 保留代码做防御 (其他
	// 版本可能是数组). 实测 hashtag 主要写在 caption 末尾.
	// ============================================================
	var topicArr []interface{}
	if t, ok := inner["topic"].([]interface{}); ok {
		topicArr = t
	} else if isWrapper {
		if t, ok := result["topic"].([]interface{}); ok {
			topicArr = t
		}
	}
	for _, t := range topicArr {
		tm, ok := t.(map[string]interface{})
		if !ok {
			continue
		}
		name, ok := tm["name"].(string)
		if !ok || name == "" {
			continue
		}
		res.Topics = append(res.Topics, name)
	}

	// ============================================================
	// 可选元数据: bgmInfo / 地点 / mentionedFinderInfo.
	// 这些字段不普及 (大量视频不带), 走 OtherData[] map.
	// ============================================================
	extractBGM := func(obj map[string]interface{}) {
		if name, ok := obj["musicName"].(string); ok && name != "" {
			res.OtherData["bgm_music_name"] = name
		}
		if name, ok := obj["name"].(string); ok && name != "" {
			res.OtherData["bgm_music_name"] = name
		}
		if singer, ok := obj["singerName"].(string); ok && singer != "" {
			res.OtherData["bgm_singer_name"] = singer
		}
		if artist, ok := obj["artist"].(string); ok && artist != "" {
			res.OtherData["bgm_singer_name"] = artist
		}
	}
	if bgm := pickMap("bgmInfo"); bgm != nil {
		extractBGM(bgm)
	}
	if music := pickMap("musicInfo"); music != nil {
		extractBGM(music)
	}
	// 经 dump 实证 inner.imgFeedBgmInfo / inner.followPostInfo.musicInfo 也是音乐位
	if bgm, ok := inner["imgFeedBgmInfo"].(map[string]interface{}); ok && bgm != nil {
		extractBGM(bgm)
	}
	if fp, ok := inner["followPostInfo"].(map[string]interface{}); ok && fp != nil {
		if mi, ok := fp["musicInfo"].(map[string]interface{}); ok && mi != nil {
			extractBGM(mi)
		}
	}

	// 地点: 经 dump 实证, inner.posterLocation.city 是发布者所在城市 (形如 "<城市> City").
	// 旧 inner.location.poiName 是发布者打的地点标签 (大部分视频为空). 两个都拿, posterLocation
	// 优先 — 因为它城市级别更靠谱.
	if pl, ok := inner["posterLocation"].(map[string]interface{}); ok && pl != nil {
		if city, ok := pl["city"].(string); ok && city != "" {
			res.OtherData["location"] = city
		}
	}
	if _, already := res.OtherData["location"]; !already {
		if poi, ok := inner["location"].(map[string]interface{}); ok && poi != nil {
			if name, ok := poi["poiName"].(string); ok && name != "" {
				res.OtherData["location"] = name
			} else if city, ok := poi["city"].(string); ok && city != "" {
				res.OtherData["location"] = city
			}
		}
	}

	if m, ok := inner["mentionedUser"].([]interface{}); ok && len(m) > 0 {
		var names []string
		for _, x := range m {
			if obj, ok := x.(map[string]interface{}); ok {
				if n, ok := obj["nickname"].(string); ok && n != "" {
					names = append(names, n)
				}
			}
		}
		if len(names) > 0 {
			res.OtherData["mentioned"] = strings.Join(names, "#")
		}
	}

	// 累计数: 评论通道未拉时 wrapper 层一般也没有, best-effort 兜底.
	// 真值来自 finderGetCommentDetail 路径 (handleWechatComments), 0 表示未知.
	if v, ok := pickFloat("commentCount"); ok && v > 0 {
		res.CommentCount = int(v)
	}
	if v, ok := pickFloat("likeCount"); ok && v > 0 {
		res.LikeCount = int(v)
	}
	if v, ok := pickFloat("forwardCount"); ok && v > 0 {
		res.ShareCount = int(v)
	}
	if v, ok := pickFloat("favCount"); ok && v > 0 {
		res.FavCount = int(v)
	}

	// Debug: 落整包到 <诊断目录>/last_objectdesc.json (无条件覆盖, 每次 capture 重写).
	// 用途: WX objectDesc 嵌套结构未知, dump 之后线下分析字段实际所在层级.
	// 插件模式下 stdout 只用于握手, 走文件比打印可靠. 体积只有几 KB, 放在诊断目录.
	// fix 字段抽取 bug 之后, 这块代码可以删掉 (或加 marker 文件 gate).
	if home, err := sdk.DiagDir(); err == nil {
		if b, err := json.MarshalIndent(result, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(home, "last_objectdesc.json"), b, 0640)
		}
	}
	// 设了 RES_DEBUG_KEYS=true 时也打到标准输出
	if os.Getenv("RES_DEBUG_KEYS") == "true" {
		keys := make([]string, 0, len(result))
		for k := range result {
			keys = append(keys, k)
		}
		fmt.Printf("【Debug/Keys】 objectDesc keys: %v\n", keys)
	}

	// 页面每次读 media 都上报, 同一地址常常几份同时到达, 只报出一次。
	if !claim(p.bridge, urlSign) {
		return
	}
	safeGo(func() {
		p.videoMu.Lock()
		defer p.videoMu.Unlock()
		if mark := wxVideoPlaybackMark(res.Url); mark != "" {
			res.Played = p.bridge.MediaIsMarked(mark)
		}
		p.bridge.Report(res)
	})
}

func (p *WxVideoPlugin) captureGallery(feed, desc map[string]interface{}, media []interface{}, viewed bool) {
	var images []string
	for _, item := range media {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		for _, field := range []string{"url", "fullCoverUrl", "coverUrl", "fullThumbUrl", "thumbUrl"} {
			if src := wxGalleryImageURL(jStr(m, field)); src != "" {
				images = append(images, src)
				break
			}
		}
	}
	if len(images) == 0 {
		return
	}
	canonicalURL := jStr(feed, "shareUrl")
	if canonicalURL == "" {
		canonicalURL = jStr(feed, "feedShareUrl")
	}
	sourceURL := canonicalURL
	if sourceURL == "" {
		sourceURL = images[0]
	}
	externalID := pickWxExternalID(feed)
	identity := externalID
	if identity == "" {
		identity = sourceURL
	}
	sign := sdk.Md5("wx-gallery:" + identity)
	caption := strings.TrimSpace(jStr(desc, "description"))
	var body strings.Builder
	body.WriteString("<article>")
	if caption != "" {
		body.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(caption), "\n", "<br/>") + "</p>")
	}
	for _, src := range images {
		body.WriteString(`<img src="` + html.EscapeString(src) + `"/>`)
	}
	body.WriteString("</article>")
	contact := jMap(feed, "contact")
	res := sdk.MediaInfo{
		Id:             sign,
		Url:            sourceURL,
		UrlSign:        sign,
		CoverUrl:       images[0],
		Domain:         "weixin.qq.com",
		Classify:       "article",
		Suffix:         ".html",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "text/html",
		SourcePlatform: "wechat",
		Description:    caption,
		ExternalID:     externalID,
		CanonicalURL:   canonicalURL,
		Author:         jStr(contact, "nickname"),
		AuthorHandle:   jStr(contact, "username"),
		AuthorAvatar:   jStr(contact, "headUrl"),
		PublishTime:    int64(jFloat(feed, "createtime")),
		OtherData:      map[string]string{"media_kind": "gallery"},
	}
	if caption == "" {
		res.Title = lang.T("微信视频号图集", "WeChat Channels image post")
	}
	if res.Author == "" {
		res.Author = jStr(feed, "nickname")
	}

	p.galleryMu.Lock()
	newGallery := !p.bridge.MediaIsMarked(sign)
	if newGallery || viewed {
		p.bridge.SaveContent(sign, []byte(body.String()))
	}
	if newGallery {
		p.bridge.MarkMedia(sign)
	}
	p.galleryMu.Unlock()
	// 图集的 getter 在推荐流预载时也会被调用, 这时报出的条目不算看过;
	// 只有图片播放器激活时 (galleryViewed) 才是用户真正打开了这个图集。
	if newGallery {
		p.bridge.Report(res)
	}
	if viewed {
		res.Played = true
		p.bridge.ReportViewed(res)
	}
}

// 图集图片会由外壳下载，只接受视频号使用的图片 CDN 地址。
func wxGalleryImageURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host != "wxapp.tc.qq.com" && !strings.HasSuffix(host, ".video.qq.com") && !strings.HasSuffix(host, ".qpic.cn") {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

func (p *WxVideoPlugin) injectFinderHomeView(resp *http.Response) *http.Response {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp
	}
	originalLength := len(body)
	if bytes.Contains(body, []byte(`__name:"ImagePlayer"`)) && wxGalleryPlayerImages.Match(body) {
		modified := wxGalleryPlayerImages.ReplaceAll(body, []byte(`(__keepdlReportGalleryView(${1}), ${0})`))
		body = append([]byte(wxGalleryViewReport), modified...)
	}
	if wxVideoPlayerSetup.Match(body) {
		modified := wxVideoPlayerSetup.ReplaceAll(body, []byte(wxVideoPlayerSetupHook))
		body = append([]byte(wxVideoViewReport), modified...)
	}
	if len(body) != originalLength {
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		wxFinderNoStore(resp)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp
}

func (p *WxVideoPlugin) replaceWxJsContent(resp *http.Response, old, new string) *http.Response {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp
	}
	bodyString := string(body)
	newBodyString := strings.ReplaceAll(bodyString, old, new)
	newBodyBytes := []byte(newBodyString)
	resp.Body = io.NopCloser(bytes.NewBuffer(newBodyBytes))
	resp.ContentLength = int64(len(newBodyBytes))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(newBodyBytes)))
	if newBodyString != bodyString {
		wxFinderNoStore(resp)
	}
	return resp
}

// v 返回当前注入版本号, 拼到 WX JS URL 的 ?v= cache buster.
// 注: 历史上返回 app version (固定); 现改为 process 启动时一次性生成的 nonce, 让
// 每次重启都能强制 WX webview 重拉 JS bundle, MITM 的最新 injection 才生效.
// 详见 qqInjectionNonce 注释.
func (p *WxVideoPlugin) v() string {
	return qqInjectionNonce
}

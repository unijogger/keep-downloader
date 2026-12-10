package app

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 专门适配器读不出文字页面时 (网站改版), 由通用网页兜底; 读得出时只列出一次, 登录、验证与已删除的提示不列出。
func TestFallbackWhenAdapterCannotRead(t *testing.T) {
	signedIn, err := os.ReadFile("../adapters/linkedinprofile/testdata/signed_in.html")
	if err != nil {
		t.Fatal(err)
	}
	// 再改版一次: 姓名不是 h2, 「联系方式」也不是链接。
	redesigned := strings.NewReplacer(`<h2 class="_3c4d _5e6f">`, `<div class="_9z">`, `示例用户</h2>`, `示例用户</div>`,
		`<a href="https://www.linkedin.com/in/example/overlay/contact-info/">联系方式</a>`, `联系方式`).Replace(string(signedIn))
	para := "<p>" + strings.Repeat("这套方案用了三年，中间换过两次存储，留下的经验比代码更值钱。", 5) + "</p>"
	profile := func(headline string) string {
		return `<html><head><title>林晓 | LinkedIn</title></head><body><main><section><div>林晓</div><p>` + headline +
			`，在上海工作十二年，服务过三十多家制造业与互联网公司。</p><p>中国 上海，业余时间写技术博客，也参加社区的志愿活动。</p></section></main></body></html>`
	}
	zhihuData := `<script id="js-initialData" type="text/json">{"initialState":{"entities":{"articles":{"7":{"id":"7","title":"存储方案","content":"<p>正文</p>"}}}}}</script>`

	const none, plugin, generic = "", "plugin", "generic"
	for name, c := range map[string]struct {
		url, page, want, title string
	}{
		"linkedin":            {"https://www.linkedin.com/in/example/", string(signedIn), plugin, "示例用户"},
		"linkedin redesigned": {"https://www.linkedin.com/in/example/", redesigned, generic, "示例用户"},
		"short profile":       {"https://www.linkedin.com/in/linxiao/", profile("注册会计师"), generic, "林晓"},
		"short profile 2":     {"https://www.linkedin.com/in/linxiao/", profile("芯片验证工程师 Design Verification"), generic, "林晓"},
		"linkedin sign-up": {"https://www.linkedin.com/in/example/", `<html><head><title>Sign Up | LinkedIn</title></head><body><main><h1>Join LinkedIn</h1><form><input type="password"></form><p>` +
			strings.Repeat("By clicking Agree and Join, you agree to the User Agreement, Privacy Policy, and Cookie Policy. ", 6) + `</p></main></body></html>`, none, ""},
		"zhihu": {"https://zhuanlan.zhihu.com/p/7", `<html><head><title>存储方案 - 知乎</title></head><body><article>` + para + para + `</article>` + zhihuData + `</body></html>`, plugin, "存储方案"},
		"zhihu redesigned": {"https://zhuanlan.zhihu.com/p/7", `<html><head><title>(3 封私信) 存储方案 - 知乎</title></head><body><article>` + para + para + `</article></body></html>`,
			generic, "存储方案"},
		"wechat": {"https://mp.weixin.qq.com/s/abc", `<html><head><meta property="og:title" content="三年" /></head><body><h1 id="activity-name">三年</h1><div id="js_content">` + para + `</div></body></html>`,
			plugin, "三年"},
		"wechat redesigned": {"https://mp.weixin.qq.com/s/abc", `<html><head><title>三年</title></head><body><div id="new_content" style="visibility: hidden; opacity: 0;">` + para +
			`<p><img data-src="https://mmbiz.qpic.cn/a/640?wx_fmt=png"></p>` + para + `</div></body></html>`, generic, "三年"},
		"wechat verification": {"https://mp.weixin.qq.com/s/abc", `<html><head><title></title></head><body><div><h2>环境异常</h2><p>当前环境异常，完成验证后即可继续访问。</p><a>去验证</a><p>如果多次出现这个提示，请检查网络设置，或者稍后在微信客户端里重新打开这篇文章。</p></div></body></html>`,
			none, ""},
		"wechat deleted": {"https://mp.weixin.qq.com/s/abc", `<html><body><div><p>该内容已被发布者删除</p></div></body></html>`, none, ""},
	} {
		t.Run(name, func(t *testing.T) {
			plugins := append(adapters.All(), newWebpagePlugin(adapters.All()))
			a := newTestApp(t, plugins...)
			sdk.SetDataDir(a.dataDir)
			for _, p := range plugins {
				p.SetBridge(a.bridge(p.Info()))
			}
			var gz bytes.Buffer
			zw := gzip.NewWriter(&gz)
			_, _ = io.WriteString(zw, c.page)
			_ = zw.Close()
			open := func() {
				resp := documentResponse(c.url, "text/html; charset=utf-8", gz.Bytes(), nil)
				resp.Header.Set("Content-Encoding", "gzip")
				out := dispatch(plugins, resp)
				if c.want == plugin {
					return
				}
				// 没有适配器接管: 浏览器收到的一字节不差。
				if b, _ := io.ReadAll(out.Body); !bytes.Equal(b, gz.Bytes()) || out.Header.Get("Content-Encoding") != "gzip" {
					t.Error("response changed")
				}
			}
			open()
			wait := 3 * time.Second
			if c.want == none {
				wait = 300 * time.Millisecond
			}
			for end := time.Now().Add(wait); len(a.store.list()) == 0 && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			open() // 再打开一次也不重复
			time.Sleep(100 * time.Millisecond)
			items := a.store.list()
			if c.want == none {
				if len(items) != 0 {
					t.Fatalf("listed %+v", items[0].Media)
				}
				return
			}
			if len(items) != 1 {
				t.Fatalf("%d items, want 1", len(items))
			}
			m := items[0].Media
			if got := m.OtherData[otherKeyFallback] != ""; got != (c.want == generic) {
				t.Errorf("fallback = %v", got)
			}
			if entryTitle(m) != c.title || m.SourcePlatform == "" || !m.Played {
				t.Errorf("item %+v", m)
			}
			if name == "wechat redesigned" {
				b, _ := a.store.getContent(m.Id)
				if !bytes.Contains(b, []byte("留下的经验比代码更值钱")) || !bytes.Contains(b, []byte(`src="https://mmbiz.qpic.cn/a/640?wx_fmt=png"`)) {
					t.Errorf("page to save: %s", b)
				}
			}
		})
	}
}

// dispatch 按代理的先后把响应交给各适配器, 有一个接管就停。
func dispatch(plugins []sdk.Plugin, resp *http.Response) *http.Response {
	for _, p := range plugins {
		if p.Matches(resp.Request.Host, resp.Request.URL.Path) {
			if out := p.OnResponse(resp, nil); out != nil {
				return out
			}
		}
	}
	return resp
}

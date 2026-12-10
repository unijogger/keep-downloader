package app

import (
	"crypto/tls"
	"log"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// mitmPorts 是要解密的端口。开启代理后, HTTPS (443 端口) 在本机解密, 适配器与通用网页
// 才看得到任意网页的内容; 解密只在本机进行, 内容不离开这台电脑。哪些网站解密由解密规则决定
// (mitm.go), 默认是全部。其它端口上经 CONNECT 建立的连接多半不是网页 (也可能根本不是 TLS),
// 不看规则, 原样转发。
var mitmPorts = map[string]bool{"443": true}

func needsMITM(hostPort string) bool {
	_, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		port = "443" // CONNECT 不带端口时按 HTTPS 的默认端口
	}
	return mitmPorts[port]
}

// targetHostPort 是请求要访问的 host:port, 没写端口时按协议的默认端口。
func targetHostPort(r *http.Request) string {
	host := r.URL.Host
	if host == "" {
		host = r.Host
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	port := "80"
	if r.URL.Scheme == "https" {
		port = "443"
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

// certCache 缓存为各站点签发的证书, 同一站点不重复签发。
type certCache struct {
	mu    sync.Mutex
	certs map[string]*tls.Certificate
}

func (c *certCache) Fetch(host string, gen func() (*tls.Certificate, error)) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cert, ok := c.certs[host]; ok {
		return cert, nil
	}
	cert, err := gen()
	if err != nil {
		return nil, err
	}
	if len(c.certs) > 2000 {
		c.certs = map[string]*tls.Certificate{}
	}
	c.certs[host] = cert
	return cert, nil
}

// proxyHooks 是代理按设置做的判断, 字段为 nil 时按默认处理。
type proxyHooks struct {
	// decrypt 判断 443 端口上的网站 (不含端口) 是否解密, 按解密规则; nil 表示全部解密。
	decrypt func(host string) bool
	// refuse 判断是否拒绝转发这个请求到 hostPort, 用于挡住局域网经代理绕回本程序的请求。
	refuse func(r *http.Request, hostPort string) bool
}

// newProxy 建立代理: 解密 HTTPS, 按适配器的 Matches 把请求与响应交给它们。
// 适配器按列表的先后调用, 专门的适配器在前, 通用网页与其它资源在最后。
// ui 处理直接访问本程序 (而不是经由代理) 的请求, 也就是界面。upstream 返回当前的上游代理。
// hooks 可以不给, 这时解密 443 端口上的所有网站、不拒绝任何请求。
func newProxy(ca *authority, adapters func() []sdk.Plugin, ui http.Handler, upstream func() *url.URL, opts ...proxyHooks) *goproxy.ProxyHttpServer {
	var hooks proxyHooks
	if len(opts) > 0 {
		hooks = opts[0]
	}
	p := goproxy.NewProxyHttpServer()
	p.Logger = discardLogger{}
	p.NonproxyHandler = ui
	p.CertStore = &certCache{certs: map[string]*tls.Certificate{}}

	tlsConfig := goproxy.TLSConfigFromCA(&ca.tlsCert)
	mitm := &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: tlsConfig}
	p.OnRequest().HandleConnectFunc(func(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
		if hooks.refuse != nil && hooks.refuse(ctx.Req, host) {
			return goproxy.RejectConnect, host
		}
		if needsMITM(host) && (hooks.decrypt == nil || hooks.decrypt(stripPort(host))) {
			return mitm, host
		}
		return goproxy.OkConnect, host
	})

	p.Tr = &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return upstream(), nil },
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
	}
	// 不解密的连接: 有上游代理时经由它建立隧道, 否则直连。
	p.ConnectDial = func(network, addr string) (net.Conn, error) {
		if up := upstream(); up != nil {
			return p.NewConnectDialToProxy(up.String())(network, addr)
		}
		return net.DialTimeout(network, addr, 30*time.Second)
	}

	p.OnRequest().DoFunc(func(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
		if hooks.refuse != nil && hooks.refuse(r, targetHostPort(r)) {
			return r, goproxy.NewResponse(r, goproxy.ContentTypeText, http.StatusForbidden, "forbidden")
		}
		host, path := stripPort(r.Host), r.URL.Path
		for _, a := range adapters() {
			if !matches(a, host, path) {
				continue
			}
			var newReq *http.Request
			var resp *http.Response
			protect(a, "OnRequest", func() { newReq, resp = a.OnRequest(r, ctx) })
			if resp != nil {
				return newReq, resp
			}
			if newReq != nil {
				return newReq, nil
			}
		}
		return r, nil
	})
	p.OnResponse().DoFunc(func(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
		if resp == nil || resp.Request == nil {
			return resp
		}
		host, path := stripPort(resp.Request.Host), resp.Request.URL.Path
		for _, a := range adapters() {
			if !matches(a, host, path) {
				continue
			}
			var out *http.Response
			protect(a, "OnResponse", func() { out = a.OnResponse(resp, ctx) })
			if out != nil {
				return out
			}
		}
		return resp
	})
	return p
}

// protect 调用适配器, panic 时记进日志, 当作没有接管。没有它, 一个适配器出错会让整个程序退出,
// 来不及恢复系统代理, 用户就断网了。
func protect(a sdk.Plugin, what string, call func()) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("[%s] %s panic: %v\n%s", a.Info().Name, what, v, debug.Stack())
		}
	}()
	call()
}

func matches(a sdk.Plugin, host, path string) (ok bool) {
	protect(a, "Matches", func() { ok = a.Matches(host, path) })
	return ok
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...interface{}) {}

package app

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// mitmPorts 是要解密的端口。开启代理后, 所有网站的 HTTPS (443 端口) 都在本机解密,
// 适配器与通用网页才看得到任意网页的内容; 解密只在本机进行, 内容不离开这台电脑。
// 其它端口上经 CONNECT 建立的连接多半不是网页 (也可能根本不是 TLS), 原样转发。
var mitmPorts = map[string]bool{"443": true}

func needsMITM(hostPort string) bool {
	_, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		port = "443" // CONNECT 不带端口时按 HTTPS 的默认端口
	}
	return mitmPorts[port]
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

// newProxy 建立代理: 解密 HTTPS, 按适配器的 Matches 把请求与响应交给它们。
// 适配器按列表的先后调用, 专门的适配器在前, 通用网页在最后。
// ui 处理直接访问本程序 (而不是经由代理) 的请求, 也就是界面。upstream 返回当前的上游代理。
func newProxy(ca *authority, adapters func() []sdk.Plugin, ui http.Handler, upstream func() *url.URL) *goproxy.ProxyHttpServer {
	p := goproxy.NewProxyHttpServer()
	p.Logger = discardLogger{}
	p.NonproxyHandler = ui
	p.CertStore = &certCache{certs: map[string]*tls.Certificate{}}

	tlsConfig := goproxy.TLSConfigFromCA(&ca.tlsCert)
	mitm := &goproxy.ConnectAction{Action: goproxy.ConnectMitm, TLSConfig: tlsConfig}
	p.OnRequest().HandleConnectFunc(func(host string, ctx *goproxy.ProxyCtx) (*goproxy.ConnectAction, string) {
		if needsMITM(host) {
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
		host, path := stripPort(r.Host), r.URL.Path
		for _, a := range adapters() {
			if !a.Matches(host, path) {
				continue
			}
			newReq, resp := a.OnRequest(r, ctx)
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
			if !a.Matches(host, path) {
				continue
			}
			if out := a.OnResponse(resp, ctx); out != nil {
				return out
			}
		}
		return resp
	})
	return p
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...interface{}) {}

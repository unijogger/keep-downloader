package app

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"
)

// 监听地址默认是 127.0.0.1, 只有本机能连上。设置里改成 0.0.0.0、:: 或局域网地址后, 局域网里的
// 设备也可以把本程序当代理用, 但界面与 /api/* 仍只对本机开放:
//
//   - 直接访问本端口的请求只回应本机发来的 (uiHandler), 其余返回 403;
//   - 局域网设备经代理访问本程序自己的端口时拒绝 (refuseProxy): 这样的请求由本程序转发,
//     从本机绕回来, 会被当成本机的请求。
//
// 系统代理、单实例检测与 sameEndpoint 用的是本机地址 (Config.localAddr), 监听 0.0.0.0 或 ::
// 时是 127.0.0.1。

// port 是本程序监听的端口。
func (a *App) port() string {
	_, port, _ := net.SplitHostPort(a.addr)
	return port
}

// fromThisMachine 判断请求是否来自本机: 对方是回环地址, 或者对方的地址就是这条连接在本机
// 一端的地址 (本机的程序连本机的局域网地址时就是这样)。
func fromThisMachine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if la, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && la.IP.Equal(ip) {
		return true
	}
	return false
}

// refuseProxy 判断是否拒绝把 r 转发到 hostPort: 只在监听地址不是回环地址时, 拒绝局域网设备
// 经代理访问本程序自己的端口。
func (a *App) refuseProxy(r *http.Request, hostPort string) bool {
	if !a.exposed || r == nil || fromThisMachine(r) {
		return false
	}
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil || port != a.port() {
		return false
	}
	return isThisMachine(host)
}

// isThisMachine 判断 host 是不是本机: localhost、回环地址、0.0.0.0 一类的地址、本机网卡的地址,
// 或者解析出这些地址的域名。
func isThisMachine(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return false
		}
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	local, _ := net.InterfaceAddrs()
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		for _, a := range local {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

// Package pluginrpc 是插件模式: 按宿主的接口协议 (docs/plugin-protocol.md) 提供适配器。
// 宿主的调用转成对适配器的普通调用, 适配器经 Bridge 的调用转成对宿主的远程调用。
package pluginrpc

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/rpc"
	"net/rpc/jsonrpc"
	"strings"
	"time"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// Config 是插件进程的启动参数, 取自宿主设置的环境变量。
type Config struct {
	Token   string    // PROXY_PLUGIN_TOKEN
	Version string    // 本插件包的版本, 经 Bridge.GetVersion 交给适配器
	Stdout  io.Writer // 握手行写到这里
	// ToolDirs 是插件包附带的 yt-dlp、ffmpeg、deno 所在的目录, 按顺序查找。
	ToolDirs []string
	// ConnectTimeout 是等宿主连上两条连接的时限, 0 取 30 秒。
	ConnectTimeout time.Duration
	// OnReady 不为空时, 在握手完成、两条连接都连上之后另起 goroutine 调用一次, 不挡住服务。
	OnReady func()
}

// conn 让 rpc 编解码器从已经读过握手行的缓冲里继续读。
type conn struct {
	net.Conn
	r *bufio.Reader
}

func (c conn) Read(p []byte) (int, error) { return c.r.Read(p) }

// Serve 监听本机随机端口、写出握手行, 接受宿主的 plugin 与 host 两条连接, 然后提供服务,
// 直到 plugin 连接断开。adapters 的 Bridge 在这里设好。
func Serve(cfg Config, adapters []sdk.Plugin) error {
	if cfg.Token == "" {
		return errors.New("PROXY_PLUGIN_TOKEN 未设置: 插件模式由宿主程序启动")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()

	h := newHost()
	for _, a := range adapters {
		a.SetBridge(h.bridge(a.Name(), cfg.Version))
	}
	svc := newPluginService(h, adapters)

	if _, err := fmt.Fprintf(cfg.Stdout, "PROXYPLUGIN %d %s\n", ProtocolVersion, ln.Addr().String()); err != nil {
		return err
	}

	timeout := cfg.ConnectTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	pluginConn, hostConn, err := accept(ln, cfg.Token, timeout)
	if err != nil {
		return err
	}
	_ = ln.Close()

	h.attach(rpc.NewClientWithCodec(jsonrpc.NewClientCodec(hostConn)))
	defer hostConn.Close()
	fetch.Setup(hostEnv(h, cfg.ToolDirs))
	if cfg.OnReady != nil {
		go cfg.OnReady()
	}

	server := rpc.NewServer()
	if err := server.RegisterName("Plugin", svc); err != nil {
		return err
	}
	server.ServeCodec(jsonrpc.NewServerCodec(pluginConn))
	log.Print("plugin connection closed, exiting")
	return nil
}

// hostEnv 是插件模式的下载设定, 每一项用到时经 Host.GetConfig 向宿主取 (键见 plugin-protocol.md)。
// 宿主不认识的键返回 null, 这时按默认值处理: 画质原画, 内置的浏览器标识, 重放全部请求头, 分 4 段。
func hostEnv(h *host, toolDirs []string) fetch.Env {
	return fetch.Env{
		UpstreamProxy: func() string { return h.configString("upstream_proxy") },
		DownloadProxy: func() bool { return h.configBool("download_proxy") },
		FFmpegPath:    func() string { return h.configString("ffmpeg_path") },
		ToolDirs:      toolDirs,
		Quality:       func() int { return h.configInt("quality") },
		UserAgent:     func() string { return h.configString("user_agent") },
		UseHeaders:    func() string { return h.configString("use_headers") },
		Segments:      func() int { return h.configInt("segments") },
		Logf:          log.Printf,
	}
}

// accept 等宿主连上 plugin 与 host 两个角色; 令牌不符或角色不明的连接直接断开。
func accept(ln net.Listener, token string, timeout time.Duration) (pluginConn, hostConn net.Conn, err error) {
	type result struct {
		role string
		c    net.Conn
	}
	got := make(chan result)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
				r := bufio.NewReader(c)
				line, err := r.ReadString('\n')
				_ = c.SetReadDeadline(time.Time{})
				fields := strings.Fields(line)
				if err != nil || len(fields) != 2 || fields[1] != token || (fields[0] != "plugin" && fields[0] != "host") {
					log.Printf("rejected connection from %s", c.RemoteAddr())
					c.Close()
					return
				}
				select {
				case got <- result{fields[0], conn{Conn: c, r: r}}:
				case <-done:
					c.Close()
				}
			}(c)
		}
	}()

	deadline := time.After(timeout)
	for pluginConn == nil || hostConn == nil {
		select {
		case res := <-got:
			switch {
			case res.role == "plugin" && pluginConn == nil:
				pluginConn = res.c
			case res.role == "host" && hostConn == nil:
				hostConn = res.c
			default:
				res.c.Close()
			}
		case <-deadline:
			if pluginConn != nil {
				pluginConn.Close()
			}
			if hostConn != nil {
				hostConn.Close()
			}
			return nil, nil, errors.New("宿主没有在时限内连上")
		}
	}
	return pluginConn, hostConn, nil
}

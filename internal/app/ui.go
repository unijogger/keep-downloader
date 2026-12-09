package app

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

func errNotDownloaded() error {
	return errors.New(lang.T("这个条目还没有下载", "This item hasn't been downloaded yet"))
}

func errFileMoved() error {
	return errors.New(lang.T("文件已经不在原来的位置, 可能被移动或删除了", "The file is no longer where it was saved. It may have been moved or deleted."))
}

//go:embed web
var webFiles embed.FS

// WindowHandler 是应用窗口里的界面与接口。窗口的请求不经过网络, 不做来源检查。
func (a *App) WindowHandler() http.Handler { return a.uiMux() }

// uiHandler 处理经网络直接访问本程序的请求: 界面与它用到的接口, 开发时在浏览器里用。
//
// 只接受以 127.0.0.1、localhost 等本机地址加本程序端口访问的请求, 挡住借域名解析把别的网站
// 指向本机的攻击; 改动类的请求还必须带 X-Keep-Downloader 头, 浏览器不允许别的网站跨域带上它。
// 监听地址不是回环地址时, 只回应本机发来的请求 (见 listen.go)。
func (a *App) uiHandler() http.Handler {
	mux := a.uiMux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.exposed && !fromThisMachine(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !a.localHost(r.Host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-Keep-Downloader") != "1" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if o := r.Header.Get("Origin"); o != "" && !a.localOrigin(o) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		// 截下的图片只给本机看: 经网络来的请求还必须来自回环地址。
		if strings.HasSuffix(r.URL.Path, "/preview") && !loopbackAddr(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// uiMux 是界面页面、样式脚本与接口。
func (a *App) uiMux() *http.ServeMux {
	web, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(web, "index.html")
	if err != nil {
		panic(err)
	}
	// 页面按界面语言标出 lang, 脚本据此在第一次绘制前就换成对应的文字, 不会先闪一下另一种语言。
	const zhTag = `<html lang="zh-CN"`
	if !bytes.Contains(index, []byte(zhTag)) {
		panic("index.html: " + zhTag + " not found")
	}
	indexEn := bytes.Replace(index, []byte(zhTag), []byte(`<html lang="en"`), 1)
	static := http.FileServerFS(web)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' https: http: data:")
		if a.lang() == lang.English {
			_, _ = w.Write(indexEn)
		} else {
			_, _ = w.Write(index)
		}
	})
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"app": "keep-downloader", "version": a.version})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.stateView())
	})
	mux.HandleFunc("GET /api/items", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.store.list())
	})
	mux.HandleFunc("GET /api/events", a.serveEvents)
	mux.HandleFunc("GET /api/cert", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="keep-downloader-ca.crt"`)
		http.ServeFile(w, r, a.ca.certPath)
	})

	mux.HandleFunc("POST /api/capture", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On          bool `json:"on"`
			UseUpstream bool `json:"use_upstream"` // 接管, 并把原来的系统代理设为上游代理
		}
		if !readJSON(w, r, &body) {
			return
		}
		var err error
		if !body.On {
			err = a.sysProxy.disable()
		} else {
			if body.UseUpstream {
				st, rerr := readProxy()
				if rerr != nil {
					writeError(w, http.StatusInternalServerError, rerr)
					return
				}
				if cur := st.endpoint(); cur != "" && !sameEndpoint(cur, a.addr) {
					if err := a.cfg.update(func(c *Config) { c.UpstreamProxy, c.UpstreamEnabled = "http://"+cur, true }); err != nil {
						writeError(w, http.StatusInternalServerError, err)
						return
					}
				}
			}
			err = a.sysProxy.enable(body.UseUpstream)
		}
		if err == nil {
			a.mu.Lock()
			if body.On {
				a.captureSince = time.Now()
			} else {
				a.captureSince = time.Time{}
			}
			a.autoSkip = nil // 用户自己开关过, 启动时没能自动开启的说明不再需要
			a.mu.Unlock()
			// 每次开启代理后再查一次微信的配置: 微信可能重新下发了配置, 上次也可能因文件被占用没改成。
			if body.On {
				go a.checkWeChat()
			}
		}
		var other *OtherProxyError
		switch {
		case errors.As(err, &other):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": other.Error(), "other": other.Endpoint})
			return
		case errors.Is(err, errUnsupported):
			writeError(w, http.StatusNotImplemented, fmt.Errorf(lang.T("没法自动设置系统代理, 请手动把系统的 HTTP 与 HTTPS 代理设为 %s",
				"Couldn't set the system proxy automatically. Set the system HTTP and HTTPS proxy to %s by hand."), a.addr))
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		a.store.publish(event{Type: "state"})
		writeJSON(w, a.stateView())
	})
	// 用户关掉侧栏里修改微信设置的说明。
	mux.HandleFunc("POST /api/wechat-note/dismiss", func(w http.ResponseWriter, r *http.Request) {
		if !readJSON(w, r, &struct{}{}) {
			return
		}
		a.dismissWeChatNote()
		writeJSON(w, a.stateView())
	})
	mux.HandleFunc("POST /api/cert/install", func(w http.ResponseWriter, r *http.Request) {
		note, err := a.installCert()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]string{"note": note})
	})
	mux.HandleFunc("POST /api/cert/check", func(w http.ResponseWriter, r *http.Request) {
		a.refreshTrust()
		writeJSON(w, a.stateView())
	})
	mux.HandleFunc("POST /api/items/save", a.itemAction(func(id string) error { return a.startSave(id) }))
	// save-many 按给出的先后保存多个条目; 已保存或正在保存的跳过。返回开始了几条、跳过了几条,
	// 界面据此给出提示。
	mux.HandleFunc("POST /api/items/save-many", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		started, skipped := 0, 0
		for _, id := range body.IDs {
			e, ok := a.store.get(id)
			if !ok {
				continue
			}
			if e.State == "saved" || e.State == "saving" {
				skipped++
				continue
			}
			if err := a.startSave(id); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			started++
		}
		writeJSON(w, map[string]int{"started": started, "skipped": skipped})
	})
	mux.HandleFunc("GET /api/library", func(w http.ResponseWriter, r *http.Request) {
		dir := a.cfg.get().SaveDir
		items, err := a.library.list(dir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, libraryView{Dir: dir, Items: items})
	})
	mux.HandleFunc("POST /api/library/open", a.itemAction(func(id string) error {
		p, err := a.savedPath(id)
		if err != nil {
			return err
		}
		return openBrowser(p)
	}))
	mux.HandleFunc("POST /api/library/reveal", a.itemAction(func(id string) error {
		p, err := a.savedPath(id)
		if err != nil {
			return err
		}
		return revealPath(p)
	}))
	mux.HandleFunc("POST /api/items/cancel", a.itemAction(func(id string) error { a.cancelSave(id); return nil }))
	mux.HandleFunc("POST /api/items/reveal", a.itemAction(func(id string) error {
		e, ok := a.store.get(id)
		if !ok || e.Path == "" {
			return errNotDownloaded()
		}
		return revealPath(e.Path)
	}))
	mux.HandleFunc("POST /api/items/open", a.itemAction(func(id string) error {
		e, ok := a.store.get(id)
		if !ok || e.Path == "" {
			return errNotDownloaded()
		}
		if _, err := os.Stat(e.Path); err != nil {
			return errFileMoved()
		}
		return openBrowser(e.Path)
	}))
	mux.HandleFunc("POST /api/reveal", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			What string `json:"what"` // cert: 根证书文件; data: 数据目录
		}
		if !readJSON(w, r, &body) {
			return
		}
		var err error
		switch body.What {
		case "cert":
			err = revealPath(a.ca.certPath)
		case "data":
			err = openBrowser(a.dataDir)
		default:
			err = fmt.Errorf("unknown location %q", body.What)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/folder/choose", func(w http.ResponseWriter, r *http.Request) {
		if !readJSON(w, r, &struct{}{}) {
			return
		}
		if a.chooseDir == nil {
			writeError(w, http.StatusNotImplemented, errors.New(lang.T("没有窗口, 请直接填写路径", "There is no window. Enter the path instead.")))
			return
		}
		dir, err := a.chooseDir(a.cfg.get().SaveDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]string{"path": dir})
	})
	mux.HandleFunc("POST /api/items/clear", func(w http.ResponseWriter, r *http.Request) {
		if !readJSON(w, r, &struct{}{}) {
			return
		}
		a.store.clear()
		writeJSON(w, map[string]bool{"ok": true})
	})

	// ---- 「可下载」列表上方的两个开关, 与资源捕获截下的图片 ----

	// 资源捕获只存在内存里, 重启后复位。
	mux.HandleFunc("POST /api/resource-capture", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On bool `json:"on"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		a.resourceCapture.Store(body.On)
		a.store.publish(event{Type: "state"})
		writeJSON(w, a.stateView())
	})
	// 网页宽松存在设置里 (relax_webpage)。
	mux.HandleFunc("POST /api/relax-webpage", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On bool `json:"on"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		if err := a.cfg.update(func(c *Config) { c.RelaxWebpage = body.On }); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		a.store.publish(event{Type: "state"})
		writeJSON(w, a.stateView())
	})
	// 截下的图片, 列表用作缩略图与放大预览。图片来自任意网站, 即使被当作页面打开也不运行其中的脚本。
	mux.HandleFunc("GET /api/items/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		data, ok := a.store.preview(id)
		e, found := a.store.get(id)
		ct := ""
		if ok && found {
			ct = previewType(data, e.Media.ContentType)
		}
		if ct == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("POST /api/folder/open", func(w http.ResponseWriter, r *http.Request) {
		if !readJSON(w, r, &struct{}{}) {
			return
		}
		dir := a.cfg.get().SaveDir
		if err := os.MkdirAll(dir, 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if err := openBrowser(dir); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/settings", a.serveSettings)
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		if !readJSON(w, r, &struct{}{}) {
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		go func() {
			time.Sleep(200 * time.Millisecond)
			a.stop()
		}()
	})

	return mux
}

// localHost 判断 Host 头是不是本机加本程序端口: localhost、回环地址或本程序的本机地址。
// 除 localhost 外都是 IP 地址, 借域名解析把别的网站指向本机时带不上这样的 Host。
func (a *App) localHost(host string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil || port != a.port() {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	own, _, _ := net.SplitHostPort(a.addr)
	return ip != nil && (ip.IsLoopback() || ip.Equal(net.ParseIP(own)))
}

func (a *App) localOrigin(origin string) bool {
	return a.localHost(strings.TrimPrefix(origin, "http://"))
}

// adapterView 是设置里列出的专用插件。界面按 name 显示各语言的名称与说明, title 是没有翻译时的名称。
type adapterView struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

type stateView struct {
	Version   string `json:"version"`
	OS        string `json:"os"`   // darwin、windows、linux, 界面据此照顾各系统的窗口样式
	Lang      string `json:"lang"` // 界面语言: zh、en
	Addr      string `json:"addr"`
	Capturing bool   `json:"capturing"`
	// CaptureSince 是代理开启的时间 (Unix 毫秒), 不知道时为 0。
	CaptureSince int64         `json:"capture_since"`
	ChooseDir    bool          `json:"choose_dir"` // 能弹出选择文件夹窗口
	Trusted      bool          `json:"trusted"`
	CertPath     string        `json:"cert_path"`
	DataDir      string        `json:"data_dir"`
	Settings     Config        `json:"settings"`
	Adapters     []adapterView `json:"adapters"`
	// Listen 是正在监听的地址; 设置里的监听地址或端口改了时, RestartNeeded 为真, 重启后生效。
	Listen        string    `json:"listen"`
	RestartNeeded bool      `json:"restart_needed"`
	AutoSkip      *autoSkip `json:"auto_skip,omitempty"` // 启动时没有自动开启代理的原因
	// WeChatNote 是改了微信的 LiteApp 配置、或没改成时侧栏的说明, 与代理开没开无关。
	WeChatNote *wechatNote `json:"wechat_note,omitempty"`
	// DefaultMITMRules 是解密规则的默认值, 界面的「恢复默认」用它。
	DefaultMITMRules string `json:"default_mitm_rules"`
	Update           *struct {
		Version string `json:"version"`
		Page    string `json:"page"`
	} `json:"update,omitempty"`
	// ResourceCapture 是「资源捕获」开着; 它不在设置里, 重启后复位。
	ResourceCapture bool `json:"resource_capture"`
}

func (a *App) stateView() stateView {
	cfg := a.cfg.get()
	v := stateView{
		Version:   a.version,
		OS:        runtime.GOOS,
		Lang:      a.lang(),
		Addr:      a.addr,
		Capturing: a.sysProxy.capturing(),
		CertPath:  a.ca.certPath,
		DataDir:   a.dataDir,
		Settings:  cfg,
		ChooseDir: a.chooseDir != nil,

		Listen:           a.listen,
		RestartNeeded:    cfg.listenAddr() != a.listen,
		DefaultMITMRules: defaultMITMRules,
	}
	for _, p := range a.adapters {
		if p.Category() == sdk.CategoryGeneric {
			continue // 通用网页与其它资源不是专用插件
		}
		title := p.Name()
		if t, ok := p.(sdk.Titled); ok {
			title = t.Title()
		}
		v.Adapters = append(v.Adapters, adapterView{Name: p.Name(), Title: title})
	}
	v.ResourceCapture = a.resourceCapture.Load()
	a.mu.Lock()
	v.Trusted = a.trusted
	if !v.Capturing {
		v.AutoSkip = a.autoSkip
	}
	v.WeChatNote = a.wechatNote
	if v.Capturing && !a.captureSince.IsZero() {
		v.CaptureSince = a.captureSince.UnixMilli()
	}
	if a.latest != nil {
		v.Update = &struct {
			Version string `json:"version"`
			Page    string `json:"page"`
		}{a.latest.Version, a.latest.Page}
	}
	a.mu.Unlock()
	return v
}

// serveEvents 用 Server-Sent Events 把条目变化推给界面。
func (a *App) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := a.store.subscribe()
	defer a.store.unsubscribe(ch)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.ctx.Done():
			return
		case <-tick.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
		case ev := <-ch:
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		flusher.Flush()
	}
}

func (a *App) itemAction(fn func(id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID string `json:"id"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		if err := fn(body.ID); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("bad request: %w", err))
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

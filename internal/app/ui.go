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
	"path/filepath"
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
// 只接受以 127.0.0.1 或 localhost 加本程序端口访问的请求, 挡住借域名解析把别的网站指向本机的
// 攻击; 改动类的请求还必须带 X-Keep-Downloader 头, 浏览器不允许别的网站跨域带上它。
func (a *App) uiHandler() http.Handler {
	mux := a.uiMux()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
					if err := a.cfg.update(func(c *Config) { c.UpstreamProxy = "http://" + cur }); err != nil {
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
			a.mu.Unlock()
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
	// save-many 按给出的先后保存多个条目; 已保存或正在保存的跳过。
	mux.HandleFunc("POST /api/items/save-many", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"ids"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		started := 0
		for _, id := range body.IDs {
			e, ok := a.store.get(id)
			if !ok || e.State == "saved" || e.State == "saving" {
				continue
			}
			if err := a.startSave(id); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			started++
		}
		writeJSON(w, map[string]int{"started": started})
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
	mux.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SaveDir       string `json:"save_dir"`
			UpstreamProxy string `json:"upstream_proxy"`
			DownloadProxy bool   `json:"download_proxy"`
			Quality       int    `json:"quality"`
			Lang          string `json:"lang"` // zh、en, 空表示跟随系统
		}
		if !readJSON(w, r, &body) {
			return
		}
		dir := strings.TrimSpace(body.SaveDir)
		if dir == "" || !filepath.IsAbs(dir) {
			writeError(w, http.StatusBadRequest, errors.New(lang.T("下载位置要写完整路径", "Enter the full path of the download location")))
			return
		}
		up := strings.TrimSpace(body.UpstreamProxy)
		if up != "" && !strings.Contains(up, "://") {
			up = "http://" + up
		}
		if up != "" && parseProxy(up) == nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf(lang.T("上游代理地址无法识别: %s", "Can't read the upstream proxy address: %s"), body.UpstreamProxy))
			return
		}
		if u := parseProxy(up); u != nil && sameEndpoint(u.Host, a.addr) {
			writeError(w, http.StatusBadRequest, errors.New(lang.T("上游代理不能是本程序自己", "The upstream proxy can't be this program itself")))
			return
		}
		if body.Quality < 0 || body.Quality > 4 {
			body.Quality = 0
		}
		if body.Lang != lang.Chinese && body.Lang != lang.English {
			body.Lang = ""
		}
		err := a.cfg.update(func(c *Config) {
			c.SaveDir, c.UpstreamProxy, c.DownloadProxy, c.Quality, c.Lang = dir, up, body.DownloadProxy, body.Quality, body.Lang
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		lang.Set(a.lang())
		writeJSON(w, a.stateView())
	})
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

func (a *App) localHost(host string) bool {
	_, port, _ := net.SplitHostPort(a.addr)
	return host == "127.0.0.1:"+port || host == "localhost:"+port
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
	Update       *struct {
		Version string `json:"version"`
		Page    string `json:"page"`
	} `json:"update,omitempty"`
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
	}
	for _, p := range a.adapters {
		if p.Name() == webpageName {
			continue // 通用网页不是专用插件
		}
		title := p.Name()
		if t, ok := p.(sdk.Titled); ok {
			title = t.Title()
		}
		v.Adapters = append(v.Adapters, adapterView{Name: p.Name(), Title: title})
	}
	a.mu.Lock()
	v.Trusted = a.trusted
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

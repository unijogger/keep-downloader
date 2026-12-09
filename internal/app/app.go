// Package app 是独立程序: 自己当代理、生成根证书、切换系统代理, 在应用窗口里列出可以保存的
// 条目。界面也能在浏览器里经本机地址打开, 开发时用。适配器与插件模式共用 (internal/adapters)。
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	gonanoid "github.com/matoous/go-nanoid/v2"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
	"github.com/unijogger/keep-downloader/internal/update"
	"github.com/unijogger/keep-downloader/internal/wxlite"
)

// userAgent 是本程序自己发请求 (下载文章图片) 时用的浏览器标识。
const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Options 是启动参数。
type Options struct {
	Version string
	DataDir string // 空表示用户配置目录下的 keep-downloader

	// ChooseDir 弹出系统的选择文件夹窗口, 从 start 开始; 用户取消时返回空串。
	// 只有应用窗口提供它, 没有窗口时为 nil, 界面改为手动填写路径。
	ChooseDir func(start string) (string, error)
}

// App 是运行中的独立程序。
type App struct {
	version   string
	dataDir   string
	sysLang   string // 系统的界面语言, 设置里选「跟随系统」时用它
	addr      string // 本机访问代理与界面的地址, 如 127.0.0.1:8866; 系统代理指向它
	listen    string // 监听的地址, 启动时从设置读出, 改了设置要重启才变
	exposed   bool   // 监听地址不是回环地址, 局域网也能连上 (见 listen.go)
	cfg       *configStore
	store     *store
	ca        *authority
	sysProxy  *sysProxy
	adapters  []sdk.Plugin
	chooseDir func(start string) (string, error)
	srv       *http.Server

	ctx  context.Context
	stop context.CancelFunc

	jobsMu  sync.Mutex
	jobs    map[string]context.CancelFunc // 进行中与排队的保存
	saves   *saveQueue
	library *library

	certMu sync.Mutex // 同一时间只把根证书交给系统一次, 免得叠出几个系统确认窗口

	// wechatUsers 是 Windows 或 macOS 微信存放各账号数据的目录, Linux 上为空 (见 wechat.go)。
	wechatUsers string
	wechatMu    sync.Mutex // 检查微信配置一次只做一个

	mu           sync.Mutex
	trusted      bool
	latest       *update.Release // 发布页上比当前更新的版本
	captureSince time.Time       // 代理开启的时间, 不知道时为零值
	autoSkip     *autoSkip       // 启动时没有自动开启代理的原因, 手动开关过后清掉
	wechatNote   *wechatNote     // 检查微信配置后侧栏的说明, 用户关掉或程序退出前一直在

	mitm atomic.Pointer[mitmRules] // 解密规则, 改了设置立即换掉

	// resourceCapture 是「资源捕获」: 只在内存里, 默认关, 重启后复位。
	resourceCapture atomic.Bool
}

// ErrAlreadyRunning 表示本程序已经有一个在运行, 占着代理端口。
var ErrAlreadyRunning error = errRunning{}

type errRunning struct{}

func (errRunning) Error() string {
	return lang.T("Keep Downloader 已经在运行", "Keep Downloader is already running")
}

// DefaultDataDir 是默认的数据目录: 设置、根证书、cookie、yt-dlp 都在这里。
func DefaultDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "keep-downloader"), nil
}

// New 准备独立程序: 数据目录、日志、设置、根证书与适配器。调用 Start 之后才开始监听。
func New(opt Options) (*App, error) {
	dataDir := opt.DataDir
	if dataDir == "" {
		d, err := DefaultDataDir()
		if err != nil {
			return nil, err
		}
		dataDir = d
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	setupLog(dataDir)
	sdk.SetDataDir(dataDir)

	cfg, err := loadConfig(dataDir)
	if err != nil {
		return nil, fmt.Errorf(lang.T("读取设置: %w", "read settings: %w"), err)
	}
	ca, err := loadOrCreateCA(dataDir)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	c := cfg.get()
	a := &App{
		version:   opt.Version,
		dataDir:   dataDir,
		sysLang:   lang.System(),
		addr:      c.localAddr(),
		listen:    c.listenAddr(),
		exposed:   c.exposed(),
		cfg:       cfg,
		store:     newStore(),
		ca:        ca,
		chooseDir: opt.ChooseDir,
		ctx:       ctx,
		stop:      stop,
		jobs:      map[string]context.CancelFunc{},
		saves:     newSaveQueue(maxSaves),
		library:   newLibrary(),

		wechatUsers: wxlite.UsersDir(),
	}
	lang.Set(a.lang())
	a.sysProxy = newSysProxy(dataDir, a.addr)
	rules := compileMITMRules(c.MITMRules)
	a.mitm.Store(&rules)
	fetch.Setup(fetch.Env{
		// 关掉「启用上游代理」时为空: 下载、yt-dlp 与发布页查询都直连。
		UpstreamProxy: func() string { return a.cfg.get().upstream() },
		DownloadProxy: func() bool { return a.cfg.get().DownloadProxy },
		FFmpegPath:    func() string { return a.cfg.get().FFmpegPath },
		ToolDirs:      []string{fetch.ExecutableDir()},
		Quality:       func() int { return a.cfg.get().Quality },
		UserAgent:     func() string { return a.cfg.get().UserAgent },
		UseHeaders:    func() string { return a.cfg.get().UseHeaders },
		Segments:      func() int { return a.cfg.get().Segments },
		Logf:          log.Printf,
	})
	// 专门的适配器在前, 通用网页与其它资源在最后: 代理按这个先后调用, 专门的适配器接管了的就不再往下走。
	web := newWebpagePlugin()
	web.relax = func() bool { return a.cfg.get().RelaxWebpage }
	resources := newResourcePlugin(a.resourceCapture.Load, a.claimedBySpecific, a.store, a.downloadClient)
	for _, p := range append(adapters.All(), web, resources) {
		p.SetBridge(a.bridge(p.Name()))
		a.adapters = append(a.adapters, p)
	}
	return a, nil
}

// Start 开始监听代理与界面的地址, 并在后台检查证书与新版本。
// 端口被另一个正在运行的本程序占着时返回 ErrAlreadyRunning。
func (a *App) Start() error {
	ln, err := net.Listen("tcp", a.listen)
	if err != nil {
		if alreadyRunning(a.addr) {
			return ErrAlreadyRunning
		}
		return fmt.Errorf(lang.T("没能监听 %s, 端口可能已被占用, 请在设置文件 %s 里换一个端口 (port) 或监听地址 (listen_host): %w",
			"couldn't listen on %s; the port may be in use. Choose another port (port) or listen address (listen_host) in the settings file %s: %w"), a.listen, a.cfg.path, err)
	}

	// 上次异常退出时没能恢复的系统代理, 在这里恢复。
	if err := a.sysProxy.disable(); err != nil {
		log.Printf("restore system proxy left by last run: %v", err)
	}

	a.srv = &http.Server{
		Handler: newProxy(a.ca, func() []sdk.Plugin { return a.adapters }, a.uiHandler(), a.upstream, proxyHooks{
			decrypt: a.decrypt,
			refuse:  a.refuseProxy,
		}),
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		if err := a.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("proxy: %v", err)
			a.stop()
		}
	}()
	go func() {
		trusted := a.refreshTrust()
		if a.cfg.get().AutoCapture {
			a.autoCapture(trusted)
		}
	}()
	// 微信的 LiteApp 配置让视频号不经过代理时, 改掉它 (见 wechat.go)。
	go a.checkWeChat()
	go a.watchReleases()
	log.Printf("keep-downloader %s: listening on %s, interface at http://%s/", a.version, a.listen, a.addr)
	return nil
}

// Done 在程序要退出时关闭: 界面上点了退出, 或者代理出错停了。
func (a *App) Done() <-chan struct{} { return a.ctx.Done() }

// Close 先恢复系统代理, 不让用户断网; 再停掉进行中的保存和代理。
func (a *App) Close() error {
	err := a.sysProxy.disable()
	if err != nil {
		log.Printf("restore system proxy: %v", err)
	}
	a.stop()
	if a.srv != nil {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.srv.Shutdown(sctx)
	}
	return err
}

// ActiveSaves 返回正在进行的保存数, 退出前据此提醒用户。
func (a *App) ActiveSaves() int {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	return len(a.jobs)
}

// Watch 把条目与状态的每次变化交给 fn, 直到 ctx 结束。应用窗口用它代替网页里的
// Server-Sent Events; fn 收到的值与 /api/events 推送的 JSON 相同。
func (a *App) Watch(ctx context.Context, fn func(v any)) {
	ch := a.store.subscribe()
	defer a.store.unsubscribe(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.ctx.Done():
			return
		case ev := <-ch:
			fn(ev)
		}
	}
}

// Run 不开窗口运行, 直到收到退出信号或界面上点了退出。开发时用, 界面在浏览器里打开。
func Run(opt Options) error {
	a, err := New(opt)
	if err != nil {
		return err
	}
	if err := a.Start(); err != nil {
		if errors.Is(err, ErrAlreadyRunning) {
			log.Printf("keep-downloader is already running at http://%s/", a.addr)
			return nil
		}
		return err
	}
	log.Printf("open http://%s/ in a browser; press Ctrl+C to quit", a.addr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	select {
	case <-sig:
	case <-a.Done():
	}
	return a.Close()
}

func setupLog(dataDir string) {
	p := filepath.Join(dataDir, "keep-downloader.log")
	if info, err := os.Stat(p); err == nil && info.Size() > 5<<20 {
		_ = os.Remove(p)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	// 先写文件: Windows 上的窗口程序没有标准错误输出, 写它会出错, 而 MultiWriter 遇错即停。
	log.SetOutput(io.MultiWriter(f, os.Stderr))
}

// alreadyRunning 判断占用端口的是不是另一个正在运行的本程序。
func alreadyRunning(addr string) bool {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Get("http://" + addr + "/api/ping")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var body struct {
		App string `json:"app"`
	}
	return json.NewDecoder(resp.Body).Decode(&body) == nil && body.App == "keep-downloader"
}

// lang 是界面语言: 设置里选了的用它, 否则跟随系统。
func (a *App) lang() string {
	if l := a.cfg.get().Lang; l == lang.Chinese || l == lang.English {
		return l
	}
	return a.sysLang
}

func (a *App) adapterByName(name string) sdk.Plugin {
	for _, p := range a.adapters {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// upstream 返回代理转发时使用的上游代理; 没设、没启用或设成了本程序自己时返回 nil。
func (a *App) upstream() *url.URL {
	u := parseProxy(a.cfg.get().upstream())
	if u == nil || sameEndpoint(u.Host, a.addr) {
		return nil
	}
	return u
}

func parseProxy(raw string) *url.URL {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// downloadClient 是下载文章图片用的客户端, 每个请求经不经上游代理与通用下载相同 (fetch.ProxyFor)。
func (a *App) downloadClient() *http.Client {
	tr := &http.Transport{Proxy: func(r *http.Request) (*url.URL, error) { return fetch.ProxyFor(r.URL.String()), nil }}
	return &http.Client{Transport: tr, Timeout: 2 * time.Minute}
}

// bridge 为一个适配器提供外壳能力。
func (a *App) bridge(adapter string) *sdk.Bridge {
	return &sdk.Bridge{
		GetVersion:      func() string { return a.version },
		GetResType:      func(string) (bool, bool) { return true, true },
		TypeSuffix:      typeSuffix,
		MediaIsMarked:   a.store.marked,
		MarkMedia:       a.store.mark,
		GetConfig:       func(string) interface{} { return nil },
		Send:            func(t string, data interface{}) { a.onSend(adapter, t, data) },
		SaveContent:     a.store.saveContent,
		GetContent:      a.store.getContent,
		EnrichBySession: a.onEnrich,
		SaveYouTubeCookies: func(c string) {
			fetch.SaveCookies("youtube", c)
		},
		SaveBilibiliCookies: func(c string) {
			fetch.SaveCookies("bilibili", c)
		},
		Log: func(msg string) { log.Print(msg) },
	}
}

// typeSuffix 按 Content-Type 判断媒体大类。
func typeSuffix(contentType string) (string, string) {
	ct, _, _ := mime.ParseMediaType(contentType)
	for _, kind := range []string{"video", "audio", "image"} {
		if strings.HasPrefix(ct, kind+"/") {
			return kind, ""
		}
	}
	return "", ""
}

func (a *App) onSend(adapter, t string, data interface{}) {
	switch t {
	case "newResources", "galleryViewed":
		m, ok := sdk.StampAdapter(data, adapter).(sdk.MediaInfo)
		if !ok {
			return
		}
		if m.Id == "" {
			m.Id = m.UrlSign
		}
		if m.Id == "" {
			m.Id, _ = gonanoid.New()
		}
		// 看没看过由报出条目的适配器判断 (MediaInfo.Played), 这里不再推测。
		// 用户刚浏览的图集移到列表最前面, 标为「刚浏览」。
		if t == "galleryViewed" {
			a.store.view(m)
			return
		}
		a.store.add(m, m.Played)
	case "videoPlayed":
		switch v := data.(type) {
		case map[string]string:
			a.store.markPlayed(v["Url"])
		case map[string]interface{}:
			s, _ := v["Url"].(string)
			a.store.markPlayed(s)
		}
	}
}

// onEnrich 记下评论区数据; 对应的条目已经保存过的, 重写它旁边的 .json。
func (a *App) onEnrich(externalID string, e sdk.CommentEnrichment) {
	if externalID == "" {
		return
	}
	a.store.enrich(externalID, e)
	for _, en := range a.store.list() {
		if en.Media.ExternalID == externalID && en.State == "saved" && en.Path != "" {
			if err := a.writeMetadata(en.Path, en.Media); err != nil {
				log.Printf("update metadata for %s: %v", en.Path, err)
			}
		}
	}
}

// startSave 在后台保存一个条目, 进度推送给界面。
func (a *App) startSave(id string) error {
	e, ok := a.store.get(id)
	if !ok {
		return errors.New(lang.T("条目不存在, 可能已被清空", "The item no longer exists. The list may have been cleared."))
	}
	a.jobsMu.Lock()
	if _, busy := a.jobs[id]; busy {
		a.jobsMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.jobs[id] = cancel
	a.jobsMu.Unlock()

	dir := a.cfg.get().SaveDir
	// 在这里而不是在下面的 goroutine 里排队, 排队的先后才与调用的先后一致。
	turn := a.saves.enter()
	queued := !isClosed(turn)
	a.store.update(id, func(e *entry) { e.State, e.Progress, e.Error, e.Queued = "saving", "", "", queued })
	go func() {
		defer func() {
			a.jobsMu.Lock()
			delete(a.jobs, id)
			a.jobsMu.Unlock()
			cancel()
		}()
		select {
		case <-turn:
		case <-ctx.Done():
		}
		if ctx.Err() != nil { // 排队时取消了
			a.saves.abandon(turn)
			a.store.update(id, func(e *entry) { e.State, e.Queued = "", false })
			return
		}
		defer a.saves.leave()
		if queued {
			a.store.update(id, func(e *entry) { e.Queued = false })
		}

		var pmu sync.Mutex
		var last time.Time
		var lastKind string
		progress := func(s string) {
			pmu.Lock()
			defer pmu.Unlock()
			// 只跳过频繁的同类进度 (百分比、MB 数); 换到下一步 (解密中、转码中) 时立即显示。
			kind := progressKind(s)
			if kind == lastKind && time.Since(last) < 300*time.Millisecond {
				return
			}
			last, lastKind = time.Now(), kind
			a.store.update(id, func(e *entry) { e.Progress = s })
		}
		p, err := a.saveEntry(ctx, e.Media, dir, progress)
		if err != nil {
			log.Printf("save %q: %v", entryTitle(e.Media), err)
		}
		a.store.update(id, func(e *entry) {
			e.Progress = ""
			switch {
			case p != "":
				e.State, e.Path = "saved", p
				if err != nil {
					e.Error = err.Error()
				}
			case ctx.Err() != nil:
				e.State, e.Error = "", ""
			default:
				e.State, e.Error = "error", err.Error()
			}
		})
	}()
	return nil
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (a *App) cancelSave(id string) {
	a.jobsMu.Lock()
	cancel := a.jobs[id]
	a.jobsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// refreshTrust 重新检查根证书是否被信任, 返回检查结果。
func (a *App) refreshTrust() bool {
	ok := a.ca.trusted()
	a.mu.Lock()
	a.trusted = ok
	a.mu.Unlock()
	a.store.publish(event{Type: "state"})
	return ok
}

// watchReleases 每 24 小时查一次发布页, 有新版本时在界面上提示, 不自动安装。
func (a *App) watchReleases() {
	for {
		rel, err := update.Latest(a.ctx, fetch.ExternalClient(30*time.Second))
		if err == nil && update.Newer(rel.Version, a.version) {
			a.mu.Lock()
			a.latest = rel
			a.mu.Unlock()
			a.store.publish(event{Type: "state"})
		}
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

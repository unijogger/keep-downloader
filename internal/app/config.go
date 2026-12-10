package app

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// DefaultPort 是代理默认监听的端口, 避开常见代理与抓包工具的默认端口。
const DefaultPort = 8866

// Config 是独立程序的设置, 存在数据目录的 config.json 里。
type Config struct {
	Port          int    `json:"port"`
	SaveDir       string `json:"save_dir"`
	UpstreamProxy string `json:"upstream_proxy"` // 如 http://127.0.0.1:7890, 空表示直连
	DownloadProxy bool   `json:"download_proxy"` // 保存文件时也经由上游代理
	Quality       int    `json:"quality"`        // 视频号画质: 0 原画, 1 超清, 2 高清, 3 标清, 4 流畅
	FFmpegPath    string `json:"ffmpeg_path"`    // 空表示自动查找: 数据目录 bin/、程序旁边、PATH
	// Lang 是界面语言: zh、en, 空表示跟随系统。
	// 旧版本的 disabled (关掉的网站) 不再读取: 网站没有开关了, 所有适配器都生效。
	Lang string `json:"lang,omitempty"`

	// UpstreamEnabled 为假时不用上游代理, 地址留着下次再开。
	UpstreamEnabled bool `json:"upstream_enabled"`
	// AutoCapture 为真时, 启动后自动开启代理 (见 App.autoCapture)。
	AutoCapture bool `json:"auto_capture"`
	// ListenHost 是监听的地址: IP 地址、localhost、0.0.0.0 或 ::。改它和 Port 都要重启才生效。
	ListenHost string `json:"listen_host"`
	// MITMRules 是解密规则, 决定 443 端口上哪些网站解密, 语法见 mitm.go。
	MITMRules string `json:"mitm_rules"`
	// 以下是下载设置。插件模式没有这些项, 由宿主经 Host.GetConfig 给出。
	FilenameLen   int    `json:"filename_len"`   // 文件名 (不含扩展名) 最多几个字
	FilenameTime  bool   `json:"filename_time"`  // 文件名后加 _YYYYMMDDhhmmss
	UserAgent     string `json:"user_agent"`     // 请求头里没有浏览器标识时用它, 空表示用内置的
	UseHeaders    string `json:"use_headers"`    // 空或 default 重放全部请求头, 否则是逗号分隔的名单
	Segments      int    `json:"segments"`       // 通用下载的分段数
	TranscodeHEVC bool   `json:"transcode_hevc"` // 下载的视频不是 H.264、VP8、VP9 时转成 H.264
	Subtitles     bool   `json:"subtitles"`      // 下载 YouTube 与哔哩哔哩视频时一并下载字幕, 默认开
	// RelaxWebpage 是「可下载」列表上方的「网页宽松」: 打开时通用网页把 2 KB 以上的网页都当作
	// 可能的正文去提取, 默认关。
	RelaxWebpage bool `json:"relax_webpage"`
}

// 设置的默认值。
const (
	DefaultListenHost  = "127.0.0.1"
	defaultMITMRules   = "*" // 解密 443 端口上的所有网站
	defaultFilenameLen = 80
	maxFilenameLen     = 200
	defaultSegments    = 4
	maxSegments        = 16
)

func defaultConfig() Config {
	return Config{
		Port:        DefaultPort,
		SaveDir:     defaultSaveDir(),
		ListenHost:  DefaultListenHost,
		MITMRules:   defaultMITMRules,
		FilenameLen: defaultFilenameLen,
		Segments:    defaultSegments,
		Subtitles:   true,
	}
}

// validListenHost 判断 h 能不能作监听地址: IP 地址 (含 0.0.0.0 与 ::) 或 localhost。
func validListenHost(h string) bool {
	return h == "localhost" || net.ParseIP(h) != nil
}

// upstream 返回生效的上游代理地址: 没有启用时为空。
func (c Config) upstream() string {
	if !c.UpstreamEnabled {
		return ""
	}
	return strings.TrimSpace(c.UpstreamProxy)
}

// listenAddr 是监听的地址。localhost 按 127.0.0.1 监听: 用主机名监听时只会监听它解析出的一个地址。
func (c Config) listenAddr() string {
	host := c.ListenHost
	if host == "localhost" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(c.Port))
}

// localAddr 是本机访问本程序的地址: 系统代理指向它, 单实例检测也连它。监听 0.0.0.0 或 :: 时
// 用 127.0.0.1, 不把它们写进系统代理。
func (c Config) localAddr() string {
	host := c.ListenHost
	if ip := net.ParseIP(host); host == "localhost" || ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(c.Port))
}

// exposed 表示监听地址不是回环地址, 局域网里的其它设备也能连上。
func (c Config) exposed() bool {
	ip := net.ParseIP(c.ListenHost)
	return c.ListenHost != "localhost" && (ip == nil || !ip.IsLoopback())
}

type configStore struct {
	mu   sync.RWMutex
	path string
	c    Config
}

func defaultSaveDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Downloads", "keep-downloader")
}

// loadConfig 读取 dir/config.json, 文件里没有的项取默认值。文件不存在时把默认设置写成
// config.json, 用户要手动改设置 (比如端口被占用、程序起不来) 时有文件可改。
func loadConfig(dir string) (*configStore, error) {
	s := &configStore{path: filepath.Join(dir, "config.json"), c: defaultConfig()}
	b, err := os.ReadFile(s.path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.c); err != nil {
			return nil, err
		}
	case errors.Is(err, os.ErrNotExist):
		if err := s.write(s.c); err != nil {
			log.Printf("write default settings: %v", err)
		}
	default:
		return nil, err
	}
	s.c.fix()
	return s, nil
}

// fix 把手动改坏或超出范围的项换回默认值。
func (c *Config) fix() {
	d := defaultConfig()
	if c.Port <= 0 || c.Port > 65535 {
		c.Port = d.Port
	}
	if c.SaveDir == "" {
		c.SaveDir = d.SaveDir
	}
	if !validListenHost(c.ListenHost) {
		if c.ListenHost != "" {
			log.Printf("settings: listen_host %q is not an IP address or localhost, using %s", c.ListenHost, d.ListenHost)
		}
		c.ListenHost = d.ListenHost
	}
	if c.FilenameLen <= 0 || c.FilenameLen > maxFilenameLen {
		c.FilenameLen = d.FilenameLen
	}
	if c.Segments <= 0 || c.Segments > maxSegments {
		c.Segments = d.Segments
	}
}

func (s *configStore) get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.c
}

// update 修改设置并写回文件; 写盘失败时设置保持原样。
func (s *configStore) update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.c
	fn(&next)
	if err := s.write(next); err != nil {
		return err
	}
	s.c = next
	return nil
}

// write 把 c 写进 config.json: 先写临时文件再改名, 不留下写了一半的文件。
func (s *configStore) write(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

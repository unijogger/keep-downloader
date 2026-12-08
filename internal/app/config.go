package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

// loadConfig 读取 dir/config.json; 文件不存在时用默认值。
func loadConfig(dir string) (*configStore, error) {
	s := &configStore{path: filepath.Join(dir, "config.json")}
	b, err := os.ReadFile(s.path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.c); err != nil {
			return nil, err
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	if s.c.Port <= 0 || s.c.Port > 65535 {
		s.c.Port = DefaultPort
	}
	if s.c.SaveDir == "" {
		s.c.SaveDir = defaultSaveDir()
	}
	return s, nil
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
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.c = next
	return nil
}

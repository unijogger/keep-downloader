package app

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// settingsBody 是界面能改的设置。请求里没有给出的项保持原样, 界面每次只发改动的那一项。
type settingsBody struct {
	SaveDir         string `json:"save_dir"`
	UpstreamProxy   string `json:"upstream_proxy"`
	UpstreamEnabled bool   `json:"upstream_enabled"`
	DownloadProxy   bool   `json:"download_proxy"`
	Quality         int    `json:"quality"`
	Lang            string `json:"lang"` // zh、en, 空表示跟随系统
	AutoCapture     bool   `json:"auto_capture"`
	ListenHost      string `json:"listen_host"`
	Port            int    `json:"port"`
	MITMRules       string `json:"mitm_rules"`
	FilenameLen     int    `json:"filename_len"`
	FilenameTime    bool   `json:"filename_time"`
	UserAgent       string `json:"user_agent"`
	UseHeaders      string `json:"use_headers"`
	Segments        int    `json:"segments"`
	TranscodeHEVC   bool   `json:"transcode_hevc"`
	Subtitles       bool   `json:"subtitles"`
}

// serveSettings 校验并保存设置, 返回新的状态。监听地址与端口重启后生效; 解密规则立即生效。
func (a *App) serveSettings(w http.ResponseWriter, r *http.Request) {
	cur := a.cfg.get()
	body := settingsBody{
		SaveDir: cur.SaveDir, UpstreamProxy: cur.UpstreamProxy, UpstreamEnabled: cur.UpstreamEnabled,
		DownloadProxy: cur.DownloadProxy, Quality: cur.Quality, Lang: cur.Lang, AutoCapture: cur.AutoCapture,
		ListenHost: cur.ListenHost, Port: cur.Port, MITMRules: cur.MITMRules,
		FilenameLen: cur.FilenameLen, FilenameTime: cur.FilenameTime, UserAgent: cur.UserAgent,
		UseHeaders: cur.UseHeaders, Segments: cur.Segments, TranscodeHEVC: cur.TranscodeHEVC, Subtitles: cur.Subtitles,
	}
	if !readJSON(w, r, &body) {
		return
	}
	bad := func(err error) { writeError(w, http.StatusBadRequest, err) }

	dir := strings.TrimSpace(body.SaveDir)
	if dir == "" || !filepath.IsAbs(dir) {
		bad(errors.New(lang.T("下载位置要写完整路径", "Enter the full path of the download location")))
		return
	}
	up := strings.TrimSpace(body.UpstreamProxy)
	if up != "" && !strings.Contains(up, "://") {
		up = "http://" + up
	}
	if up != "" && parseProxy(up) == nil {
		bad(fmt.Errorf(lang.T("上游代理地址无法识别: %s", "Can't read the upstream proxy address: %s"), body.UpstreamProxy))
		return
	}
	if u := parseProxy(up); u != nil && sameEndpoint(u.Host, a.addr) {
		bad(errors.New(lang.T("上游代理不能是本程序自己", "The upstream proxy can't be this program itself")))
		return
	}
	if body.Quality < 0 || body.Quality > 4 {
		body.Quality = 0
	}
	if body.Lang != lang.Chinese && body.Lang != lang.English {
		body.Lang = ""
	}
	host := strings.Trim(strings.TrimSpace(body.ListenHost), "[]")
	if !validListenHost(host) {
		bad(fmt.Errorf(lang.T("监听地址只能是 IP 地址、localhost、0.0.0.0 或 ::, 不能是 %q",
			"The listen address must be an IP address, localhost, 0.0.0.0 or ::, not %q"), body.ListenHost))
		return
	}
	if body.Port < 1 || body.Port > 65535 {
		bad(errors.New(lang.T("端口要在 1 到 65535 之间", "The port must be between 1 and 65535")))
		return
	}
	rules, err := parseMITMRules(body.MITMRules)
	if err != nil {
		bad(err)
		return
	}
	if body.FilenameLen < 1 || body.FilenameLen > maxFilenameLen {
		bad(fmt.Errorf(lang.T("文件名长度要在 1 到 %d 个字之间", "The file name length must be between 1 and %d characters"), maxFilenameLen))
		return
	}
	if body.Segments < 1 || body.Segments > maxSegments {
		bad(fmt.Errorf(lang.T("分段数要在 1 到 %d 之间", "The number of segments must be between 1 and %d"), maxSegments))
		return
	}
	ua := strings.TrimSpace(body.UserAgent)
	if !httpguts.ValidHeaderFieldValue(ua) {
		bad(errors.New(lang.T("浏览器标识里不能有换行等控制字符", "The User-Agent can't contain line breaks or other control characters")))
		return
	}
	headers, err := normalizeHeaderList(body.UseHeaders)
	if err != nil {
		bad(err)
		return
	}

	err = a.cfg.update(func(c *Config) {
		c.SaveDir, c.UpstreamProxy, c.UpstreamEnabled, c.DownloadProxy = dir, up, body.UpstreamEnabled, body.DownloadProxy
		c.Quality, c.Lang, c.AutoCapture = body.Quality, body.Lang, body.AutoCapture
		c.ListenHost, c.Port, c.MITMRules = host, body.Port, body.MITMRules
		c.FilenameLen, c.FilenameTime, c.UserAgent, c.UseHeaders = body.FilenameLen, body.FilenameTime, ua, headers
		c.Segments, c.TranscodeHEVC, c.Subtitles = body.Segments, body.TranscodeHEVC, body.Subtitles
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	a.mitm.Store(&rules)
	lang.Set(a.lang())
	writeJSON(w, a.stateView())
}

// normalizeHeaderList 整理请求头名单: 空或 default 原样保留 (重放全部); 否则检查每个名字,
// 去掉空项与多余的空格, 用逗号连起来。
func normalizeHeaderList(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "default") {
		return raw, nil
	}
	var names []string
	for _, name := range strings.Split(raw, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) {
			return "", fmt.Errorf(lang.T("请求头名单里的「%s」不是请求头的名字; 多个名字之间用英文逗号分隔",
				"%q in the header list isn't a header name. Separate names with commas."), name)
		}
		names = append(names, name)
	}
	return strings.Join(names, ","), nil
}

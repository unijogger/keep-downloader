// keep-downloader-plugin 是插件模式的入口: 由宿主程序启动, 不带界面。
// 协议见 docs/plugin-protocol.md。
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/unijogger/keep-downloader/internal/adapters"
	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/pluginrpc"
	"github.com/unijogger/keep-downloader/internal/sdk"
	"github.com/unijogger/keep-downloader/internal/update"
	"github.com/unijogger/keep-downloader/internal/wxlite"
)

// version 由打包脚本用 -ldflags 写入; plugin.json 里有版本时以它为准。
var version = "dev"

func main() {
	log.SetFlags(0)
	log.SetOutput(os.Stderr)

	if p := os.Getenv("PROXY_PLUGIN_PROTOCOL"); p != "" && p != "1" {
		log.Printf("host speaks protocol %s, this plugin speaks 1", p)
	}
	if dir := os.Getenv("PROXY_PLUGIN_DATA_DIR"); dir != "" {
		sdk.SetDataDir(dir)
	}
	home := os.Getenv("PROXY_PLUGIN_HOME")
	if v := manifestVersion(home); v != "" {
		version = v
	}

	// 插件包自己准备更新: 发布页有新版本时在数据目录的 update/next/ 里准备好, 宿主下次启动插件包时
	// 换上。安装目录不改, 本进程照常运行当前版本。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go update.RunPluginUpdater(ctx, home, version, log.Printf)

	err := pluginrpc.Serve(pluginrpc.Config{
		Token:    os.Getenv("PROXY_PLUGIN_TOKEN"),
		Version:  version,
		Stdout:   os.Stdout,
		ToolDirs: toolDirs(home),
		OnReady:  checkWeChat,
	}, adapters.All())
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

// checkWeChat 检查并在需要时修改 Windows 与 macOS 微信的 LiteApp 配置, 让视频号的页面和脚本回到
// 代理上 (见 docs/maintenance.md 第 2.2 节)。插件没有给宿主界面发提示的通道, 结果只记日志, 经标准
// 错误进宿主的日志。Linux 上什么都不做。
func checkWeChat() {
	users := wxlite.UsersDir()
	if users == "" {
		return
	}
	dir, err := sdk.DataDir()
	if err != nil {
		log.Printf("【wx_video/liteapp】 no data dir to back up WeChat settings, not checked: %v", err)
		return
	}
	wxlite.Fix(users, filepath.Join(dir, wxlite.BackupDir)).Log(log.Printf)
}

// toolDirs 返回插件包附带的 yt-dlp、ffmpeg、deno 可能在的目录: 安装目录里本系统的 bin 目录,
// 以及插件程序所在的目录。宿主可能从安装目录的副本启动插件, 所以两处都要找。
func toolDirs(home string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "bin", runtime.GOOS+"-"+runtime.GOARCH))
	}
	if dir := fetch.ExecutableDir(); dir != "" && (len(dirs) == 0 || dir != dirs[0]) {
		dirs = append(dirs, dir)
	}
	return dirs
}

func manifestVersion(home string) string {
	if home == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(home, "plugin.json"))
	if err != nil {
		return ""
	}
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Version
}

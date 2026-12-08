// keep-downloader 是独立程序的入口: 一个桌面应用, 窗口里列出可以下载的内容。
//
// 用 -tags production 构建才有窗口 (Linux 上再加 webkit2_41), 见 scripts/package-app.sh。
// 不带这个标签构建出的程序不开窗口, 界面在浏览器里打开, 供开发时使用。
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/unijogger/keep-downloader/internal/app"
)

// version 由打包脚本用 -ldflags 写入。
var version = "dev"

// windowBuild 表示编译时带了 production 标签, 能打开窗口。
var windowBuild bool

func main() {
	dataDir := flag.String("data-dir", "", "数据目录 (设置、根证书、cookie); 默认在用户配置目录下")
	noWindow := flag.Bool("no-window", false, "不开窗口, 在浏览器里打开 http://127.0.0.1:8866/ 操作 (开发用)")
	showVersion := flag.Bool("version", false, "显示版本号")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	log.SetFlags(log.LstdFlags)
	opt := app.Options{Version: version, DataDir: *dataDir}
	var err error
	if *noWindow || !windowBuild {
		err = app.Run(opt)
	} else {
		err = runWindow(opt)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

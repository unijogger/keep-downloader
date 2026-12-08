package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/unijogger/keep-downloader/internal/app"
	"github.com/unijogger/keep-downloader/internal/lang"
)

const appName = "Keep Downloader"

// appIcon 用在 macOS 的「关于」窗口与 Linux 的窗口图标上, 由 scripts/make-icons.sh 生成。
//
//go:embed appicon.png
var appIcon []byte

// runWindow 打开应用窗口, 直到窗口关闭。代理在窗口打开后才开始监听, 关闭时恢复系统代理。
func runWindow(opt app.Options) error {
	var wctx context.Context // 窗口启动后才有, 之后各回调都用它
	opt.ChooseDir = func(start string) (string, error) {
		return wailsruntime.OpenDirectoryDialog(wctx, wailsruntime.OpenDialogOptions{
			Title:                lang.T("选择下载位置", "Choose Download Location"),
			DefaultDirectory:     start,
			CanCreateDirectories: true,
		})
	}
	a, err := app.New(opt)
	if err != nil {
		return err
	}
	started := false

	return wails.Run(&options.App{
		Title:            appName,
		Width:            1360,
		Height:           880,
		MinWidth:         1000,
		MinHeight:        640,
		BackgroundColour: &options.RGBA{R: 245, G: 247, B: 246, A: 255},
		AssetServer:      &assetserver.Options{Handler: a.WindowHandler()},
		Menu:             appMenu(),
		// 同一时间只运行一个: 再次打开时把已有的窗口调到前面。
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "io.github.unijogger.keep-downloader",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if wctx != nil {
					wailsruntime.WindowUnminimise(wctx)
					wailsruntime.WindowShow(wctx)
				}
			},
		},
		OnStartup: func(ctx context.Context) {
			wctx = ctx
			if err := a.Start(); err != nil {
				msg := err.Error()
				if !errors.Is(err, app.ErrAlreadyRunning) {
					msg = lang.T("代理没能启动: ", "The proxy couldn't start: ") + msg
				}
				log.Print(msg)
				_, _ = wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
					Type: wailsruntime.ErrorDialog, Title: appName, Message: msg,
				})
				wailsruntime.Quit(ctx)
				return
			}
			started = true
			// 根证书在第一次启动时安装, 系统弹出确认窗口; 界面上不另设这一步。
			go a.InstallCertOnFirstRun()
			go a.Watch(ctx, func(v any) { wailsruntime.EventsEmit(ctx, "kd:event", v) })
			go func() {
				sig := make(chan os.Signal, 1)
				signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
				select {
				case <-sig:
				case <-a.Done():
				case <-ctx.Done():
					return
				}
				wailsruntime.Quit(ctx)
			}()
		},
		OnBeforeClose: func(ctx context.Context) bool {
			n := a.ActiveSaves()
			if n == 0 {
				return false
			}
			quitLabel, cancelLabel := lang.T("退出", "Quit"), lang.T("取消", "Cancel")
			answer, err := wailsruntime.MessageDialog(ctx, wailsruntime.MessageDialogOptions{
				Type:          wailsruntime.QuestionDialog,
				Title:         lang.T("退出 "+appName+"？", "Quit "+appName+"?"),
				Message:       fmt.Sprintf(lang.T("还有 %d 个下载没有完成，退出会中断它们。", "%d downloads haven't finished. Quitting stops them."), n),
				Buttons:       []string{quitLabel, cancelLabel},
				DefaultButton: cancelLabel,
				CancelButton:  cancelLabel,
			})
			// Windows 的询问框只有「是」「否」两个按钮, 回答是 Yes 或 No。
			quit := err == nil && (answer == quitLabel || answer == "Yes")
			return !quit
		},
		OnShutdown: func(ctx context.Context) {
			if started {
				_ = a.Close()
			}
		},
		Mac: &mac.Options{
			TitleBar: mac.TitleBarHiddenInset(),
			About: &mac.AboutInfo{
				Title:   appName + " " + version,
				Message: "Apache License 2.0",
				Icon:    appIcon,
			},
		},
		Windows: &windows.Options{Theme: windows.SystemDefault},
		Linux:   &linux.Options{Icon: appIcon, ProgramName: "keep-downloader"},
	})
}

// appMenu 是 macOS 的菜单栏: 没有它, 退出、拷贝粘贴这些快捷键都不起作用。其它系统不需要菜单。
func appMenu() *menu.Menu {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return menu.NewMenuFromItems(menu.AppMenu(), menu.EditMenu(), menu.WindowMenu())
}

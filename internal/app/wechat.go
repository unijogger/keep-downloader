package app

import (
	"log"
	"path/filepath"

	"github.com/unijogger/keep-downloader/internal/wxlite"
)

// wechatNote 是检查微信的 LiteApp 配置后要在侧栏说明的一行, 经状态接口交给界面。
type wechatNote struct {
	// Kind: changed 改了配置, 重启微信后视频号才能捕获; failed 需要改却没改成。
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"` // failed 时是原因
}

// checkWeChat 检查并在需要时修改 Windows 与 macOS 微信的 LiteApp 配置 (见 wxlite 与
// docs/maintenance.md 第 2.2 节)。启动时与每次开启代理后在后台调用; Linux 上 wechatUsers 为空,
// 什么都不做。
//
// 改了文件时, 侧栏提示重启微信, 一直留到用户关掉或程序退出: 之后再查没有要改的, 也不清掉这行。
// 没改成时侧栏说明原因; 之后再查不再失败, 这行随之消失。
func (a *App) checkWeChat() {
	if a.wechatUsers == "" {
		return
	}
	a.wechatMu.Lock()
	defer a.wechatMu.Unlock()
	res := wxlite.Fix(a.wechatUsers, filepath.Join(a.dataDir, wxlite.BackupDir))
	res.Log(log.Printf)

	a.mu.Lock()
	old := a.wechatNote
	switch {
	case len(res.Failed) > 0:
		a.wechatNote = &wechatNote{Kind: "failed", Detail: res.Failed[0].Reason()}
	case len(res.Changed) > 0:
		a.wechatNote = &wechatNote{Kind: "changed"}
	case old != nil && old.Kind == "failed":
		a.wechatNote = nil
	}
	changed := a.wechatNote != old
	a.mu.Unlock()
	if changed {
		a.store.publish(event{Type: "state"})
	}
}

// dismissWeChatNote 是用户在侧栏关掉了这行说明。
func (a *App) dismissWeChatNote() {
	a.mu.Lock()
	a.wechatNote = nil
	a.mu.Unlock()
	a.store.publish(event{Type: "state"})
}

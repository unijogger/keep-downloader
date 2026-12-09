package app

import (
	"errors"
	"log"
	"time"
)

// autoSkip 是启动时没有自动开启代理的原因, 经状态接口交给界面, 侧栏显示一行说明。
type autoSkip struct {
	// Reason: untrusted 根证书没被信任; other 系统代理正由别的程序使用; error 设置系统代理出错。
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"` // other 时是那个程序的地址, error 时是错误信息
}

// autoCapture 在设置了「启动时开启代理」时, 于代理开始监听后调用。trusted 是刚检查过的根证书状态。
//
// 只在不需要问用户的情况下开启: 根证书没被信任, 或系统代理正由别的程序使用时保持关闭, 不弹出
// 任何对话框, 把原因记进日志并在侧栏说明。用户自己点「开启代理」时照常询问。
func (a *App) autoCapture(trusted bool) {
	var skip *autoSkip
	if !trusted {
		skip = &autoSkip{Reason: "untrusted"}
	} else {
		err := a.sysProxy.enable(false)
		var other *OtherProxyError
		switch {
		case err == nil:
			a.mu.Lock()
			a.captureSince = time.Now()
			a.mu.Unlock()
			log.Printf("auto capture: system proxy set to %s", a.addr)
		case errors.As(err, &other):
			skip = &autoSkip{Reason: "other", Detail: other.Endpoint}
		default:
			skip = &autoSkip{Reason: "error", Detail: err.Error()}
		}
	}
	if skip != nil {
		log.Printf("auto capture skipped: %s %s", skip.Reason, skip.Detail)
	}
	a.mu.Lock()
	a.autoSkip = skip
	a.mu.Unlock()
	a.store.publish(event{Type: "state"})
}

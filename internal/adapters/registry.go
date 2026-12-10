// Package adapters 是各个来源的适配器。每个适配器一个文件, 在 init() 里用 Register 自注册;
// 外壳 (独立程序或插件模式) 用 All 取出全部适配器。
package adapters

import (
	"sync"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

var (
	registered   []sdk.Plugin
	registeredMu sync.Mutex
)

// Register 是适配器的自注册入口: init() { Register(&XxxPlugin{}) }。
func Register(p sdk.Plugin) {
	registeredMu.Lock()
	defer registeredMu.Unlock()
	registered = append(registered, p)
}

// All 返回全部已注册适配器的副本。
func All() []sdk.Plugin {
	registeredMu.Lock()
	defer registeredMu.Unlock()
	out := make([]sdk.Plugin, len(registered))
	copy(out, registered)
	return out
}

// maxBody 是读正文时的上限。接口与网页到不了这么大; 视频流不读正文。
const maxBody = 32 << 20

// claimMu 让 claim 里的查与记成为一步。
var claimMu sync.Mutex

// claim 认领一个去重标记: 第一次调用记下标记并返回 true, 之后返回 false, 直到外壳清空标记。
// 查和记必须一起做: 同一视频的几段流 (视频轨与音频轨、几个分段) 常常同时到达, 分开做时
// 几个 goroutine 都查到「没列出过」, 同一条就列出几次。
func claim(b *sdk.Bridge, key string) bool {
	claimMu.Lock()
	defer claimMu.Unlock()
	if b.MediaIsMarked(key) {
		return false
	}
	b.MarkMedia(key)
	return true
}

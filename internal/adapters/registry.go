// Package adapters 是各个来源的适配器。每个适配器一个文件, 在 init() 里用 Register 自注册;
// 外壳 (独立程序或插件模式) 用 All 取出全部适配器。
package adapters

import (
	"bytes"
	"io"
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

// restoreBody 用读出的正文重建一个可读流, 读完正文后交还给浏览器时使用。
func restoreBody(body []byte) io.ReadCloser {
	return io.NopCloser(bytes.NewReader(body))
}

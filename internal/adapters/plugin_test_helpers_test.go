package adapters

import (
	"sync"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// newTestBridge 返回一个把 Send 的 MediaInfo 收集到 sink 的 Bridge,
// 并用真实 map 跟踪 MediaIsMarked / MarkMedia (供去重逻辑单测)。
func newTestBridge(sink *[]sdk.MediaInfo) *sdk.Bridge {
	var mu sync.Mutex
	marked := map[string]bool{}
	return &sdk.Bridge{
		MediaIsMarked: func(k string) bool {
			mu.Lock()
			defer mu.Unlock()
			return marked[k]
		},
		MarkMedia: func(k string) {
			mu.Lock()
			defer mu.Unlock()
			marked[k] = true
		},
		Send: func(_ string, data interface{}) {
			if mi, ok := data.(sdk.MediaInfo); ok {
				mu.Lock()
				*sink = append(*sink, mi)
				mu.Unlock()
			}
		},
	}
}

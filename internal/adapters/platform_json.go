// platform_json.go —— 平台 JSON API 响应的 nil 安全访问助手.
//
// netease_music / douyin 等 Specific plugin 从平台 metadata API 的 JSON 响应里抽字段.
// 这些响应层级深且字段可空 (`video.play_addr.url_list[0]` 等), 裸 type assertion 易 panic.
// 这组 helper 全部 nil 安全: 路径任一层缺失 / 类型不符都返回零值, 不 panic.
//
// 设计: 只读 map[string]interface{} (json.Unmarshal 默认产物), 不引第三方 JSONPath 库.
package adapters

import (
	"log"
	"runtime/debug"
)

// safeGo 在带 panic 兜底的 goroutine 里跑 fn。插件抓取逻辑 (JSON 解析等) 万一 panic,
// 绝不能拖垮整个进程 —— 进程崩溃时来不及恢复系统代理, 系统代理会停在已退出程序的端口, 用户断网。
// 有了 recover, 最坏情况只是这一条丢失并记一行日志。
func safeGo(fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[plugin] recovered goroutine panic: %v\n%s", r, debug.Stack())
			}
		}()
		fn()
	}()
}

// jMap 取嵌套 map 字段; 缺失或非 map 返回 nil.
func jMap(m map[string]interface{}, key string) map[string]interface{} {
	if m == nil {
		return nil
	}
	if v, ok := m[key].(map[string]interface{}); ok {
		return v
	}
	return nil
}

// jSlice 取数组字段; 缺失或非数组返回 nil.
func jSlice(m map[string]interface{}, key string) []interface{} {
	if m == nil {
		return nil
	}
	if v, ok := m[key].([]interface{}); ok {
		return v
	}
	return nil
}

// jStr 取字符串字段; 缺失或非字符串返回 "".
func jStr(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// jFloat 取数值字段 (JSON number 解成 float64); 缺失或非数值返回 0.
func jFloat(m map[string]interface{}, key string) float64 {
	if m == nil {
		return 0
	}
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

// jInt 取整数字段 (JSON number → int). 截断小数.
func jInt(m map[string]interface{}, key string) int {
	return int(jFloat(m, key))
}

// jBool 取布尔字段; 缺失或非布尔返回 false.
func jBool(m map[string]interface{}, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

// jFirstStr 取数组里第一个字符串元素; 空数组 / 元素非字符串返回 "".
// 用于 douyin video.play_addr.url_list[0] 这类"取首个可用 URL".
func jFirstStr(arr []interface{}) string {
	for _, e := range arr {
		if s, ok := e.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

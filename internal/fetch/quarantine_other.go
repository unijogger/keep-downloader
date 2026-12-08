//go:build !darwin

package fetch

// clearQuarantine 只在 macOS 上需要, 见 quarantine_darwin.go。
func clearQuarantine(string) {}

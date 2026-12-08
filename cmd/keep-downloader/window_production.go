//go:build production

package main

// 带 production 标签编译时才有窗口, 见 window.go。
func init() { windowBuild = true }

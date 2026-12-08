//go:build darwin && production

package main

// Wails 在 macOS 上用到 UniformTypeIdentifiers 框架, 却没有在自己的代码里声明链接它
// (wails 命令行工具构建时会补上)。这里补上, 直接 go build 也能链接成功。

// #cgo LDFLAGS: -framework UniformTypeIdentifiers
import "C"

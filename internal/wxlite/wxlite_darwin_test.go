package wxlite

import (
	"strings"
	"syscall"
	"testing"
)

// ufImmutable 是 chflags 的 UF_IMMUTABLE: 文件不能改, 打开写入时得到 EPERM。
const ufImmutable = 0x2

// macOS 拒绝访问时得到的是 EPERM。这里用不可变的临时文件造出同一个错误: 记为没改成, 原文件与备份
// 都不动, 原因里说明可能是没有允许访问其他 App 的数据。
func TestFixMacDenied(t *testing.T) {
	users, backup := dirs(t)
	p := writeConfig(t, users, configRel("a", "p", "1"), sample)
	if err := syscall.Chflags(p, ufImmutable); err != nil {
		t.Skipf("chflags: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(p, 0) })

	res := Fix(users, backup)
	if res.Checked != 1 || len(res.Failed) != 1 || len(res.Changed)+len(res.Skipped) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if r := res.Failed[0].Reason(); !strings.Contains(r, "其他 App") {
		t.Errorf("reason: %q (%v)", r, res.Failed[0].Err)
	}
	if err := syscall.Chflags(p, 0); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); got != sample {
		t.Errorf("content changed: %s", got)
	}
	noBackup(t, backup)
	noTempFiles(t, p)
}

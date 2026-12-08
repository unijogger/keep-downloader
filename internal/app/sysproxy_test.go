//go:build windows || darwin || linux

package app

import (
	"errors"
	"os"
	"testing"
)

// fakeSystem 把系统代理换成内存里的一个地址, 测试结束时换回真实实现。
func fakeSystem(t *testing.T, endpoint string) *string {
	t.Helper()
	ep := endpoint
	r, s, rs := readProxy, setProxy, restoreProxy
	readProxy = func() (sysProxyState, error) { return stateWithEndpoint(ep), nil }
	setProxy = func(addr string) error { ep = addr; return nil }
	restoreProxy = func(st sysProxyState) error { ep = st.endpoint(); return nil }
	t.Cleanup(func() { readProxy, setProxy, restoreProxy = r, s, rs })
	return &ep
}

const ours = "127.0.0.1:8866"

func TestSysProxyEnableDisable(t *testing.T) {
	ep := fakeSystem(t, "")
	p := newSysProxy(t.TempDir(), ours)
	if p.capturing() {
		t.Fatal("capturing before enable")
	}
	if err := p.enable(false); err != nil {
		t.Fatal(err)
	}
	if *ep != ours || !p.capturing() {
		t.Fatalf("after enable: %q", *ep)
	}
	if err := p.disable(); err != nil {
		t.Fatal(err)
	}
	if *ep != "" {
		t.Fatalf("after disable: %q", *ep)
	}
	if _, err := os.Stat(p.backupPath); !errors.Is(err, os.ErrNotExist) {
		t.Error("backup left behind")
	}
}

func TestSysProxyOtherProgram(t *testing.T) {
	ep := fakeSystem(t, "127.0.0.1:7890")
	p := newSysProxy(t.TempDir(), ours)
	var other *OtherProxyError
	if err := p.enable(false); !errors.As(err, &other) || other.Endpoint != "127.0.0.1:7890" {
		t.Fatalf("enable without force: %v", err)
	}
	if *ep != "127.0.0.1:7890" {
		t.Fatal("system proxy changed without consent")
	}
	if err := p.enable(true); err != nil || *ep != ours {
		t.Fatalf("enable with force: %v %q", err, *ep)
	}
	if err := p.disable(); err != nil || *ep != "127.0.0.1:7890" {
		t.Fatalf("restore: %v %q", err, *ep)
	}
}

func TestSysProxyLeavesOthersAlone(t *testing.T) {
	ep := fakeSystem(t, "")
	p := newSysProxy(t.TempDir(), ours)
	if err := p.enable(false); err != nil {
		t.Fatal(err)
	}
	*ep = "127.0.0.1:9999" // 另一个程序接管了系统代理
	if err := p.disable(); err != nil {
		t.Fatal(err)
	}
	if *ep != "127.0.0.1:9999" {
		t.Fatalf("overwrote another program's proxy: %q", *ep)
	}
}

func TestSysProxyRecoversAfterCrash(t *testing.T) {
	ep := fakeSystem(t, "127.0.0.1:7890")
	dir := t.TempDir()
	if err := newSysProxy(dir, ours).enable(true); err != nil {
		t.Fatal(err)
	}
	// 进程异常退出, 下次启动时用同一个数据目录恢复。
	if err := newSysProxy(dir, ours).disable(); err != nil {
		t.Fatal(err)
	}
	if *ep != "127.0.0.1:7890" {
		t.Fatalf("not restored after crash: %q", *ep)
	}
}

func TestSameEndpoint(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"localhost:8866", "127.0.0.1:8866", true},
		{"http://127.0.0.1:8866", "127.0.0.1:8866", true},
		{"127.0.0.1:7891", "127.0.0.1:8866", false},
		{"", "127.0.0.1:8866", false},
	} {
		if got := sameEndpoint(c.a, c.b); got != c.want {
			t.Errorf("sameEndpoint(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

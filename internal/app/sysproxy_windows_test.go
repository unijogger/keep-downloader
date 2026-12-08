package app

import "testing"

func stateWithEndpoint(ep string) sysProxyState {
	if ep == "" {
		return sysProxyState{}
	}
	return sysProxyState{Enable: 1, Server: ep}
}

func TestWindowsEndpoint(t *testing.T) {
	for server, want := range map[string]string{
		"127.0.0.1:7890": "127.0.0.1:7890",
		"http=127.0.0.1:7890;https=127.0.0.1:7891": "127.0.0.1:7891",
		"http=127.0.0.1:7890":                      "127.0.0.1:7890",
	} {
		if got := (sysProxyState{Enable: 1, Server: server}).endpoint(); got != want {
			t.Errorf("endpoint(%q) = %q, want %q", server, got, want)
		}
	}
	if got := (sysProxyState{Enable: 0, Server: "127.0.0.1:7890"}).endpoint(); got != "" {
		t.Errorf("disabled proxy reported %q", got)
	}
}

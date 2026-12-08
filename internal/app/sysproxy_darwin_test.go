package app

import (
	"net"
	"strconv"
	"testing"
)

func stateWithEndpoint(ep string) sysProxyState {
	svc := serviceProxy{Name: "Wi-Fi"}
	if host, port, err := net.SplitHostPort(ep); err == nil {
		p, _ := strconv.Atoi(port)
		svc.Web = proxyEntry{Enabled: true, Server: host, Port: p}
		svc.Secure = svc.Web
	}
	return sysProxyState{Services: []serviceProxy{svc}}
}

func TestParseNetworksetupEntry(t *testing.T) {
	e := parseEntry("Enabled: Yes\nServer: 127.0.0.1\nPort: 7890\nAuthenticated Proxy Enabled: 0\n")
	if !e.Enabled || e.Server != "127.0.0.1" || e.Port != 7890 {
		t.Fatalf("%+v", e)
	}
	if e := parseEntry("URL: (null)\nEnabled: No\n"); e.Enabled {
		t.Fatal("pac reported enabled")
	}
}

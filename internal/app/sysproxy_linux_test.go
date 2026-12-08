package app

import (
	"net"
	"strconv"
)

func stateWithEndpoint(ep string) sysProxyState {
	host, port, err := net.SplitHostPort(ep)
	if err != nil {
		return sysProxyState{Mode: "none"}
	}
	p, _ := strconv.Atoi(port)
	return sysProxyState{Mode: "manual", HTTPHost: host, HTTPPort: p, HTTPSHost: host, HTTPSPort: p}
}

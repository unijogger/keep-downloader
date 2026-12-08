//go:build !windows && !darwin && !linux

package app

type sysProxyState struct{}

func readSystemProxy() (sysProxyState, error) { return sysProxyState{}, errUnsupported }

func (s sysProxyState) endpoint() string { return "" }

func setSystemProxy(addr string) error { return errUnsupported }

func restoreSystemProxy(s sysProxyState) error { return errUnsupported }

func installCA(certPath string) (string, error) { return "", errUnsupported }

func openBrowser(url string) error { return errUnsupported }

func revealPath(p string) error { return errUnsupported }

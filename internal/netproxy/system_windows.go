//go:build windows

package netproxy

import (
	"net/http"
	"net/url"

	"golang.org/x/sys/windows/registry"
)

const internetSettingsPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

func systemProxy(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil, nil
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return nil, nil
	}
	if override, _, err := k.GetStringValue("ProxyOverride"); err == nil && override != "" {
		if shouldBypassWindowsProxy(override, req.URL.Hostname()) {
			return nil, nil
		}
	}
	return parseWindowsProxyServer(server, req.URL.Scheme)
}

func readSystemProxyRaw() (enabled bool, server, override string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, registry.QUERY_VALUE)
	if err != nil {
		return false, "", ""
	}
	defer k.Close()

	en, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || en == 0 {
		return false, "", ""
	}
	srv, _, err := k.GetStringValue("ProxyServer")
	if err != nil || srv == "" {
		return false, "", ""
	}
	ovr, _, _ := k.GetStringValue("ProxyOverride")
	return true, srv, ovr
}

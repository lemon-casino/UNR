//go:build !windows

package netproxy

import (
	"net/http"
	"net/url"
)

func systemProxy(*http.Request) (*url.URL, error) {
	return nil, nil
}

func readSystemProxyRaw() (enabled bool, server, override string) {
	return false, "", ""
}

package netproxy

import (
	"net"
	"net/url"
	"os"
	"strings"
)

// HostProxyStatus summarizes the currently detected host proxy configuration
// with any embedded credentials stripped so it is safe to display in UI/logs.
type HostProxyStatus struct {
	Detected   bool   `json:"detected"`
	Source     string `json:"source"` // "env" | "windows" | "none"
	DisplayURL string `json:"display_url,omitempty"`
	HTTPProxy  string `json:"http_proxy,omitempty"`
	HTTPSProxy string `json:"https_proxy,omitempty"`
	SOCKSProxy string `json:"socks_proxy,omitempty"`
	Bypass     string `json:"bypass,omitempty"`
	IsLoopback bool   `json:"is_loopback,omitempty"`
}

// SanitizeProxyURL strips userinfo credentials from u before display or logging.
func SanitizeProxyURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cp := *u
	cp.User = nil
	return cp.String()
}

// SanitizeProxyString parses raw as a proxy URL and returns a credential-free string.
func SanitizeProxyString(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return SanitizeProxyURL(u)
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// DetectHostProxy inspects environment variables and Windows system proxy
// settings and returns a credential-free summary for UI display.
func DetectHostProxy() HostProxyStatus {
	envHTTP := firstNonEmptyEnv("HTTP_PROXY", "http_proxy")
	envHTTPS := firstNonEmptyEnv("HTTPS_PROXY", "https_proxy")
	envAll := firstNonEmptyEnv("ALL_PROXY", "all_proxy")
	envNo := firstNonEmptyEnv("NO_PROXY", "no_proxy")
	if envHTTP != "" || envHTTPS != "" || envAll != "" {
		st := HostProxyStatus{
			Detected: true,
			Source:   "env",
			Bypass:   envNo,
		}
		if u, err := parseProxyURL(envHTTP, "http"); err == nil && u != nil {
			st.HTTPProxy = SanitizeProxyURL(u)
			if isLoopbackHost(u.Hostname()) {
				st.IsLoopback = true
			}
		}
		if u, err := parseProxyURL(envHTTPS, "http"); err == nil && u != nil {
			st.HTTPSProxy = SanitizeProxyURL(u)
			if isLoopbackHost(u.Hostname()) {
				st.IsLoopback = true
			}
		}
		if envAll != "" {
			if u, err := parseProxyURL(envAll, "socks5"); err == nil && u != nil {
				san := SanitizeProxyURL(u)
				if strings.HasPrefix(strings.ToLower(u.Scheme), "socks") {
					st.SOCKSProxy = san
				} else if st.HTTPProxy == "" {
					st.HTTPProxy = san
				}
				if isLoopbackHost(u.Hostname()) {
					st.IsLoopback = true
				}
			}
		}
		st.DisplayURL = firstNonEmpty(st.HTTPSProxy, st.HTTPProxy, st.SOCKSProxy)
		if st.DisplayURL != "" {
			return st
		}
	}

	if enabled, server, override := readSystemProxyRaw(); enabled && strings.TrimSpace(server) != "" {
		st := HostProxyStatus{
			Source: "windows",
			Bypass: strings.TrimSpace(override),
		}
		if u, err := parseWindowsProxyServer(server, "http"); err == nil && u != nil {
			st.HTTPProxy = SanitizeProxyURL(u)
			if isLoopbackHost(u.Hostname()) {
				st.IsLoopback = true
			}
		}
		if u, err := parseWindowsProxyServer(server, "https"); err == nil && u != nil {
			st.HTTPSProxy = SanitizeProxyURL(u)
			if isLoopbackHost(u.Hostname()) {
				st.IsLoopback = true
			}
		}
		if u, err := parseWindowsProxyServer(server, "socks"); err == nil && u != nil && strings.HasPrefix(strings.ToLower(u.Scheme), "socks") {
			st.SOCKSProxy = SanitizeProxyURL(u)
			if isLoopbackHost(u.Hostname()) {
				st.IsLoopback = true
			}
		}
		st.DisplayURL = firstNonEmpty(st.HTTPSProxy, st.HTTPProxy, st.SOCKSProxy)
		if st.DisplayURL != "" {
			st.Detected = true
			return st
		}
	}

	return HostProxyStatus{Source: "none"}
}

func parseProxyURL(raw, defaultScheme string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if !strings.Contains(raw, "://") {
		raw = defaultScheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, err
	}
	return u, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"
)

const (
	DefaultRelayPortStart = 19870
	DefaultRelayPortEnd   = 19895
)

// Relay is a localhost-only HTTP/HTTPS proxy forwarder bound to 127.0.0.1 so
// QEMU SLIRP macOS guests can reach the host's proxy via http://10.0.2.2:<port>
// without exposing the host proxy software to the LAN.
//
// Requests targeting loopback or SLIRP host gateway addresses (127.0.0.0/8,
// ::1, localhost, 10.0.2.2) are rejected with 403 Forbidden so a guest cannot
// bounce through the relay to reach host loopback services.
type Relay struct {
	mu       sync.RWMutex
	mode     string // "follow_host" | "custom"
	custom   *url.URL
	resolver func(*http.Request) (*url.URL, error)

	port     int
	listener net.Listener
	httpSrv  *http.Server
}

// NewRelay constructs a relay that follows the host's proxy by default.
func NewRelay() *Relay {
	return &Relay{
		mode:     "follow_host",
		resolver: ProxyFromEnvOrSystem,
	}
}

// Configure updates the relay's upstream mode ("follow_host" or "custom")
// live without restarting its listener.
func (r *Relay) Configure(mode, customURL string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "follow_host"
	}
	if mode != "follow_host" && mode != "custom" {
		return fmt.Errorf("invalid proxy relay mode %q", mode)
	}
	var parsed *url.URL
	if mode == "custom" {
		raw := strings.TrimSpace(customURL)
		if raw == "" {
			return fmt.Errorf("custom proxy URL is required")
		}
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid custom proxy URL %q", customURL)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
		}
		parsed = u
	}
	r.mu.Lock()
	r.mode = mode
	r.custom = parsed
	r.mu.Unlock()
	return nil
}

// Start binds the relay strictly on 127.0.0.1 (using preferredPort..DefaultRelayPortEnd,
// or an ephemeral port when preferredPort < 0).
func (r *Relay) Start(preferredPort int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listener != nil {
		return r.port, nil
	}
	var ln net.Listener
	var err error
	if preferredPort < 0 {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
	} else {
		start := preferredPort
		if start == 0 {
			start = DefaultRelayPortStart
		}
		end := max(DefaultRelayPortEnd, start)
		for p := start; p <= end; p++ {
			ln, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", p))
			if err == nil {
				break
			}
		}
		if ln == nil {
			ln, err = net.Listen("tcp4", "127.0.0.1:0")
		}
	}
	if err != nil {
		return 0, fmt.Errorf("listen proxy relay: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return 0, errors.New("unexpected relay listener addr")
	}
	r.listener = ln
	r.port = tcpAddr.Port
	r.httpSrv = &http.Server{
		Handler:           r,
		ReadHeaderTimeout: 15 * time.Second,
	}
	srv := r.httpSrv
	go func() {
		_ = srv.Serve(ln)
	}()
	return r.port, nil
}

// Port returns the active 127.0.0.1 port, or 0 if not running.
func (r *Relay) Port() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.port
}

// Close shuts down the relay listener.
func (r *Relay) Close(ctx context.Context) error {
	r.mu.Lock()
	srv := r.httpSrv
	ln := r.listener
	r.httpSrv = nil
	r.listener = nil
	r.port = 0
	r.mu.Unlock()
	if srv != nil {
		return srv.Shutdown(ctx)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (r *Relay) resolveUpstream(req *http.Request) (*url.URL, error) {
	r.mu.RLock()
	mode := r.mode
	custom := r.custom
	resolver := r.resolver
	r.mu.RUnlock()
	if mode == "custom" {
		if custom == nil {
			return nil, nil
		}
		cp := *custom
		return &cp, nil
	}
	if resolver == nil {
		resolver = ProxyFromEnvOrSystem
	}
	return resolver(req)
}

func isBlockedRelayHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "10.0.2.2" || h == "10.0.2.3" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return isBlockedRelayIP(ip)
	}
	return false
}

func isBlockedRelayIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 127 || ip4[0] == 0 {
			return true
		}
		// QEMU SLIRP host/DNS loopback aliases.
		if ip4[0] == 10 && ip4[1] == 0 && ip4[2] == 2 && (ip4[3] == 2 || ip4[3] == 3) {
			return true
		}
		return false
	}
	return ip.IsLoopback() || ip.IsUnspecified()
}

func dialDirectSafe(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if isBlockedRelayHost(host) {
		return nil, errors.New("loopback target blocked")
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var allowed []net.IP
	for _, ip := range ips {
		if !isBlockedRelayIP(ip) {
			allowed = append(allowed, ip)
		}
	}
	if len(allowed) == 0 {
		return nil, errors.New("loopback target blocked")
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range allowed {
		conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// ServeHTTP handles standard HTTP proxy requests and HTTPS CONNECT tunnels.
func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodConnect {
		r.handleConnect(w, req)
		return
	}
	r.handleHTTP(w, req)
}

func (r *Relay) handleConnect(w http.ResponseWriter, req *http.Request) {
	target := strings.TrimSpace(req.Host)
	if target == "" {
		http.Error(w, "missing CONNECT target", http.StatusBadRequest)
		return
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || port == "" {
		http.Error(w, "invalid CONNECT target", http.StatusBadRequest)
		return
	}
	if isBlockedRelayHost(host) {
		http.Error(w, "loopback target blocked", http.StatusForbidden)
		return
	}

	probeReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Scheme: "https", Host: target},
		Host:   target,
	}
	upstream, err := r.resolveUpstream(probeReq)
	if err != nil {
		http.Error(w, "upstream proxy resolution failed", http.StatusBadGateway)
		return
	}

	upConn, err := dialConnectUpstream(req.Context(), upstream, target)
	if err != nil {
		if strings.Contains(err.Error(), "loopback target blocked") {
			http.Error(w, "loopback target blocked", http.StatusForbidden)
			return
		}
		http.Error(w, "proxy upstream failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, bufRW, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	defer clientConn.Close()
	defer upConn.Close()

	if _, err := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	// Drain any buffered bytes already read from the client before raw splice.
	if bufRW != nil && bufRW.Reader.Buffered() > 0 {
		if _, err := io.CopyN(upConn, bufRW.Reader, int64(bufRW.Reader.Buffered())); err != nil {
			return
		}
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, clientConn)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upConn)
		if tc, ok := clientConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
}

func dialConnectUpstream(ctx context.Context, upstream *url.URL, target string) (net.Conn, error) {
	if upstream == nil {
		return dialDirectSafe(ctx, "tcp", target)
	}
	scheme := strings.ToLower(upstream.Scheme)
	switch scheme {
	case "socks5", "socks5h":
		baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		dialer, err := xproxy.FromURL(upstream, baseDialer)
		if err != nil {
			return nil, err
		}
		if cd, ok := dialer.(xproxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", target)
		}
		return dialer.Dial("tcp", target)
	case "http", "https":
		baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		var conn net.Conn
		var err error
		if scheme == "https" {
			conn, err = (&tls.Dialer{NetDialer: baseDialer}).DialContext(ctx, "tcp", upstream.Host)
		} else {
			conn, err = baseDialer.DialContext(ctx, "tcp", upstream.Host)
		}
		if err != nil {
			return nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
		if upstream.User != nil {
			creds := upstream.User.Username()
			if pw, ok := upstream.User.Password(); ok {
				creds += ":" + pw
			}
			b.WriteString("Proxy-Authorization: Basic ")
			b.WriteString(base64.StdEncoding.EncodeToString([]byte(creds)))
			b.WriteString("\r\n")
		}
		b.WriteString("\r\n")
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		if _, err := io.WriteString(conn, b.String()); err != nil {
			_ = conn.Close()
			return nil, err
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		_ = resp.Body.Close()
		_ = conn.SetDeadline(time.Time{})
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, fmt.Errorf("upstream CONNECT rejected with %s", resp.Status)
		}
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: conn, r: br}, nil
		}
		return conn, nil
	default:
		return nil, fmt.Errorf("unsupported upstream proxy scheme %q", upstream.Scheme)
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func (r *Relay) handleHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL == nil || !req.URL.IsAbs() || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		http.Error(w, "lemon-unr proxy relay expects an absolute http(s) proxy request", http.StatusBadRequest)
		return
	}
	if isBlockedRelayHost(req.URL.Hostname()) {
		http.Error(w, "loopback target blocked", http.StatusForbidden)
		return
	}
	upstream, err := r.resolveUpstream(req)
	if err != nil {
		http.Error(w, "upstream proxy resolution failed", http.StatusBadGateway)
		return
	}

	outReq := req.Clone(req.Context())
	outReq.RequestURI = ""
	stripHopByHopHeaders(outReq.Header)

	tr := buildRelayTransport(upstream)
	defer tr.CloseIdleConnections()

	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		if strings.Contains(err.Error(), "loopback target blocked") {
			http.Error(w, "loopback target blocked", http.StatusForbidden)
			return
		}
		http.Error(w, "proxy request failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	stripHopByHopHeaders(resp.Header)
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func buildRelayTransport(upstream *url.URL) *http.Transport {
	tr := &http.Transport{
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
	}
	if upstream == nil {
		tr.DialContext = dialDirectSafe
		return tr
	}
	scheme := strings.ToLower(upstream.Scheme)
	if scheme == "socks5" || scheme == "socks5h" {
		baseDialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		if d, err := xproxy.FromURL(upstream, baseDialer); err == nil {
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if cd, ok := d.(xproxy.ContextDialer); ok {
					return cd.DialContext(ctx, network, addr)
				}
				return d.Dial(network, addr)
			}
			return tr
		}
	}
	tr.Proxy = http.ProxyURL(upstream)
	tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return tr
}

var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Proxy-Connection",
	"Te",
	"Trailers",
	"Transfer-Encoding",
	"Upgrade",
}

func stripHopByHopHeaders(h http.Header) {
	if connHdr := h.Get("Connection"); connHdr != "" {
		for _, field := range strings.Split(connHdr, ",") {
			if f := strings.TrimSpace(field); f != "" {
				h.Del(f)
			}
		}
	}
	for _, k := range hopByHopHeaders {
		h.Del(k)
	}
}

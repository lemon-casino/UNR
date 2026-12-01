package netproxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDetectHostProxySanitizesCredentials(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://alice:secret@127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")

	st := DetectHostProxy()
	if !st.Detected || st.Source != "env" || !st.IsLoopback {
		t.Fatalf("unexpected status: %+v", st)
	}
	if strings.Contains(st.DisplayURL, "secret") || strings.Contains(st.HTTPProxy, "alice") {
		t.Fatalf("credentials leaked in status: %+v", st)
	}
	if st.DisplayURL != "http://127.0.0.1:7890" {
		t.Fatalf("DisplayURL = %q, want http://127.0.0.1:7890", st.DisplayURL)
	}
}

func TestRelayBlocksLoopbackTargets(t *testing.T) {
	r := NewRelay()
	port, err := r.Start(-1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	relayURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(relayURL)},
		Timeout:   3 * time.Second,
	}

	for _, target := range []string{
		"http://127.0.0.1:19847/v1/ping",
		"http://localhost:8080/",
		"http://10.0.2.2:19847/v1/ping",
	} {
		resp, err := client.Get(target)
		if err != nil {
			t.Fatalf("GET %s error: %v", target, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET %s status = %d, want 403", target, resp.StatusCode)
		}
	}

	// CONNECT to 127.0.0.1 must also be blocked with 403.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT 127.0.0.1:2222 HTTP/1.1\r\nHost: 127.0.0.1:2222\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CONNECT 127.0.0.1 status = %d, want 403", resp.StatusCode)
	}
}

func TestRelayForwardsHTTPAndConnectViaUpstreamProxy(t *testing.T) {
	// Mock upstream HTTP proxy that accepts both GET http://example.test/... and CONNECT example.test:443.
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodConnect {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			c, _, err := hj.Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
			buf := make([]byte, 4)
			if _, err := io.ReadFull(c, buf); err == nil && string(buf) == "PING" {
				_, _ = io.WriteString(c, "PONG")
			}
			return
		}
		w.Header().Set("X-Via", "mock-upstream")
		_, _ = io.WriteString(w, "hello:"+req.URL.String())
	}))
	defer upstreamSrv.Close()

	r := NewRelay()
	if err := r.Configure("custom", upstreamSrv.URL); err != nil {
		t.Fatal(err)
	}
	port, err := r.Start(-1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	relayURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(relayURL)},
		Timeout:   3 * time.Second,
	}

	resp, err := client.Get("http://example.test/brew")
	if err != nil {
		t.Fatalf("HTTP via relay: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello:http://example.test/brew" || resp.Header.Get("X-Via") != "mock-upstream" {
		t.Fatalf("unexpected HTTP relay response: %d %q %q", resp.StatusCode, string(body), resp.Header.Get("X-Via"))
	}

	// Verify HTTPS CONNECT tunnel through upstream proxy.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT example.test:443 HTTP/1.1\r\nHost: example.test:443\r\n\r\n")
	br := bufio.NewReader(conn)
	cResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("CONNECT response: %v", err)
	}
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", cResp.StatusCode)
	}
	_, _ = io.WriteString(conn, "PING")
	got := make([]byte, 4)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "PONG" {
		t.Fatalf("tunnel reply = %q, %v", string(got), err)
	}
}

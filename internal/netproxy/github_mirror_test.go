package netproxy

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestRewriteGitHubMirrorURL(t *testing.T) {
	cfg, err := (GitHubMirrorConfig{Enabled: true, URL: "https://gh-proxy.org/"}).Normalize()
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	for _, tc := range []struct {
		raw      string
		want     string
		wantHit  bool
	}{
		{
			raw:     "https://github.com/lemon-casino/UNR/releases/download/v0.4.3/SHA256SUMS.txt",
			want:    "https://gh-proxy.org/https://github.com/lemon-casino/UNR/releases/download/v0.4.3/SHA256SUMS.txt",
			wantHit: true,
		},
		{
			raw:     "https://raw.githubusercontent.com/lemon-casino/UNR/main/README.md",
			want:    "https://gh-proxy.org/https://raw.githubusercontent.com/lemon-casino/UNR/main/README.md",
			wantHit: true,
		},
		{
			raw:     "https://api.github.com/repos/lemon-casino/UNR/releases",
			want:    "https://api.github.com/repos/lemon-casino/UNR/releases",
			wantHit: false,
		},
		{
			raw:     "https://github.com/login/oauth/authorize",
			want:    "https://github.com/login/oauth/authorize",
			wantHit: false,
		},
	} {
		got := RewriteGitHubURLWith(cfg, tc.raw)
		hit := got != tc.raw
		if hit != tc.wantHit || got != tc.want {
			t.Fatalf("RewriteGitHubURLWith(%q) = (%q, %v), want (%q, %v)", tc.raw, got, hit, tc.want, tc.wantHit)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWrapRoundTripperFallsBackDirectOnMirror5xx(t *testing.T) {
	prev := GetGitHubMirrorConfig()
	SetGitHubMirrorConfig(GitHubMirrorConfig{Enabled: true, URL: "https://gh-proxy.org"})
	t.Cleanup(func() { SetGitHubMirrorConfig(prev) })

	var seen []string
	rt := WrapRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.URL.String())
		if strings.HasPrefix(req.URL.Host, "gh-proxy.org") {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Body:       io.NopCloser(strings.NewReader("mirror error")),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	}))

	req, err := http.NewRequest(http.MethodGet, "https://github.com/lemon-casino/UNR/raw/main/README.md", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(seen) != 2 {
		t.Fatalf("status=%d seen=%v, want 200 after mirror fallback", resp.StatusCode, seen)
	}
}

func TestIsDisallowedPublicIP(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.5", "169.254.169.254", "::1", "fe80::1", "100.64.0.1"} {
		if !IsDisallowedPublicIP(net.ParseIP(raw)) {
			t.Fatalf("expected %s to be disallowed for public dial", raw)
		}
	}
	if IsDisallowedPublicIP(net.ParseIP("1.1.1.1")) {
		t.Fatal("1.1.1.1 should be allowed as public IP")
	}
}

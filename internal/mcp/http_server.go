package mcp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultHTTPPort  = 17865
	maxHTTPBodyBytes = 8 << 20
)

// HTTPServer exposes a Lemon-UNR MCP Server over local loopback Streamable HTTP
// (strictly 127.0.0.1, Bearer Token authenticated, Origin-checked against DNS
// rebinding).
type HTTPServer struct {
	srv      *Server
	token    string
	listener net.Listener
	httpSrv  *http.Server
	addr     string

	mu       sync.Mutex
	sessions map[string]time.Time
}

// GenerateToken produces a 256-bit random hex Bearer token.
func GenerateToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// StartHTTP binds a Streamable HTTP MCP endpoint strictly on 127.0.0.1:<port>.
// Passing port 0 selects an available ephemeral loopback port.
func StartHTTP(srv *Server, port int, token string) (*HTTPServer, error) {
	if srv == nil {
		return nil, errors.New("MCP server is nil")
	}
	token = strings.TrimSpace(token)
	if len(token) < 16 {
		return nil, errors.New("MCP HTTP Bearer token must be at least 16 characters")
	}
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("invalid MCP HTTP port %d", port)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("listen on 127.0.0.1:%d: %w", port, err)
	}
	h := &HTTPServer{
		srv:      srv,
		token:    token,
		listener: ln,
		addr:     ln.Addr().String(),
		sessions: make(map[string]time.Time),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", h.handleMCP)
	h.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = h.httpSrv.Serve(ln)
	}()
	return h, nil
}

// Addr returns the bound host:port (always 127.0.0.1:<port>).
func (h *HTTPServer) Addr() string {
	if h == nil {
		return ""
	}
	return h.addr
}

// EndpointURL returns the full Streamable HTTP URL (http://127.0.0.1:<port>/mcp).
func (h *HTTPServer) EndpointURL() string {
	if h == nil || h.addr == "" {
		return ""
	}
	return "http://" + h.addr + "/mcp"
}

// Close gracefully shuts down the HTTP server.
func (h *HTTPServer) Close(ctx context.Context) error {
	if h == nil || h.httpSrv == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	return h.httpSrv.Shutdown(ctx)
}

func (h *HTTPServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !isAllowedLoopbackOrigin(r.Header.Get("Origin")) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if !h.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="lemon-unr-mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		if sid != "" {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		// We operate in stateless/direct JSON response mode for Streamable HTTP.
		http.Error(w, "method not allowed: use POST /mcp", http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	body = bytesTrimSpace(body)
	if len(body) == 0 || !json.Valid(body) {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	var peek struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(body, &peek)

	reqCtx := WithProtocolVersion(r.Context(), r.Header.Get("MCP-Protocol-Version"))
	reqProto := requestProtocolVersion(reqCtx, peek.Params)
	reply, err := h.srv.Handle(reqCtx, json.RawMessage(body))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	respProto := defaultLegacyProtocolVersion
	switch {
	case peek.Method == "server/discover" || isModernProtocol(reqProto):
		respProto = modernProtocolVersion
	case peek.Method == "initialize":
		respProto = negotiateLegacyProtocolVersion(peek.Params)
	case reqProto != "":
		respProto = reqProto
	}
	w.Header().Set("MCP-Protocol-Version", respProto)
	if peek.Method == "initialize" {
		sid := newOpaqueID("mcp")
		h.mu.Lock()
		if len(h.sessions) > 64 {
			clear(h.sessions)
		}
		h.sessions[sid] = time.Now()
		h.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", sid)
	} else if sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id")); sid != "" {
		w.Header().Set("Mcp-Session-Id", sid)
	}

	if len(reply) == 0 || string(reply) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(reply)
}

func (h *HTTPServer) authorized(header string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	return subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) == 1
}

// isAllowedLoopbackOrigin rejects cross-origin browser requests while allowing
// native MCP clients (empty Origin) and explicit loopback origins.
func isAllowedLoopbackOrigin(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// Package mcp implements the Lemon-UNR MCP service, providing dual-era MCP
// (2026-07-28 server/discover + 2025-11-25/2025-06-18/2025-03-26/2024-11-05)
// over stdio and optional local loopback Streamable HTTP for VM lifecycle,
// desktop automation, Guest Tools collaboration, SSH/SFTP, and isolated CoW
// test runs.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	modernProtocolVersion        = "2026-07-28"
	defaultLegacyProtocolVersion = "2025-11-25"
	protocolVersion              = defaultLegacyProtocolVersion
	metaKeyProtocolVersion       = "io.modelcontextprotocol/protocolVersion"
	metaKeyServerInfo            = "io.modelcontextprotocol/serverInfo"
	// serverInstructions stays well under LCode's 512-char instruction budget so
	// models receive full operational guidance without truncation.
	serverInstructions = "Lemon-UNR controls local macOS, Linux, and Android VMs on Windows. Call vm_list first; each VM requires 'Allow AI to access this VM' in VM Settings -> Collaboration. Use vm_pause/vm_unpause for instant 0%-CPU RAM pause, guest_exec/guest_put/guest_get (SSH) or guest_deliver_files for macOS/Linux, ios_sim_* for macOS Xcode iOS Simulator, and adb_* for Android. Use computer/computer_batch/wait_for_screen for GUI (<=200 KiB), vm_attach_iso/vm_eject_iso for ISOs, and session_create for CoW."
)

var supportedLegacyProtocolVersions = []string{
	"2025-11-25",
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

type contextKeyProtocolVersion struct{}

// WithProtocolVersion attaches an HTTP MCP-Protocol-Version header hint to ctx
// so Handle can apply 2026-07-28 framing even when params._meta is omitted.
func WithProtocolVersion(ctx context.Context, ver string) context.Context {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return ctx
	}
	return context.WithValue(ctx, contextKeyProtocolVersion{}, ver)
}

func isModernProtocol(ver string) bool {
	return strings.TrimSpace(ver) >= modernProtocolVersion
}

func requestProtocolVersion(ctx context.Context, rawParams json.RawMessage) string {
	if len(rawParams) > 0 {
		var envelope struct {
			Meta map[string]any `json:"_meta"`
		}
		if json.Unmarshal(rawParams, &envelope) == nil && envelope.Meta != nil {
			if v, ok := envelope.Meta[metaKeyProtocolVersion].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	if ctx != nil {
		if v, ok := ctx.Value(contextKeyProtocolVersion{}).(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func negotiateLegacyProtocolVersion(rawParams json.RawMessage) string {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(rawParams) > 0 && json.Unmarshal(rawParams, &params) == nil {
		requested := strings.TrimSpace(params.ProtocolVersion)
		for _, v := range supportedLegacyProtocolVersions {
			if requested == v {
				return v
			}
		}
	}
	return defaultLegacyProtocolVersion
}

func isReadOnlyTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "host_info",
		"vm_list",
		"vm_get",
		"vm_stats",
		"vm_logs",
		"guest_status",
		"shared_folder_list",
		"snapshot_list",
		"session_list",
		"wait_for_screen",
		"guest_public_key",
		"guest_wait_ready",
		"guest_logs",
		"adb_status",
		"ios_sim_list",
		"ios_sim_screenshot",
		"test_wait",
		"test_status",
		"test_logs",
		"test_result":
		return true
	default:
		return false
	}
}

// Host bridges MCP tools into the permission-checked Lemon-UNR Host API.
type Host interface {
	Call(ctx context.Context, method string, params any, out any) error
}

type Server struct {
	host    Host
	version string
	callMu  sync.Mutex
	callsMu sync.Mutex
	calls   map[string]context.CancelFunc
	guest   *guestSSH
	root    string
	state   *agentState
	screens *screenCache
	adbRun  adbCommandRunner
	simRun  iosSimStreamRunner
	logFn   func(string)
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type hostReply struct {
	Data         string `json:"data"`
	MIMEType     string `json:"mime_type"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	SourceWidth  int    `json:"source_width"`
	SourceHeight int    `json:"source_height"`
	Blank        bool   `json:"blank"`
	Characters   int    `json:"characters"`
	VMs          []any  `json:"vms"`
	OK           bool   `json:"ok"`
	Fullscreen   bool   `json:"fullscreen"`
	Text         string `json:"text"`
}

// New creates a Lemon-UNR MCP server storing SSH keys, pins, and run logs
// inside dataDir.
func New(dataDir, serverVersion string, logFn func(string)) *Server {
	root := filepath.Clean(strings.TrimSpace(dataDir))
	if root == "" || root == "." {
		root = "."
	}
	if strings.TrimSpace(serverVersion) == "" {
		serverVersion = "0.2.13"
	}
	return &Server{
		version: serverVersion,
		guest:   newGuestSSH(root),
		root:    root,
		state:   newAgentState(root),
		calls:   make(map[string]context.CancelFunc),
		screens: newScreenCache(),
		logFn:   logFn,
	}
}

func (s *Server) BindHost(host Host) { s.host = host }

// Close cancels in-flight MCP requests and background test runs.
func (s *Server) Close() {
	s.callsMu.Lock()
	for id, cancel := range s.calls {
		if cancel != nil {
			cancel()
		}
		delete(s.calls, id)
	}
	s.callsMu.Unlock()
	if s.state != nil {
		s.state.mu.Lock()
		for _, run := range s.state.runs {
			run.mu.Lock()
			cancel := run.Cancel
			run.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		}
		s.state.mu.Unlock()
	}
}

func (s *Server) logToolCall(name string, dur time.Duration, status string) {
	if s.logFn != nil {
		s.logFn(fmt.Sprintf("tools/call %s %dms %s", name, dur.Milliseconds(), status))
	}
}

func (s *Server) Handle(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "invalid JSON-RPC request"}})
	}
	if len(req.ID) == 0 {
		if req.Method == "notifications/cancelled" {
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(req.Params, &params) == nil && validRequestID(params.RequestID) {
				s.cancelRequest(params.RequestID)
			}
		}
		return json.RawMessage("null"), nil
	}
	if !validRequestID(req.ID) {
		return marshal(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32600, Message: "request id must be a string or number"}})
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Method == "tools/call" || req.Method == "resources/read" {
		requestCtx, cancel, ok := s.beginRequest(ctx, req.ID)
		if !ok {
			return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "request id is already active"}})
		}
		defer s.finishRequest(req.ID, cancel)
		ctx = requestCtx
		needsSerialLock := req.Method == "tools/call"
		if needsSerialLock {
			var toolPeek struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(req.Params, &toolPeek) == nil && isReadOnlyTool(toolPeek.Name) {
				needsSerialLock = false
			}
		}
		if needsSerialLock {
			s.callMu.Lock()
			defer s.callMu.Unlock()
		}
		if err := ctx.Err(); err != nil {
			return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32800, Message: "request cancelled"}})
		}
	}
	modern := req.Method == "server/discover" || isModernProtocol(requestProtocolVersion(ctx, req.Params))
	result, err := s.dispatch(ctx, req.Method, req.Params)
	if ctx.Err() != nil {
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32800, Message: "request cancelled"}})
	}
	if err != nil {
		code := -32000
		if errors.Is(err, errUnknownMethod) {
			code = -32601
		}
		if errors.Is(err, errInvalidParams) {
			code = -32602
		}
		if errors.Is(err, context.Canceled) {
			code = -32800
		}
		return marshal(response{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: code, Message: err.Error()}})
	}
	if modern {
		result = s.wrapModernResult(req.Method, result)
	}
	return marshal(response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func validRequestID(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	switch value.(type) {
	case string, json.Number:
		return true
	default:
		return false
	}
}

func (s *Server) beginRequest(parent context.Context, id json.RawMessage) (context.Context, context.CancelFunc, bool) {
	requestCtx, cancel := context.WithCancel(parent)
	key := string(id)
	s.callsMu.Lock()
	defer s.callsMu.Unlock()
	if _, exists := s.calls[key]; exists {
		cancel()
		return nil, nil, false
	}
	s.calls[key] = cancel
	return requestCtx, cancel, true
}

func (s *Server) finishRequest(id json.RawMessage, cancel context.CancelFunc) {
	key := string(id)
	s.callsMu.Lock()
	delete(s.calls, key)
	s.callsMu.Unlock()
	cancel()
}

func (s *Server) cancelRequest(id json.RawMessage) {
	s.callsMu.Lock()
	cancel := s.calls[string(id)]
	s.callsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

var (
	errUnknownMethod = errors.New("unknown MCP method")
	errInvalidParams = errors.New("invalid MCP parameters")
)

func (s *Server) serverInfoMap() map[string]any {
	return map[string]any{
		"name":    "lemon-unr-mcp",
		"version": s.version,
	}
}

func (s *Server) capabilitiesMap() map[string]any {
	return map[string]any{
		"tools":     map[string]any{"listChanged": false},
		"resources": map[string]any{"subscribe": false, "listChanged": false},
	}
}

func (s *Server) wrapModernResult(method string, result any) any {
	src, ok := result.(map[string]any)
	if !ok {
		return result
	}
	out := make(map[string]any, len(src)+4)
	for k, v := range src {
		out[k] = v
	}
	if _, exists := out["resultType"]; !exists {
		out["resultType"] = "complete"
	}
	meta := map[string]any{}
	if existing, ok := out["_meta"].(map[string]any); ok {
		for k, v := range existing {
			meta[k] = v
		}
	}
	meta[metaKeyServerInfo] = s.serverInfoMap()
	out["_meta"] = meta

	// MCP 2026-07-28 CacheableResult (SEP-2549) requires ttlMs and cacheScope.
	switch method {
	case "server/discover", "tools/list", "resources/templates/list":
		if _, exists := out["ttlMs"]; !exists {
			out["ttlMs"] = 30000
		}
		if _, exists := out["cacheScope"]; !exists {
			out["cacheScope"] = "private"
		}
	case "resources/list":
		if _, exists := out["ttlMs"]; !exists {
			out["ttlMs"] = 5000
		}
		if _, exists := out["cacheScope"]; !exists {
			out["cacheScope"] = "private"
		}
	case "resources/read":
		if _, exists := out["ttlMs"]; !exists {
			out["ttlMs"] = 0
		}
		if _, exists := out["cacheScope"]; !exists {
			out["cacheScope"] = "private"
		}
	}
	return out
}

func (s *Server) dispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "server/discover":
		return map[string]any{
			"ttlMs":             30000,
			"cacheScope":        "private",
			"supportedVersions": []string{modernProtocolVersion},
			"capabilities":      s.capabilitiesMap(),
			"instructions":      serverInstructions,
		}, nil
	case "initialize":
		return map[string]any{
			"protocolVersion": negotiateLegacyProtocolVersion(raw),
			"capabilities":    s.capabilitiesMap(),
			"serverInfo":      s.serverInfoMap(),
			"instructions":    serverInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": toolCatalog}, nil
	case "resources/list":
		return s.listResources(ctx)
	case "resources/templates/list":
		return map[string]any{
			"resourceTemplates": []map[string]any{
				{"uriTemplate": "lemon-unr://vm/{vm}/screen", "name": "VM screen", "description": "Current display capture of an authorized VM", "mimeType": "image/jpeg"},
				{"uriTemplate": "lemon-unr://vm/{vm}/info", "name": "VM info", "description": "State, Guest Tools, SSH, and capability summary for an authorized VM", "mimeType": "application/json"},
				{"uriTemplate": "lemon-unr://vm/{vm}/logs/qemu", "name": "VM QEMU log", "description": "Trailing QEMU log of an authorized VM", "mimeType": "text/plain"},
				{"uriTemplate": "lemon-unr://vm/{vm}/logs/serial", "name": "VM serial log", "description": "Trailing macOS serial console log of an authorized VM", "mimeType": "text/plain"},
			},
		}, nil
	case "tools/call":
		return s.callTool(ctx, raw)
	case "resources/read":
		return s.readResource(ctx, raw)
	default:
		return nil, fmt.Errorf("%w: %s", errUnknownMethod, method)
	}
}

func (s *Server) callTool(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("%w: tool name is required", errInvalidParams)
	}
	if s.host == nil {
		s.logToolCall(req.Name, 0, "error")
		return toolError("Lemon-UNR host is unavailable"), nil
	}
	started := time.Now()
	result, err := s.invoke(ctx, req.Name, req.Arguments)
	dur := time.Since(started)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			s.logToolCall(req.Name, dur, "timeout")
		} else {
			s.logToolCall(req.Name, dur, "error")
		}
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return toolError(err.Error()), nil
	}
	status := "ok"
	if m, ok := result.(map[string]any); ok {
		if isErr, _ := m["isError"].(bool); isErr {
			status = "error"
		}
		if items, ok := m["content"].([]any); ok {
			for _, it := range items {
				if entry, ok := it.(map[string]any); ok {
					if txt, _ := entry["text"].(string); strings.Contains(txt, "timed_out=true") {
						status = "timeout"
					}
				}
			}
		}
	}
	s.logToolCall(req.Name, dur, status)
	return result, nil
}

func toolError(message string) map[string]any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": message}}}
}

func (s *Server) invoke(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	switch name {
	case "host_info":
		var out map[string]any
		if err := s.host.Call(ctx, "host/info", nil, &out); err != nil {
			return nil, err
		}
		return textResult(out), nil
	case "vm_list":
		var out hostReply
		if err := s.host.Call(ctx, "host/vm.list", nil, &out); err != nil {
			return nil, err
		}
		return textResult(out.VMs), nil
	case "vm_get":
		return s.forwardVMCall(ctx, "host/vm.get", raw)
	case "vm_start":
		return s.vmStart(ctx, raw)
	case "vm_shutdown":
		return s.forwardVMOK(ctx, "host/vm.shutdown", raw)
	case "vm_restart":
		return s.forwardVMOK(ctx, "host/vm.restart", raw)
	case "vm_force_stop":
		return s.forwardVMOK(ctx, "host/vm.forceStop", raw)
	case "vm_suspend":
		return s.forwardVMOK(ctx, "host/vm.suspend", raw)
	case "vm_resume":
		return s.forwardVMOK(ctx, "host/vm.resume", raw)
	case "vm_pause":
		return s.forwardVMCall(ctx, "host/vm.pause", raw)
	case "vm_unpause":
		return s.forwardVMCall(ctx, "host/vm.unpause", raw)
	case "vm_stats":
		return s.forwardVMCall(ctx, "host/vm.stats", raw)
	case "vm_logs":
		var args struct {
			VM        string `json:"vm"`
			Serial    bool   `json:"serial"`
			TailBytes int    `json:"tail_bytes"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.VM) == "" {
			return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
		}
		var out map[string]any
		if err := s.host.Call(ctx, "host/vm.logs", args, &out); err != nil {
			return nil, err
		}
		return textResult(out), nil
	case "vm_focus_window":
		return s.forwardVMOK(ctx, "host/vm.focus", raw)
	case "vm_toggle_fullscreen":
		return s.forwardVMCall(ctx, "host/vm.fullscreen", raw)
	case "vm_attach_iso":
		var args struct {
			VM      string `json:"vm"`
			ISOPath string `json:"iso_path"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.VM) == "" || strings.TrimSpace(args.ISOPath) == "" {
			return nil, fmt.Errorf("%w: vm and iso_path are required", errInvalidParams)
		}
		var out map[string]any
		if err := s.host.Call(ctx, "host/vm.attachISO", args, &out); err != nil {
			return nil, err
		}
		return textResult(out), nil
	case "vm_eject_iso":
		return s.forwardVMCall(ctx, "host/vm.ejectISO", raw)
	case "vm_unlock":
		return s.vmUnlock(ctx, raw)
	case "guest_status":
		return s.forwardVMCall(ctx, "host/guest.status", raw)
	case "guest_deliver_files":
		var args struct {
			VM    string   `json:"vm"`
			Paths []string `json:"paths"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.VM) == "" || len(args.Paths) == 0 {
			return nil, fmt.Errorf("%w: vm and paths are required", errInvalidParams)
		}
		var out map[string]any
		if err := s.host.Call(ctx, "host/guest.deliverFiles", args, &out); err != nil {
			return nil, err
		}
		return textResult(out), nil
	case "shared_folder_list":
		return s.forwardVMCall(ctx, "host/guest.sharedFolders", raw)
	case "computer":
		return s.computer(ctx, raw)
	case "computer_batch":
		return s.computerBatch(ctx, raw)
	case "wait_for_screen":
		return s.waitForScreen(ctx, raw)
	case "guest_public_key":
		var args struct {
			VM string `json:"vm"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.VM) == "" {
			return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
		}
		key, err := s.guest.PublicKey()
		if err != nil {
			return nil, err
		}
		return textResult(map[string]any{
			"public_key":   strings.TrimSpace(key),
			"instructions": "Add this key as one line in the guest account's ~/.ssh/authorized_keys. The private key remains in the Lemon-UNR MCP data directory.",
		}), nil
	case "guest_wait_ready":
		var args struct {
			VM        string `json:"vm"`
			TimeoutMS int    `json:"timeout_ms"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		address, username, err := s.guestAddress(ctx, args.VM)
		if err != nil {
			return nil, err
		}
		if args.TimeoutMS == 0 {
			args.TimeoutMS = 10000
		}
		if args.TimeoutMS < 1 || args.TimeoutMS > 30000 {
			return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 30000", errInvalidParams)
		}
		result, err := s.guest.WaitReady(ctx, args.VM, address, username, time.Duration(args.TimeoutMS)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		if result["trust_required"] == true {
			publicKey, keyErr := s.guest.PublicKey()
			if keyErr != nil {
				return nil, keyErr
			}
			result["plugin_public_key"] = strings.TrimSpace(publicKey)
		}
		return textResult(result), nil
	case "guest_trust_host":
		var args struct {
			VM          string `json:"vm"`
			Fingerprint string `json:"fingerprint"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		address, _, err := s.guestAddress(ctx, args.VM)
		if err != nil {
			return nil, err
		}
		if args.Fingerprint == "" {
			return nil, fmt.Errorf("%w: fingerprint is required", errInvalidParams)
		}
		if err := s.guest.TrustHostKeyContext(ctx, args.VM, address, args.Fingerprint); err != nil {
			return nil, err
		}
		return textResult(map[string]any{"trusted": true, "fingerprint": args.Fingerprint}), nil
	case "guest_exec":
		var args struct {
			VM        string            `json:"vm"`
			Command   string            `json:"command"`
			CWD       string            `json:"cwd"`
			Env       map[string]string `json:"env"`
			TimeoutMS int               `json:"timeout_ms"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		address, username, err := s.guestAddress(ctx, args.VM)
		if err != nil {
			return nil, err
		}
		if args.TimeoutMS == 0 {
			args.TimeoutMS = 900000
		}
		result, err := s.guest.Exec(ctx, args.VM, address, username, args.Command, args.CWD, args.Env, time.Duration(args.TimeoutMS)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return textResult(result), nil
	case "guest_put":
		var args struct {
			VM         string `json:"vm"`
			LocalPath  string `json:"local_path"`
			RemotePath string `json:"remote_path"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		address, username, err := s.guestAddress(ctx, args.VM)
		if err != nil {
			return nil, err
		}
		result, err := s.guest.Put(ctx, args.VM, address, username, args.LocalPath, args.RemotePath)
		if err != nil {
			return nil, err
		}
		return textResult(result), nil
	case "guest_get":
		var args struct {
			VM         string `json:"vm"`
			RemotePath string `json:"remote_path"`
			LocalPath  string `json:"local_path"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		address, username, err := s.guestAddress(ctx, args.VM)
		if err != nil {
			return nil, err
		}
		result, err := s.guest.Get(ctx, args.VM, address, username, args.RemotePath, args.LocalPath)
		if err != nil {
			return nil, err
		}
		return textResult(result), nil
	case "guest_logs":
		var args struct {
			LogID  string `json:"log_id"`
			Offset int64  `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		result, err := s.guest.ReadLog(args.LogID, args.Offset, args.Limit)
		if err != nil {
			return nil, err
		}
		return textResult(result), nil
	case "adb_status":
		return s.adbStatus(ctx, raw)
	case "adb_shell":
		return s.adbShell(ctx, raw)
	case "adb_push":
		return s.adbPush(ctx, raw)
	case "adb_pull":
		return s.adbPull(ctx, raw)
	case "adb_install":
		return s.adbInstall(ctx, raw)
	case "ios_sim_list":
		return s.iosSimList(ctx, raw)
	case "ios_sim_boot":
		return s.iosSimBoot(ctx, raw)
	case "ios_sim_install":
		return s.iosSimInstall(ctx, raw)
	case "ios_sim_launch":
		return s.iosSimLaunch(ctx, raw)
	case "ios_sim_screenshot":
		return s.iosSimScreenshot(ctx, raw)
	case "session_create":
		var args struct {
			VM           string `json:"vm"`
			BaseSnapshot string `json:"base_snapshot"`
			Isolation    string `json:"isolation"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		result, err := s.createSession(ctx, args.VM, args.BaseSnapshot, args.Isolation)
		if err != nil {
			return nil, err
		}
		return textResult(result), nil
	case "session_list":
		return textResult(map[string]any{"sessions": s.listSessions()}), nil
	case "session_dispose":
		var args struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeArguments(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.SessionID) == "" {
			return nil, fmt.Errorf("%w: session_id is required", errInvalidParams)
		}
		if err := s.disposeSession(ctx, args.SessionID); err != nil {
			return nil, err
		}
		return textResult(map[string]any{"ok": true}), nil
	case "snapshot_list", "snapshot_create", "snapshot_restore", "snapshot_delete":
		return s.snapshotTool(ctx, name, raw)
	case "test_run":
		return s.startTestRun(ctx, raw)
	case "test_wait":
		return s.waitTestRun(ctx, raw)
	case "test_status":
		return s.statusTestRun(raw)
	case "test_logs":
		return s.logsTestRun(raw)
	case "test_result":
		return s.resultTestRun(raw)
	case "test_cancel":
		return s.cancelTestRun(raw)
	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func (s *Server) forwardVMCall(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var args struct {
		VM string `json:"vm"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.VM) == "" {
		return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	var out map[string]any
	if err := s.host.Call(ctx, method, args, &out); err != nil {
		return nil, err
	}
	return textResult(out), nil
}

func (s *Server) forwardVMOK(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var args struct {
		VM string `json:"vm"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.VM) == "" {
		return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	var out hostReply
	if err := s.host.Call(ctx, method, args, &out); err != nil {
		return nil, err
	}
	return textResult(map[string]any{"ok": true}), nil
}

func (s *Server) guestAddress(ctx context.Context, ref string) (string, string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", "", fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	var vm map[string]any
	if err := s.host.Call(ctx, "host/vm.get", map[string]string{"vm": ref}, &vm); err != nil {
		return "", "", err
	}
	portValue, ok := vm["ssh_port"].(float64)
	if !ok || portValue < 1 || portValue > 65535 {
		return "", "", errors.New("ssh_unavailable: SSH port forwarding is not enabled for this VM")
	}
	username, _ := vm["ssh_username"].(string)
	return net.JoinHostPort("127.0.0.1", fmt.Sprint(int(portValue))), username, nil
}

func (s *Server) vmStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM             string  `json:"vm"`
		WaitUntil      string  `json:"wait_until"`
		TimeoutMS      int     `json:"timeout_ms"`
		StableMS       int     `json:"stable_ms"`
		Scale          float64 `json:"scale"`
		Format         string  `json:"format"`
		MaxBase64Bytes *int    `json:"max_base64_bytes"`
		ReturnImage    *bool   `json:"return_image"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	waitUntil := strings.ToLower(strings.TrimSpace(args.WaitUntil))
	if waitUntil == "" {
		waitUntil = "none"
	}
	switch waitUntil {
	case "none", "screen", "stable":
	default:
		return nil, fmt.Errorf("%w: wait_until must be none, screen, or stable", errInvalidParams)
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, err
	}
	var out hostReply
	if err := s.host.Call(ctx, "host/vm.start", map[string]any{"vm": args.VM}, &out); err != nil {
		return nil, err
	}
	if waitUntil == "none" {
		return textResult(map[string]any{"ok": true}), nil
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 120000
	}
	stableMS := args.StableMS
	if waitUntil == "screen" {
		stableMS = 0
	} else if stableMS <= 0 {
		stableMS = 2000
	}
	waitRes, err := s.waitScreenInternal(ctx, waitOptions{
		VM:           args.VM,
		Mode:         "stable",
		TimeoutMS:    timeoutMS,
		MaxTimeoutMS: 180000,
		StableMS:     stableMS,
		AcceptBlank:  false,
		RetryHostErr: true,
		Scale:        scale,
		Format:       args.Format,
		ReturnImage:  boolOrDefault(args.ReturnImage, true),
	})
	if err != nil {
		return nil, err
	}
	return formatWaitOutcome(waitRes, timeoutMS, scale, boolOrDefault(args.ReturnImage, true), maxBase64)
}

func (s *Server) vmUnlock(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM             string  `json:"vm"`
		TimeoutMS      int     `json:"timeout_ms"`
		StableMS       int     `json:"stable_ms"`
		Scale          float64 `json:"scale"`
		Format         string  `json:"format"`
		MaxBase64Bytes *int    `json:"max_base64_bytes"`
		ReturnImage    *bool   `json:"return_image"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if args.VM == "" {
		return nil, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, err
	}
	returnImage := boolOrDefault(args.ReturnImage, true)

	var baseHash string
	var baseGray []uint8
	if prev, ok := s.screens.lastFrameForVM(args.VM); ok && !prev.blank {
		baseHash = prev.hash
		baseGray = prev.gray
	}

	var typed hostReply
	if err := s.host.Call(ctx, "host/console.typeSecret", map[string]any{"vm": args.VM, "setting": "login_password"}, &typed); err != nil {
		return nil, err
	}
	var key hostReply
	if err := s.host.Call(ctx, "host/console.key", map[string]any{"vm": args.VM, "key": "ret"}, &key); err != nil {
		return nil, err
	}

	timeoutMS := args.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 20000
	}
	stableMS := args.StableMS
	if stableMS < 0 {
		return nil, fmt.Errorf("%w: stable_ms must be >= 0", errInvalidParams)
	}
	if args.StableMS == 0 && args.TimeoutMS == 0 {
		stableMS = 1500
	}
	mode := "change_then_stable"
	if baseHash == "" {
		mode = "stable"
	}
	waitRes, err := s.waitScreenInternal(ctx, waitOptions{
		VM:           args.VM,
		BaselineHash: baseHash,
		BaselineGray: baseGray,
		Mode:         mode,
		TimeoutMS:    timeoutMS,
		MaxTimeoutMS: 60000,
		StableMS:     stableMS,
		AcceptBlank:  false,
		Scale:        scale,
		Format:       args.Format,
		ReturnImage:  returnImage,
	})
	if err != nil {
		return nil, err
	}
	if waitRes.timedOut {
		return formatWaitOutcome(waitRes, timeoutMS, scale, returnImage, maxBase64)
	}
	return formatScreenResult(waitRes.screen, waitRes.frame.hash, "Login password entered. Current screen attached.", scale, returnImage, maxBase64)
}

func (s *Server) computer(ctx context.Context, raw json.RawMessage) (any, error) {
	var args computerActionArgs
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	res, _, _, _, err := s.executeComputerAction(ctx, args)
	return res, err
}

func (s *Server) executeComputerAction(ctx context.Context, args computerActionArgs) (any, hostReply, cachedFrame, bool, error) {
	if args.VM == "" {
		return nil, hostReply{}, cachedFrame{}, false, fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, hostReply{}, cachedFrame{}, false, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, hostReply{}, cachedFrame{}, false, err
	}
	returnImage := boolOrDefault(args.ReturnImage, true)
	if args.SettleMS < 0 || args.SettleMS > 30000 {
		return nil, hostReply{}, cachedFrame{}, false, fmt.Errorf("%w: settle_ms must be between 0 and 30000", errInvalidParams)
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "screenshot" {
		var screen hostReply
		if err := s.host.Call(ctx, "host/console.screenshot", screenshotParams(args.VM, args.Format, args.MaxWidth), &screen); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		cf := s.screens.record(args.VM, screen)
		summary := fmt.Sprintf("Screen %dx%d, framebuffer %dx%d", screen.Width, screen.Height, screen.SourceWidth, screen.SourceHeight)
		res, err := formatScreenResult(screen, cf.hash, summary, scale, returnImage, maxBase64)
		return res, screen, cf, true, err
	}
	if action == "zoom" {
		var screen hostReply
		if err := s.host.Call(ctx, "host/console.screenshot", screenshotParams(args.VM, args.Format, args.MaxWidth), &screen); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		cf := s.screens.record(args.VM, screen)
		cropped, outMime, width, height, err := cropScreenImage(screen.Data, screen.MIMEType, args.X, args.Y, args.Width, args.Height)
		if err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		cropped, outMime = fitInlineImageBudget(cropped, outMime, maxBase64)
		text := fmt.Sprintf("Crop %dx%d sha256=%s blank=%t", width, height, cf.hash, screen.Blank)
		if !returnImage {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, screen, cf, true, nil
		}
		return map[string]any{"content": []any{
			map[string]any{"type": "image", "data": cropped, "mimeType": outMime},
			map[string]any{"type": "text", "text": text},
		}}, screen, cf, true, nil
	}
	if action == "wait" {
		waitMS := args.DurationMS
		if waitMS == 0 {
			waitMS = args.Delta
		}
		timeout := time.Duration(waitMS) * time.Millisecond
		if timeout < 0 || timeout > 30*time.Second {
			return nil, hostReply{}, cachedFrame{}, false, fmt.Errorf("%w: wait duration_ms/delta must be between 0 and 30000 milliseconds", errInvalidParams)
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, hostReply{}, cachedFrame{}, false, ctx.Err()
		}
		return textResult(map[string]any{"waited_ms": timeout.Milliseconds()}), hostReply{}, cachedFrame{}, false, nil
	}

	var preFrame cachedFrame
	var hasPreFrame bool
	if args.SettleMS > 0 {
		preFrame, hasPreFrame = s.screens.lastFrameForVM(args.VM)
	}

	var baseResult any
	switch action {
	case "type":
		var out hostReply
		if err := s.host.Call(ctx, "host/console.type", map[string]any{"vm": args.VM, "text": args.Text}, &out); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		baseResult = textResult(map[string]any{"characters": out.Characters})
	case "key":
		var out hostReply
		if err := s.host.Call(ctx, "host/console.key", map[string]any{"vm": args.VM, "key": args.Key, "modifiers": args.Modifiers}, &out); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		baseResult = textResult(map[string]any{"ok": true})
	case "left_click", "right_click", "middle_click", "double_click", "triple_click":
		buttonActions := map[string]string{
			"left_click":   "left",
			"right_click":  "right",
			"middle_click": "middle",
			"double_click": "left",
			"triple_click": "left",
		}
		button := buttonActions[action]
		if err := s.movePointer(ctx, args); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		clicks := 1
		switch action {
		case "double_click":
			clicks = 2
		case "triple_click":
			clicks = 3
		}
		for range clicks {
			var out hostReply
			if err := s.host.Call(ctx, "host/console.pointer", map[string]any{"vm": args.VM, "action": "click", "button": button}, &out); err != nil {
				return nil, hostReply{}, cachedFrame{}, false, err
			}
		}
		baseResult = textResult(map[string]any{"ok": true})
	case "mouse_move":
		if err := s.movePointer(ctx, args); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		baseResult = textResult(map[string]any{"ok": true})
	case "left_click_drag":
		if err := s.movePointer(ctx, args); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		var out hostReply
		if err := s.host.Call(ctx, "host/console.pointer", map[string]any{"vm": args.VM, "action": "button", "button": "left", "down": true}, &out); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		released := false
		release := func() error {
			if released {
				return nil
			}
			err := s.host.Call(releaseCtx, "host/console.pointer", map[string]any{"vm": args.VM, "action": "button", "button": "left", "down": false}, &out)
			if err == nil {
				released = true
			}
			return err
		}
		defer func() { _ = release() }()
		dragEnd := args
		dragEnd.X, dragEnd.Y = args.X2, args.Y2
		if err := s.movePointer(ctx, dragEnd); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		if err := release(); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		baseResult = textResult(map[string]any{"ok": true})
	case "scroll":
		if err := s.movePointer(ctx, args); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		var out hostReply
		if err := s.host.Call(ctx, "host/console.pointer", map[string]any{"vm": args.VM, "action": "scroll", "delta": args.Delta, "horizontal": args.Horizontal}, &out); err != nil {
			return nil, hostReply{}, cachedFrame{}, false, err
		}
		baseResult = textResult(map[string]any{"ok": true})
	default:
		return nil, hostReply{}, cachedFrame{}, false, fmt.Errorf("unknown computer action %q", action)
	}

	if args.SettleMS > 0 {
		timeoutMS := args.TimeoutMS
		if timeoutMS <= 0 {
			timeoutMS = min(30000, max(args.SettleMS+5000, 10000))
		}
		waitOpts := waitOptions{
			VM:          args.VM,
			Mode:        "change_then_stable",
			TimeoutMS:   timeoutMS,
			StableMS:    args.SettleMS,
			Tolerance:   args.Tolerance,
			AcceptBlank: args.AcceptBlank,
			Scale:       scale,
			Format:      args.Format,
			MaxWidth:    args.MaxWidth,
			ReturnImage: returnImage,
		}
		if hasPreFrame {
			waitOpts.BaselineHash = preFrame.hash
			waitOpts.BaselineGray = preFrame.gray
		} else {
			waitOpts.Mode = "stable"
		}
		waitRes, waitErr := s.waitScreenInternal(ctx, waitOpts)
		if waitErr != nil {
			return nil, hostReply{}, cachedFrame{}, false, waitErr
		}
		res, fmtErr := formatWaitOutcome(waitRes, timeoutMS, scale, returnImage, maxBase64)
		return res, waitRes.screen, waitRes.frame, waitRes.hasFrame, fmtErr
	}

	return baseResult, hostReply{}, cachedFrame{}, false, nil
}

func (s *Server) movePointer(ctx context.Context, args computerActionArgs) error {
	if args.Width <= 0 || args.Height <= 0 {
		if w, h, ok := s.screens.sizeForVM(args.VM); ok {
			args.Width, args.Height = w, h
		} else {
			var screen hostReply
			if err := s.host.Call(ctx, "host/console.screenshot", map[string]any{"vm": args.VM}, &screen); err != nil {
				return err
			}
			s.screens.record(args.VM, screen)
			args.Width, args.Height = screen.Width, screen.Height
		}
	}
	var out hostReply
	return s.host.Call(ctx, "host/console.pointer", map[string]any{
		"vm": args.VM, "action": "move", "x": args.X, "y": args.Y, "width": args.Width, "height": args.Height,
	}, &out)
}

func (s *Server) waitForScreen(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM             string  `json:"vm"`
		Baseline       string  `json:"baseline_sha256"`
		Mode           string  `json:"mode"`
		TimeoutMS      int     `json:"timeout_ms"`
		StableMS       int     `json:"stable_ms"`
		Tolerance      float64 `json:"tolerance"`
		AcceptBlank    bool    `json:"accept_blank"`
		Scale          float64 `json:"scale"`
		Format         string  `json:"format"`
		MaxWidth       int     `json:"max_width"`
		MaxBase64Bytes *int    `json:"max_base64_bytes"`
		ReturnImage    *bool   `json:"return_image"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, err
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 10000
	}
	out, err := s.waitScreenInternal(ctx, waitOptions{
		VM:           args.VM,
		BaselineHash: args.Baseline,
		Mode:         args.Mode,
		TimeoutMS:    timeoutMS,
		StableMS:     args.StableMS,
		Tolerance:    args.Tolerance,
		AcceptBlank:  args.AcceptBlank,
		Scale:        scale,
		Format:       args.Format,
		MaxWidth:     args.MaxWidth,
		ReturnImage:  boolOrDefault(args.ReturnImage, true),
	})
	if err != nil {
		return nil, err
	}
	return formatWaitOutcome(out, timeoutMS, scale, boolOrDefault(args.ReturnImage, true), maxBase64)
}

func parseVMResourceURI(uri string) (vm string, kind string, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(uri, "lemon-unr://vm/"):
		rest = strings.TrimPrefix(uri, "lemon-unr://vm/")
	case strings.HasPrefix(uri, "reims://vm/"):
		rest = strings.TrimPrefix(uri, "reims://vm/")
	default:
		return "", "", false
	}
	for _, suffix := range []string{"/screen", "/info", "/logs/qemu", "/logs/serial"} {
		if strings.HasSuffix(rest, suffix) {
			escaped := strings.TrimSuffix(rest, suffix)
			decoded, err := url.PathUnescape(escaped)
			if err != nil || strings.TrimSpace(decoded) == "" {
				return "", "", false
			}
			return decoded, strings.TrimPrefix(suffix, "/"), true
		}
	}
	return "", "", false
}

func (s *Server) readResource(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.host == nil {
		return nil, errors.New("Lemon-UNR host is unavailable")
	}
	var args struct {
		URI string `json:"uri"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	vm, kind, ok := parseVMResourceURI(args.URI)
	if !ok {
		return nil, fmt.Errorf("unknown MCP resource %q", args.URI)
	}
	switch kind {
	case "screen":
		var screen hostReply
		if err := s.host.Call(ctx, "host/console.screenshot", map[string]any{"vm": vm}, &screen); err != nil {
			return nil, err
		}
		return map[string]any{"contents": []any{map[string]any{"uri": args.URI, "mimeType": screen.MIMEType, "blob": screen.Data}}}, nil
	case "info":
		var info map[string]any
		if err := s.host.Call(ctx, "host/vm.get", map[string]any{"vm": vm}, &info); err != nil {
			return nil, err
		}
		encoded, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			return nil, err
		}
		return map[string]any{"contents": []any{map[string]any{"uri": args.URI, "mimeType": "application/json", "text": string(encoded)}}}, nil
	case "logs/qemu", "logs/serial":
		var out hostReply
		if err := s.host.Call(ctx, "host/vm.logs", map[string]any{"vm": vm, "serial": kind == "logs/serial"}, &out); err != nil {
			return nil, err
		}
		return map[string]any{"contents": []any{map[string]any{"uri": args.URI, "mimeType": "text/plain", "text": out.Text}}}, nil
	default:
		return nil, fmt.Errorf("unknown MCP resource %q", args.URI)
	}
}

func (s *Server) listResources(ctx context.Context) (any, error) {
	if s.host == nil {
		return map[string]any{"resources": []any{}}, nil
	}
	var result hostReply
	if err := s.host.Call(ctx, "host/vm.list", nil, &result); err != nil {
		return nil, err
	}
	resources := make([]any, 0, len(result.VMs)*4)
	for _, item := range result.VMs {
		vm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ref, _ := vm["vm"].(string)
		name, _ := vm["name"].(string)
		if ref == "" {
			continue
		}
		if name == "" {
			name = ref
		}
		esc := url.PathEscape(ref)
		resources = append(resources,
			map[string]any{"uri": "lemon-unr://vm/" + esc + "/screen", "name": name + " screen", "mimeType": "image/jpeg"},
			map[string]any{"uri": "lemon-unr://vm/" + esc + "/info", "name": name + " info", "mimeType": "application/json"},
			map[string]any{"uri": "lemon-unr://vm/" + esc + "/logs/qemu", "name": name + " QEMU log", "mimeType": "text/plain"},
			map[string]any{"uri": "lemon-unr://vm/" + esc + "/logs/serial", "name": name + " serial log", "mimeType": "text/plain"},
		)
	}
	return map[string]any{"resources": resources}, nil
}

func decodeArguments(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("%w: %v", errInvalidParams, err)
	}
	return nil
}

func textResult(value any) map[string]any {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return toolError(err.Error())
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": string(encoded)}}}
}

func marshal(value any) (json.RawMessage, error) {
	encoded, err := json.Marshal(value)
	return json.RawMessage(encoded), err
}

func toolAnnotations(readOnly, destructive, idempotent, openWorld bool) map[string]any {
	return map[string]any{
		"readOnlyHint":    readOnly,
		"destructiveHint": destructive,
		"idempotentHint":  idempotent,
		"openWorldHint":   openWorld,
	}
}

var (
	annReadOnly        = toolAnnotations(true, false, true, false)
	annWriteIdempotent = toolAnnotations(false, false, true, false)
	annWrite           = toolAnnotations(false, false, false, false)
	annDestructive     = toolAnnotations(false, true, false, false)
	annExec            = toolAnnotations(false, true, false, true)
)

var toolCatalog = []map[string]any{
	{"name": "host_info", "title": "Host Info", "description": "Read sanitized Lemon-UNR host environment summary (CPUs, RAM, GPU, active runtime, and capabilities).", "annotations": annReadOnly, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{"name": "vm_list", "title": "List VMs", "description": "List virtual machines visible to Lemon-UNR.", "annotations": annReadOnly, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{"name": "vm_get", "title": "Get VM Details", "description": "Read the state, Guest Tools info, SSH configuration, and capabilities of one authorized virtual machine.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_start", "title": "Start VM", "description": "Start a virtual machine and optionally wait until a non-blank screen appears or settles.", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{
		"vm":               map[string]any{"type": "string", "description": "VM name (or driver_id:name reference)."},
		"wait_until":       map[string]any{"type": "string", "enum": []string{"none", "screen", "stable"}, "description": "Optional post-start wait: none (default), screen (first non-blank frame), or stable (non-blank frame settled for stable_ms)."},
		"timeout_ms":       map[string]any{"type": "integer", "minimum": 1, "maximum": 180000},
		"stable_ms":        map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0, "description": "Optional max base64 size for inline vision budgets (default 204800 for JPEG; 0 disables cap)."},
		"return_image":     map[string]any{"type": "boolean"},
	}, []string{"vm"})},
	{"name": "vm_shutdown", "title": "Shutdown VM", "description": "Request a normal graceful guest shutdown.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_restart", "title": "Restart VM", "description": "Restart an authorized running virtual machine.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_force_stop", "title": "Force Stop VM", "description": "Force-stop an unresponsive authorized virtual machine.", "annotations": annDestructive, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_suspend", "title": "Suspend VM", "description": "Suspend an authorized running virtual machine to disk (requires a vm-suspend capable runtime).", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_resume", "title": "Resume VM", "description": "Resume an authorized suspended virtual machine.", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_pause", "title": "Pause VM in RAM", "description": "Pause a running VM in RAM via QMP stop (~50ms to 0% host CPU, zero disk I/O; supports macOS, Linux, and Android).", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_unpause", "title": "Wake Paused VM", "description": "Instantly wake a QMP-paused VM in RAM via QMP cont (~200ms).", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_stats", "title": "VM Live Stats", "description": "Read live CPU, memory, disk usage, uptime, fullscreen state, and Guest Tools telemetry for an authorized VM.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_logs", "title": "Read VM Logs", "description": "Read the trailing QEMU or macOS serial console log for an authorized VM.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{
		"vm":         map[string]any{"type": "string"},
		"serial":     map[string]any{"type": "boolean", "description": "Read serial console log when true; QEMU log when false (default)."},
		"tail_bytes": map[string]any{"type": "integer", "minimum": 1, "maximum": 65536, "description": "Maximum trailing bytes to return (default 16384, max 65536)."},
	}, []string{"vm"})},
	{"name": "vm_focus_window", "title": "Focus VM Window", "description": "Bring a running VM window to the foreground on the host.", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_toggle_fullscreen", "title": "Toggle VM Fullscreen", "description": "Toggle fullscreen mode for a running VM window.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "vm_attach_iso", "title": "Attach ISO", "description": "Attach or live hot-swap an installation .iso image on an authorized Linux or Android VM (persists to VM config and hot-swaps via QMP when running; macOS requires UI confirmation).", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":       map[string]any{"type": "string", "description": "VM name (or driver_id:name reference)."},
		"iso_path": map[string]any{"type": "string", "description": "Host path to a local .iso image file to attach."},
	}, []string{"vm", "iso_path"})},
	{"name": "vm_eject_iso", "title": "Eject ISO", "description": "Eject the attached installation ISO from an authorized Linux or Android VM (clears VM config and live-ejects via QMP when running, e.g. before rebooting into the installed OS; macOS requires UI confirmation).", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string", "description": "VM name (or driver_id:name reference)."}}, []string{"vm"})},
	{"name": "guest_status", "title": "Guest Status", "description": "Inspect Guest Tools health, agent version, shared folder path, live SSH port-22 reachability, and Android ADB status.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "guest_deliver_files", "title": "Deliver Files to Guest", "description": "Deliver one or more host files into the macOS/Linux VM shared inbox via Lemon-UNR Guest Tools (works without SSH; use adb_push for Android).", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":    map[string]any{"type": "string"},
		"paths": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}, "description": "Host file paths to deliver to the VM shared inbox."},
	}, []string{"vm", "paths"})},
	{"name": "shared_folder_list", "title": "List Shared Folders", "description": "List shared folder configuration and mount points for an authorized VM.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "snapshot_list", "title": "List Snapshots", "description": "List restore points for an authorized virtual machine.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "snapshot_create", "title": "Create Snapshot", "description": "Create a restore point for an authorized virtual machine.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, []string{"vm", "name"})},
	{"name": "snapshot_restore", "title": "Restore Snapshot", "description": "Restore a restore point on an MCP-owned temporary VM.", "annotations": annDestructive, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, []string{"vm", "name"})},
	{"name": "snapshot_delete", "title": "Delete Snapshot", "description": "Delete a restore point on an MCP-owned temporary VM.", "annotations": annDestructive, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}}, []string{"vm", "name"})},
	{"name": "session_create", "title": "Create Isolated Session", "description": "Create an isolated CoW VM session for a test run.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "isolation": map[string]any{"type": "string", "enum": []string{"clone", "live"}}}, []string{"vm"})},
	{"name": "session_list", "title": "List Sessions", "description": "List active MCP sessions managed by Lemon-UNR MCP service.", "annotations": annReadOnly, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	{"name": "session_dispose", "title": "Dispose Session", "description": "Dispose an MCP-owned temporary VM session.", "annotations": annDestructive, "inputSchema": objectSchema(map[string]any{"session_id": map[string]any{"type": "string"}}, []string{"session_id"})},
	{"name": "vm_unlock", "title": "Unlock VM Login", "description": "Enter the host-stored DPAPI login/unlock password via QMP, wait for the desktop to settle, and return the screen.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":               map[string]any{"type": "string"},
		"timeout_ms":       map[string]any{"type": "integer", "minimum": 1, "maximum": 60000},
		"stable_ms":        map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0},
		"return_image":     map[string]any{"type": "boolean"},
	}, []string{"vm"})},
	{"name": "computer", "title": "Computer Action", "description": "Capture or interact with a virtual machine display. Text input supports full UTF-8/CJK via Lemon-UNR Guest Tools with QMP fallback.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":               map[string]any{"type": "string"},
		"action":           map[string]any{"type": "string", "enum": []string{"screenshot", "left_click", "right_click", "middle_click", "double_click", "triple_click", "mouse_move", "left_click_drag", "scroll", "key", "type", "wait", "zoom"}},
		"x":                map[string]any{"type": "integer"},
		"y":                map[string]any{"type": "integer"},
		"width":            map[string]any{"type": "integer"},
		"height":           map[string]any{"type": "integer"},
		"button":           map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
		"text":             map[string]any{"type": "string"},
		"key":              map[string]any{"type": "string"},
		"modifiers":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"x2":               map[string]any{"type": "integer"},
		"y2":               map[string]any{"type": "integer"},
		"duration_ms":      map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
		"delta":            map[string]any{"type": "integer"},
		"horizontal":       map[string]any{"type": "boolean"},
		"settle_ms":        map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
		"timeout_ms":       map[string]any{"type": "integer", "minimum": 1, "maximum": 30000},
		"tolerance":        map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		"accept_blank":     map[string]any{"type": "boolean"},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}, "description": "Image encoding: jpeg (default, auto-fitted <=200 KiB base64) or lossless png for crisp UI text."},
		"max_width":        map[string]any{"type": "integer", "minimum": 320, "maximum": 2560, "description": "Optional preview width cap (default 1280, max 2560)."},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0, "description": "Optional max base64 size for inline vision budgets (default 204800 for JPEG; 0 disables cap)."},
		"return_image":     map[string]any{"type": "boolean"},
	}, []string{"vm", "action"})},
	{"name": "computer_batch", "title": "Computer Batch", "description": "Run a sequence of computer actions (plus wait_stable) in one round-trip, stopping on first error and returning the final frame and sha256.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm": map[string]any{"type": "string"},
		"actions": map[string]any{
			"type":     "array",
			"minItems": 1,
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":          map[string]any{"type": "string", "enum": []string{"screenshot", "left_click", "right_click", "middle_click", "double_click", "triple_click", "mouse_move", "left_click_drag", "scroll", "key", "type", "wait", "zoom", "wait_stable"}},
					"x":               map[string]any{"type": "integer"},
					"y":               map[string]any{"type": "integer"},
					"width":           map[string]any{"type": "integer"},
					"height":          map[string]any{"type": "integer"},
					"button":          map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
					"text":            map[string]any{"type": "string"},
					"key":             map[string]any{"type": "string"},
					"modifiers":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"x2":              map[string]any{"type": "integer"},
					"y2":              map[string]any{"type": "integer"},
					"duration_ms":     map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
					"delta":           map[string]any{"type": "integer"},
					"horizontal":      map[string]any{"type": "boolean"},
					"settle_ms":       map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
					"baseline_sha256": map[string]any{"type": "string"},
					"mode":            map[string]any{"type": "string", "enum": []string{"stable", "change", "change_then_stable"}},
					"timeout_ms":      map[string]any{"type": "integer", "minimum": 1, "maximum": 30000},
					"stable_ms":       map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
					"tolerance":       map[string]any{"type": "number", "minimum": 0, "maximum": 1},
					"accept_blank":    map[string]any{"type": "boolean"},
				},
				"required":             []string{"action"},
				"additionalProperties": false,
			},
		},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}},
		"max_width":        map[string]any{"type": "integer", "minimum": 320, "maximum": 2560},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0},
		"return_image":     map[string]any{"type": "boolean"},
	}, []string{"vm", "actions"})},
	{"name": "wait_for_screen", "title": "Wait for Screen", "description": "Wait for a virtual machine screen frame to change or settle (ignoring blinking cursor noise). On timeout, returns the last frame with timed_out=true.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{
		"vm":               map[string]any{"type": "string"},
		"baseline_sha256":  map[string]any{"type": "string"},
		"mode":             map[string]any{"type": "string", "enum": []string{"stable", "change", "change_then_stable"}},
		"timeout_ms":       map[string]any{"type": "integer", "minimum": 1, "maximum": 30000},
		"stable_ms":        map[string]any{"type": "integer", "minimum": 0, "maximum": 30000},
		"tolerance":        map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		"accept_blank":     map[string]any{"type": "boolean"},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}},
		"max_width":        map[string]any{"type": "integer", "minimum": 320, "maximum": 2560},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0},
		"return_image":     map[string]any{"type": "boolean"},
	}, []string{"vm"})},
	{"name": "guest_public_key", "title": "Guest SSH Public Key", "description": "Create or return Lemon-UNR MCP's SSH public key for explicit guest-side installation.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "guest_wait_ready", "title": "Wait for Guest SSH", "description": "Wait for guest SSH and report a host fingerprint that must be reviewed before trust.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 30000}}, []string{"vm"})},
	{"name": "guest_trust_host", "title": "Trust Guest SSH Host Key", "description": "Pin an SSH host fingerprint after verifying it against the live guest connection.", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "fingerprint": map[string]any{"type": "string"}}, []string{"vm", "fingerprint"})},
	{"name": "guest_exec", "title": "Execute Guest Command", "description": "Run a command over pinned SSH and return its exit code, bounded output, and a paginatable log id.", "annotations": annExec, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "command": map[string]any{"type": "string"}, "cwd": map[string]any{"type": "string"}, "env": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}, "timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 1800000}}, []string{"vm", "command"})},
	{"name": "guest_put", "title": "Upload File via SFTP", "description": "Upload one file over SFTP to a path inside the guest user's home directory.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "local_path": map[string]any{"type": "string"}, "remote_path": map[string]any{"type": "string"}}, []string{"vm", "local_path", "remote_path"})},
	{"name": "guest_get", "title": "Download File via SFTP", "description": "Download one file over SFTP from inside the guest user's home directory.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}, "remote_path": map[string]any{"type": "string"}, "local_path": map[string]any{"type": "string"}}, []string{"vm", "remote_path", "local_path"})},
	{"name": "guest_logs", "title": "Read Guest Exec Log", "description": "Read a bounded page from the complete output file of a previous guest_exec call.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"log_id": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 65536}}, []string{"log_id"})},
	{"name": "adb_status", "title": "Android ADB Status", "description": "Probe an authorized Android VM's forwarded ADB port (native handshake, no host adb binary required) and report host adb CLI availability.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"vm": map[string]any{"type": "string"}}, []string{"vm"})},
	{"name": "adb_shell", "title": "Run Android ADB Shell", "description": "Connect to an authorized Android VM over ADB and execute a shell command, returning exit code and bounded stdout/stderr.", "annotations": annExec, "inputSchema": objectSchema(map[string]any{
		"vm":         map[string]any{"type": "string"},
		"command":    map[string]any{"type": "string", "description": "Shell command to run inside Android (passed to adb -s 127.0.0.1:<port> shell)."},
		"timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 600000},
	}, []string{"vm", "command"})},
	{"name": "adb_push", "title": "Push File via ADB", "description": "Push a local host file or directory to an absolute Android path (e.g. /sdcard/Download/...) on an authorized Android VM.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":          map[string]any{"type": "string"},
		"local_path":  map[string]any{"type": "string"},
		"remote_path": map[string]any{"type": "string", "description": "Absolute Android target path starting with '/'."},
		"timeout_ms":  map[string]any{"type": "integer", "minimum": 1, "maximum": 600000},
	}, []string{"vm", "local_path", "remote_path"})},
	{"name": "adb_pull", "title": "Pull File via ADB", "description": "Pull a file from an absolute Android path on an authorized Android VM to the Windows host.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":          map[string]any{"type": "string"},
		"remote_path": map[string]any{"type": "string", "description": "Absolute Android source path starting with '/'."},
		"local_path":  map[string]any{"type": "string"},
		"timeout_ms":  map[string]any{"type": "integer", "minimum": 1, "maximum": 600000},
	}, []string{"vm", "remote_path", "local_path"})},
	{"name": "adb_install", "title": "Install APK via ADB", "description": "Install a local .apk package onto an authorized running Android VM over ADB.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":                map[string]any{"type": "string"},
		"apk_path":          map[string]any{"type": "string", "description": "Path to a local .apk file on the host."},
		"replace":           map[string]any{"type": "boolean", "description": "Pass -r to replace an existing app keeping data (default true)."},
		"grant_permissions": map[string]any{"type": "boolean", "description": "Pass -g to grant all runtime permissions automatically (default false)."},
		"timeout_ms":        map[string]any{"type": "integer", "minimum": 1, "maximum": 600000},
	}, []string{"vm", "apk_path"})},
	{"name": "ios_sim_list", "title": "List iOS Simulators", "description": "List Xcode iOS/iPadOS/watchOS/visionOS simulators and runtimes inside an authorized running macOS VM over SSH using direct CoreSimulator simctl.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{
		"vm":             map[string]any{"type": "string"},
		"only_available": map[string]any{"type": "boolean", "description": "Filter out unavailable simulator devices (default true)."},
		"booted_only":    map[string]any{"type": "boolean", "description": "Return only currently Booted simulator devices (default false)."},
		"timeout_ms":     map[string]any{"type": "integer", "minimum": 1, "maximum": 120000},
	}, []string{"vm"})},
	{"name": "ios_sim_boot", "title": "Control iOS Simulator Lifecycle", "description": "Boot, shut down, erase, or unwedge (reap stuck xpcproxy_sim processes) an Xcode iOS Simulator inside an authorized macOS VM.", "annotations": annWriteIdempotent, "inputSchema": objectSchema(map[string]any{
		"vm":                 map[string]any{"type": "string"},
		"action":             map[string]any{"type": "string", "enum": []string{"boot", "shutdown", "erase", "unwedge"}, "description": "Lifecycle action (default boot). 'unwedge' reaps hung xpcproxy_sim spawn helpers under launchd_sim."},
		"device":             map[string]any{"type": "string", "description": "Simulator UDID, exact device name (e.g. 'iPhone 16 Pro'), or 'booted' (default: first available iPhone for boot, 'booted' for shutdown)."},
		"wait_ready":         map[string]any{"type": "boolean", "description": "Wait for simctl bootstatus -b completion when booting (default true)."},
		"open_simulator_app": map[string]any{"type": "boolean", "description": "Also open Simulator.app GUI window inside macOS (default false)."},
		"timeout_ms":         map[string]any{"type": "integer", "minimum": 1, "maximum": 300000},
	}, []string{"vm"})},
	{"name": "ios_sim_install", "title": "Install .app on iOS Simulator", "description": "Stream a local simulator .app bundle directory from the Windows host over SSH tar and install it onto a booted Xcode iOS Simulator inside a macOS VM.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"vm":         map[string]any{"type": "string"},
		"app_path":   map[string]any{"type": "string", "description": "Host path to a built simulator .app bundle directory containing Info.plist."},
		"device":     map[string]any{"type": "string", "description": "Target simulator UDID or 'booted' (default 'booted')."},
		"timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 600000},
	}, []string{"vm", "app_path"})},
	{"name": "ios_sim_launch", "title": "Launch / Terminate App or Open URL on iOS Simulator", "description": "Launch or terminate an installed iOS app by bundle ID, or open a deep-link/web URL inside a booted Xcode iOS Simulator.", "annotations": annExec, "inputSchema": objectSchema(map[string]any{
		"vm":         map[string]any{"type": "string"},
		"action":     map[string]any{"type": "string", "enum": []string{"launch", "terminate", "openurl"}, "description": "Action: launch (default), terminate, or openurl."},
		"device":     map[string]any{"type": "string", "description": "Target simulator UDID or 'booted' (default 'booted')."},
		"bundle_id":  map[string]any{"type": "string", "description": "App bundle identifier (required for launch and terminate, e.g. com.example.app)."},
		"url":        map[string]any{"type": "string", "description": "URL or deep link to open (required for openurl)."},
		"args":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional command-line arguments passed to the launched app."},
		"env":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional environment variables exported as SIMCTL_CHILD_<KEY>."},
		"timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 120000},
	}, []string{"vm"})},
	{"name": "ios_sim_screenshot", "title": "Capture iOS Simulator Screenshot", "description": "Capture a booted Xcode iOS Simulator screen directly via CoreSimulator simctl io screenshot (fitted <=200 KiB inline vision JPEG by default, or lossless PNG) with 2D blank-frame detection.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{
		"vm":               map[string]any{"type": "string"},
		"device":           map[string]any{"type": "string", "description": "Target simulator UDID or 'booted' (default 'booted')."},
		"format":           map[string]any{"type": "string", "enum": []string{"jpeg", "png"}},
		"scale":            map[string]any{"type": "number", "minimum": 0.25, "maximum": 1},
		"max_width":        map[string]any{"type": "integer", "minimum": 320, "maximum": 2560},
		"max_base64_bytes": map[string]any{"type": "integer", "minimum": 0},
		"return_image":     map[string]any{"type": "boolean"},
		"timeout_ms":       map[string]any{"type": "integer", "minimum": 1, "maximum": 120000},
	}, []string{"vm"})},
	{"name": "test_run", "title": "Start Test Run", "description": "Start a configured test run and return its run id.", "annotations": annWrite, "inputSchema": objectSchema(map[string]any{
		"config": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"vm":              map[string]any{"type": "string"},
				"isolation":       map[string]any{"type": "string", "enum": []string{"clone", "live"}},
				"workspace":       map[string]any{"type": "string"},
				"sync":            map[string]any{"type": "object", "properties": map[string]any{"dest": map[string]any{"type": "string"}, "exclude": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "additionalProperties": false},
				"steps":           map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "run": map[string]any{"type": "string"}, "cwd": map[string]any{"type": "string"}, "timeout": map[string]any{"type": "string"}}, "required": []string{"run"}, "additionalProperties": false}},
				"junit":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"artifacts":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"keep_on_failure": map[string]any{"type": "boolean"},
			},
			"required":             []string{"vm", "steps"},
			"additionalProperties": false,
		},
		"workspace": map[string]any{"type": "string"},
	}, []string{"config"})},
	{"name": "test_wait", "title": "Wait for Test Run", "description": "Wait for a test run to finish or return its current status.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"run_id": map[string]any{"type": "string"}, "timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 300000}}, []string{"run_id"})},
	{"name": "test_status", "title": "Test Run Status", "description": "Read the current status of a test run.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"run_id": map[string]any{"type": "string"}}, []string{"run_id"})},
	{"name": "test_logs", "title": "Read Test Run Logs", "description": "Read a bounded page from a test run log.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"run_id": map[string]any{"type": "string"}, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 65536}}, []string{"run_id"})},
	{"name": "test_result", "title": "Read Test Run Result", "description": "Read the structured result of a test run.", "annotations": annReadOnly, "inputSchema": objectSchema(map[string]any{"run_id": map[string]any{"type": "string"}}, []string{"run_id"})},
	{"name": "test_cancel", "title": "Cancel Test Run", "description": "Cancel an active test run and clean up its temporary VM.", "annotations": annDestructive, "inputSchema": objectSchema(map[string]any{"run_id": map[string]any{"type": "string"}}, []string{"run_id"})},
}

// ToolCount returns the total number of MCP tools exposed by this server.
func ToolCount() int { return len(toolCatalog) }

func objectSchema(properties map[string]any, required []string) map[string]any {
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

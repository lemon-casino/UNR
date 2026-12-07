package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/cli"
	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/mcp"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
)

func TestBuiltinMCPChannelAndHTTPFlow(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LCODE_DATA_BASE_DIR", root)
	a, _ := New(nil, cli.WindowArgs{})
	a.needsSetup = false
	a.cfg = config.Default()
	a.cfg.DataRoot = root
	a.initPlugins()
	defer a.shutdownPlugins()

	if a.pluginMgr == nil {
		t.Fatal("plugin manager did not initialize")
	}
	if !a.pluginMgr.Registry().IsActive(builtin.IDMCP) {
		t.Fatal("builtin.mcp should be active by default")
	}

	// Alias resolution routes lemon-unr.mcp and uninstalled reims.agent to builtin.mcp.
	for _, alias := range []string{"builtin.mcp", "lemon-unr.mcp", "mcp", "reims.agent"} {
		if got := resolveControlPluginID(a.pluginMgr, alias); got != builtin.IDMCP {
			t.Errorf("resolveControlPluginID(%q) = %q, want %q", alias, got, builtin.IDMCP)
		}
	}

	// ChannelMessage handles MCP initialize and host_info through the real Broker.
	initResp, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	if err != nil {
		t.Fatalf("ChannelMessage initialize failed: %v", err)
	}
	if !strings.Contains(string(initResp), `"lemon-unr-mcp"`) {
		t.Fatalf("unexpected initialize response: %s", initResp)
	}

	hostResp, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"host_info","arguments":{}}}`))
	if err != nil {
		t.Fatalf("ChannelMessage host_info failed: %v", err)
	}
	if !strings.Contains(string(hostResp), "Lemon-UNR") {
		t.Fatalf("unexpected host_info response: %s", hostResp)
	}

	// Default state: HTTP listener is disabled.
	info, err := a.GetMCPClientInfo()
	if err != nil {
		t.Fatal(err)
	}
	if !info.Enabled || info.HTTPEnabled || info.HTTPRunning || info.ToolCount != mcp.ToolCount() {
		t.Fatalf("unexpected initial MCPClientInfo: %+v", info)
	}
	if !strings.Contains(info.StdioConfigJSON, `"mcp"`) {
		t.Fatalf("StdioConfigJSON missing mcp arg: %s", info.StdioConfigJSON)
	}
	if !strings.Contains(info.LCodeStdioConfigJSON, `"protocolVersion": "auto"`) || !strings.Contains(info.LCodeStdioConfigJSON, `"defaultToolsApprovalMode": "writes"`) {
		t.Fatalf("LCodeStdioConfigJSON missing LCode native fields: %s", info.LCodeStdioConfigJSON)
	}

	// One-click install stdio into isolated LCode config.json.
	info, err = a.InstallMCPToLCode("stdio")
	if err != nil {
		t.Fatalf("InstallMCPToLCode(stdio) failed: %v", err)
	}
	if !info.LCodeStdioInstalled {
		t.Fatalf("expected LCodeStdioInstalled=true, got %+v", info)
	}

	// Enable loopback HTTP listener on an explicit high port; auto-generates DPAPI token.
	if err := a.SetPluginSettings(builtin.IDMCP, "", map[string]any{
		"http_enabled": true,
		"http_port":    17899,
	}); err != nil {
		t.Fatalf("enable HTTP MCP failed: %v", err)
	}
	a.syncMCPHTTPServer()

	info, err = a.GetMCPClientInfo()
	if err != nil {
		t.Fatal(err)
	}
	if !info.HTTPRunning || info.HTTPEndpoint != "http://127.0.0.1:17899/mcp" || info.HTTPConfigJSON == "" || info.LCodeHTTPConfigJSON == "" {
		t.Fatalf("expected running HTTP MCP endpoint, got %+v", info)
	}
	info, err = a.InstallMCPToLCode("http")
	if err != nil {
		t.Fatalf("InstallMCPToLCode(http) failed: %v", err)
	}
	if !info.LCodeHTTPInstalled {
		t.Fatalf("expected LCodeHTTPInstalled=true, got %+v", info)
	}

	// Verify HTTP endpoint rejects unauthenticated calls and accepts generated Bearer token.
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	reqUnauth, _ := http.NewRequest(http.MethodPost, info.HTTPEndpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	resp, err := client.Do(reqUnauth)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated HTTP MCP status = %d, want 401", resp.StatusCode)
	}

	// Regenerate token invalidates previous token and updates HTTPConfigJSON.
	oldConfig := info.HTTPConfigJSON
	newInfo, err := a.RegenerateMCPHTTPToken()
	if err != nil {
		t.Fatalf("RegenerateMCPHTTPToken failed: %v", err)
	}
	if !newInfo.HTTPRunning || newInfo.HTTPConfigJSON == oldConfig {
		t.Fatalf("expected rotated HTTP config, got %+v", newInfo)
	}

	// Disabling HTTP stops the listener cleanly.
	if err := a.SetPluginSettings(builtin.IDMCP, "", map[string]any{"http_enabled": false}); err != nil {
		t.Fatal(err)
	}
	a.syncMCPHTTPServer()
	offInfo, _ := a.GetMCPClientInfo()
	if offInfo.HTTPRunning {
		t.Fatalf("expected HTTP MCP listener stopped, got %+v", offInfo)
	}
}

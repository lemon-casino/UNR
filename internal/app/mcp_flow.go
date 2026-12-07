package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/mcp"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
)

// MCPClientInfo provides ready-to-paste client configuration snippets and live
// status for the built-in Lemon-UNR MCP service.
type MCPClientInfo struct {
	Enabled              bool   `json:"enabled"`
	ExecutablePath       string `json:"executable_path"`
	LCodeConfigPath      string `json:"lcode_config_path,omitempty"`
	LCodeStdioInstalled  bool   `json:"lcode_stdio_installed"`
	LCodeStdioOutdated   bool   `json:"lcode_stdio_outdated"`
	LCodeStdioConfigJSON string `json:"lcode_stdio_config_json"`
	LCodeHTTPInstalled   bool   `json:"lcode_http_installed"`
	LCodeHTTPConfigJSON  string `json:"lcode_http_config_json,omitempty"`
	StdioConfigJSON      string `json:"stdio_config_json"`
	CompatCommand        string `json:"compat_command"`
	HTTPEnabled          bool   `json:"http_enabled"`
	HTTPRunning          bool   `json:"http_running"`
	HTTPEndpoint         string `json:"http_endpoint,omitempty"`
	HTTPConfigJSON       string `json:"http_config_json,omitempty"`
	HTTPError            string `json:"http_error,omitempty"`
	ToolCount            int    `json:"tool_count"`
}

func (a *App) syncMCPHTTPServer() {
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil || !mgr.Registry().IsActive(builtin.IDMCP) {
		a.stopMCPHTTPServer("")
		return
	}
	rawSrv, ok := mgr.Registry().LookupService(builtin.ServiceMCP)
	srv, okSrv := rawSrv.(*mcp.Server)
	if !ok || !okSrv || srv == nil {
		a.stopMCPHTTPServer("")
		return
	}
	settings := mgr.GetSettings(builtin.IDMCP, "", false)
	enabled, _ := settings["http_enabled"].(bool)
	if !enabled {
		a.stopMCPHTTPServer("")
		return
	}

	port := parseSettingInt(settings["http_port"], mcp.DefaultHTTPPort)
	if port < 1024 || port > 65535 {
		port = mcp.DefaultHTTPPort
	}

	token, err := a.ensureMCPHTTPToken(mgr)
	if err != nil {
		a.emitLog("mcp", "Could not prepare MCP HTTP token: "+err.Error())
		a.stopMCPHTTPServer(err.Error())
		return
	}

	a.mcpHTTPMu.Lock()
	defer a.mcpHTTPMu.Unlock()
	if a.mcpHTTP != nil && a.mcpHTTPPort == port && a.mcpHTTPToken == token && a.mcpHTTPTarget == srv {
		return
	}
	if a.mcpHTTP != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.mcpHTTP.Close(ctx)
		cancel()
		a.mcpHTTP = nil
	}
	hs, err := mcp.StartHTTP(srv, port, token)
	if err != nil {
		a.mcpHTTPErr = err.Error()
		a.emitLog("mcp", "Could not start local Streamable HTTP MCP listener: "+err.Error())
		return
	}
	a.mcpHTTP = hs
	a.mcpHTTPPort = port
	a.mcpHTTPToken = token
	a.mcpHTTPTarget = srv
	a.mcpHTTPErr = ""
	a.emitLog("mcp", fmt.Sprintf("Local Streamable HTTP MCP server listening on %s", hs.EndpointURL()))
}

func (a *App) stopMCPHTTPServer(errMsg string) {
	a.mcpHTTPMu.Lock()
	hs := a.mcpHTTP
	a.mcpHTTP = nil
	a.mcpHTTPPort = 0
	a.mcpHTTPToken = ""
	a.mcpHTTPTarget = nil
	a.mcpHTTPErr = errMsg
	a.mcpHTTPMu.Unlock()
	if hs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = hs.Close(ctx)
		cancel()
		a.emitLog("mcp", "Stopped local Streamable HTTP MCP server")
	}
}

func (a *App) ensureMCPHTTPToken(mgr *plugin.Manager) (string, error) {
	token, err := mgr.SecretSetting(builtin.IDMCP, "", "http_token")
	if err == nil && len(strings.TrimSpace(token)) >= 16 {
		return strings.TrimSpace(token), nil
	}
	gen, err := mcp.GenerateToken()
	if err != nil {
		return "", err
	}
	if err := mgr.SetSettings(builtin.IDMCP, "", map[string]any{"http_token": gen}); err != nil {
		return "", err
	}
	return gen, nil
}

func parseSettingInt(v any, fallback int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	default:
		return fallback
	}
}

// GetMCPClientInfo returns ready-to-copy client config snippets and live
// transport state for the built-in Lemon-UNR MCP service.
func (a *App) GetMCPClientInfo() (MCPClientInfo, error) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		exe = "lemon-unr.exe"
	} else {
		exe = filepath.Clean(exe)
	}

	stdioObj := map[string]any{
		"mcpServers": map[string]any{
			"lemon-unr": map[string]any{
				"command": exe,
				"args":    []string{"mcp"},
			},
		},
	}
	stdioBytes, _ := json.MarshalIndent(stdioObj, "", "  ")

	lcodeStdioJSON, _ := mcp.BuildLCodeConfigSnippet(mcp.LCodeStdioServerName, mcp.BuildLCodeStdioServerEntry(exe))
	lcodePath, _ := mcp.ResolveLCodeConfigPath()

	info := MCPClientInfo{
		ExecutablePath:       exe,
		LCodeConfigPath:      lcodePath,
		LCodeStdioConfigJSON: lcodeStdioJSON,
		StdioConfigJSON:      string(stdioBytes),
		CompatCommand:        fmt.Sprintf(`"%s" plugin connect builtin.mcp mcp`, exe),
		ToolCount:            mcp.ToolCount(),
	}

	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		lcodeStatus := mcp.InspectLCodeConfig(lcodePath, exe, "")
		info.LCodeStdioInstalled = lcodeStatus.StdioInstalled
		info.LCodeStdioOutdated = lcodeStatus.StdioOutdated
		return info, nil
	}
	info.Enabled = mgr.Registry().IsActive(builtin.IDMCP)
	settings := mgr.GetSettings(builtin.IDMCP, "", false)
	info.HTTPEnabled, _ = settings["http_enabled"].(bool)

	a.mcpHTTPMu.Lock()
	hs := a.mcpHTTP
	token := a.mcpHTTPToken
	httpErr := a.mcpHTTPErr
	a.mcpHTTPMu.Unlock()

	info.HTTPError = httpErr
	if hs != nil {
		info.HTTPRunning = true
		info.HTTPEndpoint = hs.EndpointURL()
		if lcodeHTTP, err := mcp.BuildLCodeConfigSnippet(mcp.LCodeHTTPServerName, mcp.BuildLCodeHTTPServerEntry(hs.EndpointURL(), token)); err == nil {
			info.LCodeHTTPConfigJSON = lcodeHTTP
		}
		httpObj := map[string]any{
			"mcpServers": map[string]any{
				"lemon-unr-http": map[string]any{
					"url": hs.EndpointURL(),
					"headers": map[string]any{
						"Authorization": "Bearer " + token,
					},
				},
			},
		}
		if b, err := json.MarshalIndent(httpObj, "", "  "); err == nil {
			info.HTTPConfigJSON = string(b)
		}
	}
	lcodeStatus := mcp.InspectLCodeConfig(lcodePath, exe, info.HTTPEndpoint)
	info.LCodeStdioInstalled = lcodeStatus.StdioInstalled
	info.LCodeStdioOutdated = lcodeStatus.StdioOutdated
	info.LCodeHTTPInstalled = lcodeStatus.HTTPInstalled
	return info, nil
}

// InstallMCPToLCode writes the Lemon-UNR MCP server configuration directly into
// LCode's user config (~/.lcode/cli/config.json under mcp.servers), preserving
// all other LCode settings and MCP servers. transport is "stdio" (default) or "http".
func (a *App) InstallMCPToLCode(transport string) (MCPClientInfo, error) {
	cfgPath, err := mcp.ResolveLCodeConfigPath()
	if err != nil {
		return MCPClientInfo{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(transport))
	if mode == "" {
		mode = "stdio"
	}
	switch mode {
	case "stdio":
		exe, err := os.Executable()
		if err != nil || strings.TrimSpace(exe) == "" {
			return MCPClientInfo{}, errors.New("could not determine Lemon-UNR executable path")
		}
		entry := mcp.BuildLCodeStdioServerEntry(filepath.Clean(exe))
		if err := mcp.InstallToLCodeConfig(cfgPath, mcp.LCodeStdioServerName, entry); err != nil {
			return MCPClientInfo{}, err
		}
	case "http":
		a.mcpHTTPMu.Lock()
		hs := a.mcpHTTP
		token := a.mcpHTTPToken
		a.mcpHTTPMu.Unlock()
		if hs == nil || token == "" {
			return MCPClientInfo{}, errors.New("local Streamable HTTP MCP server is not running")
		}
		entry := mcp.BuildLCodeHTTPServerEntry(hs.EndpointURL(), token)
		if err := mcp.InstallToLCodeConfig(cfgPath, mcp.LCodeHTTPServerName, entry); err != nil {
			return MCPClientInfo{}, err
		}
	default:
		return MCPClientInfo{}, fmt.Errorf("unsupported transport %q (expected stdio or http)", transport)
	}
	return a.GetMCPClientInfo()
}

// RegenerateMCPHTTPToken replaces the DPAPI-stored Bearer token and restarts
// the local Streamable HTTP MCP listener immediately if enabled.
func (a *App) RegenerateMCPHTTPToken() (MCPClientInfo, error) {
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		return MCPClientInfo{}, errors.New("plugin manager is not ready")
	}
	token, err := mcp.GenerateToken()
	if err != nil {
		return MCPClientInfo{}, err
	}
	if err := mgr.SetSettings(builtin.IDMCP, "", map[string]any{"http_token": token}); err != nil {
		return MCPClientInfo{}, err
	}
	a.syncMCPHTTPServer()
	return a.GetMCPClientInfo()
}

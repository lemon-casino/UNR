package builtin

import (
	"context"
	"path/filepath"

	"github.com/lemon-casino/UNR/internal/mcp"
	"github.com/lemon-casino/UNR/internal/plugin"
)

const (
	IDMCP      = "builtin.mcp"
	ServiceMCP = "host.mcp"
)

func defMCP(ver string, cb HostCallbacks, desiredFn func(string, bool) bool) plugin.PluginDef {
	minPort := 1024.0
	maxPort := 65535.0
	return plugin.PluginDef{
		Manifest: plugin.Manifest{
			Schema:  1,
			ID:      IDMCP,
			Version: ver,
			Name: plugin.LocalizedText{
				ZhCN: "Lemon-UNR MCP 服务",
				EnUS: "Lemon-UNR MCP Service",
			},
			Description: plugin.LocalizedText{
				ZhCN: "向 LCode、Claude、Cursor、Codex、Antigravity 等 MCP 客户端提供受宿主授权的 macOS / Linux / Android 虚拟机控制、Guest Tools、SSH/SFTP 与 ADB 工具",
				EnUS: "Provides host-authorized macOS, Linux, and Android VM control, Guest Tools, SSH/SFTP, and ADB tools to LCode, Claude, Cursor, Codex, Antigravity, and other MCP clients",
			},
			Publisher: "Lemon-UNR",
			License:   "Apache-2.0",
			Requires: []plugin.ServiceRequirement{
				{Service: ServiceComputerUse, Version: "^1.0.0"},
			},
			Provides: []plugin.ServiceProvision{
				{Service: ServiceMCP, Version: "1.0.0"},
			},
			Contributes: plugin.Contributes{
				Channels: []plugin.ChannelContribution{
					{ID: "mcp", Framing: "jsonl"},
				},
			},
			Permissions: []string{"vm:read", "vm:control", "vm:screen", "qmp:write"},
			Settings: &plugin.SettingsSchema{
				Title: plugin.LocalizedText{
					ZhCN: "Lemon-UNR MCP 服务",
					EnUS: "Lemon-UNR MCP Service",
				},
				Group: "collaboration",
				Scope: "vm",
				Order: []string{
					"http_enabled",
					"http_port",
					"http_token",
					"allow_ai_access",
					"username",
					"login_password",
				},
				Properties: map[string]plugin.SettingProperty{
					"http_enabled": {
						Type: "boolean",
						Title: plugin.LocalizedText{
							ZhCN: "启用本机 HTTP MCP 端点（127.0.0.1）",
							EnUS: "Enable local Streamable HTTP MCP endpoint (127.0.0.1)",
						},
						Description: plugin.LocalizedText{
							ZhCN: "仅监听 127.0.0.1 回环地址并强制校验 Bearer 令牌与 Origin；默认关闭，stdio 模式（lemon-unr mcp）无需开启",
							EnUS: "Listens only on 127.0.0.1 with mandatory Bearer token and Origin validation; off by default and not needed for stdio (lemon-unr mcp)",
						},
						Default: false,
						Scope:   "app",
						Effect:  "immediate",
					},
					"http_port": {
						Type: "integer",
						Title: plugin.LocalizedText{
							ZhCN: "HTTP 监听端口",
							EnUS: "HTTP listen port",
						},
						Description: plugin.LocalizedText{
							ZhCN: "本机 127.0.0.1 Streamable HTTP MCP 服务端口（默认 17865）",
							EnUS: "Loopback 127.0.0.1 port for the Streamable HTTP MCP endpoint (default 17865)",
						},
						Default: mcp.DefaultHTTPPort,
						Minimum: &minPort,
						Maximum: &maxPort,
						Scope:   "app",
						Effect:  "immediate",
					},
					"http_token": {
						Type: "string",
						Title: plugin.LocalizedText{
							ZhCN: "HTTP Bearer 令牌",
							EnUS: "HTTP Bearer token",
						},
						Description: plugin.LocalizedText{
							ZhCN: "使用 Windows DPAPI 加密存储；留空并在启用 HTTP 时自动生成 256 位随机令牌",
							EnUS: "Encrypted with Windows DPAPI; leave blank to auto-generate a 256-bit random token when HTTP is enabled",
						},
						Secret: true,
						Scope:  "app",
						Effect: "immediate",
					},
					"allow_ai_access": {
						Type: "boolean",
						Title: plugin.LocalizedText{
							ZhCN: "允许 AI 操作此虚拟机",
							EnUS: "Allow AI to access this VM",
						},
						Description: plugin.LocalizedText{
							ZhCN: "开启后，Lemon-UNR MCP 服务可查看屏幕、操作桌面，并按系统能力使用 Guest Tools、SSH 或 ADB 访问此虚拟机",
							EnUS: "When enabled, MCP clients can view and control the display and use Guest Tools, SSH, or ADB according to the VM's capabilities",
						},
						Default: false,
						Scope:   "vm",
						Group:   "collaboration",
						Effect:  "immediate",
					},
					"username": {
						Type: "string",
						Title: plugin.LocalizedText{
							ZhCN: "SSH 登录用户名",
							EnUS: "SSH username",
						},
						Description: plugin.LocalizedText{
							ZhCN: "MCP SSH 工具使用的默认用户名（macOS / Linux）；留空则沿用虚拟机 SSH 设置中的用户名",
							EnUS: "Default username for MCP SSH tools (macOS / Linux); falls back to the VM's SSH username when empty",
						},
						Scope:  "vm",
						Group:  "collaboration",
						Effect: "immediate",
					},
					"login_password": {
						Type: "string",
						Title: plugin.LocalizedText{
							ZhCN: "系统登录 / 解锁密码",
							EnUS: "Login / unlock password",
						},
						Description: plugin.LocalizedText{
							ZhCN: "仅用于 vm_unlock 通过 QMP 直接键入解锁（DPAPI 加密存储，不进入剪贴板或日志）",
							EnUS: "Used only by vm_unlock via direct QMP keystrokes (DPAPI-encrypted, never sent to clipboard or logs)",
						},
						Secret: true,
						Scope:  "vm",
						Group:  "collaboration",
						Effect: "immediate",
					},
				},
			},
			DefaultEnabled: true,
		},
		Source:  plugin.SourceBuiltin,
		Trust:   plugin.TrustOfficial,
		Desired: desiredFn(IDMCP, true),
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			dataDir := ""
			if cb.MCPDataDir != nil {
				dataDir = cb.MCPDataDir()
			} else if cb.GetConfig != nil {
				cfg := cb.GetConfig()
				if cfg.DataRoot != "" {
					dataDir = filepath.Join(cfg.DataRoot, "plugins", "data", IDMCP)
				}
			}
			logFn := func(line string) {
				if cb.Log != nil {
					cb.Log("mcp", line)
				}
			}
			srv := mcp.New(dataDir, ver, logFn)
			if cb.NewMCPHost != nil {
				srv.BindHost(cb.NewMCPHost())
			}
			sc.Provide(ServiceMCP, "1.0.0", srv)
			sc.Registry().RegisterChannel(sc, "mcp", srv.Handle)
			sc.OnDispose(func() {
				srv.Close()
				if cb.OnMCPChanged != nil {
					cb.OnMCPChanged()
				}
			})
			if cb.OnMCPChanged != nil {
				cb.OnMCPChanged()
			}
			return nil
		},
	}
}

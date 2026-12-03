package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	LCodeStdioServerName = "lemon-unr"
	LCodeHTTPServerName  = "lemon-unr-http"
)

// LCodeConfigStatus describes the current registration state of Lemon-UNR MCP
// inside LCode's canonical user configuration file (~/.lcode/cli/config.json).
type LCodeConfigStatus struct {
	ConfigPath     string `json:"config_path"`
	ConfigExists   bool   `json:"config_exists"`
	StdioInstalled bool   `json:"stdio_installed"`
	StdioOutdated  bool   `json:"stdio_outdated"`
	HTTPInstalled  bool   `json:"http_installed"`
}

// ResolveLCodeConfigPath mirrors LCode's dataBaseStoragePaths / getDefaultConfigPath:
//   - %LCODE_DATA_BASE_DIR%/.lcode/cli/config.json when LCODE_DATA_BASE_DIR is set
//   - ~/.lcode/cli/config.json otherwise
func ResolveLCodeConfigPath() (string, error) {
	if base := strings.TrimSpace(os.Getenv("LCODE_DATA_BASE_DIR")); base != "" {
		return filepath.Join(filepath.Clean(base), ".lcode", "cli", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		home = strings.TrimSpace(os.Getenv("USERPROFILE"))
		if home == "" {
			home = strings.TrimSpace(os.Getenv("HOME"))
		}
	}
	if strings.TrimSpace(home) == "" {
		return "", errors.New("could not resolve user home directory for LCode config")
	}
	return filepath.Join(filepath.Clean(home), ".lcode", "cli", "config.json"), nil
}

// BuildLCodeStdioServerEntry constructs a strict-schema-valid LCode stdio MCP
// server entry tailored for Lemon-UNR (auto MCP 2026-07-28 negotiation,
// read-only auto-approval via "writes" mode, and generous cold-start budget).
func BuildLCodeStdioServerEntry(exePath string) map[string]any {
	return map[string]any{
		"type":                     "stdio",
		"command":                  filepath.Clean(exePath),
		"args":                     []string{"mcp"},
		"enabled":                  true,
		"protocolVersion":          "auto",
		"defaultToolsApprovalMode": "writes",
		"startupTimeoutMs":         15000,
		"timeoutMs":                60000,
	}
}

// BuildLCodeHTTPServerEntry constructs a strict-schema-valid LCode Streamable
// HTTP MCP server entry targeting Lemon-UNR's loopback 127.0.0.1 endpoint.
func BuildLCodeHTTPServerEntry(endpointURL, token string) map[string]any {
	return map[string]any{
		"type":                     "http",
		"url":                      strings.TrimSpace(endpointURL),
		"headers":                  map[string]string{"Authorization": "Bearer " + strings.TrimSpace(token)},
		"enabled":                  true,
		"protocolVersion":          "auto",
		"defaultToolsApprovalMode": "writes",
		"startupTimeoutMs":         10000,
		"timeoutMs":                60000,
	}
}

// BuildLCodeConfigSnippet wraps one server entry in LCode's canonical
// {"mcp": {"servers": { ... }}} JSON layout.
func BuildLCodeConfigSnippet(serverName string, entry map[string]any) (string, error) {
	doc := map[string]any{
		"mcp": map[string]any{
			"servers": map[string]any{
				serverName: entry,
			},
		},
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// InspectLCodeConfig checks whether Lemon-UNR MCP is registered in LCode's
// config.json without modifying any files.
func InspectLCodeConfig(configPath, exePath, httpEndpoint string) LCodeConfigStatus {
	st := LCodeConfigStatus{ConfigPath: configPath}
	if strings.TrimSpace(configPath) == "" {
		return st
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return st
	}
	st.ConfigExists = true
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return st
	}
	mcpSec, _ := root["mcp"].(map[string]any)
	servers, _ := mcpSec["servers"].(map[string]any)
	if servers == nil {
		return st
	}

	if entry, ok := servers[LCodeStdioServerName].(map[string]any); ok {
		enabled := true
		if v, has := entry["enabled"].(bool); has {
			enabled = v
		}
		cmd, _ := entry["command"].(string)
		if enabled && sameExecutablePath(cmd, exePath) && hasMCPArgs(entry["args"]) {
			st.StdioInstalled = true
		} else {
			st.StdioOutdated = true
		}
	}

	if httpEndpoint != "" {
		if entry, ok := servers[LCodeHTTPServerName].(map[string]any); ok {
			enabled := true
			if v, has := entry["enabled"].(bool); has {
				enabled = v
			}
			u, _ := entry["url"].(string)
			if enabled && strings.TrimSpace(u) == strings.TrimSpace(httpEndpoint) {
				st.HTTPInstalled = true
			}
		}
	}
	return st
}

// InstallToLCodeConfig safely merges one MCP server entry into LCode's
// config.json under mcp.servers.<serverName>, preserving all other keys and
// servers and replacing the file atomically.
func InstallToLCodeConfig(configPath, serverName string, entry map[string]any) error {
	configPath = strings.TrimSpace(configPath)
	serverName = strings.TrimSpace(serverName)
	if configPath == "" || serverName == "" {
		return errors.New("configPath and serverName are required")
	}

	root := map[string]any{}
	if raw, err := os.ReadFile(configPath); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" {
			if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
				return fmt.Errorf("parse LCode config %s: %w", configPath, err)
			}
			if root == nil {
				return fmt.Errorf("LCode config %s must contain a JSON object", configPath)
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read LCode config %s: %w", configPath, err)
	}

	var mcpSec map[string]any
	if existing, exists := root["mcp"]; exists && existing != nil {
		var ok bool
		mcpSec, ok = existing.(map[string]any)
		if !ok {
			return fmt.Errorf("LCode config %s has non-object mcp field", configPath)
		}
	} else {
		mcpSec = map[string]any{}
		root["mcp"] = mcpSec
	}

	var servers map[string]any
	if existing, exists := mcpSec["servers"]; exists && existing != nil {
		var ok bool
		servers, ok = existing.(map[string]any)
		if !ok {
			return fmt.Errorf("LCode config %s has non-object mcp.servers field", configPath)
		}
	} else {
		servers = map[string]any{}
		mcpSec["servers"] = servers
	}

	servers[serverName] = entry

	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("encode LCode config: %w", err)
	}
	encoded = append(encoded, '\n')

	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create LCode config directory %s: %w", dir, err)
	}
	tmpPath := fmt.Sprintf("%s.lemon-unr.%d.tmp", configPath, os.Getpid())
	if err := os.WriteFile(tmpPath, encoded, 0o600); err != nil {
		return fmt.Errorf("write temporary LCode config: %w", err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace LCode config %s: %w", configPath, err)
	}
	return nil
}

func sameExecutablePath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func hasMCPArgs(raw any) bool {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return false
	}
	first, _ := list[0].(string)
	return first == "mcp" || first == "plugin"
}

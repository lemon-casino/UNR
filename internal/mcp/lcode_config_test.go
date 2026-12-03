package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLCodeConfigInstallAndInspect(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LCODE_DATA_BASE_DIR", base)

	cfgPath, err := ResolveLCodeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(base, ".lcode", "cli", "config.json")
	if cfgPath != wantPath {
		t.Fatalf("ResolveLCodeConfigPath() = %q, want %q", cfgPath, wantPath)
	}

	// Seed an existing LCode config with unrelated keys and another MCP server.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `{
  "ui": { "locale": "zh-CN" },
  "mcp": {
    "servers": {
      "existing-server": {
        "type": "stdio",
        "command": "node",
        "args": ["server.js"]
      }
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	exe := filepath.Join(base, "lemon-unr.exe")
	if st := InspectLCodeConfig(cfgPath, exe, ""); !st.ConfigExists || st.StdioInstalled || st.StdioOutdated {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// Install stdio entry and confirm existing keys are preserved.
	if err := InstallToLCodeConfig(cfgPath, LCodeStdioServerName, BuildLCodeStdioServerEntry(exe)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed["ui"].(map[string]any); !ok {
		t.Fatalf("existing ui config lost: %s", raw)
	}
	servers := parsed["mcp"].(map[string]any)["servers"].(map[string]any)
	if _, ok := servers["existing-server"]; !ok {
		t.Fatalf("existing MCP server lost: %s", raw)
	}
	entry := servers[LCodeStdioServerName].(map[string]any)
	if entry["type"] != "stdio" || entry["protocolVersion"] != "auto" || entry["defaultToolsApprovalMode"] != "writes" {
		t.Fatalf("unexpected lemon-unr entry: %+v", entry)
	}

	if st := InspectLCodeConfig(cfgPath, exe, ""); !st.StdioInstalled || st.StdioOutdated {
		t.Fatalf("expected StdioInstalled=true, got %+v", st)
	}
	if st := InspectLCodeConfig(cfgPath, filepath.Join(base, "other", "lemon-unr.exe"), ""); st.StdioInstalled || !st.StdioOutdated {
		t.Fatalf("expected StdioOutdated=true when exe path moved, got %+v", st)
	}

	// Install HTTP entry alongside stdio.
	endpoint := "http://127.0.0.1:17865/mcp"
	if err := InstallToLCodeConfig(cfgPath, LCodeHTTPServerName, BuildLCodeHTTPServerEntry(endpoint, "tok-1234567890abcdef")); err != nil {
		t.Fatal(err)
	}
	if st := InspectLCodeConfig(cfgPath, exe, endpoint); !st.StdioInstalled || !st.HTTPInstalled {
		t.Fatalf("expected both StdioInstalled and HTTPInstalled, got %+v", st)
	}
}

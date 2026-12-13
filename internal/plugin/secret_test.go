package plugin

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestSecretSettingDPAPIAndBuiltinChannel(t *testing.T) {
	mgr, err := NewManager(ManagerOptions{DataRoot: t.TempDir(), HostVersion: "0.2.13"})
	if err != nil {
		t.Fatal(err)
	}
	def := PluginDef{
		Manifest: Manifest{
			Schema:  1,
			ID:      "builtin.test-chan",
			Version: "1.0.0",
			Name:    LocalizedText{EnUS: "Test Channel"},
			Contributes: Contributes{
				Channels: []ChannelContribution{{ID: "mcp", Framing: "jsonl"}},
			},
			Settings: &SettingsSchema{
				Scope: "vm",
				Properties: map[string]SettingProperty{
					"login_password": {Type: "string", Title: LocalizedText{EnUS: "Password"}, Secret: true},
				},
			},
		},
		Source:  SourceBuiltin,
		Trust:   TrustOfficial,
		Desired: true,
		Activate: func(_ context.Context, sc *Scope) error {
			sc.Registry().RegisterChannel(sc, "mcp", func(_ context.Context, msg json.RawMessage) (json.RawMessage, error) {
				return json.RawMessage(`{"echo":` + string(msg) + `}`), nil
			})
			return nil
		},
	}
	if err := mgr.Registry().Register(def); err != nil {
		t.Fatal(err)
	}
	mgr.Registry().Reconcile(context.Background())

	reply, err := mgr.ChannelMessage(context.Background(), "builtin.test-chan", "mcp", json.RawMessage(`{"ping":1}`))
	if err != nil {
		t.Fatalf("ChannelMessage failed: %v", err)
	}
	if string(reply) != `{"echo":{"ping":1}}` {
		t.Fatalf("unexpected channel reply: %s", reply)
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		if err := mgr.SetSettings("builtin.test-chan", "vm1", map[string]any{"login_password": "s3cr3t!"}); err != nil {
			t.Fatalf("SetSettings failed: %v", err)
		}
		masked := mgr.GetSettings("builtin.test-chan", "vm1", true)
		if masked["login_password"] != "••••••••" {
			t.Fatalf("expected masked secret, got %v", masked["login_password"])
		}
		raw := mgr.GetSettings("builtin.test-chan", "vm1", false)
		if s, _ := raw["login_password"].(string); !strings.HasPrefix(s, protectedSecretPrefix) {
			t.Fatalf("expected DPAPI protected prefix, got %q", s)
		}
		plain, err := mgr.SecretSetting("builtin.test-chan", "vm1", "login_password")
		if err != nil || plain != "s3cr3t!" {
			t.Fatalf("SecretSetting = (%q, %v), want s3cr3t!", plain, err)
		}
	}
}

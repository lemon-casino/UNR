package vmstart

import (
	"net"
	"testing"
)

func TestPortForwardsPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rules := []PortForwardRule{
		{Name: "Web", Protocol: "TCP", BindAddr: "", HostPort: 3000, GuestPort: 3000, Enabled: true},
		{Name: "VNC", Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 5900, GuestPort: 5900, Enabled: false},
	}
	if err := SavePortForwards(dir, rules); err != nil {
		t.Fatalf("SavePortForwards: %v", err)
	}
	got, err := ReadPortForwards(dir)
	if err != nil {
		t.Fatalf("ReadPortForwards: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rules, want 2", len(got))
	}
	if got[0].ID == "" || got[0].Protocol != "tcp" || got[0].BindAddr != "127.0.0.1" || got[0].HostPort != 3000 {
		t.Fatalf("unexpected rule 0: %+v", got[0])
	}
	if got[1].BindAddr != "0.0.0.0" || got[1].Enabled {
		t.Fatalf("unexpected rule 1: %+v", got[1])
	}

	// Clearing all rules removes the file cleanly.
	if err := SavePortForwards(dir, nil); err != nil {
		t.Fatalf("clear rules: %v", err)
	}
	got, err = ReadPortForwards(dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("after clear: %+v, %v", got, err)
	}
}

func TestProxyShareConfigRoundTripAndValidation(t *testing.T) {
	dir := t.TempDir()
	def := ReadProxyShareConfig(dir)
	if def.Enabled || def.Mode != "follow_host" {
		t.Fatalf("unexpected default: %+v", def)
	}
	if _, err := SaveProxyShareConfig(dir, ProxyShareConfig{Enabled: true, Mode: "custom", CustomURL: ""}); err == nil {
		t.Fatal("expected error for empty custom URL in custom mode")
	}
	if _, err := SaveProxyShareConfig(dir, ProxyShareConfig{Enabled: true, Mode: "custom", CustomURL: "ftp://127.0.0.1:21"}); err == nil {
		t.Fatal("expected error for unsupported proxy scheme")
	}
	saved, err := SaveProxyShareConfig(dir, ProxyShareConfig{
		Enabled:      true,
		Mode:         "custom",
		CustomURL:    "127.0.0.1:7890",
		ApplyToShell: true,
	})
	if err != nil {
		t.Fatalf("SaveProxyShareConfig: %v", err)
	}
	if saved.CustomURL != "http://127.0.0.1:7890" {
		t.Fatalf("CustomURL = %q", saved.CustomURL)
	}
	loaded := ReadProxyShareConfig(dir)
	if loaded != saved {
		t.Fatalf("loaded %+v != saved %+v", loaded, saved)
	}
}

func TestCheckPortConflictAndSuggestFreeSSHPort(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	selfRules := []PortForwardRule{
		{ID: "r1", Name: "Web", Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 3000, GuestPort: 3000, Enabled: true},
	}
	others := []OtherVMPorts{
		{VMName: "macos-15", SSHPort: 2222, Rules: []PortForwardRule{
			{ID: "r2", Name: "API", Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 8080, GuestPort: 8080, Enabled: true},
		}},
	}

	if c := CheckPortConflict("tcp", "127.0.0.1", 2223, "", true, 2223, selfRules, others, nil, false, false); c == nil || c.Code != "same_vm_ssh" {
		t.Fatalf("expected same_vm_ssh, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", 3000, "", true, 2223, selfRules, others, nil, false, false); c == nil || c.Code != "same_vm_rule" {
		t.Fatalf("expected same_vm_rule, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", 3000, "r1", true, 2223, selfRules, others, nil, false, false); c != nil {
		t.Fatalf("excluded rule should not conflict, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", 2222, "", false, 0, nil, others, nil, false, false); c == nil || c.Code != "other_vm_ssh" || c.Detail != "macos-15" {
		t.Fatalf("expected other_vm_ssh, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", 8080, "", false, 0, nil, others, nil, false, false); c == nil || c.Code != "other_vm_rule" {
		t.Fatalf("expected other_vm_rule, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", 19847, "", false, 0, nil, nil, nil, false, false); c == nil || c.Code != "reserved_service" {
		t.Fatalf("expected reserved_service, got %+v", c)
	}
	if c := CheckPortConflict("tcp", "127.0.0.1", busyPort, "", false, 0, nil, nil, nil, true, false); c == nil || c.Code != "host_in_use" {
		t.Fatalf("expected host_in_use for port %d, got %+v", busyPort, c)
	}
	// Active forward owned by the VM itself must not be flagged as host_in_use.
	if c := CheckPortConflict("tcp", "127.0.0.1", busyPort, "", false, 0, nil, nil, nil, true, true); c != nil {
		t.Fatalf("activeSelf should suppress host_in_use, got %+v", c)
	}

	used := map[int]bool{2222: true, 2223: true}
	if got := SuggestFreeSSHPort(used, 2222, false); got != 2224 {
		t.Fatalf("SuggestFreeSSHPort = %d, want 2224", got)
	}
}

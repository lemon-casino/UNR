package reims

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelocateRegisteredVMsDriveLetterChange(t *testing.T) {
	newRoot := t.TempDir()
	regDir := filepath.Join(newRoot, "config", "reims-ctl")
	vmDir := filepath.Join(newRoot, "data", "reims-ctl", "vms", "macos-26")
	if err := os.MkdirAll(regDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "vm.toml"), []byte("name = \"macos-26\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldStaleDir := filepath.Join(filepath.Dir(newRoot), "missing-drive-root", "data", "reims-ctl", "vms", "macos-26")
	vmsToml := "[[vm]]\nname = \"macos-26\"\ndir = " + strconvQuote(oldStaleDir) + "\nextra = \"keep\"\n"
	regPath := filepath.Join(regDir, "vms.toml")
	if err := os.WriteFile(regPath, []byte(vmsToml), 0o644); err != nil {
		t.Fatal(err)
	}

	updated, err := relocateRegisteredVMsInDir(regDir, newRoot, "")
	if err != nil {
		t.Fatalf("relocateRegisteredVMsInDir: %v", err)
	}
	if updated != 1 {
		t.Fatalf("updated = %d, want 1", updated)
	}
	raw, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, "extra = 'keep'") && !strings.Contains(got, `extra = "keep"`) {
		t.Fatalf("unknown field lost in rewritten vms.toml:\n%s", got)
	}
	if !strings.Contains(strings.ToLower(got), strings.ToLower(filepath.Base(vmDir))) {
		t.Fatalf("expected updated dir in vms.toml:\n%s", got)
	}
}

func strconvQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

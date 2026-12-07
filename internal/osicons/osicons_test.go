package osicons

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxAndAndroidIconsEmbeddedAndValidICO(t *testing.T) {
	if Has("macos") || Has("") {
		t.Fatal("macos and empty osKind should not override runtime icon")
	}
	for _, kind := range []string{"linux", "android"} {
		if !Has(kind) {
			t.Fatalf("expected embedded %s icon", kind)
		}
		raw, ok := Bytes(kind)
		if !ok || len(raw) < 22 {
			t.Fatalf("unexpected %s icon payload: ok=%v len=%d", kind, ok, len(raw))
		}
		reserved := binary.LittleEndian.Uint16(raw[0:2])
		typ := binary.LittleEndian.Uint16(raw[2:4])
		count := binary.LittleEndian.Uint16(raw[4:6])
		if reserved != 0 || typ != 1 || count < 4 {
			t.Fatalf("invalid %s ICO header: reserved=%d type=%d count=%d", kind, reserved, typ, count)
		}
	}
}

func TestMaterialize(t *testing.T) {
	dir := t.TempDir()
	path, ok, err := Materialize(dir, "linux")
	if err != nil || !ok {
		t.Fatalf("Materialize(linux) = (%q, %v, %v), want ok", path, ok, err)
	}
	wantPath := filepath.Join(dir, "os-icons", "linux.ico")
	if path != wantPath {
		t.Fatalf("path = %q, want %q", path, wantPath)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", path, err)
	}
	want, _ := Bytes("linux")
	if !bytes.Equal(got, want) {
		t.Fatalf("materialized icon mismatch: got %d bytes, want %d", len(got), len(want))
	}

	// Stale file should be replaced on next Materialize call.
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}
	path2, ok, err := Materialize(dir, "linux")
	if err != nil || !ok || path2 != wantPath {
		t.Fatalf("second Materialize = (%q, %v, %v)", path2, ok, err)
	}
	got2, err := os.ReadFile(path2)
	if err != nil || !bytes.Equal(got2, want) {
		t.Fatalf("stale icon was not refreshed: err=%v len=%d", err, len(got2))
	}

	if p, ok, err := Materialize(dir, "macos"); err != nil || ok || p != "" {
		t.Fatalf("Materialize(macos) = (%q, %v, %v), want empty/false/nil", p, ok, err)
	}
}

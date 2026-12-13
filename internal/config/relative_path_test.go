package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRelativeDataPath(t *testing.T) {
	root := t.TempDir()
	nestedDir := filepath.Join(root, "data", "reims-ctl", "vms", "tahoe")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	diskPath := filepath.Join(nestedDir, "disk.qcow2")
	if err := os.WriteFile(diskPath, []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Existing file under root.
	rel, ok := RelativeDataPath(root, diskPath)
	wantDisk := filepath.Join("data", "reims-ctl", "vms", "tahoe", "disk.qcow2")
	if !ok || rel != wantDisk {
		t.Fatalf("RelativeDataPath(existing) = (%q, %v), want (%q, true)", rel, ok, wantDisk)
	}

	// Missing leaf file (for example a stopped VM's Unix socket) whose parent exists.
	sockPath := filepath.Join(nestedDir, "mgmt.sock")
	relSock, ok := RelativeDataPath(root, sockPath)
	wantSock := filepath.Join("data", "reims-ctl", "vms", "tahoe", "mgmt.sock")
	if !ok || relSock != wantSock {
		t.Fatalf("RelativeDataPath(missing leaf) = (%q, %v), want (%q, true)", relSock, ok, wantSock)
	}

	// Sibling prefix directory outside root must not match.
	sibling := root + "-other"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sibling) })
	if relOut, ok := RelativeDataPath(root, filepath.Join(sibling, "disk.qcow2")); ok {
		t.Fatalf("RelativeDataPath(outside) = (%q, true), want false", relOut)
	}

	// Relative inputs are rejected.
	if relRel, ok := RelativeDataPath("relative/root", diskPath); ok {
		t.Fatalf("RelativeDataPath(rel root) = (%q, true), want false", relRel)
	}
	if relRel, ok := RelativeDataPath(root, "data/disk.qcow2"); ok {
		t.Fatalf("RelativeDataPath(rel target) = (%q, true), want false", relRel)
	}
}

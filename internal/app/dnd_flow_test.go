package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
)

func TestDeliverPathsToGuestFallbackSupportsFilesAndFolders(t *testing.T) {
	dataRoot := t.TempDir()
	srcRoot := t.TempDir()

	filePath := filepath.Join(srcRoot, "hello.txt")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(srcRoot, "Projects")
	if err := os.MkdirAll(filepath.Join(dirPath, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "sub", "note.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.DataRoot = dataRoot
	a := &App{cfg: cfg}

	names, err := a.DeliverPathsToGuest("mac", []string{filePath, dirPath})
	if err != nil {
		t.Fatalf("DeliverPathsToGuest: %v", err)
	}
	if len(names) != 2 || names[0] != "hello.txt" || names[1] != "Projects" {
		t.Fatalf("names = %v, want [hello.txt Projects]", names)
	}

	shared := a.vmSharedDir("mac")
	if b, err := os.ReadFile(filepath.Join(shared, "hello.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("shared hello.txt = (%q, %v)", string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(shared, "Projects", "sub", "note.txt")); err != nil || string(b) != "ok" {
		t.Fatalf("shared nested file = (%q, %v)", string(b), err)
	}
}

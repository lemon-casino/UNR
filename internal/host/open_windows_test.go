//go:build windows

package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindWindowsExplorerWithoutPATH(t *testing.T) {
	t.Setenv("PATH", "")
	got := findWindowsExplorer()
	if got == "" {
		t.Fatal("findWindowsExplorer returned empty path when PATH is empty")
	}
	if !strings.EqualFold(filepath.Base(got), "explorer.exe") {
		t.Fatalf("unexpected explorer path: %q", got)
	}
	if st, err := os.Stat(got); err != nil || st.IsDir() {
		t.Fatalf("explorer path %q is not an existing file: %v", got, err)
	}
}

func TestFindWindowsPowerShellWithoutPATH(t *testing.T) {
	t.Setenv("PATH", "")
	got := FindWindowsSystemBinary("powershell.exe", filepath.Join("System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	if got == "" {
		t.Fatal("expected powershell.exe fallback when PATH is empty")
	}
	if st, err := os.Stat(got); err != nil || st.IsDir() {
		t.Fatalf("powershell path %q is not an existing file: %v", got, err)
	}
}

func TestRevealExplorerCommandLine(t *testing.T) {
	const path = `C:\Lemon data\reports\diag, 你好.zip`
	const want = `explorer.exe /select,"C:\Lemon data\reports\diag, 你好.zip"`
	if got := explorerSelectCommandLine(path); got != want {
		t.Fatalf("Explorer command line = %q, want %q", got, want)
	}
}

package control

import (
	"runtime"
	"strings"
	"testing"
)

func TestPipeNameForExecutableNormalizesCaseOnWindows(t *testing.T) {
	a := pipeNameForExecutable(`C:\Apps\Lemon-UNR\lemon-unr.exe`)
	b := pipeNameForExecutable(`c:\apps\lemon-unr\LEMON-UNR.EXE`)
	if !strings.HasPrefix(a, `\\.\pipe\lemon-unr-control-`) {
		t.Fatalf("unexpected pipe name prefix: %s", a)
	}
	if runtime.GOOS == "windows" && a != b {
		t.Fatalf("expected case-insensitive pipe names on Windows: %s vs %s", a, b)
	}
}

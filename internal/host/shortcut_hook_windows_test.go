//go:build windows

package host

import (
	"testing"
	"unsafe"
)

func TestWinKeybdInputMatchesWin32InputSize(t *testing.T) {
	if got, want := unsafe.Sizeof(winKeybdInput{}), unsafe.Sizeof(winMouseInput{}); got != want {
		t.Fatalf("sizeof(winKeybdInput) = %d, want %d (must match Win32 INPUT)", got, want)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(winKeybdInput{}) != 40 {
		t.Fatalf("amd64 sizeof(winKeybdInput) = %d, want 40", unsafe.Sizeof(winKeybdInput{}))
	}
}

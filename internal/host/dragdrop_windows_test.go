//go:build windows

package host

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"unsafe"
)

func TestOLECOMStructSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(formatEtc{}); got != 32 {
			t.Fatalf("sizeof(formatEtc) = %d, want 32", got)
		}
		if got := unsafe.Sizeof(stgMedium{}); got != 24 {
			t.Fatalf("sizeof(stgMedium) = %d, want 24", got)
		}
		if got := unsafe.Sizeof(guiThreadInfo{}); got != 72 {
			t.Fatalf("sizeof(guiThreadInfo) = %d, want 72", got)
		}
	}
	if got := unsafe.Sizeof(dropFilesHeader{}); got != 20 {
		t.Fatalf("sizeof(dropFilesHeader) = %d, want 20", got)
	}
}

func TestCFHDropDataObjectRoundTrip(t *testing.T) {
	want := []string{
		`C:\Users\Test\Desktop\report.pdf`,
		`D:\项目资料\测试文件夹`,
	}
	do := newOLEDataObject(want)
	defer doRelease(do.addr)

	raw := &do.raw
	if !dataObjHasHDrop(raw) {
		t.Fatal("dataObjHasHDrop returned false for our CF_HDROP IDataObject")
	}
	got := dataObjReadHDrop(raw)
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("dataObjReadHDrop = %v, want %v", got, want)
	}

	// Verify IEnumFORMATETC enumerates exactly one CF_HDROP entry.
	var enumPtr uintptr
	if hr := doEnumFormatEtc(do.addr, 1, &enumPtr); hr != sOK || enumPtr == 0 {
		t.Fatalf("EnumFormatEtc failed: hr=0x%x ptr=0x%x", hr, enumPtr)
	}
	defer efRelease(enumPtr)
	var fe formatEtc
	var fetched uint32
	if hr := efNext(enumPtr, 1, &fe, &fetched); hr != sOK || fetched != 1 || fe.cfFormat != cfHDrop {
		t.Fatalf("efNext = (hr=0x%x, fetched=%d, cf=%d)", hr, fetched, fe.cfFormat)
	}
	if hr := efNext(enumPtr, 1, &fe, &fetched); hr != sFalse || fetched != 0 {
		t.Fatalf("second efNext = (hr=0x%x, fetched=%d), want S_FALSE", hr, fetched)
	}
}

func TestDragDropBridgeOnDemandLifecycle(t *testing.T) {
	b := NewDragDropBridge(DragDropCallbacks{})
	defer b.Close()

	if b.IsActive() {
		t.Fatal("bridge should be inactive with no targets")
	}
	b.SetTargets([]IMETarget{{VMName: "mac", VMDir: t.TempDir(), PID: 5555}})
	if !b.IsActive() {
		t.Fatal("bridge should activate when a running VM target is registered")
	}
	b.mu.Lock()
	r := b.runner
	b.mu.Unlock()
	if r == nil || r.staThreadID == 0 || r.hookThreadID == 0 {
		t.Fatalf("expected active STA and hook threads, got sta=%v hook=%v", r.staThreadID, r.hookThreadID)
	}
	if r.staThreadID == r.hookThreadID {
		t.Fatalf("WH_MOUSE_LL must run on its own OS thread, got same tid %d", r.staThreadID)
	}
	if r.hwnd == 0 || r.dragHwnd == 0 || r.hwnd == r.dragHwnd {
		t.Fatalf("expected distinct overlay and drag windows, got hwnd=0x%x dragHwnd=0x%x", r.hwnd, r.dragHwnd)
	}
	b.SetTargets(nil)
	if b.IsActive() {
		t.Fatal("bridge should tear down cleanly when no VMs are running")
	}
}

func TestDropSourceCancelAndPointHelpers(t *testing.T) {
	var cancel atomic.Bool
	ds := newOLEDropSource(&cancel)
	defer dsRelease(ds.addr)

	if hr := dsQueryContinueDrag(ds.addr, 1, mkLButton); hr != dragDropSCancel {
		t.Fatalf("escape should cancel, got 0x%x", hr)
	}
	if hr := dsQueryContinueDrag(ds.addr, 0, mkLButton|mkRButton); hr != dragDropSCancel {
		t.Fatalf("right button should cancel, got 0x%x", hr)
	}
	cancel.Store(true)
	if hr := dsQueryContinueDrag(ds.addr, 0, mkLButton); hr != dragDropSCancel {
		t.Fatalf("watchdog forceCancel should cancel, got 0x%x", hr)
	}

	// Negative coordinates on secondary monitors to the left/top of primary must round-trip.
	pt := point{X: -1920, Y: -240}
	if got := unpackPoint(packPoint(pt)); got != pt {
		t.Fatalf("packPoint/unpackPoint = %+v, want %+v", got, pt)
	}
	rc := WindowRect{Left: 100, Top: 50, Right: 900, Bottom: 650}
	if pointInRect(point{X: 200, Y: 30}, rc) {
		t.Fatal("titlebar point above client rect must not match pointInRect")
	}
	if !pointInRect(point{X: 200, Y: 100}, rc) {
		t.Fatal("interior point must match pointInRect")
	}
}

func TestCopyPathsToDirFilesFoldersAndDedup(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	filePath := filepath.Join(src, "doc.txt")
	if err := os.WriteFile(filePath, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	folderPath := filepath.Join(src, "MyFolder")
	if err := os.MkdirAll(filepath.Join(folderPath, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folderPath, "inner", "a.txt"), []byte("nested"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate collisions in dst.
	if err := os.WriteFile(filepath.Join(dst, "doc.txt"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dst, "MyFolder"), 0o755); err != nil {
		t.Fatal(err)
	}

	names, err := CopyPathsToDir([]string{filePath, folderPath}, dst)
	if err != nil {
		t.Fatalf("CopyPathsToDir: %v", err)
	}
	if len(names) != 2 || names[0] != "doc (2).txt" || names[1] != "MyFolder (2)" {
		t.Fatalf("names = %v, want [doc (2).txt MyFolder (2)]", names)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "doc.txt")); err != nil || string(b) != "existing" {
		t.Fatalf("existing file overwritten: %q %v", string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "MyFolder (2)", "inner", "a.txt")); err != nil || string(b) != "nested" {
		t.Fatalf("nested file missing: %q %v", string(b), err)
	}

	// Guard: copying a directory into itself must fail safely.
	if _, err := CopyPathsToDir([]string{dst}, dst); err == nil {
		t.Fatal("expected error when copying folder into itself")
	}
}

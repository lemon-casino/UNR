//go:build windows

package host

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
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
		if got := unsafe.Sizeof(comVariant{}); got != 24 {
			t.Fatalf("sizeof(comVariant) = %d, want 24", got)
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

func TestCreateShellDataObjectRoundTrip(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	coHR, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if coHR == sOK || coHR == sFalse {
		defer procCoUninitialize.Call()
	}

	dir := t.TempDir()
	f1 := filepath.Join(dir, "alpha.txt")
	f2 := filepath.Join(dir, "中文文件.txt")
	if err := os.WriteFile(f1, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}

	obj := createShellDataObject([]string{f1, f2})
	if obj == nil {
		t.Fatal("createShellDataObject returned nil for same-folder files")
	}
	defer releaseCOMDataObject(obj)

	if !dataObjHasHDrop(obj) {
		t.Fatal("native Shell IDataObject did not advertise CF_HDROP")
	}
	got := dataObjReadHDrop(obj)
	if len(got) != 2 || !strings.EqualFold(got[0], f1) || !strings.EqualFold(got[1], f2) {
		t.Fatalf("dataObjReadHDrop = %v, want [%s %s]", got, f1, f2)
	}

	// Files from different parent folders must cleanly return nil so caller falls back.
	other := filepath.Join(t.TempDir(), "other.txt")
	if err := os.WriteFile(other, []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cross := createShellDataObject([]string{f1, other}); cross != nil {
		releaseCOMDataObject(cross)
		t.Fatal("expected nil for cross-directory shell data object")
	}
}

func TestComputeDesktopDropPositions(t *testing.T) {
	view := WindowRect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	spacing := point{X: 100, Y: 100}

	// Single item centers its icon cell under the drop cursor.
	pts := computeDesktopDropPositions(point{X: 650, Y: 450}, spacing, view, 1)
	if len(pts) != 1 || pts[0] != (point{X: 600, Y: 400}) {
		t.Fatalf("single drop pos = %+v, want [{600 400}]", pts)
	}

	// Edge drops clamp cleanly into the desktop bounds.
	edge := computeDesktopDropPositions(point{X: 10, Y: 10}, spacing, view, 1)
	if len(edge) != 1 || edge[0] != (point{X: 0, Y: 0}) {
		t.Fatalf("top-left clamp = %+v, want [{0 0}]", edge)
	}

	// Multiple items stack downward and wrap to the next column past view bottom.
	multi := computeDesktopDropPositions(point{X: 550, Y: 900}, spacing, view, 3)
	if len(multi) != 3 {
		t.Fatalf("len(multi) = %d, want 3", len(multi))
	}
	if multi[0] != (point{X: 500, Y: 850}) {
		t.Fatalf("multi[0] = %+v, want {500 850}", multi[0])
	}
	if multi[1] != (point{X: 600, Y: 0}) || multi[2] != (point{X: 600, Y: 100}) {
		t.Fatalf("multi wrap = %+v", multi)
	}
}

func TestFilterNewDesktopNames(t *testing.T) {
	desk := t.TempDir()
	existing := filepath.Join(desk, "already.txt")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := filterNewDesktopNames(desk, []string{
		`C:\stage\already.txt`,
		`C:\stage\brand-new.png`,
		`C:\stage\文件夹`,
	})
	if len(got) != 2 || got[0] != "brand-new.png" || got[1] != "文件夹" {
		t.Fatalf("filterNewDesktopNames = %v, want [brand-new.png 文件夹]", got)
	}
}

func TestDesktopFolderViewInspectReadOnly(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	coHR, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if coHR == sOK || coHR == sFalse {
		defer procCoUninitialize.Call()
	}

	view, ok := openDesktopFolderView()
	if !ok {
		t.Skip("Windows Desktop ShellView not available in this session")
	}
	defer view.close()

	var count int32
	syscall.SyscallN(view.fv.vtable.itemCount, uintptr(unsafe.Pointer(view.fv)), 0, uintptr(unsafe.Pointer(&count)))
	var sample []point
	for i := int32(0); i < count && i < 8; i++ {
		var pidl uintptr
		hr, _, _ := syscall.SyscallN(view.fv.vtable.item, uintptr(unsafe.Pointer(view.fv)), uintptr(i), uintptr(unsafe.Pointer(&pidl)))
		if int32(hr) >= 0 && pidl != 0 {
			if pos, ok := view.itemPosition(pidl); ok {
				sample = append(sample, pos)
			}
			procCoTaskMemFree.Call(pidl)
		}
	}
	t.Logf("Desktop IFolderView: hwnd=0x%x autoArrange=%v spacing=%+v clientRect=%+v items=%d samplePos=%+v",
		view.listViewHwnd, view.autoArrange, view.spacing, view.viewRect, count, sample)
	if view.spacing.X <= 0 || view.spacing.Y <= 0 {
		t.Fatalf("invalid desktop spacing: %+v", view.spacing)
	}

	// Verify parseDesktopItem resolves a real Desktop file into a child PIDL
	// accepted by IFolderView::GetItemPosition (100% read-only).
	if deskDir := WindowsDesktopDir(); deskDir != "" {
		if entries, err := os.ReadDir(deskDir); err == nil {
			for _, ent := range entries {
				name := ent.Name()
				if strings.EqualFold(name, "desktop.ini") || strings.HasPrefix(name, ".") {
					continue
				}
				fullP, childP := parseDesktopItem(filepath.Join(deskDir, name))
				if fullP == 0 || childP == 0 {
					t.Fatalf("parseDesktopItem(%q) failed", name)
				}
				pos, found := view.itemPosition(childP)
				procCoTaskMemFree.Call(fullP)
				t.Logf("parseDesktopItem(%q) -> itemPosition=%+v found=%v", name, pos, found)
				if !found {
					t.Fatalf("IFolderView::GetItemPosition did not recognize child PIDL for Desktop item %q", name)
				}
				break
			}
		}
	}
}

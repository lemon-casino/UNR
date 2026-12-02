//go:build windows

package host

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	coinitApartmentThreaded = 0x2
	clsctxLocalServer       = 0x4

	vtEmpty = 0
	vtI4    = 3

	csidlDesktop     = 0
	swcDesktop       = 0x00000008
	swfoNeedDispatch = 0x00000001

	svsiSelect         = 0x00000001
	svsiDeselectOthers = 0x00000004
	svsiPositionItem   = 0x00000002

	shcneCreate    = 0x00000002
	shcneMkdir     = 0x00000008
	shcneUpdateDir = 0x00001000
	shcnfPathW     = 0x0005
	shcnfFlush     = 0x1000

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	rpcEChangedMode uintptr = 0x80010106
)

var (
	procScreenToClient     = user32.NewProc("ScreenToClient")
	procFindWindowExW      = user32.NewProc("FindWindowExW")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procSHParseDisplayName = dndShell32.NewProc("SHParseDisplayName")
	procSHBindToParent     = dndShell32.NewProc("SHBindToParent")
	procILFindLastID       = dndShell32.NewProc("ILFindLastID")
	procSHChangeNotify     = dndShell32.NewProc("SHChangeNotify")

	clsidShellWindows   = windows.GUID{Data1: 0x9BA05972, Data2: 0xF6A8, Data3: 0x11CF, Data4: [8]byte{0xA4, 0x42, 0x00, 0xA0, 0xC9, 0x0A, 0x8F, 0x39}}
	iidIShellWindows    = windows.GUID{Data1: 0x85CB6900, Data2: 0x4D95, Data3: 0x11CF, Data4: [8]byte{0x96, 0x0C, 0x00, 0x80, 0xC7, 0xF4, 0xEE, 0x85}}
	iidIServiceProvider = windows.GUID{Data1: 0x6D5140C1, Data2: 0x7436, Data3: 0x11CE, Data4: [8]byte{0x80, 0x34, 0x00, 0xAA, 0x00, 0x60, 0x09, 0xFA}}
	sidSTopLevelBrowser = windows.GUID{Data1: 0x4C96BE40, Data2: 0x915C, Data3: 0x11CF, Data4: [8]byte{0x99, 0xD3, 0x00, 0xAA, 0x00, 0x4A, 0xE8, 0x37}}
	iidIShellBrowser    = windows.GUID{Data1: 0x000214E2, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIFolderView      = windows.GUID{Data1: 0xCDE725B0, Data2: 0xCCC9, Data3: 0x4519, Data4: [8]byte{0x91, 0x7E, 0x32, 0x5D, 0x72, 0xFA, 0xB4, 0xCE}}
	iidIShellFolder     = windows.GUID{Data1: 0x000214E6, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// comVariant mirrors Win32 VARIANT (24 bytes on amd64, 16 bytes on 386).
type comVariant struct {
	vt  uint16
	r1  uint16
	r2  uint16
	r3  uint16
	val [2]uintptr
}

func variantEmpty() comVariant {
	return comVariant{vt: vtEmpty}
}

func variantI4(v int32) comVariant {
	return comVariant{vt: vtI4, val: [2]uintptr{uintptr(uint32(v)), 0}}
}

type comUnknownVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
}

type comUnknownRaw struct {
	vtable *comUnknownVTable
}

func (u *comUnknownRaw) release() {
	if u != nil && u.vtable != nil {
		syscall.SyscallN(u.vtable.release, uintptr(unsafe.Pointer(u)))
	}
}

func (u *comUnknownRaw) queryInterface(iid *windows.GUID, ppv unsafe.Pointer) uintptr {
	if u == nil || u.vtable == nil {
		return ePointer
	}
	hr, _, _ := syscall.SyscallN(
		u.vtable.queryInterface,
		uintptr(unsafe.Pointer(u)),
		uintptr(unsafe.Pointer(iid)),
		uintptr(ppv),
	)
	return hr
}

type comShellWindowsVTable struct {
	comUnknownVTable
	getTypeInfoCount uintptr
	getTypeInfo      uintptr
	getIDsOfNames    uintptr
	invoke           uintptr
	getCount         uintptr
	item             uintptr
	newEnum          uintptr
	register         uintptr
	registerPending  uintptr
	revoke           uintptr
	onNavigate       uintptr
	onActivated      uintptr
	findWindowSW     uintptr
}

type comShellWindowsRaw struct {
	vtable *comShellWindowsVTable
}

func (sw *comShellWindowsRaw) release() {
	if sw != nil && sw.vtable != nil {
		syscall.SyscallN(sw.vtable.release, uintptr(unsafe.Pointer(sw)))
	}
}

type comServiceProviderVTable struct {
	comUnknownVTable
	queryService uintptr
}

type comServiceProviderRaw struct {
	vtable *comServiceProviderVTable
}

func (sp *comServiceProviderRaw) release() {
	if sp != nil && sp.vtable != nil {
		syscall.SyscallN(sp.vtable.release, uintptr(unsafe.Pointer(sp)))
	}
}

type comShellBrowserVTable struct {
	comUnknownVTable
	getWindow            uintptr
	contextSensitiveHelp uintptr
	insertMenusSB        uintptr
	setMenuSB            uintptr
	removeMenusSB        uintptr
	setStatusTextSB      uintptr
	enableModelessSB     uintptr
	translateAccelerator uintptr
	browseObject         uintptr
	getViewStateStream   uintptr
	getControlWindow     uintptr
	sendControlMsg       uintptr
	queryActiveShellView uintptr
}

type comShellBrowserRaw struct {
	vtable *comShellBrowserVTable
}

func (sb *comShellBrowserRaw) release() {
	if sb != nil && sb.vtable != nil {
		syscall.SyscallN(sb.vtable.release, uintptr(unsafe.Pointer(sb)))
	}
}

type comShellViewVTable struct {
	comUnknownVTable
	getWindow uintptr
}

type comShellViewRaw struct {
	vtable *comShellViewVTable
}

func (sv *comShellViewRaw) release() {
	if sv != nil && sv.vtable != nil {
		syscall.SyscallN(sv.vtable.release, uintptr(unsafe.Pointer(sv)))
	}
}

type comFolderViewVTable struct {
	comUnknownVTable
	getCurrentViewMode     uintptr
	setCurrentViewMode     uintptr
	getFolder              uintptr
	item                   uintptr
	itemCount              uintptr
	items                  uintptr
	getSelectionMarkedItem uintptr
	getFocusedItem         uintptr
	getItemPosition        uintptr
	getSpacing             uintptr
	getDefaultSpacing      uintptr
	getAutoArrange         uintptr
	selectItem             uintptr
	selectAndPositionItems uintptr
}

type comFolderViewRaw struct {
	vtable *comFolderViewVTable
}

func (fv *comFolderViewRaw) release() {
	if fv != nil && fv.vtable != nil {
		syscall.SyscallN(fv.vtable.release, uintptr(unsafe.Pointer(fv)))
	}
}

type comShellFolderVTable struct {
	comUnknownVTable
	parseDisplayName uintptr
	enumObjects      uintptr
	bindToObject     uintptr
	bindToStorage    uintptr
	compareIDs       uintptr
	createViewObject uintptr
	getAttributesOf  uintptr
	getUIObjectOf    uintptr
}

type comShellFolderRaw struct {
	vtable *comShellFolderVTable
}

func (sf *comShellFolderRaw) release() {
	if sf != nil && sf.vtable != nil {
		syscall.SyscallN(sf.vtable.release, uintptr(unsafe.Pointer(sf)))
	}
}

// createShellDataObject builds a native Windows Shell IDataObject for files or
// directories sharing one parent directory via SHBindToParent + GetUIObjectOf.
// Explorer preserves drop-point Desktop icon placement and native drag visuals
// for Shell IDataObjects (unlike bare CF_HDROP-only objects without SetData).
func createShellDataObject(paths []string) *comDataObjectRaw {
	if len(paths) == 0 {
		return nil
	}
	clean := make([]string, 0, len(paths))
	var commonParent string
	for _, raw := range paths {
		p := filepath.Clean(raw)
		if p == "" {
			continue
		}
		dir := filepath.Dir(p)
		if commonParent == "" {
			commonParent = dir
		} else if !strings.EqualFold(dir, commonParent) {
			return nil
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return nil
	}

	fullPIDLs := make([]uintptr, 0, len(clean))
	defer func() {
		for _, pidl := range fullPIDLs {
			if pidl != 0 {
				procCoTaskMemFree.Call(pidl)
			}
		}
	}()
	for _, p := range clean {
		utf16Path, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return nil
		}
		var pidl uintptr
		hr, _, _ := procSHParseDisplayName.Call(
			uintptr(unsafe.Pointer(utf16Path)),
			0,
			uintptr(unsafe.Pointer(&pidl)),
			0,
			0,
		)
		if int32(hr) < 0 || pidl == 0 {
			return nil
		}
		fullPIDLs = append(fullPIDLs, pidl)
	}

	var parentFolder *comShellFolderRaw
	var firstChild uintptr
	hr, _, _ := procSHBindToParent.Call(
		fullPIDLs[0],
		uintptr(unsafe.Pointer(&iidIShellFolder)),
		uintptr(unsafe.Pointer(&parentFolder)),
		uintptr(unsafe.Pointer(&firstChild)),
	)
	if int32(hr) < 0 || parentFolder == nil {
		return nil
	}
	defer parentFolder.release()

	childPIDLs := make([]uintptr, len(fullPIDLs))
	childPIDLs[0] = firstChild
	for i := 1; i < len(fullPIDLs); i++ {
		child, _, _ := procILFindLastID.Call(fullPIDLs[i])
		if child == 0 {
			return nil
		}
		childPIDLs[i] = child
	}

	var dataObj *comDataObjectRaw
	hr, _, _ = syscall.SyscallN(
		parentFolder.vtable.getUIObjectOf,
		uintptr(unsafe.Pointer(parentFolder)),
		0,
		uintptr(len(childPIDLs)),
		uintptr(unsafe.Pointer(&childPIDLs[0])),
		uintptr(unsafe.Pointer(&iidIDataObject)),
		0,
		uintptr(unsafe.Pointer(&dataObj)),
	)
	if int32(hr) < 0 || dataObj == nil {
		return nil
	}
	return dataObj
}

func releaseCOMDataObject(obj *comDataObjectRaw) {
	if obj != nil && obj.vtable != nil {
		syscall.SyscallN(obj.vtable.release, uintptr(unsafe.Pointer(obj)))
	}
}

type desktopFolderView struct {
	fv           *comFolderViewRaw
	listViewHwnd uintptr
	autoArrange  bool
	spacing      point
	viewRect     WindowRect
}

func (d *desktopFolderView) close() {
	if d == nil {
		return
	}
	if d.fv != nil {
		d.fv.release()
		d.fv = nil
	}
}

// openDesktopFolderView acquires the Windows Desktop's IFolderView and backing
// IShellFolder through the documented IShellWindows -> IServiceProvider ->
// IShellBrowser -> IShellView -> IFolderView COM chain. Caller must be on a
// COM-initialized STA thread.
func openDesktopFolderView() (*desktopFolderView, bool) {
	var sw *comShellWindowsRaw
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellWindows)),
		0,
		clsctxLocalServer,
		uintptr(unsafe.Pointer(&iidIShellWindows)),
		uintptr(unsafe.Pointer(&sw)),
	)
	if int32(hr) < 0 || sw == nil {
		return nil, false
	}
	defer sw.release()

	loc := variantI4(csidlDesktop)
	empty := variantEmpty()
	var deskHwnd int32
	var disp *comUnknownRaw
	hr, _, _ = syscall.SyscallN(
		sw.vtable.findWindowSW,
		uintptr(unsafe.Pointer(sw)),
		uintptr(unsafe.Pointer(&loc)),
		uintptr(unsafe.Pointer(&empty)),
		swcDesktop,
		uintptr(unsafe.Pointer(&deskHwnd)),
		swfoNeedDispatch,
		uintptr(unsafe.Pointer(&disp)),
	)
	if int32(hr) < 0 || disp == nil {
		return nil, false
	}
	defer disp.release()

	var sp *comServiceProviderRaw
	if hr := disp.queryInterface(&iidIServiceProvider, unsafe.Pointer(&sp)); int32(hr) < 0 || sp == nil {
		return nil, false
	}
	defer sp.release()

	var sb *comShellBrowserRaw
	hr, _, _ = syscall.SyscallN(
		sp.vtable.queryService,
		uintptr(unsafe.Pointer(sp)),
		uintptr(unsafe.Pointer(&sidSTopLevelBrowser)),
		uintptr(unsafe.Pointer(&iidIShellBrowser)),
		uintptr(unsafe.Pointer(&sb)),
	)
	if int32(hr) < 0 || sb == nil {
		return nil, false
	}
	defer sb.release()

	var sv *comShellViewRaw
	hr, _, _ = syscall.SyscallN(
		sb.vtable.queryActiveShellView,
		uintptr(unsafe.Pointer(sb)),
		uintptr(unsafe.Pointer(&sv)),
	)
	if int32(hr) < 0 || sv == nil {
		return nil, false
	}
	defer sv.release()

	var viewHwnd uintptr
	gwHR, _, _ := syscall.SyscallN(sv.vtable.getWindow, uintptr(unsafe.Pointer(sv)), uintptr(unsafe.Pointer(&viewHwnd)))
	if int32(gwHR) < 0 {
		viewHwnd = 0
	}
	listViewHwnd := resolveDesktopListViewHwnd(viewHwnd, uintptr(uint32(deskHwnd)))

	var fv *comFolderViewRaw
	hr, _, _ = syscall.SyscallN(
		sv.vtable.queryInterface,
		uintptr(unsafe.Pointer(sv)),
		uintptr(unsafe.Pointer(&iidIFolderView)),
		uintptr(unsafe.Pointer(&fv)),
	)
	if int32(hr) < 0 || fv == nil {
		return nil, false
	}

	autoArrangeHR, _, _ := syscall.SyscallN(fv.vtable.getAutoArrange, uintptr(unsafe.Pointer(fv)))
	var spacing point
	if spHR, _, _ := syscall.SyscallN(fv.vtable.getSpacing, uintptr(unsafe.Pointer(fv)), uintptr(unsafe.Pointer(&spacing))); int32(spHR) < 0 || spacing.X <= 0 || spacing.Y <= 0 {
		spacing = point{X: 75, Y: 75}
	}
	var viewRect WindowRect
	if listViewHwnd != 0 {
		procGetClientRect.Call(listViewHwnd, uintptr(unsafe.Pointer(&viewRect)))
	}

	return &desktopFolderView{
		fv:           fv,
		listViewHwnd: listViewHwnd,
		autoArrange:  autoArrangeHR == sOK,
		spacing:      spacing,
		viewRect:     viewRect,
	}, true
}

func resolveDesktopListViewHwnd(viewHwnd, deskHwnd uintptr) uintptr {
	lvCls, err := windows.UTF16PtrFromString("SysListView32")
	if err != nil {
		return 0
	}
	defCls, err := windows.UTF16PtrFromString("SHELLDLL_DefView")
	if err != nil {
		return 0
	}
	isValid := func(h uintptr) bool {
		if h == 0 {
			return false
		}
		ok, _, _ := procIsWindow.Call(h)
		return ok != 0
	}
	findChildLV := func(parent uintptr) uintptr {
		if !isValid(parent) {
			return 0
		}
		if strings.EqualFold(windowClassName(parent), "SysListView32") {
			return parent
		}
		if lv, _, _ := procFindWindowExW.Call(parent, 0, uintptr(unsafe.Pointer(lvCls)), 0); isValid(lv) {
			return lv
		}
		if def, _, _ := procFindWindowExW.Call(parent, 0, uintptr(unsafe.Pointer(defCls)), 0); isValid(def) {
			if lv, _, _ := procFindWindowExW.Call(def, 0, uintptr(unsafe.Pointer(lvCls)), 0); isValid(lv) {
				return lv
			}
			return def
		}
		return 0
	}
	if lv := findChildLV(viewHwnd); lv != 0 {
		return lv
	}
	if lv := findChildLV(deskHwnd); lv != 0 {
		return lv
	}
	if progCls, err := windows.UTF16PtrFromString("Progman"); err == nil {
		if prog, _, _ := procFindWindowExW.Call(0, 0, uintptr(unsafe.Pointer(progCls)), 0); isValid(prog) {
			if lv := findChildLV(prog); lv != 0 {
				return lv
			}
		}
	}
	if workerCls, err := windows.UTF16PtrFromString("WorkerW"); err == nil {
		var cur uintptr
		for {
			cur, _, _ = procFindWindowExW.Call(0, cur, uintptr(unsafe.Pointer(workerCls)), 0)
			if cur == 0 {
				break
			}
			if lv := findChildLV(cur); lv != 0 {
				return lv
			}
		}
	}
	if isValid(viewHwnd) {
		return viewHwnd
	}
	return 0
}

// parseDesktopItem resolves a full path inside the Desktop folder into both its
// allocated PIDLIST_ABSOLUTE (caller must CoTaskMemFree) and its Desktop child
// PCUITEMID_CHILD (pointer inside fullPIDL) for IFolderView calls.
func parseDesktopItem(fullPath string) (fullPIDL, childPIDL uintptr) {
	if fullPath == "" {
		return 0, 0
	}
	u16, err := windows.UTF16PtrFromString(filepath.Clean(fullPath))
	if err != nil {
		return 0, 0
	}
	hr, _, _ := procSHParseDisplayName.Call(
		uintptr(unsafe.Pointer(u16)),
		0,
		uintptr(unsafe.Pointer(&fullPIDL)),
		0,
		0,
	)
	if int32(hr) < 0 || fullPIDL == 0 {
		return 0, 0
	}
	childPIDL, _, _ = procILFindLastID.Call(fullPIDL)
	if childPIDL == 0 {
		procCoTaskMemFree.Call(fullPIDL)
		return 0, 0
	}
	return fullPIDL, childPIDL
}

func (d *desktopFolderView) screenToDesktopClient(screenPt point) (point, WindowRect) {
	if d != nil && d.listViewHwnd != 0 {
		clientPt := screenPt
		if ok, _, _ := procScreenToClient.Call(d.listViewHwnd, uintptr(unsafe.Pointer(&clientPt))); ok != 0 {
			return clientPt, d.viewRect
		}
	}
	// Fallback when listViewHwnd is unavailable: map physical screen coordinates
	// relative to the virtual screen origin (same space as Desktop SysListView32).
	vx, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	vy, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	vw, _, _ := procGetSystemMetrics.Call(smCXVirtualScreen)
	vh, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	return point{
		X: screenPt.X - int32(vx),
		Y: screenPt.Y - int32(vy),
	}, WindowRect{Left: 0, Top: 0, Right: int32(vw), Bottom: int32(vh)}
}

func (d *desktopFolderView) itemPosition(pidl uintptr) (point, bool) {
	if d == nil || d.fv == nil || pidl == 0 {
		return point{}, false
	}
	var pt point
	hr, _, _ := syscall.SyscallN(
		d.fv.vtable.getItemPosition,
		uintptr(unsafe.Pointer(d.fv)),
		pidl,
		uintptr(unsafe.Pointer(&pt)),
	)
	return pt, int32(hr) >= 0
}

func (d *desktopFolderView) selectAndPosition(pidls []uintptr, pts []point, flags uint32) bool {
	if d == nil || d.fv == nil || len(pidls) == 0 || len(pidls) != len(pts) {
		return false
	}
	hr, _, _ := syscall.SyscallN(
		d.fv.vtable.selectAndPositionItems,
		uintptr(unsafe.Pointer(d.fv)),
		uintptr(len(pidls)),
		uintptr(unsafe.Pointer(&pidls[0])),
		uintptr(unsafe.Pointer(&pts[0])),
		uintptr(flags),
	)
	return int32(hr) >= 0
}

// computeDesktopDropPositions calculates target Desktop icon anchor points in
// SysListView32 client coordinates so the first icon lands centered on the drop
// cursor and additional items stack down the same column (wrapping right when
// reaching the bottom of the desktop view).
func computeDesktopDropPositions(clientPt, spacing point, viewRect WindowRect, count int) []point {
	if count <= 0 {
		return nil
	}
	sx, sy := spacing.X, spacing.Y
	if sx <= 0 {
		sx = 75
	}
	if sy <= 0 {
		sy = 75
	}
	baseX := clientPt.X - sx/2
	baseY := clientPt.Y - sy/2
	maxX := viewRect.Right - sx
	maxY := viewRect.Bottom - sy
	if baseX < 0 {
		baseX = 0
	}
	if baseY < 0 {
		baseY = 0
	}
	if maxX > 0 && baseX > maxX {
		baseX = maxX
	}
	if maxY > 0 && baseY > maxY {
		baseY = maxY
	}

	pts := make([]point, count)
	curX, curY := baseX, baseY
	for i := 0; i < count; i++ {
		pts[i] = point{X: curX, Y: curY}
		curY += sy
		if maxY > 0 && curY > maxY {
			curY = 0
			curX += sx
			if maxX > 0 && curX > maxX {
				curX = baseX
			}
		}
	}
	return pts
}

func notifyShellDesktopCreated(destDir string, names []string) {
	for _, name := range names {
		full := filepath.Join(destDir, name)
		u16, err := windows.UTF16PtrFromString(full)
		if err != nil {
			continue
		}
		var ev uintptr = shcneCreate
		if info, err := os.Stat(full); err == nil && info.IsDir() {
			ev = shcneMkdir
		}
		procSHChangeNotify.Call(ev, shcnfPathW|shcnfFlush, uintptr(unsafe.Pointer(u16)), 0)
	}
}

func notifyShellDirUpdated(destDir string) {
	if u16, err := windows.UTF16PtrFromString(destDir); err == nil {
		procSHChangeNotify.Call(shcneUpdateDir, shcnfPathW|shcnfFlush, uintptr(unsafe.Pointer(u16)), 0)
	}
}

// positionDesktopItemsAtPoint moves newly created Desktop items to the exact
// screen point where the user released a VM-to-host drag. When onlyIfFar is
// true (used after native OLE DoDragDrop), it waits briefly for Explorer's own
// placement and only moves items if Explorer left them far from the drop spot.
// It is a no-op when Windows Desktop Auto Arrange is enabled.
func positionDesktopItemsAtPoint(destDir string, names []string, screenPt point, onlyIfFar bool) bool {
	if destDir == "" || len(names) == 0 {
		return false
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	coHR, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if coHR == sOK || coHR == sFalse {
		defer procCoUninitialize.Call()
	} else if coHR != rpcEChangedMode {
		return false
	}

	if !onlyIfFar {
		notifyShellDesktopCreated(destDir, names)
	}

	view, ok := openDesktopFolderView()
	if !ok {
		return false
	}
	defer view.close()
	if view.autoArrange {
		return false
	}

	clientPt, viewRect := view.screenToDesktopClient(screenPt)
	pts := computeDesktopDropPositions(clientPt, view.spacing, viewRect, len(names))
	if len(pts) == 0 {
		return false
	}

	// Wait briefly for Explorer's Desktop FolderView to finish creating and
	// inserting the item(s) before resolving/moving their PIDLs.
	deadline := time.Now().Add(2500 * time.Millisecond)
	nudged := onlyIfFar
	fullPIDLs := make([]uintptr, len(names))
	childPIDLs := make([]uintptr, len(names))
	defer func() {
		for _, p := range fullPIDLs {
			if p != 0 {
				procCoTaskMemFree.Call(p)
			}
		}
	}()

	ready := false
	for time.Now().Before(deadline) {
		allPresent := true
		for i, name := range names {
			if fullPIDLs[i] == 0 {
				fullP, childP := parseDesktopItem(filepath.Join(destDir, name))
				if fullP == 0 || childP == 0 {
					allPresent = false
					continue
				}
				fullPIDLs[i] = fullP
				childPIDLs[i] = childP
			}
			if _, found := view.itemPosition(childPIDLs[i]); !found {
				allPresent = false
			}
		}
		if allPresent {
			ready = true
			break
		}
		if !nudged && time.Until(deadline) < 2150*time.Millisecond {
			nudged = true
			notifyShellDirUpdated(destDir)
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !ready {
		return false
	}

	if onlyIfFar {
		time.Sleep(160 * time.Millisecond)
		if actual, found := view.itemPosition(childPIDLs[0]); found {
			tolX := view.spacing.X + view.spacing.X/2
			tolY := view.spacing.Y + view.spacing.Y/2
			if absInt32(actual.X-pts[0].X) <= tolX && absInt32(actual.Y-pts[0].Y) <= tolY {
				return true
			}
		}
	}

	const flags = svsiPositionItem | svsiSelect | svsiDeselectOthers
	if !view.selectAndPosition(childPIDLs, pts, flags) {
		return false
	}

	// Explorer occasionally runs a deferred layout pass right after inserting a
	// brand-new Desktop item; verify after a short settle and re-apply once if
	// the icon drifted away from the requested cell.
	time.Sleep(120 * time.Millisecond)
	if actual, found := view.itemPosition(childPIDLs[0]); found {
		if absInt32(actual.X-pts[0].X) > view.spacing.X || absInt32(actual.Y-pts[0].Y) > view.spacing.Y {
			view.selectAndPosition(childPIDLs, pts, flags)
		}
	}
	return true
}

// filterNewDesktopNames returns the basenames of paths that do not already
// exist in deskDir, so post-OLE Desktop positioning never moves a pre-existing
// user icon on filename collision.
func filterNewDesktopNames(deskDir string, paths []string) []string {
	if deskDir == "" || len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		name := baseName(p)
		if name == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(deskDir, name)); os.IsNotExist(err) {
			out = append(out, name)
		}
	}
	return out
}

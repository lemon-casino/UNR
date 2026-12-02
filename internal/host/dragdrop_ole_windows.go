//go:build windows

package host

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfHDrop        = 15
	dvaspectContent = 1
	tymedHGlobal   = 1

	dropEffectNone = 0
	dropEffectCopy = 1

	mkLButton = 0x0001
	mkRButton = 0x0002

	gmemMoveable = 0x0002
	gmemZeroInit = 0x0040

	sOK                  uintptr = 0x00000000
	sFalse               uintptr = 0x00000001
	dragDropSDrop        uintptr = 0x00040100
	dragDropSCancel      uintptr = 0x00040101
	dragDropSUseDefault  uintptr = 0x00040102
	dataSSameFormatEtc   uintptr = 0x00040130
	eNoInterface         uintptr = 0x80004002
	eNotImpl             uintptr = 0x80004001
	ePointer             uintptr = 0x80004003
	eOutOfMemory         uintptr = 0x8007000E
	dvEFormatEtc         uintptr = 0x80040064
	oleEAdviseNotSupport uintptr = 0x80040003
)

var (
	dndOle32      = windows.NewLazySystemDLL("ole32.dll")
	dndShell32    = windows.NewLazySystemDLL("shell32.dll")
	dndKernel32   = windows.NewLazySystemDLL("kernel32.dll")

	procOleInitialize      = dndOle32.NewProc("OleInitialize")
	procOleUninitialize    = dndOle32.NewProc("OleUninitialize")
	procRegisterDragDrop   = dndOle32.NewProc("RegisterDragDrop")
	procRevokeDragDrop     = dndOle32.NewProc("RevokeDragDrop")
	procDoDragDrop         = dndOle32.NewProc("DoDragDrop")
	procReleaseStgMedium   = dndOle32.NewProc("ReleaseStgMedium")
	procCoTaskMemFree      = dndOle32.NewProc("CoTaskMemFree")

	procDragQueryFileW        = dndShell32.NewProc("DragQueryFileW")
	procSHGetKnownFolderPath  = dndShell32.NewProc("SHGetKnownFolderPath")

	procGlobalAlloc   = dndKernel32.NewProc("GlobalAlloc")
	procGlobalLock    = dndKernel32.NewProc("GlobalLock")
	procGlobalUnlock  = dndKernel32.NewProc("GlobalUnlock")
	procGlobalFree    = dndKernel32.NewProc("GlobalFree")
	procRtlMoveMemory = dndKernel32.NewProc("RtlMoveMemory")

	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")

	iidIUnknown       = windows.GUID{Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIDropTarget    = windows.GUID{Data1: 0x00000122, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIDropSource    = windows.GUID{Data1: 0x00000121, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIDataObject    = windows.GUID{Data1: 0x0000010E, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIEnumFormatEtc = windows.GUID{Data1: 0x00000103, Data2: 0x0000, Data3: 0x0000, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	folderIDDesktop   = windows.GUID{Data1: 0xB4BFCC3A, Data2: 0xDB2C, Data3: 0x424C, Data4: [8]byte{0xB0, 0x29, 0x7F, 0xE9, 0x9A, 0x87, 0xC6, 0x41}}
)

// formatEtc mirrors Win32 FORMATETC on amd64 (32 bytes).
type formatEtc struct {
	cfFormat uint16
	_pad0    [6]byte
	ptd      uintptr
	dwAspect uint32
	lindex   int32
	tymed    uint32
	_pad1    uint32
}

// stgMedium mirrors Win32 STGMEDIUM on amd64 (24 bytes).
type stgMedium struct {
	tymed          uint32
	_pad0          uint32
	hGlobal        uintptr
	pUnkForRelease uintptr
}

// dropFilesHeader mirrors Win32 DROPFILES (20 bytes).
type dropFilesHeader struct {
	pFiles uint32
	ptX    int32
	ptY    int32
	fNC    uint32
	fWide  uint32
}

type comDataObjectVTable struct {
	queryInterface        uintptr
	addRef                uintptr
	release               uintptr
	getData               uintptr
	getDataHere           uintptr
	queryGetData          uintptr
	getCanonicalFormatEtc uintptr
	setData               uintptr
	enumFormatEtc         uintptr
	dAdvise               uintptr
	dUnadvise             uintptr
	enumDAdvise           uintptr
}

type comDataObjectRaw struct {
	vtable *comDataObjectVTable
}

type comDropTargetVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	dragEnter      uintptr
	dragOver       uintptr
	dragLeave      uintptr
	drop           uintptr
}

type comDropSourceVTable struct {
	queryInterface    uintptr
	addRef            uintptr
	release           uintptr
	queryContinueDrag uintptr
	giveFeedback      uintptr
}

type comEnumFormatEtcVTable struct {
	queryInterface uintptr
	addRef         uintptr
	release        uintptr
	next           uintptr
	skip           uintptr
	reset          uintptr
	clone          uintptr
}

// Global COM registry mapping pinned struct address -> Go wrapper so COM
// callbacks never convert uintptr back to unsafe.Pointer.
var (
	comRegMu sync.Mutex
	comReg   = make(map[uintptr]any)
)

func registerCOM(addr uintptr, obj any) {
	comRegMu.Lock()
	comReg[addr] = obj
	comRegMu.Unlock()
}

func lookupCOM(addr uintptr) any {
	comRegMu.Lock()
	obj := comReg[addr]
	comRegMu.Unlock()
	return obj
}

func unregisterCOM(addr uintptr) {
	comRegMu.Lock()
	delete(comReg, addr)
	comRegMu.Unlock()
}

func guidEqual(a *windows.GUID, b windows.GUID) bool {
	if a == nil {
		return false
	}
	return *a == b
}

func hdropFormatEtc() formatEtc {
	return formatEtc{
		cfFormat: cfHDrop,
		dwAspect: dvaspectContent,
		lindex:   -1,
		tymed:    tymedHGlobal,
	}
}

func dataObjHasHDrop(dataObj *comDataObjectRaw) bool {
	if dataObj == nil || dataObj.vtable == nil {
		return false
	}
	fe := hdropFormatEtc()
	hr, _, _ := syscall.SyscallN(
		dataObj.vtable.queryGetData,
		uintptr(unsafe.Pointer(dataObj)),
		uintptr(unsafe.Pointer(&fe)),
	)
	return hr == sOK
}

func readHDropHandle(hDrop uintptr) []string {
	if hDrop == 0 {
		return nil
	}
	n, _, _ := procDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	count := uint32(n)
	if count == 0 || count > 4096 {
		return nil
	}
	paths := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		charLen, _, _ := procDragQueryFileW.Call(hDrop, uintptr(i), 0, 0)
		if charLen == 0 || charLen > 32768 {
			continue
		}
		buf := make([]uint16, charLen+1)
		got, _, _ := procDragQueryFileW.Call(hDrop, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if got > 0 {
			p := syscall.UTF16ToString(buf[:got])
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

func dataObjReadHDrop(dataObj *comDataObjectRaw) []string {
	if dataObj == nil || dataObj.vtable == nil {
		return nil
	}
	fe := hdropFormatEtc()
	var med stgMedium
	hr, _, _ := syscall.SyscallN(
		dataObj.vtable.getData,
		uintptr(unsafe.Pointer(dataObj)),
		uintptr(unsafe.Pointer(&fe)),
		uintptr(unsafe.Pointer(&med)),
	)
	if int32(hr) < 0 {
		return nil
	}
	defer procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&med)))
	if med.tymed != tymedHGlobal || med.hGlobal == 0 {
		return nil
	}
	return readHDropHandle(med.hGlobal)
}

func buildCFHDropBytes(paths []string) []byte {
	var u16 []uint16
	for _, p := range paths {
		if p == "" {
			continue
		}
		u16 = append(u16, utf16.Encode([]rune(p))...)
		u16 = append(u16, 0)
	}
	u16 = append(u16, 0) // double-NUL terminator
	hdrSize := int(unsafe.Sizeof(dropFilesHeader{}))
	buf := make([]byte, hdrSize+len(u16)*2)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(hdrSize))
	binary.LittleEndian.PutUint32(buf[16:20], 1) // fWide = TRUE
	off := hdrSize
	for _, c := range u16 {
		binary.LittleEndian.PutUint16(buf[off:off+2], c)
		off += 2
	}
	return buf
}

func allocCFHDropHGlobal(paths []string) (uintptr, error) {
	payload := buildCFHDropBytes(paths)
	hMem, _, err := procGlobalAlloc.Call(gmemMoveable|gmemZeroInit, uintptr(len(payload)))
	if hMem == 0 {
		return 0, fmt.Errorf("GlobalAlloc: %w", err)
	}
	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return 0, fmt.Errorf("GlobalLock: %w", err)
	}
	if len(payload) > 0 {
		procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)))
	}
	procGlobalUnlock.Call(hMem)
	return hMem, nil
}

// WriteFilesToClipboard copies host file/folder paths as CF_HDROP onto the
// Windows clipboard so Ctrl+V pastes them immediately in Explorer/apps.
func WriteFilesToClipboard(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	hMem, err := allocCFHDropHGlobal(paths)
	if err != nil {
		return false
	}
	ok, _, _ := procOpenClipboard.Call(0)
	if ok == 0 {
		procGlobalFree.Call(hMem)
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	r, _, _ := procSetClipboardData.Call(cfHDrop, hMem)
	if r == 0 {
		procGlobalFree.Call(hMem)
		return false
	}
	// Ownership of hMem transfers to the clipboard on success.
	return true
}

// ── COM IDropTarget (Host -> Guest VM drop overlay) ─────────────────────────

type oleDropTargetRaw struct {
	vtable *comDropTargetVTable
}

type oleDropTarget struct {
	raw      oleDropTargetRaw
	addr     uintptr
	pinner   runtime.Pinner
	refs     atomic.Int32
	hasFiles atomic.Bool
	onEnter  func(hasFiles bool)
	onLeave  func()
	onDrop   func(paths []string)
}

var (
	dropTargetVTOnce sync.Once
	dropTargetVT     comDropTargetVTable
)

func getDropTargetVTable() *comDropTargetVTable {
	dropTargetVTOnce.Do(func() {
		dropTargetVT = comDropTargetVTable{
			queryInterface: syscall.NewCallback(dtQueryInterface),
			addRef:         syscall.NewCallback(dtAddRef),
			release:        syscall.NewCallback(dtRelease),
			dragEnter:      syscall.NewCallback(dtDragEnter),
			dragOver:       syscall.NewCallback(dtDragOver),
			dragLeave:      syscall.NewCallback(dtDragLeave),
			drop:           syscall.NewCallback(dtDrop),
		}
	})
	return &dropTargetVT
}

func newOLEDropTarget(onEnter func(bool), onLeave func(), onDrop func([]string)) *oleDropTarget {
	dt := &oleDropTarget{
		onEnter: onEnter,
		onLeave: onLeave,
		onDrop:  onDrop,
	}
	dt.raw.vtable = getDropTargetVTable()
	dt.refs.Store(1)
	dt.pinner.Pin(&dt.raw)
	dt.addr = uintptr(unsafe.Pointer(&dt.raw))
	registerCOM(dt.addr, dt)
	return dt
}

func (dt *oleDropTarget) unpinIfZero() {
	if dt.refs.Load() <= 0 {
		unregisterCOM(dt.addr)
		dt.pinner.Unpin()
	}
}

func dtQueryInterface(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	*ppv = 0
	dt, ok := lookupCOM(this).(*oleDropTarget)
	if !ok {
		return eNoInterface
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIDropTarget) {
		*ppv = this
		dt.refs.Add(1)
		return sOK
	}
	return eNoInterface
}

func dtAddRef(this uintptr) uintptr {
	if dt, ok := lookupCOM(this).(*oleDropTarget); ok {
		return uintptr(dt.refs.Add(1))
	}
	return 0
}

func dtRelease(this uintptr) uintptr {
	if dt, ok := lookupCOM(this).(*oleDropTarget); ok {
		n := dt.refs.Add(-1)
		if n <= 0 {
			dt.unpinIfZero()
			return 0
		}
		return uintptr(n)
	}
	return 0
}

func dtDragEnter(this uintptr, dataObj *comDataObjectRaw, _ uintptr, _ uintptr, pdwEffect *uint32) uintptr {
	dt, ok := lookupCOM(this).(*oleDropTarget)
	if !ok {
		if pdwEffect != nil {
			*pdwEffect = dropEffectNone
		}
		return sOK
	}
	hasFiles := dataObjHasHDrop(dataObj)
	dt.hasFiles.Store(hasFiles)
	if pdwEffect != nil {
		if hasFiles {
			*pdwEffect = dropEffectCopy
		} else {
			*pdwEffect = dropEffectNone
		}
	}
	if dt.onEnter != nil {
		dt.onEnter(hasFiles)
	}
	return sOK
}

func dtDragOver(this uintptr, _ uintptr, _ uintptr, pdwEffect *uint32) uintptr {
	if pdwEffect != nil {
		if dt, ok := lookupCOM(this).(*oleDropTarget); ok && dt.hasFiles.Load() {
			*pdwEffect = dropEffectCopy
		} else {
			*pdwEffect = dropEffectNone
		}
	}
	return sOK
}

func dtDragLeave(this uintptr) uintptr {
	if dt, ok := lookupCOM(this).(*oleDropTarget); ok {
		dt.hasFiles.Store(false)
		if dt.onLeave != nil {
			dt.onLeave()
		}
	}
	return sOK
}

func dtDrop(this uintptr, dataObj *comDataObjectRaw, _ uintptr, _ uintptr, pdwEffect *uint32) uintptr {
	dt, ok := lookupCOM(this).(*oleDropTarget)
	if !ok {
		if pdwEffect != nil {
			*pdwEffect = dropEffectNone
		}
		return sOK
	}
	paths := dataObjReadHDrop(dataObj)
	if pdwEffect != nil {
		if len(paths) > 0 {
			*pdwEffect = dropEffectCopy
		} else {
			*pdwEffect = dropEffectNone
		}
	}
	if dt.onDrop != nil {
		dt.onDrop(paths)
	}
	return sOK
}

// ── COM IEnumFORMATETC, IDataObject & IDropSource (Guest -> Host DoDragDrop) ─

type oleEnumFormatEtcRaw struct {
	vtable *comEnumFormatEtcVTable
}

type oleEnumFormatEtc struct {
	raw    oleEnumFormatEtcRaw
	addr   uintptr
	pinner runtime.Pinner
	refs   atomic.Int32
	index  int
}

var (
	enumFormatVTOnce sync.Once
	enumFormatVT     comEnumFormatEtcVTable
)

func getEnumFormatEtcVTable() *comEnumFormatEtcVTable {
	enumFormatVTOnce.Do(func() {
		enumFormatVT = comEnumFormatEtcVTable{
			queryInterface: syscall.NewCallback(efQueryInterface),
			addRef:         syscall.NewCallback(efAddRef),
			release:        syscall.NewCallback(efRelease),
			next:           syscall.NewCallback(efNext),
			skip:           syscall.NewCallback(efSkip),
			reset:          syscall.NewCallback(efReset),
			clone:          syscall.NewCallback(efClone),
		}
	})
	return &enumFormatVT
}

func newOLEEnumFormatEtc(startIdx int) *oleEnumFormatEtc {
	ef := &oleEnumFormatEtc{index: startIdx}
	ef.raw.vtable = getEnumFormatEtcVTable()
	ef.refs.Store(1)
	ef.pinner.Pin(&ef.raw)
	ef.addr = uintptr(unsafe.Pointer(&ef.raw))
	registerCOM(ef.addr, ef)
	return ef
}

func efQueryInterface(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	*ppv = 0
	ef, ok := lookupCOM(this).(*oleEnumFormatEtc)
	if !ok {
		return eNoInterface
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIEnumFormatEtc) {
		*ppv = this
		ef.refs.Add(1)
		return sOK
	}
	return eNoInterface
}

func efAddRef(this uintptr) uintptr {
	if ef, ok := lookupCOM(this).(*oleEnumFormatEtc); ok {
		return uintptr(ef.refs.Add(1))
	}
	return 0
}

func efRelease(this uintptr) uintptr {
	if ef, ok := lookupCOM(this).(*oleEnumFormatEtc); ok {
		n := ef.refs.Add(-1)
		if n <= 0 {
			unregisterCOM(ef.addr)
			ef.pinner.Unpin()
			return 0
		}
		return uintptr(n)
	}
	return 0
}

func efNext(this uintptr, celt uintptr, rgelt *formatEtc, pceltFetched *uint32) uintptr {
	ef, ok := lookupCOM(this).(*oleEnumFormatEtc)
	if !ok || rgelt == nil {
		return ePointer
	}
	if celt == 0 {
		if pceltFetched != nil {
			*pceltFetched = 0
		}
		return sOK
	}
	if ef.index == 0 {
		*rgelt = hdropFormatEtc()
		ef.index = 1
		if pceltFetched != nil {
			*pceltFetched = 1
		}
		if celt == 1 {
			return sOK
		}
		return sFalse
	}
	if pceltFetched != nil {
		*pceltFetched = 0
	}
	return sFalse
}

func efSkip(this uintptr, celt uintptr) uintptr {
	ef, ok := lookupCOM(this).(*oleEnumFormatEtc)
	if !ok {
		return sFalse
	}
	ef.index += int(celt)
	if ef.index > 1 {
		ef.index = 1
		return sFalse
	}
	return sOK
}

func efReset(this uintptr) uintptr {
	if ef, ok := lookupCOM(this).(*oleEnumFormatEtc); ok {
		ef.index = 0
	}
	return sOK
}

func efClone(this uintptr, ppEnum *uintptr) uintptr {
	if ppEnum == nil {
		return ePointer
	}
	ef, ok := lookupCOM(this).(*oleEnumFormatEtc)
	if !ok {
		return ePointer
	}
	cloned := newOLEEnumFormatEtc(ef.index)
	*ppEnum = cloned.addr
	return sOK
}

type oleDataObject struct {
	raw    comDataObjectRaw
	addr   uintptr
	pinner runtime.Pinner
	refs   atomic.Int32
	paths  []string
}

var (
	dataObjVTOnce sync.Once
	dataObjVT     comDataObjectVTable
)

func getDataObjectVTable() *comDataObjectVTable {
	dataObjVTOnce.Do(func() {
		dataObjVT = comDataObjectVTable{
			queryInterface:        syscall.NewCallback(doQueryInterface),
			addRef:                syscall.NewCallback(doAddRef),
			release:               syscall.NewCallback(doRelease),
			getData:               syscall.NewCallback(doGetData),
			getDataHere:           syscall.NewCallback(doNotImpl3),
			queryGetData:          syscall.NewCallback(doQueryGetData),
			getCanonicalFormatEtc: syscall.NewCallback(doCanonical),
			setData:               syscall.NewCallback(doNotImpl4),
			enumFormatEtc:         syscall.NewCallback(doEnumFormatEtc),
			dAdvise:               syscall.NewCallback(doNoAdvise5),
			dUnadvise:             syscall.NewCallback(doNoAdvise2),
			enumDAdvise:           syscall.NewCallback(doNoAdvise2),
		}
	})
	return &dataObjVT
}

func newOLEDataObject(paths []string) *oleDataObject {
	do := &oleDataObject{paths: append([]string(nil), paths...)}
	do.raw.vtable = getDataObjectVTable()
	do.refs.Store(1)
	do.pinner.Pin(&do.raw)
	do.addr = uintptr(unsafe.Pointer(&do.raw))
	registerCOM(do.addr, do)
	return do
}

func doQueryInterface(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	*ppv = 0
	do, ok := lookupCOM(this).(*oleDataObject)
	if !ok {
		return eNoInterface
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIDataObject) {
		*ppv = this
		do.refs.Add(1)
		return sOK
	}
	return eNoInterface
}

func doAddRef(this uintptr) uintptr {
	if do, ok := lookupCOM(this).(*oleDataObject); ok {
		return uintptr(do.refs.Add(1))
	}
	return 0
}

func doRelease(this uintptr) uintptr {
	if do, ok := lookupCOM(this).(*oleDataObject); ok {
		n := do.refs.Add(-1)
		if n <= 0 {
			unregisterCOM(do.addr)
			do.pinner.Unpin()
			return 0
		}
		return uintptr(n)
	}
	return 0
}

func doQueryGetData(_ uintptr, fe *formatEtc) uintptr {
	if fe == nil {
		return ePointer
	}
	if fe.cfFormat == cfHDrop && (fe.tymed&tymedHGlobal) != 0 && fe.dwAspect == dvaspectContent {
		return sOK
	}
	return dvEFormatEtc
}

func doGetData(this uintptr, fe *formatEtc, med *stgMedium) uintptr {
	if fe == nil || med == nil {
		return ePointer
	}
	if doQueryGetData(this, fe) != sOK {
		return dvEFormatEtc
	}
	do, ok := lookupCOM(this).(*oleDataObject)
	if !ok {
		return dvEFormatEtc
	}
	hMem, err := allocCFHDropHGlobal(do.paths)
	if err != nil {
		return eOutOfMemory
	}
	med.tymed = tymedHGlobal
	med.hGlobal = hMem
	med.pUnkForRelease = 0
	return sOK
}

func doCanonical(_ uintptr, _ *formatEtc, out *formatEtc) uintptr {
	if out != nil {
		out.ptd = 0
	}
	return dataSSameFormatEtc
}

func doEnumFormatEtc(_ uintptr, direction uintptr, ppEnum *uintptr) uintptr {
	if ppEnum == nil {
		return ePointer
	}
	*ppEnum = 0
	if direction != 1 { // DATADIR_GET = 1
		return eNotImpl
	}
	ef := newOLEEnumFormatEtc(0)
	*ppEnum = ef.addr
	return sOK
}

func doNotImpl3(_ uintptr, _ uintptr, _ uintptr) uintptr            { return eNotImpl }
func doNotImpl4(_ uintptr, _ uintptr, _ uintptr, _ uintptr) uintptr { return eNotImpl }
func doNoAdvise2(_ uintptr, _ uintptr) uintptr                      { return oleEAdviseNotSupport }
func doNoAdvise5(_ uintptr, _ uintptr, _ uintptr, _ uintptr, _ uintptr) uintptr {
	return oleEAdviseNotSupport
}

type oleDropSourceRaw struct {
	vtable *comDropSourceVTable
}

type oleDropSource struct {
	raw         oleDropSourceRaw
	addr        uintptr
	pinner      runtime.Pinner
	refs        atomic.Int32
	forceCancel *atomic.Bool
}

var (
	dropSrcVTOnce sync.Once
	dropSrcVT     comDropSourceVTable
)

func getDropSourceVTable() *comDropSourceVTable {
	dropSrcVTOnce.Do(func() {
		dropSrcVT = comDropSourceVTable{
			queryInterface:    syscall.NewCallback(dsQueryInterface),
			addRef:            syscall.NewCallback(dsAddRef),
			release:           syscall.NewCallback(dsRelease),
			queryContinueDrag: syscall.NewCallback(dsQueryContinueDrag),
			giveFeedback:      syscall.NewCallback(dsGiveFeedback),
		}
	})
	return &dropSrcVT
}

func newOLEDropSource(forceCancel *atomic.Bool) *oleDropSource {
	ds := &oleDropSource{forceCancel: forceCancel}
	ds.raw.vtable = getDropSourceVTable()
	ds.refs.Store(1)
	ds.pinner.Pin(&ds.raw)
	ds.addr = uintptr(unsafe.Pointer(&ds.raw))
	registerCOM(ds.addr, ds)
	return ds
}

func dsQueryInterface(this uintptr, riid *windows.GUID, ppv *uintptr) uintptr {
	if ppv == nil {
		return ePointer
	}
	*ppv = 0
	ds, ok := lookupCOM(this).(*oleDropSource)
	if !ok {
		return eNoInterface
	}
	if guidEqual(riid, iidIUnknown) || guidEqual(riid, iidIDropSource) {
		*ppv = this
		ds.refs.Add(1)
		return sOK
	}
	return eNoInterface
}

func dsAddRef(this uintptr) uintptr {
	if ds, ok := lookupCOM(this).(*oleDropSource); ok {
		return uintptr(ds.refs.Add(1))
	}
	return 0
}

func dsRelease(this uintptr) uintptr {
	if ds, ok := lookupCOM(this).(*oleDropSource); ok {
		n := ds.refs.Add(-1)
		if n <= 0 {
			unregisterCOM(ds.addr)
			ds.pinner.Unpin()
			return 0
		}
		return uintptr(n)
	}
	return 0
}

func dsQueryContinueDrag(this uintptr, fEscapePressed uintptr, grfKeyState uintptr) uintptr {
	ds, _ := lookupCOM(this).(*oleDropSource)
	if fEscapePressed != 0 || (grfKeyState&mkRButton) != 0 || (ds != nil && ds.forceCancel != nil && ds.forceCancel.Load()) {
		return dragDropSCancel
	}
	// Rely on real physical LMB state: during a cross-process handoff from QEMU,
	// this thread never received WM_LBUTTONDOWN so its thread-queue GetKeyState
	// may initially report 0 even while LMB is physically held; conversely, if
	// LMB is released over an elevated window, asyncKeyDown catches it reliably.
	if !asyncKeyDown(vkLButton) {
		return dragDropSDrop
	}
	return sOK
}

func dsGiveFeedback(_ uintptr, _ uintptr) uintptr {
	return dragDropSUseDefault
}

// runOLEDoDragDrop initiates a native Windows OLE file/folder drag operation
// on the calling STA thread. It prefers a native Windows Shell IDataObject
// (SHBindToParent + IShellFolder::GetUIObjectOf) so Explorer preserves exact
// Desktop drop coordinates and drag feedback, falling back to our CF_HDROP
// IDataObject if paths span multiple directories or Shell creation fails.
func runOLEDoDragDrop(paths []string, forceCancel *atomic.Bool) (uintptr, uint32, bool) {
	if len(paths) == 0 {
		return dragDropSCancel, dropEffectNone, false
	}
	var dataObjAddr uintptr
	if shellObj := createShellDataObject(paths); shellObj != nil {
		dataObjAddr = uintptr(unsafe.Pointer(shellObj))
		defer releaseCOMDataObject(shellObj)
	} else {
		do := newOLEDataObject(paths)
		dataObjAddr = do.addr
		defer doRelease(do.addr)
	}
	ds := newOLEDropSource(forceCancel)
	defer dsRelease(ds.addr)

	var effect uint32
	hr, _, _ := procDoDragDrop.Call(
		dataObjAddr,
		ds.addr,
		dropEffectCopy,
		uintptr(unsafe.Pointer(&effect)),
	)
	return hr, effect, hr == dragDropSDrop && effect != dropEffectNone
}

// WindowsDesktopDir returns the current user's Windows Desktop directory.
func WindowsDesktopDir() string {
	var ptr *uint16
	hr, _, _ := procSHGetKnownFolderPath.Call(
		uintptr(unsafe.Pointer(&folderIDDesktop)),
		0,
		0,
		uintptr(unsafe.Pointer(&ptr)),
	)
	if hr == sOK && ptr != nil {
		defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(ptr)))
		p := windows.UTF16PtrToString(ptr)
		if p != "" {
			return p
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "Desktop")
	}
	return ""
}

func windowClassName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var buf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// resolveExplorerFolderPath resolves the filesystem directory currently open
// in a Windows File Explorer (CabinetWClass) window.
func resolveExplorerFolderPath(rootHwnd uintptr) string {
	if rootHwnd == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	script := fmt.Sprintf(
		`$t=%s; (New-Object -ComObject Shell.Application).Windows() | Where-Object { $_.HWND -eq $t } | ForEach-Object { try { $_.Document.Folder.Self.Path } catch {} } | Select-Object -First 1`,
		strconv.FormatUint(uint64(rootHwnd), 10),
	)
	psBin := FindWindowsSystemBinary("powershell.exe", filepath.Join("System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	if psBin == "" {
		psBin = "powershell.exe"
	}
	cmd := exec.CommandContext(ctx, psBin, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if p == "" || strings.HasPrefix(p, "::") {
		return ""
	}
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return ""
}

type dropTargetKind int

const (
	dropTargetOther dropTargetKind = iota
	dropTargetDesktop
	dropTargetExplorer
)

// resolveDropDestination inspects the Windows window under the mouse release
// point and returns (destDir, targetKind).
func resolveDropDestination(hwnd uintptr) (string, dropTargetKind) {
	if hwnd != 0 {
		root, _, _ := procGetAncestor.Call(hwnd, gaRoot)
		if root == 0 {
			root = hwnd
		}
		cls := windowClassName(root)
		switch cls {
		case "Progman", "WorkerW":
			return WindowsDesktopDir(), dropTargetDesktop
		case "CabinetWClass":
			if dir := resolveExplorerFolderPath(root); dir != "" {
				return dir, dropTargetExplorer
			}
			return WindowsDesktopDir(), dropTargetOther
		}
	}
	return WindowsDesktopDir(), dropTargetOther
}

//go:build windows

package host

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/lemon-casino/UNR/internal/osicons"
)

var (
	procTestPostQuitMessage = user32.NewProc("PostQuitMessage")
	procTestGetIconInfo     = user32.NewProc("GetIconInfo")
	procTestDeleteObject    = syscall.NewLazyDLL("gdi32.dll").NewProc("DeleteObject")
)

type testIconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type testWndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type testWinMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

var childIconCh = make(chan string, 16)

func testHelperWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	const wmDestroy = 0x0002
	if msg == wmDestroy {
		procTestPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	if msg == wmSetIcon && lParam != 0 {
		var ii testIconInfo
		ok, _, _ := procTestGetIconInfo.Call(lParam, uintptr(unsafe.Pointer(&ii)))
		if ii.HbmMask != 0 {
			procTestDeleteObject.Call(ii.HbmMask)
		}
		if ii.HbmColor != 0 {
			procTestDeleteObject.Call(ii.HbmColor)
		}
		select {
		case childIconCh <- fmt.Sprintf("CHILD_ICON=%d:%d:%d:%d", wParam, ok, ii.FIcon, boolInt(ii.HbmColor != 0)):
		default:
		}
	}
	return ret
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestWindowIconHelperProcess(t *testing.T) {
	if os.Getenv("LEMON_TEST_WINDOW_ICON_HELPER") != "1" {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const (
		wsOverlappedWindow = 0x00CF0000
		wsVisible          = 0x10000000
		wsExToolWindow     = 0x00000080
		wsExNoActivate     = 0x08000000
		swShowNA           = 8
	)
	className, _ := syscall.UTF16PtrFromString(fmt.Sprintf("LemonIconTest_%d", os.Getpid()))
	title, _ := syscall.UTF16PtrFromString("Lemon Icon Test Window")
	hInst, _, _ := procGetModuleHandleW.Call(0)
	cb := syscall.NewCallback(testHelperWndProc)
	wc := testWndClassExW{
		Size:      uint32(unsafe.Sizeof(testWndClassExW{})),
		WndProc:   cb,
		Instance:  hInst,
		ClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		fmt.Fprintf(os.Stderr, "RegisterClassExW failed: %v\n", err)
		os.Exit(2)
	}
	// Place offscreen so the test never flashes a visible window over the desktop.
	hwnd, _, err := procCreateWindowExW.Call(
		wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow|wsVisible,
		uintptr(^uint32(31999)), // -32000
		uintptr(^uint32(31999)), // -32000
		640,
		480,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		fmt.Fprintf(os.Stderr, "CreateWindowExW failed: %v\n", err)
		os.Exit(3)
	}
	procShowWindow.Call(hwnd, swShowNA)
	fmt.Printf("HWND=%d\n", hwnd)
	_ = os.Stdout.Sync()

	go func() {
		for line := range childIconCh {
			fmt.Println(line)
			_ = os.Stdout.Sync()
		}
	}()

	// Exit cleanly if parent closes stdin or after timeout.
	go func() {
		_, _ = bufio.NewReader(os.Stdin).ReadByte()
		const wmClose = 0x0010
		procSendMessageTimeoutW.Call(hwnd, wmClose, 0, 0, smtoAbortIfHung, 200, 0)
	}()
	go func() {
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}()

	var m testWinMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procDestroyWindow.Call(hwnd)
	os.Exit(0)
}

func TestSetProcessWindowIconCrossProcess(t *testing.T) {
	icoPath, ok, err := osicons.Materialize(t.TempDir(), "linux")
	if err != nil || !ok {
		t.Fatalf("Materialize(linux) = (%q, %v, %v)", icoPath, ok, err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowIconHelperProcess$")
	cmd.Env = append(os.Environ(), "LEMON_TEST_WINDOW_ICON_HELPER=1")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var hwnd uintptr
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if after, found := strings.CutPrefix(line, "HWND="); found {
			v, perr := strconv.ParseUint(after, 10, 64)
			if perr == nil {
				hwnd = uintptr(v)
				break
			}
		}
	}
	if hwnd == 0 {
		t.Fatal("helper process did not report a valid HWND")
	}

	pid := uint32(cmd.Process.Pid)
	if !SetProcessWindowIcon(pid, icoPath) {
		t.Fatalf("SetProcessWindowIcon(pid=%d, %q) returned false", pid, icoPath)
	}

	want, loaded := loadCachedWindowIcons(icoPath, windowDPIForIcon(hwnd))
	if !loaded || want.small == 0 || want.big == 0 {
		t.Fatalf("loadCachedWindowIcons failed: %+v loaded=%v", want, loaded)
	}
	gotSmall, okSmall := sendIconMessage(hwnd, wmGetIcon, iconSmall, 0)
	gotBig, okBig := sendIconMessage(hwnd, wmGetIcon, iconBig, 0)
	if !okSmall || gotSmall != want.small {
		t.Fatalf("WM_GETICON(ICON_SMALL) = (0x%x, ok=%v), want 0x%x", gotSmall, okSmall, want.small)
	}
	if !okBig || gotBig != want.big {
		t.Fatalf("WM_GETICON(ICON_BIG) = (0x%x, ok=%v), want 0x%x", gotBig, okBig, want.big)
	}

	// Idempotent second call must also succeed without reloading.
	if !SetProcessWindowIcon(pid, icoPath) {
		t.Fatal("second SetProcessWindowIcon returned false")
	}

	_ = stdin.Close()
	gotChildSmall := false
	gotChildBig := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch line {
		case "CHILD_ICON=0:1:1:1":
			gotChildSmall = true
		case "CHILD_ICON=1:1:1:1":
			gotChildBig = true
		}
	}
	if !gotChildSmall || !gotChildBig {
		t.Fatalf("child process GetIconInfo check failed: small=%v big=%v", gotChildSmall, gotChildBig)
	}
}

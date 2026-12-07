package app

// "Paste as keystrokes": type the host's clipboard (or a given text) into a
// running VM as US-layout key presses over its QMP socket. QEMU here has no
// clipboard channel to the guest (no qemu-vdagent chardev in the runtime, and
// macOS has no agent for one), so typing is how text gets in with no network,
// Recovery included.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/qmp"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type remoteTextItem struct {
	vmDir string
	text  string
}

// typing holds the VMs being typed into: QMP's socket serves one client, and
// two jobs at once would interleave their keys. Remote IME phrases use a
// per-VM FIFO queue so rapid continuous typing never drops characters while a
// previous paste is settling.
var typing = struct {
	mu           sync.Mutex
	busy         map[string]bool
	lastHintAt   map[string]time.Time
	remoteQueues map[string]chan remoteTextItem
	closing      map[string]bool
}{
	busy:         map[string]bool{},
	lastHintAt:   map[string]time.Time{},
	remoteQueues: map[string]chan remoteTextItem{},
	closing:      map[string]bool{},
}

// ErrNotTypeable is what the UI matches to show its own message.
var ErrNotTypeable = errors.New("not typeable")

func isControlOnlyText(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != '\n' && r != '\t' {
			return false
		}
	}
	return true
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 0x7E {
			return true
		}
	}
	return false
}

// TypeText sends text into a running VM and returns how many characters were
// sent. When Guest Tools is connected, arbitrary UTF-8 (including Chinese and
// emoji) is injected via the Guest Tools bridge + QMP Command+V; otherwise pure
// US-ASCII falls back to direct QMP USB keyboard strokes (works in Recovery and
// at the Login Window).
func (a *App) TypeText(name, text string) (int, error) {
	return a.injectTextIntoVM(name, "", text, false)
}

func (a *App) injectTextIntoVM(name, knownDir, text string, fromRemoteIME bool) (int, error) {
	return a.injectTextIntoVMWithOptions(name, knownDir, text, fromRemoteIME, false, false)
}

func (a *App) injectTextIntoVMWithOptions(name, knownDir, text string, fromRemoteIME, forceQMP, suppressLog bool) (int, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text == "" {
		return 0, errors.New("nothing to type")
	}

	typing.mu.Lock()
	if typing.busy[name] {
		typing.mu.Unlock()
		return 0, fmt.Errorf("%s is already being typed into", name)
	}
	typing.busy[name] = true
	typing.mu.Unlock()
	defer func() {
		typing.mu.Lock()
		delete(typing.busy, name)
		typing.mu.Unlock()
	}()

	ctx := a.baseCtx()
	vmDir := knownDir
	isNonMac := false
	if vm, ok := a.polledVM(name); ok && isNonMacOSVM(vm) {
		isNonMac = true
	}
	if vmDir == "" {
		if _, running := a.currentVMPID(ctx, name); !running {
			return 0, fmt.Errorf("%s is not running", name)
		}
		d, err := a.GetVMDetail(name)
		if err != nil {
			return 0, err
		}
		vmDir = d.Directory
		if d.DriverID != "" && d.DriverID != "builtin.driver.reims-macos" {
			isNonMac = true
		}
	}

	// Prefer Guest Tools Unicode injection for:
	//  - any non-ASCII (Chinese, CJK punctuation, emoji), OR
	//  - remote IME text (unless it's a bare Enter/Tab control key, which must
	//    press the physical key so forms/terminals submit properly).
	// When forceQMP is true (e.g. DPAPI login password unlock), skip Guest Tools
	// clipboard injection completely so secrets never touch the guest clipboard.
	wantGuestPaste := !forceQMP && !isControlOnlyText(text) && (hasNonASCII(text) || fromRemoteIME)
	if !isNonMac && !forceQMP && !wantGuestPaste && !isControlOnlyText(text) && utf8.RuneCountInString(text) > 16 {
		// On macOS, long ASCII text is faster via Cmd+V. On Linux, keep pure
		// US-ASCII on direct QMP keystrokes so terminals (Ctrl+Shift+V) and
		// GUI apps (Ctrl+V) both work without ambiguity.
		wantGuestPaste = true
	}

	if wantGuestPaste {
		a.mu.Lock()
		srv := a.guestTools
		a.mu.Unlock()
		if srv != nil {
			pasteCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			mode, err := srv.InjectText(pasteCtx, name, text, func(c context.Context) error {
				if isNonMac {
					return qmp.SendCtrlV(c, vmDir)
				}
				return a.sendPasteShortcutVM(c, vmDir)
			})
			cancel()
			if err == nil {
				n := utf8.RuneCountInString(text)
				if !fromRemoteIME && !suppressLog {
					shortcut := "Cmd+V"
					if isNonMac {
						shortcut = "Ctrl+V"
					}
					a.emitLog(name, fmt.Sprintf("Injected %d character(s) into %s via Guest Tools (%s) + %s.", n, name, mode, shortcut))
				}
				return n, nil
			}
			if !errors.Is(err, guesttools.ErrGuestToolsNotConnected) && !suppressLog {
				a.emitLog(name, fmt.Sprintf("Guest Tools text injection (%s) failed: %v", mode, err))
			}
		}
	}

	// Fallback (or bare Enter/Tab / Recovery / Login screen / forceQMP): QMP US keystrokes.
	n, err := a.typeTextVM(ctx, vmDir, text, nil)
	var ue *qmp.UntypeableError
	if errors.As(err, &ue) {
		if fromRemoteIME {
			typing.mu.Lock()
			last := typing.lastHintAt[name]
			shouldLog := time.Since(last) > 15*time.Second
			if shouldLog {
				typing.lastHintAt[name] = time.Now()
			}
			typing.mu.Unlock()
			if shouldLog && !suppressLog {
				a.emitLog(name, "Remote IME Unicode text received, but Guest Tools is not connected in macOS yet (install Guest Tools to enable Chinese/Unicode remote input).")
			}
		} else if !suppressLog {
			a.emitLog(name, "Paste as keystrokes refused: "+ue.Error())
		}
		return 0, fmt.Errorf("%w: %s", ErrNotTypeable, ue.Error())
	}
	if err != nil {
		if !suppressLog {
			a.emitLog(name, fmt.Sprintf("Paste as keystrokes stopped after %d keys: %v", n, err))
		}
		return n, err
	}
	if !fromRemoteIME && !suppressLog {
		a.emitLog(name, fmt.Sprintf("Typed %d keys into %s.", n, name))
	}
	return n, nil
}

// injectRemoteText queues text asynchronously from the Windows VK_PACKET hook
// or the reims-vgpu-window WM_CHAR bridge (/v1/host-text) onto a per-VM FIFO
// worker so rapid IME bursts are delivered strictly in order without drops.
func (a *App) injectRemoteText(vmName, vmDir, text string) {
	if vmName == "" || text == "" {
		return
	}
	typing.mu.Lock()
	ch, ok := typing.remoteQueues[vmName]
	if !ok {
		ch = make(chan remoteTextItem, 32)
		typing.remoteQueues[vmName] = ch
		go a.runRemoteTextQueue(vmName, ch)
	}
	if typing.closing[vmName] {
		typing.mu.Unlock()
		return
	}
	// releaseVMTyping closes ch under this lock. Keep the nonblocking send
	// inside the same critical section as the closing check.
	select {
	case ch <- remoteTextItem{vmDir: vmDir, text: text}:
	default:
	}
	typing.mu.Unlock()
}

func releaseVMTyping(vmName string) {
	typing.mu.Lock()
	names := []string{vmName}
	if vmName == "" {
		names = make([]string, 0, len(typing.remoteQueues))
		for name := range typing.remoteQueues {
			names = append(names, name)
		}
	}
	for _, name := range names {
		ch := typing.remoteQueues[name]
		if ch == nil {
			delete(typing.lastHintAt, name)
		} else if !typing.closing[name] {
			typing.closing[name] = true
			close(ch)
		}
	}
	typing.mu.Unlock()
}

func (a *App) runRemoteTextQueue(vmName string, ch <-chan remoteTextItem) {
	defer func() {
		typing.mu.Lock()
		delete(typing.remoteQueues, vmName)
		delete(typing.lastHintAt, vmName)
		delete(typing.closing, vmName)
		typing.mu.Unlock()
	}()
	for item := range ch {
		dir := item.vmDir
		combined := item.text
		// Coalesce adjacent queued non-control phrases that arrived while the
		// previous paste was settling.
		if !isControlOnlyText(combined) {
			for draining := true; draining; {
				select {
				case next, ok := <-ch:
					if !ok {
						return // the VM was removed while draining the queue
					}
					if isControlOnlyText(next.text) {
						_, _ = a.injectTextIntoVM(vmName, dir, combined, true)
						combined = next.text
						if next.vmDir != "" {
							dir = next.vmDir
						}
						draining = false
					} else {
						combined += next.text
						if dir == "" && next.vmDir != "" {
							dir = next.vmDir
						}
					}
				default:
					draining = false
				}
			}
		}
		_, _ = a.injectTextIntoVM(vmName, dir, combined, true)
	}
}

// TypeClipboard types or injects the host clipboard's text into a running VM.
func (a *App) TypeClipboard(name string) (int, error) {
	if a.ctx == nil {
		return 0, errors.New("no window")
	}
	text, err := wailsRuntime.ClipboardGetText(a.ctx)
	if err != nil {
		return 0, fmt.Errorf("read clipboard: %w", err)
	}
	if text == "" {
		return 0, errors.New("the clipboard has no text")
	}
	return a.TypeText(name, text)
}

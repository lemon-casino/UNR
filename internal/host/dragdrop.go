package host

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DropPoint holds normalized [0, 1] client-area drop coordinates inside a VM display window.
type DropPoint struct {
	X     float64
	Y     float64
	Valid bool
}

// DragDropCallbacks wires host-side VM window drag-and-drop events to App flows.
type DragDropCallbacks struct {
	// OnDropToVM fires asynchronously when Windows files/folders are dropped
	// directly onto a running VM window.
	OnDropToVM func(target IMETarget, paths []string)
	// OnDropToVMAt, when set, takes precedence over OnDropToVM and includes
	// normalized client-area drop coordinates inside the VM window.
	OnDropToVMAt func(target IMETarget, paths []string, pt DropPoint)
	// OnDragFromVM fires asynchronously when a mouse drag started inside a VM
	// window exits the VM window onto Windows. Returns staged host paths if
	// macOS was actively dragging files/folders.
	OnDragFromVM func(target IMETarget) ([]string, bool)
	// OnGuestDragEnd fires asynchronously when a drag started inside a VM ends
	// without leaving the VM window so macOS refreshes its drag baseline.
	OnGuestDragEnd func(target IMETarget)
	// OnGuestCopyFallback fires when a Guest->Host drag finished after the mouse
	// button was already released and files were copied directly to destDir.
	OnGuestCopyFallback func(target IMETarget, destDir string, names []string, copiedToClipboard bool)
	// OnGuestDropComplete fires when Windows OLE DoDragDrop completes cleanly.
	OnGuestDropComplete func(target IMETarget, names []string)
	// LabelForVM returns the overlay banner text for vmName.
	LabelForVM func(vmName string) string
	// Log writes a diagnostic message.
	Log func(vmName, msg string)
}

// DragDropBridge manages on-demand bidirectional Windows <-> macOS VM window
// drag-and-drop hooks and OLE overlay windows (active only while VMs run).
type DragDropBridge struct {
	mu          sync.Mutex
	cb          DragDropCallbacks
	targets     []IMETarget
	targetByPID atomic.Pointer[map[uint32]IMETarget]
	runner      *winDragDropRunner
	closed      bool
}

// NewDragDropBridge constructs an inactive DragDropBridge (zero OS hooks).
func NewDragDropBridge(cb DragDropCallbacks) *DragDropBridge {
	b := &DragDropBridge{cb: cb}
	empty := make(map[uint32]IMETarget)
	b.targetByPID.Store(&empty)
	return b
}

// SetTargets updates the set of running VM PIDs and starts or stops the OS
// drag-and-drop bridge on demand.
func (b *DragDropBridge) SetTargets(targets []IMETarget) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	cp := append([]IMETarget(nil), targets...)
	b.targets = cp
	m := make(map[uint32]IMETarget, len(cp))
	hasTargets := false
	for _, t := range cp {
		if t.PID > 0 {
			m[t.PID] = t
			hasTargets = true
		}
	}
	b.targetByPID.Store(&m)
	if hasTargets && b.runner == nil {
		if r, err := startWinDragDropRunner(b); err == nil {
			b.runner = r
		} else if b.cb.Log != nil {
			b.cb.Log("app", "Drag-and-drop bridge unavailable: "+err.Error())
		}
	} else if !hasTargets && b.runner != nil {
		b.runner.Close()
		b.runner = nil
	}
}

// IsActive reports whether the OS drag-and-drop bridge is currently running.
func (b *DragDropBridge) IsActive() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runner != nil
}

// Close tears down all OS hooks and overlay windows cleanly.
func (b *DragDropBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	r := b.runner
	b.runner = nil
	b.mu.Unlock()
	if r != nil {
		r.Close()
	}
}

// CopyPathsToDir recursively copies files and directories from paths into
// destDir without overwriting existing entries (auto-suffixing collisions like
// "name (2).ext"), skipping symlinks and preventing self-nesting loops.
func CopyPathsToDir(paths []string, destDir string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return nil, err
	}
	var copied []string
	var lastErr error
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		absSrc, err := filepath.Abs(p)
		if err != nil {
			lastErr = err
			continue
		}
		info, err := os.Lstat(absSrc)
		if err != nil {
			lastErr = err
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			// Guard against copying a directory into itself or its own descendant.
			rel, relErr := filepath.Rel(absSrc, absDest)
			if relErr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				lastErr = fmt.Errorf("cannot copy %s into itself", filepath.Base(absSrc))
				continue
			}
		}
		base := filepath.Base(absSrc)
		targetPath := uniqueHostDestPath(absDest, base, info.IsDir())
		if info.IsDir() {
			if err := copyDirRecursive(absSrc, targetPath, 0); err != nil {
				lastErr = err
				continue
			}
		} else if info.Mode().IsRegular() {
			if err := copyFileAtomic(absSrc, targetPath); err != nil {
				lastErr = err
				continue
			}
		} else {
			continue
		}
		copied = append(copied, filepath.Base(targetPath))
	}
	if len(copied) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return copied, nil
}

func uniqueHostDestPath(dir, base string, isDir bool) string {
	cand := filepath.Join(dir, base)
	if _, err := os.Lstat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := ""
	stem := base
	if !isDir {
		if e := filepath.Ext(base); e != "" && e != base {
			ext = e
			stem = strings.TrimSuffix(base, e)
		}
	}
	for n := 2; n < 10000; n++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, n, ext))
		if _, err := os.Lstat(next); os.IsNotExist(err) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext))
}

func copyDirRecursive(srcDir, dstDir string, depth int) error {
	if depth > 32 {
		return nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if err := copyDirRecursive(srcPath, dstPath, depth+1); err != nil {
				return err
			}
		} else if info.Mode().IsRegular() {
			if err := copyFileAtomic(srcPath, dstPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFileAtomic(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".reims-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

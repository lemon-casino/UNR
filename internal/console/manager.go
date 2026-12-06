// Package console serializes host-owned QMP console operations per VM.
package console

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/qmp"
)

// Manager arbitrates screen and input operations so concurrent host features
// never open competing QMP clients for the same VM.
type Manager struct {
	mu    sync.Mutex
	locks map[string]*vmLock
	dial  func(context.Context, string) (qmpSession, error)
}

type vmLock struct {
	semaphore chan struct{}
	users     int
	conn      qmpSession
}

type qmpSession interface {
	qmp.Executor
	qmp.QueryExecutor
	Screendump(string) (string, error)
	Close() error
}

func NewManager() *Manager {
	return &Manager{
		locks: make(map[string]*vmLock),
		dial: func(ctx context.Context, vmDir string) (qmpSession, error) {
			return qmp.Dial(ctx, "unix", qmp.SocketPath(vmDir))
		},
	}
}

// Forget closes any cached QMP session for a VM.
func (m *Manager) Forget(ctx context.Context, vmDir string) error {
	lock, release, err := m.acquire(ctx, vmDir)
	if err != nil {
		return err
	}
	defer release()
	if lock.conn != nil {
		err := lock.conn.Close()
		lock.conn = nil
		return err
	}
	return nil
}

// Close releases every cached QMP session when the owning plugin is disposed.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	dirs := make([]string, 0, len(m.locks))
	for dir := range m.locks {
		dirs = append(dirs, dir)
	}
	m.mu.Unlock()
	for _, dir := range dirs {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = m.Forget(ctx, dir)
		cancel()
	}
}

// Screendump writes one PPM frame while holding the VM's console lock.
func (m *Manager) Screendump(ctx context.Context, vmDir, path string) (string, error) {
	var format string
	err := m.withConn(ctx, vmDir, func(conn qmpSession) error {
		var err error
		format, err = conn.Screendump(path)
		return err
	})
	return format, err
}

// ScreendumpDisplay selects a specific guest display under the same console lock.
func (m *Manager) ScreendumpDisplay(ctx context.Context, vmDir, path, device string, head int) (string, error) {
	var format string
	err := m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		var err error
		format, err = qmp.ScreendumpDisplay(conn, path, device, head)
		return err
	})
	return format, err
}

// TypeText sends US-layout key strokes as one serialized console job.
func (m *Manager) TypeText(ctx context.Context, vmDir, text string, progress func(done, total int)) (int, error) {
	strokes, err := qmp.Strokes(text)
	if err != nil {
		return 0, err
	}
	if len(strokes) == 0 {
		return 0, errors.New("nothing to type")
	}
	done := 0
	err = m.withConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.TypeStrokes(ctx, conn, strokes, 20*time.Millisecond, 15*time.Millisecond, func(n int) {
			done = n
			if progress != nil {
				progress(n, len(strokes))
			}
		})
	})
	return done, err
}

// SendPasteShortcut sends Command+V through the exclusive console path.
func (m *Manager) SendPasteShortcut(ctx context.Context, vmDir string) error {
	return m.withConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.PressCombo(ctx, conn, 25*time.Millisecond, "v", "meta_l")
	})
}

func (m *Manager) PointerAvailable(ctx context.Context, vmDir string) (bool, error) {
	var available bool
	err := m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		mice, err := qmp.QueryMice(conn)
		if err == nil {
			available = qmp.HasCurrentAbsoluteMouse(mice)
		}
		return err
	})
	return available, err
}

func (m *Manager) MouseMove(ctx context.Context, vmDir string, x, y, width, height int) error {
	return m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.MouseMove(conn, x, y, width, height)
	})
}

func (m *Manager) MouseButton(ctx context.Context, vmDir, button string, down bool) error {
	return m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.MouseButton(conn, button, down)
	})
}

func (m *Manager) MouseButtonAt(ctx context.Context, vmDir string, x, y, width, height int, button string, down bool) error {
	return m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.MouseButtonAt(conn, x, y, width, height, button, down)
	})
}

func (m *Manager) SendKey(ctx context.Context, vmDir, key string, down bool) error {
	return m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.SendKey(conn, key, down)
	})
}

func (m *Manager) ReleaseInputs(ctx context.Context, vmDir string, keys, buttons []string) error {
	return m.withCancelableConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.ReleaseInputs(conn, keys, buttons)
	})
}

func (m *Manager) MouseClick(ctx context.Context, vmDir, button string) error {
	return m.withConn(ctx, vmDir, func(conn qmpSession) error {
		if err := qmp.MouseButton(conn, button, true); err != nil {
			return err
		}
		released := false
		defer func() {
			if !released {
				_ = qmp.MouseButton(conn, button, false)
			}
		}()
		timer := time.NewTimer(50 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if err := qmp.MouseButton(conn, button, false); err != nil {
			return err
		}
		released = true
		return nil
	})
}

func (m *Manager) MouseScroll(ctx context.Context, vmDir string, delta int, horizontal bool) error {
	return m.withConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.MouseScroll(conn, delta, horizontal)
	})
}

func (m *Manager) PressKey(ctx context.Context, vmDir, key string, modifiers ...string) error {
	key, err := normalizeKeyCode(key)
	if err != nil {
		return err
	}
	normalizedModifiers := make([]string, len(modifiers))
	for i, modifier := range modifiers {
		normalizedModifiers[i], err = normalizeModifier(modifier)
		if err != nil {
			return err
		}
	}
	return m.withConn(ctx, vmDir, func(conn qmpSession) error {
		return qmp.PressCombo(ctx, conn, 25*time.Millisecond, key, normalizedModifiers...)
	})
}

func normalizeKeyCode(key string) (string, error) {
	if key == " " {
		return "spc", nil
	}
	code := strings.ToLower(strings.TrimSpace(key))
	switch code {
	case "space":
		code = "spc"
	case "escape":
		code = "esc"
	case "enter", "return":
		code = "ret"
	case "pageup":
		code = "page_up"
	case "pagedown":
		code = "page_down"
	}
	if code == "" {
		return "", errors.New("key is required")
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return "", fmt.Errorf("unsupported key code %q", key)
		}
	}
	return code, nil
}

// NormalizeHeldKey maps a key or modifier name to the QMP key code that
// SendKey and ReleaseInputs take, so a caller can hold Command as well as A.
func NormalizeHeldKey(key string) (string, error) {
	if code, err := normalizeModifier(key); err == nil {
		return code, nil
	}
	return normalizeKeyCode(key)
}

func normalizeModifier(modifier string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(modifier))
	switch code {
	case "cmd", "command", "meta", "super":
		code = "meta_l"
	case "shift_l":
		code = "shift"
	case "ctrl", "ctrl_l", "control":
		code = "ctrl"
	case "alt_l", "option", "option_l":
		code = "alt"
	case "option_r":
		code = "alt_r"
	}
	switch code {
	case "shift", "shift_r", "ctrl", "ctrl_r", "alt", "alt_r", "meta_l", "meta_r":
		return code, nil
	default:
		return "", fmt.Errorf("unsupported key modifier %q", modifier)
	}
}

func (m *Manager) withConn(ctx context.Context, vmDir string, operation func(qmpSession) error) error {
	return m.withConnMode(ctx, vmDir, false, operation)
}

// Single-command operations can close their connection on cancellation.
// Multi-command jobs need it to release any held guest keys or buttons.
func (m *Manager) withCancelableConn(ctx context.Context, vmDir string, operation func(qmpSession) error) error {
	return m.withConnMode(ctx, vmDir, true, operation)
}

func (m *Manager) withConnMode(ctx context.Context, vmDir string, cancelIO bool, operation func(qmpSession) error) error {
	if operation == nil {
		return errors.New("console operation is unavailable")
	}
	lock, release, err := m.acquire(ctx, vmDir)
	if err != nil {
		return err
	}
	defer release()
	// QEMU's QMP Unix socket only serves one client at a time. Hold the per-VM
	// semaphore across the operation, then close the socket immediately so
	// suspend/migrate, blockstats, and external reims-ctl calls are never blocked.
	if lock.conn != nil {
		_ = lock.conn.Close()
		lock.conn = nil
	}
	dial := m.dial
	if dial == nil {
		dial = func(ctx context.Context, vmDir string) (qmpSession, error) {
			return qmp.Dial(ctx, "unix", qmp.SocketPath(vmDir))
		}
	}
	conn, err := dial(ctx, vmDir)
	if err != nil {
		return err
	}
	closeConn := sync.OnceFunc(func() { _ = conn.Close() })
	defer closeConn()
	if cancelIO {
		stopCancel := context.AfterFunc(ctx, closeConn)
		defer stopCancel()
	}
	return operation(conn)
}

func (m *Manager) acquire(ctx context.Context, vmDir string) (*vmLock, func(), error) {
	if m == nil {
		return nil, nil, errors.New("console manager is unavailable")
	}
	if ctx == nil {
		return nil, nil, errors.New("console context is unavailable")
	}
	key, err := lockKey(vmDir)
	if err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*vmLock)
	}
	lock := m.locks[key]
	if lock == nil {
		lock = &vmLock{semaphore: make(chan struct{}, 1)}
		m.locks[key] = lock
	}
	lock.users++
	m.mu.Unlock()

	select {
	case lock.semaphore <- struct{}{}:
		var once sync.Once
		return lock, func() {
			once.Do(func() {
				<-lock.semaphore
				m.release(key, lock)
			})
		}, nil
	case <-ctx.Done():
		m.release(key, lock)
		return nil, nil, ctx.Err()
	}
}

func (m *Manager) release(key string, lock *vmLock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock.users--
	if lock.users == 0 && lock.conn == nil && m.locks[key] == lock {
		delete(m.locks, key)
	}
}

func lockKey(vmDir string) (string, error) {
	if strings.TrimSpace(vmDir) == "" {
		return "", errors.New("VM directory is unavailable")
	}
	abs, err := filepath.Abs(vmDir)
	if err != nil {
		return "", fmt.Errorf("resolve VM directory: %w", err)
	}
	key := filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key, nil
}

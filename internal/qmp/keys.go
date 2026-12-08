package qmp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Typing text into a guest as key presses ("paste as keystrokes"). The guest
// sees a USB keyboard (`usb-kbd` in `reims-ctl command`, upstream 3731afd), so
// what each key produces depends on the guest's input source: the mapping
// below is the US / "ABC" layout macOS Recovery and a new install start with.

// Stroke is one key, pressed with or without Shift.
type Stroke struct {
	Key   string // QKeyCode name, as QMP's input-send-event takes it
	Shift bool
}

// MaxTypedRunes caps one job: at ~30 ms a key, 4000 keys take two minutes.
const MaxTypedRunes = 4000

// UntypeableError names the first character a US keyboard can't type.
type UntypeableError struct {
	Rune rune
	Pos  int // 1-based character position
}

func (e *UntypeableError) Error() string {
	return fmt.Sprintf("character %q (U+%04X) at position %d can't be typed on a US keyboard", e.Rune, e.Rune, e.Pos)
}

var plainKeys = map[rune]string{
	' ': "spc", '\n': "ret", '\t': "tab",
	'-': "minus", '=': "equal", '[': "bracket_left", ']': "bracket_right",
	'\\': "backslash", ';': "semicolon", '\'': "apostrophe", '`': "grave_accent",
	',': "comma", '.': "dot", '/': "slash",
}

var shiftedKeys = map[rune]string{
	'!': "1", '@': "2", '#': "3", '$': "4", '%': "5", '^': "6", '&': "7", '*': "8", '(': "9", ')': "0",
	'_': "minus", '+': "equal", '{': "bracket_left", '}': "bracket_right", '|': "backslash",
	':': "semicolon", '"': "apostrophe", '~': "grave_accent", '<': "comma", '>': "dot", '?': "slash",
}

// StrokeFor maps one character to a key on a US layout.
func StrokeFor(r rune) (Stroke, bool) {
	switch {
	case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return Stroke{Key: string(r)}, true
	case r >= 'A' && r <= 'Z':
		return Stroke{Key: string(r - 'A' + 'a'), Shift: true}, true
	}
	if k, ok := plainKeys[r]; ok {
		return Stroke{Key: k}, true
	}
	if k, ok := shiftedKeys[r]; ok {
		return Stroke{Key: k, Shift: true}, true
	}
	return Stroke{}, false
}

// Strokes turns text into key presses. It refuses the whole text if any
// character can't be typed, so a command is never typed half-way. Windows line
// ends become one Return.
func Strokes(text string) ([]Stroke, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	out := make([]Stroke, 0, len(text))
	pos := 0
	for _, r := range text {
		pos++
		if pos > MaxTypedRunes {
			return nil, fmt.Errorf("text is longer than %d characters", MaxTypedRunes)
		}
		s, ok := StrokeFor(r)
		if !ok {
			return nil, &UntypeableError{Rune: r, Pos: pos}
		}
		out = append(out, s)
	}
	return out, nil
}

// Executor is the part of a QMP session typing needs.
type Executor interface {
	Execute(command string, args any) error
}

func keyEvent(key string, down bool) map[string]any {
	return map[string]any{
		"type": "key",
		"data": map[string]any{
			"down": down,
			"key":  map[string]any{"type": "qcode", "data": key},
		},
	}
}

func sendKeys(q Executor, down bool, keys ...string) error {
	events := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		events = append(events, keyEvent(k, down))
	}
	return q.Execute("input-send-event", map[string]any{"events": events})
}

// SendKey sends one QKeyCode transition. Callers pair a press with a release.
func SendKey(q Executor, key string, down bool) error {
	if q == nil {
		return errors.New("QMP session is unavailable")
	}
	return sendKeys(q, down, key)
}

// ReleaseInputs clears held keys and pointer buttons in one QMP input report.
func ReleaseInputs(q Executor, keys, buttons []string) error {
	if q == nil {
		return errors.New("QMP session is unavailable")
	}
	if len(keys)+len(buttons) == 0 {
		return nil
	}
	events := make([]map[string]any, 0, len(keys)+len(buttons))
	for _, key := range keys {
		events = append(events, keyEvent(key, false))
	}
	for _, button := range buttons {
		events = append(events, mouseButtonEvent(button, false))
	}
	return q.Execute("input-send-event", map[string]any{"events": events})
}

// ParseKeyCombo splits a "+"-separated key combination into the final key
// and the modifiers held down for it, all as QKeyCode names. An empty combo or
// an empty part is an error.
func ParseKeyCombo(combo string) (key string, modifiers []string, err error) {
	combo = strings.ToLower(strings.TrimSpace(combo))
	if combo == "" {
		return "", nil, fmt.Errorf("empty key combination")
	}
	parts := strings.Split(combo, "+")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return "", nil, fmt.Errorf("key combination %q has an empty key", combo)
		}
		for _, r := range p {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
				return "", nil, fmt.Errorf("key combination %q has an invalid key name %q", combo, p)
			}
		}
	}
	key = strings.TrimSpace(parts[len(parts)-1])
	for _, p := range parts[:len(parts)-1] {
		modifiers = append(modifiers, strings.TrimSpace(p))
	}
	return key, modifiers, nil
}

// TypeStrokes presses and releases each key in turn, holding it for hold and
// waiting gap before the next, so the guest's USB keyboard queue never fills.
// On any error or cancel it releases Shift so no modifier is left held down.
func TypeStrokes(ctx context.Context, q Executor, strokes []Stroke, hold, gap time.Duration, progress func(done int)) (err error) {
	shiftDown := false
	defer func() {
		if shiftDown {
			_ = sendKeys(q, false, "shift")
		}
	}()
	for i, s := range strokes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Shift != shiftDown {
			if err := sendKeys(q, s.Shift, "shift"); err != nil {
				return err
			}
			shiftDown = s.Shift
		}
		if err := sendKeys(q, true, s.Key); err != nil {
			return err
		}
		sleep(ctx, hold)
		if err := sendKeys(q, false, s.Key); err != nil {
			return err
		}
		sleep(ctx, gap)
		if progress != nil {
			progress(i + 1)
		}
	}
	return nil
}

var (
	runtimeTempDirMu sync.RWMutex
	runtimeTempDir   string
)

// SetRuntimeTempDir records Lemon-UNR's active DataRoot temp directory (the
// TEMP/TMP passed to reims-ctl) so SocketPath(vmDir) can locate Windows
// reims-ctl QMP sockets stored under %TEMP%\reims-ctl\<hash>.qmp even for VMs
// imported outside DataRoot.
func SetRuntimeTempDir(dir string) {
	runtimeTempDirMu.Lock()
	runtimeTempDir = strings.TrimSpace(dir)
	runtimeTempDirMu.Unlock()
}

func getRuntimeTempDir() string {
	runtimeTempDirMu.RLock()
	d := runtimeTempDir
	runtimeTempDirMu.RUnlock()
	return d
}

func fnv1a64Hex(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%016x", h.Sum64())
}

func stateJSONSocketPath(vmDir string) string {
	if raw, err := os.ReadFile(filepath.Join(vmDir, "state.json")); err == nil {
		var st struct {
			QMPSocket string `json:"qmp_socket"`
		}
		if json.Unmarshal(raw, &st) == nil {
			if s := strings.TrimSpace(st.QMPSocket); s != "" {
				return s
			}
		}
	}
	return ""
}

// inferDataRootTempDir derives <DataRoot>\tmp when vmDir follows Lemon-UNR's
// standard layout (<DataRoot>\data\reims-ctl\vms\<name>).
func inferDataRootTempDir(vmDir string) string {
	clean := filepath.Clean(vmDir)
	p1 := filepath.Dir(clean)
	p2 := filepath.Dir(p1)
	p3 := filepath.Dir(p2)
	root := filepath.Dir(p3)
	if strings.EqualFold(filepath.Base(p1), "vms") &&
		strings.EqualFold(filepath.Base(p2), "reims-ctl") &&
		strings.EqualFold(filepath.Base(p3), "data") &&
		root != "" && root != p3 {
		return filepath.Join(root, "tmp")
	}
	return ""
}

func reimsOutsideSocketCandidates(vmDir, tmpDir string) []string {
	if strings.TrimSpace(vmDir) == "" {
		return nil
	}
	name := fnv1a64Hex(canonicalizePathForQMP(vmDir)) + ".qmp"
	roots := []string{
		strings.TrimSpace(tmpDir),
		getRuntimeTempDir(),
		inferDataRootTempDir(vmDir),
		os.TempDir(),
	}
	seen := make(map[string]bool, len(roots))
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		if r == "" {
			continue
		}
		cand := filepath.Join(r, "reims-ctl", name)
		key := cand
		if runtime.GOOS == "windows" {
			key = strings.ToLower(filepath.Clean(cand))
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, cand)
	}
	return out
}

// SocketPath is the QMP socket path for vmDir.
//   - For QEMU-managed Linux/Android VMs, state.json's qmp_socket takes precedence.
//   - On Windows, reims-ctl >= 2026-12-06 places every VM's QMP socket under
//     %TEMP%\reims-ctl\<fnv1a64(canonicalize(vmDir))>.qmp; if such a socket
//     exists on disk, it is returned before falling back to <vmDir>/qmp.sock.
func SocketPath(vmDir string) string {
	if s := stateJSONSocketPath(vmDir); s != "" {
		return s
	}
	if runtime.GOOS == "windows" {
		for _, cand := range reimsOutsideSocketCandidates(vmDir, "") {
			if _, err := os.Lstat(cand); err == nil {
				return cand
			}
		}
	}
	return filepath.Join(vmDir, "qmp.sock")
}

// SocketPathCandidates returns all candidate QMP socket paths for a VM in
// priority order (active state.json socket, Windows reims-ctl outside sockets,
// and legacy <vmDir>/qmp.sock).
func SocketPathCandidates(vmDir, vmName, tmpDir string) []string {
	if s := stateJSONSocketPath(vmDir); s != "" {
		return []string{s}
	}
	own := filepath.Join(vmDir, "qmp.sock")
	if runtime.GOOS == "windows" {
		cands := reimsOutsideSocketCandidates(vmDir, tmpDir)
		return append(cands, own)
	}
	primary := SocketPathForVM(vmDir, vmName, tmpDir)
	if primary == own {
		return []string{own}
	}
	return []string{primary, own}
}

// SocketPathForVM mirrors reims-ctl's QMP socket placement on Windows
// (%TEMP%\reims-ctl\<fnv1a64(canonicalize(vmDir))>.qmp, with fallback to legacy
// <vmDir>/qmp.sock when only that exists) and Unix long-path hashing.
func SocketPathForVM(vmDir, vmName, tmpDir string) string {
	if s := stateJSONSocketPath(vmDir); s != "" {
		return s
	}
	own := filepath.Join(vmDir, "qmp.sock")
	if runtime.GOOS == "windows" {
		cands := reimsOutsideSocketCandidates(vmDir, tmpDir)
		for _, cand := range cands {
			if _, err := os.Lstat(cand); err == nil {
				return cand
			}
		}
		if _, err := os.Lstat(own); err == nil {
			return own
		}
		if len(cands) > 0 {
			return cands[0]
		}
		return own
	}
	if len(own) < 100 || vmName == "" {
		return own
	}
	if tmpDir == "" {
		tmpDir = os.TempDir()
	}
	const maxSocketPath = 103
	runtimeDir := filepath.Join(tmpDir, "reims-ctl")
	if named := filepath.Join(runtimeDir, vmName+".qmp"); len(named) <= maxSocketPath {
		return named
	}
	shortName := fnv1a64Hex(vmName) + ".qmp"
	hashed := filepath.Join(runtimeDir, shortName)
	if len(hashed) > maxSocketPath {
		return filepath.Join("/tmp/reims-ctl", shortName)
	}
	return hashed
}

// PressCombo holds modifiers, presses and releases key, then releases modifiers
// in reverse order. Any error or cancellation releases every key still down.
func PressCombo(ctx context.Context, q Executor, hold time.Duration, key string, modifiers ...string) error {
	var downMods []string
	keyDown := false
	defer func() {
		if keyDown {
			_ = sendKeys(q, false, key)
		}
		for i := len(downMods) - 1; i >= 0; i-- {
			_ = sendKeys(q, false, downMods[i])
		}
	}()
	for _, m := range modifiers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sendKeys(q, true, m); err != nil {
			return err
		}
		downMods = append(downMods, m)
		sleep(ctx, hold)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := sendKeys(q, true, key); err != nil {
		return err
	}
	keyDown = true
	sleep(ctx, hold)
	if err := sendKeys(q, false, key); err != nil {
		return err
	}
	keyDown = false
	sleep(ctx, hold)
	for i := len(downMods) - 1; i >= 0; i-- {
		m := downMods[i]
		downMods = downMods[:i]
		if err := sendKeys(q, false, m); err != nil {
			return err
		}
	}
	return nil
}

// SendPasteShortcut presses Command+V (meta_l + v) in a running macOS VM over
// its QMP socket. Works in every macOS app without Accessibility permissions.
func SendPasteShortcut(ctx context.Context, vmDir string) error {
	q, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return err
	}
	defer q.Close()
	return PressCombo(ctx, q, 25*time.Millisecond, "v", "meta_l")
}

// SendCtrlV sends Ctrl+V over QMP for non-macOS guests (Linux / Windows).
func SendCtrlV(ctx context.Context, vmDir string) error {
	q, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return err
	}
	defer q.Close()
	return PressCombo(ctx, q, 25*time.Millisecond, "v", "ctrl")
}

// PressComboWithRelease releases any source modifiers already held in QEMU's
// virtual keyboard (e.g. ctrl from a translated Windows Ctrl+C), then presses
// targetMods + targetKey and releases them in reverse order. Any error or
// cancellation releases every target key still held down.
func PressComboWithRelease(ctx context.Context, q Executor, hold time.Duration, releaseMods, targetMods []string, targetKey string) error {
	if targetKey == "" && len(targetMods) == 0 {
		return fmt.Errorf("shortcut combo is empty")
	}
	settle := hold
	if settle > 10*time.Millisecond {
		settle = 10 * time.Millisecond
	}
	if len(releaseMods) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sendKeys(q, false, releaseMods...); err != nil {
			return err
		}
		sleep(ctx, settle)
	}

	var downMods []string
	keyDown := false
	defer func() {
		if keyDown {
			_ = sendKeys(q, false, targetKey)
		}
		for i := len(downMods) - 1; i >= 0; i-- {
			_ = sendKeys(q, false, downMods[i])
		}
	}()

	for _, m := range targetMods {
		if m == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sendKeys(q, true, m); err != nil {
			return err
		}
		downMods = append(downMods, m)
		sleep(ctx, settle)
	}

	if targetKey != "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sendKeys(q, true, targetKey); err != nil {
			return err
		}
		keyDown = true
		sleep(ctx, hold)
		if err := sendKeys(q, false, targetKey); err != nil {
			return err
		}
		keyDown = false
		sleep(ctx, settle)
	} else {
		sleep(ctx, hold)
	}

	for i := len(downMods) - 1; i >= 0; i-- {
		m := downMods[i]
		downMods = downMods[:i]
		if err := sendKeys(q, false, m); err != nil {
			return err
		}
	}
	return nil
}

// SendShortcutCombo dials the VM's QMP socket and executes PressComboWithRelease.
func SendShortcutCombo(ctx context.Context, vmDir string, releaseMods, targetMods []string, targetKey string) error {
	q, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return err
	}
	defer q.Close()
	return PressComboWithRelease(ctx, q, 16*time.Millisecond, releaseMods, targetMods, targetKey)
}

// TypeIntoVM types text into a running VM through its QMP socket and returns
// how many keys it pressed.
func TypeIntoVM(ctx context.Context, vmDir, text string, progress func(done, total int)) (int, error) {
	strokes, err := Strokes(text)
	if err != nil {
		return 0, err
	}
	if len(strokes) == 0 {
		return 0, fmt.Errorf("nothing to type")
	}
	q, err := Dial(ctx, "unix", SocketPath(vmDir))
	if err != nil {
		return 0, err
	}
	defer q.Close()
	done := 0
	err = TypeStrokes(ctx, q, strokes, 20*time.Millisecond, 15*time.Millisecond, func(n int) {
		done = n
		if progress != nil {
			progress(n, len(strokes))
		}
	})
	return done, err
}

func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

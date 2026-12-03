package console

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

type fakeSession struct {
	closed atomic.Bool
	active *atomic.Int32
	maxAct *atomic.Int32
	events []string
}

func (f *fakeSession) Execute(command string, args any) error {
	cur := f.active.Add(1)
	for {
		old := f.maxAct.Load()
		if cur <= old || f.maxAct.CompareAndSwap(old, cur) {
			break
		}
	}
	defer f.active.Add(-1)
	time.Sleep(10 * time.Millisecond)
	f.events = append(f.events, command)
	return nil
}

func (f *fakeSession) Query(command string, args any) (json.RawMessage, error) {
	if command == "query-mice" {
		return json.RawMessage(`[{"name":"QEMU USB Tablet","index":0,"current":true,"absolute":true}]`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakeSession) Screendump(path string) (string, error) {
	return "ppm", nil
}

func (f *fakeSession) Close() error {
	f.closed.Store(true)
	return nil
}

func TestManagerSerializesAndClosesConnPerOp(t *testing.T) {
	dir := t.TempDir()
	var active, maxAct, dialCount atomic.Int32
	var sessions []*fakeSession
	mgr := &Manager{
		locks: make(map[string]*vmLock),
		dial: func(_ context.Context, _ string) (qmpSession, error) {
			dialCount.Add(1)
			s := &fakeSession{active: &active, maxAct: &maxAct}
			sessions = append(sessions, s)
			return s, nil
		},
	}

	done := make(chan error, 2)
	go func() { done <- mgr.MouseMove(context.Background(), dir, 10, 20, 100, 100) }()
	go func() { done <- mgr.PressKey(context.Background(), dir, "return", "cmd") }()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("console op failed: %v", err)
		}
	}
	if maxAct.Load() != 1 {
		t.Fatalf("expected serialized QMP access, max concurrent = %d", maxAct.Load())
	}
	if dialCount.Load() != 2 {
		t.Fatalf("expected one fresh QMP connection per op, got %d", dialCount.Load())
	}
	for i, s := range sessions {
		if !s.closed.Load() {
			t.Errorf("session %d was not closed after operation", i)
		}
	}
}

func TestNormalizeKeyAndModifier(t *testing.T) {
	cases := map[string]string{
		" ":        "spc",
		"space":    "spc",
		"Escape":   "esc",
		"return":   "ret",
		"ENTER":    "ret",
		"PageUp":   "page_up",
		"pagedown": "page_down",
		"a":        "a",
	}
	for in, want := range cases {
		got, err := normalizeKeyCode(in)
		if err != nil || got != want {
			t.Errorf("normalizeKeyCode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := normalizeKeyCode("bad-key"); err == nil {
		t.Error("expected error for invalid key code")
	}
	for in, want := range map[string]string{"cmd": "meta_l", "command": "meta_l", "option": "alt", "control": "ctrl"} {
		got, err := normalizeModifier(in)
		if err != nil || got != want {
			t.Errorf("normalizeModifier(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

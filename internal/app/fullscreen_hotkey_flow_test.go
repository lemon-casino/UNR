package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/host"
)

func TestFullscreenHotkeySettings(t *testing.T) {
	a := &App{cfg: &config.Config{DataRoot: t.TempDir()}}
	t.Cleanup(a.fullscreenHotkey.Close)
	want := FullscreenHotkeyStatus{Hotkey: host.DefaultFullscreenHotkey, DefaultHotkey: host.DefaultFullscreenHotkey}
	if got := a.GetFullscreenHotkey(); got != want {
		t.Fatalf("default status = %+v, want %+v", got, want)
	}

	want.Enabled = true
	want.Hotkey = "Ctrl+Alt+Enter"
	got, err := a.SetFullscreenHotkey(FullscreenHotkeyConfig{Enabled: true, Hotkey: "option+return+control"})
	if err != nil || got != want {
		t.Fatalf("enabled status = %+v, %v, want %+v", got, err, want)
	}
	path := filepath.Join(a.cfg.DataRoot, config.ConfigFileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetFullscreenHotkey(FullscreenHotkeyConfig{Hotkey: "Alt+Tab"}); err == nil {
		t.Fatal("invalid request succeeded")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || a.GetFullscreenHotkey() != want {
		t.Fatalf("invalid update changed settings: read error = %v, status = %+v", err, a.GetFullscreenHotkey())
	}

	want.Enabled = false
	got, err = a.SetFullscreenHotkey(FullscreenHotkeyConfig{})
	if err != nil || got != want {
		t.Fatalf("disabled status = %+v, %v, want %+v", got, err, want)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.FullscreenHotkeyEnabled || saved.FullscreenHotkey != want.Hotkey {
		t.Fatalf("saved settings = %t, %q", saved.FullscreenHotkeyEnabled, saved.FullscreenHotkey)
	}
	want.Enabled = true
	got, err = a.SetFullscreenHotkey(FullscreenHotkeyConfig{Enabled: true})
	if err != nil || got != want {
		t.Fatalf("re-enabled status = %+v, %v, want %+v", got, err, want)
	}
}

func TestFullscreenHotkeySaveFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, config.ConfigFileName), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.Config{DataRoot: dir, FullscreenHotkey: "F8"}}
	t.Cleanup(a.fullscreenHotkey.Close)
	if _, err := a.SetFullscreenHotkey(FullscreenHotkeyConfig{Enabled: true, Hotkey: "F9"}); err == nil {
		t.Fatal("save to a directory succeeded")
	}
	if got := a.GetFullscreenHotkey(); got.Enabled || got.Hotkey != "F8" || got.HookActive {
		t.Fatalf("failed save changed app settings: %+v", got)
	}
}

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// isolate points the user config dir and the legacy default at temp folders.
func isolate(t *testing.T) (legacy string) {
	t.Helper()
	cfgHome := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", cfgHome)
	} else {
		t.Setenv("XDG_CONFIG_HOME", cfgHome)
		t.Setenv("HOME", cfgHome)
	}
	t.Setenv("LEMON_UNR_DATA_ROOT", "")
	legacy = filepath.Join(t.TempDir(), "legacy")
	old := legacyDataRoot
	legacyDataRoot = func() string { return legacy }
	t.Cleanup(func() { legacyDataRoot = old })
	return legacy
}

func TestFirstLaunchNeedsSetupUntilAFolderIsChosen(t *testing.T) {
	isolate(t)
	_, needs, err := Resolve()
	if err != nil || !needs {
		t.Fatalf("fresh machine: needs=%v err=%v", needs, err)
	}
	chosen := filepath.Join(t.TempDir(), "Data", "lemon-unr")
	cfg := Default()
	cfg.DataRoot = chosen
	if err := Save("", cfg); err != nil {
		t.Fatal(err)
	}
	if err := SaveLocation(chosen); err != nil {
		t.Fatal(err)
	}
	got, needs, err := Resolve()
	if err != nil || needs || got.DataRoot != chosen {
		t.Fatalf("after choosing: root=%q needs=%v err=%v", got.DataRoot, needs, err)
	}
	if CurrentDataRoot() != chosen {
		t.Fatalf("CurrentDataRoot = %q", CurrentDataRoot())
	}
}

func TestExistingInstallIsAdoptedWithoutAsking(t *testing.T) {
	legacy := isolate(t)
	cfg := Default()
	cfg.DataRoot = legacy
	cfg.ActiveRuntime = "3731afd"
	if err := Save(filepath.Join(legacy, ConfigFileName), cfg); err != nil {
		t.Fatal(err)
	}
	got, needs, err := Resolve()
	if err != nil || needs || got.ActiveRuntime != "3731afd" {
		t.Fatalf("legacy: %+v needs=%v err=%v", got, needs, err)
	}
	if root, ok := ReadLocation(); !ok || root != legacy {
		t.Fatalf("location not recorded: %q %v", root, ok)
	}
}

func TestLoadFullscreenHotkeyFields(t *testing.T) {
	for _, tc := range []struct {
		name, raw, hotkey string
		enabled           bool
	}{
		{"invalid key", `{"auto_pin_pcores":false,"fullscreen_hotkey":123,"fullscreen_hotkey_enabled":true}`, "", true},
		{"invalid enabled", `{"auto_pin_pcores":false,"fullscreen_hotkey":"  Ctrl+F  ","fullscreen_hotkey_enabled":"yes"}`, "Ctrl+F", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ConfigFileName)
			if err := os.WriteFile(path, []byte(tc.raw), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AutoPinPCores || cfg.FullscreenHotkey != tc.hotkey || cfg.FullscreenHotkeyEnabled != tc.enabled {
				t.Fatalf("unexpected config: %+v", cfg)
			}
		})
	}
}

func TestEnvOverridesEverything(t *testing.T) {
	isolate(t)
	env := t.TempDir()
	t.Setenv("LEMON_UNR_DATA_ROOT", env)
	cfg, needs, err := Resolve()
	if err != nil || needs || cfg.DataRoot != env {
		t.Fatalf("env: root=%q needs=%v err=%v", cfg.DataRoot, needs, err)
	}
	if _, err := os.Stat(LocationPath()); !os.IsNotExist(err) {
		t.Fatal("env override must not write the location file")
	}
}

func TestLegacyCandidateChannelReadsAsAlpha(t *testing.T) {
	p := filepath.Join(t.TempDir(), ConfigFileName)
	if err := os.WriteFile(p, []byte(`{"data_root":"x","runtime_channel":"candidate"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RuntimeChannel != "alpha" {
		t.Fatalf("runtime_channel = %q, want alpha", cfg.RuntimeChannel)
	}
}

func TestRuntimeChannelDefaultsToAlphaAndHonorsStable(t *testing.T) {
	if got := Default().RuntimeChannel; got != "alpha" {
		t.Fatalf("Default().RuntimeChannel = %q, want alpha", got)
	}
	dir := t.TempDir()
	unsetPath := filepath.Join(dir, "unset.json")
	if err := os.WriteFile(unsetPath, []byte(`{"data_root":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(unsetPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RuntimeChannel != "alpha" {
		t.Fatalf("unset runtime_channel = %q, want alpha", cfg.RuntimeChannel)
	}

	stablePath := filepath.Join(dir, "stable.json")
	if err := os.WriteFile(stablePath, []byte(`{"data_root":"x","runtime_channel":"stable"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(stablePath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RuntimeChannel != "stable" {
		t.Fatalf("explicit stable runtime_channel = %q, want stable", cfg.RuntimeChannel)
	}
}

package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lemon-casino/UNR/internal/i18n"
)

type Config struct {
	DataRoot       string            `json:"data_root"`
	// ImageRoot overrides the layered OS image storage directory (macos/,
	// linux/<distro>/, android/<distro>/). Empty defaults to <DataRoot>/images.
	ImageRoot      string            `json:"image_root,omitempty"`
	Locale         i18n.Locale       `json:"locale"`
	ActiveRuntime  string            `json:"active_runtime,omitempty"`
	ActiveRuntimes map[string]string `json:"active_runtimes,omitempty"`
	AutoPinPCores  bool              `json:"auto_pin_pcores"`
	DefaultGPU    string      `json:"default_gpu,omitempty"`
	// RuntimeChannel is "alpha" (default, also when empty) or "stable":
	// whether online install offers alpha runtimes (portable-runtime-spec.md §6).
	// "candidate", the name used before 2026-11-28, is read as "alpha".
	RuntimeChannel string `json:"runtime_channel,omitempty"`
	QEMUASLR       bool   `json:"qemu_aslr,omitempty"`
	// AppUpdateChannel is "stable" (default, also when empty), "alpha", or "dev":
	// controls which Lemon-UNR client releases CheckAppUpdate offers, and whether
	// previous executables/installers are kept on startup for rollback.
	AppUpdateChannel string `json:"app_update_channel,omitempty"`
	// MinimizeToTray keeps Lemon-UNR running in the Windows system tray when the
	// main window is closed so Guest Tools bridges stay alive. Defaults to true.
	MinimizeToTray *bool `json:"minimize_to_tray,omitempty"`
	// SyncHostMemorySMBIOS overrides QEMU's default SMBIOS Type 17 memory spec
	// (2666 MHz DDR4) with the host's physical memory speed and generation so
	// macOS About This Mac reports the host's real RAM frequency. Defaults to false.
	SyncHostMemorySMBIOS bool   `json:"sync_host_memory_smbios,omitempty"`
	HostDNSMode          string `json:"host_dns_mode,omitempty"`
	HostDNSDoHURL        string `json:"host_dns_doh_url,omitempty"`
	// GitHubMirrorEnabled opts in to accelerating read-only GitHub asset/raw
	// downloads through a China mirror proxy. Off by default.
	GitHubMirrorEnabled bool   `json:"github_mirror_enabled,omitempty"`
	GitHubMirrorURL     string `json:"github_mirror_url,omitempty"`
	// ShortcutRemap translates Windows keyboard shortcuts into macOS shortcuts
	// while a running VM window is focused.
	ShortcutRemap           *ShortcutRemapConfig `json:"shortcut_remap,omitempty"`
	FullscreenHotkeyEnabled bool                 `json:"fullscreen_hotkey_enabled,omitempty"`
	FullscreenHotkey        string               `json:"fullscreen_hotkey,omitempty"`
	// EnableHypervisorSwitch unlocks the Hyper-V / WHPX boot launch switch in
	// Settings for users who alternate with exclusive-mode VMware. Off by
	// default; toggling this preference alone never alters Windows boot config.
	EnableHypervisorSwitch bool `json:"enable_hypervisor_switch,omitempty"`
}

// ShouldMinimizeToTray returns true when closing the main window should hide to tray.
func (c *Config) ShouldMinimizeToTray() bool {
	if c == nil || c.MinimizeToTray == nil {
		return true
	}
	return *c.MinimizeToTray
}

// ActiveRuntimeForKind returns the active runtime commit for the given kind.
// Legacy configs store the default "reims-vgpu" selection in ActiveRuntime.
func (c *Config) ActiveRuntimeForKind(kind string) string {
	if c == nil {
		return ""
	}
	kind = strings.TrimSpace(kind)
	if kind == "" || kind == "reims-vgpu" {
		if c.ActiveRuntimes != nil {
			if v := strings.TrimSpace(c.ActiveRuntimes["reims-vgpu"]); v != "" {
				return v
			}
		}
		return strings.TrimSpace(c.ActiveRuntime)
	}
	if c.ActiveRuntimes != nil {
		if v := strings.TrimSpace(c.ActiveRuntimes[kind]); v != "" {
			return v
		}
	}
	prefix := kind + "/"
	if strings.HasPrefix(c.ActiveRuntime, prefix) {
		return strings.TrimSpace(strings.TrimPrefix(c.ActiveRuntime, prefix))
	}
	return ""
}

// SetActiveRuntimeForKind updates the active runtime selection for kind without
// clobbering other runtime kinds.
func (c *Config) SetActiveRuntimeForKind(kind, commit string) {
	if c == nil {
		return
	}
	kind = strings.TrimSpace(kind)
	commit = strings.TrimSpace(commit)
	if kind == "" || kind == "reims-vgpu" {
		c.ActiveRuntime = commit
		if c.ActiveRuntimes != nil {
			if commit == "" {
				delete(c.ActiveRuntimes, "reims-vgpu")
			} else {
				c.ActiveRuntimes["reims-vgpu"] = commit
			}
		}
		return
	}
	if commit == "" {
		if c.ActiveRuntimes != nil {
			delete(c.ActiveRuntimes, kind)
		}
		return
	}
	if c.ActiveRuntimes == nil {
		c.ActiveRuntimes = make(map[string]string)
	}
	c.ActiveRuntimes[kind] = commit
}

const ConfigFileName = "lemon-unr.json"

func DefaultDataRoot() string {
	if v := os.Getenv("LEMON_UNR_DATA_ROOT"); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		if st, err := os.Stat(`D:\`); err == nil && st.IsDir() {
			return `D:\Data\lemon-unr`
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "lemon-unr-data"
	}
	return filepath.Join(home, "lemon-unr-data")
}

// ExpandHomePath resolves a leading ~ for the current user.
func ExpandHomePath(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// CurrentDataRoot is the data folder in effect: LEMON_UNR_DATA_ROOT, else the
// folder chosen at first launch (LocationPath), else DefaultDataRoot.
func CurrentDataRoot() string {
	if v := os.Getenv("LEMON_UNR_DATA_ROOT"); v != "" {
		return v
	}
	if root, ok := ReadLocation(); ok {
		return root
	}
	return DefaultDataRoot()
}

func DefaultConfigPath() string {
	return filepath.Join(CurrentDataRoot(), ConfigFileName)
}

// LocationPath is the one small file kept outside the data folder: it records
// which folder was chosen, so the next launch finds it. %APPDATA%\lemon-unr on
// Windows. Everything else (runtimes, VMs, installers) lives in the data folder.
// LEMON_UNR_LOCATION_FILE overrides it (testing the first-launch screen without
// touching the real pointer).
func LocationPath() string {
	if p := os.Getenv("LEMON_UNR_LOCATION_FILE"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "lemon-unr", "location.json")
}

type location struct {
	DataRoot string `json:"data_root"`
}

// ReadLocation returns the data folder chosen at first launch, if any.
func ReadLocation() (string, bool) {
	p := LocationPath()
	if p == "" {
		return "", false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	var loc location
	if json.Unmarshal(raw, &loc) != nil || loc.DataRoot == "" {
		return "", false
	}
	return loc.DataRoot, true
}

// SaveLocation records the chosen data folder for the next launch.
func SaveLocation(dataRoot string) error {
	p := LocationPath()
	if p == "" {
		return errors.New("no user config directory")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(location{DataRoot: dataRoot}, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return retryFileConflict(func() error { return os.Rename(tmp, p) })
}

// Resolve loads the config for the app and reports whether first-launch setup
// is needed: no LEMON_UNR_DATA_ROOT, no recorded folder, and no lemon-unr.json in
// the default folder. An install from before the picker existed (a config in
// the default folder) is adopted and recorded, so it is never asked again.
// legacyDataRoot is where installs before the first-launch picker kept their
// config; a variable so tests can point it elsewhere.
var legacyDataRoot = DefaultDataRoot

func Resolve() (cfg *Config, needsSetup bool, err error) {
	if os.Getenv("LEMON_UNR_FIRST_RUN") == "1" {
		// Simulate a fresh machine (testing the first-launch screen).
		return Default(), true, nil
	}
	if os.Getenv("LEMON_UNR_DATA_ROOT") != "" {
		cfg, err = Load("")
		return cfg, false, err
	}
	if _, ok := ReadLocation(); ok {
		cfg, err = Load("")
		return cfg, false, err
	}
	legacy := filepath.Join(legacyDataRoot(), ConfigFileName)
	if _, statErr := os.Stat(legacy); statErr == nil {
		cfg, err = Load(legacy)
		if err == nil {
			_ = SaveLocation(cfg.DataRoot)
		}
		return cfg, false, err
	}
	return Default(), true, nil
}

func Default() *Config {
	return &Config{
		DataRoot:       CurrentDataRoot(),
		Locale:         i18n.Auto,
		AutoPinPCores:  true,
		DefaultGPU:     "auto",
		RuntimeChannel: "alpha",
	}
}

func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	cfg, err := LoadExisting(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	return cfg, err
}

// LoadExisting reads an existing config and reports a missing file to the caller.
func LoadExisting(path string) (*Config, error) {
	var raw []byte
	err := retryFileConflict(func() error {
		var readErr error
		raw, readErr = os.ReadFile(path)
		return readErr
	})
	if err != nil {
		return nil, err
	}
	cfg := Default()
	disk := struct {
		*Config
		FullscreenHotkeyEnabled json.RawMessage `json:"fullscreen_hotkey_enabled"`
		FullscreenHotkey        json.RawMessage `json:"fullscreen_hotkey"`
		GitHubMirrorEnabled     json.RawMessage `json:"github_mirror_enabled"`
		GitHubMirrorURL         json.RawMessage `json:"github_mirror_url"`
	}{Config: cfg}
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, err
	}
	if len(disk.FullscreenHotkeyEnabled) != 0 {
		// The optional shortcut fields retain their defaults on a type mismatch.
		_ = json.Unmarshal(disk.FullscreenHotkeyEnabled, &cfg.FullscreenHotkeyEnabled)
	}
	if len(disk.FullscreenHotkey) != 0 {
		_ = json.Unmarshal(disk.FullscreenHotkey, &cfg.FullscreenHotkey)
		cfg.FullscreenHotkey = strings.TrimSpace(cfg.FullscreenHotkey)
	}
	if len(disk.GitHubMirrorEnabled) != 0 {
		_ = json.Unmarshal(disk.GitHubMirrorEnabled, &cfg.GitHubMirrorEnabled)
	}
	if len(disk.GitHubMirrorURL) != 0 {
		_ = json.Unmarshal(disk.GitHubMirrorURL, &cfg.GitHubMirrorURL)
		cfg.GitHubMirrorURL = strings.TrimSpace(cfg.GitHubMirrorURL)
	}
	if cfg.DataRoot == "" {
		cfg.DataRoot = filepath.Dir(path)
	}
	cfg.Locale = i18n.ParsePreference(string(cfg.Locale))
	if cfg.RuntimeChannel == "" || cfg.RuntimeChannel == "candidate" {
		cfg.RuntimeChannel = "alpha"
	}
	if cfg.AppUpdateChannel != "" {
		switch cfg.AppUpdateChannel {
		case "stable", "alpha", "dev":
		default:
			cfg.AppUpdateChannel = "stable"
		}
	}
	return cfg, nil
}

func Save(path string, cfg *Config) error {
	if path == "" {
		path = filepath.Join(cfg.DataRoot, ConfigFileName)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return retryFileConflict(func() error { return os.Rename(tmp, path) })
}

func (c *Config) RuntimesDir() string  { return filepath.Join(c.DataRoot, "runtimes") }
func (c *Config) XDGConfigDir() string { return filepath.Join(c.DataRoot, "config") }
func (c *Config) XDGDataDir() string   { return filepath.Join(c.DataRoot, "data") }
func (c *Config) QemuVMsDir() string   { return filepath.Join(c.XDGDataDir(), "qemu", "vms") }
func (c *Config) XDGCacheDir() string { return filepath.Join(c.DataRoot, "cache") }
func (c *Config) ImagesDir() string   { return filepath.Join(c.DataRoot, "images") }
func (c *Config) TempDir() string     { return filepath.Join(c.DataRoot, "tmp") }
func (c *Config) SharedDir() string   { return filepath.Join(c.DataRoot, "shared") }

// EffectiveImageRoot returns the configured layered image storage directory,
// falling back to <DataRoot>/images when ImageRoot is unset.
func (c *Config) EffectiveImageRoot() string {
	if c != nil {
		if v := strings.TrimSpace(c.ImageRoot); v != "" {
			return filepath.Clean(ExpandHomePath(v))
		}
	}
	return c.ImagesDir()
}

// ImageOSDir returns the OS-tier directory inside EffectiveImageRoot
// (e.g. <ImageRoot>/macos, <ImageRoot>/linux, <ImageRoot>/android).
func (c *Config) ImageOSDir(osKind string) string {
	return filepath.Join(c.EffectiveImageRoot(), strings.ToLower(strings.TrimSpace(osKind)))
}

// ImageLayerDir returns a nested layered directory inside EffectiveImageRoot.
func (c *Config) ImageLayerDir(parts ...string) string {
	elems := make([]string, 0, len(parts)+1)
	elems = append(elems, c.EffectiveImageRoot())
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			elems = append(elems, s)
		}
	}
	return filepath.Join(elems...)
}

func (c *Config) EnsureDirs() error {
	for _, d := range []string{
		c.DataRoot,
		c.RuntimesDir(),
		c.XDGConfigDir(),
		c.XDGDataDir(),
		c.XDGCacheDir(),
		c.ImagesDir(),
		c.EffectiveImageRoot(),
		c.TempDir(),
		c.SharedDir(),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

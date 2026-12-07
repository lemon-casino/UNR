package osicons

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed icons/linux.ico
var linuxICO []byte

//go:embed icons/android.ico
var androidICO []byte

var materializeMu sync.Mutex

// Has reports whether an embedded Windows runtime icon is bundled for osKind.
func Has(osKind string) bool {
	_, ok := Bytes(osKind)
	return ok
}

// Bytes returns the embedded .ico bytes for osKind, if a custom OS icon exists.
// macOS intentionally returns false so reims-vgpu retains its own runtime icon.
func Bytes(osKind string) ([]byte, bool) {
	switch strings.ToLower(strings.TrimSpace(osKind)) {
	case "linux":
		if len(linuxICO) == 0 {
			return nil, false
		}
		return linuxICO, true
	case "android":
		if len(androidICO) == 0 {
			return nil, false
		}
		return androidICO, true
	default:
		return nil, false
	}
}

// Materialize ensures the embedded .ico for osKind is written under
// <cacheDir>/os-icons/<osKind>.ico with up-to-date contents and returns its path.
// When osKind has no bundled custom icon, it returns ("", false, nil).
func Materialize(cacheDir, osKind string) (string, bool, error) {
	kind := strings.ToLower(strings.TrimSpace(osKind))
	raw, ok := Bytes(kind)
	if !ok {
		return "", false, nil
	}
	if strings.TrimSpace(cacheDir) == "" {
		return "", false, fmt.Errorf("cache directory is empty")
	}

	materializeMu.Lock()
	defer materializeMu.Unlock()

	dir := filepath.Join(cacheDir, "os-icons")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false, fmt.Errorf("create os-icons cache dir: %w", err)
	}
	dst := filepath.Join(dir, kind+".ico")
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, raw) {
		return dst, true, nil
	}
	tmp, err := os.CreateTemp(dir, kind+".*.ico.tmp")
	if err != nil {
		return "", false, fmt.Errorf("create temp icon file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return "", false, fmt.Errorf("write temp icon file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", false, fmt.Errorf("close temp icon file: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		// On Windows, Rename fails if dst is locked or already exists in some cases;
		// fall back to direct write if dst exists with stale bytes.
		if werr := os.WriteFile(dst, raw, 0o644); werr != nil {
			return "", false, fmt.Errorf("install icon file %s: %w", dst, err)
		}
		return dst, true, nil
	}
	cleanup = false
	return dst, true, nil
}

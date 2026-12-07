package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/imagemarket"
	"github.com/lemon-casino/UNR/internal/installer"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const imageCatalogTTL = 15 * time.Minute

// ImageRootInfo describes the active layered OS image storage location, its
// default path, free disk space, and per-OS storage usage.
type ImageRootInfo struct {
	Path           string  `json:"path"`
	DefaultPath    string  `json:"default_path"`
	IsCustom       bool    `json:"is_custom"`
	FreeGB         float64 `json:"free_gb"`
	MacOSBytes     int64   `json:"macos_bytes"`
	LinuxBytes     int64   `json:"linux_bytes"`
	AndroidBytes   int64   `json:"android_bytes"`
	TotalBytes     int64   `json:"total_bytes"`
	LegacyMacOSDir string  `json:"legacy_macos_dir,omitempty"`
}

// GetImageRootInfo reports the active layered image storage root, free space,
// and per-OS footprint across macos/, linux/, and android/.
func (a *App) GetImageRootInfo() ImageRootInfo {
	cfg := a.runtimeConfig()
	eff := cfg.EffectiveImageRoot()
	def := cfg.ImagesDir()
	isCustom := strings.TrimSpace(cfg.ImageRoot) != "" && !sameDataFolder(eff, def)

	freeGB, _ := host.FreeGB(existingAncestor(eff))
	macBytes := dirSizeBytes(cfg.ImageOSDir("macos"))
	legacyDir := installer.LegacyDir(&cfg)
	legacyShown := ""
	if !sameDataFolder(legacyDir, cfg.ImageOSDir("macos")) {
		if lb := dirSizeBytes(legacyDir); lb > 0 {
			macBytes += lb
			legacyShown = legacyDir
		}
	}
	linuxBytes := dirSizeBytes(cfg.ImageOSDir(imagemarket.OSLinux))
	androidBytes := dirSizeBytes(cfg.ImageOSDir(imagemarket.OSAndroid))
	return ImageRootInfo{
		Path:           eff,
		DefaultPath:    def,
		IsCustom:       isCustom,
		FreeGB:         freeGB,
		MacOSBytes:     macBytes,
		LinuxBytes:     linuxBytes,
		AndroidBytes:   androidBytes,
		TotalBytes:     macBytes + linuxBytes + androidBytes,
		LegacyMacOSDir: legacyShown,
	}
}

// SetImageRoot updates the default layered image storage directory used by the
// Image Market (macos/, linux/<distro>/, android/<distro>/). Passing an empty
// path resets to the default <DataRoot>/images directory.
func (a *App) SetImageRoot(dir string) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()

	if a.hasActiveImageDownloads() {
		return errors.New("an image download is currently in progress; pause or wait for it to finish before changing the image storage folder")
	}

	a.mu.Lock()
	cfgCopy := *a.cfg
	a.mu.Unlock()
	loc := i18n.EffectiveLocale(cfgCopy.Locale)

	trimmed := strings.TrimSpace(dir)
	var nextCustom string
	var targetDir string
	if trimmed == "" {
		nextCustom = ""
		targetDir = cfgCopy.ImagesDir()
	} else {
		cleaned := filepath.Clean(config.ExpandHomePath(trimmed))
		if err := validateDataRoot(cleaned, loc); err != nil {
			return err
		}
		if sameDataFolder(cleaned, cfgCopy.ImagesDir()) {
			nextCustom = ""
			targetDir = cfgCopy.ImagesDir()
		} else {
			nextCustom = cleaned
			targetDir = cleaned
		}
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create image directory %s: %w", targetDir, err)
	}
	if err := writable(targetDir); err != nil {
		return err
	}

	cfgCopy.ImageRoot = nextCustom
	if err := rt.SavePreferences(&cfgCopy); err != nil {
		return err
	}

	a.mu.Lock()
	a.cfg.ImageRoot = nextCustom
	a.mu.Unlock()

	a.emitLog("installer", "Image storage folder set to "+targetDir)
	a.recordActivity("ok", "image.root", "Image storage folder updated", targetDir, "")
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// OpenImageRoot opens the active layered image storage directory in File Explorer.
func (a *App) OpenImageRoot() error {
	cfg := a.runtimeConfig()
	dir := cfg.EffectiveImageRoot()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return host.OpenFolder(dir)
}

func (a *App) hasActiveImageDownloads() bool {
	for _, tk := range tasks.list() {
		if tk.Status != TaskRunning {
			continue
		}
		switch tk.Kind {
		case "installer-download", "recovery-download", "image-download":
			return true
		}
	}
	return false
}

// ListImageCatalog returns official downloadable Linux (Debian, Ubuntu, Fedora,
// openSUSE) and Android (Bliss OS, Android-x86) x86-64 images. Results are
// cached in memory for 15 minutes unless refresh is true.
func (a *App) ListImageCatalog(osKind string, refresh bool) (*imagemarket.CatalogResult, error) {
	key := strings.ToLower(strings.TrimSpace(osKind))
	if key == "" {
		key = "all"
	}

	if !refresh {
		a.imageMarketMu.Lock()
		cached := a.imageCatalogCache[key]
		a.imageMarketMu.Unlock()
		if cached != nil && time.Since(time.UnixMilli(cached.FetchedAt)) < imageCatalogTTL {
			return cached, nil
		}
	}

	client := imagemarket.NewCatalogClient(nil)
	res := client.Fetch(a.baseCtx(), osKind)

	a.imageMarketMu.Lock()
	if a.imageCatalogCache == nil {
		a.imageCatalogCache = make(map[string]*imagemarket.CatalogResult)
	}
	if len(res.Items) > 0 {
		a.imageCatalogCache[key] = res
	}
	a.imageMarketMu.Unlock()

	return res, nil
}

// ListCachedImages lists downloaded (and partial .part) Linux and Android images
// stored under the configured layered ImageRoot.
func (a *App) ListCachedImages(osKind string) ([]imagemarket.CachedImage, error) {
	cfg := a.runtimeConfig()
	return imagemarket.ScanCached(cfg.EffectiveImageRoot(), osKind)
}

// DownloadMarketImage downloads a Linux or Android image from the official
// catalog into its layered subdirectory under ImageRoot, tracking live byte
// progress in the shared task manager. CancelTask pauses the download cleanly
// while retaining the .part file for HTTP Range resume.
func (a *App) DownloadMarketImage(item imagemarket.CatalogItem) (string, error) {
	relClean, err := imagemarket.CleanRelPath(item.RelPath)
	if err != nil {
		return "", err
	}
	item.RelPath = relClean
	if strings.TrimSpace(item.Title) == "" {
		item.Title = item.FileName
	}

	a.ensureTaskEmitter()
	cfg := a.runtimeConfig()
	imageRoot := cfg.EffectiveImageRoot()

	a.imageMarketMu.Lock()
	if a.activeImageDownloads == nil {
		a.activeImageDownloads = make(map[string]string)
	}
	if existingID, ok := a.activeImageDownloads[relClean]; ok {
		a.imageMarketMu.Unlock()
		return existingID, nil
	}
	ctx, cancel := context.WithCancel(a.baseCtx())
	taskID := tasks.startWithInstaller("image-download", item.Title, "", item.OSKind, item.RelPath, TaskPhaseDownloading, cancel)
	a.activeImageDownloads[relClean] = taskID
	a.imageMarketMu.Unlock()

	a.emitLog("installer", fmt.Sprintf("Downloading %s -> %s", item.Title, filepath.Join(imageRoot, filepath.FromSlash(relClean))))

	go func() {
		defer cancel()
		defer func() {
			a.imageMarketMu.Lock()
			if a.activeImageDownloads[relClean] == taskID {
				delete(a.activeImageDownloads, relClean)
			}
			a.imageMarketMu.Unlock()
		}()

		httpClient := &http.Client{}
		finalPath, derr := imagemarket.Download(ctx, httpClient, imageRoot, item, func(stage string, done, total int64) {
			if stage == "verifying" {
				tasks.update(taskID, installer.Update{
					Kind:    installer.KindStep,
					Step:    "verifying checksum",
					Message: "verifying checksum",
					Percent: -1,
				})
				return
			}
			pct := -1.0
			if total > 0 {
				pct = float64(done) * 100 / float64(total)
				if pct > 100 {
					pct = 100
				}
			}
			tasks.update(taskID, installer.Update{
				Kind:    installer.KindProgress,
				Step:    "downloading " + item.FileName,
				Done:    done,
				Total:   total,
				Percent: pct,
			})
		})
		if ctx.Err() != nil && derr != nil {
			derr = context.Canceled
		}
		switch {
		case derr == nil:
			a.emitLog("installer", "Image ready: "+finalPath)
			a.recordActivity("ok", "image.download", item.Title, relClean, "")
			tasks.finish(taskID, finalPath, nil)
		case errors.Is(derr, context.Canceled):
			a.emitLog("installer", "Download paused: "+item.FileName+" (resume supported)")
			tasks.finish(taskID, "", context.Canceled)
		default:
			a.emitLog("installer", "Download error ("+item.FileName+"): "+derr.Error())
			a.recordActivity("error", "image.download", item.Title, derr.Error(), "")
			tasks.finish(taskID, "", derr)
		}
	}()

	return taskID, nil
}

// DeleteCachedImage removes a cached Linux or Android image (or .part file) by
// its layered relative path under ImageRoot, refusing files actively being
// downloaded or currently attached to any VM.
func (a *App) DeleteCachedImage(relPath string) error {
	cleaned, err := imagemarket.CleanRelPath(relPath)
	if err != nil {
		return err
	}
	logicalRel := strings.TrimSuffix(cleaned, ".part")
	a.imageMarketMu.Lock()
	_, active := a.activeImageDownloads[logicalRel]
	a.imageMarketMu.Unlock()
	if active {
		return fmt.Errorf("%s is being downloaded now: pause or wait for it to finish before deleting", filepath.Base(logicalRel))
	}

	cfg := a.runtimeConfig()
	target, _, err := imagemarket.ResolveLayeredPath(cfg.EffectiveImageRoot(), cleaned)
	if err != nil {
		return err
	}
	if vmName := a.findVMUsingImagePath(target); vmName != "" {
		return fmt.Errorf("%s is currently attached to VM %q: eject it first or delete the VM", filepath.Base(cleaned), vmName)
	}
	if err := imagemarket.DeleteCached(cfg.EffectiveImageRoot(), cleaned); err != nil {
		return err
	}
	a.emitLog("installer", "Deleted cached image "+cleaned)
	return nil
}

// findVMUsingImagePath checks both macOS vm.toml and QEMU Linux/Android vm.json
// metadata to see whether any VM currently attaches absPath as its installer or ISO.
func (a *App) findVMUsingImagePath(absPath string) string {
	want := normalizeComparePath(absPath)
	if want == "" {
		return ""
	}
	cfg := a.runtimeConfig()

	// 1. Check macOS VMs under <XDGData>/reims-ctl/vms/*/vm.toml
	macVMsDir := filepath.Join(cfg.XDGDataDir(), "reims-ctl", "vms")
	if entries, err := os.ReadDir(macVMsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			vmDir := filepath.Join(macVMsDir, e.Name())
			raw, rerr := os.ReadFile(filepath.Join(vmDir, "vm.toml"))
			if rerr != nil {
				continue
			}
			for _, line := range strings.Split(string(raw), "\n") {
				t := strings.TrimSpace(line)
				if !strings.HasPrefix(t, "installer") {
					continue
				}
				k, v, ok := strings.Cut(t, "=")
				if !ok || strings.TrimSpace(k) != "installer" {
					continue
				}
				p := strings.Trim(strings.TrimSpace(v), `"'`)
				p = strings.ReplaceAll(p, `\\`, `\`)
				if p == "" {
					continue
				}
				p = config.ExpandHomePath(p)
				if !filepath.IsAbs(p) {
					p = filepath.Join(vmDir, p)
				}
				if normalizeComparePath(p) == want {
					return e.Name()
				}
			}
		}
	}

	// 2. Check Linux / Android VMs under <XDGData>/qemu/vms/*/vm.json
	qemuVMsDir := cfg.QemuVMsDir()
	if entries, err := os.ReadDir(qemuVMsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			raw, rerr := os.ReadFile(filepath.Join(qemuVMsDir, e.Name(), "vm.json"))
			if rerr != nil {
				continue
			}
			var meta struct {
				Name    string `json:"name"`
				ISOPath string `json:"iso_path"`
			}
			if json.Unmarshal(raw, &meta) != nil || strings.TrimSpace(meta.ISOPath) == "" {
				continue
			}
			if normalizeComparePath(config.ExpandHomePath(meta.ISOPath)) == want {
				if meta.Name != "" {
					return meta.Name
				}
				return e.Name()
			}
		}
	}
	return ""
}

func normalizeComparePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return strings.ToLower(filepath.Clean(p))
}

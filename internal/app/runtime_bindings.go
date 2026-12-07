package app

// Online runtime install from GitHub Releases (internal/runtime/remote.go).
// Downloads run as "runtime-install" tasks, so progress shows in the status bar.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/version"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) baseCtx() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *App) includeAlpha() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return rt.NormalizeChannel(a.cfg.RuntimeChannel) == rt.ChannelAlpha
}

// remoteCache keeps the release list per runtime kind for a while: GitHub
// allows 60 unauthenticated API requests an hour, and the host page, wizard,
// first launch and CLI all ask for it.
type remoteCacheKey struct {
	kind  string
	alpha bool
}

type remoteCacheEntry struct {
	at   time.Time
	list []rt.Remote
}

var remoteCache = struct {
	sync.Mutex
	entries map[remoteCacheKey]remoteCacheEntry
}{entries: make(map[remoteCacheKey]remoteCacheEntry)}

const remoteCacheTTL = 10 * time.Minute

// ListRemoteRuntimes lists published default ("reims-vgpu") runtimes for the configured channel.
func (a *App) ListRemoteRuntimes() ([]rt.Remote, error) {
	return a.ListRemoteRuntimesForKind(rt.DefaultKind)
}

// ListRemoteRuntimesForKind lists published runtimes for kind ("reims-vgpu",
// "qemu-virtio", or "" for all) on the configured channel.
func (a *App) ListRemoteRuntimesForKind(kind string) ([]rt.Remote, error) {
	return a.ListRemoteRuntimesForKindChannel(kind, a.includeAlpha())
}

// ListRemoteRuntimesForKindChannel lists published runtimes for kind with an
// explicit includeAlpha toggle (e.g. showing available alpha qemu-virtio builds).
func (a *App) ListRemoteRuntimesForKindChannel(kind string, includeAlpha bool) ([]rt.Remote, error) {
	kind = strings.TrimSpace(kind)
	key := remoteCacheKey{kind: kind, alpha: includeAlpha}
	remoteCache.Lock()
	defer remoteCache.Unlock()
	if ent, ok := remoteCache.entries[key]; ok && ent.list != nil && time.Since(ent.at) < remoteCacheTTL {
		return ent.list, nil
	}
	list, err := rt.ListDefaultRemoteForKind(a.baseCtx(), kind, includeAlpha)
	if err != nil {
		return nil, err
	}
	remoteCache.entries[key] = remoteCacheEntry{at: time.Now(), list: list}
	return list, nil
}

// forgetRemoteRuntimes drops all cached release lists (after an install or channel change).
func forgetRemoteRuntimes() {
	remoteCache.Lock()
	clear(remoteCache.entries)
	remoteCache.Unlock()
}

// SetRuntimeChannel picks "stable" or "alpha" for online installs
// ("candidate", the old name for alpha, is still accepted).
func (a *App) SetRuntimeChannel(channel string) error {
	switch channel {
	case rt.ChannelStable, rt.ChannelAlpha, "candidate":
		channel = rt.NormalizeChannel(channel)
	default:
		return fmt.Errorf("unknown channel %q", channel)
	}
	if err := a.setPreference(func(cfg *config.Config) { cfg.RuntimeChannel = channel }); err != nil {
		return err
	}
	forgetRemoteRuntimes()
	return nil
}

// InstallRuntimeOnline downloads, verifies and installs a published reims-vgpu
// runtime ("" or "latest" for the newest on the channel) and makes it active.
func (a *App) InstallRuntimeOnline(commit string) (string, error) {
	return a.InstallRuntimeOnlineForKind(rt.DefaultKind, commit)
}

// InstallRuntimeOnlineForKind downloads, verifies, installs, and activates a
// published runtime for kind ("reims-vgpu" or "qemu-virtio").
func (a *App) InstallRuntimeOnlineForKind(kind, commit string) (string, error) {
	a.mu.Lock()
	if a.needsSetup {
		a.mu.Unlock()
		return "", errors.New("choose a data folder first")
	}
	cfg := *a.cfg
	a.mu.Unlock()

	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = rt.DefaultKind
	}
	subject := strings.TrimSpace(commit)
	if subject == "" {
		subject = "latest"
	}
	if kind != rt.DefaultKind {
		subject = kind + "/" + subject
	}
	for _, t := range tasks.list() {
		if t.Kind == "runtime-install" && t.Status == TaskRunning {
			return t.ID, nil
		}
	}
	a.ensureTaskEmitter()
	ctx, cancel := context.WithCancel(a.baseCtx())
	id := tasks.start("runtime-install", subject, "", cancel)
	go func() {
		defer cancel()
		res, err := a.installRuntimeForKind(ctx, &cfg, kind, commit, id)
		switch {
		case err == nil:
			tasks.finish(id, res, nil)
		case ctx.Err() != nil:
			a.emitLog("runtime", "Runtime download paused; installing again continues where it stopped")
			tasks.finish(id, "", context.Canceled)
		default:
			a.emitLog("runtime", "Runtime install error: "+err.Error())
			tasks.finish(id, "", err)
		}
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
	}()
	return id, nil
}

func (a *App) installRuntimeForKind(ctx context.Context, cfg *config.Config, kind, commit, taskID string) (string, error) {
	src := rt.DefaultSource()
	step := func(msg string) {
		a.emitLog("runtime", msg)
		tasks.update(taskID, installer.Update{Kind: installer.KindStep, Message: msg, Percent: -1})
	}
	step(fmt.Sprintf("Looking up %s runtime releases", kind))
	// An explicit commit may be an alpha even on the stable channel: the
	// user asked for it by name.
	includeAlpha := rt.NormalizeChannel(cfg.RuntimeChannel) == rt.ChannelAlpha || (commit != "" && commit != "latest")
	list, err := rt.ListDefaultRemoteForKind(ctx, kind, includeAlpha)
	if err != nil {
		return "", err
	}
	r, err := rt.Pick(list, commit)
	if err != nil {
		return "", err
	}

	if !rt.IsInstalledForKind(cfg, kind, r.Commit) {
		step("Downloading runtime " + r.Commit)
		path, err := src.Download(ctx, *r, rt.DownloadsDir(cfg), func(done, total int64) {
			tasks.update(taskID, installer.Update{
				Kind: installer.KindProgress, Step: "downloading runtime " + r.Commit,
				Done: done, Total: total, Percent: percent(done, total),
			})
		})
		if err != nil {
			return "", err
		}
		step("Installing runtime " + r.Commit)
		inst, err := rt.InstallFromArchive(cfg, path)
		if err != nil {
			if errors.Is(err, rt.ErrRuntimeInUse) {
				return "", i18n.NewCodedError(a.locale(), "E_RUNTIME_IN_USE", "runtime.install_in_use", nil, err)
			}
			return "", err
		}
		_ = os.Remove(path) // the unpacked runtime is what's kept
		r.Commit = inst.Commit
		if inst.Kind != "" {
			kind = inst.Kind
		}
	}

	if err := a.activateInstalledRuntimeForKind(cfg, kind, r.Commit); err != nil {
		return "", err
	}
	if r.SourceRepo != "" {
		a.emitLog("runtime", fmt.Sprintf("Runtime %s/%s (%s, %s) installed and active", kind, r.Commit, r.Channel, r.SourceRepo))
	} else {
		a.emitLog("runtime", fmt.Sprintf("Runtime %s/%s (%s) installed and active", kind, r.Commit, r.Channel))
	}
	return r.Commit, nil
}

func percent(done, total int64) float64 {
	if total <= 0 {
		return -1
	}
	return float64(done) * 100 / float64(total)
}

var appUpdateCache struct {
	sync.Mutex
	at      time.Time
	channel string
	info    *version.UpdateInfo
}

// SetAppUpdateChannel picks "stable", "alpha", or "dev" for Lemon-UNR client
// updates. Selecting "alpha" or "dev" also preserves old executables and
// downloaded installers on startup so users can roll back safely.
func (a *App) SetAppUpdateChannel(channel string) error {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case version.ChannelStable, version.ChannelAlpha, version.ChannelDev:
		channel = version.NormalizeChannel(channel)
	default:
		return fmt.Errorf("unknown app update channel %q", channel)
	}
	if err := a.setPreference(func(cfg *config.Config) { cfg.AppUpdateChannel = channel }); err != nil {
		return err
	}
	appUpdateCache.Lock()
	appUpdateCache.info = nil
	appUpdateCache.channel = ""
	appUpdateCache.Unlock()
	appUpdateReady.Lock()
	appUpdateReady.version, appUpdateReady.path, appUpdateReady.sha256 = "", "", ""
	appUpdateReady.Unlock()
	return nil
}

// CheckAppUpdate checks GitHub Releases for a newer Lemon-UNR version on the
// configured app update channel. Results are cached for 10 minutes unless force is true.
func (a *App) CheckAppUpdate(force bool) (version.UpdateInfo, error) {
	a.mu.Lock()
	ch := version.ChannelStable
	if a.cfg != nil {
		ch = version.NormalizeChannel(a.cfg.AppUpdateChannel)
	}
	a.mu.Unlock()

	appUpdateCache.Lock()
	defer appUpdateCache.Unlock()
	if !force && appUpdateCache.info != nil && appUpdateCache.channel == ch && time.Since(appUpdateCache.at) < remoteCacheTTL {
		return *appUpdateCache.info, nil
	}
	info, err := version.DefaultSource().CheckUpdateChannel(a.baseCtx(), version.Version, ch)
	if err != nil {
		return info, err
	}
	copyInfo := info
	appUpdateCache.at = time.Now()
	appUpdateCache.channel = ch
	appUpdateCache.info = &copyInfo
	return info, nil
}

func validateExternalHTTPSURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n\"'<>\\") {
		return "", fmt.Errorf("refusing to open invalid URL")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("refusing to open invalid URL")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("refusing to open non-HTTPS URL")
	}
	return u.String(), nil
}

// OpenURL opens an HTTPS link in the host's default browser.
func (a *App) OpenURL(raw string) error {
	clean, err := validateExternalHTTPSURL(raw)
	if err != nil {
		return err
	}
	if a.ctx == nil {
		return errors.New("window context not ready")
	}
	wailsRuntime.BrowserOpenURL(a.ctx, clean)
	return nil
}

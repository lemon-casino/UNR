package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/cli"
	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/control"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/imagemarket"
	"github.com/lemon-casino/UNR/internal/installguide"
	"github.com/lemon-casino/UNR/internal/mcp"
	"github.com/lemon-casino/UNR/internal/netproxy"
	"github.com/lemon-casino/UNR/internal/networkmsg"
	"github.com/lemon-casino/UNR/internal/packetbridge"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/tray"
	"github.com/lemon-casino/UNR/internal/version"
	"github.com/lemon-casino/UNR/internal/vmstart"
	"github.com/wailsapp/wails/v2/pkg/options"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) OpenWindowsSecurityExclusions() error {
	a.emitLog("host", "Opening Windows Security settings...")
	return host.OpenWindowsSecurityExclusions()
}

func (a *App) GetDefenderExclusionCommand() string {
	a.mu.Lock()
	dataRoot := a.cfg.DataRoot
	a.mu.Unlock()
	return host.DefenderExclusionCommand(dataRoot)
}

type PendingChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

type AppState struct {
	QuitMode       string                     `json:"quit_mode,omitempty"`
	Config         *config.Config             `json:"config"`
	Host           host.Report                `json:"host"`
	Optimizations  []host.Optimization        `json:"optimizations"`
	Runtimes                []rt.Installed             `json:"runtimes"`
	ActiveRuntime           *rt.Installed              `json:"active_runtime,omitempty"`
	ActiveRuntimes          map[string]*rt.Installed   `json:"active_runtimes,omitempty"`
	RuntimeCaptureSupported bool                       `json:"runtime_capture_supported"`
	CanSuspend              bool                       `json:"can_suspend"`
	CurrentAgentVersion     int                        `json:"current_agent_version"`
	VMs                     []reims.VMListItem         `json:"vms"`
	Transitions    map[string]string          `json:"transitions"`
	PendingChanges map[string][]PendingChange `json:"pending_changes"`
	ActiveGuides   []string                   `json:"active_guides,omitempty"`
	// InstallGuideEnabled is true while the builtin.install-guide plugin is active.
	InstallGuideEnabled bool `json:"install_guide_enabled,omitempty"`
	// NeedsSetup is true on first launch, until a data folder is chosen (setup.go).
	NeedsSetup          bool   `json:"needs_setup"`
	AppVersion          string `json:"app_version"`
	SafeMode            bool   `json:"safe_mode,omitempty"`
	PluginCrashDetected bool   `json:"plugin_crash_detected,omitempty"`
	DetectedLocale      string `json:"detected_locale,omitempty"`
	EffectiveLocale     string `json:"effective_locale,omitempty"`
	MissingFontHint     string `json:"missing_font_hint,omitempty"`
}

type rebootWatcherEntry struct {
	id     uint64
	cancel context.CancelFunc
}

type App struct {
	ctx                   context.Context
	mu                    sync.Mutex
	configMu              sync.Mutex // serializes config writes and data root changes
	selectionMu           sync.Mutex // keeps a GUI selection in its data root across UAC
	cfg                   *config.Config
	transitions           map[string]string
	stoppingVMs           map[string]int
	pendingChanges        map[string][]PendingChange
	rebootWatchers        map[string]rebootWatcherEntry
	nextWatcherID         uint64
	stopPoll              context.CancelFunc
	guestTools            *guesttools.Server
	guestToolsConfigLocks sync.Map
	packetMu              sync.Mutex
	packetBridges         map[string]*packetbridge.Bridge
	packetBridgesStopped  bool
	vmNetworkLocksMu      sync.Mutex
	vmNetworkLocks        sync.Map
	proxyRelays           map[string]*netproxy.Relay
	vmDeleteEpochs        map[string]uint64
	resolveFolderVolume   func(string) (host.DirectoryVolume, error)
	imeBridge             *host.IMEBridge
	shortcutBridge        *host.ShortcutBridge
	dragDropBridge        *host.DragDropBridge
	trayMgr               *tray.Manager
	allowQuit             bool
	quitMode              string
	migratingData         bool
	vmStarts              sync.WaitGroup
	lastVMs               []reims.VMListItem
	lastVMsAt             time.Time     // when pollVMs last refreshed lastVMs; zero = stale
	pollWake              chan struct{} // wakePoll: run pollVMs now instead of at its next tick
	diskPaths             map[string]cachedDiskPath
	procSamples           map[string]host.ProcessSample
	lastHostCPU           host.HostCPUSample
	activityMu            sync.Mutex
	activities            []ActivityItem
	nextActivityID        uint64
	imageMarketMu         sync.Mutex
	imageCatalogCache     map[string]*imagemarket.CatalogResult
	activeImageDownloads  map[string]string // relPath -> taskID
	recentLogs            []string
	needsSetup            bool
	launch                cli.WindowArgs           // flags this window was started with (window_launch.go)
	trayIcon              []byte                   // embedded PNG passed in from package main
	logCaptures           map[string][]*logCapture // emitLog source → captures (window_launch.go)
	pluginMgr             *plugin.Manager
	pluginMarket          *plugin.MarketClient
	controlServer         *control.Server
	computerUseCloneMu    sync.Mutex
	computerUseOwnedVMs   map[string]map[string]bool
	appWindowGate         sync.Mutex
	mcpHTTPMu             sync.Mutex
	mcpHTTP               *mcp.HTTPServer
	mcpHTTPPort           int
	mcpHTTPToken          string
	mcpHTTPTarget         *mcp.Server
	mcpHTTPErr            string
	driverRouter          *driver.Router
	runtimeKinds          *rt.KindRegistry
	uiHealth              uiHealthState
	themeMode             installguide.Theme
	vmClosePrompts        sync.Map
	displayHost            vmDisplayHost
	displayPlacements      sync.Map
	fullscreenHotkey            host.FullscreenHotkeyService
	fullscreenSyncMu            sync.Mutex
	fullscreenTargets           fullscreenHotkeyTargetCache
	fullscreenShuttingDown      bool
	aspectLock                  host.AspectLockService
	aspectLockSyncMu            sync.Mutex
	aspectLockStarting          map[string]*bool
	nativeAspectLocks           map[string]nativeAspectLock
	aspectLockResolutions       map[string]cachedAspectLockResolution
	aspectLockProcessCreateTime func(uint32) (int64, bool)
	windowIconWatchers          sync.Map
}

// Lifecycle exposes Wails lifecycle callbacks without exporting them as
// frontend-bound methods on *App.
type Lifecycle struct {
	OnStartup              func(context.Context)
	OnBeforeClose          func(context.Context) bool
	OnShutdown             func(context.Context)
	OnSecondInstanceLaunch func(options.SecondInstanceData)
	OnSuspend              func()
	OnResume               func()
}

func New(trayIcon []byte, launch cli.WindowArgs) (*App, Lifecycle) {
	i18n.SetDetailRedactor(reims.RedactText)
	cfg, needsSetup, err := config.Resolve()
	if err != nil {
		cfg = config.Default()
	}
	if cfg != nil && cfg.DataRoot != "" {
		qmp.SetRuntimeTempDir(cfg.TempDir())
	}
	a := &App{
		cfg:            cfg,
		needsSetup:     needsSetup,
		launch:         launch,
		trayIcon:       trayIcon,
		transitions:    make(map[string]string),
		pendingChanges: make(map[string][]PendingChange),
		rebootWatchers: make(map[string]rebootWatcherEntry),
		proxyRelays:    make(map[string]*netproxy.Relay),
		pollWake:       make(chan struct{}, 1),
		diskPaths:      make(map[string]cachedDiskPath),
		procSamples:    make(map[string]host.ProcessSample),
		uiHealth:       uiHealthState{windowHidden: launch.Background},
		displayHost:    vmDisplayHost{displays: host.ConnectedDisplays, move: host.MoveProcessWindowToDisplay},
	}
	a.syncGitHubMirrorLocked()
	return a, Lifecycle{
		OnStartup:              a.startup,
		OnBeforeClose:          a.beforeClose,
		OnShutdown:             a.shutdown,
		OnSecondInstanceLaunch: a.onSecondInstance,
		OnSuspend:              a.onSystemSuspend,
		OnResume:               a.onSystemResume,
	}
}

func (a *App) relocateRegisteredVMs(dataRoot, previousDataRoot string) {
	if strings.TrimSpace(dataRoot) == "" {
		return
	}
	updated, err := reims.RelocateRegisteredVMs(dataRoot, previousDataRoot)
	if err != nil {
		a.emitLog("app", "Relocate VM registry: "+err.Error())
		return
	}
	if updated > 0 {
		a.emitLog("app", fmt.Sprintf("Relocated %d VM registration path(s) to %s", updated, dataRoot))
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	pollCtx, cancel := context.WithCancel(ctx)
	a.stopPoll = cancel
	a.mu.Lock()
	startupRoot := a.cfg.DataRoot
	runtimesDir := a.cfg.RuntimesDir()
	a.mu.Unlock()
	if startupRoot != "" {
		if recErr := rt.RecoverReplacements(runtimesDir); recErr != nil {
			a.emitLog("app", "Recover runtime replacements: "+recErr.Error())
		}
	}
	if strings.TrimSpace(os.Getenv("REIMS_CTL_CONFIG_DIR")) == "" {
		a.relocateRegisteredVMs(startupRoot, "")
	}
	a.bindGuideEvents(ctx)
	a.startTray()
	a.initPlugins()
	a.initShortcutBridge()
	a.initDragDropBridge()
	a.syncFullscreenHotkeyTargets()
	a.syncAspectLockTargets()
	// Without a plugin manager, run the IME bridge and Guest Tools directly.
	// With one, their plugins own them, and a plugin switched off stays off.
	a.mu.Lock()
	pluginsUp := a.pluginMgr != nil
	a.mu.Unlock()
	if !pluginsUp {
		a.startIMEBridge()
		go a.registerExistingGuestTools(pollCtx)
		go a.registerExistingPacketBridges(pollCtx)
	}
	go a.initSavedProxyRelays(pollCtx)
	go a.finishAppUpdate()
	a.startUIHealthWatchdog(pollCtx)
	go a.pollVMs(pollCtx)
	a.afterStartup()
}

func (a *App) startIMEBridge() {
	bridge, err := host.StartIMEBridge(func(target host.IMETarget, text string) {
		go a.injectRemoteText(target.VMName, target.VMDir, text)
	})
	if err != nil {
		a.emitLog("app", "Remote IME hook unavailable: "+err.Error())
		return
	}
	a.mu.Lock()
	a.imeBridge = bridge
	a.mu.Unlock()
}

func (a *App) beforeClose(ctx context.Context) bool {
	a.mu.Lock()
	allow := a.allowQuit
	quitting := a.quitMode != ""
	toTray := a.cfg.ShouldMinimizeToTray()
	hasTray := a.trayMgr != nil
	a.mu.Unlock()
	if allow {
		return false
	}
	if quitting {
		return true
	}
	if toTray && hasTray {
		a.setWindowHidden(true)
		wailsRuntime.WindowHide(ctx)
		return true
	}
	return false
}

func (a *App) shutdown(ctx context.Context) {
	if a.stopPoll != nil {
		a.stopPoll()
	}
	tasks.cancelAll()
	stopAllVMMonitors()
	a.shutdownPlugins()
	a.mu.Lock()
	for name, entry := range a.rebootWatchers {
		entry.cancel()
		delete(a.rebootWatchers, name)
	}
	gt := a.guestTools
	ib := a.imeBridge
	sb := a.shortcutBridge
	db := a.dragDropBridge
	tm := a.trayMgr
	a.imeBridge = nil
	a.shortcutBridge = nil
	a.dragDropBridge = nil
	a.trayMgr = nil
	a.fullscreenShuttingDown = true
	a.mu.Unlock()
	a.fullscreenHotkey.Close()
	a.aspectLock.Close()
	if ib != nil {
		ib.Close()
	}
	if sb != nil {
		sb.Close()
	}
	if db != nil {
		db.Close()
	}
	if tm != nil {
		tm.Close()
	}
	if gt != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gt.Close(shutCtx)
		cancel()
	}
	a.stopAllProxyRelays()
	a.closePacketBridges()
	releaseVMTyping("")
	releaseVMShortcuts("")
}

// pollVMs refreshes the VM list every pollBusy while a VM is starting or
// stopping and every pollSteady otherwise; each tick runs one `reims-ctl list`.
// Start, stop and delete call wakePoll so their result shows up at once.
const (
	pollBusy = 2 * time.Second
	// Exits are caught at once by watchExits and GUI actions call wakePoll, so
	// the steady tick only has to notice VMs started or removed elsewhere (CLI).
	pollSteady = 10 * time.Second
	// polledMaxAge is how old lastVMs may be for polledVMs to reuse it. It sits
	// above pollSteady so a poll that runs a little late still counts.
	polledMaxAge = pollSteady + 3*time.Second
)

func (a *App) pollVMs(ctx context.Context) {
	timer := time.NewTimer(pollBusy)
	defer timer.Stop()
	// Cache static hybrid P-core mask once instead of querying host every tick.
	a.mu.Lock()
	initRoot := a.cfg.DataRoot
	a.mu.Unlock()
	cachedHost := host.Inspect(initRoot)
	var lastSig string
	pinnedPIDs := make(map[int]bool)
	guideCheckedPIDs := make(map[int]bool)
	var lastGuideMgr *installguide.Manager
	exitWatched := make(map[int]bool)

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.pollWake:
		}
		a.mu.Lock()
		next := pollSteady
		if len(a.transitions) > 0 {
			next = pollBusy
		}
		a.mu.Unlock()
		timer.Reset(next)
		vms, err := a.listVMsInternal(ctx)
		if err != nil {
			continue
		}
		a.syncComputerUseOwnership(vms)
		watchExits(ctx, vms, exitWatched, a.wakePoll)
		type pinCandidate struct {
			name string
			dir  string
			pid  int
		}
		var toPin []pinCandidate
		a.mu.Lock()
		loc := a.cfg.Locale
		autoPin := a.cfg.AutoPinPCores
		tm := a.trayMgr
		runningCount := 0
		var b strings.Builder
		var imeTargets []host.IMETarget
		var macShortcutTargets []host.IMETarget
		for _, vm := range vms {
			if isLiveVMState(vm.State) {
				runningCount++
				if vm.PID != nil && *vm.PID > 0 {
					target := host.IMETarget{
						VMName: vm.Name,
						VMDir:  vm.Dir,
						PID:    uint32(*vm.PID),
					}
					imeTargets = append(imeTargets, target)
					// macOS Ctrl->Cmd remapping must never hijack Linux/Windows Ctrl+C/Ctrl+V.
					if !isNonMacOSVM(vm) {
						macShortcutTargets = append(macShortcutTargets, target)
					}
				}
			}
			if tr, ok := a.transitions[vm.Name]; ok {
				if (tr == "starting" && vm.State == "running") ||
					(tr == "stopping" && vm.State == "stopped") ||
					(tr == "suspending" && (vm.State == "suspended" || vm.State == "stopped")) ||
					(tr == "resuming" && vm.State == "running") {
					delete(a.transitions, vm.Name)
					if vm.State == "stopped" {
						delete(a.pendingChanges, vm.Name)
					}
				}
			}
			if vm.State == "running" && vm.PID != nil && *vm.PID > 0 && !pinnedPIDs[*vm.PID] {
				pinnedPIDs[*vm.PID] = true
				toPin = append(toPin, pinCandidate{name: vm.Name, dir: vm.Dir, pid: *vm.PID})
			}
			fmt.Fprintf(&b, "%s:%s:%s;", vm.Name, vm.State, a.transitions[vm.Name])
		}
		sig := b.String()
		ib := a.imeBridge
		liveVMs := make(map[string]struct{}, len(vms))
		for _, vm := range vms {
			liveVMs[vm.Name] = struct{}{}
		}
		removedVMs := make(map[string]struct{})
		stoppedVMs := make(map[string]struct{})
		vmStates := make(map[string]string, len(vms))
		for _, vm := range vms {
			vmStates[vm.Name] = vm.State
		}
		for _, vm := range a.lastVMs {
			if _, ok := liveVMs[vm.Name]; !ok {
				removedVMs[vm.Name] = struct{}{}
			} else if isLiveVMState(vm.State) && !isLiveVMState(vmStates[vm.Name]) {
				if tr := a.transitions[vm.Name]; tr != "starting" && tr != "resuming" {
					stoppedVMs[vm.Name] = struct{}{}
				}
			}
		}
		for name := range a.rebootWatchers {
			if _, ok := liveVMs[name]; !ok {
				removedVMs[name] = struct{}{}
			}
		}
		for name := range a.diskPaths {
			if _, ok := liveVMs[name]; !ok {
				removedVMs[name] = struct{}{}
			}
		}
		for name := range a.procSamples {
			if _, ok := liveVMs[name]; !ok {
				removedVMs[name] = struct{}{}
			}
		}
		maps.DeleteFunc(a.diskPaths, func(name string, _ cachedDiskPath) bool {
			_, ok := liveVMs[name]
			return !ok
		})
		maps.DeleteFunc(a.procSamples, func(name string, _ host.ProcessSample) bool {
			_, ok := liveVMs[name]
			return !ok
		})
		gt := a.guestTools
		sampledAt := time.Now()
		a.lastVMs = append([]reims.VMListItem(nil), vms...)
		a.lastVMsAt = sampledAt
		a.mu.Unlock()
		a.observeNativeAspectLocks(vms, sampledAt)
		prunePinnedPIDs(pinnedPIDs, vms)
		prunePinnedPIDs(guideCheckedPIDs, vms)
		guideMgr := a.getInstallGuideManager()
		if guideMgr != lastGuideMgr {
			clear(guideCheckedPIDs)
			lastGuideMgr = guideMgr
		}
		runningPIDs := make(map[int]bool, len(vms))
		for _, vm := range vms {
			if isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
				runningPIDs[*vm.PID] = true
			}
		}
		guidesChanged := false
		if guideMgr != nil {
			guidesChanged = guideMgr.CancelStopped(runningPIDs)
		}
		for name := range stoppedVMs {
			a.stopPacketBridge(name)
			if gt != nil {
				gt.StopManagementNetwork(name)
			}
		}
		for name := range removedVMs {
			a.mu.Lock()
			delete(a.transitions, name)
			delete(a.pendingChanges, name)
			a.mu.Unlock()
			stopVMMonitor(name)
			a.cancelRebootWatcher(name)
			a.stopPacketBridge(name)
			releaseVMTyping(name)
			releaseVMShortcuts(name)
			releaseVMThumbnail(name)
			if gt != nil {
				gt.UnregisterVM(name)
			}
		}
		if ib != nil {
			ib.SetTargets(imeTargets)
		}
		a.syncInputTargets(imeTargets)
		a.syncShortcutTargets(macShortcutTargets)
		a.syncDragDropTargets(imeTargets)
		a.syncFullscreenHotkeyTargets()
		a.syncAspectLockTargets()
		a.applyRunningVMWindowIcons(ctx, vms)
		if tm != nil {
			effLoc := i18n.EffectiveLocale(loc)
			if runningCount >= 1 {
				tm.UpdateTooltip(i18n.M(effLoc, "tray.running", i18n.Vars{"count": runningCount}))
			} else {
				tm.UpdateTooltip("Lemon-UNR")
			}
		}
		shownDetails := make(map[string]reims.VMDetail, len(toPin))
		reimsClient, _ := a.client()
		for _, cand := range toPin {
			det, err := a.GetVMDetail(cand.name)
			if err != nil {
				// Retry boot discovery if the runtime was still starting.
				delete(pinnedPIDs, cand.pid)
				continue
			}
			vmDir := cand.dir
			if vmDir == "" {
				vmDir = det.Directory
			}
			if det.Directory == "" {
				det.Directory = vmDir
			}
			shownDetails[cand.name] = det
			vcpuThreads := a.queryLiveVCPUThreads(ctx, cand.name, vmDir, det.DriverData)
			if _, line, _ := vmstart.ApplyVMAffinityWithThreads(loc, cachedHost, vmDir, autoPin, cand.pid, det.CPUs, vcpuThreads, false); line != "" {
				a.emitLog(cand.name, line)
			}
		}
		if guideMgr != nil && reimsClient != nil {
			for _, vm := range vms {
				if vm.State != "running" || vm.PID == nil || *vm.PID <= 0 {
					continue
				}
				if vm.DriverID != "" && vm.DriverID != driver.BuiltinReimsMacOSDriverID {
					continue
				}
				pid := *vm.PID
				if guideCheckedPIDs[pid] {
					continue
				}
				det, ok := shownDetails[vm.Name]
				if !ok {
					d, err := reimsClient.Show(ctx, vm.Name)
					if err != nil {
						continue
					}
					if d.Directory == "" {
						d.Directory = vm.Dir
					}
					det = d
				}
				guideCheckedPIDs[pid] = true
				if a.maybeStartInstallGuide(ctx, guideMgr, vm.Name, pid, det, loc) {
					guidesChanged = true
				}
			}
		}
		if sig != lastSig || guidesChanged {
			lastSig = sig
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
	}
}

func (a *App) client() (*reims.Client, error) {
	cfg := a.runtimeConfig()
	active, err := rt.ResolveActive(&cfg)
	if err != nil {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Locale, "err.runtime_not_installed"))
	}
	return reims.NewClient(&cfg, *active), nil
}

func (a *App) listVMsInternal(ctx context.Context) ([]reims.VMListItem, error) {
	var merged []reims.VMListItem
	var reimsErr error
	if c, err := a.client(); err == nil {
		if vms, lerr := c.List(ctx); lerr == nil {
			enrichVMListStates(vms)
			for i := range vms {
				if vms[i].DriverID == "" {
					vms[i].DriverID = driver.BuiltinReimsMacOSDriverID
					vms[i].DriverName = "macOS (Lemon vGPU)"
					vms[i].OSKind = "macos"
					vms[i].Capabilities = driver.ReimsMacOSCapabilities
				}
			}
			merged = append(merged, vms...)
		} else {
			reimsErr = lerr
		}
	} else {
		reimsErr = err
	}

	otherVMs := a.listNonMacOSVMs(ctx)
	if len(otherVMs) > 0 {
		seen := make(map[string]bool, len(merged))
		for _, vm := range merged {
			seen[strings.ToLower(vm.Name)] = true
		}
		for _, vm := range otherVMs {
			if !seen[strings.ToLower(vm.Name)] {
				seen[strings.ToLower(vm.Name)] = true
				merged = append(merged, vm)
			}
		}
	}
	if len(merged) == 0 && reimsErr != nil && a.driverRouterRef() == nil {
		return nil, reimsErr
	}
	return merged, nil
}

// qemuImage is the executable reims-ctl reports as a running VM's PID.
const qemuImage = "qemu-system-x86_64.exe"

// watchExits waits on every running VM's QEMU process not yet watched and
// calls onExit the moment one exits, so a VM that stops by itself (macOS shut
// down, QEMU quit or crashed) shows as stopped at once instead of at the next
// steady poll. watched holds the PIDs being waited on; PIDs no longer running
// are dropped so a reused PID is watched again.
func watchExits(ctx context.Context, vms []reims.VMListItem, watched map[int]bool, onExit func()) {
	running := make(map[int]bool, len(vms))
	for _, vm := range vms {
		if !isLiveVMState(vm.State) || vm.PID == nil || *vm.PID <= 0 {
			continue
		}
		pid := *vm.PID
		running[pid] = true
		if watched[pid] {
			continue
		}
		watched[pid] = true
		go func() {
			if err := host.WaitProcessExit(ctx, uint32(pid), qemuImage); err == nil {
				onExit()
			}
		}()
	}
	for pid := range watched {
		if !running[pid] {
			delete(watched, pid)
		}
	}
}

func prunePinnedPIDs(pinned map[int]bool, vms []reims.VMListItem) {
	running := make(map[int]struct{}, len(vms))
	for _, vm := range vms {
		if isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
			running[*vm.PID] = struct{}{}
		}
	}
	for pid := range pinned {
		if _, ok := running[pid]; !ok {
			delete(pinned, pid)
		}
	}
}

// polledVMs returns the list pollVMs saw last if it is at most polledMaxAge
// old, so per-VM samplers (stats, thumbnails, heartbeats) don't each spawn
// their own `reims-ctl list`. A stale or missing poll falls back to one.
func (a *App) polledVMs(ctx context.Context) ([]reims.VMListItem, error) {
	a.mu.Lock()
	if !a.lastVMsAt.IsZero() && time.Since(a.lastVMsAt) <= polledMaxAge {
		vms := append([]reims.VMListItem(nil), a.lastVMs...)
		a.mu.Unlock()
		return vms, nil
	}
	a.mu.Unlock()
	return a.listVMsInternal(ctx)
}

// polledVM looks name up in polledVMs.
func (a *App) polledVM(name string) (reims.VMListItem, bool) {
	vms, err := a.polledVMs(context.Background())
	if err != nil {
		return reims.VMListItem{}, false
	}
	for _, vm := range vms {
		if vm.Name == name {
			return vm, true
		}
	}
	return reims.VMListItem{}, false
}

// wakePoll marks the polled list stale and runs pollVMs now. Call it after
// anything that changes which VMs exist or run.
func (a *App) wakePoll() {
	a.mu.Lock()
	a.lastVMsAt = time.Time{}
	a.mu.Unlock()
	select {
	case a.pollWake <- struct{}{}:
	default:
	}
}

// cachedDiskPath is one VM's disk path from `reims-ctl show`, kept for
// diskPathTTL so GetVMStats doesn't run `show` every few seconds.
type cachedDiskPath struct {
	path string
	at   time.Time
}

const diskPathTTL = time.Minute

// vmDiskPath resolves name's disk image path, reusing a recent answer. The
// path only changes through `reims-ctl set`, so at worst the disk-usage
// figure follows such a change a minute late.
func (a *App) vmDiskPath(ctx context.Context, c *reims.Client, name string) string {
	a.mu.Lock()
	cur, ok := a.diskPaths[name]
	a.mu.Unlock()
	if ok && time.Since(cur.at) < diskPathTTL {
		return cur.path
	}
	d, err := c.Show(ctx, name)
	if err != nil {
		return ""
	}
	path := resolveVMDiskPath(d)
	a.mu.Lock()
	a.diskPaths[name] = cachedDiskPath{path: path, at: time.Now()}
	a.mu.Unlock()
	return path
}

func (a *App) emitLog(source, line string) {
	redacted := reims.RedactLogLine(line)
	ts := time.Now().Format("15:04:05")
	a.mu.Lock()
	a.recentLogs = append(a.recentLogs, fmt.Sprintf("%s [%s] %s", ts, source, redacted))
	if len(a.recentLogs) > 1000 {
		a.recentLogs = a.recentLogs[len(a.recentLogs)-1000:]
	}
	for _, c := range a.logCaptures[source] {
		c.add(redacted)
	}
	a.mu.Unlock()
	if source == "mcp" && strings.TrimSpace(redacted) != "" {
		level := "info"
		if strings.Contains(strings.ToLower(redacted), "error") || strings.Contains(strings.ToLower(redacted), "failed") {
			level = "error"
		}
		a.recordActivity("mcp", level, "mcp", "mcp.event", redacted)
	}
	if a.ctx == nil {
		return
	}
	wailsRuntime.EventsEmit(a.ctx, "reims:log", map[string]string{
		"ts":     ts,
		"source": source,
		"line":   redacted,
	})
}

func (a *App) GetState() AppState {
	a.noteUIAlive()
	cfgCopy := a.runtimeConfig()
	a.mu.Lock()
	effShortcuts := cfgCopy.EffectiveShortcutRemap()
	cfgCopy.ShortcutRemap = &effShortcuts
	trCopy := make(map[string]string, len(a.transitions))
	for k, v := range a.transitions {
		trCopy[k] = v
	}
	pcCopy := make(map[string][]PendingChange, len(a.pendingChanges))
	for k, v := range a.pendingChanges {
		pcCopy[k] = append([]PendingChange(nil), v...)
	}
	needsSetup := a.needsSetup
	a.mu.Unlock()

	rep := host.Inspect(cfgCopy.DataRoot)
	if needsSetup {
		rep.PendingHypervisorBoot = host.ReadPendingHypervisorBoot("", rep.WHPX)
	}
	runtimes, _ := rt.List(&cfgCopy)
	active, _ := rt.ResolveActive(&cfgCopy)
	activeMap := a.activeRuntimesMap(&cfgCopy)
	// The poller's list (≤ polledMaxAge old, and invalidated by wakePoll after
	// start/stop/delete) instead of another `reims-ctl list` per refresh.
	vms, _ := a.polledVMs(context.Background())

	var activePatches []string
	if active != nil {
		for _, p := range active.Manifest.Patches {
			activePatches = append(activePatches, p.Name)
		}
	}
	opts := host.EvaluateOptimizations(rep, activePatches)

	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	safeMode := a.launch.SafeMode
	crashDetected := false
	if mgr != nil {
		safeMode = mgr.SafeMode()
		crashDetected = mgr.CrashDetected()
	}

	guideMgr := a.getInstallGuideManager()
	installGuideEnabled := guideMgr != nil
	var activeGuides []string
	if guideMgr != nil {
		activeGuides = guideMgr.ActiveNames()
	}

	a.mu.Lock()
	quitMode := a.quitMode
	a.mu.Unlock()
	return AppState{
		QuitMode:            quitMode,
		Config:              &cfgCopy,
		Host:                rep,
		Optimizations:       opts,
		Runtimes:                runtimes,
		ActiveRuntime:           active,
		ActiveRuntimes:          activeMap,
		RuntimeCaptureSupported: !needsSetup && active != nil && runtimeAllowsCapture(*active),
		CanSuspend:              active != nil && active.Manifest.HasCapability("vm-suspend"),
		CurrentAgentVersion:     guesttools.CurrentAgentVersion,
		VMs:                 vms,
		Transitions:         trCopy,
		PendingChanges:      pcCopy,
		ActiveGuides:        activeGuides,
		InstallGuideEnabled: installGuideEnabled,
		NeedsSetup:          needsSetup,
		AppVersion:          version.Version,
		SafeMode:            safeMode,
		PluginCrashDetected: crashDetected,
		DetectedLocale:      string(i18n.DetectOSLocaleTag()),
		EffectiveLocale:     string(i18n.EffectiveLocale(cfgCopy.Locale)),
		MissingFontHint:     host.CheckMissingLocaleFontsForUI(string(i18n.EffectiveLocale(cfgCopy.Locale)), i18n.EffectiveLocale(cfgCopy.Locale)),
	}
}

func (a *App) GetVMDetail(name string) (reims.VMDetail, error) {
	return a.getVMDetail(name, a.vmDeleteEpoch(name))
}

func (a *App) getVMDetail(name string, epoch uint64) (reims.VMDetail, error) {
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		d := vmInfoToDetail(drv, info)
		if slices.Contains(d.Capabilities, driver.CapGuestTools) {
			a.populateGuestToolsDetail(&d, epoch)
		}
		return d, nil
	}
	c, err := a.client()
	if err != nil {
		return reims.VMDetail{}, err
	}
	d, err := c.Show(context.Background(), name)
	if err != nil {
		return d, err
	}
	if d.DriverID == "" {
		d.DriverID = driver.BuiltinReimsMacOSDriverID
		d.DriverName = "macOS (Lemon vGPU)"
		d.OSKind = "macos"
		d.Capabilities = driver.ReimsMacOSCapabilities
	}
	a.populateVMDetail(&d, epoch)
	return d, nil
}

func (a *App) populateVMDetail(d *reims.VMDetail, epoch uint64) {
	d.RecoveryMode = isRecoveryModeActive(*d)
	a.populateGuestToolsDetail(d, epoch)
	a.populateGuestLangDetail(d)
	a.populatePauseDetail(d)
	a.populateSuspendDetail(d)
	populateNestedVirtDetail(d)
	a.populateMacOSDisplaySettings(d, 0, time.Now())
}

func populateNestedVirtDetail(d *reims.VMDetail) {
	cfg, err := vmstart.ReadVMNestedVirt(d.Directory)
	d.NestedVirtInvalid = err != nil
	d.NestedVirt = cfg.Enabled
}

func (a *App) setPreference(edit func(*config.Config)) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.Lock()
	cfg := *a.cfg
	setup := a.needsSetup
	a.mu.Unlock()
	edit(&cfg)
	if !setup {
		if err := rt.SavePreferences(&cfg); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.cfg = &cfg
	a.mu.Unlock()
	return nil
}

// Runtime policy may wait for UAC. Publish only its two fields over the
// current settings once the disk transaction has finished.
func (a *App) updateSelection(persist func(*config.Config) error) error {
	a.selectionMu.Lock()
	defer a.selectionMu.Unlock()
	a.mu.Lock()
	if a.needsSetup {
		a.mu.Unlock()
		return errors.New("choose a data folder first")
	}
	cfg := *a.cfg
	a.mu.Unlock()
	if err := persist(&cfg); err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.Lock()
	latest := *a.cfg
	latest.ActiveRuntime, latest.QEMUASLR = cfg.ActiveRuntime, cfg.QEMUASLR
	latest.ActiveRuntimes = maps.Clone(cfg.ActiveRuntimes)
	a.cfg = &latest
	a.mu.Unlock()
	return nil
}

// runtimeConfig includes the last selection made by either the GUI or CLI.
func (a *App) runtimeConfig() config.Config {
	a.mu.Lock()
	if a.cfg == nil {
		a.mu.Unlock()
		return config.Config{}
	}
	cfg := *a.cfg
	usable := !a.needsSetup && cfg.DataRoot != ""
	a.mu.Unlock()
	if usable {
		if err := rt.RefreshSelection(&cfg); err != nil {
			a.emitLog("runtime", "Read runtime selection: "+err.Error())
		}
	}
	return cfg
}

func (a *App) SetLocale(raw string) error {
	if err := a.setPreference(func(cfg *config.Config) { cfg.Locale = i18n.ParsePreference(raw) }); err != nil {
		return err
	}
	a.mu.Lock()
	eff := i18n.EffectiveLocale(a.cfg.Locale)
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr != nil {
		mgr.NotifyLocaleChanged(eff)
	}
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

func (a *App) SetAutoPinPCores(enabled bool) error {
	return a.setPreference(func(cfg *config.Config) { cfg.AutoPinPCores = enabled })
}

func (a *App) SetMinimizeToTray(enabled bool) error {
	return a.setPreference(func(cfg *config.Config) { cfg.MinimizeToTray = &enabled })
}

func (a *App) SetSyncHostMemorySMBIOS(enabled bool) error {
	return a.setPreference(func(cfg *config.Config) { cfg.SyncHostMemorySMBIOS = enabled })
}

// ShowMainWindow restores and focuses the Wails window from the system tray.
func (a *App) ShowMainWindow() {
	if a.ctx == nil {
		return
	}
	a.setWindowHidden(false)
	wailsRuntime.WindowUnminimise(a.ctx)
	wailsRuntime.WindowShow(a.ctx)
	a.scheduleUIHealthProbe("window restore", 1500*time.Millisecond)
}

// RequestClose handles the custom titlebar close button: hides to system tray
// when MinimizeToTray is enabled, or quits the application otherwise.
func (a *App) RequestClose() {
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx) // beforeClose applies the window-close preference.
	}
}

func (a *App) startTray() {
	mgr, err := tray.Start(a.trayIcon, "Lemon-UNR", tray.Callbacks{
		OnShow: func() {
			a.ShowMainWindow()
		},
		OnNewVM: func() {
			a.ShowMainWindow()
			if a.ctx != nil {
				wailsRuntime.EventsEmit(a.ctx, "reims:tray-new-vm")
			}
		},
		OnVMAction: a.trayVMAction,
		OnQuit:     a.QuitApp,
		GetSnapshot: func() tray.Snapshot {
			cfgCopy := a.runtimeConfig()
			a.mu.Lock()
			loc := cfgCopy.Locale
			cached := append([]reims.VMListItem(nil), a.lastVMs...)
			transitions := make(map[string]string, len(a.transitions))
			for k, v := range a.transitions {
				transitions[k] = v
			}
			a.mu.Unlock()
			canSuspend := false
			if active, err := rt.ResolveActive(&cfgCopy); err == nil && active != nil {
				canSuspend = active.Manifest.HasCapability("vm-suspend")
			}
			if len(cached) == 0 {
				if vms, err := a.listVMsInternal(context.Background()); err == nil {
					cached = vms
				}
			}
			items := make([]tray.VMItem, 0, len(cached))
			for _, vm := range cached {
				state := vm.State
				if t := transitions[vm.Name]; t != "" {
					state = t
				}
				// The display name is the VM's note, read straight from its
				// folder (no reims-ctl call while the menu is opening).
				label := ""
				if vm.Dir != "" {
					if b, err := os.ReadFile(filepath.Join(vm.Dir, vmNoteFileName)); err == nil {
						label = sanitizeVMNote(string(b))
					}
				}
				items = append(items, tray.VMItem{Name: vm.Name, Label: label, State: state})
			}
			effLoc := i18n.EffectiveLocale(loc)
			return tray.Snapshot{
				Locale:     effLoc,
				LocaleZh:   effLoc == i18n.ZhCN,
				CanSuspend: canSuspend,
				VMs:        items,
			}
		},
	})
	if err != nil {
		a.emitLog("app", "Warning: system tray unavailable: "+err.Error())
		return
	}
	a.mu.Lock()
	a.trayMgr = mgr
	a.mu.Unlock()
}

// trayVMAction runs a command picked from the tray menu. The main window may
// be hidden, so failures (and a copied screenshot, which has no other visible
// result) are reported as a Windows notification from the tray icon.
func (a *App) trayVMAction(name string, act tray.Action) {
	a.mu.Lock()
	rawLoc := a.cfg.Locale
	tm := a.trayMgr
	a.mu.Unlock()
	loc := i18n.EffectiveLocale(rawLoc)
	vars := i18n.Vars{"name": name}
	var err error
	var failTitle string
	switch act {
	case tray.ActStart:
		err, failTitle = a.StartVM(name), i18n.M(loc, "tray.notify.start_fail", vars)
	case tray.ActPause:
		err, failTitle = a.PauseVM(name), i18n.M(loc, "tray.notify.pause_fail", vars)
	case tray.ActUnpause:
		err, failTitle = a.UnpauseVM(name), i18n.M(loc, "tray.notify.unpause_fail", vars)
	case tray.ActSuspend:
		err, failTitle = a.SuspendVM(name), i18n.M(loc, "tray.notify.suspend_fail", vars)
	case tray.ActResume:
		err, failTitle = a.ResumeVM(name), i18n.M(loc, "tray.notify.resume_fail", vars)
	case tray.ActDiscardSuspend:
		a.ShowMainWindow()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:tray-discard-suspend", name)
		}
	case tray.ActStop:
		err, failTitle = a.StopVM(name, false), i18n.M(loc, "tray.notify.stop_fail", vars)
	case tray.ActForceStop:
		err, failTitle = a.StopVM(name, true), i18n.M(loc, "tray.notify.force_stop_fail", vars)
	case tray.ActRestart:
		err, failTitle = a.RestartVM(name), i18n.M(loc, "tray.notify.restart_fail", vars)
	case tray.ActShowWindow:
		err, failTitle = a.FocusVMWindow(name), i18n.M(loc, "tray.notify.focus_fail", vars)
	case tray.ActToggleFullscreen:
		_, err = a.ToggleVMFullscreen(name)
		failTitle = i18n.M(loc, "tray.notify.fullscreen_fail", vars)
	case tray.ActScreenshot:
		if err = a.CopyVMScreenshot(name); err == nil && tm != nil {
			tm.Notify(i18n.T(loc, "tray.notify.screenshot_ok"), name, false)
		}
		failTitle = i18n.M(loc, "tray.notify.screenshot_fail", vars)
	case tray.ActSharedFolder:
		err, failTitle = a.OpenSharedFolder(name), i18n.T(loc, "tray.notify.shared_fail")
	case tray.ActOpenInApp:
		a.ShowMainWindow()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:tray-select-vm", name)
		}
	}
	if err != nil {
		a.emitLog(name, failTitle+": "+err.Error())
		if tm != nil {
			tm.Notify(failTitle, err.Error(), true)
		}
	}
}

func (a *App) resetDataRootCaches() {
	a.mu.Lock()
	a.lastVMs = nil
	a.lastVMsAt = time.Time{}
	a.diskPaths = make(map[string]cachedDiskPath)
	a.procSamples = make(map[string]host.ProcessSample)
	a.mu.Unlock()
}

func (a *App) SetDataRoot(dir string) error {
	return a.setDataRoot(dir, host.SyncQEMUASLR)
}

func (a *App) checkDataRootSwitch(loc i18n.Locale) error {
	a.mu.Lock()
	for _, v := range a.lastVMs {
		if isLiveVMState(v.State) || v.State == "starting" || v.State == "stopping" || v.State == "suspending" || v.State == "resuming" {
			a.mu.Unlock()
			return i18n.NewCodedError(loc, "E_DATAROOT_BUSY_VMS", "err.dataroot.busy_vms", nil, nil)
		}
	}
	for _, tr := range a.transitions {
		if tr != "" {
			a.mu.Unlock()
			return i18n.NewCodedError(loc, "E_DATAROOT_BUSY_VMS", "err.dataroot.busy_vms", nil, nil)
		}
	}
	a.mu.Unlock()

	for _, t := range tasks.list() {
		if t.Status == TaskRunning {
			return i18n.NewCodedError(loc, "E_DATAROOT_BUSY_TASKS", "err.dataroot.busy_tasks", nil, nil)
		}
	}
	return nil
}

func (a *App) setDataRoot(dir string, syncPolicy func(context.Context, string, string) error) (err error) {
	a.selectionMu.Lock()
	defer a.selectionMu.Unlock()
	a.mu.Lock()
	prev := *a.cfg
	setup := a.needsSetup
	a.mu.Unlock()
	loc := i18n.EffectiveLocale(prev.Locale)
	if err := a.requireWritableDataRoot(); err != nil && !setup {
		return err
	}
	if err := a.checkDataRootSwitch(loc); err != nil {
		return err
	}

	dir = strings.TrimSpace(dir)
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	if err := validateDataRoot(dir, loc); err != nil {
		return err
	}

	target := config.Config{DataRoot: dir}
	if err := target.EnsureDirs(); err != nil {
		return err
	}
	if err := writable(dir); err != nil {
		return err
	}
	ctx := a.baseCtx()
	changed := !sameDataFolder(prev.DataRoot, dir)
	source := ""
	if changed && !setup {
		if _, err := os.Stat(prev.DataRoot); err == nil {
			source = prev.RuntimesDir()
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	release, err := lockDataRootSelections(ctx, source, target.RuntimesDir())
	if err != nil {
		return err
	}
	defer release()
	if changed && !setup {
		if err := rt.RefreshSelection(&prev); err != nil {
			// A damaged source config must still allow switching to a healthy folder.
			a.emitLog("runtime", "Read previous runtime selection: "+err.Error())
		}
	}
	cfgPath := filepath.Join(dir, config.ConfigFileName)
	nextCfg, err := config.LoadExisting(cfgPath)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh {
		nextCfg = config.Default()
		nextCfg.Locale = prev.Locale
		nextCfg.QEMUASLR = prev.QEMUASLR
	} else if err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	nextCfg.DataRoot = dir
	if changed && !setup {
		restore, policyErr := a.moveDataRootASLR(ctx, &prev, nextCfg, fresh, syncPolicy)
		if policyErr != nil {
			return policyErr
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, restore())
			}
		}()
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	if err := a.checkDataRootSwitch(loc); err != nil {
		return err
	}
	if fresh {
		// Keep preference edits made while Windows was asking for consent.
		a.mu.Lock()
		cur := *a.cfg
		curHostDNS := a.hostDNSConfigLocked()
		a.mu.Unlock()
		nextCfg.Locale = cur.Locale
		nextCfg.AutoPinPCores = cur.AutoPinPCores
		nextCfg.RuntimeChannel = cur.RuntimeChannel
		nextCfg.AppUpdateChannel = cur.AppUpdateChannel
		nextCfg.MinimizeToTray = cur.MinimizeToTray
		nextCfg.SyncHostMemorySMBIOS = cur.SyncHostMemorySMBIOS
		nextCfg.HostDNSMode, nextCfg.HostDNSDoHURL = curHostDNS.Mode, curHostDNS.DoHURL
		if cur.ShortcutRemap != nil {
			cp := config.CloneShortcutRemapConfig(*cur.ShortcutRemap)
			nextCfg.ShortcutRemap = &cp
		}
		nextCfg.FullscreenHotkeyEnabled = cur.FullscreenHotkeyEnabled
		nextCfg.FullscreenHotkey = cur.FullscreenHotkey
		nextCfg.EnableHypervisorSwitch = cur.EnableHypervisorSwitch
		nextCfg.GitHubMirrorEnabled = cur.GitHubMirrorEnabled
		nextCfg.GitHubMirrorURL = cur.GitHubMirrorURL
	} else {
		// Preserve independent preference saves in the destination during UAC.
		nextCfg, err = config.LoadExisting(cfgPath)
		if err != nil {
			return err
		}
		nextCfg.DataRoot = dir
	}
	if err := rt.SavePreferences(nextCfg); err != nil {
		return err
	}
	if err := config.SaveLocation(dir); err != nil {
		return err
	}

	a.mu.Lock()
	a.cfg = nextCfg
	a.syncGitHubMirrorLocked()
	if a.guestTools != nil {
		a.guestTools.SetHostDNSConfig(a.hostDNSConfigLocked())
	}
	a.mu.Unlock()
	if nextCfg != nil && nextCfg.DataRoot != "" {
		qmp.SetRuntimeTempDir(nextCfg.TempDir())
	}
	a.syncClipboardStagingDir()

	if changed {
		a.relocateRegisteredVMs(dir, prev.DataRoot)
		a.mu.Lock()
		a.nativeAspectLocks = nil
		a.aspectLockResolutions = nil
		a.mu.Unlock()
		a.resetDataRootCaches()
	}
	a.syncFullscreenHotkeyTargets()
	a.syncAspectLockTargets()
	if changed {
		a.reloadPlugins()
		a.wakePoll()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
	}
	return nil
}

func (a *App) PickDirectory(title string) (string, error) {
	return wailsRuntime.OpenDirectoryDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: title,
	})
}

func (a *App) PickFile(title, pattern string) (string, error) {
	opts := wailsRuntime.OpenDialogOptions{Title: title}
	if pattern != "" {
		opts.Filters = []wailsRuntime.FileFilter{{DisplayName: pattern, Pattern: pattern}}
	}
	return wailsRuntime.OpenFileDialog(a.ctx, opts)
}

// OpenProcessorScheduling opens Windows' Performance Options as administrator
// (one UAC prompt) for the processor scheduling choice. Declining the prompt
// is not an error.
func (a *App) OpenProcessorScheduling() error {
	a.emitLog("host", "Requesting Windows UAC to open Performance Options (processor scheduling)...")
	err := host.OpenPerformanceOptionsElevated()
	if errors.Is(err, host.ErrElevationDeclined) {
		a.emitLog("host", "UAC prompt declined; Performance Options not opened")
		return nil
	}
	return err
}

func (a *App) InstallRuntimeArchive(archivePath string) (*rt.Installed, error) {
	a.mu.Lock()
	if a.needsSetup {
		a.mu.Unlock()
		return nil, errors.New("choose a data folder first")
	}
	cfg := *a.cfg
	loc := i18n.EffectiveLocale(cfg.Locale)
	a.mu.Unlock()
	a.emitLog("runtime", "Installing portable runtime: "+archivePath)
	inst, err := rt.InstallFromArchive(&cfg, archivePath)
	if err != nil {
		a.emitLog("runtime", "Install failed: "+err.Error())
		if errors.Is(err, rt.ErrRuntimeInUse) {
			return nil, i18n.NewCodedError(loc, "E_RUNTIME_IN_USE", "runtime.install_in_use", nil, err)
		}
		return nil, err
	}
	if err := a.activateInstalledRuntimeForKind(&cfg, inst.Kind, inst.Commit); err != nil {
		inst.Active = false
		a.emitLog("runtime", err.Error())
		return inst, err
	}
	a.emitLog("runtime", fmt.Sprintf("Runtime %s/%s installed & activated -> %s", inst.Kind, inst.Commit, inst.Dir))
	return inst, nil
}

func (a *App) UseRuntime(commit string) error {
	return a.activateRuntimeForKind("", "", commit)
}

func (a *App) UseRuntimeForKind(kind, commit string) error {
	return a.activateRuntimeForKind("", kind, commit)
}

func (a *App) activateInstalledRuntime(cfg *config.Config, commit string) error {
	return a.activateInstalledRuntimeForKind(cfg, rt.DefaultKind, commit)
}

func (a *App) activateInstalledRuntimeForKind(cfg *config.Config, kind, commit string) error {
	if err := a.activateRuntimeForKind(cfg.DataRoot, kind, commit); err != nil {
		return i18n.NewCodedError(i18n.EffectiveLocale(cfg.Locale), "E_RUNTIME_ACTIVATION",
			"runtime.installed_not_activated", i18n.Vars{"commit": commit}, err)
	}
	return nil
}

func (a *App) activateRuntime(dataRoot, commit string) error {
	return a.activateRuntimeForKind(dataRoot, "", commit)
}

func (a *App) activateRuntimeForKind(dataRoot, kind, commit string) error {
	return a.updateSelection(func(cfg *config.Config) error {
		if dataRoot != "" && cfg.DataRoot != dataRoot {
			return errors.New("data folder changed during runtime install")
		}
		if strings.TrimSpace(kind) != "" {
			return rt.ActivateForKind(a.baseCtx(), cfg, kind, commit, a.warnRuntime)
		}
		return rt.Activate(a.baseCtx(), cfg, commit, a.warnRuntime)
	})
}

func (a *App) warnRuntime(warning error) {
	message := warning.Error()
	a.emitLog("runtime", message)
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:runtime-warning", message)
	}
}

func (a *App) SetQEMUASLR(enabled bool) error {
	return a.updateSelection(func(cfg *config.Config) error {
		return rt.SetQEMUASLR(a.baseCtx(), cfg, enabled)
	})
}

func (a *App) RemoveRuntime(commit string) error {
	return a.RemoveRuntimeForKind("", commit)
}

func (a *App) RemoveRuntimeForKind(kind, commit string) error {
	a.mu.Lock()
	if a.needsSetup {
		a.mu.Unlock()
		return errors.New("choose a data folder first")
	}
	cfg := *a.cfg
	loc := i18n.EffectiveLocale(cfg.Locale)
	ctx := a.ctx
	a.mu.Unlock()

	inst, err := rt.RemoveForKind(&cfg, kind, commit)
	if err != nil {
		switch {
		case errors.Is(err, rt.ErrNotFound):
			return errors.New(i18n.T(loc, "runtime.not_found", commit))
		case errors.Is(err, rt.ErrRemoveActive):
			return errors.New(i18n.T(loc, "runtime.remove_active", commit))
		case errors.Is(err, rt.ErrRuntimeInUse):
			return errors.New(i18n.T(loc, "runtime.remove_in_use", commit))
		default:
			return err
		}
	}
	a.emitLog("runtime", fmt.Sprintf("Removed runtime %s (%s)", inst.Commit, inst.Dir))
	if ctx != nil {
		wailsRuntime.EventsEmit(ctx, "reims:state-changed", true)
	}
	return nil
}

func (a *App) ValidateCreate(opts reims.CreateOpts) []reims.ValidationIssue {
	a.mu.Lock()
	root := a.cfg.DataRoot
	xdgDataDir := ""
	if strings.TrimSpace(root) != "" {
		xdgDataDir = a.cfg.XDGDataDir()
	}
	loc := i18n.EffectiveLocale(a.cfg.Locale)
	a.mu.Unlock()
	issues := reims.ValidateCreateLocalized(opts, host.Inspect(root), loc)
	// reims-ctl refuses a name already registered; say so before the create runs.
	var registered []reims.VMListItem
	if vms, err := a.listVMsInternal(context.Background()); err == nil {
		registered = vms
		for _, vm := range vms {
			if strings.EqualFold(vm.Name, strings.TrimSpace(opts.Name)) {
				issues = append(issues, reims.ValidationIssue{Field: "name", Code: "name_taken", Message: i18n.T(loc, "validate.name_taken", vm.Name)})
				break
			}
		}
	}
	if issue := reims.ValidateCreateTargetDir(xdgDataDir, opts, registered, loc); issue != nil {
		issues = append(issues, *issue)
	}
	netEnabled := (opts.Network == nil && !opts.Offline) || (opts.Network != nil && *opts.Network)
	if netEnabled && opts.SSHPort > 0 && opts.SSHPort <= 65535 {
		if iss := a.validateSSHPortConflict(context.Background(), loc, "", reims.VMDetail{}, opts.SSHPort); iss != nil {
			issues = append(issues, *iss)
		}
	}
	return issues
}

func (a *App) PreviewCreate(opts reims.CreateOpts) (string, error) {
	cfgCopy := a.runtimeConfig()
	a.mu.Lock()
	needsSetup := a.needsSetup
	a.mu.Unlock()
	if needsSetup {
		return reims.PreviewCreateCommandWithCapture(opts, false)
	}
	active, err := rt.ResolveActive(&cfgCopy)
	return reims.PreviewCreateCommandWithCapture(opts, err == nil && runtimeAllowsCapture(*active))
}

func runtimeAllowsCapture(active rt.Installed) bool {
	return reims.ReimsCTLAllowsSetCapture(active.ReimsCtlPath(), nil)
}

func (a *App) CreateVM(opts reims.CreateOpts) error {
	err := a.createVMFlow(opts, host.ConnectedDisplays)
	if err != nil {
		a.recordActivity("vm", "error", opts.Name, "vm.create", err.Error())
	} else {
		a.recordActivity("vm", "ok", opts.Name, "vm.create", "")
	}
	return err
}

func (a *App) ValidateSet(opts reims.SetOpts) ([]reims.ValidationIssue, error) {
	cur, err := a.GetVMDetail(opts.Name)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := a.cfg.Locale
	a.mu.Unlock()
	issues := reims.ValidateSetLocalized(opts, cur, host.Inspect(root), loc)
	netOn := cur.Network
	if opts.Network != nil {
		netOn = *opts.Network
	}
	if netOn && opts.SSHPort != nil && *opts.SSHPort > 0 && *opts.SSHPort <= 65535 {
		if iss := a.validateSSHPortConflict(context.Background(), loc, opts.Name, cur, *opts.SSHPort); iss != nil {
			issues = append(issues, *iss)
		}
	}
	return issues, nil
}

func (a *App) ApplyVMSettings(opts reims.SetOpts) (err error) {
	defer a.localizeNetworkError(&err)
	unlockNet := a.lockVMNetwork(opts.Name)
	defer unlockNet()
	epoch := a.vmDeleteEpoch(opts.Name)
	c, err := a.client()
	if err != nil {
		return err
	}
	cur, release, err := vmstart.LockVM(a.baseCtx(), c, opts.Name)
	if err != nil {
		return err
	}
	defer release()
	a.populateVMDetail(&cur, epoch)
	if record, rerr := reims.ReadNetworkRecord(cur.Directory); rerr != nil {
		return rerr
	} else if record.Corrupt {
		return networkmsg.Error("record_invalid", nil)
	} else if record.Pending {
		return networkmsg.Error("packet_pending", nil)
	}
	if cur.NetworkMode == "bridge" {
		if opts.Network != nil {
			return networkmsg.Error("mode_managed", nil)
		}
		if opts.ExtraArgs != nil {
			nextExtra := *opts.ExtraArgs
			if reims.NetworkMode(false, nextExtra) == "custom" ||
				!sameSocketPath(reims.PacketBridgeSocket(nextExtra), reims.PacketBridgeSocket(cur.ExtraArgs)) ||
				reims.PacketBridgePort(nextExtra) != reims.PacketBridgePort(cur.ExtraArgs) {
				return networkmsg.Error("parameters_managed", nil)
			}
		}
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := a.cfg.Locale
	a.mu.Unlock()
	if strings.TrimSpace(opts.DiskCache) != "" {
		cfgCopy := a.runtimeConfig()
		active, rerr := rt.ResolveActive(&cfgCopy)
		if rerr != nil {
			return fmt.Errorf("%s", i18n.T(loc, "err.runtime_not_installed"))
		}
		if !active.Manifest.HasCapability("win32-native-aio") {
			return errors.New(i18n.T(i18n.EffectiveLocale(loc), "validate.disk_cache_requires_runtime"))
		}
	}
	if issues := reims.ValidateSetLocalized(opts, cur, host.Inspect(root), loc); len(issues) > 0 {
		return fmt.Errorf("%s", issues[0].Message)
	}
	netOn := cur.Network
	if opts.Network != nil {
		netOn = *opts.Network
	}
	if netOn && opts.SSHPort != nil && *opts.SSHPort > 0 && *opts.SSHPort <= 65535 {
		if iss := a.validateSSHPortConflict(context.Background(), loc, opts.Name, cur, *opts.SSHPort); iss != nil {
			return fmt.Errorf("%s", iss.Message)
		}
	}
	w := vmstart.LineWriter(func(line string) { a.emitLog(opts.Name, line) })
	if cur.State != "running" && cur.State != "paused" && opts.Graphics != "" && opts.Graphics != cur.Graphics {
		a.prefetchOpenCoreAssetsForVM(context.Background(), opts.Name)
	}
	outcome, applyErr := vmstart.ApplyVMOptions(context.Background(), c, cur, opts, w, w, a.displayProvider().displays, func(locked reims.VMDetail) error {
		live := locked.State == "running" || locked.State == "paused"
		if lang := strings.TrimSpace(opts.GuestLang); lang != "" && lang != locked.GuestLang {
			prep, err := a.prep(opts.Name)
			if err == nil {
				err = prep.ApplyGuestLang(context.Background(), locked.Directory, opts.GuestLang, live)
			}
			return err
		}
		if !live && opts.Graphics != "" && opts.Graphics != locked.Graphics {
			// Switching graphics rebuilds opencore.qcow2; replay any saved prev-lang:kbd.
			if prep, err := a.prep(opts.Name); err == nil {
				prep.ReplayGuestLang(context.Background(), locked.Directory)
			}
		}
		return nil
	})
	if applyErr != nil {
		a.emitLog(opts.Name, "Set error: "+applyErr.Error())
		if diffs := pendingVMSettingsChanges(outcome, opts, false, false, false); len(diffs) > 0 {
			a.mu.Lock()
			a.pendingChanges[opts.Name] = mergePendingChanges(a.pendingChanges[opts.Name], diffs)
			if len(a.pendingChanges[opts.Name]) == 0 {
				delete(a.pendingChanges, opts.Name)
			}
			a.mu.Unlock()
		}
		if outcome.Valid {
			a.emitStateChanged()
		}
		return applyErr
	}
	a.mu.Lock()
	_, aspectLockStarting := a.aspectLockStarting[opts.Name]
	nativeAspectLock := false
	if outcome.Valid && outcome.Running && outcome.Before.LockAspectRatio != outcome.After.LockAspectRatio {
		if aspectLockStarting {
			a.aspectLockStarting[opts.Name] = &outcome.After.LockAspectRatio
		} else {
			nativeAspectLock = a.nativeAspectLockedLocked(opts.Name, cur.Directory, "running", 0, time.Now())
		}
	}
	a.mu.Unlock()
	activeAspectLocks := a.syncAspectLockTargets()
	clientSnapActive := activeAspectLocks[opts.Name]
	if diffs := pendingVMSettingsChanges(outcome, opts, nativeAspectLock, aspectLockStarting, clientSnapActive); len(diffs) > 0 {
		a.mu.Lock()
		a.pendingChanges[opts.Name] = mergePendingChanges(a.pendingChanges[opts.Name], diffs)
		if len(a.pendingChanges[opts.Name]) == 0 {
			delete(a.pendingChanges, opts.Name)
		}
		a.mu.Unlock()
	}
	a.wakePoll()
	if opts.SSHPort != nil && *opts.SSHPort > 0 && *opts.SSHPort != cur.SSHPort {
		a.SyncManagedSSHConfigPort(opts.Name, *opts.SSHPort)
	}
	if opts.Network != nil && !*opts.Network {
		a.stopVMProxyRelay(opts.Name)
		a.setGuestToolsProxyURL(opts.Name, "")
	}
	a.emitLog(opts.Name, "Updated VM settings for "+opts.Name)
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	return nil
}

func pendingVMSettingsChanges(outcome vmstart.SettingsOutcome, opts reims.SetOpts, nativeAspectLock, aspectLockStarting, clientSnapActive bool) []PendingChange {
	if !outcome.Valid || !outcome.Running {
		return nil
	}
	before, after := outcome.Before, outcome.After
	candidates := []struct {
		touched bool
		change  PendingChange
	}{
		{opts.CPUs > 0, PendingChange{Field: "cpus", From: strconv.Itoa(before.CPUs), To: strconv.Itoa(after.CPUs)}},
		{opts.Memory != "", PendingChange{Field: "memory", From: before.Memory, To: after.Memory}},
		{opts.AutoResolution != nil, PendingChange{Field: "auto_resolution", From: strconv.FormatBool(before.AutoResolution), To: strconv.FormatBool(after.AutoResolution)}},
		{opts.Resolution != "", PendingChange{Field: "resolution", From: before.Resolution, To: after.Resolution}},
		{opts.GPU != "", PendingChange{Field: "gpu", From: before.GPU, To: after.GPU}},
		{opts.Displays > 0, PendingChange{Field: "displays", From: strconv.Itoa(before.Displays), To: strconv.Itoa(after.Displays)}},
		{strings.TrimSpace(opts.DiskController) != "", PendingChange{Field: "disk_controller", From: before.DiskController, To: after.DiskController}},
		{strings.TrimSpace(opts.DiskCache) != "", PendingChange{Field: "disk_cache", From: before.DiskCache, To: after.DiskCache}},
		{opts.Borderless != nil, PendingChange{Field: "borderless", From: strconv.FormatBool(before.Borderless), To: strconv.FormatBool(after.Borderless)}},
		{opts.NestedVirt != nil, PendingChange{Field: "nested_virt", From: strconv.FormatBool(before.NestedVirt), To: strconv.FormatBool(after.NestedVirt)}},
		{opts.Audio != nil, PendingChange{Field: "audio", From: strconv.FormatBool(before.Audio), To: strconv.FormatBool(after.Audio)}},
		{opts.AudioBackend != "", PendingChange{Field: "audio_backend", From: before.AudioBackend, To: after.AudioBackend}},
		{opts.Network != nil, PendingChange{Field: "network", From: strconv.FormatBool(before.Network), To: strconv.FormatBool(after.Network)}},
		{opts.SSHPort != nil, PendingChange{Field: "ssh_port", From: strconv.Itoa(before.SSHPort), To: strconv.Itoa(after.SSHPort)}},
		{strings.TrimSpace(opts.GuestLang) != "", PendingChange{Field: "guest_lang", From: before.GuestLang, To: after.GuestLang}},
	}
	out := make([]PendingChange, 0, len(candidates)+1)
	for _, item := range candidates {
		if item.touched || !noPendingChange(item.change) {
			out = append(out, item.change)
		}
	}
	if !aspectLockStarting && (opts.LockAspectRatio != nil || before.LockAspectRatio != after.LockAspectRatio) {
		switch {
		case nativeAspectLock:
			out = append(out, newPendingAspectLock(after.LockAspectRatio))
		case clientSnapActive:
			out = append(out, PendingChange{Field: "lock_aspect_ratio", From: "false", To: "false"})
		default:
			out = append(out, PendingChange{Field: "lock_aspect_ratio", From: "false", To: strconv.FormatBool(after.LockAspectRatio)})
		}
	}
	return out
}

func mergePendingChanges(existing, incoming []PendingChange) []PendingChange {
	merged := make([]PendingChange, 0, len(existing)+len(incoming))
	for _, changes := range [2][]PendingChange{existing, incoming} {
		for _, change := range changes {
			index := slices.IndexFunc(merged, func(pending PendingChange) bool { return pending.Field == change.Field })
			if index < 0 {
				merged = append(merged, change)
			} else {
				merged[index].To = change.To
			}
		}
	}
	return slices.DeleteFunc(merged, noPendingChange)
}

func noPendingChange(change PendingChange) bool {
	if change.Field == "memory" || change.Field == "resolution" || change.Field == "disk_controller" || change.Field == "disk_cache" {
		return strings.EqualFold(change.From, change.To)
	}
	return change.From == change.To
}

const (
	vmExitWaitTimeout          = 12 * time.Second
	vmMemoryReclaimWaitTimeout = 15 * time.Second
)

func (a *App) cachedVMPID(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, vm := range a.lastVMs {
		if vm.Name == name && isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
			return *vm.PID
		}
	}
	return 0
}

func (a *App) waitForVMProcessExit(ctx context.Context, pid int, timeout time.Duration) {
	if pid <= 0 || timeout <= 0 {
		return
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_ = host.WaitProcessExit(waitCtx, uint32(pid), qemuImage)
}

func (a *App) waitForCommitMemoryReclaim(ctx context.Context, c *reims.Client, name, logPrefix string) {
	if ctx.Err() != nil || c == nil {
		return
	}
	detail, err := c.Show(ctx, name)
	if err != nil || detail.Memory == "" {
		return
	}
	vmstart.WaitForCommitMemory(ctx, detail.Memory, vmMemoryReclaimWaitTimeout, func(availGB, neededGB float64) {
		a.emitLog(name, fmt.Sprintf("%s: waiting for Windows to release VM memory (available %.1f GB, need %.1f GB)...", logPrefix, availGB, neededGB))
	})
}

func (a *App) cancelRebootWatcher(name string) {
	a.mu.Lock()
	if entry, ok := a.rebootWatchers[name]; ok {
		entry.cancel()
		delete(a.rebootWatchers, name)
	}
	a.mu.Unlock()
}

func (a *App) watchWin10ColdReboot(name, qmpAddr string) {
	a.cancelRebootWatcher(name)
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	watchCtx, cancel := context.WithCancel(baseCtx)
	a.mu.Lock()
	a.nextWatcherID++
	myID := a.nextWatcherID
	a.rebootWatchers[name] = rebootWatcherEntry{id: myID, cancel: cancel}
	a.mu.Unlock()

	go func() {
		restarted := false
		defer func() {
			cancel()
			a.mu.Lock()
			if !restarted {
				if cur, ok := a.rebootWatchers[name]; ok && cur.id == myID {
					delete(a.rebootWatchers, name)
				}
			}
			a.mu.Unlock()
		}()

		reason, err := qmp.WatchShutdownReason(watchCtx, qmpAddr)
		if err != nil {
			if watchCtx.Err() == nil {
				a.emitLog(name, "Win10 WHPX cold-reboot monitor disconnected: "+err.Error())
			}
			return
		}
		if reason != "guest-reset" {
			if reason != "" {
				a.emitLog(name, "Win10 WHPX cold-reboot: VM exited ("+reason+"), not restarting")
			}
			return
		}
		a.mu.Lock()
		tr := a.transitions[name]
		stopping := a.stoppingVMs[name] > 0
		a.mu.Unlock()
		if stopping || tr == "stopping" || tr == "suspending" {
			return
		}

		a.emitLog(name, "Win10 WHPX cold-reboot: guest requested reboot (guest-reset), restarting in a fresh Hyper-V partition...")
		oldPID := a.cachedVMPID(name)
		_, _, isNonMacOS := a.resolveNonMacOSDriver(watchCtx, name)
		var c *reims.Client
		if !isNonMacOS {
			var cerr error
			c, cerr = a.client()
			if cerr != nil {
				a.emitLog(name, "Win10 WHPX cold-reboot aborted: "+cerr.Error())
				return
			}
		}
		// Wait for QEMU to finish exiting cleanly under -no-reboot. Wait on the
		// OS process handle when known so we don't race against QEMU teardown
		// even if the driver list reports stopped early.
		deadline := time.Now().Add(vmExitWaitTimeout)
		waitedPID := 0
		if oldPID > 0 {
			a.waitForVMProcessExit(watchCtx, oldPID, time.Until(deadline))
			waitedPID = oldPID
		}
		for time.Now().Before(deadline) {
			if watchCtx.Err() != nil {
				return
			}
			var (
				vms []reims.VMListItem
				err error
			)
			if isNonMacOS {
				vms = a.listNonMacOSVMs(watchCtx)
			} else {
				vms, err = c.List(watchCtx)
			}
			if err == nil {
				stopped := false
				for _, vm := range vms {
					if vm.Name != name {
						continue
					}
					if vm.PID != nil && *vm.PID > 0 && oldPID == 0 {
						oldPID = *vm.PID
					}
					if vm.State == "stopped" {
						stopped = true
					}
					break
				}
				if stopped {
					break
				}
				if oldPID > 0 && oldPID != waitedPID {
					a.waitForVMProcessExit(watchCtx, oldPID, time.Until(deadline))
					waitedPID = oldPID
					continue
				}
			}
			select {
			case <-watchCtx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
		if oldPID > 0 && oldPID != waitedPID {
			a.waitForVMProcessExit(watchCtx, oldPID, time.Until(deadline))
		}
		if watchCtx.Err() != nil {
			return
		}
		if c != nil {
			a.waitForCommitMemoryReclaim(watchCtx, c, name, "Win10 WHPX cold-reboot")
		}
		if watchCtx.Err() != nil {
			return
		}
		started, err := a.startColdRebootVM(watchCtx, myID, name)
		if err != nil && watchCtx.Err() == nil {
			a.emitLog(name, "Win10 WHPX cold-reboot start failed: "+err.Error())
		}
		restarted = started
	}()
}

func (a *App) startColdRebootVM(watchCtx context.Context, watcherID uint64, name string) (bool, error) {
	a.mu.Lock()
	watcher, watching := a.rebootWatchers[name]
	tr := a.transitions[name]
	valid := watchCtx.Err() == nil && watching && watcher.id == watcherID && a.stoppingVMs[name] == 0 &&
		tr != "stopping" && tr != "suspending"
	a.mu.Unlock()
	if !valid {
		return false, nil
	}
	if err := a.StartVM(name); err != nil {
		return false, err
	}
	return true, nil
}

// stripLegacyManagedExtraArgs removes lemon-unr internally managed QEMU arg
// fragments (reimstools, reimshelp, and legacy managed Win10 QMP targets)
// before ledger reconciliation so pre-plugin VMs and out-of-band helpers never
// produce duplicate QEMU device IDs on upgrade.
func stripLegacyManagedExtraArgs(extraArgs string) string {
	s := reims.StripGuestToolsArgs(extraArgs)
	s = reims.StripPacketBridgeArgs(s)
	s = reims.StripGuestToolsNetworkArgs(s)
	s = reims.StripOfflineHelperArgs(s)
	s = qmp.StripLegacyWin10RebootArgs(s)
	s = reims.StripIncomingDeferArgs(s)
	return strings.TrimSpace(s)
}

func (a *App) StartVM(name string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.start", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, "vm.start", "")
		}
	}()
	if err := a.beginVMStart(); err != nil {
		return err
	}
	defer a.vmStarts.Done()
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.startDriverVM(drv, info)
	}
	epoch := a.vmDeleteEpoch(name)
	prep, err := a.prep(name)
	if err != nil {
		return err
	}
	c := prep.Client
	curDetail, release, err := vmstart.LockVM(a.baseCtx(), c, name)
	if err != nil {
		return err
	}
	defer release()
	if curDetail.State == "stopped" && reims.HasSuspendState(curDetail.Directory) {
		return a.resumeLocked(prep, curDetail, epoch)
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	tmpDir := a.cfg.TempDir()
	a.mu.Unlock()
	if curDetail.State == "stopped" {
		_ = reims.ClearPausedState(curDetail.Directory)
		if err := vmstart.CleanStaleSuspendBeforeStart(a.baseCtx(), curDetail.Directory, name, tmpDir, func(msg string) {
			a.emitLog(name, msg)
		}, func(msg string) {
			a.emitLog(name, msg)
		}); err != nil {
			a.emitLog(name, "Start refused: "+err.Error())
			return err
		}
	}
	rep := host.Inspect(root)
	if err := prep.CheckWHPX(rep); err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}
	if err := prep.CheckMemory(curDetail.Memory, rep); err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}
	if err := prep.CheckNetworkPorts(curDetail); err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}
	a.cancelRebootWatcher(name)
	releaseNet, err := a.prepareManagedVMNetwork(a.baseCtx(), name, false)
	if err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}
	if releaseNet != nil {
		defer releaseNet()
	}
	a.syncVMProxyRelayOnStart(name, curDetail)

	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	var qmpAddr string
	if mgr != nil {
		// Unified plugin-kernel start pipeline (§4.4): collect all vm.beforeStart
		// intents (builtin + L1 rule hooks + L3 code hooks) and write merged
		// extra-args via AT MOST ONE `reims-ctl set --extra-args` call.
		ledger, ledgerErr := plugin.LoadArgLedger(curDetail.Directory)
		if ledgerErr != nil {
			a.emitLog(name, "Warning: could not read arg ledger: "+ledgerErr.Error())
			ledger = &plugin.ArgLedger{Version: 1, Owners: map[string][]plugin.ArgFragment{}}
		}
		// Fragments written before the builtins were merged into the core
		// belong to the core now; carry them instead of re-adding them.
		builtin.MigrateLedger(ledger)
		// Adopt/strip pre-ledger or out-of-band managed fragments before reconciling
		// so upgrading existing VMs never duplicates QEMU device IDs (B1).
		// BeforeStartPayload below still sees the original curDetail.ExtraArgs.
		baseExtraArgs := stripLegacyManagedExtraArgs(curDetail.ExtraArgs)

		rtCaps := prep.Runtime.Manifest.EffectiveCapabilities()
		hostFacts := buildHostFacts(rep, rtCaps)
		userExtraArgs := plugin.UserExtraArgs(baseExtraArgs, ledger)
		hostFacts["vm.user_extra_args"] = userExtraArgs
		a.mu.Lock()
		syncHostMem := a.cfg.SyncHostMemorySMBIOS
		a.mu.Unlock()
		if syncHostMem && rep.MemorySpec != nil && rep.MemorySpec.SpeedMHz > 0 {
			hostFacts["runtime.smbios_memory_type"] = reims.ProbeQEMUSupportsSMBIOSMemoryType(prep.Runtime.QemuPath(), c.Env)
			hostFacts["vm.user_has_smbios_type17"] = reims.HasSMBIOSType17Arg(userExtraArgs)
		}
		intents, blockErr := mgr.Registry().Hooks().DispatchBeforeStart(context.Background(), plugin.BeforeStartPayload{
			VMName:        name,
			VMDir:         curDetail.Directory,
			DriverID:      builtin.IDDriverReimsMacOS,
			ExtraArgs:     curDetail.ExtraArgs,
			HasInstaller:  curDetail.HasInstaller,
			InstallerPath: curDetail.InstallerPath,
			RuntimeKind:   prep.Runtime.Manifest.EffectiveKind(),
			RuntimeCaps:   rtCaps,
			HostFacts:     hostFacts,
			VMCaps:        driver.ReimsMacOSCapabilities,
			State:         curDetail.State,
		})
		if blockErr != nil {
			a.emitLog(name, "Start blocked: "+blockErr.Error())
			return blockErr
		}
		reconciled := plugin.ReconcileStartIntents(baseExtraArgs, ledger, mgr.Registry().ActivePluginIDs(), intents)
		reconciled.Changed = strings.TrimSpace(curDetail.ExtraArgs) != reconciled.ExtraArgs
		for _, warn := range reconciled.Warnings {
			a.emitLog(name, "[plugin] "+warn)
		}
		if len(reconciled.Env) > 0 {
			c.Env = append(c.Env, reconciled.Env...)
		}
		if reconciled.Changed {
			if err := c.Set(context.Background(), reims.SetOpts{Name: name, ExtraArgs: &reconciled.ExtraArgs}, io.Discard, io.Discard); err != nil {
				a.emitLog(name, "Warning: could not apply reconciled start extra-args: "+err.Error())
			} else {
				curDetail.ExtraArgs = reconciled.ExtraArgs
				_ = plugin.SaveArgLedger(curDetail.Directory, ledger)
				a.pruneStagedGuestToolsImages(name, a.guestToolsImagePath(name))
			}
		} else {
			_ = plugin.SaveArgLedger(curDetail.Directory, ledger)
			a.pruneStagedGuestToolsImages(name, a.guestToolsImagePath(name))
		}
		for _, act := range reconciled.PostStart {
			if act.Kind == "qmp.watch_cold_reboot" {
				if addr, ok := act.Params["qmp_addr"].(string); ok && addr != "" {
					qmpAddr = addr
				}
			}
		}
	} else {
		a.syncGuestTools(c, name, &curDetail, epoch)
		if prep.Runtime.Manifest.HasCapability("win32-unicode-input") {
			if env := a.inputBridgeEnv(name, curDetail.Directory, epoch); len(env) > 0 {
				c.Env = append(c.Env, env...)
			}
		}
		prep.Prepare(context.Background(), name, rep, &curDetail)
		if rep.NeedsColdRebootWorkaround {
			sockPath := qmp.RebootSocketPath(curDetail.Directory, tmpDir, name)
			_ = os.MkdirAll(filepath.Dir(sockPath), 0o755)
			_ = os.Remove(sockPath)
			merged := qmp.MergeWin10RebootUnixArgs(curDetail.ExtraArgs, sockPath)
			if err := c.Set(context.Background(), reims.SetOpts{Name: name, ExtraArgs: &merged}, io.Discard, io.Discard); err != nil {
				a.emitLog(name, "Win10 cold-reboot extra-args setup skipped: "+err.Error())
			} else {
				qmpAddr = "unix:" + sockPath
				curDetail.ExtraArgs = merged
			}
		}
	}

	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	nativeAspectLock, err := vmstart.PrepareColdStartDisplay(context.Background(), c, &curDetail, rep.Displays, w)
	if err != nil {
		a.emitLog(name, "Start error: "+err.Error())
		return err
	}
	if prep.Runtime.Manifest.HasCapability("client-window-close") {
		c.Env = append(c.Env, vmCloseRequestEnv(name)...)
	}
	if curDetail.State == "stopped" {
		_ = vmstart.ClearNativeAspectLockRuntime(curDetail.Directory)
	}

	a.beginAspectLockLaunch(name)
	a.mu.Lock()
	a.transitions[name] = "starting"
	delete(a.pendingChanges, name)
	a.mu.Unlock()
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)

	startAt := time.Now()
	a.emitStartSummary(name, curDetail, rep, qmpAddr)
	a.emitLog(name, "Starting "+name+"...")
	if err := c.StartWithCompat(context.Background(), name, w, w, func(msg string) {
		a.emitLog(name, msg)
	}); err != nil {
		a.finishAspectLockLaunch(name, false, err)
		a.stopPacketBridge(name)
		a.mu.Lock()
		delete(a.transitions, name)
		a.mu.Unlock()
		a.emitLog(name, "Start error: "+err.Error())
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		return err
	}
	if nativeAspectLock {
		vmstart.RecordNativeAspectLock(curDetail.Directory, w)
	}
	a.finishAspectLockLaunch(name, nativeAspectLock, nil)
	if qmpAddr != "" && mgr == nil {
		a.watchWin10ColdReboot(name, qmpAddr)
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStart, plugin.VMEventPayload{
			VMName:   name,
			VMDir:    curDetail.Directory,
			DriverID: builtin.IDDriverReimsMacOS,
			QMPAddr:  qmpAddr,
		})
	}
	if curDetail.Network && curDetail.Directory != "" {
		go vmstart.ApplySavedPortForwards(a.baseCtx(), curDetail.Directory, curDetail.SSHPort, func(line string) {
			a.emitLog(name, line)
		})
	}
	a.startVMMonitor(name, curDetail, startAt)
	a.wakePoll()
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	return nil
}

func (a *App) StopVM(name string, force bool) (retErr error) {
	defer func() {
		act := "vm.stop"
		if force {
			act = "vm.force_stop"
		}
		if retErr != nil {
			a.recordActivity("vm", "error", name, act, retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, act, "")
		}
	}()
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.stopDriverVM(drv, name, force)
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	if force {
		return a.stopVM(a.baseCtx(), c, name, "--force")
	}
	return a.stopVM(a.baseCtx(), c, name)
}

func (a *App) stopVM(ctx context.Context, c *reims.Client, name string, flags ...string) error {
	force := slices.Contains(flags, "--force")
	release, err := vmstart.LockVMForStop(ctx, c, name, force)
	if err != nil {
		return err
	}
	defer release()
	a.mu.Lock()
	mgr := a.pluginMgr
	if a.stoppingVMs == nil {
		a.stoppingVMs = make(map[string]int)
	}
	a.stoppingVMs[name]++
	a.transitions[name] = "stopping"
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.stoppingVMs[name]--
		if a.stoppingVMs[name] <= 0 {
			delete(a.stoppingVMs, name)
		}
		a.mu.Unlock()
	}()
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMBeforeStop, plugin.VMEventPayload{
			VMName:   name,
			DriverID: builtin.IDDriverReimsMacOS,
		})
	}
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)

	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	if !force {
		a.unpauseBeforeGracefulStop(ctx, c, name)
	}
	a.emitLog(name, fmt.Sprintf("Stopping %s (force=%v)...", name, force))
	err = c.Stop(ctx, name, w, w, flags...)
	if err != nil {
		a.mu.Lock()
		delete(a.transitions, name)
		a.mu.Unlock()
		a.emitLog(name, "Stop error: "+err.Error())
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		return err
	}
	if vmDir := a.vmDirectory(name); vmDir != "" {
		_ = reims.ClearPausedState(vmDir)
	}
	a.cancelRebootWatcher(name)
	stopVMMonitor(name)
	a.stopPacketBridge(name)
	a.mu.Lock()
	gt := a.guestTools
	delete(a.pendingChanges, name)
	a.mu.Unlock()
	if gt != nil {
		gt.StopManagementNetwork(name)
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStop, plugin.VMEventPayload{
			VMName:   name,
			DriverID: builtin.IDDriverReimsMacOS,
		})
	}
	a.wakePoll()
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	return nil
}

func (a *App) RestartVM(name string) error {
	_, err := a.restartVM(name)
	return err
}

func (a *App) restartVM(name string) (stopped bool, err error) {
	oldPID := a.cachedVMPID(name)
	if err := a.StopVM(name, false); err != nil {
		return false, err
	}
	ctx := a.baseCtx()
	a.waitForVMProcessExit(ctx, oldPID, vmExitWaitTimeout)
	if c, err := a.client(); err == nil {
		a.waitForCommitMemoryReclaim(ctx, c, name, "Restart")
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	return true, a.StartVM(name)
}

func (a *App) EjectInstaller(name string) error {
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		if ad, ok := drv.(driver.ActionDriver); ok {
			a.emitLog(name, "Ejecting ISO from "+name+"...")
			if _, err := ad.InvokeAction(a.baseCtx(), name, "eject_iso", nil); err != nil {
				a.emitLog(name, "Eject error: "+err.Error())
				return err
			}
			a.emitLog(name, "ISO ejected.")
			a.wakePoll()
			if a.ctx != nil {
				wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
			}
			return nil
		}
		return fmt.Errorf("driver %s does not support ejecting media", drv.ID())
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockVM(a.baseCtx(), c, name)
	if err != nil {
		return err
	}
	defer release()
	if a.isVMSuspended(d) {
		return i18n.NewCodedError(a.locale(), "E_VM_EJECT_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": name}, nil)
	}
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	a.emitLog(name, "Ejecting installer from "+name+"...")
	if err := c.Eject(context.Background(), name, w, w); err != nil {
		a.emitLog(name, "Eject error: "+err.Error())
		return err
	}
	a.emitLog(name, "Installer ejected.")
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	return nil
}

func (a *App) DeleteVM(name string, keepFiles bool) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.delete", retErr.Error())
		} else {
			a.recordActivity("vm", "warn", name, "vm.delete", "")
		}
	}()
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.deleteDriverVM(drv, name, keepFiles)
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	return a.deleteVM(name, keepFiles, c.Delete, c.List)
}

func (a *App) deleteVM(name string, keepFiles bool, deleteVM func(context.Context, string, bool, io.Writer, io.Writer) error, listVMs func(context.Context) ([]reims.VMListItem, error)) error {
	ctx := context.Background()
	a.cancelRebootWatcher(name)
	a.stopPacketBridge(name)
	stopVMMonitor(name)
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	a.emitLog(name, fmt.Sprintf("Deleting VM %s (keepFiles=%v)...", name, keepFiles))
	removed, err := a.deleteVMWithGuestTools(name, func() error {
		return deleteVM(ctx, name, keepFiles, w, w)
	}, func() (bool, error) {
		vms, err := listVMs(ctx)
		return slices.ContainsFunc(vms, func(vm reims.VMListItem) bool { return strings.EqualFold(vm.Name, name) }), err
	})
	if err != nil {
		a.emitLog(name, "Delete error: "+err.Error())
	}
	if !removed {
		return err
	}
	a.mu.Lock()
	delete(a.pendingChanges, name)
	delete(a.transitions, name)
	delete(a.diskPaths, name)
	delete(a.procSamples, name)
	a.mu.Unlock()
	a.forgetComputerUseOwnedVM(name)
	releaseVMTyping(name)
	a.removeVMThumbnail(name)
	a.stopVMProxyRelay(name)
	a.mu.Lock()
	delMgr := a.pluginMgr
	a.mu.Unlock()
	if delMgr != nil {
		delMgr.Registry().Hooks().DispatchObserve(plugin.EventVMDeleted, plugin.VMEventPayload{
			VMName:   name,
			DriverID: builtin.IDDriverReimsMacOS,
		})
	}
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return err
}

func (a *App) deleteVMWithGuestTools(name string, deleteVM func() error, isRegistered func() (bool, error)) (removed bool, err error) {
	unlock := a.lockGuestToolsVM(name)
	defer unlock()
	deleteErr := deleteVM()
	if deleteErr != nil {
		registered, err := isRegistered()
		if err != nil {
			return false, errors.Join(deleteErr, err)
		}
		if registered {
			return false, deleteErr
		}
	}
	a.mu.Lock()
	if a.vmDeleteEpochs == nil {
		a.vmDeleteEpochs = make(map[string]uint64)
	}
	a.vmDeleteEpochs[strings.ToLower(name)]++
	srv := a.guestTools
	a.mu.Unlock()
	if srv != nil {
		srv.UnregisterVM(name)
	}
	return true, deleteErr
}

// OpenVMFolder shows the VM's directory in File Explorer.
func (a *App) OpenVMFolder(name string) error {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return err
	}
	if d.Directory == "" {
		return fmt.Errorf("VM %s has no directory", name)
	}
	return host.OpenFolder(d.Directory)
}

func (a *App) ReadVMLogs(name string, serial bool) (string, error) {
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		if ad, ok := drv.(driver.ActionDriver); ok {
			res, err := ad.InvokeAction(a.baseCtx(), name, "read_logs", map[string]any{"lines": 400})
			if err != nil {
				return "", err
			}
			if s, ok := res.(string); ok {
				return s, nil
			}
		}
		return "", nil
	}
	c, err := a.client()
	if err != nil {
		return "", err
	}
	return c.ReadLogs(context.Background(), name, serial)
}

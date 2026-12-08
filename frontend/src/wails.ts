// Backend calls are the Wails-generated bindings (wailsjs/go/app/App). Only
// the calls whose results carry the unions or nil slices added in types.ts are
// re-typed here; everything else passes through unchanged.
//
// At module boot we privately capture `window.go.app.App` and `window.runtime`
// so `hideWailsGlobals()` can remove them from `window` before running any
// Tier-3 interactive theme script without breaking the app's own calls (§5.1, B6).
import * as Go from '../wailsjs/go/app/App'
import {
  EventsEmit as RawEventsEmit,
  EventsOn as RawEventsOn,
  OnFileDrop as RawOnFileDrop,
  OnFileDropOff as RawOnFileDropOff,
  WindowMinimise as RawWindowMinimise,
  WindowSetBackgroundColour as RawWindowSetBackgroundColour,
  WindowSetDarkTheme as RawWindowSetDarkTheme,
  WindowSetLightTheme as RawWindowSetLightTheme,
  WindowToggleMaximise as RawWindowToggleMaximise,
} from '../wailsjs/runtime/runtime'
import type {
  ActiveThemePayload, ActivityItem, ADBProbeResult, AppState, CachedInstaller, CachedOSImage, DataRootChoice, DiagnosticsExportResult, DriverSummary,
  HostLiveMetrics, ImageCatalogItem, ImageCatalogResult, ImageRootInfo, LogEntry, MarketBrowseResult, PluginInfo, PluginUIContributions, PortConflict,
  PortForwardRule, ProvisionRequest, ProxyShareConfig, RemoteRuntime, RuntimeKindSpec, ScanReport,
  ShortcutRemapConfig, SSHProbeResult, Task, VMAffinityStatus, VMAffinityUpdate, VMFolderInfo, VMNetworkPlan, VMNetworkSettings, VMNetworkStatus, VMSummary,
} from './types'

type AnyFn = (...args: never[]) => unknown

interface WailsWindow {
  go?: { app?: { App?: Record<string, AnyFn> } }
  runtime?: Record<string, AnyFn>
}

const wailsWin = window as unknown as WailsWindow
const capturedGoApp: Record<string, AnyFn> = wailsWin.go?.app?.App ? { ...wailsWin.go.app.App } : {}
const capturedRuntime: Record<string, AnyFn> = wailsWin.runtime ? { ...wailsWin.runtime } : {}
let globalsHidden = false

const boundGo = {} as typeof Go
for (const key of Object.keys(Go) as Array<keyof typeof Go>) {
  const fn = capturedGoApp[key as string]
  ;(boundGo as Record<string, unknown>)[key as string] = fn
    ? (...args: never[]) => fn(...args)
    : Go[key]
}

/**
 * Hides Wails binding globals (`window.go` and unsafe `window.runtime` methods)
 * before mounting an interactive theme script (§5.1, B6). Only `ResolveFilePaths`
 * (required internally by Wails's native drag-and-drop bridge) is retained on a
 * frozen runtime stub.
 */
export function hideWailsGlobals(): void {
  if (globalsHidden) return
  globalsHidden = true
  try {
    delete wailsWin.go
    Object.defineProperty(window, 'go', {
      value: undefined,
      writable: false,
      configurable: false,
      enumerable: false,
    })
  } catch {
    // non-configurable in some test environments
  }
  try {
    const minimalRuntime = typeof capturedRuntime.ResolveFilePaths === 'function'
      ? Object.freeze({ ResolveFilePaths: capturedRuntime.ResolveFilePaths })
      : undefined
    delete wailsWin.runtime
    Object.defineProperty(window, 'runtime', {
      value: minimalRuntime,
      writable: false,
      configurable: false,
      enumerable: false,
    })
  } catch {
    // ignore if non-configurable
  }
}

export function OnFileDrop(
  callback: (x: number, y: number, paths: string[]) => void,
  useDropTarget: boolean,
): void {
  if (typeof capturedRuntime.OnFileDrop === 'function') {
    ;(capturedRuntime.OnFileDrop as (cb: typeof callback, useTarget: boolean) => void)(callback, useDropTarget)
    return
  }
  RawOnFileDrop(callback, useDropTarget)
}

export function OnFileDropOff(): void {
  if (typeof capturedRuntime.OnFileDropOff === 'function') {
    ;(capturedRuntime.OnFileDropOff as () => void)()
    return
  }
  RawOnFileDropOff()
}

export function WindowMinimise(): void {
  if (typeof capturedRuntime.WindowMinimise === 'function') {
    ;(capturedRuntime.WindowMinimise as () => void)()
    return
  }
  RawWindowMinimise()
}

export function WindowToggleMaximise(): void {
  if (typeof capturedRuntime.WindowToggleMaximise === 'function') {
    ;(capturedRuntime.WindowToggleMaximise as () => void)()
    return
  }
  RawWindowToggleMaximise()
}

export function syncWindowTheme(theme: 'light' | 'dark'): void {
  try {
    if (theme === 'dark') {
      if (typeof capturedRuntime.WindowSetDarkTheme === 'function') {
        ;(capturedRuntime.WindowSetDarkTheme as () => void)()
      } else {
        RawWindowSetDarkTheme()
      }
      if (typeof capturedRuntime.WindowSetBackgroundColour === 'function') {
        ;(capturedRuntime.WindowSetBackgroundColour as (r: number, g: number, b: number, a: number) => void)(15, 19, 28, 255)
      } else {
        RawWindowSetBackgroundColour(15, 19, 28, 255)
      }
    } else {
      if (typeof capturedRuntime.WindowSetLightTheme === 'function') {
        ;(capturedRuntime.WindowSetLightTheme as () => void)()
      } else {
        RawWindowSetLightTheme()
      }
      if (typeof capturedRuntime.WindowSetBackgroundColour === 'function') {
        ;(capturedRuntime.WindowSetBackgroundColour as (r: number, g: number, b: number, a: number) => void)(244, 247, 251, 255)
      } else {
        RawWindowSetBackgroundColour(244, 247, 251, 255)
      }
    }
  } catch {
    // Ignore outside Wails desktop runtime (e.g. unit tests / browser preview).
  }
}

function eventsOn<T>(eventName: string, cb: (data: T) => void): () => void {
  const off = typeof capturedRuntime.EventsOnMultiple === 'function'
    ? (capturedRuntime.EventsOnMultiple as (name: string, fn: (data: T) => void, max: number) => () => void)(
        eventName,
        cb,
        -1,
      )
    : RawEventsOn(eventName, cb)
  // Unsubscribing notifies the backend over IPC, which throws when the bridge
  // is down (e.g. a browser preview); a failed unsubscribe must not take the
  // unmounting component down with it.
  return () => {
    try {
      off()
    } catch {
      // ignore
    }
  }
}

function eventsEmit(eventName: string, ...args: unknown[]): void {
  try {
    if (typeof capturedRuntime.EventsEmit === 'function') {
      ;(capturedRuntime.EventsEmit as (name: string, ...data: unknown[]) => void)(eventName, ...args)
      return
    }
    ;(RawEventsEmit as (name: string, ...data: unknown[]) => void)(eventName, ...args)
  } catch {
    // ignore if Wails runtime is unavailable (e.g. standalone preview)
  }
}

export const api = {
  ...boundGo,
  GetState: boundGo.GetState as () => Promise<AppState>,
  GetShortcutRemap: boundGo.GetShortcutRemap as unknown as () => Promise<ShortcutRemapConfig>,
  SetShortcutRemap: boundGo.SetShortcutRemap as unknown as (cfg: ShortcutRemapConfig) => Promise<ShortcutRemapConfig>,
  ResetShortcutRemap: boundGo.ResetShortcutRemap as unknown as () => Promise<ShortcutRemapConfig>,
  GetTasks: boundGo.GetTasks as () => Promise<Task[]>,
  InspectVMFolder: boundGo.InspectVMFolder as (dir: string) => Promise<VMFolderInfo>,
  ImportVMFolder: boundGo.ImportVMFolder as (dir: string, name: string) => Promise<string>,
  ExportDiagnostics: boundGo.ExportDiagnostics as (name: string) => Promise<DiagnosticsExportResult>,
  CopyDiagnosticsFile: boundGo.CopyDiagnosticsFile as (path: string) => Promise<void>,
  RevealDiagnosticsFile: boundGo.RevealDiagnosticsFile as (path: string) => Promise<void>,
  PrepareVMProvision: boundGo.PrepareVMProvision as (name: string, req: ProvisionRequest) => Promise<void>,
  GetVMAffinity: boundGo.GetVMAffinity as (name: string) => Promise<VMAffinityStatus>,
  SetVMAffinity: boundGo.SetVMAffinity as (name: string, req: VMAffinityUpdate) => Promise<VMAffinityStatus>,
  GetVMNetworkStatus: boundGo.GetVMNetworkStatus as (name: string) => Promise<VMNetworkStatus>,
  GetVMNetworkSettings: boundGo.GetVMNetworkSettings as (name: string) => Promise<VMNetworkSettings>,
  GetVMNetworkPlan: boundGo.GetVMNetworkPlan as (name: string, mode: string, uplink: string) => Promise<VMNetworkPlan>,
  ListNetworkAdapters: boundGo.ListNetworkAdapters as () => Promise<VMNetworkSettings['adapters']>,
  ApplyVMNetwork: boundGo.ApplyVMNetwork as (name: string, mode: string, uplink: string) => Promise<VMNetworkSettings>,
  InstallNpcap: boundGo.InstallNpcap as () => Promise<void>,
  ProbeVMSSH: boundGo.ProbeVMSSH as (name: string) => Promise<SSHProbeResult>,
  ProbeVMADB: boundGo.ProbeVMADB as (name: string) => Promise<ADBProbeResult>,
  GetVMADBToolsStatus: boundGo.GetVMADBToolsStatus as (name: string) => Promise<import('./types').ADBToolsStatus>,
  GetVMADBDisplay: boundGo.GetVMADBDisplay as (name: string) => Promise<import('./types').ADBDisplayInfo>,
  SetVMADBDensity: boundGo.SetVMADBDensity as (name: string, dpi: number) => Promise<import('./types').ADBDisplayInfo>,
  SetVMADBOrientation: boundGo.SetVMADBOrientation as (name: string, mode: import('./types').ADBOrientation) => Promise<import('./types').ADBToolsStatus>,
  InstallVMAPK: boundGo.InstallVMAPK as (name: string, apkPath: string) => Promise<import('./types').ADBActionResult>,
  PushVMFile: boundGo.PushVMFile as (name: string, hostPath: string) => Promise<import('./types').ADBActionResult>,
  PullVMFiles: boundGo.PullVMFiles as (name: string, hostDir: string) => Promise<import('./types').ADBActionResult>,
  SyncVMADBTimezone: boundGo.SyncVMADBTimezone as (name: string) => Promise<import('./types').ADBToolsStatus>,
  SetVMADBProxySync: boundGo.SetVMADBProxySync as (name: string, enable: boolean) => Promise<import('./types').ADBToolsStatus>,
  SuggestADBPort: boundGo.SuggestADBPort as (excludeVM: string) => Promise<number>,
  OpenADBTerminal: boundGo.OpenADBTerminal as (name: string) => Promise<void>,
  CheckVMPortConflict: boundGo.CheckVMPortConflict as (vmName: string, protocol: string, bindAddr: string, hostPort: number, excludeRuleID: string, checkSelfSSH: boolean) => Promise<PortConflict | null>,
  AddVMPortForward: boundGo.AddVMPortForward as (name: string, rule: PortForwardRule) => Promise<VMNetworkStatus>,
  UpdateVMPortForward: boundGo.UpdateVMPortForward as (name: string, rule: PortForwardRule) => Promise<VMNetworkStatus>,
  RemoveVMPortForward: boundGo.RemoveVMPortForward as (name: string, ruleID: string) => Promise<VMNetworkStatus>,
  SetVMProxyShare: boundGo.SetVMProxyShare as (name: string, cfg: ProxyShareConfig) => Promise<VMNetworkStatus>,
  ListInstallers: boundGo.ListInstallers as () => Promise<CachedInstaller[] | null>,
  ListRemoteRuntimes: boundGo.ListRemoteRuntimes as () => Promise<RemoteRuntime[] | null>,
  ListRemoteRuntimesForKind: boundGo.ListRemoteRuntimesForKind as (kind: string) => Promise<RemoteRuntime[] | null>,
  ListRemoteRuntimesForKindChannel: boundGo.ListRemoteRuntimesForKindChannel as (kind: string, includeAlpha: boolean) => Promise<RemoteRuntime[] | null>,
  InstallRuntimeOnlineForKind: boundGo.InstallRuntimeOnlineForKind as (kind: string, commit: string) => Promise<string>,
  UseRuntimeForKind: boundGo.UseRuntimeForKind as (kind: string, commit: string) => Promise<void>,
  RemoveRuntimeForKind: boundGo.RemoveRuntimeForKind as (kind: string, commit: string) => Promise<void>,
  ValidateDriverCreate: boundGo.ValidateDriverCreate as (req: import('./types').DriverCreateRequest) => Promise<import('./types').ValidationIssue[] | null>,
  ValidateDriverSettings: boundGo.ValidateDriverSettings as (name: string, changes: Record<string, unknown>) => Promise<import('./types').ValidationIssue[] | null>,
  ApplyDriverSettings: boundGo.ApplyDriverSettings as (name: string, changes: Record<string, unknown>) => Promise<void>,
  InvokeDriverAction: boundGo.InvokeDriverAction as (name: string, action: string, params: Record<string, unknown>) => Promise<unknown>,
  SuggestDataRoots: boundGo.SuggestDataRoots as () => Promise<DataRootChoice[] | null>,
  ListPlugins: boundGo.ListPlugins as () => Promise<PluginInfo[] | null>,
  InspectPluginArchive: boundGo.InspectPluginArchive as (path: string) => Promise<ScanReport>,
  ScanInstalledPlugin: boundGo.ScanInstalledPlugin as (id: string) => Promise<ScanReport>,
  BrowsePluginMarket: boundGo.BrowsePluginMarket as (query: string, kind: string, includeAlpha: boolean, forceRefresh: boolean) => Promise<MarketBrowseResult>,
  PeekPluginMarket: boundGo.PeekPluginMarket as (query: string, kind: string) => Promise<MarketBrowseResult>,
  InstallMarketPlugin: boundGo.InstallMarketPlugin as (id: string, includeAlpha: boolean) => Promise<PluginInfo>,
  GetPluginUIContributions: boundGo.GetPluginUIContributions as () => Promise<PluginUIContributions>,
  GetActiveTheme: boundGo.GetActiveTheme as () => Promise<ActiveThemePayload>,
  ListDrivers: boundGo.ListDrivers as () => Promise<DriverSummary[] | null>,
  ListRuntimeKinds: boundGo.ListRuntimeKinds as () => Promise<RuntimeKindSpec[] | null>,
  GetVMSummaries: boundGo.GetVMSummaries as () => Promise<VMSummary[] | null>,
  GetHostLiveMetrics: boundGo.GetHostLiveMetrics as () => Promise<HostLiveMetrics>,
  GetRecentActivities: boundGo.GetRecentActivities as () => Promise<ActivityItem[] | null>,
  GetImageRootInfo: boundGo.GetImageRootInfo as () => Promise<ImageRootInfo>,
  SetImageRoot: boundGo.SetImageRoot as (dir: string) => Promise<void>,
  OpenImageRoot: boundGo.OpenImageRoot as () => Promise<void>,
  ListImageCatalog: boundGo.ListImageCatalog as (osKind: string, refresh: boolean) => Promise<ImageCatalogResult>,
  ListCachedImages: boundGo.ListCachedImages as (osKind: string) => Promise<CachedOSImage[] | null>,
  DownloadMarketImage: boundGo.DownloadMarketImage as unknown as (item: ImageCatalogItem) => Promise<string>,
  DeleteCachedImage: boundGo.DeleteCachedImage as (relPath: string) => Promise<void>,
}

export interface MarketInstallProgress {
  id: string
  phase: 'download' | 'install'
  done: number
  total: number
}

export interface DnDNotice {
  direction: 'to_guest' | 'to_host'
  destination?: string
  vm: string
  names?: string[]
  clipboard?: boolean
  error?: string
}

export const events = {
  onTask: (cb: (task: Task) => void) => eventsOn('reims:task', cb),
  onActivity: (cb: (item: ActivityItem) => void) => eventsOn('reims:activity', cb),
  onStateChanged: (cb: () => void) => eventsOn('reims:state-changed', cb),
  onLog: (cb: (entry: LogEntry) => void) => eventsOn('reims:log', cb),
  onRuntimeWarning: (cb: (message: string) => void) => eventsOn('reims:runtime-warning', cb),
  onDnDNotice: (cb: (notice: DnDNotice) => void) => eventsOn('reims:dnd-notice', cb),
  // Market install progress (internal/app/plugins_flow.go InstallMarketPlugin).
  onPluginInstall: (cb: (p: MarketInstallProgress) => void) => eventsOn('reims:plugin-install', cb),
  // Tray menu (internal/app/app.go trayVMAction): "Show in Lemon-UNR" and "New VM…".
  onTraySelectVM: (cb: (name: string) => void) => eventsOn('reims:tray-select-vm', cb),
  onTrayNewVM: (cb: () => void) => eventsOn('reims:tray-new-vm', cb),
  onTrayDiscardSuspend: (cb: (name: string) => void) => eventsOn('reims:tray-discard-suspend', cb),
  // Renderer health watchdog & crash reporting (internal/app/ui_health.go).
  onUIPing: (cb: () => void) => eventsOn('reims:ui-ping', cb),
  emitUIPong: () => eventsEmit('reims:ui-pong'),
  emitUIError: (detail: string) => eventsEmit('reims:ui-error', detail),
  emitTheme: (theme: 'light' | 'dark') => eventsEmit('reims:theme', theme),
}

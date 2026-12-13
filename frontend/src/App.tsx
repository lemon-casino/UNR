import { Minus, Moon, Square, Sun, X } from 'lucide-react'
import React, { Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react'
import type { WizardDraft } from './components/CreateWizard'
import { DeleteDialog } from './components/DeleteDialog'
import { CloneDialog } from './components/CloneDialog'
import { DiagnosticsExportDialog } from './components/DiagnosticsExportDialog'
import { OnlineRecoveryDialog } from './components/OnlineRecoveryDialog'
import { SendTextDialog } from './components/SendTextDialog'
import type { ThemeMode } from './components/AppSettingsPage'
import { LogPanel, LogTab } from './components/LogPanel'
import { TitleMenus } from './components/TitleMenus'
import { UpdateCapsule, UpdatePhase } from './components/UpdateCapsule'
import { ABOUT_ID, FLEET_ID, HOST_ID, INSTALLERS_ID, OVERVIEW_ID, PAGE_IDS, PLUGINS_ID, SETTINGS_ID, Sidebar } from './components/Sidebar'
import { CommandPalette } from './components/CommandPalette'
import { StudioTopBar } from './components/StudioTopBar'
import { CreatingVMView } from './components/CreatingVMView'
import { VMAction, VMPage } from './components/VMPage'
import { buildFallbackChain, I18nKey, localeDir, parseAppError, resolveActiveLocale, setPluginLocales, t } from './i18n'
import { defaultGuestLang, recommendedMemoryGB } from './lib/format'
import { initialWizardResolution } from './lib/displayResolution'
import { resolveFullscreenHotkey } from './lib/fullscreenHotkey'
import { LogLine, appendLog } from './lib/logs'
import { macOSMajor } from './lib/macosRelease'
import { loadSavedPalette, savePalette } from './lib/palettes'
import { creatingVMTasks, currentTask, finishedTaskTTL, isActiveInstallerTask, isMarketImageTask, pruneFinishedTasks, upsertTask } from './lib/tasks'
import { applyActiveLocaleFonts, applyActiveTheme, disposeActiveThemeAndLocaleFonts, notifyInteractiveThemeState, type UIStateSnapshot } from './lib/themeEngine'
import { hasVisibleDialog } from './lib/dialogState'
import { latestVMStats, refreshSubscribedVMStats, refreshVMStats } from './lib/vmStats'
import { ActiveThemePayload, AppState, AppUpdateInfo, CachedInstaller, CachedOSImage, ColorPaletteId, CreateOpts, DiagnosticsExportResult, DriverSummary, Locale, PluginUIContributions, ProvisionRequest, Task, VMDetail, VMSummary } from './types'
import { Button, Tip, TooltipProvider } from './ui/controls'
import { ConfirmDialog, Modal } from './ui/dialog'
import { Toaster, useToasts } from './ui/toast'
import { api, events, OnFileDrop, OnFileDropOff, syncWindowTheme, WindowMinimise, WindowToggleMaximise } from './wails'

// Opened on demand, so each is its own chunk and stays out of the startup
// bundle: the wizard, VM settings and affinity dialogs, first-run setup, and
// the Engine / Installers / Settings pages.
const CreateWizard = lazy(() => import('./components/CreateWizard').then((m) => ({ default: m.CreateWizard })))
const SettingsModal = lazy(() => import('./components/SettingsModal').then((m) => ({ default: m.SettingsModal })))
const DriverSettingsModal = lazy(() => import('./components/DriverSettingsModal').then((m) => ({ default: m.DriverSettingsModal })))
const AffinityDialog = lazy(() => import('./components/AffinityDialog').then((m) => ({ default: m.AffinityDialog })))
const Setup = lazy(() => import('./components/Setup').then((m) => ({ default: m.Setup })))
const OverviewPage = lazy(() => import('./components/OverviewPage').then((m) => ({ default: m.OverviewPage })))
const VMFleetPage = lazy(() => import('./components/VMFleetPage').then((m) => ({ default: m.VMFleetPage })))
const HostView = lazy(() => import('./components/HostView').then((m) => ({ default: m.HostView })))
const InstallersPage = lazy(() => import('./components/InstallersPage').then((m) => ({ default: m.InstallersPage })))
const PluginsPage = lazy(() => import('./components/PluginsPage').then((m) => ({ default: m.PluginsPage })))
const AppSettingsPage = lazy(() => import('./components/AppSettingsPage').then((m) => ({ default: m.AppSettingsPage })))
const AboutPage = lazy(() => import('./components/AboutPage').then((m) => ({ default: m.AboutPage })))

const errText = (e: unknown) => parseAppError(e).summary

const failKey: Record<VMAction, I18nKey> = {
  start: 'failStart',
  pause: 'failPause',
  unpause: 'failUnpause',
  suspend: 'failSuspend',
  resume: 'failResume',
  discardSuspend: 'failDiscardSuspend',
  focus: 'failFocus',
  fullscreen: 'failFullscreen',
  screenshot: 'failScreenshot',
  stop: 'failStop',
  forceStop: 'failStop',
  restart: 'failRestart',
  eject: 'failEject',
  finishInstall: 'failFinishInstall',
  enterRecovery: 'failEnterRecovery',
  attachInstaller: 'failAttachInstaller',
  attachGuestTools: 'failGuestTools',
  attachAndRestartGuestTools: 'failGuestTools',
  detachGuestTools: 'failGuestTools',
  openSharedFolder: 'failOpenFolder',
  upgradeNVMe: 'failUpgradeNVMe',
  exportDiagnostics: 'failExportDiagnostics',
  cloneVM: 'failCloneVM',
  type: 'failType',
  sendText: 'failType',
  delete: 'failDelete',
  openFolder: 'failOpenFolder',
}

export const App: React.FC = () => {
  const [state, setState] = useState<AppState | null>(null)
  const [selected, setSelected] = useState<string>(FLEET_ID)
  const landingResolvedRef = useRef(false)
  const [vmSummaries, setVMSummaries] = useState<VMSummary[]>([])
  const [drivers, setDrivers] = useState<DriverSummary[]>([])
  const [cmdOpen, setCmdOpen] = useState(false)
  const [palette, setPaletteState] = useState<ColorPaletteId>(() => loadSavedPalette())
  const [pinnedVMs, setPinnedVMs] = useState<string[]>(() => {
    try {
      const raw = localStorage.getItem('lemon-unr-pinned-vms')
      const parsed = raw ? JSON.parse(raw) : []
      return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
    } catch {
      return []
    }
  })
  const togglePinVM = (name: string) => {
    setPinnedVMs((prev) => {
      const next = prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]
      try { localStorage.setItem('lemon-unr-pinned-vms', JSON.stringify(next)) } catch {}
      return next
    })
  }
  const selectPalette = (id: ColorPaletteId) => {
    setPaletteState(id)
    savePalette(id)
  }
  useEffect(() => {
    document.documentElement.dataset.palette = palette
  }, [palette])
  const [appUpdate, setAppUpdate] = useState<AppUpdateInfo | null>(null)
  // Check for a new release once the app is up, then every 6 hours, so the
  // sidebar's update button shows up without opening the About page.
  const stateReady = !!state
  useEffect(() => {
    if (!stateReady) return
    const check = () => { api.CheckAppUpdate(false).then(setAppUpdate).catch(() => {}) }
    check()
    const id = window.setInterval(check, 6 * 60 * 60 * 1000)
    return () => window.clearInterval(id)
  }, [stateReady])
  const [detail, setDetail] = useState<VMDetail | null>(null)
  const [detailRevision, setDetailRevision] = useState(0)
  const [showWizard, setShowWizard] = useState(false)
  const [wizardDraft, setWizardDraft] = useState<WizardDraft | null>(null)
  const [pendingCreates, setPendingCreates] = useState<string[]>([])
  const [settingsDetail, setSettingsDetail] = useState<VMDetail | null>(null)
  const settingsLoadSeq = useRef(0)
  const showSettings = settingsDetail !== null
  const [affinityTarget, setAffinityTarget] = useState<string | null>(null)
  const [affinityVersion, setAffinityVersion] = useState(0)
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null)
  const [discardSuspendTarget, setDiscardSuspendTarget] = useState<string | null>(null)
  const [cloneSource, setCloneSource] = useState<string | null>(null)
  const [onlineRecoveryTarget, setOnlineRecoveryTarget] = useState<string | null>(null)
  const [sendTextTarget, setSendTextTarget] = useState<string | null>(null)
  const [diagResult, setDiagResult] = useState<DiagnosticsExportResult | null>(null)
  const [diagExporting, setDiagExporting] = useState(false)
  const diagExportingRef = useRef(false)
  const [diagCopyingFile, setDiagCopyingFile] = useState(false)
  const [diagRevealingFile, setDiagRevealingFile] = useState(false)
  const [busy, setBusy] = useState<Record<string, VMAction>>({})
  const busyOpsRef = useRef<Map<string, Map<number, VMAction>>>(new Map())
  const nextBusyTokenRef = useRef(0)
  const [dropping, setDropping] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [themeMode, setThemeModeState] = useState<ThemeMode>(() => {
    try {
      const saved = localStorage.getItem('lemon-unr-theme')
      if (saved === 'dark' || saved === 'light') return saved
    } catch {}
    return 'system'
  })
  const [sysDark, setSysDark] = useState<boolean>(() =>
    typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches,
  )
  const [reducedMotion, setReducedMotion] = useState<boolean>(() =>
    typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches,
  )
  const [pluginUI, setPluginUI] = useState<PluginUIContributions | null>(null)
  const [activeThemePayload, setActiveThemePayload] = useState<ActiveThemePayload | null>(null)
  const [themeRevision, setThemeRevision] = useState(0)

  const activeThemeContrib = activeThemePayload?.theme
    ?? (pluginUI?.themes ?? []).find((th) => th.id === (activeThemePayload?.theme_id || 'builtin.theme.default'))
    ?? null
  const themeAppearanceCap: 'light' | 'dark' | 'both' =
    pluginUI === null
      ? 'both'
      : activeThemeContrib
        ? (activeThemeContrib.appearance === 'light' || activeThemeContrib.appearance === 'dark' ? activeThemeContrib.appearance : 'both')
        : 'light'
  const canLight = themeAppearanceCap === 'both' || themeAppearanceCap === 'light'
  const canDark = themeAppearanceCap === 'both' || themeAppearanceCap === 'dark'
  const theme: 'light' | 'dark' = !canDark ? 'light' : !canLight ? 'dark' : (themeMode === 'system' ? (sysDark ? 'dark' : 'light') : themeMode)
  const effectiveThemeMode: ThemeMode = !canDark ? 'light' : !canLight ? 'dark' : themeMode

  useEffect(() => {
    document.documentElement.dataset.theme = theme
    syncWindowTheme(theme)
    events.emitTheme(theme)
  }, [theme])

  useEffect(() => {
    document.documentElement.dataset.motion = reducedMotion ? 'reduced' : 'full'
  }, [reducedMotion])

  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-color-scheme: dark)')
    if (!mq) return
    const onChange = (e: MediaQueryListEvent) => setSysDark(e.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-reduced-motion: reduce)')
    if (!mq) return
    const onChange = (e: MediaQueryListEvent) => setReducedMotion(e.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  const setThemeMode = (mode: ThemeMode) => {
    setThemeModeState(mode)
    try {
      if (mode === 'system') localStorage.removeItem('lemon-unr-theme')
      else localStorage.setItem('lemon-unr-theme', mode)
    } catch {}
  }

  const toggleTheme = () => {
    if (!canLight || !canDark) return
    setThemeMode(theme === 'light' ? 'dark' : 'light')
  }

  // Sidebar can be hidden (Ctrl+B or the title-bar toggle); remembered per user.
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => {
    try { return localStorage.getItem('lemon-unr-sidebar') !== 'hidden' } catch { return true }
  })
  const toggleSidebar = () => setSidebarOpen((open) => {
    try { localStorage.setItem('lemon-unr-sidebar', open ? 'hidden' : 'shown') } catch {}
    return !open
  })

  const [logsOpen, setLogsOpen] = useState(false)
  const [logResetRequest, setLogResetRequest] = useState(0)
  const [logTab, setLogTab] = useState<LogTab>('app')
  const [logLines, setLogLines] = useState<LogLine[]>([])
  const [serialLog, setSerialLog] = useState('')
  const [qemuLog, setQemuLog] = useState('')
  const [unseenErrors, setUnseenErrors] = useState(0)
  const logsOpenRef = useRef(logsOpen)
  logsOpenRef.current = logsOpen
  const [taskMap, setTaskMap] = useState<Record<string, Task>>({})
  const onTaskRef = useRef<(task: Task) => void>(() => {})
  const notifiedTasks = useRef(new Map<string, number>())
  const [setupStage, setSetupStage] = useState<'folder' | 'runtime' | null>(null)

  const toasts = useToasts()

  const refresh = useCallback(async (reloadDetail = false) => {
    try {
      const [s, sums, drvList] = await Promise.all([
        api.GetState(),
        api.GetVMSummaries().catch(() => null),
        api.ListDrivers().catch(() => null),
      ])
      setState(s)
      if (sums) setVMSummaries(sums)
      if (drvList) setDrivers(drvList)
      setLoadError('')
      setSelected((cur) => {
        if (!landingResolvedRef.current) {
          landingResolvedRef.current = true
          if (cur === FLEET_ID && (!s.vms || s.vms.length === 0)) return OVERVIEW_ID
        }
        if (PAGE_IDS.includes(cur)) return cur
        if ((s.vms ?? []).some((v) => v.name === cur)) return cur
        return s.vms && s.vms.length > 0 ? FLEET_ID : OVERVIEW_ID
      })
      if (reloadDetail) setDetailRevision((revision) => revision + 1)
    } catch (e) {
      setLoadError(errText(e))
    }
  }, [])

  useEffect(() => {
    Promise.all([
      api.GetPluginUIContributions().catch(() => null),
      refresh(),
    ]).then(([pui]) => {
      if (pui) {
        setPluginLocales(pui.locales)
        setPluginUI(pui)
      } else {
        setPluginUI({} as PluginUIContributions)
      }
    })
    events.emitUIPong()
    const offPing = events.onUIPing(() => { events.emitUIPong() })
    const offState = events.onStateChanged(() => {
      refresh(true)
      refreshSubscribedVMStats()
      setThemeRevision((r) => r + 1)
    })
    // Logs never pop the panel open (docs/design-guidelines.md §7.3); errors only bump a badge.
    const offLog = events.onLog((entry) => {
      if (!entry || typeof entry !== 'object') return
      const lineText = typeof entry.line === 'string' ? entry.line : String(entry.line ?? '')
      if (!logsOpenRef.current && /\b(error|failed|fatal|panic)\b/i.test(lineText)) {
        setUnseenErrors((n) => n + 1)
      }
      setLogLines((prev) => appendLog(prev, entry))
    })
    api.GetActiveTheme().then(setActiveThemePayload).catch(() => {})
    // Tasks: seed from the backend, then follow events.
    api.GetTasks().then((list) => {
      setTaskMap((prev) => (list ?? []).reduce(upsertTask, prev))
    }).catch(() => {})
    const offTask = events.onTask((task) => onTaskRef.current(task))
    const onVisibility = () => {
      if (!document.hidden) {
        events.emitUIPong()
        void refresh()
      }
    }
    document.addEventListener('visibilitychange', onVisibility)
    // Keep host telemetry (memory load, free disk) fresh while the window is visible.
    const hostTimer = window.setInterval(() => {
      if (!document.hidden) void refresh()
      const cutoff = Date.now() - finishedTaskTTL
      setTaskMap((prev) => pruneFinishedTasks(prev, cutoff))
      for (const [id, updatedAt] of notifiedTasks.current) {
        if (updatedAt < cutoff) notifiedTasks.current.delete(id)
      }
    }, 10000)
    return () => {
      offPing()
      offState()
      offLog()
      offTask()
      document.removeEventListener('visibilitychange', onVisibility)
      window.clearInterval(hostTimer)
    }
  }, [refresh])

  const vms = state?.vms ?? []
  const existingVMNames = new Set(vms.map((v) => v.name))
  const creatingTasks = creatingVMTasks(taskMap, existingVMNames)
  const creatingByName = new Map(creatingTasks.map((tk) => [tk.subject, tk]))
  const creatingItems: { name: string; task?: Task }[] = [
    ...creatingTasks.map((tk) => ({ name: tk.subject, task: tk })),
    ...pendingCreates
      .filter((name) => !existingVMNames.has(name) && !creatingByName.has(name))
      .map((name) => ({ name })),
  ]
  const runningVMCount = vms.filter((v) => (state?.transitions[v.name] ?? v.state) === 'running').length
  const selectedVM = !PAGE_IDS.includes(selected)
    ? vms.find((v) => v.name === selected)
    : undefined
  const selectedCreating = !selectedVM && !PAGE_IDS.includes(selected)
    ? creatingItems.find((item) => item.name === selected)
    : undefined

  useEffect(() => {
    if (!selectedVM) { setDetail(null); return }
    let live = true
    api.GetVMDetail(selectedVM.name)
      .then((d) => { if (live) setDetail(d) })
      .catch(() => { if (live) setDetail(null) })
    return () => { live = false }
  }, [selectedVM?.name, selectedVM?.state, state?.transitions[selectedVM?.name ?? ''], detailRevision, state?.active_runtime?.commit, state?.runtime_capture_supported])

  // Display names (the VM's note, .lemon-unr-note): shown in place of the VM's
  // name in the sidebar and page title; the name itself stays the identifier.
  const [displayNames, setDisplayNames] = useState<Record<string, string>>({})
  const vmNamesKey = vms.map((v) => v.name).join('|')
  useEffect(() => {
    let live = true
    for (const vm of vms) {
      api.GetVMNote(vm.name)
        .then((n) => { if (live) setDisplayNames((m) => ({ ...m, [vm.name]: (n ?? '').trim() })) })
        .catch(() => {})
    }
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [vmNamesKey])

  // Each VM's macOS major version for its icon: the release recorded at
  // creation (.lemon-unr-macos), else a guess from its name or display name.
  const [releases, setReleases] = useState<Record<string, string>>({})
  useEffect(() => {
    let live = true
    for (const vm of vms) {
      api.GetVMMacOS(vm.name)
        .then((r) => { if (live) setReleases((m) => ({ ...m, [vm.name]: (r ?? '').trim() })) })
        .catch(() => {})
    }
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [vmNamesKey])
  const macosMajors: Record<string, number | null> = {}
  for (const vm of vms) macosMajors[vm.name] = macOSMajor(releases[vm.name], vm.name, displayNames[vm.name])

  // Live VM stats are polled by lib/vmStats.ts and read where they are shown
  // (VMPage), so a 3-second tick no longer re-renders the whole App.

  const lastPluginLocalesRef = useRef<typeof pluginUI>(undefined)
  if (lastPluginLocalesRef.current !== pluginUI) {
    lastPluginLocalesRef.current = pluginUI
    setPluginLocales(pluginUI?.locales)
  }
  const locale: Locale = resolveActiveLocale(state?.config.locale, pluginUI?.locales, state?.detected_locale)
  const dir = localeDir(locale)
  useEffect(() => {
    const html = document.documentElement
    html.lang = locale === 'en-XA' ? 'en' : locale
    html.dir = dir
    html.dataset.locale = locale
    const chain = buildFallbackChain(locale, pluginUI?.locales)
    const fontPack = chain
      .map((step) => pluginUI?.locales?.find((p) => p.locale === step))
      .find((p) => p?.fonts && p.fonts.length > 0)
    applyActiveLocaleFonts(fontPack?.fonts)
  }, [locale, dir, pluginUI?.locales])

  useEffect(() => () => { disposeActiveThemeAndLocaleFonts() }, [])
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const pushToast = toasts.push
  useEffect(() => events.onRuntimeWarning((message) => {
    const { summary, code, rawDetail } = parseAppError(message)
    pushToast({
      kind: 'warning',
      title: summary,
      errorCode: code,
      rawDetail,
      detailsLabel: t(locale, 'errRawDetailsToggle'),
      copyDetailsLabel: t(locale, 'errCopyDetails'),
    })
  }), [locale, pushToast])
  const effectiveState = selectedVM ? (state?.transitions[selectedVM.name] ?? selectedVM.state) : ''
  const pending = selectedVM ? (state?.pending_changes[selectedVM.name] ?? []) : []
  const fixedModeSupported = state?.active_runtime?.manifest.capabilities?.some((c) => c.trim().toLowerCase() === 'display-fixed-mode') ?? false
  const diskCacheSupported = state?.active_runtime?.manifest.capabilities?.some((c) => c.trim().toLowerCase() === 'win32-native-aio') ?? false
  const aspectLockSupported = state?.active_runtime?.manifest.capabilities?.some((c) => c.trim().toLowerCase() === 'window-aspect-lock') ?? false
  const hostReady = !!state && state.host.whpx === 'ready' && !!state.active_runtime
  const canSuspend = state?.can_suspend ?? false
  const fullscreenHotkey = state?.config.fullscreen_hotkey_enabled
    ? resolveFullscreenHotkey(state.config.fullscreen_hotkey)
    : undefined

  onTaskRef.current = (task: Task) => {
    if (task.kind === 'app-update' && task.status === 'failed' && !notifiedTasks.current.has(task.id)) {
      notifiedTasks.current.set(task.id, task.updated_at)
      fail(tr('updateFailed'), task.error ?? '')
    }
    // Toast once per finished download; only live events reach here, not the seed list.
    const notify = task.kind === 'installer-download' || task.kind === 'recovery-download' || task.kind === 'image-download' || task.kind === 'runtime-install'
    if (task.status !== 'running' && notify && !notifiedTasks.current.has(task.id)) {
      notifiedTasks.current.set(task.id, task.updated_at)
      const isRuntime = task.kind === 'runtime-install'
      const isRecovery = task.kind === 'recovery-download'
      if (task.status === 'done') {
        if (isRecovery) {
          toasts.push({ kind: 'ok', title: tr('toastOnlineRecoveryAttached', { name: task.subject }) })
          refresh()
        } else {
          toasts.push({ kind: 'ok', title: isRuntime ? tr('toastRuntimeReady', { v: task.result || task.subject }) : tr('toastInstallerReady', { v: task.subject }) })
        }
      } else if (task.status === 'canceled') {
        const wasQueued = task.step.toLowerCase().includes('waiting for another download')
        toasts.push({ kind: 'ok', title: tr(wasQueued ? 'toastQueueCanceled' : 'toastDownloadPaused') })
      } else fail(tr(isRuntime ? 'failRuntime' : isRecovery ? 'failAttachInstaller' : 'failDownload'), task.error ?? '')
    }
    setTaskMap((prev) => upsertTask(prev, task))
  }
  const { task: activeTask, running: runningTasks } = currentTask(taskMap)
  const runtimeTask = Object.values(taskMap)
    .filter((x) => x.kind === 'runtime-install')
    .sort((a, b) => b.updated_at - a.updated_at)[0] ?? null

  const installRuntime = (commit: string) => {
    api.InstallRuntimeOnline(commit).catch((e) => fail(tr('failRuntime'), e))
  }
  const installRuntimeForKind = (kind: string, commit: string) => {
    api.InstallRuntimeOnlineForKind(kind, commit).catch((e) => fail(tr('failRuntime'), e))
  }
  const setChannel = (alpha: boolean) => {
    api.SetRuntimeChannel(alpha ? 'alpha' : 'stable').then(() => refresh()).catch((e) => fail(tr('failGeneric'), e))
  }
  const appChannelSeqRef = useRef(0)
  const appChannelPendingRef = useRef<'stable' | 'alpha' | 'dev' | null>(null)
  const appChannelFlushRef = useRef<Promise<void> | null>(null)
  const appUpdateChannel = state?.config.app_update_channel === 'alpha' || state?.config.app_update_channel === 'dev'
    ? state.config.app_update_channel
    : 'stable'
  const setAppUpdateChannel = async (ch: 'stable' | 'alpha' | 'dev') => {
    const seq = ++appChannelSeqRef.current
    setState((prev) => (prev ? { ...prev, config: { ...prev.config, app_update_channel: ch } } : prev))
    appChannelPendingRef.current = ch
    if (!appChannelFlushRef.current) {
      appChannelFlushRef.current = (async () => {
        while (appChannelPendingRef.current !== null) {
          const target = appChannelPendingRef.current
          appChannelPendingRef.current = null
          await api.SetAppUpdateChannel(target)
        }
      })().finally(() => {
        appChannelFlushRef.current = null
      })
    }
    try {
      await appChannelFlushRef.current
    } catch (e) {
      if (appChannelSeqRef.current === seq) {
        appChannelPendingRef.current = null
        void refresh()
        throw e
      }
      return
    }
    if (appChannelSeqRef.current !== seq) return
    setDismissedUpdate('')
    try { localStorage.removeItem('lemon-unr-update-dismissed') } catch {}
    await refresh()
    try {
      const next = await api.CheckAppUpdate(true)
      if (appChannelSeqRef.current === seq) setAppUpdate(next)
    } catch (e) {
      if (appChannelSeqRef.current === seq) {
        setAppUpdate(null)
        throw e
      }
    }
  }
  const cancelTask = (id: string) => { api.CancelTask(id).catch((e) => fail(tr('failGeneric'), e)) }

  // In-app update: one task per release; its state drives the sidebar capsule
  // and the About page alike.
  const updateTask = appUpdate?.has_update
    ? Object.values(taskMap)
      .filter((x) => x.kind === 'app-update' && x.subject === appUpdate.latest)
      .sort((a, b) => b.updated_at - a.updated_at)[0] ?? null
    : null
  const updatePhase: UpdatePhase = !appUpdate?.has_update ? 'none'
    : updateTask?.status === 'running' ? 'downloading'
      : updateTask?.status === 'done' ? 'ready'
        : updateTask?.status === 'failed' ? 'failed'
          : 'available'
  const [dismissedUpdate, setDismissedUpdate] = useState<string>(() => {
    try { return localStorage.getItem('lemon-unr-update-dismissed') ?? '' } catch { return '' }
  })
  const dismissUpdate = () => {
    if (!appUpdate) return
    setDismissedUpdate(appUpdate.latest)
    try { localStorage.setItem('lemon-unr-update-dismissed', appUpdate.latest) } catch {}
  }
  const [confirmUpdate, setConfirmUpdate] = useState(false)
  const [installingUpdate, setInstallingUpdate] = useState(false)
  const downloadUpdate = () => { api.DownloadAppUpdate().catch((e) => fail(tr('updateFailed'), e)) }
  const runInstallUpdate = () => {
    setConfirmUpdate(false)
    setInstallingUpdate(true)
    api.InstallAppUpdate().catch((e) => {
      setInstallingUpdate(false)
      fail(tr('updateFailed'), e)
    })
  }
  // Restarting leaves VMs running but pauses the host-guest bridges: say so first.
  const installUpdate = () => { if (runningVMCount > 0) setConfirmUpdate(true); else runInstallUpdate() }
  const showUpdateCard = updatePhase !== 'none' && !(updatePhase === 'available' && dismissedUpdate === appUpdate?.latest)

  // One toast after an update restart: the version changed since the last run.
  useEffect(() => {
    const v = state?.app_version
    if (!v || pluginUI === null) return
    try {
      const last = localStorage.getItem('lemon-unr-last-version')
      if (last && last !== v) toasts.push({ kind: 'ok', title: tr('updateDoneToast', { v }) })
      localStorage.setItem('lemon-unr-last-version', v)
    } catch {}
  }, [state?.app_version, pluginUI !== null])
  const importRuntime = async () => {
    try {
      const file = await api.PickFile(tr('importRuntime'), '*.tar.zst;*.zip')
      if (!file) return
      await api.InstallRuntimeArchive(file)
      await refresh()
    } catch (e) {
      if (parseAppError(e).code === 'E_RUNTIME_ACTIVATION') await refresh()
      fail(tr('failRuntime'), e)
    }
  }
  const folderDone = async () => {
    const s = await api.GetState().catch(() => null)
    if (s) setState(s)
    setSetupStage(s?.active_runtime ? null : 'runtime')
  }
  const showSetup = !!state && (state.needs_setup || setupStage === 'runtime')

  // UI Contract v1 read-only document state attributes (§5.1).
  const currentView = showSetup ? 'setup' : selected === OVERVIEW_ID ? 'overview' : selected === FLEET_ID ? 'fleet' : selected === HOST_ID ? 'host' : selected === INSTALLERS_ID ? 'installers' : selected === PLUGINS_ID ? 'plugins' : selected === SETTINGS_ID ? 'settings' : selected === ABOUT_ID ? 'about' : 'vm'
  const isBusyAny = Object.keys(busy).length > 0 || runningTasks > 0
  const hasAnyError = unseenErrors > 0 || !!loadError
  const uiStateRef = useRef<UIStateSnapshot>({
    appearance: theme,
    motion: reducedMotion ? 'reduced' : 'full',
    locale,
    dir,
    view: currentView,
    vmName: selectedVM?.name ?? '',
    vmState: effectiveState,
    busy: isBusyAny,
    hasError: hasAnyError,
    sidebarCollapsed: !sidebarOpen,
    safeMode: !!state?.safe_mode,
    vms: vms.map((v) => ({ name: v.name, state: state?.transitions[v.name] ?? v.state })),
  })
  uiStateRef.current = {
    appearance: theme,
    motion: reducedMotion ? 'reduced' : 'full',
    locale,
    dir,
    view: currentView,
    vmName: selectedVM?.name ?? '',
    vmState: effectiveState,
    busy: isBusyAny,
    hasError: hasAnyError,
    sidebarCollapsed: !sidebarOpen,
    safeMode: !!state?.safe_mode,
    vms: vms.map((v) => ({ name: v.name, state: state?.transitions[v.name] ?? v.state })),
  }
  useEffect(() => {
    const el = document.documentElement
    el.dataset.view = currentView
    el.dataset.vmState = effectiveState || 'none'
    el.dataset.busy = String(isBusyAny)
    el.dataset.hasError = String(hasAnyError)
    el.dataset.sidebarCollapsed = String(!sidebarOpen)
    el.dataset.safeMode = String(!!state?.safe_mode)
    notifyInteractiveThemeState(uiStateRef.current)
  }, [currentView, effectiveState, isBusyAny, hasAnyError, sidebarOpen, state?.safe_mode, locale, dir, theme, reducedMotion])

  // Apply active theme pack (zero extra CSS for builtin default theme, §5.1 & §8.1).
  useEffect(() => {
    api.GetActiveTheme().then(setActiveThemePayload).catch(() => {})
    api.GetPluginUIContributions().then(setPluginUI).catch(() => {})
  }, [themeRevision, state?.safe_mode])

  useEffect(() => {
    void applyActiveTheme(
      activeThemePayload,
      theme,
      () => uiStateRef.current,
      {
        toggleSidebar,
        openSettings: () => setSelected(SETTINGS_ID),
        focusVMWindow: (vmName) => { void api.FocusVMWindow(vmName).catch(() => {}) },
      },
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeThemePayload, theme])

  const openLogs = (tab: LogTab = 'app') => {
    setLogTab(tab)
    setLogsOpen(true)
    setUnseenErrors(0)
  }

  const toggleLogs = () => {
    setLogsOpen((o) => !o)
    setUnseenErrors(0)
  }

  const loadVMLog = async (serial: boolean, name = selectedVM?.name) => {
    if (!name) return
    try {
      const text = await api.ReadVMLogs(name, serial)
      if (serial) setSerialLog(text)
      else setQemuLog(text)
    } catch (e) {
      if (serial) setSerialLog(errText(e))
      else setQemuLog(errText(e))
    }
  }

  const loadSerial = (name?: string) => loadVMLog(true, name)
  const loadQemu = (name?: string) => loadVMLog(false, name)

  const fail = (title: string, e: unknown) => {
    const parsed = parseAppError(e)
    toasts.push({
      kind: 'error',
      title: parsed.code === 'E_RUNTIME_ACTIVATION' ? tr('runtimeActivationFailed') : title,
      description: parsed.summary,
      errorCode: parsed.code,
      rawDetail: parsed.rawDetail,
      detailsLabel: tr('errRawDetailsToggle'),
      copyDetailsLabel: tr('errCopyDetails'),
      action: { label: tr('viewLogs'), onClick: () => {
        setLogResetRequest((request) => request + 1)
        openLogs('app')
      } },
    })
  }

  const activeVMBusy = (name: string): VMAction | undefined => {
    const ops = busyOpsRef.current.get(name)
    if (!ops || ops.size === 0) return undefined
    let latest: VMAction | undefined
    for (const act of ops.values()) latest = act
    return latest
  }

  const syncBusyState = () => {
    const next: Record<string, VMAction> = Object.create(null)
    for (const [vmName, ops] of busyOpsRef.current) {
      let latest: VMAction | undefined
      for (const act of ops.values()) latest = act
      if (latest) next[vmName] = latest
    }
    setBusy(next)
  }

  const beginVMBusy = (name: string, action: VMAction): number | null => {
    const ops = busyOpsRef.current.get(name)
    if (ops && ops.size > 0) {
      if (action !== 'forceStop') return null
      for (const act of ops.values()) {
        if (act === 'forceStop') return null
      }
    }
    const token = ++nextBusyTokenRef.current
    const vmOps = ops ?? new Map<number, VMAction>()
    vmOps.set(token, action)
    busyOpsRef.current.set(name, vmOps)
    syncBusyState()
    return token
  }

  const endVMBusy = (name: string, token: number) => {
    const ops = busyOpsRef.current.get(name)
    if (!ops || !ops.delete(token)) return
    if (ops.size === 0) busyOpsRef.current.delete(name)
    syncBusyState()
  }

  const runVMAction = async (name: string, action: VMAction, fn: () => Promise<void>, okTitle?: string) => {
    const token = beginVMBusy(name, action)
    if (token === null) return
    try {
      await fn()
      if (okTitle) toasts.push({ kind: 'ok', title: okTitle })
      await refresh()
    } catch (e) {
      fail(tr(failKey[action]), e)
    } finally {
      endVMBusy(name, token)
    }
  }

  // Paste as keystrokes: the backend refuses text a US keyboard can't type
  // (ErrNotTypeable in type_flow.go), which gets a message of its own.
  const typeInto = async (name: string, fn: () => Promise<number>) => {
    const token = beginVMBusy(name, 'type')
    if (token === null) return
    try {
      const n = await fn()
      toasts.push({ kind: 'ok', title: tr('toastTyped', { n }) })
    } catch (e) {
      if (errText(e).includes('not typeable')) {
        toasts.push({ kind: 'error', title: tr('failType'), description: tr('typeUntypeable') })
      } else {
        fail(tr('failType'), e)
      }
    } finally {
      endVMBusy(name, token)
    }
  }

  const attachInstaller = async (name: string, running: boolean) => {
    try {
      const cached = (await api.ListInstallers()) ?? []
      const hasCached = cached.some(
        (x) => !x.partial && (x.kind === 'offline' || x.kind === 'online' || /\.(img|dmg)$/i.test(x.name)),
      )
      let picked = ''
      if (!hasCached) {
        picked = await api.PickFile(tr('pickRecoveryTitle'), '*.img;*.dmg')
        if (!picked) {
          setOnlineRecoveryTarget(name)
          return
        }
      }
      const token = beginVMBusy(name, 'attachInstaller')
      if (token === null) return
      try {
        const fileName = await api.AttachInstaller(name, picked)
        toasts.push({
          kind: 'ok',
          title: tr(running ? 'toastInstallerAttachedNextStart' : 'toastInstallerAttached', { name: fileName }),
        })
        await refresh()
      } finally {
        endVMBusy(name, token)
      }
    } catch (e) {
      fail(tr('failAttachInstaller'), e)
    }
  }

  const vmSupportsSuspend = (name: string) => {
    const vm = vms.find((v) => v.name === name)
    if (vm?.driver_id && vm.driver_id !== 'builtin.driver.reims-macos') {
      return (vm.capabilities ?? []).includes('suspend')
    }
    return canSuspend
  }

  const onVMActionFor = (name: string, action: VMAction, isRunning: boolean) => {
    if (!vmSupportsSuspend(name) && (action === 'suspend' || action === 'resume')) return
    const activeBusy = activeVMBusy(name)
    if (
      activeBusy
      && action !== 'openFolder'
      && action !== 'openSharedFolder'
      && action !== 'exportDiagnostics'
      && (action !== 'forceStop' || activeBusy === 'forceStop')
    ) {
      return
    }
    switch (action) {
      case 'start': return runVMAction(name, action, () => api.StartVM(name))
      case 'pause': return runVMAction(name, action, () => api.PauseVM(name), tr('toastPaused', { name }))
      case 'unpause': return runVMAction(name, action, () => api.UnpauseVM(name), tr('toastUnpaused', { name }))
      case 'suspend': return runVMAction(name, action, () => api.SuspendVM(name), tr('toastSuspended', { name }))
      case 'resume': return runVMAction(name, action, () => api.ResumeVM(name), tr('toastResumed', { name }))
      case 'discardSuspend': return setDiscardSuspendTarget(name)
      case 'focus': return api.FocusVMWindow(name).catch((e) => fail(tr('failFocus'), e))
      case 'fullscreen':
        return runVMAction(name, action, async () => {
          const isFullscreen = await api.ToggleVMFullscreen(name)
          refreshVMStats(name, { window_fullscreen: isFullscreen })
        })
      case 'screenshot': return runVMAction(name, action, () => api.CopyVMScreenshot(name), tr('toastScreenshotCopied'))
      case 'stop': return runVMAction(name, action, () => api.StopVM(name, false), tr('toastStopped', { name }))
      case 'forceStop': return runVMAction(name, action, () => api.StopVM(name, true), tr('toastStopped', { name }))
      case 'restart': return runVMAction(name, action, () => api.RestartVM(name))
      case 'eject': return runVMAction(name, action, () => api.EjectInstaller(name), tr('toastEjected'))
      case 'finishInstall': return runVMAction(name, action, () => api.FinishInstall(name), tr(isRunning ? 'toastExitRecoveryNextStart' : 'toastInstallFinished'))
      case 'enterRecovery': return runVMAction(name, action, () => api.EnterRecovery(name), tr(isRunning ? 'toastEnterRecoveryNextStart' : 'toastEnterRecovery'))
      case 'attachInstaller': return attachInstaller(name, isRunning)
      case 'attachGuestTools': return runVMAction(name, action, () => api.AttachGuestTools(name), tr(isRunning ? 'toastGuestToolsAttachedNextStart' : 'toastGuestToolsAttached'))
      case 'attachAndRestartGuestTools': return (async () => {
        const token = beginVMBusy(name, action)
        if (token === null) return
        try {
          await api.AttachGuestTools(name)
          await refresh()
        } catch (e) {
          fail(tr('failGuestTools'), e)
          endVMBusy(name, token)
          return
        }
        try {
          await api.RestartVM(name)
          await refresh()
        } catch (e) {
          fail(tr('failRestart'), e)
          await refresh()
        } finally {
          endVMBusy(name, token)
        }
      })()
      case 'detachGuestTools': return runVMAction(name, action, () => api.DetachGuestTools(name), tr(isRunning ? 'toastGuestToolsDetachedNextStart' : 'toastGuestToolsDetached'))
      case 'openSharedFolder':
        return api.OpenSharedFolder(name).catch((e) => fail(tr('failOpenFolder'), e))
      case 'upgradeNVMe':
        return runVMAction(name, action, () => api.UpgradeDiskToNVMe(name), tr(isRunning ? 'toastNVMeNextStart' : 'toastNVMeReady'))
      case 'exportDiagnostics':
        return void handleExportDiagnostics(name)
      case 'cloneVM':
        return setCloneSource(name)
      case 'type': return typeInto(name, () => api.TypeClipboard(name))
      case 'sendText': return setSendTextTarget(name)
      case 'openFolder':
        return api.OpenVMFolder(name).catch((e) => fail(tr('failOpenFolder'), e))
      case 'delete': return setDeleteTarget(name)
    }
  }

  const onVMAction = (action: VMAction) => {
    if (!selectedVM) return
    return onVMActionFor(selectedVM.name, action, selectedVM.state === 'running' || selectedVM.state === 'paused')
  }

  const handleExportDiagnostics = async (targetName?: string) => {
    if (diagExportingRef.current) return
    const resolved = targetName !== undefined ? targetName : (selectedVM?.name ?? '')
    diagExportingRef.current = true
    setDiagExporting(true)
    try {
      const result = await api.ExportDiagnostics(resolved)
      setDiagResult(result)
    } catch (e) {
      fail(tr('failExportDiagnostics'), e)
    } finally {
      diagExportingRef.current = false
      setDiagExporting(false)
    }
  }

  const handleCopyDiagnosticsFile = async () => {
    if (!diagResult || diagCopyingFile) return
    setDiagCopyingFile(true)
    try {
      await api.CopyDiagnosticsFile(diagResult.path)
      toasts.push({ kind: 'ok', title: tr('toastDiagFileCopied') })
    } catch (e) {
      fail(tr('failCopyDiagnosticsFile'), e)
    } finally {
      setDiagCopyingFile(false)
    }
  }

  const handleRevealDiagnosticsFile = async () => {
    if (!diagResult || diagRevealingFile) return
    setDiagRevealingFile(true)
    try {
      await api.RevealDiagnosticsFile(diagResult.path)
    } catch (e) {
      fail(tr('failOpenFolder'), e)
    } finally {
      setDiagRevealingFile(false)
    }
  }

  const openVMSettings = (name: string, prefetched?: VMDetail | null) => {
    const seq = ++settingsLoadSeq.current
    if (prefetched && prefetched.name === name) {
      setSettingsDetail(prefetched)
      return
    }
    api.GetVMDetail(name)
      .then((d) => {
        if (settingsLoadSeq.current === seq) setSettingsDetail(d)
      })
      .catch((e) => fail(tr('failGeneric'), e))
  }

  const refreshSettingsDetail = () => {
    refresh()
    if (!settingsDetail) return
    const targetName = settingsDetail.name
    api.GetVMDetail(targetName)
      .then((d) => setSettingsDetail((prev) => (prev?.name === targetName ? d : prev)))
      .catch(() => {})
  }

  const onSidebarContextAction = (name: string, action: VMAction | 'settings') => {
    const vm = vms.find((v) => v.name === name)
    const st = state?.transitions[name] ?? vm?.state ?? 'stopped'
    if (action === 'settings') {
      if (st === 'suspended' || st === 'suspending' || st === 'resuming') return
      openVMSettings(name, detail?.name === name ? detail : null)
      return
    }
    onVMActionFor(name, action, st === 'running' || st === 'paused')
  }

  // The state's own main action (Start, Wake while paused, Resume while suspended, or Show Window while running), shared by
  // Ctrl+Enter and a double-click in the sidebar.
  const primaryAction = (name: string) => {
    const vm = vms.find((v) => v.name === name)
    if (!vm || activeVMBusy(name)) return
    const st = state?.transitions[name] ?? vm.state
    if (st === 'stopped') onVMActionFor(name, 'start', false)
    else if (st === 'paused') onVMActionFor(name, 'unpause', true)
    else if (st === 'suspended') onVMActionFor(name, 'resume', false)
    else if (st === 'running') onVMActionFor(name, 'focus', true)
  }

  const confirmDelete = (keepFiles: boolean) => {
    const name = deleteTarget
    setDeleteTarget(null)
    if (name) runVMAction(name, 'delete', () => api.DeleteVM(name, keepFiles), tr('toastDeleted', { name }))
  }

  const confirmDiscardSuspend = () => {
    const name = discardSuspendTarget
    setDiscardSuspendTarget(null)
    if (name) runVMAction(name, 'discardSuspend', () => api.DiscardSuspend(name), tr('toastDiscardSuspend', { name }))
  }

  const confirmOnlineRecovery = () => {
    const name = onlineRecoveryTarget
    setOnlineRecoveryTarget(null)
    if (!name) return
    api.DownloadAndAttachOnlineRecovery(name, 'latest')
      .then(() => toasts.push({ kind: 'ok', title: tr('toastOnlineRecoveryStarted') }))
      .catch((e) => fail(tr('failAttachInstaller'), e))
  }

  const confirmClone = (cloneName: string) => {
    const src = cloneSource
    setCloneSource(null)
    if (!src) return
    runVMAction(src, 'cloneVM', async () => {
      await api.CloneVMCoW(src, cloneName)
      setSelected(cloneName)
    }, tr('toastCloned', { name: cloneName }))
  }

  const openWizard = () => {
    const hasAnyRuntime = !!state?.active_runtime || !!state?.active_runtimes?.['qemu-virtio']
    if (!hasAnyRuntime) {
      setSelected(HOST_ID)
      toasts.push({ kind: 'error', title: tr('noRuntimeAlert') })
      return
    }
    setWizardDraft(null)
    setShowWizard(true)
  }

  const openWizardWithInstaller = (item: CachedInstaller) => {
    if (!state?.active_runtime) {
      setSelected(HOST_ID)
      toasts.push({ kind: 'error', title: tr('noRuntimeAlert') })
      return
    }
    const existing = new Set((state.vms ?? []).map((v) => v.name.toLowerCase()))
    let defaultName = 'macos-tahoe'
    for (let i = 2; existing.has(defaultName.toLowerCase()); i++) {
      defaultName = `macos-tahoe-${i}`
    }
    const isOffline = item.kind === 'offline'
    const graphics = state.host.recommended_gpu ? 'reims-vgpu' : 'vmware-svga'
    setWizardDraft({
      step: 1,
      opts: {
        name: defaultName,
        dir: '',
        source_mode: 'installer',
        macos: '',
        offline: false,
        installer: item.path,
        cpus: state.host.logical_cpus >= 12 ? 8 : 4,
        memory: `${recommendedMemoryGB(state.host)}G`,
        disk_size: '128G',
        disk_mode: 'copy',
        disk_controller: 'nvme',
        graphics,
        gpu: state.host.recommended_gpu?.vulkan_icd ?? 'auto',
        ...initialWizardResolution(state.host, fixedModeSupported, graphics),
        displays: 1,
        borderless: false,
        capture: false,
        audio: true,
        network: !isOffline,
        network_mode: isOffline ? 'off' : 'nat',
        ssh_port: 0,
        logs: true,
        guest_lang: defaultGuestLang(locale),
        start: true,
      },
    })
    setShowWizard(true)
  }

  const openWizardWithMarketImage = (item: CachedOSImage) => {
    if (!state) return
    const isAndroid = item.os_kind === 'android'
    const slug = `${item.distro || item.os_kind}${item.version ? `-${item.version}` : ''}`
      .toLowerCase()
      .replace(/[^a-z0-9._-]+/g, '-')
      .replace(/^-+|-+$/g, '') || (isAndroid ? 'android-vm' : 'linux-vm')
    const graphics = state.host.recommended_gpu ? 'reims-vgpu' : 'vmware-svga'
    setWizardDraft({
      step: 1,
      driverID: isAndroid ? 'builtin.driver.qemu-android' : 'builtin.driver.qemu-linux',
      linuxISOPath: item.path,
      suggestedName: slug,
      opts: {
        name: slug,
        dir: '',
        source_mode: 'installer',
        macos: '',
        offline: false,
        installer: '',
        cpus: 4,
        memory: '4G',
        disk_size: isAndroid ? '32G' : '40G',
        disk_mode: 'copy',
        disk_controller: 'nvme',
        graphics,
        gpu: state.host.recommended_gpu?.vulkan_icd ?? 'auto',
        ...initialWizardResolution(state.host, fixedModeSupported, graphics),
        displays: 1,
        borderless: false,
        capture: false,
        audio: true,
        network: true,
        ssh_port: 0,
        logs: true,
        guest_lang: defaultGuestLang(locale),
        start: true,
      },
    })
    setShowWizard(true)
  }

  // The wizard closes as soon as the create starts; progress shows in the sidebar,
  // main view, and status bar. On failure or cancel the toast offers returning to the wizard.
  const submitCreate = (payload: CreateOpts, draft: WizardDraft, provision?: ProvisionRequest) => {
    setShowWizard(false)
    setWizardDraft(null)
    const name = payload.name
    const hasDownload = payload.source_mode === 'offline' || payload.source_mode === 'apple'
    const startAfterProvision = !!payload.start
    const createPayload = provision ? { ...payload, start: false } : payload
    setPendingCreates((prev) => (prev.includes(name) ? prev : [...prev, name]))
    setSelected(name)
    api.CreateVM(createPayload)
      .then(async () => {
        toasts.push({ kind: 'ok', title: tr('toastCreated', { name }) })
        setSelected(name)
        if (provision) {
          try {
            await api.PrepareVMProvision(name, provision)
          } catch (err) {
            fail(tr('failProvision'), err)
            return refresh()
          }
          if (startAfterProvision) {
            try {
              await api.StartVM(name)
            } catch (err) {
              fail(tr('failStart'), err)
            }
          }
        }
        return refresh()
      })
      .catch((e) => {
        void refresh()
        if (/\bcontext canceled\b/i.test(errText(e))) {
          toasts.push({
            kind: 'ok',
            title: tr('toastCreateCanceled', { name }),
            description: hasDownload ? tr('toastCreateCanceledPartial') : undefined,
            action: { label: tr('backToEdit'), onClick: () => { setWizardDraft(draft); setShowWizard(true) } },
          })
          return
        }
        const parsed = parseAppError(e)
        toasts.push({
          kind: 'error',
          title: tr('failCreate', { name }),
          description: parsed.summary,
          errorCode: parsed.code,
          rawDetail: parsed.rawDetail,
          detailsLabel: tr('errRawDetailsToggle'),
          copyDetailsLabel: tr('errCopyDetails'),
          action: { label: tr('backToEdit'), onClick: () => { setWizardDraft(draft); setShowWizard(true) } },
        })
      })
      .finally(() => {
        setPendingCreates((prev) => prev.filter((item) => item !== name))
      })
  }

  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      toasts.push({ kind: 'ok', title: tr('toastCopied') })
    } catch (e) {
      fail(tr('failGeneric'), e)
    }
  }

  const setLang = async (l: Locale) => {
    await api.SetLocale(l)
    refresh()
  }

  // Global shortcuts (docs/design-guidelines.md §6). Dialogs own the keyboard while open.
  const shortcutRef = useRef<(e: KeyboardEvent) => void>(() => {})
  shortcutRef.current = (e: KeyboardEvent) => {
    if (e.defaultPrevented) return
    if (!e.ctrlKey || e.altKey || e.metaKey) return
    if (showSetup || showWizard || showSettings || affinityTarget || deleteTarget || discardSuspendTarget || sendTextTarget || cloneSource || onlineRecoveryTarget || confirmUpdate) return
    if (hasVisibleDialog() || document.querySelector('[data-shortcut-capturing="true"]')) return
    const k = e.key.toLowerCase()
    if (k === 'k' && !showSetup) { e.preventDefault(); setCmdOpen((o) => !o) }
    else if (k === 'n') { e.preventDefault(); openWizard() }
    else if (k === ',' && detail && effectiveState !== 'suspended' && effectiveState !== 'suspending' && effectiveState !== 'resuming') { e.preventDefault(); openVMSettings(detail.name, detail) }
    else if (k === 'l') { e.preventDefault(); toggleLogs() }
    else if (k === 'b' && !showSetup) { e.preventDefault(); toggleSidebar() }
    else if (k === 'enter' && selectedVM && !e.shiftKey) { e.preventDefault(); primaryAction(selectedVM.name) }
  }
  useEffect(() => {
    const h = (e: KeyboardEvent) => shortcutRef.current(e)
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [])

  // Tray menu: "Show in Lemon-UNR" selects that VM; "New VM…" opens the wizard.
  // The backend has already brought the window to the front.
  const openWizardRef = useRef(openWizard)
  openWizardRef.current = openWizard
  const dndNoticeRef = useRef<(n: import('./wails').DnDNotice) => void>(() => {})
  dndNoticeRef.current = (n) => {
    if (n.error) {
      fail(tr('failGuestTools'), n.error)
      return
    }
    const names = n.names ?? []
    if (names.length === 0) return
    if (n.direction === 'to_guest') {
      if (n.destination === 'desktop') {
        const title = names.length === 1
          ? tr('toastDnDDesktopOne', { name: names[0] })
          : tr('toastDnDDesktopMany', { n: names.length })
        toasts.push({ kind: 'ok', title })
      } else {
        const title = names.length === 1
          ? tr('toastDnDShareOne', { name: names[0] })
          : tr('toastDnDShareMany', { n: names.length })
        toasts.push({ kind: 'ok', title })
      }
      return
    }
    if (n.direction === 'to_host') {
      if (n.destination === 'ole') {
        const title = names.length === 1
          ? tr('toastDnDToHostOne', { name: names[0] })
          : tr('toastDnDToHostMany', { n: names.length })
        toasts.push({ kind: 'ok', title })
      } else {
        const title = tr(n.clipboard ? 'toastDnDToHostFallbackClip' : 'toastDnDToHostFallback', {
          n: names.length,
          dest: n.destination || 'Desktop',
        })
        toasts.push({ kind: 'ok', title })
      }
    }
  }
  useEffect(() => {
    const offSelect = events.onTraySelectVM((name) => { setSelected(name) })
    const offNew = events.onTrayNewVM(() => { openWizardRef.current() })
    const offDiscard = events.onTrayDiscardSuspend((name) => {
      setSelected(name)
      setDiscardSuspendTarget(name)
    })
    const offDnD = events.onDnDNotice((n) => { dndNoticeRef.current(n) })
    return () => { offSelect(); offNew(); offDiscard(); offDnD() }
  }, [])

  // Native Wails file drag-and-drop delivery into the selected VM's shared folder.
  const dropTargetRef = useRef<{ name: string; ready: boolean }>({ name: '', ready: false })
  dropTargetRef.current = {
    name: selectedVM?.name ?? '',
    ready: !!selectedVM && !!detail && !detail.has_installer && !detail.recovery_mode,
  }
  useEffect(() => {
    let depth = 0
    const onEnter = (e: DragEvent) => {
      if (!dropTargetRef.current.ready) return
      if (e.dataTransfer?.types?.includes('Files')) { depth++; setDropping(true) }
    }
    const onLeave = () => {
      depth = Math.max(0, depth - 1)
      if (depth === 0) setDropping(false)
    }
    const onDropEnd = () => { depth = 0; setDropping(false) }
    window.addEventListener('dragenter', onEnter)
    window.addEventListener('dragleave', onLeave)
    window.addEventListener('drop', onDropEnd)
    OnFileDrop((_x, _y, paths) => {
      depth = 0
      setDropping(false)
      const cur = dropTargetRef.current
      if (!cur.ready || !cur.name || !paths || paths.length === 0) return
      api.DeliverPathsToGuest(cur.name, paths)
        .then((delivered) => {
          if (!delivered || delivered.length === 0) return
          if (delivered.length === 1) toasts.push({ kind: 'ok', title: tr('toastFileDelivered', { name: delivered[0] }) })
          else toasts.push({ kind: 'ok', title: tr('toastFilesDelivered', { n: delivered.length }) })
        })
        .catch((e) => fail(tr('failGuestTools'), e))
    }, true)
    return () => {
      window.removeEventListener('dragenter', onEnter)
      window.removeEventListener('dragleave', onLeave)
      window.removeEventListener('drop', onDropEnd)
      OnFileDropOff()
    }
  }, [])

  return (
    <TooltipProvider>
      <div className="app-shell rg-p-shell">
        <header className="titlebar rg-p-titlebar" onDoubleClick={() => WindowToggleMaximise()}>
          {showSetup || !state ? (
            <div className="brand rg-p-brand">
              <img className="brand-mark" src="/logo.svg" alt="" aria-hidden="true" />
              Lemon-UNR
            </div>
          ) : (
            <TitleMenus
              locale={locale}
              sidebarOpen={sidebarOpen}
              onToggleSidebar={toggleSidebar}
              logsOpen={logsOpen}
              onToggleLogs={toggleLogs}
              themeMode={effectiveThemeMode}
              canLight={canLight}
              canDark={canDark}
              onThemeMode={setThemeMode}
              vm={selectedVM ? {
                name: selectedVM.name,
                state: effectiveState,
                busy: Object.prototype.hasOwnProperty.call(busy, selectedVM.name),
                graphics: detail?.name === selectedVM.name ? detail.graphics : undefined,
                canSuspend,
              } : null}
              fullscreenHotkey={fullscreenHotkey}
              onNewVM={openWizard}
              onVMAction={onVMAction}
              onVMSettings={() => { if (detail && effectiveState !== 'suspended') openVMSettings(detail.name, detail) }}
              onVMDelete={() => { if (selectedVM) setDeleteTarget(selectedVM.name) }}
              onNavigate={setSelected}
              onOpenURL={(url) => { api.OpenURL(url).catch((e) => fail(tr('failGeneric'), e)) }}
              appVersion={state.app_version}
            />
          )}
          <div className="titlebar-right" onDoubleClick={(e) => e.stopPropagation()}>
            {canLight && canDark && (
              <Tip label={tr(theme === 'light' ? 'themeSwitchDark' : 'themeSwitchLight')}>
                <button
                  type="button"
                  className="theme-toggle"
                  aria-label={tr(theme === 'light' ? 'themeSwitchDark' : 'themeSwitchLight')}
                  onClick={toggleTheme}
                >
                  {theme === 'light' ? <Moon size={14} aria-hidden="true" /> : <Sun size={14} aria-hidden="true" />}
                </button>
              </Tip>
            )}
            <div className="win-controls">
              <button type="button" className="win-btn" aria-label={tr('minimize')} onClick={() => WindowMinimise()}><Minus size={14} aria-hidden="true" /></button>
              <button type="button" className="win-btn" aria-label={tr('maximize')} onClick={() => WindowToggleMaximise()}><Square size={12} aria-hidden="true" /></button>
              <button type="button" className="win-btn close" aria-label={tr('closeWindow')} onClick={() => api.RequestClose()}><X size={15} aria-hidden="true" /></button>
            </div>
          </div>
        </header>

        {state?.safe_mode && (
          <div className="safe-mode-banner" role="status">
            <span>{tr('safeModeBanner')}</span>
            <button type="button" className="link-btn" onClick={() => setSelected(PLUGINS_ID)}>
              {tr('safeModeManagePlugins')}
            </button>
          </div>
        )}

        {showSetup && state ? (
          <Suspense fallback={null}>
          <Setup
            locale={locale}
            locales={pluginUI?.locales}
            state={state}
            stage={state.needs_setup ? 'folder' : 'runtime'}
            runtimeTask={runtimeTask}
            onLocale={setLang}
            onPluginsChanged={() => setThemeRevision((r) => r + 1)}
            onFolderDone={folderDone}
            onFinish={() => setSetupStage(null)}
            onError={fail}
            onChannel={setChannel}
            onInstallRuntime={installRuntime}
            onCancelTask={cancelTask}
            onImportRuntime={importRuntime}
          />
          </Suspense>
        ) : (
        <div className={`workspace rg-p-workspace${sidebarOpen ? '' : ' sidebar-hidden'}`}>
          {sidebarOpen && <div className="sidebar-backdrop" aria-hidden="true" onClick={toggleSidebar} />}
          <Sidebar
            locale={locale}
            vms={vms}
            transitions={state?.transitions ?? {}}
            busyActions={busy}
            selected={selected}
            hostReady={hostReady}
            memoryLoadPct={state?.host.memory_load_pct ?? 0}
            canSuspend={canSuspend}
            onSelect={(id) => {
              setSelected(id)
              if (sidebarOpen && window.matchMedia('(max-width: 768px)').matches) {
                toggleSidebar()
              }
            }}
            displayNames={displayNames}
            macosMajors={macosMajors}
            pinnedVMs={pinnedVMs}
            onTogglePinVM={togglePinVM}
            onActivate={primaryAction}
            onNew={openWizard}
            onVMContextAction={onSidebarContextAction}
            downloading={Object.values(taskMap).some((tk) => isActiveInstallerTask(tk) || (isMarketImageTask(tk) && tk.status === 'running'))}
            safeMode={state?.safe_mode}
            updateDot={!!appUpdate?.has_update}
            creatingVMs={creatingItems.map((item) => ({ name: item.name, percent: item.task?.percent ?? -1 }))}
            updateCard={showUpdateCard ? (
              <UpdateCapsule
                locale={locale}
                phase={installingUpdate ? 'ready' : updatePhase}
                latest={appUpdate?.latest ?? ''}
                task={updateTask}
                onOpen={() => setSelected(ABOUT_ID)}
                onDownload={downloadUpdate}
                onCancel={() => { if (updateTask) cancelTask(updateTask.id) }}
                onInstall={installUpdate}
                onDismiss={dismissUpdate}
              />
            ) : null}
          />

          <main className="main rg-p-main">
            {state && (
              <StudioTopBar
                locale={locale}
                pageTitle={
                  selectedVM
                    ? (displayNames[selectedVM.name] || selectedVM.name)
                    : selectedCreating
                      ? selectedCreating.name
                      : selected === OVERVIEW_ID
                        ? tr('navOverview')
                        : selected === FLEET_ID
                          ? tr('navFleet')
                          : selected === INSTALLERS_ID
                            ? tr('navInstallers')
                            : selected === PLUGINS_ID
                              ? tr('navPlugins')
                              : selected === SETTINGS_ID
                                ? tr('navSettings')
                                : selected === ABOUT_ID
                                  ? tr('settingsAbout')
                                  : tr('navRuntimes')
                }
                backToFleet={selectedVM || selectedCreating ? () => setSelected(FLEET_ID) : undefined}
                vmOsKind={selectedVM ? (selectedVM.os_kind || 'macos') : undefined}
                hostReady={hostReady}
                runningCount={runningVMCount}
                palette={palette}
                pluginThemeActive={!!activeThemePayload?.theme_id && activeThemePayload.theme_id !== 'builtin.theme.default'}
                onSelectPalette={selectPalette}
                onOpenCommand={() => setCmdOpen(true)}
                onToggleLocale={() => void setLang(locale.toLowerCase().startsWith('zh') ? 'en-US' : 'zh-CN')}
                onRefresh={() => refresh(true)}
                onOpenHost={() => setSelected(HOST_ID)}
              />
            )}
            <div className="scroll">
              <Suspense fallback={null}>
              {!state ? (
                <div className="page">
                  {loadError ? <div className="notice notice-error">{loadError}</div> : <span className="muted">…</span>}
                </div>
              ) : selected === OVERVIEW_ID ? (
                <OverviewPage
                  locale={locale}
                  state={state}
                  summaries={vmSummaries}
                  transitions={state.transitions ?? {}}
                  tasks={Object.values(taskMap)}
                  onNavigate={setSelected}
                  onSelectVM={(name) => setSelected(name)}
                  onNewVM={openWizard}
                  onImportVM={openWizard}
                  onVMAction={onSidebarContextAction}
                  onOpenLogs={() => openLogs('app')}
                />
              ) : selected === FLEET_ID ? (
                <VMFleetPage
                  locale={locale}
                  summaries={vmSummaries}
                  drivers={drivers}
                  creatingVMs={creatingItems.map((item) => ({ name: item.name, percent: item.task?.percent ?? -1 }))}
                  transitions={state.transitions ?? {}}
                  busyActions={busy}
                  canSuspend={canSuspend}
                  pinnedVMs={pinnedVMs}
                  onTogglePinVM={togglePinVM}
                  onSelectVM={(name) => setSelected(name)}
                  onNewVM={openWizard}
                  onImportVM={openWizard}
                  onAction={onSidebarContextAction}
                />
              ) : selected === INSTALLERS_ID ? (
                <InstallersPage
                  locale={locale}
                  host={state.host}
                  tasks={Object.values(taskMap)}
                  onCreateWithInstaller={openWizardWithInstaller}
                  onCreateWithMarketImage={openWizardWithMarketImage}
                  onError={fail}
                  onToast={(title) => toasts.push({ kind: 'ok', title })}
                />
              ) : selected === PLUGINS_ID ? (
                <PluginsPage
                  locale={locale}
                  appearance={theme}
                  safeMode={state.safe_mode}
                  onRefresh={refresh}
                  onError={fail}
                  onThemeChanged={() => setThemeRevision((r) => r + 1)}
                  onLocaleSwitch={(l) => void setLang(l)}
                />
              ) : selectedCreating ? (
                <CreatingVMView
                  locale={locale}
                  name={selectedCreating.name}
                  task={selectedCreating.task}
                  onCancel={cancelTask}
                  onViewLogs={() => openLogs('app')}
                />
              ) : selectedVM ? (
                <VMPage
                  locale={locale}
                  name={selectedVM.name}
                  displayName={displayNames[selectedVM.name] ?? ''}
                  onDisplayNameSaved={(n) => setDisplayNames((m) => ({ ...m, [selectedVM.name]: n }))}
                  macosMajor={macosMajors[selectedVM.name] ?? null}
                  state={effectiveState}
                  canSuspend={canSuspend}
                  guideActive={state.active_guides?.includes(selectedVM.name) ?? false}
                  installGuideEnabled={!!state.install_guide_enabled}
                  detail={detail}
                  host={state.host}
                  pending={pending}
                  busyAction={Object.prototype.hasOwnProperty.call(busy, selectedVM.name) ? busy[selectedVM.name] : undefined}
                  exportingDiagnostics={diagExporting}
                  onAction={onVMAction}
                  onSettings={() => { if (detail) openVMSettings(detail.name, detail) }}
                  onOpenAffinity={() => setAffinityTarget(selectedVM.name)}
                  onDelete={() => setDeleteTarget(selectedVM.name)}
                  onViewLogs={() => { openLogs('serial'); loadSerial() }}
                  onCopy={copy}
                  onTypeText={(text) => typeInto(selectedVM.name, () => api.TypeText(selectedVM.name, text))}
                  onToggleBorderless={(enabled) => {
                    api.ToggleBorderless(selectedVM.name, enabled)
                      .then(() => {
                        toasts.push({ kind: 'ok', title: tr(effectiveState === 'running' ? 'toastBorderlessNextStart' : 'toastBorderlessUpdated') })
                        return refresh()
                      })
                      .catch((e) => fail(tr('failGeneric'), e))
                  }}
                  onTogglePreventSleep={(enabled) => {
                    api.SetGuestPreventSleep(selectedVM.name, enabled)
                      .then(() => {
                        toasts.push({ kind: 'ok', title: tr(enabled ? 'toastPreventSleepOn' : 'toastPreventSleepOff') })
                        return refresh()
                      })
                      .catch((e) => fail(tr('failGuestTools'), e))
                  }}
                  onDeliverFile={() => {
                    api.DeliverFileToGuest(selectedVM.name)
                      .then((fileName) => {
                        if (fileName) toasts.push({ kind: 'ok', title: tr('toastFileDelivered', { name: fileName }) })
                      })
                      .catch((e) => fail(tr('failGuestTools'), e))
                  }}
                  onToast={(title) => toasts.push({ kind: 'ok', title })}
                  onError={fail}
                  fullscreenHotkey={fullscreenHotkey}
                  dropping={dropping}
                  pluginUI={pluginUI}
                />
              ) : selected === SETTINGS_ID ? (
                <AppSettingsPage
                  state={state}
                  locale={locale}
                  locales={pluginUI?.locales}
                  tasks={Object.values(taskMap)}
                  themeMode={effectiveThemeMode}
                  palette={palette}
                  pluginThemeActive={!!activeThemePayload?.theme_id && activeThemePayload.theme_id !== 'builtin.theme.default'}
                  canLight={canLight}
                  canDark={canDark}
                  onThemeMode={setThemeMode}
                  onSelectPalette={selectPalette}
                  onOpenAbout={() => setSelected(ABOUT_ID)}
                  onSetLocale={setLang}
                  onRefresh={refresh}
                  onToast={(title) => toasts.push({ kind: 'ok', title })}
                  onError={fail}
                />
              ) : selected === ABOUT_ID ? (
                <AboutPage
                  locale={locale}
                  appVersion={state.app_version}
                  appUpdateChannel={appUpdateChannel}
                  onAppUpdateChannel={setAppUpdateChannel}
                  appUpdate={appUpdate}
                  onAppUpdate={setAppUpdate}
                  updatePhase={updatePhase}
                  updateTask={updateTask}
                  installing={installingUpdate}
                  onDownloadUpdate={downloadUpdate}
                  onCancelUpdate={() => { if (updateTask) cancelTask(updateTask.id) }}
                  onInstallUpdate={installUpdate}
                  onError={fail}
                />
              ) : (
                <HostView
                  state={state}
                  locale={locale}
                  onRefresh={refresh}
                  onNewVM={openWizard}
                  onError={fail}
                  onToast={(title) => toasts.push({ kind: 'ok', title })}
                  runtimeTask={runtimeTask}
                  onChannel={setChannel}
                  onInstallRuntime={installRuntime}
                  onInstallRuntimeForKind={installRuntimeForKind}
                  onImportRuntime={importRuntime}
                  onCancelTask={cancelTask}
                />
              )}
              </Suspense>
            </div>
          </main>
        </div>
        )}

        {!showSetup && state && (
          <CommandPalette
            open={cmdOpen}
            onOpenChange={setCmdOpen}
            locale={locale}
            vms={vms}
            transitions={state.transitions ?? {}}
            displayNames={displayNames}
            macosMajors={macosMajors}
            theme={theme}
            canToggleTheme={canLight && canDark}
            palette={palette}
            onNavigate={setSelected}
            onNewVM={openWizard}
            onToggleTheme={toggleTheme}
            onToggleLogs={toggleLogs}
            onSelectPalette={selectPalette}
          />
        )}

        {!showSetup && (
          <LogPanel
            locale={locale}
            resetRequest={logResetRequest}
            open={logsOpen}
            onToggle={toggleLogs}
            tab={selectedVM ? logTab : 'app'}
            onTab={(tab) => { setLogTab(tab); if (tab === 'serial') loadSerial(); if (tab === 'qemu') loadQemu() }}
            lines={logLines}
            unseenErrors={unseenErrors}
            onClear={() => setLogLines([])}
            serialText={serialLog}
            qemuText={qemuLog}
            showSerial={!!selectedVM}
            onRefreshSerial={() => loadSerial()}
            onRefreshQemu={() => loadQemu()}
            task={activeTask}
            runningTasks={runningTasks}
            onCancelTask={cancelTask}
            host={state?.host}
            runningVMs={runningVMCount}
            onCopy={copy}
            onExportDiagnostics={() => { void handleExportDiagnostics() }}
            exportingDiagnostics={diagExporting}
            hostReady={hostReady}
            onOpenHost={() => setSelected(HOST_ID)}
          />
        )}

        {showWizard && state && (
          <Suspense fallback={null}>
          <CreateWizard
            locale={locale}
            host={state.host}
            fixedModeSupported={fixedModeSupported}
            captureSupported={state.runtime_capture_supported}
            tasks={Object.values(taskMap)}
            existingVMNames={(state.vms ?? []).map((v) => v.name)}
            activeRuntimes={state.active_runtimes}
            runtimeTask={runtimeTask}
            onInstallRuntimeForKind={installRuntimeForKind}
            onDriverCreated={(name, startAfter) => {
              setShowWizard(false)
              setWizardDraft(null)
              toasts.push({ kind: 'ok', title: tr('toastCreated', { name }) })
              setSelected(name)
              void refresh().then(() => {
                if (startAfter) onVMActionFor(name, 'start', false)
              })
            }}
            draft={wizardDraft}
            onClose={() => { setShowWizard(false); setWizardDraft(null) }}
            onSubmit={submitCreate}
            onImported={(name, startAfter) => {
              setShowWizard(false)
              setWizardDraft(null)
              toasts.push({ kind: 'ok', title: tr('toastImported', { name }) })
              setSelected(name)
              void refresh().then(() => {
                if (startAfter) onVMActionFor(name, 'start', false)
              })
            }}
          />
          </Suspense>
        )}

        {settingsDetail && state && (() => {
          const targetVM = vms.find((v) => v.name === settingsDetail.name)
          const targetState = state.transitions[settingsDetail.name] ?? targetVM?.state ?? 'stopped'
          const targetRunning = targetState === 'running'
          return (
          <Suspense fallback={null}>
          {settingsDetail.driver_id && settingsDetail.driver_id !== 'builtin.driver.reims-macos' ? (
            <DriverSettingsModal
              key={settingsDetail.name}
              locale={locale}
              host={state.host}
              detail={settingsDetail}
              running={targetRunning}
              onCopy={copy}
              onTypeText={(text) => typeInto(settingsDetail.name, () => api.TypeText(settingsDetail.name, text))}
              typingBusy={Object.prototype.hasOwnProperty.call(busy, settingsDetail.name) && busy[settingsDetail.name] === 'type'}
              onOpenAffinity={() => setAffinityTarget(settingsDetail.name)}
              affinityVersion={affinityVersion}
              onDiskChanged={refreshSettingsDetail}
              onToast={toasts.push}
              onClose={() => setSettingsDetail(null)}
              onSaved={() => {
                setSettingsDetail(null)
                toasts.push({ kind: 'ok', title: tr(targetRunning ? 'toastSavedNextStart' : 'toastSaved') })
                refresh()
              }}
            />
          ) : (
            <SettingsModal
              key={settingsDetail.name}
              locale={locale}
              detail={settingsDetail}
              stats={latestVMStats(settingsDetail.name)}
              host={state.host}
              fixedModeSupported={fixedModeSupported}
              diskCacheSupported={diskCacheSupported}
              aspectLockSupported={aspectLockSupported}
              optimizations={state.optimizations}
              running={targetRunning}
              onCopy={copy}
              onTypeText={(text) => typeInto(settingsDetail.name, () => api.TypeText(settingsDetail.name, text))}
              typingBusy={Object.prototype.hasOwnProperty.call(busy, settingsDetail.name) && busy[settingsDetail.name] === 'type'}
              onDiskChanged={refreshSettingsDetail}
              onOpenAffinity={() => setAffinityTarget(settingsDetail.name)}
              affinityVersion={affinityVersion}
              onHostChanged={refreshSettingsDetail}
              onToast={toasts.push}
              onClose={() => setSettingsDetail(null)}
              onSaved={(immediate) => {
                setSettingsDetail(null)
                toasts.push({ kind: 'ok', title: tr(targetRunning && !immediate ? 'toastSavedNextStart' : 'toastSaved') })
                refresh()
              }}
            />
          )}
          </Suspense>
          )
        })()}

        {affinityTarget && state && (
          <Suspense fallback={null}>
          <AffinityDialog
            locale={locale}
            vmName={affinityTarget}
            vcpus={settingsDetail?.name === affinityTarget ? settingsDetail.cpus : detail?.name === affinityTarget ? detail.cpus : 4}
            host={state.host}
            globalAutoPin={state.config.auto_pin_pcores}
            onClose={() => setAffinityTarget(null)}
            onApplied={(st) => {
              setAffinityTarget(null)
              setAffinityVersion((v) => v + 1)
              const count = st.effective_cpus?.length ?? 0
              const mask = st.live_mask_hex || st.effective_mask_hex || '0x0'
              toasts.push({
                kind: 'ok',
                title: st.running
                  ? tr('toastAffinityApplied', { count, mask })
                  : tr('toastAffinitySaved'),
              })
              refresh()
            }}
          />
          </Suspense>
        )}

        {confirmUpdate && (
          <Modal
            title={tr('updateConfirmTitle', { v: appUpdate?.latest ?? '' })}
            closeLabel={tr('close')}
            onClose={() => setConfirmUpdate(false)}
          >
            <div className="stack-2" style={{ padding: 'var(--sp-4)', fontSize: 'var(--fs-13)', color: 'var(--text-2)' }}>
              <p style={{ margin: 0 }}>{tr('updateConfirmBody', { n: runningVMCount })}</p>
              {state?.host.needs_cold_reboot_workaround && <p style={{ margin: 0 }}>{tr('updateConfirmWin10')}</p>}
            </div>
            <div className="dialog-foot">
              <span />
              <span className="hstack">
                <Button variant="ghost" onClick={() => setConfirmUpdate(false)}>{tr('cancel')}</Button>
                <Button variant="primary" onClick={runInstallUpdate}>{tr('updateRestart')}</Button>
              </span>
            </div>
          </Modal>
        )}

        {deleteTarget && (
          <DeleteDialog locale={locale} name={deleteTarget} onCancel={() => setDeleteTarget(null)} onConfirm={confirmDelete} />
        )}

        {discardSuspendTarget && (
          <ConfirmDialog
            title={tr('discardSuspendTitle', { name: displayNames[discardSuspendTarget] || discardSuspendTarget })}
            description={tr('discardSuspendDesc')}
            cancelLabel={tr('cancel')}
            confirmLabel={tr('discardSuspendConfirm')}
            onCancel={() => setDiscardSuspendTarget(null)}
            onConfirm={confirmDiscardSuspend}
          />
        )}

        {cloneSource && (
          <CloneDialog
            locale={locale}
            sourceName={cloneSource}
            defaultCloneName={`${cloneSource}-clone`}
            onCancel={() => setCloneSource(null)}
            onConfirm={confirmClone}
          />
        )}

        {onlineRecoveryTarget && (
          <OnlineRecoveryDialog
            locale={locale}
            name={onlineRecoveryTarget}
            onCancel={() => setOnlineRecoveryTarget(null)}
            onConfirm={confirmOnlineRecovery}
          />
        )}

        {sendTextTarget && (
          <SendTextDialog
            locale={locale}
            vmName={sendTextTarget}
            guestToolsConnected={Boolean(latestVMStats(sendTextTarget)?.guest_tools_connected ?? detail?.guest_tools_connected)}
            onCancel={() => setSendTextTarget(null)}
            onConfirm={(text) => {
              const target = sendTextTarget
              setSendTextTarget(null)
              typeInto(target, () => api.TypeText(target, text))
            }}
          />
        )}

        {diagResult && (
          <DiagnosticsExportDialog
            locale={locale}
            result={diagResult}
            copyingFile={diagCopyingFile}
            revealingFile={diagRevealingFile}
            onCopyFile={() => { void handleCopyDiagnosticsFile() }}
            onRevealFile={() => { void handleRevealDiagnosticsFile() }}
            onCopySummary={() => { if (diagResult.summary_text) void copy(diagResult.summary_text) }}
            onClose={() => setDiagResult(null)}
          />
        )}

        <Toaster items={toasts.items} onRemove={toasts.remove} closeLabel={tr('close')} dir={dir} />
      </div>
    </TooltipProvider>
  )
}

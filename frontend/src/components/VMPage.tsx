import * as Alert from '@radix-ui/react-alert-dialog'
import * as Menu from '@radix-ui/react-dropdown-menu'
import {
  Activity,
  AlertTriangle,
  AppWindow,
  Archive,
  Camera,
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Code2,
  Copy,
  CopyPlus,
  Cpu,
  Disc,
  Download,
  Ellipsis,
  FileCode2,
  FolderOpen,
  Globe,
  HardDrive,
  History,
  Info,
  Keyboard,
  LifeBuoy,
  Maximize2,
  MemoryStick,
  Minimize2,
  Monitor,
  Moon,
  Network,
  Package,
  Pause,
  Pencil,
  Play,
  Plug,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  RotateCw,
  Settings,
  Smartphone,
  Square,
  Terminal,
  Trash,
  Upload,
  UserRound,
} from 'lucide-react'
import React, { useEffect, useId, useRef, useState } from 'react'
import { I18nKey, localeDir, locText, parseAppError, t } from '../i18n'
import {
  LINUX_ENABLE_SSH_CMD,
  MACOS_ENABLE_SSH_CMD,
  adbCommand, controllerLabel, formatBytes, formatDiskUsage, formatMemory, formatResolutionLabel, formatUptime, graphicsLabel,
  parseMemoryGB, pendingChangeText, resolveGuestLang, sshCommand,
} from '../lib/format'
import { hasVisibleDialog } from '../lib/dialogState'
import { canShowMacOSRestorePoints } from '../lib/restorePoints'
import { useVMStats } from '../lib/vmStats'
import { ADBOrientation, ADBProbeResult, ADBToolsStatus, DiskSnapshot, HostReport, Locale, PendingChange, PluginUIContributions, SSHProbeResult, VMDetail, VMThumbnail } from '../types'
import { api } from '../wails'
import { Button, IconButton, StatusShape, Tip, statusKind } from '../ui/controls'
import { Segmented, Switch } from '../ui/settings'
import { GUEST_TOOLS_INSTALL_CMD, GUEST_TOOLS_TARGET_VERSION, GuestToolsDialog, LINUX_GUEST_TOOLS_INSTALL_CMD, LINUX_GUEST_TOOLS_TARGET_VERSION } from './GuestToolsDialog'
import { SSHGuideDialog } from './SSHGuideDialog'
import { VersionArt } from './VersionArt'

export type VMAction =
  | 'start'
  | 'pause'
  | 'unpause'
  | 'suspend'
  | 'resume'
  | 'discardSuspend'
  | 'stop'
  | 'forceStop'
  | 'restart'
  | 'focus'
  | 'fullscreen'
  | 'screenshot'
  | 'eject'
  | 'finishInstall'
  | 'enterRecovery'
  | 'attachInstaller'
  | 'attachGuestTools'
  | 'attachAndRestartGuestTools'
  | 'detachGuestTools'
  | 'openSharedFolder'
  | 'upgradeNVMe'
  | 'exportDiagnostics'
  | 'cloneVM'
  | 'type'
  | 'sendText'
  | 'delete'
  | 'openFolder'

// Runs from Lemon-UNR's pre-extracted HFS+ helper disk (REIMSHELP), bypassing
// macOS Recovery's `installer -target` fallback to read-only `/` and missing `pkgutil`.
const OFFLINE_INSTALL_CMD = 'sh /Volumes/REIMSHELP/install.sh'
const HOST_DNS_APPLY_CMD = 'sh /Volumes/REIMSTOOLS/Apply-Host-DNS.command'
const HOST_DNS_DISABLE_CMD = 'sh /Volumes/REIMSTOOLS/Disable-Host-DNS.command'
const MACOS_OPTIMIZE_CMD = 'sh /Volumes/REIMSTOOLS/Optimize-macOS-VM.command'
const MACOS_OPTIMIZE_MINIMAL_UI_CMD = 'sh /Volumes/REIMSTOOLS/Optimize-macOS-VM.command --minimal-ui'
const MACOS_RESTORE_DEFAULTS_CMD = 'sh /Volumes/REIMSTOOLS/Restore-macOS-Defaults.command'
const LINUX_HOST_DNS_APPLY_CMD = 'sh "$HOME/.local/share/lemon-guest-tools/enable-host-dns.sh"'
const LINUX_HOST_DNS_DISABLE_CMD = 'sh "$HOME/.local/share/lemon-guest-tools/disable-host-dns.sh"'
export const PRIMARY_SHORTCUT = 'Ctrl+Enter'

interface Props {
  locale: Locale
  /** The VM's identifier (folder, CLI, reims-ctl). */
  name: string
  /** What the user calls it (its note); empty shows `name`. */
  displayName: string
  onDisplayNameSaved: (displayName: string) => void
  /** macOS major version (26, 15, …) for the artwork shown before a first frame; null if unknown. */
  macosMajor: number | null
  state: string
  /** Whether the active runtime supports VM suspend/resume. */
  canSuspend: boolean
  /** Whether the native VM-window installation guide is currently active for this boot. */
  guideActive: boolean
  /** Whether the builtin.install-guide plugin is enabled. */
  installGuideEnabled: boolean
  detail: VMDetail | null
  host: HostReport
  pending: PendingChange[]
  busyAction?: VMAction
  exportingDiagnostics?: boolean
  onAction: (action: VMAction) => void
  onSettings: () => void
  onOpenAffinity: () => void
  onDelete: () => void
  onViewLogs: () => void
  onCopy: (text: string) => void
  onTypeText: (text: string) => void
  onToggleBorderless: (enabled: boolean) => void
  onTogglePreventSleep: (enabled: boolean) => void
  onDeliverFile: () => void
  onToast: (title: string) => void
  onError: (title: string, e: unknown) => void
  /** Active global fullscreen toggle shortcut when enabled, else undefined. */
  fullscreenHotkey?: string
  dropping?: boolean
  pluginUI?: PluginUIContributions | null
}

type Tone = '' | ' warn' | ' high'
const meterTone = (pct: number, warn = 75, high = 90): Tone => (pct >= high ? ' high' : pct >= warn ? ' warn' : '')
const clampPct = (v: number) => Math.min(100, Math.max(0, v))

function ShutdownButton({ locale, busyAction, onAction }: Pick<Props, 'locale' | 'busyAction' | 'onAction'>) {
  const [mode, setMode] = useState<'stop' | 'forceStop'>('stop')
  const forced = mode === 'forceStop'
  const variant = forced ? 'danger' : 'secondary'
  const label = t(locale, 'shutdownMode')
  const Icon = forced ? Power : Square

  return (
    <div className="shutdown-button" role="group" aria-label={label}>
      <Button variant={variant} icon={<Icon size={13} aria-hidden="true" />} busy={busyAction === mode}
        disabled={!!busyAction} onClick={() => onAction(mode)}>{t(locale, mode)}</Button>
      <Menu.Root dir={localeDir(locale)}>
        <Menu.Trigger asChild>
          <Button variant={variant} disabled={!!busyAction} aria-label={label} title={label}>
            <ChevronDown size={13} aria-hidden="true" />
          </Button>
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Content className="menu" align="end" sideOffset={4} collisionPadding={8}>
            <Menu.RadioGroup value={mode} onValueChange={(v) => setMode(v === 'forceStop' ? 'forceStop' : 'stop')}>
              {(['stop', 'forceStop'] as const).map((action) => (
                <Menu.RadioItem key={action} value={action} className={`menu-item menu-item-check${action === 'forceStop' ? ' danger' : ''}`}>
                  <Menu.ItemIndicator className="menu-check"><Check size={13} /></Menu.ItemIndicator>
                  {t(locale, action)}
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
          </Menu.Content>
        </Menu.Portal>
      </Menu.Root>
    </div>
  )
}

interface Spec {
  key: string
  /** Shown on each hardware Bento KPI tile. */
  label: string
  icon: React.ReactNode
  value: string
  meta?: string
  tip: string
  /** Cells with utilization carry a live or disk usage bar. */
  meter?: { pct: number; tone: Tone; idle: boolean }
}

export const VMPage: React.FC<Props> = ({
  locale, name, displayName, onDisplayNameSaved, macosMajor, state, canSuspend, guideActive, installGuideEnabled, detail, host, pending, busyAction, exportingDiagnostics = false, onAction, onSettings, onOpenAffinity, onDelete, onViewLogs, onCopy, onTypeText, onTogglePreventSleep, onDeliverFile, onToast, onError, fullscreenHotkey, dropping, pluginUI,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const busy = busyAction !== undefined
  const isMacOS = !detail?.driver_id || detail.driver_id === 'builtin.driver.reims-macos'
  const hasCap = (c: string) => isMacOS || (detail?.capabilities ?? []).includes(c)
  const vmCanSuspend = isMacOS ? canSuspend : hasCap('suspend')
  const running = state === 'running'
  const paused = state === 'paused'
  const suspended = state === 'suspended'
  const guestToolsLocked = paused || suspended || state === 'suspending' || state === 'resuming'
  const resumeHintId = useId()
  const guestToolsHintId = useId()
  const installing = isMacOS && !!detail && (detail.has_installer || detail.recovery_mode)
  const transitioning = state === 'starting' || state === 'stopping' || state === 'suspending' || state === 'resuming'
  const canUseHostDNS = !!detail && !installing && !detail.guest_tools_disabled && state !== 'broken' && hasCap('guest_tools')
  // Polled here rather than in App so each tick re-renders only this page.
  const stats = useVMStats(name, running || paused)

  // Per-VM Host DNS proxy state (host_dns_flow.go).
  const [hostDNS, setHostDNS] = useState<{
    host_dns_enabled: boolean
    host_dns_active: boolean
    host_dns_config_stale: boolean
    host_dns_reported: boolean
  } | null>(null)
  const [hostDNSLoadErr, setHostDNSLoadErr] = useState('')
  const [hostDNSBusy, setHostDNSBusy] = useState(false)
  const [guestToolsDialogOpen, setGuestToolsDialogOpen] = useState(false)
  const [macPerfMode, setMacPerfMode] = useState<'standard' | 'minimal' | 'restore'>('standard')
  const hostDNSWriteSeq = useRef(0)
  useEffect(() => {
    hostDNSWriteSeq.current += 1
    setHostDNS(null)
    setHostDNSLoadErr('')
    setHostDNSBusy(false)
    setGuestToolsDialogOpen(false)
  }, [name])
  useEffect(() => {
    if (detail?.guest_tools_disabled) setGuestToolsDialogOpen(false)
  }, [detail?.guest_tools_disabled])
  useEffect(() => {
    if (!canUseHostDNS) {
      setHostDNS(null)
      setHostDNSLoadErr('')
      return
    }
    let live = true
    const pull = (force = false) => {
      if (!force && document.hidden) return
      const seq = hostDNSWriteSeq.current
      api.GetGuestToolsHostDNS(name)
        .then((s) => {
          if (live && seq === hostDNSWriteSeq.current) {
            setHostDNS(s)
            setHostDNSLoadErr('')
          }
        })
        .catch((e) => {
          console.warn('[vm] GetGuestToolsHostDNS failed:', e)
          if (live && seq === hostDNSWriteSeq.current) {
            setHostDNSLoadErr(parseAppError(e).summary)
          }
        })
    }
    pull(true)
    const onVisible = () => {
      if (!document.hidden) pull(true)
    }
    document.addEventListener('visibilitychange', onVisible)
    const timer = running ? window.setInterval(() => pull(false), 5000) : undefined
    return () => {
      live = false
      document.removeEventListener('visibilitychange', onVisible)
      if (timer) window.clearInterval(timer)
    }
  }, [name, canUseHostDNS, running, state, detail?.guest_tools_connected, detail?.guest_tools_attached])

  const handleToggleHostDNS = async (enabled: boolean) => {
    if (hostDNSBusy || guestToolsLocked || !canUseHostDNS || hostDNS === null) return
    const writeSeq = ++hostDNSWriteSeq.current
    setHostDNSBusy(true)
    try {
      await api.SetGuestToolsHostDNS(name, enabled)
      onToast(tr(enabled ? 'toastHostDNSOn' : 'toastHostDNSOff'))
      try {
        const next = await api.GetGuestToolsHostDNS(name)
        if (writeSeq === hostDNSWriteSeq.current) {
          setHostDNS(next)
          setHostDNSLoadErr('')
        }
      } catch (e) {
        console.warn('[vm] GetGuestToolsHostDNS after toggle failed:', e)
        if (writeSeq === hostDNSWriteSeq.current) {
          setHostDNS((prev) => ({
            host_dns_enabled: enabled,
            host_dns_active: prev?.host_dns_active ?? false,
            host_dns_config_stale: prev?.host_dns_config_stale ?? false,
            host_dns_reported: prev?.host_dns_reported ?? false,
          }))
        }
      }
    } catch (e) {
      onError(tr('failGuestTools'), e)
    } finally {
      if (writeSeq === hostDNSWriteSeq.current) setHostDNSBusy(false)
    }
  }

  // Screen thumbnail (thumbnail_flow.go): a fresh frame every 15 s while the VM
  // runs, otherwise the last frame saved. Skipped while this window is hidden;
  // the backend also skips it while the VM's own window is in front.
  const [thumb, setThumb] = useState<VMThumbnail | null>(null)
  useEffect(() => { setThumb(null) }, [name])
  useEffect(() => {
    let live = true
    const pull = () => {
      if (document.hidden) return
      api.GetVMThumbnail(name).then((t) => { if (live && t?.data_url) setThumb(t) }).catch(() => {})
    }
    pull()
    const timer = running ? window.setInterval(pull, 15000) : undefined
    return () => { live = false; if (timer) window.clearInterval(timer) }
  }, [name, running])

  // Display name, stored as the VM's note (.lemon-unr-note). Clicking the title
  // edits it in place; clearing it (or typing the name) falls back to the name.
  const shownName = displayName || name
  const [editingName, setEditingName] = useState(false)
  const [nameDraft, setNameDraft] = useState('')
  const startRename = () => { setNameDraft(shownName); setEditingName(true) }
  // From the More menu: keep the menu from pulling focus back to its button,
  // which would blur (and so save) the name field or pop the trigger's tooltip.
  const renameFromMenu = useRef(false)
  const nameInputRef = useRef<HTMLInputElement>(null)
  const [moreMenuOpen, setMoreMenuOpen] = useState(false)
  const moreOpenedByPointer = useRef(false)
  const morePointerClosed = useRef(false)
  const [sshMenuOpen, setSshMenuOpen] = useState(false)
  const sshOpenedByPointer = useRef(false)
  const sshPointerClosed = useRef(false)
  const saveName = async () => {
    setEditingName(false)
    let next = nameDraft.trim()
    if (next === name) next = ''
    if (next === displayName) return
    try {
      await api.SetVMNote(name, next)
      onDisplayNameSaved(next)
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  // Remembered SSH username (.lemon-unr-ssh-user) and live guest port-22 check
  const [sshUser, setSshUser] = useState('')
  const [sshUserDialog, setSshUserDialog] = useState(false)
  const [sshGuideDialogOpen, setSshGuideDialogOpen] = useState(false)
  const [sshUserDraft, setSshUserDraft] = useState('')
  const [sshProbe, setSshProbe] = useState<SSHProbeResult | null>(null)
  const [sshProbeBusy, setSshProbeBusy] = useState(false)
  const sshProbeSeq = useRef(0)
  const [adbProbe, setAdbProbe] = useState<ADBProbeResult | null>(null)
  const [adbProbeBusy, setAdbProbeBusy] = useState(false)
  const adbProbeSeq = useRef(0)
  const [adbTools, setAdbTools] = useState<ADBToolsStatus | null>(null)
  const [adbToolsLoading, setAdbToolsLoading] = useState(false)
  const [adbBusyKey, setAdbBusyKey] = useState<string | null>(null)
  useEffect(() => {
    setEditingName(false)
    setMoreMenuOpen(false)
    setSshMenuOpen(false)
    setSshUserDialog(false)
    setSshGuideDialogOpen(false)
    setSshProbe(null)
    setAdbProbe(null)
    setAdbTools(null)
    setAdbBusyKey(null)
  }, [name])
  useEffect(() => {
    let live = true
    api.GetVMSSHUser(name).then((u) => { if (live) setSshUser(u ?? '') }).catch(() => { if (live) setSshUser('') })
    return () => { live = false }
  }, [name])

  const sshPort = detail?.ssh_port ?? 0
  const sshNetOn = !!detail?.network
  const adbPort = hasCap('adb') ? (detail?.adb_port ?? 0) : 0
  const adbNetOn = !!detail?.network && detail?.network_mode !== 'bridge'
  const gtConnectedNow = !!(stats?.guest_tools_connected ?? detail?.guest_tools_connected)
  const sshProbeRef = useRef<SSHProbeResult | null>(null)
  sshProbeRef.current = sshProbe
  const adbProbeRef = useRef<ADBProbeResult | null>(null)
  adbProbeRef.current = adbProbe
  const vmUptimeSecRef = useRef<number | null>(null)
  vmUptimeSecRef.current = stats ? stats.uptime_seconds : null
  const prevGtRef = useRef({ name, running, connected: running && gtConnectedNow })

  useEffect(() => {
    const seq = ++sshProbeSeq.current
    if (!running || !sshNetOn || sshPort <= 0) {
      setSshProbe(null)
      setSshProbeBusy(false)
      return
    }
    let cancelled = false
    const timers: number[] = []
    const clearTimers = () => {
      while (timers.length > 0) window.clearTimeout(timers.pop())
    }
    const runProbe = (showBusy: boolean) => {
      if (cancelled || sshProbeSeq.current !== seq) return
      if (showBusy) setSshProbeBusy(true)
      api.ProbeVMSSH(name)
        .then((res) => {
          if (cancelled || sshProbeSeq.current !== seq) return
          setSshProbe(res)
          if (res.status === 'ready') clearTimers()
        })
        .catch(() => {
          if (cancelled || sshProbeSeq.current !== seq) return
          setSshProbe({ status: 'port_closed', port: sshPort })
        })
        .finally(() => {
          if (showBusy && !cancelled) setSshProbeBusy(false)
        })
    }

    // Probe immediately (handles already-booted / resumed VMs), and if macOS is
    // still booting (uptime <= 120s), re-check quietly until sshd comes online.
    runProbe(true)
    for (const delayMs of [12000, 25000, 42000, 65000, 90000]) {
      timers.push(window.setTimeout(() => {
        if (cancelled || sshProbeSeq.current !== seq) return
        if (sshProbeRef.current?.status === 'ready') {
          clearTimers()
          return
        }
        const up = vmUptimeSecRef.current
        if (up !== null && up > 120) {
          clearTimers()
          return
        }
        runProbe(false)
      }, delayMs))
    }
    return () => {
      cancelled = true
      clearTimers()
    }
  }, [name, running, sshNetOn, sshPort])

  // Re-check SSH once automatically right when Guest Tools connects after macOS finishes booting.
  useEffect(() => {
    const prev = prevGtRef.current
    const curConnected = running && gtConnectedNow
    prevGtRef.current = { name, running, connected: curConnected }
    const justConnected = prev.name === name && prev.running && !prev.connected && curConnected
    if (!justConnected || !sshNetOn || sshPort <= 0) return
    if (sshProbeRef.current?.status === 'ready') return
    const seq = ++sshProbeSeq.current
    setSshProbeBusy(false)
    api.ProbeVMSSH(name)
      .then((res) => { if (sshProbeSeq.current === seq) setSshProbe(res) })
      .catch(() => {})
  }, [name, running, sshNetOn, sshPort, gtConnectedNow])

  const checkSSH = async (quiet = false) => {
    if (!running || (!quiet && sshProbeBusy)) return
    const seq = ++sshProbeSeq.current
    if (!quiet) setSshProbeBusy(true)
    try {
      const res = await api.ProbeVMSSH(name)
      if (sshProbeSeq.current === seq) setSshProbe(res)
    } catch {
      if (sshProbeSeq.current === seq) setSshProbe({ status: 'port_closed', port: sshPort })
    } finally {
      if (!quiet && sshProbeSeq.current === seq) setSshProbeBusy(false)
    }
  }

  const openSSHTerminal = () => {
    api.OpenSSHTerminal(name, sshUser).catch((e) => onError(tr('failSSH'), e))
  }

  useEffect(() => {
    const seq = ++adbProbeSeq.current
    if (!running || !adbNetOn || adbPort <= 0) {
      setAdbProbe(null)
      setAdbProbeBusy(false)
      return
    }
    let cancelled = false
    const timers: number[] = []
    const clearTimers = () => {
      while (timers.length > 0) window.clearTimeout(timers.pop())
    }
    const runProbe = (showBusy: boolean) => {
      if (cancelled || adbProbeSeq.current !== seq) return
      if (showBusy) setAdbProbeBusy(true)
      api.ProbeVMADB(name)
        .then((res) => {
          if (cancelled || adbProbeSeq.current !== seq) return
          setAdbProbe(res)
          if (res.status === 'ready' || res.status === 'auth_required') clearTimers()
        })
        .catch(() => {
          if (cancelled || adbProbeSeq.current !== seq) return
          setAdbProbe({ status: 'port_closed', port: adbPort, adb_available: false })
        })
        .finally(() => {
          if (showBusy && !cancelled) setAdbProbeBusy(false)
        })
    }
    runProbe(true)
    for (const delayMs of [12000, 25000, 42000, 65000, 90000]) {
      timers.push(window.setTimeout(() => {
        if (cancelled || adbProbeSeq.current !== seq) return
        if (adbProbeRef.current?.status === 'ready' || adbProbeRef.current?.status === 'auth_required') {
          clearTimers()
          return
        }
        const up = vmUptimeSecRef.current
        if (up !== null && up > 120) {
          clearTimers()
          return
        }
        runProbe(false)
      }, delayMs))
    }
    return () => {
      cancelled = true
      clearTimers()
    }
  }, [name, running, adbNetOn, adbPort])

  const adbCanQueryTools = running && adbNetOn && adbPort > 0 && adbProbe?.status === 'ready' && !!adbProbe.adb_available
  useEffect(() => {
    if (!adbCanQueryTools) {
      setAdbTools(null)
      return
    }
    let live = true
    api.GetVMADBToolsStatus(name)
      .then((st) => { if (live) setAdbTools(st) })
      .catch(() => { if (live) setAdbTools(null) })
    return () => { live = false }
  }, [name, adbCanQueryTools])

  const refreshADBTools = async (quiet = false) => {
    if (!adbCanQueryTools || adbToolsLoading) return
    if (!quiet) setAdbToolsLoading(true)
    try {
      const st = await api.GetVMADBToolsStatus(name)
      setAdbTools(st)
    } catch (e) {
      if (!quiet) onError(tr('failADBTools'), e)
    } finally {
      if (!quiet) setAdbToolsLoading(false)
    }
  }

  const applyADBDensity = async (dpi: number) => {
    if (adbBusyKey || !adbCanQueryTools) return
    setAdbBusyKey('density')
    try {
      const info = await api.SetVMADBDensity(name, dpi)
      setAdbTools((prev) => (prev ? { ...prev, display: info } : prev))
    } catch (e) {
      onError(tr('failADBDensity'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const applyADBOrientation = async (mode: ADBOrientation) => {
    if (adbBusyKey || !adbCanQueryTools) return
    setAdbBusyKey('orientation')
    try {
      const st = await api.SetVMADBOrientation(name, mode)
      setAdbTools(st)
    } catch (e) {
      onError(tr('failADBOrientation'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const installADBAPK = async () => {
    if (adbBusyKey || !adbCanQueryTools) return
    let apkPath = ''
    try {
      apkPath = await api.PickFile(tr('adbApkPickTitle'), '*.apk')
    } catch {
      return
    }
    if (!apkPath) return
    setAdbBusyKey('apk')
    try {
      const res = await api.InstallVMAPK(name, apkPath)
      onToast(tr('toastADBApkInstalled', { name: res.target || 'APK' }))
    } catch (e) {
      onError(tr('failADBApk'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const pushADBFile = async () => {
    if (adbBusyKey || !adbCanQueryTools) return
    let hostPath = ''
    try {
      hostPath = await api.PickFile(tr('adbPushPickTitle'), '')
    } catch {
      return
    }
    if (!hostPath) return
    setAdbBusyKey('push')
    try {
      const res = await api.PushVMFile(name, hostPath)
      onToast(tr('toastADBFilePushed', { path: res.target || '/sdcard/Download/LemonShare' }))
    } catch (e) {
      onError(tr('failADBPush'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const pullADBFiles = async () => {
    if (adbBusyKey || !adbCanQueryTools) return
    let hostDir = ''
    try {
      hostDir = await api.PickDirectory(tr('adbPullPickTitle'))
    } catch {
      return
    }
    if (!hostDir) return
    setAdbBusyKey('pull')
    try {
      const res = await api.PullVMFiles(name, hostDir)
      if (!res.ok && (res.count ?? 0) === 0) {
        onToast(tr('toastADBPullEmpty', { dir: adbTools?.share_dir || '/sdcard/Download/LemonShare' }))
      } else {
        onToast(tr('toastADBFilesPulled', { count: res.count ?? 0, dir: res.target || hostDir }))
      }
    } catch (e) {
      onError(tr('failADBPull'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const toggleADBProxySync = async (enable: boolean) => {
    if (adbBusyKey || !adbCanQueryTools) return
    setAdbBusyKey('proxy')
    try {
      const st = await api.SetVMADBProxySync(name, enable)
      setAdbTools(st)
      if (enable) {
        onToast(tr('toastADBProxyOn', { addr: st.guest_proxy || st.proxy_target || '10.0.2.2' }))
      } else {
        onToast(tr('toastADBProxyOff'))
      }
    } catch (e) {
      onError(tr('failADBProxy'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const syncADBTimezone = async () => {
    if (adbBusyKey || !adbCanQueryTools) return
    setAdbBusyKey('timezone')
    try {
      const st = await api.SyncVMADBTimezone(name)
      setAdbTools(st)
      onToast(tr('toastADBTimezoneSynced', { tz: st.guest_timezone || st.host_timezone || '' }))
    } catch (e) {
      onError(tr('failADBTimezone'), e)
    } finally {
      setAdbBusyKey(null)
    }
  }

  const checkADB = async (quiet = false) => {
    if (!running || (!quiet && adbProbeBusy)) return
    const seq = ++adbProbeSeq.current
    if (!quiet) setAdbProbeBusy(true)
    try {
      const res = await api.ProbeVMADB(name)
      if (adbProbeSeq.current === seq) setAdbProbe(res)
    } catch {
      if (adbProbeSeq.current === seq) setAdbProbe({ status: 'port_closed', port: adbPort, adb_available: false })
    } finally {
      if (!quiet && adbProbeSeq.current === seq) setAdbProbeBusy(false)
    }
  }

  const openADBTerminal = () => {
    api.OpenADBTerminal(name).catch((e) => onError(tr('failADB'), e))
  }
  const writeSSHConfig = () => {
    api.WriteSSHConfig(name, sshUser)
      .then((alias) => onToast(tr('toastSSHConfigWritten', { alias })))
      .catch((e) => onError(tr('failSSH'), e))
  }
  const openVSCodeSSH = () => {
    api.OpenVSCodeSSH(name, sshUser).catch((e) => onError(tr('failSSH'), e))
  }
  const saveSSHUser = async () => {
    const next = sshUserDraft.trim()
    setSshUserDialog(false)
    try {
      await api.SetVMSSHUser(name, next)
      setSshUser(next)
      onToast(tr('toastSSHUserSaved'))
    } catch (e) {
      onError(tr('failSSH'), e)
    }
  }

  // Interactive install guide step checkboxes (persisted per VM in localStorage)
  const guideKey = `lemon-unr-guide:${name}`
  const [doneSteps, setDoneSteps] = useState<number[]>([])
  useEffect(() => {
    try {
      const raw = localStorage.getItem(guideKey)
      setDoneSteps(raw ? JSON.parse(raw) : [])
    } catch {
      setDoneSteps([])
    }
  }, [guideKey])
  const toggleGuideStep = (step: number) => {
    setDoneSteps((prev) => {
      const next = prev.includes(step) ? prev.filter((x) => x !== step) : [...prev, step]
      try { localStorage.setItem(guideKey, JSON.stringify(next)) } catch {}
      return next
    })
  }

  // Offline qcow2 restore points (snapshot_flow.go)
  const showSnapshots = canShowMacOSRestorePoints(detail)
  const [snapshots, setSnapshots] = useState<DiskSnapshot[]>([])
  const [creatingSnap, setCreatingSnap] = useState(false)
  const [snapDraft, setSnapDraft] = useState('')
  const [snapBusy, setSnapBusy] = useState('')
  const [restoreTarget, setRestoreTarget] = useState<string | null>(null)

  const loadSnapshots = () => {
    if (!showSnapshots) { setSnapshots([]); return }
    api.ListSnapshots(name).then((list) => setSnapshots(list ?? [])).catch(() => setSnapshots([]))
  }
  useEffect(() => {
    setCreatingSnap(false)
    setSnapDraft('')
    setRestoreTarget(null)
    loadSnapshots()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [name, showSnapshots, state])

  const handleCreateSnapshot = async () => {
    const label = snapDraft.trim()
    if (!label) return
    setSnapBusy('create')
    try {
      await api.CreateSnapshot(name, label)
      setSnapDraft('')
      setCreatingSnap(false)
      onToast(tr('toastSnapshotCreated', { name: label }))
      loadSnapshots()
    } catch (e) {
      onError(tr('failSnapshot'), e)
    } finally {
      setSnapBusy('')
    }
  }
  const handleRestoreSnapshot = async (snapName: string) => {
    setRestoreTarget(null)
    setSnapBusy(`restore:${snapName}`)
    try {
      await api.RestoreSnapshot(name, snapName)
      onToast(tr('toastSnapshotRestored', { name: snapName }))
      loadSnapshots()
    } catch (e) {
      onError(tr('failSnapshot'), e)
    } finally {
      setSnapBusy('')
    }
  }
  const handleDeleteSnapshot = async (snapName: string) => {
    setSnapBusy(`delete:${snapName}`)
    try {
      await api.DeleteSnapshot(name, snapName)
      onToast(tr('toastSnapshotDeleted', { name: snapName }))
      loadSnapshots()
    } catch (e) {
      onError(tr('failSnapshot'), e)
    } finally {
      setSnapBusy('')
    }
  }
  const formatSnapTime = (sec: number) => {
    if (!sec) return ''
    try {
      const loc = locale === 'en-XA' ? 'en-US' : locale
      return new Intl.DateTimeFormat(loc, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }).format(new Date(sec * 1000))
    } catch {
      return ''
    }
  }

  // One primary action per state (docs/design-guidelines.md §4): Start while
  // stopped, Resume while suspended, Show Window while running. Ctrl+Enter triggers it (App.tsx).
  let primary: React.ReactNode = null
  let secondary: React.ReactNode = null
  if (state === 'stopped') {
    primary = (
      <Tip label={tr('start')} shortcut={PRIMARY_SHORTCUT}>
        <Button variant="primary" icon={<Play size={14} aria-hidden="true" />} busy={busyAction === 'start'} disabled={busy} onClick={() => onAction('start')}>
          {tr('start')}
        </Button>
      </Tip>
    )
  } else if (suspended) {
    primary = (
      <Tip label={tr('resume')} shortcut={PRIMARY_SHORTCUT} disabled={!vmCanSuspend}>
        <Button
          variant={vmCanSuspend ? 'primary' : 'secondary'}
          icon={<Play size={14} aria-hidden="true" />}
          busy={busyAction === 'resume'}
          disabled={busy || !vmCanSuspend}
          aria-describedby={!vmCanSuspend ? resumeHintId : undefined}
          onClick={() => onAction('resume')}
        >
          {tr('resume')}
        </Button>
      </Tip>
    )
  } else if (state === 'starting') {
    primary = <Button variant="primary" busy>{tr('state_starting')}</Button>
  } else if (state === 'stopping') {
    primary = <Button busy>{tr('state_stopping')}</Button>
  } else if (state === 'suspending') {
    primary = <Button busy>{tr('state_suspending')}</Button>
  } else if (state === 'resuming') {
    primary = <Button variant="primary" busy>{tr('state_resuming')}</Button>
  } else if (paused) {
    primary = (
      <Tip label={tr('unpauseTip')} shortcut={PRIMARY_SHORTCUT}>
        <Button variant="primary" icon={<Play size={14} aria-hidden="true" />} busy={busyAction === 'unpause'} disabled={busy} onClick={() => onAction('unpause')}>
          {tr('unpause')}
        </Button>
      </Tip>
    )
    secondary = (
      <>
        <Button icon={<AppWindow size={13} aria-hidden="true" />} busy={busyAction === 'focus'} disabled={busy} onClick={() => onAction('focus')}>
          {tr('showWindow')}
        </Button>
        {vmCanSuspend && (
          <Button icon={<Moon size={13} aria-hidden="true" />} busy={busyAction === 'suspend'} disabled={busy} onClick={() => onAction('suspend')}>
            {tr('suspend')}
          </Button>
        )}
        <ShutdownButton key={name} locale={locale} busyAction={busyAction} onAction={onAction} />
      </>
    )
  } else if (running) {
    const showLabel = tr(guideActive ? 'showInstallGuide' : 'showWindow')
    primary = (
      <Tip label={showLabel} shortcut={PRIMARY_SHORTCUT}>
        <Button variant="primary" icon={<AppWindow size={14} aria-hidden="true" />} busy={busyAction === 'focus'} disabled={busy} onClick={() => onAction('focus')}>
          {showLabel}
        </Button>
      </Tip>
    )
    secondary = (
      <>
        <Tip label={tr('pauseTip')}>
          <Button icon={<Pause size={13} aria-hidden="true" />} busy={busyAction === 'pause'} disabled={busy} onClick={() => onAction('pause')}>
            {tr('pause')}
          </Button>
        </Tip>
        {vmCanSuspend && (
          <Button icon={<Moon size={13} aria-hidden="true" />} busy={busyAction === 'suspend'} disabled={busy} onClick={() => onAction('suspend')}>
            {tr('suspend')}
          </Button>
        )}
        <ShutdownButton key={name} locale={locale} busyAction={busyAction} onAction={onAction} />
      </>
    )
  } else if (state === 'broken') {
    primary = <Button variant="primary" icon={<Terminal size={14} aria-hidden="true" />} onClick={onViewLogs}>{tr('viewLogs')}</Button>
  }

  // "More" menu, grouped by purpose; destructive items last (docs/design-guidelines.md §5.2).
  const menu = (
    <Menu.Root
      dir={localeDir(locale)}
      open={moreMenuOpen}
      onOpenChange={(o) => {
        if (o) morePointerClosed.current = false
        setMoreMenuOpen(o)
      }}
    >
      <Tip label={tr('more')} disabled={moreMenuOpen}>
        <Menu.Trigger asChild>
          <button
            type="button"
            className="icon-btn"
            aria-label={tr('more')}
            onPointerDown={() => { moreOpenedByPointer.current = true }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ' || e.key === 'ArrowDown') {
                moreOpenedByPointer.current = false
              }
            }}
          >
            <Ellipsis size={15} />
          </button>
        </Menu.Trigger>
      </Tip>
      <Menu.Portal>
        <Menu.Content
          className="menu"
          align="end"
          sideOffset={4}
          collisionPadding={8}
          onPointerDownCapture={(e) => {
            if (!(e.target as HTMLElement | null)?.closest('[data-disabled]')) {
              morePointerClosed.current = true
            }
          }}
          onKeyDownCapture={() => { morePointerClosed.current = false }}
          onPointerDownOutside={() => { morePointerClosed.current = true }}
          onCloseAutoFocus={(e) => {
            if (renameFromMenu.current) {
              renameFromMenu.current = false
              e.preventDefault()
              nameInputRef.current?.focus()
              return
            }
            if (
              moreOpenedByPointer.current
              || morePointerClosed.current
              || hasVisibleDialog()
            ) {
              e.preventDefault()
            }
          }}
        >
          {running && (
            <>
              {detail?.graphics !== 'vmware-svga' && (
                <Menu.Item className="menu-item" disabled={busy} onSelect={() => onAction('fullscreen')}>
                  {stats?.window_fullscreen ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
                  <span className="menu-label">{tr(stats?.window_fullscreen ? 'exitFullscreen' : 'enterFullscreen')}</span>
                  {fullscreenHotkey && <kbd className="menu-shortcut">{fullscreenHotkey}</kbd>}
                </Menu.Item>
              )}
              <Menu.Item className="menu-item" disabled={busy} onSelect={() => onAction('restart')}>
                <RotateCw size={14} /> {tr('restart')}
              </Menu.Item>
              <Menu.Item className="menu-item" disabled={busy} onSelect={() => onAction('sendText')}>
                <Keyboard size={14} /> {tr('sendText')}
              </Menu.Item>
              <Menu.Item className="menu-item" disabled={busy} onSelect={() => onAction('type')}>
                <Keyboard size={14} /> {tr('typeClipboard')}
              </Menu.Item>
              <Menu.Item className="menu-item" disabled={busy} onSelect={() => onAction('screenshot')}>
                <Camera size={14} /> {tr('copyScreenshot')}
              </Menu.Item>
              <Menu.Separator className="menu-sep" />
            </>
          )}
          {detail && (
            <>
              {isMacOS ? (
                installing ? (
                  <Menu.Item className="menu-item" disabled={busy || suspended || transitioning} onSelect={() => onAction('finishInstall')}>
                    <LifeBuoy size={14} /> {tr('finishInstall')}
                  </Menu.Item>
                ) : (
                  <>
                    <Menu.Item className="menu-item" disabled={busy || suspended || transitioning} onSelect={() => onAction('enterRecovery')}>
                      <LifeBuoy size={14} /> {tr('enterRecovery')}
                    </Menu.Item>
                    <Menu.Item className="menu-item" disabled={running || paused || suspended || transitioning || busy} onSelect={() => onAction('cloneVM')}>
                      <CopyPlus size={14} /> {tr('cloneVM')}
                    </Menu.Item>
                  </>
                )
              ) : (
                <>
                  {detail.has_installer && (
                    <Menu.Item className="menu-item" disabled={busy || transitioning} onSelect={() => onAction('eject')}>
                      <Disc size={14} /> {tr('isoEjectBtn')}
                    </Menu.Item>
                  )}
                  {hasCap('cow_clone') && (
                    <Menu.Item className="menu-item" disabled={running || paused || suspended || transitioning || busy} onSelect={() => onAction('cloneVM')}>
                      <CopyPlus size={14} /> {tr('cloneVM')}
                    </Menu.Item>
                  )}
                </>
              )}
              <Menu.Item className="menu-item" onSelect={onOpenAffinity}>
                <Cpu size={14} /> {tr('affinityMenu')}
              </Menu.Item>
              <Menu.Item className="menu-item" onSelect={() => { renameFromMenu.current = true; startRename() }}>
                <Pencil size={14} /> {tr('displayNameEditEllipsis')}
              </Menu.Item>
              <Menu.Separator className="menu-sep" />
            </>
          )}
          <Menu.Item className="menu-item" onSelect={() => onAction('openFolder')}>
            <FolderOpen size={14} /> {tr('openFolder')}
          </Menu.Item>
          <Menu.Item className="menu-item" onSelect={onViewLogs}>
            <Terminal size={14} /> {tr('viewLogs')}
          </Menu.Item>
          <Menu.Item className="menu-item" disabled={exportingDiagnostics} onSelect={() => onAction('exportDiagnostics')}>
            <Archive size={14} /> {tr('exportDiagnostics')}
          </Menu.Item>
          {(pluginUI?.menus ?? [])
            .filter((m) => m.slot === 'vm.toolbar' && (
              !m.when ||
              (m.when === 'vm.running'
                ? running
                : m.when === 'vm.stopped'
                  ? state === 'stopped'
                  : m.when === 'vm.macos.running'
                    ? running && detail?.name === name && !installing && !guideActive
                    : false)
            ))
            .map((m) => (
            <Menu.Item
              key={`${m.pluginId}:${m.id}`}
              className="menu-item"
              onSelect={() => {
                void api.InvokePluginCommand(m.pluginId ?? '', m.command, { vm: name })
                  .then(() => onToast(locText(m.title, locale, m.id)))
                  .catch((e) => onError(tr('failGeneric'), e))
              }}
            >
              {locText(m.title, locale, m.id)}
            </Menu.Item>
          ))}
          <Menu.Separator className="menu-sep" />
          {suspended && (
            <Menu.Item className="menu-item danger" disabled={busy} onSelect={() => onAction('discardSuspend')}>
              <Power size={14} /> {tr('discardSuspend')}
            </Menu.Item>
          )}
          {(running || paused || transitioning) && (
            <Menu.Item className="menu-item danger" disabled={busyAction === 'forceStop'} onSelect={() => onAction('forceStop')}>
              <Power size={14} /> {tr('forceStop')}
            </Menu.Item>
          )}
          <Menu.Item className="menu-item danger" disabled={running || paused || suspended || transitioning || busy} onSelect={onDelete}>
            <Trash size={14} /> {tr('delete')}
          </Menu.Item>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  )

  // Summary: each fact once, in the user's words (docs/design-guidelines.md §5.2).
  // Row 1 carries live usage bars; raw upstream values stay in "Technical details".
  const specs: Spec[] = []
  if (detail) {
    const live = (running || paused) && !!stats
    const cpuPct = live ? clampPct(stats!.cpu_percent || 0) : 0
    const memGB = parseMemoryGB(detail.memory) ?? 0
    const rss = live ? stats!.memory_rss_bytes : 0
    const memPct = memGB > 0 && rss > 0 ? clampPct((rss / (memGB * 1024 ** 3)) * 100) : 0
    const diskKnown = !!stats && stats.disk_virtual_bytes > 0 && stats.disk_actual_bytes > 0
    const diskPct = diskKnown ? clampPct((stats!.disk_actual_bytes / stats!.disk_virtual_bytes) * 100) : 0
    const mem = formatMemory(detail.memory, locale)

    specs.push(
      {
        key: 'cpu', label: tr('factCPU'), icon: <Cpu size={15} aria-hidden="true" />, value: tr('cores', { n: detail.cpus }),
        meta: live ? `${Math.round(cpuPct)}%` : undefined,
        tip: live ? tr('specCPULiveTip', { n: detail.cpus, pct: Math.round(cpuPct) }) : tr('specCPUTip', { n: detail.cpus }),
        meter: { pct: cpuPct, tone: meterTone(cpuPct), idle: !live },
      },
      {
        key: 'mem', label: tr('factMemory'), icon: <MemoryStick size={15} aria-hidden="true" />, value: mem,
        meta: live && rss > 0 ? formatBytes(rss, locale) : undefined,
        tip: live && rss > 0 ? tr('specMemLiveTip', { mem, used: formatBytes(rss, locale) }) : tr('specMemTip', { mem }),
        meter: { pct: memPct, tone: '', idle: !live },
      },
      {
        key: 'disk', label: tr('factDisk'), icon: <HardDrive size={15} aria-hidden="true" />,
        value: diskKnown ? formatDiskUsage(stats!.disk_actual_bytes, stats!.disk_virtual_bytes, locale) : controllerLabel(detail.disk_controller),
        meta: diskKnown ? `${Math.round(diskPct)}%` : undefined,
        tip: diskKnown
          ? tr('specDiskUsage', { ctl: controllerLabel(detail.disk_controller), used: formatBytes(stats!.disk_actual_bytes, locale), max: formatBytes(stats!.disk_virtual_bytes, locale) })
          : tr('specDiskTip', { ctl: controllerLabel(detail.disk_controller) }),
        meter: { pct: diskPct, tone: meterTone(diskPct, 85, 95), idle: !diskKnown },
      },
      {
        key: 'gfx', label: tr('factGraphics'), icon: <Monitor size={15} aria-hidden="true" />,
        value: graphicsLabel(locale, detail, host),
        tip: tr('specGraphicsTip', { gfx: graphicsLabel(locale, detail, host) }),
      },
      {
        key: 'net', label: tr('fieldNetwork'), icon: <Network size={15} aria-hidden="true" />,
        value: detail.network_mode === 'bridge' ? tr('netBridged') : detail.network ? tr('netShared') : tr('netOff'),
        meta: detail.network && detail.network_mode !== 'bridge'
          ? (detail.ssh_port > 0 ? `:${detail.ssh_port}` : adbPort > 0 ? `:${adbPort}` : undefined)
          : undefined,
        tip: !detail.network
          ? tr('specNetOffTip')
          : detail.network_mode === 'bridge'
            ? tr('specNetBridgeTip')
            : detail.ssh_port > 0
              ? tr('specNetSSHTip', { port: detail.ssh_port })
              : adbPort > 0
                ? tr('specNetADBTip', { port: adbPort })
                : tr('specNetTip'),
      },
    )
    if (detail.guest_lang) {
      const lang = resolveGuestLang(locale, detail.guest_lang)
      specs.push({
        key: 'lang', label: tr('specLang'), icon: <Globe size={15} aria-hidden="true" />, value: lang.label,
        tip: lang.detail
          ? tr('specLangTipDetail', { label: lang.label, detail: lang.detail })
          : tr('specLangTip', { label: lang.label }),
      })
    }
  }

  const resolutionValue = detail
    ? (detail.graphics !== 'vmware-svga' && detail.auto_resolution ? formatResolutionLabel(detail.resolution, true, tr) : detail.resolution)
    : ''

  const copyTechSummary = () => {
    if (!detail) return
    const rows = [
      `${tr('fieldKind')}: ${detail.kind || '—'}`,
      `${tr('fieldCPUModel')}: ${detail.cpu_model || 'auto'}`,
      `${tr('fieldGraphicsBackend')}: ${detail.graphics}`,
      ...(detail.gpu && detail.gpu !== 'auto' ? [`${tr('fieldICD')}: ${detail.gpu}`] : []),
      `${tr('resolution')}: ${detail.displays} × ${resolutionValue}`,
      `${tr('fieldController')}: ${detail.disk_controller}`,
      `${tr('fieldDisk')}: ${detail.disk}`,
      `${tr('fieldNetwork')}: ${detail.network_summary || tr('off')}`,
      `${tr('fieldAudio')}: ${detail.audio_raw || tr('off')}`,
      ...(detail.guest_lang ? [`${tr('guestLang')}: ${detail.guest_lang}`] : []),
      `${tr('fieldDir')}: ${detail.directory}`,
    ]
    onCopy(rows.join('\n'))
  }

  const pillClass = running ? ' is-running' : (suspended || paused) ? ' is-suspended' : state === 'broken' ? ' is-broken' : transitioning ? ' is-busy' : ''
  const osKind: 'macos' | 'linux' | 'android' = isMacOS
    ? 'macos'
    : detail?.os_kind === 'android'
      ? 'android'
      : 'linux'
  const osLabel = osKind === 'macos' ? 'macOS' : osKind === 'android' ? 'Android' : 'Linux'
  const osIcon = osKind === 'macos'
    ? <Monitor size={12} aria-hidden="true" />
    : osKind === 'android'
      ? <Smartphone size={12} aria-hidden="true" />
      : <Terminal size={12} aria-hidden="true" />
  const hasConnectCard = !!detail && ((hasCap('guest_tools') && !installing) || detail.ssh_port > 0 || adbPort > 0)
  const dropStyle = detail && !installing
    ? ({ '--wails-drop-target': 'drop' } as React.CSSProperties)
    : undefined

  const formatSuspendTime = (iso?: string) => {
    if (!iso) return ''
    const ms = Date.parse(iso)
    if (!Number.isFinite(ms)) return ''
    try {
      const loc = locale === 'en-XA' ? 'en-US' : locale
      return new Intl.DateTimeFormat(loc, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }).format(new Date(ms))
    } catch {
      return ''
    }
  }

  return (
    <div className="studio-page page vm-page vm-page-drop rg-p-vm-page" style={dropStyle}>
      {dropping && (
        <div className="drop-banner" role="status" aria-live="polite">
          <Upload size={16} aria-hidden="true" />
          <span>{tr('dropFilesHint')}</span>
        </div>
      )}

      {/* Band 1: Liquid Glass Hero Stage Card (Preview + Identity + Action Deck) */}
      <section className="studio-card vm-stage-card rg-p-vm-header" aria-labelledby="vm-name">
        <div className={`vm-stage-accent is-${osKind}`} aria-hidden="true" />
        <div className="vm-stage-grid">
          <div className="vm-stage-preview rg-p-vm-preview">
            <span data-rg-slot="vm.preview.tl" className="rg-preview-anchor tl" />
            <span data-rg-slot="vm.preview.tr" className="rg-preview-anchor tr" />
            <span data-rg-slot="vm.preview.bl" className="rg-preview-anchor bl" />
            <span data-rg-slot="vm.preview.br" className="rg-preview-anchor br" />
            <VMScreen
              thumb={thumb}
              art={<VersionArt shape="screen" className="vm-screen-art" major={isMacOS ? macosMajor : null} osKind={detail?.os_kind} name={shownName} />}
              portrait={(() => {
                const m = /^(\d+)\s*[x×]\s*(\d+)$/i.exec((detail?.resolution ?? '').trim())
                return !!m && Number(m[2]) > Number(m[1])
              })()}
              running={running || paused}
              stateLabel={tr(`state_${state}` as I18nKey)}
              startLabel={paused ? tr('unpause') : suspended ? tr('resume') : tr('start')}
              showLabel={tr('showWindow')}
              shotLabel={tr('copyScreenshot')}
              onStart={!busy && (state === 'stopped' || paused || (suspended && vmCanSuspend)) ? () => onAction(paused ? 'unpause' : suspended ? 'resume' : 'start') : undefined}
              onShow={(running || paused) && !busy ? () => onAction('focus') : undefined}
              onScreenshot={(running || paused) && !busy ? () => onAction('screenshot') : undefined}
            />
          </div>

          <div className="vm-stage-info">
            <div className="vm-stage-badges">
              <span className={`fleet-pill pill-os-${osKind}`}>
                {osIcon}
                <span>{osLabel}</span>
              </span>
              <div className={`vm-hero-pill${pillClass}`} role="status">
                <StatusShape kind={statusKind(state)} />
                <span>{tr(`state_${state}` as I18nKey)}</span>
                {running && stats && stats.uptime_seconds > 0 && (
                  <span className="vm-hero-uptime mono tnum">· {formatUptime(stats.uptime_seconds, locale)}</span>
                )}
              </div>
              {detail && resolutionValue && (
                <span className="fleet-pill pill-neutral mono">
                  {detail.displays > 1 ? `${detail.displays} × ` : ''}{resolutionValue}
                </span>
              )}
            </div>

            <div className="vm-stage-title-block">
              {editingName ? (
                <input
                  ref={nameInputRef}
                  className="vm-name-input"
                  value={nameDraft}
                  maxLength={60}
                  placeholder={name}
                  aria-label={tr('displayNameLabel')}
                  autoFocus
                  onFocus={(e) => e.currentTarget.select()}
                  onChange={(e) => setNameDraft(e.target.value)}
                  onBlur={() => void saveName()}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') { e.preventDefault(); void saveName() }
                    if (e.key === 'Escape') { e.preventDefault(); setEditingName(false) }
                  }}
                />
              ) : (
                <h1 className="vm-hero-name" id="vm-name">
                  <Tip label={displayName ? tr('displayNameTip', { name }) : tr('displayNameEdit')}>
                    <button type="button" className="vm-name-btn" onClick={startRename}>
                      <span>{shownName}</span>
                      <Pencil size={15} className="vm-name-pencil" aria-hidden="true" />
                    </button>
                  </Tip>
                </h1>
              )}
              {detail && (() => {
                const ctl = controllerLabel(detail.disk_controller)
                const parts = [
                  displayName ? name : '',
                  graphicsLabel(locale, detail, host),
                  ctl && ctl !== '—' ? ctl : '',
                ].filter(Boolean)
                return parts.length > 0 ? (
                  <div className="vm-stage-sub mono">
                    {parts.map((part, idx) => (
                      <React.Fragment key={idx}>
                        {idx > 0 && <span className="vm-stage-sep">·</span>}
                        <span>{part}</span>
                      </React.Fragment>
                    ))}
                  </div>
                ) : null
              })()}
            </div>

            <div className="vm-hero-actions">
              {primary}
              {secondary}
              <Tip label={suspended ? tr('suspendedSettingsHint') : tr('settings')} shortcut={suspended ? undefined : 'Ctrl+,'}>
                <span>
                  <Button icon={<Settings size={14} aria-hidden="true" />} disabled={!detail || suspended || transitioning} onClick={onSettings}>{tr('settingsEllipsis')}</Button>
                </span>
              </Tip>
              {menu}
            </div>
          </div>
        </div>
      </section>

      {/* Band 2: Hardware Bento Metric Strip */}
      {specs.length > 0 && (
        <div className={`vm-spec-card rg-p-vm-summary${(running || paused) ? ' is-live' : ''}`} role="list" data-rg-slot="vm.card">
          {specs.map((s) => (
            <Tip key={s.key} label={s.tip}>
              <div className="studio-card vm-spec-cell" role="listitem" tabIndex={0}>
                <div className="vm-spec-head">
                  <span className={`vm-spec-icon tone-${s.key}`}>{s.icon}</span>
                  <span className="vm-spec-label">{s.label}</span>
                  {s.meta && <span className="vm-spec-meta mono tnum">{s.meta}</span>}
                </div>
                <div className="vm-spec-val" title={s.value}>{s.value}</div>
                {s.meter && (
                  <span className="vm-spec-meter" data-idle={s.meter.idle || undefined} aria-hidden="true">
                    <span className={`meter-fill${s.meter.tone}`} style={{ transform: `scaleX(${s.meter.idle ? 0 : s.meter.pct / 100})` }} />
                  </span>
                )}
              </div>
            </Tip>
          ))}
        </div>
      )}

      {state === 'broken' && (
        <div className="notice notice-error" role="alert">
          <span className="notice-main">
            <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
            <span>{tr('brokenHint')}</span>
          </span>
        </div>
      )}

      {paused && (
        <div className="notice notice-info">
          <span className="notice-main">
            <Pause size={15} className="notice-icon" aria-hidden="true" />
            <span className="notice-text">
              <span className="notice-title">{tr('pausedNoticeTitle')}</span>
              <span className="notice-sub">{tr('pausedNoticeDesc')}</span>
            </span>
          </span>
        </div>
      )}

      {suspended && (() => {
        const suspTime = formatSuspendTime(detail?.suspend_info?.created_at)
        const suspSize = detail?.suspend_info?.vmstate_size
          ? formatBytes(detail.suspend_info.vmstate_size, locale)
          : (detail?.memory ? formatMemory(detail.memory, locale) : '—')
        return (
          <div className="notice notice-info">
            <span className="notice-main">
              <Pause size={15} className="notice-icon" aria-hidden="true" />
              <span className="notice-text">
                <span className="notice-title">{tr('suspendedNoticeTitle')}</span>
                <span className="notice-sub">
                  {suspTime
                    ? tr('suspendedNoticeDescWithTime', { time: suspTime, size: suspSize })
                    : tr('suspendedNoticeDesc', { size: suspSize })}
                </span>
                {!vmCanSuspend && <span id={resumeHintId} className="notice-sub">{tr('resumeUnavailable')}</span>}
              </span>
            </span>
          </div>
        )
      })()}

      {pending.length > 0 && (
        <div className="notice notice-info">
          <span className="notice-main">
            <Info size={15} className="notice-icon" aria-hidden="true" />
            <span className="notice-text">
              <span className="notice-title">{running ? tr('pendingRestartHint') : tr('pendingTitle')}</span>
              <span className="notice-sub">{pending.map((p) => pendingChangeText(locale, p, host)).join(' · ')}</span>
            </span>
          </span>
          {running && (
            <Button busy={busyAction === 'restart'} disabled={busy} onClick={() => onAction('restart')}>
              {tr('restartToApply')}
            </Button>
          )}
        </div>
      )}

      {(host.data_root_drive_type === 'usb' || host.data_root_drive_type === 'removable' || host.data_root_drive_type === 'network') && (
        <div className="notice">
          <span className="notice-main">
            <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
            <span>{tr('diagExternalDriveWarn', { dir: host.data_root })}</span>
          </span>
        </div>
      )}

      {stats && (stats.disk_backing_depth_warn || (stats.disk_backing_depth ?? 0) >= 2 || stats.disk_backing_broken) && (
        <div className="notice">
          <span className="notice-main">
            <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
            <span>
              {stats.disk_backing_broken
                ? tr('diagBackingChainBroken', { depth: stats.disk_backing_depth ?? 1 })
                : tr('diagBackingChainWarn', { depth: stats.disk_backing_depth ?? 2 })}
            </span>
          </span>
        </div>
      )}

      {(host.memory_load_pct ?? 0) >= 85 && (
        <div className="notice">
          <span className="notice-main">
            <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
            <span>{tr('diagHighMemWarn', { pct: host.memory_load_pct ?? 0 })}</span>
          </span>
        </div>
      )}

      {detail && !isMacOS && detail.has_installer && (
        <div className="notice notice-info">
          <span className="notice-main">
            <Disc size={15} className="notice-icon" aria-hidden="true" />
            <span>{tr('isoAttachedNotice', { file: (detail.installer_path ?? '').split(/[\\/]/).pop() || detail.installer_path || '' })}</span>
          </span>
          <Button busy={busyAction === 'eject'} disabled={busy} onClick={() => onAction('eject')}>
            {tr('isoEjectBtn')}
          </Button>
        </div>
      )}

      {detail && isMacOS && !detail.has_installer && detail.disk_controller === 'ahci' && (
        <div className="notice notice-info">
          <span className="notice-main">
            <Info size={15} className="notice-icon" aria-hidden="true" />
            <span>{tr('diagAhciUpgradeHint')}</span>
          </span>
          <Button busy={busyAction === 'upgradeNVMe'} disabled={busy} onClick={() => onAction('upgradeNVMe')}>
            {tr('upgradeToNVMe')}
          </Button>
        </div>
      )}

      {detail && installing && (!installGuideEnabled || state === 'stopped') && (() => {
        const hasInstaller = detail.has_installer
        const isOffline = hasInstaller && /offline-installer/i.test(detail.installer_path ?? '')
        const badgeKey: I18nKey = !hasInstaller
          ? 'guideKindBuiltIn'
          : isOffline
            ? 'guideKindOffline'
            : 'guideKindOnline'
        if (installGuideEnabled) {
          return (
            <section className="card" aria-labelledby="guide-title">
              <h2 className="card-title" id="guide-title">
                {tr('guideTitle')}{' '}
                <span className="badge">{tr(badgeKey)}</span>
              </h2>
              <p className="card-desc">{tr('guideStartHint')}</p>
              <div className="card-foot">
                {!hasInstaller && (
                  <Button
                    icon={<Disc size={14} aria-hidden="true" />}
                    busy={busyAction === 'attachInstaller'}
                    disabled={busy}
                    onClick={() => onAction('attachInstaller')}
                  >
                    {tr('attachInstaller')}
                  </Button>
                )}
                <Button busy={busyAction === 'finishInstall'} disabled={busy} onClick={() => onAction('finishInstall')}>
                  {tr('finishInstall')}
                </Button>
              </div>
            </section>
          )
        }
        const finish = (
          <Button
            variant={running ? 'primary' : 'secondary'}
            busy={busyAction === 'finishInstall'}
            disabled={busy}
            onClick={() => onAction('finishInstall')}
          >
            {tr('finishInstall')}
          </Button>
        )
        // Each step's number is a checkbox the user ticks off (kept per VM).
        const step = (n: number, body: React.ReactNode) => {
          const done = doneSteps.includes(n)
          return (
            <li className={`guide-step${done ? ' is-done' : ''}`}>
              <button
                type="button"
                className={`guide-step-btn${done ? ' done' : ''}`}
                aria-pressed={done}
                onClick={() => toggleGuideStep(n)}
              >
                {done ? <Check size={12} aria-hidden="true" /> : n}
              </button>
              <span className="guide-step-body">{body}</span>
            </li>
          )
        }
        return (
          <section className="card" aria-labelledby="guide-title">
            <h2 className="card-title" id="guide-title">
              {tr('guideTitle')}{' '}
              <span className={`badge ${isOffline ? 'badge-ok' : ''}`}>{tr(badgeKey)}</span>
            </h2>
            {!hasInstaller ? (
              <>
                <ol className="guide-steps">
                  {step(1, tr('guideBuiltIn1'))}
                  {step(2, tr('guideBuiltIn2'))}
                  {step(3, tr('guideBuiltIn3'))}
                </ol>
                <div className="card-foot">
                  <Button
                    icon={<Disc size={14} aria-hidden="true" />}
                    busy={busyAction === 'attachInstaller'}
                    disabled={busy}
                    onClick={() => onAction('attachInstaller')}
                  >
                    {tr('attachInstaller')}
                  </Button>
                  {finish}
                </div>
              </>
            ) : isOffline ? (
              <>
                <ol className="guide-steps">
                  {step(1, tr('guideOffline1'))}
                  {step(2, (
                    <>
                      {tr('guideOffline2')}
                      <div className="cmd-line guide-cmd">
                        <code>{OFFLINE_INSTALL_CMD}</code>
                        <IconButton small label={tr('copy')} icon={<Copy size={14} />} onClick={() => onCopy(OFFLINE_INSTALL_CMD)} />
                        {running && (
                          <IconButton small label={tr('typeIntoVM')} icon={<Keyboard size={14} />} busy={busyAction === 'type'} disabled={busy} onClick={() => onTypeText(OFFLINE_INSTALL_CMD)} />
                        )}
                      </div>
                    </>
                  ))}
                  {step(3, tr('guideOffline3'))}
                </ol>
                <div className="card-foot">{finish}</div>
              </>
            ) : (
              <>
                <ol className="guide-steps">
                  {step(1, tr('guideStep1'))}
                  {step(2, tr('guideStep2'))}
                  {step(3, tr('guideStep3'))}
                </ol>
                <div className="card-foot">{finish}</div>
              </>
            )}
          </section>
        )
      })()}

      {/* Band 3: 2-Column Studio Bento Workspace Grid (Connect + Snapshots & Tech) */}
      {detail && (
      <div className={`vm-bento-grid${hasConnectCard ? '' : ' is-single'}`}>
      {hasConnectCard && (() => {
        const tools = hasCap('guest_tools') && !installing
        if (!tools && detail.ssh_port <= 0 && adbPort <= 0) return null
        const gtConnected = stats?.guest_tools_connected ?? detail.guest_tools_connected ?? false
        const gtMountMode = stats?.guest_tools_mount_mode || detail.guest_tools_mount_mode || ''
        const gtSleepActive = stats?.guest_tools_sleep_guard ?? detail.guest_tools_sleep_active ?? false
        const gtAgentVersion = stats?.guest_tools_agent_version ?? detail.guest_tools_agent_version ?? 0
        const gtTargetVersion = isMacOS ? GUEST_TOOLS_TARGET_VERSION : LINUX_GUEST_TOOLS_TARGET_VERSION
        const needsUpgrade = gtConnected && gtAgentVersion > 0 && gtAgentVersion < gtTargetVersion
        const gtAttachPending = running && pending.some(
          (p) => p.field === 'guest_tools' && (p.to === 'attached' || p.to === 'updated'),
        )
        // Plugin switched off: show the state and hide controls that would only fail.
        const gtOff = !!detail.guest_tools_disabled
        const gtAttached = detail.guest_tools_attached
        const needsInstallOrUpgrade = !gtConnected || needsUpgrade
        const showGuideButton = !gtOff && needsInstallOrUpgrade
        const showEjectButton = !gtOff && gtAttached
        const showToolsAction = showGuideButton || showEjectButton
        const guideButtonLabel: I18nKey = needsUpgrade ? 'gtUpdate' : 'gtInstall'

        // One status word per state; how files are shared goes in the tooltip.
        let gtTone: 'ok' | 'warn' | 'idle' = 'idle'
        let gtStatus: string
        let gtTip: string
        if (gtOff) {
          gtStatus = tr('gtStatusOff'); gtTip = tr('gtStatusOffTip')
        } else if (needsUpgrade) {
          gtTone = 'warn'
          gtStatus = tr('gtStatusUpgrade')
          gtTip = `${tr('gtDialogVersionBadge', { cur: gtAgentVersion, target: gtTargetVersion })} · ${tr(isMacOS ? 'guestToolsUpgradeHint' : 'gtLinuxUpgradeHint')}`
        } else if (gtConnected) {
          gtTone = 'ok'
          gtStatus = gtAgentVersion > 0
            ? tr('gtDialogConnectedBadge', { ver: gtAgentVersion })
            : tr('gtStatusConnected')
          gtTip = gtMountMode === 'webdav' ? tr('guestToolsModeWebDAV') : gtMountMode === 'sync' ? tr('guestToolsModeSync') : tr('gtStatusConnected')
        } else if (detail.guest_tools_configured) {
          gtStatus = running ? tr('gtStatusWaiting') : tr('gtStatusEnabled')
          gtTip = tr('gtStatusWaitingTip')
        } else {
          gtStatus = tr('gtStatusNone'); gtTip = tr('gtNotInstalledDesc')
        }
        const showPendingSub = !gtOff && gtAttachPending
        const showInstallCmd = !gtOff && detail.guest_tools_attached && !gtAttachPending && needsInstallOrUpgrade
        const sshText = sshUser ? `ssh -p ${detail.ssh_port} ${sshUser}@127.0.0.1` : sshCommand(detail.ssh_port)
        const sshTone: 'ok' | 'err' | 'idle' = !sshProbe
          ? 'idle'
          : sshProbe.status === 'ready'
            ? 'ok'
            : sshProbe.status === 'guest_ssh_disabled' || sshProbe.status === 'port_closed'
              ? 'err'
              : 'idle'
        const sshStatusLabel = sshTone === 'ok'
          ? tr('sshStatusReady')
          : sshTone === 'err'
            ? tr('sshStatusClosed')
            : tr('sshStatusPending')
        const sshStatusTip = sshProbe?.status === 'ready'
          ? tr('sshStatusReadyTip', { banner: sshProbe.banner || 'SSH-2.0' })
          : sshProbe?.status === 'guest_ssh_disabled'
            ? tr('sshStatusGuestOffTip')
            : sshProbe?.status === 'port_closed'
              ? tr('sshStatusPortClosedTip', { port: sshProbe.port || detail.ssh_port })
              : tr('sshStatusIdleTip')
        const sshPortPending = running && pending.some((p) => p.field === 'ssh_port' || p.field === 'network')
        const showSSHGuideBtn = running && sshNetOn && (
          sshPortPending || sshProbe?.status === 'guest_ssh_disabled' || sshProbe?.status === 'port_closed'
        )
        const showSSHEnableCmd = running && !sshPortPending && sshProbe?.status === 'guest_ssh_disabled'
        const enableSSHCmd = isMacOS ? MACOS_ENABLE_SSH_CMD : LINUX_ENABLE_SSH_CMD
        const gtInstallCmd = isMacOS ? GUEST_TOOLS_INSTALL_CMD : LINUX_GUEST_TOOLS_INSTALL_CMD
        const guestShareLabel = isMacOS ? '~/Desktop/ReimsShare' : '~/Lemon-Shared'

        const adbText = adbPort > 0 ? adbCommand(adbPort) : ''
        const adbTone: 'ok' | 'warn' | 'err' | 'idle' = !adbProbe
          ? 'idle'
          : adbProbe.status === 'ready'
            ? 'ok'
            : adbProbe.status === 'auth_required'
              ? 'warn'
              : adbProbe.status === 'guest_adb_disabled' || adbProbe.status === 'port_closed'
                ? 'err'
                : 'idle'
        const adbStatusLabel = adbTone === 'ok'
          ? tr('adbStatusReady')
          : adbTone === 'warn'
            ? tr('adbStatusAuth')
            : adbTone === 'err'
              ? tr('adbStatusClosed')
              : tr('adbStatusPending')
        const adbStatusTip = adbProbe?.status === 'ready'
          ? tr('adbStatusReadyTip', { banner: adbProbe.banner || 'adbd' })
          : adbProbe?.status === 'auth_required'
            ? tr('adbStatusAuthTip')
            : adbProbe?.status === 'guest_adb_disabled'
              ? tr('adbStatusGuestOffTip')
              : adbProbe?.status === 'port_closed'
                ? tr('adbStatusPortClosedTip', { port: adbProbe.port || adbPort })
                : tr('adbStatusIdleTip')

        const adbToolsTone: 'ok' | 'warn' | 'idle' = !running
          ? 'idle'
          : adbProbe && !adbProbe.adb_available
            ? 'warn'
            : adbCanQueryTools
              ? 'ok'
              : adbProbe?.status === 'auth_required'
                ? 'warn'
                : 'idle'
        const adbToolsStatusLabel = !running
          ? tr('adbToolsStatusStopped')
          : adbProbe && !adbProbe.adb_available
            ? tr('adbToolsStatusNoCli')
            : adbCanQueryTools
              ? tr('adbToolsStatusReady')
              : adbProbe?.status === 'auth_required'
                ? tr('adbStatusAuth')
                : tr('adbToolsStatusWaiting')
        const adbToolsStatusTip = !running
          ? tr('adbToolsStatusStoppedTip')
          : adbProbe && !adbProbe.adb_available
            ? tr('adbToolsStatusNoCliTip')
            : adbCanQueryTools
              ? tr('adbToolsStatusReadyTip')
              : adbProbe?.status === 'auth_required'
                ? tr('adbStatusAuthTip')
                : tr('adbToolsStatusWaitingTip')
        const adbDisplay = adbTools?.display ?? null
        const adbShareDir = adbTools?.share_dir || '/sdcard/Download/LemonShare'
        const adbActionDisabled = !!adbBusyKey || !adbCanQueryTools

        return (
          <section className="studio-card vm-bento-card vm-bento-main" aria-labelledby="conn-title">
            <div className="vm-bento-head">
              <div className="vm-bento-head-left">
                <span className="vm-bento-icon tone-connect" aria-hidden="true"><Plug size={15} /></span>
                <h2 className="vm-bento-title" id="conn-title">{tr('connGroup')}</h2>
              </div>
              {tools ? (
                <Tip label={gtTip}>
                  <span className={`conn-status is-${gtTone}`} tabIndex={0}>
                    <span className="conn-status-dot" aria-hidden="true" />
                    {gtStatus}
                  </span>
                </Tip>
              ) : adbPort > 0 && (
                <Tip label={adbToolsStatusTip}>
                  <span className={`conn-status is-${adbToolsTone}`} tabIndex={0}>
                    <span className="conn-status-dot" aria-hidden="true" />
                    {adbToolsStatusLabel}
                  </span>
                </Tip>
              )}
            </div>
            <div className="conn-list vm-bento-list">
              {adbPort > 0 && (
                <>
                  <div className="conn-row">
                    <div className="conn-main">
                      <span className="conn-row-icon" aria-hidden="true"><Smartphone size={14} /></span>
                      <span className="conn-title">{tr('adbTitle')}</span>
                      {running && adbNetOn && (
                        <Tip label={adbStatusTip}>
                          <span className={`conn-status is-${adbTone}`} tabIndex={0}>
                            <span className="conn-status-dot" aria-hidden="true" />
                            {adbStatusLabel}
                          </span>
                        </Tip>
                      )}
                    </div>
                    <div className="conn-ctrl">
                      <div className="ssh-pill">
                        <code>{adbText}</code>
                        <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(adbText)} />
                      </div>
                      {running && adbNetOn && (
                        <Button icon={<Activity size={13} aria-hidden="true" />} busy={adbProbeBusy} onClick={() => void checkADB(false)}>
                          {tr('adbCheckBtn')}
                        </Button>
                      )}
                      <Button icon={<Terminal size={13} aria-hidden="true" />} onClick={openADBTerminal}>
                        {tr('adbOpenTerminal')}
                      </Button>
                    </div>
                  </div>
                  {running && adbProbe && !adbProbe.adb_available && (
                    <div className="conn-row conn-sub">
                      <div className="conn-main">
                        <span className="conn-meta">{tr('adbInstallCliHint')}</span>
                      </div>
                    </div>
                  )}
                  <div className="conn-row">
                    <div className="conn-main">
                      <span className="conn-row-icon" aria-hidden="true"><Plug size={14} /></span>
                      <span className="conn-title">{tr('adbToolsTitle')}</span>
                      <Tip label={adbToolsStatusTip}>
                        <span className={`conn-status is-${adbToolsTone}`} tabIndex={0}>
                          <span className="conn-status-dot" aria-hidden="true" />
                          {adbToolsStatusLabel}
                        </span>
                      </Tip>
                    </div>
                    {adbCanQueryTools && (
                      <div className="conn-ctrl">
                        <Button
                          icon={<RefreshCw size={13} aria-hidden="true" />}
                          busy={adbToolsLoading}
                          disabled={!!adbBusyKey}
                          onClick={() => void refreshADBTools(false)}
                        >
                          {tr('adbToolsRefresh')}
                        </Button>
                      </div>
                    )}
                  </div>
                  {!adbCanQueryTools && !(running && adbProbe && !adbProbe.adb_available) && (
                    <div className="conn-row conn-sub">
                      <div className="conn-main">
                        <span className="conn-meta">
                          {running && adbProbe?.status === 'auth_required'
                            ? tr('adbStatusAuthTip')
                            : tr('adbToolsStoppedHint')}
                        </span>
                      </div>
                    </div>
                  )}
                  {adbCanQueryTools && (
                    <>
                      <div className="conn-row">
                        <div className="conn-main">
                          <span className="conn-row-icon" aria-hidden="true"><Package size={14} /></span>
                          <span className="conn-title">{tr('adbApkTitle')}</span>
                          <span className="conn-meta">{tr('adbApkDesc')}</span>
                        </div>
                        <div className="conn-ctrl">
                          <Button
                            icon={<Package size={13} aria-hidden="true" />}
                            busy={adbBusyKey === 'apk'}
                            disabled={adbActionDisabled}
                            onClick={() => void installADBAPK()}
                          >
                            {tr('adbApkBtn')}
                          </Button>
                        </div>
                      </div>
                      <div className="conn-row">
                        <div className="conn-main">
                          <span className="conn-row-icon" aria-hidden="true"><FolderOpen size={14} /></span>
                          <span className="conn-title">{tr('adbTransferTitle')}</span>
                          <span className="conn-meta mono" title={adbShareDir}>{adbShareDir}</span>
                        </div>
                        <div className="conn-ctrl">
                          <Button
                            icon={<Upload size={13} aria-hidden="true" />}
                            busy={adbBusyKey === 'push'}
                            disabled={adbActionDisabled}
                            onClick={() => void pushADBFile()}
                          >
                            {tr('adbPushBtn')}
                          </Button>
                          <Button
                            icon={<Download size={13} aria-hidden="true" />}
                            busy={adbBusyKey === 'pull'}
                            disabled={adbActionDisabled}
                            onClick={() => void pullADBFiles()}
                          >
                            {tr('adbPullBtn')}
                          </Button>
                        </div>
                      </div>
                      <div className="conn-row">
                        <div className="conn-main">
                          <span className="conn-row-icon" aria-hidden="true"><Globe size={14} /></span>
                          <span className="conn-title">{tr('adbProxyTitle')}</span>
                          {adbTools?.proxy_synced ? (
                            <span className="conn-status is-ok">
                              <span className="conn-status-dot" aria-hidden="true" />
                              {tr('adbProxySynced', { addr: adbTools.guest_proxy || adbTools.proxy_target || '' })}
                            </span>
                          ) : adbTools?.guest_proxy ? (
                            <span className="conn-status is-warn">
                              <span className="conn-status-dot" aria-hidden="true" />
                              {tr('adbProxyCustom', { addr: adbTools.guest_proxy })}
                            </span>
                          ) : adbTools?.proxy_share_enabled && adbTools?.proxy_target ? (
                            <span className="conn-meta">{tr('adbProxyStale', { addr: adbTools.proxy_target })}</span>
                          ) : (
                            <span className="conn-meta">{tr('adbProxyOffHint')}</span>
                          )}
                        </div>
                        <div className="conn-ctrl">
                          <Switch
                            label={tr('adbProxyTitle')}
                            checked={!!adbTools?.proxy_synced}
                            disabled={adbActionDisabled}
                            onChange={(checked) => void toggleADBProxySync(checked)}
                          />
                        </div>
                      </div>
                      <div className="conn-row">
                        <div className="conn-main">
                          <span className="conn-row-icon" aria-hidden="true"><Clock size={14} /></span>
                          <span className="conn-title">{tr('adbTimezoneTitle')}</span>
                          {adbTools?.timezone_synced && adbTools.guest_timezone ? (
                            <span className="conn-status is-ok">
                              <span className="conn-status-dot" aria-hidden="true" />
                              {tr('adbTimezoneSynced', { tz: adbTools.guest_timezone })}
                            </span>
                          ) : (
                            <span className="conn-meta">
                              {tr('adbTimezoneDiff', {
                                guest: adbTools?.guest_timezone || '—',
                                host: adbTools?.host_timezone || '—',
                              })}
                            </span>
                          )}
                        </div>
                        <div className="conn-ctrl">
                          <Button
                            icon={<Clock size={13} aria-hidden="true" />}
                            busy={adbBusyKey === 'timezone'}
                            disabled={adbActionDisabled || !adbTools?.host_timezone}
                            onClick={() => void syncADBTimezone()}
                          >
                            {tr('adbTimezoneSyncBtn')}
                          </Button>
                        </div>
                      </div>
                      {adbDisplay && (
                        <div className="conn-row">
                          <div className="conn-main">
                            <span className="conn-row-icon" aria-hidden="true"><Monitor size={14} /></span>
                            <span className="conn-title">{tr('adbDisplayTitle')}</span>
                            <span className="conn-meta">
                              {tr('adbDisplayMeta', {
                                size: (adbDisplay.override_size || adbDisplay.physical_size || '—').replace('x', ' × '),
                                dpi: adbDisplay.effective_dpi || adbDisplay.physical_density || 160,
                              })}
                            </span>
                          </div>
                          <div className="conn-ctrl">
                            <Segmented<number>
                              label={tr('adbDisplayTitle')}
                              value={adbDisplay.override_density || 0}
                              onChange={(dpi) => void applyADBDensity(dpi)}
                              options={[
                                { value: 0, label: tr('adbDensityDefault'), disabled: adbActionDisabled },
                                { value: 200, label: '200', disabled: adbActionDisabled },
                                { value: 240, label: '240', disabled: adbActionDisabled },
                                { value: 320, label: '320', disabled: adbActionDisabled },
                              ]}
                            />
                          </div>
                        </div>
                      )}
                      <div className="conn-row">
                        <div className="conn-main">
                          <span className="conn-row-icon" aria-hidden="true"><RotateCw size={14} /></span>
                          <span className="conn-title">{tr('adbOrientTitle')}</span>
                          <span className="conn-meta">{tr('adbOrientDesc')}</span>
                        </div>
                        <div className="conn-ctrl">
                          <Segmented<ADBOrientation>
                            label={tr('adbOrientTitle')}
                            value={adbTools?.orientation ?? 'auto'}
                            onChange={(mode) => void applyADBOrientation(mode)}
                            options={[
                              { value: 'auto', label: tr('adbOrientAuto'), disabled: adbActionDisabled },
                              { value: 'portrait', label: tr('adbOrientPortrait'), disabled: adbActionDisabled },
                              { value: 'landscape', label: tr('adbOrientLandscape'), disabled: adbActionDisabled },
                            ]}
                          />
                        </div>
                      </div>
                    </>
                  )}
                </>
              )}
              {detail.ssh_port > 0 && (
                <>
                  <div className="conn-row">
                    <div className="conn-main">
                      <span className="conn-row-icon" aria-hidden="true"><Terminal size={14} /></span>
                      <span className="conn-title">SSH</span>
                      {running && sshNetOn && (
                        <Tip label={sshStatusTip}>
                          <span className={`conn-status is-${sshTone}`} tabIndex={0}>
                            <span className="conn-status-dot" aria-hidden="true" />
                            {sshStatusLabel}
                          </span>
                        </Tip>
                      )}
                    </div>
                    <div className="conn-ctrl">
                      <div className="ssh-pill">
                        <code>{sshText}</code>
                        <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(sshText)} />
                      </div>
                      {showSSHGuideBtn && (
                        <Button
                          icon={<LifeBuoy size={13} aria-hidden="true" />}
                          disabled={busy}
                          onClick={() => setSshGuideDialogOpen(true)}
                        >
                          {tr(sshProbe?.status === 'guest_ssh_disabled' && !sshPortPending ? 'sshEnableBtn' : 'sshFixBtn')}
                        </Button>
                      )}
                      {running && sshNetOn && (
                        <Button icon={<Activity size={13} aria-hidden="true" />} busy={sshProbeBusy} onClick={() => void checkSSH(false)}>
                          {tr('sshCheckBtn')}
                        </Button>
                      )}
                      <Button icon={<Terminal size={13} aria-hidden="true" />} onClick={openSSHTerminal}>
                        {tr('sshOpenTerminal')}
                      </Button>
                      <Menu.Root
                        dir={localeDir(locale)}
                        open={sshMenuOpen}
                        onOpenChange={(o) => {
                          if (o) sshPointerClosed.current = false
                          setSshMenuOpen(o)
                        }}
                      >
                        <Tip label={tr('sshMore')} disabled={sshMenuOpen}>
                          <Menu.Trigger asChild>
                            <button
                              type="button"
                              className="icon-btn sm"
                              aria-label={tr('sshMore')}
                              onPointerDown={() => { sshOpenedByPointer.current = true }}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter' || e.key === ' ' || e.key === 'ArrowDown') {
                                  sshOpenedByPointer.current = false
                                }
                              }}
                            >
                              <Ellipsis size={14} />
                            </button>
                          </Menu.Trigger>
                        </Tip>
                        <Menu.Portal>
                          <Menu.Content
                            className="menu"
                            align="end"
                            sideOffset={4}
                            collisionPadding={8}
                            onPointerDownCapture={(e) => {
                              if (!(e.target as HTMLElement | null)?.closest('[data-disabled]')) {
                                sshPointerClosed.current = true
                              }
                            }}
                            onKeyDownCapture={() => { sshPointerClosed.current = false }}
                            onPointerDownOutside={() => { sshPointerClosed.current = true }}
                            onCloseAutoFocus={(e) => {
                              if (
                                sshOpenedByPointer.current
                                || sshPointerClosed.current
                                || hasVisibleDialog()
                              ) {
                                e.preventDefault()
                              }
                            }}
                          >
                            <Menu.Item className="menu-item" onSelect={writeSSHConfig}>
                              <FileCode2 size={14} /> {tr('sshWriteConfig')}
                            </Menu.Item>
                            <Menu.Item className="menu-item" onSelect={openVSCodeSSH}>
                              <Code2 size={14} /> {tr('sshOpenVSCode')}
                            </Menu.Item>
                            <Menu.Item className="menu-item" onSelect={() => setSshGuideDialogOpen(true)}>
                              <LifeBuoy size={14} /> {tr('sshGuideMenu')}
                            </Menu.Item>
                            <Menu.Separator className="menu-sep" />
                            <Menu.Item className="menu-item" onSelect={() => { setSshUserDraft(sshUser); setSshUserDialog(true) }}>
                              <UserRound size={14} /> {tr('sshSetUser')}
                            </Menu.Item>
                          </Menu.Content>
                        </Menu.Portal>
                      </Menu.Root>
                    </div>
                  </div>
                  {sshPortPending && (
                    <div className="conn-row conn-sub">
                      <div className="conn-main">
                        <span className="conn-meta">{tr('sshPendingSub')}</span>
                      </div>
                      <div className="conn-ctrl">
                        <Button
                          icon={<RotateCw size={13} aria-hidden="true" />}
                          busy={busyAction === 'restart'}
                          disabled={busy}
                          onClick={() => onAction('restart')}
                        >
                          {tr('restartToApply')}
                        </Button>
                      </div>
                    </div>
                  )}
                  {showSSHEnableCmd && (
                    <div className="conn-row conn-sub">
                      <div className="conn-main">
                        <span className="conn-meta">{tr(isMacOS ? 'sshEnableSub' : 'sshEnableLinuxSub')}</span>
                      </div>
                      <div className="conn-ctrl conn-ctrl-grow">
                        <div className="ssh-pill">
                          <code title={enableSSHCmd}>{enableSSHCmd}</code>
                          <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(enableSSHCmd)} />
                          <IconButton
                            small
                            label={tr('typeIntoVM')}
                            icon={<Keyboard size={13} />}
                            busy={busyAction === 'type'}
                            disabled={busy}
                            onClick={() => onTypeText(enableSSHCmd)}
                          />
                        </div>
                      </div>
                    </div>
                  )}
                </>
              )}
              {tools && (
                <div className="conn-row">
                  <div className="conn-main">
                    <span className="conn-row-icon" aria-hidden="true"><Plug size={14} /></span>
                    <span className="conn-title">{tr('guestToolsTitle')}</span>
                    <Tip label={gtTip}>
                      <span className={`conn-status is-${gtTone}`} tabIndex={0}>
                        <span className="conn-status-dot" aria-hidden="true" />
                        {gtStatus}
                      </span>
                    </Tip>
                  </div>
                  {suspended && showToolsAction && (
                    <span id={guestToolsHintId} className="hint">{tr('suspendedGuestToolsHint')}</span>
                  )}
                  <div className="conn-ctrl">
                    {showGuideButton && (
                      <Button
                        variant={gtAttached || detail.guest_tools_configured || guestToolsLocked ? 'secondary' : 'primary'}
                        icon={<Disc size={13} aria-hidden="true" />}
                        busy={busyAction === 'attachGuestTools' || busyAction === 'attachAndRestartGuestTools'}
                        disabled={busy || guestToolsLocked}
                        aria-describedby={suspended ? guestToolsHintId : undefined}
                        onClick={() => setGuestToolsDialogOpen(true)}
                      >
                        {tr(guideButtonLabel)}
                      </Button>
                    )}
                    {showEjectButton && (
                      <Button
                        variant="secondary"
                        busy={busyAction === 'detachGuestTools'}
                        disabled={busy || guestToolsLocked}
                        aria-describedby={suspended ? guestToolsHintId : undefined}
                        onClick={() => onAction('detachGuestTools')}
                      >
                        {tr('detachGuestTools')}
                      </Button>
                    )}
                  </div>
                </div>
              )}
              {tools && showPendingSub && (
                <div className="conn-row conn-sub">
                  <div className="conn-main">
                    <span className="conn-meta">{tr(isMacOS ? 'gtInstallPendingSub' : 'gtLinuxInstallPendingSub')}</span>
                  </div>
                  <div className="conn-ctrl">
                    <Button
                      icon={<RotateCw size={13} aria-hidden="true" />}
                      busy={busyAction === 'restart' || busyAction === 'attachAndRestartGuestTools'}
                      disabled={busy}
                      onClick={() => onAction('restart')}
                    >
                      {tr('restartToApply')}
                    </Button>
                  </div>
                </div>
              )}
              {tools && showInstallCmd && (
                <div className="conn-row conn-sub">
                  <div className="conn-main">
                    <span className="conn-meta">{tr(running ? (isMacOS ? 'gtInstallSub' : 'gtLinuxInstallSub') : (isMacOS ? 'gtInstallStoppedSub' : 'gtLinuxInstallStoppedSub'))}</span>
                  </div>
                  <div className="conn-ctrl conn-ctrl-grow">
                    <div className="ssh-pill">
                      <code title={gtInstallCmd}>{gtInstallCmd}</code>
                      <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(gtInstallCmd)} />
                      {running && (
                        <IconButton small label={tr('typeIntoVM')} icon={<Keyboard size={13} />} busy={busyAction === 'type'} disabled={busy} onClick={() => onTypeText(gtInstallCmd)} />
                      )}
                    </div>
                  </div>
                </div>
              )}
              {tools && !gtOff && (
                <div className="conn-row">
                  <div className="conn-main">
                    <span className="conn-row-icon" aria-hidden="true"><FolderOpen size={14} /></span>
                    <span className="conn-title">{tr('sharedFolder')}</span>
                    <span className="conn-meta mono" title={guestShareLabel}>{guestShareLabel}</span>
                  </div>
                  <div className="conn-ctrl">
                    <Button icon={<Upload size={13} aria-hidden="true" />} disabled={busy} onClick={onDeliverFile}>{tr('deliverFileShort')}</Button>
                    <Button icon={<FolderOpen size={13} aria-hidden="true" />} disabled={busy} onClick={() => onAction('openSharedFolder')}>{tr('openShort')}</Button>
                  </div>
                </div>
              )}
              {tools && !gtOff && (
                <div className="conn-row">
                  <div className="conn-main">
                    <span className="conn-row-icon" aria-hidden="true"><Moon size={14} /></span>
                    <span className="conn-title">{tr(isMacOS ? 'guestToolsPreventSleep' : 'linuxGuestToolsPreventSleep')}</span>
                    {gtSleepActive && (
                      <span className="conn-meta ok-text"><Activity size={12} aria-hidden="true" /> {tr('guestToolsSleepActive')}</span>
                    )}
                  </div>
                  <div className="conn-ctrl">
                    <Switch label={tr(isMacOS ? 'guestToolsPreventSleep' : 'linuxGuestToolsPreventSleep')} checked={!!detail.guest_tools_prevent_sleep} onChange={onTogglePreventSleep} />
                  </div>
                </div>
              )}
              {canUseHostDNS && (() => {
                const dnsEnabled = hostDNS?.host_dns_enabled ?? false
                const dnsActive = hostDNS?.host_dns_active ?? false
                const dnsStale = hostDNS?.host_dns_config_stale ?? false
                const dnsReported = hostDNS?.host_dns_reported ?? false
                const toolsAttached = !!detail.guest_tools_attached
                const applyReady = !isMacOS || toolsAttached
                const applyCmd = isMacOS ? HOST_DNS_APPLY_CMD : LINUX_HOST_DNS_APPLY_CMD
                const disableCmd = isMacOS
                  ? (toolsAttached ? HOST_DNS_DISABLE_CMD : 'sh /private/etc/reims-host-dns/Disable-Host-DNS.command')
                  : LINUX_HOST_DNS_DISABLE_CMD
                const showApplySub = dnsEnabled && (dnsStale || !dnsActive)
                const showDisableSub = dnsActive || dnsStale || (dnsEnabled && running && !dnsReported)

                let dnsStatus: React.ReactNode
                if (hostDNSLoadErr && hostDNS === null) {
                  dnsStatus = <span className="conn-meta danger-text">{hostDNSLoadErr}</span>
                } else if (dnsEnabled && dnsReported && dnsStale) {
                  dnsStatus = (
                    <span className="conn-status is-warn">
                      <span className="conn-status-dot" aria-hidden="true" />
                      {tr('hostDNSStatusStale')}
                    </span>
                  )
                } else if (dnsEnabled && dnsReported && dnsActive) {
                  dnsStatus = (
                    <span className="conn-status is-ok">
                      <span className="conn-status-dot" aria-hidden="true" />
                      {tr('hostDNSStatusActive')}
                    </span>
                  )
                } else if (dnsEnabled) {
                  dnsStatus = (
                    <span className="conn-status">
                      <span className="conn-status-dot" aria-hidden="true" />
                      {tr('hostDNSStatusPending')}
                    </span>
                  )
                } else if (dnsReported && (dnsActive || dnsStale)) {
                  dnsStatus = (
                    <span className="conn-status is-warn">
                      <span className="conn-status-dot" aria-hidden="true" />
                      {tr(isMacOS ? 'hostDNSStatusStillActive' : 'linuxHostDNSStatusStillActive')}
                    </span>
                  )
                } else {
                  dnsStatus = (
                    <span className="conn-meta" title={tr('hostDNSOffHint')}>
                      {tr('hostDNSOffHint')}
                    </span>
                  )
                }

                return (
                  <>
                    <div className="conn-row">
                      <div className="conn-main">
                        <span className="conn-row-icon" aria-hidden="true"><Globe size={14} /></span>
                        <span className="conn-title">{tr('guestToolsHostDNS')}</span>
                        {dnsStatus}
                      </div>
                      <div className="conn-ctrl">
                        <Switch
                          label={tr('guestToolsHostDNS')}
                          checked={dnsEnabled}
                          disabled={busy || guestToolsLocked || hostDNSBusy || hostDNS === null || (dnsEnabled && (dnsActive || dnsStale))}
                          onChange={(checked) => void handleToggleHostDNS(checked)}
                        />
                      </div>
                    </div>
                    {showApplySub && (
                      <div className="conn-row conn-sub">
                        <div className="conn-main">
                          <span className="conn-meta">
                            {tr(
                              !applyReady
                                ? 'hostDNSAttachHint'
                                : dnsStale
                                  ? (isMacOS ? 'hostDNSStaleHint' : 'linuxHostDNSStaleHint')
                                  : (isMacOS ? 'hostDNSApplyHint' : 'linuxHostDNSApplyHint'),
                            )}
                          </span>
                        </div>
                        {applyReady && (
                          <div className="conn-ctrl conn-ctrl-grow">
                            <div className="ssh-pill">
                              <code title={applyCmd}>{applyCmd}</code>
                              <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(applyCmd)} />
                              {running && (
                                <IconButton small label={tr('typeIntoVM')} icon={<Keyboard size={13} />} busy={busyAction === 'type'} disabled={busy} onClick={() => onTypeText(applyCmd)} />
                              )}
                            </div>
                          </div>
                        )}
                      </div>
                    )}
                    {showDisableSub && (
                      <div className="conn-row conn-sub">
                        <div className="conn-main">
                          <span className="conn-meta">{tr(isMacOS ? 'hostDNSDisableCmdHint' : 'linuxHostDNSDisableCmdHint')}</span>
                        </div>
                        <div className="conn-ctrl conn-ctrl-grow">
                          <div className="ssh-pill">
                            <code title={disableCmd}>{disableCmd}</code>
                            <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(disableCmd)} />
                            {running && (
                              <IconButton small label={tr('typeIntoVM')} icon={<Keyboard size={13} />} busy={busyAction === 'type'} disabled={busy} onClick={() => onTypeText(disableCmd)} />
                            )}
                          </div>
                        </div>
                      </div>
                    )}
                  </>
                )
              })()}
              {isMacOS && tools && !gtOff && detail.guest_tools_attached && (() => {
                const perfCmd = macPerfMode === 'minimal'
                  ? MACOS_OPTIMIZE_MINIMAL_UI_CMD
                  : macPerfMode === 'restore'
                    ? MACOS_RESTORE_DEFAULTS_CMD
                    : MACOS_OPTIMIZE_CMD
                return (
                  <>
                    <div className="conn-row">
                      <div className="conn-main">
                        <span className="conn-row-icon" aria-hidden="true"><Activity size={14} /></span>
                        <span className="conn-title">{tr('macPerfTitle')}</span>
                        <span className="conn-meta">{tr('macPerfDesc')}</span>
                      </div>
                      <div className="conn-ctrl">
                        <Segmented<'standard' | 'minimal' | 'restore'>
                          label={tr('macPerfTitle')}
                          value={macPerfMode}
                          onChange={setMacPerfMode}
                          options={[
                            { value: 'standard', label: tr('macPerfStandard') },
                            { value: 'minimal', label: tr('macPerfMinimalUI') },
                            { value: 'restore', label: tr('macPerfRestore') },
                          ]}
                        />
                      </div>
                    </div>
                    <div className="conn-row conn-sub">
                      <div className="conn-main">
                        <span className="conn-meta">{tr('macPerfRunHint')}</span>
                      </div>
                      <div className="conn-ctrl conn-ctrl-grow">
                        <div className="ssh-pill">
                          <code title={perfCmd}>{perfCmd}</code>
                          <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(perfCmd)} />
                          {running && (
                            <IconButton small label={tr('typeIntoVM')} icon={<Keyboard size={13} />} busy={busyAction === 'type'} disabled={busy} onClick={() => onTypeText(perfCmd)} />
                          )}
                        </div>
                      </div>
                    </div>
                  </>
                )
              })()}
            </div>
          </section>
        )
      })()}

      <div className="vm-bento-side">
      {showSnapshots && (
        <section className="studio-card vm-bento-card">
          <div className="vm-bento-head">
            <div className="vm-bento-head-left">
              <span className="vm-bento-icon tone-snap" aria-hidden="true"><History size={15} /></span>
              <div className="vm-bento-head-copy">
                <div className="vm-bento-title-row">
                  <h2 className="vm-bento-title">{tr('snapshotsTitle')}</h2>
                  <span className="section-count mono tnum">{snapshots.length}</span>
                </div>
                <span className="vm-bento-sub">{tr('snapshotHint')}</span>
              </div>
            </div>
            <Tip label={running || suspended || transitioning ? tr('snapshotStopFirst') : tr('snapshotCreate')}>
              <span>
                <Button
                  variant="secondary"
                  icon={<Plus size={13} aria-hidden="true" />}
                  disabled={running || suspended || transitioning || !!snapBusy}
                  onClick={() => setCreatingSnap((v) => !v)}
                >
                  {tr('snapshotCreate')}
                </Button>
              </span>
            </Tip>
          </div>
          <div className="conn-list vm-bento-list">
            {creatingSnap && (
              <div className="snap-create-bar">
                <input
                  className="input"
                  value={snapDraft}
                  maxLength={64}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder={tr('snapshotNamePlaceholder')}
                  autoFocus
                  onChange={(e) => setSnapDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && snapDraft.trim()) { e.preventDefault(); void handleCreateSnapshot() }
                    if (e.key === 'Escape') { e.preventDefault(); setCreatingSnap(false) }
                  }}
                />
                <Button variant="primary" busy={snapBusy === 'create'} disabled={!snapDraft.trim() || !!snapBusy} onClick={() => void handleCreateSnapshot()}>
                  {tr('save')}
                </Button>
                <Button variant="ghost" onClick={() => setCreatingSnap(false)}>{tr('cancel')}</Button>
              </div>
            )}
            {snapshots.length === 0 ? (
              <div className="vm-snap-empty">
                <span className="vm-snap-empty-icon" aria-hidden="true"><History size={18} /></span>
                <span className="vm-snap-empty-text">{tr('snapshotEmpty')}</span>
              </div>
            ) : (
              snapshots.map((s) => (
                <div className="conn-row" key={s.id || s.name}>
                  <div className="conn-main">
                    <span className="conn-title">{s.name}</span>
                    {s.created_at > 0 && <span className="conn-meta tnum">{formatSnapTime(s.created_at)}</span>}
                  </div>
                  <div className="conn-ctrl">
                    <Button
                      icon={<RotateCcw size={13} aria-hidden="true" />}
                      busy={snapBusy === `restore:${s.name}`}
                      disabled={running || suspended || transitioning || !!snapBusy}
                      onClick={() => setRestoreTarget(s.name)}
                    >
                      {tr('snapshotRestore')}
                    </Button>
                    <IconButton
                      small
                      label={tr('snapshotDelete')}
                      icon={<Trash size={14} />}
                      busy={snapBusy === `delete:${s.name}`}
                      disabled={running || suspended || transitioning || !!snapBusy}
                      onClick={() => void handleDeleteSnapshot(s.name)}
                    />
                  </div>
                </div>
              ))
            )}
          </div>
        </section>
      )}

      <details className="studio-card tech vm-tech-card">
        <summary className="vm-tech-summary">
          <span className="vm-bento-head-left">
            <span className="vm-bento-icon tone-tech" aria-hidden="true"><Info size={15} /></span>
            <span className="vm-bento-title">{tr('techInfo')}</span>
          </span>
          <ChevronRight size={15} className="vm-tech-chevron" aria-hidden="true" />
        </summary>
        <div className="tech-body vm-tech-body">
          <div className="vm-tech-actions">
            <Button variant="ghost" icon={<FolderOpen size={13} aria-hidden="true" />} onClick={() => onAction('openFolder')}>
              {tr('openFolder')}
            </Button>
            <Button variant="ghost" icon={<Copy size={13} aria-hidden="true" />} onClick={copyTechSummary}>
              {tr('copyTechInfo')}
            </Button>
          </div>
          <dl className="kv-list vm-tech-kv">
            <dt>{tr('fieldVMName')}</dt><dd className="mono">{name}</dd>
            <dt>{tr('fieldKind')}</dt><dd>{detail.kind || '—'}</dd>
            <dt>{tr('fieldCPUModel')}</dt><dd className="mono">{detail.cpu_model || 'auto'}</dd>
            <dt>{tr('fieldGraphicsBackend')}</dt><dd>{detail.graphics}</dd>
            {detail.gpu && detail.gpu !== 'auto' && (<><dt>{tr('fieldICD')}</dt><dd className="mono">{detail.gpu}</dd></>)}
            <dt>{tr('resolution')}</dt><dd>{detail.displays} × {resolutionValue}</dd>
            <dt>{tr('fieldController')}</dt><dd>{detail.disk_controller}</dd>
            <dt>{tr('fieldDisk')}</dt><dd className="mono">{detail.disk}</dd>
            <dt>{tr('fieldNetwork')}</dt><dd className="mono">{detail.network_summary || tr('off')}</dd>
            <dt>{tr('fieldAudio')}</dt><dd>{detail.audio_raw || tr('off')}</dd>
            {detail.guest_lang && (<><dt>{tr('guestLang')}</dt><dd className="mono">{detail.guest_lang}</dd></>)}
            <dt>{tr('fieldDir')}</dt><dd className="mono">{detail.directory}</dd>
          </dl>
        </div>
      </details>
      </div>
      </div>
      )}

      {/* These keys only work inside the VM window, so they show while it runs. */}
      {detail && running && (!isMacOS || detail.graphics === 'vmware-svga' ? (
        <p className="vm-footnote">
          <kbd>Ctrl+Alt+F</kbd> {tr('shortcutBarFullscreen')}
          <span className="sep">·</span>
          <kbd>Ctrl+Alt+G</kbd> {tr('shortcutBarRelease')}
        </p>
      ) : (!detail.capture_supported || detail.capture) ? (
        <p className="vm-footnote">
          <kbd>Ctrl+Alt+Win</kbd> {tr('shortcutBarRelease')}
        </p>
      ) : null)}

      {sshUserDialog && (
        <Alert.Root open onOpenChange={(open) => { if (!open) setSshUserDialog(false) }}>
          <Alert.Portal>
            <Alert.Overlay className="overlay" />
            <Alert.Content className="dialog sm">
              <div className="dialog-body">
                <Alert.Title className="dialog-title">{tr('sshUserTitle')}</Alert.Title>
                <Alert.Description className="dialog-desc">{tr('sshUserDesc')}</Alert.Description>
                <div className="field field-spaced">
                  <input
                    className="input mono"
                    value={sshUserDraft}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder={tr('sshUserPlaceholder')}
                    autoFocus
                    onChange={(e) => setSshUserDraft(e.target.value)}
                    onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); void saveSSHUser() } }}
                  />
                </div>
              </div>
              <div className="dialog-foot">
                <Alert.Cancel asChild><button type="button" className="btn">{tr('cancel')}</button></Alert.Cancel>
                <Alert.Action asChild>
                  <button type="button" className="btn btn-primary" onClick={() => void saveSSHUser()}>{tr('save')}</button>
                </Alert.Action>
              </div>
            </Alert.Content>
          </Alert.Portal>
        </Alert.Root>
      )}

      {sshGuideDialogOpen && detail && detail.ssh_port > 0 && (
        <SSHGuideDialog
          locale={locale}
          vmName={name}
          displayName={shownName}
          isMacOS={isMacOS}
          state={state}
          networkOn={!!detail.network}
          sshPort={detail.ssh_port}
          sshCommandText={sshUser ? `ssh -p ${detail.ssh_port} ${sshUser}@127.0.0.1` : sshCommand(detail.ssh_port)}
          sshProbe={sshProbe}
          sshProbeBusy={sshProbeBusy}
          pending={pending}
          busyAction={busyAction}
          onClose={() => setSshGuideDialogOpen(false)}
          onAction={onAction}
          onCheckSSH={(quiet) => void checkSSH(quiet)}
          onOpenTerminal={openSSHTerminal}
          onCopy={onCopy}
          onTypeText={onTypeText}
        />
      )}

      {guestToolsDialogOpen && detail && !detail.guest_tools_disabled && (
        <GuestToolsDialog
          locale={locale}
          vmName={name}
          displayName={shownName}
          state={state}
          detail={detail}
          stats={stats}
          pending={pending}
          busyAction={busyAction}
          onClose={() => setGuestToolsDialogOpen(false)}
          onAction={onAction}
          onCopy={onCopy}
          onTypeText={onTypeText}
        />
      )}

      {restoreTarget && (
        <Alert.Root open onOpenChange={(open) => { if (!open) setRestoreTarget(null) }}>
          <Alert.Portal>
            <Alert.Overlay className="overlay" />
            <Alert.Content className="dialog sm">
              <div className="dialog-body">
                <Alert.Title className="dialog-title">{tr('snapshotRestoreTitle', { name: restoreTarget })}</Alert.Title>
                <Alert.Description className="dialog-desc">{tr('snapshotRestoreDesc')}</Alert.Description>
              </div>
              <div className="dialog-foot">
                <Alert.Cancel asChild><button type="button" className="btn">{tr('cancel')}</button></Alert.Cancel>
                <Alert.Action asChild>
                  <button type="button" className="btn btn-danger" onClick={() => void handleRestoreSnapshot(restoreTarget)}>
                    {tr('snapshotRestore')}
                  </button>
                </Alert.Action>
              </div>
            </Alert.Content>
          </Alert.Portal>
        </Alert.Root>
      )}
    </div>
  )
}

/**
 * The VM's own screen as its picture (as UTM and Parallels do): live while it
 * runs (click to bring its window forward; a camera button copies a
 * screenshot), the last frame dimmed while it is stopped (hover shows a start
 * button), and its macOS version artwork until a frame exists. Each new frame
 * fades in over the previous one.
 */
const VMScreen: React.FC<{
  thumb: VMThumbnail | null
  art: React.ReactNode
  portrait?: boolean
  running: boolean
  stateLabel: string
  startLabel: string
  showLabel: string
  shotLabel: string
  onStart?: () => void
  onShow?: () => void
  onScreenshot?: () => void
}> = ({ thumb, art, portrait = false, running, stateLabel, startLabel, showLabel, shotLabel, onStart, onShow, onScreenshot }) => {
  const prev = useRef<string>('')
  const shown = thumb?.data_url ?? ''
  const under = prev.current !== shown ? prev.current : ''
  useEffect(() => { prev.current = shown }, [shown])

  // The page's own buttons are the keyboard path; the screen is a pointer shortcut.
  const act = onShow ?? onStart
  const overlay = onShow ? (
    <span className="vm-screen-chip" aria-hidden="true"><AppWindow size={13} /> {showLabel}</span>
  ) : onStart ? (
    <span className="vm-screen-play" aria-hidden="true"><Play size={18} fill="currentColor" /></span>
  ) : null

  return (
    <div
      className={`vm-display-unit${act ? ' is-actionable' : ''}`}
      onClick={act}
      title={onShow ? showLabel : onStart ? startLabel : undefined}
    >
      <div
        className={`vm-screen${running ? ' is-live' : ' is-idle'}${portrait ? ' is-portrait' : ''}`}
        style={shown && under ? { backgroundImage: `url(${under})` } : undefined}
      >
        {shown ? <img key={thumb?.captured_at} className="vm-screen-img" src={shown} alt="" draggable={false} /> : art}
        <div className="vm-screen-scrim" aria-hidden="true" />
        <span className={`vm-screen-badge${running ? ' is-live' : ''}`} aria-hidden="true">
          <span className="vm-screen-badge-dot" />
          <span>{running ? 'LIVE' : stateLabel}</span>
        </span>
        {running && shown && onScreenshot && (
          <Tip label={shotLabel} side="left">
            <button
              type="button"
              className="vm-screen-shot"
              aria-label={shotLabel}
              onClick={(e) => { e.stopPropagation(); onScreenshot() }}
            >
              <Camera size={14} aria-hidden="true" />
            </button>
          </Tip>
        )}
        {overlay}
      </div>
    </div>
  )
}

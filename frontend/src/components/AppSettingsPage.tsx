import { ArrowLeft, Check, ChevronDown, ChevronUp, CircleAlert, FolderOpen, Keyboard, Plus, PowerOff, RotateCcw, Trash2 } from 'lucide-react'
import React, { useCallback, useEffect, useRef, useState } from 'react'
import '../i18n/domains/settings.gen'
import { getLocaleOptions, I18nKey, parseAppError, t } from '../i18n'
import {
  CUSTOM_GITHUB_MIRROR_VALUE,
  GITHUB_MIRROR_PRESETS,
  isPresetGitHubMirrorURL,
  isValidGitHubMirrorURL,
  normalizeGitHubMirrorURL,
} from '../lib/githubMirror'
import {
  captureFullscreenHotkeyEvent,
  DEFAULT_FULLSCREEN_HOTKEY,
  resolveFullscreenHotkey,
  splitFullscreenHotkey,
} from '../lib/fullscreenHotkey'
import { findOptimization, optBadgeClass, optStatusLabel } from '../lib/optimizations'
import { buildHypervisorSettingsView, hasHypervisorBlockingWork } from '../lib/hypervisor'
import { macKeycaps, shortcutDisplayLabel, winKeycaps } from '../lib/shortcuts'
import { AppState, ColorPaletteId, ImageRootInfo, Locale, ResolvedLocalePack, ShortcutBinding, ShortcutRemapConfig, Task } from '../types'
import { PaletteGrid } from './PalettePicker'
import { Button, IconButton, Tip } from '../ui/controls'
import { ConfirmDialog, Modal } from '../ui/dialog'
import { PopupSelect, Segmented, Switch } from '../ui/settings'
import { api } from '../wails'
import { ShortcutEditorDialog, ShortcutEditorMode } from './ShortcutEditorDialog'

export type ThemeMode = 'light' | 'dark' | 'system'

type HostDNSMode = 'system' | 'doh'

const DEFAULT_DOH_URL = 'https://dns.alidns.com/dns-query'
const CUSTOM_DOH_VALUE = '__custom__'

const DOH_PRESETS: ReadonlyArray<{ url: string; labelKey: I18nKey; host: string }> = [
  { url: 'https://dns.alidns.com/dns-query', labelKey: 'hostDNSPresetAliDNS', host: 'dns.alidns.com' },
  { url: 'https://doh.pub/dns-query', labelKey: 'hostDNSPresetDNSPod', host: 'doh.pub' },
  { url: 'https://cloudflare-dns.com/dns-query', labelKey: 'hostDNSPresetCloudflare', host: 'cloudflare-dns.com' },
  { url: 'https://dns.google/dns-query', labelKey: 'hostDNSPresetGoogle', host: 'dns.google' },
]

function normalizeHostDNSMode(mode?: string): HostDNSMode {
  return mode === 'doh' ? 'doh' : 'system'
}

function normalizeDoHURL(url?: string): string {
  const trimmed = url?.trim() ?? ''
  return trimmed || DEFAULT_DOH_URL
}

function isPresetDoHURL(url: string): boolean {
  return DOH_PRESETS.some((p) => p.url === url)
}

function isValidDoHURL(raw: string): boolean {
  const trimmed = raw.trim()
  if (!trimmed.startsWith('https://')) return false
  try {
    const parsed = new URL(trimmed)
    return parsed.protocol === 'https:' && Boolean(parsed.hostname) && !parsed.username && !parsed.password && !parsed.hash
  } catch {
    return false
  }
}

const COLLAPSED_SHORTCUT_LIMIT = 10

interface Props {
  state: AppState
  locale: Locale
  locales?: ResolvedLocalePack[]
  tasks?: Task[]
  themeMode: ThemeMode
  palette?: ColorPaletteId
  pluginThemeActive?: boolean
  canLight?: boolean
  canDark?: boolean
  onThemeMode: (mode: ThemeMode) => void
  onSelectPalette?: (id: ColorPaletteId) => void
  onOpenAbout?: () => void
  onSetLocale: (l: Locale) => void
  onRefresh: () => void
  onToast?: (title: string) => void
  onError: (title: string, e: unknown) => void
}

export const AppSettingsPage: React.FC<Props> = ({
  state, locale, locales, tasks, themeMode, palette = 'cobalt', pluginThemeActive = false, canLight = true, canDark = true, onThemeMode, onSelectPalette, onOpenAbout, onSetLocale, onRefresh, onToast, onError,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const { host, config, optimizations } = state
  const quitMode = state.quit_mode

  const [shortcutBusy, setShortcutBusy] = useState(false)
  const [imageRootInfo, setImageRootInfo] = useState<ImageRootInfo | null>(null)
  const [imageRootBusy, setImageRootBusy] = useState(false)
  const [shortcutsExpanded, setShortcutsExpanded] = useState(false)
  const [confirmResetShortcuts, setConfirmResetShortcuts] = useState(false)
  const [editorState, setEditorState] = useState<{ mode: ShortcutEditorMode; target?: ShortcutBinding } | null>(null)

  const [savedDnsMode, setSavedDnsMode] = useState<HostDNSMode>(() => normalizeHostDNSMode(config.host_dns_mode))
  const [savedDohUrl, setSavedDohUrl] = useState<string>(() => normalizeDoHURL(config.host_dns_doh_url))
  const [dnsMode, setDnsMode] = useState<HostDNSMode>(() => normalizeHostDNSMode(config.host_dns_mode))
  const [dohUrl, setDohUrl] = useState<string>(() => normalizeDoHURL(config.host_dns_doh_url))
  const [dohCustom, setDohCustom] = useState<boolean>(() => !isPresetDoHURL(normalizeDoHURL(config.host_dns_doh_url)))
  const [dohDraft, setDohDraft] = useState<string>(() => normalizeDoHURL(config.host_dns_doh_url))
  const [dnsSaving, setDnsSaving] = useState(false)
  const [dnsSavedHint, setDnsSavedHint] = useState(false)
  const [dnsValidationErr, setDnsValidationErr] = useState('')
  const [dnsTesting, setDnsTesting] = useState(false)
  const [dnsTestResult, setDnsTestResult] = useState<
    | { ok: true; domain: string; addresses: string[]; elapsedMs: number }
    | { ok: false; reason: string }
    | null
  >(null)
  const dnsEditSeq = useRef(0)
  const dnsTestSeq = useRef(0)

  useEffect(() => {
    let live = true
    const seq = ++dnsEditSeq.current
    dnsTestSeq.current += 1
    setDnsValidationErr('')
    setDnsSavedHint(false)
    setDnsTestResult(null)
    setDnsTesting(false)
    setDnsSaving(false)
    api.GetHostDNSConfig()
      .then((cfg) => {
        if (!live || !cfg || dnsEditSeq.current !== seq) return
        const mode = normalizeHostDNSMode(cfg.mode)
        const url = normalizeDoHURL(cfg.doh_url)
        setSavedDnsMode(mode)
        setSavedDohUrl(url)
        setDnsMode(mode)
        setDohUrl(url)
        setDohDraft(url)
        setDohCustom(!isPresetDoHURL(url))
      })
      .catch((e) => console.warn('[settings] GetHostDNSConfig failed:', e))
    return () => { live = false }
  }, [config.data_root])

  const pcoreOpt = findOptimization(optimizations, 'pcore_pin')
  const missingFontScript = state.missing_font_hint || ''
  const memSpecLabel = host.memory_spec?.speed_mhz
    ? `${host.memory_spec.speed_mhz} MHz${host.memory_spec.type_name ? ` ${host.memory_spec.type_name}` : ''}`
    : ''

  const guard = (fn: () => Promise<unknown>) => async () => {
    try {
      await fn()
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  const [migrationTarget, setMigrationTarget] = useState('')
  const [dataRootAction, setDataRootAction] = useState<'' | 'choose' | 'migrate'>('')
  const migrating = dataRootAction === 'migrate' || Boolean(tasks?.some((task) => task.kind === 'data-root-migrate' && task.status === 'running'))
  const blockingVM = state.vms?.find((vm) => (vm.state !== 'stopped' && vm.state !== 'suspended') || Boolean(state.transitions?.[vm.name]))

  const pickDataRoot = (action: 'choose' | 'migrate') => guard(async () => {
    setDataRootAction(action)
    try {
      const dir = await api.PickDirectory(tr(action === 'choose' ? 'dataRootSwitchAction' : 'dataRootMigrationPick'))
      if (!dir) return
      if (action === 'migrate') setMigrationTarget(dir)
      else await api.SetDataRoot(dir)
    } finally {
      setDataRootAction('')
    }
  })

  const migrateDataRoot = async () => {
    const target = migrationTarget
    setDataRootAction('migrate')
    setMigrationTarget('')
    try {
      await api.MigrateDataRoot(target)
      onToast?.(tr('dataRootMigrationDone'))
    } catch (e) {
      onError(tr('dataRootMigrationTitle'), e)
    } finally {
      setDataRootAction('')
      onRefresh()
    }
  }

  const loadImageRootInfo = useCallback(() => {
    api.GetImageRootInfo().then(setImageRootInfo).catch(() => {})
  }, [])

  useEffect(() => {
    loadImageRootInfo()
  }, [config.data_root, config.image_root, loadImageRootInfo])

  const pickImageRoot = async () => {
    setImageRootBusy(true)
    try {
      const dir = await api.PickDirectory(tr('imgRootTitle'))
      if (!dir) return
      await api.SetImageRoot(dir)
      onToast?.(tr('imgRootUpdatedToast'))
      loadImageRootInfo()
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setImageRootBusy(false)
    }
  }

  const resetImageRoot = async () => {
    setImageRootBusy(true)
    try {
      await api.SetImageRoot('')
      onToast?.(tr('imgRootResetToast'))
      loadImageRootInfo()
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setImageRootBusy(false)
    }
  }

  const openImageRoot = async () => {
    try {
      await api.OpenImageRoot()
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  const formatBytesShort = (b: number) => (b >= 1e9 ? `${(b / 1e9).toFixed(1)} GB` : `${Math.max(1, Math.ceil(b / 1e6))} MB`)

  const resetDNSTest = () => {
    dnsTestSeq.current += 1
    setDnsTesting(false)
    setDnsTestResult(null)
  }

  const saveHostDNS = async (nextMode: HostDNSMode, nextUrl: string, nextCustom: boolean) => {
    const seq = ++dnsEditSeq.current
    resetDNSTest()
    setDnsSaving(true)
    setDnsValidationErr('')
    setDnsSavedHint(false)
    try {
      await api.SetHostDNSConfig({ mode: nextMode, doh_url: nextUrl })
      if (dnsEditSeq.current !== seq) return
      setSavedDnsMode(nextMode)
      setSavedDohUrl(nextUrl)
      setDnsMode(nextMode)
      setDohUrl(nextUrl)
      setDohDraft(nextUrl)
      setDohCustom(nextCustom)
      setDnsSavedHint(true)
      onRefresh()
    } catch (e) {
      if (dnsEditSeq.current === seq) {
        onError(tr('failGeneric'), e)
      }
    } finally {
      if (dnsEditSeq.current === seq) {
        setDnsSaving(false)
      }
    }
  }

  const handleDNSModeChange = (nextMode: HostDNSMode) => {
    if (nextMode === dnsMode || dnsSaving) return
    void saveHostDNS(nextMode, savedDohUrl, dohCustom)
  }

  const handleDoHPresetChange = (val: string) => {
    if (dnsSaving) return
    resetDNSTest()
    setDnsSavedHint(false)
    if (val === CUSTOM_DOH_VALUE) {
      dnsEditSeq.current += 1
      setDohCustom(true)
      setDohDraft(dohUrl)
      setDnsValidationErr('')
      return
    }
    if (val !== savedDohUrl || dnsMode !== savedDnsMode) {
      void saveHostDNS(dnsMode, val, false)
    } else {
      dnsEditSeq.current += 1
      setDohCustom(false)
      setDohDraft(val)
      setDnsValidationErr('')
    }
  }

  const commitCustomDoH = (forceSave: boolean) => {
    if (dnsSaving) return
    const nextUrl = dohDraft.trim()
    if (!isValidDoHURL(nextUrl)) {
      setDnsValidationErr(tr('hostDNSInvalidURL'))
      setDnsSavedHint(false)
      return
    }
    setDnsValidationErr('')
    if (!forceSave && nextUrl === savedDohUrl && dnsMode === savedDnsMode) return
    setDnsTestResult(null)
    void saveHostDNS(dnsMode, nextUrl, true)
  }

  const handleTestHostDNS = async () => {
    if (dnsTesting || dnsSaving) return
    const targetUrl = dohCustom ? dohDraft.trim() : dohUrl
    if (!isValidDoHURL(targetUrl)) {
      setDnsValidationErr(tr('hostDNSInvalidURL'))
      setDnsTestResult(null)
      return
    }
    const testSeq = ++dnsTestSeq.current
    setDnsValidationErr('')
    setDnsSavedHint(false)
    setDnsTesting(true)
    setDnsTestResult(null)
    try {
      const res = await api.TestHostDNS({ mode: dnsMode, doh_url: targetUrl })
      if (dnsTestSeq.current !== testSeq) return
      setDnsTestResult({
        ok: true,
        domain: res.domain || 'example.com',
        addresses: res.addresses ?? [],
        elapsedMs: res.elapsed_ms ?? 0,
      })
    } catch (e) {
      if (dnsTestSeq.current !== testSeq) return
      const parsed = parseAppError(e)
      setDnsTestResult({ ok: false, reason: parsed.summary || String(e) })
    } finally {
      if (dnsTestSeq.current === testSeq) {
        setDnsTesting(false)
      }
    }
  }

  const dohSelectValue = dohCustom ? CUSTOM_DOH_VALUE : (isPresetDoHURL(dohUrl) ? dohUrl : CUSTOM_DOH_VALUE)
  const showDoHExtra = dohCustom || Boolean(dnsValidationErr) || dnsSavedHint || dnsTestResult !== null

  const [savedMirrorEnabled, setSavedMirrorEnabled] = useState<boolean>(() => Boolean(config.github_mirror_enabled))
  const [savedMirrorUrl, setSavedMirrorUrl] = useState<string>(() => normalizeGitHubMirrorURL(config.github_mirror_url))
  const [mirrorEnabled, setMirrorEnabled] = useState<boolean>(() => Boolean(config.github_mirror_enabled))
  const [mirrorUrl, setMirrorUrl] = useState<string>(() => normalizeGitHubMirrorURL(config.github_mirror_url))
  const [mirrorCustom, setMirrorCustom] = useState<boolean>(() => !isPresetGitHubMirrorURL(normalizeGitHubMirrorURL(config.github_mirror_url)))
  const [mirrorDraft, setMirrorDraft] = useState<string>(() => normalizeGitHubMirrorURL(config.github_mirror_url))
  const [mirrorSaving, setMirrorSaving] = useState(false)
  const [mirrorSavedHint, setMirrorSavedHint] = useState(false)
  const [mirrorValidationErr, setMirrorValidationErr] = useState('')
  const [mirrorTesting, setMirrorTesting] = useState(false)
  const [mirrorTestResult, setMirrorTestResult] = useState<
    | { ok: true; host: string; status: number; elapsedMs: number }
    | { ok: false; reason: string }
    | null
  >(null)
  const mirrorEditSeq = useRef(0)
  const mirrorTestSeq = useRef(0)

  useEffect(() => {
    let live = true
    const seq = ++mirrorEditSeq.current
    mirrorTestSeq.current += 1
    setMirrorValidationErr('')
    setMirrorSavedHint(false)
    setMirrorTestResult(null)
    setMirrorTesting(false)
    setMirrorSaving(false)
    api.GetGitHubMirrorConfig()
      .then((cfg) => {
        if (!live || !cfg || mirrorEditSeq.current !== seq) return
        const enabled = Boolean(cfg.enabled)
        const url = normalizeGitHubMirrorURL(cfg.url)
        setSavedMirrorEnabled(enabled)
        setSavedMirrorUrl(url)
        setMirrorEnabled(enabled)
        setMirrorUrl(url)
        setMirrorDraft(url)
        setMirrorCustom(!isPresetGitHubMirrorURL(url))
      })
      .catch((e) => console.warn('[settings] GetGitHubMirrorConfig failed:', e))
    return () => { live = false }
  }, [config.data_root])

  const resetMirrorTest = () => {
    mirrorTestSeq.current += 1
    setMirrorTesting(false)
    setMirrorTestResult(null)
  }

  const saveGitHubMirror = async (nextEnabled: boolean, nextUrl: string, nextCustom: boolean) => {
    const seq = ++mirrorEditSeq.current
    resetMirrorTest()
    setMirrorSaving(true)
    setMirrorValidationErr('')
    setMirrorSavedHint(false)
    try {
      await api.SetGitHubMirrorConfig({ enabled: nextEnabled, url: nextUrl })
      if (mirrorEditSeq.current !== seq) return
      setSavedMirrorEnabled(nextEnabled)
      setSavedMirrorUrl(nextUrl)
      setMirrorEnabled(nextEnabled)
      setMirrorUrl(nextUrl)
      setMirrorDraft(nextUrl)
      setMirrorCustom(nextCustom)
      setMirrorSavedHint(true)
      onRefresh()
    } catch (e) {
      if (mirrorEditSeq.current === seq) {
        onError(tr('failGeneric'), e)
      }
    } finally {
      if (mirrorEditSeq.current === seq) {
        setMirrorSaving(false)
      }
    }
  }

  const handleMirrorEnabledChange = (checked: boolean) => {
    if (checked === mirrorEnabled || mirrorSaving) return
    void saveGitHubMirror(checked, savedMirrorUrl, !isPresetGitHubMirrorURL(savedMirrorUrl))
  }

  const handleMirrorPresetChange = (val: string) => {
    if (mirrorSaving) return
    resetMirrorTest()
    setMirrorSavedHint(false)
    if (val === CUSTOM_GITHUB_MIRROR_VALUE) {
      mirrorEditSeq.current += 1
      setMirrorCustom(true)
      setMirrorDraft(mirrorUrl)
      setMirrorValidationErr('')
      return
    }
    if (val !== savedMirrorUrl || mirrorEnabled !== savedMirrorEnabled) {
      void saveGitHubMirror(mirrorEnabled, val, false)
    } else {
      mirrorEditSeq.current += 1
      setMirrorCustom(false)
      setMirrorDraft(val)
      setMirrorValidationErr('')
    }
  }

  const commitCustomMirror = (forceSave: boolean) => {
    if (mirrorSaving) return
    const raw = mirrorDraft.trim()
    if (!isValidGitHubMirrorURL(raw)) {
      setMirrorValidationErr(tr('githubMirrorInvalidURL'))
      setMirrorSavedHint(false)
      return
    }
    const nextUrl = normalizeGitHubMirrorURL(raw)
    setMirrorValidationErr('')
    if (!forceSave && nextUrl === savedMirrorUrl && mirrorEnabled === savedMirrorEnabled) return
    setMirrorTestResult(null)
    void saveGitHubMirror(mirrorEnabled, nextUrl, !isPresetGitHubMirrorURL(nextUrl))
  }

  const handleTestGitHubMirror = async () => {
    if (mirrorTesting || mirrorSaving) return
    const raw = mirrorCustom ? mirrorDraft.trim() : mirrorUrl
    if (!isValidGitHubMirrorURL(raw)) {
      setMirrorValidationErr(tr('githubMirrorInvalidURL'))
      setMirrorTestResult(null)
      return
    }
    const targetUrl = normalizeGitHubMirrorURL(raw)
    const testSeq = ++mirrorTestSeq.current
    setMirrorValidationErr('')
    setMirrorSavedHint(false)
    setMirrorTesting(true)
    setMirrorTestResult(null)
    try {
      const res = await api.TestGitHubMirror({ enabled: true, url: targetUrl })
      if (mirrorTestSeq.current !== testSeq) return
      setMirrorTestResult({
        ok: true,
        host: res.host || targetUrl,
        status: res.status_code ?? 200,
        elapsedMs: res.elapsed_ms ?? 0,
      })
    } catch (e) {
      if (mirrorTestSeq.current !== testSeq) return
      const parsed = parseAppError(e)
      setMirrorTestResult({ ok: false, reason: parsed.summary || String(e) })
    } finally {
      if (mirrorTestSeq.current === testSeq) {
        setMirrorTesting(false)
      }
    }
  }

  const mirrorSelectValue = mirrorCustom
    ? CUSTOM_GITHUB_MIRROR_VALUE
    : (isPresetGitHubMirrorURL(mirrorUrl) ? mirrorUrl : CUSTOM_GITHUB_MIRROR_VALUE)
  const showMirrorExtra = mirrorCustom || Boolean(mirrorValidationErr) || mirrorSavedHint || mirrorTestResult !== null

  const forceQuit = async () => {
    try {
      await api.ForceQuitApp()
    } catch (e) {
      onError(tr('quitFailed'), e)
    }
  }

  const remap: ShortcutRemapConfig = config.shortcut_remap ?? { enabled: false, bindings: [] }
  const bindings = remap.bindings ?? []
  const enabledBindingCount = bindings.filter((b) => b.enabled).length

  const saveShortcutRemap = async (next: ShortcutRemapConfig) => {
    setShortcutBusy(true)
    try {
      await api.SetShortcutRemap(next)
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
      throw e
    } finally {
      setShortcutBusy(false)
    }
  }

  const toggleShortcutMaster = (enabled: boolean) => {
    void saveShortcutRemap({ enabled, bindings }).catch(() => {})
  }

  const toggleBindingEnabled = (id: string, enabled: boolean) => {
    const nextBindings = bindings.map((b) => (b.id === id ? { ...b, enabled } : b))
    void saveShortcutRemap({ ...remap, bindings: nextBindings }).catch(() => {})
  }

  const deleteBinding = (id: string) => {
    const nextBindings = bindings.filter((b) => b.id !== id)
    void saveShortcutRemap({ ...remap, bindings: nextBindings }).catch(() => {})
  }

  const handleSaveEditorBinding = async (saved: ShortcutBinding) => {
    const exists = bindings.some((b) => b.id === saved.id)
    const nextBindings = exists
      ? bindings.map((b) => (b.id === saved.id ? saved : b))
      : [...bindings, saved]
    await saveShortcutRemap({ ...remap, bindings: nextBindings })
    if (!exists) {
      setShortcutsExpanded(true)
    }
  }

  const handleResetShortcuts = async () => {
    setConfirmResetShortcuts(false)
    setShortcutBusy(true)
    try {
      await api.ResetShortcutRemap()
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setShortcutBusy(false)
    }
  }

  const visibleBindings = shortcutsExpanded
    ? bindings
    : bindings.filter((b, idx) => idx < COLLAPSED_SHORTCUT_LIMIT || !b.builtin)
  const hasCollapsedBindings = bindings.length > visibleBindings.length || (shortcutsExpanded && bindings.length > COLLAPSED_SHORTCUT_LIMIT)

  const [hotkeyStatus, setHotkeyStatus] = useState<{
    enabled: boolean
    hotkey: string
    default_hotkey: string
    hook_active: boolean
  }>(() => ({
    enabled: !!config.fullscreen_hotkey_enabled,
    hotkey: resolveFullscreenHotkey(config.fullscreen_hotkey),
    default_hotkey: DEFAULT_FULLSCREEN_HOTKEY,
    hook_active: false,
  }))
  const [hotkeyBusy, setHotkeyBusy] = useState(false)
  const [hotkeyLoading, setHotkeyLoading] = useState(true)
  const [recordingHotkey, setRecordingHotkey] = useState(false)
  const [hotkeyError, setHotkeyError] = useState('')
  const hotkeyRowRef = useRef<HTMLDivElement | null>(null)
  const suppressedCodeRef = useRef<string | null>(null)
  const hotkeyReqSeqRef = useRef(0)
  const hotkeyMountedRef = useRef(true)
  const hotkeyStatusRef = useRef(hotkeyStatus)
  hotkeyStatusRef.current = hotkeyStatus
  const hotkeyBusyRef = useRef(hotkeyBusy)
  hotkeyBusyRef.current = hotkeyBusy
  const hotkeyLoadingRef = useRef(hotkeyLoading)
  hotkeyLoadingRef.current = hotkeyLoading
  const localeRef = useRef(locale)
  localeRef.current = locale

  useEffect(() => {
    hotkeyMountedRef.current = true
    return () => { hotkeyMountedRef.current = false }
  }, [])

  useEffect(() => {
    const seq = ++hotkeyReqSeqRef.current
    setHotkeyLoading(true)
    setRecordingHotkey(false)
    setHotkeyError('')
    api.GetFullscreenHotkey()
      .then((status) => {
        if (!hotkeyMountedRef.current || hotkeyReqSeqRef.current !== seq) return
        if (!status) return
        const def = status.default_hotkey || DEFAULT_FULLSCREEN_HOTKEY
        setHotkeyStatus({
          enabled: !!status.enabled,
          hotkey: resolveFullscreenHotkey(status.hotkey, def),
          default_hotkey: def,
          hook_active: !!status.hook_active,
        })
      })
      .catch((e) => {
        console.warn('[settings] GetFullscreenHotkey failed:', e)
      })
      .finally(() => {
        if (hotkeyMountedRef.current && hotkeyReqSeqRef.current === seq) {
          setHotkeyLoading(false)
        }
      })
  }, [config.data_root])

  const saveFullscreenHotkey = useCallback(async (nextEnabled: boolean, nextHotkey: string) => {
    if (hotkeyBusyRef.current || hotkeyLoadingRef.current) return
    const seq = ++hotkeyReqSeqRef.current
    setHotkeyBusy(true)
    setHotkeyError('')
    try {
      const status = await api.SetFullscreenHotkey({ enabled: nextEnabled, hotkey: nextHotkey })
      if (!hotkeyMountedRef.current || hotkeyReqSeqRef.current !== seq) return
      const def = status.default_hotkey || DEFAULT_FULLSCREEN_HOTKEY
      setHotkeyStatus({
        enabled: !!status.enabled,
        hotkey: resolveFullscreenHotkey(status.hotkey, def),
        default_hotkey: def,
        hook_active: !!status.hook_active,
      })
      setRecordingHotkey(false)
      onRefresh()
    } catch (e) {
      if (!hotkeyMountedRef.current || hotkeyReqSeqRef.current !== seq) return
      setRecordingHotkey(false)
      const summary = parseAppError(e).summary
      setHotkeyError(summary || t(localeRef.current, 'fullscreenHotkeySaveFailed'))
      onError(t(localeRef.current, 'fullscreenHotkeySaveFailed'), e)
    } finally {
      if (hotkeyMountedRef.current && hotkeyReqSeqRef.current === seq) {
        setHotkeyBusy(false)
      }
    }
  }, [onError, onRefresh])

  const saveHotkeyRef = useRef(saveFullscreenHotkey)
  saveHotkeyRef.current = saveFullscreenHotkey

  useEffect(() => {
    const onSuppressedKeyDown = (e: KeyboardEvent) => {
      const code = suppressedCodeRef.current
      if (!code) return
      if ((e.code || e.key) === code) {
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
      }
    }
    const onSuppressedKeyUp = (e: KeyboardEvent) => {
      const code = suppressedCodeRef.current
      if (!code) return
      if ((e.code || e.key) === code) {
        suppressedCodeRef.current = null
        e.preventDefault()
        e.stopPropagation()
        e.stopImmediatePropagation()
      }
    }
    const onSuppressedBlur = () => {
      suppressedCodeRef.current = null
    }
    window.addEventListener('keydown', onSuppressedKeyDown, true)
    window.addEventListener('keyup', onSuppressedKeyUp, true)
    window.addEventListener('blur', onSuppressedBlur)
    return () => {
      suppressedCodeRef.current = null
      window.removeEventListener('keydown', onSuppressedKeyDown, true)
      window.removeEventListener('keyup', onSuppressedKeyUp, true)
      window.removeEventListener('blur', onSuppressedBlur)
    }
  }, [])

  useEffect(() => {
    if (!recordingHotkey) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (hotkeyBusyRef.current || hotkeyLoadingRef.current) return
      e.preventDefault()
      e.stopPropagation()
      e.stopImmediatePropagation()
      const res = captureFullscreenHotkeyEvent(e)
      if (res.kind === 'ignore') return
      if (res.kind === 'cancel') {
        suppressedCodeRef.current = e.code || e.key || null
        setRecordingHotkey(false)
        setHotkeyError('')
        return
      }
      if (res.kind === 'error') {
        const loc = localeRef.current
        if (res.reason === 'needs_modifier') {
          setHotkeyError(t(loc, 'fullscreenHotkeyErrNeedsModifier'))
        } else if (res.reason === 'reserved') {
          setHotkeyError(t(loc, 'fullscreenHotkeyErrReserved', { hotkey: res.hotkey ?? '' }))
        } else {
          setHotkeyError(t(loc, 'fullscreenHotkeyErrUnsupported'))
        }
        return
      }
      suppressedCodeRef.current = e.code || e.key || null
      setRecordingHotkey(false)
      setHotkeyError('')
      void saveHotkeyRef.current(hotkeyStatusRef.current.enabled, res.hotkey)
    }
    const onBlur = () => { setRecordingHotkey(false) }
    const onOutsidePointer = (e: PointerEvent) => {
      const row = hotkeyRowRef.current
      if (row && e.target instanceof Node && !row.contains(e.target)) {
        setRecordingHotkey(false)
      }
    }
    const onFocusIn = (e: FocusEvent) => {
      const row = hotkeyRowRef.current
      if (row && e.target instanceof Node && !row.contains(e.target)) {
        setRecordingHotkey(false)
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('blur', onBlur)
    document.addEventListener('pointerdown', onOutsidePointer, true)
    document.addEventListener('focusin', onFocusIn, true)
    return () => {
      window.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('blur', onBlur)
      document.removeEventListener('pointerdown', onOutsidePointer, true)
      document.removeEventListener('focusin', onFocusIn, true)
    }
  }, [recordingHotkey])

  const hotkeyDisabled = hotkeyBusy || hotkeyLoading
  const hotkeyParts = splitFullscreenHotkey(hotkeyStatus.hotkey)
  const isDefaultHotkey = hotkeyStatus.hotkey === hotkeyStatus.default_hotkey

  const [hypervisorBusy, setHypervisorBusy] = useState(false)
  const [confirmHypervisor, setConfirmHypervisor] = useState<{ enable: boolean; isUndo: boolean } | null>(null)
  const blockingWork = hasHypervisorBlockingWork(state.vms, state.transitions, tasks)
  const hvView = buildHypervisorSettingsView(locale, host, config, blockingWork)

  const openCoreIsolation = async () => {
    try {
      await api.OpenWindowsCoreIsolation()
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  const runSetHypervisorBoot = async (target: { enable: boolean; isUndo: boolean }) => {
    setConfirmHypervisor(null)
    setHypervisorBusy(true)
    try {
      const changed = await api.SetHypervisorBoot(target.enable)
      if (!changed) return
      onToast?.(tr(
        target.isUndo
          ? 'toastHypervisorUndone'
          : target.enable
            ? 'toastHypervisorPendingOn'
            : 'toastHypervisorPendingOff',
      ))
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setHypervisorBusy(false)
    }
  }

  return (
    <div className="page rg-p-settings">
      <header className="page-head">
        <div className="page-title"><h1>{tr('sidebarSettings')}</h1></div>
      </header>

      <section className="section">
        <div className="section-title">{tr('settingsGeneral')}</div>
        <div className="list">
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('hostDataRoot')}</div>
              <div className="row-sub mono path-text" title={config.data_root}>{config.data_root}</div>
              <div className="row-sub" id="data-root-switch-hint">{tr('dataRootSwitchSub')}</div>
            </div>
            <div className="row-right">
              <Button busy={dataRootAction === 'choose'} disabled={hotkeyBusy || migrating} aria-describedby="data-root-switch-hint" onClick={pickDataRoot('choose')}>
                {tr('dataRootSwitchAction')}
              </Button>
            </div>
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('dataRootMigrationTitle')}</div>
              <div className="row-sub" id="data-root-migration-hint">{tr('dataRootMigrationSub')}</div>
              {blockingVM && <div className="row-sub warn-text">{tr('dataRootMigrationStop', { name: blockingVM.name })}</div>}
            </div>
            <div className="row-right">
              <Button busy={migrating} disabled={hotkeyBusy || Boolean(dataRootAction) || Boolean(blockingVM)} aria-describedby="data-root-migration-hint" onClick={pickDataRoot('migrate')}>
                {tr('dataRootMigrationAction')}
              </Button>
            </div>
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">
                {tr('imgRootTitle')}
                <span className={`badge ${imageRootInfo?.is_custom ? 'badge-accent' : ''}`}>
                  {tr(imageRootInfo?.is_custom ? 'imgRootBadgeCustom' : 'imgRootBadgeDefault')}
                </span>
              </div>
              <div className="row-sub mono">{imageRootInfo?.path || config.image_root || `${config.data_root}\\images`}</div>
              <div className="row-sub">
                {tr('imgRootSub')}
                {imageRootInfo && imageRootInfo.free_gb > 0 && ` · ${tr('imgRootFree', { gb: imageRootInfo.free_gb.toFixed(0) })}`}
                {imageRootInfo && imageRootInfo.total_bytes > 0 && ` · ${tr('imgRootUsed', { size: formatBytesShort(imageRootInfo.total_bytes) })}`}
              </div>
              {imageRootInfo?.legacy_macos_dir && (
                <div className="row-sub mono">{tr('imgRootLegacyHint', { dir: imageRootInfo.legacy_macos_dir })}</div>
              )}
            </div>
            <div className="row-right hstack">
              <Button variant="ghost" icon={<FolderOpen size={13} aria-hidden="true" />} onClick={() => void openImageRoot()}>
                {tr('imgRootOpenFolder')}
              </Button>
              {imageRootInfo?.is_custom && (
                <Button variant="ghost" icon={<RotateCcw size={13} aria-hidden="true" />} disabled={imageRootBusy} onClick={() => void resetImageRoot()}>
                  {tr('imgRootReset')}
                </Button>
              )}
              <Button busy={imageRootBusy} onClick={() => void pickImageRoot()}>
                {tr('imgRootChange')}
              </Button>
            </div>
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">
                {tr('autoPinPCores')}
                <span className={`badge ${optBadgeClass(pcoreOpt?.status)}`}>
                  {optStatusLabel(locale, pcoreOpt?.status)}
                </span>
              </div>
              <div className="row-sub">
                {pcoreOpt?.supported
                  ? tr('optPCoreSub', { detail: pcoreOpt.detail ?? `${host.p_core_count}P+${host.e_core_count}E` })
                  : tr('optPCoreUnavailable')}
              </div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('autoPinPCores')}
                disabled={!pcoreOpt?.supported}
                checked={!!pcoreOpt?.supported && config.auto_pin_pcores}
                onChange={(checked) => guard(() => api.SetAutoPinPCores(checked))()}
              />
            </div>
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('syncHostMemorySMBIOS')}</div>
              <div className="row-sub">
                {memSpecLabel
                  ? tr('syncHostMemorySMBIOSSub', { spec: memSpecLabel })
                  : tr('syncHostMemorySMBIOSUnavailable')}
              </div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('syncHostMemorySMBIOS')}
                disabled={!memSpecLabel}
                checked={!!memSpecLabel && !!config.sync_host_memory_smbios}
                onChange={(checked) => guard(() => api.SetSyncHostMemorySMBIOS(checked))()}
              />
            </div>
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('minimizeToTray')}</div>
              <div className="row-sub">{tr('minimizeToTraySub')}</div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('minimizeToTray')}
                checked={config.minimize_to_tray !== false}
                onChange={(checked) => guard(() => api.SetMinimizeToTray(checked))()}
              />
            </div>
          </div>
          <div ref={hotkeyRowRef} className="row hotkey-row" data-shortcut-capturing={recordingHotkey ? 'true' : undefined}>
            <div className="hotkey-head">
              <div className="row-main">
                <div className="row-title">{tr('fullscreenHotkeyTitle')}</div>
                <div className="row-sub">{tr('fullscreenHotkeySub')}</div>
              </div>
              <div className="row-right">
                <Switch
                  label={tr('fullscreenHotkeyTitle')}
                  disabled={hotkeyDisabled}
                  checked={hotkeyStatus.enabled}
                  onChange={(checked) => {
                    setRecordingHotkey(false)
                    void saveFullscreenHotkey(checked, hotkeyStatus.hotkey)
                  }}
                />
              </div>
            </div>
            <div className="hotkey-controls">
              <div
                className="hotkey-keys"
                dir="ltr"
                data-inactive={!hotkeyStatus.enabled ? 'true' : undefined}
                aria-label={tr('fullscreenHotkeyCurrentAria', { hotkey: hotkeyStatus.hotkey })}
              >
                {hotkeyParts.map((part, idx) => (
                  <React.Fragment key={`${part}-${idx}`}>
                    {idx > 0 && <span className="hotkey-plus" aria-hidden="true">+</span>}
                    <kbd className="hotkey-cap">{part}</kbd>
                  </React.Fragment>
                ))}
              </div>
              <div className="hotkey-actions">
                <Button
                  className={`hotkey-record-btn${recordingHotkey ? ' is-recording' : ''}`}
                  icon={<Keyboard size={13} aria-hidden="true" />}
                  busy={hotkeyBusy}
                  disabled={hotkeyLoading}
                  aria-pressed={recordingHotkey}
                  onClick={() => {
                    setHotkeyError('')
                    setRecordingHotkey((prev) => !prev)
                  }}
                >
                  {tr(recordingHotkey ? 'fullscreenHotkeyListening' : 'fullscreenHotkeyRecord')}
                </Button>
                {recordingHotkey ? (
                  <Button
                    variant="ghost"
                    disabled={hotkeyDisabled}
                    onClick={() => {
                      setRecordingHotkey(false)
                      setHotkeyError('')
                    }}
                  >
                    {tr('cancel')}
                  </Button>
                ) : (
                  <Button
                    variant="ghost"
                    icon={<RotateCcw size={13} aria-hidden="true" />}
                    disabled={hotkeyDisabled || isDefaultHotkey}
                    onClick={() => {
                      setRecordingHotkey(false)
                      void saveFullscreenHotkey(hotkeyStatus.enabled, hotkeyStatus.default_hotkey)
                    }}
                  >
                    {tr('fullscreenHotkeyReset')}
                  </Button>
                )}
              </div>
            </div>
            {recordingHotkey && (
              <div className="hotkey-hint" aria-live="polite">{tr('fullscreenHotkeyRecordHint')}</div>
            )}
            {hotkeyError && (
              <div className="hotkey-error" role="alert">
                <CircleAlert size={13} aria-hidden="true" />
                <span>{hotkeyError}</span>
              </div>
            )}
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('hostDNSModeTitle')}</div>
              <div className="row-sub">
                {tr(dnsMode === 'doh' ? 'hostDNSModeDoHSub' : 'hostDNSModeSystemSub')}
              </div>
            </div>
            <div className="row-right">
              <PopupSelect<HostDNSMode>
                label={tr('hostDNSModeTitle')}
                value={dnsMode}
                onChange={handleDNSModeChange}
                options={[
                  { value: 'system', label: tr('hostDNSModeSystem') },
                  { value: 'doh', label: tr('hostDNSModeDoH') },
                ]}
              />
            </div>
          </div>
          <div className="row row-stack">
            <div className="row-head">
              <div className="row-main">
                <div className="row-title">{tr('hostDNSDoHTitle')}</div>
                <div className="row-sub">{tr('hostDNSDoHSub')}</div>
              </div>
              <div className="row-right">
                <PopupSelect
                  label={tr('hostDNSDoHTitle')}
                  value={dohSelectValue}
                  onChange={handleDoHPresetChange}
                  options={[
                    ...DOH_PRESETS.map((p) => ({
                      value: p.url,
                      label: tr(p.labelKey),
                      detail: p.host,
                    })),
                    { value: CUSTOM_DOH_VALUE, label: tr('hostDNSPresetCustom') },
                  ]}
                />
                <Button busy={dnsTesting} disabled={dnsSaving} onClick={() => void handleTestHostDNS()}>
                  {tr(dnsTesting ? 'hostDNSTesting' : 'hostDNSTest')}
                </Button>
              </div>
            </div>
            {showDoHExtra && (
              <div className="host-dns-extra">
                {dohCustom && (
                  <div className="host-dns-custom">
                    <input
                      className="input rg-p-input mono"
                      type="url"
                      value={dohDraft}
                      spellCheck={false}
                      autoComplete="off"
                      placeholder={tr('hostDNSCustomPlaceholder')}
                      aria-label={tr('hostDNSDoHTitle')}
                      aria-invalid={dnsValidationErr ? true : undefined}
                      onChange={(e) => {
                        setDohDraft(e.target.value)
                        setDnsValidationErr('')
                        setDnsSavedHint(false)
                        resetDNSTest()
                      }}
                      onBlur={() => commitCustomDoH(false)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault()
                          commitCustomDoH(true)
                        }
                      }}
                    />
                    <Button
                      busy={dnsSaving}
                      disabled={dnsSaving || !dohDraft.trim()}
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => commitCustomDoH(true)}
                    >
                      {tr('save')}
                    </Button>
                  </div>
                )}
                {dnsValidationErr && (
                  <div className="host-dns-feedback danger-text" role="alert">
                    <CircleAlert size={13} aria-hidden="true" />
                    <span>{dnsValidationErr}</span>
                  </div>
                )}
                {!dnsValidationErr && dnsSavedHint && (
                  <div className="host-dns-feedback ok-text" role="status">
                    <Check size={13} aria-hidden="true" />
                    <span>{tr('hostDNSSaved')}</span>
                  </div>
                )}
                {dnsTestResult && (
                  <div
                    className={`host-dns-feedback ${dnsTestResult.ok ? 'ok-text' : 'danger-text'}`}
                    role={dnsTestResult.ok ? 'status' : 'alert'}
                  >
                    {dnsTestResult.ok ? <Check size={13} aria-hidden="true" /> : <CircleAlert size={13} aria-hidden="true" />}
                    <span className={dnsTestResult.ok ? 'mono' : undefined}>
                      {dnsTestResult.ok
                        ? tr('hostDNSTestOK', {
                            domain: dnsTestResult.domain,
                            ips: dnsTestResult.addresses.slice(0, 2).join(', '),
                            ms: dnsTestResult.elapsedMs,
                          })
                        : tr('hostDNSTestFailed', { reason: dnsTestResult.reason })}
                    </span>
                  </div>
                )}
              </div>
            )}
          </div>
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('githubMirrorTitle')}</div>
              <div className="row-sub">
                {tr(mirrorEnabled ? 'githubMirrorOnSub' : 'githubMirrorOffSub')}
              </div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('githubMirrorTitle')}
                disabled={mirrorSaving}
                checked={mirrorEnabled}
                onChange={handleMirrorEnabledChange}
              />
            </div>
          </div>
          {mirrorEnabled && (
            <div className="row row-stack">
              <div className="row-head">
                <div className="row-main">
                  <div className="row-title">{tr('githubMirrorEndpointTitle')}</div>
                  <div className="row-sub">{tr('githubMirrorEndpointSub')}</div>
                </div>
                <div className="row-right">
                  <PopupSelect
                    label={tr('githubMirrorEndpointTitle')}
                    value={mirrorSelectValue}
                    onChange={handleMirrorPresetChange}
                    options={[
                      ...GITHUB_MIRROR_PRESETS.map((p) => ({
                        value: p.url,
                        label: tr(p.labelKey),
                        detail: p.host,
                      })),
                      { value: CUSTOM_GITHUB_MIRROR_VALUE, label: tr('githubMirrorPresetCustom') },
                    ]}
                  />
                  <Button
                    busy={mirrorTesting}
                    disabled={mirrorSaving}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => void handleTestGitHubMirror()}
                  >
                    {tr(mirrorTesting ? 'githubMirrorTesting' : 'githubMirrorTest')}
                  </Button>
                </div>
              </div>
              {showMirrorExtra && (
                <div className="host-dns-extra">
                  {mirrorCustom && (
                    <div className="host-dns-custom">
                      <input
                        className="input rg-p-input mono"
                        type="url"
                        value={mirrorDraft}
                        spellCheck={false}
                        autoComplete="off"
                        placeholder={tr('githubMirrorCustomPlaceholder')}
                        aria-label={tr('githubMirrorEndpointTitle')}
                        aria-invalid={mirrorValidationErr ? true : undefined}
                        onChange={(e) => {
                          setMirrorDraft(e.target.value)
                          setMirrorValidationErr('')
                          setMirrorSavedHint(false)
                          resetMirrorTest()
                        }}
                        onBlur={() => commitCustomMirror(false)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault()
                            commitCustomMirror(true)
                          }
                        }}
                      />
                      <Button
                        busy={mirrorSaving}
                        disabled={mirrorSaving || !mirrorDraft.trim()}
                        onMouseDown={(e) => e.preventDefault()}
                        onClick={() => commitCustomMirror(true)}
                      >
                        {tr('save')}
                      </Button>
                    </div>
                  )}
                  {mirrorValidationErr && (
                    <div className="host-dns-feedback danger-text" role="alert">
                      <CircleAlert size={13} aria-hidden="true" />
                      <span>{mirrorValidationErr}</span>
                    </div>
                  )}
                  {!mirrorValidationErr && mirrorSavedHint && (
                    <div className="host-dns-feedback ok-text" role="status">
                      <Check size={13} aria-hidden="true" />
                      <span>{tr('githubMirrorSaved')}</span>
                    </div>
                  )}
                  {mirrorTestResult && (
                    <div
                      className={`host-dns-feedback ${mirrorTestResult.ok ? 'ok-text' : 'danger-text'}`}
                      role={mirrorTestResult.ok ? 'status' : 'alert'}
                    >
                      {mirrorTestResult.ok ? <Check size={13} aria-hidden="true" /> : <CircleAlert size={13} aria-hidden="true" />}
                      <span className={mirrorTestResult.ok ? 'mono' : undefined}>
                        {mirrorTestResult.ok
                          ? tr('githubMirrorTestOK', {
                              host: mirrorTestResult.host,
                              status: mirrorTestResult.status,
                              ms: mirrorTestResult.elapsedMs,
                            })
                          : tr('githubMirrorTestFailed', { reason: mirrorTestResult.reason })}
                      </span>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('forceQuitAppTitle')}</div>
              <div className="row-sub">{tr('forceQuitAppSub')}</div>
            </div>
            <div className="row-right">
              <Button variant="danger" onClick={forceQuit} busy={quitMode === 'force'} icon={<PowerOff size={14} aria-hidden="true" />}>
                {tr(quitMode === 'force' ? 'forceQuitInProgress' : 'forceQuitAppButton')}
              </Button>
            </div>
          </div>
        </div>
      </section>

      {host.os !== 'linux' && (
        <section className="section">
          <div className="section-title">{tr('settingsVirtualization')}</div>
        <div className="list">
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('hypervisorSwitchGateTitle')}</div>
              <div className="row-sub">
                {hvView.supported ? tr('hypervisorSwitchGateSub') : tr('whpxUnsupported')}
              </div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('hypervisorSwitchGateTitle')}
                disabled={!hvView.supported || hypervisorBusy}
                checked={hvView.gateEnabled}
                onChange={(checked) => guard(() => api.SetEnableHypervisorSwitch(checked))()}
              />
            </div>
          </div>
          {hvView.expanded && (
            <div className="row row-stack">
              <div className="row-head">
                <div className="row-main">
                  <div className="row-title">
                    {tr('hypervisorBootRowTitle')}
                    <span className={`badge rg-p-badge ${hvView.badgeClass}`}>{hvView.badgeLabel}</span>
                  </div>
                  <div className="row-sub">{hvView.subLabel}</div>
                </div>
                <div className="row-right">
                  <Tip label={tr('hypervisorStopVMsFirst')} disabled={!hvView.disableBlockedByVMs}>
                    <span className="tip-anchor" tabIndex={hvView.disableBlockedByVMs ? 0 : undefined}>
                      <Button
                        variant={hvView.actionVariant}
                        busy={hypervisorBusy}
                        disabled={hypervisorBusy || hvView.disableBlockedByVMs}
                        onClick={() => setConfirmHypervisor({ enable: hvView.targetEnable, isUndo: hvView.isUndo })}
                      >
                        {hvView.actionLabel}
                      </Button>
                    </span>
                  </Tip>
                </div>
              </div>
              {hvView.showHVCINotice && (
                <div className="host-dns-extra">
                  <div className="hypervisor-hvci-notice warn-text">
                    <CircleAlert size={13} aria-hidden="true" />
                    <span>
                      {tr('hypervisorHVCINotice')}{' '}
                      <button type="button" className="link-btn" onClick={() => void openCoreIsolation()}>
                        {tr('hypervisorOpenCoreIsolation')}
                      </button>
                    </span>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </section>
      )}

      <section className="section">
        <div className="section-title">{tr('settingsAppearance')}</div>
        <div className="list">
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('themeLabel')}</div>
              {(!canDark || !canLight) && (
                <div className="row-sub">{tr(!canDark ? 'themePluginDarkDisabled' : 'themePluginLightDisabled')}</div>
              )}
            </div>
            <div className="row-right">
              <Segmented
                label={tr('themeLabel')}
                value={themeMode}
                onChange={onThemeMode}
                options={[
                  { value: 'light', label: tr('themeLight'), disabled: !canLight },
                  { value: 'dark', label: tr('themeDark'), disabled: !canDark },
                  { value: 'system', label: tr('themeSystem'), disabled: !canLight || !canDark },
                ]}
              />
            </div>
          </div>
          {onSelectPalette && (
            <div className="row row-col">
              <div className="row-main">
                <div className="row-title">{tr('paletteTitle')}</div>
                <div className="row-sub">{tr('paletteDesc')}</div>
              </div>
              <PaletteGrid
                locale={locale}
                palette={palette}
                pluginThemeActive={pluginThemeActive}
                onSelect={onSelectPalette}
              />
            </div>
          )}
          <div className="row">
            <div className="row-main">
              <div className="row-title">{tr('language')}</div>
              <div className="row-sub">{tr('languageSub')}</div>
              {missingFontScript && (
                <div className="row-sub warn-text">{tr('fontMissingFoDHint', { script: missingFontScript })}</div>
              )}
            </div>
            <div className="row-right">
              <PopupSelect
                label={tr('language')}
                value={config.locale || 'auto'}
                onChange={onSetLocale}
                options={getLocaleOptions(locales, locale, state.detected_locale)}
              />
            </div>
          </div>
        </div>
      </section>

      <section className="section">
        <div className="section-head">
          <div className="section-title">{tr('settingsShortcuts')}</div>
          <div className="hstack">
            <Button
              icon={<Plus size={13} aria-hidden="true" />}
              disabled={shortcutBusy}
              onClick={() => setEditorState({ mode: 'add' })}
            >
              {tr('shortcutAdd')}
            </Button>
            <Button
              variant="ghost"
              icon={<RotateCcw size={13} aria-hidden="true" />}
              disabled={shortcutBusy}
              onClick={() => setConfirmResetShortcuts(true)}
            >
              {tr('shortcutReset')}
            </Button>
          </div>
        </div>
        <div className="list">
          <div className="row">
            <div className="row-main">
              <div className="row-title">
                {tr('shortcutEnableTitle')}
                <span className={`badge ${remap.enabled ? 'badge-ok' : ''}`}>
                  {remap.enabled ? tr('shortcutEnabledCount', { n: enabledBindingCount }) : tr('off')}
                </span>
              </div>
              <div className="row-sub">{tr('shortcutEnableSub')}</div>
            </div>
            <div className="row-right">
              <Switch
                label={tr('shortcutEnableTitle')}
                disabled={shortcutBusy}
                checked={remap.enabled}
                onChange={toggleShortcutMaster}
              />
            </div>
          </div>

          {bindings.length === 0 ? (
            <div className="shortcut-empty">{tr('shortcutEmpty')}</div>
          ) : (
            <div className={`shortcut-table${!remap.enabled ? ' is-master-off' : ''}`}>
              <div className="shortcut-head" aria-hidden="true">
                <span>{tr('shortcutColAction')}</span>
                <span className="shortcut-head-pair">
                  <span>{tr('shortcutColMac')}</span>
                  <span className="shortcut-head-arrow" />
                  <span>{tr('shortcutColWin')}</span>
                </span>
                <span className="shortcut-head-ctrl">{tr('shortcutColEnabled')}</span>
              </div>
              {visibleBindings.map((b) => {
                const name = shortcutDisplayLabel(locale, b)
                const macCaps = macKeycaps(b.mac_mods, b.mac_key)
                const winCaps = winKeycaps(b.win_mods, b.win_key)
                return (
                  <div key={b.id} className={`shortcut-row${!b.enabled ? ' is-rule-off' : ''}`}>
                    <div className="shortcut-name" title={name}>{name}</div>
                    <div className="shortcut-pair">
                      <Tip label={tr('shortcutEditMacTip')}>
                        <button
                          type="button"
                          className="kbd-chip kbd-chip-mac"
                          disabled={shortcutBusy}
                          aria-label={`${name} - ${tr('shortcutColMac')}`}
                          onClick={() => setEditorState({ mode: 'mac', target: b })}
                        >
                          {macCaps.map((c, idx) => (
                            <kbd key={`${c}-${idx}`} className="kbd-cap kbd-cap-mac">{c}</kbd>
                          ))}
                        </button>
                      </Tip>
                      <ArrowLeft size={13} className="shortcut-arrow" aria-hidden="true" />
                      <Tip label={tr('shortcutEditWinTip')}>
                        <button
                          type="button"
                          className="kbd-chip kbd-chip-win"
                          disabled={shortcutBusy}
                          aria-label={`${name} - ${tr('shortcutColWin')}`}
                          onClick={() => setEditorState({ mode: 'win', target: b })}
                        >
                          {winCaps.map((c, idx) => (
                            <kbd key={`${c}-${idx}`} className="kbd-cap">{c}</kbd>
                          ))}
                        </button>
                      </Tip>
                    </div>
                    <div className="shortcut-ctrl">
                      <Switch
                        label={name}
                        disabled={shortcutBusy}
                        checked={b.enabled}
                        onChange={(checked) => toggleBindingEnabled(b.id, checked)}
                      />
                      <IconButton
                        small
                        label={tr('shortcutDelete')}
                        icon={<Trash2 size={13} />}
                        disabled={shortcutBusy}
                        onClick={() => deleteBinding(b.id)}
                      />
                    </div>
                  </div>
                )
              })}
              {hasCollapsedBindings && (
                <button
                  type="button"
                  className="shortcut-expand-btn"
                  onClick={() => setShortcutsExpanded((v) => !v)}
                >
                  {shortcutsExpanded ? (
                    <>
                      <ChevronUp size={14} aria-hidden="true" />
                      {tr('shortcutShowLess')}
                    </>
                  ) : (
                    <>
                      <ChevronDown size={14} aria-hidden="true" />
                      {tr('shortcutShowAll', { n: bindings.length })}
                    </>
                  )}
                </button>
              )}
            </div>
          )}
        </div>
      </section>

      {onOpenAbout && (
        <section className="section">
          <div className="section-title">{tr('settingsAbout')}</div>
          <div className="list">
            <div className="row">
              <div className="row-main">
                <div className="row-title">Lemon-UNR {state.app_version}</div>
                <div className="row-sub">{tr('helpCheckUpdate')}</div>
              </div>
              <div className="row-right">
                <Button variant="secondary" onClick={onOpenAbout}>{tr('helpAbout')}</Button>
              </div>
            </div>
          </div>
        </section>
      )}

      {editorState && (
        <ShortcutEditorDialog
          locale={locale}
          mode={editorState.mode}
          initial={editorState.target}
          existing={bindings}
          busy={shortcutBusy}
          onClose={() => setEditorState(null)}
          onSave={handleSaveEditorBinding}
        />
      )}

      {confirmResetShortcuts && (
        <ConfirmDialog
          title={tr('shortcutResetTitle')}
          description={tr('shortcutResetDesc')}
          cancelLabel={tr('cancel')}
          confirmLabel={tr('shortcutReset')}
          onCancel={() => setConfirmResetShortcuts(false)}
          onConfirm={() => void handleResetShortcuts()}
        />
      )}

      {migrationTarget && (
        <ConfirmDialog
          title={tr('dataRootMigrationTitle')}
          description={tr('dataRootMigrationConfirm')}
          cancelLabel={tr('cancel')}
          confirmLabel={tr('dataRootMigrationAction')}
          tone="neutral"
          onCancel={() => setMigrationTarget('')}
          onConfirm={() => void migrateDataRoot()}
        >
          <p className="dialog-desc mono selectable">{migrationTarget}</p>
        </ConfirmDialog>
      )}

      {confirmHypervisor && (
        <Modal
          className="md"
          title={tr(confirmHypervisor.enable ? 'hypervisorConfirmOnTitle' : 'hypervisorConfirmOffTitle')}
          closeLabel={tr('close')}
          dismissable={!hypervisorBusy}
          onClose={() => setConfirmHypervisor(null)}
        >
          <div className="dialog-body dialog-prose">
            {confirmHypervisor.enable ? (
              <p>{tr('hypervisorConfirmOnBody')}</p>
            ) : (
              <>
                <p>{tr('hypervisorConfirmOffBody')}</p>
                {(host.hvci_enabled || host.vbs_running) && (
                  <p className="warn-text">{tr('hypervisorHVCINotice')}</p>
                )}
                <p>{tr('hypervisorConfirmOffBitLocker')}</p>
              </>
            )}
          </div>
          <div className="dialog-foot">
            <span />
            <span className="hstack">
              <Button variant="ghost" disabled={hypervisorBusy} onClick={() => setConfirmHypervisor(null)}>
                {tr('cancel')}
              </Button>
              <Button variant="primary" busy={hypervisorBusy} onClick={() => void runSetHypervisorBoot(confirmHypervisor)}>
                {tr(confirmHypervisor.enable ? 'hypervisorConfirmEnableBtn' : 'hypervisorConfirmDisableBtn')}
              </Button>
            </span>
          </div>
        </Modal>
      )}
    </div>
  )
}

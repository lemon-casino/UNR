import * as Alert from '@radix-ui/react-alert-dialog'
import { Activity, CircleAlert, Copy, Cpu, Eye, EyeOff, FolderPlus, HardDrive, Info, Keyboard, LucideIcon, Monitor, Plus, Trash2, Wrench } from 'lucide-react'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import '../i18n/domains/settings.gen'
import '../i18n/domains/wizard.gen'
import { I18nKey, parseAppError, t } from '../i18n'
import {
  adbCommand,
  hostDisplayDesc,
  LINUX_ENABLE_SSH_CMD,
  MEMORY_MARKS,
  memorySafeLimitGB,
  parseMemoryGB,
  recommendedCPUs,
  recommendedMemoryGB,
  shortGPUName,
  sshCommand,
} from '../lib/format'
import {
  canonicalResolution,
  CUSTOM_RESOLUTION_OPTION,
  isValidResolution,
  normalizeResolution,
  resolveQemuAutoResolution,
} from '../lib/displayResolution'
import {
  ADBProbeResult,
  DiskCache,
  DriverSummary,
  DriveShareSettings,
  HostReport,
  Locale,
  PluginInfo,
  PortConflict,
  PortForwardBindAddr,
  PortForwardItem,
  PortForwardProtocol,
  ProxyShareConfig,
  ProxyShareMode,
  SharedFolderInfo,
  SharedFolderMode,
  SharedFolderSettings,
  SSHProbeResult,
  ValidationIssue,
  VMAffinityStatus,
  VMDetail,
  VMNetworkStatus,
} from '../types'
import { Button, IconButton } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { NumberField, OptionCards, PopupSelect, RangeField, ScreenArt, Segmented, SetGroup, SetRow, SetValue, Switch } from '../ui/settings'
import type { ToastInput } from '../ui/toast'
import { api } from '../wails'
import { formatAffinitySummary } from './AffinityDialog'
import { SchemaForm } from './SchemaForm'
import { VMNetworkSettings } from './VMNetworkSettings'

interface Props {
  locale: Locale
  host: HostReport
  detail: VMDetail
  running: boolean
  onCopy?: (text: string) => void
  onTypeText?: (text: string) => void
  typingBusy?: boolean
  onOpenAffinity?: () => void
  affinityVersion?: number
  onClose: () => void
  onSaved: () => void
  onDiskChanged: () => void
  onToast: (toast: ToastInput) => void
}

type Cat = 'general' | 'compute' | 'display' | 'storage' | 'input' | 'advanced'

const CATS: { id: Cat; label: I18nKey; icon: LucideIcon }[] = [
  { id: 'general', label: 'catGeneral', icon: Info },
  { id: 'compute', label: 'catCompute', icon: Cpu },
  { id: 'display', label: 'catGraphics', icon: Monitor },
  { id: 'storage', label: 'catStorageNet', icon: HardDrive },
  { id: 'input', label: 'catInputAudio', icon: Keyboard },
  { id: 'advanced', label: 'catAdvanced', icon: Wrench },
]

const LINUX_RES_PRESETS = ['1280x800', '1920x1080', '1920x1200', '2560x1440', '2560x1600', '3840x2160'] as const
const ANDROID_RES_PRESETS: { value: string; sub: I18nKey }[] = [
  { value: '1920x1080', sub: 'androidResSubFHD' },
  { value: '1920x1200', sub: 'androidResSubWUXGA' },
  { value: '2560x1440', sub: 'androidResSubQHD' },
  { value: '1280x720', sub: 'androidResSubHD' },
  { value: '1080x1920', sub: 'androidResSubPhoneFHD' },
  { value: '720x1280', sub: 'androidResSubPhoneHD' },
  { value: '540x960', sub: 'androidResSubPhoneCompact' },
]

interface QemuForm {
  cpus: number
  memory: string
  firmware: 'uefi' | 'bios'
  graphics: 'venus' | 'virgl' | 'safe2d'
  hostmem: '2G' | '4G' | '8G'
  resolution: string
  displays: number
  borderless: boolean
  disk_cache: DiskCache
  iso_path: string
  ssh_port: number
  adb_port: number
  audio: boolean
  clipboard: boolean
  extra_args: string
}

type QemuField = keyof QemuForm

const FIELD_CAT: Record<QemuField, Cat> = {
  firmware: 'general',
  iso_path: 'general',
  cpus: 'compute',
  memory: 'compute',
  graphics: 'display',
  hostmem: 'display',
  resolution: 'display',
  displays: 'display',
  borderless: 'display',
  disk_cache: 'storage',
  ssh_port: 'storage',
  adb_port: 'storage',
  audio: 'input',
  clipboard: 'input',
  extra_args: 'advanced',
}
const QEMU_FIELDS = Object.keys(FIELD_CAT) as QemuField[]

function normalizeDiskCache(raw: unknown): DiskCache {
  const s = String(raw || '').trim().toLowerCase()
  if (s === 'writeback' || s === 'none' || s === 'unsafe') return s
  return 'default'
}

function buildQemuBaseline(detail: VMDetail): QemuForm {
  const isAndroid = detail.os_kind === 'android'
  const fwRaw = String(detail.firmware || detail.driver_data?.firmware || 'uefi').toLowerCase()
  const gfxRaw = String(detail.driver_data?.graphics || detail.graphics || (isAndroid ? 'virgl' : 'venus')).toLowerCase()
  const hmRaw = String(detail.driver_data?.hostmem || '4G').toUpperCase()
  const resRaw = String(detail.driver_data?.resolution ?? detail.resolution ?? '').trim().toLowerCase()
  const dispRaw = Number(detail.driver_data?.displays ?? detail.displays ?? 1)
  const displays = Number.isFinite(dispRaw) && dispRaw >= 1 && dispRaw <= 4 ? Math.round(dispRaw) : 1
  const adbRaw = Number(detail.adb_port ?? detail.driver_data?.adb_port ?? 0)
  return {
    cpus: detail.cpus || 4,
    memory: detail.memory || '4G',
    firmware: fwRaw === 'bios' ? 'bios' : 'uefi',
    graphics: gfxRaw === 'virgl' ? 'virgl' : gfxRaw === 'safe2d' ? 'safe2d' : 'venus',
    hostmem: hmRaw === '2G' ? '2G' : hmRaw === '8G' ? '8G' : '4G',
    resolution: resRaw,
    displays,
    borderless: Boolean(detail.driver_data?.borderless ?? detail.borderless ?? false),
    disk_cache: normalizeDiskCache(detail.driver_data?.disk_cache ?? detail.disk_cache),
    iso_path: detail.installer_path || String(detail.driver_data?.iso_path || ''),
    ssh_port: detail.ssh_port ?? 0,
    adb_port: Number.isFinite(adbRaw) && adbRaw > 0 ? Math.round(adbRaw) : 0,
    audio: detail.audio ?? true,
    clipboard: Boolean(detail.driver_data?.clipboard ?? true),
    extra_args: detail.extra_args || '',
  }
}

function sameField(f: QemuField, a: QemuForm[QemuField], b: QemuForm[QemuField]): boolean {
  if (f === 'memory') return parseMemoryGB(String(a)) === parseMemoryGB(String(b))
  if (f === 'iso_path' || f === 'extra_args' || f === 'resolution') return String(a).trim().toLowerCase() === String(b).trim().toLowerCase()
  return a === b
}

function maskIdentity(v: string | undefined, head = 4, tail = 4): string {
  const s = (v ?? '').trim()
  if (!s) return '—'
  if (s.length <= head + tail) return '•'.repeat(s.length)
  return `${s.slice(0, head)}••••${s.slice(-tail)}`
}

export const DriverSettingsModal: React.FC<Props> = ({
  locale, host, detail, running, onCopy, onTypeText, typingBusy = false, onOpenAffinity, affinityVersion = 0, onClose, onSaved, onDiskChanged, onToast,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const isBuiltinQemu = (detail.driver_id ?? '').startsWith('builtin.driver.qemu-')
  const isAndroid = detail.os_kind === 'android'
  const caps = detail.capabilities ?? []
  const hasCap = (c: string) => caps.includes(c)
  const hasGuestTools = hasCap('guest_tools')
  const hasSSH = hasCap('ssh')
  const hasADB = hasCap('adb')

  // Built-in QEMU driver (Linux, etc.): macOS-aligned 6-category split modal.
  const base = useMemo(() => buildQemuBaseline(detail), [detail])
  const [cat, setCat] = useState<Cat>('compute')
  const [form, setForm] = useState<QemuForm>(base)
  const [forceCustomRes, setForceCustomRes] = useState(false)
  const [issues, setIssues] = useState<ValidationIssue[]>([])
  const [saving, setSaving] = useState(false)
  const [netBusy, setNetBusy] = useState(false)
  const [diskSizeInput, setDiskSizeInput] = useState('+20G')
  const [diskBusy, setDiskBusy] = useState<'resize' | 'compact' | null>(null)
  const [err, setErr] = useState('')
  const paneRef = useRef<HTMLDivElement>(null)
  const activeVMNameRef = useRef(detail.name)
  activeVMNameRef.current = detail.name

  // CPU affinity summary.
  const [affinityStatus, setAffinityStatus] = useState<VMAffinityStatus | null>(null)

  // Drive & custom folder sharing (Guest Tools).
  const [driveSettings, setDriveSettings] = useState<DriveShareSettings | null>(null)
  const [driveBusy, setDriveBusy] = useState(false)
  const [driveErr, setDriveErr] = useState('')
  const driveBusyRef = useRef(false)
  const [folderSettings, setFolderSettings] = useState<SharedFolderSettings | null>(null)
  const [folderBusy, setFolderBusy] = useState(false)
  const [folderErr, setFolderErr] = useState('')
  const [confirmRWFolder, setConfirmRWFolder] = useState<SharedFolderInfo | null>(null)
  const folderBusyRef = useRef(false)
  const folderOpSeqRef = useRef(0)

  // Network status: SSH/ADB probe, MAC, custom port forwards, host proxy share.
  const [netStatus, setNetStatus] = useState<VMNetworkStatus | null>(null)
  const [macReveal, setMacReveal] = useState(false)
  const [sshLiveConflict, setSshLiveConflict] = useState<PortConflict | null>(null)
  const [sshProbe, setSshProbe] = useState<SSHProbeResult | null>(null)
  const [sshProbeBusy, setSshProbeBusy] = useState(false)
  const [adbLiveConflict, setAdbLiveConflict] = useState<PortConflict | null>(null)
  const [adbProbe, setAdbProbe] = useState<ADBProbeResult | null>(null)
  const [adbProbeBusy, setAdbProbeBusy] = useState(false)
  const [portFwdBusy, setPortFwdBusy] = useState(false)
  const [portFwdErr, setPortFwdErr] = useState('')
  const [portFwdOpen, setPortFwdOpen] = useState(false)
  const [pfName, setPfName] = useState('Web')
  const [pfProto, setPfProto] = useState<PortForwardProtocol>('tcp')
  const [pfHostPort, setPfHostPort] = useState(3000)
  const [pfGuestPort, setPfGuestPort] = useState(3000)
  const [pfBind, setPfBind] = useState<PortForwardBindAddr>('127.0.0.1')
  const [pfConflict, setPfConflict] = useState<PortConflict | null>(null)
  const [pfModalErr, setPfModalErr] = useState('')
  const [proxyBusy, setProxyBusy] = useState(false)
  const [proxyErr, setProxyErr] = useState('')
  const [proxyCustomDraft, setProxyCustomDraft] = useState('')

  // External third-party driver fallback via JSON SchemaForm.
  const [driverSummary, setDriverSummary] = useState<DriverSummary | null>(null)
  const [schemaValues, setSchemaValues] = useState<Record<string, unknown>>(() => ({ ...base }))
  // Per-VM plugin settings (e.g. builtin.mcp "Allow AI to access this VM").
  const [vmPlugins, setVmPlugins] = useState<PluginInfo[]>([])
  const [vmPluginVals, setVmPluginVals] = useState<Record<string, Record<string, unknown>>>({})

  useEffect(() => {
    setForm(base)
    setForceCustomRes(false)
    setSchemaValues({ ...base })
    setIssues([])
    setErr('')
  }, [base])

  useEffect(() => {
    if (paneRef.current) paneRef.current.scrollTop = 0
  }, [cat])

  useEffect(() => {
    let live = true
    Promise.all([api.ListPlugins(), api.GetVMPluginSettings(detail.name)])
      .then(([list, vals]) => {
        if (!live) return
        const activeWithVM = (list ?? []).filter((p) => (p.state === 'active' || p.state === 'degraded') && !!p.settings)
        setVmPlugins(activeWithVM)
        setVmPluginVals((vals ?? {}) as Record<string, Record<string, unknown>>)
      })
      .catch(() => {})
    return () => { live = false }
  }, [detail.name])

  const updateVMPluginSetting = (pluginID: string, next: Record<string, unknown>) => {
    setVmPluginVals((prev) => ({ ...prev, [pluginID]: next }))
    void api.SetPluginSettings(pluginID, detail.name, next).catch((e) => setErr(parseAppError(e).summary))
  }

  const renderVMPluginGroup = (group: string) => {
    const matched = vmPlugins.filter((p) => p.settings && (p.settings['x-group'] === group || Object.values(p.settings.properties ?? {}).some((prop) => prop['x-group'] === group)))
    if (matched.length === 0) return null
    return (
      <>
        {matched.map((p) => {
          let schema = p.settings!
          // Hide SSH username on non-SSH VMs (e.g. Android) while keeping allow_ai_access and login_password.
          if (!hasSSH && p.id === 'builtin.mcp' && schema.properties?.username) {
            const { username: _omit, ...restProps } = schema.properties
            schema = {
              ...schema,
              properties: restProps,
              'x-order': (schema['x-order'] ?? []).filter((k) => k !== 'username'),
            } as typeof schema
          }
          return (
            <SchemaForm
              key={p.id}
              locale={locale}
              schema={schema}
              values={vmPluginVals[p.id] ?? {}}
              scopeFilter="vm"
              groupFilter={group}
              onChange={(next) => updateVMPluginSetting(p.id, next)}
            />
          )
        })}
      </>
    )
  }

  useEffect(() => {
    if (isBuiltinQemu) return
    let live = true
    api.ListDrivers()
      .then((list) => {
        if (!live) return
        setDriverSummary((list ?? []).find((d) => d.id === detail.driver_id) ?? null)
      })
      .catch(() => {})
    return () => { live = false }
  }, [isBuiltinQemu, detail.driver_id])

  useEffect(() => {
    if (!isBuiltinQemu) return
    let active = true
    api.GetVMAffinity(detail.name)
      .then((st) => { if (active) setAffinityStatus(st) })
      .catch(() => {})
    return () => { active = false }
  }, [isBuiltinQemu, detail.name, running, affinityVersion])

  const formatFolderIssue = (issue?: string) => {
    switch (issue) {
      case 'missing': return tr('folderShareIssueMissing')
      case 'volume_mismatch': return tr('folderShareIssueVolumeMismatch')
      case 'path_changed': return tr('folderShareIssuePathChanged')
      case 'overlap': return tr('folderShareIssueOverlap')
      case 'blocked': return tr('folderShareIssueBlocked')
      case 'not_found': return tr('folderShareIssueNotFound')
      case 'invalid_mode': return tr('folderShareIssueInvalidMode')
      case 'corrupt_config': return tr('folderShareIssueCorruptConfig')
      default: return ''
    }
  }

  const formatFolderError = (e: unknown) => {
    const summary = parseAppError(e).summary
    const match = summary.match(/shared folder:\s*(missing|volume_mismatch|path_changed|overlap|blocked|not_found|invalid_mode|corrupt_config)\b/i)
    if (match) return formatFolderIssue(match[1].toLowerCase())
    return summary
  }

  useEffect(() => {
    if (!isBuiltinQemu || !hasGuestTools) return
    let active = true
    folderOpSeqRef.current += 1
    folderBusyRef.current = false
    setFolderBusy(false)
    setDriveSettings(null)
    setDriveErr('')
    setFolderSettings(null)
    setFolderErr('')
    setConfirmRWFolder(null)
    api.GetVMDriveShareSettings(detail.name)
      .then((settings) => { if (active) setDriveSettings(settings) })
      .catch((e) => { if (active) setDriveErr(parseAppError(e).summary) })
    api.GetVMSharedFolderSettings(detail.name)
      .then((settings) => { if (active) setFolderSettings(settings) })
      .catch((e) => { if (active) setFolderErr(formatFolderError(e)) })
    return () => { active = false }
  }, [isBuiltinQemu, hasGuestTools, detail.name])

  useEffect(() => {
    if (!isBuiltinQemu) return
    let active = true
    setMacReveal(false)
    setSshProbe(null)
    setAdbProbe(null)
    setPortFwdErr('')
    setProxyErr('')
    api.GetVMNetworkStatus(detail.name)
      .then((st) => {
        if (!active) return
        setNetStatus(st)
        setProxyCustomDraft(st.proxy_share?.custom_url ?? '')
      })
      .catch(() => {})
    return () => { active = false }
  }, [isBuiltinQemu, detail.name, running, detail.network, detail.network_mode, detail.ssh_port, detail.adb_port])

  const netMode = (detail.network_mode || (detail.network ? 'nat' : 'off')) as 'off' | 'nat' | 'bridge'
  const natEnabled = detail.network && netMode !== 'bridge'

  useEffect(() => {
    if (!isBuiltinQemu || !natEnabled || form.ssh_port <= 0) {
      setSshLiveConflict(null)
      return
    }
    if (form.ssh_port === base.ssh_port && netStatus) {
      setSshLiveConflict(netStatus.ssh_conflict ?? null)
      return
    }
    let active = true
    const timer = window.setTimeout(() => {
      api.CheckVMPortConflict(detail.name, 'tcp', '127.0.0.1', form.ssh_port, '', false)
        .then((c) => { if (active) setSshLiveConflict(c ?? null) })
        .catch(() => {})
    }, 220)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [isBuiltinQemu, detail.name, natEnabled, form.ssh_port, base.ssh_port, netStatus])

  useEffect(() => {
    if (!isBuiltinQemu || !hasADB || !natEnabled || form.adb_port <= 0) {
      setAdbLiveConflict(null)
      return
    }
    if (form.adb_port === base.adb_port) {
      setAdbLiveConflict(null)
      return
    }
    let active = true
    const timer = window.setTimeout(() => {
      api.CheckVMPortConflict(detail.name, 'tcp', '127.0.0.1', form.adb_port, '', true)
        .then((c) => { if (active) setAdbLiveConflict(c ?? null) })
        .catch(() => {})
    }, 220)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [isBuiltinQemu, hasADB, detail.name, natEnabled, form.adb_port, base.adb_port])

  useEffect(() => {
    if (!portFwdOpen || pfHostPort < 1 || pfHostPort > 65535) {
      setPfConflict(null)
      return
    }
    let active = true
    const timer = window.setTimeout(() => {
      api.CheckVMPortConflict(detail.name, pfProto, pfBind, pfHostPort, '', true)
        .then((c) => { if (active) setPfConflict(c ?? null) })
        .catch(() => {})
    }, 180)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [detail.name, portFwdOpen, pfProto, pfBind, pfHostPort])

  const set = <K extends QemuField>(k: K, v: QemuForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const isDirty = (k: QemuField) => !sameField(k, form[k], base[k])
  const changed = QEMU_FIELDS.filter(isDirty)
  const changedCount = changed.length
  const changedIn = (c: Cat) => changed.filter((f) => FIELD_CAT[f] === c).length
  const issueOf = (f: QemuField) => issues.find((i) => i.field === f)?.message
  const issueIn = (c: Cat) => issues.some((i) => FIELD_CAT[i.field as QemuField] === c)
  const strayIssues = issues.filter((i) => !(i.field in FIELD_CAT))
  const resetAll = () => { setForm(base); setIssues([]); setErr('') }

  const pickFile = async (key: string, title: string): Promise<string | null> => {
    const pattern = key === 'iso_path' ? '*.iso' : '*.qcow2;*.img;*.raw'
    const p = await api.PickFile(title, pattern)
    return p || null
  }

  const handleSaveQemu = async () => {
    if (changed.length === 0) return
    setSaving(true)
    setErr('')
    setIssues([])
    const payload: Record<string, unknown> = {}
    for (const k of changed) {
      payload[k] = k === 'resolution' ? canonicalResolution(form.resolution) : form[k]
    }
    try {
      const iss = await api.ValidateDriverSettings(detail.name, payload)
      if (iss && iss.length > 0) {
        setIssues(iss)
        return
      }
      await api.ApplyDriverSettings(detail.name, payload)
      onSaved()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setSaving(false)
    }
  }

  const handleSaveSchema = async () => {
    setSaving(true)
    setErr('')
    try {
      const iss = await api.ValidateDriverSettings(detail.name, schemaValues)
      if (iss && iss.length > 0) {
        setErr(iss[0].message)
        return
      }
      await api.ApplyDriverSettings(detail.name, schemaValues)
      onSaved()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setSaving(false)
    }
  }

  const handleResize = async () => {
    if (!diskSizeInput.trim()) return
    setDiskBusy('resize')
    setErr('')
    try {
      const res = await api.ResizeVMDisk(detail.name, diskSizeInput.trim())
      onToast({
        kind: 'ok',
        title: `${tr('driverDiskResizeBtn')}: ${diskSizeInput.trim()}`,
        description: res.guest_expand_cmd || undefined,
      })
      onDiskChanged()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setDiskBusy(null)
    }
  }

  const handleCompact = async () => {
    setDiskBusy('compact')
    setErr('')
    try {
      await api.CompactVMDisk(detail.name)
      onToast({ kind: 'ok', title: tr('driverDiskCompactBtn') })
      onDiskChanged()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setDiskBusy(null)
    }
  }

  const selectedDrives = () => (driveSettings?.drives ?? []).filter((d) => d.selected).map((d) => d.drive)

  const updateDriveShares = async (enabled: boolean, selected: string[]) => {
    if (driveBusyRef.current || !driveSettings) return
    driveBusyRef.current = true
    const vmName = detail.name
    setDriveBusy(true)
    setDriveErr('')
    try {
      const next = await api.SetVMDriveShareSettings(vmName, enabled, selected)
      if (activeVMNameRef.current === vmName) setDriveSettings(next)
    } catch (e) {
      if (activeVMNameRef.current === vmName) setDriveErr(parseAppError(e).summary)
    } finally {
      driveBusyRef.current = false
      setDriveBusy(false)
    }
  }

  const runFolderOp = async (op: (vmName: string) => Promise<SharedFolderSettings | null>) => {
    if (folderBusyRef.current || !folderSettings) return
    const opSeq = ++folderOpSeqRef.current
    folderBusyRef.current = true
    const vmName = detail.name
    setFolderBusy(true)
    setFolderErr('')
    try {
      const next = await op(vmName)
      if (next && activeVMNameRef.current === vmName && folderOpSeqRef.current === opSeq) {
        setFolderSettings(next)
      }
    } catch (e) {
      if (activeVMNameRef.current === vmName && folderOpSeqRef.current === opSeq) {
        setFolderErr(formatFolderError(e))
      }
    } finally {
      if (folderOpSeqRef.current === opSeq) {
        folderBusyRef.current = false
        setFolderBusy(false)
      }
    }
  }

  const handleAddFolder = () => runFolderOp(async (vmName) => {
    const picked = await api.PickDirectory(tr('folderSharePickTitle'))
    if (!picked || activeVMNameRef.current !== vmName) return null
    return api.AddVMSharedFolder(vmName, picked)
  })

  const updateFolderMode = (folderID: string, mode: SharedFolderMode) =>
    runFolderOp((vmName) => api.SetVMSharedFolderMode(vmName, folderID, mode))

  const handleRemoveFolder = (folderID: string) =>
    runFolderOp((vmName) => api.RemoveVMSharedFolder(vmName, folderID))

  const handleProbeSSH = async () => {
    if (sshProbeBusy) return
    setSshProbeBusy(true)
    try {
      const res = await api.ProbeVMSSH(detail.name)
      setSshProbe(res)
    } catch (e) {
      setSshProbe({ status: 'port_closed', port: detail.ssh_port, error: parseAppError(e).summary })
    } finally {
      setSshProbeBusy(false)
    }
  }

  const handleProbeADB = async () => {
    if (adbProbeBusy) return
    setAdbProbeBusy(true)
    try {
      const res = await api.ProbeVMADB(detail.name)
      setAdbProbe(res)
    } catch (e) {
      setAdbProbe({ status: 'port_closed', port: detail.adb_port ?? form.adb_port, adb_available: false, error: parseAppError(e).summary })
    } finally {
      setAdbProbeBusy(false)
    }
  }

  const openAddPortForward = () => {
    setPfModalErr('')
    setPfConflict(null)
    setPfName('Web')
    setPfProto('tcp')
    setPfHostPort(3000)
    setPfGuestPort(3000)
    setPfBind('127.0.0.1')
    setPortFwdOpen(true)
  }

  const handleAddPortForward = async () => {
    if (portFwdBusy) return
    setPfModalErr('')
    setPortFwdBusy(true)
    try {
      const next = await api.AddVMPortForward(detail.name, {
        id: '',
        name: pfName.trim() || `${pfProto.toUpperCase()}-${pfGuestPort}`,
        protocol: pfProto,
        bind_addr: pfBind,
        host_port: pfHostPort,
        guest_port: pfGuestPort,
        enabled: true,
      })
      setNetStatus(next)
      setPortFwdOpen(false)
      setPortFwdErr('')
    } catch (e) {
      setPfModalErr(parseAppError(e).summary)
    } finally {
      setPortFwdBusy(false)
    }
  }

  const handleTogglePortForward = async (item: PortForwardItem, enabled: boolean) => {
    if (portFwdBusy) return
    setPortFwdErr('')
    setPortFwdBusy(true)
    try {
      const next = await api.UpdateVMPortForward(detail.name, {
        id: item.id,
        name: item.name,
        protocol: item.protocol,
        bind_addr: item.bind_addr,
        host_port: item.host_port,
        guest_port: item.guest_port,
        enabled,
      })
      setNetStatus(next)
    } catch (e) {
      setPortFwdErr(parseAppError(e).summary)
    } finally {
      setPortFwdBusy(false)
    }
  }

  const handleRemovePortForward = async (ruleID: string) => {
    if (portFwdBusy) return
    setPortFwdErr('')
    setPortFwdBusy(true)
    try {
      const next = await api.RemoveVMPortForward(detail.name, ruleID)
      setNetStatus(next)
    } catch (e) {
      setPortFwdErr(parseAppError(e).summary)
    } finally {
      setPortFwdBusy(false)
    }
  }

  const updateProxyShare = async (patch: Partial<ProxyShareConfig>) => {
    if (proxyBusy) return
    const cur = netStatus?.proxy_share
    const nextCfg: ProxyShareConfig = {
      enabled: patch.enabled ?? cur?.enabled ?? false,
      mode: patch.mode ?? cur?.mode ?? 'follow_host',
      custom_url: patch.custom_url ?? (patch.mode === 'custom' ? proxyCustomDraft : cur?.custom_url ?? ''),
      apply_to_shell: patch.apply_to_shell ?? cur?.apply_to_shell ?? false,
    }
    setProxyErr('')
    setProxyBusy(true)
    try {
      const next = await api.SetVMProxyShare(detail.name, nextCfg)
      setNetStatus(next)
      setProxyCustomDraft(next.proxy_share?.custom_url ?? nextCfg.custom_url ?? '')
    } catch (e) {
      setProxyErr(parseAppError(e).summary)
    } finally {
      setProxyBusy(false)
    }
  }

  const onKeyDown: React.KeyboardEventHandler = (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
      e.preventDefault()
      if (!saving && changed.length > 0) void handleSaveQemu()
    }
  }

  if (!isBuiltinQemu) {
    return (
      <Modal className="settings-dialog" title={`${tr('settings')} · ${detail.name}`} closeLabel={tr('close')} onClose={onClose}>
        <div className="dialog-body">
          <div className="stack-3">
            {err && <div className="notice notice-error">{err}</div>}
            {driverSummary?.settings_schema && (
              <SchemaForm
                locale={locale}
                schema={driverSummary.settings_schema}
                values={schemaValues}
                onChange={setSchemaValues}
                onPickFile={pickFile}
              />
            )}
            <SetGroup title={tr('driverDiskResizeTitle')}>
              <SetRow
                title={tr('diskSize')}
                desc={running ? tr('stopBeforeDiskOp') : tr('linuxDiskResizeHint')}
                control={
                  <div className="hstack" style={{ gap: 'var(--sp-2)' }}>
                    <input
                      className="input"
                      style={{ width: 110 }}
                      disabled={running || !!diskBusy}
                      value={diskSizeInput}
                      onChange={(e) => setDiskSizeInput(e.target.value)}
                    />
                    <Button disabled={running || !!diskBusy} busy={diskBusy === 'resize'} onClick={() => void handleResize()}>
                      {tr('driverDiskResizeBtn')}
                    </Button>
                    <Button variant="ghost" disabled={running || !!diskBusy} busy={diskBusy === 'compact'} onClick={() => void handleCompact()}>
                      {tr('driverDiskCompactBtn')}
                    </Button>
                  </div>
                }
              />
            </SetGroup>
            {renderVMPluginGroup('collaboration')}
          </div>
        </div>
        <div className="dialog-foot">
          <Button variant="ghost" onClick={onClose}>{tr('cancel')}</Button>
          <Button variant="primary" busy={saving} disabled={saving} onClick={() => void handleSaveSchema()}>
            {tr('save')}
          </Button>
        </div>
      </Modal>
    )
  }

  const threads = Math.max(host.logical_cpus || 0, 1)
  const cpuRec = recommendedCPUs(host)
  const memRec = recommendedMemoryGB(host)
  const memSafe = memorySafeLimitGB(host)
  const memMax = Math.max(Math.floor((host.total_ram_gb || 16) * 0.85), memRec, 4)
  const memGB = Math.round(parseMemoryGB(form.memory) ?? memRec)
  const realGPUs = (host.gpus ?? []).filter((g) => g.kind !== 'virtual')
  const hasNvidiaGPU = realGPUs.some((g) => /nvidia/i.test(g.name) || g.vendor_id?.toLowerCase().replace(/^0x/, '') === '10de')
  const diskSummary = String(detail.driver_data?.disk_size || '')
  const sshOn = hasSSH && natEnabled && form.ssh_port > 0
  const adbOn = hasADB && natEnabled && form.adb_port > 0
  const primaryDisplay = host.primary_display ?? (host.displays ?? []).find((d) => d.primary) ?? (host.displays ?? [])[0]
  const nativeRes = primaryDisplay && primaryDisplay.width > 0 && primaryDisplay.height > 0
    ? `${primaryDisplay.width}x${primaryDisplay.height}`
    : ''
  const qemuAutoRes = resolveQemuAutoResolution(host, form.borderless)
  const resArt = (r: string) => {
    const m = /^(\d+)\s*[x×]\s*(\d+)$/i.exec(r)
    return m ? <ScreenArt w={Number(m[1])} h={Number(m[2])} /> : <ScreenArt w={16} h={10} />
  }
  const qemuPresetItems: { value: string; sub?: string; native?: boolean }[] = isAndroid
    ? ANDROID_RES_PRESETS.map((p) => ({
        value: p.value,
        sub: tr(p.sub),
        native: nativeRes !== '' && normalizeResolution(p.value) === normalizeResolution(nativeRes),
      }))
    : (() => {
        const list: string[] = [...LINUX_RES_PRESETS]
        if (nativeRes && !list.some((r) => normalizeResolution(r) === normalizeResolution(nativeRes))) {
          list.push(nativeRes)
        }
        return list.map((r) => ({
          value: r,
          native: nativeRes !== '' && normalizeResolution(r) === normalizeResolution(nativeRes),
        }))
      })()
  const matchedResPreset = qemuPresetItems.find((p) => normalizeResolution(p.value) === normalizeResolution(form.resolution))
  const isAutoRes = !forceCustomRes && form.resolution.trim() === ''
  const customRes = !isAutoRes && (forceCustomRes || !matchedResPreset)
  const resCardValue = isAutoRes ? '' : (customRes ? CUSTOM_RESOLUTION_OPTION : matchedResPreset?.value)
  const resBad = customRes && !isValidResolution(form.resolution)
  const resCardOptions = [
    {
      value: '',
      title: tr('resAuto'),
      sub: tr('resAutoSub', { res: qemuAutoRes.replace('x', ' × ') }),
      art: resArt(qemuAutoRes),
      badges: [tr('recommendedBadge')],
    },
    ...qemuPresetItems.map((p) => ({
      value: p.value,
      title: p.value.replace('x', ' × '),
      sub: p.sub,
      art: resArt(p.value),
      badges: p.native ? [tr('resNativeBadge')] : undefined,
    })),
    {
      value: CUSTOM_RESOLUTION_OPTION,
      title: tr('resCustom'),
      sub: tr('resCustomSub'),
      art: <span className="screen-art custom" aria-hidden="true" />,
    },
  ]
  const resDesc = [hostDisplayDesc(host, tr), tr(isAndroid ? 'androidResHint' : 'linuxResHint')].filter(Boolean).join(' · ')
  const cacheDesc = form.disk_cache === 'writeback'
    ? tr('diskCacheDescWriteback')
    : form.disk_cache === 'none'
      ? tr('diskCacheDescNone')
      : form.disk_cache === 'unsafe'
        ? tr('diskCacheDescUnsafe')
        : tr('diskCacheDescDefault')

  const pages: Record<Cat, React.ReactNode> = {
    general: (
      <>
      <SetGroup>
        <SetRow
          title={tr('linuxFirmwareTitle')}
          desc={tr(isAndroid ? 'androidFirmwareHint' : 'linuxFirmwareHint')}
          dirty={isDirty('firmware')}
          onReset={() => set('firmware', base.firmware)}
          error={issueOf('firmware')}
          control={
            <PopupSelect
              id="set-linux-firmware"
              label={tr('linuxFirmwareTitle')}
              value={form.firmware}
              onChange={(v) => set('firmware', v as 'uefi' | 'bios')}
              options={[
                { value: 'uefi', label: tr('linuxFirmwareUefi') },
                { value: 'bios', label: tr('linuxFirmwareBios') },
              ]}
            />
          }
        />
        <SetRow
          title={tr('linuxIsoAttachedTitle')}
          desc={form.iso_path ? <span className="mono path-text" title={form.iso_path}>{form.iso_path}</span> : tr('linuxIsoEmpty')}
          dirty={isDirty('iso_path')}
          onReset={() => set('iso_path', base.iso_path)}
          error={issueOf('iso_path')}
          control={
            <div className="hstack">
              {form.iso_path && (
                <Button variant="ghost" onClick={() => set('iso_path', '')}>{tr('linuxIsoClear')}</Button>
              )}
              <Button onClick={async () => {
                const picked = await pickFile('iso_path', tr('linuxIsoAttachedTitle'))
                if (picked) set('iso_path', picked)
              }}>
                {tr('wizChooseFile')}
              </Button>
            </div>
          }
        />
      </SetGroup>
      {renderVMPluginGroup('collaboration')}
      </>
    ),

    compute: (
      <>
        <SetGroup title={tr('factCPU')}>
          <SetRow
            title={tr('vcpus')}
            desc={form.cpus > threads - 2 && threads > 2
              ? <span className="warn-text">{tr('cpuOverHint')}</span>
              : tr('cpuRecHint', { rec: cpuRec, n: threads })}
            dirty={isDirty('cpus')}
            onReset={() => set('cpus', base.cpus)}
            error={issueOf('cpus')}
            block={
              <RangeField
                label={tr('vcpus')}
                value={form.cpus}
                min={1}
                max={threads}
                unit={tr('coresUnit')}
                onChange={(v) => set('cpus', v)}
                recommend={[Math.min(4, cpuRec), cpuRec]}
                warnFrom={threads > 2 ? threads - 1 : undefined}
                marks={[1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64].concat(threads).map((n) => ({ value: n, label: String(n) }))}
              />
            }
          />
          {onOpenAffinity && (
            <SetRow
              title={tr('affinityTitle')}
              desc={affinityStatus ? `${formatAffinitySummary(locale, affinityStatus)} · ${tr('affinityRowDesc')}` : tr('affinityRowDesc')}
              control={
                <Button variant="secondary" icon={<Cpu size={13} aria-hidden="true" />} onClick={onOpenAffinity}>
                  {tr('affinityConfigure')}
                </Button>
              }
            />
          )}
        </SetGroup>
        <SetGroup title={tr('factMemory')}>
          <SetRow
            title={tr('guestMemory')}
            desc={memGB > memSafe
              ? <span className="warn-text">{tr('memOverHint')}</span>
              : host.commit_avail_gb > 0
                ? tr('memCommitHint', { avail: host.commit_avail_gb.toFixed(1), rec: memRec })
                : tr('memRecHint', { rec: memRec, n: host.total_ram_gb.toFixed(0) })}
            dirty={isDirty('memory')}
            onReset={() => set('memory', base.memory)}
            error={issueOf('memory')}
            block={
              <RangeField
                label={tr('guestMemory')}
                value={memGB}
                min={2}
                max={memMax}
                unit="GB"
                onChange={(gb) => set('memory', `${gb}G`)}
                recommend={[Math.min(4, memRec), memRec]}
                warnFrom={memSafe + 1}
                marks={MEMORY_MARKS.concat(memMax).map((n) => ({ value: n, label: String(n) }))}
              />
            }
          />
        </SetGroup>
      </>
    ),

    display: (
      <>
        <SetGroup title={tr('groupGraphics')}>
          <SetRow
            title={tr('graphicsBackend')}
            desc={tr(
              isAndroid
                ? (form.graphics === 'virgl'
                  ? 'androidGfxVirglRecDesc'
                  : form.graphics === 'venus'
                    ? 'androidGfxVenusExpDesc'
                    : 'linuxGfxSafe2dDesc')
                : (form.graphics === 'venus'
                  ? 'linuxGfxVenusDesc'
                  : form.graphics === 'virgl'
                    ? 'linuxGfxVirglDesc'
                    : 'linuxGfxSafe2dDesc'),
            )}
            dirty={isDirty('graphics')}
            onReset={() => set('graphics', base.graphics)}
            error={issueOf('graphics')}
            control={
              <Segmented<'venus' | 'virgl' | 'safe2d'>
                label={tr('graphicsBackend')}
                value={form.graphics}
                onChange={(v) => set('graphics', v)}
                options={isAndroid
                  ? [
                      { value: 'virgl', label: tr('linuxGfxVirglShort') },
                      { value: 'venus', label: tr('linuxGfxVenusShort') },
                      { value: 'safe2d', label: tr('linuxGfxSafe2dShort') },
                    ]
                  : [
                      { value: 'venus', label: tr('linuxGfxVenusShort') },
                      { value: 'virgl', label: tr('linuxGfxVirglShort') },
                      { value: 'safe2d', label: tr('linuxGfxSafe2dShort') },
                    ]}
              />
            }
          />
          <SetRow
            title={tr('linuxHostmemTitle')}
            desc={tr('linuxHostmemHint')}
            disabled={form.graphics !== 'venus'}
            reason={tr('linuxHostmemVenusOnly')}
            dirty={isDirty('hostmem')}
            onReset={() => set('hostmem', base.hostmem)}
            error={issueOf('hostmem')}
            control={
              <Segmented<'2G' | '4G' | '8G'>
                label={tr('linuxHostmemTitle')}
                value={form.hostmem}
                onChange={(v) => set('hostmem', v)}
                options={[
                  { value: '2G', label: '2 GB' },
                  { value: '4G', label: '4 GB' },
                  { value: '8G', label: '8 GB' },
                ]}
              />
            }
          />
          <SetRow
            title={tr('linuxHostGpuRow')}
            desc={realGPUs.length === 0
              ? <span className="warn-text">{tr('gpuUnavailableHint')}</span>
              : hasNvidiaGPU
                ? tr('linuxHostGpuNvidiaHint')
                : undefined}
            control={
              <span className="muted">
                {host.recommended_gpu ? shortGPUName(host.recommended_gpu.name) : realGPUs[0] ? shortGPUName(realGPUs[0].name) : '—'}
              </span>
            }
          />
        </SetGroup>
        <SetGroup title={tr('displayGroup')}>
          <SetRow
            title={tr('fullscreenLaunch')}
            desc={tr('linuxFullscreenHint')}
            dirty={isDirty('borderless')}
            onReset={() => set('borderless', base.borderless)}
            error={issueOf('borderless')}
            control={<Switch label={tr('fullscreenLaunch')} checked={form.borderless} onChange={(v) => set('borderless', v)} />}
          />
          <SetRow
            title={tr('resolution')}
            desc={resDesc}
            dirty={isDirty('resolution')}
            onReset={() => {
              setForceCustomRes(false)
              set('resolution', base.resolution)
            }}
            error={issueOf('resolution') ?? (resBad ? tr('resInvalid') : undefined)}
            block={
              <>
                <OptionCards
                  label={tr('resolution')}
                  value={resCardValue}
                  onChange={(v) => {
                    if (v === '') {
                      setForceCustomRes(false)
                      set('resolution', '')
                    } else if (v === CUSTOM_RESOLUTION_OPTION) {
                      setForceCustomRes(true)
                      if (!form.resolution.trim()) {
                        set('resolution', qemuAutoRes)
                      }
                    } else {
                      setForceCustomRes(false)
                      set('resolution', v)
                    }
                  }}
                  options={resCardOptions}
                />
                {customRes && (
                  <input
                    className="input mono res-input"
                    aria-label={tr('resolution')}
                    placeholder={isAndroid ? '1080x1920' : '2560x1600'}
                    autoFocus
                    value={form.resolution}
                    onChange={(e) => set('resolution', e.target.value)}
                    onBlur={() => {
                      const matched = qemuPresetItems.find((p) => normalizeResolution(p.value) === normalizeResolution(form.resolution))
                      if (matched) {
                        set('resolution', matched.value)
                        setForceCustomRes(false)
                        return
                      }
                      if (isValidResolution(form.resolution)) {
                        const canon = canonicalResolution(form.resolution)
                        if (canon !== form.resolution) set('resolution', canon)
                      }
                    }}
                  />
                )}
              </>
            }
          />
          <SetRow
            title={tr('displays')}
            desc={tr('linuxDisplaysHint')}
            dirty={isDirty('displays')}
            onReset={() => set('displays', base.displays)}
            error={issueOf('displays')}
            control={
              <Segmented<number>
                label={tr('displays')}
                value={form.displays}
                onChange={(v) => set('displays', v)}
                options={[1, 2, 3, 4].map((n) => ({ value: n, label: String(n) }))}
              />
            }
          />
        </SetGroup>
      </>
    ),

    storage: (
      <>
        <SetGroup title={tr('driverDiskResizeTitle')}>
          <SetRow
            title={tr('diskSize')}
            desc={running ? tr('stopBeforeDiskOp') : [diskSummary, tr(isAndroid ? 'androidDiskResizeHint' : 'linuxDiskResizeHint')].filter(Boolean).join(' · ')}
            control={
              <div className="hstack">
                <input
                  className="input"
                  style={{ width: 96 }}
                  aria-label={tr('diskSize')}
                  disabled={running || !!diskBusy}
                  value={diskSizeInput}
                  onChange={(e) => setDiskSizeInput(e.target.value)}
                />
                <Button disabled={running || !!diskBusy} busy={diskBusy === 'resize'} onClick={() => void handleResize()}>
                  {tr('driverDiskResizeBtn')}
                </Button>
                <Button variant="ghost" disabled={running || !!diskBusy} busy={diskBusy === 'compact'} onClick={() => void handleCompact()}>
                  {tr('driverDiskCompactBtn')}
                </Button>
              </div>
            }
          />
          <SetRow
            title={tr('diskController')}
            desc={tr('linuxStorageVirtioDesc')}
            control={<span className="muted">VirtIO-BLK · qcow2</span>}
          />
          <SetRow
            title={tr('diskCacheTitle')}
            desc={cacheDesc}
            dirty={isDirty('disk_cache')}
            onReset={() => set('disk_cache', base.disk_cache)}
            error={issueOf('disk_cache')}
            control={
              <Segmented<DiskCache>
                label={tr('diskCacheTitle')}
                value={form.disk_cache}
                onChange={(v) => set('disk_cache', v)}
                options={[
                  { value: 'default', label: tr('diskCacheOptionDefault') },
                  { value: 'writeback', label: tr('diskCacheOptionWriteback') },
                  { value: 'none', label: tr('diskCacheOptionNone') },
                  { value: 'unsafe', label: tr('diskCacheOptionUnsafe') },
                ]}
              />
            }
          />
        </SetGroup>

        {hasGuestTools && (
        <SetGroup title={tr('driveShareTitle')} note={tr('driveShareReadOnly')}>
          <SetRow
            title={tr('driveShareMaster')}
            desc={tr('driveShareMasterDesc')}
            control={
              <Switch
                label={tr('driveShareMaster')}
                checked={!!driveSettings?.enabled}
                disabled={!driveSettings || driveBusy || !!detail.guest_tools_disabled}
                onChange={(enabled) => void updateDriveShares(enabled, selectedDrives())}
              />
            }
          />
          {detail.guest_tools_disabled && <div className="notice">{tr('gtStatusOffTip')}</div>}
          {driveErr && <div className="notice" role="alert">{driveErr}</div>}
          {driveSettings?.enabled && driveSettings.drives.map((drive) => {
            const title = `Windows (${drive.drive}:)`
            return (
              <SetRow
                key={drive.drive}
                title={title}
                desc={drive.system ? <span className="warn-text">{tr('driveShareSystem')}</span> : undefined}
                disabled={driveBusy || !!detail.guest_tools_disabled}
                control={
                  <Switch
                    label={title}
                    checked={drive.selected}
                    disabled={driveBusy}
                    onChange={(enabled) => {
                      const next = selectedDrives().filter((letter) => letter !== drive.drive)
                      if (enabled) next.push(drive.drive)
                      void updateDriveShares(driveSettings?.enabled ?? false, next)
                    }}
                  />
                }
              />
            )
          })}
          {driveSettings && driveSettings.drives.length === 0 && (
            <SetValue title={tr('driveShareTitle')} value={tr('driveShareNoDrives')} />
          )}
        </SetGroup>
        )}

        {hasGuestTools && (
        <SetGroup title={tr('folderShareTitle')} note={tr('folderShareNote')}>
          <SetRow
            title={tr('folderShareAddTitle')}
            desc={tr('folderShareDesc')}
            disabled={folderBusy || !!detail.guest_tools_disabled}
            control={
              <Button
                variant="secondary"
                icon={<FolderPlus size={14} aria-hidden="true" />}
                busy={folderBusy}
                disabled={!folderSettings || folderBusy || !!detail.guest_tools_disabled}
                onClick={() => void handleAddFolder()}
              >
                {tr('folderShareAdd')}
              </Button>
            }
          />
          {folderErr && <div className="notice" role="alert">{folderErr}</div>}
          {folderSettings && folderSettings.folders.length === 0 && (
            <SetValue title={tr('folderShareListTitle')} value={tr('folderShareEmpty')} />
          )}
          {folderSettings?.folders.map((folder) => {
            const mode: SharedFolderMode = !folder.enabled ? 'disabled' : folder.writable ? 'rw' : 'ro'
            const activeMode: SharedFolderMode | undefined = folder.available ? mode : (!folder.enabled ? 'disabled' : undefined)
            const issueText = !folder.available ? formatFolderIssue(folder.issue) : ''
            return (
              <SetRow
                key={folder.id}
                title={folder.name}
                desc={
                  <>
                    <code className="inline-code folder-path" title={folder.host_path}>{folder.host_path}</code>
                    {issueText && <div className="warn-text">{issueText}</div>}
                    {!issueText && folder.enabled && folder.writable && (
                      <div className="warn-text">{tr('folderShareWritableWarn')}</div>
                    )}
                  </>
                }
                disabled={folderBusy || !!detail.guest_tools_disabled}
                control={
                  <div className="hstack">
                    <Segmented<SharedFolderMode>
                      label={folder.name}
                      value={activeMode}
                      options={[
                        { value: 'disabled', label: tr('folderShareModeDisabled') },
                        { value: 'ro', label: tr('folderShareModeRO'), disabled: !folder.available },
                        { value: 'rw', label: tr('folderShareModeRW'), disabled: !folder.available },
                      ]}
                      onChange={(nextMode) => {
                        if (nextMode === activeMode) return
                        if (nextMode === 'rw') {
                          setConfirmRWFolder(folder)
                          return
                        }
                        void updateFolderMode(folder.id, nextMode)
                      }}
                    />
                    <IconButton
                      small
                      label={tr('folderShareRemove')}
                      icon={<Trash2 size={13} />}
                      disabled={folderBusy || !!detail.guest_tools_disabled}
                      onClick={() => void handleRemoveFolder(folder.id)}
                    />
                  </div>
                }
              />
            )
          })}
        </SetGroup>
        )}

        <VMNetworkSettings
          name={detail.name}
          locale={locale}
          running={running}
          disabled={saving || netBusy}
          stagedDirty={changed.length > 0}
          onBusy={setNetBusy}
          onSaved={onSaved}
        />

        <SetGroup title={tr('catNetwork')}>
          {hasSSH && (
          <SetRow
            title={tr('sshForward')}
            desc={
              sshOn ? (
                <div className="stack-1">
                  <span className="net-cmd-inline">
                    <code className="inline-code">{sshCommand(form.ssh_port, netStatus?.ssh_user)}</code>
                    {onCopy && (
                      <IconButton
                        small
                        label={tr('copy')}
                        icon={<Copy size={13} />}
                        onClick={() => onCopy(sshCommand(form.ssh_port, netStatus?.ssh_user))}
                      />
                    )}
                    {running && natEnabled && detail.ssh_port > 0 && !isDirty('ssh_port') && (
                      <Button
                        variant="ghost"
                        icon={<Activity size={13} aria-hidden="true" />}
                        busy={sshProbeBusy}
                        onClick={() => void handleProbeSSH()}
                      >
                        {tr('sshProbeBtn')}
                      </Button>
                    )}
                  </span>
                  {sshLiveConflict?.message && <div className="warn-text">{sshLiveConflict.message}</div>}
                  {sshProbe && (
                    <div className="stack-1">
                      <span className="net-cmd-inline">
                        <span className={`conn-status is-${sshProbe.status === 'ready' ? 'ok' : sshProbe.status === 'stopped' ? 'idle' : 'err'}`}>
                          <span className="conn-status-dot" aria-hidden="true" />
                          {sshProbe.status === 'ready'
                            ? tr('sshStatusReady')
                            : sshProbe.status === 'stopped'
                              ? tr('sshStatusPending')
                              : tr('sshStatusClosed')}
                        </span>
                        <span className={sshProbe.status === 'ready' ? 'ok-text' : 'warn-text'}>
                          {sshProbe.status === 'ready'
                            ? tr('sshProbeReady', { banner: sshProbe.banner || 'SSH-2.0' })
                            : sshProbe.status === 'guest_ssh_disabled'
                              ? tr('sshProbeGuestOff')
                              : sshProbe.status === 'stopped'
                                ? tr('sshProbeStopped')
                                : tr('sshProbePortClosed', { port: sshProbe.port })}
                        </span>
                      </span>
                      {sshProbe.status === 'guest_ssh_disabled' && (
                        <div className="cmd-line">
                          <code title={LINUX_ENABLE_SSH_CMD}>{LINUX_ENABLE_SSH_CMD}</code>
                          {onCopy && (
                            <IconButton small label={tr('copy')} icon={<Copy size={13} />} onClick={() => onCopy(LINUX_ENABLE_SSH_CMD)} />
                          )}
                          {onTypeText && (
                            <IconButton
                              small
                              label={tr('typeIntoVM')}
                              icon={<Keyboard size={13} />}
                              busy={typingBusy}
                              disabled={typingBusy}
                              onClick={() => onTypeText(LINUX_ENABLE_SSH_CMD)}
                            />
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              ) : tr('sshOffDesc')
            }
            disabled={!natEnabled}
            reason={tr(netMode === 'bridge' ? 'sshNeedsNAT' : 'sshNeedsNetwork')}
            dirty={isDirty('ssh_port')}
            onReset={() => set('ssh_port', base.ssh_port)}
            error={issueOf('ssh_port')}
            control={
              <div className="hstack">
                {sshOn && (
                  <NumberField live label={tr('sshPort')} value={form.ssh_port} min={1024} max={65535} onChange={(v) => set('ssh_port', v)} />
                )}
                <Switch
                  label={tr('sshForward')}
                  checked={sshOn}
                  onChange={(on) => {
                    if (!on) { set('ssh_port', 0); return }
                    set('ssh_port', base.ssh_port > 0 ? base.ssh_port : (netStatus?.suggested_ssh_port || 2222))
                    void api.SuggestSSHPort(detail.name).then((p) => {
                      if (p > 0) set('ssh_port', p)
                    }).catch(() => {})
                  }}
                />
              </div>
            }
          />
          )}
          {hasADB && (
          <SetRow
            title={tr('androidAdbForward')}
            desc={
              adbOn ? (
                <div className="stack-1">
                  <span className="net-cmd-inline">
                    <code className="inline-code">{adbCommand(form.adb_port)}</code>
                    {onCopy && (
                      <IconButton
                        small
                        label={tr('copy')}
                        icon={<Copy size={13} />}
                        onClick={() => onCopy(adbCommand(form.adb_port))}
                      />
                    )}
                    {running && natEnabled && (detail.adb_port ?? 0) > 0 && !isDirty('adb_port') && (
                      <Button
                        variant="ghost"
                        icon={<Activity size={13} aria-hidden="true" />}
                        busy={adbProbeBusy}
                        onClick={() => void handleProbeADB()}
                      >
                        {tr('adbProbeBtn')}
                      </Button>
                    )}
                  </span>
                  {adbLiveConflict?.message && <div className="warn-text">{adbLiveConflict.message}</div>}
                  {adbProbe && (
                    <div className="stack-1">
                      <span className="net-cmd-inline">
                        <span className={`conn-status is-${adbProbe.status === 'ready' ? 'ok' : adbProbe.status === 'auth_required' ? 'warn' : adbProbe.status === 'stopped' ? 'idle' : 'err'}`}>
                          <span className="conn-status-dot" aria-hidden="true" />
                          {adbProbe.status === 'ready'
                            ? tr('adbStatusReady')
                            : adbProbe.status === 'auth_required'
                              ? tr('adbStatusAuth')
                              : adbProbe.status === 'stopped'
                                ? tr('adbStatusPending')
                                : tr('adbStatusClosed')}
                        </span>
                        <span className={adbProbe.status === 'ready' ? 'ok-text' : 'warn-text'}>
                          {adbProbe.status === 'ready'
                            ? tr('adbProbeReady', { banner: adbProbe.banner || 'adbd' })
                            : adbProbe.status === 'auth_required'
                              ? tr('adbProbeAuth')
                              : adbProbe.status === 'guest_adb_disabled'
                                ? tr('adbProbeGuestOff')
                                : adbProbe.status === 'stopped'
                                  ? tr('adbProbeStopped', { port: adbProbe.port || form.adb_port })
                                  : tr('adbProbePortClosed', { port: adbProbe.port || form.adb_port })}
                        </span>
                      </span>
                    </div>
                  )}
                </div>
              ) : tr('androidAdbOffDesc')
            }
            disabled={!natEnabled}
            reason={tr(netMode === 'bridge' ? 'adbNeedsNAT' : 'sshNeedsNetwork')}
            dirty={isDirty('adb_port')}
            onReset={() => set('adb_port', base.adb_port)}
            error={issueOf('adb_port')}
            control={
              <div className="hstack">
                {adbOn && (
                  <NumberField live label={tr('androidAdbPort')} value={form.adb_port} min={1024} max={65535} onChange={(v) => set('adb_port', v)} />
                )}
                <Switch
                  label={tr('androidAdbForward')}
                  checked={adbOn}
                  onChange={(on) => {
                    if (!on) { set('adb_port', 0); return }
                    set('adb_port', base.adb_port > 0 ? base.adb_port : 5555)
                    void api.SuggestADBPort(detail.name).then((p) => {
                      if (p > 0) set('adb_port', p)
                    }).catch(() => {})
                  }}
                />
              </div>
            }
          />
          )}
          {netStatus?.mac_address && (
            <SetValue
              title={tr('networkMacLabel')}
              mono
              value={
                <span className="hstack">
                  <span>{macReveal ? netStatus.mac_address : maskIdentity(netStatus.mac_address, 5, 5)}</span>
                  <IconButton
                    small
                    label={macReveal ? tr('smbiosHide') : tr('smbiosShow')}
                    icon={macReveal ? <EyeOff size={13} /> : <Eye size={13} />}
                    onClick={() => setMacReveal((v) => !v)}
                  />
                </span>
              }
            />
          )}
        </SetGroup>

        <SetGroup title={tr('portFwdTitle')} note={tr('portFwdNote')}>
          <SetRow
            title={tr('portFwdTitle')}
            desc={tr('portFwdDesc')}
            disabled={!natEnabled}
            reason={tr(netMode === 'bridge' ? 'sshNeedsNAT' : 'portFwdNeedsNetwork')}
            control={
              <Button
                variant="secondary"
                icon={<Plus size={14} aria-hidden="true" />}
                disabled={portFwdBusy || !natEnabled}
                onClick={openAddPortForward}
              >
                {tr('portFwdAddBtn')}
              </Button>
            }
          />
          {portFwdErr && <div className="notice notice-error" role="alert">{portFwdErr}</div>}
          {netStatus && (netStatus.port_forwards ?? []).length === 0 && (
            <SetValue title={tr('portFwdListTitle')} value={tr('portFwdEmpty')} />
          )}
          {(netStatus?.port_forwards ?? []).map((item) => {
            const protoLabel = item.protocol.toUpperCase()
            const endpoint = `${protoLabel} · ${item.bind_addr}:${item.host_port} → :${item.guest_port}`
            const statusLabel = !item.enabled
              ? tr('portFwdStatusDisabled')
              : item.applied
                ? tr('portFwdStatusActive')
                : tr('portFwdStatusPending')
            return (
              <SetRow
                key={item.id}
                title={item.name}
                desc={
                  <div className="stack-1">
                    <span className="net-cmd-inline">
                      <code className="inline-code">{endpoint}</code>
                      <span className={`badge ${item.applied ? 'badge-ok' : item.conflict ? 'badge-warn' : ''}`}>
                        {statusLabel}
                      </span>
                    </span>
                    {item.bind_addr === '0.0.0.0' && item.enabled && (
                      <div className="warn-text">{tr('portFwdLanWarn')}</div>
                    )}
                    {item.conflict?.message && (
                      <div className="warn-text">{item.conflict.message}</div>
                    )}
                    {item.error && <div className="warn-text">{item.error}</div>}
                  </div>
                }
                disabled={portFwdBusy}
                control={
                  <div className="hstack">
                    <Switch
                      label={item.name}
                      checked={item.enabled}
                      disabled={portFwdBusy || !natEnabled}
                      onChange={(en) => void handleTogglePortForward(item, en)}
                    />
                    <IconButton
                      small
                      label={tr('portFwdRemove')}
                      icon={<Trash2 size={13} />}
                      disabled={portFwdBusy}
                      onClick={() => void handleRemovePortForward(item.id)}
                    />
                  </div>
                }
              />
            )
          })}
        </SetGroup>

        <SetGroup title={tr('proxyShareTitle')} note={tr('proxyShareNote')}>
          <SetRow
            title={tr('proxyShareEnable')}
            desc={tr('proxyShareDesc')}
            disabled={!detail.network}
            reason={tr('portFwdNeedsNetwork')}
            control={
              <Switch
                label={tr('proxyShareEnable')}
                checked={!!netStatus?.proxy_share?.enabled}
                disabled={proxyBusy || !detail.network}
                onChange={(enabled) => void updateProxyShare({ enabled })}
              />
            }
          />
          {proxyErr && <div className="notice notice-error" role="alert">{proxyErr}</div>}
          {netStatus?.proxy_share && (
            <SetValue
              title={tr('proxyShareHostStatus')}
              mono={netStatus.proxy_share.host_proxy.detected}
              value={
                netStatus.proxy_share.host_proxy.detected
                  ? tr(
                    netStatus.proxy_share.host_proxy.source === 'env'
                      ? 'proxyShareHostDetectedEnv'
                      : 'proxyShareHostDetectedWin',
                    { url: netStatus.proxy_share.host_proxy.display_url || '' },
                  )
                  : tr('proxyShareHostNone')
              }
            />
          )}
          {netStatus?.proxy_share?.enabled && (
            <>
              <SetRow
                title={tr('proxyShareMode')}
                disabled={proxyBusy}
                control={
                  <Segmented<ProxyShareMode>
                    label={tr('proxyShareMode')}
                    value={netStatus.proxy_share.mode}
                    onChange={(mode) => {
                      if (mode === 'follow_host') {
                        void updateProxyShare({ mode: 'follow_host' })
                      } else if (proxyCustomDraft.trim()) {
                        void updateProxyShare({ mode: 'custom', custom_url: proxyCustomDraft.trim() })
                      } else {
                        setNetStatus((prev) => prev ? { ...prev, proxy_share: { ...prev.proxy_share, mode: 'custom' } } : prev)
                      }
                    }}
                    options={[
                      { value: 'follow_host', label: tr('proxyShareModeAuto') },
                      { value: 'custom', label: tr('proxyShareModeCustom') },
                    ]}
                  />
                }
                block={
                  netStatus.proxy_share.mode === 'custom' ? (
                    <div className="hstack">
                      <input
                        className="input mono"
                        aria-label={tr('proxyShareModeCustom')}
                        placeholder={tr('proxyShareCustomPlaceholder')}
                        spellCheck={false}
                        autoComplete="off"
                        disabled={proxyBusy}
                        value={proxyCustomDraft}
                        onChange={(e) => setProxyCustomDraft(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && proxyCustomDraft.trim()) {
                            e.preventDefault()
                            void updateProxyShare({ mode: 'custom', custom_url: proxyCustomDraft.trim() })
                          }
                        }}
                      />
                      <Button
                        variant="secondary"
                        busy={proxyBusy}
                        disabled={proxyBusy || !proxyCustomDraft.trim()}
                        onClick={() => void updateProxyShare({ mode: 'custom', custom_url: proxyCustomDraft.trim() })}
                      >
                        {tr('proxyShareApplyCustom')}
                      </Button>
                    </div>
                  ) : undefined
                }
              />
              {netStatus.proxy_share.relay_active && netStatus.proxy_share.guest_proxy_url && (
                <>
                  <SetValue
                    title={tr('proxyShareEndpoint')}
                    mono
                    value={
                      <span className="hstack">
                        <span>{netStatus.proxy_share.guest_proxy_url}</span>
                        {onCopy && (
                          <IconButton
                            small
                            label={tr('copy')}
                            icon={<Copy size={13} />}
                            onClick={() => onCopy(netStatus.proxy_share.guest_proxy_url || '')}
                          />
                        )}
                      </span>
                    }
                  />
                  {netStatus.proxy_share.shell_export_cmd && (
                    <SetRow
                      title={tr('proxyShareShellCmd')}
                      block={
                        <div className="cmd-line">
                          <code>{netStatus.proxy_share.shell_export_cmd}</code>
                          {onCopy && (
                            <IconButton
                              small
                              label={tr('copy')}
                              icon={<Copy size={14} />}
                              onClick={() => onCopy(netStatus.proxy_share.shell_export_cmd || '')}
                            />
                          )}
                        </div>
                      }
                    />
                  )}
                </>
              )}
              {hasGuestTools && (
              <SetRow
                title={tr('proxyShareAutoShell')}
                desc={tr('proxyShareAutoShellDesc')}
                disabled={proxyBusy || !!detail.guest_tools_disabled}
                control={
                  <Switch
                    label={tr('proxyShareAutoShell')}
                    checked={!!netStatus.proxy_share.apply_to_shell}
                    disabled={proxyBusy || !!detail.guest_tools_disabled}
                    onChange={(apply_to_shell) => void updateProxyShare({ apply_to_shell })}
                  />
                }
              />
              )}
              {hasADB && (
                <SetRow
                  title={tr('proxyShareAndroidAutoSync')}
                  desc={tr('proxyShareAndroidAutoSyncDesc')}
                />
              )}
            </>
          )}
        </SetGroup>
      </>
    ),

    input: (
      <SetGroup>
        <SetRow
          title={tr('enableAudio')}
          desc={tr('linuxAudioHint')}
          dirty={isDirty('audio')}
          onReset={() => set('audio', base.audio)}
          control={<Switch label={tr('enableAudio')} checked={form.audio} onChange={(v) => set('audio', v)} />}
        />
        <SetRow
          title={tr('linuxClipboardTitle')}
          desc={tr('linuxClipboardHint')}
          dirty={isDirty('clipboard')}
          onReset={() => set('clipboard', base.clipboard)}
          control={<Switch label={tr('linuxClipboardTitle')} checked={form.clipboard} onChange={(v) => set('clipboard', v)} />}
        />
      </SetGroup>
    ),

    advanced: (
      <SetGroup>
        <SetRow
          title={tr('extraArgs')}
          desc={tr('linuxExtraArgsHint')}
          dirty={isDirty('extra_args')}
          onReset={() => set('extra_args', base.extra_args)}
          error={issueOf('extra_args')}
          block={
            <input
              className="input mono"
              aria-label={tr('extraArgs')}
              value={form.extra_args}
              onChange={(e) => set('extra_args', e.target.value)}
              spellCheck={false}
            />
          }
        />
      </SetGroup>
    ),
  }

  return (
    <>
      <Modal
        className="settings-dialog"
        title={`${tr('settings')} · ${detail.name}`}
        subtitle={running ? tr('effectNextStart') : undefined}
        closeLabel={tr('close')}
        dismissable={!saving && !diskBusy && !netBusy && !confirmRWFolder && !portFwdOpen}
        onClose={onClose}
      >
        <div className="settings-split" onKeyDown={onKeyDown}>
          <nav className="settings-nav" aria-label={tr('settings')}>
            {CATS.map((c) => {
              const n = changedIn(c.id)
              const bad = issueIn(c.id)
              const Icon = c.icon
              return (
                <button
                  key={c.id}
                  type="button"
                  className="nav-item"
                  aria-current={cat === c.id ? 'page' : undefined}
                  onClick={() => setCat(c.id)}
                >
                  <span className={`nav-icon-badge nav-icon-cat-${c.id}`} aria-hidden="true"><Icon size={14} /></span>
                  <span className="nav-label">{tr(c.label)}</span>
                  {bad
                    ? <CircleAlert size={14} className="nav-issue" aria-label={tr('navHasIssue')} />
                    : n > 0 && <span className="nav-count" aria-label={tr('pendingChanges', { n })}>{n}</span>}
                </button>
              )
            })}
          </nav>

          <div className="settings-pane" ref={paneRef}>
            <h2 className="settings-pane-title">{tr(CATS.find((c) => c.id === cat)!.label)}</h2>
            {err && <div className="notice notice-error">{err}</div>}
            {strayIssues.length > 0 && (
              <div className="notice notice-error">
                <ul>{strayIssues.map((i) => <li key={i.field + i.code}>{i.message}</li>)}</ul>
              </div>
            )}
            <div key={cat} className="pane-anim">{pages[cat]}</div>
          </div>
        </div>

        <div className="dialog-foot">
          <span className="foot-status" aria-live="polite">
            {changedCount > 0
              ? <><span className="dirty-dot" aria-hidden="true" />{tr('pendingChanges', { n: changedCount })}</>
              : <span className="muted">{tr('noChanges')}</span>}
            {changedCount > 0 && (
              <button type="button" className="link-btn" disabled={saving} onClick={resetAll}>{tr('resetAll')}</button>
            )}
          </span>
          <span className="hstack">
            <Button variant="ghost" disabled={saving || netBusy} onClick={onClose}>{tr('cancel')}</Button>
            <Button variant="primary" busy={saving} disabled={saving || netBusy || changedCount === 0 || resBad} onClick={() => void handleSaveQemu()} title="Ctrl+S">
              {tr('save')}
            </Button>
          </span>
        </div>

        {portFwdOpen && (
          <Modal
            title={tr('portFwdDialogTitle')}
            subtitle={tr('portFwdDialogSub')}
            closeLabel={tr('close')}
            dismissable={!portFwdBusy}
            onClose={() => setPortFwdOpen(false)}
          >
            <div className="dialog-body">
              <div className="field">
                <span className="field-label">{tr('portFwdPresetsLabel')}</span>
                <div className="presets">
                  {[
                    { name: 'Web', proto: 'tcp' as const, port: 3000 },
                    { name: 'Vite', proto: 'tcp' as const, port: 5173 },
                    { name: 'API', proto: 'tcp' as const, port: 8080 },
                    { name: 'VNC', proto: 'tcp' as const, port: 5900 },
                  ].map((p) => (
                    <button
                      key={p.name}
                      type="button"
                      className="preset"
                      aria-pressed={pfName === p.name && pfHostPort === p.port && pfGuestPort === p.port}
                      disabled={portFwdBusy}
                      onClick={() => {
                        setPfName(p.name)
                        setPfProto(p.proto)
                        setPfHostPort(p.port)
                        setPfGuestPort(p.port)
                      }}
                    >
                      {p.name} {p.port}
                    </button>
                  ))}
                </div>
              </div>
              <label className="field">
                <span className="field-label">{tr('portFwdName')}</span>
                <input
                  className="input"
                  maxLength={48}
                  spellCheck={false}
                  autoComplete="off"
                  disabled={portFwdBusy}
                  value={pfName}
                  onChange={(e) => setPfName(e.target.value)}
                />
              </label>
              <div className="field">
                <span className="field-label">{tr('portFwdProtocol')}</span>
                <Segmented<PortForwardProtocol>
                  label={tr('portFwdProtocol')}
                  value={pfProto}
                  onChange={setPfProto}
                  options={[
                    { value: 'tcp', label: 'TCP' },
                    { value: 'udp', label: 'UDP' },
                  ]}
                />
              </div>
              <div className="field-row-2">
                <div className="field">
                  <span className="field-label">{tr('portFwdHostPort')}</span>
                  <NumberField live label={tr('portFwdHostPort')} value={pfHostPort} min={1} max={65535} onChange={setPfHostPort} />
                </div>
                <div className="field">
                  <span className="field-label">{tr('portFwdGuestPort')}</span>
                  <NumberField live label={tr('portFwdGuestPort')} value={pfGuestPort} min={1} max={65535} onChange={setPfGuestPort} />
                </div>
              </div>
              <div className="field">
                <span className="field-label">{tr('portFwdBindScope')}</span>
                <Segmented<PortForwardBindAddr>
                  label={tr('portFwdBindScope')}
                  value={pfBind}
                  onChange={setPfBind}
                  options={[
                    { value: '127.0.0.1', label: tr('portFwdBindLocal') },
                    { value: '0.0.0.0', label: tr('portFwdBindAll') },
                  ]}
                />
              </div>
              {pfBind === '0.0.0.0' && (
                <div className="notice">
                  <span className="warn-text">{tr('portFwdLanWarn')}</span>
                </div>
              )}
              {pfConflict?.message && (
                <div className="notice notice-error" role="alert">{pfConflict.message}</div>
              )}
              {pfModalErr && (
                <div className="notice notice-error" role="alert">{pfModalErr}</div>
              )}
            </div>
            <div className="dialog-foot">
              <span />
              <span className="hstack">
                <Button variant="ghost" disabled={portFwdBusy} onClick={() => setPortFwdOpen(false)}>
                  {tr('cancel')}
                </Button>
                <Button
                  variant="primary"
                  busy={portFwdBusy}
                  disabled={portFwdBusy || !!pfConflict || pfHostPort < 1 || pfHostPort > 65535 || pfGuestPort < 1 || pfGuestPort > 65535}
                  onClick={() => void handleAddPortForward()}
                >
                  {tr('portFwdAddAction')}
                </Button>
              </span>
            </div>
          </Modal>
        )}
      </Modal>

      {confirmRWFolder && (
        <Alert.Root open onOpenChange={(open) => { if (!open) setConfirmRWFolder(null) }}>
          <Alert.Portal>
            <Alert.Overlay className="overlay" />
            <Alert.Content className="dialog sm">
              <div className="dialog-body">
                <Alert.Title className="dialog-title">{tr('folderShareConfirmRWTitle')}</Alert.Title>
                <Alert.Description className="dialog-desc">
                  {tr('folderShareConfirmRWDesc', { name: confirmRWFolder.name, path: confirmRWFolder.host_path })}
                </Alert.Description>
              </div>
              <div className="dialog-foot">
                <Alert.Cancel asChild>
                  <button type="button" className="btn">{tr('cancel')}</button>
                </Alert.Cancel>
                <Alert.Action asChild>
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => {
                      const target = confirmRWFolder
                      setConfirmRWFolder(null)
                      void updateFolderMode(target.id, 'rw')
                    }}
                  >
                    {tr('folderShareConfirmRWAction')}
                  </button>
                </Alert.Action>
              </div>
            </Alert.Content>
          </Alert.Portal>
        </Alert.Root>
      )}
    </>
  )
}

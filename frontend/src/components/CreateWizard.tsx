import { Check, ChevronRight, CircleAlert, CircleCheck, CloudDownload, Copy, Disc3, FolderInput, HardDrive, LucideIcon, Package } from 'lucide-react'
import React, { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react'
import '../i18n/domains/wizard.gen'
import '../i18n/domains/settings.gen'
import { I18nKey, locText, parseAppError, t } from '../i18n'
import type { ParsedAppError } from '../i18n'
import { useNetworkPlan } from '../lib/useNetworkPlan'
import { NpcapDependency } from './NpcapDependency'
import { NetworkErrorNotice } from './NetworkErrorNotice'
import {
  GUEST_LANG_PRESETS,
  guestLangOptions,
  MEMORY_MARKS,
  controllerLabel,
  defaultGuestLang,
  findGPU,
  formatDiskUsage,
  formatMemory,
  formatResolutionLabel,
  gpuCompatHint,
  gpuLabel,
  gpuOptionValue,
  guestLangLabel,
  memorySafeLimitGB,
  parseMemoryGB,
  recommendedCPUs,
  fullscreenDisplayPresets,
  FullscreenDisplayPreset,
  hidpiLooksLike,
  hostDisplayAdvice,
  hostDisplayDesc,
  MAC_DEVICE_DISPLAY_PRESETS,
  resolveAutoDisplayPreset,
  resolveMacDevicePresetResolution,
  windowDisplayPresets,
  recommendedMemoryGB,
  shortGPUName,
  splitLangLabel,
  sshCommand,
  adbCommand,
} from '../lib/format'
import {
  AUTO_RESOLUTION_OPTION,
  buildResolutionOptions,
  initialWizardManualResolution,
  initialWizardResolution,
  normalizeResolution,
  resolveEffectiveWizardOpts,
  resolveQemuAutoResolution,
  selectWizardResolution,
  supportsAutoResolution,
  switchWizardGraphics,
  toggleWizardBorderless,
} from '../lib/displayResolution'
import { CachedInstaller, CachedOSImage, CreateOpts, DiskCache, DriverSummary, HostReport, InstalledRuntime, Locale, ProvisionRequest, Release, RemoteRuntime, Task, ValidationIssue, VMFolderInfo, VMNetworkSettings } from '../types'
import { findActiveOfflineTask, taskInstallerPhase } from '../lib/tasks'
import { Button, IconButton } from '../ui/controls'
import { NumberField, OptionCards, PopupSelect, RangeField, ScreenArt, Segmented, SetGroup, SetRow, Switch } from '../ui/settings'
import { Modal } from '../ui/dialog'
import { api } from '../wails'

const SchemaForm = lazy(() => import('./SchemaForm').then((m) => ({ default: m.SchemaForm })))
const BUILTIN_MACOS_DRIVER = 'builtin.driver.reims-macos'
const BUILTIN_LINUX_DRIVER = 'builtin.driver.qemu-linux'
const BUILTIN_ANDROID_DRIVER = 'builtin.driver.qemu-android'
const VM_NAME_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/
const PROVISION_ASCII_RE = /^[\x20-\x7E]+$/
const PROVISION_ACCOUNT_RE = /^[a-z][a-z0-9_-]{0,31}$/

type LinuxSourceMode = 'iso' | 'cloud' | 'disk' | 'blank'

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

interface LinuxWizardOpts {
  source_mode: LinuxSourceMode
  iso_path: string
  cloud_image: string
  disk_path: string
  disk_mode: 'copy' | 'in-place'
  disk_cache: DiskCache
  firmware: 'uefi' | 'bios'
  cpus: number
  memory: string
  disk_size: string
  graphics: 'venus' | 'virgl' | 'safe2d'
  hostmem: '2G' | '4G' | '8G'
  resolution: string
  displays: number
  borderless: boolean
  network: boolean
  ssh_port: number
  adb_port: number
  audio: boolean
  clipboard: boolean
  cloud_init_enabled: boolean
  cloud_init_user: string
  cloud_init_password: string
  cloud_init_ssh_key: string
  extra_args: string
  name: string
  start: boolean
}

const LINUX_SOURCES: {
  mode: LinuxSourceMode
  icon: LucideIcon
  iconTone: 'offline' | 'apple' | 'installer' | 'disk'
  title: I18nKey
  sub: I18nKey
}[] = [
  { mode: 'iso', icon: Disc3, iconTone: 'offline', title: 'linuxSrcIsoTitle', sub: 'linuxSrcIsoSub' },
  { mode: 'cloud', icon: CloudDownload, iconTone: 'apple', title: 'linuxSrcCloudTitle', sub: 'linuxSrcCloudSub' },
  { mode: 'disk', icon: HardDrive, iconTone: 'disk', title: 'linuxSrcDiskTitle', sub: 'linuxSrcDiskSub' },
  { mode: 'blank', icon: Package, iconTone: 'installer', title: 'linuxSrcBlankTitle', sub: 'linuxSrcBlankSub' },
]

const ANDROID_SOURCES: {
  mode: LinuxSourceMode
  icon: LucideIcon
  iconTone: 'offline' | 'disk' | 'installer'
  title: I18nKey
  sub: I18nKey
}[] = [
  { mode: 'iso', icon: Disc3, iconTone: 'offline', title: 'androidSrcIsoTitle', sub: 'androidSrcIsoSub' },
  { mode: 'disk', icon: HardDrive, iconTone: 'disk', title: 'linuxSrcDiskTitle', sub: 'androidSrcDiskSub' },
  { mode: 'blank', icon: Package, iconTone: 'installer', title: 'linuxSrcBlankTitle', sub: 'androidSrcBlankSub' },
]

const LINUX_STEP_OF_FIELD: Record<string, number> = {
  iso_path: 1, cloud_image: 1, disk_path: 1, firmware: 1,
  cpus: 2, memory: 2,
  disk_size: 3, disk_mode: 3, disk_cache: 3,
  graphics: 4, hostmem: 4, resolution: 4, displays: 4, borderless: 4, network: 4, ssh_port: 4, adb_port: 4, audio: 4, clipboard: 4,
}
const stepOfLinuxIssue = (i: ValidationIssue) => LINUX_STEP_OF_FIELD[i.field] ?? REVIEW_STEP

function suggestUniqueVMName(base: string, existingVMNames: string[]): string {
  const taken = new Set(existingVMNames.map((n) => n.trim().toLowerCase()))
  let cand = base
  for (let i = 2; taken.has(cand.toLowerCase()); i++) cand = `${base}-${i}`
  return cand
}

function buildLinuxOptions(l: LinuxWizardOpts, isAndroid: boolean): Record<string, unknown> {
  const out: Record<string, unknown> = {
    cpus: l.cpus,
    memory: l.memory,
    disk_size: l.disk_size,
    disk_cache: l.disk_cache,
    firmware: l.firmware,
    graphics: l.graphics,
    hostmem: l.hostmem,
    displays: l.displays,
    borderless: l.borderless,
    network: l.network,
    ssh_port: !isAndroid && l.network ? l.ssh_port : 0,
    ...(isAndroid ? { adb_port: l.network ? l.adb_port : 0 } : {}),
    audio: l.audio,
    clipboard: l.clipboard,
  }
  if (l.resolution.trim()) out.resolution = l.resolution.trim()
  if (l.source_mode === 'iso' && l.iso_path.trim()) out.iso_path = l.iso_path.trim()
  if (!isAndroid && l.source_mode === 'cloud' && l.cloud_image.trim()) out.cloud_image = l.cloud_image.trim()
  if (l.source_mode === 'disk' && l.disk_path.trim()) {
    out.disk_path = l.disk_path.trim()
    out.disk_mode = l.disk_mode
  }
  if (!isAndroid && l.cloud_init_enabled && (l.source_mode === 'cloud' || l.source_mode === 'iso')) {
    out.cloud_init_user = l.cloud_init_user.trim() || 'linux'
    if (l.cloud_init_password) out.cloud_init_password = l.cloud_init_password
    if (l.cloud_init_ssh_key.trim()) out.cloud_init_ssh_key = l.cloud_init_ssh_key.trim()
  }
  if (l.extra_args.trim()) out.extra_args = l.extra_args.trim()
  return out
}

function formatLinuxCLICommand(l: LinuxWizardOpts, isAndroid: boolean): string {
  const quote = (s: string) => (/\s/.test(s) ? `"${s}"` : s)
  const parts = ['lemon-unr', 'vm', 'create', '--driver', isAndroid ? BUILTIN_ANDROID_DRIVER : BUILTIN_LINUX_DRIVER]
  if (l.source_mode === 'iso' && l.iso_path.trim()) parts.push('--iso', quote(l.iso_path.trim()))
  if (!isAndroid && l.source_mode === 'cloud' && l.cloud_image.trim()) parts.push('--cloud-image', quote(l.cloud_image.trim()))
  if (l.source_mode === 'disk' && l.disk_path.trim()) {
    parts.push('--disk', quote(l.disk_path.trim()))
    if (l.disk_mode === 'in-place') parts.push('--disk-mode', 'in-place')
  }
  parts.push('--firmware', l.firmware, '--graphics', l.graphics)
  if (l.graphics === 'venus') parts.push('--hostmem', l.hostmem)
  if (l.resolution.trim()) parts.push('--resolution', l.resolution.trim())
  if (l.displays > 1) parts.push('--displays', String(l.displays))
  if (l.borderless) parts.push('--borderless')
  parts.push('--cpus', String(l.cpus), '--memory', l.memory)
  if (l.source_mode !== 'disk') parts.push('--disk-size', l.disk_size)
  if (l.disk_cache && l.disk_cache !== 'default') parts.push('--disk-cache', l.disk_cache)
  if (!isAndroid && l.network && l.ssh_port > 0) parts.push('--ssh-port', String(l.ssh_port))
  if (isAndroid && l.network && l.adb_port > 0) parts.push('--adb-port', String(l.adb_port))
  if (!l.network) parts.push('--network=false')
  if (!isAndroid && l.cloud_init_enabled && (l.source_mode === 'cloud' || l.source_mode === 'iso')) {
    parts.push('--cloud-init-user', quote(l.cloud_init_user.trim() || 'linux'))
  }
  parts.push(quote(l.name.trim() || (isAndroid ? 'android-vm' : 'linux-vm')))
  return parts.join(' ')
}

export interface ProvisionDraft {
  enabled: boolean
  fullName: string
  accountName: string
  password: string
  appearance: 'auto' | 'light' | 'dark'
  installGuestTools: boolean
  slaAccepted: boolean
}

const defaultProvisionDraft = (): ProvisionDraft => ({
  enabled: false,
  fullName: 'Lemon User',
  accountName: 'lemon',
  password: '',
  appearance: 'auto',
  installGuestTools: true,
  slaAccepted: false,
})

interface ProvisionErrors {
  fullName?: I18nKey
  accountName?: I18nKey
  password?: I18nKey
  slaAccepted?: I18nKey
}

function validateProvisionDraft(d: ProvisionDraft): ProvisionErrors {
  if (!d.enabled) return {}
  const errs: ProvisionErrors = {}
  const full = d.fullName.trim()
  if (!full || !PROVISION_ASCII_RE.test(full)) errs.fullName = 'provisionErrFullName'
  if (!PROVISION_ACCOUNT_RE.test(d.accountName.trim().toLowerCase())) errs.accountName = 'provisionErrAccountName'
  if (d.password.length < 4 || d.password.length > 256 || !PROVISION_ASCII_RE.test(d.password)) errs.password = 'provisionErrPassword'
  if (!d.slaAccepted) errs.slaAccepted = 'provisionErrSLA'
  return errs
}

/** Reopen the wizard where the user left it (e.g. after a failed create) or seed a non-macOS ISO from Image Market. */
export interface WizardDraft {
  opts: CreateOpts
  step: number
  manualResolution?: boolean
  provision?: ProvisionDraft
  driverID?: string
  linuxISOPath?: string
  suggestedName?: string
}

interface Props {
  locale: Locale
  host: HostReport
  fixedModeSupported?: boolean
  captureSupported?: boolean
  tasks?: Task[]
  existingVMNames?: string[]
  activeRuntimes?: Record<string, InstalledRuntime>
  runtimeTask?: Task | null
  onInstallRuntimeForKind?: (kind: string, commit: string) => void
  onDriverCreated?: (name: string, startAfter: boolean) => void
  draft?: WizardDraft | null
  onClose: () => void
  /** Called with the cleaned payload; the caller runs the create in the background. */
  onSubmit: (payload: CreateOpts, draft: WizardDraft, provision?: ProvisionRequest) => void
  /** Called once an existing VM folder has been registered in place. */
  onImported?: (name: string, startAfter: boolean) => void
}

const REVIEW_STEP = 5

// Which wizard step owns each ValidationIssue.field (internal/driver/reims/reims.go ValidateCreate).
const STEP_OF_FIELD: Record<string, number> = {
  installer: 1, disk: 1, macos: 1, guest_lang: 1,
  cpus: 2, memory: 2,
  disk_size: 3, disk_controller: 3,
  graphics: 4, gpu: 4, resolution: 4, displays: 4, ssh_port: 4,
  network_mode: 4, uplink_guid: 4,
}
const stepOfIssue = (i: ValidationIssue) => STEP_OF_FIELD[i.field] ?? REVIEW_STEP

// Step ① as large cards, one per way to get macOS (Install Image first so cached local images are front and center).
const SOURCES: { mode: 'installer' | 'offline' | 'apple' | 'disk'; icon: LucideIcon; title: I18nKey; sub: I18nKey }[] = [
  { mode: 'installer', icon: Disc3, title: 'srcInstallerTitle', sub: 'srcInstallerSub' },
  { mode: 'offline', icon: Package, title: 'srcOfflineTitle', sub: 'srcOfflineSub' },
  { mode: 'apple', icon: CloudDownload, title: 'srcAppleTitle', sub: 'srcAppleSub' },
  { mode: 'disk', icon: HardDrive, title: 'srcDiskTitle', sub: 'srcDiskSub' },
]

export const CreateWizard: React.FC<Props> = ({
  locale, host, fixedModeSupported = false, captureSupported = false, tasks = [], existingVMNames = [],
  activeRuntimes = {}, runtimeTask = null, onInstallRuntimeForKind, onDriverCreated,
  draft, onClose, onSubmit, onImported,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [step, setStep] = useState(draft?.step ?? 1)
  // Once the user has reached the review step, keep validating so step markers stay current.
  const [reviewed, setReviewed] = useState(draft?.step === REVIEW_STEP)
  const [checking, setChecking] = useState(false)
  const [err, setErr] = useState('')
  const [issues, setIssues] = useState<ValidationIssue[]>([])
  const [cmdPreview, setCmdPreview] = useState('')
  const [drivers, setDrivers] = useState<DriverSummary[]>([])
  const [driverID, setDriverID] = useState(() => (
    draft?.driverID
      ? draft.driverID
      : !draft && !activeRuntimes['reims-vgpu'] && activeRuntimes['qemu-virtio']
        ? 'builtin.driver.qemu-linux'
        : BUILTIN_MACOS_DRIVER
  ))
  const [driverOpts, setDriverOpts] = useState<Record<string, unknown>>({})
  const [driverStartAfter, setDriverStartAfter] = useState(true)
  const [driverCreating, setDriverCreating] = useState(false)
  const [driverRemoteRuntime, setDriverRemoteRuntime] = useState<RemoteRuntime | null>(null)
  const [importMode, setImportMode] = useState(false)
  const [importDir, setImportDir] = useState('')
  const [importInfo, setImportInfo] = useState<VMFolderInfo | null>(null)
  const [importInspecting, setImportInspecting] = useState(false)
  const [importName, setImportName] = useState('')
  const [importStart, setImportStart] = useState(false)
  const [importing, setImporting] = useState(false)
  const [provision, setProvision] = useState<ProvisionDraft>(() => draft?.provision ?? defaultProvisionDraft())
  const [validationRefresh, setValidationRefresh] = useState(0)

  useEffect(() => {
    let live = true
    api.ListDrivers().then((list) => { if (live) setDrivers(list ?? []) }).catch(() => {})
    return () => { live = false }
  }, [])
  const activeDriver = drivers.find((d) => d.id === driverID)
  const isLinuxDriver = driverID === BUILTIN_LINUX_DRIVER
  const isAndroidDriver = driverID === BUILTIN_ANDROID_DRIVER
  const isQemuBuiltinDriver = isLinuxDriver || isAndroidDriver
  const isCustomDriver = driverID !== BUILTIN_MACOS_DRIVER && (isQemuBuiltinDriver || !!activeDriver)
  const isGenericSchemaDriver = isCustomDriver && !isQemuBuiltinDriver
  const driverRuntimeKind = activeDriver?.runtime_kind ?? (isQemuBuiltinDriver ? 'qemu-virtio' : '')
  const driverRuntimeReady = !isCustomDriver || !driverRuntimeKind || !!activeRuntimes[driverRuntimeKind]
  const driverRuntimeInstalling = !!runtimeTask && runtimeTask.status === 'running' && (
    !driverRuntimeKind || runtimeTask.subject.startsWith(`${driverRuntimeKind}/`)
  )

  const defaultLinuxCPUs = Math.min(Math.max(4, recommendedCPUs(host)), Math.max(host.logical_cpus || 4, 1))
  const defaultLinuxMemGB = Math.min(Math.max(4, recommendedMemoryGB(host)), Math.max(memorySafeLimitGB(host), 4))
  const hasRealHostGPU = (host.gpus ?? []).some((g) => g.kind !== 'virtual')
  const defaultLinuxGfx: LinuxWizardOpts['graphics'] = hasRealHostGPU ? 'venus' : 'safe2d'
  const initAsAndroid = draft?.driverID === BUILTIN_ANDROID_DRIVER
  const [linux, setLinux] = useState<LinuxWizardOpts>(() => ({
    source_mode: 'iso',
    iso_path: draft?.linuxISOPath ?? '',
    cloud_image: '',
    disk_path: '',
    disk_mode: 'copy',
    disk_cache: 'default',
    firmware: 'uefi',
    cpus: initAsAndroid ? Math.min(4, Math.max(host.logical_cpus || 4, 1)) : defaultLinuxCPUs,
    memory: initAsAndroid ? '4G' : `${defaultLinuxMemGB}G`,
    disk_size: initAsAndroid ? '32G' : '40G',
    graphics: initAsAndroid ? (hasRealHostGPU ? 'virgl' : 'safe2d') : defaultLinuxGfx,
    hostmem: '4G',
    resolution: '',
    displays: 1,
    borderless: false,
    network: true,
    ssh_port: 2222,
    adb_port: 5555,
    audio: true,
    clipboard: true,
    cloud_init_enabled: false,
    cloud_init_user: 'linux',
    cloud_init_password: '',
    cloud_init_ssh_key: '',
    extra_args: '',
    name: suggestUniqueVMName(draft?.suggestedName || (initAsAndroid ? 'android-vm' : 'linux-vm'), existingVMNames),
    start: true,
  }))
  const [cachedMarketISOs, setCachedMarketISOs] = useState<CachedOSImage[]>([])
  const macSourceTouchedRef = useRef(!!draft?.opts)
  const linuxFileTouchedRef = useRef(!!draft?.linuxISOPath)
  useEffect(() => {
    if (!isQemuBuiltinDriver) return
    let live = true
    api.ListCachedImages(isAndroidDriver ? 'android' : 'linux')
      .then((list) => {
        if (!live) return
        const ready = (list ?? []).filter((x) => !x.partial && x.file_name.toLowerCase().endsWith('.iso'))
        setCachedMarketISOs(ready)
        if (!linuxFileTouchedRef.current && ready.length > 0) {
          const best = ready[0]
          const slug = `${best.distro || best.os_kind}${best.version ? `-${best.version}` : ''}`
            .toLowerCase()
            .replace(/[^a-z0-9._-]+/g, '-')
            .replace(/^-+|-+$/g, '')
          setLinux((cur) => {
            if (cur.source_mode !== 'iso' || cur.iso_path.trim()) return cur
            const isDefaultName = cur.name.startsWith('linux-vm') || cur.name.startsWith('android-vm')
            return {
              ...cur,
              iso_path: best.path,
              name: isDefaultName && slug ? suggestUniqueVMName(slug, existingVMNames) : cur.name,
            }
          })
          linuxFileTouchedRef.current = true
        }
      })
      .catch(() => { if (live) setCachedMarketISOs([]) })
    return () => { live = false }
  }, [isQemuBuiltinDriver, isAndroidDriver])
  const setLin = (patch: Partial<LinuxWizardOpts>) => setLinux((cur) => ({ ...cur, ...patch }))
  const [linuxIssues, setLinuxIssues] = useState<ValidationIssue[]>([])
  const [linuxChecking, setLinuxChecking] = useState(false)
  const [linuxReviewed, setLinuxReviewed] = useState(false)

  // Seed default option values and a sensible non-colliding VM name for third-party schema drivers.
  useEffect(() => {
    if (!isGenericSchemaDriver || !activeDriver) return
    const defaults: Record<string, unknown> = {}
    const props = activeDriver.create_schema?.properties ?? {}
    for (const [k, prop] of Object.entries(props)) {
      if (prop.default !== undefined) defaults[k] = prop.default
    }
    setDriverOpts((prev) => ({ ...defaults, ...prev }))
    setOpts((cur) => {
      if (!cur.name || /^macos-/i.test(cur.name)) {
        return { ...cur, name: suggestUniqueVMName('guest-vm', existingVMNames) }
      }
      return cur
    })
  }, [isGenericSchemaDriver, activeDriver?.id])

  // Track review state and validate built-in QEMU (Linux / Android) wizard live against backend driver.
  useEffect(() => {
    if (isQemuBuiltinDriver && step === REVIEW_STEP) setLinuxReviewed(true)
  }, [isQemuBuiltinDriver, step])

  useEffect(() => {
    if (!isQemuBuiltinDriver || (!linuxReviewed && step !== REVIEW_STEP)) return
    let live = true
    setLinuxChecking(true)
    const timer = setTimeout(() => {
      const localIssues: ValidationIssue[] = []
      if (linux.source_mode === 'iso' && !linux.iso_path.trim()) {
        localIssues.push({ field: 'iso_path', code: 'required', message: tr('linuxSourceFileRequired') })
      } else if (!isAndroidDriver && linux.source_mode === 'cloud' && !linux.cloud_image.trim()) {
        localIssues.push({ field: 'cloud_image', code: 'required', message: tr('linuxSourceFileRequired') })
      } else if (linux.source_mode === 'disk' && !linux.disk_path.trim()) {
        localIssues.push({ field: 'disk_path', code: 'required', message: tr('linuxSourceFileRequired') })
      }
      api.ValidateDriverCreate({
        driver_id: driverID,
        name: linux.name.trim(),
        dir: '',
        options: buildLinuxOptions(linux, isAndroidDriver),
      })
        .then((remote) => {
          if (!live) return
          const merged = [...localIssues]
          for (const iss of remote ?? []) {
            if (!merged.some((m) => m.field === iss.field && m.message === iss.message)) merged.push(iss)
          }
          setLinuxIssues(merged)
          setErr('')
        })
        .catch((e) => {
          if (live) {
            setLinuxIssues(localIssues)
            setErr(parseAppError(e).summary)
          }
        })
        .finally(() => { if (live) setLinuxChecking(false) })
    }, 180)
    return () => { live = false; clearTimeout(timer) }
  }, [isQemuBuiltinDriver, isAndroidDriver, driverID, step, linuxReviewed, linux, validationRefresh])

  // Look up published runtime releases when a selected non-macOS driver needs its runtime installed.
  useEffect(() => {
    if (!isCustomDriver || !driverRuntimeKind || driverRuntimeReady) {
      setDriverRemoteRuntime(null)
      return
    }
    let live = true
    api.ListRemoteRuntimesForKindChannel(driverRuntimeKind, true)
      .then((list) => { if (live) setDriverRemoteRuntime(list?.[0] ?? null) })
      .catch(() => { if (live) setDriverRemoteRuntime(null) })
    return () => { live = false }
  }, [isCustomDriver, driverRuntimeKind, driverRuntimeReady, runtimeTask?.status])

  const defaultGraphics = host.recommended_gpu ? 'reims-vgpu' : 'vmware-svga'
  const [opts, setOpts] = useState<CreateOpts>(draft?.opts ?? {
    name: 'macos-tahoe',
    dir: '',
    // Offline by default: one exact release that installs with no network
    // (roadmap M2.3; `reims-ctl create --help`, upstream 3731afd).
    source_mode: 'offline',
    macos: '',
    offline: true,
    installer: '',
    cpus: recommendedCPUs(host),
    memory: `${recommendedMemoryGB(host)}G`,
    disk_size: '128G',
    disk: '',
    disk_mode: 'copy',
    disk_controller: 'nvme',
    graphics: defaultGraphics,
    // Default to "auto" rather than a DriverStore FileRepository ICD path so
    // Windows GPU driver updates never break existing VM configs.
    gpu: 'auto',
    ...initialWizardResolution(host, fixedModeSupported, defaultGraphics),
    displays: 1,
    borderless: false,
    ...(captureSupported ? { capture: false } : {}),
    audio: true,
    network: false,
    ssh_port: 0,
    logs: true,
    guest_lang: defaultGuestLang(locale),
    start: true,
  })
  const [manualResolutionPicked, setManualResolutionPicked] = useState(() =>
    initialWizardManualResolution(draft),
  )
  const [networkTouched, setNetworkTouched] = useState(!!draft?.opts)
  const [dependencyBusy, setDependencyBusy] = useState(false)
  const [dependencyRefresh, setDependencyRefresh] = useState(0)
  const set = (patch: Partial<CreateOpts>) => setOpts((o) => ({ ...o, ...patch }))
  const networkMode = (opts.network_mode ?? (opts.network ? 'nat' : 'off')) as 'off' | 'nat' | 'bridge'
  const [networkAdapters, setNetworkAdapters] = useState<VMNetworkSettings['adapters'] | null>(null)
  const [networkError, setNetworkError] = useState<ParsedAppError | null>(null)
  const { plan: networkPlan, planning: networkPlanning, planError: networkPlanError } = useNetworkPlan(
    opts.name.trim(),
    networkMode,
    opts.uplink_guid ?? '',
    !isCustomDriver && !importMode && step >= 4 && networkMode === 'bridge',
    `${dependencyRefresh}:${locale}`,
  )
  const networkBlocked = networkMode === 'bridge' && (networkPlanning || !!networkPlanError || !networkPlan || !opts.uplink_guid)
  useEffect(() => {
    if (isCustomDriver || importMode || step !== 4 || networkMode !== 'bridge') return
    let active = true
    setNetworkError(null)
    api.ListNetworkAdapters().then((list) => {
      if (!active) return
      setNetworkAdapters(list ?? [])
      const connected = (list ?? []).filter((adapter) => adapter.status === 'Up')
      if (connected.length === 1) {
        setOpts((current) => current.uplink_guid ? current : { ...current, uplink_guid: connected[0].guid })
      }
    }).catch((error) => { if (active) setNetworkError(parseAppError(error)) })
    return () => { active = false }
  }, [isCustomDriver, importMode, step, networkMode, locale])
  const windowPresets = windowDisplayPresets(host, fixedModeSupported)
  const fullscreenPresets = fullscreenDisplayPresets(host)
  const activePresets: FullscreenDisplayPreset[] = opts.borderless ? fullscreenPresets : windowPresets
  const autoPreset = resolveAutoDisplayPreset(host, !!opts.borderless, fixedModeSupported)
  const effectiveOpts = useMemo(
    () => resolveEffectiveWizardOpts(opts, autoPreset),
    [opts, autoPreset.resolution],
  )
  const changeGraphics = (graphics: CreateOpts['graphics']) => {
    set(switchWizardGraphics({ graphics, manualResolutionPicked, autoPreset }))
  }
  const resArt = (r: string) => {
    const m = /^(\d+)\s*[x×]\s*(\d+)$/i.exec(r)
    return m ? <ScreenArt w={Number(m[1])} h={Number(m[2])} /> : <ScreenArt w={16} h={10} />
  }

  const buildPayload = (): CreateOpts => {
    const p: CreateOpts = { ...effectiveOpts, offline: effectiveOpts.source_mode === 'offline' }
    if (!captureSupported) {
      delete p.capture
    }
    if (p.source_mode === 'offline') {
      p.installer = ''
      p.disk = ''
    } else if (p.source_mode === 'apple') {
      p.installer = ''
      p.disk = ''
    } else if (p.source_mode === 'installer') {
      p.macos = ''
      p.disk = ''
    } else {
      p.macos = ''
      p.installer = ''
      p.disk_size = ''
    }
    return p
  }

  useEffect(() => {
    if (!isCustomDriver && step === REVIEW_STEP) setReviewed(true)
  }, [isCustomDriver, step])

  // Offline releases come from Apple's catalog (a few seconds); downloaded ones are marked.
  const [releases, setReleases] = useState<Release[] | null>(null)
  const [cached, setCached] = useState<CachedInstaller[]>([])
  const [releasesErr, setReleasesErr] = useState('')
  const readyCachedMac = useMemo(() => {
    const complete = cached.filter((c) => !c.partial && (c.kind === 'offline' || c.kind === 'online' || /\.(img|dmg)$/i.test(c.name)))
    return [...complete].sort((a, b) => {
      const ka = a.kind === 'offline' ? 0 : a.kind === 'online' ? 1 : 2
      const kb = b.kind === 'offline' ? 0 : b.kind === 'online' ? 1 : 2
      if (ka !== kb) return ka - kb
      return (b.version ?? b.name).localeCompare(a.version ?? a.name, undefined, { numeric: true })
    })
  }, [cached])

  // Always load local macOS installers when macOS driver is active so an already
  // downloaded install image is prioritized automatically.
  useEffect(() => {
    if (isCustomDriver) return
    let live = true
    api.ListInstallers()
      .then((l) => {
        if (!live) return
        const list = l ?? []
        setCached(list)
        if (!macSourceTouchedRef.current) {
          const complete = list
            .filter((c) => !c.partial && (c.kind === 'offline' || c.kind === 'online' || /\.(img|dmg)$/i.test(c.name)))
            .sort((a, b) => {
              const ka = a.kind === 'offline' ? 0 : a.kind === 'online' ? 1 : 2
              const kb = b.kind === 'offline' ? 0 : b.kind === 'online' ? 1 : 2
              if (ka !== kb) return ka - kb
              return (b.version ?? b.name).localeCompare(a.version ?? a.name, undefined, { numeric: true })
            })
          if (complete.length > 0) {
            const best = complete[0]
            const isOfflineImg = best.kind === 'offline'
            setOpts((cur) => {
              if (cur.installer) return cur
              return {
                ...cur,
                source_mode: 'installer',
                installer: best.path,
                macos: '',
                offline: false,
                ...(!networkTouched ? {
                  network: !isOfflineImg,
                  network_mode: isOfflineImg ? 'off' : 'nat',
                  ...(isOfflineImg ? { ssh_port: 0 } : {}),
                } : {}),
              }
            })
            macSourceTouchedRef.current = true
          }
        }
      })
      .catch(() => {})
    return () => { live = false }
  }, [isCustomDriver])

  useEffect(() => {
    if (isCustomDriver || opts.source_mode !== 'offline' || releases) return
    let live = true
    api.ListOfflineReleases()
      .then((list) => {
        if (!live) return
        setReleases(list ?? [])
        if (!opts.macos && list && list.length > 0) set({ macos: list[0].version })
      })
      .catch((e) => { if (live) setReleasesErr(String(e).replace(/^Error:\s*/, '')) })
    return () => { live = false }
  }, [isCustomDriver, opts.source_mode])
  const isCached = (v: string) => cached.some((c) => c.kind === 'offline' && !c.partial && c.version === v)
  const activeRelease = (v: string) => findActiveOfflineTask(tasks, v)
  const chosenRelease = releases?.find((r) => r.version === opts.macos)
  // reims-util pre-allocates the whole image as it starts (19.7 GB for an 18.4 GB release, measured).
  const needGB = chosenRelease && !isCached(chosenRelease.version) && !activeRelease(chosenRelease.version)
    ? Math.ceil((chosenRelease.size * 1.1) / 1e9)
    : 0

  useEffect(() => {
    if (!reviewed || issues.length === 0) return
    const onFocus = () => setValidationRefresh((n) => n + 1)
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [reviewed, issues.length])

  useEffect(() => {
    if (isCustomDriver || (!reviewed && step !== REVIEW_STEP)) return
    let live = true
    setChecking(true)
    const timer = setTimeout(() => {
      const payload = buildPayload()
      Promise.all([api.ValidateCreate(payload), api.PreviewCreate(payload)])
        .then(([iss, cmd]) => {
          if (!live) return
          setIssues(iss ?? [])
          setCmdPreview(cmd)
          setErr('')
        })
        .catch((e) => { if (live) setErr(parseAppError(e).summary) })
        .finally(() => { if (live) setChecking(false) })
    }, 200)
    return () => { live = false; clearTimeout(timer) }
  }, [isCustomDriver, step, reviewed, effectiveOpts, captureSupported, validationRefresh])

  const pickDir = async () => {
    const dir = await api.PickDirectory(tr('vmDir'))
    if (dir) set({ dir })
  }

  const pickFile = async (field: 'installer' | 'disk', pattern: string) => {
    const f = await api.PickFile(tr(field === 'installer' ? 'sourceInstaller' : 'sourceDisk'), pattern)
    if (f) set({ [field]: f })
  }

  const pickImportFolder = async () => {
    const dir = await api.PickDirectory(tr('importFolderPickTitle'))
    if (!dir) return
    setImportDir(dir)
    setImportInspecting(true)
    setErr('')
    try {
      const info = await api.InspectVMFolder(dir)
      setImportInfo(info)
      setImportName(info.available_name || info.suggested_name || '')
    } catch (e) {
      setImportInfo(null)
      setErr(parseAppError(e).summary)
    } finally {
      setImportInspecting(false)
    }
  }

  const existingLower = new Set(existingVMNames.map((n) => n.trim().toLowerCase()))
  const trimmedImportName = importName.trim()
  const importNameErr = !importInfo?.valid || importInfo.already_imported
    ? ''
    : !trimmedImportName || !VM_NAME_RE.test(trimmedImportName)
      ? tr('importNameInvalid')
      : existingLower.has(trimmedImportName.toLowerCase())
        ? tr('importNameExists', { name: trimmedImportName })
        : ''
  const canImport = importMode && !importInspecting && !importing && !!importInfo?.valid && !importInfo.already_imported && !importNameErr

  const handleImport = async () => {
    if (!canImport || !importDir) return
    setImporting(true)
    setErr('')
    try {
      const finalName = await api.ImportVMFolder(importDir, trimmedImportName)
      if (onImported) onImported(finalName, importStart)
      else onClose()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setImporting(false)
    }
  }

  const provisionSupported = !importMode && !isCustomDriver && (opts.source_mode === 'offline' || opts.source_mode === 'installer')
  const provisionActive = provisionSupported && provision.enabled
  const provisionErrors = provisionActive ? validateProvisionDraft(provision) : {}
  const provisionValid = !provisionActive || Object.keys(provisionErrors).length === 0

  const handleCreate = () => {
    if (!provisionValid) return
    const payload = buildPayload()
    const savedDraft: WizardDraft = {
      opts: effectiveOpts,
      step: REVIEW_STEP,
      manualResolution: manualResolutionPicked,
      provision: provisionActive ? { ...provision, password: '' } : undefined,
    }
    const provisionReq: ProvisionRequest | undefined = provisionActive
      ? {
          full_name: provision.fullName.trim(),
          account_name: provision.accountName.trim().toLowerCase(),
          password: provision.password,
          appearance: provision.appearance,
          sla_accepted: provision.slaAccepted,
          install_guest_tools: provision.installGuestTools,
        }
      : undefined
    onSubmit(payload, savedDraft, provisionReq)
  }
  const activeReviewed = isQemuBuiltinDriver ? linuxReviewed : reviewed
  const activeIssueSteps = new Set(
    activeReviewed
      ? (isQemuBuiltinDriver ? linuxIssues.map(stepOfLinuxIssue) : issues.map(stepOfIssue))
      : [],
  )

  const realGPUs = (host.gpus ?? []).filter((g) => g.kind !== 'virtual')
  const hasNvidiaGPU = realGPUs.some((g) => /nvidia/i.test(g.name) || g.vendor_id?.toLowerCase().replace(/^0x/, '') === '10de')
  const selectedGPU = findGPU(host, opts.gpu)
  const selectedGPUHint = gpuCompatHint(locale, selectedGPU)
  const threads = Math.max(host.logical_cpus || 0, 1)
  const cpuRec = recommendedCPUs(host)
  const memRec = recommendedMemoryGB(host)
  const memSafe = memorySafeLimitGB(host)
  const memMax = Math.max(Math.floor((host.total_ram_gb || 16) * 0.85), memRec, 4)
  const memGB = Math.round(parseMemoryGB(opts.memory) ?? memRec)
  const linuxMemGB = Math.round(parseMemoryGB(linux.memory) ?? defaultLinuxMemGB)
  const steps: I18nKey[] = ['step1', 'step2', 'step3', 'step4', 'step5']

  const pickLinuxFile = async (field: 'iso_path' | 'cloud_image' | 'disk_path', title: string, pattern: string) => {
    const f = await api.PickFile(title, pattern)
    if (f) setLin({ [field]: f } as Partial<LinuxWizardOpts>)
  }

  const driverRuntimeLabel = driverRuntimeKind === 'qemu-virtio'
    ? tr('runtimeKindVirtio')
    : driverRuntimeKind === 'reims-vgpu'
      ? tr('runtimeKindReims')
      : driverRuntimeKind

  const renderRuntimeMissingBanner = () => !driverRuntimeReady && (
    <div className="notice notice-info">
      <span className="notice-main">
        <CircleAlert size={15} className="notice-icon" aria-hidden="true" />
        <span className="notice-text">
          <span className="notice-title">{tr('runtimeKindMissingNotice', { kind: driverRuntimeLabel })}</span>
          {driverRemoteRuntime?.channel === 'alpha' && (
            <span className="notice-sub">{tr('runtimeKindAlphaHint')}</span>
          )}
        </span>
      </span>
      {onInstallRuntimeForKind && (
        <Button
          variant="primary"
          busy={driverRuntimeInstalling}
          disabled={driverRuntimeInstalling || !driverRemoteRuntime}
          onClick={() => onInstallRuntimeForKind(driverRuntimeKind, driverRemoteRuntime?.commit || 'latest')}
        >
          {tr(driverRemoteRuntime?.channel === 'alpha' ? 'runtimeKindEnableAlphaInstall' : 'runtimeKindInstallBtn')}
        </Button>
      )}
    </div>
  )

  const renderImportPanel = () => (
    <div className="stack-3">
      <SetGroup>
        <SetRow
          title={tr('importFolderTitle')}
          desc={importDir ? <span className="mono path-text" title={importDir}>{importDir}</span> : tr('importFolderEmpty')}
          control={
            <Button busy={importInspecting} onClick={() => void pickImportFolder()}>
              {tr('importFolderChoose')}
            </Button>
          }
        />
        {importInfo?.valid && !importInfo.already_imported && (
          <>
            <SetRow
              title={tr('vmName')}
              desc={importInfo.name_taken && trimmedImportName === importInfo.available_name
                ? tr('importNameConflict', { name: importInfo.suggested_name ?? '' })
                : undefined}
              error={importNameErr || undefined}
              control={
                <input
                  className="input name-input"
                  aria-label={tr('vmName')}
                  value={importName}
                  onChange={(e) => setImportName(e.target.value)}
                  spellCheck={false}
                />
              }
            />
            <SetRow
              title={tr('importStartAfter')}
              control={<Switch label={tr('importStartAfter')} checked={importStart} onChange={setImportStart} />}
            />
          </>
        )}
      </SetGroup>

      {importInspecting && <div className="review-status">{tr('importChecking')}</div>}

      {importInfo && !importInfo.valid && (
        <div className="notice notice-error import-notice-row">
          <span>{importInfo.error}</span>
          {importInfo.error_code === 'missing_vm_toml_has_disk' && importInfo.detected_disk_file && (
            <Button
              onClick={() => {
                setImportMode(false)
                setErr('')
                if (isQemuBuiltinDriver) {
                  setLin({
                    source_mode: 'disk',
                    disk_path: importInfo.detected_disk_file ?? '',
                    disk_mode: 'in-place',
                  })
                } else {
                  set({
                    source_mode: 'disk',
                    disk: importInfo.detected_disk_file,
                    disk_mode: 'in-place',
                    network: true,
                  })
                }
              }}
            >
              {tr('importSwitchToDisk')}
            </Button>
          )}
        </div>
      )}

      {importInfo?.valid && importInfo.already_imported && (
        <div className="notice notice-warn">
          <CircleAlert size={15} className="notice-icon" aria-hidden="true" />
          <span>{tr('importAlreadyRegistered', { name: importInfo.existing_name ?? '' })}</span>
        </div>
      )}

      {importInfo?.valid && !importInfo.already_imported && (() => {
        const importIsNonMac = !!importInfo.os_kind && importInfo.os_kind !== 'macos'
        return (
          <>
            {importInfo.has_legacy_sidecars && (
              <div className="notice notice-info">
                <CircleCheck size={15} className="notice-icon" aria-hidden="true" />
                <span>{tr('importLegacyNote')}</span>
              </div>
            )}
            <section className="review-group" aria-label={tr('importDetectedConfig')}>
              <header className="review-head">
                <span className="review-title">{tr('importDetectedConfig')}</span>
              </header>
              <dl className="review-rows">
                {importIsNonMac ? (
                  <>
                    <dt>{tr('importOSType')}</dt>
                    <dd>{importInfo.os_kind === 'linux' ? 'Linux' : importInfo.os_kind === 'android' ? 'Android' : importInfo.os_kind}</dd>
                  </>
                ) : importInfo.macos_release && (
                  <>
                    <dt>{tr('macosVersion')}</dt>
                    <dd>macOS {importInfo.macos_release}</dd>
                  </>
                )}
                {(importInfo.cpus ?? 0) > 0 && (
                  <>
                    <dt>{tr('factCPU')}</dt>
                    <dd>{tr('cores', { n: importInfo.cpus ?? 0 })}</dd>
                  </>
                )}
                {importInfo.memory && (
                  <>
                    <dt>{tr('factMemory')}</dt>
                    <dd>{formatMemory(importInfo.memory, locale)}</dd>
                  </>
                )}
                {importInfo.disk && (
                  <>
                    <dt>{tr('step3')}</dt>
                    <dd>
                      {importInfo.disk}
                      {importInfo.disk_virtual_bytes
                        ? ` · ${formatDiskUsage(importInfo.disk_actual_bytes ?? 0, importInfo.disk_virtual_bytes, locale)}`
                        : ''}
                      {importInfo.disk_controller ? ` · ${controllerLabel(importInfo.disk_controller)}` : ''}
                    </dd>
                  </>
                )}
                <dt>{tr('factGraphics')}</dt>
                <dd>
                  {importIsNonMac
                    ? `VirtIO-GPU (${importInfo.graphics || 'venus'})${importInfo.resolution ? ` · ${importInfo.resolution.replace(/x/i, ' × ')}` : ''}`
                    : importInfo.graphics === 'vmware-svga'
                      ? `${tr('softwareGraphics')} · vmware-svga`
                      : `reims-vgpu${importInfo.resolution ? ` · ${importInfo.resolution.replace(/x/i, ' × ')}` : ''}`}
                </dd>
                {!importIsNonMac && (
                  <>
                    <dt>OpenCore</dt>
                    <dd>{tr(importInfo.has_opencore ? 'importOpenCoreReady' : 'importOpenCoreMissing')}</dd>
                  </>
                )}
                <dt>{tr('fieldNetwork')}</dt>
                <dd>
                  {importInfo.network
                    ? (importInfo.ssh_port ? `${tr('summaryOn')} · SSH ${importInfo.ssh_port}` : tr('summaryOn'))
                    : tr('off')}
                </dd>
              </dl>
            </section>
          </>
        )
      })()}
    </div>
  )

  return (
    <Modal className="wizard-dialog" title={tr('wizardTitle')} closeLabel={tr('close')} onClose={onClose}>
      {!importMode && !isGenericSchemaDriver && (
        <nav className="wizard-steps" aria-label={tr('wizardTitle')}>
          {steps.map((key, idx) => {
            const n = idx + 1
            const bad = activeIssueSteps.has(n) && n !== REVIEW_STEP
            const done = !bad && (step > n || (activeReviewed && n < REVIEW_STEP))
            return (
              <button
                key={key}
                type="button"
                className={`wizard-step${done ? ' done' : ''}${bad ? ' has-issue' : ''}`}
                aria-current={step === n ? 'step' : undefined}
                onClick={() => setStep(n)}
              >
                {bad ? <CircleAlert size={12} /> : done && <Check size={12} />}
                {tr(key)}
              </button>
            )
          })}
        </nav>
      )}

      <div className="dialog-body">
        {err && <div className="notice notice-error">{err}</div>}

        <div key={`${driverID}-${step}`} className="step-anim">
        {step === 1 && (
          <>
            {drivers.length > 1 && (
              <SetGroup title={tr('wizardDriverGroup')}>
                <SetRow
                  title={tr('wizardDriverType')}
                  control={
                    <PopupSelect
                      label={tr('wizardDriverType')}
                      value={driverID}
                      options={drivers.map((d) => ({
                        value: d.id,
                        label: locText(d.name, locale, d.id),
                      }))}
                      onChange={(id) => {
                        setDriverID(id)
                        setStep(1)
                        setImportMode(false)
                        setErr('')
                        setLinuxReviewed(false)
                        setLinuxIssues([])
                        if (id === BUILTIN_ANDROID_DRIVER || id === BUILTIN_LINUX_DRIVER) {
                          linuxFileTouchedRef.current = false
                        }
                        if (id === BUILTIN_ANDROID_DRIVER) {
                          setLin({
                            source_mode: 'iso',
                            iso_path: '',
                            cloud_image: '',
                            disk_path: '',
                            cpus: Math.min(4, Math.max(host.logical_cpus || 4, 1)),
                            memory: '4G',
                            disk_size: '32G',
                            graphics: hasRealHostGPU ? 'virgl' : 'safe2d',
                            resolution: '',
                            ssh_port: 0,
                            adb_port: 5555,
                            cloud_init_enabled: false,
                            name: suggestUniqueVMName('android-vm', existingVMNames),
                          })
                          void api.SuggestADBPort('').then((p) => {
                            if (p > 0) setLin({ adb_port: p })
                          }).catch(() => {})
                        } else if (id === BUILTIN_LINUX_DRIVER) {
                          setLin({
                            source_mode: 'iso',
                            iso_path: '',
                            cloud_image: '',
                            disk_path: '',
                            cpus: defaultLinuxCPUs,
                            memory: `${defaultLinuxMemGB}G`,
                            disk_size: '40G',
                            graphics: defaultLinuxGfx,
                            resolution: '',
                            ssh_port: 2222,
                            adb_port: 0,
                            cloud_init_enabled: false,
                            name: suggestUniqueVMName('linux-vm', existingVMNames),
                          })
                          void api.SuggestSSHPort('').then((p) => {
                            if (p > 0) setLin({ ssh_port: p })
                          }).catch(() => {})
                        }
                      }}
                    />
                  }
                />
              </SetGroup>
            )}
            {isGenericSchemaDriver ? (
              <div className="stack-3">
                {renderRuntimeMissingBanner()}
                <SetGroup title={tr('wizardBasics')}>
                  <SetRow
                    title={tr('vmName')}
                    control={<input className="input name-input" value={opts.name} onChange={(e) => set({ name: e.target.value })} spellCheck={false} />}
                  />
                  <SetRow
                    title={tr('startAfterCreate')}
                    control={<Switch label={tr('startAfterCreate')} checked={driverStartAfter} onChange={setDriverStartAfter} />}
                  />
                </SetGroup>
                {activeDriver?.create_schema && (
                  <Suspense fallback={null}>
                    <SchemaForm
                      locale={locale}
                      schema={activeDriver.create_schema}
                      values={driverOpts}
                      onChange={setDriverOpts}
                      onPickFile={async (key, title) => {
                        const pattern = key === 'iso_path' ? '*.iso' : '*.qcow2;*.img;*.raw'
                        const p = await api.PickFile(title, pattern)
                        return p || null
                      }}
                    />
                  </Suspense>
                )}
              </div>
            ) : isQemuBuiltinDriver ? (
              <div className="stack-3">
                {renderRuntimeMissingBanner()}
                <div className="source-cards" role="radiogroup" aria-label={tr('step1')}>
                  {(isAndroidDriver ? ANDROID_SOURCES : LINUX_SOURCES).map((s) => {
                    const Icon = s.icon
                    const on = !importMode && linux.source_mode === s.mode
                    return (
                      <label key={s.mode} className="source-card" data-selected={on || undefined}>
                        <input
                          type="radio"
                          name="linux-source"
                          checked={on}
                          onChange={() => {
                            setImportMode(false)
                            setErr('')
                            setLin({
                              source_mode: s.mode,
                              cloud_init_enabled: !isAndroidDriver && s.mode === 'cloud',
                            })
                          }}
                        />
                        <span className={`source-icon source-icon-${s.iconTone}`} aria-hidden="true"><Icon size={20} /></span>
                        <span className="source-title">
                          {tr(s.title)}
                          {s.mode === 'iso' && <span className="badge badge-accent">{tr('recommendedBadge')}</span>}
                        </span>
                        <span className="source-sub">{tr(s.sub)}</span>
                      </label>
                    )
                  })}
                  <label className="source-card source-card-wide" data-selected={importMode || undefined}>
                    <input
                      type="radio"
                      name="linux-source"
                      checked={importMode}
                      onChange={() => { setImportMode(true); setErr('') }}
                    />
                    <span className="source-icon source-icon-import" aria-hidden="true"><FolderInput size={20} /></span>
                    <span className="source-title">{tr('srcImportTitle')}</span>
                    <span className="source-sub">{tr('srcImportSub')}</span>
                  </label>
                </div>
                {importMode ? renderImportPanel() : (
                <SetGroup>
                  {linux.source_mode === 'iso' && (
                    <>
                      <SetRow
                        title={tr(isAndroidDriver ? 'androidSrcIsoTitle' : 'linuxSrcIsoTitle')}
                        desc={linux.iso_path ? <span className="mono path-text" title={linux.iso_path}>{linux.iso_path}</span> : tr('wizNoFile')}
                        control={
                          <Button onClick={() => void pickLinuxFile('iso_path', tr(isAndroidDriver ? 'androidSrcIsoTitle' : 'linuxSrcIsoTitle'), '*.iso')}>
                            {tr('wizChooseFile')}
                          </Button>
                        }
                      />
                      {cachedMarketISOs.length > 0 && (
                        <SetRow
                          title={tr('imgMarketPickCached')}
                          desc={tr('imgMarketTitle')}
                          control={
                            <PopupSelect
                              id="linux-cached-iso"
                              label={tr('imgMarketPickCached')}
                              value={cachedMarketISOs.some((c) => c.path === linux.iso_path) ? linux.iso_path : ''}
                              placeholder={tr('imgMarketPickCached')}
                              onChange={(val) => {
                                if (val) setLin({ iso_path: val })
                              }}
                              options={cachedMarketISOs.map((c) => ({
                                value: c.path,
                                label: c.title,
                                detail: c.rel_path,
                              }))}
                            />
                          }
                        />
                      )}
                    </>
                  )}
                  {!isAndroidDriver && linux.source_mode === 'cloud' && (
                    <SetRow
                      title={tr('linuxSrcCloudTitle')}
                      desc={linux.cloud_image ? <span className="mono path-text" title={linux.cloud_image}>{linux.cloud_image}</span> : tr('wizNoFile')}
                      control={
                        <Button onClick={() => void pickLinuxFile('cloud_image', tr('linuxSrcCloudTitle'), '*.qcow2;*.img;*.raw')}>
                          {tr('wizChooseFile')}
                        </Button>
                      }
                    />
                  )}
                  {linux.source_mode === 'disk' && (
                    <SetRow
                      title={tr('linuxSrcDiskTitle')}
                      desc={linux.disk_path ? <span className="mono path-text" title={linux.disk_path}>{linux.disk_path}</span> : tr('wizNoFile')}
                      control={
                        <Button onClick={() => void pickLinuxFile('disk_path', tr('linuxSrcDiskTitle'), '*.qcow2;*.img;*.vmdk;*.raw')}>
                          {tr('wizChooseFile')}
                        </Button>
                      }
                    />
                  )}
                  <SetRow
                    title={tr('linuxFirmwareTitle')}
                    desc={tr(isAndroidDriver ? 'androidFirmwareHint' : 'linuxFirmwareHint')}
                    control={
                      <PopupSelect
                        id="linux-firmware"
                        label={tr('linuxFirmwareTitle')}
                        value={linux.firmware}
                        onChange={(fw) => setLin({ firmware: fw as 'uefi' | 'bios' })}
                        options={[
                          { value: 'uefi', label: tr('linuxFirmwareUefi') },
                          { value: 'bios', label: tr('linuxFirmwareBios') },
                        ]}
                      />
                    }
                  />
                </SetGroup>
                )}
              </div>
            ) : (
            <>
            <div className="source-cards" role="radiogroup" aria-label={tr('step1')}>
              {SOURCES.map((s) => {
                const Icon = s.icon
                const on = !importMode && opts.source_mode === s.mode
                return (
                  <label key={s.mode} className="source-card" data-selected={on || undefined}>
                    <input
                      type="radio"
                      name="source"
                      checked={on}
                      onChange={() => {
                        macSourceTouchedRef.current = true
                        setImportMode(false)
                        setErr('')
                        const defaultCachedMac = s.mode === 'installer' && !opts.installer && readyCachedMac.length > 0 ? readyCachedMac[0] : null
                        const wantsNetOff = s.mode === 'offline' || (defaultCachedMac?.kind === 'offline')
                        set({
                          source_mode: s.mode,
                          ...(!networkTouched ? {
                            network: !wantsNetOff,
                            network_mode: wantsNetOff ? 'off' : 'nat',
                            ...(wantsNetOff ? { ssh_port: 0 } : {}),
                          } : {}),
                          ...(defaultCachedMac ? { installer: defaultCachedMac.path } : {}),
                          ...(s.mode === 'apple' ? { macos: 'tahoe' } : {}),
                          ...(s.mode === 'offline' ? { macos: releases?.[0]?.version ?? '' } : {}),
                        })
                      }}
                    />
                    <span className={`source-icon source-icon-${s.mode}`} aria-hidden="true"><Icon size={20} /></span>
                    <span className="source-title">
                      {tr(s.title)}
                      {s.mode === 'installer' && readyCachedMac.length > 0 && (
                        <span className="badge badge-ok">{tr('installersDownloaded')}</span>
                      )}
                      {s.mode === 'offline' && readyCachedMac.length === 0 && (
                        <span className="badge badge-accent">{tr('recommendedBadge')}</span>
                      )}
                    </span>
                    <span className="source-sub">{tr(s.sub)}</span>
                  </label>
                )
              })}
              <label className="source-card source-card-wide" data-selected={importMode || undefined}>
                <input
                  type="radio"
                  name="source"
                  checked={importMode}
                  onChange={() => { setImportMode(true); setErr('') }}
                />
                <span className="source-icon source-icon-import" aria-hidden="true"><FolderInput size={20} /></span>
                <span className="source-title">{tr('srcImportTitle')}</span>
                <span className="source-sub">{tr('srcImportSub')}</span>
              </label>
            </div>

            {importMode ? renderImportPanel() : (
            <SetGroup>
              {opts.source_mode === 'apple' && (
                <SetRow
                  title={tr('macosVersion')}
                  control={<PopupSelect id="vm-macos" label={tr('macosVersion')} value={opts.macos} onChange={(macos) => set({ macos })} options={[{ value: 'tahoe', label: 'macOS Tahoe' }]} />}
                />
              )}
              {opts.source_mode === 'offline' && (
                <SetRow
                  title={tr('macosVersion')}
                  desc={releasesErr
                    ? <span className="warn-text">{tr('offlineListFailedDetail', { err: releasesErr })}</span>
                    : needGB > 0 && host.free_disk_gb > 0 && host.free_disk_gb < needGB + 10
                      ? <span className="warn-text">{tr('offlineSpaceWarn', { free: host.free_disk_gb.toFixed(0), need: needGB })}</span>
                      : tr('offlineHint')}
                  control={!releases
                    ? <span className="muted">{releasesErr ? '—' : tr('offlineLoading')}</span>
                    : (
                      <PopupSelect
                        id="vm-release"
                        label={tr('macosVersion')}
                        value={opts.macos}
                        onChange={(macos) => set({ macos })}
                        options={releases.map((r) => {
                          const active = activeRelease(r.version)
                          const statusTag = isCached(r.version)
                            ? tr('offlineCached')
                            : active
                              ? tr(taskInstallerPhase(active.primary) === 'queued' ? 'offlineQueued' : 'offlineDownloading')
                              : ''
                          return {
                            value: r.version,
                            label: `macOS ${r.version}`,
                            detail: `${(r.size / 1e9).toFixed(1)} GB${statusTag ? ` · ${statusTag}` : ''}`,
                          }
                        })}
                      />
                    )}
                />
              )}
              {(opts.source_mode === 'installer' || opts.source_mode === 'disk') && (() => {
                const isInstaller = opts.source_mode === 'installer'
                const file = (isInstaller ? opts.installer : opts.disk) ?? ''
                return (
                  <>
                    <SetRow
                      title={tr(isInstaller ? 'srcInstallerTitle' : 'srcDiskTitle')}
                      desc={file ? <span className="mono path-text" title={file}>{file}</span> : tr('wizNoFile')}
                      control={
                        <Button onClick={() => (isInstaller
                          ? pickFile('installer', '*.img;*.dmg')
                          : pickFile('disk', '*.qcow2;*.img;*.vmdk;*.raw'))}
                        >
                          {tr('wizChooseFile')}
                        </Button>
                      }
                    />
                    {isInstaller && readyCachedMac.length > 0 && (
                      <SetRow
                        title={tr('imgMarketPickCachedMac')}
                        desc={tr('imgMarketTitle')}
                        control={
                          <PopupSelect
                            id="macos-cached-installer"
                            label={tr('imgMarketPickCachedMac')}
                            value={readyCachedMac.some((c) => c.path === opts.installer) ? (opts.installer ?? '') : ''}
                            placeholder={tr('imgMarketPickCachedMac')}
                            onChange={(val) => {
                              const picked = readyCachedMac.find((c) => c.path === val)
                              if (!picked) return
                              macSourceTouchedRef.current = true
                              const isOfflineImg = picked.kind === 'offline'
                              set({
                                installer: picked.path,
                                ...(!networkTouched ? {
                                  network: !isOfflineImg,
                                  network_mode: isOfflineImg ? 'off' : 'nat',
                                  ...(isOfflineImg ? { ssh_port: 0 } : {}),
                                } : {}),
                              })
                            }}
                            options={readyCachedMac.map((c) => ({
                              value: c.path,
                              label: `${c.title || c.name}${c.version ? ` ${c.version}` : ''}`,
                              detail: `${(c.bytes / 1e9).toFixed(1)} GB${c.build ? ` · ${c.build}` : ''}`,
                            }))}
                          />
                        }
                      />
                    )}
                  </>
                )
              })()}
              <SetRow
                title={tr('guestLangShort')}
                desc={tr('guestLangHint')}
                control={
                  <PopupSelect
                    id="vm-guest-lang"
                    label={tr('guestLangShort')}
                    value={opts.guest_lang || defaultGuestLang(locale)}
                    onChange={(guest_lang) => set({ guest_lang })}
                    options={guestLangOptions(locale)}
                  />
                }
              />
            </SetGroup>
            )}
            </>
            )}
          </>
        )}

        {step === 2 && (isQemuBuiltinDriver ? (
          <SetGroup>
            <SetRow
              title={tr('vcpus')}
              desc={linux.cpus > threads - 2 && threads > 2
                ? <span className="warn-text">{tr('cpuOverHint')}</span>
                : tr('cpuRecHint', { rec: cpuRec, n: threads })}
              block={
                <RangeField
                  label={tr('vcpus')}
                  value={linux.cpus}
                  min={1}
                  max={threads}
                  unit={tr('coresUnit')}
                  onChange={(cpus) => setLin({ cpus })}
                  recommend={[Math.min(4, cpuRec), cpuRec]}
                  warnFrom={threads > 2 ? threads - 1 : undefined}
                  marks={[1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64].concat(threads).map((n) => ({ value: n, label: String(n) }))}
                />
              }
            />
            <SetRow
              title={tr('guestMemory')}
              desc={linuxMemGB > memSafe
                ? <span className="warn-text">{tr('memOverHint')}</span>
                : host.commit_avail_gb > 0
                  ? tr('memCommitHint', { avail: host.commit_avail_gb.toFixed(1), rec: memRec })
                  : tr('memRecHint', { rec: memRec, n: host.total_ram_gb.toFixed(0) })}
              block={
                <RangeField
                  label={tr('guestMemory')}
                  value={linuxMemGB}
                  min={2}
                  max={memMax}
                  unit="GB"
                  onChange={(gb) => setLin({ memory: `${gb}G` })}
                  recommend={[Math.min(4, memRec), memRec]}
                  warnFrom={memSafe + 1}
                  marks={MEMORY_MARKS.concat(memMax).map((n) => ({ value: n, label: String(n) }))}
                />
              }
            />
          </SetGroup>
        ) : (
          <SetGroup>
            <SetRow
              title={tr('vcpus')}
              desc={(opts.cpus ?? 0) > threads - 2 && threads > 2
                ? <span className="warn-text">{tr('cpuOverHint')}</span>
                : tr('cpuRecHint', { rec: cpuRec, n: threads })}
              block={
                <RangeField
                  label={tr('vcpus')}
                  value={opts.cpus ?? cpuRec}
                  min={1}
                  max={threads}
                  unit={tr('coresUnit')}
                  onChange={(cpus) => set({ cpus })}
                  recommend={[Math.min(4, cpuRec), cpuRec]}
                  warnFrom={threads > 2 ? threads - 1 : undefined}
                  marks={[1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64].concat(threads).map((n) => ({ value: n, label: String(n) }))}
                />
              }
            />
            <SetRow
              title={tr('guestMemory')}
              desc={memGB > memSafe
                ? <span className="warn-text">{tr('memOverHint')}</span>
                : host.commit_avail_gb > 0
                  ? tr('memCommitHint', { avail: host.commit_avail_gb.toFixed(1), rec: memRec })
                  : tr('memRecHint', { rec: memRec, n: host.total_ram_gb.toFixed(0) })}
              block={
                <RangeField
                  label={tr('guestMemory')}
                  value={memGB}
                  min={2}
                  max={memMax}
                  unit="GB"
                  onChange={(gb) => set({ memory: `${gb}G` })}
                  recommend={[Math.min(4, memRec), memRec]}
                  warnFrom={memSafe + 1}
                  marks={MEMORY_MARKS.concat(memMax).map((n) => ({ value: n, label: String(n) }))}
                />
              }
            />
          </SetGroup>
        ))}

        {step === 3 && (isQemuBuiltinDriver ? (
          <SetGroup>
            {linux.source_mode !== 'disk' ? (
              <SetRow
                title={tr('diskSize')}
                desc={tr('diskSizeHint')}
                control={
                  <Segmented
                    label={tr('diskSize')}
                    value={linux.disk_size}
                    onChange={(disk_size) => setLin({ disk_size })}
                    options={Array.from(new Set([...(isAndroidDriver ? ['16G', '32G', '64G', '128G'] : ['20G', '40G', '64G', '128G', '256G']), linux.disk_size])).map((v) => ({ value: v, label: formatMemory(v) }))}
                  />
                }
              />
            ) : (
              <SetRow
                title={tr('diskMode')}
                control={
                  <Segmented
                    label={tr('diskMode')}
                    value={linux.disk_mode}
                    onChange={(disk_mode) => setLin({ disk_mode })}
                    options={[
                      { value: 'copy' as const, label: tr('diskModeCopy') },
                      { value: 'in-place' as const, label: tr('diskModeInPlace') },
                    ]}
                  />
                }
              />
            )}
            <SetRow
              title={tr('diskController')}
              desc={tr('linuxStorageVirtioDesc')}
              control={<span className="muted">VirtIO-BLK · qcow2</span>}
            />
            <SetRow
              title={tr('diskCacheTitle')}
              desc={tr(
                linux.disk_cache === 'writeback'
                  ? 'diskCacheDescWriteback'
                  : linux.disk_cache === 'none'
                    ? 'diskCacheDescNone'
                    : linux.disk_cache === 'unsafe'
                      ? 'diskCacheDescUnsafe'
                      : 'diskCacheDescDefault',
              )}
              control={
                <Segmented<DiskCache>
                  label={tr('diskCacheTitle')}
                  value={linux.disk_cache}
                  onChange={(disk_cache) => setLin({ disk_cache })}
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
        ) : (
          <SetGroup>
            {opts.source_mode !== 'disk' ? (
              <SetRow
                title={tr('diskSize')}
                desc={tr('diskSizeHint')}
                control={
                  <Segmented
                    label={tr('diskSize')}
                    value={opts.disk_size}
                    onChange={(disk_size) => set({ disk_size })}
                    options={Array.from(new Set(['64G', '128G', '256G', '512G', opts.disk_size ?? '128G'])).map((v) => ({ value: v, label: formatMemory(v) }))}
                  />
                }
              />
            ) : (
              <SetRow
                title={tr('diskMode')}
                control={
                  <Segmented
                    label={tr('diskMode')}
                    value={opts.disk_mode}
                    onChange={(disk_mode) => set({ disk_mode })}
                    options={[
                      { value: 'copy' as const, label: tr('diskModeCopy') },
                      { value: 'in-place' as const, label: tr('diskModeInPlace') },
                    ]}
                  />
                }
              />
            )}
            <SetRow
              title={tr('diskController')}
              desc={tr('diskControllerNvmeHint')}
              control={
                <Segmented
                  label={tr('diskController')}
                  value={opts.disk_controller ?? 'nvme'}
                  onChange={(disk_controller) => set({ disk_controller })}
                  options={[
                    { value: 'nvme' as const, label: 'NVMe' },
                    { value: 'ahci' as const, label: 'SATA' },
                    ...(opts.source_mode === 'disk' ? [{ value: 'virtio' as const, label: 'VirtIO' }] : []),
                  ]}
                />
              }
            />
          </SetGroup>
        ))}

        {step === 4 && (isQemuBuiltinDriver ? (
          <>
            <SetGroup title={tr('groupGraphics')}>
              <SetRow
                title={tr('graphicsBackend')}
                desc={tr(
                  isAndroidDriver
                    ? (linux.graphics === 'virgl'
                      ? 'androidGfxVirglRecDesc'
                      : linux.graphics === 'venus'
                        ? 'androidGfxVenusExpDesc'
                        : 'linuxGfxSafe2dDesc')
                    : (linux.graphics === 'venus'
                      ? 'linuxGfxVenusDesc'
                      : linux.graphics === 'virgl'
                        ? 'linuxGfxVirglDesc'
                        : 'linuxGfxSafe2dDesc'),
                )}
                control={
                  <Segmented<'venus' | 'virgl' | 'safe2d'>
                    label={tr('graphicsBackend')}
                    value={linux.graphics}
                    onChange={(graphics) => setLin({ graphics })}
                    options={isAndroidDriver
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
                disabled={linux.graphics !== 'venus'}
                reason={tr('linuxHostmemVenusOnly')}
                desc={tr('linuxHostmemHint')}
                control={
                  <Segmented<'2G' | '4G' | '8G'>
                    label={tr('linuxHostmemTitle')}
                    value={linux.hostmem}
                    onChange={(hostmem) => setLin({ hostmem })}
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
                control={<Switch label={tr('fullscreenLaunch')} checked={linux.borderless} onChange={(borderless) => setLin({ borderless })} />}
              />
              <SetRow
                title={tr('resolution')}
                desc={[hostDisplayDesc(host, tr), tr(isAndroidDriver ? 'androidResHint' : 'linuxResHint')].filter(Boolean).join(' · ')}
                block={(() => {
                  const primaryDisp = host.primary_display ?? (host.displays ?? []).find((d) => d.primary) ?? (host.displays ?? [])[0]
                  const nativeRes = primaryDisp && primaryDisp.width > 0 && primaryDisp.height > 0 ? `${primaryDisp.width}x${primaryDisp.height}` : ''
                  const qemuAutoRes = resolveQemuAutoResolution(host, linux.borderless)
                  const presetCards = isAndroidDriver
                    ? ANDROID_RES_PRESETS.map((p) => ({
                        value: p.value,
                        title: p.value.replace('x', ' × '),
                        sub: tr(p.sub),
                        art: resArt(p.value),
                        badges: nativeRes !== '' && normalizeResolution(p.value) === normalizeResolution(nativeRes)
                          ? [tr('resNativeBadge')]
                          : undefined,
                      }))
                    : (() => {
                        const list: string[] = [...LINUX_RES_PRESETS]
                        if (nativeRes && !list.some((r) => normalizeResolution(r) === normalizeResolution(nativeRes))) {
                          list.push(nativeRes)
                        }
                        return list.map((r) => ({
                          value: r,
                          title: r.replace('x', ' × '),
                          art: resArt(r),
                          badges: nativeRes !== '' && normalizeResolution(r) === normalizeResolution(nativeRes)
                            ? [tr('resNativeBadge')]
                            : undefined,
                        }))
                      })()
                  return (
                    <OptionCards
                      label={tr('resolution')}
                      value={linux.resolution}
                      onChange={(resolution) => setLin({ resolution })}
                      options={[
                        {
                          value: '',
                          title: tr('resAuto'),
                          sub: tr('resAutoSub', { res: qemuAutoRes.replace('x', ' × ') }),
                          art: resArt(qemuAutoRes),
                          badges: [tr('recommendedBadge')],
                        },
                        ...presetCards,
                      ]}
                    />
                  )
                })()}
              />
              <SetRow
                title={tr('displays')}
                desc={tr('linuxDisplaysHint')}
                control={
                  <Segmented<number>
                    label={tr('displays')}
                    value={linux.displays}
                    onChange={(displays) => setLin({ displays })}
                    options={[1, 2, 3, 4].map((d) => ({ value: d, label: String(d) }))}
                  />
                }
              />
            </SetGroup>

            <SetGroup title={tr('wizOptions')}>
              <SetRow
                title={tr('networkTitle')}
                desc={tr('linuxNetworkHint')}
                control={
                  <Segmented<'off' | 'nat'>
                    label={tr('networkTitle')}
                    value={linux.network ? 'nat' : 'off'}
                    onChange={(mode) => setLin({
                      network: mode === 'nat',
                      ssh_port: !isAndroidDriver && mode === 'nat' ? linux.ssh_port : 0,
                      adb_port: isAndroidDriver && mode === 'nat' ? linux.adb_port : 0,
                    })}
                    options={[
                      { value: 'off', label: tr('off') },
                      { value: 'nat', label: tr('networkNAT') },
                    ]}
                  />
                }
              />
              {isAndroidDriver ? (
                <SetRow
                  title={tr('androidAdbForward')}
                  desc={linux.network && linux.adb_port > 0 ? <code className="inline-code">{adbCommand(linux.adb_port)}</code> : tr('androidAdbOffDesc')}
                  disabled={!linux.network}
                  reason={tr('sshNeedsNetwork')}
                  control={
                    <div className="hstack">
                      {linux.network && linux.adb_port > 0 && (
                        <NumberField live label={tr('androidAdbPort')} value={linux.adb_port} min={1024} max={65535} onChange={(adb_port) => setLin({ adb_port })} />
                      )}
                      <Switch
                        label={tr('androidAdbForward')}
                        checked={linux.network && linux.adb_port > 0}
                        onChange={(on) => {
                          if (!on) { setLin({ adb_port: 0 }); return }
                          setLin({ adb_port: 5555 })
                          void api.SuggestADBPort('').then((p) => {
                            if (p > 0) setLin({ adb_port: p })
                          }).catch(() => {})
                        }}
                      />
                    </div>
                  }
                />
              ) : (
                <SetRow
                  title={tr('sshForward')}
                  desc={linux.network && linux.ssh_port > 0 ? <code className="inline-code">{sshCommand(linux.ssh_port)}</code> : tr('sshOffDesc')}
                  disabled={!linux.network}
                  reason={tr('sshNeedsNetwork')}
                  control={
                    <div className="hstack">
                      {linux.network && linux.ssh_port > 0 && (
                        <NumberField live label={tr('sshPort')} value={linux.ssh_port} min={1024} max={65535} onChange={(ssh_port) => setLin({ ssh_port })} />
                      )}
                      <Switch
                        label={tr('sshForward')}
                        checked={linux.network && linux.ssh_port > 0}
                        onChange={(on) => {
                          if (!on) { setLin({ ssh_port: 0 }); return }
                          setLin({ ssh_port: 2222 })
                          void api.SuggestSSHPort('').then((p) => {
                            if (p > 0) setLin({ ssh_port: p })
                          }).catch(() => {})
                        }}
                      />
                    </div>
                  }
                />
              )}
              <SetRow
                title={tr('enableAudio')}
                desc={tr('linuxAudioHint')}
                control={<Switch label={tr('enableAudio')} checked={linux.audio} onChange={(audio) => setLin({ audio })} />}
              />
              <SetRow
                title={tr('linuxClipboardTitle')}
                desc={tr('linuxClipboardHint')}
                control={<Switch label={tr('linuxClipboardTitle')} checked={linux.clipboard} onChange={(clipboard) => setLin({ clipboard })} />}
              />
            </SetGroup>
          </>
        ) : (
          <>
            <SetGroup title={tr('groupGraphics')}>
              <SetRow
                title={tr('graphicsBackend')}
                desc={opts.graphics === 'vmware-svga' ? tr('graphicsSvgaDesc') : tr('graphicsReimsDesc')}
                control={
                  <Segmented
                    label={tr('graphicsBackend')}
                    value={opts.graphics}
                    onChange={changeGraphics}
                    options={[
                      { value: 'reims-vgpu' as const, label: tr('graphicsReimsShort') },
                      { value: 'vmware-svga' as const, label: tr('graphicsSvgaShort') },
                    ]}
                  />
                }
              />
              <SetRow
                title={tr('gpuSelect')}
                disabled={opts.graphics !== 'reims-vgpu'}
                reason={tr('gpuSvgaReason')}
                desc={
                  realGPUs.length === 0 ? (
                    <span className="warn-text">{tr('gpuUnavailableHint')}</span>
                  ) : selectedGPUHint ? (
                    <span className="warn-text">
                      {selectedGPUHint}{' '}
                      <button
                        type="button"
                        className="link-btn"
                        onClick={() => changeGraphics('vmware-svga')}
                      >
                        {tr('gpuSwitchSvga')}
                      </button>
                    </span>
                  ) : undefined
                }
                control={
                  <PopupSelect
                    id="vm-gpu"
                    label={tr('gpuSelect')}
                    value={opts.gpu}
                    onChange={(gpu) => set({ gpu })}
                    options={[
                      { value: 'auto', label: tr('gpuAutoTitle'), detail: host.recommended_gpu ? shortGPUName(host.recommended_gpu.name) : undefined },
                      ...realGPUs.map((g) => ({
                        value: gpuOptionValue(g, realGPUs),
                        label: shortGPUName(g.name),
                        detail:
                          g.compat === 'unsupported'
                            ? tr('gpuCompatUnsupported')
                            : g.compat === 'warn'
                              ? tr('gpuCompatWarn')
                              : g.vulkan_version
                                ? `Vulkan ${g.vulkan_version}`
                                : undefined,
                      })),
                    ]}
                  />
                }
              />
              <SetRow
                title={tr('resolution')}
                disabled={opts.graphics !== 'reims-vgpu'}
                reason={tr('gpuSvgaReason')}
                desc={[hostDisplayDesc(host, tr), !opts.borderless ? hostDisplayAdvice(host, tr, windowPresets) : undefined].filter(Boolean).join(' · ') || undefined}
                block={
                  <div className="stack-2">
                    <OptionCards
                      label={tr('resolution')}
                      value={supportsAutoResolution(opts.graphics) && opts.auto_resolution ? AUTO_RESOLUTION_OPTION : opts.resolution}
                      onChange={(v) => {
                        setManualResolutionPicked(v !== AUTO_RESOLUTION_OPTION)
                        set(selectWizardResolution(v, autoPreset))
                      }}
                      options={buildResolutionOptions({
                        graphics: opts.graphics,
                        autoPreset,
                        activePresets,
                      }).map((item) => {
                        const p = item.preset!
                        if (item.kind === 'auto') {
                          return {
                            value: item.value,
                            title: tr('resAuto'),
                            sub: tr('resAutoSub', { res: p.label }),
                            art: resArt(p.resolution),
                            badges: [
                              p.hidpi ? tr('hidpiPresetBadge') : '',
                              p.scaleBadge ?? '',
                              tr('recommendedBadge'),
                            ].filter(Boolean),
                          }
                        }
                        return {
                          value: item.value,
                          title: p.label,
                          sub: p.hidpi ? hidpiLooksLike(p.resolution, tr) : undefined,
                          art: resArt(p.resolution),
                          badges: [
                            p.hidpi ? tr('hidpiPresetBadge') : '',
                            p.scaleBadge ?? '',
                            p.native ? tr('resNativeBadge') : '',
                            p.scaleToFit ? tr('resScaleToFitWindow') : '',
                            p.recommended ? tr('recommendedBadge') : '',
                          ].filter(Boolean),
                        }
                      })}
                    />
                    {opts.graphics === 'reims-vgpu' && (
                      <div className="presets" role="group" aria-label={tr('macDevicePresetsLabel')}>
                        {MAC_DEVICE_DISPLAY_PRESETS.map((mp) => {
                          const resolved = resolveMacDevicePresetResolution(mp, host, fixedModeSupported, !!opts.borderless)
                          const curNorm = normalizeResolution(opts.resolution)
                          const active = !opts.auto_resolution && (curNorm === normalizeResolution(mp.logical) || curNorm === normalizeResolution(mp.retina2x))
                          return (
                            <button
                              key={mp.id}
                              type="button"
                              className="preset"
                              aria-pressed={active}
                              onClick={() => {
                                setManualResolutionPicked(true)
                                set({ auto_resolution: false, resolution: resolved.resolution })
                              }}
                            >
                              {mp.label} {mp.logical.replace('x', '×')}{resolved.hidpi ? ' (2×)' : ''}
                            </button>
                          )
                        })}
                      </div>
                    )}
                  </div>
                }
              />
              <SetRow
                title={tr('displays')}
                disabled={opts.graphics !== 'reims-vgpu'}
                reason={tr('gpuSvgaReason')}
                control={
                  <Segmented
                    label={tr('displays')}
                    value={opts.displays}
                    onChange={(displays) => set({ displays })}
                    options={[1, 2, 3, 4].map((d) => ({ value: d, label: String(d) }))}
                  />
                }
              />
            </SetGroup>

            <SetGroup title={tr('wizOptions')}>
              <SetRow
                title={tr('networkTitle')}
                desc={opts.source_mode === 'offline' && networkMode === 'off' ? tr('networkOfflineHint') : tr('bridgeModeDesc')}
                control={
                  <Segmented<'off' | 'nat' | 'bridge'>
                    label={tr('networkTitle')}
                    value={networkMode}
                    onChange={(mode) => {
                      setNetworkTouched(true)
                      set({
                        network_mode: mode,
                        network: mode !== 'off',
                        ssh_port: mode === 'nat' ? opts.ssh_port : 0,
                      })
                    }}
                    options={[
                      { value: 'off', label: tr('off') },
                      { value: 'nat', label: tr('networkNAT') },
                      { value: 'bridge', label: tr('networkBridge') },
                    ]}
                  />
                }
              />
              {networkMode === 'bridge' && (
                <SetRow
                  title={tr('bridgeUplink')}
                  desc={tr('bridgeUplinkHint')}
                  block={
                    <div className="bridge-adapters" role="radiogroup" aria-label={tr('bridgeUplink')}>
                      <NetworkErrorNotice error={networkError} locale={locale} />
                      {networkAdapters === null && !networkError && <span className="muted">{tr('bridgeLoading')}</span>}
                      {networkAdapters?.map((adapter) => (
                        <label key={adapter.guid} className="bridge-adapter">
                          <input
                            type="radio"
                            name="create-bridge-uplink"
                            checked={opts.uplink_guid === adapter.guid}
                            disabled={adapter.status !== 'Up'}
                            onChange={() => set({ uplink_guid: adapter.guid })}
                          />
                          <span>
                            <strong>{adapter.name}</strong>
                            <span className="srow-desc">{adapter.description}</span>
                            <span className="srow-desc">{tr(adapter.status === 'Up' ? 'bridgeConnected' : 'bridgeDisconnected')} · {adapter.speed}</span>
                          </span>
                        </label>
                      ))}
                      {networkAdapters?.length === 0 && <span className="muted">{tr('bridgeNoAdapters')}</span>}
                    </div>
                  }
                />
              )}
              {networkMode === 'bridge' && (
                <>
                  <NpcapDependency
                    plan={networkPlan}
                    locale={locale}
                    disabled={checking}
                    onBusy={setDependencyBusy}
                    onInstalled={() => setDependencyRefresh((value) => value + 1)}
                  />
                  {networkPlanning && <div className="srow-desc" role="status">{tr('bridgePlanPending')}</div>}
                  <NetworkErrorNotice error={networkPlanError} locale={locale} />
                </>
              )}
              <SetRow
                title={tr('sshForward')}
                desc={(opts.ssh_port ?? 0) > 0 ? <code className="inline-code">{sshCommand(opts.ssh_port ?? 0)}</code> : tr('sshOffDesc')}
                disabled={networkMode !== 'nat'}
                reason={tr(networkMode === 'bridge' ? 'sshNeedsNAT' : 'sshNeedsNetwork')}
                control={
                  <div className="hstack">
                    {(opts.ssh_port ?? 0) > 0 && (
                      <NumberField live label={tr('sshPort')} value={opts.ssh_port ?? 0} min={1} max={65535} onChange={(ssh_port) => set({ ssh_port })} />
                    )}
                    <Switch
                      label={tr('sshForward')}
                      checked={(opts.ssh_port ?? 0) > 0}
                      onChange={(on) => {
                        if (!on) { set({ ssh_port: 0 }); return }
                        set({ ssh_port: 2222 })
                        void api.SuggestSSHPort('').then((p) => {
                          if (p > 0) set({ ssh_port: p })
                        }).catch(() => {})
                      }}
                    />
                  </div>
                }
              />
              <SetRow
                title={tr('enableAudio')}
                control={<Switch label={tr('enableAudio')} checked={!!opts.audio} onChange={(audio) => set({ audio })} />}
              />
              {captureSupported && (
                <SetRow
                  title={tr('captureInput')}
                  desc={tr('captureInputHint')}
                  control={<Switch label={tr('captureInput')} checked={!!opts.capture} onChange={(capture) => set({ capture })} />}
                />
              )}
              <SetRow
                title={tr('fullscreenLaunch')}
                desc={opts.borderless ? tr('fullscreenDecoupledHint') : tr('fullscreenLaunchHint')}
                control={
                  <Switch
                    label={tr('fullscreenLaunch')}
                    checked={!!opts.borderless}
                    onChange={(borderless) => set(toggleWizardBorderless({
                      borderless,
                      opts,
                      host,
                      fixedModeSupported,
                      windowPresets,
                      fullscreenPresets,
                    }))}
                  />
                }
              />
              <SetRow
                title={tr('enableLogs')}
                control={<Switch label={tr('enableLogs')} checked={!!opts.logs} onChange={(logs) => set({ logs })} />}
              />
            </SetGroup>
          </>
        ))}

        {step === 5 && (isQemuBuiltinDriver ? (
          <LinuxReview
            locale={locale}
            isAndroid={isAndroidDriver}
            linux={linux}
            issues={linuxIssues}
            checking={linuxChecking}
            runtimeMissingBanner={renderRuntimeMissingBanner()}
            onChange={setLin}
            onEdit={setStep}
          />
        ) : (
          <Review
            locale={locale}
            host={host}
            opts={effectiveOpts}
            captureSupported={captureSupported}
            networkUplink={networkAdapters?.find((adapter) => adapter.guid === opts.uplink_guid)?.name}
            issues={issues}
            checking={checking}
            command={cmdPreview}
            provisionSupported={provisionSupported}
            provision={provision}
            provisionErrors={provisionErrors}
            onProvision={setProvision}
            onEdit={setStep}
            onName={(name) => set({ name })}
            onPickDir={pickDir}
            onDir={(dir) => set({ dir })}
            onStartAfter={(start) => set({ start })}
          />
        ))}
        </div>
      </div>

      <div className="dialog-foot">
        <Button variant="ghost" disabled={step === 1 || isGenericSchemaDriver || importMode} onClick={() => setStep(step - 1)}>{tr('back')}</Button>
        {importMode ? (
          <Button
            variant="primary"
            busy={importing}
            disabled={!canImport}
            onClick={() => void handleImport()}
          >
            {tr('importNow')}
          </Button>
        ) : isGenericSchemaDriver ? (
          <Button
            variant="primary"
            busy={driverCreating}
            disabled={!opts.name.trim() || driverCreating || !driverRuntimeReady}
            onClick={async () => {
              setDriverCreating(true)
              setErr('')
              const createdName = opts.name.trim()
              try {
                await api.CreateVMWithDriver({
                  driver_id: driverID,
                  name: createdName,
                  dir: opts.dir,
                  options: driverOpts,
                })
                if (onDriverCreated) {
                  onDriverCreated(createdName, driverStartAfter)
                } else {
                  onClose()
                }
              } catch (e) {
                setErr(parseAppError(e).summary)
              } finally {
                setDriverCreating(false)
              }
            }}
          >
            {tr('createNow')}
          </Button>
        ) : step < REVIEW_STEP ? (
          <Button variant="primary" disabled={!isQemuBuiltinDriver && dependencyBusy} onClick={() => setStep(step + 1)}>{tr('next')}</Button>
        ) : isQemuBuiltinDriver ? (
          <Button
            variant="primary"
            busy={driverCreating}
            disabled={linuxChecking || driverCreating || !driverRuntimeReady || !linux.name.trim() || linuxIssues.length > 0}
            onClick={async () => {
              setDriverCreating(true)
              setErr('')
              const createdName = linux.name.trim()
              try {
                await api.CreateVMWithDriver({
                  driver_id: driverID,
                  name: createdName,
                  dir: '',
                  options: buildLinuxOptions(linux, isAndroidDriver),
                })
                if (onDriverCreated) {
                  onDriverCreated(createdName, linux.start)
                } else {
                  onClose()
                }
              } catch (e) {
                setErr(parseAppError(e).summary)
              } finally {
                setDriverCreating(false)
              }
            }}
          >
            {tr('createNow')}
          </Button>
        ) : (
          <Button
            variant="primary"
            disabled={checking || dependencyBusy || networkBlocked || !!err || issues.length > 0 || !cmdPreview || !provisionValid}
            title={tr('createStartedHint')}
            onClick={handleCreate}
          >
            {tr('createNow')}
          </Button>
        )}
      </div>
    </Modal>
  )
}

interface ReviewProps {
  locale: Locale
  host: HostReport
  opts: CreateOpts
  captureSupported: boolean
  networkUplink?: string
  issues: ValidationIssue[]
  checking: boolean
  command: string
  provisionSupported: boolean
  provision: ProvisionDraft
  provisionErrors: ProvisionErrors
  onProvision: (next: ProvisionDraft) => void
  onEdit: (step: number) => void
  onName: (name: string) => void
  onDir: (dir: string) => void
  onPickDir: () => void
  onStartAfter: (start: boolean) => void
}

type Row = { label: string; value: string; mono?: boolean }

const fileName = (p?: string) => (p ?? '').split(/[\\/]/).pop() || (p ?? '')

/** Step ⑤: what will be created, grouped by the step that set it, with the CLI equivalent folded away. */
const Review: React.FC<ReviewProps> = ({
  locale, host, opts, captureSupported, networkUplink, issues, checking, command,
  provisionSupported, provision, provisionErrors, onProvision,
  onEdit, onName, onDir, onPickDir, onStartAfter,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [copied, setCopied] = useState(false)
  const onOff = (b?: boolean) => tr(b ? 'summaryOn' : 'off')

  const source = opts.source_mode === 'offline'
    ? tr('summaryOfflineSource', { v: opts.macos ?? '' })
    : opts.source_mode === 'apple'
    ? tr('summaryAppleSource', { v: opts.macos === 'tahoe' ? 'macOS 26 Tahoe' : (opts.macos ?? '') })
    : opts.source_mode === 'installer'
      ? tr('summaryInstallerSource', { file: fileName(opts.installer) })
      : tr('summaryDiskSource', { file: fileName(opts.disk) })

  const res = formatResolutionLabel(opts.resolution ?? '', !!opts.auto_resolution, tr)
  const graphicsRows: Row[] = opts.graphics === 'reims-vgpu'
    ? [
        { label: tr('factGraphics'), value: `${gpuLabel(locale, opts.gpu, host)} · reims-vgpu` },
        { label: tr('resolution'), value: (opts.displays ?? 1) > 1 ? `${opts.displays} × (${res})` : res },
      ]
    : [{ label: tr('factGraphics'), value: `${tr('softwareGraphics')} · vmware-svga` }]

  const groups: { step: number; title: I18nKey; rows: Row[] }[] = [
    {
      step: 1,
      title: 'step1',
      rows: [
        { label: tr('summarySource'), value: source },
        { label: tr('guestLangShort'), value: guestLangLabel(locale, opts.guest_lang) },
      ],
    },
    {
      step: 2,
      title: 'step2',
      rows: [
        { label: tr('factCPU'), value: tr('cores', { n: opts.cpus }) },
        { label: tr('factMemory'), value: formatMemory(opts.memory) },
      ],
    },
    {
      step: 3,
      title: 'step3',
      rows: [
        ...(opts.source_mode !== 'disk'
          ? [{ label: tr('diskSize'), value: tr('summaryDiskGrow', { size: formatMemory(opts.disk_size ?? '') }) }]
          : [{ label: tr('diskMode'), value: tr(opts.disk_mode === 'in-place' ? 'diskModeInPlace' : 'diskModeCopy') }]),
        { label: tr('diskController'), value: controllerLabel(opts.disk_controller ?? 'nvme') },
      ],
    },
    {
      step: 4,
      title: 'step4',
      rows: [
        ...graphicsRows,
        { label: tr('fieldAudio'), value: onOff(opts.audio) },
        {
          label: tr('fieldNetwork'),
          value: opts.network_mode === 'bridge'
            ? `${tr('networkBridge')} · ${networkUplink ?? tr('bridgeUplink')}`
            : tr((opts.network_mode ?? (opts.network ? 'nat' : 'off')) === 'off' ? 'off' : 'networkNAT'),
        },
        ...(captureSupported ? [{ label: tr('captureInput'), value: onOff(opts.capture) }] : []),
        { label: tr('summarySSH'), value: opts.ssh_port ? tr('summarySSHPort', { n: opts.ssh_port }) : tr('off') },
        { label: tr('summaryLogs'), value: onOff(opts.logs) },
      ],
    },
  ]

  const nameIssue = issues.find((i) => i.field === 'name')?.message
  const dirIssue = issues.find((i) => i.field === 'dir')?.message
  const general = issues.filter((i) => stepOfIssue(i) === REVIEW_STEP && i.field !== 'name' && i.field !== 'dir')

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch { /* clipboard unavailable; the text stays selectable */ }
  }

  return (
    <>
      <SetGroup>
        <SetRow
          title={tr('vmName')}
          error={nameIssue}
          control={<input className="input name-input" aria-label={tr('vmName')} value={opts.name} onChange={(e) => onName(e.target.value)} spellCheck={false} />}
        />
        <SetRow
          title={tr('vmDir')}
          desc={opts.dir ? <span className="mono path-text" title={opts.dir}>{opts.dir}</span> : tr('summaryDefaultDir')}
          error={dirIssue}
          control={
            <div className="hstack">
              {opts.dir && <Button variant="ghost" onClick={() => onDir('')}>{tr('useDefault')}</Button>}
              <Button onClick={onPickDir}>{tr('wizChooseFile')}</Button>
            </div>
          }
        />
        <SetRow
          title={tr('startAfterCreate')}
          control={<Switch label={tr('startAfterCreate')} checked={!!opts.start} onChange={onStartAfter} />}
        />
      </SetGroup>

      {provisionSupported && (
        <SetGroup title={tr('provisionGroupTitle')}>
          <SetRow
            title={tr('provisionToggle')}
            desc={tr('provisionDesc')}
            control={
              <Switch
                label={tr('provisionToggle')}
                checked={provision.enabled}
                onChange={(enabled) => onProvision({ ...provision, enabled })}
              />
            }
          />
          {provision.enabled && (
            <>
              <SetRow
                title={tr('provisionFullName')}
                error={provisionErrors.fullName ? tr(provisionErrors.fullName) : undefined}
                control={
                  <input
                    className="input name-input"
                    aria-label={tr('provisionFullName')}
                    value={provision.fullName}
                    onChange={(e) => onProvision({ ...provision, fullName: e.target.value })}
                    spellCheck={false}
                  />
                }
              />
              <SetRow
                title={tr('provisionAccountName')}
                error={provisionErrors.accountName ? tr(provisionErrors.accountName) : undefined}
                control={
                  <input
                    className="input name-input"
                    aria-label={tr('provisionAccountName')}
                    value={provision.accountName}
                    onChange={(e) => onProvision({ ...provision, accountName: e.target.value.toLowerCase() })}
                    spellCheck={false}
                  />
                }
              />
              <SetRow
                title={tr('provisionPassword')}
                error={provisionErrors.password ? tr(provisionErrors.password) : undefined}
                control={
                  <input
                    type="password"
                    className="input name-input"
                    aria-label={tr('provisionPassword')}
                    value={provision.password}
                    onChange={(e) => onProvision({ ...provision, password: e.target.value })}
                    autoComplete="new-password"
                  />
                }
              />
              <SetRow
                title={tr('provisionAppearance')}
                control={
                  <Segmented
                    label={tr('provisionAppearance')}
                    value={provision.appearance}
                    onChange={(appearance) => onProvision({ ...provision, appearance })}
                    options={[
                      { value: 'auto' as const, label: tr('provisionAppearanceAuto') },
                      { value: 'light' as const, label: tr('provisionAppearanceLight') },
                      { value: 'dark' as const, label: tr('provisionAppearanceDark') },
                    ]}
                  />
                }
              />
              <SetRow
                title={tr('provisionInstallGuestTools')}
                control={
                  <Switch
                    label={tr('provisionInstallGuestTools')}
                    checked={provision.installGuestTools}
                    onChange={(installGuestTools) => onProvision({ ...provision, installGuestTools })}
                  />
                }
              />
              <SetRow
                title={tr('provisionSLAConfirm')}
                error={provisionErrors.slaAccepted ? tr(provisionErrors.slaAccepted) : undefined}
                control={
                  <Switch
                    label={tr('provisionSLAConfirm')}
                    checked={provision.slaAccepted}
                    onChange={(slaAccepted) => onProvision({ ...provision, slaAccepted })}
                  />
                }
              />
            </>
          )}
        </SetGroup>
      )}

      {checking && issues.length === 0 ? (
        <div className="review-status">{tr('validationChecking')}</div>
      ) : issues.length > 0 ? (
        <div className="review-status bad"><CircleAlert size={14} />{tr('issuesCount', { n: issues.length })}</div>
      ) : (
        <div className="review-status ok"><CircleCheck size={14} />{tr('validationPassed')}</div>
      )}

      {general.length > 0 && (
        <div className="notice notice-error">
          <ul>{general.map((i) => <li key={i.field + i.code}>{i.message}</li>)}</ul>
        </div>
      )}

      <div className="review-groups">
        {groups.map((g) => {
          const own = issues.filter((i) => stepOfIssue(i) === g.step)
          return (
            <section key={g.step} className={`review-group${own.length ? ' has-issue' : ''}`} aria-label={tr(g.title)}>
              <header className="review-head">
                <span className="review-title">{tr(g.title)}</span>
                <button type="button" className="link-btn" onClick={() => onEdit(g.step)}>{tr('summaryEdit')}</button>
              </header>
              <dl className="review-rows">
                {g.rows.map((r) => (
                  <React.Fragment key={r.label}>
                    <dt>{r.label}</dt>
                    <dd className={r.mono ? 'mono' : undefined} title={r.value}>{r.value}</dd>
                  </React.Fragment>
                ))}
              </dl>
              {own.length > 0 && (
                <ul className="review-issues">
                  {own.map((i) => <li key={i.field + i.code}><CircleAlert size={12} />{i.message}</li>)}
                </ul>
              )}
            </section>
          )
        })}
      </div>

      <details className="review-cmd">
        <summary><ChevronRight size={14} />{tr('commandToggle')}</summary>
        <div className="review-cmd-body">
          <span className="hint">{tr('commandToggleHint')}</span>
          {opts.network_mode === 'bridge' && <span className="hint">{tr('bridgeCreateCommandHint')}</span>}
          <div className="review-cmd-box">
            <div className="code">{command || '…'}</div>
            <IconButton
              small
              label={copied ? tr('toastCopied') : tr('copy')}
              icon={copied ? <Check size={14} /> : <Copy size={14} />}
              disabled={!command}
              onClick={copy}
            />
          </div>
        </div>
      </details>
    </>
  )
}

interface LinuxReviewProps {
  locale: Locale
  isAndroid?: boolean
  linux: LinuxWizardOpts
  issues: ValidationIssue[]
  checking: boolean
  runtimeMissingBanner: React.ReactNode
  onChange: (patch: Partial<LinuxWizardOpts>) => void
  onEdit: (step: number) => void
}

const LinuxReview: React.FC<LinuxReviewProps> = ({
  locale, isAndroid = false, linux, issues, checking, runtimeMissingBanner, onChange, onEdit,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [copied, setCopied] = useState(false)
  const onOff = (b?: boolean) => tr(b ? 'summaryOn' : 'off')
  const command = formatLinuxCLICommand(linux, isAndroid)
  const cloudInitSupported = !isAndroid && (linux.source_mode === 'cloud' || linux.source_mode === 'iso')

  const sourceLabel = linux.source_mode === 'iso'
    ? tr('linuxSummaryIso', { file: fileName(linux.iso_path) || tr('wizNoFile') })
    : linux.source_mode === 'cloud'
      ? tr('linuxSummaryCloud', { file: fileName(linux.cloud_image) || tr('wizNoFile') })
      : linux.source_mode === 'disk'
        ? tr('summaryDiskSource', { file: fileName(linux.disk_path) || tr('wizNoFile') })
        : tr('linuxSummaryBlank')

  const gfxLabel = linux.graphics === 'venus'
    ? `${tr('linuxGfxVenusShort')} · hostmem ${formatMemory(linux.hostmem)}`
    : linux.graphics === 'virgl'
      ? tr('linuxGfxVirglShort')
      : tr('linuxGfxSafe2dShort')

  const groups: { step: number; title: I18nKey; rows: Row[] }[] = [
    {
      step: 1,
      title: 'step1',
      rows: [
        { label: tr('summarySource'), value: sourceLabel },
        { label: tr('linuxFirmwareTitle'), value: tr(linux.firmware === 'bios' ? 'linuxFirmwareBios' : 'linuxFirmwareUefi') },
      ],
    },
    {
      step: 2,
      title: 'step2',
      rows: [
        { label: tr('factCPU'), value: tr('cores', { n: linux.cpus }) },
        { label: tr('factMemory'), value: formatMemory(linux.memory) },
      ],
    },
    {
      step: 3,
      title: 'step3',
      rows: [
        ...(linux.source_mode !== 'disk'
          ? [{ label: tr('diskSize'), value: tr('summaryDiskGrow', { size: formatMemory(linux.disk_size) }) }]
          : [{ label: tr('diskMode'), value: tr(linux.disk_mode === 'in-place' ? 'diskModeInPlace' : 'diskModeCopy') }]),
        { label: tr('diskController'), value: 'VirtIO-BLK · qcow2' },
        ...(linux.disk_cache !== 'default'
          ? [{
              label: tr('diskCacheTitle'),
              value: tr(
                linux.disk_cache === 'writeback'
                  ? 'diskCacheOptionWriteback'
                  : linux.disk_cache === 'none'
                    ? 'diskCacheOptionNone'
                    : 'diskCacheOptionUnsafe',
              ),
            }]
          : []),
      ],
    },
    {
      step: 4,
      title: 'step4',
      rows: [
        { label: tr('factGraphics'), value: gfxLabel },
        ...(linux.resolution || linux.displays > 1
          ? [{
              label: tr('resolution'),
              value: linux.displays > 1
                ? `${linux.displays} × (${linux.resolution ? linux.resolution.replace('x', ' × ') : tr('linuxResDefault')})`
                : linux.resolution.replace('x', ' × '),
            }]
          : []),
        { label: tr('fieldNetwork'), value: tr(linux.network ? 'networkNAT' : 'off') },
        ...(isAndroid
          ? [{ label: tr('androidSummaryADB'), value: linux.network && linux.adb_port > 0 ? tr('androidSummaryADBPort', { n: linux.adb_port }) : tr('off') }]
          : [{ label: tr('summarySSH'), value: linux.network && linux.ssh_port > 0 ? tr('summarySSHPort', { n: linux.ssh_port }) : tr('off') }]),
        { label: tr('fieldAudio'), value: onOff(linux.audio) },
        { label: tr('linuxClipboardTitle'), value: onOff(linux.clipboard) },
        ...(linux.borderless ? [{ label: tr('fullscreenLaunch'), value: tr('summaryOn') }] : []),
        ...(cloudInitSupported && linux.cloud_init_enabled
          ? [{ label: tr('linuxCloudInitGroup'), value: tr('linuxSummaryCloudInitOn', { user: linux.cloud_init_user.trim() || 'linux' }) }]
          : []),
      ],
    },
  ]

  const nameIssue = issues.find((i) => i.field === 'name')?.message
  const general = issues.filter((i) => stepOfLinuxIssue(i) === REVIEW_STEP && i.field !== 'name')

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch { /* clipboard unavailable */ }
  }

  return (
    <>
      {runtimeMissingBanner}

      <SetGroup>
        <SetRow
          title={tr('vmName')}
          error={nameIssue}
          control={<input className="input name-input" aria-label={tr('vmName')} value={linux.name} onChange={(e) => onChange({ name: e.target.value })} spellCheck={false} />}
        />
        <SetRow
          title={tr('startAfterCreate')}
          control={<Switch label={tr('startAfterCreate')} checked={linux.start} onChange={(start) => onChange({ start })} />}
        />
      </SetGroup>

      {cloudInitSupported && (
        <SetGroup title={tr('linuxCloudInitGroup')}>
          <SetRow
            title={tr('linuxCloudInitToggle')}
            desc={tr('linuxCloudInitDesc')}
            control={
              <Switch
                label={tr('linuxCloudInitToggle')}
                checked={linux.cloud_init_enabled}
                onChange={(cloud_init_enabled) => onChange({ cloud_init_enabled })}
              />
            }
          />
          {linux.cloud_init_enabled && (
            <>
              <SetRow
                title={tr('linuxCloudInitUser')}
                control={
                  <input
                    className="input name-input"
                    aria-label={tr('linuxCloudInitUser')}
                    value={linux.cloud_init_user}
                    onChange={(e) => onChange({ cloud_init_user: e.target.value })}
                    spellCheck={false}
                  />
                }
              />
              <SetRow
                title={tr('linuxCloudInitPass')}
                control={
                  <input
                    type="password"
                    className="input name-input"
                    aria-label={tr('linuxCloudInitPass')}
                    value={linux.cloud_init_password}
                    onChange={(e) => onChange({ cloud_init_password: e.target.value })}
                    autoComplete="new-password"
                  />
                }
              />
              <SetRow
                title={tr('linuxCloudInitSshKey')}
                control={
                  <input
                    className="input name-input"
                    aria-label={tr('linuxCloudInitSshKey')}
                    placeholder={tr('linuxCloudInitSshKeyPlaceholder')}
                    value={linux.cloud_init_ssh_key}
                    onChange={(e) => onChange({ cloud_init_ssh_key: e.target.value })}
                    spellCheck={false}
                  />
                }
              />
            </>
          )}
        </SetGroup>
      )}

      {checking && issues.length === 0 ? (
        <div className="review-status">{tr('validationChecking')}</div>
      ) : issues.length > 0 ? (
        <div className="review-status bad"><CircleAlert size={14} />{tr('issuesCount', { n: issues.length })}</div>
      ) : (
        <div className="review-status ok"><CircleCheck size={14} />{tr('validationPassed')}</div>
      )}

      {general.length > 0 && (
        <div className="notice notice-error">
          <ul>{general.map((i) => <li key={i.field + i.code}>{i.message}</li>)}</ul>
        </div>
      )}

      <div className="review-groups">
        {groups.map((g) => {
          const own = issues.filter((i) => stepOfLinuxIssue(i) === g.step)
          return (
            <section key={g.step} className={`review-group${own.length ? ' has-issue' : ''}`} aria-label={tr(g.title)}>
              <header className="review-head">
                <span className="review-title">{tr(g.title)}</span>
                <button type="button" className="link-btn" onClick={() => onEdit(g.step)}>{tr('summaryEdit')}</button>
              </header>
              <dl className="review-rows">
                {g.rows.map((r) => (
                  <React.Fragment key={r.label}>
                    <dt>{r.label}</dt>
                    <dd className={r.mono ? 'mono' : undefined} title={r.value}>{r.value}</dd>
                  </React.Fragment>
                ))}
              </dl>
              {own.length > 0 && (
                <ul className="review-issues">
                  {own.map((i) => <li key={i.field + i.code}><CircleAlert size={12} />{i.message}</li>)}
                </ul>
              )}
            </section>
          )
        })}
      </div>

      <details className="review-cmd">
        <summary><ChevronRight size={14} />{tr('commandToggle')}</summary>
        <div className="review-cmd-body">
          <span className="hint">{tr('commandToggleHint')}</span>
          <div className="review-cmd-box">
            <div className="code">{command}</div>
            <IconButton
              small
              label={copied ? tr('toastCopied') : tr('copy')}
              icon={copied ? <Check size={14} /> : <Copy size={14} />}
              onClick={copy}
            />
          </div>
        </div>
      </details>
    </>
  )
}

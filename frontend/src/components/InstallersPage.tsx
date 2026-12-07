import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import {
  AlertTriangle,
  Check,
  ChevronDown,
  Clock,
  Download,
  FolderOpen,
  Globe,
  HardDrive,
  LoaderCircle,
  Monitor,
  Pause,
  Plus,
  RefreshCw,
  Search,
  ShieldCheck,
  Smartphone,
  Terminal,
  Trash,
  X,
} from 'lucide-react'
import React, { useCallback, useEffect, useMemo, useState } from 'react'
import '../i18n/domains/settings.gen'
import '../i18n/domains/wizard.gen'
import { I18nKey, t } from '../i18n'
import { macOSMajor } from '../lib/macosRelease'
import {
  ActiveInstallerMatch,
  findActiveOfflineTask,
  groupUnmatchedInstallerTasks,
  isActiveInstallerTask,
  isInstallerTask,
  isMarketImageTask,
  taskDetail,
  taskInstallerKey,
  taskInstallerKind,
  taskInstallerPhase,
  taskInstallerVersion,
  taskStopAction,
} from '../lib/tasks'
import {
  CachedInstaller,
  CachedOSImage,
  HostReport,
  ImageCatalogItem,
  ImageCatalogResult,
  ImageRootInfo,
  Locale,
  Release,
  Task,
} from '../types'
import { Button, IconButton } from '../ui/controls'
import { api } from '../wails'
import { VersionArt } from './VersionArt'

type MarketOSTab = 'macos' | 'linux' | 'android'
type MarketViewMode = 'market' | 'local'

interface Props {
  locale: Locale
  host: HostReport
  tasks: Task[]
  onCreateWithInstaller: (item: CachedInstaller) => void
  onCreateWithMarketImage?: (item: CachedOSImage) => void
  onError: (title: string, e: unknown) => void
  onToast: (title: string) => void
}

const gb = (b: number) => (b >= 1e9 ? `${(b / 1e9).toFixed(1)} GB` : `${Math.max(1, Math.ceil(b / 1e6))} MB`)
const fmtRate = (bps: number) => (bps >= 1e9 ? `${(bps / 1e9).toFixed(1)} GB/s` : `${Math.max(1, Math.round(bps / 1e6))} MB/s`)

// reims-util creates the whole image as soon as a download starts (19.7 GB for an
// 18.4 GB release, measured 2026-11-28): reserve 10% over the release size.
const needBytes = (r: Release) => r.size * 1.1

type ReleaseGroup = { key: string; title: string; major: number | null; releases: Release[] }

interface UnifiedActiveDownload {
  key: string
  osKind: MarketOSTab
  distro: string
  title: string
  version: string
  relPath: string
  task: Task
  waitingVMs: string[]
  startedAt: number
}

/** Newest point release first, one card per macOS major version. */
function groupReleases(releases: Release[]): ReleaseGroup[] {
  const groups = new Map<string, ReleaseGroup>()
  for (const release of releases) {
    const major = macOSMajor(release.version, release.title)
    const key = major === null ? release.title : String(major)
    const group = groups.get(key) ?? { key, title: release.title, major, releases: [] }
    group.releases.push(release)
    groups.set(key, group)
  }
  return [...groups.values()]
    .map((group) => ({ ...group, releases: group.releases.sort((a, b) => b.version.localeCompare(a.version, undefined, { numeric: true })) }))
    .sort((a, b) => (b.major ?? -1) - (a.major ?? -1) || a.title.localeCompare(b.title))
}

function formatOnlineTitle(version: string): string {
  const v = version.trim()
  if (!v || v.toLowerCase() === 'latest') return 'macOS'
  const words = v.split(/[-_\s]+/).filter(Boolean).map((w) => w[0].toUpperCase() + w.slice(1))
  return `macOS ${words.join(' ')}`
}

const LINUX_DISTROS = [
  { id: 'all', label: '' },
  { id: 'ubuntu', label: 'Ubuntu' },
  { id: 'debian', label: 'Debian' },
  { id: 'fedora', label: 'Fedora' },
  { id: 'opensuse', label: 'openSUSE' },
] as const

const ANDROID_DISTROS = [
  { id: 'all', label: '' },
  { id: 'bliss-os', label: 'Bliss OS' },
  { id: 'bass-os', label: 'Bass OS' },
  { id: 'lineageos-x86', label: 'LineageOS x86' },
  { id: 'primeos', label: 'PrimeOS' },
  { id: 'android-x86', label: 'Android-x86' },
] as const

function inferDistroFromRelPath(relPath: string): string {
  const parts = relPath.replace(/\\/g, '/').split('/').filter(Boolean)
  if (parts.length >= 2) return parts[1].toLowerCase()
  return 'default'
}

function distroColorClass(distro: string): string {
  switch (distro) {
    case 'ubuntu': return 'distro-ubuntu'
    case 'debian': return 'distro-debian'
    case 'fedora': return 'distro-fedora'
    case 'opensuse': return 'distro-opensuse'
    case 'bliss-os': return 'distro-bliss'
    case 'bass-os': return 'distro-bass'
    case 'lineageos-x86': return 'distro-lineageos'
    case 'primeos': return 'distro-primeos'
    case 'android-x86': return 'distro-androidx86'
    default: return 'distro-default'
  }
}

function distroMonogram(distro: string): string {
  switch (distro) {
    case 'ubuntu': return 'Ub'
    case 'debian': return 'Db'
    case 'fedora': return 'Fe'
    case 'opensuse': return 'Su'
    case 'bliss-os': return 'Bl'
    case 'bass-os': return 'Bs'
    case 'lineageos-x86': return 'Lo'
    case 'primeos': return 'Pr'
    case 'android-x86': return 'Ax'
    default: return 'OS'
  }
}

/** Multi-OS Image Market: Market/Local view switcher + OS tabs + top-bar active downloads popover. */
export const InstallersPage: React.FC<Props> = ({
  locale,
  host,
  tasks,
  onCreateWithInstaller,
  onCreateWithMarketImage,
  onError,
  onToast,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)

  const [activeOS, setActiveOS] = useState<MarketOSTab>('macos')
  const [viewMode, setViewMode] = useState<MarketViewMode>('market')
  const [distroFilter, setDistroFilter] = useState('all')
  const [searchQuery, setSearchQuery] = useState('')
  const [imageRoot, setImageRoot] = useState<ImageRootInfo | null>(null)
  const [changingRoot, setChangingRoot] = useState(false)

  // macOS state
  const [cachedMac, setCachedMac] = useState<CachedInstaller[] | null>(null)
  const [releases, setReleases] = useState<Release[] | null>(null)
  const [releasesErr, setReleasesErr] = useState('')
  const [confirmDelete, setConfirmDelete] = useState('')

  // Linux & Android catalog + cached layered images
  const [catalog, setCatalog] = useState<ImageCatalogResult | null>(null)
  const [catalogLoading, setCatalogLoading] = useState(false)
  const [catalogErr, setCatalogErr] = useState('')
  const [cachedOS, setCachedOS] = useState<CachedOSImage[] | null>(null)

  const installerTasks = tasks.filter(isInstallerTask)
  const activeInstallerTasks = installerTasks.filter(isActiveInstallerTask)
  const marketTasks = tasks.filter(isMarketImageTask)
  const activeMarketTasks = marketTasks.filter((tk) => tk.status === 'running')

  const allDownloadSig = [...installerTasks, ...marketTasks]
    .map((x) => `${x.id}:${x.status}:${x.installer_phase ?? ''}`)
    .sort()
    .join('|')

  const loadRootInfo = useCallback(() => {
    api.GetImageRootInfo().then(setImageRoot).catch(() => {})
  }, [])

  const loadCachedMac = useCallback(() => {
    api.ListInstallers()
      .then((l) => setCachedMac(l ?? []))
      .catch(() => setCachedMac([]))
  }, [])

  const loadCachedOS = useCallback(() => {
    api.ListCachedImages('')
      .then((l) => setCachedOS(l ?? []))
      .catch(() => setCachedOS([]))
  }, [])

  const loadReleases = useCallback(() => {
    setReleases(null)
    setReleasesErr('')
    api.ListOfflineReleases()
      .then((l) => setReleases(l ?? []))
      .catch((e) => setReleasesErr(String(e).replace(/^Error:\s*/, '')))
  }, [])

  const loadMarketCatalog = useCallback((forceRefresh = false) => {
    setCatalogLoading(true)
    setCatalogErr('')
    api.ListImageCatalog('all', forceRefresh)
      .then((res) => setCatalog(res))
      .catch((e) => setCatalogErr(String(e).replace(/^Error:\s*/, '')))
      .finally(() => setCatalogLoading(false))
  }, [])

  useEffect(() => {
    loadRootInfo()
    loadReleases()
    loadMarketCatalog(false)
  }, [loadRootInfo, loadReleases, loadMarketCatalog])

  useEffect(() => {
    setConfirmDelete('')
    loadCachedMac()
    loadCachedOS()
    loadRootInfo()
  }, [allDownloadSig, loadCachedMac, loadCachedOS, loadRootInfo])

  const switchOS = (next: MarketOSTab) => {
    setActiveOS(next)
    setDistroFilter('all')
    setSearchQuery('')
    setConfirmDelete('')
  }

  const refreshAll = () => {
    loadRootInfo()
    loadCachedMac()
    loadCachedOS()
    if (viewMode === 'market') {
      if (activeOS === 'macos') {
        loadReleases()
      } else {
        loadMarketCatalog(true)
      }
    }
  }

  const changeImageRoot = async () => {
    setChangingRoot(true)
    try {
      const dir = await api.PickDirectory(tr('imgRootTitle'))
      if (!dir) return
      await api.SetImageRoot(dir)
      onToast(tr('imgRootUpdatedToast'))
      loadRootInfo()
      loadCachedMac()
      loadCachedOS()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setChangingRoot(false)
    }
  }

  const openImageRoot = async () => {
    try {
      await api.OpenImageRoot()
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  // ── macOS helpers ──────────────────────────────────────────────────────────
  const downloadedMac = (version: string) => (cachedMac ?? []).find((c) => c.kind === 'offline' && !c.partial && c.version === version)
  const partialMac = (version: string) => (cachedMac ?? []).some((c) => c.kind === 'offline' && c.partial && c.version === version)
  const activeForRelease = (version: string) => findActiveOfflineTask(activeInstallerTasks, version)

  const downloadMac = (version: string) => {
    api.DownloadInstaller(version).catch((e) => onError(tr('failDownload'), e))
  }

  const cancelTask = (task: Task) => {
    api.CancelTask(task.id).catch((e) => onError(tr('failGeneric'), e))
  }

  const removeMac = async (name: string) => {
    if (confirmDelete !== name) { setConfirmDelete(name); return }
    setConfirmDelete('')
    try {
      await api.DeleteInstaller(name)
      onToast(tr('toastDeleted', { name }))
      loadCachedMac()
      loadRootInfo()
    } catch (e) {
      onError(tr('failDelete'), e)
    }
  }

  // ── Linux / Android helpers ────────────────────────────────────────────────
  const downloadMarketItem = (item: ImageCatalogItem) => {
    api.DownloadMarketImage(item).catch((e) => onError(tr('failDownload'), e))
  }

  const removeCachedOS = async (item: CachedOSImage) => {
    const key = `os:${item.rel_path}`
    if (confirmDelete !== key) { setConfirmDelete(key); return }
    setConfirmDelete('')
    try {
      await api.DeleteCachedImage(item.rel_path)
      onToast(tr('toastDeleted', { name: item.file_name }))
      loadCachedOS()
      loadRootInfo()
    } catch (e) {
      onError(tr('failDelete'), e)
    }
  }

  const findActiveMarketTask = (relPath: string): Task | undefined => {
    const target = relPath.replace(/\.part$/i, '').toLowerCase()
    return activeMarketTasks.find((tk) => (tk.installer_version ?? '').toLowerCase() === target)
  }

  const findCatalogForRelPath = (relPath: string): ImageCatalogItem | undefined => {
    const target = relPath.replace(/\.part$/i, '').toLowerCase()
    return (catalog?.items ?? []).find((it) => it.rel_path.toLowerCase() === target)
  }

  const findCachedForCatalog = (relPath: string): CachedOSImage | undefined => {
    const target = relPath.toLowerCase()
    return (cachedOS ?? []).find((c) => !c.partial && c.rel_path.toLowerCase() === target)
  }

  const hasPartialForCatalog = (relPath: string): boolean => {
    const target = `${relPath.toLowerCase()}.part`
    return (cachedOS ?? []).some((c) => c.partial && c.rel_path.toLowerCase() === target)
  }

  const freeDiskGB = imageRoot?.free_gb && imageRoot.free_gb > 0 ? imageRoot.free_gb : host.free_disk_gb

  const renderProgress = (task: Task) => {
    if (taskInstallerPhase(task) === 'queued') {
      return (
        <span className="task-inline row-sub">
          <Clock size={14} aria-hidden="true" />
          <span>{tr('installersQueuedDesc')}</span>
        </span>
      )
    }
    const verifying = (task.step ?? '').toLowerCase().includes('verif')
    return (
      <span className="task-inline row-sub">
        <LoaderCircle size={14} className="spin" aria-hidden="true" />
        {!verifying && task.percent >= 0 && (
          <span className="progress" aria-hidden="true">
            <span className="progress-fill" style={{ transform: `scaleX(${Math.max(0, Math.min(1, task.percent / 100))})` }} />
          </span>
        )}
        <span>
          {verifying
            ? tr('imgMarketVerifying')
            : `${task.percent >= 0 ? `${Math.floor(task.percent)}% ` : ''}${taskDetail(task)}`}
        </span>
      </span>
    )
  }

  const skeleton = (rows: number, label?: string) => (
    <div className="skeleton-list" role="status" aria-label={label}>
      {Array.from({ length: rows }).map((_, i) => (
        <div className="skeleton-row" key={i} aria-hidden="true">
          <div className="skeleton-stack">
            <div className="skeleton-bar w-title" />
            <div className="skeleton-bar w-sub" />
          </div>
          <div className="skeleton-bar w-btn" />
        </div>
      ))}
    </div>
  )

  // ── Unified concurrent active downloads across macOS / Linux / Android ─────
  const unifiedActiveDownloads = useMemo<UnifiedActiveDownload[]>(() => {
    const out: UnifiedActiveDownload[] = []
    const macGroupsActive: ActiveInstallerMatch[] = groupUnmatchedInstallerTasks(activeInstallerTasks, new Set())
    for (const active of macGroupsActive) {
      const tk = active.primary
      const kind = taskInstallerKind(tk) || 'offline'
      const version = taskInstallerVersion(tk)
      if (kind === 'offline') {
        const rel = (releases ?? []).find((r) => r.version.toLowerCase() === version.toLowerCase())
        out.push({
          key: `mac:${taskInstallerKey(tk) || tk.id}`,
          osKind: 'macos',
          distro: 'macos',
          title: rel?.title ?? 'macOS',
          version: rel?.version ?? version,
          relPath: rel ? `macos/${rel.title.replace(/\s+/g, '-')}-${rel.version}` : `macos/${version}`,
          task: tk,
          waitingVMs: active.waitingVMs,
          startedAt: tk.started_at,
        })
      } else {
        out.push({
          key: `mac:${taskInstallerKey(tk) || tk.id}`,
          osKind: 'macos',
          distro: 'macos',
          title: formatOnlineTitle(version),
          version: '',
          relPath: `macos/${version || 'online'}`,
          task: tk,
          waitingVMs: active.waitingVMs,
          startedAt: tk.started_at,
        })
      }
    }

    for (const tk of activeMarketTasks) {
      const relPath = (tk.installer_version ?? '').trim()
      const osKind: MarketOSTab = tk.installer_kind === 'android' ? 'android' : 'linux'
      out.push({
        key: `img:${relPath.toLowerCase() || tk.id}`,
        osKind,
        distro: inferDistroFromRelPath(relPath),
        title: tk.subject || relPath,
        version: '',
        relPath,
        task: tk,
        waitingVMs: [],
        startedAt: tk.started_at,
      })
    }

    out.sort((a, b) => {
      const aq = taskInstallerPhase(a.task) === 'queued' ? 1 : 0
      const bq = taskInstallerPhase(b.task) === 'queued' ? 1 : 0
      if (aq !== bq) return aq - bq
      if (a.startedAt !== b.startedAt) return a.startedAt - b.startedAt
      return a.key.localeCompare(b.key)
    })
    return out
  }, [activeInstallerTasks, activeMarketTasks, releases])

  const activeCountByOS = useMemo(() => {
    const counts = { macos: 0, linux: 0, android: 0 }
    for (const d of unifiedActiveDownloads) counts[d.osKind] += 1
    return counts
  }, [unifiedActiveDownloads])

  const totalDownloadRate = useMemo(
    () => unifiedActiveDownloads.reduce((sum, item) => sum + (item.task.rate > 0 ? item.task.rate : 0), 0),
    [unifiedActiveDownloads],
  )

  // ── Per-OS cached counts & filtered local lists ────────────────────────────
  const linuxCachedList = useMemo(() => (cachedOS ?? []).filter((c) => c.os_kind === 'linux'), [cachedOS])
  const androidCachedList = useMemo(() => (cachedOS ?? []).filter((c) => c.os_kind === 'android'), [cachedOS])

  const macCachedCount = (cachedMac ?? []).filter((c) => !c.partial).length
  const linuxCachedCount = linuxCachedList.filter((c) => !c.partial).length
  const androidCachedCount = androidCachedList.filter((c) => !c.partial).length

  const activeOSLocalCount = activeOS === 'macos'
    ? (cachedMac ?? []).length
    : activeOS === 'linux'
      ? linuxCachedList.length
      : androidCachedList.length

  const filteredLocalOS = useMemo(() => {
    const list = activeOS === 'linux' ? linuxCachedList : androidCachedList
    const q = searchQuery.trim().toLowerCase()
    return list.filter((c) => {
      if (distroFilter !== 'all' && c.distro !== distroFilter) return false
      if (q) {
        const hay = `${c.title} ${c.distro_name} ${c.version ?? ''} ${c.file_name} ${c.rel_path}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })
  }, [activeOS, linuxCachedList, androidCachedList, distroFilter, searchQuery])

  // ── macOS release actions ──────────────────────────────────────────────────
  const spaceShortMac = (r: Release) => !downloadedMac(r.version) && !activeForRelease(r.version) && freeDiskGB > 0 && freeDiskGB * 1e9 < needBytes(r)

  const releaseAction = (r: Release) => {
    const active = activeForRelease(r.version)
    if (active) {
      const task = active.primary
      const queued = taskInstallerPhase(task) === 'queued'
      const stop = taskStopAction(locale, task)
      if (queued) {
        return (
          <div className="hstack">
            <span className="badge" role="status">{tr('installersQueued')}</span>
            <IconButton small label={stop.label} icon={<X size={13} />} onClick={() => cancelTask(task)} />
          </div>
        )
      }
      return (
        <div className="hstack">
          <span className="badge badge-accent installer-active-status" role="status">
            <LoaderCircle size={12} className="spin" aria-hidden="true" />
            <span>
              {task.percent >= 0
                ? tr('installersDownloadingPct', { p: Math.floor(task.percent) })
                : tr('installersDownloading')}
            </span>
          </span>
          <IconButton
            small
            label={stop.label}
            icon={stop.kind === 'pause' ? <Pause size={13} /> : <X size={13} />}
            onClick={() => cancelTask(task)}
          />
        </div>
      )
    }
    const item = downloadedMac(r.version)
    if (item) {
      return (
        <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreateWithInstaller(item)}>
          {tr('imgMarketCreateVM')}
        </Button>
      )
    }
    return (
      <Button icon={<Download size={14} />} disabled={spaceShortMac(r)} onClick={() => downloadMac(r.version)}>
        {partialMac(r.version) ? tr('installersResume') : tr('installersDownload')}
      </Button>
    )
  }

  const releaseMeta = (r: Release) => (
    <div className="row-sub">
      {r.posted} · {gb(r.size)}
      {spaceShortMac(r) && <span className="warn-text"> · {tr('installersNoSpace', { need: Math.ceil(needBytes(r) / 1e9), free: freeDiskGB.toFixed(0) })}</span>}
    </div>
  )

  const macGroups = groupReleases(releases ?? [])

  // ── Linux / Android filtered online catalog ────────────────────────────────
  const filteredCatalog = useMemo(() => {
    if (activeOS === 'macos') return []
    const all = (catalog?.items ?? []).filter((it) => it.os_kind === activeOS)
    const q = searchQuery.trim().toLowerCase()
    return all.filter((it) => {
      if (distroFilter !== 'all' && it.distro !== distroFilter) return false
      if (q) {
        const hay = `${it.title} ${it.distro_name} ${it.version} ${it.edition ?? ''} ${it.file_name}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })
  }, [catalog, activeOS, distroFilter, searchQuery])

  const currentDistroErrors = useMemo(() => {
    if (!catalog?.errors || activeOS === 'macos') return []
    const wanted = activeOS === 'linux'
      ? new Set(['ubuntu', 'debian', 'fedora', 'opensuse'])
      : new Set(['bliss-os', 'bass-os', 'lineageos-x86', 'primeos', 'android-x86'])
    return Object.keys(catalog.errors).filter((d) => wanted.has(d))
  }, [catalog, activeOS])

  const distroPills = activeOS === 'linux' ? LINUX_DISTROS : ANDROID_DISTROS

  return (
    <div className="studio-page market-page">
      {/* Header: OS Tabs + Market/Local Switch + Active Downloads Popover + Refresh */}
      <div className="fleet-head-row market-head-row">
        <div className="fleet-os-tabs" role="tablist" aria-label={tr('imgMarketTitle')}>
          <button
            type="button"
            role="tab"
            aria-selected={activeOS === 'macos'}
            className={`fleet-os-tab fleet-os-tab-macos${activeOS === 'macos' ? ' is-active' : ''}`}
            onClick={() => switchOS('macos')}
          >
            <Monitor size={13} aria-hidden="true" />
            <span>macOS</span>
            {activeCountByOS.macos > 0 && <LoaderCircle size={11} className="spin" aria-hidden="true" />}
            <span className="fleet-os-count mono tnum">{macCachedCount}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeOS === 'linux'}
            className={`fleet-os-tab fleet-os-tab-linux${activeOS === 'linux' ? ' is-active' : ''}`}
            onClick={() => switchOS('linux')}
          >
            <Terminal size={13} aria-hidden="true" />
            <span>Linux</span>
            {activeCountByOS.linux > 0 && <LoaderCircle size={11} className="spin" aria-hidden="true" />}
            <span className="fleet-os-count mono tnum">{linuxCachedCount}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeOS === 'android'}
            className={`fleet-os-tab fleet-os-tab-android${activeOS === 'android' ? ' is-active' : ''}`}
            onClick={() => switchOS('android')}
          >
            <Smartphone size={13} aria-hidden="true" />
            <span>Android</span>
            {activeCountByOS.android > 0 && <LoaderCircle size={11} className="spin" aria-hidden="true" />}
            <span className="fleet-os-count mono tnum">{androidCachedCount}</span>
          </button>
        </div>

        <div className="fleet-head-actions market-head-tools">
          {/* Market / Local Mode Switch */}
          <div className="glass-seg market-view-switch" role="tablist" aria-label={tr('imgMarketTitle')}>
            <button
              type="button"
              role="tab"
              aria-selected={viewMode === 'market'}
              className={`glass-seg-btn${viewMode === 'market' ? ' is-active' : ''}`}
              onClick={() => { setViewMode('market'); setConfirmDelete('') }}
            >
              <Globe size={13} aria-hidden="true" />
              <span>{tr('imgMarketViewMarket')}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={viewMode === 'local'}
              className={`glass-seg-btn${viewMode === 'local' ? ' is-active' : ''}`}
              onClick={() => { setViewMode('local'); setConfirmDelete('') }}
            >
              <HardDrive size={13} aria-hidden="true" />
              <span>{tr('imgMarketViewLocal')}</span>
              {activeOSLocalCount > 0 && <span className="market-view-count mono tnum">{activeOSLocalCount}</span>}
            </button>
          </div>

          {/* Active Downloads Popover Trigger (placed directly before Refresh) */}
          <DropdownMenu.Root>
            <DropdownMenu.Trigger asChild>
              <button
                type="button"
                className={`glass-pill-btn market-dl-trigger${unifiedActiveDownloads.length > 0 ? ' is-active' : ''}`}
                aria-label={tr('imgMarketActiveDownloads')}
              >
                {unifiedActiveDownloads.length > 0 ? (
                  <LoaderCircle size={13} className="spin" aria-hidden="true" />
                ) : (
                  <Download size={13} aria-hidden="true" />
                )}
                <span>{tr('imgMarketActiveDownloads')}</span>
                {unifiedActiveDownloads.length > 0 && (
                  <span className="market-dl-badge mono tnum">{unifiedActiveDownloads.length}</span>
                )}
              </button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                className="menu market-dl-popover"
                align="end"
                sideOffset={8}
                onCloseAutoFocus={(e) => e.preventDefault()}
              >
                <div className="market-dl-pop-head">
                  <div className="market-dl-pop-title">
                    <span>{tr('imgMarketActiveDownloads')}</span>
                    <span className="section-count mono tnum">{unifiedActiveDownloads.length}</span>
                  </div>
                  {totalDownloadRate > 0 && (
                    <span className="market-dl-pop-rate mono tnum">{fmtRate(totalDownloadRate)}</span>
                  )}
                </div>

                {unifiedActiveDownloads.length === 0 ? (
                  <div className="market-dl-pop-empty">{tr('imgMarketNoActiveDownloads')}</div>
                ) : (
                  <div className="market-dl-pop-list">
                    {unifiedActiveDownloads.map((item) => {
                      const tk = item.task
                      const queued = taskInstallerPhase(tk) === 'queued'
                      const stop = taskStopAction(locale, tk)
                      return (
                        <div className="market-dl-pop-item" key={item.key}>
                          {item.osKind === 'macos' ? (
                            <span className="installer-art market-dl-pop-art">
                              <VersionArt shape="tile" major={macOSMajor(item.version, item.title)} name={item.title} />
                            </span>
                          ) : (
                            <span className={`market-distro-tile market-dl-pop-art ${distroColorClass(item.distro)}`}>
                              {distroMonogram(item.distro)}
                            </span>
                          )}
                          <div className="market-dl-pop-body">
                            <div className="market-dl-pop-row">
                              <span className="market-dl-pop-name" title={item.title}>
                                {item.title}{item.version ? ` ${item.version}` : ''}
                              </span>
                              <span className="badge">
                                {item.osKind === 'macos' ? 'macOS' : item.osKind === 'linux' ? 'Linux' : 'Android'}
                              </span>
                            </div>
                            {renderProgress(tk)}
                            {item.relPath && (
                              <div className="market-dl-pop-path mono" title={item.relPath}>{item.relPath}</div>
                            )}
                          </div>
                          <IconButton
                            small
                            label={stop.label}
                            icon={stop.kind === 'pause' && !queued ? <Pause size={13} /> : <X size={13} />}
                            onClick={() => cancelTask(tk)}
                          />
                        </div>
                      )
                    })}
                  </div>
                )}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>

          <IconButton label={tr('refresh')} icon={<RefreshCw size={15} />} onClick={refreshAll} />
        </div>
      </div>

      {/* Layered Image Storage Strip */}
      <section className="studio-card market-storage-bar">
        <div className="market-storage-info">
          <span className="market-storage-icon" aria-hidden="true">
            <HardDrive size={15} />
          </span>
          <div className="market-storage-copy">
            <div className="market-storage-title">
              <span>{tr('imgMarketStorageLabel')}</span>
              <span className={`badge ${imageRoot?.is_custom ? 'badge-accent' : ''}`}>
                {tr(imageRoot?.is_custom ? 'imgRootBadgeCustom' : 'imgRootBadgeDefault')}
              </span>
              {freeDiskGB > 0 && (
                <span className="market-storage-meta mono tnum">{tr('imgRootFree', { gb: freeDiskGB.toFixed(0) })}</span>
              )}
              {imageRoot && imageRoot.total_bytes > 0 && (
                <span className="market-storage-meta mono tnum">· {tr('imgRootUsed', { size: gb(imageRoot.total_bytes) })}</span>
              )}
            </div>
            <div className="market-storage-path mono" title={imageRoot?.path || ''}>
              {imageRoot?.path || '…'}
              <span className="market-storage-layers"> · macos/ · linux/&lt;distro&gt;/ · android/&lt;distro&gt;/</span>
            </div>
          </div>
        </div>
        <div className="market-storage-actions">
          <Button variant="ghost" icon={<FolderOpen size={13} />} onClick={() => void openImageRoot()}>
            {tr('imgRootOpenFolder')}
          </Button>
          <Button variant="secondary" busy={changingRoot} onClick={() => void changeImageRoot()}>
            {tr('imgRootChange')}
          </Button>
        </div>
      </section>

      {/* ══════════════════════════════════════════════════════════════════════
          VIEW MODE: LOCAL (本地已下载镜像)
         ══════════════════════════════════════════════════════════════════════ */}
      {viewMode === 'local' && activeOS === 'macos' && (
        <div className="market-body">
          <section className="section">
            <div className="section-title">
              <span>{tr('imgMarketCachedTitle')}</span>
              {cachedMac && <span className="section-count">{cachedMac.length}</span>}
            </div>
            {cachedMac === null ? (
              skeleton(2, tr('imgMarketCachedTitle'))
            ) : cachedMac.length === 0 ? (
              <div className="studio-card market-local-empty">
                <div className="ov-empty-title">{tr('imgMarketCachedEmpty')}</div>
                <Button variant="primary" icon={<Download size={14} />} onClick={() => setViewMode('market')}>
                  {tr('imgMarketGoToMarket')}
                </Button>
              </div>
            ) : (
              <div className="list installer-list">
                {cachedMac.map((c) => {
                  const active = c.kind === 'offline' && c.version ? activeForRelease(c.version) : null
                  const activeTask = active?.primary
                  const stop = activeTask ? taskStopAction(locale, activeTask) : null
                  return (
                    <div className="row installer-row" key={c.name} title={c.path}>
                      <span className="installer-art">
                        <VersionArt shape="tile" major={macOSMajor(c.version ?? '', c.title ?? c.name)} name={c.title ?? c.name} />
                      </span>
                      <div className="row-main">
                        <div className="row-title">
                          <span>{c.title ?? c.name}{c.version ? ` ${c.version}` : ''}</span>
                          {!activeTask && c.kind === 'offline' && !c.partial && <span className="badge badge-ok">{tr('installersKindOffline')}</span>}
                          {!activeTask && c.kind === 'online' && !c.partial && <span className="badge">{tr('installersKindOnline')}</span>}
                          {!activeTask && c.partial && <span className="badge badge-warn">{tr('installersPartial')}</span>}
                          {activeTask && <span className="badge badge-accent">{tr('installersDownloading')}</span>}
                        </div>
                        {activeTask ? renderProgress(activeTask) : (
                          <div className="row-sub mono">
                            {gb(c.bytes)}{c.build ? ` · ${c.build}` : ''} · macos/{c.name}
                          </div>
                        )}
                      </div>
                      <div className="row-right">
                        {activeTask && stop ? (
                          <IconButton
                            small
                            label={stop.label}
                            icon={stop.kind === 'pause' ? <Pause size={14} /> : <X size={14} />}
                            onClick={() => cancelTask(activeTask)}
                          />
                        ) : c.partial && c.version && c.kind === 'offline' ? (
                          <Button icon={<Download size={14} />} onClick={() => downloadMac(c.version!)}>
                            {tr('installersResume')}
                          </Button>
                        ) : !c.partial && (c.kind === 'offline' || c.kind === 'online') ? (
                          <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreateWithInstaller(c)}>
                            {tr('imgMarketCreateVM')}
                          </Button>
                        ) : null}
                        {!activeTask && (
                          confirmDelete === c.name ? (
                            <span className="confirm-inline">
                              <Button variant="danger" onClick={() => removeMac(c.name)}>{tr('delete')}</Button>
                              <Button variant="ghost" onClick={() => setConfirmDelete('')}>{tr('cancel')}</Button>
                            </span>
                          ) : (
                            <IconButton small label={tr('delete')} icon={<Trash size={14} />} onClick={() => removeMac(c.name)} />
                          )
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}

      {viewMode === 'local' && activeOS !== 'macos' && (
        <div className="market-body">
          {/* Distro Sub-Filter & Search for Local Linux / Android images */}
          {activeOSLocalCount > 0 && (
            <div className="fleet-toolbar market-toolbar">
              <div className="market-distro-pills" role="group" aria-label={tr('imgMarketAllDistros')}>
                {distroPills.map((d) => (
                  <button
                    key={d.id}
                    type="button"
                    className={`market-distro-pill${distroFilter === d.id ? ' is-active' : ''}`}
                    onClick={() => setDistroFilter(d.id)}
                  >
                    {d.id === 'all' ? tr('imgMarketAllDistros') : d.label}
                  </button>
                ))}
              </div>
              <div className="fleet-search-box market-search-box">
                <Search size={14} className="fleet-search-icon" aria-hidden="true" />
                <input
                  type="text"
                  className="fleet-search-input"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder={tr('imgMarketSearchPlaceholder')}
                  aria-label={tr('imgMarketSearchPlaceholder')}
                />
                {searchQuery && (
                  <button type="button" className="fleet-search-clear" onClick={() => setSearchQuery('')} aria-label={tr('clear')}>
                    <X size={12} aria-hidden="true" />
                  </button>
                )}
              </div>
            </div>
          )}

          <section className="section">
            <div className="section-title">
              <span>{tr('imgMarketCachedTitle')}</span>
              <span className="section-count">{filteredLocalOS.length}</span>
            </div>
            {cachedOS === null ? (
              skeleton(2, tr('imgMarketCachedTitle'))
            ) : activeOSLocalCount === 0 ? (
              <div className="studio-card market-local-empty">
                <div className="ov-empty-title">{tr('imgMarketCachedEmpty')}</div>
                <Button variant="primary" icon={<Download size={14} />} onClick={() => setViewMode('market')}>
                  {tr('imgMarketGoToMarket')}
                </Button>
              </div>
            ) : filteredLocalOS.length === 0 ? (
              <div className="empty-inline">{tr('imgMarketCatalogEmpty')}</div>
            ) : (
              <div className="list installer-list">
                {filteredLocalOS.map((c) => {
                  const activeTask = findActiveMarketTask(c.rel_path)
                  const delKey = `os:${c.rel_path}`
                  const resumeTarget = c.partial ? findCatalogForRelPath(c.rel_path) : undefined
                  return (
                    <div className="row installer-row" key={c.rel_path} title={c.path}>
                      <span className={`market-distro-tile ${distroColorClass(c.distro)}`}>
                        {distroMonogram(c.distro)}
                      </span>
                      <div className="row-main">
                        <div className="row-title">
                          <span>{c.title}</span>
                          <span className="badge">{c.distro_name}</span>
                          {!activeTask && !c.partial && <span className="badge badge-ok">{tr('installersDownloaded')}</span>}
                          {!activeTask && c.partial && <span className="badge badge-warn">{tr('installersPartial')}</span>}
                          {activeTask && <span className="badge badge-accent">{tr('installersDownloading')}</span>}
                        </div>
                        {activeTask ? renderProgress(activeTask) : (
                          <div className="row-sub mono">
                            {gb(c.bytes)} · {c.rel_path}
                          </div>
                        )}
                      </div>
                      <div className="row-right">
                        {activeTask ? (
                          <IconButton
                            small
                            label={tr('imgMarketPauseDownload')}
                            icon={<Pause size={14} />}
                            onClick={() => cancelTask(activeTask)}
                          />
                        ) : c.partial && resumeTarget ? (
                          <Button icon={<Download size={14} />} onClick={() => downloadMarketItem(resumeTarget)}>
                            {tr('installersResume')}
                          </Button>
                        ) : !c.partial && onCreateWithMarketImage ? (
                          <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreateWithMarketImage(c)}>
                            {tr('imgMarketCreateVM')}
                          </Button>
                        ) : null}
                        {!activeTask && (
                          confirmDelete === delKey ? (
                            <span className="confirm-inline">
                              <Button variant="danger" onClick={() => void removeCachedOS(c)}>{tr('delete')}</Button>
                              <Button variant="ghost" onClick={() => setConfirmDelete('')}>{tr('cancel')}</Button>
                            </span>
                          ) : (
                            <IconButton small label={tr('delete')} icon={<Trash size={14} />} onClick={() => void removeCachedOS(c)} />
                          )
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}

      {/* ══════════════════════════════════════════════════════════════════════
          VIEW MODE: MARKET (在线镜像市场)
         ══════════════════════════════════════════════════════════════════════ */}
      {viewMode === 'market' && activeOS === 'macos' && (
        <div className="market-body">
          <section className="section">
            <div className="section-title">
              <span>{tr('installersAvailable')}</span>
              {releases && <span className="section-count">{releases.length}</span>}
            </div>
            {releasesErr ? (
              <div className="notice notice-warn">
                <div className="notice-main">
                  <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
                  <div className="notice-text">
                    <div className="notice-title">{tr('failGeneric')}</div>
                    <div className="notice-sub">{releasesErr}</div>
                  </div>
                </div>
                <Button variant="secondary" onClick={loadReleases}>{tr('installersRetry')}</Button>
              </div>
            ) : releases === null ? (
              skeleton(4, tr('installersAvailable'))
            ) : releases.length === 0 ? (
              <div className="empty-inline">{tr('installersEmpty')}</div>
            ) : (
              <div className="release-list">
                {macGroups.map((group) => {
                  const latest = group.releases[0]
                  const older = group.releases.slice(1)
                  const olderDownloaded = older.filter((r) => !!downloadedMac(r.version)).length
                  const olderActive = older.some((r) => !!activeForRelease(r.version))
                  return (
                    <article className="release-card" key={group.key}>
                      <div className="release-latest">
                        <span className="release-art">
                          <VersionArt shape="tile" major={group.major} name={group.title} />
                        </span>
                        <div className="release-copy">
                          <div className="row-title release-title">
                            <strong>{latest.title} {latest.version}</strong>
                            <span className="badge mono">{latest.build}</span>
                            {downloadedMac(latest.version) && <span className="badge badge-ok">{tr('installersDownloaded')}</span>}
                          </div>
                          {releaseMeta(latest)}
                        </div>
                        <div className="row-right">{releaseAction(latest)}</div>
                      </div>
                      {older.length > 0 && (
                        <details className="release-history" open={olderActive || undefined}>
                          <summary>
                            <span className="hstack">
                              <span>{tr('installersOlder', { count: older.length })}</span>
                              {olderDownloaded > 0 && (
                                <span className="badge badge-ok">
                                  <Check size={11} aria-hidden="true" /> {olderDownloaded}
                                </span>
                              )}
                            </span>
                            <ChevronDown size={14} aria-hidden="true" />
                          </summary>
                          <div className="release-history-list">
                            {older.map((r) => (
                              <div className="release-history-row" key={r.product}>
                                <div className="row-main">
                                  <div className="row-title">
                                    <span>{r.version}</span>
                                    <span className="badge mono">{r.build}</span>
                                    {downloadedMac(r.version) && <span className="badge badge-ok">{tr('installersDownloaded')}</span>}
                                  </div>
                                  {releaseMeta(r)}
                                </div>
                                <div className="row-right">{releaseAction(r)}</div>
                              </div>
                            ))}
                          </div>
                        </details>
                      )}
                    </article>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}

      {viewMode === 'market' && activeOS !== 'macos' && (
        <div className="market-body">
          {/* Distro Sub-Filter & Search Toolbar */}
          <div className="fleet-toolbar market-toolbar">
            <div className="market-distro-pills" role="group" aria-label={tr('imgMarketAllDistros')}>
              {distroPills.map((d) => (
                <button
                  key={d.id}
                  type="button"
                  className={`market-distro-pill${distroFilter === d.id ? ' is-active' : ''}`}
                  onClick={() => setDistroFilter(d.id)}
                >
                  {d.id === 'all' ? tr('imgMarketAllDistros') : d.label}
                </button>
              ))}
            </div>
            <div className="fleet-search-box market-search-box">
              <Search size={14} className="fleet-search-icon" aria-hidden="true" />
              <input
                type="text"
                className="fleet-search-input"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={tr('imgMarketSearchPlaceholder')}
                aria-label={tr('imgMarketSearchPlaceholder')}
              />
              {searchQuery && (
                <button type="button" className="fleet-search-clear" onClick={() => setSearchQuery('')} aria-label={tr('clear')}>
                  <X size={12} aria-hidden="true" />
                </button>
              )}
            </div>
          </div>

          {currentDistroErrors.length > 0 && (
            <div className="notice notice-warn market-warn-card">
              <div className="notice-main">
                <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
                <div className="notice-text">
                  <div className="notice-sub">
                    {tr('imgMarketPartialWarn', { distros: currentDistroErrors.join(', ') })}
                  </div>
                </div>
              </div>
            </div>
          )}

          {/* Official Online Catalog List */}
          <section className="section">
            <div className="section-title">
              <span>{tr('imgMarketCatalogTitle')}</span>
              {!catalogLoading && <span className="section-count">{filteredCatalog.length}</span>}
            </div>

            {catalogErr && !catalog ? (
              <div className="notice notice-warn">
                <div className="notice-main">
                  <AlertTriangle size={15} className="notice-icon" aria-hidden="true" />
                  <div className="notice-text">
                    <div className="notice-title">{tr('failGeneric')}</div>
                    <div className="notice-sub">{catalogErr}</div>
                  </div>
                </div>
                <Button variant="secondary" onClick={() => loadMarketCatalog(true)}>{tr('installersRetry')}</Button>
              </div>
            ) : catalogLoading && !catalog ? (
              skeleton(5, tr('imgMarketCatalogTitle'))
            ) : filteredCatalog.length === 0 ? (
              <div className="empty-inline">{tr('imgMarketCatalogEmpty')}</div>
            ) : (
              <div className="list installer-list market-catalog-list">
                {filteredCatalog.map((item) => {
                  const activeTask = findActiveMarketTask(item.rel_path)
                  const readyCached = findCachedForCatalog(item.rel_path)
                  const isPartial = !readyCached && hasPartialForCatalog(item.rel_path)
                  const spaceShort = !readyCached && !activeTask && item.size > 0 && freeDiskGB > 0 && freeDiskGB * 1e9 < item.size * 1.05
                  const hasVerify = !!(item.checksum || item.checksum_url)

                  return (
                    <div className="row installer-row market-catalog-row" key={item.id}>
                      <span className={`market-distro-tile ${distroColorClass(item.distro)}`}>
                        {distroMonogram(item.distro)}
                      </span>
                      <div className="row-main">
                        <div className="row-title">
                          <span>{item.title}</span>
                          {item.recommended && <span className="badge badge-accent">{tr('imgMarketRecommended')}</span>}
                          {item.edition && <span className="badge">{item.edition}</span>}
                          <span className="badge mono">{item.arch}</span>
                          {hasVerify && (
                            <span className="badge badge-ok market-verify-badge">
                              <ShieldCheck size={11} aria-hidden="true" />
                              {item.checksum_url || item.checksum_algo === 'sha256' ? 'SHA-256' : 'MD5'}
                            </span>
                          )}
                          {readyCached && <span className="badge badge-ok">{tr('installersDownloaded')}</span>}
                        </div>
                        {activeTask ? renderProgress(activeTask) : (
                          <>
                            <div className="row-sub">
                              {item.size > 0 ? gb(item.size) : tr('imgMarketSizeUnknown')}
                              {item.posted ? ` · ${item.posted}` : ''}
                              {' · '}{tr('imgMarketOfficialSource')}
                              {spaceShort && (
                                <span className="warn-text">
                                  {' · '}{tr('installersNoSpace', { need: Math.ceil((item.size * 1.05) / 1e9), free: freeDiskGB.toFixed(0) })}
                                </span>
                              )}
                            </div>
                            <div className="row-sub mono market-relpath" title={item.rel_path}>
                              {tr('imgMarketLayerPath', { rel: item.rel_path })}
                            </div>
                          </>
                        )}
                      </div>
                      <div className="row-right">
                        {activeTask ? (
                          <div className="hstack">
                            <span className="badge badge-accent installer-active-status" role="status">
                              <LoaderCircle size={12} className="spin" aria-hidden="true" />
                              <span>
                                {activeTask.percent >= 0
                                  ? tr('installersDownloadingPct', { p: Math.floor(activeTask.percent) })
                                  : tr('installersDownloading')}
                              </span>
                            </span>
                            <IconButton
                              small
                              label={tr('imgMarketPauseDownload')}
                              icon={<Pause size={14} />}
                              onClick={() => cancelTask(activeTask)}
                            />
                          </div>
                        ) : readyCached && onCreateWithMarketImage ? (
                          <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreateWithMarketImage(readyCached)}>
                            {tr('imgMarketCreateVM')}
                          </Button>
                        ) : (
                          <Button
                            icon={<Download size={14} />}
                            disabled={spaceShort}
                            onClick={() => downloadMarketItem(item)}
                          >
                            {isPartial ? tr('installersResume') : tr('installersDownload')}
                          </Button>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}
    </div>
  )
}

import {
  AlertTriangle,
  Check,
  ChevronDown,
  Clock,
  Download,
  FolderOpen,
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
  findActiveCachedTask,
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

// reims-util creates the whole image as soon as a download starts (19.7 GB for an
// 18.4 GB release, measured 2026-11-28): reserve 10% over the release size.
const needBytes = (r: Release) => r.size * 1.1

type ReleaseGroup = { key: string; title: string; major: number | null; releases: Release[] }

type DownloadedRow = {
  key: string
  title: string
  version: string
  kind: CachedInstaller['kind']
  cached?: CachedInstaller
  active: ActiveInstallerMatch | null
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
  { id: 'android-x86', label: 'Android-x86' },
] as const

function distroColorClass(distro: string): string {
  switch (distro) {
    case 'ubuntu': return 'distro-ubuntu'
    case 'debian': return 'distro-debian'
    case 'fedora': return 'distro-fedora'
    case 'opensuse': return 'distro-opensuse'
    case 'bliss-os': return 'distro-bliss'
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
    case 'android-x86': return 'Ax'
    default: return 'OS'
  }
}

/** Multi-OS Image Market: macOS (Apple official), Linux (Debian/Ubuntu/Fedora/openSUSE), and Android (Bliss OS/Android-x86). */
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
    if (activeOS === 'macos') {
      loadReleases()
    } else {
      loadMarketCatalog(true)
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

  // ── Tab counters ───────────────────────────────────────────────────────────
  const macCachedCount = (cachedMac ?? []).filter((c) => !c.partial).length
  const linuxCachedList = useMemo(() => (cachedOS ?? []).filter((c) => c.os_kind === 'linux'), [cachedOS])
  const androidCachedList = useMemo(() => (cachedOS ?? []).filter((c) => c.os_kind === 'android'), [cachedOS])
  const linuxCachedCount = linuxCachedList.filter((c) => !c.partial).length
  const androidCachedCount = androidCachedList.filter((c) => !c.partial).length

  // ── macOS derived rows ─────────────────────────────────────────────────────
  const spaceShortMac = (r: Release) => !downloadedMac(r.version) && !activeForRelease(r.version) && freeDiskGB > 0 && freeDiskGB * 1e9 < needBytes(r)

  const releaseAction = (r: Release) => {
    const active = activeForRelease(r.version)
    if (active) {
      const task = active.primary
      const queued = taskInstallerPhase(task) === 'queued'
      if (queued) {
        return <span className="badge" role="status">{tr('installersQueued')}</span>
      }
      return (
        <span className="badge badge-accent installer-active-status" role="status">
          <LoaderCircle size={12} className="spin" aria-hidden="true" />
          <span>
            {task.percent >= 0
              ? tr('installersDownloadingPct', { p: Math.floor(task.percent) })
              : tr('installersDownloading')}
          </span>
        </span>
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

  const matchedTaskIDs = new Set<string>()
  const cachedMacRows: DownloadedRow[] = (cachedMac ?? []).map((c) => {
    const active = findActiveCachedTask(activeInstallerTasks, c)
    if (active) {
      for (const id of active.matchedIDs) matchedTaskIDs.add(id)
    }
    return {
      key: c.name,
      title: c.title ?? c.name,
      version: c.version ?? '',
      kind: c.kind,
      cached: c,
      active,
    }
  })

  const virtualMacRows: DownloadedRow[] = groupUnmatchedInstallerTasks(activeInstallerTasks, matchedTaskIDs).map((active) => {
    const task = active.primary
    const kind = taskInstallerKind(task) || 'offline'
    const version = taskInstallerVersion(task)
    if (kind === 'offline') {
      const rel = (releases ?? []).find((r) => r.version.toLowerCase() === version.toLowerCase())
      return {
        key: `active-${taskInstallerKey(task) || task.id}`,
        title: rel?.title ?? 'macOS',
        version: rel?.version ?? version,
        kind: 'offline',
        active,
      }
    }
    return {
      key: `active-${taskInstallerKey(task) || task.id}`,
      title: formatOnlineTitle(version),
      version: '',
      kind: 'online',
      active,
    }
  })

  const rowPriority = (row: DownloadedRow) => {
    if (!row.active) return 2
    return taskInstallerPhase(row.active.primary) === 'queued' ? 1 : 0
  }
  const downloadedMacRows = [...virtualMacRows, ...cachedMacRows].sort((a, b) => rowPriority(a) - rowPriority(b))
  const macGroups = groupReleases(releases ?? [])

  // ── Linux / Android filtered catalog & active rows ─────────────────────────
  const currentOSCached = activeOS === 'linux' ? linuxCachedList : androidCachedList
  const currentOSActiveTasks = activeMarketTasks.filter((tk) => tk.installer_kind === activeOS)
  const activeCachedRelSet = new Set(currentOSCached.map((c) => c.rel_path.replace(/\.part$/i, '').toLowerCase()))
  const unmatchedOSActiveTasks = currentOSActiveTasks.filter(
    (tk) => !activeCachedRelSet.has((tk.installer_version ?? '').toLowerCase())
  )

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
      : new Set(['bliss-os', 'android-x86'])
    return Object.keys(catalog.errors).filter((d) => wanted.has(d))
  }, [catalog, activeOS])

  const distroPills = activeOS === 'linux' ? LINUX_DISTROS : ANDROID_DISTROS

  return (
    <div className="studio-page market-page">
      {/* Header + OS Tabs */}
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
            <span className="fleet-os-count mono tnum">{androidCachedCount}</span>
          </button>
        </div>

        <div className="fleet-head-actions">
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

      {/* ── macOS Tab ─────────────────────────────────────────────────────── */}
      {activeOS === 'macos' && (
        <div className="market-body">
          {(cachedMac === null || downloadedMacRows.length > 0) && (
            <section className="section">
              <div className="section-title">
                <span>{tr('imgMarketCachedTitle')}</span>
                {downloadedMacRows.length > 0 && <span className="section-count">{downloadedMacRows.length}</span>}
              </div>
              {cachedMac === null && downloadedMacRows.length === 0 ? (
                skeleton(1, tr('imgMarketCachedTitle'))
              ) : (
                <div className="list installer-list">
                  {downloadedMacRows.map((row) => {
                    const c = row.cached
                    const active = row.active
                    const task = active?.primary
                    const queued = !!task && taskInstallerPhase(task) === 'queued'
                    const vmName = task
                      ? (task.vm || (task.kind === 'vm-create' || task.kind === 'recovery-download' ? task.subject : ''))
                      : ''
                    const waitingVMs = active?.waitingVMs ?? []
                    const stop = task ? taskStopAction(locale, task) : null
                    return (
                      <div className="row installer-row" key={row.key} title={c?.path ?? row.title}>
                        <span className="installer-art">
                          <VersionArt shape="tile" major={macOSMajor(row.version, row.title)} name={row.title} />
                        </span>
                        <div className="row-main">
                          <div className="row-title">
                            <span>{row.title}{row.version ? ` ${row.version}` : ''}</span>
                            {!task && c?.kind === 'offline' && !c.partial && <span className="badge badge-ok">{tr('installersKindOffline')}</span>}
                            {(!task && c?.kind === 'online' && !c.partial) || (task && row.kind === 'online')
                              ? <span className="badge">{tr('installersKindOnline')}</span>
                              : null}
                            {c?.partial && !task && <span className="badge badge-warn">{tr('installersPartial')}</span>}
                            {task && vmName && (
                              <span className={`badge ${queued ? '' : 'badge-accent'}`}>
                                {tr(queued ? 'installersQueuedForVM' : 'installersDownloadingForVM', { vm: vmName })}
                              </span>
                            )}
                            {task && !vmName && waitingVMs.length > 0 && (
                              <span className="badge badge-accent">
                                {tr('installersWaitingVM', { vm: waitingVMs.join(', ') })}
                              </span>
                            )}
                            {task && !vmName && queued && (
                              <span className="badge">{tr('installersQueued')}</span>
                            )}
                          </div>
                          {task ? renderProgress(task) : c ? (
                            <div className="row-sub mono">
                              {gb(c.bytes)}{c.build ? ` · ${c.build}` : ''} · macos/{c.name}
                            </div>
                          ) : null}
                        </div>
                        <div className="row-right">
                          {task && stop ? (
                            <IconButton
                              small
                              label={stop.label}
                              icon={stop.kind === 'pause' ? <Pause size={14} /> : <X size={14} />}
                              onClick={() => cancelTask(task)}
                            />
                          ) : c && c.partial && c.version && c.kind === 'offline' ? (
                            <Button icon={<Download size={14} />} onClick={() => downloadMac(c.version!)}>
                              {tr('installersResume')}
                            </Button>
                          ) : c && !c.partial && (c.kind === 'offline' || c.kind === 'online') ? (
                            <Button variant="primary" icon={<Plus size={14} />} onClick={() => onCreateWithInstaller(c)}>
                              {tr('imgMarketCreateVM')}
                            </Button>
                          ) : null}
                          {c && !task && (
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
          )}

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
              <div className="list installer-list">
                {macGroups.map((group) => {
                  const latest = group.releases[0]
                  const older = group.releases.slice(1)
                  const olderDownloaded = older.filter((r) => !!downloadedMac(r.version)).length
                  const olderActive = older.some((r) => !!activeForRelease(r.version))
                  return (
                    <div className="installer-group" key={group.key}>
                      <div className="row installer-row">
                        <span className="installer-art">
                          <VersionArt shape="tile" major={group.major} name={group.title} />
                        </span>
                        <div className="row-main">
                          <div className="row-title">
                            <span>{latest.title} {latest.version}</span>
                            <span className="badge mono">{latest.build}</span>
                            {downloadedMac(latest.version) && <span className="badge badge-ok">{tr('installersDownloaded')}</span>}
                          </div>
                          {releaseMeta(latest)}
                        </div>
                        <div className="row-right">{releaseAction(latest)}</div>
                      </div>
                      {older.length > 0 && (
                        <details className="installer-older" open={olderActive || undefined}>
                          <summary className="installer-older-toggle">
                            <ChevronDown size={14} className="installer-older-chev" aria-hidden="true" />
                            <span>{tr('installersOlder', { count: older.length })}</span>
                            {olderDownloaded > 0 && (
                              <span className="badge badge-ok">
                                <Check size={11} aria-hidden="true" /> {olderDownloaded}
                              </span>
                            )}
                          </summary>
                          <div className="installer-older-list">
                            {older.map((r) => (
                              <div className="row installer-row installer-older-row" key={r.product}>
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
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}

      {/* ── Linux & Android Tabs ──────────────────────────────────────────── */}
      {activeOS !== 'macos' && (
        <div className="market-body">
          {/* Cached & Active Downloads for this OS */}
          {(currentOSCached.length > 0 || unmatchedOSActiveTasks.length > 0) && (
            <section className="section">
              <div className="section-title">
                <span>{tr('imgMarketCachedTitle')}</span>
                <span className="section-count">{currentOSCached.length + unmatchedOSActiveTasks.length}</span>
              </div>
              <div className="list installer-list">
                {unmatchedOSActiveTasks.map((tk) => (
                  <div className="row installer-row" key={tk.id}>
                    <span className={`market-distro-tile ${activeOS === 'android' ? 'distro-bliss' : 'distro-ubuntu'}`}>
                      {activeOS === 'android' ? <Smartphone size={16} /> : <Terminal size={16} />}
                    </span>
                    <div className="row-main">
                      <div className="row-title">
                        <span>{tk.subject}</span>
                        <span className="badge badge-accent">{tr('installersDownloading')}</span>
                      </div>
                      {renderProgress(tk)}
                    </div>
                    <div className="row-right">
                      <IconButton
                        small
                        label={tr('imgMarketPauseDownload')}
                        icon={<Pause size={14} />}
                        onClick={() => cancelTask(tk)}
                      />
                    </div>
                  </div>
                ))}

                {currentOSCached.map((c) => {
                  const activeTask = findActiveMarketTask(c.rel_path)
                  const delKey = `os:${c.rel_path}`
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
                          {c.partial && !activeTask && <span className="badge badge-warn">{tr('installersPartial')}</span>}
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
            </section>
          )}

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

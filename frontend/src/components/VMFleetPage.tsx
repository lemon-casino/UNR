import * as Ctx from '@radix-ui/react-context-menu'
import * as Menu from '@radix-ui/react-dropdown-menu'
import {
  AppWindow,
  ArrowUpDown,
  Camera,
  CopyPlus,
  Cpu,
  Disc,
  Ellipsis,
  FolderOpen,
  HardDrive,
  LayoutGrid,
  List,
  Maximize2,
  Monitor,
  Pause,
  Pin,
  PinOff,
  Play,
  Plus,
  Power,
  RotateCw,
  Search,
  Settings,
  Smartphone,
  Square,
  Terminal,
  Trash,
  Upload,
  X,
} from 'lucide-react'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import { I18nKey, localeDir, t } from '../i18n'
import { hasVisibleDialog } from '../lib/dialogState'
import { formatBytes, formatMemory, formatUptime } from '../lib/format'
import { macOSMajor } from '../lib/macosRelease'
import { DriverSummary, Locale, VMSummary, VMThumbnail } from '../types'
import { Button, IconButton, StatusShape, Tip, statusKind } from '../ui/controls'
import { api } from '../wails'
import { VersionArt } from './VersionArt'
import { VMAction } from './VMPage'

const VIEW_MODE_KEY = 'lemon-unr-fleet-view'

type StateFilter = 'all' | 'running' | 'stopped' | 'suspended'
type ViewMode = 'cards' | 'table'
type SortKey = 'name' | 'state' | 'os' | 'memory'

export interface VMFleetPageProps {
  locale: Locale
  summaries: VMSummary[]
  drivers: DriverSummary[]
  creatingVMs: { name: string; percent: number }[]
  transitions: Record<string, string>
  busyActions: Record<string, VMAction>
  canSuspend: boolean
  pinnedVMs: string[]
  onTogglePinVM: (name: string) => void
  onSelectVM: (name: string) => void
  onNewVM: () => void
  onImportVM: () => void
  onAction: (name: string, action: VMAction | 'settings') => void
}

function normalizeOSKind(raw?: string, driverID?: string): string {
  const k = (raw || '').trim().toLowerCase()
  if (k) return k
  if (!driverID || driverID === 'builtin.driver.reims-macos') return 'macos'
  if (driverID.includes('linux')) return 'linux'
  if (driverID.includes('android')) return 'android'
  return 'other'
}

function osLabel(kind: string): string {
  switch (kind) {
    case 'macos': return 'macOS'
    case 'linux': return 'Linux'
    case 'android': return 'Android'
    default: return kind.toUpperCase()
  }
}

function osIcon(kind: string, size = 14): React.ReactNode {
  switch (kind) {
    case 'macos': return <Monitor size={size} aria-hidden="true" />
    case 'linux': return <Terminal size={size} aria-hidden="true" />
    case 'android': return <Smartphone size={size} aria-hidden="true" />
    default: return <Cpu size={size} aria-hidden="true" />
  }
}

function graphicsTag(gfx: string | undefined, osKind: string): string {
  const g = (gfx || '').toLowerCase()
  if (osKind === 'macos') {
    if (g === 'vmware-svga') return 'VMware SVGA'
    return 'reims-vgpu'
  }
  if (g === 'venus') return 'VirtIO Venus'
  if (g === 'virgl') return 'VirtIO VirGL'
  if (g === 'safe2d') return 'VirtIO 2D'
  return gfx || 'VirtIO'
}

function isPortraitRes(res?: string): boolean {
  if (!res) return false
  const m = /^(\d+)\s*[x×]\s*(\d+)$/i.exec(res.trim())
  if (!m) return false
  return Number(m[2]) > Number(m[1])
}

/** Single VM card with IntersectionObserver-gated thumbnail polling. */
const VMCard: React.FC<{
  locale: Locale
  vm: VMSummary
  state: string
  busyAction?: VMAction
  canSuspend: boolean
  pinned: boolean
  onTogglePin: () => void
  onOpen: () => void
  onAction: (action: VMAction | 'settings') => void
}> = ({ locale, vm, state, busyAction, canSuspend, pinned, onTogglePin, onOpen, onAction }) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const cardRef = useRef<HTMLDivElement>(null)
  const ctxOpenedByPointerRef = useRef(false)
  const [visible, setVisible] = useState(false)
  const [thumb, setThumb] = useState<VMThumbnail | null>(null)

  const osKind = normalizeOSKind(vm.os_kind, vm.driver_id)
  const isMac = osKind === 'macos'
  const running = state === 'running'
  const paused = state === 'paused'
  const stopped = state === 'stopped'
  const suspended = state === 'suspended'
  const transitioning = state === 'starting' || state === 'stopping' || state === 'suspending' || state === 'resuming'
  const busy = !!busyAction
  const vmCanSuspend = isMac ? canSuspend : (vm.capabilities ?? []).includes('suspend')
  const hasGuestTools = isMac || (vm.capabilities ?? []).includes('guest_tools')
  const label = vm.display_name || vm.name
  const major = isMac ? macOSMajor(vm.macos_release, vm.name, vm.display_name) : null
  const portrait = isPortraitRes(vm.resolution)

  useEffect(() => {
    const el = cardRef.current
    if (!el || typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    const io = new IntersectionObserver(
      (entries) => { setVisible(entries.some((e) => e.isIntersecting)) },
      { rootMargin: '120px' },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [])

  useEffect(() => {
    if (!visible) return
    let alive = true
    const fetchThumb = () => {
      if (document.hidden) return
      api.GetVMThumbnail(vm.name)
        .then((th) => { if (alive && th && th.data_url) setThumb(th) })
        .catch(() => {})
    }
    fetchThumb()
    if (!running) return () => { alive = false }
    // Stagger polling slightly by VM name hash so running cards don't stampede QMP together.
    const jitter = (vm.name.split('').reduce((a, c) => a + c.charCodeAt(0), 0) % 5) * 350
    const timer = window.setInterval(fetchThumb, 4200 + jitter)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [visible, running, vm.name, state])

  const renderMenuItems = (isCtx: boolean) => {
    const Item = isCtx ? Ctx.Item : Menu.Item
    const Sep = isCtx ? Ctx.Separator : Menu.Separator
    return (
      <>
        {paused && (
          <>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('unpause')}>
              <Play size={14} /> {tr('unpause')}
            </Item>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('focus')}>
              <AppWindow size={14} /> {tr('showWindow')}
            </Item>
            <Item className="menu-item danger" disabled={busyAction === 'forceStop'} onSelect={() => onAction('forceStop')}>
              <Power size={14} /> {tr('forceStop')}
            </Item>
            <Sep className="menu-sep" />
          </>
        )}
        {running && (
          <>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('focus')}>
              <AppWindow size={14} /> {tr('showWindow')}
            </Item>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('pause')}>
              <Pause size={14} /> {tr('pause')}
            </Item>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('fullscreen')}>
              <Maximize2 size={14} /> {tr('toggleFullscreen')}
            </Item>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('screenshot')}>
              <Camera size={14} /> {tr('copyScreenshot')}
            </Item>
            <Item className="menu-item" disabled={busy} onSelect={() => onAction('restart')}>
              <RotateCw size={14} /> {tr('restart')}
            </Item>
            <Item className="menu-item danger" disabled={busyAction === 'forceStop'} onSelect={() => onAction('forceStop')}>
              <Power size={14} /> {tr('forceStop')}
            </Item>
            <Sep className="menu-sep" />
          </>
        )}
        {suspended && (
          <>
            <Item className="menu-item danger" disabled={busy} onSelect={() => onAction('discardSuspend')}>
              <Power size={14} /> {tr('discardSuspend')}
            </Item>
            <Sep className="menu-sep" />
          </>
        )}
        <Item className="menu-item" onSelect={onTogglePin}>
          {pinned ? <PinOff size={14} /> : <Pin size={14} />}
          {tr(pinned ? 'navUnpinVM' : 'navPinVM')}
        </Item>
        {hasGuestTools && (
          <Item className="menu-item" onSelect={() => onAction('openSharedFolder')}>
            <FolderOpen size={14} /> {tr('openSharedFolder')}
          </Item>
        )}
        {stopped && (
          <Item className="menu-item" disabled={busy} onSelect={() => onAction('cloneVM')}>
            <CopyPlus size={14} /> {tr('cloneVM')}
          </Item>
        )}
        <Item className="menu-item" onSelect={() => onAction('openFolder')}>
          <FolderOpen size={14} /> {tr('openFolder')}
        </Item>
        <Sep className="menu-sep" />
        <Item className="menu-item danger" disabled={busy || running || paused || suspended || transitioning} onSelect={() => onAction('delete')}>
          <Trash size={14} /> {tr('delete')}
        </Item>
      </>
    )
  }

  const cardInner = (
    <article
      ref={cardRef}
      className={`fleet-card fleet-card-${osKind}${running ? ' is-running' : ''}`}
      data-vm-state={state}
    >
      <div className="fleet-card-accent" aria-hidden="true" />

      {/* Live / Cached Preview Canvas */}
      <div
        className={`fleet-card-preview${portrait ? ' is-portrait' : ''}`}
        onClick={onOpen}
        role="button"
        tabIndex={0}
        onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onOpen() } }}
        aria-label={label}
      >
        {thumb?.data_url ? (
          <img className="fleet-preview-img" src={thumb.data_url} alt="" draggable={false} />
        ) : (
          <div className="fleet-preview-placeholder">
            <VersionArt shape="tile" major={major} osKind={osKind} name={label} />
          </div>
        )}

        <div className="fleet-preview-scrim" aria-hidden="true" />

        <div className="fleet-preview-badges">
          <span className={`fleet-preview-state${running ? ' is-live' : (suspended || paused) ? ' is-suspended' : ''}`}>
            <span className="fleet-preview-dot" aria-hidden="true" />
            {running ? tr('fleetLiveBadge') : tr(`state_${state}` as I18nKey)}
          </span>
          {(running || paused) && (vm.pid ?? 0) > 0 && (
            <span className="fleet-preview-pid mono tnum">PID {vm.pid}</span>
          )}
        </div>

        <button
          type="button"
          className={`fleet-preview-cta${running ? ' is-live' : ''}`}
          disabled={busy || transitioning || (suspended && !vmCanSuspend)}
          onClick={(e) => {
            e.stopPropagation()
            if (running) onAction('focus')
            else if (paused) onAction('unpause')
            else if (suspended) onAction('resume')
            else onAction('start')
          }}
        >
          {running ? (
            <>
              <AppWindow size={13} aria-hidden="true" />
              <span>{tr('showWindow')}</span>
            </>
          ) : paused ? (
            <>
              <Play size={13} aria-hidden="true" />
              <span>{tr('unpause')}</span>
            </>
          ) : suspended ? (
            <>
              <Play size={13} aria-hidden="true" />
              <span>{tr('resume')}</span>
            </>
          ) : (
            <>
              <Play size={13} aria-hidden="true" />
              <span>{tr('start')}</span>
            </>
          )}
        </button>
      </div>

      {/* Card Body */}
      <div className="fleet-card-body">
        <div className="fleet-card-head">
          <button type="button" className="fleet-card-title-btn" onClick={onOpen}>
            <span className="fleet-card-art">
              <VersionArt shape="tile" major={major} osKind={osKind} name={label} />
            </span>
            <span className="fleet-card-title-copy">
              <span className="fleet-card-name">
                <StatusShape kind={statusKind(state)} />
                <span className="fleet-card-name-text">{label}</span>
              </span>
              {label !== vm.name && (
                <span className="fleet-card-sub mono">{vm.name}</span>
              )}
            </span>
          </button>

          <div className="fleet-card-head-right">
            <Tip label={tr(pinned ? 'navUnpinVM' : 'navPinVM')}>
              <button
                type="button"
                className={`fleet-pin-btn${pinned ? ' is-pinned' : ''}`}
                aria-label={tr(pinned ? 'navUnpinVM' : 'navPinVM')}
                onClick={onTogglePin}
              >
                <Pin size={12} aria-hidden="true" />
              </button>
            </Tip>
            <span className={`fleet-state-pill is-${statusKind(state)}`}>
              {tr(`state_${state}` as I18nKey)}
            </span>
          </div>
        </div>

        {/* Row 1: Compute & Live Telemetry Pills */}
        <div className="fleet-pills">
          <span className={`fleet-pill pill-os-${osKind}`}>
            {osIcon(osKind, 11)}
            <span>{osLabel(osKind)}</span>
          </span>
          {vm.cpus > 0 && (
            <span className="fleet-pill pill-neutral mono tnum">
              {vm.cpus} vCPU{vm.memory ? ` · ${formatMemory(vm.memory, locale)}` : ''}
            </span>
          )}
          {vm.disk_size && (
            <span className="fleet-pill pill-neutral mono tnum">
              <HardDrive size={11} aria-hidden="true" />
              {vm.disk_size}
            </span>
          )}
          {(running || paused) && (vm.memory_rss_bytes ?? 0) > 0 && (
            <span className="fleet-pill pill-emerald mono tnum">
              {(vm.cpu_percent ?? 0).toFixed(0)}% · {formatBytes(vm.memory_rss_bytes ?? 0, locale)}
            </span>
          )}
        </div>

        {/* Row 2: Graphics, Firmware, Display & Access (Human-readable, max 4–5 pills) */}
        <div className="fleet-pills">
          <span className="fleet-pill pill-cyan">{graphicsTag(vm.graphics, osKind)}</span>
          {vm.firmware && (
            <span className="fleet-pill pill-violet">
              {vm.firmware === 'opencore' ? 'OpenCore' : vm.firmware.toUpperCase()}
            </span>
          )}
          {vm.resolution && (
            <span className="fleet-pill pill-neutral mono tnum">
              {vm.resolution.replace('x', '×')}
            </span>
          )}
          {(vm.ssh_port ?? 0) > 0 && (
            <span className="fleet-pill pill-amber mono tnum">SSH {vm.ssh_port}</span>
          )}
          {(vm.adb_port ?? 0) > 0 && (
            <span className="fleet-pill pill-emerald mono tnum">ADB {vm.adb_port}</span>
          )}
          {vm.has_installer && (
            <span className="fleet-pill pill-amber">
              <Disc size={11} aria-hidden="true" />
              {tr('fleetInstallerBadge')}
            </span>
          )}
          {(vm.pending_count ?? 0) > 0 && (
            <span className="fleet-pill pill-rose">
              {tr('fleetPendingBadge', { n: vm.pending_count ?? 0 })}
            </span>
          )}
        </div>

        {/* Footer Quick Actions */}
        <div className="fleet-card-footer">
          {running ? (
            <>
              <button
                type="button"
                className="fleet-act-btn"
                disabled={busy}
                onClick={() => onAction('pause')}
              >
                <Pause size={12} aria-hidden="true" />
                <span>{tr('pause')}</span>
              </button>
              <button
                type="button"
                className="fleet-act-btn is-warn"
                disabled={busy}
                onClick={() => onAction('stop')}
              >
                <Square size={12} aria-hidden="true" />
                <span>{tr('stop')}</span>
              </button>
            </>
          ) : paused ? (
            <>
              <button
                type="button"
                className="fleet-act-btn is-primary"
                disabled={busy}
                onClick={() => onAction('unpause')}
              >
                <Play size={12} aria-hidden="true" />
                <span>{tr('unpause')}</span>
              </button>
              <button
                type="button"
                className="fleet-act-btn is-warn"
                disabled={busy}
                onClick={() => onAction('stop')}
              >
                <Square size={12} aria-hidden="true" />
                <span>{tr('stop')}</span>
              </button>
            </>
          ) : suspended ? (
            <button
              type="button"
              className="fleet-act-btn is-primary"
              disabled={busy || !vmCanSuspend}
              onClick={() => onAction('resume')}
            >
              <Play size={12} aria-hidden="true" />
              <span>{tr('resume')}</span>
            </button>
          ) : (
            <button
              type="button"
              className="fleet-act-btn is-primary"
              disabled={busy || transitioning}
              onClick={() => onAction('start')}
            >
              <Play size={12} aria-hidden="true" />
              <span>{tr('start')}</span>
            </button>
          )}

          <button
            type="button"
            className="fleet-act-btn"
            disabled={suspended || transitioning}
            onClick={() => onAction('settings')}
          >
            <Settings size={12} aria-hidden="true" />
            <span>{tr('settings')}</span>
          </button>

          <button type="button" className="fleet-act-btn" onClick={onOpen}>
            <span>{tr('fleetDetail')}</span>
          </button>

          <div className="spacer" />

          <Menu.Root dir={localeDir(locale)}>
            <Menu.Trigger asChild>
              <button type="button" className="fleet-act-icon" aria-label={tr('more')}>
                <Ellipsis size={14} aria-hidden="true" />
              </button>
            </Menu.Trigger>
            <Menu.Portal>
              <Menu.Content className="menu" align="end" sideOffset={6} collisionPadding={10}>
                {renderMenuItems(false)}
              </Menu.Content>
            </Menu.Portal>
          </Menu.Root>
        </div>
      </div>
    </article>
  )

  return (
    <Ctx.Root dir={localeDir(locale)}>
      <Ctx.Trigger
        asChild
        onContextMenu={(e) => {
          ctxOpenedByPointerRef.current = e.button === 2 && (e.clientX !== 0 || e.clientY !== 0)
        }}
      >
        {cardInner}
      </Ctx.Trigger>
      <Ctx.Portal>
        <Ctx.Content
          className="menu"
          onCloseAutoFocus={(e) => {
            if (ctxOpenedByPointerRef.current || hasVisibleDialog()) e.preventDefault()
          }}
        >
          {renderMenuItems(true)}
        </Ctx.Content>
      </Ctx.Portal>
    </Ctx.Root>
  )
}

export const VMFleetPage: React.FC<VMFleetPageProps> = ({
  locale,
  summaries,
  drivers,
  creatingVMs,
  transitions,
  busyActions,
  canSuspend,
  pinnedVMs,
  onTogglePinVM,
  onSelectVM,
  onNewVM,
  onImportVM,
  onAction,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [osFilter, setOsFilter] = useState<string>('all')
  const [stateFilter, setStateFilter] = useState<StateFilter>('all')
  const [query, setQuery] = useState('')
  const [viewMode, setViewMode] = useState<ViewMode>(() => {
    try {
      return localStorage.getItem(VIEW_MODE_KEY) === 'table' ? 'table' : 'cards'
    } catch {
      return 'cards'
    }
  })
  const [sortKey, setSortKey] = useState<SortKey>('state')
  const [sortAsc, setSortAsc] = useState(true)

  const setView = (mode: ViewMode) => {
    setViewMode(mode)
    try { localStorage.setItem(VIEW_MODE_KEY, mode) } catch {}
  }

  // Build OS tabs STRICTLY from actually registered drivers + existing VMs.
  // Unintegrated platforms (e.g. Windows until wired) never appear as empty tabs.
  const availableOS = useMemo(() => {
    const order = ['macos', 'linux', 'android']
    const set = new Set<string>()
    for (const d of drivers) {
      if (d.id === 'builtin.driver.reims-macos') set.add('macos')
      else if (d.id.includes('linux')) set.add('linux')
      else if (d.id.includes('android')) set.add('android')
    }
    for (const s of summaries) {
      set.add(normalizeOSKind(s.os_kind, s.driver_id))
    }
    if (set.size === 0) {
      set.add('macos')
      set.add('linux')
      set.add('android')
    }
    return [...set].sort((a, b) => {
      const ia = order.indexOf(a)
      const ib = order.indexOf(b)
      if (ia >= 0 && ib >= 0) return ia - ib
      if (ia >= 0) return -1
      if (ib >= 0) return 1
      return a.localeCompare(b)
    })
  }, [drivers, summaries])

  const countsByOS = useMemo(() => {
    const map: Record<string, number> = {}
    for (const s of summaries) {
      const k = normalizeOSKind(s.os_kind, s.driver_id)
      map[k] = (map[k] ?? 0) + 1
    }
    return map
  }, [summaries])

  const pinnedSet = useMemo(() => new Set(pinnedVMs), [pinnedVMs])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = summaries.filter((vm) => {
      const osKind = normalizeOSKind(vm.os_kind, vm.driver_id)
      const st = transitions[vm.name] ?? vm.state
      if (osFilter !== 'all' && osKind !== osFilter) return false
      if (stateFilter === 'running' && st !== 'running' && st !== 'paused' && st !== 'starting') return false
      if (stateFilter === 'stopped' && st !== 'stopped') return false
      if (stateFilter === 'suspended' && st !== 'suspended' && st !== 'paused') return false
      if (q) {
        const hay = `${vm.name} ${vm.display_name || ''} ${osKind} ${vm.graphics || ''} ${vm.resolution || ''} ${vm.ssh_port || ''} ${vm.adb_port || ''}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })

    const rankState = (st: string) => (st === 'running' ? 0 : st === 'paused' || st === 'starting' || st === 'resuming' ? 1 : st === 'suspended' ? 2 : 3)
    const dir = sortAsc ? 1 : -1
    return [...list].sort((a, b) => {
      const sa = transitions[a.name] ?? a.state
      const sb = transitions[b.name] ?? b.state
      if (sortKey === 'state') {
        const r = rankState(sa) - rankState(sb)
        if (r !== 0) return r * dir
      } else if (sortKey === 'os') {
        const r = normalizeOSKind(a.os_kind, a.driver_id).localeCompare(normalizeOSKind(b.os_kind, b.driver_id))
        if (r !== 0) return r * dir
      } else if (sortKey === 'memory') {
        const ma = parseInt(a.memory || '0', 10) || 0
        const mb = parseInt(b.memory || '0', 10) || 0
        if (ma !== mb) return (mb - ma) * dir
      }
      return (a.display_name || a.name).localeCompare(b.display_name || b.name) * dir
    })
  }, [summaries, transitions, osFilter, stateFilter, query, sortKey, sortAsc])

  const toggleSort = (k: SortKey) => {
    if (sortKey === k) setSortAsc((v) => !v)
    else {
      setSortKey(k)
      setSortAsc(true)
    }
  }

  const resetFilters = () => {
    setOsFilter('all')
    setStateFilter('all')
    setQuery('')
  }

  return (
    <div className="studio-page fleet-page">
      {/* Row 1: Dynamic OS Tabs + Primary Creation Actions */}
      <div className="fleet-head-row">
        <div className="fleet-os-tabs" role="tablist" aria-label={tr('fleetAllSystems')}>
          <button
            type="button"
            role="tab"
            aria-selected={osFilter === 'all'}
            className={`fleet-os-tab${osFilter === 'all' ? ' is-active is-all' : ''}`}
            onClick={() => setOsFilter('all')}
          >
            <LayoutGrid size={13} aria-hidden="true" />
            <span>{tr('fleetAllSystems')}</span>
            <span className="fleet-os-count mono tnum">{summaries.length}</span>
          </button>
          {availableOS.map((kind) => (
            <button
              key={kind}
              type="button"
              role="tab"
              aria-selected={osFilter === kind}
              className={`fleet-os-tab fleet-os-tab-${kind}${osFilter === kind ? ' is-active' : ''}`}
              onClick={() => setOsFilter(kind)}
            >
              {osIcon(kind, 13)}
              <span>{osLabel(kind)}</span>
              <span className="fleet-os-count mono tnum">{countsByOS[kind] ?? 0}</span>
            </button>
          ))}
        </div>

        <div className="fleet-head-actions">
          <Button variant="secondary" icon={<Upload size={14} />} onClick={onImportVM}>
            {tr('fleetImportAction')}
          </Button>
          <Button variant="primary" icon={<Plus size={14} />} onClick={onNewVM}>
            {tr('newVM')}
          </Button>
        </div>
      </div>

      {/* Row 2: Search + State Segmented + View Switcher */}
      <div className="fleet-toolbar">
        <div className="fleet-search-box">
          <Search size={14} className="fleet-search-icon" aria-hidden="true" />
          <input
            type="text"
            className="fleet-search-input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={tr('fleetSearchPlaceholder')}
            aria-label={tr('fleetSearchPlaceholder')}
          />
          {query && (
            <button type="button" className="fleet-search-clear" onClick={() => setQuery('')} aria-label={tr('clear')}>
              <X size={12} aria-hidden="true" />
            </button>
          )}
        </div>

        <div className="glass-seg" role="radiogroup" aria-label={tr('fleetColState')}>
          {([
            ['all', tr('fleetFilterAll')],
            ['running', tr('fleetFilterRunning')],
            ['stopped', tr('fleetFilterStopped')],
            ['suspended', tr('fleetFilterSuspended')],
          ] as Array<[StateFilter, string]>).map(([val, lbl]) => (
            <button
              key={val}
              type="button"
              role="radio"
              aria-checked={stateFilter === val}
              className={`glass-seg-btn${stateFilter === val ? ' is-active' : ''}`}
              onClick={() => setStateFilter(val)}
            >
              {lbl}
            </button>
          ))}
        </div>

        <div className="glass-seg" role="radiogroup" aria-label={tr('menuView')}>
          <button
            type="button"
            role="radio"
            aria-checked={viewMode === 'cards'}
            className={`glass-seg-btn${viewMode === 'cards' ? ' is-active' : ''}`}
            onClick={() => setView('cards')}
          >
            <LayoutGrid size={13} aria-hidden="true" />
            <span>{tr('fleetViewCards')}</span>
          </button>
          <button
            type="button"
            role="radio"
            aria-checked={viewMode === 'table'}
            className={`glass-seg-btn${viewMode === 'table' ? ' is-active' : ''}`}
            onClick={() => setView('table')}
          >
            <List size={13} aria-hidden="true" />
            <span>{tr('fleetViewTable')}</span>
          </button>
        </div>

        <div className="spacer" />
        <span className="fleet-count-text mono tnum">
          {tr('fleetCountSummary', { shown: filtered.length, total: summaries.length })}
        </span>
      </div>

      {/* Creating VMs Banner Cards */}
      {creatingVMs.length > 0 && (
        <div className="fleet-creating-strip">
          {creatingVMs.map((c) => (
            <button key={c.name} type="button" className="fleet-creating-pill" onClick={() => onSelectVM(c.name)}>
              <StatusShape kind="busy" />
              <span className="fleet-creating-name">{tr('taskCreate', { name: c.name })}</span>
              {c.percent >= 0 && <span className="mono tnum">{Math.floor(c.percent)}%</span>}
            </button>
          ))}
        </div>
      )}

      {/* Main Fleet Content */}
      {summaries.length === 0 && creatingVMs.length === 0 ? (
        <div className="studio-empty-card">
          <div className="studio-empty-art" aria-hidden="true">
            <span className="studio-empty-orb orb-mac"><Monitor size={20} /></span>
            <span className="studio-empty-orb orb-linux"><Terminal size={20} /></span>
            <span className="studio-empty-orb orb-android"><Smartphone size={20} /></span>
          </div>
          <h2>{tr('fleetEmptyTitle')}</h2>
          <p>{tr('fleetEmptyDesc')}</p>
          <div className="hstack">
            <Button variant="primary" icon={<Plus size={14} />} onClick={onNewVM}>{tr('newVM')}</Button>
            <Button variant="secondary" icon={<Upload size={14} />} onClick={onImportVM}>{tr('fleetImportAction')}</Button>
          </div>
        </div>
      ) : filtered.length === 0 ? (
        <div className="studio-empty-card">
          <h2>{tr('fleetNoMatchTitle')}</h2>
          <p>{tr('fleetNoMatchDesc')}</p>
          <Button variant="secondary" onClick={resetFilters}>{tr('fleetResetFilter')}</Button>
        </div>
      ) : viewMode === 'cards' ? (
        <div className="fleet-grid">
          {filtered.map((vm) => (
            <VMCard
              key={vm.name}
              locale={locale}
              vm={vm}
              state={transitions[vm.name] ?? vm.state}
              busyAction={Object.prototype.hasOwnProperty.call(busyActions, vm.name) ? busyActions[vm.name] : undefined}
              canSuspend={canSuspend}
              pinned={pinnedSet.has(vm.name)}
              onTogglePin={() => onTogglePinVM(vm.name)}
              onOpen={() => onSelectVM(vm.name)}
              onAction={(act) => onAction(vm.name, act)}
            />
          ))}
        </div>
      ) : (
        <div className="studio-card fleet-table-card">
          <table className="fleet-table">
            <thead>
              <tr>
                <th>
                  <button type="button" className="fleet-sort-btn" onClick={() => toggleSort('name')}>
                    {tr('fleetColName')} <ArrowUpDown size={11} aria-hidden="true" />
                  </button>
                </th>
                <th>
                  <button type="button" className="fleet-sort-btn" onClick={() => toggleSort('state')}>
                    {tr('fleetColState')} <ArrowUpDown size={11} aria-hidden="true" />
                  </button>
                </th>
                <th>
                  <button type="button" className="fleet-sort-btn" onClick={() => toggleSort('memory')}>
                    {tr('fleetColSpecs')} <ArrowUpDown size={11} aria-hidden="true" />
                  </button>
                </th>
                <th>{tr('fleetColGraphics')}</th>
                <th>{tr('fleetColRuntime')}</th>
                <th className="fleet-th-actions">{tr('fleetColActions')}</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((vm) => {
                const osKind = normalizeOSKind(vm.os_kind, vm.driver_id)
                const st = transitions[vm.name] ?? vm.state
                const running = st === 'running'
                const paused = st === 'paused'
                const suspended = st === 'suspended'
                const transitioning = st === 'starting' || st === 'stopping' || st === 'suspending' || st === 'resuming'
                const busy = Object.prototype.hasOwnProperty.call(busyActions, vm.name)
                const label = vm.display_name || vm.name
                const major = osKind === 'macos' ? macOSMajor(vm.macos_release, vm.name, vm.display_name) : null
                return (
                  <tr key={vm.name} className="fleet-tr" onClick={() => onSelectVM(vm.name)}>
                    <td>
                      <div className="fleet-td-name">
                        <span className="fleet-card-art">
                          <VersionArt shape="tile" major={major} osKind={osKind} name={label} />
                        </span>
                        <div className="fleet-td-name-copy">
                          <span className="fleet-td-title">{label}</span>
                          <span className={`fleet-pill pill-os-${osKind} fleet-pill-xs`}>
                            {osLabel(osKind)}
                          </span>
                        </div>
                      </div>
                    </td>
                    <td>
                      <span className={`fleet-state-pill is-${statusKind(st)}`}>
                        <StatusShape kind={statusKind(st)} />
                        <span>{tr(`state_${st}` as I18nKey)}</span>
                      </span>
                    </td>
                    <td className="mono tnum">
                      {vm.cpus > 0 ? `${vm.cpus} vCPU` : '—'}
                      {vm.memory ? ` · ${formatMemory(vm.memory, locale)}` : ''}
                      {vm.disk_size ? ` · ${vm.disk_size}` : ''}
                    </td>
                    <td>
                      <div className="fleet-pills">
                        <span className="fleet-pill pill-cyan">{graphicsTag(vm.graphics, osKind)}</span>
                        {vm.resolution && <span className="fleet-pill pill-neutral mono tnum">{vm.resolution.replace('x', '×')}</span>}
                      </div>
                    </td>
                    <td className="mono tnum">
                      {(running || paused) ? (
                        <span className="fleet-live-stat">
                          {(vm.cpu_percent ?? 0).toFixed(0)}%
                          {(vm.memory_rss_bytes ?? 0) > 0 ? ` · ${formatBytes(vm.memory_rss_bytes ?? 0, locale)}` : ''}
                          {(vm.uptime_seconds ?? 0) > 0 ? ` · ${formatUptime(vm.uptime_seconds ?? 0, locale)}` : ''}
                        </span>
                      ) : (vm.ssh_port ?? 0) > 0 ? (
                        `SSH ${vm.ssh_port}`
                      ) : (vm.adb_port ?? 0) > 0 ? (
                        `ADB ${vm.adb_port}`
                      ) : (
                        <span className="muted">—</span>
                      )}
                    </td>
                    <td className="fleet-td-actions" onClick={(e) => e.stopPropagation()}>
                      <div className="fleet-row-acts">
                        {running ? (
                          <>
                            <IconButton small label={tr('showWindow')} icon={<AppWindow size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'focus')} />
                            <IconButton small label={tr('pause')} icon={<Pause size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'pause')} />
                            <IconButton small label={tr('stop')} icon={<Square size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'stop')} />
                          </>
                        ) : paused ? (
                          <>
                            <IconButton small label={tr('unpause')} icon={<Play size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'unpause')} />
                            <IconButton small label={tr('stop')} icon={<Square size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'stop')} />
                          </>
                        ) : suspended ? (
                          <IconButton small label={tr('resume')} icon={<Play size={13} />} disabled={busy} onClick={() => onAction(vm.name, 'resume')} />
                        ) : (
                          <IconButton small label={tr('start')} icon={<Play size={13} />} disabled={busy || transitioning} onClick={() => onAction(vm.name, 'start')} />
                        )}
                        <IconButton small label={tr('settings')} icon={<Settings size={13} />} disabled={suspended || transitioning} onClick={() => onAction(vm.name, 'settings')} />
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

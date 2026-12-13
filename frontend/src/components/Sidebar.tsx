import * as Ctx from '@radix-ui/react-context-menu'
import {
  AppWindow,
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Camera,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  CopyPlus,
  Cpu,
  Download,
  FolderOpen,
  GripVertical,
  LayoutGrid,
  Maximize2,
  Monitor,
  Pause,
  Pin,
  PinOff,
  Play,
  Plus,
  Power,
  Puzzle,
  RotateCcw,
  RotateCw,
  Settings,
  Square,
  Trash,
} from 'lucide-react'
import React, { useEffect, useRef, useState } from 'react'
import { I18nKey, localeDir, t } from '../i18n'
import { hasVisibleDialog } from '../lib/dialogState'
import { Locale, VMListItem } from '../types'
import { IconButton, StatusShape, Tip, statusKind } from '../ui/controls'
import { VersionArt } from './VersionArt'
import { VMAction } from './VMPage'

export const OVERVIEW_ID = '__overview__'
export const FLEET_ID = '__fleet__'
export const HOST_ID = '__host__'
export const INSTALLERS_ID = '__installers__'
export const PLUGINS_ID = '__plugins__'
export const SETTINGS_ID = '__settings__'
export const ABOUT_ID = '__about__'

/** Pages that are not VMs; everything else selectable in the sidebar is a VM name. */
export const PAGE_IDS: readonly string[] = [
  OVERVIEW_ID,
  FLEET_ID,
  HOST_ID,
  INSTALLERS_ID,
  PLUGINS_ID,
  SETTINGS_ID,
  ABOUT_ID,
]

export const DEFAULT_WORKSPACE_ORDER: readonly string[] = [
  OVERVIEW_ID,
  FLEET_ID,
  INSTALLERS_ID,
  HOST_ID,
  PLUGINS_ID,
  SETTINGS_ID,
]

const WORKSPACE_ORDER_KEY = 'lemon-unr-workspace-order'

export function normalizeWorkspaceOrder(saved: unknown): string[] {
  const valid = new Set(DEFAULT_WORKSPACE_ORDER)
  const out: string[] = []
  if (Array.isArray(saved)) {
    for (const item of saved) {
      if (typeof item === 'string' && valid.has(item) && !out.includes(item)) {
        out.push(item)
      }
    }
  }
  for (const id of DEFAULT_WORKSPACE_ORDER) {
    if (!out.includes(id)) out.push(id)
  }
  return out
}

export function reorderWorkspaceOrder(order: readonly string[], fromId: string, toIndex: number): string[] {
  const list = [...order]
  const fromIdx = list.indexOf(fromId)
  if (fromIdx < 0) return list
  const clamped = Math.max(0, Math.min(list.length - 1, toIndex))
  if (fromIdx === clamped) return list
  const [moved] = list.splice(fromIdx, 1)
  list.splice(clamped, 0, moved)
  return list
}

export function moveWorkspaceItem(order: readonly string[], id: string, delta: -1 | 1): string[] {
  const idx = order.indexOf(id)
  if (idx < 0) return [...order]
  return reorderWorkspaceOrder(order, id, idx + delta)
}

function loadWorkspaceOrder(): string[] {
  try {
    const raw = localStorage.getItem(WORKSPACE_ORDER_KEY)
    if (!raw) return [...DEFAULT_WORKSPACE_ORDER]
    return normalizeWorkspaceOrder(JSON.parse(raw))
  } catch {
    return [...DEFAULT_WORKSPACE_ORDER]
  }
}

interface Props {
  locale: Locale
  vms: VMListItem[]
  transitions: Record<string, string>
  /** VM name → currently running action (disables conflicting context menu actions). */
  busyActions?: Record<string, VMAction>
  selected: string
  hostReady: boolean
  /** Host memory utilization % for the compact studio footer bar. */
  memoryLoadPct?: number
  /** Whether the active runtime supports VM suspend/resume. */
  canSuspend: boolean
  onSelect: (id: string) => void
  /** VM name → display name (its note); empty or missing shows the name. */
  displayNames?: Record<string, string>
  /** VM name → macOS major version for its icon; null shows the name's initial. */
  macosMajors?: Record<string, number | null>
  /** Set of user-pinned VM names kept in the sidebar quick-access strip. */
  pinnedVMs?: string[]
  onTogglePinVM?: (name: string) => void
  /** Double-click on a VM: its main action (start, or show its window). */
  onActivate?: (name: string) => void
  onNew: () => void
  onVMContextAction?: (name: string, action: VMAction | 'settings') => void
  /** An installer download is running (busy dot on the Installers entry). */
  downloading?: boolean
  /** Safe mode is active (third-party plugins skipped). */
  safeMode?: boolean
  /** Update capsule card shown under the brand (null when nothing to show). */
  updateCard?: React.ReactNode
  /** A newer release exists: dot on the Settings/About entry. */
  updateDot?: boolean
  /** VMs currently being created (not yet in `vms`). */
  creatingVMs?: { name: string; percent: number }[]
}

export const Sidebar: React.FC<Props> = ({
  locale,
  vms,
  transitions,
  busyActions = {},
  selected,
  hostReady,
  memoryLoadPct = 0,
  canSuspend,
  onSelect,
  displayNames = {},
  macosMajors = {},
  pinnedVMs = [],
  onTogglePinVM,
  onActivate,
  onNew,
  onVMContextAction,
  downloading,
  safeMode,
  updateCard,
  updateDot,
  creatingVMs = [],
}) => {
  const tr = (k: I18nKey) => t(locale, k)
  const listRef = useRef<HTMLDivElement>(null)
  const workspaceRef = useRef<HTMLDivElement>(null)
  const ctxOpenedByPointerRef = useRef(false)
  const suppressClickRef = useRef(false)
  const dragCleanupRef = useRef<(() => void) | null>(null)
  const [quickOpen, setQuickOpen] = useState(true)
  const [sortMode, setSortMode] = useState(false)
  const [workspaceOrder, setWorkspaceOrder] = useState<string[]>(loadWorkspaceOrder)
  const [dragState, setDragState] = useState<{
    dragId: string
    overId: string
    pos: 'before' | 'after'
  } | null>(null)

  const workspaceOrderRef = useRef(workspaceOrder)
  workspaceOrderRef.current = workspaceOrder

  useEffect(() => () => {
    dragCleanupRef.current?.()
    dragCleanupRef.current = null
  }, [])

  const applyWorkspaceOrder = (next: string[]) => {
    const clean = normalizeWorkspaceOrder(next)
    setWorkspaceOrder(clean)
    try {
      localStorage.setItem(WORKSPACE_ORDER_KEY, JSON.stringify(clean))
    } catch {
      // Ignore storage quota / private mode failures.
    }
  }

  const moveWorkspace = (id: string, delta: -1 | 1) => {
    applyWorkspaceOrder(moveWorkspaceItem(workspaceOrderRef.current, id, delta))
  }

  const resetWorkspaceOrder = () => {
    applyWorkspaceOrder([...DEFAULT_WORKSPACE_ORDER])
  }

  const isCustomOrder = workspaceOrder.some((id, i) => id !== DEFAULT_WORKSPACE_ORDER[i])

  const startWorkspaceDrag = (id: string, e: React.PointerEvent<HTMLButtonElement>) => {
    if (e.button !== 0) return
    dragCleanupRef.current?.()
    const startY = e.clientY
    let dragging = false
    let insertSlot = workspaceOrderRef.current.indexOf(id)

    const computeDropTarget = (clientY: number) => {
      const container = workspaceRef.current
      if (!container) return null
      const rows = Array.from(container.querySelectorAll<HTMLElement>('[data-ws-item]'))
      if (rows.length === 0) return null
      for (let i = 0; i < rows.length; i++) {
        const rect = rows[i].getBoundingClientRect()
        const mid = rect.top + rect.height / 2
        if (clientY < mid) {
          return { slot: i, overId: rows[i].dataset.wsItem ?? '', pos: 'before' as const }
        }
      }
      const last = rows[rows.length - 1]
      return { slot: rows.length, overId: last.dataset.wsItem ?? '', pos: 'after' as const }
    }

    const onMove = (ev: PointerEvent) => {
      if (!dragging) {
        if (Math.abs(ev.clientY - startY) < 5) return
        dragging = true
        document.body.style.userSelect = 'none'
      }
      const target = computeDropTarget(ev.clientY)
      if (target) {
        insertSlot = target.slot
        setDragState({ dragId: id, overId: target.overId, pos: target.pos })
      }
    }

    const cleanup = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onEnd)
      window.removeEventListener('pointercancel', onCancel)
      document.body.style.userSelect = ''
      dragCleanupRef.current = null
    }

    const onCancel = () => {
      cleanup()
      setDragState(null)
    }

    const onEnd = () => {
      cleanup()
      setDragState(null)
      if (!dragging) return
      suppressClickRef.current = true
      window.setTimeout(() => { suppressClickRef.current = false }, 80)
      const cur = workspaceOrderRef.current
      const fromIdx = cur.indexOf(id)
      if (fromIdx < 0) return
      const nextIdx = insertSlot > fromIdx ? insertSlot - 1 : insertSlot
      if (nextIdx !== fromIdx) {
        applyWorkspaceOrder(reorderWorkspaceOrder(cur, id, nextIdx))
      }
    }

    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onEnd)
    window.addEventListener('pointercancel', onCancel)
    dragCleanupRef.current = cleanup
  }

  const pinnedSet = new Set(pinnedVMs)
  const runningCount = vms.filter((v) => {
    const st = transitions[v.name] ?? v.state
    return st === 'running' || st === 'paused'
  }).length

  // Quick-access list shows active (running / transitioning / suspended), pinned,
  // or currently selected VMs so large multi-OS fleets never flood the sidebar.
  const quickVMs = vms.filter((vm) => {
    const st = transitions[vm.name] ?? vm.state
    return (
      st !== 'stopped'
      || pinnedSet.has(vm.name)
      || selected === vm.name
    )
  })

  const ids = [
    ...(quickOpen ? [...quickVMs.map((v) => v.name), ...creatingVMs.map((v) => v.name)] : []),
    ...workspaceOrder,
  ]

  // Listbox keyboard model: ↑/↓/Home/End move selection and focus together;
  // Alt+↑ / Alt+↓ reorders the focused Workspace item.
  const onKeyDown = (e: React.KeyboardEvent) => {
    const focusedId = (document.activeElement as HTMLElement | null)?.dataset?.id ?? selected
    if (e.altKey && (e.key === 'ArrowUp' || e.key === 'ArrowDown') && workspaceOrder.includes(focusedId)) {
      e.preventDefault()
      moveWorkspace(focusedId, e.key === 'ArrowUp' ? -1 : 1)
      window.requestAnimationFrame(() => {
        listRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(focusedId)}"]`)?.focus()
      })
      return
    }
    const idx = ids.indexOf(selected)
    let next = -1
    if (e.key === 'ArrowDown') next = Math.min(ids.length - 1, idx + 1)
    else if (e.key === 'ArrowUp') next = Math.max(0, idx - 1)
    else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = ids.length - 1
    if (next < 0) return
    e.preventDefault()
    onSelect(ids[next])
    listRef.current?.querySelector<HTMLElement>(`[data-id="${CSS.escape(ids[next])}"]`)?.focus()
  }

  const effectiveSelected = selected === ABOUT_ID ? SETTINGS_ID : selected
  const hasSelectedInList = ids.includes(effectiveSelected)

  const navBtn = (
    id: string,
    label: string,
    icon: React.ReactNode,
    badgeClass: string,
    stateLabel: string,
    kind: ReturnType<typeof statusKind> | null,
    onDoubleClick?: () => void,
    dot?: boolean,
    badge?: string,
    isPinned?: boolean,
  ) => {
    const isSel = effectiveSelected === id
    return (
      <button
        key={id}
        type="button"
        role="option"
        data-id={id}
        className="nav-item"
        aria-selected={isSel}
        aria-label={stateLabel ? t(locale, 'sidebarItemAria', { label, state: stateLabel }) : label}
        tabIndex={isSel || (!hasSelectedInList && id === ids[0]) ? 0 : -1}
        onClick={() => onSelect(id)}
        onDoubleClick={onDoubleClick}
      >
        <span className={`nav-icon-badge ${badgeClass}`} aria-hidden="true">{icon}</span>
        <span className="nav-label">{label}</span>
        {isPinned && <Pin size={11} className="nav-pin-mark" aria-hidden="true" />}
        {badge && <span className="nav-badge mono">{badge}</span>}
        {dot && <span className="nav-dot" aria-hidden="true" />}
        {kind && (
          <Tip label={stateLabel} side="right">
            <span className="hstack"><StatusShape kind={kind} /></span>
          </Tip>
        )}
      </button>
    )
  }

  return (
    <div className="sidebar-wrap">
      <aside className="sidebar rg-p-sidebar">
        <div className="sidebar-brand">
          <img className="sidebar-brand-mark" src="/logo.svg" alt="" aria-hidden="true" />
          <div className="sidebar-brand-copy">
            <span className="sidebar-brand-name">Lemon-UNR</span>
            <span className="sidebar-brand-sub">Studio Workbench</span>
          </div>
          <IconButton small label={tr('newVM')} shortcut="Ctrl+N" icon={<Plus size={14} />} onClick={onNew} tipSide="right" />
        </div>
        {updateCard}

        <div className="nav rg-p-nav" role="listbox" aria-label={tr('navWorkspace')} ref={listRef} onKeyDown={onKeyDown}>
          <div className="sidebar-quick-head">
            <button
              type="button"
              className="sidebar-quick-toggle"
              aria-expanded={quickOpen}
              onClick={() => setQuickOpen((v) => !v)}
            >
              {quickOpen ? <ChevronDown size={13} aria-hidden="true" /> : <ChevronRight size={13} aria-hidden="true" />}
              <span>{tr('navQuickAccess')}</span>
              <span className="sidebar-quick-count mono tnum">{quickVMs.length + creatingVMs.length}</span>
            </button>
          </div>

          {quickOpen && (
            <div className="nav-group nav-vms" role="group" aria-label={tr('navQuickAccess')}>
              {quickVMs.length === 0 && creatingVMs.length === 0 && (
                <div className="nav-empty rg-p-empty" data-rg-slot="empty.state">
                  {vms.length === 0 ? tr('emptyVMs') : tr('navQuickEmpty')}
                </div>
              )}
              {quickVMs.map((vm) => {
                const st = transitions[vm.name] ?? vm.state
                const running = st === 'running'
                const paused = st === 'paused'
                const stopped = st === 'stopped'
                const suspended = st === 'suspended'
                const transitioning = st === 'starting' || st === 'stopping' || st === 'suspending' || st === 'resuming'
                const busyAction = Object.prototype.hasOwnProperty.call(busyActions, vm.name) ? busyActions[vm.name] : undefined
                const vmBusy = !!busyAction
                const isMacOS = !vm.driver_id || vm.driver_id === 'builtin.driver.reims-macos'
                const hasGuestTools = isMacOS || (vm.capabilities ?? []).includes('guest_tools')
                const vmCanSuspend = isMacOS ? canSuspend : (vm.capabilities ?? []).includes('suspend')
                const label = displayNames[vm.name] || vm.name
                const pinned = pinnedSet.has(vm.name)
                const trigger = navBtn(
                  vm.name,
                  label,
                  <VersionArt shape="tile" major={isMacOS ? (macosMajors[vm.name] ?? null) : null} osKind={vm.os_kind} name={label} />,
                  'nav-icon-art',
                  t(locale, `state_${st}` as I18nKey),
                  statusKind(st),
                  onActivate ? () => onActivate(vm.name) : undefined,
                  false,
                  undefined,
                  pinned,
                )
                if (!onVMContextAction) return trigger
                return (
                  <Ctx.Root key={vm.name} dir={localeDir(locale)}>
                    <Ctx.Trigger
                      asChild
                      onContextMenu={(e) => {
                        ctxOpenedByPointerRef.current = e.button === 2 && (e.clientX !== 0 || e.clientY !== 0)
                      }}
                    >
                      {trigger}
                    </Ctx.Trigger>
                    <Ctx.Portal>
                      <Ctx.Content
                        className="menu"
                        onCloseAutoFocus={(e) => {
                          if (ctxOpenedByPointerRef.current || hasVisibleDialog()) {
                            e.preventDefault()
                          }
                        }}
                      >
                        {stopped && (
                          <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'start')}>
                            <Play size={14} /> {tr('start')}
                          </Ctx.Item>
                        )}
                        {suspended && (
                          <>
                            <Ctx.Item className="menu-item" disabled={vmBusy || !vmCanSuspend} onSelect={() => onVMContextAction(vm.name, 'resume')}>
                              <Play size={14} /> {tr('resume')}
                            </Ctx.Item>
                            {!vmCanSuspend && <Ctx.Label className="menu-group-label">{tr('resumeUnavailable')}</Ctx.Label>}
                            <Ctx.Item className="menu-item danger" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'discardSuspend')}>
                              <Power size={14} /> {tr('discardSuspend')}
                            </Ctx.Item>
                          </>
                        )}
                        {paused && (
                          <>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'unpause')}>
                              <Play size={14} /> {tr('unpause')}
                            </Ctx.Item>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'focus')}>
                              <AppWindow size={14} /> {tr('showWindow')}
                            </Ctx.Item>
                            {vmCanSuspend && (
                              <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'suspend')}>
                                <Pause size={14} /> {tr('suspend')}
                              </Ctx.Item>
                            )}
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'stop')}>
                              <Square size={14} /> {tr('stop')}
                            </Ctx.Item>
                          </>
                        )}
                        {running && (
                          <>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'focus')}>
                              <AppWindow size={14} /> {tr('showWindow')}
                            </Ctx.Item>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'fullscreen')}>
                              <Maximize2 size={14} /> {tr('toggleFullscreen')}
                            </Ctx.Item>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'screenshot')}>
                              <Camera size={14} /> {tr('copyScreenshot')}
                            </Ctx.Item>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'pause')}>
                              <Pause size={14} /> {tr('pause')}
                            </Ctx.Item>
                            {vmCanSuspend && (
                              <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'suspend')}>
                                <Pause size={14} /> {tr('suspend')}
                              </Ctx.Item>
                            )}
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'stop')}>
                              <Square size={14} /> {tr('stop')}
                            </Ctx.Item>
                            <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'restart')}>
                              <RotateCw size={14} /> {tr('restart')}
                            </Ctx.Item>
                          </>
                        )}
                        {(running || paused || transitioning) && (
                          <Ctx.Item className="menu-item danger" disabled={busyAction === 'forceStop'} onSelect={() => onVMContextAction(vm.name, 'forceStop')}>
                            <Power size={14} /> {tr('forceStop')}
                          </Ctx.Item>
                        )}
                        <Ctx.Separator className="menu-sep" />
                        {onTogglePinVM && (
                          <Ctx.Item className="menu-item" onSelect={() => onTogglePinVM(vm.name)}>
                            {pinned ? <PinOff size={14} /> : <Pin size={14} />}
                            {tr(pinned ? 'navUnpinVM' : 'navPinVM')}
                          </Ctx.Item>
                        )}
                        <Ctx.Item className="menu-item" disabled={suspended || transitioning} onSelect={() => onVMContextAction(vm.name, 'settings')}>
                          <Settings size={14} /> {tr('settingsEllipsis')}
                        </Ctx.Item>
                        {hasGuestTools && (
                          <Ctx.Item className="menu-item" onSelect={() => onVMContextAction(vm.name, 'openSharedFolder')}>
                            <FolderOpen size={14} /> {tr('openSharedFolder')}
                          </Ctx.Item>
                        )}
                        {stopped && (
                          <Ctx.Item className="menu-item" disabled={vmBusy} onSelect={() => onVMContextAction(vm.name, 'cloneVM')}>
                            <CopyPlus size={14} /> {tr('cloneVM')}
                          </Ctx.Item>
                        )}
                        <Ctx.Item className="menu-item" onSelect={() => onVMContextAction(vm.name, 'openFolder')}>
                          <FolderOpen size={14} /> {tr('openFolder')}
                        </Ctx.Item>
                        <Ctx.Separator className="menu-sep" />
                        <Ctx.Item className="menu-item danger" disabled={vmBusy || running || paused || suspended || transitioning} onSelect={() => onVMContextAction(vm.name, 'delete')}>
                          <Trash size={14} /> {tr('delete')}
                        </Ctx.Item>
                      </Ctx.Content>
                    </Ctx.Portal>
                  </Ctx.Root>
                )
              })}
              {creatingVMs.map((item) => navBtn(
                item.name,
                item.name,
                <VersionArt shape="tile" major={null} name={item.name} />,
                'nav-icon-art',
                t(locale, 'state_creating'),
                statusKind('creating'),
                undefined,
                undefined,
                item.percent >= 0 ? `${Math.floor(item.percent)}%` : undefined,
              ))}
            </div>
          )}

          <div className="sidebar-head rg-p-sidebar-head">
            <span>{tr('navWorkspace')}</span>
            <div className="sidebar-ws-tools">
              {sortMode && isCustomOrder && (
                <Tip label={tr('navResetOrder')} side="top">
                  <button
                    type="button"
                    className="sidebar-sort-btn"
                    aria-label={tr('navResetOrder')}
                    onClick={resetWorkspaceOrder}
                  >
                    <RotateCcw size={11} aria-hidden="true" />
                  </button>
                </Tip>
              )}
              <Tip label={tr(sortMode ? 'navSortDone' : 'navDragHint')} side="top">
                <button
                  type="button"
                  className={`sidebar-sort-toggle${sortMode ? ' is-active' : ''}`}
                  aria-pressed={sortMode}
                  onClick={() => setSortMode((v) => !v)}
                >
                  <ArrowUpDown size={11} aria-hidden="true" />
                  <span>{tr(sortMode ? 'navSortDone' : 'navSortToggle')}</span>
                </button>
              </Tip>
            </div>
          </div>

          <div
            className={`nav-group nav-workspace${dragState ? ' is-dragging-list' : ''}`}
            role="group"
            aria-label={tr('navWorkspace')}
            ref={workspaceRef}
          >
            {(() => {
              const items: Record<string, {
                label: string
                icon: React.ReactNode
                badgeClass: string
                stateLabel: string
                kind: ReturnType<typeof statusKind> | null
                dot?: boolean
                badge?: string
              }> = {
                [OVERVIEW_ID]: {
                  label: tr('navOverview'),
                  icon: <LayoutGrid size={14} />,
                  badgeClass: 'nav-icon-overview',
                  stateLabel: '',
                  kind: null,
                },
                [FLEET_ID]: {
                  label: tr('navFleet'),
                  icon: <Monitor size={14} />,
                  badgeClass: 'nav-icon-fleet',
                  stateLabel: runningCount > 0 ? t(locale, 'footerRunningVMs', { n: runningCount }) : '',
                  kind: runningCount > 0 ? 'running' : null,
                  badge: String(vms.length),
                },
                [INSTALLERS_ID]: {
                  label: tr('navInstallers'),
                  icon: <Download size={14} />,
                  badgeClass: 'nav-icon-installers',
                  stateLabel: downloading ? tr('installersDownloading') : '',
                  kind: downloading ? 'busy' : null,
                },
                [HOST_ID]: {
                  label: tr('navRuntimes'),
                  icon: <Cpu size={14} />,
                  badgeClass: 'nav-icon-host',
                  stateLabel: hostReady ? '' : tr('hostNeedsAction'),
                  kind: hostReady ? null : 'warn',
                },
                [PLUGINS_ID]: {
                  label: tr('navPlugins'),
                  icon: <Puzzle size={14} />,
                  badgeClass: 'nav-icon-plugins',
                  stateLabel: safeMode ? tr('pluginSafeModeShort') : '',
                  kind: safeMode ? 'warn' : null,
                },
                [SETTINGS_ID]: {
                  label: tr('navSettings'),
                  icon: <Settings size={14} />,
                  badgeClass: 'nav-icon-settings',
                  stateLabel: '',
                  kind: null,
                  dot: updateDot,
                },
              }

              return workspaceOrder.map((id, idx) => {
                const item = items[id]
                if (!item) return null
                const isSel = effectiveSelected === id
                const isDragging = dragState?.dragId === id
                const dropBefore = dragState !== null && dragState.overId === id && dragState.pos === 'before' && dragState.dragId !== id
                const dropAfter = dragState !== null && dragState.overId === id && dragState.pos === 'after' && dragState.dragId !== id
                const isFirst = idx === 0
                const isLast = idx === workspaceOrder.length - 1

                return (
                  <Ctx.Root key={id} dir={localeDir(locale)}>
                    <div
                      data-ws-item={id}
                      className={`nav-ws-row${sortMode ? ' is-sorting' : ''}${isDragging ? ' is-dragging' : ''}${dropBefore ? ' is-drop-before' : ''}${dropAfter ? ' is-drop-after' : ''}`}
                    >
                      <Ctx.Trigger asChild>
                        <button
                          type="button"
                          role="option"
                          data-id={id}
                          className="nav-item nav-ws-item"
                          aria-selected={isSel}
                          aria-label={item.stateLabel ? t(locale, 'sidebarItemAria', { label: item.label, state: item.stateLabel }) : item.label}
                          tabIndex={isSel || (!hasSelectedInList && id === ids[0]) ? 0 : -1}
                          onPointerDown={(e) => startWorkspaceDrag(id, e)}
                          onClick={() => {
                            if (suppressClickRef.current) return
                            onSelect(id)
                          }}
                        >
                          {sortMode && <GripVertical size={12} className="nav-drag-grip" aria-hidden="true" />}
                          <span className={`nav-icon-badge ${item.badgeClass}`} aria-hidden="true">{item.icon}</span>
                          <span className="nav-label">{item.label}</span>
                          {!sortMode && item.badge && <span className="nav-badge mono">{item.badge}</span>}
                          {!sortMode && item.dot && <span className="nav-dot" aria-hidden="true" />}
                          {!sortMode && item.kind && (
                            <Tip label={item.stateLabel} side="right">
                              <span className="hstack"><StatusShape kind={item.kind} /></span>
                            </Tip>
                          )}
                        </button>
                      </Ctx.Trigger>
                      {sortMode && (
                        <div className="nav-sort-btns">
                          <button
                            type="button"
                            className="nav-sort-arrow"
                            disabled={isFirst}
                            aria-label={`${tr('navMoveUp')} ${item.label}`}
                            title={tr('navMoveUp')}
                            onPointerDown={(e) => e.stopPropagation()}
                            onClick={(e) => {
                              e.stopPropagation()
                              moveWorkspace(id, -1)
                            }}
                          >
                            <ChevronUp size={13} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="nav-sort-arrow"
                            disabled={isLast}
                            aria-label={`${tr('navMoveDown')} ${item.label}`}
                            title={tr('navMoveDown')}
                            onPointerDown={(e) => e.stopPropagation()}
                            onClick={(e) => {
                              e.stopPropagation()
                              moveWorkspace(id, 1)
                            }}
                          >
                            <ChevronDown size={13} aria-hidden="true" />
                          </button>
                        </div>
                      )}
                    </div>
                    <Ctx.Portal>
                      <Ctx.Content className="menu" collisionPadding={8}>
                        <Ctx.Item className="menu-item" disabled={isFirst} onSelect={() => moveWorkspace(id, -1)}>
                          <ArrowUp size={14} /> {tr('navMoveUp')}
                        </Ctx.Item>
                        <Ctx.Item className="menu-item" disabled={isLast} onSelect={() => moveWorkspace(id, 1)}>
                          <ArrowDown size={14} /> {tr('navMoveDown')}
                        </Ctx.Item>
                        <Ctx.Separator className="menu-sep" />
                        <Ctx.Item className="menu-item" disabled={!isCustomOrder} onSelect={resetWorkspaceOrder}>
                          <RotateCcw size={14} /> {tr('navResetOrder')}
                        </Ctx.Item>
                      </Ctx.Content>
                    </Ctx.Portal>
                  </Ctx.Root>
                )
              })
            })()}
          </div>
        </div>

        <button
          type="button"
          className="sidebar-host-strip"
          onClick={() => onSelect(OVERVIEW_ID)}
          aria-label={tr('navOverview')}
        >
          <span className="sidebar-host-bars" aria-hidden="true">
            <span className={`sidebar-host-dot${hostReady ? ' is-ok' : ' is-warn'}`} />
            <span className="sidebar-host-track">
              <span
                className="sidebar-host-fill"
                style={{ width: `${Math.min(100, Math.max(6, memoryLoadPct || 0))}%` }}
              />
            </span>
          </span>
          <span className="sidebar-host-meta mono tnum">
            {runningCount > 0 ? `${runningCount} LIVE` : tr(hostReady ? 'hostReady' : 'hostNeedsAction')}
            {memoryLoadPct > 0 ? ` · ${memoryLoadPct}%` : ''}
          </span>
        </button>

        <div className="rg-slot-anchor" data-rg-slot="sidebar.footer" />
      </aside>
    </div>
  )
}

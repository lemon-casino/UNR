import * as Ctx from '@radix-ui/react-context-menu'
import {
  AppWindow,
  Camera,
  ChevronDown,
  ChevronRight,
  CopyPlus,
  Cpu,
  Download,
  FolderOpen,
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
  RotateCw,
  Settings,
  Square,
  Trash,
} from 'lucide-react'
import React, { useRef, useState } from 'react'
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
  const ctxOpenedByPointerRef = useRef(false)
  const [quickOpen, setQuickOpen] = useState(true)

  const pinnedSet = new Set(pinnedVMs)
  const runningCount = vms.filter((v) => (transitions[v.name] ?? v.state) === 'running').length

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

  const workspaceIds = [OVERVIEW_ID, FLEET_ID, INSTALLERS_ID, HOST_ID, PLUGINS_ID, SETTINGS_ID]
  const ids = [
    ...workspaceIds,
    ...(quickOpen ? [...quickVMs.map((v) => v.name), ...creatingVMs.map((v) => v.name)] : []),
  ]

  // Listbox keyboard model: ↑/↓/Home/End move selection and focus together.
  const onKeyDown = (e: React.KeyboardEvent) => {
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

        <div className="sidebar-head rg-p-sidebar-head">
          <span>{tr('navWorkspace')}</span>
        </div>

        <div className="nav rg-p-nav" role="listbox" aria-label={tr('navWorkspace')} ref={listRef} onKeyDown={onKeyDown}>
          <div className="nav-group nav-workspace" role="group" aria-label={tr('navWorkspace')}>
            {navBtn(
              OVERVIEW_ID,
              tr('navOverview'),
              <LayoutGrid size={14} />,
              'nav-icon-overview',
              '',
              null,
            )}
            {navBtn(
              FLEET_ID,
              tr('navFleet'),
              <Monitor size={14} />,
              'nav-icon-fleet',
              runningCount > 0 ? t(locale, 'footerRunningVMs', { n: runningCount }) : '',
              runningCount > 0 ? 'running' : null,
              undefined,
              false,
              String(vms.length),
            )}
            {navBtn(
              INSTALLERS_ID,
              tr('navInstallers'),
              <Download size={14} />,
              'nav-icon-installers',
              downloading ? tr('installersDownloading') : '',
              downloading ? 'busy' : null,
            )}
            {navBtn(
              HOST_ID,
              tr('navRuntimes'),
              <Cpu size={14} />,
              'nav-icon-host',
              tr(hostReady ? 'hostReady' : 'hostNeedsAction'),
              hostReady ? 'running' : 'warn',
            )}
            {navBtn(
              PLUGINS_ID,
              tr('sidebarPlugins'),
              <Puzzle size={14} />,
              'nav-icon-plugins',
              safeMode ? tr('pluginSafeModeShort') : '',
              safeMode ? 'warn' : null,
            )}
            {navBtn(
              SETTINGS_ID,
              tr('sidebarSettings'),
              <Settings size={14} />,
              'nav-icon-settings',
              '',
              null,
              undefined,
              updateDot,
            )}
          </div>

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
                        {(running || transitioning) && (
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
                        <Ctx.Item className="menu-item danger" disabled={vmBusy || running || suspended || transitioning} onSelect={() => onVMContextAction(vm.name, 'delete')}>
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

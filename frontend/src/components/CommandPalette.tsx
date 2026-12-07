import * as Dialog from '@radix-ui/react-dialog'
import {
  Cpu,
  Download,
  LayoutGrid,
  Monitor,
  Moon,
  Palette,
  Plus,
  Puzzle,
  Search,
  Settings,
  Sun,
  Terminal,
} from 'lucide-react'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import { I18nKey, localeDir, t } from '../i18n'
import { COLOR_PALETTES } from '../lib/palettes'
import { ColorPaletteId, Locale, VMListItem } from '../types'
import { StatusShape, statusKind } from '../ui/controls'
import { FLEET_ID, HOST_ID, INSTALLERS_ID, OVERVIEW_ID, PLUGINS_ID, SETTINGS_ID } from './Sidebar'
import { VersionArt } from './VersionArt'

export interface CommandPaletteProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  locale: Locale
  vms: VMListItem[]
  transitions: Record<string, string>
  displayNames: Record<string, string>
  macosMajors: Record<string, number | null>
  theme: 'light' | 'dark'
  canToggleTheme: boolean
  palette: ColorPaletteId
  onNavigate: (id: string) => void
  onNewVM: () => void
  onToggleTheme: () => void
  onToggleLogs: () => void
  onSelectPalette: (id: ColorPaletteId) => void
}

interface CmdItem {
  id: string
  group: 'vms' | 'pages' | 'actions' | 'palettes'
  label: string
  sub?: string
  keywords: string
  icon: React.ReactNode
  badge?: React.ReactNode
  run: () => void
}

export const CommandPalette: React.FC<CommandPaletteProps> = ({
  open,
  onOpenChange,
  locale,
  vms,
  transitions,
  displayNames,
  macosMajors,
  theme,
  canToggleTheme,
  palette,
  onNavigate,
  onNewVM,
  onToggleTheme,
  onToggleLogs,
  onSelectPalette,
}) => {
  const tr = (k: I18nKey) => t(locale, k)
  const [query, setQuery] = useState('')
  const [activeIdx, setActiveIdx] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    if (open) {
      setQuery('')
      setActiveIdx(0)
      requestAnimationFrame(() => inputRef.current?.focus())
    }
  }, [open])

  const closeAnd = (fn: () => void) => () => {
    onOpenChange(false)
    fn()
  }

  const allItems = useMemo<CmdItem[]>(() => {
    const items: CmdItem[] = []
    for (const vm of vms) {
      const label = displayNames[vm.name] || vm.name
      const st = transitions[vm.name] ?? vm.state
      const isMac = !vm.driver_id || vm.driver_id === 'builtin.driver.reims-macos'
      items.push({
        id: `vm:${vm.name}`,
        group: 'vms',
        label,
        sub: label !== vm.name ? `${vm.name} · ${vm.os_kind || 'macos'}` : (vm.os_kind || 'macos'),
        keywords: `${label} ${vm.name} ${vm.os_kind || 'macos'} ${st}`.toLowerCase(),
        icon: <VersionArt shape="tile" major={isMac ? (macosMajors[vm.name] ?? null) : null} osKind={vm.os_kind} name={label} />,
        badge: <StatusShape kind={statusKind(st)} />,
        run: closeAnd(() => onNavigate(vm.name)),
      })
    }

    const pages: Array<{ id: string; label: string; kw: string; icon: React.ReactNode }> = [
      { id: OVERVIEW_ID, label: tr('navOverview'), kw: 'overview dashboard host kpi 总览 仪表盘', icon: <LayoutGrid size={15} /> },
      { id: FLEET_ID, label: tr('navFleet'), kw: 'vms fleet virtual machines cards table 虚拟机 管理', icon: <Monitor size={15} /> },
      { id: INSTALLERS_ID, label: tr('navInstallers'), kw: 'installers images market iso macos linux android debian ubuntu fedora opensuse bliss 镜像 市场 安装包', icon: <Download size={15} /> },
      { id: HOST_ID, label: tr('navRuntimes'), kw: 'runtime kernel whpx gpu hardware 硬件 内核 运行时', icon: <Cpu size={15} /> },
      { id: PLUGINS_ID, label: tr('navPlugins'), kw: 'plugins market themes 插件 扩展 主题', icon: <Puzzle size={15} /> },
      { id: SETTINGS_ID, label: tr('navSettings'), kw: 'settings preferences mcp about 偏好 设置 关于', icon: <Settings size={15} /> },
    ]
    for (const p of pages) {
      items.push({
        id: `page:${p.id}`,
        group: 'pages',
        label: p.label,
        keywords: `${p.label} ${p.kw}`.toLowerCase(),
        icon: p.icon,
        run: closeAnd(() => onNavigate(p.id)),
      })
    }

    items.push({
      id: 'act:new-vm',
      group: 'actions',
      label: tr('newVM'),
      sub: 'Ctrl+N',
      keywords: `${tr('newVM')} create wizard new vm 新建 创建`.toLowerCase(),
      icon: <Plus size={15} />,
      run: closeAnd(onNewVM),
    })
    if (canToggleTheme) {
      items.push({
        id: 'act:toggle-theme',
        group: 'actions',
        label: tr(theme === 'light' ? 'themeSwitchDark' : 'themeSwitchLight'),
        keywords: 'dark light theme appearance 深色 浅色 外观 切换'.toLowerCase(),
        icon: theme === 'light' ? <Moon size={15} /> : <Sun size={15} />,
        run: closeAnd(onToggleTheme),
      })
    }
    items.push({
      id: 'act:logs',
      group: 'actions',
      label: tr('viewLogs'),
      sub: 'Ctrl+L',
      keywords: `${tr('viewLogs')} log drawer console 日志 串口`.toLowerCase(),
      icon: <Terminal size={15} />,
      run: closeAnd(onToggleLogs),
    })

    for (const p of COLOR_PALETTES) {
      const lbl = tr(p.labelKey)
      items.push({
        id: `pal:${p.id}`,
        group: 'palettes',
        label: `${tr('paletteTitle')} · ${lbl}`,
        sub: tr(p.descKey),
        keywords: `${lbl} ${p.id} palette color theme 配色 颜色 主题`.toLowerCase(),
        icon: <Palette size={15} />,
        badge: (
          <span className="palette-dots" aria-hidden="true">
            <span className="palette-dot" style={{ background: p.swatches[0] }} />
            <span className="palette-dot" style={{ background: p.swatches[1] }} />
            {p.id === palette && <span className="cmd-active-dot" />}
          </span>
        ),
        run: closeAnd(() => onSelectPalette(p.id)),
      })
    }

    return items
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [vms, transitions, displayNames, macosMajors, locale, theme, canToggleTheme, palette])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return allItems
    return allItems.filter((item) => item.keywords.includes(q))
  }, [allItems, query])

  useEffect(() => {
    setActiveIdx(0)
  }, [query])

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length ? (i + 1) % filtered.length : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx((i) => (filtered.length ? (i - 1 + filtered.length) % filtered.length : 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      filtered[activeIdx]?.run()
    }
  }

  const groupLabels: Record<CmdItem['group'], string> = {
    vms: tr('cmdGroupVMs'),
    pages: tr('cmdGroupPages'),
    actions: tr('cmdGroupActions'),
    palettes: tr('cmdGroupPalettes'),
  }

  const grouped: Array<{ group: CmdItem['group']; items: Array<{ item: CmdItem; flatIdx: number }> }> = []
  filtered.forEach((item, flatIdx) => {
    let bucket = grouped.find((g) => g.group === item.group)
    if (!bucket) {
      bucket = { group: item.group, items: [] }
      grouped.push(bucket)
    }
    bucket.items.push({ item, flatIdx })
  })

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="scrim cmd-scrim" />
        <Dialog.Content
          className="dialog cmd-dialog"
          dir={localeDir(locale)}
          aria-describedby={undefined}
          onKeyDown={onKeyDown}
        >
          <Dialog.Title className="sr-only">{tr('cmdTriggerLabel')}</Dialog.Title>
          <div className="cmd-input-row">
            <Search size={16} className="cmd-search-icon" aria-hidden="true" />
            <input
              ref={inputRef}
              className="cmd-input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={tr('cmdSearchPlaceholder')}
              aria-label={tr('cmdSearchPlaceholder')}
            />
            <kbd className="cmd-kbd">ESC</kbd>
          </div>
          <div className="cmd-list" role="listbox">
            {grouped.length === 0 ? (
              <div className="cmd-empty">{tr('cmdEmpty')}</div>
            ) : (
              grouped.map((g) => (
                <div key={g.group} className="cmd-group">
                  <div className="cmd-group-title">{groupLabels[g.group]}</div>
                  {g.items.map(({ item, flatIdx }) => (
                    <button
                      key={item.id}
                      type="button"
                      role="option"
                      aria-selected={flatIdx === activeIdx}
                      className={`cmd-item${flatIdx === activeIdx ? ' is-active' : ''}`}
                      onMouseEnter={() => setActiveIdx(flatIdx)}
                      onClick={item.run}
                    >
                      <span className="cmd-item-icon" aria-hidden="true">{item.icon}</span>
                      <span className="cmd-item-main">
                        <span className="cmd-item-label">{item.label}</span>
                        {item.sub && <span className="cmd-item-sub">{item.sub}</span>}
                      </span>
                      {item.badge && <span className="cmd-item-badge">{item.badge}</span>}
                    </button>
                  ))}
                </div>
              ))
            )}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

import { ArrowLeft, Globe, RefreshCw, Search } from 'lucide-react'
import React, { useState } from 'react'
import { I18nKey, t } from '../i18n'
import { ColorPaletteId, Locale } from '../types'
import { Tip } from '../ui/controls'
import { PalettePickerPopover } from './PalettePicker'

export interface StudioTopBarProps {
  locale: Locale
  pageTitle: string
  /** Set when viewing a single VM detail page so a back pill jumps to Fleet. */
  backToFleet?: () => void
  vmOsKind?: string
  hostReady: boolean
  runningCount: number
  palette: ColorPaletteId
  pluginThemeActive?: boolean
  onSelectPalette: (id: ColorPaletteId) => void
  onOpenCommand: () => void
  onToggleLocale: () => void
  onRefresh: () => Promise<void>
  onOpenHost: () => void
}

export const StudioTopBar: React.FC<StudioTopBarProps> = ({
  locale,
  pageTitle,
  backToFleet,
  vmOsKind,
  hostReady,
  runningCount,
  palette,
  pluginThemeActive,
  onSelectPalette,
  onOpenCommand,
  onToggleLocale,
  onRefresh,
  onOpenHost,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [refreshing, setRefreshing] = useState(false)

  const doRefresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try {
      await onRefresh()
    } finally {
      setRefreshing(false)
    }
  }

  const isZh = locale.toLowerCase().startsWith('zh')

  return (
    <div className="studio-topbar">
      <div className="studio-topbar-left">
        {backToFleet ? (
          <>
            <button type="button" className="glass-pill-btn studio-back-pill" onClick={backToFleet}>
              <ArrowLeft size={13} aria-hidden="true" />
              <span>{tr('navBackToFleet')}</span>
            </button>
            <span className="studio-crumb-sep" aria-hidden="true">/</span>
            <span className="studio-page-title">
              {vmOsKind && <span className={`os-dot os-dot-${vmOsKind}`} aria-hidden="true" />}
              {pageTitle}
            </span>
          </>
        ) : (
          <>
            <span className="studio-scope-pill">
              <span className={`studio-scope-dot${hostReady ? ' is-ok' : ' is-warn'}`} aria-hidden="true" />
              {tr('studioWorkstation')}
            </span>
            <h1 className="studio-page-title">{pageTitle}</h1>
          </>
        )}
      </div>

      <div className="studio-topbar-right">
        <button
          type="button"
          className="glass-pill-btn studio-search-pill"
          onClick={onOpenCommand}
          aria-label={tr('cmdTriggerLabel')}
        >
          <Search size={13} aria-hidden="true" />
          <span className="studio-search-text">{tr('cmdTriggerLabel')}</span>
          <kbd className="studio-kbd">Ctrl K</kbd>
        </button>

        <Tip label={hostReady ? tr('ovReadyPill') : tr('footerHostIssueTip')}>
          <button
            type="button"
            className={`glass-pill-btn studio-status-pill${hostReady ? ' is-ready' : ' is-warn'}`}
            onClick={onOpenHost}
          >
            <span className="studio-live-dot" aria-hidden="true" />
            <span>
              {runningCount > 0
                ? tr('footerRunningVMs', { n: runningCount })
                : tr(hostReady ? 'ovReadyPill' : 'ovNeedsWhpxPill')}
            </span>
          </button>
        </Tip>

        <Tip label={isZh ? 'Switch to English' : '切换为简体中文'}>
          <button
            type="button"
            className="glass-pill-btn studio-lang-pill"
            onClick={onToggleLocale}
          >
            <Globe size={13} aria-hidden="true" />
            <span>{isZh ? '中 / EN' : 'EN / 中'}</span>
          </button>
        </Tip>

        <PalettePickerPopover
          locale={locale}
          palette={palette}
          pluginThemeActive={pluginThemeActive}
          onSelect={onSelectPalette}
        />

        <Tip label={tr('refresh')}>
          <button
            type="button"
            className="glass-pill-btn studio-icon-pill"
            aria-label={tr('refresh')}
            onClick={doRefresh}
            disabled={refreshing}
          >
            <RefreshCw size={13} className={refreshing ? 'spin' : undefined} aria-hidden="true" />
          </button>
        </Tip>
      </div>
    </div>
  )
}

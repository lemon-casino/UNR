import { ArrowLeft, ChevronDown, ChevronUp, Plus, PowerOff, RotateCcw, Trash2 } from 'lucide-react'
import React, { useState } from 'react'
import '../i18n/domains/settings.gen'
import { getLocaleOptions, I18nKey, t } from '../i18n'
import { findOptimization, optBadgeClass, optStatusLabel } from '../lib/optimizations'
import { macKeycaps, shortcutDisplayLabel, winKeycaps } from '../lib/shortcuts'
import { AppState, Locale, ResolvedLocalePack, ShortcutBinding, ShortcutRemapConfig } from '../types'
import { Button, IconButton, Tip } from '../ui/controls'
import { ConfirmDialog } from '../ui/dialog'
import { PopupSelect, Segmented, Switch } from '../ui/settings'
import { api } from '../wails'
import { ShortcutEditorDialog, ShortcutEditorMode } from './ShortcutEditorDialog'

export type ThemeMode = 'light' | 'dark' | 'system'

const COLLAPSED_SHORTCUT_LIMIT = 10

interface Props {
  state: AppState
  locale: Locale
  locales?: ResolvedLocalePack[]
  themeMode: ThemeMode
  canLight?: boolean
  canDark?: boolean
  onThemeMode: (mode: ThemeMode) => void
  onSetLocale: (l: Locale) => void
  onRefresh: () => void
  onError: (title: string, e: unknown) => void
}

export const AppSettingsPage: React.FC<Props> = ({
  state, locale, locales, themeMode, canLight = true, canDark = true, onThemeMode, onSetLocale, onRefresh, onError,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const { host, config, optimizations } = state
  const quitMode = state.quit_mode

  const [shortcutBusy, setShortcutBusy] = useState(false)
  const [shortcutsExpanded, setShortcutsExpanded] = useState(false)
  const [confirmResetShortcuts, setConfirmResetShortcuts] = useState(false)
  const [editorState, setEditorState] = useState<{ mode: ShortcutEditorMode; target?: ShortcutBinding } | null>(null)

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

  const pickDataRoot = guard(async () => {
    const dir = await api.PickDirectory(tr('hostDataRoot'))
    if (dir) await api.SetDataRoot(dir)
  })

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
              <div className="row-sub mono">{config.data_root}</div>
            </div>
            <div className="row-right"><Button onClick={pickDataRoot}>{tr('choose')}</Button></div>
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
    </div>
  )
}

import { Keyboard, X } from 'lucide-react'
import React, { useEffect, useRef, useState } from 'react'
import '../i18n/domains/settings.gen'
import { I18nKey, t } from '../i18n'
import {
  domEventToCanonicalKey,
  FN_KEYS_1_12,
  isModifierDomCode,
  isStandaloneSafeWinKey,
  KeyPickOption,
  MAC_EDIT_KEYS,
  MAC_EXT_FN_KEYS,
  MAC_MOD_META,
  MAC_NAV_KEYS,
  macKeycaps,
  shortcutDisplayLabel,
  sortMacMods,
  sortWinMods,
  WIN_MOD_META,
  WIN_SPECIAL_KEYS,
  winKeycaps,
  winTriggerSignature,
} from '../lib/shortcuts'
import { Locale, ShortcutBinding, ShortcutMacMod, ShortcutWinMod } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'

export type ShortcutEditorMode = 'add' | 'mac' | 'win'

interface Props {
  locale: Locale
  mode: ShortcutEditorMode
  initial?: ShortcutBinding
  existing: ShortcutBinding[]
  busy?: boolean
  onClose: () => void
  onSave: (binding: ShortcutBinding) => Promise<void> | void
}

export const ShortcutEditorDialog: React.FC<Props> = ({
  locale,
  mode,
  initial,
  existing,
  busy = false,
  onClose,
  onSave,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)

  const [label, setLabel] = useState(initial?.label ?? '')
  const [macMods, setMacMods] = useState<ShortcutMacMod[]>(() => sortMacMods(initial?.mac_mods ?? (mode === 'add' ? ['cmd'] : [])))
  const [macKey, setMacKey] = useState<string>(initial?.mac_key ?? '')
  const [winMods, setWinMods] = useState<ShortcutWinMod[]>(() => sortWinMods(initial?.win_mods ?? (mode === 'add' ? ['ctrl'] : [])))
  const [winKey, setWinKey] = useState<string>(initial?.win_key ?? '')
  const [capturing, setCapturing] = useState<'mac' | 'win' | null>(null)
  const [err, setErr] = useState('')

  const macCaptureRef = useRef<HTMLDivElement>(null)
  const winCaptureRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const timer = window.setTimeout(() => {
      if (mode === 'mac') {
        macCaptureRef.current?.focus({ preventScroll: true })
      } else if (mode === 'win') {
        winCaptureRef.current?.focus({ preventScroll: true })
      }
    }, 30)
    return () => window.clearTimeout(timer)
  }, [mode])

  const showMac = mode === 'add' || mode === 'mac'
  const showWin = mode === 'add' || mode === 'win'

  const toggleMacMod = (mod: ShortcutMacMod) => {
    setErr('')
    setMacMods((prev) =>
      prev.includes(mod) ? prev.filter((m) => m !== mod) : sortMacMods([...prev, mod]),
    )
  }

  const toggleWinMod = (mod: ShortcutWinMod) => {
    setErr('')
    setWinMods((prev) =>
      prev.includes(mod) ? prev.filter((m) => m !== mod) : sortWinMods([...prev, mod]),
    )
  }

  const handleMacKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    e.preventDefault()
    e.stopPropagation()
    if (isModifierDomCode(e.code)) return
    const key = domEventToCanonicalKey(e.nativeEvent, 'mac')
    if (!key) return
    setErr('')
    setMacKey(key)
  }

  const handleWinKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    e.preventDefault()
    e.stopPropagation()
    if (isModifierDomCode(e.code)) return
    const key = domEventToCanonicalKey(e.nativeEvent, 'win')
    if (!key) return
    setErr('')
    const pressedMods: ShortcutWinMod[] = []
    if (e.ctrlKey) pressedMods.push('ctrl')
    if (e.altKey) pressedMods.push('alt')
    if (e.shiftKey) pressedMods.push('shift')
    if (e.metaKey) pressedMods.push('win')
    // If the user pressed modifiers together with the key, adopt them directly;
    // if they tapped a plain key after clicking Win/Alt chips above, keep their
    // clicked modifiers so host-reserved combos (Alt+F4, Win+Space) stay easy.
    if (pressedMods.length > 0) {
      setWinMods(sortWinMods(pressedMods))
    } else if (isStandaloneSafeWinKey(key)) {
      setWinMods([])
    }
    setWinKey(key)
  }

  const validate = (): string => {
    if (!winKey) return tr('shortcutErrEmptyWin')
    if (!isStandaloneSafeWinKey(winKey)) {
      const hasPrimary = winMods.includes('ctrl') || winMods.includes('alt') || winMods.includes('win')
      if (!hasPrimary) return tr('shortcutErrBareWinKey')
    }
    if (!macKey && macMods.length === 0) return tr('shortcutErrEmptyMac')

    const willBeEnabled = initial ? initial.enabled : true
    if (willBeEnabled) {
      const sig = winTriggerSignature(winMods, winKey)
      const dup = existing.find(
        (b) => b.enabled && b.id !== initial?.id && winTriggerSignature(b.win_mods, b.win_key) === sig,
      )
      if (dup) {
        return tr('shortcutErrDuplicateWin', { other: shortcutDisplayLabel(locale, dup) })
      }
    }
    return ''
  }

  const handleSubmit = async () => {
    const validationErr = validate()
    if (validationErr) {
      setErr(validationErr)
      return
    }
    const next: ShortcutBinding = {
      id: initial?.id || `custom-${Date.now()}`,
      label: label.trim(),
      enabled: initial ? initial.enabled : true,
      builtin: initial?.builtin ?? false,
      win_mods: sortWinMods(winMods),
      win_key: winKey,
      mac_mods: sortMacMods(macMods),
      mac_key: macKey,
    }
    try {
      await onSave(next)
      onClose()
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    }
  }

  const title = mode === 'add'
    ? tr('shortcutDialogAddTitle')
    : mode === 'mac'
      ? tr('shortcutDialogEditMacTitle')
      : tr('shortcutDialogEditWinTitle')

  const macCaps = macKeycaps(macMods, macKey)
  const winCaps = winKeycaps(winMods, winKey)

  const renderKeyGrid = (options: KeyPickOption[], activeKey: string, onPick: (k: string) => void) => (
    <div className="kbd-pick-grid">
      {options.map((opt) => (
        <button
          key={opt.key}
          type="button"
          className="kbd-pick-btn"
          aria-pressed={activeKey === opt.key}
          onClick={() => {
            setErr('')
            onPick(opt.key)
          }}
        >
          <span className="kbd-pick-sym">{opt.symbol}</span>
          {opt.sub && <span className="kbd-pick-sub">{opt.sub}</span>}
        </button>
      ))}
    </div>
  )

  return (
    <Modal
      title={title}
      subtitle={initial ? shortcutDisplayLabel(locale, initial) : tr('shortcutDialogSub')}
      closeLabel={tr('close')}
      dismissable={!busy}
      onClose={onClose}
      className="shortcut-dialog"
    >
      <div className="dialog-body shortcut-dialog-body">
        {mode === 'add' && (
          <div className="field">
            <label htmlFor="shortcut-label">{tr('shortcutLabelField')}</label>
            <input
              id="shortcut-label"
              className="input"
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder={tr('shortcutLabelPlaceholder')}
              autoComplete="off"
            />
          </div>
        )}

        {showMac && (
          <div className="shortcut-editor-block">
            <div className="shortcut-block-head">
              <span className="shortcut-block-title">{tr('shortcutMacSection')}</span>
              {macKey && (
                <button
                  type="button"
                  className="shortcut-clear-btn"
                  onClick={() => { setMacKey(''); setErr('') }}
                >
                  <X size={12} aria-hidden="true" />
                  {tr('shortcutClearKey')}
                </button>
              )}
            </div>

            <div
              ref={macCaptureRef}
              tabIndex={0}
              role="textbox"
              aria-label={tr('shortcutMacSection')}
              data-shortcut-capturing={capturing === 'mac' ? 'true' : undefined}
              className={`kbd-capture${capturing === 'mac' ? ' is-listening' : ''}`}
              onFocus={() => setCapturing('mac')}
              onBlur={() => setCapturing((cur) => (cur === 'mac' ? null : cur))}
              onKeyDown={handleMacKeyDown}
            >
              <div className="kbd-capture-caps">
                {macCaps.length > 0 ? (
                  macCaps.map((c, idx) => (
                    <kbd key={`${c}-${idx}`} className="kbd-cap kbd-cap-mac">{c}</kbd>
                  ))
                ) : (
                  <span className="kbd-capture-placeholder">
                    <Keyboard size={14} aria-hidden="true" />
                    {tr('shortcutClickToCapture')}
                  </span>
                )}
              </div>
              <span className="kbd-capture-hint">
                {capturing === 'mac' ? tr('shortcutListening') : tr('shortcutCaptureMacHint')}
              </span>
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutMacModsLabel')}</div>
              <div className="kbd-mod-row">
                {MAC_MOD_META.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    className="kbd-pick-btn kbd-pick-mod"
                    aria-pressed={macMods.includes(m.id)}
                    onClick={() => toggleMacMod(m.id)}
                  >
                    <span className="kbd-pick-sym">{m.symbol}</span>
                    <span className="kbd-pick-sub">{m.name}</span>
                  </button>
                ))}
              </div>
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutMacSpecialEdit')}</div>
              {renderKeyGrid(MAC_EDIT_KEYS, macKey, setMacKey)}
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutMacSpecialNav')}</div>
              {renderKeyGrid(MAC_NAV_KEYS, macKey, setMacKey)}
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutMacSpecialExtFn')}</div>
              {renderKeyGrid(MAC_EXT_FN_KEYS, macKey, setMacKey)}
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutMacSpecialFn')}</div>
              {renderKeyGrid(FN_KEYS_1_12, macKey, setMacKey)}
            </div>
          </div>
        )}

        {showWin && (
          <div className="shortcut-editor-block">
            <div className="shortcut-block-head">
              <span className="shortcut-block-title">{tr('shortcutWinSection')}</span>
              {winKey && (
                <button
                  type="button"
                  className="shortcut-clear-btn"
                  onClick={() => { setWinKey(''); setErr('') }}
                >
                  <X size={12} aria-hidden="true" />
                  {tr('shortcutClearKey')}
                </button>
              )}
            </div>

            <div
              ref={winCaptureRef}
              tabIndex={0}
              role="textbox"
              aria-label={tr('shortcutWinSection')}
              data-shortcut-capturing={capturing === 'win' ? 'true' : undefined}
              className={`kbd-capture${capturing === 'win' ? ' is-listening' : ''}`}
              onFocus={() => setCapturing('win')}
              onBlur={() => setCapturing((cur) => (cur === 'win' ? null : cur))}
              onKeyDown={handleWinKeyDown}
            >
              <div className="kbd-capture-caps">
                {winCaps.length > 0 ? (
                  winCaps.map((c, idx) => (
                    <kbd key={`${c}-${idx}`} className="kbd-cap">{c}</kbd>
                  ))
                ) : (
                  <span className="kbd-capture-placeholder">
                    <Keyboard size={14} aria-hidden="true" />
                    {tr('shortcutClickToCapture')}
                  </span>
                )}
              </div>
              <span className="kbd-capture-hint">
                {capturing === 'win' ? tr('shortcutListening') : tr('shortcutCaptureWinHint')}
              </span>
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutWinModsLabel')}</div>
              <div className="kbd-mod-row">
                {WIN_MOD_META.map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    className="kbd-pick-btn kbd-pick-mod"
                    aria-pressed={winMods.includes(m.id)}
                    onClick={() => toggleWinMod(m.id)}
                  >
                    <span className="kbd-pick-sym">{m.label}</span>
                  </button>
                ))}
              </div>
            </div>

            <div className="shortcut-pick-group">
              <div className="shortcut-pick-label">{tr('shortcutWinSpecialKeys')}</div>
              {renderKeyGrid([...WIN_SPECIAL_KEYS, ...FN_KEYS_1_12], winKey, setWinKey)}
            </div>
          </div>
        )}

        {err && <div className="notice notice-error" role="alert">{err}</div>}
      </div>

      <div className="dialog-foot">
        <Button onClick={onClose} disabled={busy}>{tr('cancel')}</Button>
        <Button variant="primary" busy={busy} onClick={() => void handleSubmit()}>{tr('shortcutSave')}</Button>
      </div>
    </Modal>
  )
}

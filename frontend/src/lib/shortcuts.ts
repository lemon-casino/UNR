import '../i18n/domains/settings.gen'
import { I18nKey, t } from '../i18n'
import { Locale, ShortcutBinding, ShortcutMacMod, ShortcutWinMod } from '../types'

export const WIN_MOD_ORDER: ShortcutWinMod[] = ['ctrl', 'alt', 'shift', 'win']
export const MAC_MOD_ORDER: ShortcutMacMod[] = ['ctrl', 'opt', 'shift', 'cmd']

export interface MacModMeta {
  id: ShortcutMacMod
  symbol: string
  name: string
}

export const MAC_MOD_META: MacModMeta[] = [
  { id: 'cmd', symbol: '⌘', name: 'Command' },
  { id: 'opt', symbol: '⌥', name: 'Option' },
  { id: 'ctrl', symbol: '⌃', name: 'Control' },
  { id: 'shift', symbol: '⇧', name: 'Shift' },
]

export interface WinModMeta {
  id: ShortcutWinMod
  label: string
}

export const WIN_MOD_META: WinModMeta[] = [
  { id: 'ctrl', label: 'Ctrl' },
  { id: 'alt', label: 'Alt' },
  { id: 'shift', label: 'Shift' },
  { id: 'win', label: 'Win' },
]

export interface KeyPickOption {
  key: string
  symbol: string
  sub?: string
}

export const MAC_EDIT_KEYS: KeyPickOption[] = [
  { key: 'backspace', symbol: '⌫', sub: 'Delete' },
  { key: 'delete', symbol: '⌦', sub: 'Fwd Del' },
  { key: 'ret', symbol: '↩', sub: 'Return' },
  { key: 'kp_enter', symbol: '⌤', sub: 'Enter' },
  { key: 'esc', symbol: '⎋', sub: 'Esc' },
  { key: 'tab', symbol: '⇥', sub: 'Tab' },
  { key: 'spc', symbol: '␣', sub: 'Space' },
  { key: 'caps_lock', symbol: '⇪', sub: 'Caps' },
]

export const MAC_NAV_KEYS: KeyPickOption[] = [
  { key: 'left', symbol: '←' },
  { key: 'right', symbol: '→' },
  { key: 'up', symbol: '↑' },
  { key: 'down', symbol: '↓' },
  { key: 'home', symbol: '↖', sub: 'Home' },
  { key: 'end', symbol: '↘', sub: 'End' },
  { key: 'pgup', symbol: '⇞', sub: 'PgUp' },
  { key: 'pgdn', symbol: '⇟', sub: 'PgDn' },
]

export const MAC_EXT_FN_KEYS: KeyPickOption[] = [
  { key: 'f13', symbol: 'F13' },
  { key: 'f14', symbol: 'F14' },
  { key: 'f15', symbol: 'F15' },
  { key: 'f16', symbol: 'F16' },
  { key: 'f17', symbol: 'F17' },
  { key: 'f18', symbol: 'F18' },
  { key: 'f19', symbol: 'F19' },
]

export const FN_KEYS_1_12: KeyPickOption[] = [
  { key: 'f1', symbol: 'F1' },
  { key: 'f2', symbol: 'F2' },
  { key: 'f3', symbol: 'F3' },
  { key: 'f4', symbol: 'F4' },
  { key: 'f5', symbol: 'F5' },
  { key: 'f6', symbol: 'F6' },
  { key: 'f7', symbol: 'F7' },
  { key: 'f8', symbol: 'F8' },
  { key: 'f9', symbol: 'F9' },
  { key: 'f10', symbol: 'F10' },
  { key: 'f11', symbol: 'F11' },
  { key: 'f12', symbol: 'F12' },
]

export const WIN_SPECIAL_KEYS: KeyPickOption[] = [
  { key: 'printscreen', symbol: 'PrtSc' },
  { key: 'insert', symbol: 'Ins' },
  { key: 'delete', symbol: 'Del' },
  { key: 'backspace', symbol: 'Backspace' },
  { key: 'spc', symbol: 'Space' },
  { key: 'tab', symbol: 'Tab' },
  { key: 'esc', symbol: 'Esc' },
  { key: 'ret', symbol: 'Enter' },
  { key: 'apps', symbol: 'Menu' },
  { key: 'left', symbol: '←' },
  { key: 'right', symbol: '→' },
  { key: 'up', symbol: '↑' },
  { key: 'down', symbol: '↓' },
  { key: 'home', symbol: 'Home' },
  { key: 'end', symbol: 'End' },
  { key: 'pgup', symbol: 'PgUp' },
  { key: 'pgdn', symbol: 'PgDn' },
]

const STANDALONE_SAFE_WIN_KEYS = new Set([
  'printscreen', 'insert', 'delete', 'apps', 'pause', 'caps_lock',
  'home', 'end', 'pgup', 'pgdn',
  'f1', 'f2', 'f3', 'f4', 'f5', 'f6', 'f7', 'f8', 'f9', 'f10', 'f11', 'f12',
])

export function isStandaloneSafeWinKey(key: string): boolean {
  return STANDALONE_SAFE_WIN_KEYS.has(key.toLowerCase())
}

export function sortWinMods(mods: ShortcutWinMod[]): ShortcutWinMod[] {
  const set = new Set(mods)
  return WIN_MOD_ORDER.filter((m) => set.has(m))
}

export function sortMacMods(mods: ShortcutMacMod[]): ShortcutMacMod[] {
  const set = new Set(mods)
  return MAC_MOD_ORDER.filter((m) => set.has(m))
}

const MAC_KEY_LABELS: Record<string, string> = {
  backspace: '⌫',
  delete: '⌦',
  ret: '↩',
  kp_enter: '⌤',
  esc: '⎋',
  tab: '⇥',
  spc: '␣',
  caps_lock: '⇪',
  left: '←',
  right: '→',
  up: '↑',
  down: '↓',
  home: '↖',
  end: '↘',
  pgup: '⇞',
  pgdn: '⇟',
  minus: '-',
  equal: '=',
  bracket_left: '[',
  bracket_right: ']',
  backslash: '\\',
  semicolon: ';',
  apostrophe: "'",
  grave_accent: '`',
  comma: ',',
  dot: '.',
  slash: '/',
}

const WIN_KEY_LABELS: Record<string, string> = {
  backspace: 'Backspace',
  delete: 'Del',
  ret: 'Enter',
  kp_enter: 'NumEnter',
  esc: 'Esc',
  tab: 'Tab',
  spc: 'Space',
  caps_lock: 'CapsLock',
  printscreen: 'PrtSc',
  insert: 'Ins',
  apps: 'Menu',
  pause: 'Pause',
  left: '←',
  right: '→',
  up: '↑',
  down: '↓',
  home: 'Home',
  end: 'End',
  pgup: 'PgUp',
  pgdn: 'PgDn',
  minus: '-',
  equal: '=',
  bracket_left: '[',
  bracket_right: ']',
  backslash: '\\',
  semicolon: ';',
  apostrophe: "'",
  grave_accent: '`',
  comma: ',',
  dot: '.',
  slash: '/',
}

export function formatMacMod(mod: ShortcutMacMod): string {
  switch (mod) {
    case 'cmd': return '⌘'
    case 'opt': return '⌥'
    case 'ctrl': return '⌃'
    case 'shift': return '⇧'
  }
}

export function formatWinMod(mod: ShortcutWinMod): string {
  switch (mod) {
    case 'ctrl': return 'Ctrl'
    case 'alt': return 'Alt'
    case 'shift': return 'Shift'
    case 'win': return 'Win'
  }
}

export function formatMacKey(key: string): string {
  const k = key.toLowerCase()
  if (!k) return ''
  if (MAC_KEY_LABELS[k]) return MAC_KEY_LABELS[k]
  return k.toUpperCase()
}

export function formatWinKey(key: string): string {
  const k = key.toLowerCase()
  if (!k) return ''
  if (WIN_KEY_LABELS[k]) return WIN_KEY_LABELS[k]
  return k.toUpperCase()
}

export function macKeycaps(mods: ShortcutMacMod[], key: string): string[] {
  const caps = sortMacMods(mods).map(formatMacMod)
  if (key) caps.push(formatMacKey(key))
  return caps
}

export function winKeycaps(mods: ShortcutWinMod[], key: string): string[] {
  const caps = sortWinMods(mods).map(formatWinMod)
  if (key) caps.push(formatWinKey(key))
  return caps
}

const DOM_CODE_MAP: Record<string, string> = {
  Backspace: 'backspace',
  Delete: 'delete',
  Enter: 'ret',
  NumpadEnter: 'kp_enter',
  Tab: 'tab',
  Space: 'spc',
  Escape: 'esc',
  CapsLock: 'caps_lock',
  ArrowLeft: 'left',
  ArrowRight: 'right',
  ArrowUp: 'up',
  ArrowDown: 'down',
  Home: 'home',
  End: 'end',
  PageUp: 'pgup',
  PageDown: 'pgdn',
  PrintScreen: 'printscreen',
  Insert: 'insert',
  ContextMenu: 'apps',
  Pause: 'pause',
  Minus: 'minus',
  Equal: 'equal',
  BracketLeft: 'bracket_left',
  BracketRight: 'bracket_right',
  Backslash: 'backslash',
  Semicolon: 'semicolon',
  Quote: 'apostrophe',
  Backquote: 'grave_accent',
  Comma: 'comma',
  Period: 'dot',
  Slash: 'slash',
}

const MODIFIER_CODES = new Set([
  'ControlLeft', 'ControlRight',
  'AltLeft', 'AltRight',
  'ShiftLeft', 'ShiftRight',
  'MetaLeft', 'MetaRight',
])

export function isModifierDomCode(code: string): boolean {
  return MODIFIER_CODES.has(code)
}

/**
 * Maps a DOM KeyboardEvent to a canonical key ID using physical `e.code`
 * (immune to Shift / IME symbol mutations).
 */
export function domEventToCanonicalKey(e: Pick<KeyboardEvent, 'code'>, side: 'win' | 'mac'): string | null {
  const code = e.code
  if (!code || MODIFIER_CODES.has(code)) return null
  if (/^Key([A-Z])$/.test(code)) {
    return code.slice(3).toLowerCase()
  }
  if (/^Digit([0-9])$/.test(code)) {
    return code.slice(5)
  }
  const fnMatch = /^F(\d+)$/.exec(code)
  if (fnMatch) {
    const n = Number(fnMatch[1])
    if (n >= 1 && n <= (side === 'mac' ? 19 : 12)) {
      return `f${n}`
    }
    return null
  }
  const mapped = DOM_CODE_MAP[code]
  if (!mapped) return null
  if (side === 'mac' && (mapped === 'printscreen' || mapped === 'insert' || mapped === 'apps' || mapped === 'pause')) {
    return null
  }
  return mapped
}

const BUILTIN_PRESET_KEYS: Record<string, I18nKey> = {
  copy: 'shortcutPreset_copy',
  paste: 'shortcutPreset_paste',
  cut: 'shortcutPreset_cut',
  select_all: 'shortcutPreset_select_all',
  undo: 'shortcutPreset_undo',
  redo: 'shortcutPreset_redo',
  redo_shift: 'shortcutPreset_redo_shift',
  save: 'shortcutPreset_save',
  find: 'shortcutPreset_find',
  close_tab: 'shortcutPreset_close_tab',
  new_tab: 'shortcutPreset_new_tab',
  reopen_tab: 'shortcutPreset_reopen_tab',
  new_window: 'shortcutPreset_new_window',
  reload: 'shortcutPreset_reload',
  address_bar: 'shortcutPreset_address_bar',
  print: 'shortcutPreset_print',
  quit_app: 'shortcutPreset_quit_app',
  spotlight: 'shortcutPreset_spotlight',
  delete_word: 'shortcutPreset_delete_word',
  word_left: 'shortcutPreset_word_left',
  word_right: 'shortcutPreset_word_right',
  screenshot_area: 'shortcutPreset_screenshot_area',
  terminal_sigint: 'shortcutPreset_terminal_sigint',
  force_quit: 'shortcutPreset_force_quit',
  lock_screen: 'shortcutPreset_lock_screen',
  switch_input: 'shortcutPreset_switch_input',
}

export function shortcutDisplayLabel(locale: Locale, b: ShortcutBinding): string {
  if (b.label?.trim()) return b.label.trim()
  const key = BUILTIN_PRESET_KEYS[b.id]
  if (key) return t(locale, key)
  const mac = macKeycaps(b.mac_mods, b.mac_key).join(' ')
  const win = winKeycaps(b.win_mods, b.win_key).join('+')
  return mac && win ? `${win} → ${mac}` : b.id
}

export function winTriggerSignature(mods: ShortcutWinMod[], key: string): string {
  return `${sortWinMods(mods).join('+')}+${key.toLowerCase()}`
}

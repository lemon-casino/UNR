import type { I18nKey } from '../i18n'
import type { ColorPaletteId } from '../types'

export interface PaletteOption {
  id: ColorPaletteId
  labelKey: I18nKey
  descKey: I18nKey
  /** Visual preview swatches (light accent, secondary glow, dark accent). */
  swatches: [string, string, string]
}

export const DEFAULT_PALETTE: ColorPaletteId = 'cobalt'

export const PALETTE_STORAGE_KEY = 'lemon-unr-palette'

export const COLOR_PALETTES: readonly PaletteOption[] = [
  {
    id: 'cobalt',
    labelKey: 'paletteCobalt',
    descKey: 'paletteCobaltDesc',
    swatches: ['#2563eb', '#0ea5e9', '#6366f1'],
  },
  {
    id: 'lemon',
    labelKey: 'paletteLemon',
    descKey: 'paletteLemonDesc',
    swatches: ['#16a34a', '#84cc16', '#eab308'],
  },
  {
    id: 'aurora',
    labelKey: 'paletteAurora',
    descKey: 'paletteAuroraDesc',
    swatches: ['#7c3aed', '#a855f7', '#ec4899'],
  },
  {
    id: 'emerald',
    labelKey: 'paletteEmerald',
    descKey: 'paletteEmeraldDesc',
    swatches: ['#0d9488', '#10b981', '#06b6d4'],
  },
  {
    id: 'sunset',
    labelKey: 'paletteSunset',
    descKey: 'paletteSunsetDesc',
    swatches: ['#ea580c', '#f59e0b', '#f43f5e'],
  },
  {
    id: 'graphite',
    labelKey: 'paletteGraphite',
    descKey: 'paletteGraphiteDesc',
    swatches: ['#334155', '#64748b', '#0ea5e9'],
  },
] as const

export function isValidPalette(v: unknown): v is ColorPaletteId {
  return COLOR_PALETTES.some((p) => p.id === v)
}

export function loadSavedPalette(): ColorPaletteId {
  try {
    const saved = localStorage.getItem(PALETTE_STORAGE_KEY)
    if (isValidPalette(saved)) return saved
  } catch {
    // ignore storage errors
  }
  return DEFAULT_PALETTE
}

export function savePalette(id: ColorPaletteId): void {
  try {
    localStorage.setItem(PALETTE_STORAGE_KEY, id)
  } catch {
    // ignore storage errors
  }
}

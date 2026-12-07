import * as Menu from '@radix-ui/react-dropdown-menu'
import { Check, Palette } from 'lucide-react'
import React from 'react'
import { I18nKey, localeDir, t } from '../i18n'
import { COLOR_PALETTES } from '../lib/palettes'
import { ColorPaletteId, Locale } from '../types'
import { Tip } from '../ui/controls'

interface PickerProps {
  locale: Locale
  palette: ColorPaletteId
  pluginThemeActive?: boolean
  onSelect: (id: ColorPaletteId) => void
}

/** Floating Liquid Glass palette popover triggered from the top studio bar. */
export const PalettePickerPopover: React.FC<PickerProps> = ({
  locale,
  palette,
  pluginThemeActive,
  onSelect,
}) => {
  const tr = (k: I18nKey) => t(locale, k)
  const current = COLOR_PALETTES.find((p) => p.id === palette) ?? COLOR_PALETTES[0]

  return (
    <Menu.Root dir={localeDir(locale)}>
      <Tip label={tr('paletteTitle')}>
        <Menu.Trigger asChild>
          <button
            type="button"
            className="glass-pill-btn palette-trigger"
            aria-label={tr('paletteTitle')}
          >
            <span className="palette-dots" aria-hidden="true">
              <span className="palette-dot" style={{ background: current.swatches[0] }} />
              <span className="palette-dot" style={{ background: current.swatches[1] }} />
            </span>
            <Palette size={13} aria-hidden="true" />
          </button>
        </Menu.Trigger>
      </Tip>
      <Menu.Portal>
        <Menu.Content
          className="palette-popover menu"
          align="end"
          sideOffset={8}
          collisionPadding={12}
        >
          <div className="palette-popover-head">
            <div className="palette-popover-title">{tr('paletteTitle')}</div>
            <div className="palette-popover-sub">{tr('paletteDesc')}</div>
          </div>
          {pluginThemeActive && (
            <div className="palette-plugin-note">{tr('palettePluginOverride')}</div>
          )}
          <div className="palette-grid" role="radiogroup" aria-label={tr('paletteTitle')}>
            {COLOR_PALETTES.map((p) => {
              const active = p.id === palette
              return (
                <button
                  key={p.id}
                  type="button"
                  role="radio"
                  aria-checked={active}
                  className={`palette-swatch-card${active ? ' is-active' : ''}`}
                  onClick={() => onSelect(p.id)}
                >
                  <span className="palette-swatch-bar" aria-hidden="true">
                    {p.swatches.map((hex, i) => (
                      <span key={i} style={{ background: hex }} />
                    ))}
                  </span>
                  <span className="palette-swatch-meta">
                    <span className="palette-swatch-name">{tr(p.labelKey)}</span>
                    {active && <Check size={13} className="palette-swatch-check" aria-hidden="true" />}
                  </span>
                </button>
              )
            })}
          </div>
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  )
}

/** Inline 6-palette visual card grid for Settings -> Appearance. */
export const PaletteGrid: React.FC<PickerProps> = ({
  locale,
  palette,
  pluginThemeActive,
  onSelect,
}) => {
  const tr = (k: I18nKey) => t(locale, k)
  return (
    <div className="palette-settings-wrap">
      {pluginThemeActive && (
        <div className="palette-plugin-note">{tr('palettePluginOverride')}</div>
      )}
      <div className="palette-grid palette-grid-wide" role="radiogroup" aria-label={tr('paletteTitle')}>
        {COLOR_PALETTES.map((p) => {
          const active = p.id === palette
          return (
            <button
              key={p.id}
              type="button"
              role="radio"
              aria-checked={active}
              className={`palette-swatch-card palette-swatch-card-lg${active ? ' is-active' : ''}`}
              onClick={() => onSelect(p.id)}
            >
              <span className="palette-swatch-bar" aria-hidden="true">
                {p.swatches.map((hex, i) => (
                  <span key={i} style={{ background: hex }} />
                ))}
              </span>
              <span className="palette-swatch-meta">
                <span className="palette-swatch-name">{tr(p.labelKey)}</span>
                {active && <Check size={13} className="palette-swatch-check" aria-hidden="true" />}
              </span>
              <span className="palette-swatch-desc">{tr(p.descKey)}</span>
            </button>
          )
        })}
      </div>
    </div>
  )
}

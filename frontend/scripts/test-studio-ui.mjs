import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { loadTestModule } from './load-test-module.mjs'

const here = path.dirname(fileURLToPath(import.meta.url))
const srcDir = path.resolve(here, '..', 'src')

const { COLOR_PALETTES, DEFAULT_PALETTE, isValidPalette } = await loadTestModule(
  `export * from './lib/palettes'`
)

const tokensCss = readFileSync(path.join(srcDir, 'styles', 'tokens.css'), 'utf8')
const appCss = readFileSync(path.join(srcDir, 'styles', 'app.css'), 'utf8')
const fleetTsx = readFileSync(path.join(srcDir, 'components', 'VMFleetPage.tsx'), 'utf8')
const sidebarTsx = readFileSync(path.join(srcDir, 'components', 'Sidebar.tsx'), 'utf8')

test('COLOR_PALETTES registers 6 dual-mode palettes with valid hex swatches', () => {
  assert.equal(DEFAULT_PALETTE, 'cobalt')
  assert.equal(COLOR_PALETTES.length, 6)
  const ids = COLOR_PALETTES.map((p) => p.id)
  assert.deepEqual(ids, ['cobalt', 'lemon', 'aurora', 'emerald', 'sunset', 'graphite'])

  for (const p of COLOR_PALETTES) {
    assert.equal(isValidPalette(p.id), true)
    assert.equal(p.swatches.length, 3)
    for (const hex of p.swatches) {
      assert.match(hex, /^#[0-9a-f]{6}$/i, `palette ${p.id} swatch ${hex} must be #rrggbb`)
    }
  }

  assert.equal(isValidPalette('unknown'), false)
  assert.equal(isValidPalette(''), false)
  assert.equal(isValidPalette(null), false)
  assert.equal(isValidPalette(42), false)
})

test('tokens.css defines Light and Dark overrides for every non-default palette and Liquid Glass tokens', () => {
  for (const token of [
    '--studio-ambient-bg',
    '--glass-card-bg',
    '--glass-pill-bg',
    '--glass-pill-shadow',
    '--glass-btn-primary-bg',
    '--kpi-cpu',
    '--kpi-mem',
    '--kpi-disk',
    '--kpi-gpu',
    '--os-macos',
    '--os-linux',
    '--os-android',
  ]) {
    assert.ok(tokensCss.includes(`${token}:`), `tokens.css missing ${token}`)
  }

  for (const p of COLOR_PALETTES) {
    if (p.id === DEFAULT_PALETTE) continue
    assert.ok(
      tokensCss.includes(`:root[data-palette="${p.id}"]`),
      `tokens.css missing light selector for palette ${p.id}`
    )
    assert.ok(
      tokensCss.includes(`:root[data-theme="dark"][data-palette="${p.id}"]`),
      `tokens.css missing dark selector for palette ${p.id}`
    )
  }
})

test('Liquid Glass styling uses zero backdrop-filter rules (WebView2 software compositing safety)', () => {
  const stripComments = (css) => css.replace(/\/\*[\s\S]*?\*\//g, '')
  assert.doesNotMatch(stripComments(tokensCss), /backdrop-filter\s*:/i)
  assert.doesNotMatch(stripComments(appCss), /backdrop-filter\s*:/i)
})

test('VMFleetPage derives OS tabs dynamically without hardcoding an unintegrated Windows tab', () => {
  assert.ok(fleetTsx.includes('availableOS'), 'VMFleetPage should compute dynamic availableOS tabs')
  assert.doesNotMatch(fleetTsx, /['"]windows['"]\s*[,:]/i, 'VMFleetPage must not hardcode an unintegrated Windows OS tab')
})

test('Sidebar preserves UI Contract v1 required empty-state and footer hooks', () => {
  assert.ok(sidebarTsx.includes('rg-p-empty'), 'Sidebar must preserve rg-p-empty part class')
  assert.ok(sidebarTsx.includes('data-rg-slot="empty.state"'), 'Sidebar must preserve empty.state slot')
  assert.ok(sidebarTsx.includes('data-rg-slot="sidebar.footer"'), 'Sidebar must preserve sidebar.footer slot')
})

test('Workspace sidebar navigation labels have uniform 4-character length in zh-CN', () => {
  const zhCore = JSON.parse(
    readFileSync(path.resolve(here, '..', '..', 'locales', 'zh-CN', 'core.json'), 'utf8')
  )
  const navKeys = ['navOverview', 'navFleet', 'navInstallers', 'navRuntimes', 'navPlugins', 'navSettings']
  for (const key of navKeys) {
    const val = typeof zhCore[key] === 'string' ? zhCore[key] : zhCore[key]?.message
    assert.equal([...(val ?? '')].length, 4, `${key} ("${val}") should be exactly 4 Chinese characters`)
  }
  assert.equal(zhCore.navInstallers, '镜像市场')
})

test('Image Market covers macOS, Linux (Debian/Ubuntu/Fedora/openSUSE), Android and custom image root', () => {
  const marketTsx = readFileSync(path.join(srcDir, 'components', 'InstallersPage.tsx'), 'utf8')
  const settingsTsx = readFileSync(path.join(srcDir, 'components', 'AppSettingsPage.tsx'), 'utf8')
  for (const token of ['macos', 'linux', 'android', 'ubuntu', 'debian', 'fedora', 'opensuse', 'bliss-os', 'android-x86']) {
    assert.ok(marketTsx.includes(`'${token}'`), `InstallersPage.tsx missing support for ${token}`)
  }
  assert.ok(settingsTsx.includes('SetImageRoot'), 'AppSettingsPage.tsx must wire SetImageRoot')
  assert.ok(settingsTsx.includes('OpenImageRoot'), 'AppSettingsPage.tsx must wire OpenImageRoot')
})

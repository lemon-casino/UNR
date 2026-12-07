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
  const appTsx = readFileSync(path.join(srcDir, 'App.tsx'), 'utf8')
  const ctxActionMatch = /const onSidebarContextAction[\s\S]*?return\s*\n\s*\}/.exec(appTsx)
  assert.ok(ctxActionMatch, 'App.tsx must define onSidebarContextAction')
  assert.ok(!ctxActionMatch[0].includes('setSelected(name)'), 'Opening VM settings from Fleet/Sidebar must open modal in place without navigating to detail view')
  assert.ok(ctxActionMatch[0].includes('openVMSettings'), 'onSidebarContextAction must delegate settings action to openVMSettings')
})

test('Sidebar preserves UI Contract v1 required empty-state and footer hooks', () => {
  assert.ok(sidebarTsx.includes('rg-p-empty'), 'Sidebar must preserve rg-p-empty part class')
  assert.ok(sidebarTsx.includes('data-rg-slot="empty.state"'), 'Sidebar must preserve empty.state slot')
  assert.ok(sidebarTsx.includes('data-rg-slot="sidebar.footer"'), 'Sidebar must preserve sidebar.footer slot')
  assert.ok(
    sidebarTsx.indexOf('sidebar-quick-head') < sidebarTsx.indexOf('nav-workspace'),
    'Sidebar must place Running & Pinned quick access above Workspace navigation',
  )
  assert.ok(sidebarTsx.includes('startWorkspaceDrag'), 'Sidebar must support pointer drag-and-drop reordering for Workspace items')
  assert.ok(sidebarTsx.includes('moveWorkspace'), 'Sidebar must support click up/down reordering for Workspace items')
  assert.ok(sidebarTsx.includes('nav-sort-arrow'), 'Sidebar must render inline up/down sort buttons in sort mode')
})

test('VMPage uses full-width Studio Bento Liquid Glass layout without legacy monitor pedestal', () => {
  const vmTsx = readFileSync(path.join(srcDir, 'components', 'VMPage.tsx'), 'utf8')
  for (const part of ['rg-p-vm-page', 'rg-p-vm-header', 'rg-p-vm-preview', 'rg-p-vm-summary']) {
    assert.ok(vmTsx.includes(part), `VMPage.tsx missing UI Contract part ${part}`)
  }
  for (const cls of ['vm-stage-card', 'vm-bento-grid', 'vm-tech-card']) {
    assert.ok(vmTsx.includes(cls), `VMPage.tsx missing Bento layout class ${cls}`)
  }
  assert.ok(!vmTsx.includes('vm-display-stand'), 'VMPage.tsx must not render legacy monitor pedestal')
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
  for (const token of ['macos', 'linux', 'android', 'ubuntu', 'debian', 'fedora', 'opensuse', 'bliss-os', 'bass-os', 'lineageos-x86', 'primeos', 'android-x86']) {
    assert.ok(marketTsx.includes(`'${token}'`), `InstallersPage.tsx missing support for ${token}`)
  }
  assert.ok(marketTsx.includes('className="release-history"'), 'InstallersPage.tsx must use release-history disclosure styling')
  assert.ok(marketTsx.includes('unifiedActiveDownloads'), 'InstallersPage.tsx must render unified concurrent download queue')
  assert.ok(marketTsx.includes('market-dl-popover'), 'InstallersPage.tsx must host active downloads inside header popover')
  assert.ok(marketTsx.includes('glass-seg market-view-switch'), 'InstallersPage.tsx must style Market / Local switch with glass-seg')
  assert.ok(!marketTsx.includes('fleet-seg'), 'InstallersPage.tsx must not use undefined fleet-seg class')
  const hostTsx = readFileSync(path.join(srcDir, 'components', 'HostView.tsx'), 'utf8')
  assert.ok(hostTsx.includes("config.runtime_channel !== 'stable'"), 'HostView.tsx must default runtime alpha switch ON unless explicitly stable')
  assert.ok(settingsTsx.includes('SetImageRoot'), 'AppSettingsPage.tsx must wire SetImageRoot')
  assert.ok(settingsTsx.includes('OpenImageRoot'), 'AppSettingsPage.tsx must wire OpenImageRoot')
})

test('CreateWizard places Install Image first and prioritizes cached local images', () => {
  const wizardTsx = readFileSync(path.join(srcDir, 'components', 'CreateWizard.tsx'), 'utf8')
  const sourcesMatch = /const SOURCES[\s\S]*?=\s*\[([\s\S]*?)\]/.exec(wizardTsx)
  assert.ok(sourcesMatch, 'CreateWizard.tsx must define SOURCES')
  const firstMode = /mode:\s*'([^']+)'/.exec(sourcesMatch[1])
  assert.equal(firstMode?.[1], 'installer', 'SOURCES[0] must be installer (安装镜像第一位)')
  assert.ok(wizardTsx.includes('readyCachedMac'), 'CreateWizard.tsx must auto-select downloaded macOS installer')
  assert.ok(wizardTsx.includes('cachedMarketISOs'), 'CreateWizard.tsx must auto-select downloaded Linux/Android ISO')
})

test('currentTask keeps stable selection order across concurrent downloads without flickering on updated_at', async () => {
  const { currentTask } = await loadTestModule(`export * from './lib/tasks'`)
  const t1 = {
    id: 'image-download-1', kind: 'image-download', subject: 'Ubuntu', status: 'running',
    installer_phase: 'downloading', started_at: 1000, updated_at: 2000, percent: 20, done: 200, total: 1000, rate: 10,
  }
  const t2 = {
    id: 'image-download-2', kind: 'image-download', subject: 'Debian', status: 'running',
    installer_phase: 'downloading', started_at: 1500, updated_at: 9999, percent: 50, done: 500, total: 1000, rate: 20,
  }
  const res = currentTask({ [t1.id]: t1, [t2.id]: t2 })
  assert.equal(res.running, 2)
  assert.equal(res.task?.id, 'image-download-1', 'primary status bar task must not jump when second concurrent task emits a newer updated_at')
})

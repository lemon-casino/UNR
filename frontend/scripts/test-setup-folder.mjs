import assert from 'node:assert/strict'
import test from 'node:test'
import { loadTestModule } from './load-test-module.mjs'

const {
  nextDataRootSelection,
  resolveVisibleDataRootCheck,
  canSubmitDataRoot,
  shouldShowCustomFreeHint,
  canShowMacOSRestorePoints,
  aspectLockHintKey,
  isImmediateAspectLockOnlySave,
  buildSettingsSaveDiff,
} = await loadTestModule(`
  export * from './lib/setupFolder'
  export * from './lib/restorePoints'
  export * from './lib/displayResolution'
`)

test('setupFolder keeps previous custom feedback while typing and clears across source switches', () => {
  const s0 = { path: 'D:\\VMs\\lemon-unr', source: 'preset', immediate: true, seq: 1 }
  const presetCheck = {
    path: 'D:\\VMs\\lemon-unr',
    source: 'preset',
    result: { path: 'D:\\VMs\\lemon-unr', free_gb: 250, ok: true },
  }
  assert.equal(canSubmitDataRoot(s0, presetCheck), true)

  // Typing in custom input advances seq once per distinct path and keeps prior custom check visible during debounce.
  const s1 = nextDataRootSelection(s0, 'E:\\Data', 'custom', false)
  assert.equal(s1.seq, 2)
  assert.strictEqual(nextDataRootSelection(s1, 'E:\\Data', 'custom', false), s1)
  assert.equal(resolveVisibleDataRootCheck(s1, presetCheck), null)
  assert.equal(canSubmitDataRoot(s1, presetCheck), false)

  const customCheck = {
    path: 'E:\\Data',
    source: 'custom',
    result: { path: 'E:\\Data', free_gb: 512, ok: true },
  }
  const s2 = nextDataRootSelection(s1, 'E:\\Data\\UNR', 'custom', false)
  assert.deepEqual(resolveVisibleDataRootCheck(s2, customCheck), customCheck.result)
  assert.equal(canSubmitDataRoot(s2, customCheck), false)
  assert.equal(shouldShowCustomFreeHint(s2, resolveVisibleDataRootCheck(s2, customCheck)), true)

  // Immediate browse pick for a different path clears stale custom check until re-checked.
  const s3 = nextDataRootSelection(s2, 'F:\\UNR', 'custom', true)
  assert.equal(resolveVisibleDataRootCheck(s3, customCheck), null)
})

test('canShowMacOSRestorePoints recognizes reims-ctl formatted qcow2 paths and hides during install or recovery', () => {
  assert.equal(
    canShowMacOSRestorePoints({
      disk: 'D:\\VMs\\lemon-unr\\data\\reims-ctl\\vms\\tahoe\\disk.qcow2 (qcow2, NVMe)',
      has_installer: false,
      recovery_mode: false,
    }),
    true,
  )
  assert.equal(
    canShowMacOSRestorePoints({
      disk: 'D:\\VMs\\tahoe\\disk.img (raw, VirtIO)',
      has_installer: false,
      recovery_mode: false,
    }),
    false,
  )
  assert.equal(
    canShowMacOSRestorePoints({
      disk: 'D:\\VMs\\tahoe\\disk.qcow2 (qcow2, NVMe)',
      has_installer: true,
      recovery_mode: false,
    }),
    false,
  )
  assert.equal(
    canShowMacOSRestorePoints({
      disk: 'D:\\VMs\\tahoe\\disk.qcow2 (qcow2, NVMe)',
      has_installer: false,
      recovery_mode: true,
    }),
    false,
  )
})

test('aspect ratio lock hints and immediate running save rules match runtime/native capabilities', () => {
  assert.equal(aspectLockHintKey({ running: false, runtimeSupported: true }), 'lockAspectRatioHint')
  assert.equal(aspectLockHintKey({ running: false, runtimeSupported: false }), 'lockAspectRatioFallbackHint')
  assert.equal(aspectLockHintKey({ running: true, runtimeSupported: true, nativeActive: true }), 'lockAspectRatioHint')
  assert.equal(aspectLockHintKey({ running: true, runtimeSupported: true, nativeActive: false }), 'lockAspectRatioRunningFallbackHint')

  assert.equal(
    isImmediateAspectLockOnlySave({ changedFields: ['lock_aspect_ratio'], running: true, nativeActive: false }),
    true,
  )
  assert.equal(
    isImmediateAspectLockOnlySave({ changedFields: ['lock_aspect_ratio'], running: true, nativeActive: true }),
    false,
  )
  assert.equal(
    isImmediateAspectLockOnlySave({ changedFields: ['lock_aspect_ratio', 'cpus'], running: true, nativeActive: false }),
    false,
  )

  const diff = buildSettingsSaveDiff(
    'tahoe',
    ['graphics'],
    { name: 'tahoe', graphics: 'vmware-svga', lock_aspect_ratio: true },
    { auto_resolution: true, lock_aspect_ratio: true },
  )
  assert.equal(diff.auto_resolution, false)
  assert.equal(diff.lock_aspect_ratio, false)
})

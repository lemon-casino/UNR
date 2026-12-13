import type { VMDetail } from '../types'

export function canShowMacOSRestorePoints(
  detail: Pick<VMDetail, 'disk' | 'has_installer' | 'recovery_mode'> | null | undefined,
): boolean {
  if (!detail || detail.has_installer || detail.recovery_mode) return false
  // reims-ctl appends the format and controller to the disk path for display.
  const diskPath = (detail.disk ?? '').trim().replace(/ \([^()]*\)$/, '').trim()
  return /\.qcow2$/i.test(diskPath)
}

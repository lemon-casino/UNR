import React, { useEffect, useState } from 'react'
import '../i18n/domains/settings.gen'
import '../i18n/domains/wizard.gen'
import { I18nKey, parseAppError, t } from '../i18n'
import { DriverSummary, Locale, VMDetail } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { SetGroup, SetRow } from '../ui/settings'
import type { ToastInput } from '../ui/toast'
import { api } from '../wails'
import { SchemaForm } from './SchemaForm'

interface Props {
  locale: Locale
  detail: VMDetail
  running: boolean
  onClose: () => void
  onSaved: () => void
  onDiskChanged: () => void
  onToast: (toast: ToastInput) => void
}

export const DriverSettingsModal: React.FC<Props> = ({
  locale, detail, running, onClose, onSaved, onDiskChanged, onToast,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [driverSummary, setDriverSummary] = useState<DriverSummary | null>(null)
  const [values, setValues] = useState<Record<string, unknown>>(() => ({
    cpus: detail.cpus,
    memory: detail.memory,
    firmware: detail.firmware || (detail.driver_data?.firmware as string) || 'uefi',
    graphics: (detail.driver_data?.graphics as string) || detail.graphics || 'venus',
    hostmem: (detail.driver_data?.hostmem as string) || '4G',
    iso_path: detail.installer_path || (detail.driver_data?.iso_path as string) || '',
    network: detail.network,
    ssh_port: detail.ssh_port ?? 0,
    audio: detail.audio,
    clipboard: Boolean(detail.driver_data?.clipboard ?? true),
    extra_args: detail.extra_args || '',
  }))
  const [saving, setSaving] = useState(false)
  const [diskSizeInput, setDiskSizeInput] = useState(String(detail.driver_data?.disk_size || '64G'))
  const [diskBusy, setDiskBusy] = useState<'resize' | 'compact' | null>(null)
  const [err, setErr] = useState('')

  useEffect(() => {
    let live = true
    api.ListDrivers()
      .then((list) => {
        if (!live) return
        const found = (list ?? []).find((d) => d.id === detail.driver_id) ?? null
        setDriverSummary(found)
      })
      .catch(() => {})
    return () => { live = false }
  }, [detail.driver_id])

  const pickFile = async (key: string, title: string): Promise<string | null> => {
    const pattern = key === 'iso_path' ? '*.iso' : '*.qcow2;*.img;*.raw'
    const p = await api.PickFile(title, pattern)
    return p || null
  }

  const handleSave = async () => {
    setSaving(true)
    setErr('')
    try {
      const issues = await api.ValidateDriverSettings(detail.name, values)
      if (issues && issues.length > 0) {
        setErr(issues[0].message)
        return
      }
      await api.ApplyDriverSettings(detail.name, values)
      onSaved()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setSaving(false)
    }
  }

  const handleResize = async () => {
    if (!diskSizeInput.trim()) return
    setDiskBusy('resize')
    setErr('')
    try {
      const res = await api.ResizeVMDisk(detail.name, diskSizeInput.trim())
      onToast({
        kind: 'ok',
        title: `${tr('driverDiskResizeBtn')}: ${diskSizeInput.trim()}`,
        description: res.guest_expand_cmd || undefined,
      })
      onDiskChanged()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setDiskBusy(null)
    }
  }

  const handleCompact = async () => {
    setDiskBusy('compact')
    setErr('')
    try {
      await api.CompactVMDisk(detail.name)
      onToast({ kind: 'ok', title: tr('driverDiskCompactBtn') })
      onDiskChanged()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setDiskBusy(null)
    }
  }

  return (
    <Modal className="settings-dialog" title={`${tr('settings')} · ${detail.name}`} closeLabel={tr('close')} onClose={onClose}>
      <div className="dialog-body">
        <div className="stack-3">
          {err && <div className="notice notice-error">{err}</div>}
          {driverSummary?.settings_schema && (
            <SchemaForm
              locale={locale}
              schema={driverSummary.settings_schema}
              values={values}
              onChange={setValues}
              onPickFile={pickFile}
            />
          )}
          <SetGroup title={tr('driverDiskResizeTitle')}>
            <SetRow
              title={tr('diskSize')}
              desc={running ? tr('pendingRestartHint') : undefined}
              control={
                <div className="hstack" style={{ gap: 'var(--sp-2)' }}>
                  <input
                    className="input"
                    style={{ width: 110 }}
                    disabled={running || !!diskBusy}
                    value={diskSizeInput}
                    onChange={(e) => setDiskSizeInput(e.target.value)}
                  />
                  <Button disabled={running || !!diskBusy} busy={diskBusy === 'resize'} onClick={() => void handleResize()}>
                    {tr('driverDiskResizeBtn')}
                  </Button>
                  <Button variant="ghost" disabled={running || !!diskBusy} busy={diskBusy === 'compact'} onClick={() => void handleCompact()}>
                    {tr('driverDiskCompactBtn')}
                  </Button>
                </div>
              }
            />
          </SetGroup>
        </div>
      </div>
      <div className="dialog-foot">
        <Button variant="ghost" onClick={onClose}>{tr('cancel')}</Button>
        <Button variant="primary" busy={saving} disabled={saving} onClick={() => void handleSave()}>
          {tr('save')}
        </Button>
      </div>
    </Modal>
  )
}

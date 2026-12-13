import { Cpu, HardDrive, MemoryStick, Plus, RefreshCw, ShieldCheck, Trash } from 'lucide-react'
import React, { useEffect, useState } from 'react'
import '../i18n/domains/settings.gen'
import '../i18n/domains/wizard.gen'
import { I18nKey, t } from '../i18n'
import { formatBytes, gpuCompatHint, gpuKey, gpuMetaLine, sameGPU } from '../lib/format'
import { describeHostWHPX } from '../lib/hypervisor'
import { AppState, InstalledRuntime, Locale, StorageBreakdown, Task } from '../types'
import { Button, IconButton } from '../ui/controls'
import { Switch } from '../ui/settings'
import { api } from '../wails'
import { sameRuntimeId } from '../lib/runtimeStatus'
import { RuntimeOnline } from './RuntimeOnline'

interface Props {
  state: AppState
  locale: Locale
  onRefresh: () => Promise<void>
  onNewVM?: () => void
  onError: (title: string, e: unknown) => void
  onToast?: (title: string) => void
  runtimeTask: Task | null
  onChannel: (alpha: boolean) => void
  onInstallRuntime: (commit: string) => void
  onInstallRuntimeForKind?: (kind: string, commit: string) => void
  onImportRuntime: () => Promise<void>
  onCancelTask: (id: string) => void
}

export const HostView: React.FC<Props> = ({ state, locale, onRefresh, onNewVM, onError, onToast, runtimeTask, onChannel, onInstallRuntime, onInstallRuntimeForKind, onImportRuntime, onCancelTask }) => {
  const [importing, setImporting] = useState(false)
  const [enabling, setEnabling] = useState(false)
  const [savingASLR, setSavingASLR] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState('')
  const [latestRuntimeCommit, setLatestRuntimeCommit] = useState('')
  const [latestVirtioCommit, setLatestVirtioCommit] = useState('')
  const [removing, setRemoving] = useState('')
  const [storage, setStorage] = useState<StorageBreakdown | null>(null)
  const { host, config, runtimes } = state
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const reimsRuntimes = (runtimes ?? []).filter((r) => (r.kind || 'reims-vgpu') === 'reims-vgpu')
  const virtioRuntimes = (runtimes ?? []).filter((r) => r.kind === 'qemu-virtio')
  const extraKinds = Array.from(
    new Set((runtimes ?? []).map((r) => r.kind || 'reims-vgpu').filter((k) => k !== 'reims-vgpu' && k !== 'qemu-virtio')),
  )
  const formatQemuVersion = (v: string) => {
    const s = (v || '').trim().replace(/^QEMU emulator version\s*/i, '')
    if (!s) return ''
    return /^QEMU\b/i.test(s) ? s : `QEMU ${s}`
  }
  const renderInactiveRuntimes = (items: InstalledRuntime[], latestForKind: string) =>
    items.filter((rt) => !rt.active).map((rt) => {
      const rtKind = rt.kind || 'reims-vgpu'
      const rtKey = `${rtKind}/${rt.commit}`
      return (
        <div className="row" key={rtKey}>
          <div className="row-main">
            <div className="row-title">
              <span className="mono">{rt.commit}</span>
              {latestForKind && sameRuntimeId(rt.commit, latestForKind) && (
                <span className="badge badge-ok">{tr('runtimeLatestBadge')}</span>
              )}
            </div>
            <div className="row-sub">{formatQemuVersion(rt.manifest.qemu_version)}</div>
          </div>
          <div className="row-right">
            {confirmDelete === rtKey ? (
              <>
                <Button variant="ghost" disabled={removing === rtKey} onClick={() => setConfirmDelete('')}>
                  {tr('cancel')}
                </Button>
                <Button variant="danger" busy={removing === rtKey} onClick={() => removeRuntime(rtKind, rt.commit)}>
                  {tr('runtimeDeleteConfirm')}
                </Button>
              </>
            ) : (
              <>
                <Button disabled={removing === rtKey} onClick={guard(() => api.UseRuntimeForKind(rtKind, rt.commit))}>
                  {tr('activate')}
                </Button>
                <IconButton
                  label={tr('runtimeDelete')}
                  icon={<Trash size={15} />}
                  disabled={removing !== ''}
                  onClick={() => setConfirmDelete(rtKey)}
                />
              </>
            )}
          </div>
        </div>
      )
    })
  const isVirtioTask = !!runtimeTask && runtimeTask.subject.startsWith('qemu-virtio/')
  const reimsTask = isVirtioTask ? null : runtimeTask
  const virtioTask = isVirtioTask ? runtimeTask : null
  const anyActiveRuntime = !!state.active_runtime || !!state.active_runtimes?.['qemu-virtio']

  useEffect(() => {
    let live = true
    api.GetStorageBreakdown().then((s) => { if (live) setStorage(s) }).catch(() => {})
    return () => { live = false }
  }, [state.config.data_root, state.vms?.length, state.runtimes?.length])

  const whpx = describeHostWHPX(locale, host)

  const guard = (fn: () => Promise<unknown>) => async () => {
    try {
      await fn()
      await onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    }
  }

  const enableWHPX = async () => {
    setEnabling(true)
    try {
      const changed = await api.SetHypervisorBoot(true)
      if (!changed) return
      onToast?.(tr('toastHypervisorPendingOn'))
      onRefresh()
    } catch (e) {
      onError(tr('failGeneric'), e)
    } finally {
      setEnabling(false)
    }
  }

  const setQEMUASLR = async (enabled: boolean) => {
    setSavingASLR(true)
    await guard(() => api.SetQEMUASLR(enabled))()
    setSavingASLR(false)
  }

  const importRuntime = async () => {
    setImporting(true)
    try {
      await onImportRuntime()
    } finally {
      setImporting(false)
    }
  }

  const removeRuntime = async (kind: string, commit: string) => {
    const key = `${kind}/${commit}`
    setRemoving(key)
    try {
      await api.RemoveRuntimeForKind(kind, commit)
      setConfirmDelete('')
      onToast?.(tr('runtimeDeleted', { commit }))
      onRefresh()
    } catch (e) {
      onError(tr('failDelete'), e)
    } finally {
      setRemoving('')
    }
  }

  const gpuKind = (k: string) =>
    tr(k === 'discrete' ? 'gpuDiscrete' : k === 'integrated' ? 'gpuIntegrated' : k === 'virtual' ? 'gpuVirtual' : 'gpuUnknown')

  const realGPUs = (host.gpus ?? []).filter((g) => g.kind !== 'virtual')

  return (
    <div className="page">
      <header className="page-head">
        <div className="page-title"><h1>{tr('sidebarHost')}</h1></div>
        <div className="actions">
          <IconButton label={tr('refresh')} icon={<RefreshCw size={16} />} onClick={onRefresh} />
        </div>
      </header>

      {(state.vms?.length ?? 0) === 0 && host.whpx === 'ready' && anyActiveRuntime && onNewVM && (
        <section className="welcome-card">
          <h1>{tr('welcomeTitle')}</h1>
          <p>{tr('welcomeSub')}</p>
          <Button variant="primary" icon={<Plus size={14} aria-hidden="true" />} onClick={onNewVM}>
            {tr('newVM')}
          </Button>
        </section>
      )}

      <div className="tiles">
        <div className="tile">
          <div className="tile-head">
            <span className={`tile-icon ${whpx.tone}`} aria-hidden="true"><ShieldCheck size={13} /></span>
            {host.os === 'linux' ? tr('kvmTitle') : tr('whpxTitle')}
          </div>
          <div className={`tile-value ${whpx.tone}`}>{whpx.short}</div>
          {whpx.canEnable ? (
            <Button variant="primary" className="tile-action" busy={enabling} onClick={enableWHPX}>{tr('enableWHPX')}</Button>
          ) : whpx.hint ? (
            <div className="tile-sub" title={whpx.hint}>{whpx.hint}</div>
          ) : null}
        </div>
        <div className="tile">
          <div className="tile-head">
            <span className="tile-icon accent" aria-hidden="true"><Cpu size={13} /></span>
            {tr('hostCPU')}
          </div>
          <div className="tile-value">{tr('hostCoresThreads', { c: host.physical_cores, t: host.logical_cpus })}</div>
          {host.p_core_count > 0 && host.e_core_count > 0 && (
            <div className="tile-sub">{host.p_core_count}P + {host.e_core_count}E</div>
          )}
        </div>
        <div className="tile">
          <div className="tile-head">
            <span className="tile-icon accent" aria-hidden="true"><MemoryStick size={13} /></span>
            {tr('hostRAM')}
          </div>
          <div className="tile-value">{tr('hostRAMAvail', { n: host.avail_ram_gb.toFixed(1) })}</div>
          <div className="tile-sub">
            {tr('hostRAMTotal', { n: host.total_ram_gb.toFixed(1) })}
            {host.memory_spec?.speed_mhz
              ? ` · ${host.memory_spec.speed_mhz} MHz${host.memory_spec.type_name ? ` ${host.memory_spec.type_name}` : ''}`
              : ''}
          </div>
        </div>
        <div className="tile">
          <div className="tile-head">
            <span className="tile-icon" aria-hidden="true"><HardDrive size={13} /></span>
            {tr('hostDisk')}
          </div>
          <div className="tile-value">{host.free_disk_gb.toFixed(0)} GB</div>
        </div>
      </div>

      {storage && storage.total_bytes > 0 && (() => {
        const tot = Math.max(storage.total_bytes, 1)
        const vmsPct = (storage.vms_bytes / tot) * 100
        const instPct = (storage.installers_bytes / tot) * 100
        const rtPct = (storage.runtimes_bytes / tot) * 100
        return (
          <section className="card">
            <div className="card-title">
              <span>{tr('storageBreakdownTitle')}</span>
              <span className="spacer" />
              <span className="muted tnum" style={{ fontSize: 'var(--fs-12)', fontWeight: 'var(--fw-medium)' }}>{formatBytes(storage.total_bytes, locale)}</span>
            </div>
            <div className="storage-bar" aria-hidden="true">
              {vmsPct > 0 && <div className="storage-seg-vms" style={{ width: `${vmsPct}%` }} />}
              {instPct > 0 && <div className="storage-seg-inst" style={{ width: `${instPct}%` }} />}
              {rtPct > 0 && <div className="storage-seg-rt" style={{ width: `${rtPct}%` }} />}
            </div>
            <div className="storage-legend">
              <span className="storage-legend-item">
                <span className="storage-dot storage-seg-vms" aria-hidden="true" />
                {tr('storageVMs')} · {formatBytes(storage.vms_bytes, locale)}
              </span>
              <span className="storage-legend-item">
                <span className="storage-dot storage-seg-inst" aria-hidden="true" />
                {tr('storageInstallers')} · {formatBytes(storage.installers_bytes, locale)}
              </span>
              <span className="storage-legend-item">
                <span className="storage-dot storage-seg-rt" aria-hidden="true" />
                {tr('storageRuntimes')} · {formatBytes(storage.runtimes_bytes, locale)}
              </span>
            </div>
          </section>
        )
      })()}

      <section className="section">
        <div className="section-title">
          {tr('hostRuntime')}
          <Button variant="ghost" busy={importing} onClick={importRuntime}>
            {tr('importRuntime')}
          </Button>
        </div>
        <div className="runtime-groups">
          <div className="runtime-group">
            <div className="runtime-group-head">
              <span className="badge badge-accent">{tr('runtimeGroupMacTag')}</span>
              <span className="runtime-group-name">{tr('runtimeGroupMacName')}</span>
            </div>
            <div className="list">
              <RuntimeOnline
                locale={locale}
                kind="reims-vgpu"
                hideAlphaSwitch
                channel={config.runtime_channel === 'stable' ? 'stable' : 'alpha'}
                installed={reimsRuntimes}
                task={reimsTask}
                onChannel={onChannel}
                onInstall={onInstallRuntime}
                onCancel={onCancelTask}
                onLatestCommit={setLatestRuntimeCommit}
              />
              {renderInactiveRuntimes(reimsRuntimes, latestRuntimeCommit)}
              {host.os !== 'linux' && (
                <div className="row">
                  <div className="row-main">
                    <div className="row-title">{tr('qemuASLR')}</div>
                    <div className="row-sub">{tr('qemuASLRHint')}</div>
                  </div>
                  <div className="row-right">
                    <Switch label={tr('qemuASLR')} checked={!!config.qemu_aslr} disabled={savingASLR} onChange={setQEMUASLR} />
                  </div>
                </div>
              )}
            </div>
          </div>

          <div className="runtime-group">
            <div className="runtime-group-head">
              <span className="badge badge-ok">{tr('runtimeGroupLinuxTag')}</span>
              <span className="runtime-group-name">{tr('runtimeGroupLinuxName')}</span>
            </div>
            <div className="list">
              <RuntimeOnline
                locale={locale}
                kind="qemu-virtio"
                hideAlphaSwitch
                channel={config.runtime_channel === 'stable' ? 'stable' : 'alpha'}
                installed={virtioRuntimes}
                task={virtioTask}
                onChannel={onChannel}
                onInstall={(commit) => {
                  if (onInstallRuntimeForKind) onInstallRuntimeForKind('qemu-virtio', commit)
                  else void api.InstallRuntimeOnlineForKind('qemu-virtio', commit)
                }}
                onCancel={onCancelTask}
                onLatestCommit={setLatestVirtioCommit}
              />
              {renderInactiveRuntimes(virtioRuntimes, latestVirtioCommit)}
            </div>
          </div>

          {extraKinds.map((extraKind) => {
            const items = (runtimes ?? []).filter((r) => (r.kind || 'reims-vgpu') === extraKind)
            const activeItem = items.find((r) => r.active)
            return (
              <div className="runtime-group" key={extraKind}>
                <div className="runtime-group-head">
                  <span className="badge">{extraKind}</span>
                </div>
                <div className="list">
                  {activeItem && (
                    <div className="row">
                      <div className="row-main">
                        <div className="row-title">
                          {tr('runtimeCurrent')} <span className="mono">{activeItem.commit}</span>
                        </div>
                        <div className="row-sub">{formatQemuVersion(activeItem.manifest.qemu_version)}</div>
                      </div>
                    </div>
                  )}
                  {renderInactiveRuntimes(items, '')}
                </div>
              </div>
            )
          })}

          <div className="runtime-group">
            <div className="runtime-group-head">
              <span className="runtime-group-name">{tr('runtimeGroupChannel')}</span>
            </div>
            <div className="list">
              <div className="row">
                <div className="row-main">
                  <div className="row-title">{tr('runtimeAlpha')}</div>
                  <div className="row-sub">{tr('runtimeAlphaHint')}</div>
                </div>
                <div className="row-right">
                  <Switch label={tr('runtimeAlpha')} checked={config.runtime_channel !== 'stable'} onChange={onChannel} />
                </div>
              </div>
            </div>
          </div>
        </div>
      </section>

      <section className="section">
        <div className="section-title">{tr('hostGPUs')}</div>
        <div className="list">
          {realGPUs.length === 0 ? (
            <div className="row"><span className="row-sub">—</span></div>
          ) : (
            realGPUs.map((g, idx) => {
              const meta = gpuMetaLine(g)
              const hint = gpuCompatHint(locale, g)
              const isRec = sameGPU(host.recommended_gpu, g)
              return (
                <div className="row" key={gpuKey(g, idx)}>
                  <div className="row-main">
                    <div className="row-title" title={g.vulkan_icd}>
                      {g.name}
                      <span className={`badge ${g.kind === 'discrete' ? 'badge-accent' : ''}`}>{gpuKind(g.kind)}</span>
                      {g.compat === 'unsupported' && <span className="badge badge-warn">{tr('gpuCompatUnsupported')}</span>}
                      {g.compat === 'warn' && <span className="badge badge-warn">{tr('gpuCompatWarn')}</span>}
                      {isRec && g.compat !== 'warn' && g.compat !== 'unsupported' && <span className="badge badge-ok">{tr('gpuRecommended')}</span>}
                    </div>
                    {meta && <div className="row-sub">{meta}</div>}
                    {hint && <div className="row-sub warn-text">{hint}</div>}
                  </div>
                </div>
              )
            })
          )}
        </div>
      </section>
      {(host.displays?.length ?? 0) > 0 && (
        <section className="section">
          <div className="section-title">{tr('hostDisplays')}</div>
          <div className="list">
            {(host.displays ?? []).map((d, idx) => (
              <div className="row" key={d.name || idx}>
                <div className="row-main">
                  <div className="row-title">
                    {d.width} × {d.height}
                    {d.refresh_hz ? ` @ ${d.refresh_hz}Hz` : ''}
                    <span className="badge">{d.scale_pct || 100}%</span>
                    {d.primary && <span className="badge badge-ok">{tr('hostDisplayPrimary')}</span>}
                  </div>
                </div>
              </div>
            ))}
          </div>
        </section>
      )}
    </div>
  )
}

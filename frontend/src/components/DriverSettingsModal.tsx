import { CircleAlert, Cpu, HardDrive, Info, Keyboard, LucideIcon, Monitor, Wrench } from 'lucide-react'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import '../i18n/domains/settings.gen'
import '../i18n/domains/wizard.gen'
import { I18nKey, parseAppError, t } from '../i18n'
import {
  MEMORY_MARKS,
  memorySafeLimitGB,
  parseMemoryGB,
  recommendedCPUs,
  recommendedMemoryGB,
  shortGPUName,
  sshCommand,
} from '../lib/format'
import { DriverSummary, HostReport, Locale, ValidationIssue, VMDetail } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { NumberField, PopupSelect, RangeField, Segmented, SetGroup, SetRow, Switch } from '../ui/settings'
import type { ToastInput } from '../ui/toast'
import { api } from '../wails'
import { SchemaForm } from './SchemaForm'

interface Props {
  locale: Locale
  host: HostReport
  detail: VMDetail
  running: boolean
  onClose: () => void
  onSaved: () => void
  onDiskChanged: () => void
  onToast: (toast: ToastInput) => void
}

type Cat = 'general' | 'compute' | 'display' | 'storage' | 'input' | 'advanced'

const CATS: { id: Cat; label: I18nKey; icon: LucideIcon }[] = [
  { id: 'general', label: 'catGeneral', icon: Info },
  { id: 'compute', label: 'catCompute', icon: Cpu },
  { id: 'display', label: 'catGraphics', icon: Monitor },
  { id: 'storage', label: 'catStorageNet', icon: HardDrive },
  { id: 'input', label: 'catInputAudio', icon: Keyboard },
  { id: 'advanced', label: 'catAdvanced', icon: Wrench },
]

interface QemuForm {
  cpus: number
  memory: string
  firmware: 'uefi' | 'bios'
  graphics: 'venus' | 'virgl' | 'safe2d'
  hostmem: '2G' | '4G' | '8G'
  iso_path: string
  network: boolean
  ssh_port: number
  audio: boolean
  clipboard: boolean
  extra_args: string
}

type QemuField = keyof QemuForm

const FIELD_CAT: Record<QemuField, Cat> = {
  firmware: 'general',
  iso_path: 'general',
  cpus: 'compute',
  memory: 'compute',
  graphics: 'display',
  hostmem: 'display',
  network: 'storage',
  ssh_port: 'storage',
  audio: 'input',
  clipboard: 'input',
  extra_args: 'advanced',
}
const QEMU_FIELDS = Object.keys(FIELD_CAT) as QemuField[]

function buildQemuBaseline(detail: VMDetail): QemuForm {
  const fwRaw = String(detail.firmware || detail.driver_data?.firmware || 'uefi').toLowerCase()
  const gfxRaw = String(detail.driver_data?.graphics || detail.graphics || 'venus').toLowerCase()
  const hmRaw = String(detail.driver_data?.hostmem || '4G').toUpperCase()
  return {
    cpus: detail.cpus || 4,
    memory: detail.memory || '4G',
    firmware: fwRaw === 'bios' ? 'bios' : 'uefi',
    graphics: gfxRaw === 'virgl' ? 'virgl' : gfxRaw === 'safe2d' ? 'safe2d' : 'venus',
    hostmem: hmRaw === '2G' ? '2G' : hmRaw === '8G' ? '8G' : '4G',
    iso_path: detail.installer_path || String(detail.driver_data?.iso_path || ''),
    network: detail.network ?? true,
    ssh_port: detail.ssh_port ?? 0,
    audio: detail.audio ?? true,
    clipboard: Boolean(detail.driver_data?.clipboard ?? true),
    extra_args: detail.extra_args || '',
  }
}

function sameField(f: QemuField, a: QemuForm[QemuField], b: QemuForm[QemuField]): boolean {
  if (f === 'memory') return parseMemoryGB(String(a)) === parseMemoryGB(String(b))
  if (f === 'iso_path' || f === 'extra_args') return String(a).trim() === String(b).trim()
  return a === b
}

export const DriverSettingsModal: React.FC<Props> = ({
  locale, host, detail, running, onClose, onSaved, onDiskChanged, onToast,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const isBuiltinQemu = (detail.driver_id ?? '').startsWith('builtin.driver.qemu-')

  // Built-in QEMU driver (Linux, etc.): macOS-aligned 6-category split modal.
  const base = useMemo(() => buildQemuBaseline(detail), [detail])
  const [cat, setCat] = useState<Cat>('compute')
  const [form, setForm] = useState<QemuForm>(base)
  const [issues, setIssues] = useState<ValidationIssue[]>([])
  const [saving, setSaving] = useState(false)
  const [diskSizeInput, setDiskSizeInput] = useState('+20G')
  const [diskBusy, setDiskBusy] = useState<'resize' | 'compact' | null>(null)
  const [err, setErr] = useState('')
  const paneRef = useRef<HTMLDivElement>(null)

  // External third-party driver fallback via JSON SchemaForm.
  const [driverSummary, setDriverSummary] = useState<DriverSummary | null>(null)
  const [schemaValues, setSchemaValues] = useState<Record<string, unknown>>(() => ({ ...base }))

  useEffect(() => {
    setForm(base)
    setSchemaValues({ ...base })
    setIssues([])
    setErr('')
  }, [base])

  useEffect(() => {
    if (paneRef.current) paneRef.current.scrollTop = 0
  }, [cat])

  useEffect(() => {
    if (isBuiltinQemu) return
    let live = true
    api.ListDrivers()
      .then((list) => {
        if (!live) return
        setDriverSummary((list ?? []).find((d) => d.id === detail.driver_id) ?? null)
      })
      .catch(() => {})
    return () => { live = false }
  }, [isBuiltinQemu, detail.driver_id])

  const set = <K extends QemuField>(k: K, v: QemuForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const isDirty = (k: QemuField) => !sameField(k, form[k], base[k])
  const changed = QEMU_FIELDS.filter(isDirty)
  const changedCount = changed.length
  const changedIn = (c: Cat) => changed.filter((f) => FIELD_CAT[f] === c).length
  const issueOf = (f: QemuField) => issues.find((i) => i.field === f)?.message
  const issueIn = (c: Cat) => issues.some((i) => FIELD_CAT[i.field as QemuField] === c)
  const strayIssues = issues.filter((i) => !(i.field in FIELD_CAT))
  const resetAll = () => { setForm(base); setIssues([]); setErr('') }

  const pickFile = async (key: string, title: string): Promise<string | null> => {
    const pattern = key === 'iso_path' ? '*.iso' : '*.qcow2;*.img;*.raw'
    const p = await api.PickFile(title, pattern)
    return p || null
  }

  const handleSaveQemu = async () => {
    if (changed.length === 0) return
    setSaving(true)
    setErr('')
    setIssues([])
    const payload: Record<string, unknown> = {}
    for (const k of changed) {
      payload[k] = form[k]
    }
    if ('network' in payload && !form.network) {
      payload.ssh_port = 0
    }
    try {
      const iss = await api.ValidateDriverSettings(detail.name, payload)
      if (iss && iss.length > 0) {
        setIssues(iss)
        return
      }
      await api.ApplyDriverSettings(detail.name, payload)
      onSaved()
    } catch (e) {
      setErr(parseAppError(e).summary)
    } finally {
      setSaving(false)
    }
  }

  const handleSaveSchema = async () => {
    setSaving(true)
    setErr('')
    try {
      const iss = await api.ValidateDriverSettings(detail.name, schemaValues)
      if (iss && iss.length > 0) {
        setErr(iss[0].message)
        return
      }
      await api.ApplyDriverSettings(detail.name, schemaValues)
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

  const onKeyDown: React.KeyboardEventHandler = (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
      e.preventDefault()
      if (!saving && changed.length > 0) void handleSaveQemu()
    }
  }

  if (!isBuiltinQemu) {
    return (
      <Modal className="settings-dialog" title={`${tr('settings')} · ${detail.name}`} closeLabel={tr('close')} onClose={onClose}>
        <div className="dialog-body">
          <div className="stack-3">
            {err && <div className="notice notice-error">{err}</div>}
            {driverSummary?.settings_schema && (
              <SchemaForm
                locale={locale}
                schema={driverSummary.settings_schema}
                values={schemaValues}
                onChange={setSchemaValues}
                onPickFile={pickFile}
              />
            )}
            <SetGroup title={tr('driverDiskResizeTitle')}>
              <SetRow
                title={tr('diskSize')}
                desc={running ? tr('stopBeforeDiskOp') : tr('linuxDiskResizeHint')}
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
          <Button variant="primary" busy={saving} disabled={saving} onClick={() => void handleSaveSchema()}>
            {tr('save')}
          </Button>
        </div>
      </Modal>
    )
  }

  const threads = Math.max(host.logical_cpus || 0, 1)
  const cpuRec = recommendedCPUs(host)
  const memRec = recommendedMemoryGB(host)
  const memSafe = memorySafeLimitGB(host)
  const memMax = Math.max(Math.floor((host.total_ram_gb || 16) * 0.85), memRec, 4)
  const memGB = Math.round(parseMemoryGB(form.memory) ?? memRec)
  const realGPUs = (host.gpus ?? []).filter((g) => g.kind !== 'virtual')
  const hasNvidiaGPU = realGPUs.some((g) => /nvidia/i.test(g.name) || g.vendor_id?.toLowerCase().replace(/^0x/, '') === '10de')
  const diskSummary = String(detail.driver_data?.disk_size || '')

  const pages: Record<Cat, React.ReactNode> = {
    general: (
      <SetGroup>
        <SetRow
          title={tr('linuxFirmwareTitle')}
          desc={tr('linuxFirmwareHint')}
          dirty={isDirty('firmware')}
          onReset={() => set('firmware', base.firmware)}
          error={issueOf('firmware')}
          control={
            <PopupSelect
              id="set-linux-firmware"
              label={tr('linuxFirmwareTitle')}
              value={form.firmware}
              onChange={(v) => set('firmware', v as 'uefi' | 'bios')}
              options={[
                { value: 'uefi', label: tr('linuxFirmwareUefi') },
                { value: 'bios', label: tr('linuxFirmwareBios') },
              ]}
            />
          }
        />
        <SetRow
          title={tr('linuxIsoAttachedTitle')}
          desc={form.iso_path ? <span className="mono path-text" title={form.iso_path}>{form.iso_path}</span> : tr('linuxIsoEmpty')}
          dirty={isDirty('iso_path')}
          onReset={() => set('iso_path', base.iso_path)}
          error={issueOf('iso_path')}
          control={
            <div className="hstack">
              {form.iso_path && (
                <Button variant="ghost" onClick={() => set('iso_path', '')}>{tr('linuxIsoClear')}</Button>
              )}
              <Button onClick={async () => {
                const picked = await pickFile('iso_path', tr('linuxIsoAttachedTitle'))
                if (picked) set('iso_path', picked)
              }}>
                {tr('wizChooseFile')}
              </Button>
            </div>
          }
        />
      </SetGroup>
    ),

    compute: (
      <SetGroup>
        <SetRow
          title={tr('vcpus')}
          desc={form.cpus > threads - 2 && threads > 2
            ? <span className="warn-text">{tr('cpuOverHint')}</span>
            : tr('cpuRecHint', { rec: cpuRec, n: threads })}
          dirty={isDirty('cpus')}
          onReset={() => set('cpus', base.cpus)}
          error={issueOf('cpus')}
          block={
            <RangeField
              label={tr('vcpus')}
              value={form.cpus}
              min={1}
              max={threads}
              unit={tr('coresUnit')}
              onChange={(v) => set('cpus', v)}
              recommend={[Math.min(4, cpuRec), cpuRec]}
              warnFrom={threads > 2 ? threads - 1 : undefined}
              marks={[1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64].concat(threads).map((n) => ({ value: n, label: String(n) }))}
            />
          }
        />
        <SetRow
          title={tr('guestMemory')}
          desc={memGB > memSafe
            ? <span className="warn-text">{tr('memOverHint')}</span>
            : host.commit_avail_gb > 0
              ? tr('memCommitHint', { avail: host.commit_avail_gb.toFixed(1), rec: memRec })
              : tr('memRecHint', { rec: memRec, n: host.total_ram_gb.toFixed(0) })}
          dirty={isDirty('memory')}
          onReset={() => set('memory', base.memory)}
          error={issueOf('memory')}
          block={
            <RangeField
              label={tr('guestMemory')}
              value={memGB}
              min={2}
              max={memMax}
              unit="GB"
              onChange={(gb) => set('memory', `${gb}G`)}
              recommend={[Math.min(4, memRec), memRec]}
              warnFrom={memSafe + 1}
              marks={MEMORY_MARKS.concat(memMax).map((n) => ({ value: n, label: String(n) }))}
            />
          }
        />
      </SetGroup>
    ),

    display: (
      <SetGroup>
        <SetRow
          title={tr('graphicsBackend')}
          desc={tr(
            form.graphics === 'venus'
              ? 'linuxGfxVenusDesc'
              : form.graphics === 'virgl'
                ? 'linuxGfxVirglDesc'
                : 'linuxGfxSafe2dDesc',
          )}
          dirty={isDirty('graphics')}
          onReset={() => set('graphics', base.graphics)}
          error={issueOf('graphics')}
          control={
            <Segmented<'venus' | 'virgl' | 'safe2d'>
              label={tr('graphicsBackend')}
              value={form.graphics}
              onChange={(v) => set('graphics', v)}
              options={[
                { value: 'venus', label: tr('linuxGfxVenusShort') },
                { value: 'virgl', label: tr('linuxGfxVirglShort') },
                { value: 'safe2d', label: tr('linuxGfxSafe2dShort') },
              ]}
            />
          }
        />
        <SetRow
          title={tr('linuxHostmemTitle')}
          desc={tr('linuxHostmemHint')}
          disabled={form.graphics !== 'venus'}
          reason={tr('linuxHostmemVenusOnly')}
          dirty={isDirty('hostmem')}
          onReset={() => set('hostmem', base.hostmem)}
          error={issueOf('hostmem')}
          control={
            <Segmented<'2G' | '4G' | '8G'>
              label={tr('linuxHostmemTitle')}
              value={form.hostmem}
              onChange={(v) => set('hostmem', v)}
              options={[
                { value: '2G', label: '2 GB' },
                { value: '4G', label: '4 GB' },
                { value: '8G', label: '8 GB' },
              ]}
            />
          }
        />
        <SetRow
          title={tr('linuxHostGpuRow')}
          desc={realGPUs.length === 0
            ? <span className="warn-text">{tr('gpuUnavailableHint')}</span>
            : hasNvidiaGPU
              ? tr('linuxHostGpuNvidiaHint')
              : undefined}
          control={
            <span className="muted">
              {host.recommended_gpu ? shortGPUName(host.recommended_gpu.name) : realGPUs[0] ? shortGPUName(realGPUs[0].name) : '—'}
            </span>
          }
        />
      </SetGroup>
    ),

    storage: (
      <>
        <SetGroup title={tr('driverDiskResizeTitle')}>
          <SetRow
            title={tr('diskSize')}
            desc={running ? tr('stopBeforeDiskOp') : [diskSummary, tr('linuxDiskResizeHint')].filter(Boolean).join(' · ')}
            control={
              <div className="hstack">
                <input
                  className="input"
                  style={{ width: 96 }}
                  aria-label={tr('diskSize')}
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
          <SetRow
            title={tr('diskController')}
            desc={tr('linuxStorageVirtioDesc')}
            control={<span className="muted">VirtIO-BLK · qcow2</span>}
          />
        </SetGroup>

        <SetGroup title={tr('networkTitle')}>
          <SetRow
            title={tr('networkTitle')}
            desc={tr('linuxNetworkHint')}
            dirty={isDirty('network')}
            onReset={() => set('network', base.network)}
            control={
              <Segmented<'off' | 'nat'>
                label={tr('networkTitle')}
                value={form.network ? 'nat' : 'off'}
                onChange={(mode) => {
                  const on = mode === 'nat'
                  setForm((f) => ({ ...f, network: on, ssh_port: on ? f.ssh_port : 0 }))
                }}
                options={[
                  { value: 'off', label: tr('off') },
                  { value: 'nat', label: tr('networkNAT') },
                ]}
              />
            }
          />
          <SetRow
            title={tr('sshForward')}
            desc={form.network && form.ssh_port > 0 ? <code className="inline-code">{sshCommand(form.ssh_port)}</code> : tr('sshOffDesc')}
            disabled={!form.network}
            reason={tr('sshNeedsNetwork')}
            dirty={isDirty('ssh_port')}
            onReset={() => set('ssh_port', base.ssh_port)}
            error={issueOf('ssh_port')}
            control={
              <div className="hstack">
                {form.network && form.ssh_port > 0 && (
                  <NumberField live label={tr('sshPort')} value={form.ssh_port} min={1024} max={65535} onChange={(v) => set('ssh_port', v)} />
                )}
                <Switch
                  label={tr('sshForward')}
                  checked={form.network && form.ssh_port > 0}
                  onChange={(on) => {
                    if (!on) { set('ssh_port', 0); return }
                    set('ssh_port', base.ssh_port > 0 ? base.ssh_port : 2222)
                    void api.SuggestSSHPort(detail.name).then((p) => {
                      if (p > 0) set('ssh_port', p)
                    }).catch(() => {})
                  }}
                />
              </div>
            }
          />
        </SetGroup>
      </>
    ),

    input: (
      <SetGroup>
        <SetRow
          title={tr('enableAudio')}
          desc={tr('linuxAudioHint')}
          dirty={isDirty('audio')}
          onReset={() => set('audio', base.audio)}
          control={<Switch label={tr('enableAudio')} checked={form.audio} onChange={(v) => set('audio', v)} />}
        />
        <SetRow
          title={tr('linuxClipboardTitle')}
          desc={tr('linuxClipboardHint')}
          dirty={isDirty('clipboard')}
          onReset={() => set('clipboard', base.clipboard)}
          control={<Switch label={tr('linuxClipboardTitle')} checked={form.clipboard} onChange={(v) => set('clipboard', v)} />}
        />
      </SetGroup>
    ),

    advanced: (
      <SetGroup>
        <SetRow
          title={tr('extraArgs')}
          desc={tr('linuxExtraArgsHint')}
          dirty={isDirty('extra_args')}
          onReset={() => set('extra_args', base.extra_args)}
          error={issueOf('extra_args')}
          block={
            <input
              className="input mono"
              aria-label={tr('extraArgs')}
              value={form.extra_args}
              onChange={(e) => set('extra_args', e.target.value)}
              spellCheck={false}
            />
          }
        />
      </SetGroup>
    ),
  }

  return (
    <Modal
      className="settings-dialog"
      title={`${tr('settings')} · ${detail.name}`}
      subtitle={running ? tr('effectNextStart') : undefined}
      closeLabel={tr('close')}
      dismissable={!saving && !diskBusy}
      onClose={onClose}
    >
      <div className="settings-split" onKeyDown={onKeyDown}>
        <nav className="settings-nav" aria-label={tr('settings')}>
          {CATS.map((c) => {
            const n = changedIn(c.id)
            const bad = issueIn(c.id)
            const Icon = c.icon
            return (
              <button
                key={c.id}
                type="button"
                className="nav-item"
                aria-current={cat === c.id ? 'page' : undefined}
                onClick={() => setCat(c.id)}
              >
                <span className={`nav-icon-badge nav-icon-cat-${c.id}`} aria-hidden="true"><Icon size={14} /></span>
                <span className="nav-label">{tr(c.label)}</span>
                {bad
                  ? <CircleAlert size={14} className="nav-issue" aria-label={tr('navHasIssue')} />
                  : n > 0 && <span className="nav-count" aria-label={tr('pendingChanges', { n })}>{n}</span>}
              </button>
            )
          })}
        </nav>

        <div className="settings-pane" ref={paneRef}>
          <h2 className="settings-pane-title">{tr(CATS.find((c) => c.id === cat)!.label)}</h2>
          {err && <div className="notice notice-error">{err}</div>}
          {strayIssues.length > 0 && (
            <div className="notice notice-error">
              <ul>{strayIssues.map((i) => <li key={i.field + i.code}>{i.message}</li>)}</ul>
            </div>
          )}
          <div key={cat} className="pane-anim">{pages[cat]}</div>
        </div>
      </div>

      <div className="dialog-foot">
        <span className="foot-status" aria-live="polite">
          {changedCount > 0
            ? <><span className="dirty-dot" aria-hidden="true" />{tr('pendingChanges', { n: changedCount })}</>
            : <span className="muted">{tr('noChanges')}</span>}
          {changedCount > 0 && (
            <button type="button" className="link-btn" disabled={saving} onClick={resetAll}>{tr('resetAll')}</button>
          )}
        </span>
        <span className="hstack">
          <Button variant="ghost" disabled={saving} onClick={onClose}>{tr('cancel')}</Button>
          <Button variant="primary" busy={saving} disabled={saving || changedCount === 0} onClick={() => void handleSaveQemu()} title="Ctrl+S">
            {tr('save')}
          </Button>
        </span>
      </div>
    </Modal>
  )
}

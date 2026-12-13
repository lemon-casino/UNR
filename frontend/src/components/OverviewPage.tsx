import {
  Activity,
  AlertTriangle,
  AppWindow,
  Cpu,
  Download,
  HardDrive,
  MemoryStick,
  Monitor,
  Play,
  Plus,
  Server,
  ShieldCheck,
  Sparkles,
  Upload,
} from 'lucide-react'
import React, { useEffect, useState } from 'react'
import { I18nKey, t } from '../i18n'
import { formatBytes, formatMemory, formatUptime } from '../lib/format'
import { macOSMajor } from '../lib/macosRelease'
import {
  ActivityItem,
  AppState,
  HostLiveMetrics,
  Locale,
  StorageBreakdown,
  Task,
  VMSummary,
} from '../types'
import { RingGauge, Sparkline } from '../ui/charts'
import { Button, StatusShape, statusKind } from '../ui/controls'
import { api, events } from '../wails'
import { FLEET_ID, HOST_ID, INSTALLERS_ID, SETTINGS_ID } from './Sidebar'
import { VersionArt } from './VersionArt'
import { VMAction } from './VMPage'

export interface OverviewPageProps {
  locale: Locale
  state: AppState
  summaries: VMSummary[]
  transitions: Record<string, string>
  tasks: Task[]
  onNavigate: (id: string) => void
  onSelectVM: (name: string) => void
  onNewVM: () => void
  onImportVM: () => void
  onVMAction: (name: string, action: VMAction | 'settings') => void
  onOpenLogs: () => void
}

function formatRelTime(tsMs: number, locale: Locale): string {
  const diffSec = Math.max(0, Math.floor((Date.now() - tsMs) / 1000))
  const isZh = locale.toLowerCase().startsWith('zh')
  if (diffSec < 10) return isZh ? '刚刚' : 'now'
  if (diffSec < 60) return isZh ? `${diffSec} 秒前` : `${diffSec}s ago`
  const min = Math.floor(diffSec / 60)
  if (min < 60) return isZh ? `${min} 分钟前` : `${min}m ago`
  const hr = Math.floor(min / 60)
  if (hr < 24) return isZh ? `${hr} 小时前` : `${hr}h ago`
  return new Date(tsMs).toLocaleTimeString(locale === 'en-XA' ? 'en-US' : locale, { hour: '2-digit', minute: '2-digit' })
}

function activityTitle(item: ActivityItem, tr: (k: I18nKey) => string): string {
  switch (item.action) {
    case 'vm.start': return tr('ovActivityVmStart')
    case 'vm.stop': return tr('ovActivityVmStop')
    case 'vm.force_stop': return tr('ovActivityVmForceStop')
    case 'vm.suspend': return tr('ovActivityVmSuspend')
    case 'vm.resume': return tr('ovActivityVmResume')
    case 'vm.create': return tr('ovActivityVmCreate')
    case 'vm.delete': return tr('ovActivityVmDelete')
    case 'vm.clone': return tr('ovActivityVmClone')
    case 'mcp.event': return tr('ovActivityMcp')
    default: return item.action
  }
}

export const OverviewPage: React.FC<OverviewPageProps> = ({
  locale,
  state,
  summaries,
  transitions,
  tasks,
  onNavigate,
  onSelectVM,
  onNewVM,
  onImportVM,
  onVMAction,
  onOpenLogs,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const [live, setLive] = useState<HostLiveMetrics | null>(null)
  const [cpuHistory, setCpuHistory] = useState<number[]>([0, 0])
  const [memHistory, setMemHistory] = useState<number[]>([state.host.memory_load_pct || 0, state.host.memory_load_pct || 0])
  const [storage, setStorage] = useState<StorageBreakdown | null>(null)
  const [activities, setActivities] = useState<ActivityItem[]>([])

  // Poll live host metrics ONLY while OverviewPage is mounted and window visible.
  useEffect(() => {
    let alive = true
    const poll = () => {
      if (document.hidden) return
      api.GetHostLiveMetrics()
        .then((m) => {
          if (!alive) return
          setLive(m)
          setCpuHistory((prev) => [...prev.slice(-23), m.cpu_percent])
          setMemHistory((prev) => [...prev.slice(-23), m.memory_load_pct])
        })
        .catch(() => {})
    }
    poll()
    const timer = window.setInterval(poll, 2600)
    return () => {
      alive = false
      window.clearInterval(timer)
    }
  }, [])

  useEffect(() => {
    let alive = true
    api.GetStorageBreakdown().then((s) => { if (alive) setStorage(s) }).catch(() => {})
    return () => { alive = false }
  }, [state.config.data_root, summaries.length, state.runtimes?.length])

  useEffect(() => {
    let alive = true
    api.GetRecentActivities().then((list) => { if (alive && list) setActivities(list) }).catch(() => {})
    const off = events.onActivity((item) => {
      setActivities((prev) => [item, ...prev.filter((x) => x.id !== item.id)].slice(0, 40))
    })
    return () => {
      alive = false
      off()
    }
  }, [])

  const { host } = state
  const whpxReady = host.whpx === 'ready'
  const cpuPct = live?.cpu_percent ?? 0
  const memPct = live?.memory_load_pct ?? host.memory_load_pct ?? 0
  const totalRamGB = live?.total_ram_gb || host.total_ram_gb || 0
  const availRamGB = live?.avail_ram_gb || host.avail_ram_gb || 0
  const usedRamGB = Math.max(0, totalRamGB - availRamGB)
  const commitAvailGB = live?.commit_avail_gb || host.commit_avail_gb || 0
  const diskTotalGB = live?.disk_total_gb || 0
  const diskFreeGB = live?.disk_free_gb || host.free_disk_gb || 0
  const diskUsedGB = Math.max(0, diskTotalGB - diskFreeGB)
  const diskUsedPct = live?.disk_used_pct || (diskTotalGB > 0 ? (diskUsedGB / diskTotalGB) * 100 : 0)

  const macRt = state.active_runtime
  const virtioRt = state.active_runtimes?.['qemu-virtio']
  const recGPU = host.recommended_gpu || host.gpus?.find((g) => g.kind === 'discrete') || host.gpus?.[0]
  const runtimeReadyCount = (macRt ? 1 : 0) + (virtioRt ? 1 : 0)
  const runtimeRingPct = runtimeReadyCount * 50

  const runningSummaries = summaries.filter((s) => (transitions[s.name] ?? s.state) === 'running')
  const quickListVMs = runningSummaries.length > 0 ? runningSummaries : summaries.slice(0, 5)
  const runningTasks = tasks.filter((tk) => tk.status === 'running')

  const cpuTopoText = host.has_hybrid_cores && host.p_core_count > 0
    ? tr('ovKpiCpuHybrid', { p: host.p_core_count, e: host.e_core_count + (host.lpe_core_count || 0), logical: host.logical_cpus })
    : tr('ovKpiCpuCores', { phys: host.physical_cores || host.logical_cpus, logical: host.logical_cpus })

  return (
    <div className="studio-page overview-page">
      {/* Row 1: Quick Actions & Readiness Pills */}
      <div className="ov-top-strip">
        <div className="ov-quick-actions">
          <Button variant="primary" icon={<Plus size={14} />} onClick={onNewVM}>
            {tr('newVM')}
          </Button>
          <Button variant="secondary" icon={<Upload size={14} />} onClick={onImportVM}>
            {tr('fleetImportAction')}
          </Button>
          <Button variant="secondary" icon={<Download size={14} />} onClick={() => onNavigate(INSTALLERS_ID)}>
            {tr('ovQuickInstallers')}
          </Button>
          <Button variant="secondary" icon={<Sparkles size={14} />} onClick={() => onNavigate(SETTINGS_ID)}>
            {tr('ovQuickMcp')}
          </Button>
        </div>

        <div className="ov-status-pills">
          <button
            type="button"
            className={`ov-ready-pill ${whpxReady ? 'pill-emerald' : 'pill-rose'}`}
            onClick={() => onNavigate(HOST_ID)}
          >
            <ShieldCheck size={12} aria-hidden="true" />
            <span>{tr(host.os === 'linux' ? (whpxReady ? 'ovReadyPillKvm' : 'ovNeedsKvmPill') : (whpxReady ? 'ovReadyPill' : 'ovNeedsWhpxPill'))}</span>
          </button>
          {recGPU?.vulkan_version && (
            <span className="ov-ready-pill pill-cyan mono tnum">
              Vulkan {recGPU.vulkan_version}
            </span>
          )}
          {macRt && (
            <button type="button" className="ov-ready-pill pill-os-macos mono" onClick={() => onNavigate(HOST_ID)}>
              macOS {macRt.commit}
            </button>
          )}
          {virtioRt && (
            <button type="button" className="ov-ready-pill pill-os-android mono" onClick={() => onNavigate(HOST_ID)}>
              VirtIO {virtioRt.commit}
            </button>
          )}
        </div>
      </div>

      {/* Row 2: 4 Color-Coded Liquid Glass Ring KPI Cards */}
      <div className="ov-kpi-grid">
        {/* KPI 1: CPU (Cobalt) */}
        <section className="studio-card ov-kpi-card ov-kpi-cpu">
          <div className="ov-kpi-head">
            <span className="ov-kpi-title">
              <span className="ov-kpi-icon" aria-hidden="true"><Cpu size={14} /></span>
              {tr('ovKpiCpu')}
            </span>
            <span className="ov-kpi-badge mono tnum">{host.logical_cpus}T</span>
          </div>
          <div className="ov-kpi-body">
            <RingGauge percent={cpuPct} color="var(--kpi-cpu)" label={`${cpuPct.toFixed(0)}%`} />
            <div className="ov-kpi-metrics">
              <div className="ov-kpi-big mono tnum">{cpuPct.toFixed(1)}%</div>
              <div className="ov-kpi-sub">{live?.cpu_model || cpuTopoText}</div>
              <div className="ov-kpi-meta">
                {live?.allocated_vcpus ? tr('ovKpiCpuAllocated', { n: live.allocated_vcpus }) : cpuTopoText}
              </div>
            </div>
          </div>
          <div className="ov-kpi-spark">
            <Sparkline values={cpuHistory} color="var(--kpi-cpu)" />
          </div>
        </section>

        {/* KPI 2: Memory & Commit Pool (Violet) */}
        <section className="studio-card ov-kpi-card ov-kpi-mem">
          <div className="ov-kpi-head">
            <span className="ov-kpi-title">
              <span className="ov-kpi-icon" aria-hidden="true"><MemoryStick size={14} /></span>
              {tr('ovKpiMem')}
            </span>
            <span className="ov-kpi-badge mono tnum">{totalRamGB.toFixed(0)} GiB</span>
          </div>
          <div className="ov-kpi-body">
            <RingGauge percent={memPct} color="var(--kpi-mem)" label={`${memPct}%`} />
            <div className="ov-kpi-metrics">
              <div className="ov-kpi-big mono tnum">{usedRamGB.toFixed(1)} GiB</div>
              <div className="ov-kpi-sub">
                {tr('ovKpiMemAvail', { avail: availRamGB.toFixed(1), total: totalRamGB.toFixed(0) })}
              </div>
              <div className="ov-kpi-meta">
                {tr('ovKpiMemCommit', { commit: commitAvailGB.toFixed(1) })}
              </div>
            </div>
          </div>
          <div className="ov-kpi-spark">
            <Sparkline values={memHistory} color="var(--kpi-mem)" />
          </div>
        </section>

        {/* KPI 3: Storage & DataRoot (Emerald) */}
        <section className="studio-card ov-kpi-card ov-kpi-disk">
          <div className="ov-kpi-head">
            <span className="ov-kpi-title">
              <span className="ov-kpi-icon" aria-hidden="true"><HardDrive size={14} /></span>
              {tr('ovKpiDisk')}
            </span>
            {host.deep_backing_chains && host.deep_backing_chains.length > 0 ? (
              <span className="ov-kpi-badge is-warn">{tr('ovChainWarn')}</span>
            ) : (
              <span className="ov-kpi-badge mono">{(host.data_root_drive_type || 'SSD').toUpperCase()}</span>
            )}
          </div>
          <div className="ov-kpi-body">
            <RingGauge percent={diskUsedPct} color="var(--kpi-disk)" label={`${Math.round(diskUsedPct)}%`} />
            <div className="ov-kpi-metrics">
              <div className="ov-kpi-big mono tnum">
                {diskTotalGB > 0 ? `${diskUsedGB.toFixed(0)} GiB` : `${diskFreeGB.toFixed(0)} GiB`}
              </div>
              <div className="ov-kpi-sub">
                {diskTotalGB > 0
                  ? tr('ovKpiDiskAvail', { free: diskFreeGB.toFixed(0), total: diskTotalGB.toFixed(0) })
                  : tr('footerDiskValue', { gb: diskFreeGB.toFixed(0) })}
              </div>
              <div className="ov-kpi-meta">
                {storage
                  ? tr('ovKpiDiskBreakdown', {
                    vms: formatBytes(storage.vms_bytes, locale),
                    img: formatBytes(storage.installers_bytes, locale),
                    rt: formatBytes(storage.runtimes_bytes, locale),
                  })
                  : state.config.data_root}
              </div>
            </div>
          </div>
          <div className="ov-disk-bar" aria-hidden="true">
            <span className="ov-disk-fill" style={{ width: `${Math.min(100, Math.max(4, diskUsedPct))}%` }} />
          </div>
        </section>

        {/* KPI 4: GPU & Dual Runtimes (Amber) */}
        <section className="studio-card ov-kpi-card ov-kpi-gpu">
          <div className="ov-kpi-head">
            <span className="ov-kpi-title">
              <span className="ov-kpi-icon" aria-hidden="true"><Monitor size={14} /></span>
              {tr('ovKpiGpu')}
            </span>
            <span className="ov-kpi-badge mono tnum">{runtimeReadyCount}/2</span>
          </div>
          <div className="ov-kpi-body">
            <RingGauge percent={runtimeRingPct} color="var(--kpi-gpu)" label={`${runtimeReadyCount}/2`} />
            <div className="ov-kpi-metrics">
              <div className="ov-kpi-gpu-name">{recGPU?.name || tr('ovKpiGpuNone')}</div>
              <div className="ov-kpi-rt-pills">
                <span className={`fleet-pill ${macRt ? 'pill-os-macos' : 'pill-rose'}`}>
                  {tr('ovRtMacos')}: {macRt ? macRt.commit : tr('ovRtMissing')}
                </span>
                <span className={`fleet-pill ${virtioRt ? 'pill-os-android' : 'pill-amber'}`}>
                  {tr('ovRtVirtio')}: {virtioRt ? virtioRt.commit : tr('ovRtMissing')}
                </span>
              </div>
            </div>
          </div>
        </section>
      </div>

      {/* Row 3: Lower Dual-Column Split (60% Platform + Active VMs / 40% Live Activity Feed) */}
      <div className="ov-lower-grid">
        <div className="ov-lower-left">
          {/* Workstation Engine & Readiness Card */}
          <section className="studio-card ov-panel">
            <div className="ov-panel-head">
              <h2 className="ov-panel-title">
                <Server size={15} aria-hidden="true" />
                {tr('ovSectionPlatform')}
              </h2>
              <button type="button" className="ov-panel-link" onClick={() => onNavigate(HOST_ID)}>
                {tr('ovManageHost')}
              </button>
            </div>
            <div className="ov-sub-grid">
              <div className="ov-sub-tile">
                <div className="ov-sub-label">{tr('ovCardWhpx')}</div>
                <div className="ov-sub-val">{tr(whpxReady ? 'ovReadyPill' : 'ovNeedsWhpxPill')}</div>
                <div className="ov-sub-hint">
                  {host.whpx_caps?.nested_vmx ? 'WHPX · Nested VMX' : 'Windows Hypervisor'}
                </div>
              </div>
              <div className="ov-sub-tile">
                <div className="ov-sub-label">{tr('ovCardRuntimes')}</div>
                <div className="ov-sub-val mono">{state.runtimes?.length ?? 0}</div>
                <div className="ov-sub-hint">
                  {macRt ? `reims-vgpu ${macRt.commit}` : 'reims-vgpu —'} · {virtioRt ? `virtio ${virtioRt.commit}` : 'virtio —'}
                </div>
              </div>
              <div className="ov-sub-tile">
                <div className="ov-sub-label">{tr('ovCardCollab')}</div>
                <div className="ov-sub-val">
                  {live?.mcp_running
                    ? tr('ovMcpActive', { port: live.mcp_port ?? 0 })
                    : tr('ovMcpIdle')}
                </div>
                <div className="ov-sub-hint">{state.config.data_root}</div>
              </div>
            </div>
          </section>

          {/* Active & Recent Instances Quick Table */}
          <section className="studio-card ov-panel">
            <div className="ov-panel-head">
              <h2 className="ov-panel-title">
                <Monitor size={15} aria-hidden="true" />
                {tr('ovSectionActiveVMs')}
              </h2>
              <button type="button" className="ov-panel-link" onClick={() => onNavigate(FLEET_ID)}>
                {tr('ovManageFleet')}
              </button>
            </div>
            {quickListVMs.length === 0 ? (
              <div className="ov-empty-inline">
                <div className="ov-empty-title">{tr('ovNoRunningVMs')}</div>
                <div className="ov-empty-sub">{tr('ovNoRunningHint')}</div>
              </div>
            ) : (
              <div className="ov-vm-list">
                {quickListVMs.map((vm) => {
                  const st = transitions[vm.name] ?? vm.state
                  const running = st === 'running'
                  const osKind = vm.os_kind || 'macos'
                  const label = vm.display_name || vm.name
                  const major = osKind === 'macos' ? macOSMajor(vm.macos_release, vm.name, vm.display_name) : null
                  return (
                    <div key={vm.name} className="ov-vm-row" onClick={() => onSelectVM(vm.name)}>
                      <span className="fleet-card-art">
                        <VersionArt shape="tile" major={major} osKind={osKind} name={label} />
                      </span>
                      <div className="ov-vm-main">
                        <div className="ov-vm-name">
                          <span>{label}</span>
                          <span className={`fleet-pill pill-os-${osKind} fleet-pill-xs`}>{osKind.toUpperCase()}</span>
                        </div>
                        <div className="ov-vm-meta mono tnum">
                          {vm.cpus > 0 ? `${vm.cpus} vCPU` : '—'}
                          {vm.memory ? ` · ${formatMemory(vm.memory, locale)}` : ''}
                          {running && (vm.memory_rss_bytes ?? 0) > 0 ? ` · ${(vm.cpu_percent ?? 0).toFixed(0)}% · ${formatBytes(vm.memory_rss_bytes ?? 0, locale)}` : ''}
                          {running && (vm.uptime_seconds ?? 0) > 0 ? ` · ${formatUptime(vm.uptime_seconds ?? 0, locale)}` : ''}
                        </div>
                      </div>
                      <span className={`fleet-state-pill is-${statusKind(st)}`}>
                        <StatusShape kind={statusKind(st)} />
                        <span>{tr(`state_${st}` as I18nKey)}</span>
                      </span>
                      <div className="ov-vm-act" onClick={(e) => e.stopPropagation()}>
                        {running ? (
                          <button type="button" className="fleet-act-btn is-primary" onClick={() => onVMAction(vm.name, 'focus')}>
                            <AppWindow size={12} aria-hidden="true" />
                            <span>{tr('showWindow')}</span>
                          </button>
                        ) : (
                          <button type="button" className="fleet-act-btn" onClick={() => onVMAction(vm.name, 'start')}>
                            <Play size={12} aria-hidden="true" />
                            <span>{tr('start')}</span>
                          </button>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>

        {/* Right Column: Live Activity & Background Task Feed */}
        <section className="studio-card ov-panel ov-activity-panel">
          <div className="ov-panel-head">
            <h2 className="ov-panel-title">
              <Activity size={15} aria-hidden="true" />
              {tr('ovSectionActivity')}
            </h2>
            <span className="ov-activity-count mono tnum">{runningTasks.length + activities.length}</span>
          </div>

          <div className="ov-activity-list">
            {runningTasks.map((tk) => (
              <div key={tk.id} className="ov-activity-item is-task">
                <span className="ov-act-badge is-info">TASK</span>
                <div className="ov-act-body">
                  <div className="ov-act-title">{tk.subject || tk.kind}</div>
                  {tk.step && <div className="ov-act-detail">{tk.step}</div>}
                  <div className="ov-task-bar">
                    <span style={{ width: `${Math.min(100, Math.max(8, tk.percent || 15))}%` }} />
                  </div>
                </div>
                {tk.percent >= 0 && <span className="ov-act-time mono tnum">{Math.floor(tk.percent)}%</span>}
              </div>
            ))}

            {activities.length === 0 && runningTasks.length === 0 ? (
              <div className="ov-empty-inline">
                <div className="ov-empty-sub">{tr('ovActivityEmpty')}</div>
              </div>
            ) : (
              activities.slice(0, 14).map((item) => (
                <div key={item.id} className="ov-activity-item">
                  <span className={`ov-act-badge is-${item.level}`}>
                    {item.level === 'error' ? <AlertTriangle size={11} aria-hidden="true" /> : item.level.toUpperCase()}
                  </span>
                  <div className="ov-act-body">
                    <div className="ov-act-title">
                      <span>{activityTitle(item, tr)}</span>
                      {item.target && <span className="ov-act-target mono">@{item.target}</span>}
                    </div>
                    {item.detail && <div className="ov-act-detail">{item.detail}</div>}
                  </div>
                  <span className="ov-act-time mono tnum">{formatRelTime(item.ts, locale)}</span>
                </div>
              ))
            )}
          </div>

          <div className="ov-activity-foot">
            <span className="muted tnum">
              {tr('ovSummaryBar', { running: runningSummaries.length, total: summaries.length })}
            </span>
            <div className="hstack">
              <button type="button" className="fleet-act-btn" onClick={onOpenLogs}>{tr('logButton')}</button>
              <button type="button" className="fleet-act-btn" onClick={() => onNavigate(FLEET_ID)}>{tr('navFleet')}</button>
            </div>
          </div>
        </section>
      </div>
    </div>
  )
}

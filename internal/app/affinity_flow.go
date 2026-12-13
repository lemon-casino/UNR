package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/qmp"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"time"
)

// VMAffinityUpdate is the payload passed from the UI to save and live-apply a
// VM's CPU affinity mapping and EcoQoS power-throttling policy.
type VMAffinityUpdate struct {
	Mode               string `json:"mode"`
	CPUs               []int  `json:"cpus,omitempty"`
	DisableEcoQoS      bool   `json:"disable_eco_qos"`
	IsolateVCPUThreads *bool  `json:"isolate_vcpu_threads,omitempty"`
}

// VMAffinityStatus describes both the saved per-VM affinity policy and the live
// QEMU process affinity state (when the VM is running).
type VMAffinityStatus struct {
	Mode               string      `json:"mode"`
	CPUs               []int       `json:"cpus"`
	DisableEcoQoS      bool        `json:"disable_eco_qos"`
	IsolateVCPUThreads bool        `json:"isolate_vcpu_threads"`
	EffectiveMode      string      `json:"effective_mode"`
	EffectiveCPUs      []int       `json:"effective_cpus"`
	EffectiveMaskHex   string      `json:"effective_mask_hex"`
	VCPUs              int         `json:"vcpus"`
	Oversubscribed     bool        `json:"oversubscribed"`
	Running            bool        `json:"running"`
	PID                int         `json:"pid,omitempty"`
	LiveCPUs           []int       `json:"live_cpus,omitempty"`
	LiveMaskHex        string      `json:"live_mask_hex,omitempty"`
	LiveReadError      string      `json:"live_read_error,omitempty"`
	ThreadPinActive    bool        `json:"thread_pin_active,omitempty"`
	VCPUPinMap         map[int]int `json:"vcpu_pin_map,omitempty"`
	HelperCPUs         []int       `json:"helper_cpus,omitempty"`
}

func (a *App) findRunningVMPID(ctx context.Context, name string) int {
	if _, info, ok := a.resolveNonMacOSDriver(ctx, name); ok {
		if isLiveVMState(info.State) && info.PID != nil && *info.PID > 0 {
			return *info.PID
		}
		return 0
	}
	if c, err := a.client(); err == nil {
		if vms, lerr := c.List(ctx); lerr == nil {
			for _, vm := range vms {
				if vm.Name == name && isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
					return *vm.PID
				}
			}
			return 0
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, vm := range a.lastVMs {
		if vm.Name == name && isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
			return *vm.PID
		}
	}
	return 0
}

func (a *App) queryLiveVCPUThreads(ctx context.Context, name, vmDir string, driverData map[string]any) []host.VCPUThread {
	var sockets []string
	if driverData != nil {
		if s, ok := driverData["qmp_socket"].(string); ok && strings.TrimSpace(s) != "" {
			sockets = append(sockets, strings.TrimSpace(s))
		}
	}
	if len(sockets) == 0 && strings.TrimSpace(vmDir) != "" {
		a.mu.Lock()
		tmpDir := ""
		if a.cfg != nil {
			tmpDir = a.cfg.TempDir()
		}
		a.mu.Unlock()
		sockets = qmp.SocketPathCandidates(vmDir, name, tmpDir)
	}
	if len(sockets) == 0 {
		return nil
	}
	qctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	cpus, err := qmp.QueryCPUsFastCandidates(qctx, sockets)
	if err != nil || len(cpus) == 0 {
		return nil
	}
	out := make([]host.VCPUThread, 0, len(cpus))
	for _, c := range cpus {
		if c.ThreadID > 0 {
			out = append(out, host.VCPUThread{CPUIndex: c.CPUIndex, ThreadID: c.ThreadID})
		}
	}
	return out
}

// applySavedVMAffinity applies the persisted per-VM (or global auto P-core)
// CPU affinity, 1:1 vCPU thread pinning, and EcoQoS policy to a running VM process.
func (a *App) applySavedVMAffinity(name, vmDir string, rep host.Report, pid, vcpus int) {
	if pid <= 0 || strings.TrimSpace(vmDir) == "" {
		return
	}
	var driverData map[string]any
	if _, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		driverData = info.DriverData
	}
	vcpuThreads := a.queryLiveVCPUThreads(a.baseCtx(), name, vmDir, driverData)
	a.mu.Lock()
	globalAutoPin := a.cfg.AutoPinPCores
	loc := a.cfg.Locale
	a.mu.Unlock()
	_, line, err := vmstart.ApplyVMAffinityWithThreads(loc, rep, vmDir, globalAutoPin, pid, vcpus, vcpuThreads, false)
	if line != "" {
		a.emitLog(name, line)
	}
	if err != nil {
		a.emitLog(name, "CPU affinity warning: "+err.Error())
	}
}

func buildVMAffinityStatus(detail reims.VMDetail, rep host.Report, globalAutoPin bool, pid int, vcpuThreads ...[]host.VCPUThread) VMAffinityStatus {
	cfg := vmstart.ReadVMAffinity(detail.Directory)
	res := vmstart.ResolveVMAffinity(cfg, globalAutoPin, rep, detail.CPUs)
	savedCPUs := cfg.CPUs
	if savedCPUs == nil {
		savedCPUs = []int{}
	}
	effCPUs := res.CPUs
	if effCPUs == nil {
		effCPUs = []int{}
	}
	st := VMAffinityStatus{
		Mode:               string(res.ConfigMode),
		CPUs:               savedCPUs,
		DisableEcoQoS:      res.DisableEcoQoS,
		IsolateVCPUThreads: res.IsolateVCPUThreads,
		EffectiveMode:      string(res.EffectiveMode),
		EffectiveCPUs:      effCPUs,
		EffectiveMaskHex:   res.MaskHex,
		VCPUs:              detail.CPUs,
		Oversubscribed:     detail.CPUs > 0 && len(effCPUs) > 0 && len(effCPUs) < detail.CPUs,
		Running:            isLiveVMState(detail.State) || pid > 0,
		PID:                pid,
	}
	if pid > 0 {
		if procMask, _, err := host.GetProcessAffinityMask(uint32(pid)); err == nil {
			limit := rep.LogicalCPUs
			if limit <= 0 || limit > 64 {
				limit = 64
			}
			st.LiveCPUs = host.MaskToCPUs(procMask, limit)
			st.LiveMaskHex = fmt.Sprintf("0x%X", procMask)
		} else {
			st.LiveReadError = err.Error()
		}
		var threads []host.VCPUThread
		if len(vcpuThreads) > 0 {
			threads = vcpuThreads[0]
		}
		if res.IsolateVCPUThreads && len(threads) > 0 && res.ConfigMode != vmstart.AffinityAll &&
			(res.ShouldPin || (res.ConfigMode == vmstart.AffinityAuto && globalAutoPin)) {
			tids, _ := host.ListProcessThreads(uint32(pid))
			plan := host.PlanThreadPinning(rep, string(res.EffectiveMode), res.Mask, threads, tids)
			if len(plan.VCPUPinMap) > 0 {
				st.ThreadPinActive = true
				st.VCPUPinMap = plan.VCPUPinMap
				st.HelperCPUs = plan.HelperCPUs
			}
		}
	}
	return st
}

// GetVMAffinity returns the per-VM processor affinity configuration, resolved
// effective CPU set, and live QEMU process/thread affinity state when running.
func (a *App) GetVMAffinity(name string) (VMAffinityStatus, error) {
	detail, err := a.GetVMDetail(name)
	if err != nil {
		return VMAffinityStatus{}, err
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	globalAutoPin := a.cfg.AutoPinPCores
	a.mu.Unlock()
	rep := host.Inspect(root)
	pid := 0
	var vcpuThreads []host.VCPUThread
	if isLiveVMState(detail.State) {
		pid = a.findRunningVMPID(a.baseCtx(), name)
		if pid > 0 {
			vcpuThreads = a.queryLiveVCPUThreads(a.baseCtx(), name, detail.Directory, detail.DriverData)
		}
	}
	return buildVMAffinityStatus(detail, rep, globalAutoPin, pid, vcpuThreads), nil
}

// SetVMAffinity saves a VM's processor affinity mapping and immediately applies
// it (plus 1:1 thread pinning and EcoQoS control) to the running QEMU process.
func (a *App) SetVMAffinity(name string, req VMAffinityUpdate) (VMAffinityStatus, error) {
	detail, err := a.GetVMDetail(name)
	if err != nil {
		return VMAffinityStatus{}, err
	}
	if detail.Directory == "" {
		return VMAffinityStatus{}, fmt.Errorf("VM %s has no directory", name)
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	globalAutoPin := a.cfg.AutoPinPCores
	loc := a.cfg.Locale
	a.mu.Unlock()

	rep := host.Inspect(root)
	curCfg := vmstart.ReadVMAffinity(detail.Directory)
	eco := req.DisableEcoQoS
	iso := curCfg.ShouldIsolateVCPUThreads()
	if req.IsolateVCPUThreads != nil {
		iso = *req.IsolateVCPUThreads
	}
	if _, err := vmstart.SaveVMAffinity(detail.Directory, vmstart.VMAffinityConfig{
		Mode:               vmstart.AffinityMode(req.Mode),
		CPUs:               req.CPUs,
		DisableEcoQoS:      &eco,
		IsolateVCPUThreads: &iso,
	}, rep.LogicalCPUs); err != nil {
		return VMAffinityStatus{}, err
	}

	pid := 0
	var vcpuThreads []host.VCPUThread
	if isLiveVMState(detail.State) {
		pid = a.findRunningVMPID(a.baseCtx(), name)
		if pid > 0 {
			vcpuThreads = a.queryLiveVCPUThreads(a.baseCtx(), name, detail.Directory, detail.DriverData)
		}
	}
	if pid > 0 {
		_, line, applyErr := vmstart.ApplyVMAffinityWithThreads(loc, rep, detail.Directory, globalAutoPin, pid, detail.CPUs, vcpuThreads, true)
		if line != "" {
			a.emitLog(name, line)
		}
		if applyErr != nil {
			return buildVMAffinityStatus(detail, rep, globalAutoPin, pid, vcpuThreads), applyErr
		}
	}
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return buildVMAffinityStatus(detail, rep, globalAutoPin, pid, vcpuThreads), nil
}

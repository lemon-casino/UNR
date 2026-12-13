package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// VMSummary is a lightweight, single-IPC snapshot of a VM used by the multi-OS
// Fleet view (card grid & table) and Overview dashboard without spawning N
// subprocesses.
type VMSummary struct {
	Name            string   `json:"name"`
	DisplayName     string   `json:"display_name,omitempty"`
	OSKind          string   `json:"os_kind"`
	DriverID        string   `json:"driver_id"`
	DriverName      string   `json:"driver_name,omitempty"`
	State           string   `json:"state"`
	PID             int      `json:"pid,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	MacOSRelease    string   `json:"macos_release,omitempty"`
	CPUs            int      `json:"cpus"`
	Memory          string   `json:"memory"`
	DiskSize        string   `json:"disk_size,omitempty"`
	DiskActualBytes uint64   `json:"disk_actual_bytes,omitempty"`
	DiskVirtualBytes uint64  `json:"disk_virtual_bytes,omitempty"`
	DiskController  string   `json:"disk_controller,omitempty"`
	Graphics        string   `json:"graphics,omitempty"`
	Firmware        string   `json:"firmware,omitempty"`
	Resolution      string   `json:"resolution,omitempty"`
	AutoResolution  bool     `json:"auto_resolution,omitempty"`
	Displays        int      `json:"displays,omitempty"`
	Borderless      bool     `json:"borderless,omitempty"`
	SSHPort         int      `json:"ssh_port,omitempty"`
	ADBPort         int      `json:"adb_port,omitempty"`
	HasInstaller    bool     `json:"has_installer,omitempty"`
	RecoveryMode    bool     `json:"recovery_mode,omitempty"`
	PendingCount    int      `json:"pending_count,omitempty"`
	CPUPercent      float64  `json:"cpu_percent,omitempty"`
	MemoryRSSBytes  uint64   `json:"memory_rss_bytes,omitempty"`
	UptimeSeconds   int64    `json:"uptime_seconds,omitempty"`
}

// RunningVMLiveStat holds compact live usage for a running VM in Overview.
type RunningVMLiveStat struct {
	Name           string  `json:"name"`
	DisplayName    string  `json:"display_name,omitempty"`
	OSKind         string  `json:"os_kind"`
	PID            int     `json:"pid,omitempty"`
	CPUs           int     `json:"cpus"`
	Memory         string  `json:"memory"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryRSSBytes uint64  `json:"memory_rss_bytes"`
	UptimeSeconds  int64   `json:"uptime_seconds"`
}

// HostLiveMetrics carries lightweight real-time host + running VM telemetry
// polled only while the Overview dashboard is visible.
type HostLiveMetrics struct {
	SampledAt       int64               `json:"sampled_at"`
	CPUPercent      float64             `json:"cpu_percent"`
	CPUModel        string              `json:"cpu_model,omitempty"`
	LogicalCPUs     int                 `json:"logical_cpus"`
	TotalRAMGB      float64             `json:"total_ram_gb"`
	AvailRAMGB      float64             `json:"avail_ram_gb"`
	MemoryLoadPct   int                 `json:"memory_load_pct"`
	CommitAvailGB   float64             `json:"commit_avail_gb"`
	CommitLimitGB   float64             `json:"commit_limit_gb"`
	DiskTotalGB     float64             `json:"disk_total_gb"`
	DiskFreeGB      float64             `json:"disk_free_gb"`
	DiskUsedPct     float64             `json:"disk_used_pct"`
	TotalVMs        int                 `json:"total_vms"`
	RunningVMs      int                 `json:"running_vms"`
	SuspendedVMs    int                 `json:"suspended_vms"`
	AllocatedVCPUs  int                 `json:"allocated_vcpus"`
	RunningRAMBytes uint64              `json:"running_ram_bytes"`
	MCPRunning      bool                `json:"mcp_running"`
	MCPPort         int                 `json:"mcp_port,omitempty"`
	VMStats         []RunningVMLiveStat `json:"vm_stats"`
}

// ActivityItem represents one recent local workstation lifecycle, task, or MCP event.
type ActivityItem struct {
	ID     uint64 `json:"id"`
	TS     int64  `json:"ts"` // Unix milliseconds
	Kind   string `json:"kind"` // "vm" | "runtime" | "mcp" | "system"
	Level  string `json:"level"` // "ok" | "info" | "warn" | "error"
	Target string `json:"target,omitempty"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
}

const maxActivityItems = 60

func (a *App) recordActivity(kind, level, target, action, detail string) {
	if strings.TrimSpace(action) == "" {
		return
	}
	if kind == "" {
		kind = "system"
	}
	if level == "" {
		level = "info"
	}
	detail = reims.RedactText(strings.TrimSpace(detail))

	a.activityMu.Lock()
	a.nextActivityID++
	item := ActivityItem{
		ID:     a.nextActivityID,
		TS:     time.Now().UnixMilli(),
		Kind:   kind,
		Level:  level,
		Target: strings.TrimSpace(target),
		Action: strings.TrimSpace(action),
		Detail: detail,
	}
	a.activities = append(a.activities, item)
	if len(a.activities) > maxActivityItems {
		a.activities = append([]ActivityItem(nil), a.activities[len(a.activities)-maxActivityItems:]...)
	}
	ctx := a.ctx
	a.activityMu.Unlock()

	if ctx != nil {
		wailsRuntime.EventsEmit(ctx, "reims:activity", item)
	}
}

// GetRecentActivities returns the newest-first local activity ring buffer.
func (a *App) GetRecentActivities() []ActivityItem {
	a.activityMu.Lock()
	defer a.activityMu.Unlock()
	n := len(a.activities)
	out := make([]ActivityItem, 0, n)
	for i := n - 1; i >= 0; i-- {
		out = append(out, a.activities[i])
	}
	return out
}

// GetVMSummaries returns lightweight metadata and live usage for every VM in a
// single fast pass by reading local config headers directly (no subprocesses).
func (a *App) GetVMSummaries() []VMSummary {
	ctx := context.Background()
	vms, _ := a.polledVMs(ctx)

	a.mu.Lock()
	transitions := make(map[string]string, len(a.transitions))
	for k, v := range a.transitions {
		transitions[k] = v
	}
	pendingCounts := make(map[string]int, len(a.pendingChanges))
	for k, v := range a.pendingChanges {
		pendingCounts[k] = len(v)
	}
	a.mu.Unlock()

	out := make([]VMSummary, 0, len(vms))
	for _, vm := range vms {
		s := a.buildVMSummary(vm, transitions[vm.Name], pendingCounts[vm.Name])
		out = append(out, s)
	}
	return out
}

func (a *App) buildVMSummary(vm reims.VMListItem, transition string, pendingCount int) VMSummary {
	state := vm.State
	if transition != "" {
		state = transition
	}
	driverID := vm.DriverID
	osKind := vm.OSKind
	if driverID == "" {
		driverID = driver.BuiltinReimsMacOSDriverID
	}
	if osKind == "" {
		osKind = "macos"
	}
	s := VMSummary{
		Name:         vm.Name,
		DisplayName:  strings.TrimSpace(a.GetVMNote(vm.Name)),
		OSKind:       osKind,
		DriverID:     driverID,
		DriverName:   vm.DriverName,
		State:        state,
		Capabilities: append([]string(nil), vm.Capabilities...),
		PendingCount: pendingCount,
		Displays:     1,
	}
	if vm.PID != nil && *vm.PID > 0 {
		s.PID = *vm.PID
	}

	var diskPath string
	if driverID == driver.BuiltinReimsMacOSDriverID {
		s.MacOSRelease = strings.TrimSpace(a.GetVMMacOS(vm.Name))
		s.Firmware = "opencore"
		s.Graphics = "reims-vgpu"
		if vm.Dir != "" {
			meta := readMacOSVMTomlSummary(vm.Dir)
			s.CPUs = meta.CPUs
			s.Memory = meta.Memory
			if meta.Graphics != "" {
				s.Graphics = meta.Graphics
			}
			s.Resolution = meta.Resolution
			if meta.Displays > 0 {
				s.Displays = meta.Displays
			}
			s.Borderless = meta.Borderless
			s.SSHPort = meta.SSHPort
			s.DiskController = meta.DiskController
			s.HasInstaller = meta.HasInstaller
			s.RecoveryMode = meta.RecoveryMode
			s.AutoResolution = vmstart.SupportsAutoResolution(s.Graphics) && vmstart.ReadVMDisplay(vm.Dir).AutoResolution
			diskPath = meta.DiskPath
		}
	} else if vm.Dir != "" {
		if cfg, err := qemu.ReadVMConfig(vm.Dir); err == nil {
			s.CPUs = cfg.CPUs
			s.Memory = cfg.Memory
			s.DiskSize = cfg.DiskSize
			s.Graphics = cfg.Graphics
			s.Firmware = cfg.Firmware
			s.Resolution = cfg.Resolution
			s.AutoResolution = strings.TrimSpace(cfg.Resolution) == ""
			if cfg.Displays > 0 {
				s.Displays = cfg.Displays
			}
			s.Borderless = cfg.Borderless
			s.SSHPort = cfg.SSHPort
			s.ADBPort = cfg.ADBPort
			s.HasInstaller = strings.TrimSpace(cfg.ISOPath) != ""
			diskPath = cfg.DiskPath(vm.Dir)
			if isLiveVMState(s.State) {
				if rtSt, rerr := qemu.ReadRuntimeState(vm.Dir); rerr == nil && rtSt.EffectiveGraphics != "" {
					s.Graphics = rtSt.EffectiveGraphics
				}
			}
		}
	}

	if diskPath != "" {
		if du, err := host.InspectDiskUsage(diskPath); err == nil {
			s.DiskActualBytes = du.ActualBytes
			s.DiskVirtualBytes = du.VirtualBytes
			if s.DiskSize == "" && du.VirtualBytes > 0 {
				s.DiskSize = fmt.Sprintf("%.0fG", float64(du.VirtualBytes)/(1024*1024*1024))
			}
		}
	}

	if isLiveVMState(vm.State) && s.PID > 0 {
		if sample, err := host.SampleProcessStats(s.PID); err == nil {
			a.mu.Lock()
			prev := a.procSamples[vm.Name]
			a.procSamples[vm.Name] = sample
			a.mu.Unlock()
			s.CPUPercent = host.ComputeCPUPercent(prev, sample, runtime.NumCPU())
			s.MemoryRSSBytes = sample.WorkingSet
			if !sample.CreatedAt.IsZero() {
				if sec := int64(time.Since(sample.CreatedAt).Seconds()); sec > 0 {
					s.UptimeSeconds = sec
				}
			}
		}
	}
	return s
}

// GetHostLiveMetrics returns lightweight real-time host CPU, memory, commit,
// DataRoot disk, MCP status, and running VM resource usage for the Overview page.
func (a *App) GetHostLiveMetrics() HostLiveMetrics {
	cfg := a.runtimeConfig()
	cpuSample, err := host.SampleHostCPU()
	var cpuPct float64
	if err == nil {
		a.mu.Lock()
		prev := a.lastHostCPU
		a.lastHostCPU = cpuSample
		a.mu.Unlock()
		cpuPct = host.ComputeHostCPUPercent(prev, cpuSample)
	}
	mem := host.SampleHostMemory()
	disk := host.SampleDiskSpace(cfg.DataRoot)
	summaries := a.GetVMSummaries()

	a.mcpHTTPMu.Lock()
	mcpRunning := a.mcpHTTP != nil
	mcpPort := a.mcpHTTPPort
	a.mcpHTTPMu.Unlock()

	out := HostLiveMetrics{
		SampledAt:     time.Now().UnixMilli(),
		CPUPercent:    cpuPct,
		CPUModel:      host.ReadCPUModelName(),
		LogicalCPUs:   runtime.NumCPU(),
		TotalRAMGB:    mem.TotalRAMGB,
		AvailRAMGB:    mem.AvailRAMGB,
		MemoryLoadPct: mem.MemoryLoadPct,
		CommitAvailGB: mem.CommitAvailGB,
		CommitLimitGB: mem.CommitLimitGB,
		DiskTotalGB:   disk.TotalGB,
		DiskFreeGB:    disk.FreeGB,
		DiskUsedPct:   disk.UsedPct,
		TotalVMs:      len(summaries),
		MCPRunning:    mcpRunning,
		MCPPort:       mcpPort,
		VMStats:       make([]RunningVMLiveStat, 0),
	}
	for _, s := range summaries {
		switch s.State {
		case "running", "paused":
			out.RunningVMs++
			out.AllocatedVCPUs += s.CPUs
			out.RunningRAMBytes += s.MemoryRSSBytes
			out.VMStats = append(out.VMStats, RunningVMLiveStat{
				Name:           s.Name,
				DisplayName:    s.DisplayName,
				OSKind:         s.OSKind,
				PID:            s.PID,
				CPUs:           s.CPUs,
				Memory:         s.Memory,
				CPUPercent:     s.CPUPercent,
				MemoryRSSBytes: s.MemoryRSSBytes,
				UptimeSeconds:  s.UptimeSeconds,
			})
		case "suspended":
			out.SuspendedVMs++
		}
	}
	return out
}

type macOSTomlSummary struct {
	CPUs           int
	Memory         string
	Graphics       string
	Resolution     string
	Displays       int
	Borderless     bool
	SSHPort        int
	DiskController string
	HasInstaller   bool
	RecoveryMode   bool
	DiskPath       string
}

// readMacOSVMTomlSummary performs a fast read-only scan of vm.toml for card
// display metadata. It never modifies vm.toml.
func readMacOSVMTomlSummary(vmDir string) macOSTomlSummary {
	var out macOSTomlSummary
	out.Displays = 1
	out.DiskPath = filepath.Join(vmDir, "disk.qcow2")

	raw, err := os.ReadFile(filepath.Join(vmDir, "vm.toml"))
	if err != nil {
		return out
	}
	section := ""
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if strings.HasPrefix(line, "[[") {
				section = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "[["), "]]"))
			} else {
				section = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			}
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := stripTOMLInlineComment(strings.TrimSpace(v))
		unquoted := unquoteTOMLValue(val)

		switch section {
		case "":
			switch key {
			case "cpus":
				if n, err := strconv.Atoi(unquoted); err == nil && n > 0 {
					out.CPUs = n
				}
			case "memory_mib":
				if mib, err := strconv.ParseUint(unquoted, 10, 64); err == nil && mib > 0 {
					if mib%1024 == 0 {
						out.Memory = fmt.Sprintf("%dG", mib/1024)
					} else {
						out.Memory = fmt.Sprintf("%dM", mib)
					}
				}
			case "graphics":
				if unquoted != "" {
					out.Graphics = unquoted
				}
			case "disk":
				if unquoted != "" {
					if host.IsWindowsRawDevicePath(unquoted) || filepath.IsAbs(unquoted) {
						out.DiskPath = unquoted
					} else {
						out.DiskPath = filepath.Join(vmDir, unquoted)
					}
				}
			}
		case "display":
			switch key {
			case "resolution":
				out.Resolution = unquoted
			case "count", "displays":
				if n, err := strconv.Atoi(unquoted); err == nil && n > 0 {
					out.Displays = n
				}
			case "borderless":
				out.Borderless = strings.EqualFold(unquoted, "true")
			}
		case "network":
			if key == "ssh_port" {
				if n, err := strconv.Atoi(unquoted); err == nil && n > 0 {
					out.SSHPort = n
				}
			}
		case "q35":
			switch key {
			case "disk_controller":
				out.DiskController = unquoted
			case "installer":
				out.HasInstaller = unquoted != ""
			case "recovery":
				out.RecoveryMode = strings.EqualFold(unquoted, "true")
			}
		}
	}
	return out
}

func stripTOMLInlineComment(v string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '#' && !inSingle && !inDouble {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func unquoteTOMLValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	return v
}

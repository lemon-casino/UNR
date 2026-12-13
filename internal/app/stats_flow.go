package app

import (
	"context"
	"runtime"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
)

// VMStats provides lightweight real-time resource telemetry for the VM detail header.
type VMStats struct {
	Name                 string  `json:"name"`
	Running              bool    `json:"running"`
	WindowFullscreen     bool    `json:"window_fullscreen,omitempty"`
	PID                  int     `json:"pid,omitempty"`
	CPUPercent           float64 `json:"cpu_percent"`
	MemoryRSSBytes       uint64  `json:"memory_rss_bytes"`
	MemoryPrivateBytes   uint64  `json:"memory_private_bytes"`
	DiskActualBytes      uint64  `json:"disk_actual_bytes"`
	DiskVirtualBytes     uint64  `json:"disk_virtual_bytes"`
	DiskFormat           string  `json:"disk_format,omitempty"`
	DiskExtendedL2       bool    `json:"disk_extended_l2,omitempty"`
	DiskSnapshotCount    uint32  `json:"disk_snapshot_count,omitempty"`
	DiskBackingDepth     int     `json:"disk_backing_depth,omitempty"`
	DiskBackingBroken    bool    `json:"disk_backing_broken,omitempty"`
	DiskBackingDepthWarn bool    `json:"disk_backing_depth_warn,omitempty"`
	UptimeSeconds        int64   `json:"uptime_seconds"`

	GuestToolsConnected    bool   `json:"guest_tools_connected"`
	GuestToolsMountMode    string `json:"guest_tools_mount_mode,omitempty"`
	GuestToolsAgentVersion int    `json:"guest_tools_agent_version,omitempty"`
	GuestToolsSleepGuard   bool   `json:"guest_tools_sleep_guard"`
}

func resolveVMDiskPath(d reims.VMDetail) string {
	return d.DiskPath()
}

// GetVMStats samples QEMU CPU/memory usage (when running), disk actual vs
// virtual capacity, and live Guest Tools status.
func (a *App) GetVMStats(name string) (VMStats, error) {
	stats := VMStats{Name: name}
	ctx := context.Background()
	c, clientErr := a.client()
	vms, _ := a.polledVMs(ctx)
	var pid int
	var vmDir string
	isNonMac := false
	for _, vm := range vms {
		if vm.Name == name {
			stats.Running = isLiveVMState(vm.State)
			vmDir = vm.Dir
			if vm.PID != nil {
				pid = *vm.PID
			}
			if vm.DriverID != "" && vm.DriverID != "builtin.driver.reims-macos" {
				isNonMac = true
			}
			break
		}
	}
	if !isNonMac {
		if _, _, ok := a.resolveNonMacOSDriver(ctx, name); ok {
			isNonMac = true
		}
	}
	if clientErr != nil && !isNonMac {
		return stats, clientErr
	}
	stats.PID = pid

	var diskPath string
	if isNonMac {
		if det, err := a.GetVMDetail(name); err == nil {
			diskPath = resolveVMDiskPath(det)
		}
		_ = vmDir
	} else if c != nil {
		diskPath = a.vmDiskPath(ctx, c, name)
	}
	if diskPath != "" {
		if du, err := host.InspectDiskUsage(diskPath); err == nil {
			stats.DiskActualBytes = du.ActualBytes
			stats.DiskVirtualBytes = du.VirtualBytes
			stats.DiskFormat = du.Format
			stats.DiskExtendedL2 = du.ExtendedL2
			stats.DiskSnapshotCount = du.SnapshotCount
			stats.DiskBackingDepth = du.BackingDepth
			stats.DiskBackingBroken = du.BackingBroken
			stats.DiskBackingDepthWarn = du.BackingDepth >= host.BackingChainWarnDepth || du.BackingBroken
		}
	}

	if stats.Running && pid > 0 {
		stats.WindowFullscreen = host.IsProcessWindowFullscreen(uint32(pid))
		if sample, err := host.SampleProcessStats(pid); err == nil {
			a.mu.Lock()
			prev := a.procSamples[name]
			a.procSamples[name] = sample
			a.mu.Unlock()
			stats.CPUPercent = host.ComputeCPUPercent(prev, sample, runtime.NumCPU())
			stats.MemoryRSSBytes = sample.WorkingSet
			stats.MemoryPrivateBytes = sample.PrivateBytes
			if !sample.CreatedAt.IsZero() {
				if sec := int64(time.Since(sample.CreatedAt).Seconds()); sec > 0 {
					stats.UptimeSeconds = sec
				}
			}
		}
	} else {
		a.mu.Lock()
		delete(a.procSamples, name)
		a.mu.Unlock()
	}

	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()
	if srv != nil {
		st := srv.Status(name, 15*time.Second)
		stats.GuestToolsConnected = st.Connected
		stats.GuestToolsMountMode = st.MountMode
		stats.GuestToolsAgentVersion = st.AgentVersion
		stats.GuestToolsSleepGuard = st.SleepActive
	}
	return stats, nil
}

// ToggleBorderless switches borderless fullscreen startup via `reims-ctl set --borderless`.
func (a *App) ToggleBorderless(name string, enabled bool) error {
	v := enabled
	return a.ApplyVMSettings(reims.SetOpts{
		Name:       name,
		Borderless: &v,
	})
}

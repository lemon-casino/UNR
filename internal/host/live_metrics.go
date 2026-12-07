package host

import "time"

// HostCPUSample captures cumulative system CPU times for computing utilization deltas.
type HostCPUSample struct {
	Idle      uint64
	Kernel    uint64
	User      uint64
	SampledAt time.Time
}

// HostMemoryLive holds point-in-time host RAM and Windows commit charge figures.
type HostMemoryLive struct {
	TotalRAMGB    float64
	AvailRAMGB    float64
	MemoryLoadPct int
	CommitAvailGB float64
	CommitLimitGB float64
}

// DiskSpaceLive holds point-in-time total and free space (GiB) on a volume.
type DiskSpaceLive struct {
	TotalGB float64
	FreeGB  float64
	UsedPct float64
}

// ComputeHostCPUPercent returns overall host CPU utilization (0..100) between
// two GetSystemTimes snapshots. On Windows, Kernel includes Idle time.
func ComputeHostCPUPercent(prev, cur HostCPUSample) float64 {
	if prev.SampledAt.IsZero() || cur.SampledAt.IsZero() {
		return 0
	}
	if cur.Kernel < prev.Kernel || cur.User < prev.User || cur.Idle < prev.Idle {
		return 0
	}
	dIdle := cur.Idle - prev.Idle
	dKernel := cur.Kernel - prev.Kernel
	dUser := cur.User - prev.User
	dTotal := dKernel + dUser
	if dTotal == 0 || dIdle >= dTotal {
		return 0
	}
	pct := float64(dTotal-dIdle) * 100.0 / float64(dTotal)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

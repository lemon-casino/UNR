package host

import (
	"math"
	"testing"
	"time"
)

func TestComputeHostCPUPercent(t *testing.T) {
	t0 := time.Now()
	prev := HostCPUSample{Idle: 1000, Kernel: 1500, User: 500, SampledAt: t0}
	// Delta: idle=+750, kernel=+1000 (includes idle), user=+1000 => total=2000, busy=1250 => 62.5%
	cur := HostCPUSample{Idle: 1750, Kernel: 2500, User: 1500, SampledAt: t0.Add(time.Second)}
	got := ComputeHostCPUPercent(prev, cur)
	if math.Abs(got-62.5) > 0.01 {
		t.Fatalf("ComputeHostCPUPercent = %.2f, want 62.5", got)
	}
	if z := ComputeHostCPUPercent(HostCPUSample{}, cur); z != 0 {
		t.Fatalf("zero prev sample should return 0, got %.2f", z)
	}
	// Idle == total => 0%
	idleCur := HostCPUSample{Idle: 2000, Kernel: 2500, User: 500, SampledAt: t0.Add(time.Second)}
	if z := ComputeHostCPUPercent(prev, idleCur); z != 0 {
		t.Fatalf("all-idle sample should return 0, got %.2f", z)
	}
}

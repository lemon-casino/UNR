package host

import (
	"reflect"
	"strings"
	"testing"
)

func TestDiagnoseGPULog(t *testing.T) {
	lost := "reims-vgpu: the rt platform's device on AMD Radeon (TM) Graphics (1002:15e7) was lost at vkQueueSubmit2 (ERROR_DEVICE_LOST)"
	if code, detail := DiagnoseGPULog(lost); code != "gpu_device_lost" || detail == "" {
		t.Fatalf("DiagnoseGPULog(lost) = (%q, %q), want gpu_device_lost", code, detail)
	}
	floor := "reims-vgpu: no physical device meets the floor (VK_ERROR_INCOMPATIBLE_DRIVER)"
	if code, detail := DiagnoseGPULog(floor); code != "gpu_vulkan_floor" || detail == "" {
		t.Fatalf("DiagnoseGPULog(floor) = (%q, %q), want gpu_vulkan_floor", code, detail)
	}
	if code, _ := DiagnoseGPULog("normal boot log line"); code != "" {
		t.Fatalf("expected empty code for normal log, got %q", code)
	}
}

func TestAnalyzeDiagnosticsFindings(t *testing.T) {
	rep := Report{WHPX: WHPXMissing, TotalRAMGB: 16, AvailRAMGB: 5.9, FreeDiskGB: 29.9}
	got := AnalyzeDiagnostics(rep,
		"no physical device meets the floor\nERROR_DEVICE_LOST token=0123456789abcdef",
		"rt-device-lost-in-flight",
		[]string{"VK_ERROR_INCOMPATIBLE_DRIVER"})
	want := []DiagnosticFinding{
		{Code: "gpu_device_lost", Severity: "error", Detail: "ERROR_DEVICE_LOST token=[redacted]"},
		{Code: "gpu_vulkan_floor", Severity: "error", Detail: "no physical device meets the floor"},
		{Code: "whpx_unavailable", Severity: "error", Detail: "missing"},
		{Code: "low_memory", Severity: "warn"},
		{Code: "low_disk", Severity: "warn"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("findings = %+v, want %+v", got, want)
	}
	if code, _ := DiagnoseGPULog("no physical device\nERROR_DEVICE_LOST"); code != "gpu_device_lost" {
		t.Fatalf("DiagnoseGPULog returned %q when both failures occurred", code)
	}
}

func TestAnalyzeDiagnosticsEmptyAndThresholds(t *testing.T) {
	precision := "[QEMU] reims-vgpu: 1002:15e7: metal2vulkan-runtime made it with a precision note (metal2vulkan-degrade-sample): no physical device below the floor"
	for _, rep := range []Report{
		{},
		{WHPX: WHPXReady, TotalRAMGB: 16, AvailRAMGB: 6, FreeDiskGB: 30},
		{TotalRAMGB: 16},
		{AvailRAMGB: 1},
	} {
		if got := AnalyzeDiagnostics(rep, precision, precision, []string{precision}); got == nil || len(got) != 0 {
			t.Errorf("expected a non-nil empty list, got %+v", got)
		}
	}
	if code, _ := DiagnoseGPULog(precision); code != "" {
		t.Fatalf("precision note diagnosed as %q", code)
	}
	if got := AnalyzeDiagnostics(Report{}, "", "rt-device-lost-in-flight", []string{"VK_ERROR_INCOMPATIBLE_DRIVER"}); len(got) != 2 {
		t.Fatalf("expected failures from serial and app logs, got %+v", got)
	}
}

func TestRedactLogLineCoversUUIDAndROM(t *testing.T) {
	line := "uuid=11112222-3333-4444-5555-666677778888 system_uuid=AAAA1111-BBBB-CCCC-DDDD-EEEE22223333 rom=AABBCCDDEEFF"
	got := RedactLogLine(line)
	for _, secret := range []string{
		"11112222-3333-4444-5555-666677778888",
		"AAAA1111-BBBB-CCCC-DDDD-EEEE22223333",
		"AABBCCDDEEFF",
	} {
		if strings.Contains(got, secret) {
			t.Fatalf("RedactLogLine leaked %q in %q", secret, got)
		}
	}
}

package app

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
)

func TestWriteDiagnosticsZipRedactsSensitiveData(t *testing.T) {
	reportsDir := filepath.Join(t.TempDir(), "reports")
	res, err := writeDiagnosticsZip(reportsDir, "macos-tahoe", time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), diagnosticsBundle{
		HostReport: host.Report{
			OS:                "windows",
			Arch:              "amd64",
			LogicalCPUs:       16,
			PhysicalCores:     8,
			TotalRAMGB:        32,
			AvailRAMGB:        16,
			FreeDiskGB:        100,
			DataRoot:          `D:\Users\Alice\LemonData`,
			DataRootDriveType: "fixed",
			WHPX:              host.WHPXReady,
			GPUs: []host.GPUInfo{
				{Name: "NVIDIA GeForce RTX 4070", VulkanICD: `C:\Windows\System32\nv-vk64.json`, VulkanVersion: "1.3.280"},
			},
		},
		VMDetail: &reims.VMDetail{
			Name:           "macos-tahoe",
			State:          "running",
			Directory:      `D:\Users\Alice\LemonData\vms\macos-tahoe`,
			NetworkSummary: "user, mac 52:54:00:ab:cd:ef, ssh on 127.0.0.1:2222",
			ExtraArgs:      "-device isa-applesmc,osk=ourhardworkbythesewordsguardedpleasedontsteal",
		},
		SerialLog: "OpenCore presents iMac20,1, serial C02FAKE123456 rom=AABBCCDDEEFF\n",
		QEMULog:   "Authorization: Bearer 0123456789abcdef0123456789abcdef\nERROR_DEVICE_LOST at D:\\Users\\Alice\\LemonData\\vms\\macos-tahoe\\disk.qcow2\n",
		AppLogs: []string{
			`12:00:00 [macos-tahoe] REIMS_TOKEN="abcdef0123456789abcdef0123456789"`,
			`12:00:01 [other-vm] unrelated secret line should be filtered`,
			`12:00:02 [host] system_uuid=11112222-3333-4444-5555-666677778888`,
		},
	})
	if err != nil {
		t.Fatalf("writeDiagnosticsZip: %v", err)
	}
	if !strings.HasPrefix(res.FileName, "lemon-unr-diag-macos-tahoe-") || !strings.HasSuffix(res.FileName, ".zip") {
		t.Fatalf("unexpected filename %q", res.FileName)
	}
	if res.SizeBytes <= 0 {
		t.Fatalf("expected positive zip size, got %d", res.SizeBytes)
	}
	if len(res.Findings) != 1 || res.Findings[0].Code != "gpu_device_lost" {
		t.Fatalf("expected gpu_device_lost finding, got %+v", res.Findings)
	}
	if strings.Contains(res.Findings[0].Detail, "Alice") {
		t.Fatalf("finding detail leaked path: %q", res.Findings[0].Detail)
	}
	if !strings.Contains(res.SummaryText, "Lemon-UNR diagnostics") {
		t.Fatalf("summary missing brand header: %q", res.SummaryText)
	}

	zr, err := zip.OpenReader(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var all strings.Builder
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		all.WriteString(f.Name + ":\n" + string(b) + "\n")
	}
	text := all.String()
	for _, secret := range []string{
		"52:54:00:ab:cd:ef",
		"C02FAKE123456",
		"AABBCCDDEEFF",
		"11112222-3333-4444-5555-666677778888",
		"ourhardworkbythesewordsguardedpleasedontsteal",
		"0123456789abcdef0123456789abcdef",
		"abcdef0123456789abcdef0123456789",
		"nv-vk64.json",
		"unrelated secret line should be filtered",
	} {
		if strings.Contains(text, secret) {
			t.Fatalf("diagnostics zip leaked %q\n%s", secret, text)
		}
	}
	if !strings.Contains(text, "[redacted]") {
		t.Fatalf("expected [redacted] markers in zip output")
	}
}

func TestResolveDiagnosticsZipPathRejectsOutsideAndNonZip(t *testing.T) {
	dataRoot := t.TempDir()
	reportsDir := filepath.Join(dataRoot, "reports")
	if err := os.MkdirAll(reportsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	valid := filepath.Join(reportsDir, "lemon-unr-diag-host.zip")
	if err := os.WriteFile(valid, []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dataRoot, "outside.zip")
	if err := os.WriteFile(outside, []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	nonZip := filepath.Join(reportsDir, "notes.txt")
	if err := os.WriteFile(nonZip, []byte("txt"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := resolveDiagnosticsZipPath(dataRoot, valid); err != nil || got == "" {
		t.Fatalf("valid zip rejected: %q, %v", got, err)
	}
	if _, err := resolveDiagnosticsZipPath(dataRoot, outside); err == nil {
		t.Fatal("expected outside zip to be rejected")
	}
	if _, err := resolveDiagnosticsZipPath(dataRoot, nonZip); err == nil {
		t.Fatal("expected non-zip file to be rejected")
	}
	if _, err := resolveDiagnosticsZipPath("", valid); err == nil {
		t.Fatal("expected empty dataRoot to be rejected")
	}
}

func TestReadBoundedLogFileTruncatesLargeLog(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "qemu.log")
	line := strings.Repeat("a", 1023) + "\n"
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	// Write 17 MiB (> 16 MiB threshold).
	for range 17 * 1024 {
		if _, err := f.WriteString(line); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, truncated, ok := readBoundedLogFile(p)
	if !ok || !truncated {
		t.Fatalf("readBoundedLogFile: ok=%v truncated=%v, want true/true", ok, truncated)
	}
	if !strings.Contains(got, "[log truncated: middle omitted]") {
		t.Fatalf("expected truncation marker in bounded log")
	}
}

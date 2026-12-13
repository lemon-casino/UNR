package reims

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
)

const (
	fileRepository = "C:/Windows/System32/DriverStore/FileRepository/"
	intelOldICD    = fileRepository + "iigd_dch.inf_amd64_010a7b33a54cb65d/igvk64.json"
	intelNewICD    = fileRepository + "iigd_dch.inf_amd64_413e993a06fd9302/igvk64.json"
	nvidiaNewICD   = fileRepository + "nv_dispig.inf_amd64_b45678ef/Vulkan/nv-vk64.json"
)

func TestResolveStaleDriverStoreICD(t *testing.T) {
	intel := host.GPUInfo{Kind: host.GPUIntegrated, VulkanICD: intelNewICD, VulkanVersion: "1.4.0", Compat: host.GPUCompatSupported}
	nvidia := host.GPUInfo{Kind: host.GPUDiscrete, VulkanICD: nvidiaNewICD, VulkanVersion: "1.4.0", Compat: host.GPUCompatSupported}
	amd := host.GPUInfo{Kind: host.GPUDiscrete, VulkanICD: fileRepository + "u0406575.inf_amd64_9abc5678/amd-vulkan64.json", VulkanVersion: "1.3.0", Compat: host.GPUCompatWarn}
	mixed := intel
	mixed.VulkanICD = "c:/WINDOWS\\System32/DRIVERSTORE\\FileRepository/IIGD_DCH.INF_AMD64_413E993A06FD9302\\IGVK64.JSON"
	secondIntel := intel
	secondIntel.VulkanICD = fileRepository + "iigd_dch.inf_amd64_1234567890abcdef/igvk64.json"
	unprobed := intel
	unprobed.VulkanVersion = ""
	unprobed.Compat = host.GPUCompatUnknown
	warnUnprobed := amd
	warnUnprobed.VulkanVersion = ""
	unsupported := intel
	unsupported.Compat = host.GPUCompatUnsupported
	virtual := intel
	virtual.Kind = host.GPUVirtual
	differentINF := intel
	differentINF.VulkanICD = fileRepository + "iigd_other.inf_amd64_413e993a06fd9302/igvk64.json"

	for _, tc := range []struct {
		name      string
		oldPath   string
		gpus      []host.GPUInfo
		wantPath  string
		ambiguous bool
	}{
		{name: "Intel Arc B390", oldPath: intelOldICD, gpus: []host.GPUInfo{intel}, wantPath: intelNewICD},
		{name: "NVIDIA nested manifest", oldPath: fileRepository + "nv_dispig.inf_amd64_a12345cd/Vulkan/nv-vk64.json", gpus: []host.GPUInfo{nvidia}, wantPath: nvidiaNewICD},
		{name: "AMD warning grade", oldPath: fileRepository + "u0406575.inf_amd64_1234abcd/amd-vulkan64.json", gpus: []host.GPUInfo{amd}, wantPath: amd.VulkanICD},
		{name: "mixed case and separators", oldPath: strings.ReplaceAll(intelOldICD, "/", "\\"), gpus: []host.GPUInfo{mixed}, wantPath: mixed.VulkanICD},
		{name: "Intel and NVIDIA", oldPath: intelOldICD, gpus: []host.GPUInfo{nvidia, intel}, wantPath: intelNewICD},
		{name: "different vendor", oldPath: intelOldICD, gpus: []host.GPUInfo{nvidia}},
		{name: "same vendor multiple adapters", oldPath: intelOldICD, gpus: []host.GPUInfo{intel, secondIntel}, ambiguous: true},
		{name: "shared manifest", oldPath: intelOldICD, gpus: []host.GPUInfo{intel, intel}, ambiguous: true},
		{name: "unprobed also counts towards ambiguity", oldPath: intelOldICD, gpus: []host.GPUInfo{intel, unprobed}, ambiguous: true},
		{name: "only match unprobed", oldPath: intelOldICD, gpus: []host.GPUInfo{unprobed}},
		{name: "PCI-based warning without a probe", oldPath: fileRepository + "u0406575.inf_amd64_1234abcd/amd-vulkan64.json", gpus: []host.GPUInfo{warnUnprobed}},
		{name: "only match unsupported", oldPath: intelOldICD, gpus: []host.GPUInfo{unsupported}},
		{name: "ignore virtual adapter", oldPath: intelOldICD, gpus: []host.GPUInfo{virtual, intel}, wantPath: intelNewICD},
		{name: "different INF package", oldPath: intelOldICD, gpus: []host.GPUInfo{differentINF}},
		{name: "different repository", oldPath: "D" + intelOldICD[1:], gpus: []host.GPUInfo{intel}},
		{name: "different relative path", oldPath: fileRepository + "iigd_dch.inf_amd64_010a7b33a54cb65d/Vulkan/igvk64.json", gpus: []host.GPUInfo{intel}},
		{name: "invalid package hash", oldPath: fileRepository + "iigd_dch.inf_amd64_0123456g/igvk64.json", gpus: []host.GPUInfo{intel}},
		{name: "short package hash", oldPath: fileRepository + "iigd_dch.inf_amd64_0123456/igvk64.json", gpus: []host.GPUInfo{intel}},
		{name: "custom path", oldPath: "C:/custom/igvk64.json", gpus: []host.GPUInfo{intel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ambiguous := ResolveStaleDriverStoreICD(tc.oldPath, tc.gpus)
			if got != tc.wantPath || ambiguous != tc.ambiguous {
				t.Fatalf("ResolveStaleDriverStoreICD() = (%q, %v), want (%q, %v)", got, ambiguous, tc.wantPath, tc.ambiguous)
			}
		})
	}
}

func TestStartWithCompatStaleGPUICD(t *testing.T) {
	const name = "macOS test"
	const newPath = "C:/Windows/System32/DriverStore/FileRepository/iigd_dch.inf_amd64_413e993a06fd9302/ICD manifests/igvk64.json"
	const oldPath = "C:/Windows/System32/DriverStore/FileRepository/iigd_dch.inf_amd64_010a7b33a54cb65d/ICD manifests/igvk64.json"
	const customPath = "C:/custom/igvk64.JSON"
	intel := host.GPUInfo{Kind: host.GPUIntegrated, VulkanICD: newPath, VulkanVersion: "1.4.0", Compat: host.GPUCompatSupported}
	show := "show\t" + name
	start := "start\t" + name
	set := "set\t" + name + "\t--gpu\t" + newPath
	setAuto := "set\t" + name + "\t--gpu\tauto"
	rebound := "显卡 Vulkan ICD 路径已从 " + oldPath + " 更新为 " + newPath
	autoFallback := "Vulkan 清单不可用（" + oldPath + "），已将显卡选择改为自动"
	autoFallbackCustom := "Switched GPU selection to Automatic because the Vulkan manifest is unavailable (" + customPath + ")"
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		gpu       string
		graphics  string
		state     string
		statErr   error
		gpus      []host.GPUInfo
		fail      string
		twice     bool
		useStderr bool
		wantCalls []string
		wantStats []string
		wantProbe int
		wantNote  string
		wantStale bool
	}{
		{name: "existing file", gpu: oldPath, wantCalls: []string{show, start}, wantStats: []string{oldPath}},
		{name: "auto", gpu: "automatic: the only GPU", wantCalls: []string{show, start}},
		{name: "GPU name", gpu: "Intel Arc B390", wantCalls: []string{show, start}},
		{name: "SVGA", gpu: oldPath, graphics: "VMware SVGA", wantCalls: []string{show, start}},
		{name: "running", gpu: oldPath, state: "running, pid 1234", wantCalls: []string{show, start}},
		{name: "show failure", gpu: oldPath, fail: "show", wantCalls: []string{show, start}},
		{name: "stat permission denied", gpu: oldPath, statErr: os.ErrPermission, wantCalls: []string{show, start}, wantStats: []string{oldPath}},
		{name: "rebind once across two starts", gpu: oldPath, statErr: os.ErrNotExist, gpus: []host.GPUInfo{intel}, twice: true, wantCalls: []string{show, set, start, show, start}, wantStats: []string{oldPath, newPath}, wantProbe: 1, wantNote: rebound},
		{name: "rebind note falls back to stderr", gpu: oldPath, statErr: os.ErrNotExist, gpus: []host.GPUInfo{intel}, useStderr: true, wantCalls: []string{show, set, start}, wantStats: []string{oldPath}, wantProbe: 1, wantNote: rebound},
		{name: "ambiguous falls back to auto", gpu: oldPath, statErr: os.ErrNotExist, gpus: []host.GPUInfo{intel, intel}, wantCalls: []string{show, setAuto, start}, wantStats: []string{oldPath}, wantProbe: 1, wantNote: autoFallback},
		{name: "no match falls back to auto", gpu: oldPath, statErr: os.ErrNotExist, wantCalls: []string{show, setAuto, start}, wantStats: []string{oldPath}, wantProbe: 1, wantNote: autoFallback},
		{name: "missing custom JSON falls back to auto", gpu: customPath, statErr: os.ErrNotExist, gpus: []host.GPUInfo{intel}, useStderr: true, wantCalls: []string{show, setAuto, start}, wantStats: []string{customPath}, wantProbe: 0, wantNote: autoFallbackCustom},
		{name: "set failure", gpu: oldPath, statErr: os.ErrNotExist, gpus: []host.GPUInfo{intel}, fail: "set", wantCalls: []string{show, set}, wantStats: []string{oldPath}, wantProbe: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gpuFile := filepath.Join(dir, "gpu")
			if err := os.WriteFile(gpuFile, []byte(tc.gpu), 0o644); err != nil {
				t.Fatal(err)
			}
			locale := i18n.ZhCN
			if tc.gpu == customPath {
				locale = i18n.EnUS
			}
			var statPaths, notes []string
			probes := 0
			client := Client{
				Binary: binary,
				Env: append(os.Environ(),
					"REIMS_TEST_CTL_DIR="+dir,
					"REIMS_TEST_CTL_GRAPHICS="+cmp.Or(tc.graphics, "reims-vgpu"),
					"REIMS_TEST_CTL_STATE="+cmp.Or(tc.state, "stopped"),
					"REIMS_TEST_CTL_FAIL="+tc.fail,
				),
				Locale: locale,
				statFile: func(path string) (os.FileInfo, error) {
					statPaths = append(statPaths, path)
					if path == newPath {
						return nil, nil
					}
					if tc.statErr == nil {
						return nil, nil
					}
					return nil, &os.PathError{Op: "stat", Path: path, Err: tc.statErr}
				},
				probeGPUs: func() []host.GPUInfo {
					probes++
					return tc.gpus
				},
			}
			var stderr bytes.Buffer
			onNote := func(msg string) { notes = append(notes, msg) }
			if tc.useStderr {
				onNote = nil
			}

			err := client.StartWithCompat(t.Context(), name, nil, &stderr, onNote)
			switch {
			case tc.wantStale:
				if err == nil || err.Error() != tc.wantNote {
					t.Fatalf("start error = %v, want %q", err, tc.wantNote)
				}
			case tc.fail == "set":
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 || !strings.Contains(err.Error(), "reims-ctl set "+name+" --gpu") {
					t.Fatalf("start error = %v, want wrapped set exit status 7", err)
				}
			case err != nil:
				t.Fatal(err)
			}
			if tc.twice {
				if err := client.StartWithCompat(t.Context(), name, nil, &stderr, onNote); err != nil {
					t.Fatal(err)
				}
			}
			calls, err := os.ReadFile(filepath.Join(dir, "commands"))
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Join(tc.wantCalls, "\n") + "\n"; string(calls) != want {
				t.Errorf("reims-ctl commands = %q, want %q", calls, want)
			}
			if probes != tc.wantProbe || !slices.Equal(statPaths, tc.wantStats) {
				t.Errorf("probes = %d, stat paths = %q, want %d and %q", probes, statPaths, tc.wantProbe, tc.wantStats)
			}
			wantGPU := tc.gpu
			if slices.Contains(tc.wantCalls, set) && tc.fail != "set" {
				wantGPU = newPath
			} else if slices.Contains(tc.wantCalls, setAuto) && tc.fail != "set" {
				wantGPU = "auto"
			}
			gpu, err := os.ReadFile(gpuFile)
			if err != nil || string(gpu) != wantGPU {
				t.Errorf("saved GPU = %q, err = %v, want %q", gpu, err, wantGPU)
			}
			var wantNotes []string
			wantStderr := ""
			if tc.useStderr {
				wantStderr = tc.wantNote + "\n"
			} else if tc.wantNote != "" {
				wantNotes = []string{tc.wantNote}
			}
			if !slices.Equal(notes, wantNotes) || stderr.String() != wantStderr {
				t.Errorf("notes = %q, stderr = %q, want %q and %q", notes, stderr.String(), wantNotes, wantStderr)
			}
		})
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("REIMS_TEST_CTL_DIR") != "" {
		// Client.run invokes the test binary with the original ctl arguments.
		os.Args = append([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--"}, os.Args[1:]...)
	}
	os.Exit(m.Run())
}

func captureTestClient(t *testing.T, helpMode string) (Client, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Subtests reuse the running executable with different help output.
	captureProbeMu.Lock()
	previous := captureProbeCache
	captureProbeCache = map[captureProbeKey]bool{}
	captureProbeMu.Unlock()
	t.Cleanup(func() {
		captureProbeMu.Lock()
		captureProbeCache = previous
		captureProbeMu.Unlock()
	})
	dir := t.TempDir()
	return Client{Binary: exe, Env: append(os.Environ(),
		"REIMS_TEST_CTL_DIR="+dir, "REIMS_TEST_CTL_CAPTURE_HELP="+helpMode)}, dir
}

func TestReimsCTLAllowsSetCapture(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing.exe")} {
		if !ReimsCTLAllowsSetCapture(path, nil) {
			t.Errorf("probe disabled capture for unreadable path %q", path)
		}
	}
	for _, tc := range []struct {
		mode string
		want bool
	}{
		{mode: "stdout", want: true},
		{mode: "stderr", want: true},
		{mode: "absent", want: false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c, dir := captureTestClient(t, tc.mode)
			if got := ReimsCTLAllowsSetCapture(c.Binary, c.Env); got != tc.want {
				t.Fatalf("probe = %t, want %t", got, tc.want)
			}
			if got := c.AllowsSetCapture(); got != tc.want {
				t.Fatalf("cached probe = %t, want %t", got, tc.want)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "commands"))
			if err != nil || string(calls) != "set\t--help\n" {
				t.Fatalf("cached probe calls = %q, err = %v", calls, err)
			}
		})
	}
	t.Run("error", func(t *testing.T) {
		c, dir := captureTestClient(t, "error")
		if !c.AllowsSetCapture() {
			t.Fatal("unsuccessful probe disabled the legacy option")
		}
		if ReimsCTLAllowsSetCapture(c.Binary, append(c.Env, "REIMS_TEST_CTL_CAPTURE_HELP=absent")) {
			t.Fatal("successful retry did not detect removal")
		}
		if c.AllowsSetCapture() {
			t.Fatal("successful retry was not cached")
		}
		calls, err := os.ReadFile(filepath.Join(dir, "commands"))
		if err != nil || string(calls) != "set\t--help\nset\t--help\n" {
			t.Fatalf("probe calls = %q, err = %v, want one failed call and one successful call", calls, err)
		}
	})
}

func TestReimsCTLAllowsSetCaptureConcurrent(t *testing.T) {
	c, dir := captureTestClient(t, "slow-stdout")
	const callers = 16
	start := make(chan struct{})
	results := make(chan bool, callers)
	var ready sync.WaitGroup
	ready.Add(callers)
	for range callers {
		go func() {
			ready.Done()
			<-start
			results <- c.AllowsSetCapture()
		}()
	}
	ready.Wait()
	close(start)
	for range callers {
		if !<-results {
			t.Error("concurrent probe did not report support")
		}
	}
	if !ReimsCTLAllowsSetCapture(c.Binary, append(c.Env, "REIMS_TEST_CTL_CAPTURE_HELP=absent")) {
		t.Error("concurrent probe result was not cached")
	}
	calls, err := os.ReadFile(filepath.Join(dir, "commands"))
	if err != nil || string(calls) != "set\t--help\n" {
		t.Fatalf("probe calls = %q, err = %v, want one help call", calls, err)
	}
}

func TestSetSkipsUnsupportedCapture(t *testing.T) {
	c, dir := captureTestClient(t, "absent")
	off := false
	if err := c.Set(t.Context(), SetOpts{Name: "test", Capture: &off}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(t.Context(), SetOpts{Name: "test", Capture: &off, CPUs: 4}, nil, nil); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "commands"))
	if err != nil || string(calls) != "set\t--help\nset\ttest\t--cpus\t4\n" {
		t.Fatalf("commands = %q, err = %v", calls, err)
	}
	if err := c.Set(t.Context(), SetOpts{Capture: &off}, nil, nil); err == nil {
		t.Fatal("capture-only set with missing name accepted")
	}
}

func TestPostCreateKeepsCaptureOffWhenHelpFails(t *testing.T) {
	c, dir := captureTestClient(t, "error")
	off := false
	opts := CreateOpts{Name: "test", DiskController: "ahci", Capture: &off}
	postSet, ok := PostCreateSetOptsWithCapture(opts, c.AllowsSetCapture())
	if !ok || postSet.Capture == nil || *postSet.Capture {
		t.Fatalf("post-create options = %+v, ok = %t, want capture disabled", postSet, ok)
	}
	if err := c.Set(t.Context(), postSet, nil, nil); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "commands"))
	if err != nil || string(calls) != "set\t--help\nset\t--help\nset\ttest\t--capture\tfalse\n" {
		t.Fatalf("commands = %q, err = %v, want the legacy set after failed probes", calls, err)
	}
}

func TestShowCaptureSupported(t *testing.T) {
	for _, mode := range []string{"stdout", "absent", "error"} {
		t.Run(mode, func(t *testing.T) {
			c, _ := captureTestClient(t, mode)
			detail, err := c.Show(t.Context(), "test")
			if err != nil {
				t.Fatal(err)
			}
			if want := mode != "absent"; detail.CaptureSupported != want {
				t.Fatalf("capture_supported = %t, want %t", detail.CaptureSupported, want)
			}
		})
	}
}

func TestHelperProcess(t *testing.T) {
	dir := os.Getenv("REIMS_TEST_CTL_DIR")
	if dir == "" {
		return
	}
	args := os.Args[3:]
	if len(args) < 2 {
		t.Fatalf("expected ctl command and VM name, got %q", args)
	}
	helpMode := os.Getenv("REIMS_TEST_CTL_CAPTURE_HELP")
	isSetHelp := slices.Equal(args, []string{"set", "--help"})
	if isSetHelp && helpMode == "" {
		return
	}
	log, err := os.OpenFile(filepath.Join(dir, "commands"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := fmt.Fprintln(log, strings.Join(args, "\t"))
	if closeErr := log.Close(); writeErr != nil || closeErr != nil {
		t.Fatalf("record ctl call: write %v, close %v", writeErr, closeErr)
	}
	if args[0] == os.Getenv("REIMS_TEST_CTL_FAIL") {
		os.Exit(7)
	}
	if helpMode != "" {
		switch {
		case isSetHelp:
			switch helpMode {
			case "slow-stdout":
				time.Sleep(200 * time.Millisecond)
				fallthrough
			case "stdout":
				fmt.Println("  --capture <BOOL>")
			case "stderr":
				fmt.Fprintln(os.Stderr, "  --capture=<BOOL>")
			case "absent":
				fmt.Println("  --capture-mode <MODE>\n  --other--capture <BOOL>")
			case "error":
				fmt.Println("  --capture <BOOL>")
				os.Exit(2)
			default:
				t.Fatalf("unexpected capture help mode %q", helpMode)
			}
		case slices.Equal(args, []string{"show", "test"}):
			fmt.Println("test\n  state  stopped")
		case slices.Equal(args, []string{"set", "test", "--cpus", "4"}):
		case helpMode == "error" && slices.Equal(args, []string{"set", "test", "--capture", "false"}):
		default:
			t.Fatalf("unexpected capture test command %q", args)
		}
		return
	}
	gpuFile := filepath.Join(dir, "gpu")
	switch args[0] {
	case "show":
		gpu, err := os.ReadFile(gpuFile)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("%s\n  state  %s\n  graphics  %s\n  gpu  %s\n", args[1], os.Getenv("REIMS_TEST_CTL_STATE"), os.Getenv("REIMS_TEST_CTL_GRAPHICS"), gpu)
	case "set":
		if len(args) != 4 || args[2] != "--gpu" {
			t.Fatalf("expected set <name> --gpu <path>, got %q", args)
		}
		if err := os.WriteFile(gpuFile, []byte(args[3]), 0o644); err != nil {
			t.Fatal(err)
		}
	case "start":
		if badGPU := os.Getenv("REIMS_TEST_CTL_START_FAIL_GPU"); badGPU != "" {
			gpu, err := os.ReadFile(gpuFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(gpu) == badGPU {
				fmt.Fprintln(os.Stderr, os.Getenv("REIMS_TEST_CTL_START_FAIL_LINE"))
				os.Exit(1)
			}
		}
	default:
		t.Fatalf("unexpected ctl command %q", args)
	}
}

func TestBuildDeleteArgs(t *testing.T) {
	got := BuildDeleteArgs("macos-tahoe", false)
	want := []string{"delete", "--yes", "macos-tahoe"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildDeleteArgs(keepFiles=false) = %v, want %v", got, want)
	}
	gotKeep := BuildDeleteArgs("macos-tahoe", true)
	wantKeep := []string{"delete", "--yes", "macos-tahoe", "--keep-files"}
	if !reflect.DeepEqual(gotKeep, wantKeep) {
		t.Fatalf("BuildDeleteArgs(keepFiles=true) = %v, want %v", gotKeep, wantKeep)
	}
}

func TestRedactLogLine(t *testing.T) {
	got := RedactLogLine("mac 52:54:00:12:34:56 serial C02ABCDEFGH")
	if got != "mac [redacted] serial [redacted]" {
		t.Fatalf("RedactLogLine = %q", got)
	}
}

func TestCleanAbortedCreateDir(t *testing.T) {
	dataDir := t.TempDir()
	vmDir := filepath.Join(dataDir, "reims-ctl", "vms", "macos-tahoe")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, creatingMarker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "disk.qcow2"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Refuses if VM is registered.
	removed, err := CleanAbortedCreateDir(dataDir, CreateOpts{Name: "macos-tahoe"}, []VMListItem{{Name: "macos-tahoe"}})
	if err != nil || removed != "" {
		t.Fatalf("expected skip for registered VM, got removed=%q err=%v", removed, err)
	}

	// Refuses if vm.toml exists.
	tomlPath := filepath.Join(vmDir, "vm.toml")
	if err := os.WriteFile(tomlPath, []byte("cpus = 8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed, err = CleanAbortedCreateDir(dataDir, CreateOpts{Name: "macos-tahoe"}, nil)
	if err != nil || removed != "" {
		t.Fatalf("expected skip when vm.toml exists, got removed=%q err=%v", removed, err)
	}
	_ = os.Remove(tomlPath)

	// Cleans when unregistered, .reims-ctl-creating exists, and vm.toml is absent.
	removed, err = CleanAbortedCreateDir(dataDir, CreateOpts{Name: "macos-tahoe"}, nil)
	if err != nil || removed != vmDir {
		t.Fatalf("expected removal of %q, got removed=%q err=%v", vmDir, removed, err)
	}
	if _, err := os.Stat(vmDir); !os.IsNotExist(err) {
		t.Fatalf("expected %q to be deleted, stat err=%v", vmDir, err)
	}

	// Refuses arbitrary non-empty directory without marker.
	customDir := filepath.Join(t.TempDir(), "user-folder")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed, err = CleanAbortedCreateDir(dataDir, CreateOpts{Name: "other", Dir: customDir}, nil)
	if err != nil || removed != "" {
		t.Fatalf("expected skip without marker, got removed=%q err=%v", removed, err)
	}
}

func TestWHPXNestedVirtCompat(t *testing.T) {
	sampleErr := "2026-11-28T13:04:47Z qemu: -accel whpx: WHPX: Failed to enable nested virtualization, hr=80370302\n"
	if !IsWHPXNestedVirtError(sampleErr) {
		t.Fatalf("expected IsWHPXNestedVirtError to match")
	}
	if IsWHPXNestedVirtError("some unrelated error") {
		t.Fatalf("unexpected match on unrelated error")
	}

	if got := MergeKernelIrqchipOffArgs(""); got != "-machine kernel-irqchip=off" {
		t.Fatalf("MergeKernelIrqchipOffArgs(empty) = %q", got)
	}
	existing := "-no-reboot -qmp tcp:127.0.0.1:45555,server=on,wait=off"
	want := existing + " -machine kernel-irqchip=off"
	if got := MergeKernelIrqchipOffArgs(existing); got != want {
		t.Fatalf("MergeKernelIrqchipOffArgs = %q, want %q", got, want)
	}
	// Idempotent when already set.
	if got := MergeKernelIrqchipOffArgs(want); got != want {
		t.Fatalf("expected idempotent merge, got %q", got)
	}
	if !HasKernelIrqchipArg("-accel whpx,kernel-irqchip=on") {
		t.Fatalf("expected HasKernelIrqchipArg to detect accel form")
	}
}

func TestIsWHPXNoAcceleratorError(t *testing.T) {
	sample := "2026-11-29T18:01:40.594876Z qemu-system-x86_64.exe: -accel whpx: WHPX: No accelerator found, hr=00000000\n" +
		"2026-11-29T18:01:40.596903Z qemu-system-x86_64.exe: -accel whpx: failed to initialize whpx: No space left on device\n"
	if !IsWHPXNoAcceleratorError(sample) {
		t.Fatalf("expected IsWHPXNoAcceleratorError to match WHPX ENOSPC output")
	}
	if !IsWHPXNoAcceleratorError("qemu: -accel whpx: failed to initialize whpx: No space left on device") {
		t.Fatalf("expected IsWHPXNoAcceleratorError to match ENOSPC line alone")
	}
	if IsWHPXNoAcceleratorError("write disk.qcow2: No space left on device") {
		t.Fatalf("must not misclassify genuine disk-full error as WHPX error")
	}
}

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

func TestMergeAndStripOfflineHelperArgs(t *testing.T) {
	base := `-no-reboot -qmp tcp:127.0.0.1:45555,server=on,wait=off -machine kernel-irqchip=off`
	merged := MergeOfflineHelperArgs(base, `D:\Data\lemon-unr\cache\reims-helper.img`)
	if !strings.Contains(merged, "id=reimshelp,if=none,format=raw,readonly=on,file=D:/Data/lemon-unr/cache/reims-helper.img") {
		t.Fatalf("unexpected merged helper args: %q", merged)
	}
	merged2 := MergeOfflineHelperArgs(merged, `D:\My Data\helper,v2.img`)
	if strings.Count(merged2, "id=reimshelp,") != 1 || !strings.Contains(merged2, "helper,,v2.img") {
		t.Fatalf("expected idempotent replace with comma escape: %q", merged2)
	}
	stripped := StripOfflineHelperArgs(merged2)
	if stripped != base {
		t.Fatalf("StripOfflineHelperArgs = %q, want %q", stripped, base)
	}
}

func TestBuildUpdateOpenCoreArgs(t *testing.T) {
	gotOn := strings.Join(BuildUpdateOpenCoreArgs("macos-tahoe", true), " ")
	if gotOn != "update-opencore macos-tahoe --boot-selection=true" {
		t.Fatalf("BuildUpdateOpenCoreArgs(true) = %q", gotOn)
	}
	gotOff := strings.Join(BuildUpdateOpenCoreArgs("macos-tahoe", false), " ")
	if gotOff != "update-opencore macos-tahoe --boot-selection=false" {
		t.Fatalf("BuildUpdateOpenCoreArgs(false) = %q", gotOff)
	}
}

func TestCreateDefaultNVMeAndPreview(t *testing.T) {
	opts := CreateOpts{Name: "macos-tahoe", MacOS: "tahoe", CPUs: 8, Memory: "16G"}
	if got := EffectiveCreateDiskController(opts); got != "nvme" {
		t.Fatalf("EffectiveCreateDiskController default = %q, want nvme", got)
	}
	if EffectiveCreateCapture(opts) {
		t.Fatalf("EffectiveCreateCapture default = true, want false")
	}
	cmd, err := PreviewCreateCommand(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "&& reims-ctl set macos-tahoe --disk-controller nvme --capture false") {
		t.Fatalf("PreviewCreateCommand missing nvme + capture=false set step: %q", cmd)
	}
	opts.DiskController = "ahci"
	on := true
	opts.Capture = &on
	cmdAhciCaptureOn, err := PreviewCreateCommand(opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cmdAhciCaptureOn, "&& reims-ctl set") {
		t.Fatalf("PreviewCreateCommand should omit set step for ahci + capture=true: %q", cmdAhciCaptureOn)
	}
}

func TestMergeAndStripGuestToolsArgs(t *testing.T) {
	base := `-drive id=reimshelp,if=none,format=raw,readonly=on,file=D:/help.img -device usb-storage,id=reimshelp-dev,drive=reimshelp,bus=xhci.0`
	merged := MergeGuestToolsArgs(base, `D:\Data\lemon-unr\cache\m0-tools.img`)
	if !HasGuestToolsArgs(merged) || !strings.Contains(merged, "id=reimshelp,") {
		t.Fatalf("expected both reimshelp and reimstools coexisting: %q", merged)
	}
	stripped := StripGuestToolsArgs(merged)
	if stripped != base || HasGuestToolsArgs(stripped) {
		t.Fatalf("StripGuestToolsArgs = %q, want %q", stripped, base)
	}
}

func TestDiskImportAndCoWArgs(t *testing.T) {
	if !NeedsDiskConversion(`D:\vms\mac.vmdk`) || !NeedsDiskConversion(`D:\vms\mac.RAW`) {
		t.Fatalf("expected .vmdk and .raw to need conversion")
	}
	if NeedsDiskConversion(`D:\vms\disk.qcow2`) || NeedsDiskConversion(`D:\vms\disk.img`) {
		t.Fatalf("did not expect .qcow2/.img to need conversion")
	}
	wantOpts := DefaultQCOW2CreateOptions().OptionString()
	conv := strings.Join(BuildConvertToQCOW2Args("in.vmdk", "out.qcow2"), " ")
	if conv != "convert -O qcow2 -o "+wantOpts+" in.vmdk out.qcow2" {
		t.Fatalf("BuildConvertToQCOW2Args = %q", conv)
	}
	cow := strings.Join(BuildCoWOverlayArgs("golden.qcow2", "cow-dev.qcow2"), " ")
	if cow != "create -f qcow2 -b golden.qcow2 -F qcow2 -o "+wantOpts+" cow-dev.qcow2" {
		t.Fatalf("BuildCoWOverlayArgs = %q", cow)
	}
	cmp := strings.Join(BuildCompactDiskArgs("disk.qcow2", "disk.compact.tmp"), " ")
	if cmp != "convert -p -f qcow2 -O qcow2 -o "+wantOpts+" disk.qcow2 disk.compact.tmp" {
		t.Fatalf("BuildCompactDiskArgs = %q", cmp)
	}
}

func TestStartWithCompatStaleDriverStoreManifestStillOnDisk(t *testing.T) {
	const name = "macOS test"
	const oldPath = "C:/Windows/System32/DriverStore/FileRepository/iigd_dch.inf_amd64_010a7b33a54cb65d/igvk64.json"
	const newPath = "C:/Windows/System32/DriverStore/FileRepository/iigd_dch.inf_amd64_413e993a06fd9302/igvk64.json"
	const fatalLine = "reims-vgpu: fatal: rt-refused-vulkan: vkCreateInstance failed: Unable to find a Vulkan driver"
	intel := host.GPUInfo{Kind: host.GPUIntegrated, VulkanICD: newPath, VulkanVersion: "1.4.0", Compat: host.GPUCompatSupported}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rebinds lingering DriverStore manifest after vkCreateInstance driver-not-found", func(t *testing.T) {
		dir := t.TempDir()
		gpuFile := filepath.Join(dir, "gpu")
		if err := os.WriteFile(gpuFile, []byte(oldPath), 0o644); err != nil {
			t.Fatal(err)
		}
		var notes []string
		client := Client{
			Binary: binary,
			Env: append(os.Environ(),
				"REIMS_TEST_CTL_DIR="+dir,
				"REIMS_TEST_CTL_GRAPHICS=reims-vgpu",
				"REIMS_TEST_CTL_STATE=stopped",
				"REIMS_TEST_CTL_START_FAIL_GPU="+oldPath,
				"REIMS_TEST_CTL_START_FAIL_LINE="+fatalLine,
			),
			Locale:   i18n.EnUS,
			statFile: func(string) (os.FileInfo, error) { return nil, nil },
			probeGPUs: func() []host.GPUInfo {
				return []host.GPUInfo{intel}
			},
		}
		if err := client.StartWithCompat(t.Context(), name, nil, nil, func(msg string) { notes = append(notes, msg) }); err != nil {
			t.Fatalf("StartWithCompat() error = %v, want nil after rebind retry", err)
		}
		gotGPU, err := os.ReadFile(gpuFile)
		if err != nil || string(gotGPU) != newPath {
			t.Fatalf("saved GPU = %q, err = %v, want %q", gotGPU, err, newPath)
		}
		if len(notes) != 1 || !strings.Contains(notes[0], newPath) {
			t.Fatalf("notes = %q, want rebind note mentioning %q", notes, newPath)
		}
	})

	t.Run("keeps explicit GPU selection when icdDriverNotFound has no unique successor", func(t *testing.T) {
		dir := t.TempDir()
		gpuFile := filepath.Join(dir, "gpu")
		if err := os.WriteFile(gpuFile, []byte(oldPath), 0o644); err != nil {
			t.Fatal(err)
		}
		client := Client{
			Binary: binary,
			Env: append(os.Environ(),
				"REIMS_TEST_CTL_DIR="+dir,
				"REIMS_TEST_CTL_GRAPHICS=reims-vgpu",
				"REIMS_TEST_CTL_STATE=stopped",
				"REIMS_TEST_CTL_START_FAIL_GPU="+oldPath,
				"REIMS_TEST_CTL_START_FAIL_LINE="+fatalLine,
			),
			Locale:    i18n.EnUS,
			statFile:  func(string) (os.FileInfo, error) { return nil, nil },
			probeGPUs: func() []host.GPUInfo { return []host.GPUInfo{intel, intel} },
		}
		if err := client.StartWithCompat(t.Context(), name, nil, nil, nil); err == nil {
			t.Fatal("StartWithCompat() succeeded unexpectedly without a unique DriverStore successor")
		}
		gotGPU, err := os.ReadFile(gpuFile)
		if err != nil || string(gotGPU) != oldPath {
			t.Fatalf("saved GPU = %q, err = %v, want unchanged %q", gotGPU, err, oldPath)
		}
	})
}

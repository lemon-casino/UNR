package app

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
)

func startMockADBServer(t *testing.T, handler func(net.Conn)) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				handler(conn)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestProbeADBPortReadyAuthAndDisabled(t *testing.T) {
	t.Run("CNXN reply reports ready with device banner", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			var hdr [24]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			dataLen := binary.LittleEndian.Uint32(hdr[12:16])
			if dataLen > 0 && dataLen < 1024 {
				_, _ = io.CopyN(io.Discard, c, int64(dataLen))
			}
			reply := buildADBPacket(adbCmdCNXN, adbVersion, adbMaxData, []byte("device::ro.product.name=bliss_x86_64;\x00"))
			_, _ = c.Write(reply)
		})
		res := ProbeADBPort(port)
		if res.Status != "ready" {
			t.Fatalf("Status = %q, want ready (res=%+v)", res.Status, res)
		}
		if res.Banner != "device::ro.product.name=bliss_x86_64;" {
			t.Fatalf("Banner = %q", res.Banner)
		}
	})

	t.Run("AUTH reply reports auth_required", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			var hdr [24]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			dataLen := binary.LittleEndian.Uint32(hdr[12:16])
			if dataLen > 0 && dataLen < 1024 {
				_, _ = io.CopyN(io.Discard, c, int64(dataLen))
			}
			reply := buildADBPacket(adbCmdAUTH, 1, 0, []byte("token-bytes"))
			_, _ = c.Write(reply)
		})
		res := ProbeADBPort(port)
		if res.Status != "auth_required" {
			t.Fatalf("Status = %q, want auth_required (res=%+v)", res.Status, res)
		}
	})

	t.Run("immediate EOF reports guest_adb_disabled", func(t *testing.T) {
		port := startMockADBServer(t, func(c net.Conn) {
			// Accept and close immediately without writing an ADB header (matches QEMU SLIRP when guest port 5555 is closed).
		})
		res := ProbeADBPort(port)
		if res.Status != "guest_adb_disabled" {
			t.Fatalf("Status = %q, want guest_adb_disabled (res=%+v)", res.Status, res)
		}
	})

	t.Run("closed port reports port_closed", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		res := ProbeADBPort(port)
		if res.Status != "port_closed" {
			t.Fatalf("Status = %q, want port_closed (res=%+v)", res.Status, res)
		}
	})
}

func TestSuggestFreeADBPortOddConvention(t *testing.T) {
	used := map[int]bool{5555: true, 5557: true}
	got := suggestFreeADBPort(used, 5555, false)
	if got != 5559 {
		t.Fatalf("suggestFreeADBPort = %d, want 5559", got)
	}
}

func TestParseWMDisplayOutputAndValidateDensity(t *testing.T) {
	raw := "Physical size: 1920x1200\r\nPhysical density: 160\r\nOverride density: 240\r\n"
	info := parseWMDisplayOutput(raw)
	if info.PhysicalSize != "1920x1200" || info.PhysicalDensity != 160 || info.OverrideDensity != 240 || info.EffectiveDPI != 240 {
		t.Fatalf("parseWMDisplayOutput(override) = %+v", info)
	}

	rawBase := "Physical size: 2560x1440\nPhysical density: 160\n"
	base := parseWMDisplayOutput(rawBase)
	if base.PhysicalSize != "2560x1440" || base.OverrideDensity != 0 || base.EffectiveDPI != 160 {
		t.Fatalf("parseWMDisplayOutput(base) = %+v", base)
	}

	if err := validateADBDensity(0); err != nil {
		t.Fatalf("validateADBDensity(0) unexpected err: %v", err)
	}
	if err := validateADBDensity(240); err != nil {
		t.Fatalf("validateADBDensity(240) unexpected err: %v", err)
	}
	for _, bad := range []int{-1, 80, 119, 641, 1000} {
		if err := validateADBDensity(bad); err == nil {
			t.Fatalf("validateADBDensity(%d) should fail", bad)
		}
	}
}

func TestParseADBToolsOutput(t *testing.T) {
	raw := strings.Join([]string{
		"__SIZE__",
		"Physical size: 1920x1080",
		"__DENSITY__",
		"Physical density: 160",
		"Override density: 240",
		"__PROXY__",
		"10.0.2.2:19870",
		"__ACCEL__",
		"0",
		"__ROT__",
		"1",
		"__TZ__",
		"Asia/Shanghai",
	}, "\r\n")

	disp, orient, proxy, tz := parseADBToolsOutput(raw)
	if disp.PhysicalSize != "1920x1080" || disp.EffectiveDPI != 240 {
		t.Fatalf("display = %+v", disp)
	}
	if orient != "portrait" {
		t.Fatalf("orientation = %q, want portrait", orient)
	}
	if proxy != "10.0.2.2:19870" {
		t.Fatalf("proxy = %q, want 10.0.2.2:19870", proxy)
	}
	if tz != "Asia/Shanghai" {
		t.Fatalf("tz = %q, want Asia/Shanghai", tz)
	}

	rawCleared := strings.Join([]string{
		"__SIZE__",
		"Physical size: 1280x720",
		"__DENSITY__",
		"Physical density: 160",
		"__PROXY__",
		":0",
		"__ACCEL__",
		"1",
		"__ROT__",
		"0",
		"__TZ__",
		"UTC",
	}, "\n")
	_, orient2, proxy2, tz2 := parseADBToolsOutput(rawCleared)
	if orient2 != "auto" || proxy2 != "" || tz2 != "UTC" {
		t.Fatalf("cleared parse = orient:%q proxy:%q tz:%q", orient2, proxy2, tz2)
	}
}

func TestOrientationRotationMapping(t *testing.T) {
	// Natural landscape display (1920x1080)
	if got := orientationFromSettings("1920x1080", 1, 1); got != "auto" {
		t.Fatalf("accel=1 -> %q, want auto", got)
	}
	if got := orientationFromSettings("1920x1080", 0, 0); got != "landscape" {
		t.Fatalf("landscape rot=0 -> %q", got)
	}
	if got := orientationFromSettings("1920x1080", 0, 1); got != "portrait" {
		t.Fatalf("landscape rot=1 -> %q", got)
	}
	a, r, err := rotationForOrientation("1920x1080", "portrait")
	if err != nil || a != 0 || r != 1 {
		t.Fatalf("rotationForOrientation(landscape, portrait) = (%d,%d,%v)", a, r, err)
	}

	// Natural portrait display (720x1280)
	if got := orientationFromSettings("720x1280", 0, 0); got != "portrait" {
		t.Fatalf("portrait rot=0 -> %q", got)
	}
	if got := orientationFromSettings("720x1280", 0, 1); got != "landscape" {
		t.Fatalf("portrait rot=1 -> %q", got)
	}
	a, r, err = rotationForOrientation("720x1280", "landscape")
	if err != nil || a != 0 || r != 1 {
		t.Fatalf("rotationForOrientation(portrait, landscape) = (%d,%d,%v)", a, r, err)
	}
	if _, _, err := rotationForOrientation("1920x1080", "sideways"); err == nil {
		t.Fatalf("expected error for invalid orientation")
	}
}

func TestADBHelpersSecurityAndFormatting(t *testing.T) {
	if got := formatAndroidProxyHostPort(19870); got != "10.0.2.2:19870" {
		t.Fatalf("formatAndroidProxyHostPort = %q", got)
	}
	if got := formatAndroidProxyHostPort(0); got != "" {
		t.Fatalf("formatAndroidProxyHostPort(0) = %q", got)
	}
	if got := normalizeAndroidProxySetting("null\r\n"); got != "" {
		t.Fatalf("normalize null = %q", got)
	}
	if got := shellQuoteSingle("a'b$(rm -rf /)"); got != `'a'\''b$(rm -rf /)'` {
		t.Fatalf("shellQuoteSingle = %q", got)
	}
	if err := validateRemoteFileName("demo video (1).mp4"); err != nil {
		t.Fatalf("valid filename rejected: %v", err)
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a\nb"} {
		if err := validateRemoteFileName(bad); err == nil {
			t.Fatalf("validateRemoteFileName(%q) should fail", bad)
		}
	}
	if !hasADBInstallFailure("Performing Streamed Install\nadb: failed to install app.apk: Failure [INSTALL_FAILED_NO_MATCHING_ABIS: Failed to extract native libraries]") {
		t.Fatalf("expected failure detection")
	}
	if got := parseADBInstallError("Performing Streamed Install\nFailure [INSTALL_FAILED_VERSION_DOWNGRADE]\n"); got != "Failure [INSTALL_FAILED_VERSION_DOWNGRADE]" {
		t.Fatalf("parseADBInstallError = %q", got)
	}
	if !shouldRetryInstallWithoutGrant("Unknown option: -g", errors.New("exit status 1")) {
		t.Fatalf("expected retry without -g")
	}
	if shouldRetryInstallWithoutGrant("Failure [INSTALL_FAILED_NO_MATCHING_ABIS]", errors.New("exit status 1")) {
		t.Fatalf("should not retry ABI failure")
	}
	if got := countADBListEntries("photo.jpg\r\nvideo.mp4\r\n\r\n"); got != 2 {
		t.Fatalf("countADBListEntries = %d, want 2", got)
	}
	if got := countADBListEntries("ls: /sdcard/Download/LemonShare: No such file or directory\n"); got != 0 {
		t.Fatalf("countADBListEntries(err) = %d, want 0", got)
	}
}

func TestADBCandidatePathsWindowsDedup(t *testing.T) {
	env := map[string]string{
		"ANDROID_HOME":     `C:\Users\Dev\AppData\Local\Android\Sdk`,
		"ANDROID_SDK_ROOT": `c:\users\dev\appdata\local\android\sdk`,
		"LOCALAPPDATA":     `C:\Users\Dev\AppData\Local`,
		"USERPROFILE":      `C:\Users\Dev`,
	}
	got := adbCandidatePaths(func(k string) string { return env[k] }, "windows")
	if len(got) == 0 {
		t.Fatalf("expected candidate paths")
	}
	seen := map[string]bool{}
	foundD := false
	for _, p := range got {
		low := strings.ToLower(p)
		if seen[low] {
			t.Fatalf("duplicate path %q in %v", p, got)
		}
		seen[low] = true
		if low == `d:\platform-tools\adb.exe` {
			foundD = true
		}
	}
	if !foundD {
		t.Fatalf("expected D:\\platform-tools\\adb.exe in %v", got)
	}
}

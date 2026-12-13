package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

const (
	defaultADBPort  = 5555
	adbCmdCNXN      = 0x4e584e43 // "CNXN"
	adbCmdAUTH      = 0x48545541 // "AUTH"
	adbVersion      = 0x01000000
	adbMaxData      = 0x00001000
	androidShareDir = "/sdcard/Download/LemonShare"
)

const adbToolsProbeShell = "printf '__SIZE__\\n'; wm size 2>/dev/null; " +
	"printf '__DENSITY__\\n'; wm density 2>/dev/null; " +
	"printf '__PROXY__\\n'; settings get global http_proxy 2>/dev/null; " +
	"printf '__ACCEL__\\n'; settings get system accelerometer_rotation 2>/dev/null; " +
	"printf '__ROT__\\n'; settings get system user_rotation 2>/dev/null; " +
	"printf '__TZ__\\n'; getprop persist.sys.timezone 2>/dev/null"

// ADBProbeResult reports live reachability of an Android VM's forwarded ADB port.
// Status is one of:
//   - "off": network or ADB port forwarding is disabled
//   - "stopped": VM is not running
//   - "port_closed": 127.0.0.1:<port> refused/timed out (forwarding not active, e.g. restart needed)
//   - "guest_adb_disabled": host listener accepted TCP, then closed without an ADB CNXN/AUTH reply (Android still booting or adbd TCP 5555 off)
//   - "auth_required": guest adbd replied with AUTH (USB/network debugging authorization dialog required on first adb connect)
//   - "ready": guest adbd replied with CNXN
type ADBProbeResult struct {
	Status       string `json:"status"`
	Port         int    `json:"port"`
	Banner       string `json:"banner,omitempty"`
	ADBAvailable bool   `json:"adb_available"`
	Error        string `json:"error,omitempty"`
}

// ADBToolsStatus reports live Android Guest Tools (ADB) state collected in a
// single ADB shell round-trip plus host-side proxy relay and timezone state.
type ADBToolsStatus struct {
	ADBAvailable      bool           `json:"adb_available"`
	ADBBinary         string         `json:"adb_binary,omitempty"`
	Endpoint          string         `json:"endpoint,omitempty"`
	Display           ADBDisplayInfo `json:"display"`
	Orientation       string         `json:"orientation"`
	GuestProxy        string         `json:"guest_proxy,omitempty"`
	ProxyShareEnabled bool           `json:"proxy_share_enabled"`
	ProxyRelayActive  bool           `json:"proxy_relay_active"`
	ProxyRelayPort    int            `json:"proxy_relay_port,omitempty"`
	ProxyTarget       string         `json:"proxy_target,omitempty"`
	ProxySynced       bool           `json:"proxy_synced"`
	GuestTimezone     string         `json:"guest_timezone,omitempty"`
	HostTimezone      string         `json:"host_timezone,omitempty"`
	TimezoneSynced    bool           `json:"timezone_synced"`
	ShareDir          string         `json:"share_dir"`
}

// ADBActionResult reports the outcome of a one-shot Android Guest Tools action
// (APK installation, host-to-guest file push, or guest-to-host file pull).
type ADBActionResult struct {
	OK      bool   `json:"ok"`
	Target  string `json:"target,omitempty"`
	Count   int    `json:"count,omitempty"`
	Message string `json:"message,omitempty"`
}

func winJoin(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
		p = strings.TrimRight(p, `\`)
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, `\`)
}

func adbCandidatePaths(getenv func(string) string, goos string) []string {
	var raw []string
	if goos == "windows" {
		if v := strings.TrimSpace(getenv("ANDROID_HOME")); v != "" {
			raw = append(raw, winJoin(v, "platform-tools", "adb.exe"))
		}
		if v := strings.TrimSpace(getenv("ANDROID_SDK_ROOT")); v != "" {
			raw = append(raw, winJoin(v, "platform-tools", "adb.exe"))
		}
		if v := strings.TrimSpace(getenv("LOCALAPPDATA")); v != "" {
			raw = append(raw,
				winJoin(v, "Android", "Sdk", "platform-tools", "adb.exe"),
				winJoin(v, "Microsoft", "WinGet", "Links", "adb.exe"),
			)
		}
		if v := strings.TrimSpace(getenv("USERPROFILE")); v != "" {
			raw = append(raw,
				winJoin(v, "AppData", "Local", "Android", "Sdk", "platform-tools", "adb.exe"),
				winJoin(v, "platform-tools", "adb.exe"),
				winJoin(v, "scoop", "shims", "adb.exe"),
			)
		}
		if v := strings.TrimSpace(getenv("ProgramData")); v != "" {
			raw = append(raw, winJoin(v, "chocolatey", "bin", "adb.exe"))
		}
		if v := strings.TrimSpace(getenv("ProgramFiles")); v != "" {
			raw = append(raw, winJoin(v, "Android", "platform-tools", "adb.exe"))
		}
		raw = append(raw,
			`C:\platform-tools\adb.exe`,
			`D:\platform-tools\adb.exe`,
			`E:\platform-tools\adb.exe`,
		)
	} else {
		if v := strings.TrimSpace(getenv("ANDROID_HOME")); v != "" {
			raw = append(raw, filepath.Join(v, "platform-tools", "adb"))
		}
		if v := strings.TrimSpace(getenv("ANDROID_SDK_ROOT")); v != "" {
			raw = append(raw, filepath.Join(v, "platform-tools", "adb"))
		}
		if v := strings.TrimSpace(getenv("HOME")); v != "" {
			raw = append(raw,
				filepath.Join(v, "Android", "Sdk", "platform-tools", "adb"),
				filepath.Join(v, "Library", "Android", "sdk", "platform-tools", "adb"),
			)
		}
	}

	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		clean := p
		key := clean
		if goos == "windows" {
			clean = winJoin(p)
			key = strings.ToLower(clean)
		} else {
			clean = filepath.Clean(p)
			key = clean
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}

func isHostADBInstalled() bool {
	_, err := resolveHostADBBinary()
	return err == nil
}

// SuggestADBPort returns the next unused TCP port >= 5555 (following Android's
// odd-port convention: 5555, 5557, 5559, ...) that does not collide with any
// other VM's SSH/ADB/port-forward rules, local Lemon-UNR services, or active
// host TCP listeners.
func (a *App) SuggestADBPort(excludeVM string) int {
	ctx := a.baseCtx()
	_, usedTCP := a.collectOtherVMPorts(ctx, excludeVM)
	for p := range a.reservedServicePorts() {
		usedTCP[p] = true
	}
	return suggestFreeADBPort(usedTCP, defaultADBPort, true)
}

func suggestFreeADBPort(used map[int]bool, start int, checkHost bool) int {
	if start < 1024 || start > 65535 {
		start = defaultADBPort
	}
	isFree := func(p int) bool {
		if used[p] {
			return false
		}
		if !checkHost {
			return true
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			return false
		}
		_ = ln.Close()
		return true
	}
	for p := start; p <= 65535; p += 2 {
		if isFree(p) {
			return p
		}
	}
	for p := start + 1; p <= 65535; p += 2 {
		if isFree(p) {
			return p
		}
	}
	return start
}

// ProbeVMADB performs a fast live reachability check against an Android VM's
// forwarded ADB port on 127.0.0.1 using a native ADB CNXN handshake (no external
// adb binary required).
func (a *App) ProbeVMADB(name string) (ADBProbeResult, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return ADBProbeResult{}, err
	}
	adbInstalled := isHostADBInstalled()
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return ADBProbeResult{Status: "off", Port: d.ADBPort, ADBAvailable: adbInstalled}, nil
	}
	if d.State != "running" {
		return ADBProbeResult{Status: "stopped", Port: d.ADBPort, ADBAvailable: adbInstalled}, nil
	}
	res := ProbeADBPort(d.ADBPort)
	res.ADBAvailable = adbInstalled
	return res, nil
}

// ProbeADBPort dials 127.0.0.1:<port>, sends an ADB CNXN probe packet, and
// classifies the guest adbd response into ready / auth_required / guest_adb_disabled / port_closed.
func ProbeADBPort(port int) ADBProbeResult {
	adbInstalled := isHostADBInstalled()
	if port <= 0 || port > 65535 {
		return ADBProbeResult{Status: "off", Port: port, ADBAvailable: adbInstalled}
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, 1200*time.Millisecond)
	if err != nil {
		return ADBProbeResult{Status: "port_closed", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	payload := []byte("host::lemon-unr\x00")
	pkt := buildADBPacket(adbCmdCNXN, adbVersion, adbMaxData, payload)
	if _, err := conn.Write(pkt); err != nil {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}

	var hdr [24]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: err.Error()}
	}
	cmd := binary.LittleEndian.Uint32(hdr[0:4])
	dataLen := binary.LittleEndian.Uint32(hdr[12:16])
	magic := binary.LittleEndian.Uint32(hdr[20:24])
	if magic != (cmd ^ 0xffffffff) {
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled, Error: "unexpected non-ADB protocol reply"}
	}

	switch cmd {
	case adbCmdCNXN:
		banner := ""
		if dataLen > 0 {
			n := int(dataLen)
			if n > 256 {
				n = 256
			}
			buf := make([]byte, n)
			if readN, _ := io.ReadFull(conn, buf); readN > 0 {
				banner = sanitizeADBBanner(string(buf[:readN]))
			}
		}
		return ADBProbeResult{Status: "ready", Port: port, Banner: banner, ADBAvailable: adbInstalled}
	case adbCmdAUTH:
		return ADBProbeResult{Status: "auth_required", Port: port, ADBAvailable: adbInstalled}
	default:
		return ADBProbeResult{Status: "guest_adb_disabled", Port: port, ADBAvailable: adbInstalled}
	}
}

func buildADBPacket(cmd, arg0, arg1 uint32, payload []byte) []byte {
	var sum uint32
	for _, b := range payload {
		sum += uint32(b)
	}
	buf := make([]byte, 24+len(payload))
	binary.LittleEndian.PutUint32(buf[0:4], cmd)
	binary.LittleEndian.PutUint32(buf[4:8], arg0)
	binary.LittleEndian.PutUint32(buf[8:12], arg1)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(payload)))
	binary.LittleEndian.PutUint32(buf[16:20], sum)
	binary.LittleEndian.PutUint32(buf[20:24], cmd^0xffffffff)
	copy(buf[24:], payload)
	return buf
}

func sanitizeADBBanner(raw string) string {
	s := strings.TrimRight(raw, "\x00\r\n ")
	if len(s) > 120 {
		s = s[:120]
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func validateRemoteFileName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid file name %q", name)
	}
	if strings.ContainsAny(name, "/\\\r\n\x00") {
		return fmt.Errorf("file name %q contains unsupported characters", name)
	}
	return nil
}

// OpenADBTerminal launches Windows Terminal (falling back to PowerShell) and
// runs `adb connect 127.0.0.1:<port>` followed by `adb -s 127.0.0.1:<port> shell`.
// It automatically discovers adb in PATH and standard Android SDK / platform-tools
// folders, prepending that folder to PATH in the launched terminal session.
func (a *App) OpenADBTerminal(name string) error {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return err
	}
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return fmt.Errorf("ADB port forwarding is not enabled for %s", name)
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", d.ADBPort)
	if runtime.GOOS != "windows" {
		var shScript string
		if bin, binErr := resolveHostADBBinary(); binErr == nil {
			binDir := filepath.Dir(bin)
			shScript = fmt.Sprintf(
				"export PATH=%s:\"$PATH\"; printf 'Connecting ADB: %%s\\n' %s; %s connect %s && %s -s %s shell; printf '\\nPress Enter to close...'; read _",
				shellQuoteSingle(binDir),
				shellQuoteSingle(endpoint),
				shellQuoteSingle(bin),
				shellQuoteSingle(endpoint),
				shellQuoteSingle(bin),
				shellQuoteSingle(endpoint),
			)
		} else {
			shScript = fmt.Sprintf(
				"printf 'Android Platform Tools (adb) not found on PATH or standard SDK folders.\\n'; printf 'Install via: sudo apt install adb  (or dnf/pacman android-tools)\\n'; printf 'Then run: adb connect %%s\\n\\nPress Enter to close...' %s; read _",
				shellQuoteSingle(endpoint),
			)
		}
		if err := host.OpenPOSIXTerminalShell(name+" (ADB)", shScript); err != nil {
			return fmt.Errorf("open ADB terminal: %w", err)
		}
		a.emitLog(name, fmt.Sprintf("Opened ADB terminal (adb connect %s)", endpoint))
		return nil
	}
	var script string
	if bin, binErr := resolveHostADBBinary(); binErr == nil {
		binDir := filepath.Dir(bin)
		script = fmt.Sprintf(
			"$ep = %s; $adb = %s; $adbDir = %s; if ($adbDir -and -not (($env:PATH -split ';') -contains $adbDir)) { $env:PATH = $adbDir + ';' + $env:PATH }; Write-Host ('Connecting ADB: ' + $ep); & $adb connect $ep; if ($LASTEXITCODE -eq 0) { & $adb -s $ep shell }",
			psSingleQuote(endpoint),
			psSingleQuote(bin),
			psSingleQuote(binDir),
		)
	} else {
		script = fmt.Sprintf(
			"$ep = %s; Write-Host 'Android Platform Tools (adb) not found on PATH or standard SDK folders.' -ForegroundColor Yellow; Write-Host 'Install via: winget install Google.PlatformTools'; Write-Host ('Then run: adb connect ' + $ep)",
			psSingleQuote(endpoint),
		)
	}
	ps := host.FindWindowsSystemBinary("powershell.exe", filepath.Join("System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	if ps == "" {
		ps = "powershell.exe"
	}
	var cmd *exec.Cmd
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		cmd = exec.Command(wt, "new-tab", "--title", name+" (ADB)", ps, "-NoExit", "-Command", script)
	} else if _, err := exec.LookPath(ps); err == nil {
		cmd = exec.Command(ps, "-NoExit", "-Command", script)
	} else {
		return fmt.Errorf("neither Windows Terminal (wt.exe) nor powershell.exe was found")
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open ADB terminal: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("Opened ADB terminal (adb connect %s)", endpoint))
	return nil
}

// ADBDisplayInfo reports Android's live WindowManager size and DPI density via ADB.
type ADBDisplayInfo struct {
	PhysicalSize    string `json:"physical_size"`
	OverrideSize    string `json:"override_size,omitempty"`
	PhysicalDensity int    `json:"physical_density"`
	OverrideDensity int    `json:"override_density,omitempty"`
	EffectiveDPI    int    `json:"effective_dpi"`
}

func resolveHostADBBinary() (string, error) {
	if p, err := exec.LookPath("adb.exe"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}
	for _, cand := range adbCandidatePaths(os.Getenv, runtime.GOOS) {
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand, nil
		}
	}
	if runtime.GOOS != "windows" {
		return "", errors.New("adb CLI not found on PATH or standard Android SDK folders (install with: sudo apt install adb or android-tools)")
	}
	return "", errors.New("adb CLI not found on PATH or standard Android SDK folders (install with: winget install Google.PlatformTools)")
}

func runHostADB(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	hideADBProcWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func parseWMDisplayOutput(raw string) ADBDisplayInfo {
	var info ADBDisplayInfo
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Physical size:"):
			info.PhysicalSize = strings.TrimSpace(strings.TrimPrefix(line, "Physical size:"))
		case strings.HasPrefix(line, "Override size:"):
			info.OverrideSize = strings.TrimSpace(strings.TrimPrefix(line, "Override size:"))
		case strings.HasPrefix(line, "Physical density:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Physical density:"))); err == nil && v > 0 {
				info.PhysicalDensity = v
			}
		case strings.HasPrefix(line, "Override density:"):
			if v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Override density:"))); err == nil && v > 0 {
				info.OverrideDensity = v
			}
		}
	}
	if info.OverrideDensity > 0 {
		info.EffectiveDPI = info.OverrideDensity
	} else {
		info.EffectiveDPI = info.PhysicalDensity
	}
	return info
}

func parseDisplayDimensions(size string) (int, int, bool) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(size)), "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

func normalizeAndroidProxySetting(raw string) string {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		v := strings.TrimSpace(line)
		if v == "" {
			continue
		}
		lower := strings.ToLower(v)
		if lower == "null" || lower == ":0" || lower == "null:0" || lower == "none" {
			return ""
		}
		return v
	}
	return ""
}

func firstCleanADBLine(raw string) string {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		v := strings.TrimSpace(line)
		if v == "" || strings.EqualFold(v, "null") {
			continue
		}
		return v
	}
	return ""
}

func orientationFromSettings(physicalSize string, accel, userRot int) string {
	if accel != 0 {
		return "auto"
	}
	naturalLandscape := true
	if w, h, ok := parseDisplayDimensions(physicalSize); ok && h > w {
		naturalLandscape = false
	}
	rotated := (userRot % 2) != 0
	if naturalLandscape != rotated {
		return "landscape"
	}
	return "portrait"
}

func rotationForOrientation(physicalSize, mode string) (accel int, userRot int, err error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto":
		return 1, 0, nil
	case "landscape":
		naturalLandscape := true
		if w, h, ok := parseDisplayDimensions(physicalSize); ok && h > w {
			naturalLandscape = false
		}
		if naturalLandscape {
			return 0, 0, nil
		}
		return 0, 1, nil
	case "portrait":
		naturalLandscape := true
		if w, h, ok := parseDisplayDimensions(physicalSize); ok && h > w {
			naturalLandscape = false
		}
		if naturalLandscape {
			return 0, 1, nil
		}
		return 0, 0, nil
	default:
		return 0, 0, fmt.Errorf("invalid orientation %q (want auto, portrait, or landscape)", mode)
	}
}

func parseADBToolsOutput(raw string) (display ADBDisplayInfo, orientation, guestProxy, guestTZ string) {
	sections := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "__SIZE__", "__DENSITY__", "__PROXY__", "__ACCEL__", "__ROT__", "__TZ__":
			cur = trimmed
			continue
		}
		if cur != "" {
			sections[cur] = append(sections[cur], line)
		}
	}
	wmRaw := strings.Join(sections["__SIZE__"], "\n") + "\n" + strings.Join(sections["__DENSITY__"], "\n")
	display = parseWMDisplayOutput(wmRaw)
	guestProxy = normalizeAndroidProxySetting(strings.Join(sections["__PROXY__"], "\n"))
	guestTZ = firstCleanADBLine(strings.Join(sections["__TZ__"], "\n"))

	accel := 1
	if s := firstCleanADBLine(strings.Join(sections["__ACCEL__"], "\n")); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			accel = v
		}
	}
	userRot := 0
	if s := firstCleanADBLine(strings.Join(sections["__ROT__"], "\n")); s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			userRot = v
		}
	}
	sizeForOrient := display.PhysicalSize
	if sizeForOrient == "" {
		sizeForOrient = display.OverrideSize
	}
	orientation = orientationFromSettings(sizeForOrient, accel, userRot)
	return display, orientation, guestProxy, guestTZ
}

func formatAndroidProxyHostPort(relayPort int) string {
	if relayPort <= 0 || relayPort > 65535 {
		return ""
	}
	return fmt.Sprintf("10.0.2.2:%d", relayPort)
}

func hasADBInstallFailure(out string) bool {
	lower := strings.ToLower(out)
	return strings.Contains(lower, "failure [") || strings.Contains(lower, "exception") || strings.Contains(lower, "error:")
}

func parseADBInstallError(out string) string {
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "failure [") || strings.Contains(lower, "exception") || strings.HasPrefix(lower, "adb: failed") {
			return trimmed
		}
	}
	return strings.TrimSpace(out)
}

func shouldRetryInstallWithoutGrant(out string, err error) bool {
	combined := strings.ToLower(out)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(combined, "unknown option") ||
		strings.Contains(combined, "bad option") ||
		strings.Contains(combined, "grant") ||
		strings.Contains(combined, "changeable permission")
}

func countADBListEntries(raw string) int {
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "ls:") {
			continue
		}
		n++
	}
	return n
}

func lastNonEmptyLine(raw string) string {
	var last string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			last = trimmed
		}
	}
	return last
}

func validateADBDensity(dpi int) error {
	if dpi == 0 {
		return nil
	}
	if dpi < 120 || dpi > 640 {
		return fmt.Errorf("DPI must be 0 (reset) or between 120 and 640, got %d", dpi)
	}
	return nil
}

func (a *App) resolveRunningADBEndpoint(name string) (string, string, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return "", "", err
	}
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return "", "", fmt.Errorf("ADB port forwarding is not enabled for %s", name)
	}
	if d.State != "running" {
		return "", "", fmt.Errorf("VM %q is not running", name)
	}
	bin, err := resolveHostADBBinary()
	if err != nil {
		return "", "", err
	}
	return bin, fmt.Sprintf("127.0.0.1:%d", d.ADBPort), nil
}

// GetVMADBToolsStatus reads live Android Guest Tools status (display size/DPI,
// orientation, global http_proxy, guest/host timezone, and share folder path)
// in one ADB shell round-trip.
func (a *App) GetVMADBToolsStatus(name string) (ADBToolsStatus, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	if !d.Network || d.NetworkMode == "bridge" || d.ADBPort <= 0 {
		return ADBToolsStatus{}, fmt.Errorf("ADB port forwarding is not enabled for %s", name)
	}
	if d.State != "running" {
		return ADBToolsStatus{}, fmt.Errorf("VM %q is not running", name)
	}
	bin, err := resolveHostADBBinary()
	if err != nil {
		return ADBToolsStatus{}, err
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", d.ADBPort)
	ctx, cancel := context.WithTimeout(a.baseCtx(), 6*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", adbToolsProbeShell)
	if err != nil {
		if out != "" {
			return ADBToolsStatus{}, fmt.Errorf("adb status query failed: %s", out)
		}
		return ADBToolsStatus{}, fmt.Errorf("adb status query failed: %w", err)
	}

	display, orient, guestProxy, guestTZ := parseADBToolsOutput(out)
	proxyCfg := vmstart.ReadProxyShareConfig(d.Directory)
	proxySt := a.syncAndDescribeProxyShare(d.Name, d.Network, proxyCfg)
	proxyTarget := formatAndroidProxyHostPort(proxySt.RelayPort)
	hostTZ := host.DetectHostTimezone()

	return ADBToolsStatus{
		ADBAvailable:      true,
		ADBBinary:         bin,
		Endpoint:          endpoint,
		Display:           display,
		Orientation:       orient,
		GuestProxy:        guestProxy,
		ProxyShareEnabled: proxySt.Enabled,
		ProxyRelayActive:  proxySt.RelayActive,
		ProxyRelayPort:    proxySt.RelayPort,
		ProxyTarget:       proxyTarget,
		ProxySynced:       proxySt.Enabled && proxySt.RelayActive && proxyTarget != "" && strings.EqualFold(guestProxy, proxyTarget),
		GuestTimezone:     guestTZ,
		HostTimezone:      hostTZ,
		TimezoneSynced:    hostTZ != "" && guestTZ == hostTZ,
		ShareDir:          androidShareDir,
	}, nil
}

// GetVMADBDisplay reads Android's live display resolution and DPI density via `adb shell wm size; wm density`.
func (a *App) GetVMADBDisplay(name string) (ADBDisplayInfo, error) {
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBDisplayInfo{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "wm size; wm density")
	if err != nil {
		if out != "" {
			return ADBDisplayInfo{}, fmt.Errorf("adb display query failed: %s", out)
		}
		return ADBDisplayInfo{}, fmt.Errorf("adb display query failed: %w", err)
	}
	return parseWMDisplayOutput(out), nil
}

// SetVMADBDensity adjusts Android's live UI scaling DPI via `adb shell wm density <dpi|reset>`.
// Passing dpi=0 resets to the physical display density; non-zero values must be within 120..640.
// Android persists the override automatically across reboots and applies it immediately.
func (a *App) SetVMADBDensity(name string, dpi int) (ADBDisplayInfo, error) {
	if err := validateADBDensity(dpi); err != nil {
		return ADBDisplayInfo{}, err
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBDisplayInfo{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 6*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	arg := "reset"
	if dpi > 0 {
		arg = strconv.Itoa(dpi)
	}
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "wm density "+arg+"; wm size; wm density")
	if err != nil {
		if out != "" {
			return ADBDisplayInfo{}, fmt.Errorf("adb set density failed: %s", out)
		}
		return ADBDisplayInfo{}, fmt.Errorf("adb set density failed: %w", err)
	}
	info := parseWMDisplayOutput(out)
	a.emitLog(name, fmt.Sprintf("[adb] display density -> %s (size=%s, effective=%d dpi)", arg, info.PhysicalSize, info.EffectiveDPI))
	return info, nil
}

// SetVMADBOrientation switches Android screen orientation ("auto", "portrait", or "landscape").
func (a *App) SetVMADBOrientation(name, mode string) (ADBToolsStatus, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)

	var physicalSize string
	if mode != "auto" {
		if sizeOut, serr := runHostADB(ctx, bin, "-s", endpoint, "shell", "wm size"); serr == nil {
			disp := parseWMDisplayOutput(sizeOut)
			physicalSize = disp.PhysicalSize
			if physicalSize == "" {
				physicalSize = disp.OverrideSize
			}
		}
	}
	accel, userRot, err := rotationForOrientation(physicalSize, mode)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	var shellCmd string
	if accel == 1 {
		shellCmd = "settings put system accelerometer_rotation 1; wm user-rotation free >/dev/null 2>&1; true"
	} else {
		shellCmd = fmt.Sprintf(
			"settings put system accelerometer_rotation 0; settings put system user_rotation %d; wm user-rotation lock %d >/dev/null 2>&1; true",
			userRot, userRot,
		)
	}
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", shellCmd)
	if err != nil {
		if out != "" {
			return ADBToolsStatus{}, fmt.Errorf("adb set orientation failed: %s", out)
		}
		return ADBToolsStatus{}, fmt.Errorf("adb set orientation failed: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("[adb] screen orientation -> %s", mode))
	return a.GetVMADBToolsStatus(name)
}

// InstallVMAPK installs a local .apk file onto a running Android VM via ADB.
func (a *App) InstallVMAPK(name, apkPath string) (ADBActionResult, error) {
	apkPath = strings.TrimSpace(apkPath)
	if apkPath == "" {
		return ADBActionResult{}, errors.New("APK file path is required")
	}
	fi, err := os.Stat(apkPath)
	if err != nil {
		return ADBActionResult{}, fmt.Errorf("APK file not accessible: %w", err)
	}
	if fi.IsDir() {
		return ADBActionResult{}, errors.New("selected path is a directory, not an APK file")
	}
	if !strings.EqualFold(filepath.Ext(apkPath), ".apk") {
		return ADBActionResult{}, fmt.Errorf("expected an .apk file, got %q", filepath.Base(apkPath))
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBActionResult{}, err
	}
	base := filepath.Base(apkPath)
	a.emitLog(name, fmt.Sprintf("[adb] installing APK: %s", base))

	ctx, cancel := context.WithTimeout(a.baseCtx(), 3*time.Minute)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)

	out, err := runHostADB(ctx, bin, "-s", endpoint, "install", "-r", "-g", apkPath)
	if (err != nil || hasADBInstallFailure(out)) && shouldRetryInstallWithoutGrant(out, err) {
		out, err = runHostADB(ctx, bin, "-s", endpoint, "install", "-r", apkPath)
	}
	if err != nil || hasADBInstallFailure(out) {
		msg := parseADBInstallError(out)
		if msg == "" && err != nil {
			msg = err.Error()
		}
		a.emitLog(name, fmt.Sprintf("[adb] APK install failed (%s): %s", base, msg))
		return ADBActionResult{}, fmt.Errorf("APK install failed: %s", msg)
	}
	a.emitLog(name, fmt.Sprintf("[adb] APK installed: %s", base))
	return ADBActionResult{OK: true, Target: base, Count: 1, Message: out}, nil
}

// PushVMFile pushes a host file into /sdcard/Download/LemonShare on a running
// Android VM and notifies MediaStore so images/videos appear in apps immediately.
func (a *App) PushVMFile(name, hostPath string) (ADBActionResult, error) {
	hostPath = strings.TrimSpace(hostPath)
	if hostPath == "" {
		return ADBActionResult{}, errors.New("host file path is required")
	}
	fi, err := os.Stat(hostPath)
	if err != nil {
		return ADBActionResult{}, fmt.Errorf("file not accessible: %w", err)
	}
	if fi.IsDir() {
		return ADBActionResult{}, errors.New("selected path is a directory; choose a file")
	}
	base := filepath.Base(hostPath)
	if err := validateRemoteFileName(base); err != nil {
		return ADBActionResult{}, err
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBActionResult{}, err
	}

	remotePath := androidShareDir + "/" + base
	ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Minute)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	if out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "mkdir -p "+androidShareDir); err != nil {
		if out != "" {
			return ADBActionResult{}, fmt.Errorf("create Android share folder failed: %s", out)
		}
		return ADBActionResult{}, fmt.Errorf("create Android share folder failed: %w", err)
	}
	out, err := runHostADB(ctx, bin, "-s", endpoint, "push", hostPath, remotePath)
	if err != nil {
		if out != "" {
			return ADBActionResult{}, fmt.Errorf("adb push failed: %s", out)
		}
		return ADBActionResult{}, fmt.Errorf("adb push failed: %w", err)
	}

	scanCtx, scanCancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
	_, _ = runHostADB(scanCtx, bin, "-s", endpoint, "shell",
		"am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE -d "+shellQuoteSingle("file://"+remotePath)+" >/dev/null 2>&1")
	scanCancel()

	a.emitLog(name, fmt.Sprintf("[adb] pushed file %s -> %s", base, remotePath))
	return ADBActionResult{OK: true, Target: remotePath, Count: 1, Message: base}, nil
}

// PullVMFiles pulls all files from /sdcard/Download/LemonShare on a running
// Android VM into a chosen host directory. When the Android folder is empty,
// it returns OK=false, Count=0 with nil error.
func (a *App) PullVMFiles(name, hostDir string) (ADBActionResult, error) {
	hostDir = strings.TrimSpace(hostDir)
	if hostDir == "" {
		return ADBActionResult{}, errors.New("destination folder is required")
	}
	fi, err := os.Stat(hostDir)
	if err != nil {
		return ADBActionResult{}, fmt.Errorf("destination folder not accessible: %w", err)
	}
	if !fi.IsDir() {
		return ADBActionResult{}, errors.New("destination path is not a folder")
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBActionResult{}, err
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Minute)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	listOut, err := runHostADB(ctx, bin, "-s", endpoint, "shell", "mkdir -p "+androidShareDir+" && ls -A "+androidShareDir)
	if err != nil {
		if listOut != "" {
			return ADBActionResult{}, fmt.Errorf("inspect Android share folder failed: %s", listOut)
		}
		return ADBActionResult{}, fmt.Errorf("inspect Android share folder failed: %w", err)
	}
	count := countADBListEntries(listOut)
	if count == 0 {
		return ADBActionResult{OK: false, Target: hostDir, Count: 0, Message: "empty"}, nil
	}

	out, err := runHostADB(ctx, bin, "-s", endpoint, "pull", androidShareDir+"/.", hostDir)
	if err != nil {
		if out != "" {
			return ADBActionResult{}, fmt.Errorf("adb pull failed: %s", out)
		}
		return ADBActionResult{}, fmt.Errorf("adb pull failed: %w", err)
	}
	a.emitLog(name, fmt.Sprintf("[adb] pulled %d item(s) from %s -> %s", count, androidShareDir, hostDir))
	return ADBActionResult{OK: true, Target: hostDir, Count: count, Message: out}, nil
}

// SyncVMADBTimezone syncs the Windows host IANA timezone into a running Android VM.
func (a *App) SyncVMADBTimezone(name string) (ADBToolsStatus, error) {
	tz := host.DetectHostTimezone()
	if tz == "" || !host.ValidateIANATimezone(tz) {
		return ADBToolsStatus{}, errors.New("could not detect a valid Windows host IANA timezone")
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
	defer cancel()
	_, _ = runHostADB(ctx, bin, "connect", endpoint)

	q := shellQuoteSingle(tz)
	cmd := fmt.Sprintf(
		"settings put global auto_time_zone 0 >/dev/null 2>&1; "+
			"setprop persist.sys.timezone %s 2>/dev/null || su 0 setprop persist.sys.timezone %s 2>/dev/null; "+
			"am broadcast -a android.intent.action.TIMEZONE_CHANGED --es time-zone %s >/dev/null 2>&1; "+
			"getprop persist.sys.timezone",
		q, q, q,
	)
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", cmd)
	if err != nil {
		if out != "" {
			return ADBToolsStatus{}, fmt.Errorf("adb timezone sync failed: %s", out)
		}
		return ADBToolsStatus{}, fmt.Errorf("adb timezone sync failed: %w", err)
	}
	applied := lastNonEmptyLine(out)
	if applied != tz {
		return ADBToolsStatus{}, fmt.Errorf("Android did not apply timezone %q (current: %q; non-root builds may block persist.sys.timezone)", tz, applied)
	}
	a.emitLog(name, fmt.Sprintf("[adb] timezone synced -> %s", tz))
	return a.GetVMADBToolsStatus(name)
}

func applyAndroidProxy(ctx context.Context, bin, endpoint, targetHostPort string) error {
	_, _ = runHostADB(ctx, bin, "connect", endpoint)
	var shellCmd string
	if targetHostPort != "" {
		shellCmd = "settings put global http_proxy " + targetHostPort
	} else {
		shellCmd = "settings put global http_proxy :0; settings delete global http_proxy"
	}
	out, err := runHostADB(ctx, bin, "-s", endpoint, "shell", shellCmd)
	if err != nil {
		if out != "" {
			return fmt.Errorf("%s", out)
		}
		return err
	}
	return nil
}

func (a *App) applyAndroidProxyBestEffort(vmName string, adbPort int, targetHostPort string) {
	if adbPort <= 0 {
		return
	}
	bin, err := resolveHostADBBinary()
	if err != nil {
		return
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", adbPort)
	ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
	defer cancel()
	if err := applyAndroidProxy(ctx, bin, endpoint, targetHostPort); err != nil {
		a.emitLog(vmName, fmt.Sprintf("[adb] auto-sync host proxy skipped: %v", err))
		return
	}
	if targetHostPort != "" {
		a.emitLog(vmName, fmt.Sprintf("[adb] auto-synced Android global http_proxy -> %s", targetHostPort))
	} else {
		a.emitLog(vmName, "[adb] cleared Android global http_proxy")
	}
}

// SetVMADBProxySync toggles Lemon-UNR host proxy sharing for an Android VM and
// writes (or clears) Android's `settings global http_proxy` immediately via ADB.
func (a *App) SetVMADBProxySync(name string, enable bool) (ADBToolsStatus, error) {
	d, err := a.GetVMDetail(name)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	if d.Directory == "" {
		return ADBToolsStatus{}, errors.New("VM directory not found")
	}
	bin, endpoint, err := a.resolveRunningADBEndpoint(name)
	if err != nil {
		return ADBToolsStatus{}, err
	}

	cfg := vmstart.ReadProxyShareConfig(d.Directory)
	cfg.Enabled = enable
	if enable && strings.TrimSpace(cfg.Mode) == "" {
		cfg.Mode = "follow_host"
	}
	saved, err := vmstart.SaveProxyShareConfig(d.Directory, cfg)
	if err != nil {
		return ADBToolsStatus{}, err
	}
	proxySt := a.syncAndDescribeProxyShare(d.Name, d.Network, saved)

	var target string
	if enable {
		if !proxySt.RelayActive || proxySt.RelayPort <= 0 {
			return ADBToolsStatus{}, errors.New("host proxy relay could not start (check VM network or custom proxy URL in Settings)")
		}
		target = formatAndroidProxyHostPort(proxySt.RelayPort)
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
	defer cancel()
	if err := applyAndroidProxy(ctx, bin, endpoint, target); err != nil {
		return ADBToolsStatus{}, fmt.Errorf("adb proxy update failed: %w", err)
	}
	if enable {
		a.emitLog(name, fmt.Sprintf("[adb] host proxy synced -> %s", target))
	} else {
		a.emitLog(name, "[adb] host proxy cleared")
	}
	a.emitStateChanged()
	return a.GetVMADBToolsStatus(name)
}

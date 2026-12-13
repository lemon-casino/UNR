package mcp

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/thumb"
)

const (
	coreSimulatorBinPath      = "/Library/Developer/PrivateFrameworks/CoreSimulator.framework/Versions/A/Resources/bin/simctl"
	simctlJSONDelimiter       = "---LEMON_SIMCTL_JSON---"
	maxIOSSimBundleBytes      = 512 << 20 // 512 MiB cap for streamed .app bundles
	maxIOSSimScreenshotBytes  = 32 << 20  // 32 MiB cap for raw simulator Retina PNG
	defaultIOSSimPreviewWidth = 1080
)

var (
	reBundleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)
	reEnvIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	reSimUUID  = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// iosSimStreamRunner abstracts SSH execution for iOS Simulator tools so unit
// tests can exercise full JSON parsing, tar bundle streaming, unwedging, and
// screenshot vision encoding without a live macOS VM.
type iosSimStreamRunner func(
	ctx context.Context,
	vm, address, username, command string,
	stdin io.Reader,
	maxStdoutBytes int,
	timeout time.Duration,
) (stdout []byte, stderr string, exitCode int, err error)

// simctlShellPrelude selects the direct CoreSimulator binary fast-path to bypass
// cold-boot xcrun lookup overhead (~30s on freshly booted virtualized macOS),
// falling back cleanly to `xcrun simctl` when located under custom Xcode.app.
const simctlShellPrelude = `SIMCTL="` + coreSimulatorBinPath + `"
run_simctl() {
  if [ -x "$SIMCTL" ]; then
    "$SIMCTL" "$@"
  elif command -v xcrun >/dev/null 2>&1; then
    xcrun simctl "$@"
  else
    return 127
  fi
}
`

func simShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (s *Server) runIOSSimSSH(
	ctx context.Context,
	vm, address, username, command string,
	stdin io.Reader,
	maxStdoutBytes int,
	timeout time.Duration,
) ([]byte, string, int, error) {
	if s.simRun != nil {
		return s.simRun(ctx, vm, address, username, command, stdin, maxStdoutBytes, timeout)
	}
	return s.guest.ExecStream(ctx, vm, address, username, command, stdin, maxStdoutBytes, timeout)
}

func (s *Server) iosSimTarget(ctx context.Context, ref string) (vmName, address, username string, err error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", "", fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	var vm map[string]any
	if err := s.host.Call(ctx, "host/vm.get", map[string]string{"vm": ref}, &vm); err != nil {
		return "", "", "", err
	}
	name, _ := vm["name"].(string)
	if name == "" {
		name = ref
	}
	osKind, _ := vm["os_kind"].(string)
	if osKind != "" && !strings.EqualFold(osKind, "macos") {
		return "", "", "", fmt.Errorf("ios_sim_unsupported: Xcode iOS Simulator is only supported on macOS VMs (VM %q has os_kind=%s)", name, osKind)
	}
	state, _ := vm["state"].(string)
	if state != "running" {
		return "", "", "", fmt.Errorf("vm_not_running: macOS VM %q is not running (state=%s)", name, state)
	}
	portValue, ok := vm["ssh_port"].(float64)
	if !ok || portValue < 1 || portValue > 65535 {
		return "", "", "", errors.New("ssh_unavailable: SSH port forwarding is not enabled for this macOS VM")
	}
	user, _ := vm["ssh_username"].(string)
	return name, net.JoinHostPort("127.0.0.1", fmt.Sprint(int(portValue))), user, nil
}

type simctlListPayload struct {
	Runtimes []struct {
		Identifier  string `json:"identifier"`
		Name        string `json:"name"`
		Version     string `json:"version"`
		Build       string `json:"buildversion"`
		IsAvailable bool   `json:"isAvailable"`
	} `json:"runtimes"`
	Devices map[string][]struct {
		UDID                 string `json:"udid"`
		Name                 string `json:"name"`
		State                string `json:"state"`
		IsAvailable          bool   `json:"isAvailable"`
		DeviceTypeIdentifier string `json:"deviceTypeIdentifier"`
	} `json:"devices"`
}

type iosSimDeviceView struct {
	UDID        string `json:"udid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Runtime     string `json:"runtime"`
	RuntimeName string `json:"runtime_name,omitempty"`
	DeviceType  string `json:"device_type,omitempty"`
	IsAvailable bool   `json:"is_available"`
}

func parseSimctlInventory(rawJSON []byte, onlyAvailable, bootedOnly bool) ([]map[string]any, []iosSimDeviceView, int, error) {
	var parsed simctlListPayload
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		return nil, nil, 0, fmt.Errorf("parse simctl JSON: %w", err)
	}
	runtimeNames := make(map[string]string, len(parsed.Runtimes))
	runtimes := make([]map[string]any, 0, len(parsed.Runtimes))
	for _, rt := range parsed.Runtimes {
		runtimeNames[rt.Identifier] = rt.Name
		if onlyAvailable && !rt.IsAvailable {
			continue
		}
		runtimes = append(runtimes, map[string]any{
			"identifier":   rt.Identifier,
			"name":         rt.Name,
			"version":      rt.Version,
			"build":        rt.Build,
			"is_available": rt.IsAvailable,
		})
	}
	var devices []iosSimDeviceView
	bootedCount := 0
	runtimeKeys := make([]string, 0, len(parsed.Devices))
	for k := range parsed.Devices {
		runtimeKeys = append(runtimeKeys, k)
	}
	sort.Strings(runtimeKeys)
	for _, rtKey := range runtimeKeys {
		for _, dev := range parsed.Devices[rtKey] {
			if onlyAvailable && !dev.IsAvailable {
				continue
			}
			isBooted := strings.EqualFold(dev.State, "Booted")
			if isBooted {
				bootedCount++
			}
			if bootedOnly && !isBooted {
				continue
			}
			devices = append(devices, iosSimDeviceView{
				UDID:        dev.UDID,
				Name:        dev.Name,
				State:       dev.State,
				Runtime:     rtKey,
				RuntimeName: runtimeNames[rtKey],
				DeviceType:  dev.DeviceTypeIdentifier,
				IsAvailable: dev.IsAvailable,
			})
		}
	}
	return runtimes, devices, bootedCount, nil
}

func (s *Server) iosSimList(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM            string `json:"vm"`
		OnlyAvailable *bool  `json:"only_available"`
		BootedOnly    bool   `json:"booted_only"`
		TimeoutMS     int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 30000
	}
	if timeoutMS < 1 || timeoutMS > 120000 {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 120000", errInvalidParams)
	}
	vmName, addr, user, err := s.iosSimTarget(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	script := simctlShellPrelude + `
SW_VER="$(sw_vers -productVersion 2>/dev/null || true)"
XC_VER="$(xcodebuild -version 2>/dev/null | tr '\n' ' ' | sed 's/[[:space:]]*$//' || true)"
printf '%s\n%s\n` + simctlJSONDelimiter + `\n' "$SW_VER" "$XC_VER"
run_simctl list devices runtimes --json
`
	stdout, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, script, nil, 8<<20, time.Duration(timeoutMS)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	outStr := string(stdout)
	head, jsonPart, hasDelim := strings.Cut(outStr, simctlJSONDelimiter+"\n")
	headLines := strings.Split(strings.TrimRight(head, "\r\n"), "\n")
	var macVer, xcodeVer string
	if len(headLines) >= 1 {
		macVer = strings.TrimSpace(headLines[0])
	}
	if len(headLines) >= 2 {
		xcodeVer = strings.TrimSpace(headLines[1])
	}
	if code == 127 || !hasDelim || strings.TrimSpace(jsonPart) == "" {
		return textResult(map[string]any{
			"vm":            vmName,
			"available":     false,
			"macos_version": macVer,
			"xcode_version": xcodeVer,
			"exit_code":     code,
			"message":       strings.TrimSpace("Xcode / CoreSimulator simctl is not installed or configured inside this macOS guest. " + stderr),
		}), nil
	}
	if code != 0 {
		return nil, fmt.Errorf("simctl_failed (exit %d): %s", code, strings.TrimSpace(stderr+" "+jsonPart))
	}
	onlyAvail := boolOrDefault(args.OnlyAvailable, true)
	runtimes, devices, bootedCount, err := parseSimctlInventory([]byte(jsonPart), onlyAvail, args.BootedOnly)
	if err != nil {
		return nil, err
	}
	return textResult(map[string]any{
		"vm":            vmName,
		"available":     true,
		"macos_version": macVer,
		"xcode_version": xcodeVer,
		"booted_count":  bootedCount,
		"runtimes":      runtimes,
		"devices":       devices,
	}), nil
}

func (s *Server) resolveSimTargetUDID(ctx context.Context, vmName, addr, user, selector string, forBoot bool, timeout time.Duration) (string, string, error) {
	sel := strings.TrimSpace(selector)
	if !forBoot {
		if sel == "" || strings.EqualFold(sel, "booted") {
			return "booted", "booted", nil
		}
	}
	if reSimUUID.MatchString(sel) {
		return sel, sel, nil
	}
	if !forBoot && strings.EqualFold(sel, "all") {
		return "all", "all", nil
	}
	// Query inventory to resolve by human device name or pick default iPhone on boot.
	stdout, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, simctlShellPrelude+"run_simctl list devices available --json\n", nil, 8<<20, min(timeout, 20*time.Second))
	if err != nil {
		return "", "", err
	}
	if code != 0 {
		return "", "", fmt.Errorf("simctl list devices failed (exit %d): %s", code, strings.TrimSpace(stderr))
	}
	_, devices, _, err := parseSimctlInventory(stdout, true, false)
	if err != nil {
		return "", "", err
	}
	if len(devices) == 0 {
		return "", "", errors.New("ios_sim_no_devices: no available iOS Simulator devices found in Xcode; install an iOS Simulator runtime in Xcode -> Settings -> Components")
	}
	if sel != "" && !strings.EqualFold(sel, "booted") {
		for _, d := range devices {
			if strings.EqualFold(d.Name, sel) {
				return d.UDID, d.Name, nil
			}
		}
		for _, d := range devices {
			if strings.Contains(strings.ToLower(d.Name), strings.ToLower(sel)) {
				return d.UDID, d.Name, nil
			}
		}
		return "", "", fmt.Errorf("ios_sim_device_not_found: no available simulator matching %q", sel)
	}
	// If already booted and caller passed empty/"booted", reuse the booted simulator!
	for _, d := range devices {
		if strings.EqualFold(d.State, "Booted") {
			return d.UDID, d.Name, nil
		}
	}
	// Otherwise prefer an iPhone simulator first.
	for _, d := range devices {
		if strings.HasPrefix(strings.ToLower(d.Name), "iphone") {
			return d.UDID, d.Name, nil
		}
	}
	return devices[0].UDID, devices[0].Name, nil
}

func (s *Server) iosSimBoot(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM               string `json:"vm"`
		Action           string `json:"action"`
		Device           string `json:"device"`
		WaitReady        *bool  `json:"wait_ready"`
		OpenSimulatorApp bool   `json:"open_simulator_app"`
		TimeoutMS        int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "" {
		action = "boot"
	}
	switch action {
	case "boot", "shutdown", "erase", "unwedge":
	default:
		return nil, fmt.Errorf("%w: action must be boot, shutdown, erase, or unwedge", errInvalidParams)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 120000
	}
	if timeoutMS < 1 || timeoutMS > 300000 {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 300000", errInvalidParams)
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	vmName, addr, user, err := s.iosSimTarget(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	started := time.Now()

	if action == "unwedge" {
		// Reap wedged xpcproxy_sim spawn helpers under launchd_sim (common on
		// virtualized macOS under load) via SIGKILL + SIGCONT without rebooting.
		reapScript := `COUNT=0
for pid in $(ps -axo pid=,comm= 2>/dev/null | awk '/xpcproxy_sim/ {print $1}'); do
  kill -9 "$pid" >/dev/null 2>&1 || true
  kill -CONT "$pid" >/dev/null 2>&1 || true
  COUNT=$((COUNT + 1))
done
printf '%s\n' "$COUNT"
`
		stdout, _, _, rerr := s.runIOSSimSSH(ctx, vmName, addr, user, reapScript, nil, 4096, min(timeout, 15*time.Second))
		if rerr != nil {
			return nil, rerr
		}
		reaped, _ := strconv.Atoi(strings.TrimSpace(string(stdout)))
		return textResult(map[string]any{
			"ok":                  true,
			"vm":                  vmName,
			"action":              "unwedge",
			"reaped_xpcproxy_sim": reaped,
			"duration_ms":         time.Since(started).Milliseconds(),
		}), nil
	}

	udid, devName, err := s.resolveSimTargetUDID(ctx, vmName, addr, user, args.Device, action == "boot", timeout)
	if err != nil {
		return nil, err
	}
	qTarget := simShellQuote(udid)

	var script strings.Builder
	script.WriteString(simctlShellPrelude)
	switch action {
	case "boot":
		script.WriteString(fmt.Sprintf(`OUT="$(run_simctl boot %s 2>&1)" || {
  case "$OUT" in
    *"current state: Booted"*) ;;
    *) printf '%%s\n' "$OUT" >&2; exit 1 ;;
  esac
}
`, qTarget))
		if args.OpenSimulatorApp {
			if udid != "booted" {
				script.WriteString(fmt.Sprintf("open -a Simulator --args -CurrentDeviceUDID %s >/dev/null 2>&1 || true\n", qTarget))
			} else {
				script.WriteString("open -a Simulator >/dev/null 2>&1 || true\n")
			}
		}
		if boolOrDefault(args.WaitReady, true) {
			script.WriteString(fmt.Sprintf("run_simctl bootstatus %s -b\n", qTarget))
		}
	case "shutdown":
		script.WriteString(fmt.Sprintf(`OUT="$(run_simctl shutdown %s 2>&1)" || {
  case "$OUT" in
    *"current state: Shutdown"*) ;;
    *) printf '%%s\n' "$OUT" >&2; exit 1 ;;
  esac
}
`, qTarget))
	case "erase":
		script.WriteString(fmt.Sprintf("run_simctl shutdown %s >/dev/null 2>&1 || true\nrun_simctl erase %s\n", qTarget, qTarget))
	}

	stdout, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, script.String(), nil, 256<<10, timeout)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("ios_sim_%s_failed (exit %d): %s", action, code, strings.TrimSpace(stderr+" "+string(stdout)))
	}
	return textResult(map[string]any{
		"ok":          true,
		"vm":          vmName,
		"action":      action,
		"udid":        udid,
		"device":      devName,
		"duration_ms": time.Since(started).Milliseconds(),
	}), nil
}

func buildAppBundleTar(appDir string) (*bytes.Buffer, string, int, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(appDir))
	st, err := os.Stat(cleanDir)
	if err != nil {
		return nil, "", 0, fmt.Errorf("app_path not accessible: %w", err)
	}
	if !st.IsDir() || !strings.HasSuffix(strings.ToLower(cleanDir), ".app") {
		return nil, "", 0, fmt.Errorf("%w: app_path %q must be a simulator .app bundle directory", errInvalidParams, filepath.Base(cleanDir))
	}
	plistPath := filepath.Join(cleanDir, "Info.plist")
	if pst, perr := os.Stat(plistPath); perr != nil || pst.IsDir() {
		return nil, "", 0, fmt.Errorf("invalid_app_bundle: %s does not contain Info.plist", filepath.Base(cleanDir))
	}

	bundleBase := filepath.Base(cleanDir)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	var totalBytes int64
	fileCount := 0

	walkErr := filepath.WalkDir(cleanDir, func(curPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(cleanDir, curPath)
		if rerr != nil {
			return rerr
		}
		tarName := bundleBase
		if rel != "." {
			tarName = path.Join(bundleBase, filepath.ToSlash(rel))
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, lerr := os.Readlink(curPath)
			if lerr != nil {
				return lerr
			}
			if filepath.IsAbs(linkTarget) {
				return fmt.Errorf("refusing absolute symlink inside .app bundle: %s -> %s", rel, linkTarget)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(curPath), linkTarget))
			relCheck, cerr := filepath.Rel(cleanDir, resolved)
			if cerr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				return fmt.Errorf("refusing symlink escaping .app bundle: %s -> %s", rel, linkTarget)
			}
			hdr := &tar.Header{
				Name:     tarName,
				Typeflag: tar.TypeSymlink,
				Linkname: filepath.ToSlash(linkTarget),
				Mode:     0o777,
				ModTime:  info.ModTime(),
			}
			return tw.WriteHeader(hdr)
		}
		if info.IsDir() {
			hdr := &tar.Header{
				Name:     tarName + "/",
				Typeflag: tar.TypeDir,
				Mode:     0o755,
				ModTime:  info.ModTime(),
			}
			return tw.WriteHeader(hdr)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		totalBytes += info.Size()
		if totalBytes > maxIOSSimBundleBytes {
			return fmt.Errorf("app_bundle_too_large: .app bundle exceeds %d MiB limit", maxIOSSimBundleBytes/(1<<20))
		}
		mode := int64(0o644)
		// Preserve executable bit (or mark main Mach-O binary inside bundle root executable on Windows builds).
		if info.Mode()&0o111 != 0 || (rel == strings.TrimSuffix(bundleBase, filepath.Ext(bundleBase))) {
			mode = 0o755
		}
		hdr := &tar.Header{
			Name:     tarName,
			Typeflag: tar.TypeReg,
			Mode:     mode,
			Size:     info.Size(),
			ModTime:  info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, oerr := os.Open(curPath)
		if oerr != nil {
			return oerr
		}
		_, cerr := io.Copy(tw, io.LimitReader(f, info.Size()))
		_ = f.Close()
		if cerr != nil {
			return cerr
		}
		fileCount++
		return nil
	})
	if walkErr != nil {
		return nil, "", 0, walkErr
	}
	if err := tw.Close(); err != nil {
		return nil, "", 0, err
	}
	return &buf, bundleBase, fileCount, nil
}

func (s *Server) iosSimInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM        string `json:"vm"`
		AppPath   string `json:"app_path"`
		Device    string `json:"device"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.AppPath) == "" {
		return nil, fmt.Errorf("%w: app_path is required", errInvalidParams)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 180000
	}
	if timeoutMS < 1 || timeoutMS > 600000 {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 600000", errInvalidParams)
	}
	tarBuf, bundleBase, fileCount, err := buildAppBundleTar(args.AppPath)
	if err != nil {
		return nil, err
	}
	tarBytes := tarBuf.Len()

	vmName, addr, user, err := s.iosSimTarget(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(args.Device)
	if target == "" {
		target = "booted"
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	udid, _, err := s.resolveSimTargetUDID(ctx, vmName, addr, user, target, false, timeout)
	if err != nil {
		return nil, err
	}

	started := time.Now()
	script := simctlShellPrelude + fmt.Sprintf(`set -eu
STAGE="$(mktemp -d /tmp/lemon-ios-app.XXXXXX)"
chmod 700 "$STAGE"
trap 'rm -rf "$STAGE"' EXIT INT TERM
tar -xf - -C "$STAGE"
run_simctl install %s "$STAGE"/%s
`, simShellQuote(udid), simShellQuote(bundleBase))

	stdout, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, script, tarBuf, 256<<10, timeout)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("ios_sim_install_failed (exit %d): %s", code, strings.TrimSpace(stderr+" "+string(stdout)))
	}
	return textResult(map[string]any{
		"ok":           true,
		"vm":           vmName,
		"device":       udid,
		"bundle":       bundleBase,
		"files":        fileCount,
		"stream_bytes": tarBytes,
		"duration_ms":  time.Since(started).Milliseconds(),
	}), nil
}

func (s *Server) iosSimLaunch(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM        string            `json:"vm"`
		Action    string            `json:"action"`
		Device    string            `json:"device"`
		BundleID  string            `json:"bundle_id"`
		URL       string            `json:"url"`
		Args      []string          `json:"args"`
		Env       map[string]string `json:"env"`
		TimeoutMS int               `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "" {
		action = "launch"
	}
	switch action {
	case "launch", "terminate":
		bid := strings.TrimSpace(args.BundleID)
		if !reBundleID.MatchString(bid) {
			return nil, fmt.Errorf("%w: valid bundle_id is required for %s", errInvalidParams, action)
		}
		args.BundleID = bid
	case "openurl":
		u := strings.TrimSpace(args.URL)
		if u == "" || !strings.Contains(u, "://") {
			return nil, fmt.Errorf("%w: url with scheme (e.g. https://... or myapp://...) is required for openurl", errInvalidParams)
		}
		args.URL = u
	default:
		return nil, fmt.Errorf("%w: action must be launch, terminate, or openurl", errInvalidParams)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 30000
	}
	if timeoutMS < 1 || timeoutMS > 120000 {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 120000", errInvalidParams)
	}
	for k := range args.Env {
		if !reEnvIdent.MatchString(k) {
			return nil, fmt.Errorf("%w: invalid env variable name %q", errInvalidParams, k)
		}
	}

	vmName, addr, user, err := s.iosSimTarget(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	udid, _, err := s.resolveSimTargetUDID(ctx, vmName, addr, user, args.Device, false, timeout)
	if err != nil {
		return nil, err
	}

	var script strings.Builder
	script.WriteString(simctlShellPrelude)
	if action == "launch" && len(args.Env) > 0 {
		keys := make([]string, 0, len(args.Env))
		for k := range args.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			script.WriteString(fmt.Sprintf("export SIMCTL_CHILD_%s=%s\n", k, simShellQuote(args.Env[k])))
		}
	}
	switch action {
	case "launch":
		script.WriteString(fmt.Sprintf("run_simctl launch %s %s", simShellQuote(udid), simShellQuote(args.BundleID)))
		for _, a := range args.Args {
			script.WriteString(" " + simShellQuote(a))
		}
		script.WriteByte('\n')
	case "terminate":
		script.WriteString(fmt.Sprintf("run_simctl terminate %s %s\n", simShellQuote(udid), simShellQuote(args.BundleID)))
	case "openurl":
		script.WriteString(fmt.Sprintf("run_simctl openurl %s %s\n", simShellQuote(udid), simShellQuote(args.URL)))
	}

	stdout, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, script.String(), nil, 64<<10, timeout)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("ios_sim_%s_failed (exit %d): %s", action, code, strings.TrimSpace(stderr+" "+string(stdout)))
	}
	outText := strings.TrimSpace(string(stdout))
	res := map[string]any{
		"ok":     true,
		"vm":     vmName,
		"action": action,
		"device": udid,
		"output": outText,
	}
	if args.BundleID != "" {
		res["bundle_id"] = args.BundleID
	}
	if args.URL != "" {
		res["url"] = args.URL
	}
	return textResult(res), nil
}

func (s *Server) iosSimScreenshot(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM             string  `json:"vm"`
		Device         string  `json:"device"`
		Format         string  `json:"format"`
		Scale          float64 `json:"scale"`
		MaxWidth       int     `json:"max_width"`
		MaxBase64Bytes *int    `json:"max_base64_bytes"`
		ReturnImage    *bool   `json:"return_image"`
		TimeoutMS      int     `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	scale, err := validateScale(args.Scale)
	if err != nil {
		return nil, err
	}
	maxBase64, err := resolveInlineImageBudget(args.MaxBase64Bytes, args.Format)
	if err != nil {
		return nil, err
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 30000
	}
	if timeoutMS < 1 || timeoutMS > 120000 {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and 120000", errInvalidParams)
	}
	previewW := defaultIOSSimPreviewWidth
	if args.MaxWidth > 0 {
		previewW = min(max(args.MaxWidth, 320), 2560)
	}

	vmName, addr, user, err := s.iosSimTarget(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	udid, _, err := s.resolveSimTargetUDID(ctx, vmName, addr, user, args.Device, false, timeout)
	if err != nil {
		return nil, err
	}

	script := simctlShellPrelude + fmt.Sprintf(`set -eu
STAGE="$(mktemp -d /tmp/lemon-ios-shot.XXXXXX)"
chmod 700 "$STAGE"
trap 'rm -rf "$STAGE"' EXIT INT TERM
run_simctl io %s screenshot --type=png "$STAGE/shot.png" >/dev/null
cat "$STAGE/shot.png"
`, simShellQuote(udid))

	rawPNG, stderr, code, err := s.runIOSSimSSH(ctx, vmName, addr, user, script, nil, maxIOSSimScreenshotBytes, timeout)
	if err != nil {
		return nil, err
	}
	if code != 0 || len(rawPNG) == 0 {
		return nil, fmt.Errorf("ios_sim_screenshot_failed (exit %d): %s", code, strings.TrimSpace(stderr))
	}
	img, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, fmt.Errorf("decode simulator PNG: %w", err)
	}
	srcBounds := img.Bounds()
	blank := thumb.Blank(img)
	scaled := thumb.Scale(img, previewW)
	dstBounds := scaled.Bounds()

	mime := "image/jpeg"
	var encoded []byte
	if strings.EqualFold(strings.TrimSpace(args.Format), "png") {
		mime = "image/png"
		encoded, err = thumb.PNG(scaled)
	} else {
		encoded, err = thumb.JPEG(scaled, 84)
	}
	if err != nil {
		return nil, err
	}
	b64 := base64.StdEncoding.EncodeToString(encoded)
	sum := sha256.Sum256([]byte(b64))
	hash := hex.EncodeToString(sum[:])

	reply := hostReply{
		Data:         b64,
		MIMEType:     mime,
		Width:        dstBounds.Dx(),
		Height:       dstBounds.Dy(),
		SourceWidth:  srcBounds.Dx(),
		SourceHeight: srcBounds.Dy(),
		Blank:        blank,
	}
	summary := fmt.Sprintf("ios_sim_screenshot device=%s %dx%d (source %dx%d)", udid, reply.Width, reply.Height, reply.SourceWidth, reply.SourceHeight)
	return formatScreenResult(reply, hash, summary, scale, boolOrDefault(args.ReturnImage, true), maxBase64)
}

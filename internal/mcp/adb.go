package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultADBShellTimeoutMS   = 60000
	defaultADBTransferTimeout  = 120000
	defaultADBInstallTimeoutMS = 180000
	maxADBTimeoutMS            = 600000
	maxADBOutputBytes          = 64 * 1024
)

// adbCommandRunner abstracts host `adb` invocation so unit tests can mock
// adb connect/shell/push/pull/install deterministically without an Android VM.
type adbCommandRunner func(ctx context.Context, args ...string) (stdout, stderr string, exitCode int, err error)

func defaultADBRunner(ctx context.Context, args ...string) (string, string, int, error) {
	bin, err := findADBBinary()
	if err != nil {
		return "", "", -1, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	applyHiddenADBAttrs(cmd)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &outBuf, limit: maxADBOutputBytes + 1}
	cmd.Stderr = &limitedWriter{buf: &errBuf, limit: maxADBOutputBytes + 1}
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
			runErr = nil
		} else {
			exitCode = -1
		}
	}
	return outBuf.String(), errBuf.String(), exitCode, runErr
}

func findADBBinary() (string, error) {
	if p, err := exec.LookPath("adb.exe"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}
	return "", errors.New("adb_cli_missing: Android Platform Tools (adb) not found on PATH; install via 'winget install Google.PlatformTools'")
}

type limitedWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	remain := w.limit - w.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = w.buf.Write(p)
		} else {
			_, _ = w.buf.Write(p[:remain])
		}
	}
	return len(p), nil
}

func truncateADBOutput(s string) (string, bool) {
	if len(s) <= maxADBOutputBytes {
		return s, false
	}
	return s[:maxADBOutputBytes], true
}

func (s *Server) runADB(ctx context.Context, args ...string) (string, string, int, error) {
	runner := s.adbRun
	if runner == nil {
		runner = defaultADBRunner
	}
	return runner(ctx, args...)
}

func (s *Server) adbEndpoint(ctx context.Context, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", fmt.Errorf("%w: vm is required", errInvalidParams)
	}
	var vm map[string]any
	if err := s.host.Call(ctx, "host/vm.get", map[string]string{"vm": ref}, &vm); err != nil {
		return "", err
	}
	state, _ := vm["state"].(string)
	if state != "running" {
		return "", fmt.Errorf("vm_not_running: VM %q is not running (state=%s)", ref, state)
	}
	portValue, ok := vm["adb_port"].(float64)
	if !ok || portValue < 1 || portValue > 65535 {
		return "", errors.New("adb_unavailable: ADB port forwarding is not enabled for this VM")
	}
	return net.JoinHostPort("127.0.0.1", fmt.Sprint(int(portValue))), nil
}

func (s *Server) ensureADBConnected(ctx context.Context, endpoint string) error {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	stdout, stderr, code, err := s.runADB(cctx, "connect", endpoint)
	if err != nil {
		return err
	}
	combined := strings.ToLower(stdout + "\n" + stderr)
	if code != 0 || strings.Contains(combined, "unable to connect") || strings.Contains(combined, "failed to connect") {
		msg := strings.TrimSpace(stdout + " " + stderr)
		if msg == "" {
			msg = fmt.Sprintf("adb connect %s failed (exit %d)", endpoint, code)
		}
		return fmt.Errorf("adb_connect_failed: %s", msg)
	}
	return nil
}

func (s *Server) adbStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.forwardVMCall(ctx, "host/adb.status", raw)
}

func (s *Server) adbShell(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM        string `json:"vm"`
		Command   string `json:"command"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Command) == "" {
		return nil, fmt.Errorf("%w: command is required", errInvalidParams)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = defaultADBShellTimeoutMS
	}
	if timeoutMS < 1 || timeoutMS > maxADBTimeoutMS {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and %d", errInvalidParams, maxADBTimeoutMS)
	}
	endpoint, err := s.adbEndpoint(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	if err := s.ensureADBConnected(ctx, endpoint); err != nil {
		return nil, err
	}
	started := time.Now()
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	stdout, stderr, exitCode, err := s.runADB(cctx, "-s", endpoint, "shell", args.Command)
	if err != nil {
		return nil, err
	}
	outTrim, outTrunc := truncateADBOutput(stdout)
	errTrim, errTrunc := truncateADBOutput(stderr)
	return textResult(map[string]any{
		"endpoint":    endpoint,
		"exit_code":   exitCode,
		"stdout":      outTrim,
		"stderr":      errTrim,
		"truncated":   outTrunc || errTrunc,
		"duration_ms": time.Since(started).Milliseconds(),
	}), nil
}

func (s *Server) adbPush(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM         string `json:"vm"`
		LocalPath  string `json:"local_path"`
		RemotePath string `json:"remote_path"`
		TimeoutMS  int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	localPath := strings.TrimSpace(args.LocalPath)
	remotePath := strings.TrimSpace(args.RemotePath)
	if localPath == "" || remotePath == "" {
		return nil, fmt.Errorf("%w: local_path and remote_path are required", errInvalidParams)
	}
	if !strings.HasPrefix(remotePath, "/") {
		return nil, fmt.Errorf("%w: remote_path must be an absolute Android path starting with '/'", errInvalidParams)
	}
	if _, err := os.Stat(localPath); err != nil {
		return nil, fmt.Errorf("local_path not accessible: %w", err)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = defaultADBTransferTimeout
	}
	if timeoutMS < 1 || timeoutMS > maxADBTimeoutMS {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and %d", errInvalidParams, maxADBTimeoutMS)
	}
	endpoint, err := s.adbEndpoint(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	if err := s.ensureADBConnected(ctx, endpoint); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	stdout, stderr, exitCode, err := s.runADB(cctx, "-s", endpoint, "push", localPath, remotePath)
	if err != nil {
		return nil, err
	}
	combined := strings.TrimSpace(strings.TrimSpace(stdout) + "\n" + strings.TrimSpace(stderr))
	if exitCode != 0 {
		return nil, fmt.Errorf("adb push failed (exit %d): %s", exitCode, combined)
	}
	return textResult(map[string]any{
		"ok":          true,
		"endpoint":    endpoint,
		"local_path":  localPath,
		"remote_path": remotePath,
		"output":      combined,
	}), nil
}

func (s *Server) adbPull(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM         string `json:"vm"`
		RemotePath string `json:"remote_path"`
		LocalPath  string `json:"local_path"`
		TimeoutMS  int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	remotePath := strings.TrimSpace(args.RemotePath)
	localPath := strings.TrimSpace(args.LocalPath)
	if remotePath == "" || localPath == "" {
		return nil, fmt.Errorf("%w: remote_path and local_path are required", errInvalidParams)
	}
	if !strings.HasPrefix(remotePath, "/") {
		return nil, fmt.Errorf("%w: remote_path must be an absolute Android path starting with '/'", errInvalidParams)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = defaultADBTransferTimeout
	}
	if timeoutMS < 1 || timeoutMS > maxADBTimeoutMS {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and %d", errInvalidParams, maxADBTimeoutMS)
	}
	if parent := filepath.Dir(localPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, fmt.Errorf("prepare local_path directory: %w", err)
		}
	}
	endpoint, err := s.adbEndpoint(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	if err := s.ensureADBConnected(ctx, endpoint); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	stdout, stderr, exitCode, err := s.runADB(cctx, "-s", endpoint, "pull", remotePath, localPath)
	if err != nil {
		return nil, err
	}
	combined := strings.TrimSpace(strings.TrimSpace(stdout) + "\n" + strings.TrimSpace(stderr))
	if exitCode != 0 {
		return nil, fmt.Errorf("adb pull failed (exit %d): %s", exitCode, combined)
	}
	return textResult(map[string]any{
		"ok":          true,
		"endpoint":    endpoint,
		"remote_path": remotePath,
		"local_path":  localPath,
		"output":      combined,
	}), nil
}

func (s *Server) adbInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		VM               string `json:"vm"`
		APKPath          string `json:"apk_path"`
		Replace          *bool  `json:"replace"`
		GrantPermissions bool   `json:"grant_permissions"`
		TimeoutMS        int    `json:"timeout_ms"`
	}
	if err := decodeArguments(raw, &args); err != nil {
		return nil, err
	}
	apkPath := strings.TrimSpace(args.APKPath)
	if apkPath == "" {
		return nil, fmt.Errorf("%w: apk_path is required", errInvalidParams)
	}
	st, err := os.Stat(apkPath)
	if err != nil || st.IsDir() {
		return nil, fmt.Errorf("apk_path must point to an existing APK file: %s", apkPath)
	}
	timeoutMS := args.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = defaultADBInstallTimeoutMS
	}
	if timeoutMS < 1 || timeoutMS > maxADBTimeoutMS {
		return nil, fmt.Errorf("%w: timeout_ms must be between 1 and %d", errInvalidParams, maxADBTimeoutMS)
	}
	endpoint, err := s.adbEndpoint(ctx, args.VM)
	if err != nil {
		return nil, err
	}
	if err := s.ensureADBConnected(ctx, endpoint); err != nil {
		return nil, err
	}
	cmdArgs := []string{"-s", endpoint, "install"}
	if boolOrDefault(args.Replace, true) {
		cmdArgs = append(cmdArgs, "-r")
	}
	if args.GrantPermissions {
		cmdArgs = append(cmdArgs, "-g")
	}
	cmdArgs = append(cmdArgs, apkPath)

	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	stdout, stderr, exitCode, err := s.runADB(cctx, cmdArgs...)
	if err != nil {
		return nil, err
	}
	combined := strings.TrimSpace(strings.TrimSpace(stdout) + "\n" + strings.TrimSpace(stderr))
	if exitCode != 0 {
		return nil, fmt.Errorf("adb install failed (exit %d): %s", exitCode, combined)
	}
	return textResult(map[string]any{
		"ok":       true,
		"endpoint": endpoint,
		"apk_path": apkPath,
		"output":   combined,
	}), nil
}

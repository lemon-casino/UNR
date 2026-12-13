package qemu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/osicons"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// Suspend saves a running Safe 2D Linux/QEMU VM's memory & device state to
// vmstate.bin via QMP mapped-ram + multifd migration and closes QEMU cleanly.
// QEMU's upstream virtio-vga-gl (VirGL/Venus) registers a migration blocker,
// so Suspend refuses venus/virgl VMs with an explicit explanation.
func (d *Driver) Suspend(ctx context.Context, name string, onProgress func(qmp.MigrateProgress)) (reims.SuspendInfo, error) {
	if err := ValidateName(name); err != nil {
		return reims.SuspendInfo{}, err
	}
	dir := d.vmDir(name)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return reims.SuspendInfo{}, fmt.Errorf("read VM config: %w", err)
	}
	state, pid, rtState := d.liveState(dir)
	if state != "running" || pid == nil {
		return reims.SuspendInfo{}, fmt.Errorf("VM %q is not running", name)
	}
	effGfx := strings.ToLower(strings.TrimSpace(rtState.EffectiveGraphics))
	if effGfx == "" {
		effGfx = strings.ToLower(strings.TrimSpace(vmCfg.Graphics))
	}
	if effGfx != "safe2d" {
		return reims.SuspendInfo{}, fmt.Errorf("suspend requires Safe 2D graphics (QEMU virtio-vga-gl does not yet support live state migration; current mode: %s)", effGfx)
	}
	sock := rtState.QMPSocket
	if sock == "" {
		return reims.SuspendInfo{}, fmt.Errorf("QMP socket not available for VM %q", name)
	}

	tmpState := reims.SuspendStatePath(dir) + ".tmp"
	_ = os.Remove(tmpState)
	var sealed reims.SuspendInfo
	err = qmp.SuspendToFile(ctx, sock, dir, tmpState, onProgress, func(_ []string) error {
		st, statErr := os.Stat(tmpState)
		if statErr != nil {
			return statErr
		}
		if rerr := os.Rename(tmpState, reims.SuspendStatePath(dir)); rerr != nil {
			return rerr
		}
		sealed = reims.SuspendInfo{
			SchemaVersion:  reims.SuspendSchemaVersion,
			VMName:         vmCfg.Name,
			CPUs:           vmCfg.CPUs,
			Memory:         vmCfg.Memory,
			Graphics:       effGfx,
			Displays:       max(vmCfg.Displays, 1),
			Resolution:     vmCfg.Resolution,
			DiskController: "virtio-blk",
			Audio:          vmCfg.Audio,
			Network:        vmCfg.Network,
			SSHPort:        vmCfg.SSHPort,
			ExtraArgs:      vmCfg.ExtraArgs,
			RuntimeCommit:  rtState.RuntimeCommit,
			CreatedAt:      time.Now().UTC().Format(time.RFC3339),
			VMStateSize:    st.Size(),
		}
		metaBytes, merr := json.MarshalIndent(sealed, "", "  ")
		if merr != nil {
			return merr
		}
		metaPath := reims.SuspendMetaPath(dir)
		metaTmp := metaPath + ".tmp"
		if werr := os.WriteFile(metaTmp, append(metaBytes, '\n'), 0o644); werr != nil {
			return werr
		}
		return os.Rename(metaTmp, metaPath)
	})
	if err != nil {
		if errors.Is(err, qmp.ErrIncompleteSuspend) {
			_ = os.Remove(tmpState)
		}
		return reims.SuspendInfo{}, err
	}

	// Wait briefly for QEMU to exit after QMP quit.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if !isProcessAlive(*pid, qemuImageSuffix()) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = reims.ClearPausedState(dir)
	ClearRuntimeState(dir)
	_ = os.Remove(sock)
	if rtState.RebootQMPSocket != "" {
		_ = os.Remove(rtState.RebootQMPSocket)
	}
	return sealed, nil
}

// Resume restores a suspended Safe 2D VM by launching QEMU with -incoming defer
// and streaming vmstate.bin back over QMP.
func (d *Driver) Resume(ctx context.Context, name string, onProgress func(qmp.MigrateProgress)) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return fmt.Errorf("read VM config: %w", err)
	}
	if !reims.HasSuspendState(dir) {
		return fmt.Errorf("VM %q has no saved suspend state", name)
	}
	if state, pid, _ := d.liveState(dir); state == "running" && pid != nil {
		return fmt.Errorf("VM %q is already running (PID %d)", name, *pid)
	}
	cfg, inst, err := d.resolveRuntime()
	if err != nil {
		return fmt.Errorf("resolve %s runtime: %w", d.profile.RuntimeKind, err)
	}
	rep := host.Report{}
	if d.inspectHost != nil {
		rep = d.inspectHost(cfg.DataRoot)
	}
	spec, err := BuildLaunchSpec(&cfg, d.profile, inst, dir, vmCfg, rep)
	if err != nil {
		return err
	}
	spec.Args = append(spec.Args, "-incoming", "defer")

	_ = os.MkdirAll(filepath.Dir(spec.QMPSocket), 0o755)
	_ = os.Remove(spec.QMPSocket)
	if spec.RebootQMPSocket != "" {
		_ = os.MkdirAll(filepath.Dir(spec.RebootQMPSocket), 0o755)
		_ = os.Remove(spec.RebootQMPSocket)
	}
	if icoPath, ok, err := osicons.Materialize(cfg.XDGCacheDir(), d.profile.OSKind); err == nil && ok {
		if spec.Env == nil {
			spec.Env = map[string]string{}
		}
		spec.Env["LEMON_VM_ICON"] = icoPath
	}
	env := rt.BuildQemuChildEnv(&cfg, inst, spec.Env)
	logPath := QemuLogPath(dir)
	proc, err := startDetachedQemu(inst.QemuPath(), spec.Args, env, filepath.Dir(inst.QemuPath()), logPath)
	if err != nil {
		return fmt.Errorf("launch QEMU for resume: %w", err)
	}
	if err := waitForQemuReady(ctx, proc.Pid, spec.QMPSocket, logPath, 5*time.Second); err != nil {
		return err
	}
	if err := qmp.ResumeFromFile(ctx, spec.QMPSocket, reims.SuspendStatePath(dir), onProgress, nil); err != nil {
		_ = qmp.QuitVM(context.Background(), spec.QMPSocket)
		_ = terminateProcess(proc.Pid)
		return fmt.Errorf("resume VM %q: %w", name, err)
	}
	_ = reims.ClearPausedState(dir)
	_ = reims.RemoveSuspendState(dir)
	st := RuntimeState{
		PID:               proc.Pid,
		StartedAt:         time.Now().UTC().Format(time.RFC3339),
		RuntimeCommit:     inst.Commit,
		QMPSocket:         spec.QMPSocket,
		RebootQMPSocket:   spec.RebootQMPSocket,
		EffectiveGraphics: spec.EffectiveGraphics,
	}
	return WriteRuntimeState(dir, st)
}

// DiscardSuspend removes saved suspend state files for a stopped VM.
func (d *Driver) DiscardSuspend(_ context.Context, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	if state, _, _ := d.liveState(dir); state == "running" {
		return fmt.Errorf("VM %q is running", name)
	}
	return reims.RemoveSuspendState(dir)
}

// tryHotSwapISO live-replaces the CD-ROM medium inside cd0-dev over QMP so
// users can swap installer/driver ISOs without rebooting a running Linux VM.
func tryHotSwapISO(ctx context.Context, sock, isoPath string) bool {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := qmp.Dial(qctx, "unix", sock)
	if err != nil {
		return false
	}
	defer conn.Close()

	_ = conn.Execute("blockdev-open-tray", map[string]any{"id": "cd0-dev", "force": true})
	_ = conn.Execute("blockdev-remove-medium", map[string]any{"id": "cd0-dev"})
	_ = conn.Execute("blockdev-del", map[string]any{"node-name": "cd0-live"})

	nodeName := fmt.Sprintf("cd0-live-%d", time.Now().UnixMilli())
	if err := conn.Execute("blockdev-add", map[string]any{
		"driver":    "raw",
		"node-name": nodeName,
		"read-only": true,
		"file": map[string]any{
			"driver":    "file",
			"filename":  isoPath,
			"read-only": true,
		},
	}); err != nil {
		return false
	}
	if err := conn.Execute("blockdev-insert-medium", map[string]any{
		"id":        "cd0-dev",
		"node-name": nodeName,
	}); err != nil {
		_ = conn.Execute("blockdev-del", map[string]any{"node-name": nodeName})
		return false
	}
	_ = conn.Execute("blockdev-close-tray", map[string]any{"id": "cd0-dev"})
	return true
}

// tryHotEjectISO live-ejects the medium from cd0-dev over QMP.
func tryHotEjectISO(ctx context.Context, sock string) bool {
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	conn, err := qmp.Dial(qctx, "unix", sock)
	if err != nil {
		return false
	}
	defer conn.Close()
	if err := conn.Execute("blockdev-open-tray", map[string]any{"id": "cd0-dev", "force": true}); err != nil {
		return false
	}
	if err := conn.Execute("blockdev-remove-medium", map[string]any{"id": "cd0-dev"}); err != nil {
		return false
	}
	return true
}

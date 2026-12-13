package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/qmp"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

func pauseVM(ctx context.Context, cfg *config.Config, prep *vmstart.Prep, name string) error {
	t0 := time.Now()
	d, release, err := vmstart.LockVM(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	defer release()

	var pid int
	if vms, lerr := prep.Client.List(ctx); lerr == nil {
		for _, vm := range vms {
			if vm.Name == name && vm.State == "running" && vm.PID != nil && *vm.PID > 0 {
				pid = *vm.PID
				break
			}
		}
	}
	if pid <= 0 {
		_ = reims.ClearPausedState(d.Directory)
		return i18n.NewCodedError(cfg.Locale, "E_VM_NOT_RUNNING", "err.vm_not_running", i18n.Vars{"name": name}, nil)
	}

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sockets := qmp.SocketPathCandidates(d.Directory, name, cfg.TempDir())
	if err := qmp.PauseCandidates(qctx, sockets); err != nil {
		return err
	}
	if err := reims.WritePausedState(d.Directory, pid); err != nil {
		return err
	}
	fmt.Printf("Paused %s in RAM (0%% CPU, %dms)\n", name, time.Since(t0).Milliseconds())
	return nil
}

func unpauseVM(ctx context.Context, cfg *config.Config, prep *vmstart.Prep, name string) error {
	t0 := time.Now()
	d, release, err := vmstart.LockVM(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	defer release()

	var pid int
	if vms, lerr := prep.Client.List(ctx); lerr == nil {
		for _, vm := range vms {
			if vm.Name == name && vm.State == "running" && vm.PID != nil && *vm.PID > 0 {
				pid = *vm.PID
				break
			}
		}
	}
	if pid <= 0 {
		_ = reims.ClearPausedState(d.Directory)
		return i18n.NewCodedError(cfg.Locale, "E_VM_NOT_RUNNING", "err.vm_not_running", i18n.Vars{"name": name}, nil)
	}

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sockets := qmp.SocketPathCandidates(d.Directory, name, cfg.TempDir())
	if err := qmp.ContCandidates(qctx, sockets); err != nil {
		return err
	}
	_ = reims.ClearPausedState(d.Directory)
	rep := host.Inspect(cfg.DataRoot)
	if line, _ := vmstart.ApplyVMAffinity(cfg.Locale, rep, d.Directory, cfg.AutoPinPCores, pid, d.CPUs, false); line != "" {
		fmt.Fprintln(os.Stderr, line)
	}
	fmt.Printf("Woke %s from RAM pause in %dms\n", name, time.Since(t0).Milliseconds())
	return nil
}

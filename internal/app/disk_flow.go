package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ResizeVMDisk expands a stopped VM's virtual disk via `qemu-img resize` and
// returns the macOS `diskutil` command needed to grow the APFS container inside
// the guest.
func (a *App) ResizeVMDisk(name, newSize string) (reims.DiskResizeResult, error) {
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		ad, ok := drv.(driver.ActionDriver)
		if !ok {
			return reims.DiskResizeResult{}, fmt.Errorf("driver %s does not support disk resize", drv.ID())
		}
		a.emitLog(name, fmt.Sprintf("Resizing disk for %s (%s)...", name, strings.TrimSpace(newSize)))
		if _, err := ad.InvokeAction(a.baseCtx(), name, "resize_disk", map[string]any{"size": strings.TrimSpace(newSize)}); err != nil {
			return reims.DiskResizeResult{}, err
		}
		a.emitLog(name, fmt.Sprintf("Resized disk for %s to %s", name, strings.TrimSpace(newSize)))
		a.wakePoll()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
		return reims.DiskResizeResult{GuestExpandCmd: "sudo growpart /dev/vda 1 && sudo resize2fs /dev/vda1"}, nil
	}
	loc := a.locale()
	cfgCopy := a.runtimeConfig()
	cfgCopy.Locale = loc
	active, err := rt.ResolveActive(&cfgCopy)
	if err != nil {
		return reims.DiskResizeResult{}, err
	}
	c := reims.NewClient(&cfgCopy, *active)
	ctx := a.baseCtx()

	d, release, err := vmstart.LockVM(ctx, c, name)
	if err != nil {
		return reims.DiskResizeResult{}, err
	}
	defer release()
	if a.isVMRunning(ctx, c, name, d) {
		return reims.DiskResizeResult{}, fmt.Errorf("stop %s before resizing its disk", name)
	}
	if a.isVMSuspended(d) {
		return reims.DiskResizeResult{}, fmt.Errorf("resume or discard suspend state for %s before resizing its disk", name)
	}
	diskPath := d.DiskPath()
	if diskPath == "" {
		return reims.DiskResizeResult{}, fmt.Errorf("VM %s has no disk path", name)
	}
	if reims.IsWindowsRawDevicePath(diskPath) {
		return reims.DiskResizeResult{}, fmt.Errorf("raw disk partitions cannot be resized here")
	}
	releaseDisk, err := c.LockDiskForWrite(ctx, name, diskPath)
	if err != nil {
		return reims.DiskResizeResult{}, err
	}
	defer releaseDisk()

	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, w, finishTask := a.ctlTaskWriterWithCancel("vm-disk-resize", name, cancel)
	a.emitLog(name, fmt.Sprintf("Resizing disk for %s (%s)...", name, strings.TrimSpace(newSize)))

	env := rt.BuildChildEnv(&cfgCopy, *active)
	res, err := reims.ResizeDisk(taskCtx, active.QemuImgPath(), env, diskPath, newSize, w, w)
	if err != nil {
		finishTask(err)
		a.emitLog(name, "Disk resize error: "+err.Error())
		return reims.DiskResizeResult{}, err
	}
	finishTask(nil)
	a.emitLog(name, fmt.Sprintf("Expanded disk for %s: %.0f GB -> %.0f GB (run diskutil inside macOS to expand APFS)",
		name, float64(res.OldVirtualBytes)/float64(1<<30), float64(res.NewVirtualBytes)/float64(1<<30)))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return res, nil
}

// CompactVMDisk rewrites a stopped VM's standalone qcow2 image into a freshly
// compacted sparse qcow2 file to reclaim unused/TRIMmed host disk space.
func (a *App) CompactVMDisk(name string) (reims.DiskCompactResult, error) {
	return a.runCompactVMDisk(name, reims.CompactDiskOptions{})
}

func (a *App) OptimizeVMDisk(name string) (reims.DiskCompactResult, error) {
	return a.runCompactVMDisk(name, reims.CompactDiskOptions{EnableExtendedL2: true})
}

func (a *App) runCompactVMDisk(name string, opts reims.CompactDiskOptions) (reims.DiskCompactResult, error) {
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		ad, ok := drv.(driver.ActionDriver)
		if !ok {
			return reims.DiskCompactResult{}, fmt.Errorf("driver %s does not support disk compact", drv.ID())
		}
		a.emitLog(name, "Compacting qcow2 disk to reclaim unused space...")
		raw, err := ad.InvokeAction(a.baseCtx(), name, "compact_disk", nil)
		if err != nil {
			return reims.DiskCompactResult{}, err
		}
		var res reims.DiskCompactResult
		if m, ok := raw.(map[string]any); ok {
			if b, ok := m["before_bytes"].(int64); ok && b > 0 {
				res.BeforeBytes = uint64(b)
			}
			if b, ok := m["after_bytes"].(int64); ok && b > 0 {
				res.AfterBytes = uint64(b)
			}
			if res.BeforeBytes > res.AfterBytes {
				res.ReclaimedBytes = res.BeforeBytes - res.AfterBytes
			}
		}
		a.emitLog(name, fmt.Sprintf("Compacted disk for %s: %.2f GB -> %.2f GB", name, float64(res.BeforeBytes)/float64(1<<30), float64(res.AfterBytes)/float64(1<<30)))
		a.wakePoll()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
		return res, nil
	}
	loc := a.locale()
	cfgCopy := a.runtimeConfig()
	cfgCopy.Locale = loc
	active, err := rt.ResolveActive(&cfgCopy)
	if err != nil {
		return reims.DiskCompactResult{}, err
	}
	c := reims.NewClient(&cfgCopy, *active)
	ctx := a.baseCtx()

	d, release, err := vmstart.LockVM(ctx, c, name)
	if err != nil {
		return reims.DiskCompactResult{}, err
	}
	defer release()
	if a.isVMRunning(ctx, c, name, d) {
		return reims.DiskCompactResult{}, fmt.Errorf("stop %s before rewriting its disk", name)
	}
	if a.isVMSuspended(d) {
		return reims.DiskCompactResult{}, fmt.Errorf("resume or discard suspend state for %s before rewriting its disk", name)
	}
	diskPath := d.DiskPath()
	if diskPath == "" {
		return reims.DiskCompactResult{}, fmt.Errorf("VM %s has no disk path", name)
	}
	if reims.IsWindowsRawDevicePath(diskPath) {
		return reims.DiskCompactResult{}, fmt.Errorf("raw disk partitions cannot be compacted")
	}
	releaseDisk, err := c.LockDiskForWrite(ctx, name, diskPath)
	if err != nil {
		return reims.DiskCompactResult{}, err
	}
	defer releaseDisk()

	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	taskKind := "vm-disk-compact"
	message := "Compacting qcow2 disk to reclaim unused space"
	if opts.EnableExtendedL2 {
		taskKind = "vm-disk-optimize"
		message = "Optimizing qcow2 disk with extended L2 subclusters"
	}
	_, w, finishTask := a.ctlTaskWriterWithCancel(taskKind, name, cancel)
	a.emitLog(name, message+"...")

	env := rt.BuildChildEnv(&cfgCopy, *active)
	res, err := reims.CompactDiskWithOptions(taskCtx, active.QemuImgPath(), env, diskPath, opts, w, w)
	if err != nil {
		finishTask(err)
		a.emitLog(name, "Disk rewrite error: "+err.Error())
		return reims.DiskCompactResult{}, err
	}
	finishTask(nil)
	a.emitLog(name, fmt.Sprintf("Rewrote disk for %s: %.2f GB -> %.2f GB (reclaimed %.2f GB, extended L2: %t)",
		name,
		float64(res.BeforeBytes)/float64(1<<30),
		float64(res.AfterBytes)/float64(1<<30),
		float64(res.ReclaimedBytes)/float64(1<<30), res.ExtendedL2Enabled))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return res, nil
}

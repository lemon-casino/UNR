//go:build windows

package host

import (
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	procGetSystemTimes = kernel32.NewProc("GetSystemTimes")

	cpuModelOnce  sync.Once
	cpuModelCache string
)

func filetimeToU64(ft syscall.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// SampleHostCPU snapshots Windows global idle, kernel, and user CPU times.
func SampleHostCPU() (HostCPUSample, error) {
	var idleFT, kernelFT, userFT syscall.Filetime
	r, _, err := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idleFT)),
		uintptr(unsafe.Pointer(&kernelFT)),
		uintptr(unsafe.Pointer(&userFT)),
	)
	if r == 0 {
		return HostCPUSample{}, err
	}
	return HostCPUSample{
		Idle:      filetimeToU64(idleFT),
		Kernel:    filetimeToU64(kernelFT),
		User:      filetimeToU64(userFT),
		SampledAt: time.Now(),
	}, nil
}

// ReadCPUModelName reads the processor marketing string from the Windows registry
// without invoking WMI or spawning external processes.
func ReadCPUModelName() string {
	cpuModelOnce.Do(func() {
		subKey, err := syscall.UTF16PtrFromString(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`)
		if err != nil {
			return
		}
		var hKey uintptr
		r, _, _ := procRegOpenKeyExW.Call(
			uintptr(hkeyLocalMachine),
			uintptr(unsafe.Pointer(subKey)),
			0,
			uintptr(keyRead),
			uintptr(unsafe.Pointer(&hKey)),
		)
		if r != 0 || hKey == 0 {
			return
		}
		defer procRegCloseKey.Call(hKey)

		valName, err := syscall.UTF16PtrFromString("ProcessorNameString")
		if err != nil {
			return
		}
		var valType uint32
		var buf [256]uint16
		bufBytes := uint32(len(buf) * 2)
		r, _, _ = procRegQueryValueExW.Call(
			hKey,
			uintptr(unsafe.Pointer(valName)),
			0,
			uintptr(unsafe.Pointer(&valType)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&bufBytes)),
		)
		if r != 0 || (valType != regSZ && valType != regExpandSZ) {
			return
		}
		s := syscall.UTF16ToString(buf[:])
		cpuModelCache = strings.Join(strings.Fields(s), " ")
	})
	return cpuModelCache
}

// SampleHostMemory snapshots live physical RAM and commit charge headroom.
func SampleHostMemory() HostMemoryLive {
	var out HostMemoryLive
	if totalGB, availGB, ok := probeMemoryGB(); ok {
		out.TotalRAMGB = totalGB
		out.AvailRAMGB = availGB
	}
	if ms, ok := memoryStatus(); ok {
		out.MemoryLoadPct = int(ms.MemoryLoad)
	}
	if limitGB, availGB, _, ok := probeCommitGB(); ok {
		out.CommitLimitGB = limitGB
		out.CommitAvailGB = availGB
	}
	return out
}

// SampleDiskSpace returns total and available GiB plus used percentage for path's volume.
func SampleDiskSpace(path string) DiskSpaceLive {
	if strings.TrimSpace(path) == "" {
		return DiskSpaceLive{}
	}
	vol := filepath.VolumeName(path)
	if vol != "" {
		path = vol + `\`
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return DiskSpaceLive{}
	}
	var freeBytesAvail, totalBytes, totalFree uint64
	r, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeBytesAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r == 0 || totalBytes == 0 {
		return DiskSpaceLive{}
	}
	const gib = 1024 * 1024 * 1024
	totalGB := float64(totalBytes) / gib
	freeGB := float64(freeBytesAvail) / gib
	usedPct := float64(totalBytes-freeBytesAvail) * 100.0 / float64(totalBytes)
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	return DiskSpaceLive{
		TotalGB: totalGB,
		FreeGB:  freeGB,
		UsedPct: usedPct,
	}
}

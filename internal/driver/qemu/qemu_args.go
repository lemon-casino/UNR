package qemu

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// LaunchSpec is the fully resolved QEMU invocation for one non-macOS VM start.
type LaunchSpec struct {
	Args              []string
	Env               map[string]string
	QMPSocket         string
	RebootQMPSocket   string
	EffectiveGraphics string
	Warnings          []string
}

// HasNVIDIAGPU reports whether hostRep includes a discrete/active NVIDIA GPU.
func HasNVIDIAGPU(rep host.Report) bool {
	for _, g := range rep.GPUs {
		vid := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(g.VendorID), "0x"))
		if vid == "10de" || strings.Contains(strings.ToLower(g.Name), "nvidia") {
			return true
		}
	}
	return false
}

// BuildLaunchSpec constructs the QEMU command line and environment overrides
// for vmCfg under profile using rtInstalled on the current host OS.
func BuildLaunchSpec(cfg *config.Config, profile OSProfile, rtInstalled rt.Installed, vmDir string, vmCfg VMConfig, hostRep host.Report) (LaunchSpec, error) {
	return buildLaunchSpecForOS(goruntime.GOOS, cfg, profile, rtInstalled, vmDir, vmCfg, hostRep)
}

func resolveLinuxAudiodev() string {
	if strings.TrimSpace(os.Getenv("PULSE_SERVER")) != "" {
		return "pa,id=snd0,out.frequency=48000"
	}
	if xdgRuntime := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdgRuntime != "" {
		if _, err := os.Stat(filepath.Join(xdgRuntime, "pulse", "native")); err == nil {
			return "pa,id=snd0,out.frequency=48000"
		}
	}
	if uid := os.Getuid(); uid >= 0 {
		if _, err := os.Stat(filepath.Join("/run/user", strconv.Itoa(uid), "pulse", "native")); err == nil {
			return "pa,id=snd0,out.frequency=48000"
		}
	}
	if _, err := os.Stat("/dev/snd"); err == nil {
		return "alsa,id=snd0,out.frequency=48000"
	}
	return "none,id=snd0"
}

func buildLaunchSpecForOS(goos string, cfg *config.Config, profile OSProfile, rtInstalled rt.Installed, vmDir string, vmCfg VMConfig, hostRep host.Report) (LaunchSpec, error) {
	isLinuxHost := strings.EqualFold(strings.TrimSpace(goos), "linux")
	spec := LaunchSpec{
		Env: map[string]string{},
	}

	diskPath := vmCfg.DiskPath(vmDir)
	if _, err := os.Stat(diskPath); err != nil {
		return spec, fmt.Errorf("VM disk missing (%s): %w", diskPath, err)
	}

	cpus := vmCfg.CPUs
	if cpus <= 0 {
		cpus = profile.DefaultCPUs
	}
	mem := strings.TrimSpace(vmCfg.Memory)
	if mem == "" {
		mem = profile.DefaultMemory
	}
	fw := strings.ToLower(strings.TrimSpace(vmCfg.Firmware))
	if fw == "" {
		fw = profile.DefaultFirmware
	}
	gfx := strings.ToLower(strings.TrimSpace(vmCfg.Graphics))
	if gfx == "" {
		gfx = profile.DefaultGraphics
	}
	hostmem := strings.TrimSpace(vmCfg.HostMem)
	if hostmem == "" {
		hostmem = profile.DefaultHostMem
	}

	// Machine + hardware hypervisor acceleration (KVM on Linux, WHPX on Windows).
	machine := "q35,accel=whpx"
	if isLinuxHost {
		machine = "q35,accel=kvm"
	} else if !hostRep.NeedsColdRebootWorkaround &&
		hostRep.WHPXCaps.KernelIrqchipAvailable &&
		!hostRep.WHPXCaps.NestedVirtProperty &&
		!rtInstalled.Manifest.HasCapability("nested-virt-nonfatal") {
		machine += ",kernel-irqchip=off"
		spec.Warnings = append(spec.Warnings, "WHPX nested-virt property unavailable; enabling kernel-irqchip=off")
	}

	args := []string{
		"-name", vmCfg.Name,
		"-L", rtInstalled.QemuShareDir(),
		"-machine", machine,
		"-cpu", "host",
		"-smp", fmt.Sprintf("%d", cpus),
		"-m", mem,
	}

	// Firmware: UEFI uses split pflash (edk2-x86_64-code.fd is NOT compatible with -bios).
	if fw == "uefi" {
		codePath := rtInstalled.OVMFCodePath()
		if _, err := os.Stat(codePath); err != nil {
			return spec, fmt.Errorf("UEFI firmware missing in runtime (%s): %w", codePath, err)
		}
		args = append(args, "-drive", fmt.Sprintf("if=pflash,format=raw,readonly=on,file=%s", escapeQemuValue(codePath)))
		// Attach persistent per-VM efivars.fd when the runtime ships a vars template.
		varsSrc := rtInstalled.OVMFVarsPath()
		if _, err := os.Stat(varsSrc); err == nil {
			varsDst := filepath.Join(vmDir, efiVarsFile)
			if _, statErr := os.Stat(varsDst); os.IsNotExist(statErr) {
				if copyErr := copyFile(varsSrc, varsDst); copyErr != nil {
					return spec, fmt.Errorf("init efivars.fd: %w", copyErr)
				}
			}
			args = append(args, "-drive", fmt.Sprintf("if=pflash,format=raw,file=%s", escapeQemuValue(varsDst)))
		}
	}

	// Graphics selection with runtime capability checks and graceful fallback.
	effectiveGfx := gfx
	switch gfx {
	case "venus":
		if !rtInstalled.Manifest.HasCapability("virtio-gpu-venus") {
			if rtInstalled.Manifest.HasCapability("virtio-gpu-virgl") {
				effectiveGfx = "virgl"
				spec.Warnings = append(spec.Warnings, "runtime does not advertise virtio-gpu-venus; falling back to virgl")
			} else {
				effectiveGfx = "safe2d"
				spec.Warnings = append(spec.Warnings, "runtime does not advertise 3D VirtIO-GPU; falling back to safe2d")
			}
		}
	case "virgl":
		if !rtInstalled.Manifest.HasCapability("virtio-gpu-virgl") {
			effectiveGfx = "safe2d"
			spec.Warnings = append(spec.Warnings, "runtime does not advertise virtio-gpu-virgl; falling back to safe2d")
		}
	case "safe2d":
		effectiveGfx = "safe2d"
	default:
		effectiveGfx = "safe2d"
	}
	spec.EffectiveGraphics = effectiveGfx

	args = append(args, "-vga", "none")
	vgaExtra := ""
	resW, resH, _, rerr := ParseResolution(vmCfg.Resolution)
	if rerr != nil || resW <= 0 || resH <= 0 {
		resW, resH = resolveDefaultResolution(hostRep, vmCfg.Borderless)
	}
	if resW > 0 && resH > 0 {
		vgaExtra += fmt.Sprintf(",xres=%d,yres=%d", resW, resH)
	}
	if vmCfg.Displays > 1 {
		n := vmCfg.Displays
		if n > 4 {
			n = 4
		}
		vgaExtra += fmt.Sprintf(",max_outputs=%d", n)
	}
	// Run SDL2/sdl2-compat in Per-Monitor V2 DPI mode on Windows so 125%/150%/200%
	// host scaling does not virtualize fullscreen windows to odd/blurry logical
	// resolutions (e.g. 2560x1440 @ 150% -> 1707x960) or clip right/bottom edges.
	if !isLinuxHost && strings.TrimSpace(os.Getenv("SDL_WINDOWS_DPI_AWARENESS")) == "" {
		spec.Env["SDL_WINDOWS_DPI_AWARENESS"] = "permonitorv2"
	}
	// Keep virtio-vga-gl / virtio-vga across both UEFI and Legacy BIOS:
	// pure virtio-gpu-gl-pci causes OVMF's VirtioGpuDxe to initialize GL scanout
	// before SDL's OpenGL context is bound on Windows qemu-virtio, crashing QEMU
	// with 0xc0000005 (BEX64 null call). virtio-vga-gl boots OVMF cleanly over VGA
	// and hands off to VirtIO-GPU 3D (Venus/VirGL) once the guest kernel loads.
	switch effectiveGfx {
	case "venus":
		args = append(args,
			"-device", fmt.Sprintf("virtio-vga-gl,blob=on,hostmem=%s,venus=on%s", hostmem, vgaExtra),
			"-display", "sdl,gl=on",
		)
		// Phase 0 real-host verified NVIDIA Wayland fix: disable winq-emu's
		// synthetic dma-buf shim on NVIDIA hosts so GNOME/Mutter Wayland does
		// not deadlock while still using zero-copy GL_EXT_memory_object_win32.
		if !isLinuxHost && (profile.OSKind == "linux" || profile.OSKind == "android") && HasNVIDIAGPU(hostRep) && !strings.EqualFold(os.Getenv("LEMON_UNR_WINQ_DMABUF_SHIM"), "on") {
			spec.Env["WINQ_DMABUF_SHIM_OFF"] = "1"
		}
	case "virgl":
		args = append(args,
			"-device", "virtio-vga-gl"+vgaExtra,
			"-display", "sdl,gl=on",
		)
	default:
		args = append(args,
			"-device", "virtio-vga"+vgaExtra,
			"-display", "sdl",
		)
	}
	if vmCfg.Borderless {
		args = append(args, "-full-screen")
	}

	// Input devices on a multi-port USB 3.0 xHCI controller (leaves free ports
	// for boot-time and live QMP hot-plug of the LEMONTOOLS Guest Tools image).
	args = append(args, "-device", "qemu-xhci,id=xhci", "-device", "usb-kbd")
	if profile.UseVirtioTablet {
		args = append(args, "-device", "virtio-tablet-pci")
	} else {
		args = append(args, "-device", "usb-tablet")
	}

	// Clipboard via qemu-vdagent.
	if vmCfg.Clipboard && (rtInstalled.Manifest.HasCapability("win32-clipboard") || rtInstalled.Manifest.HasCapability("qemu-vdagent")) {
		args = append(args,
			"-device", "virtio-serial-pci",
			"-chardev", "qemu-vdagent,id=ch1,name=vdagent,clipboard=on",
			"-device", "virtserialport,chardev=ch1,id=ch1,name=com.redhat.spice.0",
		)
	}

	// Audio via virtio-sound-pci at 48 kHz (DirectSound on Windows; PipeWire/PulseAudio
	// or ALSA on Linux, falling back to none on headless servers).
	if vmCfg.Audio {
		audiodev := "dsound,id=snd0,out.frequency=48000"
		if isLinuxHost {
			audiodev = resolveLinuxAudiodev()
		}
		args = append(args,
			"-audiodev", audiodev,
			"-device", "virtio-sound-pci,audiodev=snd0",
		)
	}

	// Networking: NAT (SLIRP + optional SSH forward), Npcap Bridge (AF_UNIX stream +
	// isolated Guest Tools management NIC), or Off.
	tmpDir := ""
	if cfg != nil {
		tmpDir = cfg.TempDir()
	}
	switch vmCfg.EffectiveNetworkMode() {
	case "bridge":
		bridgeSock := reims.VMUnixSocketPath(vmDir, tmpDir, vmCfg.Name, "bridge.sock")
		mac, merr := NormalizeMAC(vmCfg.MACAddress)
		if merr != nil || mac == "" {
			h := sha256.Sum256([]byte("bridge|" + vmDir + "|" + vmCfg.Name))
			mac = fmt.Sprintf("52:54:00:%02x:%02x:%02x", h[0], h[1], h[2])
		}
		args = append(args,
			"-netdev", fmt.Sprintf("stream,id=%s,server=off,addr.type=unix,addr.path=%s,reconnect-ms=1000", reims.PacketBridgeID, escapeQemuValue(bridgeSock)),
			"-device", fmt.Sprintf("virtio-net-pci,netdev=%s,id=net0,mac=%s", reims.PacketBridgeID, mac),
		)
		if gtCfg, ok := guesttools.ReadVMConfig(vmDir); ok && gtCfg.ManagementOutSock != "" && gtCfg.ManagementInSock != "" {
			mh := sha256.Sum256([]byte(strings.ToLower(strings.ReplaceAll(vmDir, "/", `\`))))
			mgmtMAC := fmt.Sprintf("02:%02x:%02x:%02x:%02x:%02x", mh[0], mh[1], mh[2], mh[3], mh[4])
			args = append(args,
				"-netdev", "user,id=reimstools-net,ipv6=off",
				"-device", "virtio-net-pci,id=reimstools-nic,netdev=reimstools-net,mac="+mgmtMAC,
				"-chardev", fmt.Sprintf("socket,id=reimstools-out,path=%s,reconnect-ms=1000", escapeQemuValue(gtCfg.ManagementOutSock)),
				"-chardev", fmt.Sprintf("socket,id=reimstools-in,path=%s,reconnect-ms=1000", escapeQemuValue(gtCfg.ManagementInSock)),
				"-object", "filter-redirector,id=reimstools-filter,netdev=reimstools-net,queue=tx,outdev=reimstools-out,indev=reimstools-in",
			)
		}
	case "nat":
		netdev := "user,id=net0"
		if vmCfg.SSHPort > 0 {
			netdev += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:22", vmCfg.SSHPort)
		}
		if vmCfg.ADBPort > 0 {
			netdev += fmt.Sprintf(",hostfwd=tcp:127.0.0.1:%d-:5555", vmCfg.ADBPort)
		}
		nic := "virtio-net-pci,netdev=net0"
		if mac, merr := NormalizeMAC(vmCfg.MACAddress); merr == nil && mac != "" {
			nic += ",mac=" + mac
		}
		args = append(args, "-netdev", netdev, "-device", nic)
	default:
		args = append(args, "-nic", "none")
	}

	// Storage: attach ISO first (bootindex=1) when present, else primary disk boots first.
	hasISO := false
	isoPath := strings.TrimSpace(vmCfg.ISOPath)
	if isoPath != "" {
		if _, err := os.Stat(isoPath); err == nil {
			hasISO = true
		} else {
			spec.Warnings = append(spec.Warnings, fmt.Sprintf("configured ISO not found (%s); skipping CD-ROM attach", isoPath))
		}
	}

	hdBootIndex := 1
	if hasISO {
		hdBootIndex = 2
	}
	diskFmt := inferDiskFormat(diskPath)
	diskDrive := fmt.Sprintf("if=none,id=hd0,format=%s,file=%s", diskFmt, escapeQemuValue(diskPath))
	switch strings.ToLower(strings.TrimSpace(vmCfg.DiskCache)) {
	case "writeback":
		diskDrive += ",cache=writeback"
	case "none":
		if rtInstalled.Manifest.HasCapability("win32-native-aio") || rtInstalled.Manifest.HasCapability("linux-native-aio") {
			diskDrive += ",cache=none,aio=native"
		} else {
			diskDrive += ",cache=none"
		}
	case "unsafe":
		diskDrive += ",cache=unsafe"
	}
	args = append(args,
		"-object", "iothread,id=io0",
		"-drive", diskDrive,
		"-device", fmt.Sprintf("virtio-blk-pci,drive=hd0,bootindex=%d,iothread=io0", hdBootIndex),
	)
	if hasISO {
		args = append(args,
			"-drive", fmt.Sprintf("if=none,id=cd0,media=cdrom,readonly=on,file=%s", escapeQemuValue(isoPath)),
			"-device", "ide-cd,bus=ide.0,id=cd0-dev,drive=cd0,bootindex=1",
		)
	} else {
		// Keep an empty Q35 AHCI tray ready for live QMP ISO hot-insert.
		args = append(args, "-device", "ide-cd,bus=ide.0,id=cd0-dev")
	}

	if ciPath := vmCfg.CloudInitPath(vmDir); ciPath != "" {
		if _, err := os.Stat(ciPath); err == nil {
			args = append(args,
				"-drive", fmt.Sprintf("if=none,id=cidata,media=cdrom,readonly=on,file=%s", escapeQemuValue(ciPath)),
				"-device", "ide-cd,bus=ide.1,drive=cidata",
			)
		}
	}

	if toolsISO := strings.TrimSpace(vmCfg.GuestToolsISO); toolsISO != "" {
		if _, err := os.Stat(toolsISO); err == nil {
			args = append(args,
				"-drive", fmt.Sprintf("if=none,id=lemontools,media=cdrom,readonly=on,file=%s", escapeQemuValue(toolsISO)),
				"-device", "usb-storage,drive=lemontools,id=lemontools-usb,removable=on",
			)
		}
	}

	// QMP AF_UNIX control socket.
	qmpSock := QMPSocketPath(vmDir, tmpDir, vmCfg.Name)
	spec.QMPSocket = qmpSock
	args = append(args, "-qmp", fmt.Sprintf("unix:%s,server=on,wait=off", escapeQemuValue(qmpSock)))
	// Windows 10 WHPX lacks WHvResetPartition: use -no-reboot plus a dedicated
	// QMP monitor socket so Lemon-UNR can detect guest-reset and cold-restart.
	if hostRep.NeedsColdRebootWorkaround {
		rebootSock := qmp.RebootSocketPath(vmDir, tmpDir, vmCfg.Name)
		spec.RebootQMPSocket = rebootSock
		args = append(args, "-no-reboot", "-qmp", fmt.Sprintf("unix:%s,server=on,wait=off", escapeQemuValue(rebootSock)))
	}
	args = append(args, "-boot", "menu=on")

	// User-supplied extra args.
	if extra := strings.TrimSpace(vmCfg.ExtraArgs); extra != "" {
		args = append(args, qmp.SplitArgs(extra)...)
	}

	spec.Args = args
	return spec, nil
}

// inferDiskFormat returns the QEMU block driver format based on filename extension.
func inferDiskFormat(path string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".raw", ".img":
		return "raw"
	case ".vmdk":
		return "vmdk"
	case ".vhdx":
		return "vhdx"
	case ".vdi":
		return "vdi"
	default:
		return "qcow2"
	}
}

// escapeQemuValue escapes commas inside QEMU key=value option parameters by
// doubling them, per QEMU's QemuOpts grammar.
func escapeQemuValue(v string) string {
	return strings.ReplaceAll(v, ",", ",,")
}

// resolveDefaultResolution computes an automatic VirtIO-GPU xres/yres when the
// user left Resolution empty ("Default"):
//   - Borderless fullscreen: match the primary host monitor's native physical
//     pixels, because QEMU's `-full-screen` creates SDL_WINDOW_FULLSCREEN_DESKTOP
//     before the guest DRM driver loads and never sends an initial resize event.
//   - Windowed HiDPI (>100% scale): scale the 1280x800 baseline by ScalePct
//     (clamped inside the work area) so Per-Monitor V2 windows stay comfortable
//     and sharp at 1:1 native pixels instead of shrinking on 2.5K/4K screens.
func resolveDefaultResolution(hostRep host.Report, borderless bool) (int, int) {
	d := hostRep.PrimaryDisplay
	if d == nil {
		d = host.PrimaryDisplayOf(hostRep.Displays)
	}
	if d == nil || d.Width <= 0 || d.Height <= 0 {
		return 0, 0
	}
	clampEven := func(v, lo, hi int) int {
		if v < lo {
			v = lo
		}
		if v > hi {
			v = hi
		}
		return v &^ 1
	}
	if borderless {
		return clampEven(d.Width, 640, 7680), clampEven(d.Height, 480, 4320)
	}
	if d.ScalePct <= 100 {
		return 0, 0
	}
	workW, workH := d.WorkWidth, d.WorkHeight
	if workW <= 0 || workH <= 0 {
		workW, workH = d.Width, d.Height-72
	}
	maxW := workW - 80
	maxH := workH - 96
	if maxW < 640 || maxH < 480 {
		return 0, 0
	}
	w := (1280*d.ScalePct + 50) / 100
	h := (800*d.ScalePct + 50) / 100
	if w > maxW || h > maxH {
		scaleW := float64(maxW) / float64(w)
		scaleH := float64(maxH) / float64(h)
		scale := scaleW
		if scaleH < scale {
			scale = scaleH
		}
		w = int(float64(w) * scale)
		h = int(float64(h) * scale)
	}
	return clampEven(w, 640, 7680), clampEven(h, 480, 4320)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	return os.Rename(tmp, dst)
}

//go:build linux

package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type linuxDRMGPU struct {
	card     string
	pciSlot  string
	vendorID string
	deviceID string
	driver   string
	name     string
	kind     GPUKind
}

type linuxVulkanICD struct {
	jsonPath   string
	libPath    string
	apiVersion string
	vendorHint string // "10de", "1002", "8086", "virtual", ""
}

// ProbeVulkanGPUs discovers Linux DRM PCI GPUs and installed Vulkan ICD manifests.
func ProbeVulkanGPUs() []GPUInfo {
	drmGPUs := probeLinuxDRMGPUs()
	icds := probeLinuxVulkanICDs()
	vkSummaryNames := probeLspciNames()

	for i := range drmGPUs {
		if drmGPUs[i].name == "" {
			if n := vkSummaryNames[drmGPUs[i].pciSlot]; n != "" {
				drmGPUs[i].name = n
			} else {
				drmGPUs[i].name = fallbackLinuxGPUName(drmGPUs[i].vendorID, drmGPUs[i].deviceID, drmGPUs[i].driver)
			}
		}
		drmGPUs[i].kind = classifyLinuxDRMGPU(drmGPUs[i].vendorID, drmGPUs[i].name, len(drmGPUs))
	}

	var out []GPUInfo
	usedICD := make(map[string]bool)

	for _, d := range drmGPUs {
		var matched *linuxVulkanICD
		for i := range icds {
			if icds[i].vendorHint == d.vendorID {
				matched = &icds[i]
				usedICD[icds[i].jsonPath] = true
				break
			}
		}
		g := GPUInfo{
			Name:     d.name,
			Kind:     d.kind,
			VendorID: d.vendorID,
			DeviceID: d.deviceID,
		}
		if matched != nil {
			g.VulkanICD = matched.jsonPath
			verStr := matched.apiVersion
			if verStr == "" {
				verStr = "1.3.0"
			}
			apiVer := parseVulkanVersionString(verStr)
			g.VulkanVersion = FormatVulkanVersion(apiVer)
			if g.Kind == GPUVirtual {
				g.Compat = GPUCompatUnsupported
				g.CompatCode = "virtual_adapter"
			} else if apiVer != 0 && !vulkanSupports13(apiVer) {
				g.Compat = GPUCompatUnsupported
				g.CompatCode = "vulkan_too_old"
				g.CompatDetail = g.VulkanVersion
			} else {
				g.Compat = GPUCompatSupported
				g.CompatCode = "ok"
			}
		} else {
			g.Compat = GPUCompatUnknown
			g.CompatCode = "vulkan_unprobed"
		}
		out = append(out, g)
	}

	// Include standalone Vulkan ICDs when no DRM card matched (e.g. container/passthrough/Lavapipe).
	for _, icd := range icds {
		if usedICD[icd.jsonPath] {
			continue
		}
		if len(drmGPUs) > 0 && icd.vendorHint != "" && icd.vendorHint != "virtual" {
			// Skip unused vendor ICDs (e.g. intel_icd.json installed via mesa-vulkan-drivers on an AMD-only PC).
			hasVendor := false
			for _, d := range drmGPUs {
				if d.vendorID == icd.vendorHint {
					hasVendor = true
					break
				}
			}
			if !hasVendor {
				continue
			}
		}
		name := filepath.Base(icd.jsonPath)
		kind := GPUUnknown
		compat := GPUCompatSupported
		compatCode := "ok"
		switch icd.vendorHint {
		case "virtual":
			name = "Mesa Lavapipe (Software Vulkan)"
			kind = GPUVirtual
			compat = GPUCompatUnsupported
			compatCode = "vulkan_cpu"
		case "10de":
			name = "NVIDIA Vulkan GPU"
			kind = GPUDiscrete
		case "1002":
			name = "AMD Radeon Vulkan GPU (Mesa RADV)"
			kind = GPUDiscrete
		case "8086":
			name = "Intel Graphics (Mesa ANV)"
			kind = GPUIntegrated
		}
		verStr := icd.apiVersion
		if verStr == "" {
			verStr = "1.3.0"
		}
		apiVer := parseVulkanVersionString(verStr)
		if kind != GPUVirtual && apiVer != 0 && !vulkanSupports13(apiVer) {
			compat = GPUCompatUnsupported
			compatCode = "vulkan_too_old"
		}
		out = append(out, GPUInfo{
			Name:          name,
			VulkanICD:     icd.jsonPath,
			Kind:          kind,
			VendorID:       strings.TrimSuffix(icd.vendorHint, "virtual"),
			VulkanVersion: FormatVulkanVersion(apiVer),
			Compat:        compat,
			CompatCode:    compatCode,
		})
	}

	return out
}

func probeLinuxDRMGPUs() []linuxDRMGPU {
	matches, err := filepath.Glob("/sys/class/drm/card[0-9]*")
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	seenSlot := make(map[string]bool)
	var out []linuxDRMGPU
	for _, cardPath := range matches {
		base := filepath.Base(cardPath)
		if strings.Contains(base, "-") {
			// Connector directory like card0-DP-1.
			continue
		}
		devDir := filepath.Join(cardPath, "device")
		venBytes, verr := os.ReadFile(filepath.Join(devDir, "vendor"))
		devBytes, derr := os.ReadFile(filepath.Join(devDir, "device"))
		if verr != nil || derr != nil {
			continue
		}
		ven := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(string(venBytes)), "0x"))
		dev := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(string(devBytes)), "0x"))
		var slot, drv string
		if uevent, uerr := os.ReadFile(filepath.Join(devDir, "uevent")); uerr == nil {
			for _, line := range strings.Split(string(uevent), "\n") {
				if v, ok := strings.CutPrefix(line, "PCI_SLOT_NAME="); ok {
					slot = strings.TrimSpace(v)
				} else if v, ok := strings.CutPrefix(line, "DRIVER="); ok {
					drv = strings.TrimSpace(v)
				}
			}
		}
		if slot != "" {
			if seenSlot[slot] {
				continue
			}
			seenSlot[slot] = true
		}
		out = append(out, linuxDRMGPU{
			card:     base,
			pciSlot:  slot,
			vendorID: ven,
			deviceID: dev,
			driver:   drv,
		})
	}
	return out
}

var reLspciVGA = regexp.MustCompile(`^([0-9a-fA-F:.]+)\s+(?:VGA compatible controller|3D controller|Display controller)[^:]*:\s+(.+)$`)

func probeLspciNames() map[string]string {
	out := make(map[string]string)
	lspci, err := exec.LookPath("lspci")
	if err != nil {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	raw, err := exec.CommandContext(ctx, lspci, "-D").Output()
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if m := reLspciVGA.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 3 {
			out[strings.ToLower(m[1])] = strings.TrimSpace(m[2])
		}
	}
	return out
}

func fallbackLinuxGPUName(vendorID, deviceID, driver string) string {
	switch vendorID {
	case "10de":
		return fmt.Sprintf("NVIDIA GPU (%s:%s)", vendorID, deviceID)
	case "1002":
		return fmt.Sprintf("AMD Radeon GPU (%s:%s)", vendorID, deviceID)
	case "8086":
		return fmt.Sprintf("Intel Graphics (%s:%s)", vendorID, deviceID)
	default:
		if driver != "" {
			return fmt.Sprintf("Linux DRM GPU (%s %s:%s)", driver, vendorID, deviceID)
		}
		return fmt.Sprintf("Linux DRM GPU (%s:%s)", vendorID, deviceID)
	}
}

func classifyLinuxDRMGPU(vendorID, name string, totalGPUs int) GPUKind {
	if k := ClassifyGPU(name); k != GPUUnknown {
		return k
	}
	switch vendorID {
	case "10de":
		return GPUDiscrete
	case "8086":
		return GPUIntegrated
	case "1002":
		if totalGPUs > 1 {
			return GPUIntegrated
		}
		return GPUDiscrete
	case "1af4", "1234", "15ad": // virtio, bochs/qemu, vmware
		return GPUVirtual
	default:
		return GPUUnknown
	}
}

func probeLinuxVulkanICDs() []linuxVulkanICD {
	var files []string
	for _, envKey := range []string{"VK_DRIVER_FILES", "VK_ICD_FILENAMES"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			for _, p := range filepath.SplitList(v) {
				if p != "" {
					files = append(files, p)
				}
			}
		}
	}
	if len(files) == 0 {
		dirs := []string{
			"/etc/vulkan/icd.d",
			"/usr/share/vulkan/icd.d",
			"/usr/local/share/vulkan/icd.d",
			"/run/opengl-driver/share/vulkan/icd.d",
		}
		if xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdgData != "" {
			dirs = append([]string{filepath.Join(xdgData, "vulkan", "icd.d")}, dirs...)
		} else if home, err := os.UserHomeDir(); err == nil {
			dirs = append([]string{filepath.Join(home, ".local", "share", "vulkan", "icd.d")}, dirs...)
		}
		for _, d := range dirs {
			matches, _ := filepath.Glob(filepath.Join(d, "*.json"))
			sort.Strings(matches)
			files = append(files, matches...)
		}
	}

	seen := make(map[string]bool)
	var out []linuxVulkanICD
	for _, f := range files {
		if seen[f] {
			continue
		}
		lowBase := strings.ToLower(filepath.Base(f))
		// Skip 32-bit i686 ICDs on x86_64 hosts.
		if strings.Contains(lowBase, "i686") || strings.Contains(lowBase, ".i386.") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		libPath, apiVer, ok := parseLinuxVulkanICDManifest(raw)
		if !ok || !linuxVulkanLibExists(filepath.Dir(f), libPath) {
			continue
		}
		seen[f] = true
		out = append(out, linuxVulkanICD{
			jsonPath:   f,
			libPath:    libPath,
			apiVersion: apiVer,
			vendorHint: inferLinuxICDVendor(lowBase, strings.ToLower(libPath)),
		})
	}
	return out
}

func linuxVulkanLibExists(manifestDir, libPath string) bool {
	if filepath.IsAbs(libPath) {
		_, err := os.Stat(libPath)
		return err == nil
	}
	if strings.ContainsRune(libPath, '/') {
		_, err := os.Stat(filepath.Join(manifestDir, libPath))
		return err == nil
	}
	for _, dir := range []string{
		"/usr/lib/x86_64-linux-gnu",
		"/lib/x86_64-linux-gnu",
		"/usr/lib64",
		"/lib64",
		"/usr/lib",
		"/usr/local/lib",
		"/run/opengl-driver/lib",
	} {
		if _, err := os.Stat(filepath.Join(dir, libPath)); err == nil {
			return true
		}
	}
	return false
}

func inferLinuxICDVendor(lowFile, lowLib string) string {
	combined := lowFile + " " + lowLib
	switch {
	case strings.Contains(combined, "lvp") || strings.Contains(combined, "lavapipe") || strings.Contains(combined, "swiftshader") || strings.Contains(combined, "gfxstream") || strings.Contains(combined, "virtio"):
		return "virtual"
	case strings.Contains(combined, "nvidia") || strings.Contains(combined, "nouveau") || strings.Contains(combined, "nvk"):
		return "10de"
	case strings.Contains(combined, "radeon") || strings.Contains(combined, "amdvlk") || strings.Contains(combined, "amdgpu"):
		return "1002"
	case strings.Contains(combined, "intel"):
		return "8086"
	default:
		return ""
	}
}

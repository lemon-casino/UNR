//go:build linux

package host

import (
	"os"
	"sort"
	"strings"
	"syscall"
)

// Drive is a mounted local filesystem a data folder could go on.
type Drive struct {
	Root       string  `json:"root"`
	FreeGB     float64 `json:"free_gb"`
	System     bool    `json:"system"`
	External   bool    `json:"external"`
	VolumeGUID string  `json:"volume_guid,omitempty"`
}

var linuxRealFS = map[string]bool{
	"ext4":    true,
	"ext3":    true,
	"btrfs":   true,
	"xfs":     true,
	"zfs":     true,
	"f2fs":    true,
	"bcachefs": true,
	"ntfs":    true,
	"ntfs3":   true,
	"exfat":   true,
	"fuseblk": true,
}

// ListDrives enumerates the user's home volume and any secondary mounted disks
// (NVMe/SSD partitions under /mnt, /media, /run/media, /data, /home) on Linux.
func ListDrives() []Drive {
	seenDev := make(map[uint64]bool)
	var out []Drive

	var rootDev uint64
	if st, err := os.Stat("/"); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			rootDev = uint64(sys.Dev)
		}
	}

	addCandidate := func(path string, forceInclude bool) {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return
		}
		sys, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return
		}
		dev := uint64(sys.Dev)
		if seenDev[dev] && !forceInclude {
			return
		}
		free, ok := FreeGB(path)
		if !ok {
			return
		}
		seenDev[dev] = true
		external := strings.HasPrefix(path, "/media/") || strings.HasPrefix(path, "/run/media/")
		out = append(out, Drive{
			Root:     path,
			FreeGB:   free,
			System:   dev == rootDev,
			External: external,
		})
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addCandidate(home, true)
	} else {
		addCandidate("/", true)
	}

	rawMounts, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return out
	}
	var mountPoints []string
	for _, line := range strings.Split(string(rawMounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		devSpec, mp, fsType := fields[0], unescapeMountPath(fields[1]), fields[2]
		if !linuxRealFS[fsType] && !strings.HasPrefix(devSpec, "/dev/") {
			continue
		}
		if strings.HasPrefix(mp, "/boot") || strings.HasPrefix(mp, "/snap") || strings.HasPrefix(mp, "/var/lib/docker") || strings.HasPrefix(mp, "/var/lib/containers") {
			continue
		}
		if mp == "/" || mp == "/home" ||
			strings.HasPrefix(mp, "/mnt/") ||
			strings.HasPrefix(mp, "/media/") ||
			strings.HasPrefix(mp, "/run/media/") ||
			strings.HasPrefix(mp, "/data") ||
			strings.HasPrefix(mp, "/srv") {
			mountPoints = append(mountPoints, mp)
		}
	}
	sort.Strings(mountPoints)
	for _, mp := range mountPoints {
		addCandidate(mp, false)
	}
	return out
}

func unescapeMountPath(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

// FreeGB is the unprivileged free space (GiB) on the volume holding path.
func FreeGB(path string) (float64, bool) {
	target := existingStatfsTarget(path)
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	return float64(st.Bavail) * float64(st.Bsize) / (1 << 30), true
}

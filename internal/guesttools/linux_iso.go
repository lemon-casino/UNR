package guesttools

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	// CurrentLinuxAgentVersion is the embedded Linux guest agent version inside LEMONTOOLS.iso.
	// Kept independent of macOS CurrentAgentVersion so Linux upgrades prompt Linux VMs without
	// asking unchanged macOS VMs to reinstall.
	CurrentLinuxAgentVersion    = 24
	LinuxToolsVolumeName        = "LEMONTOOLS"
	LinuxInstallCommand         = `sh -c 'd=$(findmnt -rn -o TARGET LABEL=LEMONTOOLS 2>/dev/null | head -n1); [ -n "$d" ] || { d=/tmp/lemontools; mkdir -p "$d" && sudo mount -o ro LABEL=LEMONTOOLS "$d"; }; sh "$d/install.sh"'`
	LinuxEnableHostDNSCommand   = `sh "$HOME/.local/share/lemon-guest-tools/enable-host-dns.sh"`
	LinuxDisableHostDNSCommand  = `sh "$HOME/.local/share/lemon-guest-tools/disable-host-dns.sh"`
)

//go:embed linux_agent.py
var linuxAgentPy []byte

//go:embed linux_install.sh
var linuxInstallSh []byte

//go:embed linux_uninstall.sh
var linuxUninstallSh []byte

//go:embed linux_gnome_ext.js
var linuxGnomeExtJS []byte

//go:embed linux_host_dns_enable.sh
var linuxHostDNSEnableSh []byte

//go:embed linux_host_dns_disable.sh
var linuxHostDNSDisableSh []byte

type linuxISOFile struct {
	isoName    string
	jolietName string
	data       []byte
}

// BuildLinuxToolsISO writes a self-contained ISO-9660 + Joliet disc image
// labeled LEMONTOOLS containing the per-VM Bearer token config, Python 3
// Linux Guest Tools agent, and install/uninstall scripts.
func BuildLinuxToolsISO(dstPath string, cfg VMConfig) error {
	confBytes := []byte(fmt.Sprintf(
		"REIMS_HOST_URL='http://10.0.2.2:%d'\nREIMS_HOST_PORT='%d'\nREIMS_TOKEN=%s\nREIMS_VM=%s\n",
		cfg.Port, cfg.Port, shellSingleQuote(cfg.Token), shellSingleQuote(cfg.VMName),
	))
	readme := []byte(fmt.Sprintf(
		"Lemon-UNR Linux Guest Tools (VM: %s)\n\nRun in a Linux terminal:\n  sh install.sh\n\nFeatures:\n  - Bidirectional clipboard sync (text, PNG images, copied files) for Wayland & X11\n  - Drag-and-drop files from Windows onto Linux Desktop\n  - Bidirectional shared folder sync: ~/Lemon-Shared\n  - WebDAV URL: dav://10.0.2.2:%d/dav/%s/\n",
		cfg.VMName, cfg.Port, cfg.VMName,
	))

	files := []linuxISOFile{
		{
			isoName:    "CONFIG.;1",
			jolietName: "config",
			data:       confBytes,
		},
		{
			isoName:    "INSTALL.SH;1",
			jolietName: "install.sh",
			data:       bytes.ReplaceAll(linuxInstallSh, []byte("\r\n"), []byte("\n")),
		},
		{
			isoName:    "AGENT.PY;1",
			jolietName: "lemon-guest-agent.py",
			data:       bytes.ReplaceAll(linuxAgentPy, []byte("\r\n"), []byte("\n")),
		},
		{
			isoName:    "README.TXT;1",
			jolietName: "README.txt",
			data:       readme,
		},
		{
			isoName:    "UNINST.SH;1",
			jolietName: "uninstall.sh",
			data:       bytes.ReplaceAll(linuxUninstallSh, []byte("\r\n"), []byte("\n")),
		},
		{
			isoName:    "GNOMEEXT.JS;1",
			jolietName: "gnome-clipboard-ext.js",
			data:       bytes.ReplaceAll(linuxGnomeExtJS, []byte("\r\n"), []byte("\n")),
		},
		{
			isoName:    "ENADNS.SH;1",
			jolietName: "enable-host-dns.sh",
			data:       bytes.ReplaceAll(linuxHostDNSEnableSh, []byte("\r\n"), []byte("\n")),
		},
		{
			isoName:    "DISDNS.SH;1",
			jolietName: "disable-host-dns.sh",
			data:       bytes.ReplaceAll(linuxHostDNSDisableSh, []byte("\r\n"), []byte("\n")),
		},
	}

	raw := buildSimpleJolietISO(LinuxToolsVolumeName, files)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	tmp := dstPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dstPath)
}

const isoSector = 2048

func buildSimpleJolietISO(volumeID string, files []linuxISOFile) []byte {
	const (
		pvdLBA       = 16
		svdLBA       = 17
		termLBA      = 18
		pathTableL   = 19
		pathTableM   = 20
		jPathTableL  = 21
		jPathTableM  = 22
		rootDirLBA   = 23
		jRootDirLBA  = 24
		firstFileLBA = 25
	)

	now := time.Now().UTC()
	nextLBA := uint32(firstFileLBA)
	extents := make([]uint32, len(files))
	for i, f := range files {
		extents[i] = nextLBA
		sectors := uint32((len(f.data) + isoSector - 1) / isoSector)
		if sectors == 0 {
			sectors = 1
		}
		nextLBA += sectors
	}
	totalSectors := nextLBA

	iso := make([]byte, int(totalSectors)*isoSector)

	// Root directory (ISO-9660 primary).
	rootDir := buildDirSector(rootDirLBA, files, extents, false, now)
	copy(iso[rootDirLBA*isoSector:], rootDir)

	// Root directory (Joliet UCS-2BE).
	jRootDir := buildDirSector(jRootDirLBA, files, extents, true, now)
	copy(iso[jRootDirLBA*isoSector:], jRootDir)

	// Minimal root-only path tables (LE and BE).
	ptL := iso[pathTableL*isoSector : (pathTableL+1)*isoSector]
	ptL[0] = 1
	binary.LittleEndian.PutUint32(ptL[2:6], rootDirLBA)
	binary.LittleEndian.PutUint16(ptL[6:8], 1)

	ptM := iso[pathTableM*isoSector : (pathTableM+1)*isoSector]
	ptM[0] = 1
	binary.BigEndian.PutUint32(ptM[2:6], rootDirLBA)
	binary.BigEndian.PutUint16(ptM[6:8], 1)

	jptL := iso[jPathTableL*isoSector : (jPathTableL+1)*isoSector]
	jptL[0] = 1
	binary.LittleEndian.PutUint32(jptL[2:6], jRootDirLBA)
	binary.LittleEndian.PutUint16(jptL[6:8], 1)

	jptM := iso[jPathTableM*isoSector : (jPathTableM+1)*isoSector]
	jptM[0] = 1
	binary.BigEndian.PutUint32(jptM[2:6], jRootDirLBA)
	binary.BigEndian.PutUint16(jptM[6:8], 1)

	// Primary Volume Descriptor (sector 16).
	writeVD(iso[pvdLBA*isoSector:(pvdLBA+1)*isoSector], 1, volumeID, totalSectors, pathTableL, pathTableM, rootDirLBA, isoSector, false, now)

	// Supplementary Volume Descriptor — Joliet Level 3 (sector 17).
	writeVD(iso[svdLBA*isoSector:(svdLBA+1)*isoSector], 2, volumeID, totalSectors, jPathTableL, jPathTableM, jRootDirLBA, isoSector, true, now)

	// Volume Descriptor Set Terminator (sector 18).
	term := iso[termLBA*isoSector : (termLBA+1)*isoSector]
	term[0] = 255
	copy(term[1:6], "CD001")
	term[6] = 1

	// Copy file payloads.
	for i, f := range files {
		copy(iso[int(extents[i])*isoSector:], f.data)
	}
	return iso
}

func writeVD(sec []byte, vdType byte, volID string, totalSectors, ptL, ptM, rootLBA, rootSize uint32, joliet bool, now time.Time) {
	sec[0] = vdType
	copy(sec[1:6], "CD001")
	sec[6] = 1
	if joliet {
		writeJolietStr(sec[8:40], "LINUX")
		writeJolietStr(sec[40:72], volID)
		// Joliet Level 3 escape sequence: "%/E"
		copy(sec[88:91], []byte{0x25, 0x2F, 0x45})
	} else {
		writeASCIIStr(sec[8:40], "LINUX")
		writeASCIIStr(sec[40:72], strings.ToUpper(volID))
	}
	putBoth32(sec[80:88], totalSectors)
	putBoth16(sec[120:124], 1)
	putBoth16(sec[124:128], 1)
	putBoth16(sec[128:132], isoSector)
	putBoth32(sec[132:140], 10)
	binary.LittleEndian.PutUint32(sec[140:144], ptL)
	binary.BigEndian.PutUint32(sec[148:152], ptM)

	rootRec := makeDirRecord([]byte{0x00}, rootLBA, rootSize, 0x02, now)
	copy(sec[156:156+len(rootRec)], rootRec)

	if joliet {
		writeJolietStr(sec[190:318], "")
		writeJolietStr(sec[318:446], "LEMON-UNR")
		writeJolietStr(sec[446:574], "LEMON-UNR")
		writeJolietStr(sec[574:702], "LEMON-UNR")
	} else {
		writeASCIIStr(sec[190:318], "")
		writeASCIIStr(sec[318:446], "LEMON-UNR")
		writeASCIIStr(sec[446:574], "LEMON-UNR")
		writeASCIIStr(sec[574:702], "LEMON-UNR")
	}
	ts := now.Format("2006010215040500") + "\x00"
	copy(sec[813:830], ts)
	copy(sec[830:847], ts)
	copy(sec[847:864], "0000000000000000\x00")
	copy(sec[864:881], "0000000000000000\x00")
	sec[881] = 1
}

func buildDirSector(selfLBA uint32, files []linuxISOFile, extents []uint32, joliet bool, now time.Time) []byte {
	sec := make([]byte, isoSector)
	off := 0
	dot := makeDirRecord([]byte{0x00}, selfLBA, isoSector, 0x02, now)
	copy(sec[off:], dot)
	off += len(dot)
	dotdot := makeDirRecord([]byte{0x01}, selfLBA, isoSector, 0x02, now)
	copy(sec[off:], dotdot)
	off += len(dotdot)

	for i, f := range files {
		var nameBytes []byte
		if joliet {
			nameBytes = encodeUCS2BE(f.jolietName)
		} else {
			nameBytes = []byte(f.isoName)
		}
		rec := makeDirRecord(nameBytes, extents[i], uint32(len(f.data)), 0x00, now)
		copy(sec[off:], rec)
		off += len(rec)
	}
	return sec
}

func makeDirRecord(name []byte, lba, size uint32, flags byte, now time.Time) []byte {
	recLen := 33 + len(name)
	if recLen%2 != 0 {
		recLen++
	}
	rec := make([]byte, recLen)
	rec[0] = byte(recLen)
	putBoth32(rec[2:10], lba)
	putBoth32(rec[10:18], size)
	rec[18] = byte(now.Year() - 1900)
	rec[19] = byte(now.Month())
	rec[20] = byte(now.Day())
	rec[21] = byte(now.Hour())
	rec[22] = byte(now.Minute())
	rec[23] = byte(now.Second())
	rec[24] = 0
	rec[25] = flags
	putBoth16(rec[28:32], 1)
	rec[32] = byte(len(name))
	copy(rec[33:], name)
	return rec
}

func putBoth16(dst []byte, v uint16) {
	binary.LittleEndian.PutUint16(dst[0:2], v)
	binary.BigEndian.PutUint16(dst[2:4], v)
}

func putBoth32(dst []byte, v uint32) {
	binary.LittleEndian.PutUint32(dst[0:4], v)
	binary.BigEndian.PutUint32(dst[4:8], v)
}

func writeASCIIStr(dst []byte, s string) {
	for i := range dst {
		dst[i] = ' '
	}
	copy(dst, []byte(s))
}

func writeJolietStr(dst []byte, s string) {
	for i := 0; i+1 < len(dst); i += 2 {
		dst[i] = 0
		dst[i+1] = ' '
	}
	enc := encodeUCS2BE(s)
	if len(enc) > len(dst) {
		enc = enc[:len(dst)-(len(dst)%2)]
	}
	copy(dst, enc)
}

func encodeUCS2BE(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, len(u)*2)
	for i, c := range u {
		binary.BigEndian.PutUint16(out[i*2:i*2+2], c)
	}
	return out
}

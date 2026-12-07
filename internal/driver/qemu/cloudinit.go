package qemu

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

// CloudInitOpts describes the NoCloud user-data / meta-data seed to embed in cidata.iso.
type CloudInitOpts struct {
	InstanceID string
	Hostname   string
	Username   string
	Password   string
	SSHPubKey  string
}

// BuildNoCloudPayloads renders cloud-init NoCloud meta-data and user-data YAML files.
func BuildNoCloudPayloads(opts CloudInitOpts) (metaData, userData []byte) {
	host := strings.TrimSpace(opts.Hostname)
	if host == "" {
		host = "linux-vm"
	}
	inst := strings.TrimSpace(opts.InstanceID)
	if inst == "" {
		inst = fmt.Sprintf("%s-%d", host, time.Now().Unix())
	}
	meta := fmt.Sprintf("instance-id: %s\nlocal-hostname: %s\n", inst, host)

	var ud strings.Builder
	ud.WriteString("#cloud-config\n")
	ud.WriteString(fmt.Sprintf("hostname: %s\n", host))
	ud.WriteString("manage_etc_hosts: true\n")
	user := strings.TrimSpace(opts.Username)
	pass := opts.Password
	pubKey := strings.TrimSpace(opts.SSHPubKey)
	if user != "" {
		ud.WriteString("users:\n")
		ud.WriteString("  - default\n")
		ud.WriteString(fmt.Sprintf("  - name: %s\n", yamlQuote(user)))
		ud.WriteString("    sudo: ALL=(ALL) NOPASSWD:ALL\n")
		ud.WriteString("    groups: sudo, wheel, video, render\n")
		ud.WriteString("    shell: /bin/bash\n")
		if pass != "" {
			ud.WriteString("    lock_passwd: false\n")
			ud.WriteString(fmt.Sprintf("    plain_text_passwd: %s\n", yamlQuote(pass)))
		}
		if pubKey != "" {
			ud.WriteString("    ssh_authorized_keys:\n")
			ud.WriteString(fmt.Sprintf("      - %s\n", yamlQuote(pubKey)))
		}
	} else if pubKey != "" {
		ud.WriteString("ssh_authorized_keys:\n")
		ud.WriteString(fmt.Sprintf("  - %s\n", yamlQuote(pubKey)))
	}
	if pass != "" {
		ud.WriteString("ssh_pwauth: true\n")
		ud.WriteString("chpasswd:\n")
		ud.WriteString("  expire: false\n")
	}
	return []byte(meta), []byte(ud.String())
}

func yamlQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// WriteNoCloudISO writes a minimal standards-compliant ISO-9660 + Joliet image
// labeled "cidata" containing `meta-data` and `user-data` in the root directory.
// Pure Go, zero external mkisofs/genisoimage dependency on Windows.
func WriteNoCloudISO(destPath string, opts CloudInitOpts) error {
	metaBytes, userBytes := BuildNoCloudPayloads(opts)
	isoBytes := buildISO9660Joliet("cidata", []isoFile{
		{isoName: "META-DATA;1", jolietName: "meta-data", data: metaBytes},
		{isoName: "USER-DATA;1", jolietName: "user-data", data: userBytes},
	})
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	tmp := destPath + ".tmp"
	if err := os.WriteFile(tmp, isoBytes, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, destPath)
}

type isoFile struct {
	isoName    string
	jolietName string
	data       []byte
}

const isoSectorSize = 2048

func sectorsFor(n int) uint32 {
	if n <= 0 {
		return 1
	}
	return uint32((n + isoSectorSize - 1) / isoSectorSize)
}

func buildISO9660Joliet(volumeID string, files []isoFile) []byte {
	// Sector layout:
	//   0..15: System area (zeros)
	//   16:    Primary Volume Descriptor (ISO-9660)
	//   17:    Supplementary Volume Descriptor (Joliet UCS-2BE)
	//   18:    Volume Descriptor Set Terminator
	//   19:    PVD Path Table L
	//   20:    PVD Path Table M
	//   21:    PVD Root Directory
	//   22:    Joliet Path Table L
	//   23:    Joliet Path Table M
	//   24:    Joliet Root Directory
	//   25+:   File extents (each sector-aligned)
	const (
		secPVD        = uint32(16)
		secSVD        = uint32(17)
		secTerm       = uint32(18)
		secPVDPathL   = uint32(19)
		secPVDPathM   = uint32(20)
		secPVDRoot    = uint32(21)
		secSVDPathL   = uint32(22)
		secSVDPathM   = uint32(23)
		secSVDRoot    = uint32(24)
		secFirstFile  = uint32(25)
	)

	fileLBAs := make([]uint32, len(files))
	curLBA := secFirstFile
	for i, f := range files {
		fileLBAs[i] = curLBA
		curLBA += sectorsFor(len(f.data))
	}
	totalSectors := curLBA

	buf := make([]byte, int(totalSectors)*isoSectorSize)
	now := time.Now().UTC()

	pvdRoot := buildDirectorySector(secPVDRoot, files, fileLBAs, false, now)
	svdRoot := buildDirectorySector(secSVDRoot, files, fileLBAs, true, now)

	// Path tables (root entry only: 10 bytes).
	pvdPathL := buildPathTable(secPVDRoot, false)
	pvdPathM := buildPathTable(secPVDRoot, true)
	svdPathL := buildPathTable(secSVDRoot, false)
	svdPathM := buildPathTable(secSVDRoot, true)

	writePVD(buf[secPVD*isoSectorSize:], volumeID, totalSectors, uint32(len(pvdPathL)), secPVDPathL, secPVDPathM, secPVDRoot, uint32(len(pvdRoot)), now)
	writeJolietSVD(buf[secSVD*isoSectorSize:], volumeID, totalSectors, uint32(len(svdPathL)), secSVDPathL, secSVDPathM, secSVDRoot, uint32(len(svdRoot)), now)

	// Terminator sector
	term := buf[secTerm*isoSectorSize:]
	term[0] = 255
	copy(term[1:6], "CD001")
	term[6] = 1

	copy(buf[secPVDPathL*isoSectorSize:], pvdPathL)
	copy(buf[secPVDPathM*isoSectorSize:], pvdPathM)
	copy(buf[secPVDRoot*isoSectorSize:], pvdRoot)
	copy(buf[secSVDPathL*isoSectorSize:], svdPathL)
	copy(buf[secSVDPathM*isoSectorSize:], svdPathM)
	copy(buf[secSVDRoot*isoSectorSize:], svdRoot)

	for i, f := range files {
		copy(buf[fileLBAs[i]*isoSectorSize:], f.data)
	}
	return buf
}

func putBoth16(b []byte, v uint16) {
	binary.LittleEndian.PutUint16(b[0:2], v)
	binary.BigEndian.PutUint16(b[2:4], v)
}

func putBoth32(b []byte, v uint32) {
	binary.LittleEndian.PutUint32(b[0:4], v)
	binary.BigEndian.PutUint32(b[4:8], v)
}

func padASCII(dst []byte, s string) {
	for i := range dst {
		dst[i] = ' '
	}
	copy(dst, s)
}

func padUCS2BE(dst []byte, s string) {
	// Fill with UTF-16BE space (0x00, 0x20).
	for i := 0; i+1 < len(dst); i += 2 {
		dst[i] = 0x00
		dst[i+1] = 0x20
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
	for i, v := range u {
		binary.BigEndian.PutUint16(out[i*2:], v)
	}
	return out
}

func putPVDTime(dst []byte, t time.Time) {
	copy(dst[:16], t.Format("2006010215040500"))
	dst[16] = 0
}

func putDirTime(dst []byte, t time.Time) {
	dst[0] = byte(t.Year() - 1900)
	dst[1] = byte(t.Month())
	dst[2] = byte(t.Day())
	dst[3] = byte(t.Hour())
	dst[4] = byte(t.Minute())
	dst[5] = byte(t.Second())
	dst[6] = 0
}

func makeDirRecord(lba, size uint32, isDir bool, id []byte, t time.Time) []byte {
	recLen := 33 + len(id)
	if recLen%2 == 1 {
		recLen++
	}
	rec := make([]byte, recLen)
	rec[0] = byte(recLen)
	rec[1] = 0
	putBoth32(rec[2:10], lba)
	putBoth32(rec[10:18], size)
	putDirTime(rec[18:25], t)
	if isDir {
		rec[25] = 0x02
	}
	putBoth16(rec[28:32], 1) // volume sequence number
	rec[32] = byte(len(id))
	copy(rec[33:], id)
	return rec
}

func buildDirectorySector(rootLBA uint32, files []isoFile, fileLBAs []uint32, joliet bool, t time.Time) []byte {
	var out bytes.Buffer
	// "." and ".." entries
	out.Write(makeDirRecord(rootLBA, isoSectorSize, true, []byte{0x00}, t))
	out.Write(makeDirRecord(rootLBA, isoSectorSize, true, []byte{0x01}, t))
	for i, f := range files {
		var id []byte
		if joliet {
			id = encodeUCS2BE(f.jolietName)
		} else {
			id = []byte(f.isoName)
		}
		out.Write(makeDirRecord(fileLBAs[i], uint32(len(f.data)), false, id, t))
	}
	sector := make([]byte, isoSectorSize)
	copy(sector, out.Bytes())
	return sector
}

func buildPathTable(rootLBA uint32, bigEndian bool) []byte {
	pt := make([]byte, 10)
	pt[0] = 1 // length of directory identifier
	pt[1] = 0 // extended attribute record length
	if bigEndian {
		binary.BigEndian.PutUint32(pt[2:6], rootLBA)
		binary.BigEndian.PutUint16(pt[6:8], 1)
	} else {
		binary.LittleEndian.PutUint32(pt[2:6], rootLBA)
		binary.LittleEndian.PutUint16(pt[6:8], 1)
	}
	pt[8] = 0x00 // root identifier
	pt[9] = 0x00 // padding
	return pt
}

func writePVD(sec []byte, volumeID string, totalSectors, pathTableSize, pathL, pathM, rootLBA, rootSize uint32, t time.Time) {
	sec[0] = 1
	copy(sec[1:6], "CD001")
	sec[6] = 1
	padASCII(sec[8:40], "LINUX")
	padASCII(sec[40:72], volumeID)
	putBoth32(sec[80:88], totalSectors)
	putBoth16(sec[120:124], 1) // volume set size
	putBoth16(sec[124:128], 1) // volume sequence number
	putBoth16(sec[128:132], isoSectorSize)
	putBoth32(sec[132:140], pathTableSize)
	binary.LittleEndian.PutUint32(sec[140:144], pathL)
	binary.BigEndian.PutUint32(sec[148:152], pathM)
	copy(sec[156:190], makeDirRecord(rootLBA, rootSize, true, []byte{0x00}, t))
	padASCII(sec[190:318], "")
	padASCII(sec[318:446], "LEMON-UNR")
	padASCII(sec[446:574], "LEMON-UNR")
	padASCII(sec[574:702], "LEMON-UNR NOCLOUD")
	padASCII(sec[702:739], "")
	padASCII(sec[739:776], "")
	padASCII(sec[776:813], "")
	putPVDTime(sec[813:830], t)
	putPVDTime(sec[830:847], t)
	sec[881] = 1
}

func writeJolietSVD(sec []byte, volumeID string, totalSectors, pathTableSize, pathL, pathM, rootLBA, rootSize uint32, t time.Time) {
	sec[0] = 2
	copy(sec[1:6], "CD001")
	sec[6] = 1
	padUCS2BE(sec[8:40], "LINUX")
	padUCS2BE(sec[40:72], volumeID)
	putBoth32(sec[80:88], totalSectors)
	// Joliet Level 3 UCS-2 escape sequence: %/E
	sec[88] = 0x25
	sec[89] = 0x2f
	sec[90] = 0x45
	putBoth16(sec[120:124], 1)
	putBoth16(sec[124:128], 1)
	putBoth16(sec[128:132], isoSectorSize)
	putBoth32(sec[132:140], pathTableSize)
	binary.LittleEndian.PutUint32(sec[140:144], pathL)
	binary.BigEndian.PutUint32(sec[148:152], pathM)
	copy(sec[156:190], makeDirRecord(rootLBA, rootSize, true, []byte{0x00}, t))
	padUCS2BE(sec[190:318], "")
	padUCS2BE(sec[318:446], "LEMON-UNR")
	padUCS2BE(sec[446:574], "LEMON-UNR")
	padUCS2BE(sec[574:702], "LEMON-UNR NOCLOUD")
	putPVDTime(sec[813:830], t)
	putPVDTime(sec[830:847], t)
	sec[881] = 1
}

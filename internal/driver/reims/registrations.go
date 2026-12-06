package reims

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
)

func registryDirForDataRoot(dataRoot string) string {
	if dir := strings.TrimSpace(os.Getenv("REIMS_CTL_CONFIG_DIR")); dir != "" {
		return dir
	}
	return filepath.Join((&config.Config{DataRoot: dataRoot}).XDGConfigDir(), "reims-ctl")
}

// RelocateRegisteredVMs rewrites stale absolute VM directories in reims-ctl's
// vms.toml after a data folder has been moved or its removable drive letter changed.
func RelocateRegisteredVMs(dataRoot, previousDataRoot string) (int, error) {
	return relocateRegisteredVMsInDir(registryDirForDataRoot(dataRoot), dataRoot, previousDataRoot)
}

func relocateRegisteredVMsInDir(registryDir, dataRoot, previousDataRoot string) (int, error) {
	dataRoot = strings.TrimSpace(dataRoot)
	if dataRoot == "" || registryDir == "" {
		return 0, nil
	}
	dataRoot = filepath.Clean(dataRoot)
	previousDataRoot = strings.TrimSpace(previousDataRoot)
	if previousDataRoot != "" {
		previousDataRoot = filepath.Clean(previousDataRoot)
	}

	path := filepath.Join(registryDir, "vms.toml")
	raw, err := readVMMetadata(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	defaultVMsDir := filepath.Join((&config.Config{DataRoot: dataRoot}).XDGDataDir(), "reims-ctl", "vms")
	content := string(raw)
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")

	type vmBlock struct {
		name    string
		dir     string
		dirLine int
	}
	var blocks []vmBlock
	curIdx := -1
	for i, rawLine := range lines {
		line := stripTOMLComment(rawLine)
		if line == "" {
			continue
		}
		if line == "[[vm]]" {
			blocks = append(blocks, vmBlock{dirLine: -1})
			curIdx = len(blocks) - 1
			continue
		}
		if strings.HasPrefix(line, "[") {
			curIdx = -1
			continue
		}
		if curIdx < 0 {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		strVal, ok := parseTOMLStringValue(v)
		if !ok {
			continue
		}
		switch key {
		case "name":
			blocks[curIdx].name = strings.TrimSpace(strVal)
		case "dir":
			blocks[curIdx].dir = strings.TrimSpace(strVal)
			blocks[curIdx].dirLine = i
		}
	}

	updated := 0
	for _, b := range blocks {
		if b.name == "" || b.dir == "" || b.dirLine < 0 {
			continue
		}
		cleanDir := filepath.Clean(b.dir)
		nextDir, ok := relocatedVMDir(b.name, cleanDir, dataRoot, previousDataRoot, defaultVMsDir)
		if !ok || samePathString(cleanDir, nextDir) {
			continue
		}
		lines[b.dirLine] = "dir = " + strconv.Quote(nextDir)
		updated++
	}
	if updated == 0 {
		return 0, nil
	}
	out := strings.Join(lines, eol)
	if err := writeFileAtomic(path, []byte(out), 0o644); err != nil {
		return 0, fmt.Errorf("write %s: %w", path, err)
	}
	return updated, nil
}

func relocatedVMDir(name, cleanDir, dataRoot, previousDataRoot, defaultVMsDir string) (string, bool) {
	if previousDataRoot != "" && !samePathString(previousDataRoot, dataRoot) {
		if rel, ok := relativeSubpath(previousDataRoot, cleanDir); ok {
			candidate := filepath.Join(dataRoot, rel)
			if hasVMConfig(candidate) || (!hasVMConfig(cleanDir) && isExistingDir(candidate)) {
				return candidate, true
			}
		}
	}
	// Fall back to the managed layout when a removable drive letter changed
	// or an older client saved the new data root without updating vms.toml.
	leaf, ok := managedDefaultVMLeaf(cleanDir)
	if !ok {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(cleanDir, "vm.toml")); !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	candidate := filepath.Join(defaultVMsDir, leaf)
	if vmNameFromConfig(filepath.Join(candidate, "vm.toml")) == name {
		return candidate, true
	}
	return "", false
}

func vmNameFromConfig(path string) string {
	raw, err := readVMMetadata(path)
	if err != nil {
		return ""
	}
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := stripTOMLComment(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			break
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "name") {
			continue
		}
		if s, ok := parseTOMLStringValue(v); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// managedDefaultVMLeaf returns the VM directory name only when cleanDir matches
// the managed default layout (<root>/data/reims-ctl/vms/<leaf>), so an
// unmounted external or custom VM path is never mistaken for a moved default VM.
func managedDefaultVMLeaf(cleanDir string) (string, bool) {
	if !filepath.IsAbs(cleanDir) {
		return "", false
	}
	leaf := strings.TrimSpace(filepath.Base(cleanDir))
	if leaf == "" || leaf == "." || leaf == ".." || leaf == string(filepath.Separator) {
		return "", false
	}
	vmsDir := filepath.Dir(cleanDir)
	ctlDir := filepath.Dir(vmsDir)
	dataDir := filepath.Dir(ctlDir)
	if !strings.EqualFold(filepath.Base(vmsDir), "vms") ||
		!strings.EqualFold(filepath.Base(ctlDir), "reims-ctl") ||
		!strings.EqualFold(filepath.Base(dataDir), "data") {
		return "", false
	}
	return leaf, true
}

func relativeSubpath(root, target string) (string, bool) {
	normRoot := filepath.Clean(root)
	normTarget := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		lowRoot := strings.ToLower(normRoot)
		lowTarget := strings.ToLower(normTarget)
		if lowTarget == lowRoot {
			return ".", true
		}
		prefix := lowRoot
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if !strings.HasPrefix(lowTarget, prefix) {
			return "", false
		}
		return normTarget[len(prefix):], true
	}
	rel, err := filepath.Rel(normRoot, normTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func samePathString(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func hasVMConfig(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "vm.toml"))
	return err == nil && !info.IsDir()
}

func isExistingDir(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

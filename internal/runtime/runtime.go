package runtime

import (
	"archive/tar"
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/fetch"
	"github.com/lemon-casino/UNR/internal/filelock"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/klauspost/compress/zstd"
)

type Manifest struct {
	SchemaVersion int               `json:"schema_version"`
	Name          string            `json:"name"`
	Platform      string            `json:"platform"`
	UpstreamRepo  string            `json:"upstream_repo"`
	Commit        string            `json:"commit"`
	FullCommit    string            `json:"full_commit"`
	QemuVersion   string            `json:"qemu_version"`
	UtilVersion   string            `json:"util_version"`
	BuiltAt       string            `json:"built_at"`
	FileCount     int               `json:"file_count"`
	DLLCount      int               `json:"dll_count"`
	RawBytes      ByteCount         `json:"raw_bytes"`
	SHA256        map[string]string `json:"sha256"`

	// Schema 2 (docs/portable-runtime-spec.md §3.1, §5, §7): what the package
	// was really built from. A package with patches is not "pure upstream".
	VendorQemuCommit string  `json:"vendor_qemu_commit,omitempty"`
	SuspendCompatID  string  `json:"suspend_compat_id,omitempty"`
	UtilCommit       string  `json:"util_commit,omitempty"`
	MetalCommit      string  `json:"metal2vulkan_commit,omitempty"`
	VirglCommit      string  `json:"virglrenderer_commit,omitempty"`
	Patches          []Patch `json:"patches,omitempty"`
	Channel          string  `json:"channel,omitempty"`        // channel at build time: alpha (older packages: candidate)
	SourcePackage    string  `json:"source_package,omitempty"` // file name of the matching source archive

	// Schema 2+ plugin runtime extensions (docs/plugin-architecture.md §5.2).
	Kind         string   `json:"kind,omitempty"`         // defaults to "reims-vgpu"
	RuntimeAPI   string   `json:"runtime_api,omitempty"`  // CLI/driver contract version, e.g. "1.0.0"
	Capabilities []string `json:"capabilities,omitempty"` // explicit feature/patch capability IDs
	License      string   `json:"license,omitempty"`      // SPDX or license summary
	Publisher    string   `json:"publisher,omitempty"`    // official or third-party publisher
	Origin       string   `json:"origin,omitempty"`       // "official" | "third-party"
}

// ByteCount is an integer that also accepts a whole-number float ("962466926.0"),
// which PowerShell 7 wrote into manifests before pack-runtime.ps1 cast it.
type ByteCount int64

func (b *ByteCount) UnmarshalJSON(data []byte) error {
	var f float64
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	*b = ByteCount(f)
	return nil
}

// Patch is one local patch applied on top of upstream.
type Patch struct {
	Name   string `json:"name"`
	Target string `json:"target"` // e.g. "vendor/qemu"
	SHA256 string `json:"sha256"`
}

type Installed struct {
	Kind     string   `json:"kind,omitempty"`
	Commit   string   `json:"commit"`
	Dir      string   `json:"dir"`
	Active   bool     `json:"active"`
	Manifest Manifest `json:"manifest"`
}

func (r Installed) ReimsCtlPath() string {
	name := "reims-ctl"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(r.Dir, "bin", name)
}

func (r Installed) ReimsUtilPath() string {
	name := "reims-util"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(r.Dir, "bin", name)
}

func (r Installed) QemuPath() string {
	name := "qemu-system-x86_64"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(r.Dir, "qemu", "bin", name)
}

func (r Installed) QemuImgPath() string {
	name := "qemu-img"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(r.Dir, "qemu", "bin", name)
}

func (r Installed) QemuShareDir() string {
	return filepath.Join(r.Dir, "qemu", "share")
}

func (r Installed) OVMFCodePath() string {
	return filepath.Join(r.QemuShareDir(), "edk2-x86_64-code.fd")
}

func (r Installed) OVMFVarsPath() string {
	for _, cand := range []string{"edk2-i386-vars.fd", "edk2-x86_64-vars.fd"} {
		p := filepath.Join(r.QemuShareDir(), cand)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join(r.QemuShareDir(), "edk2-i386-vars.fd")
}

func isRuntimeActive(cfg *config.Config, kind, commit string) bool {
	if cfg == nil || commit == "" {
		return false
	}
	active := cfg.ActiveRuntimeForKind(kind)
	return active != "" && (active == commit || active == kind+"/"+commit)
}

// List returns all valid portable runtimes installed under cfg.RuntimesDir().
// Legacy layout `runtimes/<commit>/` is treated as kind "reims-vgpu" (zero
// migration); additional runtime kinds live under `runtimes/<kind>/<version>/`.
func List(cfg *config.Config) ([]Installed, error) {
	entries, err := os.ReadDir(cfg.RuntimesDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Installed
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		dir := filepath.Join(cfg.RuntimesDir(), e.Name())
		if m, err := readManifest(filepath.Join(dir, "manifest.json")); err == nil {
			commit, kind := manifestIdentity(m, e.Name(), "")
			out = append(out, Installed{
				Kind:     kind,
				Commit:   commit,
				Dir:      dir,
				Active:   isRuntimeActive(cfg, kind, commit),
				Manifest: m,
			})
			continue
		}
		// Check nested kind directory: runtimes/<kind>/<version>/manifest.json
		subEntries, subErr := os.ReadDir(dir)
		if subErr != nil {
			continue
		}
		for _, sub := range subEntries {
			if !sub.IsDir() || strings.HasSuffix(sub.Name(), ".tmp") {
				continue
			}
			subDir := filepath.Join(dir, sub.Name())
			m, err := readManifest(filepath.Join(subDir, "manifest.json"))
			if err != nil {
				continue
			}
			commit, kind := manifestIdentity(m, sub.Name(), e.Name())
			if m.Kind == "" {
				m.Kind = kind
			}
			out = append(out, Installed{
				Kind:     kind,
				Commit:   commit,
				Dir:      subDir,
				Active:   isRuntimeActive(cfg, kind, commit),
				Manifest: m,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Manifest.BuiltAt > out[j].Manifest.BuiltAt
	})
	return out, nil
}

// ResolveActive returns the currently active installed reims-vgpu runtime.
func ResolveActive(cfg *config.Config) (*Installed, error) {
	return ResolveForKind(cfg, DefaultKind)
}

var (
	ErrNoActiveRuntime = errors.New("no active runtime installed")
	ErrNotFound        = errors.New("runtime not found")
	ErrRemoveActive    = errors.New("cannot remove active runtime")
	ErrRuntimeInUse    = errors.New("runtime files are in use")
)

// RemoveForKind deletes an installed non-active portable runtime directory for
// kind. If kind is empty, it falls back to Remove(cfg, commit).
func RemoveForKind(cfg *config.Config, kind, commit string) (*Installed, error) {
	kind = strings.TrimSpace(kind)
	commit = strings.TrimSpace(commit)
	if kind != "" && !strings.Contains(commit, "/") {
		return Remove(cfg, kind+"/"+commit)
	}
	return Remove(cfg, commit)
}

// Remove deletes an installed non-active portable runtime directory from
// cfg.RuntimesDir(). It renames the directory to a .tmp sibling first so an
// open executable/DLL handle on Windows aborts cleanly without leaving a
// half-deleted runtime behind.
func Remove(cfg *config.Config, commit string) (*Installed, error) {
	want := strings.TrimSpace(commit)
	if want == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, commit)
	}
	if _, err := os.Stat(cfg.RuntimesDir()); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, want)
	}
	release, err := lockRuntimeDirectories(cfg.RuntimesDir())
	if err != nil {
		return nil, err
	}
	defer release()
	if err := RecoverReplacementsLocked(cfg.RuntimesDir()); err != nil && !errors.Is(err, ErrAmbiguousReplacement) {
		return nil, err
	}
	// Activation takes the same directory lock. Include any selection published
	// while this process waited, and leave both runtimes intact upon read errors.
	current := *cfg
	if err := RefreshSelection(&current); err != nil {
		return nil, err
	}
	list, err := List(&current)
	if err != nil {
		return nil, err
	}
	var match *Installed
	for i := range list {
		item := list[i]
		if item.Commit == want || (item.Kind+"/"+item.Commit) == want {
			if match == nil || item.Kind == DefaultKind {
				cp := item
				match = &cp
			}
		}
	}
	if match == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, want)
	}
	if match.Active {
		return nil, fmt.Errorf("%w: %s", ErrRemoveActive, match.Commit)
	}
	active, err := ResolveForKind(&current, match.Kind)
	if err != nil && !errors.Is(err, ErrNoActiveRuntime) {
		return nil, err
	}
	if active != nil && samePath(active.Dir, match.Dir) {
		return nil, fmt.Errorf("%w: %s", ErrRemoveActive, match.Commit)
	}
	baseAbs, err := filepath.Abs(cfg.RuntimesDir())
	if err != nil {
		return nil, err
	}
	dirAbs, err := filepath.Abs(match.Dir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(baseAbs, dirAbs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("refusing to remove directory outside runtimes root: %s", match.Dir)
	}
	backupDir := dirAbs + replaceBackupSuffix
	var backupStaging string
	dirCommit := filepath.Base(dirAbs)
	subdirKind := ""
	if parentRel := filepath.Dir(rel); parentRel != "." {
		subdirKind = filepath.Base(parentRel)
	}
	if bm, ok := readRegularRuntimeManifest(backupDir); ok {
		bCommit, bKind := manifestIdentity(bm, dirCommit, subdirKind)
		if bCommit == match.Commit && strings.EqualFold(bKind, match.Kind) {
			backupStaging = fmt.Sprintf("%s.backup-%d.tmp", dirAbs, time.Now().UnixNano())
			if err := os.Rename(backupDir, backupStaging); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrRuntimeInUse, err)
			}
		}
	}
	staging := fmt.Sprintf("%s.remove-%d.tmp", dirAbs, time.Now().UnixNano())
	if err := os.Rename(dirAbs, staging); err != nil {
		var rbErr error
		if backupStaging != "" {
			rbErr = os.Rename(backupStaging, backupDir)
		}
		return nil, errors.Join(fmt.Errorf("%w: %v", ErrRuntimeInUse, err), rbErr)
	}
	if err := os.RemoveAll(staging); err != nil {
		rb1 := os.Rename(staging, dirAbs)
		var rb2 error
		if backupStaging != "" {
			rb2 = os.Rename(backupStaging, backupDir)
		}
		return nil, errors.Join(fmt.Errorf("%w: %v", ErrRuntimeInUse, err), rb1, rb2)
	}
	if backupStaging != "" {
		if err := os.RemoveAll(backupStaging); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRuntimeInUse, err)
		}
	}
	return match, nil
}

func samePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

// BuildChildEnv returns a clean, D-drive-isolated environment for invoking reims-ctl.
func BuildChildEnv(cfg *config.Config, rt Installed) []string {
	binDir := filepath.Join(rt.Dir, "bin")
	tmpDir := cfg.TempDir()
	_ = os.MkdirAll(tmpDir, 0o755)
	// Redirect TEMP/TMP/TMPDIR into DataRoot so QEMU's snapshot=on temporary
	// overlay does not write into C:\Users\<non-ASCII>\AppData\Local\Temp
	// (MinGW QEMU's open() fails with ENOENT on non-ASCII Windows usernames).
	overrides := map[string]string{
		"XDG_CONFIG_HOME": cfg.XDGConfigDir(),
		"XDG_DATA_HOME":   cfg.XDGDataDir(),
		"XDG_CACHE_HOME":  cfg.XDGCacheDir(),
		"REIMS_CTL_QEMU":  rt.QemuPath(),
		"TEMP":            tmpDir,
		"TMP":             tmpDir,
		"TMPDIR":          tmpDir,
	}
	host.ConfigureVulkanDrivers()
	defaults := ShaderCacheDefaults(cfg)
	if srv := virglRenderServerPathIfPresent(rt.Dir, runtime.GOOS); srv != "" {
		defaults["RENDER_SERVER_EXEC_PATH"] = srv
	}
	env := os.Environ()
	out := make([]string, 0, len(env)+len(overrides)+len(defaults))
	seenPath := false
	seenLDPath := false
	qemuLibDir := filepath.Join(rt.Dir, "qemu", "lib")
	hasQemuLibDir := false
	if runtime.GOOS == "linux" {
		if st, err := os.Stat(qemuLibDir); err == nil && st.IsDir() {
			hasQemuLibDir = true
		}
	}
	seenKeys := make(map[string]bool, len(env))
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		k := kv[:idx]
		v := kv[idx+1:]
		seenKeys[strings.ToUpper(k)] = true
		if strings.EqualFold(k, "PATH") {
			out = append(out, k+"="+binDir+string(os.PathListSeparator)+v)
			seenPath = true
			continue
		}
		if hasQemuLibDir && k == "LD_LIBRARY_PATH" {
			if v != "" {
				out = append(out, k+"="+qemuLibDir+string(os.PathListSeparator)+v)
			} else {
				out = append(out, k+"="+qemuLibDir)
			}
			seenLDPath = true
			continue
		}
		skip := false
		for ok := range overrides {
			if strings.EqualFold(k, ok) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	if !seenPath {
		out = append(out, "PATH="+binDir)
	}
	if hasQemuLibDir && !seenLDPath {
		out = append(out, "LD_LIBRARY_PATH="+qemuLibDir)
		seenKeys["LD_LIBRARY_PATH"] = true
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
		seenKeys[strings.ToUpper(k)] = true
	}
	for k, v := range defaults {
		if !seenKeys[strings.ToUpper(k)] {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// BuildQemuChildEnv returns a clean, isolated environment for direct QEMU / qemu-img
// invocations (e.g. qemu-virtio runtimes). It prepends qemu/bin to PATH so bundled
// UCRT64 DLLs and libvirglrenderer resolve cleanly, redirects TEMP/TMP/TMPDIR into
// DataRoot, and applies any extra per-launch overrides (such as WINQ_DMABUF_SHIM_OFF).
func BuildQemuChildEnv(cfg *config.Config, rt Installed, extra map[string]string) []string {
	qemuBinDir := filepath.Join(rt.Dir, "qemu", "bin")
	tmpDir := cfg.TempDir()
	_ = os.MkdirAll(tmpDir, 0o755)
	overrides := map[string]string{
		"TEMP":   tmpDir,
		"TMP":    tmpDir,
		"TMPDIR": tmpDir,
	}
	for k, v := range extra {
		if strings.TrimSpace(k) != "" {
			overrides[k] = v
		}
	}
	host.ConfigureVulkanDrivers()
	defaults := ShaderCacheDefaults(cfg)
	if srv := virglRenderServerPathIfPresent(rt.Dir, runtime.GOOS); srv != "" {
		defaults["RENDER_SERVER_EXEC_PATH"] = srv
	}
	env := os.Environ()
	out := make([]string, 0, len(env)+len(overrides)+len(defaults)+1)
	seenPath := false
	seenLDPath := false
	qemuLibDir := filepath.Join(rt.Dir, "qemu", "lib")
	hasQemuLibDir := false
	if runtime.GOOS == "linux" {
		if st, err := os.Stat(qemuLibDir); err == nil && st.IsDir() {
			hasQemuLibDir = true
		}
	}
	seenKeys := make(map[string]bool, len(env))
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		k := kv[:idx]
		v := kv[idx+1:]
		seenKeys[strings.ToUpper(k)] = true
		if strings.EqualFold(k, "PATH") {
			out = append(out, k+"="+qemuBinDir+string(os.PathListSeparator)+v)
			seenPath = true
			continue
		}
		if hasQemuLibDir && k == "LD_LIBRARY_PATH" {
			if v != "" {
				out = append(out, k+"="+qemuLibDir+string(os.PathListSeparator)+v)
			} else {
				out = append(out, k+"="+qemuLibDir)
			}
			seenLDPath = true
			continue
		}
		skip := false
		for ok := range overrides {
			if strings.EqualFold(k, ok) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	if !seenPath {
		out = append(out, "PATH="+qemuBinDir)
	}
	if hasQemuLibDir && !seenLDPath {
		out = append(out, "LD_LIBRARY_PATH="+qemuLibDir)
		seenKeys["LD_LIBRARY_PATH"] = true
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
		seenKeys[strings.ToUpper(k)] = true
	}
	for k, v := range defaults {
		if !seenKeys[strings.ToUpper(k)] {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// virglRenderServerPathIfPresent returns the bundled virgl_render_server path
// inside a portable Linux runtime (<rtDir>/qemu/libexec/virgl_render_server)
// when running on Linux and the executable exists on disk, so libvirglrenderer
// with Vulkan Venus enabled forks the portable render server instead of looking
// under /usr/local/libexec/virgl_render_server.
func virglRenderServerPathIfPresent(rtDir, goos string) string {
	if goos != "linux" || strings.TrimSpace(rtDir) == "" {
		return ""
	}
	cand := filepath.Join(rtDir, "qemu", "libexec", "virgl_render_server")
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		return cand
	}
	return ""
}

// InstallFromArchive verifies and atomically extracts a .tar.zst or .zip runtime archive.
func InstallFromArchive(cfg *config.Config, archivePath string) (*Installed, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	if err := verifySidecarSHA256(archivePath); err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp(cfg.RuntimesDir(), "install-*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	low := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(low, ".tar.zst"):
		if err := extractTarZst(archivePath, tmpDir); err != nil {
			return nil, err
		}
	case strings.HasSuffix(low, ".zip"):
		if err := extractZip(archivePath, tmpDir); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported archive format: %s (expected .tar.zst or .zip)", archivePath)
	}

	bundleDir, err := findBundleRoot(tmpDir)
	if err != nil {
		return nil, err
	}
	m, err := readManifest(filepath.Join(bundleDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read manifest.json: %w", err)
	}
	if m.Commit == "" {
		return nil, errors.New("manifest.json missing commit")
	}
	if err := validateRuntimePlatform(m.Platform, runtime.GOOS); err != nil {
		return nil, err
	}
	for rel, expected := range m.SHA256 {
		fp := filepath.Join(bundleDir, filepath.FromSlash(rel))
		got, err := fileSHA256(fp)
		if err != nil {
			return nil, fmt.Errorf("hash %s: %w", rel, err)
		}
		if !strings.EqualFold(got, expected) {
			return nil, fmt.Errorf("SHA256 mismatch for %s: expected %s, got %s", rel, expected, got)
		}
	}

	kind := m.EffectiveKind()
	if !isSafeRuntimeSegment(kind) {
		return nil, fmt.Errorf("invalid runtime kind %q in manifest.json", kind)
	}
	if !isSafeRuntimeSegment(m.Commit) {
		return nil, fmt.Errorf("invalid runtime commit %q in manifest.json", m.Commit)
	}
	if !IsBuiltinKind(kind) || strings.EqualFold(m.Origin, "third-party") {
		if err := ValidateThirdPartyProvenance(m); err != nil {
			return nil, err
		}
	}
	spec, registered := DefaultKindRegistry().Get(kind)
	if !registered {
		spec = KindSpec{Kind: kind, Builtin: IsBuiltinKind(kind)}
	}
	if err := validateKindRequiredFiles(bundleDir, spec, registered); err != nil {
		return nil, err
	}
	finalDir := filepath.Join(cfg.RuntimesDir(), m.Commit)
	if kind != DefaultKind {
		kindDir := filepath.Join(cfg.RuntimesDir(), kind)
		if err := os.MkdirAll(kindDir, 0o755); err != nil {
			return nil, err
		}
		finalDir = filepath.Join(kindDir, m.Commit)
	}
	release, err := lockRuntimeDirectories(cfg.RuntimesDir())
	if err != nil {
		return nil, err
	}
	defer release()
	if err := RecoverReplacementsLocked(cfg.RuntimesDir()); err != nil && !errors.Is(err, ErrAmbiguousReplacement) {
		return nil, err
	}
	if err := replaceRuntimeDirectory(bundleDir, finalDir, m.Commit, kind); err != nil {
		return nil, err
	}
	return &Installed{
		Kind:     kind,
		Commit:   m.Commit,
		Dir:      finalDir,
		Active:   kind == DefaultKind,
		Manifest: m,
	}, nil
}

func lockRuntimeDirectories(runtimesDir string) (func(), error) {
	return lockRuntimeDirectoriesContext(context.Background(), runtimesDir)
}

func lockRuntimeDirectoriesContext(ctx context.Context, runtimesDir string) (func(), error) {
	if err := os.MkdirAll(runtimesDir, 0o755); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return filelock.Acquire(ctx, filepath.Join(runtimesDir, ".lemon-unr-runtime.lock"), 0)
}

// replaceRuntimeDirectory publishes an already verified bundle. The caller
// holds the runtime directory lock. List ignores the backup's .tmp suffix.
func replaceRuntimeDirectory(bundleDir, finalDir, wantCommit, wantKind string) error {
	backupDir := finalDir + replaceBackupSuffix
	dirCommit := filepath.Base(finalDir)
	subdirKind := ""
	if wantKind != "" && !strings.EqualFold(wantKind, DefaultKind) {
		subdirKind = filepath.Base(filepath.Dir(finalDir))
	}
	_, finalErr := os.Lstat(finalDir)
	hadRuntime := finalErr == nil
	if !hadRuntime && !errors.Is(finalErr, os.ErrNotExist) {
		return fmt.Errorf("inspect installed runtime: %w", finalErr)
	}
	if hadRuntime {
		if tm, ok := readRegularRuntimeManifest(finalDir); ok {
			tCommit, tKind := manifestIdentity(tm, dirCommit, subdirKind)
			if (wantCommit != "" && tCommit != wantCommit) || (wantKind != "" && !strings.EqualFold(tKind, wantKind)) {
				return fmt.Errorf("refusing to replace runtime target %s belonging to %s/%s while installing %s/%s", finalDir, tKind, tCommit, wantKind, wantCommit)
			}
		}
	}

	preservedBackup := false
	brokenAside := ""
	if _, err := os.Lstat(backupDir); err == nil {
		bm, validBackup := readRegularRuntimeManifest(backupDir)
		if !validBackup {
			return fmt.Errorf("refusing to overwrite unidentified runtime backup path %s", backupDir)
		}
		bCommit, bKind := manifestIdentity(bm, dirCommit, subdirKind)
		if (wantCommit != "" && bCommit != wantCommit) || (wantKind != "" && !strings.EqualFold(bKind, wantKind)) {
			return fmt.Errorf("refusing to overwrite runtime backup %s belonging to %s/%s while installing %s/%s", backupDir, bKind, bCommit, wantKind, wantCommit)
		}
		if hadRuntime {
			finalMan, validFinal := isValidActivatedRuntimeDir(finalDir, dirCommit, subdirKind)
			fCommit, fKind := manifestIdentity(finalMan, dirCommit, subdirKind)
			if !validFinal || (wantCommit != "" && fCommit != wantCommit) || (wantKind != "" && !strings.EqualFold(fKind, wantKind)) {
				brokenAside = fmt.Sprintf("%s.broken-%d.tmp", finalDir, time.Now().UnixNano())
				if err := os.Rename(finalDir, brokenAside); err != nil {
					return fmt.Errorf("move damaged runtime target aside: %w", err)
				}
				preservedBackup = true
				hadRuntime = false
			} else if err := os.RemoveAll(backupDir); err != nil {
				return fmt.Errorf("clean previous runtime backup: %w", err)
			}
		} else {
			if err := os.Rename(backupDir, finalDir); err != nil {
				return fmt.Errorf("recover previous runtime from %s: %w", backupDir, err)
			}
			hadRuntime = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect runtime backup: %w", err)
	}

	if hadRuntime {
		if err := os.Rename(finalDir, backupDir); err != nil {
			return fmt.Errorf("%w: move installed runtime to backup: %w", ErrRuntimeInUse, err)
		}
	}
	if err := os.Rename(bundleDir, finalDir); err != nil {
		activateErr := fmt.Errorf("activate runtime dir: %w", err)
		if hadRuntime {
			if restoreErr := os.Rename(backupDir, finalDir); restoreErr != nil {
				return errors.Join(activateErr, fmt.Errorf("restore previous runtime from %s: %w", backupDir, restoreErr))
			}
		} else if brokenAside != "" {
			_ = os.Rename(brokenAside, finalDir)
		}
		return activateErr
	}
	if hadRuntime || preservedBackup {
		_ = os.RemoveAll(backupDir)
	}
	if brokenAside != "" {
		_ = os.RemoveAll(brokenAside)
	}
	return nil
}

func validateRuntimePlatform(manifestPlatform, hostGOOS string) error {
	plat := strings.ToLower(strings.TrimSpace(manifestPlatform))
	if plat == "" {
		return nil
	}
	goos := strings.ToLower(strings.TrimSpace(hostGOOS))
	switch goos {
	case "linux":
		if strings.HasPrefix(plat, "windows") || strings.HasPrefix(plat, "win-") || plat == "win64" {
			return fmt.Errorf("runtime archive platform %q is incompatible with current host OS %q", manifestPlatform, hostGOOS)
		}
	case "windows":
		if strings.HasPrefix(plat, "linux") {
			return fmt.Errorf("runtime archive platform %q is incompatible with current host OS %q", manifestPlatform, hostGOOS)
		}
	}
	return nil
}

func readManifest(path string) (Manifest, error) {
	var m Manifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	// Strip UTF-8 BOM if written by Windows PowerShell Set-Content -Encoding utf8.
	raw = []byte(strings.TrimPrefix(string(raw), "\uFEFF"))
	err = json.Unmarshal(raw, &m)
	return m, err
}

func findBundleRoot(dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() {
			sub := filepath.Join(dir, e.Name())
			if _, err := os.Stat(filepath.Join(sub, "manifest.json")); err == nil {
				return sub, nil
			}
		}
	}
	return "", errors.New("manifest.json not found in extracted runtime archive")
}

func verifySidecarSHA256(archivePath string) error {
	sidecar := archivePath + ".sha256"
	raw, err := os.ReadFile(sidecar)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return nil
	}
	got, err := fileSHA256(archivePath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, fields[0]) {
		return fmt.Errorf("archive SHA256 mismatch: expected %s, got %s", fields[0], got)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	return fetch.FileSHA256(path)
}

// extractTarZst decompresses and extracts a .tar.zst runtime archive in pure Go
// (no dependency on Windows tar.exe libzstd support or an external zstd binary).
func extractTarZst(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	zr, err := zstd.NewReader(f)
	if err != nil {
		return fmt.Errorf("init zstd reader: %w", err)
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	realDest, err := filepath.EvalSymlinks(cleanDest)
	if err != nil {
		realDest = cleanDest
	}

	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar.zst entry: %w", err)
		}
		switch hdr.Typeflag {
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		}

		target, isRoot, err := safeExtractPath(cleanDest, hdr.Name)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if isRoot {
				continue
			}
			if err := ensureWithinDest(realDest, filepath.Dir(target), hdr.Name); err != nil {
				return err
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if isRoot {
				return fmt.Errorf("illegal tar file path: %s", hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := ensureWithinDest(realDest, filepath.Dir(target), hdr.Name); err != nil {
				return err
			}
			mode := (os.FileMode(hdr.Mode) & 0o777) | 0o600
			if err := writeTarFile(target, tr, mode); err != nil {
				return err
			}
		case tar.TypeLink:
			if isRoot {
				return fmt.Errorf("illegal tar hardlink path: %s", hdr.Name)
			}
			linkTarget, linkIsRoot, err := safeExtractPath(cleanDest, hdr.Linkname)
			if err != nil || linkIsRoot {
				return fmt.Errorf("illegal tar hardlink target %q for %s", hdr.Linkname, hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := ensureWithinDest(realDest, filepath.Dir(target), hdr.Name); err != nil {
				return err
			}
			if err := ensureWithinDest(realDest, filepath.Dir(linkTarget), hdr.Linkname); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Link(linkTarget, target); err != nil {
				return fmt.Errorf("create hardlink %s -> %s: %w", hdr.Name, hdr.Linkname, err)
			}
		case tar.TypeSymlink:
			if isRoot {
				return fmt.Errorf("illegal tar symlink path: %s", hdr.Name)
			}
			normLink := strings.ReplaceAll(hdr.Linkname, "\\", "/")
			if normLink == "" || strings.HasPrefix(normLink, "/") || filepath.IsAbs(hdr.Linkname) || filepath.VolumeName(hdr.Linkname) != "" || filepath.VolumeName(normLink) != "" {
				return fmt.Errorf("illegal tar symlink target %q for %s", hdr.Linkname, hdr.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			realParent, err := evalWithinDest(realDest, filepath.Dir(target), hdr.Name)
			if err != nil {
				return err
			}
			resolved := filepath.Clean(filepath.Join(realParent, filepath.FromSlash(normLink)))
			if !isWithinDir(realDest, resolved) {
				return fmt.Errorf("illegal tar symlink target %q for %s", hdr.Linkname, hdr.Name)
			}
			_ = os.Remove(target)
			if err := os.Symlink(filepath.FromSlash(normLink), target); err != nil {
				// Windows without Developer Mode or admin rights denies os.Symlink;
				// fall back to copying if the target is an already-extracted regular file.
				if runtime.GOOS == "windows" {
					if copyErr := copyFileIfRegular(resolved, target); copyErr == nil {
						continue
					}
				}
				return fmt.Errorf("create symlink %s -> %s: %w", hdr.Name, hdr.Linkname, err)
			}
		default:
			return fmt.Errorf("unsupported tar entry type %q for %s", hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

func safeExtractPath(cleanDest, rawName string) (target string, isRoot bool, err error) {
	norm := strings.ReplaceAll(rawName, "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") || filepath.IsAbs(rawName) || filepath.VolumeName(rawName) != "" || filepath.VolumeName(norm) != "" {
		return "", false, fmt.Errorf("illegal tar path: %s", rawName)
	}
	clean := path.Clean(norm)
	if clean == "." {
		return cleanDest, true, nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false, fmt.Errorf("illegal tar path: %s", rawName)
	}
	target = filepath.Join(cleanDest, filepath.FromSlash(clean))
	if !isWithinDir(cleanDest, filepath.Clean(target)) {
		return "", false, fmt.Errorf("illegal tar path: %s", rawName)
	}
	return target, false, nil
}

func isWithinDir(baseDir, candidate string) bool {
	base := filepath.Clean(baseDir)
	cand := filepath.Clean(candidate)
	if cand == base {
		return true
	}
	return strings.HasPrefix(cand, base+string(os.PathSeparator))
}

func evalWithinDest(realDest, dir, entryName string) (string, error) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !isWithinDir(realDest, realDir) {
		return "", fmt.Errorf("illegal tar path (symlink escape): %s", entryName)
	}
	return realDir, nil
}

func ensureWithinDest(realDest, dir, entryName string) error {
	_, err := evalWithinDest(realDest, dir, entryName)
	return err
}

func writeTarFile(target string, r io.Reader, mode os.FileMode) error {
	_ = os.Remove(target)
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func copyFileIfRegular(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeTarFile(dst, in, (info.Mode()&0o777)|0o600)
}

func extractZip(archivePath, destDir string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		target := filepath.Join(destDir, f.Name)
		if !strings.HasPrefix(filepath.Clean(target), filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("illegal zip path: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

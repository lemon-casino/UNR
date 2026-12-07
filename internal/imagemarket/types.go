// Package imagemarket fetches live official Linux (Debian, Ubuntu, Fedora,
// openSUSE) and Android (Bliss OS, Bass OS, LineageOS x86, PrimeOS, Android-x86)
// x86-64 installation image catalogs, downloads images with HTTP Range resume
// and checksum verification, and stores them in a layered OS/distro/version
// directory tree under ImageRoot.
package imagemarket

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

const (
	OSLinux   = "linux"
	OSAndroid = "android"
)

// CatalogItem describes one downloadable official x86-64 image.
type CatalogItem struct {
	ID           string `json:"id"`
	OSKind       string `json:"os_kind"`     // "linux" | "android"
	Distro       string `json:"distro"`      // "debian" | "ubuntu" | "fedora" | "opensuse" | "bliss-os" | "android-x86"
	DistroName   string `json:"distro_name"` // Display name, e.g. "Ubuntu", "Bliss OS"
	Title        string `json:"title"`       // Human-readable title, e.g. "Ubuntu 24.04.5.1 LTS Desktop"
	Version      string `json:"version"`
	Edition      string `json:"edition,omitempty"` // "Desktop" | "Server" | "Workstation" | "KDE Plasma" | "GNOME Live" | "Netinst" | "GApps" | "FOSS"
	Arch         string `json:"arch"`              // "x86_64"
	FileName     string `json:"file_name"`
	RelPath      string `json:"rel_path"` // Forward-slash layered path under ImageRoot
	DownloadURL  string `json:"download_url"`
	ChecksumAlgo string `json:"checksum_algo,omitempty"` // "sha256" | "md5"
	Checksum     string `json:"checksum,omitempty"`
	ChecksumURL  string `json:"checksum_url,omitempty"`
	Size         int64  `json:"size"`
	Posted       string `json:"posted,omitempty"`
	Recommended  bool   `json:"recommended,omitempty"`
	OfficialHome string `json:"official_home,omitempty"`
	Notes        string `json:"notes,omitempty"`
}

// CatalogResult bundles fetched catalog items along with any non-fatal
// per-distro fetch errors so one unreachable mirror never hides other distros.
type CatalogResult struct {
	Items     []CatalogItem     `json:"items"`
	Errors    map[string]string `json:"errors,omitempty"`
	FetchedAt int64             `json:"fetched_at"`
}

// CachedImage describes one locally stored Linux or Android image (or .part
// incomplete download) inside the layered ImageRoot tree.
type CachedImage struct {
	ID         string `json:"id"` // Forward-slash relative path key under ImageRoot
	OSKind     string `json:"os_kind"`
	Distro     string `json:"distro"`
	DistroName string `json:"distro_name"`
	Version    string `json:"version,omitempty"`
	Title      string `json:"title"`
	FileName   string `json:"file_name"`
	RelPath    string `json:"rel_path"`
	Path       string `json:"path"`
	Bytes      int64  `json:"bytes"`
	Partial    bool   `json:"partial"`
	ModTime    int64  `json:"mod_time"`
}

// Progress reports bytes downloaded so far, expected total (0 when unknown),
// and an optional stage label ("downloading" | "verifying").
type Progress func(stage string, done, total int64)

// DistroDisplayName returns a polished label for a normalized distro slug.
func DistroDisplayName(distro string) string {
	switch strings.ToLower(strings.TrimSpace(distro)) {
	case "debian":
		return "Debian"
	case "ubuntu":
		return "Ubuntu"
	case "fedora":
		return "Fedora"
	case "opensuse":
		return "openSUSE"
	case "bliss-os", "blissos":
		return "Bliss OS"
	case "bass-os", "bassos", "bliss-bass":
		return "Bass OS"
	case "lineageos-x86", "lineageos-tv-x86", "lineageos":
		return "LineageOS x86"
	case "primeos":
		return "PrimeOS"
	case "android-x86":
		return "Android-x86"
	default:
		s := strings.TrimSpace(distro)
		if s == "" {
			return "Custom"
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}
}

// CleanRelPath validates and normalizes a forward-slash relative path inside
// ImageRoot, preventing path traversal, absolute paths, and drive escapes.
func CleanRelPath(rel string) (string, error) {
	raw := strings.TrimSpace(strings.ReplaceAll(rel, `\`, "/"))
	if raw == "" {
		return "", fmt.Errorf("empty relative image path")
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", fmt.Errorf("image path must be relative: %q", rel)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("invalid relative image path: %q", rel)
	}
	parts := strings.Split(cleaned, "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("image path must include OS layer: %q", rel)
	}
	osKind := strings.ToLower(parts[0])
	if osKind != OSLinux && osKind != OSAndroid {
		return "", fmt.Errorf("unsupported image OS layer %q", parts[0])
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("invalid segment %q in image path", seg)
		}
	}
	return cleaned, nil
}

// ResolveLayeredPath joins imageRoot and a validated relPath and re-verifies
// filesystem containment inside imageRoot.
func ResolveLayeredPath(imageRoot, rel string) (string, string, error) {
	root := filepath.Clean(strings.TrimSpace(imageRoot))
	if root == "" {
		return "", "", fmt.Errorf("image root directory is empty")
	}
	cleaned, err := CleanRelPath(rel)
	if err != nil {
		return "", "", err
	}
	target := filepath.Join(root, filepath.FromSlash(cleaned))
	check, err := filepath.Rel(root, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("image path escapes storage root: %q", rel)
	}
	return target, cleaned, nil
}

// sanitizePathSegment keeps version/layer directory names safe on Windows/POSIX.
func sanitizePathSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "latest"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), ".-")
	if out == "" {
		return "latest"
	}
	return out
}

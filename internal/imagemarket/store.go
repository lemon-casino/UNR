package imagemarket

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lemon-casino/UNR/internal/fetch"
)

const (
	defaultStallTimeout = 45 * time.Second
	maxImageBytes       = 32 * 1024 * 1024 * 1024 // 32 GiB sanity cap
)

var (
	sharedDownloadOnce   sync.Once
	sharedDownloadClient *http.Client
)

// defaultDownloadClient returns a tuned concurrent HTTP client suitable for
// parallel large ISO downloads (including multiple images from the same mirror).
func defaultDownloadClient() *http.Client {
	sharedDownloadOnce.Do(func() {
		tr := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   20 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   8,
			MaxConnsPerHost:       8,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			DisableCompression:    true,
		}
		sharedDownloadClient = &http.Client{Transport: tr}
	})
	return sharedDownloadClient
}

// ScanCached scans the layered Linux and Android directories under imageRoot
// and returns all cached complete and partial (.part) image files.
func ScanCached(imageRoot, osKindFilter string) ([]CachedImage, error) {
	root := filepath.Clean(strings.TrimSpace(imageRoot))
	if root == "" {
		return nil, nil
	}
	filter := strings.ToLower(strings.TrimSpace(osKindFilter))
	kinds := []string{OSLinux, OSAndroid}
	if filter == OSLinux || filter == OSAndroid {
		kinds = []string{filter}
	}

	var out []CachedImage
	for _, osKind := range kinds {
		osDir := filepath.Join(root, osKind)
		if _, err := os.Stat(osDir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		_ = filepath.WalkDir(osDir, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			base, partial := strings.CutSuffix(name, ".part")
			if !isImageFileName(base) {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			relOS, rerr := filepath.Rel(root, full)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(relOS)
			relLogical := strings.TrimSuffix(relSlash, ".part")
			distro, version := inferLayers(relLogical)
			out = append(out, CachedImage{
				ID:         relSlash,
				OSKind:     osKind,
				Distro:     distro,
				DistroName: DistroDisplayName(distro),
				Version:    version,
				Title:      inferTitle(distro, version, base),
				FileName:   base,
				RelPath:    relSlash,
				Path:       full,
				Bytes:      info.Size(),
				Partial:    partial,
				ModTime:    info.ModTime().UnixMilli(),
			})
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OSKind != out[j].OSKind {
			return out[i].OSKind > out[j].OSKind
		}
		if out[i].ModTime != out[j].ModTime {
			return out[i].ModTime > out[j].ModTime
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out, nil
}

func isImageFileName(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".iso", ".img", ".qcow2", ".raw"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func inferLayers(relSlash string) (distro, version string) {
	parts := strings.Split(relSlash, "/")
	// Expected: <os>/<distro>/<version>/<file> or <os>/<distro>/<file>
	if len(parts) >= 4 {
		return parts[1], parts[2]
	}
	if len(parts) == 3 {
		return parts[1], ""
	}
	return "custom", ""
}

func inferTitle(distro, version, fileName string) string {
	dn := DistroDisplayName(distro)
	if version != "" && !strings.EqualFold(version, "latest") {
		return fmt.Sprintf("%s %s", dn, version)
	}
	return strings.TrimSuffix(fileName, path.Ext(fileName))
}

// Download downloads item into its layered location under imageRoot with HTTP
// Range resume, HTML-error guard, and SHA-256 / MD5 integrity verification.
func Download(ctx context.Context, client *http.Client, imageRoot string, item CatalogItem, onProgress Progress) (string, error) {
	if onProgress == nil {
		onProgress = func(string, int64, int64) {}
	}
	if err := validateDownloadURL(item.DownloadURL); err != nil {
		return "", err
	}
	finalPath, _, err := ResolveLayeredPath(imageRoot, item.RelPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return "", err
	}
	if client == nil {
		client = defaultDownloadClient()
	}

	part := finalPath + ".part"
	var initialHave int64
	if st, serr := os.Stat(part); serr == nil && !st.IsDir() && st.Size() <= maxImageBytes {
		initialHave = st.Size()
	}
	onProgress("downloading", initialHave, item.Size)

	// Resolve strongest available expected checksum (prefer SHA-256, fallback MD5).
	algo := strings.ToLower(strings.TrimSpace(item.ChecksumAlgo))
	want := strings.ToLower(strings.TrimSpace(item.Checksum))
	if (algo != "sha256" || want == "") && strings.TrimSpace(item.ChecksumURL) != "" {
		if sha, serr := fetchRemoteSHA256(ctx, client, item.ChecksumURL, item.FileName); serr == nil && sha != "" {
			algo = "sha256"
			want = sha
		}
	}

	// Reuse an already complete file if it matches the expected checksum.
	if st, serr := os.Stat(finalPath); serr == nil && !st.IsDir() {
		if want == "" {
			onProgress("downloading", st.Size(), st.Size())
			return finalPath, nil
		}
		if ok, _ := verifyFile(finalPath, algo, want); ok {
			onProgress("downloading", st.Size(), st.Size())
			return finalPath, nil
		}
	}

	name := filepath.Base(finalPath)

	for attempt := 0; ; attempt++ {
		var have int64
		if st, serr := os.Stat(part); serr == nil && !st.IsDir() {
			if st.Size() > maxImageBytes {
				_ = os.Remove(part)
			} else {
				have = st.Size()
			}
		}

		reqCtx, cancelReq := context.WithCancel(ctx)
		req, err := fetch.NewRequest(reqCtx, item.DownloadURL)
		if err != nil {
			cancelReq()
			return "", err
		}
		if have > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
		}
		resp, err := client.Do(req)
		if err != nil {
			cancelReq()
			return "", fmt.Errorf("download %s: %w", name, err)
		}

		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if strings.Contains(ct, "text/html") {
			resp.Body.Close()
			cancelReq()
			return "", fmt.Errorf("download %s: mirror returned HTML page instead of image binary", name)
		}

		flags := os.O_CREATE | os.O_WRONLY
		switch resp.StatusCode {
		case http.StatusPartialContent:
			flags |= os.O_APPEND
		case http.StatusOK:
			have = 0
			flags |= os.O_TRUNC
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			cancelReq()
			_ = os.Remove(part)
			if attempt > 0 {
				return "", fmt.Errorf("download %s: HTTP 416", name)
			}
			continue
		default:
			resp.Body.Close()
			cancelReq()
			return "", fmt.Errorf("download %s: HTTP %d", name, resp.StatusCode)
		}

		total := item.Size
		if resp.ContentLength > 0 {
			total = have + resp.ContentLength
		}
		if total > maxImageBytes {
			resp.Body.Close()
			cancelReq()
			return "", fmt.Errorf("download %s: size %d exceeds safety cap", name, total)
		}

		err = streamPart(resp.Body, cancelReq, part, flags, have, total, name, onProgress)
		resp.Body.Close()
		cancelReq()
		if err != nil {
			return "", err
		}
		break
	}

	if want != "" {
		st, _ := os.Stat(part)
		var sz int64
		if st != nil {
			sz = st.Size()
		}
		onProgress("verifying", sz, sz)
		ok, got := verifyFile(part, algo, want)
		if !ok {
			_ = os.Remove(part)
			return "", fmt.Errorf("%s: %s mismatch (expected %s, got %s); download discarded", name, strings.ToUpper(algo), want, got)
		}
	}

	// On Windows os.Rename fails if finalPath already exists (e.g. stale mismatched file).
	_ = os.Remove(finalPath)
	if err := os.Rename(part, finalPath); err != nil {
		return "", err
	}
	return finalPath, nil
}

func validateDownloadURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return fmt.Errorf("invalid image download URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	return nil
}

func fetchRemoteSHA256(ctx context.Context, client *http.Client, shaURL, fileName string) (string, error) {
	if err := validateDownloadURL(shaURL); err != nil {
		return "", err
	}
	subCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := fetch.NewRequest(subCtx, shaURL)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return "", err
	}
	entries := parseSHA256Sums(string(raw))
	for _, e := range entries {
		if strings.EqualFold(path.Base(e.File), fileName) {
			return e.Hash, nil
		}
	}
	if len(entries) == 1 {
		return entries[0].Hash, nil
	}
	return "", fmt.Errorf("sha256 not found for %s", fileName)
}

func streamPart(body io.Reader, cancelReq context.CancelFunc, part string, flags int, have, total int64, name string, onProgress Progress) error {
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	var stalled atomic.Bool
	timer := time.AfterFunc(defaultStallTimeout, func() {
		stalled.Store(true)
		cancelReq()
	})
	defer timer.Stop()

	done := have
	onProgress("downloading", done, total)
	buf := make([]byte, 256*1024)
	last := time.Now()
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			timer.Reset(defaultStallTimeout)
			if done+int64(n) > maxImageBytes {
				f.Close()
				_ = os.Remove(part)
				return fmt.Errorf("download %s: exceeds safety size limit", name)
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			done += int64(n)
			if time.Since(last) > 120*time.Millisecond {
				onProgress("downloading", done, total)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			if stalled.Load() {
				return fmt.Errorf("download %s: stalled for %s", name, defaultStallTimeout)
			}
			return fmt.Errorf("download %s: %w", name, rerr)
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	onProgress("downloading", done, total)
	return nil
}

func verifyFile(filePath, algo, want string) (bool, string) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, ""
	}
	defer f.Close()
	switch strings.ToLower(algo) {
	case "sha256":
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return false, ""
		}
		got := hex.EncodeToString(h.Sum(nil))
		return strings.EqualFold(got, want), got
	case "md5":
		h := md5.New()
		if _, err := io.Copy(h, f); err != nil {
			return false, ""
		}
		got := hex.EncodeToString(h.Sum(nil))
		return strings.EqualFold(got, want), got
	default:
		return true, ""
	}
}

// DeleteCached deletes a cached Linux or Android image (or .part file) by its
// relative layered path under imageRoot, and prunes empty version/distro folders.
func DeleteCached(imageRoot, relPath string) error {
	target, _, err := ResolveLayeredPath(imageRoot, relPath)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to delete directory %q", relPath)
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	// Prune empty leaf directories up to (but not deleting) <imageRoot>/<os>.
	root := filepath.Clean(imageRoot)
	cur := filepath.Dir(target)
	for i := 0; i < 3; i++ {
		if cur == root || filepath.Dir(cur) == root {
			break
		}
		entries, rerr := os.ReadDir(cur)
		if rerr != nil || len(entries) > 0 {
			break
		}
		_ = os.Remove(cur)
		cur = filepath.Dir(cur)
	}
	return nil
}

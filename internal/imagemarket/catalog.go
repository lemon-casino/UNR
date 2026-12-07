package imagemarket

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/fetch"
)

// Endpoints holds the upstream official catalog URLs. Overridden only in tests.
type Endpoints struct {
	DebianNetinstSums string
	DebianLiveSums    string
	UbuntuBase        string
	UbuntuSeries      []string
	FedoraReleases    string
	OpenSUSETWSums    string
	OpenSUSELeap156   string
	OpenSUSELeap16Dir string
	BlissOS20RSS      string
	BlissOS16RSS      string
	BlissOS15RSS      string
	BassOSReleasesAPI string
	LineageOSTVX86RSS string
	PrimeOSRSS        string
	AndroidX86RSS     string
}

// DefaultEndpoints returns official upstream mirror endpoints for Linux and Android.
func DefaultEndpoints() Endpoints {
	return Endpoints{
		DebianNetinstSums: "https://cdimage.debian.org/debian-cd/current/amd64/iso-cd/SHA256SUMS",
		DebianLiveSums:    "https://cdimage.debian.org/debian-cd/current-live/amd64/iso-hybrid/SHA256SUMS",
		UbuntuBase:        "https://releases.ubuntu.com",
		UbuntuSeries:      []string{"26.04", "24.04", "22.04"},
		FedoraReleases:    "https://fedoraproject.org/releases.json",
		OpenSUSETWSums:    "https://download.opensuse.org/tumbleweed/iso/openSUSE-Tumbleweed-DVD-x86_64-Current.iso.sha256",
		OpenSUSELeap156:   "https://download.opensuse.org/distribution/leap/15.6/iso/openSUSE-Leap-15.6-DVD-x86_64-Current.iso.sha256",
		OpenSUSELeap16Dir: "https://download.opensuse.org/distribution/leap/16.0/offline/",
		BlissOS20RSS:      "https://sourceforge.net/projects/blissos-dev/rss?path=/Official/BlissOS20",
		BlissOS16RSS:      "https://sourceforge.net/projects/blissos-x86/rss?path=/Official/BlissOS16",
		BlissOS15RSS:      "https://sourceforge.net/projects/blissos-x86/rss?path=/Official/BlissOS15",
		BassOSReleasesAPI: "https://api.github.com/repos/Bliss-Bass/Bass-OS-releases/releases?per_page=25",
		LineageOSTVX86RSS: "https://sourceforge.net/projects/lineageos-tv-x86/rss",
		PrimeOSRSS:        "https://sourceforge.net/projects/primeos/rss",
		AndroidX86RSS:     "https://sourceforge.net/projects/android-x86/rss?path=/Release%209.0",
	}
}

// CatalogClient queries official upstream Linux and Android image catalogs.
type CatalogClient struct {
	HTTP      *http.Client
	Endpoints Endpoints
	SkipHEAD  bool // disables optional Content-Length HEAD probing (useful in unit tests)
}

// NewCatalogClient returns a CatalogClient with sensible timeouts and official endpoints.
func NewCatalogClient(httpClient *http.Client) *CatalogClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &CatalogClient{
		HTTP:      httpClient,
		Endpoints: DefaultEndpoints(),
	}
}

// Fetch retrieves official image metadata for osKind ("linux", "android", or "" for both).
func (c *CatalogClient) Fetch(ctx context.Context, osKind string) *CatalogResult {
	kind := strings.ToLower(strings.TrimSpace(osKind))
	type job struct {
		distro string
		fn     func(context.Context) ([]CatalogItem, error)
	}
	var jobs []job
	if kind == "" || kind == "all" || kind == OSLinux {
		jobs = append(jobs,
			job{distro: "ubuntu", fn: c.fetchUbuntu},
			job{distro: "debian", fn: c.fetchDebian},
			job{distro: "fedora", fn: c.fetchFedora},
			job{distro: "opensuse", fn: c.fetchOpenSUSE},
		)
	}
	if kind == "" || kind == "all" || kind == OSAndroid {
		jobs = append(jobs,
			job{distro: "bliss-os", fn: c.fetchBlissOS},
			job{distro: "bass-os", fn: c.fetchBassOS},
			job{distro: "lineageos-x86", fn: c.fetchLineageOSX86},
			job{distro: "primeos", fn: c.fetchPrimeOS},
			job{distro: "android-x86", fn: c.fetchAndroidX86},
		)
	}

	var (
		mu    sync.Mutex
		items []CatalogItem
		errs  = make(map[string]string)
		wg    sync.WaitGroup
	)
	for _, j := range jobs {
		j := j
		wg.Add(1)
		go func() {
			defer wg.Done()
			subCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
			defer cancel()
			got, err := j.fn(subCtx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[j.distro] = err.Error()
			}
			items = append(items, got...)
		}()
	}
	wg.Wait()

	// Fill missing ISO sizes concurrently with fast bounded HEAD probes.
	if !c.SkipHEAD && len(items) > 0 {
		c.probeMissingSizes(ctx, items)
	}

	sortCatalogItems(items)
	res := &CatalogResult{
		Items:     items,
		FetchedAt: time.Now().UnixMilli(),
	}
	if len(errs) > 0 {
		res.Errors = errs
	}
	return res
}

func sortCatalogItems(items []CatalogItem) {
	distroOrder := map[string]int{
		"ubuntu":        1,
		"debian":        2,
		"fedora":        3,
		"opensuse":      4,
		"bliss-os":      10,
		"bass-os":       11,
		"lineageos-x86": 12,
		"primeos":       13,
		"android-x86":   14,
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.OSKind != b.OSKind {
			return a.OSKind > b.OSKind // linux before android when combined
		}
		da, db := distroOrder[a.Distro], distroOrder[b.Distro]
		if da != db {
			return da < db
		}
		if a.Recommended != b.Recommended {
			return a.Recommended
		}
		if cmp := compareNumericVersion(a.Version, b.Version); cmp != 0 {
			return cmp > 0
		}
		return a.Title < b.Title
	})
}

func (c *CatalogClient) httpGetText(ctx context.Context, url string, maxBytes int64) (string, error) {
	req, err := fetch.NewRequest(ctx, url)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (c *CatalogClient) probeMissingSizes(ctx context.Context, items []CatalogItem) {
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	headClient := &http.Client{Timeout: 4 * time.Second}
	if c.HTTP != nil && c.HTTP.Transport != nil {
		headClient.Transport = c.HTTP.Transport
	}
	for i := range items {
		if items[i].Size > 0 || items[i].DownloadURL == "" {
			continue
		}
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(pctx, http.MethodHead, items[idx].DownloadURL, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "lemon-unr")
			resp, err := headClient.Do(req)
			if err != nil {
				return
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
				items[idx].Size = resp.ContentLength
			}
		}()
	}
	wg.Wait()
}

// ── SHA256SUMS line parser ───────────────────────────────────────────────────

type sumEntry struct {
	Hash string
	File string
}

func parseSHA256Sums(text string) []sumEntry {
	var out []sumEntry
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		h := strings.ToLower(fields[0])
		if len(h) != 64 || !isHex(h) {
			continue
		}
		f := strings.TrimPrefix(fields[1], "*")
		f = strings.TrimPrefix(f, "./")
		out = append(out, sumEntry{Hash: h, File: f})
	}
	return out
}

func isHex(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

// compareNumericVersion compares dot-separated version strings ("24.04.5.1" vs "24.04.4").
func compareNumericVersion(a, b string) int {
	pa := strings.FieldsFunc(a, func(r rune) bool { return r == '.' || r == '-' })
	pb := strings.FieldsFunc(b, func(r rune) bool { return r == '.' || r == '-' })
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		na, ea := strconv.Atoi(sa)
		nb, eb := strconv.Atoi(sb)
		if ea == nil && eb == nil {
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			continue
		}
		if sa != sb {
			if sa < sb {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ── Debian ───────────────────────────────────────────────────────────────────

var (
	reDebianNetinst = regexp.MustCompile(`^debian-([0-9]+\.[0-9]+(?:\.[0-9]+)?)-amd64-netinst\.iso$`)
	reDebianLive    = regexp.MustCompile(`^debian-live-([0-9]+\.[0-9]+(?:\.[0-9]+)?)-amd64-(gnome|kde|xfce)\.iso$`)
)

func (c *CatalogClient) fetchDebian(ctx context.Context) ([]CatalogItem, error) {
	var (
		items   []CatalogItem
		lastErr error
	)
	if c.Endpoints.DebianLiveSums != "" {
		text, err := c.httpGetText(ctx, c.Endpoints.DebianLiveSums, 512*1024)
		if err != nil {
			lastErr = err
		} else {
			base := strings.TrimSuffix(c.Endpoints.DebianLiveSums, "SHA256SUMS")
			for _, e := range parseSHA256Sums(text) {
				m := reDebianLive.FindStringSubmatch(e.File)
				if m == nil {
					continue
				}
				ver, de := m[1], m[2]
				edition := "GNOME Live"
				rec := false
				switch de {
				case "gnome":
					edition = "GNOME Live"
					rec = true
				case "kde":
					edition = "KDE Plasma Live"
				case "xfce":
					edition = "Xfce Live"
				}
				items = append(items, CatalogItem{
					ID:           fmt.Sprintf("linux/debian/%s/live-%s", ver, de),
					OSKind:       OSLinux,
					Distro:       "debian",
					DistroName:   "Debian",
					Title:        fmt.Sprintf("Debian %s (%s)", ver, edition),
					Version:      ver,
					Edition:      edition,
					Arch:         "x86_64",
					FileName:     e.File,
					RelPath:      path.Join(OSLinux, "debian", sanitizePathSegment(ver), e.File),
					DownloadURL:  base + e.File,
					ChecksumAlgo: "sha256",
					Checksum:     e.Hash,
					Recommended:  rec,
					OfficialHome: "https://www.debian.org/",
				})
			}
		}
	}
	if c.Endpoints.DebianNetinstSums != "" {
		text, err := c.httpGetText(ctx, c.Endpoints.DebianNetinstSums, 256*1024)
		if err != nil {
			lastErr = err
		} else {
			base := strings.TrimSuffix(c.Endpoints.DebianNetinstSums, "SHA256SUMS")
			for _, e := range parseSHA256Sums(text) {
				m := reDebianNetinst.FindStringSubmatch(e.File)
				if m == nil {
					continue
				}
				ver := m[1]
				items = append(items, CatalogItem{
					ID:           fmt.Sprintf("linux/debian/%s/netinst", ver),
					OSKind:       OSLinux,
					Distro:       "debian",
					DistroName:   "Debian",
					Title:        fmt.Sprintf("Debian %s Netinst", ver),
					Version:      ver,
					Edition:      "Netinst",
					Arch:         "x86_64",
					FileName:     e.File,
					RelPath:      path.Join(OSLinux, "debian", sanitizePathSegment(ver), e.File),
					DownloadURL:  base + e.File,
					ChecksumAlgo: "sha256",
					Checksum:     e.Hash,
					OfficialHome: "https://www.debian.org/",
				})
			}
		}
	}
	if len(items) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return items, nil
}

// ── Ubuntu ───────────────────────────────────────────────────────────────────

var (
	reUbuntuDesktop = regexp.MustCompile(`^ubuntu-([0-9]+\.[0-9]+(?:\.[0-9]+)*)-desktop-amd64\.iso$`)
	reUbuntuServer  = regexp.MustCompile(`^ubuntu-([0-9]+\.[0-9]+(?:\.[0-9]+)*)-live-server-amd64\.iso$`)
)

func (c *CatalogClient) fetchUbuntu(ctx context.Context) ([]CatalogItem, error) {
	base := strings.TrimRight(c.Endpoints.UbuntuBase, "/")
	seriesList := c.Endpoints.UbuntuSeries
	if len(seriesList) == 0 {
		seriesList = []string{"26.04", "24.04", "22.04"}
	}
	var (
		items          []CatalogItem
		lastErr        error
		markedRec      bool
	)
	for _, series := range seriesList {
		sumsURL := fmt.Sprintf("%s/%s/SHA256SUMS", base, series)
		text, err := c.httpGetText(ctx, sumsURL, 256*1024)
		if err != nil {
			lastErr = err
			continue
		}
		var bestDesktop, bestServer *struct {
			ver  string
			file string
			hash string
		}
		for _, e := range parseSHA256Sums(text) {
			if m := reUbuntuDesktop.FindStringSubmatch(e.File); m != nil {
				if bestDesktop == nil || compareNumericVersion(m[1], bestDesktop.ver) > 0 {
					bestDesktop = &struct{ ver, file, hash string }{m[1], e.File, e.Hash}
				}
			} else if m := reUbuntuServer.FindStringSubmatch(e.File); m != nil {
				if bestServer == nil || compareNumericVersion(m[1], bestServer.ver) > 0 {
					bestServer = &struct{ ver, file, hash string }{m[1], e.File, e.Hash}
				}
			}
		}
		if bestDesktop != nil {
			rec := !markedRec
			markedRec = true
			items = append(items, CatalogItem{
				ID:           fmt.Sprintf("linux/ubuntu/%s/desktop", series),
				OSKind:       OSLinux,
				Distro:       "ubuntu",
				DistroName:   "Ubuntu",
				Title:        fmt.Sprintf("Ubuntu %s LTS Desktop", bestDesktop.ver),
				Version:      bestDesktop.ver,
				Edition:      "Desktop LTS",
				Arch:         "x86_64",
				FileName:     bestDesktop.file,
				RelPath:      path.Join(OSLinux, "ubuntu", sanitizePathSegment(series), bestDesktop.file),
				DownloadURL:  fmt.Sprintf("%s/%s/%s", base, series, bestDesktop.file),
				ChecksumAlgo: "sha256",
				Checksum:     bestDesktop.hash,
				Recommended:  rec,
				OfficialHome: "https://ubuntu.com/download/desktop",
			})
		}
		if bestServer != nil {
			items = append(items, CatalogItem{
				ID:           fmt.Sprintf("linux/ubuntu/%s/server", series),
				OSKind:       OSLinux,
				Distro:       "ubuntu",
				DistroName:   "Ubuntu",
				Title:        fmt.Sprintf("Ubuntu %s LTS Server", bestServer.ver),
				Version:      bestServer.ver,
				Edition:      "Server LTS",
				Arch:         "x86_64",
				FileName:     bestServer.file,
				RelPath:      path.Join(OSLinux, "ubuntu", sanitizePathSegment(series), bestServer.file),
				DownloadURL:  fmt.Sprintf("%s/%s/%s", base, series, bestServer.file),
				ChecksumAlgo: "sha256",
				Checksum:     bestServer.hash,
				OfficialHome: "https://ubuntu.com/download/server",
			})
		}
	}
	if len(items) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return items, nil
}

// ── Fedora ───────────────────────────────────────────────────────────────────

type fedoraEntry struct {
	Version    string `json:"version"`
	Arch       string `json:"arch"`
	Link       string `json:"link"`
	Variant    string `json:"variant"`
	Subvariant string `json:"subvariant"`
	SHA256     string `json:"sha256"`
	Size       string `json:"size"`
}

func (c *CatalogClient) fetchFedora(ctx context.Context) ([]CatalogItem, error) {
	text, err := c.httpGetText(ctx, c.Endpoints.FedoraReleases, 2*1024*1024)
	if err != nil {
		return nil, err
	}
	var entries []fedoraEntry
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		return nil, fmt.Errorf("parse fedora releases.json: %w", err)
	}

	// Collect stable numeric versions for x86_64 ISOs.
	verSet := map[int]bool{}
	var filtered []fedoraEntry
	for _, e := range entries {
		if e.Arch != "x86_64" || !strings.HasSuffix(strings.ToLower(e.Link), ".iso") {
			continue
		}
		if strings.Contains(strings.ToLower(e.Version), "beta") {
			continue
		}
		vnum, verr := strconv.Atoi(strings.TrimSpace(e.Version))
		if verr != nil || vnum <= 0 {
			continue
		}
		switch {
		case e.Variant == "Workstation" && e.Subvariant == "Workstation":
		case e.Variant == "KDE" && e.Subvariant == "KDE":
		case e.Variant == "Server" && e.Subvariant == "Server_DVD":
		default:
			continue
		}
		verSet[vnum] = true
		filtered = append(filtered, e)
	}
	var versions []int
	for v := range verSet {
		versions = append(versions, v)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(versions)))
	if len(versions) > 2 {
		versions = versions[:2]
	}
	keepVer := map[int]bool{}
	for _, v := range versions {
		keepVer[v] = true
	}
	latestVer := 0
	if len(versions) > 0 {
		latestVer = versions[0]
	}

	seen := map[string]bool{}
	var items []CatalogItem
	for _, e := range filtered {
		vnum, _ := strconv.Atoi(strings.TrimSpace(e.Version))
		if !keepVer[vnum] {
			continue
		}
		slug := strings.ToLower(e.Variant)
		key := fmt.Sprintf("%d/%s", vnum, slug)
		if seen[key] {
			continue
		}
		seen[key] = true
		fileName := path.Base(e.Link)
		sz, _ := strconv.ParseInt(strings.TrimSpace(e.Size), 10, 64)
		edition := e.Variant
		if e.Variant == "KDE" {
			edition = "KDE Plasma"
		} else if e.Variant == "Workstation" {
			edition = "Workstation (GNOME)"
		} else if e.Variant == "Server" {
			edition = "Server DVD"
		}
		items = append(items, CatalogItem{
			ID:           fmt.Sprintf("linux/fedora/%d/%s", vnum, slug),
			OSKind:       OSLinux,
			Distro:       "fedora",
			DistroName:   "Fedora",
			Title:        fmt.Sprintf("Fedora %d %s", vnum, edition),
			Version:      strconv.Itoa(vnum),
			Edition:      edition,
			Arch:         "x86_64",
			FileName:     fileName,
			RelPath:      path.Join(OSLinux, "fedora", strconv.Itoa(vnum), fileName),
			DownloadURL:  e.Link,
			ChecksumAlgo: "sha256",
			Checksum:     strings.ToLower(strings.TrimSpace(e.SHA256)),
			Size:         sz,
			Recommended:  vnum == latestVer && e.Variant == "Workstation",
			OfficialHome: "https://fedoraproject.org/",
		})
	}
	return items, nil
}

// ── openSUSE ─────────────────────────────────────────────────────────────────

var reOpenSUSELeap16ISO = regexp.MustCompile(`href="(?:\./)?(Leap-16\.0-offline-installer-x86_64(?:-Build[0-9.]+)?\.install\.iso)"`)

func (c *CatalogClient) fetchOpenSUSE(ctx context.Context) ([]CatalogItem, error) {
	var (
		items   []CatalogItem
		lastErr error
	)
	// 1. Tumbleweed (Rolling)
	if c.Endpoints.OpenSUSETWSums != "" {
		text, err := c.httpGetText(ctx, c.Endpoints.OpenSUSETWSums, 64*1024)
		if err != nil {
			lastErr = err
		} else if sums := parseSHA256Sums(text); len(sums) > 0 {
			e := sums[0]
			base := c.Endpoints.OpenSUSETWSums[:strings.LastIndex(c.Endpoints.OpenSUSETWSums, "/")+1]
			ver := "Tumbleweed"
			if idx := strings.Index(e.File, "Snapshot"); idx >= 0 {
				tail := e.File[idx:]
				if dash := strings.IndexByte(tail, '-'); dash > 0 {
					ver = tail[:dash]
				}
			}
			items = append(items, CatalogItem{
				ID:           "linux/opensuse/tumbleweed/dvd",
				OSKind:       OSLinux,
				Distro:       "opensuse",
				DistroName:   "openSUSE",
				Title:        fmt.Sprintf("openSUSE Tumbleweed (%s)", ver),
				Version:      ver,
				Edition:      "Rolling DVD",
				Arch:         "x86_64",
				FileName:     e.File,
				RelPath:      path.Join(OSLinux, "opensuse", "tumbleweed", e.File),
				DownloadURL:  base + "openSUSE-Tumbleweed-DVD-x86_64-Current.iso",
				ChecksumAlgo: "sha256",
				Checksum:     e.Hash,
				Recommended:  true,
				OfficialHome: "https://get.opensuse.org/tumbleweed/",
			})
		}
	}
	// 2. Leap 16.0 Offline Installer
	if c.Endpoints.OpenSUSELeap16Dir != "" {
		html, err := c.httpGetText(ctx, c.Endpoints.OpenSUSELeap16Dir, 512*1024)
		if err != nil {
			lastErr = err
		} else {
			matches := reOpenSUSELeap16ISO.FindAllStringSubmatch(html, -1)
			chosen := ""
			for _, m := range matches {
				if strings.Contains(m[1], "-Build") {
					chosen = m[1]
					break
				}
				if chosen == "" {
					chosen = m[1]
				}
			}
			if chosen != "" {
				base := strings.TrimRight(c.Endpoints.OpenSUSELeap16Dir, "/") + "/"
				items = append(items, CatalogItem{
					ID:           "linux/opensuse/leap-16.0/offline",
					OSKind:       OSLinux,
					Distro:       "opensuse",
					DistroName:   "openSUSE",
					Title:        "openSUSE Leap 16.0 Offline",
					Version:      "16.0",
					Edition:      "Offline Installer",
					Arch:         "x86_64",
					FileName:     chosen,
					RelPath:      path.Join(OSLinux, "opensuse", "leap-16.0", chosen),
					DownloadURL:  base + chosen,
					OfficialHome: "https://get.opensuse.org/leap/16.0/",
				})
			}
		}
	}
	// 3. Leap 15.6 DVD
	if c.Endpoints.OpenSUSELeap156 != "" {
		text, err := c.httpGetText(ctx, c.Endpoints.OpenSUSELeap156, 64*1024)
		if err != nil {
			lastErr = err
		} else if sums := parseSHA256Sums(text); len(sums) > 0 {
			e := sums[0]
			base := c.Endpoints.OpenSUSELeap156[:strings.LastIndex(c.Endpoints.OpenSUSELeap156, "/")+1]
			items = append(items, CatalogItem{
				ID:           "linux/opensuse/leap-15.6/dvd",
				OSKind:       OSLinux,
				Distro:       "opensuse",
				DistroName:   "openSUSE",
				Title:        "openSUSE Leap 15.6 DVD",
				Version:      "15.6",
				Edition:      "Stable DVD",
				Arch:         "x86_64",
				FileName:     e.File,
				RelPath:      path.Join(OSLinux, "opensuse", "leap-15.6", e.File),
				DownloadURL:  base + "openSUSE-Leap-15.6-DVD-x86_64-Current.iso",
				ChecksumAlgo: "sha256",
				Checksum:     e.Hash,
				OfficialHome: "https://get.opensuse.org/leap/15.6/",
			})
		}
	}
	if len(items) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return items, nil
}

// ── SourceForge RSS (Bliss OS & Android-x86) ─────────────────────────────────

type sfRSS struct {
	Channel struct {
		Items []sfRSSItem `xml:"item"`
	} `xml:"channel"`
}

type sfRSSItem struct {
	Title   string     `xml:"title"`
	Link    string     `xml:"link"`
	PubDate string     `xml:"pubDate"`
	Content *sfContent `xml:"http://video.search.yahoo.com/mrss/ content"`
}

type sfContent struct {
	URL      string  `xml:"url,attr"`
	FileSize int64   `xml:"filesize,attr"`
	Hash     *sfHash `xml:"http://video.search.yahoo.com/mrss/ hash"`
}

type sfHash struct {
	Algo  string `xml:"algo,attr"`
	Value string `xml:",chardata"`
}

func (c *CatalogClient) parseSourceForgeRSS(ctx context.Context, url string) ([]sfRSSItem, error) {
	raw, err := c.httpGetText(ctx, url, 2*1024*1024)
	if err != nil {
		return nil, err
	}
	var doc sfRSS
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, fmt.Errorf("parse SourceForge RSS: %w", err)
	}
	return doc.Channel.Items, nil
}

func formatRSSDate(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{
		"Mon, 02 Jan 2006 15:04:05 MST",
		"Mon, 2 Jan 2006 15:04:05 MST",
		time.RFC1123,
		time.RFC1123Z,
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

var (
	reBlissGeneric = regexp.MustCompile(`^Bliss-v([0-9]+\.[0-9]+(?:\.[0-9]+)?)-x86_64-OFFICIAL-(gapps|foss|opengapps)-[0-9]+\.iso$`)
	reBliss20      = regexp.MustCompile(`^BlissOS-v([0-9]+\.[0-9]+(?:\.[0-9]+)?)-x86_64_tablet-OFFICIAL-([a-z0-9]+)(?:-([A-Za-z0-9]+))?-([0-9]+)\.iso$`)
)

func indexRSSSHA256(rssItems []sfRSSItem) map[string]string {
	shaURLs := map[string]string{}
	for _, it := range rssItems {
		title := strings.TrimSpace(it.Title)
		lower := strings.ToLower(title)
		switch {
		case strings.HasSuffix(lower, ".iso.sha256sum"):
			isoName := strings.TrimSuffix(path.Base(title), ".sha256sum")
			shaURLs[strings.ToLower(isoName)] = strings.TrimSpace(it.Link)
		case strings.HasSuffix(lower, ".iso.sha256"):
			isoName := strings.TrimSuffix(path.Base(title), ".sha256")
			shaURLs[strings.ToLower(isoName)] = strings.TrimSpace(it.Link)
		}
	}
	return shaURLs
}

func rssContentMeta(it sfRSSItem) (dlURL string, size int64, md5Hash string) {
	dlURL = strings.TrimSpace(it.Link)
	if it.Content != nil {
		size = it.Content.FileSize
		if it.Content.URL != "" {
			dlURL = strings.TrimSpace(it.Content.URL)
		}
		if it.Content.Hash != nil && strings.EqualFold(it.Content.Hash.Algo, "md5") {
			md5Hash = strings.ToLower(strings.TrimSpace(it.Content.Hash.Value))
		}
	}
	return dlURL, size, md5Hash
}

func (c *CatalogClient) fetchBlissOS(ctx context.Context) ([]CatalogItem, error) {
	feeds := []struct {
		url         string
		androidName string
		isLatest    bool
	}{
		{url: c.Endpoints.BlissOS16RSS, androidName: "Android 13", isLatest: true},
		{url: c.Endpoints.BlissOS15RSS, androidName: "Android 12L", isLatest: false},
	}

	var (
		items   []CatalogItem
		lastErr error
	)
	for _, feed := range feeds {
		if feed.url == "" {
			continue
		}
		rssItems, err := c.parseSourceForgeRSS(ctx, feed.url)
		if err != nil {
			lastErr = err
			continue
		}
		shaURLs := indexRSSSHA256(rssItems)

		// Pick the newest Generic build per flavor (gapps / foss).
		picked := map[string]CatalogItem{}
		for _, it := range rssItems {
			title := strings.TrimSpace(it.Title)
			if !strings.Contains(title, "/Generic/") {
				continue
			}
			fileName := path.Base(title)
			m := reBlissGeneric.FindStringSubmatch(fileName)
			if m == nil {
				continue
			}
			ver, flavor := m[1], strings.ToLower(m[2])
			edition := "FOSS"
			if flavor == "gapps" || flavor == "opengapps" {
				edition = "GApps"
			}
			key := ver + "/" + edition
			if existing, ok := picked[key]; ok && compareNumericVersion(existing.Version, ver) >= 0 {
				continue
			}
			dlURL, sz, md5Hash := rssContentMeta(it)
			item := CatalogItem{
				ID:           fmt.Sprintf("android/bliss-os/%s/%s", ver, strings.ToLower(edition)),
				OSKind:       OSAndroid,
				Distro:       "bliss-os",
				DistroName:   "Bliss OS",
				Title:        fmt.Sprintf("Bliss OS %s (%s · %s)", ver, feed.androidName, edition),
				Version:      ver,
				Edition:      fmt.Sprintf("%s · %s", feed.androidName, edition),
				Arch:         "x86_64",
				FileName:     fileName,
				RelPath:      path.Join(OSAndroid, "bliss-os", sanitizePathSegment(ver), fileName),
				DownloadURL:  dlURL,
				ChecksumAlgo: "md5",
				Checksum:     md5Hash,
				ChecksumURL:  shaURLs[strings.ToLower(fileName)],
				Size:         sz,
				Posted:       formatRSSDate(it.PubDate),
				Recommended:  feed.isLatest && edition == "GApps",
				OfficialHome: "https://blissos.org/",
			}
			picked[key] = item
		}
		// Keep at most 1 GApps and 1 FOSS (newest version) per major release.
		bestByEdition := map[string]CatalogItem{}
		for _, it := range picked {
			ed := "foss"
			if strings.Contains(it.Edition, "GApps") {
				ed = "gapps"
			}
			if prev, ok := bestByEdition[ed]; !ok || compareNumericVersion(it.Version, prev.Version) > 0 {
				bestByEdition[ed] = it
			}
		}
		for _, it := range bestByEdition {
			items = append(items, it)
		}
	}

	// Next-gen Bliss OS 20 (x86_64_tablet Vanilla / DesktopAlpha official preview).
	if c.Endpoints.BlissOS20RSS != "" {
		rssItems, err := c.parseSourceForgeRSS(ctx, c.Endpoints.BlissOS20RSS)
		if err != nil {
			lastErr = err
		} else {
			shaURLs := indexRSSSHA256(rssItems)
			type candidate struct {
				buildStamp string
				item       CatalogItem
			}
			best := map[string]candidate{}
			for _, it := range rssItems {
				fileName := path.Base(strings.TrimSpace(it.Title))
				m := reBliss20.FindStringSubmatch(fileName)
				if m == nil {
					continue
				}
				ver, flavor, variant, stamp := m[1], strings.ToLower(m[2]), m[3], m[4]
				track := flavor
				edition := "Tablet · Vanilla"
				if variant != "" {
					track = flavor + "-" + strings.ToLower(variant)
					edition = fmt.Sprintf("Tablet · %s", variant)
				} else if flavor != "vanilla" {
					edition = fmt.Sprintf("Tablet · %s", strings.ToUpper(flavor[:1])+flavor[1:])
				}
				if prev, ok := best[track]; ok {
					cmp := compareNumericVersion(ver, prev.item.Version)
					if cmp < 0 || (cmp == 0 && stamp <= prev.buildStamp) {
						continue
					}
				}
				dlURL, sz, md5Hash := rssContentMeta(it)
				best[track] = candidate{
					buildStamp: stamp,
					item: CatalogItem{
						ID:           fmt.Sprintf("android/bliss-os/%s/%s", ver, track),
						OSKind:       OSAndroid,
						Distro:       "bliss-os",
						DistroName:   "Bliss OS",
						Title:        fmt.Sprintf("Bliss OS %s (%s)", ver, edition),
						Version:      ver,
						Edition:      edition,
						Arch:         "x86_64",
						FileName:     fileName,
						RelPath:      path.Join(OSAndroid, "bliss-os", sanitizePathSegment(ver), fileName),
						DownloadURL:  dlURL,
						ChecksumAlgo: "md5",
						Checksum:     md5Hash,
						ChecksumURL:  shaURLs[strings.ToLower(fileName)],
						Size:         sz,
						Posted:       formatRSSDate(it.PubDate),
						OfficialHome: "https://blissos.org/",
					},
				}
			}
			for _, cnd := range best {
				items = append(items, cnd.item)
			}
		}
	}

	if len(items) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return items, nil
}

// ── Bass OS (GitHub Releases: Bliss-Bass/Bass-OS-releases) ───────────────────

type ghRelease struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Draft       bool   `json:"draft"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

var (
	reBassOSNew    = regexp.MustCompile(`^BassOS_(AIO|DESK|GO|KIOSK)-Android_([0-9.]+)-v([0-9.]+)-x86_64-OFFICIAL-([a-z0-9]+)-([0-9]+)\.iso$`)
	reBassOSTablet = regexp.MustCompile(`^Bass-(Tablet-MicroG|Tablet)-v([0-9.]+)-x86_64-OFFICIAL-([a-z0-9]+)-([0-9]+)\.iso$`)
)

func (c *CatalogClient) fetchBassOS(ctx context.Context) ([]CatalogItem, error) {
	if c.Endpoints.BassOSReleasesAPI == "" {
		return nil, nil
	}
	req, err := fetch.NewRequest(ctx, c.Endpoints.BassOSReleasesAPI)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, c.Endpoints.BassOSReleasesAPI)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}
	var releases []ghRelease
	if err := json.Unmarshal(raw, &releases); err != nil {
		return nil, fmt.Errorf("parse Bass OS releases: %w", err)
	}

	type candidate struct {
		stamp string
		item  CatalogItem
	}
	best := map[string]candidate{}
	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		shaByISO := map[string]string{}
		for _, a := range rel.Assets {
			lower := strings.ToLower(a.Name)
			if strings.HasSuffix(lower, ".iso.sha256") {
				shaByISO[strings.TrimSuffix(lower, ".sha256")] = a.BrowserDownloadURL
			} else if strings.HasSuffix(lower, ".iso.sha256sum") {
				shaByISO[strings.TrimSuffix(lower, ".sha256sum")] = a.BrowserDownloadURL
			}
		}
		posted := ""
		if len(rel.PublishedAt) >= 10 {
			posted = rel.PublishedAt[:10]
		}
		for _, a := range rel.Assets {
			if !strings.HasSuffix(strings.ToLower(a.Name), ".iso") {
				continue
			}
			var track, title, ver, edition, stamp string
			if m := reBassOSNew.FindStringSubmatch(a.Name); m != nil {
				kind, androidVer, v, flavor, st := m[1], m[2], m[3], strings.ToUpper(m[4]), m[5]
				track = strings.ToLower(kind)
				ver = v
				stamp = st
				label := kind
				switch kind {
				case "AIO":
					label = "All-in-One"
				case "DESK":
					label = "Desktop"
				case "GO":
					label = "Go"
				case "KIOSK":
					label = "Kiosk"
				}
				edition = fmt.Sprintf("Android %s · %s · %s", androidVer, label, flavor)
				title = fmt.Sprintf("Bass OS %s (%s · Android %s)", ver, label, androidVer)
			} else if m := reBassOSTablet.FindStringSubmatch(a.Name); m != nil {
				kind, v, flavor, st := m[1], m[2], m[3], m[4]
				track = strings.ToLower(kind)
				ver = v
				stamp = st
				label := strings.ReplaceAll(kind, "-", " ")
				edition = fmt.Sprintf("Android 12L · %s · %s", label, strings.ToUpper(flavor[:1])+flavor[1:])
				title = fmt.Sprintf("Bass OS %s (%s)", ver, label)
			} else {
				continue
			}

			if prev, ok := best[track]; ok {
				cmp := compareNumericVersion(ver, prev.item.Version)
				if cmp < 0 || (cmp == 0 && stamp <= prev.stamp) {
					continue
				}
			}
			best[track] = candidate{
				stamp: stamp,
				item: CatalogItem{
					ID:           fmt.Sprintf("android/bass-os/%s/%s", ver, track),
					OSKind:       OSAndroid,
					Distro:       "bass-os",
					DistroName:   "Bass OS",
					Title:        title,
					Version:      ver,
					Edition:      edition,
					Arch:         "x86_64",
					FileName:     a.Name,
					RelPath:      path.Join(OSAndroid, "bass-os", sanitizePathSegment(ver), a.Name),
					DownloadURL:  a.BrowserDownloadURL,
					ChecksumAlgo: "sha256",
					ChecksumURL:  shaByISO[strings.ToLower(a.Name)],
					Size:         a.Size,
					Posted:       posted,
					OfficialHome: "https://bassos.navotpala.tech/",
				},
			}
		}
	}

	items := make([]CatalogItem, 0, len(best))
	for _, cnd := range best {
		items = append(items, cnd.item)
	}
	return items, nil
}

// ── LineageOS TV x86 (SourceForge: lineageos-tv-x86) ─────────────────────────

var reLineageOSTVX86 = regexp.MustCompile(`^lineage-([0-9]+\.[0-9]+)-([0-9]{8})-[A-Za-z0-9_-]*-(x86_64_tv(?:_go)?)(?:-signed)?\.iso$`)

func lineageAndroidLabel(ver string) string {
	switch {
	case strings.HasPrefix(ver, "22."):
		return "Android 15"
	case strings.HasPrefix(ver, "21."):
		return "Android 14"
	case strings.HasPrefix(ver, "20."):
		return "Android 13"
	case strings.HasPrefix(ver, "19."):
		return "Android 12L"
	default:
		return "Android"
	}
}

func (c *CatalogClient) fetchLineageOSX86(ctx context.Context) ([]CatalogItem, error) {
	if c.Endpoints.LineageOSTVX86RSS == "" {
		return nil, nil
	}
	rssItems, err := c.parseSourceForgeRSS(ctx, c.Endpoints.LineageOSTVX86RSS)
	if err != nil {
		return nil, err
	}
	shaURLs := indexRSSSHA256(rssItems)
	type candidate struct {
		stamp string
		item  CatalogItem
	}
	best := map[string]candidate{}
	for _, it := range rssItems {
		fileName := path.Base(strings.TrimSpace(it.Title))
		m := reLineageOSTVX86.FindStringSubmatch(fileName)
		if m == nil {
			continue
		}
		ver, stamp, target := m[1], m[2], strings.ToLower(m[3])
		variantLabel := "TV"
		if target == "x86_64_tv_go" {
			variantLabel = "TV Go"
		}
		key := ver + "/" + target
		if prev, ok := best[key]; ok && stamp <= prev.stamp {
			continue
		}
		dlURL, sz, md5Hash := rssContentMeta(it)
		androidLabel := lineageAndroidLabel(ver)
		best[key] = candidate{
			stamp: stamp,
			item: CatalogItem{
				ID:           fmt.Sprintf("android/lineageos-x86/%s/%s", ver, target),
				OSKind:       OSAndroid,
				Distro:       "lineageos-x86",
				DistroName:   "LineageOS x86",
				Title:        fmt.Sprintf("LineageOS %s (%s · %s)", ver, androidLabel, variantLabel),
				Version:      ver,
				Edition:      fmt.Sprintf("%s · %s", androidLabel, variantLabel),
				Arch:         "x86_64",
				FileName:     fileName,
				RelPath:      path.Join(OSAndroid, "lineageos-x86", sanitizePathSegment(ver), fileName),
				DownloadURL:  dlURL,
				ChecksumAlgo: "md5",
				Checksum:     md5Hash,
				ChecksumURL:  shaURLs[strings.ToLower(fileName)],
				Size:         sz,
				Posted:       formatRSSDate(it.PubDate),
				OfficialHome: "https://sourceforge.net/projects/lineageos-tv-x86/",
			},
		}
	}
	items := make([]CatalogItem, 0, len(best))
	for _, cnd := range best {
		items = append(items, cnd.item)
	}
	return items, nil
}

// ── PrimeOS (SourceForge: primeos) ───────────────────────────────────────────

var (
	rePrimeOS2 = regexp.MustCompile(`^PrimeOS-([0-9]+\.[0-9]+(?:\.[0-9]+)?)-64-bit-([0-9]{8})-(BETA|STABLE|FINAL)\.iso$`)
	rePrimeOS0 = regexp.MustCompile(`^primeOS-(mainline|standard)_([0-9]+\.[0-9]+(?:\.[0-9]+)?)-([0-9]{8})\.iso$`)
)

func (c *CatalogClient) fetchPrimeOS(ctx context.Context) ([]CatalogItem, error) {
	if c.Endpoints.PrimeOSRSS == "" {
		return nil, nil
	}
	rssItems, err := c.parseSourceForgeRSS(ctx, c.Endpoints.PrimeOSRSS)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		stamp string
		item  CatalogItem
	}
	best := map[string]candidate{}
	for _, it := range rssItems {
		fileName := path.Base(strings.TrimSpace(it.Title))
		var track, ver, stamp, title, edition string
		if m := rePrimeOS2.FindStringSubmatch(fileName); m != nil {
			track = "64bit"
			ver, stamp = m[1], m[2]
			edition = "Android 11 · Desktop 64-bit"
			title = fmt.Sprintf("PrimeOS %s (Android 11 · 64-bit)", ver)
		} else if m := rePrimeOS0.FindStringSubmatch(fileName); m != nil {
			kind := strings.ToLower(m[1])
			track = kind
			ver, stamp = m[2], m[3]
			label := "Mainline"
			if kind == "standard" {
				label = "Standard"
			}
			edition = fmt.Sprintf("Android 7.1 · %s", label)
			title = fmt.Sprintf("PrimeOS %s (%s)", ver, label)
		} else {
			continue
		}
		if prev, ok := best[track]; ok {
			cmp := compareNumericVersion(ver, prev.item.Version)
			if cmp < 0 || (cmp == 0 && stamp <= prev.stamp) {
				continue
			}
		}
		dlURL, sz, md5Hash := rssContentMeta(it)
		best[track] = candidate{
			stamp: stamp,
			item: CatalogItem{
				ID:           fmt.Sprintf("android/primeos/%s/%s", ver, track),
				OSKind:       OSAndroid,
				Distro:       "primeos",
				DistroName:   "PrimeOS",
				Title:        title,
				Version:      ver,
				Edition:      edition,
				Arch:         "x86_64",
				FileName:     fileName,
				RelPath:      path.Join(OSAndroid, "primeos", sanitizePathSegment(ver), fileName),
				DownloadURL:  dlURL,
				ChecksumAlgo: "md5",
				Checksum:     md5Hash,
				Size:         sz,
				Posted:       formatRSSDate(it.PubDate),
				OfficialHome: "https://www.primeos.in/",
			},
		}
	}
	items := make([]CatalogItem, 0, len(best))
	for _, cnd := range best {
		items = append(items, cnd.item)
	}
	return items, nil
}

var reAndroidX86ISO = regexp.MustCompile(`^android-x86_64-([0-9]+\.[0-9]+-r[0-9]+)(?:-(k[0-9]+))?\.iso$`)

func (c *CatalogClient) fetchAndroidX86(ctx context.Context) ([]CatalogItem, error) {
	if c.Endpoints.AndroidX86RSS == "" {
		return nil, nil
	}
	rssItems, err := c.parseSourceForgeRSS(ctx, c.Endpoints.AndroidX86RSS)
	if err != nil {
		return nil, err
	}
	var items []CatalogItem
	for _, it := range rssItems {
		fileName := path.Base(strings.TrimSpace(it.Title))
		m := reAndroidX86ISO.FindStringSubmatch(fileName)
		if m == nil {
			continue
		}
		ver, kernel := m[1], m[2]
		edition := "Android 9 Pie"
		idSuffix := "standard"
		if kernel != "" {
			edition = fmt.Sprintf("Android 9 Pie (%s)", kernel)
			idSuffix = kernel
		}
		var sz int64
		var md5Hash string
		dlURL := strings.TrimSpace(it.Link)
		if it.Content != nil {
			sz = it.Content.FileSize
			if it.Content.URL != "" {
				dlURL = strings.TrimSpace(it.Content.URL)
			}
			if it.Content.Hash != nil && strings.EqualFold(it.Content.Hash.Algo, "md5") {
				md5Hash = strings.ToLower(strings.TrimSpace(it.Content.Hash.Value))
			}
		}
		items = append(items, CatalogItem{
			ID:           fmt.Sprintf("android/android-x86/%s/%s", ver, idSuffix),
			OSKind:       OSAndroid,
			Distro:       "android-x86",
			DistroName:   "Android-x86",
			Title:        fmt.Sprintf("Android-x86 %s%s", ver, func() string { if kernel != "" { return " (" + kernel + ")" }; return "" }()),
			Version:      ver,
			Edition:      edition,
			Arch:         "x86_64",
			FileName:     fileName,
			RelPath:      path.Join(OSAndroid, "android-x86", sanitizePathSegment(ver), fileName),
			DownloadURL:  dlURL,
			ChecksumAlgo: "md5",
			Checksum:     md5Hash,
			Size:         sz,
			Posted:       formatRSSDate(it.PubDate),
			OfficialHome: "https://www.android-x86.org/",
		})
	}
	return items, nil
}

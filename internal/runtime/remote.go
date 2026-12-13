package runtime

// Online install reads runtime packages from the Reims vGPU fork's GitHub
// Releases. A runtime release is tagged
// "runtime-<commit>" and carries:
//
//	reims-runtime-win-x64-<commit>.tar.zst
//	reims-runtime-src-<commit>.tar.zst   (matching sources, spec §7)
//	SHA256SUMS.txt
//
// A GitHub prerelease is the alpha channel (built automatically from upstream
// by CI); a full release is stable (promoted by a person after a real-host
// smoke test, spec §6). The client lists stable only unless alpha is asked for.

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/fetch"
	"github.com/lemon-casino/UNR/internal/netproxy"
)

const (
	DefaultReleasesRepo   = "lemon-casino/vgpu"
	DefaultAPIBase        = "https://api.github.com"
	DefaultWebBase        = "https://github.com"
	runtimeTagPrefix      = "runtime-"
	virtioTagPrefix       = "virtio-"
	linuxRuntimeTagPrefix = "linux-runtime-"
	linuxVirtioTagPrefix  = "linux-virtio-"
	sumsAsset             = fetch.SumsAsset
)

func parseReleaseTag(tag string) (kind, commit, archiveName, srcPrefix string, ok bool) {
	return parseReleaseTagForOS(tag, goruntime.GOOS)
}

func parseReleaseTagForOS(tag, goos string) (kind, commit, archiveName, srcPrefix string, ok bool) {
	if strings.EqualFold(strings.TrimSpace(goos), "linux") {
		switch {
		case strings.HasPrefix(tag, linuxRuntimeTagPrefix):
			commit = strings.TrimPrefix(tag, linuxRuntimeTagPrefix)
			if commit == "" {
				return "", "", "", "", false
			}
			return DefaultKind, commit, "reims-runtime-linux-x64-" + commit + ".tar.zst", "reims-runtime-linux-src-", true
		case strings.HasPrefix(tag, linuxVirtioTagPrefix):
			commit = strings.TrimPrefix(tag, linuxVirtioTagPrefix)
			if commit == "" {
				return "", "", "", "", false
			}
			return KindQemuVirtio, commit, "qemu-virtio-linux-x64-" + commit + ".tar.zst", "qemu-virtio-linux-src-", true
		default:
			return "", "", "", "", false
		}
	}
	switch {
	case strings.HasPrefix(tag, runtimeTagPrefix):
		commit = strings.TrimPrefix(tag, runtimeTagPrefix)
		if commit == "" {
			return "", "", "", "", false
		}
		return DefaultKind, commit, "reims-runtime-win-x64-" + commit + ".tar.zst", "reims-runtime-src-", true
	case strings.HasPrefix(tag, virtioTagPrefix):
		commit = strings.TrimPrefix(tag, virtioTagPrefix)
		if commit == "" {
			return "", "", "", "", false
		}
		return KindQemuVirtio, commit, "qemu-virtio-win-x64-" + commit + ".tar.zst", "qemu-virtio-src-", true
	default:
		return "", "", "", "", false
	}
}

var errRateLimited = errors.New("GitHub API rate limit reached")

const (
	ChannelStable = "stable"
	ChannelAlpha  = "alpha"
	// channelLegacyCandidate is what the alpha channel was called before
	// 2026-11-28; configs and manifests written then still say it.
	channelLegacyCandidate = "candidate"
)

// NormalizeChannel maps a stored or user-given channel name to ChannelAlpha
// or ChannelStable. Empty/unset and the pre-2026-11-28 name "candidate" map to
// ChannelAlpha (the default); explicit "stable" selects stable-only releases.
func NormalizeChannel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ChannelStable:
		return ChannelStable
	case "", ChannelAlpha, channelLegacyCandidate:
		return ChannelAlpha
	}
	return ChannelAlpha
}

// maxReleasePages bounds how far ListRemote follows GitHub's pagination: the
// releases API returns at most 100 per page, and the repository also holds
// app releases and (until pruned) daily alpha runtimes.
const maxReleasePages = 10

// Source is where runtime releases are listed. LEMON_UNR_RELEASES_REPO overrides
// the repository (for forks and testing).
type Source struct {
	APIBase    string
	WebBase    string
	Repo       string
	PlatformOS string
	Client     *http.Client
}

func (s Source) targetOS() string {
	if v := strings.TrimSpace(s.PlatformOS); v != "" {
		return v
	}
	return goruntime.GOOS
}

// DefaultSource returns the default GitHub runtime source (lemon-casino/vgpu).
func DefaultSource() Source {
	repo := strings.TrimSpace(os.Getenv("LEMON_UNR_RELEASES_REPO"))
	if repo == "" {
		repo = DefaultReleasesRepo
	}
	return Source{
		APIBase:    DefaultAPIBase,
		WebBase:    DefaultWebBase,
		Repo:       repo,
		PlatformOS: goruntime.GOOS,
		Client:     netproxy.NewClient(),
	}
}

// DefaultSources returns the GitHub runtime source list queried by default
// (exclusively lemon-casino/vgpu, or LEMON_UNR_RELEASES_REPO if set).
func DefaultSources() []Source {
	return []Source{DefaultSource()}
}

// ListDefaultRemote queries all DefaultSources concurrently and returns
// published default ("reims-vgpu") releases sorted newest-first.
func ListDefaultRemote(ctx context.Context, includeAlpha bool) ([]Remote, error) {
	return ListDefaultRemoteForKind(ctx, DefaultKind, includeAlpha)
}

// ListDefaultRemoteForKind queries all DefaultSources for releases matching
// kind ("reims-vgpu", "qemu-virtio", or "" for all supported kinds).
func ListDefaultRemoteForKind(ctx context.Context, kind string, includeAlpha bool) ([]Remote, error) {
	return ListRemoteFromSourcesForKind(ctx, DefaultSources(), kind, includeAlpha)
}

// ListRemoteFromSources queries every source in sources and merges their
// published default ("reims-vgpu") runtimes newest-first.
func ListRemoteFromSources(ctx context.Context, sources []Source, includeAlpha bool) ([]Remote, error) {
	return ListRemoteFromSourcesForKind(ctx, sources, DefaultKind, includeAlpha)
}

// ListRemoteFromSourcesForKind queries every source in sources for releases
// matching kind ("reims-vgpu", "qemu-virtio", or "" for all kinds) and merges
// them newest-first, deduplicating identical (kind, commit) entries.
func ListRemoteFromSourcesForKind(ctx context.Context, sources []Source, kind string, includeAlpha bool) ([]Remote, error) {
	if len(sources) == 0 {
		return nil, nil
	}
	if len(sources) == 1 {
		return sources[0].ListRemoteForKind(ctx, kind, includeAlpha)
	}
	type result struct {
		list []Remote
		err  error
	}
	results := make([]result, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(idx int, s Source) {
			defer wg.Done()
			list, err := s.ListRemoteForKind(ctx, kind, includeAlpha)
			results[idx] = result{list: list, err: err}
		}(i, src)
	}
	wg.Wait()

	var (
		merged   []Remote
		firstErr error
		anyOK    bool
	)
	for _, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		anyOK = true
		merged = append(merged, r.list...)
	}
	if !anyOK {
		return nil, firstErr
	}
	sortRemotesNewestFirst(merged)
	deduped := make([]Remote, 0, len(merged))
	for _, item := range merged {
		seen := false
		for _, prev := range deduped {
			if strings.EqualFold(prev.Kind, item.Kind) && sameRuntimeID(prev.Commit, item.Commit) {
				seen = true
				break
			}
		}
		if !seen {
			deduped = append(deduped, item)
		}
	}
	return deduped, nil
}

// Remote is a runtime package published as a release.
type Remote struct {
	Kind        string `json:"kind,omitempty"`
	Commit      string `json:"commit"`
	Tag         string `json:"tag"`
	Channel     string `json:"channel"`
	PublishedAt string `json:"published_at"`
	PageURL     string `json:"page_url"`
	SourceRepo  string `json:"source_repo,omitempty"`
	ArchiveName string `json:"archive_name"`
	ArchiveURL  string `json:"archive_url"`
	ArchiveSize int64  `json:"archive_size"`
	SumsURL     string `json:"sums_url"`
	SourceName  string `json:"source_name,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt string    `json:"published_at"`
	CreatedAt   string    `json:"created_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []ghAsset `json:"assets"`
}

// isAlphaRelease treats either an explicit prerelease flag or an "(alpha)" /
// "(candidate)" marker in the release title as alpha.
func isAlphaRelease(prerelease bool, name string) bool {
	if prerelease {
		return true
	}
	lower := strings.ToLower(name)
	return strings.Contains(lower, "(alpha)") || strings.Contains(lower, "(candidate)")
}

type ghAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

func (s Source) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return http.DefaultClient
}

func newRequest(ctx context.Context, url string) (*http.Request, error) {
	return fetch.NewRequest(ctx, url)
}

func (s Source) webBase() string {
	if s.WebBase != "" {
		return strings.TrimRight(s.WebBase, "/")
	}
	if strings.TrimRight(s.APIBase, "/") == DefaultAPIBase {
		return DefaultWebBase
	}
	return ""
}

// ListRemote lists published default ("reims-vgpu") runtime packages, newest
// first. Alpha runtimes are included only when includeAlpha is set.
func (s Source) ListRemote(ctx context.Context, includeAlpha bool) ([]Remote, error) {
	return s.ListRemoteForKind(ctx, DefaultKind, includeAlpha)
}

// ListRemoteForKind lists published runtime packages matching kind
// ("reims-vgpu", "qemu-virtio", or "" for all supported kinds), newest first.
func (s Source) ListRemoteForKind(ctx context.Context, kind string, includeAlpha bool) ([]Remote, error) {
	return s.listRemote(ctx, strings.TrimSpace(kind), includeAlpha)
}

func (s Source) listRemote(ctx context.Context, wantKind string, includeAlpha bool) ([]Remote, error) {
	base := strings.TrimRight(s.APIBase, "/")
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=100", base, s.Repo)
	var rels []ghRelease
	for page := 0; url != "" && page < maxReleasePages; page++ {
		batch, next, err := s.releasesPage(ctx, url)
		if err != nil {
			if errors.Is(err, errRateLimited) && s.webBase() != "" {
				if fb, ferr := s.listRemoteWeb(ctx, wantKind, includeAlpha); ferr == nil {
					return fb, nil
				}
			}
			return nil, err
		}
		rels = append(rels, batch...)
		// Follow only links back to the same API (never another host).
		if !strings.HasPrefix(next, base+"/") {
			next = ""
		}
		url = next
	}
	var out []Remote
	for _, r := range rels {
		if r.Draft {
			continue
		}
		kind, commit, archiveName, srcPrefix, ok := parseReleaseTagForOS(r.TagName, s.targetOS())
		if !ok {
			continue
		}
		if wantKind != "" && !strings.EqualFold(kind, wantKind) {
			continue
		}
		pub := r.PublishedAt
		if pub == "" {
			pub = r.CreatedAt
		}
		pageURL := r.HTMLURL
		if pageURL == "" && s.webBase() != "" {
			pageURL = fmt.Sprintf("%s/%s/releases/tag/%s", s.webBase(), s.Repo, r.TagName)
		}
		rem := Remote{
			Kind:        kind,
			Commit:      commit,
			Tag:         r.TagName,
			PublishedAt: pub,
			PageURL:     pageURL,
			SourceRepo:  s.Repo,
			Channel:     ChannelStable,
		}
		if isAlphaRelease(r.Prerelease, r.Name) {
			rem.Channel = ChannelAlpha
		}
		for _, a := range r.Assets {
			switch {
			case a.Name == archiveName:
				rem.ArchiveName, rem.ArchiveURL, rem.ArchiveSize = a.Name, a.URL, a.Size
			case a.Name == sumsAsset:
				rem.SumsURL = a.URL
			case strings.HasPrefix(a.Name, srcPrefix):
				rem.SourceName, rem.SourceURL = a.Name, a.URL
			}
		}
		// A release without its sums or sources is incomplete: never offer it.
		if rem.ArchiveURL == "" || rem.SumsURL == "" || rem.SourceURL == "" {
			continue
		}
		if rem.Channel == ChannelAlpha && !includeAlpha {
			continue
		}
		out = append(out, rem)
	}
	sortRemotesNewestFirst(out)
	return out, nil
}

func sortRemotesNewestFirst(out []Remote) {
	sort.SliceStable(out, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339, out[i].PublishedAt)
		tj, ej := time.Parse(time.RFC3339, out[j].PublishedAt)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].PublishedAt > out[j].PublishedAt
	})
}

// releasesPage fetches one page of the releases API and returns the URL of
// the next page from the Link header ("" on the last page).
func (s Source) releasesPage(ctx context.Context, url string) ([]ghRelease, string, error) {
	req, err := newRequest(ctx, url)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("list runtime releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, "", fmt.Errorf("%w; try again later (HTTP %d)", errRateLimited, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("list runtime releases: HTTP %d", resp.StatusCode)
	}
	var rels []ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rels); err != nil {
		return nil, "", fmt.Errorf("read runtime releases: %w", err)
	}
	return rels, nextLink(resp.Header.Get("Link")), nil
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title   string     `xml:"title"`
	Updated string     `xml:"updated"`
	Links   []atomLink `xml:"link"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

var (
	reExpandedAssetHref = regexp.MustCompile(`href="(/[^"]+/releases/download/[^"]+)"`)
	rePrereleaseBadge   = regexp.MustCompile(`(?i)>\s*Pre-release\s*<`)
)

// listRemoteWeb reads runtime releases from GitHub's public Atom feed and
// expanded_assets fragments, which do not consume api.github.com's 60 req/hr
// unauthenticated IP quota.
func (s Source) listRemoteWeb(ctx context.Context, wantKind string, includeAlpha bool) ([]Remote, error) {
	web := s.webBase()
	atomURL := fmt.Sprintf("%s/%s/releases.atom", web, s.Repo)
	body, err := s.fetchText(ctx, atomURL, "application/atom+xml, application/xml")
	if err != nil {
		return nil, err
	}
	var feed atomFeed
	if err := xml.Unmarshal([]byte(body), &feed); err != nil {
		return nil, fmt.Errorf("parse releases.atom: %w", err)
	}
	var out []Remote
	for _, e := range feed.Entries {
		var pageURL string
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				pageURL = l.Href
				break
			}
		}
		idx := strings.LastIndex(pageURL, "/releases/tag/")
		if idx < 0 {
			continue
		}
		tag := pageURL[idx+len("/releases/tag/"):]
		kind, commit, archiveName, srcPrefix, ok := parseReleaseTagForOS(tag, s.targetOS())
		if !ok {
			continue
		}
		if wantKind != "" && !strings.EqualFold(kind, wantKind) {
			continue
		}
		tagURL := fmt.Sprintf("%s/%s/releases/tag/%s", web, s.Repo, tag)
		channel := ChannelAlpha
		if tagHTML, err := s.fetchText(ctx, tagURL, "text/html"); err == nil {
			if !isAlphaRelease(rePrereleaseBadge.MatchString(tagHTML), e.Title) {
				channel = ChannelStable
			}
		}
		if channel == ChannelAlpha && !includeAlpha {
			continue
		}
		expURL := fmt.Sprintf("%s/%s/releases/expanded_assets/%s", web, s.Repo, tag)
		expHTML, err := s.fetchText(ctx, expURL, "text/html")
		if err != nil {
			continue
		}
		rem := Remote{
			Kind:        kind,
			Commit:      commit,
			Tag:         tag,
			Channel:     channel,
			PublishedAt: e.Updated,
			PageURL:     pageURL,
			SourceRepo:  s.Repo,
		}
		for _, m := range reExpandedAssetHref.FindAllStringSubmatch(expHTML, -1) {
			href := m[1]
			name := path.Base(href)
			dl := web + href
			switch {
			case name == archiveName:
				rem.ArchiveName, rem.ArchiveURL = name, dl
			case name == sumsAsset:
				rem.SumsURL = dl
			case strings.HasPrefix(name, srcPrefix):
				rem.SourceName, rem.SourceURL = name, dl
			}
		}
		if rem.ArchiveURL == "" || rem.SumsURL == "" || rem.SourceURL == "" {
			continue
		}
		out = append(out, rem)
	}
	sortRemotesNewestFirst(out)
	return out, nil
}

func (s Source) fetchText(ctx context.Context, rawURL, accept string) (string, error) {
	req, err := newRequest(ctx, rawURL)
	if err != nil {
		return "", err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch %s: HTTP %d", rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// nextLink returns the rel="next" target of an RFC 8288 Link header.
func nextLink(h string) string {
	for _, part := range strings.Split(h, ",") {
		seg := strings.Split(part, ";")
		if len(seg) < 2 {
			continue
		}
		isNext := false
		for _, p := range seg[1:] {
			if strings.TrimSpace(p) == `rel="next"` {
				isNext = true
			}
		}
		if isNext {
			return strings.Trim(strings.TrimSpace(seg[0]), "<>")
		}
	}
	return ""
}

// Pick finds a release by exact ID, revision-matching commit prefix, or the
// newest for "" / "latest".
func Pick(list []Remote, want string) (*Remote, error) {
	want = strings.TrimSpace(want)
	if len(list) == 0 {
		return nil, errors.New("no runtime release is published for this channel")
	}
	if want == "" || strings.EqualFold(want, "latest") {
		return &list[0], nil
	}
	for i := range list {
		if list[i].Commit == want {
			return &list[i], nil
		}
	}
	for i := range list {
		if sameRuntimeID(list[i].Commit, want) {
			return &list[i], nil
		}
	}
	for i := range list {
		if strings.HasPrefix(list[i].Commit, want) {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("no runtime release for %q", want)
}

// Progress reports bytes of the archive download.
type Progress = fetch.Progress

// Download fetches r's archive into dir, continuing a partial download, and
// checks it against the release's SHA256SUMS.txt. It returns the archive path.
func (s Source) Download(ctx context.Context, r Remote, dir string, onProgress Progress) (string, error) {
	want, err := fetch.ExpectedSum(ctx, s.client(), r.SumsURL, r.ArchiveName)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return fetch.Resume(ctx, s.client(), r.ArchiveURL, filepath.Join(dir, r.ArchiveName), r.ArchiveSize, want, onProgress)
}

// DownloadsDir is where runtime archives are downloaded before install.
func DownloadsDir(cfg *config.Config) string {
	return filepath.Join(cfg.DataRoot, "downloads")
}

// splitRuntimeID separates "<commit>" and an optional patch-revision suffix
// such as "-p2" in "3731afd-p2".
func splitRuntimeID(id string) (base, rev string) {
	if i := strings.IndexByte(id, '-'); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

var suspendReleaseIDPattern = regexp.MustCompile(`^[0-9a-f]{7,40}(-p[1-9][0-9]*)?$`)

// SuspendCompatibilityID accepts a declaration only for its own release family.
// An absent declaration keeps the legacy exact-runtime checks.
func SuspendCompatibilityID(releaseID, declared string) string {
	releaseID = strings.ToLower(strings.TrimSpace(releaseID))
	declared = strings.ToLower(strings.TrimSpace(declared))
	base, _ := splitRuntimeID(releaseID)
	if !suspendReleaseIDPattern.MatchString(releaseID) || declared != base {
		return ""
	}
	return declared
}

// sameRuntimeID reports whether a and b refer to the same runtime build,
// allowing short/full commit prefix matching only within the same revision.
func sameRuntimeID(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	baseA, revA := splitRuntimeID(a)
	baseB, revB := splitRuntimeID(b)
	if revA != revB {
		return false
	}
	return strings.HasPrefix(baseA, baseB) || strings.HasPrefix(baseB, baseA)
}

// IsInstalled reports whether commit is already unpacked under runtimes/ for
// the default runtime kind ("reims-vgpu").
func IsInstalled(cfg *config.Config, commit string) bool {
	return IsInstalledForKind(cfg, DefaultKind, commit)
}

// IsInstalledForKind reports whether commit is already unpacked under runtimes/
// for the given runtime kind.
func IsInstalledForKind(cfg *config.Config, kind, commit string) bool {
	if strings.TrimSpace(kind) == "" {
		kind = DefaultKind
	}
	list, err := ListByKind(cfg, kind)
	if err != nil {
		return false
	}
	for _, it := range list {
		if sameRuntimeID(it.Commit, commit) {
			return true
		}
	}
	return false
}

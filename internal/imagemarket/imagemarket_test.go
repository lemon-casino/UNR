package imagemarket

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalogClientParsesAllDistros(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/debian/cd/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "3770c7a54890f7574a68a8b402e553806a81d6bccfb379554caad3a9a857931e  debian-13.8.0-amd64-netinst.iso")
		fmt.Fprintln(w, "b8b776f7bf1445b87c349556b2a98993a6cc69ecf8f14ec7ec8f6b775150c27c  debian-edu-13.8.0-amd64-netinst.iso")
	})
	mux.HandleFunc("/debian/live/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "2135003cc5d324312720ab26161c1546b5e0a1a382d5e1a18bf0092bdeb7ff9c  debian-live-13.8.0-amd64-gnome.iso")
		fmt.Fprintln(w, "eea22158e45dd7e0fba13bca5ebbcedd0014086464c1e3ae602ec73ae2932be7  debian-live-13.8.0-amd64-kde.iso")
	})
	mux.HandleFunc("/ubuntu/24.04/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "faabcf33ae53976d2b8207a001ff32f4e5daae013505ac7188c9ea63988f8328 *ubuntu-24.04.3-desktop-amd64.iso")
		fmt.Fprintln(w, "4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7 *ubuntu-24.04.5.1-desktop-amd64.iso")
		fmt.Fprintln(w, "97f3d7ffb032c3eb3b23d2c8be9cc76e60c2c1f2c0146ba5ba9fe01cafae0fd8 *ubuntu-24.04.5-live-server-amd64.iso")
	})
	mux.HandleFunc("/fedora/releases.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
		  {"version":"46 Beta","arch":"x86_64","link":"https://example.invalid/Fedora-Workstation-46.iso","variant":"Workstation","subvariant":"Workstation","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":"2000000000"},
		  {"version":"45","arch":"x86_64","link":"https://example.invalid/Fedora-Workstation-Live-45-1.4.x86_64.iso","variant":"Workstation","subvariant":"Workstation","sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","size":"2925092864"},
		  {"version":"45","arch":"x86_64","link":"https://example.invalid/Fedora-KDE-Desktop-Live-45-1.4.x86_64.iso","variant":"KDE","subvariant":"KDE","sha256":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","size":"3543603200"}
		]`)
	})
	mux.HandleFunc("/opensuse/tw/openSUSE-Tumbleweed-DVD-x86_64-Current.iso.sha256", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "79ac2a9bacae2af8334c56ec1c7052cb223c135d4bb95d366316debdec7f0e69  openSUSE-Tumbleweed-DVD-x86_64-Snapshot20261205-Media.iso")
	})
	mux.HandleFunc("/opensuse/156/openSUSE-Leap-15.6-DVD-x86_64-Current.iso.sha256", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "a74d4072e639c75ca127df3d869c1e57bcc44a093a969550f348a3ead561fe4f  openSUSE-Leap-15.6-DVD-x86_64-Build710.3-Media.iso")
	})
	mux.HandleFunc("/opensuse/160/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<a href="./Leap-16.0-offline-installer-x86_64-Build178.27.install.iso">iso</a>`)
	})
	mux.HandleFunc("/sf/bliss16", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:media="http://video.search.yahoo.com/mrss/"><channel>
		  <item><title><![CDATA[/Official/BlissOS16/Gapps/Surface/Bliss-Surface-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso]]></title><link>https://example.invalid/surface.iso</link><media:content url="https://example.invalid/surface.iso" filesize="2400000000"><media:hash algo="md5">11111111111111111111111111111111</media:hash></media:content></item>
		  <item><title><![CDATA[/Official/BlissOS16/Gapps/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso.sha256]]></title><link>https://example.invalid/bliss16.iso.sha256</link></item>
		  <item><title><![CDATA[/Official/BlissOS16/Gapps/Generic/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso]]></title><link>https://example.invalid/bliss16.iso</link><pubDate>Fri, 11 Oct 2024 10:00:00 UT</pubDate><media:content url="https://example.invalid/bliss16.iso" filesize="2429550592"><media:hash algo="md5">45ecc770456a72d00b0ba7c29d481e18</media:hash></media:content></item>
		</channel></rss>`)
	})
	mux.HandleFunc("/sf/bliss20", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:media="http://video.search.yahoo.com/mrss/"><channel>
		  <item><title><![CDATA[/Official/BlissOS20/Vanilla/BlissOS-v20.2-x86_64_tablet-OFFICIAL-vanilla-DesktopAlpha-2026120418/BlissOS-v20.2-x86_64_tablet-OFFICIAL-vanilla-DesktopAlpha-2026120418.iso.sha256sum]]></title><link>https://example.invalid/bliss20.iso.sha256sum</link></item>
		  <item><title><![CDATA[/Official/BlissOS20/Vanilla/BlissOS-v20.2-x86_64_tablet-OFFICIAL-vanilla-DesktopAlpha-2026120418/BlissOS-v20.2-x86_64_tablet-OFFICIAL-vanilla-DesktopAlpha-2026120418.iso]]></title><link>https://example.invalid/bliss20.iso</link><pubDate>Fri, 04 Dec 2026 19:47:02 UT</pubDate><media:content url="https://example.invalid/bliss20.iso" filesize="2150000000"><media:hash algo="md5">aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa</media:hash></media:content></item>
		</channel></rss>`)
	})
	mux.HandleFunc("/gh/bass", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
		  {"tag_name":"BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414","draft":false,"published_at":"2025-08-15T10:00:00Z","assets":[
		    {"name":"BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso","size":1823473664,"browser_download_url":"https://example.invalid/bass-aio.iso"},
		    {"name":"BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso.sha256","size":134,"browser_download_url":"https://example.invalid/bass-aio.iso.sha256"}
		  ]},
		  {"tag_name":"BassOS_DESK-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025080514","draft":false,"published_at":"2025-08-06T14:45:53Z","assets":[
		    {"name":"BassOS_DESK-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025080514.iso","size":1810890752,"browser_download_url":"https://example.invalid/bass-desk.iso"},
		    {"name":"BassOS_DESK-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025080514.iso.sha256","size":135,"browser_download_url":"https://example.invalid/bass-desk.iso.sha256"}
		  ]}
		]`)
	})
	mux.HandleFunc("/sf/lineageos", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:media="http://video.search.yahoo.com/mrss/"><channel>
		  <item><title><![CDATA[/lineage-21.0/x86_64_tv/lineage-21.0-20260331-UNOFFICIAL-x86_64_tv-signed.iso.sha256sum]]></title><link>https://example.invalid/los.iso.sha256sum</link></item>
		  <item><title><![CDATA[/lineage-21.0/x86_64_tv/lineage-21.0-20260331-UNOFFICIAL-x86_64_tv-signed.iso]]></title><link>https://example.invalid/los.iso</link><pubDate>Tue, 31 Mar 2026 12:00:00 UT</pubDate><media:content url="https://example.invalid/los.iso" filesize="1280000000"><media:hash algo="md5">bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb</media:hash></media:content></item>
		</channel></rss>`)
	})
	mux.HandleFunc("/sf/primeos", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:media="http://video.search.yahoo.com/mrss/"><channel>
		  <item><title><![CDATA[/64-bit/PrimeOS-2.1.3-64-bit-20220719-BETA.iso]]></title><link>https://example.invalid/prime213.iso</link><pubDate>Tue, 19 Jul 2022 10:00:00 UT</pubDate><media:content url="https://example.invalid/prime213.iso" filesize="2100000000"><media:hash algo="md5">cccccccccccccccccccccccccccccccc</media:hash></media:content></item>
		  <item><title><![CDATA[/Mainline/primeOS-mainline_0.6.1-20211206.iso]]></title><link>https://example.invalid/prime061.iso</link><pubDate>Mon, 06 Dec 2021 10:00:00 UT</pubDate><media:content url="https://example.invalid/prime061.iso" filesize="1500000000"><media:hash algo="md5">dddddddddddddddddddddddddddddddd</media:hash></media:content></item>
		</channel></rss>`)
	})
	mux.HandleFunc("/sf/android9", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss xmlns:media="http://video.search.yahoo.com/mrss/"><channel>
		  <item><title><![CDATA[/Release 9.0/android-x86_64-9.0-r2.iso]]></title><link>https://example.invalid/a9.iso</link><pubDate>Fri, 25 Mar 2022 10:44:25 UT</pubDate><media:content url="https://example.invalid/a9.iso" filesize="965738496"><media:hash algo="md5">024d05fea10cdbc896e72d53f259a367</media:hash></media:content></item>
		</channel></rss>`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := &CatalogClient{
		HTTP:     srv.Client(),
		SkipHEAD: true,
		Endpoints: Endpoints{
			DebianNetinstSums: srv.URL + "/debian/cd/SHA256SUMS",
			DebianLiveSums:    srv.URL + "/debian/live/SHA256SUMS",
			UbuntuBase:        srv.URL + "/ubuntu",
			UbuntuSeries:      []string{"24.04"},
			FedoraReleases:    srv.URL + "/fedora/releases.json",
			OpenSUSETWSums:    srv.URL + "/opensuse/tw/openSUSE-Tumbleweed-DVD-x86_64-Current.iso.sha256",
			OpenSUSELeap156:   srv.URL + "/opensuse/156/openSUSE-Leap-15.6-DVD-x86_64-Current.iso.sha256",
			OpenSUSELeap16Dir: srv.URL + "/opensuse/160/",
			BlissOS20RSS:      srv.URL + "/sf/bliss20",
			BlissOS16RSS:      srv.URL + "/sf/bliss16",
			BassOSReleasesAPI: srv.URL + "/gh/bass",
			LineageOSTVX86RSS: srv.URL + "/sf/lineageos",
			PrimeOSRSS:        srv.URL + "/sf/primeos",
			AndroidX86RSS:     srv.URL + "/sf/android9",
		},
	}

	res := c.Fetch(context.Background(), "")
	if len(res.Errors) > 0 {
		t.Fatalf("unexpected catalog errors: %+v", res.Errors)
	}

	byDistro := map[string][]CatalogItem{}
	for _, it := range res.Items {
		byDistro[it.Distro] = append(byDistro[it.Distro], it)
		if _, err := CleanRelPath(it.RelPath); err != nil {
			t.Fatalf("invalid RelPath %q for %s: %v", it.RelPath, it.ID, err)
		}
	}

	for _, want := range []string{"debian", "ubuntu", "fedora", "opensuse", "bliss-os", "bass-os", "lineageos-x86", "primeos", "android-x86"} {
		if len(byDistro[want]) == 0 {
			t.Fatalf("missing distro %q in result", want)
		}
	}
	// Ubuntu picks highest point release 24.04.5.1 over 24.04.3.
	if byDistro["ubuntu"][0].Version != "24.04.5.1" || byDistro["ubuntu"][0].RelPath != "linux/ubuntu/24.04/ubuntu-24.04.5.1-desktop-amd64.iso" {
		t.Fatalf("unexpected ubuntu item: %+v", byDistro["ubuntu"][0])
	}
	// Bliss OS excludes Surface builds, includes BlissOS 16 + BlissOS 20, and binds sibling sha256 URLs.
	if len(byDistro["bliss-os"]) != 2 {
		t.Fatalf("expected 2 bliss-os items (16 + 20), got %+v", byDistro["bliss-os"])
	}
	for _, b := range byDistro["bliss-os"] {
		if b.ChecksumURL == "" || !strings.HasPrefix(b.RelPath, "android/bliss-os/") {
			t.Fatalf("unexpected bliss-os item: %+v", b)
		}
	}
	// Bass OS binds GitHub Releases SHA-256 assets and layered paths.
	if len(byDistro["bass-os"]) != 2 || byDistro["bass-os"][0].ChecksumURL == "" || !strings.HasPrefix(byDistro["bass-os"][0].RelPath, "android/bass-os/15.9.3/") {
		t.Fatalf("unexpected bass-os items: %+v", byDistro["bass-os"])
	}
	// LineageOS x86 binds sha256sum and PrimeOS picks 64-bit + Mainline tracks.
	if len(byDistro["lineageos-x86"]) != 1 || byDistro["lineageos-x86"][0].ChecksumURL == "" {
		t.Fatalf("unexpected lineageos-x86 items: %+v", byDistro["lineageos-x86"])
	}
	if len(byDistro["primeos"]) != 2 {
		t.Fatalf("expected 2 primeos items (2.1.3 + 0.6.1 mainline), got %+v", byDistro["primeos"])
	}
}

func TestDownloadResumeVerifyScanAndDelete(t *testing.T) {
	payload := []byte(strings.Repeat("LEMON-UNR-ISO-BLOCK-0123456789ABCDEF", 2048))
	sum256 := sha256.Sum256(payload)
	hex256 := hex.EncodeToString(sum256[:])
	sumMD5 := md5.Sum(payload)
	hexMD5 := hex.EncodeToString(sumMD5[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<html>mirror error</html>")
		case "/bass.iso.sha256":
			fmt.Fprintf(w, "%s  BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso\n", hex256)
		case "/bass-bad.iso.sha256":
			fmt.Fprintf(w, "%s  BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso\n", strings.Repeat("0", 64))
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
				var start int64
				fmt.Sscanf(strings.TrimPrefix(rng, "bytes="), "%d-", &start)
				if start >= 0 && start < int64(len(payload)) {
					w.Header().Set("Content-Length", fmt.Sprintf("%d", int64(len(payload))-start))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payload[start:])
					return
				}
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		}
	}))
	defer srv.Close()

	root := t.TempDir()

	// Pre-seed a partial file to verify Range resume.
	rel := "linux/ubuntu/24.04/ubuntu-24.04.5.1-desktop-amd64.iso"
	partPath := filepath.Join(root, filepath.FromSlash(rel)+".part")
	if err := os.MkdirAll(filepath.Dir(partPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partPath, payload[:1024], 0o644); err != nil {
		t.Fatal(err)
	}

	item := CatalogItem{
		ID:           "linux/ubuntu/24.04/desktop",
		OSKind:       OSLinux,
		Distro:       "ubuntu",
		FileName:     "ubuntu-24.04.5.1-desktop-amd64.iso",
		RelPath:      rel,
		DownloadURL:  srv.URL + "/ubuntu.iso",
		ChecksumAlgo: "sha256",
		Checksum:     hex256,
		Size:         int64(len(payload)),
	}

	gotPath, err := Download(context.Background(), srv.Client(), root, item, nil)
	if err != nil {
		t.Fatalf("Download(sha256 resume) failed: %v", err)
	}
	if gotPath != filepath.Join(root, filepath.FromSlash(rel)) {
		t.Fatalf("gotPath = %q", gotPath)
	}

	// Verify MD5 path for Android.
	androidItem := CatalogItem{
		ID:           "android/android-x86/9.0-r2/standard",
		OSKind:       OSAndroid,
		Distro:       "android-x86",
		FileName:     "android-x86_64-9.0-r2.iso",
		RelPath:      "android/android-x86/9.0-r2/android-x86_64-9.0-r2.iso",
		DownloadURL:  srv.URL + "/android.iso",
		ChecksumAlgo: "md5",
		Checksum:     hexMD5,
	}
	if _, err := Download(context.Background(), srv.Client(), root, androidItem, nil); err != nil {
		t.Fatalf("Download(md5) failed: %v", err)
	}

	// Verify remote .iso.sha256 fetch when ChecksumAlgo="sha256" and Checksum="" (e.g. Bass OS).
	bassItem := CatalogItem{
		ID:           "android/bass-os/15.9.3/aio",
		OSKind:       OSAndroid,
		Distro:       "bass-os",
		FileName:     "BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso",
		RelPath:      "android/bass-os/15.9.3/BassOS_AIO-Android_12.1-v15.9.3-x86_64-OFFICIAL-foss-2025081414.iso",
		DownloadURL:  srv.URL + "/bass.iso",
		ChecksumAlgo: "sha256",
		ChecksumURL:  srv.URL + "/bass-bad.iso.sha256",
	}
	if _, err := Download(context.Background(), srv.Client(), root, bassItem, nil); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("expected remote SHA256 mismatch error, got %v", err)
	}
	bassItem.ChecksumURL = srv.URL + "/bass.iso.sha256"
	if _, err := Download(context.Background(), srv.Client(), root, bassItem, nil); err != nil {
		t.Fatalf("Download(remote sha256) failed: %v", err)
	}
	if err := DeleteCached(root, bassItem.RelPath); err != nil {
		t.Fatalf("DeleteCached(bass) failed: %v", err)
	}

	// Verify HTML rejection.
	badHTML := item
	badHTML.RelPath = "linux/debian/13.8.0/bad.iso"
	badHTML.DownloadURL = srv.URL + "/bad.html"
	if _, err := Download(context.Background(), srv.Client(), root, badHTML, nil); err == nil || !strings.Contains(err.Error(), "HTML") {
		t.Fatalf("expected HTML rejection, got %v", err)
	}

	// Verify ScanCached finds both layered files cleanly.
	cached, err := ScanCached(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cached) != 2 {
		t.Fatalf("ScanCached len = %d, want 2: %+v", len(cached), cached)
	}

	// Verify DeleteCached removes file and prunes empty leaf folder.
	if err := DeleteCached(root, rel); err != nil {
		t.Fatalf("DeleteCached failed: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(gotPath)); !os.IsNotExist(err) {
		t.Fatalf("expected empty version folder pruned, stat err = %v", err)
	}

	// Verify traversal rejection.
	if _, err := CleanRelPath("../escape/foo.iso"); err == nil {
		t.Fatal("expected traversal path error")
	}
}

func TestConcurrentDownloadsDifferentImages(t *testing.T) {
	payloads := map[string][]byte{
		"/ubuntu.iso": []byte(strings.Repeat("UBUNTU-ISO-CHUNK-", 4096)),
		"/debian.iso": []byte(strings.Repeat("DEBIAN-ISO-CHUNK-", 4096)),
		"/bliss.iso":  []byte(strings.Repeat("BLISS-ANDROID-ISO-", 4096)),
	}
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := payloads[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		// Stream in two halves with a short pause so concurrent downloads genuinely overlap.
		mid := len(data) / 2
		_, _ = w.Write(data[:mid])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(40 * time.Millisecond)
		_, _ = w.Write(data[mid:])
	}))
	defer srv.Close()

	shaHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	root := t.TempDir()
	items := []CatalogItem{
		{
			ID: "linux/ubuntu/24.04/desktop", OSKind: OSLinux, Distro: "ubuntu",
			FileName: "ubuntu.iso", RelPath: "linux/ubuntu/24.04/ubuntu.iso",
			DownloadURL: srv.URL + "/ubuntu.iso", ChecksumAlgo: "sha256", Checksum: shaHex(payloads["/ubuntu.iso"]),
		},
		{
			ID: "linux/debian/13.8.0/live", OSKind: OSLinux, Distro: "debian",
			FileName: "debian.iso", RelPath: "linux/debian/13.8.0/debian.iso",
			DownloadURL: srv.URL + "/debian.iso", ChecksumAlgo: "sha256", Checksum: shaHex(payloads["/debian.iso"]),
		},
		{
			ID: "android/bliss-os/16.9.7/gapps", OSKind: OSAndroid, Distro: "bliss-os",
			FileName: "bliss.iso", RelPath: "android/bliss-os/16.9.7/bliss.iso",
			DownloadURL: srv.URL + "/bliss.iso", ChecksumAlgo: "sha256", Checksum: shaHex(payloads["/bliss.iso"]),
		},
	}

	var wg sync.WaitGroup
	errs := make([]error, len(items))
	for i, it := range items {
		i, it := i, it
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = Download(context.Background(), srv.Client(), root, it, nil)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent download %d (%s) failed: %v", i, items[i].ID, err)
		}
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected overlapping concurrent downloads, maxInFlight=%d", maxInFlight.Load())
	}
	cached, err := ScanCached(root, "")
	if err != nil || len(cached) != 3 {
		t.Fatalf("ScanCached len=%d err=%v", len(cached), err)
	}
}

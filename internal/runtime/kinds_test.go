package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
)

func TestKindRegistryAndCapabilities(t *testing.T) {
	kr := NewKindRegistry()
	if _, ok := kr.Get(DefaultKind); !ok {
		t.Fatal("missing builtin reims-vgpu kind")
	}
	if _, ok := kr.Get(KindQemuVirtio); !ok {
		t.Fatal("missing builtin qemu-virtio kind")
	}
	if err := kr.Register(KindSpec{Kind: "qemu-ovmf", NameEn: "QEMU + OVMF", PluginID: "plugin.linux"}); err != nil {
		t.Fatalf("register kind: %v", err)
	}
	if len(kr.List()) != 3 {
		t.Fatalf("expected 3 kinds, got %d", len(kr.List()))
	}
	kr.Unregister("qemu-ovmf", "plugin.linux")
	if _, ok := kr.Get("qemu-ovmf"); ok {
		t.Fatal("expected qemu-ovmf to be unregistered")
	}

	// Legacy manifest infers capabilities from patches.
	m := Manifest{
		Commit: "abc1234",
		Patches: []Patch{
			{Name: "qemu-whpx-nested-virt-nonfatal.patch"},
			{Name: "qemu-whpx-win10-startup-ipis.patch"},
		},
	}
	if m.EffectiveKind() != DefaultKind {
		t.Fatalf("EffectiveKind = %q", m.EffectiveKind())
	}
	if !m.HasCapability("nested-virt-nonfatal") || !m.HasCapability("win10-startup-ipis") {
		t.Fatalf("expected inferred capabilities, got %v", m.EffectiveCapabilities())
	}
	fixedModeM := Manifest{Patches: []Patch{{Name: "reims-vgpu-display-fixed-mode.patch"}}}
	if !fixedModeM.HasCapability("display-fixed-mode") {
		t.Fatalf("expected display-fixed-mode capability, got %v", fixedModeM.EffectiveCapabilities())
	}

	// Buggy p2/p3 win32-unicode-input patch hash (issue #14) and empty hash must
	// not advertise the win32-unicode-input capability; fixed patch hashes and
	// explicit capability declarations must advertise it.
	for _, tc := range []struct {
		name string
		m    Manifest
		want bool
	}{
		{
			name: "buggy-p3-hash",
			m: Manifest{Patches: []Patch{{
				Name:   "reims-vgpu-win32-unicode-input.patch",
				SHA256: buggyWin32UnicodeInputPatchSHA256,
			}}},
			want: false,
		},
		{
			name: "missing-hash",
			m: Manifest{Patches: []Patch{{
				Name: "reims-vgpu-win32-unicode-input.patch",
			}}},
			want: false,
		},
		{
			name: "fixed-patch-hash",
			m: Manifest{Patches: []Patch{{
				Name:   "reims-vgpu-win32-unicode-input.patch",
				SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			}}},
			want: true,
		},
		{
			name: "explicit-capability",
			m:    Manifest{Capabilities: []string{"win32-unicode-input"}},
			want: true,
		},
	} {
		if got := tc.m.HasCapability("win32-unicode-input"); got != tc.want {
			t.Fatalf("%s: HasCapability(win32-unicode-input) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// vm-suspend requires all three runtime pieces (Win32 mapped-ram I/O, Intel WHPX suspend,
	// and vGPU snapshot replay) unless explicitly declared in Capabilities.
	for _, tc := range []struct {
		name string
		m    Manifest
		want bool
	}{
		{
			name: "partial-suspend-patches",
			m: Manifest{Patches: []Patch{
				{Name: "qemu-win32-mapped-ram-io.patch"},
				{Name: "qemu-intel-whpx-suspend.patch"},
			}},
			want: false,
		},
		{
			name: "all-suspend-patches",
			m: Manifest{Patches: []Patch{
				{Name: "qemu-win32-mapped-ram-io.patch"},
				{Name: "qemu-intel-whpx-suspend.patch"},
				{Name: "reims-vgpu-snapshot-replay.patch"},
			}},
			want: true,
		},
		{
			name: "explicit-vm-suspend-capability",
			m:    Manifest{Capabilities: []string{"vm-suspend"}},
			want: true,
		},
	} {
		if got := tc.m.HasCapability("vm-suspend"); got != tc.want {
			t.Fatalf("%s: HasCapability(vm-suspend) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMultiKindCoexistenceAndCompatibility(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{DataRoot: root, ActiveRuntime: "abc1234"}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	// Legacy layout: runtimes/abc1234/manifest.json
	legacyDir := filepath.Join(cfg.RuntimesDir(), "abc1234")
	_ = os.MkdirAll(legacyDir, 0o755)
	legacyM, _ := json.Marshal(Manifest{SchemaVersion: 2, Commit: "abc1234", BuiltAt: "2026-11-28T00:00:00Z"})
	_ = os.WriteFile(filepath.Join(legacyDir, "manifest.json"), legacyM, 0o644)

	// New kind layout: runtimes/qemu-ovmf/9.2.0/manifest.json
	ovmfDir := filepath.Join(cfg.RuntimesDir(), "qemu-ovmf", "9.2.0")
	_ = os.MkdirAll(ovmfDir, 0o755)
	ovmfM, _ := json.Marshal(Manifest{
		SchemaVersion: 2,
		Kind:          "qemu-ovmf",
		RuntimeAPI:    "2.0.0",
		Commit:        "9.2.0",
		BuiltAt:       "2026-11-29T00:00:00Z",
		Capabilities:  []string{"whpx", "virtio-gpu"},
	})
	_ = os.WriteFile(filepath.Join(ovmfDir, "manifest.json"), ovmfM, 0o644)

	list, err := List(cfg)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d (err=%v), want 2", len(list), err)
	}
	reimsRT, err := ResolveForKind(cfg, DefaultKind)
	if err != nil || reimsRT.Commit != "abc1234" {
		t.Fatalf("ResolveForKind(reims-vgpu) = %+v, err=%v", reimsRT, err)
	}
	ovmfRT, err := ResolveForKind(cfg, "qemu-ovmf")
	if err != nil || ovmfRT.Commit != "9.2.0" {
		t.Fatalf("ResolveForKind(qemu-ovmf) = %+v, err=%v", ovmfRT, err)
	}

	// Compatibility checks.
	if err := CheckCompatibility("qemu-ovmf", "^2.0.0", *ovmfRT); err != nil {
		t.Fatalf("expected compatible, got %v", err)
	}
	if err := CheckCompatibility("qemu-ovmf", "^1.0.0", *ovmfRT); err == nil {
		t.Fatal("expected incompatible runtime_api error")
	}
	if err := CheckCompatibility("reims-vgpu", "^1.0.0", *ovmfRT); err == nil {
		t.Fatal("expected kind mismatch error")
	}

	// Third-party provenance guard.
	if err := ValidateThirdPartyProvenance(Manifest{Origin: "third-party", Channel: "stable", License: "GPL-2.0", SourcePackage: "src.tar.zst"}); err == nil {
		t.Fatal("third-party cannot enter stable channel")
	}
	if err := ValidateThirdPartyProvenance(Manifest{Origin: "third-party", Channel: "community", License: "GPL-2.0"}); err == nil {
		t.Fatal("third-party missing source_package should fail")
	}
	if err := ValidateThirdPartyProvenance(Manifest{Origin: "third-party", Channel: "community", License: "GPL-2.0", SourcePackage: "src.tar.zst"}); err != nil {
		t.Fatalf("valid third-party provenance rejected: %v", err)
	}
}

func TestQemuVirtioPerKindSelectionAndSameCommitIsolation(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{DataRoot: root, ActiveRuntime: "8499c4e"}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.Save("", cfg); err != nil {
		t.Fatal(err)
	}

	// Both reims-vgpu and qemu-virtio can share the exact same commit SHA.
	reimsDir := filepath.Join(cfg.RuntimesDir(), "8499c4e")
	virtioA := filepath.Join(cfg.RuntimesDir(), KindQemuVirtio, "8499c4e")
	virtioB := filepath.Join(cfg.RuntimesDir(), KindQemuVirtio, "9999aaa")
	writeFakeRuntime(t, reimsDir, Manifest{SchemaVersion: 2, Commit: "8499c4e", BuiltAt: "2026-12-07T01:00:00Z"})
	writeFakeRuntime(t, virtioA, Manifest{SchemaVersion: 2, Kind: KindQemuVirtio, Commit: "8499c4e", BuiltAt: "2026-12-07T02:00:00Z"})
	writeFakeRuntime(t, virtioB, Manifest{SchemaVersion: 2, Kind: KindQemuVirtio, Commit: "9999aaa", BuiltAt: "2026-12-07T03:00:00Z"})

	if !IsInstalledForKind(cfg, DefaultKind, "8499c4e") || !IsInstalledForKind(cfg, KindQemuVirtio, "8499c4e") {
		t.Fatal("expected both kinds to report 8499c4e installed")
	}
	if IsInstalledForKind(cfg, DefaultKind, "9999aaa") {
		t.Fatal("reims-vgpu should not report qemu-virtio commit 9999aaa as installed")
	}

	// Activating qemu-virtio/8499c4e must NOT disturb macOS ActiveRuntime.
	if err := ActivateForKind(context.Background(), cfg, KindQemuVirtio, "8499c4e", nil); err != nil {
		t.Fatalf("ActivateForKind(qemu-virtio): %v", err)
	}
	if cfg.ActiveRuntime != "8499c4e" || cfg.ActiveRuntimeForKind(KindQemuVirtio) != "8499c4e" {
		t.Fatalf("unexpected active state: ActiveRuntime=%q ActiveRuntimes=%v", cfg.ActiveRuntime, cfg.ActiveRuntimes)
	}
	// Switching qemu-virtio to 9999aaa keeps reims-vgpu at 8499c4e.
	if err := Activate(context.Background(), cfg, KindQemuVirtio+"/9999aaa", nil); err != nil {
		t.Fatalf("Activate(qemu-virtio/9999aaa): %v", err)
	}
	if cfg.ActiveRuntime != "8499c4e" || cfg.ActiveRuntimeForKind(KindQemuVirtio) != "9999aaa" {
		t.Fatalf("macOS runtime was disturbed: ActiveRuntime=%q ActiveRuntimes=%v", cfg.ActiveRuntime, cfg.ActiveRuntimes)
	}
	gotVirtio, err := ResolveForKind(cfg, KindQemuVirtio)
	if err != nil || gotVirtio.Commit != "9999aaa" {
		t.Fatalf("ResolveForKind(qemu-virtio) = %+v, err=%v", gotVirtio, err)
	}
	// Removing inactive qemu-virtio/8499c4e leaves reims-vgpu/8499c4e intact.
	removed, err := RemoveForKind(cfg, KindQemuVirtio, "8499c4e")
	if err != nil || removed.Kind != KindQemuVirtio || removed.Commit != "8499c4e" {
		t.Fatalf("RemoveForKind(qemu-virtio, 8499c4e) = %+v, err=%v", removed, err)
	}
	if _, err := os.Stat(reimsDir); err != nil {
		t.Fatalf("reims-vgpu dir should remain untouched: %v", err)
	}
}

func TestListRemoteForKindParsesVirtioAndReimsReleases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/releases"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{
					"tag_name": "runtime-abc1234",
					"name": "Reims Runtime abc1234",
					"prerelease": false,
					"published_at": "2026-12-06T00:00:00Z",
					"assets": [
						{"name": "reims-runtime-win-x64-abc1234.tar.zst", "size": 100, "browser_download_url": "https://example.test/reims.tar.zst"},
						{"name": "reims-runtime-src-abc1234.tar.zst", "size": 50, "browser_download_url": "https://example.test/reims-src.tar.zst"},
						{"name": "SHA256SUMS.txt", "size": 10, "browser_download_url": "https://example.test/reims-sums.txt"}
					]
				},
				{
					"tag_name": "virtio-8499c4e",
					"name": "QEMU VirtIO-GPU Runtime virtio-8499c4e (alpha)",
					"prerelease": true,
					"published_at": "2026-12-07T04:00:00Z",
					"assets": [
						{"name": "qemu-virtio-win-x64-8499c4e.tar.zst", "size": 200, "browser_download_url": "https://example.test/virtio.tar.zst"},
						{"name": "qemu-virtio-src-8499c4e.tar.zst", "size": 80, "browser_download_url": "https://example.test/virtio-src.tar.zst"},
						{"name": "SHA256SUMS.txt", "size": 12, "browser_download_url": "https://example.test/virtio-sums.txt"}
					]
				}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	src := Source{APIBase: srv.URL, Repo: "lemon-casino/vgpu", PlatformOS: "windows", Client: srv.Client()}

	// Default ListRemote keeps backward compatibility (reims-vgpu only).
	reimsList, err := src.ListRemote(context.Background(), true)
	if err != nil || len(reimsList) != 1 || reimsList[0].Kind != DefaultKind || reimsList[0].Commit != "abc1234" {
		t.Fatalf("ListRemote = %+v, err=%v", reimsList, err)
	}

	// KindQemuVirtio returns virtio-8499c4e when includeAlpha=true, empty when includeAlpha=false.
	virtioStable, err := src.ListRemoteForKind(context.Background(), KindQemuVirtio, false)
	if err != nil || len(virtioStable) != 0 {
		t.Fatalf("ListRemoteForKind(qemu-virtio, stable) = %+v, err=%v", virtioStable, err)
	}
	virtioAlpha, err := src.ListRemoteForKind(context.Background(), KindQemuVirtio, true)
	if err != nil || len(virtioAlpha) != 1 || virtioAlpha[0].Kind != KindQemuVirtio || virtioAlpha[0].Commit != "8499c4e" || virtioAlpha[0].Channel != ChannelAlpha {
		t.Fatalf("ListRemoteForKind(qemu-virtio, alpha) = %+v, err=%v", virtioAlpha, err)
	}

	// Empty kind returns both kinds newest-first.
	allList, err := src.ListRemoteForKind(context.Background(), "", true)
	if err != nil || len(allList) != 2 || allList[0].Kind != KindQemuVirtio || allList[1].Kind != DefaultKind {
		t.Fatalf("ListRemoteForKind(all) = %+v, err=%v", allList, err)
	}
}

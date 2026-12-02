package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
)

// Switching the Guest Tools plugin off must stop the bridge for real: feature
// calls get an error instead of quietly starting a new server.
func TestGuestToolsBridgeFollowsPluginSwitch(t *testing.T) {
	dataRoot := t.TempDir()
	mgr, err := plugin.NewManager(plugin.ManagerOptions{DataRoot: dataRoot, HostVersion: "0.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	cfg := config.Default()
	cfg.DataRoot = dataRoot
	cfg.Locale = i18n.EnUS
	a := &App{cfg: cfg, pluginMgr: mgr}

	err = mgr.Registry().Register(plugin.PluginDef{
		Manifest: plugin.Manifest{Schema: 1, ID: builtin.IDGuestTools, Version: "0.0.0"},
		Source:   plugin.SourceBuiltin,
		Trust:    plugin.TrustOfficial,
		Desired:  false,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			srv := guesttools.NewTransportServer(nil)
			if _, err := srv.Start(-1); err != nil {
				return err
			}
			sc.Provide(builtin.ServiceGuestToolsTransport, "1.0.0", srv)
			sc.OnDispose(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = srv.Close(ctx)
			})
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Registry().Reconcile(context.Background())

	if _, _, err := a.ensureGuestToolsBridge(); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("plugin off: want a turned-off error, got %v", err)
	}
	if a.guestTools != nil {
		t.Fatal("plugin off: a feature call started the Guest Tools server")
	}

	if err := mgr.Registry().SetDesired(context.Background(), builtin.IDGuestTools, true); err != nil {
		t.Fatal(err)
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil || srv == nil || port <= 0 {
		t.Fatalf("plugin on: want the plugin's server, got srv=%v port=%d err=%v", srv, port, err)
	}

	if err := mgr.Registry().SetDesired(context.Background(), builtin.IDGuestTools, false); err != nil {
		t.Fatal(err)
	}
	if a.guestToolsEnabled() {
		t.Fatal("plugin switched back off: Guest Tools still reported as available")
	}
}

func TestCoalesceGuestToolsPending(t *testing.T) {
	other := PendingChange{Field: "cpus", From: "4", To: "8"}

	// Booted detached -> attach -> detach cancels cleanly without touching unrelated diffs.
	got := coalesceGuestToolsPending([]PendingChange{other}, true, false, true)
	want := []PendingChange{other, {Field: "guest_tools", From: "detached", To: "attached"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("detached->attach = %+v, want %+v", got, want)
	}
	// Attaching again stays collapsed to a single entry.
	got = coalesceGuestToolsPending(got, true, true, true)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("detached->attach->attach = %+v, want %+v", got, want)
	}
	// Detaching cancels the pending attach completely.
	got = coalesceGuestToolsPending(got, false, true, false)
	if !reflect.DeepEqual(got, []PendingChange{other}) {
		t.Fatalf("detached->attach->detach = %+v, want [%+v]", got, other)
	}

	// Booted attached -> update image while running records attached->updated.
	got = coalesceGuestToolsPending(nil, true, true, true)
	wantUpd := []PendingChange{{Field: "guest_tools", From: "attached", To: "updated"}}
	if !reflect.DeepEqual(got, wantUpd) {
		t.Fatalf("attached->update = %+v, want %+v", got, wantUpd)
	}
	// Detaching after update collapses to attached->ejected.
	got = coalesceGuestToolsPending(got, false, true, false)
	wantEj := []PendingChange{{Field: "guest_tools", From: "attached", To: "ejected"}}
	if !reflect.DeepEqual(got, wantEj) {
		t.Fatalf("attached->update->detach = %+v, want %+v", got, wantEj)
	}
	// Re-attaching the exact same image after detach cancels back to zero diff.
	got = coalesceGuestToolsPending(got, true, false, false)
	if len(got) != 0 {
		t.Fatalf("attached->detach->attach(same) = %+v, want empty", got)
	}
	// Re-attaching a rebuilt image after detach records attached->updated.
	got = coalesceGuestToolsPending(wantEj, true, false, true)
	if !reflect.DeepEqual(got, wantUpd) {
		t.Fatalf("attached->detach->attach(rebuilt) = %+v, want %+v", got, wantUpd)
	}
}

func TestPruneStagedGuestToolsImages(t *testing.T) {
	cfg := config.Default()
	cfg.DataRoot = t.TempDir()
	a := &App{cfg: cfg}

	canonical := a.guestToolsImagePath("macos-tahoe")
	dir := filepath.Dir(canonical)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	staged1 := filepath.Join(dir, "macos-tahoe-tools-1000.img")
	staged2 := filepath.Join(dir, "macos-tahoe-tools-2000.img")
	otherVM := filepath.Join(dir, "other-vm-tools-1000.img")
	for _, p := range []string{canonical, staged1, staged2, otherVM} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a.pruneStagedGuestToolsImages("macos-tahoe", canonical)

	if _, err := os.Stat(canonical); err != nil {
		t.Fatalf("canonical image should remain: %v", err)
	}
	if _, err := os.Stat(otherVM); err != nil {
		t.Fatalf("other VM staged image should remain: %v", err)
	}
	for _, removed := range []string{staged1, staged2} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("staged image %s should have been pruned, err=%v", removed, err)
		}
	}
}

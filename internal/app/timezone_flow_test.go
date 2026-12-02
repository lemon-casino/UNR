package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
)

func TestAppVMTimezoneFlow(t *testing.T) {
	vmDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vmDir, "vm.toml"), []byte("name = \"mac\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm := reims.VMDetail{Name: "mac", Directory: vmDir, State: "running"}
	srv := guesttools.NewTransportServer(nil)
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	a := &App{cfg: &config.Config{DataRoot: t.TempDir()}, guestTools: srv}

	initial, err := a.getVMTimezone(vm)
	if err != nil || initial.Mode != "host" || initial.EffectiveTimezone != initial.HostTimezone ||
		!initial.Running || initial.RequiredAgentVersion != guesttools.TimezoneAgentVersion || initial.GuestConnected {
		t.Fatalf("initial timezone = %+v, %v", initial, err)
	}
	if _, err := os.Stat(filepath.Join(vm.Directory, guesttools.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("reading timezone created a config: %v", err)
	}

	cfg, err := guesttools.LoadOrCreateVMConfig(vm.Directory, vm.Name, t.TempDir(), port)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PreventSleep = true
	if err := guesttools.SaveVMConfig(vm.Directory, cfg); err != nil {
		t.Fatal(err)
	}
	srv.RegisterVM(cfg)
	checkLiveTimezone := func(t *testing.T, want string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/v1/config", port), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var live struct {
			Timezone string `json:"timezone"`
		}
		if err := json.NewDecoder(res.Body).Decode(&live); err != nil || res.StatusCode != http.StatusOK || live.Timezone != want {
			t.Fatalf("live config = %+v, HTTP %d, %v, want timezone %q", live, res.StatusCode, err, want)
		}
	}
	for _, tc := range []struct{ setting, mode, custom, effective string }{
		{"host", "host", "", initial.HostTimezone},
		{"off", "off", "", ""},
		{"America/Argentina/Buenos_Aires", "custom", "America/Argentina/Buenos_Aires", "America/Argentina/Buenos_Aires"},
		{"", "host", "", initial.HostTimezone},
	} {
		got, err := a.setVMTimezone(vm, tc.setting, a.vmDeleteEpoch(vm.Name))
		if err != nil || got.Mode != tc.mode || got.Timezone != tc.custom || got.EffectiveTimezone != tc.effective {
			t.Fatalf("set %q = %+v, %v", tc.setting, got, err)
		}
		stored, _, err := guesttools.ReadVMConfigStrict(vm.Directory)
		if err != nil || stored.GuestTimezone != tc.setting || stored.Token != cfg.Token ||
			stored.Port != cfg.Port || stored.SharedDir != cfg.SharedDir || !stored.PreventSleep {
			t.Fatalf("stored timezone = %q, other settings preserved = %v, %v",
				stored.GuestTimezone, stored.Token == cfg.Token && stored.Port == cfg.Port && stored.SharedDir == cfg.SharedDir && stored.PreventSleep, err)
		}
		persisted, err := a.getVMTimezone(vm)
		if err != nil || persisted.Mode != tc.mode || persisted.EffectiveTimezone != tc.effective {
			t.Fatalf("get after set = %+v, %v", persisted, err)
		}
		checkLiveTimezone(t, tc.effective)
	}
	if _, err := a.setVMTimezone(vm, "../Asia/Shanghai", a.vmDeleteEpoch(vm.Name)); err == nil {
		t.Fatal("accepted invalid timezone")
	}
	stored, _, err := guesttools.ReadVMConfigStrict(vm.Directory)
	if err != nil || stored.GuestTimezone != "" {
		t.Fatalf("invalid timezone changed persisted setting: %q, %v", stored.GuestTimezone, err)
	}
	t.Run("guest_apply_failed", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/v1/status", port),
			bytes.NewBufferString(`{"agent_version":12,"timezone_helper_ready":true,"timezone_error":"apply_failed"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		status, err := a.getVMTimezone(vm)
		if err != nil || res.StatusCode != http.StatusOK || !status.GuestConnected ||
			!status.HelperReady || status.TimezoneError != "apply_failed" {
			t.Fatalf("guest timezone status = %+v, HTTP %d, %v", status, res.StatusCode, err)
		}
	})
}

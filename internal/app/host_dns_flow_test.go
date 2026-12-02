package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
)

func TestAppHostDNSConfig(t *testing.T) {
	a := &App{cfg: &config.Config{DataRoot: t.TempDir()}}
	if got := a.GetHostDNSConfig(); got.Mode != "system" || got.DoHURL != guesttools.DefaultHostDNSDoHURL {
		t.Fatalf("default host DNS = %+v", got)
	}
	valid := guesttools.HostDNSConfig{Mode: "doh", DoHURL: "https://resolver.example.test/custom"}
	if err := a.SetHostDNSConfig(valid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []guesttools.HostDNSConfig{
		{Mode: "auto"}, {Mode: "doh", DoHURL: "http://resolver.example.test"},
		{Mode: "doh", DoHURL: "https:///dns-query"},
	} {
		if err := a.SetHostDNSConfig(bad); err == nil {
			t.Fatalf("accepted invalid config %+v", bad)
		}
		if _, err := a.TestHostDNS(bad); err == nil {
			t.Fatalf("tested invalid config %+v", bad)
		}
	}
	if got := a.GetHostDNSConfig(); got != valid {
		t.Fatalf("host DNS = %+v, want %+v", got, valid)
	}
	persisted, err := config.Load(filepath.Join(a.cfg.DataRoot, config.ConfigFileName))
	if err != nil || persisted.HostDNSMode != valid.Mode || persisted.HostDNSDoHURL != valid.DoHURL {
		t.Fatalf("persisted host DNS = %+v, %v", persisted, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a.ctx = ctx
	if _, err := a.TestHostDNS(valid); !errors.Is(err, context.Canceled) {
		t.Fatalf("connection test should honor app context, got %v", err)
	}
}

func TestAppGuestToolsHostDNSToggle(t *testing.T) {
	const name = "dns-vm"
	vmDir := t.TempDir()
	vmConfigPath := filepath.Join(vmDir, "vm.toml")
	const vmConfig = "vm config kept intact"
	if err := os.WriteFile(vmConfigPath, []byte(vmConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	vm := reims.VMDetail{Name: name, Directory: vmDir, State: "stopped"}

	srv := guesttools.NewTransportServer(nil)
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	a := &App{cfg: &config.Config{DataRoot: t.TempDir()}, guestTools: srv}
	imagePath := a.guestToolsImagePath(name)
	const imageContents = "existing REIMSTOOLS image"
	var token string
	for _, enabled := range []bool{true, false} {
		if !enabled {
			report := func(body string) {
				t.Helper()
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
					fmt.Sprintf("http://127.0.0.1:%d/v1/status", port), strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
					t.Fatalf("status report returned %d", resp.StatusCode)
				}
			}
			report(`{"host_dns_active":true}`)
			if err := a.setGuestToolsHostDNS(vm, false, a.vmDeleteEpoch(name)); err == nil {
				t.Fatal("disabled the host endpoint while macOS still pointed to the proxy")
			}
			cfg, _, err := guesttools.ReadVMConfigStrict(vmDir)
			if err != nil || !cfg.HostDNSEnabled {
				t.Fatalf("failed disable changed the DNS policy, err = %v", err)
			}
			report(`{"host_dns_active":false}`)
			if _, err := os.Stat(imagePath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("toggle created REIMSTOOLS image: %v", err)
			}
			if err := os.MkdirAll(filepath.Dir(imagePath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(imagePath, []byte(imageContents), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.setGuestToolsHostDNS(vm, enabled, a.vmDeleteEpoch(name)); err != nil {
			t.Fatal(err)
		}
		cfg, ok, err := guesttools.ReadVMConfigStrict(vmDir)
		if err != nil || !ok || cfg.HostDNSEnabled != enabled {
			t.Fatalf("VM config = %+v, exists %v, error %v", cfg, ok, err)
		}
		if token != "" && cfg.Token != token {
			t.Fatal("toggling DNS changed the guest token")
		}
		token = cfg.Token
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			fmt.Sprintf("http://127.0.0.1:%d/v1/config", port), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var live GuestToolsHostDNSStatus
		err = json.NewDecoder(resp.Body).Decode(&live)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || live.HostDNSEnabled != enabled {
			t.Fatalf("live config = %+v, HTTP %d, error %v", live, resp.StatusCode, err)
		}
		if status, err := a.getGuestToolsHostDNS(vm, a.vmDeleteEpoch(name)); err != nil || status.HostDNSEnabled != enabled {
			t.Fatalf("app status = %+v, %v", status, err)
		}
	}
	if got, err := os.ReadFile(imagePath); err != nil || string(got) != imageContents {
		t.Fatalf("toggle changed the existing REIMSTOOLS image: %q, %v", got, err)
	}
	if data, err := os.ReadFile(vmConfigPath); err != nil || string(data) != vmConfig {
		t.Fatalf("vm.toml changed: %q, %v", data, err)
	}
}

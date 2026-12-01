package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/guesttools"
	"github.com/Nwflower/reims-go/internal/vmstart"
)

func TestSyncAndDescribeProxyShareLifecycle(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	gt := guesttools.NewServer(nil)
	if _, err := gt.Start(-1); err != nil {
		t.Fatal(err)
	}
	defer gt.Close(context.Background())

	a := &App{
		cfg:        config.Default(),
		guestTools: gt,
	}
	defer a.stopAllProxyRelays()

	// Enable proxy share with shell sync -> relay starts and Guest Tools publishes URL.
	st := a.syncAndDescribeProxyShare("macos-tahoe", true, vmstart.ProxyShareConfig{
		Enabled:      true,
		Mode:         "custom",
		CustomURL:    upstream.URL,
		ApplyToShell: true,
	})
	if !st.RelayActive || st.RelayPort <= 0 || st.GuestProxyURL == "" || st.ShellExportCmd == "" {
		t.Fatalf("expected active proxy relay, got %+v", st)
	}
	if st.RequiredAgentVersion != guesttools.ProxyShareAgentVersion {
		t.Fatalf("RequiredAgentVersion = %d, want %d", st.RequiredAgentVersion, guesttools.ProxyShareAgentVersion)
	}

	// Disabling network immediately tears down the relay.
	stOff := a.syncAndDescribeProxyShare("macos-tahoe", false, vmstart.ProxyShareConfig{
		Enabled:      true,
		Mode:         "custom",
		CustomURL:    upstream.URL,
		ApplyToShell: true,
	})
	if stOff.RelayActive || stOff.RelayPort != 0 || stOff.GuestProxyURL != "" {
		t.Fatalf("expected stopped relay when network off, got %+v", stOff)
	}
}

func TestNormalizeAndFormatMACROMComparison(t *testing.T) {
	mac := "52:54:00:aa:bb:cc"
	rom := "525400AABBCC"
	if normalizeHexIdentity(mac) != normalizeHexIdentity(rom) {
		t.Fatalf("expected MAC %q and ROM %q to match", mac, rom)
	}
	if got := formatColonHex(rom); got != "52:54:00:AA:BB:CC" {
		t.Fatalf("formatColonHex = %q", got)
	}
}

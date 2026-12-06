package packetbridge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/i18n"
)

func TestBridgeRejectsLegacyTransportBeforeOpeningResources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.sock")
	for _, cfg := range []Config{{}, {Port: 12345}, {SocketPath: path, Port: 12345}, {SocketPath: " "}} {
		if err := os.WriteFile(path, []byte("preserve"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, open := range []func() error{
			func() error { _, err := Open(cfg); return err },
			func() error { _, err := openBridgeListener(&cfg); return err },
		} {
			err := open()
			coded, ok := err.(*i18n.CodedError)
			if !ok || coded.Code != "E_NETWORK_LEGACY_TRANSPORT" {
				t.Fatalf("未在捕获设备或监听器打开前拒绝旧通道: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "preserve" {
				t.Fatalf("拒绝配置时删除了已有端点: %v", err)
			}
		}
	}
}

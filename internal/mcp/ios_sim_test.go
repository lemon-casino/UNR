package mcp

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIOSSimToolsEndToEndWithMockSSH(t *testing.T) {
	if len(serverInstructions) > 512 {
		t.Fatalf("serverInstructions length = %d, must remain <= 512 bytes", len(serverInstructions))
	}

	srv := New(t.TempDir(), "0.4.5", nil)
	defer srv.Close()

	srv.BindHost(&fakeHost{
		fn: func(method string, params map[string]any) (any, error) {
			if method == "host/vm.get" {
				if params["vm"] == "ubuntu-dev" {
					return map[string]any{"vm": "ubuntu-dev", "name": "ubuntu-dev", "os_kind": "linux", "state": "running", "ssh_port": float64(2223)}, nil
				}
				return map[string]any{"vm": "macos-xcode", "name": "macos-xcode", "os_kind": "macos", "state": "running", "ssh_port": float64(2222), "ssh_username": "dev"}, nil
			}
			return map[string]any{"ok": true}, nil
		},
	})

	const sampleInventory = `{
  "runtimes": [
    {"identifier": "com.apple.CoreSimulator.SimRuntime.iOS-18-2", "name": "iOS 18.2", "version": "18.2", "buildversion": "22C150", "isAvailable": true}
  ],
  "devices": {
    "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
      {"udid": "11111111-2222-3333-4444-555555555555", "name": "iPhone 16 Pro", "state": "Shutdown", "isAvailable": true, "deviceTypeIdentifier": "com.apple.CoreSimulator.SimDeviceType.iPhone-16-Pro"}
    ]
  }
}`

	var streamedTarEntries []string
	var lastLaunchScript string

	srv.simRun = func(_ context.Context, _, _, _, command string, stdin io.Reader, _ int, _ time.Duration) ([]byte, string, int, error) {
		switch {
		case strings.Contains(command, simctlJSONDelimiter):
			out := "15.3\nXcode 16.2 Build version 16C5032a\n" + simctlJSONDelimiter + "\n" + sampleInventory
			return []byte(out), "", 0, nil
		case strings.Contains(command, "list devices available --json"):
			return []byte(sampleInventory), "", 0, nil
		case strings.Contains(command, "xpcproxy_sim"):
			return []byte("2\n"), "", 0, nil
		case strings.Contains(command, "run_simctl boot "):
			if !strings.Contains(command, "11111111-2222-3333-4444-555555555555") {
				t.Fatalf("expected resolved iPhone 16 Pro UDID in boot script, got:\n%s", command)
			}
			return []byte("Booted\n"), "", 0, nil
		case strings.Contains(command, "tar -xf -"):
			tr := tar.NewReader(stdin)
			for {
				hdr, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("read streamed tar: %v", err)
				}
				streamedTarEntries = append(streamedTarEntries, hdr.Name)
			}
			return []byte("installed\n"), "", 0, nil
		case strings.Contains(command, "run_simctl launch "):
			lastLaunchScript = command
			return []byte("com.example.demo: 7421\n"), "", 0, nil
		case strings.Contains(command, "screenshot --type=png"):
			img := image.NewRGBA(image.Rect(0, 0, 390, 844))
			for y := 0; y < 844; y++ {
				for x := 0; x < 390; x++ {
					if (x/30+y/30)%2 == 0 {
						img.Set(x, y, color.RGBA{30, 140, 240, 255})
					} else {
						img.Set(x, y, color.RGBA{250, 250, 252, 255})
					}
				}
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes(), "", 0, nil
		default:
			return nil, "unexpected command: " + command, 1, nil
		}
	}

	callTool := func(name string, args map[string]any) map[string]any {
		t.Helper()
		reqBytes, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		raw, err := srv.Handle(context.Background(), reqBytes)
		if err != nil {
			t.Fatalf("%s Handle error: %v", name, err)
		}
		var resp struct {
			Result map[string]any `json:"result"`
			Error  *rpcError      `json:"error"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("%s unmarshal: %v", name, err)
		}
		if resp.Error != nil {
			t.Fatalf("%s RPC error: %+v", name, resp.Error)
		}
		return resp.Result
	}

	// 1. Non-macOS VM must return structured unsupported error.
	badRes := callTool("ios_sim_list", map[string]any{"vm": "ubuntu-dev"})
	if badRes["isError"] != true {
		t.Fatalf("expected error on Linux VM, got %+v", badRes)
	}

	// 2. ios_sim_list on macOS VM.
	listRes := callTool("ios_sim_list", map[string]any{"vm": "macos-xcode"})
	content := listRes["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(content, "iPhone 16 Pro") || !strings.Contains(content, "15.3") {
		t.Fatalf("unexpected ios_sim_list output: %s", content)
	}

	// 3. ios_sim_boot auto-picks iPhone 16 Pro and ios_sim_boot unwedge reaps xpcproxy_sim.
	bootRes := callTool("ios_sim_boot", map[string]any{"vm": "macos-xcode", "action": "boot"})
	if bootRes["isError"] == true {
		t.Fatalf("ios_sim_boot failed: %+v", bootRes)
	}
	unwedgeRes := callTool("ios_sim_boot", map[string]any{"vm": "macos-xcode", "action": "unwedge"})
	unwedgeText := unwedgeRes["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(unwedgeText, `"reaped_xpcproxy_sim": 2`) {
		t.Fatalf("unexpected unwedge result: %s", unwedgeText)
	}

	// 4. ios_sim_install streams a local .app bundle directory over tar stdin.
	appDir := filepath.Join(t.TempDir(), "DemoApp.app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "DemoApp"), []byte("mach-o"), 0o755); err != nil {
		t.Fatal(err)
	}
	instRes := callTool("ios_sim_install", map[string]any{"vm": "macos-xcode", "app_path": appDir})
	if instRes["isError"] == true {
		t.Fatalf("ios_sim_install failed: %+v", instRes)
	}
	if len(streamedTarEntries) < 3 {
		t.Fatalf("expected streamed tar entries for DemoApp.app, got %v", streamedTarEntries)
	}

	// 5. ios_sim_launch with SIMCTL_CHILD_ env and args.
	launchRes := callTool("ios_sim_launch", map[string]any{
		"vm":        "macos-xcode",
		"bundle_id": "com.example.demo",
		"args":      []string{"--uitest"},
		"env":       map[string]string{"API_ENV": "staging"},
	})
	if launchRes["isError"] == true || !strings.Contains(lastLaunchScript, "SIMCTL_CHILD_API_ENV='staging'") {
		t.Fatalf("unexpected ios_sim_launch result=%+v script=%s", launchRes, lastLaunchScript)
	}

	// 6. ios_sim_screenshot returns inline vision image + blank=false metadata.
	shotRes := callTool("ios_sim_screenshot", map[string]any{"vm": "macos-xcode"})
	blocks := shotRes["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("expected [image, text] blocks, got %+v", shotRes)
	}
	imgBlock := blocks[0].(map[string]any)
	txtBlock := blocks[1].(map[string]any)
	if imgBlock["type"] != "image" || imgBlock["mimeType"] != "image/jpeg" {
		t.Fatalf("unexpected image block: %+v", imgBlock)
	}
	if !strings.Contains(txtBlock["text"].(string), "blank=false") {
		t.Fatalf("expected blank=false in screenshot text: %v", txtBlock["text"])
	}
}

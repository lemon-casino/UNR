package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeADBHost struct {
	state   string
	adbPort int
	osKind  string
}

func (f *fakeADBHost) Call(_ context.Context, method string, params any, out any) error {
	var resp any
	switch method {
	case "host/vm.get":
		resp = map[string]any{
			"vm":         "android-1",
			"name":       "android-1",
			"driver_id":  "builtin.driver.qemu-android",
			"os_kind":    f.osKind,
			"state":      f.state,
			"authorized": true,
			"adb_port":   f.adbPort,
		}
	case "host/adb.status":
		resp = map[string]any{
			"vm":            "android-1",
			"os_kind":       f.osKind,
			"state":         f.state,
			"adb_port":      f.adbPort,
			"adb_endpoint":  "127.0.0.1:5555",
			"adb_available": true,
			"probe":         map[string]any{"status": "ready", "port": f.adbPort, "banner": "device::bliss"},
		}
	default:
		resp = map[string]any{"ok": true}
	}
	b, _ := json.Marshal(resp)
	return json.Unmarshal(b, out)
}

func callToolJSON(t *testing.T, srv *Server, name string, args map[string]any) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	respBytes, err := srv.Handle(context.Background(), raw)
	if err != nil {
		t.Fatalf("Handle(%s): %v", name, err)
	}
	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		t.Fatalf("unmarshal(%s): %v", name, err)
	}
	if resp.Error != nil {
		t.Fatalf("rpc error(%s): %+v", name, resp.Error)
	}
	if len(resp.Result.Content) == 0 {
		t.Fatalf("empty content for %s", name)
	}
	return resp.Result.Content[0].Text, resp.Result.IsError
}

func TestMCPADBToolsFlow(t *testing.T) {
	srv := New(t.TempDir(), "0.3.0", nil)
	srv.BindHost(&fakeADBHost{state: "running", adbPort: 5555, osKind: "android"})

	var calls [][]string
	srv.adbRun = func(_ context.Context, args ...string) (string, string, int, error) {
		calls = append(calls, append([]string(nil), args...))
		if len(args) >= 2 && args[0] == "connect" {
			return "connected to " + args[1], "", 0, nil
		}
		if len(args) >= 4 && args[2] == "shell" {
			return "bliss_x86_64\n", "", 0, nil
		}
		if len(args) >= 4 && args[2] == "push" {
			return "1 file pushed.", "", 0, nil
		}
		if len(args) >= 4 && args[2] == "pull" {
			return "1 file pulled.", "", 0, nil
		}
		if len(args) >= 4 && args[2] == "install" {
			return "Success", "", 0, nil
		}
		return "", "", 0, nil
	}

	// 1. adb_status delegates to host/adb.status
	txt, isErr := callToolJSON(t, srv, "adb_status", map[string]any{"vm": "android-1"})
	if isErr || !strings.Contains(txt, `"status": "ready"`) {
		t.Fatalf("adb_status = (%v, %s)", isErr, txt)
	}

	// 2. adb_shell connects and executes
	txt, isErr = callToolJSON(t, srv, "adb_shell", map[string]any{"vm": "android-1", "command": "getprop ro.product.name"})
	if isErr || !strings.Contains(txt, "bliss_x86_64") {
		t.Fatalf("adb_shell = (%v, %s)", isErr, txt)
	}

	// 3. adb_push validates host file + absolute remote path
	tmpFile := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt, isErr = callToolJSON(t, srv, "adb_push", map[string]any{
		"vm":          "android-1",
		"local_path":  tmpFile,
		"remote_path": "/sdcard/Download/sample.txt",
	})
	if isErr || !strings.Contains(txt, `"ok": true`) {
		t.Fatalf("adb_push = (%v, %s)", isErr, txt)
	}

	// 4. adb_pull creates destination dir and pulls
	dstFile := filepath.Join(t.TempDir(), "nested", "pulled.txt")
	txt, isErr = callToolJSON(t, srv, "adb_pull", map[string]any{
		"vm":          "android-1",
		"remote_path": "/sdcard/Download/sample.txt",
		"local_path":  dstFile,
	})
	if isErr || !strings.Contains(txt, `"ok": true`) {
		t.Fatalf("adb_pull = (%v, %s)", isErr, txt)
	}

	// 5. adb_install passes -r -g when requested
	apkFile := filepath.Join(t.TempDir(), "demo.apk")
	if err := os.WriteFile(apkFile, []byte("PK\x03\x04"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt, isErr = callToolJSON(t, srv, "adb_install", map[string]any{
		"vm":                "android-1",
		"apk_path":          apkFile,
		"replace":           true,
		"grant_permissions": true,
	})
	if isErr || !strings.Contains(txt, "Success") {
		t.Fatalf("adb_install = (%v, %s)", isErr, txt)
	}
	last := strings.Join(calls[len(calls)-1], " ")
	if !strings.Contains(last, "-s 127.0.0.1:5555 install -r -g ") {
		t.Fatalf("unexpected adb install args: %s", last)
	}

	// 6. Rejects relative remote_path
	txt, isErr = callToolJSON(t, srv, "adb_push", map[string]any{
		"vm":          "android-1",
		"local_path":  tmpFile,
		"remote_path": "sdcard/relative.txt",
	})
	if !isErr || !strings.Contains(txt, "starting with '/'") {
		t.Fatalf("expected relative path rejection, got (%v, %s)", isErr, txt)
	}

	// 7. Rejects stopped VM
	srv.BindHost(&fakeADBHost{state: "stopped", adbPort: 5555, osKind: "android"})
	txt, isErr = callToolJSON(t, srv, "adb_shell", map[string]any{"vm": "android-1", "command": "id"})
	if !isErr || !strings.Contains(txt, "vm_not_running") {
		t.Fatalf("expected vm_not_running error, got (%v, %s)", isErr, txt)
	}
}

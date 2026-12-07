package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

type fakeHost struct {
	calls []string
	fn    func(method string, params map[string]any) (any, error)
}

func (f *fakeHost) Call(_ context.Context, method string, params any, out any) error {
	f.calls = append(f.calls, method)
	var m map[string]any
	if params != nil {
		b, _ := json.Marshal(params)
		_ = json.Unmarshal(b, &m)
	}
	res, err := f.fn(method, m)
	if err != nil {
		return err
	}
	if out != nil && res != nil {
		b, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, out)
	}
	return nil
}

func makeTestImageBase64(t *testing.T, usePNG bool, w, h int, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if usePNG {
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestInitializeToolsResourcesAndEnhancements(t *testing.T) {
	srv := New(t.TempDir(), "0.2.13", nil)
	defer srv.Close()
	pngData := makeTestImageBase64(t, true, 160, 90, color.RGBA{40, 120, 220, 255})
	jpgData := makeTestImageBase64(t, false, 160, 90, color.RGBA{40, 120, 220, 255})
	fh := &fakeHost{
		fn: func(method string, params map[string]any) (any, error) {
			switch method {
			case "host/vm.list":
				return map[string]any{"vms": []any{map[string]any{"vm": "macos-tahoe", "name": "macos-tahoe", "state": "running", "authorized": true}}}, nil
			case "host/vm.get":
				return map[string]any{"vm": "macos-tahoe", "name": "macos-tahoe", "state": "running", "authorized": true, "ssh_port": 2222, "ssh_username": "lemon"}, nil
			case "host/vm.logs":
				return map[string]any{"vm": "macos-tahoe", "serial": params["serial"], "text": "boot ok\n"}, nil
			case "host/vm.stats":
				return map[string]any{"name": "macos-tahoe", "running": true, "cpu_percent": 12.5}, nil
			case "host/guest.status":
				return map[string]any{"vm": "macos-tahoe", "guest_tools_connected": true, "guest_tools_agent_version": 13}, nil
			case "host/info":
				return map[string]any{"app": "Lemon-UNR", "logical_cpus": 16}, nil
			case "host/console.screenshot":
				if params["format"] == "png" {
					return map[string]any{"mime_type": "image/png", "width": 160, "height": 90, "source_width": 1600, "source_height": 900, "blank": false, "data": pngData}, nil
				}
				return map[string]any{"mime_type": "image/jpeg", "width": 160, "height": 90, "source_width": 1600, "source_height": 900, "blank": false, "data": jpgData}, nil
			case "host/console.pointer":
				return map[string]any{"ok": true}, nil
			case "host/vm.clone":
				return map[string]any{"vm": params["clone_name"], "owned": true}, nil
			case "host/vm.snapshot.delete":
				return map[string]any{"ok": true, "name": params["name"]}, nil
			default:
				return map[string]any{"ok": true}, nil
			}
		},
	}
	srv.BindHost(fh)

	// 1. initialize
	raw, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"lemon-unr-mcp"`) {
		t.Fatalf("unexpected initialize reply: %s", raw)
	}

	// 2. tools/list has all 38 tools (24 upstream compatible + 14 Lemon-UNR enhancements)
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != ToolCount() {
		t.Fatalf("tools count = %d, want %d", len(listResp.Result.Tools), ToolCount())
	}

	// 3. resources/list and resources/read for both lemon-unr:// and legacy reims:// URIs
	for _, uri := range []string{
		"lemon-unr://vm/macos-tahoe/screen",
		"reims://vm/macos-tahoe/screen",
		"lemon-unr://vm/macos-tahoe/info",
		"lemon-unr://vm/macos-tahoe/logs/qemu",
		"lemon-unr://vm/macos-tahoe/logs/serial",
	} {
		reqBody, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": uri, "method": "resources/read", "params": map[string]any{"uri": uri}})
		respRaw, err := srv.Handle(context.Background(), reqBody)
		if err != nil || strings.Contains(string(respRaw), `"error"`) {
			t.Fatalf("resources/read %s failed: err=%v resp=%s", uri, err, respRaw)
		}
	}

	// 4. computer PNG screenshot + zoom + triple_click
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"computer","arguments":{"vm":"macos-tahoe","action":"screenshot","format":"png"}}}`))
	if err != nil || !strings.Contains(string(raw), `"image/png"`) {
		t.Fatalf("PNG screenshot failed: err=%v raw=%s", err, raw)
	}
	fh.calls = nil
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"computer","arguments":{"vm":"macos-tahoe","action":"triple_click","x":10,"y":20}}}`))
	if err != nil || strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("triple_click failed: err=%v raw=%s", err, raw)
	}
	pointerCalls := 0
	for _, c := range fh.calls {
		if c == "host/console.pointer" {
			pointerCalls++
		}
	}
	if pointerCalls != 4 { // 1 move + 3 clicks
		t.Fatalf("triple_click pointer calls = %d, want 4", pointerCalls)
	}

	// 5. session_create + session_list + snapshot_delete
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"session_create","arguments":{"vm":"macos-tahoe","isolation":"clone"}}}`))
	if err != nil || strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("session_create failed: err=%v raw=%s", err, raw)
	}
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"session_list","arguments":{}}}`))
	if err != nil || !strings.Contains(string(raw), `"__agent-`) {
		t.Fatalf("session_list failed: err=%v raw=%s", err, raw)
	}
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"snapshot_delete","arguments":{"vm":"macos-tahoe","name":"snap1"}}}`))
	if err != nil || strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("snapshot_delete failed: err=%v raw=%s", err, raw)
	}
}

func TestStreamableHTTPServerSecurityAndLifecycle(t *testing.T) {
	srv := New(t.TempDir(), "0.2.13", nil)
	defer srv.Close()
	token, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	hs, err := StartHTTP(srv, 0, token)
	if err != nil {
		t.Fatal(err)
	}
	defer hs.Close(context.Background())

	if !strings.HasPrefix(hs.EndpointURL(), "http://127.0.0.1:") {
		t.Fatalf("expected loopback endpoint, got %s", hs.EndpointURL())
	}

	client := &http.Client{Transport: &http.Transport{Proxy: nil}}

	// Reject missing token
	resp, err := client.Post(hs.EndpointURL(), "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", resp.StatusCode)
	}

	// Reject cross-origin DNS rebinding
	req, _ := http.NewRequest(http.MethodPost, hs.EndpointURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil origin status = %d, want 403", resp.StatusCode)
	}

	// Authorized initialize issues Mcp-Session-Id
	req, _ = http.NewRequest(http.MethodPost, hs.EndpointURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sid := resp.Header.Get("Mcp-Session-Id")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || sid == "" {
		t.Fatalf("initialize status=%d sid=%q", resp.StatusCode, sid)
	}

	// Notification returns 202 Accepted
	req, _ = http.NewRequest(http.MethodPost, hs.EndpointURL(), strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", sid)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", resp.StatusCode)
	}

	// DELETE closes session
	req, _ = http.NewRequest(http.MethodDelete, hs.EndpointURL(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Mcp-Session-Id", sid)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", resp.StatusCode)
	}

	// Modern 2026-07-28 stateless server/discover over HTTP echoes MCP-Protocol-Version=2026-07-28 without session ID
	discoverReq := `{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`
	req, _ = http.NewRequest(http.MethodPost, hs.EndpointURL(), strings.NewReader(discoverReq))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	gotProto := resp.Header.Get("MCP-Protocol-Version")
	gotSid := resp.Header.Get("Mcp-Session-Id")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotProto != modernProtocolVersion || gotSid != "" {
		t.Fatalf("server/discover HTTP status=%d proto=%q sid=%q", resp.StatusCode, gotProto, gotSid)
	}
}

func TestLCodeModern2026AndLegacyProtocolNegotiation(t *testing.T) {
	srv := New(t.TempDir(), "0.2.13", nil)
	defer srv.Close()

	// 1. MCP 2026-07-28 server/discover
	raw, err := srv.Handle(context.Background(), json.RawMessage(`{
		"jsonrpc":"2.0","id":1,"method":"server/discover",
		"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	var disc struct {
		Result struct {
			ResultType        string         `json:"resultType"`
			TTLMs             int            `json:"ttlMs"`
			CacheScope        string         `json:"cacheScope"`
			SupportedVersions []string       `json:"supportedVersions"`
			Instructions      string         `json:"instructions"`
			Meta              map[string]any `json:"_meta"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &disc); err != nil {
		t.Fatalf("unmarshal discover: %v raw=%s", err, raw)
	}
	if disc.Result.ResultType != "complete" || disc.Result.CacheScope != "private" || disc.Result.TTLMs <= 0 {
		t.Fatalf("unexpected discover envelope: %+v", disc.Result)
	}
	if len(disc.Result.SupportedVersions) == 0 || disc.Result.SupportedVersions[0] != "2026-07-28" {
		t.Fatalf("unexpected supportedVersions: %+v", disc.Result.SupportedVersions)
	}
	if len(disc.Result.Instructions) == 0 || len(disc.Result.Instructions) > 512 {
		t.Fatalf("instructions len = %d, want 1..512", len(disc.Result.Instructions))
	}
	if _, ok := disc.Result.Meta[metaKeyServerInfo]; !ok {
		t.Fatalf("missing %s in discover _meta: %+v", metaKeyServerInfo, disc.Result.Meta)
	}

	// 2. tools/list under 2026-07-28 includes ttlMs, cacheScope, and annotations on all 40 tools
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{
		"jsonrpc":"2.0","id":2,"method":"tools/list",
		"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	var toolsResp struct {
		Result struct {
			ResultType string `json:"resultType"`
			TTLMs      int    `json:"ttlMs"`
			CacheScope string `json:"cacheScope"`
			Tools      []struct {
				Name        string          `json:"name"`
				Title       string          `json:"title"`
				Annotations map[string]bool `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &toolsResp); err != nil {
		t.Fatal(err)
	}
	if toolsResp.Result.CacheScope != "private" || toolsResp.Result.TTLMs <= 0 || toolsResp.Result.ResultType != "complete" {
		t.Fatalf("missing 2026 CacheableResult fields in tools/list: %+v", toolsResp.Result)
	}
	if len(toolsResp.Result.Tools) != ToolCount() {
		t.Fatalf("tools count = %d, want %d", len(toolsResp.Result.Tools), ToolCount())
	}
	readOnlyCount := 0
	for _, tool := range toolsResp.Result.Tools {
		if tool.Title == "" {
			t.Errorf("tool %s missing title", tool.Name)
		}
		if len(tool.Annotations) < 4 {
			t.Errorf("tool %s missing full annotations: %+v", tool.Name, tool.Annotations)
		}
		if tool.Annotations["readOnlyHint"] && !tool.Annotations["destructiveHint"] {
			readOnlyCount++
		}
	}
	if readOnlyCount < 15 {
		t.Fatalf("expected >=15 readOnlyHint tools for LCode writes-mode auto-approval, got %d", readOnlyCount)
	}

	// 3. resources/templates/list
	raw, err = srv.Handle(context.Background(), json.RawMessage(`{
		"jsonrpc":"2.0","id":3,"method":"resources/templates/list",
		"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}
	}`))
	if err != nil || !strings.Contains(string(raw), `"lemon-unr://vm/{vm}/screen"`) || !strings.Contains(string(raw), `"cacheScope":"private"`) {
		t.Fatalf("unexpected resources/templates/list response: err=%v raw=%s", err, raw)
	}

	// 4. Legacy initialize version negotiation
	for _, want := range []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"} {
		req := `{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"` + want + `"}}`
		raw, err := srv.Handle(context.Background(), json.RawMessage(req))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"protocolVersion":"`+want+`"`) {
			t.Fatalf("initialize(%s) did not echo version: %s", want, raw)
		}
		if !strings.Contains(string(raw), `"instructions":`) {
			t.Fatalf("initialize(%s) missing instructions: %s", want, raw)
		}
	}
}

func TestInlineImageBudgetFitsLCode200KiBLimit(t *testing.T) {
	srv := New(t.TempDir(), "0.2.13", nil)
	defer srv.Close()

	// Synthesize a high-entropy 1280x800 image whose default quality=95 JPEG exceeds 250 KiB base64.
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	var seed uint32 = 0x12345678
	for y := range 800 {
		for x := range 1280 {
			seed = seed*1664525 + 1013904223
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(seed >> 24),
				G: uint8(seed >> 16),
				B: uint8(seed >> 8),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	oversizedB64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	if len(oversizedB64) <= defaultInlineImageMaxBase64Bytes {
		t.Fatalf("test fixture must exceed 200 KiB base64, got %d bytes", len(oversizedB64))
	}

	srv.BindHost(&fakeHost{
		fn: func(method string, _ map[string]any) (any, error) {
			if method == "host/console.screenshot" {
				return map[string]any{
					"mime_type":     "image/jpeg",
					"width":         1280,
					"height":        800,
					"source_width":  1280,
					"source_height": 800,
					"blank":         false,
					"data":          oversizedB64,
				}, nil
			}
			return map[string]any{"ok": true}, nil
		},
	})

	// Default screenshot fits <= 200 KiB base64 and keeps image block first
	raw, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"computer","arguments":{"vm":"macos","action":"screenshot"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			Content []struct {
				Type     string `json:"type"`
				Data     string `json:"data"`
				MIMEType string `json:"mimeType"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Result.Content) != 2 || resp.Result.Content[0].Type != "image" || resp.Result.Content[1].Type != "text" {
		t.Fatalf("expected image-first then text content blocks, got %+v", resp.Result.Content)
	}
	if got := len(resp.Result.Content[0].Data); got > defaultInlineImageMaxBase64Bytes {
		t.Fatalf("default screenshot base64 size = %d, want <= %d (LCode 200 KiB inline limit)", got, defaultInlineImageMaxBase64Bytes)
	}

	// Explicit max_base64_bytes=0 preserves original uncompressed payload
	rawFull, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"computer","arguments":{"vm":"macos","action":"screenshot","max_base64_bytes":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawFull, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Result.Content[0].Data) != len(oversizedB64) {
		t.Fatalf("max_base64_bytes=0 len = %d, want original %d", len(resp.Result.Content[0].Data), len(oversizedB64))
	}
}

func TestVMAttachAndEjectISOTools(t *testing.T) {
	srv := New(t.TempDir(), "0.3.0", nil)
	defer srv.Close()

	var calls []string
	var lastISO string
	srv.BindHost(&fakeHost{
		fn: func(method string, params map[string]any) (any, error) {
			calls = append(calls, method)
			switch method {
			case "host/vm.attachISO":
				lastISO, _ = params["iso_path"].(string)
				return map[string]any{"ok": true, "vm": params["vm"], "iso_path": lastISO, "hotplugged": true}, nil
			case "host/vm.ejectISO":
				return map[string]any{"ok": true, "vm": params["vm"], "ejected": true, "hot_ejected": true}, nil
			default:
				return map[string]any{"ok": true}, nil
			}
		},
	})

	// Missing iso_path returns tool error without invoking host.
	rawErr, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"vm_attach_iso","arguments":{"vm":"ubuntu"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawErr), `"isError":true`) || !strings.Contains(string(rawErr), "iso_path") {
		t.Fatalf("expected missing iso_path error, got: %s", rawErr)
	}
	if len(calls) != 0 {
		t.Fatalf("expected no host calls on invalid params, got %v", calls)
	}

	// Valid attach forwards to host/vm.attachISO.
	rawAttach, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"vm_attach_iso","arguments":{"vm":"ubuntu","iso_path":"D:\\ISOs\\ubuntu.iso"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawAttach), `"isError":true`) || !strings.Contains(string(rawAttach), `\"hotplugged\": true`) {
		t.Fatalf("unexpected vm_attach_iso response: %s", rawAttach)
	}
	if lastISO != `D:\ISOs\ubuntu.iso` {
		t.Fatalf("forwarded iso_path = %q", lastISO)
	}

	// Valid eject forwards to host/vm.ejectISO.
	rawEject, err := srv.Handle(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"vm_eject_iso","arguments":{"vm":"ubuntu"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawEject), `"isError":true`) || !strings.Contains(string(rawEject), `\"hot_ejected\": true`) {
		t.Fatalf("unexpected vm_eject_iso response: %s", rawEject)
	}
	if len(calls) != 2 || calls[0] != "host/vm.attachISO" || calls[1] != "host/vm.ejectISO" {
		t.Fatalf("unexpected host calls: %v", calls)
	}
}

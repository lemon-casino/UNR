package guesttools

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDnDHostToGuestRoundTripFilesAndFolders(t *testing.T) {
	srv := NewServer(&memClipboard{})
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	token := strings.Repeat("a", 40)
	srv.RegisterVM(VMConfig{
		VMName:    "mac",
		Token:     token,
		Port:      port,
		SharedDir: t.TempDir(),
	})

	// Create host test tree: a file + a nested folder with Chinese name + an empty subfolder.
	srcRoot := t.TempDir()
	hostFile := filepath.Join(srcRoot, "hello.txt")
	if err := os.WriteFile(hostFile, []byte("from-windows"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostFolder := filepath.Join(srcRoot, "测试文件夹")
	if err := os.MkdirAll(filepath.Join(hostFolder, "sub", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostFolder, "sub", "nested.md"), []byte("# ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	guestDone := make(chan error, 1)
	extractedDir := t.TempDir()

	// Simulated macOS Guest Tools dnd_inbox_loop.
	go func() {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/dnd/inbox?wait=5", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			guestDone <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			guestDone <- fmt.Errorf("inbox status = %d", resp.StatusCode)
			return
		}
		dropID := resp.Header.Get("X-Drop-Id")
		if dropID == "" {
			guestDone <- fmt.Errorf("missing X-Drop-Id")
			return
		}

		// Download tar stream.
		archReq, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/dnd/inbox/archive?id="+dropID, nil)
		archReq.Header.Set("Authorization", "Bearer "+token)
		archResp, err := http.DefaultClient.Do(archReq)
		if err != nil {
			guestDone <- err
			return
		}
		defer archResp.Body.Close()
		if archResp.StatusCode != http.StatusOK {
			guestDone <- fmt.Errorf("archive status = %d", archResp.StatusCode)
			return
		}
		if _, err := extractGuestDragTar(archResp.Body, extractedDir); err != nil {
			guestDone <- err
			return
		}

		// Ack completion.
		ackReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/dnd/inbox/ack?id="+dropID, nil)
		ackReq.Header.Set("Authorization", "Bearer "+token)
		ackResp, err := http.DefaultClient.Do(ackReq)
		if err != nil {
			guestDone <- err
			return
		}
		_ = ackResp.Body.Close()
		guestDone <- nil
	}()

	// Wait briefly so long-poll registers as an active waiter.
	deadline := time.Now().Add(2 * time.Second)
	for !srv.IsDnDReady("mac") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.IsDnDReady("mac") {
		t.Fatal("DnD inbox waiter did not become ready")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	names, err := srv.DeliverHostDropToDesktop(ctx, "mac", []string{hostFile, hostFolder})
	if err != nil {
		t.Fatalf("DeliverHostDropToDesktop: %v", err)
	}
	if len(names) != 2 || names[0] != "hello.txt" || names[1] != "测试文件夹" {
		t.Fatalf("unexpected names: %v", names)
	}
	if err := <-guestDone; err != nil {
		t.Fatalf("guest loop error: %v", err)
	}

	gotFile, err := os.ReadFile(filepath.Join(extractedDir, "hello.txt"))
	if err != nil || string(gotFile) != "from-windows" {
		t.Fatalf("extracted file = (%q, %v)", string(gotFile), err)
	}
	gotNested, err := os.ReadFile(filepath.Join(extractedDir, "测试文件夹", "sub", "nested.md"))
	if err != nil || string(gotNested) != "# ok" {
		t.Fatalf("extracted nested file = (%q, %v)", string(gotNested), err)
	}
	st, err := os.Stat(filepath.Join(extractedDir, "测试文件夹", "sub", "empty"))
	if err != nil || !st.IsDir() {
		t.Fatalf("empty dir not preserved: %v", err)
	}
}

func TestDnDGuestToHostUploadAndTarSlipGuard(t *testing.T) {
	srv := NewServer(&memClipboard{})
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	token := strings.Repeat("b", 40)
	srv.RegisterVM(VMConfig{
		VMName:    "mac",
		Token:     token,
		Port:      port,
		SharedDir: t.TempDir(),
	})

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	stageRoot := t.TempDir()

	// Build a tar stream containing a normal folder+file, an AppleDouble file, a
	// traversal attempt, and a symlink (all unsafe items must be skipped).
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	writeEntry := func(hdr *tar.Header, body string) {
		if hdr.Typeflag == tar.TypeReg {
			hdr.Size = int64(len(body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if _, err := io.WriteString(tw, body); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeEntry(&tar.Header{Name: "fromMac/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
	writeEntry(&tar.Header{Name: "fromMac/notes.txt", Typeflag: tar.TypeReg, Mode: 0o644}, "mac-body")
	writeEntry(&tar.Header{Name: "fromMac/._notes.txt", Typeflag: tar.TypeReg, Mode: 0o644}, "junk")
	writeEntry(&tar.Header{Name: "../escape.txt", Typeflag: tar.TypeReg, Mode: 0o644}, "evil")
	writeEntry(&tar.Header{Name: "fromMac/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "")
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	tarPayload := buf.Bytes()

	guestErr := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/dnd/drag-out?wait=5", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			guestErr <- err
			return
		}
		defer resp.Body.Close()
		dragID := resp.Header.Get("X-Drag-Id")
		if dragID == "" || resp.Header.Get("X-Drag-Mode") != "probe" {
			guestErr <- fmt.Errorf("unexpected headers: id=%q mode=%q", dragID, resp.Header.Get("X-Drag-Mode"))
			return
		}
		upReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/dnd/drag-out/upload?id="+dragID, bytes.NewReader(tarPayload))
		upReq.Header.Set("Authorization", "Bearer "+token)
		upReq.Header.Set("Content-Type", "application/x-tar")
		upResp, err := http.DefaultClient.Do(upReq)
		if err != nil {
			guestErr <- err
			return
		}
		_ = upResp.Body.Close()
		if upResp.StatusCode != http.StatusOK {
			guestErr <- fmt.Errorf("upload status = %d", upResp.StatusCode)
			return
		}
		guestErr <- nil
	}()

	time.Sleep(40 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := srv.RequestGuestDragOut(ctx, "mac", stageRoot, false)
	if err != nil {
		t.Fatalf("RequestGuestDragOut: %v", err)
	}
	if err := <-guestErr; err != nil {
		t.Fatalf("guest upload err: %v", err)
	}
	if res.Status != "ok" || len(res.Paths) != 1 || filepath.Base(res.Paths[0]) != "fromMac" {
		t.Fatalf("unexpected drag-out result: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(res.Paths[0], "notes.txt"))
	if err != nil || string(got) != "mac-body" {
		t.Fatalf("notes.txt = (%q, %v)", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(res.Paths[0], "._notes.txt")); !os.IsNotExist(err) {
		t.Fatalf("AppleDouble sidecar should be skipped")
	}
	if _, err := os.Stat(filepath.Join(stageRoot, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("path traversal escaped staging dir")
	}
	if _, err := os.Lstat(filepath.Join(res.Paths[0], "link")); !os.IsNotExist(err) {
		t.Fatalf("symlink should be skipped")
	}
}

func TestDnDProbePrunesQueuedBaseline(t *testing.T) {
	srv := NewServer(&memClipboard{})
	port, err := srv.Start(-1)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	token := strings.Repeat("c", 40)
	srv.RegisterVM(VMConfig{
		VMName:    "mac",
		Token:     token,
		Port:      port,
		SharedDir: t.TempDir(),
	})

	// Mark the VM as recently polled so RequestGuestDragOut enqueues requests
	// while the guest is temporarily busy running a prior osascript.
	srv.mu.Lock()
	srv.vms["mac"].lastDnDOutPoll = time.Now()
	srv.mu.Unlock()

	baseDone := make(chan GuestDragOutResult, 1)
	go func() {
		res, _ := srv.RequestGuestDragOut(context.Background(), "mac", "", true)
		baseDone <- res
	}()

	// Wait until the baseline request is queued.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		n := len(srv.vms["mac"].dndOutQueue)
		srv.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Queue a real probe: it must prune the stale baseline immediately so the
	// guest picks up the probe first when it returns to /v1/dnd/drag-out.
	probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probeDone := make(chan GuestDragOutResult, 1)
	go func() {
		res, _ := srv.RequestGuestDragOut(probeCtx, "mac", t.TempDir(), false)
		probeDone <- res
	}()

	select {
	case res := <-baseDone:
		if res.Status != "baseline" {
			t.Fatalf("pruned baseline status = %q, want baseline", res.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("stale baseline was not pruned by real drag-out probe")
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/dnd/drag-out?wait=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET drag-out: %v", err)
	}
	defer resp.Body.Close()
	if got := resp.Header.Get("X-Drag-Mode"); got != "probe" {
		t.Fatalf("first dequeued mode = %q, want probe", got)
	}
	dragID := resp.Header.Get("X-Drag-Id")
	finReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/dnd/drag-out/result?id="+dragID+"&status=empty", nil)
	finReq.Header.Set("Authorization", "Bearer "+token)
	finResp, err := http.DefaultClient.Do(finReq)
	if err != nil {
		t.Fatalf("POST result: %v", err)
	}
	_ = finResp.Body.Close()

	select {
	case res := <-probeDone:
		if res.Status != "empty" {
			t.Fatalf("probe result = %q, want empty", res.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("probe did not complete")
	}
}

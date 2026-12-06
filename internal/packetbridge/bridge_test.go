//go:build windows

package packetbridge

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/testutil/socketdir"
)

func TestBridgeAFUnixPeerAuth(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := socketdir.New(t)
	if err := os.WriteFile(filepath.Join(dir, "qemu.pid"), []byte(fmt.Sprint(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "bridge.sock")
	cfg := Config{SocketPath: sockPath, VMDir: dir, QEMUPath: exe}
	l, err := openBridgeListener(&cfg)
	if err != nil {
		t.Fatalf("openBridgeListener unix: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{cfg: cfg, listener: l, ctx: ctx, cancel: cancel, sendCh: make(chan []byte, 16)}
	b.wg.Add(2)
	go b.accept()
	go b.writeGuest()
	t.Cleanup(func() {
		b.Close()
	})

	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("dial unix: %v", err)
	}
	defer conn.Close()

	waitCtx, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	if err := b.WaitConnected(waitCtx); err != nil {
		t.Fatalf("AF_UNIX peer auth failed: %v", err)
	}
}

func TestBridgeClosePreservesReplacementSocket(t *testing.T) {
	dir := socketdir.New(t)
	cfg := Config{SocketPath: filepath.Join(dir, "b.sock")}
	listener, err := openBridgeListener(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bridge{cfg: cfg, listener: listener, ctx: ctx, cancel: cancel}
	// 让旧接收任务在监听端点关闭后仍待退出，形成真实的关闭和重连交错。
	b.wg.Add(1)
	closed := make(chan struct{})
	go func() { b.Close(); close(closed) }()
	<-ctx.Done()
	b.mu.Lock()
	b.mu.Unlock()
	replacement, err := net.Listen("unix", cfg.SocketPath)
	if err != nil {
		b.wg.Done()
		<-closed
		t.Fatal(err)
	}
	defer replacement.Close()
	b.wg.Done()
	<-closed
	conn, err := net.DialTimeout("unix", cfg.SocketPath, time.Second)
	if err != nil {
		t.Fatalf("旧通道关闭删除了新通道的端点: %v", err)
	}
	conn.Close()
}

func TestForwardLocalNonBlockingWhenPeerStalled(t *testing.T) {
	guestA := mustMAC(t, "52:54:00:00:00:01")
	guestB := mustMAC(t, "52:54:00:00:00:02")
	host := mustMAC(t, "02:00:00:00:00:f0")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := &uplinkHub{
		key:     "test-hub",
		hostMAC: host,
		ctx:     ctx,
		cancel:  cancel,
		bridges: map[*Bridge]bool{},
	}
	bridgeA := &Bridge{translator: newTranslator(guestA, host, false), hub: hub, sendCh: make(chan []byte, 4)}
	// Peer B has a full 1-slot sendCh and no reader (simulating stalled guest).
	bridgeB := &Bridge{translator: newTranslator(guestB, host, false), hub: hub, sendCh: make(chan []byte, 1)}
	bridgeB.sendCh <- []byte{0x00}
	hub.bridges[bridgeA] = true
	hub.bridges[bridgeB] = true

	frame := make([]byte, 64)
	copy(frame[0:6], guestB)
	copy(frame[6:12], guestA)
	frame[12], frame[13] = 0x08, 0x00

	start := time.Now()
	for i := 0; i < 100; i++ {
		if !hub.forwardLocal(bridgeA, frame) {
			t.Fatal("expected unicast delivery to local peer B")
		}
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("stalled peer B blocked sender A for %v", elapsed)
	}
	if bridgeB.Dropped() != 100 {
		t.Fatalf("expected 100 tail-dropped frames on stalled peer B, got %d", bridgeB.Dropped())
	}

	// Verify wired hub drops Npcap TX reflection of any local guest MAC.
	reflected := bytes.Repeat([]byte{0xff}, 64)
	copy(reflected[6:12], guestA)
	reflected[12], reflected[13] = 0x08, 0x06
	reflected[18], reflected[19] = 6, 4
	hub.dispatchInbound(reflected)
	if len(bridgeA.sendCh) != 0 {
		t.Fatal("wired hub echoed local guest TX back to guest")
	}
}

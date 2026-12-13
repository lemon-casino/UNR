package qmp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/testutil/socketdir"
)

func startMockPauseQMPServer(t *testing.T, initialRunning bool, initialStatus string, cpus []CPUThread) string {
	t.Helper()
	sock := filepath.Join(socketdir.New(t), "qmp.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("net.Listen(unix, %s): %v", sock, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	running := initialRunning
	status := initialStatus

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = nc.Write([]byte(`{"QMP":{"version":{"qemu":{"major":11,"minor":1,"micro":0}},"capabilities":[]}}` + "\n"))
				sc := bufio.NewScanner(nc)
				for sc.Scan() {
					var req struct {
						Execute string `json:"execute"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					switch req.Execute {
					case "qmp_capabilities":
						_, _ = nc.Write([]byte(`{"return":{}}` + "\n"))
					case "query-status":
						mu.Lock()
						resp, _ := json.Marshal(map[string]any{
							"return": VMStatus{Running: running, Status: status},
						})
						mu.Unlock()
						_, _ = nc.Write(append(resp, '\n'))
					case "stop":
						mu.Lock()
						running = false
						status = "paused"
						mu.Unlock()
						_, _ = nc.Write([]byte(`{"event":"STOP","timestamp":{"seconds":1,"microseconds":0}}` + "\n"))
						_, _ = nc.Write([]byte(`{"return":{}}` + "\n"))
					case "cont":
						mu.Lock()
						if status == "postmigrate" {
							mu.Unlock()
							_, _ = nc.Write([]byte(`{"error":{"class":"GenericError","desc":"postmigrate"}}` + "\n"))
							continue
						}
						running = true
						status = "running"
						mu.Unlock()
						_, _ = nc.Write([]byte(`{"event":"RESUME","timestamp":{"seconds":2,"microseconds":0}}` + "\n"))
						_, _ = nc.Write([]byte(`{"return":{}}` + "\n"))
					case "query-cpus-fast":
						resp, _ := json.Marshal(map[string]any{"return": cpus})
						_, _ = nc.Write(append(resp, '\n'))
					default:
						_, _ = nc.Write([]byte(`{"error":{"class":"CommandNotFound","desc":"unknown"}}` + "\n"))
					}
				}
			}(conn)
		}
	}()
	return sock
}

func TestPauseContAndQueryCPUsFast(t *testing.T) {
	wantCPUs := []CPUThread{
		{CPUIndex: 0, ThreadID: 4100, Target: "x86_64"},
		{CPUIndex: 1, ThreadID: 4104, Target: "x86_64"},
	}
	sock := startMockPauseQMPServer(t, true, "running", wantCPUs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cpus, err := QueryCPUsFastAt(ctx, sock)
	if err != nil {
		t.Fatalf("QueryCPUsFastAt: %v", err)
	}
	if len(cpus) != 2 || cpus[0].ThreadID != 4100 || cpus[1].ThreadID != 4104 {
		t.Fatalf("QueryCPUsFastAt = %+v, want %+v", cpus, wantCPUs)
	}

	if err := PauseAt(ctx, sock); err != nil {
		t.Fatalf("PauseAt: %v", err)
	}
	st, err := QueryStatusAt(ctx, sock)
	if err != nil {
		t.Fatalf("QueryStatusAt after pause: %v", err)
	}
	if st.Running || st.Status != "paused" {
		t.Fatalf("status after PauseAt = %+v, want paused", st)
	}

	if err := ContAt(ctx, sock); err != nil {
		t.Fatalf("ContAt: %v", err)
	}
	st, err = QueryStatusAt(ctx, sock)
	if err != nil {
		t.Fatalf("QueryStatusAt after cont: %v", err)
	}
	if !st.Running || st.Status != "running" {
		t.Fatalf("status after ContAt = %+v, want running", st)
	}
}

func TestContRefusesPostmigrate(t *testing.T) {
	sock := startMockPauseQMPServer(t, false, "postmigrate", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := ContAt(ctx, sock); err == nil {
		t.Fatal("ContAt on postmigrate succeeded, want error")
	}
}

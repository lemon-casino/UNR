package qmp

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
)

func TestFormatHostfwdSpecs(t *testing.T) {
	spec, err := FormatHostfwdAddSpec("TCP", "", 3000, 3000)
	if err != nil || spec != "tcp:127.0.0.1:3000-:3000" {
		t.Fatalf("add spec = %q, %v", spec, err)
	}
	spec, err = FormatHostfwdAddSpec("udp", "0.0.0.0", 5353, 5353)
	if err != nil || spec != "udp:0.0.0.0:5353-:5353" {
		t.Fatalf("udp add spec = %q, %v", spec, err)
	}
	rmSpec, err := FormatHostfwdRemoveSpec("tcp", "127.0.0.1", 3000)
	if err != nil || rmSpec != "tcp:127.0.0.1:3000" {
		t.Fatalf("remove spec = %q, %v", rmSpec, err)
	}
	if _, err := FormatHostfwdAddSpec("icmp", "127.0.0.1", 80, 80); err == nil {
		t.Fatal("expected invalid protocol error")
	}
	if _, err := FormatHostfwdAddSpec("tcp", "192.168.1.1;quit", 80, 80); err == nil {
		t.Fatal("expected invalid bind address error")
	}
	if _, err := FormatHostfwdAddSpec("tcp", "127.0.0.1", 0, 80); err == nil {
		t.Fatal("expected invalid port error")
	}
}

func TestParseInfoUsernet(t *testing.T) {
	sample := `net0 (net0):
  Protocol[State]    FD  Source Address  Port   Dest. Address  Port RecvQ SendQ
  TCP[HOST_FORWARD]  14       127.0.0.1  2222       10.0.2.15    22     0     0
  TCP[HOST_FORWARD]  15               *  3000       10.0.2.15  3000     0     0
  UDP[HOST_FORWARD]  16       127.0.0.1  5353       10.0.2.15  5353     0     0
  TCP[ESTABLISHED]   17       10.0.2.15 51234    93.184.216.34   443     0     0
`
	got := ParseInfoUsernet(sample)
	if len(got) != 3 {
		t.Fatalf("got %d forwards, want 3: %+v", len(got), got)
	}
	if got[0] != (UsernetForward{Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 2222, GuestPort: 22}) {
		t.Fatalf("row 0 = %+v", got[0])
	}
	if got[1] != (UsernetForward{Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 3000, GuestPort: 3000}) {
		t.Fatalf("row 1 = %+v", got[1])
	}
	if got[2] != (UsernetForward{Protocol: "udp", BindAddr: "127.0.0.1", HostPort: 5353, GuestPort: 5353}) {
		t.Fatalf("row 2 = %+v", got[2])
	}
}

func TestQMPHostfwdAddRemoveAndInfo(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var cmds []string
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte(`{"QMP":{"version":{"qemu":{"major":9}}}}` + "\n"))
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var req struct {
				Execute   string         `json:"execute"`
				Arguments map[string]any `json:"arguments"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Execute {
			case "qmp_capabilities":
				_, _ = conn.Write([]byte(`{"return":{}}` + "\n"))
			case "human-monitor-command":
				cmd, _ := req.Arguments["command-line"].(string)
				cmds = append(cmds, cmd)
				switch {
				case strings.Contains(cmd, ":9999"):
					_, _ = conn.Write([]byte(`{"return":"could not set up host forwarding rule 'tcp:127.0.0.1:9999-:80'\r\n"}` + "\n"))
				case cmd == "info usernet":
					reply, _ := json.Marshal("TCP[HOST_FORWARD] 12 127.0.0.1 8080 10.0.2.15 80 0 0\n")
					_, _ = conn.Write([]byte(`{"return":` + string(reply) + `}` + "\n"))
				default:
					_, _ = conn.Write([]byte(`{"return":""}` + "\n"))
				}
			}
		}
	}()

	c, err := Dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if err := c.HostfwdAdd("", "tcp", "127.0.0.1", 8080, 80); err != nil {
		t.Fatalf("HostfwdAdd ok failed: %v", err)
	}
	if err := c.HostfwdAdd("", "tcp", "127.0.0.1", 9999, 80); err == nil || !strings.Contains(err.Error(), "could not set up host forwarding rule") {
		t.Fatalf("expected HMP error for 9999, got %v", err)
	}
	fwds, err := c.InfoUsernet()
	if err != nil || len(fwds) != 1 || fwds[0].HostPort != 8080 || fwds[0].GuestPort != 80 {
		t.Fatalf("InfoUsernet = %+v, %v", fwds, err)
	}
	if err := c.HostfwdRemove("", "tcp", "127.0.0.1", 8080); err != nil {
		t.Fatalf("HostfwdRemove failed: %v", err)
	}
	if len(cmds) != 4 || cmds[0] != "hostfwd_add net0 tcp:127.0.0.1:8080-:80" || cmds[3] != "hostfwd_remove net0 tcp:127.0.0.1:8080" {
		t.Fatalf("unexpected HMP commands: %#v", cmds)
	}
}

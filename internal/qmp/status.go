package qmp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CPUThread describes one guest vCPU execution thread returned by QMP
// `query-cpus-fast`. On Windows QEMU builds, ThreadID is the Win32 thread ID
// from GetCurrentThreadId().
type CPUThread struct {
	CPUIndex int    `json:"cpu-index"`
	ThreadID int    `json:"thread-id"`
	Target   string `json:"target,omitempty"`
}

// QueryStatus reads the VM's current execution status (`query-status`).
func (c *Conn) QueryStatus(ctx context.Context) (VMStatus, error) {
	return queryVMStatusContext(ctx, c)
}

// Pause halts guest vCPU execution in RAM via QMP `stop` (0% host CPU, no disk
// I/O) and verifies that QEMU transitioned out of the running state.
func (c *Conn) Pause(ctx context.Context) error {
	if err := c.ExecuteContext(ctx, "stop", nil, 10*time.Second); err != nil {
		return err
	}
	st, err := queryVMStatusContext(ctx, c)
	if err != nil {
		return fmt.Errorf("verify paused state: %w", err)
	}
	if st.Running {
		return fmt.Errorf("VM remained running after QMP stop (status=%s)", st.Status)
	}
	return nil
}

// Cont wakes a QMP-paused VM in RAM via `cont` and verifies that vCPU execution
// resumed.
func (c *Conn) Cont(ctx context.Context) error {
	st, err := queryVMStatusContext(ctx, c)
	if err == nil && !st.Running && st.Status == "postmigrate" {
		return errors.New("cannot resume a postmigrate QEMU instance in place")
	}
	if err := c.ExecuteContext(ctx, "cont", nil, 10*time.Second); err != nil {
		return err
	}
	after, err := queryVMStatusContext(ctx, c)
	if err != nil {
		return fmt.Errorf("verify running state: %w", err)
	}
	if !after.Running {
		return fmt.Errorf("VM did not enter running state after QMP cont (status=%s)", after.Status)
	}
	return nil
}

// QueryCPUsFast returns each guest vCPU's host OS thread ID via QMP
// `query-cpus-fast` without interrupting guest execution.
func (c *Conn) QueryCPUsFast(ctx context.Context) ([]CPUThread, error) {
	raw, err := c.QueryContext(ctx, "query-cpus-fast", nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var out []CPUThread
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("parse query-cpus-fast: %w", err)
	}
	return out, nil
}

func dialFirstCandidate(ctx context.Context, sockets []string) (*Conn, error) {
	deadline, _ := ctx.Deadline()
	var lastErr error
	for _, sock := range sockets {
		sock = strings.TrimSpace(sock)
		if sock == "" {
			continue
		}
		network, target := resolveQMPEndpoint(sock)
		c, err := dial(ctx, network, target, deadline)
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, errors.New("no QMP socket candidate configured")
	}
	return nil, lastErr
}

// PauseAt halts guest vCPU execution in RAM at the given QMP endpoint.
func PauseAt(ctx context.Context, addr string) error {
	return PauseCandidates(ctx, []string{addr})
}

// PauseCandidates dials the first reachable QMP socket in sockets and pauses vCPUs.
func PauseCandidates(ctx context.Context, sockets []string) error {
	c, err := dialFirstCandidate(ctx, sockets)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Pause(ctx)
}

// ContAt wakes a QMP-paused VM in RAM at the given QMP endpoint.
func ContAt(ctx context.Context, addr string) error {
	return ContCandidates(ctx, []string{addr})
}

// ContCandidates dials the first reachable QMP socket in sockets and resumes vCPUs.
func ContCandidates(ctx context.Context, sockets []string) error {
	c, err := dialFirstCandidate(ctx, sockets)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Cont(ctx)
}

// QueryCPUsFastAt queries vCPU thread IDs at the given QMP endpoint.
func QueryCPUsFastAt(ctx context.Context, addr string) ([]CPUThread, error) {
	return QueryCPUsFastCandidates(ctx, []string{addr})
}

// QueryCPUsFastCandidates dials the first reachable QMP socket in sockets and
// queries vCPU thread IDs via `query-cpus-fast`.
func QueryCPUsFastCandidates(ctx context.Context, sockets []string) ([]CPUThread, error) {
	c, err := dialFirstCandidate(ctx, sockets)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.QueryCPUsFast(ctx)
}

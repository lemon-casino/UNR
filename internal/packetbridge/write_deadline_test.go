package packetbridge

import (
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type timeoutZeroWriteConn struct {
	net.Conn
	writes int32
}

func (c *timeoutZeroWriteConn) SetWriteDeadline(time.Time) error { return nil }

func (c *timeoutZeroWriteConn) Write([]byte) (int, error) {
	atomic.AddInt32(&c.writes, 1)
	return 0, os.ErrDeadlineExceeded
}

func TestWriteFrameDropsOnZeroByteWriteDeadlineWithoutClosingConn(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	mock := &timeoutZeroWriteConn{Conn: client}
	b := &Bridge{conn: mock}

	frame := make([]byte, 64)
	b.writeFrame(make([]byte, 4+len(frame)), frame)

	if got := b.dropped.Load(); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
	if errors.Is(client.SetDeadline(time.Now().Add(time.Second)), net.ErrClosed) {
		t.Fatal("zero-byte deadline exceeded must drop frame rather than closing stream connection")
	}
}

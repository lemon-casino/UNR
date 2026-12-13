//go:build linux

package packetbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"syscall"
	"unsafe"

	"github.com/lemon-casino/UNR/internal/networkmsg"
	"golang.org/x/sys/unix"
)

// packetIgnoreOutgoing is Linux SOL_PACKET option PACKET_IGNORE_OUTGOING (23, Linux 4.20+),
// suppressing loopback of frames transmitted by this exact AF_PACKET socket.
const packetIgnoreOutgoing = 23

type capture struct {
	mu      sync.Mutex
	fd      int
	ifIndex int
	closeR  int
	closeW  int
	closed  bool
	ifName  string
	hostMAC string
	promisc bool
	rxBuf   []byte
}

func htons16(v uint16) uint16 {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	return *(*uint16)(unsafe.Pointer(&b[0]))
}

// Available checks whether the current Linux process has CAP_NET_RAW permission
// to open an AF_PACKET raw Ethernet socket.
func Available() error {
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(htons16(unix.ETH_P_ALL)))
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			return networkmsg.Error("packet_linux_cap", err)
		}
		return networkmsg.Error("operation_failed", err)
	}
	_ = unix.Close(fd)
	return nil
}

func openLinuxPacketSocket(ifName string, promisc bool) (int, int, error) {
	iface, err := net.InterfaceByName(ifName)
	if err != nil {
		return -1, 0, networkmsg.Error("adapter_missing", err)
	}
	proto := htons16(unix.ETH_P_ALL)
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(proto))
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			return -1, 0, networkmsg.Error("packet_linux_cap", err)
		}
		return -1, 0, networkmsg.Error("operation_failed", err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return -1, 0, err
	}
	_ = unix.SetsockoptInt(fd, unix.SOL_PACKET, packetIgnoreOutgoing, 1)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 4*1024*1024)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, 4*1024*1024)

	ll := &unix.SockaddrLinklayer{
		Protocol: proto,
		Ifindex:  iface.Index,
	}
	if err := unix.Bind(fd, ll); err != nil {
		_ = unix.Close(fd)
		return -1, 0, networkmsg.Error("operation_failed", err)
	}
	if promisc {
		mreq := &unix.PacketMreq{
			Ifindex: int32(iface.Index),
			Type:    unix.PACKET_MR_PROMISC,
		}
		_ = unix.SetsockoptPacketMreq(fd, unix.SOL_PACKET, unix.PACKET_ADD_MEMBERSHIP, mreq)
	}
	return fd, iface.Index, nil
}

func openCapture(guid, hostMAC string, promisc bool) (*capture, error) {
	fd, ifIndex, err := openLinuxPacketSocket(guid, promisc)
	if err != nil {
		return nil, err
	}
	var pipeFDs [2]int
	if err := unix.Pipe2(pipeFDs[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &capture{
		fd:      fd,
		ifIndex: ifIndex,
		closeR:  pipeFDs[0],
		closeW:  pipeFDs[1],
		ifName:  guid,
		hostMAC: hostMAC,
		promisc: promisc,
		rxBuf:   make([]byte, maxHostCaptureSize+64),
	}, nil
}

func (c *capture) wait(ctx context.Context) error {
	c.mu.Lock()
	if c.closed || c.fd < 0 || c.closeR < 0 {
		c.mu.Unlock()
		return net.ErrClosed
	}
	fd := c.fd
	closeR := c.closeR
	c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		c.signalClose()
	})
	defer stop()

	fds := []unix.PollFd{
		{Fd: int32(fd), Events: unix.POLLIN},
		{Fd: int32(closeR), Events: unix.POLLIN},
	}
	_, err := unix.Poll(fds, 1000)
	if err != nil && !errors.Is(err, syscall.EINTR) {
		return err
	}
	if fds[1].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 || ctx.Err() != nil {
		return net.ErrClosed
	}
	return nil
}

func (c *capture) read() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.fd < 0 {
		return nil, net.ErrClosed
	}
	for {
		n, from, err := unix.Recvfrom(c.fd, c.rxBuf, 0)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, nil
			}
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return nil, networkmsg.Error("pcap_disconnected", err)
		}
		if n < 14 || n > maxHostCaptureSize {
			return nil, nil
		}
		if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
			// Skip self-transmitted frames on kernels < 4.20 without PACKET_IGNORE_OUTGOING.
			continue
		}
		frame := make([]byte, n)
		copy(frame, c.rxBuf[:n])
		return frame, nil
	}
}

func (c *capture) write(frame []byte) error {
	return c.writeTo(frame)
}

func (c *capture) writeHost(frame []byte) error {
	return c.writeTo(frame)
}

func (c *capture) writeTo(frame []byte) error {
	if len(frame) < 14 || len(frame) > 65536 {
		return networkmsg.Error("frame_length", nil)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.fd < 0 {
		return net.ErrClosed
	}
	dst := &unix.SockaddrLinklayer{
		Ifindex: c.ifIndex,
		Halen:   6,
	}
	copy(dst.Addr[:6], frame[:6])
	if err := unix.Sendto(c.fd, frame, 0, dst); err != nil {
		return networkmsg.Error("pcap_send", err)
	}
	return nil
}

func (c *capture) signalClose() {
	c.mu.Lock()
	c.closed = true
	if c.closeW >= 0 {
		_, _ = unix.Write(c.closeW, []byte{1})
	}
	c.mu.Unlock()
}

func (c *capture) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.closeW >= 0 {
		_, _ = unix.Write(c.closeW, []byte{1})
		_ = unix.Close(c.closeW)
		c.closeW = -1
	}
	if c.closeR >= 0 {
		_ = unix.Close(c.closeR)
		c.closeR = -1
	}
	if c.fd >= 0 {
		_ = unix.Close(c.fd)
		c.fd = -1
	}
}

func (c *capture) reopen() error {
	fd, ifIndex, err := openLinuxPacketSocket(c.ifName, c.promisc)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = unix.Close(fd)
		return net.ErrClosed
	}
	if c.fd >= 0 {
		_ = unix.Close(c.fd)
	}
	c.fd = fd
	c.ifIndex = ifIndex
	return nil
}

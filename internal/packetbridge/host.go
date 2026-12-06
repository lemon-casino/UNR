package packetbridge

import (
	"bytes"
	"encoding/binary"
	"net"
	"sync"
	"time"
)

// hostLink 只识别所选网卡当前拥有的地址，不把客体流量代理到宿主回环或其他接口。
type hostLink struct {
	mac           net.HardwareAddr
	mtu           int
	mu            sync.Mutex
	addresses     map[string]bool
	refreshAt     time.Time
	readAddresses func() ([]net.Addr, error)
}

func newHostLink(iface *net.Interface) *hostLink {
	return &hostLink{mac: append(net.HardwareAddr(nil), iface.HardwareAddr...), mtu: iface.MTU, readAddresses: iface.Addrs}
}

func (h *hostLink) owns(ip net.IP) bool {
	if h == nil || ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.readAddresses != nil && time.Now().After(h.refreshAt) {
		h.addresses = map[string]bool{}
		h.refreshAt = time.Now().Add(2 * time.Second)
		if addrs, err := h.readAddresses(); err == nil {
			for _, addr := range addrs {
				if ip, _, err := net.ParseCIDR(addr.String()); err == nil {
					h.addresses[ip.String()] = true
				}
			}
		}
		// 查询失败时清空地址集，暂时关闭本地投递，避免继续使用已迁移的旧地址。
	}
	return h.addresses[ip.String()]
}

func validARP(frame []byte) bool {
	return len(frame) >= 42 && binary.BigEndian.Uint16(frame[12:14]) == 0x0806 &&
		binary.BigEndian.Uint16(frame[14:16]) == 1 && binary.BigEndian.Uint16(frame[16:18]) == 0x0800 &&
		frame[18] == 6 && frame[19] == 4 && (frame[21] == 1 || frame[21] == 2) && frame[20] == 0
}

func frameAddresses(frame []byte) (src, dst net.IP) {
	if !validFrameType(frame) {
		return nil, nil
	}
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case 0x0806:
		if validARP(frame) {
			return net.IP(frame[28:32]), net.IP(frame[38:42])
		}
	case 0x0800:
		return net.IP(frame[26:30]), net.IP(frame[30:34])
	case 0x86dd:
		return net.IP(frame[22:38]), net.IP(frame[38:54])
	}
	return nil, nil
}

func (h *hostLink) fromHost(frame []byte) bool {
	if h == nil || len(frame) < 14 || !bytes.Equal(frame[6:12], h.mac) {
		return false
	}
	src, _ := frameAddresses(frame)
	if validARP(frame) && !bytes.Equal(frame[22:28], h.mac) {
		return false
	}
	return h.owns(src)
}

// toHost 返回是否投递到宿主，以及是否已经完成单播本地交付。
// 广播邻居发现仍可到达局域网；本机单播不会再被发到物理出口。
func (h *hostLink) toHost(frame []byte) (deliver, exclusive bool) {
	if h == nil || len(frame) < 14 || (!bytes.Equal(frame[:6], h.mac) && frame[0]&1 == 0) {
		return false, false
	}
	src, dst := frameAddresses(frame)
	if src == nil || src.IsLoopback() || src.IsMulticast() || h.owns(src) {
		return false, false
	}
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case 0x0806:
		if !validARP(frame) || !bytes.Equal(frame[22:28], frame[6:12]) {
			return false, false
		}
		deliver = h.owns(dst)
	case 0x0800:
		deliver = !src.IsUnspecified() && h.owns(dst)
	case 0x86dd:
		deliver = !src.IsUnspecified() && h.owns(dst)
		// NS 使用 solicited-node 组播地址询问宿主，不能只检查 IPv6 目的地址。
		if !deliver && len(frame) >= 78 && frame[20] == 58 && frame[54] == 135 && frame[21] == 255 {
			deliver = h.owns(net.IP(frame[62:78]))
		}
	}
	return deliver, deliver && frame[0]&1 == 0
}

func (t *translator) learnGuest(frame []byte) {
	src, _ := frameAddresses(frame)
	if src != nil && !src.IsLoopback() {
		t.learn(src)
	}
	if len(frame) >= 14 && binary.BigEndian.Uint16(frame[12:14]) == 0x86dd {
		if target := ndpTargetAddress(frame); target != nil {
			t.learn(target)
		}
	}
}

// hostInbound 不使用 WLAN 对外地址转换；本地对端始终保留客体自己的 MAC。
func (t *translator) hostInbound(frame []byte) ([]byte, bool) {
	if !validFrameType(frame) {
		return nil, false
	}
	_, dst := frameAddresses(frame)
	if frame[0]&1 == 0 && !bytes.Equal(frame[:6], t.guest) &&
		!(t.translateMAC && bytes.Equal(frame[:6], t.host) && dst != nil && t.owns(dst)) {
		return nil, false
	}
	f := append([]byte(nil), frame...)
	if frame[0]&1 == 0 {
		copy(f[:6], t.guest)
		if validARP(f) && bytes.Equal(f[32:38], t.host) {
			copy(f[32:38], t.guest)
		}
	}
	return f, true
}

type hostPacket struct {
	bridge *Bridge
	frame  []byte
}

func (h *uplinkHub) forwardHost(b *Bridge, frame []byte) bool {
	deliver, exclusive := h.host.toHost(frame)
	if deliver {
		select {
		case h.hostSend <- hostPacket{b, append([]byte(nil), frame...)}:
		default:
			b.dropped.Add(1)
		}
	}
	return exclusive
}

func (h *uplinkHub) writeHost() {
	defer h.wg.Done()
	for {
		select {
		case <-h.ctx.Done():
			return
		case packet := <-h.hostSend:
			if packet.bridge.ctx != nil && packet.bridge.ctx.Err() != nil {
				continue
			}
			if err := h.capture.writeHost(packet.frame); err != nil {
				packet.bridge.dropped.Add(1)
			} else {
				packet.bridge.sent.Add(1)
			}
		}
	}
}

package packetbridge

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
)

func testHostIPFrame(version, protocol byte, payloadSize int) []byte {
	header, transport := 20, 8
	if version == 6 {
		header = 40
	}
	if protocol == 6 {
		transport = 32
	}
	f := make([]byte, 14+header+transport+payloadSize)
	copy(f[:6], []byte{0x52, 0x54, 0, 0x11, 0x22, 0x33})
	copy(f[6:12], []byte{2, 0, 0, 0, 0, 0xf0})
	ip := f[14:]
	if version == 4 {
		binary.BigEndian.PutUint16(f[12:14], 0x0800)
		ip[0], ip[8], ip[9] = 0x45, 64, protocol
		binary.BigEndian.PutUint16(ip[2:4], uint16(len(ip)))
		copy(ip[12:16], net.ParseIP("192.0.2.10").To4())
		copy(ip[16:20], net.ParseIP("192.0.2.20").To4())
	} else {
		binary.BigEndian.PutUint16(f[12:14], 0x86dd)
		ip[0], ip[6], ip[7] = 0x60, protocol, 64
		binary.BigEndian.PutUint16(ip[4:6], uint16(len(ip)-40))
		copy(ip[8:24], net.ParseIP("2001:db8::10").To16())
		copy(ip[24:40], net.ParseIP("2001:db8::20").To16())
	}
	tcp := ip[header:]
	binary.BigEndian.PutUint16(tcp[:2], 12345)
	binary.BigEndian.PutUint16(tcp[2:4], 23456)
	if protocol == 6 {
		binary.BigEndian.PutUint32(tcp[4:8], 1000)
		tcp[12], tcp[13] = 0x80, 0x99
		copy(tcp[20:32], []byte{1, 1, 8, 10, 0, 0, 0, 1, 0, 0, 0, 2})
	} else {
		binary.BigEndian.PutUint16(tcp[4:6], uint16(len(tcp)))
	}
	for i := range payloadSize {
		tcp[transport+i] = byte(i * 37)
	}
	return f
}

func assertTransportChecksum(t *testing.T, ip []byte, version, protocol byte, header int) {
	t.Helper()
	data := ip[header:]
	var pseudo []byte
	if version == 4 {
		if frameSum(ip[:header]) != 0 || int(binary.BigEndian.Uint16(ip[2:4])) != len(ip) {
			t.Fatal("IPv4 头长度或校验和错误")
		}
		pseudo = append(pseudo, ip[12:20]...)
		pseudo = append(pseudo, 0, protocol, byte(len(data)>>8), byte(len(data)))
	} else {
		if int(binary.BigEndian.Uint16(ip[4:6])) != len(ip)-40 {
			t.Fatal("IPv6 负载长度错误")
		}
		pseudo = append(pseudo, ip[8:40]...)
		pseudo = append(pseudo, 0, 0, byte(len(data)>>8), byte(len(data)), 0, 0, 0, protocol)
	}
	if frameSum(append(pseudo, data...)) != 0 {
		t.Fatal("传输层校验和错误")
	}
}

func TestHostOffloadRepairsChecksumsWithoutChangingOriginal(t *testing.T) {
	for _, version := range []byte{4, 6} {
		for _, protocol := range []byte{6, 17} {
			frame := testHostIPFrame(version, protocol, 100)
			original := append([]byte(nil), frame...)
			packets := normalizeHostFrames(frame, 1500)
			if len(packets) != 1 || !bytes.Equal(frame, original) {
				t.Fatal("正常报文数量或输入所有权错误")
			}
			header := 20
			if version == 6 {
				header = 40
			}
			assertTransportChecksum(t, packets[0][14:], version, protocol, header)
		}
	}
}

func TestHostOffloadTCPSegmentsPreservePayloadSequenceAndFlags(t *testing.T) {
	for _, version := range []byte{4, 6} {
		for _, zeroLength := range []bool{false, true} {
			frame := testHostIPFrame(version, 6, 16000)
			header := 20
			if version == 6 {
				header = 40
			}
			if zeroLength {
				if version == 4 {
					frame[16], frame[17] = 0, 0
				} else {
					frame[18], frame[19] = 0, 0
				}
			}
			packets := normalizeHostFrames(frame, 1500)
			if len(packets) < 2 {
				t.Fatal("TCP 卸载大包没有分段")
			}
			var reassembled []byte
			for i, packet := range packets {
				if len(packet)-14 > 1500 {
					t.Fatal("分段超过 MTU")
				}
				ip, tcp := packet[14:], packet[14+header:]
				if binary.BigEndian.Uint32(tcp[4:8]) != 1000+uint32(len(reassembled)) {
					t.Fatal("TCP 分段序列号错误")
				}
				if i != len(packets)-1 && tcp[13]&9 != 0 || i != 0 && tcp[13]&0x80 != 0 {
					t.Fatal("FIN/PSH/CWR 分段标记错误")
				}
				if i == len(packets)-1 && tcp[13]&9 != 9 {
					t.Fatal("最后一段丢失 FIN/PSH")
				}
				assertTransportChecksum(t, ip, version, 6, header)
				reassembled = append(reassembled, tcp[32:]...)
			}
			if !bytes.Equal(reassembled, frame[14+header+32:]) {
				t.Fatal("TCP 分段后的数据不完整")
			}
		}
	}
}

func TestHostOffloadLargeUDPFragmentsReassemble(t *testing.T) {
	for _, version := range []byte{4, 6} {
		frame := testHostIPFrame(version, 17, 9000)
		packets := normalizeHostFrames(frame, 1500)
		if len(packets) < 2 {
			t.Fatal("大 UDP 报文没有生成 IP 分片")
		}
		var payload []byte
		var id uint32
		for i, packet := range packets {
			if len(packet)-14 > 1500 {
				t.Fatal("IP 分片超过 MTU")
			}
			ip := packet[14:]
			offset, more, header := 0, false, 20
			if version == 4 {
				bits := binary.BigEndian.Uint16(ip[6:8])
				offset, more = int(bits&0x1fff)*8, bits&0x2000 != 0
				if frameSum(ip[:20]) != 0 {
					t.Fatal("IPv4 分片头校验和错误")
				}
			} else {
				header = 48
				bits := binary.BigEndian.Uint16(ip[42:44])
				offset, more = int(bits&0xfff8), bits&1 != 0
				if ip[6] != 44 || ip[40] != 17 {
					t.Fatal("IPv6 分片头协议错误")
				}
				if i == 0 {
					id = binary.BigEndian.Uint32(ip[44:48])
				} else if binary.BigEndian.Uint32(ip[44:48]) != id {
					t.Fatal("IPv6 分片标识不一致")
				}
			}
			if offset != len(payload) || more != (i != len(packets)-1) {
				t.Fatal("IP 分片偏移或结束标记错误")
			}
			payload = append(payload, ip[header:]...)
		}
		header := 20
		if version == 6 {
			header = 40
		}
		ip := append([]byte(nil), frame[14:14+header]...)
		ip = append(ip, payload...)
		if version == 4 {
			ip[10], ip[11] = 0, 0
			binary.BigEndian.PutUint16(ip[10:12], frameSum(ip[:20]))
		}
		assertTransportChecksum(t, ip, version, 17, header)
		if !bytes.Equal(payload[8:], frame[14+header+8:]) {
			t.Fatal("UDP 分片重组后数据不一致")
		}
	}
}

func TestHostOffloadRejectsMalformedLengthsAndRespectsDF(t *testing.T) {
	frame := testHostIPFrame(4, 17, 9000)
	binary.BigEndian.PutUint16(frame[20:22], 0x4000)
	if normalizeHostFrames(frame, 1500) != nil {
		t.Fatal("忽略 DF 强制拆分了 UDP")
	}
	for _, version := range []byte{4, 6} {
		frame := testHostIPFrame(version, 6, 100)
		if version == 4 {
			binary.BigEndian.PutUint16(frame[16:18], 65535)
		} else {
			binary.BigEndian.PutUint16(frame[18:20], 65535)
		}
		if normalizeHostFrames(frame, 1500) != nil {
			t.Fatal("接受了长度超过捕获数据的报文")
		}
		for n := 0; n < len(frame); n++ {
			_ = normalizeHostFrames(frame[:n], 1500)
		}
	}
}

func TestHostOffloadMaximumPacketsIncludeLinkHeaders(t *testing.T) {
	for _, version := range []byte{4, 6} {
		frame := testHostIPFrame(version, 6, 65480)
		if len(frame) <= 65536 || len(frame) > maxHostCaptureSize {
			t.Fatal("测试报文没有覆盖含链路头的 64 KiB 边界")
		}
		packets := normalizeHostFrames(frame, 1500)
		header := 20
		if version == 6 {
			header = 40
		}
		var payload []byte
		for _, packet := range packets {
			if len(packet)-14 > 1500 {
				t.Fatal("最大卸载包的分段超过 MTU")
			}
			assertTransportChecksum(t, packet[14:], version, 6, header)
			payload = append(payload, packet[14+header+32:]...)
		}
		if !bytes.Equal(payload, frame[14+header+32:]) {
			t.Fatal("最大卸载包的尾部被截断")
		}
	}
}

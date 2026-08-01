package main

import (
	"encoding/binary"
	"fmt"
)

func loadProtocolSizes(string) (map[byte]int, error) {
	// Version-79 fixed layouts, mapped from kprotocolsizeinit.h semantics and
	// verified against the current GS packet-size capture. Protocols omitted
	// here use the legacy variable framing: ProtocolType + WORD wLength.
	return map[byte]int{
		66: 23, 67: 1, 68: 50, 70: 11, 73: 34, 74: 43, 75: 7,
		79: 17, 81: 9, 84: 13, 88: 5, 98: 97, 99: 5, 101: 5,
		123: 17, 124: 3, 129: 2, 130: 5, 140: 6, 146: 5, 151: 5,
		161: 5, 163: 9, 165: 1, 166: 1, 170: 20, 178: 641, 186: 8,
		201: 16, 202: 5, 203: 7, 205: 1, 217: 21, 220: 12, 231: 6,
	}, nil
}

type gsEvents struct {
	playerID uint32
	syncEnd  bool
	loginEnd bool
	lockCode []uint32
	ping     []uint32
	gameCode []byte
	parsed   int
	lastID   byte
	lastSize int
}

type gsProtocolStream struct {
	buffer []byte
}

func gsDynamicPacketSize(_ byte, header []byte) int {
	return 1 + int(binary.LittleEndian.Uint16(header[1:3]))
}

func (s *gsProtocolStream) pending() (protocol byte, size int, buffered int) {
	if len(s.buffer) == 0 {
		return 0, 0, 0
	}
	protocol = s.buffer[0]
	buffered = len(s.buffer)
	if len(s.buffer) >= 3 {
		// Length-bearing GS protocols store the bytes following ProtocolType in
		// wLength, so the complete packet is ProtocolType plus wLength bytes.
		size = gsDynamicPacketSize(protocol, s.buffer)
	}
	return protocol, size, buffered
}

func (s *gsProtocolStream) feed(payload []byte, fixed map[byte]int) (events gsEvents, err error) {
	s.buffer = append(s.buffer, payload...)
	for len(s.buffer) > 0 {
		protocol := s.buffer[0]
		size, ok := fixed[protocol]
		if !ok {
			if len(s.buffer) < 3 {
				break
			}
			size = gsDynamicPacketSize(protocol, s.buffer)
		}
		if size < 1 || size > 1<<20 {
			return events, fmt.Errorf("GS_PROTOCOL_SIZE_INVALID_id_%d_size_%d", protocol, size)
		}
		if len(s.buffer) < size {
			break
		}
		packet := s.buffer[:size]
		events.parsed++
		events.lastID = protocol
		events.lastSize = size
		if protocol == 68 && size >= 5 {
			events.playerID = binary.LittleEndian.Uint32(packet[1:5])
		}
		if protocol == 67 {
			events.syncEnd = true
		}
		if protocol == 165 {
			events.loginEnd = true
		}
		if protocol == 88 && size >= 5 {
			events.lockCode = append(events.lockCode, binary.LittleEndian.Uint32(packet[1:5]))
		}
		if protocol == 130 && size >= 5 {
			events.ping = append(events.ping, binary.LittleEndian.Uint32(packet[1:5]))
		}
		if protocol == 219 && size >= 4 {
			events.gameCode = append(events.gameCode, packet[3])
		}
		s.buffer = s.buffer[size:]
	}
	return events, nil
}

func inspectGSProtocols(payload []byte, fixed map[byte]int) (events gsEvents, err error) {
	for offset := 0; offset < len(payload); {
		protocol := payload[offset]
		size, ok := fixed[protocol]
		if !ok {
			if offset+3 > len(payload) {
				return events, fmt.Errorf("GS_PROTOCOL_HEADER_TRUNCATED_%d", protocol)
			}
			size = gsDynamicPacketSize(protocol, payload[offset:])
		}
		if size < 1 || offset+size > len(payload) {
			return events, fmt.Errorf("GS_PROTOCOL_SIZE_INVALID_offset_%d_id_%d_size_%d", offset, protocol, size)
		}
		if protocol == 68 && size >= 5 {
			events.playerID = binary.LittleEndian.Uint32(payload[offset+1 : offset+5])
		}
		if protocol == 67 {
			events.syncEnd = true
		}
		if protocol == 165 {
			events.loginEnd = true
		}
		if protocol == 88 && size >= 5 {
			events.lockCode = append(events.lockCode, binary.LittleEndian.Uint32(payload[offset+1:offset+5]))
		}
		if protocol == 130 && size >= 5 {
			events.ping = append(events.ping, binary.LittleEndian.Uint32(payload[offset+1:offset+5]))
		}
		if protocol == 219 && size >= 4 {
			events.gameCode = append(events.gameCode, payload[offset+3])
		}
		offset += size
	}
	return events, nil
}

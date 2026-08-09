package gsprotocol

import (
	"encoding/binary"
	"fmt"
)

const maxPacketSize = 1 << 20

// Avoid retaining a rare huge frame in every long-lived bot session.
const maxRetainedStreamBuffer = 32 * 1024

// Packet is one complete GameServer packet, including the protocol byte.
type Packet struct {
	Protocol uint8
	Payload  []byte
}

// Body returns the packet bytes after the protocol byte.
func (p Packet) Body() []byte {
	if len(p.Payload) < 1 {
		return nil
	}
	return p.Payload[1:]
}

// Stream joins encrypted frames into complete packets. A frame can contain
// multiple packets and a packet can span frames, so the stream owns a buffer.
type Stream struct {
	table    *Table
	buffer   []byte
	consumed int
	unknown  map[uint8]int
	desyncs  int
}

func NewStream(table *Table) *Stream {
	return &Stream{table: table, unknown: make(map[uint8]int)}
}

// UnknownProtocol describes an unknown or malformed packet prefix.
type UnknownProtocol struct {
	Protocol uint8
	Head     []byte
	Count    int
}

// Feed parses a frame and returns fresh result slices for callers that may
// retain them. Long-lived sessions should use FeedInto to reuse result storage.
func (s *Stream) Feed(payload []byte) ([]Packet, []UnknownProtocol) {
	packets, unknowns := s.feed(payload, make([]Packet, 0, 8), nil)
	for index := range packets {
		packets[index].Payload = append([]byte(nil), packets[index].Payload...)
	}
	return packets, unknowns
}

// FeedInto reuses caller-owned result slices and returns packet views backed by
// Stream's receive buffer. The caller must finish consuming packets before the
// next call; this removes one allocation and copy per S2C packet in sessions.
func (s *Stream) FeedInto(payload []byte, packets []Packet, unknowns []UnknownProtocol) ([]Packet, []UnknownProtocol) {
	clear(packets)
	clear(unknowns)
	return s.feed(payload, packets[:0], unknowns[:0])
}

func (s *Stream) feed(payload []byte, packets []Packet, unknowns []UnknownProtocol) ([]Packet, []UnknownProtocol) {
	s.prepareBuffer()
	s.buffer = append(s.buffer, payload...)
	consumed := 0
	for consumed < len(s.buffer) {
		remaining := s.buffer[consumed:]
		protocol := remaining[0]
		size, known := s.table.Size(protocol)
		if !known {
			s.unknown[protocol]++
			head := append([]byte(nil), remaining[:minInt(8, len(remaining))]...)
			unknowns = append(unknowns, UnknownProtocol{
				Protocol: protocol,
				Head:     head,
				Count:    s.unknown[protocol],
			})
			s.desyncs++
			consumed = len(s.buffer)
			break
		}
		if size == DynamicSize {
			if len(remaining) < 3 {
				break
			}
			size = 1 + int(binary.LittleEndian.Uint16(remaining[1:3]))
		}
		if size < 1 || size > maxPacketSize {
			unknowns = append(unknowns, UnknownProtocol{
				Protocol: protocol,
				Head:     append([]byte(nil), remaining[:minInt(8, len(remaining))]...),
				Count:    s.unknown[protocol],
			})
			s.desyncs++
			consumed = len(s.buffer)
			break
		}
		if len(remaining) < size {
			break
		}
		packets = append(packets, Packet{Protocol: protocol, Payload: remaining[:size]})
		consumed += size
	}
	s.consumed = consumed
	return packets, unknowns
}

// prepareBuffer compacts bytes consumed by the previous Feed call. Deferring
// compaction until here keeps the previously returned packet views valid for
// the whole dispatch pass, including when a packet is followed by a fragment.
func (s *Stream) prepareBuffer() {
	if s.consumed <= 0 {
		return
	}
	remaining := len(s.buffer) - s.consumed
	if remaining > 0 {
		copy(s.buffer, s.buffer[s.consumed:])
		s.buffer = s.buffer[:remaining]
	} else if cap(s.buffer) > maxRetainedStreamBuffer {
		s.buffer = nil
	} else {
		s.buffer = s.buffer[:0]
	}
	s.consumed = 0
}

func (s *Stream) Desyncs() int {
	return s.desyncs
}

func (s *Stream) UnknownSummary() string {
	if len(s.unknown) == 0 {
		return "none"
	}
	summary := ""
	for id, count := range s.unknown {
		if summary != "" {
			summary += ","
		}
		summary += fmt.Sprintf("%d=%d", id, count)
	}
	return summary
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

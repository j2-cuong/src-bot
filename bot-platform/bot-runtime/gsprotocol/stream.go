package gsprotocol

import (
	"encoding/binary"
	"fmt"
)

// maxPacketSize chặn kích thước packet phi lý do đọc nhầm wLength.
const maxPacketSize = 1 << 20

// Packet là một gói GameServer đã tách trọn vẹn khỏi luồng byte.
type Packet struct {
	Protocol uint8
	Payload  []byte // gồm cả byte protocol ở vị trí 0
}

// Body trả về phần dữ liệu sau header, bỏ byte protocol.
func (p Packet) Body() []byte {
	if len(p.Payload) < 1 {
		return nil
	}
	return p.Payload[1:]
}

// Stream ghép các frame bảo mật thành packet hoàn chỉnh.
//
// Ranh giới frame KHÔNG trùng ranh giới packet: một frame có thể chứa nhiều
// packet, và một packet có thể bị cắt qua nhiều frame. Vì vậy phải có buffer.
type Stream struct {
	table  *Table
	buffer []byte

	// unknown đếm số lần gặp protocol lạ theo id, để log gọn thay vì spam.
	unknown map[uint8]int
	// desyncs đếm số lần buộc phải bỏ buffer vì không đóng khung được.
	desyncs int
}

// NewStream tạo bộ ghép packet dùng bảng kích thước đã cho.
func NewStream(table *Table) *Stream {
	return &Stream{table: table, unknown: make(map[uint8]int)}
}

// UnknownProtocol mô tả một protocol không có trong bảng, kèm ít byte đầu để
// đối chiếu với server thật hoặc tra Ghidra sau này.
type UnknownProtocol struct {
	Protocol uint8
	Head     []byte
	Count    int
}

// Feed nạp payload của một frame đã giải mã và trả về mọi packet hoàn chỉnh đọc được.
//
// Khi gặp protocol không có trong bảng, hàm KHÔNG giữ nguyên buffer (giữ nguyên
// sẽ khiến parser lặp lỗi vĩnh viễn và bot thành "điếc"). Nó bỏ phần buffer còn
// lại, báo lại protocol lạ để ghi log, rồi tiếp tục với frame sau.
func (s *Stream) Feed(payload []byte) ([]Packet, []UnknownProtocol) {
	s.buffer = append(s.buffer, payload...)
	packets := make([]Packet, 0, 8)
	var unknowns []UnknownProtocol

	for len(s.buffer) > 0 {
		protocol := s.buffer[0]
		size, known := s.table.Size(protocol)
		if !known {
			s.unknown[protocol]++
			head := make([]byte, 0, 8)
			head = append(head, s.buffer[:minInt(8, len(s.buffer))]...)
			unknowns = append(unknowns, UnknownProtocol{
				Protocol: protocol,
				Head:     head,
				Count:    s.unknown[protocol],
			})
			s.dropBuffer()
			break
		}
		if size == DynamicSize {
			if len(s.buffer) < 3 {
				break // chưa đủ byte để đọc wLength
			}
			size = 1 + int(binary.LittleEndian.Uint16(s.buffer[1:3]))
		}
		if size < 1 || size > maxPacketSize {
			s.desyncs++
			unknowns = append(unknowns, UnknownProtocol{
				Protocol: protocol,
				Head:     append([]byte(nil), s.buffer[:minInt(8, len(s.buffer))]...),
				Count:    s.unknown[protocol],
			})
			s.dropBuffer()
			break
		}
		if len(s.buffer) < size {
			break // packet bị cắt qua frame, chờ frame sau
		}
		packet := make([]byte, size)
		copy(packet, s.buffer[:size])
		packets = append(packets, Packet{Protocol: protocol, Payload: packet})
		s.buffer = s.buffer[size:]
	}
	return packets, unknowns
}

// dropBuffer vứt toàn bộ buffer đang giữ sau khi mất đồng bộ, để lần Feed sau
// bắt đầu lại từ đầu frame mới thay vì lặp lại đúng lỗi cũ.
func (s *Stream) dropBuffer() {
	s.buffer = s.buffer[:0]
	s.desyncs++
}

// Desyncs trả về số lần luồng đã phải vứt buffer, dùng để theo dõi sức khoẻ parser.
func (s *Stream) Desyncs() int {
	return s.desyncs
}

// UnknownSummary tóm tắt các protocol lạ đã gặp, dạng "id=số_lần" để in ra log
// định kỳ. Đây chính là danh sách cần đối chiếu Ghidra khi nghi ngờ bảng sai.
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

// minInt trả về số nhỏ hơn trong hai số nguyên.
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

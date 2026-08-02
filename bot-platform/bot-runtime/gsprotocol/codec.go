package gsprotocol

import (
	"encoding/binary"
	"strings"
)

// Bộ helper đọc/ghi số nguyên little-endian và chuỗi cố định. Mọi package
// protocol khác dùng lại các hàm này thay vì tự cắt slice, để chỗ nào cũng có
// cùng cách xử lý packet ngắn (trả giá trị 0 thay vì panic).

// U8 đọc một byte tại offset; trả 0 nếu vượt quá dữ liệu.
func U8(data []byte, offset int) uint8 {
	if offset < 0 || offset >= len(data) {
		return 0
	}
	return data[offset]
}

// U16 đọc uint16 little-endian tại offset; trả 0 nếu không đủ byte.
func U16(data []byte, offset int) uint16 {
	if offset < 0 || offset+2 > len(data) {
		return 0
	}
	return binary.LittleEndian.Uint16(data[offset : offset+2])
}

// U32 đọc uint32 little-endian tại offset; trả 0 nếu không đủ byte.
func U32(data []byte, offset int) uint32 {
	if offset < 0 || offset+4 > len(data) {
		return 0
	}
	return binary.LittleEndian.Uint32(data[offset : offset+4])
}

// I32 đọc int32 little-endian tại offset; trả 0 nếu không đủ byte.
func I32(data []byte, offset int) int32 {
	return int32(U32(data, offset))
}

// I16 đọc int16 little-endian tại offset. Dùng cho các trường delta như wDx/wDy
// vốn được server ép từ SHORT sang WORD nên phải đọc lại có dấu.
func I16(data []byte, offset int) int16 {
	return int16(U16(data, offset))
}

// PutU16 ghi uint16 little-endian vào offset nếu còn đủ chỗ.
func PutU16(data []byte, offset int, value uint16) {
	if offset < 0 || offset+2 > len(data) {
		return
	}
	binary.LittleEndian.PutUint16(data[offset:offset+2], value)
}

// PutU32 ghi uint32 little-endian vào offset nếu còn đủ chỗ.
func PutU32(data []byte, offset int, value uint32) {
	if offset < 0 || offset+4 > len(data) {
		return
	}
	binary.LittleEndian.PutUint32(data[offset:offset+4], value)
}

// PutI32 ghi int32 little-endian vào offset nếu còn đủ chỗ.
func PutI32(data []byte, offset int, value int32) {
	PutU32(data, offset, uint32(value))
}

// CString đọc chuỗi C độ dài cố định (kết thúc bằng NUL) tại offset.
// Server gửi tên nhân vật dạng mảng byte cố định 32, phần dư là rác.
func CString(data []byte, offset, size int) string {
	if offset < 0 || offset >= len(data) {
		return ""
	}
	end := offset + size
	if end > len(data) {
		end = len(data)
	}
	chunk := data[offset:end]
	if stop := indexZero(chunk); stop >= 0 {
		chunk = chunk[:stop]
	}
	return strings.TrimSpace(string(chunk))
}

// PutCString ghi chuỗi vào vùng cố định size byte, cắt bớt nếu dài và chèn NUL.
func PutCString(data []byte, offset, size int, value string) {
	if offset < 0 || offset+size > len(data) {
		return
	}
	for index := range data[offset : offset+size] {
		data[offset+index] = 0
	}
	limit := size - 1
	if len(value) < limit {
		limit = len(value)
	}
	copy(data[offset:offset+limit], value[:limit])
}

// indexZero tìm vị trí byte NUL đầu tiên; trả -1 nếu không có.
func indexZero(data []byte) int {
	for index, value := range data {
		if value == 0 {
			return index
		}
	}
	return -1
}

// Bits lấy ra một dải bit từ một giá trị 32 bit đã đọc, dùng cho các trường
// bitfield như MapX:28 / MapY:26 trong protocol đồng bộ NPC.
func Bits(value uint32, shift, width uint) uint32 {
	if width >= 32 {
		return value >> shift
	}
	return (value >> shift) & ((1 << width) - 1)
}

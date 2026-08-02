// Package gsprotocol đóng khung và nhận diện luồng packet của GameServer.
//
// Bảng kích thước được sinh tự động từ header game gốc bằng tools/protocolgen
// (chạy lúc build trên máy dev, không đưa file header nào lên server). Vì source
// gốc là bản CŨ, một số kích thước đã lệch so với server đang chạy — những giá
// trị đã kiểm chứng trên server thật nằm trong verifiedSizes và luôn thắng.
package gsprotocol

import "sort"

// DynamicSize đánh dấu protocol có độ dài biến thiên: packet mang uint16 wLength
// tại byte 1, tổng kích thước = 1 + wLength.
const DynamicSize = -1

// verifiedSizes là các kích thước đã QUAN SÁT ĐƯỢC trên server đang chạy và
// khác với giá trị suy ra từ old_src. Chúng ghi đè bảng sinh tự động.
//
// Nguồn: bảng protocol viết tay của loginprobe trước đây, dựng từ capture thật
// và đã chạy được qua toàn bộ luồng đăng nhập. Khi thêm dòng mới ở đây, ghi rõ
// vì sao và bằng chứng lấy từ đâu.
var verifiedSizes = map[uint8]int{
	// old_src tính 7 (tagNotifyPlayerExchange: GUID + UINT + WORD).
	// Server thật gửi 23 byte.
	66: 23,
	// old_src tính 9 (CURPLAYER_NORMAL_SYNC). Server thật gửi 11 byte,
	// nhiều khả năng bản mới thêm một trường 2 byte (m_shAngry đã bị comment
	// trong source cũ).
	70: 11,
	// old_src tính 16 (PLAYER_FEATURE_SYNC). Server thật gửi 20 byte.
	170: 20,
}

// Table tra cứu kích thước và tên của protocol server-to-client.
type Table struct {
	sizes map[uint8]int
	names map[uint8]string
}

// NewTable dựng bảng tra cứu từ dữ liệu sinh tự động, rồi áp các giá trị đã
// kiểm chứng trên server thật đè lên.
func NewTable() *Table {
	sizes := make(map[uint8]int, len(generatedSizes))
	for id, size := range generatedSizes {
		sizes[id] = size
	}
	for id, size := range verifiedSizes {
		sizes[id] = size
	}
	names := make(map[uint8]string, len(generatedNames))
	for id, name := range generatedNames {
		names[id] = name
	}
	return &Table{sizes: sizes, names: names}
}

// Size trả về kích thước packet của một protocol. Kết quả thứ hai là false khi
// protocol không có trong bảng, tức là ta chưa biết cách đóng khung nó.
func (t *Table) Size(protocol uint8) (int, bool) {
	size, ok := t.sizes[protocol]
	return size, ok
}

// Name trả về tên protocol để ghi log; protocol lạ trả về chuỗi rỗng.
func (t *Table) Name(protocol uint8) string {
	return t.names[protocol]
}

// Len trả về tổng số protocol bảng đang biết, dùng để log lúc khởi động.
func (t *Table) Len() int {
	return len(t.sizes)
}

// Counts đếm số protocol kích thước cố định và số protocol biến độ dài.
func (t *Table) Counts() (fixed, dynamic int) {
	for _, size := range t.sizes {
		if size == DynamicSize {
			dynamic++
			continue
		}
		fixed++
	}
	return fixed, dynamic
}

// VerifiedIDs liệt kê các protocol đang dùng giá trị ghi đè, sắp xếp tăng dần.
// Dùng để in ra lúc khởi động cho biết bảng đã bị chỉnh ở đâu.
func (t *Table) VerifiedIDs() []int {
	ids := make([]int, 0, len(verifiedSizes))
	for id := range verifiedSizes {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	return ids
}

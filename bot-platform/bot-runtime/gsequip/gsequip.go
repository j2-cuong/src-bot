// Package gsequip trả lời hai câu hỏi về một món trang bị: nhân vật này có mặc
// được không, và trong số mặc được thì món nào tốt hơn.
//
// Dữ liệu lấy từ chính setting của GameServer (tools/equipgen sinh ra
// table_generated.go). Không có bảng này thì bot chỉ còn cách gửi lệnh mặc rồi
// xem server có nhận không — mà server từ chối trong im lặng về mặt lý do
// (s2c_switchitem chỉ có bSuccess), nên mỗi lần lên cấp lại phải rà lại toàn bộ
// túi bằng gói tin thật.
//
// Xếp hạng "tốt hơn" cố tình đơn giản và đứng vững được: trang bị thường lấy
// YÊU CẦU CẤP làm thước đo chính. Riêng ngựa dùng ItemValue vì nhiều ngựa cùng
// cấp template nhưng tài phú khác nhau rất lớn. Package KHÔNG cố đọc toàn bộ chỉ
// số BasicProp/MagicProp vì chúng còn phụ thuộc cường hoá, ngọc và bộ.
package gsequip

import (
	"encoding/base64"
	"encoding/binary"
	"sort"
)

// recordSize phải khớp với tools/equipgen.
const recordSize = 19

// sexAny đánh dấu món đồ không kén giới tính.
const sexAny = 0xFF

// Requirement là điều kiện server đòi hỏi để mặc một món.
//
// Giá trị 0 ở Faction/Series/Route nghĩa là không đòi hỏi. Sex dùng SexAny.
type Requirement struct {
	Level          byte
	Sex            byte
	Faction        byte
	Series         byte
	Route          byte
	WeaponCategory byte
	BaseSeries     byte
	ItemValue      uint32
}

// SexAny là giá trị Sex khi món đồ không kén giới tính.
const SexAny = sexAny

// Character là những gì cần biết về nhân vật để đối chiếu điều kiện mặc.
type Character struct {
	Level          byte
	Sex            byte
	Faction        byte
	Series         byte
	Route          byte
	WeaponCategory byte
}

// Allows cho biết nhân vật có thoả điều kiện của món đồ không.
//
// Trường nào của nhân vật còn bằng 0 (chưa nhận được gói tương ứng) thì KHÔNG
// đem ra loại: thà thử một lệnh mặc rồi bị từ chối, còn hơn bỏ qua vĩnh viễn
// một món mặc được chỉ vì bot chưa đọc xong trạng thái nhân vật.
func (r Requirement) Allows(character Character) bool {
	if r.Level > 0 && character.Level > 0 && character.Level < r.Level {
		return false
	}
	if r.Sex != sexAny && r.Sex != character.Sex {
		return false
	}
	if r.Faction != 0 && character.Faction != 0 && r.Faction != character.Faction {
		return false
	}
	if r.Series != 0 && character.Series != 0 && r.Series != character.Series {
		return false
	}
	if r.Route != 0 && character.Route != 0 && r.Route != character.Route {
		return false
	}
	if r.WeaponCategory != 0 && character.WeaponCategory != 0 &&
		r.WeaponCategory != character.WeaponCategory {
		return false
	}
	return true
}

// table là bảng đã giải mã, sắp xếp theo khoá để tìm nhị phân.
var table []entry

type entry struct {
	key         uint64
	requirement Requirement
}

func init() {
	table = decodeTable(encodedTable)
}

// decodeTable giải mã bảng đã đóng gói. Bố cục một bản ghi 19 byte:
//
//	[0..7]  khoá big-endian: genre<<48 | detail<<32 | particular<<16 | level
//	[8]     cấp yêu cầu
//	[9]     giới tính (0xFF = không kén)
//	[10]    môn phái, 0 = không đòi
//	[11]    ngũ hành, 0 = không đòi
//	[12]    hệ phái, 0 = không đòi
//	[13]    loại vũ khí, 0 = không phải vũ khí/không biết
//	[14]    ngũ hành gốc của template, 0 = không có/không biết
//	[15..18] ItemValue big-endian, dùng làm tài phú cơ bản của template
func decodeTable(encoded string) []entry {
	blob, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(blob) != EncodedCount*recordSize {
		return nil
	}
	result := make([]entry, 0, len(blob)/recordSize)
	for offset := 0; offset+recordSize <= len(blob); offset += recordSize {
		result = append(result, entry{
			key: binary.BigEndian.Uint64(blob[offset : offset+8]),
			requirement: Requirement{
				Level:          blob[offset+8],
				Sex:            blob[offset+9],
				Faction:        blob[offset+10],
				Series:         blob[offset+11],
				Route:          blob[offset+12],
				WeaponCategory: blob[offset+13],
				BaseSeries:     blob[offset+14],
				ItemValue:      binary.BigEndian.Uint32(blob[offset+15 : offset+19]),
			},
		})
	}
	return result
}

// packKey ghép bốn trường phân loại thành khoá tra cứu.
func packKey(genre uint8, detail, particular uint16, level uint8) uint64 {
	return uint64(genre)<<48 | uint64(detail)<<32 | uint64(particular)<<16 | uint64(level)
}

// Lookup tra điều kiện mặc của một món theo bốn trường phân loại.
//
// Kết quả thứ hai là false khi món không có trong setting — thường là đồ của
// bản cập nhật mới hơn lần sinh bảng gần nhất. Nơi gọi nên coi đó là "chưa
// biết" chứ không phải "không mặc được".
func Lookup(genre uint8, detail, particular uint16, level uint8) (Requirement, bool) {
	key := packKey(genre, detail, particular, level)
	index := sort.Search(len(table), func(i int) bool { return table[i].key >= key })
	if index >= len(table) || table[index].key != key {
		return Requirement{Sex: sexAny}, false
	}
	return table[index].requirement, true
}

// Count trả về số món trong bảng, dùng để ghi log lúc khởi động.
func Count() int { return len(table) }

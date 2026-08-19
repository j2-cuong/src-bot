// Package gsfaction giữ bảng 12 môn phái × 2 hệ phái của server đang chạy.
//
// Bảng này là thứ duy nhất bot cần để nhập môn và nhận đồ hỗ trợ, vì cả ba
// nguồn thông tin đều nằm ở đây:
//
//   - Tên trong hộp thoại NHẬP MÔN (lấy từ setting/faction/faction.xml).
//   - Tên trong hộp thoại NHẬN ĐỒ (script tự viết, KHÁC tên trên).
//   - Id skill đầu tiên của mỗi hệ, dùng để chốt hệ phái.
//
// Nguồn và cách kiểm lại: docs/phase2/data/mon-phai-he-phai.csv (sinh tự động
// từ GameServer). Giữ bảng này đồng bộ với cấu hình môn phái của server.
package gsfaction

import (
	"fmt"
	"strconv"
	"strings"
)

// Giới hạn giới tính của môn phái, khớp thuộc tính sexlimit trong faction.xml.
const (
	SexMale   byte = 0
	SexFemale byte = 1

	// SexAny đánh dấu môn phái không giới hạn giới tính (sexlimit = -1).
	SexAny int8 = -1
)

// Route là một hệ phái (nhánh võ công) của môn phái.
type Route struct {
	// ID là nRouteId thật, gửi trong c2s_fightskill_extend.
	ID byte
	// Name là tên trong faction.xml, chỉ dùng để log.
	Name string
	// MenuName là chuỗi hiển thị trong hộp thoại "Trang Bị 7x" của Túi Tân Thủ.
	// KHÁC Name, và thứ tự trong menu cũng không theo ID.
	MenuName string
	// FirstSkillID là skill đầu tiên của hệ. Cộng một điểm vào nó là chốt hệ
	// phái. Cả 24 hệ đều có ReqLevel = 10, MaxLevel = 20.
	FirstSkillID int32
	// WeaponCategory lấy từ WeaponLimit của FirstSkillID trong skill.txt.
	WeaponCategory byte
}

// Faction là một môn phái.
type Faction struct {
	// ID là nFaction (1..12), cũng là VỊ TRÍ trong hộp thoại nhập môn.
	ID byte
	// Name là tên trong faction.xml, đã bỏ khoảng trắng đầu chuỗi. Đây là chuỗi
	// hiển thị trong hộp thoại NHẬP MÔN.
	Name string
	// MenuName là chuỗi hiển thị trong hộp thoại chọn phái khi NHẬN ĐỒ.
	MenuName string
	// Series là ngũ hành của phái: 1 Kim, 2 Mộc, 3 Thuỷ, 4 Hoả, 5 Thổ.
	Series byte
	// SexLimit là SexAny, hoặc SexMale/SexFemale khi phái chỉ nhận một giới.
	SexLimit int8
	// Routes luôn có đúng hai phần tử, theo thứ tự ID 1 rồi 2.
	Routes [2]Route
}

// AllowsSex cho biết một giới tính có gia nhập phái này được không. Điều kiện
// lấy từ Npc.tbMenPaiNpc:Join2 ($GS\script\npc\faction\menpainpc.lua:322).
func (f Faction) AllowsSex(sex byte) bool {
	return f.SexLimit < 0 || byte(f.SexLimit) == sex
}

// Route trả về hệ phái theo id (1 hoặc 2).
func (f Faction) Route(id byte) (Route, bool) {
	for _, route := range f.Routes {
		if route.ID == id {
			return route, true
		}
	}
	return Route{}, false
}

// factions là bảng tra theo ID. Chỉ số 0 để trống cho "chưa nhập môn".
var factions = [13]Faction{
	1: {
		ID: 1, Name: "Thiếu Lâm", MenuName: "Thiếu Lâm", Series: 1, SexLimit: int8(SexMale),
		Routes: [2]Route{
			{ID: 1, Name: "Đao Thiếu", MenuName: "Thiếu Lâm Đao", FirstSkillID: 21, WeaponCategory: 13},
			{ID: 2, Name: "Côn Thiếu", MenuName: "Thiếu Lâm Bỗng", FirstSkillID: 29, WeaponCategory: 14},
		},
	},
	2: {
		ID: 2, Name: "Thiên Vương", MenuName: "Thiên Vương", Series: 1, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Thương Thiên", MenuName: "Thiên Vương Thương", FirstSkillID: 38, WeaponCategory: 15},
			{ID: 2, Name: "Chùy Thiên", MenuName: "Thiên vương Chùy", FirstSkillID: 50, WeaponCategory: 16},
		},
	},
	3: {
		ID: 3, Name: "Đường Môn", MenuName: "Đường Môn", Series: 2, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Hãm Tĩnh", MenuName: "Đường Môn Hạm Tĩnh", FirstSkillID: 69, WeaponCategory: 22},
			{ID: 2, Name: "Tụ Tiễn", MenuName: "Đường Môn Tụ Tiễn", FirstSkillID: 59, WeaponCategory: 23},
		},
	},
	4: {
		ID: 4, Name: "Ngũ Độc", MenuName: "Ngũ Độc", Series: 2, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Đao Độc", MenuName: "Ngũ Độc Đao", FirstSkillID: 76, WeaponCategory: 13},
			{ID: 2, Name: "Chưởng Độc", MenuName: "Ngũ Độc Chưởng", FirstSkillID: 86, WeaponCategory: 11},
		},
	},
	5: {
		ID: 5, Name: "Nga My", MenuName: "Nga My", Series: 3, SexLimit: int8(SexFemale),
		Routes: [2]Route{
			{ID: 1, Name: "Chưởng Nga", MenuName: "Nga My Chưởng", FirstSkillID: 96, WeaponCategory: 11},
			{ID: 2, Name: "Phụ Trợ", MenuName: "Nga My Kiếm", FirstSkillID: 107, WeaponCategory: 12},
		},
	},
	6: {
		ID: 6, Name: "Thúy Yên", MenuName: "Thúy Yên", Series: 3, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Kiếm Thúy", MenuName: "Thúy Yên Kiếm", FirstSkillID: 111, WeaponCategory: 12},
			{ID: 2, Name: "Đao Thúy", MenuName: "Thúy Yên Đao", FirstSkillID: 120, WeaponCategory: 13},
		},
	},
	7: {
		ID: 7, Name: "Cái Bang", MenuName: "Cái Bang", Series: 4, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Chưởng Cái", MenuName: "Cái Bang Rồng", FirstSkillID: 128, WeaponCategory: 11},
			{ID: 2, Name: "Côn Cái", MenuName: "Cái Bang Bỗng", FirstSkillID: 137, WeaponCategory: 14},
		},
	},
	8: {
		ID: 8, Name: "Thiên Nhẫn", MenuName: "Thiên Nhẫn", Series: 4, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Chiến Nhẫn", MenuName: "Chiến Nhẫn", FirstSkillID: 143, WeaponCategory: 15},
			{ID: 2, Name: "Ma Nhẫn", MenuName: "Ma Nhẫn", FirstSkillID: 151, WeaponCategory: 13},
		},
	},
	9: {
		ID: 9, Name: "Võ Đang", MenuName: "Võ Đang", Series: 5, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Khí Võ", MenuName: "Võ Đang Khí", FirstSkillID: 159, WeaponCategory: 12},
			{ID: 2, Name: "Kiếm Võ", MenuName: "Võ Đang Kiếm", FirstSkillID: 167, WeaponCategory: 12},
		},
	},
	10: {
		ID: 10, Name: "Côn Lôn", MenuName: "Côn Lôn", Series: 5, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Đao Côn", MenuName: "Côn Lôn Đao", FirstSkillID: 175, WeaponCategory: 13},
			{ID: 2, Name: "Kiếm Côn", MenuName: "Côn Lôn Kiếm", FirstSkillID: 188, WeaponCategory: 12},
		},
	},
	11: {
		ID: 11, Name: "Minh Giáo", MenuName: "Minh Giáo", Series: 2, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Chùy Minh", MenuName: "Minh Giáo Chùy", FirstSkillID: 194, WeaponCategory: 16},
			{ID: 2, Name: "Kiếm Minh", MenuName: "Minh Giáo Kiếm", FirstSkillID: 205, WeaponCategory: 12},
		},
	},
	12: {
		ID: 12, Name: "Đoàn Thị", MenuName: "Đoàn Thị", Series: 3, SexLimit: SexAny,
		Routes: [2]Route{
			{ID: 1, Name: "Chỉ Đoàn", MenuName: "Đoàn Thị Chỉ", FirstSkillID: 213, WeaponCategory: 11},
			{ID: 2, Name: "Khí Đoàn", MenuName: "Đoàn Thị Kiếm", FirstSkillID: 226, WeaponCategory: 12},
		},
	},
}

// Count là số môn phái, cũng là id lớn nhất (KD_MAX_FACTION).
const Count byte = 12

// Get tra môn phái theo id. Id 0 là "chưa nhập môn" và không có trong bảng.
func Get(id byte) (Faction, bool) {
	if id < 1 || id > Count {
		return Faction{}, false
	}
	return factions[id], true
}

// All liệt kê 12 môn phái theo đúng thứ tự id — cũng chính là thứ tự các dòng
// trong hộp thoại nhập môn (Npc.tbMenPaiNpc:FactionDialog duyệt bằng ipairs).
func All() []Faction {
	result := make([]Faction, 0, Count)
	for id := byte(1); id <= Count; id++ {
		result = append(result, factions[id])
	}
	return result
}

// Parse đọc một môn phái từ cấu hình: chấp nhận id dạng số hoặc tên tiếng Việt
// (không phân biệt hoa thường và dấu cách thừa). Trả về 0 cho chuỗi rỗng, nghĩa
// là "không cấu hình".
func Parse(value string) (byte, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, nil
	}
	if id, err := strconv.Atoi(trimmed); err == nil {
		if id == 0 {
			return 0, nil
		}
		if _, ok := Get(byte(id)); !ok {
			return 0, fmt.Errorf("môn phái %d không tồn tại (hợp lệ: 1..%d)", id, Count)
		}
		return byte(id), nil
	}
	folded := foldName(trimmed)
	for id := byte(1); id <= Count; id++ {
		if foldName(factions[id].Name) == folded || foldName(factions[id].MenuName) == folded {
			return id, nil
		}
	}
	return 0, fmt.Errorf("không nhận ra môn phái %q", value)
}

// ParseRoute đọc hệ phái từ cấu hình: id 1/2, hoặc tên hệ trong faction.xml,
// hoặc tên hiển thị trong menu nhận đồ. Trả về 0 cho chuỗi rỗng.
//
// factionID có thể là 0 khi chỉ muốn kiểm tra dạng số.
func ParseRoute(factionID byte, value string) (byte, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, nil
	}
	if id, err := strconv.Atoi(trimmed); err == nil {
		if id == 0 {
			return 0, nil
		}
		if id != 1 && id != 2 {
			return 0, fmt.Errorf("hệ phái %d không tồn tại (hợp lệ: 1 hoặc 2)", id)
		}
		return byte(id), nil
	}
	faction, ok := Get(factionID)
	if !ok {
		return 0, fmt.Errorf("phải biết môn phái trước mới hiểu được tên hệ phái %q", value)
	}
	folded := foldName(trimmed)
	for _, route := range faction.Routes {
		if foldName(route.Name) == folded || foldName(route.MenuName) == folded {
			return route.ID, nil
		}
	}
	return 0, fmt.Errorf("môn phái %s không có hệ phái %q", faction.Name, value)
}

// Validate kiểm tra một cặp (môn phái, hệ phái, giới tính) trước khi bot bắt
// đầu. Nhập môn và chốt hệ phái đều KHÔNG quay lại được, nên mọi thứ sai phải
// bị chặn ở đây chứ không phải phát hiện giữa chừng trên server.
func Validate(factionID, routeID, sex byte) error {
	faction, ok := Get(factionID)
	if !ok {
		return fmt.Errorf("môn phái %d không tồn tại", factionID)
	}
	if _, ok := faction.Route(routeID); !ok {
		return fmt.Errorf("môn phái %s không có hệ phái %d", faction.Name, routeID)
	}
	if !faction.AllowsSex(sex) {
		return fmt.Errorf("môn phái %s chỉ nhận đệ tử %s", faction.Name, sexName(byte(faction.SexLimit)))
	}
	return nil
}

// sexName trả về tên giới tính để ghép vào thông báo lỗi.
func sexName(sex byte) string {
	if sex == SexFemale {
		return "nữ"
	}
	return "nam"
}

// foldName chuẩn hoá tên để so sánh: bỏ khoảng trắng thừa, gộp khoảng trắng
// liên tiếp, hạ chữ thường. KHÔNG bỏ dấu tiếng Việt — tên phái chỉ khác nhau ở
// phần có dấu, bỏ dấu là "Thúy Yên" đụng "Thuy Yen" của thứ khác.
func foldName(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

// SeriesKim là ngũ hành Kim (Thiếu Lâm, Thiên Vương). Đây là hai môn phái đỡ
// đòn của đội hình.
const SeriesKim byte = 1

// FactionNgaMy là id của Nga My, môn phái buff/hồi máu.
const FactionNgaMy byte = 5

// SupportOnly cho biết môn phái này CHỈ được xếp vai hỗ trợ trong tổ đội, tức
// không bao giờ được làm đội trưởng PT hay tộc trưởng.
//
// Yêu cầu vận hành (19/08/2026): "Nga my và hệ kim chắc chắn không làm được tộc
// trưởng và chủ pt. nó chỉ là buff và tank hỗ trợ team thôi". Hai nhóm đó là:
//
//   - Nga My (id 5): buff và hồi máu cho cả đội.
//   - Ngũ hành Kim (Series = 1): Thiếu Lâm và Thiên Vương, hai phái đỡ đòn.
//
// Vì sao chốt bằng hàm chứ không bằng một danh sách tên trong bảng tài khoản:
// bảng có 960 dòng và mỗi lần sinh lại là một lần có thể xếp nhầm. Có hàm này
// thì BuildCatalog từ chối ngay lúc khởi động, trước khi bot nào đăng nhập.
func SupportOnly(factionID byte) bool {
	faction, ok := Get(factionID)
	if !ok {
		return false
	}
	return faction.ID == FactionNgaMy || faction.Series == SeriesKim
}

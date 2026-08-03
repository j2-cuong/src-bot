package gsfaction

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// csvPath là bảng sinh tự động từ server đang chạy. Test chỉ chạy khi có nó,
// để `go test ./...` trên máy chỉ có source vẫn xanh.
const csvPath = "../../../docs/phase2/data/mon-phai-he-phai.csv"

// TestTableMatchesServerData đối chiếu bảng trong code với dữ liệu server thật.
// Đây là lớp bảo vệ chính chống gõ nhầm id skill — gõ nhầm nghĩa là bot chốt
// sai hệ phái, và hệ phái thì KHÔNG đổi lại được.
func TestTableMatchesServerData(t *testing.T) {
	file, err := os.Open(filepath.FromSlash(csvPath))
	if err != nil {
		t.Skipf("bỏ qua: không có %s (%v)", csvPath, err)
	}
	defer file.Close()

	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatalf("đọc csv: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("csv rỗng")
	}
	column := make(map[string]int, len(rows[0]))
	for index, name := range rows[0] {
		column[name] = index
	}
	for _, name := range []string{"faction_id", "faction_name", "series", "sexlimit",
		"route_id", "route_name", "skill_dau_id", "skill_ReqLevel"} {
		if _, ok := column[name]; !ok {
			t.Fatalf("csv thiếu cột %q", name)
		}
	}

	seen := 0
	for _, row := range rows[1:] {
		factionID := mustByte(t, row[column["faction_id"]])
		routeID := mustByte(t, row[column["route_id"]])
		faction, ok := Get(factionID)
		if !ok {
			t.Fatalf("bảng thiếu môn phái %d", factionID)
		}
		if want := strings.TrimSpace(row[column["faction_name"]]); faction.Name != want {
			t.Errorf("môn phái %d: Name = %q, csv = %q", factionID, faction.Name, want)
		}
		if want := mustByte(t, row[column["series"]]); faction.Series != want {
			t.Errorf("môn phái %d: Series = %d, csv = %d", factionID, faction.Series, want)
		}
		if want := mustInt(t, row[column["sexlimit"]]); int(faction.SexLimit) != want {
			t.Errorf("môn phái %d: SexLimit = %d, csv = %d", factionID, faction.SexLimit, want)
		}
		route, ok := faction.Route(routeID)
		if !ok {
			t.Fatalf("môn phái %d thiếu hệ phái %d", factionID, routeID)
		}
		if want := strings.TrimSpace(row[column["route_name"]]); route.Name != want {
			t.Errorf("môn phái %d hệ %d: Name = %q, csv = %q", factionID, routeID, route.Name, want)
		}
		if want := int32(mustInt(t, row[column["skill_dau_id"]])); route.FirstSkillID != want {
			t.Errorf("môn phái %d hệ %d: FirstSkillID = %d, csv = %d",
				factionID, routeID, route.FirstSkillID, want)
		}
		// Cấp yêu cầu của skill đầu quyết định bot cộng điểm được từ cấp nào.
		// Tài liệu khẳng định cả 24 hệ đều là 10; nếu server đổi thì phải biết.
		if want := mustInt(t, row[column["skill_ReqLevel"]]); want != 10 {
			t.Errorf("môn phái %d hệ %d: skill_ReqLevel = %d, tài liệu nói 10",
				factionID, routeID, want)
		}
		seen++
	}
	if seen != int(Count)*2 {
		t.Errorf("đối chiếu %d dòng, mong đợi %d", seen, int(Count)*2)
	}
}

// TestMenuNamesMatchGearData đối chiếu tên hiển thị trong menu nhận đồ. Sai
// chuỗi này thì bot không tìm ra dòng để bấm và kẹt giữa hộp thoại.
func TestMenuNamesMatchGearData(t *testing.T) {
	const gearPath = "../../../docs/phase2/data/gear-tui-tan-thu-351.csv"
	file, err := os.Open(filepath.FromSlash(gearPath))
	if err != nil {
		t.Skipf("bỏ qua: không có %s (%v)", gearPath, err)
	}
	defer file.Close()

	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatalf("đọc csv: %v", err)
	}
	column := make(map[string]int, len(rows[0]))
	for index, name := range rows[0] {
		column[name] = index
	}
	pairs := make(map[string]bool)
	for _, row := range rows[1:] {
		pairs[row[column["menu_mon_phai"]]+"\x00"+row[column["menu_he_phai"]]] = true
	}
	for _, faction := range All() {
		for _, route := range faction.Routes {
			key := faction.MenuName + "\x00" + route.MenuName
			if !pairs[key] {
				t.Errorf("menu %q > %q không có trong dữ liệu server", faction.MenuName, route.MenuName)
			}
		}
	}
	if len(pairs) != int(Count)*2 {
		t.Errorf("dữ liệu server có %d nhánh menu, mong đợi %d", len(pairs), int(Count)*2)
	}
}

func TestParse(t *testing.T) {
	cases := []struct {
		input string
		want  byte
		fail  bool
	}{
		{input: "", want: 0},
		{input: "0", want: 0},
		{input: "7", want: 7},
		{input: " Cái Bang ", want: 7},
		{input: "cái bang", want: 7},
		{input: "13", fail: true},
		{input: "Không Có Phái Này", fail: true},
	}
	for _, testCase := range cases {
		got, err := Parse(testCase.input)
		if testCase.fail {
			if err == nil {
				t.Errorf("Parse(%q) = %d, mong đợi lỗi", testCase.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q): %v", testCase.input, err)
			continue
		}
		if got != testCase.want {
			t.Errorf("Parse(%q) = %d, mong đợi %d", testCase.input, got, testCase.want)
		}
	}
}

func TestParseRouteByName(t *testing.T) {
	// Tên trong faction.xml và tên trong menu nhận đồ khác nhau, cả hai đều
	// phải nhận ra được.
	if got, err := ParseRoute(3, "Tụ Tiễn"); err != nil || got != 2 {
		t.Errorf("ParseRoute(3, \"Tụ Tiễn\") = %d, %v; mong đợi 2", got, err)
	}
	if got, err := ParseRoute(3, "Đường Môn Tụ Tiễn"); err != nil || got != 2 {
		t.Errorf("ParseRoute(3, menu) = %d, %v; mong đợi 2", got, err)
	}
	if _, err := ParseRoute(3, "Kiếm Thúy"); err == nil {
		t.Error("ParseRoute nhận hệ phái của phái khác, phải báo lỗi")
	}
}

func TestValidateSexLimit(t *testing.T) {
	if err := Validate(1, 1, SexFemale); err == nil {
		t.Error("Thiếu Lâm nhận đệ tử nữ, phải báo lỗi")
	}
	if err := Validate(1, 1, SexMale); err != nil {
		t.Errorf("Thiếu Lâm + nam: %v", err)
	}
	if err := Validate(5, 1, SexMale); err == nil {
		t.Error("Nga My nhận đệ tử nam, phải báo lỗi")
	}
	if err := Validate(5, 2, SexFemale); err != nil {
		t.Errorf("Nga My + nữ: %v", err)
	}
	if err := Validate(2, 3, SexMale); err == nil {
		t.Error("hệ phái 3 không tồn tại, phải báo lỗi")
	}
}

func mustByte(t *testing.T, value string) byte {
	t.Helper()
	return byte(mustInt(t, value))
}

func mustInt(t *testing.T, value string) int {
	t.Helper()
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		t.Fatalf("giá trị %q không phải số: %v", value, err)
	}
	return parsed
}

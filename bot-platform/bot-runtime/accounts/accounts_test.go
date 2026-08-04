package accounts

import (
	"fmt"
	"strings"
	"testing"
)

const (
	// headerBase là header thật của data_account/data.txt.
	headerBase = "| STT | Nhóm | Tác phẩm | Phe | Bang hội | Username | Password | Tên nhân vật | Giới tính |"
	// headerSect thêm hai cột tuỳ chọn cho phần khởi tạo nhân vật.
	headerSect = headerBase + " Môn phái | Hệ phái |"
	// headerFactionOnly cố tình thiếu cột hệ phái.
	headerFactionOnly = headerBase + " Môn phái |"
	// headerOrganization is the complete current character-data layout.
	headerOrganization = headerSect + " Gia Tộc | Tộc trưởng |"
)

// TestParseWithoutFactionColumns: bảng cũ chưa có cột môn phái vẫn nạp được,
// chỉ là bot bỏ qua phần khởi tạo nhân vật.
func TestParseWithoutFactionColumns(t *testing.T) {
	table := headerBase + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật A | Nam |\n"

	parsed, err := Parse(strings.NewReader(table))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(parsed) != 1 {
		t.Fatalf("nạp %d dòng, mong đợi 1", len(parsed))
	}
	if parsed[0].Faction != 0 || parsed[0].Route != 0 {
		t.Fatalf("Faction = %d, Route = %d; mong đợi 0 cả hai",
			parsed[0].Faction, parsed[0].Route)
	}
}

// TestParseFactionByName kiểm cột môn phái ghi bằng tên tiếng Việt.
func TestParseFactionByName(t *testing.T) {
	table := headerSect + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật A | Nam | Thiên Vương | Thương Thiên |\n" +
		"| 002 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser02 | matkhau123 | Nhân Vật B | Nữ | 5 | 2 |\n"

	parsed, err := Parse(strings.NewReader(table))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(parsed) != 2 {
		t.Fatalf("nạp %d dòng, mong đợi 2", len(parsed))
	}
	if parsed[0].Faction != 2 || parsed[0].Route != 1 {
		t.Errorf("dòng 1: Faction = %d, Route = %d; mong đợi 2 và 1",
			parsed[0].Faction, parsed[0].Route)
	}
	// Nga My (5) chỉ nhận nữ — dòng 2 là nữ nên hợp lệ.
	if parsed[1].Faction != 5 || parsed[1].Route != 2 {
		t.Errorf("dòng 2: Faction = %d, Route = %d; mong đợi 5 và 2",
			parsed[1].Faction, parsed[1].Route)
	}
}

// TestParseRejectsSexLimitViolation là hàng rào quan trọng nhất của file này.
// Nhập môn không quay lại được, nên cấu hình sai phải chết ngay lúc nạp bảng,
// chứ không phải im lặng thất bại trên server sau khi nhân vật đã tồn tại.
func TestParseRejectsSexLimitViolation(t *testing.T) {
	table := headerSect + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật A | Nữ | Thiếu Lâm | Đao Thiếu |\n"

	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("nữ + Thiếu Lâm phải bị từ chối")
	}
}

// TestParseRejectsFactionWithoutRoute: có phái mà thiếu hệ thì bot sẽ nhập môn
// rồi kẹt, vì không chốt được hệ phái. Chặn luôn từ đầu.
func TestParseRejectsFactionWithoutRoute(t *testing.T) {
	table := headerFactionOnly + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật A | Nam | Thiên Vương |\n"

	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("có môn phái mà không có hệ phái phải bị từ chối")
	}
}

// TestParseRejectsRoleNameWithDigits: tên nhân vật trong game không chứa chữ
// số. Bắt ngay lúc nạp bảng, đừng để tới lúc Bishop từ chối tạo nhân vật.
func TestParseRejectsRoleNameWithDigits(t *testing.T) {
	table := headerBase + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật 1 | Nam |\n"

	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("tên nhân vật có chữ số phải bị từ chối")
	}
}

func TestParseRejectsRoleNameShorterThanGoddessMinimum(t *testing.T) {
	table := headerBase + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Bulma | Nữ |\n"

	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("tên nhân vật ngắn hơn 6 byte phải bị từ chối trước khi gọi Goddess")
	}
}

func TestParseRejectsUnknownFaction(t *testing.T) {
	table := headerSect + "\n" +
		"| 001 | 01 | Xạ Điêu | Chính diện | Thiên Minh | botuser01 | matkhau123 | Nhân Vật A | Nam | Nhật Nguyệt Thần Giáo | 1 |\n"

	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("môn phái không tồn tại phải bị từ chối")
	}
}

func TestParseCharacterOrganization(t *testing.T) {
	roles := []string{"Alphaa", "Bravoo", "Charlie", "Deltaa", "Echooo", "Foxtrot"}
	var table strings.Builder
	table.WriteString(headerOrganization)
	table.WriteByte('\n')
	for index, role := range roles {
		fmt.Fprintf(&table,
			"| %03d | 01 | Work | Side | ThienMinh | botuser%02d | matkhau123 | %s | Nam | | | ThienKiem | Alphaa (Bang chủ) |\n",
			index+1, index+1, role)
	}

	parsed, err := Parse(strings.NewReader(table.String()))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	first, last := parsed[0], parsed[5]
	if first.Sequence != 1 || first.TeamNumber != 1 || !first.IsTeamLeader() ||
		first.KinLeaderName != "Alphaa" || first.KinLeaderOffice != TongOfficeMaster || !first.IsKinLeader() {
		t.Fatalf("unexpected first character data: %+v", first.CharacterData)
	}
	if last.TeamPosition != 6 || last.IsTeamLeader() || last.IsKinLeader() {
		t.Fatalf("unexpected final character data: %+v", last.CharacterData)
	}
}

func TestParseRejectsTeamNumberThatDoesNotMatchSequence(t *testing.T) {
	table := headerOrganization + "\n" +
		"| 001 | 02 | Work | Side | ThienMinh | botuser01 | matkhau123 | Alphaa | Nam | | | ThienKiem | Alphaa |\n"
	if _, err := Parse(strings.NewReader(table)); err == nil {
		t.Fatal("team number that does not match STT must be rejected")
	}
}

func TestValidateCatalogOrganizationRules(t *testing.T) {
	if err := ValidateCatalog(validOrganizationCatalog()); err != nil {
		t.Fatalf("valid catalog: %v", err)
	}

	incomplete := validOrganizationCatalog()[:5]
	if err := ValidateCatalog(incomplete); err == nil {
		t.Fatal("incomplete team was accepted")
	}

	wrongKin := validOrganizationCatalog()
	wrongKin[1].KinName = "OtherKin"
	if err := ValidateCatalog(wrongKin); err == nil {
		t.Fatal("team crossing Kin boundaries was accepted")
	}

	nonLeader := validOrganizationCatalog()
	for index := range nonLeader {
		nonLeader[index].KinLeaderName = "Bravoo"
	}
	if err := ValidateCatalog(nonLeader); err == nil {
		t.Fatal("Kin leader outside team position 1 was accepted")
	}
}

func TestKinLeaderMetadataRoundTrip(t *testing.T) {
	for _, value := range []string{
		"Alpha",
		"Alpha (Trưởng lão)",
		"Alpha (Phó bang chủ)",
		"Alpha (Bang chủ)",
	} {
		name, office, err := ParseKinLeaderMetadata(value)
		if err != nil {
			t.Fatalf("parse %q: %v", value, err)
		}
		formatted, err := FormatKinLeaderMetadata(name, office)
		if err != nil {
			t.Fatalf("format %q: %v", value, err)
		}
		if formatted != value {
			t.Fatalf("round trip = %q, want %q", formatted, value)
		}
	}
}

func validOrganizationCatalog() []Account {
	roles := []string{"Alphaa", "Bravoo", "Charlie", "Deltaa", "Echooo", "Foxtrot"}
	records := make([]Account, 0, len(roles))
	for index, role := range roles {
		records = append(records, Account{
			Username: fmt.Sprintf("botuser%02d", index+1),
			Password: "matkhau123",
			CharacterData: CharacterData{
				Sequence:        uint16(index + 1),
				TeamNumber:      1,
				TeamPosition:    byte(index + 1),
				TongName:        "ThienMinh",
				KinName:         "ThienKiem",
				KinLeaderName:   "Alphaa",
				KinLeaderOffice: TongOfficeMaster,
				RoleName:        role,
			},
		})
	}
	return records
}

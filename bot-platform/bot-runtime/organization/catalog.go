package organization

import (
	"fmt"
	"sort"
	"strings"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// KinSpec là một tộc theo cấu hình, chưa dính gì tới trạng thái trong game.
type KinSpec struct {
	TongName      string
	Name          string
	LeaderName    string
	AssistantName string
	// TongOffice là chức vụ của tộc này trong BANG, đọc từ nhãn trong ngoặc ở
	// cột "Tộc trưởng".
	TongOffice accounts.TongOffice
	// MemberNames là toàn bộ nhân vật thuộc tộc, sắp theo STT tăng dần. Tộc
	// trưởng nằm trong danh sách này.
	MemberNames []string
}

// TongSpec là một bang theo cấu hình.
type TongSpec struct {
	Name string
	// MasterKin / ViceKin là tên TỘC giữ chức bang chủ / phó bang chủ.
	MasterKin string
	ViceKin   string
	// ElderKins là các tộc giữ chức trưởng lão thường.
	ElderKins []string
	// KinNames là toàn bộ tộc thuộc bang, thứ tự tất định: bang chủ trước, rồi
	// phó bang chủ, rồi trưởng lão theo thứ tự cấu hình.
	KinNames []string
}

// TeamSpec is one persistent six-slot bot team from the account catalog.
type TeamSpec struct {
	Number      uint16
	LeaderName  string
	MemberNames []string
}

// RoleInfo là phần cấu hình gắn với một nhân vật.
type RoleInfo struct {
	RoleName     string
	Sequence     uint16
	TeamNumber   uint16
	TeamPosition byte
	KinName      string
	TongName     string
	HomeMapID    int32
}

// Catalog là toàn bộ cấu hình tổ chức đã kiểm chứng, dựng một lần lúc khởi động.
type Catalog struct {
	teams map[uint16]*TeamSpec
	kins  map[string]*KinSpec
	tongs map[string]*TongSpec
	roles map[string]RoleInfo
}

// ServerTongFigure đổi chức vụ bang từ enum của Go sang figure của server.
//
// Đây là chỗ DUY NHẤT được phép chuyển đổi hai bảng số này. Enum Go là
// None=0, Elder=1, ViceMaster=2, Master=3; server là Elder=0, Master=1,
// ViceMaster=2. Ép kiểu trực tiếp biến Trưởng lão thành Bang chủ.
func ServerTongFigure(office accounts.TongOffice) (gstong.Figure, bool) {
	switch office {
	case accounts.TongOfficeElder:
		return gstong.FigureElder, true
	case accounts.TongOfficeMaster:
		return gstong.FigureMaster, true
	case accounts.TongOfficeViceMaster:
		return gstong.FigureViceMaster, true
	}
	return 0, false
}

// BuildCatalog dựng cấu hình tổ chức từ bảng tài khoản.
//
// Trả về lỗi khi dữ liệu không thể dùng để lập tộc/bang. Thà chết lúc khởi động
// còn hơn để bot chạy nửa vời rồi bổ nhiệm nhầm người.
func BuildCatalog(records []accounts.Account, config Config) (*Catalog, error) {
	catalog := &Catalog{
		teams: make(map[uint16]*TeamSpec),
		kins:  make(map[string]*KinSpec),
		tongs: make(map[string]*TongSpec),
		roles: make(map[string]RoleInfo),
	}

	type member struct {
		sequence uint16
		name     string
	}
	kinMembers := make(map[string][]member)
	teamMembers := make(map[uint16][]member)

	for _, record := range records {
		roleName := strings.TrimSpace(record.RoleName)
		kinName := strings.TrimSpace(record.KinName)
		catalog.roles[strings.ToLower(roleName)] = RoleInfo{
			RoleName:     roleName,
			Sequence:     record.Sequence,
			TeamNumber:   record.TeamNumber,
			TeamPosition: record.TeamPosition,
			KinName:      kinName,
			TongName:     strings.TrimSpace(record.TongName),
			HomeMapID:    record.HomeMapID,
		}
		if record.TeamNumber != 0 {
			teamMembers[record.TeamNumber] = append(teamMembers[record.TeamNumber], member{
				sequence: uint16(record.TeamPosition),
				name:     roleName,
			})
		}
		if kinName == "" {
			continue
		}
		key := strings.ToLower(kinName)
		spec, exists := catalog.kins[key]
		if !exists {
			spec = &KinSpec{
				TongName:      strings.TrimSpace(record.TongName),
				Name:          kinName,
				LeaderName:    strings.TrimSpace(record.KinLeaderName),
				AssistantName: strings.TrimSpace(record.KinAssistantName),
				TongOffice:    record.KinLeaderOffice,
			}
			catalog.kins[key] = spec
		}
		kinMembers[key] = append(kinMembers[key], member{record.Sequence, roleName})
	}
	for number, members := range teamMembers {
		sort.Slice(members, func(a, b int) bool { return members[a].sequence < members[b].sequence })
		spec := &TeamSpec{Number: number}
		for _, item := range members {
			spec.MemberNames = append(spec.MemberNames, item.name)
		}
		if len(spec.MemberNames) == 0 {
			return nil, fmt.Errorf("organization: team %d has no members", number)
		}
		spec.LeaderName = spec.MemberNames[0]
		catalog.teams[number] = spec
	}
	if len(catalog.kins) == 0 {
		return nil, fmt.Errorf("organization: bảng tài khoản không có tộc nào")
	}

	for key, members := range kinMembers {
		sort.Slice(members, func(a, b int) bool { return members[a].sequence < members[b].sequence })
		spec := catalog.kins[key]
		for _, item := range members {
			spec.MemberNames = append(spec.MemberNames, item.name)
		}
		if spec.LeaderName == "" {
			return nil, fmt.Errorf("organization: tộc %q không có tộc trưởng", spec.Name)
		}
		if !containsFold(spec.MemberNames, spec.LeaderName) {
			return nil, fmt.Errorf("organization: tộc trưởng %q không thuộc tộc %q", spec.LeaderName, spec.Name)
		}
		if len(spec.MemberNames) < config.KinPartySize {
			return nil, fmt.Errorf("organization: tộc %q chỉ có %d nhân vật, cần ít nhất %d để lập tộc",
				spec.Name, len(spec.MemberNames), config.KinPartySize)
		}
		if spec.AssistantName != "" && !containsFold(spec.MemberNames, spec.AssistantName) {
			return nil, fmt.Errorf("organization: tộc phó %q không thuộc tộc %q", spec.AssistantName, spec.Name)
		}
	}

	for _, spec := range catalog.kins {
		if spec.TongName == "" {
			continue
		}
		key := strings.ToLower(spec.TongName)
		tong, exists := catalog.tongs[key]
		if !exists {
			tong = &TongSpec{Name: spec.TongName}
			catalog.tongs[key] = tong
		}
		switch spec.TongOffice {
		case accounts.TongOfficeMaster:
			if tong.MasterKin != "" {
				return nil, fmt.Errorf("organization: bang %q có hai bang chủ (%q và %q)",
					tong.Name, tong.MasterKin, spec.Name)
			}
			tong.MasterKin = spec.Name
		case accounts.TongOfficeViceMaster:
			if tong.ViceKin != "" {
				return nil, fmt.Errorf("organization: bang %q có hai phó bang chủ (%q và %q)",
					tong.Name, tong.ViceKin, spec.Name)
			}
			tong.ViceKin = spec.Name
		case accounts.TongOfficeElder:
			tong.ElderKins = append(tong.ElderKins, spec.Name)
		}
	}

	if err := validateLeadershipFactions(records, catalog); err != nil {
		return nil, err
	}

	for _, tong := range catalog.tongs {
		sort.Strings(tong.ElderKins)
		if tong.MasterKin == "" {
			return nil, fmt.Errorf("organization: bang %q không có bang chủ", tong.Name)
		}
		tong.KinNames = append(tong.KinNames, tong.MasterKin)
		if tong.ViceKin != "" {
			tong.KinNames = append(tong.KinNames, tong.ViceKin)
		}
		tong.KinNames = append(tong.KinNames, tong.ElderKins...)
		if len(tong.KinNames) < config.TongPartySize {
			return nil, fmt.Errorf("organization: bang %q chỉ có %d tộc, cần ít nhất %d để lập bang",
				tong.Name, len(tong.KinNames), config.TongPartySize)
		}
		if len(tong.KinNames) > config.TongKinCap {
			return nil, fmt.Errorf("organization: bang %q có %d tộc, vượt giới hạn %d của server",
				tong.Name, len(tong.KinNames), config.TongKinCap)
		}
	}
	return catalog, nil
}

// validateLeadershipFactions từ chối bảng tài khoản xếp Nga My hoặc hệ Kim vào
// ghế thủ lĩnh.
//
// Yêu cầu vận hành: Nga My là buff, hệ Kim (Thiếu Lâm, Thiên Vương) là tank —
// cả hai chỉ hỗ trợ tổ đội, không bao giờ làm đội trưởng PT hay tộc trưởng.
//
// Chốt ở đây chứ không ở chỗ bổ nhiệm lúc chạy: nghi thức lập tộc bắt đầu từ
// tộc trưởng, nên một tộc trưởng sai vai làm hỏng cả chuỗi và chỉ lộ ra sau
// hàng chục phút soak. Bảng có 960 dòng và được sinh lại bằng script, nên chỗ
// duy nhất bắt được lỗi trước khi bot đăng nhập là lúc dựng catalog.
func validateLeadershipFactions(records []accounts.Account, catalog *Catalog) error {
	factionByRole := make(map[string]byte, len(records))
	for _, record := range records {
		factionByRole[strings.ToLower(strings.TrimSpace(record.RoleName))] = record.Faction
	}
	reject := func(role, seat string) error {
		faction, known := gsfaction.Get(factionByRole[strings.ToLower(strings.TrimSpace(role))])
		name := "không rõ"
		if known {
			name = faction.Name
		}
		return fmt.Errorf("organization: %s %q thuộc %s — Nga My và hệ Kim chỉ được làm "+
			"thành viên hỗ trợ, không được làm đội trưởng PT hay tộc trưởng", seat, role, name)
	}
	for _, spec := range catalog.teams {
		if gsfaction.SupportOnly(factionByRole[strings.ToLower(strings.TrimSpace(spec.LeaderName))]) {
			return reject(spec.LeaderName, fmt.Sprintf("đội trưởng PT %03d", spec.Number))
		}
	}
	for _, spec := range catalog.kins {
		if gsfaction.SupportOnly(factionByRole[strings.ToLower(strings.TrimSpace(spec.LeaderName))]) {
			return reject(spec.LeaderName, "tộc trưởng tộc "+spec.Name)
		}
	}
	return nil
}

// Kin tra một tộc theo tên.
func (catalog *Catalog) Kin(name string) (*KinSpec, bool) {
	spec, ok := catalog.kins[strings.ToLower(strings.TrimSpace(name))]
	return spec, ok
}

// Tong tra một bang theo tên.
func (catalog *Catalog) Tong(name string) (*TongSpec, bool) {
	spec, ok := catalog.tongs[strings.ToLower(strings.TrimSpace(name))]
	return spec, ok
}

// Role tra phần cấu hình của một nhân vật.
func (catalog *Catalog) Role(name string) (RoleInfo, bool) {
	info, ok := catalog.roles[strings.ToLower(strings.TrimSpace(name))]
	return info, ok
}

// Team returns a configured persistent team by its number.
func (catalog *Catalog) Team(number uint16) (*TeamSpec, bool) {
	spec, ok := catalog.teams[number]
	return spec, ok
}

// TeamNumbers returns every configured team in deterministic order.
func (catalog *Catalog) TeamNumbers() []uint16 {
	numbers := make([]uint16, 0, len(catalog.teams))
	for number := range catalog.teams {
		numbers = append(numbers, number)
	}
	sort.Slice(numbers, func(a, b int) bool { return numbers[a] < numbers[b] })
	return numbers
}

// KinNames trả về tên mọi tộc, thứ tự tất định.
func (catalog *Catalog) KinNames() []string {
	names := make([]string, 0, len(catalog.kins))
	for _, spec := range catalog.kins {
		names = append(names, spec.Name)
	}
	sort.Strings(names)
	return names
}

// TongNames trả về tên mọi bang, thứ tự tất định.
func (catalog *Catalog) TongNames() []string {
	names := make([]string, 0, len(catalog.tongs))
	for _, spec := range catalog.tongs {
		names = append(names, spec.Name)
	}
	sort.Strings(names)
	return names
}

// Summary trả về vài con số để in một dòng kiểm toán lúc khởi động. Cố ý không
// chứa tên tài khoản hay mật khẩu.
func (catalog *Catalog) Summary() (roles, kins, tongs, assistants int, largestKin int) {
	for _, spec := range catalog.kins {
		if spec.AssistantName != "" {
			assistants++
		}
		if len(spec.MemberNames) > largestKin {
			largestKin = len(spec.MemberNames)
		}
	}
	return len(catalog.roles), len(catalog.kins), len(catalog.tongs), assistants, largestKin
}

func containsFold(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}

// HasRole cho biết một tên nhân vật có trong catalog hay không.
func (c *Coordinator) HasRole(name string) bool {
	if c == nil {
		return false
	}
	_, ok := c.catalog.Role(name)
	return ok
}

// RoleKinName trả về tên tộc cấu hình của một vai.
func (c *Coordinator) RoleKinName(role string) string {
	if c == nil {
		return ""
	}
	info, ok := c.catalog.Role(role)
	if !ok {
		return ""
	}
	return info.KinName
}

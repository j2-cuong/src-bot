package accounts

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// TongOffice is the character's office in a Tong (guild).
type TongOffice byte

const (
	TongOfficeNone TongOffice = iota
	TongOfficeElder
	TongOfficeViceMaster
	TongOfficeMaster
)

// TongKimCamp is the guild-wide side used when registering for Tong Kim.
type TongKimCamp byte

const (
	TongKimCampUnspecified TongKimCamp = iota
	TongKimCampSong
	TongKimCampJin
)

// CharacterData contains the per-character configuration attached to an
// account. TeamPosition is one-based; position 1 is always the team leader.
type CharacterData struct {
	Sequence      uint16
	TeamNumber    uint16
	TeamPosition  byte
	TongName      string
	TongKimCamp   TongKimCamp
	KinName       string
	KinLeaderName string
	// KinLeaderOffice là chức vụ trong BANG của tộc trưởng, không phải chức vụ
	// trong tộc. Không tái sử dụng nó cho tộc phó.
	KinLeaderOffice TongOffice
	// KinAssistantName là nhân vật sẽ được bổ nhiệm TỘC PHÓ. Cột riêng chứ không
	// suy ra lúc chạy: suy ra thì mỗi lần khởi động lại có thể chọn trúng người
	// khác nếu thứ tự online đổi, và chức vụ đã bổ nhiệm thì không tự rút lại.
	KinAssistantName string
	RoleName         string
	Gender           byte
	Faction          byte
	Route            byte
	HomeMapID        int32
	HomeMapName      string
}

var homeMapNames = map[int32]string{
	1:  "V\u00e2n Trung Tr\u1ea5n",
	2:  "Long M\u00f4n Tr\u1ea5n",
	3:  "V\u0129nh L\u1ea1c Tr\u1ea5n",
	4:  "\u0110\u1ea1o H\u01b0\u01a1ng Th\u00f4n",
	5:  "Giang T\u00e2n Th\u00f4n",
	6:  "Th\u1ea1ch C\u1ed5 Tr\u1ea5n",
	7:  "Long Tuy\u1ec1n Th\u00f4n",
	8:  "Ba L\u0103ng Huy\u1ec7n",
	23: "Bi\u1ec7n Kinh",
	24: "Ph\u01b0\u1ee3ng T\u01b0\u1eddng",
	25: "T\u01b0\u01a1ng D\u01b0\u01a1ng",
	26: "D\u01b0\u01a1ng Ch\u00e2u",
	27: "Th\u00e0nh \u0110\u00f4",
	28: "\u0110\u1ea1i L\u00fd",
	29: "L\u00e2m An",
}

// ParseHomeMap accepts an account-table value in the form "map ID - map name" and
// normalizes the display name from the supported city/newbie-village list.
func ParseHomeMap(value string) (int32, string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, "", nil
	}
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return 0, "", nil
	}
	parsed, err := strconv.ParseInt(fields[0], 10, 32)
	if err != nil || parsed <= 0 {
		return 0, "", fmt.Errorf("home map must start with a supported numeric map ID")
	}
	id := int32(parsed)
	expected, ok := homeMapNames[id]
	if !ok {
		return 0, "", fmt.Errorf("unsupported home map ID %d", id)
	}
	remainder := strings.TrimSpace(value[len(fields[0]):])
	remainder = strings.TrimSpace(strings.TrimLeft(remainder, "-:"))
	if remainder != "" && !strings.EqualFold(remainder, expected) {
		return 0, "", fmt.Errorf("home map %d must be named %q, got %q", id, expected, remainder)
	}
	return id, expected, nil
}

// HomeMapName returns the canonical server map name for a supported home map.
func HomeMapName(id int32) (string, bool) {
	name, ok := homeMapNames[id]
	return name, ok
}

// IsKinAssistant reports whether this character is the configured Kin assistant.
func (data CharacterData) IsKinAssistant() bool {
	return data.KinAssistantName != "" && strings.EqualFold(data.RoleName, data.KinAssistantName)
}

// IsTeamLeader reports whether this character is first in its six-person team.
func (data CharacterData) IsTeamLeader() bool {
	return data.TeamPosition == 1
}

// IsKinLeader reports whether this character is the configured leader of its Kin.
func (data CharacterData) IsKinLeader() bool {
	return data.KinLeaderName != "" && strings.EqualFold(data.RoleName, data.KinLeaderName)
}

// ParseKinLeaderMetadata parses values such as "QuachTinh (Bang chu)". The
// source file uses Vietnamese labels; a bare name denotes no Tong office.
func ParseKinLeaderMetadata(value string) (string, TongOffice, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", TongOfficeNone, nil
	}

	open := strings.LastIndex(value, " (")
	if open < 0 || !strings.HasSuffix(value, ")") {
		return value, TongOfficeNone, nil
	}
	name := strings.TrimSpace(value[:open])
	if name == "" {
		return "", TongOfficeNone, errors.New("Kin leader name is required when a Tong office is set")
	}
	label := strings.TrimSpace(value[open+2 : len(value)-1])
	office, err := parseTongOfficeLabel(label)
	if err != nil {
		return "", TongOfficeNone, err
	}
	return name, office, nil
}

// ParseTongKimCamp converts the source-table Phe column to the server camp ID.
func ParseTongKimCamp(value string) (TongKimCamp, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return TongKimCampUnspecified, nil
	case "t\u1ed1ng", "tong", "song", "1":
		return TongKimCampSong, nil
	case "kim", "jin", "2":
		return TongKimCampJin, nil
	default:
		return TongKimCampUnspecified, fmt.Errorf("unsupported Tong Kim camp %q", value)
	}
}

// FormatKinLeaderMetadata formats a Kin leader using the source-table syntax.
func FormatKinLeaderMetadata(name string, office TongOffice) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if office == TongOfficeNone {
			return "", nil
		}
		return "", errors.New("Kin leader name is required when a Tong office is set")
	}
	if office == TongOfficeNone {
		return name, nil
	}
	label, ok := tongOfficeLabel(office)
	if !ok {
		return "", fmt.Errorf("unsupported Tong office %d", office)
	}
	return fmt.Sprintf("%s (%s)", name, label), nil
}

// ValidateCatalog checks the cross-record organization and six-person team
// invariants. Catalogs created before these columns existed remain valid when
// every record leaves all organization fields empty.
func ValidateCatalog(records []Account) error {
	if len(records) == 0 {
		return fmt.Errorf("account catalog is empty")
	}

	hasOrganization := !characterOrganizationEmpty(records[0].CharacterData)
	hasHomeMap := characterHomeMapConfigured(records[0].CharacterData)
	for index, record := range records {
		if err := Validate(record); err != nil {
			return fmt.Errorf("record %d: %w", index+1, err)
		}
		if characterOrganizationEmpty(record.CharacterData) == hasOrganization {
			return fmt.Errorf("record %d mixes legacy and organization-aware character data", index+1)
		}
		if characterHomeMapConfigured(record.CharacterData) != hasHomeMap {
			return fmt.Errorf("record %d mixes home-map-aware and legacy character data", index+1)
		}
	}
	if !hasOrganization {
		return nil
	}
	if len(records)%6 != 0 {
		return fmt.Errorf("organization-aware catalog must contain complete six-person teams")
	}

	type kinAssignment struct {
		leader    string
		office    TongOffice
		assistant string
	}
	kinAssignments := make(map[string]kinAssignment)
	roles := make(map[string]Account, len(records))
	tongCamps := make(map[string]TongKimCamp)
	for index, record := range records {
		expectedSequence := uint16(index + 1)
		if record.Sequence != expectedSequence {
			return fmt.Errorf("record %d has STT %d; source order must be contiguous from 1", index+1, record.Sequence)
		}
		expectedTeam := uint16(index/6 + 1)
		expectedPosition := byte(index%6 + 1)
		if record.TeamNumber != expectedTeam || record.TeamPosition != expectedPosition {
			return fmt.Errorf("STT %d has team %d position %d; want team %d position %d",
				record.Sequence, record.TeamNumber, record.TeamPosition, expectedTeam, expectedPosition)
		}

		roleKey := strings.ToLower(record.RoleName)
		if _, exists := roles[roleKey]; exists {
			return fmt.Errorf("duplicate role %q in account catalog", record.RoleName)
		}
		roles[roleKey] = record

		tongKey := strings.ToLower(record.TongName)
		if existing, exists := tongCamps[tongKey]; exists && existing != record.TongKimCamp {
			return fmt.Errorf("Tong %q mixes Tong Kim camps %d and %d",
				record.TongName, existing, record.TongKimCamp)
		}
		tongCamps[tongKey] = record.TongKimCamp

		kinKey := organizationKey(record.TongName, record.KinName)
		assignment := kinAssignment{
			leader:    record.KinLeaderName,
			office:    record.KinLeaderOffice,
			assistant: record.KinAssistantName,
		}
		if existing, exists := kinAssignments[kinKey]; exists &&
			(!strings.EqualFold(existing.leader, assignment.leader) ||
				existing.office != assignment.office ||
				!strings.EqualFold(existing.assistant, assignment.assistant)) {
			return fmt.Errorf("Kin %q in Tong %q has inconsistent leader metadata", record.KinName, record.TongName)
		}
		kinAssignments[kinKey] = assignment
	}

	for start := 0; start < len(records); start += 6 {
		leader := records[start]
		for offset := 1; offset < 6; offset++ {
			member := records[start+offset]
			if member.TongName != leader.TongName || member.KinName != leader.KinName {
				return fmt.Errorf("team %d crosses Tong or Kin boundaries", leader.TeamNumber)
			}
			if member.HomeMapID != leader.HomeMapID ||
				!strings.EqualFold(member.HomeMapName, leader.HomeMapName) {
				return fmt.Errorf("team %d mixes home maps", leader.TeamNumber)
			}
		}
	}

	for key, assignment := range kinAssignments {
		leader, exists := roles[strings.ToLower(assignment.leader)]
		if !exists {
			return fmt.Errorf("Kin leader %q does not exist in the account catalog", assignment.leader)
		}
		if organizationKey(leader.TongName, leader.KinName) != key {
			return fmt.Errorf("Kin leader %q belongs to a different Tong or Kin", assignment.leader)
		}
		if !leader.IsTeamLeader() {
			return fmt.Errorf("Kin leader %q must be first in a team", assignment.leader)
		}
		// Cột tộc phó là tuỳ chọn để bảng cũ vẫn nạp được, nhưng khi có thì phải
		// trỏ đúng một người trong chính tộc đó và khác tộc trưởng: server từ
		// chối tự bổ nhiệm, và bổ nhiệm nhầm tộc là trao quyền cho người lạ.
		if assignment.assistant == "" {
			continue
		}
		assistant, exists := roles[strings.ToLower(assignment.assistant)]
		if !exists {
			return fmt.Errorf("Kin assistant %q does not exist in the account catalog", assignment.assistant)
		}
		if organizationKey(assistant.TongName, assistant.KinName) != key {
			return fmt.Errorf("Kin assistant %q belongs to a different Tong or Kin", assignment.assistant)
		}
		if strings.EqualFold(assignment.assistant, assignment.leader) {
			return fmt.Errorf("Kin assistant %q must not be the Kin leader", assignment.assistant)
		}
	}
	return nil
}

func validateCharacterOrganization(data CharacterData) error {
	if err := validateHomeMap(data); err != nil {
		return err
	}
	if characterOrganizationEmpty(data) {
		return nil
	}
	if data.Sequence == 0 || data.TeamNumber == 0 || data.TeamPosition < 1 || data.TeamPosition > 6 {
		return fmt.Errorf("organization data requires STT, team number, and team position 1..6")
	}
	expectedTeam := (data.Sequence-1)/6 + 1
	expectedPosition := byte((data.Sequence-1)%6 + 1)
	if data.TeamNumber != expectedTeam || data.TeamPosition != expectedPosition {
		return fmt.Errorf("team %d position %d does not match STT %d", data.TeamNumber, data.TeamPosition, data.Sequence)
	}
	if err := validateOrganizationName("Tong", data.TongName); err != nil {
		return err
	}
	if err := validateOrganizationName("Kin", data.KinName); err != nil {
		return err
	}
	if err := validateOrganizationName("Kin leader", data.KinLeaderName); err != nil {
		return err
	}
	// Tộc phó là cột TUỲ CHỌN: bảng chưa có nó vẫn nạp được, chỉ là bot bỏ qua
	// bước bổ nhiệm. Có thì phải là tên hợp lệ.
	if strings.TrimSpace(data.KinAssistantName) != "" {
		if strings.IndexByte(data.KinAssistantName, 0) >= 0 {
			return fmt.Errorf("Kin assistant name contains a NUL byte")
		}
	}
	if data.KinLeaderOffice > TongOfficeMaster {
		return fmt.Errorf("invalid Tong office %d", data.KinLeaderOffice)
	}
	if data.TongKimCamp > TongKimCampJin {
		return fmt.Errorf("invalid Tong Kim camp %d", data.TongKimCamp)
	}
	return nil
}

func validateHomeMap(data CharacterData) error {
	configured := characterHomeMapConfigured(data)
	if !configured {
		return nil
	}
	name, ok := HomeMapName(data.HomeMapID)
	if !ok {
		return fmt.Errorf("unsupported home map ID %d", data.HomeMapID)
	}
	if strings.TrimSpace(data.HomeMapName) == "" {
		return fmt.Errorf("home map %d is missing its name", data.HomeMapID)
	}
	if !strings.EqualFold(strings.TrimSpace(data.HomeMapName), name) {
		return fmt.Errorf("home map %d must be named %q", data.HomeMapID, name)
	}
	return nil
}

func characterHomeMapConfigured(data CharacterData) bool {
	return data.HomeMapID != 0 || strings.TrimSpace(data.HomeMapName) != ""
}

func characterOrganizationEmpty(data CharacterData) bool {
	return data.Sequence == 0 && data.TeamNumber == 0 && data.TeamPosition == 0 &&
		strings.TrimSpace(data.TongName) == "" && data.TongKimCamp == TongKimCampUnspecified &&
		strings.TrimSpace(data.KinName) == "" &&
		strings.TrimSpace(data.KinLeaderName) == "" && data.KinLeaderOffice == TongOfficeNone &&
		strings.TrimSpace(data.KinAssistantName) == ""
}

func validateOrganizationName(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s name is required", field)
	}
	if strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("%s name contains a NUL byte", field)
	}
	return nil
}

func organizationKey(tong, kin string) string {
	return strings.ToLower(tong) + "\x00" + strings.ToLower(kin)
}

func parseTongOfficeLabel(value string) (TongOffice, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "tr\u01b0\u1edfng l\u00e3o", "elder":
		return TongOfficeElder, nil
	case "ph\u00f3 bang ch\u1ee7", "vice master":
		return TongOfficeViceMaster, nil
	case "bang ch\u1ee7", "master":
		return TongOfficeMaster, nil
	default:
		return TongOfficeNone, fmt.Errorf("unsupported Tong office %q", value)
	}
}

func tongOfficeLabel(office TongOffice) (string, bool) {
	switch office {
	case TongOfficeElder:
		return "Tr\u01b0\u1edfng l\u00e3o", true
	case TongOfficeViceMaster:
		return "Ph\u00f3 bang ch\u1ee7", true
	case TongOfficeMaster:
		return "Bang ch\u1ee7", true
	default:
		return "", false
	}
}

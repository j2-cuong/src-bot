// Package accounts loads and validates bot account definitions.
package accounts

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/rolename"
)

const (
	GenderMale   byte = 0
	GenderFemale byte = 1
)

// Account contains only the fields required to register an account and create
// its initial role. SourceLine points to the row in the source account file.
//
// Faction and Route drive the one-time character setup that runs right after
// the role is created: joining a sect and locking its skill branch. Both are
// optional; zero means the bot skips that step entirely. They are deliberately
// part of the character table rather than a process-wide setting, because they
// are per-character and cannot be changed once the server has accepted them.
type Account struct {
	SourceLine int
	Username   string
	Password   string
	CharacterData
}

var accountNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// LoadFile opens and parses an account data file.
func LoadFile(path string) ([]Account, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	accounts, parseErr := Parse(file)
	closeErr := file.Close()
	if parseErr != nil {
		return nil, fmt.Errorf("parse account data: %w", parseErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return accounts, nil
}

// Parse reads the pipe-delimited account and character table used by
// data_account/data.txt.
func Parse(reader io.Reader) ([]Account, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	result := make([]Account, 0)
	seenAccounts := make(map[string]int)
	seenRoles := make(map[string]int)
	columnsLayout := accountColumns{}
	hasLayout := false
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			return nil, fmt.Errorf("line %d: expected a pipe-delimited account row", lineNumber)
		}

		columns := splitTableRow(line)
		if detected, isHeader, err := detectAccountColumns(columns); isHeader {
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			columnsLayout = detected
			hasLayout = true
			continue
		}
		if !hasLayout {
			if len(columns) != 9 {
				return nil, fmt.Errorf("line %d: expected 9 columns, got %d", lineNumber, len(columns))
			}
			columnsLayout = accountColumns{
				sequence: -1, team: -1, tong: -1, tongKimCamp: -1,
				kin: -1, kinLeader: -1, kinAssistant: -1,
				username: 5, password: 6, role: 7, gender: 8, faction: -1, route: -1, homeMap: -1,
			}
			hasLayout = true
		}
		if !columnsLayout.fits(len(columns)) {
			return nil, fmt.Errorf("line %d: account row does not match the header", lineNumber)
		}

		gender, err := ParseGender(columns[columnsLayout.gender])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}
		account := Account{
			SourceLine: lineNumber,
			Username:   strings.ToLower(columns[columnsLayout.username]),
			Password:   columns[columnsLayout.password],
			CharacterData: CharacterData{
				RoleName: columns[columnsLayout.role],
				Gender:   gender,
			},
		}
		if columnsLayout.hasOrganizationColumns() {
			sequence, parseErr := parsePositiveUint16(columns[columnsLayout.sequence], "STT")
			if parseErr != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, parseErr)
			}
			team, parseErr := parsePositiveUint16(columns[columnsLayout.team], "Nh\u00f3m")
			if parseErr != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, parseErr)
			}
			expectedTeam := (sequence-1)/6 + 1
			if team != expectedTeam {
				return nil, fmt.Errorf("line %d: Nh\u00f3m %d does not match STT %d (want %d)",
					lineNumber, team, sequence, expectedTeam)
			}
			leaderName, leaderOffice, parseErr := ParseKinLeaderMetadata(columns[columnsLayout.kinLeader])
			if parseErr != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, parseErr)
			}
			account.Sequence = sequence
			account.TeamNumber = team
			account.TeamPosition = byte((sequence-1)%6 + 1)
			account.TongName = columns[columnsLayout.tong]
			if columnsLayout.tongKimCamp >= 0 && columnsLayout.tongKimCamp < len(columns) {
				account.TongKimCamp, parseErr = ParseTongKimCamp(columns[columnsLayout.tongKimCamp])
				if parseErr != nil {
					return nil, fmt.Errorf("line %d: %w", lineNumber, parseErr)
				}
			}
			account.KinName = columns[columnsLayout.kin]
			account.KinLeaderName = leaderName
			account.KinLeaderOffice = leaderOffice
			// Tộc phó là cột tuỳ chọn: bảng chưa có nó vẫn nạp bình thường, bot
			// chỉ bỏ qua bước bổ nhiệm.
			if columnsLayout.kinAssistant >= 0 && columnsLayout.kinAssistant < len(columns) {
				account.KinAssistantName = strings.TrimSpace(columns[columnsLayout.kinAssistant])
			}
		}
		// Môn phái và hệ phái là cột TUỲ CHỌN: bảng cũ không có chúng vẫn nạp
		// được, chỉ là bot bỏ qua phần khởi tạo nhân vật.
		if columnsLayout.faction >= 0 && columnsLayout.faction < len(columns) {
			account.Faction, err = gsfaction.Parse(columns[columnsLayout.faction])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, err)
			}
		}
		if columnsLayout.route >= 0 && columnsLayout.route < len(columns) {
			account.Route, err = gsfaction.ParseRoute(account.Faction, columns[columnsLayout.route])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, err)
			}
		}
		if columnsLayout.homeMap >= 0 && columnsLayout.homeMap < len(columns) {
			account.HomeMapID, account.HomeMapName, err = ParseHomeMap(columns[columnsLayout.homeMap])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", lineNumber, err)
			}
		}
		if err := Validate(account); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}

		accountKey := strings.ToLower(account.Username)
		if previousLine, exists := seenAccounts[accountKey]; exists {
			return nil, fmt.Errorf("line %d: duplicate account from line %d", lineNumber, previousLine)
		}
		roleKey := strings.ToLower(account.RoleName)
		if previousLine, exists := seenRoles[roleKey]; exists {
			return nil, fmt.Errorf("line %d: duplicate role from line %d", lineNumber, previousLine)
		}
		seenAccounts[accountKey] = lineNumber
		seenRoles[roleKey] = lineNumber
		result = append(result, account)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, errors.New("no account rows found")
	}
	if err := ValidateCatalog(result); err != nil {
		return nil, fmt.Errorf("validate account catalog: %w", err)
	}
	return result, nil
}

// accountColumns holds the column index of every recognised field. Optional
// fields keep -1 when the header does not declare them.
type accountColumns struct {
	sequence     int
	team         int
	tong         int
	tongKimCamp  int
	kin          int
	kinLeader    int
	kinAssistant int
	username     int
	password     int
	role         int
	gender       int
	faction      int
	route        int
	homeMap      int
}

func (columns accountColumns) fits(columnCount int) bool {
	indexes := []int{
		columns.sequence, columns.team, columns.tong, columns.tongKimCamp, columns.kin, columns.kinLeader,
		columns.kinAssistant,
		columns.username, columns.password, columns.role, columns.gender,
		columns.faction, columns.route, columns.homeMap,
	}
	for _, index := range indexes {
		if index >= columnCount {
			return false
		}
	}
	return true
}

func (columns accountColumns) hasOrganizationColumns() bool {
	return columns.sequence >= 0 && columns.team >= 0 && columns.tong >= 0 &&
		columns.kin >= 0 && columns.kinLeader >= 0
}

func detectAccountColumns(columns []string) (accountColumns, bool, error) {
	detected := accountColumns{
		sequence: -1, team: -1, tong: -1, tongKimCamp: -1, kin: -1, kinLeader: -1, kinAssistant: -1,
		username: -1, password: -1, role: -1, gender: -1, faction: -1, route: -1, homeMap: -1,
	}
	isHeader := false
	for index, value := range columns {
		switch canonicalColumnName(value) {
		case "sequence":
			detected.sequence = index
		case "team":
			detected.team = index
		case "tong":
			detected.tong = index
		case "tong_kim_camp":
			detected.tongKimCamp = index
		case "kin":
			detected.kin = index
		case "kin_leader":
			detected.kinLeader = index
		case "kin_assistant":
			detected.kinAssistant = index
		case "username":
			detected.username = index
			isHeader = true
		case "password":
			detected.password = index
			isHeader = true
		case "role":
			detected.role = index
		case "gender":
			detected.gender = index
		case "faction":
			detected.faction = index
		case "route":
			detected.route = index
		case "home_map":
			detected.homeMap = index
		}
	}
	if !isHeader {
		return accountColumns{}, false, nil
	}
	if detected.username < 0 || detected.password < 0 || detected.role < 0 || detected.gender < 0 {
		return accountColumns{}, true, errors.New("header must contain Username, Password, role name, and gender columns")
	}
	if (detected.kin >= 0 || detected.kinLeader >= 0) && !detected.hasOrganizationColumns() {
		return accountColumns{}, true, errors.New("organization header must contain STT, Nh\u00f3m, Bang h\u1ed9i, Gia T\u1ed9c, and T\u1ed9c tr\u01b0\u1edfng columns")
	}
	return detected, true, nil
}

func canonicalColumnName(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "stt", "sequence":
		return "sequence"
	case "nhom", "nh\u00f3m", "team", "group":
		return "team"
	case "bang hoi", "bang h\u1ed9i", "tong", "guild":
		return "tong"
	case "phe", "ph\u00eda", "tong kim camp", "battle camp":
		return "tong_kim_camp"
	case "gia toc", "gia t\u1ed9c", "kin", "clan":
		return "kin"
	case "toc truong", "t\u1ed9c tr\u01b0\u1edfng", "kin leader", "clan leader":
		return "kin_leader"
	case "toc pho", "t\u1ed9c ph\u00f3", "kin assistant", "clan assistant":
		return "kin_assistant"
	case "username":
		return "username"
	case "password":
		return "password"
	case "role", "role name", "ten nhan vat", "t\u00ean nh\u00e2n v\u1eadt":
		return "role"
	case "gender", "gioi tinh", "gi\u1edbi t\u00ednh":
		return "gender"
	case "faction", "mon phai", "m\u00f4n ph\u00e1i":
		return "faction"
	case "route", "he phai", "h\u1ec7 ph\u00e1i":
		return "route"
	case "khu vuc thuong tru", "khu v\u1ef1c th\u01b0\u1eddng tr\u00fa", "home map", "residence":
		return "home_map"
	default:
		return ""
	}
}

func parsePositiveUint16(value, field string) (uint16, error) {
	parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 16)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("%s must be an integer from 1 to 65535", field)
	}
	return uint16(parsed), nil
}

// ParseGender converts supported data-file gender values to protocol values.
func ParseGender(value string) (byte, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "nam", "male", "0":
		return GenderMale, nil
	case "n\u1eef", "nu", "female", "1":
		return GenderFemale, nil
	default:
		return 0, fmt.Errorf("unsupported gender %q", value)
	}
}

// GenderName returns the stable English log name for a gender value.
func GenderName(gender byte) string {
	if gender == GenderFemale {
		return "female"
	}
	return "male"
}

// Validate checks credentials and initial role fields accepted by the bot flow.
func Validate(account Account) error {
	if err := ValidateCredentials(account.Username, account.Password); err != nil {
		return err
	}
	if err := rolename.ValidateCreate(account.RoleName); err != nil {
		return fmt.Errorf("invalid role name %q for account %q: %w",
			account.RoleName, account.Username, err)
	}
	if account.Gender > GenderFemale {
		return fmt.Errorf("invalid gender %d for account %q", account.Gender, account.Username)
	}
	if err := validateCharacterOrganization(account.CharacterData); err != nil {
		return fmt.Errorf("account %q: %w", account.Username, err)
	}
	return ValidateFaction(account)
}

// ValidateFaction rejects a sect/branch pair the server would never accept.
//
// This has to fail at load time, not at run time: joining a sect and locking a
// skill branch are both one-way on the server, so a female character configured
// for Thiếu Lâm must be caught before the bot ever logs in.
func ValidateFaction(account Account) error {
	if account.Faction == 0 && account.Route == 0 {
		return nil
	}
	if account.Faction == 0 {
		return fmt.Errorf("account %q sets a branch without a sect", account.Username)
	}
	if account.Route == 0 {
		return fmt.Errorf("account %q sets a sect without a branch", account.Username)
	}
	if err := gsfaction.Validate(account.Faction, account.Route, account.Gender); err != nil {
		return fmt.Errorf("account %q: %w", account.Username, err)
	}
	return nil
}

// ValidateCredentials checks only the fields required for registration and
// login. It is useful when role creation is not configured for an old account.
func ValidateCredentials(username, password string) error {
	if len(username) < 6 || len(username) > 16 || !accountNamePattern.MatchString(username) {
		return fmt.Errorf("invalid username %q", username)
	}
	passwordLength := utf8.RuneCountInString(password)
	if passwordLength < 6 || passwordLength > 36 {
		return fmt.Errorf("password length for account %q must be 6..36", username)
	}
	return nil
}

func splitTableRow(line string) []string {
	parts := strings.Split(line, "|")
	if len(parts) >= 2 && strings.TrimSpace(parts[0]) == "" {
		parts = parts[1:]
	}
	if len(parts) >= 1 && strings.TrimSpace(parts[len(parts)-1]) == "" {
		parts = parts[:len(parts)-1]
	}
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	return parts
}

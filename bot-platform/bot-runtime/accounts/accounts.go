// Package accounts loads and validates bot account definitions.
package accounts

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	GenderMale   byte = 0
	GenderFemale byte = 1
)

// Account contains only the fields required to register an account and create
// its initial role. SourceLine points to the row in the source account file.
type Account struct {
	SourceLine int
	Username   string
	Password   string
	RoleName   string
	Gender     byte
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

// Parse reads the pipe-delimited account table used by data_account/data.txt.
// Columns unrelated to registration and role creation are intentionally ignored.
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
			columnsLayout = accountColumns{username: 5, password: 6, role: 7, gender: 8}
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
			RoleName:   columns[columnsLayout.role],
			Gender:     gender,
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
	return result, nil
}

type accountColumns struct {
	username int
	password int
	role     int
	gender   int
}

func (columns accountColumns) fits(columnCount int) bool {
	return columns.username < columnCount && columns.password < columnCount &&
		columns.role < columnCount && columns.gender < columnCount
}

func detectAccountColumns(columns []string) (accountColumns, bool, error) {
	detected := accountColumns{username: -1, password: -1, role: -1, gender: -1}
	isHeader := false
	for index, value := range columns {
		switch canonicalColumnName(value) {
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
		}
	}
	if !isHeader {
		return accountColumns{}, false, nil
	}
	if detected.username < 0 || detected.password < 0 || detected.role < 0 || detected.gender < 0 {
		return accountColumns{}, true, errors.New("header must contain Username, Password, role name, and gender columns")
	}
	return detected, true, nil
}

func canonicalColumnName(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "username":
		return "username"
	case "password":
		return "password"
	case "role", "role name", "ten nhan vat", "t\u00ean nh\u00e2n v\u1eadt":
		return "role"
	case "gender", "gioi tinh", "gi\u1edbi t\u00ednh":
		return "gender"
	default:
		return ""
	}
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
	if len(account.RoleName) < 1 || len(account.RoleName) > 31 || strings.IndexByte(account.RoleName, 0) >= 0 {
		return fmt.Errorf("role name for account %q must be 1..31 bytes", account.Username)
	}
	if account.Gender > GenderFemale {
		return fmt.Errorf("invalid gender %d for account %q", account.Gender, account.Username)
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

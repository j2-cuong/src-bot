// Package gamestate lưu state lâu dài của bot vào MySQL, chung cụm DB với
// GameServer (đọc connection từ key [WebjxDatabase] của GS1servercfg.ini).
//
// Toàn bộ ghi đi qua một persistence queue: không drop yêu cầu, retry khi MySQL
// lỗi, mọi câu lệnh idempotent (upsert theo dedup key) để retry không sinh bản
// ghi trùng. Đọc thì luôn đi qua RAM cache nạp lúc khởi động.
package gamestate

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// iniFile là kết quả parse một file INI đơn giản: section → key → value.
// Không hỗ trợ lồng section; giá trị giữ nguyên dạng chuỗi, đã trim space.
type iniFile map[string]map[string]string

// parseINI đọc một file INI. Bộ mã không quan trọng cho các key cần dùng
// ([WebjxDatabase] thuần ASCII), nên đọc theo dòng và cắt tại '#'/';'.
func parseINI(path string) (iniFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open ini %q: %w", path, err)
	}
	defer file.Close()

	result := make(iniFile)
	section := ""
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimFunc(scanner.Text(), func(r rune) bool {
			return r == '\r' || r == '\ufeff'
		}))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			if _, ok := result[section]; !ok {
				result[section] = make(map[string]string)
			}
			continue
		}
		if section == "" {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		result[section][strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan ini %q: %w", path, err)
	}
	return result, nil
}

// webjxDatabaseSection là section chứa connection MySQL mà GameServer dùng để
// đồng bộ với bot. Chỉnh tên section ở một chỗ duy nhất này.
const webjxDatabaseSection = "WebjxDatabase"

// SourceConfig là thông tin connection MySQL đọc từ GS1servercfg.ini.
type SourceConfig struct {
	Server   string
	Port     uint16
	UserName string
	Password string
	// Database là DB mặc định của GS (jxaccount) — bot KHÔNG ghi vào DB này,
	// chỉ dùng thông tin host/port/user/pass để tạo DB state riêng.
	Database string
	// SourcePath là đường dẫn file ini mà config được đọc ra (để log/đối soát).
	SourcePath string
}

// readWebjxDatabase trích [WebjxDatabase] từ một file INI đã parse.
func readWebjxDatabase(parsed iniFile, sourcePath string) (SourceConfig, error) {
	section, ok := parsed[webjxDatabaseSection]
	if !ok {
		return SourceConfig{}, fmt.Errorf("ini %q has no [%s] section", sourcePath, webjxDatabaseSection)
	}
	pick := func(key string) (string, error) {
		value := strings.TrimSpace(section[key])
		if value == "" {
			return "", fmt.Errorf("ini %q [%s] missing key %s", sourcePath, webjxDatabaseSection, key)
		}
		return value, nil
	}
	server, err := pick("Server")
	if err != nil {
		return SourceConfig{}, err
	}
	portText, err := pick("Port")
	if err != nil {
		return SourceConfig{}, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return SourceConfig{}, fmt.Errorf("ini %q [%s] Port %q is not a number: %w",
			sourcePath, webjxDatabaseSection, portText, err)
	}
	user, err := pick("UserName")
	if err != nil {
		return SourceConfig{}, err
	}
	password, err := pick("Password")
	if err != nil {
		return SourceConfig{}, err
	}
	database, err := pick("Database")
	if err != nil {
		return SourceConfig{}, err
	}
	return SourceConfig{
		Server:     server,
		Port:       uint16(port),
		UserName:   user,
		Password:   password,
		Database:   database,
		SourcePath: sourcePath,
	}, nil
}

// ReadSourceConfig đọc [WebjxDatabase] từ đường dẫn file ini của GameServer.
func ReadSourceConfig(path string) (SourceConfig, error) {
	parsed, err := parseINI(path)
	if err != nil {
		return SourceConfig{}, err
	}
	return readWebjxDatabase(parsed, path)
}

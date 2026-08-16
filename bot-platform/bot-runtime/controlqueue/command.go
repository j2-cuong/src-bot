// Package controlqueue reads credential-free commands emitted by GameServer Lua.
package controlqueue

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	VersionV1          = "v1"
	VersionV2          = "v2"
	ActionLogin        = "LOGIN" // Backward-compatible role-or-username selector.
	ActionLoginAccount = "LOGIN_ACCOUNT"
	ActionLoginRole    = "LOGIN_ROLE"
	ActionLoginBatch   = "LOGIN_BATCH"
	// ActionLoginTeams gọi theo ĐƠN VỊ PT: target là số PT, mỗi PT sáu người.
	//
	// Tách khỏi ActionLoginBatch vì ý nghĩa khác hẳn: batch 100 cắt PT thứ 17
	// còn dở bốn người, và bốn người lẻ đó không bao giờ ghép đủ đội để lập
	// tộc hay đi đánh nhau. Gọi theo PT thì mọi bot online đều thuộc PT đủ sáu.
	ActionLoginTeams = "LOGIN_TEAMS"
	// ActionLoginLeaderTeams gọi trọn vẹn PT của mọi Tộc trưởng và Bang chủ
	// trong catalog, dùng để test tính năng bang hội/gia tộc. Target cố định
	// là "ALL": đội nào có ít nhất một thành viên là tộc trưởng hoặc bang chủ
	// thì cả sáu người của PT đó được gọi lên.
	ActionLoginLeaderTeams = "LOGIN_LEADER_TEAMS"
	// ActionTeamDismiss giải tán một PT nghi thức lập tộc/bang đang hoạt động.
	// Target có dạng "KIN:<tên tộc>" hoặc "TONG:<tên bang>".
	ActionTeamDismiss = "TEAM_DISMISS"
	// ActionRallyStart / ActionRallyStop bật và tắt chế độ tập kết PK.
	//
	// Đây KHÔNG phải lệnh đăng nhập: nó chỉ tác động lên các phiên ĐANG SỐNG,
	// dịch chuyển nhân vật sang bản đồ chiến trường như một cú phù. Không phiên
	// nào bị ngắt kết nối rồi nối lại.
	ActionRallyStart = "RALLY_START"
	ActionRallyStop  = "RALLY_STOP"
	// ActionBuyMantle runs only against the online roster frozen by the Go
	// runtime. The wealth ladder barrier is completed on the server before this
	// v2 command is emitted, and RunID/LadderEpoch bind every later receipt.
	ActionBuyMantle = "BUY_MANTLE"

	// LoginBatchAll là target đặc biệt của ActionLoginBatch: gọi TOÀN BỘ tài
	// khoản trong catalog, không giới hạn ở một mốc cố định.
	LoginBatchAll = "ALL"

	// RallyTargetHanThuy là chiến trường PK duy nhất đang hỗ trợ: Hán Thủy Cổ
	// Độ, map 88 (setting/domainbattle/domainsetting.txt dòng DomainId 14).
	RallyTargetHanThuy = "HANTHUY"
	MantleTargetOnline = "ONLINE"

	MaxTargetBytes = 31
)

// loginTeamCounts là các mốc số PT được phép, ngoài LoginBatchAll.
var loginTeamCounts = map[string]struct{}{
	"10": {}, "20": {}, "30": {}, "50": {}, "60": {}, "70": {}, "80": {},
	"90": {}, "100": {}, "110": {}, "120": {}, "130": {}, "140": {}, "150": {}, "160": {},
}

// rallyTargets là các chiến trường PK hợp lệ.
var rallyTargets = map[string]struct{}{
	RallyTargetHanThuy: {},
}

// loginBatchSizes là các mốc số lượng cố định được phép cho LOGIN_BATCH,
// ngoài LoginBatchAll. Danh sách trắng thay vì một khoảng số: một giá trị tuỳ
// ý từ Thẻ Admin không nên gọi lên một số bot bất kỳ ngoài dự kiến.
var loginBatchSizes = map[string]struct{}{
	"10": {}, "20": {}, "60": {}, "100": {}, "120": {}, "200": {},
	"240": {}, "300": {}, "480": {}, "960": {},
}

var (
	queueFilePattern = regexp.MustCompile(`^commands_gs_([1-9][0-9]*)\.tsv$`)
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
)

// Command is a request from an authenticated in-game administrator. It never
// contains a password; the consumer resolves credentials from its private
// account store. Target is a username, role name, or batch size depending on
// Action.
type Command struct {
	Version      string
	RequestID    string
	Action       string
	Target       string
	AdminAccount string
	AdminRole    string
	ServerID     int
	IssuedAtUnix int64
	RunID        string
	LadderEpoch  uint64

	SourceFile   string
	SourceOffset int64
}

// ParseLine parses one complete TSV command line without its line ending.
func ParseLine(line string) (Command, error) {
	if line == "" {
		return Command{}, errors.New("empty command line")
	}
	if strings.ContainsAny(line, "\r\n\x00") {
		return Command{}, errors.New("command line contains a forbidden control byte")
	}

	fields := strings.Split(line, "\t")
	version := fields[0]
	switch version {
	case VersionV1:
		if len(fields) != 8 {
			return Command{}, fmt.Errorf("expected 8 TSV fields for v1, got %d", len(fields))
		}
	case VersionV2:
		if len(fields) != 10 {
			return Command{}, fmt.Errorf("expected 10 TSV fields for v2, got %d", len(fields))
		}
	default:
		return Command{}, fmt.Errorf("unsupported command version %q", version)
	}
	if err := validateRequestID(fields[1]); err != nil {
		return Command{}, err
	}
	switch fields[2] {
	case ActionLogin, ActionLoginAccount, ActionLoginRole:
		if err := validateTextField("target", fields[3], 1, MaxTargetBytes); err != nil {
			return Command{}, err
		}
	case ActionLoginBatch:
		if _, ok := loginBatchSizes[fields[3]]; !ok && fields[3] != LoginBatchAll {
			return Command{}, fmt.Errorf("batch target must be 10, 20, 60, 100, 120, 200, 240, 300, 480, 960, or %s", LoginBatchAll)
		}
	case ActionLoginTeams:
		if _, ok := loginTeamCounts[fields[3]]; !ok && fields[3] != LoginBatchAll {
			return Command{}, fmt.Errorf("team target must be 10, 20, 30, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140, 150, 160, or %s", LoginBatchAll)
		}
	case ActionLoginLeaderTeams:
		if fields[3] != LoginBatchAll {
			return Command{}, fmt.Errorf("leader-team target must be %s", LoginBatchAll)
		}
	case ActionRallyStart, ActionRallyStop:
		if _, ok := rallyTargets[fields[3]]; !ok {
			return Command{}, fmt.Errorf("rally target must be %s", RallyTargetHanThuy)
		}
	case ActionTeamDismiss:
		if err := validateTextField("target", fields[3], 1, MaxTargetBytes); err != nil {
			return Command{}, err
		}
	case ActionBuyMantle:
		if version != VersionV2 {
			return Command{}, errors.New("BUY_MANTLE requires command schema v2")
		}
		if fields[3] != MantleTargetOnline {
			return Command{}, fmt.Errorf("mantle target must be %s", MantleTargetOnline)
		}
	default:
		return Command{}, fmt.Errorf("unsupported command action %q", fields[2])
	}
	if err := validateTextField("admin account", fields[4], 1, 64); err != nil {
		return Command{}, err
	}
	if err := validateTextField("admin role", fields[5], 1, 64); err != nil {
		return Command{}, err
	}

	serverID, err := strconv.Atoi(fields[6])
	if err != nil || serverID < 1 {
		return Command{}, fmt.Errorf("invalid server id %q", fields[6])
	}
	issuedAt, err := strconv.ParseInt(fields[7], 10, 64)
	if err != nil || issuedAt < 1 {
		return Command{}, fmt.Errorf("invalid issued-at value %q", fields[7])
	}

	command := Command{
		Version:      version,
		RequestID:    fields[1],
		Action:       fields[2],
		Target:       fields[3],
		AdminAccount: fields[4],
		AdminRole:    fields[5],
		ServerID:     serverID,
		IssuedAtUnix: issuedAt,
	}
	if version == VersionV2 {
		if err := validateRequestID(fields[8]); err != nil {
			return Command{}, fmt.Errorf("invalid run id: %w", err)
		}
		ladderEpoch, parseErr := strconv.ParseUint(fields[9], 10, 64)
		if parseErr != nil || ladderEpoch == 0 {
			return Command{}, fmt.Errorf("invalid ladder epoch %q", fields[9])
		}
		command.RunID = fields[8]
		command.LadderEpoch = ladderEpoch
	}
	return command, nil
}

// QueueFileServerID validates a per-GameServer queue filename and returns its ID.
func QueueFileServerID(name string) (int, bool) {
	match := queueFilePattern.FindStringSubmatch(filepath.Base(name))
	if match == nil {
		return 0, false
	}
	serverID, err := strconv.Atoi(match[1])
	return serverID, err == nil && serverID > 0
}

func validateRequestID(value string) error {
	if len(value) < 1 || len(value) > 128 || !requestIDPattern.MatchString(value) {
		return fmt.Errorf("invalid request id %q", value)
	}
	return nil
}

func validateTextField(name, value string, minimum, maximum int) error {
	if len(value) < minimum || len(value) > maximum {
		return fmt.Errorf("%s must be %d..%d bytes", name, minimum, maximum)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("%s has leading or trailing whitespace", name)
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 0x20 || value[index] == 0x7f {
			return fmt.Errorf("%s contains a forbidden control byte", name)
		}
	}
	return nil
}

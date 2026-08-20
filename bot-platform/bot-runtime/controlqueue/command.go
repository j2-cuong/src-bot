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
	// ActionLoginLeaderTeam gọi trọn vẹn MỘT PT theo tên ĐỘI TRƯỞNG mà admin
	// điền. Target là tên nhân vật đội trưởng; phía xử lý tự tra data lấy số
	// PT rồi gọi tất cả thành viên của PT đó (bot đang online sẽ bị bỏ qua).
	ActionLoginLeaderTeam = "LOGIN_LEADER_TEAM"
	// ActionLoginMore gọi THÊM bot: target là số lượng cần gọi thêm, và chỉ
	// những nhân vật ĐANG OFFLINE trong data mới được chọn — thành viên đang
	// online không bị đếm vào lần gọi này.
	ActionLoginMore = "LOGIN_MORE"
	// ActionKinInviteRole bảo tộc trưởng của một tộc mời MỘT nhân vật cụ thể vào
	// tộc, kể cả nhân vật KHÔNG nằm trong catalog bot.
	//
	// Vì sao cần một lệnh riêng: vòng mời tự động chỉ duyệt kin.spec.MemberNames,
	// tức đúng những vai có trong data bot. Một nhân vật do người thật tạo qua
	// client không nằm trong danh sách đó nên KHÔNG BAO GIỜ có lời mời nào được
	// dựng cho nó — không phải lỗi cơ chế mời, mà là nó chưa từng được nhắm tới.
	// Lệnh này là đường để kiểm chứng chính cơ chế đó bằng một nhân vật thật.
	//
	// Target có dạng "<nPlayerId>:<tên tộc>". PlayerID là bắt buộc vì
	// Kin:InviteAdd_GS1 đối chiếu KGCPlayer.GetPlayerName(nPlayerId) với tên
	// người được mời rồi mới định tuyến qua GlobalExcute.
	ActionKinInviteRole = "KIN_INVITE_ROLE"
	// ActionKinStatus kiểm tra trạng thái tộc/bang và ghi log
	// statusKinServer.txt: tộc chưa lập, bot chưa vào tộc, tộc chưa vào bang —
	// chỉ tính với các nhân vật đang online. Target cố định là "ALL".
	ActionKinStatus = "KIN_STATUS"
	// ActionTeamDismiss giải tán một PT nghi thức lập tộc/bang đang hoạt động.
	// Target có dạng "KIN:<tên tộc>" hoặc "TONG:<tên bang>".
	ActionTeamDismiss = "TEAM_DISMISS"
	// ActionRallyStart / ActionRallyStop bật và tắt chế độ tập kết PK.
	//
	// Đây KHÔNG phải lệnh đăng nhập: nó chỉ tác động lên các phiên ĐANG SỐNG,
	// dịch chuyển nhân vật sang bản đồ chiến trường như một cú phù. Không phiên
	// nào bị ngắt kết nối rồi nối lại.
	ActionRallyStart    = "RALLY_START"
	ActionRallyStop     = "RALLY_STOP"
	ActionWorldBossTest = "WORLD_BOSS_TEST"
	// ActionBuyMantle runs only against the online roster frozen by the Go
	// runtime. The wealth ladder barrier is completed on the server before this
	// v2 command is emitted, and RunID/LadderEpoch bind every later receipt.
	ActionBuyMantle = "BUY_MANTLE"

	// LoginBatchAll là target đặc biệt của ActionLoginBatch: gọi TOÀN BỘ tài
	// khoản trong catalog, không giới hạn ở một mốc cố định.
	LoginBatchAll = "ALL"

	// RallyTargetHanThuy là chiến trường PK duy nhất đang hỗ trợ: Hán Thủy Cổ
	// Độ, map 88 (setting/domainbattle/domainsetting.txt dòng DomainId 14).
	RallyTargetHanThuy          = "HANTHUY"
	WorldBossTestTruongThienDuc = "TRUONG_THIEN_DUC"
	MantleTargetOnline          = "ONLINE"

	MaxTargetBytes = 31

	// MaxLoginMore là trần của một lần "gọi thêm bot". Bằng đúng số vai lớn nhất
	// mà data đang có, nên nó không cắt một yêu cầu hợp lệ, chỉ chặn số rác.
	MaxLoginMore = 960

	// MaxLoginBatch và MaxLoginTeams là trần của hai lệnh gọi theo SỐ ĐIỀN.
	//
	// Cùng lý do với MaxLoginMore: chốt ở đây chỉ chặn số rác, còn trần thật là
	// giấy phép. 960 vai = 160 PT x 6 người, đúng hình dạng catalog hiện tại.
	MaxLoginBatch = 960
	MaxLoginTeams = 160

	// MaxInviteTargetBytes là trần riêng của KIN_INVITE_ROLE, nơi target gói cả
	// PlayerID lẫn tên tộc.
	MaxInviteTargetBytes = 96
)

// rallyTargets là các chiến trường PK hợp lệ.
var rallyTargets = map[string]struct{}{
	RallyTargetHanThuy: {},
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
		// Số lượng do admin gõ tay kể từ 19/08/2026, không còn danh sách trắng.
		//
		// Yêu cầu vận hành là "gọi theo PT và số lượng (dạng điền số)". Khoảng
		// đóng 1..MaxLoginBatch an toàn ngang danh sách trắng cũ: phía Go làm
		// tròn LÊN tới bội của sáu rồi vẫn phải qua trần bot của giấy phép, còn
		// chốt ở đây chỉ để một dòng TSV hỏng không gọi lên vài nghìn phiên.
		if fields[3] != LoginBatchAll {
			count, err := strconv.Atoi(fields[3])
			if err != nil || count < 1 || count > MaxLoginBatch {
				return Command{}, fmt.Errorf("batch target must be 1..%d or %s",
					MaxLoginBatch, LoginBatchAll)
			}
		}
	case ActionLoginTeams:
		if fields[3] != LoginBatchAll {
			teams, err := strconv.Atoi(fields[3])
			if err != nil || teams < 1 || teams > MaxLoginTeams {
				return Command{}, fmt.Errorf("team target must be 1..%d or %s",
					MaxLoginTeams, LoginBatchAll)
			}
		}
	case ActionLoginLeaderTeams:
		if fields[3] != LoginBatchAll {
			return Command{}, fmt.Errorf("leader-team target must be %s", LoginBatchAll)
		}
	case ActionLoginLeaderTeam:
		if err := validateTextField("target", fields[3], 1, MaxTargetBytes); err != nil {
			return Command{}, err
		}
	case ActionLoginMore:
		// Số lượng do admin gõ tay, nên đây là chỗ DUY NHẤT kiểm nó.
		//
		// Không dùng danh sách trắng như LOGIN_BATCH: yêu cầu là "cho phép điền số
		// lượng", và một khoảng đóng 1..MaxLoginMore an toàn ngang danh sách trắng
		// vì trần bot của giấy phép vẫn chặn lần nữa ở phía dưới. Chặn ở đây là để
		// một dòng TSV hỏng không biến thành một lần gọi vài nghìn phiên.
		count, err := strconv.Atoi(fields[3])
		if err != nil || count < 1 || count > MaxLoginMore {
			return Command{}, fmt.Errorf("login-more target must be 1..%d", MaxLoginMore)
		}
	case ActionKinInviteRole:
		// Trần rộng hơn MaxTargetBytes vì target ở đây gói HAI giá trị, và tên tộc
		// tiếng Việt tốn 2-3 byte mỗi ký tự có dấu.
		if err := validateTextField("target", fields[3], 3, MaxInviteTargetBytes); err != nil {
			return Command{}, err
		}
		if _, _, err := ParseKinInviteTarget(fields[3]); err != nil {
			return Command{}, err
		}
	case ActionKinStatus:
		if fields[3] != LoginBatchAll {
			return Command{}, fmt.Errorf("kin-status target must be %s", LoginBatchAll)
		}
	case ActionRallyStart, ActionRallyStop:
		if _, ok := rallyTargets[fields[3]]; !ok {
			return Command{}, fmt.Errorf("rally target must be %s", RallyTargetHanThuy)
		}
	case ActionWorldBossTest:
		if fields[3] != WorldBossTestTruongThienDuc {
			return Command{}, fmt.Errorf("world-boss test target must be %s", WorldBossTestTruongThienDuc)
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

// ParseKinInviteTarget tách target "<nPlayerId>:<tên tộc>" của ActionKinInviteRole.
//
// Cắt ở dấu hai chấm ĐẦU TIÊN: tên tộc có thể chứa dấu hai chấm, PlayerID thì
// không bao giờ.
func ParseKinInviteTarget(target string) (uint32, string, error) {
	head, kinName, found := strings.Cut(strings.TrimSpace(target), ":")
	if !found {
		return 0, "", fmt.Errorf("kin-invite target must be \"<playerId>:<kinName>\"")
	}
	playerID, err := strconv.ParseUint(strings.TrimSpace(head), 10, 32)
	if err != nil || playerID == 0 {
		return 0, "", fmt.Errorf("invalid kin-invite player id %q", head)
	}
	kinName = strings.TrimSpace(kinName)
	if kinName == "" || len(kinName) > 64 {
		return 0, "", fmt.Errorf("invalid kin-invite kin name %q", kinName)
	}
	return uint32(playerID), kinName, nil
}

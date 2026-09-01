package organization

import (
	"math"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// Snapshot là ảnh chụp trạng thái một phiên bot tại một nhịp Tick.
//
// Mọi trường đều là thứ SERVER đã nói, không phải suy diễn từ cấu hình. Đây là
// nguyên tắc chi phối cả package: cấu hình nói bot NÊN ở đâu, snapshot nói nó
// ĐANG ở đâu, và mọi quyết định chỉ được dựa vào cái sau.
type Snapshot struct {
	// Generation tăng mỗi lần phiên kết nối lại. Mọi hành động đã cấp cho
	// generation cũ đều hết hiệu lực.
	Generation uint64

	PlayerID  gsscript.PlayerID
	SelfNpcID uint32

	MapTemplateID int32
	SubWorldID    int32
	X             int32
	Y             int32
	HasPosition   bool

	Level byte
	Camp  gsscript.Camp
	Cash  uint32
	// HasCash phân biệt "chưa biết tiền" với "biết là 0".
	HasCash bool

	TeamID       uint32
	TeamLeaderID gsscript.PlayerID
	TeamMembers  []string
	// TeamKnown distinguishes authoritative TeamID=0 from login-time zero state.
	TeamKnown bool

	// Kin là KINSTATE của chính bot; KinID = 0 nghĩa là chưa có tộc.
	Kin      gskin.State
	KinKnown bool
	// KinRoster là BASEINFO gần nhất, nil khi chưa xin được.
	KinRoster         *gskin.BaseInfo
	KinRosterRevision uint64
	// TongBase và TongKins chỉ có ở nhân vật đang thuộc một bang.
	TongBase         *gstong.BaseInfo
	TongBaseRevision uint64
	TongKins         *gstong.AllKinInfo

	// MoverBusy cho biết bot đang đi dở một chặng.
	MoverBusy bool
}

// roleState là những gì coordinator nhớ về một nhân vật giữa các nhịp.
type roleState struct {
	info     RoleInfo
	snapshot Snapshot
	seenAt   time.Time
	online   bool
	// friendReadyAt is the first tick with a valid PlayerID for this generation.
	// Relation data can lag behind game entry, so friendship waits briefly.
	friendReadyAt time.Time

	// pendingKinInvite / pendingTongInvite là lời mời đã được kiểm và đang chờ
	// phiên tương ứng gửi câu trả lời.
	pendingKinInvite  *kinInvite
	pendingTongInvite *tongInvite

	// partyHandover là lời xin nhường PT đã giao cho vai này (đội trưởng).
	partyHandover *PartyHandoverRequest

	// logoffReason khác rỗng nghĩa là nhân vật này đã được yêu cầu thoát game.
	// Xem Coordinator.RequestLogoff.
	logoffReason string

	// admission là LỜI XIN VÀO TỘC do CHÍNH THÀNH VIÊN sở hữu.
	//
	// Đảo chiều so với bản trước: tộc trưởng thôi đi QUÉT mọi thành viên mỗi
	// SyncTimeout, thay vào đó thành viên nào online thì tự phát một lời xin và
	// tộc trưởng chỉ thực thi. Vì Coordinator dùng chung cho cả tiến trình nên
	// tín hiệu member -> leader KHÔNG tốn một gói nào; gói duy nhất đi ra vẫn là
	// lời mời thật của tộc trưởng.
	admission kinAdmissionRequest

	// lastAction chặn việc cấp hai việc liên tiếp quá gần nhau cho cùng một
	// nhân vật.
	lastAction time.Time

	// pendingLeaveTeam là cờ do admin đặt (qua Thẻ Admin): nhân vật này phải rời
	// PT hiện tại ngay nhịp sau. Tách khỏi FSM tộc/bang vì đây là lệnh thủ công,
	// không phải bước trong luồng tự động.
	pendingLeaveTeam bool

	// pendingTeamDismissID targets one concrete server team. Keeping the ID avoids
	// making a bot leave a different party if its team changes before the next tick.
	pendingTeamDismissID uint32
}

// kinInvite là một lời mời vào tộc đã qua kiểm chứng.
type kinInvite struct {
	KinID       gsscript.KinID
	InviterID   gsscript.KinMemberID
	KinName     string
	InviterName string
	ReceivedAt  time.Time
	Generation  uint64
}

// tongInvite là một lời mời tộc vào bang đã qua kiểm chứng.
type tongInvite struct {
	InviterPlayerID gsscript.PlayerID
	TongName        string
	InviterName     string
	ReceivedAt      time.Time
	Generation      uint64
}

// eligibleForKinCreate cho biết nhân vật này đủ điều kiện đứng trong PT lập tộc.
//
// Bốn hàng rào đều là của SERVER ($GS\script\kin\kinnpc.lua:18), không phải quy
// ước của bot: chưa có tộc, đủ cấp, có phe, và biết PlayerID để mời vào đội.
func (state *roleState) eligibleForKinCreate(config Config) bool {
	return state.online &&
		state.snapshot.PlayerID != 0 &&
		state.snapshot.Kin.KinID == 0 &&
		state.snapshot.Level >= config.KinCreateMinLevel &&
		state.snapshot.Camp.Valid()
}

// eligibleForKinInvite cho biết nhân vật này có thể được mời vào tộc.
func (state *roleState) eligibleForKinInvite(config Config) bool {
	return state.online &&
		state.snapshot.PlayerID != 0 &&
		state.snapshot.Kin.KinID == 0 &&
		state.snapshot.Level >= config.KinInviteMinLevel &&
		state.snapshot.Camp.Valid()
}

// atEnvoy cho biết nhân vật đã đứng đúng chỗ tập kết chưa.
func (state *roleState) atEnvoy(config Config) bool {
	return state.withinEnvoy(config, config.EnvoyRadius)
}

// nearEnvoy là chốt GIỮ: đã tới nơi rồi thì chỉ cần còn quanh đó.
//
// Tách khỏi atEnvoy vì hai câu hỏi khác nhau — "đi tới chưa" phải chặt để đội
// hình thật sự tụ lại, còn "còn ở đó không" mà cũng chặt như vậy thì một bước
// đi lang thang cũng đủ xé cả nghi thức. Xem Config.EnvoyHoldRadius.
func (state *roleState) nearEnvoy(config Config) bool {
	radius := config.EnvoyHoldRadius
	if radius < config.EnvoyRadius {
		radius = config.EnvoyRadius
	}
	return state.withinEnvoy(config, radius)
}

func (state *roleState) withinEnvoy(config Config, radius float64) bool {
	if !state.online || !state.snapshot.HasPosition {
		return false
	}
	if state.snapshot.MapTemplateID != config.YangzhouMapID {
		return false
	}
	deltaX := float64(state.snapshot.X - config.EnvoyX)
	deltaY := float64(state.snapshot.Y - config.EnvoyY)
	return math.Hypot(deltaX, deltaY) <= radius
}

// teamMatches kiểm tra danh sách đội KHỚP CHÍNH XÁC tập tên mong muốn.
//
// "Chính xác" là cố ý: thiếu người thì server từ chối, còn thừa người thì người
// lạ đó vào tộc cùng nhóm sáng lập và nhận luôn figure chính thức. Cả hai đều
// không được phép, nên điều kiện là bằng nhau chứ không phải bao hàm.
func teamMatches(members []string, expected []string) bool {
	if len(members) != len(expected) {
		return false
	}
	remaining := make(map[string]int, len(expected))
	for _, name := range expected {
		remaining[strings.ToLower(strings.TrimSpace(name))]++
	}
	for _, name := range members {
		key := strings.ToLower(strings.TrimSpace(name))
		if remaining[key] == 0 {
			return false
		}
		remaining[key]--
	}
	return true
}

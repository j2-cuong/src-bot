package botbehavior

import (
	"math/rand"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

// TeamState theo dõi tình trạng tổ đội và tự động chấp nhận lời mời.
//
// Nguyên tắc quan trọng: KHÔNG bao giờ tự suy ra là đã vào đội. Chỉ callback
// CREATE_OK hoặc SELF_INFO từ server mới được thay đổi TeamID cục bộ.
type TeamState struct {
	config Config
	log    *botlog.Logger
	send   Sender
	random *rand.Rand

	teamID              uint32
	leaderID            uint32
	members             []gsteam.Member
	// leaderMapObserved/leaderMapOwner/leaderMapChangedAt là mốc thời điểm gói
	// tổ đội bắt đầu nói đội trưởng đứng ở map hiện tại. Xem
	// noteLeaderMapObservation.
	leaderMapObserved  uint32
	leaderMapOwner     uint32
	leaderMapChangedAt time.Time
	selfName            string
	snapshotKnown       bool
	membershipPendingAt time.Time
	membershipObserved  bool
	// selfCreatedTeam distinguishes a create acknowledgement waiting for world
	// identity from an incomplete SELF_INFO for a team led by somebody else.
	selfCreatedTeam bool
	purpose         TeamPurpose
	binding         TeamBinding
	bindingRevision uint64
	// selfPlayerID cho phép phân biệt "chính bot rời PT" với "một đồng
	// đội rời PT". Server chỉ gửi một SyncLeave mang PlayerID của chính
	// client khi giải tán, nên không thể suy ra việc rời nhóm từ số member còn lại.
	selfPlayerID uint32
	// pendingReplyAt là thời điểm sẽ trả lời lời mời đang chờ; zero nghĩa là
	// không có lời mời nào.
	pendingReplyAt          time.Time
	pendingInvite           gsteam.Invite
	pendingInviteReceivedAt time.Time
	pendingJoins            []pendingTeamJoin
	pendingMemberMutation   pendingTeamMemberMutation
	// repliedTo nhớ những lời mời đã trả lời để không gửi lại lần nữa; gửi lại
	// vừa vô ích vừa tạo dấu hiệu bot.
	repliedTo     map[uint32]time.Time
	replyPrunedAt time.Time

	// revision tăng mỗi khi có thay đổi ĐÁNG PHẢN ỨNG NGAY: đổi đội, đổi đội
	// trưởng, hoặc đồng đội sang map khác. Phần bám theo so hai lần đọc để bỏ
	// qua nhịp chờ định kỳ — đội trưởng đổi map là lúc từng giây đều đắt.
	revision uint64

	// inviteGate là cổng bổ sung do phần tổ chức cài vào. Trong lúc bot đang
	// tham gia một nghi thức lập tộc/lập bang, PT là tài nguyên của nghi thức đó
	// và nhận lời mời từ người khác nghĩa là mất người đúng lúc cần họ.
	inviteGate func(inviter string) bool
	joinGate   func(applicant string) bool
	// workflowGate is independent from organization policy. It closes only
	// while an item operation owns the bot and opens automatically afterwards.
	workflowGate  func() bool
	lastStepError error
}

type pendingTeamJoin struct {
	request    gsteam.JoinRequest
	receivedAt time.Time
	retryAt    time.Time
}

type pendingTeamMemberMutation struct {
	playerID        uint32
	bindingRevision uint64
	ownerToken      string
	sentAt          time.Time
	deadline        time.Time
}

func (pending pendingTeamMemberMutation) Valid() bool {
	return pending.playerID != 0 && pending.bindingRevision != 0 &&
		pending.ownerToken != "" && !pending.deadline.IsZero()
}

// TeamBinding is the authoritative local owner of the shared party protocol.
// Activity fields are all-or-nothing so a stale run cannot retain a party.
type TeamBinding struct {
	Purpose       TeamPurpose
	ActivityType  ActivityType
	RunID         string
	ActivityEpoch uint64
	PartyID       uint32
	OwnerToken    string
	Revision      uint64
}

type TeamBindingRequest struct {
	Purpose       TeamPurpose
	ActivityType  ActivityType
	RunID         string
	ActivityEpoch uint64
	PartyID       uint32
	OwnerToken    string
}

type TeamBindingToken struct {
	OwnerToken string
	Revision   uint64
}

func (token TeamBindingToken) Valid() bool {
	return token.OwnerToken != "" && token.Revision != 0
}

const teamRequestTTL = 5 * time.Minute
const teamSendRetry = 2 * time.Second
const teamMembershipSnapshotGrace = 30 * time.Second
const teamMemberMutationTimeout = 5 * time.Second
const teamReplyHistoryTTL = 30 * time.Second

// teamInviteWorkflowGrace là hạn TỐI ĐA mà một lời mời vào đội chịu nhường
// đường cho làn vật phẩm. Hết hạn thì gói trả lời đi, bất kể chế đồ/cường hoá
// còn đang chạy.
//
// XẾP HÀNG PHẢI CÓ ĐÁY — và ở đây nó chưa từng có. workflowGate đóng khi
// itemWorkflowInFlight(), mà chu kỳ chế đồ/cường hoá của một nhân vật cấp 80
// gần như KHÔNG BAO GIỜ rỗng: riêng phase17 có 13.288 CRAFT_SENT và 12.901
// CRAFT_RESULT_OK trong 23 phút. Nhánh cũ hẹn lại đúng teamSendRetry = 2 giây
// mỗi lần cổng đóng, nên nó quay vòng chứ không tiến.
//
// Đo trên phase17 (19/08/2026): 1.050 TEAM_INVITE_ACCEPT_SCHEDULED nhưng chỉ 70
// TEAM_REPLY_SENT — 93% lời mời KHÔNG BAO GIỜ được trả lời. Nhân vật TiểuLongNữ
// (char_id=10c2822e32c8) nhận lời mời của tộc trưởng QuáchTĩnh liên tục từ
// 11:06 tới hết log, mỗi lần đều là bộ ba
// TEAM_INVITE_RECEIVED -> TEAM_INVITE_QUEUED reason=item_workflow ->
// TEAM_INVITE_ACCEPT_SCHEDULED delay_ms=2000, và không một gói trả lời nào.
// Phía kia, QuáchTĩnh dao động vô hạn giữa invite_members và team_invite
// (reason=TiểuLongNữ) nên KHÔNG BAO GIỜ tới lượt gửi lời mời VÀO TỘC. Đó chính
// là "nhân vật đứng im ở Vân Trung Trấn" và "14 thành viên chưa vào tộc".
//
// Hai mươi giây: dài hơn hẳn một giao dịch chế đồ hay cường hoá đơn lẻ (đo được
// dưới 3 giây trên cùng bộ log), nên trường hợp thường vẫn nhường đúng như
// trước; nhưng ngắn hơn nhiều so với hạn sống 180-360 giây của lời mời phía
// server, nên gói trả lời vẫn còn hiệu lực khi nó đi.
//
// Gửi kèm lúc làn vật phẩm đang bận là AN TOÀN: gói trả lời chỉ là một gói nhỏ
// trên làn hành động, còn chế đồ và cường hoá là thao tác cục bộ trên túi đồ
// của chính nhân vật. Vào PT không đụng tới giao dịch nào đang chạy — chính lập
// luận đã dùng cho nhánh RitualActive trong Bot.SetWorkflowGate.
const teamInviteWorkflowGrace = 20 * time.Second
const teamReplyPruneInterval = 30 * time.Second
const teamPendingJoinLimit = 16

// SetInviteGate cài thêm một điều kiện nhận lời mời vào đội. nil để gỡ bỏ.
func (t *TeamState) SetInviteGate(gate func(inviter string) bool) {
	t.inviteGate = gate
}

// SetJoinGate restricts applications received while this bot is captain.
func (t *TeamState) SetJoinGate(gate func(applicant string) bool) {
	t.joinGate = gate
}

// SetWorkflowGate installs a transient runtime gate. It is intentionally not
// configuration: crafting and item work decide it from their live state.
func (t *TeamState) SetWorkflowGate(gate func() bool) {
	t.workflowGate = gate
}

func (t *TeamState) SetPurpose(purpose TeamPurpose) {
	if t == nil {
		return
	}
	const legacyOwner = "legacy-purpose"
	if purpose == TeamPurposeNone {
		if t.binding.OwnerToken == legacyOwner {
			t.ReleaseBinding(TeamBindingToken{OwnerToken: legacyOwner, Revision: t.binding.Revision})
		}
		return
	}
	_, _ = t.AcquireBinding(TeamBindingRequest{Purpose: purpose, PartyID: t.teamID, OwnerToken: legacyOwner})
}

// AcquireBinding is a compare-and-swap claim. Only an empty binding or an
// idempotent reacquire by the same owner may succeed.
func (t *TeamState) AcquireBinding(request TeamBindingRequest) (TeamBindingToken, bool) {
	if t == nil || request.Purpose == TeamPurposeNone || strings.TrimSpace(request.OwnerToken) == "" {
		return TeamBindingToken{}, false
	}
	if request.PartyID != t.teamID && (request.PartyID != 0 || t.teamID != 0) {
		return TeamBindingToken{}, false
	}
	if request.ActivityType == ActivityNone {
		if request.RunID != "" || request.ActivityEpoch != 0 {
			return TeamBindingToken{}, false
		}
	} else if !knownActivityType(request.ActivityType) || request.RunID == "" || request.ActivityEpoch == 0 {
		return TeamBindingToken{}, false
	}
	if t.binding.OwnerToken != "" {
		if t.binding.OwnerToken != request.OwnerToken || t.binding.Purpose != request.Purpose ||
			t.binding.ActivityType != request.ActivityType || t.binding.RunID != request.RunID ||
			t.binding.ActivityEpoch != request.ActivityEpoch {
			return TeamBindingToken{}, false
		}
		if request.PartyID != 0 && t.binding.PartyID != 0 && t.binding.PartyID != request.PartyID {
			return TeamBindingToken{}, false
		}
		if t.binding.PartyID == 0 && request.PartyID != 0 {
			// Server-assigned PartyID refines the same ownership incarnation.
			// Keeping the revision stable preserves the exact release token.
			t.binding.PartyID = request.PartyID
		}
		t.purpose = request.Purpose
		return TeamBindingToken{OwnerToken: request.OwnerToken, Revision: t.binding.Revision}, true
	}
	t.bindingRevision++
	t.binding = TeamBinding{
		Purpose: request.Purpose, ActivityType: request.ActivityType, RunID: request.RunID,
		ActivityEpoch: request.ActivityEpoch, PartyID: request.PartyID,
		OwnerToken: request.OwnerToken, Revision: t.bindingRevision,
	}
	t.purpose = request.Purpose
	return TeamBindingToken{OwnerToken: request.OwnerToken, Revision: t.binding.Revision}, true
}

func (t *TeamState) ReleaseBinding(token TeamBindingToken) bool {
	if t == nil || !token.Valid() || t.binding.OwnerToken != token.OwnerToken ||
		t.binding.Revision != token.Revision {
		return false
	}
	if t.pendingMemberMutation.Valid() &&
		t.pendingMemberMutation.bindingRevision == token.Revision &&
		t.pendingMemberMutation.ownerToken == token.OwnerToken {
		return false
	}
	t.binding = TeamBinding{}
	t.purpose = TeamPurposeNone
	return true
}

func (t *TeamState) Binding() TeamBinding {
	if t == nil {
		return TeamBinding{}
	}
	return t.binding
}

func (t *TeamState) clearBindingAuthoritative() {
	if t == nil {
		return
	}
	if t.binding.OwnerToken != "" {
		t.bindingRevision++
	}
	t.binding = TeamBinding{}
	t.purpose = TeamPurposeNone
}

func (t *TeamState) reconcileBindingPartyID(teamID uint32) {
	if t == nil {
		return
	}
	if teamID == 0 {
		if t.binding.OwnerToken != "" && t.binding.PartyID == 0 {
			// A no-team snapshot can race ahead of the create/join response that
			// completes this claim. Only the owner or explicit membership loss may
			// release an unassigned-party ownership incarnation.
			return
		}
		t.clearBindingAuthoritative()
		return
	}
	if t.binding.OwnerToken == "" {
		return
	}
	if t.binding.PartyID == 0 {
		// Joining/creating the server team completes the pre-team claim without
		// changing its owner token or revision.
		t.binding.PartyID = teamID
		return
	}
	if t.binding.PartyID != teamID {
		t.clearBindingAuthoritative()
	}
}

func (t *TeamState) Purpose() TeamPurpose {
	if t == nil || t.teamID == 0 {
		return TeamPurposeNone
	}
	if t.binding.Purpose != TeamPurposeNone {
		return t.binding.Purpose
	}
	if t.purpose == TeamPurposeNone {
		return TeamPurposeNormalGroup
	}
	return t.purpose
}

// ReservedPurpose includes a pre-team binding, so low-priority idle work does
// not start while an event, boss, train, or organization party is assembling.
func (t *TeamState) ReservedPurpose() TeamPurpose {
	if t == nil {
		return TeamPurposeNone
	}
	if t.binding.Purpose != TeamPurposeNone {
		return t.binding.Purpose
	}
	return t.Purpose()
}

// RequestPending reports invitations and join mutations that have not reached
// an authoritative team snapshot yet.
func (t *TeamState) RequestPending() bool {
	return t != nil && (t.pendingInvite.LeaderID != 0 || len(t.pendingJoins) != 0 ||
		t.pendingMemberMutation.Valid())
}

// SetSelfPlayerID nạp PlayerID của chính bot sau khi world tracker đã nhận
// đủ gói đồng bộ NPC. PlayerID không đổi trong suốt phiên nhân vật.
func (t *TeamState) SetSelfPlayerID(playerID uint32) {
	if playerID != 0 {
		t.selfPlayerID = playerID
		if t.selfCreatedTeam && t.teamID != 0 && t.leaderID == 0 {
			t.leaderID = playerID
			t.members = []gsteam.Member{{PlayerID: playerID, Online: true, Name: t.selfName}}
			t.revision++
		}
	}
}

// SelfPlayerID là PlayerID của chính bot theo SỔ TỔ ĐỘI, độc lập với ảnh chụp
// thế giới.
//
// Vì sao phải có đường đọc riêng: world.Self().PlayerID chỉ được đặt từ gói 78,
// mà server rải gói đó theo vòng tròn mỗi khung hình một npc cho mỗi region —
// nên nó bằng 0 trong một quãng dài sau khi vào game, và có thể bằng 0 rất lâu
// trên bản đồ đông. Sổ tổ đội thì học được PlayerID từ danh sách thành viên
// (organizer khớp theo tên vai), tức từ một luồng gói KHÁC và thường sớm hơn.
//
// Trả 0 khi cả hai luồng đều chưa biết.
func (t *TeamState) SelfPlayerID() uint32 {
	if t == nil {
		return 0
	}
	return t.selfPlayerID
}

// SetSelfName supplies the configured role name used to seed the roster after
// this character creates a team. The create acknowledgement has no name field.
func (t *TeamState) SetSelfName(name string) {
	t.selfName = strings.TrimSpace(name)
	if t.teamID == 0 || t.selfPlayerID == 0 {
		return
	}
	for index := range t.members {
		if t.members[index].PlayerID == t.selfPlayerID && t.members[index].Name == "" {
			t.members[index].Name = t.selfName
			t.revision++
			return
		}
	}
}

// NewTeamState tạo bộ theo dõi tổ đội.
func NewTeamState(config Config, log *botlog.Logger, send Sender, random *rand.Rand) *TeamState {
	return &TeamState{
		config:    config,
		log:       log,
		send:      send,
		random:    random,
		repliedTo: make(map[uint32]time.Time),
	}
}

// Handle xử lý một gói tổ đội nhận từ server. Trả về true nếu gói thuộc về
// package này.
func (t *TeamState) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if packet.Protocol != gsteam.ProtocolS2C {
		return false
	}
	subMessage, ok := gsteam.SubMessage(packet.Payload)
	if !ok {
		t.log.Error("TEAM_PACKET_SHORT", "bytes", len(packet.Payload))
		return true
	}

	switch subMessage {
	case gsteam.SyncInviteAdd:
		t.onInvite(packet.Payload, now)
	case gsteam.SyncGetApply:
		t.onJoinRequest(packet.Payload, now)
	case gsteam.SyncSelfInfo:
		t.onSelfInfo(packet.Payload, now)
	case gsteam.SyncCreateOK:
		t.onCreateOK(packet.Payload)
	case gsteam.SyncSelfAdd:
		t.expectMembershipSnapshot(now, true)
		t.log.Event("TEAM_SELF_ADD")
	case gsteam.SyncAddMember:
		t.onAddMember(packet.Payload, now)
	case gsteam.SyncLeave:
		t.onLeave(packet.Payload, now)
	case gsteam.SyncMemberState:
		t.onMemberState(packet.Payload)
	case gsteam.SyncChangeLeader:
		t.onChangeLeader(packet.Payload)
	default:
		t.log.Debug("TEAM_SUB_IGNORED", "sub", subMessage, "bytes", len(packet.Payload))
	}
	t.noteLeaderMapObservation(now)
	return true
}

// noteLeaderMapObservation đóng dấu THỜI ĐIỂM gói tổ đội bắt đầu nói đội trưởng
// đang ở map hiện tại.
//
// Vì sao cần một cái mốc riêng: bốn đường khác nhau đều đặt được MapID của đội
// trưởng (SELF_INFO, ADD_MEMBER, MEMBER_STATE, CHANGE_LEADER), nhưng không
// đường nào để lại dấu thời gian. Mà bên bám theo đội trưởng phải phân xử giữa
// HAI nguồn tin có thể mâu thuẫn — thực thể nhìn thấy trong World và MapID của
// gói tổ đội — và cách phân xử đúng là lấy nguồn MỚI HƠN. Xem visibleTeamLeader.
//
// Chỉ đóng dấu khi giá trị thật sự ĐỔI, nên một gói nhắc lại cùng một map không
// đẩy mốc về phía trước và không làm mất hiệu lực một lần nhìn thấy hợp lệ.
func (t *TeamState) noteLeaderMapObservation(now time.Time) {
	mapID, _, known := t.LeaderMapID()
	if !known || mapID == 0 || t.leaderID == 0 {
		return
	}
	if t.leaderID == t.leaderMapOwner && mapID == t.leaderMapObserved {
		return
	}
	t.leaderMapOwner = t.leaderID
	t.leaderMapObserved = mapID
	t.leaderMapChangedAt = now
}

// LeaderMapChangedAt trả về lúc gói tổ đội LẦN ĐẦU báo đội trưởng ở map hiện
// tại. Zero nghĩa là chưa từng có tin nào về map của đội trưởng.
func (t *TeamState) LeaderMapChangedAt() time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.leaderMapChangedAt
}

// onCreateOK records the server-assigned TeamID immediately. The server does
// not always follow this acknowledgement with SELF_INFO, so ignoring it leaves
// the bot believing it is ungrouped until the next login.
func (t *TeamState) onCreateOK(payload []byte) {
	result, ok := gsteam.ParseCreateResult(payload)
	if !ok {
		t.log.Error("TEAM_CREATE_OK_PARSE_FAIL", "bytes", len(payload))
		return
	}
	previous := t.teamID
	t.teamID = result.TeamID
	t.reconcileBindingPartyID(t.teamID)
	if t.purpose == TeamPurposeNone {
		t.purpose = TeamPurposeNormalGroup
	}
	t.snapshotKnown = true
	t.membershipPendingAt = time.Time{}
	t.membershipObserved = false
	t.leaderID = t.selfPlayerID
	t.selfCreatedTeam = true
	t.members = nil
	if t.selfPlayerID != 0 {
		t.members = []gsteam.Member{{PlayerID: t.selfPlayerID, Online: true, Name: t.selfName}}
	}
	t.pendingReplyAt = time.Time{}
	t.pendingInvite = gsteam.Invite{}
	t.pendingInviteReceivedAt = time.Time{}
	t.revision++
	t.log.Event("TEAM_CREATED", "team_id", result.TeamID, "leader_id", t.leaderID,
		"previous_team_id", previous)
}

// onInvite ghi nhận một lời mời vào đội và hẹn thời điểm trả lời.
//
// Lời mời sống 180-360 giây phía server (tập m_setInvite xoay hai ngăn, đổi
// ngăn mỗi 180 giây), nên trễ vài giây là hoàn toàn an toàn.
func (t *TeamState) onInvite(payload []byte, now time.Time) {
	invite, ok := gsteam.ParseInvite(payload)
	if !ok {
		t.log.Error("TEAM_INVITE_PARSE_FAIL", "bytes", len(payload))
		return
	}
	t.log.Event("TEAM_INVITE_RECEIVED", "leader_id", invite.LeaderID, "leader", invite.Name)

	if t.teamID != 0 {
		// Server bỏ luôn gói trả lời khi bot đã ở trong đội, gửi cũng vô ích.
		t.log.Event("TEAM_INVITE_SKIP", "reason", "already_in_team", "team_id", t.teamID)
		return
	}
	if !t.allowed(invite.Name) {
		t.log.Event("TEAM_INVITE_SKIP", "reason", "not_in_whitelist", "leader", invite.Name)
		return
	}
	if t.inviteGate != nil && !t.inviteGate(invite.Name) {
		t.log.Event("TEAM_INVITE_SKIP", "reason", "organization_gate", "leader", invite.Name)
		return
	}
	t.pruneReplyHistory(now)
	if repliedAt, seen := t.repliedTo[invite.LeaderID]; seen && now.Sub(repliedAt) < teamReplyHistoryTTL {
		t.log.Event("TEAM_INVITE_SKIP", "reason", "already_replied", "leader", invite.Name)
		return
	}

	delay := randomDuration(t.random, t.config.TeamReplyDelayMin, t.config.TeamReplyDelayMax)
	if t.workflowGate != nil && !t.workflowGate() {
		delay = teamSendRetry
		t.log.Event("TEAM_INVITE_QUEUED", "reason", "item_workflow", "leader", invite.Name)
	}
	// Lời mời LẶP LẠI của CÙNG một người mời giữ nguyên mốc nhận đầu tiên.
	//
	// Đội trưởng gửi lại mỗi InviteInterval, và nhánh cũ đặt
	// pendingInviteReceivedAt = now ở mỗi lần. Mốc đó vừa là gốc của hạn
	// teamRequestTTL vừa là gốc của teamInviteWorkflowGrace, nên đẩy nó về hiện
	// tại mỗi 2-5 giây làm cả hai hạn KHÔNG BAO GIỜ trôi hết — đúng cái làm cho
	// 1.050 lịch hẹn chỉ sinh ra 70 gói gửi. Giữ mốc cũ thì đồng hồ mới chạy.
	if t.pendingInvite.LeaderID != invite.LeaderID || t.pendingInviteReceivedAt.IsZero() {
		t.pendingInviteReceivedAt = now
	}
	t.pendingInvite = invite
	t.pendingReplyAt = now.Add(delay)
	t.log.Event("TEAM_INVITE_ACCEPT_SCHEDULED", "leader", invite.Name, "delay_ms", delay.Milliseconds(),
		"waited_ms", elapsedSince(now, t.pendingInviteReceivedAt).Milliseconds())
}

// onJoinRequest xử lý trường hợp ngược lại: người chơi xin vào đội của bot khi
// bot đang là đội trưởng.
func (t *TeamState) onJoinRequest(payload []byte, now time.Time) {
	request, ok := gsteam.ParseJoinRequest(payload)
	if !ok {
		t.log.Error("TEAM_JOIN_REQUEST_PARSE_FAIL", "bytes", len(payload))
		return
	}
	t.log.Event("TEAM_JOIN_REQUEST", "player_id", request.PlayerID, "player", request.Name)
	if !t.allowed(request.Name) {
		t.log.Event("TEAM_JOIN_REQUEST_SKIP", "player", request.Name)
		return
	}
	if t.workflowGate != nil && !t.workflowGate() {
		t.log.Event("TEAM_JOIN_REQUEST_SKIP", "player", request.Name, "reason", "item_workflow")
		return
	}
	if t.joinGate != nil && !t.joinGate(request.Name) {
		t.log.Event("TEAM_JOIN_REQUEST_SKIP", "player", request.Name, "reason", "organization_gate")
		return
	}
	t.prunePendingJoins(now)
	for _, pending := range t.pendingJoins {
		if pending.request.PlayerID == request.PlayerID {
			return
		}
	}
	if len(t.pendingJoins) >= teamPendingJoinLimit {
		t.log.Event("TEAM_JOIN_REQUEST_SKIP", "player", request.Name,
			"player_id", request.PlayerID, "reason", "queue_full",
			"queue_depth", len(t.pendingJoins))
		return
	}
	t.pendingJoins = append(t.pendingJoins, pendingTeamJoin{request: request, receivedAt: now})
	t.log.Event("TEAM_ACCEPT_MEMBER_QUEUED", "player", request.Name, "player_id", request.PlayerID)
}

// onSelfInfo cập nhật trạng thái đội của chính bot. Đây là bằng chứng duy nhất
// đáng tin cho biết bot đã ở trong đội.
func (t *TeamState) onSelfInfo(payload []byte, now time.Time) {
	info, ok := gsteam.ParseSelfInfo(payload)
	if !ok {
		t.log.Error("TEAM_SELF_INFO_PARSE_FAIL", "bytes", len(payload))
		return
	}
	previous := t.teamID
	t.snapshotKnown = true
	t.membershipPendingAt = time.Time{}
	t.membershipObserved = false
	t.teamID = info.TeamID
	previousPurpose := t.binding.Purpose
	t.reconcileBindingPartyID(t.teamID)
	t.resolvePendingMemberMutation(memberListContains(info.Members, t.pendingMemberMutation.playerID),
		"self_info", now)
	if t.teamID == 0 {
		// Assigned-party ownership was cleared; an in-flight pre-party claim is
		// deliberately retained until its exact owner or explicit leave releases it.
	} else if previousPurpose != TeamPurposeNone && t.binding.Purpose == TeamPurposeNone {
		t.purpose = TeamPurposeNormalGroup
	} else if t.purpose == TeamPurposeNone {
		t.purpose = TeamPurposeNormalGroup
	}
	t.selfCreatedTeam = false
	t.members = info.Members
	if t.pendingInvite.LeaderID != 0 {
		for index := range t.members {
			if t.members[index].PlayerID == t.pendingInvite.LeaderID && t.members[index].Name == "" {
				t.members[index].Name = t.pendingInvite.Name
			}
		}
	}
	if len(info.Members) > 0 {
		// Dòng đầu trong danh sách là đội trưởng.
		t.leaderID = info.Members[0].PlayerID
	} else {
		t.leaderID = 0
	}
	t.revision++
	if previous != 0 && info.TeamID == 0 {
		t.pendingReplyAt = time.Time{}
		t.pendingInvite = gsteam.Invite{}
		t.pendingInviteReceivedAt = time.Time{}
		clear(t.repliedTo)
		t.log.Event("TEAM_LEFT", "team_id", previous)
		return
	}
	if previous != info.TeamID {
		t.log.Event("TEAM_JOINED", "team_id", info.TeamID, "members", len(info.Members), "leader_id", t.leaderID)
		return
	}
	t.log.Debug("TEAM_SELF_INFO", "team_id", info.TeamID, "members", len(info.Members))
}

// onAddMember keeps the local roster complete. Without this, later map-state
// packets for a member who joined after SELF_INFO are silently discarded.
func (t *TeamState) onAddMember(payload []byte, now time.Time) {
	member, ok := gsteam.ParseAddMember(payload)
	if !ok || member.PlayerID == 0 {
		t.log.Error("TEAM_ADD_MEMBER_PARSE_FAIL", "bytes", len(payload))
		return
	}
	if t.teamID == 0 {
		t.expectMembershipSnapshot(now, true)
	}
	if t.pendingMemberMutation.Valid() && member.PlayerID == t.pendingMemberMutation.playerID {
		t.resolvePendingMemberMutation(true, "add_member", now)
	}
	for index := range t.members {
		if t.members[index].PlayerID == member.PlayerID {
			t.members[index] = member
			t.revision++
			t.log.Event("TEAM_MEMBER_UPDATED", "player_id", member.PlayerID, "map_id", member.MapID)
			return
		}
	}
	if len(t.members) >= gsteam.MaxMember {
		t.log.Error("TEAM_MEMBER_ADD_FULL", "player_id", member.PlayerID)
		return
	}
	t.members = append(t.members, member)
	t.revision++
	t.log.Event("TEAM_MEMBER_ADDED", "player_id", member.PlayerID, "map_id", member.MapID, "member", member.Name)
}

// onLeave xử lý việc một thành viên rời đội, kể cả chính bot.
func (t *TeamState) onLeave(payload []byte, now time.Time) {
	playerID, ok := gsteam.ParseLeave(payload)
	if !ok {
		return
	}
	t.log.Event("TEAM_MEMBER_LEFT", "player_id", playerID)
	if t.pendingMemberMutation.Valid() && t.pendingMemberMutation.playerID == playerID {
		t.resolvePendingMemberMutation(false, "member_left", now)
	}
	if t.selfPlayerID != 0 && playerID == t.selfPlayerID {
		t.resolvePendingMemberMutation(false, "self_left", now)
		t.log.Event("TEAM_LEFT", "team_id", t.teamID)
		t.teamID, t.leaderID, t.members = 0, 0, nil
		t.clearBindingAuthoritative()
		t.selfCreatedTeam = false
		t.snapshotKnown = true
		t.membershipPendingAt = time.Time{}
		t.membershipObserved = false
		t.pendingReplyAt = time.Time{}
		t.pendingInvite = gsteam.Invite{}
		t.pendingInviteReceivedAt = time.Time{}
		clear(t.repliedTo)
		t.revision++
		return
	}
	remaining := t.members[:0]
	for _, member := range t.members {
		if member.PlayerID != playerID {
			remaining = append(remaining, member)
		}
	}
	t.members = remaining
	t.revision++
	if len(t.members) <= 1 {
		t.resolvePendingMemberMutation(false, "team_disbanded", now)
		t.log.Event("TEAM_DISBANDED", "team_id", t.teamID)
		t.teamID, t.leaderID, t.members = 0, 0, nil
		t.clearBindingAuthoritative()
		t.selfCreatedTeam = false
		clear(t.repliedTo)
	}
}

// onMemberState cập nhật map và trạng thái online của một đồng đội. Trường map
// chính là thứ quyết định bot chạy bộ tới hay phải dùng Càn Khôn Phù.
func (t *TeamState) onMemberState(payload []byte) {
	state, ok := gsteam.ParseMemberState(payload)
	if !ok || state.PlayerID == 0 || t.teamID == 0 {
		return
	}
	for index := range t.members {
		if t.members[index].PlayerID != state.PlayerID {
			continue
		}
		moved := t.members[index].MapID != state.MapID
		t.members[index].Online = state.Online
		t.members[index].Level = state.Level
		t.members[index].MapID = state.MapID
		if moved {
			// Đổi map là thay đổi duy nhất trong gói này bắt bot phải hành động,
			// và hành động đó tốn thời gian (dùng phù, chờ hộp thoại, chờ server
			// chuyển map). Đánh dấu để nhịp quyết định kế tiếp chạy ngay.
			t.revision++
			t.log.Event("TEAM_MEMBER_MAP_CHANGED",
				"player_id", state.PlayerID, "map_id", state.MapID,
				"leader", state.PlayerID == t.leaderID)
		}
		t.log.Debug("TEAM_MEMBER_STATE", "player_id", state.PlayerID, "map_id", state.MapID, "online", state.Online)
		return
	}

	// A state packet can race ahead of SELF_INFO/ADD_MEMBER. Keep it instead of
	// dropping the only fresh MapID; a later full snapshot will replace it.
	member := gsteam.Member{
		PlayerID: state.PlayerID,
		Online:   state.Online,
		Level:    state.Level,
		MapID:    state.MapID,
	}
	if state.PlayerID == t.leaderID && t.pendingInvite.LeaderID == state.PlayerID {
		member.Name = t.pendingInvite.Name
	}
	if len(t.members) < gsteam.MaxMember {
		if state.PlayerID == t.leaderID {
			t.members = append([]gsteam.Member{member}, t.members...)
		} else {
			t.members = append(t.members, member)
		}
		t.revision++
		t.log.Event("TEAM_MEMBER_STATE_CACHED", "player_id", state.PlayerID, "map_id", state.MapID)
	}
}

// onChangeLeader ghi nhận đội trưởng mới.
//
// Bố cục S2C_TEAM_CHANGE_CAPTAIN: [4..7] dwTeamID, [8..11] dwMemberID — bất
// chấp tên gọi, dwMemberID mới là PlayerID của ĐỘI TRƯỞNG MỚI; client gốc
// (ProcChangeCaptain) tráo đúng thành viên đó lên vị trí 0 của danh sách.
func (t *TeamState) onChangeLeader(payload []byte) {
	if len(payload) < 12 {
		return
	}
	teamID := gsprotocol.U32(payload, 4)
	if t.teamID != 0 && teamID != t.teamID {
		t.log.Error("TEAM_LEADER_CHANGED_OTHER_TEAM", "team_id", teamID, "own_team_id", t.teamID)
		return
	}
	t.leaderID = gsprotocol.U32(payload, 8)
	if t.leaderID != t.selfPlayerID {
		t.selfCreatedTeam = false
	}
	// Giữ quy ước "phần tử đầu là đội trưởng" giống client, để mọi chỗ đọc danh
	// sách đều thấy một trạng thái nhất quán.
	for index := range t.members {
		if t.members[index].PlayerID == t.leaderID {
			t.members[0], t.members[index] = t.members[index], t.members[0]
			break
		}
	}
	t.revision++
	t.log.Event("TEAM_LEADER_CHANGED", "leader_id", t.leaderID)
}

// Tick gửi gói trả lời lời mời khi đã tới hẹn. Gọi định kỳ từ vòng lặp chính.
func (t *TeamState) Tick(now time.Time) bool {
	t.lastStepError = nil
	t.pruneReplyHistory(now)
	if t.tickJoinRequest(now) {
		return true
	}
	if t.pendingReplyAt.IsZero() || now.Before(t.pendingReplyAt) {
		return false
	}
	invite := t.pendingInvite
	t.pendingReplyAt = time.Time{}
	if invite.LeaderID == 0 || !t.pendingInviteReceivedAt.IsZero() &&
		now.Sub(t.pendingInviteReceivedAt) > teamRequestTTL {
		t.pendingInvite = gsteam.Invite{}
		t.pendingInviteReceivedAt = time.Time{}
		t.log.Event("TEAM_INVITE_DROP", "reason", "expired", "leader", invite.Name)
		return false
	}

	if t.teamID != 0 {
		t.pendingInvite = gsteam.Invite{}
		t.pendingInviteReceivedAt = time.Time{}
		t.log.Event("TEAM_INVITE_DROP", "reason", "joined_meanwhile", "leader", invite.Name)
		return false
	}
	if t.workflowGate != nil && !t.workflowGate() {
		waited := elapsedSince(now, t.pendingInviteReceivedAt)
		if waited < teamInviteWorkflowGrace {
			t.pendingReplyAt = now.Add(teamSendRetry)
			return false
		}
		// Hết hạn nhường đường: đi tiếp và gửi. Xem teamInviteWorkflowGrace.
		t.log.Event("TEAM_INVITE_WORKFLOW_OVERRIDE", "leader", invite.Name,
			"waited_ms", waited.Milliseconds(),
			"grace_ms", teamInviteWorkflowGrace.Milliseconds())
	}
	if t.inviteGate != nil && !t.inviteGate(invite.Name) {
		t.pendingInvite = gsteam.Invite{}
		t.pendingInviteReceivedAt = time.Time{}
		t.log.Event("TEAM_INVITE_DROP", "reason", "organization_gate_changed", "leader", invite.Name)
		return false
	}
	if err := t.send.Send(gsteam.BuildReplyInvite(invite.LeaderID, true)); err != nil {
		if SendThrottled(err) {
			t.pendingReplyAt = now.Add(teamSendRetry)
			return true
		}
		t.log.Error("TEAM_REPLY_SEND_FAIL", "leader", invite.Name, "error", err)
		t.lastStepError = err
		t.pendingReplyAt = now.Add(teamSendRetry)
		return true
	}
	t.repliedTo[invite.LeaderID] = now
	// Gói đã đi thì lời mời này khép lại. Phải xoá cả pendingInviteReceivedAt:
	// nhánh "giữ mốc cũ" trong onInvite dùng nó làm gốc đồng hồ, và một mốc còn
	// sót từ lời mời TRƯỚC sẽ làm lời mời SAU bị teamRequestTTL loại ngay khi
	// vừa tới.
	t.pendingInvite = gsteam.Invite{}
	t.pendingInviteReceivedAt = time.Time{}
	t.expectMembershipSnapshot(now, false)
	// Server không trả lời gì khi từ chối gói này, nên im lặng sau đây là bình
	// thường. Chỉ SELF_INFO tới mới xác nhận là đã vào đội.
	t.log.Event("TEAM_REPLY_SENT", "leader", invite.Name, "leader_id", invite.LeaderID, "accept", true)
	return true
}

func (t *TeamState) tickJoinRequest(now time.Time) bool {
	if t.pendingMemberMutation.Valid() {
		return false
	}
	for len(t.pendingJoins) != 0 {
		pending := &t.pendingJoins[0]
		if !pending.retryAt.IsZero() && now.Before(pending.retryAt) {
			return false
		}
		if now.Sub(pending.receivedAt) > teamRequestTTL || pending.request.PlayerID == 0 ||
			!t.allowed(pending.request.Name) || t.workflowGate != nil && !t.workflowGate() ||
			t.joinGate != nil && !t.joinGate(pending.request.Name) {
			t.log.Event("TEAM_JOIN_REQUEST_DROP", "player", pending.request.Name,
				"player_id", pending.request.PlayerID, "reason", "expired_or_policy_changed")
			t.popPendingJoin()
			continue
		}
		binding := t.binding
		if binding.OwnerToken == "" || binding.Revision == 0 {
			return false
		}
		t.pendingMemberMutation = pendingTeamMemberMutation{
			playerID: pending.request.PlayerID, bindingRevision: binding.Revision,
			ownerToken: binding.OwnerToken, sentAt: now,
			deadline: now.Add(teamMemberMutationTimeout),
		}
		if err := t.send.Send(gsteam.BuildAcceptMember(pending.request.PlayerID, true)); err != nil {
			if SendThrottled(err) {
				t.pendingMemberMutation = pendingTeamMemberMutation{}
				pending.retryAt = now.Add(teamSendRetry)
				return true
			}
			t.log.Error("TEAM_ACCEPT_MEMBER_SEND_FAIL", "player", pending.request.Name, "error", err)
			t.lastStepError = err
			// A transport error may happen after the packet reached the socket. Drop
			// the queue entry and reconcile authoritatively instead of resending it.
			t.popPendingJoin()
			return true
		}
		t.log.Event("TEAM_ACCEPT_MEMBER_SENT", "player", pending.request.Name,
			"player_id", pending.request.PlayerID, "binding_revision", binding.Revision,
			"deadline", t.pendingMemberMutation.deadline.Unix())
		t.popPendingJoin()
		return true
	}
	return false
}

func (t *TeamState) pruneReplyHistory(now time.Time) {
	if len(t.repliedTo) == 0 || !t.replyPrunedAt.IsZero() &&
		now.Sub(t.replyPrunedAt) < teamReplyPruneInterval {
		return
	}
	t.replyPrunedAt = now
	for playerID, repliedAt := range t.repliedTo {
		if repliedAt.IsZero() || now.Sub(repliedAt) >= teamReplyHistoryTTL {
			delete(t.repliedTo, playerID)
		}
	}
}

func (t *TeamState) prunePendingJoins(now time.Time) {
	if len(t.pendingJoins) == 0 {
		return
	}
	kept := t.pendingJoins[:0]
	for _, pending := range t.pendingJoins {
		if pending.request.PlayerID != 0 && now.Sub(pending.receivedAt) <= teamRequestTTL {
			kept = append(kept, pending)
		}
	}
	clear(t.pendingJoins[len(kept):])
	t.pendingJoins = kept
}

func (t *TeamState) popPendingJoin() {
	t.pendingJoins[0] = pendingTeamJoin{}
	t.pendingJoins = t.pendingJoins[1:]
}

func (t *TeamState) ActionReady(now time.Time) bool {
	if t == nil {
		return false
	}
	joinReady := !t.pendingMemberMutation.Valid() && len(t.pendingJoins) != 0 &&
		(t.pendingJoins[0].retryAt.IsZero() || !now.Before(t.pendingJoins[0].retryAt))
	return joinReady || !t.pendingReplyAt.IsZero() && !now.Before(t.pendingReplyAt)
}

func (t *TeamState) TakeStepError() error {
	if t == nil {
		return nil
	}
	err := t.lastStepError
	t.lastStepError = nil
	return err
}

// allowed kiểm tra tên người mời có nằm trong whitelist không. Whitelist rỗng
// nghĩa là chấp nhận tất cả.
func (t *TeamState) allowed(name string) bool {
	if len(t.config.TeamWhitelist) == 0 {
		return true
	}
	for _, allowed := range t.config.TeamWhitelist {
		if strings.EqualFold(strings.TrimSpace(allowed), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// InTeam cho biết bot có đang ở trong một đội hay không.
func (t *TeamState) InTeam() bool {
	return t.teamID != 0
}

// LeaderID trả về playerID của đội trưởng, 0 khi không ở trong đội.
func (t *TeamState) LeaderID() uint32 {
	return t.leaderID
}

// TeamID trả về id đội hiện tại, 0 khi không ở trong đội.
func (t *TeamState) TeamID() uint32 {
	return t.teamID
}

// SnapshotKnown distinguishes a usable no-team snapshot from the zero value
// before SELF_INFO, a local create acknowledgement, or the bounded solo fallback.
func (t *TeamState) SnapshotKnown() bool {
	return t != nil && (t.snapshotKnown || t.teamID != 0)
}

// MembershipPending stays true until SELF_INFO or the bounded solo fallback
// clears the request. Reserving an activity before that point would let a late
// normal-team receipt overwrite the event team binding.
func (t *TeamState) MembershipPending() bool {
	return t != nil && !t.membershipPendingAt.IsZero()
}

func (t *TeamState) MembershipObservedPending() bool {
	return t != nil && t.membershipObserved && !t.membershipPendingAt.IsZero()
}

func (t *TeamState) MemberMutationPending() bool {
	return t != nil && t.pendingMemberMutation.Valid()
}

func (t *TeamState) MemberMutationDeadline() time.Time {
	if t == nil || !t.pendingMemberMutation.Valid() {
		return time.Time{}
	}
	return t.pendingMemberMutation.deadline
}

func (t *TeamState) MemberMutationNeedsReconcile(now time.Time) bool {
	return t != nil && t.pendingMemberMutation.Valid() &&
		!now.Before(t.pendingMemberMutation.deadline)
}

func (t *TeamState) resolvePendingMemberMutation(memberPresent bool, source string, now time.Time) {
	if t == nil || !t.pendingMemberMutation.Valid() {
		return
	}
	pending := t.pendingMemberMutation
	t.pendingMemberMutation = pendingTeamMemberMutation{}
	ownerCurrent := t.binding.OwnerToken == pending.ownerToken &&
		t.binding.Revision == pending.bindingRevision
	if memberPresent && !ownerCurrent && t.binding.OwnerToken != "" {
		// The packet is still authoritative roster truth, but it belongs to an old
		// owner incarnation and must not be allowed to advance a newer party owner.
		t.clearBindingAuthoritative()
	}
	t.log.Event("TEAM_MEMBER_MUTATION_RECONCILED",
		"player_id", pending.playerID, "member_present", memberPresent,
		"source", source, "binding_revision", pending.bindingRevision,
		"owner_current", ownerCurrent, "wait_ms", elapsedSince(now, pending.sentAt).Milliseconds())
}

func elapsedSince(now, since time.Time) time.Duration {
	if now.IsZero() || since.IsZero() || now.Before(since) {
		return 0
	}
	return now.Sub(since)
}

func memberListContains(members []gsteam.Member, playerID uint32) bool {
	if playerID == 0 {
		return false
	}
	for _, member := range members {
		if member.PlayerID == playerID {
			return true
		}
	}
	return false
}

func (t *TeamState) canAssumeNoTeamSnapshot(now time.Time) bool {
	if t == nil || t.teamID != 0 {
		return false
	}
	if t.membershipObserved {
		return false
	}
	return t.membershipPendingAt.IsZero() ||
		!now.Before(t.membershipPendingAt.Add(teamMembershipSnapshotGrace))
}

func (t *TeamState) assumeNoTeamSnapshot(now time.Time) bool {
	if !t.canAssumeNoTeamSnapshot(now) {
		return false
	}
	t.teamID, t.leaderID, t.members = 0, 0, nil
	t.reconcileBindingPartyID(0)
	t.selfCreatedTeam = false
	t.snapshotKnown = true
	t.membershipPendingAt = time.Time{}
	t.membershipObserved = false
	t.revision++
	t.log.Event("TEAM_SNAPSHOT_ASSUMED_SOLO", "reason", "apply_info_no_response")
	return true
}

func (t *TeamState) expectMembershipSnapshot(now time.Time, observed bool) {
	if t == nil || t.teamID != 0 {
		return
	}
	t.membershipPendingAt = now
	t.membershipObserved = t.membershipObserved || observed
	if t.snapshotKnown {
		t.snapshotKnown = false
		t.revision++
	}
}

// MemberNames trả về tên mọi thành viên đang trong đội.
//
// Bỏ qua bản ghi chưa có tên: gói trạng thái thành viên có thể tới trước gói
// thông tin đội, và một dòng chưa có tên không chứng minh được ai đang ở trong
// đội — dùng nó để đối chiếu đội hình sẽ cho kết quả sai.
func (t *TeamState) MemberNames() []string {
	names := make([]string, 0, len(t.members))
	for _, member := range t.members {
		if strings.TrimSpace(member.Name) != "" {
			names = append(names, member.Name)
		}
	}
	return names
}

func (t *TeamState) Members() []gsteam.Member {
	if t == nil {
		return nil
	}
	return append([]gsteam.Member(nil), t.members...)
}

// Revision trả về số lần trạng thái đội đổi theo hướng cần phản ứng ngay. Nơi
// gọi chỉ so sánh với giá trị lần trước, không diễn giải con số.
func (t *TeamState) Revision() uint64 {
	return t.revision
}

// LeaderMapID trả về id map đội trưởng đang đứng và tên đội trưởng.
// Kết quả thứ ba là false khi chưa biết thông tin đội trưởng.
func (t *TeamState) LeaderMapID() (uint32, string, bool) {
	for _, member := range t.members {
		if member.PlayerID == t.leaderID {
			return member.MapID, member.Name, true
		}
	}
	return 0, "", false
}

// randomDuration chọn một khoảng thời gian ngẫu nhiên trong đoạn cho trước.
func randomDuration(random *rand.Rand, min, max time.Duration) time.Duration {
	if max <= min {
		return min
	}
	return min + time.Duration(random.Int63n(int64(max-min)))
}

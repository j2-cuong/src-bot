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
	selfName            string
	snapshotKnown       bool
	membershipPendingAt time.Time
	membershipObserved  bool
	// selfCreatedTeam distinguishes a create acknowledgement waiting for world
	// identity from an incomplete SELF_INFO for a team led by somebody else.
	selfCreatedTeam bool
	purpose         TeamPurpose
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
	// repliedTo nhớ những lời mời đã trả lời để không gửi lại lần nữa; gửi lại
	// vừa vô ích vừa tạo dấu hiệu bot.
	repliedTo map[uint32]time.Time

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

const teamRequestTTL = 5 * time.Minute
const teamSendRetry = 2 * time.Second
const teamMembershipSnapshotGrace = 30 * time.Second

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
	if t != nil {
		t.purpose = purpose
	}
}

func (t *TeamState) Purpose() TeamPurpose {
	if t == nil || t.teamID == 0 {
		return TeamPurposeNone
	}
	if t.purpose == TeamPurposeNone {
		return TeamPurposeNormalGroup
	}
	return t.purpose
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
		t.onSelfInfo(packet.Payload)
	case gsteam.SyncCreateOK:
		t.onCreateOK(packet.Payload)
	case gsteam.SyncSelfAdd:
		t.expectMembershipSnapshot(now, true)
		t.log.Event("TEAM_SELF_ADD")
	case gsteam.SyncAddMember:
		t.onAddMember(packet.Payload, now)
	case gsteam.SyncLeave:
		t.onLeave(packet.Payload)
	case gsteam.SyncMemberState:
		t.onMemberState(packet.Payload)
	case gsteam.SyncChangeLeader:
		t.onChangeLeader(packet.Payload)
	default:
		t.log.Debug("TEAM_SUB_IGNORED", "sub", subMessage, "bytes", len(packet.Payload))
	}
	return true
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
	if repliedAt, seen := t.repliedTo[invite.LeaderID]; seen && now.Sub(repliedAt) < 30*time.Second {
		t.log.Event("TEAM_INVITE_SKIP", "reason", "already_replied", "leader", invite.Name)
		return
	}

	delay := randomDuration(t.random, t.config.TeamReplyDelayMin, t.config.TeamReplyDelayMax)
	if t.workflowGate != nil && !t.workflowGate() {
		delay = teamSendRetry
		t.log.Event("TEAM_INVITE_QUEUED", "reason", "item_workflow", "leader", invite.Name)
	}
	t.pendingInvite = invite
	t.pendingInviteReceivedAt = now
	t.pendingReplyAt = now.Add(delay)
	t.log.Event("TEAM_INVITE_ACCEPT_SCHEDULED", "leader", invite.Name, "delay_ms", delay.Milliseconds())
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
	for _, pending := range t.pendingJoins {
		if pending.request.PlayerID == request.PlayerID {
			return
		}
	}
	t.pendingJoins = append(t.pendingJoins, pendingTeamJoin{request: request, receivedAt: now})
	t.log.Event("TEAM_ACCEPT_MEMBER_QUEUED", "player", request.Name, "player_id", request.PlayerID)
}

// onSelfInfo cập nhật trạng thái đội của chính bot. Đây là bằng chứng duy nhất
// đáng tin cho biết bot đã ở trong đội.
func (t *TeamState) onSelfInfo(payload []byte) {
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
	if t.teamID == 0 {
		t.purpose = TeamPurposeNone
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
func (t *TeamState) onLeave(payload []byte) {
	playerID, ok := gsteam.ParseLeave(payload)
	if !ok {
		return
	}
	t.log.Event("TEAM_MEMBER_LEFT", "player_id", playerID)
	if t.selfPlayerID != 0 && playerID == t.selfPlayerID {
		t.log.Event("TEAM_LEFT", "team_id", t.teamID)
		t.teamID, t.leaderID, t.members = 0, 0, nil
		t.purpose = TeamPurposeNone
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
		t.log.Event("TEAM_DISBANDED", "team_id", t.teamID)
		t.teamID, t.leaderID, t.members = 0, 0, nil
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
		t.pendingReplyAt = now.Add(teamSendRetry)
		return false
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
	t.expectMembershipSnapshot(now, false)
	// Server không trả lời gì khi từ chối gói này, nên im lặng sau đây là bình
	// thường. Chỉ SELF_INFO tới mới xác nhận là đã vào đội.
	t.log.Event("TEAM_REPLY_SENT", "leader", invite.Name, "leader_id", invite.LeaderID, "accept", true)
	return true
}

func (t *TeamState) tickJoinRequest(now time.Time) bool {
	for len(t.pendingJoins) != 0 {
		pending := t.pendingJoins[0]
		if !pending.retryAt.IsZero() && now.Before(pending.retryAt) {
			return false
		}
		t.pendingJoins[0] = pendingTeamJoin{}
		t.pendingJoins = t.pendingJoins[1:]
		if now.Sub(pending.receivedAt) > teamRequestTTL || pending.request.PlayerID == 0 ||
			!t.allowed(pending.request.Name) || t.workflowGate != nil && !t.workflowGate() ||
			t.joinGate != nil && !t.joinGate(pending.request.Name) {
			t.log.Event("TEAM_JOIN_REQUEST_DROP", "player", pending.request.Name,
				"player_id", pending.request.PlayerID, "reason", "expired_or_policy_changed")
			continue
		}
		if err := t.send.Send(gsteam.BuildAcceptMember(pending.request.PlayerID, true)); err != nil {
			if SendThrottled(err) {
				pending.retryAt = now.Add(teamSendRetry)
				t.pendingJoins = append([]pendingTeamJoin{pending}, t.pendingJoins...)
				return true
			}
			t.log.Error("TEAM_ACCEPT_MEMBER_SEND_FAIL", "player", pending.request.Name, "error", err)
			t.lastStepError = err
			pending.retryAt = now.Add(teamSendRetry)
			t.pendingJoins = append([]pendingTeamJoin{pending}, t.pendingJoins...)
			return true
		}
		t.log.Event("TEAM_ACCEPT_MEMBER_SENT", "player", pending.request.Name)
		return true
	}
	return false
}

func (t *TeamState) ActionReady(now time.Time) bool {
	if t == nil {
		return false
	}
	joinReady := len(t.pendingJoins) != 0 &&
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
	t.purpose = TeamPurposeNone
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

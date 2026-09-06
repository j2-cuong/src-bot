package botbehavior

import (
	"errors"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsfriend"
	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gstong"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/organization"
)

// CashGranter xin GameServer nâng số bạc của một nhân vật lên một mốc.
//
// Tách khỏi ItemGranter vì hai thứ có vòng đời khác nhau: vật phẩm xin nhiều
// lần trong một phiên, còn bạc chỉ xin đúng lúc sắp lập tộc hoặc lập bang.
type CashGranter interface {
	RequestCash(role string, target uint64, now time.Time) (string, error)
}

// Organizer nối một phiên bot với bộ điều phối tổ chức dùng chung.
//
// Nó KHÔNG chứa logic nghiệp vụ: mọi quyết định nằm ở coordinator, còn đây chỉ
// làm ba việc — gom ảnh chụp trạng thái, gửi các gói coordinator giao, và giữ
// quyền di chuyển khi đang trong nghi thức.
type Organizer struct {
	config      Config
	log         *botlog.Logger
	send        Sender
	world       *gsworld.World
	character   *gschar.Tracker
	team        *TeamState
	mover       *Mover
	traveler    *Traveler
	coordinator *organization.Coordinator
	cash        CashGranter

	role       string
	generation uint64
	registered bool

	// selfPlayerID nhớ PlayerID của chính bot sau khi đã dò ra được bằng đường
	// vòng. Xem resolveSelfPlayerID.
	selfPlayerID gsscript.PlayerID

	// Nhu cầu ghép PT/bang gấp do chế độ tập kết PK đang bật.
	rallyNeedTeam   bool
	rallyPriorityAt time.Time

	lastCashRequest   time.Time
	cashRequestID     string
	lastState         string
	lastStateAt       time.Time
	pendingFriends    []pendingFriendRequest
	friends           map[uint32]gsfriend.State
	friendsKnown      bool
	pendingPlan       *pendingOrganizationPlan
	holding           bool
	stateRevision     uint64
	kinRosterRevision uint64
	tongBaseRevision  uint64
	// tongKinsRevision phải tồn tại vì organizationStaticSnapshotKey dùng các
	// revision này làm khoá cache. Thiếu nó thì ALL_KIN_INFO về xong mà ảnh chụp
	// tổ chức vẫn giữ bản cũ: Tong.RosterMeta.Known đứng ở false và danh sách
	// Tong.Kins không bao giờ được nạp.
	tongKinsRevision    uint64
	lastStepError       error
	pendingMemoAt       time.Time
	pendingMemoOK       bool
	pendingMemoReason   string
	pendingMemoValid    bool
	loginReadyAt        time.Time
	membershipProbeAt   time.Time
	membershipRetryAt   time.Time
	membershipRequestID uint32
	teamBindingToken    TeamBindingToken
	lastPushedTeamKnown bool

	// Keep organization packets in the session as well as the shared
	// coordinator. snapshot() is rebuilt every Tick, so omitting these fields
	// would overwrite the coordinator's freshly observed Kin/Tong state with
	// zero values before the FSM can act on it.
	kinState    gskin.State
	hasKinState bool
	kinRoster   *gskin.BaseInfo
	tongBase    *gstong.BaseInfo
	tongKins    *gstong.AllKinInfo
}

type pendingFriendRequest struct {
	name          string
	playerIndex   uint32
	receivedAt    time.Time
	generation    uint64
	mapGeneration uint64
}

type pendingOrganizationPlan struct {
	plan          organization.Plan
	taskID        TaskID
	generation    uint64
	mapGeneration uint64
	teamRevision  uint64
	cashRevision  uint64
	stateRevision uint64
	// started là true từ lúc gói ĐẦU TIÊN của kế hoạch đã rời máy. Xem validFor.
	started bool
}

const friendRequestTTL = 5 * time.Minute

// NewOrganizer tạo phần tổ chức cho một phiên. coordinator có thể nil, khi đó
// toàn bộ phần này im lặng đứng ngoài.
func NewOrganizer(config Config, log *botlog.Logger, send Sender, world *gsworld.World,
	character *gschar.Tracker, team *TeamState, mover *Mover, traveler *Traveler,
	coordinator *organization.Coordinator, cash CashGranter, role string, generation uint64) *Organizer {

	organizer := &Organizer{
		config:      config,
		log:         log,
		send:        send,
		world:       world,
		character:   character,
		team:        team,
		mover:       mover,
		traveler:    traveler,
		coordinator: coordinator,
		cash:        cash,
		role:        role,
		generation:  generation,
		friends:     make(map[uint32]gsfriend.State),
	}
	if coordinator != nil && role != "" {
		organizer.registered = coordinator.Register(role, generation)
		if organizer.registered {
			// Cổng nhận lời mời tổ đội chuyển sang tay coordinator: PT trong phase
			// này là tài nguyên tạm của nghi thức, nhận lời mời lạ giữa chừng là
			// mất người đúng lúc cần họ.
			team.SetInviteGate(func(inviter string) bool {
				// PT vừa bị admin giải tán để cho PK thì phải ĐỨNG NGOÀI ĐỘI.
				//
				// Coordinator cố tình mở cổng mời trong thời gian chờ tạo lại
				// ("Admin cooldown parties remain manually usable") để người
				// thật còn kéo tay được. Nhưng khi đang chạy hoạt động PK thì
				// đúng cái đó làm hỏng bài test: bot vừa rời PT xong lại nhận
				// lời mời và về đội cũ, mà đồng đội thì không đánh nhau được.
				if organizer.pkSoloRequired(time.Now()) {
					return false
				}
				allowed := coordinator.AllowTeamInvite(role, inviter)
				if allowed {
					organizer.syncRitualTeamPurpose()
				}
				return allowed
			})
			team.SetJoinGate(func(applicant string) bool {
				if organizer.pkSoloRequired(time.Now()) {
					return false
				}
				allowed := coordinator.AllowTeamJoin(role, applicant)
				if allowed {
					organizer.syncRitualTeamPurpose()
				}
				return allowed
			})
		}
	}
	return organizer
}

// Active cho biết nhân vật này có tham gia phần tổ chức không.
// TeamDismissedByAdmin cho biết PT cấu hình của bot này đang bị admin giải tán
// (hoặc còn trong thời gian chờ tạo lại).
//
// Phân biệt được điều này là bắt buộc: "chưa có PT vì chưa tới lượt ghép" thì
// phải thúc cho ghép, còn "chưa có PT vì admin cố ý tách ra để PK" thì phải
// giữ nguyên. Xử lý giống nhau là hỏng một trong hai.
func (o *Organizer) TeamDismissedByAdmin(now time.Time) bool {
	if o == nil || o.coordinator == nil || o.role == "" {
		return false
	}
	_, paused := o.coordinator.ConfiguredTeamPaused(o.role, now)
	return paused
}

// pkSoloRequired đúng khi bot phải đứng một mình để đánh nhau: hoạt động PK
// đang chạy VÀ PT cấu hình của nó vừa bị admin giải tán.
//
// Đồng thời đẩy hạn chờ tạo lại PT về phía trước, để một trận PK dài hơn mười
// phút không bị Coordinator lặng lẽ lập lại đội cũ ở giữa chừng.
func (o *Organizer) pkSoloRequired(now time.Time) bool {
	if o == nil || !ProcessRally().Enabled() {
		return false
	}
	if !o.TeamDismissedByAdmin(now) {
		return false
	}
	if o.coordinator != nil {
		o.coordinator.HoldConfiguredTeamPaused(o.role, now.Add(rallySoloHoldExtension))
	}
	return true
}

// RequestRallyPriority báo cho phần tổ chức rằng bot này đang bị GIỮ LẠI vì
// chưa có PT (needTeam) hoặc chưa có bang, trong khi chế độ tập kết PK đang
// bật và nó lẽ ra phải ở ngoài chiến trường.
//
// Chỉ ghi nhận nhu cầu và mốc thời gian, KHÔNG tự gửi gói: Coordinator mới là
// nơi nhìn được cả đàn để quyết ai vào PT nào. Mốc này cho phép nó ưu tiên
// những con đang kẹt thay vì xếp hàng theo thứ tự thường.
func (o *Organizer) RequestRallyPriority(needTeam bool, now time.Time) {
	if o == nil {
		return
	}
	o.rallyNeedTeam = needTeam
	o.rallyPriorityAt = now
}

// RallyPriority cho biết bot có đang cần được ghép gấp không, và cần PT hay
// chỉ cần bang. Nhu cầu hết hạn sau một khoảng ngắn để một lần tập kết cũ
// không giữ mức ưu tiên mãi.
func (o *Organizer) RallyPriority(now time.Time) (needTeam bool, urgent bool) {
	if o == nil || o.rallyPriorityAt.IsZero() {
		return false, false
	}
	if now.Sub(o.rallyPriorityAt) > rallyPriorityTTL {
		return false, false
	}
	return o.rallyNeedTeam, true
}

func (o *Organizer) Active() bool {
	return o != nil && o.registered
}

// ConfiguredTeamLeader trả về tên đội trưởng của PT cấu hình mà nhân vật này
// thuộc về. Đọc thẳng từ catalog tổ chức, không phụ thuộc đội trong game:
// trong chiến trường Tống Kim đội chưa lập lại xong thì server-team chưa tồn
// tại, nhưng vai trò đội trưởng VẪN phải rõ để chia vai dẫn tuyến.
func (o *Organizer) ConfiguredTeamLeader() (string, bool) {
	if o == nil || o.coordinator == nil {
		return "", false
	}
	return o.coordinator.ConfiguredTeamLeader(o.role)
}

// [FIX_TK_LEADER_ONLY_TEAM 2026-09-04] ConfiguredTeamMembers trả đồng đội PT
// của vai này (không kể chính nó), để đội trưởng biết phải mời ai vào tổ đội
// ở Hậu Doanh Tống Kim.
func (o *Organizer) ConfiguredTeamMembers() ([]string, bool) {
	if o == nil || o.coordinator == nil {
		return nil, false
	}
	return o.coordinator.ConfiguredTeamMembers(o.role)
}

// RitualActive is deliberately narrower than Active: it is true only while
// the coordinator has frozen this role into a Kin/Tong founding party.
func (o *Organizer) RitualActive() bool {
	return o.Active() && o.coordinator.RoleInRitual(o.role)
}

func (o *Organizer) syncRitualTeamPurpose() bool {
	if o == nil || o.team == nil || !o.RitualActive() {
		return false
	}
	purpose := TeamPurposeCreateClan
	if o.hasKinState && o.kinState.KinID != 0 {
		purpose = TeamPurposeCreateGuild
	}
	current := o.team.Binding()
	if current.OwnerToken == "organization:"+o.role && current.Purpose != purpose {
		// The ritual legitimately changes ownership purpose after Kin creation.
		// Preserve CAS semantics by releasing the exact old revision before the
		// same owner claims the Guild phase; never overwrite another owner.
		if !o.team.ReleaseBinding(o.teamBindingToken) {
			return false
		}
		o.teamBindingToken = TeamBindingToken{}
	}
	token, acquired := o.team.AcquireBinding(TeamBindingRequest{
		Purpose: purpose, PartyID: o.team.TeamID(), OwnerToken: "organization:" + o.role,
	})
	if acquired {
		o.teamBindingToken = token
	}
	return acquired
}

func (o *Organizer) releaseRitualTeamBinding() {
	if o == nil || o.team == nil || !o.teamBindingToken.Valid() {
		return
	}
	if o.team.ReleaseBinding(o.teamBindingToken) {
		o.teamBindingToken = TeamBindingToken{}
	}
}

// MembershipKnown prevents the login-time zero value from being mistaken for
// an authoritative "no Kin" state. Bot orchestration waits for KINSTATE before
// allowing the organization FSM to create or rebuild any party.
func (o *Organizer) MembershipKnown() bool {
	if o != nil && o.Active() {
		o.refreshMembershipFromViews()
	}
	return !o.Active() || o.hasKinState
}

func (o *Organizer) MarkLoginReady(now time.Time) {
	if o != nil {
		// The legacy friend stream has no end marker. Login completion therefore
		// cannot prove that an empty local list is an authoritative empty list.
		o.loginReadyAt = now
		o.invalidateTaskPendingMemo()
	}
}

// SettleMembership asks GS for authoritative membership. Packet silence is not
// evidence of KinID=0 and therefore never opens organization mutation.
func (o *Organizer) SettleMembership(now time.Time) {
	if !o.Active() || o.hasKinState || o.loginReadyAt.IsZero() {
		return
	}
	o.refreshMembershipFromViews()
	if o.hasKinState {
		return
	}
	if (o.membershipProbeAt.IsZero() || now.Sub(o.membershipProbeAt) >= loginSnapshotHardDeadline) &&
		!now.Before(o.membershipRetryAt) {
		o.membershipRequestID = organizationRequestID(o.generation,
			uint32(now.UnixNano()), o.role)
		packet, buildErr := gsscript.BuildOrganizationMembershipQuery(o.membershipRequestID)
		if buildErr != nil {
			o.membershipRetryAt = now.Add(taskPollInterval)
			o.log.Error("ORG_MEMBERSHIP_PROBE_BUILD_FAIL", "error", buildErr)
			return
		}
		if err := o.send.Send(packet); err != nil {
			o.membershipRetryAt = now.Add(taskPollInterval)
			if !SendThrottled(err) {
				o.log.Error("ORG_MEMBERSHIP_PROBE_FAIL", "error", err)
			}
		} else {
			o.membershipProbeAt = now
			o.membershipRetryAt = now.Add(loginSnapshotHardDeadline)
			o.log.Event("ORG_MEMBERSHIP_PROBE_SENT", "request_id", o.membershipRequestID)
		}
	}
}

func organizationRequestID(generation uint64, nonce uint32, role string) uint32 {
	value := uint32(generation) ^ uint32(generation>>32) ^ nonce
	for _, char := range []byte(strings.ToLower(strings.TrimSpace(role))) {
		value ^= uint32(char)
		value *= 16777619
	}
	if value == 0 {
		return 1
	}
	return value
}

func (o *Organizer) FriendSnapshot() ([]gsfriend.State, bool) {
	if o == nil || !o.friendsKnown {
		return nil, false
	}
	friends := make([]gsfriend.State, 0, len(o.friends))
	for _, friend := range o.friends {
		friends = append(friends, friend)
	}
	return friends, true
}

// State trả về tên trạng thái gần nhất coordinator báo về, dùng cho log định kỳ.
func (o *Organizer) State() string {
	if o == nil {
		return ""
	}
	return o.lastState
}

// TaskPending keeps organization/login work ahead of item workflows even on
// ticks where the coordinator is waiting for another synchronized role.
func (o *Organizer) TaskPending(now time.Time) (bool, string) {
	if !o.Active() {
		return false, ""
	}
	defer o.drainEvents()
	if o.pendingMemoValid && o.pendingMemoAt.Equal(now) {
		return o.pendingMemoOK, o.pendingMemoReason
	}
	o.refreshMembershipFromViews()
	if len(o.pendingFriends) != 0 {
		return o.cacheTaskPending(now, true, "friend_reply")
	}
	o.pushSnapshotToCoordinator(now)
	pending, reason := o.coordinator.RoleTaskPending(o.role, now)
	if pending && o.RitualActive() {
		o.syncRitualTeamPurpose()
	} else {
		if !pending {
			o.holding = false
			o.pendingPlan = nil
		}
		o.releaseRitualTeamBinding()
	}
	return o.cacheTaskPending(now, pending, reason)
}

func (o *Organizer) cacheTaskPending(now time.Time, pending bool, reason string) (bool, string) {
	o.pendingMemoAt = now
	o.pendingMemoOK = pending
	o.pendingMemoReason = reason
	o.pendingMemoValid = true
	return pending, reason
}

func (o *Organizer) invalidateTaskPendingMemo() {
	if o != nil {
		o.pendingMemoValid = false
	}
}

func (o *Organizer) Holding() bool {
	return o != nil && o.holding
}

func (o *Organizer) CashAvailable() bool {
	return o != nil && o.cash != nil
}

func (o *Organizer) NeedsCash() bool {
	return o != nil && o.coordinator != nil && o.coordinator.RoleNeedsCash(o.role)
}

func (o *Organizer) TakeStepError() (string, bool) {
	if o == nil || o.lastStepError == nil {
		return "", false
	}
	detail := o.lastStepError.Error()
	o.lastStepError = nil
	return detail, true
}

// Close gỡ phiên khỏi bộ điều phối.
func (o *Organizer) Close() {
	if o == nil {
		return
	}
	o.releaseRitualTeamBinding()
	if !o.registered {
		return
	}
	o.coordinator.Unregister(o.role, o.generation)
	o.drainEvents()
	o.registered = false
	o.pendingPlan = nil
	o.holding = false
	o.invalidateTaskPendingMemo()
}

// Handle nạp các gói tộc/bang/script cho coordinator. Trả về true khi gói thuộc
// về phần này.
func (o *Organizer) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if o == nil || !o.registered {
		return false
	}
	defer o.drainEvents()
	o.invalidateTaskPendingMemo()
	switch packet.Protocol {
	case gsfriend.ProtocolApplyS2C:
		o.stateRevision++
		o.handleFriendRequest(packet.Payload, now)
		return true
	case gsfriend.ProtocolAddedS2C:
		o.stateRevision++
		o.handleFriendAdded(packet.Payload)
		return true
	case gsfriend.ProtocolLoginNoNameS2C:
		o.stateRevision++
		o.handleFriendLoginNoName(packet.Payload)
		return true
	case gsfriend.ProtocolLoginNameS2C:
		o.stateRevision++
		o.handleFriendLoginName(packet.Payload)
		return true
	case gsfriend.ProtocolOneDataS2C:
		o.stateRevision++
		o.handleFriendOneData(packet.Payload)
		return true
	case gsfriend.ProtocolOnlineS2C:
		o.stateRevision++
		o.handleFriendOnline(packet.Payload)
		return true
	case gsfriend.ProtocolDeleteS2C:
		o.stateRevision++
		o.handleFriendDelete(packet.Payload)
		return true
	case gsfriend.ProtocolOfflineS2C:
		o.stateRevision++
		o.handleFriendOffline(packet.Payload)
		return true
	case gskin.ProtocolS2C:
		o.stateRevision++
		o.handleKin(packet.Payload, now)
		return true
	case gstong.ProtocolS2C:
		o.stateRevision++
		o.handleTong(packet.Payload)
		return true
	case gsscript.ProtocolS2C:
		o.handleScriptCall(packet.Payload, now)
		return true
	}
	return false
}

func (o *Organizer) handleFriendRequest(payload []byte, now time.Time) {
	request, ok := gsfriend.ParseRequest(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_REQUEST_PARSE_FAIL", "bytes", len(payload))
		return
	}
	o.log.Event("ORG_FRIEND_REQUEST_RECEIVED", "from", request.SourceName,
		"source_player_index", request.SourcePlayerIndex)
	if !o.coordinator.AllowFriendship(o.role, request.SourceName) {
		o.log.Event("ORG_FRIEND_REQUEST_SKIP", "from", request.SourceName,
			"reason", "not_configured_peer")
		return
	}
	mapGeneration := uint64(0)
	if o.world != nil {
		mapGeneration = o.world.MapGeneration()
	}
	current := pendingFriendRequest{
		name: request.SourceName, playerIndex: request.SourcePlayerIndex,
		receivedAt: now, generation: o.generation, mapGeneration: mapGeneration,
	}
	for index, pending := range o.pendingFriends {
		if strings.EqualFold(pending.name, request.SourceName) ||
			pending.playerIndex == request.SourcePlayerIndex {
			o.pendingFriends[index] = current
			return
		}
	}
	o.pendingFriends = append(o.pendingFriends, current)
	o.log.Event("ORG_FRIEND_REQUEST_QUEUED", "from", request.SourceName,
		"source_player_index", request.SourcePlayerIndex)
}

func (o *Organizer) handleFriendAdded(payload []byte) {
	added, ok := gsfriend.ParseAdded(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_ADDED_PARSE_FAIL", "bytes", len(payload))
		return
	}
	o.coordinator.ConfirmFriendship(o.role, o.generation, added.Name)
	o.friendsKnown = true
	o.friends[added.PlayerID] = gsfriend.State{
		PlayerID: added.PlayerID, PlayerIndex: added.PlayerIndex,
		Name: added.Name, Online: added.PlayerIndex != 0,
	}
	o.log.Event("ORG_FRIEND_ADDED", "friend", added.Name,
		"player_id", added.PlayerID, "player_index", added.PlayerIndex)
}

func (o *Organizer) handleFriendLoginNoName(payload []byte) {
	friend, ok := gsfriend.ParseLoginNoName(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_LOGIN_PARSE_FAIL", "protocol", gsfriend.ProtocolLoginNoNameS2C,
			"bytes", len(payload))
		return
	}
	if current, exists := o.friends[friend.PlayerID]; exists && friend.Name == "" {
		friend.Name = current.Name
	}
	o.recordFriendState(friend)
}

func (o *Organizer) handleFriendLoginName(payload []byte) {
	friend, ok := gsfriend.ParseLoginName(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_LOGIN_PARSE_FAIL", "protocol", gsfriend.ProtocolLoginNameS2C,
			"bytes", len(payload))
		return
	}
	o.recordFriendState(friend)
}

func (o *Organizer) handleFriendOneData(payload []byte) {
	friend, ok := gsfriend.ParseOneData(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_DATA_PARSE_FAIL", "bytes", len(payload))
		return
	}
	o.recordFriendState(friend)
}

func (o *Organizer) handleFriendOnline(payload []byte) {
	playerID, playerIndex, ok := gsfriend.ParsePresence(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_ONLINE_PARSE_FAIL", "bytes", len(payload))
		return
	}
	friend := o.friends[playerID]
	friend.PlayerID = playerID
	friend.PlayerIndex = playerIndex
	friend.Online = playerIndex != 0
	o.recordFriendState(friend)
}

func (o *Organizer) handleFriendDelete(payload []byte) {
	playerID, ok := gsfriend.ParsePlayerID(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_DELETE_PARSE_FAIL", "bytes", len(payload))
		return
	}
	friend := o.friends[playerID]
	delete(o.friends, playerID)
	if friend.Name != "" {
		o.coordinator.ForgetFriendship(o.role, o.generation, friend.Name)
	}
}

func (o *Organizer) handleFriendOffline(payload []byte) {
	playerID, ok := gsfriend.ParsePlayerID(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_OFFLINE_PARSE_FAIL", "bytes", len(payload))
		return
	}
	friend := o.friends[playerID]
	friend.PlayerID = playerID
	friend.PlayerIndex = 0
	friend.Online = false
	o.recordFriendState(friend)
}

func (o *Organizer) recordFriendState(friend gsfriend.State) {
	if o == nil || friend.PlayerID == 0 {
		return
	}
	o.friends[friend.PlayerID] = friend
	o.friendsKnown = true
	if friend.Name != "" && o.coordinator != nil {
		o.coordinator.ConfirmFriendship(o.role, o.generation, friend.Name)
	}
}

func (o *Organizer) handleKin(payload []byte, now time.Time) {
	message, ok := gskin.SubMessage(payload)
	if !ok {
		o.log.Error("ORG_KIN_PACKET_SHORT", "bytes", len(payload))
		return
	}
	switch message {
	case gskin.MessageKinState:
		state, err := gskin.ParseState(payload)
		if err != nil {
			o.log.Error("ORG_KIN_STATE_PARSE_FAIL", "error", err)
			return
		}
		o.applyAuthoritativeMembership(state, "kinstate")
		o.log.Event("ORG_KIN_SYNC",
			"kin_id", uint32(state.KinID), "member_id", uint32(state.MemberID),
			"tong_id", uint32(state.TongID), "figure", state.Figure.Name())
	case gskin.MessageBaseInfo:
		info, err := gskin.ParseBaseInfo(payload)
		if err != nil {
			o.log.Error("ORG_KIN_BASEINFO_PARSE_FAIL", "error", err,
				"bytes", len(payload), "hex", hexPreview(payload, 64))
			return
		}
		copied := info
		o.kinRoster = &copied
		o.kinRosterRevision++
		o.refreshMembershipFromViews()
		o.coordinator.ObserveKinRoster(o.role, o.generation, info)
		o.log.Event("ORG_KIN_ROSTER",
			"kin_id", uint32(info.KinID), "kin", info.Name,
			"declared", info.MemberCount, "parsed", len(info.Members),
			"occupancy", info.Occupancy())
	case gskin.MessageClientExecute:
		// Callback của CẢ tộc lẫn bang đều đi qua đường này: TongClientExcute
		// fan-out qua từng tộc rồi gọi ExcuteKinClientScript.
		value, err := gskin.ParseClientExecute(payload)
		if err != nil {
			o.log.Error("ORG_KIN_CALLBACK_DECODE_FAIL", "error", err,
				"bytes", len(payload), "hex", hexPreview(payload, 96))
			return
		}
		event, ok := gsscript.CallbackEventFromValue(value)
		if !ok {
			o.log.Debug("ORG_CALLBACK_UNSTRUCTURED", "source", "s2c_kin", "value", value.String())
			return
		}
		o.onCallback(event, "s2c_kin", now)
	}
}

func (o *Organizer) handleTong(payload []byte) {
	message, ok := gstong.SubMessage(payload)
	if !ok {
		o.log.Error("ORG_TONG_PACKET_SHORT", "bytes", len(payload))
		return
	}
	switch message {
	case gstong.MessageBaseInfo:
		info, err := gstong.ParseBaseInfo(payload)
		if err != nil {
			o.log.Error("ORG_TONG_BASEINFO_PARSE_FAIL", "error", err, "bytes", len(payload))
			return
		}
		copied := info
		o.tongBase = &copied
		o.tongBaseRevision++
		o.refreshMembershipFromViews()
		o.coordinator.ObserveTongBase(o.role, o.generation, info)
		o.log.Event("ORG_TONG_SYNC",
			"tong_id", uint32(info.TongID), "tong", info.Name,
			"master_kin_id", uint32(info.MasterKinID))
	case gstong.MessageAllKinInfo:
		info, err := gstong.ParseAllKinInfo(payload)
		if err != nil {
			o.log.Error("ORG_TONG_ALLKIN_PARSE_FAIL", "error", err,
				"bytes", len(payload), "hex", hexPreview(payload, 64))
			return
		}
		copied := info
		o.tongKins = &copied
		o.tongKinsRevision++
		o.coordinator.ObserveTongKins(o.role, o.generation, info)
		for _, entry := range info.Kins {
			o.log.Debug("ORG_TONG_KIN",
				"kin_id", uint32(entry.KinID), "kin", entry.Name,
				"figure", entry.TongFigure.Name(), "members", entry.MemberCount)
		}
		o.log.Event("ORG_TONG_KINS", "count", info.Count())
	}
}

func (o *Organizer) handleScriptCall(payload []byte, now time.Time) {
	event, err := gsscript.ParseCallback(payload)
	if err != nil {
		// Bảng tag Lua là phần DUY NHẤT của phase này chưa kiểm chứng được từ mã
		// nguồn. Ghi hex thô để một lần chạy thật là đủ đối chiếu.
		o.log.Error("ORG_SCRIPTCALL_DECODE_FAIL", "error", err,
			"bytes", len(payload), "hex", hexPreview(payload, 128))
		return
	}
	o.HandleScriptCallback(event, now)
}

// HandleScriptCallback consumes one already-decoded protocol-204 event. Bot
// dispatches the same immutable event to every subscriber before returning.
func (o *Organizer) HandleScriptCallback(event gsscript.CallbackEvent, now time.Time) bool {
	if o == nil || !o.registered {
		return false
	}
	defer o.drainEvents()
	o.invalidateTaskPendingMemo()
	o.onCallback(event, "s2c_scriptcall", now)
	return true
}

// beginFenceBestEffort dựng hàng rào PENDING cho hành động một-lần của tộc/bang
// (lập tộc, vào bang). Best-effort: không có store hoặc ghi lỗi thì trả false —
// caller chỉ bỏ qua log, KHÔNG chặn gửi gói (hành vi thiếu DB giữ nguyên).
func (o *Organizer) beginFenceBestEffort(kind string) bool {
	return gameStateBeginFenceRole(o.role, kind)
}

// onCallback định tuyến một lời gọi script từ server.
//
// Callback chỉ là GỢI Ý để đánh thức FSM; postcondition thật luôn là gói đồng bộ
// đầy đủ. Riêng hai lời mời thì bắt buộc phải đọc ở đây vì chúng không xuất hiện
// trong bất kỳ gói trạng thái nào.
func (o *Organizer) onCallback(callback gsscript.CallbackEvent, source string, now time.Time) {
	name := callback.Name()
	debug := callback.DebugString()
	// Chỉ ghi mức Event cho callback của tộc/bang. `CallClientScript` là đường
	// chung của rất nhiều thứ trong game, ghi hết ở mức Event là log ngập.
	organizationCallback := strings.HasPrefix(name, "Kin:") ||
		strings.HasPrefix(name, "Tong:") || strings.HasPrefix(name, "Relation:Bot")
	if organizationCallback {
		o.stateRevision++
		o.log.Event("ORG_CALLBACK", "source", source, "name", name, "args", debug)
	} else {
		o.log.Debug("ORG_CALLBACK", "source", source, "name", name, "args", debug)
	}

	switch name {
	case "Relation:BotMembership_C2":
		requestID, okRequest := callback.Uint32(0)
		kinID, okKin := callback.Uint32(1)
		memberID, okMember := callback.Uint32(2)
		tongID, okTong := callback.Uint32(3)
		figure, okFigure := callback.Int(4)
		if !okRequest || !okKin || !okMember || !okTong || !okFigure {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		if requestID != o.membershipRequestID || requestID == 0 {
			o.log.Event("ORG_MEMBERSHIP_RESULT_STALE", "request_id", requestID,
				"expected_request_id", o.membershipRequestID)
			return
		}
		state := gskin.State{KinID: gsscript.KinID(kinID),
			MemberID: gsscript.KinMemberID(memberID), TongID: gsscript.TongID(tongID),
			Figure: gskin.Figure(figure)}
		o.applyAuthoritativeMembership(state, "query")
		o.membershipRequestID = 0
		o.membershipRetryAt = time.Time{}

	case "Relation:BotAddResult_C2":
		requestID, okRequest := callback.Uint32(0)
		target, okTarget := callback.String(1)
		relationType, okType := callback.Int(2)
		result, okResult := callback.Int(3)
		if !okRequest || !okTarget || !okType || !okResult || relationType != 0 {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.coordinator.OnFriendshipResult(o.role, o.generation, target, requestID, result, now)

	case "Kin:CreateKinResult_C2":
		// Kin:CreateKinResult_C2(szKinName, nAttempt, nResult, szReason)
		kinName, okName := callback.String(0)
		attempt, okAttempt := callback.Int(1)
		result, okResult := callback.Int(2)
		reason, okReason := callback.String(3)
		if !okName || !okResult || !okReason || !okAttempt {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.coordinator.OnKinCreateResult(o.role, o.generation, kinName, result, attempt, reason, now)

	case "Kin:CreateKin_C2":
		kinName, ok := callback.String(0)
		if !ok || strings.TrimSpace(kinName) == "" {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		// [FIX_FENCE_BEGIN 2026-09-05] Server xác nhận tộc đã lập: chốt state
		// vĩnh viễn + hoàn tất hàng rào ngay tại đây (đừng chờ vòng sync 5 phút
		// — crash trong khoảng đó là mất bằng chứng tức thời).
		gameStateMarkPermanent(o.role, "kin_created_done")
		gameStateCompleteFenceRole(o.role, gameStateFenceKinCreate)
		o.coordinator.OnKinCreated(o.role, o.generation, kinName, now)

	case "Tong:CreateTong_C2":
		tongName, ok := callback.String(0)
		if !ok || strings.TrimSpace(tongName) == "" {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		gameStateMarkPermanent(o.role, "tong_joined_done")
		gameStateCompleteFenceRole(o.role, gameStateFenceTongJoin)
		o.coordinator.OnTongCreated(o.role, o.generation, tongName, now)

	case "Kin:InviteAdd_C2":
		// Kin:InviteAdd_C2(nKinId, nExcutorId, szKinName, szInviterName)
		kinID, okKin := callback.Uint32(0)
		inviter, okInviter := callback.Uint32(1)
		kinName, okName := callback.String(2)
		inviterName, okWho := callback.String(3)
		if !okKin || !okInviter || !okName || !okWho {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.coordinator.OnKinInvite(o.role, o.generation,
			gsscript.KinID(kinID), gsscript.KinMemberID(inviter), kinName, inviterName, now)

	case "Kin:MemberAdd_C2":
		// The callback is emitted only after GC adds the member.
		if _, ok := callback.Uint32(2); !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinMemberAdded(o.role, o.generation)

	case "Kin:Member2Regular_C2":
		// Kin:Member2Regular_C2(nMemberId, szPlayerName)
		memberID, ok := callback.Uint32(0)
		if !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinMemberPromoted(o.role, o.generation, gsscript.KinMemberID(memberID))

	case "Kin:SetAssistant_C2":
		// SetAssistant_C2 is a post-mutation callback; it has no result field.
		if _, ok := callback.Uint32(1); !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinAssistantSet(o.role, o.generation, now)

	case "Tong:InviteAdd_C2":
		// Tong:InviteAdd_C2(nInviterPlayerId, szTongName, szInviterName)
		inviterID, okID := callback.Uint32(0)
		tongName, okName := callback.String(1)
		inviterName, okWho := callback.String(2)
		if !okID || !okName || !okWho {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", name, "args", debug)
			return
		}
		o.coordinator.OnTongInvite(o.role, o.generation,
			gsscript.PlayerID(inviterID), tongName, inviterName, now)
	}
}

// DiscardTaskPlan forces the coordinator to re-plan after team state changes// that are not reflected in the local snapshot revision until a later ACK.
// DiscardTaskPlan bỏ kế hoạch đang giữ để coordinator lập lại.
//
// KHÔNG lọc theo taskID nữa, cùng lý do đã ghi ở validFor: ô kế hoạch thuộc về
// nhân vật chứ không thuộc về làn nào. Nơi gọi chỉ gọi hàm này khi vừa làm một
// việc thật sự làm kế hoạch cũ hết giá trị (gửi xong một lượt tổ đội, hoặc phát
// hiện xung đột ràng buộc tổ đội), và việc đó đúng với mọi làn.
func (o *Organizer) DiscardTaskPlan(taskID TaskID, reason string) {
	if o == nil || o.pendingPlan == nil {
		return
	}
	if o.log != nil {
		o.log.Event("ORG_PLAN_DISCARDED", "task_id", taskID,
			"state", o.pendingPlan.plan.State, "reason", reason)
	}
	o.pendingPlan = nil
	o.holding = false
	o.invalidateTaskPendingMemo()
}

// PrimeTaskPlan lets the coordinator freeze a founding party before the
// session claims its team binding. It never executes the returned plan.
func (o *Organizer) PrimeTaskPlan(taskID TaskID, now time.Time) bool {
	if !o.Active() {
		return false
	}
	o.refreshMembershipFromViews()
	if o.pendingPlan != nil && !o.pendingPlan.validFor(o) {
		o.log.Event("ORG_PLAN_INVALIDATED", "task_id", taskID,
			"plan_task_id", o.pendingPlan.taskID, "state", o.pendingPlan.plan.State)
		o.pendingPlan = nil
	}
	if o.pendingPlan == nil {
		plan := o.coordinator.Plan(o.role, o.snapshot(), now)
		o.drainEvents()
		o.holding = plan.Hold
		o.pendingPlan = newPendingOrganizationPlan(o, taskID, plan)
	}
	return true
}

// Tick chạy một nhịp của phần tổ chức. Trả về true khi coordinator đã giao việc
// để task ưu tiên thấp hơn không khởi động trong cùng nhịp.
func (o *Organizer) TickForTask(taskID TaskID, now time.Time) bool {
	if !o.Active() {
		return false
	}
	defer o.invalidateTaskPendingMemo()
	o.lastStepError = nil
	if !o.PrimeTaskPlan(taskID, now) {
		return false
	}
	plan := &o.pendingPlan.plan
	if plan.Empty() && o.tickPendingFriendRequest(now) {
		o.holding = false
		o.pendingPlan = nil
		return true
	}

	if plan.State != "" && plan.State != o.lastState {
		previous := o.lastState
		enteredAt := o.lastStateAt
		o.lastState = plan.State
		o.lastStateAt = now
		logFSMTransition(o.log, "organization", previous, plan.State, plan.Reason,
			now, enteredAt,
			"task_id", taskID,
			"generation", o.generation,
			"hold", plan.Hold,
			"packet_count", len(plan.Packets),
			"travel", plan.Travel,
			"travel_map", plan.TravelMapID,
			"cash_target", plan.CashTarget)
	}
	if len(plan.Packets) > 0 {
		packet := plan.Packets[0]
		// [FIX_FENCE_BEGIN 2026-09-05] Lập tộc / vào bang là hành động một-lần:
		// dựng hàng rào PENDING TRƯỚC GÓI ĐẦU TIÊN của plan (pendingPlan.started
		// còn false), để crash giữa chừng thì lần start sau thấy PENDING trong
		// pending_op và đối soát bằng bằng chứng thay vì gửi lại từ đầu.
		// BeginOp idempotent nên gọi lại không sinh bản ghi trùng.
		if !o.pendingPlan.started {
			fenceKind := ""
			switch {
			case plan.KinMutation.Kind == organization.KinMutationCreate:
				fenceKind = gameStateFenceKinCreate
			case plan.TongMutation.Kind == organization.TongMutationCreate ||
				plan.TongMutation.Kind == organization.TongMutationInvite:
				fenceKind = gameStateFenceTongJoin
			}
			if fenceKind != "" && gameStateStore() != nil {
				// [FIX_FENCE_LIVENESS 2026-09-06] Một lượt BeginOp duy nhất.
				// Bản cũ gọi beginFenceBestEffort HAI lần cho cùng một fence
				// (một lần để log, một lần để gate) — hai round-trip MySQL đồng
				// bộ trên đường phát gói.
				//
				// recordBlocked = DB đã có fence cũ (COMPLETED/PENDING). Điểm
				// gọi này chỉ tới được khi organization plan nói tộc/bang CHƯA
				// tồn tại theo ảnh chụp server, nên bằng chứng thắng bản ghi:
				// đi tiếp, đừng treo nghi thức lập tộc/bang vĩnh viễn.
				ok, recordBlocked := gameStateBeginFenceRoleDetailed(o.role, fenceKind)
				switch {
				case ok:
					o.log.Event("ORG_FENCE_BEGIN", "fence", fenceKind,
						"plan_state", plan.State)
				case recordBlocked:
					o.log.Event("ORG_FENCE_EVIDENCE_OVERRIDE", "fence", fenceKind,
						"plan_state", plan.State,
						"reason", "db_record_says_done_but_server_evidence_says_pending")
				default:
					// DB lỗi thì giữ plan, không phát gói một-lần khi chưa có PENDING.
					return true
				}
			}
		}
		if err := o.send.Send(packet); err != nil {
			if SendThrottled(err) {
				return true
			}
			o.log.Error("ORG_SEND_FAIL", "state", plan.State, "error", err)
			o.lastStepError = err
			o.pendingPlan = nil
			return true
		}
		o.log.Debug("ORG_PACKET_SENT",
			"state", plan.State, "protocol", packet[0], "bytes", len(packet),
			"hex", hexPreview(packet, 64))
		plan.Packets = plan.Packets[1:]
		// Từ đây kế hoạch là một chuỗi ĐANG DỞ: phần còn lại của nó chỉ tồn tại
		// trong ô này. Đánh dấu để validFor không cho số hiệu bản ghi — thứ mà
		// chính gói vừa gửi làm đổi — đá nó ra giữa chừng.
		o.pendingPlan.started = true
		if len(plan.Packets) == 0 {
			o.coordinator.ConfirmPlanSent(o.role, o.generation, *plan, now)
			o.drainEvents()
		}
		return true
	}
	if plan.CashTarget > 0 {
		if err := o.requestCash(plan.CashTarget, now); err != nil {
			o.lastStepError = err
			o.pendingPlan = nil
			return true
		}
		plan.CashTarget = 0
		return true
	}

	switch {
	case plan.Travel:
		targetMapID := plan.TravelMapID
		if targetMapID == 0 {
			targetMapID = o.config.OrganizationMapID
		}
		if o.mover.Busy() {
			o.mover.Tick(now)
		} else {
			o.traveler.TickTo(now, targetMapID)
		}
		if err := o.traveler.TakeSendError(); err != nil {
			o.lastStepError = err
		}
		if err := o.mover.TakeSendError(); err != nil {
			o.lastStepError = err
		}
		o.pendingPlan = nil
		return true
	case plan.Hold:
		if o.mover.Busy() {
			o.mover.Stop(now, "organization_hold")
		}
		o.pendingPlan = nil
		return true
	}
	o.pendingPlan = nil
	o.holding = false
	return false
}

func newPendingOrganizationPlan(o *Organizer, taskID TaskID,
	plan organization.Plan) *pendingOrganizationPlan {

	pending := &pendingOrganizationPlan{plan: plan, taskID: taskID}
	if o == nil {
		return pending
	}
	pending.generation = o.generation
	pending.stateRevision = o.stateRevision
	if o.world != nil {
		pending.mapGeneration = o.world.MapGeneration()
	}
	if o.team != nil {
		pending.teamRevision = o.team.Revision()
	}
	if o.character != nil {
		pending.cashRevision = o.character.CashRevision()
	}
	return pending
}

// validFor cho biết kế hoạch đang giữ còn dùng được không.
//
// HAI THỨ ĐÃ BỊ BỎ KHỎI VỊ TỪ NÀY, VÀ ĐÂY LÀ LÝ DO.
//
// 1) taskID. Coordinator.Plan(role, snapshot, now) KHÔNG nhận taskID — kế hoạch
// mô tả việc của NHÂN VẬT, còn taskID chỉ là làn nào của bộ lập lịch đang đẩy
// nó. Giữ đúng một ô kế hoạch rồi đuổi nó mỗi khi làn khác hỏi tới là biến một
// dữ liệu thuộc về nhân vật thành thứ thuộc về task. Hai làn tổ chức chạy xen
// kẽ nhau — AUTO_ACCEPT_NORMAL_TEAM (task_adapters.go:1709) và nhóm
// CLAN_*/GUILD_* (task_adapters.go:1330) — nên mỗi bên xoá kế hoạch của bên kia
// đúng một nhịp một lần. Đo trên log 01/09/2026: 2.582 dòng
// ORG_PLAN_INVALIDATED, trong đó AUTO_ACCEPT_NORMAL_TEAM 1.518 và
// CLAN_APPOINT_OFFICERS 1.423 — hai con số gần bằng nhau là dấu hiệu kinh điển
// của một cặp đối xứng, không phải của hai lỗi riêng lẻ.
//
// 2) Các số hiệu bản ghi (stateRevision/teamRevision/cashRevision) SAU KHI kế
// hoạch đã bắt đầu gửi. TickForTask đẩy MỘT gói mỗi nhịp và chỉ gọi
// ConfirmPlanSent khi hàng gói đã cạn. Một kế hoạch nhiều gói vì thế cần vài
// nhịp liên tiếp giữ nguyên ô kế hoạch. Nhưng chính gói vừa gửi làm server trả
// về trạng thái tổ đội mới, tức teamRevision đổi, tức kế hoạch tự huỷ mình ở
// nhịp kế — rồi được dựng lại từ đầu và gửi lại đúng gói đầu tiên. Vòng đó
// không bao giờ tới được ConfirmPlanSent, nên gia tộc và bang hội đứng nguyên
// tại một bước trong khi vẫn đều đặn phát gói.
//
// Còn giữ nguyên: generation và mapGeneration. Đổi phiên hoặc đổi bản đồ thì
// kế hoạch cũ vô nghĩa thật, và đó là hai thứ bot KHÔNG tự gây ra bằng chính
// gói của mình.
//
// Muốn bỏ kế hoạch giữa chừng thì gọi thẳng DiscardTaskPlan — nơi gọi biết rõ
// mình đang bỏ cái gì, khác hẳn với việc bị số hiệu bản ghi đá ra.
func (pending *pendingOrganizationPlan) validFor(o *Organizer) bool {
	if pending == nil || o == nil || pending.generation != o.generation {
		return false
	}
	if o.world != nil && pending.mapGeneration != o.world.MapGeneration() {
		return false
	}
	if pending.started {
		return true
	}
	if pending.stateRevision != o.stateRevision {
		return false
	}
	if o.team != nil && pending.teamRevision != o.team.Revision() {
		return false
	}
	return o.character == nil || pending.cashRevision == o.character.CashRevision()
}

func (o *Organizer) tickPendingFriendRequest(now time.Time) bool {
	if o == nil || len(o.pendingFriends) == 0 {
		return false
	}
	pending := o.pendingFriends[0]
	mapGeneration := uint64(0)
	if o.world != nil {
		mapGeneration = o.world.MapGeneration()
	}
	if pending.generation != o.generation || pending.mapGeneration != mapGeneration ||
		now.Sub(pending.receivedAt) > friendRequestTTL ||
		pending.playerIndex == 0 || !o.coordinator.AllowFriendship(o.role, pending.name) {
		o.pendingFriends[0] = pendingFriendRequest{}
		o.pendingFriends = o.pendingFriends[1:]
		o.log.Event("ORG_FRIEND_REQUEST_EXPIRED", "from", pending.name,
			"source_player_index", pending.playerIndex, "generation", pending.generation)
		return false
	}
	if err := o.send.Send(gsfriend.BuildAccept(pending.playerIndex)); err != nil {
		if SendThrottled(err) {
			return true
		}
		o.log.Error("ORG_FRIEND_REQUEST_ACCEPT_FAIL", "from", pending.name, "error", err)
		o.lastStepError = err
		return true
	}
	o.pendingFriends = o.pendingFriends[1:]
	o.log.Event("ORG_FRIEND_REQUEST_ACCEPTED", "from", pending.name,
		"source_player_index", pending.playerIndex)
	return true
}

// requestCash xin cấp bạc, có tiết chế để một lỗi không biến thành vòng lặp.
func (o *Organizer) requestCash(target uint64, now time.Time) error {
	if o.cash == nil {
		return nil
	}
	if !o.lastCashRequest.IsZero() && now.Sub(o.lastCashRequest) < o.config.OrganizationCashInterval {
		return nil
	}
	requestID, err := o.cash.RequestCash(o.role, target, now)
	if err != nil {
		o.log.Error("ORG_CASH_REQUEST_FAIL", "target", target, "error", err)
		return err
	}
	o.lastCashRequest = now
	o.cashRequestID = requestID
	o.log.Event("ORG_CASH_REQUESTED", "target", target, "request", requestID,
		"current", o.character.State().Cash)
	return nil
}

// OnMapChanged chuyển tiếp việc đổi map cho phần đi lại.
func (o *Organizer) OnMapChanged(now time.Time) {
	if o == nil {
		return
	}
	o.pendingPlan = nil
	o.holding = false
	if o.traveler == nil {
		return
	}
	o.traveler.OnMapChanged(now)
}

// pushSnapshotToCoordinator keeps membership/team state current without
// constructing a packet plan that this read-only path cannot send.
func (o *Organizer) pushSnapshotToCoordinator(now time.Time) {
	if o == nil || o.coordinator == nil || !o.registered {
		return
	}
	o.coordinator.Observe(o.role, o.snapshot(), now)
	known := o.team != nil && o.team.SnapshotKnown()
	if known != o.lastPushedTeamKnown {
		o.lastPushedTeamKnown = known
		if o.log != nil && known {
			o.log.Event("ORG_SNAPSHOT_PUSHED", "team_known", "true",
				"team_id", o.team.TeamID(), "revision", o.team.Revision())
		}
	}
}

// snapshot gom trạng thái hiện tại của phiên để gửi cho coordinator.
func (o *Organizer) snapshot() organization.Snapshot {
	o.refreshMembershipFromViews()
	character := o.character.State()
	snapshot := organization.Snapshot{
		Generation:        o.generation,
		SelfNpcID:         o.world.SelfID(),
		MapTemplateID:     o.world.MapTemplateID(),
		SubWorldID:        o.world.MapIndex(),
		Level:             character.Level,
		Camp:              gsscript.Camp(character.Camp),
		Cash:              character.Cash,
		HasCash:           character.HasCash,
		TeamID:            o.team.TeamID(),
		TeamLeaderID:      gsscript.PlayerID(o.team.LeaderID()),
		TeamMembers:       o.team.MemberNames(),
		TeamKnown:         o.team.SnapshotKnown(),
		Kin:               o.kinState,
		KinKnown:          o.hasKinState,
		KinRoster:         o.kinRoster,
		KinRosterRevision: o.kinRosterRevision,
		TongBase:          o.tongBase,
		TongBaseRevision:  o.tongBaseRevision,
		TongKins:          o.tongKins,
		MoverBusy:         o.mover.Busy(),
	}
	if self, known := o.world.Self(); known {
		snapshot.PlayerID = gsscript.PlayerID(self.PlayerID)
		snapshot.X = self.Position.X
		snapshot.Y = self.Position.Y
		snapshot.HasPosition = true
	}
	if snapshot.PlayerID == 0 {
		snapshot.PlayerID = o.resolveSelfPlayerID()
	}
	return snapshot
}

// resolveSelfPlayerID tìm PlayerID của CHÍNH bot khi luồng đồng bộ thế giới
// chưa cấp được nó.
//
// world.Self().PlayerID chỉ học được từ dwOwnerId trong gói npc sync, mà gói đó
// server chỉ gửi theo region (SendDataToNearRegion) và mỗi khung hình chỉ một
// npc. Một nhân vật xui khung hình có thể chạy cả phiên mà chưa từng nhận gói
// sync CỦA CHÍNH NÓ: mọi thứ khác vẫn đúng — cấp, phe, map, tổ đội — chỉ riêng
// PlayerID đứng ở 0.
//
// Hậu quả không hề nhỏ: coordinator lấy PlayerID từ ảnh chụp này, và
// kinInviteSkipReason bỏ qua mọi mục tiêu có PlayerID = 0 với lý do
// player_id_missing. Tộc trưởng bỏ qua người đó VĨNH VIỄN, tộc không bao giờ
// đủ người, rồi bang đứng ở own_kin_state=wait_self cũng vĩnh viễn.
//
// Đo trên soak 25/08: đúng 3 nhân vật (LýTầmHoan, TiểuHồng, DiệpKhai) dính
// player_id_missing với online=true level=80 camp hợp lệ; hai trong số đó khoá
// chết tộc NguyệtHoa và bang VânMộng suốt phiên.
//
// Danh sách tổ đội và danh sách tộc đều mang CẶP (PlayerID, tên) của mọi thành
// viên, kể cả chính mình. Đối chiếu theo tên là đường vòng không tốn gói nào.
func (o *Organizer) resolveSelfPlayerID() gsscript.PlayerID {
	if o == nil || o.role == "" {
		return 0
	}
	if o.selfPlayerID != 0 {
		return o.selfPlayerID
	}
	resolved, source := uint32(0), ""
	if o.team != nil {
		for _, member := range o.team.Members() {
			if member.PlayerID != 0 && strings.EqualFold(member.Name, o.role) {
				resolved, source = member.PlayerID, "team_roster"
				break
			}
		}
	}
	if resolved == 0 && o.kinRoster != nil {
		for _, member := range o.kinRoster.Members {
			if member.PlayerID != 0 && strings.EqualFold(member.Name, o.role) {
				resolved, source = uint32(member.PlayerID), "kin_roster"
				break
			}
		}
	}
	if resolved == 0 {
		return 0
	}
	o.selfPlayerID = gsscript.PlayerID(resolved)
	if o.team != nil {
		o.team.SetSelfPlayerID(resolved)
	}
	if o.log != nil {
		o.log.Event("ORG_SELF_PLAYER_ID_RECOVERED", "player_id", resolved,
			"source", source, "generation", o.generation)
	}
	return o.selfPlayerID
}

func (o *Organizer) refreshMembershipFromViews() {
	if o == nil || !o.registered {
		return
	}
	state := o.kinState
	if o.kinRoster != nil && o.world != nil {
		if self, known := o.world.Self(); known && self.PlayerID != 0 {
			if member, found := o.kinRoster.FindPlayer(gsscript.PlayerID(self.PlayerID)); found {
				state.KinID = o.kinRoster.KinID
				state.MemberID = member.MemberID
				state.Figure = member.Figure
			}
		}
	}
	if o.tongBase != nil && state.KinID != 0 &&
		o.tongBase.MasterKinID == state.KinID && o.tongBase.TongID != 0 {
		state.TongID = o.tongBase.TongID
	}
	if state == o.kinState {
		return
	}
	o.applyAuthoritativeMembership(state, "derived_view")
}

func (o *Organizer) applyAuthoritativeMembership(state gskin.State, source string) {
	if o == nil || !o.registered {
		return
	}
	changed := !o.hasKinState || state != o.kinState
	o.kinState = state
	o.hasKinState = true
	if state.KinID == 0 {
		o.kinRoster = nil
		o.tongBase = nil
		o.tongKins = nil
		o.tongKinsRevision++
	} else if state.TongID == 0 {
		o.tongBase = nil
		o.tongKins = nil
		o.tongKinsRevision++
	}
	if changed {
		o.stateRevision++
	}
	o.coordinator.ObserveKinState(o.role, o.generation, state)
	o.invalidateTaskPendingMemo()
	if o.log != nil {
		o.log.Event("ORG_MEMBERSHIP_AUTHORITATIVE", "source", source,
			"kin_id", uint32(state.KinID), "member_id", uint32(state.MemberID),
			"tong_id", uint32(state.TongID), "figure", state.Figure.Name())
	}
	o.drainEvents()
}

// drainEvents writes only events owned by this role. The coordinator is shared
// by every session, so a global drain would attach the wrong bot/task identity.
func (o *Organizer) drainEvents() {
	if o == nil || o.coordinator == nil || o.log == nil {
		return
	}
	for _, event := range o.coordinator.DrainEventsFor(o.role) {
		o.log.Event(event.Name, event.Fields...)
	}
}

// RoleInCatalog cho biết một tên nhân vật có thuộc catalog hạm đội hay không.
//
// Dùng để phân biệt NGƯỜI CHƠI THẬT với bot của chính mình: bot đã có đường vào
// tộc riêng, mở thêm đường thứ hai cho chúng là nhân đôi lời mời.
func (o *Organizer) RoleInCatalog(name string) bool {
	if o == nil || o.coordinator == nil {
		return false
	}
	return o.coordinator.HasRole(name)
}

// RequestPlayerKinAdmission chuyển lời xin của người chơi tới tộc còn chỗ.
//
// Tộc được hỏi là tộc của CHÍNH nhân vật này (nó là người nhận tin nhắn); nếu
// tộc đó đã đủ thì Coordinator tự chuyển sang tộc còn thiếu.
func (o *Organizer) RequestPlayerKinAdmission(playerID uint32, roleName string) (string, error) {
	if o == nil || o.coordinator == nil {
		return "", errors.New("organizer: coordinator chua san sang")
	}
	return o.coordinator.RequestPlayerKinAdmission(o.kinName(), playerID, roleName, o.role)
}

// kinName trả về tên tộc cấu hình của nhân vật này.
func (o *Organizer) kinName() string {
	if o == nil || o.coordinator == nil {
		return ""
	}
	return o.coordinator.RoleKinName(o.role)
}

// HoldConfiguredTeamPaused giữ tầng tổ chức im lặng tới mốc đã cho.
//
// Dùng khi PT đã được nhường cho người chơi thật: nếu không giữ, Coordinator
// thấy đội hình lệch cấu hình và lập lại PT cũ — đá người chơi ra khỏi chính cái
// đội vừa trao cho họ.
func (o *Organizer) HoldConfiguredTeamPaused(until time.Time) bool {
	if o == nil || o.coordinator == nil {
		return false
	}
	return o.coordinator.HoldConfiguredTeamPaused(o.role, until)
}

// RequestLogoff ghi yêu cầu cho một nhân vật KHÁC của hạm đội thoát game.
//
// Không có gói tin nào tham gia: Coordinator là sổ dùng chung cho cả tiến trình,
// nên đây chỉ là đặt một cờ mà chính phiên của nhân vật đó đọc.
func (o *Organizer) RequestLogoff(role, reason string) {
	if o == nil || o.coordinator == nil {
		return
	}
	o.coordinator.RequestLogoff(role, reason)
}

// LogoffRequested cho biết phiên này đã được yêu cầu thoát game hay chưa.
func (o *Organizer) LogoffRequested() (string, bool) {
	if o == nil || o.coordinator == nil {
		return "", false
	}
	return o.coordinator.LogoffRequested(o.role)
}

// AssignPartyHandover chuyển lời xin nhường PT cho đội trưởng của CHÍNH PT này.
//
// Trả về false khi không tra được đội trưởng, hoặc đội trưởng đang có một lời
// xin khác chưa xử lý xong.
func (o *Organizer) AssignPartyHandover(playerName string, playerID uint32) bool {
	if o == nil || o.coordinator == nil {
		return false
	}
	leader := o.coordinator.TeamLeaderRoleFor(o.role)
	if leader == "" {
		return false
	}
	return o.coordinator.RequestPartyHandover(leader, playerName, playerID)
}

// TakePartyHandover lấy lời xin nhường PT đã giao cho nhân vật này.
func (o *Organizer) TakePartyHandover() (organization.PartyHandoverRequest, bool) {
	if o == nil || o.coordinator == nil {
		return organization.PartyHandoverRequest{}, false
	}
	return o.coordinator.TakePartyHandover(o.role)
}

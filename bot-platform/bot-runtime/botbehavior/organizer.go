package botbehavior

import (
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

	lastCashRequest time.Time
	cashRequestID   string
	lastState       string
	pendingFriends  []pendingFriendRequest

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
	name        string
	playerIndex uint32
}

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
	}
	if coordinator != nil && role != "" {
		organizer.registered = coordinator.Register(role, generation)
		if organizer.registered {
			// Cổng nhận lời mời tổ đội chuyển sang tay coordinator: PT trong phase
			// này là tài nguyên tạm của nghi thức, nhận lời mời lạ giữa chừng là
			// mất người đúng lúc cần họ.
			team.SetInviteGate(func(inviter string) bool {
				return coordinator.AllowTeamInvite(role, inviter)
			})
			team.SetJoinGate(func(applicant string) bool {
				return coordinator.AllowTeamJoin(role, applicant)
			})
		}
	}
	return organizer
}

// Active cho biết nhân vật này có tham gia phần tổ chức không.
func (o *Organizer) Active() bool {
	return o != nil && o.registered && o.config.EnableOrganization
}

// RitualActive is deliberately narrower than Active: it is true only while
// the coordinator has frozen this role into a Kin/Tong founding party.
func (o *Organizer) RitualActive() bool {
	return o.Active() && o.coordinator.RoleInRitual(o.role)
}

// MembershipKnown prevents the login-time zero value from being mistaken for
// an authoritative "no Kin" state. Bot orchestration waits for KINSTATE before
// allowing the organization FSM to create or rebuild any party.
func (o *Organizer) MembershipKnown() bool {
	return !o.Active() || o.hasKinState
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
	if len(o.pendingFriends) != 0 {
		return true, "friend_reply"
	}
	return o.coordinator.RoleTaskPending(o.role, now)
}

// Close gỡ phiên khỏi bộ điều phối.
func (o *Organizer) Close() {
	if o == nil || !o.registered {
		return
	}
	o.coordinator.Unregister(o.role, o.generation)
	o.registered = false
}

// Handle nạp các gói tộc/bang/script cho coordinator. Trả về true khi gói thuộc
// về phần này.
func (o *Organizer) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if o == nil || !o.registered {
		return false
	}
	switch packet.Protocol {
	case gsfriend.ProtocolApplyS2C:
		o.handleFriendRequest(packet.Payload)
		return true
	case gsfriend.ProtocolAddedS2C:
		o.handleFriendAdded(packet.Payload)
		return true
	case gskin.ProtocolS2C:
		o.handleKin(packet.Payload, now)
		return true
	case gstong.ProtocolS2C:
		o.handleTong(packet.Payload)
		return true
	case gsscript.ProtocolS2C:
		o.handleScriptCall(packet.Payload, now)
		return true
	}
	return false
}

func (o *Organizer) handleFriendRequest(payload []byte) {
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
	for _, pending := range o.pendingFriends {
		if pending.playerIndex == request.SourcePlayerIndex {
			return
		}
	}
	o.pendingFriends = append(o.pendingFriends, pendingFriendRequest{
		name: request.SourceName, playerIndex: request.SourcePlayerIndex,
	})
	o.log.Event("ORG_FRIEND_REQUEST_QUEUED", "from", request.SourceName,
		"source_player_index", request.SourcePlayerIndex)
}

func (o *Organizer) handleFriendAdded(payload []byte) {
	added, ok := gsfriend.ParseAdded(payload)
	if !ok {
		o.log.Error("ORG_FRIEND_ADDED_PARSE_FAIL", "bytes", len(payload))
		return
	}
	o.coordinator.ConfirmFriendship(o.role, added.Name)
	o.log.Event("ORG_FRIEND_ADDED", "friend", added.Name,
		"player_id", added.PlayerID, "player_index", added.PlayerIndex)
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
		o.kinState = state
		o.hasKinState = true
		o.coordinator.ObserveKinState(o.role, state)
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
		o.coordinator.ObserveKinRoster(o.role, info)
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
		o.onCallback(value, "s2c_kin", now)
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
		o.coordinator.ObserveTongBase(o.role, info)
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
		o.coordinator.ObserveTongKins(o.role, info)
		for _, entry := range info.Kins {
			o.log.Debug("ORG_TONG_KIN",
				"kin_id", uint32(entry.KinID), "kin", entry.Name,
				"figure", entry.TongFigure.Name(), "members", entry.MemberCount)
		}
		o.log.Event("ORG_TONG_KINS", "count", info.Count())
	}
}

func (o *Organizer) handleScriptCall(payload []byte, now time.Time) {
	value, err := gsscript.ParseCall(payload)
	if err != nil {
		// Bảng tag Lua là phần DUY NHẤT của phase này chưa kiểm chứng được từ mã
		// nguồn. Ghi hex thô để một lần chạy thật là đủ đối chiếu.
		o.log.Error("ORG_SCRIPTCALL_DECODE_FAIL", "error", err,
			"bytes", len(payload), "hex", hexPreview(payload, 128))
		return
	}
	o.onCallback(value, "s2c_scriptcall", now)
}

// onCallback định tuyến một lời gọi script từ server.
//
// Callback chỉ là GỢI Ý để đánh thức FSM; postcondition thật luôn là gói đồng bộ
// đầy đủ. Riêng hai lời mời thì bắt buộc phải đọc ở đây vì chúng không xuất hiện
// trong bất kỳ gói trạng thái nào.
func (o *Organizer) onCallback(value gsscript.Value, source string, now time.Time) {
	callback, ok := gsscript.AsCallback(value)
	if !ok {
		o.log.Debug("ORG_CALLBACK_UNSTRUCTURED", "source", source, "value", value.String())
		return
	}
	// Chỉ ghi mức Event cho callback của tộc/bang. `CallClientScript` là đường
	// chung của rất nhiều thứ trong game, ghi hết ở mức Event là log ngập.
	if strings.HasPrefix(callback.Name, "Kin:") || strings.HasPrefix(callback.Name, "Tong:") {
		o.log.Event("ORG_CALLBACK", "source", source, "name", callback.Name, "args", value.String())
	} else {
		o.log.Debug("ORG_CALLBACK", "source", source, "name", callback.Name, "args", value.String())
	}

	switch callback.Name {
	case "Kin:CreateKinResult_C2":
		// Kin:CreateKinResult_C2(szKinName, nAttempt, nResult, szReason)
		kinName, okName := callback.String(0)
		attempt, okAttempt := callback.Int(1)
		result, okResult := callback.Int(2)
		reason, okReason := callback.String(3)
		if !okName || !okResult || !okReason || !okAttempt {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.coordinator.OnKinCreateResult(o.role, kinName, result, attempt, reason, now)

	case "Kin:InviteAdd_C2":
		// Kin:InviteAdd_C2(nKinId, nExcutorId, szKinName, szInviterName)
		kinID, okKin := callback.Uint32(0)
		inviter, okInviter := callback.Uint32(1)
		kinName, okName := callback.String(2)
		inviterName, okWho := callback.String(3)
		if !okKin || !okInviter || !okName || !okWho {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.coordinator.OnKinInvite(o.role,
			gsscript.KinID(kinID), gsscript.KinMemberID(inviter), kinName, inviterName, now)

	case "Kin:MemberAdd_C2":
		// The callback is emitted only after GC adds the member.
		if _, ok := callback.Uint32(2); !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinMemberAdded(o.role)

	case "Kin:Member2Regular_C2":
		// Kin:Member2Regular_C2(nMemberId, szPlayerName)
		memberID, ok := callback.Uint32(0)
		if !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinMemberPromoted(o.role, gsscript.KinMemberID(memberID))

	case "Kin:SetAssistant_C2":
		// SetAssistant_C2 is a post-mutation callback; it has no result field.
		if _, ok := callback.Uint32(1); !ok {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.kinRoster = nil
		o.coordinator.OnKinAssistantSet(o.role, now)

	case "Tong:InviteAdd_C2":
		// Tong:InviteAdd_C2(nInviterPlayerId, szTongName, szInviterName)
		inviterID, okID := callback.Uint32(0)
		tongName, okName := callback.String(1)
		inviterName, okWho := callback.String(2)
		if !okID || !okName || !okWho {
			o.log.Error("ORG_CALLBACK_ARGS_BAD", "name", callback.Name, "args", value.String())
			return
		}
		o.coordinator.OnTongInvite(o.role, gsscript.PlayerID(inviterID), tongName, inviterName, now)
	}
}

// Tick chạy một nhịp của phần tổ chức. Trả về true khi coordinator đã giao việc
// để task ưu tiên thấp hơn không khởi động trong cùng nhịp.
func (o *Organizer) Tick(now time.Time) bool {
	if !o.Active() {
		return false
	}
	plan := o.coordinator.Plan(o.role, o.snapshot(), now)
	o.drainEvents()
	if plan.Empty() && o.tickPendingFriendRequest() {
		return true
	}

	if plan.State != "" && plan.State != o.lastState {
		o.lastState = plan.State
		o.log.Event("ORG_STATE", "state", plan.State, "reason", plan.Reason)
	}
	sentAll := true
	for _, packet := range plan.Packets {
		if err := o.send.Send(packet); err != nil {
			o.log.Error("ORG_SEND_FAIL", "state", plan.State, "error", err)
			sentAll = false
			break
		}
		o.log.Debug("ORG_PACKET_SENT",
			"state", plan.State, "protocol", packet[0], "bytes", len(packet),
			"hex", hexPreview(packet, 64))
	}
	if sentAll && len(plan.Packets) > 0 {
		o.coordinator.ConfirmPlanSent(o.role, plan, now)
	}
	if plan.CashTarget > 0 {
		o.requestCash(plan.CashTarget, now)
	}

	switch {
	case plan.Travel:
		o.traveler.Tick(now)
		return true
	case plan.Hold:
		if o.mover.Busy() {
			o.mover.Stop(now, "organization_hold")
		}
		return true
	}
	return len(plan.Packets) > 0 || plan.CashTarget > 0
}

func (o *Organizer) tickPendingFriendRequest() bool {
	if o == nil || len(o.pendingFriends) == 0 {
		return false
	}
	pending := o.pendingFriends[0]
	if err := o.send.Send(gsfriend.BuildAccept(pending.playerIndex)); err != nil {
		o.log.Error("ORG_FRIEND_REQUEST_ACCEPT_FAIL", "from", pending.name, "error", err)
		return true
	}
	o.pendingFriends = o.pendingFriends[1:]
	o.log.Event("ORG_FRIEND_REQUEST_ACCEPTED", "from", pending.name,
		"source_player_index", pending.playerIndex)
	return true
}

// requestCash xin cấp bạc, có tiết chế để một lỗi không biến thành vòng lặp.
func (o *Organizer) requestCash(target uint64, now time.Time) {
	if !o.config.EnableOrganizationCashGrant || o.cash == nil {
		return
	}
	if !o.lastCashRequest.IsZero() && now.Sub(o.lastCashRequest) < o.config.OrganizationCashInterval {
		return
	}
	requestID, err := o.cash.RequestCash(o.role, target, now)
	if err != nil {
		o.log.Error("ORG_CASH_REQUEST_FAIL", "target", target, "error", err)
		return
	}
	o.lastCashRequest = now
	o.cashRequestID = requestID
	o.log.Event("ORG_CASH_REQUESTED", "target", target, "request", requestID,
		"current", o.character.State().Cash)
}

// OnMapChanged chuyển tiếp việc đổi map cho phần đi lại.
func (o *Organizer) OnMapChanged(now time.Time) {
	if o == nil || o.traveler == nil {
		return
	}
	o.traveler.OnMapChanged(now)
}

// snapshot gom trạng thái hiện tại của phiên để gửi cho coordinator.
func (o *Organizer) snapshot() organization.Snapshot {
	character := o.character.State()
	snapshot := organization.Snapshot{
		Generation:    o.generation,
		SelfNpcID:     o.world.SelfID(),
		MapTemplateID: o.world.MapTemplateID(),
		SubWorldID:    o.world.MapIndex(),
		Level:         character.Level,
		Camp:          gsscript.Camp(character.Camp),
		Cash:          character.Cash,
		HasCash:       character.HasCash,
		TeamID:        o.team.TeamID(),
		TeamLeaderID:  gsscript.PlayerID(o.team.LeaderID()),
		TeamMembers:   o.team.MemberNames(),
		TeamKnown:     o.team.SnapshotKnown(),
		Kin:           o.kinState,
		KinRoster:     o.kinRoster,
		TongBase:      o.tongBase,
		TongKins:      o.tongKins,
		MoverBusy:     o.mover.Busy(),
	}
	if self, known := o.world.Self(); known {
		snapshot.PlayerID = gsscript.PlayerID(self.PlayerID)
		snapshot.X = self.Position.X
		snapshot.Y = self.Position.Y
		snapshot.HasPosition = true
	}
	return snapshot
}

// drainEvents ghi các sự kiện coordinator sinh ra vào log của phiên này.
//
// Coordinator không tự ghi vì nó dùng chung cho mọi phiên; phiên nào lấy được
// trước thì ghi, và tất cả cùng đi qua một đường ghi file duy nhất.
func (o *Organizer) drainEvents() {
	for _, event := range o.coordinator.DrainEvents() {
		o.log.Event(event.Name, event.Fields...)
	}
}

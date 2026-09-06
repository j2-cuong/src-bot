package organization

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// Plan là việc mà một phiên phải làm trong nhịp này. Tối đa một việc.
//
// Coordinator KHÔNG gửi gói: nó chỉ trả về, còn phiên tự gửi qua socket của
// chính nó sau khi đã kiểm generation. Nhờ vậy không có goroutine lạ nào chen
// gói vào giữa luồng của một phiên khác.
type Plan struct {
	// Packets là các gói phải gửi, theo đúng thứ tự.
	Packets [][]byte
	// Travel yêu cầu phiên giành quyền di chuyển và đi tới chỗ NPC Đặc sứ.
	Travel      bool
	TravelMapID int32
	// Hold yêu cầu phiên đứng yên: đã tới nơi rồi, đi lang thang tiếp chỉ làm
	// hỏng điều kiện tập kết.
	Hold bool
	// CashTarget khác 0 nghĩa là phải xin cấp bạc tới mốc này.
	CashTarget uint64
	// State và Reason chỉ để ghi log.
	State  string
	Reason string
	// KinMutation is committed only after Organizer confirms every packet was
	// written successfully. This keeps retry/cooldown state honest on send errors.
	KinMutation    KinMutation
	TeamMutation   TeamMutation
	TongMutation   TongMutation
	FriendMutation FriendMutation
	RitualMutation RitualMutation
}

type TeamMutation struct {
	Kind       TeamMutationKind
	TeamNumber uint16
	Target     string
}

type TeamMutationKind uint8

const (
	TeamMutationNone TeamMutationKind = iota
	TeamMutationCreate
	TeamMutationInvite
)

type KinMutation struct {
	Kind       KinMutationKind
	MemberID   gsscript.KinMemberID
	PlayerID   gsscript.PlayerID
	Attempt    int32
	Target     string
	Generation uint64
	Revision   uint64
}

type KinMutationKind uint8

const (
	KinMutationNone KinMutationKind = iota
	KinMutationCreate
	KinMutationRefresh
	KinMutationInvite
	KinMutationManualInvite
	KinMutationPromote
	KinMutationSetAssistant
	KinMutationReconcileCreate
)

type TongMutation struct {
	Kind      TongMutationKind
	TongName  string
	TargetKin string
	Revision  uint64
}

type TongMutationKind uint8

const (
	TongMutationNone TongMutationKind = iota
	TongMutationCreate
	TongMutationRefresh
	TongMutationInvite
	TongMutationSetVice
	TongMutationReconcileCreate
)

type FriendMutation struct {
	Target     string
	Scope      string
	ScopeName  string
	Attempt    int
	Sequence   uint64
	NextAt     time.Time
	RequestID  uint32
	Generation uint64
}

type RitualMutation struct {
	Kind   RitualMutationKind
	Name   string
	Reason string
	Party  []string
}

type RitualMutationKind uint8

const (
	RitualMutationNone RitualMutationKind = iota
	RitualMutationResetKinParty
	RitualMutationResetTongParty
	RitualMutationBeginKinParty
)

// Empty cho biết nhịp này coordinator không giao việc gì.
func (plan Plan) Empty() bool {
	return len(plan.Packets) == 0 && !plan.Travel && !plan.Hold && plan.CashTarget == 0
}

// Event là một dòng log có cấu trúc do coordinator sinh ra.
type Event struct {
	OwnerRole string
	Name      string
	Fields    []any
}

// Coordinator là bộ điều phối dùng chung cho toàn tiến trình.
type Coordinator struct {
	config  Config
	catalog *Catalog

	mu             sync.Mutex
	roles          map[string]*roleState
	teams          map[uint16]*teamRuntime
	teamDismissals map[uint32]*teamDismissRuntime
	kins           map[string]*kinRuntime
	tongs          map[string]*tongRuntime
	// friendRetries is shared by persistent-team and ritual friendship stars so
	// an overlapping edge uses one bounded retry budget per direction.
	friendRetries    map[string]map[string]friendRetry
	friendSequences  map[string]map[string]uint64
	lastFriendAction map[string]time.Time
	friendTokens     float64
	friendRefillAt   time.Time
	events           []Event
	// startedAt là mốc để đo "trưởng tộc chưa bao giờ online". Xem
	// sweepAbsentKinLeaders.
	startedAt time.Time
	// tongGateNotes nhớ lần gần nhất đã ghi lý do BANG CHƯA ĐƯỢC LẬP cho một bang
	// chủ, để không in lại cùng một lý do mỗi nhịp. Xem noteTongGate.
	tongGateNotes map[string]tongGateNote
}

// tongGateNote là lý do và mốc của lần ghi gần nhất cho một bang chủ.
type tongGateNote struct {
	reason string
	at     time.Time
}

// New tạo coordinator từ cấu hình và catalog đã dựng.
func New(config Config, catalog *Catalog) *Coordinator {
	coordinator := &Coordinator{
		config:           config,
		catalog:          catalog,
		roles:            make(map[string]*roleState),
		teams:            make(map[uint16]*teamRuntime),
		teamDismissals:   make(map[uint32]*teamDismissRuntime),
		kins:             make(map[string]*kinRuntime),
		tongs:            make(map[string]*tongRuntime),
		friendRetries:    make(map[string]map[string]friendRetry),
		friendSequences:  make(map[string]map[string]uint64),
		lastFriendAction: make(map[string]time.Time),
		friendTokens:     float64(config.FriendshipPacketBurst),
		startedAt:        time.Now(),
		tongGateNotes:    make(map[string]tongGateNote),
	}
	for _, number := range catalog.TeamNumbers() {
		spec, _ := catalog.Team(number)
		coordinator.teams[number] = &teamRuntime{
			spec:       spec,
			invited:    make(map[string]time.Time),
			friendDone: make(map[string]bool),
		}
	}
	for _, name := range catalog.KinNames() {
		spec, _ := catalog.Kin(name)
		coordinator.kins[strings.ToLower(name)] = &kinRuntime{
			spec:       spec,
			state:      kinWaitSelf,
			invited:    make(map[string]kinInviteAttempt),
			asked:      make(map[gsscript.KinMemberID]time.Time),
			friendDone: make(map[string]bool),
		}
	}
	for _, name := range catalog.TongNames() {
		spec, _ := catalog.Tong(name)
		coordinator.tongs[strings.ToLower(name)] = &tongRuntime{
			spec:       spec,
			state:      tongWaitKins,
			invited:    make(map[string]time.Time),
			friendDone: make(map[string]bool),
		}
	}
	return coordinator
}

// Config trả về cấu hình đang dùng.
func (c *Coordinator) Config() Config { return c.config }

// Catalog trả về catalog đang dùng.
func (c *Coordinator) Catalog() *Catalog { return c.catalog }

// Register ghi nhận một phiên vừa vào game. Trả về false khi nhân vật không có
// trong catalog tổ chức — khi đó phiên bỏ qua toàn bộ phần này.
func (c *Coordinator) Register(role string, generation uint64) bool {
	info, ok := c.catalog.Role(role)
	if !ok {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(role)
	state := c.roles[key]
	if state != nil && state.snapshot.Generation != generation {
		c.resetFriendshipGeneration(key)
		c.resetCompletedKinForRole(role, "leader_generation_changed")
		c.resetCompletedTongForRole(role, "leader_generation_changed")
	}
	if state == nil {
		state = &roleState{info: info}
		c.roles[key] = state
	}
	state.info = info
	state.online = true
	state.snapshot = Snapshot{Generation: generation}
	state.friendReadyAt = time.Time{}
	// Kết nối lại thì mọi lời mời đang chờ đều mất hiệu lực: server đã xoá
	// pending event của phiên cũ, trả lời bây giờ chỉ nhận về im lặng.
	state.pendingKinInvite = nil
	state.pendingTongInvite = nil
	state.pendingTeamDismissID = 0
	return true
}

func (c *Coordinator) roleForGenerationLocked(role string, generation uint64) *roleState {
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil || state.snapshot.Generation != generation {
		return nil
	}
	return state
}

// roleForServerEventLocked giống roleForGenerationLocked nhưng KHÔNG im lặng khi
// bỏ một sự kiện do server phát.
//
// Vì sao cần: mọi callback tộc/bang/hảo hữu đều đi qua hàng rào generation, và
// khi hàng rào chặn thì trước đây không có một dòng log nào. Đo 17/08/2026: 127
// callback Kin:InviteAdd_C2 tới bot nhưng chỉ 1 lần dựng được gói chấp nhận, mà
// ORG_INVITE_REJECTED = 0, ORG_INVITE_EXPIRED = 0, ORG_CALLBACK_ARGS_BAD = 0 —
// tức là ≥125 lời mời chết ở đây, không cách nào biết vì sao. Sự kiện của server
// bị bỏ là dữ kiện, phải ghi lại.
func (c *Coordinator) roleForServerEventLocked(role string, generation uint64, event string) *roleState {
	key := strings.ToLower(strings.TrimSpace(role))
	state := c.roles[key]
	if state == nil {
		c.log("ORG_SERVER_EVENT_DROPPED", "event", event, "role", role,
			"generation", generation, "reason", "role_not_registered")
		return nil
	}
	if state.snapshot.Generation != generation {
		c.log("ORG_SERVER_EVENT_DROPPED", "event", event, "role", role,
			"generation", generation, "known_generation", state.snapshot.Generation,
			"reason", "generation_mismatch")
		return nil
	}
	return state
}

// Unregister báo phiên đã kết thúc.
func (c *Coordinator) Unregister(role string, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(role)]
	if state == nil || state.snapshot.Generation != generation {
		return
	}
	state.online = false
	state.pendingKinInvite = nil
	state.pendingTongInvite = nil
	state.pendingTeamDismissID = 0
	// Nhân vật rớt mạng giữa lúc đang lập tộc thì đội hình đã đóng băng không
	// còn đủ người; huỷ để lượt sau chọn lại thay vì chờ hết deadline.
	now := time.Now()
	c.dropIntentsFor(strings.ToLower(role), now)
	c.finalizeReleasedRitualParties(now)
}

// Observe cập nhật snapshot đồng bộ nhưng không dựng hoặc làm rơi một plan.
func (c *Coordinator) Observe(role string, snapshot Snapshot, now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.observeLocked(role, snapshot, now) != nil
}

func (c *Coordinator) observeLocked(role string, snapshot Snapshot, now time.Time) *roleState {
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil || snapshot.Generation != state.snapshot.Generation {
		return nil
	}
	wasFriendReady := state.snapshot.PlayerID != 0
	state.snapshot = snapshot
	state.seenAt = now
	state.online = true
	if snapshot.PlayerID == 0 {
		state.friendReadyAt = time.Time{}
	} else if !wasFriendReady || state.friendReadyAt.IsZero() {
		// Relation data is loaded asynchronously around game entry. Waiting one
		// friendship interval avoids spending the first attempt before GC finished
		// loading either player's relation table.
		state.friendReadyAt = now
	}
	c.finishTeamDismissals(now)
	c.finalizeReleasedRitualParties(now)
	return state
}

// Plan cập nhật trạng thái của một nhân vật rồi trả về việc phải làm.
func (c *Coordinator) Plan(role string, snapshot Snapshot, now time.Time) Plan {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := c.observeLocked(role, snapshot, now)
	if state == nil {
		// Snapshot của phiên cũ không được ghi đè lên phiên mới.
		return Plan{}
	}

	// Trả lời lời mời luôn đi trước mọi việc khác: lời mời tộc hết hạn sau 5
	// phút và lời mời PT còn ngắn hơn.
	if plan, ok := c.replyPendingInvite(state, now); ok {
		return plan
	}
	if target := state.pendingTeamDismissID; target != 0 {
		if snapshot.TeamID != target {
			state.pendingTeamDismissID = 0
		} else {
			if !state.lastAction.IsZero() && now.Sub(state.lastAction) < c.config.ActionInterval {
				return Plan{State: "admin_server_team_dismissing",
					Reason: fmt.Sprintf("team_id:%d", target)}
			}
			packet := gsteam.BuildLeave()
			action := "admin_leave_server_team"
			if snapshot.TeamLeaderID != 0 && snapshot.TeamLeaderID == snapshot.PlayerID {
				packet = gsteam.BuildDismiss()
				action = "admin_dismiss_server_team"
			}
			return Plan{Packets: [][]byte{packet}, State: action,
				Reason: fmt.Sprintf("team_id:%d", target)}
		}
	}
	// Lệnh giải tán từ admin cũng đi trước hàng đợi bình thường: đây là thao
	// tác thủ công, không phải bước tự động, và không được để ActionInterval
	// trì hoãn.
	if state.pendingLeaveTeam {
		return Plan{Packets: [][]byte{gsteam.BuildLeave()}, State: "admin_leave_team"}
	}
	if plan, handled := c.planAdminTeamDismiss(state, now); handled {
		return plan
	}
	if plan, handled := c.planRitualTeamRelease(state, now); handled {
		return plan
	}
	// Server tự thăng một THÀNH VIÊN lên đội trưởng khi đội trưởng cũ bị gỡ khỏi
	// PT (rớt mạng giữa lúc PT nghi thức chưa dựng xong) — xem
	// KGC_TeamLogic::LogicDelTeamMember, old_src/gameworld/gc_core/kgc_teammanager.cpp:293.
	// Không tự rời thì nhân vật này kẹt "đã ở trong đội" mãi mãi và không bao giờ
	// nhận được lời mời PT mới khi người chủ trì thật dựng lại từ đầu — đây chính
	// là cách một PT nghi thức "tách" thành hai PT nhìn tưởng như độc lập.
	if plan, ok := c.leaveUnexpectedCaptaincy(state, now); ok {
		return plan
	}
	if !state.lastAction.IsZero() && now.Sub(state.lastAction) < c.config.ActionInterval {
		// Vẫn cho phép giữ quyền di chuyển trong lúc chờ, nếu không mỗi nhịp chờ
		// lại thả bot về chế độ đi lang thang.
		return c.holdingPlan(state)
	}

	return c.planForRole(state, now)
}

// ConfirmPlanSent commits retry bookkeeping only after the session socket has
// accepted the complete plan.
func (c *Coordinator) ConfirmPlanSent(role string, generation uint64, plan Plan, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(role)]
	if state == nil || state.snapshot.Generation != generation {
		return
	}
	state.lastAction = now
	switch plan.State {
	case "admin_leave_team":
		state.pendingLeaveTeam = false
	case "accept_kin_invite":
		state.pendingKinInvite = nil
	case "accept_tong_invite":
		state.pendingTongInvite = nil
	}
	if plan.TeamMutation.Kind != TeamMutationNone {
		team := c.teams[plan.TeamMutation.TeamNumber]
		if team != nil {
			switch plan.TeamMutation.Kind {
			case TeamMutationCreate:
				team.lastCreate = now
			case TeamMutationInvite:
				team.invited[strings.ToLower(plan.TeamMutation.Target)] = now
			}
		}
	}
	if plan.KinMutation.Kind != KinMutationNone {
		kin := c.kinForLeader(role)
		if kin != nil {
			switch plan.KinMutation.Kind {
			case KinMutationCreate:
				kin.createAttempt = plan.KinMutation.Attempt
				kin.createGeneration = generation
				kin.createBaselineRevision = plan.KinMutation.Revision
				kin.lastCreate = now
				c.setKinState(kin, kinWaitSync, now, "create_sent")
				c.log("ORG_KIN_CREATE_SENT", "kin", kin.spec.Name, "attempt", kin.createAttempt)
			case KinMutationRefresh:
				kin.lastRefresh = now
			case KinMutationInvite:
				if kin.invited == nil {
					kin.invited = make(map[string]kinInviteAttempt)
				}
				kin.invited[strings.ToLower(plan.KinMutation.Target)] = kinInviteAttempt{
					sentAt: now, generation: plan.KinMutation.Generation,
				}
				// Trừ ngân sách của CHÍNH THÀNH VIÊN, không phải của tộc trưởng.
				//
				// Sổ nằm bên người xin nên nó tự hết hiệu lực khi người đó đăng
				// nhập lại — không cần ai dọn, và tộc trưởng đổi phiên cũng không
				// làm mất số đã đếm. Xem kinAdmissionDue.
				c.noteKinAdmissionSent(plan.KinMutation.Target, now)
				c.setKinState(kin, kinInviteMembers, now, "invite_member")
			case KinMutationManualInvite:
				for index := range kin.manualInvites {
					pending := &kin.manualInvites[index]
					if pending.PlayerID != plan.KinMutation.PlayerID ||
						!strings.EqualFold(pending.Name, plan.KinMutation.Target) {
						continue
					}
					pending.Attempts++
					pending.LastSent = now
					c.log("ORG_INVITE_SENT", "type", "kin_manual", "kin", kin.spec.Name,
						"leader", state.info.RoleName, "target", pending.Name,
						"target_player_id", uint32(pending.PlayerID),
						"attempt", pending.Attempts, "requested_by", pending.RequestBy)
					break
				}
			case KinMutationPromote:
				if plan.KinMutation.MemberID != 0 {
					kin.asked[plan.KinMutation.MemberID] = now
					kin.lastPromote = now
				}
			case KinMutationSetAssistant:
				if plan.KinMutation.MemberID != 0 {
					kin.assistantAsked = now
					kin.assistantMemberID = plan.KinMutation.MemberID
				}
			case KinMutationReconcileCreate:
				kin.createRefreshRevision = plan.KinMutation.Revision
				kin.lastRefresh = now
				c.setKinState(kin, kinCreateReconcile, now, "create_refresh_sent")
			}
		}
	}
	if plan.FriendMutation.Target != "" {
		roleKey := friendshipKey(role)
		targetKey := friendshipKey(plan.FriendMutation.Target)
		if !c.commitFriendshipSequence(roleKey, targetKey, plan.FriendMutation.Sequence) {
			c.log("ORG_FRIEND_SEQUENCE_STALE",
				"from", role,
				"to", plan.FriendMutation.Target,
				"sequence", plan.FriendMutation.Sequence,
				"request_id", plan.FriendMutation.RequestID)
		} else {
			if c.friendRetries[roleKey] == nil {
				c.friendRetries[roleKey] = make(map[string]friendRetry)
			}
			previous := c.friendRetries[roleKey][targetKey]
			c.friendRetries[roleKey][targetKey] = friendRetry{
				attempts:      plan.FriendMutation.Attempt,
				sequence:      plan.FriendMutation.Sequence,
				nextAt:        plan.FriendMutation.NextAt,
				requestID:     plan.FriendMutation.RequestID,
				generation:    plan.FriendMutation.Generation,
				ackDeadline:   plan.FriendMutation.NextAt,
				awaitingReply: true,
				// Kết luận đã có về cặp này không bị một lần gửi mới xoá đi.
				confirmed: previous.confirmed,
				settled:   previous.settled,
			}
			c.lastFriendAction[roleKey] = now
			c.log("ORG_FRIEND_ADD_SENT",
				"scope", plan.FriendMutation.Scope,
				"name", plan.FriendMutation.ScopeName,
				"from", role,
				"to", plan.FriendMutation.Target,
				"attempt", plan.FriendMutation.Attempt,
				"sequence", plan.FriendMutation.Sequence,
				"request_id", plan.FriendMutation.RequestID,
				"retry_at", plan.FriendMutation.NextAt.Format(time.RFC3339))
		}
	}
	switch plan.RitualMutation.Kind {
	case RitualMutationResetKinParty:
		if kin := c.kins[strings.ToLower(plan.RitualMutation.Name)]; kin != nil {
			clearKinParty(kin)
			clear(kin.friendDone)
			c.setKinState(kin, kinWaitParty, now, plan.RitualMutation.Reason)
		}
	case RitualMutationResetTongParty:
		if tong := c.tongs[strings.ToLower(plan.RitualMutation.Name)]; tong != nil {
			clearTongParty(tong)
			clear(tong.friendDone)
			c.setTongState(tong, tongWaitKins, now, plan.RitualMutation.Reason)
		}
	case RitualMutationBeginKinParty:
		if kin := c.kins[strings.ToLower(plan.RitualMutation.Name)]; kin != nil && len(plan.RitualMutation.Party) != 0 {
			c.freezeKinParty(kin, plan.RitualMutation.Party)
			clear(kin.friendDone)
			members := ""
			if len(kin.party) > 1 {
				members = strings.Join(kin.party[1:], ",")
			}
			c.log("ORG_PARTY_SELECTED", "kind", "kin", "kin", kin.spec.Name,
				"key", kin.spec.LeaderName, "members", members, "size", len(kin.party))
			c.setKinState(kin, kinBuildParty, now, plan.RitualMutation.Reason)
		}
	}
	if plan.TongMutation.Kind == TongMutationNone {
		return
	}
	tong := c.tongs[strings.ToLower(plan.TongMutation.TongName)]
	if tong == nil {
		return
	}
	switch plan.TongMutation.Kind {
	case TongMutationCreate:
		tong.createGeneration = generation
		tong.createBaselineRevision = plan.TongMutation.Revision
		tong.lastCreate = now
		c.setTongState(tong, tongWaitSync, now, "create_sent")
		c.log("ORG_TONG_CREATE_SENT", "tong", tong.spec.Name)
	case TongMutationRefresh:
		tong.lastRefresh = now
	case TongMutationInvite:
		tong.invited[strings.ToLower(plan.TongMutation.TargetKin)] = now
	case TongMutationSetVice:
		tong.lastAppoint = now
	case TongMutationReconcileCreate:
		tong.createRefreshRevision = plan.TongMutation.Revision
		tong.lastRefresh = now
		c.setTongState(tong, tongCreateReconcile, now, "create_refresh_sent")
	}
}

func (c *Coordinator) OnKinCreated(role string, generation uint64, kinName string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	kin := c.kinForLeader(role)
	if kin == nil || !strings.EqualFold(kin.spec.Name, kinName) {
		return
	}
	if kin.state == kinBlocked {
		if kin.blockedReason != "create_result_unconfirmed" {
			return
		}
		kin.blockedReason = ""
	} else if kin.state != kinWaitSync && kin.state != kinCreateReconcile {
		return
	}
	kin.createConfirmed = true
	kin.lastRefresh = time.Time{}
	if kin.state == kinCreateReconcile || kin.state == kinBlocked {
		kin.createRefreshRevision = 0
		c.setKinState(kin, kinWaitSync, now, "late_create_callback_refresh")
	}
}

func (c *Coordinator) OnTongCreated(role string, generation uint64, tongName string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	tong := c.tongForKey(role)
	if tong == nil || !strings.EqualFold(tong.spec.Name, tongName) {
		return
	}
	if tong.state == tongBlocked {
		if tong.blockedReason != "create_result_unconfirmed" {
			return
		}
		tong.blockedReason = ""
	} else if tong.state != tongWaitSync && tong.state != tongCreateReconcile {
		return
	}
	tong.createConfirmed = true
	tong.lastRefresh = time.Time{}
	if tong.state == tongCreateReconcile || tong.state == tongBlocked {
		tong.createRefreshRevision = 0
		c.setTongState(tong, tongWaitSync, now, "late_create_callback_refresh")
	}
}

// leaveUnexpectedCaptaincy cleans up a promoted captain only while a Kin/Tong
// founding ritual owns the party. Outside a ritual, promoted captaincy can be
// a legitimate manual party and must be preserved.
func (c *Coordinator) leaveUnexpectedCaptaincy(state *roleState, now time.Time) (Plan, bool) {
	snapshot := state.snapshot
	if snapshot.TeamID == 0 || snapshot.TeamLeaderID == 0 || snapshot.TeamLeaderID != snapshot.PlayerID {
		return Plan{}, false
	}
	role := state.info.RoleName
	// Outside a founding ritual this can be a legitimate manual party (or a
	// configured party whose old captain disconnected). Keeping it also stops
	// the configured leader from creating a second party key on reconnect.
	if c.activeKinIntentFor(role) == nil && c.activeTongIntentFor(role) == nil {
		return Plan{}, false
	}
	if state.info.TeamPosition == 1 {
		return Plan{}, false // configured persistent-team leader
	}
	if kinSpec, ok := c.catalog.Kin(state.info.KinName); ok && strings.EqualFold(kinSpec.LeaderName, role) {
		return Plan{}, false // đúng là tộc trưởng, được phép cầm PT
	}
	if tongSpec, ok := c.catalog.Tong(state.info.TongName); ok {
		if masterKin, ok := c.catalog.Kin(tongSpec.MasterKin); ok && strings.EqualFold(masterKin.LeaderName, role) {
			return Plan{}, false // đúng là bang chủ, được phép cầm PT
		}
	}
	c.log("ORG_UNEXPECTED_CAPTAIN_LEAVE", "role", role, "team_id", snapshot.TeamID)
	return Plan{Packets: [][]byte{gsteam.BuildLeave()}, State: "unexpected_captain"}, true
}

// holdingPlan giữ nguyên quyền di chuyển của một nhân vật đang trong nghi thức,
// kể cả ở những nhịp không có việc mới.
func (c *Coordinator) holdingPlan(state *roleState) Plan {
	kin := c.activeKinIntentFor(state.info.RoleName)
	if kin != nil {
		if kin.state == kinTravel {
			return Plan{Travel: true, TravelMapID: c.config.YangzhouMapID, State: kin.state.String()}
		}
		if kin.state == kinReturnTravel {
			return Plan{Travel: true, TravelMapID: kin.returnMapID, State: kin.state.String()}
		}
		if (strings.EqualFold(kin.spec.LeaderName, state.info.RoleName) &&
			(kin.state >= kinEnsureCash && kin.state <= kinCreateReconcile)) ||
			kin.state == kinBuildParty || kin.state == kinReturnBuildParty || kin.state == kinReturnRelease {
			return Plan{Hold: true, State: kin.state.String()}
		}
	}
	tong := c.activeTongIntentFor(state.info.RoleName)
	if tong != nil {
		if tong.state == tongTravel {
			return Plan{Travel: true, TravelMapID: c.config.YangzhouMapID, State: tong.state.String()}
		}
		if (c.isTongKey(tong, state.info.RoleName) &&
			(tong.state >= tongEnsureCash && tong.state <= tongCreateReconcile)) || tong.state == tongBuildParty {
			return Plan{Hold: true, State: tong.state.String()}
		}
	}
	return Plan{}
}

// planForRole quyết định việc của một nhân vật theo vai trò cấu hình của nó.
func (c *Coordinator) planForRole(state *roleState, now time.Time) Plan {
	role := state.info.RoleName
	if until, paused := c.configuredTeamAutomationPaused(state, now); paused {
		reason := "dismiss_in_progress"
		if !until.IsZero() {
			reason = until.Format(time.RFC3339)
		}
		return Plan{State: "team_cooldown", Reason: reason}
	}
	// Bang được xét TRƯỚC tộc khi tộc đã đủ tư cách làm nền và bang vẫn còn việc
	// lập.
	//
	// Vì sao phải đảo thứ tự: tuyển thành viên tộc là việc MỞ VÔ HẠN — mỗi nhịp
	// đều có thể có một lời mời để gửi hoặc một lần làm mới roster, nên stepKin
	// gần như luôn trả về kế hoạch khác rỗng và FSM bang không bao giờ tới lượt.
	// Đo 17/08/2026: 78/81 tộc trưởng lập được tộc, nhưng 0/90 bang được lập; tác
	// vụ GUILD_* nằm mãi sau vòng tuyển tộc.
	//
	// Đảo thứ tự không làm tộc bị đói: lập bang là việc HỮU HẠN (dựng PT ba tộc
	// trưởng, đi Dương Châu, gọi CreateTong, giải tán PT), xong là tong.state về
	// tongInviteKins/tongDone và stepTong trả về rỗng, tộc lại chạy như cũ. Và
	// RoleTaskPending vốn đã xét tongTaskPending trước kinTaskPending, nên đây
	// chính là việc làm cho bên sinh kế hoạch khớp với bên chọn tác vụ — trước đây
	// hai bên lệch nhau và sinh 908 lần ORG_PLAN_INVALIDATED.
	// Một tộc trưởng ĐÃ BỊ ĐÓNG BĂNG vào PT lập bang đi theo nhịp của BANG, kể cả
	// khi tộc của chính nó còn việc.
	//
	// RoleTaskPending đã xếp tongTaskPending/activeTongIntentFor TRƯỚC
	// kinTaskPending đúng như vậy (xem chú thích dài ở đó). Chỗ sinh kế hoạch thì
	// chưa: stepKin của một tộc trưởng đang tuyển người trả về gói làm mới roster
	// mỗi RefreshInterval = 10 giây, và gói đó THẮNG kế hoạch đi Dương Châu mà
	// holdingPlan cấp cho thành viên PT ở cuối hàm. Hai bên lệch nhau đúng kiểu
	// đã sinh 908 lần ORG_PLAN_INVALIDATED lần trước, chỉ khác là lần này rơi vào
	// phía KHÁCH được mời chứ không phải bang chủ.
	//
	// Bang chủ không đi qua nhánh này (isTongKey loại ra): stepTong bên dưới mới
	// là chỗ phát gói thật của bang.
	if tong := c.activeTongIntentFor(role); tong != nil && !c.isTongKey(tong, role) {
		if plan := c.holdingPlan(state); !plan.Empty() {
			return c.appendFriendship(plan, state, now)
		}
	}
	ownKin := c.kinForLeader(role)
	// Cổng của FSM bang phải là CHÍNH cái cổng mà tongTaskPending dùng, không
	// phải "bang chưa tồn tại".
	//
	// Cổng cũ là `state.snapshot.Kin.TongID == 0`, tức chỉ chạy trước khi bang
	// được lập. Sau khi CreateTong thành công, TongID khác 0 và nhánh này bị bỏ
	// qua hoàn toàn; stepTong chỉ còn cơ hội ở CUỐI hàm, sau stepKin. Nhưng tộc
	// của chính bang chủ là việc MỞ VÔ HẠN (mời người, làm mới roster mỗi 10
	// giây), nên stepKin thường xuyên trả về kế hoạch khác rỗng và cướp lượt.
	// Hệ quả: setTongState(tongInviteKins, "tong_already_exists") không bao giờ
	// chạy, bang nằm mãi ở wait_sync và KHÔNG một lời mời tộc nào được gửi.
	//
	// Đo trên log phase12 (15:55-16:44): 5 ORG_TONG_CREATE_SENT, 0
	// ORG_INVITE_SENT, 0 ORG_STATE_CHANGE nào tới invite_kins/create_reconcile,
	// và 589 ORG_PLAN_INVALIDATED — đúng dấu hiệu hai bên lệch nhau: bộ điều
	// phối chọn task GUILD_* (vì RoleTaskPending xét tongTaskPending TRƯỚC
	// kinTaskPending) còn Plan() trả về kế hoạch của TỘC.
	//
	// Dùng thẳng tongTaskPending làm cổng thì hai bên không thể lệch nữa: hễ bộ
	// điều phối coi là còn việc bang thì chỗ sinh kế hoạch cũng chạy FSM bang.
	if tong := c.tongForKey(role); tong != nil {
		if pending, _ := c.tongTaskPending(state, now); pending {
			return c.appendFriendship(c.stepTong(tong, state, now), state, now)
		}
	}
	if kin := ownKin; kin != nil {
		if pending, _ := c.kinTaskPending(state, now); pending {
			return c.appendFriendship(c.stepKin(kin, state, now), state, now)
		}
		if plan := c.stepKin(kin, state, now); !plan.Empty() {
			return c.appendFriendship(plan, state, now)
		}
		// Bang chủ cũng là tộc trưởng. Giữ FSM bang lại trong lúc tộc CHƯA tồn
		// tại — lập bang cần tộc đã có thật.
		//
		// Trước đây điều kiện là `kin.state != kinDone`, và đó là nguồn của một
		// livelock: kin không bao giờ tới kinDone khi còn thành viên cấu hình chưa
		// vào tộc (stepKinPostCreate CỐ Ý giữ trạng thái quan sát để người đăng
		// nhập muộn vẫn được mời). Trong khi đó RoleTaskPending lại xét
		// tongTaskPending TRƯỚC kinTaskPending, nên bộ điều phối chọn task
		// GUILD_JOIN_CREATE_TEAM còn Plan() ở đây trả về kế hoạch của TỘC
		// (State="assistant", Reason="wait_master_kin_done") — hai bên không khớp.
		//
		// Đo 17/08/2026: 13.435 lần lý do tong_wait_kins, 908 ORG_PLAN_INVALIDATED
		// với plan_task_id=GUILD_JOIN_CREATE_TEAM state=assistant, và KHÔNG một
		// bang nào được lập (gamecenter: 23 Kin:CreateKin_GC, 0 sự kiện Tong:).
		//
		// tongTaskPending đã tự có hàng rào riêng (đòi tộc trưởng là bang chủ, tộc
		// đã xong di dời, không còn PT nghi thức), nên không cần chặn thêm ở đây.
		// stepKin trả về rỗng nghĩa là tộc không có việc gì trong nhịp này.
		if kin.state != kinDone && state.snapshot.Kin.KinID == 0 {
			return c.appendFriendship(Plan{State: kin.state.String(), Reason: "wait_master_kin_created"}, state, now)
		}
	}
	if tong := c.tongForKey(role); tong != nil {
		if plan := c.stepTong(tong, state, now); !plan.Empty() {
			return c.appendFriendship(plan, state, now)
		}
	}
	if plan := c.planConfiguredTeam(state, now); !plan.Empty() {
		return plan
	}
	// Người tham gia nghi thức giữ nguyên vị trí, không đi lang thang.
	return c.appendFriendship(c.holdingPlan(state), state, now)
}

// reconcilePendingInvitesLocked removes replies that can no longer be sent.
// The caller must hold c.mu.
func (c *Coordinator) reconcilePendingInvitesLocked(state *roleState, now time.Time) {
	if state == nil {
		return
	}
	if invite := state.pendingKinInvite; invite != nil {
		switch {
		case invite.Generation != state.snapshot.Generation:
			state.pendingKinInvite = nil
		case now.Sub(invite.ReceivedAt) > c.config.InviteTTL:
			state.pendingKinInvite = nil
			c.log("ORG_INVITE_EXPIRED", "type", "kin", "role", state.info.RoleName, "kin", invite.KinName)
		case state.snapshot.KinKnown && state.snapshot.Kin.KinID != 0:
			state.pendingKinInvite = nil
		}
	}
	if invite := state.pendingTongInvite; invite != nil {
		switch {
		case invite.Generation != state.snapshot.Generation:
			state.pendingTongInvite = nil
		case now.Sub(invite.ReceivedAt) > c.config.InviteTTL:
			state.pendingTongInvite = nil
			c.log("ORG_INVITE_EXPIRED", "type", "tong", "role", state.info.RoleName, "tong", invite.TongName)
		case state.snapshot.KinKnown && state.snapshot.Kin.TongID != 0:
			state.pendingTongInvite = nil
		}
	}
}

// replyPendingInvite trả về gói chấp nhận lời mời đang chờ, nếu có.
func (c *Coordinator) replyPendingInvite(state *roleState, now time.Time) (Plan, bool) {
	c.reconcilePendingInvitesLocked(state, now)
	if invite := state.pendingKinInvite; invite != nil {
		packet, err := gsscript.BuildKinInviteReply(invite.KinID, invite.InviterID, true)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "kin", "role", state.info.RoleName, "error", err.Error())
			return Plan{}, false
		}
		c.log("ORG_INVITE_ACCEPTED",
			"type", "kin", "role", state.info.RoleName,
			"kin", invite.KinName, "inviter", invite.InviterName)
		return Plan{Packets: [][]byte{packet}, State: "accept_kin_invite"}, true
	}
	if invite := state.pendingTongInvite; invite != nil {
		packet, err := gsscript.BuildTongInviteReply(invite.InviterPlayerID, true)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "tong", "role", state.info.RoleName, "error", err.Error())
			return Plan{}, false
		}
		c.log("ORG_INVITE_ACCEPTED",
			"type", "tong", "role", state.info.RoleName,
			"tong", invite.TongName, "inviter", invite.InviterName)
		return Plan{Packets: [][]byte{packet}, State: "accept_tong_invite"}, true
	}
	return Plan{}, false
}

// OnKinInvite nhận callback Kin:InviteAdd_C2 và quyết định có chấp nhận không.
//
// Bốn điều kiện, thiếu một cái là bỏ qua im lặng: đúng tộc cấu hình, người mời
// đúng là tộc trưởng hoặc tộc phó cấu hình, bản thân chưa có tộc, và tính năng
// mời đang bật. Không bao giờ nhận lời mời ngẫu nhiên.
func (c *Coordinator) OnKinInvite(role string, generation uint64, kinID gsscript.KinID, inviter gsscript.KinMemberID,
	kinName, inviterName string, now time.Time) {

	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roleForServerEventLocked(role, generation, "kin_invite")
	if state == nil {
		return
	}
	reject := func(reason string) {
		c.log("ORG_INVITE_REJECTED", "type", "kin", "role", role,
			"kin", kinName, "inviter", inviterName, "reason", reason)
	}
	if !strings.EqualFold(kinName, state.info.KinName) {
		reject("kin_mismatch")
		return
	}
	if kinID == 0 || inviter == 0 {
		reject("invalid_invite_identity")
		return
	}
	spec, ok := c.catalog.Kin(state.info.KinName)
	if !ok {
		reject("kin_unknown")
		return
	}
	if !strings.EqualFold(inviterName, spec.LeaderName) &&
		!strings.EqualFold(inviterName, spec.AssistantName) {
		reject("inviter_not_configured")
		return
	}
	if state.snapshot.Kin.KinID != 0 {
		reject("already_in_kin")
		return
	}
	state.pendingKinInvite = &kinInvite{
		KinID:       kinID,
		InviterID:   inviter,
		KinName:     kinName,
		InviterName: inviterName,
		ReceivedAt:  now,
		Generation:  generation,
	}
}

// OnTongInvite nhận callback Tong:InviteAdd_C2.
//
// Người trả lời phải là tộc trưởng (server đòi figure <= 2, bot siết thành đúng
// tộc trưởng) và tộc của họ chưa thuộc bang nào.
func (c *Coordinator) OnTongInvite(role string, generation uint64, inviterPlayerID gsscript.PlayerID,
	tongName, inviterName string, now time.Time) {

	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roleForServerEventLocked(role, generation, "tong_invite")
	if state == nil {
		return
	}
	reject := func(reason string) {
		c.log("ORG_INVITE_REJECTED", "type", "tong", "role", role,
			"tong", tongName, "inviter", inviterName, "reason", reason)
	}
	if !strings.EqualFold(tongName, state.info.TongName) {
		reject("tong_mismatch")
		return
	}
	if inviterPlayerID == 0 {
		reject("invalid_inviter_identity")
		return
	}
	spec, ok := c.catalog.Kin(state.info.KinName)
	if !ok || !strings.EqualFold(spec.LeaderName, state.info.RoleName) {
		reject("not_kin_leader")
		return
	}
	tong, ok := c.catalog.Tong(state.info.TongName)
	if !ok {
		reject("tong_unknown")
		return
	}
	masterKin, ok := c.catalog.Kin(tong.MasterKin)
	if !ok || !strings.EqualFold(masterKin.LeaderName, inviterName) {
		reject("inviter_not_master")
		return
	}
	// Cùng một lỗi, cùng một cách sửa như kinInviteSkipReason: TongID == 0
	// nghĩa là "chưa vào bang nào" HOẶC "chưa nhận được gói KINSTATE". Nhánh
	// already_in_tong chỉ bắt được nghĩa đầu, nên khi ảnh chụp chưa về thì lời
	// mời vào bang được NHẬN dù nhân vật có thể đã ở trong bang rồi.
	//
	// Ảnh chụp chưa về đúng vào lúc vừa rời phòng Du Long — đúng báo cáo
	// "tham gia du long xong thoát ra thì được mời vào bang".
	if !state.snapshot.KinKnown {
		reject("kin_snapshot_unknown")
		return
	}
	if state.snapshot.Kin.TongID != 0 {
		reject("already_in_tong")
		return
	}
	state.pendingTongInvite = &tongInvite{
		InviterPlayerID: inviterPlayerID,
		TongName:        tongName,
		InviterName:     inviterName,
		ReceivedAt:      now,
		Generation:      generation,
	}
}

// OnKinCreateResult handles the explicit GS rejection callback. Success still
// relies on authoritative Kin state sync; this path only avoids a known
// rejection sitting in wait_sync until the generic timeout expires.
func (c *Coordinator) OnKinCreateResult(role string, generation uint64, kinName string,
	result, attempt int32, reason string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := c.roleForServerEventLocked(role, generation, "kin_create_result")
	if state == nil || result >= 1 {
		return
	}
	kin := c.kinForLeader(role)
	if kin == nil || !strings.EqualFold(kin.spec.Name, kinName) {
		return
	}
	if kin.state != kinWaitSync && kin.state != kinCreateReconcile {
		return
	}
	if attempt <= 0 || attempt != kin.createAttempt {
		c.log("ORG_KIN_CREATE_RESULT_STALE", "kin", kin.spec.Name,
			"result", result, "attempt", attempt, "current_attempt", kin.createAttempt)
		return
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "server_rejected"
	}
	kin.createConfirmed = false
	kin.createGeneration = 0
	kin.createBaselineRevision = 0
	kin.createRefreshRevision = 0
	if result >= -4 && result <= -1 {
		c.log("ORG_KIN_CREATE_REJECTED", "kin", kin.spec.Name,
			"result", result, "reason", reason, "attempt", attempt)
		c.blockKin(kin, now, fmt.Sprintf("create_rejected:%d:%s", result, reason))
		return
	}
	c.log("ORG_KIN_CREATE_RETRYABLE", "kin", kin.spec.Name,
		"result", result, "reason", reason, "attempt", attempt)
	kin.blockedReason = ""
	c.setKinState(kin, kinWaitParty, now,
		fmt.Sprintf("create_retryable:%d:%s", result, reason))
}

// AllowTeamInvite protects temporary Kin/Tong ritual parties. Outside an
// active ritual, a group-free bot remains available for a manual invitation;
// configured teams and their Admin cooldown must not turn it into a closed
// party slot.
func (c *Coordinator) AllowTeamInvite(role, inviter string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(role)]
	if state == nil {
		return true
	}
	if team := c.configuredTeamFor(state); team != nil && !team.cooldownUntil.IsZero() {
		return true
	}
	if kin := c.activeKinIntentFor(role); kin != nil {
		return strings.EqualFold(kin.spec.LeaderName, inviter)
	}
	if tong := c.activeTongIntentFor(role); tong != nil {
		masterKin, ok := c.catalog.Kin(tong.spec.MasterKin)
		return ok && strings.EqualFold(masterKin.LeaderName, inviter)
	}
	return true
}

// AllowTeamJoin validates a join request received by a bot captain. Founding
// rituals stay closed to unrelated applicants; ordinary and Admin-cooldown
// parties remain manually usable.
func (c *Coordinator) AllowTeamJoin(captain, applicant string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(captain))]
	if state == nil {
		return true
	}
	if team := c.configuredTeamFor(state); team != nil && !team.cooldownUntil.IsZero() {
		return true
	}
	if leader, party, ok := c.ritualPartyFor(captain); ok {
		return strings.EqualFold(leader, captain) && containsFold(party, applicant)
	}
	return true
}

// RoleInRitual reports whether a Kin/Tong founding party currently owns this
// role. Merely enabling organization or registering a configured role is not
// enough: existing Kin/Tong members must remain available to normal bot work.
func (c *Coordinator) RoleInRitual(role string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roles[strings.ToLower(strings.TrimSpace(role))] == nil {
		return false
	}
	return c.activeKinIntentFor(role) != nil || c.activeTongIntentFor(role) != nil
}

// ObserveKinState nạp KINSTATE mới nhất của một nhân vật.
func (c *Coordinator) ObserveKinState(role string, generation uint64, state gskin.State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.roleForGenerationLocked(role, generation)
	if entry == nil {
		return
	}
	entry.snapshot.Kin = state
	entry.snapshot.KinKnown = true
	if state.KinID != 0 {
		entry.pendingKinInvite = nil
		if kin := c.kinForLeader(role); kin != nil && state.Figure == gskin.FigureCaptain {
			rearmCreate := kin.state == kinCreateReconcile ||
				kin.state == kinBlocked && kin.blockedReason == "create_result_unconfirmed"
			awaitingCreate := kin.state == kinWaitSync || rearmCreate
			if awaitingCreate && (!kin.createConfirmed || rearmCreate) {
				kin.blockedReason = ""
				kin.createConfirmed = true
				kin.createRefreshRevision = 0
				kin.lastRefresh = time.Time{}
				if kin.state == kinCreateReconcile || kin.state == kinBlocked {
					c.setKinState(kin, kinWaitSync, time.Time{}, "authoritative_kinstate_confirmed")
				}
				c.log("ORG_KIN_CREATE_CONFIRMED_BY_STATE", "kin", kin.spec.Name,
					"kin_id", uint32(state.KinID), "generation", generation)
			}
		}
	}
	if state.TongID != 0 {
		entry.pendingTongInvite = nil
		if tong := c.tongForKey(role); tong != nil {
			awaitingCreate := tong.state == tongWaitSync || tong.state == tongCreateReconcile ||
				tong.state == tongBlocked && tong.blockedReason == "create_result_unconfirmed"
			if awaitingCreate {
				tong.createConfirmed = true
				tong.createRefreshRevision = 0
				tong.lastRefresh = time.Time{}
				c.log("ORG_TONG_CREATE_CONFIRMED_BY_STATE", "tong", tong.spec.Name,
					"tong_id", uint32(state.TongID), "generation", generation)
			}
			if tong.state < tongInviteKins || tong.state == tongBlocked {
				tong.blockedReason = ""
				c.setTongState(tong, tongInviteKins, time.Time{}, "authoritative_tong_membership")
			}
		}
	}
	if state.KinID == 0 {
		entry.snapshot.KinRoster = nil
		c.resetCompletedKinForRole(role, "server_kin_missing")
		if kin := c.kinForLeader(role); kin != nil &&
			(kin.state == kinCreateReconcile ||
				kin.state == kinBlocked && kin.blockedReason == "create_result_unconfirmed") &&
			entry.snapshot.Generation != kin.createGeneration {
			clearKinParty(kin)
			kin.blockedReason = ""
			kin.createConfirmed = false
			kin.createGeneration = 0
			kin.createBaselineRevision = 0
			kin.createRefreshRevision = 0
			c.setKinState(kin, kinWaitSelf, time.Time{}, "fresh_kinstate_missing")
		}
	}
	if state.TongID == 0 {
		entry.snapshot.TongBase = nil
		entry.snapshot.TongKins = nil
		c.resetCompletedTongForRole(role, "server_tong_missing")
		if tong := c.tongForKey(role); tong != nil &&
			(tong.state == tongCreateReconcile ||
				tong.state == tongBlocked && tong.blockedReason == "create_result_unconfirmed") &&
			entry.snapshot.Generation != tong.createGeneration {
			clearTongParty(tong)
			tong.blockedReason = ""
			tong.createConfirmed = false
			tong.createGeneration = 0
			tong.createBaselineRevision = 0
			tong.createRefreshRevision = 0
			c.setTongState(tong, tongWaitKins, time.Time{}, "fresh_kinstate_tong_missing")
		}
	}
}

// ObserveKinRoster nạp BASEINFO mới nhất.
func (c *Coordinator) ObserveKinRoster(role string, generation uint64, info gskin.BaseInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.roleForGenerationLocked(role, generation)
	if entry == nil {
		return
	}
	copied := info
	entry.snapshot.KinRoster = &copied
}

// OnKinMemberAdded wakes the leader FSM after the asynchronous GC mutation.
func (c *Coordinator) OnKinMemberAdded(role string, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	c.invalidateKinRosterLocked(role)
}

// OnKinMemberPromoted records the successful callback and forces a full roster
// refresh. Member2Regular does not advance KinDataVer on this server.
func (c *Coordinator) OnKinMemberPromoted(role string, generation uint64, memberID gsscript.KinMemberID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	kin := c.invalidateKinRosterLocked(role)
	if kin != nil && memberID != 0 {
		delete(kin.asked, memberID)
	}
}

// OnKinAssistantSet starts the office cooldown only after the server confirms
// success, then forces the authoritative roster to be read on a later tick.
func (c *Coordinator) OnKinAssistantSet(role string, generation uint64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	kin := c.invalidateKinRosterLocked(role)
	if kin == nil {
		return
	}
	kin.lastAssistant = now
	kin.assistantAsked = time.Time{}
	kin.assistantMemberID = 0
}

func (c *Coordinator) invalidateKinRosterLocked(role string) *kinRuntime {
	info, ok := c.catalog.Role(role)
	if !ok {
		return nil
	}
	kin := c.kins[strings.ToLower(info.KinName)]
	if kin == nil {
		return nil
	}
	// A callback is broadcast to the Kin. Clear every coordinator copy so a
	// non-leader callback cannot leave an authoritative-looking stale snapshot.
	for _, name := range kin.spec.MemberNames {
		if entry := c.roles[strings.ToLower(name)]; entry != nil {
			entry.snapshot.KinRoster = nil
		}
	}
	kin.lastRefresh = time.Time{}
	return kin
}

// ObserveTongBase nạp Tong BASEINFO mới nhất.
func (c *Coordinator) ObserveTongBase(role string, generation uint64, info gstong.BaseInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.roleForGenerationLocked(role, generation)
	if entry == nil {
		return
	}
	copied := info
	entry.snapshot.TongBase = &copied
}

// ObserveTongKins nạp ALL_KIN_INFO mới nhất.
func (c *Coordinator) ObserveTongKins(role string, generation uint64, info gstong.AllKinInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.roleForGenerationLocked(role, generation)
	if entry == nil {
		return
	}
	copied := info
	entry.snapshot.TongKins = &copied
}

// DrainEvents drains every queued event. Runtime sessions should use
// DrainEventsFor so one bot cannot attach its identity to another role's event.
func (c *Coordinator) DrainEvents() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) == 0 {
		return nil
	}
	events := c.events
	c.events = nil
	return events
}

// DrainEventsFor drains events owned by role. Events without a role are
// process-wide diagnostics and may be written by the first available session.
func (c *Coordinator) DrainEventsFor(role string) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.events) == 0 {
		return nil
	}
	role = strings.TrimSpace(role)
	drained := make([]Event, 0, len(c.events))
	remaining := make([]Event, 0, len(c.events))
	for _, event := range c.events {
		if event.OwnerRole == "" || strings.EqualFold(event.OwnerRole, role) {
			drained = append(drained, event)
			continue
		}
		remaining = append(remaining, event)
	}
	if len(remaining) == 0 {
		c.events = nil
	} else {
		c.events = remaining
	}
	return drained
}

func (c *Coordinator) log(name string, fields ...any) {
	// Giới hạn hàng đợi: nếu vì lý do gì đó không ai lấy sự kiện ra thì bộ nhớ
	// không được phép phình mãi.
	const maxEvents = 4096
	if len(c.events) >= maxEvents {
		c.events = c.events[len(c.events)-maxEvents/2:]
	}
	c.events = append(c.events, Event{
		OwnerRole: c.eventOwnerRole(name, fields),
		Name:      name,
		Fields:    fields,
	})
}

func (c *Coordinator) eventOwnerRole(eventName string, fields []any) string {
	field := func(target string) (any, bool) {
		for index := 0; index+1 < len(fields); index += 2 {
			if strings.EqualFold(fmt.Sprint(fields[index]), target) {
				return fields[index+1], true
			}
		}
		return nil, false
	}
	canonicalRole := func(value any) string {
		name := strings.TrimSpace(fmt.Sprint(value))
		if name == "" {
			return ""
		}
		if info, ok := c.catalog.Role(name); ok {
			return info.RoleName
		}
		if state := c.roleSnapshot(name); state != nil {
			return state.info.RoleName
		}
		return ""
	}
	if c.catalog == nil {
		return ""
	}

	// These fields identify the session that caused or received the event.
	for _, key := range []string{"role", "captain", "leader", "master"} {
		if value, ok := field(key); ok {
			if role := canonicalRole(value); role != "" {
				return role
			}
		}
	}
	if strings.HasPrefix(eventName, "ORG_FRIEND") {
		if value, ok := field("from"); ok {
			if role := canonicalRole(value); role != "" {
				return role
			}
		}
	}
	if value, ok := field("tong"); ok {
		if tong, found := c.catalog.Tong(fmt.Sprint(value)); found {
			if kin, found := c.catalog.Kin(tong.MasterKin); found {
				return kin.LeaderName
			}
		}
	}
	if value, ok := field("kin"); ok {
		if kin, found := c.catalog.Kin(fmt.Sprint(value)); found {
			return kin.LeaderName
		}
	}

	// Some shared FSM events use scope/name instead of dedicated kin/tong keys.
	if scopeValue, ok := field("scope"); ok {
		if nameValue, found := field("name"); found {
			if role := c.eventOwnerForScope(fmt.Sprint(scopeValue), nameValue); role != "" {
				return role
			}
		}
	}
	if kindValue, ok := field("kind"); ok {
		if nameValue, found := field("name"); found {
			if role := c.eventOwnerForScope(fmt.Sprint(kindValue), nameValue); role != "" {
				return role
			}
		}
	}
	if value, ok := field("team"); ok {
		if role := c.eventOwnerForScope("team", value); role != "" {
			return role
		}
	}
	if value, ok := field("team_id"); ok {
		teamID, err := strconv.ParseUint(strings.TrimSpace(fmt.Sprint(value)), 10, 32)
		if err == nil && teamID != 0 {
			fallback := ""
			for _, state := range c.roles {
				if uint64(state.snapshot.TeamID) != teamID {
					continue
				}
				if state.snapshot.PlayerID != 0 && state.snapshot.TeamLeaderID == state.snapshot.PlayerID {
					return state.info.RoleName
				}
				if fallback == "" || strings.ToLower(state.info.RoleName) < strings.ToLower(fallback) {
					fallback = state.info.RoleName
				}
			}
			return fallback
		}
	}
	if value, ok := field("from"); ok {
		return canonicalRole(value)
	}
	return ""
}

func (c *Coordinator) eventOwnerForScope(scope string, value any) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "kin", "kin_return":
		if kin, ok := c.catalog.Kin(fmt.Sprint(value)); ok {
			return kin.LeaderName
		}
	case "tong":
		if tong, ok := c.catalog.Tong(fmt.Sprint(value)); ok {
			if kin, ok := c.catalog.Kin(tong.MasterKin); ok {
				return kin.LeaderName
			}
		}
	case "team":
		number, err := strconv.ParseUint(strings.TrimSpace(fmt.Sprint(value)), 10, 16)
		if err == nil {
			if team, ok := c.catalog.Team(uint16(number)); ok {
				return team.LeaderName
			}
		}
	}
	return ""
}

// roleSnapshot trả về trạng thái một nhân vật theo tên. Người gọi phải giữ khoá.
func (c *Coordinator) roleSnapshot(name string) *roleState {
	return c.roles[strings.ToLower(strings.TrimSpace(name))]
}

// TeamSummary mô tả một PT nghi thức (lập tộc hoặc lập bang) đang đóng băng,
// dùng để hiển thị cho admin qua Thẻ Admin. Chỉ những PT còn đang giữ người
// (state từ BuildParty tới WaitSync) mới xuất hiện ở đây — tộc/bang đã xong
// việc thì server đã tự giải tán PT từ lâu, không còn gì để "giải tán" nữa.
type TeamSummary struct {
	// Kind is "team" for persistent configured teams. The legacy kin/tong
	// values remain supported by RequestTeamDismiss for in-flight rituals.
	Kind string
	// Name là tên tộc (Kind=kin) hoặc tên bang (Kind=tong) — cũng là khoá dùng
	// để gọi RequestTeamDismiss.
	Name string
	// TongName là bang mà tộc này thuộc về, rỗng nếu tộc không thuộc bang nào.
	// Chỉ có ý nghĩa khi Kind=kin.
	TongName     string
	Leader       string
	Members      []string
	State        string
	TeamID       uint32
	LeaderOnline bool
	OnlineCount  int
	// LeaderPlayerID là nPlayerId của đội trưởng trên server. Thẻ Admin cần nó
	// để gọi GM.tbGMRole:SendMeThere — hàm đó nhận PlayerID, không nhận tên.
	LeaderPlayerID uint32
	LeaderMapID    int32
}

// Describe trả về một dòng tóm tắt cho admin đọc. Với PT server (Kind=team)
// chỉ giữ hai thông tin Thẻ Admin cần: Tên Đội trưởng và số người đang trong
// team — mọi thông tin khác (trạng thái FSM, số bot online...) đã loại bỏ.
func (summary TeamSummary) Describe() string {
	switch summary.Kind {
	case "team":
		return fmt.Sprintf("Trưởng %s - %d người",
			summary.Leader, len(summary.Members))
	case "tong":
		return fmt.Sprintf("Bang %s - Team %s (%d tộc trưởng, %s)",
			summary.Name, summary.Leader, len(summary.Members), summary.State)
	default:
		if summary.TongName != "" {
			return fmt.Sprintf("Bang %s - Tộc %s - Team %s (%d người, %s)",
				summary.TongName, summary.Name, summary.Leader, len(summary.Members), summary.State)
		}
		return fmt.Sprintf("Tộc %s - Team %s (%d người, %s)",
			summary.Name, summary.Leader, len(summary.Members), summary.State)
	}
}

// TeamSummaries liệt kê mọi PT nghi thức đang hoạt động, thứ tự tất định để
// admin đọc log/màn hình không thấy thứ tự nhảy lung tung giữa hai lần gọi.
func (c *Coordinator) TeamSummaries() []TeamSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.finishTeamDismissals(now)
	return c.teamSummariesLocked(now)
}

type teamSummaryBuilder struct {
	summary      TeamSummary
	leaderID     gsscript.PlayerID
	rosterSeenAt time.Time
	botNames     []string
}

func (c *Coordinator) teamSummariesLocked(now time.Time) []TeamSummary {
	grouped := make(map[uint32]*teamSummaryBuilder)
	for _, state := range c.roles {
		if !state.online || state.snapshot.TeamID == 0 {
			continue
		}
		teamID := state.snapshot.TeamID
		builder := grouped[teamID]
		if builder == nil {
			builder = &teamSummaryBuilder{summary: TeamSummary{
				Kind: "team", Name: fmt.Sprintf("%d", teamID), TeamID: teamID, State: "active",
			}}
			grouped[teamID] = builder
		}
		builder.summary.OnlineCount++
		builder.botNames = append(builder.botNames, state.info.RoleName)
		if state.snapshot.PlayerID != 0 && state.snapshot.PlayerID == state.snapshot.TeamLeaderID {
			builder.summary.Leader = state.info.RoleName
			builder.summary.LeaderOnline = true
			builder.summary.LeaderPlayerID = uint32(state.snapshot.PlayerID)
			builder.summary.LeaderMapID = state.snapshot.MapTemplateID
		}
		if state.seenAt.After(builder.rosterSeenAt) ||
			(state.seenAt.Equal(builder.rosterSeenAt) &&
				len(state.snapshot.TeamMembers) > len(builder.summary.Members)) {
			builder.summary.Members = append([]string(nil), state.snapshot.TeamMembers...)
			builder.leaderID = state.snapshot.TeamLeaderID
			builder.rosterSeenAt = state.seenAt
		}
		if c.activeTongIntentFor(state.info.RoleName) != nil {
			builder.summary.State = "tong_ritual"
		} else if builder.summary.State == "active" && c.activeKinIntentFor(state.info.RoleName) != nil {
			builder.summary.State = "kin_ritual"
		}
	}

	summaries := make([]TeamSummary, 0, len(grouped))
	for teamID, builder := range grouped {
		for _, name := range builder.botNames {
			if !containsFold(builder.summary.Members, name) {
				builder.summary.Members = append(builder.summary.Members, name)
			}
		}
		if builder.summary.Leader == "" && builder.leaderID != 0 {
			for _, state := range c.roles {
				if state.online && state.snapshot.TeamID == teamID &&
					state.snapshot.PlayerID == builder.leaderID {
					builder.summary.Leader = state.info.RoleName
					builder.summary.LeaderOnline = true
					builder.summary.LeaderPlayerID = uint32(state.snapshot.PlayerID)
					builder.summary.LeaderMapID = state.snapshot.MapTemplateID
					break
				}
			}
		}
		if builder.summary.Leader == "" && len(builder.summary.Members) > 0 {
			builder.summary.Leader = builder.summary.Members[0]
		}
		if builder.summary.Leader == "" {
			builder.summary.Leader = "không rõ"
		}
		if _, dismissing := c.teamDismissals[teamID]; dismissing {
			builder.summary.State = "dismissing"
		}
		summaries = append(summaries, builder.summary)
	}
	sort.Slice(summaries, func(a, b int) bool { return summaries[a].TeamID < summaries[b].TeamID })
	return summaries
}

// KinSummary mô tả trạng thái TỔNG QUÁT của một tộc, không giới hạn ở giai
// đoạn còn đang dựng PT nghi thức như TeamSummary. Lý do cần tách riêng: hảo
// hữu chỉ bắt đầu SAU khi tộc đã lập xong (kin.state vượt qua kinWaitSync),
// tức đúng lúc TeamSummary đã ngừng liệt kê tộc này — nếu chỉ có TeamSummary
// thì tiến độ hảo hữu vĩnh viễn không có chỗ hiển thị cho admin xem.
type KinSummary struct {
	Name     string
	TongName string
	Leader   string
	State    string
	// Created cho biết tộc đã thực sự tồn tại trên server chưa (đọc từ KinID
	// của chính tộc trưởng, không suy từ kin.state để tránh lệch nếu tộc trưởng
	// đang offline).
	Created bool
	// RosterCount là số người server xác nhận đang trong tộc; 0 nếu chưa xin
	// được BASEINFO (ví dụ tộc trưởng đang offline).
	RosterCount     int
	ConfiguredCount int
	// FriendDone counts configured roles whose leader/member friendship edges
	// were confirmed by the relation-result callback.
	FriendDone  int
	FriendTotal int
	// InviteStatus exposes the deduplicated reason an online configured member
	// is currently skipped. It is empty while no actionable invite is blocked.
	InviteStatus string
	// LeaderOnline cho biết coordinator có đang thấy phiên của tộc trưởng không.
	// Một tộc mà tộc trưởng không nằm trong lô bot đang chạy thì đứng ở
	// wait_self vĩnh viễn — đúng như thiết kế, không phải lỗi, nhưng phải nói
	// rõ ra thì admin mới phân biệt được với một FSM đang kẹt thật.
	LeaderOnline bool
	// BlockReason là lý do của nhịp FSM gần nhất.
	BlockReason string
	// LeaderPlayerID là nPlayerId của tộc trưởng, 0 khi tộc trưởng offline.
	// Thẻ Admin cần nó cho GM.tbGMRole:SendMeThere.
	LeaderPlayerID uint32
	// InTong cho biết tộc đã thực sự thuộc bang trên server chưa (đọc TongID
	// của chính tộc trưởng), khác hẳn TongName vốn chỉ là cấu hình.
	InTong bool
	// MasterName / MasterPlayerID là bang chủ của bang mà tộc này thuộc về.
	MasterName     string
	MasterPlayerID uint32
	// TongState là trạng thái FSM của BANG, và TongBlockReason là lý do nhịp gần
	// nhất của nó.
	//
	// Thiếu hai trường này thì bảng Kiểm tra không phân biệt được hai tình huống
	// hoàn toàn khác nhau mà cùng in ra "CHUA VAO BANG": bang đã tồn tại nhưng
	// chưa kết nạp tộc này, và bang CHƯA HỀ ĐƯỢC LẬP. Đo trên phase17: 9 tộc
	// "chưa vào bang" gồm 5 tộc thuộc nhóm thứ nhất (VânMộng, HắcMinh) và 4 tộc
	// thuộc nhóm thứ hai (XíchDiễm) — hai nhóm cần hai cách sửa khác hẳn nhau,
	// nhưng báo cáo cũ in y hệt.
	TongState       string
	TongBlockReason string
	// OnlineMembers / MissingMembers chỉ tính nhân vật cấu hình ĐANG ONLINE:
	// người đã vào tộc và người chưa. Đây là số liệu mà mục Kiểm tra của Thẻ
	// Admin cần, và cũng là thứ ghi ra statusKinServer.txt.
	OnlineMembers  []string
	MissingMembers []string
}

// Describe trả về một dòng tóm tắt, ví dụ:
// "Bang ThiênMinh - Tộc ThiênKiếm - Trưởng QuáchTĩnh - 4/4 người - lịch hảo hữu 4/4"
// hoặc, khi tộc chưa lập xong: "Tộc ThiênKiếm - Trưởng QuáchTĩnh (build_party, chưa lập)".
func (summary KinSummary) Describe() string {
	place := fmt.Sprintf("Tộc %s", summary.Name)
	if summary.TongName != "" {
		place = fmt.Sprintf("Bang %s - %s", summary.TongName, place)
	}
	if !summary.Created {
		// Nói rõ tộc trưởng có online không và đang chờ gì: "wait_self, chưa
		// lập" một mình không phân biệt được "tộc trưởng không có trong lô bot
		// này" với "FSM đang kẹt".
		presence := "trưởng offline"
		if summary.LeaderOnline {
			presence = "trưởng online"
		}
		detail := fmt.Sprintf("%s, %s", summary.State, presence)
		if summary.BlockReason != "" {
			detail += ", chờ: " + summary.BlockReason
		}
		return fmt.Sprintf("%s - Trưởng %s (%s, chưa lập)", place, summary.Leader, detail)
	}
	description := fmt.Sprintf("%s - Trưởng %s - %d/%d người - lịch hảo hữu %d/%d",
		place, summary.Leader, summary.RosterCount, summary.ConfiguredCount,
		summary.FriendDone, summary.FriendTotal)
	if summary.InviteStatus != "" {
		description += " - mời tộc: " + summary.InviteStatus
	}
	return description
}

// firstNonEmpty trả về chuỗi không rỗng đầu tiên.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// KinSummaries liệt kê MỌI tộc đã cấu hình, không lọc theo trạng thái như
// TeamSummaries — đây là danh sách để THEO DÕI, không phải để thao tác.
func (c *Coordinator) KinSummaries() []KinSummary {
	c.mu.Lock()
	defer c.mu.Unlock()

	summaries := make([]KinSummary, 0, len(c.kins))
	for _, kin := range c.kins {
		leader := c.roleSnapshot(kin.spec.LeaderName)
		created := leader != nil && leader.snapshot.Kin.KinID != 0
		roster := 0
		if leader != nil && leader.snapshot.KinRoster != nil &&
			leader.snapshot.KinRoster.KinID == leader.snapshot.Kin.KinID {
			roster = len(leader.snapshot.KinRoster.Members)
		}
		friendDone := 0
		for _, name := range kin.spec.MemberNames {
			if kin.friendDone[strings.ToLower(name)] {
				friendDone++
			}
		}
		inviteStatus := kin.inviteWaitReason
		if inviteStatus == "" && len(kin.inviteSkipReasons) > 0 {
			keys := make([]string, 0, len(kin.inviteSkipReasons))
			for key := range kin.inviteSkipReasons {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			const statusLimit = 3
			parts := make([]string, 0, min(len(keys), statusLimit))
			for _, key := range keys[:min(len(keys), statusLimit)] {
				parts = append(parts, key+":"+kin.inviteSkipReasons[key].reason)
			}
			inviteStatus = strings.Join(parts, ",")
			if len(keys) > statusLimit {
				inviteStatus += fmt.Sprintf(",+%d", len(keys)-statusLimit)
			}
		}
		leaderPlayerID := uint32(0)
		kinID := gsscript.KinID(0)
		inTong := false
		if leader != nil {
			leaderPlayerID = uint32(leader.snapshot.PlayerID)
			kinID = leader.snapshot.Kin.KinID
			inTong = leader.snapshot.Kin.TongID != 0
		}
		// Ai đã vào tộc / chưa vào, CHỈ tính người đang online.
		//
		// Nguồn sự thật là KINSTATE của chính từng người chứ không phải roster của
		// tộc trưởng: roster có thể chưa về (xem stepKinPostCreate), còn KINSTATE
		// thì mỗi phiên tự mang theo. Tộc chưa lập (kinID = 0) thì mọi người online
		// đều nằm ở cột "chưa vào" — đúng nghĩa, không phải thiếu dữ liệu.
		var onlineMembers, missingMembers []string
		for _, name := range kin.spec.MemberNames {
			member := c.roleSnapshot(name)
			if member == nil || !member.online {
				continue
			}
			if kinID != 0 && member.snapshot.Kin.KinID == kinID {
				onlineMembers = append(onlineMembers, name)
				continue
			}
			missingMembers = append(missingMembers, name)
		}
		masterName, masterPlayerID := "", uint32(0)
		tongState, tongBlockReason := "", ""
		if kin.spec.TongName != "" {
			if tong, ok := c.catalog.Tong(kin.spec.TongName); ok {
				if masterKin, ok := c.catalog.Kin(tong.MasterKin); ok {
					masterName = masterKin.LeaderName
					if master := c.roleSnapshot(masterName); master != nil {
						masterPlayerID = uint32(master.snapshot.PlayerID)
					}
				}
			}
			if runtime := c.tongs[strings.ToLower(kin.spec.TongName)]; runtime != nil {
				tongState = runtime.state.String()
				tongBlockReason = runtime.blockedReason
			}
		}
		summaries = append(summaries, KinSummary{
			Name:            kin.spec.Name,
			TongName:        kin.spec.TongName,
			Leader:          kin.spec.LeaderName,
			State:           kin.state.String(),
			Created:         created,
			RosterCount:     roster,
			ConfiguredCount: len(kin.spec.MemberNames),
			FriendDone:      friendDone,
			FriendTotal:     len(kin.spec.MemberNames),
			InviteStatus:    inviteStatus,
			LeaderOnline:    leader != nil && leader.online,
			BlockReason:     firstNonEmpty(kin.blockedReason, kin.lastReason),
			LeaderPlayerID:  leaderPlayerID,
			InTong:          inTong,
			MasterName:      masterName,
			MasterPlayerID:  masterPlayerID,
			TongState:       tongState,
			TongBlockReason: tongBlockReason,
			OnlineMembers:   onlineMembers,
			MissingMembers:  missingMembers,
		})
	}
	sort.Slice(summaries, func(a, b int) bool { return summaries[a].Name < summaries[b].Name })
	return summaries
}

// RequestTeamDismiss giải tán một PT nghi thức đang hoạt động: mọi thành viên
// đã đăng ký (đang có phiên sống) nhận lệnh rời PT ngay nhịp Tick kế tiếp của
// chính họ, và tộc/bang liên quan quay lại bước chọn đội hình từ đầu.
//
// Đây là thao tác thủ công (qua Thẻ Admin), không phải một bước trong FSM tự
// động — nên không đụng tới invited/asked hay lịch sử mời, chỉ dọn đội hình
// đang đóng băng để lần chọn sau không vấp phải người "đang bị giữ".
func (c *Coordinator) RequestTeamDismiss(kind, name string) (TeamSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := strings.ToLower(strings.TrimSpace(name))
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "team":
		parsed, err := strconv.ParseUint(strings.TrimSpace(name), 10, 32)
		if err != nil || parsed == 0 {
			return TeamSummary{}, fmt.Errorf("organization: team %q không hợp lệ", name)
		}
		teamID := uint32(parsed)
		now := time.Now()
		c.finishTeamDismissals(now)
		var summary *TeamSummary
		for _, candidate := range c.teamSummariesLocked(now) {
			if candidate.TeamID == teamID {
				copy := candidate
				summary = &copy
				break
			}
		}
		if summary == nil {
			return TeamSummary{}, fmt.Errorf("organization: không có PT server %d đang hoạt động", teamID)
		}
		ownerRole := summary.Leader
		if ownerRole == "" && len(summary.Members) != 0 {
			ownerRole = summary.Members[0]
		}
		dismissal := &teamDismissRuntime{
			ownerRole:     ownerRole,
			affectedTeams: make(map[uint16]struct{}),
		}
		// The captain's roster can be newer than another bot's own snapshot. Use
		// both views so a cross-configured-team ritual cannot rebuild one of its
		// source teams immediately after the shared server party is dismissed.
		for _, roleName := range summary.Members {
			if info, ok := c.catalog.Role(roleName); ok && info.TeamNumber != 0 {
				dismissal.affectedTeams[info.TeamNumber] = struct{}{}
			}
		}
		for _, state := range c.roles {
			if !state.online || state.snapshot.TeamID != teamID {
				continue
			}
			state.pendingTeamDismissID = teamID
			if state.info.TeamNumber != 0 {
				dismissal.affectedTeams[state.info.TeamNumber] = struct{}{}
			}
		}
		c.teamDismissals[teamID] = dismissal
		c.log("ORG_SERVER_TEAM_DISMISS_REQUESTED", "role", ownerRole, "team_id", teamID,
			"members", strings.Join(summary.Members, ","))
		return *summary, nil
	case "kin":
		kin := c.kins[key]
		if kin == nil {
			return TeamSummary{}, fmt.Errorf("organization: không có tộc %q", name)
		}
		if kin.state < kinBuildParty || kin.state > kinCreateReconcile || len(kin.party) == 0 {
			return TeamSummary{}, fmt.Errorf("organization: tộc %q không có PT nghi thức đang hoạt động", name)
		}
		summary := TeamSummary{
			Kind: "kin", Name: kin.spec.Name, TongName: kin.spec.TongName,
			Leader: kin.spec.LeaderName, Members: append([]string(nil), kin.party...), State: kin.state.String(),
		}
		for _, role := range kin.party {
			if member := c.roles[strings.ToLower(role)]; member != nil {
				member.pendingLeaveTeam = true
			}
		}
		c.log("ORG_PARTY_DISMISSED_BY_ADMIN", "kind", "kin", "kin", kin.spec.Name,
			"members", strings.Join(kin.party, ","))
		if kin.state <= kinCreate {
			clearKinParty(kin)
			c.setKinState(kin, kinWaitParty, time.Now(), "admin_dismiss")
		}
		return summary, nil
	case "tong":
		tong := c.tongs[key]
		if tong == nil {
			return TeamSummary{}, fmt.Errorf("organization: không có bang %q", name)
		}
		if tong.state < tongBuildParty || tong.state > tongCreateReconcile || len(tong.party) == 0 {
			return TeamSummary{}, fmt.Errorf("organization: bang %q không có PT nghi thức đang hoạt động", name)
		}
		summary := TeamSummary{
			Kind: "tong", Name: tong.spec.Name, Leader: tong.party[0],
			Members: append([]string(nil), tong.party...), State: tong.state.String(),
		}
		for _, role := range tong.party {
			if member := c.roles[strings.ToLower(role)]; member != nil {
				member.pendingLeaveTeam = true
			}
		}
		c.log("ORG_PARTY_DISMISSED_BY_ADMIN", "kind", "tong", "tong", tong.spec.Name,
			"members", strings.Join(tong.party, ","))
		if tong.state <= tongCreate {
			clearTongParty(tong)
			c.setTongState(tong, tongWaitKins, time.Now(), "admin_dismiss")
		}
		return summary, nil
	default:
		return TeamSummary{}, fmt.Errorf("organization: loại %q không hợp lệ, phải là team, kin hoặc tong", kind)
	}
}

// OnlineRoleCount đếm số nhân vật cấu hình mà coordinator đang thấy phiên sống.
//
// Chỉ đếm vai có trong catalog tổ chức, nên nó KHÔNG phải tổng số bot online của
// tiến trình — Thẻ Admin lấy con số tổng từ bot_online.tsv. Ở đây là mẫu số đúng
// cho mọi tỉ lệ tộc/bang bên dưới.
func (c *Coordinator) OnlineRoleCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, state := range c.roles {
		if state.online {
			count++
		}
	}
	return count
}

// KinStatusReport dựng nội dung tệp statusKinServer.txt.
//
// Ba câu hỏi của mục Kiểm tra, trả lời bằng trạng thái CỦA SERVER chứ không phải
// trạng thái FSM: tộc nào chưa lập, ai đang online mà chưa vào tộc, và tộc nào
// chưa vào bang. Mọi phép đếm chỉ tính nhân vật ĐANG ONLINE — người offline
// không phải một sự cố, và trộn họ vào làm con số mất nghĩa.
func (c *Coordinator) KinStatusReport(now time.Time) string {
	if c == nil {
		return ""
	}
	summaries := c.KinSummaries()
	onlineRoles := c.OnlineRoleCount()

	var builder strings.Builder
	fmt.Fprintf(&builder, "===== KIEM TRA TOC/BANG =====\n")
	fmt.Fprintf(&builder, "Thoi diem: %s\n", now.Format("2006-01-02 15:04:05 -07:00"))
	fmt.Fprintf(&builder, "Nhan vat cau hinh dang online: %d\n", onlineRoles)

	kinsNotCreated := 0
	kinsNotInTong := 0
	membersJoined := 0
	membersMissing := 0
	for _, summary := range summaries {
		if !summary.Created {
			kinsNotCreated++
		}
		if summary.TongName != "" && !summary.InTong {
			kinsNotInTong++
		}
		membersJoined += len(summary.OnlineMembers)
		membersMissing += len(summary.MissingMembers)
	}
	fmt.Fprintf(&builder, "Tong so toc cau hinh: %d\n", len(summaries))
	fmt.Fprintf(&builder, "Toc CHUA LAP: %d\n", kinsNotCreated)
	fmt.Fprintf(&builder, "Toc CHUA VAO BANG: %d\n", kinsNotInTong)
	fmt.Fprintf(&builder, "Nhan vat online DA vao toc: %d\n", membersJoined)
	fmt.Fprintf(&builder, "Nhan vat online CHUA vao toc: %d\n", membersMissing)
	builder.WriteString("\n")

	for _, summary := range summaries {
		created := "DA LAP"
		if !summary.Created {
			created = "CHUA LAP"
		}
		tong := summary.TongName
		if tong == "" {
			tong = "(khong co bang)"
		}
		inTong := "CHUA VAO BANG"
		if summary.InTong {
			inTong = "DA VAO BANG"
		}
		master := summary.MasterName
		if master == "" {
			master = "(khong ro)"
		}
		leaderPresence := "offline"
		if summary.LeaderOnline {
			leaderPresence = "online"
		}
		fmt.Fprintf(&builder, "--- Toc %s ---\n", summary.Name)
		fmt.Fprintf(&builder, "  Bang            : %s (%s)\n", tong, inTong)
		fmt.Fprintf(&builder, "  Bang chu        : %s\n", master)
		if summary.TongState != "" {
			line := summary.TongState
			if summary.TongBlockReason != "" {
				line += " (" + summary.TongBlockReason + ")"
			}
			fmt.Fprintf(&builder, "  FSM bang        : %s\n", line)
		}
		fmt.Fprintf(&builder, "  Toc truong      : %s (%s)\n", summary.Leader, leaderPresence)
		fmt.Fprintf(&builder, "  Trang thai      : %s / FSM %s\n", created, summary.State)
		if summary.BlockReason != "" {
			fmt.Fprintf(&builder, "  Ly do nhip cuoi : %s\n", summary.BlockReason)
		}
		if summary.InviteStatus != "" {
			fmt.Fprintf(&builder, "  Vuong o moi     : %s\n", summary.InviteStatus)
		}
		fmt.Fprintf(&builder, "  Roster server   : %d nguoi (cau hinh %d)\n",
			summary.RosterCount, summary.ConfiguredCount)
		fmt.Fprintf(&builder, "  DA vao toc (%d) : %s\n",
			len(summary.OnlineMembers), joinOrDash(summary.OnlineMembers))
		fmt.Fprintf(&builder, "  CHUA vao toc(%d): %s\n",
			len(summary.MissingMembers), joinOrDash(summary.MissingMembers))
		builder.WriteString("\n")
	}
	return builder.String()
}

func joinOrDash(values []string) string {
	if len(values) == 0 {
		return "-"
	}
	return strings.Join(values, ", ")
}

// tongGateNoteInterval là khoảng cách tối thiểu giữa hai lần in cùng một lý do
// "bang chưa lập được".
const tongGateNoteInterval = 60 * time.Second

// noteTongGate ghi lại ĐÚNG điều kiện đang chặn việc lập bang.
//
// Vì sao phải có: khi tongTaskPending trả về false, mọi tác vụ GUILD_* của bang
// chủ chỉ hiện block_reason=organization_peer_or_snapshot_pending — một câu nói
// "không có việc gì", giống hệt nhau cho mười nguyên nhân khác nhau. Đo trên
// phase17 (19/08/2026): bang XíchDiễm KHÔNG XUẤT HIỆN một lần nào trong toàn bộ
// 717MB log — không ORG_STATE_CHANGE, không ORG_INVITE_SENT — trong khi bang chủ
// MộDungPhục online suốt 23 phút, đã lập xong tộc ViêmLong lúc 11:00:41
// (ORG_MEMBERSHIP_AUTHORITATIVE kin_id=2574329591 member_id=1 tong_id=0
// figure=toc_truong) và đứng yên ở thôn nhà map 4. Bốn tộc XíchDiễm vì thế nằm
// trong nhóm "chưa vào bang" mà không một dòng log nào nói vì sao.
//
// Đây là chỗ DUY NHẤT biết câu trả lời, vì nó nhìn thấy cả bốn cổng cùng lúc.
// Ghi có tiết chế: chỉ khi lý do ĐỔI, hoặc mỗi tongGateNoteInterval.
func (c *Coordinator) noteTongGate(role string, tong *tongRuntime, state *roleState,
	reason string, now time.Time) {

	if c.tongGateNotes == nil {
		c.tongGateNotes = make(map[string]tongGateNote)
	}
	key := strings.ToLower(strings.TrimSpace(role))
	previous, seen := c.tongGateNotes[key]
	if seen && previous.reason == reason && now.Sub(previous.at) < tongGateNoteInterval {
		return
	}
	c.tongGateNotes[key] = tongGateNote{reason: reason, at: now}
	fields := []any{"role", role, "reason", reason}
	if tong != nil {
		fields = append(fields, "tong", tong.spec.Name, "tong_state", tong.state.String(),
			"master_kin", tong.spec.MasterKin, "party_size", len(tong.party),
			"required_party", c.config.TongPartySize)
	} else if state != nil {
		fields = append(fields, "tong", state.info.TongName)
	}
	if state != nil {
		fields = append(fields, "online", state.online,
			"player_id", uint32(state.snapshot.PlayerID),
			"camp", uint8(state.snapshot.Camp), "camp_valid", state.snapshot.Camp.Valid(),
			"kin_id", uint32(state.snapshot.Kin.KinID),
			"kin_figure", uint8(state.snapshot.Kin.Figure),
			"tong_id", uint32(state.snapshot.Kin.TongID),
			"generation", state.snapshot.Generation)
	}
	if ownKin := c.kinForLeader(role); ownKin != nil {
		fields = append(fields, "own_kin", ownKin.spec.Name,
			"own_kin_state", ownKin.state.String(),
			"own_kin_relocation_done", ownKin.relocationDone,
			"own_kin_party_size", len(ownKin.party))
	}
	c.log("ORG_TONG_GATE_BLOCKED", fields...)
}

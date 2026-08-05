package organization

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

// kinState là bước hiện tại của việc lập một tộc.
type kinState int

const (
	kinWaitSelf   kinState = iota // chờ biết trạng thái của chính tộc trưởng
	kinWaitParty                  // chờ đủ người đủ điều kiện online
	kinBuildParty                 // đã đóng băng đội hình, đang dựng PT
	kinTravel                     // đưa cả nhóm về Dương Châu
	kinEnsureCash                 // xin cấp bạc
	kinCreate                     // đã gửi CreateKin, chờ server
	kinWaitSync                   // chờ KINSTATE xác nhận
	kinInviteMembers
	kinPromote
	kinAssistant
	kinDone
	kinBlocked
)

func (state kinState) String() string {
	switch state {
	case kinWaitSelf:
		return "wait_self"
	case kinWaitParty:
		return "wait_party"
	case kinBuildParty:
		return "build_party"
	case kinTravel:
		return "travel"
	case kinEnsureCash:
		return "ensure_cash"
	case kinCreate:
		return "create"
	case kinWaitSync:
		return "wait_sync"
	case kinInviteMembers:
		return "invite_members"
	case kinPromote:
		return "promote"
	case kinAssistant:
		return "assistant"
	case kinDone:
		return "done"
	case kinBlocked:
		return "blocked"
	}
	return "unknown"
}

// kinRuntime là trạng thái chạy của một tộc.
type kinRuntime struct {
	spec  *KinSpec
	state kinState
	since time.Time

	// party là đội hình đã đóng băng: tên tộc trưởng đứng đầu.
	party []string
	// invited remembers the last invite sent to each live character session.
	// A new generation has no pending server invite and must be retried at once.
	invited map[string]kinInviteAttempt
	// asked nhớ lần gần nhất đã gửi lệnh chuyển chính thức cho một memberID.
	asked map[gsscript.KinMemberID]time.Time

	lastRefresh   time.Time
	lastAssistant time.Time
	lastPromote   time.Time
	// assistantAsked throttles retries while the success callback is in flight.
	// The one-hour business cooldown starts only from Kin:SetAssistant_C2.
	assistantAsked    time.Time
	assistantMemberID gsscript.KinMemberID
	lastCreate        time.Time
	createAttempt     int32
	kinFullLogged     bool
	blockedReason     string

	// inviteWaitReason and inviteSkipReasons are diagnostic state only. They
	// suppress identical logs while keeping the Admin status specific enough to
	// explain why an online configured member was not invited.
	inviteWaitReason     string
	inviteWaitGeneration uint64
	inviteSkipReasons    map[string]kinInviteSkip

	// friendDone[role] is true after the bounded retry schedule is exhausted for
	// every configured Kin peer. It is progress bookkeeping, not server success.
	friendDone map[string]bool
}

type kinInviteSkip struct {
	generation uint64
	reason     string
}

type kinInviteAttempt struct {
	sentAt     time.Time
	generation uint64
}

// kinForLeader trả về tộc mà nhân vật này làm tộc trưởng. Người gọi giữ khoá.
func (c *Coordinator) kinForLeader(role string) *kinRuntime {
	info, ok := c.catalog.Role(role)
	if !ok {
		return nil
	}
	kin := c.kins[strings.ToLower(info.KinName)]
	if kin == nil || !strings.EqualFold(kin.spec.LeaderName, role) {
		return nil
	}
	return kin
}

// resetCompletedKinForRole makes a completed FSM re-read authoritative state
// after the leader reconnects or KINSTATE reports that the configured Kin is gone.
func (c *Coordinator) resetCompletedKinForRole(role, reason string) {
	kin := c.kinForLeader(role)
	if kin == nil || kin.state != kinDone {
		return
	}
	kin.party = nil
	clear(kin.invited)
	clear(kin.asked)
	kin.lastRefresh = time.Time{}
	kin.lastAssistant = time.Time{}
	kin.lastPromote = time.Time{}
	kin.assistantAsked = time.Time{}
	kin.assistantMemberID = 0
	kin.lastCreate = time.Time{}
	kin.kinFullLogged = false
	kin.blockedReason = ""
	kin.inviteWaitReason = ""
	kin.inviteWaitGeneration = 0
	clear(kin.inviteSkipReasons)
	c.setKinState(kin, kinWaitSelf, time.Time{}, reason)
}

// activeKinIntentFor trả về tộc đang giữ nhân vật này trong PT nghi thức.
func (c *Coordinator) activeKinIntentFor(role string) *kinRuntime {
	for _, kin := range c.kins {
		if kin.state < kinBuildParty || kin.state > kinWaitSync {
			continue
		}
		if containsFold(kin.party, role) {
			return kin
		}
	}
	return nil
}

// dropIntentsFor huỷ mọi đội hình đã đóng băng có chứa nhân vật vừa rớt mạng.
func (c *Coordinator) dropIntentsFor(roleKey string) {
	for _, kin := range c.kins {
		if kin.state < kinBuildParty || kin.state > kinWaitSync {
			continue
		}
		if !containsFold(kin.party, roleKey) {
			continue
		}
		// Đã gửi CreateKin rồi thì KHÔNG huỷ: server có thể đang xử lý, và bỏ dở
		// ở đây sẽ khiến lượt sau tưởng chưa tạo rồi gửi lần hai.
		if kin.state == kinCreate || kin.state == kinWaitSync {
			continue
		}
		c.log("ORG_PARTY_RELEASED", "kind", "kin", "kin", kin.spec.Name, "reason", "member_offline")
		kin.party = nil
		kin.state = kinWaitParty
	}
	for _, tong := range c.tongs {
		if tong.state < tongBuildParty || tong.state > tongWaitSync {
			continue
		}
		if !containsFold(tong.party, roleKey) {
			continue
		}
		if tong.state == tongCreate || tong.state == tongWaitSync {
			continue
		}
		c.log("ORG_PARTY_RELEASED", "kind", "tong", "tong", tong.spec.Name, "reason", "member_offline")
		tong.party = nil
		tong.state = tongWaitKins
	}
}

func (c *Coordinator) setKinState(kin *kinRuntime, next kinState, now time.Time, reason string) {
	if kin.state == next {
		return
	}
	c.log("ORG_STATE_CHANGE", "scope", "kin", "kin", kin.spec.Name,
		"from", kin.state.String(), "to", next.String(), "reason", reason)
	kin.state = next
	kin.since = now
}

func (c *Coordinator) blockKin(kin *kinRuntime, now time.Time, reason string) Plan {
	if kin.blockedReason != reason {
		kin.blockedReason = reason
		c.log("ORG_BLOCKED", "scope", "kin", "kin", kin.spec.Name, "reason", reason)
	}
	c.setKinState(kin, kinBlocked, now, reason)
	return Plan{State: kinBlocked.String(), Reason: reason}
}

// stepKin chạy một nhịp của FSM tộc. leader là trạng thái của tộc trưởng.
func (c *Coordinator) stepKin(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	snapshot := leader.snapshot

	// Đã có tộc: nhảy thẳng sang phần hậu kỳ. Đây cũng là đường phục hồi sau khi
	// bot khởi động lại giữa chừng — postcondition được đọc trước mọi hành động.
	if snapshot.Kin.KinID != 0 {
		if kin.state < kinInviteMembers || kin.state == kinBlocked {
			kin.blockedReason = ""
			c.setKinState(kin, kinInviteMembers, now, "kin_already_exists")
			kin.party = nil
		}
		return c.stepKinPostCreate(kin, leader, now)
	}
	if !c.config.CreateEnabled {
		return Plan{State: kin.state.String(), Reason: "create_capability_disabled"}
	}
	if kin.state == kinBlocked || kin.state == kinDone {
		return Plan{State: kin.state.String(), Reason: kin.blockedReason}
	}

	switch kin.state {
	case kinWaitSelf:
		if snapshot.PlayerID == 0 {
			return Plan{State: kin.state.String(), Reason: "wait_player_id"}
		}
		if !snapshot.Camp.Valid() {
			return Plan{State: kin.state.String(), Reason: "wait_camp"}
		}
		if snapshot.Level < c.config.KinCreateMinLevel {
			return Plan{State: kin.state.String(), Reason: "leader_level"}
		}
		c.setKinState(kin, kinWaitParty, now, "self_ready")
		fallthrough

	case kinWaitParty:
		party, ok := c.selectKinParty(kin, leader)
		if !ok {
			return Plan{State: kin.state.String(), Reason: "wait_members"}
		}
		if snapshot.TeamID != 0 && !foundingTeamAdoptable(snapshot, party) {
			// A manually formed party remains under the player's control. Starting the
			// ritual here would make planRitualTeamRelease leave or dismiss that party.
			return Plan{State: kin.state.String(), Reason: "leader_manual_team"}
		}
		kin.party = party
		c.log("ORG_PARTY_SELECTED", "kind", "kin", "kin", kin.spec.Name,
			"key", kin.spec.LeaderName, "members", strings.Join(party[1:], ","), "size", len(party))
		c.setKinState(kin, kinBuildParty, now, "party_selected")
		if snapshot.TeamID != 0 {
			return Plan{Hold: true, State: kin.state.String(), Reason: "adopt_existing_team"}
		}
		return Plan{Packets: [][]byte{gsteam.BuildCreate()}, Hold: true, State: kin.state.String()}

	case kinBuildParty:
		return c.stepBuildParty(kin.party, snapshot, now, kin.since,
			c.config.PartyAssembleTimeout,
			func(reason string) { c.setKinState(kin, kinWaitParty, now, reason); kin.party = nil },
			func() { c.setKinState(kin, kinTravel, now, "party_ready") },
			kin.state.String())

	case kinTravel:
		if !c.config.TravelEnabled {
			c.setKinState(kin, kinEnsureCash, now, "travel_disabled")
			return Plan{State: kin.state.String()}
		}
		if now.Sub(kin.since) > c.config.TravelTimeout {
			c.setKinState(kin, kinWaitParty, now, "travel_timeout")
			kin.party = nil
			return Plan{}
		}
		if c.partyAtEnvoy(kin.party) {
			c.setKinState(kin, kinEnsureCash, now, "party_at_envoy")
			return Plan{Hold: true, State: kin.state.String()}
		}
		return Plan{Travel: true, State: kin.state.String(), Reason: "rally_yangzhou"}

	case kinEnsureCash:
		if !snapshot.HasCash {
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_cash_sync"}
		}
		if uint64(snapshot.Cash) >= c.config.CashCreateKin {
			c.setKinState(kin, kinCreate, now, "cash_ready")
			return Plan{Hold: true, State: kin.state.String()}
		}
		if !c.config.CashGrantEnabled {
			return c.blockKin(kin, now, "cash_grant_disabled")
		}
		if now.Sub(kin.since) > c.config.CashTimeout {
			c.setKinState(kin, kinEnsureCash, now, "cash_retry")
			kin.since = now
		}
		return Plan{Hold: true, CashTarget: c.config.CashCreateKin, State: kin.state.String()}

	case kinCreate:
		if !c.config.CreateEnabled {
			return c.blockKin(kin, now, "create_disabled")
		}
		if c.config.RequireYangzhou && !c.partyAtEnvoy(kin.party) {
			c.setKinState(kin, kinTravel, now, "party_left_envoy")
			return Plan{}
		}
		if !foundingPartyMatches(snapshot, kin.party) {
			c.setKinState(kin, kinWaitParty, now, "party_drifted")
			kin.party = nil
			return Plan{}
		}
		kin.createAttempt++
		if kin.createAttempt <= 0 {
			kin.createAttempt = 1
		}
		packet, err := gsscript.BuildKinCreateAttempt(kin.spec.Name, snapshot.Camp, kin.createAttempt)
		if err != nil {
			return c.blockKin(kin, now, "build_create_failed:"+err.Error())
		}
		kin.lastCreate = now
		c.setKinState(kin, kinWaitSync, now, "create_sent")
		c.log("ORG_KIN_CREATE_SENT", "kin", kin.spec.Name, "camp", uint8(snapshot.Camp),
			"cash", snapshot.Cash, "party", strings.Join(kin.party, ","),
			"attempt", kin.createAttempt)
		return Plan{Packets: [][]byte{packet}, Hold: true, State: kin.state.String()}

	case kinWaitSync:
		if now.Sub(kin.since) <= c.config.CreateTimeout {
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_kin_sync"}
		}
		// Hết giờ mà chưa thấy tộc. Không gửi lại ngay: luồng tạo tộc đi qua
		// GameCenter nên chậm là bình thường, còn gửi hai lần thì tiền bị trừ hai
		// lần nếu lần đầu thực ra đã thành công.
		c.log("ORG_KIN_CREATE_TIMEOUT", "kin", kin.spec.Name,
			"waited_seconds", int(now.Sub(kin.since).Seconds()))
		c.setKinState(kin, kinWaitParty, now, "create_timeout")
		kin.party = nil
		return Plan{Packets: [][]byte{gskin.BuildRefreshFull()}}
	}
	return Plan{State: kin.state.String()}
}

// stepBuildParty là phần dùng chung của việc dựng PT nghi thức cho tộc và bang.
func (c *Coordinator) stepBuildParty(party []string, snapshot Snapshot, now, since time.Time,
	timeout time.Duration, teardown func(string), ready func(), stateName string) Plan {

	if now.Sub(since) > timeout {
		teardown("assemble_timeout")
		return Plan{Packets: [][]byte{gsteam.BuildDismiss()}}
	}
	if snapshot.TeamID == 0 {
		return Plan{Packets: [][]byte{gsteam.BuildCreate()}, Hold: true,
			State: stateName, Reason: "create_ritual_team"}
	}
	if snapshot.TeamID != 0 && snapshot.TeamLeaderID != 0 &&
		snapshot.TeamLeaderID != snapshot.PlayerID {
		// Bị kéo vào đội của người khác: bỏ đội rồi dựng lại từ đầu.
		teardown("not_team_leader")
		return Plan{Packets: [][]byte{gsteam.BuildLeave()}}
	}
	if teamMatches(snapshot.TeamMembers, party) {
		ready()
		return Plan{Hold: true, State: stateName}
	}
	// Mời từng người còn thiếu, mỗi nhịp một người: server xử lý lời mời tuần tự
	// và gửi dồn chỉ làm khó việc đối chiếu log.
	for _, name := range party[1:] {
		if containsFold(snapshot.TeamMembers, name) {
			continue
		}
		return Plan{
			Packets: [][]byte{gsteam.BuildInviteByName(name)},
			Hold:    true,
			State:   stateName,
			Reason:  "invite:" + name,
		}
	}
	return Plan{Hold: true, State: stateName, Reason: "wait_team_sync"}
}

// foundingPartyMatches requires a real server team even for a solo Kin. This
// keeps every configured PT leader visible/usable as a captain before creation
// and gives the server an exact founding roster instead of a special no-team path.
func foundingPartyMatches(snapshot Snapshot, expected []string) bool {
	return snapshot.TeamID != 0 && snapshot.PlayerID != 0 &&
		snapshot.TeamLeaderID == snapshot.PlayerID &&
		teamMatches(snapshot.TeamMembers, expected)
}

// foundingTeamAdoptable permits reuse only when the configured leader owns the
// current party and every visible member belongs to the selected ritual roster.
func foundingTeamAdoptable(snapshot Snapshot, expected []string) bool {
	return snapshot.TeamID != 0 && snapshot.PlayerID != 0 &&
		snapshot.TeamLeaderID == snapshot.PlayerID &&
		containsFold(snapshot.TeamMembers, expected[0]) &&
		!rosterHasOutsider(snapshot.TeamMembers, expected)
}

// selectKinParty freezes the leader plus every eligible online/free member of
// the leader's configured persistent team, up to the server party cap. The
// configured KinPartySize is only the minimum: with the default value 1 an
// offline or manually-grouped member never blocks solo founding.
func (c *Coordinator) selectKinParty(kin *kinRuntime, leader *roleState) ([]string, bool) {
	if !leader.eligibleForKinCreate(c.config) {
		return nil, false
	}

	candidateNames := kin.spec.MemberNames
	if team := c.configuredTeamFor(leader); team != nil &&
		strings.EqualFold(team.spec.LeaderName, leader.info.RoleName) {
		candidateNames = team.spec.MemberNames
	}

	party := make([]string, 0, gsteam.MaxMember)
	party = append(party, kin.spec.LeaderName)
	for _, name := range candidateNames {
		if strings.EqualFold(name, kin.spec.LeaderName) {
			continue
		}
		state := c.roleSnapshot(name)
		if state == nil || !state.eligibleForKinCreate(c.config) {
			continue
		}
		if !strings.EqualFold(state.info.KinName, kin.spec.Name) {
			continue
		}
		if c.activeKinIntentFor(name) != nil || c.activeTongIntentFor(name) != nil {
			continue // đang bị một nghi thức khác giữ
		}
		if state.snapshot.TeamID != 0 && !c.inLeadersCurrentTeam(leader, state) {
			continue // đang dùng PT thủ công; không cưỡng bức rời để lập tộc
		}
		party = append(party, state.info.RoleName)
		if len(party) == gsteam.MaxMember {
			break
		}
	}
	if len(party) < c.config.KinPartySize {
		return nil, false
	}
	return party, true
}

func (c *Coordinator) inLeadersCurrentTeam(leader, member *roleState) bool {
	teamID := leader.snapshot.TeamID
	if teamID == 0 || leader.snapshot.TeamLeaderID != leader.snapshot.PlayerID ||
		member.snapshot.TeamID != teamID {
		return false
	}
	return containsFold(leader.snapshot.TeamMembers, member.info.RoleName)
}

// partyAtEnvoy cho biết cả đội hình đã tập kết quanh NPC Đặc sứ chưa.
func (c *Coordinator) partyAtEnvoy(party []string) bool {
	if !c.config.RequireYangzhou {
		return true
	}
	for _, name := range party {
		state := c.roleSnapshot(name)
		if state == nil || !state.atEnvoy(c.config) {
			return false
		}
	}
	return true
}

// stepKinPostCreate chạy phần sau khi tộc đã tồn tại: mời, chuyển chính thức,
// bổ nhiệm tộc phó.
func (c *Coordinator) stepKinPostCreate(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	snapshot := leader.snapshot
	roster := snapshot.KinRoster

	// Không có roster thì không làm gì cả: mọi quyết định ở đây đều cần memberID
	// thật, và memberID đoán ra là memberID sai.
	if roster == nil {
		c.noteKinInviteWait(kin, leader, "roster_missing")
		return c.refreshKin(kin, now, "wait_roster")
	}
	if roster.KinID != snapshot.Kin.KinID {
		c.noteKinInviteWait(kin, leader, "roster_kin_mismatch")
		return c.refreshKin(kin, now, "wait_roster")
	}
	kin.inviteWaitReason = ""
	kin.inviteWaitGeneration = 0
	if !strings.EqualFold(roster.Name, kin.spec.Name) {
		return c.blockKin(kin, now, "kin_name_drift:"+roster.Name)
	}

	if plan, done := c.stepKinInvite(kin, leader, roster, now); !done {
		return plan
	}
	if plan, done := c.stepKinPromote(kin, snapshot.Kin.KinID, roster, now); !done {
		return plan
	}
	if plan, done := c.stepKinAssistant(kin, roster, now); !done {
		return plan
	}

	// Chỉ chốt DONE khi mọi nhân vật cấu hình đã ở trong tộc, hoặc tộc đã chạm
	// cap của server.
	//
	// Đây là điểm dễ sai nhất của cả FSM: "không còn việc để làm ngay bây giờ"
	// KHÔNG đồng nghĩa với "đã xong". Người chưa vào tộc phần lớn chỉ là đang
	// offline, và nếu chốt DONE ở đây thì tộc trưởng ngừng quan sát vĩnh viễn —
	// những người đăng nhập sau sẽ không bao giờ được mời.
	missing := c.missingKinMembers(kin, roster)
	if len(missing) > 0 && roster.Occupancy() < c.config.ServerKinCap {
		return c.refreshKin(kin, now, "waiting_members_offline:"+strings.Join(missing, ","))
	}
	c.setKinState(kin, kinDone, now, "postconditions_met")
	c.log("ORG_KIN_DONE", "kin", kin.spec.Name, "kin_id", uint32(roster.KinID),
		"members", len(roster.Members), "occupancy", roster.Occupancy())
	return Plan{State: kinDone.String()}
}

func (c *Coordinator) noteKinInviteWait(kin *kinRuntime, leader *roleState, reason string) {
	generation := leader.snapshot.Generation
	if kin.inviteWaitReason == reason && kin.inviteWaitGeneration == generation {
		return
	}
	kin.inviteWaitReason = reason
	kin.inviteWaitGeneration = generation
	rosterKinID := gsscript.KinID(0)
	if leader.snapshot.KinRoster != nil {
		rosterKinID = leader.snapshot.KinRoster.KinID
	}
	c.log("ORG_KIN_INVITE_WAIT", "kin", kin.spec.Name,
		"leader", leader.info.RoleName, "reason", reason,
		"kin_id", uint32(leader.snapshot.Kin.KinID),
		"roster_kin_id", uint32(rosterKinID), "generation", generation)
}

// missingKinMembers liệt kê nhân vật cấu hình chưa có trong roster của server.
func (c *Coordinator) missingKinMembers(kin *kinRuntime, roster *gskin.BaseInfo) []string {
	var missing []string
	for _, name := range kin.spec.MemberNames {
		if _, inKin := roster.FindName(name); !inKin {
			missing = append(missing, name)
		}
	}
	return missing
}

// refreshKin xin lại BASEINFO đầy đủ, có tiết chế.
func (c *Coordinator) refreshKin(kin *kinRuntime, now time.Time, reason string) Plan {
	if !kin.lastRefresh.IsZero() && now.Sub(kin.lastRefresh) < c.config.RefreshInterval {
		return Plan{State: kin.state.String(), Reason: reason}
	}
	kin.lastRefresh = now
	return Plan{Packets: [][]byte{gskin.BuildRefreshFull()}, State: kin.state.String(), Reason: reason}
}

// stepKinInvite mời các nhân vật cấu hình đang online mà chưa vào tộc.
func (c *Coordinator) stepKinInvite(kin *kinRuntime, leader *roleState,
	roster *gskin.BaseInfo, now time.Time) (Plan, bool) {

	if !c.config.InviteEnabled {
		return Plan{}, true
	}
	if roster.Occupancy() >= c.config.ServerKinCap {
		if !kin.kinFullLogged {
			kin.kinFullLogged = true
			c.log("ORG_KIN_FULL", "kin", kin.spec.Name,
				"occupancy", roster.Occupancy(), "server_cap", c.config.ServerKinCap,
				"configured", len(kin.spec.MemberNames))
		}
		return Plan{}, true
	}
	kin.kinFullLogged = false

	for _, name := range kin.spec.MemberNames {
		if strings.EqualFold(name, kin.spec.LeaderName) {
			continue
		}
		key := strings.ToLower(name)
		if _, inKin := roster.FindName(name); inKin {
			delete(kin.invited, key)
			kin.clearInviteSkip(name)
			continue
		}
		state := c.roleSnapshot(name)
		if state == nil || !state.online {
			continue
		}
		if reason := kinInviteSkipReason(state, c.config); reason != "" {
			c.noteKinInviteSkip(kin, leader, state, reason)
			continue
		}
		kin.clearInviteSkip(name)
		if attempt, invited := kin.invited[key]; invited &&
			attempt.generation == state.snapshot.Generation &&
			now.Sub(attempt.sentAt) < c.config.SyncTimeout {
			continue
		}
		packet, err := gsscript.BuildKinInvite(state.snapshot.PlayerID, name)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "kin", "kin", kin.spec.Name,
				"target", name, "error", err.Error())
			continue
		}
		if kin.invited == nil {
			kin.invited = make(map[string]kinInviteAttempt)
		}
		kin.invited[key] = kinInviteAttempt{
			sentAt:     now,
			generation: state.snapshot.Generation,
		}
		c.setKinState(kin, kinInviteMembers, now, "invite_member")
		c.log("ORG_INVITE_SENT", "type", "kin", "kin", kin.spec.Name,
			"target", name, "target_player_id", uint32(state.snapshot.PlayerID))
		return Plan{Packets: [][]byte{packet}, State: kinInviteMembers.String()}, false
	}

	// Mời hết lượt: nếu vẫn còn người cấu hình chưa vào tộc thì chỉ là họ chưa
	// online. Không coi đó là lỗi, cũng không chặn các bước sau.
	return Plan{}, true
}

func kinInviteSkipReason(state *roleState, config Config) string {
	switch {
	case state.snapshot.PlayerID == 0:
		return "player_id_missing"
	case state.snapshot.Kin.KinID != 0:
		return "already_in_kin"
	case state.snapshot.Level < config.KinInviteMinLevel:
		return "level_below_minimum"
	case !state.snapshot.Camp.Valid():
		return "camp_invalid"
	default:
		return ""
	}
}

func (c *Coordinator) noteKinInviteSkip(kin *kinRuntime, leader, target *roleState, reason string) {
	if kin.inviteSkipReasons == nil {
		kin.inviteSkipReasons = make(map[string]kinInviteSkip)
	}
	key := strings.ToLower(target.info.RoleName)
	previous := kin.inviteSkipReasons[key]
	if previous.generation == target.snapshot.Generation && previous.reason == reason {
		return
	}
	kin.inviteSkipReasons[key] = kinInviteSkip{
		generation: target.snapshot.Generation,
		reason:     reason,
	}
	c.log("ORG_KIN_INVITE_SKIP", "kin", kin.spec.Name,
		"leader", leader.info.RoleName, "target", target.info.RoleName,
		"reason", reason, "online", target.online,
		"player_id", uint32(target.snapshot.PlayerID),
		"level", target.snapshot.Level, "camp", uint8(target.snapshot.Camp),
		"target_kin_id", uint32(target.snapshot.Kin.KinID),
		"team_id", target.snapshot.TeamID,
		"generation", target.snapshot.Generation)
}

func (kin *kinRuntime) clearInviteSkip(name string) {
	if kin.inviteSkipReasons != nil {
		delete(kin.inviteSkipReasons, strings.ToLower(name))
	}
}

// stepKinPromote chuyển mọi thành viên đang ký danh lên chính thức.
//
// Quét TOÀN BỘ roster của server chứ không chỉ danh sách trong catalog: figure 4
// là trạng thái của server, và một nhân vật ngoài catalog lọt vào tộc vẫn phải
// được xử lý đúng thay vì bị bỏ quên.
func (c *Coordinator) stepKinPromote(kin *kinRuntime, kinID gsscript.KinID,
	roster *gskin.BaseInfo, now time.Time) (Plan, bool) {

	if !c.config.PromotionEnabled {
		return Plan{}, true
	}
	if !kin.lastPromote.IsZero() && now.Sub(kin.lastPromote) < c.config.PromoteInterval {
		return Plan{State: kinPromote.String(), Reason: "promote_interval"}, false
	}
	for _, member := range roster.Members {
		switch member.Figure {
		case gskin.FigureRetire:
			return c.blockKin(kin, now, "member_retired:"+member.Name), false
		case gskin.FigureSigned:
		default:
			continue
		}
		if last, asked := kin.asked[member.MemberID]; asked && now.Sub(last) < c.config.SyncTimeout {
			continue
		}
		packet, err := gsscript.BuildKinMember2Regular(kinID, member.MemberID)
		if err != nil {
			return c.blockKin(kin, now, "build_promote_failed:"+err.Error()), false
		}
		c.setKinState(kin, kinPromote, now, "promote_member")
		c.log("ORG_MEMBER_OFFICIALIZE", "kin", kin.spec.Name, "kin_id", uint32(kinID),
			"member_id", uint32(member.MemberID), "member", member.Name, "from_figure", 4)
		// The GC mutation is asynchronous. Its callback invalidates this roster,
		// then BASEINFO -1 is requested on a later tick.
		return Plan{
			Packets: [][]byte{packet}, State: kinPromote.String(),
			KinMutation: KinMutation{Kind: KinMutationPromote, MemberID: member.MemberID},
		}, false
	}
	return Plan{}, true
}

// stepKinAssistant bổ nhiệm tộc phó theo cấu hình.
func (c *Coordinator) stepKinAssistant(kin *kinRuntime, roster *gskin.BaseInfo, now time.Time) (Plan, bool) {
	if !c.config.OfficeEnabled || kin.spec.AssistantName == "" {
		return Plan{}, true
	}
	desired, inKin := roster.FindName(kin.spec.AssistantName)
	if !inKin {
		// Chưa vào tộc thì chưa bổ nhiệm được. Không phải lỗi: người đó sẽ được
		// mời khi online.
		return Plan{State: kinAssistant.String(), Reason: "assistant_not_in_kin"}, false
	}
	if desired.Figure == gskin.FigureAssistant {
		kin.assistantAsked = time.Time{}
		kin.assistantMemberID = 0
		return Plan{}, true
	}
	if desired.Figure != gskin.FigureRegular {
		// Đang là ký danh: bước chuyển chính thức phải xong trước. Server đòi
		// đúng figure 3 mới bổ nhiệm được.
		return Plan{State: kinAssistant.String(), Reason: "assistant_not_regular"}, false
	}
	if current, exists := roster.Assistant(); exists && current.MemberID != desired.MemberID {
		if !c.config.ReplaceOffice {
			return c.blockKin(kin, now, "office_drift_assistant:"+current.Name), false
		}
	}
	if !kin.lastAssistant.IsZero() && now.Sub(kin.lastAssistant) < c.config.AssistantCooldown {
		return Plan{State: kinAssistant.String(), Reason: "assistant_cooldown"}, false
	}
	if kin.assistantMemberID == desired.MemberID && !kin.assistantAsked.IsZero() &&
		now.Sub(kin.assistantAsked) < c.config.SyncTimeout {
		return Plan{State: kinAssistant.String(), Reason: "assistant_wait_callback"}, false
	}
	packet, err := gsscript.BuildKinSetAssistant(desired.MemberID)
	if err != nil {
		return c.blockKin(kin, now, "build_assistant_failed:"+err.Error()), false
	}
	c.setKinState(kin, kinAssistant, now, "set_assistant")
	c.log("ORG_KIN_ASSISTANT_SET", "kin", kin.spec.Name,
		"member_id", uint32(desired.MemberID), "member", desired.Name)
	return Plan{
		Packets: [][]byte{packet}, State: kinAssistant.String(),
		KinMutation: KinMutation{Kind: KinMutationSetAssistant, MemberID: desired.MemberID},
	}, false
}

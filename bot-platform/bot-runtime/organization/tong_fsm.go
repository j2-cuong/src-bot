package organization

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// tongState là bước hiện tại của việc lập một bang.
type tongState int

const (
	tongWaitKins   tongState = iota // chờ đủ tộc đã tồn tại và tộc trưởng online
	tongBuildParty                  // dựng PT ba tộc trưởng
	tongTravel
	tongEnsureCash
	tongCreate
	tongWaitSync
	tongCreateReconcile
	tongInviteKins
	tongOffices
	tongDone
	tongBlocked
)

func (state tongState) String() string {
	switch state {
	case tongWaitKins:
		return "wait_kins"
	case tongBuildParty:
		return "build_party"
	case tongTravel:
		return "travel"
	case tongEnsureCash:
		return "ensure_cash"
	case tongCreate:
		return "create"
	case tongWaitSync:
		return "wait_sync"
	case tongCreateReconcile:
		return "create_reconcile"
	case tongInviteKins:
		return "invite_kins"
	case tongOffices:
		return "offices"
	case tongDone:
		return "done"
	case tongBlocked:
		return "blocked"
	}
	return "unknown"
}

// KHÔNG áp trần "một lời mời mỗi lượt đăng nhập" cho bên BANG.
//
// Bên TỘC thì áp được (xem kinInviteAttemptsPerSession) vì lời mời tộc gửi cho
// người CÙNG PT — cùng map, nên cùng GameServer — và nó chạy thật: đo được 91
// gửi / 84 nhận.
//
// Bên bang thì ngược hẳn. Tong:InviteAdd_GS1 (tonglogic_gs.lua:528) tra người
// nhận bằng KPlayer.GetPlayerObjById, mà hàm đó CHỈ thấy người cùng một
// GameServer và thất bại TRONG IM LẶNG — không log, không nhắn người gửi. Hạm
// đội rải 9 GS nên khoảng 8/9 lời mời rơi mất bất kể nội dung đúng hay sai.
// Phase16 (19/08/2026): 39 gửi / 2 nhận / **0 từ chối** — zero từ chối là bằng
// chứng gói chưa từng tới, không phải tới rồi bị loại.
//
// Nghĩa là chính VIỆC LẶP LẠI đang gánh cho lỗi vận chuyển: mỗi lần thử là một
// lần bốc thăm xem tộc trưởng có tình cờ ở cùng GS không. Chốt nó lại còn một
// lần là cắt mất cơ chế duy nhất khiến tộc vào được bang — hỏng đúng thứ nặng
// nhất, để đổi lấy một khoản tiết kiệm nhỏ.
//
// SỬA ĐÚNG CHỖ trước rồi mới chốt: đổi sang Tong:JoinReply_GS1(nKinId,
// nMemberId, nAccept) (cùng tệp, dòng 478). Nhánh nAccept == 1 chỉ đọc
// KKin.GetKin(nKinId) — dữ liệu tộc do GameCenter đồng bộ cho MỌI GS — nên tộc
// trưởng đích không cần online, không cần cùng máy chủ, không cần bấm chấp nhận.
// Khi lời mời tới được 100% thì mới áp trần một lần được.

// tongRuntime là trạng thái chạy của một bang.
type tongRuntime struct {
	spec  *TongSpec
	state tongState
	since time.Time

	// party là ba tộc trưởng đã đóng băng, bang chủ đứng đầu.
	party            []string
	partyGenerations map[string]uint64
	// invited nhớ lần gần nhất đã mời một tộc vào bang, khoá là tên TỘC.
	invited map[string]time.Time
	// friendDone is progress for the leader/member star of the frozen party.
	friendDone map[string]bool

	// teardownSince / teardownRequeuedAt giới hạn thời gian chờ giải tán đội hình
	// nghi thức cũ. Xem stepRitualTeardown.
	teardownSince      time.Time
	teardownRequeuedAt time.Time

	lastRefresh time.Time
	lastAppoint time.Time
	// kinsWaitSince / kinsStallLogged mở đường mời tộc khi ALL_KIN_INFO chưa về.
	// Xem stepTongPostCreate và kinRuntime.rosterWaitSince.
	kinsWaitSince          time.Time
	kinsStallLogged        bool
	lastCreate             time.Time
	createGeneration       uint64
	createBaselineRevision uint64
	createRefreshRevision  uint64
	createConfirmed        bool
	tongFull               bool
	// masterDispersed nhớ đã yêu cầu đưa bang chủ rời Dương Châu sau nghi thức
	// lập bang chưa. Chỉ làm đúng một lần cho mỗi bang: nếu bắn lại mỗi nhịp thì
	// FSM tộc sẽ bị kéo về kinReturnBuildParty ngay sau khi nó vừa xong.
	masterDispersed bool
	blockedReason   string
}

// tongForKey trả về bang mà nhân vật này làm bang chủ.
func (c *Coordinator) tongForKey(role string) *tongRuntime {
	info, ok := c.catalog.Role(role)
	if !ok || info.TongName == "" {
		return nil
	}
	tong := c.tongs[strings.ToLower(info.TongName)]
	if tong == nil || !c.isTongKey(tong, role) {
		return nil
	}
	return tong
}

// resetCompletedTongForRole makes a completed FSM validate the new session's
// KINSTATE instead of treating completion from an older session as permanent.
func (c *Coordinator) resetCompletedTongForRole(role, reason string) {
	tong := c.tongForKey(role)
	if tong == nil || tong.state != tongDone {
		return
	}
	clearTongParty(tong)
	clear(tong.friendDone)
	clear(tong.invited)
	tong.lastRefresh = time.Time{}
	tong.lastAppoint = time.Time{}
	tong.kinsWaitSince = time.Time{}
	tong.kinsStallLogged = false
	tong.lastCreate = time.Time{}
	tong.createGeneration = 0
	tong.createBaselineRevision = 0
	tong.createRefreshRevision = 0
	tong.createConfirmed = false
	tong.tongFull = false
	tong.masterDispersed = false
	tong.blockedReason = ""
	c.setTongState(tong, tongWaitKins, time.Time{}, reason)
}

// isTongKey cho biết nhân vật có phải bang chủ cấu hình của bang này không.
func (c *Coordinator) isTongKey(tong *tongRuntime, role string) bool {
	masterKin, ok := c.catalog.Kin(tong.spec.MasterKin)
	return ok && strings.EqualFold(masterKin.LeaderName, role)
}

// activeTongIntentFor trả về bang đang giữ nhân vật này trong PT nghi thức.
func (c *Coordinator) activeTongIntentFor(role string) *tongRuntime {
	for _, tong := range c.tongs {
		if len(tong.party) == 0 || tong.state == tongDone {
			continue
		}
		if containsFold(tong.party, role) {
			state := c.roleSnapshot(role)
			if state == nil || tong.partyGenerations == nil ||
				tong.partyGenerations[friendshipKey(role)] != state.snapshot.Generation {
				continue
			}
			return tong
		}
	}
	return nil
}

func (c *Coordinator) resetTongPartyGeneration(tong *tongRuntime, now time.Time) Plan {
	if tong == nil || len(tong.party) == 0 ||
		c.ritualPartyGenerationValid(tong.party, tong.partyGenerations) {
		return Plan{}
	}
	if tong.state >= tongWaitSync && tong.state <= tongCreateReconcile {
		return Plan{Hold: true, State: tong.state.String(), Reason: "wait_create_after_party_generation_change"}
	}
	c.log("ORG_RITUAL_GENERATION_CHANGED", "kind", "tong", "tong", tong.spec.Name,
		"members", strings.Join(tong.party, ","), "state", tong.state.String())
	c.queueRitualTeamTeardown(tong.party, "tong", tong.spec.Name)
	c.setTongState(tong, tongWaitKins, now, "party_generation_changed")
	return Plan{Hold: true, State: tong.state.String(), Reason: "wait_party_teardown"}
}

func (c *Coordinator) freezeTongParty(tong *tongRuntime, party []string) {
	if tong == nil {
		return
	}
	tong.party = append(tong.party[:0], party...)
	tong.partyGenerations = c.freezePartyGenerations(tong.party)
}

func clearTongParty(tong *tongRuntime) {
	if tong == nil {
		return
	}
	tong.party = nil
	tong.partyGenerations = nil
}

func (c *Coordinator) setTongState(tong *tongRuntime, next tongState, now time.Time, reason string) {
	if tong.state == next {
		return
	}
	c.log("ORG_STATE_CHANGE", "scope", "tong", "tong", tong.spec.Name,
		"from", tong.state.String(), "to", next.String(), "reason", reason)
	tong.state = next
	tong.since = now
	if next == tongWaitKins {
		tong.teardownSince = time.Time{}
		tong.teardownRequeuedAt = time.Time{}
	}
}

func (c *Coordinator) blockTong(tong *tongRuntime, now time.Time, reason string) Plan {
	if tong.blockedReason != reason {
		tong.blockedReason = reason
		c.log("ORG_BLOCKED", "scope", "tong", "tong", tong.spec.Name, "reason", reason)
	}
	c.setTongState(tong, tongBlocked, now, reason)
	return Plan{State: tongBlocked.String(), Reason: reason}
}

// stepTong chạy một nhịp của FSM bang. master là trạng thái của bang chủ.
func (c *Coordinator) stepTong(tong *tongRuntime, master *roleState, now time.Time) Plan {
	snapshot := master.snapshot
	if snapshot.Kin.TongID == 0 && c.confirmTongFromFreshBase(tong, master) {
		snapshot = master.snapshot
	}

	// Bang chủ phải có tộc trước đã: server đòi người gọi CreateTong là tộc
	// trưởng của một tộc đang tồn tại.
	if snapshot.Kin.KinID == 0 {
		return Plan{State: tong.state.String(), Reason: "master_has_no_kin"}
	}
	if snapshot.Kin.Figure != 1 {
		return Plan{State: tong.state.String(), Reason: "master_not_kin_captain"}
	}
	// Chờ nghi thức lập tộc xong, KHÔNG chờ tộc tuyển đủ người. Xem
	// kinFoundationReady: kinDone là trạng thái quan sát mở vô hạn, dùng nó làm
	// cổng ở đây thì bang không bao giờ được lập.
	if ownKin := c.kinForLeader(master.info.RoleName); ownKin != nil &&
		!c.kinFoundationReady(ownKin, master.info.RoleName) {
		return Plan{State: tong.state.String(), Reason: "wait_master_kin_relocation"}
	}

	if snapshot.Kin.TongID != 0 {
		if tong.state < tongInviteKins || tong.state == tongBlocked {
			tong.blockedReason = ""
			c.setTongState(tong, tongInviteKins, now, "tong_already_exists")
		}
		if len(tong.party) != 0 && !c.ritualPartyReleased(tong.party) {
			return Plan{Hold: true, State: tong.state.String(), Reason: "release_founding_party"}
		}
		clearTongParty(tong)
		if plan, dispersing := c.dispersePostTongMaster(tong, master, now); dispersing {
			return plan
		}
		return c.stepTongPostCreate(tong, master, now)
	}
	if tong.state == tongBlocked || tong.state == tongDone {
		if tong.state == tongBlocked && len(tong.party) != 0 && c.ritualPartyReleased(tong.party) {
			clearTongParty(tong)
		}
		return Plan{State: tong.state.String(), Reason: tong.blockedReason}
	}
	switch tong.state {
	case tongWaitKins:
		if len(tong.party) != 0 {
			switch c.stepRitualTeardown(tong.party, "tong", tong.spec.Name,
				&tong.teardownSince, &tong.teardownRequeuedAt, now) {
			case teardownHold:
				return Plan{Hold: true, State: tong.state.String(), Reason: "wait_party_teardown"}
			case teardownAbandoned, teardownReleased:
				clearTongParty(tong)
				clear(tong.friendDone)
				tong.since = now
			}
		}
		party, ok := c.selectTongParty(tong, master)
		if !ok {
			return Plan{State: tong.state.String(), Reason: "wait_kin_leaders"}
		}
		c.freezeTongParty(tong, party)
		clear(tong.friendDone)
		c.log("ORG_PARTY_SELECTED", "kind", "tong", "tong", tong.spec.Name,
			"key", party[0], "members", strings.Join(party[1:], ","), "size", len(party))
		c.setTongState(tong, tongBuildParty, now, "party_selected")
		return Plan{Hold: true, State: tong.state.String(), Reason: "release_persistent_teams"}

	case tongBuildParty:
		if plan := c.resetTongPartyGeneration(tong, now); !plan.Empty() {
			return plan
		}
		if now.Sub(tong.since) > c.config.PartyAssembleTimeout {
			c.queueRitualTeamTeardown(tong.party, "tong", tong.spec.Name)
			c.setTongState(tong, tongWaitKins, now, "assemble_timeout_teardown")
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_party_teardown"}
		}
		return c.stepBuildParty(tong.party, snapshot, now, tong.since,
			c.config.PartyAssembleTimeout,
			func(reason string) RitualMutation {
				return RitualMutation{Kind: RitualMutationResetTongParty, Name: tong.spec.Name, Reason: reason}
			},
			func() { c.setTongState(tong, tongTravel, now, "party_ready") },
			tong.state.String())

	case tongTravel:
		if plan := c.resetTongPartyGeneration(tong, now); !plan.Empty() {
			return plan
		}
		if now.Sub(tong.since) > c.config.TravelTimeout {
			c.queueRitualTeamTeardown(tong.party, "tong", tong.spec.Name)
			c.setTongState(tong, tongWaitKins, now, "travel_timeout_teardown")
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_party_teardown"}
		}
		if c.partyAtEnvoy(tong.party) {
			c.setTongState(tong, tongEnsureCash, now, "party_at_envoy")
			return Plan{Hold: true, State: tong.state.String()}
		}
		return Plan{Travel: true, TravelMapID: c.config.YangzhouMapID,
			State: tong.state.String(), Reason: "rally_yangzhou"}

	case tongEnsureCash:
		if plan := c.resetTongPartyGeneration(tong, now); !plan.Empty() {
			return plan
		}
		if !snapshot.HasCash {
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_cash_sync"}
		}
		if uint64(snapshot.Cash) >= c.config.CashCreateTong {
			c.setTongState(tong, tongCreate, now, "cash_ready")
			return Plan{Hold: true, State: tong.state.String()}
		}
		if now.Sub(tong.since) > c.config.CashTimeout {
			tong.since = now
		}
		return Plan{Hold: true, CashTarget: c.config.CashCreateTong, State: tong.state.String()}

	case tongCreate:
		if plan := c.resetTongPartyGeneration(tong, now); !plan.Empty() {
			return plan
		}
		if drifted, near := c.partyNearEnvoy(tong.party); !near {
			c.logEnvoyDrift("tong", tong.spec.Name, drifted)
			c.setTongState(tong, tongTravel, now, "party_left_envoy")
			return Plan{}
		}
		// Dùng foundingPartyMatches chứ không teamMatches: với TongPartySize = 1
		// thì đội hình hợp lệ là "không ở trong PT nào", mà teamMatches so độ dài
		// danh sách nên luôn trả false và bang bị xé đội hình ngay trước khi gửi.
		// kinCreate đã dùng đúng hàm này từ đầu.
		if !foundingPartyMatches(snapshot, tong.party) {
			c.queueRitualTeamTeardown(tong.party, "tong", tong.spec.Name)
			c.setTongState(tong, tongWaitKins, now, "party_drifted_teardown")
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_party_teardown"}
		}
		packet, err := gsscript.BuildTongCreate(tong.spec.Name, snapshot.Camp)
		if err != nil {
			return c.blockTong(tong, now, "build_create_failed:"+err.Error())
		}
		return Plan{Packets: [][]byte{packet}, Hold: true, State: tong.state.String(),
			TongMutation: TongMutation{Kind: TongMutationCreate, TongName: tong.spec.Name,
				Revision: snapshot.TongBaseRevision}}

	case tongWaitSync:
		if !tong.createConfirmed && now.Sub(tong.since) <= c.config.CreateTimeout {
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_tong_sync"}
		}
		if !tong.createConfirmed {
			c.log("ORG_TONG_CREATE_TIMEOUT", "tong", tong.spec.Name,
				"waited_seconds", int(now.Sub(tong.since).Seconds()))
		}
		return Plan{Packets: [][]byte{gstong.BuildRefresh(-1)}, Hold: true,
			State: tong.state.String(), Reason: "reconcile_create",
			TongMutation: TongMutation{Kind: TongMutationReconcileCreate,
				TongName: tong.spec.Name, Revision: snapshot.TongBaseRevision}}

	case tongCreateReconcile:
		if now.Sub(tong.since) <= c.config.SyncTimeout {
			return Plan{Hold: true, State: tong.state.String(), Reason: "wait_create_baseinfo"}
		}
		return c.blockTong(tong, now, "create_result_unconfirmed")
	}
	return Plan{State: tong.state.String()}
}

// selectTongParty chọn bang chủ cộng đúng số tộc trưởng còn thiếu.
//
// Ứng viên là tộc trưởng của các tộc KHÁC cùng bang, tộc đã tồn tại và chưa có
// bang. Thứ tự lấy theo thứ tự tất định trong catalog (bang chủ, phó bang chủ,
// rồi trưởng lão theo tên) nên hai lần chạy cho cùng một đội hình.
func (c *Coordinator) confirmTongFromFreshBase(tong *tongRuntime, master *roleState) bool {
	if tong == nil || master == nil || (tong.state != tongWaitSync && tong.state != tongCreateReconcile) {
		return false
	}
	threshold := tong.createBaselineRevision
	if tong.state == tongCreateReconcile {
		threshold = tong.createRefreshRevision
	}
	snapshot := &master.snapshot
	base := snapshot.TongBase
	if base == nil || snapshot.TongBaseRevision <= threshold || base.TongID == 0 ||
		!strings.EqualFold(base.Name, tong.spec.Name) || base.MasterKinID != snapshot.Kin.KinID {
		return false
	}
	snapshot.Kin.TongID = base.TongID
	tong.createConfirmed = false
	tong.createRefreshRevision = 0
	c.log("ORG_TONG_CREATE_CONFIRMED_BY_BASE", "tong", tong.spec.Name,
		"tong_id", uint32(base.TongID), "revision", snapshot.TongBaseRevision)
	return true
}

func (c *Coordinator) selectTongParty(tong *tongRuntime, master *roleState) ([]string, bool) {
	if !master.snapshot.Camp.Valid() {
		return nil, false
	}
	party := []string{master.info.RoleName}
	need := c.config.TongPartySize - 1
	// A one-person founding ritual never addresses another player, so it does
	// not need PlayerID. That field is briefly zero after a GameServer exchange
	// even while KinID/Figure/Camp remain authoritative; requiring it here kept
	// the whole guild in wait_kins forever. Multi-person rituals still need the
	// master's PlayerID for native team assembly.
	if need > 0 && master.snapshot.PlayerID == 0 {
		return nil, false
	}

	for _, kinName := range tong.spec.KinNames {
		if len(party) > need {
			break
		}
		if strings.EqualFold(kinName, tong.spec.MasterKin) {
			continue
		}
		kinSpec, ok := c.catalog.Kin(kinName)
		if !ok {
			continue
		}
		state := c.roleSnapshot(kinSpec.LeaderName)
		if state == nil || !state.online || state.snapshot.PlayerID == 0 {
			continue
		}
		// Tộc trưởng phải đã có tộc, đang là tộc trưởng thật, và tộc chưa có bang.
		if state.snapshot.Kin.KinID == 0 || state.snapshot.Kin.Figure != 1 ||
			state.snapshot.Kin.TongID != 0 {
			continue
		}
		if c.activeKinIntentFor(kinSpec.LeaderName) != nil ||
			c.activeTongIntentFor(kinSpec.LeaderName) != nil {
			continue
		}
		party = append(party, kinSpec.LeaderName)
	}
	if len(party) != c.config.TongPartySize {
		return nil, false
	}
	return party, true
}

// dispersePostTongMaster đưa bang chủ rời Dương Châu sau khi bang đã lập.
//
// Nghi thức lập bang kéo bang chủ tới NPC Đặc sứ, nhưng phần hậu kỳ — mời tộc,
// bổ nhiệm chức vụ — chỉ cần PlayerID và KinID, KHÔNG cần đứng ở đâu cả. Để bang
// chủ nằm lại Dương Châu là để nó đứng ngoài thôn của mình tới hết phiên, và
// đúng 5/5 bang chủ của phase14 đã kết thúc như vậy.
//
// Cách làm: mượn lại đúng bộ máy di dời của FSM TỘC (kinReturnBuildParty ->
// kinReturnTravel -> kinReturnRelease) thay vì dựng một đường đi mới. Hạ
// relocationDone là đủ, vì stepKin tự dựng lại PT vận chuyển và tự chọn map
// phân tán. Trong lúc đó kinFoundationReady trả về false nên tongTaskPending
// cũng nhường lượt — hai bên vẫn dùng chung một cổng.
func (c *Coordinator) dispersePostTongMaster(tong *tongRuntime, master *roleState,
	now time.Time) (Plan, bool) {

	if tong == nil || master == nil || tong.masterDispersed {
		return Plan{}, false
	}
	if !master.snapshot.HasPosition {
		return Plan{}, false
	}
	if master.snapshot.MapTemplateID != c.config.YangzhouMapID {
		tong.masterDispersed = true
		return Plan{}, false
	}
	kin := c.kinForLeader(master.info.RoleName)
	if kin == nil || !kin.relocationDone || len(kin.party) != 0 {
		return Plan{}, false
	}
	tong.masterDispersed = true
	kin.relocationDone = false
	kin.postTongDispersal = true
	kin.relocationAttempts = 0
	kin.relocationRetryAt = time.Time{}
	kin.returnMapID = c.dispersalMapForRole(kin.spec.LeaderName, 0)
	c.freezeKinParty(kin, []string{kin.spec.LeaderName})
	c.setKinState(kin, kinReturnBuildParty, now, "tong_created_disperse_master")
	c.log("ORG_TONG_MASTER_DISPERSE", "tong", tong.spec.Name,
		"master", master.info.RoleName, "kin", kin.spec.Name,
		"return_map_id", kin.returnMapID)
	return Plan{Hold: true, State: tong.state.String(), Reason: "disperse_master_after_tong_create"}, true
}

// stepTongPostCreate mời tộc còn thiếu rồi đối chiếu chức vụ.
func (c *Coordinator) stepTongPostCreate(tong *tongRuntime, master *roleState, now time.Time) Plan {
	snapshot := master.snapshot
	kins := snapshot.TongKins

	if kins == nil {
		// Cùng lý do với bên tộc: ALL_KIN_INFO chưa về KHÔNG được biến thành
		// "bang ngừng mời tộc vĩnh viễn". Mời một tộc chỉ cần PlayerID của tộc
		// trưởng đó, và "tộc ấy đã vào bang chưa" thì KINSTATE của chính tộc
		// trưởng (Kin.TongID) trả lời. Bổ nhiệm chức vụ vẫn phải chờ ALL_KIN_INFO
		// vì nó cần KinID và MemberID thật.
		if tong.kinsWaitSince.IsZero() {
			tong.kinsWaitSince = now
		}
		// KẾT NẠP TỘC chạy NGAY, không chờ hết RosterStallTimeout — cùng lý do và
		// cùng khuôn với stepKinPostCreate.
		//
		// Hạn 45 giây cũ chỉ chạy hết khi ALL_KIN_INFO vắng mặt LIÊN TỤC suốt 45
		// giây. Nhưng chính bang làm nó nhấp nháy: mỗi lần refreshTong xin lại và
		// gói về thì kinsWaitSince bị xoá, rồi lần kết nạp sau lại đặt nil. Đo
		// trên phase16: ORG_TONG_KINS_STALLED = 0 lần trên toàn bộ phiên, tức
		// đường dự phòng này CHƯA TỪNG mở.
		//
		// Kết nạp vốn không cần danh sách tộc của bang: Tong:JoinReply chỉ cần
		// KinID và MemberID của tộc trưởng đích, cả hai nằm trong KINSTATE của
		// chính người đó. Trần MAX_KIN_NUM vẫn được đếm lại trong
		// stepTongInviteWithoutKins theo KINSTATE, và server kiểm lần nữa.
		if plan, done := c.stepTongInviteWithoutKins(tong, master, now); !done {
			return plan
		}
		if now.Sub(tong.kinsWaitSince) >= c.config.RosterStallTimeout && !tong.kinsStallLogged {
			tong.kinsStallLogged = true
			c.log("ORG_TONG_KINS_STALLED", "tong", tong.spec.Name,
				"master", master.info.RoleName,
				"tong_id", uint32(snapshot.Kin.TongID),
				"waited_seconds", int(now.Sub(tong.kinsWaitSince).Seconds()),
				"action", "invite_without_all_kin_info")
		}
		return c.refreshTong(tong, now, "wait_all_kins_after_invite")
	}
	tong.kinsWaitSince = time.Time{}
	tong.kinsStallLogged = false
	if snapshot.TongBase != nil && !strings.EqualFold(snapshot.TongBase.Name, tong.spec.Name) {
		return c.blockTong(tong, now, "tong_name_drift:"+snapshot.TongBase.Name)
	}

	if plan, done := c.stepTongInvite(tong, kins, now); !done {
		return plan
	}
	if plan, done := c.stepTongOffices(tong, kins, now); !done {
		return plan
	}

	// Cùng lý do với bên tộc: tộc chưa vào bang phần lớn chỉ là tộc trưởng đang
	// offline. Chốt DONE ở đây là bang chủ ngừng quan sát vĩnh viễn.
	var missing []string
	for _, kinName := range tong.spec.KinNames {
		if _, joined := kins.FindName(kinName); !joined {
			missing = append(missing, kinName)
		}
	}
	if len(missing) > 0 && kins.Count() < c.config.TongKinCap {
		return c.refreshTong(tong, now, "waiting_kins:"+strings.Join(missing, ","))
	}
	c.setTongState(tong, tongDone, now, "postconditions_met")
	c.log("ORG_TONG_DONE", "tong", tong.spec.Name, "kins", kins.Count())
	return Plan{State: tongDone.String()}
}

func (c *Coordinator) refreshTong(tong *tongRuntime, now time.Time, reason string) Plan {
	if !tong.lastRefresh.IsZero() && now.Sub(tong.lastRefresh) < c.config.RefreshInterval {
		return Plan{State: tong.state.String(), Reason: reason}
	}
	return Plan{
		Packets:      [][]byte{gstong.BuildRequestAllKins()},
		State:        tong.state.String(),
		Reason:       reason,
		TongMutation: TongMutation{Kind: TongMutationRefresh, TongName: tong.spec.Name},
	}
}

// stepTongInvite mời các tộc cấu hình chưa vào bang.
func (c *Coordinator) stepTongInvite(tong *tongRuntime, kins *gstong.AllKinInfo, now time.Time) (Plan, bool) {
	if kins.Count() >= c.config.TongKinCap {
		if !tong.tongFull {
			tong.tongFull = true
			c.log("ORG_TONG_FULL", "tong", tong.spec.Name, "kins", kins.Count())
		}
		return Plan{}, true
	}
	tong.tongFull = false

	for _, kinName := range tong.spec.KinNames {
		if _, joined := kins.FindName(kinName); joined {
			continue
		}
		kinSpec, ok := c.catalog.Kin(kinName)
		if !ok {
			continue
		}
		state := c.roleSnapshot(kinSpec.LeaderName)
		if !tongAdmitCandidate(state) {
			continue
		}
		if last, invited := tong.invited[strings.ToLower(kinName)]; invited &&
			now.Sub(last) < c.config.InviteTTL {
			continue
		}
		packet, err := gsscript.BuildTongAdmitKin(state.snapshot.Kin.KinID, state.snapshot.Kin.MemberID)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "tong", "tong", tong.spec.Name,
				"target_kin", kinName, "error", err.Error())
			continue
		}
		c.setTongState(tong, tongInviteKins, now, "invite_kin")
		c.log("ORG_INVITE_SENT", "type", "tong", "tong", tong.spec.Name,
			"target_kin", kinName, "target", kinSpec.LeaderName,
			"target_kin_id", uint32(state.snapshot.Kin.KinID),
			"target_member_id", uint32(state.snapshot.Kin.MemberID),
			"method", "join_reply")
		return Plan{
			Packets: [][]byte{packet},
			State:   tongInviteKins.String(),
			TongMutation: TongMutation{Kind: TongMutationInvite,
				TongName: tong.spec.Name, TargetKin: kinName},
		}, false
	}
	return Plan{}, true
}

// tongAdmitCandidate cho biết một tộc trưởng có thể được ĐƯA THẲNG vào bang
// bằng Tong:JoinReply không.
//
// Ba điều kiện, và KHÔNG có điều kiện nào về vị trí hay máy chủ: server chỉ đọc
// KKin.GetKin(nKinId) — dữ liệu tộc dùng chung cho mọi GameServer. Xem
// gsscript.BuildTongAdmitKin.
//
// Vẫn đòi online: KinID và MemberID lấy từ KINSTATE của chính tộc trưởng đó, và
// một ảnh chụp của phiên đã đóng có thể nói sai về TongID. Đòi online là cách
// rẻ nhất để chắc rằng ba con số này vừa được server xác nhận.
func tongAdmitCandidate(state *roleState) bool {
	return state != nil && state.online &&
		state.snapshot.Kin.KinID != 0 && state.snapshot.Kin.MemberID != 0 &&
		state.snapshot.Kin.Figure == 1 && state.snapshot.Kin.TongID == 0
}

// stepTongInviteWithoutKins mời tộc khi ALL_KIN_INFO chưa về.
//
// Cùng khuôn với stepKinInviteWithoutRoster: mọi van tiết chế giữ nguyên, chỉ
// đổi NGUỒN SỰ THẬT của "tộc này đã vào bang chưa" từ danh sách tộc của bang
// sang KINSTATE của chính tộc trưởng đó.
func (c *Coordinator) stepTongInviteWithoutKins(tong *tongRuntime, master *roleState,
	now time.Time) (Plan, bool) {

	tongID := master.snapshot.Kin.TongID
	if tongID == 0 {
		return Plan{}, true
	}
	joined := 0
	for _, kinName := range tong.spec.KinNames {
		kinSpec, ok := c.catalog.Kin(kinName)
		if !ok {
			continue
		}
		if state := c.roleSnapshot(kinSpec.LeaderName); state != nil &&
			state.snapshot.Kin.TongID == tongID {
			joined++
		}
	}
	if joined >= c.config.TongKinCap {
		if !tong.tongFull {
			tong.tongFull = true
			c.log("ORG_TONG_FULL", "tong", tong.spec.Name, "kins", joined, "source", "no_all_kin_info")
		}
		return Plan{}, true
	}

	for _, kinName := range tong.spec.KinNames {
		kinSpec, ok := c.catalog.Kin(kinName)
		if !ok {
			continue
		}
		state := c.roleSnapshot(kinSpec.LeaderName)
		if !tongAdmitCandidate(state) {
			continue
		}
		if last, invited := tong.invited[strings.ToLower(kinName)]; invited &&
			now.Sub(last) < c.config.InviteTTL {
			continue
		}
		packet, err := gsscript.BuildTongAdmitKin(state.snapshot.Kin.KinID, state.snapshot.Kin.MemberID)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "tong", "tong", tong.spec.Name,
				"target_kin", kinName, "error", err.Error(), "source", "no_all_kin_info")
			continue
		}
		c.setTongState(tong, tongInviteKins, now, "invite_kin")
		c.log("ORG_INVITE_SENT", "type", "tong", "tong", tong.spec.Name,
			"target_kin", kinName, "target", kinSpec.LeaderName,
			"target_kin_id", uint32(state.snapshot.Kin.KinID),
			"target_member_id", uint32(state.snapshot.Kin.MemberID),
			"method", "join_reply",
			"joined", joined, "source", "no_all_kin_info")
		return Plan{
			Packets: [][]byte{packet},
			State:   tongInviteKins.String(),
			TongMutation: TongMutation{Kind: TongMutationInvite,
				TongName: tong.spec.Name, TargetKin: kinName},
		}, false
	}
	return Plan{}, true
}

// stepTongOffices đối chiếu chức vụ bang với cấu hình.
//
// Chỉ có ĐÚNG MỘT lệnh được gửi ở đây: bổ nhiệm phó bang chủ. Bang chủ nhận
// figure 1 khi lập bang, còn trưởng lão nhận figure 0 khi vào bang, nên hai
// chức vụ đó chỉ cần XÁC MINH — và server cũng không có lệnh hạ an toàn về
// slot chung 0 nếu chúng lệch.
func (c *Coordinator) stepTongOffices(tong *tongRuntime, kins *gstong.AllKinInfo, now time.Time) (Plan, bool) {
	master, joined := kins.FindName(tong.spec.MasterKin)
	if !joined {
		return c.blockTong(tong, now, "master_kin_missing"), false
	}
	if master.TongFigure != gstong.FigureMaster {
		return c.blockTong(tong, now, "master_figure_drift:"+master.TongFigure.Name()), false
	}

	for _, elderKin := range tong.spec.ElderKins {
		entry, joined := kins.FindName(elderKin)
		if !joined {
			return Plan{State: tongOffices.String(), Reason: "elder_not_joined:" + elderKin}, false
		}
		if entry.TongFigure != gstong.FigureElder {
			return c.blockTong(tong, now, "elder_figure_drift:"+elderKin+":"+entry.TongFigure.Name()), false
		}
	}

	if tong.spec.ViceKin == "" {
		return Plan{}, true
	}
	vice, joined := kins.FindName(tong.spec.ViceKin)
	if !joined {
		return Plan{State: tongOffices.String(), Reason: "vice_not_joined"}, false
	}
	if vice.TongFigure == gstong.FigureViceMaster {
		return Plan{}, true
	}
	if vice.TongFigure != gstong.FigureElder {
		return c.blockTong(tong, now, "vice_figure_drift:"+vice.TongFigure.Name()), false
	}
	// Nếu một tộc khác đang giữ slot phó bang chủ thì server sẽ tự hạ nó xuống.
	// Mặc định không làm: đó là cướp chức của một tộc ngoài cấu hình.
	for _, entry := range kins.Kins {
		if entry.Deleted || entry.KinID == vice.KinID {
			continue
		}
		if entry.TongFigure == gstong.FigureViceMaster && !c.config.ReplaceOffice {
			return c.blockTong(tong, now, "office_drift_vice:"+entry.Name), false
		}
	}
	captain, hasCaptain := vice.Captain()
	if !hasCaptain {
		// Không có bản ghi tộc trưởng trong đồng bộ: xin lại thay vì đoán id.
		return c.refreshTong(tong, now, "vice_captain_unknown"), false
	}
	if !tong.lastAppoint.IsZero() && now.Sub(tong.lastAppoint) < c.config.SyncTimeout {
		return c.refreshTong(tong, now, "appoint_pending"), false
	}
	packet, err := gsscript.BuildTongSetViceMaster(vice.KinID, captain.MemberID)
	if err != nil {
		return c.blockTong(tong, now, "build_appoint_failed:"+err.Error()), false
	}
	c.setTongState(tong, tongOffices, now, "appoint_vice")
	c.log("ORG_TONG_OFFICE_RECONCILE", "tong", tong.spec.Name,
		"kin", vice.Name, "kin_id", uint32(vice.KinID),
		"captain_member_id", uint32(captain.MemberID),
		"desired_figure", int(gstong.FigureViceMaster),
		"actual_figure", int(vice.TongFigure))
	return Plan{
		Packets:      [][]byte{packet},
		State:        tongOffices.String(),
		TongMutation: TongMutation{Kind: TongMutationSetVice, TongName: tong.spec.Name},
	}, false
}

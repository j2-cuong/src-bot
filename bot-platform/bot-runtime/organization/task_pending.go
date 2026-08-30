package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// RoleTaskPending reports whether actionable login-time organization work still
// has priority over lower-level bot tasks. Open-ended convergence waits are not
// pending: Plan keeps observing them after item workflows finish.
func (c *Coordinator) RoleTaskPending(role string, now time.Time) (bool, string) {
	if c == nil {
		return false, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roleSnapshot(role)
	if state == nil || !state.online {
		return false, ""
	}
	c.reconcilePendingInvitesLocked(state, now)
	if !state.snapshot.KinKnown {
		return true, "membership_snapshot_pending"
	}
	c.finalizeReleasedRitualParties(now)
	if state.pendingKinInvite != nil || state.pendingTongInvite != nil ||
		state.pendingLeaveTeam || state.pendingTeamDismissID != 0 {
		return true, "pending_reply"
	}
	// Hảo hữu KHÔNG được xét trước tộc/bang. Đợt trước đã thử và nó tạo ra hai lỗi
	// nặng hơn hẳn thứ nó định sửa; giữ lại ghi chép để không ai nâng lại lần nữa.
	//
	// Lỗi thứ nhất — quay vòng 2 Hz. friendshipTaskPending chỉ hỏi "còn ai chưa
	// xác nhận", trong khi stepFriendship còn tôn trọng FriendshipInterval,
	// retry.nextAt và retry.awaitingReply. Hai bên lệch nhau nên bộ điều phối
	// chọn task FRIENDSHIP, bước chạy không gửi được gì, trả về
	// organization_step_complete với cooldown 0,5 giây, rồi lặp lại mãi. Đo trên
	// log 18/08/2026 (phiên login lại): 151.044 lần READY→COOLDOWN
	// trigger_reason=organization_step_complete, tức 319.161/453.806 = 70% TOÀN BỘ
	// dòng log của phiên chỉ là task này quay vòng, ~4.700 lần mỗi nhân vật trong
	// 14 phút.
	//
	// Lỗi thứ hai — sai làn. organizationTaskForReason ánh xạ "*_friendship" sang
	// TaskIDFriendship, mà task đó chỉ giữ LeaseAction. Nghi thức lập tộc lại cần
	// LeaseMovement để đi Dương Châu. Log cho thấy đúng hậu quả đó:
	// "ORG_STATE_CHANGE task_id=FRIENDSHIP scope=kin kin=LinhSơn to=travel" rồi
	// ORG_PLAN_INVALIDATED plan_task_id=FRIENDSHIP mỗi 2 giây.
	//
	// Hảo hữu vốn KHÔNG cần lượt riêng: appendFriendship gắn thêm đúng một gói
	// quan hệ vào kế hoạch tổ chức của nhịp này khi kế hoạch đó không có gói nào.
	// Đó mới là đường đúng, và nó chạy được cả trong lúc tộc đang tuyển người.
	if pending, reason := c.tongTaskPending(state, now); pending {
		return true, reason
	}
	// Nghi thức mà nhân vật này ĐÃ BỊ ĐÓNG BĂNG VÀO được xét TRƯỚC hàng chờ tộc
	// của chính nó.
	//
	// Vì sao: một nghi thức đã đóng băng là cam kết HỮU HẠN, có hạn chờ riêng
	// (PartyAssembleTimeout, TravelTimeout). Còn kinTaskPending trả về pending
	// chừng nào tộc còn thành viên cấu hình chưa vào — trạng thái quan sát MỞ VÔ
	// HẠN theo đúng chủ ý của stepKinPostCreate. Xếp nghi thức sau nó thì một tộc
	// trưởng được bang chủ mời vào PT lập bang KHÔNG BAO GIỜ tới lượt bấm chấp
	// nhận, vì tộc của chính nó luôn còn người phải mời.
	//
	// Đo trên log phase9: PT lập bang hết hạn tập kết rồi dựng lại đúng chu kỳ —
	// TrườngVân 12 lần, VânMộng 10 lần, ThiênMinh 9 lần chỉ trong 26 phút, tất cả
	// đều là "assemble_timeout_teardown", và 0 bang được lập. Đây là bản sao của
	// đúng cái livelock mà Phase 8 đã sửa cho bên bang chủ, nhưng ở phía KHÁCH
	// được mời.
	//
	// Không lo tộc bị đói: selectTongParty đã loại mọi tộc trưởng đang có nghi
	// thức riêng, nên chỉ tộc trưởng RẢNH mới bị đóng băng vào PT lập bang, và PT
	// đó tan trong vòng vài phút.
	if tong := c.activeTongIntentFor(role); tong != nil && len(tong.party) != 0 &&
		!strings.EqualFold(role, tong.party[0]) {
		if tong.state == tongTravel {
			return true, "tong_travel"
		}
		leader := c.roleSnapshot(tong.party[0])
		if tong.state == tongBlocked || leader != nil && leader.snapshot.Kin.TongID != 0 {
			if state.snapshot.TeamID != 0 {
				return true, "tong_release"
			}
		} else {
			return true, "tong_founding_ritual"
		}
	}
	if pending, reason := c.kinTaskPending(state, now); pending {
		return true, reason
	}
	// Non-leaders do not own a Kin/Tong FSM, but must still release the
	// temporary founding party before normal team automation resumes.
	if kin := c.activeKinIntentFor(role); kin != nil {
		switch kin.state {
		case kinTravel:
			return true, "kin_travel"
		case kinReturnBuildParty, kinReturnTravel:
			return true, "kin_relocation_ritual"
		case kinReturnRelease:
			if state.snapshot.TeamID != 0 {
				return true, "kin_release"
			}
		case kinBlocked:
			if state.snapshot.TeamID != 0 {
				return true, "kin_release"
			}
		default:
			return true, "kin_founding_ritual"
		}
	}
	if tong := c.activeTongIntentFor(role); tong != nil {
		if tong.state == tongTravel {
			return true, "tong_travel"
		}
		leader := c.roleSnapshot(tong.party[0])
		if tong.state == tongBlocked || leader != nil && leader.snapshot.Kin.TongID != 0 {
			if state.snapshot.TeamID != 0 {
				return true, "tong_release"
			}
		} else {
			return true, "tong_founding_ritual"
		}
	}
	if pending, reason := c.configuredTeamTaskPending(state, now); pending {
		return true, reason
	}
	roleKey := friendshipKey(role)
	for _, scope := range c.friendshipScopes(state) {
		if c.friendshipTaskPending(scope.targets, scope.done, roleKey, state, now) {
			return true, scope.kind + "_friendship"
		}
	}
	return false, ""
}

func (c *Coordinator) RoleNeedsCash(role string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roleSnapshot(role)
	if state == nil || !state.online {
		return false
	}
	if kin := c.kinForLeader(role); kin != nil && kin.state == kinEnsureCash {
		return true
	}
	if tong := c.tongForKey(role); tong != nil && tong.state == tongEnsureCash {
		return true
	}
	return false
}

func (c *Coordinator) configuredTeamTaskPending(state *roleState, now time.Time) (bool, string) {
	if c.config.RequireTeamSnapshot && !state.snapshot.TeamKnown {
		if state.friendReadyAt.IsZero() || now.Sub(state.friendReadyAt) < c.config.SyncTimeout {
			return true, "team_snapshot_pending"
		}
		return false, ""
	}
	team := c.configuredTeamFor(state)
	if team == nil {
		return false, ""
	}
	c.ensureConfiguredTeamRelocation(team, state, now)
	if c.configuredTeamAwaitingTong(team) {
		return false, ""
	}
	if team.dismissing {
		return state.snapshot.TeamID != 0, "team_dismissing"
	}
	if !team.cooldownUntil.IsZero() && now.Before(team.cooldownUntil) {
		return false, ""
	}
	if !team.cooldownUntil.IsZero() && !c.allOnlineTeamMembersFree(team) {
		return false, ""
	}

	leader := c.roleSnapshot(team.spec.LeaderName)
	if leader == nil || !leader.online || leader.snapshot.PlayerID == 0 {
		return false, ""
	}
	if team.relocateBeforeCreate {
		if strings.EqualFold(state.info.RoleName, team.spec.LeaderName) {
			return true, "team_relocate"
		}
		return false, ""
	}
	if !strings.EqualFold(state.info.RoleName, team.spec.LeaderName) {
		if c.shouldDismissOrphanedConfiguredTeam(team, state, leader) {
			return true, "team_orphaned_dismiss"
		}
		if state.snapshot.TeamID != 0 {
			return false, ""
		}
		// Waiting for the configured leader is passive. A real incoming invite is
		// handled independently by Team.ActionReady, so this member must not keep
		// acquiring action/movement leases while there is nothing it can send.
		return false, ""
	}

	if state.snapshot.TeamID == 0 {
		if !c.allOnlineTeamMembersFree(team) {
			return false, ""
		}
		if !team.lastCreate.IsZero() && now.Sub(team.lastCreate) < c.config.InviteInterval {
			return false, ""
		}
		return true, "team_create"
	}
	if state.snapshot.TeamLeaderID != 0 && state.snapshot.TeamLeaderID != state.snapshot.PlayerID {
		return false, ""
	}
	if rosterHasOutsider(state.snapshot.TeamMembers, team.spec.MemberNames) {
		return false, ""
	}
	for _, name := range team.spec.MemberNames[1:] {
		if containsFold(state.snapshot.TeamMembers, name) {
			continue
		}
		member := c.roleSnapshot(name)
		if member != nil && member.online && member.snapshot.TeamID == 0 {
			key := strings.ToLower(name)
			if last := team.invited[key]; !last.IsZero() && now.Sub(last) < c.config.InviteInterval {
				continue
			}
			return true, "team_invite:" + name
		}
	}
	return false, ""
}

func (c *Coordinator) kinTaskPending(state *roleState, now time.Time) (bool, string) {
	kin := c.kins[strings.ToLower(state.info.KinName)]
	if kin == nil || !strings.EqualFold(state.info.RoleName, kin.spec.LeaderName) {
		return false, ""
	}

	snapshot := state.snapshot
	if snapshot.Kin.KinID != 0 {
		if kin.state == kinDone {
			return false, ""
		}
		if kin.state >= kinReturnBuildParty && kin.state <= kinReturnRelease {
			return true, "kin_" + kin.state.String()
		}
		if len(kin.party) != 0 && !c.ritualPartyReleased(kin.party) {
			return true, "kin_release"
		}
		if kin.state < kinInviteMembers || kin.state == kinBlocked ||
			c.kinPostCreateTaskPending(kin, state, now) {
			return true, "kin_" + kin.state.String()
		}
		return false, ""
	}
	if kin.state == kinDone || kin.state == kinBlocked {
		return false, ""
	}
	switch kin.state {
	case kinWaitSelf, kinWaitParty:
		// The leader's own PlayerID and camp arrive during login. Keep this
		// self-readiness phase ahead of item work; unlike another
		// configured member being offline, it can become actionable this session.
		if snapshot.PlayerID == 0 || !snapshot.Camp.Valid() {
			return true, "kin_" + kin.state.String()
		}
		if snapshot.Level < c.config.KinCreateMinLevel {
			return false, ""
		}
		if kin.state == kinWaitParty && !c.kinRitualSlotAvailable(kin) {
			return false, ""
		}
		party, ok := c.selectKinParty(kin, state)
		if !ok || snapshot.TeamID != 0 && !foundingTeamAdoptable(snapshot, party) {
			return false, ""
		}
		return true, "kin_" + kin.state.String()
	case kinBuildParty, kinTravel, kinEnsureCash, kinCreate, kinWaitSync, kinCreateReconcile,
		kinReturnBuildParty, kinReturnTravel, kinReturnRelease:
		if len(kin.party) != 0 && !c.ritualPartyGenerationValid(kin.party, kin.partyGenerations) &&
			kin.state >= kinWaitSync && kin.state <= kinCreateReconcile {
			return true, "kin_create_generation_reconcile"
		}
		return true, "kin_" + kin.state.String()
	default:
		return false, ""
	}
}

func (c *Coordinator) kinPostCreateTaskPending(kin *kinRuntime, leader *roleState, now time.Time) bool {
	snapshot := leader.snapshot
	roster := snapshot.KinRoster
	if len(kin.manualInvites) != 0 {
		pending := kin.manualInvites[0]
		if now.Sub(pending.QueuedAt) > manualKinInviteTTL ||
			pending.Attempts >= manualKinInviteAttempts || pending.LastSent.IsZero() ||
			now.Sub(pending.LastSent) >= manualKinInviteInterval {
			return true
		}
		return false
	}
	if roster == nil || roster.KinID != snapshot.Kin.KinID ||
		!strings.EqualFold(roster.Name, kin.spec.Name) {
		occupancy := 0
		for _, name := range kin.spec.MemberNames {
			if target := c.roleSnapshot(name); target != nil &&
				target.snapshot.Kin.KinID == snapshot.Kin.KinID {
				occupancy++
			}
		}
		if occupancy < c.config.ServerKinCap {
			for _, name := range kin.spec.MemberNames {
				if strings.EqualFold(name, kin.spec.LeaderName) {
					continue
				}
				target := c.roleSnapshot(name)
				if target == nil || !target.online || kinInviteSkipReason(target, c.config) != "" {
					continue
				}
				attempt := kin.invited[strings.ToLower(name)]
				if attempt.generation == target.snapshot.Generation &&
					!attempt.sentAt.IsZero() && now.Sub(attempt.sentAt) < c.config.SyncTimeout {
					continue
				}
				return true
			}
		}
		return kin.lastRefresh.IsZero() || now.Sub(kin.lastRefresh) >= c.config.RefreshInterval
	}

	if roster.Occupancy() < c.config.ServerKinCap {
		for _, name := range kin.spec.MemberNames {
			if strings.EqualFold(name, kin.spec.LeaderName) {
				continue
			}
			if _, inKin := roster.FindName(name); inKin {
				continue
			}
			target := c.roleSnapshot(name)
			if target == nil || !target.online || kinInviteSkipReason(target, c.config) != "" {
				continue
			}
			attempt := kin.invited[strings.ToLower(name)]
			if attempt.generation == target.snapshot.Generation &&
				!attempt.sentAt.IsZero() && now.Sub(attempt.sentAt) < c.config.SyncTimeout {
				continue
			}
			return true
		}
	}

	if !kin.lastPromote.IsZero() && now.Sub(kin.lastPromote) < c.config.PromoteInterval {
		return false
	}
	hasSignedMember := false
	for _, member := range roster.Members {
		if member.Figure != gskin.FigureSigned {
			continue
		}
		hasSignedMember = true
		if asked := kin.asked[member.MemberID]; !asked.IsZero() &&
			now.Sub(asked) < c.config.SyncTimeout {
			continue
		}
		return true
	}
	if hasSignedMember {
		return false
	}

	postconditionsMet := len(c.missingKinMembers(kin, roster)) == 0 ||
		roster.Occupancy() >= c.config.ServerKinCap
	if kin.spec.AssistantName == "" {
		return postconditionsMet
	}
	desired, inKin := roster.FindName(kin.spec.AssistantName)
	if !inKin {
		return false
	}
	if desired.Figure == gskin.FigureAssistant {
		return postconditionsMet
	}
	if desired.Figure != gskin.FigureRegular {
		return false
	}
	if current, exists := roster.Assistant(); exists && current.MemberID != desired.MemberID &&
		!c.config.ReplaceOffice {
		return false
	}
	if kin.assistantMemberID == desired.MemberID && !kin.assistantAsked.IsZero() &&
		now.Sub(kin.assistantAsked) < c.config.SyncTimeout {
		return false
	}
	return kin.lastAssistant.IsZero() || now.Sub(kin.lastAssistant) >= c.config.AssistantCooldown
}

func (c *Coordinator) tongTaskPending(state *roleState, now time.Time) (bool, string) {
	tong := c.tongs[strings.ToLower(state.info.TongName)]
	if tong == nil {
		return false, ""
	}
	masterKin := c.kins[strings.ToLower(tong.spec.MasterKin)]
	if masterKin == nil || !strings.EqualFold(state.info.RoleName, masterKin.spec.LeaderName) {
		return false, ""
	}
	// Từ đây trở xuống, nhân vật CHẮC CHẮN là bang chủ cấu hình của bang này —
	// nên mỗi lần trả về false đều là một bang không được lập, và phải nói rõ vì
	// sao. Xem Coordinator.noteTongGate.
	role := state.info.RoleName
	if state.snapshot.Kin.KinID == 0 || state.snapshot.Kin.Figure != gskin.FigureCaptain {
		c.noteTongGate(role, tong, state, "master_not_kin_captain", now)
		return false, ""
	}
	// Cùng một cổng với stepTong. Hai chỗ lệch nhau thì bộ điều phối chọn một
	// task GUILD_* trong khi Plan() trả về kế hoạch của TỘC, và task bị huỷ hiệu
	// lực mỗi nhịp (ORG_PLAN_INVALIDATED).
	if ownKin := c.kinForLeader(role); ownKin != nil &&
		!c.kinFoundationReady(ownKin, role) {
		c.noteTongGate(role, tong, state, "master_kin_foundation_not_ready", now)
		return false, ""
	}
	if state.snapshot.Kin.TongID != 0 {
		if tong.state == tongDone {
			return false, ""
		}
		if len(tong.party) != 0 && !c.ritualPartyReleased(tong.party) {
			return true, "tong_release"
		}
		if tong.state < tongInviteKins || tong.state == tongBlocked ||
			c.tongPostCreateTaskPending(tong, state, now) {
			return true, fmt.Sprintf("tong_%s", tong.state.String())
		}
		return false, ""
	}
	if tong.state == tongDone || tong.state == tongBlocked {
		c.noteTongGate(role, tong, state, "tong_fsm_"+tong.state.String(), now)
		return false, ""
	}
	switch tong.state {
	case tongWaitKins:
		if party, ok := c.selectTongParty(tong, state); ok && len(party) == c.config.TongPartySize {
			return true, fmt.Sprintf("tong_%s", tong.state.String())
		}
		c.noteTongGate(role, tong, state, "tong_party_not_selectable", now)
		return false, ""
	case tongBuildParty, tongTravel, tongEnsureCash, tongCreate, tongWaitSync, tongCreateReconcile:
		if len(tong.party) != 0 && !c.ritualPartyGenerationValid(tong.party, tong.partyGenerations) &&
			tong.state >= tongWaitSync && tong.state <= tongCreateReconcile {
			return true, "tong_create_generation_reconcile"
		}
		return true, fmt.Sprintf("tong_%s", tong.state.String())
	default:
		c.noteTongGate(role, tong, state, "tong_fsm_"+tong.state.String(), now)
		return false, ""
	}
}

func (c *Coordinator) tongPostCreateTaskPending(tong *tongRuntime, master *roleState, now time.Time) bool {
	snapshot := master.snapshot
	if !tong.masterDispersed && snapshot.HasPosition {
		return true
	}
	kins := snapshot.TongKins
	if snapshot.TongBase != nil && !strings.EqualFold(snapshot.TongBase.Name, tong.spec.Name) {
		return true
	}
	if kins == nil {
		joined := 0
		for _, kinName := range tong.spec.KinNames {
			kinSpec, ok := c.catalog.Kin(kinName)
			if !ok {
				continue
			}
			if target := c.roleSnapshot(kinSpec.LeaderName); target != nil &&
				target.snapshot.Kin.TongID == snapshot.Kin.TongID {
				joined++
			}
		}
		if joined < c.config.TongKinCap {
			for _, kinName := range tong.spec.KinNames {
				kinSpec, ok := c.catalog.Kin(kinName)
				if !ok {
					continue
				}
				target := c.roleSnapshot(kinSpec.LeaderName)
				if !tongAdmitCandidate(target) {
					continue
				}
				if last := tong.invited[strings.ToLower(kinName)]; !last.IsZero() && now.Sub(last) < c.config.InviteTTL {
					continue
				}
				return true
			}
		}
		return tong.lastRefresh.IsZero() || now.Sub(tong.lastRefresh) >= c.config.RefreshInterval
	}

	if kins.Count() < c.config.TongKinCap {
		for _, kinName := range tong.spec.KinNames {
			if _, joined := kins.FindName(kinName); joined {
				continue
			}
			kinSpec, ok := c.catalog.Kin(kinName)
			if !ok {
				continue
			}
			target := c.roleSnapshot(kinSpec.LeaderName)
			if !tongAdmitCandidate(target) {
				continue
			}
			if last := tong.invited[strings.ToLower(kinName)]; !last.IsZero() && now.Sub(last) < c.config.InviteTTL {
				continue
			}
			return true
		}
	}

	masterKin, joined := kins.FindName(tong.spec.MasterKin)
	if !joined || masterKin.TongFigure != gstong.FigureMaster {
		return false
	}
	for _, elderKin := range tong.spec.ElderKins {
		entry, joined := kins.FindName(elderKin)
		if !joined || entry.TongFigure != gstong.FigureElder {
			return false
		}
	}
	postconditionsMet := allConfiguredKinsJoined(tong, kins) ||
		kins.Count() >= c.config.TongKinCap
	if tong.spec.ViceKin == "" {
		return postconditionsMet
	}
	vice, joined := kins.FindName(tong.spec.ViceKin)
	if !joined {
		return false
	}
	if vice.TongFigure == gstong.FigureViceMaster {
		return postconditionsMet
	}
	if vice.TongFigure != gstong.FigureElder {
		return false
	}
	for _, entry := range kins.Kins {
		if !entry.Deleted && entry.KinID != vice.KinID &&
			entry.TongFigure == gstong.FigureViceMaster && !c.config.ReplaceOffice {
			return false
		}
	}
	_, hasCaptain := vice.Captain()
	if !hasCaptain {
		return tong.lastRefresh.IsZero() || now.Sub(tong.lastRefresh) >= c.config.RefreshInterval
	}
	if !tong.lastAppoint.IsZero() && now.Sub(tong.lastAppoint) < c.config.SyncTimeout {
		return tong.lastRefresh.IsZero() || now.Sub(tong.lastRefresh) >= c.config.RefreshInterval
	}
	return true
}

func allConfiguredKinsJoined(tong *tongRuntime, kins *gstong.AllKinInfo) bool {
	if tong == nil || kins == nil {
		return false
	}
	for _, name := range tong.spec.KinNames {
		if _, joined := kins.FindName(name); !joined {
			return false
		}
	}
	return true
}

// friendshipTaskPending phải soi ĐÚNG những chốt mà stepFriendship soi.
//
// Nếu hàm này rộng hơn stepFriendship thì task được chọn nhưng bước chạy không
// gửi được gì, và vì bước chạy vẫn báo "hoàn tất" với cooldown 0,5 giây, task
// quay vòng ở 2 Hz cho tới hết phiên. Đó chính là 151.044 dòng
// organization_step_complete đo được trên log 18/08/2026.
func (c *Coordinator) friendshipTaskPending(targets []string, done map[string]bool, roleKey string,
	state *roleState, now time.Time) bool {
	if done[roleKey] || !c.friendshipReady(state, now) {
		return false
	}
	// Cùng một van giãn cách mà stepFriendship dùng ở đầu hàm.
	if last, sent := c.lastFriendAction[roleKey]; sent &&
		now.Sub(last) < c.config.FriendshipInterval {
		return false
	}
	for _, name := range targets {
		peer := c.roleSnapshot(name)
		if !c.friendshipReady(peer, now) {
			continue
		}
		retry := c.friendRetries[roleKey][friendshipKey(name)]
		// Cặp đã ngã ngũ không còn là việc phải làm. Xem friendshipMaxAttempts.
		if retry.confirmed || retry.settled {
			continue
		}
		// Đang chờ trả lời, hoặc đang trong bậc thang thử lại: chưa có gì để gửi.
		if retry.awaitingReply && now.Before(retry.ackDeadline) {
			continue
		}
		if !retry.nextAt.IsZero() && now.Before(retry.nextAt) {
			continue
		}
		return true
	}
	return false
}

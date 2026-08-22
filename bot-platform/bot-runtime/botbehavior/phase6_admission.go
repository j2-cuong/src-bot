package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// phase6ContextBlockReason closes the gap between the generic task adapters
// and the independently registered Phase 6 controllers. Lifecycle reducers
// remain live, but no fresh combat mutation may overlap a business context.
func (b *Bot) phase6ContextBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.CombatShadow {
		return "combat_shadow_disabled"
	}
	if b.phase6SurvivalBlocksCombat(snapshot, now) {
		return "combat_survival_active"
	}
	// Formation recovery is stronger than the activity-owner/visible-target
	// fast path: regroup movement must finish before normal PK casting resumes.
	if reason := b.phase6RegroupCombatBlockReason(snapshot, now); reason != "" {
		return reason
	}
	combatOwner := b.phase6PriorityCombatOwner(now)
	// A visible target may preempt progression only for solo combat, or after
	// the team's gather/rally gate has opened. Team PK must never pull members
	// out of formation merely because an enemy entered view.
	immediateTarget := b.phase6ImmediateCombatTarget(snapshot, now)
	combatOwner = combatOwner || immediateTarget
	if reason := b.phase6CombatGatherBlockReason(snapshot, now); reason != "" && !immediateTarget {
		return reason
	}
	if !combatOwner {
		if reason := b.downstreamProfileBlockReason(now); reason != "" {
			return reason
		}
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && !(combatOwner && state.Owner == ContextEvent) {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	if combatOwner {
		return ""
	}
	if b.training == nil {
		return "training_controller_unavailable"
	}
	if reason := b.training.AdmissionBlockReason(); reason != "" {
		return reason
	}
	if !b.training.CombatReady() {
		return "training_combat_not_admitted"
	}
	return ""
}

func (b *Bot) phase6ImmediateCombatTarget(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil {
		return false
	}
	if b.phase6PriorityCombatOwner(now) {
		if _, found := b.phase6RotationTarget(snapshot, now); found {
			return true
		}
	}
	if snapshot.Organization.Team.InTeam && !b.phase6TeamGathered(snapshot) {
		return false
	}
	_, status, _ := b.phase6CombatMovementPlan(snapshot, now)
	return status == TaskStatusReady
}

// phase6CombatGatherBlockReason is the hard formation gate for team PK. Solo
// PK remains immediate; a team first follows its leader and reaches its rally
// point, while members may keep fighting in place when the leader is dead.
func (b *Bot) phase6CombatGatherBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if b.rallyOwnsMovement() && !b.rallyCombatAdmissionOpen(now) {
		return "rally_gathering"
	}
	if b.training != nil && b.training.Enabled() && !b.training.CombatReady() {
		return "training_gathering"
	}
	if !snapshot.Organization.Team.InTeam {
		return ""
	}
	if b.rallyCombatAdmissionOpen(now) {
		return ""
	}
	if !b.phase6TeamGathered(snapshot) {
		return "team_gathering"
	}
	return ""
}

func (b *Bot) phase6TeamGathered(snapshot ServerSnapshot) bool {
	if b == nil || !snapshot.Organization.Team.InTeam || b.world == nil {
		return false
	}
	self, known := b.world.Self()
	if !known {
		return false
	}
	// A dead leader does not stop the surviving members from defending their
	// current position. Once revived, the leader must regroup before attacking.
	team := snapshot.Organization.Team
	leader, leaderKnown := b.world.EntityByPlayerID(team.LeaderID)
	if leaderKnown && leader.Dead && self.PlayerID != team.LeaderID {
		return true
	}
	const gatherRadius = int64(260)
	for _, member := range team.Members {
		if !member.Online || !member.PositionKnown || (member.MapID != 0 && int32(member.MapID) != snapshot.Character.MapID) {
			continue
		}
		dx := int64(member.Position.X) - int64(self.Position.X)
		dy := int64(member.Position.Y) - int64(self.Position.Y)
		if dx*dx+dy*dy > gatherRadius*gatherRadius {
			return false
		}
	}
	return true
}

// phase6PriorityCombatOwner marks PK modes whose visible target must preempt
// progression, training and movement work immediately.
func (b *Bot) phase6PriorityCombatOwner(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return true
	}
	if b.config.Phase7Enabled && b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.HasBinding && state.Gate == gsactivity.GateEventActive &&
			b.phase7ActivityEnabled(state.Binding.Activity) &&
			!phase7ShadowOnlyActivity(state.Binding.Activity) &&
			b.activityBindingReadinessAccepted(state.Binding) {
			return true
		}
	}
	return b.rallyCombatAdmissionOpen(now)
}

// rallyCombatAdmissionOpen admits generic Phase 6 combat only after this role
// accepted the current rally generation and its guild left the staging phase.
// Reaching the PK map alone is not evidence that the role may fight.
func (b *Bot) rallyCombatAdmissionOpen(now time.Time) bool {
	if b == nil || !b.config.CombatShadow || !b.config.CombatCast || b.world == nil {
		return false
	}
	if b.snapshots == nil {
		return false
	}
	snapshot := b.snapshots.Capture(b, now, b.generation)
	guild := snapshot.Organization.Tong.Name
	if guild == "" {
		return false
	}
	rally := ProcessRally().Snapshot(guild)
	if !rally.Active || rally.Generation == 0 || b.world.MapTemplateID() != rally.MapID ||
		b.rallyAcceptedGeneration != rally.Generation ||
		b.rallySkippedGeneration == rally.Generation ||
		!processRallyDecisionAccepted(b.role, rally.Generation) {
		return false
	}
	if !rally.GuildKnown || rally.GuildPhase != rallyPhaseAdvancing {
		return false
	}
	if b.rallyRegrouped && !b.rallyRecovering {
		return true
	}
	return b.rallyNear(RallyEngageSpot(guild, b.config.TeamPosition))
}

func (b *Bot) activityBindingReadinessAccepted(binding gsactivity.RunBinding) bool {
	if b == nil || binding.Validate() != nil {
		return false
	}
	window, selected := b.selectedActivityWindow(binding.Activity)
	return selected && window.OccurrenceID == binding.OccurrenceID &&
		b.activityOccurrenceAccepted(window)
}

// downstreamProfileBlockReason is shared by PK and non-training combat entry.
// It keeps every FSM registered while the earlier authoritative stages finish.
func (b *Bot) downstreamProfileBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if b.onboarder != nil && b.onboarder.BlocksProgression() {
		return "onboarding_active"
	}
	if b.training != nil && b.training.Enabled() {
		if settled, taskID := b.training.onboardingSettled(); !settled {
			return "onboarding_pending_" + string(taskID)
		}
		if settled, taskID := b.training.profileWorkSettled(); !settled {
			return "profile_task_pending_" + string(taskID)
		}
	}
	if b.planner != nil && (b.planner.Blocking() || b.planner.MandatoryPending(now)) {
		return "mandatory_skill_planner_pending"
	}
	if b.organizer != nil {
		if !b.organizer.MembershipKnown() {
			return "organization_membership_unknown"
		}
		if pending, reason := b.organizer.TaskPending(now); pending {
			return "organization_task_pending_" + reason
		}
	}
	return ""
}

// phase6SelfBuffBlockReason là cổng dành cho các tác vụ TỰ buff (aura, self
// buff). Khác với đánh quái, aura là kỹ năng tự thi triển lên bản thân: cộng
// xong điểm kỹ năng là bật được, không cần đội hình và không cần đứng trong
// tuyến train. Vì vậy nó KHÔNG đi qua TrainingController.AdmissionBlockReason -
// dùng chung cổng với combat khiến aura thừa hưởng điều kiện "đủ đội hình" của
// train và bị PARK vĩnh viễn dù nhân vật đã đủ điều kiện bật aura.
//
// Điều kiện thật sự của aura nằm ngay trong reconcilePhase6Aura: biết môn
// phái/hệ phái, còn sống, snapshot kỹ năng hợp lệ, có rule aura cho tuyến, và
// phase6BuffSkillLevel > 0 (tức là đã cộng điểm cho kỹ năng đó).
func (b *Bot) phase6SelfBuffBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.CombatShadow || !b.config.CombatBuff {
		return "combat_buff_disabled"
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return ""
	}
	// Cùng lý do với progressionAuraBlockReason: buff bản thân/lan đội là trạng
	// thái nền, mất là phải bật lại, kể cả khi đang ở trong phòng Mật Thất.
	// Chỉ nhường các giao dịch vật phẩm dạng hộp thoại.
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && runtimeContextBlocksSelfBuff(state.Owner) {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

func (b *Bot) progressionAuraBlockReason(_ time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	// Aura đã chọn là trạng thái nền xuyên suốt phiên online. Đổi map, chết/hồi
	// sinh hay vào phụ bản không huỷ ý định; nếu server gỡ state thì task aura
	// sẽ tự gửi lại sau khi snapshot xác nhận state đã mất.
	//
	// Chỉ thao tác CHỌN/ĐỔI aura mới cần gửi packet. Nó không phụ thuộc activity,
	// onboarding, training hay vị trí, nhưng phải nhường chuỗi hộp thoại vật phẩm:
	// workflow có thể nhả LeaseAction khi chờ receipt trong khi vẫn giữ Item/Dialog,
	// nên chỉ LeaseAction không đủ bảo vệ tính nguyên tử của giao dịch.
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && runtimeContextBlocksSelfBuff(state.Owner) {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

// runtimeContextBlocksSelfBuff keeps ordinary self/team buffs out of item
// dialogs. Aura selection uses the same narrow gate; combat contexts do not.
func runtimeContextBlocksSelfBuff(owner RuntimeContextOwner) bool {
	switch owner {
	case ContextForge, ContextPrestige, ContextBuyback:
		return true
	default:
		return false
	}
}

package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// phase6GatherGiveUp là ĐÁY của cổng tập hợp trước khi đánh.
//
// phase6CombatGatherBlockReason phụ thuộc vào TrainingController.CombatReady()
// và vào vị trí của những nhân vật KHÁC. Cả hai đều có thể không bao giờ đúng:
// đo trên log 25/08/2026, chỉ 11/144 nhân vật từng vào được pha training
// "active", nên 133 nhân vật còn lại nhận "training_gathering" vĩnh viễn và
// FUTURE_COMBAT_CAST bị PARK cả phiên. Kết quả: 144/144 nhân vật dính
// block_reason=training_gathering, mà chỉ 18/144 từng gửi được một đòn.
//
// trainingRosterGatherGiveUp đã đặt đáy cho MỘT nhánh (đội hình trong leash),
// nhưng nhánh "chưa vào được pha active" thì không có đáy nào. Một cổng phụ
// thuộc vai khác thì phải có đáy — nếu không, một nhân vật kẹt ở bước tạo info
// khoá chết cả PT.
//
// Mở cổng KHÔNG làm PT tan hàng: bộ chọn mục tiêu vẫn quét quanh đội trưởng
// trong phase6HardLeashRadius, nên ai đứng xa vẫn không tìm được ứng viên nào.
// Ai đã đứng đúng chỗ thì được đánh.
const phase6GatherGiveUp = 90 * time.Second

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
//
// Cổng này CÓ ĐÁY, xem phase6GatherGiveUp.
func (b *Bot) phase6CombatGatherBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	reason := b.phase6RawGatherBlockReason(snapshot, now)
	if reason == "" {
		b.phase6GatherBlockSince = time.Time{}
		b.phase6GatherAbandoned = false
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	if b.phase6GatherAbandoned {
		return ""
	}
	// Đồng hồ chạy theo quãng BỊ CHẶN LIÊN TỤC, không theo từng lý do. Ba lý do
	// dưới đây thay phiên nhau trả về khi đội hình nhấp nháy, nên đếm riêng
	// từng lý do là đồng hồ không bao giờ chạy hết.
	if b.phase6GatherBlockSince.IsZero() {
		b.phase6GatherBlockSince = now
	}
	if now.Sub(b.phase6GatherBlockSince) < phase6GatherGiveUp {
		return reason
	}
	b.phase6GatherAbandoned = true
	if b.log != nil {
		b.log.Event("COMBAT_GATHER_GATE_ABANDONED",
			"last_reason", reason,
			"waited", now.Sub(b.phase6GatherBlockSince).String(),
			"in_team", snapshot.Organization.Team.InTeam,
			"map_id", snapshot.Character.MapID, "outbound", false)
	}
	return ""
}

// phase6RawGatherBlockReason là cổng gốc, chưa có đáy.
func (b *Bot) phase6RawGatherBlockReason(snapshot ServerSnapshot, now time.Time) string {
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
	if b.onboardingProgressionBlocked() {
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
	// AURA_ENSURE only changes the active aura id on the GameServer. It does not
	// open a dialog or mutate inventory, so profile work must never postpone it.
	return ""
}

// runtimeContextBlocksSelfBuff keeps ordinary self/team buffs out of item
// dialogs. Server-side aura selection does not need this gate.
func runtimeContextBlocksSelfBuff(owner RuntimeContextOwner) bool {
	switch owner {
	case ContextForge, ContextPrestige, ContextBuyback:
		return true
	default:
		return false
	}
}

package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// phase6ContextBlockReason closes the gap between the generic task adapters
// and the independently registered Phase 6 controllers. Lifecycle reducers
// remain live, but no fresh combat mutation may overlap a business context.
func (b *Bot) phase6ContextBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.CombatShadow {
		return "combat_shadow_disabled"
	}
	combatOwner := false
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		combatOwner = true
	}
	if !combatOwner && b.config.Phase7Enabled && b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.HasBinding && state.Gate == gsactivity.GateEventActive &&
			b.phase7ActivityEnabled(state.Binding.Activity) &&
			!phase7ShadowOnlyActivity(state.Binding.Activity) &&
			b.activityBindingReadinessAccepted(state.Binding) {
			combatOwner = true
		}
	}
	if !combatOwner && b.rallyCombatAdmissionOpen(now) {
		combatOwner = true
	}
	if !combatOwner {
		if reason := b.downstreamProfileBlockReason(now); reason != "" {
			return reason
		}
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() {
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
	return rally.GuildKnown && rally.GuildPhase == rallyPhaseAdvancing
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
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

func (b *Bot) progressionAuraBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.ProgressionAuraEnabled {
		return "progression_aura_disabled"
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return "self_defense_active"
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

package botbehavior

import "time"

// [FIX_PERSONAL_WORK_DEPARTURE 2026-09-09] Hoàn thiện hồ sơ ở thành trước
// khi bám đội đi train. Cổng tối thiểu +8 không thấy lượt +12 còn dở hoặc
// dependency nguyên liệu giữa hai gói, nên phải hỏi controller đang làm việc.
func (b *Bot) normalDeparturePersonalWorkReason(now time.Time) string {
	if b == nil || !b.itemWorkflowSafeMap() || b.phase7ActivityOwnsRole() ||
		b.phase7ActivityReservedLocally(now) || b.phase6PriorityCombatOwner(now) {
		return ""
	}
	// Biên nhận của phù đã gửi phải được giải quyết trước, không cắt giữa niệm.
	if b.follower != nil && (b.follower.phase == phaseUsedItem || b.follower.phase == phaseDialogAnswered) {
		return ""
	}
	if b.crafter != nil {
		if _, eligible, waiting := b.crafter.MaterialRequirement(); waiting &&
			!eligible.IsZero() && now.Before(eligible.Add(adminTaskWatchdogTimeout)) {
			return "personal_craft_material_pending"
		}
		if b.crafter.Active() || b.crafter.InFlight() || b.crafter.AwaitingSnapshot() {
			return "personal_craft_in_progress"
		}
	}
	if b.forge != nil && b.forge.WorkPending(now) {
		return "personal_enhancement_unfinished"
	}
	if b.youlong != nil && b.youlong.config.Enabled {
		if reason := b.hourlyChainYoulongBlocked(now); reason != "" {
			return "personal_" + reason
		}
	}
	return ""
}

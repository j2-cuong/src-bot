package botbehavior

import "time"

// [FIX_COMBAT_DEADLINE_WAKE 2026-09-09] Nhịp xét quyết định, KHÔNG phải
// tốc độ ra chiêu. Hồi chiêu/sàn cast/budget vẫn có hạn riêng không bị hạ.
const combatDecisionInterval = 100 * time.Millisecond

// NextCombatDecisionAt chỉ đọc hạn đã tính tại client; không hỏi GS/DB.
// Session dùng nó để thức đúng lúc thay vì đợi read-timeout 500ms cố định.
func (b *Bot) NextCombatDecisionAt(now time.Time) (time.Time, bool) {
	if b == nil || b.scheduler == nil || !b.config.CombatCast || b.lifecycleBlocked {
		return time.Time{}, false
	}
	var next time.Time
	for id := range b.scheduler.combatLane {
		state := b.scheduler.states[id]
		if state.Status != TaskStatusCooldown && state.Status != TaskStatusWaitingReceipt &&
			state.Status != TaskStatusWaitingSnapshot {
			continue
		}
		if at := state.NextEligibleAt; !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next, !next.IsZero()
}

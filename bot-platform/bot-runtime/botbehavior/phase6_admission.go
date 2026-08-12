package botbehavior

import "time"

// phase6ContextBlockReason closes the gap between the generic task adapters
// and the independently registered Phase 6 controllers. Lifecycle reducers
// remain live, but no fresh combat mutation may overlap a business context.
func (b *Bot) phase6ContextBlockReason(now time.Time) string {
	if b == nil {
		return ""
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
	if b.training != nil {
		return b.training.AdmissionBlockReason()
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
		return ""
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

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

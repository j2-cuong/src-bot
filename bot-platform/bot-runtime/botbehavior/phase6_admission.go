package botbehavior

// phase6ContextBlockReason closes the gap between the generic task adapters
// and the independently registered Phase 6 controllers. Lifecycle reducers
// remain live, but no fresh combat mutation may overlap a business context.
func (b *Bot) phase6ContextBlockReason() string {
	if b == nil || b.contextGate == nil {
		return ""
	}
	state := b.contextGate.State()
	if !state.Held() {
		return ""
	}
	return "runtime_context_owned_by:" + string(state.Owner)
}

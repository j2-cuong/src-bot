package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
)

// logFSMTransition records only real controller edges. Keeping the field names
// uniform makes a soak log sufficient to rebuild each bot's internal timeline.
func logFSMTransition(log *botlog.Logger, fsm, oldState, newState, reason string,
	now, enteredAt time.Time, fields ...any) {

	if log == nil || oldState == newState {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	elapsed := int64(0)
	if !enteredAt.IsZero() && now.After(enteredAt) {
		elapsed = now.Sub(enteredAt).Milliseconds()
	}
	values := []any{
		"fsm", fsm,
		"old_state", oldState,
		"new_state", newState,
		"reason", reason,
		"elapsed_ms", elapsed,
		"transition_at", now.Format(time.RFC3339Nano),
	}
	values = append(values, fields...)
	log.Event("TASK_FSM_STATE_CHANGE", values...)
}

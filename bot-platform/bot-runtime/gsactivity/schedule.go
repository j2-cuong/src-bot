package gsactivity

import (
	"time"
)

// SelectWindow returns the deterministic highest-priority occurrence whose
// drain interval contains now. Invalid windows are ignored fail-closed.
func SelectWindow(windows []Window, now time.Time) (Window, bool) {
	if now.IsZero() {
		return Window{}, false
	}
	var selected Window
	found := false
	for _, window := range windows {
		if window.Validate() == nil && window.Contains(now) {
			if window.Origin == "" {
				window.Origin = WindowConfigured
			}
			if !found || windowPrecedes(window, selected) {
				selected = window
				found = true
			}
		}
	}
	if !found {
		return Window{}, false
	}
	return selected, true
}

func windowPrecedes(left, right Window) bool {
	if left.Priority != right.Priority {
		return left.Priority > right.Priority
	}
	if !left.ReserveAt.Equal(right.ReserveAt) {
		return left.ReserveAt.Before(right.ReserveAt)
	}
	if left.Activity != right.Activity {
		return left.Activity < right.Activity
	}
	return left.OccurrenceID < right.OccurrenceID
}

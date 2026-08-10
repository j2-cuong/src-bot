package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsclock"
)

// sharedMaintenancePeriodKey is the single server-clock authority for Phase 8
// maintenance. Both prestige and activity buyback consume one role-local slot
// in each three-hour bucket; host wall time must never open that slot.
func sharedMaintenancePeriodKey(snapshot gsclock.Snapshot) (string, bool) {
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return "", false
	}
	serverTime := snapshot.ServerTime
	hour := serverTime.Hour() / 3 * 3
	periodStart := time.Date(serverTime.Year(), serverTime.Month(), serverTime.Day(),
		hour, 0, 0, 0, serverTime.Location())
	return periodStart.Format("20060102-15"), true
}

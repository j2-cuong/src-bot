package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
)

// ItemOperationArbiter gives one workflow exclusive ownership of item slots.
// The bot event loop is single-threaded, so ownership does not need a mutex.
type ItemOperationArbiter struct {
	log         *botlog.Logger
	owner       string
	since       time.Time
	lastWarning time.Time
}

func (arbiter *ItemOperationArbiter) Acquire(owner string, now time.Time) bool {
	if owner == "" {
		return false
	}
	if arbiter.owner != "" && arbiter.owner != owner {
		return false
	}
	if arbiter.owner == "" {
		arbiter.owner = owner
		arbiter.since = now
		arbiter.lastWarning = time.Time{}
		if arbiter.log != nil {
			arbiter.log.Event("TASK_ITEM_LEASE_CHANGE",
				"action", "acquired", "new_owner", owner,
				"acquired_at", now.Format(time.RFC3339Nano))
		}
	}
	return true
}

func (arbiter *ItemOperationArbiter) Release(owner string) {
	if arbiter.owner != owner {
		return
	}
	now := time.Now()
	heldMS := int64(0)
	if !arbiter.since.IsZero() && now.After(arbiter.since) {
		heldMS = now.Sub(arbiter.since).Milliseconds()
	}
	if arbiter.log != nil {
		arbiter.log.Event("TASK_ITEM_LEASE_CHANGE",
			"action", "released", "old_owner", owner, "held_ms", heldMS)
	}
	arbiter.owner = ""
	arbiter.since = time.Time{}
	arbiter.lastWarning = time.Time{}
}

func (arbiter *ItemOperationArbiter) OwnedBy(owner string) bool { return arbiter.owner == owner }
func (arbiter *ItemOperationArbiter) Busy() bool                { return arbiter.owner != "" }
func (arbiter *ItemOperationArbiter) Owner() string             { return arbiter.owner }
func (arbiter *ItemOperationArbiter) Since() time.Time          { return arbiter.since }

// WarnIfOverdue reports a long-held owner without changing ownership. Only the
// owning controller may reset its state and release the arbiter safely.
func (arbiter *ItemOperationArbiter) WarnIfOverdue(log *botlog.Logger, now time.Time, threshold time.Duration) {
	if arbiter == nil || log == nil || arbiter.owner == "" || arbiter.since.IsZero() || threshold <= 0 ||
		now.Sub(arbiter.since) < threshold {
		return
	}
	if !arbiter.lastWarning.IsZero() && now.Sub(arbiter.lastWarning) < threshold {
		return
	}
	arbiter.lastWarning = now
	log.Event("ITEM_ARBITER_HELD_LONG", "owner", arbiter.owner,
		"held_seconds", int(now.Sub(arbiter.since).Seconds()))
}

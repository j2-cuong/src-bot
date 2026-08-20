package botbehavior

import "time"

const loginSnapshotHardDeadline = 5 * time.Second

type itemWorkflowKind uint8

const (
	itemWorkflowNone itemWorkflowKind = iota
	itemWorkflowCraftResource
	itemWorkflowCraftEquipment
	itemWorkflowForge
	itemWorkflowEquip
	itemWorkflowCraftShell
	itemWorkflowShellTrade
	itemWorkflowDailyResource
	itemWorkflowRepair
	itemWorkflowMantle
	itemWorkflowKindCount
)

func (kind itemWorkflowKind) String() string {
	switch kind {
	case itemWorkflowCraftResource:
		return "craft_resource"
	case itemWorkflowCraftEquipment:
		return "craft_equipment"
	case itemWorkflowForge:
		return "forge"
	case itemWorkflowEquip:
		return "equip"
	case itemWorkflowCraftShell:
		return "craft_shell"
	case itemWorkflowShellTrade:
		return "shell_trade"
	case itemWorkflowDailyResource:
		return "daily_resource"
	case itemWorkflowRepair:
		return "repair"
	case itemWorkflowMantle:
		return "mantle"
	default:
		return ""
	}
}

type itemWorkflowScheduler struct {
	interval    time.Duration
	settleDelay time.Duration

	loginReady      bool
	loginReadyAt    time.Time
	snapshotQuietAt time.Time
	snapshotLogged  bool
	cycle           bool
	nextCycle       time.Time
	pausedAt        time.Time
	active          itemWorkflowKind
	activeSince     time.Time
	resourceTarget  itemWorkflowKind
	deferred        itemWorkflowKind
	deferredReason  string
	attempted       [itemWorkflowKindCount]bool
}

func (scheduler *itemWorkflowScheduler) pause(now time.Time) {
	if scheduler == nil || !scheduler.pausedAt.IsZero() {
		return
	}
	scheduler.pausedAt = now
}

func (scheduler *itemWorkflowScheduler) resume(now time.Time) {
	if scheduler == nil || scheduler.pausedAt.IsZero() {
		return
	}
	if !scheduler.nextCycle.IsZero() && now.After(scheduler.pausedAt) {
		scheduler.nextCycle = scheduler.nextCycle.Add(now.Sub(scheduler.pausedAt))
	}
	scheduler.pausedAt = time.Time{}
}

func newItemWorkflowScheduler(interval time.Duration, settleDelays ...time.Duration) *itemWorkflowScheduler {
	if interval <= 0 {
		interval = 3 * time.Hour
	}
	settleDelay := time.Duration(0)
	if len(settleDelays) != 0 {
		settleDelay = settleDelays[0]
	}
	if settleDelay < 0 {
		settleDelay = 0
	}
	return &itemWorkflowScheduler{interval: interval, settleDelay: settleDelay}
}

func (scheduler *itemWorkflowScheduler) markLoginReady(now time.Time) bool {
	if scheduler == nil || scheduler.loginReady {
		return false
	}
	scheduler.loginReady = true
	scheduler.loginReadyAt = now
	scheduler.snapshotQuietAt = now
	scheduler.nextCycle = now
	return true
}

func (scheduler *itemWorkflowScheduler) markSnapshotActivity(now time.Time) {
	if scheduler == nil || !scheduler.loginReady || scheduler.cycle ||
		now.After(scheduler.loginReadyAt.Add(loginSnapshotHardDeadline)) {
		return
	}
	scheduler.snapshotQuietAt = now
	if scheduler.active == itemWorkflowNone {
		scheduler.nextCycle = now
	}
}

func (scheduler *itemWorkflowScheduler) shouldLogSnapshot(now time.Time) bool {
	if scheduler == nil || !scheduler.loginReady || scheduler.snapshotLogged {
		return false
	}
	if now.Before(scheduler.snapshotReadyAt()) {
		return false
	}
	scheduler.snapshotLogged = true
	return true
}

func (scheduler *itemWorkflowScheduler) snapshotReadyAt() time.Time {
	if scheduler == nil {
		return time.Time{}
	}
	readyAt := scheduler.snapshotQuietAt.Add(scheduler.settleDelay)
	deadline := scheduler.loginReadyAt.Add(loginSnapshotHardDeadline)
	if readyAt.After(deadline) {
		return deadline
	}
	return readyAt
}

func (scheduler *itemWorkflowScheduler) replan(now time.Time) {
	if scheduler == nil || !scheduler.loginReady || scheduler.active != itemWorkflowNone {
		return
	}
	if !scheduler.cycle {
		scheduler.nextCycle = now
	}
}

func (scheduler *itemWorkflowScheduler) ensureCycle(now time.Time, safe bool) bool {
	if scheduler == nil || !scheduler.loginReady || !safe {
		return false
	}
	if now.Before(scheduler.snapshotReadyAt()) {
		return false
	}
	if scheduler.active != itemWorkflowNone {
		return scheduler.cycle
	}
	if scheduler.cycle {
		return true
	}
	if !scheduler.nextCycle.IsZero() && now.Before(scheduler.nextCycle) {
		return false
	}
	scheduler.cycle = true
	scheduler.deferred = itemWorkflowNone
	scheduler.deferredReason = ""
	clear(scheduler.attempted[:])
	return true
}

func (scheduler *itemWorkflowScheduler) wasAttempted(kind itemWorkflowKind) bool {
	return scheduler == nil || kind <= itemWorkflowNone || kind >= itemWorkflowKindCount ||
		scheduler.attempted[kind]
}

func (scheduler *itemWorkflowScheduler) skip(kind itemWorkflowKind) {
	if scheduler == nil || kind <= itemWorkflowNone || kind >= itemWorkflowKindCount {
		return
	}
	scheduler.attempted[kind] = true
	if scheduler.deferred == kind {
		scheduler.deferred = itemWorkflowNone
		scheduler.deferredReason = ""
	}
}

func (scheduler *itemWorkflowScheduler) deferTask(kind itemWorkflowKind, reason string) bool {
	if scheduler == nil || kind <= itemWorkflowNone || kind >= itemWorkflowKindCount {
		return false
	}
	changed := scheduler.deferred != kind || scheduler.deferredReason != reason
	scheduler.deferred = kind
	scheduler.deferredReason = reason
	return changed
}

func (scheduler *itemWorkflowScheduler) activate(kind itemWorkflowKind, now time.Time) {
	if scheduler == nil {
		return
	}
	scheduler.active = kind
	scheduler.activeSince = now
	scheduler.deferred = itemWorkflowNone
	scheduler.deferredReason = ""
}

func (scheduler *itemWorkflowScheduler) setResourceTarget(kind itemWorkflowKind) {
	if scheduler != nil {
		scheduler.resourceTarget = kind
	}
}

func (scheduler *itemWorkflowScheduler) completeActive() itemWorkflowKind {
	if scheduler == nil {
		return itemWorkflowNone
	}
	kind := scheduler.active
	scheduler.active = itemWorkflowNone
	scheduler.activeSince = time.Time{}
	if kind == itemWorkflowCraftResource {
		scheduler.attempted[itemWorkflowDailyResource] = true
		scheduler.resourceTarget = itemWorkflowNone
	} else if kind > itemWorkflowNone && kind < itemWorkflowKindCount {
		scheduler.attempted[kind] = true
	}
	return kind
}

func (scheduler *itemWorkflowScheduler) finishCycle(now time.Time) {
	if scheduler == nil {
		return
	}
	scheduler.cycle = false
	scheduler.active = itemWorkflowNone
	scheduler.activeSince = time.Time{}
	scheduler.resourceTarget = itemWorkflowNone
	scheduler.deferred = itemWorkflowNone
	scheduler.deferredReason = ""
	scheduler.nextCycle = now.Add(scheduler.interval)
}

func (scheduler *itemWorkflowScheduler) claimsLane() bool {
	return scheduler != nil && scheduler.active != itemWorkflowNone
}

package botbehavior

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultTaskRetryBase            = 5 * time.Second
	defaultTaskRetryCap             = 30 * time.Minute
	defaultTaskWatchdogTimeout      = 90 * time.Second
	longTaskWatchdogTimeout         = 180 * time.Second
	snapshotTaskWatchdogTimeout     = 30 * time.Second
	organizationTaskWatchdogTimeout = 4 * time.Minute
)

type TaskTransitionLogger interface {
	Event(event string, keyValues ...any)
}

type taskScopeLogger interface {
	BeginTaskScope(taskID string, generation uint64) func()
}

type TaskFatalHandler func(TaskID, TaskRuntimeState)

// TaskScheduler reconciles independently registered task states and executes
// at most one bounded step per RunOne call.
type TaskScheduler struct {
	character string
	log       TaskTransitionLogger

	registrations    map[TaskID]TaskRegistration
	states           map[TaskID]TaskRuntimeState
	order            []TaskID
	orderIndex       map[TaskID]int
	priorityOrder    []TaskID
	priorityDirty    bool
	readyScratch     []TaskID
	oldStateScratch  []TaskRuntimeState
	stepCounts       map[TaskID]*atomic.Uint64
	leases           SchedulerState
	graphErr         error
	lifecycleBlocked bool
	drainBinding     uint64
	drainOnboarding  bool
	fatalHandler     TaskFatalHandler
}

// Scheduler is the short public name used by runtime wiring.
type Scheduler = TaskScheduler

func NewTaskScheduler(character string, log TaskTransitionLogger) *TaskScheduler {
	return &TaskScheduler{
		character:     character,
		log:           log,
		registrations: make(map[TaskID]TaskRegistration),
		states:        make(map[TaskID]TaskRuntimeState),
		orderIndex:    make(map[TaskID]int),
		stepCounts:    make(map[TaskID]*atomic.Uint64),
		graphErr:      fmt.Errorf("task graph not validated"),
	}
}

func NewScheduler(character string, log TaskTransitionLogger) *TaskScheduler {
	return NewTaskScheduler(character, log)
}

// SetFatalHandler installs the session-level escape hatch for callback panics
// and watchdog recoveries that explicitly require a fresh authoritative login.
func (scheduler *TaskScheduler) SetFatalHandler(handler TaskFatalHandler) {
	if scheduler == nil {
		return
	}
	scheduler.fatalHandler = handler
}

// SetActivityDrain captures whether onboarding was already active when one
// exact role binding entered PRE_EVENT_DRAIN. Later onboarding starts cannot
// borrow that continuation permission.
func (scheduler *TaskScheduler) SetActivityDrain(bindingRevision uint64, onboardingActive bool) {
	if scheduler == nil {
		return
	}
	if bindingRevision == 0 {
		scheduler.drainBinding = 0
		scheduler.drainOnboarding = false
		return
	}
	if scheduler.drainBinding == bindingRevision {
		return
	}
	scheduler.drainBinding = bindingRevision
	scheduler.drainOnboarding = onboardingActive
}

func (scheduler *TaskScheduler) Register(registration TaskRegistration) error {
	if scheduler == nil {
		return fmt.Errorf("task scheduler is nil")
	}
	definition := cloneTaskDefinition(registration.Definition)
	if definition.TaskID == "" {
		return fmt.Errorf("task ID is required")
	}
	if definition.TaskGroup == "" {
		return fmt.Errorf("task %s has no group", definition.TaskID)
	}
	if registration.Reconcile == nil {
		return fmt.Errorf("task %s has no reconcile callback", definition.TaskID)
	}
	if registration.Step == nil {
		return fmt.Errorf("task %s has no step callback", definition.TaskID)
	}
	if definition.WatchdogTimeout > 0 && registration.Recover == nil {
		return fmt.Errorf("task %s enables watchdog without a recovery callback", definition.TaskID)
	}
	for _, kind := range definition.RequiredLeases {
		if !knownLeaseKind(kind) {
			return fmt.Errorf("task %s has invalid lease kind %q", definition.TaskID, kind)
		}
	}
	if definition.RequiredActivityType != ActivityNone && !knownActivityType(definition.RequiredActivityType) {
		return fmt.Errorf("task %s has invalid activity type %q", definition.TaskID,
			definition.RequiredActivityType)
	}
	if _, exists := scheduler.registrations[definition.TaskID]; exists {
		return fmt.Errorf("task %s is already registered", definition.TaskID)
	}

	registration.Definition = definition
	scheduler.registrations[definition.TaskID] = registration
	scheduler.orderIndex[definition.TaskID] = len(scheduler.order)
	scheduler.order = append(scheduler.order, definition.TaskID)
	scheduler.stepCounts[definition.TaskID] = new(atomic.Uint64)
	scheduler.states[definition.TaskID] = TaskRuntimeState{
		TaskID:               definition.TaskID,
		TaskGroup:            definition.TaskGroup,
		Priority:             definition.Priority,
		Status:               TaskStatusWaitingData,
		TriggerReason:        "registered",
		RequiredSnapshots:    definition.RequiredSnapshots,
		Dependencies:         definition.Dependencies,
		RequiredLeases:       definition.RequiredLeases,
		TeamPurpose:          definition.TeamPurpose,
		RequiredActivityType: definition.RequiredActivityType,
		SafeZoneRequired:     definition.SafeZoneRequired,
		EventConflictPolicy:  definition.EventConflictPolicy,
		BlockReason:          "snapshot_not_reconciled",
	}
	scheduler.priorityOrder = nil
	scheduler.priorityDirty = true
	scheduler.graphErr = fmt.Errorf("task graph not validated")
	return nil
}

// ValidateGraph rejects missing dependencies and dependency cycles after all
// registrations have been added. RunOne fails closed while this error is set.
func (scheduler *TaskScheduler) ValidateGraph() error {
	if scheduler == nil {
		return fmt.Errorf("task scheduler is nil")
	}
	const (
		graphVisiting uint8 = iota + 1
		graphVisited
	)
	marks := make(map[TaskID]uint8, len(scheduler.order))
	path := make([]TaskID, 0, len(scheduler.order))
	var visit func(TaskID) error
	visit = func(id TaskID) error {
		switch marks[id] {
		case graphVisited:
			return nil
		case graphVisiting:
			start := 0
			for index, current := range path {
				if current == id {
					start = index
					break
				}
			}
			cycle := append(append([]TaskID(nil), path[start:]...), id)
			parts := make([]string, len(cycle))
			for index, taskID := range cycle {
				parts[index] = string(taskID)
			}
			return fmt.Errorf("dependency cycle: %s", strings.Join(parts, " -> "))
		}

		registration, exists := scheduler.registrations[id]
		if !exists {
			return fmt.Errorf("task %s is not registered", id)
		}
		marks[id] = graphVisiting
		path = append(path, id)
		for _, dependency := range registration.Definition.Dependencies {
			if _, exists := scheduler.registrations[dependency]; !exists {
				return fmt.Errorf("task %s depends on unregistered task %s", id, dependency)
			}
			if err := visit(dependency); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		marks[id] = graphVisited
		return nil
	}

	for _, id := range scheduler.order {
		if err := visit(id); err != nil {
			scheduler.graphErr = err
			return err
		}
	}
	scheduler.rebuildPriorityOrder()
	scheduler.graphErr = nil
	return nil
}

func (scheduler *TaskScheduler) rebuildPriorityOrder() {
	scheduler.priorityOrder = append(scheduler.priorityOrder[:0], scheduler.order...)
	sort.SliceStable(scheduler.priorityOrder, func(left, right int) bool {
		leftState := scheduler.states[scheduler.priorityOrder[left]]
		rightState := scheduler.states[scheduler.priorityOrder[right]]
		if leftState.Priority != rightState.Priority {
			return leftState.Priority > rightState.Priority
		}
		return scheduler.orderIndex[scheduler.priorityOrder[left]] <
			scheduler.orderIndex[scheduler.priorityOrder[right]]
	})
	scheduler.priorityDirty = false
}

// GraphOK reports whether the complete registered task graph passed validation.
func (scheduler *TaskScheduler) GraphOK() bool {
	return scheduler != nil && scheduler.graphErr == nil
}

// SetLifecycleBlocked closes action and movement lanes immediately on death or
// revive while preserving item/dialog receipts that may already be committed.
func (scheduler *TaskScheduler) SetLifecycleBlocked(blocked bool) {
	if scheduler == nil || scheduler.lifecycleBlocked == blocked {
		return
	}
	scheduler.lifecycleBlocked = blocked
	if !blocked {
		return
	}
	scheduler.setLease(LeaseAction, TaskLease{})
	scheduler.setLease(LeaseMovement, TaskLease{})
	for _, id := range scheduler.order {
		state := cloneTaskRuntimeState(scheduler.states[id])
		scheduler.syncTaskLeases(&state)
		scheduler.states[id] = state
	}
}

func (scheduler *TaskScheduler) LifecycleBlocked() bool {
	return scheduler != nil && scheduler.lifecycleBlocked
}

// Reconcile updates every task from the same authoritative snapshot. Callbacks
// must be observational; packet emission belongs only in Step.
func (scheduler *TaskScheduler) Reconcile(snapshot TaskSnapshotView, now time.Time) {
	if scheduler == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}

	generation := uint64(0)
	if snapshot != nil {
		generation = snapshot.SnapshotGeneration()
	}
	scheduler.releaseStaleGeneration(generation)
	generationKnown := snapshot != nil && generation != 0

	oldStates := scheduler.oldStateScratch[:0]
	if cap(oldStates) < len(scheduler.order) {
		oldStates = make([]TaskRuntimeState, len(scheduler.order))
	} else {
		oldStates = oldStates[:len(scheduler.order)]
	}
	var watchdogTimedOut map[TaskID]bool
	for index, id := range scheduler.order {
		registration := scheduler.registrations[id]
		oldState := scheduler.states[id]
		oldStates[index] = oldState
		state := cloneTaskRuntimeState(oldState)
		state.TaskID = registration.Definition.TaskID
		state.TaskGroup = registration.Definition.TaskGroup
		state.Priority = registration.Definition.Priority
		state.RequiredSnapshots = registration.Definition.RequiredSnapshots
		state.Dependencies = registration.Definition.Dependencies
		state.RequiredLeases = registration.Definition.RequiredLeases
		state.TeamPurpose = registration.Definition.TeamPurpose
		state.RequiredActivityType = registration.Definition.RequiredActivityType
		state.SafeZoneRequired = registration.Definition.SafeZoneRequired
		state.EventConflictPolicy = registration.Definition.EventConflictPolicy
		generationInvalidated := generationKnown && generation != state.Generation && state.Generation != 0
		// A new session snapshot is already the authoritative recovery boundary.
		// Fence the old operation below instead of letting its watchdog request a
		// redundant reconnect from the freshly established session.
		if elapsed, expired := taskWatchdogExpired(registration.Definition, oldState, now); !generationInvalidated && expired {
			recovery, recovered := callTaskRecover(registration.Recover, TaskRecoveryContext{
				Now: now, State: scheduler.callbackState(oldState),
				Timeout: registration.Definition.WatchdogTimeout,
			})
			switch {
			case recovered && recovery.Action == TaskRecoveryRetry:
				scheduler.releaseOwner(id)
				state.Status = TaskStatusFailedRetryable
				state.TriggerReason = "watchdog_timeout"
				state.BlockReason = "in_flight_wait_overdue"
				state.PendingOperation = ""
				state.Receipt = ""
				state.Result = "watchdog_recovery"
				state.NextEligibleAt = time.Time{}
				state.RequiredLeases = registration.Definition.RequiredLeases
			case recovered && recovery.Action == TaskRecoveryReconnect:
				// Keep operation identity and ownership until the connection closes.
				state.Status = TaskStatusFailedSafe
				state.TriggerReason = "watchdog_session_recovery"
				state.BlockReason = recovery.Detail
				state.Result = "session_reconnect"
			default:
				// A failed callback must not release leases or blindly retry a mutation.
				state.Status = TaskStatusFailedSafe
				state.TriggerReason = "watchdog_recovery_panic"
				state.BlockReason = recovery.Detail
				state.Result = "failed_safe"
			}
			state.WaitingSince = time.Time{}
			if watchdogTimedOut == nil {
				watchdogTimedOut = make(map[TaskID]bool)
			}
			watchdogTimedOut[id] = true
			if scheduler.log != nil {
				scheduler.log.Event("TASK_WATCHDOG_TIMEOUT",
					"task_id", id, "status", oldState.Status,
					"generation", oldState.Generation,
					"waiting_since", formatTaskTime(oldState.WaitingSince),
					"elapsed_seconds", int(elapsed.Seconds()),
					"timeout_seconds", int(registration.Definition.WatchdogTimeout.Seconds()),
					"pending_operation", oldState.PendingOperation,
					"receipt", oldState.Receipt,
					"result", oldState.Result,
					"lease_owner", taskLeaseSummary(oldState),
					"recovery_action", recovery.Action, "recovery_detail", recovery.Detail)
			}
			scheduler.states[id] = cloneTaskRuntimeState(state)
			scheduler.notifyFatalTransition(oldState, state)
			continue
		}

		if generationKnown && generation != state.Generation {
			if generationInvalidated {
				scheduler.releaseOwner(id)
				state.ActivityBinding = ActivityBinding{}
				state.PendingOperation = ""
				state.Receipt = ""
				state.NextEligibleAt = time.Time{}
				state.SnapshotRevision = 0
				state.RetryCount = 0
			}
			state.Generation = generation
		}

		switch {
		case generationInvalidated:
			state.Status = TaskStatusFailedSafe
			state.TriggerReason = "generation_changed"
			state.BlockReason = "pending_operation_invalidated"
			state.Result = "failed_safe"
		case taskPanicFailureLatched(oldState) && oldState.Generation == state.Generation:
			state = oldState
		case snapshot == nil:
			state.Status = TaskStatusWaitingData
			state.TriggerReason = "scheduler_policy"
			state.BlockReason = "snapshot_unavailable"
			state.SnapshotRevision = 0
		case reuseCadencedTaskState(registration.Definition, state, snapshot, now):
			// Keep the last authoritative decision until its cadence expires. A
			// relevant snapshot revision change bypasses this cache immediately.
		default:
			contextState := scheduler.callbackState(state)
			if oldState.Status == TaskStatusWaitingReceipt &&
				oldState.PendingOperation != "" && oldState.RequiredLeases != nil {
				// Retained leases are part of an in-flight receipt workflow. Keep
				// them visible to reconciliation without changing the definition's
				// default lease set for a new READY run.
				contextState.RequiredLeases = cloneLeaseKinds(oldState.RequiredLeases)
			}
			evaluation := callTaskReconcile(registration.Reconcile, TaskContext{
				Now: now, Snapshot: snapshot, State: contextState,
			})
			state = applyTaskEvaluation(state, evaluation)
			if evaluation.NextEligibleAt.IsZero() &&
				(oldState.Status == TaskStatusCooldown || oldState.Status == TaskStatusFailedRetryable) &&
				oldState.NextEligibleAt.After(now) {
				state.NextEligibleAt = oldState.NextEligibleAt
			}
			if state.Status == "" {
				state.Status = TaskStatusParked
				state.BlockReason = "reconcile_returned_empty_status"
				state.TriggerReason = "scheduler_validation"
			}
			state.SnapshotRevision = taskRecheckRevision(snapshot, registration.Definition)
			applyTaskRecheckCadence(registration.Definition, &state, now)
		}
		scheduler.states[id] = cloneTaskRuntimeState(state)
	}

	// Finalize snapshot, event, safe-zone, and cooldown gates for every task
	// before evaluating cross-task dependencies.
	for index, id := range scheduler.order {
		oldState := oldStates[index]
		state := cloneTaskRuntimeState(scheduler.states[id])
		normalizeTaskOutcome(oldState, &state, now,
			scheduler.character+":"+string(state.TaskID))
		if state.RequiredActivityType != ActivityNone && !state.ActivityBinding.Complete() &&
			oldState.PendingOperation == "" && oldState.Status != TaskStatusWaitingReceipt {
			if activityState, ok := activityStateFromSnapshot(snapshot); ok && activityState.Known &&
				activityState.Binding.Complete() && activityState.Binding.Type == state.RequiredActivityType {
				state.ActivityBinding = activityState.Binding
			}
		}
		if state.Status != TaskStatusFailedSafe && !watchdogTimedOut[id] {
			if status, reason, blocked := scheduler.blockedBySchedulerPolicy(oldState, state, snapshot, now); blocked {
				if status == TaskStatusWaitingReceipt && oldState.PendingOperation != "" {
					state.PendingOperation = oldState.PendingOperation
					state.Receipt = oldState.Receipt
					state.RequiredLeases = cloneLeaseKinds(oldState.RequiredLeases)
					state.NextEligibleAt = oldState.NextEligibleAt
				}
				state.Status = status
				state.BlockReason = reason
				state.TriggerReason = "scheduler_policy"
			}
		}
		scheduler.states[id] = cloneTaskRuntimeState(state)
	}

	// All dependency states are now final for this snapshot, so registration
	// order cannot affect whether a READY task is eligible.
	for index, id := range scheduler.order {
		oldState := oldStates[index]
		state := cloneTaskRuntimeState(scheduler.states[id])
		if state.Status == TaskStatusReady {
			if reason, blocked := scheduler.blockedByDependencies(state); blocked {
				state.Status = TaskStatusParked
				state.BlockReason = reason
				state.TriggerReason = "scheduler_policy"
			}
		}
		scheduler.finishReconcile(oldState, state, now)
	}
	for index := range oldStates {
		oldStates[index] = TaskRuntimeState{}
	}
	scheduler.oldStateScratch = oldStates[:0]
}

// RunOne reconciles the latest snapshot, selects the highest-priority READY
// task whose leases can be acquired, and executes exactly one finite step.
func (scheduler *TaskScheduler) RunOne(snapshot TaskSnapshotView, now time.Time) (TaskID, bool) {
	if scheduler == nil || scheduler.graphErr != nil {
		return "", false
	}
	if now.IsZero() {
		now = time.Now()
	}
	scheduler.Reconcile(snapshot, now)
	return scheduler.runOneReconciled(snapshot, now, false)
}

// RunOnePrepared selects and steps a task after the caller has already called
// Reconcile with the same snapshot and time. This avoids a duplicate full task
// graph reconciliation in the main bot tick, while RunOne remains safe for
// standalone callers.
func (scheduler *TaskScheduler) RunOnePrepared(snapshot TaskSnapshotView, now time.Time) (TaskID, bool) {
	return scheduler.runOnePrepared(snapshot, now, false)
}

// RunOnePreparedBlockNewItems keeps already-issued item receipts and all
// non-item tasks moving, while preventing a fresh item mutation from starting
// before the mandatory skill planner has obtained its authoritative snapshot.
func (scheduler *TaskScheduler) RunOnePreparedBlockNewItems(snapshot TaskSnapshotView, now time.Time) (TaskID, bool) {
	return scheduler.runOnePrepared(snapshot, now, true)
}

func (scheduler *TaskScheduler) runOnePrepared(snapshot TaskSnapshotView, now time.Time,
	blockNewItems bool) (TaskID, bool) {
	if scheduler == nil || scheduler.graphErr != nil {
		return "", false
	}
	if now.IsZero() {
		now = time.Now()
	}
	return scheduler.runOneReconciled(snapshot, now, blockNewItems)
}

func (scheduler *TaskScheduler) runOneReconciled(snapshot TaskSnapshotView, now time.Time,
	blockNewItems bool) (TaskID, bool) {

	candidates := scheduler.readyTasks(now)
	for _, id := range candidates {
		state := cloneTaskRuntimeState(scheduler.states[id])
		if blockNewItems && state.Status == TaskStatusReady &&
			hasLeaseKind(state.RequiredLeases, LeaseItem) {
			continue
		}
		acquired, _ := scheduler.acquireLeases(
			id, state.Generation, state.RequiredLeases, now,
		)
		if !acquired {
			continue
		}

		preStepState := cloneTaskRuntimeState(state)
		state.Status = TaskStatusRunning
		state.TriggerReason = "selected"
		state.BlockReason = ""
		state.LastAttemptAt = now
		scheduler.syncTaskLeases(&state)
		stepLeases := taskLeaseSummary(state)
		scheduler.states[id] = cloneTaskRuntimeState(state)
		finishLogScope := func() {}
		if scopedLog, ok := scheduler.log.(taskScopeLogger); ok {
			finishLogScope = scopedLog.BeginTaskScope(string(id), state.Generation)
		}
		defer finishLogScope()

		registration := scheduler.registrations[id]
		scheduler.stepCounts[id].Add(1)
		result := callTaskStep(registration.Step, TaskStepContext{
			TaskContext: TaskContext{
				Now: now, Snapshot: snapshot, State: scheduler.callbackState(state),
			},
			Leases: scheduler.leases,
		})

		oldState := cloneTaskRuntimeState(state)
		state = applyTaskStepResult(state, result)
		if state.Status == TaskStatusWaitingReceipt && result.RetainLeases != nil {
			if !sameLeaseKinds(state.RequiredLeases, result.RetainLeases) {
				state.RequiredLeases = cloneLeaseKinds(result.RetainLeases)
			}
		}
		if state.Status == "" || state.Status == TaskStatusRunning {
			state.Status = TaskStatusReady
			if state.TriggerReason == "" {
				state.TriggerReason = "bounded_step_complete"
			}
		}
		applyTaskRecheckCadence(registration.Definition, &state, now)
		normalizeTaskOutcome(oldState, &state, now,
			scheduler.character+":"+string(state.TaskID))

		retain := result.RetainLeases
		if state.Status == TaskStatusWaitingSnapshot {
			retain = state.RequiredLeases
		} else if state.Status != TaskStatusWaitingReceipt {
			retain = nil
		}
		scheduler.releaseExcept(id, retain)
		scheduler.syncTaskLeases(&state)
		updateTaskWaitingSince(preStepState, &state, now)
		scheduler.states[id] = cloneTaskRuntimeState(state)
		// RUNNING remains an internal state and a sampling signal, but one bounded
		// step now emits only its externally useful pre-step -> outcome transition.
		scheduler.logTransition(preStepState, state, now)
		scheduler.notifyFatalTransition(preStepState, state)
		if scheduler.log != nil && taskStepOutcomeWorthLogging(preStepState, state) {
			scheduler.log.Event("TASK_STEP_OUTCOME",
				"task_id", id,
				"generation", state.Generation,
				"old_status", preStepState.Status,
				"new_status", state.Status,
				"trigger_reason", state.TriggerReason,
				"block_reason", state.BlockReason,
				"executed_with_leases", stepLeases,
				"retained_leases", taskLeaseSummary(state),
				"pending_operation", state.PendingOperation,
				"receipt", state.Receipt,
				"result", state.Result,
				"next_eligible_at", formatTaskTime(state.NextEligibleAt))
		}
		return id, true
	}
	return "", false
}

func hasLeaseKind(kinds []LeaseKind, want LeaseKind) bool {
	for _, kind := range kinds {
		if kind == want {
			return true
		}
	}
	return false
}

// TakeStepStats returns the completed window and resets every task bucket.
func (scheduler *TaskScheduler) TakeStepStats() (uint64, string) {
	if scheduler == nil {
		return 0, ""
	}
	type taskCount struct {
		id    TaskID
		count uint64
	}
	counts := make([]taskCount, 0, len(scheduler.order))
	var total uint64
	for _, id := range scheduler.order {
		counter := scheduler.stepCounts[id]
		if counter == nil {
			continue
		}
		count := counter.Swap(0)
		total += count
		if count > 0 {
			counts = append(counts, taskCount{id: id, count: count})
		}
	}
	sort.Slice(counts, func(left, right int) bool {
		if counts[left].count != counts[right].count {
			return counts[left].count > counts[right].count
		}
		return counts[left].id < counts[right].id
	})
	if len(counts) > 3 {
		counts = counts[:3]
	}
	var top strings.Builder
	for index, count := range counts {
		if index > 0 {
			top.WriteByte(',')
		}
		fmt.Fprintf(&top, "%s:%d", count.id, count.count)
	}
	return total, top.String()
}

func (scheduler *TaskScheduler) States() []TaskRuntimeState {
	if scheduler == nil {
		return nil
	}
	states := make([]TaskRuntimeState, 0, len(scheduler.order))
	for _, id := range scheduler.order {
		states = append(states, cloneTaskRuntimeStateForBoundary(scheduler.states[id]))
	}
	return states
}

func (scheduler *TaskScheduler) State(id TaskID) (TaskRuntimeState, bool) {
	if scheduler == nil {
		return TaskRuntimeState{}, false
	}
	state, exists := scheduler.states[id]
	return cloneTaskRuntimeStateForBoundary(state), exists
}

func (scheduler *TaskScheduler) Leases() SchedulerState {
	if scheduler == nil {
		return SchedulerState{}
	}
	return scheduler.leases
}

// HasPendingLease reports whether the last reconciliation found a task that
// needs a lease and can become active. It lets the standalone SkillPlanner
// yield before the scheduler starts a newly eligible item workflow.
func (scheduler *TaskScheduler) HasPendingLease(kind LeaseKind) bool {
	if scheduler == nil {
		return false
	}
	for _, id := range scheduler.order {
		state := scheduler.states[id]
		if state.Status != TaskStatusReady && state.Status != TaskStatusWaitingSnapshot &&
			state.Status != TaskStatusWaitingReceipt &&
			state.Status != TaskStatusRunning {
			continue
		}
		for _, required := range state.RequiredLeases {
			if required == kind {
				return true
			}
		}
	}
	return false
}

func (scheduler *TaskScheduler) finishReconcile(oldState, state TaskRuntimeState, now time.Time) {
	if oldState.Priority != state.Priority {
		scheduler.priorityDirty = true
	}
	if state.Status == TaskStatusWaitingReceipt || state.Status == TaskStatusWaitingSnapshot {
		scheduler.releaseExcept(state.TaskID, state.RequiredLeases)
	} else if state.PendingOperation != "" && state.TriggerReason == "scheduler_policy" &&
		(state.Status == TaskStatusParked || state.Status == TaskStatusWaitingData) {
		// Pause the workflow outside its safety gates, but keep transactional
		// lanes so another item/dialog workflow cannot enter before reconciliation.
		scheduler.releaseExcept(state.TaskID, retainedTransactionLeases(oldState.RequiredLeases))
	} else if !taskStatusMayHoldLeases(state.Status) {
		scheduler.releaseOwner(state.TaskID)
	}
	scheduler.syncTaskLeases(&state)
	updateTaskWaitingSince(oldState, &state, now)
	scheduler.states[state.TaskID] = cloneTaskRuntimeState(state)
	scheduler.logTransition(oldState, state, now)
	scheduler.notifyFatalTransition(oldState, state)
}

func (scheduler *TaskScheduler) notifyFatalTransition(oldState, state TaskRuntimeState) {
	if scheduler == nil || scheduler.fatalHandler == nil || !taskFatalSessionFailure(state) ||
		(oldState.Status == state.Status && oldState.TriggerReason == state.TriggerReason &&
			oldState.BlockReason == state.BlockReason) {
		return
	}
	scheduler.fatalHandler(state.TaskID, scheduler.callbackState(state))
}

func taskFatalSessionFailure(state TaskRuntimeState) bool {
	return taskCallbackPanicFailure(state) || state.Status == TaskStatusFailedSafe &&
		state.TriggerReason == "watchdog_session_recovery"
}

func retainedTransactionLeases(leases []LeaseKind) []LeaseKind {
	retained := make([]LeaseKind, 0, 2)
	for _, lease := range leases {
		if lease == LeaseItem || lease == LeaseDialog {
			retained = append(retained, lease)
		}
	}
	return retained
}

func preserveReceiptPolicyBlock(oldState TaskRuntimeState, reason string) (TaskStatus, string, bool) {
	if oldState.Status != TaskStatusWaitingReceipt || oldState.PendingOperation == "" {
		return "", "", false
	}
	return TaskStatusWaitingReceipt, reason, true
}

func (scheduler *TaskScheduler) blockedBySchedulerPolicy(oldState, state TaskRuntimeState,
	snapshot TaskSnapshotView, now time.Time) (TaskStatus, string, bool) {

	if snapshot == nil {
		if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "snapshot_unavailable_during_receipt"); preserved {
			return status, reason, true
		}
		return TaskStatusWaitingData, "snapshot_unavailable", true
	}
	for _, kind := range state.RequiredSnapshots {
		if !snapshot.SnapshotKnown(kind) {
			if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "snapshot_unknown_during_receipt:"+string(kind)); preserved {
				return status, reason, true
			}
			return TaskStatusWaitingData, "snapshot_unknown:" + string(kind), true
		}
	}
	if scheduler.lifecycleBlocked && state.Status == TaskStatusReady && hasLifecycleGatedLease(state.RequiredLeases) {
		return TaskStatusParked, "lifecycle_action_gate", true
	}
	if state.Status == TaskStatusFailedRetryable {
		if !state.NextEligibleAt.IsZero() && now.Before(state.NextEligibleAt) {
			return TaskStatusCooldown, "next_eligible_at", true
		}
		return "", "", false
	}
	// WAITING_RECEIPT tasks are stepped again when their poll deadline arrives,
	// so runtime safety gates must remain active for the whole workflow, not
	// only for its first READY step.
	if state.Status != TaskStatusReady && state.Status != TaskStatusWaitingSnapshot &&
		state.Status != TaskStatusWaitingReceipt {
		return "", "", false
	}
	if registration, exists := scheduler.registrations[state.TaskID]; exists &&
		registration.Definition.ConflictsWithItemWorkflow {
		itemLease := scheduler.leases.ItemLease
		if itemLease.Held() && itemLease.Owner != state.TaskID {
			return TaskStatusParked, "item_workflow_owned_by:" + string(itemLease.Owner), true
		}
	}
	for _, kind := range state.RequiredLeases {
		if !knownLeaseKind(kind) {
			return TaskStatusFailedSafe, "invalid_lease_kind:" + string(kind), true
		}
	}
	if state.SafeZoneRequired {
		safe, known := snapshot.SafeZoneState()
		if !known {
			if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "safe_zone_unknown_during_receipt"); preserved {
				return status, reason, true
			}
			return TaskStatusWaitingData, "safe_zone_unknown", true
		}
		if !safe {
			return TaskStatusParked, "safe_zone_required", true
		}
	}
	activityState, activityProvider := activityStateFromSnapshot(snapshot)
	if state.RequiredActivityType != ActivityNone {
		if !activityProvider || !activityState.Known {
			if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "activity_binding_unknown_during_receipt"); preserved {
				return status, reason, true
			}
			return TaskStatusWaitingData, "activity_binding_unknown", true
		}
		if activityState.Binding.Type != state.RequiredActivityType {
			return TaskStatusParked, "activity_type_mismatch", true
		}
		if !activityState.Binding.Complete() {
			if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "activity_binding_incomplete_during_receipt"); preserved {
				return status, reason, true
			}
			return TaskStatusWaitingData, "activity_binding_incomplete", true
		}
		if !state.ActivityBinding.Complete() {
			if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "task_activity_binding_unknown_during_receipt"); preserved {
				return status, reason, true
			}
			return TaskStatusWaitingData, "task_activity_binding_unknown", true
		}
		if !state.ActivityBinding.SameRun(activityState.Binding) {
			return TaskStatusParked, "activity_run_mismatch", true
		}
		if state.ActivityBinding.ParticipationRevision != activityState.Binding.ParticipationRevision {
			return TaskStatusParked, "activity_participation_mismatch", true
		}
	}
	if state.EventConflictPolicy != EventConflictAllow && state.EventConflictPolicy != "" {
		if activityProvider {
			if !activityState.Known {
				if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "activity_gate_unknown_during_receipt"); preserved {
					return status, reason, true
				}
				return TaskStatusWaitingData, "activity_gate_unknown", true
			}
			drainingTransaction := oldState.PendingOperation != "" &&
				(hasLeaseKind(oldState.HeldLeases, LeaseItem) ||
					hasLeaseKind(oldState.HeldLeases, LeaseDialog))
			switch state.EventConflictPolicy {
			case EventConflictParkWhenActive:
				drainingCommittedWork := oldState.Status == TaskStatusWaitingReceipt ||
					oldState.PendingOperation != "" || len(oldState.HeldLeases) != 0
				drainingOnboarding := state.TaskGroup == TaskGroupOnboarding && scheduler.drainOnboarding
				if activityState.Gate == ActivityGatePreEventDrain &&
					state.Status == TaskStatusReady && !drainingCommittedWork && !drainingOnboarding {
					// Receipt/operation waits keep their semantic status and may drain.
					// A fresh READY task must not extend the no-start barrier. Onboarding
					// is the bounded exception because ReserveReady explicitly waits for
					// its already-active controller to finish.
					return TaskStatusParked, "activity_drain_no_new_work", true
				}
				if !activityState.Normal() && activityState.Gate != ActivityGatePreEventDrain &&
					!drainingTransaction {
					return TaskStatusParked, "activity_gate:" + string(activityState.Gate), true
				}
			case EventConflictRequireActive:
				if !activityState.Binding.Complete() || !activityGateOwnsRun(activityState.Gate) {
					return TaskStatusParked, "activity_not_owned", true
				}
			}
		} else {
			// Compatibility for external snapshots that have not adopted the
			// role-local Phase 7 contract yet.
			active, known := snapshot.EventWindowState()
			switch state.EventConflictPolicy {
			case EventConflictParkWhenActive:
				if !known {
					if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "event_window_unknown_during_receipt"); preserved {
						return status, reason, true
					}
					return TaskStatusWaitingData, "event_window_unknown", true
				}
				if active {
					return TaskStatusParked, "event_window_active", true
				}
			case EventConflictRequireActive:
				if !known {
					if status, reason, preserved := preserveReceiptPolicyBlock(oldState, "event_window_unknown_during_receipt"); preserved {
						return status, reason, true
					}
					return TaskStatusWaitingData, "event_window_unknown", true
				}
				if !active {
					return TaskStatusParked, "event_window_inactive", true
				}
			}
		}
	}
	// Receipt waits keep their semantic state (and any explicitly retained
	// leases) between polls. readyTasks already suppresses the next Step until
	// NextEligibleAt; converting the wait to COOLDOWN here would release its
	// leases and can cancel an in-flight movement before the next poll.
	if state.Status != TaskStatusWaitingReceipt && state.Status != TaskStatusWaitingSnapshot &&
		!state.NextEligibleAt.IsZero() && now.Before(state.NextEligibleAt) {
		return TaskStatusCooldown, "next_eligible_at", true
	}
	return "", "", false
}

func (scheduler *TaskScheduler) blockedByDependencies(state TaskRuntimeState) (string, bool) {
	for _, dependency := range state.Dependencies {
		dependencyState, exists := scheduler.states[dependency]
		if !exists {
			return "dependency_unregistered:" + string(dependency), true
		}
		if !taskDependencySatisfied(dependencyState.Status) {
			return "dependency_pending:" + string(dependency), true
		}
	}
	return "", false
}

func (scheduler *TaskScheduler) readyTasks(now time.Time) []TaskID {
	if scheduler.priorityDirty {
		scheduler.rebuildPriorityOrder()
	}
	ready := scheduler.readyScratch[:0]
	order := scheduler.priorityOrder
	if len(order) != len(scheduler.order) {
		order = scheduler.order
	}
	if cap(ready) < len(order) {
		ready = make([]TaskID, 0, len(order))
	}
	for start := 0; start < len(order); {
		priority := scheduler.states[order[start]].Priority
		end := start + 1
		for end < len(order) && scheduler.states[order[end]].Priority == priority {
			end++
		}
		for _, status := range [...]TaskStatus{TaskStatusReady, TaskStatusWaitingSnapshot, TaskStatusWaitingReceipt} {
			for _, id := range order[start:end] {
				state := scheduler.states[id]
				if state.Status != status ||
					scheduler.lifecycleBlocked && hasLifecycleGatedLease(state.RequiredLeases) ||
					!state.NextEligibleAt.IsZero() && now.Before(state.NextEligibleAt) {
					continue
				}
				ready = append(ready, id)
			}
		}
		start = end
	}
	scheduler.readyScratch = ready
	return ready
}

func (scheduler *TaskScheduler) acquireLeases(owner TaskID, generation uint64,
	kinds []LeaseKind, now time.Time) (bool, TaskID) {
	if scheduler.lifecycleBlocked && hasLifecycleGatedLease(kinds) {
		return false, ""
	}

	uniqueKinds := uniqueLeaseKinds(kinds)
	var preemptOwners [4]TaskID
	preemptCount := 0
	for _, kind := range uniqueKinds {
		lease := scheduler.leases.Lease(kind)
		if !lease.Held() || lease.Owner == owner {
			continue
		}
		if scheduler.canPreempt(owner, lease.Owner) {
			seen := false
			for index := 0; index < preemptCount; index++ {
				if preemptOwners[index] == lease.Owner {
					seen = true
					break
				}
			}
			if !seen && preemptCount < len(preemptOwners) {
				preemptOwners[preemptCount] = lease.Owner
				preemptCount++
			}
			continue
		}
		return false, lease.Owner
	}

	// Do not preempt any holder until every requested lease is known to be
	// acquirable; otherwise a failed multi-lease request would partially mutate
	// scheduler ownership.
	for index := 0; index < preemptCount; index++ {
		scheduler.preemptOwner(preemptOwners[index], owner, now)
	}
	for _, kind := range uniqueKinds {
		lease := scheduler.leases.Lease(kind)
		if lease.Held() && lease.Owner == owner && lease.Generation == generation {
			continue
		}
		scheduler.leases.Epoch++
		scheduler.setLease(kind, TaskLease{
			Kind: kind, Owner: owner, AcquiredAt: now,
			Generation: generation, Epoch: scheduler.leases.Epoch,
		})
	}
	return true, ""
}

func hasLifecycleGatedLease(kinds []LeaseKind) bool {
	for _, kind := range kinds {
		if kind == LeaseAction || kind == LeaseMovement {
			return true
		}
	}
	return false
}

func (scheduler *TaskScheduler) canPreempt(candidate, holder TaskID) bool {
	candidateState, candidateExists := scheduler.states[candidate]
	holderState, holderExists := scheduler.states[holder]
	if !candidateExists || !holderExists || candidateState.Priority <= holderState.Priority {
		return false
	}
	if holderState.Status == TaskStatusRunning || holderState.Status == TaskStatusFailedSafe {
		return false
	}
	if holderState.Status == TaskStatusWaitingReceipt {
		// Item and dialog receipts are atomic. Pure movement/action waits are
		// interruptible so event or organization work can take ownership.
		return scheduler.leases.ItemLease.Owner != holder &&
			scheduler.leases.DialogLease.Owner != holder
	}
	if holderState.Status == TaskStatusWaitingSnapshot {
		return scheduler.leases.ItemLease.Owner != holder &&
			scheduler.leases.DialogLease.Owner != holder
	}
	if holderState.PendingOperation != "" &&
		(scheduler.leases.ItemLease.Owner == holder || scheduler.leases.DialogLease.Owner == holder) {
		return false
	}
	return true
}

func (scheduler *TaskScheduler) releaseOwner(owner TaskID) {
	if scheduler == nil || owner == "" {
		return
	}
	released := false
	for _, kind := range []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog} {
		lease := scheduler.leases.Lease(kind)
		if lease.Owner == owner {
			scheduler.setLease(kind, TaskLease{})
			released = true
		}
	}
	if released {
		if state, exists := scheduler.states[owner]; exists {
			scheduler.syncTaskLeases(&state)
			scheduler.states[owner] = cloneTaskRuntimeState(state)
		}
	}
}

// cancelTask releases every local lease and clears an interruptible task. It
// does not revoke an already-sent server mutation, so callers must tolerate a
// late receipt after the higher-level owner takes over.
func (scheduler *TaskScheduler) cancelTask(id TaskID, now time.Time, reason string) bool {
	if scheduler == nil || id == "" {
		return false
	}
	oldState, exists := scheduler.states[id]
	if !exists {
		return false
	}
	oldState = cloneTaskRuntimeState(oldState)
	active := oldState.PendingOperation != "" || taskStatusMayHoldLeases(oldState.Status)
	for _, lease := range []TaskLease{
		scheduler.leases.ActionLease,
		scheduler.leases.MovementLease,
		scheduler.leases.ItemLease,
		scheduler.leases.DialogLease,
	} {
		if lease.Owner == id {
			active = true
			break
		}
	}
	if !active {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}

	scheduler.releaseOwner(id)
	state := cloneTaskRuntimeState(scheduler.states[id])
	state.Status = TaskStatusParked
	state.TriggerReason = "cancelled"
	state.BlockReason = reason
	state.NextEligibleAt = time.Time{}
	state.PendingOperation = ""
	state.Receipt = ""
	state.Result = "cancelled"
	state.WaitingSince = time.Time{}
	if registration, registered := scheduler.registrations[id]; registered {
		state.RequiredLeases = cloneLeaseKinds(registration.Definition.RequiredLeases)
	}
	scheduler.syncTaskLeases(&state)
	scheduler.states[id] = cloneTaskRuntimeState(state)
	scheduler.logTransition(oldState, state, now)
	return true
}

func (scheduler *TaskScheduler) preemptOwner(holder, candidate TaskID, now time.Time) {
	oldState, exists := scheduler.states[holder]
	oldState = cloneTaskRuntimeState(oldState)
	scheduler.releaseOwner(holder)
	if !exists {
		return
	}
	state := cloneTaskRuntimeState(scheduler.states[holder])
	state.Status = TaskStatusParked
	state.TriggerReason = "preempted"
	state.BlockReason = "preempted_by:" + string(candidate)
	scheduler.states[holder] = cloneTaskRuntimeState(state)
	scheduler.logTransition(oldState, state, now)
}

func (scheduler *TaskScheduler) releaseExcept(owner TaskID, retained []LeaseKind) {
	var keepAction, keepMovement, keepItem, keepDialog bool
	for _, kind := range retained {
		switch kind {
		case LeaseAction:
			keepAction = true
		case LeaseMovement:
			keepMovement = true
		case LeaseItem:
			keepItem = true
		case LeaseDialog:
			keepDialog = true
		}
	}
	if lease := scheduler.leases.ActionLease; lease.Owner == owner && !keepAction {
		scheduler.setLease(LeaseAction, TaskLease{})
	}
	if lease := scheduler.leases.MovementLease; lease.Owner == owner && !keepMovement {
		scheduler.setLease(LeaseMovement, TaskLease{})
	}
	if lease := scheduler.leases.ItemLease; lease.Owner == owner && !keepItem {
		scheduler.setLease(LeaseItem, TaskLease{})
	}
	if lease := scheduler.leases.DialogLease; lease.Owner == owner && !keepDialog {
		scheduler.setLease(LeaseDialog, TaskLease{})
	}
}

func (scheduler *TaskScheduler) releaseStaleGeneration(generation uint64) {
	if scheduler == nil || generation == 0 {
		return
	}
	for _, kind := range []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog} {
		lease := scheduler.leases.Lease(kind)
		if lease.Held() && lease.Generation != generation {
			scheduler.setLease(kind, TaskLease{})
		}
	}
}

func (scheduler *TaskScheduler) setLease(kind LeaseKind, lease TaskLease) {
	previous := scheduler.leases.Lease(kind)
	if sameTaskLease(previous, lease) {
		return
	}
	switch kind {
	case LeaseAction:
		scheduler.leases.ActionLease = lease
	case LeaseMovement:
		scheduler.leases.MovementLease = lease
	case LeaseItem:
		scheduler.leases.ItemLease = lease
	case LeaseDialog:
		scheduler.leases.DialogLease = lease
	}
	if scheduler.log == nil {
		return
	}
	now := lease.AcquiredAt
	if now.IsZero() {
		now = time.Now()
	}
	action := "released"
	switch {
	case !previous.Held() && lease.Held():
		action = "acquired"
	case previous.Held() && lease.Held():
		action = "transferred"
	}
	heldMS := int64(0)
	if previous.Held() && !previous.AcquiredAt.IsZero() && now.After(previous.AcquiredAt) {
		heldMS = now.Sub(previous.AcquiredAt).Milliseconds()
	}
	scheduler.log.Event("TASK_SCHEDULER_LEASE_CHANGE",
		"lease", kind,
		"action", action,
		"old_owner", previous.Owner,
		"new_owner", lease.Owner,
		"old_generation", previous.Generation,
		"new_generation", lease.Generation,
		"old_epoch", previous.Epoch,
		"new_epoch", lease.Epoch,
		"held_ms", heldMS)
}

func (scheduler *TaskScheduler) syncTaskLeases(state *TaskRuntimeState) {
	if scheduler == nil || state == nil {
		return
	}
	state.ActionLease = TaskLease{}
	state.HeldLeases = state.HeldLeases[:0]
	for _, kind := range []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog} {
		lease := scheduler.leases.Lease(kind)
		if lease.Owner != state.TaskID {
			continue
		}
		state.HeldLeases = append(state.HeldLeases, kind)
		if kind == LeaseAction {
			state.ActionLease = lease
		}
	}
}

func (scheduler *TaskScheduler) logTransition(oldState, newState TaskRuntimeState, now time.Time) {
	if scheduler == nil || scheduler.log == nil || !significantTaskChange(oldState, newState) {
		return
	}
	scheduler.log.Event("TASK_STATE_CHANGE",
		"task_id", newState.TaskID,
		"task_group", newState.TaskGroup,
		"old_status", oldState.Status,
		"new_status", newState.Status,
		"trigger_reason", newState.TriggerReason,
		"block_reason", newState.BlockReason,
		"priority", newState.Priority,
		"snapshot_revision", newState.SnapshotRevision,
		"generation", newState.Generation,
		"team_purpose", newState.TeamPurpose,
		"activity_type", newState.RequiredActivityType,
		"activity_run_id", newState.ActivityBinding.RunID,
		"activity_epoch", newState.ActivityBinding.Epoch,
		"lease_owner", taskLeaseSummary(newState),
		"period_key", newState.PeriodKey,
		"waiting_since", formatTaskTime(newState.WaitingSince),
		"next_eligible_at", formatTaskTime(newState.NextEligibleAt),
		"pending_operation", newState.PendingOperation,
		"receipt", newState.Receipt,
		"result", newState.Result)
	if oldState.PendingOperation != newState.PendingOperation {
		action := "started"
		switch {
		case newState.PendingOperation == "":
			action = "cleared"
		case oldState.PendingOperation != "":
			action = "replaced"
		}
		scheduler.log.Event("TASK_PENDING_OPERATION_CHANGE",
			"task_id", newState.TaskID,
			"generation", newState.Generation,
			"action", action,
			"old_operation", oldState.PendingOperation,
			"pending_operation", newState.PendingOperation,
			"old_status", oldState.Status,
			"new_status", newState.Status,
			"trigger_reason", newState.TriggerReason,
			"block_reason", newState.BlockReason,
			"waiting_since", formatTaskTime(newState.WaitingSince),
			"next_eligible_at", formatTaskTime(newState.NextEligibleAt),
			"lease_owner", taskLeaseSummary(newState),
			"receipt", newState.Receipt,
			"result", newState.Result)
	}
	if oldState.Receipt != newState.Receipt {
		scheduler.log.Event("TASK_RECEIPT_STATE_CHANGE",
			"task_id", newState.TaskID,
			"generation", newState.Generation,
			"pending_operation", newState.PendingOperation,
			"old_receipt", oldState.Receipt,
			"receipt", newState.Receipt,
			"old_result", oldState.Result,
			"result", newState.Result,
			"old_status", oldState.Status,
			"new_status", newState.Status,
			"trigger_reason", newState.TriggerReason,
			"block_reason", newState.BlockReason)
	}
}

func applyTaskEvaluation(state TaskRuntimeState, evaluation TaskEvaluation) TaskRuntimeState {
	state.Status = evaluation.Status
	if evaluation.Priority != 0 {
		state.Priority = evaluation.Priority
	}
	state.TriggerReason = evaluation.TriggerReason
	state.BlockReason = evaluation.BlockReason
	if evaluation.RequiredSnapshots != nil {
		state.RequiredSnapshots = cloneSnapshotKinds(evaluation.RequiredSnapshots)
	}
	if evaluation.Dependencies != nil {
		state.Dependencies = cloneTaskIDs(evaluation.Dependencies)
	}
	if evaluation.RequiredLeases != nil && !sameLeaseKinds(state.RequiredLeases, evaluation.RequiredLeases) {
		state.RequiredLeases = cloneLeaseKinds(evaluation.RequiredLeases)
	}
	if evaluation.ActivityBinding != nil {
		state.ActivityBinding = *evaluation.ActivityBinding
	}
	state.NextEligibleAt = evaluation.NextEligibleAt
	state.PeriodKey = evaluation.PeriodKey
	state.PendingOperation = evaluation.PendingOperation
	state.Receipt = evaluation.Receipt
	state.Result = evaluation.Result
	return state
}

func (scheduler *TaskScheduler) callbackState(state TaskRuntimeState) TaskRuntimeState {
	return cloneTaskRuntimeStateForBoundary(state)
}

func applyTaskStepResult(state TaskRuntimeState, result TaskStepResult) TaskRuntimeState {
	state.Status = result.Status
	state.TriggerReason = result.TriggerReason
	state.BlockReason = result.BlockReason
	state.NextEligibleAt = result.NextEligibleAt
	state.PeriodKey = result.PeriodKey
	state.PendingOperation = result.PendingOperation
	state.Receipt = result.Receipt
	state.Result = result.Result
	return state
}

func callTaskReconcile(callback TaskReconcileFunc, context TaskContext) (evaluation TaskEvaluation) {
	defer func() {
		if recovered := recover(); recovered != nil {
			evaluation = TaskEvaluation{
				Status: TaskStatusFailedSafe, TriggerReason: "reconcile_panic",
				BlockReason: fmt.Sprintf("panic:%v", recovered), Result: "failed_safe",
			}
		}
	}()
	return callback(context)
}

func callTaskStep(callback TaskStepFunc, context TaskStepContext) (result TaskStepResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = TaskStepResult{
				Status: TaskStatusFailedSafe, TriggerReason: "step_panic",
				BlockReason: fmt.Sprintf("panic:%v", recovered), Result: "failed_safe",
			}
		}
	}()
	return callback(context)
}

func callTaskRecover(callback TaskRecoverFunc, context TaskRecoveryContext) (result TaskRecoveryResult, ok bool) {
	if callback == nil {
		return TaskRecoveryResult{Detail: "missing"}, false
	}
	ok = true
	defer func() {
		if recovered := recover(); recovered != nil {
			result = TaskRecoveryResult{Detail: fmt.Sprintf("panic:%v", recovered)}
			ok = false
		}
	}()
	result = callback(context)
	if result.Action != TaskRecoveryRetry && result.Action != TaskRecoveryReconnect {
		if result.Detail == "" {
			result.Detail = "invalid_recovery_action"
		}
		ok = false
	}
	return result, ok
}

func requiredSnapshotRevision(snapshot TaskSnapshotView, required []SnapshotKind) uint64 {
	if snapshot == nil {
		return 0
	}
	var revision uint64
	for _, kind := range required {
		revision += snapshot.SnapshotRevision(kind)
	}
	return revision
}

func taskRecheckRevision(snapshot TaskSnapshotView, definition TaskDefinition) uint64 {
	kinds := definition.RecheckSnapshots
	if len(kinds) == 0 {
		kinds = definition.RequiredSnapshots
	}
	return requiredSnapshotRevision(snapshot, kinds)
}

func reuseCadencedTaskState(definition TaskDefinition, state TaskRuntimeState,
	snapshot TaskSnapshotView, now time.Time) bool {

	if definition.RecheckInterval <= 0 || state.NextEligibleAt.IsZero() ||
		!now.Before(state.NextEligibleAt) {
		return false
	}
	if state.Status != TaskStatusNotApplicable && state.Status != TaskStatusDoneForPeriod {
		return false
	}
	return state.SnapshotRevision == taskRecheckRevision(snapshot, definition)
}

func applyTaskRecheckCadence(definition TaskDefinition, state *TaskRuntimeState, now time.Time) {
	if state == nil || definition.RecheckInterval <= 0 {
		return
	}
	if state.Status != TaskStatusNotApplicable && state.Status != TaskStatusDoneForPeriod {
		return
	}
	if state.NextEligibleAt.IsZero() || !state.NextEligibleAt.After(now) {
		state.NextEligibleAt = now.Add(definition.RecheckInterval)
	}
}

func normalizeTaskOutcome(oldState TaskRuntimeState, state *TaskRuntimeState, now time.Time,
	retrySeed string) {
	if state == nil {
		return
	}
	normalizeTaskWaitInvariant(state)
	if oldState.Status == TaskStatusRunning && state.Status != TaskStatusFailedRetryable &&
		state.Status != TaskStatusFailedSafe && !taskWatchdogWaitActive(*state) {
		state.RetryCount = 0
	}
	if state.Status == TaskStatusFailedRetryable {
		newFailure := oldState.Status != TaskStatusFailedRetryable && oldState.Status != TaskStatusCooldown
		retryElapsed := oldState.Status == TaskStatusCooldown && !oldState.NextEligibleAt.IsZero() &&
			!now.Before(oldState.NextEligibleAt)
		if newFailure || retryElapsed {
			state.RetryCount = oldState.RetryCount + 1
		} else if state.RetryCount < oldState.RetryCount {
			state.RetryCount = oldState.RetryCount
		}
		if state.NextEligibleAt.IsZero() && oldState.NextEligibleAt.After(now) {
			state.NextEligibleAt = oldState.NextEligibleAt
		}
		if state.NextEligibleAt.IsZero() || !state.NextEligibleAt.After(now) {
			state.NextEligibleAt = now.Add(defaultTaskRetryDelay(state.RetryCount, retrySeed))
		}
	}
	if state.Status == TaskStatusDoneForPeriod && oldState.Status != TaskStatusDoneForPeriod {
		if oldState.Status == TaskStatusRunning || oldState.Status == TaskStatusWaitingReceipt {
			state.LastSuccessAt = now
		}
		state.RetryCount = 0
	}
	if state.Status == TaskStatusNotApplicable {
		state.RetryCount = 0
	}
}

func taskStatusMayHoldLeases(status TaskStatus) bool {
	return status == TaskStatusRunning || status == TaskStatusWaitingReceipt ||
		status == TaskStatusWaitingSnapshot
}

func taskWatchdogWaitActive(state TaskRuntimeState) bool {
	switch state.Status {
	case TaskStatusWaitingReceipt:
		return state.PendingOperation != ""
	default:
		return false
	}
}

func normalizeTaskWaitInvariant(state *TaskRuntimeState) {
	if state == nil {
		return
	}
	switch state.Status {
	case TaskStatusWaitingReceipt:
		if state.PendingOperation == "" {
			state.Status = TaskStatusFailedSafe
			state.TriggerReason = "scheduler_invariant"
			state.BlockReason = "waiting_receipt_missing_operation"
			state.Result = "failed_safe"
		}
	case TaskStatusWaitingSnapshot:
		state.PendingOperation = ""
		state.HeldLeases = state.HeldLeases[:0]
		state.ActionLease = TaskLease{}
	case TaskStatusWaitingData, TaskStatusWaitingExternal:
		state.PendingOperation = ""
		state.RequiredLeases = []LeaseKind{}
		state.HeldLeases = state.HeldLeases[:0]
		state.ActionLease = TaskLease{}
	}
}

func taskWatchdogExpired(definition TaskDefinition, state TaskRuntimeState,
	now time.Time) (time.Duration, bool) {

	if definition.WatchdogTimeout <= 0 || state.WaitingSince.IsZero() ||
		!taskWatchdogWaitActive(state) || now.Before(state.WaitingSince) {
		return 0, false
	}
	elapsed := now.Sub(state.WaitingSince)
	return elapsed, elapsed >= definition.WatchdogTimeout
}

func updateTaskWaitingSince(oldState TaskRuntimeState, state *TaskRuntimeState, now time.Time) {
	if state == nil {
		return
	}
	sameOperation := oldState.PendingOperation != "" &&
		oldState.PendingOperation == state.PendingOperation
	if !taskWatchdogWaitActive(*state) {
		if oldState.WaitingSince.IsZero() || !sameOperation ||
			(state.Status != TaskStatusReady && state.Status != TaskStatusRunning) {
			state.WaitingSince = time.Time{}
			return
		}
		state.WaitingSince = oldState.WaitingSince
		return
	}
	progressed := oldState.WaitingSince.IsZero() || !sameOperation
	if !absoluteTravelWatchdogOperation(state.PendingOperation) {
		progressed = progressed || oldState.Receipt != state.Receipt || oldState.Result != state.Result ||
			!sameLeaseKinds(oldState.HeldLeases, state.HeldLeases)
	}
	if progressed {
		state.WaitingSince = now
		return
	}
	state.WaitingSince = oldState.WaitingSince
}

func taskDependencySatisfied(status TaskStatus) bool {
	return status == TaskStatusDoneForPeriod || status == TaskStatusNotApplicable
}

func taskPanicFailureLatched(state TaskRuntimeState) bool {
	return taskCallbackPanicFailure(state) || state.Status == TaskStatusFailedSafe &&
		state.TriggerReason == "watchdog_session_recovery"
}

func taskCallbackPanicFailure(state TaskRuntimeState) bool {
	return state.Status == TaskStatusFailedSafe &&
		(state.TriggerReason == "reconcile_panic" || state.TriggerReason == "step_panic" ||
			state.TriggerReason == "watchdog_recovery_panic")
}

func absoluteTravelWatchdogOperation(operation string) bool {
	return operation == "home_travel" || operation == "organization_travel"
}

func defaultTaskRetryDelay(attempt int, seed string) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := defaultTaskRetryBase
	for retry := 1; retry < attempt && delay < defaultTaskRetryCap; retry++ {
		if delay >= defaultTaskRetryCap/2 {
			return defaultTaskRetryCap
		}
		delay *= 2
	}
	if delay >= defaultTaskRetryCap {
		return defaultTaskRetryCap
	}
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "%s:%d", strings.ToLower(seed), attempt)
	if spread := delay / 4; spread > 0 {
		delay += time.Duration(uint64(hash.Sum32()) % uint64(spread+1))
	}
	if delay > defaultTaskRetryCap {
		return defaultTaskRetryCap
	}
	return delay
}

func uniqueLeaseKinds(kinds []LeaseKind) []LeaseKind {
	var result [4]LeaseKind
	count := 0
	for _, kind := range kinds {
		if kind == "" {
			continue
		}
		duplicate := false
		for index := 0; index < count; index++ {
			if result[index] == kind {
				duplicate = true
				break
			}
		}
		if !duplicate && count < len(result) {
			result[count] = kind
			count++
		}
	}
	return result[:count]
}

func knownLeaseKind(kind LeaseKind) bool {
	switch kind {
	case LeaseAction, LeaseMovement, LeaseItem, LeaseDialog:
		return true
	default:
		return false
	}
}

func significantTaskChange(oldState, newState TaskRuntimeState) bool {
	if oldState.Status != newState.Status ||
		oldState.BlockReason != newState.BlockReason ||
		oldState.Generation != newState.Generation {
		return true
	}
	// Snapshot revisions advance for every nearby NPC packet. Logging that
	// counter for every task turns a busy combat area into an I/O storm; the
	// state/block/receipt fields above already capture actionable transitions.
	if oldState.PendingOperation != newState.PendingOperation ||
		oldState.Receipt != newState.Receipt ||
		oldState.Result != newState.Result ||
		!oldState.ActivityBinding.SameRun(newState.ActivityBinding) ||
		oldState.ActivityBinding.ParticipationRevision != newState.ActivityBinding.ParticipationRevision ||
		!sameLeaseKinds(oldState.HeldLeases, newState.HeldLeases) {
		return true
	}
	return false
}

func taskStepOutcomeWorthLogging(oldState, newState TaskRuntimeState) bool {
	if !significantTaskChange(oldState, newState) {
		return false
	}
	if oldState.Status != newState.Status || oldState.BlockReason != newState.BlockReason ||
		oldState.Generation != newState.Generation ||
		oldState.PendingOperation != newState.PendingOperation || oldState.Receipt != newState.Receipt ||
		oldState.Result != newState.Result ||
		!oldState.ActivityBinding.SameRun(newState.ActivityBinding) ||
		oldState.ActivityBinding.ParticipationRevision != newState.ActivityBinding.ParticipationRevision {
		return true
	}
	// Lease ownership changes already have TASK_STATE_CHANGE and lease summaries.
	// Avoid writing a second full outcome line for the same scheduler edge.
	return false
}

func knownActivityType(activity ActivityType) bool {
	switch activity {
	case ActivityWorldBoss, ActivityTongKim, ActivityQin, ActivityBHD,
		ActivityTerritory, ActivitySiege:
		return true
	default:
		return false
	}
}

func activityStateFromSnapshot(snapshot TaskSnapshotView) (ActivityRuntimeState, bool) {
	view, ok := snapshot.(TaskActivitySnapshotView)
	if !ok || view == nil {
		return ActivityRuntimeState{}, false
	}
	return view.ActivityState(), true
}

func activityGateOwnsRun(gate ActivityGate) bool {
	switch gate {
	case ActivityGateEventReserved, ActivityGateEventAdmission, ActivityGateEventActive,
		ActivityGateEventClosing, ActivityGatePostEventSettle:
		return true
	default:
		return false
	}
}

func sameLeaseKinds(left, right []LeaseKind) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sameTaskLease(left, right TaskLease) bool {
	return left.Kind == right.Kind && left.Owner == right.Owner &&
		left.AcquiredAt.Equal(right.AcquiredAt) && left.Generation == right.Generation &&
		left.Epoch == right.Epoch
}

func taskLeaseSummary(state TaskRuntimeState) string {
	if len(state.HeldLeases) == 0 {
		return ""
	}
	parts := make([]string, 0, len(state.HeldLeases))
	for _, kind := range state.HeldLeases {
		parts = append(parts, string(kind)+":"+string(state.TaskID))
	}
	return strings.Join(parts, ",")
}

func formatTaskTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.RFC3339Nano)
}

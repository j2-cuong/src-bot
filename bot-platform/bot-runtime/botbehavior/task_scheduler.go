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
	defaultTaskRetryBase       = 5 * time.Second
	defaultTaskRetryCap        = 30 * time.Minute
	defaultTaskWatchdogTimeout = 90 * time.Second
	// Admin bridge receipts can remain live until the server's 300-second row
	// expiry plus a final poll/ledger margin. Keep the scheduler fence outside
	// that window so a slow receipt never creates a second mutation.
	adminTaskWatchdogTimeout        = 7 * time.Minute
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

// TaskAdmissionGate closes new task work for role-wide invariants that are not
// owned by an individual controller. In-flight operations are still drained by
// preserveInFlightPolicyWait before the gate can park their task.
type TaskAdmissionGate func(TaskID, TaskGroup) (reason string, blocked bool)

// TaskScheduler reconciles independently registered task states and executes
// at most one bounded step per RunOne call.
type TaskScheduler struct {
	character string
	log       TaskTransitionLogger

	registrations   map[TaskID]TaskRegistration
	states          map[TaskID]TaskRuntimeState
	order           []TaskID
	orderIndex      map[TaskID]int
	priorityOrder   []TaskID
	priorityDirty   bool
	readyScratch    []TaskID
	combatScratch   []TaskID
	oldStateScratch []TaskRuntimeState
	// combatLane là tập tác vụ chạy ở LÀN RIÊNG: mỗi nhịp, trước việc vặt, và
	// không tiêu suất một-task-mỗi-nhịp. Xem TaskRegistration.CombatLane.
	combatLane       map[TaskID]bool
	stepCounts       map[TaskID]*atomic.Uint64
	leases           SchedulerState
	graphErr         error
	lifecycleBlocked bool
	drainBinding     uint64
	drainOnboarding  bool
	fatalHandler     TaskFatalHandler
	admissionGate    TaskAdmissionGate

	// stalls / stallSessionSince là bộ đếm của chốt chống treo. Xem
	// task_stall_watchdog.go.
	stalls            map[TaskID]*taskStallState
	stallSessionSince time.Time

	// dependencyIdle đếm số nhịp reconcile LIÊN TIẾP mà một CẶP
	// (task, phụ thuộc) ở trạng thái phụ thuộc nằm im. Xem
	// taskDependencyDurablyIdle.
	//
	// Khoá theo CẶP chứ không theo task: một task có hai phụ thuộc cùng nằm im
	// mà chỉ có một ô đếm thì hai phụ thuộc thay nhau ghi đè ô đó, bộ đếm không
	// bao giờ tới ngưỡng, và van thoát không bao giờ mở.
	dependencyIdle map[taskDependencyIdleKey]taskDependencyIdleWatch
}

type taskDependencyIdleKey struct {
	task       TaskID
	dependency TaskID
}

// taskDependencyIdleWatch nhớ một cặp đã đứng im bao nhiêu nhịp liên tiếp, và
// đã báo cáo lần mở van chưa.
type taskDependencyIdleWatch struct {
	loops    int
	released bool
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
		combatLane:    make(map[TaskID]bool),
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

func (scheduler *TaskScheduler) SetAdmissionGate(gate TaskAdmissionGate) {
	if scheduler == nil {
		return
	}
	scheduler.admissionGate = gate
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
	if registration.CombatLane {
		if scheduler.combatLane == nil {
			scheduler.combatLane = make(map[TaskID]bool)
		}
		scheduler.combatLane[definition.TaskID] = true
	}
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
		watchdogTimeout := effectiveTaskWatchdogTimeout(registration.Definition, oldState)
		// A completion snapshot arriving on the watchdog boundary wins one
		// reconciliation pass; otherwise a successful operation can trigger a
		// needless recovery before its authoritative delta is inspected.
		snapshotAdvanced := oldState.Status == TaskStatusWaitingSnapshot && snapshot != nil &&
			taskRecheckRevision(snapshot, registration.Definition) != oldState.SnapshotRevision
		if elapsed, expired := taskWatchdogExpired(registration.Definition, oldState, now); !generationInvalidated &&
			expired && !snapshotAdvanced {
			recovery, recovered := callTaskRecover(registration.Recover, TaskRecoveryContext{
				Now: now, State: scheduler.callbackState(oldState),
				Timeout: watchdogTimeout,
			})
			switch {
			case recovered && recovery.Action == TaskRecoveryRetry:
				scheduler.releaseOwner(id)
				if id == TaskIDClaimCraftMaterials &&
					preserveCraftMaterialWatchdogCorrelation(oldState, &state, now) {
					// The GameServer request is idempotent but may still be queued after
					// the local watchdog expires. Keep its request ID and poll it again;
					// clearing it here would enqueue a duplicate batch for every retry.
					if scheduler.log != nil {
						scheduler.log.Event("TASK_WATCHDOG_CORRELATION_PRESERVED",
							"task_id", id, "pending_operation", state.PendingOperation,
							"old_status", oldState.Status, "new_status", state.Status,
							"next_poll_at", formatTaskTime(state.NextEligibleAt))
					}
				} else {
					state.Status = TaskStatusFailedRetryable
					state.TriggerReason = "watchdog_timeout"
					state.BlockReason = "in_flight_wait_overdue"
					state.PendingOperation = ""
					state.Receipt = ""
					state.OperationFence = TaskOperationFence{}
					state.RetryFence = TaskRetryFence{}
					state.SnapshotWakePending = false
					state.Result = "watchdog_recovery"
					state.NextEligibleAt = time.Time{}
					state.RequiredLeases = registration.Definition.RequiredLeases
				}
			case recovered && recovery.Action == TaskRecoveryReconnect:
				// Keep operation identity for diagnostics, but release scheduler leases;
				// the fatal callback fences all new work while the session closes.
				scheduler.releaseOwner(id)
				state.Status = TaskStatusFailedSafe
				state.TriggerReason = "watchdog_session_recovery"
				state.BlockReason = recovery.Detail
				state.Result = "session_reconnect"
			case registration.Recover == nil:
				// A scheduler fallback watchdog has no controller-specific retry
				// semantics. Fence the task and rebuild the authoritative session.
				scheduler.releaseOwner(id)
				state.Status = TaskStatusFailedSafe
				state.TriggerReason = "watchdog_session_recovery"
				state.BlockReason = "missing_recovery_callback"
				state.Result = "session_reconnect"
			default:
				// A failed callback cannot safely retry a mutation. Fail the session and
				// release exclusivity so no lease can remain orphaned.
				scheduler.releaseOwner(id)
				state.Status = TaskStatusFailedSafe
				state.TriggerReason = "watchdog_recovery_panic"
				state.BlockReason = recovery.Detail
				state.Result = "failed_safe"
			}
			state.SnapshotWakePending = false
			scheduler.syncTaskLeases(&state)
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
					"timeout_seconds", int(watchdogTimeout.Seconds()),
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
				state.OperationFence = TaskOperationFence{}
				state.RetryFence = TaskRetryFence{}
				state.SnapshotWakePending = false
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
		case oldState.Status == TaskStatusCooldown && oldState.Generation == state.Generation &&
			!oldState.NextEligibleAt.IsZero() && now.Before(oldState.NextEligibleAt):
			// A Step-owned cooldown is an intentional reconciliation cadence. Keep
			// its fixed deadline instead of letting a READY evaluation erase it.
		case oldState.SnapshotWakePending:
			// A relevant revision/deadline already armed exactly one controller
			// step. Keep it armed across policy/dependency passes until selected.
			state = cloneTaskRuntimeState(oldState)
			state.Status = TaskStatusReady
			state.TriggerReason = "snapshot_wake_pending"
			state.BlockReason = ""
			if snapshot != nil {
				state.SnapshotRevision = taskRecheckRevision(snapshot, registration.Definition)
			}
		case snapshot == nil:
			if !preserveInFlightPolicyWait(oldState, &state, "snapshot_unavailable") {
				state.Status = TaskStatusWaitingData
				state.TriggerReason = "scheduler_policy"
				state.BlockReason = "snapshot_unavailable"
				state.SnapshotRevision = 0
			}
		case reuseCadencedTaskState(registration.Definition, state, snapshot, now):
			// Keep the last authoritative decision until its cadence expires. A
			// relevant snapshot revision change bypasses this cache immediately.
		default:
			contextState := scheduler.callbackState(state)
			if (oldState.Status == TaskStatusWaitingReceipt || oldState.Status == TaskStatusWaitingSnapshot) &&
				oldState.PendingOperation != "" && oldState.RequiredLeases != nil {
				// Retained leases are part of an in-flight operation. Keep
				// them visible to reconciliation without changing the definition's
				// default lease set for a new READY run.
				contextState.RequiredLeases = cloneLeaseKinds(oldState.RequiredLeases)
			}
			evaluation := callTaskReconcile(registration.Reconcile, TaskContext{
				Now: now, Snapshot: snapshot, State: contextState,
			})
			state = applyTaskEvaluation(state, evaluation)
			if taskSchedulerWait(state.Status) && evaluation.RequiredLeases == nil &&
				state.Status != oldState.Status {
				state.RequiredLeases = []LeaseKind{}
			}
			currentRevision := taskRecheckRevision(snapshot, registration.Definition)
			preserveTaskWaitUntilWake(registration.Definition, oldState, &state,
				evaluation, currentRevision, now)
			if state.Status == "" {
				state.Status = TaskStatusParked
				state.BlockReason = "reconcile_returned_empty_status"
				state.TriggerReason = "scheduler_validation"
			}
			state.SnapshotRevision = currentRevision
			applyTaskRecheckCadence(registration.Definition, &state, now)
		}
		scheduler.states[id] = cloneTaskRuntimeState(state)
	}

	// Finalize snapshot, event, safe-zone, and cooldown gates for every task
	// before evaluating cross-task dependencies.
	for index, id := range scheduler.order {
		registration := scheduler.registrations[id]
		oldState := oldStates[index]
		state := cloneTaskRuntimeState(scheduler.states[id])
		normalizeTaskOutcome(oldState, &state, now,
			scheduler.character+":"+string(state.TaskID))
		updateTaskRetryFence(oldState, &state, now)
		fenceSource := oldState
		if watchdogTimedOut[id] {
			// A recovery retry starts a new bounded observation window. Reusing the
			// expired old fence would immediately fire the watchdog again next tick.
			fenceSource = TaskRuntimeState{}
		}
		updateTaskOperationFence(registration.Definition, fenceSource, &state, state.SnapshotRevision, now)
		if state.RequiredActivityType != ActivityNone && !state.ActivityBinding.Complete() &&
			oldState.PendingOperation == "" && oldState.Status != TaskStatusWaitingReceipt {
			if activityState, ok := activityStateFromSnapshot(snapshot); ok && activityState.Known &&
				activityState.Binding.Complete() && activityState.Binding.Type == state.RequiredActivityType {
				state.ActivityBinding = activityState.Binding
			}
		}
		if state.Status != TaskStatusFailedSafe && !watchdogTimedOut[id] {
			if status, reason, blocked := scheduler.blockedBySchedulerPolicy(oldState, state, snapshot, now); blocked {
				if !preserveInFlightPolicyWait(oldState, &state, reason) {
					state.Status = status
					state.BlockReason = reason
					state.TriggerReason = "scheduler_policy"
				}
			}
		}
		scheduler.states[id] = cloneTaskRuntimeState(state)
	}

	// All dependency states are now final for this snapshot, so registration
	// order cannot affect whether a READY task is eligible.
	for index, id := range scheduler.order {
		oldState := oldStates[index]
		state := cloneTaskRuntimeState(scheduler.states[id])
		// A snapshot wake drains an operation that already owns its transactional
		// leases; dependencies only gate the start of a new operation.
		if state.Status == TaskStatusReady && !state.SnapshotWakePending {
			if reason, blocked := scheduler.blockedByDependencies(state, now); blocked {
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
	// Chốt chống treo chạy SAU khi mọi trạng thái của nhịp này đã chốt, để nó
	// đọc đúng thứ bộ lập lịch vừa quyết định chứ không phải trạng thái nửa vời.
	scheduler.SweepStalledTasks(now)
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
	return scheduler.runOneReconciled(snapshot, now, false, "")
}

// RunOnePrepared selects and steps a task after the caller has already called
// Reconcile with the same snapshot and time. This avoids a duplicate full task
// graph reconciliation in the main bot tick, while RunOne remains safe for
// standalone callers.
func (scheduler *TaskScheduler) RunOnePrepared(snapshot TaskSnapshotView, now time.Time) (TaskID, bool) {
	return scheduler.runOnePrepared(snapshot, now, false, "")
}

// RunOnePreparedBlockNewItems keeps already-issued item receipts and all
// non-item tasks moving, while preventing a fresh item mutation from starting
// before the mandatory skill planner has obtained its authoritative snapshot.
func (scheduler *TaskScheduler) RunOnePreparedBlockNewItems(snapshot TaskSnapshotView, now time.Time) (TaskID, bool) {
	return scheduler.runOnePrepared(snapshot, now, true, "")
}

// RunOnePreparedTask executes only one named task after the caller has already
// reconciled the graph. This opens a narrow exception without admitting every
// other READY task through the caller's broader runtime gate.
func (scheduler *TaskScheduler) RunOnePreparedTask(snapshot TaskSnapshotView, now time.Time,
	taskID TaskID) (TaskID, bool) {
	return scheduler.runOnePrepared(snapshot, now, false, taskID)
}

func (scheduler *TaskScheduler) runOnePrepared(snapshot TaskSnapshotView, now time.Time,
	blockNewItems bool, taskID TaskID) (TaskID, bool) {
	if scheduler == nil || scheduler.graphErr != nil {
		return "", false
	}
	if now.IsZero() {
		now = time.Now()
	}
	return scheduler.runOneReconciled(snapshot, now, blockNewItems, taskID)
}

func (scheduler *TaskScheduler) runOneReconciled(snapshot TaskSnapshotView, now time.Time,
	blockNewItems bool, onlyTask TaskID) (TaskID, bool) {

	candidates := scheduler.readyTasks(now)
	for _, id := range candidates {
		if onlyTask != "" && id != onlyTask {
			continue
		}
		// Tác vụ chiến đấu KHÔNG tiêu suất một-task-mỗi-nhịp: chúng đã chạy ở
		// RunCombatLane, trước vòng này. Bỏ qua ở đây để một đòn đánh không
		// cướp mất lượt của chế đồ, mua bán hay onboarding — và ngược lại.
		//
		// onlyTask vẫn xuyên qua được: nhánh đó là ngoại lệ hẹp do người gọi chỉ
		// đích danh, không phải lượt chọn theo ưu tiên.
		if onlyTask == "" && scheduler.combatLane[id] {
			continue
		}
		state := cloneTaskRuntimeState(scheduler.states[id])
		if blockNewItems && state.Status == TaskStatusReady && !state.SnapshotWakePending &&
			hasLeaseKind(state.RequiredLeases, LeaseItem) {
			continue
		}
		if !scheduler.executeTask(id, state, snapshot, now) {
			continue
		}
		return id, true
	}
	return "", false
}

// RunCombatLane chạy MỌI tác vụ chiến đấu đủ điều kiện trong cùng một nhịp,
// trước khi bộ lập lịch chọn việc vặt.
//
// Vì sao chạy TẤT CẢ chứ không chọn một: hai tác vụ chiến đấu giữ hai lease
// KHÁC nhau — ra đòn giữ ACTION, tiến vào giữ MOVEMENT — nên chúng không loại
// trừ nhau. Bắt chúng thay phiên là dựng lại đúng cái vòng tự phủ định đã đo
// được: chuyến đi tiếp cận giữ làn, đòn đánh chờ làn, và
// COMBAT_APPROACH_HALTED_IN_RANGE không bao giờ bắn.
//
// Vẫn tôn trọng đầy đủ: readyTasks lọc theo NextEligibleAt (sàn nhịp ra chiêu,
// hạn chờ biên nhận) và acquireLeases lo loại trừ với chuyến đi đang chạy. Cái
// duy nhất bị bỏ là việc phải xếp hàng với những tác vụ không liên quan.
//
// Trả về số tác vụ đã chạy, để người gọi ghi số đo mà không phải đoán.
func (scheduler *TaskScheduler) RunCombatLane(snapshot TaskSnapshotView, now time.Time) int {
	if scheduler == nil || scheduler.graphErr != nil || len(scheduler.combatLane) == 0 {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	// Sao ra bộ đệm riêng: readyTasks dùng chung readyScratch, mà bộ lập lịch
	// sẽ gọi lại nó ngay sau làn này. Đọc trên một mảng vừa bị ghi đè là lỗi im
	// lặng đúng loại khó tìm nhất.
	candidates := scheduler.readyTasks(now)
	lane := scheduler.combatScratch[:0]
	if cap(lane) < len(candidates) {
		lane = make([]TaskID, 0, len(candidates))
	}
	for _, id := range candidates {
		if scheduler.combatLane[id] {
			lane = append(lane, id)
		}
	}
	scheduler.combatScratch = lane

	executed := 0
	for _, id := range lane {
		state := cloneTaskRuntimeState(scheduler.states[id])
		if scheduler.executeTask(id, state, snapshot, now) {
			executed++
		}
	}
	return executed
}

// executeTask chạy đúng một bước có biên của một tác vụ: xin lease, gọi Step,
// áp kết quả, nhả lease, ghi chuyển trạng thái.
//
// Tách khỏi vòng chọn để hai người gọi — lượt việc vặt và làn chiến đấu — dùng
// CHUNG một thân thực thi. Sao chép thân này ra chỗ thứ hai là cách chắc chắn
// nhất để hai bên lệch nhau ở hàng rào watchdog, sổ lease hoặc log chuyển
// trạng thái.
//
// Trả về false khi không xin được lease — người gọi tự quyết định đi tiếp hay
// dừng.
func (scheduler *TaskScheduler) executeTask(id TaskID, state TaskRuntimeState,
	snapshot TaskSnapshotView, now time.Time) bool {

	acquired, _ := scheduler.acquireLeases(id, state.Generation, state.RequiredLeases, now)
	if !acquired {
		return false
	}

	preStepState := cloneTaskRuntimeState(state)
	state.Status = TaskStatusRunning
	state.SnapshotWakePending = false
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
	if state.Status == TaskStatusWaitingReceipt || state.Status == TaskStatusWaitingSnapshot {
		// Retention is an explicit post-step contract. Nil and an empty slice both
		// mean that the wait releases every lease.
		state.RequiredLeases = cloneLeaseKinds(result.RetainLeases)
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
	updateTaskRetryFence(oldState, &state, now)
	updateTaskOperationFence(registration.Definition, oldState, &state,
		taskRecheckRevision(snapshot, registration.Definition), now)

	retain := result.RetainLeases
	if state.Status != TaskStatusWaitingReceipt && state.Status != TaskStatusWaitingSnapshot {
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
	return true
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

// TaskRequiresLease cho biết một tác vụ CÓ ĐĂNG KÝ giữ một loại làn hay không,
// đọc thẳng từ định nghĩa đã đăng ký.
//
// Dùng để hỏi tính chất của chủ làn hiện tại thay vì so tên nó với một bảng
// liệt kê. Bảng liệt kê là thứ phải sửa mỗi lần thêm một tác vụ biết đi, và mỗi
// lần quên sửa là một lần bot đứng nhìn.
func (scheduler *TaskScheduler) TaskRequiresLease(id TaskID, kind LeaseKind) bool {
	if scheduler == nil {
		return false
	}
	registration, exists := scheduler.registrations[id]
	if !exists {
		return false
	}
	for _, required := range registration.Definition.RequiredLeases {
		if required == kind {
			return true
		}
	}
	return false
}

func (scheduler *TaskScheduler) Leases() SchedulerState {
	if scheduler == nil {
		return SchedulerState{}
	}
	return scheduler.leases
}

// RearmTask xoá hạn chờ ĐANG TỒN của một tác vụ đang nghỉ, để nhịp Reconcile kế
// tiếp đánh giá lại nó từ ảnh chụp có thẩm quyền.
//
// Đây KHÔNG phải "bắt chạy". Quyền quyết định vẫn thuộc hàm reconcile của tác vụ
// và ảnh chụp của server; hàm này chỉ bỏ cái đồng hồ lùi mà một phiên trước để
// lại. Dùng cho bước soát trạng thái lúc đăng nhập: sau khi chạy lại
// loginprobe.exe, một nhân vật còn dở việc phải được xét lại ngay chứ không phải
// chờ hết bậc thang lùi của phiên cũ.
//
// Các trạng thái cố ý KHÔNG chạm tới:
//   - WAITING_RECEIPT/RUNNING/WAITING_SNAPSHOT: có thao tác đang bay, xoá hàng rào
//     ở đây là mở đường cho một lệnh gửi hai lần.
//   - DONE_FOR_PERIOD: đó là "đã làm xong trong kỳ này". Rearm nó là làm lại một
//     lượt nhận thưởng/nhận tài nguyên đã nhận.
func (scheduler *TaskScheduler) RearmTask(id TaskID, reason string) bool {
	if scheduler == nil {
		return false
	}
	state, exists := scheduler.states[id]
	if !exists {
		return false
	}
	switch state.Status {
	case TaskStatusCooldown, TaskStatusNotApplicable, TaskStatusParked,
		TaskStatusWaitingExternal, TaskStatusFailedRetryable:
	default:
		return false
	}
	if state.OperationFence.ID != "" || state.PendingOperation != "" || state.Receipt != "" {
		return false
	}
	if state.NextEligibleAt.IsZero() && state.RetryFence.Attempt == 0 {
		return false
	}
	state.NextEligibleAt = time.Time{}
	state.RetryFence = TaskRetryFence{}
	state.SnapshotWakePending = false
	state.BlockReason = reason
	scheduler.states[id] = state
	return true
}

// WakeTaskFromEvidence schedules one bounded controller step after an external
// receipt or authoritative world change. It preserves the operation identity
// and fence, so waking a wait cannot manufacture a duplicate mutation.
func (scheduler *TaskScheduler) WakeTaskFromEvidence(id TaskID, reason string) bool {
	if scheduler == nil {
		return false
	}
	state, exists := scheduler.states[id]
	if !exists {
		return false
	}
	switch state.Status {
	case TaskStatusWaitingReceipt, TaskStatusWaitingSnapshot, TaskStatusCooldown,
		TaskStatusParked, TaskStatusWaitingData, TaskStatusWaitingExternal,
		TaskStatusFailedRetryable:
	default:
		return false
	}
	registration, registered := scheduler.registrations[id]
	if !registered {
		return false
	}
	state.Status = TaskStatusReady
	state.TriggerReason = reason
	state.BlockReason = ""
	state.NextEligibleAt = time.Time{}
	state.RetryFence = TaskRetryFence{}
	state.SnapshotWakePending = true
	// Preserve the lease contract chosen by the in-flight operation. A task that
	// released every lease still needs its definition contract for the one
	// evidence-driven step, but a narrower dynamic contract must not be widened.
	wakeLeases := cloneLeaseKinds(state.RequiredLeases)
	if len(wakeLeases) == 0 {
		wakeLeases = cloneLeaseKinds(registration.Definition.RequiredLeases)
	}
	state.RequiredLeases = uniqueLeaseKinds(wakeLeases)
	scheduler.states[id] = cloneTaskRuntimeState(state)
	return true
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
		boundedSnapshotHold := state.Status == TaskStatusWaitingSnapshot &&
			state.OperationFence.ID != ""
		if state.Status != TaskStatusReady && state.Status != TaskStatusWaitingReceipt &&
			state.Status != TaskStatusRunning && !boundedSnapshotHold {
			continue
		}
		if hasLeaseKind(state.RequiredLeases, kind) || hasLeaseKind(state.HeldLeases, kind) {
			return true
		}
	}
	return false
}

func (scheduler *TaskScheduler) finishReconcile(oldState, state TaskRuntimeState, now time.Time) {
	if oldState.Priority != state.Priority {
		scheduler.priorityDirty = true
	}
	if state.SnapshotWakePending {
		// Keep only the explicitly bounded leases while a one-shot snapshot wake
		// waits behind policy, dependencies, or another lease owner.
		scheduler.releaseExcept(state.TaskID, state.RequiredLeases)
	} else if state.Status == TaskStatusWaitingReceipt || state.Status == TaskStatusWaitingSnapshot {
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
	if scheduler.admissionGate != nil {
		if reason, blocked := scheduler.admissionGate(state.TaskID, state.TaskGroup); blocked {
			return TaskStatusParked, reason, true
		}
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

func (scheduler *TaskScheduler) blockedByDependencies(state TaskRuntimeState,
	now time.Time) (string, bool) {
	for _, dependency := range state.Dependencies {
		dependencyState, exists := scheduler.states[dependency]
		if !exists {
			scheduler.clearDependencyIdle(state.TaskID, dependency)
			return "dependency_unregistered:" + string(dependency), true
		}
		if taskDependencySatisfied(dependencyState.Status) {
			scheduler.clearDependencyIdle(state.TaskID, dependency)
			continue
		}
		// Phụ thuộc CỨNG chỉ mở khi DONE_FOR_PERIOD hoặc NOT_APPLICABLE. Một task
		// bảo dưỡng định kỳ không bao giờ về hai trạng thái đó khi ảnh chụp cứ nói
		// "còn việc" mà bước chạy lại không làm được: nó quay READY -> COOLDOWN
		// theo nhịp quét của chính nó, VĨNH VIỄN. Người phụ thuộc khi ấy đỗ ở
		// dependency_pending với next_eligible_at rỗng — không đồng hồ nào đánh
		// thức nó nữa.
		//
		// Đo trên soak 25/08: ENHANCE_EQUIPMENT đỗ ở
		// dependency_pending:EQUIP_NEW_EQUIPMENT trong khi EQUIP_NEW_EQUIPMENT
		// lặp confirmed_equipment_upgrade -> equipment_scan_cooldown mỗi 60 giây.
		// Nhân vật cường hoá xong một món rồi đứng chết tại quầy.
		//
		// Van thoát ở đây không phải một hạn chờ treo tường "chờ đủ N giây rồi
		// kệ". Nó hỏi hai câu về CHÍNH phụ thuộc đó:
		//
		//  1. Nó có đang làm gì không — còn giữ làn, còn lệnh đang bay, hay còn ở
		//     một trạng thái đang chạy? (taskDependencyDurablyIdle)
		//  2. Mốc thức dậy mà chính nó tự hẹn có ở xa không? Nghỉ 500 ms giữa hai
		//     bước thì không tính là nằm im; tự hẹn quét lại sau 60 giây thì có.
		//
		// Rồi đếm số nhịp reconcile LIÊN TIẾP mà cả hai câu vẫn đúng — đếm vòng
		// lặp X->X, không đếm giây.
		//
		// An toàn vì loại trừ lẫn nhau THẬT SỰ do hệ thống làn (lease) lo:
		// EQUIP_NEW_EQUIPMENT và ENHANCE_EQUIPMENT cùng đòi LeaseItem, và
		// EQUIP_NEW_EQUIPMENT còn có priority cao hơn (985 > 920). Dependencies ở
		// đây chỉ là thứ tự mong muốn, không phải khoá.
		if released, reason := scheduler.observeIdleDependency(state, dependency,
			dependencyState, now); released {
			continue
		} else if reason != "" {
			return reason, true
		}
		return "dependency_pending:" + string(dependency), true
	}
	return "", false
}

// taskDependencyIdleReleaseLoops là số nhịp reconcile liên tiếp một phụ thuộc
// phải nằm im trước khi người phụ thuộc được đi tiếp. Bốn nhịp đủ dài để không
// cắt ngang khoảng nghỉ 500 ms giữa hai bước của một chuỗi đang chạy, và đủ
// ngắn để một vòng lặp quét 60 giây không khoá được ai.
const taskDependencyIdleReleaseLoops = 4

// taskDependencyIdleHorizon phân biệt "đang nghỉ giữa hai bước" với "đã tự hẹn
// đi ngủ".
//
// Một chuỗi đang chạy trả COOLDOWN với NextEligibleAt = now + taskPollInterval
// (500 ms) giữa hai bước; đó KHÔNG phải nằm im và không được phép mở cổng cho
// người phụ thuộc chen vào. Một task bảo dưỡng tự hẹn quét lại sau 60 giây thì
// có. Năm giây nằm gọn giữa hai con số đó.
const taskDependencyIdleHorizon = 5 * time.Second

// taskDependencyDurablyIdle trả lời: phụ thuộc này có đang thực sự LÀM gì
// không? Nằm im nghĩa là không ở trạng thái đang chạy/chờ biên nhận, không giữ
// làn nào, không có lệnh nào đang bay, VÀ mốc thức dậy kế tiếp của chính nó ở
// xa hơn taskDependencyIdleHorizon (hoặc không có mốc nào cả).
func taskDependencyDurablyIdle(state TaskRuntimeState, now time.Time) bool {
	switch state.Status {
	case TaskStatusCooldown, TaskStatusParked, TaskStatusWaitingExternal:
	default:
		return false
	}
	if state.PendingOperation != "" || len(state.HeldLeases) != 0 || state.ActionLease.Held() {
		return false
	}
	if state.NextEligibleAt.IsZero() {
		// Đỗ mà không hẹn giờ: chỉ một thay đổi phụ thuộc mới đánh thức nó. Đây
		// đúng là hình dạng của một cái đỗ vĩnh viễn.
		return true
	}
	return state.NextEligibleAt.Sub(now) > taskDependencyIdleHorizon
}

// observeIdleDependency đếm vòng lặp X->X của phụ thuộc. Trả về released=true
// khi đã đủ số nhịp để bỏ qua nó.
func (scheduler *TaskScheduler) observeIdleDependency(state TaskRuntimeState,
	dependency TaskID, dependencyState TaskRuntimeState, now time.Time) (bool, string) {

	if !taskDependencyDurablyIdle(dependencyState, now) {
		scheduler.clearDependencyIdle(state.TaskID, dependency)
		return false, ""
	}
	if scheduler.dependencyIdle == nil {
		scheduler.dependencyIdle = make(map[taskDependencyIdleKey]taskDependencyIdleWatch)
	}
	key := taskDependencyIdleKey{task: state.TaskID, dependency: dependency}
	watch := scheduler.dependencyIdle[key]
	watch.loops++
	if watch.loops < taskDependencyIdleReleaseLoops {
		scheduler.dependencyIdle[key] = watch
		return false, "dependency_idle:" + string(dependency)
	}
	if !watch.released {
		watch.released = true
		if scheduler.log != nil {
			scheduler.log.Event("TASK_DEPENDENCY_IDLE_RELEASED",
				"task_id", string(state.TaskID),
				"dependency", string(dependency),
				"dependency_status", string(dependencyState.Status),
				"dependency_block_reason", dependencyState.BlockReason,
				"dependency_trigger_reason", dependencyState.TriggerReason,
				"idle_loops", watch.loops)
		}
	}
	scheduler.dependencyIdle[key] = watch
	return true, ""
}

func (scheduler *TaskScheduler) clearDependencyIdle(id, dependency TaskID) {
	if scheduler == nil || scheduler.dependencyIdle == nil {
		return
	}
	delete(scheduler.dependencyIdle, taskDependencyIdleKey{task: id, dependency: dependency})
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
		for _, status := range [...]TaskStatus{TaskStatusReady, TaskStatusWaitingReceipt} {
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
	// Một lượt việc vật phẩm sở hữu CẢ TAY LẪN CHÂN cho tới khi xong.
	//
	// Làn vật phẩm và làn di chuyển của cùng một tác vụ là hai nửa của MỘT
	// chuyến đi: nó phải tới đúng quầy rồi mới giao dịch được. Giật riêng làn di
	// chuyển ra là cắt đôi chuyến đi đó — tác vụ vẫn giữ giao dịch, vẫn phải tới
	// đúng quầy ấy, nhưng nhân vật bị kéo sang một góc khác của thành và nhịp
	// sau phải đi lại từ đầu.
	//
	// Bản trước chỉ bảo vệ lúc holder ở WAITING_RECEIPT, hoặc lúc nó có
	// PendingOperation. Cái khe còn lại — holder vừa trả READY/COOLDOWN giữa hai
	// bước mà chân vẫn đang trên đường — là chỗ rò. Đo trên log 26/08/2026:
	// 671 dòng MOVE_STOP reason=movement_lease_preempted, trong đó 378 cắt ngang
	// CRAFT_CURRENT_LEVEL_EQUIPMENT (ưu tiên 960) bởi những tác vụ vật phẩm ưu
	// tiên cao hơn nhưng đi tới NPC khác: REPAIR_EQUIPMENT 1000,
	// CLAIM_DAILY_ENERGY 990, EQUIP_NEW_EQUIPMENT 985, CLAIM_CRAFT_MATERIALS 980.
	// Mỗi lần giật là một quầy khác, và cộng lại thành đúng cảnh người vận hành
	// mô tả: nhân vật chạy vòng quanh Tạp Hoá Long Môn Trấn mà không xong việc gì.
	//
	// Đáy chống ghim không đổi: watchdog lease vật phẩm vẫn gọi
	// ForgeController.AbandonOverdue, và TASK_WATCHDOG_TIMEOUT vẫn thu hồi lượt.
	if scheduler.leases.ItemLease.Owner == holder && scheduler.leases.MovementLease.Owner == holder {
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
	state.OperationFence = TaskOperationFence{}
	state.RetryFence = TaskRetryFence{}
	state.SnapshotWakePending = false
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
	// Bắt THẲNG lúc một chuyến đi bị cắt đôi.
	//
	// Hiện tượng người vận hành thấy — "chạy tới quầy xong bỏ đi rồi quay lại" —
	// nằm rải trong ba loại dòng khác nhau: MOVE_STOP reason=movement_lease_preempted
	// nói chân dừng, TASK_SCHEDULER_LEASE_CHANGE nói làn đổi chủ, và
	// TASK_STATE_CHANGE nói tác vụ bị park. Nối ba thứ đó bằng tay là việc đã
	// làm bốn vòng liền. Một dòng nói đủ cả ba, kèm ai giành và giành sau bao lâu.
	if scheduler.leases.MovementLease.Owner == holder && scheduler.log != nil {
		scheduler.log.Event("MOVE_LEASE_PREEMPTED",
			"holder", string(holder),
			"holder_priority", oldState.Priority,
			"holder_status", string(oldState.Status),
			"holder_pending_operation", oldState.PendingOperation,
			"candidate", string(candidate),
			"candidate_priority", scheduler.states[candidate].Priority,
			"held_ms", now.Sub(scheduler.leases.MovementLease.AcquiredAt).Milliseconds(),
			"item_owner", string(scheduler.leases.ItemLease.Owner),
			"outbound", false)
	}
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
		"activity_participation_revision", newState.ActivityBinding.ParticipationRevision,
		"lease_owner", taskLeaseSummary(newState),
		"period_key", newState.PeriodKey,
		"waiting_since", formatTaskTime(newState.WaitingSince),
		"next_eligible_at", formatTaskTime(newState.NextEligibleAt),
		"old_pending_operation", oldState.PendingOperation,
		"pending_operation", newState.PendingOperation,
		"old_receipt", oldState.Receipt,
		"receipt", newState.Receipt,
		"old_result", oldState.Result,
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
		if oldState.Status == TaskStatusRunning || oldState.Status == TaskStatusWaitingReceipt ||
			oldState.Status == TaskStatusWaitingSnapshot {
			state.LastSuccessAt = now
		}
		state.RetryCount = 0
	}
	if state.Status == TaskStatusNotApplicable {
		state.RetryCount = 0
	}
}

func taskSchedulerWait(status TaskStatus) bool {
	return status == TaskStatusWaitingReceipt || status == TaskStatusWaitingSnapshot
}

func preserveTaskWaitUntilWake(definition TaskDefinition, oldState TaskRuntimeState,
	state *TaskRuntimeState, evaluation TaskEvaluation, currentRevision uint64, now time.Time) {

	if state == nil || !taskSchedulerWait(oldState.Status) ||
		oldState.Generation != state.Generation {
		return
	}
	revisionWake := oldState.Status == TaskStatusWaitingSnapshot &&
		currentRevision != oldState.SnapshotRevision
	deadlineWake := oldState.Status == TaskStatusWaitingSnapshot &&
		!oldState.NextEligibleAt.IsZero() && !now.Before(oldState.NextEligibleAt)
	if revisionWake || deadlineWake {
		switch state.Status {
		case TaskStatusWaitingSnapshot, TaskStatusReady:
			reason := "snapshot_revision_wake"
			if !revisionWake {
				reason = "snapshot_deadline_wake"
			}
			armTaskSnapshotWake(definition, oldState, state, evaluation, reason)
			return
		}
	}
	sameStatus := state.Status == oldState.Status
	sameOperation := state.PendingOperation == oldState.PendingOperation ||
		state.PendingOperation == "" && oldState.PendingOperation != ""
	if sameStatus && sameOperation {
		// Reconcile runs on every bot tick. It must not turn a fixed poll/deadline
		// into a sliding deadline or silently discard the in-flight correlation.
		if evaluation.PendingOperation == "" {
			state.PendingOperation = oldState.PendingOperation
		}
		if evaluation.Receipt == "" {
			state.Receipt = oldState.Receipt
		}
		if evaluation.Result == "" {
			state.Result = oldState.Result
		}
		if evaluation.PeriodKey == "" {
			state.PeriodKey = oldState.PeriodKey
		}
		if evaluation.RequiredLeases == nil {
			state.RequiredLeases = cloneLeaseKinds(oldState.RequiredLeases)
		}
		if !oldState.NextEligibleAt.IsZero() {
			state.NextEligibleAt = oldState.NextEligibleAt
			if !now.Before(oldState.NextEligibleAt) && evaluation.NextEligibleAt.After(now) {
				// The fixed deadline fired and reconciliation deliberately scheduled
				// another observation window. Accept that forward-only rearm instead of
				// polling the same expired deadline on every bot tick.
				state.NextEligibleAt = evaluation.NextEligibleAt
			}
		}
		state.OperationFence = oldState.OperationFence
		semanticProgress := evaluation.Receipt != "" && evaluation.Receipt != oldState.Receipt ||
			evaluation.Result != "" && evaluation.Result != oldState.Result ||
			evaluation.PeriodKey != "" && evaluation.PeriodKey != oldState.PeriodKey ||
			evaluation.RequiredLeases != nil &&
				!sameLeaseKinds(evaluation.RequiredLeases, oldState.RequiredLeases)
		if evaluation.ActivityBinding != nil &&
			(!oldState.ActivityBinding.SameRun(*evaluation.ActivityBinding) ||
				oldState.ActivityBinding.ParticipationRevision != evaluation.ActivityBinding.ParticipationRevision) {
			semanticProgress = true
		}
		if !semanticProgress {
			// Reconcile and Step often describe the same in-flight poll with
			// different diagnostic wording. Keep the first wording stable until an
			// authoritative receipt, result, binding, or lease contract changes.
			state.TriggerReason = oldState.TriggerReason
			state.BlockReason = oldState.BlockReason
		}
		return
	}
	if state.Status == TaskStatusFailedSafe || currentRevision != oldState.SnapshotRevision ||
		oldState.Status == TaskStatusWaitingReceipt && !oldState.NextEligibleAt.IsZero() &&
			!now.Before(oldState.NextEligibleAt) {
		return
	}

	// No relevant authoritative revision and no deadline wake occurred. Keep the
	// prior wait instead of allowing READY/PARKED churn to rerun the operation.
	priority := state.Priority
	requiredSnapshots := state.RequiredSnapshots
	dependencies := state.Dependencies
	*state = cloneTaskRuntimeState(oldState)
	state.Priority = priority
	state.RequiredSnapshots = requiredSnapshots
	state.Dependencies = dependencies
}

func armTaskSnapshotWake(definition TaskDefinition, oldState TaskRuntimeState,
	state *TaskRuntimeState, evaluation TaskEvaluation, reason string) {

	state.Status = TaskStatusReady
	state.TriggerReason = reason
	state.BlockReason = ""
	state.NextEligibleAt = time.Time{}
	state.SnapshotWakePending = true
	state.OperationFence = oldState.OperationFence
	if evaluation.PendingOperation == "" {
		state.PendingOperation = oldState.PendingOperation
	}
	if evaluation.Receipt == "" {
		state.Receipt = oldState.Receipt
	}
	// The one-shot controller step may complete the prior operation or start its
	// next bounded phase, so it reacquires the task's normal execution leases.
	state.RequiredLeases = cloneLeaseKinds(definition.RequiredLeases)
}

func preserveInFlightPolicyWait(oldState TaskRuntimeState, state *TaskRuntimeState, reason string) bool {
	if state == nil {
		return false
	}
	source := oldState
	if !taskSchedulerWait(source.Status) && taskSchedulerWait(state.Status) {
		source = cloneTaskRuntimeState(*state)
	}
	if !taskSchedulerWait(source.Status) || source.Generation != state.Generation ||
		source.OperationFence.ID == "" && source.PendingOperation == "" {
		return false
	}
	state.Status = source.Status
	state.TriggerReason = "scheduler_policy"
	state.BlockReason = reason
	state.NextEligibleAt = source.NextEligibleAt
	state.PendingOperation = source.PendingOperation
	state.Receipt = source.Receipt
	state.OperationFence = source.OperationFence
	state.RequiredLeases = cloneLeaseKinds(source.RequiredLeases)
	state.Result = source.Result
	return true
}

func updateTaskRetryFence(oldState TaskRuntimeState, state *TaskRuntimeState, now time.Time) {
	if state == nil {
		return
	}
	if oldState.Generation != 0 && state.Generation != oldState.Generation {
		state.RetryFence = TaskRetryFence{}
	}
	if state.Status == TaskStatusFailedRetryable {
		state.RetryFence = TaskRetryFence{
			Attempt: state.RetryCount, NextEligibleAt: state.NextEligibleAt,
			Cause: state.TriggerReason + ":" + state.BlockReason, Generation: state.Generation,
		}
		return
	}
	oldFence := oldState.RetryFence
	if oldFence.Attempt <= 0 || oldFence.Generation != state.Generation ||
		oldFence.NextEligibleAt.IsZero() || !now.Before(oldFence.NextEligibleAt) {
		state.RetryFence = TaskRetryFence{}
		return
	}
	switch state.Status {
	case TaskStatusDoneForPeriod, TaskStatusNotApplicable, TaskStatusFailedSafe:
		state.RetryFence = TaskRetryFence{}
		return
	}
	state.RetryFence = oldFence
	if state.NextEligibleAt.IsZero() || state.NextEligibleAt.Before(oldFence.NextEligibleAt) {
		state.NextEligibleAt = oldFence.NextEligibleAt
	}
}

func updateTaskOperationFence(definition TaskDefinition, oldState TaskRuntimeState,
	state *TaskRuntimeState, revision uint64, now time.Time) {

	if state == nil {
		return
	}
	if state.SnapshotWakePending {
		if oldState.OperationFence.ID != "" {
			state.OperationFence = oldState.OperationFence
		}
		return
	}
	if !taskSchedulerWait(state.Status) {
		state.OperationFence = TaskOperationFence{}
		return
	}
	sameOperation := oldState.OperationFence.ID != "" &&
		oldState.OperationFence.SessionGeneration == state.Generation &&
		(state.PendingOperation == "" || state.PendingOperation == oldState.PendingOperation)
	if sameOperation {
		state.OperationFence = oldState.OperationFence
		state.OperationFence.Kind = state.Status
	} else {
		fenceID := state.PendingOperation
		if fenceID == "" {
			fenceID = fmt.Sprintf("%s:%s:%d:%d", state.TaskID, state.Status,
				state.Generation, now.UnixNano())
		}
		sentAt := now
		if oldState.Status == TaskStatusRunning && !state.LastAttemptAt.IsZero() &&
			!state.LastAttemptAt.After(now) {
			// Only a wait returned directly by Step can use LastAttemptAt as the
			// operation send time. Reconcile-created waits may follow an unrelated,
			// much older task attempt and must start a fresh watchdog window.
			sentAt = state.LastAttemptAt
		}
		state.OperationFence = TaskOperationFence{
			ID: fenceID, Kind: state.Status, SessionGeneration: state.Generation,
			SentAt: sentAt, SnapshotRevisionAtSend: revision,
			ExpectedDeltaFingerprint: state.Result,
		}
		if timeout := effectiveTaskWatchdogTimeout(definition, *state); timeout > 0 {
			state.OperationFence.Deadline = sentAt.Add(timeout)
		}
	}
	if state.Status == TaskStatusWaitingSnapshot && state.OperationFence.ReceiptAt.IsZero() {
		state.OperationFence.ReceiptAt = now
		state.OperationFence.SnapshotRevisionAtReceipt = revision
	}
}

func taskStatusMayHoldLeases(status TaskStatus) bool {
	return status == TaskStatusRunning || status == TaskStatusWaitingReceipt ||
		status == TaskStatusWaitingSnapshot
}

func taskWatchdogWaitActive(state TaskRuntimeState) bool {
	if state.SnapshotWakePending {
		return state.OperationFence.ID != "" || state.PendingOperation != "" ||
			len(state.HeldLeases) != 0
	}
	switch state.Status {
	case TaskStatusWaitingReceipt, TaskStatusWaitingSnapshot:
		return state.PendingOperation != "" || state.OperationFence.ID != "" ||
			len(state.HeldLeases) != 0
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
		// Snapshot waits preserve their operation fence. Leases are released or
		// retained solely through TaskStepResult.RetainLeases.
	case TaskStatusWaitingData, TaskStatusWaitingExternal:
		state.PendingOperation = ""
		state.RequiredLeases = []LeaseKind{}
		state.HeldLeases = state.HeldLeases[:0]
		state.ActionLease = TaskLease{}
	}
}

func taskWatchdogExpired(definition TaskDefinition, state TaskRuntimeState,
	now time.Time) (time.Duration, bool) {

	timeout := effectiveTaskWatchdogTimeout(definition, state)
	if timeout <= 0 || !taskWatchdogWaitActive(state) {
		return 0, false
	}
	startedAt := state.WaitingSince
	if startedAt.IsZero() {
		startedAt = state.OperationFence.SentAt
	}
	if startedAt.IsZero() || now.Before(startedAt) {
		return 0, false
	}
	elapsed := now.Sub(startedAt)
	if !state.OperationFence.Deadline.IsZero() {
		return elapsed, !now.Before(state.OperationFence.Deadline)
	}
	return elapsed, elapsed >= timeout
}

func effectiveTaskWatchdogTimeout(definition TaskDefinition, _ TaskRuntimeState) time.Duration {
	return definition.WatchdogTimeout
}

// preserveCraftMaterialWatchdogCorrelation keeps a still-live server request
// attached to CLAIM_CRAFT_MATERIALS after a local watchdog timeout. The old
// fence is intentionally discarded; the next reconcile creates a fresh bounded
// fence while the request ID remains the single source of truth.
//
// [FIX_MATERIAL_WATCHDOG_CAP 2026-09-08] Dùng cùng vị ngữ hết hạn với
// reconcile: cổng safe-zone/event có thể giữ lại wait cũ sau reconcile, nên
// watchdog không được gia hạn vô hạn request đã quá trần (UdaiTaxim: 98 phút).
func preserveCraftMaterialWatchdogCorrelation(oldState TaskRuntimeState,
	state *TaskRuntimeState, now time.Time) bool {
	if state == nil || oldState.PendingOperation == "" ||
		oldState.Generation != state.Generation || now.IsZero() {
		return false
	}
	if oldState.PendingOperation == craftMaterialStationOperation || taskAdminReceiptExhausted(oldState, now) {
		// Request theo số lượng đích là idempotent; lượt sau đối soát túi và
		// chỉ xin phần còn thiếu. Không giữ lease/correlation đã hết thời hạn.
		return false
	}
	status := TaskStatusWaitingReceipt
	if oldState.Status == TaskStatusWaitingSnapshot || oldState.Receipt != "" {
		status = TaskStatusWaitingSnapshot
	}
	state.Status = status
	state.TriggerReason = "watchdog_craft_material_reconcile"
	state.BlockReason = "in_flight_wait_overdue_preserved"
	state.PendingOperation = oldState.PendingOperation
	state.Receipt = oldState.Receipt
	state.Result = oldState.Result
	// Give the queue a complete receipt window before declaring an absent request
	// lost. No action/movement/item lease is needed while polling by request ID.
	state.NextEligibleAt = now.Add(adminTaskWatchdogTimeout / 2)
	state.RequiredLeases = []LeaseKind{}
	state.OperationFence = TaskOperationFence{}
	state.RetryFence = TaskRetryFence{}
	state.SnapshotWakePending = false
	return true
}

func updateTaskWaitingSince(oldState TaskRuntimeState, state *TaskRuntimeState, now time.Time) {
	if state == nil {
		return
	}
	sameOperation := (oldState.OperationFence.ID != "" &&
		oldState.OperationFence.ID == state.OperationFence.ID) ||
		(oldState.PendingOperation != "" && oldState.PendingOperation == state.PendingOperation)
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

// taskBlockReasonClass gom các lý do chặn TẠM THỜI cùng một họ về một nhãn, chỉ
// dùng cho việc so sánh "có đáng ghi log không". Dòng log vẫn in lý do thật.
//
// item_or_instance_transaction_in_flight và item_or_dialog_lease_in_flight là
// hai cách nói của cùng một câu: làn item đang bận, quay lại sau. Chúng thay
// nhau mỗi nhịp khi làn item chuyền tay giữa một luồng đang chạy và một chủ
// lease, nên tự chúng sinh ra một "thay đổi" giả ở MỖI nhịp dù task đứng yên.
//
// Đo trên log 24/08/2026, riêng file bots-...-005.log (2 phút): USE_QIANKUN_
// TALISMAN sinh 3.833 dòng PARKED->PARKED chỉ vì hai chuỗi này đổi chỗ cho nhau
// — chiếm phần lớn TASK_STATE_CHANGE của cả file. Đó là lý do bots.log xoay
// vòng sau mỗi ~2 phút ở mức 67MB và không còn dùng để lần lại việc gì được.
func taskBlockReasonClass(reason string) string {
	trimmed := strings.TrimPrefix(reason, "profile_not_ready:")
	if activityReadinessTemporaryAdmissionBlock(trimmed) {
		return "temporary_admission_block"
	}
	return reason
}

// taskReceiptPollCycle nhận ra một NHỊP THĂM DÒ chứ không phải một lần đổi
// trạng thái.
//
// Một chuyến đi đang dở được bộ lập lịch nuôi bằng cách: reconcile thấy hạn thăm
// dò tới thì trả READY, step chạy một nhịp mover rồi trả lại WAITING_RECEIPT.
// Hạn thăm dò là taskPollInterval, đúng bằng nhịp của bộ lập lịch, nên mỗi 500 ms
// sinh ra HAI dòng log trong khi task chỉ đang làm đúng một việc không đổi: chờ
// chuyến đi kết thúc. Biên nhận, kết quả, thế hệ, lý do chặn đều y nguyên.
//
// Đo trên log 31/08/2026 (bots.log, 9,6 giây): FUTURE_COMBAT_APPROACH sinh 1.307
// dòng READY->WAITING_RECEIPT với 1.077 dòng ngược lại, FOLLOW_LEADER thêm
// 580+527 dòng nữa — tổng 3.491 dòng, tất cả cùng một pending_operation.
//
// Đây không phải chuyện lọc bớt log cho gọn: dòng TASK_STATE_CHANGE đang KHAI
// SAI. Nó nói có một lần chuyển trạng thái, trong khi thứ vừa xảy ra là bộ lập
// lịch tự hỏi lại chính mình. Việc gì thật sự xong — biên nhận về, chuyến đi kết
// thúc, đổi mục tiêu — đều làm đổi PendingOperation/Receipt/Result nên vẫn ghi.
func taskReceiptPollCycle(oldState, newState TaskRuntimeState) bool {
	pollEdge := oldState.Status == TaskStatusWaitingReceipt && newState.Status == TaskStatusReady ||
		oldState.Status == TaskStatusReady && newState.Status == TaskStatusWaitingReceipt
	if !pollEdge {
		return false
	}
	return oldState.PendingOperation != "" &&
		oldState.PendingOperation == newState.PendingOperation &&
		oldState.Receipt == newState.Receipt &&
		oldState.Result == newState.Result &&
		oldState.Generation == newState.Generation &&
		taskBlockReasonClass(oldState.BlockReason) == taskBlockReasonClass(newState.BlockReason)
}

func significantTaskChange(oldState, newState TaskRuntimeState) bool {
	if taskReceiptPollCycle(oldState, newState) {
		return false
	}
	if oldState.Status != newState.Status ||
		oldState.Generation != newState.Generation {
		return true
	}
	// Trạng thái không đổi thì chỉ một lý do chặn khác HỌ mới đáng ghi.
	if taskBlockReasonClass(oldState.BlockReason) != taskBlockReasonClass(newState.BlockReason) {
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

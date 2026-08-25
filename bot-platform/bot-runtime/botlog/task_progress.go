package botlog

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	taskProgressSummaryInterval = time.Minute
	taskProgressCheckInterval   = time.Second
	taskBusinessStuckAfter      = 2 * time.Minute
	taskBusinessStuckMinSteps   = 8
	taskBusinessStuckMinEvents  = 32
)

type taskProgressReport struct {
	event     string
	keyValues []any
	error     bool
}

type trackedTaskProgress struct {
	taskID                        string
	generation                    string
	status                        string
	snapshotRevision              string
	wakeReason                    string
	pendingOperation              string
	receipt                       string
	result                        string
	periodKey                     string
	activityType                  string
	activityRunID                 string
	activityEpoch                 string
	activityParticipationRevision string
	stateSignature                string
	// cycleSignatures là tập chữ ký trạng thái đã gặp KỂ TỪ lần tiến triển
	// nghiệp vụ gần nhất. Xem taskStateCycleWindow.
	cycleSignatures     map[string]struct{}
	businessSignature   string
	lastOperation       string
	lastReceipt         string
	fsmRevisions        map[string]uint64
	lastBusinessResult  string
	initialized         bool
	businessRevision    uint64
	progressRevision    uint64
	lastProgressAt      time.Time
	eventsSinceProgress uint64
	stepsSinceProgress  uint64
	sameSnapshotSteps   uint64
	lastStepRevision    uint64
	lastStepSnapshot    string
	stuckReported       bool
}

type trackedTaskLease struct {
	signature  string
	owner      string
	generation string
	epoch      string
	acquiredAt time.Time
}

type taskProgressTracker struct {
	mu sync.Mutex

	tasks  map[string]*trackedTaskProgress
	leases map[string]trackedTaskLease

	lastSummaryAt time.Time
	nextCheckAt   time.Time

	semanticSuppressedWindow uint64
	semanticSuppressedTotal  uint64
	stepOutcomesWindow       uint64
	fsmTransitionsWindow     uint64
	leaseAcquiredWindow      uint64
	leaseReleasedWindow      uint64
	leaseTransferredWindow   uint64
	leaseHoldMaxWindow       time.Duration
}

func (tracker *taskProgressTracker) beginStep(now time.Time, taskID string,
	generation uint64) []taskProgressReport {

	if taskID == "" {
		return nil
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	state := tracker.taskLocked(taskID, now)
	generationText := strconv.FormatUint(generation, 10)
	if generation != 0 && state.generation != generationText {
		state.resetBusinessEvidence()
		state.generation = generationText
		tracker.markBusinessProgressLocked(state, now)
	}
	state.stepsSinceProgress++
	if state.lastStepRevision == state.progressRevision &&
		state.lastStepSnapshot == state.snapshotRevision {
		state.sameSnapshotSteps++
	} else {
		state.sameSnapshotSteps = 0
	}
	state.lastStepRevision = state.progressRevision
	state.lastStepSnapshot = state.snapshotRevision
	if state.wakeReason == "" {
		state.wakeReason = "scheduler_selected"
	}
	return tracker.reportsLocked(now)
}

func (tracker *taskProgressTracker) observeEvent(now time.Time, event string,
	keyValues []any, scopeTaskID string, scopeGeneration uint64) (bool, []taskProgressReport) {

	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	keep := true
	switch event {
	case "TASK_STATE_CHANGE":
		keep = tracker.observeTaskStateLocked(now, keyValues)
	case "TASK_STEP_OUTCOME":
		tracker.stepOutcomesWindow++
		tracker.observeTaskOutcomeLocked(now, keyValues)
	case "TASK_FSM_STATE_CHANGE":
		tracker.fsmTransitionsWindow++
		tracker.observeTaskActivityLocked(now, keyValues, scopeTaskID, scopeGeneration)
	case "TASK_SCHEDULER_LEASE_CHANGE":
		keep = tracker.observeLeaseLocked(now, keyValues)
	}
	return keep, tracker.reportsLocked(now)
}

func (tracker *taskProgressTracker) maybeReports(now time.Time) []taskProgressReport {
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	return tracker.reportsLocked(now)
}

func trackedTaskProgressEvent(event string) bool {
	switch event {
	case "TASK_STATE_CHANGE", "TASK_STEP_OUTCOME", "TASK_FSM_STATE_CHANGE",
		"TASK_SCHEDULER_LEASE_CHANGE":
		return true
	default:
		return false
	}
}

func (tracker *taskProgressTracker) observeTaskStateLocked(now time.Time,
	keyValues []any) bool {

	taskID := logValue(keyValues, "task_id")
	if taskID == "" {
		return true
	}
	state := tracker.taskLocked(taskID, now)
	oldStatus := state.status
	signature := taskStateSemanticSignature(keyValues)
	keep := state.stateSignature == "" || state.stateSignature != signature
	if keep {
		keep = state.observeCycleSignature(signature)
	}
	if !keep {
		tracker.semanticSuppressedWindow++
		tracker.semanticSuppressedTotal++
	}
	state.stateSignature = signature
	oldGeneration := state.generation
	tracker.updateTaskFieldsLocked(state, keyValues)
	if oldGeneration != "" && state.generation != "" && oldGeneration != state.generation {
		state.resetBusinessEvidence()
	}
	businessSignature := state.taskBusinessSignature()
	businessChanged := state.initialized && state.businessSignature != businessSignature
	if businessChanged {
		state.resetBusinessEvidence()
	}
	progressed := !state.initialized || businessChanged ||
		(state.pendingOperation != "" && state.pendingOperation != state.lastOperation) ||
		(state.receipt != "" && state.receipt != state.lastReceipt) ||
		tracker.newBusinessResultLocked(state) ||
		(taskProgressTerminal(state.status) && oldStatus != state.status)
	if state.pendingOperation != "" {
		state.lastOperation = state.pendingOperation
	}
	if state.receipt != "" {
		state.lastReceipt = state.receipt
	}
	state.initialized = true
	state.businessSignature = businessSignature
	if progressed {
		tracker.markBusinessProgressLocked(state, now)
		state.cycleSignatures = nil
	} else {
		state.eventsSinceProgress++
	}
	return keep
}

// taskStateCycleWindow là số chữ ký trạng thái KHÁC NHAU một task được phép ghi
// giữa hai lần tiến triển nghiệp vụ.
//
// Vì sao chốt một-chữ-ký cũ không đủ: nó chỉ chặn X -> X. Một task quay vòng
// qua BA trạng thái khác nhau thì chữ ký đổi ở mỗi dòng, nên không dòng nào bị
// chặn, dù cả vòng lặp không làm gì cả.
//
// Đo trên soak 25/08: FOLLOW_LEADER quay đúng vòng ba nhịp mỗi giây —
// follow_step_complete -> follow_recheck_pending -> remote_team_leader — và
// chiếm 14.000 trong 21.628 dòng TASK_STATE_CHANGE (65%), trong khi chỉ có 465
// dòng FOLLOW_IN_RANGE, tức gần như không có chuyển động thật. Ở nhịp đó,
// bots.log xoay một tệp 64 MB mỗi hai đến ba phút với 144 nhân vật; nhân lên
// 960 tài khoản là hàng trăm GB một đêm.
//
// Tám chữ ký đủ rộng cho một chuỗi nghiệp vụ thật đi qua nhiều pha mà vẫn ghi
// đủ, và đủ hẹp để một vòng lặp ba nhịp chỉ ghi ĐÚNG MỘT vòng rồi im. Số lần
// chặn vẫn được đếm và báo trong TASK_PROGRESS_SUMMARY
// (semantic_suppressed_window/total), nên vòng lặp không hề bị giấu đi.
const taskStateCycleWindow = 8

// observeCycleSignature trả về true khi chữ ký này CHƯA gặp trong vòng lặp hiện
// tại, tức dòng log đáng giữ.
func (state *trackedTaskProgress) observeCycleSignature(signature string) bool {
	if state.cycleSignatures == nil {
		state.cycleSignatures = make(map[string]struct{}, taskStateCycleWindow)
	}
	if _, seen := state.cycleSignatures[signature]; seen {
		return false
	}
	if len(state.cycleSignatures) >= taskStateCycleWindow {
		// Quá nhiều trạng thái khác nhau mà vẫn không tiến triển: đây không còn
		// là một vòng lặp ngắn nữa. Mở lại cửa sổ và ghi bình thường, thà thừa
		// log còn hơn giấu mất một chuỗi đang thực sự chạy.
		state.cycleSignatures = make(map[string]struct{}, taskStateCycleWindow)
	}
	state.cycleSignatures[signature] = struct{}{}
	return true
}

func (tracker *taskProgressTracker) observeTaskOutcomeLocked(now time.Time,
	keyValues []any) {

	taskID := logValue(keyValues, "task_id")
	if taskID == "" {
		return
	}
	state := tracker.taskLocked(taskID, now)
	oldStatus := state.status
	oldGeneration := state.generation
	tracker.updateTaskFieldsLocked(state, keyValues)
	if oldGeneration != "" && state.generation != "" && oldGeneration != state.generation {
		state.resetBusinessEvidence()
	}
	businessSignature := state.taskBusinessSignature()
	businessChanged := state.initialized && state.businessSignature != businessSignature
	if businessChanged {
		state.resetBusinessEvidence()
	}
	progressed := !state.initialized || businessChanged ||
		(state.pendingOperation != "" && state.pendingOperation != state.lastOperation) ||
		(state.receipt != "" && state.receipt != state.lastReceipt) ||
		tracker.newBusinessResultLocked(state) ||
		(taskProgressTerminal(state.status) && oldStatus != state.status)
	if state.pendingOperation != "" {
		state.lastOperation = state.pendingOperation
	}
	if state.receipt != "" {
		state.lastReceipt = state.receipt
	}
	state.initialized = true
	state.businessSignature = businessSignature
	if progressed {
		tracker.markBusinessProgressLocked(state, now)
		return
	}
	state.eventsSinceProgress++
}

func (tracker *taskProgressTracker) observeTaskActivityLocked(now time.Time,
	keyValues []any, scopeTaskID string, scopeGeneration uint64) {

	taskID := logValue(keyValues, "task_id")
	if taskID == "" {
		taskID = scopeTaskID
	}
	if taskID == "" {
		return
	}
	state := tracker.taskLocked(taskID, now)
	if state.generation == "" && scopeGeneration != 0 {
		state.generation = strconv.FormatUint(scopeGeneration, 10)
	}
	if reason := logValue(keyValues, "reason"); reason != "" {
		state.wakeReason = reason
	}
	fsm := logValue(keyValues, "fsm")
	newState := logValue(keyValues, "new_state")
	if fsm != "" && newState != "" {
		if state.fsmRevisions == nil {
			state.fsmRevisions = make(map[string]uint64)
		}
		signature := fsm + "\x1f" + newState
		if revision, seen := state.fsmRevisions[signature]; !seen || revision != state.businessRevision {
			state.fsmRevisions[signature] = state.businessRevision
			tracker.markProgressLocked(state, now)
			return
		}
	}
	state.eventsSinceProgress++
}

func (tracker *taskProgressTracker) newBusinessResultLocked(state *trackedTaskProgress) bool {
	if state == nil || !taskResultCarriesTaskProgress(state.taskID, state.result) {
		return false
	}
	if state.lastBusinessResult == state.result {
		return false
	}
	state.lastBusinessResult = state.result
	return true
}

func taskResultCarriesTaskProgress(taskID, result string) bool {
	result = strings.TrimSpace(result)
	// REFRESH_NPC_SNAPSHOT drains a bounded queue one NPC at a time. A different
	// ID is real queue progress; retrying the same ID is not, because
	// lastBusinessResult still deduplicates it in newBusinessResultLocked.
	if taskID == "REFRESH_NPC_SNAPSHOT" && strings.HasPrefix(result, "npc_id=") &&
		strings.TrimSpace(strings.TrimPrefix(result, "npc_id=")) != "" {
		return true
	}
	return taskResultCarriesProgress(result)
}

func (tracker *taskProgressTracker) observeLeaseLocked(now time.Time,
	keyValues []any) bool {

	kind := logValue(keyValues, "lease")
	if kind == "" {
		return true
	}
	if tracker.leases == nil {
		tracker.leases = make(map[string]trackedTaskLease)
	}
	newOwner := logValue(keyValues, "new_owner")
	newGeneration := logValue(keyValues, "new_generation")
	newEpoch := logValue(keyValues, "new_epoch")
	signature := strings.Join([]string{newOwner, newGeneration, newEpoch}, "\x1f")
	previous := tracker.leases[kind]
	keep := previous.signature == "" || previous.signature != signature
	if !keep {
		tracker.semanticSuppressedWindow++
		tracker.semanticSuppressedTotal++
	}
	action := strings.ToLower(logValue(keyValues, "action"))
	switch action {
	case "acquired":
		tracker.leaseAcquiredWindow++
	case "released":
		tracker.leaseReleasedWindow++
	case "transferred":
		tracker.leaseTransferredWindow++
	}
	if heldMS, err := strconv.ParseInt(logValue(keyValues, "held_ms"), 10, 64); err == nil && heldMS > 0 {
		held := time.Duration(heldMS) * time.Millisecond
		if held > tracker.leaseHoldMaxWindow {
			tracker.leaseHoldMaxWindow = held
		}
	}
	oldOwner := logValue(keyValues, "old_owner")
	if oldOwner != "" {
		tracker.taskLocked(oldOwner, now).eventsSinceProgress++
	}
	if newOwner != "" && newOwner != oldOwner {
		tracker.taskLocked(newOwner, now).eventsSinceProgress++
	}
	current := trackedTaskLease{
		signature: signature, owner: newOwner,
		generation: newGeneration, epoch: newEpoch,
	}
	if newOwner != "" {
		current.acquiredAt = now
		if previous.signature == signature && !previous.acquiredAt.IsZero() {
			current.acquiredAt = previous.acquiredAt
		}
	}
	tracker.leases[kind] = current
	return keep
}

func (tracker *taskProgressTracker) updateTaskFieldsLocked(state *trackedTaskProgress,
	keyValues []any) {

	if state == nil {
		return
	}
	if value, exists := findLogValue(keyValues, "generation"); exists {
		state.generation = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "new_status"); exists {
		state.status = strings.ToUpper(fmt.Sprint(value))
	}
	if value, exists := findLogValue(keyValues, "snapshot_revision"); exists {
		state.snapshotRevision = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "trigger_reason"); exists {
		state.wakeReason = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "pending_operation"); exists {
		state.pendingOperation = fmt.Sprint(value)
		if state.pendingOperation == "" {
			state.lastOperation = ""
		}
	}
	if value, exists := findLogValue(keyValues, "receipt"); exists {
		state.receipt = fmt.Sprint(value)
		if state.receipt == "" {
			state.lastReceipt = ""
		}
	}
	if value, exists := findLogValue(keyValues, "result"); exists {
		state.result = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "period_key"); exists {
		state.periodKey = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "activity_type"); exists {
		state.activityType = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "activity_run_id"); exists {
		state.activityRunID = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "activity_epoch"); exists {
		state.activityEpoch = fmt.Sprint(value)
	}
	if value, exists := findLogValue(keyValues, "activity_participation_revision"); exists {
		state.activityParticipationRevision = fmt.Sprint(value)
	}
}

func (tracker *taskProgressTracker) taskLocked(taskID string, now time.Time) *trackedTaskProgress {
	if tracker.tasks == nil {
		tracker.tasks = make(map[string]*trackedTaskProgress)
	}
	state := tracker.tasks[taskID]
	if state == nil {
		state = &trackedTaskProgress{taskID: taskID, lastProgressAt: now}
		tracker.tasks[taskID] = state
	}
	return state
}

func (tracker *taskProgressTracker) markProgressLocked(state *trackedTaskProgress, now time.Time) {
	state.progressRevision++
	state.lastProgressAt = now
	state.eventsSinceProgress = 0
	state.stepsSinceProgress = 0
	state.sameSnapshotSteps = 0
	state.lastStepRevision = 0
	state.lastStepSnapshot = ""
	state.stuckReported = false
}

func (tracker *taskProgressTracker) markBusinessProgressLocked(state *trackedTaskProgress,
	now time.Time) {

	state.businessRevision++
	tracker.markProgressLocked(state, now)
}

func (state *trackedTaskProgress) resetBusinessEvidence() {
	state.lastOperation = ""
	state.lastReceipt = ""
	state.lastBusinessResult = ""
	// Đổi thế hệ hoặc đổi chữ ký nghiệp vụ là một khởi đầu mới: vòng lặp cũ
	// không còn nói gì về vòng sắp tới, nên cửa sổ chặn phải mở lại.
	state.cycleSignatures = nil
}

func (tracker *taskProgressTracker) reportsLocked(now time.Time) []taskProgressReport {
	if len(tracker.tasks) == 0 {
		return nil
	}
	if tracker.lastSummaryAt.IsZero() {
		tracker.lastSummaryAt = now
	}
	if tracker.nextCheckAt.IsZero() || now.Before(tracker.nextCheckAt.Add(-taskProgressCheckInterval)) {
		tracker.nextCheckAt = now.Add(taskProgressCheckInterval)
		return nil
	}
	if now.Before(tracker.nextCheckAt) {
		return nil
	}
	tracker.nextCheckAt = now.Add(taskProgressCheckInterval)
	reports := make([]taskProgressReport, 0, 2)
	activeCount := 0
	var focus *trackedTaskProgress
	var focusAge time.Duration
	var churnFocus *trackedTaskProgress
	var churnFocusAge time.Duration
	for _, state := range tracker.tasks {
		active := taskProgressActive(state.status, state.pendingOperation)
		age := taskProgressAge(now, state.lastProgressAt)
		if active {
			activeCount++
			if focus == nil || age > focusAge {
				focus = state
				focusAge = age
			}
		}
		leaseHold := tracker.leaseHoldDurationLocked(state.taskID, now)
		churning := state.stepsSinceProgress >= taskBusinessStuckMinSteps ||
			leaseHold >= taskBusinessStuckAfter ||
			state.status == "WAITING_RECEIPT" || state.status == "WAITING_SNAPSHOT"
		if churning && (churnFocus == nil || age > churnFocusAge) {
			churnFocus = state
			churnFocusAge = age
		}
		if !taskBusinessStuckEligible(state.status) || age < taskBusinessStuckAfter ||
			!churning || state.stuckReported {
			continue
		}
		state.stuckReported = true
		reports = append(reports, taskProgressReport{
			event:     "TASK_BUSINESS_STUCK",
			error:     true,
			keyValues: tracker.taskMetricFieldsLocked(state, now, leaseHold),
		})
	}
	if now.Sub(tracker.lastSummaryAt) < taskProgressSummaryInterval {
		return reports
	}
	tracker.lastSummaryAt = now
	if focus == nil {
		focus = churnFocus
	}
	fields := []any{"task_id", "", "progress_revision", 0}
	if focus != nil {
		fields = tracker.taskMetricFieldsLocked(
			focus, now, tracker.leaseHoldDurationLocked(focus.taskID, now),
		)
	}
	fields = append(fields,
		"tracked_tasks", len(tracker.tasks),
		"active_tasks", activeCount,
		"semantic_suppressed_window", tracker.semanticSuppressedWindow,
		"semantic_suppressed_total", tracker.semanticSuppressedTotal,
		"step_outcomes_window", tracker.stepOutcomesWindow,
		"fsm_transitions_window", tracker.fsmTransitionsWindow,
		"lease_acquired_window", tracker.leaseAcquiredWindow,
		"lease_released_window", tracker.leaseReleasedWindow,
		"lease_transferred_window", tracker.leaseTransferredWindow,
		"lease_hold_max_window_ms", tracker.leaseHoldMaxWindow.Milliseconds(),
	)
	reports = append(reports, taskProgressReport{
		event: "TASK_PROGRESS_SUMMARY", keyValues: fields,
	})
	tracker.semanticSuppressedWindow = 0
	tracker.stepOutcomesWindow = 0
	tracker.fsmTransitionsWindow = 0
	tracker.leaseAcquiredWindow = 0
	tracker.leaseReleasedWindow = 0
	tracker.leaseTransferredWindow = 0
	tracker.leaseHoldMaxWindow = 0
	return reports
}

func (tracker *taskProgressTracker) taskMetricFieldsLocked(state *trackedTaskProgress,
	now time.Time, leaseHold time.Duration) []any {

	return []any{
		"task_id", state.taskID,
		"generation", state.generation,
		"status", state.status,
		"progress_revision", state.progressRevision,
		"last_progress_at", formatLogTimestamp(state.lastProgressAt),
		"progress_age_ms", taskProgressAge(now, state.lastProgressAt).Milliseconds(),
		"same_snapshot_steps", state.sameSnapshotSteps,
		"steps_since_progress", state.stepsSinceProgress,
		"events_since_progress", state.eventsSinceProgress,
		"snapshot_revision", state.snapshotRevision,
		"lease_hold_duration", leaseHold,
		"lease_hold_duration_ms", leaseHold.Milliseconds(),
		"task_wake_reason", state.wakeReason,
		"pending_operation", state.pendingOperation,
		"receipt", state.receipt,
		"result", state.result,
		"activity_participation_revision", state.activityParticipationRevision,
	}
}

func (tracker *taskProgressTracker) leaseHoldDurationLocked(taskID string, now time.Time) time.Duration {
	var maximum time.Duration
	for _, lease := range tracker.leases {
		if lease.owner != taskID || lease.acquiredAt.IsZero() || now.Before(lease.acquiredAt) {
			continue
		}
		if held := now.Sub(lease.acquiredAt); held > maximum {
			maximum = held
		}
	}
	return maximum
}

func (state *trackedTaskProgress) taskBusinessSignature() string {
	return strings.Join([]string{
		state.generation,
		state.periodKey,
		state.activityType,
		state.activityRunID,
		state.activityEpoch,
		state.activityParticipationRevision,
	}, "\x1f")
}

func taskStateSemanticSignature(keyValues []any) string {
	keys := [...]string{
		"new_status", "trigger_reason", "block_reason", "generation",
		"lease_owner", "period_key", "pending_operation", "receipt", "result",
		"activity_type", "activity_run_id", "activity_epoch",
		"activity_participation_revision",
	}
	parts := make([]string, len(keys))
	for index, key := range keys {
		parts[index] = fmt.Sprint(logValue(keyValues, key))
	}
	return strings.Join(parts, "\x1f")
}

func taskProgressAge(now, lastProgress time.Time) time.Duration {
	if lastProgress.IsZero() || now.Before(lastProgress) {
		return 0
	}
	return now.Sub(lastProgress)
}

func taskProgressActive(status, pendingOperation string) bool {
	switch strings.ToUpper(status) {
	case "READY", "RUNNING", "WAITING_RECEIPT", "WAITING_SNAPSHOT":
		return true
	case "PARKED", "COOLDOWN", "FAILED_RETRYABLE":
		return pendingOperation != ""
	default:
		return pendingOperation != ""
	}
}

func taskBusinessStuckEligible(status string) bool {
	switch strings.ToUpper(status) {
	case "READY", "RUNNING", "WAITING_RECEIPT", "WAITING_SNAPSHOT":
		return true
	default:
		// WAITING_EXTERNAL/WAITING_DATA/PARKED are waiting on another authority;
		// repeated observation is not evidence that the task itself is stuck.
		return false
	}
}

func taskProgressTerminal(status string) bool {
	switch strings.ToUpper(status) {
	case "DONE", "DONE_FOR_PERIOD", "NOT_APPLICABLE", "DEGRADED",
		"DEGRADED_NEEDS_REPAIR", "FAILED_SAFE":
		return true
	default:
		return false
	}
}

func taskResultCarriesProgress(result string) bool {
	result = strings.ToLower(strings.TrimSpace(result))
	if result == "" {
		return false
	}
	for _, noise := range [...]string{
		"failed", "failure", "false", "pending", "poll", "retry", "timeout",
		"unconfirmed", "wait=",
	} {
		if strings.Contains(result, noise) {
			return false
		}
	}
	for _, marker := range [...]string{
		"accepted", "applied", "arrived", "completed", "confirmed",
		"converted", "crafted", "created", "done", "enhanced", "equipped",
		"granted", "received", "repaired", "success",
	} {
		if strings.Contains(result, marker) {
			return true
		}
	}
	return false
}

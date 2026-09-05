package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsclock"
)

const (
	TaskIDActivityBuyback TaskID = "ACTIVITY_BUYBACK_SESSION"

	activityBuybackPriority                    = 880
	activityBuybackArbiterOwner                = "activity-buyback"
	activityBuybackCheckpointVersion     uint8 = 1
	activityBuybackDefaultSubmitTimeout        = 30 * time.Second
	activityBuybackDefaultReconnectAfter       = 2 * time.Minute
	activityBuybackDefaultJitter               = 10 * time.Minute
)

type ActivityBuybackControllerConfig struct {
	Role                    string
	ShadowEnabled           bool
	DirectEnabled           bool
	AuthoritativeHooksReady bool
	SharedPeriodLedgerReady bool
	SubmitTimeout           time.Duration
	ReconnectAfter          time.Duration
	AdmissionJitter         time.Duration
}

func (config ActivityBuybackControllerConfig) normalized() ActivityBuybackControllerConfig {
	config.Role = strings.TrimSpace(config.Role)
	if config.SubmitTimeout <= 0 {
		config.SubmitTimeout = activityBuybackDefaultSubmitTimeout
	}
	if config.ReconnectAfter <= 0 {
		config.ReconnectAfter = activityBuybackDefaultReconnectAfter
	}
	if config.AdmissionJitter <= 0 {
		config.AdmissionJitter = activityBuybackDefaultJitter
	}
	return config
}

type activityBuybackPhase uint8

const (
	activityBuybackIdle activityBuybackPhase = iota
	activityBuybackSubmit
	activityBuybackWait
	activityBuybackFenced
	activityBuybackRelease
)

func (phase activityBuybackPhase) String() string {
	switch phase {
	case activityBuybackSubmit:
		return "SUBMIT"
	case activityBuybackWait:
		return "WAIT_RECEIPT"
	case activityBuybackFenced:
		return "FENCED_UNKNOWN"
	case activityBuybackRelease:
		return "RELEASE"
	default:
		return "IDLE"
	}
}

func parseActivityBuybackPhase(value string) (activityBuybackPhase, bool) {
	switch value {
	case "IDLE":
		return activityBuybackIdle, true
	case "SUBMIT":
		return activityBuybackSubmit, true
	case "WAIT_RECEIPT":
		return activityBuybackWait, true
	case "FENCED_UNKNOWN":
		return activityBuybackFenced, true
	case "RELEASE":
		return activityBuybackRelease, true
	default:
		return activityBuybackIdle, false
	}
}

type ActivityBuybackCheckpoint struct {
	Version                   uint8
	Role                      string
	Phase                     string
	Period                    string
	DoneFor                   string
	Candidate                 adminqueue.ActivityBuybackCandidate
	RequestID                 string
	ContextAcquiredAtUnixNano int64
	SubmittedAtUnixNano       int64
	DeadlineUnixNano          int64
	UnknownSinceUnixNano      int64
	NextTryUnixNano           int64
	TerminalSuccess           bool
	TerminalReason            string
}

type ActivityBuybackController struct {
	config      ActivityBuybackControllerConfig
	log         *botlog.Logger
	operations  AdminOperations
	limiter     *OperationLimiter
	clock       *gsclock.Clock
	contextGate *RuntimeContextGate
	arbiter     *ItemOperationArbiter

	phase        activityBuybackPhase
	period       string
	doneFor      string
	candidate    adminqueue.ActivityBuybackCandidate
	requestID    string
	context      RuntimeContextToken
	acquiredAt   time.Time
	submittedAt  time.Time
	deadline     time.Time
	unknownSince time.Time
	nextTry      time.Time

	terminalSuccess bool
	terminalReason  string
	lastShadowKey   string
	lastBlockedKey  string
}

func NewActivityBuybackController(config ActivityBuybackControllerConfig, log *botlog.Logger,
	operations AdminOperations, limiter *OperationLimiter, clock *gsclock.Clock,
	contextGate *RuntimeContextGate, arbiter *ItemOperationArbiter) *ActivityBuybackController {

	return &ActivityBuybackController{
		config: config.normalized(), log: log, operations: operations, limiter: limiter,
		clock: clock, contextGate: contextGate, arbiter: arbiter,
	}
}

func ActivityBuybackTaskDefinition() TaskDefinition {
	return TaskDefinition{
		TaskID: TaskIDActivityBuyback, TaskGroup: TaskGroupMaintenance,
		Priority:            activityBuybackPriority,
		RequiredSnapshots:   []SnapshotKind{SnapshotLogin, SnapshotInventory, SnapshotServerTime, SnapshotEvent},
		RecheckSnapshots:    []SnapshotKind{SnapshotInventory, SnapshotServerTime, SnapshotEvent},
		EventConflictPolicy: EventConflictParkWhenActive,
		RequiredLeases:      []LeaseKind{}, ConflictsWithItemWorkflow: true,
		WatchdogTimeout: activityBuybackDefaultReconnectAfter,
		Description:     "one bounded historical activity buyback per shared three-hour slot",
	}
}

func (controller *ActivityBuybackController) Active() bool {
	return controller != nil && controller.phase != activityBuybackIdle
}

func (controller *ActivityBuybackController) Reconcile(context TaskContext) TaskEvaluation {
	if controller == nil {
		return activityBuybackEvaluation(TaskStatusNotApplicable, "buyback_controller_unavailable", "", time.Time{}, "", nil)
	}
	if context.Now.IsZero() {
		return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_time_unknown", "", time.Time{}, controller.period, nil)
	}
	if controller.phase == activityBuybackIdle {
		return controller.reconcileIdle(context)
	}
	if context.State.Generation == 0 {
		return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_generation_unknown", "", time.Time{}, controller.period, nil)
	}
	if controller.phase != activityBuybackRelease && controller.context.Valid() &&
		controller.context.Generation != context.State.Generation {
		controller.forceAuthoritativeReconnect(context.Now, "context_generation_changed")
		return activityBuybackEvaluation(TaskStatusWaitingExternal, "buyback_reconnect_adoption_required",
			"context_generation_changed", controller.reconnectDeadline(), controller.period, nil)
	}
	if controller.phase != activityBuybackRelease && controller.context.Valid() &&
		(controller.contextGate == nil || !controller.contextGate.OwnedBy(controller.context)) {
		controller.forceAuthoritativeReconnect(context.Now, "runtime_context_token_not_owned")
		return activityBuybackEvaluation(TaskStatusWaitingExternal, "buyback_context_orphaned",
			"runtime_context_token_not_owned", controller.reconnectDeadline(), controller.period, nil)
	}

	switch controller.phase {
	case activityBuybackSubmit:
		if !controller.nextTry.IsZero() && context.Now.Before(controller.nextTry) {
			return activityBuybackEvaluation(TaskStatusCooldown, "buyback_submit_backoff", "",
				controller.nextTry, controller.period, []LeaseKind{LeaseAction, LeaseItem})
		}
		return activityBuybackEvaluation(TaskStatusReady, "buyback_submit_ready", "", time.Time{},
			controller.period, []LeaseKind{LeaseAction, LeaseItem})
	case activityBuybackWait, activityBuybackFenced:
		return controller.reconcileReceipt(context.Now)
	case activityBuybackRelease:
		return activityBuybackEvaluation(TaskStatusReady, "buyback_terminal_release", "", time.Time{},
			controller.period, []LeaseKind{})
	default:
		controller.forceAuthoritativeReconnect(context.Now, "phase_invalid")
		return activityBuybackEvaluation(TaskStatusFailedSafe, "buyback_phase_invalid",
			controller.phase.String(), time.Time{}, controller.period, nil)
	}
}

func (controller *ActivityBuybackController) reconcileIdle(context TaskContext) TaskEvaluation {
	if !controller.config.DirectEnabled && !controller.config.ShadowEnabled {
		return activityBuybackEvaluation(TaskStatusNotApplicable, "buyback_disabled", "", time.Time{}, "", nil)
	}
	if controller.clock == nil || controller.operations == nil || controller.contextGate == nil || controller.arbiter == nil {
		return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_prerequisite_unknown", "", time.Time{}, "", nil)
	}
	clock := controller.clock.Snapshot(context.Now)
	period, known := sharedMaintenancePeriodKey(clock)
	if !known {
		return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_server_clock_unknown", "", time.Time{}, "", nil)
	}
	if controller.doneFor == period {
		return activityBuybackEvaluation(TaskStatusDoneForPeriod, "buyback_period_complete", "", time.Time{}, period, nil)
	}
	if next := controller.jitterDeadline(period, clock.ServerTime, context.Now); next.After(context.Now) {
		return activityBuybackEvaluation(TaskStatusCooldown, "buyback_deterministic_jitter", "", next, period, nil)
	}
	if !controller.config.AuthoritativeHooksReady || !controller.config.SharedPeriodLedgerReady {
		reason := "activity_hooks_not_ready"
		if controller.config.AuthoritativeHooksReady {
			reason = "shared_period_ledger_not_ready"
		}
		controller.logBlocked(period, reason)
		return activityBuybackEvaluation(TaskStatusFailedSafe, "buyback_deployment_blocked", reason,
			time.Time{}, period, nil)
	}
	if snapshot, ok := taskServerSnapshot(context.Snapshot); ok {
		if !snapshot.Event.ActivityKnown {
			return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_activity_gate_unknown", "",
				time.Time{}, period, nil)
		}
		if snapshot.Event.ActivityGate != "" && snapshot.Event.ActivityGate != ActivityGateNormal {
			return activityBuybackEvaluation(TaskStatusParked, "buyback_live_event_reserved",
				string(snapshot.Event.ActivityGate), time.Time{}, period, nil)
		}
	}
	if held := controller.contextGate.State(); held.Held() {
		return activityBuybackEvaluation(TaskStatusParked, "buyback_context_busy", string(held.Owner),
			time.Time{}, period, nil)
	}
	if controller.arbiter.Busy() && !controller.arbiter.OwnedBy(activityBuybackArbiterOwner) {
		return activityBuybackEvaluation(TaskStatusParked, "buyback_item_arbiter_busy", controller.arbiter.Owner(),
			time.Time{}, period, nil)
	}
	candidate, found, reason := controller.operations.NextActivityBuyback(controller.config.Role, clock.ServerTime)
	if !found {
		switch reason {
		case "no_covered_inactive_day":
			controller.doneFor = period
			return activityBuybackEvaluation(TaskStatusDoneForPeriod, "buyback_no_candidate", reason,
				time.Time{}, period, nil)
		case "candidate_snapshot_pending", "activity_coverage_unavailable":
			return activityBuybackEvaluation(TaskStatusWaitingData, "buyback_candidate_pending", reason,
				context.Now.Add(taskPollInterval), period, nil)
		default:
			return activityBuybackEvaluation(TaskStatusFailedSafe, "buyback_candidate_rejected", reason,
				time.Time{}, period, nil)
		}
	}
	if !candidate.Valid() || candidate.RequestID == "" ||
		candidate.RequestID != candidate.DeterministicRequestID(controller.config.Role) {
		return activityBuybackEvaluation(TaskStatusFailedSafe, "buyback_candidate_invalid", reason,
			time.Time{}, period, nil)
	}
	if controller.config.ShadowEnabled && !controller.config.DirectEnabled {
		key := period + ":" + candidate.RequestID
		if key != controller.lastShadowKey {
			controller.lastShadowKey = key
			controller.event("ACTIVITY_BUYBACK_SHADOW_PLAN", "period", period,
				"activity", candidate.Activity, "target_day", candidate.TargetDay,
				"request_id", candidate.RequestID, "candidate_reason", reason)
		}
		controller.doneFor = period
		return activityBuybackEvaluation(TaskStatusDoneForPeriod, "buyback_shadow_only", "",
			time.Time{}, period, nil)
	}
	controller.period = period
	controller.candidate = candidate
	controller.requestID = candidate.RequestID
	controller.terminalReason = ""
	controller.terminalSuccess = false
	controller.unknownSince = time.Time{}
	if candidate.InFlight {
		if !controller.ensureOwnership(context.State.Generation, context.Now, "adopt_in_flight") {
			return activityBuybackEvaluation(TaskStatusParked, "buyback_context_busy", "",
				context.Now.Add(taskPollInterval), period, nil)
		}
		controller.submittedAt = context.Now
		controller.deadline = context.Now.Add(controller.config.SubmitTimeout)
		controller.setPhase(activityBuybackWait, "existing_effect")
		return activityBuybackEvaluation(TaskStatusWaitingReceipt, "buyback_existing_effect", reason,
			controller.deadline, period, []LeaseKind{LeaseItem})
	}
	controller.setPhase(activityBuybackSubmit, "candidate_selected")
	return activityBuybackEvaluation(TaskStatusReady, "buyback_candidate_selected", reason,
		time.Time{}, period, []LeaseKind{LeaseAction, LeaseItem})
}

func (controller *ActivityBuybackController) Step(context TaskStepContext) TaskStepResult {
	if controller == nil {
		return activityBuybackStep(TaskStatusFailedSafe, "buyback_controller_unavailable", "", time.Time{}, "", nil)
	}
	if controller.phase != activityBuybackRelease &&
		(!controller.config.DirectEnabled || !controller.config.AuthoritativeHooksReady ||
			!controller.config.SharedPeriodLedgerReady) {
		return activityBuybackStep(TaskStatusFailedSafe, "buyback_mutation_gate_closed", "",
			time.Time{}, controller.period, nil)
	}
	switch controller.phase {
	case activityBuybackSubmit:
		return controller.stepSubmit(context)
	case activityBuybackRelease:
		return controller.stepRelease(context.Now)
	default:
		return activityBuybackReconcileWaitStep(context, controller.period)
	}
}

func (controller *ActivityBuybackController) stepSubmit(context TaskStepContext) TaskStepResult {
	if !activityBuybackLeaseHeld(context, LeaseAction) || !activityBuybackLeaseHeld(context, LeaseItem) {
		if controller.context.Valid() {
			controller.forceAuthoritativeReconnect(context.Now, "scheduler_lease_missing")
			return activityBuybackStep(TaskStatusFailedSafe, "buyback_lease_missing",
				"submit_requires_action_item", time.Time{}, controller.period, nil)
		}
		return activityBuybackStep(TaskStatusFailedSafe, "buyback_lease_missing", "submit_requires_action_item",
			time.Time{}, controller.period, nil)
	}
	if !controller.candidate.Valid() || controller.candidate.RequestID != controller.requestID {
		controller.beginRelease(false, "candidate_identity_changed")
		return activityBuybackStep(TaskStatusReady, "buyback_release_due", "candidate_invalid",
			time.Time{}, controller.period, nil)
	}
	if !allowItemAction(controller.limiter, context.Now) {
		return activityBuybackStep(TaskStatusCooldown, "buyback_submit_throttled", "",
			context.Now.Add(taskPollInterval), controller.period, nil)
	}
	if !controller.ensureOwnership(context.State.Generation, context.Now, "submit") {
		return activityBuybackStep(TaskStatusParked, "buyback_context_busy", "",
			context.Now.Add(taskPollInterval), controller.period, nil)
	}
	// Persist an attempted/fenced state before entering the queue call. A panic,
	// fsync error, or close error may happen after the deterministic row exists.
	controller.submittedAt = context.Now
	controller.deadline = context.Now.Add(controller.config.SubmitTimeout)
	controller.nextTry = time.Time{}
	controller.fence(context.Now, "submit_attempt_started", false)
	if controller.operations == nil {
		controller.event("ACTIVITY_BUYBACK_SUBMIT_UNKNOWN", "period", controller.period,
			"request_id", controller.requestID, "error", "operation_dependency_missing")
		return activityBuybackStep(TaskStatusFailedSafe, "buyback_submit_unavailable",
			"operation_dependency_missing", time.Time{}, controller.period, nil)
	}
	requestID, err := controller.operations.RequestActivityBuybackDay(controller.config.Role,
		controller.candidate, context.Now)
	if err != nil {
		controller.event("ACTIVITY_BUYBACK_SUBMIT_UNKNOWN", "period", controller.period,
			"request_id", controller.requestID, "error", err)
		return activityBuybackStep(TaskStatusWaitingReceipt, "buyback_submit_unknown", err.Error(),
			controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
	}
	if requestID != controller.requestID {
		controller.fence(context.Now, "request_id_mismatch", false)
		return activityBuybackStep(TaskStatusWaitingReceipt, "buyback_submit_unknown", "request_id_mismatch",
			controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
	}
	controller.unknownSince = time.Time{}
	controller.setPhase(activityBuybackWait, "operation_submitted")
	controller.event("ACTIVITY_BUYBACK_SUBMITTED", "period", controller.period,
		"activity", controller.candidate.Activity, "target_day", controller.candidate.TargetDay,
		"request_id", requestID)
	return activityBuybackStep(TaskStatusWaitingReceipt, "buyback_receipt_pending", "",
		controller.deadline, controller.period, []LeaseKind{LeaseItem})
}

func (controller *ActivityBuybackController) reconcileReceipt(now time.Time) TaskEvaluation {
	status, detail, tracking := inspectAdminOperation(controller.operations, controller.requestID)
	if tracking == adminOperationTrackingReceipt {
		controller.beginRelease(status == "OK", "operation_"+strings.ToLower(status))
		controller.event("ACTIVITY_BUYBACK_RECEIPT", "period", controller.period,
			"request_id", controller.requestID, "status", status, "detail", detail)
		return activityBuybackEvaluation(TaskStatusReady, "buyback_release_due", detail,
			time.Time{}, controller.period, nil)
	}
	effectPhase, effectFound := 0, false
	if reader, ok := controller.operations.(ActivityBuybackEffectReader); ok && controller.requestID != "" {
		effectPhase, effectFound = reader.ActivityBuybackEffectPhase(
			controller.config.Role, controller.requestID, now)
	}
	if effectFound && effectPhase >= adminqueue.ActivityBuybackEffectDone {
		controller.beginRelease(true, "effect_ledger_done")
		controller.event("ACTIVITY_BUYBACK_EFFECT_RECONCILED", "period", controller.period,
			"request_id", controller.requestID, "effect_phase", effectPhase,
			"receipt_found", false)
		return activityBuybackEvaluation(TaskStatusReady, "buyback_release_due",
			"authoritative_effect_ledger_done", time.Time{}, controller.period, nil)
	}
	if controller.phase == activityBuybackWait &&
		(controller.deadline.IsZero() || !now.Before(controller.deadline)) {
		if tracking == adminOperationTrackingMissing {
			controller.fence(now, "receipt_timeout", false)
		} else {
			controller.deadline = now.Add(taskPollInterval)
		}
	}
	result := "waiting"
	if controller.phase == activityBuybackFenced {
		result = "mutation_unknown_no_resend"
		if !now.Before(controller.reconnectDeadline()) {
			result = "reconnect_required"
		}
	}
	if effectFound {
		result = fmt.Sprintf("effect_phase_%d_receipt_pending", effectPhase)
	}
	return activityBuybackEvaluation(TaskStatusWaitingReceipt, "buyback_receipt_reconcile", result,
		controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
}

func (controller *ActivityBuybackController) beginRelease(success bool, reason string) {
	// [GAMESTATE 2026-09-05] Mua lại hoạt động chỉ được ghi khi server đã xác
	// nhận thành công (success=true); ngày lấy theo server clock của controller.
	if success && controller.config.Role != "" {
		if day := gameStateServerDay(time.Now()); day != "" {
			gameStateMarkDailyDone(controller.config.Role, day, "buyback_done")
		}
	}
	controller.terminalSuccess = success
	controller.terminalReason = reason
	controller.unknownSince = time.Time{}
	controller.setPhase(activityBuybackRelease, reason)
}

func (controller *ActivityBuybackController) stepRelease(now time.Time) TaskStepResult {
	if controller.context.Valid() {
		if controller.contextGate != nil && controller.contextGate.OwnedBy(controller.context) {
			if !controller.contextGate.Release(controller.context,
				RuntimeContextReleaseProof{TerminalObserved: true, Reason: controller.terminalReason}) {
				controller.unknownSince = now.Add(-controller.config.ReconnectAfter)
				return activityBuybackStep(TaskStatusFailedSafe, "buyback_context_release_failed",
					controller.terminalReason, time.Time{}, controller.period, nil)
			}
		} else {
			controller.event("ACTIVITY_BUYBACK_CONTEXT_RELEASE_LOST", "period", controller.period,
				"request_id", controller.requestID, "reason", controller.terminalReason)
		}
	}
	if controller.arbiter != nil {
		controller.arbiter.Release(activityBuybackArbiterOwner)
	}
	period := controller.period
	controller.doneFor = period
	controller.event("ACTIVITY_BUYBACK_PERIOD_TERMINAL", "period", period,
		"success", controller.terminalSuccess, "reason", controller.terminalReason,
		"activity", controller.candidate.Activity, "target_day", controller.candidate.TargetDay,
		"request_id", controller.requestID)
	controller.resetActive()
	return activityBuybackStep(TaskStatusDoneForPeriod, "buyback_period_complete", "",
		time.Time{}, period, nil)
}

func (controller *ActivityBuybackController) ensureOwnership(generation uint64, now time.Time, phase string) bool {
	if controller.contextGate == nil || controller.arbiter == nil || generation == 0 || now.IsZero() {
		return false
	}
	if controller.context.Valid() {
		if controller.context.Generation != generation || !controller.contextGate.OwnedBy(controller.context) {
			return false
		}
		if !controller.arbiter.Acquire(activityBuybackArbiterOwner, now) {
			return false
		}
		controller.contextGate.UpdatePhase(controller.context, phase)
		return true
	}
	if controller.contextGate.State().Held() || !controller.arbiter.Acquire(activityBuybackArbiterOwner, now) {
		return false
	}
	token, acquired := controller.contextGate.Acquire(ContextBuyback, TaskIDActivityBuyback,
		controller.contextKey(), generation, phase, now)
	if !acquired {
		controller.arbiter.Release(activityBuybackArbiterOwner)
		return false
	}
	controller.context = token
	controller.acquiredAt = now
	return true
}

func (controller *ActivityBuybackController) contextKey() string {
	return fmt.Sprintf("buyback:%s:%s:%s", controller.config.Role, controller.period,
		controller.candidate.RequestID)
}

func (controller *ActivityBuybackController) setPhase(next activityBuybackPhase, reason string) {
	if controller.phase == next {
		return
	}
	previous := controller.phase
	controller.phase = next
	if controller.context.Valid() && controller.contextGate != nil {
		controller.contextGate.UpdatePhase(controller.context, next.String())
	}
	controller.event("ACTIVITY_BUYBACK_PHASE_CHANGE", "old_phase", previous.String(),
		"new_phase", next.String(), "period", controller.period,
		"request_id", controller.requestID, "reason", reason)
}

func (controller *ActivityBuybackController) fence(now time.Time, reason string, immediateReconnect bool) {
	if immediateReconnect {
		controller.unknownSince = now.Add(-controller.config.ReconnectAfter)
	} else if controller.unknownSince.IsZero() {
		controller.unknownSince = now
	}
	controller.setPhase(activityBuybackFenced, reason)
	controller.event("ACTIVITY_BUYBACK_MUTATION_FENCED", "period", controller.period,
		"request_id", controller.requestID, "reason", reason,
		"immediate_reconnect", immediateReconnect)
}

func (controller *ActivityBuybackController) forceAuthoritativeReconnect(now time.Time, reason string) {
	controller.fence(now, reason, true)
}

func (controller *ActivityBuybackController) jitterDeadline(period string, serverTime, localNow time.Time) time.Time {
	if controller.config.AdmissionJitter <= 0 || period == "" || serverTime.IsZero() || localNow.IsZero() {
		return localNow
	}
	start, err := time.ParseInLocation("20060102-15", period, serverTime.Location())
	if err != nil {
		return localNow
	}
	hash := uint64(14695981039346656037)
	for _, value := range []string{strings.ToLower(controller.config.Role), period, string(TaskIDActivityBuyback)} {
		for index := 0; index < len(value); index++ {
			hash ^= uint64(value[index])
			hash *= 1099511628211
		}
	}
	target := start.Add(time.Duration(hash % uint64(controller.config.AdmissionJitter)))
	if !target.After(serverTime) {
		return localNow
	}
	return localNow.Add(target.Sub(serverTime))
}

func (controller *ActivityBuybackController) reconnectDeadline() time.Time {
	if controller.unknownSince.IsZero() {
		return controller.deadline
	}
	return controller.unknownSince.Add(controller.config.ReconnectAfter)
}

func (controller *ActivityBuybackController) NeedsReconnect(now time.Time) bool {
	return controller != nil && !controller.unknownSince.IsZero() &&
		!now.Before(controller.unknownSince.Add(controller.config.ReconnectAfter))
}

func (controller *ActivityBuybackController) Recover(context TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil && controller.Active() {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "buyback_authoritative_reconcile"}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "buyback_read_only_retry"}
}

func (controller *ActivityBuybackController) Checkpoint() ActivityBuybackCheckpoint {
	if controller == nil {
		return ActivityBuybackCheckpoint{}
	}
	return ActivityBuybackCheckpoint{
		Version: activityBuybackCheckpointVersion, Role: controller.config.Role,
		Phase: controller.phase.String(), Period: controller.period, DoneFor: controller.doneFor,
		Candidate: controller.candidate, RequestID: controller.requestID,
		ContextAcquiredAtUnixNano: unixNano(controller.acquiredAt),
		SubmittedAtUnixNano:       unixNano(controller.submittedAt), DeadlineUnixNano: unixNano(controller.deadline),
		UnknownSinceUnixNano: unixNano(controller.unknownSince), NextTryUnixNano: unixNano(controller.nextTry),
		TerminalSuccess: controller.terminalSuccess, TerminalReason: controller.terminalReason,
	}
}

func (controller *ActivityBuybackController) Restore(checkpoint ActivityBuybackCheckpoint,
	generation uint64, now time.Time) error {
	if controller == nil {
		return fmt.Errorf("activity buyback controller is nil")
	}
	if controller.Active() || controller.context.Valid() {
		return fmt.Errorf("activity buyback controller is already active")
	}
	if checkpoint.Version != activityBuybackCheckpointVersion {
		return fmt.Errorf("activity buyback checkpoint version %d is unsupported", checkpoint.Version)
	}
	if checkpoint.Role != "" &&
		!strings.EqualFold(strings.TrimSpace(checkpoint.Role), controller.config.Role) {
		return fmt.Errorf("activity buyback checkpoint role mismatch")
	}
	if generation == 0 || now.IsZero() {
		return fmt.Errorf("activity buyback restore generation or time is invalid")
	}
	phase, valid := parseActivityBuybackPhase(checkpoint.Phase)
	if !valid {
		return fmt.Errorf("activity buyback checkpoint phase %q is invalid", checkpoint.Phase)
	}
	controller.doneFor = checkpoint.DoneFor
	if phase == activityBuybackIdle {
		return nil
	}
	if !controller.config.DirectEnabled || !controller.config.AuthoritativeHooksReady ||
		!controller.config.SharedPeriodLedgerReady {
		return fmt.Errorf("activity buyback active checkpoint is disabled by mutation policy")
	}
	if checkpoint.Period == "" || !checkpoint.Candidate.Valid() || checkpoint.RequestID == "" ||
		checkpoint.Candidate.RequestID != checkpoint.RequestID ||
		checkpoint.RequestID != checkpoint.Candidate.DeterministicRequestID(controller.config.Role) {
		return fmt.Errorf("activity buyback checkpoint identity is invalid")
	}
	controller.period = checkpoint.Period
	controller.candidate = checkpoint.Candidate
	controller.requestID = checkpoint.RequestID
	controller.acquiredAt = timeFromUnixNano(checkpoint.ContextAcquiredAtUnixNano)
	controller.submittedAt = timeFromUnixNano(checkpoint.SubmittedAtUnixNano)
	controller.deadline = timeFromUnixNano(checkpoint.DeadlineUnixNano)
	controller.unknownSince = timeFromUnixNano(checkpoint.UnknownSinceUnixNano)
	controller.nextTry = timeFromUnixNano(checkpoint.NextTryUnixNano)
	controller.terminalSuccess = checkpoint.TerminalSuccess
	controller.terminalReason = checkpoint.TerminalReason
	if phase == activityBuybackWait || phase == activityBuybackFenced ||
		phase == activityBuybackSubmit && !controller.submittedAt.IsZero() {
		phase = activityBuybackFenced
		// The new login is the authoritative wake-up. Re-arm from now so the
		// controller can reconcile this session before another recovery deadline.
		controller.unknownSince = now
	} else if phase == activityBuybackRelease {
		// Release is already terminal reconciliation. Carrying the old unknown
		// fence into the new generation would request reconnect forever before
		// the release step gets a chance to drop its context.
		controller.unknownSince = time.Time{}
		controller.nextTry = time.Time{}
	} else if phase == activityBuybackSubmit {
		controller.unknownSince = time.Time{}
		controller.nextTry = time.Time{}
	}
	controller.phase = phase
	if controller.contextGate == nil || controller.arbiter == nil || controller.contextGate.State().Held() ||
		!controller.arbiter.Acquire(activityBuybackArbiterOwner, now) {
		controller.resetActive()
		return fmt.Errorf("activity buyback restore ownership is unavailable")
	}
	token, adopted := controller.contextGate.Adopt(ContextBuyback, TaskIDActivityBuyback,
		controller.contextKey(), generation, phase.String(), controller.acquiredAt, now)
	if !adopted {
		controller.arbiter.Release(activityBuybackArbiterOwner)
		controller.resetActive()
		return fmt.Errorf("activity buyback restore context adoption failed")
	}
	controller.context = token
	controller.event("ACTIVITY_BUYBACK_CONTEXT_RESTORED", "period", controller.period,
		"phase", phase.String(), "generation", generation,
		"request_id", controller.requestID, "resubmit_allowed", false)
	return nil
}

func (controller *ActivityBuybackController) resetActive() {
	controller.phase = activityBuybackIdle
	controller.period = ""
	controller.candidate = adminqueue.ActivityBuybackCandidate{}
	controller.requestID = ""
	controller.context = RuntimeContextToken{}
	controller.acquiredAt = time.Time{}
	controller.submittedAt = time.Time{}
	controller.deadline = time.Time{}
	controller.unknownSince = time.Time{}
	controller.nextTry = time.Time{}
	controller.terminalSuccess = false
	controller.terminalReason = ""
}

func (controller *ActivityBuybackController) logBlocked(period, reason string) {
	key := period + ":" + reason
	if key == controller.lastBlockedKey {
		return
	}
	controller.lastBlockedKey = key
	controller.event("ACTIVITY_BUYBACK_DEPLOYMENT_BLOCKED", "period", period,
		"reason", reason, "direct_enabled", controller.config.DirectEnabled)
}

func (controller *ActivityBuybackController) event(name string, fields ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func activityBuybackLeaseHeld(context TaskStepContext, kind LeaseKind) bool {
	lease := context.Leases.Lease(kind)
	return lease.Held() && lease.Owner == TaskIDActivityBuyback && lease.Generation == context.State.Generation
}

func activityBuybackEvaluation(status TaskStatus, reason, block string, next time.Time,
	period string, leases []LeaseKind) TaskEvaluation {
	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RequiredLeases: leases,
		PendingOperation: activityBuybackPendingOperation(status, reason), Result: block,
	}
}

func activityBuybackStep(status TaskStatus, reason, block string, next time.Time,
	period string, retain []LeaseKind) TaskStepResult {
	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period,
		PendingOperation: activityBuybackPendingOperation(status, reason), Result: block,
		RetainLeases: retain,
	}
}

func activityBuybackReconcileWaitStep(context TaskStepContext, period string) TaskStepResult {
	reason := context.State.TriggerReason
	if reason == "" {
		reason = "buyback_reconcile_wait"
	}
	return TaskStepResult{
		Status: TaskStatusWaitingReceipt, TriggerReason: reason,
		BlockReason: context.State.BlockReason, NextEligibleAt: context.Now.Add(taskPollInterval),
		PeriodKey: period, PendingOperation: string(TaskIDActivityBuyback),
		Receipt: context.State.Receipt, Result: context.State.Result,
		RetainLeases: []LeaseKind{LeaseItem},
	}
}

func activityBuybackPendingOperation(status TaskStatus, reason string) string {
	if status == TaskStatusWaitingReceipt || reason == "buyback_receipt_reconcile" {
		return string(TaskIDActivityBuyback)
	}
	return ""
}

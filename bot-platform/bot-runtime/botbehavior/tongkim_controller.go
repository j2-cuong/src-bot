package botbehavior

import (
	"fmt"
	"hash/fnv"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

const (
	tongKimPollInterval    = 500 * time.Millisecond
	tongKimInspectInterval = 2 * time.Second
	// Admission and reward transitions stay on the short poll cadence. Once a
	// role owns an ACTIVE native run, INSPECT is only a heartbeat and must not
	// make every bot invoke the Lua bridge in the same two-second wave.
	tongKimActiveInspectMin = 10 * time.Second
	tongKimActiveInspectMax = 15 * time.Second
	tongKimSendTimeout      = 8 * time.Second
	tongKimRetryInterval    = 2 * time.Second
	tongKimBusyRetryBase    = 3 * time.Second
	tongKimBusyRetryCap     = 30 * time.Second
	tongKimWatchdog         = 2 * time.Minute
)

var tongKimTaskIDs = [...]TaskID{
	TaskIDFutureTKCreateTeam,
	TaskIDFutureTKRegister,
	TaskIDFutureTKMove,
	TaskIDFutureTKCombat,
	TaskIDFutureTKReward,
}

type TongKimController struct {
	bot  *Bot
	send Sender

	window      gsactivity.Window
	callback    gsscript.TongKimCallback
	hasReply    bool
	waiting     string
	waitingTask TaskID
	deadline    time.Time
	nextPoll    time.Time
	retryAt     time.Time
	retries     int

	// rearCampSince là lần đầu bot quan sát thấy mình đứng trong Hậu Doanh.
	// Đó là mốc đo cho hạn nghỉ 5 giây của cổng; xem tongKimGateRestReady.
	rearCampSince time.Time
}

func NewTongKimController(bot *Bot, send Sender) *TongKimController {
	return &TongKimController{bot: bot, send: send}
}

func (controller *TongKimController) HandleScriptCallback(event gsscript.CallbackEvent,
	now time.Time) bool {

	if controller == nil {
		return false
	}
	callback, matched, err := gsscript.ParseTongKimCallback(event)
	if !matched {
		return false
	}
	if err != nil {
		controller.event("TONG_KIM_CALLBACK_REJECTED", "error", err)
		return true
	}
	window, selected := controller.occurrenceWindow()
	if !selected || callback.Occurrence != window.OccurrenceID ||
		callback.ScheduleRevision != window.ScheduleRevision {
		controller.event("TONG_KIM_CALLBACK_IGNORED", "reason", "occurrence_mismatch",
			"callback_occurrence", callback.Occurrence,
			"callback_schedule_revision", callback.ScheduleRevision)
		return true
	}
	if controller.hasReply && controller.callback.Occurrence == callback.Occurrence &&
		controller.callback.ScheduleRevision == callback.ScheduleRevision {
		if callback.Revision < controller.callback.Revision {
			return true
		}
		if callback.Revision == controller.callback.Revision &&
			(controller.waiting == "" || callback.Action != controller.waiting) {
			return true
		}
	}
	if controller.waiting != "" && callback.Action != controller.waiting {
		controller.event("TONG_KIM_CALLBACK_IGNORED", "reason", "action_mismatch",
			"waiting_action", controller.waiting, "callback_action", callback.Action)
		return true
	}
	controller.window = window
	controller.callback = callback
	controller.hasReply = true
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	if callback.Status == "MOVED" {
		controller.nextPoll = now.Add(tongKimBusyRetryBase)
	} else if callback.Phase == "ACTIVE" && (callback.Status == "OK" ||
		callback.Status == "JOINED" || callback.Status == "ALREADY_JOINED") {
		// Keep the heartbeat cadence deterministic per role and occurrence so a
		// fleet restart does not collapse even the first ACTIVE inspect into one
		// wave after simultaneous registration callbacks.
		controller.nextPoll = controller.nextActiveInspectAt(callback, window, now)
	} else {
		controller.nextPoll = now.Add(tongKimInspectInterval)
	}
	controller.applyRetryPolicy(callback, now)
	controller.event("TONG_KIM_CALLBACK", "action", callback.Action, "status", callback.Status,
		"occurrence_id", callback.Occurrence, "run_id", callback.RunID,
		"epoch", callback.Epoch, "revision", callback.Revision, "phase", callback.Phase,
		"map_id", callback.MapID, "mission_state", callback.MissionState,
		"equipment_ready", callback.EquipmentReady, "reason", callback.Reason)
	if tongKimServerRejected(callback, window, now) {
		controller.bot.rejectActivityOccurrence(window, now,
			"server_"+callback.Status+":"+callback.Reason)
		return true
	}
	if !controller.hasEquivalentEvidence(callback) {
		controller.observeCallback(callback, now)
	}
	return true
}

func (controller *TongKimController) nextActiveInspectAt(callback gsscript.TongKimCallback,
	window gsactivity.Window, now time.Time) time.Time {

	next := now.Add(controller.activeInspectInterval(callback))
	if window.EndAt.IsZero() {
		return next
	}
	if !now.Before(window.EndAt) {
		return now.Add(tongKimInspectInterval)
	}
	if window.EndAt.Before(next) {
		return window.EndAt
	}
	return next
}

// activeInspectInterval returns a stable delay in [10s, 15s]. The role and
// occurrence identity are local, durable inputs; no wall-clock randomness is
// needed, and all roles still receive a different slot for a given run.
func (controller *TongKimController) activeInspectInterval(callback gsscript.TongKimCallback) time.Duration {
	role := ""
	if controller != nil && controller.bot != nil {
		role = controller.bot.role
	}
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "tong-kim-active-inspect-v1\x00%s\x00%s\x00%d",
		role, callback.Occurrence, callback.ScheduleRevision)
	span := tongKimActiveInspectMax - tongKimActiveInspectMin
	if span <= 0 {
		return tongKimActiveInspectMin
	}
	steps := uint64(span/time.Millisecond) + 1
	return tongKimActiveInspectMin + time.Duration(uint64(hash.Sum32())%steps)*time.Millisecond
}

func (controller *TongKimController) observeCallback(callback gsscript.TongKimCallback,
	now time.Time) {

	if controller == nil || controller.bot == nil || callback.RunID == "" || callback.Epoch == 0 {
		return
	}
	binding := gsactivity.RunBinding{
		Activity: gsactivity.ActivityTongKim, OccurrenceID: callback.Occurrence,
		RunID: callback.RunID, Epoch: callback.Epoch,
	}
	var kind gsactivity.EvidenceKind
	switch callback.Phase {
	case "ADMISSION":
		kind = gsactivity.EvidenceAdmissionStarted
	case "ACTIVE":
		kind = gsactivity.EvidenceRoleActive
	case "CLOSING":
		kind = gsactivity.EvidenceRoleClosing
	case "RELEASED":
		kind = gsactivity.EvidenceRoleReleased
	case "SELECTED", "IDLE":
		// SELECTED is the server's query result for this calendar occurrence.
		// It does not prove that this role owns a native battlefield run.
		return
	default:
		return
	}
	_, accepted := controller.bot.ObservePhase7Evidence(gsactivity.Evidence{
		Kind: kind, Activity: gsactivity.ActivityTongKim,
		OccurrenceID: callback.Occurrence, Binding: binding,
		Revision: callback.Revision, ObservedAt: now,
	}, now)
	if !accepted {
		controller.event("TONG_KIM_EVIDENCE_REJECTED", "kind", kind,
			"run_id", callback.RunID, "revision", callback.Revision)
	}
}

func (controller *TongKimController) register() error {
	if controller == nil || controller.bot == nil || controller.bot.scheduler == nil ||
		!controller.bot.config.Phase7Enabled || !controller.bot.config.Phase7TongKimEnabled {
		return nil
	}
	for _, id := range tongKimTaskIDs {
		definition, ok := FutureTaskDefinition(id)
		if !ok {
			return fmt.Errorf("Tong Kim task definition missing: %s", id)
		}
		definition.Dependencies = nil
		definition.SafeZoneRequired = false
		definition.WatchdogTimeout = tongKimWatchdog
		definition.Priority = tongKimPriority(id)
		if id == TaskIDFutureTKCreateTeam || id == TaskIDFutureTKRegister {
			// Bootstrap query/register runs from the selected calendar occurrence;
			// the exact activity binding only exists after the authoritative reply.
			definition.RequiredActivityType = ActivityNone
			definition.EventConflictPolicy = EventConflictAllow
		}
		if err := controller.bot.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				return controller.reconcile(id, context)
			},
			Step: func(context TaskStepContext) TaskStepResult {
				return controller.step(id, context)
			},
			Recover: controller.recover,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (controller *TongKimController) reconcile(id TaskID, context TaskContext) TaskEvaluation {
	if controller == nil || controller.bot == nil || controller.send == nil {
		return taskParked("tong_kim_controller_unavailable")
	}
	window, selected := controller.occurrenceWindow()
	owned := controller.bindingOwned()
	if !selected {
		return taskNotApplicable("tong_kim_occurrence_inactive")
	}
	if !owned {
		serverNow, clockReason := controller.authoritativeServerNow(context.Now)
		if clockReason != "" {
			return taskWaitingData(clockReason)
		}
		if !tongKimWindowAdmissionOpen(window, serverNow) {
			return taskNotApplicable("tong_kim_occurrence_inactive")
		}
		if controller.worldBossHandoffBlocked(serverNow) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "tong_kim_wait_world_boss_end",
				BlockReason:    "accepted_world_boss_occurrence_active",
				NextEligibleAt: context.Now.Add(tongKimPollInterval),
				PeriodKey:      window.OccurrenceID}
		}
		// Tới lượt mình rồi mới gọi. Xem tongKimAdmissionDelayFor.
		if openAt, ready := controller.tongKimAdmissionStaggerReady(window, serverNow); !ready {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "tong_kim_admission_staggered",
				BlockReason:   "admission_stagger_slot",
				NextEligibleAt: context.Now.Add(
					minDuration(openAt.Sub(serverNow), tongKimBusyRetryCap)),
				PeriodKey: window.OccurrenceID}
		}
		readiness := controller.bot.refreshActivityReadiness(window, serverNow, context.Now)
		if readiness.Decision == activityReadinessPending {
			return taskWaitingData(readiness.Reason)
		}
		if readiness.Decision != activityReadinessReady {
			return taskNotApplicable("tong_kim_occurrence_skipped:" + readiness.Reason)
		}
	}
	if controller.hasReply && (controller.callback.Occurrence != window.OccurrenceID ||
		controller.callback.ScheduleRevision != window.ScheduleRevision) {
		controller.reset(window)
	}
	if controller.waiting != "" {
		if id != controller.waitingTask {
			return taskParked("tong_kim_request_owned_by:" + string(controller.waitingTask))
		}
		if !controller.deadline.IsZero() && !context.Now.Before(controller.deadline) {
			controller.waiting = ""
			controller.waitingTask = ""
			controller.deadline = time.Time{}
			return controller.readyAction(window, "tong_kim_receipt_timeout_inspect", "INSPECT")
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "tong_kim_receipt_pending", BlockReason: controller.waiting,
			NextEligibleAt: minTime(context.Now.Add(tongKimPollInterval), controller.deadline),
			PeriodKey:      window.OccurrenceID, PendingOperation: "tong_kim:" + controller.waiting,
			Receipt: controller.waiting}
	}
	if (id == TaskIDFutureTKCombat || id == TaskIDFutureTKReward) && owned &&
		!window.EndAt.IsZero() && !context.Now.Before(window.EndAt) &&
		controller.callback.Phase != "CLOSING" && controller.callback.Phase != "RELEASED" &&
		(controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll)) {
		return controller.readyAction(window, "tong_kim_owned_run_inspect_after_schedule", "INSPECT")
	}

	switch id {
	case TaskIDFutureTKCreateTeam:
		if !controller.hasReply {
			return controller.ready(window, "tong_kim_query_required")
		}
		if controller.terminalFailure(window, context.Now) {
			return taskNotApplicable("tong_kim_admission_rejected:" + controller.callback.Status)
		}
		// Chiến trường chưa mở thì HỎI LẠI, đừng khai là đã biết trạng thái.
		//
		// taskDone ở đây chốt lượt cho cả chu kỳ: sau nó FUTURE_TK_REGISTER đọc
		// đúng cái callback WINDOW_CLOSED cũ và không bao giờ báo danh. Vì
		// WINDOW_CLOSED không còn là chung cuộc (xem tongKimServerRejected), lượt
		// truy vấn phải chạy lại theo nhịp lùi đã đặt ở applyRetryPolicy.
		if controller.callback.Status == "WINDOW_CLOSED" {
			if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "tong_kim_native_window_not_open_yet",
					BlockReason:    "native_signup_not_open",
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.readyAction(window, "tong_kim_native_window_requery", "QUERY")
		}
		return taskDone(window.OccurrenceID, "tong_kim_server_state_known")
	case TaskIDFutureTKRegister:
		if !controller.hasReply {
			return taskParked("tong_kim_query_pending")
		}
		if controller.terminalFailure(window, context.Now) {
			return taskNotApplicable("tong_kim_admission_rejected:" + controller.callback.Status)
		}
		// Trả lời cuối cùng là "chưa mở" thì chưa có gì để báo danh: chờ lượt
		// truy vấn của FUTURE_TK_CREATE_TEAM lấy về trạng thái mới. Không được
		// rơi xuống nhánh taskDone bên dưới — nhánh đó khai là ĐÃ BÁO DANH.
		if controller.callback.Status == "WINDOW_CLOSED" {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "tong_kim_native_window_not_open_yet",
				BlockReason:    "native_signup_not_open",
				NextEligibleAt: context.Now.Add(tongKimPollInterval),
				PeriodKey:      window.OccurrenceID}
		}
		if controller.callback.Phase == "SELECTED" || controller.callback.Phase == "IDLE" {
			if controller.callback.Status == "MOVED" {
				if controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll) {
					return controller.readyAction(window, "tong_kim_move_inspect", "INSPECT")
				}
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason: "tong_kim_map_transition_wait", BlockReason: "signup_map_pending",
					NextEligibleAt: controller.nextPoll, PeriodKey: window.OccurrenceID}
			}
			if !controller.bot.phase7ReserveReady() {
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason: "tong_kim_pre_event_drain", BlockReason: "reserve_not_ready",
					NextEligibleAt: context.Now.Add(tongKimPollInterval), PeriodKey: window.OccurrenceID}
			}
			if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "tong_kim_registration_backoff",
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.ready(window, "tong_kim_registration_required")
		}
		return taskDone(window.OccurrenceID, "tong_kim_registered")
	case TaskIDFutureTKMove:
		if !controller.bindingOwned() {
			return taskParked("tong_kim_binding_pending")
		}
		if controller.callback.Phase != "ADMISSION" && controller.callback.Phase != "ACTIVE" {
			return taskParked("tong_kim_waiting_admission")
		}
		// Nhiệm vụ gốc KHÔNG đưa ai đi đâu cả — nó thả người chơi xuống Hậu
		// Doanh rồi để đó. Xem tongkim_movement.go.
		return controller.tongKimMoveEvaluation(context)
	case TaskIDFutureTKCombat:
		if controller.callback.Phase == "ACTIVE" {
			if controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll) {
				return controller.readyAction(window, "tong_kim_active_inspect", "INSPECT")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "tong_kim_combat_active", BlockReason: "phase6_combat_owns_actions",
				NextEligibleAt: context.Now.Add(tongKimPollInterval), PeriodKey: window.OccurrenceID}
		}
		if controller.callback.Phase == "CLOSING" || controller.callback.Phase == "RELEASED" {
			return taskDone(window.OccurrenceID, "tong_kim_combat_closed")
		}
		return taskParked("tong_kim_combat_not_active")
	case TaskIDFutureTKReward:
		if controller.callback.Phase == "CLOSING" {
			if controller.callback.Status == "REWARD_BLOCKED" &&
				!controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason:  "tong_kim_reward_inventory_blocked",
					BlockReason:    controller.callback.Reason,
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.readyAction(window, "tong_kim_reward_required", "REWARD")
		}
		if controller.callback.Phase == "RELEASED" {
			return taskDone(window.OccurrenceID, "tong_kim_released")
		}
		return taskParked("tong_kim_reward_not_ready")
	default:
		return taskNotApplicable("tong_kim_unknown_task")
	}
}

func (controller *TongKimController) step(id TaskID, context TaskStepContext) TaskStepResult {
	window, selected := controller.occurrenceWindow()
	if !selected || !controller.bot.activityOccurrenceAccepted(window) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_occurrence_not_accepted"}
	}
	serverNow, clockReason := controller.authoritativeServerNow(context.Now)
	if !controller.bindingOwned() && clockReason != "" {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "tong_kim_server_clock_unavailable", BlockReason: clockReason,
			NextEligibleAt: context.Now.Add(tongKimPollInterval)}
	}
	if !controller.bindingOwned() && !tongKimWindowAdmissionOpen(window, serverNow) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_occurrence_inactive"}
	}
	if !controller.bindingOwned() && controller.worldBossHandoffBlocked(serverNow) {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_wait_world_boss_end",
			BlockReason:    "accepted_world_boss_occurrence_active",
			NextEligibleAt: context.Now.Add(tongKimPollInterval)}
	}
	action := context.State.Result
	// FUTURE_TK_MOVE là task DI CHUYỂN, không gửi lệnh script nào. Nó phải rẽ
	// trước khối dựng gói bên dưới, nếu không mọi lượt của nó lại biến thành một
	// gói INSPECT — vừa vô nghĩa vừa ăn hết ngân sách gói của làn "other".
	if id == TaskIDFutureTKMove && action == "" {
		return controller.tongKimMoveStep(context)
	}
	forcedAction := action == "INSPECT" || action == "REWARD" || action == "LEAVE"
	camp := controller.authoritativeCamp()
	var packet []byte
	var err error
	if forcedAction {
		if action == "REWARD" {
			packet, err = gsscript.BuildTongKimReward(window.OccurrenceID,
				window.ScheduleRevision, camp)
		} else if action == "LEAVE" {
			packet, err = gsscript.BuildTongKimLeave(window.OccurrenceID,
				window.ScheduleRevision, camp)
		} else {
			packet, err = gsscript.BuildTongKimInspect(window.OccurrenceID,
				window.ScheduleRevision, camp)
		}
	} else {
		switch id {
		case TaskIDFutureTKCreateTeam:
			action = "QUERY"
			packet, err = gsscript.BuildTongKimQuery(window.OccurrenceID,
				window.ScheduleRevision, camp)
		case TaskIDFutureTKRegister:
			action = "REGISTER"
			packet, err = gsscript.BuildTongKimRegister(window.OccurrenceID,
				window.ScheduleRevision, camp)
		default:
			action = "INSPECT"
			packet, err = gsscript.BuildTongKimInspect(window.OccurrenceID,
				window.ScheduleRevision, camp)
		}
	}
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "tong_kim_packet_invalid", BlockReason: err.Error()}
	}
	if err := controller.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "tong_kim_send_throttled", BlockReason: "packet_circuit_breaker",
				NextEligibleAt: context.Now.Add(tongKimRetryInterval)}
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "tong_kim_send_failed", BlockReason: err.Error(),
			NextEligibleAt: context.Now.Add(tongKimRetryInterval)}
	}
	controller.window = window
	controller.waiting = action
	controller.waitingTask = id
	controller.deadline = context.Now.Add(tongKimSendTimeout)
	controller.event("TONG_KIM_REQUEST_SENT", "action", action,
		"occurrence_id", window.OccurrenceID, "schedule_revision", window.ScheduleRevision,
		"camp", camp, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "tong_kim_request_sent", NextEligibleAt: context.Now.Add(tongKimPollInterval),
		PeriodKey: window.OccurrenceID, PendingOperation: "tong_kim:" + action,
		Receipt: action}
}

func (controller *TongKimController) authoritativeCamp() uint8 {
	if controller != nil && controller.hasReply &&
		(controller.callback.Camp == uint8(gsscript.TongKimCampSong) ||
			controller.callback.Camp == uint8(gsscript.TongKimCampJin)) {
		return controller.callback.Camp
	}
	if controller == nil || controller.bot == nil {
		return 0
	}
	return controller.bot.config.TongKimCamp
}

func (controller *TongKimController) recover(TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil {
		controller.waiting = ""
		controller.waitingTask = ""
		controller.deadline = time.Time{}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "tong_kim_inspect_retry"}
}

func (controller *TongKimController) ready(window gsactivity.Window, reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: window.OccurrenceID}
}

func (controller *TongKimController) readyAction(window gsactivity.Window, reason, action string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: window.OccurrenceID, Result: action}
}

func (controller *TongKimController) occurrenceWindow() (gsactivity.Window, bool) {
	if controller == nil || controller.bot == nil {
		return gsactivity.Window{}, false
	}
	if window, selected := controller.bot.selectedActivityWindow(gsactivity.ActivityTongKim); selected {
		return window, true
	}
	// Keep an exact native run even after the configured schedule ends or the
	// Director changes state. Reward/exit ownership is released only by the
	// server callback for this same occurrence and schedule revision.
	if controller.hasReply && controller.roleBound() &&
		controller.window.Activity == gsactivity.ActivityTongKim &&
		controller.window.OccurrenceID == controller.callback.Occurrence &&
		controller.window.ScheduleRevision == controller.callback.ScheduleRevision {
		return controller.window, true
	}
	return gsactivity.Window{}, false
}

func tongKimWindowAdmissionOpen(window gsactivity.Window, now time.Time) bool {
	if window.OccurrenceID == "" || window.ScheduleRevision == 0 || now.IsZero() ||
		window.ReserveAt.IsZero() || window.EndAt.IsZero() {
		return false
	}
	deadline := window.AdmissionUntil
	if deadline.IsZero() {
		deadline = window.EndAt
	}
	return !now.Before(window.ReserveAt) && !now.After(deadline) && now.Before(window.EndAt)
}

func (controller *TongKimController) authoritativeServerNow(localNow time.Time) (time.Time, string) {
	if controller == nil || controller.bot == nil {
		return time.Time{}, "tong_kim_runtime_unavailable"
	}
	serverNow, reason := controller.bot.authoritativeActivityServerNow(localNow)
	if reason != "" {
		return time.Time{}, "tong_kim_" + reason
	}
	return serverNow, ""
}

func (controller *TongKimController) worldBossHandoffBlocked(serverNow time.Time) bool {
	if controller == nil || controller.bot == nil || controller.bot.worldBoss == nil {
		return false
	}
	_, retained := controller.bot.worldBoss.retainedActivityWindow(serverNow)
	return retained
}

func (controller *TongKimController) hasEquivalentEvidence(callback gsscript.TongKimCallback) bool {
	if controller == nil || controller.bot == nil || controller.bot.activityDirector == nil ||
		callback.RunID == "" || callback.Epoch == 0 || callback.Phase == "IDLE" ||
		callback.Phase == "SELECTED" {
		return false
	}
	state := controller.bot.activityDirector.Snapshot()
	if !state.HasBinding || state.Binding.Activity != gsactivity.ActivityTongKim ||
		state.Binding.OccurrenceID != callback.Occurrence || state.Binding.RunID != callback.RunID ||
		state.Binding.Epoch != callback.Epoch {
		return false
	}
	return state.LastRoleRevision >= callback.Revision
}

func (controller *TongKimController) applyRetryPolicy(callback gsscript.TongKimCallback, now time.Time) {
	if controller == nil {
		return
	}
	switch callback.Status {
	// WINDOW_CLOSED trong lúc cửa sổ báo danh còn mở là "chiến trường chưa kịp
	// mở", không phải lời từ chối. Cho nó ĐÚNG chính sách lùi của BUSY: cùng
	// một bản chất "hỏi lại sau", cùng một trần, nên không sinh thêm một đường
	// thử lại thứ hai với nhịp riêng.
	case "BUSY", "WINDOW_CLOSED":
		controller.retries++
		delay := tongKimBusyRetryBase
		for attempt := 1; attempt < controller.retries && delay < tongKimBusyRetryCap; attempt++ {
			delay *= 2
			if delay > tongKimBusyRetryCap {
				delay = tongKimBusyRetryCap
			}
		}
		controller.retryAt = now.Add(delay)
	case "REWARD_BLOCKED":
		controller.retryAt = now.Add(2 * time.Minute)
	default:
		controller.retryAt = time.Time{}
		controller.retries = 0
	}
}

func tongKimPriority(id TaskID) int {
	// Scheduled PK must beat emergency guild assistance after atomic item/dialog
	// work drains; snapshot tasks remain read-only and do not contend for leases.
	switch id {
	case TaskIDFutureTKCreateTeam:
		return TaskPrioritySelfDefense + 50
	case TaskIDFutureTKRegister:
		return TaskPrioritySelfDefense + 40
	case TaskIDFutureTKMove:
		return TaskPrioritySelfDefense + 30
	case TaskIDFutureTKCombat:
		return TaskPrioritySelfDefense + 20
	case TaskIDFutureTKReward:
		return TaskPrioritySelfDefense + 10
	default:
		return TaskPrioritySelfDefense + 1
	}
}

// terminalFailure dùng đúng một thước với tongKimServerRejected. Hai chỗ cùng
// hỏi "lượt này hỏng hẳn chưa" mà trả lời khác nhau là công thức livelock đã
// gặp nhiều lần trong mã này.
func (controller *TongKimController) terminalFailure(window gsactivity.Window, now time.Time) bool {
	if controller == nil || !controller.hasReply {
		return false
	}
	return tongKimServerRejected(controller.callback, window, now)
}

// tongKimServerRejected phân biệt LỜI TỪ CHỐI với CÂU "CHƯA TỚI LÚC".
//
// Ba mã NOT_READY / CAMP_MISMATCH / REJECTED nói về CHÍNH NHÂN VẬT: nó không đủ
// điều kiện, sai phe, hoặc bị loại. Những mã đó là chung cuộc, và chốt lại là
// đúng — hỏi lại cũng chỉ nhận cùng câu trả lời.
//
// WINDOW_CLOSED thì nói về THỜI GIAN, không nói gì về nhân vật. Trước khi chiến
// trường mở, đó là câu trả lời ĐÚNG của server và nó sẽ tự đổi. Coi nó là chung
// cuộc là tự loại mình khỏi một trận mà mình hoàn toàn đủ tư cách tham gia.
//
// Vì sao chuyện này xảy ra hàng loạt: mốc 20:50 trong activity-schedule.json là
// lúc GameCenter BẮT ĐẦU chạy Battle:ScheduleSongJin (tasklist.ini Task_09,
// TaskTime_02=2050). Từ đó còn cả một chuỗi RoundStart_GC → GlobalExcute →
// RoundStart_GS → OpenBattle trên 9 GameServer rồi mission mới thật sự tồn tại.
// Bot hỏi đúng mili-giây đầu tiên thì chắc chắn nhận WINDOW_CLOSED.
//
// Đo trên log 30/08/2026: lúc 20:50:00.45 có 237 dòng
// ACTIVITY_READINESS_REJECTED_BY_SERVER, TẤT CẢ mang
// reason=server_WINDOW_CLOSED:native_window_closed và decision=SKIPPED_NOT_READY.
// Kết quả: chỉ 59 trên 248 nhân vật còn sống báo danh được. Đó chính là "đến giờ
// báo danh tống kim, rất nhiều nhân vật chưa vào được".
//
// Cách chốt lại đúng: chỉ coi WINDOW_CLOSED là chung cuộc khi cửa sổ báo danh
// đã thật sự đóng. Còn trong cửa sổ thì hỏi lại — có trần thử lại ở
// applyRetryPolicy nên không thành vòng gửi gói vô hạn.
func tongKimServerRejected(callback gsscript.TongKimCallback,
	window gsactivity.Window, now time.Time) bool {

	switch callback.Status {
	case "NOT_READY", "CAMP_MISMATCH", "REJECTED":
		return true
	case "WINDOW_CLOSED":
		return !tongKimWindowAdmissionOpen(window, now)
	default:
		return false
	}
}

func (controller *TongKimController) Active() bool {
	return controller != nil && (controller.waiting != "" || controller.bindingOwned())
}

func (controller *TongKimController) BaiHuTangBlockReason() string {
	if controller == nil {
		return ""
	}
	if controller.waiting != "" {
		return "tong_kim_request_pending:" + controller.waiting
	}
	if !controller.hasReply {
		return ""
	}
	switch controller.callback.Phase {
	case "ADMISSION", "ACTIVE", "CLOSING":
		return "tong_kim_phase:" + controller.callback.Phase
	default:
		return ""
	}
}

// CombatMapID is authoritative only after the native bridge has returned a
// mission snapshot. It is deliberately not inferred from TeamState.MapID,
// whose value is a SubWorld instance identifier.
func (controller *TongKimController) CombatMapID() (int32, bool) {
	if controller == nil || !controller.hasReply || controller.callback.MapID <= 0 {
		return 0, false
	}
	switch controller.callback.Phase {
	case "ADMISSION", "ACTIVE", "CLOSING":
		return controller.callback.MapID, true
	default:
		return 0, false
	}
}

func (controller *TongKimController) roleBound() bool {
	if controller == nil || !controller.hasReply || controller.callback.RunID == "" ||
		controller.callback.Epoch == 0 {
		return false
	}
	switch controller.callback.Phase {
	case "ADMISSION", "ACTIVE", "CLOSING", "RELEASED":
		return true
	default:
		return false
	}
}

func (controller *TongKimController) bindingOwned() bool {
	return controller.roleBound() && controller.callback.Phase != "RELEASED"
}

func (controller *TongKimController) reset(window gsactivity.Window) {
	controller.window = window
	controller.callback = gsscript.TongKimCallback{}
	controller.hasReply = false
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	controller.nextPoll = time.Time{}
	controller.retryAt = time.Time{}
	controller.retries = 0
}

func (controller *TongKimController) event(name string, fields ...any) {
	if controller != nil && controller.bot != nil && controller.bot.log != nil {
		controller.bot.log.Event(name, fields...)
	}
}

// tongKimAdmissionStaggerCap là quãng rải tối đa cho đợt báo danh.
//
// Cửa sổ báo danh cấu hình là 13 phút. Rải trong 4 phút đầu giữ lại gần 9 phút
// dự phòng cho các nhân vật phải thử lại, mà vẫn đủ dài để đợt gọi script không
// còn là một đỉnh nhọn.
const tongKimAdmissionStaggerCap = 4 * time.Minute

// tongKimAdmissionDelayFor rải thời điểm gọi báo danh của từng nhân vật, tất
// định theo tên nhân vật.
//
// VÌ SAO CẦN: cửa sổ báo danh mở đúng ReserveAt, và mọi nhân vật cùng thấy nó
// mở trong cùng một nhịp. Cả hạm đội gọi c2s_scriptcall vào cùng một giây, mà
// GameServer là vòng lặp ĐƠN LUỒNG ~18 khung/giây — mỗi lệnh script chạy trọn
// trong một khung.
//
// Đo trên log server 31/08/2026, đúng chỗ này: cửa sổ mở lúc 20:50:00, và lúc
// 20:50:06 GameServer ghi LostFps 110 khung trên một luồng — khoảng 6 giây đứng
// hình — rồi tụt dần 62, 13, 0 ở ba giây kế. Cùng lúc đó log bot có 285 nhân vật
// gửi TONG_KIM_REQUEST_SENT. Server đứng hình thì chính các lệnh báo danh đó
// hết hạn biên nhận, nên đợt dồn vừa gây mất khung vừa tự làm hỏng việc của
// mình.
//
// Rải nhịp KHÔNG làm ai bị loại: cửa sổ dài 13 phút, quãng rải tối đa 4 phút, và
// nhân vật nào chưa vào được vẫn thử lại tới khi cửa sổ đóng. Đây cũng đúng luật
// vận hành đặt ra — không cần vào cùng một đợt, nhưng mọi nhân vật đang online
// đều phải vào được.
//
// Tất định theo tên chứ không ngẫu nhiên: đổi GameServer hay đăng nhập lại thì
// phiên mới phải tính ra đúng chỗ cũ trong hàng, nếu không mỗi lần reconnect là
// một lần bot nhảy về đầu hàng và cả đàn dồn cục trở lại.
func tongKimAdmissionDelayFor(role string, window gsactivity.Window) time.Duration {
	if role == "" || window.ReserveAt.IsZero() {
		return 0
	}
	span := tongKimAdmissionStaggerCap
	// Không bao giờ rải quá nửa cửa sổ: nửa còn lại là chỗ để thử lại.
	if deadline := window.AdmissionDeadline(); !deadline.IsZero() &&
		deadline.After(window.ReserveAt) {

		if half := deadline.Sub(window.ReserveAt) / 2; half < span {
			span = half
		}
	}
	if span <= 0 {
		return 0
	}
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return time.Duration(uint64(hash%1000) * uint64(span) / 1000)
}

// tongKimAdmissionStaggerReady cho biết đã tới lượt của nhân vật này chưa.
//
// Chỉ áp dụng khi CHƯA sở hữu suất nào: đã vào trận rồi thì mọi lệnh sau đó
// (INSPECT, REWARD, LEAVE) là việc của riêng nhân vật đó, không phải một đợt.
func (controller *TongKimController) tongKimAdmissionStaggerReady(window gsactivity.Window,
	serverNow time.Time) (time.Time, bool) {

	if controller == nil || controller.bot == nil || controller.bindingOwned() {
		return time.Time{}, true
	}
	if window.ReserveAt.IsZero() || serverNow.IsZero() {
		return time.Time{}, true
	}
	openAt := window.ReserveAt.Add(tongKimAdmissionDelayFor(controller.bot.role, window))
	if !serverNow.Before(openAt) {
		return time.Time{}, true
	}
	return openAt, false
}

// minDuration trả về quãng ngắn hơn trong hai quãng.
func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

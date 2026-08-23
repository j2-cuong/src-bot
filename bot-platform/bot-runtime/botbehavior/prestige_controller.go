package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsclock"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsrepute"
)

const (
	TaskIDPrestigeMaintenance TaskID = "PRESTIGE_MAINTENANCE_SESSION"

	prestigeTaskPriority                  = 890
	prestigeArbiterOwner                  = "prestige-maintenance"
	prestigeCheckpointVersion      uint8  = 1
	prestigeDefaultConvertTimeout         = 30 * time.Second
	prestigeDefaultUseTimeout             = 15 * time.Second
	prestigeDefaultReconnectAfter         = 2 * time.Minute
	prestigeDefaultAdmissionWindow        = 30 * time.Minute
	prestigeMaximumAdmissionWindow        = 40 * time.Minute
	prestigeMaintenancePeriod             = 3 * time.Hour
	maxLuaExactInteger             uint64 = 9007199254740991
)

// PrestigeOperations must bind every request to a deterministic semantic key
// derived from role, period, and token level. Repeating the same conversion
// request after a local file-write error must return or resume the same effect.
type PrestigeOperations interface {
	RequestDuLongReputeConvert(role, periodKey string, tokenLevel, camp, class uint8,
		generation uint64, now time.Time) (string, error)
	OperationStatus(requestID string) (status, detail string, found bool)
}

type PrestigeControllerConfig struct {
	Role          string
	ShadowEnabled bool
	DirectEnabled bool
	// SharedPeriodLedgerReady covers both the direct conversion handler and
	// native 529/L item-use hook; a conversion-only ledger is insufficient.
	SharedPeriodLedgerReady bool

	ConvertTimeout  time.Duration
	UseTimeout      time.Duration
	ReconnectAfter  time.Duration
	AdmissionWindow time.Duration
}

func (config PrestigeControllerConfig) normalized() PrestigeControllerConfig {
	config.Role = strings.TrimSpace(config.Role)
	if config.ConvertTimeout <= 0 {
		config.ConvertTimeout = prestigeDefaultConvertTimeout
	}
	if config.UseTimeout <= 0 {
		config.UseTimeout = prestigeDefaultUseTimeout
	}
	if config.ReconnectAfter <= 0 {
		config.ReconnectAfter = prestigeDefaultReconnectAfter
	}
	if config.AdmissionWindow <= 0 {
		config.AdmissionWindow = prestigeDefaultAdmissionWindow
	} else if config.AdmissionWindow > prestigeMaximumAdmissionWindow {
		config.AdmissionWindow = prestigeMaximumAdmissionWindow
	}
	return config
}

type prestigePhase uint8

const (
	prestigePhaseIdle prestigePhase = iota
	prestigePhaseSubmitConvert
	prestigePhaseWaitConvert
	prestigePhaseUseToken
	prestigePhaseWaitUse
	prestigePhaseFencedConvert
	prestigePhaseFencedUse
	prestigePhaseRelease
)

func (phase prestigePhase) String() string {
	switch phase {
	case prestigePhaseSubmitConvert:
		return "SUBMIT_CONVERT"
	case prestigePhaseWaitConvert:
		return "WAIT_CONVERT"
	case prestigePhaseUseToken:
		return "USE_TOKEN"
	case prestigePhaseWaitUse:
		return "WAIT_USE"
	case prestigePhaseFencedConvert:
		return "FENCED_CONVERT"
	case prestigePhaseFencedUse:
		return "FENCED_USE"
	case prestigePhaseRelease:
		return "RELEASE"
	default:
		return "IDLE"
	}
}

func parsePrestigePhase(value string) (prestigePhase, bool) {
	switch value {
	case "IDLE":
		return prestigePhaseIdle, true
	case "SUBMIT_CONVERT":
		return prestigePhaseSubmitConvert, true
	case "WAIT_CONVERT":
		return prestigePhaseWaitConvert, true
	case "USE_TOKEN":
		return prestigePhaseUseToken, true
	case "WAIT_USE":
		return prestigePhaseWaitUse, true
	case "FENCED_CONVERT":
		return prestigePhaseFencedConvert, true
	case "FENCED_USE":
		return prestigePhaseFencedUse, true
	case "RELEASE":
		return prestigePhaseRelease, true
	default:
		return prestigePhaseIdle, false
	}
}

type prestigeInventorySummary struct {
	Revision    uint64
	Money       uint64
	MoneyKnown  bool
	Token       [10]uint64
	TokenKnown  [10]bool
	TokenItemID [10]uint32
}

type PrestigeMutationBaseline struct {
	InventoryRevision uint64
	CurrencyCount     uint64
	TokenCount        uint64
	Repute            gsrepute.State
}

type prestigeConversionFlight struct {
	RequestID string
	StartedAt time.Time
	Deadline  time.Time
	Baseline  PrestigeMutationBaseline
}

type prestigeUseFlight struct {
	ItemID         uint32
	StartedAt      time.Time
	Deadline       time.Time
	Baseline       PrestigeMutationBaseline
	WriteAttempted bool
	ResultSeen     bool
	ResultAccepted bool
	ResultConflict bool
}

// PrestigeCheckpoint is intentionally transport-neutral. The runtime may
// persist it with the rest of the role checkpoint, but this controller never
// writes a second state file or starts a second scheduler.
type PrestigeCheckpoint struct {
	Version  uint8
	Role     string
	Phase    string
	Period   string
	DoneFor  string
	Priority uint8
	Level    uint8

	ContextAcquiredAtUnixNano int64
	UnknownSinceUnixNano      int64
	NextTryUnixNano           int64

	ConversionRequestID        string
	ConversionStartedUnixNano  int64
	ConversionDeadlineUnixNano int64
	ConversionBaseline         PrestigeMutationBaseline

	UseItemID           uint32
	UseStartedUnixNano  int64
	UseDeadlineUnixNano int64
	UseBaseline         PrestigeMutationBaseline
	UseWriteAttempted   bool
	UseResultSeen       bool
	UseResultAccepted   bool
	UseResultConflict   bool

	TerminalSuccess bool
	TerminalReason  string
}

type PrestigeController struct {
	config      PrestigeControllerConfig
	log         *botlog.Logger
	send        Sender
	operations  PrestigeOperations
	limiter     *OperationLimiter
	inventory   *gsitem.Inventory
	repute      *gsrepute.Tracker
	clock       *gsclock.Clock
	contextGate *RuntimeContextGate
	arbiter     *ItemOperationArbiter

	phase        prestigePhase
	period       string
	doneFor      string
	selected     PrestigeCatalogEntry
	context      RuntimeContextToken
	acquiredAt   time.Time
	nextTry      time.Time
	unknownSince time.Time

	inventorySummary prestigeInventorySummary
	conversion       prestigeConversionFlight
	use              prestigeUseFlight

	reconnectAdopted  bool
	terminalSuccess   bool
	terminalReason    string
	lastShadowPeriod  string
	lastBlockedKey    string
	admissionPeriod   string
	admissionServerAt time.Time
}

func NewPrestigeController(config PrestigeControllerConfig, log *botlog.Logger, send Sender,
	operations PrestigeOperations, limiter *OperationLimiter, inventory *gsitem.Inventory,
	repute *gsrepute.Tracker, clock *gsclock.Clock, contextGate *RuntimeContextGate,
	arbiter *ItemOperationArbiter) *PrestigeController {

	return &PrestigeController{
		config: config.normalized(), log: log, send: send, operations: operations,
		limiter: limiter, inventory: inventory, repute: repute, clock: clock,
		contextGate: contextGate, arbiter: arbiter,
	}
}

func PrestigeTaskDefinition() TaskDefinition {
	return TaskDefinition{
		TaskID: TaskIDPrestigeMaintenance, TaskGroup: TaskGroupMaintenance,
		Priority:            prestigeTaskPriority,
		RequiredSnapshots:   []SnapshotKind{SnapshotLogin, SnapshotInventory, SnapshotServerTime},
		RecheckSnapshots:    []SnapshotKind{SnapshotInventory, SnapshotServerTime},
		EventConflictPolicy: EventConflictParkWhenActive,
		RequiredLeases:      []LeaseKind{}, ConflictsWithItemWorkflow: true,
		WatchdogTimeout: prestigeDefaultReconnectAfter,
		Description:     "bounded Du Long reputation maintenance",
	}
}

func (controller *PrestigeController) Active() bool {
	return controller != nil && controller.phase != prestigePhaseIdle
}

func (controller *PrestigeController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if controller == nil || packet.Protocol != gsitem.ProtocolUseResult ||
		(controller.phase != prestigePhaseWaitUse && controller.phase != prestigePhaseFencedUse) {
		return false
	}
	if len(packet.Payload) != 6 || packet.Payload[0] != gsitem.ProtocolUseResult {
		controller.event("PRESTIGE_USE_RESULT_REJECTED", "reason", "malformed", "bytes", len(packet.Payload))
		return true
	}
	itemID := gsprotocol.U32(packet.Payload, 1)
	if itemID != controller.use.ItemID {
		return false
	}
	accepted := packet.Payload[5] != 0
	if controller.use.ResultSeen && controller.use.ResultAccepted != accepted {
		controller.use.ResultConflict = true
	}
	controller.use.ResultSeen = true
	controller.use.ResultAccepted = accepted
	controller.event("PRESTIGE_USE_RESULT", "item_id", itemID, "accepted", accepted,
		"phase", controller.phase.String(), "observed_at", now.Format(time.RFC3339Nano))
	return true
}

// Reconcile reads only reducer, ledger, and local ownership state. It never
// emits a packet or appends an operation request.
func (controller *PrestigeController) Reconcile(context TaskContext) TaskEvaluation {
	if controller == nil {
		return prestigeEvaluation(TaskStatusNotApplicable, "prestige_controller_unavailable", "", time.Time{}, "", nil)
	}
	if context.Now.IsZero() {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_time_unknown", "", time.Time{}, controller.period, nil)
	}
	if controller.phase == prestigePhaseIdle {
		return controller.reconcileIdle(context)
	}
	if context.State.Generation == 0 {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_generation_unknown", "", time.Time{}, controller.period, nil)
	}
	if controller.context.Valid() && controller.context.Generation != context.State.Generation {
		if controller.requireAuthoritativeReconnect(context.Now, "context_generation_changed") {
			return prestigeEvaluation(TaskStatusWaitingReceipt, "prestige_reconnect_adoption_required",
				"context_generation_changed", controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
		}
		if controller.phase != prestigePhaseRelease {
			controller.beginRelease(false, "generation_changed_before_mutation")
		}
		return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "context_generation_changed",
			time.Time{}, controller.period, []LeaseKind{})
	}
	if controller.context.Valid() && (controller.contextGate == nil || !controller.contextGate.OwnedBy(controller.context)) {
		if controller.requireAuthoritativeReconnect(context.Now, "runtime_context_token_not_owned") {
			return prestigeEvaluation(TaskStatusWaitingReceipt, "prestige_context_orphaned",
				"runtime_context_token_not_owned", controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
		}
		if controller.phase != prestigePhaseRelease {
			controller.beginRelease(false, "context_orphaned_before_mutation")
		}
		return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "runtime_context_token_not_owned",
			time.Time{}, controller.period, []LeaseKind{})
	}

	switch controller.phase {
	case prestigePhaseSubmitConvert:
		if !controller.unknownSince.IsZero() && !context.Now.Before(controller.reconnectDeadline()) {
			controller.fence(prestigePhaseFencedConvert, context.Now, "convert_submit_recovery_due")
			return controller.reconcileConversion(context.Now)
		}
		if !controller.nextTry.IsZero() && context.Now.Before(controller.nextTry) {
			return prestigeEvaluation(TaskStatusCooldown, "prestige_convert_backoff", "operation_submit_backoff",
				controller.nextTry, controller.period, []LeaseKind{LeaseAction, LeaseItem})
		}
		return prestigeEvaluation(TaskStatusReady, "prestige_convert_ready", "", time.Time{},
			controller.period, []LeaseKind{LeaseAction, LeaseItem})
	case prestigePhaseWaitConvert, prestigePhaseFencedConvert:
		return controller.reconcileConversion(context.Now)
	case prestigePhaseUseToken:
		if !controller.unknownSince.IsZero() && !context.Now.Before(controller.reconnectDeadline()) {
			return prestigeEvaluation(TaskStatusWaitingData, "prestige_prewrite_snapshot_recovery",
				"reconnect_required", controller.reconnectDeadline(), controller.period, nil)
		}
		if !controller.nextTry.IsZero() && context.Now.Before(controller.nextTry) {
			return prestigeEvaluation(TaskStatusCooldown, "prestige_use_backoff", "item_send_backoff",
				controller.nextTry, controller.period, []LeaseKind{LeaseAction, LeaseItem})
		}
		return prestigeEvaluation(TaskStatusReady, "prestige_token_ready", "", time.Time{},
			controller.period, []LeaseKind{LeaseAction, LeaseItem})
	case prestigePhaseWaitUse, prestigePhaseFencedUse:
		return controller.reconcileUse(context.Now)
	case prestigePhaseRelease:
		if !controller.unknownSince.IsZero() {
			return prestigeEvaluation(TaskStatusWaitingExternal, "prestige_context_release_recovery", "reconnect_required",
				controller.reconnectDeadline(), controller.period, nil)
		}
		return prestigeEvaluation(TaskStatusReady, "prestige_terminal_release", "", time.Time{}, controller.period, []LeaseKind{})
	default:
		if controller.context.Valid() {
			switch {
			case controller.use.WriteAttempted:
				controller.fence(prestigePhaseFencedUse, context.Now, "phase_invalid")
			case !controller.conversion.StartedAt.IsZero():
				controller.fence(prestigePhaseFencedConvert, context.Now, "phase_invalid")
			default:
				controller.beginRelease(false, "phase_invalid_before_mutation")
				return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "phase_invalid",
					time.Time{}, controller.period, []LeaseKind{})
			}
			controller.unknownSince = context.Now.Add(-controller.config.ReconnectAfter)
			return prestigeEvaluation(TaskStatusWaitingReceipt, "prestige_phase_invalid", "reconnect_required",
				controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
		}
		return prestigeEvaluation(TaskStatusFailedSafe, "prestige_phase_invalid", controller.phase.String(),
			time.Time{}, controller.period, []LeaseKind{LeaseItem})
	}
}

func (controller *PrestigeController) reconcileIdle(context TaskContext) TaskEvaluation {
	if !controller.config.DirectEnabled && !controller.config.ShadowEnabled {
		return prestigeEvaluation(TaskStatusNotApplicable, "prestige_disabled", "", time.Time{}, "", []LeaseKind{})
	}
	if controller.clock == nil || controller.inventory == nil || controller.repute == nil ||
		controller.contextGate == nil || controller.arbiter == nil {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_prerequisite_unknown", "", time.Time{}, "", []LeaseKind{})
	}
	if controller.config.Role == "" {
		return prestigeEvaluation(TaskStatusFailedSafe, "prestige_role_missing", "", time.Time{}, "", []LeaseKind{})
	}
	clockSnapshot := controller.clock.Snapshot(context.Now)
	period, known := sharedMaintenancePeriodKey(clockSnapshot)
	if !known {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_server_clock_unknown", "", time.Time{}, "", []LeaseKind{})
	}
	if controller.doneFor == period {
		return prestigeEvaluation(TaskStatusDoneForPeriod, "prestige_period_complete", "", time.Time{}, period, []LeaseKind{})
	}
	eligibleAt, validSlot := controller.admissionAt(clockSnapshot, period, context.Now)
	if !validSlot {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_admission_slot_unknown", "", time.Time{}, period, []LeaseKind{})
	}
	if !eligibleAt.IsZero() && context.Now.Before(eligibleAt) {
		return prestigeEvaluation(TaskStatusCooldown, "prestige_admission_stagger", "fleet_load_smoothing",
			eligibleAt, period, []LeaseKind{})
	}
	if controller.config.DirectEnabled && !controller.config.SharedPeriodLedgerReady {
		controller.logGateBlocked(period, "shared_period_ledger_not_ready")
		return prestigeEvaluation(TaskStatusFailedSafe, "prestige_deployment_blocked",
			"shared_period_ledger_not_ready", time.Time{}, period, []LeaseKind{})
	}
	if held := controller.contextGate.State(); held.Held() {
		return prestigeEvaluation(TaskStatusParked, "prestige_context_busy", string(held.Owner),
			time.Time{}, period, []LeaseKind{})
	}
	if controller.arbiter.Busy() && !controller.arbiter.OwnedBy(prestigeArbiterOwner) {
		return prestigeEvaluation(TaskStatusParked, "prestige_item_arbiter_busy", controller.arbiter.Owner(),
			time.Time{}, period, []LeaseKind{})
	}

	entry, reputeState, outcome, detail := controller.selectPriority()
	switch outcome {
	case prestigeSelectWaiting:
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_repute_unknown", detail,
			time.Time{}, period, []LeaseKind{})
	case prestigeSelectBlocked:
		controller.logBlocked(period, entry, detail)
		return prestigeEvaluation(TaskStatusFailedSafe, "prestige_deployment_blocked", detail,
			time.Time{}, period, []LeaseKind{})
	case prestigeSelectDone:
		controller.doneFor = period
		return prestigeEvaluation(TaskStatusDoneForPeriod, "prestige_priority_complete", "",
			time.Time{}, period, []LeaseKind{})
	}

	summary := controller.snapshotInventory()
	level := entry.Token.Level
	if level >= uint8(len(summary.TokenKnown)) || !summary.TokenKnown[level] {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_token_count_unknown", entry.Name,
			time.Time{}, period, []LeaseKind{})
	}
	if controller.config.ShadowEnabled && !controller.config.DirectEnabled {
		if controller.lastShadowPeriod != period {
			controller.lastShadowPeriod = period
			controller.event("PRESTIGE_SHADOW_PLAN", "period", period, "priority", entry.Priority,
				"level", level, "camp", entry.Repute.Camp, "class", entry.Repute.Class,
				"token_count", summary.Token[level], "currency", summary.Money,
				"repute_level", reputeState.Level, "repute_value", reputeState.Value)
		}
		controller.doneFor = period
		return prestigeEvaluation(TaskStatusDoneForPeriod, "prestige_shadow_only", "", time.Time{}, period, []LeaseKind{})
	}

	controller.period = period
	controller.selected = entry
	controller.reconnectAdopted = false
	controller.unknownSince = time.Time{}
	controller.terminalReason = ""
	controller.terminalSuccess = false
	if summary.Token[level] > 0 {
		controller.setPhase(prestigePhaseUseToken, "existing_token")
		return prestigeEvaluation(TaskStatusReady, "prestige_existing_token", "", time.Time{},
			period, []LeaseKind{LeaseAction, LeaseItem})
	}
	if !summary.MoneyKnown {
		controller.clearAdmission()
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_currency_count_unknown", "",
			time.Time{}, period, []LeaseKind{})
	}
	if summary.Money < PrestigeConvertCost {
		controller.doneFor = period
		controller.clearAdmission()
		return prestigeEvaluation(TaskStatusDoneForPeriod, "prestige_currency_insufficient", "",
			time.Time{}, period, []LeaseKind{})
	}
	if controller.operations == nil {
		controller.clearAdmission()
		return prestigeEvaluation(TaskStatusFailedSafe, "prestige_operation_unavailable", "",
			time.Time{}, period, []LeaseKind{})
	}
	controller.setPhase(prestigePhaseSubmitConvert, "conversion_required")
	return prestigeEvaluation(TaskStatusReady, "prestige_convert_required", "", time.Time{},
		period, []LeaseKind{LeaseAction, LeaseItem})
}

type prestigeSelectOutcome uint8

const (
	prestigeSelectDue prestigeSelectOutcome = iota
	prestigeSelectWaiting
	prestigeSelectBlocked
	prestigeSelectDone
)

func (controller *PrestigeController) selectPriority() (PrestigeCatalogEntry, gsrepute.State,
	prestigeSelectOutcome, string) {
	for _, entry := range prestigePriorityCatalog {
		state, known := controller.repute.Get(entry.Repute.Camp, entry.Repute.Class)
		if !known {
			return entry, gsrepute.State{}, prestigeSelectWaiting,
				fmt.Sprintf("repute_%d_%d_unknown", entry.Repute.Camp, entry.Repute.Class)
		}
		if !entry.untouched(state) {
			continue
		}
		if !entry.DeploymentSupported {
			return entry, state, prestigeSelectBlocked,
				fmt.Sprintf("token_529_%d_not_deployed", entry.Token.Level)
		}
		return entry, state, prestigeSelectDue, ""
	}
	return PrestigeCatalogEntry{}, gsrepute.State{}, prestigeSelectDone, ""
}

func (controller *PrestigeController) Step(context TaskStepContext) TaskStepResult {
	if controller == nil {
		return prestigeStep(TaskStatusFailedSafe, "prestige_controller_unavailable", "", time.Time{}, "", nil)
	}
	if controller.phase != prestigePhaseRelease &&
		(!controller.config.DirectEnabled || !controller.config.SharedPeriodLedgerReady) {
		return prestigeStep(TaskStatusFailedSafe, "prestige_mutation_gate_closed", "",
			time.Time{}, controller.period, nil)
	}
	switch controller.phase {
	case prestigePhaseSubmitConvert:
		return controller.stepConvert(context)
	case prestigePhaseUseToken:
		return controller.stepUse(context)
	case prestigePhaseRelease:
		return controller.stepRelease(context.Now)
	default:
		return prestigeReconcileWaitStep(context, controller.period)
	}
}

func (controller *PrestigeController) stepConvert(context TaskStepContext) TaskStepResult {
	if !prestigeLeaseHeld(context, LeaseAction) || !prestigeLeaseHeld(context, LeaseItem) {
		if controller.context.Valid() {
			if !controller.conversion.StartedAt.IsZero() {
				controller.fence(prestigePhaseFencedConvert, context.Now, "scheduler_lease_missing")
				controller.unknownSince = context.Now.Add(-controller.config.ReconnectAfter)
				return prestigeStep(TaskStatusWaitingReceipt, "prestige_lease_missing",
					"convert_requires_action_item", controller.reconnectDeadline(), controller.period,
					[]LeaseKind{LeaseItem})
			}
			controller.beginRelease(false, "scheduler_lease_missing_before_convert")
			return prestigeStep(TaskStatusReady, "prestige_release_due", "convert_requires_action_item",
				time.Time{}, controller.period, []LeaseKind{})
		}
		return prestigeStep(TaskStatusFailedSafe, "prestige_lease_missing", "convert_requires_action_item",
			time.Time{}, controller.period, nil)
	}
	if context.State.Generation == 0 || context.State.Generation > maxLuaExactInteger {
		if controller.context.Valid() {
			if !controller.conversion.StartedAt.IsZero() {
				controller.fence(prestigePhaseFencedConvert, context.Now, "generation_invalid")
				controller.unknownSince = context.Now.Add(-controller.config.ReconnectAfter)
				return prestigeStep(TaskStatusWaitingReceipt, "prestige_generation_invalid",
					"reconnect_required", controller.reconnectDeadline(), controller.period,
					[]LeaseKind{LeaseItem})
			}
			controller.beginRelease(false, "generation_invalid_before_convert")
			return prestigeStep(TaskStatusReady, "prestige_release_due", "generation_invalid",
				time.Time{}, controller.period, []LeaseKind{})
		}
		return prestigeStep(TaskStatusFailedSafe, "prestige_generation_invalid", "", time.Time{}, controller.period, nil)
	}
	entry, state, outcome, detail := controller.selectPriority()
	if outcome != prestigeSelectDue || entry.Priority != controller.selected.Priority ||
		entry.Token != controller.selected.Token || !entry.untouched(state) {
		controller.beginRelease(false, "priority_changed_before_convert")
		return prestigeStep(TaskStatusReady, "prestige_release_due", detail, time.Time{}, controller.period, []LeaseKind{})
	}
	summary := controller.snapshotInventory()
	level := entry.Token.Level
	if !summary.TokenKnown[level] || !summary.MoneyKnown {
		return controller.stepDataUnknown(context.Now, "prestige_inventory_count_unknown")
	}
	if summary.Token[level] > 0 {
		controller.unknownSince = time.Time{}
		controller.setPhase(prestigePhaseUseToken, "token_arrived_before_convert")
		return prestigeStep(TaskStatusReady, "prestige_existing_token", "", time.Time{}, controller.period,
			[]LeaseKind{})
	}
	if summary.Money < PrestigeConvertCost {
		controller.beginRelease(false, "currency_changed_before_convert")
		return prestigeStep(TaskStatusReady, "prestige_release_due", "currency_insufficient", time.Time{},
			controller.period, []LeaseKind{})
	}
	if controller.operations == nil {
		controller.beginRelease(false, "convert_operation_unavailable")
		return prestigeStep(TaskStatusReady, "prestige_release_due", "operation_dependency_missing",
			time.Time{}, controller.period, []LeaseKind{})
	}
	if !allowItemAction(controller.limiter, context.Now) {
		return prestigeStep(TaskStatusCooldown, "prestige_convert_throttled", "", context.Now.Add(taskPollInterval),
			controller.period, []LeaseKind{})
	}
	if !controller.ensureOwnership(context.State.Generation, context.Now, "submit_convert") {
		return prestigeStep(TaskStatusParked, "prestige_context_busy", "", context.Now.Add(taskPollInterval),
			controller.period, []LeaseKind{})
	}
	controller.conversion = prestigeConversionFlight{
		StartedAt: context.Now, Deadline: context.Now.Add(controller.config.ConvertTimeout),
		Baseline: PrestigeMutationBaseline{
			InventoryRevision: summary.Revision, CurrencyCount: summary.Money,
			TokenCount: summary.Token[level], Repute: state,
		},
	}
	requestID, err := controller.operations.RequestDuLongReputeConvert(controller.config.Role,
		controller.period, level, entry.Repute.Camp, entry.Repute.Class,
		context.State.Generation, context.Now)
	if err != nil {
		controller.conversion.RequestID = requestID
		controller.fence(prestigePhaseFencedConvert, context.Now, "convert_submit_result_unknown")
		controller.event("PRESTIGE_CONVERT_SUBMIT_UNKNOWN", "request_id", requestID,
			"period", controller.period, "level", level, "error", err)
		return prestigeStep(TaskStatusWaitingReceipt, "prestige_convert_unknown", err.Error(),
			controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
	}
	if requestID == "" {
		controller.unknownSince = context.Now
		controller.setPhase(prestigePhaseFencedConvert, "empty_request_id")
		return prestigeStep(TaskStatusWaitingReceipt, "prestige_convert_unknown", "empty_request_id",
			controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
	}
	controller.conversion.RequestID = requestID
	controller.nextTry = time.Time{}
	controller.unknownSince = time.Time{}
	controller.setPhase(prestigePhaseWaitConvert, "operation_submitted")
	controller.event("PRESTIGE_CONVERT_SUBMITTED", "request_id", requestID, "period", controller.period,
		"priority", entry.Priority, "level", level, "currency_before", summary.Money,
		"inventory_revision", summary.Revision)
	return prestigeStep(TaskStatusWaitingReceipt, "prestige_convert_pending", "",
		controller.conversion.Deadline, controller.period, []LeaseKind{LeaseItem})
}

func (controller *PrestigeController) reconcileConversion(now time.Time) TaskEvaluation {
	level := controller.selected.Token.Level
	summary := controller.snapshotInventory()
	state, reputeKnown := controller.repute.Get(controller.selected.Repute.Camp, controller.selected.Repute.Class)
	if level >= uint8(len(summary.TokenKnown)) || !summary.TokenKnown[level] || !summary.MoneyKnown || !reputeKnown {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_convert_snapshot_unknown", "",
			now.Add(taskPollInterval),
			controller.period, nil)
	}
	baseline := controller.conversion.Baseline
	converted := baseline.CurrencyCount >= PrestigeConvertCost &&
		summary.Money == baseline.CurrencyCount-PrestigeConvertCost &&
		summary.Token[level] == baseline.TokenCount+1
	unchanged := summary.Money == baseline.CurrencyCount && summary.Token[level] == baseline.TokenCount &&
		sameReputeValue(state, baseline.Repute)
	status, detail, tracking := inspectAdminOperation(controller.operations,
		controller.conversion.RequestID)
	found := tracking == adminOperationTrackingReceipt
	if found && status == "OK" && converted {
		if !sameReputeValue(state, baseline.Repute) {
			controller.beginRelease(true, "convert_applied_repute_changed")
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "leave_token_unconsumed",
				time.Time{}, controller.period, []LeaseKind{})
		}
		controller.reconnectAdopted = false
		controller.unknownSince = time.Time{}
		controller.setPhase(prestigePhaseUseToken, "convert_converged")
		controller.event("PRESTIGE_CONVERT_CONFIRMED", "request_id", controller.conversion.RequestID,
			"period", controller.period, "level", level, "currency_after", summary.Money,
			"inventory_revision", summary.Revision, "detail", detail)
		return prestigeEvaluation(TaskStatusReady, "prestige_token_ready", "", time.Time{},
			controller.period, []LeaseKind{LeaseAction, LeaseItem})
	}
	if found && status != "OK" {
		if unchanged {
			controller.beginRelease(false, "convert_"+status)
			controller.event("PRESTIGE_CONVERT_REJECTED", "request_id", controller.conversion.RequestID,
				"status", status, "detail", detail)
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", detail, time.Time{},
				controller.period, []LeaseKind{})
		}
		controller.fence(prestigePhaseFencedConvert, now, "rejected_with_inventory_delta")
	}
	if found && status == "OK" && !converted && !unchanged {
		controller.fence(prestigePhaseFencedConvert, now, "convert_delta_mismatch")
	}
	if controller.reconnectAdopted {
		switch {
		case converted && sameReputeValue(state, baseline.Repute):
			controller.reconnectAdopted = false
			controller.unknownSince = time.Time{}
			controller.setPhase(prestigePhaseUseToken, "convert_reconciled_after_reconnect")
			controller.event("PRESTIGE_CONVERT_RECONNECTED", "request_id", controller.conversion.RequestID,
				"period", controller.period, "level", level, "result", "applied")
			return prestigeEvaluation(TaskStatusReady, "prestige_token_ready", "authoritative_reconnect_delta",
				time.Time{}, controller.period, []LeaseKind{LeaseAction, LeaseItem})
		case converted:
			controller.beginRelease(true, "convert_reconciled_repute_changed")
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "leave_token_unconsumed",
				time.Time{}, controller.period, []LeaseKind{})
		case unchanged:
			controller.beginRelease(false, "reconnect_proved_convert_not_applied")
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "no_resend_after_reconnect",
				time.Time{}, controller.period, []LeaseKind{})
		default:
			controller.beginRelease(false, "reconnect_convert_delta_mismatch")
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "authoritative_delta_mismatch",
				time.Time{}, controller.period, []LeaseKind{})
		}
	}
	if controller.conversion.Deadline.IsZero() || !now.Before(controller.conversion.Deadline) {
		if tracking == adminOperationTrackingMissing {
			controller.fence(prestigePhaseFencedConvert, now, "convert_receipt_timeout")
		} else {
			controller.conversion.Deadline = now.Add(taskPollInterval)
		}
	}
	result := "waiting"
	next := controller.conversion.Deadline
	if controller.phase == prestigePhaseFencedConvert {
		result = controller.unknownResult(now)
		next = controller.reconnectDeadline()
	}
	if next.IsZero() {
		next = now.Add(taskPollInterval)
	}
	return prestigeEvaluation(TaskStatusWaitingReceipt, "prestige_convert_reconcile", result,
		next, controller.period, []LeaseKind{LeaseItem})
}

func (controller *PrestigeController) stepUse(context TaskStepContext) TaskStepResult {
	if !prestigeLeaseHeld(context, LeaseAction) || !prestigeLeaseHeld(context, LeaseItem) {
		if controller.context.Valid() {
			if controller.use.WriteAttempted {
				controller.fence(prestigePhaseFencedUse, context.Now, "scheduler_lease_missing")
				controller.unknownSince = context.Now.Add(-controller.config.ReconnectAfter)
				return prestigeStep(TaskStatusWaitingReceipt, "prestige_lease_missing",
					"use_requires_action_item", controller.reconnectDeadline(), controller.period,
					[]LeaseKind{LeaseItem})
			}
			controller.beginRelease(false, "scheduler_lease_missing_before_use")
			return prestigeStep(TaskStatusReady, "prestige_release_due", "use_requires_action_item",
				time.Time{}, controller.period, []LeaseKind{})
		}
		return prestigeStep(TaskStatusFailedSafe, "prestige_lease_missing", "use_requires_action_item",
			time.Time{}, controller.period, nil)
	}
	state, known := controller.repute.Get(controller.selected.Repute.Camp, controller.selected.Repute.Class)
	if !known {
		return controller.stepDataUnknown(context.Now, "prestige_repute_unknown")
	}
	if !controller.selected.untouched(state) {
		controller.beginRelease(true, "repute_changed_before_use")
		return prestigeStep(TaskStatusReady, "prestige_release_due", "leave_token_unconsumed",
			time.Time{}, controller.period, []LeaseKind{})
	}
	summary := controller.snapshotInventory()
	level := controller.selected.Token.Level
	if level >= uint8(len(summary.TokenKnown)) || !summary.TokenKnown[level] {
		return controller.stepDataUnknown(context.Now, "prestige_token_count_unknown")
	}
	if summary.Token[level] == 0 || summary.TokenItemID[level] == 0 {
		controller.beginRelease(false, "token_missing_before_use")
		return prestigeStep(TaskStatusReady, "prestige_release_due", "authoritative_token_missing",
			time.Time{}, controller.period, []LeaseKind{})
	}
	if controller.send == nil {
		controller.beginRelease(false, "use_sender_unavailable")
		return prestigeStep(TaskStatusReady, "prestige_release_due", "sender_dependency_missing",
			time.Time{}, controller.period, []LeaseKind{})
	}
	controller.unknownSince = time.Time{}
	if !allowItemAction(controller.limiter, context.Now) {
		return prestigeStep(TaskStatusCooldown, "prestige_use_throttled", "", context.Now.Add(taskPollInterval),
			controller.period, []LeaseKind{})
	}
	if !controller.ensureOwnership(context.State.Generation, context.Now, "use_token") {
		return prestigeStep(TaskStatusParked, "prestige_context_busy", "", context.Now.Add(taskPollInterval),
			controller.period, []LeaseKind{})
	}
	current, exists := controller.inventory.FindID(summary.TokenItemID[level])
	if !exists || current.Template != controller.selected.Token || !gsitem.IsBagRoom(current.Room) ||
		controller.inventory.Revision() != summary.Revision {
		controller.inventorySummary.Revision = 0
		return prestigeStep(TaskStatusReady, "prestige_token_moved", "refind_before_write",
			time.Time{}, controller.period, []LeaseKind{})
	}
	controller.use = prestigeUseFlight{
		ItemID: current.ID, StartedAt: context.Now, Deadline: context.Now.Add(controller.config.UseTimeout),
		Baseline: PrestigeMutationBaseline{
			InventoryRevision: summary.Revision, CurrencyCount: summary.Money,
			TokenCount: summary.Token[level], Repute: state,
		},
		WriteAttempted: true,
	}
	err := controller.send.Send(gsitem.BuildUseItem(current.Room, current.X, current.Y))
	if err != nil {
		if SendThrottled(err) {
			controller.use = prestigeUseFlight{}
			controller.nextTry = context.Now.Add(taskPollInterval)
			return prestigeStep(TaskStatusCooldown, "prestige_use_not_sent", "governor_throttled",
				controller.nextTry, controller.period, []LeaseKind{})
		}
		controller.fence(prestigePhaseFencedUse, context.Now, "use_transport_unknown")
		controller.event("PRESTIGE_USE_TRANSPORT_UNKNOWN", "item_id", current.ID, "error", err,
			"period", controller.period)
		return prestigeStep(TaskStatusWaitingReceipt, "prestige_use_unknown", err.Error(),
			controller.reconnectDeadline(), controller.period, []LeaseKind{LeaseItem})
	}
	controller.nextTry = time.Time{}
	controller.setPhase(prestigePhaseWaitUse, "use_sent")
	controller.event("PRESTIGE_USE_SENT", "item_id", current.ID, "period", controller.period,
		"priority", controller.selected.Priority, "level", level, "room", current.Room,
		"x", current.X, "y", current.Y, "payload_bytes", 4,
		"inventory_revision", summary.Revision, "repute_revision", state.Revision)
	return prestigeStep(TaskStatusWaitingReceipt, "prestige_use_pending", "", controller.use.Deadline,
		controller.period, []LeaseKind{LeaseItem})
}

func (controller *PrestigeController) reconcileUse(now time.Time) TaskEvaluation {
	level := controller.selected.Token.Level
	summary := controller.snapshotInventory()
	state, known := controller.repute.Get(controller.selected.Repute.Camp, controller.selected.Repute.Class)
	if level >= uint8(len(summary.TokenKnown)) || !summary.TokenKnown[level] || !known {
		return prestigeEvaluation(TaskStatusWaitingData, "prestige_use_snapshot_unknown", "",
			now.Add(taskPollInterval),
			controller.period, nil)
	}
	baseline := controller.use.Baseline
	inventoryAdvanced := summary.Revision > baseline.InventoryRevision || controller.reconnectAdopted
	reputeAdvanced := state.Revision > baseline.Repute.Revision || controller.reconnectAdopted
	tokenConsumed := baseline.TokenCount > 0 && summary.Token[level]+1 == baseline.TokenCount
	reputeApplied := controller.selected.exactReputeDelta(baseline.Repute, state)
	dualApplied := inventoryAdvanced && reputeAdvanced && tokenConsumed && reputeApplied
	unchanged := summary.Token[level] == baseline.TokenCount && sameReputeValue(state, baseline.Repute)

	if !controller.use.ResultConflict && dualApplied &&
		(controller.use.ResultSeen && controller.use.ResultAccepted || controller.reconnectAdopted) {
		controller.beginRelease(true, "repute_token_applied")
		controller.event("PRESTIGE_USE_CONFIRMED", "item_id", controller.use.ItemID,
			"period", controller.period, "level", level, "inventory_revision", summary.Revision,
			"repute_revision", state.Revision, "repute_level", state.Level, "repute_value", state.Value,
			"reconnect_evidence", controller.reconnectAdopted)
		return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "", time.Time{},
			controller.period, []LeaseKind{})
	}
	if controller.use.ResultSeen && !controller.use.ResultAccepted && unchanged {
		controller.beginRelease(false, "repute_token_rejected")
		return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "use_result_rejected",
			time.Time{}, controller.period, []LeaseKind{})
	}
	// A post-login authoritative snapshot belongs to a new transport session.
	// The old native item-use write is never resent: unchanged and mismatched
	// effects both terminate this period after the authoritative comparison.
	if controller.reconnectAdopted {
		if unchanged {
			controller.beginRelease(false, "reconnect_proved_use_not_applied")
			return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "no_resend_after_reconnect",
				time.Time{}, controller.period, []LeaseKind{})
		}
		controller.beginRelease(false, "reconnect_use_delta_mismatch")
		return prestigeEvaluation(TaskStatusReady, "prestige_release_due", "authoritative_delta_mismatch",
			time.Time{}, controller.period, []LeaseKind{})
	}
	if controller.use.ResultConflict || controller.use.ResultSeen && !controller.use.ResultAccepted && !unchanged {
		controller.fence(prestigePhaseFencedUse, now, "use_result_conflict")
	}
	if controller.use.Deadline.IsZero() || !now.Before(controller.use.Deadline) {
		controller.fence(prestigePhaseFencedUse, now, "use_convergence_timeout")
	}
	result := "waiting"
	next := controller.use.Deadline
	if controller.phase == prestigePhaseFencedUse {
		result = controller.unknownResult(now)
		next = controller.reconnectDeadline()
	}
	if next.IsZero() {
		next = now.Add(taskPollInterval)
	}
	return prestigeEvaluation(TaskStatusWaitingReceipt, "prestige_use_reconcile", result,
		next, controller.period, []LeaseKind{LeaseItem})
}

func (controller *PrestigeController) beginRelease(success bool, reason string) {
	controller.terminalSuccess = success
	controller.terminalReason = reason
	controller.unknownSince = time.Time{}
	controller.setPhase(prestigePhaseRelease, reason)
}

func (controller *PrestigeController) stepRelease(now time.Time) TaskStepResult {
	if controller.context.Valid() {
		if controller.contextGate != nil && controller.contextGate.OwnedBy(controller.context) {
			if !controller.contextGate.Release(controller.context,
				RuntimeContextReleaseProof{TerminalObserved: true, Reason: controller.terminalReason}) {
				controller.unknownSince = now.Add(-controller.config.ReconnectAfter)
				controller.event("PRESTIGE_CONTEXT_RELEASE_FAILED", "period", controller.period,
					"reason", controller.terminalReason, "observed_at", now.Format(time.RFC3339Nano))
				return prestigeStep(TaskStatusFailedSafe, "prestige_context_release_recovery", "context_release_failed",
					time.Time{}, controller.period, nil)
			}
		} else {
			controller.event("PRESTIGE_CONTEXT_RELEASE_LOST", "period", controller.period,
				"reason", controller.terminalReason, "observed_at", now.Format(time.RFC3339Nano))
		}
	}
	if controller.arbiter != nil {
		controller.arbiter.Release(prestigeArbiterOwner)
	}
	period := controller.period
	result := controller.terminalReason
	controller.doneFor = period
	controller.event("PRESTIGE_PERIOD_TERMINAL", "period", period, "success", controller.terminalSuccess,
		"reason", result, "priority", controller.selected.Priority, "level", controller.selected.Token.Level)
	controller.resetActive()
	return prestigeStep(TaskStatusDoneForPeriod, "prestige_period_complete", "", time.Time{}, period, []LeaseKind{})
}

func (controller *PrestigeController) stepDataUnknown(now time.Time, reason string) TaskStepResult {
	if !controller.context.Valid() {
		return prestigeStep(TaskStatusWaitingData, reason, "", time.Time{}, controller.period, []LeaseKind{})
	}
	if controller.unknownSince.IsZero() {
		controller.unknownSince = now
	}
	return prestigeStep(TaskStatusWaitingData, reason, "active_context_waiting_authoritative_snapshot",
		controller.reconnectDeadline(), controller.period, nil)
}

func (controller *PrestigeController) ensureOwnership(generation uint64, now time.Time, phase string) bool {
	if controller.contextGate == nil || controller.arbiter == nil || generation == 0 || now.IsZero() {
		return false
	}
	if controller.context.Valid() {
		if controller.context.Generation != generation || !controller.contextGate.OwnedBy(controller.context) {
			return false
		}
		if !controller.arbiter.Acquire(prestigeArbiterOwner, now) {
			return false
		}
		controller.contextGate.UpdatePhase(controller.context, phase)
		return true
	}
	if controller.contextGate.State().Held() || !controller.arbiter.Acquire(prestigeArbiterOwner, now) {
		return false
	}
	token, acquired := controller.contextGate.Acquire(ContextPrestige, TaskIDPrestigeMaintenance,
		controller.contextKey(), generation, phase, now)
	if !acquired {
		controller.arbiter.Release(prestigeArbiterOwner)
		return false
	}
	controller.context = token
	controller.acquiredAt = now
	return true
}

func (controller *PrestigeController) contextKey() string {
	return prestigeContextKey(controller.config.Role, controller.period, controller.selected.Token.Level)
}

func prestigeContextKey(role, period string, level uint8) string {
	return fmt.Sprintf("prestige:%s:%s:%d", role, period, level)
}

func (controller *PrestigeController) setPhase(next prestigePhase, reason string) {
	if controller.phase == next {
		return
	}
	previous := controller.phase
	controller.phase = next
	if controller.context.Valid() && controller.contextGate != nil {
		controller.contextGate.UpdatePhase(controller.context, next.String())
	}
	controller.event("PRESTIGE_PHASE_CHANGE", "old_phase", previous.String(),
		"new_phase", next.String(), "period", controller.period, "reason", reason,
		"priority", controller.selected.Priority, "level", controller.selected.Token.Level)
}

func (controller *PrestigeController) fence(phase prestigePhase, now time.Time, reason string) {
	alreadyFenced := controller.phase == phase && !controller.unknownSince.IsZero()
	if controller.unknownSince.IsZero() {
		controller.unknownSince = now
	}
	controller.setPhase(phase, reason)
	if alreadyFenced {
		return
	}
	controller.event("PRESTIGE_MUTATION_FENCED", "phase", phase.String(), "reason", reason,
		"period", controller.period, "request_id", controller.conversion.RequestID,
		"item_id", controller.use.ItemID)
}

func (controller *PrestigeController) requireAuthoritativeReconnect(now time.Time, reason string) bool {
	switch {
	case controller.use.WriteAttempted || controller.phase == prestigePhaseWaitUse ||
		controller.phase == prestigePhaseFencedUse:
		controller.fence(prestigePhaseFencedUse, now, reason)
	case !controller.conversion.StartedAt.IsZero() &&
		(controller.phase == prestigePhaseSubmitConvert || controller.phase == prestigePhaseWaitConvert ||
			controller.phase == prestigePhaseFencedConvert):
		controller.fence(prestigePhaseFencedConvert, now, reason)
	default:
		return false
	}
	controller.unknownSince = now.Add(-controller.config.ReconnectAfter)
	return true
}

func (controller *PrestigeController) reconnectDeadline() time.Time {
	if controller.unknownSince.IsZero() {
		return time.Time{}
	}
	return controller.unknownSince.Add(controller.config.ReconnectAfter)
}

func (controller *PrestigeController) unknownResult(now time.Time) string {
	deadline := controller.reconnectDeadline()
	if !deadline.IsZero() && !now.Before(deadline) {
		return "reconnect_required"
	}
	return "mutation_unknown_no_resend"
}

func (controller *PrestigeController) NeedsReconnect(now time.Time) bool {
	if controller == nil || controller.unknownSince.IsZero() {
		return false
	}
	return !now.Before(controller.unknownSince.Add(controller.config.ReconnectAfter))
}

func (controller *PrestigeController) Recover(context TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil && controller.Active() {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "prestige_authoritative_reconcile"}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "prestige_read_only_retry"}
}

func (controller *PrestigeController) Checkpoint() PrestigeCheckpoint {
	if controller == nil {
		return PrestigeCheckpoint{}
	}
	return PrestigeCheckpoint{
		Version: prestigeCheckpointVersion, Role: controller.config.Role,
		Phase: controller.phase.String(), Period: controller.period, DoneFor: controller.doneFor,
		Priority: controller.selected.Priority, Level: controller.selected.Token.Level,
		ContextAcquiredAtUnixNano: unixNano(controller.acquiredAt),
		UnknownSinceUnixNano:      unixNano(controller.unknownSince), NextTryUnixNano: unixNano(controller.nextTry),
		ConversionRequestID:        controller.conversion.RequestID,
		ConversionStartedUnixNano:  unixNano(controller.conversion.StartedAt),
		ConversionDeadlineUnixNano: unixNano(controller.conversion.Deadline),
		ConversionBaseline:         controller.conversion.Baseline,
		UseItemID:                  controller.use.ItemID, UseStartedUnixNano: unixNano(controller.use.StartedAt),
		UseDeadlineUnixNano: unixNano(controller.use.Deadline), UseBaseline: controller.use.Baseline,
		UseWriteAttempted: controller.use.WriteAttempted, UseResultSeen: controller.use.ResultSeen,
		UseResultAccepted: controller.use.ResultAccepted, UseResultConflict: controller.use.ResultConflict,
		TerminalSuccess: controller.terminalSuccess, TerminalReason: controller.terminalReason,
	}
}

// Restore adopts an active logical context into a new session generation.
// Any checkpoint that may have written a native item-use packet is forced into
// FENCED_USE and can only reconcile; it can never return to USE_TOKEN.
func (controller *PrestigeController) Restore(checkpoint PrestigeCheckpoint, generation uint64,
	now time.Time) error {
	if controller == nil {
		return fmt.Errorf("prestige controller is nil")
	}
	if controller.Active() || controller.context.Valid() {
		return fmt.Errorf("prestige controller is already active")
	}
	if checkpoint.Version != prestigeCheckpointVersion {
		return fmt.Errorf("prestige checkpoint version %d is unsupported", checkpoint.Version)
	}
	if controller.config.Role == "" ||
		!strings.EqualFold(strings.TrimSpace(checkpoint.Role), controller.config.Role) {
		return fmt.Errorf("prestige checkpoint role mismatch")
	}
	if generation == 0 || generation > maxLuaExactInteger || now.IsZero() {
		return fmt.Errorf("prestige restore generation or time is invalid")
	}
	phase, valid := parsePrestigePhase(checkpoint.Phase)
	if !valid {
		return fmt.Errorf("prestige checkpoint phase %q is invalid", checkpoint.Phase)
	}
	if phase == prestigePhaseIdle {
		controller.doneFor = checkpoint.DoneFor
		return nil
	}
	if !controller.config.DirectEnabled || !controller.config.SharedPeriodLedgerReady {
		return fmt.Errorf("prestige active checkpoint is disabled by mutation policy")
	}
	entry, found := prestigeCatalogEntryByLevel(checkpoint.Level)
	if !found || entry.Priority != checkpoint.Priority || checkpoint.Period == "" {
		return fmt.Errorf("prestige checkpoint selection is invalid")
	}
	acquiredAt := timeFromUnixNano(checkpoint.ContextAcquiredAtUnixNano)
	unknownSince := timeFromUnixNano(checkpoint.UnknownSinceUnixNano)
	nextTry := timeFromUnixNano(checkpoint.NextTryUnixNano)
	conversion := prestigeConversionFlight{
		RequestID: checkpoint.ConversionRequestID,
		StartedAt: timeFromUnixNano(checkpoint.ConversionStartedUnixNano),
		Deadline:  timeFromUnixNano(checkpoint.ConversionDeadlineUnixNano),
		Baseline:  checkpoint.ConversionBaseline,
	}
	use := prestigeUseFlight{
		ItemID: checkpoint.UseItemID, StartedAt: timeFromUnixNano(checkpoint.UseStartedUnixNano),
		Deadline: timeFromUnixNano(checkpoint.UseDeadlineUnixNano), Baseline: checkpoint.UseBaseline,
		WriteAttempted: checkpoint.UseWriteAttempted, ResultSeen: checkpoint.UseResultSeen,
		ResultAccepted: checkpoint.UseResultAccepted, ResultConflict: checkpoint.UseResultConflict,
	}
	if checkpoint.UseWriteAttempted || phase == prestigePhaseWaitUse || phase == prestigePhaseFencedUse {
		phase = prestigePhaseFencedUse
		// The reconnect itself is fresh authoritative evidence. Re-arm the
		// fence from this session so NeedsReconnect cannot immediately close it
		// before reconcileUse observes the new inventory/reputation snapshot.
		unknownSince = now
	} else if phase == prestigePhaseWaitConvert || phase == prestigePhaseFencedConvert ||
		phase == prestigePhaseSubmitConvert && !conversion.StartedAt.IsZero() {
		phase = prestigePhaseFencedConvert
		// StartedAt is written before the operation call. A callback panic or
		// ambiguous queue write can therefore leave SUBMIT_CONVERT behind even
		// though the deterministic mutation may already exist.
		unknownSince = now
	} else if phase == prestigePhaseRelease {
		// Terminal reconciliation already completed. Let the new context run its
		// release step instead of carrying an overdue fence into another reconnect.
		unknownSince = time.Time{}
		nextTry = time.Time{}
	}
	switch phase {
	case prestigePhaseFencedConvert:
		if !validPrestigeConversionFlight(entry, conversion) {
			return fmt.Errorf("prestige checkpoint conversion flight is invalid")
		}
	case prestigePhaseFencedUse:
		if !validPrestigeUseFlight(entry, use) {
			return fmt.Errorf("prestige checkpoint item-use flight is invalid")
		}
	case prestigePhaseRelease:
		if checkpoint.TerminalReason == "" {
			return fmt.Errorf("prestige checkpoint terminal reason is missing")
		}
	case prestigePhaseSubmitConvert, prestigePhaseUseToken:
		// These phases have not emitted a non-idempotent native item write.
		// The completed login barrier is a fresh authority boundary for retry.
		unknownSince = time.Time{}
		nextTry = time.Time{}
	}
	reconnectEvidence := phase == prestigePhaseFencedConvert || phase == prestigePhaseFencedUse
	contextKey := prestigeContextKey(controller.config.Role, checkpoint.Period, entry.Token.Level)
	if controller.contextGate == nil || controller.arbiter == nil ||
		controller.contextGate.State().Held() || !controller.arbiter.Acquire(prestigeArbiterOwner, now) {
		return fmt.Errorf("prestige restore ownership is unavailable")
	}
	token, adopted := controller.contextGate.Adopt(ContextPrestige, TaskIDPrestigeMaintenance,
		contextKey, generation, phase.String(), acquiredAt, now)
	if !adopted {
		controller.arbiter.Release(prestigeArbiterOwner)
		return fmt.Errorf("prestige restore context adoption failed")
	}
	controller.doneFor = checkpoint.DoneFor
	controller.period = checkpoint.Period
	controller.selected = entry
	controller.acquiredAt = acquiredAt
	controller.unknownSince = unknownSince
	controller.nextTry = nextTry
	controller.conversion = conversion
	controller.use = use
	controller.terminalSuccess = checkpoint.TerminalSuccess
	controller.terminalReason = checkpoint.TerminalReason
	controller.phase = phase
	controller.context = token
	controller.reconnectAdopted = reconnectEvidence
	controller.event("PRESTIGE_CONTEXT_RESTORED", "period", controller.period,
		"phase", phase.String(), "generation", generation, "level", entry.Token.Level,
		"non_idempotent_write_fenced", checkpoint.UseWriteAttempted)
	return nil
}

func validPrestigeConversionFlight(entry PrestigeCatalogEntry, flight prestigeConversionFlight) bool {
	return !flight.StartedAt.IsZero() && flight.Deadline.After(flight.StartedAt) &&
		flight.Baseline.CurrencyCount >= PrestigeConvertCost && flight.Baseline.TokenCount == 0 &&
		flight.Baseline.Repute.Key == entry.Repute && entry.untouched(flight.Baseline.Repute)
}

func validPrestigeUseFlight(entry PrestigeCatalogEntry, flight prestigeUseFlight) bool {
	return flight.WriteAttempted && flight.ItemID != 0 && !flight.StartedAt.IsZero() &&
		flight.Deadline.After(flight.StartedAt) && flight.Baseline.TokenCount > 0 &&
		flight.Baseline.Repute.Key == entry.Repute && entry.untouched(flight.Baseline.Repute) &&
		(!flight.ResultAccepted || flight.ResultSeen)
}

func (controller *PrestigeController) admissionAt(snapshot gsclock.Snapshot, period string,
	now time.Time) (time.Time, bool) {
	if controller == nil || !snapshot.Known || snapshot.Stale || snapshot.Unstable ||
		snapshot.ServerTime.IsZero() || period == "" || now.IsZero() {
		return time.Time{}, false
	}
	window := controller.config.AdmissionWindow
	if window < time.Second {
		return time.Time{}, true
	}
	if controller.admissionPeriod != period || controller.admissionServerAt.IsZero() {
		periodStart, err := time.ParseInLocation("20060102-15", period, snapshot.ServerTime.Location())
		if err != nil || snapshot.ServerTime.Before(periodStart) ||
			!snapshot.ServerTime.Before(periodStart.Add(prestigeMaintenancePeriod)) {
			return time.Time{}, false
		}
		slots := uint64(window / time.Second)
		offset := stablePrestigeSlot(controller.config.Role, period, slots)
		controller.admissionPeriod = period
		controller.admissionServerAt = periodStart.Add(time.Duration(offset) * time.Second)
	}
	serverEligibleAt := controller.admissionServerAt
	if !serverEligibleAt.After(snapshot.ServerTime) {
		return time.Time{}, true
	}
	return now.Add(serverEligibleAt.Sub(snapshot.ServerTime)), true
}

func stablePrestigeSlot(role, period string, slots uint64) uint64 {
	if slots == 0 {
		return 0
	}
	var hash uint32 = 2166136261
	for _, value := range [...]string{role, PrestigePolicyVersion, period} {
		for index := 0; index < len(value); index++ {
			hash ^= uint32(value[index])
			hash *= 16777619
		}
		hash ^= 0xff
		hash *= 16777619
	}
	return uint64(hash) % slots
}

func (controller *PrestigeController) snapshotInventory() prestigeInventorySummary {
	if controller.inventory == nil {
		return prestigeInventorySummary{}
	}
	revision := controller.inventory.Revision()
	if controller.inventorySummary.Revision == revision && revision != 0 {
		return controller.inventorySummary
	}
	items, current := controller.inventory.SnapshotWithRevision()
	summary := prestigeInventorySummary{Revision: current, MoneyKnown: true}
	for index := range summary.TokenKnown {
		summary.TokenKnown[index] = true
	}
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) {
			continue
		}
		count := uint64(item.Count)
		knownCount := item.HasSyncFields(gsitem.SyncCount)
		if item.Template == PrestigeCurrencyTemplate {
			if !knownCount {
				summary.MoneyKnown = false
			} else {
				summary.Money += count
			}
			continue
		}
		if item.Template.Genre != 18 || item.Template.Detail != 1 || item.Template.Particular != 529 ||
			item.Template.Level == 0 || item.Template.Level >= uint8(len(summary.Token)) {
			continue
		}
		level := item.Template.Level
		if !knownCount {
			summary.TokenKnown[level] = false
		} else {
			summary.Token[level] += count
		}
		if summary.TokenItemID[level] == 0 {
			summary.TokenItemID[level] = item.ID
		}
	}
	controller.inventorySummary = summary
	return summary
}

func (controller *PrestigeController) clearAdmission() {
	controller.period = ""
	controller.selected = PrestigeCatalogEntry{}
	controller.phase = prestigePhaseIdle
	controller.nextTry = time.Time{}
	controller.unknownSince = time.Time{}
	controller.conversion = prestigeConversionFlight{}
	controller.use = prestigeUseFlight{}
	controller.reconnectAdopted = false
	controller.terminalSuccess = false
	controller.terminalReason = ""
}

func (controller *PrestigeController) resetActive() {
	controller.phase = prestigePhaseIdle
	controller.period = ""
	controller.selected = PrestigeCatalogEntry{}
	controller.context = RuntimeContextToken{}
	controller.acquiredAt = time.Time{}
	controller.nextTry = time.Time{}
	controller.unknownSince = time.Time{}
	controller.conversion = prestigeConversionFlight{}
	controller.use = prestigeUseFlight{}
	controller.reconnectAdopted = false
	controller.terminalSuccess = false
	controller.terminalReason = ""
}

func (controller *PrestigeController) logBlocked(period string, entry PrestigeCatalogEntry, detail string) {
	key := fmt.Sprintf("%s:%d:%s", period, entry.Token.Level, detail)
	if controller.lastBlockedKey == key {
		return
	}
	controller.lastBlockedKey = key
	controller.event("PRESTIGE_DEPLOYMENT_BLOCKED", "period", period,
		"priority", entry.Priority, "level", entry.Token.Level, "reason", detail,
		"downstream_skip_allowed", false)
}

func (controller *PrestigeController) logGateBlocked(period, detail string) {
	key := period + ":gate:" + detail
	if controller.lastBlockedKey == key {
		return
	}
	controller.lastBlockedKey = key
	controller.event("PRESTIGE_DEPLOYMENT_BLOCKED", "period", period, "reason", detail,
		"direct_enabled", controller.config.DirectEnabled)
}

func (controller *PrestigeController) event(name string, fields ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func sameReputeValue(left, right gsrepute.State) bool {
	return left.Known && right.Known && left.Camp == right.Camp && left.Class == right.Class &&
		left.Level == right.Level && left.Value == right.Value
}

func prestigeLeaseHeld(context TaskStepContext, kind LeaseKind) bool {
	lease := context.Leases.Lease(kind)
	return lease.Held() && lease.Owner == TaskIDPrestigeMaintenance &&
		lease.Generation == context.State.Generation
}

func prestigeEvaluation(status TaskStatus, reason, block string, next time.Time, period string,
	leases []LeaseKind) TaskEvaluation {
	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RequiredLeases: leases,
		PendingOperation: prestigePendingOperation(status, reason), Result: block,
	}
}

func prestigeStep(status TaskStatus, reason, block string, next time.Time, period string,
	retain []LeaseKind) TaskStepResult {
	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period,
		PendingOperation: prestigePendingOperation(status, reason), Result: block,
		RetainLeases: retain,
	}
}

func prestigeReconcileWaitStep(context TaskStepContext, period string) TaskStepResult {
	reason := context.State.TriggerReason
	if reason == "" {
		reason = "prestige_reconcile_wait"
	}
	return TaskStepResult{
		Status: TaskStatusWaitingReceipt, TriggerReason: reason,
		BlockReason: context.State.BlockReason, NextEligibleAt: context.Now.Add(taskPollInterval),
		PeriodKey: period, PendingOperation: string(TaskIDPrestigeMaintenance),
		Receipt: context.State.Receipt, Result: context.State.Result,
		RetainLeases: []LeaseKind{LeaseItem},
	}
}

func prestigePendingOperation(status TaskStatus, reason string) string {
	if status == TaskStatusWaitingReceipt || reason == "prestige_convert_reconcile" ||
		reason == "prestige_use_reconcile" {
		return string(TaskIDPrestigeMaintenance)
	}
	return ""
}

func unixNano(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixNano()
}

func timeFromUnixNano(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.Unix(0, value)
}

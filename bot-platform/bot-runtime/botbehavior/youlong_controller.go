package botbehavior

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

const (
	TaskIDYoulongInstance TaskID = "YOULONG_INSTANCE_SESSION"

	// youlongTaskPriority cố ý đứng cao, chỉ dưới tự vệ. Không phải để tranh lượt
	// với chuỗi vật phẩm — cổng personalProgressionSettled đã chặn việc đó từ pha
	// IDLE — mà để khi nhân vật ĐÃ ở trong phòng thì không task nào cướp được lượt
	// làm nó kẹt lại bên trong. Hạ số này xuống là đổi một lỗi sai thứ tự lấy một
	// lỗi kẹt phòng, tệ hơn nhiều.
	youlongTaskPriority            = 2250
	youlongCheckpointVersion uint8 = 1
	youlongArbiterOwner            = "youlong-instance"
	youlongFightNPC                = uint16(3689)
	youlongMaximumRounds           = int32(1000000) // protocol safety bound; server receipt owns the quota
	youlongMaximumEntries          = int32(64)
	youlongRoomGuardRadius         = uint32(768)
	youlongSpawnTimeout            = 15 * time.Second
	youlongEntryTimeout            = 15 * time.Second
	youlongRevealTimeout           = 10 * time.Second
	youlongClaimTimeout            = 15 * time.Second
	youlongFinishTimeout           = 20 * time.Second
	youlongFightTimeout            = 5*time.Minute + 15*time.Second
	youlongReconnectAfter          = 90 * time.Second
	youlongWatchdogTimeout         = 8 * time.Minute
	youlongFreshRoundBudget        = 7 * time.Minute

	youlongMapPositionHash  = "cd227979c3e5de8394faceba24bf9c6d78e92b76a746521953a314f5b9394fe5"
	youlongRewardSourceHash = "6df941d5c008d6d7816af47f53684f954fd98aa825c3362f5d7d6f73402e4ff5"

	// youlongCoinMultiplier phải bằng đúng Youlongmibao.COIN_MULTIPLIER bên
	// youlongmibao_def.lua.
	//
	// Số này chỉ dùng để ĐOÁN TRƯỚC chênh lệch Tiền Du Long khi đổi thưởng theo
	// chế độ 2, rồi so với chênh lệch thật trong biên nhận. Đoán sai thì biên
	// nhận bị xếp vào "native_claim_consumed_unexpected_delta" và cả ngày Du Long
	// của nhân vật đó bị chốt PARTIAL_FAILED — dù phần thưởng ĐÃ vào túi.
	//
	// Trước đây chỗ này viết cứng "* 2" trong khi đoạn nhân đôi bên GetAward đã bị
	// comment lại từ lâu. Sổ ghi 18-19/08/2026: 341 lượt đánh, 217 lần đổi thưởng,
	// chỉ 54 lần ghi nhận thành công — và đúng 54 lần đó đều là chế độ 1 (nhận
	// thẳng vật phẩm). Không một lần nào chế độ 2 đi qua được.
	youlongCoinMultiplier = int32(1)
)

var (
	youlongTicketTemplate = gsitem.Template{Genre: 18, Detail: 1, Particular: 524, Level: 1}
	youlongMoneyTemplate  = gsitem.Template{Genre: 18, Detail: 1, Particular: 553, Level: 1}
)

type YoulongControllerConfig struct {
	Role       string
	Enabled    bool
	HooksReady bool
	Combat     bool
}

func (config YoulongControllerConfig) normalized() YoulongControllerConfig {
	config.Role = strings.TrimSpace(config.Role)
	return config
}

type youlongPhase uint8

const (
	youlongIdle youlongPhase = iota
	youlongAdmissionInspectSend
	youlongAdmissionInspectWait
	youlongAdmission
	youlongTicketSend
	youlongTicketWait
	youlongEntrySend
	youlongEntryWait
	youlongRecoverInspectSend
	youlongRecoverInspectWait
	youlongResolveInside
	youlongStartSend
	youlongStartWait
	youlongWaitFightNPC
	youlongCombat
	youlongWaitKillResult
	youlongShowSend
	youlongShowWait
	youlongClaimSend
	youlongClaimWait
	youlongSafeExit
	youlongFinishSend
	youlongExitWait
	youlongRelease
)

func (phase youlongPhase) String() string {
	switch phase {
	case youlongAdmissionInspectSend:
		return "INSPECT_OUTSIDE_LEDGER"
	case youlongAdmissionInspectWait:
		return "WAIT_OUTSIDE_LEDGER"
	case youlongAdmission:
		return "ADMISSION_CHECK"
	case youlongTicketSend:
		return "ENSURE_DAILY_TICKETS"
	case youlongTicketWait:
		return "WAIT_TICKET_RECEIPT"
	case youlongEntrySend:
		return "ENTER_ONCE"
	case youlongEntryWait:
		return "WAIT_INSTANCE_ENTER"
	case youlongRecoverInspectSend:
		return "RECOVER_INSIDE"
	case youlongRecoverInspectWait:
		return "WAIT_RECOVERY_INSPECT"
	case youlongResolveInside:
		return "RESOLVE_INSIDE_STATE"
	case youlongStartSend:
		return "START_FIGHT_ONCE"
	case youlongStartWait:
		return "WAIT_FIGHT_DEBIT"
	case youlongWaitFightNPC:
		return "WAIT_OWNED_FIGHT_NPC"
	case youlongCombat:
		return "SOLO_COMBAT"
	case youlongWaitKillResult:
		return "WAIT_KILL_RESULT"
	case youlongShowSend:
		return "SHOW_AWARD_ONCE"
	case youlongShowWait:
		return "WAIT_AWARD_BOARD"
	case youlongClaimSend:
		return "CLAIM_REWARD_ONCE"
	case youlongClaimWait:
		return "WAIT_CLAIM_RECEIPT"
	case youlongSafeExit:
		return "SAFE_EXIT_REQUIRED"
	case youlongFinishSend:
		return "FINISH_LEAVE_ONCE"
	case youlongExitWait:
		return "WAIT_INSTANCE_EXIT"
	case youlongRelease:
		return "RELEASE"
	default:
		return "IDLE"
	}
}

func parseYoulongPhase(value string) (youlongPhase, bool) {
	for phase := youlongIdle; phase <= youlongRelease; phase++ {
		if phase.String() == value {
			return phase, true
		}
	}
	return youlongIdle, false
}

type YoulongAnchor struct {
	MapID           int32
	RoomID          int32
	X               int32
	Y               int32
	MapPositionHash string
}

func (anchor YoulongAnchor) Valid() bool {
	return youlongMap(anchor.MapID) && anchor.RoomID >= 1 && anchor.RoomID <= 30 &&
		anchor.X > 0 && anchor.Y > 0 && anchor.MapPositionHash == youlongMapPositionHash
}

type YoulongCheckpoint struct {
	Version uint8
	Role    string
	Phase   string
	Day     string
	DoneFor string

	DebitedFightStarts int32
	ConfirmedRewards   int32
	TargetRounds       int32
	TargetRoundsKnown  bool
	Round              int32
	EntryOrdinal       uint64
	EntryMapGeneration uint64
	Anchor             YoulongAnchor

	TicketIntent string
	EntryIntent  string
	StartIntent  string
	ShowIntent   string
	ClaimIntent  string
	FinishIntent string

	Award                gsscript.YoulongAward
	AwardSet             bool
	ShowReceiptConfirmed bool
	ClaimMode            gsscript.YoulongClaimMode
	ClaimBase            int64
	ResultStep           int32

	TerminalOutcome string
	BoardCleared    bool
	DrainRequested  bool
	RevealAttempts  uint8

	ContextKey                     string
	ContextAcquiredAtUnixNano      int64
	ActionDeadlineUnixNano         int64
	FightDeadlineUnixNano          int64
	UnknownSinceUnixNano           int64
	NextTryUnixNano                int64
	LastAuthoritativeUnixNano      int64
	LastAuthoritativeMapID         int32
	LastAuthoritativeMapGeneration uint64
}

type YoulongController struct {
	config      YoulongControllerConfig
	log         *botlog.Logger
	bot         *Bot
	send        Sender
	limiter     *OperationLimiter
	contextGate *RuntimeContextGate
	arbiter     *ItemOperationArbiter

	phase   youlongPhase
	day     string
	doneFor string

	debits       int32
	rewards      int32
	targetRounds int32
	targetKnown  bool
	round        int32
	entryOrdinal uint64
	entryMapGen  uint64
	anchor       YoulongAnchor
	context      RuntimeContextToken
	contextKey   string
	contextAt    time.Time

	ticketIntent string
	entryIntent  string
	startIntent  string
	showIntent   string
	claimIntent  string
	finishIntent string

	award                gsscript.YoulongAward
	awardSet             bool
	showReceiptConfirmed bool
	claimMode            gsscript.YoulongClaimMode
	claimBase            int64
	resultStep           int32

	receipt    gsscript.YoulongReceipt
	receiptSet bool

	terminalOutcome string
	boardCleared    bool
	drainRequested  bool
	revealAttempts  uint8
	resumeWrite     bool

	actionDeadline time.Time
	fightDeadline  time.Time
	unknownSince   time.Time
	unknownReason  string
	nextTry        time.Time

	targetNpcID       uint32
	targetWorldRev    uint64
	lastAuthoritative time.Time
	lastMapID         int32
	lastMapGeneration uint64
	lastBlockedKey    string

	// departureMapID là map nhân vật đứng khi gửi ENTER. Giữ riêng vì lúc biên
	// nhận về thì nhân vật có thể đã ở trong phòng, không còn đọc được nữa.
	departureMapID int32
	// relocateTarget là thành đang đi tới để thử lại Mật Thất sau khi
	// GameServer của thành hiện tại từ chối; 0 nghĩa là không chuyển thành.
	// relocations đếm số lần đã chuyển trong ngày. Xem youlong_relocate.go.
	relocateTarget int32
	relocations    uint8
}

func NewYoulongController(config YoulongControllerConfig, log *botlog.Logger, bot *Bot,
	send Sender, limiter *OperationLimiter, contextGate *RuntimeContextGate,
	arbiter *ItemOperationArbiter) *YoulongController {

	return &YoulongController{
		config: config.normalized(), log: log, bot: bot, send: send, limiter: limiter,
		contextGate: contextGate, arbiter: arbiter,
	}
}

func YoulongTaskDefinition() TaskDefinition {
	return TaskDefinition{
		TaskID: TaskIDYoulongInstance, TaskGroup: TaskGroupMaintenance,
		Priority:          youlongTaskPriority,
		RequiredSnapshots: []SnapshotKind{SnapshotLogin, SnapshotCharacter, SnapshotWorld},
		RecheckSnapshots: []SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotWorld,
			SnapshotSkills, SnapshotServerTime, SnapshotEvent},
		EventConflictPolicy: EventConflictAllow,
		WatchdogTimeout:     youlongWatchdogTimeout,
		Description:         "single-owner Youlong instance session",
	}
}

func (controller *YoulongController) Active() bool {
	return controller != nil && controller.phase != youlongIdle
}

func (controller *YoulongController) HandleScriptCallback(event gsscript.CallbackEvent, now time.Time) bool {
	if controller == nil {
		return false
	}
	callback, matched, err := gsscript.ParseYoulongCallback(event)
	if !matched {
		return false
	}
	if err != nil {
		controller.event("YOULONG_CALLBACK_REJECTED", "error", err)
		if controller.context.Valid() {
			controller.latchExit("WAITING_DATA_OUTSIDE", "malformed_callback")
		}
		return true
	}
	switch callback.Kind {
	case gsscript.YoulongCallbackReceipt:
		if !controller.receiptMatches(callback.Receipt) {
			controller.event("YOULONG_RECEIPT_IGNORED", "action", callback.Receipt.Action,
				"intent", callback.Receipt.Intent, "phase", controller.phase.String())
			return true
		}
		if callback.Receipt.MapPositionHash != youlongMapPositionHash ||
			callback.Receipt.RewardSourceHash != youlongRewardSourceHash {
			controller.event("YOULONG_SOURCE_FINGERPRINT_MISMATCH",
				"map_hash", callback.Receipt.MapPositionHash,
				"reward_hash", callback.Receipt.RewardSourceHash)
			if controller.context.Valid() {
				controller.latchExit("WAITING_DATA_OUTSIDE", "source_fingerprint_mismatch")
			} else {
				controller.blockDay(callback.Receipt.Day, "source_fingerprint_mismatch")
				controller.releaseItemOwner()
				controller.resetActive(false)
			}
			return true
		}
		controller.receipt = callback.Receipt
		controller.receiptSet = true
		controller.lastAuthoritative = now
		controller.event("YOULONG_RECEIPT", "action", callback.Receipt.Action,
			"status", callback.Receipt.Status, "day", callback.Receipt.Day,
			"round", callback.Receipt.Round, "debits", callback.Receipt.DebitedFightStarts,
			"rewards", callback.Receipt.ConfirmedRewards,
			"entry_count", callback.Receipt.EntryCount, "detail", callback.Receipt.Detail)
	case gsscript.YoulongCallbackAward:
		if controller.phase != youlongShowWait && controller.phase != youlongRecoverInspectWait &&
			controller.phase != youlongResolveInside {
			return true
		}
		controller.award = callback.Award
		controller.awardSet = true
		controller.event("YOULONG_AWARD_OBSERVED", "round", controller.round,
			"genre", callback.Award.Item.Genre, "detail", callback.Award.Item.Detail,
			"particular", callback.Award.Item.Particular, "level", callback.Award.Item.Level,
			"change_coin", callback.Award.ChangeCoin)
	case gsscript.YoulongCallbackResult:
		if !controller.context.Valid() {
			return true
		}
		if !youlongResultStepAllowed(controller.phase, callback.Step) {
			controller.event("YOULONG_RESULT_STEP_IGNORED", "step", callback.Step,
				"round", controller.round, "phase", controller.phase.String())
			return true
		}
		controller.resultStep = callback.Step
		controller.event("YOULONG_RESULT_STEP", "step", callback.Step,
			"round", controller.round, "phase", controller.phase.String())
	}
	return true
}

func (controller *YoulongController) receiptMatches(receipt gsscript.YoulongReceipt) bool {
	if controller == nil {
		return false
	}
	if receipt.Action == "INSPECT" {
		return (controller.phase == youlongAdmissionInspectWait ||
			controller.phase == youlongRecoverInspectWait) && receipt.Day == controller.day
	}
	expected := ""
	switch receipt.Action {
	case "TICKETS":
		if controller.phase != youlongTicketWait {
			return false
		}
		expected = controller.ticketIntent
	case "ENTER":
		if controller.phase != youlongEntryWait {
			return false
		}
		expected = controller.entryIntent
	case "START":
		if controller.phase != youlongStartWait {
			return false
		}
		expected = controller.startIntent
	case "SHOW":
		if controller.phase != youlongShowWait {
			return false
		}
		expected = controller.showIntent
	case "CLAIM":
		if controller.phase != youlongClaimWait {
			return false
		}
		expected = controller.claimIntent
	case "FINISH":
		if controller.phase != youlongExitWait {
			return false
		}
		expected = controller.finishIntent
	}
	return expected != "" && receipt.Intent == expected && receipt.Day == controller.day
}

// ObserveAuthoritativeWorld runs before scheduler reconciliation. It restores
// a required owner from authoritative map evidence and never emits a packet.
func (controller *YoulongController) ObserveAuthoritativeWorld(snapshot ServerSnapshot,
	generation uint64, now time.Time) {
	if controller == nil || generation == 0 || now.IsZero() || !snapshot.Character.Meta.Known {
		return
	}
	inside := youlongMap(snapshot.Character.MapID)
	controller.lastAuthoritative = now
	controller.lastMapID = snapshot.Character.MapID
	if controller.bot != nil && controller.bot.world != nil {
		controller.lastMapGeneration = controller.bot.world.MapGeneration()
	}

	if inside && controller.phase == youlongIdle {
		controller.phase = youlongRecoverInspectSend
		controller.contextKey = controller.recoveryContextKey()
		controller.unknownSince = time.Time{}
		controller.event("YOULONG_LOGIN_INSIDE_RECOVERY", "map_id", snapshot.Character.MapID,
			"generation", generation)
	}
	if !controller.context.Valid() &&
		youlongPhaseRequiresContextAtMap(controller.phase, inside) {
		controller.acquireRecoveryContext(generation, now)
	}
	if controller.context.Valid() && controller.context.Generation != generation {
		if !inside && youlongPhaseOutsideCleanup(controller.phase) {
			if controller.canReleaseOutside() {
				controller.setPhase(youlongRelease, "generation_changed_outside_terminal")
			}
		} else {
			controller.markUnknown(now, "context_generation_changed")
			return
		}
	}
	if controller.context.Valid() && (controller.contextGate == nil ||
		!controller.contextGate.OwnedBy(controller.context)) {
		if controller.arbiter != nil {
			controller.arbiter.Release(youlongArbiterOwner)
		}
		controller.context = RuntimeContextToken{}
		if youlongPhaseRequiresContextAtMap(controller.phase, inside) {
			controller.acquireRecoveryContext(generation, now)
		}
		if youlongPhaseRequiresContextAtMap(controller.phase, inside) && !controller.context.Valid() {
			controller.markUnknown(now, "runtime_context_orphaned")
		}
	}
}

func (controller *YoulongController) acquireRecoveryContext(generation uint64, now time.Time) {
	if controller == nil || controller.contextGate == nil || controller.context.Valid() ||
		generation == 0 || now.IsZero() {
		return
	}
	if controller.contextKey == "" {
		controller.contextKey = controller.recoveryContextKey()
	}
	if controller.contextGate.State().Held() {
		return
	}
	token, acquired := controller.contextGate.Acquire(ContextYoulong, TaskIDYoulongInstance,
		controller.contextKey, generation, controller.phase.String(), now)
	if !acquired {
		return
	}
	controller.context = token
	controller.contextAt = now
}

func (controller *YoulongController) Reconcile(context TaskContext) TaskEvaluation {
	if controller == nil {
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_controller_unavailable", "", time.Time{}, "", nil)
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok || context.Now.IsZero() {
		if context.Now.IsZero() || controller.phase == youlongIdle {
			return youlongEvaluation(TaskStatusWaitingData, "youlong_snapshot_unavailable", "", time.Time{}, controller.day, nil)
		}
		controller.markUnknown(context.Now, "active_snapshot_unavailable")
		return youlongEvaluation(TaskStatusWaitingData, "youlong_snapshot_unavailable", "",
			controller.reconnectDeadline(), controller.day, nil)
	}
	controller.clearUnknown("active_snapshot_unavailable")
	inside := snapshot.Character.Meta.Known && youlongMap(snapshot.Character.MapID)
	outside := snapshot.Character.Meta.Known && !inside
	if youlongPhaseNeedsArbiter(controller.phase) && controller.arbiter != nil &&
		controller.arbiter.Busy() && !controller.arbiter.OwnedBy(youlongArbiterOwner) {
		return youlongEvaluation(TaskStatusParked, "youlong_item_arbiter_busy", controller.arbiter.Owner(),
			context.Now.Add(taskPollInterval), controller.day, nil)
	}

	if controller.phase == youlongIdle {
		return controller.reconcileIdle(snapshot, context.Now)
	}
	contextRequired := youlongPhaseRequiresContextAtMap(controller.phase, inside)
	if contextRequired && !controller.context.Valid() {
		controller.acquireRecoveryContext(context.State.Generation, context.Now)
		if !controller.context.Valid() {
			controller.markUnknown(context.Now, "youlong_context_unavailable")
			return youlongEvaluation(TaskStatusWaitingExternal, "youlong_context_recovery",
				"authoritative_reconnect_required", controller.reconnectDeadline(), controller.day, nil)
		}
	}
	if controller.context.Valid() && (controller.context.Generation != context.State.Generation ||
		controller.contextGate == nil || !controller.contextGate.OwnedBy(controller.context)) {
		if outside && youlongPhaseOutsideCleanup(controller.phase) {
			if controller.canReleaseOutside() {
				controller.setPhase(youlongRelease, "outside_after_context_fence")
				return youlongEvaluation(TaskStatusReady, "youlong_release_due", "", time.Time{}, controller.day, nil)
			}
		} else {
			controller.markUnknown(context.Now, "youlong_context_fenced")
			return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_context_fenced",
				"authoritative_reconnect_required", controller.reconnectDeadline(), controller.day, nil)
		}
	}

	if outside && youlongPhaseConfirmedInside(controller.phase) {
		if controller.boardCleared {
			controller.setPhase(youlongRelease, "authoritative_outside_observed")
			return youlongEvaluation(TaskStatusReady, "youlong_release_due", "", time.Time{}, controller.day, nil)
		}
		// The native room may expel a role between rounds. This is resumable while
		// the authoritative quota still has rounds, not a terminal day outcome.
		controller.ensureTerminalOutcome(controller.outcomeFromLedger())
		controller.setPhase(youlongFinishSend, "outside_cleanup_receipt_required")
		controller.resumeWrite = true
	}

	switch controller.phase {
	case youlongAdmissionInspectSend:
		return youlongEvaluation(TaskStatusReady, "youlong_outside_inspect_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction})
	case youlongAdmissionInspectWait:
		return controller.reconcileAdmissionInspect(snapshot, context.Now)
	case youlongAdmission:
		return controller.reconcileAdmission(snapshot, context.Now)
	case youlongTicketSend:
		return youlongEvaluation(TaskStatusReady, "youlong_ticket_request_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseItem})
	case youlongTicketWait:
		return controller.reconcileTicketReceipt(snapshot, context.Now)
	case youlongEntrySend:
		return youlongEvaluation(TaskStatusReady, "youlong_entry_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	case youlongEntryWait:
		return controller.reconcileEntry(snapshot, context.Now)
	case youlongRecoverInspectSend:
		if controller.day == "" {
			day, known := controller.serverDay(context.Now)
			if !known {
				controller.markUnknown(context.Now, "server_day_unknown_inside")
				return youlongEvaluation(TaskStatusWaitingData, "youlong_server_day_unknown_inside", "",
					controller.reconnectDeadline(), "", nil)
			}
			controller.clearUnknown("server_day_unknown_inside")
			controller.day = day
		}
		return youlongEvaluation(TaskStatusReady, "youlong_recovery_inspect_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction})
	case youlongRecoverInspectWait:
		return controller.reconcileInspect(snapshot, context.Now)
	case youlongResolveInside:
		return controller.reconcileInside(snapshot, context.Now)
	case youlongStartSend:
		return youlongEvaluation(TaskStatusReady, "youlong_fight_start_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseItem})
	case youlongStartWait:
		return controller.reconcileStartReceipt(snapshot, context.Now)
	case youlongWaitFightNPC:
		return controller.reconcileFightNPC(snapshot, context.Now)
	case youlongCombat:
		return controller.reconcileCombat(snapshot, context.Now)
	case youlongWaitKillResult:
		return controller.reconcileKillResult(context.Now)
	case youlongShowSend:
		return youlongEvaluation(TaskStatusReady, "youlong_award_reveal_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	case youlongShowWait:
		return controller.reconcileAward(snapshot, context.Now)
	case youlongClaimSend:
		return youlongEvaluation(TaskStatusReady, "youlong_claim_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseItem, LeaseDialog})
	case youlongClaimWait:
		return controller.reconcileClaimReceipt(snapshot, context.Now)
	case youlongSafeExit:
		controller.setPhase(youlongFinishSend, "safe_exit_latched")
		return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	case youlongFinishSend:
		return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	case youlongExitWait:
		return controller.reconcileExit(outside, context.Now)
	case youlongRelease:
		return youlongEvaluation(TaskStatusReady, "youlong_release_due", "", time.Time{}, controller.day, nil)
	default:
		controller.markUnknown(context.Now, "youlong_phase_invalid")
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_phase_invalid",
			controller.phase.String(), time.Time{}, controller.day, nil)
	}
}

func (controller *YoulongController) reconcileIdle(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if !controller.config.Enabled {
		return youlongEvaluation(TaskStatusNotApplicable, "youlong_disabled", "", time.Time{}, "", nil)
	}
	if !controller.config.HooksReady {
		controller.logBlocked("hooks_not_ready")
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_deployment_blocked", "hooks_not_ready",
			time.Time{}, "", nil)
	}
	if !controller.config.Combat || controller.bot == nil || controller.bot.mover == nil ||
		controller.bot.phase6CastFSM == nil {
		controller.logBlocked("combat_runtime_not_ready")
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_deployment_blocked",
			"combat_runtime_not_ready", time.Time{}, "", nil)
	}
	if controller.config.Role == "" || controller.bot == nil || controller.send == nil ||
		controller.contextGate == nil || controller.arbiter == nil {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_prerequisite_unknown", "",
			time.Time{}, "", nil)
	}
	if youlongMap(snapshot.Character.MapID) {
		controller.setPhase(youlongRecoverInspectSend, "inside_instance_discovered")
		return youlongEvaluation(TaskStatusReady, "youlong_recovery_required", "", time.Time{}, "",
			[]LeaseKind{LeaseAction})
	}
	// Giờ sự kiện thì KHÔNG mở lượt du long mới.
	//
	// Chốt đặt ở pha IDLE chứ không đặt bằng EventConflictPolicy trên
	// TaskDefinition, và đó là chủ ý: ParkWhenActive sẽ park cả nhân vật ĐANG ở
	// trong phòng — lúc đó nó giữ LeaseAction chứ không giữ LeaseItem/LeaseDialog
	// nên không lọt vào diện drainingTransaction — và nhân vật kẹt lại trong
	// phòng với RuntimeContextGate không bao giờ nhả. Chặn ở cửa vào thì con nào
	// đã vào vẫn đánh nốt rồi đi ra bình thường.
	if activity := snapshot.ActivityState(); !activity.Normal() {
		reason := string(activity.Gate)
		if !activity.Known {
			reason = "unknown"
		}
		return youlongEvaluation(TaskStatusParked, "youlong_event_window_active",
			"activity_gate:"+reason, now.Add(taskPollInterval), "", nil)
	}
	day, known := controller.serverDay(now)
	if !known {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_server_day_unknown", "", time.Time{}, "", nil)
	}
	if controller.doneFor == day {
		return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_day_terminal", "", time.Time{}, day, nil)
	}
	if reason := postForgeCombatProfileBlockReason(snapshot, controller.bot); reason != "" {
		if activityReadinessDataPending(reason) {
			return youlongEvaluation(TaskStatusWaitingData, "youlong_profile_snapshot_unknown",
				reason, time.Time{}, day, nil)
		}
		return youlongEvaluation(TaskStatusParked, "youlong_profile_incomplete", reason,
			now.Add(taskPollInterval), day, nil)
	}
	if reason := requiredEventEquipmentBlockReason(snapshot); reason != "" {
		if activityReadinessDataPending(reason) {
			return youlongEvaluation(TaskStatusWaitingData, "youlong_special_equipment_snapshot_unknown",
				reason, time.Time{}, day, nil)
		}
		return youlongEvaluation(TaskStatusParked, "youlong_special_equipment_incomplete", reason,
			now.Add(taskPollInterval), day, nil)
	}
	if reason := youlongSocialProfileBlockReason(snapshot, controller.bot); reason != "" {
		if activityReadinessDataPending(reason) {
			return youlongEvaluation(TaskStatusWaitingData, "youlong_social_snapshot_unknown",
				reason, time.Time{}, day, nil)
		}
		return youlongEvaluation(TaskStatusParked, "youlong_social_profile_incomplete", reason,
			now.Add(taskPollInterval), day, nil)
	}
	// Nhường cho tổ chức chỉ khi nhân vật đang NẰM TRONG một nghi thức đã đóng
	// băng (dựng PT lập tộc/lập bang). Nghi thức có hạn chờ riêng nên chỗ này có
	// đáy.
	//
	// Trước đây điều kiện là organizer.TaskPending(), mà cái đó còn trả về "đang
	// có việc" khi tộc mới chỉ đang TUYỂN người — một trạng thái quan sát mở vô
	// hạn theo đúng chủ ý của stepKinPostCreate. Kết quả là Du Long đỗ vĩnh viễn.
	// Mời người vào tộc chỉ là một gói mỗi nhịp, không cần độc quyền hành động.
	if controller.bot.organizer != nil && controller.bot.organizer.RitualActive() {
		return youlongEvaluation(TaskStatusParked, "youlong_social_profile_pending",
			"organization_ritual_active", now.Add(taskPollInterval), day, nil)
	}
	if settled, taskID := requiredCharacterProfileWorkSettled(controller.bot); !settled {
		return youlongEvaluation(TaskStatusParked, "youlong_profile_task_pending",
			string(taskID), now.Add(taskPollInterval), day, nil)
	}
	// Du Long là mục CUỐI của một ngày làm việc cá nhân: chế đồ, mặc đồ, cường
	// hoá, rồi phi phong. Vào sớm hơn thứ tự thì nhân vật mang đồ trắng đi đánh
	// NPC 3689 và kẹt trong phòng — log phase10 đếm được 118 lượt vào SOLO_COMBAT
	// và 0 lượt ra.
	//
	if taskID, detail, pending := personalItemWorkGap(controller.bot, snapshot); pending {
		return youlongEvaluation(TaskStatusParked, "youlong_personal_progression_pending",
			string(taskID)+":"+detail, now.Add(taskPollInterval), day, nil)
	}
	if reason := mandatorySkillProfileBlockReason(snapshot, controller.bot); reason != "" {
		if activityReadinessDataPending(reason) {
			return youlongEvaluation(TaskStatusWaitingData, "youlong_skill_snapshot_unknown",
				reason, time.Time{}, day, nil)
		}
		return youlongEvaluation(TaskStatusParked, "youlong_mandatory_skills_pending",
			reason, now.Add(taskPollInterval), day, nil)
	}
	if !snapshot.Inventory.Meta.Known || !snapshot.Character.IdentityKnown ||
		!snapshot.Character.LevelKnown || !snapshot.Character.SafeZoneKnown {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_admission_snapshot_unknown", "",
			time.Time{}, day, nil)
	}
	if snapshot.Character.Level < 50 || snapshot.Character.Faction == 0 {
		return youlongEvaluation(TaskStatusNotApplicable, "youlong_native_entry_guard_not_met", "",
			time.Time{}, day, nil)
	}
	if !snapshot.Character.SafeZone {
		return youlongEvaluation(TaskStatusParked, "youlong_safe_zone_required",
			"return_to_safe_zone", now.Add(taskPollInterval), day, nil)
	}
	// GameServer của map này không có phòng Du Long thì đứng đây thử bao nhiêu
	// lần cũng chỉ nhận lại native_join_rejected. Đổi thành rồi thử lại — đúng
	// cách chơi mà server chỉ dẫn. Xem youlong_relocate.go.
	if evaluation, relocating := controller.reconcileRelocate(snapshot, day, now); relocating {
		return evaluation
	}
	if controller.bot.mover != nil && controller.bot.mover.Busy() {
		return youlongEvaluation(TaskStatusParked, "youlong_wait_movement_settle", "movement_in_progress",
			now.Add(taskPollInterval), day, nil)
	}
	if controller.contextGate.State().Held() || controller.arbiter.Busy() {
		return youlongEvaluation(TaskStatusParked, "youlong_runtime_context_busy", "context_or_item_owner_active",
			now.Add(taskPollInterval), day, nil)
	}
	controller.day = day
	controller.debits = 0
	controller.rewards = 0
	controller.targetRounds = 0
	controller.targetKnown = false
	controller.round = 0
	controller.entryOrdinal = 0
	controller.setPhase(youlongAdmissionInspectSend, "daily_ledger_inspect_due")
	return youlongEvaluation(TaskStatusReady, "youlong_outside_inspect_ready", "",
		time.Time{}, controller.day, []LeaseKind{LeaseAction})
}

// youlongSocialProfileBlockReason là cổng xã hội RIÊNG của Mật Thất Du Long.
//
// Khác với requiredSocialProfileBlockReason (dùng cho Tống Kim, công thành và
// training): nó KHÔNG đòi nhân vật đã có tộc và đã có bang.
//
// Vì sao: chốt vào cửa của server cho Mật Thất Du Long không hề nhắc tới tộc hay
// bang — bot_youlong.lua không có một tham chiếu Kin/Tong nào. Đòi thêm là điều
// kiện bot tự đặt ra, và nó dây chuyền cả đường ống lập bang vào một hoạt động
// không liên quan. Đo 17/08/2026: 118/144 nhân vật đỗ vĩnh viễn, phần lớn mang
// lý do training_tong_membership_incomplete, trong khi 0/90 bang được lập —
// nghĩa là điều kiện đó không bao giờ có thể thoả.
//
// Vẫn giữ hai cổng DỮ LIỆU: chưa biết tư cách thành viên thì chưa quyết định
// được, và đó là "chờ dữ liệu" chứ không phải "không đủ điều kiện".
func youlongSocialProfileBlockReason(snapshot ServerSnapshot, bot *Bot) string {
	if bot == nil || bot.organizer == nil {
		return "organization_controller_unavailable"
	}
	if !bot.organizer.Active() {
		return "organization_profile_unregistered"
	}
	if !snapshot.Organization.Kin.Meta.Known || !snapshot.Organization.Tong.Meta.Known {
		return "organization_membership_not_authoritative"
	}
	return ""
}

func (controller *YoulongController) reconcileAdmissionInspect(snapshot ServerSnapshot,
	now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		if receipt.Status != "OUTSIDE" || youlongMap(snapshot.Character.MapID) {
			controller.markUnknown(now, "outside_inspect_world_conflict")
			return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_outside_inspect_conflict",
				"authoritative_reconnect_required", controller.reconnectDeadline(), controller.day, nil)
		}
		if outcome, terminal := youlongTerminalOutcomeFromDetail(receipt.Detail); terminal {
			controller.entryOrdinal = uint64(receipt.EntryCount)
			controller.round = controller.debits
			controller.terminalOutcome = outcome
			controller.event("YOULONG_TERMINAL_JOURNAL_RESTORED", "day", controller.day,
				"outcome", outcome, "debits", controller.debits, "rewards", controller.rewards)
			controller.setPhase(youlongFinishSend, "terminal_journal_cleanup_required")
			controller.resumeWrite = true
			return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", outcome,
				time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
		}
		if receipt.EntryCount < 0 || receipt.EntryCount >= youlongMaximumEntries {
			period := controller.day
			controller.blockDay(period, "entry_ledger_capacity_reached")
			controller.resetActive(false)
			return youlongEvaluation(TaskStatusFailedSafe, "youlong_entry_ledger_exhausted", "",
				time.Time{}, period, nil)
		}
		controller.entryOrdinal = uint64(receipt.EntryCount + 1)
		controller.setPhase(youlongAdmission, "outside_ledger_confirmed")
		return controller.reconcileAdmission(snapshot, now)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.markUnknown(now, "outside_inspect_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_outside_inspect_pending", "",
		controller.reconnectDeadline(), controller.day, nil)
}

func (controller *YoulongController) reconcileAdmission(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.day == "" {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_day_missing", "", time.Time{}, "", nil)
	}
	if controller.entryOrdinal == 0 || controller.entryOrdinal > uint64(youlongMaximumEntries) {
		period := controller.day
		controller.blockDay(period, "entry_ordinal_invalid")
		controller.resetActive(false)
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_entry_ordinal_invalid", "",
			time.Time{}, period, nil)
	}
	maximumRounds := controller.maximumRounds()
	if controller.debits < 0 || controller.debits > maximumRounds ||
		controller.rewards < 0 || controller.rewards > controller.debits {
		period := controller.day
		controller.blockDay(period, "ledger_range_invalid")
		controller.resetActive(false)
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_ledger_invalid", "counter_range",
			time.Time{}, period, nil)
	}
	if controller.debits > controller.rewards {
		period := controller.day
		controller.blockDay(period, "unresolved_prior_round")
		controller.resetActive(false)
		return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_day_partial_failed",
			"unresolved_prior_round", time.Time{}, period, nil)
	}
	if controller.debits == maximumRounds {
		controller.doneFor = controller.day
		reason := "youlong_day_complete"
		if controller.rewards != maximumRounds {
			reason = "youlong_day_partial_failed"
		}
		controller.resetActive(false)
		return youlongEvaluation(TaskStatusDoneForPeriod, reason, "", time.Time{}, controller.doneFor, nil)
	}
	remaining := maximumRounds - controller.debits
	allowed, known, next, reason := controller.admissionGap(now, remaining)
	if !known {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_event_schedule_unknown", reason,
			time.Time{}, controller.day, nil)
	}
	if !allowed {
		return youlongEvaluation(TaskStatusCooldown, "youlong_event_gap_too_small", reason,
			next, controller.day, nil)
	}
	if !snapshot.Inventory.CapacityKnown {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_bag_capacity_unknown", "",
			time.Time{}, controller.day, nil)
	}
	if snapshot.Inventory.EmptySlots < 1 {
		return youlongEvaluation(TaskStatusParked, "youlong_bag_guard", "free_cells_below_remaining_starts",
			now.Add(taskPollInterval), controller.day, nil)
	}
	tickets := youlongCount(snapshot.Inventory.Items, youlongTicketTemplate)
	if tickets < int64(remaining) {
		if controller.ticketIntent == "" {
			controller.ticketIntent = controller.intent("tickets", 0, "")
		}
		controller.setPhase(youlongTicketSend, "ticket_deficit")
		return youlongEvaluation(TaskStatusReady, "youlong_ticket_deficit", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseItem})
	}
	if controller.entryIntent == "" {
		controller.entryIntent = controller.intent("entry", 0, "")
	}
	controller.setPhase(youlongEntrySend, "admission_passed")
	return youlongEvaluation(TaskStatusReady, "youlong_entry_ready", "", time.Time{},
		controller.day, []LeaseKind{LeaseAction, LeaseDialog})
}

func (controller *YoulongController) reconcileTicketReceipt(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.receipt
		controller.applyLedger(receipt)
		if receipt.Status == "OK" || receipt.Status == "ALREADY_DONE" {
			remaining := controller.maximumRounds() - controller.debits
			if receipt.EntryCount != int32(controller.entryOrdinal-1) {
				controller.markUnknown(now, "ticket_entry_ledger_changed")
				return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_entry_ledger_changed",
					"authoritative_reconnect_required", controller.reconnectDeadline(), controller.day,
					[]LeaseKind{LeaseItem})
			}
			if receipt.TicketAfter < remaining {
				controller.markUnknown(now, "ticket_receipt_count_invalid")
				return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_ticket_receipt_invalid",
					"authoritative_ticket_count_below_remaining", controller.reconnectDeadline(), controller.day,
					[]LeaseKind{LeaseItem})
			}
			if youlongCount(snapshot.Inventory.Items, youlongTicketTemplate) < int64(remaining) {
				if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
					controller.markUnknown(now, "ticket_receipt_inventory_not_settled")
				}
				return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_ticket_inventory_settle",
					"inventory_revision_pending", controller.reconnectDeadline(), controller.day,
					[]LeaseKind{LeaseItem})
			}
			controller.takeReceipt()
			controller.releaseItemOwner()
			controller.setPhase(youlongAdmission, "ticket_receipt_confirmed")
			return controller.reconcileAdmission(snapshot, now)
		}
		if receipt.Status == "UNKNOWN_INTENT" {
			controller.markUnknown(now, "ticket_intent_unknown")
			return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_ticket_reconcile_pending",
				"authoritative_reconnect_required", controller.reconnectDeadline(), controller.day,
				[]LeaseKind{LeaseItem})
		}
		controller.takeReceipt()
		controller.releaseItemOwner()
		period := controller.day
		controller.blockDay(period, "ticket_"+strings.ToLower(receipt.Status)+":"+receipt.Detail)
		controller.resetActive(false)
		return youlongEvaluation(TaskStatusFailedSafe, "youlong_ticket_rejected", receipt.Detail,
			time.Time{}, period, nil)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.markUnknown(now, "ticket_receipt_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_ticket_receipt_pending", "",
		controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseItem})
}

func (controller *YoulongController) reconcileEntry(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	inside := youlongMap(snapshot.Character.MapID)
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		switch receipt.Status {
		case "OK", "ALREADY_DONE":
			if receipt.EntryCount != int32(controller.entryOrdinal) {
				controller.latchExit("WAITING_DATA_OUTSIDE", "entry_ordinal_receipt_invalid")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
					"entry_ordinal_invalid", time.Time{}, controller.day, nil)
			}
			anchor := YoulongAnchor{MapID: receipt.MapID, RoomID: receipt.RoomID,
				X: receipt.AnchorX, Y: receipt.AnchorY, MapPositionHash: receipt.MapPositionHash}
			if !anchor.Valid() {
				controller.latchExit("WAITING_DATA_OUTSIDE", "entry_anchor_invalid")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "entry_anchor_invalid",
					time.Time{}, controller.day, nil)
			}
			controller.anchor = anchor
			if !inside || snapshot.Character.MapID != anchor.MapID {
				return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_map_transition_pending", "",
					controller.actionDeadline, controller.day, nil)
			}
			if controller.bot != nil && controller.bot.world != nil {
				controller.entryMapGen = controller.bot.world.MapGeneration()
			}
			noteYoulongMapAdmitted(controller.departureMapID, now)
			controller.setPhase(youlongResolveInside, "entry_map_and_room_confirmed")
			return controller.reconcileInside(snapshot, now)
		case "REJECTED":
			if inside {
				controller.latchExit("WAITING_DATA_OUTSIDE", "entry_rejected_but_inside")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", receipt.Detail,
					time.Time{}, controller.day, nil)
			}
			// "native_join_rejected" KHÔNG phải lỗi của ngày hôm nay: nó chỉ có
			// nghĩa GameServer đang phục vụ map này không hề có phòng Du Long.
			// Dọn dẹp rồi ĐỔI THÀNH, đừng chốt ngày — chính thoại của server
			// cũng bảo "vui lòng quay thành khác và thử lại".
			// Xem youlong_relocate.go.
			if strings.Contains(receipt.Detail, "native_join_rejected") {
				noteYoulongMapDenied(controller.departureMapID, now)
				controller.event("YOULONG_ENTRY_SERVER_UNAVAILABLE",
					"map_id", controller.departureMapID, "detail", receipt.Detail,
					"relocations", controller.relocations)
				controller.ensureTerminalOutcome("PARKED_RESUME")
			} else {
				controller.ensureTerminalOutcome(controller.outcomeFromLedger())
			}
			controller.setPhase(youlongFinishSend, "entry_rejected_cleanup_required")
			return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", receipt.Detail,
				time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
		default:
			controller.markUnknown(now, "entry_intent_unknown")
		}
	}
	if inside && controller.anchor.Valid() && snapshot.Character.MapID == controller.anchor.MapID {
		controller.clearUnknown("entry_receipt_timeout_outside")
		controller.setPhase(youlongResolveInside, "entry_world_confirmed")
		return controller.reconcileInside(snapshot, now)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		if inside {
			controller.setPhase(youlongRecoverInspectSend, "entry_receipt_timeout_inside")
			return youlongEvaluation(TaskStatusReady, "youlong_recovery_inspect_ready", "",
				time.Time{}, controller.day, []LeaseKind{LeaseAction})
		}
		controller.markUnknown(now, "entry_receipt_timeout_outside")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_entry_receipt_pending", "",
		controller.reconnectDeadline(), controller.day, nil)
}

func (controller *YoulongController) reconcileInspect(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		if outcome, terminal := youlongTerminalOutcomeFromDetail(receipt.Detail); terminal &&
			(receipt.Status == "INSIDE" && youlongMap(snapshot.Character.MapID) ||
				receipt.Status == "OUTSIDE" && !youlongMap(snapshot.Character.MapID)) {
			controller.terminalOutcome = outcome
			controller.boardCleared = false
			controller.setPhase(youlongFinishSend, "terminal_journal_cleanup_required")
			controller.resumeWrite = true
			return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", outcome,
				time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
		}
		if receipt.Status == "INSIDE" {
			if controller.entryOrdinal == 0 {
				if receipt.EntryCount > 0 {
					controller.entryOrdinal = uint64(receipt.EntryCount)
				} else {
					controller.latchExit("WAITING_DATA_OUTSIDE", "inspect_entry_ledger_missing")
					return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
						"entry_ledger_missing", time.Time{}, controller.day, nil)
				}
			} else if controller.entryOrdinal <= uint64(youlongMaximumEntries) &&
				receipt.EntryCount != int32(controller.entryOrdinal) {
				controller.latchExit("WAITING_DATA_OUTSIDE", "inspect_entry_ledger_mismatch")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
					"entry_ledger_mismatch", time.Time{}, controller.day, nil)
			}
			anchor := YoulongAnchor{MapID: receipt.MapID, RoomID: receipt.RoomID,
				X: receipt.AnchorX, Y: receipt.AnchorY, MapPositionHash: receipt.MapPositionHash}
			if !anchor.Valid() || !youlongMap(snapshot.Character.MapID) || snapshot.Character.MapID != anchor.MapID {
				controller.latchExit("WAITING_DATA_OUTSIDE", "inspect_anchor_or_world_mismatch")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "inspect_mismatch",
					time.Time{}, controller.day, nil)
			}
			controller.anchor = anchor
			if controller.bot != nil && controller.bot.world != nil {
				controller.entryMapGen = controller.bot.world.MapGeneration()
			}
			controller.unknownSince = time.Time{}
			controller.setPhase(youlongResolveInside, "inside_state_inspected")
			return controller.reconcileInside(snapshot, now)
		}
		if receipt.Status == "OUTSIDE" && !youlongMap(snapshot.Character.MapID) {
			controller.ensureTerminalOutcome(controller.outcomeFromLedger())
			if !controller.boardCleared {
				controller.setPhase(youlongFinishSend, "outside_cleanup_required")
				controller.resumeWrite = true
				return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", "",
					time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
			}
			controller.setPhase(youlongRelease, "inspect_outside")
			return youlongEvaluation(TaskStatusReady, "youlong_release_due", "", time.Time{}, controller.day, nil)
		}
		controller.markUnknown(now, "inspect_world_conflict")
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.markUnknown(now, "inspect_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_inspect_pending", "",
		controller.reconnectDeadline(), controller.day, nil)
}

func (controller *YoulongController) reconcileInside(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if !youlongMap(snapshot.Character.MapID) {
		controller.ensureTerminalOutcome("WAITING_DATA_OUTSIDE")
		controller.setPhase(youlongFinishSend, "inside_state_lost")
		return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	if !controller.anchor.Valid() || snapshot.Character.MapID != controller.anchor.MapID {
		controller.latchExit("WAITING_DATA_OUTSIDE", "room_anchor_invalid")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "room_anchor_invalid",
			time.Time{}, controller.day, nil)
	}
	maximumRounds := controller.maximumRounds()
	if controller.debits < controller.rewards || controller.debits > maximumRounds ||
		controller.rewards > maximumRounds {
		controller.latchExit("WAITING_DATA_OUTSIDE", "ledger_counter_invalid")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "ledger_counter_invalid",
			time.Time{}, controller.day, nil)
	}
	if controller.resultStep == 1 && controller.debits == controller.rewards+1 {
		controller.prepareShow()
		return youlongEvaluation(TaskStatusReady, "youlong_award_reveal_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	if controller.debits == controller.rewards {
		if controller.debits >= maximumRounds {
			controller.ensureTerminalOutcome("DONE_DAY")
			controller.setPhase(youlongFinishSend, "daily_rewards_confirmed")
			return youlongEvaluation(TaskStatusReady, "youlong_finish_ready", "",
				time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
		}
		// Finish the current reward atomically, then drain between rounds so the
		// role can hand off to the next scheduled activity and resume later.
		if controller.shouldDrain(now, maximumRounds-controller.debits) {
			controller.event("YOULONG_DRAIN_REQUESTED", "day", controller.day,
				"completed_rounds", controller.rewards,
				"remaining_rounds", maximumRounds-controller.debits)
			controller.latchExit("PARKED_RESUME", "event_drain_after_reward")
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
				"event_drain_after_reward", time.Time{}, controller.day, nil)
		}
		if !snapshot.Inventory.CapacityKnown {
			controller.markUnknown(now, "bag_capacity_unknown_inside")
			return youlongEvaluation(TaskStatusWaitingData, "youlong_bag_capacity_unknown_inside", "",
				controller.reconnectDeadline(), controller.day, nil)
		}
		controller.clearUnknown("bag_capacity_unknown_inside")
		if snapshot.Inventory.EmptySlots < 1 {
			controller.latchExit("PARKED_BAG", "bag_guard_before_start")
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "bag_guard",
				time.Time{}, controller.day, nil)
		}
		controller.round = controller.debits + 1
		controller.startIntent = controller.intent("start", controller.round, "")
		controller.setPhase(youlongStartSend, "next_round_ready")
		return youlongEvaluation(TaskStatusReady, "youlong_fight_start_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseItem})
	}
	controller.round = controller.debits
	if target, state := controller.roomFightTarget(); state == youlongTargetValid {
		controller.targetNpcID = target.ID
		if controller.fightDeadline.IsZero() {
			controller.fightDeadline = now.Add(youlongFightTimeout)
		}
		controller.setPhase(youlongCombat, "owned_fight_npc_recovered")
		return controller.reconcileCombat(snapshot, now)
	} else if state == youlongTargetDrift {
		controller.latchExit("WAITING_DATA_OUTSIDE", "fight_target_anchor_drift")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "target_drift",
			time.Time{}, controller.day, nil)
	}
	controller.prepareShow()
	return youlongEvaluation(TaskStatusReady, "youlong_recover_board_probe", "",
		time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
}

func (controller *YoulongController) reconcileStartReceipt(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		controller.releaseItemOwner()
		if receipt.Status == "OK" || receipt.Status == "ALREADY_DONE" {
			if receipt.Round != controller.round || receipt.TicketBefore <= 0 ||
				receipt.TicketAfter != receipt.TicketBefore-1 || receipt.DebitedFightStarts != controller.round {
				controller.latchExit("WAITING_DATA_OUTSIDE", "fight_debit_receipt_invalid")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "debit_receipt_invalid",
					time.Time{}, controller.day, nil)
			}
			controller.actionDeadline = now.Add(youlongSpawnTimeout)
			controller.fightDeadline = now.Add(youlongFightTimeout)
			controller.setPhase(youlongWaitFightNPC, "ticket_debit_confirmed")
			return controller.reconcileFightNPC(snapshot, now)
		}
		if receipt.Status == "UNKNOWN_INTENT" {
			controller.markUnknown(now, "fight_start_intent_unknown")
			controller.setPhase(youlongRecoverInspectSend, "fight_start_reconcile")
			return youlongEvaluation(TaskStatusReady, "youlong_recovery_inspect_ready", "",
				time.Time{}, controller.day, []LeaseKind{LeaseAction})
		}
		controller.latchExit(controller.outcomeFromLedger(), "fight_start_rejected:"+receipt.Detail)
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", receipt.Detail,
			time.Time{}, controller.day, nil)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		if controller.anchor.Valid() && youlongMap(snapshot.Character.MapID) &&
			snapshot.Character.MapID == controller.anchor.MapID {
			controller.markUnknown(now, "fight_start_receipt_timeout_replay")
			controller.setPhase(youlongStartSend, "fight_start_receipt_timeout_replay")
			return youlongEvaluation(TaskStatusReady, "youlong_fight_start_replay_ready", "",
				time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseItem})
		}
		controller.markUnknown(now, "fight_start_receipt_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_fight_debit_pending", "",
		controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseItem})
}

func (controller *YoulongController) reconcileFightNPC(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.resultStep == 1 {
		controller.prepareShow()
		return youlongEvaluation(TaskStatusReady, "youlong_award_reveal_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	target, state := controller.roomFightTarget()
	switch state {
	case youlongTargetValid:
		controller.targetNpcID = target.ID
		controller.setPhase(youlongCombat, "owned_fight_npc_bound")
		return controller.reconcileCombat(snapshot, now)
	case youlongTargetDrift:
		controller.latchExit("WAITING_DATA_OUTSIDE", "fight_target_anchor_drift")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "target_drift",
			time.Time{}, controller.day, nil)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.latchExit("PARTIAL_FAILED", "fight_spawn_timeout_after_debit")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "spawn_timeout",
			time.Time{}, controller.day, nil)
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_fight_npc_pending", "",
		now.Add(50*time.Millisecond), controller.day, nil)
}

func (controller *YoulongController) reconcileCombat(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.resultStep == 1 {
		controller.setPhase(youlongShowSend, "kill_result_confirmed")
		controller.prepareShow()
		return youlongEvaluation(TaskStatusReady, "youlong_award_reveal_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	if !controller.fightDeadline.IsZero() && !now.Before(controller.fightDeadline) {
		controller.latchExit("PARTIAL_FAILED", "fight_hard_deadline")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "fight_deadline",
			time.Time{}, controller.day, nil)
	}
	target, state := controller.boundFightTarget()
	if state == youlongTargetDrift {
		controller.latchExit("WAITING_DATA_OUTSIDE", "bound_target_drift")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "target_drift",
			time.Time{}, controller.day, nil)
	}
	if state == youlongTargetMissing || target.Dead || target.HasVitals && target.CurrentLife == 0 {
		controller.setPhase(youlongWaitKillResult, "target_gone_wait_callback")
		controller.actionDeadline = now.Add(youlongRevealTimeout)
		return controller.reconcileKillResult(now)
	}
	plan, status, reason := controller.combatPlan(snapshot, target, now, true)
	if status == TaskStatusFailedSafe || status == TaskStatusParked {
		controller.latchExit("PARTIAL_FAILED", "combat_guard:"+reason)
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", reason,
			time.Time{}, controller.day, nil)
	}
	if status == TaskStatusWaitingData {
		controller.markUnknown(now, "combat_state_unknown")
		return youlongEvaluation(TaskStatusWaitingData, "youlong_combat_guard", reason,
			controller.reconnectDeadline(), controller.day, nil)
	}
	controller.clearUnknown("combat_state_unknown")
	if status != TaskStatusReady {
		return youlongEvaluation(status, "youlong_combat_guard", reason,
			now.Add(taskPollInterval), controller.day, nil)
	}
	distance := phase6DistanceSquared(snapshot.Character.Position, target.Position)
	if distance > phase6DistanceSquaredLimit(plan.RangeMPS) {
		return youlongEvaluation(TaskStatusReady, "youlong_combat_approach_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseMovement})
	}
	if snapshot.Character.MountedKnown && snapshot.Character.Mounted &&
		!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route) {
		return youlongEvaluation(TaskStatusReady, "youlong_combat_dismount_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseMovement})
	}
	// A terminal left by the ordinary combat task must not block the instance.
	// Du Long owns combat now; consume the already-finished receipt before asking
	// whether a new cast can start.
	if controller.bot.phase6CastFSM != nil {
		if attempt, pending := controller.bot.phase6CastFSM.Pending(); pending &&
			attempt.Signature.Generation != snapshot.Character.CombatGeneration {
			controller.bot.phase6CastFSM.Abort(now, "youlong_generation_preempt")
		}
	}
	if controller.bot.phase6CastFSM != nil && controller.bot.phase6CastFSM.TerminalPending() {
		if terminal, ok := controller.bot.phase6CastFSM.TakeTerminal(); ok {
			controller.event("YOULONG_STALE_COMBAT_RECEIPT_CLEARED", "kind", string(terminal.Kind),
				"reason", terminal.Reason, "attempt_id", terminal.Attempt.ID)
		}
	}
	if !controller.bot.SkillPlannerCastSettled() {
		return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_combat_receipt_pending", "",
			now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseAction})
	}
	return youlongEvaluation(TaskStatusReady, "youlong_combat_cast_ready", "",
		time.Time{}, controller.day, []LeaseKind{LeaseAction})
}

func (controller *YoulongController) reconcileKillResult(now time.Time) TaskEvaluation {
	if controller.resultStep == 1 {
		controller.prepareShow()
		return youlongEvaluation(TaskStatusReady, "youlong_award_reveal_ready", "",
			time.Time{}, controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.latchExit("PARTIAL_FAILED", "kill_without_result_callback")
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "kill_callback_timeout",
			time.Time{}, controller.day, nil)
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_kill_result_pending", "",
		controller.actionDeadline, controller.day, nil)
}

func (controller *YoulongController) reconcileAward(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		if receipt.Status != "OK" && receipt.Status != "ALREADY_DONE" {
			// The native board can lag the kill callback. A rejected SHOW is not
			// evidence that the paid round is lost, so keep reconciling in-room
			// instead of converting one transient mismatch into a daily finish.
			controller.event("YOULONG_AWARD_REVEAL_RECONCILE", "round", controller.round,
				"detail", receipt.Detail, "attempt", controller.revealAttempts)
			controller.prepareShow()
			return youlongEvaluation(TaskStatusCooldown, "youlong_award_reveal_retry", receipt.Detail,
				now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseAction, LeaseDialog})
		}
		if receipt.Round != controller.round || receipt.Detail != "board_times_1" {
			controller.latchExit("WAITING_DATA_OUTSIDE", "reward_board_generation_invalid")
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "board_generation_invalid",
				time.Time{}, controller.day, nil)
		}
		controller.showReceiptConfirmed = true
	}
	if controller.awardSet && controller.showReceiptConfirmed {
		if !snapshot.Inventory.CapacityKnown {
			controller.markUnknown(now, "claim_bag_capacity_unknown")
			return youlongEvaluation(TaskStatusWaitingData, "youlong_claim_bag_unknown", "",
				controller.reconnectDeadline(), controller.day, nil)
		}
		controller.clearUnknown("claim_bag_capacity_unknown")
		if snapshot.Inventory.EmptySlots < 1 {
			controller.latchExit("PARTIAL_FAILED", "bag_full_before_claim")
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "bag_full",
				time.Time{}, controller.day, nil)
		}
		controller.claimMode = youlongClaimMode(controller.award.Item)
		if !controller.claimMode.Valid() || controller.award.ChangeCoin <= 0 {
			controller.latchExit("WAITING_DATA_OUTSIDE", "reward_policy_invalid")
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "reward_policy_invalid",
				time.Time{}, controller.day, nil)
		}
		target := youlongMoneyTemplate
		if controller.claimMode == gsscript.YoulongClaimKeep {
			target = youlongTemplate(controller.award.Item)
		}
		controller.claimBase = youlongCount(snapshot.Inventory.Items, target)
		controller.claimIntent = controller.intent("claim", controller.round,
			fmt.Sprintf("%d-%d-%d-%d-%d", controller.award.Item.Genre,
				controller.award.Item.Detail, controller.award.Item.Particular,
				controller.award.Item.Level, controller.claimMode))
		controller.showReceiptConfirmed = false
		controller.setPhase(youlongClaimSend, "reward_classified")
		return youlongEvaluation(TaskStatusReady, "youlong_claim_ready", "", time.Time{},
			controller.day, []LeaseKind{LeaseAction, LeaseItem, LeaseDialog})
	}
	if controller.awardSet && (controller.actionDeadline.IsZero() || now.Before(controller.actionDeadline)) {
		return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_show_receipt_pending", "",
			controller.actionDeadline, controller.day, []LeaseKind{LeaseDialog})
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.event("YOULONG_AWARD_CALLBACK_RECONCILE", "round", controller.round,
			"attempt", controller.revealAttempts)
		controller.prepareShow()
		return youlongEvaluation(TaskStatusCooldown, "youlong_award_reveal_retry", "award_timeout",
			now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseAction, LeaseDialog})
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_award_board_pending", "",
		controller.actionDeadline, controller.day, nil)
}

func (controller *YoulongController) reconcileClaimReceipt(snapshot ServerSnapshot, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.receipt
		controller.applyLedger(receipt)
		delta := receipt.TicketAfter - receipt.TicketBefore
		expected := int32(1)
		if controller.claimMode == gsscript.YoulongClaimConvert {
			expected = controller.award.ChangeCoin * youlongCoinMultiplier
		}
		nativeConsumedWithoutDelta := receipt.Detail == "native_claim_consumed_without_delta" &&
			delta == 0 && (receipt.Status == "OK" || receipt.Status == "ALREADY_DONE" ||
			receipt.Status == "REJECTED")
		nativeConsumedUnexpectedDelta := receipt.Detail == "native_claim_consumed_unexpected_delta" &&
			receipt.Status == "REJECTED" && delta != 0 && delta != expected
		if nativeConsumedWithoutDelta || nativeConsumedUnexpectedDelta {
			controller.takeReceipt()
			controller.releaseItemOwner()
			if receipt.Round != controller.round || receipt.DebitedFightStarts != controller.round ||
				receipt.ConfirmedRewards != controller.round-1 {
				controller.latchExit("WAITING_DATA_OUTSIDE", "native_claim_ledger_invalid")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
					"native_claim_ledger_invalid", time.Time{}, controller.day, nil)
			}
			controller.event("YOULONG_CLAIM_NATIVE_CONSUMED_WITHOUT_EXPECTED_DELTA",
				"round", controller.round, "before", receipt.TicketBefore,
				"after", receipt.TicketAfter, "expected_delta", expected,
				"detail", receipt.Detail)
			controller.latchExit("PARTIAL_FAILED", receipt.Detail)
			return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due",
				receipt.Detail, time.Time{}, controller.day, nil)
		}
		if receipt.Status == "OK" || receipt.Status == "ALREADY_DONE" {
			if receipt.Round != controller.round || receipt.DebitedFightStarts != controller.round ||
				delta != expected ||
				receipt.ConfirmedRewards != controller.round {
				controller.releaseItemOwner()
				controller.latchExit("WAITING_DATA_OUTSIDE", "claim_receipt_delta_invalid")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "claim_delta_invalid",
					time.Time{}, controller.day, nil)
			}
			// Each round uses Restart, which creates a fresh board with nTimes=1;
			// native Claim therefore reports step 2 even for the fourth reward.
			if controller.resultStep != 0 && controller.resultStep != 2 {
				controller.releaseItemOwner()
				controller.latchExit("WAITING_DATA_OUTSIDE", "claim_result_step_conflict")
				return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", "result_step_conflict",
					time.Time{}, controller.day, nil)
			}
			controller.takeReceipt()
			controller.releaseItemOwner()
			controller.commitReward(now)
			return controller.reconcileInside(snapshot, now)
		}
		if receipt.Status == "UNKNOWN_INTENT" {
			controller.markUnknown(now, "claim_intent_unknown")
			return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_claim_reconcile_pending", "",
				controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseItem, LeaseDialog})
		}
		controller.takeReceipt()
		controller.releaseItemOwner()
		controller.latchExit("PARTIAL_FAILED", "claim_rejected:"+receipt.Detail)
		return youlongEvaluation(TaskStatusReady, "youlong_safe_exit_due", receipt.Detail,
			time.Time{}, controller.day, nil)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.markUnknown(now, "claim_receipt_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_claim_receipt_pending", "",
		controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseItem, LeaseDialog})
}

func (controller *YoulongController) reconcileExit(outside bool, now time.Time) TaskEvaluation {
	if controller.receiptSet {
		receipt := controller.takeReceipt()
		controller.applyLedger(receipt)
		if receipt.Status == "OK" || receipt.Status == "ALREADY_DONE" {
			controller.boardCleared = true
		} else if receipt.Status == "UNKNOWN_INTENT" {
			controller.markUnknown(now, "finish_intent_unknown")
		} else {
			controller.markUnknown(now, "finish_rejected:"+receipt.Detail)
		}
	}
	if outside && controller.boardCleared {
		controller.setPhase(youlongRelease, "outside_and_board_cleared")
		return youlongEvaluation(TaskStatusReady, "youlong_release_due", "", time.Time{}, controller.day, nil)
	}
	if !controller.actionDeadline.IsZero() && !now.Before(controller.actionDeadline) {
		controller.markUnknown(now, "instance_exit_timeout")
	}
	return youlongEvaluation(TaskStatusWaitingReceipt, "youlong_instance_exit_pending", "",
		controller.reconnectDeadline(), controller.day, nil)
}

func (controller *YoulongController) Step(context TaskStepContext) TaskStepResult {
	if controller == nil {
		return youlongStep(TaskStatusFailedSafe, "youlong_controller_unavailable", "",
			time.Time{}, "", nil)
	}
	if controller.phase != youlongRelease &&
		(!controller.config.Enabled || !controller.config.HooksReady || !controller.config.Combat) {
		return youlongStep(TaskStatusFailedSafe, "youlong_mutation_gate_closed", "",
			time.Time{}, controller.day, nil)
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		if context.Now.IsZero() {
			return youlongStep(TaskStatusWaitingData, "youlong_snapshot_unavailable", "",
				time.Time{}, controller.day, nil)
		}
		controller.markUnknown(context.Now, "active_step_snapshot_unavailable")
		return youlongStep(TaskStatusWaitingData, "youlong_snapshot_unavailable", "",
			controller.reconnectDeadline(), controller.day, nil)
	}
	controller.clearUnknown("active_step_snapshot_unavailable")
	switch controller.phase {
	case youlongIdle:
		return controller.stepRelocate(context)
	case youlongAdmissionInspectSend:
		return controller.stepInspect(context)
	case youlongTicketSend:
		return controller.stepTicket(context)
	case youlongEntrySend:
		return controller.stepEntry(context)
	case youlongRecoverInspectSend:
		return controller.stepInspect(context)
	case youlongStartSend:
		return controller.stepStart(context)
	case youlongCombat:
		return controller.stepCombat(context, snapshot)
	case youlongShowSend:
		return controller.stepShow(context)
	case youlongClaimSend:
		return controller.stepClaim(context)
	case youlongSafeExit:
		controller.setPhase(youlongFinishSend, "safe_exit_step")
		return controller.stepFinish(context)
	case youlongFinishSend:
		return controller.stepFinish(context)
	case youlongRelease:
		return controller.stepRelease(snapshot, context.Now)
	default:
		return youlongStep(TaskStatusWaitingExternal, "youlong_no_bounded_step", controller.phase.String(),
			controller.reconnectDeadline(), controller.day, nil)
	}
}

func (controller *YoulongController) stepTicket(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseItem) {
		return youlongStep(TaskStatusFailedSafe, "youlong_ticket_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	if !controller.acquireItemOwner(context.Now) {
		return youlongStep(TaskStatusParked, "youlong_item_arbiter_busy", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	packet, err := gsscript.BuildYoulongTickets(controller.day, controller.ticketIntent)
	if err != nil {
		period := controller.day
		controller.releaseItemOwner()
		controller.blockDay(period, "ticket_payload_invalid")
		controller.resetActive(false)
		return youlongStep(TaskStatusFailedSafe, "youlong_ticket_payload_invalid", err.Error(),
			time.Time{}, period, nil)
	}
	return controller.sendMutation(packet, context.Now, youlongTicketWait, youlongEntryTimeout,
		"youlong_ticket_sent", []LeaseKind{LeaseItem})
}

func (controller *YoulongController) stepEntry(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseDialog) {
		return youlongStep(TaskStatusFailedSafe, "youlong_entry_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	if context.State.Generation == 0 || controller.bot == nil || controller.bot.world == nil {
		return youlongStep(TaskStatusWaitingData, "youlong_entry_generation_unknown", "",
			time.Time{}, controller.day, nil)
	}
	if controller.entryOrdinal == 0 || controller.entryOrdinal > uint64(youlongMaximumEntries) {
		period := controller.day
		controller.blockDay(period, "entry_ordinal_invalid_before_send")
		controller.resetActive(false)
		return youlongStep(TaskStatusFailedSafe, "youlong_entry_ordinal_invalid", "",
			time.Time{}, period, nil)
	}
	if !controller.ensureContext(context.State.Generation, context.Now, "entry") {
		return youlongStep(TaskStatusParked, "youlong_context_busy", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	packet, err := gsscript.BuildYoulongEnter(controller.day, controller.entryIntent,
		uint32(controller.entryOrdinal))
	if err != nil {
		controller.latchExit("WAITING_DATA_OUTSIDE", "entry_payload_invalid")
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", err.Error(),
			time.Time{}, controller.day, nil)
	}
	controller.departureMapID = controller.bot.world.MapTemplateID()
	return controller.sendMutation(packet, context.Now, youlongEntryWait, youlongEntryTimeout,
		"youlong_entry_sent", nil)
}

func (controller *YoulongController) stepInspect(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) {
		block := ""
		if controller.context.Valid() {
			block = "active_context_without_action_lease"
		}
		// Xem chú thích ở stepFinish.
		return youlongStep(TaskStatusFailedSafe, "youlong_inspect_lease_missing", block,
			time.Time{}, controller.day, nil)
	}
	packet, err := gsscript.BuildYoulongInspect(controller.day)
	if err != nil {
		controller.markUnknown(context.Now, "inspect_payload_invalid")
		return youlongStep(TaskStatusFailedSafe, "youlong_inspect_payload_invalid", err.Error(),
			time.Time{}, controller.day, nil)
	}
	next := youlongRecoverInspectWait
	if controller.phase == youlongAdmissionInspectSend {
		next = youlongAdmissionInspectWait
	}
	return controller.sendReadOnly(packet, context.Now, next,
		youlongEntryTimeout, "youlong_inspect_sent")
}

func (controller *YoulongController) stepStart(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseItem) {
		// Thiếu lease là chuyện của bộ lập lịch, không phải trạng thái không rõ.
		// Xem chú thích ở stepFinish.
		return youlongStep(TaskStatusFailedSafe, "youlong_start_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	if !controller.ensureContext(context.State.Generation, context.Now, "start") {
		controller.markUnknown(context.Now, "start_context_busy")
		return youlongStep(TaskStatusParked, "youlong_start_context_busy", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	controller.clearUnknown("start_context_busy")
	if !controller.acquireItemOwner(context.Now) {
		controller.markUnknown(context.Now, "start_item_owner_busy")
		return youlongStep(TaskStatusParked, "youlong_start_owner_busy", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	controller.clearUnknown("start_item_owner_busy")
	packet, err := gsscript.BuildYoulongStartFight(controller.day, controller.startIntent, controller.round)
	if err != nil {
		controller.releaseItemOwner()
		controller.latchExit("WAITING_DATA_OUTSIDE", "start_payload_invalid")
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", err.Error(),
			time.Time{}, controller.day, nil)
	}
	return controller.sendMutation(packet, context.Now, youlongStartWait, youlongEntryTimeout,
		"youlong_start_sent", []LeaseKind{LeaseItem})
}

func (controller *YoulongController) stepShow(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseDialog) {
		// Xem chú thích ở stepFinish.
		return youlongStep(TaskStatusFailedSafe, "youlong_show_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	if controller.round < 1 || controller.round > controller.maximumRounds() {
		controller.latchExit("WAITING_DATA_OUTSIDE", "show_round_invalid")
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", "show_round_invalid",
			time.Time{}, controller.day, nil)
	}
	packet, err := gsscript.BuildYoulongShowAward(controller.day, controller.showIntent, controller.round)
	if err != nil {
		controller.latchExit("WAITING_DATA_OUTSIDE", "show_payload_invalid")
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", err.Error(),
			time.Time{}, controller.day, nil)
	}
	controller.awardSet = false
	controller.showReceiptConfirmed = false
	result := controller.sendReadOnly(packet, context.Now, youlongShowWait,
		youlongRevealTimeout, "youlong_show_sent")
	if controller.phase == youlongShowWait {
		controller.revealAttempts++
	}
	return result
}

func (controller *YoulongController) stepClaim(context TaskStepContext) TaskStepResult {
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseItem) ||
		!youlongLeaseHeld(context, LeaseDialog) {
		// Xem chú thích ở stepFinish.
		return youlongStep(TaskStatusFailedSafe, "youlong_claim_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	if !controller.acquireItemOwner(context.Now) {
		controller.markUnknown(context.Now, "claim_item_owner_busy")
		return youlongStep(TaskStatusParked, "youlong_claim_item_owner_busy", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	controller.clearUnknown("claim_item_owner_busy")
	packet, err := gsscript.BuildYoulongClaim(controller.day, controller.claimIntent,
		controller.round, controller.claimMode, controller.award.Item, controller.award.ChangeCoin)
	if err != nil {
		controller.releaseItemOwner()
		controller.latchExit("WAITING_DATA_OUTSIDE", "claim_payload_invalid")
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", err.Error(),
			time.Time{}, controller.day, nil)
	}
	return controller.sendMutation(packet, context.Now, youlongClaimWait, youlongClaimTimeout,
		"youlong_claim_sent", []LeaseKind{LeaseItem, LeaseDialog})
}

func (controller *YoulongController) stepFinish(context TaskStepContext) TaskStepResult {
	// THIẾU LEASE KHÔNG PHẢI LÀ TRẠNG THÁI KHÔNG RÕ.
	//
	// markUnknown là lời khai "tôi đã gửi một thứ và không biết server nhận
	// chưa" — nó khởi động đồng hồ NeedsReconnect (youlongReconnectAfter = 90
	// giây) và hết giờ thì phase8 DỰNG LẠI TOÀN BỘ PHIÊN. Nhưng ở đây chưa một
	// byte nào rời máy: bộ lập lịch chỉ chưa cấp lease trong nhịp này, và nhịp
	// sau nó cấp. Không có gì mơ hồ để đối chiếu.
	//
	// Đo trên phase17 (19/08/2026): 7 lần YOULONG_AUTHORITATIVE_RECONCILE_REQUIRED
	// trên toàn hạm đội thì 6 lần mang đúng reason=finish_scheduler_lease_missing,
	// và cả phiên chỉ có 5 lần SOAK_SESSION_END reason=bot_session_recovery —
	// trong đó worker-stderr ghi rõ hai lần là
	// "BOT_SESSION_RECOVERY: phase8:youlong_authoritative_reconcile". Nói cách
	// khác, một lượt lập lịch lỡ nhịp đang trả giá bằng một lượt Bishop cộng một
	// lượt vào GameServer.
	//
	// Trả về FailedSafe là đủ và đúng: bộ lập lịch tự thử lại vòng sau. Bốn chỗ
	// còn lại (start, show, claim, inspect) bỏ markUnknown vì cùng một lý do.
	if !youlongLeaseHeld(context, LeaseAction) || !youlongLeaseHeld(context, LeaseDialog) {
		return youlongStep(TaskStatusFailedSafe, "youlong_finish_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	controller.ensureTerminalOutcome(controller.outcomeFromLedger())
	if controller.finishIntent == "" {
		controller.finishIntent = controller.intent("finish", controller.round, controller.terminalOutcome)
	}
	packet, err := gsscript.BuildYoulongFinishLeave(controller.day, controller.finishIntent,
		controller.terminalOutcome)
	if err != nil {
		controller.markUnknown(context.Now, "finish_payload_invalid")
		return youlongStep(TaskStatusFailedSafe, "youlong_finish_payload_invalid", err.Error(),
			time.Time{}, controller.day, nil)
	}
	return controller.sendMutation(packet, context.Now, youlongExitWait, youlongFinishTimeout,
		"youlong_finish_sent", nil)
}

func (controller *YoulongController) stepCombat(context TaskStepContext,
	snapshot ServerSnapshot) TaskStepResult {
	target, state := controller.boundFightTarget()
	if state != youlongTargetValid {
		return youlongStep(TaskStatusWaitingData, "youlong_combat_target_pending", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	plan, status, reason := controller.combatPlan(snapshot, target, context.Now, true)
	if status == TaskStatusFailedSafe || status == TaskStatusParked {
		controller.latchExit("PARTIAL_FAILED", "combat_guard:"+reason)
		return youlongStep(TaskStatusReady, "youlong_safe_exit_due", reason,
			time.Time{}, controller.day, nil)
	}
	if status == TaskStatusWaitingData {
		controller.markUnknown(context.Now, "combat_state_unknown")
		return youlongStep(TaskStatusWaitingData, "youlong_combat_guard", reason,
			controller.reconnectDeadline(), controller.day, nil)
	}
	controller.clearUnknown("combat_state_unknown")
	if status != TaskStatusReady {
		return youlongStep(status, "youlong_combat_guard", reason,
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	controller.clearUnknown("combat_movement_lease_missing")
	distance := phase6DistanceSquared(snapshot.Character.Position, target.Position)
	if distance > phase6DistanceSquaredLimit(plan.RangeMPS) {
		if !youlongLeaseHeld(context, LeaseMovement) {
			controller.markUnknown(context.Now, "combat_movement_lease_missing")
			return youlongStep(TaskStatusFailedSafe, "youlong_movement_lease_missing", "",
				time.Time{}, controller.day, nil)
		}
		controller.clearUnknown("combat_movement_lease_missing")
		if controller.bot.mover == nil {
			controller.latchExit("PARTIAL_FAILED", "combat_mover_unavailable")
			return youlongStep(TaskStatusReady, "youlong_safe_exit_due", "mover_unavailable",
				time.Time{}, controller.day, nil)
		}
		if controller.bot.mover.Busy() {
			controller.bot.mover.Tick(context.Now)
			return youlongStep(TaskStatusWaitingReceipt, "youlong_approach_pending", "",
				context.Now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseMovement})
		}
		destination, valid := controller.bot.phase6CombatApproachDestination(snapshot.Character.Position,
			target.Position, plan.RangeMPS)
		if !valid || !controller.bot.mover.GoTo(context.Now, destination, false) {
			return youlongStep(TaskStatusFailedRetryable, "youlong_approach_refused", "",
				context.Now.Add(taskPollInterval), controller.day, nil)
		}
		controller.event("YOULONG_COMBAT_APPROACH", "round", controller.round,
			"target_npc_id", target.ID, "destination_x", destination.X,
			"destination_y", destination.Y, "range_mps", plan.RangeMPS)
		return youlongStep(TaskStatusWaitingReceipt, "youlong_approach_pending", "",
			context.Now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseMovement})
	}
	if snapshot.Character.MountedKnown && snapshot.Character.Mounted &&
		!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route) {
		if controller.bot.mover == nil {
			controller.latchExit("PARTIAL_FAILED", "combat_mover_unavailable")
			return youlongStep(TaskStatusReady, "youlong_safe_exit_due", "mover_unavailable",
				time.Time{}, controller.day, nil)
		}
		if !youlongLeaseHeld(context, LeaseMovement) {
			controller.markUnknown(context.Now, "combat_movement_lease_missing")
			return youlongStep(TaskStatusFailedSafe, "youlong_dismount_unavailable", "",
				time.Time{}, controller.day, nil)
		}
		controller.clearUnknown("combat_movement_lease_missing")
		controller.bot.mover.DismountAndHold(context.Now, "youlong_cast_range")
		return youlongStep(TaskStatusWaitingReceipt, "youlong_dismount_pending", "",
			context.Now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseMovement})
	}
	if !youlongLeaseHeld(context, LeaseAction) {
		controller.markUnknown(context.Now, "combat_action_lease_missing")
		return youlongStep(TaskStatusFailedSafe, "youlong_cast_lease_missing", "",
			time.Time{}, controller.day, nil)
	}
	controller.clearUnknown("combat_action_lease_missing")
	return controller.sendCombatCast(context, snapshot, plan)
}

func (controller *YoulongController) sendCombatCast(context TaskStepContext,
	snapshot ServerSnapshot, plan Phase6CastPlan) TaskStepResult {
	b := controller.bot
	if b == nil || b.phase6CastFSM == nil || !b.SkillPlannerCastSettled() {
		return youlongStep(TaskStatusWaitingReceipt, "youlong_combat_receipt_draining", "",
			context.Now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseAction})
	}
	b.preparePhase6CastCadence(snapshot.Character.CombatGeneration, context.Now)
	if context.Now.Before(b.phase6CastNextAt) {
		return youlongStep(TaskStatusCooldown, "youlong_cast_global_floor", "",
			b.phase6CastNextAt, controller.day, nil)
	}
	if !b.phase6EngagedAllowed(context.Now) {
		return youlongStep(TaskStatusCooldown, "youlong_engaged_quota_wait", "",
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	signature := gscombat.CastSignature{
		Generation: snapshot.Character.CombatGeneration, LauncherID: snapshot.Character.NpcID,
		SkillID: plan.SkillID, TargetNpcID: plan.Target.ID, MpsX: -1, MpsY: int32(plan.Target.ID),
	}
	if retryAt, blocked := b.phase6CastFSM.RetryAt(signature, context.Now); blocked {
		b.releasePhase6Engaged()
		return youlongStep(TaskStatusCooldown, "youlong_cast_quarantined", "late_receipt_window",
			retryAt, controller.day, nil)
	}
	timeout := b.config.CombatCastTimeout
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	attempt, err := b.phase6CastFSM.Begin(signature, len(plan.Packet), context.Now,
		context.Now.Add(timeout))
	if err != nil {
		b.releasePhase6Engaged()
		return youlongStep(TaskStatusFailedRetryable, "youlong_cast_reserve_failed", err.Error(),
			context.Now.Add(taskPollInterval), controller.day, nil)
	}
	if err := controller.send.Send(plan.Packet); err != nil {
		if throttle, matched := AsCombatCostThrottle(err); matched {
			retryAt := b.phase6CostThrottleRetryAt(int32(plan.SkillID), throttle.RetryAt, context.Now)
			b.phase6RotationDeferSkill(int32(plan.SkillID), retryAt)
			b.phase6CastFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			return youlongStep(TaskStatusCooldown, "youlong_cast_cost_throttled", throttle.Scope,
				retryAt, controller.day, nil)
		}
		if SendThrottled(err) {
			b.phase6CastFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			return youlongStep(TaskStatusCooldown, "youlong_cast_send_throttled", "packet_circuit_breaker",
				b.phase6ThrottleRetryAt(context.Now), controller.day, nil)
		}
		b.phase6CastFSM.MarkSendUncertain(attempt.ID, context.Now)
		controller.markUnknown(context.Now, "combat_cast_send_uncertain")
		return youlongStep(TaskStatusWaitingReceipt, "youlong_cast_send_uncertain", err.Error(),
			controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseAction})
	}
	updated, marked := b.phase6CastFSM.MarkSent(attempt.ID, context.Now, context.Now.Add(timeout))
	if !marked {
		b.phase6CastFSM.Abort(context.Now, "youlong_sent_attempt_tracking_lost")
		controller.markUnknown(context.Now, "combat_cast_tracking_lost")
		return youlongStep(TaskStatusWaitingReceipt, "youlong_cast_tracking_lost", "",
			controller.reconnectDeadline(), controller.day, []LeaseKind{LeaseAction})
	}
	controller.event("YOULONG_COMBAT_CAST_SENT", "round", controller.round,
		"attempt_id", updated.ID, "skill_id", plan.SkillID,
		"target_npc_id", plan.Target.ID, "range_mps", plan.RangeMPS)
	return youlongStep(TaskStatusWaitingReceipt, "youlong_cast_receipt_pending", "",
		context.Now.Add(taskPollInterval), controller.day, []LeaseKind{LeaseAction})
}

func (controller *YoulongController) sendMutation(packet []byte, now time.Time,
	next youlongPhase, timeout time.Duration, reason string, retain []LeaseKind) TaskStepResult {
	if controller.limiter != nil && !controller.limiter.Allow(now) {
		if youlongPhaseNeedsArbiter(next) {
			controller.releaseItemOwner()
		}
		return youlongStep(TaskStatusCooldown, reason+"_limited", "operation_limiter",
			now.Add(taskPollInterval), controller.day, nil)
	}
	if controller.send == nil {
		if youlongPhaseNeedsArbiter(next) {
			controller.releaseItemOwner()
		}
		controller.markUnknown(now, "mutation_sender_unavailable")
		return youlongStep(TaskStatusFailedSafe, reason+"_sender_unavailable", "",
			time.Time{}, controller.day, nil)
	}
	controller.clearUnknown("mutation_sender_unavailable")
	err := controller.send.Send(packet)
	if err != nil && SendThrottled(err) {
		if youlongPhaseNeedsArbiter(next) {
			controller.releaseItemOwner()
		}
		return youlongStep(TaskStatusCooldown, reason+"_throttled", "packet_circuit_breaker",
			now.Add(taskPollInterval), controller.day, nil)
	}
	controller.receiptSet = false
	controller.actionDeadline = now.Add(timeout)
	controller.setPhase(next, reason)
	controller.resumeWrite = false
	if err != nil {
		controller.markUnknown(now, reason+"_transport_unknown")
		return youlongStep(TaskStatusWaitingReceipt, reason+"_transport_unknown", err.Error(),
			controller.reconnectDeadline(), controller.day, retain)
	}
	return youlongStep(TaskStatusWaitingReceipt, reason, "", controller.actionDeadline,
		controller.day, retain)
}

func (controller *YoulongController) sendReadOnly(packet []byte, now time.Time,
	next youlongPhase, timeout time.Duration, reason string) TaskStepResult {
	if controller.limiter != nil && !controller.limiter.Allow(now) {
		return youlongStep(TaskStatusCooldown, reason+"_limited", "operation_limiter",
			now.Add(taskPollInterval), controller.day, nil)
	}
	if controller.send == nil {
		controller.markUnknown(now, "readonly_sender_unavailable")
		return youlongStep(TaskStatusFailedSafe, reason+"_sender_unavailable", "",
			time.Time{}, controller.day, nil)
	}
	controller.clearUnknown("readonly_sender_unavailable")
	if err := controller.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return youlongStep(TaskStatusCooldown, reason+"_throttled", "packet_circuit_breaker",
				now.Add(taskPollInterval), controller.day, nil)
		}
		controller.markUnknown(now, reason+"_transport_unknown")
		controller.setPhase(next, reason+"_transport_unknown")
		return youlongStep(TaskStatusWaitingReceipt, reason+"_transport_unknown", err.Error(),
			controller.reconnectDeadline(), controller.day, nil)
	}
	controller.receiptSet = false
	controller.actionDeadline = now.Add(timeout)
	controller.setPhase(next, reason)
	return youlongStep(TaskStatusWaitingReceipt, reason, "", controller.actionDeadline,
		controller.day, nil)
}

func (controller *YoulongController) stepRelease(snapshot ServerSnapshot, now time.Time) TaskStepResult {
	outside := snapshot.Character.Meta.Known && !youlongMap(snapshot.Character.MapID)
	if !outside || !controller.boardCleared {
		controller.markUnknown(now, "release_without_outside_cleanup_proof")
		return youlongStep(TaskStatusWaitingData, "youlong_release_proof_missing", "",
			controller.reconnectDeadline(), controller.day, nil)
	}
	if controller.context.Valid() {
		if controller.contextGate != nil && controller.contextGate.OwnedBy(controller.context) {
			if !controller.contextGate.Release(controller.context, RuntimeContextReleaseProof{
				TerminalObserved: true, OutsideInstance: true, Reason: controller.terminalOutcome,
			}) {
				controller.markUnknown(now, "context_release_cas_failed")
				return youlongStep(TaskStatusFailedSafe, "youlong_context_release_pending",
					"context_release_cas_failed", time.Time{}, controller.day, nil)
			}
		}
	}
	controller.releaseItemOwner()
	period := controller.day
	outcome := controller.terminalOutcome
	if outcome == "DONE_DAY" {
		controller.doneFor = period
	}
	controller.event("YOULONG_SESSION_TERMINAL", "day", period, "outcome", outcome,
		"debits", controller.debits, "rewards", controller.rewards,
		"outside_map", snapshot.Character.MapID, "board_cleared", controller.boardCleared)
	controller.resetActive(false)
	if controller.doneFor == period {
		return youlongStep(TaskStatusDoneForPeriod, "youlong_day_terminal", outcome,
			time.Time{}, period, nil)
	}
	return youlongStep(TaskStatusCooldown, "youlong_session_released", outcome,
		now.Add(taskPollInterval), period, nil)
}

func (controller *YoulongController) Recover(TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil && controller.Active() {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "youlong_authoritative_reconcile"}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "youlong_idle_retry"}
}

func (controller *YoulongController) NeedsReconnect(now time.Time) bool {
	return controller != nil && !controller.unknownSince.IsZero() &&
		!now.Before(controller.unknownSince.Add(youlongReconnectAfter))
}

func (controller *YoulongController) Checkpoint() YoulongCheckpoint {
	if controller == nil {
		return YoulongCheckpoint{}
	}
	return YoulongCheckpoint{
		Version: youlongCheckpointVersion, Role: controller.config.Role,
		Phase: controller.phase.String(), Day: controller.day, DoneFor: controller.doneFor,
		DebitedFightStarts: controller.debits, ConfirmedRewards: controller.rewards,
		TargetRounds:      controller.targetRounds,
		TargetRoundsKnown: controller.targetKnown,
		Round:             controller.round, EntryOrdinal: controller.entryOrdinal,
		EntryMapGeneration: controller.entryMapGen, Anchor: controller.anchor,
		TicketIntent: controller.ticketIntent, EntryIntent: controller.entryIntent,
		StartIntent: controller.startIntent, ShowIntent: controller.showIntent,
		ClaimIntent: controller.claimIntent, FinishIntent: controller.finishIntent,
		Award: controller.award, AwardSet: controller.awardSet, ClaimMode: controller.claimMode,
		ShowReceiptConfirmed: controller.showReceiptConfirmed,
		ClaimBase:            controller.claimBase, ResultStep: controller.resultStep,
		TerminalOutcome: controller.terminalOutcome, BoardCleared: controller.boardCleared,
		DrainRequested: controller.drainRequested, RevealAttempts: controller.revealAttempts,
		ContextKey:                     controller.contextKey,
		ContextAcquiredAtUnixNano:      unixNano(controller.contextAt),
		ActionDeadlineUnixNano:         unixNano(controller.actionDeadline),
		FightDeadlineUnixNano:          unixNano(controller.fightDeadline),
		UnknownSinceUnixNano:           unixNano(controller.unknownSince),
		NextTryUnixNano:                unixNano(controller.nextTry),
		LastAuthoritativeUnixNano:      unixNano(controller.lastAuthoritative),
		LastAuthoritativeMapID:         controller.lastMapID,
		LastAuthoritativeMapGeneration: controller.lastMapGeneration,
	}
}

func (controller *YoulongController) Restore(checkpoint YoulongCheckpoint,
	generation uint64, snapshot ServerSnapshot, now time.Time) error {
	if controller == nil {
		return fmt.Errorf("youlong controller is nil")
	}
	if checkpoint.Version != youlongCheckpointVersion {
		return fmt.Errorf("youlong checkpoint version %d is unsupported", checkpoint.Version)
	}
	if checkpoint.Role != "" &&
		!strings.EqualFold(strings.TrimSpace(checkpoint.Role), controller.config.Role) {
		return fmt.Errorf("youlong checkpoint role mismatch")
	}
	if generation == 0 || now.IsZero() || snapshot.Generation != generation ||
		!snapshot.Character.LoginCompleted || !snapshot.Character.Meta.Known ||
		snapshot.Character.Meta.Generation != generation {
		return fmt.Errorf("youlong restore generation or time is invalid")
	}
	phase, valid := parseYoulongPhase(checkpoint.Phase)
	if !valid {
		return fmt.Errorf("youlong checkpoint phase %q is invalid", checkpoint.Phase)
	}
	inside := youlongMap(snapshot.Character.MapID)
	if !youlongPhaseMapCompatible(phase, inside) {
		return fmt.Errorf("youlong checkpoint phase does not match authoritative map %d",
			snapshot.Character.MapID)
	}
	controller.doneFor = checkpoint.DoneFor
	if phase == youlongIdle {
		return nil
	}
	if !controller.config.Enabled || !controller.config.HooksReady || !controller.config.Combat {
		return fmt.Errorf("youlong active checkpoint is disabled by mutation policy")
	}
	ledgerLimit := youlongMaximumRounds
	if checkpoint.TargetRoundsKnown {
		ledgerLimit = checkpoint.TargetRounds
	}
	if !validYoulongDayKey(checkpoint.Day) || checkpoint.TargetRounds < 0 ||
		checkpoint.TargetRounds > youlongMaximumRounds ||
		checkpoint.TargetRoundsKnown && checkpoint.TargetRounds < checkpoint.DebitedFightStarts ||
		checkpoint.DebitedFightStarts < 0 || checkpoint.DebitedFightStarts > ledgerLimit ||
		checkpoint.ConfirmedRewards < 0 ||
		checkpoint.ConfirmedRewards > checkpoint.DebitedFightStarts || checkpoint.Round < 0 ||
		checkpoint.Round > ledgerLimit || checkpoint.Round > checkpoint.DebitedFightStarts+1 ||
		checkpoint.EntryOrdinal > uint64(youlongMaximumEntries) {
		return fmt.Errorf("youlong checkpoint ledger is invalid")
	}
	if youlongPhaseRequiresContextAtMap(phase, inside) && checkpoint.ContextKey == "" {
		return fmt.Errorf("youlong checkpoint context identity is missing")
	}
	if checkpoint.Anchor.MapID != 0 && !checkpoint.Anchor.Valid() {
		return fmt.Errorf("youlong checkpoint anchor is invalid")
	}
	if checkpoint.AwardSet && (!checkpoint.Award.Item.Valid() || checkpoint.Award.ChangeCoin <= 0) {
		return fmt.Errorf("youlong checkpoint award is invalid")
	}
	if checkpoint.TerminalOutcome != "" && !youlongTerminalOutcomeValid(checkpoint.TerminalOutcome) {
		return fmt.Errorf("youlong checkpoint terminal outcome is invalid")
	}
	if checkpoint.BoardCleared && checkpoint.TerminalOutcome == "" {
		return fmt.Errorf("youlong checkpoint cleanup proof has no terminal outcome")
	}
	if phase == youlongRelease && (!checkpoint.BoardCleared || checkpoint.TerminalOutcome == "") {
		return fmt.Errorf("youlong release checkpoint has no cleanup proof")
	}

	controller.phase = phase
	controller.day = checkpoint.Day
	controller.debits = checkpoint.DebitedFightStarts
	controller.rewards = checkpoint.ConfirmedRewards
	controller.targetRounds = checkpoint.TargetRounds
	controller.targetKnown = checkpoint.TargetRoundsKnown
	controller.round = checkpoint.Round
	controller.entryOrdinal = checkpoint.EntryOrdinal
	controller.entryMapGen = checkpoint.EntryMapGeneration
	controller.anchor = checkpoint.Anchor
	controller.ticketIntent = checkpoint.TicketIntent
	controller.entryIntent = checkpoint.EntryIntent
	controller.startIntent = checkpoint.StartIntent
	controller.showIntent = checkpoint.ShowIntent
	controller.claimIntent = checkpoint.ClaimIntent
	controller.finishIntent = checkpoint.FinishIntent
	controller.award = checkpoint.Award
	controller.awardSet = checkpoint.AwardSet
	controller.showReceiptConfirmed = checkpoint.ShowReceiptConfirmed
	controller.claimMode = checkpoint.ClaimMode
	controller.claimBase = checkpoint.ClaimBase
	controller.resultStep = checkpoint.ResultStep
	controller.terminalOutcome = checkpoint.TerminalOutcome
	controller.boardCleared = checkpoint.BoardCleared
	controller.drainRequested = checkpoint.DrainRequested
	controller.revealAttempts = checkpoint.RevealAttempts
	controller.contextKey = checkpoint.ContextKey
	controller.contextAt = timeFromUnixNano(checkpoint.ContextAcquiredAtUnixNano)
	controller.actionDeadline = timeFromUnixNano(checkpoint.ActionDeadlineUnixNano)
	controller.fightDeadline = timeFromUnixNano(checkpoint.FightDeadlineUnixNano)
	controller.nextTry = timeFromUnixNano(checkpoint.NextTryUnixNano)
	controller.lastAuthoritative = timeFromUnixNano(checkpoint.LastAuthoritativeUnixNano)
	controller.lastMapID = checkpoint.LastAuthoritativeMapID
	controller.lastMapGeneration = checkpoint.LastAuthoritativeMapGeneration
	controller.receiptSet = false
	controller.resumeWrite = true
	// A fresh login is already a new reconciliation attempt. Carrying the old
	// reconnect deadline across generations would disconnect immediately again.
	controller.unknownSince = time.Time{}
	controller.unknownReason = ""

	needsArbiter := youlongPhaseNeedsArbiter(phase)
	if needsArbiter && (controller.arbiter == nil || !controller.arbiter.Acquire(youlongArbiterOwner, now)) {
		controller.resetActive(false)
		return fmt.Errorf("youlong restore item ownership is unavailable")
	}
	if youlongPhaseRequiresContextAtMap(phase, inside) {
		if controller.contextGate == nil || controller.contextGate.State().Held() {
			controller.releaseItemOwner()
			controller.resetActive(false)
			return fmt.Errorf("youlong restore context ownership is unavailable")
		}
		token, adopted := controller.contextGate.Adopt(ContextYoulong, TaskIDYoulongInstance,
			checkpoint.ContextKey, generation, phase.String(), controller.contextAt, now)
		if !adopted {
			controller.releaseItemOwner()
			controller.resetActive(false)
			return fmt.Errorf("youlong restore context adoption failed")
		}
		controller.context = token
	}
	controller.phase = controller.restoreReconcilePhase(phase, inside)
	if controller.context.Valid() && controller.contextGate != nil {
		controller.contextGate.UpdatePhase(controller.context, controller.phase.String())
	}
	controller.event("YOULONG_CONTEXT_RESTORED", "day", controller.day,
		"phase", controller.phase.String(), "generation", generation,
		"debits", controller.debits, "rewards", controller.rewards,
		"resubmit_mode", "deterministic_reconcile")
	return nil
}

func (controller *YoulongController) restoreReconcilePhase(previous youlongPhase, inside bool) youlongPhase {
	switch previous {
	case youlongAdmissionInspectWait:
		return youlongAdmissionInspectSend
	case youlongTicketWait:
		return youlongTicketSend
	case youlongEntryWait:
		return youlongRecoverInspectSend
	case youlongStartSend, youlongStartWait:
		if inside {
			return youlongStartSend
		}
		return youlongRecoverInspectSend
	case youlongClaimSend, youlongClaimWait:
		return youlongClaimSend
	case youlongSafeExit:
		return youlongFinishSend
	case youlongFinishSend:
		return youlongFinishSend
	case youlongExitWait:
		return youlongFinishSend
	case youlongRelease:
		return youlongRelease
	default:
		if youlongPhaseNeedsContext(previous) {
			return youlongRecoverInspectSend
		}
		return previous
	}
}

type youlongTargetState uint8

const (
	youlongTargetMissing youlongTargetState = iota
	youlongTargetValid
	youlongTargetDrift
)

func (controller *YoulongController) roomFightTarget() (gsworld.Entity, youlongTargetState) {
	if controller == nil || controller.bot == nil || controller.bot.world == nil || !controller.anchor.Valid() {
		return gsworld.Entity{}, youlongTargetDrift
	}
	world := controller.bot.world
	revision := world.Revision()
	if controller.targetNpcID != 0 && controller.targetWorldRev == revision {
		return controller.boundFightTarget()
	}
	controller.targetWorldRev = revision
	query := gsworld.NearbyEntityQuery{
		Anchor: gsworld.Position{X: controller.anchor.X, Y: controller.anchor.Y},
		Radius: youlongRoomGuardRadius, Limit: gsworld.MaximumNearbyEntityLimit,
		Generation: world.MapGeneration(), RequireFullSync: true,
	}
	entities := world.NearbyEntities(query)
	var found gsworld.Entity
	count := 0
	for _, entity := range entities {
		if entity.TemplateID != youlongFightNPC {
			continue
		}
		found = entity
		count++
		if count > 1 {
			return gsworld.Entity{}, youlongTargetDrift
		}
	}
	if count == 0 {
		controller.targetNpcID = 0
		return gsworld.Entity{}, youlongTargetMissing
	}
	controller.targetNpcID = found.ID
	return found, youlongTargetValid
}

func (controller *YoulongController) boundFightTarget() (gsworld.Entity, youlongTargetState) {
	if controller == nil || controller.bot == nil || controller.bot.world == nil ||
		controller.targetNpcID == 0 || !controller.anchor.Valid() {
		return gsworld.Entity{}, youlongTargetMissing
	}
	entity, known := controller.bot.world.Entity(controller.targetNpcID)
	if !known {
		return gsworld.Entity{}, youlongTargetMissing
	}
	if entity.TemplateID != youlongFightNPC || entity.Generation != controller.bot.world.MapGeneration() ||
		phase6DistanceSquared(gsworld.Position{X: controller.anchor.X, Y: controller.anchor.Y},
			entity.Position) > uint64(youlongRoomGuardRadius)*uint64(youlongRoomGuardRadius) {
		return gsworld.Entity{}, youlongTargetDrift
	}
	return entity, youlongTargetValid
}

func (controller *YoulongController) combatPlan(snapshot ServerSnapshot, target gsworld.Entity,
	now time.Time, allowOutOfRange bool) (Phase6CastPlan, TaskStatus, string) {
	b := controller.bot
	if b == nil || !controller.config.Combat {
		return Phase6CastPlan{}, TaskStatusParked, "youlong_combat_disabled"
	}
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction == 0 || character.Route == 0 || !character.LevelKnown ||
		!character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked ||
		character.CombatGeneration == 0 || !character.PositionKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "youlong_combat_character_unknown"
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() ||
		!snapshot.Skills.AllForbiddenKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "youlong_skill_snapshot_unknown"
	}
	if snapshot.Skills.AllForbidden != 0 {
		return Phase6CastPlan{}, TaskStatusParked, "youlong_all_skills_forbidden"
	}
	data := gsfightplan.Canonical()
	rules := b.phase6RotationRules(data, character.Faction, character.Route, character.Level)
	if len(rules) == 0 {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "youlong_rotation_unsupported"
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	blockedStatus := TaskStatusCooldown
	blockedReason := "youlong_rotation_cooldown"
	for _, rule := range rules {
		skillLevel, learned := b.phase6RotationSkillLevel(snapshot, rule.SkillID)
		if !learned {
			continue
		}
		forbidden, known := b.phase6RotationSkillForbidden(snapshot, rule.SkillID)
		if !known {
			blockedStatus = TaskStatusWaitingData
			blockedReason = "youlong_skill_forbid_unknown"
			continue
		}
		if forbidden != 0 || b.phase6RotationSkillCooldown(rule.SkillID, now) {
			continue
		}
		profile, valid := data.Profile(rule.SkillID)
		if !valid {
			continue
		}
		if profile.WeaponLimit != 0 {
			if !weaponKnown {
				return Phase6CastPlan{}, TaskStatusWaitingData, "youlong_weapon_state_unknown"
			}
			if int16(weaponCategory) != profile.WeaponLimit {
				continue
			}
		}
		rangeMPS := b.phase6RotationRangeMPS(rule, profile)
		if !allowOutOfRange && !rule.IgnoreDistance && rangeMPS > 0 &&
			!phase6WithinRange(character.Position, target.Position, rangeMPS) {
			continue
		}
		if target.ID > 0x7fffffff {
			return Phase6CastPlan{}, TaskStatusFailedSafe, "youlong_target_wire_range"
		}
		packet := gscombat.BuildCast(gscombat.CastRequest{
			AntiBotKey: 0, MpsY: int32(target.ID), SkillID: int32(rule.SkillID), MpsX: -1,
		})
		b.phase6RotationRecordCastLevel(int32(rule.SkillID), skillLevel)
		return Phase6CastPlan{Driver: "youlong", SkillID: uint32(rule.SkillID),
			SkillLevel: skillLevel, RangeMPS: rangeMPS, Target: target, Packet: packet,
		}, TaskStatusReady, ""
	}
	return Phase6CastPlan{}, blockedStatus, blockedReason
}

func (controller *YoulongController) serverDay(now time.Time) (string, bool) {
	if controller == nil || controller.bot == nil || controller.bot.serverClock == nil {
		return "", false
	}
	snapshot := controller.bot.serverClock.Snapshot(now)
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return "", false
	}
	return snapshot.ServerTime.Format("20060102"), true
}

func (controller *YoulongController) admissionGap(now time.Time, remaining int32) (bool, bool, time.Time, string) {
	if controller == nil || controller.bot == nil || controller.bot.serverClock == nil || remaining < 1 {
		return false, false, time.Time{}, "clock_or_remaining_unknown"
	}
	clock := controller.bot.serverClock.Snapshot(now)
	if !clock.Known || clock.ServerTime.IsZero() || clock.Stale || clock.Unstable {
		return false, false, time.Time{}, "server_clock_unstable"
	}
	if controller.bot.activityDirector != nil {
		state := controller.bot.activityDirector.Snapshot()
		if state.Gate != "" && state.Gate != "NORMAL" {
			return false, true, now.Add(time.Minute), "phase7_role_binding_active"
		}
	}
	windows, err := controller.bot.phase7ScheduleWindows(clock.ServerTime)
	if err != nil {
		return false, false, time.Time{}, "event_schedule_invalid"
	}
	// Admission only promises enough time for one round. The controller checks
	// again after every committed reward and leaves with PARKED_RESUME when the
	// next event drain window approaches.
	required := youlongFreshRoundBudget
	for _, window := range windows {
		if !clock.ServerTime.Before(window.DrainAt) && clock.ServerTime.Before(window.EndAt) {
			return false, true, now.Add(window.EndAt.Sub(clock.ServerTime)), "inside_event_drain_window"
		}
		if window.DrainAt.After(clock.ServerTime) && window.DrainAt.Sub(clock.ServerTime) < required {
			return false, true, now.Add(window.EndAt.Sub(clock.ServerTime)), "next_event_gap_too_small"
		}
	}
	return true, true, time.Time{}, ""
}

func (controller *YoulongController) shouldDrain(now time.Time, remaining int32) bool {
	if controller.drainRequested {
		return true
	}
	allowed, known, _, _ := controller.admissionGap(now, remaining)
	if !known || !allowed {
		controller.drainRequested = true
	}
	return controller.drainRequested
}

func (controller *YoulongController) ensureContext(generation uint64, now time.Time, phase string) bool {
	if controller == nil || controller.contextGate == nil || generation == 0 || now.IsZero() {
		return false
	}
	if controller.context.Valid() {
		if controller.context.Generation != generation || !controller.contextGate.OwnedBy(controller.context) {
			return false
		}
		controller.contextGate.UpdatePhase(controller.context, phase)
		return true
	}
	if controller.contextGate.State().Held() {
		return false
	}
	if controller.contextKey == "" {
		controller.contextKey = controller.dailyContextKey()
	}
	token, acquired := controller.contextGate.Acquire(ContextYoulong, TaskIDYoulongInstance,
		controller.contextKey, generation, phase, now)
	if !acquired {
		return false
	}
	controller.context = token
	controller.contextAt = now
	return true
}

func (controller *YoulongController) acquireItemOwner(now time.Time) bool {
	return controller != nil && controller.arbiter != nil &&
		controller.arbiter.Acquire(youlongArbiterOwner, now)
}

func (controller *YoulongController) releaseItemOwner() {
	if controller != nil && controller.arbiter != nil {
		controller.arbiter.Release(youlongArbiterOwner)
	}
}

func (controller *YoulongController) setPhase(next youlongPhase, reason string) {
	if controller == nil || controller.phase == next {
		return
	}
	previous := controller.phase
	controller.phase = next
	if controller.context.Valid() && controller.contextGate != nil {
		controller.contextGate.UpdatePhase(controller.context, next.String())
	}
	controller.event("YOULONG_PHASE_CHANGE", "old_phase", previous.String(),
		"new_phase", next.String(), "day", controller.day, "round", controller.round,
		"debits", controller.debits, "rewards", controller.rewards, "reason", reason)
}

func (controller *YoulongController) prepareShow() {
	controller.showIntent = controller.intent("show", controller.round,
		fmt.Sprintf("attempt-%d", controller.revealAttempts+1))
	controller.receiptSet = false
	controller.awardSet = false
	controller.showReceiptConfirmed = false
	controller.actionDeadline = time.Time{}
	controller.setPhase(youlongShowSend, "reward_reveal_required")
}

func (controller *YoulongController) commitReward(now time.Time) {
	controller.rewards = controller.round
	controller.award = gsscript.YoulongAward{}
	controller.awardSet = false
	controller.showReceiptConfirmed = false
	controller.claimMode = 0
	controller.claimBase = 0
	controller.claimIntent = ""
	controller.showIntent = ""
	controller.resultStep = 0
	controller.revealAttempts = 0
	controller.receiptSet = false
	controller.actionDeadline = time.Time{}
	controller.unknownSince = time.Time{}
	controller.targetNpcID = 0
	controller.targetWorldRev = 0
	if controller.rewards >= controller.maximumRounds() {
		controller.ensureTerminalOutcome("DONE_DAY")
		controller.setPhase(youlongFinishSend, "all_server_authorized_rewards_committed")
		return
	}
	controller.setPhase(youlongResolveInside, "reward_committed")
}

func (controller *YoulongController) latchExit(outcome, reason string) {
	if outcome == "WAITING_DATA_OUTSIDE" {
		outcome = "PARKED_RESUME"
	}
	controller.ensureTerminalOutcome(outcome)
	controller.releaseItemOwner()
	controller.setPhase(youlongSafeExit, reason)
}

func (controller *YoulongController) ensureTerminalOutcome(outcome string) {
	if controller == nil {
		return
	}
	if youlongTerminalOutcomeValid(controller.terminalOutcome) {
		return
	}
	if controller.terminalOutcome != "" {
		controller.event("YOULONG_TERMINAL_OUTCOME_REPAIRED", "invalid_outcome", controller.terminalOutcome)
		controller.terminalOutcome = ""
	}
	switch outcome {
	case "DONE_DAY", "PARTIAL_FAILED", "PARKED_RESUME", "PARKED_BAG", "WAITING_DATA_OUTSIDE":
		controller.terminalOutcome = outcome
	default:
		controller.terminalOutcome = "PARKED_RESUME"
	}
}

func (controller *YoulongController) outcomeFromLedger() string {
	if controller.debits == controller.maximumRounds() && controller.rewards == controller.maximumRounds() {
		return "DONE_DAY"
	}
	if controller.debits > controller.rewards {
		return "PARTIAL_FAILED"
	}
	return "PARKED_RESUME"
}

func (controller *YoulongController) canReleaseOutside() bool {
	return controller != nil && controller.boardCleared &&
		youlongTerminalOutcomeValid(controller.terminalOutcome)
}

func (controller *YoulongController) applyLedger(receipt gsscript.YoulongReceipt) {
	if receipt.TargetRounds >= receipt.DebitedFightStarts && receipt.TargetRounds <= youlongMaximumRounds {
		controller.targetRounds = receipt.TargetRounds
		controller.targetKnown = true
	}
	if receipt.DebitedFightStarts >= 0 && receipt.DebitedFightStarts <= controller.maximumRounds() {
		controller.debits = receipt.DebitedFightStarts
	}
	if receipt.ConfirmedRewards >= 0 && receipt.ConfirmedRewards <= controller.debits {
		controller.rewards = receipt.ConfirmedRewards
	}
}

func (controller *YoulongController) maximumRounds() int32 {
	if controller != nil && controller.targetKnown && controller.targetRounds >= 0 && controller.targetRounds <= youlongMaximumRounds {
		return controller.targetRounds
	}
	return youlongMaximumRounds
}

func (controller *YoulongController) takeReceipt() gsscript.YoulongReceipt {
	receipt := controller.receipt
	controller.receipt = gsscript.YoulongReceipt{}
	controller.receiptSet = false
	controller.unknownSince = time.Time{}
	controller.unknownReason = ""
	return receipt
}

func (controller *YoulongController) markUnknown(now time.Time, reason string) {
	if controller == nil {
		return
	}
	if controller.unknownSince.IsZero() {
		controller.unknownSince = now
		controller.unknownReason = reason
		controller.event("YOULONG_AUTHORITATIVE_RECONCILE_REQUIRED", "phase", controller.phase.String(),
			"day", controller.day, "round", controller.round, "reason", reason)
	}
}

func (controller *YoulongController) clearUnknown(reason string) {
	if controller == nil || reason == "" || controller.unknownReason != reason {
		return
	}
	controller.unknownSince = time.Time{}
	controller.unknownReason = ""
}

func (controller *YoulongController) reconnectDeadline() time.Time {
	if controller == nil {
		return time.Time{}
	}
	if controller.unknownSince.IsZero() {
		return controller.actionDeadline
	}
	return controller.unknownSince.Add(youlongReconnectAfter)
}

func (controller *YoulongController) intent(action string, round int32, detail string) string {
	seed := fmt.Sprintf("%s|%s|%s|%d|%d|%s", strings.ToLower(controller.config.Role),
		controller.day, action, round, controller.entryOrdinal, detail)
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("yl:%s:%s:%d:%s", controller.day, action, round,
		hex.EncodeToString(sum[:12]))
}

func (controller *YoulongController) dailyContextKey() string {
	return controller.intent("context", 0, "daily")
}

func (controller *YoulongController) recoveryContextKey() string {
	seed := sha256.Sum256([]byte(strings.ToLower(controller.config.Role) + "|youlong-recovery"))
	return "yl:recovery:" + hex.EncodeToString(seed[:12])
}

func (controller *YoulongController) blockDay(day, reason string) {
	controller.doneFor = day
	controller.event("YOULONG_DAY_BLOCKED", "day", day, "reason", reason)
}

func (controller *YoulongController) logBlocked(reason string) {
	key := controller.day + ":" + reason
	if key == controller.lastBlockedKey {
		return
	}
	controller.lastBlockedKey = key
	controller.event("YOULONG_DEPLOYMENT_BLOCKED", "reason", reason,
		"enabled", controller.config.Enabled, "hooks_ready", controller.config.HooksReady,
		"combat_enabled", controller.config.Combat)
}

func (controller *YoulongController) resetActive(clearDone bool) {
	controller.releaseItemOwner()
	controller.phase = youlongIdle
	controller.day = ""
	if clearDone {
		controller.doneFor = ""
	}
	controller.debits = 0
	controller.rewards = 0
	controller.round = 0
	controller.entryOrdinal = 0
	controller.entryMapGen = 0
	controller.anchor = YoulongAnchor{}
	controller.context = RuntimeContextToken{}
	controller.contextKey = ""
	controller.contextAt = time.Time{}
	controller.ticketIntent = ""
	controller.entryIntent = ""
	controller.startIntent = ""
	controller.showIntent = ""
	controller.claimIntent = ""
	controller.finishIntent = ""
	controller.award = gsscript.YoulongAward{}
	controller.awardSet = false
	controller.showReceiptConfirmed = false
	controller.claimMode = 0
	controller.claimBase = 0
	controller.resultStep = 0
	controller.receipt = gsscript.YoulongReceipt{}
	controller.receiptSet = false
	controller.terminalOutcome = ""
	controller.boardCleared = false
	controller.drainRequested = false
	controller.revealAttempts = 0
	controller.resumeWrite = false
	controller.actionDeadline = time.Time{}
	controller.fightDeadline = time.Time{}
	controller.unknownSince = time.Time{}
	controller.unknownReason = ""
	controller.nextTry = time.Time{}
	controller.targetNpcID = 0
	controller.targetWorldRev = 0
}

func (controller *YoulongController) event(name string, fields ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func youlongPhaseNeedsContext(phase youlongPhase) bool {
	return phase >= youlongEntryWait && phase <= youlongRelease
}

func youlongPhaseRequiresContextAtMap(phase youlongPhase, inside bool) bool {
	return youlongPhaseNeedsContext(phase) &&
		(inside || !youlongPhaseOutsideCleanup(phase))
}

// Pre-entry phases are valid only outside. Once ENTER has been sent, map
// authority can legitimately show either side while teleport or cleanup is
// crossing a reconnect boundary.
func youlongPhaseMapCompatible(phase youlongPhase, inside bool) bool {
	if phase == youlongIdle || !inside {
		return true
	}
	return phase >= youlongEntryWait && phase < youlongRelease
}

func youlongPhaseConfirmedInside(phase youlongPhase) bool {
	return phase >= youlongResolveInside && phase <= youlongSafeExit
}

func youlongPhaseOutsideCleanup(phase youlongPhase) bool {
	return phase == youlongFinishSend || phase == youlongExitWait || phase == youlongRelease
}

func youlongPhaseNeedsArbiter(phase youlongPhase) bool {
	switch phase {
	case youlongTicketWait, youlongStartWait, youlongClaimWait:
		return true
	default:
		return false
	}
}

func youlongResultStepAllowed(phase youlongPhase, step int32) bool {
	switch step {
	case 1:
		return phase == youlongStartWait || phase == youlongWaitFightNPC || phase == youlongCombat ||
			phase == youlongWaitKillResult || phase == youlongShowSend || phase == youlongShowWait
	case 2, 3:
		return phase == youlongClaimSend || phase == youlongClaimWait
	default:
		return false
	}
}

func youlongMap(mapID int32) bool {
	return mapID >= 1665 && mapID <= 1692
}

func validYoulongDayKey(day string) bool {
	if len(day) != 8 {
		return false
	}
	for index := 0; index < len(day); index++ {
		if day[index] < '0' || day[index] > '9' {
			return false
		}
	}
	return true
}

func youlongTerminalOutcomeFromDetail(detail string) (string, bool) {
	const prefix = "terminal:"
	if !strings.HasPrefix(detail, prefix) {
		return "", false
	}
	outcome := strings.TrimPrefix(detail, prefix)
	switch outcome {
	case "DONE_DAY", "PARTIAL_FAILED", "PARKED_RESUME":
		return outcome, true
	default:
		return "", false
	}
}

func youlongTerminalOutcomeValid(outcome string) bool {
	switch outcome {
	case "DONE_DAY", "PARTIAL_FAILED", "PARKED_RESUME", "PARKED_BAG":
		return true
	default:
		return false
	}
}

func youlongClaimMode(identity gsscript.YoulongItemIdentity) gsscript.YoulongClaimMode {
	if identity.Genre == 18 && identity.Detail == 1 {
		switch identity.Particular {
		case 529:
			if identity.Level >= 1 && identity.Level <= 9 {
				return gsscript.YoulongClaimKeep
			}
		case 1, 114:
			if identity.Level >= 5 && identity.Level <= 12 {
				return gsscript.YoulongClaimKeep
			}
		}
	}
	if identity.Valid() {
		return gsscript.YoulongClaimConvert
	}
	return 0
}

func youlongTemplate(identity gsscript.YoulongItemIdentity) gsitem.Template {
	return gsitem.Template{Genre: identity.Genre, Detail: identity.Detail,
		Particular: identity.Particular, Level: identity.Level}
}

func youlongCount(items []gsitem.Item, template gsitem.Template) int64 {
	var total int64
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || item.Template != template {
			continue
		}
		count := item.Count
		if count == 0 {
			count = 1
		}
		total += int64(count)
	}
	return total
}

func youlongLeaseHeld(context TaskStepContext, kind LeaseKind) bool {
	lease := context.Leases.Lease(kind)
	return lease.Held() && lease.Owner == TaskIDYoulongInstance &&
		lease.Generation == context.State.Generation
}

func youlongEvaluation(status TaskStatus, reason, block string, next time.Time,
	period string, leases []LeaseKind) TaskEvaluation {
	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RequiredLeases: leases,
		PendingOperation: youlongPendingOperation(status, reason), Result: block,
	}
}

func youlongStep(status TaskStatus, reason, block string, next time.Time,
	period string, retain []LeaseKind) TaskStepResult {
	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RetainLeases: retain,
		PendingOperation: youlongPendingOperation(status, reason), Result: block,
	}
}

func youlongPendingOperation(status TaskStatus, reason string) string {
	if status == TaskStatusWaitingReceipt {
		return string(TaskIDYoulongInstance) + ":" + reason
	}
	return ""
}

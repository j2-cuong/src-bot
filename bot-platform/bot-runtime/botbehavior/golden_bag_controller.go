package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	TaskIDOpenGoldenFortuneBags TaskID = "OPEN_GOLDEN_FORTUNE_BAGS"

	goldenBagPriority   = 905
	goldenBagUseWait    = 15 * time.Second
	goldenBagRetryDelay = 2 * time.Minute
	goldenBagPacing     = 1500 * time.Millisecond
	goldenBagRecheck    = time.Minute
	goldenBagWatchdog   = 30 * time.Second
)

var goldenBagTemplate = gsitem.Template{Genre: 18, Detail: 1, Particular: 80, Level: 1}

type goldenBagPhase uint8

const (
	goldenBagIdle goldenBagPhase = iota
	goldenBagWaitSettle
)

func (phase goldenBagPhase) String() string {
	if phase == goldenBagWaitSettle {
		return "WAIT_SETTLE"
	}
	return "IDLE"
}

// GoldenBagController opens every Golden Fortune Bag currently in inventory.
// The Lua item may either consume immediately or open a confirmation dialog, so
// success is confirmed only by an authoritative inventory delta.
type GoldenBagController struct {
	bot     *Bot
	log     *botlog.Logger
	send    Sender
	limiter *OperationLimiter

	phase    goldenBagPhase
	nextTry  time.Time
	deadline time.Time

	itemID       uint32
	totalBefore  int
	useRevision  uint64
	dialogPicked bool

	pendingDialog      bool
	pendingDialogIndex int
	pendingDialogText  string

	resultSeen     bool
	resultAccepted bool
	resultConflict bool
}

func NewGoldenBagController(bot *Bot, log *botlog.Logger, send Sender,
	limiter *OperationLimiter) *GoldenBagController {
	return &GoldenBagController{bot: bot, log: log, send: send, limiter: limiter}
}

func (c *GoldenBagController) Active() bool {
	return c != nil && c.phase != goldenBagIdle
}

func (c *GoldenBagController) Definition() TaskDefinition {
	return TaskDefinition{
		TaskID:                    TaskIDOpenGoldenFortuneBags,
		TaskGroup:                 TaskGroupMaintenance,
		Priority:                  goldenBagPriority,
		RequiredSnapshots:         []SnapshotKind{SnapshotLogin, SnapshotInventory},
		RecheckSnapshots:          []SnapshotKind{SnapshotInventory},
		RecheckInterval:           goldenBagRecheck,
		EventConflictPolicy:       EventConflictParkWhenActive,
		RequiredLeases:            goldenBagLeases(),
		ConflictsWithItemWorkflow: true,
		WatchdogTimeout:           goldenBagWatchdog,
		Description:               "open Golden Fortune Bags and confirm inventory consumption",
	}
}

func (c *GoldenBagController) Reconcile(context TaskContext) TaskEvaluation {
	if c == nil || c.bot == nil || c.bot.inventory == nil || c.send == nil {
		return goldenBagEvaluation(TaskStatusNotApplicable, "golden_bag_unavailable", "",
			time.Time{})
	}
	if c.phase != goldenBagIdle {
		return goldenBagEvaluation(TaskStatusReady, "golden_bag_"+
			strings.ToLower(c.phase.String()), "", time.Time{})
	}
	if !c.nextTry.IsZero() && context.Now.Before(c.nextTry) {
		return goldenBagEvaluation(TaskStatusCooldown, "golden_bag_retry_pending", "",
			c.nextTry)
	}
	if _, found := c.findBag(); !found {
		return goldenBagEvaluation(TaskStatusNotApplicable, "golden_bag_not_found", "",
			context.Now.Add(goldenBagRecheck))
	}
	return goldenBagEvaluation(TaskStatusReady, "golden_bag_due", "", time.Time{})
}

func (c *GoldenBagController) Step(context TaskStepContext) TaskStepResult {
	if c == nil || c.bot == nil || c.bot.inventory == nil || c.send == nil {
		return goldenBagStep(TaskStatusNotApplicable, "golden_bag_unavailable", "",
			time.Time{}, "", nil)
	}
	now := context.Now
	if c.phase == goldenBagWaitSettle {
		return c.stepWaitSettle(now)
	}
	if !c.nextTry.IsZero() && now.Before(c.nextTry) {
		return goldenBagStep(TaskStatusCooldown, "golden_bag_retry_pending", "",
			c.nextTry, "", nil)
	}
	item, _, revision, found := c.bagState(0)
	if !found {
		return goldenBagStep(TaskStatusNotApplicable, "golden_bag_not_found", "",
			now.Add(goldenBagRecheck), "", nil)
	}
	if c.limiter != nil && !c.limiter.Allow(now) {
		return goldenBagStep(TaskStatusCooldown, "golden_bag_use_limited", "operation_limiter",
			now.Add(taskPollInterval), "", nil)
	}

	item, total, currentRevision, found := c.bagState(item.ID)
	if !found || currentRevision != revision {
		return goldenBagStep(TaskStatusReady, "golden_bag_inventory_changed_before_use", "",
			now, "", nil)
	}
	c.itemID = item.ID
	c.totalBefore = total
	c.useRevision = currentRevision
	c.dialogPicked = false
	c.resultSeen = false
	c.resultAccepted = false
	c.resultConflict = false
	if err := c.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		c.clearFlight("use_send_failed")
		if SendThrottled(err) {
			return goldenBagStep(TaskStatusCooldown, "golden_bag_use_throttled",
				"packet_circuit_breaker", now.Add(taskPollInterval), "", nil)
		}
		c.deferRetry(now, "use_send_failed")
		return goldenBagStep(TaskStatusCooldown, "golden_bag_use_send_error", err.Error(),
			c.nextTry, "", nil)
	}
	c.phase = goldenBagWaitSettle
	c.deadline = now.Add(goldenBagUseWait)
	c.event("GOLDEN_BAG_USE_SENT", "item_id", c.itemID, "count_before", c.totalBefore,
		"inventory_revision", c.useRevision, "outbound", true)
	return goldenBagStep(TaskStatusWaitingReceipt, "golden_bag_use_sent", "", c.deadline,
		"golden_bag_use", goldenBagLeases())
}

func (c *GoldenBagController) Recover(context TaskRecoveryContext) TaskRecoveryResult {
	if c == nil {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "controller_unavailable"}
	}
	c.clearFlight("watchdog_timeout")
	c.deferRetry(context.Now, "watchdog_timeout")
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "golden_bag_retry_in_place"}
}

func (c *GoldenBagController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if c == nil || c.phase != goldenBagWaitSettle || packet.Protocol != gsitem.ProtocolUseResult {
		return false
	}
	if len(packet.Payload) != 6 || packet.Payload[0] != gsitem.ProtocolUseResult {
		c.event("GOLDEN_BAG_USE_RESULT_REJECTED", "reason", "malformed",
			"bytes", len(packet.Payload), "outbound", false)
		return false
	}
	itemID := gsprotocol.U32(packet.Payload, 1)
	if itemID != c.itemID {
		return false
	}
	accepted := packet.Payload[5] != 0
	if c.resultSeen && c.resultAccepted != accepted {
		c.resultConflict = true
	}
	c.resultSeen = true
	c.resultAccepted = accepted
	c.event("GOLDEN_BAG_USE_RESULT", "item_id", itemID, "accepted", accepted,
		"conflict", c.resultConflict, "observed_at", now.Format(time.RFC3339Nano),
		"outbound", false)
	c.wake("golden_bag_use_result_arrived")
	return true
}

func (c *GoldenBagController) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if c == nil || c.phase != goldenBagWaitSettle || c.dialogPicked ||
		script.UIID != gsitem.UISelectDialog || !goldenBagDialogQuestion(script.Question) {
		return false
	}
	index, found := goldenBagAcceptOption(script.Options)
	if !found {
		c.event("GOLDEN_BAG_DIALOG_OPTION_MISSING", "question", script.Question,
			"options", strings.Join(script.Options, " | "), "outbound", false)
		return true
	}
	c.pendingDialog = true
	c.pendingDialogIndex = index
	c.pendingDialogText = script.Options[index]
	if err := c.sendPendingDialog(now); err != nil {
		if SendThrottled(err) {
			c.wake("golden_bag_dialog_send_throttled")
			return true
		}
		c.clearFlight("dialog_send_failed")
		c.deferRetry(now, "dialog_send_failed")
		c.wake("golden_bag_dialog_send_failed")
		return true
	}
	c.wake("golden_bag_dialog_confirmed")
	return true
}

func (c *GoldenBagController) stepWaitSettle(now time.Time) TaskStepResult {
	if c.consumed() {
		revision := c.bot.inventory.Revision()
		itemID := c.itemID
		c.event("GOLDEN_BAG_OPENED", "item_id", itemID, "count_before", c.totalBefore,
			"count_after", c.countBags(), "inventory_revision", revision,
			"result_seen", c.resultSeen, "result_accepted", c.resultAccepted,
			"result_conflict", c.resultConflict, "outbound", false)
		c.clearFlight("inventory_consumed")
		c.nextTry = now.Add(goldenBagPacing)
		return goldenBagStep(TaskStatusCooldown, "golden_bag_opened", "", c.nextTry,
			fmt.Sprintf("confirmed_golden_bag_open_%d", revision), nil)
	}
	if c.resultSeen && (!c.resultAccepted || c.resultConflict) {
		c.event("GOLDEN_BAG_USE_REJECTED", "item_id", c.itemID,
			"accepted", c.resultAccepted, "conflict", c.resultConflict, "outbound", false)
		c.clearFlight("use_receipt_rejected")
		c.deferRetry(now, "use_receipt_rejected")
		return goldenBagStep(TaskStatusCooldown, "golden_bag_use_rejected",
			"use_receipt_rejected", c.nextTry, "", nil)
	}
	if c.pendingDialog && now.Before(c.deadline) {
		if err := c.sendPendingDialog(now); err != nil {
			if SendThrottled(err) {
				return goldenBagStep(TaskStatusWaitingReceipt,
					"golden_bag_dialog_send_throttled", "packet_circuit_breaker",
					now.Add(taskPollInterval), "golden_bag_use", goldenBagLeases())
			}
			c.clearFlight("dialog_send_failed")
			c.deferRetry(now, "dialog_send_failed")
			return goldenBagStep(TaskStatusCooldown, "golden_bag_dialog_send_error",
				err.Error(), c.nextTry, "", nil)
		}
		return goldenBagStep(TaskStatusWaitingReceipt, "golden_bag_settle_pending", "",
			c.deadline, "golden_bag_use", goldenBagLeases())
	}
	if now.After(c.deadline) {
		c.event("GOLDEN_BAG_NOT_CONSUMED", "item_id", c.itemID,
			"inventory_revision", c.bot.inventory.Revision(), "result_seen", c.resultSeen,
			"result_accepted", c.resultAccepted, "dialog_picked", c.dialogPicked,
			"outbound", false)
		c.clearFlight("use_not_consumed")
		c.deferRetry(now, "use_not_consumed")
		return goldenBagStep(TaskStatusCooldown, "golden_bag_use_not_consumed",
			"inventory_unchanged", c.nextTry, "", nil)
	}
	return goldenBagStep(TaskStatusWaitingReceipt, "golden_bag_settle_pending", "", c.deadline,
		"golden_bag_use", goldenBagLeases())
}

func (c *GoldenBagController) findBag() (gsitem.Item, bool) {
	item, _, _, found := c.bagState(0)
	return item, found
}

func (c *GoldenBagController) bagState(itemID uint32) (gsitem.Item, int, uint64, bool) {
	if c == nil || c.bot == nil || c.bot.inventory == nil {
		return gsitem.Item{}, 0, 0, false
	}
	items, revision := c.bot.inventory.SnapshotWithRevision()
	var selected gsitem.Item
	found := false
	total := 0
	for _, item := range items {
		if item.Template != goldenBagTemplate || !isBagRoom(item.Room) {
			continue
		}
		total += itemStackCount(item)
		if !found && (itemID == 0 || item.ID == itemID) {
			selected = item
			found = true
		}
	}
	return selected, total, revision, found
}

func (c *GoldenBagController) countBags() int {
	if c == nil || c.bot == nil || c.bot.inventory == nil {
		return 0
	}
	total := 0
	for _, item := range c.bot.inventory.Snapshot() {
		if item.Template == goldenBagTemplate && isBagRoom(item.Room) {
			total += itemStackCount(item)
		}
	}
	return total
}

func (c *GoldenBagController) consumed() bool {
	if c == nil || c.bot == nil || c.bot.inventory == nil || c.itemID == 0 ||
		c.bot.inventory.Revision() <= c.useRevision {
		return false
	}
	return c.countBags() < c.totalBefore
}

func (c *GoldenBagController) sendPendingDialog(now time.Time) error {
	if c == nil || !c.pendingDialog {
		return nil
	}
	index := c.pendingDialogIndex
	text := c.pendingDialogText
	if err := c.send.Send(gsitem.BuildSelectUI(int32(index), 0, 0, 0)); err != nil {
		return err
	}
	c.pendingDialog = false
	c.pendingDialogIndex = 0
	c.pendingDialogText = ""
	c.dialogPicked = true
	c.deadline = now.Add(goldenBagUseWait)
	c.event("GOLDEN_BAG_DIALOG_CONFIRMED", "item_id", c.itemID, "option", index,
		"text", text, "outbound", true)
	return nil
}

func (c *GoldenBagController) wake(reason string) {
	if c != nil && c.bot != nil && c.bot.scheduler != nil {
		c.bot.scheduler.WakeTaskFromEvidence(TaskIDOpenGoldenFortuneBags, reason)
	}
}

func (c *GoldenBagController) clearFlight(reason string) {
	if c == nil {
		return
	}
	previous := c.phase
	c.phase = goldenBagIdle
	c.deadline = time.Time{}
	c.itemID = 0
	c.totalBefore = 0
	c.useRevision = 0
	c.dialogPicked = false
	c.resultSeen = false
	c.resultAccepted = false
	c.resultConflict = false
	c.pendingDialog = false
	c.pendingDialogIndex = 0
	c.pendingDialogText = ""
	if previous != goldenBagIdle {
		c.event("GOLDEN_BAG_PHASE", "old", previous.String(), "new", c.phase.String(),
			"reason", reason, "outbound", false)
	}
}

func (c *GoldenBagController) deferRetry(now time.Time, reason string) {
	c.nextTry = now.Add(goldenBagRetryDelay)
	c.event("GOLDEN_BAG_RETRY_DEFERRED", "reason", reason,
		"retry_at", formatTaskTime(c.nextTry), "outbound", false)
}

func (c *GoldenBagController) event(name string, fields ...any) {
	if c != nil && c.log != nil {
		c.log.Event(name, fields...)
	}
}

func goldenBagAcceptOption(options []string) (int, bool) {
	for index, option := range options {
		switch normalizeDialogText(option) {
		case "đồng ý", "dong y", "ta đồng ý mở", "ta dong y mo":
			return index, true
		}
	}
	return 0, false
}

func goldenBagDialogQuestion(question string) bool {
	normalized := normalizeDialogText(question)
	return strings.Contains(normalized, "túi phúc") || strings.Contains(normalized, "tui phuc")
}

func goldenBagLeases() []LeaseKind {
	return []LeaseKind{LeaseAction, LeaseItem, LeaseDialog}
}

func goldenBagEvaluation(status TaskStatus, reason, block string, next time.Time) TaskEvaluation {
	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, RequiredLeases: goldenBagLeases(),
	}
}

func goldenBagStep(status TaskStatus, reason, block string, next time.Time, result string,
	retain []LeaseKind) TaskStepResult {

	pending := ""
	if status == TaskStatusWaitingReceipt {
		pending = reason
	}
	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PendingOperation: pending, Result: result,
		RetainLeases: retain,
	}
}

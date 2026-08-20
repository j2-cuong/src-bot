package botbehavior

import (
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"time"
)

type BaiHuTangController struct {
	bot      *Bot
	send     Sender
	waiting  bool
	joined   bool
	retryAt  time.Time
	callback gsscript.BaiHuTangCallback
}

func NewBaiHuTangController(bot *Bot, send Sender) *BaiHuTangController {
	return &BaiHuTangController{bot: bot, send: send}
}
func (c *BaiHuTangController) register() error {
	if c == nil || c.bot == nil || c.bot.scheduler == nil || !c.bot.config.Phase7Enabled || !c.bot.config.Phase7BHDEnabled {
		return nil
	}
	def, ok := FutureTaskDefinition(TaskIDFutureBHDRegister)
	if !ok {
		return nil
	}
	def.Dependencies = nil
	def.Priority = TaskPrioritySelfDefense + 25
	def.WatchdogTimeout = 2 * time.Minute
	return c.bot.scheduler.Register(TaskRegistration{Definition: def, Reconcile: func(ctx TaskContext) TaskEvaluation { return c.reconcile(ctx) }, Step: c.step})
}
func (c *BaiHuTangController) reconcile(ctx TaskContext) TaskEvaluation {
	if c == nil || c.bot == nil || !c.bot.config.Phase7BHDEnabled {
		return taskNotApplicable("bhd_disabled")
	}
	w, ok := c.bot.selectedActivityWindow(gsactivity.ActivityBachHoDuong)
	if !ok || !c.bot.activityOccurrenceAccepted(w) {
		return taskNotApplicable("bhd_occurrence_inactive")
	}
	if c.waiting {
		return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: "bhd_register_pending", NextEligibleAt: ctx.Now.Add(500 * time.Millisecond), Receipt: "REGISTER", PendingOperation: "bhd:register"}
	}
	if c.joined {
		return taskDone(w.OccurrenceID, "bhd_native_join_confirmed")
	}
	if !c.retryAt.IsZero() && ctx.Now.Before(c.retryAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "bhd_register_backoff", NextEligibleAt: c.retryAt}
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "bhd_server_register_required", PeriodKey: w.OccurrenceID}
}
func (c *BaiHuTangController) step(ctx TaskStepContext) TaskStepResult {
	p, err := gsscript.BuildBaiHuTangRegister()
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "bhd_packet_invalid", BlockReason: err.Error()}
	}
	if err = c.send.Send(p); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "bhd_register_send_failed", NextEligibleAt: ctx.Now.Add(2 * time.Second)}
	}
	c.waiting = true
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "bhd_register_sent", NextEligibleAt: ctx.Now.Add(500 * time.Millisecond), Receipt: "REGISTER", PendingOperation: "bhd:register"}
}
func (c *BaiHuTangController) HandleScriptCallback(e gsscript.CallbackEvent, now time.Time) bool {
	cb, matched, err := gsscript.ParseBaiHuTangCallback(e)
	if !matched {
		return false
	}
	if err != nil {
		return true
	}
	c.callback = cb
	c.waiting = false
	c.joined = cb.Status == "JOINED"
	if !c.joined {
		c.retryAt = now.Add(2 * time.Minute)
	}
	return true
}

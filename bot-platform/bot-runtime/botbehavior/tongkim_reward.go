package botbehavior

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

const tongKimRewardFenceKind = "activity.tongkim.reward"

type tongKimRewardState struct {
	run          string
	epoch        uint64
	readyAt      time.Time
	sent         bool
	uncertain    bool
	luaAutomatic bool
	fence        string
	nextInspect  time.Time
}

func (c *TongKimController) rewardPayload() string {
	return fmt.Sprintf("%s:%d", c.reward.run, c.reward.epoch)
}

// [FLOW_TK_AUTO_REWARD 2026-09-09] Lua chốt kết quả theo native run, bot chỉ
// giữ fence DB và yêu cầu xử lý tự động sau tối thiểu10s. Không đi/click NPC.
func (c *TongKimController) observeRewardCallback(callback gsscript.TongKimCallback, now time.Time) {
	if callback.RunID == "" || callback.Epoch == 0 {
		return
	}
	if c.reward.run != callback.RunID || c.reward.epoch != callback.Epoch {
		c.reward = tongKimRewardState{run: callback.RunID, epoch: callback.Epoch}
		if store := gameStateStore(); store != nil {
			for _, pending := range store.PendingOps() {
				if strings.EqualFold(pending.RoleName, c.bot.role) && pending.Kind == tongKimRewardFenceKind && pending.Payload == c.rewardPayload() {
					c.reward.fence, c.reward.uncertain = pending.DedupKey, true
					break
				}
			}
		}
	}
	if callback.Phase == "CLOSING" && c.reward.readyAt.IsZero() {
		// Lua giữ delay10s và queue tối đa2role/s/GS; Go chỉ mở fence/xếp
		// việc, không nhân đôi delay khi nhân vật vừa đổi GameServer.
		c.reward.readyAt = now
	}
	c.reward.luaAutomatic = c.reward.luaAutomatic || callback.AutomaticRewardReady || strings.HasPrefix(callback.Reason, "auto_reward_")
	if callback.Status == "REWARDED" && callback.Reason == "auto_reward_complete" ||
		callback.Status == "NO_REWARD" && !c.reward.uncertain {
		if store := gameStateStore(); store != nil && c.reward.fence != "" {
			store.CompleteOp(c.reward.fence)
		}
		c.reward.fence = ""
		c.reward.sent = true
		c.reward.uncertain = false
		return
	}
	if callback.Reason == "auto_reward_uncertain" {
		c.reward.uncertain = true
	}
	if callback.Reason == "auto_reward_match_not_finished" {
		c.reward.sent = false // Lua xác nhận chưa xếp job/chưa có side effect.
	}
	if c.reward.sent || c.reward.uncertain {
		c.reward.nextInspect = now.Add(time.Minute)
	}
}

func (c *TongKimController) reconcileReward(window gsactivity.Window, ctx TaskContext) TaskEvaluation {
	// Không gửi REWARD sang Lua cũ vốn phát ngay/đi NPC: bản mới phải
	// chứng minh có hàng đợi delay10s trước khi được nhận mutation này.
	if !c.reward.luaAutomatic {
		if ctx.Now.Before(c.reward.nextInspect) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "lua_auto_reward_version_required",
				NextEligibleAt: c.reward.nextInspect, PeriodKey: window.OccurrenceID}
		}
		c.reward.nextInspect = ctx.Now.Add(time.Minute)
		return c.readyAction(window, "tong_kim_check_auto_reward_support", "INSPECT")
	}
	if !c.reward.readyAt.IsZero() && ctx.Now.Before(c.reward.readyAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "tong_kim_reward_settle_delay",
			NextEligibleAt: c.reward.readyAt, PeriodKey: window.OccurrenceID}
	}
	if c.reward.sent || c.reward.uncertain {
		if ctx.Now.Before(c.reward.nextInspect) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "tong_kim_auto_reward_pending",
				NextEligibleAt: c.reward.nextInspect, PeriodKey: window.OccurrenceID}
		}
		return c.readyAction(window, "tong_kim_reward_inspect_only", "INSPECT")
	}
	if ctx.Now.Before(c.retryAt) {
		return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "tong_kim_reward_backoff",
			BlockReason: c.callback.Reason, NextEligibleAt: c.retryAt, PeriodKey: window.OccurrenceID}
	}
	return c.readyAction(window, "tong_kim_auto_reward_ready", "REWARD")
}

func (c *TongKimController) stepReward(ctx TaskStepContext, window gsactivity.Window, action string) (TaskStepResult, bool) {
	if action != "REWARD" {
		return TaskStepResult{}, false
	}
	if !c.reward.luaAutomatic || c.reward.readyAt.IsZero() || ctx.Now.Before(c.reward.readyAt) || c.reward.sent || c.reward.uncertain {
		next := ctx.Now.Add(time.Second)
		if c.reward.readyAt.After(next) {
			next = c.reward.readyAt
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "reward_settle_or_reconcile",
			NextEligibleAt: next}, true
	}
	store := gameStateStore()
	if store == nil {
		return TaskStepResult{Status: TaskStatusParked, BlockReason: "reward_state_store_unavailable"}, true
	}
	if c.reward.fence == "" {
		fence, err := store.BeginOp(context.Background(), c.bot.role, tongKimRewardFenceKind, c.rewardPayload())
		if err != nil {
			// Chưa gửi lệnh thưởng: retry BeginOp cùng key là idempotent.
			return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "reward_fence_reconcile_required",
				BlockReason: err.Error(), NextEligibleAt: ctx.Now.Add(time.Minute)}, true
		}
		c.reward.fence = fence
	}
	packet, err := gsscript.BuildTongKimReward(window.OccurrenceID, window.ScheduleRevision, c.authoritativeCamp())
	if err == nil {
		err = c.send.Send(packet)
	}
	if err != nil {
		if !SendThrottled(err) {
			c.reward.uncertain = true
		}
		return TaskStepResult{Status: TaskStatusCooldown, BlockReason: "reward_send_pending",
			NextEligibleAt: ctx.Now.Add(time.Second)}, true
	}
	c.reward.sent = true
	c.reward.nextInspect = ctx.Now.Add(10 * time.Second)
	c.window, c.waiting, c.waitingTask = window, "REWARD", TaskIDFutureTKReward
	c.deadline = ctx.Now.Add(tongKimSendTimeout)
	c.event("TONG_KIM_REQUEST_SENT", "action", "REWARD", "mode", "automatic_no_npc",
		"occurrence_id", window.OccurrenceID, "schedule_revision", window.ScheduleRevision, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "reward_automatic_queued",
		NextEligibleAt: ctx.Now.Add(tongKimPollInterval), PendingOperation: "tong_kim:REWARD",
		Receipt: "REWARD", PeriodKey: window.OccurrenceID}, true
}

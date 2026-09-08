package botbehavior

import (
	"fmt"
	"math"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

const (
	phase6CanaryFaction uint8  = 1
	phase6CanaryRoute   uint8  = 1
	phase6CanarySkillID uint32 = 21
)

// phase6CanaryDriver thi triển skill 21 cho canary Đao Thiếu (faction 1,
// route 1:1, cấp 10..49, đội 2..3). Đây là driver mặc định của cast engine
// dùng chung: các hoạt động khác (boss/BHD/TK/TSH/train) đăng ký driver
// riêng của chúng, và engine chỉ chọn một plan READY mỗi nhịp
// (phase6_combat.go).
type phase6CanaryDriver struct {
	bot      *Bot
	partyMax int
}

func newPhase6CanaryDriver(bot *Bot, partyMax int) *phase6CanaryDriver {
	if partyMax < 2 {
		partyMax = 3
	} else if partyMax > 3 {
		partyMax = 3
	}
	return &phase6CanaryDriver{bot: bot, partyMax: partyMax}
}

func (driver *phase6CanaryDriver) ID() string {
	return "canary"
}

func (driver *phase6CanaryDriver) Plan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	if driver.bot == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "canary_driver_unconfigured"
	}
	return driver.bot.phase6CanaryCastPlan(snapshot, now, driver.partyMax)
}

func (b *Bot) registerPhase6CastTask() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureCombatCast)
	if !ok {
		return fmt.Errorf("phase6 cast definition missing")
	}
	definition.Dependencies = []TaskID{}
	definition.Priority = 2240
	definition.RequiredSnapshots = []SnapshotKind{
		SnapshotCharacter, SnapshotWorld, SnapshotSkills, SnapshotEquipment, SnapshotTeam,
	}
	definition.RequiredLeases = []LeaseKind{LeaseAction}
	// Combat may use action gaps while an item workflow waits for its receipt;
	// scheduler leases still prevent overlap with an actual item mutation.
	definition.ConflictsWithItemWorkflow = false
	return b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6Cast,
		Step:       b.stepPhase6Cast,
		CombatLane: true,
	})
}

// phase6CastNeedsDismount cho biết đòn đánh CHỈ còn vướng đúng một thứ: nhân
// vật đang ngồi trên ngựa mà route của nó không thi triển được trên ngựa.
//
// Vì sao chốt này phải nằm ở nhánh RA ĐÒN chứ không phải ở nhánh tiến vào:
// xuống ngựa là một thao tác lên CHÍNH MÌNH tại đúng toạ độ đang đứng. Nó không
// dịch chuyển nhân vật một MPS nào, không phá đội hình, và không cần làn di
// chuyển — Mover.Dismount gửi thẳng gói s2c_itemride.
//
// Bản trước đặt nó trong stepPhase6CombatApproach, tức sau cổng tập hợp đội
// hình. Hậu quả là một vòng khoá kín: nhánh thi triển trả "combat_mounted" nên
// không đánh, nhánh tiến vào bị cổng tập hợp park nên không xuống ngựa, và
// không có gì mở được vòng đó. Đo trên log 26/08/2026: 181/844 dòng
// PK_IDLE_NO_TARGET mang block_reason=combat_mounted, và 34/35 dòng
// PK_IDLE_WITH_TARGET có mounted=true kèm movement_owner rỗng — nghĩa là không
// ai giữ làn, nhân vật rảnh hoàn toàn, và vẫn ngồi trên ngựa nhìn địch.
//
// Chỉ mở khi phase6FreshCastBlockReason đã đi qua — tức chắc chắn đang đứng yên,
// không giữ lease di chuyển, không ở vùng an toàn — nên không cắt ngang được
// hành trình nào.
// phase6DismountLogInterval tiết chế dòng COMBAT_DISMOUNT_FOR_CAST cho mỗi
// nhân vật. Một dòng/giây đủ thấy giằng co, và × 300 bot thì không lụt.
const phase6DismountLogInterval = time.Minute

func (b *Bot) phase6CastNeedsDismount(snapshot ServerSnapshot, now time.Time, reason string) bool {
	if b == nil || reason != "combat_mounted" || b.mover == nil {
		return false
	}
	if b.mover.FeetCommitted() {
		return false
	}
	// [FIX_MOUNT_THRASH 2026-09-08] KHI ĐỘI TRƯỞNG ĐANG DỜI BÃI, ĐI TRƯỚC ĐÁNH
	// SAU — KHÔNG GIẰNG CO CON NGỰA.
	//
	// Hai làn cùng đòi con ngựa theo hai hướng ngược nhau: FOLLOW_LEADER lên
	// ngựa để bám đội trưởng, còn làn ra đòn xuống ngựa để thi triển. Không
	// bên nào biết bên kia tồn tại, nên chúng đổi qua lại theo từng nhịp lịch.
	//
	// Số đo trên log 08/09/2026, cửa sổ 20:47:30-20:49:30 (chính lúc đội
	// trưởng TiêuViêm dời bãi), PT007:
	//	MỹĐỗToa   57 dòng COMBAT_DISMOUNT_FOR_CAST trong 120 giây
	//	TiểuYTiên 35 dòng, xen kẽ COMBAT_CAST_SENT và PK_IDLE_* mang
	//	          movement_owner=FOLLOW_LEADER, mounted nhảy true/false
	// và cả hai nhân vật đi kèm block_reason=self_not_stably_stationary. Đúng
	// nguyên văn báo cáo vận hành: "nửa muốn di chuyển, nửa muốn đánh NPC, dẫn
	// tới lên xuống ngựa, skill thay phiên nhau".
	//
	// Ưu tiên đúng là DI CHUYỂN: quái ở bãi cũ sẽ bị bỏ lại sau vài giây, còn
	// mất đội hình thì phải chạy bộ cả map để bắt lại. Nhường làn cho follow
	// khi nó ĐANG THẬT SỰ LÁI (giữ lease VÀ mover đang bận) — follow đứng yên
	// thì không nhường, nếu không lại thành "đứng im vì nhường một task không
	// chạy" mà FIX_TK_FOLLOW_NOT_RUNNING đã bắt được ở tongkim_movement.go.
	if b.trainingFollowInTransit(snapshot, now) {
		return false
	}
	if !snapshot.Character.MountedKnown || !snapshot.Character.Mounted {
		return false
	}
	plan, status, _ := b.phase6EngagementIntent(snapshot, now)
	return status == TaskStatusReady && plan.Target.ID != 0 && plan.RequiresDismount
}

// stepPhase6CastDismount gửi lệnh xuống ngựa rồi trả lượt. Đòn đánh đi ở nhịp
// sau, khi gói s2c_itemride đã xác nhận nhân vật đứng dưới đất.
func (b *Bot) stepPhase6CastDismount(snapshot ServerSnapshot, now time.Time) TaskStepResult {
	b.mover.DismountAndHold(now, DismountOwnerCombat, "combat_cast_mounted")
	if err := b.mover.TakeSendError(); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "combat_dismount_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(taskPollInterval)}
	}
	// [FIX_MOUNT_THRASH 2026-09-08] Dòng này TỪNG NÓI DỐI và nó đã làm lệch cả
	// một phiên chẩn đoán: nó ghi outbound=true ở MỌI lượt step, trong khi
	// Mover.Dismount có giãn cách riêng (mountRetryDelay) nên phần lớn lượt
	// không gửi gói nào. 57 dòng trong 120 giây của MỹĐỗToa vì thế đọc thành
	// "57 gói xuống ngựa", còn sự thật là 57 lượt QUYẾT ĐỊNH xuống ngựa.
	//
	// Nay: tiết chế một dòng mỗi giây cho mỗi nhân vật, và in kèm chủ sở hữu
	// làn di chuyển để lần sau nhìn một dòng là thấy ngay hai làn đang giằng
	// co con ngựa hay không.
	if b.phase6DismountLogAt.IsZero() ||
		now.Sub(b.phase6DismountLogAt) >= phase6DismountLogInterval {
		b.phase6DismountLogAt = now
		b.log.Event("COMBAT_DISMOUNT_FOR_CAST",
			"faction", snapshot.Character.Faction, "route", snapshot.Character.Route,
			"movement_owner", b.phase6MovementLeaseOwner(),
			"mover_busy", b.mover.Busy(),
			"mounted", snapshot.Character.Mounted, "decision_only", true, "outbound", false)
	}
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "combat_dismount_pending",
		BlockReason: "mounted_snapshot_pending", NextEligibleAt: now.Add(taskPollInterval)}
}

func (b *Bot) reconcilePhase6Cast(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok || b.phase6CastFSM == nil {
		return taskWaitingData("cast_state_unavailable")
	}
	if b.phase6CastFSM.TerminalPending() {
		return taskReady("cast_terminal_pending")
	}
	if attempt, pending := b.phase6CastFSM.Pending(); pending {
		return TaskEvaluation{
			Status: TaskStatusWaitingReceipt, TriggerReason: "cast_receipt_pending",
			NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
			PendingOperation: fmt.Sprintf("cast:%d", attempt.ID),
			PeriodKey:        phase6CastPeriod(attempt.Signature), Result: "outbound_pending",
		}
	}
	if reason := b.phase6FreshCastBlockReason(snapshot, context.Now); reason != "" {
		b.phase6LogPKIdle(snapshot, context.Now, "fresh_fence", reason)
		return taskParked(reason)
	}
	if b.onboardingProgressionBlocked() &&
		!b.phase6PriorityCombatOwner(context.Now) && !b.phase6ImmediateCombatTarget(snapshot, context.Now) {
		b.phase6LogPKIdle(snapshot, context.Now, "onboarding", "onboarding_active")
		return taskParked("onboarding_active")
	}
	b.preparePhase6CastCadence(snapshot.Character.CombatGeneration, context.Now)
	if context.Now.Before(b.phase6CastNextAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "cast_global_floor",
			BlockReason: "next_eligible_at", NextEligibleAt: b.phase6CastNextAt}
	}
	plan, status, reason := b.phase6CombatCastPlan(snapshot, context.Now)
	if status != TaskStatusReady {
		if b.phase6CastNeedsDismount(snapshot, context.Now, reason) {
			return taskReady("combat_dismount_for_cast_due")
		}
		// [FIX_FIGHT_STATE_DEADLOCK 2026-09-08] Đây là nhánh mà vòng khoá
		// "cờ tắt -> chiêu bị nuốt -> cách ly chữ ký -> không tới biên gửi"
		// đi qua. Xem ensureCombatFightStateWhenEngaging.
		b.ensureCombatFightStateWhenEngaging(snapshot, context.Now)
		b.phase6LogPKIdle(snapshot, context.Now, "cast_plan", reason)
		return TaskEvaluation{Status: status, TriggerReason: "combat_cast_guard", BlockReason: reason}
	}
	signature := gscombat.CastSignature{
		Generation: snapshot.Character.CombatGeneration, LauncherID: snapshot.Character.NpcID,
		SkillID: plan.SkillID, TargetNpcID: plan.Target.ID, MpsX: -1, MpsY: int32(plan.Target.ID),
	}
	if _, blocked := b.phase6CastFSM.RetryAt(signature, context.Now); blocked {
		// [FIX_CAST_QUARANTINE_SCOPE 2026-09-07] Bản sao thứ ba của cùng cái
		// cách ly, và là bản NGUY HIỂM NHẤT: applyTaskEvaluation gán thẳng
		// NextEligibleAt vào state, còn readyTasks chỉ nhận Ready/WaitingReceipt
		// nên tác vụ ra đòn bị loại khỏi làn; Reconcile thì có nhánh
		// `oldState.Status == Cooldown && now.Before(NextEligibleAt)` với THÂN
		// RỖNG, tức state được giữ nguyên và reconcile không chạy lại. Kết quả
		// là hai khoá 4 giây chồng lên nhau cho MỘT cặp chiêu-mục tiêu.
		//
		// Hẹn một nhịp lịch: state vẫn Cooldown nên nhịp này không bắn, nhưng
		// nhịp sau Reconcile chạy lại và bộ chọn đổi chiêu/mục tiêu.
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "cast_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: context.Now.Add(taskPollInterval),
			PeriodKey: phase6CastPeriod(signature)}
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "combat_cast_ready",
		PeriodKey: phase6CastPeriod(signature), Result: "state_selected"}
}

func (b *Bot) stepPhase6Cast(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok || b.phase6CastFSM == nil {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "cast_state_unavailable"}
	}
	if attempt, pending := b.phase6CastFSM.Pending(); pending {
		alive := snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeAlive &&
			!b.lifecycleBlocked
		attemptValid := b.phase6PendingCastTargetValid(snapshot, attempt)
		b.phase6CastFSM.Poll(context.Now, snapshot.Character.CombatGeneration, alive, attemptValid)
		if !b.phase6CastFSM.TerminalPending() {
			return TaskStepResult{
				Status: TaskStatusWaitingReceipt, TriggerReason: "cast_receipt_pending",
				NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
				PendingOperation: fmt.Sprintf("cast:%d", attempt.ID),
				PeriodKey:        phase6CastPeriod(attempt.Signature), Result: "outbound_pending",
				RetainLeases: []LeaseKind{LeaseAction},
			}
		}
	}
	if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
		result := b.finishPhase6CastTerminal(context.Now, terminal)
		if terminal.Kind != gscombat.CastTerminalReceipt || result.Status != TaskStatusCooldown ||
			result.NextEligibleAt.After(context.Now) {
			return result
		}
		// [FIX_COMBAT_TERMINAL_CONTINUE 2026-09-09] ACK đã giải quyết và
		// mọi hạn cũ đã tới: xét tối đa MỘT đòn mới trong cùng lượt. Phải bỏ
		// cache vì CD/cách ly/no-effect vừa đổi mà snapshot revision chưa đổi.
		b.phase6CombatPlanCache = phase6CombatPlanCache{}
	}
	if reason := b.phase6FreshCastBlockReason(snapshot, context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "combat_context_blocked",
			BlockReason: reason}
	}
	if b.onboardingProgressionBlocked() &&
		!b.phase6PriorityCombatOwner(context.Now) && !b.phase6ImmediateCombatTarget(snapshot, context.Now) {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "onboarding_active",
			BlockReason: "onboarding_owns_combat_admission"}
	}
	b.preparePhase6CastCadence(snapshot.Character.CombatGeneration, context.Now)
	if context.Now.Before(b.phase6CastNextAt) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_global_floor",
			NextEligibleAt: b.phase6CastNextAt}
	}
	plan, status, reason := b.phase6CombatCastPlan(snapshot, context.Now)
	if status != TaskStatusReady {
		if b.phase6CastNeedsDismount(snapshot, context.Now, reason) {
			return b.stepPhase6CastDismount(snapshot, context.Now)
		}
		// [FIX_FIGHT_STATE_DEADLOCK 2026-09-08] Bản sao thứ hai của cùng lối
		// thoát: step cũng phải mở được vòng khoá, vì reconcile có thể trả
		// Cooldown (một trạng thái ỔN ĐỊNH) mà không gọi lại chính nó.
		b.ensureCombatFightStateWhenEngaging(snapshot, context.Now)
		// [FLOW_LOG 2026-09-05] Đang MUỐN đánh mà bị chặn: lý do đưa vào log
		// flow (throttle 5s) để debug "thấy mà sao không đánh". Riêng
		// NotApplicable+no_driver là idle thuần (không có gì quanh bot) — bỏ
		// để không nhấn chìm tín hiệu thật.
		b.flowLogScanBlocked(context.Now, status, reason)
		return TaskStepResult{Status: status, TriggerReason: "combat_cast_guard", BlockReason: reason}
	}
	// [FLOW_LOG 2026-09-05] Kế hoạch chiêu đã Ready: log mốc NHẮM MỤC TIÊU MỚI
	// kèm seen_to_engage_ms (quét thấy → quyết định đánh mất bao lâu).
	b.flowLogScanEngage(snapshot, plan, context.Now)
	// Recheck at the mutation boundary. A higher-priority movement/survival task
	// may have changed ownership after reconcile selected this cast task.
	if reason := b.phase6FreshCastBlockReason(snapshot, context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "combat_pre_send_blocked",
			BlockReason: reason}
	}
	// [FIX_COMBAT_FIGHT_STATE 2026-09-05] ĐÚNG BIÊN GỬI, không sớm hơn một dòng
	// nào.
	//
	// Tới đây kế hoạch chiêu ĐÃ Ready (mục tiêu hợp lệ, trong tầm, hết hồi
	// chiêu, không ở khu an toàn) và cổng ra đòn vừa được kiểm lại lần hai. Đây
	// là điểm duy nhất trong cả bộ mã mà câu "một đòn sắp được gửi đi" là chắc
	// chắn đúng.
	//
	// Vì sao không đặt trong phase6FreshCastBlockReason: hàm đó còn được gọi ở
	// hai chỗ khác và chạy TRƯỚC khi dựng kế hoạch, nên nó mở cả trong những
	// lượt rốt cuộc không bắn gì (không có mục tiêu, đang trong khu an toàn,
	// chưa hết hồi chiêu). Đặt ở đó là trả tiền gói cho những lượt không có đòn
	// nào — đúng cái bẫy nhân-với-300 của CLAUDE.md §4.
	//
	// Xem ensureCombatFightState: luật engine knpc.cpp:2666, và số đo 85,2%
	// vào đòn khi cờ đã bật so với 60,4% khi bot chưa biết cờ.
	b.ensureCombatFightState(context.Now)
	// [FIX_CAST_FIGHT_ACK 2026-09-09] DoSkill của CLIENT (knpc.cpp:2762)
	// kiểm cờ trước SendClientCmdSkill. Gửi yêu cầu bật không phải bằng chứng
	// đã bật: chờ sync khi biết chắc cờ tắt, không tạo cast/timeout/cách ly.
	// Đường ensure nằm TRƯỚC cổng này để việc chờ không tự khóa lối mở cờ.
	if self, known := b.world.Self(); known && self.HasFightMode && !self.FightMode {
		b.phase6LogPKIdle(snapshot, context.Now, "fight_state", "fight_mode_off")
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "combat_fight_state_pending", BlockReason: "fight_mode_off",
			NextEligibleAt: context.Now.Add(taskPollInterval)}
	}
	signature := gscombat.CastSignature{
		Generation: snapshot.Character.CombatGeneration, LauncherID: snapshot.Character.NpcID,
		SkillID: plan.SkillID, TargetNpcID: plan.Target.ID, MpsX: -1, MpsY: int32(plan.Target.ID),
	}
	if _, blocked := b.phase6CastFSM.RetryAt(signature, context.Now); blocked {
		// [FIX_CAST_QUARANTINE_SCOPE 2026-09-07] Lưới đỡ cuối, KHÔNG phải cổng
		// nghỉ. Bộ chọn đã bỏ qua chữ ký bị cách ly (xem phase6RotationPlan);
		// tới được đây nghĩa là một driver khác dựng đúng chữ ký đó. Hẹn lại
		// đúng MỘT nhịp lịch để nhịp sau bộ chọn đổi chiêu/mục tiêu — hẹn tới
		// lúc hết cách ly là park cả làn ra đòn 4 giây cho một cặp chiêu-mục
		// tiêu duy nhất.
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: context.Now.Add(taskPollInterval),
			PeriodKey: phase6CastPeriod(signature)}
	}
	// Claim the fleet slot only after all local signature fences pass. A late
	// receipt quarantine must not enqueue a bot and then leave a stale waiter.
	if !b.phase6EngagedAllowed(context.Now) {
		// EngagedQuota: một thao tác chiến đấu tại một thời điểm — buff đang
		// treo thì không khởi động cast mới (spec 09 §3.6).
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "engaged_quota_buff_inflight",
			NextEligibleAt: context.Now.Add(taskPollInterval)}
	}
	timeout := b.config.CombatCastTimeout
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	attempt, err := b.phase6CastFSM.Begin(signature, len(plan.Packet), context.Now, context.Now.Add(timeout))
	if err != nil {
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_reserve_failed",
			BlockReason: err.Error(), Result: "failed_safe"}
	}
	if b.send == nil {
		b.phase6CastFSM.CancelUnsent(attempt.ID)
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "cast_sender_unavailable"}
	}
	if err := b.send.Send(plan.Packet); err != nil {
		if throttle, matched := AsCombatCostThrottle(err); matched {
			retryAt := b.phase6CostThrottleRetryAt(int32(plan.SkillID), throttle.RetryAt, context.Now)
			b.phase6RotationDeferSkill(int32(plan.SkillID), retryAt)
			b.phase6CastFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			b.log.Debug("COMBAT_CAST_COST_THROTTLED",
				"skill_id", plan.SkillID, "work_units", throttle.WorkUnits,
				"schedule_units", throttle.ScheduleUnits, "scope", throttle.Scope,
				"budget_retry_at", throttle.RetryAt.UTC().Format(time.RFC3339Nano),
				"bot_retry_at", retryAt.UTC().Format(time.RFC3339Nano), "outbound", false)
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_cost_throttled",
				// [FIX_COST_FALLBACK_SCOPE 2026-09-09] Hạn chỉ thuộc chiêu bị
				// chặn; nhịp kế phải được thử chiêu khác thay vì ngủ cả nhân vật.
				BlockReason: "gs_combat_cost_budget", NextEligibleAt: context.Now.Add(combatDecisionInterval),
				PeriodKey: phase6CastPeriod(signature), Result: "skill_deferred_fallback"}
		}
		if SendThrottled(err) {
			b.phase6CastFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_send_throttled",
				BlockReason: "packet_circuit_breaker", NextEligibleAt: b.phase6ThrottleRetryAt(context.Now),
				PeriodKey: phase6CastPeriod(signature), Result: "not_sent_retry"}
		}
		failedAt := time.Now()
		if !b.phase6CastFSM.MarkSendUncertain(attempt.ID, failedAt) {
			if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
				return b.finishPhase6CastTerminal(failedAt, terminal)
			}
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_send_uncertain_untracked",
				BlockReason: err.Error(), Result: "failed_safe"}
		}
		terminal, exists := b.phase6CastFSM.TakeTerminal()
		if !exists {
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_send_uncertain_terminal_lost",
				BlockReason: err.Error(), Result: "failed_safe"}
		}
		result := b.finishPhase6CastTerminal(failedAt, terminal)
		result.Status = TaskStatusFailedRetryable
		result.TriggerReason = "cast_send_uncertain"
		result.BlockReason = err.Error()
		result.Result = "transport_result_unknown"
		return result
	}
	sentAt := time.Now()
	updated, marked := b.phase6CastFSM.MarkSent(attempt.ID, sentAt, sentAt.Add(timeout))
	if !marked {
		if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
			return b.finishPhase6CastTerminal(sentAt, terminal)
		}
		b.phase6CastFSM.Abort(sentAt, "sent_attempt_tracking_lost")
		if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
			return b.finishPhase6CastTerminal(sentAt, terminal)
		}
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_tracking_lost",
			BlockReason: "packet_sent_without_trackable_attempt", Result: "failed_safe"}
	}
	attempt = updated
	// [FIX_COOLDOWN_ON_SEND 2026-09-07] ĐỒNG HỒ HỒI CHIÊU KHỞI ĐỘNG TỪ LÚC GỬI,
	// không phải từ lúc nhận gói 93.
	//
	// Bản trước chỉ ghi hồi chiêu ở nhánh CastTerminalReceipt. Mất gói 93 ⇒
	// KHÔNG ghi gì ⇒ chiêu lập tức "sẵn sàng" trở lại ⇒ bot bắn lại khi server
	// vẫn còn khoá ⇒ __CheckCDTime của server hỏng ⇒ IM LẶNG bỏ (macro
	// __PROCESS_USESKL_FAILED__ bản _SERVER không gửi gì) ⇒ bot timeout tiếp ⇒
	// vòng lặp tự nuôi nó.
	//
	// Đo trên log 07/09/2026, ShangTsung, Phách Địa Thế (198): bảng khai
	// skill_mintimepercast_v = {18*10} tức 180 khung = ĐÚNG 10 giây ở MỌI cấp,
	// nhưng bot bắn lại sau 6,7 s — 3,3 giây SỚM hơn khoá của server — và ba
	// trong bốn lượt đó kết thúc bằng receipt_timeout:
	//
	//	00:47:14.401 SENT 198 -> 00:47:17.068 TIMEOUT
	//	00:47:21.070 SENT 198 (+6,7 s, còn trong khoá 10 s của server)
	//	00:47:28.185 SENT 198 -> 00:47:30.851 TIMEOUT
	//	00:47:35.069 SENT 198 -> 00:47:35.288 RECEIPT  (đã quá 10 s kể từ 14.401)
	//
	// Nhịp 6,7 s đó KHÔNG phải hồi chiêu mà là 4 s cách ly + 2,66 s chờ timeout.
	// Gỡ cách ly (FIX_CAST_QUARANTINE_SCOPE) làm bot bắn lại sau ~2,7 s, tức
	// SÂU HƠN vào vùng khoá — nếu không có sửa này thì bản vá kia làm lỗi nặng
	// thêm chứ không nhẹ đi.
	//
	// Engine làm đúng như dòng dưới, ở CẢ hai phía: KNpc::DoSkill gọi
	// SetNextCastTime(m_ActiveSkillID, dwCurrentTime, GetDelayPerCast(m_bRideHorse))
	// ngay tại lúc phóng chiêu (knpc.cpp:3126-3131), và bản client chạy đúng
	// dòng đó kể cả khi phóng hỏng.
	//
	// Lệch về phía an toàn: nếu server đã bỏ gói này thì server KHÔNG đặt khoá,
	// còn bot thì có — bot chờ lâu hơn cần một nhịp, không bao giờ sinh CDERR.
	// Nhánh CastTerminalReceipt vẫn ghi đè bằng mốc biên nhận (sát đồng hồ
	// server hơn) nên đường thành công không bị chậm đi.
	b.phase6RotationMarkCooldown(int32(attempt.Signature.SkillID), sentAt)
	// [FLOW_SCAN_NO_EFFECT 2026-09-05] Đòn vừa chắc chắn RỜI NÒNG: ghi witness
	// máu của mục tiêu. Đủ 5 đòn mà máu không nhích -> cấm mục tiêu 15s để bộ
	// chọn chuyển đối thủ khác ngay nhịp sau (luật vận hành luồng quét).
	b.notePhase6CastEffect(attempt.Signature.TargetNpcID, context.Now)
	// in_range_latency_ms là nửa sau của phép đo Task 1: khoảng cách từ mốc
	// COMBAT_TARGET_IN_RANGE tới gói chiêu này. Chỉ ghi khi mốc thuộc ĐÚNG mục
	// tiêu vừa bắn — mốc lệch mục tiêu thì bỏ mẫu, không suy đoán.
	inRangeLatencyMS := int64(-1)
	if latency, ok := b.phase6TargetInRangeLatency(attempt.Signature.TargetNpcID, sentAt); ok {
		inRangeLatencyMS = latency.Milliseconds()
	}
	b.log.Event("COMBAT_CAST_SENT", append([]any{
		"attempt_id", attempt.ID, "driver", plan.Driver,
		"skill_id", plan.SkillID, "skill_level", plan.SkillLevel,
		"target_npc_id", attempt.Signature.TargetNpcID, "combat_generation", attempt.Signature.Generation,
		"range_mps", plan.RangeMPS, "distance_sq", phase6DistanceSquared(snapshot.Character.Position, plan.Target.Position),
		"in_range_latency_ms", inRangeLatencyMS,
		// [FIX_SIGHTING_LATENCY 2026-09-04] NỬA ĐẦU của độ trễ ra đòn.
		//
		// in_range_latency_ms chỉ đo từ lúc mục tiêu VÀO TẦM CHIÊU tới lúc bắn.
		// Nó không trả lời được "từ lúc quét thấy npc, bao lâu thì phản ứng" —
		// mà phần lớn thời gian chết nằm đúng ở nửa đầu đó: nhận ra, chọn, tiến
		// vào tầm. sighted_ms lấy mốc FirstObservedAt của chính thực thể, tức
		// lần đầu nó xuất hiện trong bảng thế giới của bot.
		//
		// last_sync_ms đi kèm để phân biệt "phản ứng chậm" với "quan sát cũ":
		// server đồng bộ npc theo vòng region nên một mục tiêu có thể đã cũ
		// vài giây ngay lúc bot quyết định.
		"target_sighted_ms", ageMilliseconds(context.Now, plan.Target.FirstObservedAt),
		"target_last_sync_ms", ageMilliseconds(context.Now, plan.Target.ObservedAt),
		// [FIX_WORLD_SCAN_TRACE 2026-09-04] Trạng thái PK của CHÍNH bot và của
		// mục tiêu tại đúng lượt gửi. in_range_latency_ms trả lời "bao lâu thì
		// ra chiêu"; hai bộ cột này trả lời "lúc ra chiêu thì hai bên đang ở
		// trạng thái nào" — fnEnemy đòi cờ ở CẢ HAI bên (knpcrelation.cpp:275)
		// nên thiếu vế mục tiêu là thiếu một nửa câu trả lời.
		"target_pk", phase6EntityPKMode(plan.Target),
		"target_fight", phase6EntityFightMode(plan.Target),
		"target_camp", plan.Target.CurrentCamp,
		"target_prot", plan.Target.Protected,
		"target_kind", plan.Target.Kind,
		"target_life", plan.Target.LifePermille,
		// [FIX_CAST_MANA_GATE 2026-09-07] Nội lực CỦA CHÍNH BOT tại đúng lượt
		// gửi, cộng chi phí bảng của chiêu này. Không có cặp số đó thì "server
		// nuốt gói" và "bot bắn lúc cạn nội lực" là cùng một dòng
		// receipt_timeout — đúng chỗ đã làm một phiên kết luận nhầm.
		"self_mana", phase6SelfMana(b.world),
		"self_mana_max", phase6SelfManaMax(b.world),
		"skill_cost", phase6SkillCost(int32(plan.SkillID), plan.SkillLevel),
		"anti_bot_key_zero", true, "outbound", true}, pkTraceFields(b.world)...)...)
	b.pkTraceNoteCast(attempt.Signature.TargetNpcID, attempt.Signature.SkillID, sentAt)
	b.logFirstReaction(plan, inRangeLatencyMS, context.Now)
	return TaskStepResult{
		Status: TaskStatusWaitingReceipt, TriggerReason: "cast_packet_sent",
		NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
		PendingOperation: fmt.Sprintf("cast:%d", attempt.ID),
		PeriodKey:        phase6CastPeriod(signature), Result: "outbound_pending",
		RetainLeases: []LeaseKind{LeaseAction},
	}
}

func (b *Bot) phase6PendingCastTargetValid(snapshot ServerSnapshot, attempt gscombat.CastAttempt) bool {
	character := snapshot.Character
	if character.NpcID != 0 && character.NpcID != attempt.Signature.LauncherID {
		return false
	}
	if b == nil || b.world == nil {
		return true
	}
	target, known := b.world.Entity(attempt.Signature.TargetNpcID)
	if !known {
		// The target was authoritative when the packet was built. Its removal from
		// the current generation is authoritative invalidation, not a reason to
		// rerun the pre-send selection guards.
		return false
	}
	if target.Generation != attempt.Signature.Generation {
		return false
	}
	// Revive skill 110 intentionally targets a dead ally. A generic combat
	// target guard must not abort that pending cast merely because the target's
	// life is still zero while the server processes it.
	if attempt.Signature.SkillID == uint32(phase6EmeiReviveSkillID) {
		return true
	}
	return !target.Dead && (!target.HasVitals || target.CurrentLife > 0)
}

func (b *Bot) finishPhase6CastTerminal(now time.Time, terminal gscombat.CastTerminal) TaskStepResult {
	// Nhả suất EngagedQuota NGAY khi đòn này có kết quả.
	//
	// Suất phải nghĩa là "một gói cast đang bay", không phải "bot đang ở chế độ
	// đánh nhau". Bản cũ chỉ nhả ở các nhánh lỗi, nên một bot cast thành công
	// giữ suất tới hết phase6EngagedQuantum (15 giây) dù đòn đã xong sau vài
	// trăm mili giây. Với trần 60 suất, cả hạm đội chỉ xoay được ~4 lượt/giây;
	// 500 bot thì mỗi con tới lượt hơn hai phút một lần.
	//
	// Nhả ở đây đưa thời gian giữ suất về đúng một vòng biên nhận, nên cùng trần
	// 60 vẫn phục vụ được vài trăm lượt cast mỗi giây. Trần gói tin và ngân sách
	// chi phí của GameServer (packet_limiter, AsCombatCostThrottle) mới là chỗ
	// ghìm tốc độ thật, và cả hai vẫn nguyên.
	b.releasePhase6Engaged()
	next := now
	status := TaskStatusCooldown
	trigger := "cast_receipt_confirmed"
	result := "authoritative_receipt"
	level := "summary"
	// [FIX_CAST_QUARANTINE_SCOPE 2026-09-07] CÁCH LY CHỮ KÝ KHÔNG ĐƯỢC KHOÁ CẢ
	// NHÂN VẬT.
	//
	// Bản trước lấy mốc cách ly của MỘT chữ ký (generation+chiêu+mục tiêu) rồi
	// gán vào phase6CastNextAt — cổng CHUNG của toàn bộ làn ra đòn. Hậu quả:
	// một đòn không nhận được biên nhận là bot ngồi im 4 giây, KHÔNG đánh được
	// bất kỳ chiêu nào vào bất kỳ ai.
	//
	// Đo trên log 07/09/2026 (34 phút, 9.479 đòn): 1.211 đòn kết thúc
	// ABORTED/target_invalid (12,8% — mục tiêu chết giữa lúc cast, chuyện xảy ra
	// liên tục khi cả PT tập trung hoả lực) và 326 đòn TIMEOUT/receipt_timeout.
	// Mỗi lần như vậy khoá 4 giây, đúng bằng CombatCastQuarantine. Chuỗi của
	// ShangTsung là bằng chứng trực tiếp:
	//
	//	00:47:28.185 CAST_SENT   attempt=3 skill=198 target=7456
	//	00:47:30.851 TERMINAL    TIMEOUT receipt_timeout      (2,67 s chờ)
	//	00:47:35.069 CAST_SENT   attempt=4 skill=198 target=7443  (+4,218 s)
	//
	// và lặp lại y hệt ở 00:47:17→00:47:21 (+4,002 s), 00:47:51→00:47:56
	// (+4,234 s). Đây chính là "npc đứng ngay chân mà 2–5 giây sau mới đánh", và
	// cũng là lý do phản kháng (self_defense) nhanh hơn hẳn: đường tự vệ không
	// đi qua cổng này.
	//
	// Cách ly VẪN NGUYÊN, chỉ đúng phạm vi của nó — một chữ ký dây:
	//   - CastFSM.Begin từ chối chữ ký đang bị cách ly;
	//   - stepPhase6Cast kiểm RetryAt ngay trước khi dựng gói và trả
	//     cast_signature_quarantined.
	// Hai cổng đó đủ để một biên nhận đến muộn không bị gán nhầm cho đòn mới,
	// mà không bắt cả nhân vật ngừng đánh.
	switch terminal.Kind {
	case gscombat.CastTerminalReceipt:
		// Gói 93 xác nhận cast — mốc khởi động đồng hồ hồi chiêu cục bộ
		// (spec 05 §2.2).
		b.phase6RotationMarkCooldown(int32(terminal.Attempt.Signature.SkillID), now)
		// [FIX_CAST_SILENT_DROP 2026-09-05] Server đã nhận đòn vào mục tiêu
		// này, nên chuỗi im lặng đứt tại đây. Xem phase6ClearCastTimeouts.
		b.phase6ClearCastTimeouts(terminal.Attempt.Signature.TargetNpcID)
		// Sàn nhịp là cổng CHUNG duy nhất còn lại ở đây, và nó là số của chính
		// bot (CombatCastFloor), không phải mốc cách ly của một chữ ký.
		if floorAt := b.phase6CastFloorFrom(terminal.Attempt.SentAt, now); floorAt.After(next) {
			next = floorAt
		}
	case gscombat.CastTerminalFailure:
		trigger = "cast_rejected"
		result = "authoritative_failure"
		level = "error"
		// SÀN NHỊP ÁP CHO CẢ ĐÒN BỊ TỪ CHỐI, không riêng đòn thành công.
		//
		// castFloorDuration là "khoảng cách tối thiểu giữa hai lần THI TRIỂN".
		// Một đòn bị server từ chối vẫn là một lần thi triển: gói đã đi, GS đã
		// xử lý, chi phí đã trả. Bản trước chỉ áp sàn ở nhánh biên nhận, nên
		// nhánh này để next = now.
		//
		// Chỗ đó vô hại chừng nào CDERR còn tự cộng một giây vào đồng hồ hồi
		// chiêu. Bỏ lớp bịa đó đi thì nó lộ ra, và cộng với làn chiến đấu chạy
		// MỖI NHỊP, nó thành vòng gửi lại chặt: bảng ghi chiêu không có hồi
		// chiêu -> xoá mốc -> đủ điều kiện ngay -> bắn -> server trả CDERR ->
		// lặp lại trong cùng một giây.
		//
		// Sàn chung đóng vòng đó mà không phải bịa thêm hằng số nào: nó là số
		// của chính bot (CombatCastFloor, tối thiểu phase6CastFloorMin), đo từ
		// lúc GỬI nên đòn bị từ chối nhanh vẫn còn lại gần trọn sàn.
		if floorAt := b.phase6CastFloorFrom(terminal.Attempt.SentAt, now); floorAt.After(next) {
			next = floorAt
		}
		skillID := int32(terminal.Attempt.Signature.SkillID)
		if terminal.Failure == gscombat.SkillFailureNoTarget || terminal.Failure == gscombat.SkillFailureTarget {
			// Server đã chứng minh mục tiêu không đánh được (spec 04 §2.1):
			// loại nó 30 giây để khỏi lãng phí lần cast kế tiếp.
			b.phase6BanTarget(terminal.Attempt.Signature.TargetNpcID, now)
		}
		if terminal.Failure == gscombat.SkillFailureCooldown {
			// Ghi lại hồi chiêu TỪ BẢNG, đúng như client làm khi phóng chiêu
			// hỏng (knpc.cpp:3131 gọi SetNextCastTime với GetDelayPerCast trên
			// chính nhánh thất bại). KHÔNG cộng biên an toàn: bản cũ cộng 1 giây
			// mỗi lần CDERR và mốc chỉ nới ra chứ không co lại, nên một lần lệch
			// đồng hồ làm chiêu đó chậm mãi tới hết phiên.
			//
			// CDERR là câu trả lời ĐÚNG của server, nghĩa là bot bắn sớm. Đường
			// sửa là làm đúng bảng số, không phải đắp thêm biên — nên số dòng
			// COMBAT_CAST_TERMINAL failure=Cooldown chính là thước đo bảng số có
			// khớp hay không.
			b.phase6RotationMarkCooldown(skillID, now)
		}
		// A server rejection belongs to this skill/target, not to the whole
		// character. Defer only the rejected rule so lower-priority filler skills
		// remain eligible on the next scheduler pass.
		switch terminal.Failure {
		case gscombat.SkillFailureNoMana, gscombat.SkillFailureAnger,
			gscombat.SkillFailureFightState, gscombat.SkillFailureDomain,
			gscombat.SkillFailureRideState, gscombat.SkillFailureForbidden,
			gscombat.SkillFailureNoSteal, gscombat.SkillFailurePKValue:
			b.phase6RotationDeferSkill(skillID, now.Add(3*time.Second))
		case gscombat.SkillFailureNoSkill, gscombat.SkillFailureNotLearned,
			gscombat.SkillFailureFaction, gscombat.SkillFailureRoute,
			gscombat.SkillFailureWeapon:
			b.phase6RotationDeferSkill(skillID, now.Add(30*time.Second))
		case gscombat.SkillFailureRadius, gscombat.SkillFailureMovementForbidden:
			b.phase6RotationDeferSkill(skillID, now.Add(taskPollInterval))
		case gscombat.SkillFailureNone:
			// Transport uncertainty has a signature quarantine from CastFSM. Keep a
			// small global delay only when no authoritative failure class exists.
			if terminal.Reason != "send_result_uncertain" {
				next = now.Add(3 * time.Second)
			}
		}
	case gscombat.CastTerminalTimeout:
		trigger = "cast_receipt_timeout"
		result = "timeout_not_success"
		level = "error"
		// [FIX_CAST_SILENT_DROP 2026-09-05] IM LẶNG CŨNG LÀ MỘT CÂU TRẢ LỜI.
		//
		// Nhánh này trước đây không làm gì cả: không hoãn chiêu, không bỏ mục
		// tiêu, không lùi nhịp. Nên khi server nuốt gói (bốn nhánh im lặng của
		// engine, liệt kê ở phase6CastSilentDropLimit), bộ chọn mục tiêu chọn
		// lại ĐÚNG con đó ở nhịp sau và vòng lặp không có đáy.
		//
		// Đây đúng cái bẫy CLAUDE.md §5.6: đừng đo "đã quá bao lâu", hãy đo
		// "không có tiến triển". Bộ đếm dưới đây đo đúng thứ đó — số lượt liên
		// tiếp không nhận được hồi báo cho CÙNG một mục tiêu — và nó tự xoá
		// ngay khi có một đòn được nhận.
		if b.phase6NoteCastTimeout(terminal.Attempt.Signature.TargetNpcID, now) {
			result = "timeout_target_banned"
			// Mục tiêu vừa bị loại thì đừng đợi hết nhịp lùi mới chọn lại: cả
			// quãng đó là quãng đứng nhìn địch.
			next = now
		}
	case gscombat.CastTerminalAborted:
		trigger = "cast_aborted"
		result = "invalidated"
		level = "error"
	}
	b.phase6CastNextAt = next
	b.pkTraceNoteTerminal(terminal.Attempt.Signature.TargetNpcID, string(terminal.Kind))
	fields := []any{
		"attempt_id", terminal.Attempt.ID,
		"skill_id", terminal.Attempt.Signature.SkillID,
		"target_npc_id", terminal.Attempt.Signature.TargetNpcID,
		"combat_generation", terminal.Attempt.Signature.Generation,
		"terminal", terminal.Kind,
		"reason", terminal.Reason,
		"failure", terminal.Failure,
		"outbound", true,
	}
	// [FIX_PK_TRACE 2026-09-04] Trạng thái PK tại ĐÚNG lượt ra đòn.
	//
	// Đây là cặp số quyết định của cả cuộc điều tra: receipt_timeout với
	// failure=0 là dấu hiệu server NUỐT gói trong im lặng, mà nhánh nuốt im
	// lặng duy nhất trên đường ra chiêu là knpc.cpp:2666 DoSkill —
	// `!m_FightMode && !spSkill->PeaceCanUse()` return thẳng, không phát
	// s2c_skillcast và cũng không gửi mã lỗi (macro bản _SERVER,
	// kfightskillsetting.h:26-33). Có fight_mode trên cùng dòng thì kiểm được
	// giả thuyết đó bằng số thay vì bằng suy luận.
	//
	// Không thêm dòng log mới: chỉ thêm cột vào dòng đã có, nên khối lượng log
	// không đổi (CLAUDE.md §4).
	fields = append(fields, pkTraceFields(b.world)...)
	if level == "error" {
		b.log.Error("COMBAT_CAST_TERMINAL", fields...)
	} else {
		b.log.Event("COMBAT_CAST_TERMINAL", fields...)
	}
	return TaskStepResult{Status: status, TriggerReason: trigger, NextEligibleAt: next,
		PeriodKey: phase6CastPeriod(terminal.Attempt.Signature), Result: result,
		Receipt: string(terminal.Kind)}
}

func (b *Bot) phase6CanaryCastPlan(snapshot ServerSnapshot, now time.Time, partyMax int) (Phase6CastPlan, TaskStatus, string) {
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction != phase6CanaryFaction || character.Route != phase6CanaryRoute {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "canary_route_state_mismatch"
	}
	if !character.LevelKnown || character.Level < 10 || character.Level > 49 {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "canary_level_band_mismatch"
	}
	if !character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked ||
		character.CombatGeneration == 0 {
		return Phase6CastPlan{}, TaskStatusParked, "combat_lifecycle_blocked"
	}
	if !character.PositionKnown || !b.phase6SelfAtRest(snapshot, now) {
		return Phase6CastPlan{}, TaskStatusWaitingData, "self_not_stably_stationary"
	}
	if !character.SafeZoneKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "safe_zone_unknown"
	}
	if character.SafeZone {
		return Phase6CastPlan{}, TaskStatusParked, "safe_zone"
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() {
		return Phase6CastPlan{}, TaskStatusWaitingData, "skill_snapshot_unknown"
	}
	skillLevel, skillReady := phase6CanarySkillReady(snapshot)
	if !skillReady {
		return Phase6CastPlan{}, TaskStatusWaitingData, "canary_skill_not_authoritatively_ready"
	}
	rule, profile, verified := phase6CanarySkillDefinition(character.Level)
	if !verified {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "canary_skill_definition_invalid"
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	if !weaponKnown || int16(weaponCategory) != profile.WeaponLimit {
		return Phase6CastPlan{}, TaskStatusWaitingData, "canary_weapon_state_mismatch"
	}
	if !snapshot.Organization.Team.Meta.Known {
		return Phase6CastPlan{}, TaskStatusWaitingData, "party_snapshot_unknown"
	}
	partySize := phase6AuthoritativePartySize(snapshot)
	if !snapshot.Organization.Team.InTeam || partySize < 2 || partySize > partyMax {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "canary_party_size_mismatch"
	}
	registrySnapshot, member, partyKnown := b.observePhase6Party(snapshot, now)
	if !partyKnown || !registrySnapshot.HasOwner || !registrySnapshot.HasTarget ||
		member.PlayerID == 0 || !registrySnapshot.Target.ValidAt(now) {
		return Phase6CastPlan{}, TaskStatusWaitingData, "shared_target_lease_unavailable"
	}
	if !b.phase6TargetLeaseValid(snapshot, registrySnapshot.Target, now) {
		return Phase6CastPlan{}, TaskStatusWaitingData, "shared_target_invalid"
	}
	targetID := registrySnapshot.Target.TargetNpcID
	if targetID == 0 || targetID > math.MaxInt32 {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "target_id_out_of_wire_range"
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.ID != character.NpcID || self.PlayerID != character.RoleID ||
		self.Generation != character.CombatGeneration {
		return Phase6CastPlan{}, TaskStatusWaitingData, "self_identity_fence_failed"
	}
	target, targetKnown := b.world.Entity(targetID)
	if !targetKnown || target.Generation != character.CombatGeneration {
		return Phase6CastPlan{}, TaskStatusWaitingData, "target_position_unknown"
	}
	rangeMPS := uint32(rule.AttackRadiusMPS)
	if rangeMPS == 0 || rangeMPS > phase6SafeCastMax {
		rangeMPS = phase6SafeCastMax
	}
	if !phase6WithinRange(character.Position, target.Position, rangeMPS) {
		return Phase6CastPlan{}, TaskStatusParked, "target_out_of_canary_range"
	}
	packet := gscombat.BuildCast(gscombat.CastRequest{
		AntiBotKey: 0, MpsY: int32(targetID), SkillID: int32(phase6CanarySkillID), MpsX: -1,
	})
	return Phase6CastPlan{
		Driver: "canary", SkillID: phase6CanarySkillID, SkillLevel: skillLevel,
		RangeMPS: rangeMPS, Target: target, Packet: packet,
	}, TaskStatusReady, ""
}

func phase6CanarySkillDefinition(level uint8) (gsfightplan.RotationRule, gsfightplan.SkillProfile, bool) {
	data := gsfightplan.Canonical()
	profile, ok := data.Profile(int32(phase6CanarySkillID))
	if !ok || !profile.IsDamage || profile.IsAura || profile.TargetOnly || profile.IgnoreDistance ||
		profile.WeaponLimit == 0 || profile.HorseLimit != 0 || profile.PeaceCanUse {
		return gsfightplan.RotationRule{}, gsfightplan.SkillProfile{}, false
	}
	for _, rule := range data.Rotations {
		if rule.RouteKey != "1:1" || rule.SkillID != int32(phase6CanarySkillID) ||
			rule.Action != gsfightplan.ActionPrimaryAttack || rule.TargetMode != gsfightplan.TargetEnemy ||
			level < rule.MinLevel || rule.MaxLevel != 0 && level > rule.MaxLevel {
			continue
		}
		return rule, profile, true
	}
	return gsfightplan.RotationRule{}, gsfightplan.SkillProfile{}, false
}

func phase6CanarySkillReady(snapshot ServerSnapshot) (int32, bool) {
	if !snapshot.Skills.AllForbiddenKnown || snapshot.Skills.AllForbidden != 0 {
		return 0, false
	}
	for _, skill := range snapshot.Skills.Skills {
		if skill.SkillID != int32(phase6CanarySkillID) {
			continue
		}
		return skill.Level, skill.HasLevel && skill.Level > 0 && skill.HasForbidden && skill.Forbidden == 0
	}
	return 0, false
}

func phase6WeaponCategory(snapshot ServerSnapshot) (uint8, bool) {
	if !snapshot.Equipment.Meta.Known {
		return 0, false
	}
	for _, worn := range snapshot.Equipment.Worn {
		if worn.Slot != gsitem.SlotWeapon || worn.Broken {
			continue
		}
		requirement, known := gsequip.Lookup(worn.Item.Template.Genre, worn.Item.Template.Detail,
			worn.Item.Template.Particular, worn.Item.Template.Level)
		if !known || requirement.WeaponCategory == 0 {
			return 0, false
		}
		return requirement.WeaponCategory, true
	}
	return 11, true
}

func phase6AuthoritativePartySize(snapshot ServerSnapshot) int {
	seen := make(map[uint32]struct{}, len(snapshot.Organization.Team.Members)+1)
	if snapshot.Character.RoleIDKnown && snapshot.Character.RoleID != 0 {
		seen[snapshot.Character.RoleID] = struct{}{}
	}
	for _, member := range snapshot.Organization.Team.Members {
		if member.PlayerID != 0 && member.Online {
			seen[member.PlayerID] = struct{}{}
		}
	}
	return len(seen)
}

func phase6DoingAtRest(doing uint8) bool {
	return doing == 0 || doing == 1 || doing == 8 || doing == 11
}

// phase6CellFloor lượng tử hoá một toạ độ MPS về GỐC Ô (bội của 32 MPS,
// defLOGIC_CELL_WIDTH — ksubworld.h:19).
//
// VÌ SAO PHẢI LƯỢNG TỬ HOÁ: kiểm tầm của engine đo bằng khoảng cách giữa các
// Ô, không phải MPS chính xác — CanCastOutSkill nhắm npc gọi
// GetDistanceBaseCellCenter (knpcskill.cpp:544 → knpcmgr.cpp:607-655), tính
// HIỆU CHỈ SỐ cell nhân 32, tức phần lẻ trong ô bị VỨT. Client tự kiểm trước
// khi gửi cũng đi qua đúng hàm đó (KNpc::DoSkill — knpc.cpp:2776), nên thước
// "có bắn tới được không" của cả engine lẫn client là thước tâm-ô. Bot đo MPS
// chính xác trước đây thì lệch thước với server tới ~16 MPS mỗi trục
// (~22 đường chéo) — đúng dải mép tầm, sinh RADIUSERR cho những đòn mà client
// cho là trong tầm. Lượng tử hoá ở ĐÂY — thước đo dùng chung của mọi cổng
// (rotation gate, freshness gate, tiến vào, dây xích clamp, follow lane) — để
// mọi câu hỏi "với tới được không" trả lời bằng CÙNG MỘT thước với server,
// không chắp vá từng nơi gọi.
//
// Dùng >>5<<5 (dịch số học) thay vì chia lấy dư: đúng nghĩa floor về bội của
// 32 với cả giá trị âm, không có nhánh.
func phase6CellFloor(value int32) int64 {
	return int64(value>>5) << 5
}

// phase6WithinRange trả lời "from có nằm trong bán kính radius quanh right
// không" — bằng thước tâm-ô của engine, xem phase6CellFloor.
func phase6WithinRange(left, right gsworld.Position, radius uint32) bool {
	dx := phase6CellFloor(left.X) - phase6CellFloor(right.X)
	dy := phase6CellFloor(left.Y) - phase6CellFloor(right.Y)
	limit := int64(radius)
	if dx < -limit || dx > limit || dy < -limit || dy > limit {
		return false
	}
	return dx*dx+dy*dy <= limit*limit
}

// phase6DistanceSquared là bình phương khoảng cách tâm-ô giữa hai toạ độ —
// thước dùng chung của botbehavior, khớp cách server tính khi nhận gói chiêu
// (xem phase6CellFloor).
func phase6DistanceSquared(left, right gsworld.Position) uint64 {
	dx := phase6CellFloor(left.X) - phase6CellFloor(right.X)
	dy := phase6CellFloor(left.Y) - phase6CellFloor(right.Y)
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	return uint64(dx*dx + dy*dy)
}

func phase6CastPollAt(now, deadline time.Time) time.Time {
	next := now.Add(taskPollInterval)
	if deadline.After(now) && deadline.Before(next) {
		return deadline
	}
	return next
}

func phase6CastPeriod(signature gscombat.CastSignature) string {
	return fmt.Sprintf("combat:%d:skill:%d:target:%d", signature.Generation, signature.SkillID, signature.TargetNpcID)
}

// phase6CastFloorMin là sàn VẬT LÝ của nhịp thi triển: một vòng biên nhận.
//
// Tác vụ thi triển không gửi đòn kế tiếp khi đòn trước còn chờ gói 93
// (cast_receipt_pending), nên một sàn nhỏ hơn quãng đi-về không thể có tác dụng.
// Đo trên log 30/08/2026, 14.487 cặp COMBAT_CAST_SENT → COMBAT_CAST_TERMINAL:
// trung vị 218 ms, bách phân vị 90 là 223 ms.
const phase6CastFloorMin = 200 * time.Millisecond

// castFloorDuration là khoảng cách TỐI THIỂU giữa hai lần thi triển của cùng
// một nhân vật, do bot tự đặt.
//
// Bản cũ kẹp cứng ở một giây và bỏ qua cấu hình khi cấu hình nhỏ hơn — nên
// CombatCastFloor không thể hạ xuống dưới 1 s bằng bất kỳ cách nào. Cộng với
// việc sàn được tính từ lúc NHẬN biên nhận (xem phase6CastFloorFrom), nhịp thật
// đo được là 1,33 s: đúng 1,00 s sàn + 0,22 s đi-về + nhịp lịch.
//
// Số đo trên log 30/08/2026, bách phân vị 25 của khoảng cách giữa hai đòn:
// 1,33 s ở 11 trong 14 tuyến môn phái, và chỉ 1–3% số đòn nhanh hơn 1,2 s. Tức
// sàn của bot — chứ không phải hồi chiêu của kỹ năng — là thứ đang ghìm tốc độ.
// Hồi chiêu thật lấy từ server: Đạn Chỉ Liệt Diệm 2 s, Thôi Sơn Điền Hải 3,5 s,
// Thánh Hỏa Phần Tâm 2 s, còn Càn Khôn Đại Na Di / Khai Thiên Thức /
// Kim Ngọc Mãn Đường có TimePerCast = 0.
//
// Trần thật của hạm đội vẫn nguyên và vẫn là thứ đúng để ghìm: ngân sách chi
// phí chiến đấu của GameServer (combat_cost_throttled) và trần gói mỗi làn.
func (b *Bot) castFloorDuration() time.Duration {
	if b == nil || b.config.CombatCastFloor < phase6CastFloorMin {
		return phase6CastFloorMin
	}
	return b.config.CombatCastFloor
}

// phase6CastFloorFrom tính mốc đủ điều kiện cho đòn KẾ TIẾP, đo từ lúc GỬI đòn
// vừa rồi chứ không phải lúc nhận biên nhận.
//
// Sàn nhịp là "khoảng cách giữa hai lần thi triển". Đo nó từ biên nhận là cộng
// thêm nguyên một vòng đi-về vào mỗi đòn — 218 ms mỗi lần, tức hơn 15% nhịp bị
// mất mà không đổi lấy gì. Server cũng đo từ lúc thi triển:
// KNpcSkill::SetNextCastTime(nSkillId, dwNowTime, dwDelayTime) đặt
// dwNextCastTime = dwNowTime + dwDelayTime tại chính lúc chiêu được phóng.
func (b *Bot) phase6CastFloorFrom(sentAt, now time.Time) time.Time {
	floor := b.castFloorDuration()
	if sentAt.IsZero() {
		return now.Add(floor)
	}
	next := sentAt.Add(floor)
	if next.Before(now) {
		return now
	}
	return next
}

func (b *Bot) preparePhase6CastCadence(generation uint64, now time.Time) {
	if b == nil || generation == 0 || b.phase6CastGeneration == generation {
		return
	}
	b.phase6CastGeneration = generation
	// A new combat generation means a new target/PK encounter. The first cast
	// must be eligible immediately; the global floor is applied only after an
	// actual cast, not as startup jitter before the bot has attacked once.
	b.phase6CastNextAt = now
}

// phase6ThrottleRetryAt spreads rejected combat sends deterministically per
// bot and per attempt. It avoids a central queue/mutex while preventing the
// same goroutines from repeatedly racing on every fixed 500 ms boundary.
func (b *Bot) phase6ThrottleRetryAt(now time.Time) time.Time {
	if b == nil {
		return now.Add(taskPollInterval)
	}
	b.phase6ThrottleSequence++
	hash := uint64(14695981039346656037)
	for index := 0; index < len(b.role); index++ {
		hash ^= uint64(b.role[index])
		hash *= 1099511628211
	}
	hash ^= b.phase6ThrottleSequence * 0x9e3779b97f4a7c15
	hash ^= b.phase6CastGeneration * 0xbf58476d1ce4e5b9
	const (
		base   = 250 * time.Millisecond
		spread = 500 * time.Millisecond
	)
	return now.Add(base + time.Duration(hash%uint64(spread)))
}

// phase6CostThrottleRetryAt never retries before the shared GS budget says it
// can, then adds a stable per-role offset. Without the offset every bot using
// the same skill wakes on the exact shared RetryAt and recreates a CPU wave even
// though the limiter eventually admits only one of them.
func (b *Bot) phase6CostThrottleRetryAt(skillID int32, budgetRetryAt, now time.Time) time.Time {
	if budgetRetryAt.IsZero() || !budgetRetryAt.After(now) {
		budgetRetryAt = now.Add(taskPollInterval)
	}
	hash := uint64(14695981039346656037)
	if b != nil {
		for index := 0; index < len(b.role); index++ {
			hash ^= uint64(b.role[index])
			hash *= 1099511628211
		}
		hash ^= b.phase6CastGeneration * 0x9e3779b97f4a7c15
	}
	hash ^= uint64(uint32(skillID)) * 0xbf58476d1ce4e5b9
	const spread = 500 * time.Millisecond
	return budgetRetryAt.Add(time.Duration(hash % uint64(spread)))
}

func (b *Bot) castQuarantineDuration() time.Duration {
	if b.config.CombatCastQuarantine > 0 {
		return b.config.CombatCastQuarantine
	}
	return 4 * time.Second
}

// settlePhase6CombatAttempts enforces receipt deadlines from the main bot tick.
// A scheduler task may be preempted, but an in-flight combat FSM must still
// reach a terminal state and release the action lane on the next reconciliation.
func (b *Bot) settlePhase6CombatAttempts(snapshot ServerSnapshot, now time.Time) {
	if b == nil {
		return
	}
	alive := snapshot.Character.LifeStateKnown &&
		snapshot.Character.LifeState == CharacterLifeAlive && !b.lifecycleBlocked
	generation := snapshot.Character.CombatGeneration

	if b.phase6CastFSM != nil {
		if attempt, pending := b.phase6CastFSM.Pending(); pending {
			b.phase6CastFSM.Poll(now, generation, alive, b.phase6PendingCastTargetValid(snapshot, attempt))
		}
		if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
			_ = b.finishPhase6CastTerminal(now, terminal)
		}
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending {
			b.phase6BuffFSM.Poll(now, generation, alive, true)
		}
		if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
			_ = b.finishPhase6BuffTerminal(now, terminal)
		}
	}
}

func (b *Bot) abortPhase6Cast(now time.Time, reason string) {
	if b == nil || b.phase6CastFSM == nil {
		return
	}
	attempt, pending := b.phase6CastFSM.Pending()
	if !pending {
		if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
			b.finishPhase6CastTerminal(now, terminal)
		}
		return
	}
	b.phase6CastFSM.Abort(now, reason)
	if terminal, exists := b.phase6CastFSM.TakeTerminal(); exists {
		b.finishPhase6CastTerminal(now, terminal)
		return
	}
	b.log.Error("COMBAT_CAST_ABORTED", "attempt_id", attempt.ID, "reason", reason, "outbound", true)
}

func (b *Bot) abortPhase6Buff(now time.Time, reason string) {
	if b == nil || b.phase6BuffFSM == nil {
		return
	}
	attempt, pending := b.phase6BuffFSM.Pending()
	if !pending {
		if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
			_ = b.finishPhase6BuffTerminal(now, terminal)
		}
		return
	}
	b.phase6BuffFSM.Abort(now, reason)
	if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
		_ = b.finishPhase6BuffTerminal(now, terminal)
		return
	}
	b.log.Error("BUFF_CAST_ABORTED", "attempt_id", attempt.ID, "reason", reason, "outbound", true)
}

// [FIX_WORLD_SCAN_TRACE 2026-09-04] Hai hàm đọc cờ của MỘT thực thể cho log.
// -1 nghĩa là bot chưa nhận được gói mang cờ đó, khác hẳn 0.
func phase6EntityPKMode(entity gsworld.Entity) int {
	if !entity.HasPKMode {
		return -1
	}
	return int(entity.PKMode)
}

func phase6EntityFightMode(entity gsworld.Entity) int {
	if !entity.HasFightMode {
		return -1
	}
	if entity.FightMode {
		return 1
	}
	return 0
}

// [FIX_SIGHTING_LATENCY 2026-09-04] phase6ReactionLedgerCap là trần của sổ ghi
// "đã phản ứng với npc nào". Vượt trần thì xoá sạch, để bảng không lớn vô hạn
// theo số npc đã gặp trong cả phiên — cùng khuôn với tbLastCall của
// bot_selfdefense.lua.
const phase6ReactionLedgerCap = 512

// logFirstReaction ghi ĐÚNG MỘT DÒNG cho mỗi npc, vào lần đầu bot ra đòn với
// nó, và đó là dòng trả lời câu "quét thấy npc rồi bao lâu mới phản ứng".
//
// Vì sao phải là sự kiện riêng chứ không chỉ là cột trên COMBAT_CAST_SENT: một
// mục tiêu bị đánh hàng chục lần, nên cột sighted_ms trên mọi dòng cast sẽ lớn
// dần và trung bình của nó vô nghĩa. Cái cần đo là ĐỘ TRỄ PHẢN ỨNG — chỉ tồn
// tại ở lần đầu tiên.
//
// Ba mốc trên cùng một dòng, để thấy thời gian chết nằm ở khúc nào:
//
//	sighted_ms   quét thấy    -> ra đòn   (tổng)
//	in_range_ms  vào tầm      -> ra đòn   (nửa sau)
//	approach_ms  quét thấy    -> vào tầm  (nửa đầu, suy ra từ hai số trên)
func (b *Bot) logFirstReaction(plan Phase6CastPlan, inRangeLatencyMS int64, now time.Time) {
	if b == nil || b.log == nil || plan.Target.ID == 0 {
		return
	}
	if b.phase6Reacted == nil {
		b.phase6Reacted = make(map[uint32]struct{}, phase6ReactionLedgerCap)
	}
	if _, seen := b.phase6Reacted[plan.Target.ID]; seen {
		return
	}
	if len(b.phase6Reacted) >= phase6ReactionLedgerCap {
		b.phase6Reacted = make(map[uint32]struct{}, phase6ReactionLedgerCap)
	}
	b.phase6Reacted[plan.Target.ID] = struct{}{}
	sightedMS := ageMilliseconds(now, plan.Target.FirstObservedAt)
	approachMS := int64(-1)
	if sightedMS >= 0 && inRangeLatencyMS >= 0 && sightedMS >= inRangeLatencyMS {
		approachMS = sightedMS - inRangeLatencyMS
	}
	b.log.Event("COMBAT_FIRST_REACTION",
		"target_npc_id", plan.Target.ID,
		"target_kind", plan.Target.Kind,
		"target_camp", plan.Target.CurrentCamp,
		"target_pk", phase6EntityPKMode(plan.Target),
		"target_fight", phase6EntityFightMode(plan.Target),
		"skill_id", plan.SkillID,
		"sighted_ms", sightedMS,
		"in_range_ms", inRangeLatencyMS,
		"approach_ms", approachMS,
		"last_sync_ms", ageMilliseconds(now, plan.Target.ObservedAt),
		"outbound", false)
}

// phase6SelfMana / phase6SelfManaMax / phase6SkillCost là ba ô số cho log. Trả
// -1 khi chưa biết, để "bằng 0" và "không có dữ liệu" không lẫn vào nhau.
func phase6SelfMana(world *gsworld.World) int64 {
	if world == nil {
		return -1
	}
	self, known := world.Self()
	if !known || !self.HasVitals {
		return -1
	}
	return int64(self.CurrentMana)
}

func phase6SelfManaMax(world *gsworld.World) int64 {
	if world == nil {
		return -1
	}
	self, known := world.Self()
	if !known || !self.HasVitals {
		return -1
	}
	return int64(self.MaxMana)
}

func phase6SkillCost(skillID, skillLevel int32) int64 {
	skill, found := gsfightplan.Skill(skillID)
	if !found {
		return -1
	}
	return skill.CostAt(clampSkillLevel(skillLevel))
}

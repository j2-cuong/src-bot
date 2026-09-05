package botbehavior

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
)

const (
	// phase6BuffStateWindow là khoảng thời gian sau khi tracker đánh dấu
	// StateUnknown (chết/hồi sinh) mà bot đứng im chờ gói 135 tới đủ, trước
	// khi coi trạng thái là mất thật sự (spec 06 §2.3, StateSyncWindow = 3s).
	phase6BuffStateWindow = 3 * time.Second
	// phase6BuffHoldLogInterval giới hạn nhật ký BUFF_HELD_TEAM_INCOMPLETE
	// xuống còn một dòng mỗi 30 giây cho mỗi bot (spec 06 §4).
	phase6BuffHoldLogInterval = 30 * time.Second
	phase6BuffTimeoutBackoff  = 30 * time.Second
)

type phase6BuffStateKind uint8

const (
	buffStateMissing phase6BuffStateKind = iota
	buffStatePresent
	buffStateWindow
)

// registerPhase6BuffTasks đăng ký hai task duy trì trạng thái dùng chung cho
// mọi hoạt động giao tranh: buff bản thân (TaskIDFutureSelfBuff) và buff lan
// đội (TaskIDFutureTeamBuff). Cả hai cast gói 77 lên chính mình; server lan
// child effect tới đồng đội (spec 06 §3, §4).
func (b *Bot) registerPhase6BuffTasks() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatBuff {
		return nil
	}
	for _, id := range []TaskID{TaskIDFutureSelfBuff, TaskIDFutureTeamBuff} {
		definition, ok := FutureTaskDefinition(id)
		if !ok {
			return fmt.Errorf("phase6 buff definition missing: %s", id)
		}
		definition.RequiredSnapshots = []SnapshotKind{
			SnapshotCharacter, SnapshotWorld, SnapshotSkills, SnapshotTeam,
		}
		definition.RequiredLeases = []LeaseKind{LeaseAction}
		definition.ConflictsWithItemWorkflow = true
		taskID := id
		if err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				return b.reconcilePhase6Buff(taskID, context)
			},
			Step: func(context TaskStepContext) TaskStepResult {
				return b.stepPhase6Buff(taskID, context)
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bot) registerPhase6AuraTask() error {
	if b == nil || b.scheduler == nil {
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureAuraSelect)
	if !ok {
		return fmt.Errorf("phase6 aura definition missing: %s", TaskIDFutureAuraSelect)
	}
	definition.Dependencies = nil
	definition.RequiredSnapshots = []SnapshotKind{SnapshotCharacter, SnapshotSkills}
	definition.RequiredLeases = nil
	// Submit the mandatory server-side aura repair before ordinary work. The
	// request itself is asynchronous and never holds combat behind its receipt.
	definition.Priority = 2250
	// Aura selection is now a server-authoritative admin operation. Waiting for
	// its receipt must not reserve LeaseAction or delay combat/profile work.
	definition.ConflictsWithItemWorkflow = false
	if err := b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6Aura,
		Step:       b.stepPhase6Aura,
	}); err != nil {
		return err
	}
	b.log.Event("AURA_TASK_RESULT", "status", "registered",
		"owner", TaskIDFutureAuraSelect, "progression_aura", b.config.ProgressionAuraEnabled,
		"outbound", false)
	return nil
}

func (b *Bot) reconcilePhase6Aura(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := b.progressionAuraBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction == 0 || character.Route == 0 {
		return taskWaitingData("aura_identity_unknown")
	}
	if !character.LifeStateKnown {
		return taskWaitingData("aura_life_state_unknown")
	}
	if character.LifeState != CharacterLifeAlive {
		return taskParked("aura_not_alive")
	}
	if b.lifecycleBlocked {
		return taskParked("aura_lifecycle_gate_closed")
	}
	if character.LifecycleGeneration == 0 {
		return taskWaitingData("aura_lifecycle_generation_unknown")
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() {
		return taskWaitingData("aura_skill_snapshot_unknown")
	}
	rule, exists := phase6AuraRule(character.Faction, character.Route)
	if !exists {
		b.releasePhase6AuraDamage()
		return taskNotApplicable("route_has_no_aura")
	}
	if phase6BuffSkillLevel(snapshot, rule.SkillID) <= 0 {
		return taskNotApplicable(phase6AuraUnavailableReason(rule, snapshot.Character.Level))
	}
	period := phase6AuraPeriod(snapshot, rule.SkillID, b.sessionObserverGeneration(), b.phase6AuraRevision)
	if b.phase6AuraPendingRequestID != "" {
		if b.phase6AuraPendingSkillID != rule.SkillID || b.phase6AuraRequestStale(snapshot) {
			b.clearPhase6AuraPending()
		} else {
			requestID := b.phase6AuraPendingRequestID
			pendingPeriod := b.phase6AuraPendingPeriod
			status, detail, tracking := inspectAdminOperation(b.operations, requestID)
			if tracking == adminOperationTrackingReceipt {
				b.clearPhase6AuraPending()
				if strings.EqualFold(status, "OK") {
					b.phase6AuraSwitchCommitted(context.Now)
					b.log.Event("AURA_SELECT_CONFIRMED", "skill_id", rule.SkillID,
						"request_id", requestID, "detail", detail, "period", period,
						"outbound", false)
					if pendingPeriod == period {
						b.clearPhase6AuraUrgent()
						b.notePhase6AuraConfirmed(period)
						return taskDone(period, "aura_server_confirmed")
					}
					return TaskEvaluation{Status: TaskStatusReady,
						TriggerReason: "aura_period_changed_after_receipt", PeriodKey: period}
				}
				b.log.Event("AURA_SELECT_RESULT", "status", "rejected", "skill_id", rule.SkillID,
					"request_id", requestID, "reason", detail, "period", period, "outbound", false)
				return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_server_rejected",
					BlockReason: detail, NextEligibleAt: context.Now.Add(b.phase6AuraRetryDelay()), PeriodKey: period}
			}
			if !context.Now.Before(b.phase6AuraPendingDeadline) {
				b.log.Event("AURA_SELECT_RESULT", "status", "wait_expired", "skill_id", rule.SkillID,
					"request_id", requestID, "reason", phase6AuraTrackingReason(tracking),
					"period", period, "outbound", false)
				b.clearPhase6AuraPending()
				return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_receipt_wait_expired",
					BlockReason:    phase6AuraTrackingReason(tracking),
					NextEligibleAt: context.Now.Add(b.phase6AuraRetryDelay()), PeriodKey: period}
			}
			// PendingOperation là BẮT BUỘC với mọi WAITING_RECEIPT.
			//
			// Thiếu nó thì normalizeTaskWaitInvariant ép thẳng tác vụ sang
			// FAILED_SAFE ngay trong cùng nhịp (task_scheduler.go). Đo trên log
			// 01/09/2026: 408 lượt waiting_receipt_missing_operation mang
			// task_id=FUTURE_AURA_SELECT — nhiều gấp 20 lần mọi tác vụ khác cộng
			// lại.
			//
			// Với aura thì đây không phải một vết bẩn trong log. Aura là vòng
			// đắp lại mỗi 2 giây và dự phòng chỉ 0,5 giây, nên một lượt bị hất
			// sang FAILED_SAFE là một nhịp đắp lại bị mất — đúng nguồn của
			// AURA_STATE_FLICKER. Luật vận hành: aura là luồng KHÔNG ĐƯỢC TẮT
			// trong mọi trường hợp.
			//
			// Lấy chính request id của cầu ops làm danh tính: nó là công việc mà
			// lượt này đang chờ, nên watchdog canh đúng thứ cần canh.
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "aura_receipt_pending", BlockReason: "admin_receipt_pending",
				NextEligibleAt:   b.phase6AuraPendingDeadline,
				PendingOperation: "aura:" + requestID,
				PeriodKey:        period, Result: "server_request_pending"}
		}
	}
	if context.State.Status == TaskStatusDoneForPeriod && context.State.PeriodKey == period {
		b.clearPhase6AuraUrgent()
		b.notePhase6AuraConfirmed(period)
		return taskDone(period, "aura_server_confirmed")
	}
	if b.operations == nil {
		return taskParked("aura_server_bridge_unavailable")
	}
	if !b.phase6AuraUrgent() && !b.phase6AuraSwitchAt.IsZero() {
		readyAt := b.phase6AuraSwitchAt.Add(phase6AuraSwitchInterval)
		if context.Now.Before(readyAt) {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_switch_quota",
				NextEligibleAt: readyAt, PeriodKey: period}
		}
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "aura_select_due",
		PeriodKey: period, Result: "event_driven"}
}

func (b *Bot) stepPhase6Aura(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "aura_snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := b.progressionAuraBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "aura_context_blocked",
			BlockReason: reason}
	}
	rule, exists := phase6AuraRule(snapshot.Character.Faction, snapshot.Character.Route)
	if !exists {
		b.releasePhase6AuraDamage()
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "route_has_no_aura"}
	}
	if phase6BuffSkillLevel(snapshot, rule.SkillID) <= 0 {
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "aura_skill_unavailable",
			BlockReason: phase6AuraUnavailableReason(rule, snapshot.Character.Level)}
	}
	if rule.SkillID != 78 {
		b.releasePhase6AuraDamage()
	}
	period := phase6AuraPeriod(snapshot, rule.SkillID, b.sessionObserverGeneration(), b.phase6AuraRevision)
	if b.phase6AuraPendingRequestID != "" {
		if b.phase6AuraPendingSkillID != rule.SkillID || b.phase6AuraRequestStale(snapshot) {
			b.clearPhase6AuraPending()
		} else {
			requestID := b.phase6AuraPendingRequestID
			pendingPeriod := b.phase6AuraPendingPeriod
			status, detail, tracking := inspectAdminOperation(b.operations, requestID)
			if tracking == adminOperationTrackingReceipt {
				b.clearPhase6AuraPending()
				if strings.EqualFold(status, "OK") {
					b.phase6AuraSwitchCommitted(context.Now)
					b.log.Event("AURA_SELECT_CONFIRMED", "skill_id", rule.SkillID,
						"request_id", requestID, "detail", detail, "period", period,
						"outbound", false)
					if pendingPeriod == period {
						b.clearPhase6AuraUrgent()
						return TaskStepResult{Status: TaskStatusDoneForPeriod,
							TriggerReason: "aura_server_confirmed", PeriodKey: period, Result: "confirmed"}
					}
					return TaskStepResult{Status: TaskStatusReady,
						TriggerReason: "aura_period_changed_after_receipt", PeriodKey: period}
				}
				b.log.Event("AURA_SELECT_RESULT", "status", "rejected", "skill_id", rule.SkillID,
					"request_id", requestID, "reason", detail, "period", period, "outbound", false)
				return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_server_rejected",
					BlockReason: detail, NextEligibleAt: context.Now.Add(b.phase6AuraRetryDelay()), PeriodKey: period}
			}
			if !context.Now.Before(b.phase6AuraPendingDeadline) {
				b.log.Event("AURA_SELECT_RESULT", "status", "wait_expired", "skill_id", rule.SkillID,
					"request_id", requestID, "reason", phase6AuraTrackingReason(tracking),
					"period", period, "outbound", false)
				b.clearPhase6AuraPending()
				return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_receipt_wait_expired",
					BlockReason:    phase6AuraTrackingReason(tracking),
					NextEligibleAt: context.Now.Add(b.phase6AuraRetryDelay()), PeriodKey: period}
			}
			// Cùng lý do với nhánh reconcile ở trên: WAITING_RECEIPT không có
			// PendingOperation thì bị ép sang FAILED_SAFE ngay lập tức.
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "aura_receipt_pending", BlockReason: "admin_receipt_pending",
				NextEligibleAt:   b.phase6AuraPendingDeadline,
				PendingOperation: "aura:" + requestID,
				PeriodKey:        period, Result: "server_request_pending"}
		}
	}
	if context.State.Status == TaskStatusDoneForPeriod && context.State.PeriodKey == period {
		b.clearPhase6AuraUrgent()
		return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "aura_state_already_present",
			PeriodKey: period, Result: "confirmed"}
	}
	if !b.phase6AuraUrgent() && !b.phase6AuraSwitchAllowed(context.Now) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_switch_quota",
			NextEligibleAt: b.phase6AuraSwitchAt.Add(phase6AuraSwitchInterval), PeriodKey: period}
	}
	if rule.SkillID <= 0 || !b.phase6AuraDamageAllowed(rule.SkillID) {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "aura_unconfigured",
			BlockReason: "aura_skill_invalid", PeriodKey: period}
	}
	if b.operations == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "aura_server_bridge_unavailable",
			PeriodKey: period}
	}
	requestID, err := b.operations.RequestAuraEnsure(b.role, rule.SkillID, context.Now)
	if err != nil {
		b.log.Event("AURA_SELECT_RESULT", "status", "send_failed", "skill_id", rule.SkillID,
			"reason", err.Error(), "period", period, "outbound", true)
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "aura_send_failed",
			BlockReason: err.Error(), NextEligibleAt: context.Now.Add(b.phase6AuraRetryDelay()),
			PeriodKey: period, Result: "not_sent_retry"}
	}
	if requestID == "" {
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "aura_request_id_missing",
			BlockReason: "server_bridge_returned_empty_request_id", PeriodKey: period}
	}
	b.phase6AuraPendingRequestID = requestID
	b.phase6AuraPendingSkillID = rule.SkillID
	b.phase6AuraPendingPeriod = period
	b.phase6AuraPendingDeadline = context.Now.Add(b.phase6AuraRequestWait())
	b.phase6AuraPendingLifecycle = snapshot.Character.LifecycleGeneration
	// [FLOW_LOG 2026-09-05] Aura là luồng per-PT: bật sau khi cộng điểm xong.
	b.flowLogAuraSent(rule.SkillID, rule.SkillName, context.Now)
	b.log.Event("AURA_SELECT_SENT", "skill_id", rule.SkillID, "skill_name", rule.SkillName,
		"request_id", requestID,
		"combat_generation", snapshot.Character.CombatGeneration,
		"lifecycle_generation", snapshot.Character.LifecycleGeneration, "outbound", true)
	b.log.Event("AURA_SELECT_RESULT", "status", "pending", "skill_id", rule.SkillID,
		"skill_name", rule.SkillName, "route", fmt.Sprintf("%d:%d",
			snapshot.Character.Faction, snapshot.Character.Route), "level", snapshot.Character.Level,
		"period", period, "outbound", true)
	return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "aura_select_sent",
		BlockReason: "admin_receipt_pending", PeriodKey: period, Result: "server_request_pending"}
}

func (b *Bot) phase6AuraRequestWait() time.Duration {
	if b != nil && b.config.AdminRequestWait > 0 {
		return b.config.AdminRequestWait
	}
	return 6 * time.Minute
}

func (b *Bot) phase6AuraRetryDelay() time.Duration {
	if b != nil && b.config.AdminRequestCooldown > 0 {
		return b.config.AdminRequestCooldown
	}
	return 5 * time.Second
}

// phase6AuraUnavailableReason nói RÕ vì sao nội công của nhánh chưa bật được.
//
// Ba câu trả lời đó khác hẳn nhau và bản trước gộp cả ba vào một chuỗi
// "aura_skill_unavailable", nên không đọc log nào phân biệt được "chưa tới cấp"
// với "hỏng thật". Kiểm ngày 19/08/2026 trên lô 174 nhân vật cấp 80: 105/105
// nhân vật thuộc nhánh CÓ nội công dùng được ở cấp đó đều đã tự bật; phần còn
// lại là ba nhóm hợp lệ dưới đây, không phải lỗi:
//
//   - Côn Lôn (10:1 Vô Nhân Vô Ngã, 10:2 Lôi Đình Quyết) đòi cấp 110.
//   - Cái Bang Côn Cái (7:2 Minh Sát Thu Hào) không do điểm kỹ năng cấp mà do
//     MẬT TỊCH "Mật tịch Côn Cái Bang (cao)", đòi cấp 100 — nên nó vắng mặt
//     trong bảng cộng điểm là ĐÚNG, không phải thiếu dữ liệu.
//   - Bảy nhánh (2:1, 4:2, 6:2, 7:1, 8:2, 11:2, 12:1) thật sự không có kỹ năng
//     nào IsAura=1 trong setting/fightskill/skill.txt của server.
//
// Chỉ chuỗi "aura_skill_unallocated" mới là chuyện phải điều tra: kỹ năng có
// trong bảng cộng điểm, nhân vật đã đủ cấp, mà vẫn chưa được cộng điểm nào.
func phase6AuraUnavailableReason(rule gsfightplan.BuffRule, level uint8) string {
	data := gsfightplan.Canonical()
	for _, build := range data.Builds {
		if build.RouteKey != rule.RouteKey || build.SkillID != rule.SkillID {
			continue
		}
		if level < build.ReqLevel {
			return fmt.Sprintf("aura_below_skill_level:%d:req=%d:cur=%d",
				rule.SkillID, build.ReqLevel, level)
		}
		return fmt.Sprintf("aura_skill_unallocated:%d", rule.SkillID)
	}
	for _, manual := range data.Manuals {
		for _, granted := range manual.GrantedSkillIDs {
			if granted != rule.SkillID {
				continue
			}
			if level < manual.PlayerLevel {
				return fmt.Sprintf("aura_below_manual_level:%d:req=%d:cur=%d",
					rule.SkillID, manual.PlayerLevel, level)
			}
			return fmt.Sprintf("aura_manual_not_owned:%d:tier=%d",
				rule.SkillID, manual.ItemLevel)
		}
	}
	return fmt.Sprintf("aura_skill_outside_build_and_manual:%d", rule.SkillID)
}

func (b *Bot) notePhase6AuraConfirmed(period string) {
	if b == nil {
		return
	}
	b.phase6AuraConfirmedPeriod = period
	b.phase6AuraMissingSince = time.Time{}
}

// notePhase6AuraNeedsRefresh phát hiện aura đã tắt rồi GIỤC tác vụ aura chạy
// sớm. Nó KHÔNG BAO GIỜ chặn việc thi triển chiêu.
//
// Vì sao cần: đo trên log 25/08/2026, 70 lượt aura rơi từ DONE_FOR_PERIOD
// xuống WAITING_DATA vì aura_lifecycle_generation_unknown — chạm 72/144 nhân
// vật. Aura tự hồi được khi ảnh chụp nhân vật quay lại, nhưng nó nằm chờ tới
// lượt của mình, mà giữa lúc đánh nhau thì lượt đó tới rất muộn.
//
// Vì sao KHÔNG chặn cast: thấy địch trong tầm là phải đánh. Một cổng "chưa có
// aura thì chưa được đánh" sẽ biến mọi lần bàn giao GameServer thành một quãng
// đứng im giữa chiến trường, và nó lặp lại đúng sai lầm mà
// phase6SelfBuffBlockReason đã phải sửa: aura dùng chung cổng với combat thì bị
// PARK vĩnh viễn.
//
// Khoá chu kỳ đã gồm lifecycle generation, nên hồi sinh hoặc đổi GameServer tự
// sinh chu kỳ mới và tự bắt bật lại aura.
func (b *Bot) notePhase6AuraNeedsRefresh(snapshot ServerSnapshot, now time.Time) {
	if b == nil || !b.config.ProgressionAuraEnabled {
		return
	}
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction == 0 || character.Route == 0 {
		return
	}
	rule, exists := phase6AuraRule(character.Faction, character.Route)
	if !exists {
		return
	}
	if !snapshot.Skills.Known || phase6BuffSkillLevel(snapshot, rule.SkillID) <= 0 {
		return
	}
	period := phase6AuraPeriod(snapshot, rule.SkillID, b.sessionObserverGeneration(), b.phase6AuraRevision)
	if period == "" || b.phase6AuraConfirmedPeriod == period {
		b.phase6AuraMissingSince = time.Time{}
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if b.phase6AuraMissingSince.IsZero() {
		b.phase6AuraMissingSince = now
		b.log.Event("AURA_REFRESH_NUDGED", "skill_id", rule.SkillID, "period", period,
			"confirmed_period", b.phase6AuraConfirmedPeriod, "outbound", false)
	}
	b.markPhase6AuraUrgent()
}

// phase6AuraStateWindow là nhịp gộp của AURA_STATE_FLICKER. Từng lần nhấp nháy
// kéo dài 1–2 giây nên ghi rời từng lần sẽ ra hàng chục dòng mỗi phút cho mỗi
// nhân vật; gộp 30 giây một dòng vẫn đủ dựng lại bức tranh mà cả hạm đội chỉ
// thêm khoảng hai dòng mỗi giây.
const phase6AuraStateWindow = 30 * time.Second

// phase6AuraEngineRefreshPeriod và phase6AuraEngineStateTime là hai hằng số của
// ENGINE, không phải của bot:
//
//	knpc.cpp:99    #define GAME_NORMALAURA_UPDATE_TIME (GAME_FPS * 2)
//	knpc.cpp:1348  else if (!(m_LoopFrames % GAME_NORMALAURA_UPDATE_TIME))
//	                   m_SkillList.CastAuraSkill(...)
//	kfightskill.cpp:221  if (IsAura() && nStateTime < INT(2.5 * GAME_FPS))
//	                         nStateTime = (INT)(2.5*GAME_FPS);
//
// Server đắp lại aura mỗi 2,0 giây trong khi trạng thái sống 2,5 giây — dự
// phòng vỏn vẹn 0,5 giây. Mất frame, hoặc một lần CastAuraSkill bị CanCastSkill
// từ chối, là trạng thái hết hạn trước nhịp kế tiếp và người chơi thấy aura tắt
// 1–2 giây rồi bật lại. Aura không tốn mana (CostValue=0 trong skill.txt) nên
// cạn nội lực KHÔNG phải nguyên nhân.
const (
	phase6AuraEngineRefreshPeriod = 2 * time.Second
	phase6AuraEngineStateTime     = 2500 * time.Millisecond
)

// observePhase6AuraState đo trạng thái aura của CHÍNH bot ngay trên đường PK.
//
// Mỗi lần server đắp lại aura là một gói 135 gửi riêng cho người nhận, nên
// khoảng cách giữa hai lần ObservedAt tăng chính là nhịp đắp thật của engine.
// Khoảng đó vượt quá thời lượng trạng thái nghĩa là aura đã tắt trong lúc chờ —
// đúng cái nhấp nháy quan sát được bằng mắt. Hàm này chỉ ĐO, không sửa gì và
// không chặn gì.
func (b *Bot) observePhase6AuraState(snapshot ServerSnapshot, now time.Time) {
	if b == nil || b.log == nil || !b.config.ProgressionAuraEnabled {
		return
	}
	character := snapshot.Character
	if !character.IdentityKnown || character.NpcID == 0 || !snapshot.Combat.Known {
		return
	}
	// Theo dõi hiệu ứng nhìn thấy của CẢ TỔ ĐỘI trước, không phụ thuộc bot có
	// aura hay không: 7 trên 18 route vốn không có aura, mà một Ma Nhẫn đứng
	// trong PT vẫn quan sát được aura của đồng đội qua gói broadcast.
	b.refreshAuraVisualWatch(snapshot)
	rule, exists := phase6AuraRule(character.Faction, character.Route)
	if !exists {
		b.logPhase6AuraFlicker(gsfightplan.BuffRule{}, gscombat.TrackedState{}, false, character, now)
		return
	}
	if rule.SkillID != b.phase6AuraStateSkillID {
		b.resetPhase6AuraStateProbe(rule.SkillID, now)
	}
	state, found := phase6TrackedStateOf(snapshot.Combat.States, character.NpcID, rule)
	present := found && state.Knowledge == gscombat.StatePresent
	if present && state.ObservedAt.After(b.phase6AuraStateSeenAt) {
		if !b.phase6AuraStateSeenAt.IsZero() {
			gap := state.ObservedAt.Sub(b.phase6AuraStateSeenAt)
			b.phase6AuraRefreshCount++
			if gap > b.phase6AuraRefreshMaxGap {
				b.phase6AuraRefreshMaxGap = gap
			}
			// Khoảng đắp dài hơn thời lượng trạng thái: aura đã tắt trong quãng
			// giữa. Đây là bằng chứng trực tiếp nhất, không cần suy đoán.
			if gap > phase6AuraEngineStateTime {
				lapse := gap - phase6AuraEngineStateTime
				b.phase6AuraStateLapses++
				b.phase6AuraStateLapseTime += lapse
				if lapse > b.phase6AuraStateLapseMax {
					b.phase6AuraStateLapseMax = lapse
				}
			}
		}
		b.phase6AuraStateSeenAt = state.ObservedAt
	}
	// Tracker báo mất hẳn (gói gỡ, hoặc invalidate sau chết/đổi region) là một
	// lần tắt khác hẳn với lỡ nhịp, đếm riêng qua mốc phase6AuraStateGoneAt.
	if b.phase6AuraStatePresent && !present {
		b.phase6AuraStateGoneAt = now
	}
	if !b.phase6AuraStatePresent && present && !b.phase6AuraStateGoneAt.IsZero() {
		lapse := now.Sub(b.phase6AuraStateGoneAt)
		b.phase6AuraStateLapses++
		b.phase6AuraStateLapseTime += lapse
		if lapse > b.phase6AuraStateLapseMax {
			b.phase6AuraStateLapseMax = lapse
		}
		b.phase6AuraStateGoneAt = time.Time{}
	}
	b.phase6AuraStatePresent = present
	b.logPhase6AuraFlicker(rule, state, present, character, now)
}

// logPhase6AuraFlicker gộp một cửa sổ quan sát thành đúng một dòng. Chạy cả khi
// bot không có aura, vì nhóm visual_* vẫn nói về hiệu ứng của tổ đội.
func (b *Bot) logPhase6AuraFlicker(rule gsfightplan.BuffRule, state gscombat.TrackedState,
	present bool, character CharacterSnapshot, now time.Time) {

	if b.phase6AuraStateWindowAt.IsZero() {
		b.phase6AuraStateWindowAt = now
		return
	}
	if now.Sub(b.phase6AuraStateWindowAt) < phase6AuraStateWindow {
		return
	}
	leftMS := 0
	if present && !state.ExpiresAt.IsZero() {
		leftMS = int(state.ExpiresAt.Sub(now).Milliseconds())
	}
	b.log.Event("AURA_STATE_FLICKER",
		"skill_id", rule.SkillID, "skill_name", rule.SkillName,
		"present", present, "state_skill_id", state.Key.SkillID,
		"refreshes", b.phase6AuraRefreshCount,
		"expected_refresh_ms", int(phase6AuraEngineRefreshPeriod.Milliseconds()),
		"state_time_ms", int(phase6AuraEngineStateTime.Milliseconds()),
		"max_refresh_gap_ms", int(b.phase6AuraRefreshMaxGap.Milliseconds()),
		"lapses", b.phase6AuraStateLapses,
		"lapse_total_ms", int(b.phase6AuraStateLapseTime.Milliseconds()),
		"lapse_max_ms", int(b.phase6AuraStateLapseMax.Milliseconds()),
		"left_ms", leftMS,
		// Nhóm visual_* đo đúng thứ người đứng cạnh NHÌN THẤY, trên cả tổ đội,
		// đọc từ gói broadcast s2c_syncnpcstate — xem phase6_aura_visual.go.
		"visual_watched", len(b.phase6AuraVisualWatch),
		"visual_flickers", b.phase6AuraVisualFlickers,
		"visual_max_gap_ms", int(b.phase6AuraVisualMaxGap.Milliseconds()),
		"visual_worst_effect_id", b.phase6AuraVisualWorstID,
		"visual_worst_npc_id", b.phase6AuraVisualWorstNpc,
		"window_s", int(now.Sub(b.phase6AuraStateWindowAt).Seconds()),
		"map_id", character.MapID, "outbound", false)
	b.phase6AuraStateWindowAt = now
	b.phase6AuraVisualFlickers = 0
	b.phase6AuraVisualMaxGap = 0
	b.phase6AuraVisualWorstID = 0
	b.phase6AuraVisualWorstNpc = 0
	b.phase6AuraRefreshCount = 0
	b.phase6AuraRefreshMaxGap = 0
	b.phase6AuraStateLapses = 0
	b.phase6AuraStateLapseTime = 0
	b.phase6AuraStateLapseMax = 0
}

func (b *Bot) resetPhase6AuraStateProbe(skillID int32, now time.Time) {
	b.phase6AuraStateSkillID = skillID
	b.phase6AuraStateSeenAt = time.Time{}
	b.phase6AuraStatePresent = false
	b.phase6AuraStateGoneAt = time.Time{}
	b.phase6AuraStateWindowAt = now
	b.phase6AuraRefreshCount = 0
	b.phase6AuraRefreshMaxGap = 0
	b.phase6AuraStateLapses = 0
	b.phase6AuraStateLapseTime = 0
	b.phase6AuraStateLapseMax = 0
}

// phase6TrackedStateOf tìm bản ghi trạng thái của affectedID cho một luật buff,
// khớp theo cả ID skill cha lẫn các ID skill hiệu ứng.
func phase6TrackedStateOf(states []gscombat.TrackedState, affectedID uint32,
	rule gsfightplan.BuffRule) (gscombat.TrackedState, bool) {

	skills := phase6BuffStateSkillIDs(rule)
	for _, state := range states {
		if state.Key.AffectedID == affectedID &&
			phase6EffectSkillMatches(skills, state.Key.SkillID) {
			return state, true
		}
	}
	return gscombat.TrackedState{}, false
}

func phase6AuraRule(faction, route uint8) (gsfightplan.BuffRule, bool) {
	routeKey := fmt.Sprintf("%d:%d", faction, route)
	for _, rule := range gsfightplan.Canonical().Buffs {
		if rule.RouteKey == routeKey && rule.Kind == gsfightplan.BuffAura {
			return rule, true
		}
	}
	return gsfightplan.BuffRule{}, false
}

func phase6AuraPeriod(snapshot ServerSnapshot, skillID int32, sessionGeneration, auraRevision uint64) string {
	// A revive invalidates server-side state and must be reconciled as a new
	// period. Map changes deliberately do not participate in this key.
	return fmt.Sprintf("aura:%d:%d:%d:%d", sessionGeneration,
		snapshot.Character.LifecycleGeneration, auraRevision, skillID)
}

func (b *Bot) clearPhase6AuraPending() {
	b.phase6AuraPendingRequestID = ""
	b.phase6AuraPendingSkillID = 0
	b.phase6AuraPendingPeriod = ""
	b.phase6AuraPendingDeadline = time.Time{}
	b.phase6AuraPendingLifecycle = 0
}

// phase6AuraTrackingReason đặt tên cho lý do một lần chờ biên nhận aura hết
// hạn. Cả ba trạng thái theo dõi đều phải chịu chung một hạn chót: bản cũ chỉ
// bỏ cuộc với Missing, nên một hàng lệnh đứng ở Pending/Unknown giữ aura ở
// trạng thái "đang chờ" vĩnh viễn — đúng ca duy nhất còn kẹt trong
// bot-control/bot_ops.tsv ngày 27/08/2026.
func phase6AuraTrackingReason(tracking adminOperationTracking) string {
	switch tracking {
	case adminOperationTrackingMissing:
		return "admin_request_missing"
	case adminOperationTrackingReceipt:
		return "admin_receipt_present"
	default:
		return "admin_receipt_never_arrived"
	}
}

// phase6AuraRequestStale cho biết request đang chờ đã lạc ngữ cảnh vòng đời:
// nhân vật chết rồi hồi sinh hoặc đổi GameServer sau khi request đã bay đi.
// Trạng thái aura phía server lúc đó không còn chắc chắn như lúc gửi, nên chờ
// biên nhận của request cũ là chờ một câu trả lời cho một nhân vật cũ.
func (b *Bot) phase6AuraRequestStale(snapshot ServerSnapshot) bool {
	if b == nil || b.phase6AuraPendingRequestID == "" || b.phase6AuraPendingLifecycle == 0 {
		return false
	}
	lifecycle := snapshot.Character.LifecycleGeneration
	return lifecycle != 0 && lifecycle != b.phase6AuraPendingLifecycle
}

func (b *Bot) phase6AuraUrgent() bool {
	return b != nil && b.phase6AuraUrgentRevision != 0 &&
		b.phase6AuraUrgentRevision == b.phase6AuraRevision
}

func (b *Bot) clearPhase6AuraUrgent() {
	if b != nil {
		b.phase6AuraUrgentRevision = 0
	}
}

// markPhase6AuraUrgent nâng độ ưu tiên của lượt chọn aura kế tiếp mà KHÔNG
// đụng tới phase6AuraRevision: tăng revision là sinh một chu kỳ mới, tức tự
// huỷ chính lần xác nhận mình đang chờ.
func (b *Bot) markPhase6AuraUrgent() {
	if b != nil && b.phase6AuraRevision != 0 {
		b.phase6AuraUrgentRevision = b.phase6AuraRevision
	}
}

func (b *Bot) reconcilePhase6Buff(id TaskID, context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if !b.config.CombatShadow || !b.config.CombatBuff || b.phase6BuffFSM == nil {
		return taskNotApplicable("combat_buff_disabled")
	}
	if b.phase6BuffFSM.TerminalPending() {
		return taskReady("buff_terminal_pending")
	}
	if attempt, pending := b.phase6BuffFSM.Pending(); pending {
		return TaskEvaluation{
			Status: TaskStatusWaitingReceipt, TriggerReason: "buff_receipt_pending",
			NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
			PendingOperation: fmt.Sprintf("buff:%d", attempt.ID),
			PeriodKey:        phase6CastPeriod(attempt.Signature), Result: "outbound_pending",
		}
	}
	if reason := b.phase6SelfBuffBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	if b.onboardingProgressionBlocked() {
		return taskParked("onboarding_active")
	}
	kind, label := gsfightplan.BuffSelf, "self"
	if id == TaskIDFutureTeamBuff {
		kind, label = gsfightplan.BuffTeam, "team"
	}
	rule, _, status, reason := b.phase6BuffPick(snapshot, kind, context.Now)
	if status != TaskStatusReady {
		return TaskEvaluation{Status: status, TriggerReason: "buff_guard:" + label, BlockReason: reason}
	}
	signature := gscombat.CastSignature{
		Generation: snapshot.Character.CombatGeneration, LauncherID: snapshot.Character.NpcID,
		SkillID: uint32(rule.SkillID), TargetNpcID: snapshot.Character.NpcID,
		MpsX: -1, MpsY: int32(snapshot.Character.NpcID),
	}
	if retryAt, blocked := b.phase6BuffFSM.RetryAt(signature, context.Now); blocked {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "buff_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: retryAt,
			PeriodKey: phase6CastPeriod(signature)}
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "buff_ready:" + label,
		PeriodKey: phase6CastPeriod(signature), Result: "state_missing"}
}

func (b *Bot) stepPhase6Buff(id TaskID, context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if attempt, pending := b.phase6BuffFSM.Pending(); pending {
		alive := snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeAlive &&
			!b.lifecycleBlocked
		b.phase6BuffFSM.Poll(context.Now, snapshot.Character.CombatGeneration, alive, true)
		if !b.phase6BuffFSM.TerminalPending() {
			return TaskStepResult{
				Status: TaskStatusWaitingReceipt, TriggerReason: "buff_receipt_pending",
				NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
				PendingOperation: fmt.Sprintf("buff:%d", attempt.ID),
				PeriodKey:        phase6CastPeriod(attempt.Signature), Result: "outbound_pending",
				RetainLeases: []LeaseKind{LeaseAction},
			}
		}
	}
	if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
		return b.finishPhase6BuffTerminal(context.Now, terminal)
	}
	if reason := b.phase6SelfBuffBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "buff_context_blocked",
			BlockReason: reason}
	}
	if b.onboardingProgressionBlocked() {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "onboarding_active",
			BlockReason: "onboarding_owns_combat_admission"}
	}
	if context.Now.Before(b.phase6BuffNextAt) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "buff_global_floor",
			NextEligibleAt: b.phase6BuffNextAt}
	}
	kind, label := gsfightplan.BuffSelf, "self"
	if id == TaskIDFutureTeamBuff {
		kind, label = gsfightplan.BuffTeam, "team"
	}
	rule, level, status, reason := b.phase6BuffPick(snapshot, kind, context.Now)
	if status != TaskStatusReady {
		return TaskStepResult{Status: status, TriggerReason: "buff_guard:" + label, BlockReason: reason}
	}
	signature := gscombat.CastSignature{
		Generation: snapshot.Character.CombatGeneration, LauncherID: snapshot.Character.NpcID,
		SkillID: uint32(rule.SkillID), TargetNpcID: snapshot.Character.NpcID,
		MpsX: -1, MpsY: int32(snapshot.Character.NpcID),
	}
	if retryAt, blocked := b.phase6BuffFSM.RetryAt(signature, context.Now); blocked {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "buff_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: retryAt,
			PeriodKey: phase6CastPeriod(signature)}
	}
	if !b.phase6EngagedAllowed(context.Now) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "engaged_quota_buff_wait",
			BlockReason: "fleet_combat_concurrency_limit", NextEligibleAt: context.Now.Add(taskPollInterval),
			PeriodKey: phase6CastPeriod(signature)}
	}
	timeout := b.config.CombatCastTimeout
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	packet := gscombat.BuildCast(gscombat.CastRequest{
		AntiBotKey: 0, MpsY: int32(snapshot.Character.NpcID),
		SkillID: rule.SkillID, MpsX: -1,
	})
	attempt, err := b.phase6BuffFSM.Begin(signature, len(packet), context.Now, context.Now.Add(timeout))
	if err != nil {
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "buff_reserve_failed",
			BlockReason: err.Error(), Result: "failed_safe"}
	}
	if b.send == nil {
		b.phase6BuffFSM.CancelUnsent(attempt.ID)
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "buff_sender_unavailable"}
	}
	if err := b.send.Send(packet); err != nil {
		if throttle, matched := AsCombatCostThrottle(err); matched {
			retryAt := b.phase6CostThrottleRetryAt(rule.SkillID, throttle.RetryAt, context.Now)
			b.phase6BuffFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			b.phase6BuffNextAt = retryAt
			b.log.Debug("BUFF_CAST_COST_THROTTLED",
				"skill_id", rule.SkillID, "work_units", throttle.WorkUnits,
				"schedule_units", throttle.ScheduleUnits, "scope", throttle.Scope,
				"budget_retry_at", throttle.RetryAt.UTC().Format(time.RFC3339Nano),
				"bot_retry_at", retryAt.UTC().Format(time.RFC3339Nano), "outbound", false)
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "buff_cost_throttled",
				BlockReason: "gs_combat_cost_budget", NextEligibleAt: retryAt,
				PeriodKey: phase6CastPeriod(signature), Result: "not_sent_retry"}
		}
		if SendThrottled(err) {
			b.phase6BuffFSM.CancelUnsent(attempt.ID)
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "buff_send_throttled",
				BlockReason: "packet_circuit_breaker", NextEligibleAt: b.phase6ThrottleRetryAt(context.Now),
				PeriodKey: phase6CastPeriod(signature), Result: "not_sent_retry"}
		}
		failedAt := time.Now()
		if !b.phase6BuffFSM.MarkSendUncertain(attempt.ID, failedAt) {
			if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
				return b.finishPhase6BuffTerminal(failedAt, terminal)
			}
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "buff_send_uncertain_untracked",
				BlockReason: err.Error(), Result: "failed_safe"}
		}
		terminal, exists := b.phase6BuffFSM.TakeTerminal()
		if !exists {
			b.releasePhase6Engaged()
			return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "buff_send_uncertain_terminal_lost",
				BlockReason: err.Error(), Result: "failed_safe"}
		}
		result := b.finishPhase6BuffTerminal(failedAt, terminal)
		result.Status = TaskStatusFailedRetryable
		result.TriggerReason = "buff_send_uncertain"
		result.BlockReason = err.Error()
		result.Result = "transport_result_unknown"
		return result
	}
	sentAt := time.Now()
	updated, marked := b.phase6BuffFSM.MarkSent(attempt.ID, sentAt, sentAt.Add(timeout))
	if !marked {
		if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
			return b.finishPhase6BuffTerminal(sentAt, terminal)
		}
		b.phase6BuffFSM.Abort(sentAt, "sent_attempt_tracking_lost")
		if terminal, exists := b.phase6BuffFSM.TakeTerminal(); exists {
			return b.finishPhase6BuffTerminal(sentAt, terminal)
		}
		b.releasePhase6Engaged()
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "buff_tracking_lost",
			BlockReason: "packet_sent_without_trackable_attempt", Result: "failed_safe"}
	}
	attempt = updated
	refresh := b.phase6BuffRefreshInterval(rule.SkillID, level)
	if refresh > 0 {
		// Do not start the local cooldown until opcode 93 confirms the cast.
		b.phase6BuffPendingSkillID = rule.SkillID
		b.phase6BuffPendingCooldown = refresh
	}
	b.log.Event("BUFF_CAST_SENT",
		"attempt_id", attempt.ID, "kind", label, "skill_id", rule.SkillID,
		"skill_name", rule.SkillName, "skill_level", level,
		"target_npc_id", snapshot.Character.NpcID, "combat_generation", attempt.Signature.Generation,
		// state_time_s và cooldown_s để lần chạy sau kiểm được ngay tại log rằng
		// nhịp đắp đi theo thời lượng trạng thái chứ không theo hồi chiêu.
		"state_time_s", int(phase6BuffStateDuration(rule.SkillID, level).Seconds()),
		"cooldown_s", int(b.phase6BuffCooldown(rule.SkillID, level).Seconds()),
		"refresh_s", int(refresh.Seconds()),
		"state_source", rule.StateSource, "outbound", true)
	return TaskStepResult{
		Status: TaskStatusWaitingReceipt, TriggerReason: "buff_packet_sent",
		NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
		PendingOperation: fmt.Sprintf("buff:%d", attempt.ID),
		PeriodKey:        phase6CastPeriod(signature), Result: "outbound_pending",
		RetainLeases: []LeaseKind{LeaseAction},
	}
}

func (b *Bot) finishPhase6BuffTerminal(now time.Time, terminal gscombat.CastTerminal) TaskStepResult {
	// Cùng lý do như finishPhase6CastTerminal: suất là "một gói đang bay".
	b.releasePhase6Engaged()
	next := now.Add(time.Second)
	status := TaskStatusCooldown
	trigger := "buff_receipt_confirmed"
	result := "authoritative_receipt"
	level := "summary"
	if retryAt, blocked := b.phase6BuffFSM.RetryAt(terminal.Attempt.Signature, now); blocked && retryAt.After(next) {
		next = retryAt
	}
	switch terminal.Kind {
	case gscombat.CastTerminalReceipt:
		if b.phase6BuffPendingSkillID != 0 && b.phase6BuffPendingCooldown > 0 {
			if b.phase6BuffReadyAt == nil {
				b.phase6BuffReadyAt = make(map[int32]time.Time)
			}
			b.phase6BuffReadyAt[b.phase6BuffPendingSkillID] = now.Add(b.phase6BuffPendingCooldown)
		}
	case gscombat.CastTerminalFailure:
		trigger = "buff_rejected"
		result = "authoritative_failure"
		level = "error"
		failureBackoff := now.Add(3 * time.Second)
		if failureBackoff.After(next) {
			next = failureBackoff
		}
	case gscombat.CastTerminalTimeout:
		trigger = "buff_receipt_timeout"
		result = "timeout_not_success"
		level = "error"
		timeoutBackoff := now.Add(phase6BuffTimeoutBackoff)
		if timeoutBackoff.After(next) {
			next = timeoutBackoff
		}
	case gscombat.CastTerminalAborted:
		trigger = "buff_aborted"
		result = "invalidated"
		level = "error"
	}
	b.phase6BuffPendingSkillID = 0
	b.phase6BuffPendingCooldown = 0
	b.phase6BuffNextAt = next
	fields := []any{
		"attempt_id", terminal.Attempt.ID,
		"skill_id", terminal.Attempt.Signature.SkillID,
		"combat_generation", terminal.Attempt.Signature.Generation,
		"terminal", terminal.Kind,
		"reason", terminal.Reason,
		"failure", terminal.Failure,
		"outbound", true,
	}
	if level == "error" {
		b.log.Error("BUFF_CAST_TERMINAL", fields...)
	} else {
		b.log.Event("BUFF_CAST_TERMINAL", fields...)
	}
	return TaskStepResult{Status: status, TriggerReason: trigger, NextEligibleAt: next,
		PeriodKey: phase6CastPeriod(terminal.Attempt.Signature), Result: result,
		Receipt: string(terminal.Kind)}
}

// phase6BuffPick chọn một rule buff cần đắp lại theo route thật của nhân vật
// (dynamic, không hardcode route nào). Trả về TaskStatusReady cùng rule khi
// có buff đang thiếu trạng thái và hồi chiêu đã sẵn sàng.
func (b *Bot) phase6BuffPick(snapshot ServerSnapshot, kind gsfightplan.BuffKind,
	now time.Time) (gsfightplan.BuffRule, int32, TaskStatus, string) {

	empty := gsfightplan.BuffRule{}
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction == 0 || character.Route == 0 {
		return empty, 0, TaskStatusWaitingData, "buff_identity_unknown"
	}
	if !character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked ||
		character.CombatGeneration == 0 {
		return empty, 0, TaskStatusParked, "combat_lifecycle_blocked"
	}
	if character.NpcID == 0 {
		return empty, 0, TaskStatusWaitingData, "self_npc_id_unknown"
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() {
		return empty, 0, TaskStatusWaitingData, "skill_snapshot_unknown"
	}
	if !snapshot.Combat.Known {
		return empty, 0, TaskStatusWaitingData, "combat_snapshot_unknown"
	}
	if _, pending := b.phase6CastFSM.Pending(); pending {
		return empty, 0, TaskStatusCooldown, "buff_held_cast_pending"
	}
	if globalFloor := b.phase6BuffNextAt; !globalFloor.IsZero() && now.Before(globalFloor) {
		return empty, 0, TaskStatusCooldown, "buff_global_floor"
	}
	routeKey := fmt.Sprintf("%d:%d", character.Faction, character.Route)
	data := gsfightplan.Canonical()
	blockedRule := empty
	blockedLevel := int32(0)
	blockedStatus := TaskStatusNotApplicable
	// Cổng đủ đội hỏi một lần cho cả vòng duyệt: nó quét danh sách thành viên và
	// tra thế giới, mà câu trả lời không đổi giữa hai rule trong cùng một nhịp.
	partyGateKnown, partyGateOpen := false, false
	blockedReason := ""
	for _, rule := range data.Buffs {
		if rule.RouteKey != routeKey || rule.Kind != kind {
			continue
		}
		level := phase6BuffSkillLevel(snapshot, rule.SkillID)
		if level <= 0 {
			continue
		}
		profile, profileKnown := data.Profile(rule.SkillID)
		if !profileKnown {
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusWaitingData
				blockedReason = "buff_skill_profile_unknown"
				blockedRule, blockedLevel = rule, level
			}
			continue
		}
		if !profile.PeaceCanUse {
			if !character.SafeZoneKnown {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusWaitingData
					blockedReason = "buff_safe_zone_unknown"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			if character.SafeZone {
				if blockedStatus == TaskStatusNotApplicable || blockedStatus == TaskStatusWaitingData {
					blockedStatus = TaskStatusWaitingExternal
					blockedReason = "buff_requires_fight_mode"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			if b.world == nil {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusWaitingData
					blockedReason = "buff_self_entity_unknown"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			self, selfKnown := b.world.Self()
			if !selfKnown || self.ID != character.NpcID || !self.HasFightMode {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusWaitingData
					blockedReason = "buff_fight_mode_unknown"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			if !self.FightMode {
				if blockedStatus == TaskStatusNotApplicable || blockedStatus == TaskStatusWaitingData {
					blockedStatus = TaskStatusWaitingExternal
					blockedReason = "buff_requires_fight_mode"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
		}
		switch b.phase6BuffStateOf(snapshot, rule, character.NpcID, now) {
		case buffStatePresent:
			continue
		case buffStateWindow:
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusWaitingData
				blockedReason = "buff_state_sync_window"
				blockedRule, blockedLevel = rule, level
			}
			continue
		case buffStateMissing:
			if b.phase6BuffReadyAt != nil {
				if readyAt, exists := b.phase6BuffReadyAt[rule.SkillID]; exists && now.Before(readyAt) {
					if blockedStatus == TaskStatusNotApplicable || blockedStatus == TaskStatusWaitingData {
						blockedStatus = TaskStatusCooldown
						blockedReason = "buff_cooldown"
						blockedRule, blockedLevel = rule, level
					}
					continue
				}
			}
			// ĐỨNG YÊN LÀ ĐIỀU KIỆN CỦA VIỆC ĐẮP, KHÔNG PHẢI ĐIỀU KIỆN CỦA VIỆC
			// QUYẾT ĐỊNH.
			//
			// Chốt này trước đây nằm ngay đầu hàm, trước cả vòng duyệt rule. Hệ
			// quả: trạng thái của task buff bị buộc vào việc nhân vật có đang
			// nhúc nhích hay không, chứ không vào việc có buff nào thiếu hay
			// không. Mỗi lần chớm đi thì task lật sang WAITING_DATA
			// (self_not_stably_stationary), mỗi lần dừng lại thì duyệt hết rule,
			// thấy không thiếu gì và lật về NOT_APPLICABLE (no_buff_rule_active).
			// Trong lúc luyện cấp thì bot đi–dừng liên tục, nên cặp đó nhấp nháy
			// vô tận: đo trên log 02/09/2026 là 9.581 lần lật trong 38 giây, 96%
			// của toàn bộ cặp WAITING_DATA<->NOT_APPLICABLE, có nhịp chỉ cách
			// nhau 176 ms.
			//
			// Đặt ở đây thì câu trả lời "không thiếu buff nào" là NOT_APPLICABLE
			// bất kể đang đi hay đứng — một trạng thái ổn định. Chỉ khi thật sự
			// có buff cần đắp mới phải hỏi đứng yên chưa, và lúc đó
			// self_not_stably_stationary mới mang đúng nghĩa của nó.
			if !character.PositionKnown || !b.phase6SelfAtRest(snapshot, now) {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusWaitingData
					blockedReason = "self_not_stably_stationary"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			// ĐỦ ĐỘI CŨNG LÀ ĐIỀU KIỆN CỦA VIỆC ĐẮP, KHÔNG PHẢI CỦA VIỆC QUYẾT
			// ĐỊNH — CÙNG MỘT LÝ LẼ VỚI CHỐT ĐỨNG YÊN NGAY TRÊN.
			//
			// Chốt này cũng vừa nằm ở đầu hàm và cũng vừa sinh ra đúng cái nhấp
			// nháy ấy, chỉ đổi tên trạng thái: WAITING_EXTERNAL (party_gate_closed)
			// ↔ NOT_APPLICABLE (no_buff_rule_active). Đo trên log 02/09/2026,
			// cửa sổ 20:50–21:02: FUTURE_TEAM_BUFF lật 18.398 lần một chiều và
			// 18.206 lần chiều ngược, tổng 36.604 lần trong 12 phút — đứng thứ
			// ba trong danh sách đốt CPU ở mục 7, sau FUTURE_COMBAT_APPROACH và
			// FUTURE_COMBAT_CAST.
			//
			// Vì sao nó nhấp nháy: phase6PartyBuffGateOpen hỏi "có thấy đủ đồng
			// đội quanh mình không", mà tập thực thể nhìn thấy được lên xuống
			// theo vòng đồng bộ round-robin của server. Nên cổng chớp tắt theo
			// nhịp gói, chứ không theo nhịp có-buff-cần-đắp.
			//
			// Đặt trong vòng duyệt thì "không thiếu buff nào" trả NOT_APPLICABLE
			// ổn định bất kể đội có tụ đủ hay chưa, và party_gate_closed chỉ xuất
			// hiện khi THẬT SỰ có buff đang chờ được đắp — lúc đó nó mới đúng
			// nghĩa.
			if kind == gsfightplan.BuffTeam && !partyGateKnown {
				partyGateKnown = true
				partyGateOpen = b.phase6PartyBuffGateOpen(snapshot, now)
			}
			if kind == gsfightplan.BuffTeam && !partyGateOpen {
				if b.phase6BuffHoldLogAt.IsZero() ||
					now.Sub(b.phase6BuffHoldLogAt) >= phase6BuffHoldLogInterval {
					b.phase6BuffHoldLogAt = now
					// present/same_map là hai con số phân biệt "đội chưa hình
					// thành" với "đội đủ người mà bot chưa thấy ai": nếu không
					// ghi ra thì lần soak sau lại chỉ có party_size và vẫn phải
					// đoán.
					present, sameMap := b.phase6PartyBuffPresence(snapshot)
					team := snapshot.Organization.Team
					b.log.Event("BUFF_HELD_TEAM_INCOMPLETE",
						"party_size", phase6AuthoritativePartySize(snapshot),
						"in_team", team.Meta.Known && team.InTeam && team.TeamID != 0,
						"at_rest", b.phase6SelfAtRest(snapshot, now),
						"map_id", character.MapID, "skill_id", rule.SkillID,
						"present", present, "same_map", sameMap,
						"outbound", false)
				}
				if blockedStatus == TaskStatusNotApplicable ||
					blockedStatus == TaskStatusWaitingData {
					blockedStatus = TaskStatusWaitingExternal
					blockedReason = "party_gate_closed"
					blockedRule, blockedLevel = rule, level
				}
				continue
			}
			return rule, level, TaskStatusReady, ""
		}
	}
	if blockedStatus != TaskStatusNotApplicable {
		return blockedRule, blockedLevel, blockedStatus, blockedReason
	}
	return empty, 0, TaskStatusNotApplicable, "no_buff_rule_active"
}

// phase6BuffStateOf đọc bằng chứng trạng thái từ tracker (gói 135). Chưa từng
// thấy gói 135 cho skill đó nghĩa là chưa có trạng thái — đáng gửi lần đầu.
// StateUnknown sau chết/hồi sinh phải chờ hết cửa sổ StateSyncWindow (spec
// 06 §2.3: StateUnknown không phải StateAbsent).
//
// BẰNG CHỨNG CHỈ CÓ THỂ LÀ TRẠNG THÁI CỦA CHÍNH BOT. Gói 135
// (s2c_syncstateeffect) được server gửi theo đường một-một tới đúng người nhận
// trạng thái, không phát theo region hay theo tổ đội — xem hai nơi phát duy
// nhất trong old_src/gameworld/coregroup/framework/knpc.cpp (dòng 7004 khi
// thêm/cập nhật, dòng 9982 khi gỡ), cả hai đều
// SendData(Player[m_nPlayerIdx].m_nNetConnectIdx, ...) với m_nPlayerIdx là NPC
// ĐANG NHẬN state. Vì vậy snapshot.Combat.States không bao giờ chứa bản ghi của
// đồng đội, và bản cũ — vốn chỉ hỏi trạng thái của đồng đội với buff tổ đội —
// luôn kết luận "thiếu" ngay sau khi cast thành công.
//
// Với buff tổ đội, trạng thái quan sát được nằm trên chính người cast dưới ID
// skill CHA: 177 / 180 / 46 đều Relation=self trong setting/fightskill/skill.txt
// và có skill_statetime riêng trong script phái (kunlun.lua: qingfengfu và
// qingfengfu_ally dùng chung {{1,18*180},{20,18*300}}). Skill con "…_Phe ta"
// (780 / 245 / 239) là phần dành cho đồng đội và không bao giờ hiện ra ở đây.
func (b *Bot) phase6BuffStateOf(snapshot ServerSnapshot, rule gsfightplan.BuffRule,
	selfNpcID uint32, now time.Time) phase6BuffStateKind {
	if selfNpcID == 0 {
		return buffStateWindow
	}
	return phase6EffectState(snapshot.Combat.States, selfNpcID, rule, now)
}

// phase6BuffRefreshMargin là quãng đệm trước thời điểm hết hạn mà bot bắt đầu
// đắp lại buff. Nhỏ vừa đủ để không có khoảng trống trạng thái giữa hai lần
// đắp; không lớn hơn, vì buff còn hạn mà đắp lại chính là hành vi spam đang
// phải sửa.
const phase6BuffRefreshMargin = 2 * time.Second

// phase6BuffStateSkillIDs liệt kê những ID skill có thể xuất hiện trong gói 135
// cho buff này khi quan sát trên CHÍNH bot: skill cha trước (nguồn trạng thái
// của người cast với buff tổ đội), rồi tới các skill hiệu ứng đã khai báo
// (nguồn trạng thái của buff bản thân).
func phase6BuffStateSkillIDs(rule gsfightplan.BuffRule) []int32 {
	skills := make([]int32, 0, len(rule.EffectSkillIDs)+1)
	if rule.SkillID != 0 {
		skills = append(skills, rule.SkillID)
	}
	for _, effect := range rule.EffectSkillIDs {
		if effect != 0 && effect != rule.SkillID {
			skills = append(skills, effect)
		}
	}
	return skills
}

func phase6EffectState(states []gscombat.TrackedState, affectedID uint32, rule gsfightplan.BuffRule,
	now time.Time) phase6BuffStateKind {

	effectSkills := phase6BuffStateSkillIDs(rule)
	if len(effectSkills) == 0 {
		return buffStateMissing
	}
	for _, state := range states {
		if state.Key.AffectedID != affectedID || !phase6EffectSkillMatches(effectSkills, state.Key.SkillID) {
			continue
		}
		switch state.Knowledge {
		case gscombat.StatePresent:
			// Thời lượng do server báo (gói 135 LeftFrames) là bằng chứng quyết
			// định: buff còn hạn thì KHÔNG đắp lại, dù đồng hồ hồi chiêu cục bộ
			// đã chạy xong. Chỉ khi trạng thái đã chạm mép hết hạn (hoặc gói không
			// mang thời lượng) mới coi là cần đắp.
			if !state.ExpiresAt.IsZero() && !now.Before(state.ExpiresAt.Add(-phase6BuffRefreshMargin)) {
				return buffStateMissing
			}
			return buffStatePresent
		case gscombat.StateRemoved:
			return buffStateMissing
		case gscombat.StateUnknown:
			if state.ObservedAt.IsZero() || now.Sub(state.ObservedAt) >= phase6BuffStateWindow {
				return buffStateMissing
			}
			return buffStateWindow
		}
	}
	return buffStateMissing
}

func phase6EffectSkillMatches(effectSkills []int32, skillID uint16) bool {
	return slices.Contains(effectSkills, int32(skillID))
}

// phase6PartyBuffGateOpen mở khi đội đủ 6 người cùng map, còn sống, và không
// ai đang chuyển map (spec 06 §4). Chỉ những member có thực thể trong world
// snapshot được tính là "đang ở đây".
func (b *Bot) phase6PartyBuffGateOpen(snapshot ServerSnapshot, now time.Time) bool {
	character := snapshot.Character
	team := snapshot.Organization.Team
	if !team.Meta.Known || !team.InTeam || team.TeamID == 0 {
		return false
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.ID == 0 || self.Dead || self.ID != character.NpcID {
		return false
	}
	if !b.phase6SelfAtRest(snapshot, now) {
		return false
	}
	// Chỉ đòi thấy những người CÓ THỂ nhận buff: đang online và đang ở cùng map.
	//
	// Bản cũ đòi thấy toàn bộ sáu người. Ảnh chụp thế giới chỉ chứa thực thể
	// cùng map, nên một người còn đang đi đường — hoặc rơi sang GameServer khác
	// — làm cổng đóng vĩnh viễn. Đo trên log 25/08/2026: 867 lượt
	// BUFF_HELD_TEAM_INCOMPLETE ghi đúng party_size=6 expected_size=6 trên 82
	// nhân vật, tức đủ người trong sổ mà vẫn không ai được buff. Buff cho năm
	// người đang đứng đây hơn hẳn không buff cho ai.
	//
	// Vẫn phải có ít nhất một đồng đội hiện diện, nếu không thì đây là buff đơn
	// chứ không phải buff tổ đội.
	//
	// VÀ ĐÂY LÀ CHỐT DUY NHẤT VỀ QUY MÔ ĐỘI. Chốt cũ nằm ngay trên đầu hàm đòi
	// phase6AuthoritativePartySize(snapshot) == 6 — ĐÚNG SÁU, không phải "từ hai
	// trở lên". Nó phủ định thẳng chính đoạn chú thích ngay trên đây: nới điều
	// kiện hiện diện xuống present > 0 để "buff cho năm người đang đứng đây hơn
	// hẳn không buff cho ai", rồi vẫn để nguyên một cổng đòi đủ sáu người ở phía
	// trước, nên nhánh đã nới không bao giờ chạy tới.
	//
	// Tệ hơn, phase6AuthoritativePartySize chỉ đếm thành viên có PlayerID != 0
	// VÀ Online. PlayerID là thứ bot học muộn, chỉ tới từ đồng bộ npc theo
	// region (xem noteLocalAttack và phase6PartyMemberNpcID), nên một tổ đội SÁU
	// người thật vẫn đọc ra party_size=1 trong suốt quãng chưa học được id.
	// Đo trên log 01/09/2026: 10.637 dòng BUFF_HELD_TEAM_INCOMPLETE, trong đó
	// 5.885 dòng (55%) ghi party_size=1 và 1.948 dòng (18%) ghi party_size=6
	// kèm present=0. Nhịp ghi là một dòng mỗi 30 giây cho mỗi bot, nên 10.637
	// dòng trên 300 nhân vật trong ~31 phút chạy nghĩa là hơn nửa thời gian của
	// cả hạm đội không ai được buff tổ đội.
	//
	// present > 0 đã bao hàm quy mô: nó chỉ đếm thành viên Online, có PlayerID,
	// cùng map và NHÌN THẤY ĐƯỢC — thấy được một người thì đội đã có ít nhất hai
	// người. Cùng khuôn với cổng ở phase6_cast.go:536, nơi cùng đại lượng này
	// được đo bằng một KHOẢNG (partySize < 2 || partySize > partyMax) chứ không
	// bằng một con số duy nhất.
	present, _ := b.phase6PartyBuffPresence(snapshot)
	return present > 0
}

// phase6PartyBuffPresence đếm số đồng đội ĐANG THẤY ĐƯỢC và số đồng đội đang ở
// cùng map theo sổ tổ đội.
//
// Không hiện diện trong ảnh chụp thế giới KHÔNG phải bằng chứng vắng mặt. Thực
// thể của đồng đội chỉ tới khi họ bước vào cùng region với bot, nên một người
// cùng map nhưng ở region khác là vô hình — bản cũ trả false ngay tại đó và
// khoá cổng buff vĩnh viễn, trái với đúng ý định mà chú thích của chính nó nêu
// ("buff cho năm người đang đứng đây hơn hẳn không buff cho ai"). Đo trên log
// 27/08/2026: 1.275 lượt BUFF_HELD_TEAM_INCOMPLETE, trong đó 198 lượt ghi
// party_size=6 expected_size=6 — đủ người trong sổ mà vẫn không ai được buff,
// và chỉ 6 trên 36 nhân vật từng cast nổi một buff tổ đội.
func (b *Bot) phase6PartyBuffPresence(snapshot ServerSnapshot) (present, sameMap int) {
	character := snapshot.Character
	for _, member := range snapshot.Organization.Team.Members {
		if member.PlayerID == 0 || member.PlayerID == character.RoleID {
			continue
		}
		if !member.Online {
			continue
		}
		if member.MapID != 0 && int32(member.MapID) != character.SubWorldID {
			continue
		}
		sameMap++
		entity, visible := b.world.EntityByPlayerID(member.PlayerID)
		if !visible || entity.Dead {
			continue
		}
		present++
	}
	return present, sameMap
}

func phase6BuffSkillLevel(snapshot ServerSnapshot, skillID int32) int32 {
	for _, skill := range snapshot.Skills.Skills {
		if skill.SkillID != skillID {
			continue
		}
		if skill.HasLevel && skill.Level > 0 && skill.HasForbidden && skill.Forbidden == 0 {
			return skill.Level
		}
		return 0
	}
	return 0
}

// phase6BuffRecastFloor là nhịp đắp lại khi KHÔNG tra được thời lượng trạng
// thái lẫn hồi chiêu. Chỉ là lưới an toàn cuối cùng cho dữ liệu hỏng; mọi buff
// có mặt trong bảng đều đi bằng thời lượng trạng thái thật.
const phase6BuffRecastFloor = 60 * time.Second

// phase6BuffRefreshInterval trả về khoảng cách giữa hai lần đắp buff.
//
// Con số đúng là THỜI LƯỢNG TRẠNG THÁI (skill_statetime của script phái), trừ
// đi một quãng đệm để không hở trạng thái — không phải hồi chiêu. Hai đại lượng
// này khác nhau tới hơn mười lần: Thanh Phong Phù (177) có cooldown 15 giây
// (TimePerCast 270 frame) nhưng trạng thái kéo dài 180 giây ở cấp 1 và 305 giây
// ở cấp 21. Lấy hồi chiêu làm nhịp đắp chính là lỗi "buff liên tục" đang phải
// sửa; đây cũng là chỗ trần cứng "skill 177 → 180 giây" từng được chèn vào để
// che, và giờ không còn cần nữa vì con số thật đã có trong bảng.
//
// Hồi chiêu vẫn là cận dưới: server từ chối cast sớm hơn khoảng đó.
func (b *Bot) phase6BuffRefreshInterval(skillID int32, level int32) time.Duration {
	cooldown := b.phase6BuffCooldown(skillID, level)
	stateTime := phase6BuffStateDuration(skillID, level)
	if stateTime <= 0 {
		if cooldown > 0 {
			return max(cooldown, phase6BuffRecastFloor)
		}
		return phase6BuffRecastFloor
	}
	refresh := max(stateTime-phase6BuffRefreshMargin, cooldown)
	if refresh <= 0 {
		return phase6BuffRecastFloor
	}
	return refresh
}

// phase6BuffStateDuration đọc thời lượng trạng thái (giây) của skill từ đường
// cong sinh từ script phái, nội suy theo cấp chiêu.
func phase6BuffStateDuration(skillID int32, level int32) time.Duration {
	curve, ok := gsfightplan.Canonical().Curve(skillID)
	if !ok || len(curve.StateTime) == 0 {
		return 0
	}
	seconds := curve.StateTimeAt(phase6BuffClampLevel(curve.StateTime, level))
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

func phase6BuffClampLevel(points []gsfightplan.CurvePoint, level int32) uint8 {
	clamped := uint8(level)
	if level < 1 {
		clamped = 1
	}
	if last := points[len(points)-1].Level; level > int32(last) {
		clamped = last
	}
	return clamped
}

// phase6BuffCooldown đọc hồi chiêu của skill từ đường cong sinh từ setting
// server (đơn vị giây, gsfightplan.Curve). Đây là cận dưới do server áp, KHÔNG
// phải nhịp đắp lại — xem phase6BuffRefreshInterval.
func (b *Bot) phase6BuffCooldown(skillID int32, level int32) time.Duration {
	data := gsfightplan.Canonical()
	curve, ok := data.Curve(skillID)
	if !ok || len(curve.Cooldown) == 0 {
		return 0
	}
	clamped := uint8(level)
	if level < 1 {
		clamped = 1
	} else if level > 255 {
		clamped = 255
	}
	seconds := curve.At(clamped)
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

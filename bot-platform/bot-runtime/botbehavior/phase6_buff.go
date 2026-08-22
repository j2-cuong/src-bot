package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
)

const (
	// phase6BuffStateWindow là khoảng thời gian sau khi tracker đánh dấu
	// StateUnknown (chết/hồi sinh) mà bot đứng im chờ gói 135 tới đủ, trước
	// khi coi trạng thái là mất thật sự (spec 06 §2.3, StateSyncWindow = 3s).
	phase6BuffStateWindow = 3 * time.Second
	// phase6BuffPartyTeamSize là kích thước tổ đội chuẩn của PartyBuffGate.
	// Bảng tài khoản không có cột kích thước riêng; đội luôn đủ 6 chỗ
	// (follow.go formationLateral dùng cùng hằng số).
	phase6BuffPartyTeamSize = 6
	// phase6BuffHoldLogInterval giới hạn nhật ký BUFF_HELD_TEAM_INCOMPLETE
	// xuống còn một dòng mỗi 30 giây cho mỗi bot (spec 06 §4).
	phase6BuffHoldLogInterval = 30 * time.Second
	phase6AuraProofTimeout    = 8 * time.Second
)

type phase6BuffStateKind uint8

const (
	buffStateMissing phase6BuffStateKind = iota
	buffStatePresent
	buffStateWindow
)

type phase6AuraStateKind uint8

const (
	auraStateMissing phase6AuraStateKind = iota
	auraStatePresent
	auraStateRemoved
	auraStateUnknown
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
	definition.RequiredSnapshots = []SnapshotKind{SnapshotCharacter, SnapshotSkills, SnapshotCombat}
	definition.RequiredLeases = []LeaseKind{LeaseAction}
	// Restore the mandatory aura before ordinary cast/approach work when the
	// authoritative state says it is missing. Once present, reconcile returns
	// DONE immediately and does not starve combat.
	definition.Priority = 2250
	// The scheduler's item/dialog leases still serialize atomic mutations. The
	// aura itself must not inherit the broad "any item workflow" admission gate:
	// once the profile is settled it is a permanent maintenance state and must
	// be able to restore after a server-side removal.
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
	if character.CombatGeneration == 0 {
		return taskWaitingData("aura_combat_generation_unknown")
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
	if b.phase6AuraPendingPeriod != "" {
		if b.phase6AuraPendingPeriod != period || b.phase6AuraPendingSkillID != rule.SkillID ||
			b.phase6AuraPendingNpcID != character.NpcID {
			b.clearPhase6AuraPending()
		} else if proof, ok := phase6AuraProof(snapshot, rule, character.NpcID,
			b.phase6AuraPendingRevision, b.phase6AuraPendingSentAt, true); ok {
			b.log.Event("AURA_SELECT_CONFIRMED", "skill_id", rule.SkillID,
				"proof_skill_id", proof.Key.SkillID, "state_revision", proof.ObservationRevision,
				"period", period, "outbound", false)
			b.clearPhase6AuraPending()
			return taskDone(period, "aura_state_confirmed")
		} else if !context.Now.Before(b.phase6AuraPendingDeadline) {
			b.log.Event("AURA_SELECT_RESULT", "status", "unconfirmed", "skill_id", rule.SkillID,
				"reason", "state_effect_timeout", "period", period, "outbound", false)
			b.clearPhase6AuraPending()
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_state_unconfirmed",
				BlockReason: "state_effect_timeout", NextEligibleAt: context.Now.Add(phase6AuraSwitchInterval),
				PeriodKey: period}
		} else {
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "aura_state_pending", BlockReason: "state_effect_pending",
				NextEligibleAt: context.Now.Add(taskPollInterval), PendingOperation: "aura_state",
				RequiredLeases: []LeaseKind{LeaseAction}, PeriodKey: period, Result: "outbound_pending"}
		}
	}
	auraState, stateRetryAt := phase6AuraState(snapshot, rule, character.NpcID, context.Now)
	if auraState == auraStatePresent {
		return taskDone(period, "aura_state_already_present")
	}
	if auraState == auraStateUnknown && context.Now.Before(stateRetryAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_state_sync_window",
			BlockReason: "aura_state_unknown", NextEligibleAt: stateRetryAt, PeriodKey: period}
	}
	if b.phase6CastFSM != nil {
		if _, pending := b.phase6CastFSM.Pending(); pending || b.phase6CastFSM.TerminalPending() {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_held_cast_pending",
				NextEligibleAt: context.Now.Add(taskPollInterval), PeriodKey: period}
		}
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending || b.phase6BuffFSM.TerminalPending() {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "aura_held_buff_pending",
				NextEligibleAt: context.Now.Add(taskPollInterval), PeriodKey: period}
		}
	}
	// Reasserting the configured aura after an explicit removal/lifecycle
	// invalidation is not a tactical switch. SetAuraSkill is idempotent for the
	// same skill ID, so recovery must not wait behind the switch throttle.
	restore := auraState == auraStateRemoved || auraState == auraStateUnknown
	if !restore && !b.phase6AuraSwitchAt.IsZero() {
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
	auraState, stateRetryAt := phase6AuraState(snapshot, rule, snapshot.Character.NpcID, context.Now)
	if auraState == auraStatePresent {
		return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "aura_state_already_present",
			PeriodKey: period, Result: "confirmed"}
	}
	if auraState == auraStateUnknown && context.Now.Before(stateRetryAt) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_state_sync_window",
			BlockReason: "aura_state_unknown", NextEligibleAt: stateRetryAt, PeriodKey: period}
	}
	restore := auraState == auraStateRemoved || auraState == auraStateUnknown
	if !restore && !b.phase6AuraSwitchAllowed(context.Now) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_switch_quota",
			NextEligibleAt: b.phase6AuraSwitchAt.Add(phase6AuraSwitchInterval), PeriodKey: period}
	}
	if !b.phase6AuraDamageAllowed(rule.SkillID) {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "aura_unconfigured",
			BlockReason: "aura_skill_invalid", PeriodKey: period}
	}
	if b.send == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "aura_sender_unavailable",
			PeriodKey: period}
	}
	packet := gscombat.BuildAura(rule.SkillID)
	if len(packet) == 0 {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "aura_packet_invalid", BlockReason: "configured_skill_id_not_positive",
			PeriodKey: period}
	}
	if err := b.send.Send(packet); err != nil {
		b.log.Event("AURA_SELECT_RESULT", "status", "send_failed", "skill_id", rule.SkillID,
			"reason", err.Error(), "period", period, "outbound", true)
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "aura_send_throttled",
				BlockReason: "packet_circuit_breaker", NextEligibleAt: b.phase6ThrottleRetryAt(context.Now),
				PeriodKey: period, Result: "not_sent_retry"}
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "aura_send_failed",
			BlockReason: err.Error(), NextEligibleAt: context.Now.Add(phase6AuraSwitchInterval),
			PeriodKey: period, Result: "not_sent_retry"}
	}
	b.phase6AuraSwitchCommitted(context.Now)
	b.phase6AuraPendingSkillID = rule.SkillID
	b.phase6AuraPendingPeriod = period
	b.phase6AuraPendingNpcID = snapshot.Character.NpcID
	b.phase6AuraPendingRevision = snapshot.Combat.ObservationRevision
	b.phase6AuraPendingSentAt = context.Now
	b.phase6AuraPendingDeadline = context.Now.Add(phase6AuraProofTimeout)
	b.log.Event("AURA_SELECT_SENT", "skill_id", rule.SkillID, "skill_name", rule.SkillName,
		"combat_generation", snapshot.Character.CombatGeneration,
		"lifecycle_generation", snapshot.Character.LifecycleGeneration, "outbound", true)
	b.log.Event("AURA_SELECT_RESULT", "status", "pending", "skill_id", rule.SkillID,
		"skill_name", rule.SkillName, "route", fmt.Sprintf("%d:%d",
			snapshot.Character.Faction, snapshot.Character.Route), "level", snapshot.Character.Level,
		"period", period, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "aura_select_sent",
		BlockReason: "state_effect_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
		PendingOperation: "aura_state", RetainLeases: []LeaseKind{LeaseAction},
		PeriodKey: period, Result: "outbound_pending"}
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
	b.phase6AuraPendingSkillID = 0
	b.phase6AuraPendingPeriod = ""
	b.phase6AuraPendingNpcID = 0
	b.phase6AuraPendingRevision = 0
	b.phase6AuraPendingSentAt = time.Time{}
	b.phase6AuraPendingDeadline = time.Time{}
}

func phase6AuraProof(snapshot ServerSnapshot, rule gsfightplan.BuffRule, affectedID uint32,
	baseline uint64, sentAt time.Time, requireFresh bool) (gscombat.TrackedState, bool) {

	var latest gscombat.TrackedState
	found := false
	for _, state := range snapshot.Combat.States {
		if snapshot.Combat.Generation == 0 || state.Generation != snapshot.Combat.Generation ||
			state.Key.AffectedID != affectedID || !phase6AuraProofSkill(rule, state.Key.SkillID) {
			continue
		}
		if !found || phase6AuraStateNewer(state, latest) {
			latest = state
			found = true
		}
	}
	if !found || latest.Knowledge != gscombat.StatePresent || latest.Effect.Level == 0 {
		return gscombat.TrackedState{}, false
	}
	if requireFresh && (latest.ObservationRevision <= baseline || latest.ObservedAt.Before(sentAt)) {
		return gscombat.TrackedState{}, false
	}
	return latest, true
}

func phase6AuraProofSkill(rule gsfightplan.BuffRule, skillID uint16) bool {
	if rule.SkillID == int32(skillID) {
		return true
	}
	for _, effectSkillID := range rule.EffectSkillIDs {
		if effectSkillID == int32(skillID) {
			return true
		}
	}
	return false
}

func phase6AuraState(snapshot ServerSnapshot, rule gsfightplan.BuffRule, affectedID uint32,
	now time.Time) (phase6AuraStateKind, time.Time) {

	var latest gscombat.TrackedState
	found := false
	for _, state := range snapshot.Combat.States {
		if snapshot.Combat.Generation == 0 || state.Generation != snapshot.Combat.Generation ||
			state.Key.AffectedID != affectedID || !phase6AuraProofSkill(rule, state.Key.SkillID) {
			continue
		}
		if !found || phase6AuraStateNewer(state, latest) {
			latest = state
			found = true
		}
	}
	if !found {
		return auraStateMissing, time.Time{}
	}
	switch latest.Knowledge {
	case gscombat.StatePresent:
		if latest.Effect.Level != 0 {
			return auraStatePresent, time.Time{}
		}
		return auraStateRemoved, time.Time{}
	case gscombat.StateRemoved:
		return auraStateRemoved, time.Time{}
	case gscombat.StateUnknown:
		if latest.ObservedAt.IsZero() {
			return auraStateUnknown, now
		}
		return auraStateUnknown, latest.ObservedAt.Add(phase6BuffStateWindow)
	default:
		return auraStateMissing, time.Time{}
	}
}

func phase6AuraStateNewer(candidate, current gscombat.TrackedState) bool {
	if candidate.ObservationRevision != current.ObservationRevision {
		return candidate.ObservationRevision > current.ObservationRevision
	}
	if !candidate.ObservedAt.Equal(current.ObservedAt) {
		return candidate.ObservedAt.After(current.ObservedAt)
	}
	// A lifecycle invalidation can touch all keys in one revision. Never let an
	// older PRESENT view win a tie against UNKNOWN/REMOVED evidence.
	return candidate.Knowledge != gscombat.StatePresent && current.Knowledge == gscombat.StatePresent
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
	if b.onboarder != nil && b.onboarder.BlocksProgression() {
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
	if b.onboarder != nil && b.onboarder.BlocksProgression() {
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
		b.phase6BuffFSM.MarkSendUncertain(attempt.ID, failedAt)
		_, _ = b.phase6BuffFSM.TakeTerminal()
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "buff_send_uncertain",
			BlockReason: err.Error(), NextEligibleAt: failedAt.Add(b.castQuarantineDuration()),
			PeriodKey: phase6CastPeriod(signature), Result: "transport_result_unknown"}
	}
	sentAt := time.Now()
	updated, marked := b.phase6BuffFSM.MarkSent(attempt.ID, sentAt, sentAt.Add(timeout))
	if !marked {
		b.phase6BuffFSM.Abort(sentAt, "sent_attempt_tracking_lost")
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "buff_tracking_lost",
			BlockReason: "packet_sent_without_trackable_attempt", Result: "failed_safe"}
	}
	attempt = updated
	if cooldown := b.phase6BuffCooldown(rule.SkillID, level); cooldown > 0 {
		// Do not start the local cooldown until opcode 93 confirms the cast.
		b.phase6BuffPendingSkillID = rule.SkillID
		b.phase6BuffPendingCooldown = cooldown
	}
	b.log.Event("BUFF_CAST_SENT",
		"attempt_id", attempt.ID, "kind", label, "skill_id", rule.SkillID,
		"skill_name", rule.SkillName, "skill_level", level,
		"target_npc_id", snapshot.Character.NpcID, "combat_generation", attempt.Signature.Generation,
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
	if !character.PositionKnown || !character.MovingKnown || character.Moving ||
		!character.DoingKnown || !phase6DoingAtRest(character.Doing) {
		return empty, 0, TaskStatusWaitingData, "self_not_stably_stationary"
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
	if kind == gsfightplan.BuffTeam && !b.phase6PartyBuffGateOpen(snapshot, now) {
		if b.phase6BuffHoldLogAt.IsZero() || now.Sub(b.phase6BuffHoldLogAt) >= phase6BuffHoldLogInterval {
			b.phase6BuffHoldLogAt = now
			b.log.Event("BUFF_HELD_TEAM_INCOMPLETE",
				"party_size", phase6AuthoritativePartySize(snapshot),
				"expected_size", phase6BuffPartyTeamSize, "map_id", character.MapID,
				"outbound", false)
		}
		return empty, 0, TaskStatusCooldown, "party_gate_closed"
	}
	routeKey := fmt.Sprintf("%d:%d", character.Faction, character.Route)
	data := gsfightplan.Canonical()
	blockedRule := empty
	blockedLevel := int32(0)
	blockedStatus := TaskStatusNotApplicable
	blockedReason := ""
	for _, rule := range data.Buffs {
		if rule.RouteKey != routeKey || rule.Kind != kind {
			continue
		}
		level := phase6BuffSkillLevel(snapshot, rule.SkillID)
		if level <= 0 {
			continue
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
func (b *Bot) phase6BuffStateOf(snapshot ServerSnapshot, rule gsfightplan.BuffRule,
	selfNpcID uint32, now time.Time) phase6BuffStateKind {
	affectedIDs := []uint32{selfNpcID}
	if rule.Kind == gsfightplan.BuffTeam {
		affectedIDs = affectedIDs[:0]
		for _, member := range snapshot.Organization.Team.Members {
			if member.PlayerID == 0 || member.PlayerID == snapshot.Character.RoleID {
				continue
			}
			entity, visible := b.world.EntityByPlayerID(member.PlayerID)
			if !visible || entity.ID == 0 {
				return buffStateMissing
			}
			affectedIDs = append(affectedIDs, entity.ID)
		}
		if len(affectedIDs) == 0 {
			return buffStateMissing
		}
	}

	window := false
	for _, affectedID := range affectedIDs {
		state := phase6EffectState(snapshot.Combat.States, affectedID, rule, now)
		if state == buffStateMissing {
			return buffStateMissing
		}
		if state == buffStateWindow {
			window = true
		}
	}
	if window {
		return buffStateWindow
	}
	return buffStatePresent
}

func phase6EffectState(states []gscombat.TrackedState, affectedID uint32, rule gsfightplan.BuffRule,
	now time.Time) phase6BuffStateKind {

	effectSkills := rule.EffectSkillIDs
	if len(effectSkills) == 0 {
		effectSkills = []int32{rule.SkillID}
	}
	for _, state := range states {
		if state.Key.AffectedID != affectedID || !phase6EffectSkillMatches(effectSkills, state.Key.SkillID) {
			continue
		}
		switch state.Knowledge {
		case gscombat.StatePresent:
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
	for _, effectSkill := range effectSkills {
		if effectSkill == int32(skillID) {
			return true
		}
	}
	return false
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
	if phase6AuthoritativePartySize(snapshot) != phase6BuffPartyTeamSize {
		return false
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.ID == 0 || self.Dead || self.ID != character.NpcID {
		return false
	}
	if character.MovingKnown && character.Moving {
		return false
	}
	for _, member := range team.Members {
		if member.PlayerID == 0 || member.PlayerID == character.RoleID {
			continue
		}
		// World snapshot chỉ chứa thực thể đang ở cùng map với bot, nên một
		// member "visible" nghĩa là đang ở đây (spec 06 §4: cùng SubWorldID).
		entity, visible := b.world.EntityByPlayerID(member.PlayerID)
		if !visible || entity.Dead {
			return false
		}
	}
	return true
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

// phase6BuffCooldown đọc hồi chiêu của skill từ đường cong sinh từ setting
// server (đơn vị giây, gsfightplan.Curve).
func (b *Bot) phase6BuffCooldown(skillID int32, level int32) time.Duration {
	// Thanh Phong Phu's generated cooldown is empty, but its authoritative
	// qingfengfu state lasts at least 180 seconds. Keep a local floor so a
	// delayed/missing S2C135 state cannot make the bot recast it continuously.
	if skillID == 177 {
		return 180 * time.Second
	}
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

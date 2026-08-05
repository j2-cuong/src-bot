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

type phase6CanaryCastPlan struct {
	signature  gscombat.CastSignature
	packet     []byte
	skillLevel int32
	rangeMPS   uint32
	target     gsworld.Entity
}

func (b *Bot) registerPhase6CastTask() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return nil
	}
	if !senderPacketBudgetEnabled(b.send) {
		b.log.Error("COMBAT_CAST_DISABLED", "reason", "packet_budget_unconfigured", "outbound", false)
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureCombatCast)
	if !ok {
		return fmt.Errorf("phase6 cast definition missing")
	}
	definition.Dependencies = []TaskID{}
	definition.RequiredSnapshots = []SnapshotKind{
		SnapshotCharacter, SnapshotWorld, SnapshotSkills, SnapshotEquipment, SnapshotTeam,
	}
	definition.RequiredLeases = []LeaseKind{LeaseAction}
	definition.ConflictsWithItemWorkflow = true
	return b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6Cast,
		Step:       b.stepPhase6Cast,
	})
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
	if context.Now.Before(b.phase6CastNextAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "cast_global_floor",
			BlockReason: "next_eligible_at", NextEligibleAt: b.phase6CastNextAt}
	}
	plan, status, reason := b.phase6CanaryCastPlan(snapshot, context.Now)
	if status != TaskStatusReady {
		return TaskEvaluation{Status: status, TriggerReason: "canary_cast_guard", BlockReason: reason}
	}
	if retryAt, blocked := b.phase6CastFSM.RetryAt(plan.signature, context.Now); blocked {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "cast_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: retryAt,
			PeriodKey: phase6CastPeriod(plan.signature)}
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "canary_cast_ready",
		PeriodKey: phase6CastPeriod(plan.signature), Result: "state_selected"}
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
		return b.finishPhase6CastTerminal(context.Now, terminal)
	}
	if context.Now.Before(b.phase6CastNextAt) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_global_floor",
			NextEligibleAt: b.phase6CastNextAt}
	}
	plan, status, reason := b.phase6CanaryCastPlan(snapshot, context.Now)
	if status != TaskStatusReady {
		return TaskStepResult{Status: status, TriggerReason: "canary_cast_guard", BlockReason: reason}
	}
	if retryAt, blocked := b.phase6CastFSM.RetryAt(plan.signature, context.Now); blocked {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_signature_quarantined",
			BlockReason: "late_receipt_window", NextEligibleAt: retryAt,
			PeriodKey: phase6CastPeriod(plan.signature)}
	}
	timeout := b.config.CombatCastTimeout
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	attempt, err := b.phase6CastFSM.Begin(plan.signature, len(plan.packet), context.Now, context.Now.Add(timeout))
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_reserve_failed",
			BlockReason: err.Error(), Result: "failed_safe"}
	}
	if b.send == nil {
		b.phase6CastFSM.CancelUnsent(attempt.ID)
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "cast_sender_unavailable"}
	}
	if err := b.send.Send(plan.packet); err != nil {
		if SendThrottled(err) {
			b.phase6CastFSM.CancelUnsent(attempt.ID)
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "cast_send_throttled",
				BlockReason: "packet_circuit_breaker", NextEligibleAt: context.Now.Add(taskPollInterval),
				PeriodKey: phase6CastPeriod(plan.signature), Result: "not_sent_retry"}
		}
		failedAt := time.Now()
		b.phase6CastFSM.MarkSendUncertain(attempt.ID, failedAt)
		_, _ = b.phase6CastFSM.TakeTerminal()
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "cast_send_uncertain",
			BlockReason: err.Error(), NextEligibleAt: failedAt.Add(b.castQuarantineDuration()),
			PeriodKey: phase6CastPeriod(plan.signature), Result: "transport_result_unknown"}
	}
	sentAt := time.Now()
	updated, marked := b.phase6CastFSM.MarkSent(attempt.ID, sentAt, sentAt.Add(timeout))
	if !marked {
		b.phase6CastFSM.Abort(sentAt, "sent_attempt_tracking_lost")
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "cast_tracking_lost",
			BlockReason: "packet_sent_without_trackable_attempt", Result: "failed_safe"}
	}
	attempt = updated
	b.log.Event("COMBAT_CAST_SENT",
		"attempt_id", attempt.ID, "skill_id", plan.signature.SkillID, "skill_level", plan.skillLevel,
		"target_npc_id", plan.signature.TargetNpcID, "combat_generation", plan.signature.Generation,
		"range_mps", plan.rangeMPS, "distance_sq", phase6DistanceSquared(snapshot.Character.Position, plan.target.Position),
		"anti_bot_key_zero", true, "outbound", true)
	return TaskStepResult{
		Status: TaskStatusWaitingReceipt, TriggerReason: "cast_packet_sent",
		NextEligibleAt:   phase6CastPollAt(context.Now, attempt.Deadline),
		PendingOperation: fmt.Sprintf("cast:%d", attempt.ID),
		PeriodKey:        phase6CastPeriod(plan.signature), Result: "outbound_pending",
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
	return !target.Dead && (!target.HasVitals || target.CurrentLife > 0)
}

func (b *Bot) finishPhase6CastTerminal(now time.Time, terminal gscombat.CastTerminal) TaskStepResult {
	next := now.Add(b.castFloorDuration())
	status := TaskStatusCooldown
	trigger := "cast_receipt_confirmed"
	result := "authoritative_receipt"
	level := "summary"
	if retryAt, blocked := b.phase6CastFSM.RetryAt(terminal.Attempt.Signature, now); blocked && retryAt.After(next) {
		next = retryAt
	}
	switch terminal.Kind {
	case gscombat.CastTerminalReceipt:
	case gscombat.CastTerminalFailure:
		trigger = "cast_rejected"
		result = "authoritative_failure"
		level = "error"
		failureBackoff := now.Add(3 * time.Second)
		if failureBackoff.After(next) {
			next = failureBackoff
		}
	case gscombat.CastTerminalTimeout:
		trigger = "cast_receipt_timeout"
		result = "timeout_not_success"
		level = "error"
	case gscombat.CastTerminalAborted:
		trigger = "cast_aborted"
		result = "invalidated"
		level = "error"
	}
	b.phase6CastNextAt = next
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
	if level == "error" {
		b.log.Error("COMBAT_CAST_TERMINAL", fields...)
	} else {
		b.log.Event("COMBAT_CAST_TERMINAL", fields...)
	}
	return TaskStepResult{Status: status, TriggerReason: trigger, NextEligibleAt: next,
		PeriodKey: phase6CastPeriod(terminal.Attempt.Signature), Result: result,
		Receipt: string(terminal.Kind)}
}

func (b *Bot) phase6CanaryCastPlan(snapshot ServerSnapshot, now time.Time) (phase6CanaryCastPlan, TaskStatus, string) {
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction != phase6CanaryFaction || character.Route != phase6CanaryRoute {
		return phase6CanaryCastPlan{}, TaskStatusNotApplicable, "canary_route_state_mismatch"
	}
	if !character.LevelKnown || character.Level < 10 || character.Level > 49 {
		return phase6CanaryCastPlan{}, TaskStatusNotApplicable, "canary_level_band_mismatch"
	}
	if !character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked ||
		character.CombatGeneration == 0 {
		return phase6CanaryCastPlan{}, TaskStatusParked, "combat_lifecycle_blocked"
	}
	if !character.PositionKnown || !character.MovingKnown || character.Moving ||
		!character.DoingKnown || !phase6DoingAtRest(character.Doing) {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "self_not_stably_stationary"
	}
	if !character.SafeZoneKnown {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "safe_zone_unknown"
	}
	if character.SafeZone {
		return phase6CanaryCastPlan{}, TaskStatusParked, "safe_zone"
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "skill_snapshot_unknown"
	}
	skillLevel, skillReady := phase6CanarySkillReady(snapshot)
	if !skillReady {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "canary_skill_not_authoritatively_ready"
	}
	rule, profile, verified := phase6CanarySkillDefinition(character.Level)
	if !verified {
		return phase6CanaryCastPlan{}, TaskStatusFailedSafe, "canary_skill_definition_invalid"
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	if !weaponKnown || int16(weaponCategory) != profile.WeaponLimit {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "canary_weapon_state_mismatch"
	}
	if !snapshot.Organization.Team.Meta.Known {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "party_snapshot_unknown"
	}
	partySize := phase6AuthoritativePartySize(snapshot)
	partyMax := b.config.CombatCanaryPartyMax
	if partyMax < 2 {
		partyMax = 3
	} else if partyMax > 3 {
		partyMax = 3
	}
	if !snapshot.Organization.Team.InTeam || partySize < 2 || partySize > partyMax {
		return phase6CanaryCastPlan{}, TaskStatusNotApplicable, "canary_party_size_mismatch"
	}
	registrySnapshot, member, partyKnown := b.observePhase6Party(snapshot, now)
	if !partyKnown || !registrySnapshot.HasOwner || !registrySnapshot.HasTarget ||
		member.PlayerID == 0 || !registrySnapshot.Target.ValidAt(now) {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "shared_target_lease_unavailable"
	}
	if !b.phase6TargetLeaseValid(snapshot, registrySnapshot.Target, now) {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "shared_target_invalid"
	}
	targetID := registrySnapshot.Target.TargetNpcID
	if targetID == 0 || targetID > math.MaxInt32 {
		return phase6CanaryCastPlan{}, TaskStatusFailedSafe, "target_id_out_of_wire_range"
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.ID != character.NpcID || self.PlayerID != character.RoleID ||
		self.Generation != character.CombatGeneration {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "self_identity_fence_failed"
	}
	target, targetKnown := b.world.Entity(targetID)
	if !targetKnown || target.Generation != character.CombatGeneration {
		return phase6CanaryCastPlan{}, TaskStatusWaitingData, "target_position_unknown"
	}
	rangeMPS := uint32(rule.AttackRadiusMPS)
	if rangeMPS == 0 || rangeMPS > phase6SafeCastMax {
		rangeMPS = phase6SafeCastMax
	}
	if !phase6WithinRange(character.Position, target.Position, rangeMPS) {
		return phase6CanaryCastPlan{}, TaskStatusParked, "target_out_of_canary_range"
	}
	signature := gscombat.CastSignature{
		Generation: character.CombatGeneration, LauncherID: character.NpcID,
		SkillID: phase6CanarySkillID, TargetNpcID: targetID,
	}
	packet := gscombat.BuildCast(gscombat.CastRequest{
		AntiBotKey: 0, MpsY: int32(targetID), SkillID: int32(phase6CanarySkillID), MpsX: -1,
	})
	return phase6CanaryCastPlan{
		signature: signature, packet: packet, skillLevel: skillLevel,
		rangeMPS: rangeMPS, target: target,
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

func phase6WithinRange(left, right gsworld.Position, radius uint32) bool {
	dx := int64(left.X) - int64(right.X)
	dy := int64(left.Y) - int64(right.Y)
	limit := int64(radius)
	if dx < -limit || dx > limit || dy < -limit || dy > limit {
		return false
	}
	return dx*dx+dy*dy <= limit*limit
}

func phase6DistanceSquared(left, right gsworld.Position) uint64 {
	dx := int64(left.X) - int64(right.X)
	dy := int64(left.Y) - int64(right.Y)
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

func (b *Bot) castFloorDuration() time.Duration {
	if b.config.CombatCastFloor >= time.Second {
		return b.config.CombatCastFloor
	}
	return time.Second
}

func (b *Bot) castQuarantineDuration() time.Duration {
	if b.config.CombatCastQuarantine > 0 {
		return b.config.CombatCastQuarantine
	}
	return 4 * time.Second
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

package botbehavior

import (
	"errors"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

var errPhase6CombatDefinitionMissing = errors.New("phase6 combat definition missing")

// Các hằng số vận hành của CombatController (spec 05 §3, spec 04 §3.1).
const (
	// phase6CombatApproachMargin là khoảng dừng trước tầm thi triển khi tiến
	// vào: dừng sớm hơn tầm một chút để chuyển trạng thái mượt.
	phase6CombatApproachMargin uint32 = 12
	// Keep the final movement proof inside the approach margin so arrival also
	// proves the bot entered cast range.
	phase6CombatApproachFinalRadius = 8.0
	// Small target movements should not rebuild a route or emit another run leg.
	phase6CombatApproachRepathThreshold = float64(2 * mapdata.CellSize)
)

// phase6CombatState là 6 trạng thái của CombatController (spec 05 §3.2).
type phase6CombatState string

const (
	phase6CombatDisabled   phase6CombatState = "disabled"
	phase6CombatIdle       phase6CombatState = "idle"
	phase6CombatBuffing    phase6CombatState = "buffing"
	phase6CombatEngaged    phase6CombatState = "engaged"
	phase6CombatDead       phase6CombatState = "dead"
	phase6CombatRecovering phase6CombatState = "recovering"
)

// 20 mã lý do của CombatController (spec 05 §3.2). Lý do là chuỗi cố định để
// log và scheduler đối chiếu được; không phải thông báo cho người dùng.
const (
	phase6CombatReasonDisabled             = "DISABLED"
	phase6CombatReasonSafeZone             = "SAFE_ZONE"
	phase6CombatReasonLifecycleBlocked     = "LIFECYCLE_BLOCKED"
	phase6CombatReasonDead                 = "DEAD"
	phase6CombatReasonReviving             = "REVIVING"
	phase6CombatReasonPostReviveRecovering = "POST_REVIVE_RECOVERING"
	phase6CombatReasonBuffing              = "BUFFING"
	phase6CombatReasonNoTarget             = "NO_TARGET"
	phase6CombatReasonTargetBanned         = "TARGET_BANNED"
	phase6CombatReasonTargetUnreachable    = "TARGET_UNREACHABLE"
	phase6CombatReasonRouteMismatch        = "ROUTE_MISMATCH"
	phase6CombatReasonSkillUnlearned       = "SKILL_UNLEARNED"
	phase6CombatReasonAllForbidden         = "ALL_FORBIDDEN"
	phase6CombatReasonSkillForbidden       = "SKILL_FORBIDDEN"
	phase6CombatReasonWeaponMismatch       = "WEAPON_MISMATCH"
	phase6CombatReasonCooldown             = "COOLDOWN"
	phase6CombatReasonRangeOutside         = "RANGE_OUTSIDE"
	phase6CombatReasonMovementLeaseHeld    = "MOVEMENT_LEASE_HELD"
	phase6CombatReasonSkillStateUnknown    = "SKILL_STATE_UNKNOWN"
	phase6CombatReasonStandingBy           = "STANDING_BY"
)

// phase6CombatControllerState tính trạng thái hiện tại của controller từ
// snapshot (pure function, không giữ state phiên). Lý do chi tiết đi kèm để
// reconcile/step ghi log đúng nguồn chặn.
func (b *Bot) phase6CombatControllerState(snapshot ServerSnapshot, now time.Time) (phase6CombatState, string) {
	state, reason := b.phase6CombatControllerStateUnbounded(snapshot, now)
	// Engaged quota accounts only for an in-flight cast or buff. Approach must
	// never acquire or retain an already-granted slot while waiting for movement.
	// A denied cast/buff may still be in the FIFO waiter queue. Only release an
	// actually granted stale owner here; waiter cleanup is handled by its TTL or
	// by the owning cast/buff path.
	if b != nil && b.phase6EngagedClaimed && !b.phase6CombatAttemptPending() {
		b.releasePhase6Engaged()
	}
	return state, reason
}

func (b *Bot) phase6CombatControllerStateUnbounded(snapshot ServerSnapshot, now time.Time) (phase6CombatState, string) {
	if b == nil {
		return phase6CombatDisabled, phase6CombatReasonDisabled
	}
	character := snapshot.Character
	if !character.LifeStateKnown {
		return phase6CombatDisabled, phase6CombatReasonSkillStateUnknown
	}
	switch character.LifeState {
	case CharacterLifeDead:
		return phase6CombatDead, phase6CombatReasonDead
	case CharacterLifeReviving:
		return phase6CombatRecovering, phase6CombatReasonReviving
	}
	if b.lifecycleBlocked {
		return phase6CombatRecovering, phase6CombatReasonLifecycleBlocked
	}
	if b.postRevivePending {
		return phase6CombatRecovering, phase6CombatReasonPostReviveRecovering
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending {
			return phase6CombatBuffing, phase6CombatReasonBuffing
		}
	}
	if character.SafeZoneKnown && character.SafeZone {
		return phase6CombatIdle, phase6CombatReasonSafeZone
	}
	if character.CombatGeneration == 0 || !character.IdentityKnown || character.Faction == 0 || character.Route == 0 {
		return phase6CombatIdle, phase6CombatReasonRouteMismatch
	}
	_, status, reason := b.phase6CombatMovementPlan(snapshot, now)
	if status == TaskStatusReady {
		return phase6CombatEngaged, reason
	}
	switch reason {
	case "rotation_cooldown", "rotation_no_rule_ready":
		return phase6CombatIdle, phase6CombatReasonCooldown
	case "rotation_target_unavailable":
		return phase6CombatIdle, phase6CombatReasonNoTarget
	case "all_skills_forbidden":
		return phase6CombatIdle, phase6CombatReasonAllForbidden
	case "skill_forbid_unknown", "skill_snapshot_unknown", "weapon_state_unknown", "safe_zone_unknown":
		return phase6CombatIdle, phase6CombatReasonSkillStateUnknown
	}
	return phase6CombatIdle, phase6CombatReasonStandingBy
}

func (b *Bot) phase6CombatMovementPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	if b == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "combat_unconfigured"
	}
	worldRevision := uint64(0)
	if b.world != nil {
		worldRevision = b.world.Revision()
	}
	key := phase6CombatPlanKey(snapshot, now, worldRevision)
	if b.phase6CombatPlanCache.matches(key) && b.phase6CombatPlanCache.movementValid {
		cache := &b.phase6CombatPlanCache
		return cache.movementPlan, cache.movementStatus, cache.movementReason
	}
	castPlan, castStatus, castReason := b.phase6CombatCastPlan(snapshot, now)
	if castStatus == TaskStatusReady {
		return b.cachePhase6CombatMovement(key, castPlan, castStatus, castReason)
	}
	approachPlan, approachStatus, approachReason := b.phase6RotationApproachPlan(snapshot, now)
	if approachStatus == TaskStatusReady {
		return b.cachePhase6CombatMovement(key, approachPlan, approachStatus, "rotation_approach_ready")
	}
	if castStatus != TaskStatusNotApplicable {
		return b.cachePhase6CombatMovement(key, castPlan, castStatus, castReason)
	}
	return b.cachePhase6CombatMovement(key, approachPlan, approachStatus, approachReason)
}

func (b *Bot) cachePhase6CombatMovement(key phase6CombatPlanCacheKey, plan Phase6CastPlan,
	status TaskStatus, reason string) (Phase6CastPlan, TaskStatus, string) {
	cache := &b.phase6CombatPlanCache
	if !cache.matches(key) {
		*cache = phase6CombatPlanCache{key: key}
	}
	cache.movementValid = true
	cache.movementPlan, cache.movementStatus, cache.movementReason = plan, status, reason
	return plan, status, reason
}

// registerPhase6CombatApproachTask đăng ký task di chuyển của CombatController
// (approach/reposition/leash). Chỉ chạy khi cả shadow lẫn cast được bật.
func (b *Bot) registerPhase6CombatApproachTask() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureCombatApproach)
	if !ok {
		return errPhase6CombatDefinitionMissing
	}
	definition.Dependencies = []TaskID{}
	definition.Priority = 2230
	definition.RequiredSnapshots = []SnapshotKind{
		SnapshotCharacter, SnapshotWorld, SnapshotSkills, SnapshotEquipment, SnapshotTeam,
	}
	definition.RequiredLeases = []LeaseKind{LeaseMovement}
	definition.ConflictsWithItemWorkflow = false
	return b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6CombatApproach,
		Step:       b.stepPhase6CombatApproach,
		CombatLane: true,
	})
}

// phase6ApproachRangeMPS là khoảng cách mà nhánh TIẾN VÀO phải đi tới, tính
// theo biên an toàn 90% của client gốc (libscriptfuns_ai.cpp:69; server thì kiểm
// ở đúng 100% — xem hai vế ở phase6ClientCastRangeMPS).
//
// Không dùng thẳng tầm của chiêu đang sẵn sàng. Chiêu sẵn sàng chỉ nói "đứng
// đây bắn được cái này"; chỗ đứng phải trả lời "đứng đây thì chạy được CẢ vòng
// chiêu". Hai câu đó lệch nhau nhiều nhất ở route cận chiến có một chiêu khống
// chế tầm xa mở đầu — xem phase6RouteEngageRangeMPS để biết số liệu của
// Thiên Vương Thương.
//
// Chỉ được siết VÀO, không bao giờ nới RA: dừng gần hơn tầm chiêu thì mọi cổng
// ra đòn đều thoả, còn dừng xa hơn chính là công thức livelock "chân dừng ở
// vành ngoài, tay không bao giờ bắn".
func phase6ApproachRangeMPS(plan Phase6CastPlan, faction, route, level uint8) uint32 {
	// Tiến vào dừng ở 90% tầm (auto-AI client, libscriptfuns_ai.cpp:69); cổng ra
	// đòn thì kiểm ở 100% (phase6ClientCastRangeMPS) — dừng điểm nằm TRONG cổng
	// ra đòn nên hai thước không thể đánh nhau.
	castRange := phase6ClientApproachRangeMPS(plan.RangeMPS)
	engage := phase6RouteEngageRangeMPS(faction, route, level)
	if engage == 0 {
		return castRange
	}
	if engageRange := phase6ClientApproachRangeMPS(engage); engageRange < castRange {
		return engageRange
	}
	return castRange
}

func (b *Bot) reconcilePhase6CombatApproach(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if b.phase6SurvivalBlocksCombat(snapshot, context.Now) {
		return taskParked("combat_survival_active")
	}
	if reason := b.phase6ContextBlockReason(snapshot, context.Now); reason != "" {
		if context.State.PendingOperation == "combat_approach" && b.mover != nil {
			b.mover.Stop(context.Now, reason)
		}
		return taskParked(reason)
	}
	if b.onboardingProgressionBlocked() &&
		!b.phase6PriorityCombatOwner(context.Now) && !b.phase6ImmediateCombatTarget(snapshot, context.Now) &&
		context.State.Status != TaskStatusWaitingReceipt {
		return taskParked("onboarding_active")
	}
	state, reason := b.phase6CombatControllerState(snapshot, context.Now)
	if state != phase6CombatEngaged {
		return TaskEvaluation{Status: TaskStatusNotApplicable, TriggerReason: "combat_state_standby",
			BlockReason: "combat_state_" + string(state) + ":" + reason}
	}
	// Movement planning dùng đúng rotation READY kế tiếp, nhưng không bắt mục
	// tiêu phải nằm trong tầm trước khi xin lease di chuyển.
	plan, status, planReason := b.phase6CombatMovementPlan(snapshot, context.Now)
	if status != TaskStatusReady {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "combat_horizon_closed",
			BlockReason: planReason, NextEligibleAt: context.Now.Add(taskPollInterval)}
	}
	target := plan.Target
	distance := phase6DistanceSquared(snapshot.Character.Position, target.Position)
	// Cùng một thước với cổng ra đòn: xem phase6ClientCastRangeMPS. Nếu nhánh
	// tiến vào công nhận "đã trong tầm" ở 100% tầm mà nhánh ra đòn chỉ chấp nhận
	// 90%, thì chân dừng ở vành ngoài còn tay thì không bao giờ bắn — hai thước
	// đo lệch nhau, đúng kiểu livelock đã gặp ở các vòng trước.
	approachRange := phase6ApproachRangeMPS(plan, snapshot.Character.Faction,
		snapshot.Character.Route, snapshot.Character.Level)
	// plan.IgnoreDistance KHÔNG còn được coi là "đã trong tầm". Xem ghi chú tại
	// needsRange trong phase6RouteCombatPolicyFor: cột đó chỉ nói server không
	// chặn lúc bấm, và dùng nó ở đây là lý do Thúy Yên Đao chưa bao giờ áp sát —
	// nhánh tiến vào thoát ra ngay từ dòng này nên không có một lệnh đi nào được
	// phát.
	if distance <= phase6DistanceSquaredLimit(approachRange) {
		if _, intentStatus, _ := b.phase6EngagementIntent(snapshot, context.Now); intentStatus != TaskStatusReady &&
			context.State.PendingOperation != "combat_approach" {
			return taskNotApplicable("combat_skill_not_ready_in_range")
		}
		if snapshot.Character.MountedKnown && snapshot.Character.Mounted &&
			!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) {
			return taskReadyWithLeases("combat_dismount_due", []LeaseKind{LeaseMovement})
		}
		if b.mover != nil && b.mover.Busy() {
			return taskReadyWithLeases("combat_approach_settle_due", []LeaseKind{LeaseMovement})
		}
		// Đã trong tầm — cast task lo phần thi triển, controller đứng yên.
		return taskNotApplicable("combat_in_cast_range")
	}
	// A bot that must move is no longer an immediate cast contender. Release a
	// stale granted slot, but leave any denied FIFO waiter for its owning cast or
	// buff task to refresh/expire.
	if b.phase6EngagedClaimed && !b.phase6CombatAttemptPending() {
		b.releasePhase6Engaged()
	}
	withinLeash, leashKnown := b.phase6CombatTargetWithinLeaderLeash(snapshot, context.Now, target)
	if !leashKnown {
		return taskWaitingData("combat_leader_anchor_unknown")
	}
	if !withinLeash {
		// Mức 3 — leash break: mục tiêu rời xa quá dây xích cứng. Không đuổi;
		// bỏ mục tiêu, để follow/traveler đưa về vị trí đội.
		b.phase6RotationHoldNpcID = 0
		b.phase6RotationHoldSince = time.Time{}
		b.logPhase6LeashBreak(target.ID, context.Now)
		return taskNotApplicable("combat_leash_break")
	}
	return taskReadyWithLeases("combat_approach_due", []LeaseKind{LeaseMovement})
}

func (b *Bot) logPhase6LeashBreak(targetNpcID uint32, now time.Time) {
	if b == nil || b.log == nil || targetNpcID == 0 {
		return
	}
	if b.phase6LeashBreakLogTarget == targetNpcID &&
		!b.phase6LeashBreakLogAt.IsZero() && now.Sub(b.phase6LeashBreakLogAt) < 2*time.Second {
		return
	}
	b.phase6LeashBreakLogTarget = targetNpcID
	b.phase6LeashBreakLogAt = now
	b.log.Event("COMBAT_LEASH_BREAK", "target_npc_id", targetNpcID, "outbound", false)
}

func (b *Bot) stepPhase6CombatApproach(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if b.phase6SurvivalBlocksCombat(snapshot, context.Now) {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "combat_survival_active",
			BlockReason: "combat_survival_active"}
	}
	now := context.Now
	if reason := b.phase6ContextBlockReason(snapshot, context.Now); reason != "" {
		if context.State.PendingOperation == "combat_approach" && b.mover != nil {
			b.mover.Stop(context.Now, reason)
		}
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "combat_approach_context_blocked", BlockReason: reason}
	}
	if b.onboardingProgressionBlocked() &&
		!b.phase6PriorityCombatOwner(context.Now) && !b.phase6ImmediateCombatTarget(snapshot, context.Now) &&
		context.State.PendingOperation == "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "onboarding_active",
			BlockReason: "onboarding_owns_combat_admission"}
	}
	state, reason := b.phase6CombatControllerState(snapshot, now)
	if state != phase6CombatEngaged {
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "combat_state_standby",
			BlockReason: "combat_state_" + string(state) + ":" + reason}
	}
	plan, status, planReason := b.phase6CombatMovementPlan(snapshot, now)
	if status != TaskStatusReady {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "combat_horizon_closed",
			BlockReason: planReason, NextEligibleAt: now.Add(taskPollInterval)}
	}
	b.claimMovementLease(TaskIDFutureCombatApproach, context)
	distance := phase6DistanceSquared(snapshot.Character.Position, plan.Target.Position)
	// Cùng một thước với cổng ra đòn: xem phase6ClientCastRangeMPS. Nếu nhánh
	// tiến vào công nhận "đã trong tầm" ở 100% tầm mà nhánh ra đòn chỉ chấp nhận
	// 90%, thì chân dừng ở vành ngoài còn tay thì không bao giờ bắn — hai thước
	// đo lệch nhau, đúng kiểu livelock đã gặp ở các vòng trước.
	approachRange := phase6ApproachRangeMPS(plan, snapshot.Character.Faction,
		snapshot.Character.Route, snapshot.Character.Level)
	if distance <= phase6DistanceSquaredLimit(approachRange) {
		if _, intentStatus, _ := b.phase6EngagementIntent(snapshot, now); intentStatus != TaskStatusReady {
			// Chỉ kết thúc hành trình approach của chính task; không giành
			// Follow/ngựa để rồi không có chiêu nào thi triển được.
			if context.State.PendingOperation == "combat_approach" && b.mover != nil {
				b.mover.Stop(now, "combat_approach_arrived_without_ready_skill")
			}
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "combat_skill_not_ready_in_range"}
		}
		// VÀO TỚI TẦM LÀ DỪNG CHÂN, không đi nốt chặng còn lại.
		//
		// Bản cũ bắt đi hết hành trình đã nhận rồi mới cho bắn, với một đáy chờ
		// 1,5 giây. Nhưng đi thêm vài bước khi mục tiêu đã nằm trong tầm không
		// đổi được gì, mà cái giá thì đo được: chừng nào Mover còn bận,
		// phase6FreshCastBlockReason trả "movement_in_progress" và không đòn nào
		// được bắn.
		//
		// Đo trên log 30/08/2026: 1.010 trong 1.573 dòng PK_IDLE_WITH_TARGET
		// (64%) mang đúng block_reason=movement_in_progress, và
		// FUTURE_COMBAT_APPROACH vào trạng thái combat_approach_settling 2.714
		// lần — mỗi lần là một quãng đứng trong tầm mà không ra chiêu. Đó là
		// "nhìn thấy npc nhưng nó không ra chiêu luôn mà phải chờ khoảng 1s".
		//
		// An toàn vì hai thước đo đã khớp: approachRange dùng đúng
		// phase6ClientCastRangeMPS (90% tầm) như cổng ra đòn, nên dừng ở đây
		// nghĩa là ĐÃ ở trong tầm bắn thật, không phải đứng sát vành ngoài.
		if b.mover != nil && b.mover.Busy() {
			b.mover.Stop(now, "combat_in_cast_range")
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "combat_approach_settled",
				NextEligibleAt: now}
		}
		if b.mover != nil && b.mover.MountedKnown() && b.mover.Mounted() &&
			!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) {
			// Dismount only after reaching cast range; doing it while approaching
			// would make the generic mover mount again before sending its run leg.
			b.mover.DismountAndHold(now, DismountOwnerCombat, "combat_cast_range")
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "combat_dismount_pending",
				NextEligibleAt: now.Add(taskPollInterval), PendingOperation: "combat_dismount",
				RetainLeases: []LeaseKind{LeaseMovement}}
		}
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "combat_in_cast_range"}
	}
	if b.phase6EngagedClaimed && !b.phase6CombatAttemptPending() {
		b.releasePhase6Engaged()
	}
	withinLeash, leashKnown := b.phase6CombatTargetWithinLeaderLeash(snapshot, now, plan.Target)
	if !leashKnown {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "combat_leader_anchor_unknown"}
	}
	if !withinLeash {
		b.phase6RotationHoldNpcID = 0
		b.phase6RotationHoldSince = time.Time{}
		if b.mover != nil && b.mover.Busy() {
			b.mover.Stop(now, "combat_leash_break")
		}
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "combat_leash_break"}
	}
	character := snapshot.Character
	destination, ok := b.phase6CombatApproachDestination(character.Position, plan.Target.Position,
		approachRange)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "combat_position_unstable",
			BlockReason: "self_or_target_position_invalid"}
	}
	// Chân chỉ được đi trong vành quanh tâm đội hình, và bán kính vành phụ thuộc
	// NGỮ CẢNH. Xem phase6MoveLeashRadius.
	moveLeash := b.phase6MoveLeashRadius(snapshot, now)
	if self, selfKnown := b.world.Self(); selfKnown {
		if _, anchor, _, _, anchorKnown := b.phase6CombatLeaderAnchor(
			snapshot, now, self, b.world.Revision()); anchorKnown {

			// Điểm dừng tính theo approachRange (siết vào), nhưng câu hỏi "đứng
			// trên vành có với tới không" phải hỏi bằng tầm của chính chiêu sắp
			// bắn. Hỏi bằng approachRange thì một con quái mà chiêu tầm xa vẫn
			// bắn tới bị loại oan, và route cận chiến có chiêu mở đầu tầm xa mất
			// sạch lớp mục tiêu ở rìa bãi.
			clamped, reachable := b.phase6ClampApproachToMoveLeash(anchor, destination,
				plan.Target.Position, phase6ClientCastRangeMPS(plan.RangeMPS), moveLeash)
			if !reachable {
				// Loại tạm thay vì đứng chờ: bộ chọn mục tiêu dùng dây xích RỘNG
				// hơn nên nó sẽ đề cử lại đúng con này ở nhịp sau, và hai thước đo
				// lệch nhau là công thức của livelock.
				b.phase6BanTarget(plan.Target.ID, now)
				b.phase6RotationHoldNpcID = 0
				b.phase6RotationHoldSince = time.Time{}
				if b.mover != nil && b.mover.Busy() {
					b.mover.Stop(now, "combat_move_leash")
				}
				b.log.Event("COMBAT_MOVE_LEASH_BREAK",
					"target_npc_id", plan.Target.ID,
					"anchor_x", anchor.X, "anchor_y", anchor.Y,
					"leash_mps", int(moveLeash),
					"cast_range_mps", phase6ClientCastRangeMPS(plan.RangeMPS),
					"approach_range_mps", approachRange, "outbound", false)
				return TaskStepResult{Status: TaskStatusNotApplicable,
					TriggerReason: "combat_move_leash_break"}
			}
			destination = clamped
		}
	}
	if b.mover == nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "combat_approach_refused",
			BlockReason: "mover_unavailable"}
	}
	// Route thi triển được cả vòng chiêu trên lưng ngựa thì GIỮ NGỰA khi tới
	// nơi. Mover.finishJourney tự gọi DismountAndHold khi keepMounted = false,
	// nên tham số false cũ là nguồn xuống ngựa vô cớ thứ hai bên cạnh
	// combat_cast_range ở trên — và nó bắn cho MỌI route.
	keepMounted := phase6CanFightMounted(character.Faction, character.Route, character.Level)
	goalTarget := destination
	if b.world != nil {
		goalTarget = b.mover.normalizedDestination(b.world.MapTemplateID(), destination)
	}
	if b.mover.Busy() {
		goal, goalKnown := b.mover.Goal()
		if !goalKnown || mapdata.Distance(goal, goalTarget) > phase6CombatApproachRepathThreshold {
			if b.mover.GoToWithin(now, destination, keepMounted, phase6CombatApproachFinalRadius) {
				b.log.Event("COMBAT_APPROACH_REPATH", "target_npc_id", plan.Target.ID,
					"destination_x", destination.X, "destination_y", destination.Y,
					"range_mps", plan.RangeMPS, "outbound", true)
				return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "combat_approach_repath",
					NextEligibleAt: now.Add(taskPollInterval), BlockReason: "movement_in_progress",
					PendingOperation: "combat_approach", RetainLeases: []LeaseKind{LeaseMovement}}
			}
		}
		b.mover.Tick(now)
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "combat_approach_pending",
			NextEligibleAt: now.Add(taskPollInterval), PendingOperation: "combat_approach",
			RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if !b.mover.GoToWithin(now, destination, keepMounted, phase6CombatApproachFinalRadius) {
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "combat_approach_refused",
			BlockReason: "route_unavailable"}
	}
	b.log.Event("COMBAT_APPROACH", "target_npc_id", plan.Target.ID,
		"destination_x", destination.X, "destination_y", destination.Y,
		"range_mps", plan.RangeMPS, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "combat_approach_pending",
		NextEligibleAt: now.Add(taskPollInterval), BlockReason: "movement_in_progress",
		PendingOperation: "combat_approach", RetainLeases: []LeaseKind{LeaseMovement}}
}

// phase6CombatApproachDestination tính điểm dừng: cách mục tiêu một khoảng
// bằng tầm thi triển trừ biên an toàn.
func (b *Bot) phase6CombatApproachDestination(self, target gsworld.Position, rangeMPS uint32) (mapdata.Point, bool) {
	dx := float64(int64(target.X) - int64(self.X))
	dy := float64(int64(target.Y) - int64(self.Y))
	distance := sqrtFloat(dx*dx + dy*dy)
	if distance < 1 {
		return mapdata.Point{}, false
	}
	desired := float64(rangeMPS)
	if rangeMPS > phase6CombatApproachMargin {
		desired -= float64(phase6CombatApproachMargin)
	} else {
		desired = 0
	}
	scale := desired / distance
	return mapdata.Point{
		X: int32(float64(target.X) - dx*scale),
		Y: int32(float64(target.Y) - dy*scale),
	}, true
}

// phase6TrainingMoveLeashRadius là quãng XA NHẤT nhân vật được phép DI CHUYỂN
// ra khỏi tâm đội hình để tiến vào một mục tiêu, KHI ĐANG LUYỆN CẤP.
//
// Đây là một dây xích khác với phase6LeashRadius và cố ý khác. phase6LeashRadius
// trả lời "con này có thuộc về trận đánh của đội không" — nó rộng, tới 1.500
// MPS, và phải rộng thì lớp quái ở rìa bãi mới không bị gạch. Dây xích ở đây trả
// lời một câu hoàn toàn khác: "chân được đi xa tới đâu". Trộn hai câu vào một
// con số là lý do nhân vật biến mất khỏi khung hình của đội trưởng để đuổi một
// con quái ở rìa.
//
// Lấy đúng bề rộng một region của server (512 MPS, xem formationRegionSpan): đó
// là đơn vị mà server dùng để kích hoạt npc và cũng xấp xỉ một màn hình. Cộng
// với tầm chiêu (520–800 MPS), nhân vật vẫn với tới được mọi mục tiêu trong
// khoảng 1.000–1.300 MPS quanh tâm đội hình mà không rời khung hình.
//
// Quy tắc đi kèm — và đây là phần giữ cho hai thước đo không lệch nhau: mục tiêu
// nào đứng ở chỗ mà ĐỨNG TRÊN VÀNH cũng không với tới thì bị loại tạm, chứ
// không để bộ chọn tiếp tục đề cử một con mà nhánh tiến vào vĩnh viễn từ chối.
const phase6TrainingMoveLeashRadius = float64(formationRegionSpan)

// phase6MoveLeashRadius chọn dây xích DI CHUYỂN theo NGỮ CẢNH đang chạy.
//
// Vành 512 MPS ở trên là luật của BÃI LUYỆN CẤP, nơi cả tổ đội đứng quanh một
// chỗ đứng cố định và việc đuổi theo một con quái ở rìa là hành vi sai. Áp nó
// cho mọi ngữ cảnh thì hỏng đúng những chỗ mà PK mới thật sự diễn ra:
//
//   - Tống Kim: chiến trường rộng, địch là người chơi và họ chạy. Ghim chân
//     trong một region quanh đội trưởng nghĩa là không bao giờ bắt được ai.
//   - Săn boss thế giới: cả bang vây một con boss, đội hình trải rộng hơn hẳn
//     một region và đội trưởng có thể nằm ở phía đối diện con boss.
//   - Bạch Hổ Đường: từng đợt quái sinh ra ở các điểm khác nhau trong phòng.
//   - Tự vệ: bị đánh giữa đường thì phải đánh trả tại chỗ, bất kể đội trưởng ở
//     đâu. (Nhánh này vốn đã an toàn vì phase6CombatLeaderAnchor trả về mốc
//     CỦA CHÍNH MÌNH khi selfDefense đang cầm lái, nên vành quây quanh bản thân.)
//
// Trong những ngữ cảnh đó, trả lại đúng dây xích cũ — tức là không siết gì thêm
// so với bản trước bản vá này.
//
// pkTransportRestricted là vị ngữ ĐÃ CÓ SẴN cho đúng tập ngữ cảnh này: nó gom
// rally bang hội, Bạch Hổ Đường, Tống Kim, world boss và mọi hoạt động PK của
// phase 7. Dùng lại nó thay vì chép tay một danh sách map là để không có ngữ
// cảnh thứ hai nào bị bỏ quên khi thêm hoạt động mới.
func (b *Bot) phase6MoveLeashRadius(snapshot ServerSnapshot, now time.Time) float64 {
	if b == nil {
		return phase6TrainingMoveLeashRadius
	}
	if b.pkTransportRestricted(now) || b.phase6PriorityCombatOwner(now) {
		return float64(b.phase6LeashRadius(snapshot))
	}
	return phase6TrainingMoveLeashRadius
}

// phase6ClampApproachToMoveLeash kéo điểm dừng của cú tiến vào về trong vành
// quanh tâm đội hình, và cho biết đứng ở đó có ra đòn được không.
//
// Trả về false nghĩa là mục tiêu nằm ngoài tầm với của cả vành — nơi gọi phải
// bỏ nó chứ không được đứng chờ, nếu không sẽ thành vòng lặp "chọn rồi từ chối".
func (b *Bot) phase6ClampApproachToMoveLeash(anchor gsworld.Position, destination mapdata.Point,
	target gsworld.Position, castRangeMPS uint32, leash float64) (mapdata.Point, bool) {

	dx := float64(int64(destination.X) - int64(anchor.X))
	dy := float64(int64(destination.Y) - int64(anchor.Y))
	distance := sqrtFloat(dx*dx + dy*dy)
	if distance > leash && distance >= 1 {
		scale := leash / distance
		destination = mapdata.Point{
			X: int32(float64(anchor.X) + dx*scale),
			Y: int32(float64(anchor.Y) + dy*scale),
		}
	}
	reach := float64(castRangeMPS)
	tx := float64(int64(target.X) - int64(destination.X))
	ty := float64(int64(target.Y) - int64(destination.Y))
	return destination, tx*tx+ty*ty <= reach*reach
}

func (b *Bot) phase6CombatTargetWithinLeaderLeash(snapshot ServerSnapshot, now time.Time,
	target gsworld.Entity) (bool, bool) {
	if b == nil || b.world == nil {
		return false, false
	}
	self, known := b.world.Self()
	if !known {
		return false, false
	}
	_, leaderPosition, _, _, anchorKnown := b.phase6CombatLeaderAnchor(
		snapshot, now, self, b.world.Revision(),
	)
	if !anchorKnown {
		return false, false
	}
	return phase6DistanceSquared(leaderPosition, target.Position) <=
		phase6DistanceSquaredLimit(b.phase6LeashRadius(snapshot)), true
}

// phase6LeashRadius là dây xích cứng quanh đội trưởng, nhưng KHÔNG BAO GIỜ hẹp
// hơn quãng mà chính bot được phép tiến vào để ra đòn.
//
// Hai con số này phải khớp nhau, nếu không bộ chọn mục tiêu tự mâu thuẫn: nó
// nhận ứng viên trong `SafeCastMax + ApproachBudget` tính từ nhân vật, rồi lại
// gạch chính ứng viên đó vì nó ở ngoài dây xích tính từ đội trưởng. Với route
// cận chiến (ngân sách tiến 700 MPS) và chiêu tầm 640–800, mức 1200 cố định gạt
// mất đúng lớp quái ở rìa bãi — "phạm vi đánh quái quá hẹp" ở mục 7.
func (b *Bot) phase6LeashRadius(snapshot ServerSnapshot) uint32 {
	reach := phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) +
		phase6CombatApproachBudget(snapshot.Character.Faction,
			snapshot.Character.Route, snapshot.Character.Level)
	if reach < phase6HardLeashRadius {
		return phase6HardLeashRadius
	}
	return reach
}

func phase6DistanceSquaredLimit(radius uint32) uint64 {
	limit := uint64(radius)
	return limit * limit
}

func sqrtFloat(value float64) float64 {
	if value <= 0 {
		return 0
	}
	guess := value
	for range 24 {
		guess = 0.5 * (guess + value/guess)
	}
	return guess
}

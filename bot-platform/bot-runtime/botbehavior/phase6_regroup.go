package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	// Regroup wins over approach/cast. Aura maintenance stays ahead at 2250.
	phase6RegroupPriority   = 2245
	phase6RegroupRadius     = 260
	phase6RegroupSlotRadius = 2 * mapdata.CellSize
)

type phase6RegroupKind uint8

const (
	phase6RegroupNone phase6RegroupKind = iota
	phase6RegroupMove
	phase6RegroupHold
	phase6RegroupWait
)

type phase6RegroupPlan struct {
	kind   phase6RegroupKind
	mapID  int32
	point  mapdata.Point
	reason string
}

func (b *Bot) registerPhase6RegroupTask() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow || !b.config.CombatCast {
		return nil
	}
	definition, ok := FutureTaskDefinition(TaskIDFutureCombatRegroup)
	if !ok {
		return fmt.Errorf("phase6 regroup definition missing")
	}
	definition.Dependencies = nil
	definition.Priority = phase6RegroupPriority
	definition.RequiredActivityType = ActivityNone
	definition.EventConflictPolicy = EventConflictAllow
	definition.RequiredSnapshots = []SnapshotKind{
		SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent,
	}
	definition.RequiredLeases = []LeaseKind{LeaseAction, LeaseMovement}
	definition.ConflictsWithItemWorkflow = false
	return b.scheduler.Register(TaskRegistration{
		Definition: definition,
		Reconcile:  b.reconcilePhase6Regroup,
		Step:       b.stepPhase6Regroup,
	})
}

func (b *Bot) reconcilePhase6Regroup(context TaskContext) TaskEvaluation {
	if b == nil || !b.pkTransportRestricted(context.Now) {
		if b != nil {
			b.pkRegroupPending = false
		}
		return taskNotApplicable("pk_regroup_inactive")
	}
	// The legacy rally controller already owns the battlefield movement and its
	// server-side revive queue. Do not create a second movement owner there.
	if b.rallyOwnsMovement() {
		return taskNotApplicable("rally_controller_owns_regroup")
	}
	// BHD floor/gate movement is native and death is terminal for the occurrence;
	// its controller will take the coach/exit path instead.
	if b.baiHuTang != nil && (b.baiHuTang.TransportRestricted() || b.baiHuTang.ownsActiveOccurrence()) {
		return taskNotApplicable("bhd_native_controller_owns_regroup")
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("pk_regroup_snapshot_unavailable")
	}
	plan := b.phase6RegroupPlan(snapshot, context.Now)
	switch plan.kind {
	case phase6RegroupNone:
		return taskNotApplicable(plan.reason)
	case phase6RegroupHold:
		return taskWaitingExternal(plan.reason)
	case phase6RegroupWait:
		return taskWaitingData(plan.reason)
	case phase6RegroupMove:
		return taskReadyWithLeases(plan.reason, []LeaseKind{LeaseAction, LeaseMovement})
	default:
		return taskNotApplicable("pk_regroup_unknown_plan")
	}
}

func (b *Bot) stepPhase6Regroup(context TaskStepContext) TaskStepResult {
	if b == nil || !b.pkTransportRestricted(context.Now) {
		if b != nil {
			b.pkRegroupPending = false
		}
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "pk_regroup_inactive"}
	}
	if b.rallyOwnsMovement() || b.baiHuTang != nil &&
		(b.baiHuTang.TransportRestricted() || b.baiHuTang.ownsActiveOccurrence()) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "native_movement_controller_owns_regroup"}
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "pk_regroup_snapshot_unavailable"}
	}
	plan := b.phase6RegroupPlan(snapshot, context.Now)
	if plan.kind != phase6RegroupMove {
		status := TaskStatusNotApplicable
		if plan.kind == phase6RegroupHold || plan.kind == phase6RegroupWait {
			status = TaskStatusWaitingExternal
		}
		return TaskStepResult{Status: status, TriggerReason: plan.reason}
	}
	if plan.mapID > 0 && b.world.MapTemplateID() != plan.mapID {
		if b.traveler == nil {
			return TaskStepResult{Status: TaskStatusFailedSafe,
				TriggerReason: "pk_regroup_traveler_unavailable", BlockReason: "cross_map_transport_unavailable"}
		}
		b.traveler.TickTo(context.Now, plan.mapID)
		if err := b.traveler.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "pk_regroup_transport_failed", BlockReason: err.Error(),
				NextEligibleAt: context.Now.Add(500 * time.Millisecond)}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason:    "pk_regroup_transport_pending",
			NextEligibleAt:   context.Now.Add(500 * time.Millisecond),
			PendingOperation: "pk_regroup_transport",
			RetainLeases:     []LeaseKind{LeaseAction, LeaseMovement}}
	}
	if b.mover == nil {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "pk_regroup_mover_unavailable"}
	}
	if b.mover.Busy() {
		b.mover.Tick(context.Now)
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "pk_regroup_move_pending", NextEligibleAt: context.Now.Add(300 * time.Millisecond),
			PendingOperation: "pk_regroup_move", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if self, known := b.world.Self(); known && phase6DistanceSquared(self.Position,
		gsworld.Position{X: plan.point.X, Y: plan.point.Y}) <=
		uint64(phase6RegroupRadius*phase6RegroupRadius) {
		b.pkRegroupPending = false
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "pk_regroup_arrived", NextEligibleAt: context.Now.Add(2 * time.Second),
			Result: "regrouped"}
	}
	if !b.mover.GoTo(context.Now, plan.point, true) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "pk_regroup_move_refused", BlockReason: "route_unavailable",
			NextEligibleAt: context.Now.Add(500 * time.Millisecond)}
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "pk_regroup_move_pending", NextEligibleAt: context.Now.Add(300 * time.Millisecond),
		PendingOperation: "pk_regroup_move", RetainLeases: []LeaseKind{LeaseMovement}}
}

func (b *Bot) phase6RegroupPlan(snapshot ServerSnapshot, now time.Time) phase6RegroupPlan {
	if b == nil || b.team == nil || b.world == nil || !snapshot.Organization.Team.InTeam ||
		snapshot.Organization.Team.LeaderID == 0 {
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_team_unavailable"}
	}
	if !snapshot.Character.LifeStateKnown || snapshot.Character.LifeState != CharacterLifeAlive ||
		b.lifecycleBlocked || b.postRevivePending {
		return phase6RegroupPlan{kind: phase6RegroupHold, reason: "pk_regroup_lifecycle_pending"}
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.PlayerID == 0 {
		return phase6RegroupPlan{kind: phase6RegroupWait, reason: "pk_regroup_self_unknown"}
	}
	leaderID := snapshot.Organization.Team.LeaderID
	if self.PlayerID == leaderID {
		if !b.pkRegroupPending {
			return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_leader_not_pending"}
		}
		if anchor, ok := b.phase6LivingMemberAnchor(self.PlayerID); ok {
			if phase6DistanceSquared(self.Position, anchor.position) <=
				uint64(phase6RegroupRadius*phase6RegroupRadius) {
				b.pkRegroupPending = false
				return phase6RegroupPlan{kind: phase6RegroupNone,
					reason: "pk_regroup_leader_already_with_team"}
			}
			return phase6RegroupPlan{kind: phase6RegroupMove, mapID: anchor.mapID,
				point: anchor.point, reason: "pk_regroup_leader_to_team"}
		}
		if mapID, knownMap := b.pkRegroupDestinationMap(now); knownMap &&
			b.world.MapTemplateID() != mapID {
			return phase6RegroupPlan{kind: phase6RegroupMove, mapID: mapID,
				reason: "pk_regroup_leader_transport_to_team_map"}
		}
		return phase6RegroupPlan{kind: phase6RegroupWait, reason: "pk_regroup_living_member_unknown"}
	}
	if !b.pkRegroupPending {
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_not_pending"}
	}
	leader, visible := b.world.EntityByPlayerID(leaderID)
	if visible {
		if leader.Dead || leader.Reviving || leader.HasVitals && leader.CurrentLife == 0 {
			// A dead leader is intentionally not an anchor: members hold their
			// current combat position until the leader comes back.
			return phase6RegroupPlan{kind: phase6RegroupHold, reason: "pk_regroup_leader_dead_hold"}
		}
		forwardX, forwardY := float64(leader.DeltaX), float64(leader.DeltaY)
		if forwardX == 0 && forwardY == 0 {
			forwardX = float64(leader.Position.X - self.Position.X)
			forwardY = float64(leader.Position.Y - self.Position.Y)
		}
		point := partyFormationPoint(
			mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
			forwardX, forwardY, b.config.TeamPosition, b.config.FollowDistance,
			b.config.FollowSpacing, snapshot.Character.Faction == formationTankerFaction)
		if b.follower != nil {
			point = b.follower.formationPointAtDistance(
				mapdata.Point{X: self.Position.X, Y: self.Position.Y},
				mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
				mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)},
				mapdata.Point{}, leader.Moving(), b.config.FollowDistance,
				snapshot.Character.Faction)
		}
		if phase6DistanceSquared(self.Position, gsworld.Position{X: point.X, Y: point.Y}) <=
			uint64(phase6RegroupSlotRadius*phase6RegroupSlotRadius) {
			b.pkRegroupPending = false
			return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_member_already_with_leader"}
		}
		return phase6RegroupPlan{kind: phase6RegroupMove, mapID: b.world.MapTemplateID(),
			point:  point,
			reason: "pk_regroup_member_to_leader"}
	}
	mapID, knownMap := b.pkRegroupDestinationMap(now)
	if !knownMap {
		return phase6RegroupPlan{kind: phase6RegroupWait, reason: "pk_regroup_leader_map_unknown"}
	}
	if b.world.MapTemplateID() == mapID {
		return phase6RegroupPlan{kind: phase6RegroupWait, reason: "pk_regroup_leader_snapshot_pending"}
	}
	return phase6RegroupPlan{kind: phase6RegroupMove, mapID: mapID,
		reason: "pk_regroup_member_transport_to_leader_map"}
}

func (b *Bot) phase6RegroupSupported(now time.Time) bool {
	if b == nil || !b.pkTransportRestricted(now) || b.rallyOwnsMovement() {
		return false
	}
	return b.baiHuTang == nil ||
		(!b.baiHuTang.TransportRestricted() && !b.baiHuTang.ownsActiveOccurrence())
}

// phase6RegroupCombatBlockReason is the hard PK formation gate. A visible
// enemy must not pull a revived/member bot away while it is returning to the
// team. Surviving members whose leader is dead intentionally hold and fight.
func (b *Bot) phase6RegroupCombatBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil || !b.phase6RegroupSupported(now) {
		return ""
	}
	plan := b.phase6RegroupPlan(snapshot, now)
	switch plan.kind {
	case phase6RegroupMove, phase6RegroupWait:
		return "pk_regroup_pending:" + plan.reason
	case phase6RegroupHold:
		if plan.reason == "pk_regroup_leader_dead_hold" {
			return ""
		}
		return "pk_regroup_hold:" + plan.reason
	default:
		return ""
	}
}

type phase6RegroupAnchor struct {
	mapID    int32
	position gsworld.Position
	point    mapdata.Point
}

func (b *Bot) phase6LivingMemberAnchor(selfPlayerID uint32) (phase6RegroupAnchor, bool) {
	if b == nil || b.team == nil || b.world == nil {
		return phase6RegroupAnchor{}, false
	}
	for _, member := range b.team.Members() {
		if member.PlayerID == 0 || member.PlayerID == selfPlayerID {
			continue
		}
		entity, visible := b.world.EntityByPlayerID(member.PlayerID)
		if !visible || entity.Dead || entity.Reviving || entity.HasVitals && entity.CurrentLife == 0 {
			continue
		}
		return phase6RegroupAnchor{
			mapID:    b.world.MapTemplateID(),
			position: entity.Position,
			point:    mapdata.Point{X: entity.Position.X, Y: entity.Position.Y},
		}, true
	}
	return phase6RegroupAnchor{}, false
}

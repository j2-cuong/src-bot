package botbehavior

import (
	"fmt"
	"math"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	selfDefenseWatchdog       = 2 * time.Minute
	selfDefenseTravelAttempt  = 90 * time.Second
	selfDefenseFormationLimit = 90 * time.Second
	selfDefensePKAckWait      = 5 * time.Second
	selfDefensePKRetryGap     = 2 * time.Second
	selfDefensePKEnsureGap    = 30 * time.Second
	selfDefenseResetRetryGap  = 5 * time.Second
	selfDefensePKResetTimeout = 60 * time.Second
	selfDefensePollInterval   = 500 * time.Millisecond
	selfDefenseCastDedupe     = time.Second
	selfDefenseAttackerFresh  = 10 * time.Second
	selfDefenseCombatQuiet    = 30 * time.Second
	selfDefenseTrainFresh     = 6 * time.Second
)

type selfDefenseStage uint8

const (
	selfDefenseIdle selfDefenseStage = iota
	selfDefenseStagger
	selfDefenseTravel
	selfDefenseFormation
	selfDefenseEnableButcher
	selfDefenseCombat
)

func (stage selfDefenseStage) String() string {
	switch stage {
	case selfDefenseStagger:
		return "stagger"
	case selfDefenseTravel:
		return "travel_map"
	case selfDefenseFormation:
		return "formation_move"
	case selfDefenseEnableButcher:
		return "enable_butcher"
	case selfDefenseCombat:
		return "combat_active"
	default:
		return "inactive"
	}
}

type phase6DefenseDedupeKey struct {
	mapID      int32
	launcherID uint32
	targetID   uint32
}

type selfDefenseController struct {
	bot *Bot

	incident            adminqueue.DefenseIncident
	stage               selfDefenseStage
	stageSince          time.Time
	stageDeadline       time.Time
	staggerUntil        time.Time
	ownsScheduler       bool
	travelRetries       int
	attackerLastSeenAt  time.Time
	completedGeneration uint64

	pkMode                uint8
	pkModeKnown           bool
	pkModeMapTemplateID   int32
	pkModeSubWorldID      int32
	pkValue               int32
	pkValueKnown          bool
	pkObservationSequence uint64

	pkSendAttempts int
	pkAckDeadline  time.Time
	pkNextEnsureAt time.Time

	pkResetRequestID           string
	pkResetRequestedAt         time.Time
	pkResetObservationSequence uint64
	pkResetStaleRetrySequence  uint64
	pkResetGeneration          uint64
	pkResetRetryGeneration     uint64
	pkResetRetryExpected       int32
	pkResetSubmitAttempts      int
	pkResetNextAt              time.Time
}

func newSelfDefenseController(bot *Bot) *selfDefenseController {
	return &selfDefenseController{bot: bot}
}

func (d *selfDefenseController) register() error {
	if d == nil || d.bot == nil || d.bot.scheduler == nil {
		return nil
	}
	return d.bot.scheduler.Register(TaskRegistration{
		Definition: TaskDefinition{
			TaskID: TaskIDSelfDefense, TaskGroup: TaskGroupEmergency,
			Priority:            TaskPrioritySelfDefense,
			RequiredSnapshots:   []SnapshotKind{SnapshotLogin, SnapshotCharacter, SnapshotWorld},
			RequiredLeases:      []LeaseKind{LeaseAction, LeaseMovement},
			EventConflictPolicy: EventConflictAllow,
			WatchdogTimeout:     selfDefenseWatchdog,
			Description:         "Gather the licensed fleet and defend an attacked training party",
		},
		Reconcile: d.reconcile,
		Step:      d.step,
		Recover:   d.recover,
	})
}

func (d *selfDefenseController) ObservePacket(packet gsprotocol.Packet, now time.Time) {
	if d == nil {
		return
	}
	switch packet.Protocol {
	case gspk.ProtocolNormalFlagS2C, gspk.ProtocolLegacyFlagS2C:
		flag, err := gspk.ParseNormalFlag(packet.Payload)
		if err != nil {
			return
		}
		changed := !d.pkModeKnown || d.pkMode != flag
		d.pkMode = flag
		d.pkModeKnown = true
		if d.bot != nil && d.bot.world != nil {
			d.pkModeMapTemplateID = d.bot.world.MapTemplateID()
			d.pkModeSubWorldID = d.bot.world.MapIndex()
		}
		if changed && d.bot != nil && d.bot.log != nil {
			d.bot.log.Debug("SELF_DEFENSE_PK_MODE", "mode", flag,
				"map_id", d.pkModeMapTemplateID, "subworld_id", d.pkModeSubWorldID,
				"incident_generation", d.incident.Generation)
		}
	case gspk.ProtocolPKValueS2C:
		value, err := gspk.ParsePKValue(packet.Payload)
		if err != nil {
			return
		}
		changed := !d.pkValueKnown || d.pkValue != value
		d.pkValue = value
		d.pkValueKnown = true
		d.pkObservationSequence++
		if d.pkObservationSequence == 0 {
			d.pkObservationSequence = 1
		}
		if changed && d.bot != nil && d.bot.log != nil {
			d.bot.log.Debug("SELF_DEFENSE_PK_VALUE", "value", value,
				"reset_required", value > 8, "incident_generation", d.incident.Generation)
		}
	}
}

func (d *selfDefenseController) reconcile(context TaskContext) TaskEvaluation {
	if d == nil || d.bot == nil || d.bot.operations == nil ||
		!d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		d.teardown(context.Now, "feature_disabled")
		return taskNotApplicable("self_defense_disabled")
	}
	incident, active := d.bot.operations.ActiveDefenseIncident(context.Now)
	if !active {
		d.teardown(context.Now, "incident_expired")
		return taskNotApplicable("no_active_defense_incident")
	}
	if incident.Generation == d.completedGeneration {
		return taskNotApplicable("defense_incident_quiet_complete")
	}
	if incident.Generation != d.incident.Generation {
		d.acceptIncident(incident, context.Now)
	}
	if !d.ownsScheduler {
		if blocker := d.startBlocker(); blocker != "" {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "defense_start_deferred", BlockReason: blocker,
				NextEligibleAt: context.Now.Add(selfDefensePollInterval),
				PeriodKey:      d.periodKey()}
		}
		d.activate(context.Now)
	}
	if context.Now.UnixNano() >= d.incident.DeadlineUnixNano {
		d.teardown(context.Now, "incident_deadline")
		return taskNotApplicable("defense_incident_deadline")
	}
	if d.bot.sessionRecoveryReason != "" || d.bot.lifecycleBlocked || d.bot.postRevivePending ||
		d.bot.CharacterLifeState() != CharacterLifeAlive {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_lifecycle_wait", BlockReason: "character_not_stable",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey()}
	}
	if d.bot.world.MapTemplateID() != d.incident.MapTemplateID && d.stage != selfDefenseTravel {
		d.transition(context.Now, selfDefenseTravel, "map_mismatch")
	}
	if d.stage == selfDefenseCombat && d.bot.world.MapTemplateID() == d.incident.MapTemplateID &&
		!d.butcherModeConfirmed() &&
		(d.pkNextEnsureAt.IsZero() || !context.Now.Before(d.pkNextEnsureAt)) {
		d.pkSendAttempts = 0
		d.pkAckDeadline = time.Time{}
		d.transition(context.Now, selfDefenseEnableButcher, "pk_mode_not_butcher")
	}

	switch d.stage {
	case selfDefenseStagger:
		if context.Now.Before(d.staggerUntil) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "defense_stagger", BlockReason: "fleet_packet_smoothing",
				NextEligibleAt: d.staggerUntil, PeriodKey: d.periodKey()}
		}
		return d.readyEvaluation("defense_stagger_complete")
	case selfDefenseTravel, selfDefenseFormation:
		return d.waitOrReadyEvaluation(context, d.stage.String())
	case selfDefenseEnableButcher:
		if d.butcherModeConfirmed() {
			d.transition(context.Now, selfDefenseCombat, "pk_mode_confirmed")
			return d.combatEvaluation(context)
		}
		if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
			d.bot.log.Event("SELF_DEFENSE_PK_ENABLE_TIMEOUT",
				"generation", d.incident.Generation, "attempts", d.pkSendAttempts,
				"map_id", d.bot.world.MapTemplateID(), "outbound", false)
			d.transition(context.Now, selfDefenseCombat, "pk_enable_timeout_bounded")
			return d.combatEvaluation(context)
		}
		if !d.pkAckDeadline.IsZero() && context.Now.Before(d.pkAckDeadline) {
			return d.waitEvaluation(context, "defense:pk_ack", "waiting_pk_mode_ack",
				minTime(context.Now.Add(selfDefensePollInterval), d.pkAckDeadline))
		}
		if d.pkSendAttempts >= 3 {
			d.pkNextEnsureAt = context.Now.Add(selfDefensePKEnsureGap)
			d.transition(context.Now, selfDefenseCombat, "pk_ack_timeout_bounded")
			return d.combatEvaluation(context)
		}
		return d.readyEvaluation("enable_butcher_required")
	case selfDefenseCombat:
		return d.combatEvaluation(context)
	default:
		return taskNotApplicable("defense_inactive")
	}
}

func (d *selfDefenseController) combatEvaluation(context TaskContext) TaskEvaluation {
	if d.attackerPresent(context.Now) {
		d.attackerLastSeenAt = context.Now
	} else if !d.attackerLastSeenAt.IsZero() &&
		!context.Now.Before(d.attackerLastSeenAt.Add(selfDefenseCombatQuiet)) {
		generation := d.incident.Generation
		d.completedGeneration = generation
		d.teardown(context.Now, "attacker_quiet_timeout")
		if d.bot != nil && d.bot.log != nil {
			d.bot.log.Event("SELF_DEFENSE_COMBAT_COMPLETE", "generation", generation,
				"reason", "attacker_absent", "quiet_seconds", int(selfDefenseCombatQuiet.Seconds()))
		}
		return taskNotApplicable("defense_attacker_absent")
	}
	if d.pollPKReset(context.Now) {
		return d.readyEvaluation("pk_value_reset_required")
	}
	if d.pkResetRequestID != "" {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "pk_reset_receipt_pending", BlockReason: "admin_operation_pending",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
			PendingOperation: d.pkResetRequestID, Receipt: d.pkResetRequestID,
			Result: fmt.Sprintf("attacker_player=%d", d.incident.AttackerPlayerID)}
	}
	return TaskEvaluation{Status: TaskStatusWaitingExternal,
		TriggerReason: "defense_combat_active", BlockReason: "phase6_combat_owns_actions",
		NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
		Result: fmt.Sprintf("attacker_player=%d", d.incident.AttackerPlayerID)}
}

func (d *selfDefenseController) step(context TaskStepContext) TaskStepResult {
	if d == nil || !d.ownsScheduler || !d.incident.Active(context.Now) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "defense_incident_inactive"}
	}
	switch d.stage {
	case selfDefenseStagger:
		if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
			d.transition(context.Now, selfDefenseFormation, "already_on_incident_map")
		} else {
			d.transition(context.Now, selfDefenseTravel, "stagger_complete")
		}
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_stage_advanced",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	case selfDefenseTravel:
		return d.stepTravel(context)
	case selfDefenseFormation:
		return d.stepFormation(context)
	case selfDefenseEnableButcher:
		return d.stepEnableButcher(context)
	case selfDefenseCombat:
		return d.stepPKReset(context)
	default:
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "defense_inactive"}
	}
}

func (d *selfDefenseController) stepTravel(context TaskStepContext) TaskStepResult {
	if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseFormation, "incident_map_reached")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_map_reached",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
		d.travelRetries++
		d.bot.traveler.Reset(context.Now, "self_defense_travel_retry")
		d.bot.mover.Reset(context.Now, "self_defense_travel_retry")
		d.stageDeadline = boundedDefenseDeadline(context.Now, selfDefenseTravelAttempt,
			d.incident.DeadlineUnixNano)
		d.bot.log.Event("SELF_DEFENSE_TRAVEL_RETRY", "generation", d.incident.Generation,
			"attempt", d.travelRetries, "map_id", d.bot.world.MapTemplateID(),
			"target_map_id", d.incident.MapTemplateID)
	}
	d.bot.traveler.TickTo(context.Now, d.incident.MapTemplateID)
	d.bot.mover.Tick(context.Now)
	if err := d.bot.traveler.TakeSendError(); err != nil {
		d.bot.log.Error("SELF_DEFENSE_TRAVEL_ERROR", "generation", d.incident.Generation,
			"error", err)
	}
	return d.waitStep("defense:travel", d.bot.traveler.Phase(),
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepFormation(context TaskStepContext) TaskStepResult {
	if d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseTravel, "formation_map_lost")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_map_lost",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	target := d.formationTarget()
	self, known := d.bot.world.Self()
	if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
		fields := []any{
			"generation", d.incident.Generation, "position_known", known,
			"target_x", target.X, "target_y", target.Y,
		}
		if known {
			distance := mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y}, target)
			fields = append(fields, "distance", int(distance), "x", self.Position.X, "y", self.Position.Y)
		}
		d.bot.log.Event("SELF_DEFENSE_FORMATION_TIMEOUT", fields...)
		if d.bot.mover.Busy() {
			d.bot.mover.Stop(context.Now, "self_defense_formation_timeout")
		}
		d.transition(context.Now, selfDefenseEnableButcher, "formation_timeout_bounded")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_formation_timeout",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if !known {
		return d.waitStep("defense:formation", "self_position_unknown",
			context.Now.Add(selfDefensePollInterval), true)
	}
	distance := mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y}, target)
	arrive := d.bot.config.ArriveRadius
	if arrive < 96 {
		arrive = 96
	}
	if distance <= arrive {
		if d.bot.mover.Busy() {
			d.bot.mover.Stop(context.Now, "self_defense_formation_reached")
		}
		d.transition(context.Now, selfDefenseEnableButcher, "formation_reached")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_formation_reached",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if d.bot.mover.Busy() {
		d.bot.mover.Tick(context.Now)
	} else {
		d.bot.mover.GoTo(context.Now, target, true)
	}
	return d.waitStep("defense:formation", fmt.Sprintf("distance=%d", int(distance)),
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepEnableButcher(context TaskStepContext) TaskStepResult {
	if d.butcherModeConfirmed() {
		d.transition(context.Now, selfDefenseCombat, "pk_mode_already_confirmed")
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_combat_active", NextEligibleAt: context.Now.Add(selfDefensePollInterval),
			PeriodKey: d.periodKey()}
	}
	if err := d.bot.send.Send(gspk.BuildButcherFlag()); err != nil {
		if SendThrottled(err) {
			return d.waitStep("defense:pk_send", "send_throttled",
				context.Now.Add(250*time.Millisecond), true)
		}
		d.pkSendAttempts++
		d.bot.log.Error("SELF_DEFENSE_PK_SEND_FAIL", "generation", d.incident.Generation,
			"attempt", d.pkSendAttempts, "error", err)
		return d.waitStep("defense:pk_send", "send_failed",
			context.Now.Add(selfDefensePKRetryGap), true)
	}
	d.pkSendAttempts++
	d.pkAckDeadline = context.Now.Add(selfDefensePKAckWait)
	d.bot.log.Event("SELF_DEFENSE_PK_BUTCHER_SENT", "generation", d.incident.Generation,
		"attempt", d.pkSendAttempts, "bytes", 5, "outbound", true)
	return d.waitStep("defense:pk_ack", "packet_sent",
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepPKReset(context TaskStepContext) TaskStepResult {
	if d.bot.operations == nil || !d.pkValueKnown || d.pkValue <= 8 ||
		d.pkResetRequestID != "" || context.Now.Before(d.pkResetNextAt) {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_combat_active", NextEligibleAt: context.Now.Add(selfDefensePollInterval),
			PeriodKey: d.periodKey()}
	}
	generation := d.pkResetRetryGeneration
	if generation == 0 || d.pkResetRetryExpected != d.pkValue {
		d.pkResetRetryGeneration = 0
		d.pkResetRetryExpected = 0
		d.pkResetSubmitAttempts = 0
		if unixMilli := context.Now.UnixMilli(); unixMilli > 0 {
			generation = uint64(unixMilli)
		}
		// The active incident is durable across process restarts, so it is also a
		// useful floor when the host wall clock moved backwards.
		if generation < d.incident.Generation {
			generation = d.incident.Generation
		}
		if generation <= d.pkResetGeneration {
			generation = d.pkResetGeneration + 1
		}
	}
	requestID, err := d.bot.operations.RequestResetPKValue(
		d.bot.role, d.pkValue, generation, context.Now)
	if err != nil {
		d.pkResetGeneration = generation
		d.pkResetRetryGeneration = generation
		d.pkResetRetryExpected = d.pkValue
		d.pkResetSubmitAttempts++
		d.pkResetNextAt = context.Now.Add(selfDefenseResetRetryGap)
		fenced := d.pkResetSubmitAttempts >= 3
		if fenced {
			// The queue append may have completed before Sync/Close reported an
			// error. Reuse one generation only for bounded retries, then require a
			// fresh authoritative PK packet instead of creating an unbounded loop.
			d.pkResetObservationSequence = d.pkObservationSequence
			d.pkResetRetryGeneration = 0
			d.pkResetRetryExpected = 0
			d.pkResetSubmitAttempts = 0
		}
		d.bot.log.Error("SELF_DEFENSE_PK_RESET_REQUEST_FAIL", "generation", generation,
			"expected_pk", d.pkValue, "error", err,
			"retry_same_generation", !fenced, "observation_fenced", fenced)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "pk_reset_request_failed", BlockReason: err.Error(),
			NextEligibleAt: d.pkResetNextAt, PeriodKey: d.periodKey()}
	}
	d.pkResetRetryGeneration = 0
	d.pkResetRetryExpected = 0
	d.pkResetSubmitAttempts = 0
	d.pkResetRequestID = requestID
	d.pkResetRequestedAt = context.Now
	d.pkResetObservationSequence = d.pkObservationSequence
	d.pkResetGeneration = generation
	d.bot.log.Event("SELF_DEFENSE_PK_RESET_REQUESTED", "request", requestID,
		"generation", generation, "expected_pk", d.pkValue, "outbound", false)
	return TaskStepResult{Status: TaskStatusWaitingExternal,
		TriggerReason: "pk_reset_receipt_pending", BlockReason: "admin_operation_pending",
		NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
		PendingOperation: requestID, Receipt: requestID}
}

func (d *selfDefenseController) pollPKReset(now time.Time) bool {
	if d.pkResetRequestID != "" {
		status, detail, found := d.bot.operations.OperationStatus(d.pkResetRequestID)
		if found {
			requestID := d.pkResetRequestID
			d.pkResetRequestID = ""
			d.pkResetRequestedAt = time.Time{}
			d.pkResetNextAt = now.Add(selfDefenseResetRetryGap)
			if status == "OK" {
				d.bot.log.Event("SELF_DEFENSE_PK_RESET_OK", "request", requestID,
					"detail", detail, "generation", d.pkResetGeneration)
			} else {
				rejectedGeneration := d.pkResetGeneration
				reported, floor, stale := resetPKStaleGeneration(detail)
				validStale := status == "REJECTED" && stale &&
					reported == rejectedGeneration && floor > rejectedGeneration
				staleRetry := validStale && d.pkResetObservationSequence != 0 &&
					d.pkResetStaleRetrySequence != d.pkResetObservationSequence
				if validStale {
					d.pkResetGeneration = floor
				}
				if staleRetry {
					observationSequence := d.pkResetObservationSequence
					d.pkResetStaleRetrySequence = observationSequence
					// Lua rejects stale generations before creating a mutation
					// intent, so one bounded retry may safely reuse this PK value.
					d.pkResetObservationSequence = 0
					d.bot.log.Event("SELF_DEFENSE_PK_RESET_STALE_RETRY_ARMED",
						"request", requestID, "rejected_generation", reported,
						"server_generation_floor", floor,
						"observation_sequence", observationSequence,
						"retry_at", d.pkResetNextAt.Format(time.RFC3339Nano))
				}
				d.bot.log.Event("SELF_DEFENSE_PK_RESET_REJECTED", "request", requestID,
					"status", status, "detail", detail, "generation", rejectedGeneration,
					"same_observation_retry", staleRetry)
			}
		} else if !d.pkResetRequestedAt.IsZero() &&
			!now.Before(d.pkResetRequestedAt.Add(selfDefensePKResetTimeout)) {
			requestID := d.pkResetRequestID
			waited := now.Sub(d.pkResetRequestedAt)
			d.pkResetRequestID = ""
			d.pkResetRequestedAt = time.Time{}
			d.pkResetNextAt = now.Add(selfDefenseResetRetryGap)
			d.bot.log.Error("SELF_DEFENSE_PK_RESET_TIMEOUT", "request", requestID,
				"status", "unknown", "generation", d.pkResetGeneration,
				"latest_pk", d.pkValue, "waited_seconds", int(waited.Seconds()),
				"retry", "requires_new_authoritative_pk_packet")
		}
		return false
	}
	if !d.pkValueKnown || d.pkValue <= 8 || now.Before(d.pkResetNextAt) {
		return false
	}
	// Unknown results and ordinary rejects require a fresh authoritative packet.
	// A validated stale-generation receipt may clear the stored sequence once,
	// because the server contract proves no mutation intent was written.
	return d.pkResetObservationSequence == 0 ||
		d.pkObservationSequence != d.pkResetObservationSequence
}

func resetPKStaleGeneration(detail string) (reported, floor uint64, ok bool) {
	matched, err := fmt.Sscanf(detail, "reset_pk_stale_generation:%d:%d", &reported, &floor)
	return reported, floor, err == nil && matched == 2 && reported > 0 &&
		floor > reported && floor <= 9007199254740991
}

func (d *selfDefenseController) recover(context TaskRecoveryContext) TaskRecoveryResult {
	if d == nil || d.bot == nil || !d.ownsScheduler {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "defense_inactive"}
	}
	d.bot.traveler.Reset(context.Now, "self_defense_watchdog")
	d.bot.mover.Reset(context.Now, "self_defense_watchdog")
	if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseFormation, "watchdog_retry")
	} else {
		d.transition(context.Now, selfDefenseTravel, "watchdog_retry")
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "bounded_defense_stage_retry"}
}

func (d *selfDefenseController) acceptIncident(incident adminqueue.DefenseIncident, now time.Time) {
	if d.incident.Generation != 0 {
		d.teardown(now, "incident_superseded")
	}
	d.incident = incident
	d.stage = selfDefenseStagger
	d.stageSince = now
	d.bot.log.Event("SELF_DEFENSE_INCIDENT_ACCEPTED", "generation", incident.Generation,
		"request", incident.RequestID, "map_id", incident.MapTemplateID,
		"x", incident.X, "y", incident.Y, "attacker_npc_id", incident.AttackerNPCID,
		"attacker_player_id", incident.AttackerPlayerID, "source_role", incident.SourceRole,
		"deadline", time.Unix(0, incident.DeadlineUnixNano).Format(time.RFC3339Nano))
}

func (d *selfDefenseController) activate(now time.Time) {
	d.ownsScheduler = true
	d.travelRetries = 0
	d.pkSendAttempts = 0
	d.pkAckDeadline = time.Time{}
	d.bot.traveler.Reset(now, "self_defense_activate")
	if d.bot.mover.Busy() {
		d.bot.mover.Stop(now, "self_defense_activate")
	}
	delay := d.staggerDelay()
	d.staggerUntil = now.Add(delay)
	d.stage = selfDefenseStagger
	d.stageSince = now
	d.stageDeadline = time.Time{}
	d.bot.log.Event("SELF_DEFENSE_ACTIVATED", "generation", d.incident.Generation,
		"stagger_ms", delay.Milliseconds(), "map_id", d.incident.MapTemplateID)
}

func (d *selfDefenseController) teardown(now time.Time, reason string) {
	if d == nil || d.incident.Generation == 0 {
		return
	}
	old := d.incident
	oldStage := d.stage
	if d.bot != nil {
		if d.bot.mover != nil && d.bot.mover.Busy() {
			d.bot.mover.Stop(now, "self_defense_"+reason)
		}
		if d.bot.traveler != nil {
			d.bot.traveler.Reset(now, "self_defense_"+reason)
		}
		if d.bot.log != nil {
			d.bot.log.Event("SELF_DEFENSE_RELEASED", "generation", old.Generation,
				"stage", oldStage.String(), "reason", reason, "resume", "normal_train")
		}
	}
	d.incident = adminqueue.DefenseIncident{}
	d.stage = selfDefenseIdle
	d.stageSince = time.Time{}
	d.stageDeadline = time.Time{}
	d.staggerUntil = time.Time{}
	d.ownsScheduler = false
	d.travelRetries = 0
	d.pkSendAttempts = 0
	d.pkAckDeadline = time.Time{}
	d.pkNextEnsureAt = time.Time{}
	d.attackerLastSeenAt = time.Time{}
}

func (d *selfDefenseController) transition(now time.Time, stage selfDefenseStage, reason string) {
	if d.stage == stage {
		return
	}
	previous := d.stage
	enteredAt := d.stageSince
	d.stage = stage
	d.stageSince = now
	switch stage {
	case selfDefenseTravel:
		d.stageDeadline = boundedDefenseDeadline(now, selfDefenseTravelAttempt,
			d.incident.DeadlineUnixNano)
	case selfDefenseFormation:
		d.bot.traveler.Reset(now, "self_defense_formation")
		d.stageDeadline = boundedDefenseDeadline(now, selfDefenseFormationLimit,
			d.incident.DeadlineUnixNano)
	case selfDefenseEnableButcher:
		d.stageDeadline = boundedDefenseDeadline(now, 3*selfDefensePKAckWait+2*selfDefensePKRetryGap,
			d.incident.DeadlineUnixNano)
		d.pkAckDeadline = time.Time{}
	case selfDefenseCombat:
		d.stageDeadline = time.Unix(0, d.incident.DeadlineUnixNano)
		d.pkNextEnsureAt = now.Add(selfDefensePKEnsureGap)
		d.attackerLastSeenAt = now
	}
	logFSMTransition(d.bot.log, "self_defense", previous.String(), stage.String(), reason,
		now, enteredAt, "generation", d.incident.Generation,
		"map_id", d.bot.world.MapTemplateID(), "target_map_id", d.incident.MapTemplateID)
}

func (d *selfDefenseController) startBlocker() string {
	b := d.bot
	if !b.loginReady {
		return "login_not_ready"
	}
	if _, known := b.world.Self(); !known || b.world.MapTemplateID() <= 0 {
		return "world_snapshot_unknown"
	}
	if b.sessionRecoveryReason != "" || b.lifecycleBlocked || b.postRevivePending ||
		b.CharacterLifeState() != CharacterLifeAlive {
		return "character_not_stable"
	}
	if b.onboarder != nil && b.onboarder.Active() {
		return "onboarding_active"
	}
	if b.planner != nil && b.planner.Blocking() {
		return "skill_planner_transaction"
	}
	if b.contextGate != nil && b.contextGate.State().Held() {
		return "runtime_context_active"
	}
	if b.itemWorkflowInFlight() || b.forge != nil && b.forge.Active() {
		return "item_transaction_in_flight"
	}
	if busy, _ := b.schedulerAtomicTransactionInFlight(); busy {
		return "scheduler_atomic_transaction_in_flight"
	}
	return ""
}

func (d *selfDefenseController) BlocksTask(id TaskID, now time.Time) bool {
	if d == nil || !d.ownsScheduler || !d.incident.Active(now) {
		return false
	}
	switch id {
	case TaskIDRefreshNPCSnapshot, TaskIDRefreshServerTime, TaskIDRefreshTeamSnapshot:
		return false
	}
	return true
}

func (d *selfDefenseController) OwnsScheduler(now time.Time) bool {
	return d != nil && d.ownsScheduler && d.incident.Active(now)
}

func (d *selfDefenseController) attackerPresent(now time.Time) bool {
	if d == nil || d.bot == nil || d.bot.world == nil {
		return false
	}
	entity, found := d.bot.world.EntityByPlayerID(d.incident.AttackerPlayerID)
	if !found && d.incident.AttackerNPCID != 0 {
		entity, found = d.bot.world.Entity(d.incident.AttackerNPCID)
	}
	if !found || entity.Kind != 1 || entity.PlayerID != d.incident.AttackerPlayerID ||
		entity.Generation != d.bot.world.CombatGeneration() || entity.Dead || entity.Reviving ||
		entity.ObservedAt.IsZero() || entity.ObservedAt.After(now) {
		return false
	}
	return now.Sub(entity.ObservedAt) <= selfDefenseAttackerFresh
}

// CombatAnchor keeps summoned followers independent of a party leader that is
// still offline or travelling. The fixed incident point also prevents a bot
// from chasing the attacker beyond the normal Phase 6 hard leash.
func (d *selfDefenseController) CombatAnchor(now time.Time) (gsworld.Position, bool) {
	if d == nil || d.bot == nil || d.bot.world == nil || d.stage != selfDefenseCombat ||
		!d.OwnsScheduler(now) || d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		return gsworld.Position{}, false
	}
	return gsworld.Position{X: d.incident.X, Y: d.incident.Y}, true
}

func (d *selfDefenseController) butcherModeConfirmed() bool {
	return d.pkModeConfirmed(gspk.StateButcher)
}

// pkModeConfirmed cho biết server đã xác nhận chế độ PK mong muốn TRÊN ĐÚNG
// bản đồ hiện tại chưa.
//
// Phải so cả map lẫn subworld: đổi bản đồ có thể làm server đặt lại chế độ
// (map 88 tự ép chế độ bang vào cuối tuần), nên một xác nhận cũ ở map khác
// không nói lên gì về chỗ đang đứng.
func (d *selfDefenseController) pkModeConfirmed(want uint8) bool {
	return d != nil && d.bot != nil && d.bot.world != nil && d.pkModeKnown &&
		d.pkMode == want &&
		d.pkModeMapTemplateID == d.bot.world.MapTemplateID() &&
		d.pkModeSubWorldID == d.bot.world.MapIndex()
}

// PKModeConfirmed là bản công khai cho các controller khác.
func (d *selfDefenseController) PKModeConfirmed(want uint8) bool {
	return d.pkModeConfirmed(want)
}

func (d *selfDefenseController) AttackerNPCID(now time.Time) (uint32, bool) {
	if !d.OwnsScheduler(now) || d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		return 0, false
	}
	if !d.attackerPresent(now) {
		return 0, false
	}
	if entity, found := d.bot.world.EntityByPlayerID(d.incident.AttackerPlayerID); found &&
		entity.ID != 0 && entity.Kind == 1 {
		return entity.ID, true
	}
	if entity, found := d.bot.world.Entity(d.incident.AttackerNPCID); found &&
		entity.Kind == 1 && entity.PlayerID == d.incident.AttackerPlayerID {
		return entity.ID, true
	}
	return 0, false
}

func (d *selfDefenseController) readyEvaluation(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: d.periodKey(), Result: d.stage.String()}
}

func (d *selfDefenseController) waitOrReadyEvaluation(context TaskContext, operation string) TaskEvaluation {
	if context.State.PendingOperation != "" {
		return d.waitEvaluation(context, "defense:"+operation, d.stage.String(),
			context.Now.Add(selfDefensePollInterval))
	}
	return d.readyEvaluation("defense_" + operation)
}

func (d *selfDefenseController) waitEvaluation(context TaskContext, operation, result string,
	next time.Time) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: "defense_stage_wait",
		BlockReason: d.stage.String(), NextEligibleAt: next, PeriodKey: d.periodKey(),
		PendingOperation: operation, Result: result,
		RequiredLeases: context.State.RequiredLeases}
}

func (d *selfDefenseController) waitStep(operation, result string, next time.Time,
	retain bool) TaskStepResult {
	step := TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "defense_stage_wait", BlockReason: d.stage.String(),
		NextEligibleAt: next, PeriodKey: d.periodKey(), PendingOperation: operation,
		Result: result}
	if retain {
		step.RetainLeases = []LeaseKind{LeaseAction, LeaseMovement}
	}
	return step
}

func (d *selfDefenseController) periodKey() string {
	return fmt.Sprintf("defense:%d", d.incident.Generation)
}

func (d *selfDefenseController) staggerDelay() time.Duration {
	if d.bot.role == d.incident.SourceRole {
		return 0
	}
	slot := stableDefenseSlot(d.bot.role, d.bot.config.SpreadSlot, 300)
	return time.Duration(slot) * 50 * time.Millisecond
}

func (d *selfDefenseController) formationTarget() mapdata.Point {
	const slotsPerRing = 64
	const totalSlots = 640
	slot := stableDefenseSlot(d.bot.role, d.bot.config.SpreadSlot, totalSlots)
	ring := slot / slotsPerRing
	angleIndex := slot % slotsPerRing
	radius := 120.0 + float64(ring)*55.0
	angle := 2 * math.Pi * float64(angleIndex) / slotsPerRing
	return mapdata.Point{
		X: d.incident.X + int32(radius*math.Cos(angle)),
		Y: d.incident.Y + int32(radius*math.Sin(angle)),
	}
}

func stableDefenseSlot(role string, configured, modulo int) int {
	if modulo <= 0 {
		return 0
	}
	if configured > 0 {
		return (configured - 1) % modulo
	}
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return int(hash % uint32(modulo))
}

func boundedDefenseDeadline(now time.Time, duration time.Duration, incidentDeadline int64) time.Time {
	deadline := now.Add(duration)
	incident := time.Unix(0, incidentDeadline)
	if incident.Before(deadline) {
		return incident
	}
	return deadline
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}
	return right
}

func (b *Bot) selfDefenseTriggerEligible(now time.Time) bool {
	if b == nil || b.operations == nil || !b.config.CombatShadow || !b.config.CombatCast ||
		!b.loginReady || b.sessionRecoveryReason != "" || b.lifecycleBlocked ||
		b.postRevivePending || b.CharacterLifeState() != CharacterLifeAlive ||
		b.onboarder != nil && b.onboarder.Active() {
		return false
	}
	if b.activityDirector != nil && b.activityDirector.Snapshot().Gate != gsactivity.GateNormal {
		return false
	}
	if b.organizer != nil && b.organizer.RitualActive() {
		return false
	}
	if b.contextGate != nil && b.contextGate.State().Held() || b.itemWorkflowInFlight() ||
		b.forge != nil && b.forge.Active() || b.planner != nil && b.planner.Blocking() {
		return false
	}
	if busy, _ := b.schedulerAtomicTransactionInFlight(); busy {
		return false
	}
	_, _, eligible := b.selfDefenseTrainEvidence(now)
	return eligible
}

func (b *Bot) selfDefenseTrainEvidence(now time.Time) (string, uint32, bool) {
	purpose := TeamPurposeNone
	if b != nil && b.team != nil {
		purpose = b.team.ReservedPurpose()
	}
	switch purpose {
	case TeamPurposeTrain:
		// A future registered train owner may reserve the route while it is moving
		// between packs, so its authoritative binding is sufficient evidence.
		return "team_binding", 0, true
	case TeamPurposeNone, TeamPurposeNormalGroup:
		// The currently deployed open-world combat path predates the TRAIN task
		// owner. Require a fresh, held hostile NPC target so ordinary player PK or
		// a stale normal-party binding cannot summon the licensed fleet.
		targetID, active := b.phase6OpenWorldTrainTarget(now)
		return "phase6_hostile_npc", targetID, active
	default:
		return "purpose_blocked", 0, false
	}
}

func (b *Bot) phase6OpenWorldTrainTarget(now time.Time) (uint32, bool) {
	if b == nil || b.world == nil || now.IsZero() {
		return 0, false
	}
	character := b.character.State()
	if !character.HasCurPlayer || character.Faction == 0 || character.Route == 0 {
		return 0, false
	}
	self, known := b.world.Self()
	generation := b.world.CombatGeneration()
	if !known || self.ID == 0 || generation == 0 || self.Generation != generation ||
		!self.HasCurrentCamp {
		return 0, false
	}
	targetIDs := [2]uint32{b.phase6RotationHoldNpcID, b.phase6LeaderHitNpcID}
	for index, targetID := range targetIDs {
		if targetID == 0 || index == 1 && targetID == targetIDs[0] {
			continue
		}
		if index == 0 {
			if b.phase6RotationHoldSince.IsZero() || b.phase6RotationHoldSince.After(now) {
				continue
			}
		} else if b.phase6LeaderHitAt.IsZero() || b.phase6LeaderHitAt.After(now) ||
			now.Sub(b.phase6LeaderHitAt) > phase6LeaderTargetTTL {
			continue
		}
		target, found := b.world.Entity(targetID)
		if !found || !b.world.HasFullNpc(targetID) || target.Kind != 0 || target.PlayerID != 0 ||
			target.Generation != generation || target.Dead || target.Reviving || target.Protected ||
			!target.HasVitals || target.CurrentLife == 0 || target.MaxLife == 0 ||
			!target.HasCurrentCamp || !freshDefenseTrainObservation(target.ObservedAt, now) {
			continue
		}
		hostile, hostilityKnown := phase6CurrentCampHostility(self.CurrentCamp, target.CurrentCamp)
		if hostilityKnown && hostile {
			return targetID, true
		}
	}
	return 0, false
}

func freshDefenseTrainObservation(observedAt, now time.Time) bool {
	return !observedAt.IsZero() && !observedAt.After(now) &&
		now.Sub(observedAt) <= selfDefenseTrainFresh
}

func (b *Bot) publishSelfDefenseIncident(castLauncher, targetNPCID uint32,
	launcher, target gsworld.Entity, now time.Time) {
	if !b.selfDefenseTriggerEligible(now) || launcher.PlayerID == 0 {
		return
	}
	trainEvidence, trainTargetNPCID, _ := b.selfDefenseTrainEvidence(now)
	mapID := b.world.MapTemplateID()
	if mapID <= 0 {
		return
	}
	key := phase6DefenseDedupeKey{mapID: mapID, launcherID: castLauncher, targetID: targetNPCID}
	if key == b.phase6DefenseDedupe && !b.phase6DefenseDedupeAt.IsZero() {
		age := now.Sub(b.phase6DefenseDedupeAt)
		if age >= 0 && age <= selfDefenseCastDedupe {
			return
		}
	}
	b.phase6DefenseDedupe = key
	b.phase6DefenseDedupeAt = now
	if active, found := b.operations.ActiveDefenseIncident(now); found &&
		active.MapTemplateID == mapID && active.AttackerPlayerID == launcher.PlayerID &&
		(b.selfDefense == nil || b.selfDefense.completedGeneration != active.Generation) {
		b.log.Debug("SELF_DEFENSE_INCIDENT_COALESCED", "generation", active.Generation,
			"map_id", mapID, "attacker_player_id", launcher.PlayerID,
			"target_npc_id", targetNPCID)
		return
	}
	incident := adminqueue.DefenseIncident{
		MapTemplateID: mapID, X: target.Position.X, Y: target.Position.Y,
		AttackerNPCID: launcher.ID, AttackerPlayerID: launcher.PlayerID,
		TargetNPCID: targetNPCID, TargetPlayerID: target.PlayerID,
		SourceRole: b.role, DeadlineUnixNano: now.Add(adminqueue.DefenseIncidentTTL).UnixNano(),
	}
	requestID, err := b.operations.PublishDefenseIncident(incident, now)
	if err != nil {
		b.log.Error("SELF_DEFENSE_INCIDENT_PUBLISH_FAIL", "map_id", mapID,
			"attacker_npc_id", launcher.ID, "attacker_player_id", launcher.PlayerID,
			"target_npc_id", targetNPCID, "error", err)
		return
	}
	b.log.Event("SELF_DEFENSE_INCIDENT_PUBLISHED", "request", requestID, "map_id", mapID,
		"x", target.Position.X, "y", target.Position.Y,
		"attacker_npc_id", launcher.ID, "attacker_player_id", launcher.PlayerID,
		"target_npc_id", targetNPCID, "train_evidence", trainEvidence,
		"train_target_npc_id", trainTargetNPCID)
}

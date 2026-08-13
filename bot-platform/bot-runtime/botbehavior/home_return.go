package botbehavior

import "time"

const (
	homeReturnPollInterval    = time.Second
	homeReturnWatchdogBackoff = 30 * time.Minute
)

func (b *Bot) reconcileHomeReturn(context TaskContext) TaskEvaluation {
	if b == nil || b.config.HomeMapID <= 0 {
		return taskNotApplicable("home_map_not_configured")
	}
	if context.Now.Before(b.homeReturnSuppressedUntil) {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "home_return_watchdog_backoff", BlockReason: "next_eligible_at",
			NextEligibleAt: b.homeReturnSuppressedUntil}
	}
	b.homeReturnSuppressedUntil = time.Time{}
	if b.world == nil || b.traveler == nil {
		return taskParked("home_travel_unavailable")
	}
	currentMapID := b.world.MapTemplateID()
	if currentMapID <= 0 {
		return taskWaitingData("current_map_unknown")
	}
	if currentMapID == b.config.HomeMapID {
		return taskNotApplicable("already_on_home_map")
	}
	onboardingRecovery := b.onboarder != nil && b.onboarder.Active() && !b.itemWorkflowSafeMap()
	if context.State.PendingOperation == "home_travel" &&
		(hasLeaseKind(context.State.HeldLeases, LeaseItem) ||
			hasLeaseKind(context.State.HeldLeases, LeaseDialog)) {
		if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
			// Once an item/dialog stage has started, drain its bounded receipt/map
			// transition before an event takes ownership. Cancelling here cannot
			// revoke the packet and would leave a late map change in another FSM.
			return taskWaitingReceiptWithLeases(context, "home_travel_transaction_pending", retained)
		}
	}
	if activity, provided := activityStateFromSnapshot(context.Snapshot); provided && activity.Known && !activity.Normal() {
		return taskParked("activity_gate:" + string(activity.Gate))
	}
	if b.lifecycleBlocked {
		return taskParked("character_lifecycle_blocked")
	}
	if b.onboarder != nil && b.onboarder.Active() && !onboardingRecovery {
		return taskParked("onboarding_active")
	}
	if b.team != nil {
		if (b.team.InTeam() || b.team.RequestPending()) && !onboardingRecovery {
			return taskParked("team_active")
		}
		purpose := b.team.ReservedPurpose()
		if purpose != TeamPurposeNone && purpose != TeamPurposeNormalGroup && !onboardingRecovery {
			return taskParked("team_purpose_active:" + string(purpose))
		}
	}
	if b.organizer != nil {
		if (b.organizer.RitualActive() || b.organizer.pendingPlan != nil) && !onboardingRecovery {
			return taskParked("organization_workflow_active")
		}
		if pending, reason := b.organizer.TaskPending(context.Now); pending && !onboardingRecovery {
			return taskParked("organization_task_pending:" + reason)
		}
	}
	if b.planner != nil && (b.planner.Blocking() || b.planner.MandatoryPending(context.Now)) && !onboardingRecovery {
		return taskParked("skill_planner_active")
	}
	if b.itemWorkflowInFlight() {
		return taskParked("item_workflow_active")
	}
	if b.phase6FollowerCombatActive(context.Now) || b.phase6EngagedClaimed {
		return taskParked("combat_active")
	}
	if context.State.PendingOperation == "home_travel" && b.traveler.targetMapID == b.config.HomeMapID {
		if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
			return taskWaitingReceiptWithLeases(context, "home_travel_pending", retained)
		}
	}
	if onboardingRecovery {
		return taskReadyWithLeases("onboarding_safe_zone_recovery_due",
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
	}
	return taskReady("idle_home_return_due")
}

func (b *Bot) cancelHomeReturn(now time.Time, reason string) bool {
	if b == nil || b.scheduler == nil || b.traveler == nil {
		return false
	}
	state, exists := b.scheduler.State(TaskIDReturnHome)
	if !exists {
		return false
	}
	leases := b.scheduler.Leases()
	homeOwnsLease := leases.ActionLease.Owner == TaskIDReturnHome ||
		leases.MovementLease.Owner == TaskIDReturnHome ||
		leases.ItemLease.Owner == TaskIDReturnHome ||
		leases.DialogLease.Owner == TaskIDReturnHome
	if state.PendingOperation != "home_travel" && !homeOwnsLease {
		return false
	}
	b.traveler.Reset(now, reason)
	if !b.scheduler.cancelTask(TaskIDReturnHome, now, reason) {
		return false
	}
	b.syncMovementLease(now)
	if b.log != nil {
		b.log.Event("HOME_RETURN_CANCELLED", "reason", reason, "outbound", false)
	}
	return true
}

func (b *Bot) stepHomeReturn(context TaskStepContext) TaskStepResult {
	if b == nil || b.world == nil || b.traveler == nil || b.config.HomeMapID <= 0 {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_travel_unavailable"}
	}
	if b.world.MapTemplateID() == b.config.HomeMapID {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_map_reached", Result: b.config.HomeMapName}
	}
	b.traveler.TickTo(context.Now, b.config.HomeMapID)
	if err := b.traveler.TakeSendError(); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "home_travel_failed", BlockReason: err.Error()}
	}
	if b.world.MapTemplateID() == b.config.HomeMapID || b.traveler.Arrived() {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "home_map_reached", Result: b.config.HomeMapName}
	}
	if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "home_travel_pending", NextEligibleAt: context.Now.Add(homeReturnPollInterval),
			PendingOperation: "home_travel", RetainLeases: retained,
			Result: b.config.HomeMapName}
	}
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason: "home_talisman_pending", NextEligibleAt: context.Now.Add(homeReturnPollInterval),
		Result: b.config.HomeMapName}
}

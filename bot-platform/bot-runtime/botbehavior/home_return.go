package botbehavior

import (
	"strings"
	"time"
)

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
	onboardingRecovery := b.onboarder != nil && b.onboarder.BlocksProgression() && !b.itemWorkflowSafeMap()
	homeTransaction := context.State.PendingOperation == "home_travel" &&
		b.traveler.targetMapID == b.config.HomeMapID
	if context.State.PendingOperation == "home_travel" &&
		(hasLeaseKind(context.State.HeldLeases, LeaseItem) ||
			hasLeaseKind(context.State.HeldLeases, LeaseDialog)) {
		if retained, pending := b.organizationTravelWaitLeases(TaskIDReturnHome); pending {
			// Travel is an active bounded operation. Poll it under the same stable
			// operation fence until the dialog/map snapshots confirm completion.
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "home_travel_transaction_pending", BlockReason: "travel_state_in_progress",
				NextEligibleAt: context.Now.Add(homeReturnPollInterval), PendingOperation: "home_travel",
				RequiredLeases: retained}
		}
	}
	if activity, provided := activityStateFromSnapshot(context.Snapshot); provided && activity.Known && !activity.Normal() {
		return taskParked("activity_gate:" + string(activity.Gate))
	}
	if b.lifecycleBlocked {
		return taskParked("character_lifecycle_blocked")
	}
	if b.onboarder != nil && b.onboarder.BlocksProgression() && !onboardingRecovery {
		return taskParked("onboarding_progression_blocked:" + b.onboarder.Phase())
	}
	if b.team != nil {
		teamMutation := b.organizer != nil && organizationTeamMutationPending(b.organizer, context.Now)
		if b.team.InTeam() && !onboardingRecovery && teamMutation {
			return taskParked("team_active")
		}
		if b.team.RequestPending() && !onboardingRecovery && homeTransaction {
			return taskParked("team_request_pending")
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
		if pending, reason := b.organizer.TaskPending(context.Now); pending &&
			!onboardingRecovery && organizationMutationBlocksHomeReturn(reason) {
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
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "home_travel_pending", BlockReason: "travel_state_in_progress",
				NextEligibleAt: context.Now.Add(homeReturnPollInterval), PendingOperation: "home_travel",
				RequiredLeases: retained}
		}
	}
	if onboardingRecovery {
		return taskReadyWithLeases("onboarding_safe_zone_recovery_due",
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
	}
	return taskReady("idle_home_return_due")
}

func organizationTeamMutationPending(organizer *Organizer, now time.Time) bool {
	if organizer == nil || !organizer.Active() {
		return false
	}
	if organizer.RitualActive() || organizer.pendingPlan != nil {
		return true
	}
	pending, reason := organizer.TaskPending(now)
	if !pending {
		return false
	}
	return strings.HasPrefix(reason, "team_") || strings.Contains(reason, "founding_ritual") ||
		strings.Contains(reason, "release")
}

func organizationMutationBlocksHomeReturn(reason string) bool {
	switch {
	case reason == "pending_reply", reason == "friend_reply":
		return true
	case strings.HasPrefix(reason, "kin_"), strings.HasPrefix(reason, "tong_"):
		return !strings.Contains(reason, "wait_self") &&
			!strings.Contains(reason, "wait_party") &&
			!strings.Contains(reason, "wait_kins")
	case reason == "team_dismissing", reason == "team_orphaned_dismiss",
		strings.HasPrefix(reason, "team_relocate"):
		return true
	default:
		return false
	}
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
			BlockReason: "travel_state_in_progress", PendingOperation: "home_travel",
			RetainLeases: retained,
			Result:       b.config.HomeMapName}
	}
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason: "home_talisman_pending", NextEligibleAt: context.Now.Add(homeReturnPollInterval),
		Result: b.config.HomeMapName}
}

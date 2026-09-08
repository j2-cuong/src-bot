package botbehavior

import "time"

const youlongTownMemoryKey = "youlong.travel_target"

// [FIX_YOULONG_TOWN_ROUTE 2026-09-09] Giữ HomeMap/PT nguyên trạng; chọn
// thành hỗ trợ từ dữ liệu có sẵn. Đích lưu daily idempotent nên reconnect
// giữa hành trình vẫn tiếp tục nơi đã chọn, không giữ tiến độ chỉ trong RAM.
func youlongSupportedTown(mapID int32) bool {
	_, unavailable := youlongTownHasNoRooms(mapID)
	return !unavailable && len(hangoutSpotsFor(mapID)) > 0
}

func (controller *YoulongController) prepareTown(context TaskStepContext, day string) (TaskStepResult, bool) {
	bot := controller.bot
	if bot == nil || bot.world == nil || bot.traveler == nil {
		return youlongStep(TaskStatusWaitingData, "youlong_town_runtime_unavailable", "",
			context.Now.Add(taskPollInterval), day, nil), false
	}
	current := bot.world.MapTemplateID()
	if youlongMap(current) || controller.InsideRoom() {
		return TaskStepResult{}, true
	}
	if reason := bot.youlongAdmissionBlock(context.Now); reason != "" {
		if reason == "youlong_event_owns_role" {
			// [FIX_YOULONG_EVENT_HANDOFF 2026-09-09] Chỉ chờ phù đã phát,
			// không mở chuyến mới; sau đó nhả Active để event không chờ ngược.
			if controller.phase == youlongTravelTown && bot.traveler.phase == travelWaitMap &&
				current != bot.traveler.targetMapID &&
				context.Now.Sub(bot.traveler.phaseSince) < bot.traveler.config.OrganizationTravelStepTimeout {
				return TaskStepResult{Status: TaskStatusWaitingReceipt,
					TriggerReason: "youlong_town_travel_draining", BlockReason: reason,
					NextEligibleAt: context.Now.Add(taskPollInterval), PendingOperation: "youlong:town_travel",
					RetainLeases: []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}}, false
			}
			if controller.phase == youlongTravelTown {
				bot.traveler.Reset(context.Now, "youlong_event_handoff")
				if bot.mover != nil && bot.scheduler != nil &&
					bot.scheduler.Leases().MovementLease.Owner == TaskIDYoulongVisit {
					bot.mover.Stop(context.Now, "youlong_event_handoff")
				}
			}
			controller.reset("event_before_room_entry")
		}
		return youlongStep(TaskStatusCooldown, "youlong_town_admission_wait", reason,
			context.Now.Add(taskPollInterval), day, nil), false
	}
	if current == 0 {
		return youlongStep(TaskStatusWaitingData, "youlong_town_map_unknown", "",
			context.Now.Add(taskPollInterval), day, nil), false
	}
	if youlongSupportedTown(current) {
		if controller.phase == youlongTravelTown {
			bot.traveler.Reset(context.Now, "youlong_town_reached")
			controller.setPhase(youlongInspectSend, "supported_town_reached")
		}
		return TaskStepResult{}, true
	}
	if !bot.flowTeleportAllowed() || bot.pkTransportRestricted(context.Now) {
		return youlongStep(TaskStatusWaitingExternal, "youlong_town_travel_restricted", "",
			context.Now.Add(time.Second), day, nil), false
	}
	target := int32(0)
	if store := gameStateStore(); store != nil {
		target = store.DailyState(controller.config.Role, gameStateNormalizeDay(day)).Extra[youlongTownMemoryKey]
	}
	if !youlongSupportedTown(target) {
		target = controller.homeTownMapID()
		if !youlongSupportedTown(target) {
			// Tương Dương có dữ liệu thành và log ENTER thành công đã đối chiếu.
			target = 25
		}
		gameStateSetDailyExtra(controller.config.Role, day, youlongTownMemoryKey, target)
	}
	controller.setPhase(youlongTravelTown, "supported_town_required")
	bot.claimMovementLease(TaskIDYoulongVisit, context)
	bot.traveler.TickTo(context.Now, target)
	if bot.mover != nil {
		bot.mover.Tick(context.Now)
	}
	if err := bot.traveler.TakeSendError(); err != nil {
		return youlongStep(TaskStatusFailedRetryable, "youlong_town_travel_failed", err.Error(),
			context.Now.Add(youlongRetryDelay), day, nil), false
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "youlong_prepare_town", BlockReason: "supported_town_required",
		NextEligibleAt: context.Now.Add(taskPollInterval), PendingOperation: "youlong:town_travel",
		PeriodKey: day, RetainLeases: []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}}, false
}

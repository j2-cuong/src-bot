package botbehavior

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsclock"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

const (
	taskPollInterval            = 500 * time.Millisecond
	craftStationDiscoveryPoll   = 2 * time.Second
	craftMaterialReceiptRecheck = 30 * time.Second

	// craftAdminReceiptGiveUp là TRẦN TUYỆT ĐỐI cho một lần chờ biên nhận của
	// cầu nối admin, tính từ WaitingSince của chính request đó.
	//
	// Vì sao phải có: khi sổ lệnh nói request vẫn còn sống (Pending) hoặc không
	// nói được gì (Unknown, cầu nối thiếu AdminOperationPendingReader), hai
	// nhánh reconcile bên dưới chỉ đẩy hạn chót thêm craftMaterialReceiptRecheck
	// rồi chờ tiếp — KHÔNG có bậc nào kết thúc vòng đó. Ý định ban đầu đúng
	// (nhiều GameServer rút chung một tệp thì hàng đợi có thể chậm hơn cửa sổ
	// biên nhận cục bộ), nhưng thiếu trần thì "chậm hơn" thành "mãi mãi".
	//
	// Đo trên soak 25/08: 11 nhân vật giữ CLAIM_CRAFT_MATERIALS ở
	// WAITING_RECEIPT, tuổi tiến độ 17-22 phút, pending_operation là một
	// request_id bất động. Chuỗi chế đồ của họ dừng tại đó.
	//
	// Sáu phút rộng hơn nhiều lần thời gian rút hàng đợi thật của cầu nối
	// (8 lệnh mỗi 3 giây), nên nó chỉ bắt đúng những request đã chết hẳn. Hết
	// trần thì trả FAILED_RETRYABLE để bộ lập lịch quay lại từ đầu một cách sạch
	// sẽ, thay vì đứng im giữ nguyên request cũ.
	craftAdminReceiptGiveUp       = 6 * time.Minute
	craftMaterialVendorHold       = 12 * time.Second
	craftMaterialStationOperation = "craft_material_station"
)

func (b *Bot) registerTaskAdapters() {
	if b == nil || b.scheduler == nil {
		return
	}
	var registrationErr error
	for _, catalogDefinition := range CurrentTaskDefinitions {
		definition := cloneTaskDefinition(catalogDefinition)
		definition.WatchdogTimeout = b.configuredTaskWatchdogTimeout(definition)
		id := definition.TaskID
		watchdogEnabled := definition.WatchdogTimeout > 0
		var recover TaskRecoverFunc
		if watchdogEnabled {
			recover = func(context TaskRecoveryContext) TaskRecoveryResult {
				return b.recoverTask(id, context)
			}
		}
		err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				evaluation := b.reconcileTask(id, context)
				if watchdogEnabled && evaluation.Status == TaskStatusWaitingReceipt {
					if progress := b.taskWatchdogProgress(id); progress != "" {
						evaluation.Result = progress
					}
				}
				return evaluation
			},
			Step: func(context TaskStepContext) TaskStepResult {
				return b.stepTask(id, context)
			},
			Recover: recover,
		})
		if err != nil {
			if registrationErr == nil {
				registrationErr = err
			}
			b.log.Error("TASK_REGISTER_FAIL", "task_id", id, "error", err)
		}
	}
	if err := b.registerTrainingTaskAdapters(); err != nil {
		if registrationErr == nil {
			registrationErr = err
		}
		b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupFutureTrain, "error", err)
	}
	if err := b.registerPhase6AuraTask(); err != nil {
		if registrationErr == nil {
			registrationErr = err
		}
		b.log.Error("TASK_REGISTER_FAIL", "task_id", TaskIDFutureAuraSelect, "error", err)
	}
	if err := b.registerPhase6ShadowTasks(); err != nil {
		if registrationErr == nil {
			registrationErr = err
		}
		b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupFuturePhase6, "error", err)
	}
	if b.selfDefense != nil {
		if err := b.selfDefense.register(); err != nil {
			if registrationErr == nil {
				registrationErr = err
			}
			b.log.Error("TASK_REGISTER_FAIL", "task_id", TaskIDSelfDefense, "error", err)
		}
	}
	if b.tongKim != nil {
		if err := b.tongKim.register(); err != nil {
			if registrationErr == nil {
				registrationErr = err
			}
			b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupFutureTongKim, "error", err)
		}
	}
	if b.baiHuTang != nil {
		if err := b.baiHuTang.register(); err != nil {
			if registrationErr == nil {
				registrationErr = err
			}
			b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupFutureBachHoDuong, "error", err)
		}
	}
	if b.worldBoss != nil {
		if err := b.worldBoss.register(); err != nil {
			if registrationErr == nil {
				registrationErr = err
			}
			b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupFutureBoss, "error", err)
		}
	}
	if err := b.registerPhase8TaskAdapters(); err != nil {
		if registrationErr == nil {
			registrationErr = err
		}
		b.log.Error("TASK_REGISTER_FAIL", "task_group", TaskGroupMaintenance,
			"phase", 8, "error", err)
	}
	if err := b.scheduler.ValidateGraph(); err != nil {
		b.log.Error("TASK_GRAPH_INVALID", "error", err)
	}
	if registrationErr != nil {
		b.scheduler.graphErr = fmt.Errorf("task registration failed: %w", registrationErr)
	}
}

func (b *Bot) configuredTaskWatchdogTimeout(definition TaskDefinition) time.Duration {
	timeout := definition.WatchdogTimeout
	switch definition.TaskID {
	case TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe, TaskIDClaimDailyEnergy,
		TaskIDRepairEquipment, TaskIDCraftCurrentEquipment, TaskIDCraftFutureEquipment,
		TaskIDCraftShell, TaskIDTransferEnhancement, TaskIDEnhanceEquipment,
		TaskIDConvertCrystals:
		if b != nil && b.config.AdminRequestWait > 0 {
			// Leave a full sync margin after the controller's receipt deadline. The
			// catalog floor still protects shorter non-admin phases of each task.
			configured := b.config.AdminRequestWait + time.Minute
			if configured > timeout {
				timeout = configured
			}
		}
	}
	return timeout
}

func (b *Bot) registerPhase8TaskAdapters() error {
	if b == nil || b.scheduler == nil {
		return nil
	}
	var first error
	if b.prestige != nil {
		definition := b.configuredPhase8TaskWatchdog(PrestigeTaskDefinition())
		err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				// Hỏi controller TRƯỚC, rồi mới rào. Xem ghi chú ở nhánh Du Long.
				//
				// Cổng "chiêu đang bay" sinh ra để một lượt tài phú đừng chen
				// vào giữa lúc hàng đợi chiêu chưa rút hết. Nhưng lúc luyện công
				// thì gần như LÚC NÀO cũng có chiêu đang bay, nên rào trước khi
				// hỏi biến nó thành cái chặn thường trực: tài phú không bao giờ
				// chạy được lượt nào, và trạng thái thì nhấp nháy
				// NOT_APPLICABLE<->PARKED theo từng nhịp chiêu.
				evaluation := b.prestige.Reconcile(context)
				if b.prestige.Active() || evaluation.Status != TaskStatusReady {
					return evaluation
				}
				if !b.SkillPlannerCastSettled() {
					return taskParked("phase6_combat_receipt_draining")
				}
				return evaluation
			},
			Step:    b.prestige.Step,
			Recover: b.prestige.Recover,
		})
		if err != nil {
			first = fmt.Errorf("register %s: %w", TaskIDPrestigeMaintenance, err)
		}
	}
	if b.activityBuyback != nil {
		definition := b.configuredPhase8TaskWatchdog(ActivityBuybackTaskDefinition())
		err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				// Hỏi controller TRƯỚC, rồi mới rào. Xem ghi chú ở nhánh tài phú.
				evaluation := b.activityBuyback.Reconcile(context)
				if b.activityBuyback.Active() || evaluation.Status != TaskStatusReady {
					return evaluation
				}
				if !b.SkillPlannerCastSettled() {
					return taskParked("phase6_combat_receipt_draining")
				}
				return evaluation
			},
			Step:    b.activityBuyback.Step,
			Recover: b.activityBuyback.Recover,
		})
		if err != nil && first == nil {
			first = fmt.Errorf("register %s: %w", TaskIDActivityBuyback, err)
		}
	}
	for _, controller := range []*DailyBoonController{b.dailyJadeFlower, b.dailyBlessing} {
		if controller == nil {
			continue
		}
		err := b.scheduler.Register(TaskRegistration{
			Definition: controller.Definition(),
			Reconcile:  controller.Reconcile,
			Step:       controller.Step,
			Recover:    controller.Recover,
		})
		if err != nil && first == nil {
			first = fmt.Errorf("register %s: %w", controller.Definition().TaskID, err)
		}
	}
	if b.goldenBags != nil {
		err := b.scheduler.Register(TaskRegistration{
			Definition: b.goldenBags.Definition(),
			Reconcile:  b.goldenBags.Reconcile,
			Step:       b.goldenBags.Step,
			Recover:    b.goldenBags.Recover,
		})
		if err != nil && first == nil {
			first = fmt.Errorf("register %s: %w", TaskIDOpenGoldenFortuneBags, err)
		}
	}
	if b.youlong != nil {
		err := b.scheduler.Register(TaskRegistration{
			Definition: YoulongTaskDefinition(),
			Reconcile: func(context TaskContext) TaskEvaluation {
				// Hỏi controller TRƯỚC, rồi mới rào.
				//
				// Cổng này chỉ rào đúng một ranh giới: một lượt INSPECT/ENTER
				// SẮP mở. Bản trước rào trước khi hỏi, nên cả khi Du Long đã
				// xong ngày — chẳng có gì để rào — task vẫn bị park chỉ vì một
				// làn đang bận, rồi nhịp sau làn rảnh lại trả về
				// DONE_FOR_PERIOD. Đo trên log 31/08/2026 (9,6 giây): 693 dòng
				// DONE_FOR_PERIOD->PARKED và 689 dòng ngược lại, toàn bộ mang
				// block_reason=youlong_scheduler_transaction_owned_by:*.
				//
				// Chỉ trạng thái READY mới thật sự sắp tiêu lệnh, nên chỉ nó
				// cần rào. Mọi trạng thái còn lại đã là câu trả lời cuối.
				evaluation := b.youlong.Reconcile(context)
				if b.youlong.Active() || evaluation.Status != TaskStatusReady {
					return evaluation
				}
				if reason := b.youlongAdmissionBlock(context.Now); reason != "" {
					return taskParked(reason)
				}
				if !b.SkillPlannerCastSettled() {
					return taskParked("phase6_combat_receipt_draining")
				}
				return evaluation
			},
			Step:    b.youlong.Step,
			Recover: b.youlong.Recover,
		})
		if err != nil && first == nil {
			first = fmt.Errorf("register %s: %w", TaskIDYoulongVisit, err)
		}
	}
	return first
}

// youlongAdmissionBlock fences only a fresh INSPECT/ENTER boundary. Once the
// controller is inside, its own recovery path must keep running so it can
// always release the room.
func (b *Bot) youlongAdmissionBlock(now time.Time) string {
	if b == nil {
		return "youlong_bot_unavailable"
	}
	// [FIX_YOULONG_EVENT_ENTRY 2026-09-09] Không mở lượt Du Long mới khi
	// sự kiện đã làm chủ; phòng/biên nhận đang dở vẫn đi qua đường recovery.
	if (b.youlong == nil || !b.youlong.InsideRoom()) &&
		(b.phase7ActivityOwnsRole() || b.phase7ActivityReservedLocally(now)) {
		return "youlong_event_owns_role"
	}
	if b.itemWorkflowInFlight() {
		return "youlong_item_workflow_in_flight"
	}
	if b.forge != nil {
		if b.forge.stationProbeRequest != "" {
			return "youlong_forge_station_probe_in_flight"
		}
		if b.forge.Active() {
			return "youlong_forge_workflow_active"
		}
	}
	if b.crafter != nil && b.crafter.Busy() {
		return "youlong_craft_workflow_active"
	}
	if b.scheduler == nil {
		return "youlong_scheduler_unavailable"
	}
	if state, exists := b.scheduler.State(TaskIDClaimCraftMaterials); exists &&
		state.PendingOperation != "" {
		return "youlong_craft_material_request_in_flight"
	}
	leases := b.scheduler.Leases()
	for _, lease := range []TaskLease{
		leases.ActionLease, leases.ItemLease, leases.DialogLease,
	} {
		if lease.Held() && lease.Owner != TaskIDYoulongVisit {
			return "youlong_scheduler_transaction_owned_by:" + string(lease.Owner)
		}
	}
	return ""
}

func (b *Bot) configuredPhase8TaskWatchdog(definition TaskDefinition) TaskDefinition {
	if b == nil || b.config.AdminRequestWait <= 0 {
		return definition
	}
	configured := b.config.AdminRequestWait + time.Minute
	if configured > definition.WatchdogTimeout {
		definition.WatchdogTimeout = configured
	}
	return definition
}

func (b *Bot) recoverTask(id TaskID, context TaskRecoveryContext) TaskRecoveryResult {
	if b == nil {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "bot_unavailable"}
	}
	switch id {
	case TaskIDReturnHome:
		if b.traveler != nil {
			b.traveler.Reset(context.Now, "home_return_watchdog")
		}
		if b.mover != nil {
			b.mover.Reset(context.Now, "home_return_watchdog")
		}
		b.homeReturnSuppressedUntil = context.Now.Add(homeReturnWatchdogBackoff)
		if b.log != nil {
			b.log.Event("HOME_RETURN_WATCHDOG_BACKOFF",
				"until", b.homeReturnSuppressedUntil.Format(time.RFC3339),
				"timeout_seconds", int(context.Timeout.Seconds()))
		}
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "home_return_temporarily_suppressed"}
	case TaskIDFutureTrainMoveRoute, TaskIDFutureTrainClearMonsters, TaskIDFutureTrainRepeat:
		// Training travel is fully retryable from authoritative map/team state.
		// Reset only its local route controllers; a reconnect neither changes an
		// unavailable destination nor completes unfinished profile work.
		if b.training != nil {
			b.training.ready = false
			b.training.clearPublishedRally()
			b.training.setPhase(trainingPhaseWaiting, context.Now, "watchdog_timeout")
		}
		if b.traveler != nil {
			b.traveler.Reset(context.Now, "training_watchdog")
		}
		if b.mover != nil {
			b.mover.Reset(context.Now, "training_watchdog")
		}
		if b.log != nil {
			b.log.Event("TRAINING_WATCHDOG_RESET",
				"task_id", id,
				"block_reason", context.State.BlockReason,
				"pending_operation", context.State.PendingOperation,
				"timeout_seconds", int(context.Timeout.Seconds()), "outbound", false)
		}
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "training_wait_reset_locally"}
	case TaskIDRefreshServerTime:
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_authoritative_clock"}
	case TaskIDRefreshNPCSnapshot:
		// Keep per-NPC timestamps. The normal read-only retry path already makes
		// stale requests eligible without turning recovery into a packet burst.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_read_only_snapshot"}
	case TaskIDRefreshTeamSnapshot:
		if b.team != nil && (b.team.MembershipObservedPending() ||
			b.team.MemberMutationPending()) &&
			b.teamSnapshotAttempts >= teamSnapshotMaxAttempts {
			return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "team_membership_sync_missing"}
		}
		// No membership evidence may use the bounded assume-solo fallback.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_read_only_snapshot"}
	case TaskIDClaimCraftMaterials:
		// The request is target-count idempotent. Poll/reconcile locally instead
		// of rebuilding hundreds of otherwise healthy sessions.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_craft_material_reconcile"}
	case TaskIDClaimCraftRecipe, TaskIDClaimDailyEnergy, TaskIDRepairEquipment,
		TaskIDCraftCurrentEquipment, TaskIDCraftFutureEquipment, TaskIDCraftShell,
		TaskIDEnhanceEquipment, TaskIDConvertCrystals:
		// These workflows either own an idempotent server request or already have
		// a controller-local timeout. Reconnect adds load without improving their
		// authoritative postcondition.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_business_workflow_locally"}
	case TaskIDEquipNewEquipment, TaskIDTransferEnhancement, TaskIDAutoAcceptNormalTeam:
		// Ba tác vụ này đứng im vì ĐANG CHỜ NGƯỜI KHÁC nhả làn vật phẩm hoặc chờ
		// một lời mời PT, không phải vì phiên hỏng. Dựng lại phiên không rút ngắn
		// được cái chờ đó, mà mỗi lần dựng lại là một lượt đăng nhập nữa đổ vào
		// đúng cái bão đang đo được.
		//
		// Đo trên phase14: 100 lần BOT_SESSION_RECOVERY_TAKEN thì 78 là
		// task_watchdog:EQUIP_NEW_EQUIPMENT, 11 là AUTO_ACCEPT_NORMAL_TEAM và 3
		// là TRANSFER_ENHANCEMENT — 92%. Cũng trên log đó, EQUIP_NEW_EQUIPMENT
		// nằm PARKED item_workflow_owned_by:CRAFT_CURRENT_LEVEL_EQUIPMENT 23.624
		// lần, tức nó chờ đúng thứ nó phải chờ. Trên 282 nhân vật, số phiên là
		// 431 — phần chênh gần như trọn vẹn do chốt này sinh ra.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_shared_lane_wait_locally"}
	case TaskIDClanInviteMembers, TaskIDClanAppointOfficers, TaskIDClanFriendship,
		TaskIDGuildAppointOfficers:
		// Bốn tác vụ hậu kỳ tổ chức là trạng thái QUAN SÁT mở: chúng chờ đồng đội
		// đăng nhập hoặc chờ một gói roster. Dựng lại phiên xoá luôn tiến độ nghi
		// thức đang giữ mà không làm ai online sớm hơn một nhịp.
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "retry_organization_observation_locally"}
	}
	return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "authoritative_session_rebuild"}
}

func (b *Bot) reconcileTask(id TaskID, context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if b.selfDefense != nil && b.selfDefense.BlocksTask(id, context.Now) {
		return taskParked("self_defense_active")
	}
	if b.contextGate != nil && b.contextGate.BlocksTask(id, context.State.TaskGroup) {
		state := b.contextGate.State()
		return taskParked("runtime_context_owned_by:" + string(state.Owner))
	}
	switch id {
	case TaskIDRefreshServerTime:
		if !b.config.AuthoritativeClockEnabled() {
			return taskNotApplicable("server_clock_disabled")
		}
		if b.serverClock == nil || b.serverClockHub == nil || b.send == nil || !b.loginReady || b.serverClockLocation == nil {
			return taskWaitingData("clock_prerequisite_unknown")
		}
		clock := b.serverClock.Snapshot(context.Now)
		if clock.Known && clock.Age < b.config.AuthoritativeClockRefreshInterval() {
			return taskNotApplicable("clock_fresh")
		}
		request := b.serverClockHub.requestState(b, context.Now, clockResponseTimeout)
		if request.Pending {
			reason := "clock_request_owned_by_peer"
			if request.Owned {
				reason = "clock_request_pending"
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: reason, BlockReason: "daytime_response_pending",
				NextEligibleAt: request.Deadline}
		}
		return taskReady("clock_refresh_due")
	case TaskIDRefreshNPCSnapshot:
		if !b.npcSnapshotConsumerActive(context.Now) {
			b.clearNPCSnapshotRequests()
			return taskNotApplicable("npc_snapshot_consumer_inactive")
		}
		if context.Now.Before(b.npcSnapshotBudgetNextAt) {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "npc_snapshot_budget",
				BlockReason: "governor_snapshot_budget_exhausted", NextEligibleAt: b.npcSnapshotBudgetNextAt}
		}
		_, next, ready, pending := b.nextNPCSnapshotRequest(context.Now)
		if ready {
			return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "npc_full_snapshot_required",
				PendingOperation: context.State.PendingOperation, Receipt: context.State.Receipt,
				Result: context.State.Result, RequiredLeases: []LeaseKind{}}
		}
		if pending {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "npc_full_snapshot_pending", BlockReason: "full_npc_sync_pending",
				NextEligibleAt: next,
				RequiredLeases: []LeaseKind{}}
		}
		return taskNotApplicable("no_npc_snapshot_request")
	case TaskIDRefreshTeamSnapshot:
		if b.team == nil || b.send == nil || !b.loginReady {
			return taskWaitingData("team_snapshot_prerequisite_unknown")
		}
		followerForced := b.follower != nil && b.follower.teamRefreshPending()
		mutationForced := b.team.MemberMutationNeedsReconcile(context.Now)
		forced := followerForced || mutationForced
		if b.team.SnapshotKnown() && !forced {
			return taskNotApplicable("team_snapshot_known")
		}
		if b.character == nil || b.character.State().NpcID == 0 {
			return taskWaitingData("self_npc_id_unknown")
		}
		if forced && !b.teamSnapshotNextAt.IsZero() && context.Now.Before(b.teamSnapshotNextAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "team_snapshot_stable_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: b.teamSnapshotNextAt, RequiredLeases: []LeaseKind{}}
		}
		if !b.teamSnapshotRequestedAt.IsZero() {
			next := b.teamSnapshotRequestedAt.Add(teamSnapshotRetry)
			if context.Now.Before(next) {
				status := TaskStatusWaitingExternal
				operation := ""
				if b.team.MembershipObservedPending() || b.team.MemberMutationPending() {
					status = TaskStatusWaitingSnapshot
					operation = "team_membership_snapshot"
				}
				return TaskEvaluation{Status: status,
					TriggerReason: "team_snapshot_pending", BlockReason: "team_sync_pending",
					NextEligibleAt: next, PendingOperation: operation,
					RequiredLeases: []LeaseKind{}}
			}
		}
		if (b.team.MembershipObservedPending() || b.team.MemberMutationPending()) &&
			b.teamSnapshotAttempts >= teamSnapshotMaxAttempts {
			return TaskEvaluation{Status: TaskStatusWaitingSnapshot,
				TriggerReason: "team_membership_sync_missing", BlockReason: "session_recovery_required",
				NextEligibleAt: context.Now.Add(teamSnapshotRetry), PendingOperation: "team_membership_snapshot",
				RequiredLeases: []LeaseKind{}}
		}
		reason := "team_snapshot_required"
		if mutationForced {
			reason = "team_member_mutation_reconcile"
		} else if followerForced {
			reason = "team_snapshot_refresh_requested:" + b.follower.teamRefreshReason
		}
		return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
			PendingOperation: context.State.PendingOperation, Receipt: context.State.Receipt,
			Result: context.State.Result, RequiredLeases: []LeaseKind{}}
	case TaskIDOnboardGrantItems, TaskIDOnboardInitializeCharacter, TaskIDOnboardHorse:
		return b.reconcileOnboarding(id, context)
	case TaskIDAutoEquip:
		if b.onboarder != nil && b.onboarder.Phase() == "equip" {
			if b.onboarder.InFlight() {
				return taskWaitingReceiptWithLeases(context, "onboarding_equip_pending",
					[]LeaseKind{LeaseAction, LeaseItem})
			}
			return taskReady("onboarding_equipment_pending")
		}
		if b.onboarder != nil && b.onboarder.Phase() == "profile_repair_pending" {
			return b.reconcileMinimumCombatProfileEquip(snapshot, context)
		}
		return taskNotApplicable("onboarding_auto_equip_complete")
	case TaskIDRallyBattlefield:
		return b.rallyEvaluate(snapshot, context)
	case TaskIDEnsureMounted:
		if b.mover == nil {
			return taskParked("movement_controller_unavailable")
		}
		// ĐÃ CƯỠI NGỰA là sự thật đã chốt, phải trả lời TRƯỚC mọi cổng tạm thời.
		//
		// Bản trước hỏi mover.Busy() trước: đang cưỡi ngựa mà di chuyển thì task
		// rơi xuống NOT_APPLICABLE, dừng chân một cái là quay lại DONE_FOR_PERIOD,
		// rồi đi tiếp lại rớt ra — task đã xong việc bị hất ra vào liên tục ở
		// đúng tần số bộ lập lịch. Đo trên log 31/08/2026 (9,6 giây): 323 dòng
		// DONE_FOR_PERIOD->NOT_APPLICABLE và 320 dòng ngược lại.
		//
		// Đảo thứ tự là an toàn: chốt bên dưới sinh ra để task này không GIÀNH
		// làn di chuyển của luồng khác khi đang CHƯA cưỡi ngựa. Đã cưỡi rồi thì
		// nó không xin lease nào cả, nên không có gì để giành.
		if snapshot.Character.MountedKnown && snapshot.Character.Mounted {
			return taskDone(snapshot.Resources.PeriodKey, "mounted")
		}
		// A transient unmounted sync can arrive while another workflow is still
		// moving (including while it is waiting for a mount ACK). Do not let the
		// onboarding task preempt that workflow's movement lease.
		if b.mover.Busy() {
			owner := TaskID("")
			if b.scheduler != nil {
				owner = b.scheduler.Leases().MovementLease.Owner
			}
			if owner == "" || owner != id {
				return taskNotApplicable("movement_in_progress")
			}
		}
		// Một controller khác đang CHỦ Ý cho bot đứng dưới đất (bám sát đội
		// trưởng, đứng trước NPC). Lên ngựa lúc này chỉ để nhịp sau bị cho
		// xuống lại — vòng lên/xuống ngựa vô tận ngay tại một chỗ.
		if held, reason := b.mover.DismountHeld(); held {
			return taskNotApplicable("dismount_held:" + reason)
		}
		// ĐANG ĐÁNH NHAU thì không lên ngựa, kể cả khi chưa ai kịp đặt chốt.
		//
		// Chốt ở trên chỉ xuất hiện SAU khi một controller chiến đấu đã ra tay.
		// Ngay lúc bot vừa tới bãi và mục tiêu đầu tiên vừa lọt vào tầm, chưa
		// có chốt nào, mà ENSURE_MOUNTED thì luôn sẵn sàng — nó chộp đúng khe
		// đó để lên ngựa, và nhánh ra đòn nhịp sau lại phải cho xuống. Đo trên
		// log 30/08/2026: 143 lượt ENSURE_MOUNTED READY/horse_equipped_not_mounted
		// của DươngKhang và 196 của CôngTônChỉ, đối lại 1–2 lượt của bốn người
		// còn lại trong cùng tổ đội.
		//
		// Đây cũng là vế "tới nơi thì lại lên ngựa không đánh nữa" ở mục 1: cưỡi
		// ngựa là điều kiện chặn của chính vòng chiêu (phase6CanFightMounted),
		// nên lên ngựa giữa trận là tự tước vũ khí của mình.
		//
		// Route đánh được trên lưng ngựa thì KHÔNG bị chặn: với nó, cưỡi ngựa
		// không mâu thuẫn gì với việc ra đòn.
		if snapshot.Character.IdentityKnown && snapshot.Character.LevelKnown &&
			!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route,
				snapshot.Character.Level) {

			if state, stateReason := b.phase6CombatControllerState(snapshot, context.Now); state == phase6CombatEngaged {
				return taskNotApplicable("combat_engaged:" + stateReason)
			}
			// ĐANG BỊ NGƯỜI CHƠI ĐÁNH thì tuyệt đối không lên ngựa, kể cả
			// khi vòng chiêu đang KHÔNG engaged.
			//
			// phase6CombatEngaged đòi kế hoạch chiến đấu trả Ready, tức phải
			// đang có mục tiêu hợp lệ. Giữa hai đòn thì nó rỗng: mục tiêu vừa
			// chết, vừa mất một nhịp đồng bộ, hoặc nhân vật vừa lui máu. Đúng
			// những khe đó ENSURE_MOUNTED chộp được và cho lên ngựa — mà cưỡi
			// ngựa lại là điều kiện chặn của chính vòng chiêu
			// (phase6CanFightMounted). Nhân vật tự tước vũ khí của mình ngay
			// giữa trận PK.
			//
			// Đây là vế thứ hai người vận hành mô tả ở mục 4: *"quay lại xuống
			// ngựa đánh vài đòn rồi lại lên ngựa tiếp"*. Vế thứ nhất — ngồi trên
			// ngựa không đánh — là do kẻ tấn công chưa bao giờ vào được danh
			// sách mục tiêu (xem phase6PlayerTargetsAllowed).
			//
			// Cửa sổ này TỰ ĐÓNG: retaliationFresh hết hiệu lực sau
			// selfDefenseRetaliationWindow tính từ đòn CUỐI CÙNG nhận được, nên
			// kẻ tấn công bỏ đi là nhân vật lên ngựa lại bình thường. Không có
			// đường nào để nó kẹt dưới đất vĩnh viễn.
			if b.phase6UnderLocalAttack(context.Now) {
				return taskNotApplicable("combat_under_local_attack")
			}
			// [FIX_NPC_MOUNT_OSCILLATION 2026-09-12] Khoảng trống giữa hai
			// đòn không đồng nghĩa combat đã kết thúc. Combat movement plan
			// vẫn giữ target/cast intent; không cho EnsureMounted chen vào rồi
			// nhịp kế tiếp lại phải dismount để đánh.
			_, _, combatReason := b.phase6CombatMovementPlan(snapshot, context.Now)
			if combatReason == "combat_mounted" {
				return taskNotApplicable("combat_target_present:" + combatReason)
			}
		}
		horse := snapshotHorseAvailability(snapshot, craftCatalogFor(b))
		switch horse.state {
		case horseAvailabilityUnknown:
			return taskWaitingData("horse_snapshot_unknown:" + horse.reason)
		case horseAvailabilityBagCandidate:
			return taskParked("horse_equip_recovery_pending")
		case horseAvailabilityReins:
			return taskParked("horse_reins_recovery_pending")
		case horseAvailabilityNone:
			return taskNotApplicable("no_eligible_horse")
		}
		if !snapshot.Character.MountedKnown {
			if b.mover.MountSnapshotSettled(context.Now) {
				return taskReady("mounted_snapshot_silence")
			}
			return taskWaitingData("mounted_snapshot_unknown")
		}
		if b.mover.waitingMountAck && context.Now.Before(b.mover.nextAction) {
			return taskWaitingReceiptWithLeases(context, "mount_ack_pending",
				[]LeaseKind{LeaseMovement})
		}
		if b.mover.mountSendPending && context.Now.Before(b.mover.mountRetryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "mount_send_throttled", BlockReason: "packet_circuit_breaker",
				NextEligibleAt: b.mover.mountRetryAt}
		}
		if context.Now.Before(b.mover.mountRetryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "mount_retry_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: b.mover.mountRetryAt}
		}
		return taskReady("horse_equipped_not_mounted")
	case TaskIDClanCreateTeam, TaskIDClanJoinCreateTeam, TaskIDClanCreate,
		TaskIDClanReleaseCreateTeam, TaskIDClanInviteMembers, TaskIDClanAppointOfficers,
		TaskIDClanFriendship, TaskIDGuildCreateTeam, TaskIDGuildJoinCreateTeam,
		TaskIDGuildCreate, TaskIDGuildReleaseCreateTeam, TaskIDGuildAppointOfficers,
		TaskIDFriendship:
		if b.team != nil && b.team.MemberMutationPending() {
			return b.teamMemberMutationWaitEvaluation(context.Now)
		}
		return b.reconcileOrganizationTask(id, snapshot, context)
	case TaskIDRepairEquipment:
		if b.repairer != nil && b.repairer.InFlight() {
			return taskWaitingReceiptWithLeases(context, "repair_receipt_pending",
				[]LeaseKind{LeaseAction, LeaseItem})
		}
		if b.repairer != nil && b.repairer.Active() {
			return taskReady("repair_controller_step_due")
		}
		if snapshot.Equipment.DamagedCount == 0 {
			return taskNotApplicable("no_damaged_equipment")
		}
		if b.repairer == nil || !b.repairer.HasDamagedEquipment() {
			return taskParked("repair_controller_unavailable")
		}
		// Nhịp ba tiếng KHÔNG nằm ở đây. Sửa đồ là một làn của
		// itemWorkflowScheduler (itemWorkflowRepair), và bộ lập lịch đó chạy trọn
		// một vòng chế đồ / cường hoá / mặc đồ / sửa đồ / phi phong rồi hẹn vòng
		// sau sau ItemWorkflowInterval = 3 tiếng. Thêm một cổng chu kỳ thứ hai ở
		// đây là hai thước đo cho cùng một việc — đúng loại lệch đã sinh ra
		// livelock ở CLAIM_DAILY_ENERGY.
		return taskReady("damaged_worn_equipment")
	case TaskIDClaimDailyEnergy:
		if b.daily == nil {
			return taskParked("daily_controller_unavailable")
		}
		if b.daily.Done() || snapshot.Resources.DailyGrantDone {
			return taskDone(snapshot.Resources.PeriodKey, "daily_resource_confirmed")
		}
		if b.daily.InFlight() {
			return taskWaitingReceiptWithLeases(context, "daily_resource_receipt_pending",
				[]LeaseKind{})
		}
		if b.daily.AwaitingSnapshot() {
			return taskWaitingSnapshot("daily_resource_snapshot_pending", context.Now)
		}
		if next, waiting := b.daily.NextEligibleAt(context.Now); waiting {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "daily_resource_retry_backoff",
				BlockReason: "next_eligible_at", NextEligibleAt: next}
		}
		if snapshot.Resources.DailyGrantCanReceive && b.config.TeamPosition == 1 && b.operations == nil {
			return taskParked("daily_resource_admin_unavailable")
		}
		if b.daily.CanRequest() {
			return taskReady("daily_resource_request_allowed")
		}
		// Đội trưởng đủ điều kiện nhưng tổ đội chưa đủ người là một cuộc chờ
		// NGOÀI, không phải một việc sẵn sàng làm. Trả READY ở đây là quay vòng
		// nóng: bước chạy không làm gì được rồi lại trả READY.
		if b.config.TeamPosition == 1 && b.daily.CanReceive() && !b.daily.PartyReady() {
			return taskWaitingExternal("waiting_daily_party_size")
		}
		if b.daily.CanReceive() {
			return taskWaitingExternal("waiting_team_leader_daily_request")
		}
		if snapshot.Resources.DailyGrantCanReceive {
			return taskWaitingExternal("waiting_daily_party_ready")
		}
		return taskNotApplicable("daily_resource_not_eligible")
	case TaskIDClaimCraftMaterials:
		return b.reconcileMaterialClaim(snapshot, context)
	case TaskIDClaimCraftRecipe:
		return b.reconcileRecipeClaim(snapshot, context)
	case TaskIDCraftCurrentEquipment:
		return b.reconcileCurrentEquipmentCraft(snapshot, context)
	case TaskIDCraftFutureEquipment:
		return b.reconcileFutureEquipmentCraft(snapshot, context)
	case TaskIDEquipNewEquipment:
		if b.onboarder != nil && b.onboarder.Phase() == "profile_repair_pending" {
			return b.reconcileMinimumCombatProfileEquip(snapshot, context)
		}
		if b.equipper == nil {
			return taskParked("equip_controller_unavailable")
		}
		if b.equipper.Active() {
			return taskWaitingReceiptWithLeases(context, "equipment_switch_pending",
				[]LeaseKind{LeaseAction, LeaseItem})
		}
		if snapshotHasDirectEquipmentUpgrade(snapshot) || b.equipper.Queued() {
			// Vòng quét đã soi HẾT đúng ảnh túi này và không mặc được gì thì
			// đừng READY lại nữa. Hai bên dùng hai thước khác nhau — xem ghi chú
			// ở Equipper.idleRevision — nên nếu cứ tin thước bên này thì task
			// lặp READY -> COOLDOWN 60 giây vĩnh viễn, ENHANCE_EQUIPMENT đỗ ở
			// dependency_pending và nhân vật đứng chết tại quầy tạp hoá.
			if b.equipper.IdleForCurrentInventory() && !b.equipper.Queued() {
				return taskNotApplicable("no_actionable_equipment_upgrade")
			}
			if next, waiting := b.equipper.NextEligibleAt(context.Now); waiting {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason: "equipment_scan_cooldown", BlockReason: "next_eligible_at",
					NextEligibleAt: next}
			}
			return taskReady("confirmed_equipment_upgrade")
		}
		if snapshotNeedsEnhancementTransfer(snapshot) {
			return taskNotApplicable("forge_transfer_has_priority")
		}
		return taskNotApplicable("no_equipment_upgrade")
	case TaskIDTransferEnhancement:
		if b.forge == nil {
			return taskParked("forge_controller_unavailable")
		}
		if evaluation, waiting := reconcileForgeStationWait(b, id, context); waiting {
			return evaluation
		}
		if reason, parked := b.forge.Blocked(); parked && b.forge.isTransferActive() {
			if !context.Now.Before(b.forge.blockedUntil) {
				return taskReady("enhancement_transfer_reconcile_due")
			}
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "enhancement_transfer_reconcile_backoff", BlockReason: reason,
				NextEligibleAt: b.forge.blockedUntil, RequiredLeases: []LeaseKind{}}
		}
		if owner := b.forge.taskOwner(); owner != "" {
			if owner == id && b.forge.InFlight() {
				return taskWaitingReceiptWithLeases(context, "enhancement_transfer_pending",
					[]LeaseKind{LeaseItem})
			}
			if owner == id && b.forge.AwaitingSnapshot() {
				return taskWaitingSnapshotWithLeases("enhancement_transfer_snapshot_pending", context.Now,
					[]LeaseKind{LeaseItem})
			}
			if owner == id {
				return taskReady("enhancement_transfer_queued")
			}
			return taskParked("forge_controller_owned_by:" + string(owner))
		}
		if b.currentEquipmentCraftOwnsWorkflow() {
			return taskParked("current_equipment_craft_owns_item_workflow")
		}
		if b.onboarder != nil && b.onboarder.ProfileRepairPending() {
			_, transfer, _ := profileUpgradeStatus(snapshot)
			if len(transfer) != 0 {
				return taskReady("minimum_combat_profile_transfer_plan")
			}
			return taskNotApplicable("no_minimum_combat_profile_transfer")
		}
		if snapshot.Equipment.CanTransferEnhance {
			return taskReady("enhancement_transfer_plan")
		}
		return taskNotApplicable("no_enhancement_transfer")
	case TaskIDEnhanceEquipment:
		if b.forge == nil {
			return taskParked("forge_controller_unavailable")
		}
		// [FIX_INFO_CHAIN_ORDER 2026-09-08] Scheduler gọi thẳng startEnhance,
		// nên phải giữ cùng cổng Du Long -> hành trang như tryStartForge.
		if !b.forge.Active() && !b.forge.InFlight() {
			if reason := b.hourlyChainBlocked(context.Now); reason != "" {
				return taskWaitingExternal("hourly_chain_blocked:" + reason)
			}
		}
		if evaluation, waiting := reconcileForgeStationWait(b, id, context); waiting {
			return evaluation
		}
		if retryAt := b.forge.enhancementWorkflowRetryAt(); !retryAt.IsZero() && context.Now.Before(retryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "enhancement_workflow_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: retryAt}
		}
		if b.forge.operations == nil {
			return taskParked("enhancement_admin_unavailable")
		}
		if owner := b.forge.taskOwner(); owner != "" {
			if owner == id && b.forge.InFlight() {
				return taskWaitingReceiptWithLeases(context, "enhancement_receipt_pending",
					[]LeaseKind{LeaseItem})
			}
			if owner == id && b.forge.AwaitingSnapshot() {
				return taskWaitingSnapshotWithLeases("enhancement_snapshot_pending", context.Now,
					[]LeaseKind{LeaseItem})
			}
			if owner == id {
				return taskReady("enhancement_queued")
			}
			return taskParked("forge_controller_owned_by:" + string(owner))
		}
		if b.currentEquipmentCraftOwnsWorkflow() {
			return taskParked("current_equipment_craft_owns_item_workflow")
		}
		if action, ok := b.forge.nextEnhancementAction(b.inventory.Snapshot(), context.Now); ok &&
			action.kind == enhancementActionApply {
			return taskReady("enhancement_matrix_plan")
		}
		return taskNotApplicable("no_enhancement_plan")
	case TaskIDConvertCrystals:
		if b.forge == nil {
			return taskParked("forge_controller_unavailable")
		}
		if !b.forge.Active() && !b.forge.InFlight() {
			if reason := b.hourlyChainBlocked(context.Now); reason != "" {
				return taskWaitingExternal("hourly_chain_blocked:" + reason)
			}
		}
		if evaluation, waiting := reconcileForgeStationWait(b, id, context); waiting {
			return evaluation
		}
		if retryAt := b.forge.enhancementWorkflowRetryAt(); !retryAt.IsZero() && context.Now.Before(retryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "enhancement_workflow_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: retryAt}
		}
		if b.forge.operations == nil {
			return taskParked("crystal_exchange_admin_unavailable")
		}
		if owner := b.forge.taskOwner(); owner != "" {
			if owner == id && b.forge.InFlight() {
				return taskWaitingReceiptWithLeases(context, "crystal_exchange_receipt_pending",
					[]LeaseKind{LeaseItem})
			}
			if owner == id && b.forge.AwaitingSnapshot() {
				return taskWaitingSnapshotWithLeases("crystal_exchange_snapshot_pending", context.Now,
					[]LeaseKind{LeaseItem})
			}
			if owner == id {
				return taskReady("crystal_exchange_queued")
			}
			return taskParked("forge_controller_owned_by:" + string(owner))
		}
		if b.currentEquipmentCraftOwnsWorkflow() {
			return taskParked("current_equipment_craft_owns_item_workflow")
		}
		if action, ok := b.forge.nextEnhancementAction(b.inventory.Snapshot(), context.Now); ok &&
			action.kind == enhancementActionExchange {
			return taskReady("crystal_conversion_plan")
		}
		return taskNotApplicable("no_crystal_conversion")
	case TaskIDCraftShell:
		return b.reconcileShellCraft(snapshot, context)
	case TaskIDBuyMantle:
		return b.reconcileBuyMantle(snapshot, context)
	case TaskIDAutoAcceptNormalTeam:
		if b.team != nil && b.team.MemberMutationPending() {
			return b.teamMemberMutationWaitEvaluation(context.Now)
		}
		if b.organizer != nil && b.organizer.RitualActive() {
			return taskParked("organization_team_purpose_active")
		}
		if b.team != nil {
			if purpose := b.team.Purpose(); purpose != TeamPurposeNone && purpose != TeamPurposeNormalGroup {
				return taskParked("non_normal_team_purpose")
			}
		}
		if pending, reason := b.organizer.TaskPending(context.Now); pending &&
			strings.HasPrefix(reason, "team_") && reason != "team_friendship" {
			return taskReady("normal_team:" + reason)
		}
		if b.team != nil && b.team.ActionReady(context.Now) {
			return taskReady("validated_team_request_due")
		}
		return taskNotApplicable("no_team_request_due")
	case TaskIDReturnHome:
		return b.reconcileHomeReturn(context)
	case TaskIDMove:
		if b.config.HomeMapID > 0 && b.world != nil {
			mapID := b.world.MapTemplateID()
			if mapID <= 0 {
				return taskWaitingData("wander_current_map_unknown")
			}
			if mapID != b.config.HomeMapID {
				return taskNotApplicable("home_return_has_priority")
			}
		}
		// Trong PT thì đội hình/bám đội trưởng lo việc di chuyển — TRỪ đội trưởng đã
		// xong việc cá nhân: nó không bám ai cả, nên nếu MOVE cũng nhường thì cả đội
		// đứng ở bất cứ nơi nào đội trưởng vô tình dừng lại. Nó phải tự đi tới chỗ đỗ
		// một lần rồi cả đội theo sau.
		inTeam := b.team != nil && b.team.InTeam()
		if inTeam && !b.teamMovementLeader() || b.spreader != nil && b.spreader.armed {
			return taskNotApplicable("specialized_movement_has_priority")
		}
		leases := b.scheduler.Leases()
		if owner := firstHeldTaskOwner(leases.ActionLease, leases.ItemLease, leases.DialogLease); owner != "" {
			return taskNotApplicable("exclusive_workflow_active:" + string(owner))
		}
		if b.crafter != nil && b.crafter.Busy() {
			return taskNotApplicable("craft_workflow_pending")
		}
		if b.organizer != nil && b.organizer.pendingPlan != nil {
			return taskNotApplicable("organization_plan_pending")
		}
		if b.organizer != nil && b.organizer.RitualActive() {
			return taskNotApplicable("organization_ritual_active")
		}
		if b.organizer != nil {
			if !b.organizer.MembershipKnown() {
				return taskNotApplicable("organization_membership_unknown")
			}
			if pending, reason := b.organizer.TaskPending(context.Now); pending {
				return taskNotApplicable("organization_task_pending:" + reason)
			}
		}
		if b.planner != nil && (b.planner.Blocking() || b.planner.MandatoryPending(context.Now)) {
			return taskNotApplicable("profile_skill_planner_pending")
		}
		if b.itemWorkflowInFlight() {
			return taskNotApplicable("profile_item_workflow_pending")
		}
		if b.mover != nil && b.mover.Busy() {
			if owner := b.scheduler.Leases().MovementLease.Owner; owner != "" && owner != id {
				return taskNotApplicable("movement_owned_by:" + string(owner))
			}
			return taskMovementPolling(context, "movement_in_progress")
		}
		// Đã xong chuỗi việc cá nhân: đi tới chỗ đỗ một lần rồi đứng đó, không đi
		// lang thang nữa. Xem settle_park.go.
		if evaluation, decided := b.settledParkEvaluation(snapshot, context); decided {
			return evaluation
		}
		// Còn việc ở quầy Dã Luyện / quầy chế thì KHÔNG đi lang thang.
		//
		// Đây là chốt trả lời đúng yêu cầu "đã cường hoá là phải làm cho xong".
		// Bộ điều khiển rèn nhả làn vật phẩm sau MỖI món (reset + arbiter.Release),
		// nên giữa hai món không có lease nào được giữ và MOVE thắng lượt. Đo trên
		// log 17/08/2026: 475 lần cường hoá thành công trên 127 nhân vật, và sự kiện
		// NGAY SAU đó là MOVE_ARRIVED 252 lần + WANDER_HANGOUT 87 lần — tức 71% lần
		// cường hoá bị nối tiếp bằng một chuyến đi lang thang, đúng hiện tượng "được
		// một món lại đi rồi quay lại".
		if b.forge != nil && b.forge.WorkPending(context.Now) {
			return taskNotApplicable("forge_workflow_pending")
		}
		if rest := b.mover.WanderRestUntil(); !rest.IsZero() && context.Now.Before(rest) {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "wander_rest",
				BlockReason: "next_eligible_at", NextEligibleAt: rest}
		}
		return taskReady("idle_wander_due")
	case TaskIDFormation:
		if b.rallyOwnsMovement() {
			return taskNotApplicable("rally_owns_movement")
		}
		if b.team != nil && b.team.InTeam() {
			return taskNotApplicable("team_follow_owns_formation")
		}
		// Chưa armed nghĩa là không có bước dàn trận nào đang chờ. Phải chốt
		// điều này trước khi nhìn mover, nếu không việc task khác đang di chuyển
		// sẽ bị hiểu nhầm thành "spread đang chạy" và FORMATION lật qua lại
		// giữa formation_spread_pending và formation_already_reconciled.
		if b.spreader == nil || !b.spreader.armed {
			return taskNotApplicable("formation_already_reconciled")
		}
		if b.mover != nil && b.mover.Busy() {
			// Movement đang thuộc về task khác thì nhường, đừng tranh lease.
			if owner := b.scheduler.Leases().MovementLease.Owner; owner != "" && owner != id {
				return taskNotApplicable("movement_owned_by:" + string(owner))
			}
			return taskMovementPolling(context, "formation_spread_pending")
		}
		return taskReady("formation_step_due")
	case TaskIDFollowLeader:
		if _, regroup := b.tongKim.leaderRegroupPoint(context.Now); regroup {
			return taskNotApplicable("tong_kim_leader_regroup_owns_movement")
		}
		// [FIX_TK_START_CLOCK 2026-09-08] Follow không được kéo khỏi đại doanh
		// trước giờ mở trận, hoặc tự đi qua cổng trước khi đủ 5 giây nghỉ.
		if reason := b.tongKim.battlefieldCampHoldReason(context.Now); reason != "" {
			return taskNotApplicable(reason)
		}
		// [FIX_TK_FOLLOW_LEADER 2026-09-05] CẤM NIỆM PHÙ KHÁC CẤM ĐI BỘ THEO
		// ĐỘI TRƯỞNG. Bản trước gộp hai việc đó vào một vị ngữ.
		//
		// pkTransportRestricted trả true suốt Tống Kim và Bạch Hổ Đường (chốt
		// owner CLAUDE.md §6.14 về Càn Khôn Phù). Đặt nó ở đây, TRƯỚC mọi nhánh
		// khác, làm cả task FOLLOW_LEADER rơi NOT_APPLICABLE trong toàn bộ sự
		// kiện — không chỉ đường dịch chuyển mà cả đường ĐI BỘ CÙNG MAP.
		//
		// Dây chuyền hỏng nối tiếp: tongKimFollowOwnsMovement hỏi
		// followLeaderTaskRunnable, hàm đó thấy NOT_APPLICABLE nên trả false,
		// nên tongKimLaneEvaluation cho MỌI thành viên tự lái lane của mình.
		// Đúng báo cáo vận hành: "mỗi con chạy 1 hướng", "leader không dẫn
		// đường". Đo trên log 04/09/2026, cửa sổ trận 21:00-21:11:
		// 10.517/10.797 dòng PK_IDLE_WITH_TARGET mang
		// movement_owner=FUTURE_TK_MOVE (97%) và 0 dòng nào mang FOLLOW_LEADER.
		//
		// Luật đúng: chốt vận chuyển chỉ được chặn ĐƯỜNG DỊCH CHUYỂN. Việc bám
		// đội trưởng trong CÙNG một bản đồ là đi bộ thuần tuý, không tiêu phù,
		// không mở hộp thoại — và nó chính là hành vi mà vận hành yêu cầu trong
		// Tống Kim, Bạch Hổ Đường và săn boss.
		//
		// An toàn: shouldTeleportToLeader và shouldPrefetchTalisman đều tự gọi
		// pkTransportRestricted, nên đường phù vẫn đóng đúng như trước. Ở đây
		// chỉ huỷ ý định dịch chuyển đang dở rồi ĐI TIẾP bằng chân.
		transportRestricted := b.pkTransportRestricted(context.Now)
		if transportRestricted && b.follower != nil && b.follower.phase != phaseIdle {
			b.follower.cancelTeleport(context.Now, "pk_event_transport_restricted")
		}
		// [FIX_FOLLOW_RULE_2026_09_08] LUẬT CŨ Ở ĐÂY ĐÃ BỎ.
		//
		// Comment cũ ghi: "Trên chiến trường KHÔNG bám đội trưởng — đội trưởng
		// chết thì thành viên đứng im tại đó, toạ độ tập kết đã chia theo BANG
		// và TeamPosition nên mỗi con tự biết chỗ của mình". Vận hành đã bỏ luật
		// đó ngày 08/09/2026 (core đã đổi từ khi một phần state chuyển sang DB).
		//
		// Luật hiện hành, áp cho CẢ BA sự kiện PK — Tống Kim, Bạch Hổ Đường,
		// boss thế giới:
		//
		//	1. Thành viên bám đội trưởng 100%, KHÔNG được đi lẻ.
		//	2. Đội trưởng chết thì thành viên VẪN di chuyển về hướng đội trưởng.
		//
		// Khác biệt giữa ba sự kiện chỉ nằm ở cách di chuyển và lúc nào đánh —
		// bảng đầy đủ ở task/LUAT-BAM-DOI-2026-09-08.md. Luyện công thì NGƯỢC
		// LẠI và phải giữ nguyên: đội trưởng tới nơi là đánh ngay, không chờ ai.
		//
		// rallyOwnsMovement giữ nguyên: nó chỉ bật trên bản đồ tập kết Hàn Thuỷ
		// (rallyOnBattlefield) hoặc khi vận hành bấm rally thủ công, hai trường
		// hợp mà chỗ đứng do lệnh tập kết quyết định chứ không do đội trưởng.
		if b.rallyOwnsMovement() {
			return taskNotApplicable("rally_owns_movement")
		}
		if b.training != nil && b.training.RouteOwnsMovement() &&
			!b.followLeaderOutranksTrainingRoute(context.Now) {
			return taskNotApplicable("training_route_owns_movement")
		}
		if !b.shouldFollowLeader() {
			return taskNotApplicable("no_remote_team_leader")
		}
		// [FIX_TK_FOLLOW_LEADER 2026-09-05] Ba cổng "nhường cho đường phù" chỉ
		// có nghĩa khi đường phù CÒN MỞ. Trong sự kiện cấm Càn Khôn Phù thì
		// không có cú dịch chuyển nào để mà nhường, và giữ chúng ở đây là dựng
		// lại đúng cái bế tắc vừa gỡ: task rơi NOT_APPLICABLE, không ai đi bộ.
		if !transportRestricted {
			if b.follower.phase != phaseIdle || b.shouldTeleportToLeader(context.Now) {
				return taskNotApplicable("teleport_task_has_priority")
			}
			if b.shouldPrefetchTalisman(context.Now) {
				return taskNotApplicable("talisman_prefetch_due")
			}
		}
		// Hai cổng dưới đây phải nằm ở CẢ hai bên, đúng như đã làm cho
		// USE_QIANKUN_TALISMAN ở nhánh bên dưới.
		//
		// Bản trước chỉ kiểm chúng ở stepTask: reconcile trả READY vì có đội
		// trưởng ở xa, rồi step trả ngay NOT_APPLICABLE với
		// combat_engaged_in_position / profile_not_ready. Nhịp sau reconcile vẫn
		// thấy đúng cái đội trưởng ấy nên lại trả READY — hai trạng thái quay
		// vòng ở đúng tần số bộ lập lịch mà không có việc gì được làm.
		//
		// Đo trên log 31/08/2026 (bots.log, 9,6 giây): FOLLOW_LEADER sinh 1.127
		// dòng READY->NOT_APPLICABLE và 1.107 dòng NOT_APPLICABLE->READY, cộng
		// thêm 580+527 dòng READY<->WAITING_RECEIPT — tổng 3.341 trong 4.106
		// dòng TASK_STATE_CHANGE của chính task này, và là nguồn ngập log lớn
		// nhất của cả hạm đội.
		// Giữ nguyên tác dụng phụ "dừng chân" của bước chạy: buông task mà vẫn
		// để mover đi tiếp là kéo nhân vật ra khỏi tầm đánh.
		if reason := requiredCombatProfileBlockReasonForTask(b, context.Now,
			TaskIDFollowLeader); reason != "" {
			if b.mover != nil && b.mover.Busy() {
				b.mover.Stop(context.Now, "profile_not_ready:"+reason)
			}
			return taskNotApplicable("profile_not_ready:" + reason)
		}
		if snapshot, ok := taskServerSnapshot(context.Snapshot); ok &&
			b.followLeaderYieldsToEngagedCombat(snapshot, context.Now) {
			if b.mover != nil && b.mover.Busy() {
				b.mover.Stop(context.Now, "combat_engaged_in_position")
			}
			return taskNotApplicable("combat_engaged_in_position")
		}
		if b.mover != nil && b.mover.Busy() {
			return taskMovementPolling(context, "follow_movement_pending")
		}
		// Đứng yên đúng chỗ rồi thì chờ tới nhịp xem xét, đừng quay vòng
		// READY->COOLDOWN->READY ở tần số của bộ lập lịch.
		if due, ready := b.follower.NextDecisionAt(context.Now); !ready {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "follow_recheck_pending", NextEligibleAt: due}
		}
		return taskReady("remote_team_leader")
	case TaskIDUseQianKunTalisman:
		if b.follower == nil {
			return taskParked("follower_controller_unavailable")
		}
		if b.pkTransportRestricted(context.Now) {
			b.follower.cancelTeleport(context.Now, "pk_event_transport_restricted")
			return taskNotApplicable("pk_event_transport_restricted")
		}
		// Cổng hồ sơ phải nằm ở CẢ hai bên, không chỉ ở bước chạy.
		//
		// Bản trước chỉ kiểm ở stepTask: Reconcile trả READY vì
		// shouldPrefetchTalisman đúng, rồi stepTask trả ngay NOT_APPLICABLE với
		// profile_not_ready. Nhịp sau shouldPrefetchTalisman vẫn đúng, nên hai
		// trạng thái đó quay vòng ở đúng tần số của bộ lập lịch.
		//
		// Đo trên phase14 (bots.log, một lát 57 MB): 16.012 lần
		// NOT_APPLICABLE->READY teleport_prefetch_due và 16.282 lần
		// READY->NOT_APPLICABLE profile_not_ready — tổng 32.898 dòng, nhiều hơn
		// MỌI tác vụ khác cộng lại và gấp năm lần toàn bộ nhóm CLAN_*/GUILD_*.
		if reason := requiredCombatProfileBlockReasonForTask(b, context.Now,
			TaskIDUseQianKunTalisman); reason != "" {
			b.follower.cancelTeleport(context.Now, "profile_not_ready:"+reason)
			return taskParked("profile_not_ready:" + reason)
		}
		if b.training != nil && b.training.BlocksLeaderTeleport() {
			b.follower.cancelTeleport(context.Now, "training_route_blocks_leader_teleport")
			return taskNotApplicable("training_route_blocks_leader_teleport")
		}
		if b.follower.phase == phaseWaitItem {
			_, itemArrived := b.follower.teleportItem()
			if itemArrived || b.follower.grantWaitExpired(context.Now) {
				return taskReady("teleport_grant_reconcile_due")
			}
			if !b.shouldTeleportToLeader(context.Now) {
				return taskReadyWithLeases("teleport_grant_no_longer_needed", []LeaseKind{LeaseItem})
			}
			return taskWaitingReceiptWithLeases(context, "teleport_item_grant_pending",
				[]LeaseKind{LeaseItem})
		}
		if b.follower.phase == phaseUsedItem || b.follower.phase == phaseDialogAnswered {
			return taskWaitingReceiptWithLeases(context, "teleport_confirmation_pending",
				[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog})
		}
		if b.shouldTeleportToLeader(context.Now) {
			return taskReady("team_leader_on_different_map")
		}
		if b.follower.backgroundGrantPending(context.Now) {
			return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: "receipt_pending",
				BlockReason:      "teleport_prefetch_grant_pending",
				NextEligibleAt:   b.follower.lastGrant.Add(b.follower.config.GrantWait),
				PendingOperation: b.follower.grantRequestID, Receipt: b.follower.grantRequestID,
				RequiredLeases: []LeaseKind{}}
		}
		if b.shouldPrefetchTalisman(context.Now) {
			return taskReadyWithLeases("teleport_prefetch_due", []LeaseKind{LeaseAction, LeaseItem})
		}
		return taskNotApplicable("teleport_not_required")
	case TaskIDTradeShell:
		if b.trader == nil {
			return taskParked("shell_trade_controller_unavailable")
		}
		if b.trader.CompletedForPeriod(context.Now) {
			return taskDone(context.Now.Format("20060102"), "shell_trade_server_confirmed")
		}
		if b.trader.InFlight() {
			return taskWaitingReceiptWithLeases(context, "shell_trade_receipt_pending",
				[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog})
		}
		if b.trader.AwaitingSnapshot() {
			return taskWaitingSnapshot("shell_trade_inventory_snapshot_pending", context.Now)
		}
		if b.trader.Active() {
			return taskReady("shell_trade_controller_step_due")
		}
		if b.trader.PendingRequest() {
			return taskReady("validated_shell_trade_request")
		}
		if snapshot.Inventory.UnboundShells == 0 {
			return taskNotApplicable("no_unbound_shell")
		}
		if next, backingOff := b.trader.BackoffUntil(context.Now); backingOff {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "shell_trade_retry_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: next}
		}
		if b.trader.CanStartMemberTransferAt(context.Now) {
			return taskReady("validated_shell_trade")
		}
		return taskWaitingExternal("shell_trade_peer_not_ready")
	default:
		return taskNotApplicable("adapter_not_required")
	}
}

func (b *Bot) stepTask(id TaskID, context TaskStepContext) TaskStepResult {
	b.claimMovementLease(id, context)
	switch id {
	case TaskIDRefreshServerTime:
		if b.serverClock == nil || b.serverClockHub == nil || b.send == nil {
			return TaskStepResult{Status: TaskStatusWaitingData,
				TriggerReason: "clock_sender_unavailable", BlockReason: "clock_prerequisite_unknown"}
		}
		clock := b.serverClock.Snapshot(context.Now)
		if !b.serverClockHub.tryClaim(b, context.Now, clockResponseTimeout, clock.Revision) {
			request := b.serverClockHub.requestState(b, context.Now, clockResponseTimeout)
			return TaskStepResult{Status: TaskStatusWaitingExternal,
				TriggerReason: "clock_request_owned_by_peer", BlockReason: "daytime_response_pending",
				NextEligibleAt: request.Deadline}
		}
		if err := b.send.Send(gsclock.BuildRequest()); err != nil {
			b.serverClockHub.release(b)
			if SendThrottled(err) {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "clock_request_send_throttled", BlockReason: "packet_circuit_breaker",
					NextEligibleAt: context.Now.Add(taskPollInterval), Result: "not_sent_retry"}
			}
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "clock_request_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "clock_request_sent", NextEligibleAt: context.Now.Add(clockResponseTimeout),
			Result: "server_daytime_request_sent"}
	case TaskIDRefreshNPCSnapshot:
		requestID, _, ready, _ := b.nextNPCSnapshotRequest(context.Now)
		if !ready || requestID == 0 {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "npc_snapshot_request_changed"}
		}
		if err := b.sendNPCSnapshotRequest(requestID, context.Now); err != nil {
			if SendThrottled(err) {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "npc_snapshot_send_throttled", BlockReason: "packet_circuit_breaker",
					NextEligibleAt: context.Now.Add(taskPollInterval), Result: "not_sent_retry"}
			}
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "npc_snapshot_request_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "npc_snapshot_requested", NextEligibleAt: context.Now.Add(npcRequestRetry),
			Result: fmt.Sprintf("npc_id=%d", requestID)}
	case TaskIDRefreshTeamSnapshot:
		authoritative := b.team != nil &&
			(b.team.MembershipObservedPending() || b.team.MemberMutationPending())
		if b.assumeSoloTeamSnapshot(context.Now) {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "team_snapshot_no_response_assumed_solo", Result: "no_team"}
		}
		sent, err := b.requestTeamSnapshot(context.Now)
		if err != nil {
			if SendThrottled(err) {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "team_snapshot_send_throttled", BlockReason: "packet_circuit_breaker",
					NextEligibleAt: context.Now.Add(taskPollInterval), Result: "not_sent_retry"}
			}
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "team_snapshot_request_failed", BlockReason: err.Error()}
		}
		if !sent {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "team_snapshot_request_changed"}
		}
		status := TaskStatusWaitingExternal
		operation := ""
		if authoritative {
			status = TaskStatusWaitingSnapshot
			operation = "team_membership_snapshot"
		}
		return TaskStepResult{Status: status,
			TriggerReason: "team_snapshot_requested", NextEligibleAt: context.Now.Add(teamSnapshotRetry),
			PendingOperation: operation, Result: "team_snapshot_request_sent"}
	case TaskIDOnboardGrantItems, TaskIDOnboardInitializeCharacter, TaskIDOnboardHorse:
		b.onboarder.Tick(context.Now)
		return b.onboardingStepResult(id, context.Now)
	case TaskIDAutoEquip, TaskIDEquipNewEquipment:
		if b.onboarder != nil && b.onboarder.Phase() == "equip" {
			b.onboarder.Tick(context.Now)
			return b.onboardingStepResult(id, context.Now)
		}
		if b.onboarder != nil && b.onboarder.Phase() == "profile_repair_pending" {
			if _, ok := taskServerSnapshot(context.Snapshot); !ok {
				return TaskStepResult{Status: TaskStatusWaitingData,
					TriggerReason: "profile_repair_snapshot_unavailable"}
			}
			b.equipper.TickMinimumCombatProfile(context.Now)
			return b.controllerStepResult(b.equipper.Active(), b.equipper.Active(), false,
				"profile_repair_equip", context.Now,
				[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
		}
		b.equipper.Tick(context.Now)
		if id == TaskIDEquipNewEquipment && !b.equipper.Active() {
			if next, waiting := b.equipper.NextEligibleAt(context.Now); waiting {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "equipment_scan_cooldown", BlockReason: "next_eligible_at",
					NextEligibleAt: next}
			}
		}
		return b.controllerStepResult(b.equipper.Active(), b.equipper.Active(), false,
			"equip", context.Now,
			[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
	case TaskIDRallyBattlefield:
		rallySnapshot, ok := taskServerSnapshot(context.Snapshot)
		if !ok {
			return TaskStepResult{Status: TaskStatusWaitingData,
				TriggerReason: "server_snapshot_unavailable", Result: "reconcile_required"}
		}
		return b.rallyStep(rallySnapshot, context.TaskContext)
	case TaskIDEnsureMounted:
		if !b.mover.MountedKnown() && !b.mover.AssumeUnmountedAfterSettle(context.Now) {
			return TaskStepResult{Status: TaskStatusWaitingData,
				TriggerReason: "mount_snapshot_unknown", Result: "reconcile_required"}
		}
		wasWaiting := b.mover.waitingMountAck
		b.mover.EnsureMounted(context.Now)
		if err := b.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "mount_send_failed", BlockReason: err.Error(),
				NextEligibleAt: b.mover.mountRetryAt}
		}
		if b.mover.waitingMountAck {
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "mount_requested",
				NextEligibleAt: b.mover.nextAction, PendingOperation: "mount_ack",
				RetainLeases: []LeaseKind{LeaseMovement}}
		}
		if b.mover.mountSendPending && context.Now.Before(b.mover.mountRetryAt) {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "mount_send_throttled",
				BlockReason: "packet_circuit_breaker", NextEligibleAt: b.mover.mountRetryAt,
				Result: "not_sent_retry"}
		}
		if context.Now.Before(b.mover.mountRetryAt) {
			status := TaskStatusFailedRetryable
			reason := "mount_request_failed"
			if wasWaiting {
				status = TaskStatusCooldown
				reason = "mount_ack_timeout"
			}
			return TaskStepResult{Status: status, TriggerReason: reason,
				BlockReason: "next_eligible_at", NextEligibleAt: b.mover.mountRetryAt}
		}
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "mount_state_changed", Result: "reconcile_required"}
	case TaskIDClanCreateTeam, TaskIDClanJoinCreateTeam, TaskIDClanCreate,
		TaskIDClanReleaseCreateTeam, TaskIDClanInviteMembers, TaskIDClanAppointOfficers,
		TaskIDClanFriendship, TaskIDGuildCreateTeam, TaskIDGuildJoinCreateTeam,
		TaskIDGuildCreate, TaskIDGuildReleaseCreateTeam, TaskIDGuildAppointOfficers,
		TaskIDFriendship:
		if b.team != nil && b.team.MemberMutationPending() {
			return b.teamMemberMutationWaitStep(context.Now)
		}
		if definition, exists := currentTaskDefinition(id); exists && definition.TeamPurpose != TeamPurposeNone {
			b.releaseNormalTeamBinding()
			if b.organizer == nil || !b.organizer.PrimeTaskPlan(id, context.Now) {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "organization_plan_unavailable", BlockReason: "organization_not_configured",
					NextEligibleAt: context.Now.Add(teamSendRetry)}
			}
			if b.organizer.RitualActive() && !b.organizer.syncRitualTeamPurpose() {
				b.organizer.DiscardTaskPlan(id, "team_binding_conflict")
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "team_binding_conflict", BlockReason: "organization_binding_unavailable",
					NextEligibleAt: context.Now.Add(teamSendRetry)}
			}
		}
		if b.team.ActionReady(context.Now) {
			sent := b.team.Tick(context.Now)
			b.organizer.DiscardTaskPlan(id, "team_action_step")
			if err := b.team.TakeStepError(); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "team_send_failed", BlockReason: err.Error()}
			}
			if b.team.MemberMutationPending() {
				return b.teamMemberMutationWaitStep(context.Now)
			}
			result := "team_action_observed"
			if sent {
				result = "team_action_sent"
			}
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "organization_team_action_step",
				NextEligibleAt: context.Now.Add(taskPollInterval), Result: result}
		}
		b.organizer.TickForTask(id, context.Now)
		if detail, failed := b.organizer.TakeStepError(); failed {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "organization_step_failed", BlockReason: detail}
		}
		if b.organizer.Holding() {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "organization_hold", NextEligibleAt: context.Now.Add(taskPollInterval),
				Result: "controller_poll_required"}
		}
		if retained, pending := b.organizationTravelWaitLeases(id); pending {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "organization_travel_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				PendingOperation: "organization_travel", RetainLeases: retained,
				Result: "movement_poll_required"}
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "organization_step_complete",
			NextEligibleAt: context.Now.Add(taskPollInterval), Result: "observed_or_sent"}
	case TaskIDRepairEquipment:
		b.repairer.Tick(context.Now)
		return b.controllerStepResult(b.repairer.Active(), b.repairer.InFlight(), false,
			"repair", context.Now,
			[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
	case TaskIDClaimDailyEnergy:
		b.daily.Tick(context.Now)
		if b.daily.Done() {
			period := context.Now.Format("20060102")
			if snapshot, ok := taskServerSnapshot(context.Snapshot); ok && snapshot.Resources.PeriodKey != "" {
				period = snapshot.Resources.PeriodKey
			}
			return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "daily_resource_confirmed",
				PeriodKey: period, Result: "confirmed"}
		}
		if next, waiting := b.daily.NextEligibleAt(context.Now); waiting {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "daily_resource_retry_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: next}
		}
		return b.controllerStepResult(b.daily.Active(), b.daily.InFlight(), b.daily.AwaitingSnapshot(),
			"daily_resource", context.Now, nil,
			b.taskWatchdogProgress(id))
	case TaskIDClaimCraftMaterials:
		batch, eligibleAt, needed := b.crafter.MaterialRequirement()
		if !needed {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "material_batch_dependency_absent"}
		}
		if b.crafter.MaterialTargetsSatisfied() {
			if b.crafter.ResolveMaterialRequirement(context.Now) {
				return TaskStepResult{Status: TaskStatusNotApplicable,
					TriggerReason: "craft_material_inventory_confirmed", Result: "confirmed"}
			}
			return TaskStepResult{Status: TaskStatusFailedSafe,
				TriggerReason: "craft_material_dependency_changed",
				BlockReason:   "material_requirement_not_resolved"}
		}
		pendingOperation := context.State.PendingOperation
		if pendingOperation == craftMaterialStationOperation {
			ready, err := b.ensureCraftMaterialStation(context.Now)
			if err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "craft_material_station_unavailable", BlockReason: err.Error()}
			}
			if !ready {
				return craftMaterialStationWaitStep(context.Now)
			}
			pendingOperation = ""
		}
		if pendingOperation != "" {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason:    "craft_material_batch_receipt_pending",
				NextEligibleAt:   context.State.NextEligibleAt,
				PendingOperation: pendingOperation, Receipt: context.State.Receipt,
				Result:       context.State.Result,
				RetainLeases: craftMaterialPendingLeases(context.TaskContext)}
		}
		if context.Now.Before(eligibleAt) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "craft_material_cluster_delay", NextEligibleAt: eligibleAt}
		}
		if b.operations == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "craft_material_admin_unavailable"}
		}
		ready, err := b.ensureCraftMaterialStation(context.Now)
		if err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_material_station_unavailable", BlockReason: err.Error()}
		}
		if !ready {
			return craftMaterialStationWaitStep(context.Now)
		}
		requestID, err := b.operations.RequestCraftGoodsTargetBatch(b.role, batch.Items, context.Now)
		if err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_material_batch_request_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason:  "craft_material_batch_requested",
			NextEligibleAt: context.Now.Add(b.cashReceiptWait()), PendingOperation: requestID,
			// Keep the role at the verified vendor across several three-second
			// server polls. After this bounded window the immutable request keeps
			// polling without freezing the rest of the fleet.
			RetainLeases: []LeaseKind{LeaseMovement, LeaseItem}}
	case TaskIDClaimCraftRecipe:
		snapshot, ok := taskServerSnapshot(context.Snapshot)
		if !ok {
			return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending"}
		}
		if requestedRecipe, confirmed := confirmedRecipeFromOperationDetail(context.State.Result); context.State.Receipt != "" && confirmed {
			if !b.crafter.knownRecipes[requestedRecipe] {
				b.crafter.knownRecipes[requestedRecipe] = true
				b.crafter.event("CRAFT_RECIPE_CONFIRMED", "recipe", requestedRecipe,
					"source", "admin_receipt")
			}
			return TaskStepResult{Status: TaskStatusReady,
				TriggerReason: "recipe_receipt_applied", Result: "reconcile_required"}
		}
		recipeID, missing := b.requiredMissingRecipe(snapshot)
		if !missing {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "no_required_recipe_missing"}
		}
		if context.State.PendingOperation != "" {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "recipe_receipt_pending", NextEligibleAt: context.Now.Add(dailyLedgerPoll),
				PendingOperation: context.State.PendingOperation, Receipt: context.State.Receipt}
		}
		if b.operations == nil {
			return TaskStepResult{Status: TaskStatusParked, TriggerReason: "recipe_admin_unavailable"}
		}
		requestID, err := b.operations.RequestLifeSkillRecipe(b.role, recipeID, context.Now)
		if err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "recipe_request_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "recipe_requested",
			NextEligibleAt: context.Now.Add(b.cashReceiptWait()), PendingOperation: requestID,
			Result: fmt.Sprintf("recipe=%d", recipeID)}
	case TaskIDCraftCurrentEquipment:
		if reason, failed := b.crafter.TakeFailure(craftGoalEquipment); failed {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_current_failed", BlockReason: reason, Result: "retry_scheduled"}
		}
		if !b.crafter.Busy() {
			var err error
			if b.progressionWaveCraftExhaustive() {
				err = b.crafter.queueEquipmentExhaustive(b.config.CraftCount)
			} else {
				err = b.crafter.QueueEquipment(b.config.CraftCount)
			}
			if err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "craft_queue_failed",
					BlockReason: err.Error(), Result: "queue_failed"}
			}
		}
		if err := b.tickCraftController(context.Now); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_current_movement_send_failed", BlockReason: err.Error()}
		}
		if reason, failed := b.crafter.TakeFailure(craftGoalEquipment); failed {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_current_failed", BlockReason: reason, Result: "retry_scheduled"}
		}
		if b.crafter.WaitingForMaterials() {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "material_batch_dependency_required",
				BlockReason:   "claim_craft_materials_pending"}
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "craft_current_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next}
		}
		if next, reason, backingOff := b.crafter.NoCandidateBackoff(craftGoalEquipment, context.Now); backingOff {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "craft_current_no_candidate_backoff", BlockReason: reason, NextEligibleAt: next}
		}
		return b.craftControllerStepResult(id, "craft_current_equipment", context.Now)
	case TaskIDCraftFutureEquipment:
		if reason, failed := b.crafter.TakeFailure(craftGoalFutureEquipment); failed {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_future_failed", BlockReason: reason, Result: "retry_scheduled"}
		}
		if !b.crafter.Busy() {
			if err := b.crafter.QueueFutureEquipment(b.config.CraftCount); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "future_craft_queue_failed", BlockReason: err.Error(), Result: "queue_failed"}
			}
		}
		if err := b.tickCraftController(context.Now); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_future_movement_send_failed", BlockReason: err.Error()}
		}
		if reason, failed := b.crafter.TakeFailure(craftGoalFutureEquipment); failed {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_future_failed", BlockReason: reason, Result: "retry_scheduled"}
		}
		if b.crafter.WaitingForMaterials() {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "material_batch_dependency_required",
				BlockReason:   "claim_craft_materials_pending"}
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "craft_future_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next}
		}
		if next, reason, backingOff := b.crafter.NoCandidateBackoff(craftGoalFutureEquipment, context.Now); backingOff {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "craft_future_no_candidate_backoff", BlockReason: reason, NextEligibleAt: next}
		}
		return b.craftControllerStepResult(id, "craft_future_equipment", context.Now)
	case TaskIDCraftShell:
		period := context.Now.Format("20060102")
		snapshot, snapshotOK := taskServerSnapshot(context.Snapshot)
		if snapshotOK && snapshot.Resources.PeriodKey != "" {
			period = snapshot.Resources.PeriodKey
		}
		recipe, recipeOK := selectedShellRecipe(snapshot)
		if !snapshotOK || !recipeOK {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "shell_recipe_data_missing", PeriodKey: period}
		}
		if reason, failed := b.crafter.TakeFailure(craftGoalShell); failed {
			return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "shell_craft_attempt_failed",
				BlockReason: reason, PeriodKey: period, Result: "bounded_attempt_complete"}
		}
		if !b.crafter.Busy() {
			if err := b.crafter.QueueShell(recipe.ID, b.config.ShellCraftCount); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "shell_queue_failed",
					BlockReason: err.Error(), Result: "queue_failed"}
			}
		}
		if err := b.tickCraftController(context.Now); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_shell_movement_send_failed", BlockReason: err.Error(), PeriodKey: period}
		}
		if reason, failed := b.crafter.TakeFailure(craftGoalShell); failed {
			return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "shell_craft_attempt_failed",
				BlockReason: reason, PeriodKey: period, Result: "bounded_attempt_complete"}
		}
		if b.crafter.WaitingForMaterials() {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "material_batch_dependency_required",
				BlockReason:   "claim_craft_materials_pending", PeriodKey: period}
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "craft_shell_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next, PeriodKey: period}
		}
		if !b.crafter.Busy() {
			return TaskStepResult{Status: TaskStatusDoneForPeriod,
				TriggerReason: "shell_craft_attempt_completed", PeriodKey: period,
				Result: "bounded_attempt_complete"}
		}
		result := b.craftControllerStepResult(id, "craft_shell", context.Now)
		result.PeriodKey = period
		return result
	case TaskIDBuyMantle:
		return b.stepBuyMantle(context)
	case TaskIDTransferEnhancement:
		if b.forge.ParkedReplacement() {
			if b.forge.state == forgeSubmitTransfer && !b.forge.validStationProof(context.Now) {
				if result, waiting := b.ensureForgeStation(id, context.Now); waiting {
					return result
				}
			}
			b.forge.Tick(context.Now)
			return b.controllerStepResult(b.forge.Active(), b.forge.InFlight(), b.forge.AwaitingSnapshot(),
				"enhancement_transfer_reconcile", context.Now,
				[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
		}
		needsStation := !b.forge.Active() ||
			b.forge.state == forgeSubmitTransfer && !b.forge.validStationProof(context.Now)
		if needsStation {
			if result, waiting := b.ensureForgeStation(id, context.Now); waiting {
				return result
			}
		}
		started := b.forge.Active()
		if !started && b.onboarder != nil && b.onboarder.ProfileRepairPending() {
			started = b.forge.startProfileReplacement(context.Now)
		} else if !started {
			started = b.forge.startReplacement(context.Now)
		}
		if !started {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "enhancement_transfer_plan_changed", Result: "reconcile_required"}
		}
		b.forge.Tick(context.Now)
		return b.controllerStepResult(b.forge.Active(), b.forge.InFlight(), b.forge.AwaitingSnapshot(),
			"enhancement_transfer", context.Now,
			[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
	case TaskIDEnhanceEquipment:
		if !b.forge.Active() && !b.forge.InFlight() {
			if reason := b.hourlyChainBlocked(context.Now); reason != "" {
				return TaskStepResult{Status: TaskStatusWaitingExternal,
					BlockReason: "hourly_chain_blocked:" + reason}
			}
		}
		if !b.forge.Active() {
			if result, waiting := b.ensureForgeStation(id, context.Now); waiting {
				return result
			}
		}
		if !b.forge.Active() && !b.forge.startEnhance(context.Now) {
			if retryAt := b.forge.enhancementWorkflowRetryAt(); !retryAt.IsZero() && context.Now.Before(retryAt) {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "enhancement_workflow_backoff", BlockReason: "next_eligible_at",
					NextEligibleAt: retryAt}
			}
			if b.forge.operations == nil {
				return TaskStepResult{Status: TaskStatusParked,
					TriggerReason: "enhancement_admin_unavailable"}
			}
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "enhancement_plan_changed", Result: "reconcile_required"}
		}
		b.forge.Tick(context.Now)
		return b.controllerStepResult(b.forge.Active(), b.forge.InFlight(), b.forge.AwaitingSnapshot(),
			"equipment_enhancement", context.Now,
			[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
	case TaskIDConvertCrystals:
		if !b.forge.Active() && !b.forge.InFlight() {
			if reason := b.hourlyChainBlocked(context.Now); reason != "" {
				return TaskStepResult{Status: TaskStatusWaitingExternal,
					BlockReason: "hourly_chain_blocked:" + reason}
			}
		}
		if b.forge.operations == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "crystal_exchange_admin_unavailable"}
		}
		if retryAt := b.forge.enhancementWorkflowRetryAt(); !retryAt.IsZero() && context.Now.Before(retryAt) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "enhancement_workflow_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: retryAt}
		}
		if b.forge.exchangeFlight == nil && !b.forge.validStationProof(context.Now) {
			if result, waiting := b.ensureForgeStation(id, context.Now); waiting {
				return result
			}
		}
		if !b.forge.isExchangeActive() {
			if snapshot, ok := taskServerSnapshot(context.Snapshot); ok &&
				snapshot.Crafting.NextCrystalExchange != nil {
				if err := b.forge.QueueCrystalExchange(*snapshot.Crafting.NextCrystalExchange); err != nil {
					return TaskStepResult{Status: TaskStatusFailedRetryable,
						TriggerReason: "crystal_exchange_queue_failed", BlockReason: err.Error()}
				}
			}
		}
		b.forge.Tick(context.Now)
		if retryAt := b.forge.enhancementWorkflowRetryAt(); !retryAt.IsZero() && context.Now.Before(retryAt) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "enhancement_workflow_backoff", BlockReason: "next_eligible_at",
				NextEligibleAt: retryAt}
		}
		if b.forge.isExchangeActive() && !b.forge.Active() {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "crystal_exchange_queued", NextEligibleAt: context.Now.Add(taskPollInterval),
				PendingOperation: "crystal_exchange", RetainLeases: []LeaseKind{LeaseItem},
				Result: "retry_controller_step"}
		}
		return b.controllerStepResult(b.forge.Active(), b.forge.InFlight(), b.forge.AwaitingSnapshot(),
			"crystal_exchange", context.Now,
			[]LeaseKind{LeaseItem}, b.taskWatchdogProgress(id))
	case TaskIDAutoAcceptNormalTeam:
		if b.team != nil && b.team.MemberMutationPending() {
			return b.teamMemberMutationWaitStep(context.Now)
		}
		if b.organizer != nil && b.organizer.RitualActive() {
			b.releaseNormalTeamBinding()
			return TaskStepResult{Status: TaskStatusParked, TriggerReason: "organization_binding_active",
				BlockReason: "organization_team_purpose_active"}
		}
		token, acquired := b.team.AcquireBinding(TeamBindingRequest{
			Purpose: TeamPurposeNormalGroup, PartyID: b.team.TeamID(),
			OwnerToken: "normal-team:" + b.role,
		})
		if !acquired {
			return TaskStepResult{Status: TaskStatusParked, TriggerReason: "normal_team_binding_conflict",
				BlockReason: "team_binding_owned"}
		}
		b.normalTeamBinding = token
		organizationAction := false
		if b.organizer != nil && b.organizer.Active() {
			pending, reason := b.organizer.TaskPending(context.Now)
			organizationAction = pending && strings.HasPrefix(reason, "team_") &&
				reason != "team_friendship"
		}
		if organizationAction {
			if !b.organizer.TickForTask(id, context.Now) {
				return TaskStepResult{Status: TaskStatusNotApplicable,
					TriggerReason: "normal_team_no_action"}
			}
			if detail, failed := b.organizer.TakeStepError(); failed {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "organization_step_failed", BlockReason: detail}
			}
			if retained, pending := b.organizationTravelWaitLeases(id); pending {
				return TaskStepResult{Status: TaskStatusWaitingReceipt,
					TriggerReason:    "organization_travel_pending",
					NextEligibleAt:   context.Now.Add(taskPollInterval),
					PendingOperation: "organization_travel", RetainLeases: retained,
					Result: "movement_poll_required"}
			}
		} else if b.team.ActionReady(context.Now) {
			b.team.Tick(context.Now)
			if err := b.team.TakeStepError(); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "team_send_failed", BlockReason: err.Error()}
			}
			if b.team.MemberMutationPending() {
				return b.teamMemberMutationWaitStep(context.Now)
			}
		} else {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "normal_team_no_action"}
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "team_reply_step_complete",
			NextEligibleAt: context.Now.Add(taskPollInterval), Result: "observed_or_sent"}
	case TaskIDReturnHome:
		return b.stepHomeReturn(context)
	case TaskIDMove:
		if result, decided := b.settledParkStep(context); decided {
			return result
		}
		if b.mover.Busy() {
			b.mover.Tick(context.Now)
		} else {
			b.mover.Wander(context.Now)
		}
		return b.movementStepResult("wander", context.Now)
	case TaskIDFormation:
		if b.mover.Busy() {
			b.mover.Tick(context.Now)
		} else {
			b.spreader.Tick(context.Now)
		}
		return b.movementStepResult("formation", context.Now)
	case TaskIDFollowLeader:
		if _, regroup := b.tongKim.leaderRegroupPoint(context.Now); regroup {
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "tong_kim_leader_regroup_owns_movement"}
		}
		if reason := b.tongKim.battlefieldCampHoldReason(context.Now); reason != "" {
			return TaskStepResult{Status: TaskStatusNotApplicable, BlockReason: reason}
		}
		// [FIX_TK_FOLLOW_LEADER 2026-09-05] Cùng vị ngữ với nhánh reconcile ở
		// trên — hai tầng phải hỏi CÙNG một câu, nếu không reconcile bảo "có
		// việc" mà step bảo "không làm được" và task quay vòng vĩnh viễn
		// (CLAUDE.md §5.2). Chỉ HUỶ Ý ĐỊNH DỊCH CHUYỂN, KHÔNG buông làn và
		// KHÔNG dừng chân: đi bộ bám đội trưởng vẫn là việc phải làm trong Tống
		// Kim và Bạch Hổ Đường.
		if b.pkTransportRestricted(context.Now) && b.follower != nil &&
			b.follower.phase != phaseIdle {
			b.follower.cancelTeleport(context.Now, "pk_event_transport_restricted")
		}
		if b.training != nil && b.training.RouteOwnsMovement() &&
			!b.followLeaderOutranksTrainingRoute(context.Now) {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "training_route_owns_movement", Result: "movement_released"}
		}
		if reason := requiredCombatProfileBlockReasonForTask(b, context.Now,
			TaskIDFollowLeader); reason != "" {
			if b.mover != nil && b.mover.Busy() {
				b.mover.Stop(context.Now, "profile_not_ready:"+reason)
			}
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "profile_not_ready:" + reason, Result: "movement_released"}
		}
		combatRadius := phase6SafeCastMax
		b.follower.SetTransportRestricted(b.pkTransportRestricted(context.Now))
		if snapshot, ok := taskServerSnapshot(context.Snapshot); ok {
			// Đã đứng trong tầm đánh thì không ai được kéo chân đi. Xem
			// followLeaderYieldsToEngagedCombat.
			if b.followLeaderYieldsToEngagedCombat(snapshot, context.Now) {
				if b.mover != nil && b.mover.Busy() {
					b.mover.Stop(context.Now, "combat_engaged_in_position")
				}
				return TaskStepResult{Status: TaskStatusNotApplicable,
					TriggerReason: "combat_engaged_in_position", Result: "movement_released"}
			}
			// [FIX_TK_MOUNT_COMBAT_GUARD 2026-09-05] Quyền đánh trên ngựa phải
			// chịu cả luật của session sự kiện. Trước đây nhánh FollowLeader ghi
			// đè cờ Tống Kim do Tick đã đặt, khiến thành viên vẫn đánh trên ngựa.
			b.follower.SetMountedCombatAllowed(
				phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) &&
					b.currentFlowPlan().Travel.AllowMountCombat)
			combatRadius = phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level)
		}
		b.follower.Observe(context.Now, b.phase6FollowerCombatActive(context.Now), combatRadius)
		if b.mover.Busy() && !b.follower.followDecisionDue(context.Now) {
			b.mover.Tick(context.Now)
		} else {
			b.follower.Tick(context.Now)
		}
		return b.movementStepResult("follow", context.Now)
	case TaskIDUseQianKunTalisman:
		if b.pkTransportRestricted(context.Now) {
			if b.follower != nil {
				b.follower.cancelTeleport(context.Now, "pk_event_transport_restricted")
			}
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "pk_event_transport_restricted", Result: "teleport_cancelled"}
		}
		if reason := requiredCombatProfileBlockReasonForTask(b, context.Now,
			TaskIDUseQianKunTalisman); reason != "" {
			if b.follower != nil {
				b.follower.cancelTeleport(context.Now, "profile_not_ready:"+reason)
			}
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "profile_not_ready:" + reason, Result: "teleport_cancelled"}
		}
		if b.training != nil && b.training.BlocksLeaderTeleport() {
			if b.follower != nil {
				b.follower.cancelTeleport(context.Now, "training_route_blocks_leader_teleport")
			}
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "training_route_blocks_leader_teleport", Result: "teleport_cancelled"}
		}
		if b.follower.phase == phaseWaitItem && !b.shouldTeleportToLeader(context.Now) {
			b.follower.setPhase(context.Now, phaseIdle, "teleport_no_longer_required")
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "teleport_no_longer_required", Result: "grant_wait_cancelled"}
		}
		if b.follower.phase == phaseIdle && !b.shouldTeleportToLeader(context.Now) {
			if !b.shouldPrefetchTalisman(context.Now) {
				return TaskStepResult{Status: TaskStatusNotApplicable,
					TriggerReason: "teleport_not_required", Result: "no_action"}
			}
			if !b.follower.prefetchTeleportItem(context.Now) {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "teleport_prefetch_failed", BlockReason: "grant_request_not_created"}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "teleport_prefetch_requested", NextEligibleAt: context.Now.Add(taskPollInterval),
				PendingOperation: b.follower.grantRequestID, Receipt: b.follower.grantRequestID}
		}
		b.follower.Tick(context.Now)
		if b.follower.phase == phaseWaitItem {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "teleport_item_grant_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				PendingOperation: b.follower.grantRequestID, Receipt: b.follower.grantRequestID,
				RetainLeases: []LeaseKind{LeaseItem}}
		}
		if b.follower.phase == phaseUsedItem || b.follower.phase == phaseDialogAnswered {
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "teleport_confirmation_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				PendingOperation: "qian_kun_teleport",
				RetainLeases:     []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}}
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "teleport_step_complete",
			NextEligibleAt: context.Now.Add(taskPollInterval), Result: "reconcile_required"}
	case TaskIDTradeShell:
		if b.trader.PendingRequest() {
			b.trader.StartPendingRequest(context.Now)
		} else {
			if next, backingOff := b.trader.BackoffUntil(context.Now); backingOff {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "shell_trade_retry_backoff", BlockReason: "next_eligible_at",
					NextEligibleAt: next}
			}
			b.trader.Tick(context.Now)
		}
		if !b.trader.Active() {
			if next, backingOff := b.trader.BackoffUntil(context.Now); backingOff {
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason: "shell_trade_retry_backoff", BlockReason: "next_eligible_at",
					NextEligibleAt: next}
			}
		}
		return b.controllerStepResult(b.trader.Active(), b.trader.InFlight(), b.trader.AwaitingSnapshot(),
			"shell_trade", context.Now,
			[]LeaseKind{LeaseAction, LeaseItem, LeaseDialog}, b.taskWatchdogProgress(id))
	default:
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "no_action_adapter",
			Result: "no_action"}
	}
}

func (b *Bot) reconcileOnboarding(id TaskID, context TaskContext) TaskEvaluation {
	if b.onboarder == nil {
		return taskParked("onboard_controller_unavailable")
	}
	phase := b.onboarder.Phase()
	if phase == "failed" {
		return TaskEvaluation{Status: TaskStatusFailedSafe, TriggerReason: "onboarding_failed",
			BlockReason: phase, Result: "failed_safe"}
	}
	if phase == "idle" {
		return taskNotApplicable("onboarding_not_required")
	}
	if phase == "done" {
		return taskDone("login", "onboarding_complete")
	}
	if phase == "profile_repair_pending" {
		return taskParked("minimum_combat_profile_pending")
	}
	wanted := onboardingTaskForPhase(phase)
	if wanted == id {
		// Quá hạn thì trả READY, KHÔNG trả WAITING_RECEIPT nữa. Xem
		// Onboarder.ReceiptOverdue: hạn giờ của bước nằm trong Tick(), mà Tick()
		// chỉ chạy ở bước — nên chờ biên nhận vô hạn ở đây là khoá luôn cái đồng
		// hồ duy nhất gỡ được bế tắc, trong khi vẫn giữ ba lease.
		if b.onboarder.InFlight() && !b.onboarder.ReceiptOverdue(context.Now) {
			return taskWaitingReceiptWithLeases(context,
				"onboarding_phase_pending", []LeaseKind{LeaseAction, LeaseItem, LeaseDialog})
		}
		return taskReady("onboarding_phase:" + phase)
	}
	return taskNotApplicable("different_onboarding_phase:" + phase)
}

func onboardingTaskForPhase(phase string) TaskID {
	switch {
	case phase == "equip":
		return TaskIDAutoEquip
	case phase == "horse_start" || phase == "horse_pick" || phase == "horse_confirm" || phase == "horse_wait":
		return TaskIDOnboardHorse
	case phase == "join_open" || phase == "join_root" || phase == "join_pick" || phase == "join_confirm" ||
		phase == "join_ack" || phase == "join_verify" || phase == "route_verify":
		return TaskIDOnboardInitializeCharacter
	default:
		return TaskIDOnboardGrantItems
	}
}

func (b *Bot) reconcileOrganizationTask(id TaskID, snapshot ServerSnapshot,
	context TaskContext) TaskEvaluation {
	now := context.Now
	if b.organizer == nil || !b.organizer.Active() {
		return taskNotApplicable("organization_not_configured")
	}
	// Organization travel is a polled controller operation, not a packet receipt.
	// Keep its movement lease across unrelated snapshot revisions; otherwise every
	// reconciliation stops the mover and rebuilds the same path from its first leg.
	if context.State.PendingOperation == "organization_travel" {
		if retained, waiting := b.organizationTravelWaitLeases(id); waiting {
			return taskMovementPollingWithLeases(context, "organization_travel_pending", retained)
		}
	}
	if context.State.Status == TaskStatusCooldown &&
		!context.State.NextEligibleAt.IsZero() && now.Before(context.State.NextEligibleAt) {
		if b.organizer.Holding() {
			return taskMovementPolling(context, "organization_hold")
		}
		if _, waiting := b.organizationTravelWaitLeases(id); waiting {
			return taskMovementPolling(context, "organization_travel_pending")
		}
	}
	pending, reason := b.organizer.TaskPending(now)
	if pending && b.organizer.NeedsCash() && !b.organizer.CashAvailable() {
		return taskParked("organization_cash_provider_unavailable")
	}
	rosterUnknown := snapshot.Organization.Kin.HasKin && !snapshot.Organization.Kin.RosterMeta.Known ||
		snapshot.Organization.Tong.HasTong && !snapshot.Organization.Tong.RosterMeta.Known
	if !pending {
		if snapshot.Organization.Kin.HasKin &&
			(id == TaskIDClanCreateTeam || id == TaskIDClanJoinCreateTeam || id == TaskIDClanCreate) {
			return taskDone("organization", "clan_state_confirmed")
		}
		if snapshot.Organization.Tong.HasTong &&
			(id == TaskIDGuildCreateTeam || id == TaskIDGuildJoinCreateTeam || id == TaskIDGuildCreate) {
			return taskDone("organization", "guild_state_confirmed")
		}
		if rosterUnknown {
			return taskWaitingData("organization_roster_snapshot_unknown")
		}
		return taskWaitingExternal("organization_peer_or_snapshot_pending")
	}
	if strings.HasPrefix(reason, "team_") && reason != "team_friendship" &&
		!b.organizer.RitualActive() {
		return taskNotApplicable("normal_team_task:" + reason)
	}
	wanted := organizationTaskForReason(reason, snapshot)
	if wanted == id {
		if reason == "kin_founding_ritual" || reason == "tong_founding_ritual" {
			if b.team != nil && b.team.ActionReady(now) {
				return taskReady("organization_team_action:" + reason)
			}
			return taskWaitingExternal("waiting_" + reason + "_team_action")
		}
		if rosterUnknown {
			return taskReady("organization_snapshot_refresh:" + reason)
		}
		return taskReady("organization:" + reason)
	}
	if snapshot.Organization.Kin.HasKin && id == TaskIDClanCreate {
		return taskDone("organization", "clan_state_confirmed")
	}
	if snapshot.Organization.Tong.HasTong && id == TaskIDGuildCreate {
		return taskDone("organization", "guild_state_confirmed")
	}
	return taskNotApplicable("different_organization_task:" + reason)
}

// organizationFriendshipReason cho biết lý do "còn việc tổ chức" này CHỈ là
// một quan hệ hảo hữu chưa lập được.
//
// Vì sao phải tách riêng: hảo hữu là quan hệ XÃ GIAO. Nó không mở cửa cho bất
// kỳ hành vi nào khác của bot — không phải điều kiện để đi theo đội trưởng,
// không phải điều kiện để ra đòn, không phải điều kiện để nhận bãi luyện. Nó có
// làn riêng (TaskIDFriendship / TaskIDClanFriendship) và làn đó chỉ giữ
// LeaseAction.
//
// Và nó KHÔNG BAO GIỜ hoàn tất được ở lần đăng nhập thứ hai. Bằng chứng từ
// GameCenter: Relation:AddRelation_GC gọi CheckCanAddRelation ->
// KRelation.CanCreateRelation, mà bản dựng cho TMPFRIEND
// (kbidunequalrelationfactory_t.h) trả FALSE ngay khi quan hệ ĐÃ TỒN TẠI theo
// một trong hai chiều; krelationrulemanager.cpp còn cấm tạo TMPFRIEND khi đã có
// BINDFRIEND. Cả hai đường đều về emKEADDRELATION_FAIL = 0 — đúng con số đo
// được: 810/810 dòng ORG_FRIEND_ADD_REJECTED mang result=0 và 0 dòng
// ORG_FRIEND_ADD_CONFIRMED trong phiên đăng nhập lại 30/08/2026, trong khi
// phiên chạy từ đầu có 60/60 xác nhận.
//
// Hậu quả khi để nó nằm trên đường chặn: organizer.TaskPending() trả
// "team_friendship" vĩnh viễn -> requiredCombatProfileBlockReason trả
// "organization_profile_pending:team_friendship" -> FOLLOW_LEADER trả
// NOT_APPLICABLE với profile_not_ready. Đo trên chính phiên đó, nhân vật Raiden:
// 4.792 lượt FOLLOW_LEADER READY->NOT_APPLICABLE trong 17 phút, đứng nguyên tại
// Thành Đô Phủ trong khi đội trưởng ở Hoàng Hạc Lâu. Đó là "team bị xé lẻ" và
// "nhóm đầy mà thành viên không đi theo".
func organizationFriendshipReason(reason string) bool {
	return reason == "team_friendship" || reason == "kin_friendship" ||
		reason == "tong_ritual_friendship" || strings.HasSuffix(reason, "_friendship")
}

// organizationTaskBlocksProgress là câu hỏi "việc tổ chức này có quyền hoãn
// việc khác của bot không".
//
// Chỉ có một câu trả lời "không": hảo hữu. Mọi lý do khác — lập tộc, lập bang,
// mời vào tổ đội, bàn giao chức vụ — đều thật sự cần nhân vật đứng yên hoặc di
// chuyển theo nghi thức, nên chúng giữ nguyên quyền hoãn.
func organizationTaskBlocksProgress(reason string) bool {
	return reason != "" && !organizationFriendshipReason(reason)
}

func organizationTaskForReason(reason string, snapshot ServerSnapshot) TaskID {
	switch {
	case reason == "membership_snapshot_pending":
		return TaskIDClanJoinCreateTeam
	case reason == "kin_friendship":
		return TaskIDClanFriendship
	case reason == "friend_reply" || reason == "team_friendship":
		return TaskIDFriendship
	case strings.HasPrefix(reason, "tong_"):
		switch {
		case reason == "tong_founding_ritual":
			return TaskIDGuildJoinCreateTeam
		case strings.Contains(reason, "build_party"):
			return TaskIDGuildCreateTeam
		case strings.Contains(reason, "wait_party") || strings.Contains(reason, "wait_kins"):
			return TaskIDGuildJoinCreateTeam
		case strings.Contains(reason, "release") || strings.Contains(reason, "leave"):
			return TaskIDGuildReleaseCreateTeam
		case strings.Contains(reason, "invite") || strings.Contains(reason, "office"):
			return TaskIDGuildAppointOfficers
		default:
			return TaskIDGuildCreate
		}
	case strings.HasPrefix(reason, "kin_"):
		switch {
		case reason == "kin_founding_ritual":
			return TaskIDClanJoinCreateTeam
		case strings.Contains(reason, "build_party"):
			return TaskIDClanCreateTeam
		case strings.Contains(reason, "wait_party") || strings.Contains(reason, "wait_self"):
			return TaskIDClanJoinCreateTeam
		case strings.Contains(reason, "invite"):
			return TaskIDClanInviteMembers
		case strings.Contains(reason, "promote") || strings.Contains(reason, "assistant"):
			return TaskIDClanAppointOfficers
		case strings.Contains(reason, "release") || strings.Contains(reason, "leave"):
			return TaskIDClanReleaseCreateTeam
		default:
			return TaskIDClanCreate
		}
	case reason == "team_orphaned_dismiss" || reason == "team_dismissing":
		if snapshot.Organization.Kin.HasKin {
			return TaskIDGuildReleaseCreateTeam
		}
		return TaskIDClanReleaseCreateTeam
	case reason == "team_create":
		if snapshot.Organization.Kin.HasKin {
			return TaskIDGuildCreateTeam
		}
		return TaskIDClanCreateTeam
	case strings.HasPrefix(reason, "team_wait_invite"):
		if snapshot.Organization.Kin.HasKin {
			return TaskIDGuildJoinCreateTeam
		}
		return TaskIDClanJoinCreateTeam
	case reason == "pending_reply" || reason == "founding_ritual":
		if snapshot.Organization.Kin.HasKin {
			return TaskIDGuildJoinCreateTeam
		}
		return TaskIDClanJoinCreateTeam
	default:
		return TaskIDClanCreate
	}
}

// craftReadinessMissingRecipe trả về công thức mà chính bộ đo của task chế đồ
// đang chờ được học. Dùng currentEquipmentCraftReadiness chứ không gọi thẳng
// equipmentReadinessExhaustive: đó đúng là hàm mà reconcileCurrentEquipmentCraft
// dùng để quyết định PARKED, nên hai bên không thể lệch nhau nữa.
func (b *Bot) craftReadinessMissingRecipe(snapshot ServerSnapshot) (uint16, bool) {
	if b == nil || b.crafter == nil {
		return 0, false
	}
	readiness := b.currentEquipmentCraftReadiness(snapshot)
	if readiness.recipe.ID != 0 && !b.crafter.knownRecipes[readiness.recipe.ID] {
		return readiness.recipe.ID, true
	}
	return 0, false
}

func (b *Bot) reconcileRecipeClaim(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	_, missing := b.requiredMissingRecipe(snapshot)
	if context.State.Receipt != "" {
		if requestedRecipe, confirmed := confirmedRecipeFromOperationDetail(context.State.Result); confirmed && b.crafter != nil && !b.crafter.knownRecipes[requestedRecipe] {
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason: "recipe_receipt_confirmed", PendingOperation: context.State.PendingOperation,
				Receipt: context.State.Receipt, Result: context.State.Result,
				RequiredLeases: []LeaseKind{}}
		}
		if requestedRecipe, ok := recipeIDFromOperationDetail(context.State.Result); ok &&
			b.crafter != nil && b.crafter.knownRecipes[requestedRecipe] {
			if missing {
				return taskReady("next_required_recipe_missing")
			}
			return taskDone(snapshot.Resources.PeriodKey, "recipe_snapshot_confirmed")
		}
	}
	if !missing {
		if context.State.PendingOperation != "" {
			return taskDone(snapshot.Resources.PeriodKey, "recipe_snapshot_confirmed")
		}
		return taskNotApplicable("no_required_recipe_missing")
	}
	if b.operations == nil {
		return taskParked("recipe_admin_unavailable")
	}
	requestID := context.State.PendingOperation
	if requestID == "" {
		return taskReady("required_recipe_missing")
	}
	deadline := context.State.NextEligibleAt
	if context.State.Receipt == "" {
		status, detail, tracking := inspectAdminOperation(b.operations, requestID)
		if tracking != adminOperationTrackingReceipt {
			// Cùng lý do như CLAIM_CRAFT_MATERIALS: trần tuyệt đối phải đứng
			// ngoài cổng hạn chót, vì hạn chót tự gia hạn mỗi vòng.
			if taskAdminReceiptExhausted(context.State, context.Now) {
				return TaskEvaluation{Status: TaskStatusFailedRetryable,
					TriggerReason: "recipe_receipt_timeout", BlockReason: "receipt_wait_cap_reached",
					Result: "timeout"}
			}
			if !deadline.IsZero() && !context.Now.Before(deadline) {
				if tracking == adminOperationTrackingMissing {
					return TaskEvaluation{Status: TaskStatusFailedRetryable,
						TriggerReason: "recipe_receipt_timeout", BlockReason: "receipt_not_found",
						Result: "timeout"}
				}
				deadline = context.Now.Add(craftMaterialReceiptRecheck)
			}
			if deadline.IsZero() {
				deadline = context.Now.Add(b.cashReceiptWait())
			}
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "recipe_receipt_pending", BlockReason: "receipt_not_found",
				NextEligibleAt: deadline, PendingOperation: requestID, Result: context.State.Result,
				RequiredLeases: []LeaseKind{}}
		}
		if status != "OK" {
			return TaskEvaluation{Status: TaskStatusFailedRetryable, TriggerReason: "recipe_request_rejected",
				BlockReason: detail, Receipt: requestID, Result: status}
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "recipe_snapshot_pending", BlockReason: "fresh_recipe_snapshot_required",
			NextEligibleAt: context.Now.Add(craftAdminSyncTimeout), PendingOperation: requestID,
			Receipt: requestID, Result: detail, RequiredLeases: []LeaseKind{}}
	}
	if !deadline.IsZero() && !context.Now.Before(deadline) {
		return TaskEvaluation{Status: TaskStatusFailedRetryable,
			TriggerReason: "recipe_snapshot_timeout", BlockReason: "fresh_recipe_snapshot_required",
			Result: context.State.Result, RequiredLeases: []LeaseKind{}}
	}
	if deadline.IsZero() {
		deadline = context.Now.Add(craftAdminSyncTimeout)
	}
	return TaskEvaluation{Status: TaskStatusWaitingReceipt,
		TriggerReason: "recipe_snapshot_pending", BlockReason: "fresh_recipe_snapshot_required",
		NextEligibleAt: deadline, PendingOperation: requestID, Receipt: context.State.Receipt,
		Result: context.State.Result, RequiredLeases: []LeaseKind{}}
}

func recipeIDFromOperationDetail(detail string) (uint16, bool) {
	var recipeID uint16
	if _, err := fmt.Sscanf(detail, "recipe=%d", &recipeID); err != nil || recipeID == 0 {
		return 0, false
	}
	return recipeID, true
}

func confirmedRecipeFromOperationDetail(detail string) (uint16, bool) {
	recipeID, ok := recipeIDFromOperationDetail(detail)
	if !ok {
		return 0, false
	}
	for _, field := range strings.Fields(detail) {
		if field == "known=1" {
			return recipeID, true
		}
	}
	return 0, false
}

func (b *Bot) reconcileMaterialClaim(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if b.crafter == nil {
		return taskParked("craft_material_controller_unavailable")
	}
	batch, eligibleAt, needed := b.crafter.MaterialRequirement()
	if !needed {
		return taskNotApplicable("material_batch_dependency_absent")
	}
	if b.crafter.MaterialTargetsSatisfied() {
		return TaskEvaluation{Status: TaskStatusReady,
			TriggerReason:  "craft_material_inventory_confirmed",
			RequiredLeases: []LeaseKind{}}
	}
	requestID := context.State.PendingOperation
	if requestID == "" {
		if context.Now.Before(eligibleAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "craft_material_cluster_delay", BlockReason: "next_eligible_at",
				NextEligibleAt: eligibleAt}
		}
		if b.operations == nil || !snapshot.Resources.CanRequestCraftMaterials {
			return taskParked("craft_material_admin_unavailable")
		}
		return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "craft_material_batch_deficit",
			RequiredLeases: []LeaseKind{LeaseAction, LeaseMovement, LeaseItem}}
	}
	if requestID == craftMaterialStationOperation {
		next := context.State.NextEligibleAt
		if next.IsZero() {
			next = context.Now.Add(taskPollInterval)
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "craft_material_station_pending", BlockReason: "movement_in_progress",
			NextEligibleAt: next, PendingOperation: craftMaterialStationOperation,
			RequiredLeases: []LeaseKind{LeaseMovement}}
	}
	if b.operations == nil {
		return taskParked("craft_material_admin_unavailable")
	}

	deadline := context.State.NextEligibleAt
	receiptID, detail := context.State.Receipt, context.State.Result
	if receiptID == "" {
		status, operationDetail, tracking := inspectAdminOperation(b.operations, requestID)
		if tracking != adminOperationTrackingReceipt {
			// Trần TUYỆT ĐỐI phải xét TRƯỚC hạn chót cuộn: hạn chót được gia hạn
			// thêm craftMaterialReceiptRecheck ở cuối mỗi vòng, nên đặt trần bên
			// trong cổng "đã tới hạn chót" là để nó không bao giờ nổ. Đó là lý do
			// ChuBáThông chờ cùng một request từ 18:18:15 tới hết phiên ngày
			// 27/08/2026 trong khi trần 6 phút vẫn nằm sẵn trong code: item
			// workflow bị khoá theo, rồi YOULONG_FAST_COMPLETE bị PARK vĩnh viễn
			// và nhân vật không bao giờ đi du long.
			if taskAdminReceiptExhausted(context.State, context.Now) {
				return TaskEvaluation{Status: TaskStatusFailedRetryable,
					TriggerReason: "craft_material_receipt_timeout",
					BlockReason:   "receipt_wait_cap_reached", Result: "timeout",
					RequiredLeases: []LeaseKind{}}
			}
			if !deadline.IsZero() && !context.Now.Before(deadline) {
				if tracking == adminOperationTrackingMissing {
					return TaskEvaluation{Status: TaskStatusFailedRetryable,
						TriggerReason: "craft_material_request_missing",
						BlockReason:   "request_absent_without_receipt", Result: "lost",
						RequiredLeases: []LeaseKind{}}
				}
				// A live row may legitimately wait beyond the local receipt window when
				// several GameServers are draining one shared file. Keep its immutable
				// request ID and recheck; never manufacture a second batch here.
				deadline = context.Now.Add(craftMaterialReceiptRecheck)
			}
			if deadline.IsZero() {
				deadline = context.Now.Add(b.cashReceiptWait())
			}
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "craft_material_batch_receipt_pending",
				BlockReason:   "receipt_not_found", NextEligibleAt: deadline,
				PendingOperation: requestID,
				RequiredLeases:   craftMaterialPendingLeases(context)}
		}
		if status != "OK" {
			return TaskEvaluation{Status: TaskStatusFailedRetryable,
				TriggerReason: "craft_material_batch_rejected", BlockReason: operationDetail,
				Receipt: requestID, Result: status, RequiredLeases: []LeaseKind{}}
		}
		receiptID, detail = requestID, operationDetail
		deadline = context.Now.Add(craftAdminSyncTimeout)
	}
	if !validCraftMaterialReceipt(detail, batch) {
		return TaskEvaluation{Status: TaskStatusFailedSafe,
			TriggerReason: "craft_material_batch_receipt_invalid", BlockReason: detail,
			PendingOperation: requestID, Receipt: receiptID, Result: detail,
			RequiredLeases: []LeaseKind{}}
	}
	if b.crafter.MaterialTargetsSatisfied() {
		return TaskEvaluation{Status: TaskStatusReady,
			TriggerReason: "craft_material_inventory_confirmed", PendingOperation: requestID,
			Receipt: receiptID, Result: detail,
			RequiredLeases: []LeaseKind{}}
	}
	if deadline.IsZero() {
		deadline = context.Now.Add(craftAdminSyncTimeout)
	} else if !context.Now.Before(deadline) {
		return TaskEvaluation{Status: TaskStatusFailedRetryable,
			TriggerReason: "craft_material_inventory_sync_timeout",
			BlockReason:   "fresh_inventory_snapshot_required", Receipt: receiptID,
			Result: detail, RequiredLeases: []LeaseKind{}}
	}
	return TaskEvaluation{Status: TaskStatusWaitingSnapshot,
		TriggerReason:  "craft_material_inventory_pending",
		BlockReason:    "fresh_inventory_snapshot_required",
		NextEligibleAt: deadline, PendingOperation: requestID,
		Receipt: receiptID, Result: detail,
		RequiredLeases: []LeaseKind{}}
}

func craftMaterialPendingLeases(context TaskContext) []LeaseKind {
	startedAt := context.State.OperationFence.SentAt
	if startedAt.IsZero() {
		startedAt = context.State.LastAttemptAt
	}
	if !startedAt.IsZero() && context.Now.Before(startedAt.Add(craftMaterialVendorHold)) {
		return []LeaseKind{LeaseMovement, LeaseItem}
	}
	return []LeaseKind{}
}

func validCraftMaterialReceipt(detail string, batch craftMaterialBatch) bool {
	fields := make(map[string]string)
	for _, field := range strings.Fields(detail) {
		key, value, found := strings.Cut(field, "=")
		if found {
			fields[key] = value
		}
	}
	if fields["version"] != "1" || fields["source"] != "craft_target_batch" {
		return false
	}
	kinds, err := strconv.Atoi(fields["kinds"])
	if err != nil || kinds != len(batch.Items) {
		return false
	}
	parseSummary := func(key string, optional bool) (uint64, bool) {
		raw, found := fields[key]
		if !found && optional {
			return 0, true
		}
		value, parseErr := strconv.ParseUint(raw, 10, 64)
		return value, found && parseErr == nil
	}
	targetTotal, targetsOK := parseSummary("targets", false)
	afterTotal, afterOK := parseSummary("after", false)
	addedTotal, addedOK := parseSummary("added", false)
	removedTotal, removedOK := parseSummary("removed", true)
	if !targetsOK || !afterOK || !addedOK || !removedOK {
		return false
	}
	expected := make(map[uint32]uint32, len(batch.Items))
	var expectedTotal uint64
	for _, item := range batch.Items {
		expected[item.GoodsID] = item.TargetCount
		expectedTotal += uint64(item.TargetCount)
	}
	seen := make(map[uint32]struct{}, len(batch.Items))
	var receiptAfterTotal uint64
	var receiptAddedTotal uint64
	var receiptRemovedTotal uint64
	for _, token := range strings.Split(fields["items"], ",") {
		parts := strings.Split(token, ":")
		if len(parts) != 5 {
			return false
		}
		goodsID, goodsErr := strconv.ParseUint(parts[0], 10, 32)
		target, targetErr := strconv.ParseUint(parts[1], 10, 32)
		before, beforeErr := strconv.ParseUint(parts[2], 10, 32)
		after, afterErr := strconv.ParseUint(parts[3], 10, 32)
		added, addedErr := strconv.ParseUint(parts[4], 10, 32)
		wanted, ok := expected[uint32(goodsID)]
		if goodsErr != nil || targetErr != nil || beforeErr != nil || afterErr != nil ||
			addedErr != nil || !ok || uint32(target) != wanted || after != target {
			return false
		}
		if before <= after {
			if added != after-before {
				return false
			}
		} else {
			if added != 0 {
				return false
			}
			receiptRemovedTotal += before - after
		}
		if _, duplicate := seen[uint32(goodsID)]; duplicate {
			return false
		}
		seen[uint32(goodsID)] = struct{}{}
		receiptAfterTotal += after
		receiptAddedTotal += added
	}
	return len(seen) == len(expected) && targetTotal == expectedTotal &&
		afterTotal == receiptAfterTotal && afterTotal == expectedTotal &&
		addedTotal == receiptAddedTotal && removedTotal == receiptRemovedTotal
}

func (b *Bot) cashReceiptWait() time.Duration {
	if b != nil && b.config.AdminRequestWait > 0 {
		return b.config.AdminRequestWait
	}
	return 30 * time.Second
}

func (b *Bot) requiredMissingRecipe(snapshot ServerSnapshot) (uint16, bool) {
	if len(snapshot.Crafting.CurrentLevelMissingSlots) != 0 {
		if recipe := snapshot.Crafting.SelectedEquipmentRecipe; recipe != nil &&
			!snapshot.Crafting.SelectedRecipeLearned {
			return recipe.ID, true
		}
		// Còn ô trang bị thiếu mà công thức ĐƯỢC CHỌN đã học rồi thì việc chế đồ
		// vẫn có thể đang tắc ở một công thức KHÁC — nhất là ở bước craft_equip,
		// nơi bộ đo quét mọi ô chứ không chỉ ô được chọn.
		//
		// Hai thước đo trả lời ngược nhau chính là chỗ hỏng. Đo trên log
		// 24/08/2026: CRAFT_CURRENT_LEVEL_EQUIPMENT của 95/198 nhân vật dừng hẳn ở
		// PARKED minimum_combat_equipment_pending:recipe_not_known, trong khi
		// CLAIM_CRAFT_RECIPE của 177 nhân vật kết ở NOT_APPLICABLE
		// no_required_recipe_missing. Không ai đi học cái công thức đang chặn, nên
		// bước craft_equip không bao giờ xong và cả hạm đội không tới được lò rèn.
		//
		// Hỏi đúng bộ đo mà task chế đồ đang dùng để hai bên nói cùng một câu.
		if recipe, ok := b.craftReadinessMissingRecipe(snapshot); ok {
			return recipe, true
		}
		return 0, false
	}
	if b != nil && b.progressionWaveCraftExhaustive() && b.crafter != nil {
		if recipe, ok := b.craftReadinessMissingRecipe(snapshot); ok {
			return recipe, true
		}
		return 0, false
	}
	if b.crafter != nil {
		readiness := b.crafter.futureEquipmentReadiness(taskDailyResourceProjection(snapshot))
		if readiness.recipe.ID != 0 && !b.crafter.knownRecipes[readiness.recipe.ID] {
			return readiness.recipe.ID, true
		}
		if readiness.ready || readiness.needsDaily {
			return 0, false
		}
	}
	if snapshot.Inventory.UnboundSoulStones > 0 && snapshot.Crafting.SelectedShellRecipe != nil &&
		!snapshot.Crafting.SelectedShellRecipeLearned {
		return snapshot.Crafting.SelectedShellRecipe.ID, true
	}
	return 0, false
}

func (b *Bot) reconcileCurrentEquipmentCraft(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if b.crafter == nil {
		return taskParked("craft_controller_unavailable")
	}
	// Đang đứng ở quầy Dã Luyện và còn món để đập thì KHÔNG được kéo đi chế đồ.
	//
	// Chỉ chặn khi chuỗi chế đồ CHƯA bắt đầu (crafter chưa Busy): một lượt chế đồ
	// đang bay dở mà bị đỗ ở đây thì biên nhận của nó không còn ai nhận, và đó là
	// lỗi nặng hơn hẳn thứ van này định sửa. Xem ForgeController.HoldingStation.
	if !b.crafter.Busy() && b.forge != nil && b.forge.HoldingStation(context.Now) {
		return taskParked("forge_station_held:enhancement_in_progress")
	}
	if b.crafter.Busy() {
		owner := b.crafter.taskOwner()
		if owner != TaskIDCraftCurrentEquipment {
			return taskParked("craft_controller_owned_by:" + string(owner))
		}
		if b.crafter.WaitingForMaterials() {
			return taskParked("material_batch_dependency")
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "craft_current_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next}
		}
		leases := b.craftControllerLeases()
		if b.crafter.InFlight() {
			return taskWaitingReceiptWithLeases(context, "craft_receipt_pending", leases)
		}
		if b.crafter.AwaitingSnapshot() {
			return taskWaitingSnapshotWithLeases("craft_inventory_snapshot_pending", context.Now,
				b.craftControllerRetainedLeases())
		}
		if context.State.PendingOperation != "" && b.mover != nil && b.mover.Busy() {
			return taskMovementPollingWithLeases(context, "craft_current_equipment_movement_pending",
				b.craftControllerLeases())
		}
		if _, _, pending := b.craftStationWait(context.Now); pending {
			return b.craftStationWaitEvaluation(context, "craft_current_equipment")
		}
		return taskReadyWithLeases("craft_controller_step_due", b.craftControllerLeases())
	}
	missing := mandatoryCombatEquipmentMissingSlots(snapshot)
	if direct := snapshotDirectCombatProfileUpgradeSlots(snapshot, missing); len(direct) != 0 {
		return taskParked("minimum_combat_equipment_pending:direct_equipment_upgrade_pending:" +
			equipmentSlotNames(direct))
	}
	if len(missing) != 0 &&
		len(snapshot.Crafting.CurrentLevelMissingSlots) == 0 {
		return taskParked("minimum_combat_equipment_pending:no_matching_equipment_recipe:" +
			equipmentSlotNames(missing))
	}
	exhaustive := b.progressionWaveCraftExhaustive()
	if len(snapshot.Crafting.CurrentLevelMissingSlots) == 0 && !exhaustive {
		return taskNotApplicable("current_level_equipment_complete")
	}
	// Không còn ô đồ nào TRỐNG thì cường hoá đi trước vòng chế đồ "vét".
	//
	// Đây đúng luật mà CRAFT_FUTURE và CRAFT_SHELL đã áp từ trước
	// (enhancementWorkflowHasPriority); chỗ này là lỗ hổng duy nhất còn lại, và
	// nó là lỗ hổng đắt nhất vì CRAFT_CURRENT_LEVEL_EQUIPMENT có ưu tiên 960 —
	// cao hơn ENHANCE_EQUIPMENT (920) — nên nó luôn giành làn item trước.
	//
	// Hậu quả đo được trên log 30/08/2026 (ShangTsung, 12:33 → 12:59): cường hoá
	// chạy 4 lượt lúc 12:32–12:33, rồi nhân vật đi Du Long lúc 12:41 và KHÔNG
	// cường hoá thêm lần nào nữa dù túi còn 26 viên huyền tinh cấp 5–9. Mỗi lần
	// về thôn, chuỗi lặp đúng như sau trong khoảng 45 giây:
	//
	//	CRAFT_CURRENT_LEVEL_EQUIPMENT  READY   current_level_craft_plan
	//	                               ...     đi tới quầy chế đồ (~15 giây)
	//	                               PARKED  material_batch_dependency
	//	ENHANCE_EQUIPMENT              PARKED  dependency_pending / safe_zone_required
	//
	// Vòng chế đồ vét ăn trọn cửa sổ ở vùng an toàn rồi park, tuyến luyện cấp
	// kéo nhân vật ra bãi, và ENHANCE_EQUIPMENT không bao giờ tới lượt. Đó chính
	// là "cường hoá trước rồi đi du long, đi du long xong không cường hoá lại".
	//
	// Vế "còn ô đồ trống" KHÔNG bị đụng tới: thiếu đồ mặc vẫn nặng hơn cường hoá,
	// và cả hai nhánh craft kia cũng nhường bằng current_level_equipment_has_priority.
	if len(snapshot.Crafting.CurrentLevelMissingSlots) == 0 &&
		enhancementWorkflowHasPriority(snapshot) {
		return taskParked("equipment_enhancement_has_priority")
	}
	if len(snapshot.Crafting.CurrentLevelMissingSlots) != 0 {
		direct := snapshotDirectCombatProfileUpgradeSlots(snapshot,
			snapshot.Crafting.CurrentLevelMissingSlots)
		if len(direct) != 0 {
			return taskParked("minimum_combat_equipment_pending:direct_equipment_upgrade_pending:" +
				equipmentSlotNames(direct))
		}
	}
	if next, reason, backingOff := b.crafter.NoCandidateBackoff(craftGoalEquipment, context.Now); backingOff {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "craft_current_no_candidate_backoff", BlockReason: reason, NextEligibleAt: next}
	}
	readiness := b.currentEquipmentCraftReadiness(snapshot)
	if readiness.needsDaily {
		return taskParked("daily_resource_dependency")
	}
	if !readiness.ready {
		if craftReadinessUnknown(readiness.reason) {
			return taskWaitingData(readiness.reason)
		}
		if exhaustive && len(snapshot.Crafting.CurrentLevelMissingSlots) == 0 {
			return taskNotApplicable("exhaustive_current_craft_complete:" + readiness.reason)
		}
		// Missing combat slots are mandatory profile work. A temporary resource,
		// recipe, catalog, or admin limitation must remain visibly pending instead
		// of satisfying dependencies through NOT_APPLICABLE and letting unrelated
		// maintenance/training advance as if the set were complete.
		return taskParked("minimum_combat_equipment_pending:" + readiness.reason)
	}
	return taskReady("current_level_craft_plan")
}

func mandatoryCombatEquipmentMissingSlots(snapshot ServerSnapshot) []uint8 {
	worn := make(map[uint8][]EquipmentItemSnapshot, len(primaryEquipmentSlots))
	for _, entry := range snapshot.Equipment.Worn {
		if isPrimaryEquipmentSlot(entry.Slot) {
			worn[entry.Slot] = append(worn[entry.Slot], entry)
		}
		if entry.Item.X != entry.Slot && isPrimaryEquipmentSlot(entry.Item.X) {
			worn[entry.Item.X] = append(worn[entry.Item.X], entry)
		}
	}
	missing := make([]uint8, 0, len(primaryEquipmentSlots))
	for _, slot := range primaryEquipmentSlots {
		entries := worn[slot]
		if len(entries) != 1 {
			missing = append(missing, slot)
			continue
		}
		entry := entries[0]
		item := entry.Item
		templateSlot, slotKnown := gsitem.EquipSlot(item.Template.Detail)
		if entry.Slot != slot || item.Room != gsitem.RoomEquip || item.X != slot || item.Y != 0 ||
			!gsitem.IsEquipGenre(item.Template.Genre) || !slotKnown || templateSlot != slot ||
			!item.HasSyncFields(gsitem.SyncEquipmentFields) || item.Enhance < minimumCombatEnhanceTarget {
			missing = append(missing, slot)
		}
	}
	return missing
}

func (b *Bot) reconcileFutureEquipmentCraft(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if b.crafter == nil {
		return taskParked("craft_controller_unavailable")
	}
	if b.crafter.Busy() {
		owner := b.crafter.taskOwner()
		if owner != TaskIDCraftFutureEquipment {
			return taskParked("craft_controller_owned_by:" + string(owner))
		}
		if b.crafter.WaitingForMaterials() {
			return taskParked("material_batch_dependency")
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "craft_future_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next}
		}
		leases := b.craftControllerLeases()
		if b.crafter.InFlight() {
			return taskWaitingReceiptWithLeases(context, "future_craft_receipt_pending", leases)
		}
		if b.crafter.AwaitingSnapshot() {
			return taskWaitingSnapshotWithLeases("future_craft_inventory_snapshot_pending", context.Now,
				b.craftControllerRetainedLeases())
		}
		if context.State.PendingOperation != "" && b.mover != nil && b.mover.Busy() {
			return taskMovementPollingWithLeases(context, "craft_future_equipment_movement_pending",
				b.craftControllerLeases())
		}
		if _, _, pending := b.craftStationWait(context.Now); pending {
			return b.craftStationWaitEvaluation(context, "craft_future_equipment")
		}
		return taskReadyWithLeases("future_craft_controller_step_due", b.craftControllerLeases())
	}
	if len(snapshot.Crafting.CurrentLevelMissingSlots) != 0 {
		return taskParked("current_level_equipment_has_priority")
	}
	if enhancementWorkflowHasPriority(snapshot) {
		return taskParked("equipment_enhancement_has_priority")
	}
	readiness := b.crafter.futureEquipmentReadiness(taskDailyResourceProjection(snapshot))
	if readiness.needsDaily {
		return taskParked("daily_resource_dependency")
	}
	if !readiness.ready {
		if craftReadinessUnknown(readiness.reason) {
			return taskWaitingData(readiness.reason)
		}
		return taskNotApplicable(readiness.reason)
	}
	if next, reason, backingOff := b.crafter.NoCandidateBackoff(craftGoalFutureEquipment, context.Now); backingOff {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "craft_future_no_candidate_backoff", BlockReason: reason, NextEligibleAt: next}
	}
	return taskReady("future_level_craft_plan")
}

func enhancementWorkflowHasPriority(snapshot ServerSnapshot) bool {
	return snapshot.Crafting.NextEnhancement != nil ||
		snapshot.Crafting.NextCrystalExchange != nil
}

func (b *Bot) reconcileShellCraft(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if b.crafter == nil {
		return taskParked("craft_controller_unavailable")
	}
	if b.crafter.Busy() {
		owner := b.crafter.taskOwner()
		if owner != TaskIDCraftShell {
			return taskParked("craft_controller_owned_by:" + string(owner))
		}
		if b.crafter.WaitingForMaterials() {
			return taskParked("material_batch_dependency")
		}
		if next, backingOff := b.crafter.BackoffUntil(context.Now); backingOff {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "craft_shell_backoff",
				BlockReason: "controller_backoff", NextEligibleAt: next,
				PeriodKey: snapshot.Resources.PeriodKey}
		}
		leases := b.craftControllerLeases()
		if b.crafter.InFlight() {
			return taskWaitingReceiptWithLeases(context, "shell_craft_receipt_pending", leases)
		}
		if b.crafter.AwaitingSnapshot() {
			return taskWaitingSnapshotWithLeases("shell_craft_inventory_snapshot_pending", context.Now,
				b.craftControllerRetainedLeases())
		}
		if context.State.PendingOperation != "" && b.mover != nil && b.mover.Busy() {
			return taskMovementPollingWithLeases(context, "craft_shell_movement_pending",
				b.craftControllerLeases())
		}
		if _, _, pending := b.craftStationWait(context.Now); pending {
			return b.craftStationWaitEvaluation(context, "craft_shell")
		}
		return taskReadyWithLeases("shell_craft_controller_step_due", b.craftControllerLeases())
	}
	if context.State.Status == TaskStatusDoneForPeriod &&
		context.State.PeriodKey == snapshot.Resources.PeriodKey {
		return taskDone(context.State.PeriodKey, "shell_craft_attempt_completed")
	}
	if enhancementWorkflowHasPriority(snapshot) {
		return taskParked("equipment_enhancement_has_priority")
	}
	if snapshot.Inventory.UnboundSoulStones == 0 {
		return taskNotApplicable("no_unbound_soul_stones")
	}
	if len(snapshot.Crafting.CurrentLevelMissingSlots) != 0 {
		return taskNotApplicable("current_level_equipment_has_priority")
	}
	recipe, ok := selectedShellRecipe(snapshot)
	if !ok {
		return taskParked("shell_recipe_data_missing")
	}
	dailyBonus := taskDailyResourceProjection(snapshot)
	readiness := b.crafter.shellReadinessWithDaily(recipe.ID, dailyBonus)
	if !readiness.ready && !readiness.needsDaily {
		return taskNotApplicable(readiness.reason)
	}
	if snapshot.Crafting.RemainingGatherPoint >= readiness.recipe.GatherCost &&
		snapshot.Crafting.RemainingMakePoint >= readiness.recipe.MakeCost {
		return taskReady("surplus_shell_craft_plan")
	}
	projectedGather := projectedSurplusLifePoint(snapshot.Resources.GatherPoint, dailyBonus,
		snapshot.Crafting.ReservedGatherPoint)
	projectedMake := projectedSurplusLifePoint(snapshot.Resources.MakePoint, dailyBonus,
		snapshot.Crafting.ReservedMakePoint)
	if projectedGather >= uint64(readiness.recipe.GatherCost) &&
		projectedMake >= uint64(readiness.recipe.MakeCost) {
		return taskParked("daily_resource_dependency")
	}
	if snapshot.Crafting.ReservedGatherPoint > 0 || snapshot.Crafting.ReservedMakePoint > 0 {
		return taskNotApplicable("life_points_reserved_for_current_equipment")
	}
	return taskNotApplicable("life_points_insufficient")
}

func selectedShellRecipe(snapshot ServerSnapshot) (CraftRecipe, bool) {
	if snapshot.Crafting.SelectedShellRecipe == nil {
		return CraftRecipe{}, false
	}
	return *snapshot.Crafting.SelectedShellRecipe, true
}

func taskDailyResourceProjection(snapshot ServerSnapshot) uint32 {
	if snapshot.Resources.DailyGrantDone || !snapshot.Resources.DailyGrantCanReceive {
		return 0
	}
	return dailyResourceProjection
}

func projectedLifePointsAvailable(resources ResourcesSnapshot, recipe CraftRecipe, bonus uint32) bool {
	if !resources.GatherPointKnown || !resources.MakePointKnown {
		return false
	}
	return uint64(resources.GatherPoint)+uint64(bonus) >= uint64(recipe.GatherCost) &&
		uint64(resources.MakePoint)+uint64(bonus) >= uint64(recipe.MakeCost)
}

func projectedSurplusLifePoint(current, bonus, reserved uint32) uint64 {
	projected := uint64(current) + uint64(bonus)
	if projected <= uint64(reserved) {
		return 0
	}
	return projected - uint64(reserved)
}

func (b *Bot) tickCraftController(now time.Time) error {
	if b.mover.Busy() && b.crafter.waiting == craftWaitNone {
		b.mover.Tick(now)
	} else {
		b.crafter.Tick(now)
	}
	return b.mover.TakeSendError()
}

func (b *Bot) ensureCraftMaterialStation(now time.Time) (bool, error) {
	if b == nil || b.crafter == nil || b.crafter.shopTrigger == nil {
		return false, fmt.Errorf("craft material station is unavailable")
	}
	_, ready, err := b.crafter.ensureCraftStation(now)
	return ready, err
}

func craftMaterialStationWaitStep(now time.Time) TaskStepResult {
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "craft_material_station_pending", BlockReason: "movement_in_progress",
		NextEligibleAt: now.Add(taskPollInterval), PendingOperation: craftMaterialStationOperation,
		RetainLeases: []LeaseKind{LeaseMovement}}
}

func (b *Bot) ensureForgeStation(id TaskID, now time.Time) (TaskStepResult, bool) {
	if b.currentEquipmentCraftOwnsWorkflow() && (b.forge == nil || !b.forge.Active()) {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "current_equipment_craft_has_priority",
			BlockReason:   "current_equipment_craft_owns_item_workflow"}, true
	}
	if b.forge.stationProbeRequest != "" && b.forge.stationProbeOwner != "" &&
		b.forge.stationProbeOwner != id {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "forge_station_probe_owned",
			BlockReason:   "forge_station_probe_owned_by:" + string(b.forge.stationProbeOwner)}, true
	}
	ready, err := b.forge.EnsureStation(now)
	if b.forge.stationProbeRequest != "" && b.forge.stationProbeOwner == "" {
		b.forge.stationProbeOwner = id
	}
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "forge_station_unavailable", BlockReason: err.Error(),
			NextEligibleAt: now.Add(forgeStationBackoffCap)}, true
	}
	if ready {
		return TaskStepResult{}, false
	}
	if b.forge.stationProbeRetryAt.After(now) {
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "forge_station_server_backoff",
			BlockReason:    "server_proximity_rejected",
			NextEligibleAt: b.forge.stationProbeRetryAt}, true
	}
	reason := "forge_station_pending"
	pendingOperation := "forge_station"
	blockReason := "station_resolution_pending"
	if b.forge.stationProbeRequest != "" {
		reason = "forge_station_probe_pending"
		pendingOperation = b.forge.stationProbeRequest
		blockReason = "server_proximity_receipt_pending"
	}
	if b.mover.Busy() {
		reason = "forge_station_movement_pending"
	}
	next := b.forge.StationWaitEligibleAt(now)
	if b.mover.Busy() {
		next = now.Add(taskPollInterval)
	}
	retained := forgeStationWaitLeases(b, now)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: reason,
		BlockReason: blockReason, NextEligibleAt: next,
		PendingOperation: pendingOperation, RetainLeases: retained}, true
}

// forgeStationWaitLeases quyết định giữ những làn nào trong lúc chờ quầy Dã
// Luyện.
//
// Giữ cả khi chân đã dừng. Xem ForgeController.StandingAtStation: khe không giữ
// lease của bản cũ chính là chỗ FOLLOW_LEADER và chuỗi chế đồ chen vào kéo nhân
// vật ra khỏi quầy giữa lúc đang chờ biên nhận.
//
// Chuyến đi tới quầy giữ CẢ LÀN VẬT PHẨM, không chỉ làn di chuyển. Đây là chỗ
// bản trước còn hở, và nó vô hiệu hoá đúng cái luật mà vòng trước dựng ra:
// TaskScheduler.canPreempt chỉ từ chối giật làn chân khi tác vụ đang giữ ĐỒNG
// THỜI cả LeaseItem lẫn LeaseMovement. Trả về một mình LeaseMovement nghĩa là
// điều kiện đó không bao giờ đúng, nên nhánh WAITING_RECEIPT ngay dưới nó
// (`ItemLease.Owner != holder` -> cho giật) mở cửa lại từ đầu.
//
// Đo trên log 26/08/2026: 244 trong 283 dòng MOVE_LEASE_PREEMPTED mang đúng một
// cặp — holder=TRANSFER_ENHANCEMENT holder_status=WAITING_RECEIPT
// holder_pending_operation=forge_station candidate=CRAFT_CURRENT_LEVEL_EQUIPMENT
// — và TẤT CẢ 260 dòng của TRANSFER_ENHANCEMENT đều có item_owner= rỗng. Nghĩa
// là chuyến đi tới Dã Luyện Đại Sư bị cắt ngang bởi chuyến đi tới Tạp Hoá, lặp
// lại hàng trăm lần. Đó chính là "DươngQuá chạy đi chạy lại từ Dã Luyện Đại Sư
// về Tạp Hoá Vân Trung Trấn, chả làm được gì ngoài chuyển cường hoá" ở mục 1:
// nhân vật này chỉ đập được 5 món trong 24 phút trong khi gửi 126 lệnh chế đồ.
//
// Chỉ đòi làn vật phẩm khi CHUYẾN ĐI thật sự đang chạy — có đặt chỗ trên đúng
// map và còn việc ở quầy. Mover bận vì lý do khác thì vẫn chỉ giữ làn chân như
// cũ, nên chốt này không chiếm làn vật phẩm của ai một cách vô cớ. Đáy chống
// ghim không đổi: watchdog làn vật phẩm vẫn gọi ForgeController.AbandonOverdue.
func forgeStationWaitLeases(b *Bot, now time.Time) []LeaseKind {
	if b == nil {
		return []LeaseKind{}
	}
	// StationErrandActive chứ không phải StandingAtStation: xem ghi chú ở
	// ForgeController.StationErrandActive. Cái khe giữa hai chặng đường — Mover
	// đã idle mà chân chưa tới quầy — là chỗ FOLLOW_LEADER cướp làn và kéo nhân
	// vật đi, rồi nhịp sau tác vụ này lại phải đi lại từ đầu.
	if b.forge != nil && b.forge.StationErrandActive(now) {
		return []LeaseKind{LeaseMovement, LeaseItem}
	}
	if b.mover != nil && b.mover.Busy() {
		return []LeaseKind{LeaseMovement}
	}
	return []LeaseKind{}
}

func (b *Bot) currentEquipmentCraftOwnsWorkflow() bool {
	return b != nil && b.crafter != nil && b.crafter.HasGoal(craftGoalEquipment) &&
		(b.crafter.Active() || b.crafter.InFlight() || b.crafter.AwaitingSnapshot())
}

func (b *Bot) craftControllerLeases() []LeaseKind {
	leases := []LeaseKind{LeaseItem}
	if b.crafter.waiting == craftWaitRecycleStation {
		return append(leases, LeaseMovement)
	}
	if b.crafter.waiting == craftWaitNone {
		leases = append(leases, LeaseAction, LeaseMovement)
	}
	return leases
}

func (b *Bot) craftControllerRetainedLeases() []LeaseKind {
	leases := []LeaseKind{LeaseItem}
	if b.mover.Busy() || b.craftStationErrandActive() {
		leases = append(leases, LeaseMovement)
	}
	return leases
}

// craftStationErrandActive cho biết chuyến đi tới quầy chế đồ còn dở dang.
//
// Cùng một luật với ForgeController.StationErrandActive, và cùng một lý do:
// giữ làn theo CHUYẾN ĐI chứ không theo chặng đang chạy. Đo trên log
// 26/08/2026, CRAFT_CURRENT_LEVEL_EQUIPMENT là tác vụ bị cắt ngang nhiều nhất
// (378/671 dòng MOVE_STOP reason=movement_lease_preempted) và cũng là tác vụ
// giành lại làn nhiều thứ hai (8.409 lần) — đúng vòng "đi rồi bị kéo về rồi đi
// lại" mà người vận hành thấy là HoắcĐô chạy vòng quanh Tạp Hoá Long Môn Trấn.
func (b *Bot) craftStationErrandActive() bool {
	return b != nil && b.crafter != nil && b.crafter.Busy() &&
		b.crafter.waiting == craftWaitNone && b.crafter.hasSelected && !b.crafter.stationReady
}

func (b *Bot) craftStationWait(now time.Time) (string, time.Time, bool) {
	if b == nil || b.crafter == nil || !b.crafter.Busy() ||
		b.crafter.waiting != craftWaitNone || !b.crafter.hasSelected || b.crafter.stationReady {
		return "", time.Time{}, false
	}
	reason := "craft_station_discovery"
	next := now.Add(craftStationDiscoveryPoll)
	if b.mover != nil && b.mover.Busy() {
		return "craft_station_movement", now.Add(taskPollInterval), true
	}
	if trigger, ok := b.crafter.shopTrigger.(*NPCShopTrigger); ok {
		switch {
		case trigger.capacityWait:
			reason = "craft_station_capacity_wait"
		case trigger.identityAttempts > 0:
			reason = "craft_station_identity_wait"
		case trigger.station.valid():
			reason = "craft_station_position_wait"
		}
		for _, candidate := range []time.Time{trigger.nextMovementAt, trigger.identityNextAt} {
			if candidate.After(now) && candidate.Before(next) {
				next = candidate
			}
		}
	}
	return reason, next, true
}

func (b *Bot) craftStationWaitEvaluation(context TaskContext, operation string) TaskEvaluation {
	reason, next, _ := b.craftStationWait(context.Now)
	pendingOperation := context.State.PendingOperation
	if pendingOperation == "" {
		pendingOperation = operation + ":station"
	}
	if context.State.Status == TaskStatusWaitingReceipt &&
		!context.State.NextEligibleAt.IsZero() && !context.Now.Before(context.State.NextEligibleAt) {
		return TaskEvaluation{Status: TaskStatusReady,
			TriggerReason: operation + "_station_poll_due", PendingOperation: pendingOperation,
			RequiredLeases: b.craftControllerLeases()}
	}
	return TaskEvaluation{
		Status: TaskStatusWaitingReceipt, TriggerReason: operation + "_station_pending",
		BlockReason: reason, NextEligibleAt: next, PendingOperation: pendingOperation,
		RequiredLeases: b.craftControllerLeases(),
	}
}

func (b *Bot) craftControllerStepResult(id TaskID, operation string, now time.Time) TaskStepResult {
	progress := b.taskWatchdogProgress(id)
	if reason, next, pending := b.craftStationWait(now); pending {
		return TaskStepResult{
			Status: TaskStatusWaitingReceipt, TriggerReason: operation + "_station_pending",
			BlockReason: reason, NextEligibleAt: next, PendingOperation: operation + ":station",
			RetainLeases: []LeaseKind{LeaseMovement, LeaseItem, LeaseDialog}, Result: progress,
		}
	}
	return b.controllerStepResult(b.crafter.Active(), b.crafter.InFlight(), b.crafter.AwaitingSnapshot(),
		operation, now, b.craftControllerRetainedLeases(), progress)
}

func (b *Bot) taskWatchdogProgress(id TaskID) string {
	switch id {
	case TaskIDOnboardGrantItems, TaskIDOnboardInitializeCharacter, TaskIDOnboardHorse,
		TaskIDAutoEquip:
		if b.onboarder != nil {
			return fmt.Sprintf("phase=%s equip=%d/%d ok=%d failed=%d extbags=%d route_try=%d",
				b.onboarder.Phase(), b.onboarder.equipIndex, len(b.onboarder.equipQueue),
				b.onboarder.equipOK, b.onboarder.equipFailed,
				b.onboarder.extBagsOn, b.onboarder.routeTries)
		}
	case TaskIDRepairEquipment:
		if b.repairer != nil {
			return fmt.Sprintf("wait=%d target=%d equipment=%d request=%s",
				b.repairer.waiting, b.repairer.target, b.repairer.equipmentID, b.repairer.pendingID)
		}
	case TaskIDClaimDailyEnergy:
		if b.daily != nil {
			return fmt.Sprintf("request=%s receipt_ok=%t confirmed=%t",
				b.daily.pendingID, b.daily.receiptOK, b.daily.confirmed)
		}
	case TaskIDEquipNewEquipment:
		if b.equipper != nil {
			return fmt.Sprintf("waiting=%t item=%d slot=%d",
				b.equipper.waiting, b.equipper.waitingID, b.equipper.waitingSlot)
		}
	case TaskIDCraftCurrentEquipment, TaskIDCraftFutureEquipment, TaskIDCraftShell:
		if b.crafter != nil {
			remaining := 0
			selectedRecipe := uint16(0)
			if b.crafter.goal != nil {
				remaining = b.crafter.goal.remaining
			}
			if b.crafter.hasSelected {
				selectedRecipe = b.crafter.selected.ID
			}
			return fmt.Sprintf("wait=%d remaining=%d recipe=%d request_recipe=%d request=%s recycle=%d",
				b.crafter.waiting, remaining, selectedRecipe, b.crafter.waitRecipeID,
				b.crafter.waitRequestID, b.crafter.recycleIndex)
		}
	case TaskIDTransferEnhancement, TaskIDEnhanceEquipment, TaskIDConvertCrystals:
		if b.forge != nil {
			exchangeRequest := ""
			if b.forge.exchangeFlight != nil {
				exchangeRequest = b.forge.exchangeFlight.requestID
			}
			return fmt.Sprintf("state=%d old=%d new=%d transfer=%s enhance=%s exchange=%s",
				b.forge.state, b.forge.oldID, b.forge.newID, b.forge.transferRequest,
				b.forge.enhanceRequest, exchangeRequest)
		}
	case TaskIDTradeShell:
		if b.trader != nil {
			return fmt.Sprintf("state=%d peer=%d requested=%t trading=%t confirm=%d",
				b.trader.state, b.trader.peerNPCID, b.trader.requestSent,
				b.trader.trading, b.trader.confirmCode)
		}
	}
	return ""
}

func (b *Bot) controllerStepResult(active, inFlight, awaitingSnapshot bool, operation string, now time.Time,
	retained []LeaseKind, progress ...string) TaskStepResult {
	result := ""
	if len(progress) != 0 {
		result = progress[0]
	}
	if inFlight {
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: operation + "_pending",
			NextEligibleAt: now.Add(taskPollInterval), PendingOperation: operation,
			RetainLeases: retained, Result: result}
	}
	if awaitingSnapshot {
		return TaskStepResult{Status: TaskStatusWaitingSnapshot,
			TriggerReason: operation + "_snapshot_pending", BlockReason: "authoritative_snapshot_pending",
			NextEligibleAt: now.Add(taskPollInterval), PendingOperation: operation,
			RetainLeases: retained, Result: result}
	}
	if active {
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: operation + "_step_pending",
			NextEligibleAt: now.Add(taskPollInterval), PendingOperation: operation,
			RetainLeases: retained, Result: result}
	}
	// READY mà không có mốc kế tiếp là một vòng quay nóng nếu bên đối chiếu vẫn
	// nói "làm được đi": task quay lại reconcile ngay trong nhịp sau, bước chạy
	// lại không làm gì được, và cứ thế. COOLDOWN một nhịp thăm dò vẫn cho FSM
	// tiến đúng như cũ — Tick của controller chạy ở MỖI bước — nhưng đặt trần
	// cho tần suất, đúng như movementStepResult vẫn làm.
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: operation + "_step_complete",
		NextEligibleAt: now.Add(taskPollInterval), Result: "reconcile_required"}
}

func (b *Bot) onboardingStepResult(id TaskID, now time.Time) TaskStepResult {
	if b == nil || b.onboarder == nil {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "onboarding_controller_unavailable"}
	}
	progress := b.taskWatchdogProgress(id)
	if b.onboarder.InFlight() {
		leases := []LeaseKind{LeaseAction, LeaseItem, LeaseDialog}
		if id == TaskIDAutoEquip || id == TaskIDEquipNewEquipment {
			leases = []LeaseKind{LeaseItem}
		}
		return b.controllerStepResult(true, true, false, "onboarding", now, leases, progress)
	}
	if b.onboarder.Active() {
		// Bước trước đã có xác nhận của server thì bước sau đi được ngay. Xem
		// Onboarder.NextStepAt: đây là 12 giây chờ suông trong 25 giây khởi tạo,
		// và bỏ nó KHÔNG thêm một gói nào.
		dueAt, due := b.onboarder.NextStepAt(now)
		if due {
			return TaskStepResult{Status: TaskStatusReady,
				TriggerReason: "onboarding_step_due", BlockReason: b.onboarder.Phase(),
				Result: progress}
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "onboarding_local_wait", BlockReason: b.onboarder.Phase(),
			NextEligibleAt: dueAt, Result: progress}
	}
	return TaskStepResult{Status: TaskStatusReady,
		TriggerReason: "onboarding_step_complete", Result: "reconcile_required"}
}

func (b *Bot) movementStepResult(operation string, now time.Time) TaskStepResult {
	if b.mover != nil {
		if err := b.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: operation + "_send_failed", BlockReason: err.Error()}
		}
	}
	if b.mover != nil && b.mover.Busy() {
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: operation + "_pending",
			NextEligibleAt: now.Add(taskPollInterval), PendingOperation: operation,
			RetainLeases: []LeaseKind{LeaseMovement}, Result: "movement_poll_required"}
	}
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: operation + "_step_complete",
		NextEligibleAt: now.Add(taskPollInterval), Result: "reconcile_required"}
}

// movementLeaseStallAfter là mốc kết luận "chân đang bị ghim".
//
// Một chặng bình thường dài vài giây; LegTimeout của Mover là 25 giây và nó chỉ
// chạy được khi Tick được gọi. 30 giây im lặng trong lúc VẪN giữ lease nghĩa là
// bước chạy của chủ lease không còn được gọi nữa — đúng lỗi đã ghim đội trưởng
// ShaoKahn 240 giây ở mục 3.
const movementLeaseStallAfter = 30 * time.Second

// movementLeaseStallLogInterval giữ nhịp một dòng mỗi 30 giây cho mỗi nhân vật.
const movementLeaseStallLogInterval = 30 * time.Second

// logMovementLeaseStall ghi lại đúng một câu hỏi: AI đang giữ làn di chuyển
// trong khi chân không nhúc nhích.
//
// Vì sao phải có: hiện tượng nhìn thấy được là "đứng im giữa bãi và không đánh",
// còn nguyên nhân nằm ở một tác vụ hoàn toàn khác đang ôm lease. Hai thứ đó chỉ
// nối được với nhau bằng cách đối chiếu tay TASK_SCHEDULER_LEASE_CHANGE với
// MOVE_LEG_ACK — mất cả một phiên làm việc. Dòng này nói thẳng.
func (b *Bot) logMovementLeaseStall(now time.Time) {
	if b == nil || b.log == nil || b.mover == nil || b.scheduler == nil {
		return
	}
	age, busy := b.mover.StallAge(now)
	if !busy || age < movementLeaseStallAfter {
		b.movementStallLoggedAt = time.Time{}
		return
	}
	if !b.movementStallLoggedAt.IsZero() &&
		now.Sub(b.movementStallLoggedAt) < movementLeaseStallLogInterval {
		return
	}
	b.movementStallLoggedAt = now
	lease := b.scheduler.Leases().MovementLease
	goal, hasGoal := b.mover.Goal()
	b.log.Error("MOVE_LEASE_STALLED",
		"lease_owner", string(lease.Owner),
		"lease_held", lease.Held(),
		"stall_ms", age.Milliseconds(),
		"mover_state", b.mover.state.name(),
		"leg_index", b.mover.legIndex,
		"leg_total", len(b.mover.path),
		"leg_acked", b.mover.legAcked,
		"goal_known", hasGoal,
		"goal_x", goal.X, "goal_y", goal.Y,
		"outbound", false)
}

func (b *Bot) shouldFollowLeader() bool {
	if b == nil || b.team == nil || b.world == nil || !b.team.InTeam() {
		return false
	}
	self, known := b.world.Self()
	return !known || self.PlayerID == 0 || b.team.LeaderID() != self.PlayerID
}

// followLeaderOutranksTrainingRoute cho biết TUYẾN LUYỆN CẤP phải nhường làn di
// chuyển cho việc bám đội trưởng.
//
// Luật vận hành là cả PT đi CÙNG NHAU sau lưng đội trưởng. Tuyến luyện cấp lại
// tự lái từng nhân vật tới bãi của nó: TrainingController.RouteOwnsMovement()
// trả true suốt pha "traveling", và FOLLOW_LEADER lẫn USE_QIANKUN_TALISMAN bị
// gạt sang NOT_APPLICABLE trong cả quãng đó. Đo trên log 26/08/2026, PT của
// ShaoKahn: năm thành viên tự dùng Càn Khôn Phù sang map 108 lúc 01:14:44–01:15:01
// còn đội trưởng mãi 01:17:20 mới sang, và suốt hơn hai phút đó không thành viên
// nào chạy sự kiện bám theo — đúng báo cáo ở mục 3.
//
// Chỉ nhường khi đội trưởng Ở MAP KHÁC hoặc một cú dịch chuyển đang dở. Cùng
// map thì tuyến luyện cấp giữ nguyên quyền: lúc đó cả đội đang đi tới cùng một
// bãi và bám theo chỉ làm cả PT dồn cục sau lưng đội trưởng.
func (b *Bot) followLeaderOutranksTrainingRoute(now time.Time) bool {
	if b == nil || b.rallyOwnsMovement() || !b.shouldFollowLeader() {
		return false
	}
	if b.training != nil && b.training.LeadsRoute() {
		return false
	}
	// [FLOW_ALL_MEMBERS_FOLLOW 2026-09-09] Cùng map cũng bám leader;
	// không giao lại cho tuyến train tự lái từng member.
	if b.training != nil && b.training.HasTrainingAssignment() {
		return true
	}
	if b.follower != nil && b.follower.phase != phaseIdle {
		return true
	}
	return b.shouldTeleportToLeader(now)
}

func (b *Bot) shouldTeleportToLeader(now time.Time) bool {
	if b == nil || b.pkTransportRestricted(now) || !b.shouldFollowLeader() {
		return false
	}
	// [FLOW_POLICY 2026-09-05] Luật di chuyển của hoạt động đang chạy (bảng
	// activity_schedule trong DB + party_session.go) chặn phù khi hoạt động
	// cấm: Tống Kim thuần chạy bộ/ngựa, Bạch Hổ Đường cấm cả truyền tống lẫn
	// càn khôn. Ngoài sự kiện policy thoáng nên hành vi giữ nguyên.
	if !b.flowQiankunAllowed() {
		return false
	}
	// [FIX_TELEPORT_CLIENT_STATE 2026-09-09] Chỉ quyết định có cần phù;
	// client ApplyUseItem không tự hạ FightState khi hỏi vị trí đội trưởng.
	if b.baiHuTang != nil && b.baiHuTang.TransportRestricted() {
		return false
	}
	leaderMapID, leaderName, known := b.team.LeaderMapID()
	if _, visible := b.visibleTeamLeader(now); visible {
		return false
	}
	selfMapID := uint32(b.world.MapIndex())
	return known && leaderName != "" && leaderMapID != 0 && selfMapID != 0 &&
		(leaderMapID != selfMapID || b.follower != nil && b.follower.sameMapRecallDue(now))
}

func (b *Bot) shouldPrefetchTalisman(now time.Time) bool {
	if b == nil || b.pkTransportRestricted(now) || b.follower == nil || !b.shouldFollowLeader() ||
		!b.follower.canPrefetchTeleportItem(now) {
		return false
	}
	// [FLOW_POLICY 2026-09-05] Không xin/prefetch Càn Khôn Phù khi hoạt động
	// đang cấm (Tống Kim, Bạch Hổ Đường).
	if !b.flowQiankunAllowed() {
		return false
	}
	if b.baiHuTang != nil && b.baiHuTang.TransportRestricted() {
		return false
	}
	if _, visible := b.visibleTeamLeader(now); visible {
		return true
	}
	leaderMapID, _, known := b.team.LeaderMapID()
	selfMapID := uint32(b.world.MapIndex())
	return known && leaderMapID != 0 && selfMapID != 0 && leaderMapID == selfMapID
}

func (b *Bot) claimMovementLease(id TaskID, context TaskStepContext) {
	if b == nil || b.mover == nil {
		return
	}
	lease := context.Leases.MovementLease
	if lease.Owner != id {
		return
	}
	if movementLeaseChanged(b.movementLease, lease) && b.mover.Busy() {
		b.mover.Stop(context.Now, "movement_lease_preempted")
	}
	b.movementLease = lease
}

func (b *Bot) syncMovementLease(now time.Time) {
	if b == nil || b.mover == nil || b.scheduler == nil {
		return
	}
	lease := b.scheduler.Leases().MovementLease
	if !lease.Held() {
		if b.movementLease.Held() && b.mover.Busy() {
			b.mover.Stop(now, "movement_lease_released")
		}
		b.movementLease = TaskLease{}
		return
	}
	if movementLeaseChanged(b.movementLease, lease) && b.mover.Busy() {
		b.mover.Stop(now, "movement_lease_changed")
	}
	b.movementLease = lease
}

// movementLeaseChanged cho biết LÀN DI CHUYỂN đã đổi chủ thật hay chưa.
//
// KHÔNG so Epoch khi chủ và generation không đổi. Epoch là bộ đếm toàn cục của
// scheduler, tăng mỗi lần MỘT suất được cấp lại — kể cả khi cấp lại cho đúng
// người vừa trả. Mà đó là chuyện xảy ra sau gần như mọi bước: releaseExcept()
// thu hồi mọi suất không nằm trong RetainLeases, rồi vòng sau chính task đó xin
// lại và nhận một epoch mới.
//
// Với vế `previous.Epoch != current.Epoch`, mỗi lần xin lại như vậy bị đọc
// thành "có kẻ cướp làn" và claimMovementLease gọi Mover.Stop, xoá sạch đường
// đi đang chạy dở. Đo trên log 25/08/2026, chỉ trong 97 giây cuối: 885 lượt
// MOVE_STOP reason=movement_lease_preempted trên 56 nhân vật, 95% thuộc dây
// chuyền chế đồ / cường hoá, và trong đó cùng một chủ (old_owner ==
// new_owner), cùng generation, chỉ epoch nhảy 1363→1366→1369→1372. Không ai
// cướp cả — task tự cắt chân mình mỗi 0,2–0,7 giây, nên `leg_index` không bao
// giờ rời khỏi 0 và nhân vật không bao giờ tới được quầy Dã Luyện. Đó là gốc
// của "huyền tinh còn rất nhiều mà không cường hoá".
//
// Generation vẫn phải so: nó đổi theo lượt vào game, và một đường đi thuộc
// phiên cũ thì phải bỏ.
func movementLeaseChanged(previous, current TaskLease) bool {
	return !previous.Held() || previous.Owner != current.Owner ||
		previous.Generation != current.Generation
}

func (b *Bot) organizationTravelWaitLeases(id TaskID) ([]LeaseKind, bool) {
	if b == nil || b.traveler == nil {
		return nil, false
	}
	phase := b.traveler.Phase()
	waiting := phase != "idle" && phase != "arrived"
	movementOwned := b.scheduler != nil && b.scheduler.Leases().MovementLease.Owner == id
	if b.mover != nil && b.mover.Busy() && movementOwned {
		waiting = true
	}
	if !waiting {
		return nil, false
	}
	retained := make([]LeaseKind, 0, 3)
	switch phase {
	case "to_driver":
		if b.mover != nil && b.mover.Busy() && movementOwned {
			retained = append(retained, LeaseMovement)
		} else {
			retained = append(retained, LeaseAction, LeaseMovement, LeaseDialog)
		}
	case "open_driver":
		retained = append(retained, LeaseAction, LeaseDialog)
	case "wait_map":
		retained = append(retained, LeaseAction, LeaseMovement, LeaseItem)
	case "to_envoy":
		retained = append(retained, LeaseMovement)
	default:
		if b.mover != nil && b.mover.Busy() && movementOwned {
			retained = append(retained, LeaseMovement)
		}
	}
	return retained, true
}

func (c *CraftController) taskOwner() TaskID {
	if c == nil {
		return ""
	}
	if c.goal != nil {
		switch c.goal.kind {
		case craftGoalEquipment:
			return TaskIDCraftCurrentEquipment
		case craftGoalFutureEquipment:
			return TaskIDCraftFutureEquipment
		case craftGoalShell:
			return TaskIDCraftShell
		}
	}
	if c.autoEquipmentCount > 0 {
		return TaskIDCraftCurrentEquipment
	}
	if c.autoShellCount > 0 {
		return TaskIDCraftShell
	}
	return ""
}

func (c *ForgeController) taskOwner() TaskID {
	if c == nil {
		return ""
	}
	switch {
	case c.isTransferActive():
		return TaskIDTransferEnhancement
	case c.isEnhanceActive():
		return TaskIDEnhanceEquipment
	case c.isExchangeActive():
		return TaskIDConvertCrystals
	default:
		return ""
	}
}

func (c *ForgeController) isTransferActive() bool {
	return c != nil && c.state >= forgeSwitchNew && c.state <= forgeWaitRollback
}

func (c *ForgeController) isEnhanceActive() bool {
	return c != nil && c.state >= forgeSubmitEnhance && c.state <= forgeWaitEnhanceSync
}

func (c *ForgeController) isExchangeActive() bool {
	return c != nil && (c.pendingExchange != nil || c.exchangeFlight != nil)
}

func snapshotNeedsEnhancementTransfer(snapshot ServerSnapshot) bool {
	for _, upgrade := range snapshot.Equipment.Upgrades {
		if upgrade.TransferRequired && upgrade.TransferAvailable {
			return true
		}
	}
	return false
}

func snapshotHasDirectEquipmentUpgrade(snapshot ServerSnapshot) bool {
	return len(snapshotDirectEquipmentUpgradeSlots(snapshot, nil)) != 0
}

func snapshotHasDirectEquipmentUpgradeForSlots(snapshot ServerSnapshot, slots []uint8) bool {
	return len(snapshotDirectEquipmentUpgradeSlots(snapshot, slots)) != 0
}

func (b *Bot) reconcileMinimumCombatProfileEquip(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if b.equipper == nil {
		return taskParked("equip_controller_unavailable")
	}
	if b.equipper.Active() {
		return taskWaitingReceiptWithLeases(context, "profile_repair_equipment_switch_pending",
			[]LeaseKind{LeaseAction, LeaseItem})
	}
	missing := mandatoryCombatEquipmentMissingSlots(snapshot)
	direct := snapshotDirectCombatProfileUpgradeSlots(snapshot, primaryEquipmentSlots)
	if len(direct) != 0 || b.equipper.Queued() {
		// Cùng một cái bẫy hai-thước-đo như nhánh EQUIP_NEW_EQUIPMENT thường, và
		// nhánh này trước đó KHÔNG có van thoát nào.
		//
		// snapshotDirectCombatProfileUpgradeSlots đọc thẳng
		// snapshot.Equipment.Upgrades; vòng quét lại lọc thêm bằng ma trận cường
		// hoá +8 và chất lượng F8 cam 4%. Hai bên bất đồng thì task lặp READY ->
		// COOLDOWN 60 giây vĩnh viễn, onboard_phase đứng mãi ở
		// profile_repair_pending, và nhân vật không bao giờ mặc được gì.
		if b.equipper.IdleForMinimumCombatProfile() && !b.equipper.Queued() {
			if len(missing) != 0 {
				return taskParked("minimum_combat_equipment_pending:no_usable_bag_candidate:" +
					equipmentSlotNames(missing))
			}
			return taskNotApplicable("no_actionable_minimum_combat_profile_upgrade")
		}
		if next, waiting := b.equipper.NextEligibleAt(context.Now); waiting {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "profile_repair_equipment_scan_cooldown", BlockReason: "next_eligible_at",
				NextEligibleAt: next}
		}
		return taskReady("profile_repair_equipment_pending")
	}
	if len(missing) != 0 {
		return taskParked("minimum_combat_equipment_pending:no_usable_bag_candidate:" +
			equipmentSlotNames(missing))
	}
	return taskNotApplicable("minimum_combat_profile_no_direct_upgrade")
}

func snapshotDirectEquipmentUpgradeSlots(snapshot ServerSnapshot, slots []uint8) []uint8 {
	var allowed map[uint8]struct{}
	if len(slots) != 0 {
		allowed = make(map[uint8]struct{}, len(slots))
		for _, slot := range slots {
			allowed[slot] = struct{}{}
		}
	}
	direct := make(map[uint8]struct{}, len(snapshot.Equipment.Upgrades))
	for _, upgrade := range snapshot.Equipment.Upgrades {
		if upgrade.TransferRequired {
			continue
		}
		if allowed != nil {
			if _, ok := allowed[upgrade.Slot]; !ok {
				continue
			}
		}
		direct[upgrade.Slot] = struct{}{}
	}
	order := slots
	if len(order) == 0 {
		order = slotOrder[:]
	}
	result := make([]uint8, 0, len(direct))
	for _, slot := range order {
		if _, ok := direct[slot]; ok {
			result = append(result, slot)
		}
	}
	return result
}

func snapshotDirectCombatProfileUpgradeSlots(snapshot ServerSnapshot, slots []uint8) []uint8 {
	allowed := make(map[uint8]struct{}, len(slots))
	for _, slot := range slots {
		allowed[slot] = struct{}{}
	}
	candidates := make(map[uint32]uint8)
	for _, upgrade := range snapshot.Equipment.Upgrades {
		if upgrade.TransferRequired {
			continue
		}
		if _, ok := allowed[upgrade.Slot]; !ok {
			continue
		}
		candidates[upgrade.CandidateItemID] = upgrade.Slot
	}
	qualified := make(map[uint8]struct{}, len(candidates))
	for _, item := range snapshot.Inventory.Items {
		slot, ok := candidates[item.ID]
		if ok && (item.Enhance >= minimumCombatEnhanceTarget ||
			matrixEnhanceLimit(item) >= minimumCombatEnhanceTarget) {
			qualified[slot] = struct{}{}
		}
	}
	result := make([]uint8, 0, len(qualified))
	for _, slot := range slots {
		if _, ok := qualified[slot]; ok {
			result = append(result, slot)
		}
	}
	return result
}

func taskServerSnapshot(view TaskSnapshotView) (ServerSnapshot, bool) {
	switch snapshot := view.(type) {
	case ServerSnapshot:
		return snapshot, true
	case *ServerSnapshot:
		if snapshot != nil {
			return *snapshot, true
		}
	}
	return ServerSnapshot{}, false
}

func firstHeldTaskOwner(leases ...TaskLease) TaskID {
	for _, lease := range leases {
		if lease.Held() {
			return lease.Owner
		}
	}
	return ""
}

func currentTaskDefinition(id TaskID) (TaskDefinition, bool) {
	for _, definition := range CurrentTaskDefinitions {
		if definition.TaskID == id {
			return definition, true
		}
	}
	return TaskDefinition{}, false
}

func taskReady(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason}
}

func taskWaitingData(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending", BlockReason: reason}
}

func taskReadyWithLeases(reason string, leases []LeaseKind) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason, RequiredLeases: leases}
}

func taskWaitingSnapshot(reason string, now time.Time) TaskEvaluation {
	return taskWaitingSnapshotWithLeases(reason, now, []LeaseKind{})
}

func taskWaitingSnapshotWithLeases(reason string, now time.Time, leases []LeaseKind) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusWaitingSnapshot, TriggerReason: "snapshot_pending",
		BlockReason: reason, NextEligibleAt: now.Add(taskPollInterval), RequiredLeases: cloneLeaseKinds(leases)}
}

func taskMovementPolling(context TaskContext, reason string) TaskEvaluation {
	return taskMovementPollingWithLeases(context, reason, []LeaseKind{LeaseMovement})
}

func taskMovementPollingWithLeases(context TaskContext, reason string, leases []LeaseKind) TaskEvaluation {
	operation := context.State.PendingOperation
	if operation == "" {
		operation = reason
	}
	if context.State.Status == TaskStatusWaitingReceipt &&
		!context.State.NextEligibleAt.IsZero() && !context.Now.Before(context.State.NextEligibleAt) {
		return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason + "_poll_due",
			PendingOperation: operation, RequiredLeases: cloneLeaseKinds(leases)}
	}
	return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: reason,
		BlockReason: "movement_in_progress", NextEligibleAt: context.Now.Add(taskPollInterval),
		PendingOperation: operation, RequiredLeases: cloneLeaseKinds(leases)}
}

func reconcileForgeStationWait(b *Bot, id TaskID, context TaskContext) (TaskEvaluation, bool) {
	probeRequest := ""
	probeOwner := TaskID("")
	if b != nil && b.forge != nil {
		probeRequest = b.forge.stationProbeRequest
		probeOwner = b.forge.stationProbeOwner
	}
	if probeRequest != "" && probeOwner != "" && probeOwner != id {
		return TaskEvaluation{Status: TaskStatusParked,
			TriggerReason: "forge_station_probe_owned",
			BlockReason:   "forge_station_probe_owned_by:" + string(probeOwner)}, true
	}
	ownsProbe := probeRequest != "" && (probeOwner == id ||
		probeOwner == "" && context.State.PendingOperation == probeRequest)
	if context.State.PendingOperation == "forge_station" || ownsProbe {
		next := context.State.NextEligibleAt
		if next.IsZero() {
			next = context.Now.Add(taskPollInterval)
		}
		pendingOperation := context.State.PendingOperation
		if pendingOperation == "" {
			pendingOperation = "forge_station"
			if ownsProbe {
				pendingOperation = probeRequest
			}
		}
		// LÝ DO ĐÁNH THỨC PHẢI LẤY TỪ NGỮ CẢNH, KHÔNG LẤY LẠI TỪ CHÍNH NÓ.
		//
		// Bản cũ đọc context.State.TriggerReason — tức lý do mà chính hàm này
		// vừa ghi ở vòng trước — rồi nối thêm "_poll_due". Nhịp sau đọc lại
		// chuỗi đã nối và nối tiếp, nên lý do dài thêm 9 ký tự mỗi lần thăm dò
		// và không có gì cắt nó. Đo trên log 01/09/2026:
		//   task_wake_reason=forge_station_probe_pending_poll_due_poll_due_
		//   poll_due... lặp hơn 50 lần trong MỘT trường
		// Mỗi dòng log của tác vụ đó mang theo cả chuỗi ấy, và nó cũng đi vào
		// so sánh semanticProgress của bộ lập lịch — hai vòng liên tiếp không
		// bao giờ còn "giống nhau", nên mọi cơ chế gộp nhịp thăm dò đều thủng.
		//
		// Hai giá trị dưới đây là toàn bộ ngữ nghĩa thật của nhánh này, và
		// chúng ổn định qua mọi vòng.
		reason := "forge_station_pending"
		if ownsProbe {
			reason = "forge_station_probe_pending"
		}
		if context.State.Status == TaskStatusWaitingReceipt &&
			!context.State.NextEligibleAt.IsZero() && !context.Now.Before(context.State.NextEligibleAt) {
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason: reason + "_poll_due", PendingOperation: pendingOperation,
				RequiredLeases: forgeStationWaitLeases(b, context.Now)}, true
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: reason, BlockReason: context.State.BlockReason,
			NextEligibleAt: next, PendingOperation: pendingOperation,
			RequiredLeases: forgeStationWaitLeases(b, context.Now)}, true
	}
	if context.State.Status == TaskStatusCooldown &&
		context.State.TriggerReason == "forge_station_step_complete" &&
		context.State.NextEligibleAt.After(context.Now) {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "forge_station_step_complete", BlockReason: "next_eligible_at",
			NextEligibleAt: context.State.NextEligibleAt}, true
	}
	return TaskEvaluation{}, false
}

func taskWaitingReceipt(context TaskContext, operation string) TaskEvaluation {
	return taskWaitingReceiptWithLeases(context, operation, context.State.RequiredLeases)
}

func taskWaitingReceiptWithLeases(context TaskContext, operation string, leases []LeaseKind) TaskEvaluation {
	next := context.State.NextEligibleAt
	if next.IsZero() {
		next = context.Now.Add(taskPollInterval)
	}
	pendingOperation := context.State.PendingOperation
	if pendingOperation == "" {
		return TaskEvaluation{Status: TaskStatusFailedSafe, TriggerReason: "scheduler_invariant",
			BlockReason: "receipt_wait_without_outbound:" + operation, Result: "failed_safe"}
	}
	return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: "receipt_pending",
		BlockReason: operation, NextEligibleAt: next, PeriodKey: context.State.PeriodKey,
		PendingOperation: pendingOperation, Receipt: context.State.Receipt, RequiredLeases: leases}
}

func (b *Bot) teamMemberMutationWaitEvaluation(now time.Time) TaskEvaluation {
	next := now.Add(taskPollInterval)
	if b != nil && b.team != nil {
		deadline := b.team.MemberMutationDeadline()
		if !deadline.IsZero() && now.Before(deadline) {
			next = deadline
		}
	}
	return TaskEvaluation{Status: TaskStatusWaitingReceipt,
		TriggerReason:  "team_member_mutation_pending",
		BlockReason:    "authoritative_team_receipt_pending",
		NextEligibleAt: next, PendingOperation: "team_add_member",
		RequiredLeases: []LeaseKind{}}
}

func (b *Bot) teamMemberMutationWaitStep(now time.Time) TaskStepResult {
	next := now.Add(taskPollInterval)
	if b != nil && b.team != nil {
		deadline := b.team.MemberMutationDeadline()
		if !deadline.IsZero() && now.Before(deadline) {
			next = deadline
		}
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason:  "team_member_mutation_pending",
		BlockReason:    "authoritative_team_receipt_pending",
		NextEligibleAt: next, PendingOperation: "team_add_member",
		RetainLeases: []LeaseKind{}}
}

func taskWaitingExternal(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "external_condition",
		BlockReason: reason}
}

func taskParked(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusParked, TriggerReason: "policy_or_dependency",
		BlockReason: reason}
}

func taskNotApplicable(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusNotApplicable, TriggerReason: "snapshot_not_applicable",
		BlockReason: reason}
}

func taskDone(period, reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusDoneForPeriod, TriggerReason: reason,
		PeriodKey: period, Result: "confirmed"}
}

// taskAdminReceiptExhausted cho biết một lần chờ biên nhận đã vượt trần tuyệt
// đối craftAdminReceiptGiveUp.
//
// Mốc bắt đầu là WaitingSince, và mốc đó neo theo PendingOperation: bộ lập lịch
// chỉ đặt lại nó khi request ĐỔI (updateTaskWaitingSince). Nhờ vậy đây là "đã
// chờ request NÀY bao lâu", không phải "đã chờ bao lâu từ lần thăm dò trước" —
// đúng thứ mà việc gia hạn hạn chót mỗi vòng đã làm hỏng.
func taskAdminReceiptExhausted(state TaskRuntimeState, now time.Time) bool {
	if state.WaitingSince.IsZero() {
		return false
	}
	return now.Sub(state.WaitingSince) >= craftAdminReceiptGiveUp
}

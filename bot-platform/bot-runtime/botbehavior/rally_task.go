package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Nhịp và hạn chờ của việc tập kết PK.
const (
	// rallyTeleportCooldown là khoảng chờ tối thiểu giữa hai lần xin dịch
	// chuyển cho CÙNG một nhân vật. Cầu bot_ops là bất đồng bộ: gói đi rồi
	// nhưng phải vài giây sau GameServer mới đổi map, và trong khoảng đó bot
	// vẫn thấy mình sai chỗ. Không có khoảng chờ thì nó xin lại mỗi nhịp.
	rallyTeleportCooldown = 12 * time.Second
	// rallyReviveSettle là thời gian chờ sau khi thấy đã hồi sinh, trước khi
	// xin dịch chuyển lại. Server còn gửi nốt vài gói đồng bộ sau hồi sinh.
	rallyReviveSettle = 2 * time.Second
	// rallyReviveRetry là khoảng chờ tối thiểu giữa hai lần xin hồi sinh TẠI CHỖ
	// cho cùng một nhân vật. Ngắn hơn rallyTeleportCooldown vì hồi sinh không đổi
	// bản đồ: server chỉ đặt lại HP và cờ sống, gói đồng bộ về trong một, hai
	// nhịp. Đủ dài để một cái chết không sinh ra hai lệnh trên cầu ops.
	rallyReviveRetry = 4 * time.Second
	// rallyArriveRadius là bán kính coi như đã đứng đúng chỗ tập kết. Rộng hơn
	// vòng rải của PT để bot không xin dịch chuyển lại chỉ vì lệch vài bước.
	rallyArriveRadius = 600.0
	// rallyRecheckInterval là nhịp kiểm tra lại khi mọi thứ đã đúng chỗ.
	rallyRecheckInterval = 5 * time.Second
	// rallyOrgNudgeInterval là nhịp thúc phần tổ chức khi bot còn thiếu PT/bang.
	rallyOrgNudgeInterval = 8 * time.Second
	// rallyAdmissionRetry là nhịp thử lại khi bị van rải nhịp từ chối. Ngắn hơn
	// hẳn rallyTeleportCooldown vì đây chỉ là xếp hàng nội bộ, không phải chờ
	// server; để dài thì 300 bot mất nhiều phút mới ra hết.
	rallyAdmissionRetry = 2 * time.Second
	// rallyTeleportMaxFails là số lần gửi lỗi liên tiếp trước khi bỏ cuộc, để
	// một yêu cầu bị từ chối vĩnh viễn không lặp tới hết phiên.
	rallyTeleportMaxFails = 5
	// rallyTeleportMaxAttempts là số lần xin dịch chuyển THÀNH CÔNG mà nhân vật
	// vẫn chưa đổi map. Sáu lần ~ 72 giây, quá thừa cho một cú NewWorld.
	rallyTeleportMaxAttempts = 6
	// rallyPKModeRetry là nhịp gửi lại lệnh đổi chế độ PK khi server chưa xác
	// nhận. Bản đồ có thể đang CẤM đổi (cuối tuần map tự ép chế độ bang), nên
	// gửi thưa để không nện vào một cánh cửa đã khoá.
	rallyPKModeRetry = 10 * time.Second
)

// rallyEvaluate quyết định task RALLY_BATTLEFIELD có được chạy nhịp này không.
func (b *Bot) rallyEvaluate(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	rally := ProcessRally()
	guild := b.rallyGuildName(snapshot)
	rallyState := rally.Snapshot(guild)
	if !b.config.CombatShadow || !b.config.CombatCast {
		if b.rallyOnBattlefield() {
			if b.operations == nil {
				return taskParked("admin_bridge_unavailable")
			}
			return taskReady("rally_profile_return_home")
		}
		return taskNotApplicable("rally_profile_disabled")
	}
	if rallyState.Active {
		if !rallyState.Deadline.IsZero() && !context.Now.Before(rallyState.Deadline) {
			if rally.Expire(rallyState.Generation, context.Now) {
				b.log.Event("RALLY_AUTO_STOP", "generation", rallyState.Generation,
					"reason", "combat_limit_30m", "outbound", false)
			}
			rallyState = rally.Snapshot(guild)
		}
	}
	if !rallyState.Active {
		// KẸT #6: tắt chế độ mà chỉ cho task biến mất thì bot NẰM LẠI map 88
		// vĩnh viễn. RETURN_HOME không cứu được: nó park ngay ở "team_active",
		// mà mọi bot tập kết đều đang ở trong PT — nên không con nào tự về.
		// Nút "Dừng PK - gọi Bot về thành" sẽ không đưa được ai về.
		//
		// Task này phải sống thêm đúng một việc: đưa bot rời chiến trường.
		if b.rallyOnBattlefield() {
			return taskReady("rally_return_home")
		}
		if b.rallyGeneration != 0 {
			b.rallyGeneration = 0
			b.rallyAcceptedGeneration = 0
			b.rallySkippedGeneration = 0
			b.log.Event("RALLY_DISENGAGED", "reason", "rally_stopped", "outbound", false)
		}
		return taskNotApplicable("rally_disabled")
	}
	if b.operations == nil {
		return taskParked("admin_bridge_unavailable")
	}
	if !snapshot.Character.IdentityKnown {
		return taskWaitingData("identity_unknown")
	}

	mapID := rallyState.MapID
	generation := rallyState.Generation
	if generation != b.rallyGeneration {
		b.rallyGeneration = generation
		b.rallyAcceptedGeneration = 0
		b.rallySkippedGeneration = 0
		b.rallyArrivedAt = time.Time{}
		b.rallyRecovering = false
		b.rallyRegrouped = false
		b.rallyRecoverySpot = mapdata.Point{}
		b.rallyRecoverySet = false
		b.rallyOrgWaitSince = time.Time{}
		b.rallyOrgTimedOut = false
		b.rallyReviveSentAt = time.Time{}
		b.log.Event("RALLY_ENGAGED", "map_id", mapID, "generation", generation, "outbound", false)
	}
	if decision, found := rally.Decision(b.role, generation); found {
		if decision.accepted {
			b.rallyAcceptedGeneration = generation
			b.rallySkippedGeneration = 0
		} else {
			b.rallyAcceptedGeneration = 0
			b.rallySkippedGeneration = generation
		}
	}
	if b.rallySkippedGeneration == generation {
		return taskNotApplicable("rally_generation_skipped_not_ready")
	}
	if b.rallyAcceptedGeneration != generation {
		if reason := activityReadinessBlockReason(snapshot, b, context.Now); reason != "" {
			if activityReadinessDataPending(reason) {
				decision := rally.CommitDecision(b.role, generation, false,
					"authoritative_readiness_unavailable_at_admission:"+reason, context.Now)
				b.rallySkippedGeneration = generation
				b.log.Event("RALLY_READINESS_DECISION", "generation", generation,
					"decision", activityReadinessSkipped, "reason", decision.reason, "outbound", false)
				return taskNotApplicable("rally_generation_skipped_not_ready:" + decision.reason)
			}
			decision := rally.CommitDecision(b.role, generation, false, reason, context.Now)
			b.rallySkippedGeneration = generation
			b.log.Event("RALLY_READINESS_DECISION", "generation", generation,
				"decision", activityReadinessSkipped, "reason", decision.reason, "outbound", false)
			return taskNotApplicable("rally_generation_skipped_not_ready:" + decision.reason)
		}
		decision := rally.CommitDecision(b.role, generation, true,
			"required_combat_profile_ready", context.Now)
		if !decision.accepted {
			b.rallySkippedGeneration = generation
			return taskNotApplicable("rally_generation_skipped_not_ready:" + decision.reason)
		}
		b.rallyAcceptedGeneration = generation
		b.log.Event("RALLY_READINESS_DECISION", "generation", generation,
			"decision", activityReadinessReady, "reason", "required_combat_profile_ready",
			"outbound", false)
	}

	// Đang chết: chờ hồi sinh trước. Bản thân cú dịch chuyển cũng hồi sinh hộ
	// (ProcessRallyTeleport gọi Revive), nên đây chỉ là để không spam cầu.
	if snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeDead {
		return taskReady("dead_needs_reentry")
	}
	if snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeReviving {
		return TaskEvaluation{Status: TaskStatusWaitingData, TriggerReason: "revive_in_progress",
			NextEligibleAt: context.Now.Add(rallyReviveSettle)}
	}

	readiness := b.rallyReadiness(snapshot, context.Now)
	if readiness != RallyReady {
		// KHÔNG bỏ qua con thiếu PT/bang: cho task chạy để nó thúc phần tổ chức.
		return taskReady("rally_" + readiness.String())
	}

	// Đã đứng đúng chỗ của pha hiện tại thì nghỉ; combat lo phần còn lại.
	phase := rallyState.GuildPhase
	target := RallyStagingSpot(guild, b.config.TeamPosition)
	if phase == rallyPhaseAdvancing {
		target = RallyEngageSpot(guild, b.config.TeamPosition)
	}
	onMap := b.world != nil && b.world.MapTemplateID() == mapID
	if onMap && b.rallyNear(target) && phase == rallyPhaseAdvancing {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "rally_engaged",
			BlockReason: "next_eligible_at", NextEligibleAt: context.Now.Add(rallyRecheckInterval)}
	}
	return taskReady("rally_" + phase.String())
}

// rallyStep thực hiện một nhịp: thúc tổ chức, hoặc xin dịch chuyển.
func (b *Bot) rallyStep(snapshot ServerSnapshot, context TaskContext) TaskStepResult {
	if !b.config.CombatShadow || !b.config.CombatCast {
		return b.rallyReturnHome(context.Now)
	}
	rally := ProcessRally()
	guild := b.rallyGuildName(snapshot)
	rallyState := rally.Snapshot(guild)
	if !rallyState.Active {
		return b.rallyReturnHome(context.Now)
	}
	mapID := rallyState.MapID
	generation := rallyState.Generation
	if generation == 0 || b.rallyAcceptedGeneration != generation ||
		b.rallySkippedGeneration == generation {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "rally_generation_not_accepted"}
	}

	readiness := b.rallyReadiness(snapshot, context.Now)
	if readiness != RallyReady {
		// Membership is a hard readiness requirement. Nudge organization for a
		// bounded period, then skip this rally generation instead of fabricating a
		// fallback guild and sending an unassigned character into PK.
		if b.rallyOrgWaitSince.IsZero() {
			b.rallyOrgWaitSince = context.Now
		}
		if context.Now.Sub(b.rallyOrgWaitSince) < rallyOrgGraceTimeout {
			return b.rallyNudgeOrganization(readiness, context.Now)
		}
		if !b.rallyOrgTimedOut {
			b.rallyOrgTimedOut = true
			decision := rally.CommitDecision(b.role, generation, false,
				"organization_timeout:"+readiness.String(), context.Now)
			if decision.accepted {
				b.rallyAcceptedGeneration = generation
				b.rallySkippedGeneration = 0
				return TaskStepResult{Status: TaskStatusCooldown,
					TriggerReason:  "rally_organization_snapshot_retry",
					NextEligibleAt: context.Now.Add(rallyOrgNudgeInterval)}
			}
			b.rallySkippedGeneration = generation
			b.log.Event("RALLY_READINESS_DECISION", "generation", generation,
				"decision", activityReadinessSkipped,
				"reason", decision.reason,
				"waited_seconds", int(context.Now.Sub(b.rallyOrgWaitSince).Seconds()),
				"outbound", false)
		}
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "rally_generation_skipped_not_ready:" + readiness.String()}
	} else if !b.rallyOrgWaitSince.IsZero() {
		b.rallyOrgWaitSince = time.Time{}
		b.rallyOrgTimedOut = false
	}

	dead := snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeDead
	staging := RallyStagingSpot(guild, b.config.TeamPosition)

	// Chết TRÊN chiến trường: hồi sinh TẠI CHỖ rồi CHẠY BỘ ra đánh tiếp. Không
	// dịch chuyển, không Càn Khôn Phù.
	//
	// Đây là cơ chế của Tống Kim, và nó là cơ chế đúng cho mọi hoạt động PK — chỉ
	// hoạt động săn boss mới được phù. Bản trước phù cái xác về điểm tập kết mỗi
	// lần chết, tức mỗi cái chết là một cú NewWorld; với hàng trăm bot đang giao
	// tranh thì đó chính là chùm đổi bản đồ mà cả thiết kế này đang tránh.
	//
	// Vẫn phải kiểm chết TRƯỚC khi so vị trí: không kiểm thì cái xác nằm đúng chỗ
	// tập kết vẫn bị coi là "đã tới nơi" và bot nằm chết tại đó vĩnh viễn.
	if dead {
		b.rallyRecovering = true
		b.rallyRegrouped = false
		rally.DropStaged(guild, b.role)
		return b.rallyReviveInPlace(mapID, context.Now)
	}

	// KẸT #3: ngay sau một cú dịch chuyển, phiên bị dựng lại (map 88 nằm trên
	// GS khác nên đổi map là đổi cả GameServer) và World chưa có gì. Nếu coi
	// "chưa biết map" là "chưa tới nơi" thì bot xin dịch chuyển lại — vòng lặp
	// phù vô tận, mỗi 12 giây một cú, đúng loại chùm ta đang tránh.
	if b.world == nil || b.world.MapTemplateID() == 0 {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "rally_world_unknown",
			NextEligibleAt: context.Now.Add(rallyRecheckInterval), Result: "reconcile_required"}
	}
	if b.world.MapTemplateID() != mapID {
		return b.rallyRequestTeleport(mapID, staging, guild, false, context.Now)
	}
	// Đã đứng trên chiến trường và đang sống: cú dịch chuyển / lần hồi sinh đã có
	// tác dụng, xoá bộ đếm.
	b.rallyTeleportAttempts = 0
	b.rallyReviveSentAt = time.Time{}

	// Đặt chế độ PK cho đúng bản đồ TRƯỚC khi tiến vào giữa.
	//
	// Map 88 là MapType "fight" nên cho phép PK, nhưng script bản đồ chỉ ÉP chế
	// độ bang vào Thứ 7/Chủ Nhật (hanshuigudu.lua: nWeek == 0 hoặc 6). Ngày
	// thường nhân vật giữ nguyên chế độ luyện công — ra tới nơi cũng không ai
	// đánh được ai. Bot phải tự đặt.
	if result, pending := b.rallyEnsurePKMode(context.Now); pending {
		return result
	}
	if b.rallyRecovering {
		if target, ok := b.rallyLivingTeamAnchor(); ok {
			b.rallyRecoverySpot = target
			b.rallyRecoverySet = true
		}
		if !b.rallyRecoverySet {
			if b.mover != nil && b.mover.Busy() {
				b.mover.Stop(context.Now, "rally_regroup_anchor_unavailable")
			}
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "rally_regroup_anchor_unavailable",
				NextEligibleAt: context.Now.Add(rallyRecheckInterval), Result: "hold_and_fight"}
		}
		if b.rallyRecoverySet {
			target := b.rallyRecoverySpot
			if b.rallyNear(target) {
				b.rallyRecovering = false
				b.rallyRegrouped = true
				b.rallyRecoverySpot = mapdata.Point{}
				b.rallyRecoverySet = false
				b.log.Event("RALLY_COMBAT_REGROUPED", "x", target.X, "y", target.Y, "outbound", false)
			} else {
				if b.mover != nil && !b.mover.Busy() {
					b.mover.GoTo(context.Now, target, true)
				}
				return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_combat_regrouping",
					NextEligibleAt: context.Now.Add(rallyRecheckInterval), Result: "moving_to_living_teammate"}
			}
		}
	}
	// Đã đúng map nhưng chưa thấy vị trí bản thân: chờ, đừng vội kết luận là
	// đứng sai chỗ rồi đi bộ hay phù lại.
	if _, known := b.world.Self(); !known {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "rally_self_unknown",
			NextEligibleAt: context.Now.Add(rallyRecheckInterval), Result: "reconcile_required"}
	}

	// Đã ở trên bản đồ chiến trường. Còn hai pha: đứng chờ ở điểm tập kết, rồi
	// đi bộ vào giữa khi cả bang đã tập hợp đủ.
	if b.rallyNear(staging) {
		phase := rally.MarkStaged(guild, b.role, context.Now)
		if b.rallyArrivedAt.IsZero() {
			b.rallyArrivedAt = context.Now
			rally.ClearRequest(b.role)
			b.log.Event("RALLY_STAGED", "map_id", mapID, "tong", guild,
				"phase", phase.String(), "outbound", false)
		}
		if phase == rallyPhaseStaging {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_assembling",
				NextEligibleAt: context.Now.Add(rallyRecheckInterval), Result: "staging"}
		}
		// Cả bang đã đủ: tiến quân.
		return b.rallyAdvance(guild, context.Now)
	}

	phase, assembled := rallyState.GuildPhase, rallyState.GuildAssembled
	if phase == rallyPhaseAdvancing {
		return b.rallyAdvance(guild, context.Now)
	}
	// Ở trên bản đồ nhưng chưa tới điểm tập kết và bang chưa tiến quân: đi bộ
	// về chỗ tập kết. Không phù lại — bot đã ở đúng map, chạy bộ là đủ và
	// không tốn thêm một cú NewWorld nào.
	if b.mover != nil && !b.mover.Busy() {
		b.mover.GoTo(context.Now, staging, true)
	}
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_walk_to_staging",
		NextEligibleAt: context.Now.Add(rallyRecheckInterval),
		Result:         "assembled=" + itoa(assembled)}
}

// rallyLivingTeamAnchor selects the leader while alive; if the leader is dead
// it falls through to the first visible living member. Thus survivors never
// run back to a corpse, while a revived leader returns to its surviving team.
func (b *Bot) rallyLivingTeamAnchor() (mapdata.Point, bool) {
	if b == nil || b.team == nil || b.world == nil {
		return mapdata.Point{}, false
	}
	self, selfKnown := b.world.Self()
	leaderID := b.team.LeaderID()
	if !selfKnown || self.PlayerID == 0 || leaderID == 0 {
		return mapdata.Point{}, false
	}
	if self.PlayerID != leaderID {
		leader, visible := b.world.EntityByPlayerID(leaderID)
		if visible && rallyLivingEntity(leader) {
			return mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}, true
		}
		return mapdata.Point{}, false
	}
	for _, member := range b.team.Members() {
		if member.PlayerID == 0 || member.PlayerID == self.PlayerID {
			continue
		}
		entity, visible := b.world.EntityByPlayerID(member.PlayerID)
		if visible && rallyLivingEntity(entity) {
			return mapdata.Point{X: entity.Position.X, Y: entity.Position.Y}, true
		}
	}
	return mapdata.Point{}, false
}

func rallyLivingEntity(entity gsworld.Entity) bool {
	return entity.ID != 0 && !entity.Dead && !entity.Reviving &&
		(!entity.HasVitals || entity.CurrentLife > 0)
}

// rallyAdvance cho bot đi bộ vào vòng giao tranh giữa bản đồ.
//
// Đi bộ chứ không phù: quãng ~2100 MPS làm mật độ ở tâm TĂNG DẦN thay vì nhảy
// vọt, nên chùm dịch chuyển và chùm giao tranh không bao giờ chồng lên nhau.
func (b *Bot) rallyAdvance(guild string, now time.Time) TaskStepResult {
	engage := RallyEngageSpot(guild, b.config.TeamPosition)
	if b.rallyNear(engage) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_engaged",
			NextEligibleAt: now.Add(rallyRecheckInterval), Result: "engaged"}
	}
	// Rải thời điểm xuất phát. Cả bang lật pha trong cùng một nhịp, nên không
	// rải thì hàng chục bot cùng dựng đường A* trên map 190k ô rồi cùng bắn
	// lệnh chạy — một chùm di chuyển đồng thời, mà di chuyển mới là thứ tốn
	// khung GS nhất theo số đo trên log thật.
	guildState := ProcessRally().Snapshot(guild)
	if startedAt, ok := guildState.GuildAdvanceAt, guildState.GuildKnown &&
		guildState.GuildPhase == rallyPhaseAdvancing; ok {
		if delay := AdvanceDelayFor(b.role); now.Sub(startedAt) < delay {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_advance_staggered",
				NextEligibleAt: startedAt.Add(delay), Result: "waiting_turn"}
		}
	}
	if b.mover != nil && !b.mover.Busy() {
		b.mover.GoTo(now, engage, true)
		b.log.Debug("RALLY_ADVANCE", "tong", guild, "x", engage.X, "y", engage.Y)
	}
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_advancing",
		NextEligibleAt: now.Add(rallyRecheckInterval), Result: "advancing"}
}

// rallyReviveInPlace xin GameServer hồi sinh nhân vật đúng nơi nó ngã xuống.
//
// Sau khi hồi sinh, nhịp kế tiếp của rallyStep tự thấy nhân vật đang sống, ở sai
// chỗ, và cho nó CHẠY BỘ về điểm tập kết hoặc vào vòng giao tranh theo pha của
// bang. Không có bước dịch chuyển nào trong đường này.
//
// Vẫn đi qua van rải nhịp toàn fleet: hồi sinh là một lệnh trên cầu ops, và cầu
// đó có trần 8 lệnh mỗi 3 giây trên mỗi GameServer.
func (b *Bot) rallyReviveInPlace(mapID int32, now time.Time) TaskStepResult {
	if !b.rallyReviveSentAt.IsZero() && now.Sub(b.rallyReviveSentAt) < rallyReviveRetry {
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "rally_revive_pending",
			BlockReason:    "waiting_authoritative_revive",
			NextEligibleAt: b.rallyReviveSentAt.Add(rallyReviveRetry),
			Result:         "revive_in_place"}
	}
	rally := ProcessRally()
	if !rally.MarkRequested(b.role, now, rallyReviveRetry) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_revive_queued",
			BlockReason: "rally_admission", NextEligibleAt: now.Add(rallyAdmissionRetry)}
	}
	requestID, err := b.operations.RequestRallyRevive(b.role, mapID, now)
	if err != nil {
		rally.ClearRequest(b.role)
		b.log.Error("RALLY_REVIVE_FAILED", "map_id", mapID, "error", err.Error())
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "rally_revive_failed",
			BlockReason: err.Error(), NextEligibleAt: now.Add(rallyReviveRetry)}
	}
	b.rallyReviveSentAt = now
	b.rallyArrivedAt = time.Time{}
	b.log.Event("RALLY_REVIVE_REQUESTED", "request", requestID, "map_id", mapID, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "rally_revive_requested",
		NextEligibleAt: now.Add(rallyReviveRetry), PendingOperation: requestID, Receipt: requestID}
}

// rallyRequestTeleport xin một cú dịch chuyển, qua van rải nhịp toàn fleet.
func (b *Bot) rallyRequestTeleport(mapID int32, spot mapdata.Point, guild string,
	afterDeath bool, now time.Time) TaskStepResult {

	rally := ProcessRally()
	b.rallyArrivedAt = time.Time{}
	rallyState := rally.Snapshot("")
	if rallyState.Active || b.rallyOnBattlefield() {
		if !rally.MarkRequested(b.role, now, rallyTeleportCooldown) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "rally_unlimited_talisman_queued",
				BlockReason:   "rally_admission", NextEligibleAt: now.Add(rallyAdmissionRetry)}
		}
		if b.traveler == nil {
			rally.ClearRequest(b.role)
			return TaskStepResult{Status: TaskStatusFailedSafe,
				TriggerReason: "rally_unlimited_talisman_unavailable",
				BlockReason:   "traveler_unavailable"}
		}
		b.traveler.TickTo(now, mapID)
		if err := b.traveler.TakeSendError(); err != nil {
			rally.ClearRequest(b.role)
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "rally_unlimited_talisman_failed", BlockReason: err.Error(),
				NextEligibleAt: now.Add(rallyTeleportCooldown)}
		}
		b.rallyTeleportFails = 0
		b.rallyTeleportAttempts = 0
		b.log.Event("RALLY_UNLIMITED_TALISMAN", "map_id", mapID,
			"x", spot.X, "y", spot.Y, "tong", guild, "after_death", afterDeath, "outbound", true)
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "rally_unlimited_talisman_transport",
			NextEligibleAt: now.Add(rallyAdmissionRetry), Result: "traveler_pending"}
	}
	if !rally.MarkRequested(b.role, now, rallyTeleportCooldown) {
		// KẸT #4: phải là COOLDOWN, không được là WAITING_RECEIPT.
		//
		// Đây chỉ là van rải nhịp NỘI BỘ, không có yêu cầu nào đang bay tới
		// server. Báo WAITING_RECEIPT thì watchdog thấy "chờ biên nhận" quá 90
		// giây sẽ kích BOT_SESSION_RECOVERY và dựng lại kết nối — tức là tự
		// gây ra đúng thứ ta đang cố tránh, ngay giữa lúc 300 bot đang xếp
		// hàng lấy lượt.
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_teleport_queued",
			BlockReason: "rally_admission", NextEligibleAt: now.Add(rallyAdmissionRetry)}
	}
	requestID, err := b.operations.RequestRallyTeleport(b.role, mapID, spot.X, spot.Y, now)
	if err != nil {
		rally.ClearRequest(b.role)
		// KẸT #5: một yêu cầu bị server từ chối vĩnh viễn (vai không có trong
		// roster, token phiên lệch) sẽ lặp mỗi 12 giây tới hết phiên mà không
		// ai biết. Đếm và dừng lại sau một số lần, có log rõ lý do.
		b.rallyTeleportFails++
		if b.rallyTeleportFails >= rallyTeleportMaxFails {
			b.log.Error("RALLY_TELEPORT_GAVE_UP", "map_id", mapID,
				"attempts", b.rallyTeleportFails, "error", err.Error())
			return TaskStepResult{Status: TaskStatusParked, TriggerReason: "rally_teleport_gave_up",
				BlockReason: err.Error()}
		}
		b.log.Error("RALLY_TELEPORT_FAILED", "map_id", mapID,
			"attempt", b.rallyTeleportFails, "error", err.Error())
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "rally_teleport_failed",
			BlockReason: err.Error(), NextEligibleAt: now.Add(rallyTeleportCooldown)}
	}
	if requestID == "" {
		rally.ClearRequest(b.role)
		b.rallyTeleportFails++
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason:  "rally_teleport_receipt_missing",
			BlockReason:    "admin_bridge_returned_empty_request_id",
			NextEligibleAt: now.Add(rallyTeleportCooldown)}
	}
	b.rallyTeleportFails = 0
	// KẸT #7: gửi THÀNH CÔNG nhưng GameServer từ chối lặng lẽ (vai không có
	// trong roster, token phiên lệch, IsAlive sai) thì bot không bao giờ tới
	// nơi và cứ 12 giây lại xin một lần cho tới hết phiên. Không phải deadlock
	// nên watchdog không bắt, nhưng 300 bot làm vậy là một dòng yêu cầu vô
	// tận đổ vào cầu. Đếm số lần xin mà vẫn chưa tới, quá ngưỡng thì dừng.
	b.rallyTeleportAttempts++
	if b.rallyTeleportAttempts >= rallyTeleportMaxAttempts {
		b.log.Error("RALLY_TELEPORT_NO_EFFECT", "map_id", mapID,
			"attempts", b.rallyTeleportAttempts, "request", requestID,
			"hint", "GameServer nhận yêu cầu nhưng nhân vật không đổi map; kiểm roster/session token")
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "rally_teleport_no_effect",
			BlockReason: "teleport_acknowledged_but_map_unchanged"}
	}
	b.log.Event("RALLY_TELEPORT_REQUESTED", "request", requestID, "map_id", mapID,
		"x", spot.X, "y", spot.Y, "tong", guild, "after_death", afterDeath, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "rally_teleport_requested",
		NextEligibleAt:   now.Add(rallyTeleportCooldown),
		PendingOperation: requestID, Receipt: requestID}
}

// rallyReadiness đọc trạng thái PT/bang từ ảnh chụp.
//
// PT bị admin CỐ Ý giải tán thì KHÔNG tính là thiếu: đó là lệnh tách người ra
// để họ đánh được nhau, vì đồng đội cùng PT không gây sát thương cho nhau.
// Đòi có PT trong trường hợp này là đi ngược lại đúng thứ admin vừa bấm.
func (b *Bot) rallyReadiness(snapshot ServerSnapshot, now time.Time) RallyReadiness {
	inTeam := b.team != nil && b.team.InTeam()
	size := 0
	if b.team != nil {
		size = len(b.team.Members())
	}
	if !inTeam && b.rallySoloByAdmin(now) {
		// Vẫn kiểm bang: toạ độ tập kết chia theo bang, và bang mới là phe.
		return RallyEvaluate(true, 1, snapshot.Organization.Tong.Name)
	}
	return RallyEvaluate(inTeam, size, snapshot.Organization.Tong.Name)
}

// rallySoloByAdmin đúng khi PT cấu hình của bot đang bị admin giải tán.
func (b *Bot) rallySoloByAdmin(now time.Time) bool {
	return b.organizer != nil && b.organizer.TeamDismissedByAdmin(now)
}

// rallyNudgeOrganization thúc phần tổ chức ghép PT/bang cho bot còn thiếu.
//
// Không tự gửi gói ở đây: Organizer mới là nơi giữ kế hoạch tổ chức của cả
// đàn. Task này chỉ báo "đang cần" và nhường lượt, để CLAN_JOIN_CREATE_TEAM và
// nhóm mời bang chạy trước — chúng đã có sẵn toàn bộ logic đó.
func (b *Bot) rallyNudgeOrganization(readiness RallyReadiness, now time.Time) TaskStepResult {
	if now.Sub(b.rallyNudgedAt) >= rallyOrgNudgeInterval {
		b.rallyNudgedAt = now
		b.log.Event("RALLY_WAIT_ORGANIZATION", "missing", readiness.String(),
			"hint", "organization tasks run first", "outbound", false)
	}
	// Chỉ thúc ghép PT khi bot thiếu đội vì CHƯA TỚI LƯỢT. Nếu admin vừa cố ý
	// giải tán PT để cho PK thì thúc ghép là đi ngược lệnh vừa bấm — bot sẽ về
	// lại đội cũ và không đánh nhau được nữa.
	if b.organizer != nil && !b.rallySoloByAdmin(now) {
		b.organizer.RequestRallyPriority(readiness == RallyNeedTeam, now)
	}
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason:  "rally_" + readiness.String(),
		BlockReason:    "organization_pending",
		NextEligibleAt: now.Add(rallyOrgNudgeInterval),
		Result:         readiness.String()}
}

// rallyEnsurePKMode đặt chế độ PK đúng với bản đồ chiến trường đang đứng.
//
// Trả về (kết quả, true) khi còn phải chờ; (rỗng, false) khi đã xong và nhịp
// gọi được đi tiếp.
//
// Chế độ theo bản đồ, không phải theo ý bot: Hán Thủy dùng chế độ BANG (đánh
// khác bang, cùng bang là phe ta). Chiến trường Tống Kim thì dùng chế độ PHE.
// Gửi sai chế độ thì cả đám đứng nhìn nhau.
func (b *Bot) rallyEnsurePKMode(now time.Time) (TaskStepResult, bool) {
	want, needed := rallyPKModeFor(b.world.MapTemplateID())
	if !needed || b.selfDefense == nil {
		return TaskStepResult{}, false
	}
	if b.selfDefense.PKModeConfirmed(want) {
		b.rallyPKModeSentAt = time.Time{}
		return TaskStepResult{}, false
	}
	// Server đã xác nhận một chế độ khác và đang CẤM đổi (map tự ép vào cuối
	// tuần) thì thôi, không gửi nữa — server biết rõ hơn bot.
	if !b.rallyPKModeSentAt.IsZero() && now.Sub(b.rallyPKModeSentAt) < rallyPKModeRetry {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_pk_mode_pending",
			NextEligibleAt: b.rallyPKModeSentAt.Add(rallyPKModeRetry)}, true
	}
	packet := gspk.BuildFlag(want)
	if packet == nil {
		return TaskStepResult{}, false
	}
	if err := b.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_pk_mode_throttled",
				NextEligibleAt: now.Add(time.Second)}, true
		}
		b.log.Error("RALLY_PK_MODE_FAILED", "want", want, "error", err.Error())
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "rally_pk_mode_failed",
			BlockReason: err.Error(), NextEligibleAt: now.Add(rallyPKModeRetry)}, true
	}
	b.rallyPKModeSentAt = now
	b.log.Event("RALLY_PK_MODE_SENT", "want", want,
		"map_id", b.world.MapTemplateID(), "outbound", true)
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "rally_pk_mode_sent",
		NextEligibleAt: now.Add(rallyPKModeRetry)}, true
}

// rallyPKModeFor ánh xạ bản đồ chiến trường sang chế độ PK phải đặt.
func rallyPKModeFor(mapID int32) (uint8, bool) {
	switch mapID {
	case RallyMapHanThuy:
		return gspk.StateTong, true
	}
	return 0, false
}

// rallyOnBattlefield cho biết bot có đang đứng trên bản đồ chiến trường không,
// kể cả khi chế độ tập kết đã tắt.
func (b *Bot) rallyOnBattlefield() bool {
	return b.world != nil && b.world.MapTemplateID() == RallyMapHanThuy
}

// rallyOwnsMovement đúng khi việc tập kết PK đang quyết định chỗ đứng của nhân
// vật, nên các nguồn di chuyển khác (bám đội trưởng, dàn trận) phải im lặng.
//
// Không đọc lease: giữa hai nhịp của RALLY_BATTLEFIELD (pha "rally_engaged" nghỉ
// 5 giây) không có lease nào được giữ, và đúng khoảng đó là lúc FOLLOW_LEADER
// thắng lượt rồi kéo thành viên ra khỏi vòng giao tranh.
func (b *Bot) rallyOwnsMovement() bool {
	if b == nil {
		return false
	}
	if b.rallyOnBattlefield() {
		return true
	}
	rally := ProcessRally()
	if rally == nil || !rally.Enabled() {
		return false
	}
	generation := rally.Generation()
	return generation != 0 && b.rallyAcceptedGeneration == generation
}

// rallyReturnHome đưa bot rời chiến trường sau khi admin bấm dừng.
//
// Dùng lại đúng cầu dịch chuyển và đúng van rải nhịp: 300 bot cùng rời trận là
// một chùm NewWorld y hệt lúc vào, và theo dữ liệu vận hành thì chùm RỜI TRẬN
// mới chính là lúc GS thật đã sập. Không có lý do gì để đường về lỏng tay hơn
// đường đi.
func (b *Bot) rallyReturnHome(now time.Time) TaskStepResult {
	if !b.rallyOnBattlefield() {
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "rally_disabled"}
	}
	homeMapID := b.config.HomeMapID
	home, known := rallyHomeSpot(homeMapID)
	if homeMapID <= 0 || !known {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "rally_home_unknown",
			BlockReason: "home_map_not_configured"}
	}
	return b.rallyRequestTeleport(homeMapID, home, "return_home", false, now)
}

// rallyHomeSpot chọn điểm đáp về trên bản đồ nhà: vị trí Xa Phu đầu tiên của
// map đó. Dùng lại bảng đã có của phần tổ chức thay vì bịa toạ độ mới — đó là
// những điểm đã được dùng thật để đưa bot đi lại giữa các thành.
func rallyHomeSpot(mapID int32) (mapdata.Point, bool) {
	spots := fallbackOrganizationDriverSpots[mapID]
	if len(spots) == 0 {
		return mapdata.Point{}, false
	}
	return spots[0], true
}

// rallyNear cho biết bot có đang đứng đủ gần một điểm không.
func (b *Bot) rallyNear(spot mapdata.Point) bool {
	if b.world == nil {
		return false
	}
	self, known := b.world.Self()
	if !known {
		return false
	}
	here := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	return mapdata.Distance(here, spot) <= rallyArriveRadius
}

// rallyGuildName is called only after the authoritative readiness gate has
// confirmed Tong membership. Keep the configured fallback solely as a
// defensive coordinate fallback for a catalog-name mismatch, never as PK
// admission for a character without a guild.
func (b *Bot) rallyGuildName(snapshot ServerSnapshot) string {
	if tong := snapshot.Organization.Tong.Name; RallyGuildKnown(tong) {
		return tong
	}
	return RallyGuildFor(b.config.TeamNumber)
}

// itoa nhỏ gọn cho trường Result của log, tránh kéo strconv vào file này.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := [20]byte{}
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}

package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

const (
	phase6PartyObservationInterval = 500 * time.Millisecond
	phase6HardLeashRadius          = uint32(1200)
	phase6SafeCastMax              = uint32(520)
	phase6HPTieBand                = uint16(50)
	phase6MantleTieBand            = uint16(0)
	phase6LifeAbsTieBand           = uint32(500)
	phase6ApproachTieBand          = uint32(100)
	phase6DeadRecoveryTimeout      = 90 * time.Second

	// phase6ReviveRetry là giãn nhịp giữa hai gói c2s_playerrevive.
	//
	// Server không trả biên nhận riêng cho gói này: bằng chứng duy nhất là
	// nhân vật chuyển sang sống, và nó tới qua đường đồng bộ nhân vật. Nhịp
	// phải rộng hơn một vòng đồng bộ để không bắn chồng, và hẹp hơn nhiều so
	// với phase6DeadRecoveryTimeout để cái xác không bao giờ phải chờ tới lúc
	// watchdog dựng lại cả phiên.
	phase6ReviveRetry = 3 * time.Second
)

type phase6PartyStateKey struct {
	member              gscombat.PartyMemberRef
	teamID              uint32
	leaderID            uint32
	teamRevision        uint64
	combatGeneration    uint64
	lifecycleGeneration uint64
	lifeState           CharacterLifeState
	inTeam              bool
	lifecycleBlocked    bool
}

type phase6PostReviveStableKey struct {
	skillGeneration      uint64
	skillContentRevision uint64
	combatGeneration     uint64
	lifecycleGeneration  uint64
	mapID                int32
	subWorldID           int32
	regionID             int32
	position             gsworld.Position
	doing                uint8
	recoveryAttempts     uint8
}

var phase6LifecycleShadowTasks = []TaskID{
	TaskIDFutureDeathDetect,
	TaskIDFutureReviveRecovery,
	TaskIDFuturePostReviveReconcile,
	TaskIDFutureCombatTargetSelect,
}

func (b *Bot) registerPhase6ShadowTasks() error {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow {
		return nil
	}
	for _, id := range phase6LifecycleShadowTasks {
		definition, ok := FutureTaskDefinition(id)
		if !ok {
			return fmt.Errorf("phase6 shadow definition missing: %s", id)
		}
		// Shadow lifecycle tasks observe and gate locally. They do not acquire
		// action/movement leases or depend on outbound combat tasks.
		definition.Dependencies = []TaskID{}
		definition.RequiredLeases = []LeaseKind{}
		definition.ConflictsWithItemWorkflow = false
		switch id {
		case TaskIDFutureDeathDetect:
			definition.RequiredSnapshots = []SnapshotKind{SnapshotCharacter}
		case TaskIDFutureReviveRecovery, TaskIDFuturePostReviveReconcile:
			definition.RequiredSnapshots = []SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotSkills}
		case TaskIDFutureCombatTargetSelect:
			definition.RequiredSnapshots = []SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam}
			// Selection only publishes a read-only proposal. Keep it below the
			// action-owning Du Long/cast tasks so it cannot starve an admitted
			// activity while still running before ordinary movement work.
			definition.Priority = 2220
		}
		taskID := id
		var recover TaskRecoverFunc
		if id == TaskIDFutureReviveRecovery {
			definition.WatchdogTimeout = b.phase6ReviveWatchdogTimeout()
			recover = b.recoverPhase6Revive
		}
		if err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				return b.reconcilePhase6LifecycleShadow(taskID, context)
			},
			Step: func(context TaskStepContext) TaskStepResult {
				return b.stepPhase6LifecycleShadow(taskID, context)
			},
			Recover: recover,
			// Chọn mục tiêu là một BƯỚC của lõi chiến đấu, không phải việc vặt.
			// Để nó trong hàng đợi chung thì cast và approach vẫn phải chờ nó
			// tới lượt mới có mục tiêu để dùng — tức vẫn còn đúng cái nút thắt
			// mà làn riêng sinh ra để gỡ, chỉ lùi lại một bước.
			//
			// An toàn để chạy mỗi nhịp: nó không giữ lease nào
			// (RequiredLeases rỗng ở trên) và chỉ công bố một đề xuất chỉ-đọc.
			//
			// Ba tác vụ vòng đời còn lại (chết / hồi sinh / dựng lại sau hồi
			// sinh) KHÔNG vào làn ở Task 1. Chúng thuộc Task 2 cùng với hồi
			// sinh, và đổi nhịp của chúng trước khi có đường hồi sinh thật chỉ
			// làm nhiễu số đo.
			CombatLane: id == TaskIDFutureCombatTargetSelect,
		}); err != nil {
			return err
		}
	}
	if err := b.registerPhase6CastTask(); err != nil {
		return err
	}
	if err := b.registerPhase6CombatApproachTask(); err != nil {
		return err
	}
	if err := b.registerPhase6RegroupTask(); err != nil {
		return err
	}
	if err := b.registerPhase6SurvivalTask(); err != nil {
		return err
	}
	return b.registerPhase6BuffTasks()
}

func (b *Bot) reconcilePhase6LifecycleShadow(id TaskID, context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	generation := snapshot.Character.LifecycleGeneration
	period := fmt.Sprintf("life:%d", generation)
	switch id {
	case TaskIDFutureCombatTargetSelect:
		// Target selection is read-only and must stay live during travel,
		// progression and PK contexts so a newly visible opponent can wake cast
		// and approach tasks in the same scheduler cycle.
		return b.reconcilePhase6TargetShadow(context, snapshot)
	case TaskIDFutureDeathDetect:
		if !snapshot.Character.LifeStateKnown {
			return taskWaitingData("self_life_unknown")
		}
		if snapshot.Character.LifeState != CharacterLifeDead {
			return taskNotApplicable("self_not_dead")
		}
		// CHẾT LÀ PHẢI XIN HỒI SINH, KHÔNG PHẢI CHỈ GHI NHẬN RỒI NGHỈ.
		//
		// Bản trước trả taskDone ngay sau lần đầu, nên nhánh này chỉ ghi một
		// dòng COMBAT_SHADOW_DEATH_GATE rồi thôi. Không có đường nào khác xin
		// hồi sinh trên bản đồ thường: RALLY_REVIVE của cầu ops từ chối mọi bản
		// đồ không phải chiến trường. Cái xác nằm đó tới khi
		// phase6DeadRecoveryTimeout hết hạn và watchdog dựng lại CẢ PHIÊN — tức
		// mỗi cái chết là một lần đăng nhập lại.
		//
		// Nay nhánh này giữ lượt tới khi nhân vật sống lại, và mỗi lượt gửi
		// đúng một gói c2s_playerrevive. Xem stepPhase6LifecycleShadow.
		// Chiến trường tập kết đã có đường hồi sinh RIÊNG của nó
		// (rallyReviveInPlace, qua cầu ops). Hai đường cùng xin hồi sinh cho một
		// nhân vật là hai gói tranh nhau và một cái chắc chắn thừa.
		if b.rallyOnBattlefield() {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "self_revive_owned_by_rally",
				BlockReason:    "rally_owns_revive",
				NextEligibleAt: context.Now.Add(phase6ReviveRetry)}
		}
		if !b.reviveSentAt.IsZero() && context.Now.Sub(b.reviveSentAt) < phase6ReviveRetry {
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason:  "self_revive_requested",
				BlockReason:    "waiting_authoritative_revive",
				NextEligibleAt: b.reviveSentAt.Add(phase6ReviveRetry)}
		}
		return taskReady("authoritative_self_death")
	case TaskIDFutureReviveRecovery:
		if !snapshot.Character.LifeStateKnown {
			return taskWaitingData("self_life_unknown")
		}
		if snapshot.Character.LifeState == CharacterLifeDead {
			return taskWaitingExternal("waiting_authoritative_revive")
		}
		if snapshot.Character.LifeState == CharacterLifeReviving {
			// CHỜ SUÔNG Ở ĐÂY LÀ VÒNG KHOÁ CHẾT. PHẢI TỰ ĐI XIN GÓI.
			//
			// Chốt "đang hồi sinh" của gschar.Tracker chỉ mở khi có gói 78, mà
			// gói 78 CHỈ tới khi nhân vật bước vào một region (xem
			// goi-78-chi-toi-khi-vao-region). Nhánh này trước đây chỉ ngồi chờ,
			// nên vòng tự nuôi khép lại:
			//
			//	REVIVING -> lifecycleBlocked -> mọi tác vụ xin lease bị PARKED
			//	bằng lifecycle_action_gate -> không đi được -> không vào region
			//	nào -> gói 78 không bao giờ tới -> REVIVING không bao giờ tắt.
			//
			// Đường duy nhất có thể phá vòng — hàng đợi xin gói 78 của
			// REFRESH_NPC_SNAPSHOT — lại LOẠI TRỪ chính mình (bot.go, nhánh
			// mini-sync bỏ qua id == world.SelfID()). Còn nhánh cứu hộ
			// COMBAT_REVIVE_SNAPSHOT_REFRESH thì nằm sau watchdog, mà watchdog
			// chỉ chạy cho tác vụ đang CHỜ BIÊN NHẬN, không chạy cho tác vụ bị
			// PARKED — đo trên log 01/09/2026: 0 dòng.
			//
			// Đo được hậu quả: 5 nhân vật chết vì PK lúc 20:22–20:25, cả 5 hồi
			// sinh về map 2 rồi đứng im. s000006 và s000009 vẫn còn
			// combat_lifecycle_blocked ở 20:24:5x, hơn hai phút sau khi chết, 0
			// dòng MOVE_PLAN. TRAINING_SPOT_PLAN vẫn đều đặn công bố chỗ đứng
			// trên map 108 mà nhân vật thì đứng ở map 2. Đây là "TâyĐộc bị PK
			// chết nó không chạy lên bãi nữa, đứng im ở Long Môn Trấn, phải
			// kickout ra rồi login lại mới hoạt động tiếp".
			//
			// Xin gói cho CHÍNH MÌNH là một gói c2s_requestnpc, không cần lease,
			// không cần đi lại, nên nó chạy được ngay trong lúc cổng hành động
			// đang đóng. Có mốc thử lại để không thành vòng gửi gói.
			//
			// PHẢI TRẢ RequiredLeases RỖNG. Cổng vòng đời
			// (blockedBySchedulerPolicy) park mọi tác vụ READY có
			// LeaseAction hoặc LeaseMovement, mà tác vụ này khai
			// LeaseAction ở future_tasks.go. Xin ảnh chụp của chính mình
			// là một phép ĐỌC: một gói c2s_requestnpc, không động vào
			// nhân vật, không chiếm làn nào. Khai đúng như thế thì lượt
			// này đi lọt cổng đang đóng — giống hệt cách
			// REFRESH_NPC_SNAPSHOT vẫn làm.
			if b.reviveSnapshotAskedAt.IsZero() ||
				context.Now.Sub(b.reviveSnapshotAskedAt) >= phase6ReviveSnapshotRetry {
				return TaskEvaluation{Status: TaskStatusReady,
					TriggerReason:  "revive_self_snapshot_due",
					RequiredLeases: []LeaseKind{}}
			}
			return TaskEvaluation{Status: TaskStatusWaitingData,
				TriggerReason:  "revive_hp_position_pending",
				NextEligibleAt: b.reviveSnapshotAskedAt.Add(phase6ReviveSnapshotRetry),
				RequiredLeases: []LeaseKind{}}
		}
		if !b.postRevivePending {
			return taskNotApplicable("no_post_revive_recovery")
		}
		if !b.postReviveStable(context.Now, snapshot) {
			return TaskEvaluation{Status: TaskStatusWaitingData,
				TriggerReason: "post_revive_snapshot_not_stable"}
		}
		if generation != 0 && b.reviveShadowGeneration == generation {
			return taskDone(period, "revive_snapshot_stable")
		}
		return taskReady("post_revive_snapshot_stable")
	case TaskIDFuturePostReviveReconcile:
		if !b.postRevivePending {
			return taskNotApplicable("no_post_revive_reconcile")
		}
		if generation == 0 || b.reviveShadowGeneration != generation {
			return taskWaitingData("revive_recovery_not_confirmed")
		}
		if b.postReviveShadowGeneration == generation {
			return taskDone(period, "post_revive_gate_open")
		}
		return taskReady("post_revive_reconcile_shadow")
	default:
		return TaskEvaluation{Status: TaskStatusFailedSafe, TriggerReason: "phase6_shadow_unknown",
			BlockReason: string(id), Result: "failed_safe"}
	}
}

func (b *Bot) stepPhase6LifecycleShadow(id TaskID, context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	generation := snapshot.Character.LifecycleGeneration
	period := fmt.Sprintf("life:%d", generation)
	switch id {
	case TaskIDFutureCombatTargetSelect:
		return b.stepPhase6TargetShadow(context, snapshot)
	case TaskIDFutureDeathDetect:
		if snapshot.Character.LifeState != CharacterLifeDead {
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "life_changed",
				BlockReason: "self_not_dead"}
		}
		if b.deathShadowGeneration != generation {
			b.deathShadowGeneration = generation
			b.log.Event("COMBAT_SHADOW_DEATH_GATE", "lifecycle_generation", generation)
			// NGÂN SÁCH CỦA MỘT VỤ PK: chết trong lúc đang có vụ PK thì tiêu một
			// cục Cửu Chuyển Tục Mệnh Hoàn. Hết cục là hết vụ.
			//
			// Đo bằng TÀI NGUYÊN chứ không bằng đồng hồ, và đó là chủ ý: cổng đo
			// bằng đồng hồ luôn thủng — hạn chờ biến thành hành vi mặc định. Túi
			// đồ thì không bịa được, sống qua reconnect, và tự hết khi đánh mãi
			// không thắng.
			//
			// Đặt trong nhánh "generation mới" nên đúng MỘT lần cho mỗi cái chết,
			// không phải mỗi nhịp task.
			if b.selfDefense != nil && b.selfDefense.retaliationFresh(context.Now) {
				err := b.useRevivePill(context.Now)
				switch {
				case err == nil:
					// CỤC THUỐC ĐÃ LÀ MỘT LẦN HỒI SINH — KHÔNG gửi thêm gói 112.
					//
					// jiuzhuanxumingwan là vật phẩm hồi sinh (cột ClassName của
					// scriptitem.txt dòng 356). Dùng cục XONG rồi vẫn bắn
					// c2s_playerrevive là hai đường cùng xin hồi sinh cho một
					// nhân vật — đúng cái mẫu đã cấm ở nhánh rallyOnBattlefield
					// ngay phía trên: hai gói tranh nhau và một cái chắc chắn
					// thừa. Tệ hơn, gói 112 đưa về THÀNH, tức phá luôn ý nghĩa
					// của cục thuốc là đứng dậy tại trận.
					//
					// Chờ đúng như chờ gói 112: bằng chứng duy nhất là nhân vật
					// chuyển sang sống, và nó tới qua đường đồng bộ nhân vật.
					b.reviveSentAt = context.Now
					return TaskStepResult{Status: TaskStatusWaitingReceipt,
						TriggerReason:  "revive_pill_used",
						NextEligibleAt: context.Now.Add(phase6ReviveRetry),
						PeriodKey:      period, Result: "outbound_pending"}
				case RevivePillExhausted(err):
					// Hết cục = hết vụ PK. Báo giải tán rồi rơi xuống đường hồi
					// sinh thường bên dưới (về thành), đúng luật "hết 20 cục thì
					// về thành chạy lại bãi train".
					if self, ok := b.world.Self(); ok {
						b.announcePKDisband(self.PlayerID, context.Now)
					}
				default:
					// Lỗi vận chuyển: không kết luận hết cục, cứ hồi sinh thường.
					b.log.Debug("PK_REVIVE_PILL_USE_FAILED", "error", err)
				}
			}
		}
		return b.requestSelfRevive(context.Now, generation, period)
	case TaskIDFutureReviveRecovery:
		// Còn REVIVING thì việc của lượt này là XIN ẢNH CHỤP CỦA CHÍNH MÌNH.
		// Xem chú thích dài ở nhánh reconcile tương ứng.
		if snapshot.Character.LifeState == CharacterLifeReviving {
			return b.stepPhase6ReviveSelfSnapshot(context.Now)
		}
		if !b.postReviveStable(context.Now, snapshot) {
			return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
				BlockReason: "post_revive_snapshot_not_stable"}
		}
		b.reviveShadowGeneration = generation
		b.log.Event("COMBAT_SHADOW_REVIVE_STABLE", "lifecycle_generation", generation)
		return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "revive_snapshot_stable",
			PeriodKey: period, Result: "shadow_only"}
	case TaskIDFuturePostReviveReconcile:
		if generation == 0 || b.reviveShadowGeneration != generation {
			return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
				BlockReason: "revive_recovery_not_confirmed"}
		}
		b.postReviveShadowGeneration = generation
		b.postRevivePending = false
		b.scheduler.SetLifecycleBlocked(false)
		b.lifecycleBlocked = false
		b.log.Event("COMBAT_SHADOW_POST_REVIVE", "lifecycle_generation", generation,
			"action_gate", "open", "outbound", false)
		return TaskStepResult{Status: TaskStatusDoneForPeriod, TriggerReason: "post_revive_gate_open",
			PeriodKey: period, Result: "shadow_only"}
	default:
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "phase6_shadow_unknown",
			BlockReason: string(id), Result: "failed_safe"}
	}
}

// phase6ReviveSnapshotRetry là khoảng cách giữa hai lần xin ảnh chụp của chính
// mình trong lúc còn mắc chốt "đang hồi sinh". Đủ thưa để không thành vòng gửi
// gói, đủ dày để nhân vật không nằm chờ hết phiên.
const phase6ReviveSnapshotRetry = 2 * time.Second

// stepPhase6ReviveSelfSnapshot gửi đúng một gói c2s_requestnpc cho CHÍNH nhân
// vật này, để kéo về gói 78 mở chốt "đang hồi sinh".
func (b *Bot) stepPhase6ReviveSelfSnapshot(now time.Time) TaskStepResult {
	npcID := uint32(0)
	if b.world != nil {
		npcID = b.world.SelfID()
	}
	if npcID == 0 || b.send == nil {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "revive_self_npc_id_unknown",
			BlockReason:   "self_identity_pending"}
	}
	b.reviveSnapshotAskedAt = now
	if err := b.send.Send(buildRequestNpc(npcID)); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "revive_self_snapshot_throttled",
				NextEligibleAt: now.Add(phase6ReviveSnapshotRetry)}
		}
		b.log.Error("COMBAT_REVIVE_SELF_SNAPSHOT", "status", "send_failed",
			"npc_id", npcID, "error", err)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason:  "revive_self_snapshot_failed",
			BlockReason:    err.Error(),
			NextEligibleAt: now.Add(phase6ReviveSnapshotRetry)}
	}
	b.log.Event("COMBAT_REVIVE_SELF_SNAPSHOT", "status", "requested",
		"npc_id", npcID, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingData,
		TriggerReason:  "revive_self_snapshot_requested",
		BlockReason:    "revive_hp_position_pending",
		NextEligibleAt: now.Add(phase6ReviveSnapshotRetry)}
}

func (b *Bot) observePhase6Lifecycle(now time.Time) {
	if b == nil || b.scheduler == nil || !b.config.CombatShadow {
		return
	}
	state := b.CharacterLifeState()
	previous := b.lastShadowLifeState
	if state == CharacterLifeDead {
		if b.phase6DeadSince.IsZero() {
			b.phase6DeadSince = now
		}
		if b.sessionRecoveryReason == "" &&
			!now.Before(b.phase6DeadSince.Add(phase6DeadRecoveryTimeout)) {
			taskState, _ := b.scheduler.State(TaskIDFutureReviveRecovery)
			taskState.TaskID = TaskIDFutureReviveRecovery
			taskState.Status = TaskStatusWaitingExternal
			taskState.TriggerReason = "waiting_authoritative_revive"
			taskState.BlockReason = "dead_state_timeout"
			if b.log != nil {
				b.log.Error("COMBAT_DEAD_STATE_TIMEOUT",
					"waited_seconds", int(now.Sub(b.phase6DeadSince).Seconds()),
					"snapshot_generation", taskState.Generation,
					"action", "connection_supervisor_rebuild")
			}
			b.requestSessionRecovery(TaskIDFutureReviveRecovery, TaskRecoveryContext{
				Now: now, State: taskState, Timeout: phase6DeadRecoveryTimeout,
			})
		}
	} else {
		b.phase6DeadSince = time.Time{}
	}
	if state == previous {
		return
	}
	b.lastShadowLifeState = state
	switch state {
	case CharacterLifeDead:
		// [FLOW_LOG 2026-09-05] Chết là action quan trọng nhất của session PT:
		// log kèm bối cảnh để debug đúng luật hồi sinh từng sự kiện.
		b.flowLogDeath(now, "state_transition_to_dead")
		// Mỗi cái chết là một lượt xin hồi sinh mới: xoá mốc của lượt trước để
		// gói đầu tiên đi ngay chứ không phải chờ hết giãn nhịp cũ.
		b.reviveSentAt = time.Time{}
		b.reviveAttempts = 0
		// Chết trong Bạch Hổ Đường là văng ra ngoài, không vào lại được.
		b.baiHuTang.NoteSelfDeath()
		if b.phase6RegroupSupported(now) {
			b.pkRegroupPending = true
		}
		b.abortPhase6Cast(now, "self_dead")
		b.abortPhase6Buff(now, "self_dead")
		b.postRevivePending = false
		b.resetPostReviveStability()
		b.closePhase6ActionGate(now, "dead")
	case CharacterLifeReviving:
		b.reviveSentAt = time.Time{}
		b.reviveAttempts = 0
		if b.phase6RegroupSupported(now) {
			b.pkRegroupPending = true
		}
		b.abortPhase6Cast(now, "self_reviving")
		b.abortPhase6Buff(now, "self_reviving")
		b.postRevivePending = true
		b.resetPostReviveStability()
		b.closePhase6ActionGate(now, "reviving")
	case CharacterLifeAlive:
		if previous == CharacterLifeDead || previous == CharacterLifeReviving || b.lifecycleBlocked {
			if b.phase6RegroupSupported(now) {
				b.pkRegroupPending = true
			}
			b.postRevivePending = true
			b.resetPostReviveStability()
			b.closePhase6ActionGate(now, "post_revive_pending")
		}
	}
}

func (b *Bot) closePhase6ActionGate(now time.Time, reason string) {
	if b.lifecycleBlocked {
		return
	}
	b.lifecycleBlocked = true
	b.scheduler.SetLifecycleBlocked(true)
	b.syncMovementLease(now)
	b.log.Event("COMBAT_SHADOW_ACTION_GATE", "state", "closed", "reason", reason, "outbound", false)
}

func (b *Bot) postReviveStable(now time.Time, snapshot ServerSnapshot) bool {
	character := snapshot.Character
	if character.LifeState != CharacterLifeAlive || !character.LifeKnown || character.CurrentLife == 0 ||
		!character.PositionKnown || !character.DoingKnown || !snapshot.Skills.Known ||
		character.Meta.Revision == 0 || character.Meta.Generation != snapshot.Generation ||
		character.CombatGeneration == 0 || character.LifecycleGeneration == 0 ||
		snapshot.Skills.Generation == 0 || snapshot.Skills.Generation != snapshot.Generation ||
		snapshot.Skills.ContentRevision == 0 {
		b.clearPostReviveObservation()
		return false
	}
	key := phase6PostReviveStableKey{
		skillGeneration:      snapshot.Skills.Generation,
		skillContentRevision: snapshot.Skills.ContentRevision,
		combatGeneration:     character.CombatGeneration,
		lifecycleGeneration:  character.LifecycleGeneration,
		mapID:                character.MapID,
		subWorldID:           character.SubWorldID,
		regionID:             character.RegionID,
		position:             character.Position,
		doing:                character.Doing,
		recoveryAttempts:     b.postReviveStableKey.recoveryAttempts,
	}
	if b.postReviveStableAt.IsZero() || key != b.postReviveStableKey {
		b.postReviveStableKey = key
		b.postReviveStableAt = now
		return false
	}
	settle := b.config.CombatReviveSettle
	if settle <= 0 {
		settle = 1500 * time.Millisecond
	}
	return !now.Before(b.postReviveStableAt.Add(settle))
}

func (b *Bot) clearPostReviveObservation() {
	attempts := b.postReviveStableKey.recoveryAttempts
	b.postReviveStableAt = time.Time{}
	b.postReviveStableKey = phase6PostReviveStableKey{recoveryAttempts: attempts}
}

func (b *Bot) resetPostReviveStability() {
	b.postReviveStableAt = time.Time{}
	b.postReviveStableKey = phase6PostReviveStableKey{}
}

func (b *Bot) phase6ReviveWatchdogTimeout() time.Duration {
	settle := b.config.CombatReviveSettle
	if settle <= 0 {
		settle = 1500 * time.Millisecond
	}
	timeout := 4 * settle
	if timeout < 6*time.Second {
		return 6 * time.Second
	}
	if timeout > 15*time.Second {
		return 15 * time.Second
	}
	return timeout
}

// recoverPhase6Revive uses one read-only refresh before escalating to a full
// reconnect. The action gate remains closed throughout; timeout is never
// interpreted as successful recovery.
func (b *Bot) recoverPhase6Revive(context TaskRecoveryContext) TaskRecoveryResult {
	if b == nil {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "bot_unavailable"}
	}
	if !b.postRevivePending || b.CharacterLifeState() == CharacterLifeDead {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "revive_state_changed"}
	}
	if b.postReviveStableKey.recoveryAttempts == 0 {
		b.postReviveStableKey.recoveryAttempts = 1
		detail := "self_snapshot_refresh_unavailable"
		if b.send != nil && b.world != nil {
			if npcID := b.world.SelfID(); npcID != 0 {
				if err := b.send.Send(buildRequestNpc(npcID)); err != nil {
					detail = "self_snapshot_refresh_failed"
					if b.log != nil {
						b.log.Error("COMBAT_REVIVE_SNAPSHOT_REFRESH", "status", "send_failed",
							"npc_id", npcID, "error", err)
					}
				} else {
					detail = "self_snapshot_refresh_requested"
					if b.log != nil {
						b.log.Event("COMBAT_REVIVE_SNAPSHOT_REFRESH", "status", "requested",
							"npc_id", npcID, "outbound", true)
					}
				}
			}
		}
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: detail}
	}
	return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: "post_revive_snapshot_unstable_after_refresh"}
}

func (b *Bot) reconcilePhase6TargetShadow(context TaskContext, snapshot ServerSnapshot) TaskEvaluation {
	if b.phase6SurvivalBlocksCombat(snapshot, context.Now) {
		return taskWaitingExternal("combat_survival_active")
	}
	registrySnapshot, member, ok := b.observePhase6Party(snapshot, context.Now)
	if !ok {
		if b.config.TeamNumber == 0 {
			return taskNotApplicable("party_namespace_unconfigured")
		}
		return taskWaitingData("party_runtime_identity_unknown")
	}

	currentGeneration := snapshot.Character.CombatGeneration
	if b.phase6TargetCombatGeneration != 0 && currentGeneration != b.phase6TargetCombatGeneration {
		gscombat.ProcessPartyCombatRegistry.InvalidateTarget(
			b.config.TeamNumber, member, 0, context.Now,
		)
		registrySnapshot, _ = gscombat.ProcessPartyCombatRegistry.Snapshot(b.config.TeamNumber, context.Now)
	}
	b.phase6TargetCombatGeneration = currentGeneration
	gscombat.ProcessPartyCombatRegistry.ExpireTarget(b.config.TeamNumber, context.Now)
	registrySnapshot, _ = gscombat.ProcessPartyCombatRegistry.Snapshot(b.config.TeamNumber, context.Now)

	if !snapshot.Character.LifeStateKnown || currentGeneration == 0 {
		return taskWaitingData("combat_lifecycle_unknown")
	}
	if snapshot.Character.LifeState != CharacterLifeAlive || b.lifecycleBlocked {
		return taskWaitingExternal("combat_lifecycle_blocked")
	}
	team := snapshot.Organization.Team
	if !team.Meta.Known {
		return taskWaitingData("party_snapshot_unknown")
	}
	if !team.InTeam || team.TeamID == 0 || team.LeaderID == 0 {
		return taskNotApplicable("not_in_authoritative_party")
	}
	if !registrySnapshot.HasOwner {
		return taskWaitingExternal("party_scan_owner_unavailable")
	}
	if registrySnapshot.HasTarget {
		if registrySnapshot.IsScanOwner(member) &&
			!b.phase6TargetLeaseValid(snapshot, registrySnapshot.Target, context.Now) {
			targetID := registrySnapshot.Target.TargetNpcID
			if entity, exists := b.world.Entity(targetID); exists &&
				phase6AuthoritativeEntityDead(entity) {
				gscombat.ProcessPartyCombatRegistry.InvalidateTarget(
					b.config.TeamNumber, member, targetID, context.Now,
				)
				return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "shared_target_dead",
					NextEligibleAt: context.Now}
			}
			// A missing/partial snapshot or a local ban is not authoritative
			// evidence. Let the lease expire or be replaced by the owner rather
			// than erasing a target for every party member.
			next := context.Now.Add(taskPollInterval)
			if registrySnapshot.Target.ExpiresAt.Before(next) {
				next = registrySnapshot.Target.ExpiresAt
			}
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "shared_target_validation_deferred",
				BlockReason:   "authoritative_target_evidence_pending", NextEligibleAt: next,
				PeriodKey: fmt.Sprintf("party:%d:target:%d", registrySnapshot.PartyEpoch, registrySnapshot.Target.Revision)}
		}
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "shared_target_lease_valid",
			BlockReason: "target_lease_active", NextEligibleAt: registrySnapshot.Target.ExpiresAt,
			PeriodKey: fmt.Sprintf("party:%d:target:%d", registrySnapshot.PartyEpoch, registrySnapshot.Target.Revision),
			Result:    "shadow_only"}
	}
	if !registrySnapshot.IsScanOwner(member) {
		return taskNotApplicable("party_scan_owned_by_leader")
	}
	if context.State.NextEligibleAt.After(context.Now) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "target_shadow_budget",
			BlockReason: "next_eligible_at", NextEligibleAt: context.State.NextEligibleAt}
	}
	if b.phase6TargetPlanWorldRevision != 0 && b.phase6TargetPlanWorldRevision == b.world.Revision() {
		return taskNotApplicable("target_world_unchanged")
	}
	return taskReady("party_target_shadow_due")
}

func (b *Bot) stepPhase6TargetShadow(context TaskStepContext, snapshot ServerSnapshot) TaskStepResult {
	registrySnapshot, member, ok := b.observePhase6Party(snapshot, context.Now)
	if !ok || !registrySnapshot.IsScanOwner(member) {
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "party_scan_owner_changed",
			BlockReason: "authoritative_owner_unavailable"}
	}
	if registrySnapshot.HasTarget && registrySnapshot.Target.ValidAt(context.Now) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "shared_target_lease_valid",
			NextEligibleAt: registrySnapshot.Target.ExpiresAt, Result: "shadow_only"}
	}

	input, ok := b.phase6TargetSelectionInputWithHold(snapshot, context.Now, 0, nil,
		b.phase6RotationHoldNpcID, b.phase6RotationHoldSince)
	b.phase6TargetPlanWorldRevision = b.world.Revision()
	ttl := b.config.CombatProposalTTL
	if ttl <= 0 {
		ttl = 2 * time.Second
	}
	// A two-second lease is shorter than one round-robin NPC sync on a crowded
	// battlefield. Keep the shared target alive through the measured observation
	// window; otherwise the same world revision expires, cannot be republished,
	// and every member appears to lose its opponent until the next sync.
	ttl = maxDuration(ttl, b.phase6SyncWindow())
	next := context.Now.Add(ttl)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingSnapshot, TriggerReason: "target_snapshot_incomplete",
			BlockReason: "leader_or_world_state_unknown", NextEligibleAt: next,
			PeriodKey: fmt.Sprintf("world:%d", b.world.Revision())}
	}
	selection, selected := gscombat.SelectTarget(input)
	if !selected {
		b.phase6RotationHoldNpcID = 0
		b.phase6RotationHoldSince = time.Time{}
		// A target can appear without any scheduler-owned receipt. Waiting on the
		// world snapshot revision wakes this task on the very next NPC/player
		// update instead of sleeping through a combat window.
		return TaskStepResult{Status: TaskStatusWaitingSnapshot, TriggerReason: "no_eligible_shadow_target",
			NextEligibleAt: next, PeriodKey: fmt.Sprintf("world:%d", b.world.Revision()),
			Result: "shadow_only"}
	}
	b.phase6RotationHoldTarget(selection.Candidate.NpcID, selection.BuiltAt)
	proposal := gscombat.TargetProposal{
		TeamNumber: b.config.TeamNumber, TeamID: registrySnapshot.TeamID,
		Owner: registrySnapshot.Owner.Member, PartyEpoch: registrySnapshot.PartyEpoch,
		RosterRevision: registrySnapshot.RosterRevision, SnapshotRevision: selection.SnapshotRevision,
		TargetNpcID: selection.Candidate.NpcID, SelectedAt: context.Now, ExpiresAt: next,
		Reason: selection.Reason,
	}
	lease, published := gscombat.ProcessPartyCombatRegistry.PublishTargetProposal(proposal)
	if !published {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "target_proposal_fenced",
			BlockReason: "party_state_changed", NextEligibleAt: context.Now.Add(taskPollInterval),
			Result: "shadow_only"}
	}
	b.log.Event("COMBAT_SHADOW_TARGET_PROPOSAL",
		"team_number", proposal.TeamNumber,
		"team_id", proposal.TeamID,
		"owner_player_id", proposal.Owner.PlayerID,
		"owner_generation", proposal.Owner.Generation,
		"party_epoch", proposal.PartyEpoch,
		"roster_revision", proposal.RosterRevision,
		"snapshot_revision", proposal.SnapshotRevision,
		"target_npc_id", proposal.TargetNpcID,
		"target_revision", lease.Revision,
		"reason", proposal.Reason,
		"examined", selection.Examined,
		"eligible", selection.Eligible,
		"ranked", selection.Ranked,
		"capped", selection.Capped,
		"outbound", false)
	return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "target_proposal_published",
		NextEligibleAt: lease.ExpiresAt,
		PeriodKey:      fmt.Sprintf("party:%d:target:%d", lease.PartyEpoch, lease.Revision),
		Result:         "shadow_only"}
}

func (b *Bot) observePhase6Party(snapshot ServerSnapshot, now time.Time) (gscombat.PartyRegistrySnapshot, gscombat.PartyMemberRef, bool) {
	if b == nil || b.world == nil || b.config.TeamNumber == 0 || !snapshot.Character.RoleIDKnown ||
		snapshot.Character.RoleID == 0 {
		return gscombat.PartyRegistrySnapshot{}, gscombat.PartyMemberRef{}, false
	}
	self, worldKnown := b.world.Self()
	npcID := snapshot.Character.NpcID
	if npcID == 0 {
		return gscombat.PartyRegistrySnapshot{}, gscombat.PartyMemberRef{}, false
	}
	member := gscombat.PartyMemberRef{
		PlayerID:   snapshot.Character.RoleID,
		NpcID:      npcID,
		Generation: b.sessionObserverGeneration(),
	}
	if b.phase6PartyMember.PlayerID != 0 &&
		(b.phase6PartyTeamNumber != b.config.TeamNumber ||
			b.phase6PartyMember.PlayerID != member.PlayerID ||
			b.phase6PartyMember.Generation != member.Generation) {
		gscombat.ProcessPartyCombatRegistry.UnregisterParticipant(
			b.phase6PartyTeamNumber, b.phase6PartyMember, now,
		)
		b.phase6PartyObservedAt = time.Time{}
		b.phase6PartyStateKey = phase6PartyStateKey{}
	}
	team := snapshot.Organization.Team
	key := phase6PartyStateKey{
		member: member, teamID: team.TeamID, leaderID: team.LeaderID,
		teamRevision: team.Meta.Revision, combatGeneration: snapshot.Character.CombatGeneration,
		lifecycleGeneration: snapshot.Character.LifecycleGeneration,
		lifeState:           snapshot.Character.LifeState, inTeam: team.InTeam,
		lifecycleBlocked: b.lifecycleBlocked,
	}
	if key == b.phase6PartyStateKey && !b.phase6PartyObservedAt.IsZero() &&
		now.Sub(b.phase6PartyObservedAt) < phase6PartyObservationInterval {
		registrySnapshot, exists := gscombat.ProcessPartyCombatRegistry.Snapshot(b.config.TeamNumber, now)
		return registrySnapshot, member, exists
	}
	if key != b.phase6PartyStateKey || b.phase6PartyStateRevision == 0 {
		b.phase6PartyStateRevision++
		if b.phase6PartyStateRevision == 0 {
			b.phase6PartyStateRevision = 1
		}
	}
	rosterObservedAt := team.Meta.UpdatedAt
	if rosterObservedAt.IsZero() {
		rosterObservedAt = now
	}
	roster := gscombat.PartyRosterObservation{
		Known: team.Meta.Known, TeamID: team.TeamID, LeaderPlayerID: team.LeaderID,
		Revision: team.Meta.Revision, ObservedAt: rosterObservedAt,
		Members: make([]gscombat.PartyRosterMember, 0, len(team.Members)),
	}
	for _, teamMember := range team.Members {
		if teamMember.PlayerID == 0 {
			continue
		}
		roster.Members = append(roster.Members, gscombat.PartyRosterMember{
			PlayerID: teamMember.PlayerID, Online: teamMember.Online, MapID: teamMember.MapID,
		})
	}
	scanReady := snapshot.Character.LifeStateKnown && snapshot.Character.LifeState == CharacterLifeAlive &&
		!b.lifecycleBlocked && snapshot.Character.PositionKnown && snapshot.Character.CombatGeneration != 0 &&
		team.Meta.Known && team.InTeam && team.TeamID != 0 && team.LeaderID != 0 &&
		worldKnown && self.ID != 0 && self.ID == member.NpcID && self.ID == snapshot.Character.NpcID &&
		self.PlayerID != 0 && self.PlayerID == snapshot.Character.RoleID &&
		self.Generation == snapshot.Character.CombatGeneration && self.HasCurrentCamp
	observation := gscombat.PartyParticipantObservation{
		TeamNumber: b.config.TeamNumber, Member: member,
		Online: snapshot.Character.LoginCompleted, ScanReady: scanReady,
		StateRevision: b.phase6PartyStateRevision, ObservedAt: now, Roster: roster,
	}
	registrySnapshot, accepted := gscombat.ProcessPartyCombatRegistry.ObserveParticipant(observation)
	b.phase6PartyMember = member
	b.phase6PartyTeamNumber = b.config.TeamNumber
	b.phase6PartyStateKey = key
	b.phase6PartyObservedAt = now
	if !accepted {
		registrySnapshot, _ = gscombat.ProcessPartyCombatRegistry.Snapshot(b.config.TeamNumber, now)
	}
	return registrySnapshot, member, true
}

func (b *Bot) unregisterPhase6Party(now time.Time) {
	b.clearPhase6HostilePlayers()
	if b == nil || b.phase6PartyTeamNumber == 0 || b.phase6PartyMember.PlayerID == 0 ||
		b.phase6PartyMember.Generation == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	gscombat.ProcessPartyCombatRegistry.UnregisterParticipant(
		b.phase6PartyTeamNumber, b.phase6PartyMember, now,
	)
	b.phase6PartyMember = gscombat.PartyMemberRef{}
	b.phase6PartyTeamNumber = 0
}

func (b *Bot) phase6TargetLeaseValid(snapshot ServerSnapshot, lease gscombat.TargetLease, now time.Time) bool {
	if !lease.ValidAt(now) || b == nil || b.world == nil {
		return false
	}
	if leaderTarget, valid := b.phase6LeaderHitTarget(now); valid && leaderTarget != lease.TargetNpcID {
		return false
	}
	entity, exists := b.world.Entity(lease.TargetNpcID)
	if !exists {
		return false
	}
	input, ok := b.phase6TargetSelectionInputWithHold(snapshot, now, lease.TargetNpcID,
		[]gsworld.Entity{entity}, lease.TargetNpcID, lease.SelectedAt)
	if !ok {
		return false
	}
	selection, selected := gscombat.SelectTarget(input)
	return selected && selection.Candidate.NpcID == lease.TargetNpcID
}

func (b *Bot) phase6CombatLeaderAnchor(snapshot ServerSnapshot, now time.Time, self gsworld.Entity,
	worldRevision uint64) (uint32, gsworld.Position, uint64, time.Time, bool) {
	if b.selfDefense != nil {
		if anchor, active := b.selfDefense.CombatAnchor(now); active {
			return 0, anchor, worldRevision, now, true
		}
	}
	// Trên bãi luyện, TÂM CỦA VÀNH ĐÁNH là chỗ đứng được giao, không phải vị trí
	// đội trưởng. Xem TrainingController.CombatAnchor.
	//
	// Đây là điểm khác biệt thật giữa bot và plugin tự đánh đang chạy trên client
	// (TuDongDanh.lua): plugin neo vào auto_fight_pos — một toạ độ cố định — nên
	// vành không trôi và không bao giờ "chưa biết". Neo vào đội trưởng thì vành
	// vừa trôi theo nó, vừa biến mất mỗi khi gói đồng bộ của nó tới muộn.
	//
	// Đội trưởng KHÔNG mất vai trò: id của nó vẫn được trả về để bộ chọn không
	// nhắm vào chính nó, và mọi thành viên vẫn dùng chung một toạ độ tâm vì cả
	// PT nhận cùng một chỗ đứng qua storeRally/publishedSpotCursor.
	if b.training != nil {
		if anchor, ok := b.training.CombatAnchor(); ok {
			leaderNpcID := uint32(0)
			leader := gsworld.Entity{}
			leaderKnown := false
			if team := snapshot.Organization.Team; team.Meta.Known && team.InTeam && team.LeaderID != 0 {
				// DANH TÍNH lấy từ tra cứu thô, VỊ TRÍ thì phải còn tươi.
				//
				// leaderNpcID chỉ dùng để bộ chọn khỏi nhắm vào chính đội trưởng,
				// mà liên kết PlayerID <-> npc id thì bền qua cả s2c_npcremove nên
				// tra thô là đúng. Còn câu hỏi bên dưới — "đội trưởng có đang đứng
				// xa mốc bãi không" — thì một toạ độ đóng băng không trả lời được:
				// nó kéo tâm vành về chỗ cũ của đội trưởng rồi chính cổng tươi mới
				// của gscombat gạch cả lượt chọn (scan_input_reject=
				// leader_position_stale), tức thành viên đứng đúng chỗ, quái đầy
				// quanh chân, mà không ra nổi một đòn. Xem visibleTeamLeader.
				if visibleLeader, visible := b.world.EntityByPlayerID(team.LeaderID); visible {
					leaderNpcID = visibleLeader.ID
				}
				if visibleLeader, fresh := b.visibleTeamLeader(now); fresh &&
					visibleLeader.PositionRevision != 0 && !visibleLeader.PositionObservedAt.IsZero() &&
					self.PlayerID != team.LeaderID {
					leader, leaderKnown = visibleLeader, true
				}
			}
			// Bản sao chỗ đứng của THÀNH VIÊN chỉ đúng khi đội trưởng cũng đang
			// ở đúng chỗ đó.
			//
			// Vì sao: chỗ đứng được đội trưởng công bố qua processTrainingRallies
			// và thành viên đọc lại bằng publishedSpotCursor, nhưng bản công bố
			// có hạn (trainingRallyTTL) và có số hiệu bản sửa đổi. Lệch một nhịp
			// — đội trưởng lùi lại chỗ cũ, hoặc bản công bố hết hạn trong lúc
			// thành viên đã nhận chỉ số mới — là hai bên neo vào HAI bãi khác
			// nhau, và thành viên đứng đó đánh tiếp một cách hoàn toàn hợp lệ
			// theo mọi cổng, chỉ là ở sai chỗ.
			//
			// Đo được: nhân vật DươngKhang đứng ở <108,1986,3258> trong khi đội
			// trưởng TâyĐộc ở <108,1961,3217> — lệch 48 ô, tức khoảng 1.540 MPS,
			// gấp ba dây xích di chuyển 512 MPS của bãi luyện.
			//
			// Khi phát hiện lệch, neo về ĐỘI TRƯỞNG: đó là mốc duy nhất cả PT
			// nhìn thấy giống nhau, và nó kéo thành viên quay lại trong đúng một
			// vòng leash thay vì chờ bản công bố kế tiếp.
			if leaderKnown && phase6DistanceSquared(leader.Position,
				gsworld.Position{X: anchor.X, Y: anchor.Y}) >
				phase6DistanceSquaredLimit(uint32(phase6TrainingMoveLeashRadius)) {
				return leaderNpcID, leader.Position, leader.PositionRevision,
					leader.PositionObservedAt, true
			}
			return leaderNpcID, gsworld.Position{X: anchor.X, Y: anchor.Y}, worldRevision, now, true
		}
	}
	team := snapshot.Organization.Team
	if !team.Meta.Known {
		if b.team != nil && b.team.InTeam() {
			return 0, gsworld.Position{}, 0, time.Time{}, false
		}
		return self.ID, self.Position, self.PositionRevision, self.PositionObservedAt, true
	}
	if !team.InTeam || team.LeaderID == 0 ||
		self.PlayerID != 0 && self.PlayerID == team.LeaderID {
		return self.ID, self.Position, self.PositionRevision, self.PositionObservedAt, true
	}
	if leader, visible := b.world.EntityByPlayerID(team.LeaderID); visible && leader.ID != 0 &&
		leader.Generation == snapshot.Character.CombatGeneration && leader.PositionRevision != 0 &&
		!leader.PositionObservedAt.IsZero() {
		return leader.ID, leader.Position, leader.PositionRevision, leader.PositionObservedAt, true
	}
	if b.follower != nil && b.follower.hasLeaderPos && !b.follower.lastLeaderSeen.IsZero() &&
		(b.config.LeaderMemory <= 0 || now.Sub(b.follower.lastLeaderSeen) <= b.config.LeaderMemory) &&
		(team.Meta.UpdatedAt.IsZero() || !b.follower.lastLeaderSeen.Before(team.Meta.UpdatedAt)) {
		return 0, gsworld.Position{X: b.follower.lastLeaderPos.X, Y: b.follower.lastLeaderPos.Y},
			worldRevision, b.follower.lastLeaderSeen, true
	}
	return 0, gsworld.Position{}, 0, time.Time{}, false
}

func (b *Bot) phase6TargetSelectionInput(snapshot ServerSnapshot, now time.Time, lockedNpcID uint32,
	entities []gsworld.Entity) (gscombat.TargetSelectionInput, bool) {
	if b == nil || b.world == nil || snapshot.Character.CombatGeneration == 0 ||
		!snapshot.Character.PositionKnown || snapshot.Character.MapID == 0 || snapshot.Character.SubWorldID == 0 {
		return gscombat.TargetSelectionInput{}, false
	}
	self, known := b.world.Self()
	if !known || self.ID == 0 || self.Generation != snapshot.Character.CombatGeneration ||
		!self.HasCurrentCamp || self.PositionRevision == 0 || self.PositionObservedAt.IsZero() ||
		self.CurrentCampRevision == 0 || self.CurrentCampObservedAt.IsZero() {
		return gscombat.TargetSelectionInput{}, false
	}
	worldRevision := b.world.Revision()
	if worldRevision == 0 {
		return gscombat.TargetSelectionInput{}, false
	}
	leaderNpcID, leaderPosition, leaderRevision, leaderObservedAt, leaderKnown :=
		b.phase6CombatLeaderAnchor(snapshot, now, self, worldRevision)
	if !leaderKnown {
		// Mất dấu đội trưởng thì lấy CHÍNH MÌNH làm mốc, đừng trả về "không có
		// mục tiêu".
		//
		// Mốc đội trưởng chỉ dùng cho dây xích, mà dây xích là cổng của việc ĐI.
		// Bản cũ trả !ok ở đây nên cả bộ chọn mục tiêu tắt hẳn: nhân vật đứng
		// nhìn con quái ngay cạnh mình chỉ vì gói s2c_syncnpc mang PlayerID của
		// đội trưởng chưa về — mà nhịp đồng bộ round-robin của một region đông
		// thì 5–10 giây mới tới lượt một npc. Đây là một nguồn của
		// rotation_target_unavailable (200/872 dòng PK_IDLE_NO_TARGET đo ngày
		// 26/08/2026) và của "nhiều nhân vật trong team không thi triển chiêu
		// thức" ở mục 8.
		//
		// Tự làm mốc KHÔNG mở đường cho việc chạy lung tung: nhánh tiến vào
		// (phase6CombatTargetWithinLeaderLeash) vẫn fail-closed riêng bằng
		// "combat_leader_anchor_unknown", nên nhân vật đánh những gì trong tầm
		// rồi đứng yên chờ thấy lại đội trưởng.
		leaderNpcID = self.ID
		leaderPosition = self.Position
		leaderRevision = self.PositionRevision
		leaderObservedAt = self.PositionObservedAt
	}
	memberNpcIDs := make([]uint32, 0, len(snapshot.Organization.Team.Members)+1)
	memberNpcIDs = append(memberNpcIDs, self.ID)
	for _, member := range snapshot.Organization.Team.Members {
		if entity, visible := b.world.EntityByPlayerID(member.PlayerID); visible && entity.ID != 0 {
			memberNpcIDs = append(memberNpcIDs, entity.ID)
		}
	}
	generation := snapshot.Character.CombatGeneration
	castRange := phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level)
	approachBudget := phase6CombatApproachBudget(snapshot.Character.Faction,
		snapshot.Character.Route, snapshot.Character.Level)
	selfRelation := phase6SelfPlayerRelationObservation(self, snapshot)
	selfRelation.InBattle = b.world.InBattle()
	input := gscombat.TargetSelectionInput{
		Generation: generation, SnapshotRevision: worldRevision, BuiltAt: now,
		MapID: snapshot.Character.MapID, SubWorldID: snapshot.Character.SubWorldID,
		LeaderNpcID: leaderNpcID, MemberNpcIDs: memberNpcIDs,
		SelfPosition: gscombat.PositionObservation{
			X: self.Position.X, Y: self.Position.Y,
			Meta: phase6ObservationMeta(true, self.PositionRevision, generation, self.PositionObservedAt),
		},
		LeaderPosition: gscombat.PositionObservation{
			X: leaderPosition.X, Y: leaderPosition.Y,
			Meta: phase6ObservationMeta(true, leaderRevision, generation, leaderObservedAt),
		},
		LeaderCurrentCamp: b.phase6SelfCurrentCampObservation(self, generation, now),
		// Cấp của CHÍNH bot lấy từ ảnh chụp nhân vật, không lấy từ entity thế
		// giới: entity của bản thân học được từ gói đồng bộ npc nên thường
		// thiếu, mà cổng IsFreshPlayer cần biết chắc cấp mới kết luận được.
		SelfPlayerRelation: selfRelation,
		AnchorX:            leaderPosition.X, AnchorY: leaderPosition.Y,
		HardLeashRadius: b.phase6LeashRadius(snapshot), SafeCastMax: castRange,
		ApproachBudget:  approachBudget,
		LeaderLockNpcID: lockedNpcID, CandidateCap: b.config.CombatCandidateCap,
		HPTieBand: phase6HPTieBand, MantleTieBand: phase6MantleTieBand,
		LifeAbsTieBand: phase6LifeAbsTieBand, ApproachTieBand: phase6ApproachTieBand,
		// [FIX_FRESHNESS_SINGLE_SOURCE 2026-09-04] Một nguồn duy nhất cho chính
		// sách tươi mới. Trước đây có HAI tầng: DefaultTargetFreshnessPolicy đặt
		// bảy hạn = 0 (không hết hạn), rồi phase6TargetFreshness nâng chúng lên
		// `window` và khối LeaderMemory dưới đây nâng thêm lần nữa — nên hạn thật
		// chạy không phải hạn nào ai đọc trong mã cũng thấy.
		//
		// Khối LeaderMemory cũ (`maxDuration(input.Freshness.LeaderPositionMaxAge,
		// b.config.LeaderMemory)`) cũng bị xoá cùng lý do: nó viết ra để CHỈ NỚI,
		// nhưng khi sàn đã là 0 = không hết hạn thì nó chỉ còn tác dụng SIẾT về
		// 45 giây. LeaderMemory vẫn giữ nguyên vai trò cũ ở follow.go và
		// visibleTeamLeader — chỉ riêng cổng chọn mục tiêu là không hỏi nó nữa.
		Freshness: gscombat.DefaultTargetFreshnessPolicy(), ResolveHostility: phase6CurrentCampHostility,
		Workspace: &b.phase6TargetWork,
	}
	fullSyncGuaranteed := entities == nil
	if entities == nil {
		candidateLimit := input.CandidateCap
		if candidateLimit <= 0 {
			candidateLimit = gscombat.DefaultTargetCandidateCap
		}
		// VÒNG QUÉT VÙNG PHẢI LẤY CẢ NGƯỜI CHƠI KHI ĐANG BỊ ĐÁNH.
		//
		// Trên tuyến luyện cấp, NPCOnlyTargeting hạ kind thứ hai xuống 0, tức
		// vòng quét chỉ trả về QUÁI. Mọi ngoại lệ đánh trả phía sau
		// (ForceHostile, KindAllowed, LeaderLockNpcID trong
		// phase6TargetSelectionInputWithHold) đều thao tác trên danh sách ứng
		// viên này — mà kẻ tấn công chưa bao giờ có mặt trong đó, nên không
		// ngoại lệ nào có gì để mở.
		//
		// Đo trên log 01/09/2026: 8 lượt SELF_DEFENSE_RETALIATION_STARTED, 8
		// lượt self_defense_retaliation_engaged, chế độ PK đã đổi thành công —
		// nhưng `target_npc_id=<kẻ tấn công>` xuất hiện ĐÚNG 0 lần trong toàn
		// bộ log, và mục tiêu của các bot bị đánh vẫn là quái 6058..6077.
		// Đây là "cả team TâyĐộc bị giết mà không đánh lại tí nào".
		//
		// Vẫn là CÙNG một vòng quét theo vùng, cùng bán kính, cùng các cổng
		// tươi mới — chỉ thôi giấu người chơi khỏi nó. Lưới "trên bãi chỉ đánh
		// quái" không hề nới: nó nằm ở nhánh NPCOnlyTargeting trong
		// phase6TargetSelectionInputWithHold, nơi mọi ứng viên Kind==1 vẫn bị
		// Denied trừ đúng kẻ vừa đánh mình.
		secondKind := uint8(1)
		if b.training != nil && b.training.NPCOnlyTargeting(now) &&
			!b.phase6PlayerTargetsAllowed(now) {
			secondKind = 0
		}
		// QUÉT QUANH CHÍNH MÌNH, bán kính bằng tầm với thật của nhân vật.
		//
		// Bản cũ quét quanh ĐỘI TRƯỞNG với bán kính dây xích. Đó là quét sai chỗ:
		// validTargetCandidate chặn mọi ứng viên xa quá `SafeCastMax +
		// ApproachBudget` tính TỪ NHÂN VẬT, nên tập ứng viên hợp lệ luôn nằm gọn
		// trong đĩa quanh chính nó. Quét quanh đội trưởng chỉ có thể LÀM MẤT ứng
		// viên hợp lệ — đúng những con quái đứng sát bên mà đội trưởng đã đi xa —
		// chứ không bao giờ thêm được con nào.
		//
		// Hai hệ quả người vận hành thấy được: "phạm vi đánh quái quá hẹp" (mục 7)
		// và "quái chết xong spon lại không tự đánh nữa" (mục 7) — con hồi sinh
		// mọc lên cạnh nhân vật, nhưng khi đó đội trưởng đã dạt đi và cả lớp quái
		// ở rìa biến mất khỏi danh sách. Đo trên log 26/08/2026:
		// 200/872 dòng PK_IDLE_NO_TARGET mang block_reason=rotation_target_unavailable.
		//
		// Dây xích quanh đội trưởng KHÔNG mất đi: nó vẫn là cổng trong
		// validTargetCandidate, chỉ là không còn kiêm luôn việc giới hạn tầm nhìn.
		scanRadius := castRange + approachBudget
		if scanRadius < input.HardLeashRadius {
			scanRadius = input.HardLeashRadius
		}
		// [FIX_COMBAT_SCAN_CAP 2026-09-08] Một lần quét, vẫn giữ giới hạn 64:
		// bỏ TRƯỚC HEAP đúng những thứ mà tầng dưới đã loại VÔ ĐIỀU KIỆN, để
		// chỗ trong tập hữu hạn không bị xác chết chiếm.
		//
		// [FIX_SCAN_PREFILTER_SAFE 2026-09-08] BỘ LỌC QUÉT KHÔNG ĐƯỢC BIẾT
		// NHIỀU HƠN TẦNG CHỌN MỤC TIÊU.
		//
		// Bản 2026-09-08 trước đó loại ở đây cả (a) người chơi chưa biết/không
		// bật FightMode và (b) mọi thực thể không có quan hệ camp địch. Cả hai
		// đều SAI so với tầng dưới:
		//
		//   - validTargetCandidate bỏ QUA phép thử camp cho ứng viên
		//     ForceHostile (target_selection.go:792) — đó chính là kẻ đang ra
		//     tay đánh mình. Lọc nó ở vòng quét thì cả chính sách tự vệ lẫn
		//     phản đòn không còn gì để mở, đúng lỗi "cả team bị giết mà không
		//     đánh lại" đã đo ngày 01/09/2026 và ghi ngay khối chú thích trên.
		//   - fnEnemy của client (knpcrelation.cpp:275-470) KHÔNG hỏi FightMode
		//     ở bất kỳ nhánh nào; cờ quyết định là PK flag, camp, tổ chức,
		//     protected và IsFreshPlayer. Thêm điều kiện FightMode ở đây là
		//     dựng một cổng không có trong engine.
		//
		// Đo trên log 2026-09-07: trong tệp 005 (luyện công) chỉ 54,69% người
		// chơi quanh bot có FightMode ĐƯỢC BIẾT, và slot n*_fight=-1 chiếm
		// 48,98%. Lọc theo cờ đó là tự bịt mắt trên một nửa số người.
		//
		// Chỉ giữ lại ba vế mà tầng dưới cũng loại vô điều kiện, kể cả với
		// ForceHostile: đã chết, đang được bảo vệ, và đang trong sổ cấm (sổ cấm
		// đi tiếp thành ExcludedNpcIDs, bị gạch ở nhánh tally.Identity).
		battlefield := b.world.MapTemplateID() == tongKimBattleMapID
		accept := func(entity gsworld.Entity) bool {
			if entity.Dead || entity.Protected {
				return false
			}
			if until, banned := b.phase6Banned[entity.ID]; banned && now.Before(until) {
				return false
			}
			return true
		}
		entities = b.world.NearbyEntitiesByKindPairInto(gsworld.NearbyEntityQuery{
			Anchor: gsworld.Position{X: self.Position.X, Y: self.Position.Y}, Radius: scanRadius,
			Limit: candidateLimit, Generation: generation, RequireFullSync: true,
			ExcludeIDs: memberNpcIDs,
			Accept:     accept, PreferKind: battlefield, PreferredKind: 1,
		}, 0, secondKind, b.phase6EntityScratch[:0])
		b.phase6EntityScratch = entities
	}
	candidates := b.phase6TargetScratch[:0]
	if cap(candidates) < len(entities) {
		candidates = make([]gscombat.TargetCandidate, 0, len(entities))
	}
	for _, entity := range entities {
		fullIdentity := fullSyncGuaranteed || b.world.HasFullNpc(entity.ID)
		candidates = append(candidates,
			b.phase6TargetCandidateWithFullSync(snapshot, entity, fullIdentity))
	}
	b.phase6TargetScratch = candidates
	input.Candidates = candidates
	return input, true
}

func (b *Bot) phase6TargetCandidate(snapshot ServerSnapshot, entity gsworld.Entity) gscombat.TargetCandidate {
	fullIdentity := b.world.HasFullNpc(entity.ID)
	return b.phase6TargetCandidateWithFullSync(snapshot, entity, fullIdentity)
}

func (b *Bot) phase6TargetCandidateWithFullSync(snapshot ServerSnapshot, entity gsworld.Entity,
	fullIdentity bool) gscombat.TargetCandidate {
	generation := snapshot.Character.CombatGeneration
	fullMeta := phase6ObservationMeta(fullIdentity, entity.FullSyncRevision, entity.Generation, entity.LastFullSyncAt)
	vitalsMeta := phase6ObservationMeta(entity.HasVitals, entity.VitalsRevision, entity.Generation, entity.VitalsObservedAt)
	kindAllowed := fullIdentity && (entity.Kind == 0 || entity.Kind == 1)
	attackableKnown := fullIdentity && entity.HasVitals && entity.MaxLife > 0
	attackableRevision := entity.VitalsRevision
	attackableObservedAt := entity.VitalsObservedAt
	attackable := attackableKnown
	if entity.Kind == 1 {
		attackableKnown = attackableKnown && entity.HasFightMode
		attackable = attackableKnown && entity.FightMode
		if entity.FightModeRevision != 0 &&
			(attackableRevision == 0 || entity.FightModeRevision < attackableRevision) {
			attackableRevision = entity.FightModeRevision
		}
		if !entity.FightModeObservedAt.IsZero() &&
			(attackableObservedAt.IsZero() || entity.FightModeObservedAt.Before(attackableObservedAt)) {
			attackableObservedAt = entity.FightModeObservedAt
		}
	}
	return gscombat.TargetCandidate{
		NpcID: entity.ID, PlayerID: entity.PlayerID, Kind: entity.Kind,
		MapID: snapshot.Character.MapID, SubWorldID: snapshot.Character.SubWorldID,
		KindAllowed: kindAllowed, TemplateID: entity.TemplateID,
		Position: gscombat.PositionObservation{
			X: entity.Position.X, Y: entity.Position.Y,
			Meta: phase6ObservationMeta(entity.PositionRevision != 0, entity.PositionRevision,
				entity.Generation, entity.PositionObservedAt),
		},
		CurrentCamp: gscombat.Uint8Observation{Value: entity.CurrentCamp,
			Meta: phase6ObservationMeta(entity.HasCurrentCamp, entity.CurrentCampRevision,
				entity.Generation, entity.CurrentCampObservedAt)},
		Dead:      gscombat.BoolObservation{Value: entity.Dead, Meta: vitalsMeta},
		Protected: gscombat.BoolObservation{Value: entity.Protected, Meta: fullMeta},
		Attackable: gscombat.BoolObservation{
			Value: attackable,
			Meta: phase6ObservationMeta(attackableKnown, attackableRevision,
				entity.Generation, attackableObservedAt),
		},
		Vitals: gscombat.VitalsObservation{
			LifePermille: entity.LifePermille, CurrentLife: entity.CurrentLife, MaxLife: entity.MaxLife,
			AbsoluteLifeKnown: entity.HasVitals && entity.MaxLife > 0, Meta: vitalsMeta,
		},
		MantleRank:     gscombat.Uint16Observation{Meta: phase6ObservationMeta(false, 0, generation, time.Time{})},
		MatchupRank:    gscombat.Uint8Observation{Meta: phase6ObservationMeta(false, 0, generation, time.Time{})},
		PlayerRelation: phase6PlayerRelationObservation(entity),
	}
}

// phase6SelfPlayerRelationObservation là bản dành cho CHÍNH bot: giống bản
// chung, nhưng cấp lấy từ ảnh chụp nhân vật vì đó là nguồn chắc chắn nhất.
func phase6SelfPlayerRelationObservation(entity gsworld.Entity,
	snapshot ServerSnapshot) gscombat.PlayerRelationObservation {

	observation := phase6PlayerRelationObservation(entity)
	if snapshot.Character.IdentityKnown && snapshot.Character.Level > 0 {
		observation.Level = snapshot.Character.Level
		observation.LevelKnown = true
	}
	return observation
}

func phase6PlayerRelationObservation(entity gsworld.Entity) gscombat.PlayerRelationObservation {
	return gscombat.PlayerRelationObservation{
		FilterOrganization: entity.SyncBits&2 != 0,
		PKMode:             entity.PKMode,
		Protected:          entity.Protected,
		ProtectedKnown:     entity.HasVitals,
		KinID:              entity.KinID, TongID: entity.TongID, UnionID: entity.UnionID,
		Level:            entity.Level,
		LevelKnown:       entity.Level > 0,
		CurrentCamp:      entity.CurrentCamp,
		CurrentCampKnown: entity.HasCurrentCamp,
		Meta: phase6ObservationMeta(entity.HasPlayerSync && entity.HasPKMode,
			entity.PlayerSyncRevision, entity.Generation, entity.PlayerSyncObservedAt),
	}
}

func phase6ObservationMeta(known bool, revision, generation uint64, observedAt time.Time) gscombat.ObservationMeta {
	return gscombat.ObservationMeta{
		Known: known, Revision: revision, Generation: generation, ObservedAt: observedAt,
	}
}

// Bảng doanh trại của engine, nguyên văn NPCCAMP trong
// old_src/gameworld/include/api/gamedatadef.h:495-505. Giữ ở mức gói để cổng
// quan hệ địch và đường lấp doanh trại của nhiệm vụ dùng CHUNG một sự thật.
const (
	phase6CampBegin   = uint8(0) // camp_begin  — chưa gia nhập doanh trại nào
	phase6CampJustice = uint8(1) // camp_justice — phe Tống trong Tống Kim
	phase6CampEvil    = uint8(2) // camp_evil    — phe Kim trong Tống Kim
	phase6CampFree    = uint8(4) // camp_free    — đang bật Đồ Sát
	phase6CampAnimal  = uint8(5) // camp_animal  — dã thú
	phase6CampEvent   = uint8(6) // camp_event   — doanh trại sự kiện/GM
)

// [FIX_TK_CAMP_AUTHORITATIVE 2026-09-04] phase6SelfCurrentCampObservation trả
// doanh trại HIỆN TẠI CỦA CHÍNH BOT cho cổng quan hệ địch.
//
// VÌ SAO KHÔNG ĐỌC THẲNG entity của chính mình được:
//
// `self.CurrentCamp` chỉ học được từ gói đồng bộ npc, mà server rải vòng tròn
// mỗi khung hình MỘT npc cho mỗi region. Trên chiến trường Tống Kim với 300
// người trong vài region, vòng đó rất chậm, và entity của CHÍNH bot thường
// không bao giờ tới (xem ghi chú "PlayerID của chính bot có thể bằng 0"). Khi
// thiếu, giá trị đọc ra là 0 = camp_begin.
//
// camp_begin KHÔNG phải "chưa biết" đối với bảng quan hệ — nó là một doanh trại
// THẬT, và luật số 3 của KNpcRelation nói camp_begin ở một trong hai bên nghĩa
// là ĐỒNG MINH:
//
//	knpcrelation.cpp:285 + phase6CurrentCampHostility luật 3
//
// Hậu quả đo được trên log 04/09/2026, cửa sổ trận ACTIVE 21:00–21:03 trên map
// 1638: reject_hostility = 5.687 trên tổng ~10.4k lượt gạch ứng viên — lớn hơn
// mọi ô khác cộng lại. Không có mục tiêu nào sống sót qua cổng này, nên
// phase6RotationHaltPlan không bao giờ READY, nên phase6StopApproachWithinCastRange
// trả inRange=false, nên cổng ra đòn trả "movement_in_progress" /
// "self_not_stably_stationary" (745 + 217 + 163 dòng = 95% số lượt đứng nhìn).
// Đó chính là "bot vẫn đi xuyên qua nhau không đánh".
//
// NGUỒN THẨM QUYỀN THAY THẾ, và vì sao nó ĐÚNG BẰNG con số server đặt:
//
//	mission/mission.lua:277-283  OnJoin -> pPlayer.SetCurCamp(tbCamp[nGroupId])
//	                                      + DisableChangeCurCamp(1)
//	mission/battle/mission.lua:100  tbCamp = Battle.NPCCAMP_MAP
//	mission/battle/define.lua:52    Battle.NPCCAMP_MAP = {1, 2}
//	gamedatadef.h:496-504           camp_justice = 1, camp_evil = 2
//
// Tức: người vào phe Tống (nGroupId 1) được server đặt camp_justice = 1, phe
// Kim (nGroupId 2) được đặt camp_evil = 2 — ĐÚNG hai con số mà
// tongKimCampSong/tongKimCampJin đang mang. Và server CẤM đổi sau đó, nên giá
// trị này không thể lạc hậu trong suốt trận.
//
// Vì vậy: còn đứng trên bản đồ chiến trường và nhiệm vụ đã cho biết phe của
// mình thì phe đó là câu trả lời. Ảnh chụp vẫn được ưu tiên khi nó nói một
// doanh trại THẬT (khác camp_begin) — server mới là nguồn cuối cùng, đây chỉ
// là đường lấp lúc gói đồng bộ chưa tới.
func (b *Bot) phase6SelfCurrentCampObservation(self gsworld.Entity, generation uint64,
	now time.Time) gscombat.Uint8Observation {
	observed := gscombat.Uint8Observation{
		Value: self.CurrentCamp,
		Meta: phase6ObservationMeta(self.HasCurrentCamp, self.CurrentCampRevision,
			generation, self.CurrentCampObservedAt),
	}
	if observed.Meta.Known && observed.Value != phase6CampBegin {
		return observed
	}
	camp, ok := b.phase6MissionCurrentCamp()
	if !ok {
		return observed
	}
	return gscombat.Uint8Observation{
		Value: camp,
		Meta: gscombat.ObservationMeta{
			Known: true, Revision: self.CurrentCampRevision,
			Generation: generation, ObservedAt: now,
		},
	}
}

// phase6MissionCurrentCamp trả doanh trại mà NHIỆM VỤ đang chạy đã gán cho bot,
// và chỉ trả khi bot còn đứng trên đúng bản đồ của nhiệm vụ đó.
//
// Chốt bản đồ là bắt buộc: rời chiến trường thì server gọi OnLeave, khôi phục
// doanh trại cũ và cho phép đổi lại (mission/mission.lua:509), nên giữ con số
// của trận sau khi đã ra ngoài là mang một sự thật đã hết hạn đi đánh người.
func (b *Bot) phase6MissionCurrentCamp() (uint8, bool) {
	if b == nil || b.tongKim == nil || b.world == nil {
		return 0, false
	}
	if b.world.MapTemplateID() != tongKimBattleMapID {
		return 0, false
	}
	camp := b.tongKim.authoritativeCamp()
	if camp != tongKimCampSong && camp != tongKimCampJin {
		return 0, false
	}
	return camp, true
}

// phase6CurrentCampHostility chép đúng KNpcRelation::GenOneRelation của server
// (old_src/gameworld/coregroup/logic/knpcrelation.cpp:841). Đây là hàm quyết
// định MÀU THANH MÁU trên giao diện và quyết định Ctrl+F có đánh được hay
// không, nên bot phải trả lời y hệt nó.
//
// Thứ tự các luật là một phần của câu trả lời, không được đảo:
//
//  1. camp_event ở một trong hai bên  -> không có quan hệ chiến đấu
//  2. camp_begin gặp camp_animal       -> địch
//  3. camp_begin ở một trong hai bên   -> đồng minh
//  4. camp_free ở một trong hai bên    -> ĐỊCH
//  5. cùng camp                        -> đồng minh
//  6. khác camp                        -> địch
//
// Bản cũ thiếu hẳn luật 4, và đặt luật 5 lên trước. Hậu quả: hai người chơi CÙNG
// bật Đồ Sát đều mang camp_free (=4), tức "cùng camp", nên bot kết luận là ĐỒNG
// MINH và không bao giờ đánh trả. Đó đúng là hiện tượng vận hành báo:
// "PK Admin và các nhân vật trên bãi train cùng là Đồ Sát mà không thấy nó đánh
// lại", và "bật PK thì thấy thanh máu đối thủ đổi màu" — camp_free tô đỏ ở
// knpc.cpp:5791.
//
// camp_free chỉ được gán ở đúng một chỗ trong toàn bộ server —
// kplayerpk.cpp:439, module PK của người chơi — nên nó luôn hàm ý "người chơi
// đang bật PK". Vì thế điều kiện "cả hai đều là người chơi" của luật 4 được
// thoả sẵn và không cần truyền thêm Kind vào đây.
func phase6CurrentCampHostility(leaderCurrentCamp, targetCurrentCamp uint8) (bool, bool) {
	const (
		campBegin   = phase6CampBegin
		campFree    = phase6CampFree
		campAnimal  = phase6CampAnimal
		campEvent   = phase6CampEvent
		campMaximum = campEvent
	)
	if leaderCurrentCamp > campMaximum || targetCurrentCamp > campMaximum {
		return false, false
	}
	if leaderCurrentCamp == campEvent || targetCurrentCamp == campEvent {
		return false, true
	}
	if leaderCurrentCamp == campBegin && targetCurrentCamp == campAnimal ||
		leaderCurrentCamp == campAnimal && targetCurrentCamp == campBegin {
		return true, true
	}
	if leaderCurrentCamp == campBegin || targetCurrentCamp == campBegin {
		return false, true
	}
	// Chỉ cần MỘT bên bật Đồ Sát là hai bên đánh nhau được — kể cả khi cùng
	// camp. Luật này phải đứng TRƯỚC phép so cùng camp bên dưới.
	if leaderCurrentCamp == campFree || targetCurrentCamp == campFree {
		return true, true
	}
	if leaderCurrentCamp == targetCurrentCamp {
		return false, true
	}
	return true, true
}

// requestSelfRevive gửi gói hồi sinh gốc của client cho chính nhân vật này.
//
// Đây là ĐƯỜNG HỒI SINH DUY NHẤT dùng được trên mọi bản đồ. Cầu nối ops chỉ có
// RALLY_REVIVE và nó từ chối mọi bản đồ ngoài chiến trường
// ("rally_map_not_allowed"), nên trước đây một nhân vật chết ở bãi luyện cấp
// hay giữa thành không có cách nào sống lại.
//
// Luôn dùng gscombat.ReviveRemote (KE_PLAYER_REVIVE_TYPE = 0). Server xử lý nó
// bằng KPlayer::Revive(0): lấy m_sDeathRevivalPos rồi ChangeWorld tới đó và
// hoàn máu/nội/thể lực. Điểm đó do script bản đồ đặt, nên cùng một gói cho ra
// đúng hành vi ở cả hai nơi — VỀ THÀNH trên bản đồ thường, và về HẬU DOANH trên
// chiến trường Tống Kim, đúng luật của chính hoạt động đó.
//
// Không dùng ReviveLocal: nó gọi script Player:OnLocalRevive, tức hồi sinh tại
// chỗ có giá phải trả và script có quyền từ chối. Một hạm đội 300 nhân vật đập
// vào đường đó là vừa tốn tài nguyên nhân vật vừa sinh một chùm lệnh script.
func (b *Bot) requestSelfRevive(now time.Time, generation uint64, period string) TaskStepResult {
	if b == nil || b.send == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "revive_sender_unavailable"}
	}
	packet := gscombat.BuildRevive(gscombat.ReviveRemote)
	if packet == nil {
		return TaskStepResult{Status: TaskStatusFailedSafe, TriggerReason: "revive_packet_invalid"}
	}
	if err := b.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "revive_send_throttled",
				NextEligibleAt: now.Add(250 * time.Millisecond)}
		}
		b.log.Error("SELF_REVIVE_SEND_FAILED", "lifecycle_generation", generation,
			"attempt", b.reviveAttempts+1, "error", err.Error())
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: "revive_send_failed",
			BlockReason: err.Error(), NextEligibleAt: now.Add(phase6ReviveRetry)}
	}
	b.reviveSentAt = now
	b.reviveAttempts++
	b.log.Event("SELF_REVIVE_REQUESTED", "revive_type", uint8(gscombat.ReviveRemote),
		"lifecycle_generation", generation, "attempt", b.reviveAttempts,
		"period", period, "outbound", true)
	// PendingOperation là BẮT BUỘC với mọi WAITING_RECEIPT.
	//
	// normalizeTaskWaitInvariant (task_scheduler.go) ép thẳng sang FAILED_SAFE
	// khi thiếu — đo trên log 01/09/2026, s000006: SELF_REVIVE_REQUESTED lúc
	// 20:22:42.071 rồi READY -> FAILED_SAFE cùng mili giây đó, block_reason
	// waiting_receipt_missing_operation. Gói hồi sinh đã gửi xong nên lượt đó
	// không mất, nhưng tác vụ mất danh tính công việc đang chờ, và watchdog
	// không còn gì để canh nếu server im lặng.
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "self_revive_requested",
		BlockReason: "waiting_authoritative_revive", NextEligibleAt: now.Add(phase6ReviveRetry),
		PendingOperation: "revive:self_ack"}
}

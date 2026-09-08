package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	// Regroup wins over approach/cast. Aura maintenance stays ahead at 2250.
	phase6RegroupPriority = 2245
	phase6RegroupRadius   = 260
	// [FIX_REGROUP_SNAPSHOT_GIVEUP 2026-09-08] Quãng chờ ảnh chụp đội trưởng
	// khi cùng bản đồ mà không nhìn thấy. Vòng đồng bộ npc của server là
	// round-robin mỗi khung hình một npc mỗi region, đo được 13-15 giây cho một
	// vòng, nên 20 giây phủ được một vòng đầy đủ cộng dự phòng. Dài hơn nữa thì
	// không còn là "hụt đồng bộ" mà là "đội trưởng đã đi khỏi tầm".
	phase6RegroupBlindGrace = 20 * time.Second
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
	if b.tongKim != nil && b.tongKim.Active() {
		b.pkRegroupPending = false
		return taskNotApplicable("tong_kim_controller_owns_regroup")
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
	if b.rallyOwnsMovement() || b.tongKim != nil && b.tongKim.Active() || b.baiHuTang != nil &&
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
	leaderID := snapshot.Organization.Team.LeaderID
	// DANH TÍNH CỦA CHÍNH MÌNH CÓ HAI NGUỒN, VÀ ĐỘI TRƯỞNG PHẢI NHẬN RA MÌNH.
	//
	// world.Self().PlayerID chỉ được đặt từ gói 78, mà server rải gói đó theo
	// vòng tròn mỗi khung hình một npc cho mỗi region, nên nó bằng 0 trong một
	// quãng dài — và trên bản đồ đông thì rất lâu. Sổ tổ đội biết PlayerID của
	// chính bot từ danh sách thành viên, tức một luồng gói khác và thường sớm
	// hơn; đó là TeamState.SelfPlayerID.
	//
	// Vì sao đây là lỗi chứ không phải chuyện nhỏ: ngay dưới, `self.PlayerID ==
	// leaderID` là nhánh nói "tôi LÀ mốc, không phải đi tập hợp". Với PlayerID
	// bằng 0 thì ĐỘI TRƯỞNG không nhận ra chính mình, rơi xuống nhánh chờ, và
	// phase6RegroupCombatBlockReason biến cái chờ đó thành lệnh CẤM ĐÁNH.
	//
	// Đo trên log 02/09/2026, PT003: đội trưởng TiêuPhong có 47/137 dòng
	// PK_IDLE mang block_reason=pk_regroup_pending:pk_regroup_self_unknown và
	// 0 dòng combat_mounted — nên nhánh xuống ngựa (chỉ mở khi lý do đúng bằng
	// "combat_mounted") KHÔNG BAO GIỜ chạy, và nó ngồi trên ngựa suốt phiên
	// (56/60 mẫu mounted=true) đúng như mục 3 mô tả. Toàn hạm đội có 249 dòng
	// cùng lý do trong riêng cửa sổ Tống Kim.
	selfPlayerID := uint32(0)
	if selfKnown {
		selfPlayerID = self.PlayerID
	}
	if selfPlayerID == 0 {
		selfPlayerID = b.team.SelfPlayerID()
	}
	if !selfKnown || selfPlayerID == 0 {
		// KHÔNG BIẾT MÌNH LÀ AI THÌ KHÔNG TÍNH ĐƯỢC ĐIỂM TẬP HỢP — VÀ MỘT VIỆC
		// KHÔNG LÀM ĐƯỢC THÌ KHÔNG ĐƯỢC QUYỀN PHỦ QUYẾT VIỆC KHÁC.
		//
		// Trả Wait ở đây là sai loại: Wait nghĩa là "đang trên đường tập hợp,
		// đừng đánh", còn tình huống này là "ảnh chụp chưa tới". Luật vận hành
		// đã chốt: cổng tập hợp là điều kiện của việc ĐI, không phải điều kiện
		// của việc ĐÁNH. Trả None để làn chiến đấu chạy bình thường; nhịp nào
		// danh tính về thì tập hợp lại tiếp tục đúng từ chỗ đang dở.
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_self_unknown"}
	}
	// ĐỘI TRƯỞNG LÀ MỐC, LUÔN LUÔN.
	//
	// Luật vận hành mới ở mục 3: đội trưởng chết thì cả đội chạy VỀ đội trưởng;
	// đội trưởng sống mà thành viên chết thì cả đội chạy LÊN đội trưởng rồi mới
	// pk. Cả hai vế đều lấy đội trưởng làm mốc, nên đội trưởng không bao giờ là
	// bên phải đi tìm đội — nó đứng yên và đội tới.
	//
	// Bản cũ làm ngược: đội trưởng vừa hồi sinh thì tự chạy tới thành viên còn
	// sống (pk_regroup_leader_to_team), còn thành viên thì "giữ nguyên vị trí"
	// khi đội trưởng chết (pk_regroup_leader_dead_hold). Hai vế đó kéo đội ra xa
	// nhau đúng lúc cần dồn lại.
	// So bằng selfPlayerID, không bằng self.PlayerID: đội trưởng phải nhận ra
	// mình kể cả khi ảnh chụp thế giới chưa gắn danh tính. Xem khối trên.
	if selfPlayerID == leaderID {
		if b.pkRegroupPending {
			b.pkRegroupPending = false
		}
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_leader_is_anchor"}
	}
	leader, visible := b.world.EntityByPlayerID(leaderID)
	if visible {
		// [FIX_REGROUP_SNAPSHOT_GIVEUP 2026-09-08] Nhìn thấy lại thì đồng hồ mù
		// đặt lại từ đầu, để một lần mất dấu sau đó vẫn được trọn quãng chờ.
		b.pkRegroupBlindSince = time.Time{}
	}
	leaderDown := visible &&
		(leader.Dead || leader.Reviving || leader.HasVitals && leader.CurrentLife == 0)
	if leaderDown && !b.pkRegroupPending {
		// Thành viên chỉ tự gắn cờ khi CHÍNH NÓ chết. Đội trưởng ngã xuống là sự
		// kiện của người khác, nên phải gắn cờ ở đây thì cả đội mới dồn về.
		b.pkRegroupPending = true
	}
	if !b.pkRegroupPending {
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_not_pending"}
	}
	if visible {
		if leaderDown {
			// Xác đội trưởng chính là điểm tập kết: hồi sinh tại chỗ thì cả đội
			// đã đứng sẵn quanh đó, hồi sinh ở thôn thì nhánh đổi map bên dưới
			// lo nốt.
			point := mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
			if phase6DistanceSquared(self.Position, leader.Position) <=
				uint64(phase6RegroupRadius*phase6RegroupRadius) {
				return phase6RegroupPlan{kind: phase6RegroupHold,
					reason: "pk_regroup_member_at_downed_leader"}
			}
			return phase6RegroupPlan{kind: phase6RegroupMove, mapID: b.world.MapTemplateID(),
				point: point, reason: "pk_regroup_member_to_downed_leader"}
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
		// [FIX_REGROUP_SNAPSHOT_GIVEUP 2026-09-08] CHỜ ẢNH CHỤP LÀ CÓ HẠN.
		//
		// Nhánh này nghĩa là "đội trưởng cùng bản đồ nhưng không nằm trong tầm
		// đồng bộ của mình". Trên bãi luyện đó là chuyện vài giây; trên chiến
		// trường Tống Kim thì đội trưởng chạy lên tuyến đầu và KHÔNG BAO GIỜ
		// quay lại tầm nhìn, nên Wait ở đây là án chung thân.
		//
		// Đo trên log 2026-09-07, cửa sổ 21:00-21:45 trên map 1638:
		//   272 nhân vật vào trận, 30 nhân vật có toạ độ KHÔNG ĐỔI MỘT ĐƠN VỊ
		//   suốt 45 phút (462/462 mẫu WORLD_ENEMY_SCAN trùng nhau), 0 lượt
		//   TONG_KIM_LANE_ADVANCE, và 715 dòng mang
		//   block_reason=pk_regroup_pending:pk_regroup_leader_snapshot_pending.
		//   Đội trưởng của cả 30 nhân vật đó ĐỀU di chuyển bình thường
		//   (Vegeta đứng yên delta=0 trong khi NgộKhôngR đi 16.504 đơn vị).
		//
		// Chính khối chú thích ở pk_regroup_self_unknown phía trên đã chốt luật
		// cho đúng lớp tình huống này: "Trả Wait ở đây là sai loại: Wait nghĩa
		// là 'đang trên đường tập hợp, đừng đánh', còn tình huống này là 'ảnh
		// chụp chưa tới'." Nhánh này cùng loại mà lại trả Wait.
		//
		// Nên: giữ Wait trong một quãng ngắn để một khoảng hụt đồng bộ thật sự
		// không phá đội hình, hết hạn thì NHẢ — làn tuyến/chiến đấu tự chạy,
		// và tập hợp sẽ bắt lại ngay nhịp nào đội trưởng vào lại tầm nhìn.
		if b.pkRegroupBlindSince.IsZero() {
			b.pkRegroupBlindSince = now
		}
		if now.Sub(b.pkRegroupBlindSince) < phase6RegroupBlindGrace {
			return phase6RegroupPlan{kind: phase6RegroupWait, reason: "pk_regroup_leader_snapshot_pending"}
		}
		return phase6RegroupPlan{kind: phase6RegroupNone, reason: "pk_regroup_leader_snapshot_gave_up"}
	}
	return phase6RegroupPlan{kind: phase6RegroupMove, mapID: mapID,
		reason: "pk_regroup_member_transport_to_leader_map"}
}

func (b *Bot) phase6RegroupSupported(now time.Time) bool {
	if b == nil || !b.pkTransportRestricted(now) || b.rallyOwnsMovement() {
		return false
	}
	if b.tongKim != nil && b.tongKim.Active() {
		return false
	}
	return b.baiHuTang == nil ||
		(!b.baiHuTang.TransportRestricted() && !b.baiHuTang.ownsActiveOccurrence())
}

// phase6RegroupCombatBlockReason is the hard PK formation gate. A visible
// enemy must not pull a revived/member bot away while it is returning to the
// team. Đội trưởng luôn là mốc, kể cả khi đã ngã xuống — xem phase6RegroupPlan.
func (b *Bot) phase6RegroupCombatBlockReason(snapshot ServerSnapshot, now time.Time) string {
	return b.phase6RegroupCombatBlockReasonAt(snapshot, now, false)
}

// [FIX_REGROUP_BLOCKS_CAST 2026-09-05] phase6RegroupCombatBlockReasonAt tách
// CẤM ĐI khỏi CẤM ĐÁNH.
//
// Cổng tập hợp đội hình sinh ra để không ai rời đội chạy đi đuổi địch. Đó là
// một điều kiện của việc ĐI. Nhưng nó đang được hỏi ở CẢ cổng ra đòn
// (phase6FreshCastBlockReason:374), nên một nhân vật ĐANG ĐỨNG YÊN, có địch
// trong tầm bắn, vẫn bị cấm nổ súng vì đồng đội chưa về đủ.
//
// Luật vận hành đã chốt và cũng là luật người chơi thật dùng: ĐỨNG TẠI VỊ TRÍ,
// CÓ ĐỊCH TRONG TẦM THÌ ĐÁNH. Đây đúng cùng một lập luận đã viết sẵn ở
// phase6CastContextBlockReason cho cổng tập hợp của tuyến luyện cấp — chỉ là
// cổng tập hợp của PK chưa được áp dụng.
//
// Số đo trên log 04/09/2026, cửa sổ trận Tống Kim 21:00-21:11: 351 dòng
// PK_IDLE_WITH_TARGET mang block_reason=pk_regroup_pending:
// pk_regroup_member_to_leader và 18 dòng pk_regroup_hold — tất cả là "thấy
// địch, không bắn, chạy về phía đội trưởng". HoắcĐô (ae97a334633a) mang đúng
// chuỗi đó lúc 21:03:39 và 21:03:45, ngay sau khi bị giết.
//
// stationary = nhân vật đã đứng tại chỗ (cổng ra đòn). Nhánh tiến vào vẫn hỏi
// stationary=false nên nó KHÔNG được rời đội hình đuổi theo ai — hành vi cũ
// giữ nguyên ở đúng chỗ nó có nghĩa.
func (b *Bot) phase6RegroupCombatBlockReasonAt(snapshot ServerSnapshot, now time.Time,
	stationary bool) string {
	if b == nil || !b.phase6RegroupSupported(now) {
		return ""
	}
	if stationary {
		return ""
	}
	plan := b.phase6RegroupPlan(snapshot, now)
	switch plan.kind {
	case phase6RegroupMove, phase6RegroupWait:
		return "pk_regroup_pending:" + plan.reason
	case phase6RegroupHold:
		// Đã đứng cạnh đội trưởng đang nằm xuống thì đánh tiếp, không chặn: cả
		// đội đã dồn lại xong, giữ chỗ đó chính là giữ điểm hồi sinh.
		if plan.reason == "pk_regroup_member_at_downed_leader" {
			return ""
		}
		return "pk_regroup_hold:" + plan.reason
	default:
		return ""
	}
}

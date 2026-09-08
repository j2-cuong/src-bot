package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// phase6ContextBlockReason là cổng dành cho việc DI CHUYỂN vào giao tranh
// (đuổi mục tiêu). Ở đó cổng tập hợp đội hình vẫn có nghĩa: không ai được bỏ
// đội hình chạy đi đuổi quái một mình.
func (b *Bot) phase6ContextBlockReason(snapshot ServerSnapshot, now time.Time) string {
	return b.phase6ContextBlockReasonAt(snapshot, now, false)
}

// phase6CastContextBlockReason là cổng dành cho việc RA ĐÒN của một nhân vật
// ĐANG ĐỨNG YÊN.
//
// Đứng yên rồi thì cổng tập hợp KHÔNG được áp dụng nữa, và đây là lý do:
//
// Trong PK, đội trưởng đứng nhìn team địch chờ đồng đội lên mới đánh thì chết
// trước khi đồng đội tới. Thành viên đã đứng ở điểm PK mà chờ đội trưởng thì
// team địch dọn sạch từng người một. Tệ hơn, hai vế chờ lẫn nhau: A chờ B tới
// đủ đội hình, B chờ A — không ai đánh, vĩnh viễn. Đó đúng là vòng lặp vô hạn
// đã đo được trên log 25/08/2026: 176 lượt tới bãi, 27 lượt vào được active,
// 0 gói COMBAT_CAST_SENT trong 22 phút.
//
// Luật đúng, và cũng là luật người chơi thật dùng: ĐỨNG TẠI VỊ TRÍ, CÓ ĐỊCH
// TRONG TẦM THÌ ĐÁNH. Tập hợp đội hình là điều kiện của việc ĐI, không phải
// của việc ĐÁNH.
//
// Chốt này an toàn vì nơi gọi nó — phase6FreshCastBlockReason — đã loại xong
// hai khả năng "đang đi" ngay phía trên: movement lease đang bị giữ, và mover
// còn bận. Tới được đây thì nhân vật chắc chắn đang đứng yên, nên cổng tập hợp
// ở đây chỉ có thể chặn nhầm chứ không bao giờ chặn đúng.
func (b *Bot) phase6CastContextBlockReason(snapshot ServerSnapshot, now time.Time) string {
	return b.phase6ContextBlockReasonAt(snapshot, now, true)
}

// phase6ContextBlockReasonAt closes the gap between the generic task adapters
// and the independently registered Phase 6 controllers. Lifecycle reducers
// remain live, but no fresh combat mutation may overlap a business context.
//
// stationary = nhân vật đã đứng tại chỗ; xem phase6CastContextBlockReason.
func (b *Bot) phase6ContextBlockReasonAt(snapshot ServerSnapshot, now time.Time,
	stationary bool) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.CombatShadow {
		return "combat_shadow_disabled"
	}
	if b.phase6SurvivalBlocksCombat(snapshot, now) {
		return "combat_survival_active"
	}
	if b.world != nil && baiHuTangHallMap(b.world.MapTemplateID()) {
		return "bhd_hall_no_combat"
	}
	if !stationary && b.world != nil && baiHuTangMap(b.world.MapTemplateID()) &&
		b.baiHuTang != nil && b.baiHuTang.partyRetreatRequested() {
		return "bhd_party_retreat_no_chase"
	}
	// Formation recovery is stronger than the activity-owner/visible-target
	// fast path: regroup movement must finish before normal PK casting resumes.
	// [FIX_REGROUP_BLOCKS_CAST 2026-09-05] stationary đi xuyên qua tới cổng tập
	// hợp PK, đúng như nó đã đi xuyên tới cổng tập hợp của tuyến luyện cấp ở
	// dưới. Nhánh RA ĐÒN của một nhân vật đứng yên không còn bị hoãn vì đồng
	// đội chưa về; nhánh TIẾN VÀO (stationary=false) vẫn bị cấm rời đội hình.
	if reason := b.phase6RegroupCombatBlockReasonAt(snapshot, now, stationary); reason != "" {
		return reason
	}
	// engaged = "việc đánh con này KHÔNG phải là rời đội hình".
	//
	// Hai trường hợp: nhân vật đã đứng tại chỗ (stationary — cổng tập hợp không
	// còn nghĩa gì), hoặc mục tiêu nằm SẴN trong dây xích quanh mốc đội hình.
	//
	// Vì sao phải thêm vế thứ hai: bản trước chỉ miễn cổng cho nhánh RA ĐÒN của
	// một nhân vật đứng yên. Nhưng một nhân vật ĐANG CƯỠI NGỰA trên route không
	// đánh được trên ngựa thì không bao giờ ra được đòn nào, nên vế miễn đó
	// không cứu nổi nó: nhánh thi triển trả "combat_mounted", còn nhánh tiến vào
	// — nơi DUY NHẤT gọi xuống ngựa — thì bị chính cổng tập hợp này park. Hai
	// bên khoá nhau và nhân vật đứng nhìn địch tới hết phiên.
	//
	// Đo trên log 26/08/2026: 844 dòng PK_IDLE_NO_TARGET, trong đó 705 mang
	// training_detail=training_admission_invalid:* — tức tuyến luyện cấp KHÔNG
	// cầm lái nhân vật mà vẫn cấm nó đánh. 181 dòng mang block_reason=
	// combat_mounted, và 34/35 dòng PK_IDLE_WITH_TARGET có mounted=true với
	// movement_owner rỗng: không ai giữ làn, không ai xuống ngựa, không ai đánh.
	//
	// Dây xích vẫn là cái phanh: phase6CombatTargetWithinLeaderLeash chặn mọi
	// mục tiêu ngoài vành quanh đội trưởng, nên "được đánh" không bao giờ biến
	// thành "được chạy lung tung".
	combatOwner := b.phase6PriorityCombatOwner(now)
	if b.trainingFollowInTransit(snapshot, now) {
		return "follow_leader_in_transit"
	}
	// ĐỘI TRƯỞNG ĐANG TRÊN ĐƯỜNG tới toạ độ luyện cấp thì không đánh, chấm hết.
	//
	// Đây là luật riêng của LUYỆN CẤP: đi train là phải chạy lên tới toạ độ rồi
	// mới bắt đầu đánh. Xem TrainingController.TravellingToSpot để biết vì sao
	// phải hỏi bằng vị trí chứ không hỏi bằng pha, và số liệu của TâyĐộc.
	//
	// Phải chặn ở TRƯỚC vế `engaged`: vế đó miễn cổng cho nhân vật đứng yên, mà
	// giữa hai chặng đường thì Mover rảnh nên nhân vật luôn "đứng yên" đúng vào
	// lúc bị hỏi.
	//
	// PK thì NGƯỢC LẠI và không được đụng tới: thấy địch là đánh ngay. Tống Kim,
	// world boss, rally và tự vệ đều nằm trong phase6PriorityCombatOwner, nên
	// chốt này không với tới chúng.
	if !combatOwner && !b.radarWhileMoving() && b.training != nil && b.training.TravellingToSpot(snapshot) {
		return "training_travel_to_spot"
	}
	// ĐI SĂN BOSS: chạy lên tới toạ độ boss xong mới đánh nhau.
	//
	// Chốt này KHÔNG được đặt sau `!combatOwner` như chốt luyện cấp ngay trên.
	// World boss CHÍNH LÀ một combatOwner (xem phase6PriorityCombatOwner), nên
	// đặt sau vế đó thì nó không bao giờ chạy — và đó đúng là lý do hạm đội dừng
	// lại đánh nhau ở cổng Hoàng Lăng Tây Hạ thay vì đi tới chỗ boss.
	//
	// `!stationary` là toàn bộ sự khác nhau giữa CẤM CHỦ ĐỘNG và CẤM ĐÁNH TRẢ.
	// Nhánh tiến vào (approach) hỏi bằng stationary=false nên bị chặn: không rời
	// tuyến để đuổi theo ai. Nhánh ra đòn hỏi bằng stationary=true nên vẫn mở:
	// đứng tại chỗ mà có địch trong tầm thì vẫn bắn. Giữa hai chặng đường Mover
	// rảnh, nhân vật đứng yên, và đó chính là lúc nó được phép đánh trả.
	if !b.radarWhileMoving() && b.worldBoss != nil && b.worldBoss.TravellingToBoss(snapshot) {
		return "world_boss_travel_to_spawn"
	}
	engaged := stationary || b.phase6InFormationCombatTarget(snapshot, now)
	// Tập hợp cho một hoạt động (rally bang hội) KHÔNG bao giờ được miễn: ở đó
	// cả bang phải hành quân theo đội hình, không ai được tạt ngang đánh quái.
	if b.rallyOwnsMovement() && !b.rallyCombatAdmissionOpen(now) {
		return "rally_gathering"
	}
	// Cổng tập hợp là luật của LUYỆN CẤP và PK thường. Một hoạt động đang chạy
	// — Tống Kim, world boss, hoặc rally đã mở — CHÍNH NÓ là chủ sở hữu chiến
	// đấu, và bắt nó chờ đội hình luyện cấp thì khoá chết cả chiến trường.
	//
	// Vì sao phải chốt ở đây: TrainingController.Enabled() chỉ xét CombatShadow,
	// CombatCast và TeamNumber — nó KHÔNG biết tới hoạt động nào, nên luôn true
	// kể cả giữa Tống Kim. Mà lúc đó evaluateAdmission gặp gate EVENT_ACTIVE
	// (Normal() false) nên admission hỏng, phase rời "active", CombatReady()
	// thành false, và phase6RawGatherBlockReason trả "training_gathering" vĩnh
	// viễn. Không có nhánh nào dưới đây mở lại được: 300–400 bot vào chiến
	// trường sẽ không ai thi triển nổi một chiêu.
	if !combatOwner && !engaged {
		if reason := b.phase6CombatGatherBlockReason(snapshot, now); reason != "" {
			return reason
		}
	}
	// A visible target may preempt progression only for solo combat, or after
	// the team's gather/rally gate has opened. Team PK must never pull members
	// out of formation merely because an enemy entered view.
	immediateTarget := b.phase6ImmediateCombatTargetAt(snapshot, now, engaged)
	combatOwner = combatOwner || immediateTarget
	if !combatOwner && !engaged {
		if reason := b.downstreamProfileBlockReason(now); reason != "" {
			return reason
		}
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && !(combatOwner && state.Owner == ContextEvent) {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	if combatOwner || engaged {
		// engaged: xem ghi chú ở đầu hàm. Đã đứng tại chỗ, hoặc mục tiêu đã nằm
		// trong dây xích đội hình, thì tuyến luyện cấp không còn quyền hoãn một
		// đòn đánh lại nữa — nó chỉ còn quyết định nhân vật đứng Ở ĐÂU.
		return ""
	}
	if b.training == nil {
		return "training_controller_unavailable"
	}
	// Cùng một thước đo với cổng tập hợp ở trên.
	//
	// Nếu ở trên đã kết luận "tuyến luyện cấp không cầm lái nhân vật này" thì
	// dưới đây không được phép kết luận ngược lại — đó đúng là kiểu hai thước
	// đo lệch nhau từng gây livelock: một bên bảo có việc, một bên bảo không
	// làm được, và tác vụ quay vòng mãi.
	if !b.training.OwnsCombatAdmission(snapshot) {
		return ""
	}
	if reason := b.training.AdmissionBlockReason(); reason != "" {
		return reason
	}
	if !b.training.CombatReady() {
		return "training_combat_not_admitted"
	}
	return ""
}

func (b *Bot) phase6ImmediateCombatTarget(snapshot ServerSnapshot, now time.Time) bool {
	return b.phase6ImmediateCombatTargetAt(snapshot, now, false)
}

// phase6ImmediateCombatTargetAt cho biết "có địch, và đánh được ngay".
//
// stationary phải đi xuyên qua tới đây, nếu không cái lỗ vẫn còn: với một nhân
// vật đang đứng yên, cổng tập hợp đã được bỏ qua ở trên, nhưng hàm này lại hỏi
// phase6RawGatherBlockReason một lần nữa và vẫn nhận về
// "training_phase_not_active:...". immediateTarget thành false, combatOwner
// thành false, và downstreamProfileBlockReason chặn tiếp bằng những lý do như
// organization_task_pending_team_invite — tức nhân vật vẫn đứng nhìn địch, chỉ
// là đổi tên thủ phạm.
//
// Đứng tại chỗ mà có mục tiêu hợp lệ thì CHÍNH NÓ là chủ sở hữu chiến đấu. Một
// lời mời tổ đội đang chờ không phải lý do để đứng chịu chết.
func (b *Bot) phase6ImmediateCombatTargetAt(snapshot ServerSnapshot, now time.Time,
	engaged bool) bool {
	if b == nil {
		return false
	}
	if !engaged && b.phase6RawGatherBlockReason(snapshot, now) != "" {
		return false
	}
	_, status, _ := b.phase6CombatCastPlan(snapshot, now)
	return status == TaskStatusReady
}

// phase6InFormationCombatTarget cho biết ĐANG CÓ mục tiêu và nó nằm TRONG dây
// xích quanh mốc đội hình.
//
// Đây là thước đo của câu hỏi "đánh con này có phải là rời đội hình không".
// Câu trả lời "không" thì mọi cổng tập hợp — của tuyến luyện cấp, của tổ đội —
// đều không có việc gì ở đây nữa: chúng sinh ra để giữ đội hình, mà đội hình
// đang không bị đe doạ.
//
// phase6RotationTarget có bộ nhớ đệm theo từng nhịp scheduler nên gọi ở đây
// không phát sinh thêm một vòng quét thực thể nào.
func (b *Bot) phase6InFormationCombatTarget(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil || b.world == nil {
		return false
	}
	target, found := b.phase6RotationTarget(snapshot, now)
	if !found || target.ID == 0 {
		return false
	}
	within, known := b.phase6CombatTargetWithinLeaderLeash(snapshot, now, target)
	return known && within
}

// phase6CombatGatherBlockReason is the hard formation gate for team PK. Solo
// PK remains immediate; a team first follows its leader and reaches its rally
// point, while members may keep fighting in place when the leader is dead.
func (b *Bot) phase6CombatGatherBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	return b.phase6RawGatherBlockReason(snapshot, now)
}

// phase6RawGatherBlockReason là cổng gốc, chưa có đáy.
func (b *Bot) phase6RawGatherBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b.rallyOwnsMovement() && !b.rallyCombatAdmissionOpen(now) {
		return "rally_gathering"
	}
	// OwnsCombatAdmission chứ không phải Enabled(): tuyến luyện cấp chỉ được
	// chặn chiến đấu khi CHÍNH NÓ đang cầm lái nhân vật. Xem
	// TrainingController.OwnsCombatAdmission.
	if b.training != nil && b.training.OwnsCombatAdmission(snapshot) && !b.training.CombatReady() {
		// Trả lý do CỤ THỂ, không phải cái tên gộp "training_gathering". Xem
		// TrainingController.CombatBlockDetail.
		if detail := b.training.CombatBlockDetail(); detail != "" {
			return detail
		}
		return "training_gathering"
	}
	if !snapshot.Organization.Team.InTeam {
		return ""
	}
	if b.rallyCombatAdmissionOpen(now) {
		return ""
	}
	if !b.phase6TeamGathered(snapshot) {
		return "team_gathering"
	}
	return ""
}

func (b *Bot) phase6TeamGathered(snapshot ServerSnapshot) bool {
	if b == nil || !snapshot.Organization.Team.InTeam || b.world == nil {
		return false
	}
	team := snapshot.Organization.Team
	if !team.Meta.Known || team.LeaderID == 0 || len(team.Members) == 0 ||
		snapshot.Character.SubWorldID == 0 {
		return false
	}
	self, known := b.world.Self()
	if !known {
		return false
	}
	// A dead leader does not stop the surviving members from defending their
	// current position. Once revived, the leader must regroup before attacking.
	leader, leaderKnown := b.world.EntityByPlayerID(team.LeaderID)
	if leaderKnown && leader.Dead && self.PlayerID != team.LeaderID {
		return true
	}
	const gatherRadius = int64(260)
	for _, member := range team.Members {
		if !member.Online {
			continue
		}
		// CHƯA BIẾT vị trí thì bỏ qua, không coi là đứng xa.
		//
		// GameServer đồng bộ npc round-robin mỗi khung hình một con, nên vị trí
		// của một đồng đội thường xuyên chưa về — nhất là ở region đông người,
		// đúng nơi cần đánh nhất. Coi "chưa biết" là "chưa tập hợp" biến cổng
		// này thành cổng không có đáy: nó đóng vì thiếu gói tin, mà thiếu gói
		// tin thì không có mốc thời gian nào mở nó ra.
		//
		// So SubWorldID (bản sao thật của map) chứ không so MapTemplateID vẫn
		// giữ nguyên — đó là chỗ đúng phải sửa, và nó không liên quan tới việc
		// xử lý thành viên chưa có dữ liệu.
		if member.PlayerID == 0 || !member.PositionKnown || member.MapID == 0 {
			continue
		}
		if int32(member.MapID) != snapshot.Character.SubWorldID {
			continue
		}
		dx := int64(member.Position.X) - int64(self.Position.X)
		dy := int64(member.Position.Y) - int64(self.Position.Y)
		if dx*dx+dy*dy > gatherRadius*gatherRadius {
			return false
		}
	}
	return true
}

// phase6PriorityCombatOwner marks PK modes whose visible target must preempt
// progression, training and movement work immediately.
func (b *Bot) phase6PriorityCombatOwner(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return true
	}
	if b.config.Phase7Enabled && b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.HasBinding && state.Gate == gsactivity.GateEventActive &&
			b.phase7ActivityEnabled(state.Binding.Activity) &&
			!phase7ShadowOnlyActivity(state.Binding.Activity) &&
			b.activityBindingReadinessAccepted(state.Binding) {
			return true
		}
	}
	return b.rallyCombatAdmissionOpen(now)
}

// rallyCombatAdmissionOpen admits generic Phase 6 combat only after this role
// accepted the current rally generation and its guild left the staging phase.
// Reaching the PK map alone is not evidence that the role may fight.
func (b *Bot) rallyCombatAdmissionOpen(now time.Time) bool {
	if b == nil || !b.config.CombatShadow || !b.config.CombatCast || b.world == nil {
		return false
	}
	if b.snapshots == nil {
		return false
	}
	snapshot := b.snapshots.Capture(b, now, b.generation)
	guild := snapshot.Organization.Tong.Name
	if guild == "" {
		return false
	}
	rally := ProcessRally().Snapshot(guild)
	if !rally.Active || rally.Generation == 0 || b.world.MapTemplateID() != rally.MapID ||
		b.rallyAcceptedGeneration != rally.Generation ||
		b.rallySkippedGeneration == rally.Generation ||
		!processRallyDecisionAccepted(b.role, rally.Generation) {
		return false
	}
	if !rally.GuildKnown || rally.GuildPhase != rallyPhaseAdvancing {
		return false
	}
	if b.rallyRegrouped && !b.rallyRecovering {
		return true
	}
	return b.rallyNear(RallyEngageSpot(guild, b.config.TeamPosition))
}

func (b *Bot) activityBindingReadinessAccepted(binding gsactivity.RunBinding) bool {
	if b == nil || binding.Validate() != nil {
		return false
	}
	window, selected := b.selectedActivityWindow(binding.Activity)
	return selected && window.OccurrenceID == binding.OccurrenceID &&
		b.activityOccurrenceAccepted(window)
}

// downstreamProfileBlockReason is shared by PK and non-training combat entry.
// It keeps every FSM registered while the earlier authoritative stages finish.
func (b *Bot) downstreamProfileBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if b.onboardingProgressionBlocked() {
		return "onboarding_active"
	}
	if b.training != nil && b.training.Enabled() {
		if settled, taskID := b.training.onboardingSettled(); !settled {
			return "onboarding_pending_" + string(taskID)
		}
		if settled, taskID := b.training.profileWorkSettled(); !settled {
			return "profile_task_pending_" + string(taskID)
		}
	}
	if b.planner != nil && (b.planner.Blocking() || b.planner.MandatoryPending(now)) {
		return "mandatory_skill_planner_pending"
	}
	if b.organizer != nil {
		if !b.organizer.MembershipKnown() {
			return "organization_membership_unknown"
		}
		// Hảo hữu không nằm trên đường chặn. Xem organizationTaskBlocksProgress.
		if pending, reason := b.organizer.TaskPending(now); pending &&
			organizationTaskBlocksProgress(reason) {
			return "organization_task_pending_" + reason
		}
	}
	return ""
}

// phase6SelfBuffBlockReason là cổng dành cho các tác vụ TỰ buff (aura, self
// buff). Khác với đánh quái, aura là kỹ năng tự thi triển lên bản thân: cộng
// xong điểm kỹ năng là bật được, không cần đội hình và không cần đứng trong
// tuyến train. Vì vậy nó KHÔNG đi qua TrainingController.AdmissionBlockReason -
// dùng chung cổng với combat khiến aura thừa hưởng điều kiện "đủ đội hình" của
// train và bị PARK vĩnh viễn dù nhân vật đã đủ điều kiện bật aura.
//
// Điều kiện thật sự của aura nằm ngay trong reconcilePhase6Aura: biết môn
// phái/hệ phái, còn sống, snapshot kỹ năng hợp lệ, có rule aura cho tuyến, và
// phase6BuffSkillLevel > 0 (tức là đã cộng điểm cho kỹ năng đó).
func (b *Bot) phase6SelfBuffBlockReason(now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	if !b.config.CombatShadow || !b.config.CombatBuff {
		return "combat_buff_disabled"
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return ""
	}
	// Cùng lý do với progressionAuraBlockReason: buff bản thân/lan đội là trạng
	// thái nền, mất là phải bật lại, kể cả khi đang ở trong phòng Mật Thất.
	// Chỉ nhường các giao dịch vật phẩm dạng hộp thoại.
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && runtimeContextBlocksSelfBuff(state.Owner) {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

func (b *Bot) progressionAuraBlockReason(_ time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	// AURA_ENSURE only changes the active aura id on the GameServer. It does not
	// open a dialog or mutate inventory, so profile work must never postpone it.
	return ""
}

// runtimeContextBlocksSelfBuff keeps ordinary self/team buffs out of item
// dialogs. Server-side aura selection does not need this gate.
func runtimeContextBlocksSelfBuff(owner RuntimeContextOwner) bool {
	switch owner {
	case ContextForge, ContextPrestige, ContextBuyback:
		return true
	default:
		return false
	}
}

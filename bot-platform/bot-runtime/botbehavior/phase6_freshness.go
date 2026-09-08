package botbehavior

import (
	"time"
)

// Chính sách tươi mới của việc chọn mục tiêu phải bám theo nhịp thật của
// GameServer, không phải một hằng số đoán trước.
//
// GameServer đồng bộ npc theo vòng round-robin: KRegion::Activate duyệt danh
// sách npc của region mỗi khung hình nhưng chỉ gọi KNpc::NormalSync cho ĐÚNG
// MỘT con, rồi cuộn bộ đếm ở `NodeCount * 2`. GAME_FPS = 18, nên một npc —
// KỂ CẢ CHÍNH BOT — chỉ được làm mới vị trí, byDoing, wDx/wDy và máu mỗi
// `NodeCount / 9` giây. Region bãi luyện có vài chục con quái, tức nhịp thật
// nằm quanh 5–10 giây.
//
// gscombat.DefaultTargetFreshnessPolicy đặt PositionMaxAge và LifeMaxAge ở 2
// giây, tức chặt hơn nhịp của server nhiều lần. Hậu quả đo được trên bãi:
// validTargetCandidate gạch gần hết ứng viên vì "quá hạn", và validSelectionInput
// gạch luôn cả ảnh chụp vị trí của bản thân bot — SelectTarget trả về không có
// mục tiêu trong khi quái đứng ngay cạnh. Đó chính là "chạy tới toạ độ rồi đứng
// im" và "đứng nhìn mục tiêu chục giây sau mới đánh".
//
// Nới bằng con số ĐO ĐƯỢC chứ không bằng một hằng số lớn hơn: nhịp phụ thuộc
// số npc trong region (đổi theo từng bãi) và FPS thực tế (tụt khi máy chủ quá
// tải). gsworld.World.SyncCadence đo trực tiếp khoảng cách giữa hai lần cùng
// một npc được đồng bộ.
const (
	// phase6AssumedSyncCadence dùng khi chưa gom đủ mẫu. Tương ứng một region
	// khoảng 54 npc ở 18 khung hình/giây.
	phase6AssumedSyncCadence = 6 * time.Second
	// phase6SyncWindowMargin bù cho trễ đường truyền và một nhịp khung hình bị
	// mất, để một gói tới muộn không làm hỏng cả vòng chọn mục tiêu.
	phase6SyncWindowMargin = time.Second
	// phase6SyncWindowCeiling là trần. Quá mốc này thì quan sát cũ tới mức
	// không còn là bằng chứng nữa, và đứng im còn hơn đánh vào chỗ trống.
	phase6SyncWindowCeiling = 30 * time.Second
)

// phase6SyncWindow là "chờ bao lâu thì gần như chắc chắn đã có gói mới".
//
// Hai lần nhịp: một vòng round-robin để tới lượt npc đó, cộng một vòng nữa cho
// trường hợp lượt vừa rồi rơi vào lúc bot đang xử lý gói khác.
func (b *Bot) phase6SyncWindow() time.Duration {
	cadence := time.Duration(0)
	if b != nil && b.world != nil {
		cadence = b.world.SyncCadence()
	}
	if cadence <= 0 {
		cadence = phase6AssumedSyncCadence
	}
	window := 2*cadence + phase6SyncWindowMargin
	if window > phase6SyncWindowCeiling {
		window = phase6SyncWindowCeiling
	}
	return window
}

// [FIX_FRESHNESS_SINGLE_SOURCE 2026-09-04] phase6TargetFreshness ĐÃ BỊ XOÁ.
//
// Nó là tầng thứ hai nói về cùng một sự thật với DefaultTargetFreshnessPolicy,
// và sau khi tầng thứ nhất đặt bảy hạn về 0 (= không hết hạn, đúng hành vi
// client) thì tầng thứ hai làm `maxDuration(0, window)` = window, tức DỰNG LẠI
// nguyên cái cổng tuổi vừa gỡ:
//
//	bãi đông (cadence ≈ 13 s ⇒ window ≈ 27 s): 27 s — y như trước, fix vô hiệu;
//	bãi vắng (cadence ≈ 1 s ⇒ window = 3 s):   3 s — CHẶT HƠN cả mức 6,667 s cũ.
//
// Đúng luật CLAUDE.md §5.2: một sự thật = một hàm. Chính sách tươi mới giờ chỉ
// có một nguồn duy nhất là gscombat.DefaultTargetFreshnessPolicy(), nơi đã ghi
// đầy đủ bằng chứng engine (kautoai.cpp:1045-1057 PlayerCanAttack không hỏi
// tuổi dữ liệu; kregion.h:23 MAX_SYNC_TIMES = 120 khung ĐÃ LÀ phép kiểm độ
// tươi vì quá hạn là npc bị xoá hẳn khỏi thế giới của client).
//
// phase6SyncWindow vẫn còn vì nhiều đường khác dùng nó (phase6_survival,
// phase6_rotation, forge_controller) — chỉ đường chọn mục tiêu là bỏ.

func maxDuration(left, right time.Duration) time.Duration {
	if left > right {
		return left
	}
	return right
}

// phase6SelfAtRest cho biết nhân vật ĐANG ĐỨNG IM.
//
// Không thể chỉ đọc ảnh chụp: byDoing và wDx/wDy của chính bot cũng đi theo
// vòng round-robin ở trên, nên sau khi chạy tới nơi thì ảnh chụp còn báo
// "do_run, wDx≠0" thêm vài giây nữa. phase6RotationPlan trả
// "self_not_stably_stationary" suốt quãng đó và không đòn nào được bắn — đúng
// triệu chứng đã thấy trên bãi luyện. Sau mỗi đòn cũng vậy: ảnh chụp đọng lại ở
// do_attack nên đòn kế tiếp bị hoãn cả một vòng nhịp.
//
// Client thật dự đoán y hệt: nó biết mình vừa dừng chân nên chuyển sang tư thế
// đứng ngay, không chờ gói đồng bộ kế tiếp. Bot có đúng cùng thông tin đó —
// Mover biết hành trình đã kết thúc và FSM thi triển biết không còn đòn nào
// đang chờ biên nhận.
//
// Server KHÔNG đòi nhân vật phải đứng yên mới cho thi triển: bảng
// KE_FIGHTSKILL_USEFAILED không có mã nào cho tư thế, và KNpcSkill::CanCastOutSkill
// chỉ xét mục tiêu, vũ khí, nội lực, hồi chiêu và trạng thái ngựa. Chốt "đứng
// yên" ở đây là quy ước của bot để không cắt ngang một hành trình đang chạy,
// nên đo bằng hiểu biết cục bộ mới đúng.
func (b *Bot) phase6SelfAtRest(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil {
		return false
	}
	// The local mover is an immediate observation. A server snapshot may still
	// describe the previous idle frame for several round-robin cycles, so never
	// let that stale fast path authorize a cast while a journey is in flight.
	if b.mover != nil && b.mover.Busy() {
		return false
	}
	if snapshot.Character.MovingKnown && !snapshot.Character.Moving &&
		snapshot.Character.DoingKnown && phase6DoingAtRest(snapshot.Character.Doing) {
		return true
	}
	// Dự đoán cục bộ chỉ dùng khi bot còn giữ được ảnh chụp của chính mình.
	if !snapshot.Character.PositionKnown || !snapshot.Character.LifeStateKnown ||
		snapshot.Character.LifeState != CharacterLifeAlive || b.lifecycleBlocked {
		return false
	}
	if b.mover == nil {
		return false
	}
	// Còn đòn đang chờ biên nhận thì nhân vật thật sự đang trong một động tác.
	return !b.phase6CombatAttemptPending()
}

// phase6ApproachOwnedMovement liệt kê những chủ làn di chuyển mà "đang đi" chỉ
// có nghĩa là ĐANG TIẾN VÀO MỘT MỤC TIÊU TRÊN CHÍNH MAP NÀY.
//
// Chỉ những chủ này mới được phép dừng chân giữa chừng để ra đòn. Một chuyến
// vượt map, một lần rút lui, hay một giao dịch vật phẩm thì không: dừng nó lại
// giữa đường là hỏng cả việc, và đòn đánh không phải lý do chính đáng để huỷ.
// phase6MovementHaltAllowed trả lời: chủ làn di chuyển hiện tại CÓ ĐƯỢC phép
// bị dừng giữa chừng để ra một đòn không.
//
// Trước đây câu hỏi này được trả lời bằng một bảng liệt kê bốn TaskID
// (COMBAT_APPROACH, FOLLOW_LEADER, TRAIN_REPEAT, TK_MOVE). Mọi chủ làn khác —
// tuyến luyện cấp TRAIN_MOVE_ROUTE, dọn quái TRAIN_CLEAR_MONSTERS, hành quân
// RALLY, tuyến săn boss, tuyến Bạch Hổ Đường, đường về nhà — đều rơi vào nhánh
// "không được phép", nên cổng ra đòn trả "movement_in_progress" và bot chạy
// xuyên qua mặt địch mà không đánh. Đúng hai hiện tượng vận hành báo: "bot hai
// bên chạy qua nhau không thấy đánh nhau" và "trên đường gặp địch cũng không
// đánh".
//
// Bảng liệt kê là sai về nguyên tắc: nó phải được sửa mỗi lần thêm một tác vụ
// biết đi, và cái giá của việc quên sửa là bot đứng nhìn. Hỏi TÍNH CHẤT thì
// đúng và tự bảo trì.
//
// Tính chất cần hỏi: chuyến đi này có phải một GIAO DỊCH mà dừng giữa chừng là
// hỏng không. Câu trả lời nằm sẵn trong định nghĩa tác vụ — một chuyến đi tới
// quầy NPC, tới thợ rèn, đi nhận đồ, đi báo danh đều phải giữ thêm LeaseItem
// hoặc LeaseDialog vì chúng kết thúc bằng một cuộc trao đổi với server. Một
// chuyến đi thuần tuý chỉ giữ LeaseMovement (và LeaseAction), và dừng nó lại
// một nhịp không hỏng gì: nhịp sau nó tự đi tiếp.
//
// Ba lớp an toàn còn lại không đổi: chuyến vượt bản đồ đang bay vẫn bị
// movementTransactionBlockReason chặn ngay sau chốt này, đường rút lui vẫn bị
// phase6SurvivalBlocksCombat chặn trước nó, và chỉ dừng khi kế hoạch chiêu đã
// READY với mục tiêu ĐÃ nằm trong tầm bắn thật.
func (b *Bot) phase6MovementHaltAllowed(owner TaskID) bool {
	if b == nil || b.scheduler == nil || owner == "" {
		return true
	}
	if b.scheduler.TaskRequiresLease(owner, LeaseItem) ||
		b.scheduler.TaskRequiresLease(owner, LeaseDialog) {
		return false
	}
	// [FIX_CAST_WHILE_PURSUING 2026-09-03] Một chuyến ĐUỔI/DẠO cùng bản đồ
	// KHÔNG phải giao dịch: dừng nó là hoàn thành nó, không phải cắt ngang nó.
	//
	// Chốt PendingOperation ngay dưới sinh ra để bảo vệ những chuyến kết thúc
	// bằng một cuộc trao đổi với server (Càn Khôn Phù, xa phu, quầy chế đồ).
	// Nhưng nó chặn luôn FUTURE_COMBAT_APPROACH — chuyến đi mà mục đích duy
	// nhất là đưa nhân vật vào tầm bắn của CHÍNH mục tiêu đang xét. Tới tầm rồi
	// mà vẫn cấm dừng chân thì cổng ra đòn trả "movement_in_progress" mãi, đúng
	// kiểu lối thoát tự phủ định điều kiện vào đã gặp nhiều lần trong mã này.
	//
	// Đo trên log 03/09/2026 (300 nhân vật, 20:24–20:47), PK_IDLE_WITH_TARGET
	// stage=fresh_fence có 3.512 dòng, trong đó:
	//   1.826 movement_in_progress
	//   1.130 movement_transaction:FUTURE_COMBAT_APPROACH:combat_approach
	//     357 movement_transaction:FUTURE_TRAIN_REPEAT:training_wander
	//      60 movement_transaction:FOLLOW_LEADER:follow
	// tức ~96% số lần "thấy địch mà không đánh" chỉ vì CHÂN ĐANG ĐI.
	//
	// Client gốc không có chốt nào như vậy: AutoAi::PlayerCanAttack
	// (kautoai.cpp:1045-1057) chỉ xét do_death/do_revive, m_dwID, InEyeshot và
	// quan hệ địch — không hỏi nhân vật có đang di chuyển không. Server cũng
	// không: KNpcSkill::CanCastOutSkill (knpcskill.cpp:466-560) xét mục tiêu,
	// vũ khí, hồi chiêu/nội lực, tầm; và bảng KE_FIGHTSKILL_USEFAILED
	// (kfightskillsetting.h:38-58) không có mã nào cho tư thế.
	if phase6PursuitMovementOwner(owner) {
		return true
	}
	// Và không bao giờ cắt ngang một GIAO DỊCH DI CHUYỂN đang bay.
	//
	// Chốt này vốn nằm ở phase6FreshCastBlockReason, NGAY SAU chỗ gọi hàm dừng
	// chân — tức nó chạy quá muộn: lúc nó nói "đừng đụng vào" thì mover.Stop đã
	// gọi rồi. Một cú dịch chuyển bị bỏ dở giữa chừng là nhân vật kẹt ở trạng
	// thái chờ biên nhận không bao giờ về.
	if state, known := b.scheduler.State(owner); known && state.PendingOperation != "" {
		return false
	}
	return true
}

// phase6PursuitMovementOwner cho biết chủ làn di chuyển là một chuyến ĐUỔI hoặc
// DẠO trong CÙNG một bản đồ — thứ sinh ra để đưa nhân vật tới chỗ đánh được.
//
// Đúng bốn chủ làn, và chỉ bốn:
//   - FUTURE_COMBAT_APPROACH: tiến vào chính mục tiêu đang xét.
//   - FUTURE_TRAIN_REPEAT:    dạo quanh bãi luyện tìm quái.
//   - FOLLOW_LEADER:          bám đội trưởng trong cùng bản đồ.
//   - FUTURE_TK_MOVE:         đi tuyến tiến quân Tống Kim trong cùng bản đồ.
//
// Dừng một trong bốn cái này tại thời điểm mục tiêu đã vào tầm KHÔNG mất gì:
// nhịp sau chúng tự tính lại đích. Mọi chủ làn khác — Càn Khôn Phù, xa phu, về
// nhà, lò rèn, quầy chế đồ, báo danh — vẫn được chốt PendingOperation bảo vệ,
// vì cắt ngang chúng là hỏng cả giao dịch.
//
// [FIX_TK_LANE_ENGAGE 2026-09-05] FUTURE_TK_MOVE được thêm vào vì nó đúng
// TÍNH CHẤT đã mô tả ở phase6MovementHaltAllowed: một chuyến đi thuần tuý
// trong CÙNG một bản đồ, kết thúc bằng việc tới nơi chứ không bằng một cuộc
// trao đổi với server. Điểm tới kế tiếp do tongKimLaneWaypoint tính lại từ
// VỊ TRÍ ĐANG ĐỨNG mỗi nhịp, nên dừng giữa chừng không mất tiến độ nào.
//
// Vì sao bắt buộc: trong trận, tuyến này giữ làn gần như liên tục — 10.517
// trong 10.797 dòng PK_IDLE_WITH_TARGET của cửa sổ 21:00-21:11 ngày
// 04/09/2026 mang movement_owner=FUTURE_TK_MOVE. Không cho nó dừng thì
// phase6StopApproachWithinCastRange trả halted=false cho gần như mọi lượt
// giao tranh của cả chiến trường, và luật vận hành "trên đường chạy tới toạ độ
// kế tiếp, địch vào tầm là dừng lại đánh luôn" không bao giờ thực hiện được.
func phase6PursuitMovementOwner(owner TaskID) bool {
	switch owner {
	case TaskIDFutureCombatApproach, TaskIDFutureTrainRepeat, TaskIDFollowLeader,
		TaskIDFutureTKMove:
		return true
	}
	return false
}

// phase6StopApproachWithinCastRange trả lời đúng một câu: chân đang bận, nhưng
// mục tiêu ĐÃ nằm trong tầm bắn thật chưa? Nếu rồi thì dừng chân ngay tại đây
// và cho đòn đi.
//
// Vì sao chốt này phải nằm ở CỔNG RA ĐÒN chứ không chỉ ở nhánh tiến vào:
// stepPhase6CombatApproach đã có đúng luật này ("VÀO TỚI TẦM LÀ DỪNG CHÂN"),
// nhưng nó chỉ chạy khi scheduler phát lượt cho FUTURE_COMBAT_APPROACH. Giữa
// khoảnh khắc mục tiêu lọt vào tầm và lượt kế của nhánh tiến vào, cổng ra đòn
// vẫn trả "movement_in_progress" và không đòn nào được bắn. Hai thước đo cùng
// một sự thật mà trả lời ngược nhau — đúng công thức livelock đã gặp nhiều lần
// trong mã này.
//
// Đo trên log 30/08/2026 (300 nhân vật, 17:49–19:33): 5.334 dòng
// PK_IDLE_WITH_TARGET mang block_reason=movement_in_progress, và trong đó
// 2.293 dòng (42%) có distance_sq <= client_cast_range_mps^2 — tức mục tiêu ĐÃ
// ở trong tầm bắn mà bot vẫn không bắn. Phân vị khoảng cách của cả cụm:
// p10=263, p25=453, p50=534 MPS trên tầm chiêu 520. Đó chính là "quái ngay sát
// chân mà nó không đánh" và "suy nghĩ rất lâu mới ra chiêu".
//
// An toàn vì ba lớp: chỉ mở cho ba chủ làn ở phase6ApproachOwnedMovement (đều
// là tiến vào trong cùng một map), chỉ mở khi kế hoạch chiêu đã READY nên
// tầm bắn là tầm THẬT của chiêu sắp bắn, và dùng đúng phase6ClientCastRangeMPS
// như nhánh tiến vào nên hai bên không thể kết luận ngược nhau.
// [FIX_CAST_WHILE_MOVING 2026-09-04] Trả về HAI câu trả lời, không một:
//
//	halted  — vừa có dừng chân lại không;
//	inRange — mục tiêu đã nằm trong tầm bắn thật chưa.
//
// Trước đây hai câu này bị gộp làm một giá trị bool, nên "không dừng được chân"
// bị đọc thành "chưa được bắn". Client thì tách hẳn: KNpcAi::FollowPeople
// (knpcai.cpp:3661-3675) hỏi ĐÚNG MỘT câu — `nAttackDistance <=
// m_CurrentAttackRadius` — rồi SendCommand(do_skill) NGAY, không dừng chân,
// không đợi khung hình nào. Ngoài tầm thì ClientGotoNpc. Hết.
func (b *Bot) phase6StopApproachWithinCastRange(snapshot ServerSnapshot, now time.Time) (bool, bool) {
	if b == nil || b.mover == nil || b.scheduler == nil || !snapshot.Character.PositionKnown {
		return false, false
	}
	lease := b.scheduler.Leases().MovementLease
	// [FIX_CAST_WHILE_PURSUING 2026-09-03] Không có gì để dừng thì ra ngay,
	// TRƯỚC khi dựng kế hoạch chiêu.
	//
	// Hàm này nay chạy ở mọi lượt của cổng ra đòn chứ không chỉ khi chân đang
	// đi, nên phải giữ nguyên chi phí của trường hợp thường gặp nhất: chân rảnh
	// và không ai giữ làn. Nhân với 300 nhân vật × mỗi nhịp lập lịch thì một
	// vòng duyệt vòng chiêu thừa ở đây là rác cấp phát thấy rõ trên hồ sơ GC.
	if !lease.Held() && (b.mover == nil || !b.mover.FeetCommitted()) {
		return false, false
	}
	// Hỏi bằng phase6PlanHalt, KHÔNG bằng phase6CombatCastPlan.
	//
	// Đây là chỗ vòng khoá chết nằm suốt các lượt trước.
	// phase6CombatCastPlan đi qua phase6RotationCastPlan, mà hàm đó gọi
	// phase6SelfAtRest — hàm này trả false ngay khi mover.Busy(). Nghĩa là:
	// muốn dừng chân thì phải có kế hoạch chiêu READY, mà kế hoạch chiêu chỉ
	// READY khi chân đã dừng. Điều kiện thoát tự phủ định chính điều kiện vào,
	// nên nhánh này KHÔNG BAO GIỜ chạy được và cổng ra đòn cứ trả
	// "movement_in_progress" mãi.
	//
	// Đo trên log 30/08/2026 (300 nhân vật, 20:30–21:04): 8.575 dòng
	// PK_IDLE_WITH_TARGET, trong đó 4.916 dòng (57%) mang đúng
	// block_reason=movement_in_progress — nhiều dòng có
	// distance_sq < client_cast_range_mps², tức mục tiêu ĐÃ trong tầm bắn mà
	// không đòn nào đi. Ví dụ nguyên văn: distance_sq=195464
	// client_cast_range_mps=468 (468² = 219.024), movement_owner=FOLLOW_LEADER.
	// Đó là "quái sinh ra tại chân không thấy đánh" và "cả đội đứng nhìn".
	plan, status, _ := b.phase6EngagementIntent(snapshot, now)
	if status != TaskStatusReady || plan.Target.ID == 0 || plan.RangeMPS == 0 {
		return false, false
	}
	castRange := phase6ClientCastRangeMPS(plan.RangeMPS)
	if castRange == 0 {
		return false, false
	}
	if phase6DistanceSquared(snapshot.Character.Position, plan.Target.Position) >
		phase6DistanceSquaredLimit(castRange) {
		return false, false
	}
	// [FIX_CAST_WHILE_MOVING 2026-09-04] Từ đây mục tiêu ĐÃ trong tầm bắn thật.
	//
	// Chốt "chủ làn này có được phép dừng không" chuyển xuống ĐÂY, sau phép đo
	// tầm. Trước đây nó nằm trên và `return false` — mà cùng một giá trị false
	// đó lại được người gọi đọc thành "chưa được bắn", nên một chuyến không được
	// phép dừng (tuyến săn boss, tuyến Bạch Hổ Đường, hành quân) làm bot chạy
	// xuyên qua mặt địch trong tầm bắn mà không nổ một đòn.
	//
	// Client không có chốt tương ứng: nó bắn khi đang chạy. Và server cũng
	// không: KNpcSkill::CanCastOutSkill (knpcskill.cpp:466-573) xét mục tiêu,
	// vũ khí, nội lực, hồi chiêu, TRẠNG THÁI NGỰA và tầm — không xét tư thế;
	// bảng KE_FIGHTSKILL_USEFAILED (kfightskillsetting.h:38-59) có 18 mã lỗi,
	// gồm cả RIDESTATEERR và RADIUSERR, nhưng KHÔNG có mã nào cho "đang di
	// chuyển". Chốt dừng-chân là quy ước của bot, không phải luật của game.
	if lease.Held() && !b.phase6MovementHaltAllowed(lease.Owner) {
		return false, true
	}
	// Dừng chân là một thao tác lên CHÍNH MÌNH tại đúng toạ độ đang đứng: nó
	// không dịch chuyển nhân vật, không phá đội hình, và không cần xin làn.
	//
	// [FIX_CAST_WHILE_PURSUING 2026-09-03] Hàm này nay còn được gọi khi Mover
	// ĐANG RỖI (khe giữa hai chặng của một làn chưa nhả). Lúc đó Stop() không
	// làm gì cả, nên chỉ ghi sự kiện khi thật sự có chân đang đi bị dừng lại —
	// nếu không thì 300 bot × mỗi nhịp lập lịch là một trận lụt log, đúng cái
	// bẫy SKILL_ALLOC_GUARD_SUMMARY từng mắc.
	feetHalted := b.mover.FeetCommitted()
	b.mover.Stop(now, "combat_in_cast_range")
	b.phase6CombatPlanCache = phase6CombatPlanCache{}
	if feetHalted {
		b.log.Event("COMBAT_APPROACH_HALTED_IN_RANGE",
			"target_npc_id", plan.Target.ID, "range_mps", plan.RangeMPS,
			"cast_range_mps", castRange, "movement_owner", string(lease.Owner),
			"outbound", false)
	}
	return true, true
}

// phase6FreshCastBlockReason is the final admission fence immediately before
// a new skill packet is built. Planning and pursuit may continue while this
// fence is closed, but a cast cannot overlap a mission journey, regroup, or
// retreat. Pending receipts are intentionally handled by the caller before
// entering this function so they can always drain.
func (b *Bot) phase6FreshCastBlockReason(snapshot ServerSnapshot, now time.Time) string {
	if b == nil {
		return "bot_unavailable"
	}
	// Quan sát aura chạy TRƯỚC mọi chốt: nó chỉ đo chứ không chặn, và nếu đặt
	// sau các nhánh return sớm thì đúng lúc bot đang kẹt — lúc đáng nhìn nhất —
	// lại không có số liệu nào.
	b.observePhase6AuraState(snapshot, now)
	if b.phase6SurvivalBlocksCombat(snapshot, now) {
		return "combat_survival_active"
	}
	// [FIX_FOLLOW_TRANSIT_OWNER 2026-09-09] Phải hỏi TRƯỚC hàm Stop bên
	// dưới, nếu không chính làn combat xóa bằng chứng follow còn đang lái.
	if b.trainingFollowInTransit(snapshot, now) {
		return "follow_leader_in_transit"
	}
	// [FLOW_ARRIVE_BEFORE_FIGHT 2026-09-09] Chặn trước Stop, không để
	// quái ven đường kéo leader dừng khi chưa tới bãi đã chia.
	if b.training != nil && !b.radarWhileMoving() && !b.phase6PriorityCombatOwner(now) && b.training.TravellingToSpot(snapshot) {
		return "training_travel_to_spot"
	}
	// [FIX_REGROUP_BLOCKS_CAST 2026-09-05] Cổng tập hợp PK chuyển XUỐNG DƯỚI
	// phép đo tầm — xem khối gọi phase6RegroupCombatBlockReasonAt sau khi đã
	// biết targetInCastRange. Ở vị trí cũ (ngay đây) nó chặn cả những lượt mà
	// mục tiêu ĐÃ nằm trong tầm bắn của một nhân vật đang đứng yên, tức biến
	// một điều kiện của việc ĐI thành một lệnh cấm ĐÁNH.
	// [FIX_CAST_WHILE_PURSUING 2026-09-03] MỘT sự thật, MỘT hàm.
	//
	// Hai cổng dưới đây hỏi cùng một câu — "chân có đang bận không" — bằng hai
	// thước đo khác nhau, và cái thứ hai vẫn phủ quyết SAU KHI cái thứ nhất đã
	// dừng chân xong. Chuyến đi sở hữu LÀN chứ không phải chặng đi: giữa hai
	// chặng Mover rỗi (FeetCommitted false) trong khi làn vẫn mang
	// PendingOperation. Log 03/09/2026 có 1.130 dòng fresh_fence rơi đúng khe
	// đó — mang movement_transaction:FUTURE_COMBAT_APPROACH:combat_approach
	// trong khi nhân vật ĐỨNG YÊN và mục tiêu ĐÃ trong tầm.
	//
	// Hỏi một lần, dùng cho cả hai cổng.
	//
	// [FIX_CAST_WHILE_MOVING 2026-09-04] VÀ CHÂN ĐANG BẬN KHÔNG CÒN LÀ LÝ DO
	// KHÔNG BẮN, một khi mục tiêu đã trong tầm.
	//
	// Client: KNpcAi::FollowPeople chạy mỗi khung hình, đủ tầm thì
	// SendCommand(do_skill) ngay giữa lúc đang chạy (knpcai.cpp:3661-3675);
	// AutoAi::PlayerCanAttack (kautoai.cpp:1045-1057) chỉ hỏi còn sống / trong
	// tầm nhìn / quan hệ địch. Server: bảng KE_FIGHTSKILL_USEFAILED không có mã
	// lỗi nào cho tư thế. Đây là khác biệt lớn nhất còn lại giữa bot và client,
	// và là câu trả lời cho "client PK quá mượt mà bot đần đần".
	//
	// Số đo trên log 03/09/2026: 1.423 dòng PK_IDLE_WITH_TARGET stage=fresh_fence
	// ("thấy địch mà không bắn"), trong đó 1.012 mang movement_in_progress và
	// 139 mang movement_transaction:FUTURE_COMBAT_APPROACH — 81% là vì chân
	// đang đi.
	//
	// Dừng chân VẪN được giữ nguyên khi chủ làn cho phép: nó tiết kiệm quãng
	// đường thừa và giữ đội hình. Chỉ khác ở chỗ nó không còn là ĐIỀU KIỆN để
	// ra đòn.
	halted, targetInCastRange := b.phase6StopApproachWithinCastRange(snapshot, now)
	// [FIX_REGROUP_BLOCKS_CAST 2026-09-05] Cổng tập hợp PK, hỏi ở ĐÚNG chỗ:
	// sau khi đã biết mục tiêu có trong tầm bắn thật hay không.
	//
	// targetInCastRange chính là vị ngữ "đánh con này KHÔNG phải là rời đội
	// hình" — cùng một ý với `engaged` ở phase6ContextBlockReasonAt. Trong tầm
	// thì bắn, ngoài tầm thì cổng tập hợp vẫn cấm chạy đi đuổi.
	if reason := b.phase6RegroupCombatBlockReasonAt(snapshot, now, targetInCastRange); reason != "" {
		return reason
	}
	if !halted && !targetInCastRange {
		if b.mover != nil && b.mover.FeetCommitted() {
			return "movement_in_progress"
		}
		if reason := b.movementTransactionBlockReason(); reason != "" {
			return reason
		}
	}
	// Tới đây nhân vật CHẮC CHẮN đang đứng yên: hai chốt ngay trên đã loại cả
	// chân đang chạy lẫn giao dịch dịch chuyển đang bay. Vì vậy dùng biến thể
	// stationary — cổng tập hợp đội hình không được phép hoãn đòn của một người
	// đã đứng tại chỗ.
	if reason := b.phase6CastContextBlockReason(snapshot, now); reason != "" {
		return reason
	}
	if !snapshot.Character.PositionKnown {
		return "self_position_unknown"
	}
	// [FIX_CAST_RECURSION 2026-09-05] Không gọi lại phase6SelfAtRest ở đây.
	// Trước kia nhánh này tự gọi lại chính nó khi snapshot còn đọng cờ
	// `do_run`, dù Mover đã xác nhận chân rảnh. Một vòng đồng bộ chậm vì thế
	// biến thành đệ quy (và làm mất thêm nhiều nhịp trước khi ra đòn). Mover là
	// nguồn sự thật cục bộ cho việc đang chạy; các chốt FeetCommitted và
	// movementTransactionBlockReason ở trên đã xử lý trường hợp còn hành trình.
	// Chỉ hàng rào biên nhận chiến đấu còn dở mới cần giữ ở đây.
	if b.phase6CombatAttemptPending() {
		return "combat_attempt_pending"
	}
	// Aura KHÔNG được là điều kiện để đánh.
	//
	// Thấy địch trong tầm là phải ra đòn. Nếu bắt chờ aura xác nhận xong mới
	// cho thi triển thì mỗi lần bàn giao GameServer là một quãng đứng nhìn
	// nhau — đúng thứ đang phải dẹp, và đúng bài học đã ghi ở
	// phase6SelfBuffBlockReason: aura có cổng riêng để không thừa hưởng điều
	// kiện của combat.
	//
	// Cách đúng là làm aura BẬT LẠI THẬT NHANH chứ không phải hãm đòn lại chờ
	// nó: nudge dưới đây nâng độ ưu tiên của lượt chọn aura kế tiếp rồi trả về
	// ngay, không chặn gì cả.
	b.notePhase6AuraNeedsRefresh(snapshot, now)
	return ""
}

// [FIX_WORLD_SCAN_TRACE 2026-09-04] phase6PKIdleLogInterval hạ từ 15 giây
// xuống 3 giây theo yêu cầu vận hành về một bộ log đủ dày để KHỎI PHẢI ĐOÁN.
//
// Vì sao đổi: 15 giây là nhịp của một bản tóm tắt, không phải của một bản ghi
// chẩn đoán. Một pha giao tranh hỏng chỉ kéo dài vài giây, nên ở nhịp cũ nó lọt
// hoàn toàn giữa hai dòng log và bốn vòng điều tra liên tiếp phải suy luận thay
// vì đọc.
//
// Giá phải trả, tính thẳng theo §4 (nhân với 300, không nhân với 1): xấu nhất
// 300 bot × 1 dòng / 3 giây = 100 dòng/giây cho PK_IDLE_WITH_TARGET, và
// 30 dòng/giây cho PK_IDLE_NO_TARGET ở nhịp gấp 3,3 lần bên dưới. Đây là bản
// diagnostic và vận hành đã chấp nhận đánh đổi này; BOT_LOG_MAX_FILE_MB vẫn
// xoay file nên đĩa không vỡ.
const phase6PKIdleLogInterval = 3 * time.Second

// phase6PKNoTargetLogInterval là nhịp của dòng KHÔNG có mục tiêu. Thưa hơn
// dòng CÓ mục tiêu vì mỗi nhân vật rảnh đều sinh ra nó, còn PK_IDLE_WITH_TARGET
// chỉ sinh khi đã chọn được địch.
const phase6PKNoTargetLogInterval = 10 * time.Second

// phase6LogPKIdle ghi lại đúng một câu hỏi: ĐANG CÓ mục tiêu trong tay mà vì
// sao chưa ra đòn.
//
// Vì sao cần thêm: block_reason trong TASK_STATE_CHANGE chỉ nói tên cái cổng
// đang đóng, không nói lúc đó có địch hay không. Hai tình huống "đứng im vì
// quanh đây chẳng có ai" và "đứng im giữa vòng vây" cho ra cùng một dòng log,
// mà chỉ tình huống thứ hai mới là lỗi. Hàm này chỉ ghi khi ĐÃ chọn được mục
// tiêu, nên mỗi dòng nó in ra đều là một lần bot đáng lẽ phải đánh.
//
// phase6RotationTarget có bộ nhớ đệm theo từng nhịp nên gọi ở đây không phát
// sinh thêm một vòng quét nào.
func (b *Bot) phase6LogPKIdle(snapshot ServerSnapshot, now time.Time, stage, reason string) {
	if b == nil || b.log == nil || reason == "" {
		return
	}
	if !b.phase6PKIdleLogAt.IsZero() && now.Sub(b.phase6PKIdleLogAt) < phase6PKIdleLogInterval {
		return
	}
	target, found := b.phase6RotationTarget(snapshot, now)
	b.phase6PKIdleLogAt = now
	if !found {
		// KHÔNG có mục tiêu cũng phải ghi — chỉ thưa hơn.
		//
		// Bản cũ im lặng ở đây, và đó chính là lý do bốn phase liên tiếp không
		// tìm ra thủ phạm: hai tình huống "đứng im vì quanh đây trống trơn" và
		// "đứng im vì bộ chọn mục tiêu gạch hết ứng viên" cho ra CÙNG một thứ
		// trong log, là không có gì cả. Không có gì cả thì không suy luận được.
		//
		// Nhịp thưa hơn vì dòng này đông hơn hẳn: mỗi nhân vật rảnh đều sinh ra
		// nó, còn PK_IDLE_WITH_TARGET chỉ sinh khi đã có địch. Xem
		// phase6PKNoTargetLogInterval.
		if !b.phase6PKNoTargetLogAt.IsZero() &&
			now.Sub(b.phase6PKNoTargetLogAt) < phase6PKNoTargetLogInterval {
			return
		}
		b.phase6PKNoTargetLogAt = now
		// Vì sao phải in cả bảng gạch ứng viên: "world_entities=32" và
		// "không có mục tiêu" đứng cạnh nhau KHÔNG nói được gì — 32 thực thể đó
		// bị loại ở cổng nào mới là câu trả lời. Xem gscombat.TargetRejectTally.
		selection := b.phase6LastSelection
		selectionAge := int64(-1)
		if !b.phase6LastSelectionAt.IsZero() {
			selectionAge = now.Sub(b.phase6LastSelectionAt).Milliseconds()
		}
		noTargetFields := []any{
			"stage", stage,
			"block_reason", reason,
			// [FIX_MANA_IDLE_TRACE 2026-09-09] Ca không gửi được chiêu
			// cũng cần số mana, không chỉ các lượt đã SENT thành công.
			"self_mana", phase6SelfMana(b.world), "self_mana_max", phase6SelfManaMax(b.world),
			"training_detail", b.phase6TrainingDetail(),
			"map_id", snapshot.Character.MapID,
			"position_known", snapshot.Character.PositionKnown,
			"mounted", snapshot.Character.Mounted,
			"route_fights_mounted", phase6CanFightMounted(
				snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level),
			"faction", snapshot.Character.Faction,
			"route", snapshot.Character.Route,
			"cast_range_mps", phase6RouteCastRangeMPS(
				snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level),
			"leash_radius_mps", b.phase6LeashRadius(snapshot),
			"safe_zone", snapshot.Character.SafeZone,
			"sync_window", b.phase6SyncWindow().String(),
			"world_entities", b.phase6WorldEntityCount(),
			"scan_examined", selection.Examined,
			"scan_eligible", selection.Eligible,
			"scan_age_ms", selectionAge,
			"scan_input_reject", selection.InputReject,
			"reject_identity", selection.Reject.Identity,
			"reject_stale", selection.Reject.Stale,
			// Sáu ô con của reject_stale. Vòng 26/08 phải đọc mã nguồn server
			// mới biết "stale" thật ra là cờ bảo hộ hết hạn; từ đây log nói
			// thẳng. Xem gscombat.TargetRejectTally.
			"reject_stale_position", selection.Reject.StalePosition,
			"reject_stale_camp", selection.Reject.StaleCamp,
			"reject_stale_identity", selection.Reject.StaleIdentity,
			"reject_stale_vitals", selection.Reject.StaleVitals,
			// [FIX_REJECT_TALLY_SPLIT 2026-09-04] Ba ô CẮT NGANG sáu ô trên: cùng
			// một lần gạch, chiều thứ hai là LÝ DO. reject_stale_position = 9.372
			// (log 03/09) không nói được bao nhiêu là "quá tuổi" và bao nhiêu là
			// "sai thế hệ" — hai con số đòi hai cách sửa khác hẳn nhau.
			// Không thêm dòng log nào, chỉ thêm cột vào dòng đã có.
			"reject_stale_unknown", selection.Reject.StaleUnknown,
			"reject_stale_generation", selection.Reject.StaleGeneration,
			"reject_stale_age", selection.Reject.StaleAge,
			"reject_dead_protected", selection.Reject.DeadOrProtected,
			"reject_unattackable", selection.Reject.Unattackable,
			"reject_hostility", selection.Reject.Hostility,
			"reject_relation", selection.Reject.Relation,
			"reject_leash", selection.Reject.Leash,
			"reject_approach", selection.Reject.Approach,
			// Ai đang cầm hai làn. Vòng 26/08 phải đối chiếu tay
			// TASK_SCHEDULER_LEASE_CHANGE với PK_IDLE_NO_TARGET mới nối được
			// "đứng im" với "một tác vụ khác đang ôm làn".
			"movement_owner", b.phase6MovementLeaseOwner(),
			"item_owner", b.phase6ItemLeaseOwner(),
			// training_detail nói tuyến luyện cấp chặn ở đâu; cột này nói tuyến
			// đó CÓ QUYỀN chặn hay không. Từ vòng này, admission hỏng = không có
			// quyền (xem TrainingController.OwnsCombatAdmission).
			"training_owns_admission", b.training != nil &&
				b.training.OwnsCombatAdmission(snapshot),
			"survival_mode", b.phase6Survival.mode.String(),
			"outbound", false,
		}
		// [FIX_WORLD_SCAN_TRACE 2026-09-04] "Không chọn được ai" phải nói luôn
		// QUANH ĐÂY CÓ AI. Bảng gạch ứng viên cho biết bị loại ở cổng nào, nhưng
		// nếu quanh đó thật sự trống thì mọi ô đều bằng 0 và hai tình huống lại
		// trùng nhau — đúng chỗ đã bế tắc bốn vòng điều tra.
		noTargetFields = append(noTargetFields, enemySightFields(b.world)...)
		noTargetFields = append(noTargetFields, pkTraceFields(b.world)...)
		b.log.Event("PK_IDLE_NO_TARGET", noTargetFields...)
		return
	}
	moverBusy := b.mover != nil && b.mover.Busy()
	movementOwner := ""
	if b.scheduler != nil {
		movementOwner = string(b.scheduler.Leases().MovementLease.Owner)
	}
	// Ba cột mới trả lời thẳng ba câu hỏi mà vòng 26/08 phải suy luận bằng tay.
	//
	// in_formation: "đánh con này có phải là rời đội hình không". Nếu nó true mà
	// dòng này vẫn xuất hiện thì cổng tập hợp KHÔNG còn là thủ phạm — đỡ được
	// đúng cái nhầm lẫn đã kéo dài bốn vòng.
	//
	// cast_range_mps / client_cast_range_mps: cổng ra đòn dùng 90% tầm (xem
	// phase6ClientCastRangeMPS). In cả hai cạnh distance_sq để đọc được ngay
	// "đứng đủ gần chưa" mà không phải tra bảng chiêu.
	//
	// needs_dismount: phân biệt "ngồi trên ngựa nên không đánh" với "đã xuống
	// ngựa rồi mà vẫn không đánh". Hai cái đó trước đây cùng ra combat_mounted.
	castRange := phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level)
	b.log.Event("PK_IDLE_WITH_TARGET",
		"stage", stage,
		"block_reason", reason,
		"self_mana", phase6SelfMana(b.world), "self_mana_max", phase6SelfManaMax(b.world),
		"training_detail", b.phase6TrainingDetail(),
		"target_npc_id", target.ID,
		"distance_sq", phase6DistanceSquared(snapshot.Character.Position, target.Position),
		"cast_range_mps", castRange,
		"client_cast_range_mps", phase6ClientCastRangeMPS(castRange),
		"in_formation", b.phase6InFormationCombatTarget(snapshot, now),
		"mounted", snapshot.Character.Mounted,
		"route_fights_mounted", phase6CanFightMounted(
			snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level),
		"needs_dismount", b.phase6CastNeedsDismount(snapshot, now, reason),
		"safe_zone", snapshot.Character.SafeZone,
		"mover_busy", moverBusy,
		"movement_owner", movementOwner,
		"item_owner", b.phase6ItemLeaseOwner(),
		"engaged_claimed", b.phase6EngagedClaimed,
		"cast_pending", b.phase6CombatAttemptPending(),
		"survival_mode", b.phase6Survival.mode.String(),
		"aura_confirmed", b.phase6AuraConfirmedPeriod != "",
		// [FIX_WORLD_SCAN_TRACE 2026-09-04] Cờ của CẢ HAI bên tại đúng lượt
		// "có địch mà chưa đánh". fnEnemy đòi m_FightMode != 0 ở cả hai
		// (knpcrelation.cpp:275), nên chỉ ghi cờ của mình là thiếu một nửa.
		"target_pk", phase6EntityPKMode(target),
		"target_fight", phase6EntityFightMode(target),
		"target_camp", target.CurrentCamp,
		"target_prot", target.Protected,
		"target_kind", target.Kind,
		// [FIX_SIGHTING_LATENCY 2026-09-04] Đã thấy nó bao lâu rồi mà vẫn chưa
		// đánh. Đây là dòng "có địch mà đứng im", nên tuổi của lần nhìn thấy
		// đầu tiên chính là thước đo mức độ nghiêm trọng.
		"target_sighted_ms", ageMilliseconds(now, target.FirstObservedAt),
		"target_last_sync_ms", ageMilliseconds(now, target.ObservedAt),
		"outbound", false)
}

// movementTransactionBlockReason cho biết có một GIAO DỊCH DI CHUYỂN đang bay
// hay không — không phải "có ai đang giữ làn di chuyển hay không".
//
// Hai câu hỏi đó khác hẳn nhau, và bản cũ hỏi nhầm câu thứ hai. Giữ làn là
// trạng thái mặc định của FOLLOW_LEADER: nó xin làn ở nhịp reconcile rồi giữ
// nguyên qua các nhịp COOLDOWN, kể cả khi nhân vật đã đứng đúng chỗ của mình
// cạnh đội trưởng và Mover đã rảnh. Lấy đó làm điều kiện cấm ra đòn nghĩa là
// nhân vật đứng yên giữa bãi, có địch trong tầm, mà không đánh.
//
// Đo trên log 26/08/2026 (36 nhân vật, 26 phút): trong 3.947 lượt
// FUTURE_COMBAT_CAST rơi vào PARKED, có 3.455 lượt (88%) mang
// block_reason=movement_lease_held_by:* — FOLLOW_LEADER 1.406,
// FUTURE_COMBAT_APPROACH 1.391 — trong khi chốt trung thực
// "movement_in_progress" chỉ bắn ĐÚNG 4 LẦN, vì nó nằm SAU và không bao giờ
// tới lượt. Và 137 trong 430 dòng PK_IDLE_WITH_TARGET mang mover_busy=false:
// một phần ba số lần "có mục tiêu mà đứng im" là nhân vật đang đứng thật.
//
// Đây đúng cùng một lỗi với cổng tập hợp đội hình: chân đang ở đâu mới là điều
// kiện của việc ĐÁNH, còn ai cầm làn là chuyện của việc ĐI. Server cũng không
// đòi gì khác — KNpcSkill::CanCastOutSkill chỉ xét mục tiêu, vũ khí, nội lực,
// hồi chiêu và trạng thái ngựa, không xét tư thế.
//
// Vẫn còn một vế PHẢI chặn: dịch chuyển bằng Càn Khôn Phù và các bước có hộp
// thoại. Script qiankunfu.lua huỷ tiến trình niệm khi nhận sự kiện DÙNG ĐỒ
// hoặc DI CHUYỂN (Player.ProcessBreakEvent), nên ra đòn giữa chừng là tự huỷ
// cú dịch chuyển của chính mình. Những bước đó luôn có PendingOperation khác
// rỗng trong lúc còn đang bay, còn một FOLLOW_LEADER đã đứng yên thì không.
func (b *Bot) movementTransactionBlockReason() string {
	if b == nil || b.scheduler == nil {
		return ""
	}
	lease := b.scheduler.Leases().MovementLease
	if !lease.Held() {
		return ""
	}
	// [FIX_PURSUIT_TRANSACTION 2026-09-08] Chặng đi đã dừng vẫn có thể giữ
	// lease tới nhịp scheduler sau. Nó không phải giao dịch phù/xa phu.
	if phase6PursuitMovementOwner(lease.Owner) && b.phase6MovementHaltAllowed(lease.Owner) {
		return ""
	}
	state, known := b.scheduler.State(lease.Owner)
	if !known || state.PendingOperation == "" {
		return ""
	}
	return "movement_transaction:" + string(lease.Owner) + ":" + state.PendingOperation
}

func (b *Bot) phase6MovementLeaseOwner() string {
	if b == nil || b.scheduler == nil {
		return ""
	}
	return string(b.scheduler.Leases().MovementLease.Owner)
}

func (b *Bot) phase6ItemLeaseOwner() string {
	if b == nil || b.scheduler == nil {
		return ""
	}
	return string(b.scheduler.Leases().ItemLease.Owner)
}

// phase6TrainingDetail in ra trạng thái tuyến luyện cấp kèm mỗi dòng idle.
// block_reason nói cổng nào đóng; cái này nói tuyến đang ở đâu trong hành trình.
func (b *Bot) phase6TrainingDetail() string {
	if b == nil || b.training == nil {
		return "no_training_controller"
	}
	if detail := b.training.CombatBlockDetail(); detail != "" {
		return detail
	}
	return "training_combat_ready"
}

// phase6WorldEntityCount đếm thực thể bot đang thấy. Zero ở đây phân biệt rõ
// "server chưa gửi gì" với "có gửi nhưng bộ chọn mục tiêu gạch hết".
func (b *Bot) phase6WorldEntityCount() int {
	if b == nil || b.world == nil {
		return -1
	}
	return b.world.EntityCount()
}

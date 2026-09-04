package botbehavior

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Di chuyển bên trong chiến trường Tống Kim.
//
// Trước đây FUTURE_TK_MOVE không hề di chuyển: nhánh của nó trong
// TongKimController.reconcile trả thẳng taskDone với lý do
// "tong_kim_native_mission_owns_movement" ngay khi phase là ADMISSION hoặc
// ACTIVE. Nhưng nhiệm vụ gốc KHÔNG đưa ai đi đâu cả — nó chỉ thả người chơi
// xuống Hậu Doanh rồi để đó. Kết quả đúng như vận hành mô tả ở mục 16 và 19:
// "bot báo danh xong đứng im ở Hậu Doanh" và "đến giờ mở PK, bot đứng im hết ở
// Đại Doanh".
//
// Chặng đường có ba đoạn, và mỗi đoạn có một luật riêng của server:
//
//	Hậu Doanh --(cổng, cần tổ đội + nghỉ 5 giây)--> Đại Doanh --(mở PK)--> tuyến tiến quân
//
// Xem tongkim_battlefield.go cho toàn bộ toạ độ và nguồn của chúng.

const (
	// tongKimWaypointRadiusMPS là vành công nhận "đã tới điểm này".
	//
	// Một ô là 32 MPS, nên 6 ô. Rộng hơn khoảng cách giữa hai điểm liền nhau
	// trên tuyến thì cả tuyến bị bỏ qua; hẹp quá thì nhân vật loay hoay đứng
	// giữa hai vật cản mà không bao giờ "tới nơi".
	tongKimWaypointRadiusMPS = 192.0

	// tongKimGateApproachRadiusMPS là vành đứng trước cổng Hậu Doanh sang Đại
	// Doanh. Cổng là một trap point: chỉ cần ĐI QUA là server tự dịch chuyển,
	// nên bot nhắm vào cụm điểm Đại Doanh và để đường đi cắt qua trap.
	tongKimGateApproachRadiusMPS = 96.0

	// tongKimGateTrapRadiusMPS là vành công nhận khi đích ĐÚNG LÀ ô trap.
	//
	// Một ô là 32 MPS. Vành phải NHỎ HƠN một ô, nếu không mover coi như đã tới
	// nơi trong khi nhân vật còn đứng ở ô bên cạnh — mà ô bên cạnh thì không
	// kích hoạt trap, và cổng không mở. Đó là cách một chốt "đủ gần" biến thành
	// một vòng lặp đứng ngay cạnh cửa.
	tongKimGateTrapRadiusMPS = 24.0

	tongKimMovePollInterval = 500 * time.Millisecond

	// tongKimLaneRouteFailCap là số lần LIÊN TIẾP không dựng được đường tới một
	// điểm trên tuyến trước khi bỏ qua điểm đó.
	//
	// Sáu lần × nhịp 500 ms là ba giây đứng yên — đủ dài để một vật cản tạm
	// thời (đám đông chặn lối, một chặng đang bay) tự tan, và đủ ngắn để không
	// mất một phần trận. Có đáy này thì tiến độ chỉ-tăng không biến thành đứng
	// im vĩnh viễn khi một điểm không tới được.
	tongKimLaneRouteFailCap = 6

	// [FIX_TK_CAMP_PK 2026-09-04] Nhịp và trần của cờ PK Chiến Trường.
	//
	// tongKimPKModeRetry: giãn cách giữa hai gói c2s PK. Server trả lời MỌI
	// yêu cầu bằng PK_NORMAL_FLAG_SYNC (kplayerpk.cpp:508-518) nên 8 giây là
	// đủ xác nhận, không cần dồn.
	//
	// tongKimPKModeAttempts: trần cho một lần MỞ TRẬN. Script bản đồ có quyền
	// nuốt yêu cầu đổi PK (m_bForbidClientChangePKFlag → nFlag = -1,
	// kplayerpk.cpp:469-470) — gửi lại vô hạn là một dòng gói đều đặn không bao
	// giờ đạt được gì, đúng cái vòng mà worldboss ensureBossPKMode đã sửa.
	//
	// tongKimPKRestoreFloor: trần 180 giây của server khi TRẢ về Luyện Công
	// (m_nNormalPKTime >= GetPKStateChangeLimitTime, kplayerpk.cpp:476; mặc định
	// 180 s, kplayerpksetting.cpp:56-57). Gói gửi sớm hơn bị server từ chối bằng
	// msgshow enumMSG_ID_PK_ERROR_8 (kplayerpk.cpp:483-490), nên tính từ lúc cờ
	// CAMP được XÁC NHẬN. Bật PK thì không có mốc này (kplayerpk.cpp:496-503).
	tongKimPKModeRetry      = 8 * time.Second
	tongKimPKModeAttempts   = 5
	tongKimPKRestoreFloor   = 185 * time.Second
	tongKimPKRestoreRetry   = 20 * time.Second
	tongKimPKRestoreAttempt = 15
)

// tongKimMoveEvaluation quyết định lượt cho FUTURE_TK_MOVE.
func (controller *TongKimController) tongKimMoveEvaluation(context TaskContext) TaskEvaluation {
	bot := controller.bot
	if bot == nil || bot.world == nil || bot.mover == nil {
		return taskParked("tong_kim_move_runtime_unavailable")
	}
	camp := controller.authoritativeCamp()
	if camp != tongKimCampSong && camp != tongKimCampJin {
		return taskWaitingData("tong_kim_camp_unknown")
	}
	if bot.world.MapTemplateID() != tongKimBattleMapID {
		// Chưa vào chiến trường: nhiệm vụ gốc lo việc đưa vào, không phải bot.
		return taskNotApplicable("tong_kim_not_on_battle_map")
	}
	// [FIX_TK_TEAM_REBUILD 2026-09-04] LẬP LẠI TỔ ĐỘI ĐI TRƯỚC CỔNG `Self()`.
	//
	// VÀO TỐNG KIM LÀ MẤT TỔ ĐỘI, và đó là luật của server chứ không phải lỗi
	// đường truyền:
	//
	//	mission/battle/mission.lua:235  OnJoin  -> pPlayer.TeamApplyLeave()
	//	mission/battle/mission.lua:255  OnLeave -> me.TeamApplyLeave()
	//	api/kluaplayer.cpp:12095        -> g_PlayerTeamManager.ApplyTeamDelMember
	//
	// (Đối chiếu: Bạch Hổ Đường và bãi boss KHÔNG có lệnh này — `grep` toàn bộ
	// script chỉ ra Tống Kim, wldh và eventplantform. Vì thế đội lập từ ngoài đi
	// vào hai hoạt động kia thì còn nguyên, và bot KHÔNG được lập lại ở đó.)
	//
	// Nên việc bắt buộc là: ĐỨNG TRONG HẬU DOANH THÌ LẬP LẠI ĐỘI. Đường đó đã
	// có sẵn ở khối tongKimInRearCamp bên dưới — nhưng nó nằm SAU cổng `Self()`
	// này, và cổng đó là thứ đã nuốt trọn cả pha báo danh:
	//
	//	Đo trên log 04/09/2026, cửa sổ báo danh 20:51:00-20:59:59:
	//	  FUTURE_TK_MOVE      ĐÚNG 0 dòng log     <- task đứng im cả 9 phút
	//	  FUTURE_TK_COMBAT    32.136 dòng          <- cùng bot, vẫn chạy bình thường
	//	  TONG_KIM_REAR_CAMP_GATE_BLOCKED  0 dòng  <- khối lập đội KHÔNG hề chạy
	//	  in_team=true         299/300 -> 81/300
	//
	// `world.Self()` học từ vòng đồng bộ npc round-robin nên rất hay không tới —
	// cùng bộ log có 10.885/11.136 dòng BOT_STATS mang fight_mode=-1. Thiếu nó
	// thì hàm này trả WaitingData, một trạng thái ỔN ĐỊNH nên không sinh dòng
	// log nào, và không ai lập lại đội. Đó là "sửa 8 lần vẫn đứng im ở hậu
	// doanh".
	//
	// LẬP TỔ ĐỘI KHÔNG CẦN BIẾT MÌNH ĐANG ĐỨNG Ở ĐÂU. Nó cần đúng hai điều, và
	// cả hai đều có sẵn mà không cần `Self()`: đang ở trong pha Tống Kim (chốt
	// map ngay trên), và server nói mình không có đội (bot.team). Toạ độ chỉ cần
	// cho việc ĐI TỚI CỔNG, mà việc đó nằm ở dưới.
	if controller.tongKimInParty() {
		controller.noteTeamPresent()
	} else if controller.rearCampTeamCreateDue(context.Now) {
		return TaskEvaluation{Status: TaskStatusReady,
			TriggerReason:  "tong_kim_rebuild_team",
			RequiredLeases: []LeaseKind{LeaseAction}}
	}

	self, known := bot.world.Self()
	if !known || self.ID == 0 {
		return taskWaitingData("tong_kim_self_position_unknown")
	}
	// [FIX_TK_CAMP_PK 2026-09-04] Cờ PK Chiến Trường là việc ĐỘC LẬP với vị trí:
	// cần gửi khi trận ACTIVE (bật CAMP) và sau khi trận đóng (trả PRACTICE).
	// Đặt trước chốt map để kể cả khi đã rời 1638 mà cờ còn CAMP thì vẫn trả.
	if _, due, reason := controller.battlefieldPKModeDue(context.Now); due {
		return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason}
	}
	position := mapdata.Point{X: self.Position.X, Y: self.Position.Y}

	if tongKimInRearCamp(camp, position) {
		// [FIX_TK_LANE_PROGRESS 2026-09-03] Về tới Hậu Doanh là đi lại tuyến từ
		// điểm đầu. Đứng ở đây chỉ có hai lý do — vừa vào trận, hoặc vừa chết
		// và bị server thả về — và cả hai đều đưa nhân vật về sau vạch xuất
		// phát, nên giữ tiến độ cũ sẽ làm nó bỏ qua nửa đầu tuyến.
		controller.tongKimResetLaneProgress()
		// CỔNG ĐÒI TỔ ĐỘI. tbCampBase:_BaseToOuter (battle_trap.lua:69) trả về
		// ngay với hộp thoại "BẠN PHẢI CÓ TỔ ĐỘI ĐỂ RA KHỎI ĐẠI DOANH" khi
		// GetTeamMemberList() rỗng. Đi tới cổng lúc chưa có đội chỉ tốn một hộp
		// thoại rồi đứng lại.
		//
		// TỔ ĐỘI PHẢI LÀ PT CẤU HÌNH, KHÔNG ĐƯỢC TỰ LẬP MỘT ĐỘI KHÁC.
		//
		// Đường lập đội đã có sẵn và đúng: Coordinator.planConfiguredTeam —
		// chỉ đội trưởng cấu hình mới tạo, mời thành viên theo tên, và người lạ
		// trong danh sách thì chuyển sang team_manual. Chờ ở đây là chờ ĐÚNG
		// đường đó, không được đi tắt bằng một tổ đội một người: server chấp
		// nhận, nhưng nó phá cấu hình PT và làm hỏng đội hình chiến đấu.
		//
		// Vì sao lượt 02/09/2026 chờ mãi: chỉ 41/300 nhân vật tới được chiến
		// trường, nên đồng đội của một PT gần như không bao giờ có mặt đủ để
		// đội hình dựng lên. Gốc nằm ở báo danh — xem chốt đã sửa trong
		// bot_tongkim.lua : tb:Register. Sửa xong báo danh thì cả PT vào cùng
		// nhau và đường lập đội cấu hình tự chạy.
		//
		// Đây cũng là lý do bot đứng im lúc 21:00: cổng "chờ giờ mở PK" nằm
		// PHÍA SAU cổng này, nên nó chưa bao giờ được chạm tới.
		// [FIX_REAR_CAMP_SELF_TEAM 2026-09-03] KHÔNG CHỜ SUÔNG NỮA — TỰ LẬP ĐỘI.
		//
		// Khối chú thích ngay trên vẫn đúng về Ý ĐỊNH (giữ PT cấu hình), nhưng
		// nó dựa trên một tiền đề SAI: rằng đội chỉ cần "chờ" là hiện lại. Vận
		// hành đã chỉ ra sự thật: VÀO TỐNG KIM LÀ KHÔNG CÒN TỔ ĐỘI, server giải
		// tán, nên phải LẬP LẠI. Chờ một thứ đã bị xoá thì chờ mãi.
		//
		// Đo trên log 03/09/2026: 3.845 dòng TONG_KIM_REAR_CAMP_GATE_BLOCKED,
		// 295 nhân vật, và 3.845/3.845 mang team_size=0 — không phải "đồng đội
		// chưa tới" mà là "chính mình không có đội nào". Chỉ 60 nhân vật ra nổi
		// Hậu Doanh. waited_seconds p50=0 nên cổng chặn ngay từ nhịp đầu.
		//
		// CHỐT THẬT CỦA SERVER, đọc nguyên văn từ
		// mission/battle/battle_trap.lua:68-93 (_BaseToOuter):
		//   - dòng 69-73: chỉ đòi `me.GetTeamMemberList()` KHÁC NIL;
		//   - dòng 76-85: cấm hai thành viên TRÙNG CẢ nFaction LẪN nRouteId;
		//   - dòng 87-93: khối đòi tổ đội đông hơn ĐÃ BỊ COMMENT OUT.
		// Nghĩa là MỘT TỔ ĐỘI MỘT NGƯỜI CŨNG QUA CỔNG, và PT cấu hình 6 người
		// vốn đã khác môn phái/tuyến từng người nên vế thứ hai không bao giờ
		// vướng.
		//
		// Vì vậy: đội trưởng cấu hình lập đội NGAY (để còn chỗ cho đồng đội vào
		// bằng lời mời — đường đó vẫn chạy: 220 TEAM_JOINED trên chiến trường).
		// Thành viên vẫn ưu tiên chờ lời mời, nhưng có ĐÁY: hết quãng chờ mà
		// vẫn chưa ai mời thì tự lập đội của mình rồi ra trận. Đứng trong Hậu
		// Doanh không ghi được điểm nào.
		if !controller.tongKimInParty() {
			controller.noteRearCampGateBlocked(context.Now)
			if controller.rearCampTeamCreateDue(context.Now) {
				return TaskEvaluation{Status: TaskStatusReady,
					TriggerReason:  "tong_kim_rear_camp_create_team",
					RequiredLeases: []LeaseKind{LeaseAction}}
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "tong_kim_gate_requires_party",
				BlockReason:    "rear_camp_gate_needs_team",
				NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
		}
		// NGHỈ ĐỦ 5 GIÂY RỒI MỚI RA CỔNG. Xem tongKimDeathWaitSeconds.
		if ready, remaining := controller.tongKimGateRestReady(context.Now); !ready {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason:  "tong_kim_gate_rest",
				BlockReason:    "rear_camp_death_wait",
				NextEligibleAt: context.Now.Add(remaining)}
		}
		return taskReady("tong_kim_leave_rear_camp")
	}

	// Ra khỏi Hậu Doanh thì quên mốc nghỉ đi, để lần chết sau nạp lại từ đầu.
	// Giữ mốc cũ nghĩa là lần hồi sinh thứ hai không phải chờ, và bot sẽ đâm vào
	// cổng đúng lúc server còn đang đếm 5 giây của nó.
	controller.rearCampSince = time.Time{}


	// CỔNG GIỜ MỞ PK CHẶN MỌI BƯỚC RA TUYẾN, KHÔNG CHỈ CHẶN KHI ĐANG ĐỨNG TRONG
	// VÀNH ĐẠI DOANH.
	//
	// Bản trước đặt chốt phase SAU nhánh "không ở trong Đại Doanh", nên nó chỉ
	// có hiệu lực với nhân vật còn nằm trong vành 1024 MPS quanh cụm điểm Đại
	// Doanh. Bất kỳ ai ở ngoài vành đó — kể cả người vừa bị đẩy lệch vài chục ô
	// — đi thẳng vào tuyến tiến quân bất kể đã tới giờ hay chưa.
	//
	// Đo trên log 31/08/2026: chặng FUTURE_TK_MOVE đầu tiên đi lúc 20:50:13,
	// và 2.883 trên 2.936 dòng MOVE_STUCK xảy ra TRƯỚC 21:00:00. Đó là "kiểm
	// tra đúng 21h00 mới được phép di chuyển từ đại doanh ra các toạ độ".
	//
	// Chốt đặt ở đây, TRƯỚC cả hai nhánh, nên nó là một điều kiện của việc ĐI
	// chứ không phải một thuộc tính của chỗ đang đứng. Cổng Hậu Doanh nằm ở
	// trên và không bị chặn: ra Đại Doanh để xếp chỗ là việc phải làm trước giờ.
	if controller.phase() != "ACTIVE" {
		if bot.mover.Busy() {
			bot.mover.Stop(context.Now, "tong_kim_pk_not_open")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_hold_main_camp",
			BlockReason:    "pk_not_open",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	// Thành viên có đội ra tới Đại Doanh sau giờ mở PK thì dừng lái: bám đội
	// trưởng qua hệ thống follow. Cổng giờ nằm TRƯỚC guard này nên thành viên
	// vẫn bị giữ ở Đại Doanh tới đúng 21h00 như mọi người. Xem
	// tongKimLaneEvaluation.
	if !controller.tongKimIsTeamLeader() && controller.tongKimInParty() &&
		controller.tongKimFollowOwnsMovement(context.Now) {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_follower_follows_leader",
			BlockReason:    "follow_leader_owns_movement",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	return controller.tongKimLaneEvaluation(context, camp, position)
}

// tongKimLeaderFallbackAfter là nhịp nhớ đội trưởng khi thành viên nhường làn
// cho hệ follow: đội trưởng có toạ độ tươi trong khoảng này thì coi là còn
// bám được. Đủ rộng cho round-robin đồng bộ 2-10s của region đông, đủ hẹp để
// một đội trưởng khuất thật sự không treo thành viên cả trận.
const tongKimLeaderFallbackAfter = 15 * time.Second

// tongKimLeaderLostGrace là quãng nthêm sau khi hết nhịp nhớ trước khi trả
// lane về tuyến của chính thành viên — hysteresis chống nhấp nháy giữa hai
// chế độ theo từng gói sync.
const tongKimLeaderLostGrace = 20 * time.Second

// tongKimFollowOwnsMovement trả lời "thành viên có đội vẫn nên nhường làn di
// chuyển cho hệ follow không".
//
// Đội trưởng còn thấy được (toạ độ tươi trong tongKimLeaderFallbackAfter) →
// follow sở hữu. Mất dấu thì cho follow thêm một quãng grace (nó tự đi tới
// toạ độ cuối và tự hồi), rồi mới trả lane về tuyến của chính thành viên —
// đứng im là kết quả tệ nhất, và đây là đáy chống đúng kết quả đó. Thấy lại
// đội trưởng là follow nhận lại ngay.
func (controller *TongKimController) tongKimFollowOwnsMovement(now time.Time) bool {
	bot := controller.bot
	if bot.team == nil || bot.world == nil {
		return false
	}
	// [FIX_TK_FOLLOW_NOT_RUNNING 2026-09-03] KHÔNG NHƯỜNG LÀN CHO MỘT TASK
	// KHÔNG CHẠY.
	//
	// Đây là hai thước đo lệch nhau (§5.2): nhánh này tuyên bố "hệ follow sở
	// hữu việc di chuyển", trong khi bộ lập lịch KHÔNG chạy FOLLOW_LEADER trong
	// giờ hoạt động. Thành viên buông tuyến của mình, không ai lái, nằm im.
	//
	// Đo trên log 03/09/2026, cửa sổ trận đã mở (21:00–21:02):
	//   - FOLLOW_LEADER sinh ĐÚNG 0 dòng log;
	//   - bot có đội trên map 1638 có 149 dòng BOT_STATS mang movement_owner
	//     RỖNG (chỉ 46 dòng có FUTURE_TK_MOVE);
	//   - và bảng chéo nói hết: không-đội thì 207/207 (100%) đi được tuyến,
	//     có-đội thì 50/91 đứng im.
	// Nghĩa là chính CÁI ĐỘI làm thành viên đứng im, không phải địa hình hay
	// cổng giờ.
	//
	// Hỏi thẳng bộ lập lịch thay vì đoán: task không đăng ký, hoặc đang ở
	// NOT_APPLICABLE/PARKED, thì nó sẽ không đưa ai đi đâu cả — lúc đó thành
	// viên phải tự lái tuyến của mình. Còn khi follow thật sự chạy thì luật cũ
	// giữ nguyên: bám đội trưởng, không xé đội hình.
	if !controller.followLeaderTaskRunnable() {
		return false
	}
	if leader, ok := visibleTeamLeader(bot.world, bot.team,
		tongKimLeaderFallbackAfter, now); ok && leader.ID != 0 {
		controller.followerLeaderLostSince = time.Time{}
		return true
	}
	if controller.followerLeaderLostSince.IsZero() {
		controller.followerLeaderLostSince = now
		return true
	}
	return now.Sub(controller.followerLeaderLostSince) < tongKimLeaderLostGrace
}

// followLeaderTaskRunnable cho biết task FOLLOW_LEADER có thật sự đưa nhân vật
// đi được trong nhịp này không.
//
// [FIX_TK_FOLLOW_NOT_RUNNING 2026-09-03] Chưa đăng ký thì chắc chắn không.
// Đăng ký rồi mà đang NOT_APPLICABLE hoặc PARKED thì nó cũng không nhận lượt —
// và nhường làn cho nó lúc đó là tự khoá chân mình.
func (controller *TongKimController) followLeaderTaskRunnable() bool {
	if controller == nil || controller.bot == nil || controller.bot.scheduler == nil {
		return false
	}
	state, registered := controller.bot.scheduler.State(TaskIDFollowLeader)
	if !registered {
		return false
	}
	switch state.Status {
	case TaskStatusNotApplicable, TaskStatusParked:
		return false
	}
	return true
}

// tongKimIsTeamLeader cho biết nhân vật này có phải ĐỘI TRƯỞNG cấu hình không.
//
// Nguyên tắc vận hành: "Chủ PT di chuyển còn các thành viên khác chỉ theo sau".
// Vai đọc thẳng từ catalog tổ chức (không phụ thuộc đội trong game — đội có thể
// chưa lập lại xong giữa trận). Không đọc được cấu hình thì coi như đội trưởng:
// giữ đúng hành vi cũ "mọi bot tự chủ tuyến" thay vì làm cả PT đứng im.
func (controller *TongKimController) tongKimIsTeamLeader() bool {
	bot := controller.bot
	if bot == nil {
		return false
	}
	leader, known := bot.organizer.ConfiguredTeamLeader()
	if !known || leader == "" {
		return true
	}
	return strings.EqualFold(bot.role, leader)
}

// tongKimLaneEvaluation quyết định bước kế trên tuyến tiến quân.
func (controller *TongKimController) tongKimLaneEvaluation(context TaskContext,
	camp uint8, position mapdata.Point) TaskEvaluation {

	bot := controller.bot
	isLeader := controller.tongKimIsTeamLeader()
	// THÀNH VIÊN CÓ ĐỘI CHỈ BÁM THEO ĐỘI TRƯỞNG, KHÔNG TỰ CHẠY TUYẾN.
	//
	// Nguyên tắc vận hành mục 11: "Chủ PT di chuyển còn các thành viên khác chỉ
	// theo sau... nếu trên đường tập hợp với chủ pt thấy địch cũng bỏ qua, chỉ
	// có chủ pt di chuyển mà thấy địch thì dừng lại đánh". Bản cũ cho MỌI bot tự
	// đi theo lane của số PT: đội hình bị xé thành sáu người đi sáu hướng, và
	// thành viên dừng đánh địch dọc đường thì càng không bao giờ về được cạnh
	// đội trưởng. Ở đây nhường hẳn làn di chuyển cho hệ thống follow (nó bám
	// đúng đội trưởng của server-team); việc ĐÁNH vẫn do phase6 tự quyết — địch
	// lọt vào tầm thì thành viên vẫn phản đòn tại chỗ mà không kéo chân rời đội
	// hình. Thành viên CHƯA CÓ đội thì chưa ai để bám: giữ nguyên luật cũ (tự đi
	// tuyến, gặp địch dừng đánh) để không ai đứng chết giữa đại doanh.
	if !isLeader && controller.tongKimInParty() &&
		controller.tongKimFollowOwnsMovement(context.Now) {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_follower_follows_leader",
			BlockReason:    "follow_leader_owns_movement",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	lane, ok := tongKimLaneForTeam(camp, bot.config.TeamNumber)
	if !ok {
		return taskNotApplicable("tong_kim_no_lane_for_camp")
	}
	// ĐỊCH TRƯỚC MẶT THÌ DỪNG LẠI ĐÁNH, KHÔNG ĐI TIẾP.
	//
	// Đây là luật vận hành đặt ra ("vừa đi vừa check xem có địch không, có thì
	// dừng đánh luôn"), và nó cũng là cách duy nhất đúng: một cánh quân chạy
	// xuyên qua đội hình địch mà không đánh thì vừa không ghi được điểm vừa
	// chết dọc đường.
	//
	// Buông lượt cho làn chiến đấu chứ không tự đánh ở đây: phase6 đã có đủ bộ
	// chọn mục tiêu, vòng chiêu và cổng ra đòn. Nhiệm vụ của tuyến chỉ là ĐỪNG
	// KÉO CHÂN ĐI trong lúc đó.
	if controller.tongKimEngageableTargetNearby(context.Now) {
		if bot.mover.Busy() {
			bot.mover.Stop(context.Now, "tong_kim_enemy_in_lane")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_lane_engage",
			BlockReason:    "phase6_combat_owns_actions",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	if _, _, found := controller.tongKimLaneWaypoint(lane, position); !found {
		// Hết tuyến: đã tới doanh địch. Đứng lại đánh chứ không quay đầu.
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_lane_complete",
			BlockReason:    "lane_end_reached",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	if bot.mover.Busy() {
		return taskMovementPolling(context, "tong_kim_lane_advance_pending")
	}
	return taskReady("tong_kim_lane_advance:" + lane.Name)
}

// tongKimMoveStep thực thi một lượt di chuyển.
func (controller *TongKimController) tongKimMoveStep(context TaskStepContext) TaskStepResult {
	bot := controller.bot
	if bot == nil || bot.world == nil || bot.mover == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "tong_kim_move_runtime_unavailable"}
	}
	camp := controller.authoritativeCamp()
	// [FIX_TK_TEAM_REBUILD 2026-09-04] Gửi gói lập đội TRƯỚC cổng `Self()`, đúng
	// cặp với nhánh cùng nhãn trong tongKimMoveEvaluation. Hai tầng phải hỏi
	// CÙNG một câu, nếu không reconcile bảo "có việc" mà step bảo "chưa biết
	// mình ở đâu" và task quay vòng vĩnh viễn (CLAUDE.md §5.2).
	//
	// Gói tổ đội không cần toạ độ và không cần làn di chuyển, nên nó nằm trên cả
	// claimMovementLease.
	if !controller.tongKimInParty() && controller.rearCampTeamCreateDue(context.Now) {
		return controller.stepRearCampCreateTeam(context.Now)
	}
	self, known := bot.world.Self()
	if !known || self.ID == 0 {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "tong_kim_self_position_unknown"}
	}
	position := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	// [FIX_TK_CAMP_PK 2026-09-04] Lượt READY từ battlefieldPKModeDue tới đây:
	// gửi gói cờ và trả lượt ngay. Đặt TRƯỚC claimMovementLease để lượt gửi cờ
	// không chiếm làn di chuyển của bot.
	if want, due, reason := controller.battlefieldPKModeDue(context.Now); due {
		return controller.stepBattlefieldPKMode(context.Now, want, reason)
	}
	bot.claimMovementLease(TaskIDFutureTKMove, context)
	if bot.mover.Busy() {
		bot.mover.Tick(context.Now)
		return bot.movementStepResult("tong_kim_move", context.Now)
	}

	if tongKimInRearCamp(camp, position) {
		// [FIX_REAR_CAMP_SELF_TEAM 2026-09-03] Chưa có đội thì lập đội TRƯỚC,
		// đừng đi tới cổng: không có đội thì cổng chỉ trả một hộp thoại rồi thôi.
		if !controller.tongKimInParty() {
			if controller.rearCampTeamCreateDue(context.Now) {
				return controller.stepRearCampCreateTeam(context.Now)
			}
			return TaskStepResult{Status: TaskStatusWaitingExternal,
				TriggerReason:  "tong_kim_gate_requires_party",
				BlockReason:    "rear_camp_gate_needs_team",
				NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
		}
		// ĐÍCH LÀ Ô TRAP, KHÔNG PHẢI ĐẠI DOANH.
		//
		// Cổng chỉ mở khi nhân vật GIẪM LÊN một ô trap. Nhắm vào Đại Doanh rồi
		// mong đường đi cắt qua trap là một phép tình cờ, và với phe Kim nó
		// trượt 18 ô — xem tongKimGateTrap. Nhắm thẳng vào ô trap thì việc mở
		// cổng không còn phụ thuộc hình dạng đường đi nữa.
		gate, found := tongKimNearestCell(tongKimGateTrap[camp], position)
		if !found {
			return TaskStepResult{Status: TaskStatusNotApplicable,
				TriggerReason: "tong_kim_no_gate_trap_point"}
		}
		// Đi bộ, không cưỡi ngựa: nhân vật phải ĐI QUA ô trap, và vành công
		// nhận phải nhỏ hơn một ô (32 MPS) để mover thật sự đặt chân lên nó
		// chứ không dừng ở rìa.
		if !bot.mover.GoToWithin(context.Now, gate, false, tongKimGateTrapRadiusMPS) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "tong_kim_gate_route_unavailable",
				BlockReason:    "next_eligible_at",
				NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
		}
		bot.log.Event("TONG_KIM_LEAVE_REAR_CAMP", "camp", camp,
			"x", gate.X, "y", gate.Y, "target", "gate_trap", "outbound", true)
		return bot.movementStepResult("tong_kim_move", context.Now)
	}

	// Thành viên có đội không tự chạy tuyến — bám đội trưởng qua follow. Phòng
	// khi step vẫn được gọi bởi một lượt READY giữ trước đó. Xem
	// tongKimLaneEvaluation.
	if !controller.tongKimIsTeamLeader() && controller.tongKimInParty() &&
		controller.tongKimFollowOwnsMovement(context.Now) {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_follower_follows_leader",
			BlockReason:    "follow_leader_owns_movement",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	lane, ok := tongKimLaneForTeam(camp, bot.config.TeamNumber)
	if !ok {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_no_lane_for_camp"}
	}
	waypoint, index, found := controller.tongKimLaneWaypoint(lane, position)
	if !found {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_lane_complete"}
	}
	// Giữ ngựa trên tuyến: đoạn đường dài và không có trap nào cần đi bộ.
	if !bot.mover.GoToWithin(context.Now, waypoint, true, tongKimWaypointRadiusMPS) {
		// [FIX_TK_LANE_PROGRESS 2026-09-03] TIẾN ĐỘ CHỈ TĂNG THÌ PHẢI CÓ ĐÁY
		// CHO ĐIỂM KHÔNG TỚI ĐƯỢC.
		//
		// Bản lặp hai điểm cũ tuy sai nhưng vẫn di chuyển, nên một điểm hỏng
		// đường không bao giờ lộ ra thành đứng im. Khi tiến độ chỉ tăng thì nó
		// lộ ra ngay: hỏng đường ở điểm N là đứng lại ở N mãi mãi, vì không còn
		// nhánh nào đề cử điểm khác. Đó là một vòng chờ không đáy, và tuyến
		// tiến quân thì không có ai bên ngoài mở nó ra hộ.
		//
		// Bỏ qua điểm hỏng là an toàn: các điểm chỉ là mốc dẫn đường tới doanh
		// địch, không phải trap phải giẫm — cổng duy nhất phải giẫm là trap Hậu
		// Doanh và nó nằm ở nhánh khác. Mất một mốc thì chặng sau dài hơn, chứ
		// tuyến không sai.
		controller.laneRouteFails++
		if controller.laneRouteFails >= tongKimLaneRouteFailCap {
			controller.laneRouteFails = 0
			// Bỏ qua theo ĐÚNG CHIỀU đang đi: rà ngược mà cộng 1 là quay đầu
			// tại chỗ rồi kẹt giữa hai điểm — đúng cái vòng lặp vừa gỡ.
			if controller.laneReverse {
				controller.laneProgress = index - 1
			} else {
				controller.laneProgress = index + 1
			}
			bot.log.Event("TONG_KIM_LANE_WAYPOINT_SKIPPED", "camp", camp,
				"lane", lane.Name, "waypoint_index", index,
				"waypoint_total", len(lane.Waypoints),
				"reason", "route_unavailable", "outbound", false)
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "tong_kim_lane_route_unavailable",
			BlockReason:    "next_eligible_at",
			NextEligibleAt: context.Now.Add(tongKimMovePollInterval)}
	}
	controller.laneRouteFails = 0
	sweep := "outbound"
	if controller.laneReverse {
		sweep = "sweep_back"
	}
	bot.log.Event("TONG_KIM_LANE_ADVANCE", "camp", camp, "lane", lane.Name,
		"waypoint_index", index, "waypoint_total", len(lane.Waypoints),
		"direction", sweep, "x", waypoint.X, "y", waypoint.Y, "outbound", true)
	return bot.movementStepResult("tong_kim_move", context.Now)
}

// tongKimLaneWaypoint trả điểm kế trên tuyến và GHI LẠI TIẾN ĐỘ.
//
// [FIX_TK_LANE_PROGRESS 2026-09-03] Đây là NGUỒN DUY NHẤT trả lời "đi điểm
// nào", dùng chung cho cả nhánh reconcile lẫn nhánh step. Hai tầng mà hỏi hai
// thước đo khác nhau cho cùng một sự thật là gốc của livelock: reconcile bảo
// "còn điểm để đi", step lại tính ra một điểm khác rồi quay đầu.
//
// Đổi cánh thì tiến độ về 0: số điểm đã qua của cánh cũ không nói gì về cánh
// mới.
func (controller *TongKimController) tongKimLaneWaypoint(lane tongKimLane,
	position mapdata.Point) (mapdata.Point, int, bool) {

	if controller == nil {
		return mapdata.Point{}, 0, false
	}
	if controller.laneProgressLane != lane.Name {
		controller.laneProgressLane = lane.Name
		controller.laneProgress = 0
		controller.laneReverse = false
	}
	step := 1
	if controller.laneReverse {
		step = -1
	}
	waypoint, index, found := tongKimLaneEntry(lane, position,
		tongKimWaypointRadiusMPS, controller.laneProgress, step)
	if !found {
		// [FIX_TK_LANE_SWEEP 2026-09-03] HẾT TUYẾN THÌ ĐẢO CHIỀU, KHÔNG ĐỨNG IM.
		//
		// Tuyến tiến quân là ĐƯỜNG DẪN, không phải đường ray một chiều. Coi
		// "hết tuyến" là trạng thái cuối sinh ra một thế trận hoà: rời Hậu
		// Doanh có 3 giây an toàn, thừa để chạy xuyên qua đội hình địch đang
		// tới, nên hai phe hoàn toàn có thể ĐỔI CHỖ cho nhau — Tống đứng ở
		// doanh Kim, Kim đứng ở doanh Tống — rồi cả hai cùng đứng yên vì bên
		// nào cũng đã "hết tuyến" và không còn ai quanh mình để đánh.
		//
		// Đảo chiều biến tuyến thành một đường tuần: rà ngược lại đúng những
		// điểm vừa đi qua, gặp ai đánh nấy, tới đầu tuyến thì quay ra. Địch có
		// lọt qua cũng bị bắt lại ở lượt rà kế tiếp.
		//
		// Quét lại NGAY trong nhịp này để không mất một lượt. Chỉ thử đúng một
		// lần: nếu chiều ngược cũng không ra điểm nào thì nhân vật đang đứng
		// trong vành của mọi điểm — chuyện không xảy ra với tuyến thật, nhưng
		// vẫn phải chặn để không thành vòng lặp.
		controller.laneReverse = !controller.laneReverse
		if controller.laneReverse {
			controller.laneProgress = len(lane.Waypoints) - 1
			step = -1
		} else {
			controller.laneProgress = 0
			step = 1
		}
		waypoint, index, found = tongKimLaneEntry(lane, position,
			tongKimWaypointRadiusMPS, controller.laneProgress, step)
	}
	controller.laneProgress = index
	return waypoint, index, found
}

// tongKimResetLaneProgress đưa tiến độ tuyến về đầu.
//
// Gọi khi nhân vật đứng trong Hậu Doanh: đó vừa là lúc mới vào trận, vừa là
// lúc vừa chết và được server thả về. Cả hai đều phải đi lại tuyến từ điểm
// đầu, vì nhân vật đã bị kéo về sau vạch xuất phát.
func (controller *TongKimController) tongKimResetLaneProgress() {
	if controller == nil {
		return
	}
	controller.laneProgress = 0
	controller.laneProgressLane = ""
	controller.laneRouteFails = 0
	controller.laneReverse = false
}

// tongKimInParty đọc tổ đội bằng đúng thước mà server dùng ở cổng:
// GetTeamMemberList() phải trả về danh sách khác rỗng.
// noteRearCampGateBlocked ghi ra ĐÚNG lý do nhân vật còn đứng trong Hậu Doanh.
//
// VÌ SAO PHẢI LÀ MỘT SỰ KIỆN RIÊNG, KHÔNG DỰA VÀO TASK_STATE_CHANGE.
//
// Cổng này chỉ lộ ra qua block_reason=rear_camp_gate_needs_team trên
// TASK_STATE_CHANGE, mà TASK_STATE_CHANGE nay đã chuyển sang lấy mẫu khi hạm
// đội lớn (xem clampLogVolumeToFleetSize). Không có dòng riêng thì lượt soak
// sau sẽ MẤT HẲN bằng chứng của mục 9 — đúng cái bẫy "thiếu một dòng log không
// chứng minh code path không chạy".
//
// Số đo của lượt 02/09/2026: 41 nhân vật vào được chiến trường map 1638, và CẢ
// 41 dừng ở đây với 0 dòng tong_kim_gate_rest và 0 dòng
// tong_kim_leave_rear_camp — tức không một ai qua nổi cổng đầu tiên. Chốt bên
// server là tbCampBase:_BaseToOuter (mission/battle/battle_trap.lua:69):
// GetTeamMemberList() rỗng thì trả hộp thoại rồi thôi.
//
// Nguyên nhân gốc nằm ở TRÊN: chỉ 41 trong 300 nhân vật tới được chiến trường,
// nên đồng đội của một PT gần như không bao giờ có mặt đủ để lập đội. Dòng này
// là thước đo để lượt sau phân biệt "không có đồng đội ở đây" với "có đồng đội
// mà không lập được đội" — team_size và members_here trả lời đúng câu đó.
//
// Ghi mỗi tongKimGateLogInterval một dòng cho mỗi nhân vật: cổng được hỏi lại
// mỗi tongKimMovePollInterval, mà một trận kéo dài hàng chục phút.
func (controller *TongKimController) noteRearCampGateBlocked(now time.Time) {
	if controller == nil || controller.bot == nil {
		return
	}
	if !controller.rearCampGateLoggedAt.IsZero() &&
		now.Sub(controller.rearCampGateLoggedAt) < tongKimGateLogInterval {
		return
	}
	controller.rearCampGateLoggedAt = now
	teamSize, membersHere := 0, 0
	if controller.bot.team != nil {
		members := controller.bot.team.Members()
		teamSize = len(members)
		if controller.bot.world != nil {
			for _, member := range members {
				if member.PlayerID == 0 {
					continue
				}
				if _, visible := controller.bot.world.EntityByPlayerID(member.PlayerID); visible {
					membersHere++
				}
			}
		}
	}
	waited := time.Duration(0)
	if !controller.rearCampSince.IsZero() {
		waited = now.Sub(controller.rearCampSince)
	}
	controller.bot.log.Event("TONG_KIM_REAR_CAMP_GATE_BLOCKED",
		"reason", "rear_camp_gate_needs_team",
		"team_size", teamSize, "members_here", membersHere,
		"waited_seconds", int64(waited.Seconds()),
		"map_id", controller.bot.world.MapTemplateID(),
		"hint", "battle_trap.lua:_BaseToOuter doi GetTeamMemberList() khong rong",
		"outbound", false)
}

// [FIX_REAR_CAMP_SELF_TEAM 2026-09-03] Hằng số của đường tự lập đội.
const (
	// tongKimRearCampInviteGrace là quãng NHƯỜNG cho lời mời của đội trưởng
	// cấu hình trước khi một thành viên tự lập đội riêng.
	//
	// Đường mời có chạy thật — 220 dòng TEAM_JOINED trên chiến trường
	// 03/09/2026 — nên phải cho nó cơ hội trước, nếu không mỗi người một đội
	// một mình và PT cấu hình tan luôn. Nhưng nó KHÔNG được là hạn vô hạn:
	// 3.845 lần chặn / 295 nhân vật là cái giá của việc chờ mãi.
	//
	// 20 giây: dài hơn một vòng mời-đáp (lời mời sống 180-360 giây phía server,
	// nhịp trả lời của bot tính bằng giây) và vẫn còn kịp trong một trận 45 phút.
	tongKimRearCampInviteGrace = 20 * time.Second
	// tongKimRearCampCreateGap là nhịp lùi giữa hai gói lập đội.
	tongKimRearCampCreateGap = 8 * time.Second
	// tongKimRearCampCreateAttempts là số lần gửi tối đa trong MỘT LÔ. Server im
	// lặng thì dừng lô, không quay vòng mãi — §4 checklist chống spam.
	tongKimRearCampCreateAttempts = 3
	// [FIX_REAR_CAMP_RETRY_WINDOW 2026-09-04] tongKimRearCampCreateBatchGap là
	// quãng nghỉ giữa hai LÔ. Hết lô thì nghỉ, rồi được thử lại — thay cho trần
	// TUYỆT ĐỐI của bản trước.
	//
	// Vì sao trần tuyệt đối là sai: hết 3 lần là rearCampTeamCreateDue trả false
	// VĨNH VIỄN, và từ đó phía bot không còn đường nào ra khỏi Hậu Doanh. Đáy
	// duy nhất còn lại nằm ở server — watchdog mission/battle/mission.lua:619-626
	// đẩy người chơi ra sau Battle.TIME_PLAYER_STAY = 180 giây (define.lua:18),
	// và nó chỉ chạy cho người ở state 2 với nFightState == 0. Đo trên log
	// 03/09/2026: 3.845 lần tự chặn ở cổng trên 295 nhân vật, 100% team_size=0.
	//
	// Vì sao lô 60 giây là an toàn về tải: 3 gói mỗi 60 giây cho mỗi nhân vật,
	// nhân 300 = 15 gói/giây ở tình huống xấu nhất, và chỉ trong lúc còn kẹt —
	// gói lập đội là gói native (gsteam.BuildCreate), KHÔNG đi qua cầu Lua.
	// Ngay khi có đội thì rearCampTeamCreateDue tắt ở nhánh SnapshotKnown phía
	// trên và cả lô dừng hẳn.
	//
	// Đây KHÔNG phải "cổng đo bằng đồng hồ" của CLAUDE.md §5.6: đồng hồ ở đây
	// không MỞ một cổng đang đóng để cho qua một việc nguy hiểm, nó chỉ cấp lại
	// ngân sách cho một việc vốn phải làm cho tới khi thành công.
	tongKimRearCampCreateBatchGap = 60 * time.Second
)

// rearCampTeamCreateDue trả lời: đã tới lúc TỰ gửi gói lập tổ đội chưa?
//
// Đội trưởng cấu hình: NGAY. Nó là người phải dựng đội để đồng đội có chỗ vào,
// nên không có lý do gì để nó chờ ai.
//
// Thành viên: nhường tongKimRearCampInviteGrace cho lời mời của đội trưởng
// trước đã. Hết quãng đó mà vẫn chưa vào được đội nào thì tự lập — server chỉ
// đòi GetTeamMemberList() khác nil (battle_trap.lua:69-73), và khối đòi đội
// đông hơn ở dòng 87-93 đã bị comment out, nên một đội một người là hợp lệ.
// Vào trận đánh được vẫn hơn đứng trong Hậu Doanh ghi 0 điểm.
func (controller *TongKimController) rearCampTeamCreateDue(now time.Time) bool {
	if controller == nil || controller.bot == nil || controller.bot.team == nil {
		return false
	}
	// Chưa biết trạng thái đội thì CHƯA kết luận là không có đội. Đây đúng là
	// bẫy "chưa biết ≠ không có": log 03/09 có 127 dòng
	// TEAM_SNAPSHOT_ASSUMED_SOLO reason=apply_info_no_response.
	if !controller.bot.team.SnapshotKnown() {
		return false
	}
	if controller.rearCampNoTeamSince.IsZero() {
		controller.rearCampNoTeamSince = now
	}
	if !controller.tongKimIsTeamLeader() &&
		now.Sub(controller.rearCampNoTeamSince) < tongKimRearCampInviteGrace {
		return false
	}
	// [FIX_REAR_CAMP_RETRY_WINDOW 2026-09-04] Hết lô thì NGHỈ, không phải BỎ.
	//
	// HÀM NÀY KHÔNG ĐƯỢC CÓ TÁC DỤNG PHỤ. Nó được gọi từ CẢ reconcile (dòng
	// ~164) lẫn step (~417); một bộ đếm bị đặt lại ở đây sẽ làm hai tầng nhìn
	// thấy hai sự thật khác nhau — đúng cái bẫy CLAUDE.md §5.2 đã gây livelock ở
	// vòng trước. Việc đặt lại bộ đếm nằm trong stepRearCampCreateTeam.
	if controller.rearCampCreateAttempts >= tongKimRearCampCreateAttempts {
		return controller.rearCampCreateBatchExpired(now)
	}
	if !controller.rearCampCreateSentAt.IsZero() &&
		now.Sub(controller.rearCampCreateSentAt) < tongKimRearCampCreateGap {
		return false
	}
	return true
}

// [FIX_TK_TEAM_REBUILD 2026-09-04] noteTeamPresent trả ngân sách lập đội về
// nguyên vẹn mỗi khi bot THẬT SỰ có đội.
//
// MẤT ĐỘI LÀ MỘT SƯỜN, KHÔNG PHẢI MỘT MỨC. Bản trước đếm "đã gửi bao nhiêu gói
// lập đội" trên toàn bộ trận: hết 3 lần là tụt xuống nhịp 60 giây một gói, và
// nó không bao giờ hồi lại. Nhưng trong Tống Kim, mất đội KHÔNG phải một sự
// việc — nó là một chuỗi sự việc riêng biệt, mỗi lần một đồng đội báo danh:
//
//	mission/battle/mission.lua:235  mỗi lượt OnJoin gọi TeamApplyLeave() cho
//	                                CHÍNH người vừa vào
//
// Đo trên log 04/09/2026: 242 lượt REGISTER trả JOINED rải suốt 20:50-20:52, và
// TEAM_MEMBER_LEFT trong ba phút đó là 305 / 404 / 210 dòng. Nghĩa là một PT
// sáu người bị bào dần từng người, mỗi người một thời điểm khác nhau — và mỗi
// lần như thế là một sự việc MỚI đáng được cấp lại ngân sách, chứ không phải
// lần thử lại thứ tư của cùng một thất bại.
//
// Vì thế: có đội thì xoá sổ; mất đội lần sau là bắt đầu lại từ đầu, kèm cả
// quãng nhường lời mời của đội trưởng.
func (controller *TongKimController) noteTeamPresent() {
	if controller == nil {
		return
	}
	controller.rearCampNoTeamSince = time.Time{}
	controller.rearCampCreateAttempts = 0
	controller.rearCampCreateSentAt = time.Time{}
}

// [FIX_REAR_CAMP_RETRY_WINDOW 2026-09-04] rearCampCreateBatchExpired cho biết
// lô gửi vừa rồi đã nghỉ đủ lâu để được cấp lại ngân sách chưa. Thuần đọc.
func (controller *TongKimController) rearCampCreateBatchExpired(now time.Time) bool {
	if controller == nil || controller.rearCampCreateSentAt.IsZero() {
		return false
	}
	return now.Sub(controller.rearCampCreateSentAt) >= tongKimRearCampCreateBatchGap
}

// stepRearCampCreateTeam gửi đúng MỘT gói lập tổ đội rồi lùi nhịp.
func (controller *TongKimController) stepRearCampCreateTeam(now time.Time) TaskStepResult {
	bot := controller.bot
	// [FIX_REAR_CAMP_RETRY_WINDOW 2026-09-04] Đây là nơi DUY NHẤT cấp lại ngân
	// sách cho lô mới — cùng một hàm với nơi tiêu ngân sách đó.
	if controller.rearCampCreateAttempts >= tongKimRearCampCreateAttempts &&
		controller.rearCampCreateBatchExpired(now) {
		controller.rearCampCreateAttempts = 0
		if bot != nil && bot.log != nil {
			bot.log.Event("TONG_KIM_REAR_CAMP_CREATE_BATCH_RESET",
				"batch_gap_seconds", int64(tongKimRearCampCreateBatchGap.Seconds()),
				"waited_seconds", int64(now.Sub(controller.rearCampNoTeamSince).Seconds()))
		}
	}
	if bot == nil || bot.send == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "tong_kim_rear_camp_no_sender"}
	}
	packet := gsteam.BuildCreate()
	if err := bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "tong_kim_rear_camp_create_throttled",
				NextEligibleAt: now.Add(tongKimMovePollInterval)}
		}
		controller.rearCampCreateAttempts++
		controller.rearCampCreateSentAt = now
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason:  "tong_kim_rear_camp_create_failed",
			BlockReason:    err.Error(),
			NextEligibleAt: now.Add(tongKimRearCampCreateGap)}
	}
	controller.rearCampCreateAttempts++
	controller.rearCampCreateSentAt = now
	controller.bot.log.Event("TONG_KIM_REAR_CAMP_TEAM_CREATE_SENT",
		"attempt", controller.rearCampCreateAttempts,
		"is_configured_leader", controller.tongKimIsTeamLeader(),
		"waited_seconds", int64(now.Sub(controller.rearCampNoTeamSince).Seconds()),
		"bytes", len(packet), "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason:    "tong_kim_rear_camp_create_ack_pending",
		BlockReason:      "team_create_ack_pending",
		NextEligibleAt:   now.Add(tongKimRearCampCreateGap),
		PendingOperation: "tong_kim:rear_camp_team_create"}
}

// [FIX_TK_CAMP_PK 2026-09-04] battlefieldPKModeDue trả lời: cờ PK Chiến
// Trường của nhân vật có cần gửi không, và muốn mode nào.
//
//   - ACTIVE: muốn CAMP, trừ khi server đã xác nhận CAMP (PKModeConfirmed đọc
//     đúng cờ 3 bit thấp của PLAYER_SYNC — knpc.cpp:5637-5642) hoặc lượt đánh
//     trả đang giữ cờ (hai bên cùng gửi là đá nhau — cùng luật với
//     ensureBossPKMode của worldboss).
//   - Hết trận (campPKConfirmedAt đã đặt từ lần ACTIVE, mode chưa về Practice):
//     muốn PRACTICE, nhưng chỉ sau floor 185 giây vì server từ chối trả sớm hơn
//     (kplayerpk.cpp:476, mặc định 180 s).
//
// Gọi ở CẢ reconcile lẫn step để hai bên không tự mâu thuẫn (một sự thật, một
// hàm — bẫy số 2 trong CLAUDE.md §5).
func (controller *TongKimController) battlefieldPKModeDue(now time.Time) (uint8, bool, string) {
	if controller == nil || controller.bot == nil || controller.bot.send == nil ||
		controller.bot.world == nil {
		return 0, false, ""
	}
	self, known := controller.bot.world.Self()
	if !known || self.ID == 0 {
		return 0, false, ""
	}
	if controller.phase() == "ACTIVE" {
		if controller.bot.selfDefense != nil &&
			controller.bot.selfDefense.PKModeConfirmed(gspk.StateCamp) {
			if controller.campPKConfirmedAt.IsZero() {
				controller.campPKConfirmedAt = now
			}
			return 0, false, ""
		}
		if controller.bot.selfDefense != nil && controller.bot.selfDefense.retaliationFresh(now) {
			return 0, false, ""
		}
		mapID := controller.bot.world.MapTemplateID()
		if mapID != controller.campPKMapID {
			controller.campPKMapID = mapID
			controller.campPKAttempts = 0
			controller.campPKSentAt = time.Time{}
		}
		if controller.campPKAttempts >= tongKimPKModeAttempts {
			return 0, false, ""
		}
		if !controller.campPKSentAt.IsZero() && now.Sub(controller.campPKSentAt) < tongKimPKModeRetry {
			return 0, false, ""
		}
		return gspk.StateCamp, true, "tong_kim_pk_camp_due"
	}
	// Hết trận: chỉ lo trả cờ khi chính bot đã bật CAMP cho trận này.
	if controller.campPKConfirmedAt.IsZero() {
		return 0, false, ""
	}
	if !self.HasPKMode || self.PKMode == gspk.StatePractice {
		// Đã về Luyện Công (server tự trả hoặc người khác gửi): xoá trạng thái
		// để sự kiện kế tiếp mở vòng mới.
		controller.campPKConfirmedAt = time.Time{}
		controller.campPKAttempts = 0
		controller.campPKSentAt = time.Time{}
		controller.campPKRestoreAttempts = 0
		controller.campPKRestoreSentAt = time.Time{}
		return 0, false, ""
	}
	if controller.bot.selfDefense != nil && controller.bot.selfDefense.retaliationFresh(now) {
		return 0, false, ""
	}
	if now.Sub(controller.campPKConfirmedAt) < tongKimPKRestoreFloor {
		return 0, false, ""
	}
	if controller.campPKRestoreAttempts >= tongKimPKRestoreAttempt {
		return 0, false, ""
	}
	if !controller.campPKRestoreSentAt.IsZero() &&
		now.Sub(controller.campPKRestoreSentAt) < tongKimPKRestoreRetry {
		return 0, false, ""
	}
	return gspk.StatePractice, true, "tong_kim_pk_restore_due"
}

// stepBattlefieldPKMode gửi đúng MỘT gói c2s_playerpk_extend cho lượt này.
// Server trả lời mọi yêu cầu bằng PK_NORMAL_FLAG_SYNC (kplayerpk.cpp:508-518),
// nên trạng thái xác nhận nằm ở PKModeConfirmed của nhịp sau, không phải ở đây.
func (controller *TongKimController) stepBattlefieldPKMode(now time.Time, want uint8,
	reason string) TaskStepResult {
	packet := gspk.BuildFlag(want)
	if packet == nil {
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "tong_kim_pk_mode_invalid"}
	}
	if err := controller.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "tong_kim_pk_mode_throttled",
				NextEligibleAt: now.Add(tongKimPKModeRetry)}
		}
		if want == gspk.StateCamp {
			controller.campPKAttempts++
		} else {
			controller.campPKRestoreAttempts++
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "tong_kim_pk_mode_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(tongKimPKModeRetry)}
	}
	if want == gspk.StateCamp {
		controller.campPKSentAt = now
		controller.campPKAttempts++
	} else {
		controller.campPKRestoreSentAt = now
		controller.campPKRestoreAttempts++
	}
	controller.bot.log.Event("TONG_KIM_PK_MODE_SENT", "want", want, "reason", reason,
		"outbound", true)
	return TaskStepResult{Status: TaskStatusCooldown,
		TriggerReason:  "tong_kim_pk_mode_sent",
		NextEligibleAt: now.Add(tongKimPKModeRetry)}
}

func (controller *TongKimController) tongKimInParty() bool {
	bot := controller.bot
	if bot == nil || bot.team == nil {
		return false
	}
	return bot.team.InTeam()
}

// tongKimGateRestReady trả lời "đã nghỉ đủ 5 giây chưa", đo từ lần cuối nhân
// vật xuất hiện ở Hậu Doanh.
//
// Mốc đo là lần đầu tiên bot THẤY mình đứng trong Hậu Doanh, chứ không phải một
// đồng hồ riêng: server tính nBackTime từ lúc nó đặt nhân vật xuống đó, và đó
// đúng là lúc bot bắt đầu quan sát thấy mình ở trong vành.
func (controller *TongKimController) tongKimGateRestReady(now time.Time) (bool, time.Duration) {
	if controller.rearCampSince.IsZero() {
		controller.rearCampSince = now
	}
	wait := time.Duration(tongKimDeathWaitSeconds) * time.Second
	elapsed := now.Sub(controller.rearCampSince)
	if elapsed >= wait {
		return true, 0
	}
	return false, wait - elapsed
}

// tongKimEngageableTargetNearby cho biết có đáng dừng chân lại đánh không.
//
// Thứ tự ưu tiên do vận hành chốt và khớp với bảng điểm của server:
//
//	người chơi / bot phe địch  >  Đại Tướng, Nguyên Soái  >  (bỏ qua mọi NPC khác)
//
// Sĩ tốt, hiệu uý, thống lĩnh và phó tướng không có dòng điểm nào trong
// marshal.lua, nên dừng lại giết chúng là đổi thời gian lấy số không.
func (controller *TongKimController) tongKimEngageableTargetNearby(now time.Time) bool {
	bot := controller.bot
	if bot == nil || bot.world == nil {
		return false
	}
	plan, status, _ := bot.phase6CombatCastPlan(bot.snapshots.Capture(bot, now, bot.generation), now)
	if status != TaskStatusReady || plan.Target.ID == 0 {
		return false
	}
	if plan.Target.Kind == 1 {
		// Người chơi: ưu tiên cao nhất, luôn dừng lại đánh.
		return true
	}
	return tongKimPriorityNpc(controller.authoritativeCamp(), plan.Target.TemplateID)
}

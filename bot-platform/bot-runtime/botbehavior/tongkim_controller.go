package botbehavior

import (
	"fmt"
	"hash/fnv"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	tongKimPollInterval    = 500 * time.Millisecond
	tongKimInspectInterval = 2 * time.Second
	// [FIX_TK_NATIVE_ACTIVE 2026-09-04] NHỊP HỎI TRONG PHA BÁO DANH.
	//
	// Bản trước để 10-15 giây vì gói INSPECT là đường DUY NHẤT biết trận đã bắt
	// đầu. Nay controller.phase() đọc được mốc mở trận từ hai dấu vết nguyên bản
	// mà OnTimer_SignupEnd để lại trên chính nhân vật (bị dời ra Đại Doanh, và
	// m_FightMode bật), nên gói INSPECT chỉ còn là đường dự phòng.
	//
	// Vì sao 10-15 giây là quá dày: đo trên log 04/09/2026, cửa sổ báo danh
	// 20:51:00-20:59:59 với 297 nhân vật cùng chờ, nhịp đó sinh 11.436 lệnh
	// INSPECT trong 539 giây = 21,2 lệnh/giây. Trần cầu ops của CLAUDE.md §3 là
	// 8 lệnh mỗi 3 giây cho TOÀN HẠM ĐỘI = 2,67/giây, và mỗi lệnh chạy Lua
	// trong luồng chính 18 FPS của GameServer.
	//
	// 90-150 giây, rải theo băm vai, cho 297 nhân vật ra 297/120 = 2,5 lệnh/giây
	// — vừa dưới trần. Độ trễ nhận biết mở trận KHÔNG tăng theo: nó nay do hai
	// dấu vết nguyên bản quyết định, chỉ mất đúng một nhịp lập lịch.
	tongKimActiveInspectMin = 90 * time.Second
	tongKimActiveInspectMax = 150 * time.Second

	// [FIX_TK_NATIVE_ACTIVE 2026-09-04] CỬA SỔ SIẾT NHỊP QUANH MỐC MỞ TRẬN.
	//
	// Nhịp thưa 90-150 giây ở trên là an toàn CHỈ KHI bằng chứng nguyên bản tới
	// nơi. Mà chính bộ log này cho thấy ảnh chụp của bản thân bot hay thiếu
	// (10.885/11.136 dòng BOT_STATS mang fight_mode=-1). Không có lưới thứ hai
	// thì trường hợp xấu là bot biết trận mở muộn 150 giây — TỆ HƠN bản cũ.
	//
	// Server mở trận đúng Battle.TIMER_SIGNUP = GAME_FPS*60*10 sau khi mở báo
	// danh (mission/battle/define.lua:10), tức ReserveAt + 10 phút. Quanh mốc đó
	// nhịp siết lại; ngoài nó thì thưa.
	//
	// Vì sao không siết về 10-15 giây như bản cũ: cửa sổ này rộng 4 phút chứ
	// không phải 10, và 25-40 giây cho 297 nhân vật ra 297/32 = 9,3 lệnh/giây
	// trong 4 phút = ~1.700 lệnh, so với 11.436 lệnh của bản cũ. Bằng chứng
	// nguyên bản vẫn là đường chính; đây chỉ là lưới đỡ.
	tongKimStartWatchBefore = 1 * time.Minute
	tongKimStartWatchAfter  = 3 * time.Minute
	tongKimSignupDuration   = 10 * time.Minute
	tongKimStartInspectMin  = 25 * time.Second
	tongKimStartInspectMax  = 40 * time.Second

	// tongKimBattleInspectMin/Max là nhịp hỏi lại KHI TRẬN ĐÃ ĐÁNH (pha ACTIVE).
	// Việc duy nhất còn lại của nó là nhận ra trận đóng, nên nhịp phải thưa hơn
	// hẳn nhịp chờ báo danh. Xem activeInspectInterval để biết số đo.
	tongKimBattleInspectMin = 60 * time.Second
	tongKimBattleInspectMax = 90 * time.Second
	tongKimSendTimeout      = 8 * time.Second
	tongKimRetryInterval    = 2 * time.Second
	tongKimBusyRetryBase    = 3 * time.Second
	tongKimBusyRetryCap     = 30 * time.Second

	// tongKimSignupTravelInterval là quãng nghỉ SAU LƯỢT ĐẦU xin đi tới điểm báo
	// danh; mỗi lượt hỏng lại nhân đôi, chặn trên ở tongKimSignupTravelCap.
	//
	// Mỗi nhân vật chỉ cần đi MỘT lần cho mỗi trận: lượt đầu thành công thì
	// server trả MOVED và nhánh này không chạy nữa. Con số chỉ chặn trường hợp
	// lượt đi hỏng — và chính trường hợp đó đã xảy ra suốt 11 phút ngày
	// 02/09/2026, nên nhịp phẳng 10 giây trở thành hành vi MẶC ĐỊNH chứ không
	// phải ngoại lệ: 1.380 gói mỗi phút cho cả hạm đội.
	tongKimSignupTravelInterval = 10 * time.Second

	// tongKimSignupTravelCap là trần của nhịp lùi trên.
	//
	// 60 giây giữ tổng tải ở 300/60 = 5 gói mỗi giây cho toàn hạm đội kể cả khi
	// mọi nhân vật đều kẹt, và vẫn đủ dày để bắt kịp cửa sổ báo danh — cửa sổ đó
	// tính bằng phút, không phải bằng giây.
	tongKimSignupTravelCap = 60 * time.Second

	// tongKimGateLogInterval là nhịp ghi TONG_KIM_REAR_CAMP_GATE_BLOCKED cho mỗi
	// nhân vật. Cổng được hỏi lại mỗi tongKimMovePollInterval nhưng một trận kéo
	// dài hàng chục phút, nên 30 giây là đủ dày để dựng lại dòng thời gian mà
	// không thành một nguồn ngập log mới.
	tongKimGateLogInterval = 30 * time.Second

	// tongKimTeamCreateRetry là giãn cách giữa hai lệnh lập tổ đội. Server trả
	// lời gần như tức thì (s2c team create result), nên 5 giây vừa đủ để một
	// biên nhận muộn về trước lần thử sau mà không thành nguồn gói lặp.
	tongKimTeamCreateRetry = 5 * time.Second
	tongKimWatchdog        = 2 * time.Minute
)

var tongKimTaskIDs = [...]TaskID{
	TaskIDFutureTKCreateTeam,
	TaskIDFutureTKRegister,
	TaskIDFutureTKMove,
	TaskIDFutureTKCombat,
	TaskIDFutureTKReward,
}

type TongKimController struct {
	bot                     *Bot
	send                    Sender
	reward                  tongKimRewardState
	leaderRegroupRun        string
	leaderRegroupSeq        uint64
	leaderRegroupObservedAt time.Time
	// [FIX_TK_RANDOM_SIDE 2026-09-09] Phe nhiệm vụ không phải hướng bản đồ:
	// mỗi trận đảo 1/3 ngẫu nhiên. Cache này có bản lưu daily.extra theo run.
	movementSide             uint8
	movementSideRun          string
	movementSideEpoch        uint64
	movementSidePersistedKey string
	movementSideSource       string

	window            gsactivity.Window
	callback          gsscript.TongKimCallback
	hasReply          bool
	waiting           string
	waitingTask       TaskID
	deadline          time.Time
	nextPoll          time.Time
	retryAt           time.Time
	retries           int
	staleSignupDialog bool

	// travelAt là đồng hồ RIÊNG của lượt đi tới điểm báo danh.
	//
	// Không được dùng chung retryAt với lượt truy vấn. Bộ lập lịch chạy MỘT tác
	// vụ mỗi nhịp theo ưu tiên (runOneReconciled), mà FUTURE_TK_CREATE_TEAM
	// (2010) đứng trên FUTURE_TK_REGISTER (2000). Dùng chung một mốc thì cứ tới
	// hạn là truy vấn giành lượt trước, câu trả lời WINDOW_CLOSED lại đẩy mốc ra
	// xa, và lượt đi KHÔNG BAO GIỜ tới phiên — đúng cái vòng khoá mà bản vá này
	// sinh ra để phá.
	travelAt time.Time

	// travelBackoff là quãng nghỉ SẼ DÙNG cho lượt đi kế tiếp. Nhân đôi sau mỗi
	// lượt gửi, chặn trên ở tongKimSignupTravelCap, và reset về 0 khi trận đổi
	// hoặc khi server đã chuyển được nhân vật đi.
	travelBackoff time.Duration

	// signup giữ chuỗi thoại báo danh bằng truyền tống phù. Xem
	// tongkim_signup_talisman.go.
	signup tongKimSignupTalisman

	// [FIX_TK_LANE_PROGRESS 2026-09-03] laneProgress là SỐ ĐIỂM ĐÃ CHECK-IN
	// trên tuyến tiến quân, tức chỉ số điểm đang đi tới. Nó chỉ tăng.
	//
	// Bản trước không giữ trạng thái nào: nó suy ra "đã tới đâu" bằng cách quét
	// từ đầu tuyến và lấy điểm ĐẦU TIÊN còn XA vị trí hiện tại. Cách đó chỉ
	// đúng đúng một lần, lúc còn đứng ở Hậu Doanh. Đi tới wp0 xong thì wp1 xa
	// nên đi wp1; đứng ở wp1 thì wp0 LẠI XA nên quay về wp0. Vòng qua lại vô
	// hạn giữa hai điểm đầu, không bao giờ chạm điểm thứ ba.
	//
	// Đo trên log 03/09/2026, 16.088 dòng TONG_KIM_LANE_ADVANCE: waypoint_index
	// bằng 0 đúng 8.142 lần, bằng 1 đúng 7.946 lần, và bằng 2 trở lên ĐÚNG 0
	// lần trên cả bốn cánh — trong khi mỗi cánh có 9 tới 11 điểm.
	//
	// laneProgressLane giữ tên cánh mà tiến độ này thuộc về, để đổi cánh là
	// tiến độ về 0 chứ không mang sang tuyến khác.
	laneProgress     int
	laneProgressLane string
	// laneReverse cho biết đang RÀ NGƯỢC về đầu tuyến thay vì tiến về doanh
	// địch. Hết tuyến thì đảo chiều chứ không đứng im — xem tongKimLaneWaypoint.
	laneReverse bool
	// laneRouteFails đếm số lần LIÊN TIẾP không dựng được đường tới điểm hiện
	// tại. Đủ tongKimLaneRouteFailCap lần thì bỏ qua điểm đó và tiến sang điểm
	// kế — đáy chống đứng im, xem chỗ gọi trong tongKimLaneStep.
	laneRouteFails int

	// [FIX_TK_CAMP_PK 2026-09-04] Trạng thái cờ PK Chiến Trường cho Tống Kim.
	//
	// Engine đòi CẢ HAI bên phải m_FightMode=1 (knpcrelation.cpp:275) VÀ theo
	// ma trận PK mode: một người còn PRACTISE (mode 0) thì KHÔNG BAO GIỜ là địch
	// (knpcrelation.cpp:466-469 client / 599-602 server); CAMP vs CAMP khác
	// m_CurrentCamp mới là địch (476-486 / 609-618). Server chỉ bật FightMode
	// (mission.lua:OnTimer_SignupEnd), KHÔNG ai đặt PK mode hộ — nên bot phải
	// tự gửi c2s PK CAMP khi trận mở, và trả về LUYỆN CÔNG khi trận đóng
	// (SetNormalPKState về Practice cần đủ PKStateChangeLimitTime 180 giây,
	// kplayerpk.cpp:476 + kplayerpksetting.cpp:56-57).
	campPKSentAt          time.Time
	campPKConfirmedAt     time.Time
	campPKAttempts        int
	campPKMapID           int32
	campPKRestoreAttempts int
	campPKRestoreSentAt   time.Time

	// rearCampGateLoggedAt giữ nhịp cho TONG_KIM_REAR_CAMP_GATE_BLOCKED, dòng
	// duy nhất còn nói được vì sao nhân vật kẹt trong Hậu Doanh sau khi sổ ghi
	// của bộ lập lịch chuyển sang lấy mẫu. Xem noteRearCampGateBlocked.
	rearCampGateLoggedAt time.Time

	// rearCampSince là lần đầu bot quan sát thấy mình đứng trong Hậu Doanh.
	// Đó là mốc đo cho hạn nghỉ 5 giây của cổng; xem tongKimGateRestReady.
	rearCampSince time.Time

	// [FIX_REAR_CAMP_SELF_TEAM 2026-09-03] Mốc và bộ đếm cho đường TỰ LẬP ĐỘI
	// trong Hậu Doanh. Xem rearCampTeamCreateDue.
	//
	// rearCampNoTeamSince là lần đầu bot thấy mình đứng trong Hậu Doanh mà
	// KHÔNG có tổ đội. Đây là mốc của quãng nhường cho lời mời của đội trưởng
	// cấu hình, không phải một hạn chung.
	rearCampNoTeamSince time.Time
	// rearCampCreateSentAt / rearCampCreateAttempts là nhịp lùi của gói lập đội.
	// Server có thể im lặng, nên phải có trần chứ không gửi mãi.
	rearCampCreateSentAt   time.Time
	rearCampCreateAttempts int
	// [FIX_TK_LEADER_ONLY_TEAM 2026-09-04] Nhịp mời đồng đội của ĐỘI TRƯỞNG sau
	// khi đã lập đội trong Hậu Doanh. rearCampInviteRounds đếm số VÒNG mời đã
	// gửi (mỗi vòng một lượt qua danh sách PT), không đếm số gói — nhờ vậy trần
	// không phụ thuộc quy mô PT.
	rearCampInviteAt     time.Time
	rearCampInviteRounds int
}

func NewTongKimController(bot *Bot, send Sender) *TongKimController {
	return &TongKimController{bot: bot, send: send}
}

func (controller *TongKimController) HandleScriptCallback(event gsscript.CallbackEvent,
	now time.Time) bool {

	if controller == nil {
		return false
	}
	callback, matched, err := gsscript.ParseTongKimCallback(event)
	if !matched {
		return false
	}
	if err != nil {
		controller.event("TONG_KIM_CALLBACK_REJECTED", "error", err)
		return true
	}
	window, selected := controller.occurrenceWindow()
	if !selected || callback.Occurrence != window.OccurrenceID ||
		callback.ScheduleRevision != window.ScheduleRevision {
		controller.event("TONG_KIM_CALLBACK_IGNORED", "reason", "occurrence_mismatch",
			"callback_occurrence", callback.Occurrence,
			"callback_schedule_revision", callback.ScheduleRevision)
		return true
	}
	if controller.hasReply && controller.callback.Occurrence == callback.Occurrence &&
		controller.callback.ScheduleRevision == callback.ScheduleRevision {
		if callback.Revision < controller.callback.Revision {
			return true
		}
		if callback.Revision == controller.callback.Revision &&
			(controller.waiting == "" || callback.Action != controller.waiting) {
			return true
		}
	}
	if controller.waiting != "" && callback.Action != controller.waiting && !callback.AutomaticRewardReady {
		controller.event("TONG_KIM_CALLBACK_IGNORED", "reason", "action_mismatch",
			"waiting_action", controller.waiting, "callback_action", callback.Action)
		return true
	}
	controller.window = window
	controller.callback = callback
	// [FIX_TK_STALE_DIALOG 2026-09-08] Chỉ đóng khi server xác nhận callback
	// thoại còn sót; mỗi câu trả lời BUSY cho phép đúng một lần hủy bằng gói client.
	controller.staleSignupDialog = callback.Status == "BUSY" && callback.Reason == "dialog_transaction_in_flight"
	controller.hasReply = true
	controller.observeRewardCallback(callback, now)
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	if callback.Status == "MOVED" {
		controller.nextPoll = now.Add(tongKimBusyRetryBase)
	} else if (callback.Phase == "ACTIVE" || callback.Phase == "ADMISSION") &&
		(callback.Status == "OK" || callback.Status == "JOINED" ||
			callback.Status == "ALREADY_JOINED") {
		// Keep the heartbeat cadence deterministic per role and occurrence so a
		// fleet restart does not collapse even the first ACTIVE inspect into one
		// wave after simultaneous registration callbacks.
		//
		// [FIX_TK_ADMISSION_HEARTBEAT 2026-09-03] ADMISSION dùng CHUNG nhịp rải
		// 10-15 giây này, không dùng tongKimInspectInterval (2 giây): quãng chờ
		// báo danh dài đúng 10 phút (Battle.TIMER_SIGNUP), nên 2 giây một gói
		// cho 300 bot là 90.000 lệnh lua vào một GameServer đơn luồng. Xem
		// nhánh ADMISSION trong reconcile để biết vì sao phải hỏi lại.
		controller.nextPoll = controller.nextActiveInspectAt(callback, window, now)
	} else {
		controller.nextPoll = now.Add(tongKimInspectInterval)
	}
	controller.applyRetryPolicy(callback, now)
	controller.event("TONG_KIM_CALLBACK", "action", callback.Action, "status", callback.Status,
		"occurrence_id", callback.Occurrence, "run_id", callback.RunID,
		"epoch", callback.Epoch, "revision", callback.Revision, "phase", callback.Phase,
		"map_id", callback.MapID, "mission_state", callback.MissionState,
		"equipment_ready", callback.EquipmentReady, "reason", callback.Reason)
	if tongKimServerRejected(callback, window, now) {
		controller.bot.rejectActivityOccurrence(window, now,
			"server_"+callback.Status+":"+callback.Reason)
		return true
	}
	if !controller.hasEquivalentEvidence(callback) {
		controller.observeCallback(callback, now)
	}
	return true
}

func (controller *TongKimController) nextActiveInspectAt(callback gsscript.TongKimCallback,
	window gsactivity.Window, now time.Time) time.Time {

	next := now.Add(controller.activeInspectInterval(callback, window, now))
	if window.EndAt.IsZero() {
		return next
	}
	if !now.Before(window.EndAt) {
		return now.Add(tongKimInspectInterval)
	}
	if window.EndAt.Before(next) {
		return window.EndAt
	}
	return next
}

// activeInspectInterval trả một giãn cách ỔN ĐỊNH theo vai, rải đều để 300 bot
// không hỏi cùng một khung hình. Vai và định danh lượt trận là dữ liệu cục bộ,
// bền, nên không cần ngẫu nhiên theo đồng hồ.
//
// [FIX_TK_ACTIVE_POLL_RATE 2026-09-03] HAI PHA, HAI NHỊP KHÁC NHAU.
//
// Bản trước dùng chung nhịp 10-15 giây cho cả ADMISSION lẫn ACTIVE. Với
// ADMISSION thì đúng: pha đó là thứ cả trận đang chờ, và cổng ra tuyến tiến
// quân đúng bằng `Phase != "ACTIVE"`, nên biết muộn là đứng im.
//
// Với ACTIVE thì sai. Nhịp tim đó sinh ra CHỈ để bắt lúc chuyển sang ACTIVE;
// bắt được rồi thì việc duy nhất còn lại là nhận ra trận đóng (CLOSING /
// RELEASED), mà trận thì kéo dài hàng chục phút và nextActiveInspectAt đã kẹp
// theo window.EndAt sẵn. Hỏi mỗi 10-15 giây suốt trận là công vô ích.
//
// Đo trên log 03/09/2026, khung 20:59:29-21:05:34 (365 giây, pha đã ACTIVE):
// TONG_KIM_REQUEST_SENT 7.134 lần = 19,5 gói/giây cho toàn hạm đội. Trần cầu
// ops ghi trong CLAUDE.md §3 là 8 lệnh mỗi 3 giây, tức 2,7/giây — vượt 7 lần,
// và mỗi lệnh chạy Lua TRONG luồng chính 18 FPS của GameServer.
//
// Nhịp ACTIVE 60-90 giây đưa con số đó về ~4 gói/giây mà vẫn nhận ra trận đóng
// trong vòng một phút rưỡi, trong khi phần thưởng và lối ra còn được chốt thêm
// bằng chính callback của server.
func (controller *TongKimController) activeInspectInterval(callback gsscript.TongKimCallback,
	window gsactivity.Window, now time.Time) time.Duration {
	role := ""
	if controller != nil && controller.bot != nil {
		role = controller.bot.role
	}
	minimum, maximum := tongKimActiveInspectMin, tongKimActiveInspectMax
	if callback.Phase == "ACTIVE" {
		minimum, maximum = tongKimBattleInspectMin, tongKimBattleInspectMax
	} else if tongKimNearBattleStart(window, now) {
		minimum, maximum = tongKimStartInspectMin, tongKimStartInspectMax
	}
	hash := fnv.New32a()
	_, _ = fmt.Fprintf(hash, "tong-kim-active-inspect-v1\x00%s\x00%s\x00%d",
		role, callback.Occurrence, callback.ScheduleRevision)
	span := maximum - minimum
	if span <= 0 {
		return minimum
	}
	steps := uint64(span/time.Millisecond) + 1
	return minimum + time.Duration(uint64(hash.Sum32())%steps)*time.Millisecond
}

// tongKimNearBattleStart cho biết bây giờ có đang quanh mốc server mở trận
// không. Thuần đọc, không trạng thái.
func tongKimNearBattleStart(window gsactivity.Window, now time.Time) bool {
	if window.ReserveAt.IsZero() || now.IsZero() {
		return false
	}
	start := window.ReserveAt.Add(tongKimSignupDuration)
	return !now.Before(start.Add(-tongKimStartWatchBefore)) &&
		now.Before(start.Add(tongKimStartWatchAfter))
}

func (controller *TongKimController) observeCallback(callback gsscript.TongKimCallback,
	now time.Time) {

	if controller == nil || controller.bot == nil || callback.RunID == "" || callback.Epoch == 0 {
		return
	}
	binding := gsactivity.RunBinding{
		Activity: gsactivity.ActivityTongKim, OccurrenceID: callback.Occurrence,
		RunID: callback.RunID, Epoch: callback.Epoch,
	}
	var kind gsactivity.EvidenceKind
	switch callback.Phase {
	case "ADMISSION":
		kind = gsactivity.EvidenceAdmissionStarted
	case "ACTIVE":
		kind = gsactivity.EvidenceRoleActive
	case "CLOSING":
		kind = gsactivity.EvidenceRoleClosing
	case "RELEASED":
		kind = gsactivity.EvidenceRoleReleased
	case "SELECTED", "IDLE":
		// SELECTED is the server's query result for this calendar occurrence.
		// It does not prove that this role owns a native battlefield run.
		return
	default:
		return
	}
	_, accepted := controller.bot.ObservePhase7Evidence(gsactivity.Evidence{
		Kind: kind, Activity: gsactivity.ActivityTongKim,
		OccurrenceID: callback.Occurrence, Binding: binding,
		Revision: callback.Revision, ObservedAt: now,
	}, now)
	if !accepted {
		controller.event("TONG_KIM_EVIDENCE_REJECTED", "kind", kind,
			"run_id", callback.RunID, "revision", callback.Revision)
	}
}

func (controller *TongKimController) register() error {
	if controller == nil || controller.bot == nil || controller.bot.scheduler == nil ||
		!controller.bot.config.Phase7Enabled || !controller.bot.config.Phase7TongKimEnabled {
		return nil
	}
	for _, id := range tongKimTaskIDs {
		definition, ok := FutureTaskDefinition(id)
		if !ok {
			return fmt.Errorf("Tong Kim task definition missing: %s", id)
		}
		definition.Dependencies = nil
		definition.SafeZoneRequired = false
		definition.WatchdogTimeout = tongKimWatchdog
		definition.Priority = tongKimPriority(id)
		if id == TaskIDFutureTKReward {
			definition.RequiredLeases = []LeaseKind{LeaseAction, LeaseItem}
		}
		if id == TaskIDFutureTKCreateTeam || id == TaskIDFutureTKRegister || id == TaskIDFutureTKMove {
			// Bootstrap query/register runs from the selected calendar occurrence;
			// the exact activity binding only exists after the authoritative reply.
			definition.RequiredActivityType = ActivityNone
			definition.EventConflictPolicy = EventConflictAllow
		}
		if err := controller.bot.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile: func(context TaskContext) TaskEvaluation {
				return controller.reconcile(id, context)
			},
			Step: func(context TaskStepContext) TaskStepResult {
				return controller.step(id, context)
			},
			Recover: controller.recover,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (controller *TongKimController) reconcile(id TaskID, context TaskContext) TaskEvaluation {
	if controller == nil || controller.bot == nil || controller.send == nil {
		return taskParked("tong_kim_controller_unavailable")
	}
	window, selected := controller.occurrenceWindow()
	owned := controller.bindingOwned()
	if !selected {
		return taskNotApplicable("tong_kim_occurrence_inactive")
	}
	if id == TaskIDFutureTKReward && controller.hasReply && controller.callback.Phase == "RELEASED" &&
		(controller.reward.uncertain || controller.reward.fence != "") {
		return TaskEvaluation{Status: TaskStatusFailedSafe, TriggerReason: "tong_kim_reward_requires_reconcile",
			BlockReason: "native_completion_not_proven", PeriodKey: window.OccurrenceID}
	}
	// [FIX_TK_MAP_MOVEMENT_AUTHORITY 2026-09-08] Sau đổi GS, gói map đã về
	// nhưng callback binding có thể chưa về. Đi bộ ra cổng không cần đợi INSPECT.
	if id == TaskIDFutureTKMove && controller.battlefieldMovementActive(window, context.Now) {
		return controller.tongKimMoveEvaluation(context)
	}
	if !owned {
		serverNow, clockReason := controller.authoritativeServerNow(context.Now)
		if clockReason != "" {
			return taskWaitingData(clockReason)
		}
		if !tongKimWindowAdmissionOpen(window, serverNow) {
			return taskNotApplicable("tong_kim_occurrence_inactive")
		}
		if controller.worldBossHandoffBlocked(serverNow) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "tong_kim_wait_world_boss_end",
				BlockReason:    "accepted_world_boss_occurrence_active",
				NextEligibleAt: context.Now.Add(tongKimPollInterval),
				PeriodKey:      window.OccurrenceID}
		}
		// Tới lượt mình rồi mới gọi. Xem tongKimAdmissionDelayFor.
		if openAt, ready := controller.tongKimAdmissionStaggerReady(window, serverNow); !ready {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason: "tong_kim_admission_staggered",
				BlockReason:   "admission_stagger_slot",
				NextEligibleAt: context.Now.Add(
					minDuration(openAt.Sub(serverNow), tongKimBusyRetryCap)),
				PeriodKey: window.OccurrenceID}
		}
		readiness := controller.bot.refreshActivityReadiness(window, serverNow, context.Now)
		if readiness.Decision == activityReadinessPending {
			return taskWaitingData(readiness.Reason)
		}
		if readiness.Decision != activityReadinessReady {
			return taskNotApplicable("tong_kim_occurrence_skipped:" + readiness.Reason)
		}
	}
	if controller.hasReply && (controller.callback.Occurrence != window.OccurrenceID ||
		controller.callback.ScheduleRevision != window.ScheduleRevision) {
		controller.reset(window)
	}
	if controller.waiting != "" {
		if id != controller.waitingTask {
			return taskParked("tong_kim_request_owned_by:" + string(controller.waitingTask))
		}
		if !controller.deadline.IsZero() && !context.Now.Before(controller.deadline) {
			controller.waiting = ""
			controller.waitingTask = ""
			controller.deadline = time.Time{}
			return controller.readyAction(window, "tong_kim_receipt_timeout_inspect", "INSPECT")
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "tong_kim_receipt_pending", BlockReason: controller.waiting,
			NextEligibleAt: minTime(context.Now.Add(tongKimPollInterval), controller.deadline),
			PeriodKey:      window.OccurrenceID, PendingOperation: "tong_kim:" + controller.waiting,
			Receipt: controller.waiting}
	}
	if (id == TaskIDFutureTKCombat || id == TaskIDFutureTKReward) && owned &&
		!window.EndAt.IsZero() && !context.Now.Before(window.EndAt) &&
		controller.phase() != "CLOSING" && controller.phase() != "RELEASED" &&
		(controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll)) {
		return controller.readyAction(window, "tong_kim_owned_run_inspect_after_schedule", "INSPECT")
	}

	switch id {
	case TaskIDFutureTKCreateTeam:
		if !controller.hasReply {
			return controller.ready(window, "tong_kim_query_required")
		}
		if controller.terminalFailure(window, context.Now) {
			return taskNotApplicable("tong_kim_admission_rejected:" + controller.callback.Status)
		}
		// Chiến trường chưa mở thì HỎI LẠI, đừng khai là đã biết trạng thái.
		//
		// taskDone ở đây chốt lượt cho cả chu kỳ: sau nó FUTURE_TK_REGISTER đọc
		// đúng cái callback WINDOW_CLOSED cũ và không bao giờ báo danh. Vì
		// WINDOW_CLOSED không còn là chung cuộc (xem tongKimServerRejected), lượt
		// truy vấn phải chạy lại theo nhịp lùi đã đặt ở applyRetryPolicy.
		if controller.callback.Status == "WINDOW_CLOSED" {
			if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "tong_kim_native_window_not_open_yet",
					BlockReason:    "native_signup_not_open",
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.readyAction(window, "tong_kim_native_window_requery", "QUERY")
		}
		return taskDone(window.OccurrenceID, "tong_kim_server_state_known")
	case TaskIDFutureTKRegister:
		if !controller.hasReply {
			return taskParked("tong_kim_query_pending")
		}
		if controller.staleSignupDialog && !controller.signupTalismanBusy(context.Now) &&
			controller.bot.phase7ReserveReadyFor(TaskIDFutureTKRegister) {
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason: "tong_kim_stale_dialog_close", Result: "CLOSE_STALE_DIALOG",
				PeriodKey: window.OccurrenceID, RequiredLeases: []LeaseKind{LeaseAction, LeaseDialog}}
		}
		if controller.terminalFailure(window, context.Now) {
			return taskNotApplicable("tong_kim_admission_rejected:" + controller.callback.Status)
		}
		// WINDOW_CLOSED KHÔNG PHẢI CÂU TRẢ LỜI CUỐI CÙNG KHI CÒN ĐỨNG SAI CHỖ.
		//
		// Tống Kim chỉ chạy trên MỘT GameServer, và Battle.tbMissions là bảng
		// trong tiến trình của từng GS. Nhân vật đứng trên GS luyện cấp hỏi GS
		// của chính nó thì không bao giờ thấy trận nào — SelectMission trả
		// "no_admission_mission" mãi mãi. Bản trước đỗ ở WaitingExternal chờ một
		// lượt QUERY khác mang về trạng thái mới, nhưng lượt đó hỏi lại đúng cái
		// GS đã trả lời không, nên nó không bao giờ đổi.
		//
		// Đường duy nhất sang đúng GS là EnterRegistPlace, và bên Lua nó nằm
		// trong nhánh REGISTER. Đỗ tại đây tức là không bao giờ gửi REGISTER,
		// tức là không bao giờ được chuyển đi: hỏi để được đi, đi để được hỏi.
		//
		// Đo trên log 02/09/2026: GS khởi động lúc 20:50:09 chỉ có 57 nhân vật
		// và CẢ 31 người vào được đều nằm trên nó; 239 nhân vật còn lại nhận
		// 2.391 dòng WINDOW_CLOSED rồi đứng yên tới hết giờ.
		//
		// Nay cứ thử REGISTER, nhưng theo NHỊP LÙI TĂNG DẦN chứ không phải một
		// hằng số.
		//
		// Bản 20:16 ngày 02/09/2026 dùng đúng 10 giây phẳng cho mọi lần, và đó
		// là một cái bơm gói: 232 nhân vật × 6 lần/phút = 1.380 gói REGISTER mỗi
		// phút, liên tục 11 phút. Đổi lại đúng 64 dòng MOVED và 41 dòng JOINED —
		// tỉ lệ 0,3%. Cùng lúc đó FUTURE_TK_REGISTER sinh 13.661 lượt
		// READY→WAITING_RECEIPT và 27.275 dòng TASK_PENDING_OPERATION_CHANGE,
		// tức nó cũng là một trong ba nguồn đốt CPU ở mục 7.
		//
		// Nhịp lùi hỏi đúng câu cần hỏi: một nhân vật đã xin chuyển chỗ mà vẫn
		// chưa được chuyển thì lần xin thứ mười trong một phút không mang thêm
		// thông tin nào so với lần thứ hai. Trần 60 giây giữ tổng tải ở mức
		// 300/60 = 5 gói mỗi giây cho toàn hạm đội, thay vì 23.
		//
		// Chốt bên Lua nay mới thật sự phân biệt được hai trường hợp (đã sửa
		// cùng lượt này): chưa tới điểm báo danh thì nó CHUYỂN ĐI và trả MOVED;
		// đã đứng đúng chỗ mà vẫn đóng thì mới trả WINDOW_CLOSED. Nên một
		// WINDOW_CLOSED bây giờ nghĩa là "đứng đúng chỗ rồi, chưa tới giờ" —
		// đúng lúc phải CHỜ chứ không phải bắn thêm gói.
		if controller.callback.Status == "WINDOW_CLOSED" {
			// ĐỨNG ĐÚNG CHỖ RỒI THÌ CHỜ, ĐỨNG SAI CHỖ THÌ ĐI — VÀ ĐI BẰNG
			// TRUYỀN TỐNG PHÙ.
			//
			// Sau bản sửa Lua, WINDOW_CLOSED từ REGISTER chỉ còn phát ra ở nhánh
			// `pPlayer.nMapId == nSignupMap`, tức "đã tới điểm báo danh mà cửa
			// chưa mở". Lúc đó gửi thêm gói nào cũng vô ích: chờ là đúng, và
			// chờ không tốn gói nào.
			//
			// Còn khi CHƯA tới điểm báo danh thì việc phải làm là ĐI. Đi bằng
			// chuỗi thoại của truyền tống phù chứ không bằng REGISTER: chuỗi đó
			// dựng lựa chọn từ bảng cấu hình tĩnh Battle.MAPID_LEVEL_CAMP nên
			// chạy được trên MỌI GameServer, trong khi mọi đường phải hỏi
			// Battle.tbMissions đều mù trên GS không chạy trận. Xem
			// tongkim_signup_talisman.go.
			//
			// Đây cũng là đường của người chơi thật: Battle:SendBTOpenInfo nói
			// thẳng "tìm Quan Mộ Binh hoặc dùng Chiêu Thư Tống Kim", và tuỳ chọn
			// "Chiến Trường Tống Kim" của truyền tống phù gọi đúng script ấy.
			if controller.tongKimOnSignupMap() {
				controller.resetSignupTalisman(context.Now, "already_at_signup_map")
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason:  "tong_kim_signup_window_not_open",
					BlockReason:    "native_admission_closed_at_signup_map",
					NextEligibleAt: context.Now.Add(tongKimInspectInterval),
					PeriodKey:      window.OccurrenceID}
			}
			if controller.signupTalismanBusy(context.Now) {
				return TaskEvaluation{Status: TaskStatusWaitingReceipt,
					TriggerReason:  "tong_kim_signup_talisman_dialog_pending",
					BlockReason:    "signup_dialog_in_flight",
					NextEligibleAt: context.Now.Add(tongKimPollInterval),
					PeriodKey:      window.OccurrenceID}
			}
			return TaskEvaluation{Status: TaskStatusReady,
				TriggerReason:  "tong_kim_signup_talisman_due",
				RequiredLeases: []LeaseKind{LeaseAction, LeaseItem},
				PeriodKey:      window.OccurrenceID}
		}
		if controller.phase() == "SELECTED" || controller.phase() == "IDLE" {
			if controller.callback.Status == "MOVED" {
				// Đã sang đúng GameServer: nhịp lùi của lượt ĐI đã xong việc.
				// Trả nó về 0 để nếu sau này phải đi lần nữa (đổi trận, bị đá
				// về) thì lượt đầu vẫn nhanh.
				controller.travelBackoff = 0
				if controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll) {
					return controller.readyAction(window, "tong_kim_move_inspect", "INSPECT")
				}
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason: "tong_kim_map_transition_wait", BlockReason: "signup_map_pending",
					NextEligibleAt: controller.nextPoll, PeriodKey: window.OccurrenceID}
			}
			if !controller.bot.phase7ReserveReady() {
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason: "tong_kim_pre_event_drain", BlockReason: "reserve_not_ready",
					NextEligibleAt: context.Now.Add(tongKimPollInterval), PeriodKey: window.OccurrenceID}
			}
			if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "tong_kim_registration_backoff",
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.ready(window, "tong_kim_registration_required")
		}
		return taskDone(window.OccurrenceID, "tong_kim_registered")
	case TaskIDFutureTKMove:
		if !controller.bindingOwned() {
			return taskParked("tong_kim_binding_pending")
		}
		if controller.phase() != "ADMISSION" && controller.phase() != "ACTIVE" {
			return taskParked("tong_kim_waiting_admission")
		}
		// Nhiệm vụ gốc KHÔNG đưa ai đi đâu cả — nó thả người chơi xuống Hậu
		// Doanh rồi để đó. Xem tongkim_movement.go.
		return controller.tongKimMoveEvaluation(context)
	case TaskIDFutureTKCombat:
		if controller.phase() == "ACTIVE" {
			if controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll) {
				return controller.readyAction(window, "tong_kim_active_inspect", "INSPECT")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "tong_kim_combat_active", BlockReason: "phase6_combat_owns_actions",
				NextEligibleAt: context.Now.Add(tongKimPollInterval), PeriodKey: window.OccurrenceID}
		}
		if controller.phase() == "CLOSING" || controller.phase() == "RELEASED" {
			return taskDone(window.OccurrenceID, "tong_kim_combat_closed")
		}
		// [FIX_TK_ADMISSION_HEARTBEAT 2026-09-03] BÁO DANH XONG VẪN PHẢI HỎI
		// LẠI SERVER, nếu không không ai biết trận đã bắt đầu.
		//
		// Trận Tống Kim chuyển từ báo danh sang đánh nhau bằng MỘT timer của
		// server: mission.lua OnTimer_SignupEnd sau Battle.TIMER_SIGNUP (10
		// phút) gọi _SetState(2,1), rồi TransTo mọi người ra Đại Doanh và
		// SetFightState(1). Server KHÔNG đẩy sự kiện nào cho client; bot chỉ
		// biết qua nMissionState mà bot_tongkim.lua:275-284 dịch thành
		// szPhase = "ACTIVE".
		//
		// Bản trước không có nhánh nào hỏi trong pha ADMISSION: task này trả
		// parked, FUTURE_TK_MOVE thì đứng ở cổng Hậu Doanh (WaitingExternal),
		// còn FUTURE_TK_REGISTER đã taskDone. Ba lối đều im, nên gói hỏi cuối
		// cùng đi lúc 20:54:03 và pha đứng nguyên EVENT_ADMISSION tới hết phiên
		// — 3.145/3.413 dòng BOT_STATS mang phase7_phase=EVENT_ADMISSION lúc
		// 21:03. Mà cổng ra tuyến tiến quân lại đúng bằng
		// `callback.Phase != "ACTIVE"` (tongkim_movement.go), nên "2 phút sau
		// khi tống kim bắt đầu vẫn không có 1 con nào di chuyển".
		//
		// Nhịp dùng lại nextActiveInspectAt (10-15 giây, rải theo vai) nên
		// 300 bot không hỏi cùng một khung hình.
		if controller.phase() == "ADMISSION" && owned {
			if controller.nextPoll.IsZero() || !context.Now.Before(controller.nextPoll) {
				return controller.readyAction(window, "tong_kim_admission_inspect", "INSPECT")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "tong_kim_admission_wait_start", BlockReason: "native_battle_not_started",
				NextEligibleAt: controller.nextPoll, PeriodKey: window.OccurrenceID}
		}
		return taskParked("tong_kim_combat_not_active")
	case TaskIDFutureTKReward:
		if controller.phase() == "CLOSING" {
			return controller.reconcileReward(window, context)
			/* Luồng cũ gửi REWARD thẳng, thay bằng NPC + xác nhận có fence.
			if controller.callback.Status == "REWARD_BLOCKED" &&
				!controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason:  "tong_kim_reward_inventory_blocked",
					BlockReason:    controller.callback.Reason,
					NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
			}
			return controller.readyAction(window, "tong_kim_reward_required", "REWARD")
			*/
		}
		if controller.phase() == "RELEASED" {
			if controller.reward.uncertain || controller.reward.fence != "" {
				return TaskEvaluation{Status: TaskStatusFailedSafe, TriggerReason: "tong_kim_reward_requires_reconcile",
					BlockReason: "native_completion_not_proven", PeriodKey: window.OccurrenceID}
			}
			return taskDone(window.OccurrenceID, "tong_kim_released")
		}
		return taskParked("tong_kim_reward_not_ready")
	default:
		return taskNotApplicable("tong_kim_unknown_task")
	}
}

func (controller *TongKimController) step(id TaskID, context TaskStepContext) TaskStepResult {
	window, selected := controller.occurrenceWindow()
	if selected && id == TaskIDFutureTKMove && controller.battlefieldMovementActive(window, context.Now) {
		return controller.tongKimMoveStep(context)
	}
	if !selected || !controller.bot.activityOccurrenceAccepted(window) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_occurrence_not_accepted"}
	}
	serverNow, clockReason := controller.authoritativeServerNow(context.Now)
	if !controller.bindingOwned() && clockReason != "" {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "tong_kim_server_clock_unavailable", BlockReason: clockReason,
			NextEligibleAt: context.Now.Add(tongKimPollInterval)}
	}
	if !controller.bindingOwned() && !tongKimWindowAdmissionOpen(window, serverNow) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "tong_kim_occurrence_inactive"}
	}
	if !controller.bindingOwned() && controller.worldBossHandoffBlocked(serverNow) {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason:  "tong_kim_wait_world_boss_end",
			BlockReason:    "accepted_world_boss_occurrence_active",
			NextEligibleAt: context.Now.Add(tongKimPollInterval)}
	}
	action := context.State.Result
	if id == TaskIDFutureTKRegister && action == "CLOSE_STALE_DIALOG" {
		if !controller.staleSignupDialog || !controller.bot.phase7ReserveReadyFor(id) ||
			controller.signupTalismanBusy(context.Now) {
			return TaskStepResult{Status: TaskStatusWaitingExternal, BlockReason: "dialog_owner_pending"}
		}
		// KPlayer::ProcessPlayerSelectFromUI(-1) -> Dialog:OnSelect(0), không
		// gọi lựa chọn nào và xóa bảng callback còn sót của hộp thoại cũ.
		if err := controller.send.Send(gsitem.BuildSelectUI(-1, 0, 0, 0)); err != nil {
			return TaskStepResult{Status: TaskStatusCooldown, BlockReason: err.Error(),
				NextEligibleAt: context.Now.Add(tongKimRetryInterval)}
		}
		controller.staleSignupDialog = false
		controller.retryAt = context.Now.Add(tongKimPollInterval)
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "tong_kim_stale_dialog_closed",
			NextEligibleAt: controller.retryAt, Result: "reconcile_required"}
	}
	// [FIX_TK_CAMP_PK 2026-09-04] Pha CLOSING là lúc duy nhất task Tống Kim còn
	// chạy đều (FUTURE_TK_MOVE đã parked vì reconcile chỉ mở cho
	// ADMISSION/ACTIVE). Cờ PK CAMP bật trong trận phải trả về LUYỆN CÔNG sau
	// trận — gắn lượt trả lên lượt nhận thưởng: nếu cờ chưa trả xong thì lượt
	// này trả cờ trước, lượt nhận thưởng sang nhịp kế (nhịp hỏi thưởng có
	// retryAt riêng nên không mất).
	if id == TaskIDFutureTKReward {
		if result, handled := controller.stepReward(context, window, action); handled {
			return result
		}
	}
	// FUTURE_TK_MOVE là task DI CHUYỂN, không gửi lệnh script nào. Nó phải rẽ
	// trước khối dựng gói bên dưới, nếu không mọi lượt của nó lại biến thành một
	// gói INSPECT — vừa vô nghĩa vừa ăn hết ngân sách gói của làn "other".
	if id == TaskIDFutureTKMove && action == "" {
		return controller.tongKimMoveStep(context)
	}
	forcedAction := action == "INSPECT" || action == "REWARD" || action == "LEAVE"
	camp := controller.authoritativeCamp()
	var packet []byte
	var err error
	if forcedAction {
		if action == "REWARD" {
			packet, err = gsscript.BuildTongKimReward(window.OccurrenceID,
				window.ScheduleRevision, camp)
		} else if action == "LEAVE" {
			packet, err = gsscript.BuildTongKimLeave(window.OccurrenceID,
				window.ScheduleRevision, camp)
		} else {
			packet, err = gsscript.BuildTongKimInspect(window.OccurrenceID,
				window.ScheduleRevision, camp)
		}
	} else {
		switch id {
		case TaskIDFutureTKCreateTeam:
			action = "QUERY"
			packet, err = gsscript.BuildTongKimQuery(window.OccurrenceID,
				window.ScheduleRevision, camp)
		case TaskIDFutureTKRegister:
			action = "REGISTER"
			packet, err = gsscript.BuildTongKimRegister(window.OccurrenceID,
				window.ScheduleRevision, camp)
		default:
			action = "INSPECT"
			packet, err = gsscript.BuildTongKimInspect(window.OccurrenceID,
				window.ScheduleRevision, camp)
		}
	}
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "tong_kim_packet_invalid", BlockReason: err.Error()}
	}
	if err := controller.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "tong_kim_send_throttled", BlockReason: "packet_circuit_breaker",
				NextEligibleAt: context.Now.Add(tongKimRetryInterval)}
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "tong_kim_send_failed", BlockReason: err.Error(),
			NextEligibleAt: context.Now.Add(tongKimRetryInterval)}
	}
	controller.window = window
	controller.waiting = action
	controller.waitingTask = id
	controller.deadline = context.Now.Add(tongKimSendTimeout)
	if action == "REGISTER" {
		// Đặt mốc ngay khi gói RỜI ĐI, không phải khi câu trả lời về: nếu câu
		// trả lời mất, mốc này vẫn là thứ giữ nhịp cho lượt sau.
		if controller.travelBackoff <= 0 {
			controller.travelBackoff = tongKimSignupTravelInterval
		}
		controller.travelAt = context.Now.Add(controller.travelBackoff)
		if controller.travelBackoff < tongKimSignupTravelCap {
			controller.travelBackoff *= 2
			if controller.travelBackoff > tongKimSignupTravelCap {
				controller.travelBackoff = tongKimSignupTravelCap
			}
		}
	}
	controller.event("TONG_KIM_REQUEST_SENT", "action", action,
		"occurrence_id", window.OccurrenceID, "schedule_revision", window.ScheduleRevision,
		"camp", camp, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "tong_kim_request_sent", NextEligibleAt: context.Now.Add(tongKimPollInterval),
		PeriodKey: window.OccurrenceID, PendingOperation: "tong_kim:" + action,
		Receipt: action}
}

// [FIX_TK_NATIVE_ACTIVE 2026-09-04] phase trả pha Tống Kim SAU KHI đã đối chiếu
// với bằng chứng NGUYÊN BẢN mà server để lại trên chính nhân vật.
//
// VẤN ĐỀ: pha chỉ đổi khi một gói INSPECT bay sang Lua rồi bay về.
//
// Trận chuyển từ báo danh sang đánh nhau bằng MỘT timer phía server —
// mission/battle/mission.lua:OnTimer_SignupEnd. Server KHÔNG đẩy sự kiện nào
// cho client, nên bản trước dựng một nhịp tim hỏi lại mỗi 10-15 giây.
//
// Cái giá của nhịp tim đó, đo trên log 04/09/2026 cửa sổ báo danh
// 20:51:00-20:59:59 (539 giây, 297 nhân vật):
//
//	TONG_KIM_REQUEST_SENT action=INSPECT   11.436 lệnh  = 21,2 lệnh/giây
//	FUTURE_TK_COMBAT READY->WAITING_RECEIPT 10.534 lượt
//	FUTURE_TK_COMBAT WAITING_RECEIPT->WAITING_EXTERNAL 10.526 lượt
//	                                       (block_reason=native_battle_not_started)
//
// Trần cầu ops ghi trong CLAUDE.md §3 là 8 lệnh mỗi 3 giây cho TOÀN HẠM ĐỘI,
// tức 2,67 lệnh/giây. 21,2 là vượt 8 lần, và mỗi lệnh chạy Lua TRONG luồng
// chính 18 FPS của GameServer. Đây là nguồn tải Tống Kim lớn nhất trong phiên,
// và nó chạy suốt 10 phút chỉ để chờ một mốc giờ.
//
// LỜI GIẢI: KHÔNG HỎI NỮA — NHÌN. Cùng cái timer ấy để lại HAI dấu vết nguyên
// bản trên chính nhân vật, và bot đã đọc được cả hai từ trước:
//
//	mission.lua:487  tbBattleInfo.tbCamp:TransTo(pPlayer, "OuterCamp1")
//	                 -> nhân vật bị dịch chuyển từ Hậu Doanh ra Đại Doanh;
//	                    tongKimInRearCamp đọc ra ngay ở nhịp kế.
//	mission.lua:488  tbBattleInfo.pPlayer.SetFightState(1)
//	                 -> m_FightMode bật, về client qua SyncPlayer
//	                    (kprotocolmgr.cpp:2447, bySomeFlag & 0x08).
//
// Đây đúng là thứ client thật dùng: nó không hỏi server "trận bắt đầu chưa", nó
// thấy mình vừa bị dời chỗ và vừa rút vũ khí.
//
// Gói INSPECT vẫn còn, nhưng tụt xuống vai trò dự phòng chậm: hai dấu vết trên
// gánh phần độ trễ, nên nhịp hỏi không còn phải chạy dày.
func (controller *TongKimController) phase() string {
	if controller == nil {
		return ""
	}
	reported := controller.callback.Phase
	// [FIX_TK_START_CLOCK 2026-09-08] Callback ACTIVE không được mở tuyến
	// trước giờ bắt đầu trong lịch (mặc định 11h, 21h, 23h).
	if reported == "ACTIVE" && !controller.nativeBattleClockReached() {
		return "ADMISSION"
	}
	if reported != "ADMISSION" {
		return reported
	}
	if controller.nativeBattleStarted() {
		return "ACTIVE"
	}
	return reported
}

// nativeBattleStarted đọc hai dấu vết của OnTimer_SignupEnd. Chỉ cần MỘT là đủ:
// hai việc đó server làm trong cùng một vòng lặp for, nhưng gói đồng bộ vị trí
// và gói đồng bộ cờ chiến đấu về tới bot theo hai đường khác nhau.
//
// [FIX_TK_ADMISSION_PHASE 2026-09-05] NHƯNG CẢ HAI DẤU VẾT ĐỀU XẢY RA TRONG PHA
// BÁO DANH, nên tự chúng KHÔNG chứng minh được trận đã mở.
//
// Tiền đề của bản trước — "trong pha báo danh KHÔNG có đường nào khác đưa nhân
// vật ra khỏi Hậu Doanh" — là SAI. Đọc nguyên văn cổng ra
// (mission/battle/battle_trap.lua:68-104 `_BaseToOuter`), nó chỉ kiểm ba thứ:
//
//	:69-73  GetTeamMemberList() khác nil
//	:76-85  cấm hai thành viên trùng cả nFaction lẫn nRouteId
//	:95-99  TIME_DEATHWAIT (5 giây) kể từ nBackTime
//
// KHÔNG có một dòng nào hỏi mission đã sang nState 2 hay chưa. Nghĩa là ngay
// trong pha báo danh, hết 5 giây là nhân vật ra được Đại Doanh — và tệ hơn,
// dòng :102 `SetFightState(1)` BẬT LUÔN cờ rút vũ khí tại cổng đó.
//
// Nên cả hai dấu vết cũ đều bật lên giữa pha báo danh:
//   - `self.FightMode`        <- battle_trap.lua:102
//   - `!tongKimInRearCamp(…)` <- battle_trap.lua:103 TransTo(szPosName)
//
// Hậu quả đo được trên log 04/09/2026: phase ACTIVE thật sự tới lúc 21:00:01,
// nhưng TONG_KIM_LANE_ADVANCE sớm nhất là 20:50:19 và có 122 nhân vật đã đi
// tuyến tiến quân TRƯỚC 21:00:01 — đúng báo cáo "chưa đến giờ bắt đầu mà bot
// chạy từ Đại Doanh ra khu PK".
//
// Chốt đúng là ĐỒNG HỒ CỦA SERVER: Battle.TIMER_SIGNUP = GAME_FPS*60*10
// (mission/battle/define.lua:10) nên trận không thể mở trước
// ReserveAt + 10 phút. Trước mốc đó, không dấu vết cục bộ nào được quyền nói
// ACTIVE; sau mốc đó chúng vẫn giữ nguyên tác dụng cũ là rút ngắn quãng chờ
// giữa hai lần INSPECT (25-40 giây quanh giờ mở, xem activeInspectInterval).
func (controller *TongKimController) nativeBattleStarted() bool {
	bot := controller.bot
	if bot == nil || bot.world == nil {
		return false
	}
	if !controller.nativeBattleClockReached() {
		return false
	}
	if bot.world.MapTemplateID() != tongKimBattleMapID {
		return false
	}
	camp := controller.battlefieldSide()
	if camp != tongKimSideNorth && camp != tongKimSideSouth {
		return false
	}
	self, known := bot.world.Self()
	if !known || self.ID == 0 {
		return false
	}
	// Cờ rút vũ khí: server bật đúng lúc mở trận, và trong Hậu Doanh nó luôn 0
	// (battle.lua:506 và battle/mission.lua:256 tắt khi tới điểm báo danh).
	if self.HasFightMode && self.FightMode {
		return true
	}
	if self.PositionRevision == 0 {
		return false
	}
	// Bị dời ra Đại Doanh. Trong pha báo danh KHÔNG có đường nào khác đưa nhân
	// vật ra khỏi Hậu Doanh: cổng _BaseToOuter chỉ mở khi trận đã bắt đầu
	// (battle_trap.lua kiểm nBackTime do UpDateBackTime đặt lúc OnTimer_SignupEnd).
	return !tongKimInRearCamp(camp, mapdata.Point{X: self.Position.X, Y: self.Position.Y})
}

// [FIX_TK_ADMISSION_PHASE 2026-09-05] nativeBattleClockReached trả lời một câu
// duy nhất: theo ĐỒNG HỒ CỦA SERVER, pha báo danh đã hết chưa.
//
// Đây là cái đáy mà hai dấu vết cục bộ của nativeBattleStarted không có. Nó
// đọc mốc từ chính lịch hoạt động (window.ReserveAt là lúc mission mở) cộng
// tongKimSignupDuration — hằng số này lấy đúng từ Battle.TIMER_SIGNUP
// (mission/battle/define.lua:10, GAME_FPS*60*10 = 10 phút).
//
// Fail-CLOSED có chủ đích: không biết đồng hồ server, hoặc không có cửa sổ
// lịch, thì KHÔNG được suy ra ACTIVE. Bỏ lỡ vài chục giây đầu trận chỉ tốn
// quãng đó; đoán sớm 10 phút thì cả hạm đội rời Đại Doanh giữa pha báo danh,
// bỏ trống đội hình và không ai lập lại được tổ đội.
//
// Không có vòng chờ kín (CLAUDE.md §5.3): callback INSPECT của server vẫn là
// đường chính công nhận ACTIVE, và quanh giờ mở nó chạy mỗi 25-40 giây
// (tongKimStartInspectMin/Max), nên kể cả khi hàm này trả false mãi thì phase
// vẫn tự sang ACTIVE bằng mission_state == 2 của Lua.
func (controller *TongKimController) nativeBattleClockReached() bool {
	return controller.nativeBattleClockReachedAt(time.Now())
}

func (controller *TongKimController) nativeBattleClockReachedAt(now time.Time) bool {
	reached, _ := controller.nativeBattleClockState(now)
	return reached
}

// [FIX_TK_CLOCK_FAIL_OPEN 2026-09-08] nativeBattleClockState tách "CHƯA TỚI
// GIỜ" khỏi "KHÔNG BIẾT GIỜ".
//
// nativeBattleClockReachedAt trả false cho cả hai, và bản 2026-09-08 trước đó
// đem nguyên giá trị đó đi chặn phase6RotationPlan — tức mọi đòn đánh trên bản
// đồ 1638. Thiếu cửa sổ lịch hoặc thiếu đồng hồ server là chuyện đo được: log
// 2026-09-07 có 13.267/22.794 dòng WORLD_ENEMY_SCAN trong tệp 018 mang
// fight_mode=-1, tức ảnh chụp bản thân thường xuyên không về. Biến một ảnh chụp
// thiếu thành "cấm đánh cả trận" là đổi một lỗi dữ liệu lấy một nhân vật đứng
// im, đúng thứ vận hành đang phàn nàn.
func (controller *TongKimController) nativeBattleClockState(now time.Time) (reached, known bool) {
	if controller == nil {
		return false, false
	}
	// Không gọi occurrenceWindow ở đây: đường giữ binding của nó gọi lại phase().
	window := controller.window
	if controller.bot != nil {
		if selected, known := controller.bot.selectedActivityWindow(gsactivity.ActivityTongKim); known {
			window = selected
		}
	}
	if window.Activity != gsactivity.ActivityTongKim || window.ReserveAt.IsZero() {
		return false, false
	}
	serverNow, reason := controller.authoritativeServerNow(now)
	if reason != "" || serverNow.IsZero() {
		return false, false
	}
	return !serverNow.Before(window.ReserveAt.Add(tongKimSignupDuration)), true
}

func (controller *TongKimController) authoritativeCamp() uint8 {
	if controller != nil && controller.hasReply &&
		(controller.callback.Camp == uint8(gsscript.TongKimCampSong) ||
			controller.callback.Camp == uint8(gsscript.TongKimCampJin)) {
		return controller.callback.Camp
	}
	if controller == nil || controller.bot == nil {
		return 0
	}
	return controller.bot.config.TongKimCamp
}

func (controller *TongKimController) recover(TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil {
		controller.waiting = ""
		controller.waitingTask = ""
		controller.deadline = time.Time{}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "tong_kim_inspect_retry"}
}

func (controller *TongKimController) ready(window gsactivity.Window, reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: window.OccurrenceID}
}

func (controller *TongKimController) readyAction(window gsactivity.Window, reason, action string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: window.OccurrenceID, Result: action}
}

func (controller *TongKimController) occurrenceWindow() (gsactivity.Window, bool) {
	if controller == nil || controller.bot == nil {
		return gsactivity.Window{}, false
	}
	if window, selected := controller.bot.selectedActivityWindow(gsactivity.ActivityTongKim); selected {
		return window, true
	}
	// Keep an exact native run even after the configured schedule ends or the
	// Director changes state. Reward/exit ownership is released only by the
	// server callback for this same occurrence and schedule revision.
	if controller.hasReply && controller.roleBound() &&
		controller.window.Activity == gsactivity.ActivityTongKim &&
		controller.window.OccurrenceID == controller.callback.Occurrence &&
		controller.window.ScheduleRevision == controller.callback.ScheduleRevision {
		return controller.window, true
	}
	return gsactivity.Window{}, false
}

// [FIX_TK_MAP_MOVEMENT_AUTHORITY 2026-09-08] Chỉ mở đi bộ khi thật sự ở
// chiến trường trong cửa sổ trận; không dùng vị trí để tự công nhận báo danh/thưởng.
func (controller *TongKimController) battlefieldMovementActive(window gsactivity.Window, now time.Time) bool {
	if controller == nil || controller.bot == nil || controller.bot.world == nil ||
		controller.bot.world.MapTemplateID() != tongKimBattleMapID {
		return false
	}
	if controller.hasReply && controller.callback.Occurrence == window.OccurrenceID &&
		(controller.callback.Phase == "CLOSING" || controller.callback.Phase == "RELEASED") {
		return false
	}
	serverNow, reason := controller.authoritativeServerNow(now)
	return reason == "" && !window.ReserveAt.IsZero() && !window.EndAt.IsZero() &&
		!serverNow.Before(window.ReserveAt) && serverNow.Before(window.EndAt)
}

func tongKimWindowAdmissionOpen(window gsactivity.Window, now time.Time) bool {
	if window.OccurrenceID == "" || window.ScheduleRevision == 0 || now.IsZero() ||
		window.ReserveAt.IsZero() || window.EndAt.IsZero() {
		return false
	}
	deadline := window.AdmissionUntil
	if deadline.IsZero() {
		deadline = window.EndAt
	}
	return !now.Before(window.ReserveAt) && !now.After(deadline) && now.Before(window.EndAt)
}

func (controller *TongKimController) authoritativeServerNow(localNow time.Time) (time.Time, string) {
	if controller == nil || controller.bot == nil {
		return time.Time{}, "tong_kim_runtime_unavailable"
	}
	serverNow, reason := controller.bot.authoritativeActivityServerNow(localNow)
	if reason != "" {
		return time.Time{}, "tong_kim_" + reason
	}
	return serverNow, ""
}

func (controller *TongKimController) worldBossHandoffBlocked(serverNow time.Time) bool {
	if controller == nil || controller.bot == nil || controller.bot.worldBoss == nil {
		return false
	}
	_, retained := controller.bot.worldBoss.retainedActivityWindow(serverNow)
	return retained
}

func (controller *TongKimController) hasEquivalentEvidence(callback gsscript.TongKimCallback) bool {
	if controller == nil || controller.bot == nil || controller.bot.activityDirector == nil ||
		callback.RunID == "" || callback.Epoch == 0 || callback.Phase == "IDLE" ||
		callback.Phase == "SELECTED" {
		return false
	}
	state := controller.bot.activityDirector.Snapshot()
	if !state.HasBinding || state.Binding.Activity != gsactivity.ActivityTongKim ||
		state.Binding.OccurrenceID != callback.Occurrence || state.Binding.RunID != callback.RunID ||
		state.Binding.Epoch != callback.Epoch {
		return false
	}
	return state.LastRoleRevision >= callback.Revision
}

func (controller *TongKimController) applyRetryPolicy(callback gsscript.TongKimCallback, now time.Time) {
	if controller == nil {
		return
	}
	switch callback.Status {
	// WINDOW_CLOSED trong lúc cửa sổ báo danh còn mở là "chiến trường chưa kịp
	// mở", không phải lời từ chối. Cho nó ĐÚNG chính sách lùi của BUSY: cùng
	// một bản chất "hỏi lại sau", cùng một trần, nên không sinh thêm một đường
	// thử lại thứ hai với nhịp riêng.
	case "BUSY", "WINDOW_CLOSED":
		controller.retries++
		delay := tongKimBusyRetryBase
		for attempt := 1; attempt < controller.retries && delay < tongKimBusyRetryCap; attempt++ {
			delay *= 2
			if delay > tongKimBusyRetryCap {
				delay = tongKimBusyRetryCap
			}
		}
		controller.retryAt = now.Add(delay)
	// [FIX_TK_RETRY 2026-09-03] Lệch quân số hai phe (CheckNumDif) là từ chối
	// TAM THỜI: cùng bản chất "hỏi lại sau" với BUSY, đi cùng chính sách lùi đó.
	// Xem tongKimServerRejected.
	case "REJECTED":
		if callback.Reason == "native_check_balance_rejected" {
			controller.retries++
			delay := tongKimBusyRetryBase
			for attempt := 1; attempt < controller.retries && delay < tongKimBusyRetryCap; attempt++ {
				delay *= 2
				if delay > tongKimBusyRetryCap {
					delay = tongKimBusyRetryCap
				}
			}
			controller.retryAt = now.Add(delay)
		} else {
			controller.retryAt = time.Time{}
			controller.retries = 0
		}
	case "REWARD_BLOCKED":
		controller.retryAt = now.Add(2 * time.Minute)
	default:
		controller.retryAt = time.Time{}
		controller.retries = 0
	}
}

func tongKimPriority(id TaskID) int {
	// Scheduled PK must beat emergency guild assistance after atomic item/dialog
	// work drains; snapshot tasks remain read-only and do not contend for leases.
	switch id {
	case TaskIDFutureTKCreateTeam:
		return TaskPrioritySelfDefense + 50
	case TaskIDFutureTKRegister:
		return TaskPrioritySelfDefense + 40
	case TaskIDFutureTKMove:
		return TaskPrioritySelfDefense + 30
	case TaskIDFutureTKCombat:
		return TaskPrioritySelfDefense + 20
	case TaskIDFutureTKReward:
		return TaskPrioritySelfDefense + 10
	default:
		return TaskPrioritySelfDefense + 1
	}
}

// terminalFailure dùng đúng một thước với tongKimServerRejected. Hai chỗ cùng
// hỏi "lượt này hỏng hẳn chưa" mà trả lời khác nhau là công thức livelock đã
// gặp nhiều lần trong mã này.
func (controller *TongKimController) terminalFailure(window gsactivity.Window, now time.Time) bool {
	if controller == nil || !controller.hasReply {
		return false
	}
	return tongKimServerRejected(controller.callback, window, now)
}

// tongKimServerRejected phân biệt LỜI TỪ CHỐI với CÂU "CHƯA TỚI LÚC".
//
// Ba mã NOT_READY / CAMP_MISMATCH / REJECTED nói về CHÍNH NHÂN VẬT: nó không đủ
// điều kiện, sai phe, hoặc bị loại. Những mã đó là chung cuộc, và chốt lại là
// đúng — hỏi lại cũng chỉ nhận cùng câu trả lời.
//
// WINDOW_CLOSED thì nói về THỜI GIAN, không nói gì về nhân vật. Trước khi chiến
// trường mở, đó là câu trả lời ĐÚNG của server và nó sẽ tự đổi. Coi nó là chung
// cuộc là tự loại mình khỏi một trận mà mình hoàn toàn đủ tư cách tham gia.
//
// Vì sao chuyện này xảy ra hàng loạt: mốc 20:50 trong activity-schedule.json là
// lúc GameCenter BẮT ĐẦU chạy Battle:ScheduleSongJin (tasklist.ini Task_09,
// TaskTime_02=2050). Từ đó còn cả một chuỗi RoundStart_GC → GlobalExcute →
// RoundStart_GS → OpenBattle trên 9 GameServer rồi mission mới thật sự tồn tại.
// Bot hỏi đúng mili-giây đầu tiên thì chắc chắn nhận WINDOW_CLOSED.
//
// Đo trên log 30/08/2026: lúc 20:50:00.45 có 237 dòng
// ACTIVITY_READINESS_REJECTED_BY_SERVER, TẤT CẢ mang
// reason=server_WINDOW_CLOSED:native_window_closed và decision=SKIPPED_NOT_READY.
// Kết quả: chỉ 59 trên 248 nhân vật còn sống báo danh được. Đó chính là "đến giờ
// báo danh tống kim, rất nhiều nhân vật chưa vào được".
//
// Cách chốt lại đúng: chỉ coi WINDOW_CLOSED là chung cuộc khi cửa sổ báo danh
// đã thật sự đóng. Còn trong cửa sổ thì hỏi lại — có trần thử lại ở
// applyRetryPolicy nên không thành vòng gửi gói vô hạn.
func tongKimServerRejected(callback gsscript.TongKimCallback,
	window gsactivity.Window, now time.Time) bool {

	switch callback.Status {
	case "NOT_READY", "CAMP_MISMATCH":
		return true
	case "REJECTED":
		// [FIX_TK_RETRY 2026-09-03] native_check_balance_rejected là từ chối TAM
		// THỜI theo luật quân số của server (mubingxiaowei.lua:CheckNumDif — hai
		// phe lệch nhau >= Battle.BTPLNUM_NUMDIF=6): đợi phe đông tiêu bớt là
		// vào được. Coi nó là chung cuộc như bản cũ thì 10/300 bot bị loại vĩnh
		// viễn khỏi trận dù đủ tư cách — đúng lỗ hổng "báo danh được 288/300".
		// Nguyên văn native_check_player_rejected (sai cấp, tân thủ, không bang)
		// và các lý do khác vẫn là chung cuộc.
		return callback.Reason != "native_check_balance_rejected"
	case "WINDOW_CLOSED":
		return !tongKimWindowAdmissionOpen(window, now)
	default:
		return false
	}
}

func (controller *TongKimController) Active() bool {
	return controller != nil && (controller.waiting != "" || controller.bindingOwned())
}

func (controller *TongKimController) BaiHuTangBlockReason() string {
	if controller == nil {
		return ""
	}
	if controller.waiting != "" {
		return "tong_kim_request_pending:" + controller.waiting
	}
	if !controller.hasReply {
		return ""
	}
	switch controller.phase() {
	case "ADMISSION", "ACTIVE", "CLOSING":
		return "tong_kim_phase:" + controller.phase()
	default:
		return ""
	}
}

// CombatMapID is authoritative only after the native bridge has returned a
// mission snapshot. It is deliberately not inferred from TeamState.MapID,
// whose value is a SubWorld instance identifier.
func (controller *TongKimController) CombatMapID() (int32, bool) {
	if controller == nil || !controller.hasReply || controller.callback.MapID <= 0 {
		return 0, false
	}
	switch controller.phase() {
	case "ADMISSION", "ACTIVE", "CLOSING":
		return controller.callback.MapID, true
	default:
		return 0, false
	}
}

func (controller *TongKimController) roleBound() bool {
	if controller == nil || !controller.hasReply || controller.callback.RunID == "" ||
		controller.callback.Epoch == 0 {
		return false
	}
	switch controller.phase() {
	case "ADMISSION", "ACTIVE", "CLOSING", "RELEASED":
		return true
	default:
		return false
	}
}

func (controller *TongKimController) bindingOwned() bool {
	return controller.roleBound() && controller.phase() != "RELEASED"
}

func (controller *TongKimController) reset(window gsactivity.Window) {
	controller.movementSide = 0
	controller.reward = tongKimRewardState{}
	controller.leaderRegroupRun = ""
	controller.leaderRegroupSeq = 0
	controller.leaderRegroupObservedAt = time.Time{}
	controller.movementSideRun = ""
	controller.movementSideEpoch = 0
	controller.movementSidePersistedKey = ""
	controller.movementSideSource = ""
	controller.rearCampSince = time.Time{}
	controller.tongKimResetLaneProgress()
	controller.window = window
	controller.callback = gsscript.TongKimCallback{}
	controller.hasReply = false
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	controller.nextPoll = time.Time{}
	controller.retryAt = time.Time{}
	controller.retries = 0
	controller.staleSignupDialog = false
	controller.travelAt = time.Time{}
	controller.travelBackoff = 0
}

func (controller *TongKimController) event(name string, fields ...any) {
	if controller != nil && controller.bot != nil && controller.bot.log != nil {
		controller.bot.log.Event(name, fields...)
	}
}

// tongKimAdmissionStaggerCap là quãng rải tối đa cho đợt báo danh.
//
// Cửa sổ báo danh cấu hình là 13 phút. Rải trong 4 phút đầu giữ lại gần 9 phút
// dự phòng cho các nhân vật phải thử lại, mà vẫn đủ dài để đợt gọi script không
// còn là một đỉnh nhọn.
const tongKimAdmissionStaggerCap = 4 * time.Minute

// tongKimAdmissionDelayFor rải thời điểm gọi báo danh của từng nhân vật, tất
// định theo tên nhân vật.
//
// VÌ SAO CẦN: cửa sổ báo danh mở đúng ReserveAt, và mọi nhân vật cùng thấy nó
// mở trong cùng một nhịp. Cả hạm đội gọi c2s_scriptcall vào cùng một giây, mà
// GameServer là vòng lặp ĐƠN LUỒNG ~18 khung/giây — mỗi lệnh script chạy trọn
// trong một khung.
//
// Đo trên log server 31/08/2026, đúng chỗ này: cửa sổ mở lúc 20:50:00, và lúc
// 20:50:06 GameServer ghi LostFps 110 khung trên một luồng — khoảng 6 giây đứng
// hình — rồi tụt dần 62, 13, 0 ở ba giây kế. Cùng lúc đó log bot có 285 nhân vật
// gửi TONG_KIM_REQUEST_SENT. Server đứng hình thì chính các lệnh báo danh đó
// hết hạn biên nhận, nên đợt dồn vừa gây mất khung vừa tự làm hỏng việc của
// mình.
//
// Rải nhịp KHÔNG làm ai bị loại: cửa sổ dài 13 phút, quãng rải tối đa 4 phút, và
// nhân vật nào chưa vào được vẫn thử lại tới khi cửa sổ đóng. Đây cũng đúng luật
// vận hành đặt ra — không cần vào cùng một đợt, nhưng mọi nhân vật đang online
// đều phải vào được.
//
// Tất định theo tên chứ không ngẫu nhiên: đổi GameServer hay đăng nhập lại thì
// phiên mới phải tính ra đúng chỗ cũ trong hàng, nếu không mỗi lần reconnect là
// một lần bot nhảy về đầu hàng và cả đàn dồn cục trở lại.
func tongKimAdmissionDelayFor(role string, window gsactivity.Window) time.Duration {
	if role == "" || window.ReserveAt.IsZero() {
		return 0
	}
	span := tongKimAdmissionStaggerCap
	// Không bao giờ rải quá nửa cửa sổ: nửa còn lại là chỗ để thử lại.
	if deadline := window.AdmissionDeadline(); !deadline.IsZero() &&
		deadline.After(window.ReserveAt) {

		if half := deadline.Sub(window.ReserveAt) / 2; half < span {
			span = half
		}
	}
	if span <= 0 {
		return 0
	}
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return time.Duration(uint64(hash%1000) * uint64(span) / 1000)
}

// tongKimAdmissionStaggerReady cho biết đã tới lượt của nhân vật này chưa.
//
// Chỉ áp dụng khi CHƯA sở hữu suất nào: đã vào trận rồi thì mọi lệnh sau đó
// (INSPECT, REWARD, LEAVE) là việc của riêng nhân vật đó, không phải một đợt.
func (controller *TongKimController) tongKimAdmissionStaggerReady(window gsactivity.Window,
	serverNow time.Time) (time.Time, bool) {

	if controller == nil || controller.bot == nil || controller.bindingOwned() {
		return time.Time{}, true
	}
	if window.ReserveAt.IsZero() || serverNow.IsZero() {
		return time.Time{}, true
	}
	openAt := window.ReserveAt.Add(tongKimAdmissionDelayFor(controller.bot.role, window))
	if !serverNow.Before(openAt) {
		return time.Time{}, true
	}
	return openAt, false
}

// minDuration trả về quãng ngắn hơn trong hai quãng.
func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

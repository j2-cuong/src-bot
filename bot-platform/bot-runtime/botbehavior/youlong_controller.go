package botbehavior

import (
	"fmt"
	"math/rand"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Mật Thất Du Long — bản HOÀN TẤT NHANH.
//
// Bản cũ lái nhân vật đi hết một phiên thật: xin vé, vào phòng, gọi NPC, đánh
// tay đôi, lật thưởng, đổi thưởng, đi ra. Hai nghìn tám trăm dòng cho một chuỗi
// hai mươi tư pha, và trên log 24/08/2026 KHÔNG một nhân vật nào trong số 144
// đi qua được nó — cả hạm đội đều thoát bằng đường quá hạn
// (PROGRESSION_STAGE stalled_from=youlong), tức phần thưởng không bao giờ tới
// mà thời gian thì vẫn mất.
//
// Bản này bỏ phần ĐÁNH, giữ nguyên phần NHÌN THẤY ĐƯỢC. Nhân vật vẫn vào đúng
// phòng mật thất bằng đúng đường của hoạt động thật, đứng trong đó khoảng mười
// phút, phần thưởng rơi rải rác suốt quãng đó, rồi đi ra. Từ ngoài nhìn vào,
// nó là một lượt Du Long bình thường; thứ duy nhất thiếu là con NPC bị đánh.
//
// Với sổ sách của server, một "lượt" ở đây làm đúng những gì
// youlongmibao_gs.lua:563 làm cho một lượt thật:
//
//	2106:14 += 1   tổng lượt đã tiêu của hạn mức
//	2106:3  += 1   bộ đếm bảng thưởng Du Long
//	2106:2  = GetTime()  thời điểm khiêu chiến gần nhất
//	SpecialEvent.ActiveGift:AddCounts(me, 17)  tiến độ năng động
//
// cộng phần thưởng do Go quay (youlong_rewards.go) và dòng thông báo do Go
// soạn. Hạn mức vẫn là hạn mức thật của server:
//
//	remaining = max(0, ServerOpenDay * 50 - GetTask(2106, 14))
const (
	TaskIDYoulongVisit TaskID = "YOULONG_FAST_COMPLETE"

	// youlongTaskPriority đứng cao như bản cũ, và vì đúng cái lý do cũ: khi nhân
	// vật ĐANG Ở TRONG phòng thì không task nào được cướp lượt và bỏ nó lại
	// trong đó. Chỉ tự vệ mới được chen lên trên.
	youlongTaskPriority            = 2250
	youlongCheckpointVersion uint8 = 2

	// youlongDailyRunBudget là số lượt ghi nhận trong MỘT vòng ngày.
	//
	// Hạn mức tích luỹ của server là ServerOpenDay * 50, nên một nhân vật mới
	// trên server mở hai mươi ngày có sẵn cả nghìn lượt. Xả hết một lần thì túi
	// đầy ngay ở lượt thứ vài trăm và phần còn lại rơi xuống đất. Năm mươi là
	// đúng hạn một ngày chơi thật: nợ cũ vơi dần qua từng ngày, túi không vỡ.
	youlongDailyRunBudget = int32(50)

	// Server tự đẩy người chơi ra sau đúng sáu phút. Rời trong khoảng 4:30-5:00
	// vừa giữ nhịp giống người chơi, vừa chừa ít nhất một phút cho tải cao và gói
	// LEAVE trước khi timer bản đồ giành quyền điều khiển.
	youlongDwellMinimum = 4*time.Minute + 30*time.Second
	youlongDwellJitter  = 30 * time.Second

	// ENTER receipt và world sync có thể đảo thứ tự trên mạng. Chỉ coi ảnh chụp
	// ngoài phòng là một lần egress nếu đã từng thấy map phòng, hoặc quá khoảng
	// hội tụ ngắn này sau receipt ENTER.
	youlongMapConvergenceGrace = 10 * time.Second

	youlongInspectTimeout  = 20 * time.Second
	youlongEnterTimeout    = 30 * time.Second
	youlongGrantTimeout    = 30 * time.Second
	youlongLeaveTimeout    = 30 * time.Second
	youlongRetryDelay      = 45 * time.Second
	youlongWatchdogTimeout = 25 * time.Minute
	youlongReceiptTTL      = 2 * time.Minute
	youlongReceiptQueueMax = 16

	// youlongReconnectAfter là hạn "không biết gì" trước khi đòi dựng lại phiên.
	// Chỉ dùng cho lỗi truyền tin: biên nhận không về VÀ cũng không biết lệnh có
	// tới server hay không.
	youlongReconnectAfter = 120 * time.Second

	// youlongMemoryKeyCredited là khoá của dailyRoleMemory: số lượt ĐÃ GHI NHẬN
	// hôm nay của nhân vật này.
	//
	// Vì sao không để trên controller: controller dựng lại cùng Bot mỗi lần vào
	// game. Ngân sách 50 lượt/ngày mà chỉ nhớ trên controller thì mỗi lần rớt
	// mạng là một ngân sách mới — một đêm mất kết nối chục lần là xả sạch cả kho
	// lượt tích luỹ và vỡ túi.
	//
	// Nhớ SỐ ĐÃ GHI chứ không phải cờ "xong rồi" là để phân biệt hai chuyện anh
	// hỏi: lượt đi dở thì làm tiếp cho đủ phần còn thiếu, còn ngân sách của ngày
	// thì không được cấp lại.
	youlongMemoryKeyCredited = "youlong.credited"
	youlongMemoryKeyLedger   = "youlong.ledger"
)

type YoulongControllerConfig struct {
	Role    string
	Enabled bool
}

func (config YoulongControllerConfig) normalized() YoulongControllerConfig {
	config.Role = strings.TrimSpace(config.Role)
	return config
}

type youlongPhase uint8

const (
	youlongIdle youlongPhase = iota
	youlongInspectSend
	youlongInspectWait
	youlongEnterSend
	youlongEnterWait
	youlongDwell
	youlongGrantWait
	youlongLeaveSend
	youlongLeaveWait
)

func (phase youlongPhase) String() string {
	switch phase {
	case youlongInspectSend:
		return "INSPECT_LEDGER"
	case youlongInspectWait:
		return "WAIT_LEDGER"
	case youlongEnterSend:
		return "ENTER_ROOM"
	case youlongEnterWait:
		return "WAIT_ENTER"
	case youlongDwell:
		return "IN_ROOM"
	case youlongGrantWait:
		return "WAIT_CREDIT_RECEIPT"
	case youlongLeaveSend:
		return "LEAVE_ROOM"
	case youlongLeaveWait:
		return "WAIT_LEAVE"
	default:
		return "IDLE"
	}
}

func parseYoulongPhase(value string) (youlongPhase, bool) {
	switch strings.TrimSpace(value) {
	case "", "IDLE":
		return youlongIdle, true
	case "INSPECT_LEDGER":
		return youlongInspectSend, true
	case "WAIT_LEDGER":
		return youlongInspectWait, true
	case "ENTER_ROOM":
		return youlongEnterSend, true
	case "WAIT_ENTER":
		return youlongEnterWait, true
	case "IN_ROOM":
		return youlongDwell, true
	case "WAIT_CREDIT_RECEIPT":
		return youlongGrantWait, true
	case "LEAVE_ROOM":
		return youlongLeaveSend, true
	case "WAIT_LEAVE":
		return youlongLeaveWait, true
	default:
		return youlongIdle, false
	}
}

// youlongPhaseInsideRoom cho biết pha nào chỉ hợp lệ khi nhân vật ĐANG Ở TRONG
// phòng. Dùng để so với bản đồ quyền lực sau một lần bàn giao GameServer.
func youlongPhaseInsideRoom(phase youlongPhase) bool {
	return phase == youlongDwell || phase == youlongGrantWait ||
		phase == youlongLeaveSend || phase == youlongLeaveWait
}

// YoulongCheckpoint bắc qua một lần bàn giao GameServer.
//
// Nó KHÔNG phải nguồn xác thực: bộ đếm 2106:14 của server mới là. Sau khi dựng
// lại, controller luôn hỏi lại sổ bằng INSPECT trước khi ghi thêm lượt nào, nên
// điểm dừng giữa chừng cùng lắm là tốn một lệnh đọc và một lần ra khỏi phòng.
type YoulongCheckpoint struct {
	Version uint8
	Role    string
	Phase   string
	Day     string
	DoneFor string

	UsedBefore  int32
	Limit       int32
	CreditedRun int32
}

type YoulongController struct {
	config  YoulongControllerConfig
	log     *botlog.Logger
	bot     *Bot
	send    Sender
	limiter *OperationLimiter
	random  *rand.Rand

	phase   youlongPhase
	day     string
	doneFor string

	// deadEndLoggedFor là ngày đã ghi dòng "thành phố xuất phát không có map Du
	// Long". Một dòng mỗi ngày là đủ: đó là hằng số cấu hình, không phải sự kiện.
	deadEndLoggedFor string

	// used/limit là ảnh chụp sổ server ở lần INSPECT gần nhất. usedCursor là con
	// số dùng cho chốt so-rồi-mới-ghi của lệnh đang bay.
	used        int32
	limit       int32
	usedCursor  int32
	inside      bool
	roomMapSeen bool
	// authoritativeOutside remembers a real egress while a FAST mutation is
	// still waiting for its receipt. A later timeout must inspect again at the
	// town, not send a redundant LEAVE merely because the phase is GRANT_WAIT.
	authoritativeOutside bool

	batch       []youlongBatchEntry
	batchIndex  int
	batchTarget int32
	credited    int32

	// dwellUntil là lúc được phép rời phòng; nextEntryAt là lúc dòng thưởng kế
	// tiếp được gửi. Hai mốc này rải phần thưởng đều trong quãng đứng phòng thay
	// vì bắn hết trong ba giây.
	enteredAt   time.Time
	dwellUntil  time.Time
	nextEntryAt time.Time

	receipts []youlongReceiptEnvelope

	pendingAction     string
	pendingDay        string
	pendingIntent     string
	pendingUsedBefore int32

	actionDeadline time.Time
	nextTry        time.Time
	unknownSince   time.Time
	unknownReason  string

	// rejectStreak đếm số lần ENTER bị server từ chối LIÊN TIẾP. Xem deferRetry.
	rejectStreak int
}

type youlongReceiptEnvelope struct {
	receipt    gsscript.YoulongReceipt
	observedAt time.Time
}

func NewYoulongController(config YoulongControllerConfig, log *botlog.Logger, bot *Bot,
	send Sender, limiter *OperationLimiter, random *rand.Rand) *YoulongController {

	return &YoulongController{
		config: config.normalized(), log: log, bot: bot, send: send, limiter: limiter,
		random: random,
	}
}

func YoulongTaskDefinition() TaskDefinition {
	return TaskDefinition{
		TaskID: TaskIDYoulongVisit, TaskGroup: TaskGroupMaintenance,
		Priority:            youlongTaskPriority,
		RequiredSnapshots:   []SnapshotKind{SnapshotLogin, SnapshotCharacter},
		RecheckSnapshots:    []SnapshotKind{SnapshotInventory, SnapshotServerTime},
		EventConflictPolicy: EventConflictAllow,
		RequiredLeases:      []LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
		WatchdogTimeout:     youlongWatchdogTimeout,
		Description:         "run one Youlong room visit and credit the day's rewards",
	}
}

// Active nói "đang có một lượt Du Long dở dang". Trong lúc đó không task nào
// được kéo nhân vật ra khỏi phòng.
func (controller *YoulongController) Active() bool {
	return controller != nil && controller.phase != youlongIdle
}

// InsideRoom cho biết nhân vật đang đứng trong mật thất theo hiểu biết của
// controller. Các cổng di chuyển dùng nó để không kéo nhân vật đi nơi khác.
func (controller *YoulongController) InsideRoom() bool {
	return controller != nil && (controller.inside || controller.roomMapSeen ||
		youlongPhaseInsideRoom(controller.phase))
}

// SettledForDay trả lời: Du Long của NGÀY `day` (định dạng "20060102") đã xong
// chưa, theo đúng luật vận hành mục 16 — check hành trang và cường hóa chỉ
// được chạy SAU khi đi Du Long xong.
//
//	day rỗng        → giờ server chưa tin được: rơi về cổng mức PHIÊN
//	                  (đang có lượt dở dang là chưa xong), không khoá vĩnh viễn
//	doneFor == day  → đã chốt xong hôm nay (finishDay đã chạy)
//	còn lại         → hôm nay còn phải đi (chưa INSPECT, giữa hai đợt, ...)
//
// [REQ16_HOURLY_CHAIN 2026-09-05]
func (controller *YoulongController) SettledForDay(day string) bool {
	if controller == nil {
		return true
	}
	if day == "" {
		return !controller.Active()
	}
	return !controller.Active() && controller.doneFor == day
}

// HourlyChainPendingReason trả lời vì sao chuỗi theo giờ CHƯA được mở cho ngày
// `day` ("20060102"); rỗng nghĩa là đã mở. Đưa vào log để vận hành nhìn thấy
// chính xác bot đang chờ Du Long ở pha nào.
func (controller *YoulongController) HourlyChainPendingReason(day string) string {
	if controller == nil {
		return ""
	}
	// [FIX_YOULONG_DAY_LATCH 2026-09-06] Du Long tắt bằng cấu hình thì KHÔNG có
	// mắt xích nào để chờ. Reconcile trả NOT_APPLICABLE cho ca này, còn hàm này
	// trước đây vẫn trả "youlong_day_pending" — tức profile nào tắt Du Long là
	// tự khoá vĩnh viễn check hành trang + cường hóa. Hai câu trả lời phải khớp.
	if !controller.config.Enabled {
		return ""
	}
	if controller.Active() {
		return "youlong_active:" + controller.phase.String()
	}
	if day == "" {
		return "server_clock_unknown"
	}
	if controller.doneFor != day {
		return "youlong_day_pending"
	}
	return ""
}

func (controller *YoulongController) HandleScriptCallback(event gsscript.CallbackEvent,
	now time.Time) bool {

	if controller == nil {
		return false
	}
	receipt, matched, err := gsscript.ParseYoulongReceipt(event)
	if !matched {
		return false
	}
	if err != nil {
		controller.event("YOULONG_RECEIPT_INVALID", "error", err, "outbound", false)
		return true
	}
	initialDelta := int32(0)
	if receipt.Action == "FAST" && receipt.UsedAfter > receipt.UsedBefore {
		initialDelta = receipt.UsedAfter - receipt.UsedBefore
	}
	creditedToday, creditedDelta := reconcileDailyRoleCounter(controller.config.Role,
		youlongMemoryKeyCredited, youlongMemoryKeyLedger, receipt.Day,
		receipt.UsedAfter, initialDelta)
	if creditedDelta > 0 {
		controller.event("YOULONG_LEDGER_PROGRESS", "day", receipt.Day,
			"action", receipt.Action, "intent", receipt.Intent,
			"delta", creditedDelta, "credited_today", creditedToday,
			"used_after", receipt.UsedAfter, "outbound", false)
	}
	correlated := controller.receiptMatchesPending(receipt)
	if correlated {
		controller.pruneReceipts(now)
		if len(controller.receipts) >= youlongReceiptQueueMax {
			dropped := controller.receipts[0].receipt
			controller.receipts = controller.receipts[1:]
			controller.event("YOULONG_RECEIPT_QUEUE_TRIMMED", "action", dropped.Action,
				"day", dropped.Day, "intent", dropped.Intent, "outbound", false)
		}
		controller.receipts = append(controller.receipts, youlongReceiptEnvelope{
			receipt: receipt, observedAt: now,
		})
		controller.clearUnknown()
	}
	controller.event("YOULONG_RECEIPT", "action", receipt.Action, "status", receipt.Status,
		"day", receipt.Day, "runs", receipt.Runs, "used_before", receipt.UsedBefore,
		"used_after", receipt.UsedAfter, "limit", receipt.Limit, "granted", receipt.Granted,
		"inside", receipt.Inside, "detail", receipt.Detail, "correlated", correlated,
		"queue_depth", len(controller.receipts), "outbound", false)
	if correlated && controller.bot != nil && controller.bot.scheduler != nil {
		controller.bot.scheduler.WakeTaskFromEvidence(TaskIDYoulongVisit,
			"youlong_receipt_arrived")
	}
	return true
}

// ObserveAuthoritativeWorld đối chiếu pha local với map thật. Timer bản đồ Du
// Long có quyền đẩy nhân vật ra mà không đi qua lệnh LEAVE của controller, nên
// map phải thắng mọi cờ local để không khoá cả scheduler ở IN_ROOM mãi mãi.
func (controller *YoulongController) ObserveAuthoritativeWorld(snapshot ServerSnapshot,
	generation uint64, now time.Time) {

	if controller == nil || generation == 0 || snapshot.Generation != generation ||
		!snapshot.Character.LoginCompleted || !snapshot.Character.Meta.Known ||
		snapshot.Character.Meta.Generation != generation || snapshot.Character.MapID == 0 {
		return
	}
	if youlongMap(snapshot.Character.MapID) {
		if !controller.roomMapSeen {
			controller.event("YOULONG_ROOM_MAP_OBSERVED", "map_id", snapshot.Character.MapID,
				"phase", controller.phase.String(), "outbound", false)
		}
		controller.inside = true
		controller.roomMapSeen = true
		controller.authoritativeOutside = false
		return
	}
	if !youlongPhaseInsideRoom(controller.phase) {
		controller.inside = false
		controller.roomMapSeen = false
		controller.authoritativeOutside = true
		return
	}
	if !controller.roomMapSeen && (controller.enteredAt.IsZero() ||
		now.Sub(controller.enteredAt) < youlongMapConvergenceGrace) &&
		controller.phase != youlongLeaveSend && controller.phase != youlongLeaveWait {
		return
	}
	// FAST is a compare-and-write mutation. Let its receipt (or its bounded
	// deadline) settle before discarding the batch, otherwise an egress world
	// sync can erase a committed receipt before daily memory records the runs.
	if controller.phase == youlongGrantWait && (controller.hasPendingReceipt(now) ||
		!controller.actionDeadline.IsZero() && now.Before(controller.actionDeadline)) {
		controller.inside = false
		controller.roomMapSeen = false
		controller.authoritativeOutside = true
		return
	}

	controller.event("YOULONG_AUTHORITATIVE_EGRESS", "map_id", snapshot.Character.MapID,
		"phase", controller.phase.String(), "credited", controller.credited,
		"outbound", false)
	controller.settleOutsideRoom(now, "authoritative_map_exit")
}

// NeedsReconnect chỉ đúng khi một lệnh GHI đã rời máy mà không biết server có
// nhận không. Đọc sổ thì không bao giờ đòi dựng lại phiên — đây đúng là chốt đã
// biến watchdog thành nguồn bão đăng nhập ở bản trước.
func (controller *YoulongController) NeedsReconnect(now time.Time) bool {
	return controller != nil && !controller.unknownSince.IsZero() &&
		now.Sub(controller.unknownSince) >= youlongReconnectAfter
}

func (controller *YoulongController) Reconcile(context TaskContext) TaskEvaluation {
	if controller == nil {
		return youlongEvaluation(TaskStatusNotApplicable, "youlong_controller_unavailable",
			"", time.Time{}, "")
	}
	if !controller.config.Enabled {
		return youlongEvaluation(TaskStatusNotApplicable, "youlong_disabled",
			"feature_flag_off", time.Time{}, "")
	}
	day, dayKnown := controller.serverDay(context.Now)
	if !dayKnown {
		return youlongEvaluation(TaskStatusWaitingData, "youlong_server_day_unknown",
			"server_clock_unstable", context.Now.Add(taskPollInterval), "")
	}
	controller.rollDay(day)
	if controller.phase == youlongIdle {
		if controller.doneFor == day {
			return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_day_complete", "",
				time.Time{}, day)
		}
		// Ngân sách ngày do dailyRoleMemory giữ nên nó sống qua mọi lần vào lại.
		// Chặn ở đây để một phiên mới không tốn lệnh INSPECT chỉ để biết là hết.
		//
		// [FIX_YOULONG_DAY_LATCH 2026-09-06] Trả DONE_FOR_PERIOD thì PHẢI chốt
		// doneFor. Đây là chỗ hai thước đo "Du Long xong chưa" lệch nhau và
		// khoá chết nhân vật giữa thôn:
		//
		//   - task/làn sóng tiến trình hỏi STATUS  → hết ngân sách = XONG;
		//   - chuỗi theo giờ (mục 16) hỏi doneFor  → vẫn "youlong_day_pending".
		//
		// Nhánh này không đụng doneFor, nên chuỗi Du Long → check hành trang →
		// cường hóa KHÔNG BAO GIỜ mở, trong khi progression wave đã bước qua
		// youlong sang complete. Nhân vật thành ra "xong hết việc" theo một bên
		// và "chưa đi Du Long" theo bên kia: 0 tác vụ chạy, đứng im ở Long Môn
		// Trấn.
		//
		// Bằng chứng phiên 22:43–23:20 ngày 06/09/2026: state_daily hôm đó có
		// youlong_done=50 (= youlongDailyRunBudget) cho 297 role — do 300 nhân
		// vật CŨ ghi lúc 21:13–21:19 rồi bị xóa, nhân vật mới trùng tên hydrate
		// lại đúng con số ấy. 5 bot còn ở map 2 lúc cuối log đều mang cặp
		// `active_tasks=0` + `LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED
		// reason=youlong_day_pending`, và PROGRESSION_STAGE ghi stage=youlong với
		// stage=complete TRÙNG mốc thời gian tới từng phần triệu giây.
		//
		// finishDay là đúng ngữ nghĩa "ngày này khỏi đi nữa": nó chốt doneFor,
		// reset phase và xoá nextTry — cùng đường mà lượt đi thật dùng khi tiêu
		// hết lượt.
		if recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day) >=
			youlongDailyRunBudget {
			controller.finishDay(day, "daily_budget_spent")
			return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_daily_budget_spent", "",
				time.Time{}, day)
		}
		// THÀNH PHỐ NGÕ CỤT PHẢI KẾT THÚC, KHÔNG ĐƯỢC THỬ LẠI MÃI.
		//
		// Kiểm lại từ chính cấu hình máy chủ, không từ tài liệu
		// (Gamecenter/setting/worldset.txt cột GAMESVR_SET_9 + youlongmibao_mapid.txt):
		// 28 map Du Long 1665–1692 chia đúng 4 map cho mỗi GS1..GS7, GS8 và GS9
		// không nhận map nào; mà map 8 (Ba Lăng Huyện) và map 22 (Thiên Vương
		// Bang) là hai thành phố DUY NHẤT nằm trên GS8. Mọi thành phố còn lại
		// (1..7, 23..29) đều nằm trên một GS có map Du Long.
		//
		// Vì Battle/tbYouManager:FindMap chỉ nhận map thoả SubWorldID2Idx >= 0 —
		// tức map phải nằm trên CHÍNH GameServer nhân vật đang đứng — nhân vật
		// trú ở map 8 bị từ chối VĨNH VIỄN, không phải vì hết chỗ.
		//
		// Bản trước biết điều đó (nó ghi hẳn YOULONG_TOWN_HAS_NO_ROOMS kèm gợi ý
		// "doi thanh pho xuat phat") nhưng vẫn chỉ lùi hạn rồi thử lại, nên
		// nhiệm vụ không bao giờ rời trạng thái "đang dở". Hậu quả KHÔNG dừng ở
		// Du Long: nó là một cổng tiến trình cá nhân, nên luyện cấp bị chặn bằng
		// training_admission_invalid:personal_progression_pending_YOULONG_FAST_COMPLETE
		// và DAILY_BLESSING_PRAY bị park bằng
		// item_workflow_owned_by:YOULONG_FAST_COMPLETE.
		//
		// Đo trên log 02/09/2026: 18 nhân vật của ba PT (PT008, PT098, PT128)
		// đứng nguyên ở map 8 suốt phiên với 0 dòng TRAINING_SPOT_PLAN — đúng
		// "một đám bang Hắc Minh ở tiền trang Ba Lăng Huyện mà không làm gì
		// luôn" (mục 6) và "VânSơn không đi du long luôn" (mục 5).
		//
		// Chốt theo HomeMapID chứ không theo map đang đứng: câu hỏi là "chỗ xuất
		// phát của nhân vật này có cửa không", và nó phải trả lời được cả khi
		// nhân vật đang ở bãi luyện cấp — nếu không thì mỗi lần về thành lại thử
		// lại từ đầu.
		if name, dead := youlongTownHasNoRooms(controller.homeTownMapID()); dead {
			controller.markDeadEndTown(day, name)
			// [FIX_YOULONG_DAY_LATCH 2026-09-06] Cùng lý do như nhánh hết ngân
			// sách: thành phố không có cửa Du Long là câu trả lời CUỐI cho ngày
			// hôm nay, nên chuỗi theo giờ phải được mở. Không chốt doneFor ở đây
			// thì nhân vật trú ở map 8/22 vĩnh viễn không check hành trang và
			// không cường hóa được — đúng lỗi cũ, chỉ đổi nguyên nhân.
			controller.finishDay(day, "home_town_has_no_rooms")
			return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_home_town_has_no_rooms",
				"", time.Time{}, day)
		}
	}
	if controller.phase != youlongIdle {
		return youlongEvaluation(TaskStatusReady,
			"youlong_"+strings.ToLower(controller.phase.String()), "",
			controller.pacingDeadline(context.Now), day)
	}
	if !controller.nextTry.IsZero() && context.Now.Before(controller.nextTry) {
		return youlongEvaluation(TaskStatusCooldown, "youlong_retry_pending", "",
			controller.nextTry, day)
	}
	return youlongEvaluation(TaskStatusReady, "youlong_visit_due", "", time.Time{}, day)
}

func (controller *YoulongController) Step(context TaskStepContext) TaskStepResult {
	if controller == nil {
		return youlongStep(TaskStatusNotApplicable, "youlong_controller_unavailable", "",
			time.Time{}, "", nil)
	}
	now := context.Now
	day, dayKnown := controller.serverDay(now)
	if !dayKnown {
		return youlongStep(TaskStatusWaitingData, "youlong_server_day_unknown",
			"server_clock_unstable", now.Add(taskPollInterval), "", nil)
	}
	controller.rollDay(day)

	switch controller.phase {
	case youlongIdle:
		if controller.doneFor == day {
			return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
				time.Time{}, day, nil)
		}
		if !controller.nextTry.IsZero() && now.Before(controller.nextTry) {
			return youlongStep(TaskStatusCooldown, "youlong_retry_pending", "",
				controller.nextTry, day, nil)
		}
		return controller.stepInspect(now, day)
	case youlongInspectSend:
		return controller.stepInspect(now, day)
	case youlongInspectWait:
		return controller.stepInspectWait(now, day)
	case youlongEnterSend:
		return controller.stepEnter(now, day)
	case youlongEnterWait:
		return controller.stepEnterWait(now, day)
	case youlongDwell:
		return controller.stepDwell(now, day)
	case youlongGrantWait:
		return controller.stepGrantWait(now, day)
	case youlongLeaveSend:
		return controller.stepLeave(now, day)
	case youlongLeaveWait:
		return controller.stepLeaveWait(now, day)
	}
	controller.reset("unknown_phase")
	return youlongStep(TaskStatusReady, "youlong_phase_reset", "", now, day, nil)
}

func (controller *YoulongController) Recover(context TaskRecoveryContext) TaskRecoveryResult {
	if controller == nil {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "controller_unavailable"}
	}
	// Chỉ pha CHỜ BIÊN NHẬN GHI mới cần dựng lại phiên, và cũng chỉ khi không
	// biết lệnh có tới không. Mọi pha còn lại thử lại tại chỗ là đủ.
	if controller.phase == youlongGrantWait && !controller.unknownSince.IsZero() {
		return TaskRecoveryResult{Action: TaskRecoveryReconnect, Detail: controller.unknownReason}
	}
	// Watchdog nổ khi nhân vật còn trong phòng thì việc cần làm là ĐI RA, không
	// phải quên hết rồi để nó đứng trong đó tới hết phiên.
	if youlongPhaseInsideRoom(controller.phase) {
		controller.setPhase(youlongLeaveSend, "watchdog_timeout")
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "youlong_leave_room"}
	}
	controller.deferRetry(context.Now, "watchdog_timeout")
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "youlong_retry_in_place"}
}

func (controller *YoulongController) Checkpoint() YoulongCheckpoint {
	if controller == nil {
		return YoulongCheckpoint{}
	}
	return YoulongCheckpoint{
		Version: youlongCheckpointVersion, Role: controller.config.Role,
		Phase: controller.phase.String(), Day: controller.day, DoneFor: controller.doneFor,
		UsedBefore: controller.used, Limit: controller.limit, CreditedRun: controller.credited,
	}
}

func (controller *YoulongController) Restore(checkpoint YoulongCheckpoint, _ uint64,
	_ ServerSnapshot, now time.Time) error {

	if controller == nil {
		return fmt.Errorf("youlong: controller unavailable")
	}
	if checkpoint.Version != youlongCheckpointVersion {
		return fmt.Errorf("youlong: checkpoint version %d", checkpoint.Version)
	}
	phase, ok := parseYoulongPhase(checkpoint.Phase)
	if !ok {
		return fmt.Errorf("youlong: invalid phase %q", checkpoint.Phase)
	}
	// Chỉ "ngày đã xong" được mang qua. Lô đang quay dở KHÔNG được mang qua:
	// phần thưởng của nó có thể đã vào túi mà biên nhận chưa kịp về, và cách
	// duy nhất biết chắc là hỏi lại sổ của server.
	//
	// Nếu phiên trước đứt lúc còn trong phòng thì việc đầu tiên là ĐI RA. INSPECT
	// cũng trả về cờ inside nên đường này chỉ là lối tắt, không phải nguồn tin.
	controller.doneFor = strings.TrimSpace(checkpoint.DoneFor)
	controller.day = strings.TrimSpace(checkpoint.Day)
	controller.reset("checkpoint_restore")
	if youlongPhaseInsideRoom(phase) {
		controller.setPhase(youlongLeaveSend, "checkpoint_inside_room")
	}
	controller.event("YOULONG_CHECKPOINT_RESTORED", "day", controller.day,
		"done_for", controller.doneFor, "checkpoint_phase", checkpoint.Phase, "outbound", false)
	_ = now
	return nil
}

// ---------------------------------------------------------------------------
// Các pha
// ---------------------------------------------------------------------------

func (controller *YoulongController) stepInspect(now time.Time, day string) TaskStepResult {
	if controller.bot != nil {
		if reason := controller.bot.youlongAdmissionBlock(); reason != "" {
			return youlongStep(TaskStatusCooldown, "youlong_inspect_admission_wait",
				reason, now.Add(taskPollInterval), day, nil)
		}
	}
	packet, err := gsscript.BuildYoulongInspect(day)
	if err != nil {
		controller.finishDay(day, "inspect_packet_invalid")
		return youlongStep(TaskStatusDoneForPeriod, "youlong_inspect_packet_invalid",
			err.Error(), time.Time{}, day, nil)
	}
	return controller.sendCommand(packet, now, day, "INSPECT", "", 0,
		youlongInspectWait, youlongInspectTimeout, "youlong_inspect_sent", false)
}

func (controller *YoulongController) stepInspectWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "INSPECT",
		"youlong_inspect", false)
	if !ready {
		return result
	}
	controller.used = receipt.UsedAfter
	controller.limit = receipt.Limit
	controller.inside = receipt.Inside
	controller.authoritativeOutside = !receipt.Inside

	// Còn kẹt trong phòng từ phiên trước: ra trước đã, lượt mới tính sau.
	if receipt.Inside {
		controller.setPhase(youlongLeaveSend, "inspect_found_inside")
		return youlongStep(TaskStatusReady, "youlong_leave_stale_room", "", now, day, nil)
	}
	if controller.doneFor == day {
		return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
			time.Time{}, day, nil)
	}
	remaining := receipt.Remaining()
	if remaining < 1 {
		controller.finishDay(day, "quota_exhausted")
		// [GAMESTATE 2026-09-05] cột youlong_carry = lượt tích luỹ CHƯA dùng sau
		// ngân sách hôm nay (thông tin đối soát; bộ đếm chính thức vẫn là 2106:14).
		gameStateSetDailyCounter(controller.config.Role, day, "youlong_carry", 0)
		return youlongStep(TaskStatusDoneForPeriod, "youlong_quota_exhausted", "",
			time.Time{}, day, nil)
	}
	creditedToday := recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day)
	budget := youlongDailyRunBudget - creditedToday
	if budget < 1 {
		// Ngân sách của hôm nay đã tiêu hết ở một phiên trước. Sổ server vẫn còn
		// lượt, nhưng đó là kho tích luỹ của những ngày chưa đi — để dành cho mai.
		controller.finishDay(day, "daily_budget_spent")
		gameStateSetDailyCounter(controller.config.Role, day, "youlong_carry", remaining)
		controller.event("YOULONG_DAY_BUDGET_SPENT", "day", day,
			"credited_today", creditedToday, "remaining", remaining, "outbound", false)
		return youlongStep(TaskStatusDoneForPeriod, "youlong_daily_budget_spent", "",
			time.Time{}, day, nil)
	}
	runs := min(remaining, budget)
	// [GAMESTATE 2026-09-05] mirror lượt còn tích sau hôm nay vào state_daily.
	gameStateSetDailyCounter(controller.config.Role, day, "youlong_carry", remaining-runs)
	controller.batch = rollYoulongBatch(controller.random, runs)
	controller.batchIndex = 0
	controller.batchTarget = runs
	controller.credited = 0
	controller.usedCursor = controller.used
	controller.setPhase(youlongEnterSend, "batch_rolled")
	controller.event("YOULONG_BATCH_ROLLED", "day", day, "runs", runs,
		"remaining", remaining, "limit", controller.limit, "used", controller.used,
		"credited_today", creditedToday, "entries", len(controller.batch), "outbound", false)
	return youlongStep(TaskStatusReady, "youlong_batch_rolled", "", now, day, nil)
}

func (controller *YoulongController) stepEnter(now time.Time, day string) TaskStepResult {
	if controller.bot != nil {
		if reason := controller.bot.youlongAdmissionBlock(); reason != "" {
			return youlongStep(TaskStatusCooldown, "youlong_enter_admission_wait",
				reason, now.Add(taskPollInterval), day, nil)
		}
	}
	packet, err := gsscript.BuildYoulongEnter(day)
	if err != nil {
		controller.restartFromLedger(now, "enter_packet_invalid")
		return youlongStep(TaskStatusCooldown, "youlong_enter_packet_invalid",
			err.Error(), controller.nextTry, day, nil)
	}
	result := controller.sendCommand(packet, now, day, "ENTER", "", 0,
		youlongEnterWait, youlongEnterTimeout, "youlong_enter_sent", false)
	if result.Status == TaskStatusWaitingReceipt {
		// Keep the full transaction boundary closed across the short ENTER
		// convergence window. ITEM makes this wait non-preemptible, while ACTION
		// and MOVEMENT stop another task from pulling the role away before the
		// receipt and authoritative map snapshot agree.
		result.RetainLeases = []LeaseKind{LeaseAction, LeaseMovement, LeaseItem}
	}
	return result
}

func (controller *YoulongController) stepEnterWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "ENTER", "youlong_enter", false)
	if !ready {
		return result
	}
	if receipt.Status != "OK" && receipt.Status != "ALREADY_DONE" {
		// Không vào được phòng thì KHÔNG phát thưởng: một dòng thông báo Du Long
		// trong lúc nhân vật đứng giữa thôn là đúng cái phải tránh.
		//
		// join_rejected mang một thông tin RIÊNG mà mọi lý do khác không có: nó
		// nói "thành phố NÀY không còn chỗ", chứ không nói nhân vật sai. Ghi lại
		// map đang đứng để đối chiếu được phân bố map Du Long theo GameServer —
		// đó là trần thật của hoạt động này, không phải hạn mức 50 lượt/ngày.
		if receipt.Detail == youlongJoinRejectedDetail {
			townMapID := controller.townMapID()
			// Phân biệt HAI nguyên nhân mà server gộp chung vào một mã từ chối.
			// "Hết chỗ" thì chờ là vào được; "GS không có map" thì chờ bao lâu
			// cũng vô ích, phải đổi thành phố. Báo sai loại ở đây khiến người
			// vận hành đi mở thêm chỗ cho một hoạt động vốn còn trống chỗ.
			if name, dead := youlongTownHasNoRooms(townMapID); dead {
				controller.event("YOULONG_TOWN_HAS_NO_ROOMS", "day", day,
					"town_map_id", townMapID, "town", name,
					"reject_streak", controller.rejectStreak+1,
					"hint", "GameServer nay khong host map Du Long nao; doi thanh pho xuat phat",
					"outbound", false)
			} else {
				controller.event("YOULONG_TOWN_FULL", "day", day,
					"town_map_id", townMapID,
					"reject_streak", controller.rejectStreak+1,
					"hint", "youlongmibao map count on this GameServer x30",
					"outbound", false)
			}
		}
		controller.restartFromLedger(now, "enter_rejected:"+receipt.Detail)
		return youlongStep(TaskStatusCooldown, "youlong_enter_rejected",
			receipt.Detail, controller.nextTry, day, nil)
	}
	controller.inside = true
	controller.authoritativeOutside = false
	controller.enteredAt = now
	controller.dwellUntil = now.Add(controller.dwellDuration())
	controller.scheduleNextEntry(now)
	controller.setPhase(youlongDwell, "entered_room")
	rejected := controller.rejectStreak
	controller.rejectStreak = 0
	controller.event("YOULONG_ROOM_ENTERED", "day", day,
		"dwell_seconds", int64(controller.dwellUntil.Sub(now).Seconds()),
		"entries", len(controller.batch), "rejects_before_entry", rejected,
		"from_map_id", controller.townMapID(), "outbound", false)
	return youlongStep(TaskStatusReady, "youlong_room_entered", "", controller.nextEntryAt,
		day, nil)
}

// stepDwell là quãng nhân vật đứng trong phòng. Phần thưởng nhỏ giọt theo lịch,
// và chỉ khi cả lô đã phát xong VÀ đã hết giờ đứng thì mới đi ra.
func (controller *YoulongController) stepDwell(now time.Time, day string) TaskStepResult {
	if recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day) >=
		youlongDailyRunBudget {
		controller.batchIndex = len(controller.batch)
	}
	if controller.batchIndex < len(controller.batch) {
		if now.Before(controller.nextEntryAt) {
			return youlongStep(TaskStatusCooldown, "youlong_room_dwell", "",
				controller.nextEntryAt, day, nil)
		}
		return controller.sendNextEntry(now, day)
	}
	if now.Before(controller.dwellUntil) {
		return youlongStep(TaskStatusCooldown, "youlong_room_dwell", "",
			controller.dwellUntil, day, nil)
	}
	controller.setPhase(youlongLeaveSend, "dwell_complete")
	return youlongStep(TaskStatusReady, "youlong_dwell_complete", "", now, day, nil)
}

func (controller *YoulongController) sendNextEntry(now time.Time, day string) TaskStepResult {
	entry := controller.batch[controller.batchIndex]
	budget := youlongDailyRunBudget - recallDailyRoleValue(controller.config.Role,
		youlongMemoryKeyCredited, day)
	if budget < 1 {
		controller.batchIndex = len(controller.batch)
		return youlongStep(TaskStatusReady, "youlong_daily_budget_spent", "", now, day, nil)
	}
	if entry.runs > budget {
		trimmedRuns := entry.runs - budget
		perRun := entry.count / entry.runs
		entry.runs = budget
		entry.count = perRun * budget
		controller.batchTarget -= trimmedRuns
		controller.batch[controller.batchIndex] = entry
		controller.batch = controller.batch[:controller.batchIndex+1]
		controller.event("YOULONG_ENTRY_BUDGET_TRIMMED", "day", day,
			"entry", entry.key, "runs", entry.runs, "budget", budget, "outbound", false)
	}
	intent := controller.intentKey(day, controller.batchIndex, entry)
	packet, err := gsscript.BuildYoulongFastComplete(day, intent, entry.runs,
		controller.usedCursor, entry.reward, entry.count,
		youlongNotice(controller.config.Role, entry))
	if err != nil {
		// Một dòng hỏng không được kéo cả lô xuống: bỏ đúng dòng đó rồi đi tiếp.
		// Bỏ dòng nghĩa là bỏ luôn số lượt của nó — chốt so-rồi-mới-ghi của dòng
		// kế tiếp vẫn khớp vì usedCursor không đổi.
		controller.event("YOULONG_ENTRY_SKIPPED", "day", day, "entry", entry.key,
			"error", err, "outbound", false)
		controller.batchIndex++
		controller.scheduleNextEntry(now)
		return youlongStep(TaskStatusReady, "youlong_entry_skipped", err.Error(), now, day, nil)
	}
	return controller.sendCommand(packet, now, day, "FAST", intent, controller.usedCursor,
		youlongGrantWait, youlongGrantTimeout, "youlong_credit_sent", true)
}

func (controller *YoulongController) stepGrantWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "FAST", "youlong_credit", true)
	if !ready {
		return result
	}
	controller.authoritativeOutside = !receipt.Inside
	switch receipt.Status {
	case "OK", "ALREADY_DONE":
		// ALREADY_DONE nghĩa là chốt so-rồi-mới-ghi thấy bộ đếm đã nhích: lệnh
		// này đã được áp dụng ở lần gửi trước. Đi tiếp, đừng gửi lại.
		controller.used = receipt.UsedAfter
		controller.limit = receipt.Limit
		controller.usedCursor = receipt.UsedAfter
		confirmedRuns := receipt.Runs
		if confirmedRuns == 0 && receipt.UsedAfter > receipt.UsedBefore &&
			controller.batchIndex < len(controller.batch) {
			confirmedRuns = min(receipt.UsedAfter-receipt.UsedBefore,
				controller.batch[controller.batchIndex].runs)
		}
		controller.credited += confirmedRuns
		controller.batchIndex++
		if receipt.Remaining() < 1 {
			controller.batchIndex = len(controller.batch)
		}
		if recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day) >=
			youlongDailyRunBudget {
			controller.batchIndex = len(controller.batch)
		}
		if !receipt.Inside {
			if controller.settleOutsideRoom(now, "credit_confirmed_outside") {
				return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
					time.Time{}, day, nil)
			}
			return youlongStep(TaskStatusCooldown, "youlong_room_exit_reconcile", "",
				controller.nextTry, day, nil)
		}
		controller.scheduleNextEntry(now)
		controller.setPhase(youlongDwell, "credit_confirmed")
		return youlongStep(TaskStatusCooldown, "youlong_credit_confirmed", "",
			controller.nextEntryAt, day, nil)
	case "EXHAUSTED":
		controller.used = receipt.UsedAfter
		controller.limit = receipt.Limit
		controller.batchIndex = len(controller.batch)
		if !receipt.Inside {
			if controller.settleOutsideRoom(now, "quota_exhausted_outside") {
				return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
					time.Time{}, day, nil)
			}
			return youlongStep(TaskStatusCooldown, "youlong_room_exit_reconcile", "",
				controller.nextTry, day, nil)
		}
		controller.setPhase(youlongDwell, "quota_exhausted_server")
		return youlongStep(TaskStatusCooldown, "youlong_quota_exhausted", "",
			controller.dwellUntil, day, nil)
	default:
		if !receipt.Inside || strings.EqualFold(strings.TrimSpace(receipt.Detail),
			"not_inside_room") {
			controller.event("YOULONG_CREDIT_REJECTED_OUTSIDE", "day", day,
				"detail", receipt.Detail, "outbound", false)
			if controller.settleOutsideRoom(now, "credit_rejected_outside") {
				return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
					time.Time{}, day, nil)
			}
			return youlongStep(TaskStatusCooldown, "youlong_room_exit_reconcile", "",
				controller.nextTry, day, nil)
		}
		// REJECTED trong lúc vẫn thật sự ở phòng: sổ đã đổi dưới chân ta. Bỏ
		// phần còn lại của lô, đứng nốt giờ rồi đi ra.
		controller.event("YOULONG_CREDIT_REJECTED", "day", day, "detail", receipt.Detail,
			"outbound", false)
		controller.batchIndex = len(controller.batch)
		controller.setPhase(youlongDwell, "credit_rejected")
		return youlongStep(TaskStatusCooldown, "youlong_credit_rejected",
			receipt.Detail, controller.dwellUntil, day, nil)
	}
}

func (controller *YoulongController) stepLeave(now time.Time, day string) TaskStepResult {
	packet, err := gsscript.BuildYoulongLeave(day)
	if err != nil {
		controller.finishDay(day, "leave_packet_invalid")
		return youlongStep(TaskStatusDoneForPeriod, "youlong_leave_packet_invalid",
			err.Error(), time.Time{}, day, nil)
	}
	return controller.sendCommand(packet, now, day, "LEAVE", "", 0,
		youlongLeaveWait, youlongLeaveTimeout, "youlong_leave_sent", false)
}

func (controller *YoulongController) stepLeaveWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "LEAVE", "youlong_leave", false)
	if !ready {
		return result
	}
	controller.authoritativeOutside = !receipt.Inside
	if receipt.Inside {
		// Vẫn còn trong phòng: thử lại lệnh ra, đừng chốt ngày.
		controller.setPhase(youlongLeaveSend, "leave_not_converged")
		controller.deferRetry(now, "leave_not_converged")
		return youlongStep(TaskStatusCooldown, "youlong_leave_not_converged",
			receipt.Detail, controller.nextTry, day, nil)
	}
	if controller.settleOutsideRoom(now, "visit_complete") {
		return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
			time.Time{}, day, nil)
	}
	return youlongStep(TaskStatusCooldown, "youlong_room_exit_reconcile", "",
		controller.nextTry, day, nil)
}

// ---------------------------------------------------------------------------
// Hạ tầng
// ---------------------------------------------------------------------------

// awaitReceipt gom phần chờ-biên-nhận giống nhau của bốn pha.
//
// mutating quyết định đường lùi khi hết hạn: lệnh ĐỌC thử lại tại chỗ được, còn
// lệnh GHI thì không — chốt so-rồi-mới-ghi cần con số `used` đúng, mà con số đó
// chỉ sổ server mới nói được, nên phải quay về INSPECT.
func (controller *YoulongController) awaitReceipt(now time.Time, day, action, reason string,
	mutating bool) (gsscript.YoulongReceipt, bool, TaskStepResult) {

	receipt, found := controller.takePendingReceipt(now, action, day)
	if !found {
		if now.After(controller.actionDeadline) {
			controller.clearPendingCommand()
			if mutating {
				controller.restartFromLedger(now, reason+"_receipt_timeout")
			} else {
				controller.setPhase(youlongIdle, reason+"_receipt_timeout")
				controller.deferRetry(now, reason+"_receipt_timeout")
			}
			return gsscript.YoulongReceipt{}, false, youlongStep(TaskStatusCooldown,
				reason+"_timeout", "receipt_timeout", controller.nextTry, day, nil)
		}
		return gsscript.YoulongReceipt{}, false, youlongStep(TaskStatusWaitingReceipt,
			reason+"_pending", "", controller.actionDeadline, day, nil)
	}
	controller.clearPendingCommand()
	if receipt.Status == "UNAUTHORIZED" {
		// Danh bạ bot phía server chưa thấy nhân vật này. Không có đường nào thử
		// lại cho hết ngày, nên chốt ngày và kêu to.
		controller.finishDay(day, "unauthorized")
		controller.event("YOULONG_UNAUTHORIZED", "day", day, "action", action,
			"detail", receipt.Detail, "outbound", false)
		return gsscript.YoulongReceipt{}, false, youlongStep(TaskStatusDoneForPeriod,
			reason+"_unauthorized", receipt.Detail, time.Time{}, day, nil)
	}
	return receipt, true, TaskStepResult{}
}

func (controller *YoulongController) sendCommand(packet []byte, now time.Time, day, action,
	intent string, usedBefore int32, next youlongPhase, timeout time.Duration, reason string,
	mutating bool) TaskStepResult {

	if controller.limiter != nil && !controller.limiter.Allow(now) {
		return youlongStep(TaskStatusCooldown, reason+"_limited", "operation_limiter",
			now.Add(taskPollInterval), day, nil)
	}
	if controller.send == nil {
		controller.deferRetry(now, "sender_unavailable")
		return youlongStep(TaskStatusCooldown, reason+"_sender_unavailable", "",
			controller.nextTry, day, nil)
	}
	controller.pendingAction = action
	controller.pendingDay = day
	controller.pendingIntent = intent
	controller.pendingUsedBefore = usedBefore
	controller.actionDeadline = now.Add(timeout)
	err := controller.send.Send(packet)
	if err != nil && SendThrottled(err) {
		controller.clearPendingCommand()
		controller.actionDeadline = time.Time{}
		return youlongStep(TaskStatusCooldown, reason+"_throttled", "packet_circuit_breaker",
			now.Add(taskPollInterval), day, nil)
	}
	controller.setPhase(next, reason)
	if err != nil {
		if mutating {
			controller.markUnknown(now, reason+"_transport_unknown")
		}
		return youlongStep(TaskStatusWaitingReceipt, reason+"_transport_unknown", err.Error(),
			controller.actionDeadline, day, nil)
	}
	controller.clearUnknown()
	nextEligible := controller.actionDeadline
	if controller.hasPendingReceipt(now) {
		nextEligible = now
	}
	return youlongStep(TaskStatusWaitingReceipt, reason, "", nextEligible, day, nil)
}

func (controller *YoulongController) receiptMatchesPending(receipt gsscript.YoulongReceipt) bool {
	if controller == nil || controller.pendingAction == "" ||
		receipt.Action != controller.pendingAction || receipt.Day != controller.pendingDay {
		return false
	}
	if receipt.Action != "FAST" {
		return true
	}
	if receipt.Status == "UNAUTHORIZED" ||
		receipt.Status == "REJECTED" && receipt.Detail == "server_day_mismatch" {
		return receipt.Intent == ""
	}
	return receipt.Intent == controller.pendingIntent &&
		receipt.UsedBefore == controller.pendingUsedBefore
}

func (controller *YoulongController) takePendingReceipt(now time.Time, action,
	day string) (gsscript.YoulongReceipt, bool) {

	if controller == nil || controller.pendingAction != action ||
		controller.pendingDay != day {
		return gsscript.YoulongReceipt{}, false
	}
	controller.pruneReceipts(now)
	for _, envelope := range controller.receipts {
		if !controller.receiptMatchesPending(envelope.receipt) {
			continue
		}
		receipt := envelope.receipt
		kept := controller.receipts[:0]
		for _, queued := range controller.receipts {
			if queued.receipt.Action == action && queued.receipt.Day == day {
				continue
			}
			kept = append(kept, queued)
		}
		controller.receipts = kept
		return receipt, true
	}
	return gsscript.YoulongReceipt{}, false
}

func (controller *YoulongController) hasPendingReceipt(now time.Time) bool {
	if controller == nil || controller.pendingAction == "" {
		return false
	}
	controller.pruneReceipts(now)
	for _, envelope := range controller.receipts {
		if controller.receiptMatchesPending(envelope.receipt) {
			return true
		}
	}
	return false
}

func (controller *YoulongController) pruneReceipts(now time.Time) {
	if controller == nil || len(controller.receipts) == 0 || now.IsZero() {
		return
	}
	kept := controller.receipts[:0]
	for _, envelope := range controller.receipts {
		if envelope.observedAt.IsZero() || now.Sub(envelope.observedAt) <= youlongReceiptTTL {
			kept = append(kept, envelope)
		}
	}
	controller.receipts = kept
}

func (controller *YoulongController) clearPendingCommand() {
	if controller == nil {
		return
	}
	controller.pendingAction = ""
	controller.pendingDay = ""
	controller.pendingIntent = ""
	controller.pendingUsedBefore = 0
}

// dwellDuration là thời gian đứng dưới timer sáu phút của server, cộng nhiễu để
// hai nhân vật vào cùng lúc vẫn ra khác lúc.
func (controller *YoulongController) dwellDuration() time.Duration {
	if controller.random == nil {
		return youlongDwellMinimum
	}
	return youlongDwellMinimum + time.Duration(controller.random.Int63n(int64(youlongDwellJitter)))
}

// scheduleNextEntry rải các dòng thưởng còn lại đều trong quãng còn được đứng.
//
// Chia cho số dòng CÒN LẠI cộng một để dòng cuối vẫn rơi trước lúc phải đi ra,
// chứ không dồn đúng vào giây rời phòng.
func (controller *YoulongController) scheduleNextEntry(now time.Time) {
	remaining := len(controller.batch) - controller.batchIndex
	if remaining <= 0 {
		controller.nextEntryAt = controller.dwellUntil
		return
	}
	window := controller.dwellUntil.Sub(now)
	if window <= 0 {
		controller.nextEntryAt = now
		return
	}
	controller.nextEntryAt = now.Add(window / time.Duration(remaining+1))
}

// pacingDeadline là mốc sớm nhất pha hiện tại còn phải chờ.
//
// Trả lại nó cho bộ điều phối để nhịp chờ của bước cũng là nhịp chờ của lần đối
// chiếu kế tiếp. Bỏ trống chỗ này là một vòng quay nóng: bước trả COOLDOWN tới
// mười phút sau, còn đối chiếu thì nói READY ngay lập tức.
func (controller *YoulongController) pacingDeadline(now time.Time) time.Time {
	deadline := time.Time{}
	consider := func(candidate time.Time) {
		if candidate.IsZero() || !candidate.After(now) {
			return
		}
		if deadline.IsZero() || candidate.Before(deadline) {
			deadline = candidate
		}
	}
	switch controller.phase {
	case youlongInspectWait, youlongEnterWait, youlongGrantWait, youlongLeaveWait:
		consider(controller.actionDeadline)
	case youlongDwell:
		if controller.batchIndex < len(controller.batch) {
			consider(controller.nextEntryAt)
		} else {
			consider(controller.dwellUntil)
		}
	}
	return deadline
}

func (controller *YoulongController) serverDay(now time.Time) (string, bool) {
	if controller == nil || controller.bot == nil || controller.bot.serverClock == nil {
		return "", false
	}
	snapshot := controller.bot.serverClock.Snapshot(now)
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return "", false
	}
	return snapshot.ServerTime.Format("20060102"), true
}

func (controller *YoulongController) rollDay(day string) {
	if controller.day == day {
		return
	}
	controller.day = day
	controller.doneFor = ""
	// Sang ngày mới trong lúc còn ở trong phòng thì vẫn phải đi ra trước.
	if youlongPhaseInsideRoom(controller.phase) {
		controller.setPhase(youlongLeaveSend, "server_day_rolled_inside")
		return
	}
	controller.reset("server_day_rolled")
	controller.nextTry = time.Time{}
}

func (controller *YoulongController) setPhase(phase youlongPhase, reason string) {
	if controller.phase == phase {
		return
	}
	previous := controller.phase
	controller.phase = phase
	controller.event("YOULONG_PHASE", "old", previous.String(), "new", phase.String(),
		"reason", reason, "outbound", false)
}

func (controller *YoulongController) reset(reason string) {
	controller.setPhase(youlongIdle, reason)
	controller.batch = nil
	controller.batchIndex = 0
	controller.batchTarget = 0
	controller.credited = 0
	controller.usedCursor = 0
	controller.clearPendingCommand()
	controller.actionDeadline = time.Time{}
	controller.enteredAt = time.Time{}
	controller.dwellUntil = time.Time{}
	controller.nextEntryAt = time.Time{}
	controller.inside = false
	controller.roomMapSeen = false
	controller.authoritativeOutside = false
	controller.receipts = nil
	controller.clearUnknown()
}

// settleOutsideRoom đóng trạng thái phòng ngay khi map/receipt chứng minh nhân
// vật đã ở ngoài. Một lượt đã ghi được thưởng được chốt như đường LEAVE bình
// thường; lượt chưa ghi gì quay lại INSPECT sau nhịp nghỉ để đọc sổ server.
func (controller *YoulongController) settleOutsideRoom(now time.Time, reason string) bool {
	if controller == nil {
		return false
	}
	day := controller.day
	credited := controller.credited
	used := controller.used
	limit := controller.limit
	controller.inside = false
	controller.roomMapSeen = false
	controller.authoritativeOutside = true
	// Chỉ chốt ngày khi toàn bộ batch đã có kết quả. Nếu timer sáu phút đẩy ra
	// giữa batch, các receipt đã xác nhận vẫn nằm trong daily memory; lần INSPECT
	// kế tiếp sẽ chỉ quay phần ngân sách còn thiếu.
	creditedToday := recallDailyRoleValue(controller.config.Role,
		youlongMemoryKeyCredited, day)
	completed := day != "" && (creditedToday >= youlongDailyRunBudget ||
		controller.limit > 0 && controller.used >= controller.limit ||
		controller.batchTarget > 0 && controller.credited >= controller.batchTarget)
	if completed {
		controller.finishDay(day, reason)
		controller.event("YOULONG_DAY_COMPLETE", "day", day, "credited", credited,
			"used", used, "limit", limit, "source", reason, "outbound", false)
	} else {
		controller.reset(reason)
		controller.deferRetry(now, reason)
	}
	return completed
}

// restartFromLedger là đường lùi AN TOÀN sau một lệnh không rõ kết quả: quên lô
// đang quay, đọc lại sổ, quay lô mới từ con số thật. Nếu nhân vật còn trong
// phòng thì đi ra trước — sổ đọc lại được lúc nào cũng được, nhưng bỏ nhân vật
// lại trong phòng thì không.
func (controller *YoulongController) restartFromLedger(now time.Time, reason string) {
	inside := !controller.authoritativeOutside &&
		(youlongPhaseInsideRoom(controller.phase) || controller.inside || controller.roomMapSeen)
	controller.batch = nil
	controller.batchIndex = 0
	controller.batchTarget = 0
	controller.credited = 0
	controller.usedCursor = 0
	controller.clearPendingCommand()
	controller.actionDeadline = time.Time{}
	if inside {
		controller.setPhase(youlongLeaveSend, reason)
	} else {
		controller.setPhase(youlongIdle, reason)
	}
	controller.deferRetry(now, reason)
}

// youlongJoinRejectedDetail là chi tiết server trả về khi Youlongmibao.Manager
// :JoinPlayer từ chối. Xem script\botai\bot_youlong.lua:182.
//
// Đường tới nó, đọc từ script\event\youlongmibao\youlongmibao_mapmgr.lua:
// JoinPlayer -> FindMap() quét tbMapMgr và CHỈ nhận map nào SubWorldID2Idx >= 0,
// tức map đó nằm trên ĐÚNG GameServer nhân vật đang đứng; map nào cũng phải còn
// dưới MAX_MAP_PLAYERCOUNT = 30 chỗ. Hết map hợp lệ thì server nói thẳng:
// "Mật thất du long ở đây đã đầy, vui lòng quay thành khác và thử lại".
//
// Trần thật vì thế KHÔNG phải 28 map × 30 = 840 chỗ toàn server, mà là
// (số map Du Long nằm trên GS của thành phố đang đứng) × 30. Soak 25/08 chỉ
// thấy 7 map (1665, 1669, 1673, 1677, 1681, 1685, 1689 — bước nhảy 4) trên
// 28 map cấu hình, tức 210 chỗ cho nhóm thành phố đó.
const youlongJoinRejectedDetail = "join_rejected"

// youlongTownsWithoutRooms là các thành phố mà GameServer của nó KHÔNG hề có
// map Du Long nào — đứng ở đó thì bị từ chối vĩnh viễn, không phải vì hết chỗ.
//
// Nguồn: Gamecenter\setting\worldset.txt, cột GAMESVR_SET_9 (bố cục 9 GS đang
// chạy). 28 map Du Long 1665..1692 chia đều 4 map cho mỗi GS1..GS7; GS8 và GS9
// không nhận map nào. Vì tbYouManager:FindMap chỉ nhận map thoả
// SubWorldID2Idx(nMapId) >= 0 — tức map phải nằm trên CHÍNH GameServer nhân vật
// đang đứng — nên mọi thành phố trên GS8/GS9 là ngõ cụt.
//
// Đo trên log 25/08/2026: cả 26 lượt YOULONG_TOWN_FULL đều mang
// town_map_id=8 (Ba Lăng Huyện, GS8), và không một lượt nào từ các thành phố
// khác. Đó là bằng chứng "thiếu map", không phải "hết chỗ".
//
// Chỉ liệt kê các map dùng làm thành phố xuất phát. Bảng này là bản sao của cấu
// hình máy chủ: đổi worldset.txt thì phải đổi ở đây.
var youlongTownsWithoutRooms = map[int32]string{
	8:  "Ba Lăng Huyện (GS8)",
	22: "Thiên Vương Bang (GS8)",
}

// youlongTownHasNoRooms cho biết thành phố đang đứng có phải ngõ cụt không.
func youlongTownHasNoRooms(mapID int32) (string, bool) {
	name, found := youlongTownsWithoutRooms[mapID]
	return name, found
}

// youlongRejectBackoffCap chặn trên bậc thang chờ sau khi bị từ chối liên tiếp.
// Một nhân vật đứng ở thành phố mà GS không có map Du Long nào sẽ bị từ chối
// mãi mãi; nó không được phép hỏi lại mỗi 45 giây cho tới hết phiên vì cầu nối
// lệnh chỉ chịu được 8 lệnh mỗi 3 giây cho TOÀN hạm đội.
const youlongRejectBackoffCap = 10 * time.Minute

// youlongRetryJitterRatio rải các lần thử lại quanh mốc danh nghĩa.
//
// Vì sao bắt buộc: 113 nhân vật bị từ chối trong soak 25/08 đều nhận đúng một
// hằng số 45 giây, nên cả 113 con quay lại CÙNG MỘT GIÂY. Ở quy mô 960 tài
// khoản, đợt thử lại đồng pha đó vừa nhấn chìm cầu nối lệnh vừa bảo đảm phần
// lớn lại bị từ chối tiếp — đúng cái bão mà watchdog-reconnect từng gây ra.
const youlongRetryJitterRatio = 0.4

func (controller *YoulongController) deferRetry(now time.Time, reason string) {
	delay := youlongRetryDelay
	if strings.Contains(reason, youlongJoinRejectedDetail) {
		controller.rejectStreak++
		// Nhân đôi theo số lần bị từ chối liên tiếp, chặn trên ở
		// youlongRejectBackoffCap.
		for attempt := 1; attempt < controller.rejectStreak &&
			delay < youlongRejectBackoffCap; attempt++ {
			delay *= 2
		}
		if delay > youlongRejectBackoffCap {
			delay = youlongRejectBackoffCap
		}
	} else {
		controller.rejectStreak = 0
	}
	controller.nextTry = now.Add(controller.jitteredDelay(delay))
	controller.event("YOULONG_RETRY_DEFERRED", "reason", reason,
		"retry_at", formatTaskTime(controller.nextTry),
		"reject_streak", controller.rejectStreak,
		"base_delay_seconds", int(delay.Seconds()), "outbound", false)
}

// jitteredDelay rải một khoảng chờ trong dải [d, d*(1+ratio)). Chỉ kéo DÀI ra,
// không bao giờ rút ngắn: rút ngắn là tự cho phép hỏi server dày hơn dự tính.
func (controller *YoulongController) jitteredDelay(delay time.Duration) time.Duration {
	if delay <= 0 {
		return delay
	}
	span := time.Duration(float64(delay) * youlongRetryJitterRatio)
	if span <= 0 {
		return delay
	}
	if controller.random == nil {
		return delay + span/2
	}
	return delay + time.Duration(controller.random.Int63n(int64(span)))
}

func (controller *YoulongController) finishDay(day, reason string) {
	controller.doneFor = day
	controller.reset(reason)
	controller.nextTry = time.Time{}
}

func (controller *YoulongController) markUnknown(now time.Time, reason string) {
	if controller.unknownSince.IsZero() {
		controller.unknownSince = now
		controller.unknownReason = reason
	}
}

func (controller *YoulongController) clearUnknown() {
	controller.unknownSince = time.Time{}
	controller.unknownReason = ""
}

// intentKey đặt tên cho MỘT dòng của lô. Server không dùng nó để chống trùng —
// chốt so-rồi-mới-ghi lo việc đó — nhưng nó làm log đọc được.
func (controller *YoulongController) intentKey(day string, index int,
	entry youlongBatchEntry) string {

	return fmt.Sprintf("fast.%s.%d.%d.%s.%d", day, controller.usedCursor,
		index, entry.key, entry.runs)
}

func (controller *YoulongController) event(name string, fields ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func youlongEvaluation(status TaskStatus, reason, block string, next time.Time,
	period string) TaskEvaluation {

	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period,
		RequiredLeases: []LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
	}
}

func youlongStep(status TaskStatus, reason, block string, next time.Time,
	period string, retain []LeaseKind) TaskStepResult {

	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RetainLeases: retain,
		PendingOperation: youlongPendingOperation(status, reason), Result: block,
	}
}

func youlongPendingOperation(status TaskStatus, reason string) string {
	if status == TaskStatusWaitingReceipt {
		return string(TaskIDYoulongVisit) + ":" + reason
	}
	return ""
}

// youlongMap cho biết một mã bản đồ có phải phòng mật thất Du Long không.
//
// Dải 1665..1692 chép nguyên từ
// setting\event\youlongmibao\youlongmibao_mapid.txt (28 dòng, liên tục). Dùng
// để chốt cửa khôi phục sau bàn giao GameServer: lò rèn, danh vọng và mua lại
// hoạt động đều KHÔNG được chạy tiếp khi nhân vật đang đứng trong phòng.
const (
	youlongMapFirst int32 = 1665
	youlongMapLast  int32 = 1692
)

func youlongMap(mapID int32) bool {
	return mapID >= youlongMapFirst && mapID <= youlongMapLast
}

// townMapID trả về id bản mẫu map nhân vật đang đứng, 0 khi chưa biết. Dùng để
// log phân bố lượt Du Long theo thành phố — mỗi thành phố nằm trên một
// GameServer, và chính GameServer đó quyết định có bao nhiêu map mật thất.
// homeTownMapID là thành phố XUẤT PHÁT đã khai cho nhân vật, không phải map nó
// đang đứng. Xem chốt ngõ cụt trong Reconcile để biết vì sao phải là mốc bền.
func (controller *YoulongController) homeTownMapID() int32 {
	if controller == nil || controller.bot == nil {
		return 0
	}
	return controller.bot.config.HomeMapID
}

// markDeadEndTown ghi đúng MỘT dòng cho mỗi ngày, và ghi ở mức error để người
// vận hành thấy được danh sách nhân vật cần đổi "Khu vực thường trú".
//
// Đây là hỏng hóc về CẤU HÌNH HẠM ĐỘI, không phải hỏng hóc của phiên: cách duy
// nhất để nhân vật này chạy được Du Long là khai chỗ xuất phát nằm trên GS1..GS7
// (mọi thành phố trừ map 8 và map 22). Bot không tự đổi chỗ trú vì đó cũng là
// mốc về nhà, mốc bãi luyện và mốc tổ đội của cả PT.
func (controller *YoulongController) markDeadEndTown(day, town string) {
	if controller == nil || controller.bot == nil {
		return
	}
	if controller.deadEndLoggedFor == day {
		return
	}
	controller.deadEndLoggedFor = day
	controller.bot.log.Error("YOULONG_TOWN_HAS_NO_ROOMS", "day", day,
		"town_map_id", controller.homeTownMapID(), "town", town,
		"decision", "done_for_period",
		"hint", "GameServer cua thanh pho nay khong host map Du Long nao; doi Khu vuc thuong tru sang thanh pho tren GS1..GS7",
		"outbound", false)
}

func (controller *YoulongController) townMapID() int32 {
	if controller == nil || controller.bot == nil || controller.bot.world == nil {
		return 0
	}
	return controller.bot.world.MapTemplateID()
}

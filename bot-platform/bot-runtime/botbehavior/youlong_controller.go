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

	// youlongDwellMinimum/youlongDwellJitter là quãng nhân vật ĐỨNG TRONG phòng.
	//
	// Mười phút là con số vận hành yêu cầu. Cộng thêm nhiễu tới bốn phút vì cả
	// hạm đội cùng vào và cùng ra đúng phút thứ mười là một mẫu hình còn dễ nhận
	// ra hơn cả việc không vào phòng.
	youlongDwellMinimum = 10 * time.Minute
	youlongDwellJitter  = 4 * time.Minute

	youlongInspectTimeout  = 20 * time.Second
	youlongEnterTimeout    = 30 * time.Second
	youlongGrantTimeout    = 30 * time.Second
	youlongLeaveTimeout    = 30 * time.Second
	youlongRetryDelay      = 45 * time.Second
	youlongWatchdogTimeout = 25 * time.Minute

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

	// used/limit là ảnh chụp sổ server ở lần INSPECT gần nhất. usedCursor là con
	// số dùng cho chốt so-rồi-mới-ghi của lệnh đang bay.
	used       int32
	limit      int32
	usedCursor int32
	inside     bool

	batch      []youlongBatchEntry
	batchIndex int
	credited   int32

	// dwellUntil là lúc được phép rời phòng; nextEntryAt là lúc dòng thưởng kế
	// tiếp được gửi. Hai mốc này rải phần thưởng đều trong quãng đứng phòng thay
	// vì bắn hết trong ba giây.
	enteredAt   time.Time
	dwellUntil  time.Time
	nextEntryAt time.Time

	receipt    gsscript.YoulongReceipt
	receiptSet bool

	actionDeadline time.Time
	nextTry        time.Time
	unknownSince   time.Time
	unknownReason  string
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
	return controller != nil && youlongPhaseInsideRoom(controller.phase)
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
	controller.receipt = receipt
	controller.receiptSet = true
	controller.clearUnknown()
	controller.event("YOULONG_RECEIPT", "action", receipt.Action, "status", receipt.Status,
		"day", receipt.Day, "runs", receipt.Runs, "used_before", receipt.UsedBefore,
		"used_after", receipt.UsedAfter, "limit", receipt.Limit, "granted", receipt.Granted,
		"inside", receipt.Inside, "detail", receipt.Detail, "outbound", false)
	_ = now
	return true
}

// ObserveAuthoritativeWorld giữ lại vì phần khung gọi nó mỗi nhịp. Bản này
// không cần soi thế giới: không có NPC để chờ, không có mục tiêu để chọn.
func (controller *YoulongController) ObserveAuthoritativeWorld(ServerSnapshot, uint64, time.Time) {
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
		if recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day) >=
			youlongDailyRunBudget {
			return youlongEvaluation(TaskStatusDoneForPeriod, "youlong_daily_budget_spent", "",
				time.Time{}, day)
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
	packet, err := gsscript.BuildYoulongInspect(day)
	if err != nil {
		controller.finishDay(day, "inspect_packet_invalid")
		return youlongStep(TaskStatusDoneForPeriod, "youlong_inspect_packet_invalid",
			err.Error(), time.Time{}, day, nil)
	}
	return controller.sendCommand(packet, now, day, youlongInspectWait,
		youlongInspectTimeout, "youlong_inspect_sent", false)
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
		return youlongStep(TaskStatusDoneForPeriod, "youlong_quota_exhausted", "",
			time.Time{}, day, nil)
	}
	creditedToday := recallDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day)
	budget := youlongDailyRunBudget - creditedToday
	if budget < 1 {
		// Ngân sách của hôm nay đã tiêu hết ở một phiên trước. Sổ server vẫn còn
		// lượt, nhưng đó là kho tích luỹ của những ngày chưa đi — để dành cho mai.
		controller.finishDay(day, "daily_budget_spent")
		controller.event("YOULONG_DAY_BUDGET_SPENT", "day", day,
			"credited_today", creditedToday, "remaining", remaining, "outbound", false)
		return youlongStep(TaskStatusDoneForPeriod, "youlong_daily_budget_spent", "",
			time.Time{}, day, nil)
	}
	runs := min(remaining, budget)
	controller.batch = rollYoulongBatch(controller.random, runs)
	controller.batchIndex = 0
	controller.credited = 0
	controller.usedCursor = controller.used
	controller.setPhase(youlongEnterSend, "batch_rolled")
	controller.event("YOULONG_BATCH_ROLLED", "day", day, "runs", runs,
		"remaining", remaining, "limit", controller.limit, "used", controller.used,
		"credited_today", creditedToday, "entries", len(controller.batch), "outbound", false)
	return youlongStep(TaskStatusReady, "youlong_batch_rolled", "", now, day, nil)
}

func (controller *YoulongController) stepEnter(now time.Time, day string) TaskStepResult {
	packet, err := gsscript.BuildYoulongEnter(day)
	if err != nil {
		controller.restartFromLedger(now, "enter_packet_invalid")
		return youlongStep(TaskStatusCooldown, "youlong_enter_packet_invalid",
			err.Error(), controller.nextTry, day, nil)
	}
	return controller.sendCommand(packet, now, day, youlongEnterWait,
		youlongEnterTimeout, "youlong_enter_sent", false)
}

func (controller *YoulongController) stepEnterWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "ENTER", "youlong_enter", false)
	if !ready {
		return result
	}
	if receipt.Status != "OK" && receipt.Status != "ALREADY_DONE" {
		// Không vào được phòng thì KHÔNG phát thưởng: một dòng thông báo Du Long
		// trong lúc nhân vật đứng giữa thôn là đúng cái phải tránh.
		controller.restartFromLedger(now, "enter_rejected:"+receipt.Detail)
		return youlongStep(TaskStatusCooldown, "youlong_enter_rejected",
			receipt.Detail, controller.nextTry, day, nil)
	}
	controller.inside = true
	controller.enteredAt = now
	controller.dwellUntil = now.Add(controller.dwellDuration())
	controller.scheduleNextEntry(now)
	controller.setPhase(youlongDwell, "entered_room")
	controller.event("YOULONG_ROOM_ENTERED", "day", day,
		"dwell_seconds", int64(controller.dwellUntil.Sub(now).Seconds()),
		"entries", len(controller.batch), "outbound", false)
	return youlongStep(TaskStatusReady, "youlong_room_entered", "", controller.nextEntryAt,
		day, nil)
}

// stepDwell là quãng nhân vật đứng trong phòng. Phần thưởng nhỏ giọt theo lịch,
// và chỉ khi cả lô đã phát xong VÀ đã hết giờ đứng thì mới đi ra.
func (controller *YoulongController) stepDwell(now time.Time, day string) TaskStepResult {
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
	return controller.sendCommand(packet, now, day, youlongGrantWait,
		youlongGrantTimeout, "youlong_credit_sent", true)
}

func (controller *YoulongController) stepGrantWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "FAST", "youlong_credit", true)
	if !ready {
		return result
	}
	switch receipt.Status {
	case "OK", "ALREADY_DONE":
		// ALREADY_DONE nghĩa là chốt so-rồi-mới-ghi thấy bộ đếm đã nhích: lệnh
		// này đã được áp dụng ở lần gửi trước. Đi tiếp, đừng gửi lại.
		controller.used = receipt.UsedAfter
		controller.limit = receipt.Limit
		controller.usedCursor = receipt.UsedAfter
		controller.credited += receipt.Runs
		// Ghi vào bộ nhớ ngày NGAY khi biên nhận về, không đợi hết lô: rớt mạng
		// giữa lô thì phần đã ghi vẫn phải được trừ khỏi ngân sách hôm nay.
		addDailyRoleValue(controller.config.Role, youlongMemoryKeyCredited, day, receipt.Runs)
		controller.batchIndex++
		if receipt.Remaining() < 1 {
			controller.batchIndex = len(controller.batch)
		}
		controller.scheduleNextEntry(now)
		controller.setPhase(youlongDwell, "credit_confirmed")
		return youlongStep(TaskStatusCooldown, "youlong_credit_confirmed", "",
			controller.nextEntryAt, day, nil)
	case "EXHAUSTED":
		controller.used = receipt.UsedAfter
		controller.limit = receipt.Limit
		controller.batchIndex = len(controller.batch)
		controller.setPhase(youlongDwell, "quota_exhausted_server")
		return youlongStep(TaskStatusCooldown, "youlong_quota_exhausted", "",
			controller.dwellUntil, day, nil)
	default:
		// REJECTED: sổ đã đổi dưới chân ta. Bỏ phần còn lại của lô, đứng nốt giờ
		// rồi đi ra — vẫn còn trong phòng nên không được bỏ ngang.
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
	return controller.sendCommand(packet, now, day, youlongLeaveWait,
		youlongLeaveTimeout, "youlong_leave_sent", false)
}

func (controller *YoulongController) stepLeaveWait(now time.Time, day string) TaskStepResult {
	receipt, ready, result := controller.awaitReceipt(now, day, "LEAVE", "youlong_leave", false)
	if !ready {
		return result
	}
	if receipt.Inside {
		// Vẫn còn trong phòng: thử lại lệnh ra, đừng chốt ngày.
		controller.setPhase(youlongLeaveSend, "leave_not_converged")
		controller.deferRetry(now, "leave_not_converged")
		return youlongStep(TaskStatusCooldown, "youlong_leave_not_converged",
			receipt.Detail, controller.nextTry, day, nil)
	}
	controller.inside = false
	credited := controller.credited
	if credited > 0 || controller.doneFor == day {
		controller.finishDay(day, "visit_complete")
		controller.event("YOULONG_DAY_COMPLETE", "day", day, "credited", credited,
			"used", controller.used, "limit", controller.limit, "outbound", false)
		return youlongStep(TaskStatusDoneForPeriod, "youlong_day_complete", "",
			time.Time{}, day, nil)
	}
	// Ra khỏi phòng cũ mà chưa ghi được lượt nào: đọc lại sổ rồi vào lượt mới.
	controller.reset("stale_room_cleared")
	controller.deferRetry(now, "stale_room_cleared")
	return youlongStep(TaskStatusCooldown, "youlong_stale_room_cleared", "",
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

	if !controller.receiptSet {
		if now.After(controller.actionDeadline) {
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
	receipt := controller.receipt
	controller.receiptSet = false
	if receipt.Action != action || receipt.Day != day {
		controller.restartFromLedger(now, reason+"_receipt_mismatch")
		return gsscript.YoulongReceipt{}, false, youlongStep(TaskStatusCooldown,
			reason+"_mismatch", "receipt_mismatch", controller.nextTry, day, nil)
	}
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

func (controller *YoulongController) sendCommand(packet []byte, now time.Time, day string,
	next youlongPhase, timeout time.Duration, reason string, mutating bool) TaskStepResult {

	if controller.limiter != nil && !controller.limiter.Allow(now) {
		return youlongStep(TaskStatusCooldown, reason+"_limited", "operation_limiter",
			now.Add(taskPollInterval), day, nil)
	}
	if controller.send == nil {
		controller.deferRetry(now, "sender_unavailable")
		return youlongStep(TaskStatusCooldown, reason+"_sender_unavailable", "",
			controller.nextTry, day, nil)
	}
	controller.receiptSet = false
	err := controller.send.Send(packet)
	if err != nil && SendThrottled(err) {
		return youlongStep(TaskStatusCooldown, reason+"_throttled", "packet_circuit_breaker",
			now.Add(taskPollInterval), day, nil)
	}
	controller.actionDeadline = now.Add(timeout)
	controller.setPhase(next, reason)
	if err != nil {
		if mutating {
			controller.markUnknown(now, reason+"_transport_unknown")
		}
		return youlongStep(TaskStatusWaitingReceipt, reason+"_transport_unknown", err.Error(),
			controller.actionDeadline, day, nil)
	}
	controller.clearUnknown()
	return youlongStep(TaskStatusWaitingReceipt, reason, "", controller.actionDeadline, day, nil)
}

// dwellDuration là mười phút cộng nhiễu, lấy từ bộ sinh ngẫu nhiên của phiên để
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
	controller.credited = 0
	controller.usedCursor = 0
	controller.receiptSet = false
	controller.actionDeadline = time.Time{}
	controller.enteredAt = time.Time{}
	controller.dwellUntil = time.Time{}
	controller.nextEntryAt = time.Time{}
	controller.clearUnknown()
}

// restartFromLedger là đường lùi AN TOÀN sau một lệnh không rõ kết quả: quên lô
// đang quay, đọc lại sổ, quay lô mới từ con số thật. Nếu nhân vật còn trong
// phòng thì đi ra trước — sổ đọc lại được lúc nào cũng được, nhưng bỏ nhân vật
// lại trong phòng thì không.
func (controller *YoulongController) restartFromLedger(now time.Time, reason string) {
	inside := youlongPhaseInsideRoom(controller.phase) || controller.inside
	controller.batch = nil
	controller.batchIndex = 0
	controller.usedCursor = 0
	controller.receiptSet = false
	if inside {
		controller.setPhase(youlongLeaveSend, reason)
	} else {
		controller.setPhase(youlongIdle, reason)
	}
	controller.deferRetry(now, reason)
}

func (controller *YoulongController) deferRetry(now time.Time, reason string) {
	controller.nextTry = now.Add(youlongRetryDelay)
	controller.event("YOULONG_RETRY_DEFERRED", "reason", reason,
		"retry_at", formatTaskTime(controller.nextTry), "outbound", false)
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

	return fmt.Sprintf("fast.%s.%d.%s.%d", day, index, entry.key, entry.runs)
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

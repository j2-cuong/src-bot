package botbehavior

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

// Hai việc hằng ngày dùng chung một khuôn: XIN một vật phẩm rồi DÙNG nó.
//
//	DAILY_JADE_FLOWER    Ngọc Trúc Mai Hoa (tháng) — xin rồi dùng ngay
//	DAILY_BLESSING_PRAY  Lệnh bài chúc phúc cao — dùng xong được thêm 20 lượt
//	                     Chúc Phúc, rồi quay hết số lượt đang có
//
// MỘT LẦN MỖI NGÀY SERVER, KHÔNG PHẢI mỗi lần đăng nhập. Đây là chỗ dễ sai
// nhất: Bot dựng lại mỗi lần vào game, nên cờ "đã xin hôm nay" mà nằm trên
// controller thì một đêm rớt mạng chục lần là xin chục lần. Cờ đó vì thế nằm ở
// dailyRoleMemory (khoá theo tên nhân vật, sống suốt tiến trình), và với Chúc
// Phúc còn có nguồn tốt hơn nữa — xem tokenUsedToday.
//
// Ngược lại, VIỆC ĐANG DỞ thì phải làm tiếp sau khi vào lại: lượt chúc phúc còn
// thì quay nốt mà KHÔNG xin thêm lệnh bài. Số lượt còn lại đọc thẳng từ biến
// nhiệm vụ của server nên không phải nhớ gì cả.
const (
	TaskIDDailyJadeFlower TaskID = "DAILY_JADE_FLOWER"
	TaskIDDailyBlessing   TaskID = "DAILY_BLESSING_PRAY"

	// Hai việc này là chăm sóc nền: nhường mọi thứ có thời hạn (chiến đấu, tổ
	// chức, hoạt động) nhưng vẫn xếp trên việc lang thang.
	dailyBoonPriority = 900

	// dailyBoonGrantWait là hạn chờ vật phẩm rơi vào túi.
	//
	// GameServer keeps one queue row alive for 300 seconds. Keep the local fence
	// longer than that window so a slow/ambiguous request cannot overlap a new ID.
	dailyBoonGrantWait  = 6 * time.Minute
	dailyBoonUseWait    = 15 * time.Second
	dailyBoonDialogWait = 12 * time.Second
	dailyBoonRetryDelay = 2 * time.Minute

	// prayStepInterval giãn nhịp hai lệnh chúc phúc.
	//
	// playerpray.lua chặn ở MAX_INTERVAL = 1 giây và bỏ qua IM LẶNG mọi lệnh tới
	// sớm hơn — không có lỗi trả về, chỉ là không có gì xảy ra. Gửi 1,5 giây để
	// một lần lệch đồng hồ không biến cả vòng quay thành vòng lặp rỗng.
	prayStepInterval = 1500 * time.Millisecond

	// prayFleetMinGap là khoảng cách TỐI THIỂU giữa hai lệnh chúc phúc của CẢ
	// TIẾN TRÌNH, không phải của một nhân vật.
	//
	// Vì sao cần một cái van thứ hai khi mỗi bot đã tự giãn 1,5 giây: van kia đo
	// theo từng nhân vật, mà 144 nhân vật đăng nhập thành từng đợt thì đồng hồ
	// của họ trùng pha nhau. Kết quả là hàng chục lệnh chúc phúc rơi vào đúng
	// một khung hình của GameServer — thứ đơn luồng chạy 18 khung/giây.
	//
	// GS7 chết lúc 23:30:28 ngày 25/08/2026 bằng access violation (0xc0000005,
	// fault offset +0x2355c trong GS7.exe), và dòng cuối cùng của cả bốn log GS7
	// đều nằm giữa một lượt PlayerPray. Bot KHÔNG gửi gì dị thường — nó dùng
	// đúng hai lệnh PlayerPrayCmd/ApplyGetPrayAward của client thật — nên thứ
	// khác thường duy nhất là MẬT ĐỘ. Không sửa được GS7.exe (đóng gói Enigma,
	// không có symbol), nên chỗ duy nhất còn lại để giảm rủi ro là ở đây.
	//
	// 120 ms cho khoảng 8 lệnh mỗi giây trên toàn tiến trình. Vẫn thừa cho hạn
	// mức mỗi ngày: một ngày khoảng 21 lượt × 144 nhân vật = 3.000 lệnh, tức
	// khoảng 6 phút liên tục, trong khi một phiên soak dài hàng giờ.
	prayFleetMinGap = 120 * time.Millisecond

	// prayGSMinGap là khoảng cách tối thiểu giữa hai lệnh chúc phúc gửi tới
	// CÙNG MỘT GameServer.
	//
	// Van này siết chặt hơn prayFleetMinGap chứ không thay thế nó, và hai cái
	// đo hai đại lượng khác nhau:
	//
	//	prayFleetMinGap chặn TỔNG lệnh của tiến trình bot — bảo vệ chính bot và
	//	đường mạng chung.
	//
	//	prayGSMinGap chặn lệnh rơi vào MỘT tiến trình GS.exe đơn luồng — và đây
	//	mới là đại lượng làm GS chết.
	//
	// Vì sao không chỉ đổi prayFleetMinGap sang khoá theo GS: làm thế thì mỗi
	// GS được hưởng trọn 8,3 lệnh/giây thay vì chia nhau, tức nặng gấp chín lần
	// cho từng GS. Phải giữ cả hai thì trần mới siết ở cả hai chiều.
	//
	// 250 ms cho 4 lệnh/giây mỗi GS. Đêm 30/08/2026 chỉ có van tổng 120 ms —
	// tức một GS xấu số có thể ăn trọn 8,3 lệnh/giây — và GS2 chết lúc 21:20:52,
	// GS7 chết lúc 21:27:57, cùng exception 0xc0000005 tại CÙNG fault offset
	// +0x0002355c. Đúng offset ấy đã giết GS7 ngày 25/08/2026 giữa một lượt
	// PlayerPray. Mức mới thấp hơn một nửa mức đã chứng minh là chết.
	//
	// Vẫn thừa cho hạn mức: khoảng 37 nhân vật trên mỗi GS, mỗi ngày ~21 lượt và
	// mỗi lượt 2..5 lệnh gieo cộng 1 lệnh lĩnh — chừng 3.100 lệnh mỗi GS, tức
	// khoảng 13 phút liên tục.
	prayGSMinGap = 250 * time.Millisecond

	// prayMaxStepsPerSession là trần số lệnh gửi trong MỘT phiên.
	//
	// Một lượt chúc phúc tốn 2..5 lệnh gieo cộng 1 lệnh lĩnh thưởng, và một ngày
	// có khoảng 21 lượt. Trần 200 phủ dư trường hợp xấu nhất mà vẫn chặn được
	// vòng lặp vô hạn nếu server ngừng trừ lượt. Đếm theo PHIÊN chứ không theo
	// ngày: vào lại là được quay tiếp phần còn lại.
	prayMaxStepsPerSession = 200

	prayWatchdogTimeout = 12 * time.Minute

	// Khoá của dailyRoleMemory.
	dailyBoonMemoryKeyJade     = "boon.jade"
	dailyBoonMemoryKeyBlessing = "boon.blessing"
)

var (
	// jadeFlowerTemplate là Ngọc Trúc Mai Hoa (tháng) trong skillitem.txt.
	jadeFlowerTemplate = gsitem.Template{Genre: 19, Detail: 3, Particular: 1, Level: 7}

	// blessingTokenTemplate là Lệnh bài chúc phúc bậc 3. praylingpai.lua ánh xạ
	// nLevel 3 -> {640 danh vọng, 20 lượt chúc phúc}, khớp đúng con số 20 lượt
	// của yêu cầu vận hành.
	blessingTokenTemplate = gsitem.Template{Genre: 18, Detail: 1, Particular: 212, Level: 3}
)

type dailyBoonPhase uint8

const (
	dailyBoonIdle dailyBoonPhase = iota
	dailyBoonRequest
	dailyBoonWaitGrant
	dailyBoonUse
	dailyBoonWaitDialog
	dailyBoonWaitUse
	dailyBoonPray
)

func (phase dailyBoonPhase) String() string {
	switch phase {
	case dailyBoonRequest:
		return "REQUEST_ITEM"
	case dailyBoonWaitGrant:
		return "WAIT_GRANT"
	case dailyBoonUse:
		return "USE_ITEM"
	case dailyBoonWaitDialog:
		return "WAIT_DIALOG"
	case dailyBoonWaitUse:
		return "WAIT_USE"
	case dailyBoonPray:
		return "PRAY"
	default:
		return "IDLE"
	}
}

// DailyBoonController chạy MỘT trong hai việc; Bot dựng hai bản riêng.
type DailyBoonController struct {
	taskID    TaskID
	memoryKey string
	template  gsitem.Template
	// pray bật phần quay chúc phúc sau khi dùng lệnh bài. Nó cũng là cờ "vật
	// phẩm này dùng qua hộp thoại" — xem stepUse.
	pray bool

	log     *botlog.Logger
	bot     *Bot
	send    Sender
	granter ItemGranter
	limiter *OperationLimiter

	phase dailyBoonPhase
	day   string

	requestID    string
	grantBefore  int
	deadline     time.Time
	nextTry      time.Time
	nextPrayStep time.Time
	praySteps    int
	dialogPicked bool

	useItemID         uint32
	useRevision       uint64
	useResultSeen     bool
	useResultAccepted bool
	useResultConflict bool

	pendingDialog      bool
	pendingDialogIndex int
	pendingDialogText  string
}

type itemGranterWithID interface {
	RequestItemWithID(requestID, role string, template grantqueue.Template, count int,
		now time.Time) (string, error)
}

func NewDailyBoonController(bot *Bot, log *botlog.Logger, send Sender, granter ItemGranter,
	limiter *OperationLimiter, taskID TaskID, template gsitem.Template, pray bool) *DailyBoonController {

	key := dailyBoonMemoryKeyJade
	if pray {
		key = dailyBoonMemoryKeyBlessing
	}
	return &DailyBoonController{
		taskID: taskID, memoryKey: key, template: template, pray: pray,
		log: log, bot: bot, send: send, granter: granter, limiter: limiter,
	}
}

func (c *DailyBoonController) Definition() TaskDefinition {
	watchdog := dailyBoonGrantWait + dailyBoonUseWait + time.Minute
	leases := []LeaseKind{LeaseAction, LeaseItem}
	if c.pray {
		watchdog = prayWatchdogTimeout
		// Lệnh bài chúc phúc dùng qua hộp thoại (praylingpai.lua:OnUse mở
		// Dialog:Say hai lựa chọn), nên phải giữ khoá hộp thoại thì Bot.onDialog
		// mới định tuyến câu trả lời về đây.
		leases = append(leases, LeaseDialog)
	}
	return TaskDefinition{
		TaskID: c.taskID, TaskGroup: TaskGroupMaintenance,
		Priority:            dailyBoonPriority,
		RequiredSnapshots:   []SnapshotKind{SnapshotLogin, SnapshotCharacter, SnapshotInventory},
		RecheckSnapshots:    []SnapshotKind{SnapshotInventory, SnapshotServerTime},
		EventConflictPolicy: EventConflictParkWhenActive,
		RequiredLeases:      leases,
		// Hai việc này xin đồ rồi dùng đồ, tức đụng vào túi. Làn vật phẩm
		// (itemWorkflowScheduler) đang chế đồ / cường hoá / mặc đồ cũng đụng vào
		// đúng chỗ đó, nên phải xếp hàng chứ không chen ngang — giống mọi tác vụ
		// bảo dưỡng khác dựng qua maintenanceTask.
		ConflictsWithItemWorkflow: true,
		WatchdogTimeout:           watchdog,
		Description:               "claim and use one daily boon item",
	}
}

func (c *DailyBoonController) Active() bool {
	return c != nil && c.phase != dailyBoonIdle
}

// Handle correlates the native use receipt with the exact item sent by this
// controller. The receipt proves only that the server handled the request;
// inventory consumption remains the authoritative success condition.
func (c *DailyBoonController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if c == nil || packet.Protocol != gsitem.ProtocolUseResult ||
		(c.phase != dailyBoonWaitDialog && c.phase != dailyBoonWaitUse) {
		return false
	}
	if len(packet.Payload) != 6 || packet.Payload[0] != gsitem.ProtocolUseResult {
		c.event("DAILY_BOON_USE_RESULT_REJECTED", "task", string(c.taskID),
			"reason", "malformed", "bytes", len(packet.Payload), "outbound", false)
		return false
	}
	itemID := gsprotocol.U32(packet.Payload, 1)
	if itemID != c.useItemID {
		return false
	}
	accepted := packet.Payload[5] != 0
	if c.useResultSeen && c.useResultAccepted != accepted {
		c.useResultConflict = true
	}
	c.useResultSeen = true
	c.useResultAccepted = accepted
	c.event("DAILY_BOON_USE_RESULT", "task", string(c.taskID), "item_id", itemID,
		"accepted", accepted, "conflict", c.useResultConflict,
		"observed_at", now.Format(time.RFC3339Nano), "outbound", false)
	c.wake("daily_boon_use_result_arrived")
	return true
}

func (c *DailyBoonController) Reconcile(context TaskContext) TaskEvaluation {
	if c == nil || c.granter == nil || c.send == nil {
		return dailyBoonEvaluation(c, TaskStatusNotApplicable, "daily_boon_unavailable", "",
			time.Time{}, "")
	}
	day, known := c.serverDay(context.Now)
	if !known {
		return dailyBoonEvaluation(c, TaskStatusWaitingData, "daily_boon_server_day_unknown",
			"server_clock_unstable", context.Now.Add(taskPollInterval), "")
	}
	c.rollDay(day)
	period := c.periodKey(day)
	// Chúc Phúc đòi cấp 50 (playerpray.lua CheckAllowPray). Dưới mức đó thì lệnh
	// bài dùng cũng không quay được, nên đừng xin.
	if c.pray {
		if !context.Snapshot.SnapshotKnown(SnapshotCharacter) {
			return dailyBoonEvaluation(c, TaskStatusWaitingData, "daily_boon_level_unknown",
				"character_snapshot_unknown", context.Now.Add(taskPollInterval), "")
		}
		if level, ok := c.characterLevel(); ok && level < 50 {
			return dailyBoonEvaluation(c, TaskStatusNotApplicable, "daily_boon_level_too_low",
				fmt.Sprintf("pray_requires_level_50_have_%d", level), time.Time{}, "")
		}
	}
	if c.phase != dailyBoonIdle {
		return dailyBoonEvaluation(c, TaskStatusReady,
			"daily_boon_"+strings.ToLower(c.phase.String()), "", time.Time{}, period)
	}
	if reason, done := c.settledForDay(day); done {
		return dailyBoonEvaluation(c, TaskStatusDoneForPeriod, reason, "", time.Time{}, period)
	}
	if !c.nextTry.IsZero() && context.Now.Before(c.nextTry) {
		return dailyBoonEvaluation(c, TaskStatusCooldown, "daily_boon_retry_pending", "",
			c.nextTry, period)
	}
	return dailyBoonEvaluation(c, TaskStatusReady, "daily_boon_due", "", time.Time{}, period)
}

// settledForDay trả lời "hôm nay còn gì phải làm không", và nó là chỗ phân biệt
// XIN ĐỒ với LÀM NỐT VIỆC DỞ.
//
//   - Ngọc Trúc: chỉ xong sau khi túi xác nhận vật phẩm đã bị dùng. Cờ nằm ở
//     dailyRoleMemory nên vào lại không xin nữa.
//   - Chúc Phúc: "đã dùng lệnh bài hôm nay chưa" hỏi SERVER (2049:6), số lượt
//     quay còn lại cũng hỏi server. Đã dùng lệnh bài mà vẫn còn lượt thì CHƯA
//     xong — vào lại là quay tiếp, không xin thêm lệnh bài.
func (c *DailyBoonController) settledForDay(day string) (string, bool) {
	claimed := dailyRoleDone(c.bot.role, c.memoryKey, day)
	if !c.pray {
		if claimed {
			return "daily_boon_claimed_today", true
		}
		return "", false
	}
	if !claimed && !c.tokenUsedToday() {
		return "", false
	}
	if c.prayRemaining() > 0 {
		return "", false
	}
	return "daily_boon_pray_complete", true
}

func (c *DailyBoonController) Step(context TaskStepContext) TaskStepResult {
	if c == nil {
		return c.step(TaskStatusNotApplicable, "daily_boon_unavailable", "", time.Time{}, "")
	}
	now := context.Now
	day, known := c.serverDay(now)
	if !known {
		return c.step(TaskStatusWaitingData, "daily_boon_server_day_unknown",
			"server_clock_unstable", now.Add(taskPollInterval), "")
	}
	c.rollDay(day)
	period := c.periodKey(day)
	if c.phase == dailyBoonIdle && !c.nextTry.IsZero() && now.Before(c.nextTry) {
		return c.step(TaskStatusCooldown, "daily_boon_retry_pending", "",
			c.nextTry, period)
	}

	switch c.phase {
	case dailyBoonIdle:
		if reason, done := c.settledForDay(day); done {
			return c.step(TaskStatusDoneForPeriod, reason, "", time.Time{}, period)
		}
		// Vào lại giữa chừng: lệnh bài đã dùng hôm nay rồi mà lượt quay vẫn còn
		// thì bỏ hẳn phần xin đồ, quay tiếp luôn.
		if c.pray && (c.tokenUsedToday() || dailyRoleDone(c.bot.role, c.memoryKey, day)) {
			c.beginPray(now, "resume_pray_after_reconnect")
			return c.step(TaskStatusReady, "daily_boon_pray_resumed", "", now, period)
		}
		return c.stepRequest(now, day, period)
	case dailyBoonRequest:
		return c.stepRequest(now, day, period)
	case dailyBoonWaitGrant:
		return c.stepWaitGrant(now, day, period)
	case dailyBoonUse:
		return c.stepUse(now, day, period)
	case dailyBoonWaitDialog:
		return c.stepWaitDialog(now, day, period)
	case dailyBoonWaitUse:
		return c.stepWaitUse(now, day, period)
	case dailyBoonPray:
		return c.stepPray(now, day, period)
	}
	c.reset("unknown_phase")
	return c.step(TaskStatusReady, "daily_boon_phase_reset", "", now, period)
}

func (c *DailyBoonController) Recover(context TaskRecoveryContext) TaskRecoveryResult {
	if c == nil {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "controller_unavailable"}
	}
	// Không nhánh nào ở đây cần dựng lại phiên: xin đồ đi qua sổ ghi bền của
	// grantqueue, còn dùng đồ thì đọc lại túi là biết. Dựng lại phiên cho một
	// việc hằng ngày là tự tạo bão đăng nhập.
	c.reset("watchdog_timeout")
	c.deferRetry(context.Now, "watchdog_timeout")
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "daily_boon_retry_in_place"}
}

// HandleDialog trả lời hộp thoại của lệnh bài chúc phúc.
//
// praylingpai.lua:OnUse mở đúng hai dòng — "Ta muốn sử dụng" và "Kết thúc" —
// còn phần trừ vật phẩm nằm ở OnUse_1, tức chỉ chạy khi bấm dòng đầu. Gửi
// BuildUseItem rồi bỏ đó là hộp thoại treo và vật phẩm không bao giờ được dùng.
func (c *DailyBoonController) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if c == nil || c.phase != dailyBoonWaitDialog || c.dialogPicked {
		return false
	}
	if script.UIID != gsitem.UISelectDialog || !dailyBoonDialogQuestion(script.Question) {
		return false
	}
	index, ok := pickDailyBoonUseOption(script.Options)
	if !ok {
		c.event("DAILY_BOON_DIALOG_OPTION_MISSING", "task", string(c.taskID),
			"options", strings.Join(script.Options, " | "), "outbound", false)
		return true
	}
	c.pendingDialog = true
	c.pendingDialogIndex = index
	c.pendingDialogText = script.Options[index]
	if err := c.sendPendingDialog(now); err != nil {
		if SendThrottled(err) {
			c.wake("daily_boon_dialog_send_throttled")
			return true
		}
		c.event("DAILY_BOON_DIALOG_SEND_FAILED", "task", string(c.taskID), "error", err,
			"outbound", false)
		c.reset("dialog_send_failed")
		c.deferRetry(now, "dialog_send_failed")
		c.wake("daily_boon_dialog_send_failed")
		return true
	}
	c.wake("daily_boon_dialog_confirmed")
	return true
}

// pickDailyBoonUseOption accepts only the exact affirmative option from
// praylingpai.lua. A generic first-non-cancel fallback can click a delayed
// dialog belonging to another workflow.
func pickDailyBoonUseOption(options []string) (int, bool) {
	for index, option := range options {
		switch normalizeDialogText(option) {
		case "ta muốn sử dụng", "ta muon su dung":
			return index, true
		}
	}
	return 0, false
}

func dailyBoonDialogQuestion(question string) bool {
	normalized := normalizeDialogText(question)
	return strings.Contains(normalized, "lb chúc phúc") ||
		strings.Contains(normalized, "lb chuc phuc") ||
		strings.Contains(normalized, "lệnh bài chúc phúc") ||
		strings.Contains(normalized, "lenh bai chuc phuc")
}

// ---------------------------------------------------------------------------
// Các pha
// ---------------------------------------------------------------------------

func (c *DailyBoonController) stepRequest(now time.Time, day, period string) TaskStepResult {
	// Đã có sẵn trong túi thì dùng luôn, đừng xin thêm.
	if _, found := c.findItem(); found {
		clearDailyGrant(c.bot.role, c.memoryKey, day, "")
		c.setPhase(dailyBoonUse, "item_already_in_bag")
		return c.step(TaskStatusReady, "daily_boon_item_in_bag", "", now, period)
	}
	if pending, found := recallDailyGrant(c.bot.role, c.memoryKey, day); found {
		if deadline := pending.issuedAt.Add(dailyBoonGrantWait); now.Before(deadline) {
			c.requestID = pending.requestID
			c.grantBefore = pending.before
			c.deadline = deadline
			c.setPhase(dailyBoonWaitGrant, "grant_request_adopted")
			return c.step(TaskStatusWaitingReceipt, "daily_boon_grant_adopted", "",
				deadline, period)
		}
		clearDailyGrant(c.bot.role, c.memoryKey, day, pending.requestID)
	}
	if c.limiter != nil && !c.limiter.Allow(now) {
		return c.step(TaskStatusCooldown, "daily_boon_request_limited", "operation_limiter",
			now.Add(taskPollInterval), period)
	}
	if _, total, _, found := c.itemState(0); found {
		clearDailyGrant(c.bot.role, c.memoryKey, day, "")
		c.setPhase(dailyBoonUse, "item_arrived_before_request")
		return c.step(TaskStatusReady, "daily_boon_item_in_bag", "", now, period)
	} else {
		c.grantBefore = total
	}
	requestID := c.newGrantRequestID(day, now)
	rememberDailyGrant(c.bot.role, c.memoryKey, day, requestID, now, c.grantBefore)
	returnedID := ""
	var err error
	if granter, ok := c.granter.(itemGranterWithID); ok {
		returnedID, err = granter.RequestItemWithID(requestID, c.bot.role,
			grantQueueTemplate(c.template), 1, now)
	} else {
		returnedID, err = c.granter.RequestItem(c.bot.role, grantQueueTemplate(c.template), 1, now)
	}
	if strings.TrimSpace(returnedID) != "" {
		requestID = returnedID
	}
	if err != nil {
		pending, _ := recallDailyGrant(c.bot.role, c.memoryKey, day)
		c.requestID = pending.requestID
		c.deadline = now.Add(dailyBoonGrantWait)
		c.setPhase(dailyBoonWaitGrant, "grant_request_ambiguous")
		c.event("DAILY_BOON_GRANT_AMBIGUOUS", "task", string(c.taskID), "item", c.itemLabel(),
			"request", c.requestID, "error", err, "outbound", false)
		return c.step(TaskStatusWaitingReceipt, "daily_boon_grant_ambiguous", err.Error(),
			c.deadline, period)
	}
	rememberDailyGrant(c.bot.role, c.memoryKey, day, requestID, now, c.grantBefore)
	c.requestID = requestID
	c.deadline = now.Add(dailyBoonGrantWait)
	c.setPhase(dailyBoonWaitGrant, "grant_requested")
	c.event("DAILY_BOON_GRANT_REQUESTED", "task", string(c.taskID), "item", c.itemLabel(),
		"request", requestID, "day", day, "outbound", true)
	return c.step(TaskStatusWaitingReceipt, "daily_boon_grant_requested", "",
		c.deadline, period)
}

func (c *DailyBoonController) stepWaitGrant(now time.Time, day, period string) TaskStepResult {
	if c.countItem() > c.grantBefore {
		clearDailyGrant(c.bot.role, c.memoryKey, day, c.requestID)
		c.setPhase(dailyBoonUse, "grant_arrived")
		return c.step(TaskStatusReady, "daily_boon_grant_arrived", "", now, period)
	}
	if now.After(c.deadline) {
		c.event("DAILY_BOON_GRANT_TIMEOUT", "task", string(c.taskID), "item", c.itemLabel(),
			"request", c.requestID, "outbound", false)
		clearDailyGrant(c.bot.role, c.memoryKey, day, c.requestID)
		c.reset("grant_timeout")
		c.deferRetry(now, "grant_timeout")
		return c.step(TaskStatusCooldown, "daily_boon_grant_timeout",
			"grant_not_received", c.nextTry, period)
	}
	return c.step(TaskStatusWaitingReceipt, "daily_boon_grant_pending", "",
		c.deadline, period)
}

func (c *DailyBoonController) stepUse(now time.Time, _, period string) TaskStepResult {
	item, _, revision, found := c.itemState(0)
	if !found {
		c.setPhase(dailyBoonRequest, "item_vanished_before_use")
		return c.step(TaskStatusReady, "daily_boon_item_missing", "", now, period)
	}
	if c.limiter != nil && !c.limiter.Allow(now) {
		return c.step(TaskStatusCooldown, "daily_boon_use_limited", "operation_limiter",
			now.Add(taskPollInterval), period)
	}
	item, total, currentRevision, found := c.itemState(item.ID)
	if !found || currentRevision != revision {
		return c.step(TaskStatusReady, "daily_boon_inventory_changed_before_use", "",
			now, period)
	}
	c.grantBefore = total
	c.dialogPicked = false
	c.useItemID = item.ID
	c.useRevision = currentRevision
	c.useResultSeen = false
	c.useResultAccepted = false
	c.useResultConflict = false
	if err := c.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		if SendThrottled(err) {
			return c.step(TaskStatusCooldown, "daily_boon_use_throttled",
				"packet_circuit_breaker", now.Add(taskPollInterval), period)
		}
		c.reset("use_send_error")
		c.deferRetry(now, "use_send_error")
		return c.step(TaskStatusCooldown, "daily_boon_use_send_error", err.Error(),
			c.nextTry, period)
	}
	c.event("DAILY_BOON_USE_SENT", "task", string(c.taskID), "item", c.itemLabel(),
		"item_id", item.ID, "dialog", c.pray, "outbound", true)
	if c.pray {
		c.deadline = now.Add(dailyBoonDialogWait)
		c.setPhase(dailyBoonWaitDialog, "use_sent")
		return c.step(TaskStatusWaitingReceipt, "daily_boon_dialog_pending", "",
			c.deadline, period)
	}
	c.deadline = now.Add(dailyBoonUseWait)
	c.setPhase(dailyBoonWaitUse, "use_sent")
	return c.step(TaskStatusWaitingReceipt, "daily_boon_use_sent", "", c.deadline, period)
}

func (c *DailyBoonController) stepWaitDialog(now time.Time, _, period string) TaskStepResult {
	if c.useResultSeen && (!c.useResultAccepted || c.useResultConflict) {
		c.event("DAILY_BOON_USE_REJECTED", "task", string(c.taskID), "item_id", c.useItemID,
			"accepted", c.useResultAccepted, "conflict", c.useResultConflict,
			"outbound", false)
		c.reset("use_receipt_rejected")
		c.deferRetry(now, "use_receipt_rejected")
		return c.step(TaskStatusCooldown, "daily_boon_use_rejected", "use_receipt_rejected",
			c.nextTry, period)
	}
	if c.pendingDialog && now.Before(c.deadline) {
		if err := c.sendPendingDialog(now); err != nil {
			if SendThrottled(err) {
				return c.step(TaskStatusWaitingReceipt, "daily_boon_dialog_send_throttled",
					"packet_circuit_breaker", now.Add(taskPollInterval), period)
			}
			c.event("DAILY_BOON_DIALOG_SEND_FAILED", "task", string(c.taskID),
				"error", err, "outbound", false)
			c.reset("dialog_send_failed")
			c.deferRetry(now, "dialog_send_failed")
			return c.step(TaskStatusCooldown, "daily_boon_dialog_send_failed", err.Error(),
				c.nextTry, period)
		}
		return c.step(TaskStatusWaitingReceipt, "daily_boon_use_pending", "",
			c.deadline, period)
	}
	if now.After(c.deadline) {
		c.event("DAILY_BOON_DIALOG_TIMEOUT", "task", string(c.taskID), "outbound", false)
		c.reset("dialog_timeout")
		c.deferRetry(now, "dialog_timeout")
		return c.step(TaskStatusCooldown, "daily_boon_dialog_timeout",
			"dialog_not_received", c.nextTry, period)
	}
	return c.step(TaskStatusWaitingReceipt, "daily_boon_dialog_pending", "",
		c.deadline, period)
}

func (c *DailyBoonController) stepWaitUse(now time.Time, day, period string) TaskStepResult {
	consumed := c.useConsumed()
	if !consumed && c.useResultSeen && (!c.useResultAccepted || c.useResultConflict) {
		c.event("DAILY_BOON_USE_REJECTED", "task", string(c.taskID), "item_id", c.useItemID,
			"accepted", c.useResultAccepted, "conflict", c.useResultConflict,
			"outbound", false)
		c.reset("use_receipt_rejected")
		c.deferRetry(now, "use_receipt_rejected")
		return c.step(TaskStatusCooldown, "daily_boon_use_rejected", "use_receipt_rejected",
			c.nextTry, period)
	}
	if !consumed && !now.After(c.deadline) {
		return c.step(TaskStatusWaitingReceipt, "daily_boon_use_pending", "",
			c.deadline, period)
	}
	if !consumed {
		c.event("DAILY_BOON_USE_NOT_CONSUMED", "task", string(c.taskID),
			"item", c.itemLabel(), "item_id", c.useItemID,
			"result_seen", c.useResultSeen, "result_accepted", c.useResultAccepted,
			"result_conflict", c.useResultConflict, "outbound", false)
		c.reset("use_not_consumed")
		c.deferRetry(now, "use_not_consumed")
		return c.step(TaskStatusCooldown, "daily_boon_use_not_consumed",
			"inventory_unchanged", c.nextTry, period)
	}
	c.event("DAILY_BOON_USED", "task", string(c.taskID), "item", c.itemLabel(),
		"item_id", c.useItemID, "day", day, "result_seen", c.useResultSeen,
		"result_accepted", c.useResultAccepted, "result_conflict", c.useResultConflict,
		"outbound", false)
	if !c.pray {
		c.finishDay(day, "used")
		result := c.step(TaskStatusDoneForPeriod, "daily_boon_used", "", time.Time{}, period)
		result.Result = "confirmed_daily_boon_used"
		return result
	}
	clearDailyGrant(c.bot.role, c.memoryKey, day, c.requestID)
	markDailyRoleDone(c.bot.role, c.memoryKey, day)
	c.beginPray(now, "token_settled")
	result := c.step(TaskStatusReady, "daily_boon_pray_begin", "", now, period)
	result.Result = "confirmed_daily_boon_token_used"
	return result
}

func (c *DailyBoonController) beginPray(now time.Time, reason string) {
	c.praySteps = 0
	c.nextPrayStep = now
	c.setPhase(dailyBoonPray, reason)
}

// prayPacers giữ nhịp chúc phúc cho TỪNG GameServer, mỗi endpoint một làn.
//
// Vì sao phải tách theo GS chứ không đếm chung cả tiến trình: thứ làm GS chết
// là mật độ PlayerPray rơi vào MỘT tiến trình GS.exe đơn luồng, không phải tổng
// số lệnh của cả hạm đội. Một cái van chung không hề chặn được đại lượng đó —
// tám lệnh mỗi giây của cả tiến trình vẫn có thể rơi trọn vào cùng một GS, và
// đúng lúc đó GS ấy nhận gấp chín lần mức mà van tưởng là mình đang giới hạn.
//
// Bằng chứng: 30/08/2026, hạm đội 300 nhân vật khởi động lúc 21:19:24 thì GS2
// chết lúc 21:20:52 và GS7 chết lúc 21:27:57, cả hai cùng exception 0xc0000005
// tại CÙNG MỘT fault offset +0x0002355c — tức cùng một đường mã, trúng hai lần.
// Đúng offset đó đã giết GS7 ngày 25/08/2026 giữa một lượt PlayerPray, khi hạm
// đội mới có 144 nhân vật. Van chung 120 ms đặt ra sau lần đó không cứu được
// lần này vì nó đo sai trục.
//
// Đây cũng đúng bài học đã ghi ở gsPacketBudget và SkillAllocationScope: trần
// tài nguyên của server phải đếm theo GS, không đếm theo tiến trình bot.
var prayPacers = struct {
	sync.Mutex
	// fleetNextAt là van TỔNG của tiến trình; nextAt là van riêng của từng GS.
	// Một lệnh phải qua CẢ HAI mới được đi.
	fleetNextAt time.Time
	nextAt      map[string]time.Time
}{nextAt: make(map[string]time.Time, 16)}

// gameServerScope trả về endpoint GameServer mà nhân vật này đang nối, dùng làm
// khoá làn cho mọi cái van phải đếm theo GS.
func (c *DailyBoonController) gameServerScope() string {
	if c == nil || c.bot == nil {
		return ""
	}
	return c.bot.config.SkillAllocationScope
}

// reservePraySlot xin một khe gửi trên ĐÚNG GameServer mà nhân vật đang nối.
// Trả về false kèm mốc thử lại khi chưa tới lượt, để bên gọi đỗ lại chứ không
// bận rộn quay vòng.
func reservePraySlot(scope string, now time.Time) (time.Time, bool) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		// Chưa biết endpoint thì gộp về một làn chung. Fail-closed: thà chậm
		// hơn là để một nhân vật không rõ nguồn gốc thoát khỏi mọi cái van.
		scope = "unknown-gs"
	}
	prayPacers.Lock()
	defer prayPacers.Unlock()
	// Trả về mốc XA NHẤT trong hai van, để bên gọi đỗ đúng một lần thay vì thức
	// dậy rồi lại bị van còn lại chặn tiếp.
	retryAt := time.Time{}
	if now.Before(prayPacers.fleetNextAt) {
		retryAt = prayPacers.fleetNextAt
	}
	if next, seen := prayPacers.nextAt[scope]; seen && now.Before(next) && next.After(retryAt) {
		retryAt = next
	}
	if !retryAt.IsZero() {
		return retryAt, false
	}
	prayPacers.fleetNextAt = now.Add(prayFleetMinGap)
	prayPacers.nextAt[scope] = now.Add(prayGSMinGap)
	return time.Time{}, true
}

// stepPray bấm đúng hai nút mà người chơi bấm, và đọc kết quả từ biến nhiệm vụ
// của chính server thay vì tự đếm.
func (c *DailyBoonController) stepPray(now time.Time, day, period string) TaskStepResult {
	if now.Before(c.nextPrayStep) {
		return c.step(TaskStatusCooldown, "daily_boon_pray_pacing", "",
			c.nextPrayStep, period)
	}
	if c.praySteps >= prayMaxStepsPerSession {
		c.reset("pray_step_budget")
		c.deferRetry(now, "pray_step_budget")
		c.event("DAILY_BOON_PRAY_BUDGET", "steps", prayMaxStepsPerSession, "outbound", false)
		return c.step(TaskStatusCooldown, "daily_boon_pray_budget", "",
			c.nextTry, period)
	}

	// Có thưởng đang treo thì phải lĩnh TRƯỚC: playerpray.lua chặn gieo tiếp khi
	// TSK_INDIRAWARDFLAG còn bằng 1 (CheckAllowPray trả 3).
	var packet []byte
	var err error
	reason := "pray_roll"
	switch {
	case c.prayTask(gsscript.PrayTaskAwardPending) == 1:
		packet, err = gsscript.BuildPrayClaim()
		reason = "pray_claim"
	case c.prayRemaining() > 0:
		packet, err = gsscript.BuildPrayRoll()
	default:
		c.finishDay(day, "pray_exhausted")
		c.event("DAILY_BOON_PRAY_COMPLETE", "steps", c.praySteps, "day", day, "outbound", false)
		return c.step(TaskStatusDoneForPeriod, "daily_boon_pray_complete", "",
			time.Time{}, period)
	}
	if err != nil {
		c.reset("pray_packet_invalid")
		c.deferRetry(now, "pray_packet_invalid")
		return c.step(TaskStatusCooldown, "daily_boon_pray_packet_invalid",
			err.Error(), c.nextTry, period)
	}
	if c.limiter != nil && !c.limiter.Allow(now) {
		return c.step(TaskStatusCooldown, "daily_boon_pray_limited", "operation_limiter",
			now.Add(taskPollInterval), period)
	}
	if retryAt, ok := reservePraySlot(c.gameServerScope(), now); !ok {
		return c.step(TaskStatusCooldown, "daily_boon_pray_fleet_paced",
			"pray_gs_min_gap", retryAt, period)
	}
	if sendErr := c.send.Send(packet); sendErr != nil {
		if SendThrottled(sendErr) {
			c.nextPrayStep = now.Add(prayStepInterval)
			return c.step(TaskStatusCooldown, "daily_boon_pray_throttled",
				"packet_circuit_breaker", c.nextPrayStep, period)
		}
		c.reset("pray_send_error")
		c.deferRetry(now, "pray_send_error")
		return c.step(TaskStatusCooldown, "daily_boon_pray_send_error",
			sendErr.Error(), c.nextTry, period)
	}
	c.praySteps++
	c.nextPrayStep = now.Add(prayStepInterval)
	result := c.step(TaskStatusCooldown, "daily_boon_"+reason, "", c.nextPrayStep, period)
	result.Result = fmt.Sprintf("confirmed_%s_%d", reason, c.praySteps)
	return result
}

// ---------------------------------------------------------------------------
// Đọc trạng thái chúc phúc từ server
// ---------------------------------------------------------------------------

// tokenUsedToday hỏi SERVER đã dùng lệnh bài chúc phúc hôm nay chưa.
//
// TSK_USEDPRAYITEMFLAG (2049:6) giữ dấu thời gian lần dùng gần nhất, và
// playerpray.lua:CheckLingPaiUsed so ngày địa phương của nó với hôm nay. Đây là
// nguồn tốt hơn hẳn bộ nhớ tiến trình: nó sống qua cả lần khởi động lại tiến
// trình bot, và nó chính là thứ server dùng để tự chặn.
func (c *DailyBoonController) tokenUsedToday() bool {
	if !c.pray {
		return false
	}
	used := c.prayTask(gsscript.PrayTaskTokenUsedTime)
	if used <= 0 || c.bot == nil || c.bot.serverClock == nil {
		return false
	}
	snapshot := c.bot.serverClock.Snapshot(time.Now())
	if !snapshot.Known || snapshot.ServerTime.IsZero() {
		return false
	}
	location := snapshot.ServerTime.Location()
	return time.Unix(int64(used), 0).In(location).Format("20060102") ==
		snapshot.ServerTime.Format("20060102")
}

// prayRemaining tính ĐÚNG như playerpray.lua:
//
//	còn lại = GetDailyResetPrayCount - TSK_PRAYCOUNT + TSK_EXPRAYCOUNT
//	GetDailyResetPrayCount = SYSGIVECOUNT(1) + TSK_GIVECOUNT
//
// TSK_GIVECOUNT (2049:7) do server đặt lúc đăng nhập theo mốc nạp thẻ và ưu đãi
// hợp phục, nên đọc nó thay vì đoán mới ra đúng số lượt miễn phí.
func (c *DailyBoonController) prayRemaining() int32 {
	free := 1 + c.prayTask(gsscript.PrayTaskGiveCount) - c.prayTask(gsscript.PrayTaskUsedCount)
	if free < 0 {
		free = 0
	}
	return free + c.prayTask(gsscript.PrayTaskExtraCount)
}

// prayTask coi "chưa từng thấy" là 0, KHÔNG phải là "không biết".
//
// gstask.Tracker chỉ giữ những biến server đã đồng bộ, mà server chỉ đồng bộ
// biến khi nó đổi. Một nhân vật chưa chúc phúc lần nào thì cả nhóm 2049 vắng
// mặt hoàn toàn — coi đó là "không đọc được" rồi bỏ cuộc thì tính năng không
// bao giờ chạy lần đầu.
func (c *DailyBoonController) prayTask(index uint16) int32 {
	if c == nil || c.bot == nil || c.bot.tasks == nil {
		return 0
	}
	value, _ := c.bot.tasks.Value(gsscript.PrayTaskKey(index))
	return value
}

// ---------------------------------------------------------------------------
// Hạ tầng
// ---------------------------------------------------------------------------

func (c *DailyBoonController) findItem() (gsitem.Item, bool) {
	item, _, _, found := c.itemState(0)
	return item, found
}

func (c *DailyBoonController) countItem() int {
	if c == nil || c.bot == nil || c.bot.inventory == nil {
		return 0
	}
	total := 0
	for _, item := range c.bot.inventory.Snapshot() {
		if item.Template == c.template && isBagRoom(item.Room) {
			total += max(1, int(item.Count))
		}
	}
	return total
}

// itemState captures the selected item, total template count, and inventory
// revision under one snapshot. When itemID is non-zero it revalidates that
// exact identity instead of silently switching to another stack/slot.
func (c *DailyBoonController) itemState(itemID uint32) (gsitem.Item, int, uint64, bool) {
	if c == nil || c.bot == nil || c.bot.inventory == nil {
		return gsitem.Item{}, 0, 0, false
	}
	items, revision := c.bot.inventory.SnapshotWithRevision()
	var selected gsitem.Item
	found := false
	total := 0
	for _, item := range items {
		if item.Template != c.template || !isBagRoom(item.Room) {
			continue
		}
		total += itemStackCount(item)
		if !found && (itemID == 0 || item.ID == itemID) {
			selected = item
			found = true
		}
	}
	return selected, total, revision, found
}

func (c *DailyBoonController) useConsumed() bool {
	if c == nil || c.bot == nil || c.bot.inventory == nil || c.useItemID == 0 {
		return false
	}
	if c.bot.inventory.Revision() <= c.useRevision {
		return false
	}
	return c.countItem() < c.grantBefore
}

func (c *DailyBoonController) sendPendingDialog(now time.Time) error {
	if c == nil || !c.pendingDialog {
		return nil
	}
	index := c.pendingDialogIndex
	text := c.pendingDialogText
	if err := c.send.Send(gsitem.BuildSelectUI(int32(index), 0, 0, 0)); err != nil {
		return err
	}
	c.pendingDialog = false
	c.pendingDialogIndex = 0
	c.pendingDialogText = ""
	c.dialogPicked = true
	c.deadline = now.Add(dailyBoonUseWait)
	c.setPhase(dailyBoonWaitUse, "dialog_confirmed")
	c.event("DAILY_BOON_DIALOG_CONFIRMED", "task", string(c.taskID), "option", index,
		"text", text, "outbound", true)
	return nil
}

func (c *DailyBoonController) wake(reason string) {
	if c != nil && c.bot != nil && c.bot.scheduler != nil {
		c.bot.scheduler.WakeTaskFromEvidence(c.taskID, reason)
	}
}

func (c *DailyBoonController) newGrantRequestID(day string, now time.Time) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d",
		strings.ToLower(strings.TrimSpace(c.bot.role)), c.taskID, day, now.UnixNano())))
	return "boon-" + hex.EncodeToString(digest[:12])
}

func (c *DailyBoonController) characterLevel() (uint8, bool) {
	if c == nil || c.bot == nil || c.bot.character == nil {
		return 0, false
	}
	state := c.bot.character.State()
	return state.Level, state.Level > 0
}

func (c *DailyBoonController) serverDay(now time.Time) (string, bool) {
	if c == nil || c.bot == nil || c.bot.serverClock == nil {
		return "", false
	}
	snapshot := c.bot.serverClock.Snapshot(now)
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return "", false
	}
	return snapshot.ServerTime.Format("20060102"), true
}

func (c *DailyBoonController) periodKey(day string) string {
	return string(c.taskID) + ":" + day
}

func (c *DailyBoonController) rollDay(day string) {
	if c.day == day {
		return
	}
	c.day = day
	c.reset("server_day_rolled")
	c.nextTry = time.Time{}
}

// itemLabel là chuỗi "genre,detail,particular,level" dùng cho log.
func (c *DailyBoonController) itemLabel() string {
	return fmt.Sprintf("%d,%d,%d,%d", c.template.Genre, c.template.Detail,
		c.template.Particular, c.template.Level)
}

func (c *DailyBoonController) setPhase(phase dailyBoonPhase, reason string) {
	if c.phase == phase {
		return
	}
	previous := c.phase
	c.phase = phase
	c.event("DAILY_BOON_PHASE", "task", string(c.taskID), "old", previous.String(),
		"new", phase.String(), "reason", reason, "outbound", false)
}

func (c *DailyBoonController) reset(reason string) {
	c.setPhase(dailyBoonIdle, reason)
	c.requestID = ""
	c.grantBefore = 0
	c.deadline = time.Time{}
	c.praySteps = 0
	c.nextPrayStep = time.Time{}
	c.dialogPicked = false
	c.useItemID = 0
	c.useRevision = 0
	c.useResultSeen = false
	c.useResultAccepted = false
	c.useResultConflict = false
	c.pendingDialog = false
	c.pendingDialogIndex = 0
	c.pendingDialogText = ""
}

func (c *DailyBoonController) deferRetry(now time.Time, reason string) {
	c.nextTry = now.Add(dailyBoonRetryDelay)
	c.event("DAILY_BOON_RETRY_DEFERRED", "task", string(c.taskID), "reason", reason,
		"retry_at", formatTaskTime(c.nextTry), "outbound", false)
}

// finishDay chốt ngày ở CẢ bộ nhớ tiến trình để lần vào game sau không làm lại.
// Với Chúc Phúc thì cờ này chỉ nói "đã dùng lệnh bài"; phần quay còn dở vẫn
// được settledForDay cho đi tiếp.
func (c *DailyBoonController) finishDay(day, reason string) {
	if day != "" && c.bot != nil {
		clearDailyGrant(c.bot.role, c.memoryKey, day, c.requestID)
		markDailyRoleDone(c.bot.role, c.memoryKey, day)
		// [GAMESTATE 2026-09-05] Ngọc Trúc Mai Hoa hiệu lực MỘT THÁNG (đã chốt
		// lại so với quy tắc xin theo ngày trước đây) — ghi dấu monthly vào DB
		// để 30 ngày tới không xin nữa. Chúc phúc đã được daily_memory mirror
		// sang cột blessing_done.
		if c.memoryKey == dailyBoonMemoryKeyJade {
			gameStateMarkMonthly(c.bot.role, "jade", time.Now().UTC(), 30*24*time.Hour)
		}
	}
	c.reset(reason)
	c.nextTry = time.Time{}
}

func (c *DailyBoonController) event(name string, fields ...any) {
	if c != nil && c.log != nil {
		c.log.Event(name, fields...)
	}
}

func dailyBoonEvaluation(controller *DailyBoonController, status TaskStatus, reason, block string,
	next time.Time, period string) TaskEvaluation {

	leases := []LeaseKind{LeaseAction, LeaseItem}
	if controller != nil && controller.pray {
		leases = append(leases, LeaseDialog)
	}
	return TaskEvaluation{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period, RequiredLeases: leases,
	}
}

func (c *DailyBoonController) step(status TaskStatus, reason, block string, next time.Time,
	period string) TaskStepResult {

	pending := ""
	var retain []LeaseKind
	if status == TaskStatusWaitingReceipt {
		pending = reason
		if c != nil && c.phase != dailyBoonWaitGrant {
			retain = []LeaseKind{LeaseAction, LeaseItem}
		}
		if c != nil && c.phase != dailyBoonWaitGrant && c.pray {
			// Giữ khoá hộp thoại suốt lúc chờ, nếu không Bot.onDialog không biết
			// định tuyến câu trả lời về đâu. Chỉ Chúc Phúc mới xin khoá này, nên
			// chỉ Chúc Phúc mới được giữ lại.
			retain = append(retain, LeaseDialog)
		}
	}
	return TaskStepResult{
		Status: status, TriggerReason: reason, BlockReason: block,
		NextEligibleAt: next, PeriodKey: period,
		PendingOperation: pending, RetainLeases: retain, Result: block,
	}
}

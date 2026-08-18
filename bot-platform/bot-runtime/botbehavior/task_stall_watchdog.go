package botbehavior

import (
	"sync"
	"time"
)

// Chốt chống treo cho các trạng thái mà watchdog gói-đang-bay KHÔNG nhìn thấy.
//
// Watchdog cũ (taskWatchdogExpired) chỉ đếm giờ khi tác vụ đang WAITING_RECEIPT
// hoặc WAITING_SNAPSHOT và có một "operation fence" thật. Đó là đúng cho một
// lệnh đã gửi mà server không trả lời. Nhưng phần lớn ca treo đo được trên log
// phase12 KHÔNG nằm ở đó:
//
//	1.983 dòng TASK_BUSINESS_STUCK trên 175/200 nhân vật, trạng thái ghi trong
//	đó là READY và PARKED chứ không phải WAITING_*, và progress_age_ms lên tới
//	2.825.404 ms (47 phút) — tức bộ đếm cũ không bao giờ chạm tới chúng.
//
// TASK_BUSINESS_STUCK là bộ ĐO, nằm trong gói botlog và chỉ ghi log; nó không
// và không nên đụng vào hành vi. Chốt này là bộ SỬA, nằm đúng chỗ có quyền:
// ngay trong bộ lập lịch.
//
// Ba nguyên tắc an toàn, theo đúng thứ tự quan trọng:
//
//	a. KHÔNG CƯỚP LÀN CỦA AI. Mọi hành động ở đây chỉ nhả lease của CHÍNH tác vụ
//	   bị treo (releaseOwner), không bao giờ gỡ lease của tác vụ khác.
//	b. KHÔNG GIẾT NGƯỜI ĐANG CHỜ ĐÚNG. Một tác vụ đang chờ có hạn (NextEligibleAt
//	   còn ở tương lai), đang bị chính sách/phụ thuộc đỗ lại (PARKED), đã xong
//	   vòng này, hay đang được watchdog gói-đang-bay trông — đều KHÔNG bị tính.
//	   Nhất là PARKED: FUTURE_COMBAT_* đỗ 47 phút là bình thường khi nhân vật
//	   không ở trong phó bản, đánh dấu nó là treo sẽ sinh ra một trận bão kết nối
//	   lại đúng nghĩa tự gây ra.
//	c. LEO THANG TỪ NHẸ TỚI NẶNG. Nhả lease và thử lại trước; chỉ khi CẢ nhân vật
//	   không nhúc nhích trong một cửa sổ dài hơn hẳn mới yêu cầu dựng lại phiên,
//	   và số lần dựng lại còn bị chặn bởi một ngân sách chung toàn tiến trình để
//	   không bao giờ thành bão.
const (
	// taskStallSoftAfter là hạn cho một BƯỚC không nhúc nhích. Dài hơn hẳn mọi
	// nhịp thử lại bình thường (defaultTaskRetryCap = 30 phút là trần của bậc
	// thang, nhưng thực tế các bước vật phẩm quay vòng theo giây) nên một tác vụ
	// đang chạy đều không thể vướng vào.
	taskStallSoftAfter = 4 * time.Minute
	// taskStallHardAfter là hạn để kết luận thử lại tại chỗ không cứu được.
	taskStallHardAfter = 12 * time.Minute
	// taskStallSessionAfter là hạn của CẢ NHÂN VẬT: không một tác vụ nào tiến
	// triển trong ngần này thì phiên mới là thứ hỏng, không phải một tác vụ.
	taskStallSessionAfter = 20 * time.Minute
	// taskStallSoftCooldown chặn việc nhả-rồi-reset thành một vòng quay mới.
	taskStallSoftCooldown = 2 * time.Minute
)

// taskStallState là bộ đếm cho MỘT tác vụ.
type taskStallState struct {
	fingerprint string
	since       time.Time
	lastSoftAt  time.Time
	softResets  int
	reported    bool
}

// stallFingerprint là "dấu vân tay tiến triển" của một tác vụ.
//
// Cố ý KHÔNG gồm SnapshotRevision: ảnh chụp của server thay đổi liên tục vì
// những nhân vật khác đang di chuyển, nên đưa nó vào thì mọi tác vụ đều trông
// như đang tiến triển và chốt này vô dụng. Đây chính là chỗ bộ đếm cũ đã hụt:
// phải đếm VÒNG LẶP X->X của bản thân tác vụ, không đếm nhịp của thế giới.
func stallFingerprint(state TaskRuntimeState) string {
	leases := ""
	for _, lease := range state.HeldLeases {
		leases += string(lease) + ","
	}
	return string(state.Status) + "|" + state.TriggerReason + "|" + state.BlockReason +
		"|" + state.PendingOperation + "|" + state.Receipt + "|" + state.Result +
		"|" + leases
}

// stallWatched cho biết một tác vụ có được TÍNH GIỜ hay không.
//
// Trả về false là "đang chờ đúng, đừng đụng vào". Danh sách này là phần an toàn
// của cả cơ chế, nên nó liệt kê tường minh những trạng thái ĐƯỢC tính thay vì
// loại trừ dần — thêm một trạng thái mới vào bảng TaskStatus sẽ mặc định KHÔNG
// bị chốt này chạm tới.
func (scheduler *TaskScheduler) stallWatched(definition TaskDefinition,
	state TaskRuntimeState, now time.Time) bool {

	// Đang xếp hàng sau một tác vụ KHÁC đang giữ lease mình cần: đó là trọng tài
	// làn hoạt động đúng như thiết kế, không phải treo.
	//
	// Bỏ sót điều kiện này là chốt chống treo tự biến thành máy churn: một tác vụ
	// ưu tiên thấp (TRADE_SHELL ở 440, FRIENDSHIP ở 450) có thể nằm READY hàng
	// chục phút chỉ vì làn ACTION luôn thuộc về người khác, và cứ bốn phút lại bị
	// nhả-reset một lần dù nó chẳng hỏng gì.
	if scheduler != nil {
		for _, kind := range state.RequiredLeases {
			if owner := scheduler.leases.Lease(kind).Owner; owner != "" && owner != state.TaskID {
				return false
			}
		}
	}
	return stallWatchedState(definition, state, now)
}

func stallWatchedState(definition TaskDefinition, state TaskRuntimeState, now time.Time) bool {
	// Đã xong vòng này hoặc không áp dụng: không có gì để tiến triển.
	switch state.Status {
	case TaskStatusDoneForPeriod, TaskStatusNotApplicable, TaskStatusFailedSafe:
		return false
	}
	// Đang chờ có hạn: hạn đó mới là thứ quyết định, không phải chốt này.
	if !state.NextEligibleAt.IsZero() && now.Before(state.NextEligibleAt) {
		return false
	}
	// Đã được watchdog gói-đang-bay trông. Hai bộ đếm cùng nhắm một tác vụ thì
	// bộ nào bắn trước cũng phá bối cảnh chẩn đoán của bộ kia.
	if definition.WatchdogTimeout > 0 && taskWatchdogWaitActive(state) {
		return false
	}
	// Một nhịp đánh thức đã được lên nòng, chỉ chờ tới lượt.
	if state.SnapshotWakePending {
		return false
	}
	switch state.Status {
	case TaskStatusReady, TaskStatusRunning, TaskStatusCooldown, TaskStatusFailedRetryable:
		// Bốn trạng thái này có chung một tính chất: NGƯỜI PHẢI HÀNH ĐỘNG LÀ CHÍNH
		// TÁC VỤ NÀY. Nó đứng im tức là vòng lặp của nó hỏng, và nhả lease rồi xếp
		// lại là việc có nghĩa.
		return true
	case TaskStatusWaitingReceipt, TaskStatusWaitingSnapshot:
		// Không có watchdog riêng thì chờ ở đây là chờ vô hạn thật.
		return definition.WatchdogTimeout <= 0
	default:
		// WAITING_DATA và WAITING_EXTERNAL nằm ở đây cùng với PARKED, và vì cùng
		// một lý do: cả ba đều là "đang chờ NGƯỜI KHÁC".
		//
		// Đặt hai trạng thái đó vào diện theo dõi là sai cả về chẩn đoán lẫn về hành
		// vi. Nhả lease của chính mình không làm ảnh chụp đội tới sớm hơn một nhịp,
		// cũng không làm đồng đội đăng nhập nhanh hơn; đổi lại, mỗi lần reset đều xoá
		// PendingOperation / WaitingSince / OperationFence của một nghi thức đang bay.
		//
		// Đo trên log phase13 (20:15–20:30, 150 nhân vật): 4.006 dòng
		// TASK_STALL_SOFT_RESET, trong đó phần áp đảo là các tác vụ đang chờ đúng hẹn:
		// CLAN_*/GUILD_* với block_reason=organization_peer_or_snapshot_pending
		// (114 lần cho MỖI tác vụ, mười mấy tác vụ), CLAIM_DAILY_ENERGY ở
		// waiting_daily_party_ready (216), và snapshot_unknown:TEAM (65–70 mỗi tác
		// vụ). Đi kèm là 244 dòng ORG_PLAN_INVALIDATED.
		return false
	}
}

// processStallBudget chặn số lần yêu cầu dựng lại phiên do treo, tính trên
// TOÀN TIẾN TRÌNH.
//
// Vì sao phải có: bão kết nối lại là một trong hai nguồn mất khung hình đã đo
// được của GameServer. Một lỗi hệ thống (server treo, cầu ops bão hoà) làm CẢ
// hạm đội treo cùng lúc, và nếu mỗi con tự quyết định đăng nhập lại thì chốt
// chống treo trở thành máy sinh sự cố thay vì máy sửa sự cố.
type processStallBudget struct {
	mu       sync.Mutex
	window   time.Time
	consumed int
}

const (
	stallBudgetWindow  = time.Minute
	stallBudgetPerMin  = 3
	stallBudgetInitial = 0
)

var globalStallBudget = &processStallBudget{consumed: stallBudgetInitial}

func (budget *processStallBudget) allow(now time.Time) bool {
	if budget == nil {
		return false
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.window.IsZero() || now.Sub(budget.window) >= stallBudgetWindow {
		budget.window = now
		budget.consumed = 0
	}
	if budget.consumed >= stallBudgetPerMin {
		return false
	}
	budget.consumed++
	return true
}

// SweepStalledTasks chạy chốt chống treo một nhịp. Người gọi là bộ lập lịch,
// ngay sau khi mọi trạng thái của nhịp này đã chốt.
func (scheduler *TaskScheduler) SweepStalledTasks(now time.Time) {
	if scheduler == nil || scheduler.graphErr != nil || now.IsZero() {
		return
	}
	if scheduler.stalls == nil {
		scheduler.stalls = make(map[TaskID]*taskStallState, len(scheduler.order))
	}

	anyProgress := false
	oldestWatched := time.Time{}
	oldestID := TaskID("")
	watchedCount := 0

	for _, id := range scheduler.order {
		registration := scheduler.registrations[id]
		state := scheduler.states[id]
		tracker := scheduler.stalls[id]
		if tracker == nil {
			tracker = &taskStallState{}
			scheduler.stalls[id] = tracker
		}

		if !scheduler.stallWatched(registration.Definition, state, now) {
			// Không theo dõi thì cũng không giữ lịch sử: lần sau vào diện theo dõi
			// phải bắt đầu đếm lại từ đầu.
			tracker.fingerprint = ""
			tracker.since = time.Time{}
			tracker.reported = false
			continue
		}

		fingerprint := stallFingerprint(state)
		if tracker.fingerprint != fingerprint || tracker.since.IsZero() {
			tracker.fingerprint = fingerprint
			tracker.since = now
			tracker.reported = false
			tracker.softResets = 0
			anyProgress = true
			continue
		}

		watchedCount++
		if oldestWatched.IsZero() || tracker.since.Before(oldestWatched) {
			oldestWatched = tracker.since
			oldestID = id
		}

		stalled := now.Sub(tracker.since)
		if stalled < taskStallSoftAfter {
			continue
		}

		if stalled >= taskStallHardAfter {
			scheduler.escalateStalledTask(id, registration, state, tracker, stalled, now)
			continue
		}

		if !tracker.lastSoftAt.IsZero() && now.Sub(tracker.lastSoftAt) < taskStallSoftCooldown {
			continue
		}
		scheduler.softResetStalledTask(id, registration, state, tracker, stalled, now)
	}

	if watchedCount == 0 || anyProgress || oldestID == "" {
		scheduler.stallSessionSince = time.Time{}
		return
	}
	// Mọi tác vụ đang được theo dõi đều đứng im. Đây mới là điều kiện của mức
	// nặng nhất — không phải "một tác vụ treo", mà "cả nhân vật đứng im".
	if scheduler.stallSessionSince.IsZero() {
		scheduler.stallSessionSince = oldestWatched
	}
	if now.Sub(scheduler.stallSessionSince) < taskStallSessionAfter {
		return
	}
	if !globalStallBudget.allow(now) {
		if scheduler.log != nil {
			scheduler.log.Event("TASK_STALL_SESSION_DEFERRED",
				"reason", "process_reconnect_budget_exhausted",
				"stalled_seconds", int(now.Sub(scheduler.stallSessionSince).Seconds()),
				"watched_tasks", watchedCount)
		}
		return
	}
	scheduler.stallSessionSince = now
	if scheduler.log != nil {
		scheduler.log.Event("TASK_STALL_SESSION_RECOVERY",
			"task_id", oldestID,
			"stalled_seconds", int(now.Sub(oldestWatched).Seconds()),
			"watched_tasks", watchedCount, "action", "session_rebuild")
	}
	if scheduler.fatalHandler != nil {
		// Mượn đúng đường leo thang đã có: fatalHandler dựng lại phiên từ ảnh
		// chụp đăng nhập mới. Không tự tay đụng vào socket ở đây.
		state := scheduler.callbackState(scheduler.states[oldestID])
		state.TriggerReason = "watchdog_session_recovery"
		scheduler.fatalHandler(oldestID, state)
	}
}

// softResetStalledTask là mức NHẸ: nhả lease của chính nó rồi xếp thử lại.
//
// Đây là toàn bộ "tái sinh luồng" mà phần lớn ca treo cần: bộ điều khiển phía
// sau tác vụ đang giữ một lease và chờ một thứ không bao giờ tới, còn mọi tác vụ
// khác thì bị chặn vì lease đó. Nhả ra là cả hàng chạy lại.
func (scheduler *TaskScheduler) softResetStalledTask(id TaskID, registration TaskRegistration,
	state TaskRuntimeState, tracker *taskStallState, stalled time.Duration, now time.Time) {

	previous := cloneTaskRuntimeState(state)
	// Bộ điều khiển có hàm phục hồi riêng thì hỏi nó trước — ĐỂ GHI LẠI, không để
	// thi hành. Nó biết lệnh đang bay của mình có thử lại được không, và đó là thông
	// tin chẩn đoán đáng giá.
	action := TaskRecoveryRetry
	detail := "stall_soft_reset"
	suggested := TaskRecoveryRetry
	if registration.Recover != nil {
		recovery, recovered := callTaskRecover(registration.Recover, TaskRecoveryContext{
			Now: now, State: scheduler.callbackState(state), Timeout: stalled,
		})
		if recovered {
			suggested = recovery.Action
			if recovery.Detail != "" {
				detail = recovery.Detail
			}
		}
	}
	// MỨC NHẸ KHÔNG BAO GIỜ DỰNG LẠI PHIÊN. Đây là chốt quan trọng nhất của cả tệp.
	//
	// Một hàm Recover trả về Reconnect đang trả lời câu hỏi "lệnh NÀY có thử lại tại
	// chỗ được không", chứ không phải "có nên vứt cả phiên không". Dựng lại phiên là
	// chi phí của CẢ HẠM ĐỘI: nó xoá sạch mọi hạn chờ đang giữ nhịp (BUY_MANTLE
	// về READY ngay lập tức và nhân vật đi Tiền Trang thêm một chuyến), nạp lại
	// onboarding, và cộng thêm một lượt đăng nhập vào đúng cái bão mà trần tài nguyên
	// đang chịu.
	//
	// Đo trên log phase13: 254 dòng BOT_SESSION_RECOVERY_REQUESTED, TẤT CẢ với
	// timeout_seconds=240 — tức đúng taskStallSoftAfter, không phải đường phiên
	// ở dưới. Trên tổng 433 lần LOGIN_OK của 150 nhân vật, 59% số lần đăng nhập
	// trong phiên là do chính chốt này sinh ra.
	//
	// Đường dựng lại phiên vẫn còn, ở SweepStalledTasks: nó đòi CẢ NHÂN VẬT đứng im
	// taskStallSessionAfter (20 phút) và còn bị chặn bởi ngân sách toàn tiến trình.
	// Đó mới là chỗ đúng của một quyết định ở tầm phiên.

	next := cloneTaskRuntimeState(state)
	scheduler.releaseOwner(id)
	next.PendingOperation = ""
	next.Receipt = ""
	next.OperationFence = TaskOperationFence{}
	next.RetryFence = TaskRetryFence{}
	next.SnapshotWakePending = false
	next.WaitingSince = time.Time{}
	next.RequiredLeases = cloneLeaseKinds(registration.Definition.RequiredLeases)
	next.BlockReason = detail
	next.Status = TaskStatusFailedRetryable
	next.TriggerReason = "stall_watchdog"
	next.Result = "stall_soft_reset"
	// Bậc thang theo số lần đã reset. Một tác vụ reset lần thứ năm thì lần thứ sáu
	// càng không cứu được nó; giãn ra để nó thôi chiếm nhịp của những tác vụ còn
	// chạy được, thay vì quay vòng đều đặn hai phút một lần cho tới hết phiên.
	next.NextEligibleAt = now.Add(defaultTaskRetryDelay(tracker.softResets+1, string(id)))
	scheduler.syncTaskLeases(&next)

	tracker.lastSoftAt = now
	tracker.softResets++
	tracker.fingerprint = stallFingerprint(next)
	tracker.since = now

	if scheduler.log != nil {
		scheduler.log.Event("TASK_STALL_SOFT_RESET",
			"task_id", id, "status", previous.Status,
			"trigger_reason", previous.TriggerReason,
			"block_reason", previous.BlockReason,
			"pending_operation", previous.PendingOperation,
			"lease_owner", taskLeaseSummary(previous),
			"stalled_seconds", int(stalled.Seconds()),
			"soft_resets", tracker.softResets,
			"recovery_action", action, "recovery_detail", detail,
			"controller_suggested", suggested)
	}
	scheduler.states[id] = cloneTaskRuntimeState(next)
	scheduler.notifyFatalTransition(previous, next)
}

// escalateStalledTask là mức NẶNG cho MỘT tác vụ: đóng nó lại an toàn.
//
// FAILED_SAFE chứ không phải reconnect: một tác vụ hỏng không phải lý do đủ để
// vứt cả phiên. taskDependencySatisfied KHÔNG coi FAILED_SAFE là thoả, nên các
// tác vụ phụ thuộc vào nó vẫn đỗ — đó là hành vi đúng, việc phía sau một bước
// hỏng thì không được chạy như thể bước đó đã xong.
func (scheduler *TaskScheduler) escalateStalledTask(id TaskID, registration TaskRegistration,
	state TaskRuntimeState, tracker *taskStallState, stalled time.Duration, now time.Time) {

	if tracker.reported {
		return
	}
	tracker.reported = true

	previous := cloneTaskRuntimeState(state)
	next := cloneTaskRuntimeState(state)
	scheduler.releaseOwner(id)
	next.Status = TaskStatusFailedSafe
	next.TriggerReason = "stall_watchdog"
	next.BlockReason = "no_progress_after_soft_reset"
	next.Result = "failed_safe"
	next.PendingOperation = ""
	next.Receipt = ""
	next.OperationFence = TaskOperationFence{}
	next.RetryFence = TaskRetryFence{}
	next.SnapshotWakePending = false
	next.WaitingSince = time.Time{}
	next.RequiredLeases = cloneLeaseKinds(registration.Definition.RequiredLeases)
	scheduler.syncTaskLeases(&next)

	if scheduler.log != nil {
		scheduler.log.Event("TASK_STALL_FAILED_SAFE",
			"task_id", id, "status", previous.Status,
			"trigger_reason", previous.TriggerReason,
			"block_reason", previous.BlockReason,
			"lease_owner", taskLeaseSummary(previous),
			"stalled_seconds", int(stalled.Seconds()),
			"soft_resets", tracker.softResets)
	}
	scheduler.states[id] = cloneTaskRuntimeState(next)
	scheduler.notifyFatalTransition(previous, next)
}

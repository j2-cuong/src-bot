package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	bhdPollInterval    = 500 * time.Millisecond
	bhdInspectInterval = 2 * time.Second
	bhdSendTimeout     = 8 * time.Second
	bhdRetryInterval   = 2 * time.Second
	// [FIX_BHD_LEADER_DEATH_REGROUP 2026-09-05] Thành viên thử lại cửa cuối
	// tầng theo nhịp 10 giây sau khi thấy leader đã chết, tránh spam di chuyển.
	bhdLeaderDeathRetryInterval = 10 * time.Second
	bhdWatchdog                 = 2 * time.Minute
	bhdArriveRadius             = 2 * mapdata.CellSize

	// [FIX_BHD_TK_GATE_OVERRIDE 2026-09-04] Đáy thời gian cho chốt "chờ Tống
	// Kim nhả" — Tống Kim kẹt pha CLOSING (vd nhận thưởng bị REWARD_BLOCKED
	// lặp vì túi đầy) không được giữ BHD đến hết cửa sổ: quá 5 phút thì BHD tự
	// đi tiếp, hai cầu lua chạy song song không xung đột làn nào.
	bhdTongKimGateOverride = 5 * time.Minute
	// [FIX_BHD_APPLY_HEARTBEAT 2026-09-04] Nhịp hỏi lại tối đa khi server giữ
	// ActionState=APPLY mà không chuyển pha — bản cũ trả WaitingExternal với
	// NextEligibleAt đã quá khứ nên lặp vô hạn không một gói nào.
	bhdApplyHeartbeat = 30 * time.Second
	// [FIX_BHD_TRANSFER_RACE 2026-09-07] Quãng chờ ảnh chụp map lắng lại sau một
	// chuyến chuyển map do NPC thực hiện. Gói đổi map về sau callback của chính
	// lệnh gây ra nó, nên mọi kết luận "đang ở ngoài" phải đợi hết quãng này.
	bhdTransferSettle = 10 * time.Second
	// [FIX_BHD_DEAD_HALL_REGROUP 2026-09-08] Trần đợi đồng đội ra khỏi tầng khi
	// mình đã chết và đang đứng ở đại điện. Một tầng Bạch Hổ Đường chạy vài
	// phút, nên 4 phút phủ được quãng còn lại của tầng đang dở mà vẫn kịp cửa
	// sổ boss võ lâm cao thủ lúc 22:30.
	bhdHallRegroupCeiling = 4 * time.Minute
)

// Bai Hu Tang has several native hall families.  The standard event admits
// six guilds, so the route is frozen per guild and split across halls 225 and
// 274; each hall then has an independent 50-player gate capacity.
type baiHuTangRoute struct {
	HallMap       int32
	Gate          uint8
	FirstFloorMap int32
	CityMap       int32
}

var bhdRoutes = [...]baiHuTangRoute{
	{HallMap: 225, Gate: 1, FirstFloorMap: 226, CityMap: 23},
	{HallMap: 225, Gate: 2, FirstFloorMap: 227, CityMap: 24},
	{HallMap: 225, Gate: 3, FirstFloorMap: 228, CityMap: 25},
	{HallMap: 274, Gate: 4, FirstFloorMap: 278, CityMap: 26},
	{HallMap: 274, Gate: 1, FirstFloorMap: 275, CityMap: 27},
	{HallMap: 274, Gate: 2, FirstFloorMap: 276, CityMap: 28},
}

var bhdTongRouteIndex = map[string]int{
	"ThiênMinh": 0,
	"HắcMinh":   1,
	"TrườngVân": 2,
	"XíchDiễm":  3,
	"VânMộng":   4,
	"BắcMạc":    5,
}

var bhdTaskIDs = [...]TaskID{
	TaskIDFutureBHDCreateTeam,
	TaskIDFutureBHDRegister,
	TaskIDFutureBHDFloor1,
	TaskIDFutureBHDFloor2,
	TaskIDFutureBHDFloor3,
	TaskIDFutureBHDExit,
}

var bhdCityGuards = map[int32]mapdata.Point{
	23: {X: 49984, Y: 101728},
	24: {X: 58816, Y: 108448},
	25: {X: 51168, Y: 103968},
	26: {X: 46560, Y: 102848},
	27: {X: 50816, Y: 99616},
	28: {X: 49600, Y: 103520},
	29: {X: 54080, Y: 124480},
}

var bhdGatePoints = map[uint8]mapdata.Point{
	1: {X: 54592, Y: 101376},
	2: {X: 52064, Y: 104320},
	3: {X: 49024, Y: 101440},
	4: {X: 51872, Y: 98560},
}

var bhdPatrolPoints = []mapdata.Point{
	{X: 50496, Y: 100672},
	{X: 48000, Y: 98048},
	{X: 54400, Y: 98048},
	{X: 54400, Y: 104000},
	{X: 48000, Y: 104000},
}

// baihutang_gs.lua spawn boss tại (1578,3146) cell, cũng là tâm đài để
// phase6 tiếp quản sau khi hoàn tất hai vòng quét.
var bhdPatrolCenter = mapdata.Point{X: 1578 * mapdata.CellSize, Y: 3146 * mapdata.CellSize}

var bhdCombatTemplates = map[uint16]bool{
	2660: true, 2661: true,
	2681: true, 2682: true,
	2685: true, 2686: true,
}

// bhdBossTemplates là BOSS đài của Bạch Hổ Đường, đủ CẢ BA BẬC
// (baihutang_def.lua:395-413 — ChuJi boss {2661,2682,2686}, GaoJi boss
// {2663,2684,2688}, Goldlen boss {3684,3686,3688}; quái lính của từng bậc là
// bộ liền trước đó). Boss chết server mới mở cửa lên tầng (baihutang_gs.lua
// CallBoss/OnDeath_Boss), nên trong tranh chấp mục tiêu, boss phải thắng
// quái lính: đánh lính cả ngày mà không ai chém boss thì cả PB đứng mãi một
// tầng. Quét cả ba bậc một lúc vô hại: world là theo map nên mỗi tầng chỉ có
// đúng bộ template của tầng đó.
var bhdBossTemplates = map[uint16]bool{
	2661: true, 2682: true, 2686: true, // ChuJi
	2663: true, 2684: true, 2688: true, // GaoJi
	3684: true, 3686: true, 3688: true, // Goldlen
}

// bhdBossTemplateIDs là các boss trên ở dạng danh sách để quét tuần tự.
var bhdBossTemplateIDs = []uint16{2661, 2682, 2686, 2663, 2684, 2688, 3684, 3686, 3688}

type BaiHuTangController struct {
	bot  *Bot
	send Sender

	window      gsactivity.Window
	callback    gsscript.BaiHuTangCallback
	callbackAt  time.Time
	hasReply    bool
	waiting     string
	waitingTask TaskID
	deadline    time.Time
	nextPoll    time.Time
	retryAt     time.Time
	travelling  bool
	// [FIX_BHD_TK_GATE_OVERRIDE 2026-09-04] Mốc lần đầu thấy chốt "chờ Tống
	// Kim nhả" trong lượt này + cờ đã ghi log vượt đáy một lần.
	tongKimGateObservedAt     time.Time
	tongKimGateOverrideLogged bool
	// [FIX_BHD_APPLY_HEARTBEAT 2026-09-04] Nhịp hỏi lại cuối cùng khi server
	// giữ ActionState=APPLY.
	applyRefreshAt time.Time
	// Admission rejection is terminal for this occurrence.  Keep it latched so
	// a later scheduler pass cannot retry REGISTER_HALL/ENTER_GATE, while the
	// exit task can still release a bot stranded inside a native BHD map.
	admissionRejected     bool
	admissionRejectReason string
	// [FIX_BHD_PROGRESS_EVENTS 2026-09-04] Mốc tiến độ ĐÃ GHI gần nhất. Xem
	// noteBaiHuTangProgress.
	progressFloor    uint8
	progressPhase    string
	progressExitOpen bool
	progressPlace    string
	progressKnown    bool
	// diedInRun latch lại việc CHÍNH NHÂN VẬT NÀY đã chết trong lượt Bạch Hổ
	// Đường đang sở hữu. Xem NoteSelfDeath.
	diedInRun bool
	// [FIX_BHD_TWO_SWEEPS 2026-09-05] Tiến độ tuần tra chỉ tiến khi đã tới
	// waypoint. Đổi điểm theo đồng hồ làm đội hình nhảy ngẫu nhiên và không
	// thể chứng minh đã quét đủ hai vòng.
	patrolMapID        int32
	patrolOccurrence   string
	patrolFloor        uint8
	patrolIndex        int
	patrolLaps         uint8
	patrolCenterReady  bool
	leaderDeathRetryAt time.Time
	leaderDeathLogged  bool
	// [FIX_LEADER_WAITS_FOR_TEAM 2026-09-08] Tiết chế dòng BHD_LEADER_WAITS_FOR_TEAM.
	leaderWaitLogged bool
	// [FIX_BHD_DEAD_HALL_REGROUP 2026-09-08] Mốc bắt đầu đợi đồng đội ra khỏi
	// tầng khi chính mình đã chết và đang đứng ở đại điện.
	hallRegroupSince time.Time
}

func NewBaiHuTangController(bot *Bot, send Sender) *BaiHuTangController {
	return &BaiHuTangController{bot: bot, send: send}
}

func (controller *BaiHuTangController) register() error {
	if controller == nil || controller.bot == nil || controller.bot.scheduler == nil ||
		!controller.bot.config.Phase7Enabled || !controller.bot.config.Phase7BHDEnabled {
		return nil
	}
	for _, id := range bhdTaskIDs {
		definition, ok := FutureTaskDefinition(id)
		if !ok {
			return fmt.Errorf("BHD task definition missing: %s", id)
		}
		definition.Dependencies = nil
		definition.RequiredActivityType = ActivityNone
		definition.EventConflictPolicy = EventConflictAllow
		definition.SafeZoneRequired = false
		definition.WatchdogTimeout = bhdWatchdog
		definition.Priority = bhdPriority(id)
		definition.RecheckInterval = time.Second
		definition.RecheckSnapshots = []SnapshotKind{SnapshotEvent}
		definition.RequiredSnapshots = []SnapshotKind{
			SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotEvent,
		}
		switch id {
		case TaskIDFutureBHDCreateTeam:
			definition.RequiredLeases = []LeaseKind{LeaseAction}
		case TaskIDFutureBHDFloor1, TaskIDFutureBHDFloor2, TaskIDFutureBHDFloor3:
			definition.RequiredLeases = []LeaseKind{LeaseAction, LeaseMovement}
		default:
			definition.RequiredLeases = []LeaseKind{LeaseAction, LeaseMovement}
		}
		id := id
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

func bhdPriority(id TaskID) int {
	switch id {
	case TaskIDFutureBHDExit:
		return 2350
	case TaskIDFutureBHDCreateTeam:
		return 2300
	case TaskIDFutureBHDRegister:
		return 2290
	case TaskIDFutureBHDFloor1:
		return 2100
	case TaskIDFutureBHDFloor2:
		return 2090
	case TaskIDFutureBHDFloor3:
		return 2080
	default:
		return 2000
	}
}

func (controller *BaiHuTangController) HandleScriptCallback(event gsscript.CallbackEvent,
	now time.Time) bool {
	if controller == nil {
		return false
	}
	callback, matched, err := gsscript.ParseBaiHuTangCallback(event)
	if !matched {
		return false
	}
	if err != nil {
		controller.event("BHD_CALLBACK_REJECTED", "error", err)
		return true
	}
	window, selected := controller.occurrenceWindow()
	if !selected || callback.Occurrence != window.OccurrenceID ||
		callback.ScheduleRevision != window.ScheduleRevision {
		controller.event("BHD_CALLBACK_IGNORED", "reason", "occurrence_mismatch",
			"callback_occurrence", callback.Occurrence)
		return true
	}
	if controller.hasReply && callback.Revision < controller.callback.Revision {
		return true
	}
	if controller.waiting != "" && callback.Action != controller.waiting {
		controller.event("BHD_CALLBACK_IGNORED", "reason", "action_mismatch",
			"waiting_action", controller.waiting, "callback_action", callback.Action)
		return true
	}
	controller.window = window
	controller.callback = callback
	controller.callbackAt = now
	controller.hasReply = true
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	controller.nextPoll = now.Add(bhdInspectInterval)
	if callback.Status == "SACRIFICED" {
		controller.diedInRun = true
		controller.bot.observePartyActivityLifecycle(now)
	}
	if callback.Status == "NOT_NEAR" || callback.Status == "WAIT_BOSS" ||
		baiHuTangTransferPendingReason(callback.Reason) {
		// [FIX_BHD_TRANSFER_RACE 2026-09-07] Chuyến chuyển map chưa quan sát
		// được là câu "chưa biết", nên phải HỎI LẠI theo nhịp chứ không chốt.
		controller.retryAt = now.Add(bhdRetryInterval)
	} else if callback.Action == "QUERY" && callback.Status == "WINDOW_CLOSED" {
		controller.retryAt = now.Add(bhdRetryInterval)
	} else {
		controller.retryAt = time.Time{}
	}
	controller.event("BHD_CALLBACK", "action", callback.Action, "status", callback.Status,
		"occurrence_id", callback.Occurrence, "run_id", callback.RunID,
		"epoch", callback.Epoch, "revision", callback.Revision, "phase", callback.Phase,
		"map_id", callback.MapID, "floor", callback.Floor, "gate", callback.Gate,
		"exit_open", callback.ExitOpen, "native_state", callback.ActionState,
		"reason", callback.Reason)
	if baiHuTangAdmissionRejected(callback) {
		controller.admissionRejected = true
		controller.admissionRejectReason = callback.Status + ":" + callback.Reason
		controller.bot.rejectActivityOccurrence(window, now,
			"server_"+callback.Status+":"+callback.Reason)
		return true
	}
	controller.observeCallback(callback, now)
	controller.noteBaiHuTangProgress()
	return true
}

func (controller *BaiHuTangController) observeCallback(callback gsscript.BaiHuTangCallback,
	now time.Time) {
	if controller == nil || controller.bot == nil || callback.RunID == "" || callback.Epoch == 0 {
		return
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
	default:
		return
	}
	binding := gsactivity.RunBinding{Activity: gsactivity.ActivityBachHoDuong,
		OccurrenceID: callback.Occurrence, RunID: callback.RunID, Epoch: callback.Epoch}
	_, accepted := controller.bot.ObservePhase7Evidence(gsactivity.Evidence{
		Kind: kind, Activity: gsactivity.ActivityBachHoDuong,
		OccurrenceID: callback.Occurrence, Binding: binding,
		Revision: callback.Revision, ObservedAt: now,
	}, now)
	if !accepted {
		controller.event("BHD_EVIDENCE_REJECTED", "kind", kind,
			"run_id", callback.RunID, "revision", callback.Revision)
	}
}

func (controller *BaiHuTangController) reconcile(id TaskID, context TaskContext) TaskEvaluation {
	if controller == nil || controller.bot == nil || controller.send == nil ||
		!controller.bot.config.Phase7BHDEnabled {
		return taskNotApplicable("bhd_disabled")
	}
	window, selected := controller.occurrenceWindow()
	if !selected {
		// A rejected admission may clear the director's candidate immediately.
		// Preserve the controller-owned window long enough to query RELEASED and
		// coach a role that is still standing in a BHD hall/floor.
		if controller.admissionRejected && controller.window.OccurrenceID != "" {
			window, selected = controller.window, true
		}
	}
	if !selected {
		return taskNotApplicable("bhd_occurrence_inactive")
	}
	if controller.hasReply && (controller.callback.Occurrence != window.OccurrenceID ||
		controller.callback.ScheduleRevision != window.ScheduleRevision) {
		controller.reset(window)
	}
	if !controller.ownsOccurrence() &&
		(id == TaskIDFutureBHDCreateTeam || id == TaskIDFutureBHDRegister) &&
		controller.bot.tongKim != nil {
		if reason := controller.bot.tongKim.BaiHuTangBlockReason(); reason != "" {
			// [FIX_BHD_TK_GATE_OVERRIDE 2026-09-04] Chốt chờ Tống Kim phải có
			// đáy: Tống Kim kẹt CLOSING (nhận thưởng REWARD_BLOCKED lặp vì túi
			// đầy, callback chậm) từng giữ BHD đến hết cửa sổ vì
			// WAITING_EXTERNAL không được stall watchdog tính giờ
			// (task_stall_watchdog.go:132-147). Quá 5 phút thì BHD tự đi tiếp.
			if controller.tongKimGateObservedAt.IsZero() {
				controller.tongKimGateObservedAt = context.Now
			}
			if context.Now.Sub(controller.tongKimGateObservedAt) < bhdTongKimGateOverride {
				return TaskEvaluation{Status: TaskStatusWaitingExternal,
					TriggerReason: "bhd_waiting_tong_kim_release", BlockReason: reason,
					NextEligibleAt: context.Now.Add(bhdPollInterval)}
			}
			if !controller.tongKimGateOverrideLogged {
				controller.tongKimGateOverrideLogged = true
				controller.event("BHD_TK_GATE_OVERRIDE", "reason", reason,
					"waited_seconds", int64(context.Now.Sub(controller.tongKimGateObservedAt).Seconds()))
			}
		} else {
			controller.tongKimGateObservedAt = time.Time{}
			controller.tongKimGateOverrideLogged = false
		}
	}
	if controller.sacrificed() && id != TaskIDFutureBHDExit && id != controller.waitingTask {
		return taskNotApplicable("bhd_sacrificed_terminal")
	}
	if id == TaskIDFutureBHDCreateTeam {
		return controller.reconcileTeam(window, context)
	}
	if controller.admissionRejected && id != TaskIDFutureBHDExit {
		return taskNotApplicable("bhd_admission_rejected:" + controller.admissionRejectReason)
	}
	if !controller.admissionRejected &&
		!controller.activityReady(window, context.Now) && !controller.ownsOccurrence() &&
		!controller.strandedInsideBaiHuTang(id) {
		// [FIX_BHD_STRANDED_EXIT 2026-09-07] Cổng readiness trả lời câu "có được
		// đi đánh không". Nhân vật đang đứng trong bản đồ sự kiện thì câu hỏi
		// đang cần là "làm sao ra", và readiness SKIPPED trả NOT_APPLICABLE cho
		// cả task thoát chính là cái đã giam nó lại — xem occurrenceWindow.
		serverNow, reason := controller.bot.authoritativeActivityServerNow(context.Now)
		if reason != "" {
			return taskWaitingData("bhd_" + reason)
		}
		readiness := controller.bot.refreshActivityReadiness(window, serverNow, context.Now)
		if readiness.Decision == activityReadinessPending {
			return taskWaitingData(readiness.Reason)
		}
		if readiness.Decision != activityReadinessReady {
			return taskNotApplicable("bhd_occurrence_skipped:" + readiness.Reason)
		}
	}
	if controller.waiting != "" {
		if id != controller.waitingTask {
			return taskParked("bhd_request_owned_by:" + string(controller.waitingTask))
		}
		if !controller.deadline.IsZero() && !context.Now.Before(controller.deadline) {
			controller.waiting, controller.waitingTask = "", ""
			controller.deadline = time.Time{}
			return controller.readyAction(window, "bhd_receipt_timeout_query", "QUERY")
		}
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "bhd_receipt_pending", BlockReason: controller.waiting,
			NextEligibleAt: minTime(context.Now.Add(bhdPollInterval), controller.deadline),
			PeriodKey:      window.OccurrenceID, PendingOperation: "bhd:" + controller.waiting,
			Receipt: controller.waiting}
	}
	if !controller.hasReply {
		if id == TaskIDFutureBHDRegister {
			return controller.readyAction(window, "bhd_query_required", "QUERY")
		}
		// [FIX_BHD_STRANDED_EXIT 2026-09-07] Task thoát cũng phải được hỏi.
		// Nhân vật còn sót trong bản đồ Bạch Hổ Đường sau một lượt vào game mới
		// KHÔNG có hồi đáp nào để mà dựa vào, và nhánh cũ đỗ nó lại vĩnh viễn ở
		// bhd_server_state_pending. Cầu Lua trả sẵn RELEASED /
		// stale_bai_hu_map_requires_coach cho đúng tình huống này.
		if id == TaskIDFutureBHDExit && controller.bot.world != nil &&
			baiHuTangMap(controller.bot.world.MapTemplateID()) {
			return controller.readyAction(window, "bhd_stranded_state_query", "QUERY")
		}
		return taskParked("bhd_server_state_pending")
	}
	if controller.partyRetreatRequested() {
		if id != TaskIDFutureBHDExit {
			return taskNotApplicable("bhd_party_retreat_owns_movement")
		}
		return controller.retreatEvaluation(window, context)
	}
	switch id {
	case TaskIDFutureBHDRegister:
		return controller.reconcileRegister(window, context)
	case TaskIDFutureBHDFloor1:
		return controller.reconcileFloor(window, context, 1)
	case TaskIDFutureBHDFloor2:
		return controller.reconcileFloor(window, context, 2)
	case TaskIDFutureBHDFloor3:
		return controller.reconcileFloor(window, context, 3)
	case TaskIDFutureBHDExit:
		return controller.reconcileExit(window, context)
	default:
		return taskNotApplicable("bhd_unknown_task")
	}
}

func (controller *BaiHuTangController) reconcileTeam(window gsactivity.Window,
	context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("bhd_team_snapshot_pending")
	}
	// Team assembly may run during the pre-event drain, but an immutable
	// SKIPPED_NOT_READY decision must stop all event-specific preparation.
	serverNow, reason := controller.bot.authoritativeActivityServerNow(context.Now)
	if reason == "" {
		readiness := controller.bot.refreshActivityReadiness(window, serverNow, context.Now)
		if readiness.Decision == activityReadinessSkipped {
			return taskNotApplicable("bhd_occurrence_skipped:" + readiness.Reason)
		}
	}
	if snapshot.Organization.Team.InTeam {
		return taskDone(window.OccurrenceID, "bhd_team_ready")
	}
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: "bhd_team_pending",
		PeriodKey: window.OccurrenceID, RequiredLeases: []LeaseKind{LeaseAction}}
}

func (controller *BaiHuTangController) reconcileRegister(window gsactivity.Window,
	context TaskContext) TaskEvaluation {
	if controller.admissionRejected {
		return taskNotApplicable("bhd_admission_rejected:" + controller.admissionRejectReason)
	}
	callback := controller.callback
	if callback.Floor > 0 && (callback.Phase == "ADMISSION" || callback.Phase == "ACTIVE") {
		return taskDone(window.OccurrenceID, "bhd_native_gate_joined")
	}
	if callback.Phase == "RELEASED" {
		// [FIX_BHD_TRANSFER_RACE 2026-09-07] Một GameServer chưa nạp bản Lua mới
		// vẫn trả RELEASED kèm guard_transfer_not_observed cho nhân vật ĐÃ vào
		// đại điện. Đó là câu "chưa biết", không phải "cửa đã đóng": hỏi lại
		// theo nhịp cho tới khi ảnh chụp map nói thật.
		if baiHuTangTransferPendingReason(callback.Reason) {
			if controller.nextPollDue(context.Now) {
				return controller.readyAction(window, "bhd_transfer_recheck", "QUERY")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "bhd_guard_transfer_pending", NextEligibleAt: controller.nextPoll,
				PeriodKey: window.OccurrenceID}
		}
		return taskNotApplicable("bhd_admission_closed:" + callback.Reason)
	}
	if callback.Status == "WINDOW_CLOSED" {
		if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "bhd_window_not_open",
				NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
		}
		return controller.readyAction(window, "bhd_window_recheck", "QUERY")
	}
	if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "bhd_register_backoff",
			NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
	}
	if controller.nextPollDue(context.Now) && callback.ActionState != "APPLY" {
		return controller.readyAction(window, "bhd_admission_state_refresh", "QUERY")
	}
	if callback.Phase == "SELECTED" {
		if !controller.bot.phase7ReserveReady() {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "bhd_pre_event_drain", BlockReason: "reserve_not_ready",
				NextEligibleAt: context.Now.Add(bhdPollInterval), PeriodKey: window.OccurrenceID}
		}
		if controller.atGuard(context.Snapshot) {
			return controller.readyAction(window, "bhd_hall_registration_required", "REGISTER_HALL")
		}
		return controller.readyAction(window, "bhd_guard_move_required", "MOVE_GUARD")
	}
	if callback.Phase == "ADMISSION" && baiHuTangHallMap(callback.MapID) {
		// [FIX_BHD_GATE_UNKNOWN 2026-09-04] Server chưa trả số cổng (Gate=0)
		// thì HỎI LẠI chứ đừng MOVE_GATE: step MOVE_GATE với Gate=0 trả
		// FailedSafe "bhd_gate_move_target_missing" (bhd_controller.go:797-802),
		// Register FAILED_SAFE làm Floor1→Exit parked vì dependency
		// (future_tasks.go:91-108) — bot nằm lại hall không task nào lái.
		if callback.Gate == 0 {
			if controller.nextPollDue(context.Now) {
				return controller.readyAction(window, "bhd_gate_unknown_refresh", "QUERY")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "bhd_gate_unknown", NextEligibleAt: controller.nextPoll,
				PeriodKey: window.OccurrenceID}
		}
		if controller.atGate(context.Snapshot, callback.MapID, callback.Gate) {
			return controller.readyAction(window, "bhd_gate_entry_required", "ENTER_GATE")
		}
		return controller.readyAction(window, "bhd_gate_move_required", "MOVE_GATE")
	}
	if controller.nextPollDue(context.Now) {
		// [FIX_BHD_APPLY_HEARTBEAT 2026-09-04] Server giữ ActionState=APPLY mà
		// pha chưa đổi thì vẫn phải hỏi lại có nhịp (30 giây/lần) — bản cũ
		// bỏ QUERY khi APPLY rồi trả WaitingExternal với NextEligibleAt đã quá
		// khứ, lặp vô hạn không một gói nào, stall watchdog không nhìn thấy.
		if callback.ActionState == "APPLY" {
			if controller.applyRefreshAt.IsZero() ||
				context.Now.Sub(controller.applyRefreshAt) >= bhdApplyHeartbeat {
				controller.applyRefreshAt = context.Now
				return controller.readyAction(window, "bhd_admission_apply_refresh", "QUERY")
			}
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason:  "bhd_admission_transition",
				NextEligibleAt: controller.applyRefreshAt.Add(bhdApplyHeartbeat),
				PeriodKey:      window.OccurrenceID}
		}
		return controller.readyAction(window, "bhd_register_state_refresh", "QUERY")
	}
	return TaskEvaluation{Status: TaskStatusWaitingExternal,
		TriggerReason: "bhd_admission_transition", NextEligibleAt: controller.nextPoll,
		PeriodKey: window.OccurrenceID}
}

func (controller *BaiHuTangController) reconcileFloor(window gsactivity.Window,
	context TaskContext, floor uint8) TaskEvaluation {
	callback := controller.callback
	if callback.Phase == "RELEASED" || callback.Status == "SACRIFICED" || callback.Floor > floor {
		return taskDone(window.OccurrenceID, fmt.Sprintf("bhd_floor_%d_complete", floor))
	}
	if callback.Floor != floor {
		return taskParked(fmt.Sprintf("bhd_floor_%d_not_owned", floor))
	}
	if callback.Phase == "CLOSING" {
		if controller.nextPollDue(context.Now) {
			return controller.readyAction(window, "bhd_closing_refresh", "QUERY")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "bhd_native_closing", NextEligibleAt: controller.nextPoll,
			PeriodKey: window.OccurrenceID}
	}
	if callback.Phase != "ACTIVE" {
		if controller.nextPollDue(context.Now) {
			return controller.readyAction(window, "bhd_floor_admission_refresh", "QUERY")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "bhd_waiting_fight_start", NextEligibleAt: controller.nextPoll,
			PeriodKey: window.OccurrenceID}
	}
	if controller.nextPollDue(context.Now) {
		return controller.readyAction(window, "bhd_floor_state_refresh", "QUERY")
	}
	if callback.ExitOpen {
		if controller.atFloorExit(context.Snapshot) {
			return controller.readyAction(window, "bhd_floor_advance_required", "ADVANCE")
		}
		return controller.readyAction(window, "bhd_floor_exit_move_required", "MOVE_EXIT")
	}
	if controller.combatVisible() {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason:  "bhd_phase6_combat_active",
			NextEligibleAt: context.Now.Add(bhdPollInterval), PeriodKey: window.OccurrenceID}
	}
	if controller.bot.shouldFollowLeader() {
		return taskNotApplicable("bhd_member_follows_leader")
	}
	return controller.readyAction(window, "bhd_guild_patrol_required", "MOVE_PATROL")
}

func (controller *BaiHuTangController) reconcileExit(window gsactivity.Window,
	context TaskContext) TaskEvaluation {
	callback := controller.callback
	if controller.admissionRejected {
		mapID := controller.bot.world.MapTemplateID()
		if !baiHuTangMap(mapID) {
			// [FIX_BHD_TRANSFER_RACE 2026-09-07] "Chưa thấy mình trong bản đồ
			// sự kiện" KHÁC "chắc chắn đang ở ngoài" khi vệ sĩ vừa đẩy đi.
			//
			// Bản cũ chốt DoneForPeriod ngay tại nhịp nhận REJECTED, mà nhịp đó
			// đi TRƯỚC gói đổi map: đo trên log 2026-09-07, callback REJECTED
			// lúc 21:52:19,203 còn WORLD_MAP_CHANGED map_id=225 lúc 21:52:19,506
			// — 303 ms sau. Chốt xong thì task thoát không chạy lại trong cả
			// lượt, nên nhân vật nằm lại đại điện tới hết phiên.
			if context.Now.Sub(controller.callbackAt) < bhdTransferSettle {
				return TaskEvaluation{Status: TaskStatusCooldown,
					TriggerReason:  "bhd_rejected_transfer_settling",
					NextEligibleAt: controller.callbackAt.Add(bhdTransferSettle),
					PeriodKey:      window.OccurrenceID}
			}
			return taskDone(window.OccurrenceID, "bhd_rejected_admission_outside")
		}
		if callback.Phase == "RELEASED" && baiHuTangHallMap(mapID) {
			if controller.atCoach(context.Snapshot, mapID) {
				return controller.readyAction(window, "bhd_rejected_coach_exit_required", "EXIT")
			}
			return controller.readyAction(window, "bhd_rejected_coach_move_required", "MOVE_COACH")
		}
		if controller.nextPollDue(context.Now) {
			return controller.readyAction(window, "bhd_rejected_release_refresh", "QUERY")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason:  "bhd_rejected_waiting_native_release",
			BlockReason:    controller.admissionRejectReason,
			NextEligibleAt: controller.nextPoll, PeriodKey: window.OccurrenceID}
	}
	if !baiHuTangMap(callback.MapID) &&
		(callback.Phase == "RELEASED" || callback.Status == "EXITED") {
		return taskDone(window.OccurrenceID, "bhd_native_coach_exit_confirmed")
	}
	if callback.Phase == "RELEASED" && baiHuTangMap(callback.MapID) &&
		!baiHuTangHallMap(callback.MapID) {
		if controller.nextPollDue(context.Now) {
			return controller.readyAction(window, "bhd_native_hall_release_refresh", "QUERY")
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "bhd_native_hall_release_pending", NextEligibleAt: controller.nextPoll,
			PeriodKey: window.OccurrenceID}
	}
	if baiHuTangHallMap(callback.MapID) && callback.Phase == "RELEASED" {
		if !controller.retryAt.IsZero() && context.Now.Before(controller.retryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "bhd_coach_backoff",
				NextEligibleAt: controller.retryAt, PeriodKey: window.OccurrenceID}
		}
		if controller.atCoach(context.Snapshot, callback.MapID) {
			return controller.readyAction(window, "bhd_coach_exit_required", "EXIT")
		}
		return controller.readyAction(window, "bhd_coach_move_required", "MOVE_COACH")
	}
	if callback.Phase == "CLOSING" || callback.ActionState == "REST" {
		if controller.nextPollDue(context.Now) {
			return controller.readyAction(window, "bhd_release_refresh", "QUERY")
		}
	}
	// [FIX_BHD_DEAD_HALL_REGROUP 2026-09-08] CHẾT LÀ RA ĐẠI ĐIỆN, KHÔNG PHẢI
	// ĐỨNG ĐÓ TỚI HẾT CỬA SỔ.
	//
	// Luật vận hành chốt 08/09: "trong bạch hổ đường chết bị bắn ra đại điện,
	// đại điện dùng xa phu đi đâu cũng được, đợi team ra hết rồi tự pt nhau đi
	// săn boss luôn, vì lúc đó cũng là 22h30 có boss cao thủ rồi".
	//
	// Đường cũ dừng ở đây: mọi nhánh thoát phía trên đều đòi
	// callback.Phase == "RELEASED", mà một nhân vật CHẾT GIỮA LƯỢT thì server
	// chưa RELEASED cả tổ đội — nên nó rơi xuống taskParked và nằm lại đại điện
	// cho tới khi cửa sổ đóng. Đúng lúc đó là cửa sổ boss võ lâm cao thủ.
	//
	// Nhánh này chỉ mở khi cả ba điều kiện cùng đúng: đã chết trong lượt
	// (sacrificed), đang đứng ở BẢN ĐỒ ĐẠI ĐIỆN, và không còn đồng đội nào kẹt
	// trong tầng. Chốt xong lượt thì activity director tự do nhận hoạt động kế
	// tiếp, còn xa phu ở đại điện là đường đi chung sẵn có.
	if controller.sacrificed() &&
		baiHuTangHallMap(controller.bot.world.MapTemplateID()) {
		if reason := controller.bhdHallRegroupWaitReason(context.Now); reason != "" {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "bhd_dead_hall_waiting_team", BlockReason: reason,
				NextEligibleAt: context.Now.Add(bhdPollInterval), PeriodKey: window.OccurrenceID}
		}
		controller.event("BHD_DEAD_HALL_TEAM_OUT", "floor", callback.Floor,
			"map_id", controller.bot.world.MapTemplateID(), "outbound", false)
		return taskDone(window.OccurrenceID, "bhd_dead_hall_team_regrouped")
	}
	return taskParked("bhd_release_not_ready")
}

// bhdHallRegroupWaitReason trả lý do còn phải đợi ở đại điện, rỗng khi cả đội đã
// ra khỏi tầng.
//
// Dùng Member.MapID chứ không dùng toạ độ — và đó là ĐÚNG NGUỒN chứ không phải
// cho gọn: S2C_TEAM_MEMBER_STATE (kprotocol.h:686) mang đúng
// nPlayerId/btOnline/btLevel/dwMapId, nên "đồng đội còn ở trong tầng không" là
// câu DUY NHẤT về vị trí đồng đội mà server trả lời được ở khoảng cách bất kỳ.
//
// Có trần: một đồng đội mất kết nối hoặc kẹt trong tầng không được giữ cả đội ở
// đại điện tới hết cửa sổ boss.
func (controller *BaiHuTangController) bhdHallRegroupWaitReason(now time.Time) string {
	bot := controller.bot
	if bot == nil || bot.team == nil {
		return ""
	}
	members := bot.team.Members()
	if len(members) <= 1 {
		return ""
	}
	selfPlayerID := bot.team.SelfPlayerID()
	inside := 0
	for _, member := range members {
		if member.PlayerID == 0 || member.PlayerID == selfPlayerID || !member.Online {
			continue
		}
		mapID := int32(member.MapID)
		if mapID != 0 && baiHuTangMap(mapID) && !baiHuTangHallMap(mapID) {
			inside++
		}
	}
	if inside == 0 {
		controller.hallRegroupSince = time.Time{}
		return ""
	}
	if controller.hallRegroupSince.IsZero() {
		controller.hallRegroupSince = now
	}
	if now.Sub(controller.hallRegroupSince) >= bhdHallRegroupCeiling {
		controller.hallRegroupSince = time.Time{}
		return ""
	}
	return "bhd_team_still_inside_floor"
}

func (controller *BaiHuTangController) step(id TaskID, context TaskStepContext) TaskStepResult {
	window, selected := controller.occurrenceWindow()
	if !selected && controller.admissionRejected && controller.window.OccurrenceID != "" {
		window, selected = controller.window, true
	}
	if !selected {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "bhd_occurrence_inactive"}
	}
	if id == TaskIDFutureBHDCreateTeam {
		if controller.bot.organizer != nil {
			controller.bot.organizer.RequestRallyPriority(true, context.Now)
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "bhd_team_requested", NextEligibleAt: context.Now.Add(2 * time.Second)}
	}
	if controller.admissionRejected && id != TaskIDFutureBHDExit {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "bhd_admission_rejected", BlockReason: controller.admissionRejectReason}
	}
	action := context.State.Result
	// [FLOW_BHD_PARTY_RETREAT 2026-09-09] Recheck ở biên gửi: tín hiệu
	// chết của PT có thể vừa đến sau Reconcile. Không phát lại báo danh/patrol.
	if controller.partyRetreatRequested() && id != TaskIDFutureBHDExit && action != "QUERY" {
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "bhd_party_retreat_owns_movement"}
	}
	if action == "EXIT" && !baiHuTangHallMap(controller.bot.world.MapTemplateID()) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "bhd_exit_requires_hall",
			NextEligibleAt: context.Now.Add(bhdPollInterval)}
	}
	switch action {
	case "QUERY", "REGISTER_HALL", "ENTER_GATE", "ADVANCE", "EXIT":
		return controller.sendAction(id, window, action, context.Now)
	case "MOVE_GUARD":
		return controller.moveGuard(context)
	case "MOVE_GATE":
		return controller.moveTo(context.Now, bhdGatePoints[controller.callback.Gate], "bhd_gate_move")
	case "MOVE_EXIT":
		return controller.moveTo(context.Now, mapdata.Point{X: 52000, Y: 99392}, "bhd_floor_exit_move")
	case "MOVE_COACH":
		return controller.moveTo(context.Now, mapdata.Point{X: 51520, Y: 101600}, "bhd_coach_move")
	case "MOVE_PATROL":
		if controller.bot.shouldFollowLeader() {
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "bhd_member_follows_leader"}
		}
		return controller.movePatrol(context)
	default:
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "bhd_reconcile_required", NextEligibleAt: context.Now.Add(bhdPollInterval)}
	}
}

func (controller *BaiHuTangController) sendAction(id TaskID, window gsactivity.Window,
	action string, now time.Time) TaskStepResult {
	var packet []byte
	var err error
	switch action {
	case "QUERY":
		packet, err = gsscript.BuildBaiHuTangQuery(window.OccurrenceID, window.ScheduleRevision)
	case "REGISTER_HALL":
		packet, err = gsscript.BuildBaiHuTangRegisterHall(window.OccurrenceID, window.ScheduleRevision)
	case "ENTER_GATE":
		packet, err = gsscript.BuildBaiHuTangEnterGate(window.OccurrenceID, window.ScheduleRevision)
	case "ADVANCE":
		packet, err = gsscript.BuildBaiHuTangAdvance(window.OccurrenceID, window.ScheduleRevision)
	case "EXIT":
		packet, err = gsscript.BuildBaiHuTangExit(window.OccurrenceID, window.ScheduleRevision)
	}
	if err != nil {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: "bhd_packet_invalid", BlockReason: err.Error()}
	}
	if err := controller.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason: "bhd_send_throttled", NextEligibleAt: now.Add(bhdRetryInterval)}
		}
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "bhd_send_failed", BlockReason: err.Error(),
			NextEligibleAt: now.Add(bhdRetryInterval)}
	}
	controller.window = window
	controller.waiting = action
	controller.waitingTask = id
	controller.deadline = now.Add(bhdSendTimeout)
	controller.event("BHD_REQUEST_SENT", "action", action,
		"occurrence_id", window.OccurrenceID,
		"schedule_revision", window.ScheduleRevision, "outbound", true)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "bhd_request_sent", NextEligibleAt: now.Add(bhdPollInterval),
		PeriodKey: window.OccurrenceID, PendingOperation: "bhd:" + action, Receipt: action}
}

func (controller *BaiHuTangController) moveGuard(context TaskStepContext) TaskStepResult {
	mapID, point := controller.preferredGuard()
	if controller.bot.world.MapTemplateID() != mapID {
		controller.travelling = true
		controller.bot.traveler.TickTo(context.Now, mapID)
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "bhd_guard_travel", NextEligibleAt: context.Now.Add(bhdPollInterval),
			PendingOperation: "bhd_guard_travel", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if controller.travelling {
		controller.bot.traveler.Reset(context.Now, "bhd_guard_map_reached")
		controller.travelling = false
	}
	return controller.moveTo(context.Now, point, "bhd_guard_move")
}

func (controller *BaiHuTangController) movePatrol(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData,
			TriggerReason: "bhd_patrol_snapshot_pending"}
	}
	target := controller.patrolTarget(snapshot, context.Now)
	if target.X == 0 || target.Y == 0 {
		if controller.patrolCenterReady {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "bhd_center_hold_after_two_sweeps",
				NextEligibleAt: context.Now.Add(bhdPollInterval), Result: "center_ready"}
		}
		if controller.bot.mover != nil && controller.bot.mover.Busy() {
			controller.bot.mover.Stop(context.Now, "bhd_member_hold_for_leader")
		}
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason:  "bhd_member_hold_for_leader",
			NextEligibleAt: context.Now.Add(bhdPollInterval), Result: "hold_and_fight"}
	}
	return controller.moveTo(context.Now, target, "bhd_guild_patrol")
}

func (controller *BaiHuTangController) patrolTarget(snapshot ServerSnapshot, now time.Time) mapdata.Point {
	self, selfKnown := controller.bot.world.Self()
	if snapshot.Organization.Team.InTeam && snapshot.Organization.Team.LeaderID != 0 &&
		(!selfKnown || self.PlayerID != snapshot.Organization.Team.LeaderID) {
		if leader, known := controller.bot.world.EntityByPlayerID(snapshot.Organization.Team.LeaderID); known {
			leaderDead := leader.Dead || leader.Reviving || leader.HasVitals && leader.CurrentLife <= 0
			if leaderDead {
				if !controller.leaderDeathLogged {
					controller.leaderDeathLogged = true
					controller.event("BHD_LEADER_DEATH_REGROUP", "floor", controller.callback.Floor,
						"retry_seconds", int(bhdLeaderDeathRetryInterval/time.Second), "outbound", false)
				}
				if !controller.leaderDeathRetryAt.IsZero() && now.Before(controller.leaderDeathRetryAt) {
					return mapdata.Point{}
				}
				controller.leaderDeathRetryAt = now.Add(bhdLeaderDeathRetryInterval)
				// MOVE_EXIT là cửa cuối tầng đã dùng bởi FSM BHD; khi ExitOpen,
				// reconcileFloor sẽ chuyển sang ADVANCE thay vì tiếp tục quét.
				return mapdata.Point{X: 52000, Y: 99392}
			}
			controller.leaderDeathRetryAt = time.Time{}
			controller.leaderDeathLogged = false
			if !leader.Dead && !leader.Reviving && (!leader.HasVitals || leader.CurrentLife > 0) {
				forwardX, forwardY := float64(leader.DeltaX), float64(leader.DeltaY)
				if forwardX == 0 && forwardY == 0 {
					if anchor, found := selectGuildFormationLeader(controller.tongName(),
						controller.bot.world.MapTemplateID(), now); found {
						forwardX = float64(anchor.position.X - leader.Position.X)
						forwardY = float64(anchor.position.Y - leader.Position.Y)
					}
				}
				if forwardX == 0 && forwardY == 0 {
					forwardX = float64(leader.Position.X - self.Position.X)
					forwardY = float64(leader.Position.Y - self.Position.Y)
				}
				point := partyFormationPoint(
					mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}, forwardX, forwardY,
					controller.bot.config.TeamPosition, controller.bot.config.FollowDistance,
					controller.bot.config.FollowSpacing,
					snapshot.Character.Faction == formationTankerFaction)
				if controller.bot.follower != nil {
					point = controller.bot.follower.formationPointAtDistance(
						mapdata.Point{X: self.Position.X, Y: self.Position.Y},
						mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
						mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)},
						mapdata.Point{X: int32(forwardX), Y: int32(forwardY)},
						leader.Moving(), controller.bot.config.FollowDistance,
						snapshot.Character.Faction)
				}
				return point
			}
		}
		return mapdata.Point{}
	}
	// [FIX_LEADER_WAITS_FOR_TEAM 2026-09-08] Từ đây trở xuống là đường của ĐỘI
	// TRƯỞNG/anchor (thành viên đã early-return ở nhánh bám đội hình trên).
	//
	// Bạch Hổ Đường CẤM Càn Khôn Phù, mà client không có nguồn toạ độ đồng đội
	// nào ngoài world sync, nên đội trưởng chạy khỏi tầm đồng bộ là thành viên
	// mất dấu hẳn. Luật vận hành chốt 08/09: đội trưởng dừng chờ để cả PT luôn
	// trong tầm. Trả điểm rỗng = "đứng lại, vẫn đánh" — đúng nhánh
	// bhd_member_hold_for_leader đã có ở movePatrol.
	//
	// Xem party_follow_wait.go và task/LUAT-BAM-DOI-2026-09-08.md.
	if reason := controller.bot.partyLeaderWaitForTeamReason(now); reason != "" {
		if !controller.leaderWaitLogged {
			controller.leaderWaitLogged = true
			controller.event("BHD_LEADER_WAITS_FOR_TEAM", "reason", reason,
				"floor", controller.callback.Floor, "outbound", false)
		}
		return mapdata.Point{}
	}
	controller.leaderWaitLogged = false
	if controller.patrolMapID != controller.bot.world.MapTemplateID() ||
		controller.patrolOccurrence != controller.window.OccurrenceID ||
		controller.patrolFloor != controller.callback.Floor {
		controller.patrolMapID = controller.bot.world.MapTemplateID()
		controller.patrolOccurrence = controller.window.OccurrenceID
		controller.patrolFloor = controller.callback.Floor
		controller.patrolIndex = 0
		controller.patrolLaps = 0
		controller.patrolCenterReady = false
		controller.event("BHD_PATROL_RESET", "map_id", controller.patrolMapID,
			"floor", controller.patrolFloor, "occurrence_id", controller.patrolOccurrence,
			"reason", "map_or_floor_changed", "outbound", false)
	}
	if controller.patrolCenterReady {
		return mapdata.Point{}
	}
	if controller.patrolIndex == -1 {
		if selfKnown && bhdNear(self.Position, bhdPatrolCenter) {
			controller.patrolCenterReady = true
			controller.event("BHD_PATROL_CENTER_REACHED", "map_id", controller.patrolMapID,
				"floor", controller.patrolFloor, "laps", controller.patrolLaps,
				"outbound", false)
			return mapdata.Point{}
		}
		return bhdPatrolCenter
	}
	// [FIX_BHD_BOSS_HUNT 2026-09-03] CLEAR NGƯỜI XONG THÌ ĐI TIÊU DIỆT BOSS
	// TẦNG, không quay vòng 5 điểm tuần tra nữa. Đường này CHỈ chạy tới với
	// leader/anchor (follower đã early-return ở trên bám theo đội hình), nên
	// cả PT đi cùng nhau lên đài: bot nhìn thấy boss (template
	// 2661/2682/2686 — baihutang_def.lua:395-396) còn sống thì nhắm thẳng vị
	// trí boss, để bước kế tiếp phase6 ra đòn với đúng bậc ưu tiên boss đã
	// đặt trong phase6TargetingInput. Boss chết server mới mở cửa lên tầng
	// (baihutang_gs.lua CallBoss/OnDeath_Boss), nên "đi tìm boss" chính là
	// điều kiện tiên quyết của việc qua tầng.
	// [FIX_BHD_TWO_SWEEPS 2026-09-05] Boss chỉ được săn sau khi leader hoàn tất
	// đủ hai vòng quét của tầng. Trước đây nhánh này đứng trước patrol nên boss
	// vừa spawn là cả PT bỏ qua yêu cầu quét hai vòng.
	if controller.patrolLaps >= 2 {
		if bossPoint, found := controller.floorBossHuntTarget(); found {
			return bossPoint
		}
	}
	if len(bhdPatrolPoints) == 0 {
		return mapdata.Point{}
	}
	if selfKnown && bhdNear(self.Position, bhdPatrolPoints[controller.patrolIndex]) {
		controller.patrolIndex++
		if controller.patrolIndex >= len(bhdPatrolPoints) {
			controller.patrolIndex = 0
			controller.patrolLaps++
			controller.event("BHD_PATROL_LAP", "map_id", controller.patrolMapID,
				"floor", controller.patrolFloor, "laps", controller.patrolLaps,
				"required_laps", 2, "outbound", false)
			if controller.patrolLaps >= 2 {
				// Bosses are spawned at this central platform; phase6 owns the
				// actual NPC/player attack once the leader reaches it.
				controller.patrolIndex = -1
				return bhdPatrolCenter
			}
		}
	}
	target := bhdPatrolPoints[controller.patrolIndex]
	if !selfKnown || self.PlayerID == 0 {
		return target
	}
	headingX, headingY := float64(self.DeltaX), float64(self.DeltaY)
	if headingX == 0 && headingY == 0 {
		headingX = float64(target.X - self.Position.X)
		headingY = float64(target.Y - self.Position.Y)
	}
	observeGuildFormationLeader(controller.tongName(), guildFormationObservation{
		teamNumber: controller.bot.config.TeamNumber,
		playerID:   self.PlayerID, mapID: controller.bot.world.MapTemplateID(),
		position: mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		headingX: headingX, headingY: headingY, observedAt: now,
	}, !self.Dead && !self.Reviving && (!self.HasVitals || self.CurrentLife > 0))
	anchor, found := selectGuildFormationLeader(controller.tongName(),
		controller.bot.world.MapTemplateID(), now)
	if found && anchor.playerID != self.PlayerID {
		teamNumber := controller.bot.config.TeamNumber
		if teamNumber == 0 {
			teamNumber = 1
		}
		slot := byte((teamNumber-1)%formationTeamSize + 1)
		row := float64((teamNumber - 1) / formationTeamSize)
		distance := max(controller.bot.config.FollowDistance*2,
			float64(mapdata.CellSize*6)) + row*controller.bot.config.FollowSpacing
		spacing := max(controller.bot.config.FollowSpacing*2,
			float64(mapdata.CellSize*4))
		return partyFormationPoint(anchor.position, anchor.headingX, anchor.headingY,
			slot, distance, spacing, false)
	}
	return target
}

// floorBossHuntTarget trả về vị trí con boss đài còn sống trên tầng hiện tại.
//
// Quét đúng ba template boss của Bạch Hổ Đường trên world hiện tại (world là
// theo map nên không nhầm sang tầng khác); không thấy boss nào nghĩa là boss
// đã chết hoặc chưa spawn — trả false để tuần tra chạy như cũ. Chỉ ĐỌC world,
// không gửi gói nào: việc tiếp cận boss là di chuyển, việc ra đòn là việc của
// phase6 với đúng cổng tầm và hồi chiêu.
func (controller *BaiHuTangController) floorBossHuntTarget() (mapdata.Point, bool) {
	if controller == nil || controller.bot == nil || controller.bot.world == nil {
		return mapdata.Point{}, false
	}
	self, selfKnown := controller.bot.world.Self()
	if !selfKnown {
		return mapdata.Point{}, false
	}
	best := mapdata.Point{}
	bestDistance := float64(0)
	found := false
	for _, template := range bhdBossTemplateIDs {
		boss, known := controller.bot.world.NearestByTemplate(template,
			gsworld.Position{X: self.Position.X, Y: self.Position.Y})
		if !known || boss.Dead || boss.Reviving {
			continue
		}
		deltaX := float64(boss.Position.X - self.Position.X)
		deltaY := float64(boss.Position.Y - self.Position.Y)
		distance := deltaX*deltaX + deltaY*deltaY
		if !found || distance < bestDistance {
			best = mapdata.Point{X: boss.Position.X, Y: boss.Position.Y}
			bestDistance = distance
			found = true
		}
	}
	return best, found
}

func (controller *BaiHuTangController) tongName() string {
	if controller == nil || controller.bot == nil || controller.bot.organizer == nil ||
		controller.bot.organizer.coordinator == nil ||
		controller.bot.organizer.coordinator.Catalog() == nil {
		return ""
	}
	role, ok := controller.bot.organizer.coordinator.Catalog().Role(controller.bot.role)
	if !ok {
		return ""
	}
	return role.TongName
}

func (controller *BaiHuTangController) moveTo(now time.Time, target mapdata.Point,
	reason string) TaskStepResult {
	if target.X == 0 || target.Y == 0 {
		return TaskStepResult{Status: TaskStatusFailedSafe,
			TriggerReason: reason + "_target_missing"}
	}
	if goal, known := controller.bot.mover.Goal(); known && controller.bot.mover.Busy() &&
		mapdata.Distance(goal, target) > 2*mapdata.CellSize {
		controller.bot.mover.Stop(now, reason+"_retarget")
	}
	if controller.bot.mover.Busy() {
		controller.bot.mover.Tick(now)
	} else {
		controller.bot.mover.GoToExactCell(now, target, true)
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: reason, NextEligibleAt: now.Add(bhdPollInterval),
		PendingOperation: reason, RetainLeases: []LeaseKind{LeaseMovement}}
}

func (controller *BaiHuTangController) preferredGuard() (int32, mapdata.Point) {
	mapID := int32(29)
	if route, ok := controller.route(); ok {
		mapID = route.CityMap
	}
	return mapID, bhdCityGuards[mapID]
}

func (controller *BaiHuTangController) route() (baiHuTangRoute, bool) {
	if controller == nil || controller.bot == nil {
		return baiHuTangRoute{}, false
	}
	if controller.bot.organizer != nil && controller.bot.organizer.coordinator != nil &&
		controller.bot.organizer.coordinator.Catalog() != nil {
		if role, ok := controller.bot.organizer.coordinator.Catalog().Role(controller.bot.role); ok {
			for tongName, index := range bhdTongRouteIndex {
				if strings.EqualFold(tongName, role.TongName) {
					return bhdRoutes[index], true
				}
			}
		}
	}
	// The server bridge uses the same deterministic fallback for a roster row
	// whose catalog name has not synchronized yet.
	if controller.bot.world != nil {
		if self, known := controller.bot.world.Self(); known && self.TongID != 0 {
			index := int((self.TongID - 1) % uint32(len(bhdRoutes)))
			return bhdRoutes[index], true
		}
	}
	return baiHuTangRoute{}, false
}

func (controller *BaiHuTangController) atGuard(snapshot TaskSnapshotView) bool {
	server, ok := taskServerSnapshot(snapshot)
	if !ok || !server.Character.PositionKnown {
		return false
	}
	mapID, point := controller.preferredGuard()
	return controller.bot.world.MapTemplateID() == mapID && bhdNear(server.Character.Position, point)
}

func (controller *BaiHuTangController) atGate(snapshot TaskSnapshotView, hallMap int32,
	gate uint8) bool {
	server, ok := taskServerSnapshot(snapshot)
	point, found := bhdGatePoints[gate]
	return ok && found && server.Character.PositionKnown &&
		baiHuTangHallMap(hallMap) && controller.bot.world.MapTemplateID() == hallMap &&
		bhdNear(server.Character.Position, point)
}

func (controller *BaiHuTangController) atFloorExit(snapshot TaskSnapshotView) bool {
	server, ok := taskServerSnapshot(snapshot)
	return ok && server.Character.PositionKnown &&
		bhdNear(server.Character.Position, mapdata.Point{X: 52000, Y: 99392})
}

func (controller *BaiHuTangController) atCoach(snapshot TaskSnapshotView, hallMap int32) bool {
	server, ok := taskServerSnapshot(snapshot)
	return ok && server.Character.PositionKnown &&
		baiHuTangHallMap(hallMap) && controller.bot.world.MapTemplateID() == hallMap &&
		bhdNear(server.Character.Position, mapdata.Point{X: 51520, Y: 101600})
}

func bhdNear(position gsworld.Position, point mapdata.Point) bool {
	return phase6DistanceSquared(position, gsworld.Position{X: point.X, Y: point.Y}) <=
		uint64(bhdArriveRadius*bhdArriveRadius)
}

func (controller *BaiHuTangController) combatVisible() bool {
	if controller == nil || controller.bot == nil || controller.bot.snapshots == nil {
		return false
	}
	now := time.Now()
	snapshot := controller.bot.snapshots.Capture(controller.bot, now, controller.bot.generation)
	plan, status, _ := controller.bot.phase6EngagementIntent(snapshot, now)
	return status == TaskStatusReady && plan.Target.ID != 0
}
func (controller *BaiHuTangController) strandedInsideBaiHuTang(id TaskID) bool {
	return id == TaskIDFutureBHDExit && controller != nil && controller.bot != nil &&
		controller.bot.world != nil && baiHuTangMap(controller.bot.world.MapTemplateID())
}

func (controller *BaiHuTangController) nextPollDue(now time.Time) bool {
	return controller.nextPoll.IsZero() || !now.Before(controller.nextPoll)
}

func (controller *BaiHuTangController) activityReady(window gsactivity.Window, now time.Time) bool {
	return controller != nil && controller.bot != nil &&
		controller.bot.activityOccurrenceAccepted(window) &&
		(window.ReserveAt.IsZero() || !now.Before(window.ReserveAt))
}

func (controller *BaiHuTangController) ownsOccurrence() bool {
	if controller == nil || !controller.hasReply {
		return false
	}
	switch controller.callback.Phase {
	case "ADMISSION", "ACTIVE", "CLOSING", "RELEASED":
		return true
	default:
		return false
	}
}

// ownsActiveOccurrence is the PK/transport ownership view. RELEASED remains
// part of ownsOccurrence so the controller can reconcile the native coach/exit,
// but it must not keep ordinary PK transport fenced after the role is outside.
func (controller *BaiHuTangController) ownsActiveOccurrence() bool {
	if controller == nil || !controller.hasReply {
		return false
	}
	switch controller.callback.Phase {
	case "ADMISSION", "ACTIVE", "CLOSING":
		return true
	default:
		return false
	}
}

// baiHuTangAdmissionRejected chỉ coi REJECTED là chung cuộc.
//
// [FIX_BHD_REJECT_SOFTEN 2026-09-04] Bản cũ latch chung cuộc cho cả
// NOT_READY/WINDOW_CLOSED trên REGISTER_HALL/ENTER_GATE — nhưng đó là hai mã
// TẠM THỜI: NOT_READY trả khi server chưa mở cửa sổ trong một nhịp dò,
// WINDOW_CLOSED trả khi QUERY chạm mép cửa sổ. Latch chúng là bỏ trắng lượt
// của bot (ledger SKIPPED giữ tới hết occurrence) dù cửa sổ còn dài. Server tự
// chặn khi cửa sổ thật sự đóng (Phase → RELEASED, reconcileRegister:280-282),
// nên các mã tạm về đúng nhịp retry 2 s của riêng nó là đủ.
//
// [FIX_BHD_TRANSFER_RACE 2026-09-07] Trừ ra các lý do thuộc về CHUYẾN CHUYỂN MAP
// chưa quan sát được. Cầu Lua bản cũ phán "vào đại điện chưa" bằng pPlayer.nMapId
// đọc NGAY sau baihutangchuansong:OnTrans, mà engine dời nhân vật ở nhịp sau —
// nên 54/54 lượt REGISTER_HALL đêm 2026-09-07 nhận REJECTED
// guard_transfer_not_observed trong khi WORLD_MAP_CHANGED map_id=225 "Đại điện"
// xuất hiện 0,3 giây sau đó cho đúng các nhân vật ấy. Latch chung cuộc ở đây là
// bỏ trắng lượt của cả hạm đội vì một phép đo sai nhịp: 0 lượt ENTER_GATE, tức
// không ai chọn được cổng đông/tây/nam/bắc.
//
// Cầu Lua đã sửa để không phán vội (xem Lua.md), nhưng cổng này vẫn phải chừa:
// một GameServer chưa nạp bản Lua mới không được quyền khoá cả hạm đội.
func baiHuTangAdmissionRejected(callback gsscript.BaiHuTangCallback) bool {
	if callback.Status != "REJECTED" {
		return false
	}
	if callback.Action != "REGISTER_HALL" && callback.Action != "ENTER_GATE" {
		return false
	}
	return !baiHuTangTransferPendingReason(callback.Reason)
}

// baiHuTangTransferPendingReason nhận diện các lý do "chưa kết luận được", tức
// phải HỎI LẠI chứ không phải chốt lượt.
func baiHuTangTransferPendingReason(reason string) bool {
	switch reason {
	case "guard_transfer_not_observed", "native_guard_transfer_pending":
		return true
	default:
		return false
	}
}

func (controller *BaiHuTangController) sacrificed() bool {
	if controller == nil {
		return false
	}
	return controller.diedInRun ||
		controller.hasReply && controller.callback.Status == "SACRIFICED"
}

// NoteSelfDeath chốt lượt Bạch Hổ Đường lại ngay khi nhân vật chết.
//
// Chết trong Bạch Hổ Đường là VĂNG RA NGOÀI và không báo danh lại được — đó là
// luật của hoạt động, không phải một trục trặc để thử lại. Chờ callback
// SACRIFICED của server mới kết luận thì nhân vật còn treo ở lượt đó thêm một
// quãng, mà quãng ấy rơi đúng vào cửa sổ báo danh Tống Kim: Bạch Hổ Đường và
// Tống Kim tranh nhau qua BaiHuTangBlockReason, nên một cái xác chưa được kết
// luận sẽ giữ chỗ và chặn luôn việc báo danh.
//
// Chốt tại chỗ nên nhân vật về thành (xem requestSelfRevive) rồi rảnh ngay để
// chuẩn bị báo danh Tống Kim. Task thoát vẫn chạy được vì mọi nhánh chặn đều
// chừa TaskIDFutureBHDExit.
func (controller *BaiHuTangController) NoteSelfDeath() {
	if controller == nil || controller.diedInRun || controller.bot == nil || controller.bot.world == nil ||
		!baiHuTangMap(controller.bot.world.MapTemplateID()) || !controller.ownsActiveOccurrence() {
		return
	}
	controller.diedInRun = true
	controller.bot.observePartyActivityLifecycle(time.Now())
	if controller.bot != nil && controller.bot.log != nil {
		controller.bot.log.Event("BHD_SELF_DEATH_TERMINAL",
			"occurrence_id", controller.window.OccurrenceID,
			"reason", "death_ejects_from_bai_ho_duong", "outbound", false)
	}
}

func (controller *BaiHuTangController) occurrenceWindow() (gsactivity.Window, bool) {
	if controller == nil || controller.bot == nil {
		return gsactivity.Window{}, false
	}
	if window, selected := controller.bot.selectedActivityWindow(gsactivity.ActivityBachHoDuong); selected {
		return window, true
	}
	if controller.hasReply && controller.window.Activity == gsactivity.ActivityBachHoDuong &&
		controller.window.OccurrenceID == controller.callback.Occurrence &&
		controller.window.ScheduleRevision == controller.callback.ScheduleRevision &&
		controller.ownsOccurrence() {
		return controller.window, true
	}
	// [FIX_BHD_STRANDED_EXIT 2026-09-07] Đáy cuối: nhân vật đang ĐỨNG TRONG bản
	// đồ Bạch Hổ Đường thì luôn có cửa sổ để mà đi xa phu ra.
	//
	// Vì sao cần: hai đường trên đều hỏi "lượt này còn là của tôi không". Khi
	// lượt bị đánh dấu bỏ qua (readiness SKIPPED, ví dụ vì server từ chối báo
	// danh) thì director xoá candidate, và một lượt vào game mới sau bàn giao
	// GameServer khôi phục đúng quyết định đó từ sổ chung — controller mới không
	// có hasReply, không có window, nên MỌI task Bạch Hổ Đường kể cả
	// FUTURE_BHD_EXIT trả bhd_occurrence_inactive. Đo trên log 2026-09-07: 54
	// nhân vật ở map 225 "Đại điện" từ 21:52 tới cuối log 22:11, 0 dòng
	// task_id=FUTURE_BHD_EXIT, 0 dòng WORLD_MAP_CHANGED from_map_id=225.
	//
	// Đứng trong bản đồ sự kiện là một SỰ KIỆN QUAN SÁT ĐƯỢC, không phải một
	// quyền lợi phải xin: nó tự nó đủ để mở đường thoát. Chỉ task thoát được
	// dùng đáy này — báo danh và leo tầng vẫn phải qua cổng readiness.
	if controller.bot.world != nil && baiHuTangMap(controller.bot.world.MapTemplateID()) {
		if window, found := controller.bot.scheduledActivityWindow(
			gsactivity.ActivityBachHoDuong); found {
			return window, true
		}
	}
	return gsactivity.Window{}, false
}

func (controller *BaiHuTangController) readyAction(window gsactivity.Window,
	reason, action string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: window.OccurrenceID, Result: action}
}

func (controller *BaiHuTangController) recover(TaskRecoveryContext) TaskRecoveryResult {
	if controller != nil {
		controller.waiting = ""
		controller.waitingTask = ""
		controller.deadline = time.Time{}
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "bhd_query_retry"}
}

func (controller *BaiHuTangController) reset(window gsactivity.Window) {
	if controller == nil {
		return
	}
	controller.window = window
	controller.callback = gsscript.BaiHuTangCallback{}
	controller.callbackAt = time.Time{}
	controller.hasReply = false
	controller.waiting = ""
	controller.waitingTask = ""
	controller.deadline = time.Time{}
	controller.nextPoll = time.Time{}
	controller.retryAt = time.Time{}
	controller.travelling = false
	controller.admissionRejected = false
	controller.admissionRejectReason = ""
	controller.diedInRun = false
	controller.patrolMapID = 0
	controller.patrolOccurrence = ""
	controller.patrolFloor = 0
	controller.patrolIndex = 0
	controller.patrolLaps = 0
	controller.patrolCenterReady = false
	controller.leaderDeathRetryAt = time.Time{}
	controller.leaderDeathLogged = false
}

// [FIX_BHD_PROGRESS_EVENTS 2026-09-04] noteBaiHuTangProgress ghi bốn mốc tiến
// độ mà vận hành hỏi và log HIỆN KHÔNG TRẢ LỜI ĐƯỢC:
//
//	tầng đã sạch địch  → exit_open chuyển false → true (server mở lối ra khi
//	                     tầng đã xong: đó là tín hiệu THẬT, không phải suy đoán
//	                     của bot về "đã hạ boss");
//	đã lên tầng        → floor tăng;
//	trận đóng          → phase chuyển sang CLOSING/RELEASED;
//	đã ra tới thành    → place chuyển từ hall/floor sang outside.
//
// Bốn câu hỏi của owner ("nó có quét sạch tầng không", "có lên tầng không",
// "ra ngoài có về được thành không") hiện chỉ trả lời được bằng suy luận từ
// BHD_CALLBACK — dòng đó bắn ở MỌI hồi báo, kể cả hàng chục lần QUERY không
// đổi gì, nên không lọc ra được mốc nào.
//
// TIẾT CHẾ THEO SỰ ĐỔI, KHÔNG THEO THỜI GIAN — và đây là chỗ khác với bài học
// SKILL_ALLOC_GUARD_SUMMARY (182.503 dòng/45 phút): cái đó tiết chế theo "lý do
// có đổi không" trong khi HAI lý do thay nhau nhấp nháy mỗi nhịp. Bộ bốn ở đây
// KHÔNG nhấp nháy được: floor và place chỉ tăng/đổi một chiều trong một lượt,
// exit_open chỉ mở một lần cho mỗi tầng, phase đi theo một chuỗi. Trần thật của
// nó là 3 tầng × 2 lần đổi + 2 mốc phase + 2 mốc place ≈ 10 dòng cho mỗi nhân
// vật mỗi lượt BHD, tức ~3.000 dòng cho cả 300 bot — cho toàn bộ sự kiện, không
// phải mỗi phút.
func (controller *BaiHuTangController) noteBaiHuTangProgress() {
	if controller == nil || controller.bot == nil {
		return
	}
	callback := controller.callback
	place := "outside"
	mapID := controller.bot.world.MapTemplateID()
	switch {
	case baiHuTangHallMap(mapID):
		place = "hall"
	case baiHuTangMap(mapID):
		place = "floor"
	}
	if controller.progressKnown &&
		controller.progressFloor == callback.Floor &&
		controller.progressPhase == callback.Phase &&
		controller.progressExitOpen == callback.ExitOpen &&
		controller.progressPlace == place {
		return
	}
	previousFloor := controller.progressFloor
	previousPlace := controller.progressPlace
	previousExit := controller.progressExitOpen
	known := controller.progressKnown
	controller.progressFloor = callback.Floor
	controller.progressPhase = callback.Phase
	controller.progressExitOpen = callback.ExitOpen
	controller.progressPlace = place
	controller.progressKnown = true
	// milestone nói MỐC NÀO vừa đạt, để đếm log không phải suy từ bốn cột.
	milestone := "state_changed"
	switch {
	case known && callback.ExitOpen && !previousExit:
		milestone = "floor_cleared"
	case known && callback.Floor > previousFloor:
		milestone = "floor_advanced"
	case known && place == "outside" && previousPlace != "outside" && previousPlace != "":
		milestone = "returned_to_city"
	case callback.Phase == "RELEASED" || callback.Status == "EXITED":
		milestone = "released"
	}
	controller.event("BHD_PROGRESS",
		"milestone", milestone,
		"floor", callback.Floor, "from_floor", previousFloor,
		"phase", callback.Phase, "exit_open", callback.ExitOpen,
		"place", place, "from_place", previousPlace,
		"map_id", mapID, "gate", callback.Gate,
		"status", callback.Status,
		"occurrence_id", callback.Occurrence,
		"outbound", false)
}

func (controller *BaiHuTangController) event(name string, fields ...any) {
	if controller != nil && controller.bot != nil && controller.bot.log != nil {
		controller.bot.log.Event(name, fields...)
	}
}

func baiHuTangMap(mapID int32) bool {
	return mapID >= 225 && mapID <= 240 ||
		mapID >= 274 && mapID <= 281 ||
		mapID >= 333 && mapID <= 340 ||
		mapID >= 821 && mapID <= 828
}

func baiHuTangHallMap(mapID int32) bool {
	switch mapID {
	case 225, 233, 274, 333, 821:
		return true
	default:
		return false
	}
}

func (controller *BaiHuTangController) TransportRestricted() bool {
	return controller != nil && controller.bot != nil && controller.bot.world != nil &&
		baiHuTangMap(controller.bot.world.MapTemplateID())
}

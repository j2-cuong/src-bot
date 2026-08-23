package botbehavior

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// Tự động mua phi phong ở CUỐI chu kỳ vật phẩm định kỳ.
//
// Trước đây phi phong chỉ chạy khi một GM bấm "Bot mua phi phong" trong thẻ
// Admin (admincard.lua:ConfirmBotAIBuyMantle). Đo trên log 17/08/2026: không một
// dòng nào chứa MANTLE trong toàn bộ log hạm đội, và
// "[BotItemGrant] summary ... mantle=0" lặp lại suốt phiên — tức là chưa bao giờ
// có nhân vật nào mặc phi phong nếu không có người bấm tay.
//
// Cách nối vào: itemWorkflowMantle là mục CUỐI CÙNG của periodicTaskPriority,
// nên nó chạy sau khi chế đồ, cường hoá, mặc đồ và sửa đồ đã xong trong cùng một
// vòng. Vòng này lặp lại mỗi Config.ItemWorkflowInterval (mặc định 3 giờ), đúng
// chỗ mà yêu cầu mô tả là "gắn kèm vào cuối state machine đập đồ / chế đồ".
//
// Bước này KHÔNG giữ làn vật phẩm. Nó chỉ xin mở một lượt cho cả hạm đội rồi trả
// làn ngay; việc đi Tiền Trang và mặc đồ do MantleController lo, và bộ điều khiển
// đó chạy trước scheduler (bot.go) nên tự nhiên xảy ra TRƯỚC Mật Thất Du Long —
// YoulongController.reconcileIdle đỗ lại khi mover hoặc arbiter đang bận.
const (
	// A failed terminal is retried from authoritative state after a short bounded
	// pause. The controller owns the run while it is active, so this does not
	// duplicate an in-flight request.
	mantleAutoRetryInterval = time.Minute
	// mantleUpgradeInterval là khoảng cách tối thiểu giữa hai lượt ĐỔI phi phong
	// lên cấp cao hơn. Chỉ áp dụng khi nhân vật ĐANG mặc phi phong và ĐIỂM TÀI
	// PHÚ đã TĂNG — xem mantleWealthScore.
	//
	// Hạ 15 phút -> 4 phút. Mười lăm phút được chọn khi cổng còn là "dấu vân tay
	// đổi", mà dấu vân tay đổi theo MỌI thao tác túi đồ nên nó gần như luôn true
	// và con số 15 phút là van tiết chế duy nhất. Cổng bây giờ là "điểm tài phú
	// TĂNG", tức chỉ mở khi nhân vật thật sự chế được món tốt hơn hoặc đập thêm
	// một mức cường hoá — bản thân nó đã là van, nên hạn thời gian chỉ còn cần
	// chặn hai lượt dính nhau.
	//
	// Đo trên phase17 (19/08/2026): trong 23 phút chỉ có ĐÚNG MỘT lượt nâng cấp
	// cho mỗi nhân vật, và cả hai lượt của DươngQuá (11:02:20 -> 11:21:35) lẫn
	// HoàngDung (11:01:25 -> 11:20:41) rơi vào đúng mốc sớm nhất mà hạn 15 phút
	// cho phép. Nói cách khác hạn này chính là thứ đang giữ nhân vật ở phi phong
	// cấp thấp, không phải server.
	mantleUpgradeInterval = 4 * time.Minute
	// mantleAutoTaskPoll là nhịp task BUY_MANTLE nhìn lại khi lượt đang chạy do
	// MantleController giữ, hoặc khi cầu ops vừa từ chối.
	mantleAutoTaskPoll = 30 * time.Second
)

// mantleEquipped cho biết nhân vật đã mặc phi phong đúng ngũ hành/giới tính chưa.
//
// Đọc từ ảnh chụp túi đồ có thẩm quyền chứ không nhớ trạng thái cục bộ: phi phong
// có hạn dùng (nMantleTimeoutPolicy = 43200 phút), nên "đã từng mặc" không đồng
// nghĩa với "đang mặc".
func (b *Bot) mantleEquipped(snapshot botTaskSnapshot) (bool, bool) {
	if !snapshot.Inventory.Known {
		return false, false
	}
	return b.mantleWorn()
}

// mantleWorn đọc trực tiếp ô phi phong trong ảnh chụp túi đồ có thẩm quyền.
// Trả về (đang mặc đúng loại, đã biết trạng thái ô).
func (b *Bot) mantleWorn() (bool, bool) {
	if b == nil || b.inventory == nil {
		return false, false
	}
	item, found := b.inventory.FindAt(gsitem.RoomEquip, gsitem.SlotMantle, 0)
	if !found {
		return false, true
	}
	return int(item.Template.Genre) == grantqueue.MantleGenre &&
		int(item.Template.Detail) == grantqueue.MantleDetail, true
}

// mantleWealthScore tóm tắt PHẦN TÀI PHÚ MÀ BOT TỰ THAY ĐỔI ĐƯỢC thành một số
// ĐƠN ĐIỆU TĂNG: mỗi ô trang bị đang mặc góp cấp món, số lần cường hoá và số
// lần cường hoá cao cấp của nó.
//
// Vì sao phải là ĐIỂM chứ không phải DẤU VÂN TAY: cấp phi phong được server suy
// ra từ tài phú (bot_item_grant.lua: MantleLevelForWealth), mà tài phú chỉ NHÍCH
// LÊN khi bot chế được món tốt hơn hoặc đập thêm một mức. Bản trước dùng một
// hàm băm của cùng bộ dữ liệu đó, nên nó đổi cả khi tài phú GIỮ NGUYÊN hoặc
// GIẢM — tháo một món ra rồi mặc lại, hay hoán vị hai ô, đều sinh dấu mới. Cổng
// vì thế gần như luôn mở và thứ duy nhất còn tiết chế là hạn thời gian; đó là lý
// do phải để hạn tới 15 phút, và cũng là lý do phi phong nâng cấp quá chậm.
//
// Ô phi phong ĐƯỢC tính vào điểm, có chủ ý. Yêu cầu là "mặc xong phi phong thì
// kiểm lại tài phú, mua được cấp cao hơn thì đổi luôn": chính chiếc phi phong
// vừa mặc cũng cộng vào tài phú, nên nó phải làm điểm tăng để sinh ra ĐÚNG MỘT
// lượt kiểm lại nữa. Lượt đó ghim lại điểm sau khi mặc, nên chuỗi tự dừng chứ
// không quay vòng.
//
// Trọng số chỉ cần đúng THỨ TỰ, không cần khớp công thức của server: nó chỉ
// dùng để trả lời "đã khá hơn lần trước chưa".
func (b *Bot) mantleWealthScore() (uint64, bool) {
	if b == nil || b.inventory == nil {
		return 0, false
	}
	var score uint64
	seen := false
	for _, item := range b.inventory.Snapshot() {
		if item.Room != gsitem.RoomEquip || item.Y != 0 {
			continue
		}
		seen = true
		score += uint64(item.Template.Level)*8 +
			uint64(item.Enhance)*4 + uint64(item.Strengthen)*2
	}
	if !seen {
		return 0, false
	}
	return score, true
}

// mantleUpgradeDue cho biết có đáng đi Tiền Trang hỏi lại phi phong hay không
// khi nhân vật ĐANG mặc một chiếc.
func (b *Bot) mantleUpgradeDue(now time.Time) bool {
	if b == nil {
		return false
	}
	score, known := b.mantleWealthScore()
	if !known {
		return false
	}
	if b.mantleWealthSeen == 0 {
		// Lần đầu biết điểm trong phiên này: ghi lại làm mốc, đừng biến mỗi lần
		// đăng nhập thành một chuyến đi Tiền Trang.
		b.mantleWealthSeen = score
		b.mantleLastRunAt = now
		return false
	}
	// CHỈ ĐI KHI TÀI PHÚ ĐÃ KHÁ HƠN. Bằng hoặc kém thì cấp phi phong server cấp
	// cũng không thể cao hơn, đi Tiền Trang chỉ tốn một chuyến.
	if score <= b.mantleWealthSeen {
		return false
	}
	return b.mantleLastRunAt.IsZero() || now.Sub(b.mantleLastRunAt) >= mantleUpgradeInterval
}

// noteMantleRunArmed ghim điểm tài phú tại thời điểm mở lượt.
func (b *Bot) noteMantleRunArmed(now time.Time) {
	if b == nil {
		return
	}
	if score, known := b.mantleWealthScore(); known {
		b.mantleWealthSeen = score
	}
	b.mantleLastRunAt = now
}

// reconcileBuyMantle quyết định task BUY_MANTLE có việc gì trong nhịp này.
//
// Task này là ĐƯỜNG SỐNG của phi phong. Bản Phase 8 nối phi phong vào
// periodicTaskPriority, nhưng không ai gọi tickItemWorkflowCycle nên cả nhánh đó
// là mã chết: log phase9 có 0 dòng ITEM_WORKFLOW_CYCLE_STARTED và 0 dòng
// BOT_MANTLE_AUTO_REQUESTED trên 1.091.584 dòng của hai phiên.
func (b *Bot) reconcileBuyMantle(snapshot ServerSnapshot, context TaskContext) TaskEvaluation {
	if !b.config.allowsTask(taskCapabilityMantle) {
		return taskNotApplicable("mantle_disabled_by_capability")
	}
	if b.mantle == nil || b.operations == nil {
		return taskParked("mantle_controller_unavailable")
	}
	if strings.TrimSpace(b.role) == "" {
		return taskParked("role_identity_unavailable")
	}
	// Lượt đã được giao: MantleController chạy NGOÀI bộ lập lịch (bot.go gọi Tick
	// trước scheduler), nên task chỉ cần đứng ngoài và không giữ lease nào.
	if b.mantle.OwnsRun() {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "mantle_run_active", BlockReason: "mantle_controller_owns_run",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll)}
	}
	if _, _, assigned := ProcessMantleFleet().assignment(b.role, b.generation); assigned {
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "mantle_run_assigned", BlockReason: "mantle_controller_owns_run",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll)}
	}
	if !snapshot.Inventory.Meta.Known {
		return taskWaitingData("inventory_snapshot_unknown")
	}
	if !snapshot.Character.IdentityKnown || snapshot.Character.Faction == 0 {
		return taskWaitingData("character_requirements_unknown")
	}
	equipped, known := b.mantleWorn()
	if !known {
		return taskWaitingData("inventory_snapshot_unknown")
	}
	forcedSecond := b.progressionMantleSecondForced()
	if !equipped || forcedSecond {
		if retryAt, terminalReason, terminal := b.mantle.terminalRetryAt(); terminal &&
			(!forcedSecond || !b.mantle.lastTerminalAt.Before(b.progressionWaveStageSince)) &&
			!mantleTerminalSuccessful(terminalReason) && context.Now.Before(retryAt) {
			return TaskEvaluation{Status: TaskStatusCooldown,
				TriggerReason:  "mantle_terminal_retry_backoff",
				BlockReason:    "last_terminal:" + strings.ToLower(terminalReason),
				NextEligibleAt: retryAt}
		}
	}
	if equipped {
		// Đã mặc KHÔNG có nghĩa là xong. Yêu cầu: đập cường hoá / chế đồ xong thì
		// kiểm lại tài phú, mua được cấp cao hơn thì đổi luôn — không để tài phú
		// mức Hỗn Thiên mà vẫn đeo phi phong Ngự Không.
		if !forcedSecond && !b.mantleUpgradeDue(context.Now) {
			return taskNotApplicable("mantle_already_equipped")
		}
		if forcedSecond {
			return taskReady("mantle_second_forced")
		}
		return taskReady("mantle_wealth_changed")
	}
	return taskReady("mantle_ladder_request_due")
}

// stepBuyMantle xin Gamecenter mở một lượt phi phong cho cả hạm đội.
func (b *Bot) stepBuyMantle(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	disposition, reason := b.startMantleRun(snapshot.Inventory.Meta.Known,
		snapshot.Character.IdentityKnown && snapshot.Character.Faction != 0,
		b.progressionMantleSecondForced(), context.Now)
	switch {
	case disposition == taskDefer:
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: reason,
			Result: "reconcile_required"}
	case reason == "mantle_already_equipped":
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: reason}
	case reason == "mantle_ladder_requested":
		return TaskStepResult{Status: TaskStatusWaitingExternal, TriggerReason: reason,
			BlockReason:    "mantle_controller_owns_run",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll), Result: "run_requested"}
	case reason == "mantle_run_already_assigned":
		return TaskStepResult{Status: TaskStatusWaitingExternal, TriggerReason: reason,
			BlockReason:    "mantle_controller_owns_run",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll)}
	case reason == "mantle_ladder_request_failed":
		return TaskStepResult{Status: TaskStatusFailedRetryable, TriggerReason: reason,
			BlockReason:    "admin_bridge_rejected",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll)}
	default:
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: reason}
	}
}

// tryStartMantle xin mở một lượt phi phong cho cả hạm đội.
//
// Nó cố ý KHÔNG activateItemWorkflow: giữ làn ở đây thì MantleController không
// bao giờ nhận được lượt, vì safeToAdopt() từ chối khi itemWorkflowInFlight().
// Bước này chỉ xin mở lượt rồi kết thúc vòng.
func (b *Bot) tryStartMantle(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	return b.startMantleRun(snapshot.Inventory.Known,
		snapshot.Character.HasCurPlayer && snapshot.Character.Faction != 0,
		b.progressionMantleSecondForced(), now)
}

// startMantleRun là phần thân dùng chung cho cả task BUY_MANTLE và nhánh chu kỳ
// vật phẩm. Nhận sẵn hai điều kiện dữ liệu để không phụ thuộc vào hình dạng ảnh
// chụp của bên gọi.
func (b *Bot) startMantleRun(inventoryKnown, characterReady, forceUpgrade bool,
	now time.Time) (taskDisposition, string) {

	if b.mantle == nil || b.operations == nil {
		return taskSkip, "mantle_controller_unavailable"
	}
	if strings.TrimSpace(b.role) == "" {
		return taskSkip, "role_identity_unavailable"
	}
	if !inventoryKnown {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if !characterReady {
		return taskDefer, "character_requirements_unknown"
	}
	equipped, known := b.mantleWorn()
	if !known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if equipped && !forceUpgrade && !b.mantleUpgradeDue(now) {
		return taskSkip, "mantle_already_equipped"
	}
	// Đã có lượt đang chạy thì không xin thêm; MantleController sẽ tự nhận việc.
	if _, _, assigned := ProcessMantleFleet().assignment(b.role, b.generation); assigned {
		return taskSkip, "mantle_run_already_assigned"
	}
	// Tự phục vụ: mở lượt cho ĐÚNG nhân vật này rồi để MantleController đưa nó
	// tới Tiền Trang và xin phi phong.
	//
	// Cố ý KHÔNG gọi RequestMantleLadderRefresh nữa. Lệnh đó chạy lại hàng rào
	// PlayerHonor:BeginBotMantleRefresh — tức làm mới Xếp Hạng tài phú trên MỌI
	// GameServer — chỉ để lấy một epoch hợp lệ. Bảng xếp hạng là việc của người
	// vận hành; nhân vật tự bắn lệnh đó là tác dụng phụ ngoài ý muốn, và đó chính
	// là hành vi quan sát được ở phase10.
	command, started := b.mantle.ArmSelfServe(now)
	if !started {
		return taskSkip, "mantle_run_already_assigned"
	}
	b.noteMantleRunArmed(now)
	reason := "self_serve_money_bank"
	if equipped && forceUpgrade {
		reason = "self_serve_progression_second_pass"
	} else if equipped {
		reason = "self_serve_wealth_upgrade"
	}
	b.log.Event("BOT_MANTLE_AUTO_REQUESTED", "request", command.RequestID, "run", command.RunID,
		"epoch", command.LadderEpoch, "reason", reason)
	return taskSkip, "mantle_ladder_requested"
}

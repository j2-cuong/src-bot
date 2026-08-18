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
	// mantleAutoRetryInterval là khoảng cách tối thiểu giữa hai lần xin mở lượt
	// khi lượt trước không dựng được. Đủ dài để không rải yêu cầu vào bot_ops.tsv,
	// vì mỗi dòng còn nằm lại đó đều là chi phí phân tích cho cả 9 GameServer.
	mantleAutoRetryInterval = 15 * time.Minute
	// mantleAutoSuccessInterval là khoảng cách sau một lượt đã dựng được cho một
	// nhân vật CHƯA có phi phong.
	//
	// Hạ 3 giờ -> 20 phút. Ba giờ là khoảng cách của chu kỳ vật phẩm, đúng khi
	// lượt trước đã thành công; nhưng lượt trước có thể kết thúc bằng
	// NOT_AT_MONEY_BANK hay BAG_FULL, và khi đó ba giờ là ba giờ chết. Hai mươi
	// phút chặn trên số chuyến đi Tiền Trang mà vẫn cho nhân vật thử lại trong
	// cùng một phiên soak.
	mantleAutoSuccessInterval = 20 * time.Minute
	// mantleUpgradeInterval là khoảng cách tối thiểu giữa hai lượt ĐỔI phi phong
	// lên cấp cao hơn. Chỉ áp dụng khi nhân vật ĐANG mặc phi phong và dấu vân
	// tay tài phú đã đổi — xem mantleWealthFingerprint.
	mantleUpgradeInterval = 15 * time.Minute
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

// mantleWealthFingerprint tóm tắt PHẦN TÀI PHÚ MÀ BOT TỰ THAY ĐỔI ĐƯỢC: từng ô
// trang bị đang mặc, kèm số lần cường hoá và cờ cải trang của nó.
//
// Vì sao cần: cấp phi phong được suy ra từ tài phú (bot_item_grant.lua:
// MantleLevelForWealth), mà tài phú của bot chỉ nhích khi nó chế được món tốt
// hơn hoặc đập thêm một mức cường hoá. Phía Go không đọc được con số tài phú
// của server, nhưng nó THẤY chính hai thứ sinh ra con số đó. Dấu vân tay đổi là
// điều kiện đủ để đi hỏi lại "có đổi được phi phong cấp cao hơn không".
//
// Ô phi phong ĐƯỢC tính vào dấu vân tay, có chủ ý. Yêu cầu là "mặc xong phi
// phong thì kiểm lại tài phú, mua được cấp cao hơn thì đổi luôn": chính chiếc
// phi phong vừa mặc cũng cộng vào tài phú, nên nó phải làm dấu vân tay đổi để
// sinh ra ĐÚNG MỘT lượt kiểm lại nữa. Lượt đó ghim lại dấu vân tay sau khi mặc,
// nên chuỗi tự dừng chứ không quay vòng.
func (b *Bot) mantleWealthFingerprint() (uint64, bool) {
	if b == nil || b.inventory == nil {
		return 0, false
	}
	var fingerprint uint64
	seen := false
	for _, item := range b.inventory.Snapshot() {
		if item.Room != gsitem.RoomEquip || item.Y != 0 {
			continue
		}
		seen = true
		// Trộn theo ô để hai món hoán vị nhau không cho cùng một dấu.
		fingerprint = fingerprint*1000003 +
			uint64(item.X)<<40 ^ uint64(item.Template.Genre)<<32 ^
			uint64(item.Template.Detail)<<24 ^ uint64(item.Template.Particular)<<12 ^
			uint64(item.Template.Level)<<6 ^ uint64(item.Enhance)<<1 ^ uint64(item.Strengthen)
	}
	if !seen {
		return 0, false
	}
	return fingerprint, true
}

// mantleUpgradeDue cho biết có đáng đi Tiền Trang hỏi lại phi phong hay không
// khi nhân vật ĐANG mặc một chiếc.
func (b *Bot) mantleUpgradeDue(now time.Time) bool {
	if b == nil {
		return false
	}
	fingerprint, known := b.mantleWealthFingerprint()
	if !known || fingerprint == b.mantleWealthSeen {
		return false
	}
	if b.mantleWealthSeen == 0 {
		// Lần đầu biết dấu vân tay trong phiên này: ghi lại làm mốc, đừng biến
		// mỗi lần đăng nhập thành một chuyến đi Tiền Trang.
		b.mantleWealthSeen = fingerprint
		b.mantleLastRunAt = now
		return false
	}
	return b.mantleLastRunAt.IsZero() || now.Sub(b.mantleLastRunAt) >= mantleUpgradeInterval
}

// noteMantleRunArmed ghim dấu vân tay tài phú tại thời điểm mở lượt.
func (b *Bot) noteMantleRunArmed(now time.Time) {
	if b == nil {
		return
	}
	if fingerprint, known := b.mantleWealthFingerprint(); known {
		b.mantleWealthSeen = fingerprint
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
	if equipped {
		// Đã mặc KHÔNG có nghĩa là xong. Yêu cầu: đập cường hoá / chế đồ xong thì
		// kiểm lại tài phú, mua được cấp cao hơn thì đổi luôn — không để tài phú
		// mức Hỗn Thiên mà vẫn đeo phi phong Ngự Không.
		if !b.mantleUpgradeDue(context.Now) {
			return taskNotApplicable("mantle_already_equipped")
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
		snapshot.Character.IdentityKnown && snapshot.Character.Faction != 0, context.Now)
	switch {
	case disposition == taskDefer:
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: reason,
			Result: "reconcile_required"}
	case reason == "mantle_already_equipped":
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: reason}
	case reason == "mantle_ladder_requested":
		next := mantleAutoSuccessInterval
		if worn, known := b.mantleWorn(); known && worn {
			next = mantleUpgradeInterval
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: reason,
			NextEligibleAt: context.Now.Add(next), Result: "run_requested"}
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
		snapshot.Character.HasCurPlayer && snapshot.Character.Faction != 0, now)
}

// startMantleRun là phần thân dùng chung cho cả task BUY_MANTLE và nhánh chu kỳ
// vật phẩm. Nhận sẵn hai điều kiện dữ liệu để không phụ thuộc vào hình dạng ảnh
// chụp của bên gọi.
func (b *Bot) startMantleRun(inventoryKnown, characterReady bool,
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
	if equipped && !b.mantleUpgradeDue(now) {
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
	if equipped {
		reason = "self_serve_wealth_upgrade"
	}
	b.log.Event("BOT_MANTLE_AUTO_REQUESTED", "request", command.RequestID, "run", command.RunID,
		"epoch", command.LadderEpoch, "reason", reason)
	return taskSkip, "mantle_ladder_requested"
}

package botbehavior

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// Automatic mantle maintenance is self-service per character. BUY_MANTLE only
// arms that character's controller; movement, the server request, and equip
// confirmation stay local to the same Bot instance.
const (
	// A failed terminal is retried from authoritative state after a short bounded
	// pause. The controller owns the run while it is active, so this does not
	// duplicate an in-flight request.
	mantleAutoRetryInterval = time.Minute
	// mantleAutoTaskPoll là nhịp task BUY_MANTLE nhìn lại khi lượt đang chạy do
	// MantleController giữ, hoặc khi cầu ops vừa từ chối.
	mantleAutoTaskPoll = 30 * time.Second
	// mantleLadderMaxLevel là bậc cao nhất của thang phi phong (Vô Song). Bảng
	// mốc tài phú bên server có đúng mười bậc — bot_item_grant.lua
	// tb.tbMantleWealthPoint, chép từ Gameserver\script\CauHinh\MuaFF0Nhht.lua.
	// Đeo tới bậc này rồi thì không còn gì để đổi, và đó là ĐÁY để tín hiệu "còn
	// việc phi phong" không bao giờ bật vĩnh viễn.
	mantleLadderMaxLevel = uint8(10)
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

// mantleWornLevel đọc BẬC của chiếc phi phong đang mặc.
//
// Bậc chính là thứ server dùng để trả lời "có phải đổi không":
// FindReusableMantle giữ nguyên món đang mặc khi nLevel của nó không thấp hơn
// bậc mà tài phú hiện tại với tới, và trả ALREADY_EQUIPPED. Vì vậy bậc đang đeo
// là đáy duy nhất đúng cho tín hiệu "còn việc phi phong".
//
// Trả về (bậc, đã biết). Không mặc gì, hoặc đang mặc thứ không phải phi phong,
// đều là bậc 0.
func (b *Bot) mantleWornLevel() (uint8, bool) {
	if b == nil || b.inventory == nil {
		return 0, false
	}
	item, found := b.inventory.FindAt(gsitem.RoomEquip, gsitem.SlotMantle, 0)
	if !found {
		return 0, true
	}
	if int(item.Template.Genre) != grantqueue.MantleGenre ||
		int(item.Template.Detail) != grantqueue.MantleDetail {
		return 0, true
	}
	return item.Template.Level, true
}

// mantleUpgradeActionable cho biết nhân vật ĐANG CÒN việc phi phong làm được
// ngay — dùng làm một vế của personalItemWorkActionable.
//
// Vì sao phải có: BUY_MANTLE là tác vụ đòi vùng an toàn (Tiền Trang nằm trong
// thành). Khi tuyến luyện cấp đã kéo nhân vật ra bãi thì bộ lập lịch trả
// PARKED / safe_zone_required và KHÔNG có gì đưa nó về nữa — chỉ
// safeZoneWorkRecovery mới làm việc đó, mà bản trước không đếm phi phong vào
// danh sách việc.
//
// Đo trên log 27/08/2026, nhân vật TâyĐộc (char_id=56046ae821e5): lượt phi
// phong cuối lúc 16:12:32 trả ALREADY_EQUIPPED, ngay sau đó bốn dòng
// FORGE_ENHANCE_OK nâng tài phú lên, rồi 16:16:19 BUY_MANTLE
// NOT_APPLICABLE -> PARKED block_reason=safe_zone_required và đứng đó tới hết
// phiên. Đó là "7323 tài phú mà không đổi phi phong": không phải bot đánh giá
// sai tài phú, mà là nó không còn đường quay lại Tiền Trang để hỏi.
//
// Tín hiệu này TỰ TẮT, và đó là điều kiện để nó không gây dao động thành <-> bãi:
// mantleUpgradeDue chỉ true khi điểm tài phú đã TĂNG so với lần mở lượt gần
// nhất, mà noteMantleRunArmed ghim lại điểm ngay khi lượt mở. Một lần tài phú
// tăng sinh ra đúng một chuyến.
func (b *Bot) mantleUpgradeActionable(snapshot ServerSnapshot) bool {
	if b == nil || b.mantle == nil || b.operations == nil {
		return false
	}
	if !b.config.allowsTask(taskCapabilityMantle) {
		return false
	}
	if !snapshot.Inventory.Meta.Known || !snapshot.Character.IdentityKnown ||
		snapshot.Character.Faction == 0 {
		return false
	}
	level, known := b.mantleWornLevel()
	if !known || level >= mantleLadderMaxLevel {
		return false
	}
	// Chưa mặc gì thì đường thường của BUY_MANTLE lo; đây chỉ nói về việc ĐỔI
	// lên bậc cao hơn.
	if level == 0 {
		return false
	}
	return b.mantleUpgradeDue(snapshot)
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

// processMantleWealthMarks giữ ĐIỂM TÀI PHÚ tại lần mở lượt phi phong gần nhất,
// theo TÊN VAI, sống xuyên qua mọi lần đăng nhập lại.
//
// Vì sao không để trên Bot: Bot được dựng lại trong NewBot, tức mỗi phiên TCP
// một cái mới, và chuyến ra bãi luyện luôn cắt qua biên GameServer. Mốc nằm trên
// Bot thì mỗi lần đổi phiên là mốc về 0; nhánh "lần đầu biết điểm" lại ghi mốc
// mới rồi trả false, nên phần tài phú kiếm được TRƯỚC lần đổi phiên bị nuốt mất
// vĩnh viễn.
//
// Đo trên log 27/08/2026: nhân vật ShaoKahn mở lượt phi phong lúc 16:10:23, cường
// hoá tiếp tới 16:11:45, rồi vào lại game lúc 16:13:34 — cả phần tăng đó biến
// mất cùng với Bot cũ. 04b31b115928 y hệt: lượt 16:09:19, cường hoá tới 16:10:41,
// vào lại game 16:11:00. Cùng một cái bẫy với processTrainingAdmissionMarks.
var processMantleWealthMarks = struct {
	sync.RWMutex
	byRole map[string]uint64
}{byRole: make(map[string]uint64)}

func markMantleWealthSeen(role string, score uint64) {
	role = strings.TrimSpace(role)
	if role == "" {
		return
	}
	processMantleWealthMarks.Lock()
	processMantleWealthMarks.byRole[role] = score
	processMantleWealthMarks.Unlock()
}

func recallMantleWealthSeen(role string) (uint64, bool) {
	role = strings.TrimSpace(role)
	if role == "" {
		return 0, false
	}
	processMantleWealthMarks.RLock()
	score, ok := processMantleWealthMarks.byRole[role]
	processMantleWealthMarks.RUnlock()
	return score, ok
}

// mantleUpgradeDue cho biết có đáng đi Tiền Trang hỏi lại phi phong hay không
// khi nhân vật ĐANG mặc một chiếc.
//
// Hai điều kiện, KHÔNG có đồng hồ nào:
//
//  1. Điểm tài phú đã TĂNG so với lần mở lượt gần nhất — mốc lấy theo tên vai
//     nên nó không bị lần đổi GameServer xoá.
//  2. Dây chuyền đồ đã LẶNG: không còn kế hoạch cường hoá, đổi huyền tinh,
//     chuyển cường hoá hay món tốt hơn đang nằm trong túi.
//
// Vế thứ hai thay cho hạn 4 phút của bản trước, và đó chính là chỗ hỏng người
// vận hành báo. Hạn 4 phút là một cái đồng hồ chạy song song với công việc thật:
// nhân vật TâyĐộc mở lượt lúc 16:12:19 (trả ALREADY_EQUIPPED), cường hoá thêm
// tám mức từ 16:12:56 tới 16:13:44, rồi chế đồ tiếp tới 16:15:44 — vẫn đứng
// trong thành suốt quãng đó. Mốc sớm nhất mà hạn 4 phút cho phép là 16:16:19, và
// 16:16:19 đúng là giây nhân vật bắt đầu đánh ở bãi. Cổng mở ra thì người đã đi
// mất; BUY_MANTLE lập tức PARKED safe_zone_required.
//
// Trên toàn hạm đội có 16/36 nhân vật còn cường hoá SAU lần hỏi phi phong cuối
// cùng, khoảng cách 32–125 giây — tức KHÔNG nhân vật nào kịp mốc 4 phút trước
// khi tuyến luyện cấp kéo nó ra khỏi thành.
//
// "Lặng" là điều kiện đúng vì nó là ĐIỀU KIỆN THẬT chứ không phải một quãng chờ:
// nó chỉ đúng khi mọi việc làm tăng tài phú đã làm xong, nên hỏi lại lúc đó là
// hỏi đúng một lần với con số cuối cùng.
func (b *Bot) mantleUpgradeDue(snapshot ServerSnapshot) bool {
	if b == nil {
		return false
	}
	score, known := b.mantleWealthScore()
	if !known {
		return false
	}
	seen, marked := recallMantleWealthSeen(b.role)
	if !marked {
		// Chưa từng có mốc cho vai này: ghi lại rồi thôi, đừng biến lần đăng nhập
		// đầu tiên thành một chuyến đi Tiền Trang.
		markMantleWealthSeen(b.role, score)
		return false
	}
	// CHỈ ĐI KHI TÀI PHÚ ĐÃ KHÁ HƠN. Bằng hoặc kém thì cấp phi phong server cấp
	// cũng không thể cao hơn, đi Tiền Trang chỉ tốn một chuyến.
	if score <= seen {
		return false
	}
	// Còn việc đồ thì tài phú còn tăng nữa: chờ làm xong rồi hỏi một lần.
	return personalItemWorkActionable(snapshot) == ""
}

// noteMantleRunArmed ghim điểm tài phú tại thời điểm mở lượt.
func (b *Bot) noteMantleRunArmed() {
	if b == nil {
		return
	}
	if score, known := b.mantleWealthScore(); known {
		markMantleWealthSeen(b.role, score)
	}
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
	// [FIX_INFO_CHAIN_ORDER 2026-09-08] Timeout của forge chỉ mở task phi phong;
	// chưa xong đồ thì chưa được hỏi lại tài phú hoặc dùng kết quả hỏi quá sớm.
	if forcedSecond {
		if pending, reason := b.currentEquipmentWorkPending(snapshot); pending {
			return taskWaitingExternal("mantle_wait_equipment:" + reason)
		}
		if b.forge != nil && !b.forgeWorkSettled(snapshot, context.Now) {
			return taskWaitingExternal("mantle_wait_forge")
		}
		if reason := b.hourlyChainBlocked(context.Now); reason != "" {
			return taskWaitingExternal("mantle_wait_hourly_chain:" + reason)
		}
	}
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
		//
		// [FIX_MANTLE_MONTHLY_LATCH 2026-09-06] Câu hỏi "đổi lên bậc cao hơn
		// chưa" phải đứng TRƯỚC chốt 30 ngày.
		//
		// state_monthly item='mantle' trả lời đúng một việc: "chiếc đang mặc còn
		// hạn dùng, khỏi MUA LẠI". Nó không nói gì về BẬC. Bản trước đặt nó ở
		// nhánh đầu nên ngay sau chuyến phi phong ĐẦU TIÊN của mỗi nhân vật, mọi
		// lượt kiểm lại tài phú bị trả NOT_APPLICABLE suốt 30 ngày — đúng lỗi
		// vận hành báo: "Du Long -> Cường Hóa không thấy đổi lại phi phong".
		//
		// Đo ngày 06/09/2026: DB có 292/300 dòng state_monthly item='mantle'
		// hạn tới 06/10/2026, log có ~293 lượt BOT_MANTLE_* (đúng một lượt mỗi
		// nhân vật) đối lại 2.756 dòng FORGE_ENHANCE_OK — tài phú tăng suốt mà
		// không một lượt đổi phi phong nào được mở.
		//
		// mantleUpgradeDue vẫn là cổng thật và nó KHÔNG dao động: nó đòi điểm
		// tài phú TĂNG so với mốc đã ghim VÀ dây chuyền đồ đã lặng, nên một lần
		// tài phú tăng sinh đúng một chuyến.
		upgradeDue := forcedSecond || b.mantleUpgradeDue(snapshot)
		if !upgradeDue {
			if gameStateMonthlyValid(b.role, "mantle", context.Now) {
				return taskNotApplicable("mantle_monthly_valid")
			}
			return taskNotApplicable("mantle_already_equipped")
		}
		if forcedSecond {
			return taskReady("mantle_second_forced")
		}
		return taskReady("mantle_wealth_changed")
	}
	return taskReady("mantle_ladder_request_due")
}

// stepBuyMantle starts one mantle run for this character.
func (b *Bot) stepBuyMantle(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	disposition, reason := b.startMantleRun(snapshot.Inventory.Meta.Known,
		snapshot.Character.IdentityKnown && snapshot.Character.Faction != 0,
		b.progressionMantleSecondForced(), b.mantleUpgradeDue(snapshot), context.Now)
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

// tryStartMantle starts one mantle run for this character.
//
// Nó cố ý KHÔNG activateItemWorkflow: giữ làn ở đây thì MantleController không
// bao giờ nhận được lượt, vì safeToAdopt() từ chối khi itemWorkflowInFlight().
// Bước này chỉ xin mở lượt rồi kết thúc vòng.
func (b *Bot) tryStartMantle(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	// Nhánh chu kỳ vật phẩm không có ServerSnapshot nên không trả lời được câu
	// "dây chuyền đồ đã lặng chưa"; nó chỉ mở lượt cho nhân vật CHƯA mặc phi
	// phong. Việc nâng cấp là của task BUY_MANTLE.
	return b.startMantleRun(snapshot.Inventory.Known,
		snapshot.Character.HasCurPlayer && snapshot.Character.Faction != 0,
		b.progressionMantleSecondForced(), false, now)
}

// startMantleRun là phần thân dùng chung cho cả task BUY_MANTLE và nhánh chu kỳ
// vật phẩm. Nhận sẵn hai điều kiện dữ liệu để không phụ thuộc vào hình dạng ảnh
// chụp của bên gọi.
func (b *Bot) startMantleRun(inventoryKnown, characterReady, forceUpgrade,
	upgradeDue bool, now time.Time) (taskDisposition, string) {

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
	if equipped && !forceUpgrade && !upgradeDue {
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
	b.noteMantleRunArmed()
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

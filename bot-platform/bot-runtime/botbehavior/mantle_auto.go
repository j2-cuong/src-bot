package botbehavior

import (
	"fmt"
	"strings"
	"sync"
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
	// mantleAutoSuccessInterval là khoảng cách sau một lượt đã dựng được. Dài hơn
	// một chu kỳ vật phẩm để hai chu kỳ liên tiếp không cùng xin mở lượt.
	mantleAutoSuccessInterval = 3 * time.Hour
	// mantleAutoTaskPoll là nhịp task BUY_MANTLE nhìn lại khi lượt đang chạy do
	// MantleController giữ, hoặc khi cầu ops vừa từ chối.
	mantleAutoTaskPoll = 30 * time.Second
)

// MantleAutoTrigger gom yêu cầu mở lượt của cả tiến trình về MỘT.
//
// Không có nó thì 144 nhân vật kết thúc chu kỳ vật phẩm gần như cùng lúc sẽ ghi
// 144 dòng MANTLE_LADDER_REFRESH; hàng rào phía Gamecenter tuy vẫn chỉ mở một
// lượt, nhưng 143 dòng thừa phải nằm trong bot_ops.tsv cho tới khi hết hạn và bị
// mọi GameServer phân tích lại mỗi 3 giây.
type MantleAutoTrigger struct {
	mu        sync.Mutex
	nextAt    time.Time
	sequence  uint64
	lastRunID string
}

var processMantleAutoTrigger = &MantleAutoTrigger{}

func ProcessMantleAutoTrigger() *MantleAutoTrigger { return processMantleAutoTrigger }

// claim trả về (runID, epoch, true) cho đúng một người gọi trong mỗi cửa sổ.
func (trigger *MantleAutoTrigger) claim(now time.Time) (string, uint64, bool) {
	trigger.mu.Lock()
	defer trigger.mu.Unlock()
	if !trigger.nextAt.IsZero() && now.Before(trigger.nextAt) {
		return "", 0, false
	}
	// Giữ chỗ ngay bằng nhịp thử lại. Người gọi báo lại kết quả qua settle().
	trigger.nextAt = now.Add(mantleAutoRetryInterval)
	trigger.sequence++
	epoch := uint64(now.Unix())
	runID := fmt.Sprintf("mantle-auto-%d-%d", epoch, trigger.sequence)
	trigger.lastRunID = runID
	return runID, epoch, true
}

// waitUntil trả về (thời điểm được xin lại, true) khi cửa sổ chưa mở. Dùng cho
// bước đánh giá của task để báo đúng cooldown thay vì bắn lại mỗi nhịp.
func (trigger *MantleAutoTrigger) waitUntil(now time.Time) (time.Time, bool) {
	trigger.mu.Lock()
	defer trigger.mu.Unlock()
	if trigger.nextAt.IsZero() || !now.Before(trigger.nextAt) {
		return time.Time{}, false
	}
	return trigger.nextAt, true
}

// settle ghi nhận lượt đã dựng được, để cửa sổ kế tiếp giãn ra theo chu kỳ dài.
func (trigger *MantleAutoTrigger) settle(runID string, now time.Time, accepted bool) {
	trigger.mu.Lock()
	defer trigger.mu.Unlock()
	if trigger.lastRunID != runID {
		return
	}
	if accepted {
		trigger.nextAt = now.Add(mantleAutoSuccessInterval)
	}
}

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
		return taskNotApplicable("mantle_already_equipped")
	}
	if nextAt, waiting := ProcessMantleAutoTrigger().waitUntil(context.Now); waiting {
		return TaskEvaluation{Status: TaskStatusCooldown,
			TriggerReason: "mantle_ladder_recently_requested", BlockReason: "next_eligible_at",
			NextEligibleAt: nextAt}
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
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: reason,
			NextEligibleAt: context.Now.Add(mantleAutoSuccessInterval), Result: "run_requested"}
	case reason == "mantle_run_already_assigned":
		return TaskStepResult{Status: TaskStatusWaitingExternal, TriggerReason: reason,
			BlockReason:    "mantle_controller_owns_run",
			NextEligibleAt: context.Now.Add(mantleAutoTaskPoll)}
	case reason == "mantle_ladder_recently_requested":
		nextAt, _ := ProcessMantleAutoTrigger().waitUntil(context.Now)
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: reason,
			BlockReason: "next_eligible_at", NextEligibleAt: nextAt}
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
	if equipped {
		return taskSkip, "mantle_already_equipped"
	}
	// Đã có lượt đang chạy thì không xin thêm; MantleController sẽ tự nhận việc.
	if _, _, assigned := ProcessMantleFleet().assignment(b.role, b.generation); assigned {
		return taskSkip, "mantle_run_already_assigned"
	}
	runID, epoch, claimed := ProcessMantleAutoTrigger().claim(now)
	if !claimed {
		return taskSkip, "mantle_ladder_recently_requested"
	}
	requestID, err := b.operations.RequestMantleLadderRefresh(b.role, runID, epoch, now)
	if err != nil {
		ProcessMantleAutoTrigger().settle(runID, now, false)
		b.log.Error("BOT_MANTLE_AUTO_REQUEST_FAILED", "run", runID, "epoch", epoch, "error", err)
		return taskSkip, "mantle_ladder_request_failed"
	}
	ProcessMantleAutoTrigger().settle(runID, now, true)
	b.log.Event("BOT_MANTLE_AUTO_REQUESTED", "request", requestID, "run", runID,
		"epoch", epoch, "reason", "item_workflow_cycle_tail")
	return taskSkip, "mantle_ladder_requested"
}

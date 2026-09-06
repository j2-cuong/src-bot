// skillplanner.go — Máy trạng thái phân bổ điểm kỹ năng (SkillPlanner).
//
// Spec: docs/phase6/03-cong-diem-ky-nang.md §3 + docs/phase6/09-hien-thuc-trong-bot.md §7.
//
// FSM (mỗi trạng thái một tên riêng — không dùng chung trạng thái, đủ rõ để
// đọc log truy ngược):
//
//	IDLE → WAIT_ADMISSION → TRIGGERED → QUIESCE_COMBAT → WAIT_SNAPSHOT → REQUEST_RESET
//	     → WAIT_RESET_RECEIPT → WAIT_RESET_STATE → PLAN → SEND_POINT
//	     → WAIT_POINT_STATE → (WAIT_ROUTE_COMMIT sau điểm đầu tiên)
//	     → REAPPLY_AURA → VERIFY_DIGEST → RESUME → BOOK_ENSURE
//	     → FORMATION_ENSURE → IDLE
//
// Mọi trạng thái có thể rơi sang FAILED_SAFE. Không nhánh lỗi nào tự ý cho
// combat chạy lại với bảng kỹ năng dở dang — thà đứng yên còn hơn đánh với
// một nửa số điểm ở sai chỗ (spec 03 §3.1).
//
// Quy tắc không kẹt vĩnh viễn:
//   - Mọi WAIT_* đều có hạn chót; hết hạn thì retry có giới hạn, hết retry là
//     FAILED_SAFE (có backoff, không gửi mãi).
//   - FAILED_SAFE TRƯỚC khi xác nhận tẩy tủy là an toàn: về IDLE, chờ 60 giây
//     rồi thử lại. FAILED_SAFE SAU khi đã tẩy (dangerous) thì đứng yên, log.
//   - Đang chết thì TẠM DỪNG mọi hạn chót, hồi sinh xong mới tính lại thời
//     gian — không bao giờ fail chỉ vì chết lâu (spec 03 §3.3).
//   - Đứt phiên (reconnect) thì bỏ cuộc chạy, đánh giá lại từ đầu nhịp sau.
package botbehavior

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsskill"
	"kiemthe/bot-platform/bot-runtime/gstask"
)

// SkillPlannerState là tên một trạng thái trong máy trạng thái.
type SkillPlannerState string

const (
	SkillPlannerIDLE             SkillPlannerState = "IDLE"
	SkillPlannerTriggered        SkillPlannerState = "TRIGGERED"
	SkillPlannerWaitAdmission    SkillPlannerState = "WAIT_ADMISSION"
	SkillPlannerQuiesceCombat    SkillPlannerState = "QUIESCE_COMBAT"
	SkillPlannerWaitSnapshot     SkillPlannerState = "WAIT_SNAPSHOT"
	SkillPlannerRequestReset     SkillPlannerState = "REQUEST_RESET"
	SkillPlannerWaitResetReceipt SkillPlannerState = "WAIT_RESET_RECEIPT"
	SkillPlannerWaitResetState   SkillPlannerState = "WAIT_RESET_STATE"
	SkillPlannerPlan             SkillPlannerState = "PLAN"
	SkillPlannerSendPoint        SkillPlannerState = "SEND_POINT"
	SkillPlannerWaitPointState   SkillPlannerState = "WAIT_POINT_STATE"
	SkillPlannerWaitRouteCommit  SkillPlannerState = "WAIT_ROUTE_COMMIT"
	SkillPlannerReapplyAura      SkillPlannerState = "REAPPLY_AURA"
	SkillPlannerVerifyDigest     SkillPlannerState = "VERIFY_DIGEST"
	SkillPlannerResume           SkillPlannerState = "RESUME"
	SkillPlannerBookEnsure       SkillPlannerState = "BOOK_ENSURE"
	SkillPlannerFormationEnsure  SkillPlannerState = "FORMATION_ENSURE"
	SkillPlannerFailedSafe       SkillPlannerState = "FAILED_SAFE"
)

// Các hằng số thời gian. Mọi con số đều là biên an toàn rộng hơn hành vi thật
// của server, để retry chạy trước khi vô vọng.
const (
	// skillPlannerPointFloor là trần tối đa 1 gói cộng điểm mỗi 120 ms mỗi bot
	// (spec 03 §3.6). Nhịp toàn tiến trình do SkillPointBudget chặn.
	skillPlannerPointFloor = 120 * time.Millisecond
	// skillPlannerSnapshotSettle là thời gian ảnh chụp kỹ năng phải ĐỨNG YÊN
	// trước khi tin là nhất quán (đợt 217 sau tẩy tủy có thể tới rải rác).
	skillPlannerSnapshotSettle  = 400 * time.Millisecond
	skillPlannerPointTimeout    = 6 * time.Second
	skillPlannerRouteTimeout    = 12 * time.Second
	skillPlannerCastTimeout     = 15 * time.Second
	skillPlannerSnapshotTimeout = 15 * time.Second
	skillPlannerItemTimeout     = 8 * time.Second
	skillPlannerBagTimeout      = 30 * time.Second
	// [FIX_FORMATION_EVIDENCE_OVER_LATCH 2026-09-06] Nhịp hỏi lại khi chốt
	// state_monthly nói "trận pháp còn hạn" mà ảnh chụp hành trang CHƯA về:
	// đủ dài để không quay vòng mỗi Tick, đủ ngắn để không trễ một lượt trang bị.
	skillPlannerFormationLatchProbeDelay = 5 * time.Second
	// SKILLBOOK_TRAIN is deliberately spread over GameServer polls (the
	// process-wide work budget is 32 AddBookKarma calls per poll), so its
	// receipt can take about two minutes for a level-100 book.
	skillPlannerBookTrainTimeout = 4 * time.Minute
	skillPlannerBookRetryDelay   = 2 * time.Minute
	skillPlannerBookGateRetry    = 10 * time.Minute

	// Trần số lần hoãn lại BOOK_ENSURE trong cùng một cấp. Hoãn không giới hạn
	// nghe thì an toàn, nhưng mỗi lần hoãn là một vòng mua/đeo/luyện mới đi qua
	// cầu nối bot_operations — cầu nối đó chỉ nuốt được 8 lệnh mỗi 3 giây cho cả
	// fleet, nên 300 bot cùng thử lại mỗi 2 phút là đủ chiếm trọn băng thông.
	// Hết trần chuyển sang long backoff nhưng không ghi nhận hoàn tất giả.
	skillPlannerBookRetryLimit   = 5
	skillPlannerDialogTimeout    = 15 * time.Second
	skillPlannerGuardLogInterval = 30 * time.Second
	skillPlannerRecoveryDelay    = 15 * time.Second
	// skillPlannerSafeBackoff là thời gian IDLE phải chờ sau một FAILED_SAFE
	// an toàn trước khi đánh giá lại — tránh quậy bridge thành chuỗi.
	skillPlannerSafeBackoff = 60 * time.Second
	// skillPlannerMaxResetAttempts là số lần tối đa xin tẩy tủy cho một
	// generation. Biên nhận bridge là idempotent nên xin lại không hại.
	skillPlannerMaxResetAttempts = 3
	// Lua represents integers exactly only up to 2^53. This scale lets the
	// character level dominate clock movement while staying below that limit.
	skillPlannerGenerationLevelScale uint64 = 10_000_000_000_000
)

// Task id đọc từ gstask. Quy ước MAKELONG(chỉ số, task) = (task << 16) | chỉ số,
// đúng như BindMoneyTaskID trong gstask.
const (
	// (1022, 215) — đã xong nhiệm vụ cấp 110 chưa (mở khoá ô 11).
	taskIDQuest110 uint32 = (1022 << 16) | 215
	// (3028, 1) — mốc nạp thẻ tích luỹ, hàng rào của "Tu Luyện Nhanh Mật Tịch".
	taskIDRecharge uint32 = (3028 << 16) | 1
)

// Template các vật phẩm Phase 6 (spec 03 §5 và §8).
var (
	formationTemplate = gsitem.Template{Genre: 1, Detail: 15, Particular: 7, Level: 1} // Trận pháp-Trung: Bát Quái Trận-Càn
)

// SkillCombatQuiesce do Bot cung cấp: trả về true khi không còn cast đang bay
// hay terminal chưa xử lý — lúc đó tẩy tủy mới an toàn (spec 03 §3.3).
type SkillCombatQuiesce interface {
	SkillPlannerCastSettled() bool
	// SkillPlannerSafeZone trả về trạng thái khu an toàn hiện tại: đánh giá
	// kích hoạt tẩy tủy chỉ được phép chạy khi đang TRONG khu an toàn (PK tắt
	// — thành thị / tân thủ thôn). Ngoài khu an toàn phải ưu tiên giao tranh.
	SkillPlannerSafeZone() (safe, known bool)
	// SkillPlannerInvalidateAura transfers the verified allocation change to
	// the aura task without coupling aura periods to combat skill EXP updates.
	SkillPlannerInvalidateAura()
	// SkillPlannerRequestRecovery rebuilds the session after a dangerous
	// allocation failure instead of parking a partially reset bot forever.
	SkillPlannerRequestRecovery(reason string)
	// SkillPlannerProgressionStage exposes this character's personal startup
	// stage. A zero stage means legacy standalone mode.
	SkillPlannerProgressionStage() (progressionWaveStage, bool)
}

// skillBookStage là bước nhỏ trong trạng thái BOOK_ENSURE.
type skillBookStage int

const (
	bookStageNone             skillBookStage = iota
	bookStageWaitPurchase                    // chờ biên nhận SKILLBOOK_PURCHASE
	bookStageWaitBag                         // chờ quyển vào túi
	bookStageUseItem                         // bấm dùng quyển để tự đeo (book.lua:OnUse)
	bookStageWaitEquip                       // chờ quyển xuất hiện ở ô trang bị
	bookStageWaitTrainReceipt                // chờ biên nhận SKILLBOOK_TRAIN
	bookStageWaitTrainState                  // chờ 217 sau khi server cộng kinh nghiệm
)

// skillFormationStage là bước nhỏ trong trạng thái FORMATION_ENSURE.
type skillFormationStage int

const (
	formationStageNone skillFormationStage = iota
	formationStageWaitGrant
	formationStageEquip
	formationStageWaitEquip
)

type bookTrainSkillBaseline struct {
	skillID             int32
	level               int32
	experience          int32
	observationRevision uint64
}

type bookTrainReceiptKind uint8

const (
	bookTrainReceiptUnknown bookTrainReceiptKind = iota
	bookTrainReceiptComplete
	bookTrainReceiptCharacterCap
	bookTrainReceiptWorkLimit
	bookTrainReceiptAlreadyApplied
)

// SkillPlanner là máy trạng thái phân bổ điểm kỹ năng của một bot.
type SkillPlanner struct {
	role                string
	log                 *botlog.Logger
	config              Config
	quiesce             SkillCombatQuiesce
	character           *gschar.Tracker
	tasks               *gstask.Tracker
	skills              *gsskill.Tracker
	inventory           *gsitem.Inventory
	operations          AdminOperations
	granter             ItemGranter
	limiter             *OperationLimiter
	send                Sender
	budget              *SkillPointBudget
	itemArbiter         *ItemOperationArbiter
	allocationAdmission *SkillAllocationAdmission

	state          SkillPlannerState
	stateEnteredAt time.Time
	stateReason    string

	// Bộ đếm đánh giá kích hoạt ở IDLE.
	changeKey            string
	resolvedKey          string
	lastEvalAt           time.Time
	nextEvalAt           time.Time
	bookLevel            byte // cấp cuối đã chạy BOOK_ENSURE thành công
	bookFailedLevel      byte
	bookRetryLevel       byte
	bookRetryAt          time.Time
	bookRetryCount       int
	bookGateValue        int32
	bookGateKnown        bool
	formationLevel       byte // cấp cuối đã chạy FORMATION_ENSURE thành công
	formationFailedLevel byte
	failureCode          string // code FAILED_SAFE gần nhất để log định kỳ
	lastGuardReason      string
	lastGuardAt          time.Time
	// guardReasonChanges đếm số lần lý do chặn đổi trong cửa sổ tiết chế hiện
	// tại. Xem guardSummary.
	guardReasonChanges int
	guardSince         time.Time
	guardRecoverySent  bool
	recoveryRequested  bool

	// Ảnh chụp của lần chạy đang dở.
	sessionGen      uint64 // generation phiên (Bot truyền vào mỗi Tick)
	generation      uint64 // generation phiên chốt khi bắt đầu chạy
	resetGeneration uint64 // generation bridge bền qua restart, chốt cho cả lượt chạy
	faction         byte
	route           byte
	level           byte
	quest110        bool
	dangerous       bool // đã có biên nhận tẩy tủy — lỗi sau đó phải đứng yên
	pauseStart      time.Time
	resetAttempts   int

	// Xin tẩy tủy qua bridge.
	resetRequestID string
	resetDeadline  time.Time

	// Phân bổ điểm.
	plan            SkillPlan
	planStep        int
	stepDeadline    time.Time
	pointsBefore    int32
	levelBefore     int32
	expectedLevel   int32
	sawLevelEvent   bool
	sawPointEvent   bool
	lastPointSentAt time.Time
	firstPointSent  bool
	routeDeadline   time.Time
	auraSkillID     int32

	// Mật tịch.
	bookStage          skillBookStage
	bookWanted         gsitem.Template
	bookManual         gsfightplan.ManualRule
	bookEquippedID     uint32
	bookRequestID      string
	bookDeadline       time.Time
	bookRetries        int
	bookTrainRequestID string
	bookTrainBaseline  uint64
	bookTrainItemID    uint32
	bookTrainSkills    []bookTrainSkillBaseline
	bookTrainReceipt   bookTrainReceiptKind
	bookTrainRetries   int
	bookTrainDeadline  time.Time
	bookTrained        bool
	bookDeferredUntil  time.Time
	bookUseResultSeen  bool
	bookUseAccepted    bool

	// Trận pháp.
	formationStage         skillFormationStage
	formationRequest       string
	formationGrantAt       time.Time
	formationGrantRevision uint64
	formationDeadline      time.Time
	formationRetries       int
	formationRetryLevel    byte
	formationRetryAt       time.Time
	lastFormationLog       time.Time

	// Native item switches are one transaction spanning result 126 through
	// terminal 141. Keep both exact item identities and the original source
	// coordinates until the terminal marker drains the operation.
	itemSwitchPick     gsitem.Item
	itemSwitchDropID   uint32
	itemSwitchSlot     uint8
	itemSwitchRevision uint64
	itemSwitchSeen     bool
	itemSwitchResult   gsitem.SwitchResult
	itemSwitchRecovery string

	// Allocation admission is deliberately separate from the item arbiter. A
	// queued planner keeps its old skill table and may continue combat; only an
	// admitted planner is allowed to reset it.
	allocationToken    uint64
	allocationQueued   bool
	allocationHeld     bool
	allocationQueuedAt time.Time
	allocationSpent    int32
}

// NewSkillPlanner tạo máy trạng thái phân bổ cho một bot.
func NewSkillPlanner(config Config, log *botlog.Logger, send Sender, quiesce SkillCombatQuiesce,
	character *gschar.Tracker, tasks *gstask.Tracker, skills *gsskill.Tracker,
	inventory *gsitem.Inventory, operations AdminOperations, granter ItemGranter,
	limiter *OperationLimiter, role string) *SkillPlanner {

	return &SkillPlanner{
		role:                role,
		log:                 log,
		config:              config,
		quiesce:             quiesce,
		character:           character,
		tasks:               tasks,
		skills:              skills,
		inventory:           inventory,
		operations:          operations,
		granter:             granter,
		limiter:             limiter,
		send:                send,
		budget:              GetProcessSkillPointBudget(config.SkillPointBudgetPerSecond, config.SkillAllocationScope),
		allocationAdmission: GetProcessSkillAllocationAdmission(config.SkillAllocationScope),
		state:               SkillPlannerIDLE,
	}
}

// Blocking cho biết máy đang chạy một lần tẩy tủy + phân bổ — combat và các
// workflow khác phải đứng ngoài.
func (p *SkillPlanner) Blocking() bool {
	return p != nil && p.state != SkillPlannerIDLE && p.state != SkillPlannerWaitAdmission &&
		(p.state != SkillPlannerFailedSafe || p.dangerous)
}

// Tick chạy một nhịp của máy trạng thái. Trả về true nghĩa là bot phải đứng
// yên trong nhịp này (đang giữ quyền).
func (p *SkillPlanner) Tick(now time.Time, sessionGeneration uint64) bool {
	if p == nil {
		return false
	}
	if p.character == nil || p.skills == nil {
		return false
	}
	p.sessionGen = sessionGeneration
	// Đứt phiên: gsskill.Tracker bị xoá sạch theo generation mới. Bỏ cuộc chạy
	// đang dở, nhịp sau IDLE sẽ đánh giá lại từ trạng thái mới.
	if p.generation != 0 && sessionGeneration != 0 && p.generation != sessionGeneration {
		p.abortRun(now, "session_generation_changed")
	}
	if p.allocationHeld && !p.allocationAdmission.Poll(p.allocationToken, now) {
		p.failSafe(now, "ALLOC_ADMISSION_LOST", "process_wide_lease_expired",
			p.dangerous || p.resetRequestID != "")
		return p.holdStill()
	}
	if p.state != SkillPlannerIDLE {
		p.pauseWhileDead(now)
	}
	if p.state != SkillPlannerIDLE && p.state != SkillPlannerFailedSafe && p.quiesce != nil {
		safe, known := p.quiesce.SkillPlannerSafeZone()
		if !known || !safe {
			if _, waiting := p.pendingEquip(); waiting && p.itemSwitchPick.ID != 0 {
				// A sent native switch still owns terminal 141. Releasing the item
				// lane here would let its late terminal end a newer transaction.
				p.requestPendingEquipRecovery(now, "equip_safe_zone_lost")
				return p.holdStill()
			}
			// Khi reset đã được gửi, server có thể đã áp dụng dù biên nhận chưa
			// tới. Giữ nguyên FSM và đứng yên cho tới khi trở lại khu an toàn.
			if !p.dangerous && p.resetRequestID == "" {
				p.abortRun(now, "safe_zone_unavailable")
			}
			return p.holdStill()
		}
	}
	if p.state != SkillPlannerIDLE {
		if !p.tickStateMachine(now) {
			return false
		}
	}
	if p.state == SkillPlannerIDLE {
		p.tickIDLE(now)
	}
	return p.holdStill()
}

// holdStill cho biết bot phải đứng yên trong nhịp này.
//
// FAILED_SAFE TRƯỚC tẩy tủy không giữ bot (an toàn để chơi tiếp, thử lại sau
// backoff); FAILED_SAFE SAU tẩy tủy thì giữ đứng yên — thà đứng yên còn hơn
// đánh với bảng kỹ năng nửa chừng.
// Handle consumes both layers emitted by book AutoEquip: the outer use result
// (140) and the native switch transaction (126/141). Formation uses the same
// switch transaction fence without an outer use result.
func (p *SkillPlanner) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if p == nil || p.inventory == nil {
		return false
	}
	slot, waiting := p.pendingEquip()
	if !waiting || p.itemSwitchPick.ID == 0 || p.itemSwitchSlot != slot {
		return false
	}
	if p.state == SkillPlannerBookEnsure && p.bookStage == bookStageWaitEquip &&
		packet.Protocol == gsitem.ProtocolUseResult {
		return p.handleBookUseResult(packet, now)
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			p.requestPendingEquipRecovery(now, "equip_malformed_result")
			return true
		}
		if !p.matchesPendingEquipResult(result) {
			p.requestPendingEquipRecovery(now, "equip_result_endpoint_mismatch")
			return true
		}
		if p.itemSwitchSeen {
			if result != p.itemSwitchResult {
				p.requestPendingEquipRecovery(now, "equip_contradictory_result")
				return true
			}
			if result.Success {
				p.reconcilePendingEquip()
			}
			return true
		}
		p.itemSwitchSeen = true
		p.itemSwitchResult = result
		p.armPendingEquipTerminalDeadline(now)
		reconciled, confirmed := gsitem.SwitchConflict, false
		if result.Success {
			reconciled, confirmed = p.reconcilePendingEquip()
		}
		p.log.Event("SKILL_ITEM_SWITCH_RECEIPT", "item_id", p.itemSwitchPick.ID,
			"replaces_item_id", p.itemSwitchDropID, "slot", gsitem.SlotName(slot),
			"success", result.Success, "reconcile", reconciled,
			"confirmed", confirmed, "outbound", false)
		return true
	case gsitem.ProtocolSwitchEnd:
		switch {
		case p.itemSwitchRecovery != "":
			return true
		case !p.itemSwitchSeen:
			p.finishPendingEquip(now, false, "equip_result_missing")
		case !p.itemSwitchResult.Success:
			p.finishPendingEquip(now, false, "equip_rejected")
		default:
			reconciled, confirmed := p.reconcilePendingEquip()
			if reconciled == gsitem.SwitchConflict || !confirmed {
				p.requestPendingEquipRecovery(now, "equip_reconcile_conflict")
				return true
			}
			p.log.Event("SKILL_ITEM_SWITCH_CONFIRMED", "item_id", p.itemSwitchPick.ID,
				"replaces_item_id", p.itemSwitchDropID, "slot", gsitem.SlotName(slot),
				"reconcile", reconciled, "outbound", false)
			p.confirmPendingEquip(now)
		}
		return true
	default:
		return false
	}
}

func (p *SkillPlanner) handleBookUseResult(packet gsprotocol.Packet, now time.Time) bool {
	if packet.Protocol != gsitem.ProtocolUseResult {
		return false
	}
	if len(packet.Payload) != 6 || packet.Payload[0] != gsitem.ProtocolUseResult {
		p.requestPendingEquipRecovery(now, "book_use_malformed_result")
		return true
	}
	itemID := gsprotocol.U32(packet.Payload, 1)
	if itemID != p.itemSwitchPick.ID {
		return false
	}
	accepted := packet.Payload[5] != 0
	if p.bookUseResultSeen && p.bookUseAccepted != accepted {
		p.requestPendingEquipRecovery(now, "book_use_contradictory_result")
		return true
	}
	p.bookUseResultSeen = true
	p.bookUseAccepted = accepted
	p.log.Event("SKILL_BOOK_USE_RESULT", "item_id", itemID, "accepted", accepted,
		"inventory_revision", p.inventory.Revision(), "outbound", false)
	if p.confirmBookUsePostcondition(now) {
		return true
	}
	if p.itemSwitchRecovery != "" {
		return true
	}
	if !accepted {
		p.finishBookDeferred(now, "book_equip_rejected", skillPlannerBookRetryDelay)
	}
	return true
}

func (p *SkillPlanner) confirmBookUsePostcondition(now time.Time) bool {
	if p == nil || p.inventory == nil || p.itemSwitchPick.ID == 0 ||
		p.inventory.Revision() <= p.itemSwitchRevision ||
		!p.exactBookEquipped(p.itemSwitchPick.ID) {
		return false
	}
	if p.bookUseResultSeen && !p.bookUseAccepted {
		p.requestPendingEquipRecovery(now, "book_use_result_postcondition_conflict")
		return false
	}
	p.log.Event("SKILL_BOOK_EQUIP_CONFIRMED", "item_id", p.itemSwitchPick.ID,
		"receipt_seen", p.bookUseResultSeen, "inventory_revision", p.inventory.Revision(),
		"outbound", false)
	p.confirmPendingEquip(now)
	return true
}

func (p *SkillPlanner) pendingEquip() (uint8, bool) {
	switch {
	case p.state == SkillPlannerBookEnsure && p.bookStage == bookStageWaitEquip:
		return gsitem.SlotBook, true
	case p.state == SkillPlannerFormationEnsure && p.formationStage == formationStageWaitEquip:
		return gsitem.SlotZhen, true
	default:
		return 0, false
	}
}

// finishPendingEquip đóng một lượt trang bị mật tịch / trận pháp.
//
// Thất bại ở đây đi qua đường HOÃN chứ không phải đường chốt-vĩnh-viễn, và đó
// là chỗ sửa của lỗi "nhân vật đập đồ chế đồ xong mà thiếu trận pháp với bí
// kíp". Đường cũ gọi thẳng finishBook/finishFormation với done=false, mà hai
// hàm đó đặt bookFailedLevel/formationFailedLevel = cấp hiện tại — và cổng vào
// lại ở tickIdle đọc đúng hai biến đó (`p.bookFailedLevel != state.Level`). Một
// lần hỏng phục hồi trang bị là nhân vật KHÔNG BAO GIỜ thử lại bí kíp hay trận
// pháp nữa cho tới khi lên cấp.
//
// Hậu quả không dừng ở chỗ thiếu hai món: requiredEventEquipmentBlockReason vẫn
// trả event_manual_missing / event_formation_missing mãi mãi, nên
// FUTURE_TRAIN_MOVE_ROUTE đứng ở WAITING_EXTERNAL và nhân vật đứng im — đúng
// hiện tượng của ShaoKahn trên log 24/08/2026.
func (p *SkillPlanner) finishPendingEquip(now time.Time, success bool, reason string) {
	p.clearPendingEquip()
	if p.state == SkillPlannerBookEnsure {
		if success {
			p.finishBook(now, true, reason)
			return
		}
		p.finishBookDeferred(now, reason, skillPlannerBookRetryDelay)
		return
	}
	if success {
		p.finishFormation(now, true, reason)
		return
	}
	p.finishFormationDeferred(now, reason)
}

func (p *SkillPlanner) confirmPendingEquip(now time.Time) {
	state := p.state
	itemID := p.itemSwitchPick.ID
	p.clearPendingEquip()
	if state == SkillPlannerBookEnsure {
		p.bookEquippedID = itemID
		// AutoEquip completes through use-result plus the inventory postcondition.
		// Training is a separate server-owned operation.
		p.bookStage = bookStageNone
		return
	}
	p.log.Event("SKILL_FORMATION_EQUIP_CONFIRMED", "item_id", itemID,
		"slot", gsitem.SlotName(gsitem.SlotZhen), "outbound", false)
	p.finishFormation(now, true, "equipped")
}

func (p *SkillPlanner) beginPendingEquip(pick gsitem.Item, dropID uint32, slot uint8, revision uint64) {
	p.itemSwitchPick = pick
	p.itemSwitchDropID = dropID
	p.itemSwitchSlot = slot
	p.itemSwitchRevision = revision
	p.itemSwitchSeen = false
	p.itemSwitchResult = gsitem.SwitchResult{}
	p.itemSwitchRecovery = ""
	p.bookUseResultSeen = false
	p.bookUseAccepted = false
}

func (p *SkillPlanner) armPendingEquipTerminalDeadline(now time.Time) {
	switch {
	case p.state == SkillPlannerBookEnsure && p.bookStage == bookStageWaitEquip:
		p.bookDeadline = now.Add(skillPlannerItemTimeout)
	case p.state == SkillPlannerFormationEnsure && p.formationStage == formationStageWaitEquip:
		p.formationDeadline = now.Add(skillPlannerItemTimeout)
	}
}

func (p *SkillPlanner) clearPendingEquip() {
	p.itemSwitchPick = gsitem.Item{}
	p.itemSwitchDropID = 0
	p.itemSwitchSlot = 0
	p.itemSwitchRevision = 0
	p.itemSwitchSeen = false
	p.itemSwitchResult = gsitem.SwitchResult{}
	p.itemSwitchRecovery = ""
	p.bookUseResultSeen = false
	p.bookUseAccepted = false
}

func (p *SkillPlanner) matchesPendingEquipResult(result gsitem.SwitchResult) bool {
	return result.PickRoom == p.itemSwitchPick.Room && result.PickX == p.itemSwitchPick.X &&
		result.PickY == p.itemSwitchPick.Y && result.DropRoom == gsitem.RoomEquip &&
		result.DropX == p.itemSwitchSlot && result.DropY == 0
}

func (p *SkillPlanner) reconcilePendingEquip() (gsitem.SwitchReconcileResult, bool) {
	if p.inventory == nil || !p.itemSwitchSeen || !p.itemSwitchResult.Success ||
		p.itemSwitchPick.ID == 0 {
		return gsitem.SwitchConflict, false
	}
	reconciled := p.inventory.ReconcileEquipResult(p.itemSwitchResult,
		p.itemSwitchPick.ID, p.itemSwitchDropID)
	if reconciled == gsitem.SwitchConflict {
		return reconciled, false
	}
	confirmed := p.inventory.EquipTransactionConfirmed(p.itemSwitchPick.ID,
		p.itemSwitchDropID, p.itemSwitchPick.Room, p.itemSwitchPick.X,
		p.itemSwitchPick.Y, p.itemSwitchSlot)
	return reconciled, confirmed
}

func (p *SkillPlanner) requestPendingEquipRecovery(now time.Time, reason string) {
	if p == nil || p.itemSwitchRecovery != "" {
		return
	}
	p.itemSwitchRecovery = reason
	p.recoveryRequested = true
	p.log.Error("SKILL_ITEM_SWITCH_RECOVERY_REQUIRED", "reason", reason,
		"item_id", p.itemSwitchPick.ID, "replaces_item_id", p.itemSwitchDropID,
		"slot", gsitem.SlotName(p.itemSwitchSlot),
		"send_revision", p.itemSwitchRevision,
		"inventory_revision", p.inventory.Revision(), "outbound", false)
	if p.quiesce != nil {
		p.quiesce.SkillPlannerRequestRecovery(reason)
	}
}

func (p *SkillPlanner) holdStill() bool {
	if p.state == SkillPlannerIDLE || p.state == SkillPlannerWaitAdmission ||
		p.state == SkillPlannerFailedSafe && !p.dangerous {
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// IDLE — đánh giá kích hoạt
// ---------------------------------------------------------------------------

// tickIDLE đánh giá xem có cần chạy một lần tẩy tủy + phân bổ không.
//
// Kích hoạt (spec 03 §3.2): lên cấp, quest 110 vừa mở, mới vào game mà bảng
// chưa khớp digest, build_version đổi. Vì solver là hàm thuần của trạng thái
// THẬT nên mọi kích hoạt trên đều hiện ra giống nhau: kế hoạch từ trạng thái
// thật có steps > 0 (còn thiếu) hoặc có ô trên target (đổi build — phải hạ).
func (p *SkillPlanner) tickIDLE(now time.Time) {
	state := p.character.State()
	if !state.HasCurPlayer || state.Faction == 0 || state.Route == 0 || !state.HasLevel {
		p.guardSummary(now, "identity_incomplete",
			"has_player", state.HasCurPlayer, "faction", state.Faction,
			"route", state.Route, "level_known", state.HasLevel)
		return
	}
	if state.HasLife && state.CurrentLife == 0 {
		p.guardSummary(now, "character_dead", "level", state.Level)
		return // chết thì đợi hồi sinh rồi mới tính
	}
	// Ngoài khu an toàn (PK bật) không kích hoạt tẩy tủy / mật tịch / trận pháp:
	// bot phải ưu tiên giao tranh, các chức năng phi chiến đấu đợi về thành.
	if p.quiesce != nil {
		if safe, known := p.quiesce.SkillPlannerSafeZone(); !known || !safe {
			reason := "safe_zone_required"
			if !known {
				reason = "safe_zone_unknown"
			}
			p.guardSummary(now, reason, "safe", safe, "known", known)
			return
		}
	}
	if !p.config.ProgressionAllocateEnabled {
		if p.tickStandaloneProgression(now, state) {
			return
		}
		p.guardSummary(now, "allocation_disabled")
		return
	}
	if p.nextEvalAt.After(now) {
		p.guardSummary(now, "retry_backoff", "retry_in_ms", p.nextEvalAt.Sub(now).Milliseconds())
		return
	}
	if state.Level < 10 {
		p.guardSummary(now, "level_below_minimum", "level", state.Level)
		return // quá thấp — tẩy tủy chưa có ý nghĩa
	}
	quest110 := p.quest110Done()
	snapshot := p.skills.Snapshot()
	ready := snapshot.Known && snapshot.PointsKnown
	key := fmt.Sprintf("l=%d|q=%t|r=%d|%t", state.Level, quest110, snapshot.ContentRevision, ready)
	if key == p.changeKey && now.Sub(p.lastEvalAt) < skillPlannerSafeBackoff {
		if !ready {
			p.guardSummary(now, "skill_snapshot_incomplete", "skills_known", snapshot.Known,
				"points_known", snapshot.PointsKnown, "skill_count", len(snapshot.Skills),
				"generation", snapshot.Generation)
			p.recoverGuardTimeout(now, "ALLOC_INITIAL_SNAPSHOT_TIMEOUT")
			return
		}
		p.guardSummary(now, "evaluation_unchanged", "level", state.Level,
			"skills_known", snapshot.Known, "points_known", snapshot.PointsKnown,
			"content_revision", snapshot.ContentRevision)
		return
	}
	p.changeKey = key
	p.lastEvalAt = now
	if !ready {
		p.guardSummary(now, "skill_snapshot_incomplete", "skills_known", snapshot.Known,
			"points_known", snapshot.PointsKnown, "skill_count", len(snapshot.Skills),
			"generation", snapshot.Generation)
		p.recoverGuardTimeout(now, "ALLOC_INITIAL_SNAPSHOT_TIMEOUT")
		return
	}
	data := gsfightplan.Canonical()
	plan := SolveSkillPlan(data, state.Faction, state.Route, state.Level, quest110,
		skillLevels(snapshot), snapshot.RemainingPoints)
	if plan.Blocked == SkillPlanBlockedRouteUnsupported {
		// "Nhánh không có chính sách" là KẾT LUẬN CUỐI CÙNG, không phải một lượt
		// đánh giá còn dở — phải ghim resolvedKey y như nhánh allocation_satisfied.
		//
		// Bản trước return trắng. resolvedKey vì thế ở nguyên giá trị cũ, nên
		// MandatoryPending (so key với resolvedKey) trả true VĨNH VIỄN, và
		// BlocksNewItemWork theo đó cũng true vĩnh viễn. Hậu quả không nằm ở
		// planner mà ở bộ lập lịch: runOneReconciled với blockNewItems bỏ qua MỌI
		// tác vụ READY có khai báo LeaseItem, tức nhân vật vĩnh viễn không
		// AUTO_ACCEPT_NORMAL_TEAM, không CRAFT_CURRENT_LEVEL_EQUIPMENT, không
		// EQUIP_NEW_EQUIPMENT, không RETURN_TO_HOME_MAP. Cùng lúc
		// FUTURE_COMBAT_* nằm PARKED mandatory_skill_planner_pending nên nó cũng
		// không đánh.
		//
		// Đo trên log 31/08/2026: Heimdall (7a331bd878ce, Võ Đang route 2 —
		// route_key 9:2 nằm trọn trong UnsupportedCatalog nên không có BuildRule
		// nào) chạy 0 step trong 11/13 cửa sổ BOT_STATS 60 giây liên tiếp, trong
		// khi AUTO_ACCEPT_NORMAL_TEAM đứng READY 8 phút và
		// CRAFT_CURRENT_LEVEL_EQUIPMENT đứng READY 12 phút. Nó nhận 12 lời mời
		// vào PT của ThorOdinson mà không trả lời cái nào, nên PT 50 chỉ đi luyện
		// cấp với 4/6 người; và vì không chế/không cường hoá được nên tài phú
		// không nhích, phi phong dừng ở bậc đầu.
		//
		// Sáu nhánh 1:2, 2:2, 3:1, 5:1, 8:1 và 9:2 đều không có chính sách trong
		// bảng sinh tự động. Không cộng điểm cho chúng vẫn đúng — thứ phải sửa là
		// việc một kết luận DỮ LIỆU biến thành cái chốt chặn cả nhân vật.
		p.resolvedKey = key
		p.guardSummary(now, "route_unsupported", "route_key", plan.RouteKey,
			"level", state.Level)
		// Bí kíp và trận pháp KHÔNG phụ thuộc bảng cộng điểm, nên nhánh không có
		// chính sách vẫn phải chạy tiếp phần tiến độ đứng riêng đó.
		p.tickStandaloneProgression(now, state)
		return // nhánh chưa có chính sách — không cộng điểm
	}
	if len(plan.Steps) == 0 && !overAllocated(plan, snapshot) {
		p.resolvedKey = key
		p.guardSummary(now, "allocation_satisfied", "route_key", plan.RouteKey,
			"level", state.Level, "remaining_points", snapshot.RemainingPoints,
			"plan_hash", plan.PlanHash)
		p.tickStandaloneProgression(now, state)
		return // bảng đã khớp — không cần làm gì
	}
	p.clearGuard()
	// Queue before quiescing/resetting. While another bot owns the process-wide
	// lane this bot keeps its old allocation and remains available to combat.
	p.queueRun(now, "plan_mismatch", state, snapshot)
}

func (p *SkillPlanner) tickStandaloneProgression(now time.Time, state gschar.State) bool {
	stage, ready, coordinated := p.progressionStage()
	if coordinated {
		if !ready {
			return false
		}
		// "Từ bước này TRỞ ĐI", không phải "đúng bước này".
		//
		// Với dấu bằng, bí kíp và trận pháp chỉ có đúng một cửa 120 giây mỗi
		// phiên — ngắn hơn cả lần thử lại đầu tiên (skillPlannerBookRetryDelay =
		// 2 phút). Một lần mua hụt là mất luôn món đó tới hết phiên, rồi
		// requiredEventEquipmentBlockReason báo event_manual_missing suốt 15 phút
		// cho tới khi cổng luyện cấp bỏ cuộc. Đó đúng là "EnyaGeil không có mật
		// tịch" và "Shinnok không có trận".
		if stage < progressionWaveBook {
			return false
		}
		if p.config.ProgressionBookEnabled && p.bookLevel < state.Level && state.Level >= 20 &&
			p.bookFailedLevel != state.Level && p.bookRetryDue(state.Level, now) {
			p.latchStandaloneIdentity(state)
			p.enterBookEnsure(now)
			return true
		}
		if stage >= progressionWaveFormation &&
			p.config.ProgressionFormationEnabled && p.formationLevel < state.Level && state.Level >= 50 &&
			p.formationFailedLevel != state.Level && p.formationRetryDue(state.Level, now) {
			p.latchStandaloneIdentity(state)
			p.enterFormationEnsure(now)
			return true
		}
		return false
	}
	if p.config.ProgressionBookEnabled && p.bookLevel < state.Level && state.Level >= 20 &&
		p.bookFailedLevel != state.Level && p.bookRetryDue(state.Level, now) {
		p.latchStandaloneIdentity(state)
		p.enterBookEnsure(now)
		return true
	}
	if p.config.ProgressionFormationEnabled && p.formationLevel < state.Level && state.Level >= 50 &&
		p.formationFailedLevel != state.Level && p.formationRetryDue(state.Level, now) {
		p.latchStandaloneIdentity(state)
		p.enterFormationEnsure(now)
		return true
	}
	return false
}

func (p *SkillPlanner) progressionStage() (progressionWaveStage, bool, bool) {
	if p == nil || p.quiesce == nil {
		return 0, false, false
	}
	stage, ready := p.quiesce.SkillPlannerProgressionStage()
	return stage, ready, stage != 0
}

// WakeProgression bypasses the unchanged-snapshot debounce when this character
// enters a new book or formation stage.
func (p *SkillPlanner) WakeProgression(_ time.Time) {
	if p == nil {
		return
	}
	p.changeKey = ""
	p.lastEvalAt = time.Time{}
	p.nextEvalAt = time.Time{}
}

func (p *SkillPlanner) latchStandaloneIdentity(state gschar.State) {
	p.generation = p.sessionGen
	p.resolvedKey = ""
	p.faction = state.Faction
	p.route = state.Route
	p.level = state.Level
	p.quest110 = p.quest110Done()
	// Standalone book/formation work has not reset the skill table. A receipt
	// retained from an older allocation cycle must not make this run dangerous.
	p.dangerous = false
	p.resetRequestID = ""
}

func (p *SkillPlanner) quest110Done() bool {
	if p.tasks == nil {
		return false
	}
	value, known := p.tasks.Value(taskIDQuest110)
	return known && value >= 1
}

func (p *SkillPlanner) rechargeTaskValue() (int32, bool) {
	if p.tasks == nil {
		return 0, false
	}
	return p.tasks.Value(taskIDRecharge)
}

func (p *SkillPlanner) bookRetryDue(level byte, now time.Time) bool {
	if p.bookRetryLevel != level || p.bookRetryAt.IsZero() {
		return true
	}
	value, known := p.rechargeTaskValue()
	if known != p.bookGateKnown || known && value != p.bookGateValue {
		p.bookRetryAt = time.Time{}
		return true
	}
	return !now.Before(p.bookRetryAt)
}

func (p *SkillPlanner) queueRun(now time.Time, reason string, state gschar.State,
	snapshot gsskill.Snapshot) {

	p.generation = p.sessionGen
	p.faction = state.Faction
	p.route = state.Route
	p.level = state.Level
	p.quest110 = p.quest110Done()
	p.stateReason = reason
	// The previous digest is no longer authoritative once a new allocation is
	// queued. Keep MandatoryPending true until the post-run snapshot is checked.
	p.resolvedKey = ""
	p.allocationSpent = skillAllocationSpent(state.Level, snapshot.RemainingPoints)
	p.allocationQueuedAt = now
	p.allocationToken, p.allocationHeld = p.allocationAdmission.Enqueue(
		p.role, p.allocationSpent, now)
	p.allocationQueued = !p.allocationHeld
	if p.allocationHeld {
		p.log.Event("SKILL_ALLOC_ADMISSION_GRANTED", "spent", p.allocationSpent,
			"wait_ms", int64(0), "outbound", false)
		p.beginRun(now, reason, state)
		return
	}
	p.setState(now, SkillPlannerWaitAdmission)
	p.log.Event("SKILL_ALLOC_ADMISSION_QUEUED", "spent", p.allocationSpent,
		"outbound", false)
}

// tickWaitAdmission polls without blocking combat or item workflows. Identity
// changes cancel the stale request so a later IDLE evaluation can enqueue with
// the correct level and fairness key.
func (p *SkillPlanner) tickWaitAdmission(now time.Time, state gschar.State) {
	if !state.HasCurPlayer || !state.HasLevel || state.Faction == 0 || state.Route == 0 ||
		state.Level != p.level || state.Faction != p.faction || state.Route != p.route {
		p.releaseAllocationAdmission(now)
		p.changeKey = ""
		p.setState(now, SkillPlannerIDLE)
		return
	}
	if !p.allocationAdmission.Poll(p.allocationToken, now) {
		if p.allocationAdmission.Contains(p.allocationToken, now) {
			return
		}
		waited := now.Sub(p.allocationQueuedAt)
		p.log.Error("SKILL_ALLOC_ADMISSION_LOST",
			"spent", p.allocationSpent,
			"waited_seconds", int(waited.Seconds()),
			"action", "requeue_missing_token", "outbound", false)
		p.allocationQueuedAt = now
		p.allocationToken, p.allocationHeld = p.allocationAdmission.Enqueue(
			p.role, p.allocationSpent, now)
		p.allocationQueued = !p.allocationHeld
		if p.allocationHeld {
			p.log.Event("SKILL_ALLOC_ADMISSION_GRANTED", "spent", p.allocationSpent,
				"wait_ms", int64(0), "outbound", false)
			p.beginRun(now, p.stateReason, state)
		}
		return
	}
	p.allocationQueued = false
	p.allocationHeld = true
	p.log.Event("SKILL_ALLOC_ADMISSION_GRANTED", "spent", p.allocationSpent,
		"wait_ms", now.Sub(p.allocationQueuedAt).Milliseconds(), "outbound", false)
	p.beginRun(now, p.stateReason, state)
}

// beginRun chốt ảnh chụp kích hoạt và vào TRIGGERED.
func (p *SkillPlanner) beginRun(now time.Time, reason string, state gschar.State) {
	p.generation = p.sessionGen
	p.faction = state.Faction
	p.route = state.Route
	p.level = state.Level
	p.resetGeneration = p.nextResetGeneration(now, state.Level)
	p.quest110 = p.quest110Done()
	p.dangerous = false
	p.failureCode = ""
	p.resetRequestID = ""
	p.resetAttempts = 0
	p.pauseStart = time.Time{}
	p.stateReason = reason
	p.setState(now, SkillPlannerTriggered)
	p.log.Event("SKILL_ALLOC_TRIGGERED", "reason", reason, "faction", p.faction,
		"route", p.route, "level", p.level, "quest110", p.quest110, "outbound", false)
}

// ---------------------------------------------------------------------------
// Các trạng thái chạy
// ---------------------------------------------------------------------------

func (p *SkillPlanner) tickStateMachine(now time.Time) bool {
	snapshot := p.skills.Snapshot()
	state := p.character.State()
	// Chết thì đứng yên, không tiến state, không tính hạn chót — pauseWhileDead
	// đã cộng bù thời gian chết vào các hạn chót khi hồi sinh.
	if state.HasLife && state.CurrentLife == 0 {
		return true
	}
	switch p.state {
	case SkillPlannerTriggered:
		p.tickTriggered(now, state)
	case SkillPlannerWaitAdmission:
		p.tickWaitAdmission(now, state)
	case SkillPlannerQuiesceCombat:
		p.tickQuiesce(now)
	case SkillPlannerWaitSnapshot:
		p.tickWaitSnapshot(now, snapshot)
	case SkillPlannerRequestReset:
		p.tickRequestReset(now, snapshot)
	case SkillPlannerWaitResetReceipt:
		p.tickWaitResetReceipt(now, snapshot)
	case SkillPlannerWaitResetState:
		p.tickWaitResetState(now, snapshot)
	case SkillPlannerPlan:
		p.tickPlan(now, snapshot)
	case SkillPlannerSendPoint:
		p.tickSendPoint(now, snapshot)
	case SkillPlannerWaitPointState:
		p.tickWaitPointState(now, snapshot)
	case SkillPlannerWaitRouteCommit:
		p.tickWaitRouteCommit(now, state)
	case SkillPlannerReapplyAura:
		p.tickReapplyAura(now, snapshot)
	case SkillPlannerVerifyDigest:
		p.tickVerifyDigest(now, snapshot)
	case SkillPlannerResume:
		p.tickResume(now)
	case SkillPlannerBookEnsure:
		p.tickBookEnsure(now)
	case SkillPlannerFormationEnsure:
		p.tickFormationEnsure(now)
	case SkillPlannerFailedSafe:
		p.tickFailedSafe(now)
	}
	return true
}

// pauseWhileDead treo các hạn chót khi nhân vật chết: spec 03 §3.3 yêu cầu
// "đang chết thì chờ hồi sinh" — chết lâu không được tính là lỗi thời gian.
func (p *SkillPlanner) pauseWhileDead(now time.Time) {
	state := p.character.State()
	dead := state.HasLife && state.CurrentLife == 0
	if dead && p.pauseStart.IsZero() {
		p.pauseStart = now
		return
	}
	if !dead && !p.pauseStart.IsZero() {
		deadSpan := now.Sub(p.pauseStart)
		p.pauseStart = time.Time{}
		if deadSpan > 0 {
			p.stateEnteredAt = p.stateEnteredAt.Add(deadSpan)
			p.stepDeadline = p.stepDeadline.Add(deadSpan)
			p.routeDeadline = p.routeDeadline.Add(deadSpan)
			p.resetDeadline = p.resetDeadline.Add(deadSpan)
			p.bookDeadline = p.bookDeadline.Add(deadSpan)
			p.bookTrainDeadline = p.bookTrainDeadline.Add(deadSpan)
			p.formationDeadline = p.formationDeadline.Add(deadSpan)
		}
	}
}

// tickTriggered gộp kích hoạt (spec 03 §3.2): nếu cấp/phái/hệ đổi giữa chừng
// thì chụp lại ảnh mới, kéo dài chạy chứ không chồng hai lần tẩy tủy.
func (p *SkillPlanner) tickTriggered(now time.Time, state gschar.State) {
	changed := state.Level != p.level || state.Faction != p.faction || state.Route != p.route
	if changed && state.HasLevel && state.Faction != 0 && state.Route != 0 {
		p.level = state.Level
		p.faction = state.Faction
		p.route = state.Route
		p.quest110 = p.quest110Done()
		p.resetAttempts = 0
		p.log.Event("SKILL_ALLOC_TRIGGER_REFRESHED", "faction", p.faction, "route", p.route,
			"level", p.level, "outbound", false)
	}
	p.setState(now, SkillPlannerQuiesceCombat)
}

// tickQuiesce dọn sân trước khi tẩy (spec 03 §3.3): chờ cast bay kết thúc,
// chờ không còn terminal chưa xử lý.
func (p *SkillPlanner) tickQuiesce(now time.Time) {
	if p.quiesce != nil && p.quiesce.SkillPlannerCastSettled() {
		p.setState(now, SkillPlannerWaitSnapshot)
		return
	}
	if now.Sub(p.stateEnteredAt) > skillPlannerCastTimeout {
		p.failSafe(now, "ALLOC_QUIESCE_TIMEOUT", "cast_still_flying", false)
		return
	}
	p.log.Debug("SKILL_ALLOC_QUIESCE", "reason", "cast_pending", "outbound", false)
}

// tickWaitSnapshot chờ một ảnh chụp kỹ năng nhất quán: đầy đủ và ĐỨNG YÊN
// một khoảng, để các đợt 217 rải rác không làm request reset dựa trên trạng
// thái nửa chừng.
func (p *SkillPlanner) tickWaitSnapshot(now time.Time, snapshot gsskill.Snapshot) {
	if !snapshot.Known || !snapshot.PointsKnown || !p.characterHasIdentity() {
		p.log.Debug("SKILL_ALLOC_WAIT_SNAPSHOT", "reason", "incomplete", "outbound", false)
		if now.Sub(p.stateEnteredAt) > skillPlannerSnapshotTimeout {
			p.failSafe(now, "ALLOC_SNAPSHOT_TIMEOUT", "skills_snapshot_incomplete", false)
		}
		return
	}
	if now.Sub(p.stateEnteredAt) < skillPlannerSnapshotSettle {
		return
	}
	p.setState(now, SkillPlannerRequestReset)
}

func (p *SkillPlanner) characterHasIdentity() bool {
	state := p.character.State()
	return state.HasCurPlayer && state.HasLevel && state.Faction != 0 && state.Route != 0
}

// tickRequestReset gửi typed operation RESET_SKILL_POINT qua bridge
// (spec 03 §3.4). expected_level là hàng rào quan trọng nhất phía server: nó
// chặn yêu cầu cũ tới muộn xoá sạch điểm ngay giữa trận.
func (p *SkillPlanner) tickRequestReset(now time.Time, snapshot gsskill.Snapshot) {
	if p.operations == nil {
		p.failSafe(now, "ALLOC_RESET_BRIDGE_UNAVAILABLE", "admin_bridge_nil", false)
		return
	}
	if p.resetAttempts >= skillPlannerMaxResetAttempts {
		p.failSafe(now, "ALLOC_RESET_EXHAUSTED", "reset_attempts_exhausted", false)
		return
	}
	p.resetAttempts++
	requestID, err := p.operations.RequestResetSkillPoint(p.role, p.level, p.faction, p.route,
		SkillPlanBuildVersion, p.bridgeGeneration(), now)
	if err != nil {
		p.log.Error("SKILL_ALLOC_RESET_REQUEST_FAILED", "error", err.Error(), "outbound", true)
		p.failSafe(now, "ALLOC_RESET_REQUEST_ERROR", err.Error(), false)
		return
	}
	p.resetRequestID = requestID
	p.resetDeadline = now.Add(p.receiptWait())
	p.setState(now, SkillPlannerWaitResetReceipt)
	p.log.Event("SKILL_ALLOC_RESET_REQUESTED", "request", requestID, "expected_level", p.level,
		"expected_faction", p.faction, "expected_route", p.route, "generation", p.bridgeGeneration(),
		"outbound", true)
}

// bridgeGeneration giữ nguyên cho mọi retry trong một lượt chạy. Cấp nhân vật
// chiếm phần cao và thời gian millisecond chiếm phần thấp, nên generation vẫn
// tăng qua restart mà không vượt miền số nguyên chính xác của Lua.
func (p *SkillPlanner) bridgeGeneration() uint64 {
	return p.resetGeneration
}

func (p *SkillPlanner) nextResetGeneration(now time.Time, level byte) uint64 {
	unixMillis := now.UnixMilli()
	if unixMillis < 0 {
		unixMillis = 0
	}
	candidate := uint64(level)*skillPlannerGenerationLevelScale +
		uint64(unixMillis)%skillPlannerGenerationLevelScale
	if candidate <= p.resetGeneration {
		candidate = p.resetGeneration + 1
	}
	return candidate
}

// tickWaitResetReceipt chờ biên nhận bridge. Biên nhận KHÔNG phải trạng thái
// game: applied/already_done mới sang WAIT_RESET_STATE, rejected là chết cứng.
func (p *SkillPlanner) tickWaitResetReceipt(now time.Time, snapshot gsskill.Snapshot) {
	status, detail, tracking := inspectAdminOperation(p.operations, p.resetRequestID)
	if tracking != adminOperationTrackingReceipt {
		if p.resetStateConfirmed(snapshot) {
			p.dangerous = true
			p.setState(now, SkillPlannerPlan)
			p.log.Event("SKILL_ALLOC_RESET_RECONCILED", "request", p.resetRequestID,
				"reason", "authoritative_state_without_receipt", "outbound", false)
			return
		}
		if tracking == adminOperationTrackingMissing && now.After(p.resetDeadline) {
			p.retryReset(now, "reset_receipt_timeout")
		}
		return
	}
	switch status {
	case "OK":
		p.dangerous = true
		p.setState(now, SkillPlannerWaitResetState)
		p.log.Event("SKILL_ALLOC_RESET_RECEIPT", "status", status, "detail", detail,
			"outbound", false)
	default:
		p.failSafe(now, "ALLOC_RESET_REJECTED", detail, false)
	}
}

// retryReset xin tẩy lại cùng generation — biên nhận bridge là idempotent nên
// xin lại cùng (role, expected_level, build_version, generation) không tẩy lần
// hai (spec 03 §3.4).
func (p *SkillPlanner) retryReset(now time.Time, reason string) {
	p.log.Event("SKILL_ALLOC_RESET_RETRY", "reason", reason, "attempts", p.resetAttempts,
		"outbound", false)
	if p.resetAttempts >= skillPlannerMaxResetAttempts {
		// Không có biên nhận không chứng minh server chưa áp dụng. Sau ít nhất
		// một request thành công, phải coi bảng kỹ năng là có thể đã bị reset.
		p.failSafe(now, "ALLOC_RESET_UNCONFIRMED", reason, p.resetRequestID != "")
		return
	}
	p.setState(now, SkillPlannerRequestReset)
}

// tickWaitResetState — CHỈ gói 217 mới chứng minh đã tẩy (spec 03 §3.5):
//
//   - môn phái không đổi;
//   - 217 sub 6 báo điểm còn lại TUYỆT ĐỐI (cấp − 1);
//   - mọi kỹ năng của nhánh đã biết đều về cấp 0.
//
// Hệ phái không bắt buộc về 0: nếu server giữ hệ phái sau ResetFightSkillPoint
// thì WAIT_ROUTE_COMMIT vẫn an toàn (đã đúng hệ — đi thẳng). Bắt buộc route=0
// có thể kẹt vĩnh viễn nếu bản server không xoá hệ phái.
func (p *SkillPlanner) tickWaitResetState(now time.Time, snapshot gsskill.Snapshot) {
	if !snapshot.Known || !snapshot.PointsKnown {
		p.log.Debug("SKILL_ALLOC_WAIT_RESET_STATE", "reason", "snapshot_incomplete", "outbound", false)
	} else {
		factionOK, pointsOK, levelsZero := p.resetStateParts(snapshot)
		if factionOK && pointsOK && levelsZero {
			p.setState(now, SkillPlannerPlan)
			p.log.Event("SKILL_ALLOC_RESET_CONFIRMED", "points", snapshot.RemainingPoints,
				"level", p.level, "outbound", false)
			return
		}
		p.log.Debug("SKILL_ALLOC_WAIT_RESET_STATE", "faction_ok", factionOK, "points_ok", pointsOK,
			"levels_zero", levelsZero, "points", snapshot.RemainingPoints, "outbound", false)
	}
	if now.Sub(p.stateEnteredAt) > 2*p.receiptWait() {
		p.retryReset(now, "reset_state_unconfirmed")
	}
}

// tickPlan chạy SkillSolver trên trạng thái SAU TẨY TỦY (cấp 0, điểm cấp − 1).
func (p *SkillPlanner) resetStateConfirmed(snapshot gsskill.Snapshot) bool {
	if !snapshot.Known || !snapshot.PointsKnown {
		return false
	}
	factionOK, pointsOK, levelsZero := p.resetStateParts(snapshot)
	return factionOK && pointsOK && levelsZero
}

func (p *SkillPlanner) resetStateParts(snapshot gsskill.Snapshot) (bool, bool, bool) {
	factionOK := p.character.State().Faction == p.faction
	pointsOK := snapshot.RemainingPoints == int32(p.level)-1
	levelsZero := allRouteSkillsZero(snapshot, p.faction, p.route)
	return factionOK, pointsOK, levelsZero
}

func (p *SkillPlanner) tickPlan(now time.Time, snapshot gsskill.Snapshot) {
	data := gsfightplan.Canonical()
	p.plan = SolveSkillPlan(data, p.faction, p.route, p.level, p.quest110,
		skillLevels(snapshot), snapshot.RemainingPoints)
	if p.plan.Blocked == SkillPlanBlockedRouteUnsupported {
		p.failSafe(now, "ALLOC_PLAN_ROUTE_UNSUPPORTED", p.plan.RouteKey, true)
		return
	}
	p.planStep = 0
	p.firstPointSent = false
	if len(p.plan.Steps) == 0 {
		p.setState(now, SkillPlannerVerifyDigest)
		return
	}
	p.log.Event("SKILL_ALLOC_PLAN", "steps", len(p.plan.Steps), "blocked", p.plan.Blocked,
		"hash", p.plan.PlanHash, "points", snapshot.RemainingPoints, "outbound", false)
	p.setState(now, SkillPlannerSendPoint)
}

// tickSendPoint gửi MỘT gói cộng điểm (spec 03 §3.6). Chỉ một yêu cầu đang
// bay; nhịp 120 ms mỗi bot + token bucket toàn tiến trình.
func (p *SkillPlanner) tickSendPoint(now time.Time, snapshot gsskill.Snapshot) {
	if p.planStep >= len(p.plan.Steps) {
		if p.firstPointSent {
			p.setState(now, SkillPlannerReapplyAura)
			return
		}
		// Không có step nào nhưng chưa qua WAIT_ROUTE_COMMIT: đi thẳng.
		p.setState(now, SkillPlannerWaitRouteCommit)
		return
	}
	step := p.plan.Steps[p.planStep]
	// Trần 120 ms mỗi bot kiểm TRƯỚC, rồi mới tới token bucket toàn tiến
	// trình — nhịn sàn không được đốt token tiến trình (spec 03 §3.6).
	if now.Sub(p.lastPointSentAt) < skillPlannerPointFloor {
		return
	}
	if !p.budget.Allow(now) {
		return // hết token toàn tiến trình — nhịn, không xếp hàng
	}
	currentLevel := int32(0)
	if level, exists := skillLevel(snapshot, step.SkillID); exists {
		currentLevel = level
	}
	if currentLevel != step.FromLevel {
		// Trạng thái lệch kế hoạch (ví dụ nối lại phiên cũ): dừng an toàn.
		p.failSafe(now, "ALLOC_PLAN_STATE_DIVERGED",
			fmt.Sprintf("skill=%d want_from=%d real=%d", step.SkillID, step.FromLevel, currentLevel), true)
		return
	}
	packet := gsskill.BuildAddSkillPoint(int32(p.route), step.SkillID)
	if !p.sendAllocationPoint(packet, step.SkillID, now) {
		return
	}
	p.pointsBefore = snapshot.RemainingPoints
	p.levelBefore = currentLevel
	p.expectedLevel = currentLevel + 1
	p.sawLevelEvent = false
	p.sawPointEvent = false
	p.stepDeadline = now.Add(skillPlannerPointTimeout)
	p.lastPointSentAt = now
	p.setState(now, SkillPlannerWaitPointState)
	p.log.Event("SKILL_ALLOC_POINT_SENT", "step", p.planStep, "skill", step.SkillID,
		"slot", step.Slot, "from", step.FromLevel, "to", step.ToLevel,
		"points_before", p.pointsBefore, "outbound", true)
	if p.planStep == 0 || (p.planStep+1)%10 == 0 || p.planStep+1 == len(p.plan.Steps) {
		p.log.Event("SKILL_ALLOC_PROGRESS_SUMMARY", "step", p.planStep+1,
			"steps", len(p.plan.Steps), "skill", step.SkillID,
			"remaining_points", p.pointsBefore, "outbound", true)
	}
}

// tickWaitPointState chờ 217 chứng minh step xong: cấp tăng đúng from→to
// (sub 0/2) VÀ điểm giảm đúng 1 (sub 6). Hai sự kiện có thể tới khác thứ tự —
// phải chờ đủ cả hai (spec 03 §3.6).
func (p *SkillPlanner) tickWaitPointState(now time.Time, snapshot gsskill.Snapshot) {
	step := p.plan.Steps[p.planStep]
	if !snapshot.Known {
		if now.After(p.stepDeadline) {
			p.failSafe(now, "ALLOC_POINT_SNAPSHOT_TIMEOUT",
				fmt.Sprintf("skill=%d snapshot_unknown", step.SkillID), true)
		}
		return // đang giữa đợt đồng bộ 217 — chờ
	}
	currentLevel, levelKnown := skillLevel(snapshot, step.SkillID)
	pointsKnown := snapshot.PointsKnown
	if levelKnown && currentLevel > p.expectedLevel {
		p.failSafe(now, "ALLOC_STATE_DIVERGED",
			fmt.Sprintf("skill=%d level=%d want=%d", step.SkillID, currentLevel, p.expectedLevel), true)
		return
	}
	if pointsKnown && snapshot.RemainingPoints < p.pointsBefore-1 {
		p.failSafe(now, "ALLOC_STATE_DIVERGED",
			fmt.Sprintf("points=%d want_at_least=%d", snapshot.RemainingPoints, p.pointsBefore-1), true)
		return
	}
	if levelKnown && currentLevel == p.expectedLevel {
		p.sawLevelEvent = true
	}
	if pointsKnown && snapshot.RemainingPoints == p.pointsBefore-1 {
		p.sawPointEvent = true
	}
	if p.sawLevelEvent && p.sawPointEvent {
		if !p.firstPointSent {
			p.setState(now, SkillPlannerWaitRouteCommit)
			p.routeDeadline = now.Add(skillPlannerRouteTimeout)
			return
		}
		p.planStep++
		p.setState(now, SkillPlannerSendPoint)
		return
	}
	if now.After(p.stepDeadline) {
		if p.sawLevelEvent || p.sawPointEvent {
			p.failSafe(now, "ALLOC_POINT_PARTIAL_CONFIRMATION",
				fmt.Sprintf("skill=%d level_seen=%t points_seen=%t level=%d points=%d",
					step.SkillID, p.sawLevelEvent, p.sawPointEvent, currentLevel,
					snapshot.RemainingPoints), true)
			return
		}
		// AddSkillPoint has no request id or expected level. The old GameServer
		// increments the skill and consumes another point for every accepted
		// duplicate, so silence is ambiguous and must never trigger a resend.
		// Reconnect and rebuild from the authoritative login snapshot instead.
		p.failSafe(now, "ALLOC_POINT_RECEIPT_AMBIGUOUS",
			fmt.Sprintf("skill=%d level=%d points=%d", step.SkillID, currentLevel,
				snapshot.RemainingPoints), true)
		p.requestDangerousRecovery(now)
	}
}

func (p *SkillPlanner) sendAllocationPoint(packet []byte, skillID int32, now time.Time) bool {
	if p.send == nil {
		p.failSafe(now, "ALLOC_POINT_SENDER_UNAVAILABLE",
			fmt.Sprintf("skill=%d", skillID), true)
		return false
	}
	if err := p.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return false
		}
		// A transport error may be reported after bytes reached the socket. Treat
		// it exactly like a missing receipt: do not risk a second mutation.
		p.log.Error("SKILL_ALLOC_SEND_ERROR", "operation", "alloc_point",
			"skill", skillID, "error", err.Error(), "outbound", true)
		p.failSafe(now, "ALLOC_POINT_SEND_AMBIGUOUS", err.Error(), true)
		p.requestDangerousRecovery(now)
		return false
	}
	return true
}

// tickWaitRouteCommit — bước duy nhất không có đường lùi (spec 03 §3.7):
// điểm đầu tiên sau tẩy tủy chốt lại hệ phái (knpcskill.cpp:1261). Chờ 124
// xác nhận Route đúng; nếu hệ phái vốn không bị tẩy thì route đã đúng — đi
// thẳng.
func (p *SkillPlanner) tickWaitRouteCommit(now time.Time, state gschar.State) {
	if state.Route == p.route {
		p.firstPointSent = true
		p.planStep++
		p.setState(now, SkillPlannerSendPoint)
		p.log.Event("SKILL_ALLOC_ROUTE_COMMITTED", "route", p.route, "outbound", false)
		return
	}
	if now.After(p.routeDeadline) {
		p.failSafe(now, "ALLOC_ROUTE_UNCONFIRMED",
			fmt.Sprintf("route=%d want=%d", state.Route, p.route), true)
		return
	}
	p.log.Debug("SKILL_ALLOC_WAIT_ROUTE", "route", state.Route, "want", p.route, "outbound", false)
}

// tickReapplyAura hands aura ownership back to the Phase 6 aura task without
// sending a duplicate from the standalone planner.
func (p *SkillPlanner) tickReapplyAura(now time.Time, _ gsskill.Snapshot) {
	aura := auraForRoute(p.faction, p.route)
	p.auraSkillID = aura
	if aura > 0 && p.quiesce != nil {
		p.quiesce.SkillPlannerInvalidateAura()
	}
	p.setState(now, SkillPlannerVerifyDigest)
	p.log.Event("SKILL_ALLOC_AURA_REQUESTED", "skill", aura,
		"owner", TaskIDFutureAuraSelect, "outbound", false)
}

// tickVerifyDigest so cấp THẬT của mọi kỹ năng trong nhánh với desired
// (spec 03 §3.8). Khớp → RESUME; lệch → FAILED_SAFE, giữ combat tắt.
func (p *SkillPlanner) tickVerifyDigest(now time.Time, snapshot gsskill.Snapshot) {
	if !snapshot.Known {
		if now.Sub(p.stateEnteredAt) > skillPlannerSnapshotTimeout {
			p.failSafe(now, "ALLOC_VERIFY_SNAPSHOT_TIMEOUT", "skills_snapshot_unknown", true)
		}
		return
	}
	for _, skillID := range routeSkillIDs(nil, fmt.Sprintf("%d:%d", p.faction, p.route)) {
		level, known := skillLevel(snapshot, skillID)
		if !known {
			level = 0
		}
		desired := p.plan.Desired[skillID]
		if level != desired {
			p.failSafe(now, "ALLOC_STATE_DIVERGED",
				fmt.Sprintf("verify skill=%d level=%d want=%d", skillID, level, desired), true)
			return
		}
	}
	p.setState(now, SkillPlannerResume)
	p.log.Event("SKILL_ALLOC_DIGEST_OK", "hash", p.plan.PlanHash, "steps", len(p.plan.Steps),
		"blocked", p.plan.Blocked, "outbound", false)
}

// tickResume chốt digest rồi sang mật tịch / trận pháp nếu bật (spec 09 §7).
func (p *SkillPlanner) tickResume(now time.Time) {
	// The skill digest is complete. Optional book/formation work may now abort
	// safely if the character leaves town so combat can resume outdoors.
	p.releaseAllocationAdmission(now)
	p.dangerous = false
	p.resetRequestID = ""
	p.nextEvalAt = time.Time{}
	p.changeKey = ""
	p.quest110 = p.quest110Done()
	p.bookLevel = 0
	p.bookFailedLevel = 0
	p.bookRetryLevel = 0
	p.bookRetryAt = time.Time{}
	p.bookRetryCount = 0
	p.bookGateValue = 0
	p.bookGateKnown = false
	p.formationLevel = 0
	p.formationFailedLevel = 0
	p.formationRetryLevel = 0
	p.formationRetryAt = time.Time{}
	if stage, ready, coordinated := p.progressionStage(); coordinated {
		if ready && stage == progressionWaveBook && p.config.ProgressionBookEnabled {
			p.enterBookEnsure(now)
			return
		}
		if ready && stage == progressionWaveFormation && p.config.ProgressionFormationEnabled {
			p.enterFormationEnsure(now)
			return
		}
		p.finishCycle(now)
		return
	}
	if p.config.ProgressionBookEnabled {
		p.enterBookEnsure(now)
		return
	}
	if _, _, coordinated := p.progressionStage(); !coordinated && p.config.ProgressionFormationEnabled {
		p.enterFormationEnsure(now)
		return
	}
	p.finishCycle(now)
}

func (p *SkillPlanner) finishCycle(now time.Time) {
	p.log.Event("SKILL_ALLOC_DONE", "faction", p.faction, "route", p.route, "level", p.level,
		"outbound", false)
	p.log.Event("SKILL_ALLOC_RESULT", "status", "completed", "faction", p.faction,
		"route", p.route, "level", p.level, "plan_hash", p.plan.PlanHash,
		"steps", len(p.plan.Steps), "outbound", false)
	p.dangerous = false
	p.failureCode = ""
	p.resetRequestID = ""
	p.resolvedKey = ""
	p.changeKey = ""
	p.releaseAllocationAdmission(now)
	p.setState(now, SkillPlannerIDLE)
}

// ---------------------------------------------------------------------------
// Mật tịch — BOOK_ENSURE (spec 03 §5)
// ---------------------------------------------------------------------------

// enterBookEnsure vào trạng thái đảm bảo mật tịch: cấp đúng quyển theo
// (môn phái − 1) × 2 + hệ phái, mua qua bridge SKILLBOOK_PURCHASE nếu chưa
// có, đeo qua c2s_playeruseitem. Book/Formation đổi túi đồ nên giữ khoá
// ItemOperationArbiter (spec 09 §7, spec 03 §8.3).
func (p *SkillPlanner) enterBookEnsure(now time.Time) {
	state := p.character.State()
	tier := manualTierForLevel(state.Level)
	if tier == 0 {
		if _, _, coordinated := p.progressionStage(); coordinated {
			p.bookLevel = state.Level
			p.finishCycle(now)
			return
		}
		p.enterFormationEnsure(now)
		return
	}
	p.setState(now, SkillPlannerBookEnsure)
	manual, found := manualRuleFor(state.Faction, state.Route, tier)
	if !found {
		p.finishBook(now, false, "manual_rule_unavailable")
		return
	}
	p.bookStage = bookStageNone
	p.bookManual = manual
	p.bookWanted = gsitem.Template{Genre: manual.Genre, Detail: manual.Detail,
		Particular: manual.Particular, Level: manual.ItemLevel}
	p.bookEquippedID = 0
	p.bookRetries = 0
	p.bookTrainRequestID = ""
	p.bookTrainBaseline = 0
	p.bookTrainItemID = 0
	p.bookTrainSkills = nil
	p.bookTrainReceipt = bookTrainReceiptUnknown
	p.bookTrainRetries = 0
	p.bookTrainDeadline = time.Time{}
	p.bookTrained = false
	p.bookDeferredUntil = time.Time{}
	p.clearPendingEquip()
	p.bookDeadline = now.Add(skillPlannerBagTimeout)
	p.acquireArbiter(now)
}

func manualRuleFor(faction, route, tier uint8) (gsfightplan.ManualRule, bool) {
	var result gsfightplan.ManualRule
	found := false
	for _, rule := range gsfightplan.Canonical().Manuals {
		if rule.FactionID != faction || rule.RouteID != route || rule.ItemLevel != tier {
			continue
		}
		if found {
			return gsfightplan.ManualRule{}, false
		}
		result = rule
		found = true
	}
	return result, found && len(result.GrantedSkillIDs) != 0
}

// manualTierForLevel — ba mốc ReqProp1 = 5/<cấp> trong book.txt (spec 03 §5.1).
func manualTierForLevel(level byte) uint8 {
	switch {
	case level >= 100:
		return 3
	case level >= 70:
		return 2
	case level >= 20:
		return 1
	default:
		return 0
	}
}

func (p *SkillPlanner) tickBookEnsure(now time.Time) {
	// Khoá túi đồ đang bị workflow khác giữ: nhường, chờ tới hạn chót rồi mới
	// tính là blocked — không cướp khoá giữa chừng (spec 09 §7).
	if !p.arbiterOwned() {
		if !p.acquireArbiter(now) && now.After(p.bookDeadline) {
			p.finishBookDeferred(now, "arbiter_busy", skillPlannerBookRetryDelay)
		}
		return
	}
	_, _, hasEquipped, hasBag := p.findItem(p.bookWanted)
	if hasEquipped && p.bookStage != bookStageWaitEquip {
		p.tickBookTrain(now)
		return
	}
	switch p.bookStage {
	case bookStageNone:
		if hasBag {
			p.bookStage = bookStageUseItem
			p.bookDeadline = now.Add(skillPlannerItemTimeout)
			p.tickBookEnsure(now)
			return
		}
		if p.bookRetries >= 2 {
			p.finishBookDeferred(now, "book_purchase_exhausted", skillPlannerBookRetryDelay)
			return
		}
		if p.operations == nil {
			p.finishBookDeferred(now, "book_bridge_unavailable", skillPlannerBookRetryDelay)
			return
		}
		if p.limiter != nil && !p.limiter.Allow(now) {
			return
		}
		p.bookRetries++
		requestID, err := p.operations.RequestSkillBookPurchase(p.role, p.faction, p.route, p.level, now)
		if err != nil {
			p.finishBookDeferred(now, "book_purchase_request_error:"+err.Error(), skillPlannerBookRetryDelay)
			return
		}
		p.bookRequestID = requestID
		p.bookStage = bookStageWaitPurchase
		p.bookDeadline = now.Add(p.receiptWait())
		p.log.Event("SKILL_BOOK_PURCHASE_REQUESTED", "request", requestID,
			"wanted", bookTemplateString(p.bookWanted), "outbound", true)
	case bookStageWaitPurchase:
		status, detail, tracking := inspectAdminOperation(p.operations, p.bookRequestID)
		if tracking != adminOperationTrackingReceipt {
			if tracking == adminOperationTrackingMissing && now.After(p.bookDeadline) {
				p.finishBookDeferred(now, "book_purchase_receipt_timeout", skillPlannerBookRetryDelay)
			}
			return
		}
		switch status {
		case "OK":
			p.bookStage = bookStageWaitBag
			p.bookDeadline = now.Add(skillPlannerBagTimeout)
		default:
			p.finishBookDeferred(now, "book_purchase_rejected:"+detail, skillPlannerBookGateRetry)
		}
	case bookStageWaitBag:
		_, _, _, hasBag := p.findItem(p.bookWanted)
		if hasBag {
			p.bookStage = bookStageUseItem
			p.bookDeadline = now.Add(skillPlannerItemTimeout)
			return
		}
		if now.After(p.bookDeadline) {
			p.finishBookDeferred(now, "book_not_in_bag_timeout", skillPlannerBookRetryDelay)
		}
	case bookStageUseItem:
		_, bag, _, hasBag := p.findItem(p.bookWanted)
		if !hasBag {
			p.finishBookDeferred(now, "book_missing_before_use", skillPlannerBookRetryDelay)
			return
		}
		if p.limiter != nil && !p.limiter.Allow(now) {
			return
		}
		pick, drop, dropOccupied, revision, endpointsOK := p.inventory.EquipEndpoints(bag.ID, gsitem.SlotBook)
		if !endpointsOK || pick.Template != p.bookWanted {
			p.finishBookDeferred(now, "book_equip_endpoint_conflict", skillPlannerBookRetryDelay)
			return
		}
		dropID := uint32(0)
		if dropOccupied {
			dropID = drop.ID
		}
		if !p.sendPacket(gsitem.BuildUseItem(pick.Room, pick.X, pick.Y), "book_use") {
			return
		}
		p.beginPendingEquip(pick, dropID, gsitem.SlotBook, revision)
		p.bookStage = bookStageWaitEquip
		p.bookDeadline = now.Add(skillPlannerItemTimeout)
		p.log.Event("SKILL_BOOK_USE_SENT", "item_id", pick.ID,
			"replaces_item_id", dropID, "room", pick.Room, "x", pick.X, "y", pick.Y,
			"inventory_revision", revision, "outbound", true)
	case bookStageWaitEquip:
		if p.confirmBookUsePostcondition(now) {
			return
		}
		if now.After(p.bookDeadline) {
			p.log.Event("SKILL_BOOK_EQUIP_RECONCILE_DEFERRED",
				"item_id", p.itemSwitchPick.ID,
				"receipt_seen", p.bookUseResultSeen,
				"accepted", p.bookUseAccepted,
				"send_revision", p.itemSwitchRevision,
				"inventory_revision", p.inventory.Revision(),
				"outbound", false)
			p.clearPendingEquip()
			p.finishBookDeferred(now, "book_equip_inventory_timeout", skillPlannerBookRetryDelay)
		}
	}
}

// tickBookTrain mirrors the live fast-training path. Task 3028 is not part of
// the client snapshot, so an unknown value is delegated to the GameServer.
func (p *SkillPlanner) tickBookTrain(now time.Time) {
	if p.bookTrained {
		p.finishBook(now, true, "done")
		return
	}
	recharge, known := p.rechargeTaskValue()
	p.bookDeferredUntil = time.Time{}
	if known && recharge < 0 {
		p.log.Event("SKILL_BOOK_TRAIN_BLOCKED", "task3028", recharge, "outbound", false)
		p.finishBookDeferred(now, "train_gate_blocked", skillPlannerBookGateRetry)
		return
	}
	if p.operations == nil {
		p.log.Event("SKILL_BOOK_TRAIN_DEFERRED", "reason", "bridge_unavailable", "outbound", false)
		p.finishBookDeferred(now, "train_bridge_unavailable", skillPlannerBookRetryDelay)
		return
	}

	// Keep one server request in flight. The operation is capped at 1000
	// AddBookKarma calls, and a single bounded retry covers a lost receipt
	// without turning a reconnect into an unbounded training loop.
	switch p.bookStage {
	case bookStageWaitTrainReceipt:
		status, detail, tracking := inspectAdminOperation(p.operations, p.bookTrainRequestID)
		if tracking != adminOperationTrackingReceipt {
			if tracking == adminOperationTrackingMissing && now.After(p.bookTrainDeadline) {
				if p.bookTrainRetries >= 1 {
					p.finishBookDeferred(now, "book_train_receipt_timeout", skillPlannerBookRetryDelay)
					return
				}
				p.bookTrainRetries++
				p.bookStage = bookStageNone
			}
			return
		}
		if status != "OK" {
			p.log.Event("SKILL_BOOK_TRAIN_REJECTED", "detail", detail, "outbound", false)
			p.finishBookDeferred(now, "train_rejected:"+detail, skillPlannerBookRetryDelay)
			return
		}
		itemID, receipt, valid := parseBookTrainReceipt(detail)
		if !valid || itemID != p.bookTrainItemID {
			p.finishBookDeferred(now, "book_train_receipt_mismatch", skillPlannerBookRetryDelay)
			return
		}
		if receipt == bookTrainReceiptWorkLimit {
			p.log.Event("SKILL_BOOK_TRAIN_DEFERRED", "reason", "work_limit",
				"request", p.bookTrainRequestID, "detail", detail, "outbound", false)
			p.finishBookDeferred(now, "book_train_work_limit", skillPlannerBookRetryDelay)
			return
		}
		p.bookTrainReceipt = receipt
		p.log.Event("SKILL_BOOK_TRAIN_RECEIPT", "request", p.bookTrainRequestID,
			"item_id", itemID, "detail", detail, "outbound", false)
		p.bookStage = bookStageWaitTrainState
		p.bookTrainDeadline = now.Add(skillPlannerItemTimeout)
		return
	case bookStageWaitTrainState:
		if !p.exactBookEquipped(p.bookTrainItemID) {
			p.finishBookDeferred(now, "book_changed_after_train", skillPlannerBookRetryDelay)
			return
		}
		if p.bookTrainReceipt == bookTrainReceiptComplete {
			p.log.Event("SKILL_BOOK_TRAIN_RESULT", "status", "complete",
				"request", p.bookTrainRequestID, "item_id", p.bookTrainItemID, "outbound", false)
			p.bookTrained = true
			p.finishBook(now, true, "train_complete")
			return
		}
		if p.bookTrainReceipt == bookTrainReceiptCharacterCap {
			p.log.Event("SKILL_BOOK_TRAIN_RESULT", "status", "blocked_character_level",
				"request", p.bookTrainRequestID, "item_id", p.bookTrainItemID,
				"character_level", p.level, "outbound", false)
			p.finishBook(now, true, "train_blocked_character_level")
			return
		}
		snapshot := p.skills.Snapshot()
		progressed, detail, authoritative := p.bookTrainProgress(snapshot)
		if authoritative && progressed {
			p.log.Event("SKILL_BOOK_TRAIN_OK", "request", p.bookTrainRequestID,
				"item_id", p.bookTrainItemID, "granted_skill_delta", detail,
				"observation_revision", snapshot.ObservationRevision, "outbound", false)
			p.bookTrained = true
			p.finishBook(now, true, "train_done")
			return
		}
		if now.After(p.bookTrainDeadline) {
			p.finishBookDeferred(now, "book_train_state_timeout", skillPlannerBookRetryDelay)
		}
		return
	}

	if p.limiter != nil && !p.limiter.Allow(now) {
		return
	}
	if reason := p.captureBookTrainBaseline(); reason != "" {
		if p.bookDeferredUntil.IsZero() {
			p.bookDeferredUntil = now.Add(skillPlannerSnapshotTimeout)
			p.log.Event("SKILL_BOOK_TRAIN_DEFERRED", "reason", reason,
				"retry_at", p.bookDeferredUntil.Format(time.RFC3339), "outbound", false)
		}
		if !now.Before(p.bookDeferredUntil) {
			p.finishBookDeferred(now, reason, skillPlannerBookRetryDelay)
		}
		return
	}
	p.bookDeferredUntil = time.Time{}
	requestID, err := p.operations.RequestSkillBookTrain(p.role, now)
	if err != nil {
		p.finishBookDeferred(now, "book_train_request_error:"+err.Error(), skillPlannerBookRetryDelay)
		return
	}
	p.bookTrainRequestID = requestID
	p.bookStage = bookStageWaitTrainReceipt
	p.bookTrainDeadline = now.Add(skillPlannerBookTrainTimeout)
	p.log.Event("SKILL_BOOK_TRAIN_REQUESTED", "request", requestID,
		"item_id", p.bookTrainItemID, "task3028", recharge, "task3028_known", known,
		"baseline_revision", p.bookTrainBaseline, "outbound", true)
}

func (p *SkillPlanner) captureBookTrainBaseline() string {
	if p == nil || p.skills == nil || p.inventory == nil {
		return "book_train_trackers_unavailable"
	}
	equipped, _, hasEquipped, _ := p.findItem(p.bookWanted)
	if !hasEquipped || equipped.ID == 0 ||
		p.bookEquippedID != 0 && equipped.ID != p.bookEquippedID {
		return "exact_book_not_equipped"
	}
	snapshot := p.skills.Snapshot()
	if !snapshot.Known || snapshot.Generation != p.sessionGen {
		return "book_skill_snapshot_unknown"
	}
	baselines := make([]bookTrainSkillBaseline, 0, len(p.bookManual.GrantedSkillIDs))
	for _, skillID := range p.bookManual.GrantedSkillIDs {
		state, found := skillState(snapshot, skillID)
		if !found || !state.HasLevel || !state.HasExperience {
			return "book_granted_skill_snapshot_incomplete"
		}
		baselines = append(baselines, bookTrainSkillBaseline{skillID: skillID,
			level: state.Level, experience: state.Experience,
			observationRevision: state.ObservationRevision})
	}
	p.bookEquippedID = equipped.ID
	p.bookTrainItemID = equipped.ID
	p.bookTrainBaseline = snapshot.ObservationRevision
	p.bookTrainSkills = baselines
	p.bookTrainReceipt = bookTrainReceiptUnknown
	return ""
}

func (p *SkillPlanner) exactBookEquipped(itemID uint32) bool {
	equipped, _, found, _ := p.findItem(p.bookWanted)
	return found && itemID != 0 && equipped.ID == itemID
}

func (p *SkillPlanner) bookTrainProgress(snapshot gsskill.Snapshot) (bool, string, bool) {
	if !snapshot.Known || snapshot.Generation != p.sessionGen ||
		snapshot.ObservationRevision <= p.bookTrainBaseline {
		return false, "", false
	}
	progress := make([]string, 0, len(p.bookTrainSkills))
	for _, baseline := range p.bookTrainSkills {
		current, found := skillState(snapshot, baseline.skillID)
		if !found || !current.HasLevel || !current.HasExperience {
			return false, "", false
		}
		if current.Level < baseline.level ||
			current.Level == baseline.level && current.Experience < baseline.experience {
			return false, "granted_skill_regressed", true
		}
		if current.Level > baseline.level || current.Experience > baseline.experience {
			if current.ObservationRevision <= baseline.observationRevision {
				return false, "", false
			}
			progress = append(progress, fmt.Sprintf("%d:%d/%d>%d/%d", baseline.skillID,
				baseline.level, baseline.experience, current.Level, current.Experience))
		}
	}
	return len(progress) != 0, strings.Join(progress, ","), true
}

func parseBookTrainReceipt(detail string) (uint32, bookTrainReceiptKind, bool) {
	var itemID uint64
	kind := bookTrainReceiptUnknown
	for _, field := range strings.Fields(detail) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		switch key {
		case "item":
			parsed, err := strconv.ParseUint(value, 10, 32)
			if err != nil {
				return 0, bookTrainReceiptUnknown, false
			}
			itemID = parsed
		case "complete":
			if value == "1" {
				kind = bookTrainReceiptComplete
			}
		case "blocked_level_cap":
			if value == "1" {
				kind = bookTrainReceiptCharacterCap
			}
		case "work_limit":
			if value == "1000" || value == "1" {
				kind = bookTrainReceiptWorkLimit
			}
		case "already_applied":
			if value == "1" {
				kind = bookTrainReceiptAlreadyApplied
			}
		}
	}
	return uint32(itemID), kind, itemID != 0
}

// finishBook kết thúc trạng thái mật tịch khi đã có terminal thật hoặc lỗi
// không retry trong cấp hiện tại. Các nhánh hoãn dùng finishBookDeferred.
func (p *SkillPlanner) finishBook(now time.Time, done bool, reason string) {
	p.releaseArbiter()
	p.clearPendingEquip()
	p.bookTrainSkills = nil
	p.bookTrainItemID = 0
	p.bookTrainReceipt = bookTrainReceiptUnknown
	p.log.Event("SKILL_BOOK_FINISH", "done", done, "reason", reason, "outbound", false)
	if done {
		p.bookLevel = p.level
		p.bookRetryLevel = 0
		p.bookRetryAt = time.Time{}
		p.bookRetryCount = 0
	} else {
		p.bookFailedLevel = p.level
	}
	if _, _, coordinated := p.progressionStage(); !coordinated && p.config.ProgressionFormationEnabled {
		p.enterFormationEnsure(now)
		return
	}
	p.finishCycle(now)
}

func (p *SkillPlanner) finishBookDeferred(now time.Time, reason string, delay time.Duration) {
	if delay <= 0 {
		delay = skillPlannerBookRetryDelay
	}
	if p.bookRetryLevel != p.level {
		p.bookRetryCount = 0
	}
	p.bookRetryCount++
	if p.bookRetryCount >= skillPlannerBookRetryLimit {
		delay = skillPlannerBookGateRetry
	}
	p.bookRetryLevel = p.level
	p.bookRetryAt = now.Add(delay)
	p.bookGateValue, p.bookGateKnown = p.rechargeTaskValue()
	p.releaseArbiter()
	p.clearPendingEquip()
	p.bookTrainSkills = nil
	p.bookTrainItemID = 0
	p.bookTrainReceipt = bookTrainReceiptUnknown
	p.log.Event("SKILL_BOOK_FINISH", "done", false, "deferred", true,
		"retry_exhausted", p.bookRetryCount >= skillPlannerBookRetryLimit, "reason", reason,
		"retry_at", p.bookRetryAt.Format(time.RFC3339), "outbound", false)
	if _, _, coordinated := p.progressionStage(); !coordinated && p.config.ProgressionFormationEnabled {
		p.enterFormationEnsure(now)
		return
	}
	p.finishCycle(now)
}

// ---------------------------------------------------------------------------
// Trận pháp — FORMATION_ENSURE (spec 03 §8)
// ---------------------------------------------------------------------------

// enterFormationEnsure vào trạng thái đảm bảo trận pháp từ cấp 50, vì đây là
// mức thấp nhất của các hoạt động PK đang được mở (World Boss 55).
// 1/15/7/1 (Bát Quái Trận-Càn) mặc ở ô trận pháp.
//
// Vật phẩm trận pháp cuối 1/15/7/1 được XIN thẳng qua kênh item grant như
// Càn Khôn Phù (grants.tsv → bot_item_grant.lua), không mua hộp trung gian và
// không chạy hộp thoại NPC.
func (p *SkillPlanner) enterFormationEnsure(now time.Time) {
	if !p.config.ProgressionFormationEnabled {
		p.finishCycle(now)
		return
	}
	// [GAMESTATE 2026-09-05] Trận pháp có hiệu lực 30 ngày; đọc state bền trước
	// khi dựng lượt xin mới để reconnect không xin lại cùng vật phẩm.
	//
	// [FIX_SKILL_ALLOC_SPIN 2026-09-06] Nhánh "còn hạn" PHẢI chốt mốc y hệt
	// finishFormation(done=true), nếu không nó là một vòng quay vô tận.
	//
	// Vì sao: cổng gọi vào đây là tickStandaloneProgression, và cổng đó hỏi
	// `p.formationLevel < state.Level && formationRetryDue(...)`. Bản trước
	// finishCycle thẳng mà KHÔNG đụng formationLevel/formationRetryLevel, nên
	// nhịp Tick kế tiếp cổng lại mở, lại vào đây, lại finishCycle — mỗi nhịp
	// một vòng SolveSkillPlan đầy đủ, một lần nhả/khoá allocation admission và
	// HAI dòng log (SKILL_ALLOC_DONE + SKILL_ALLOC_RESULT).
	//
	// Đo trên log 06/09/2026: 26.449 dòng SKILL_ALLOC_RESULT status=completed
	// plan_hash= steps=0 trong MỘT tệp 64MB, và riêng DươngQuá (bot
	// p13620-s000208) sinh 8.847 dòng — 93% toàn bộ log của nhân vật đó — với
	// nhịp ~220ms, đúng nhịp Tick. Cùng lúc DB `state_monthly` có 299/300 dòng
	// item='formation' còn hạn tới 06/10/2026, tức gần như CẢ hạm đội rơi vào
	// nhánh này. Đó là nguồn thật của "nhân vật treo mãi": làn tổ chức
	// (stepKin/stepTong) và làn vật phẩm chỉ còn được ghé thăm vài lần mỗi phút.
	//
	// [FIX_FORMATION_EVIDENCE_OVER_LATCH 2026-09-06] Chốt 30 ngày CHỈ được tin
	// khi ô trận pháp THẬT SỰ đang có món đó. Hàng state_monthly trả lời đúng
	// một việc: "chiếc đang mặc còn hạn, khỏi XIN LẠI". Nó không phải bằng
	// chứng rằng nhân vật ĐANG mặc.
	//
	// Vì sao phải sửa: khoá chính của state_monthly là (role_name, item), mà
	// role_name là TÊN nhân vật. Xóa nhân vật rồi tạo lại trùng tên là thừa kế
	// nguyên hàng của người cũ. Đo ngày 06/09/2026: state_monthly có 299 hàng
	// item='formation' hạn tới 06/10/2026, ghi lúc ~13:58 bởi lứa 300 nhân vật
	// đã bị xóa; 36 nhân vật mới hydrate lại đúng những hàng ấy, nên nhánh này
	// nuốt trọn mọi lượt và KHÔNG nhân vật nào đi xin trận pháp. Log phiên
	// 22:43–23:20 khớp chính xác: 0 dòng SKILL_FORMATION_* trên toàn bộ log,
	// trong khi 2.433 dòng PK_IDLE_NO_TARGET mang
	// training_admission_invalid:event_formation_missing — tức luyện cấp bị
	// chặn bởi đúng ô trang bị mà chốt DB nói là đã xong.
	//
	// Nguyên tắc chung (đã áp cho phi phong ở FIX_MANTLE_MONTHLY_LATCH): BẰNG
	// CHỨNG SERVER thắng chốt DB. Server nói ô trống thì chốt là RÁC — đi xin
	// lại, và lượt trang bị thành công sẽ tự ghi đè hàng monthly.
	if gameStateMonthlyValid(p.role, "formation", now) {
		_, _, formationWorn, _ := p.findItem(formationTemplate)
		switch {
		case formationWorn:
			// Chốt DB khớp bằng chứng server: đúng là còn hạn, khỏi xin lại.
			p.formationLevel = p.formationLatchLevel()
			p.formationRetryLevel = 0
			p.formationRetryAt = time.Time{}
			p.finishCycle(now)
			return
		case !p.inventoryKnown():
			// Chưa có ảnh chụp hành trang thì CHƯA kết luận được ô trận pháp
			// trống hay đầy. Không chốt vĩnh viễn (sẽ bỏ lỡ chốt rác) và cũng
			// không xin ngay (sẽ xin thừa). Hẹn lại vài giây — formationRetryDue
			// giữ nhịp nên đây không phải vòng quay mỗi Tick của
			// FIX_SKILL_ALLOC_SPIN.
			p.formationRetryLevel = p.formationLatchLevel()
			p.formationRetryAt = now.Add(skillPlannerFormationLatchProbeDelay)
			p.finishCycle(now)
			return
		default:
			// Chốt rác: ghi MỘT dòng rồi đi xin lại như chưa từng có chốt.
			p.log.Event("SKILL_FORMATION_LATCH_STALE",
				"reason", "monthly_record_valid_but_slot_empty",
				"policy", "server_evidence_wins", "outbound", false)
		}
	}
	p.setState(now, SkillPlannerFormationEnsure)
	p.formationStage = formationStageNone
	p.formationRetries = 0
	p.formationGrantRevision = 0
	p.clearPendingEquip()
	p.formationDeadline = now.Add(skillPlannerBagTimeout)
	p.acquireArbiter(now)
}

func (p *SkillPlanner) tickFormationEnsure(now time.Time) {
	state := p.character.State()
	if state.Level < 50 {
		p.finishFormation(now, true, "below_level")
		return
	}
	if !p.arbiterOwned() {
		if !p.acquireArbiter(now) && now.After(p.formationDeadline) {
			p.finishFormationDeferred(now, "arbiter_busy")
		}
		return
	}
	_, _, hasEquipped, _ := p.findItem(formationTemplate)
	if hasEquipped && p.formationStage != formationStageWaitEquip {
		p.finishFormation(now, true, "already_equipped")
		return
	}
	switch p.formationStage {
	case formationStageNone:
		_, item, _, hasItem := p.findItem(formationTemplate)
		if hasItem {
			p.formationStage = formationStageEquip
			p.formationDeadline = now.Add(skillPlannerItemTimeout)
			p.log.Event("SKILL_FORMATION_FOUND", "room", item.Room, "x", item.X, "y", item.Y, "outbound", false)
			return
		}
		if p.granter == nil {
			p.log.Event("SKILL_FORMATION_DEFERRED", "reason", "grant_channel_unavailable", "outbound", false)
			p.finishFormationDeferred(now, "grant_channel_unavailable")
			return
		}
		if p.formationRetries >= 2 {
			p.finishFormationDeferred(now, "formation_grant_exhausted")
			return
		}
		// Nhịp xin phải giãn cách (server quét file theo chu kỳ, có cooldown
		// cấp theo nhân vật): không spam file yêu cầu trong một lượt chờ.
		if !p.formationGrantAt.IsZero() && now.Sub(p.formationGrantAt) < 30*time.Second {
			return
		}
		if p.limiter != nil && !p.limiter.Allow(now) {
			return
		}
		baselineRevision := p.inventory.Revision()
		requestID, err := p.granter.RequestItem(p.role, grantQueueTemplate(formationTemplate), 1, now)
		if err != nil {
			p.finishFormationDeferred(now, "formation_grant_request_error:"+err.Error())
			return
		}
		p.formationRetries++
		p.formationRequest = requestID
		p.formationGrantAt = now
		p.formationGrantRevision = baselineRevision
		p.formationStage = formationStageWaitGrant
		p.formationDeadline = now.Add(75 * time.Second)
		p.log.Event("SKILL_FORMATION_GRANT_REQUESTED", "request", requestID, "outbound", true)
	case formationStageWaitGrant:
		// grantqueue dùng cooldown chung 60 giây theo nhân vật; chờ đủ một
		// chu kỳ cooldown cộng nhịp quét server trước khi kết luận thất bại.
		_, _, _, hasItem := p.findItem(formationTemplate)
		if hasItem && p.inventory.Revision() > p.formationGrantRevision {
			p.formationStage = formationStageEquip
			p.formationDeadline = now.Add(skillPlannerItemTimeout)
			p.log.Event("SKILL_FORMATION_GRANTED", "request", p.formationRequest, "outbound", false)
			return
		}
		if now.After(p.formationDeadline) {
			if p.formationRetries < 2 {
				p.log.Event("SKILL_FORMATION_GRANT_RETRY", "request", p.formationRequest,
					"attempts", p.formationRetries, "outbound", false)
				p.formationStage = formationStageNone
				return
			}
			p.finishFormationDeferred(now, "formation_grant_timeout")
		}
	case formationStageEquip:
		_, item, _, hasItem := p.findItem(formationTemplate)
		if !hasItem {
			p.finishFormationDeferred(now, "formation_missing_before_equip")
			return
		}
		if p.limiter != nil && !p.limiter.Allow(now) {
			return
		}
		pick, drop, dropOccupied, revision, endpointsOK := p.inventory.EquipEndpoints(item.ID, gsitem.SlotZhen)
		if !endpointsOK || pick.Template != formationTemplate {
			p.finishFormationDeferred(now, "formation_equip_endpoint_conflict")
			return
		}
		dropID := uint32(0)
		if dropOccupied {
			dropID = drop.ID
		}
		if !p.sendPacket(gsitem.BuildEquip(pick.Room, pick.X, pick.Y, gsitem.SlotZhen), "formation_equip") {
			return
		}
		p.beginPendingEquip(pick, dropID, gsitem.SlotZhen, revision)
		p.formationStage = formationStageWaitEquip
		p.formationDeadline = now.Add(skillPlannerItemTimeout)
		p.log.Event("SKILL_FORMATION_EQUIP_SENT", "item_id", pick.ID,
			"replaces_item_id", dropID, "inventory_revision", revision, "outbound", true)
	case formationStageWaitEquip:
		if now.After(p.formationDeadline) {
			p.requestPendingEquipRecovery(now, "formation_equip_terminal_timeout")
		}
	}
}

// finishFormation chỉ còn đường THÀNH CÔNG.
//
// formationFailedLevel là chốt "cấp này thôi đừng thử nữa", và mọi nhánh hỏng
// của trận pháp giờ đều đi qua finishFormationDeferred để còn thử lại. Giữ tham
// số done để chữ ký khớp với finishBook và để một nhánh hỏng-vĩnh-viễn tương lai
// có chỗ cắm vào mà không phải sửa lại lời gọi.
func (p *SkillPlanner) finishFormation(now time.Time, done bool, reason string) {
	p.releaseArbiter()
	p.log.Event("SKILL_FORMATION_FINISH", "done", done, "reason", reason, "outbound", false)
	if done {
		if p.role != "" {
			gameStateMarkMonthly(p.role, "formation", now, 30*24*time.Hour)
		}
		p.formationLevel = p.level
		p.formationRetryLevel = 0
		p.formationRetryAt = time.Time{}
	} else {
		p.formationFailedLevel = p.level
	}
	p.finishCycle(now)
}

func (p *SkillPlanner) finishFormationDeferred(now time.Time, reason string) {
	p.releaseArbiter()
	p.formationRetryLevel = p.level
	p.formationRetryAt = now.Add(skillPlannerBookGateRetry)
	p.log.Event("SKILL_FORMATION_FINISH", "done", false, "deferred", true,
		"reason", reason, "retry_at", p.formationRetryAt.Format(time.RFC3339), "outbound", false)
	p.finishCycle(now)
}

func (p *SkillPlanner) formationRetryDue(level byte, now time.Time) bool {
	return p.formationRetryLevel != level || p.formationRetryAt.IsZero() || !now.Before(p.formationRetryAt)
}

// formationLatchLevel trả cấp dùng để chốt "trận pháp cấp này xong rồi".
//
// [FIX_SKILL_ALLOC_SPIN 2026-09-06] Chốt phải là cấp THẬT của nhân vật. p.level
// là bản sao được ghim lúc mở lượt; mọi đường vào enterFormationEnsure hiện đều
// ghim nó trước, nhưng nếu một đường tương lai quên ghim thì p.level = 0 sẽ để
// cổng tickStandaloneProgression mở lại ngay nhịp sau — đúng vòng quay mà bản
// sửa này dẹp. Đọc thẳng tracker là đáy an toàn cho cả hai trường hợp.
// inventoryKnown báo đã nhận được ít nhất MỘT ảnh chụp hành trang hay chưa.
//
// [FIX_FORMATION_EVIDENCE_OVER_LATCH 2026-09-06] Revision 0 = chưa có gói nào,
// nên "không tìm thấy món" lúc đó KHÔNG phải bằng chứng ô trống. Phân biệt hai
// ca này là điều kiện để bằng chứng server được phép lật chốt DB mà không sinh
// lượt xin thừa ngay sau khi đăng nhập.
func (p *SkillPlanner) inventoryKnown() bool {
	return p != nil && p.inventory != nil && p.inventory.Revision() > 0
}

func (p *SkillPlanner) formationLatchLevel() byte {
	if p == nil {
		return 0
	}
	if p.character != nil {
		if state := p.character.State(); state.HasLevel && state.Level > p.level {
			return state.Level
		}
	}
	return p.level
}

// ---------------------------------------------------------------------------
// FAILED_SAFE
// ---------------------------------------------------------------------------

func (p *SkillPlanner) failSafe(now time.Time, code, detail string, dangerous bool) {
	p.dangerous = p.dangerous || dangerous
	p.failureCode = code
	p.recoveryRequested = false
	p.log.Error("SKILL_ALLOC_FAILED_SAFE", "code", code, "detail", detail,
		"state", p.state, "dangerous", p.dangerous, "outbound", false)
	p.log.Event("SKILL_ALLOC_RESULT", "status", "failed_safe", "code", code,
		"detail", detail, "state", p.state, "dangerous", p.dangerous,
		"outbound", false)
	p.releaseAllocationAdmission(now)
	p.setState(now, SkillPlannerFailedSafe)
}

func (p *SkillPlanner) tickFailedSafe(now time.Time) {
	if p.dangerous {
		// Keep the bot still after a reset/partial allocation, then rebuild the
		// session from authoritative state instead of parking forever.
		if !p.recoveryRequested && now.Sub(p.stateEnteredAt) >= skillPlannerRecoveryDelay {
			p.requestDangerousRecovery(now)
		}
		if now.Sub(p.lastFormationLog) > time.Minute {
			p.lastFormationLog = now
			p.log.Event("SKILL_ALLOC_GUARD_SUMMARY", "reason", "dangerous_failed_safe",
				"code", p.failureCode, "recovery_requested", p.recoveryRequested,
				"outbound", false)
		}
		return
	}
	// Chưa tẩy: về IDLE, chờ backoff rồi đánh giá lại. Không quậy bridge.
	p.nextEvalAt = now.Add(skillPlannerSafeBackoff)
	p.recoveryRequested = false
	p.setState(now, SkillPlannerIDLE)
}

func (p *SkillPlanner) requestDangerousRecovery(now time.Time) {
	if p == nil || p.recoveryRequested {
		return
	}
	p.recoveryRequested = true
	p.log.Event("SKILL_ALLOC_RECOVERY_RESULT", "status", "requested",
		"code", p.failureCode, "plan_step", p.planStep,
		"state_age_seconds", int(now.Sub(p.stateEnteredAt).Seconds()),
		"outbound", false)
	if p.quiesce != nil {
		p.quiesce.SkillPlannerRequestRecovery(p.failureCode)
	}
}

// abortRun bỏ cuộc chạy đang dở (đứt phiên, hỏng tracker).
func (p *SkillPlanner) abortRun(now time.Time, reason string) {
	p.releaseArbiter()
	p.releaseAllocationAdmission(now)
	p.clearPendingEquip()
	p.log.Event("SKILL_ALLOC_ABORTED", "reason", reason, "state", p.state, "outbound", false)
	p.resetRequestID = ""
	p.resolvedKey = ""
	p.recoveryRequested = false
	p.setState(now, SkillPlannerIDLE)
}

// Close releases process-wide admission even if the session disappears before
// its next Tick. Release is idempotent, so callers do not need to inspect the
// planner state.
func (p *SkillPlanner) Close(now time.Time) {
	if p == nil {
		return
	}
	p.releaseArbiter()
	p.releaseAllocationAdmission(now)
	p.clearPendingEquip()
}

// MandatoryPending reports whether a safe, fully identified character still
// needs its first allocation decision. The caller uses this to keep a new item
// workflow from winning the lane before the skill snapshot arrives.
func (p *SkillPlanner) MandatoryPending(now time.Time) bool {
	if p == nil || !p.config.ProgressionAllocateEnabled || p.character == nil || p.skills == nil {
		return false
	}
	if p.state == SkillPlannerWaitAdmission {
		return true
	}
	if p.state != SkillPlannerIDLE {
		return false
	}
	if p.nextEvalAt.After(now) {
		return true
	}
	state := p.character.State()
	if !state.HasCurPlayer || !state.HasLevel || state.Faction == 0 || state.Route == 0 ||
		state.Level < 10 || state.HasLife && state.CurrentLife == 0 {
		return false
	}
	if p.quiesce != nil {
		safe, known := p.quiesce.SkillPlannerSafeZone()
		if !known || !safe {
			return false
		}
	}
	snapshot := p.skills.Snapshot()
	if !snapshot.Known || !snapshot.PointsKnown {
		return true
	}
	key := fmt.Sprintf("l=%d|q=%t|r=%d|%t", state.Level, p.quest110Done(),
		snapshot.ContentRevision, true)
	return key != p.resolvedKey
}

// BlocksNewItemWork is narrower than MandatoryPending. A planner that is only
// queued for admission still has its old skill table, so profile item work can
// continue while activities remain blocked by MandatoryPending.
func (p *SkillPlanner) BlocksNewItemWork(now time.Time) bool {
	if p == nil || p.state == SkillPlannerWaitAdmission {
		return false
	}
	return p.MandatoryPending(now)
}

func (p *SkillPlanner) Diagnostics(now time.Time) (state, reason string, ageSeconds int64, failure string) {
	if p == nil {
		return "", "planner_unavailable", 0, ""
	}
	state = string(p.state)
	reason = p.stateReason
	if p.state == SkillPlannerIDLE && p.lastGuardReason != "" {
		reason = p.lastGuardReason
	}
	if p.state == SkillPlannerFailedSafe && p.failureCode != "" {
		reason = p.failureCode
	}
	if !p.stateEnteredAt.IsZero() && now.After(p.stateEnteredAt) {
		ageSeconds = int64(now.Sub(p.stateEnteredAt).Seconds())
	}
	return state, reason, ageSeconds, p.failureCode
}

// ---------------------------------------------------------------------------
// Tiện ích
// ---------------------------------------------------------------------------

func (p *SkillPlanner) setState(now time.Time, state SkillPlannerState) {
	previous := p.state
	enteredAt := p.stateEnteredAt
	p.state = state
	p.stateEnteredAt = now
	if state != SkillPlannerIDLE {
		p.clearGuard()
	}
	logFSMTransition(p.log, "skill_planner", string(previous), string(state), p.stateReason,
		now, enteredAt,
		"dangerous", p.dangerous,
		"failure", p.failureCode,
		"plan_step", p.planStep,
		"reset_request", p.resetRequestID,
		"allocation_token", p.allocationToken,
		"outbound", false)
}

func (p *SkillPlanner) guardSummary(now time.Time, reason string, fields ...any) {
	if p == nil || p.log == nil || reason == "" {
		return
	}
	changed := reason != p.lastGuardReason
	if changed {
		p.guardSince = now
		p.guardRecoverySent = false
		p.guardReasonChanges++
	}
	p.lastGuardReason = reason
	// [FIX_GUARD_LOG_SPAM 2026-09-03] TIẾT CHẾ THEO THỜI GIAN, KHÔNG THEO
	// "LÝ DO CÓ ĐỔI KHÔNG".
	//
	// Bản trước ghi NGAY mỗi lần lý do đổi, và chỉ tiết chế 30 giây khi lý do
	// giữ nguyên. Nhưng hai lý do phổ biến nhất thay nhau nhấp nháy theo từng
	// nhịp lập lịch — safe_zone_required (67.526 dòng) và
	// scheduler_transaction_in_flight (65.088 dòng) — nên `changed` gần như
	// luôn true và cổng tiết chế không bao giờ chạm tới.
	//
	// Kết quả đo trên log 03/09/2026: SKILL_ALLOC_GUARD_SUMMARY là sự kiện
	// ĐÔNG NHẤT toàn hạm đội với 182.503 dòng trong 45 phút — nhiều hơn cả
	// COMBAT_CAST_SENT (104.229) — trong khi state của nó là IDLE ở 100% số
	// dòng và skill_points = 0, tức KHÔNG có việc gì để làm. Đó là chi phí ghi
	// log và định dạng chuỗi thuần tuý, nhân với 300 phiên.
	//
	// Tín hiệu không mất: guardReasonChanges đếm số lần lý do đổi trong cửa sổ
	// và đi kèm dòng tóm tắt, nên vẫn thấy được hiện tượng nhấp nháy.
	if !p.lastGuardAt.IsZero() && now.Sub(p.lastGuardAt) < skillPlannerGuardLogInterval {
		return
	}
	p.lastGuardAt = now
	values := []any{"reason", reason, "state", p.state,
		"reason_changes", p.guardReasonChanges, "outbound", false}
	values = append(values, fields...)
	p.guardReasonChanges = 0
	p.log.Event("SKILL_ALLOC_GUARD_SUMMARY", values...)
}

func (p *SkillPlanner) recoverGuardTimeout(now time.Time, code string) {
	if p == nil || p.guardRecoverySent || p.guardSince.IsZero() ||
		now.Sub(p.guardSince) < skillPlannerSnapshotTimeout {
		return
	}
	p.guardRecoverySent = true
	p.nextEvalAt = now.Add(skillPlannerSafeBackoff)
	p.log.Event("SKILL_ALLOC_RECOVERY_RESULT", "status", "deferred", "code", code,
		"reason", p.lastGuardReason, "state_age_seconds",
		int(now.Sub(p.guardSince).Seconds()), "retry_after_seconds",
		int(skillPlannerSafeBackoff.Seconds()), "outbound", false)
}

func (p *SkillPlanner) clearGuard() {
	if p == nil {
		return
	}
	p.lastGuardReason = ""
	p.lastGuardAt = time.Time{}
	p.guardSince = time.Time{}
	p.guardRecoverySent = false
}

func (p *SkillPlanner) releaseAllocationAdmission(now time.Time) {
	if p.allocationToken == 0 {
		return
	}
	p.allocationAdmission.Release(p.allocationToken, now)
	p.allocationToken = 0
	p.allocationQueued = false
	p.allocationHeld = false
	p.allocationQueuedAt = time.Time{}
	p.allocationSpent = 0
}

func skillAllocationSpent(level byte, remaining int32) int32 {
	available := int32(level) - 1
	if available < 0 {
		available = 0
	}
	spent := available - remaining
	if spent < 0 {
		return 0
	}
	if spent > available {
		return available
	}
	return spent
}

func (p *SkillPlanner) receiptWait() time.Duration {
	if p.config.AdminRequestWait > 0 {
		return p.config.AdminRequestWait
	}
	return 30 * time.Second
}

// skillPlannerArbiterOwner là chủ khoá ItemOperationArbiter của planner
// (spec 09 §7: Book/Formation đổi túi đồ nên giữ khoá).
const skillPlannerArbiterOwner = "skill_planner"

func (p *SkillPlanner) acquireArbiter(now time.Time) bool {
	if p.arbiter() == nil {
		return true // không có arbiter — không cần khoá
	}
	return p.arbiter().Acquire(skillPlannerArbiterOwner, now)
}

// arbiterOwned — true khi khoá đang thuộc planner (hay không tồn tại).
func (p *SkillPlanner) arbiterOwned() bool {
	if p.arbiter() == nil {
		return true
	}
	return p.arbiter().Busy() && p.arbiter().OwnedBy(skillPlannerArbiterOwner)
}

func (p *SkillPlanner) releaseArbiter() {
	if p.arbiter() != nil {
		p.arbiter().Release(skillPlannerArbiterOwner)
	}
}

// arbiter — Bot gắn ItemOperationArbiter cho planner qua setter để tránh vòng
// khởi tạo (planner được dựng trong newBot cùng lúc với arbiter).
func (p *SkillPlanner) arbiter() *ItemOperationArbiter {
	return p.itemArbiter
}

// SetItemArbiter gắn khoá ItemOperationArbiter (spec 09 §7).
func (p *SkillPlanner) SetItemArbiter(arbiter *ItemOperationArbiter) {
	p.itemArbiter = arbiter
}

// sendPacket gửi một gói và xử lý lỗi vận chuyển: throttle thì nhịn (nhịp
// sau thử lại), lỗi khác thì chờ nhịp sau — gói có thể đã ra socket, không
// được gửi chồng.
func (p *SkillPlanner) sendPacket(packet []byte, operation string) bool {
	if p.send == nil {
		return false
	}
	if err := p.send.Send(packet); err != nil {
		if !SendThrottled(err) {
			p.log.Error("SKILL_ALLOC_SEND_ERROR", "operation", operation, "error", err.Error(),
				"outbound", true)
		}
		return false
	}
	return true
}

// findItem tìm vật phẩm theo template: trả về bản đang đeo (phòng trang bị)
// và bản trong túi (nếu có).
func (p *SkillPlanner) findItem(template gsitem.Template) (equipped, bag gsitem.Item, hasEquipped, hasBag bool) {
	if p.inventory == nil {
		return gsitem.Item{}, gsitem.Item{}, false, false
	}
	slot, slotKnown := gsitem.EquipSlot(template.Detail)
	for _, item := range p.inventory.Snapshot() {
		if item.Template != template {
			continue
		}
		if item.Room == gsitem.RoomEquip && item.Y == 0 && (!slotKnown || item.X == slot) && !hasEquipped {
			equipped, hasEquipped = item, true
		}
		if isBagRoom(item.Room) && !hasBag {
			bag, hasBag = item, true
		}
	}
	return
}

// countItem đếm tổng số lượng theo template trong túi.
func (p *SkillPlanner) countItem(template gsitem.Template) int {
	if p.inventory == nil {
		return 0
	}
	total := 0
	for _, item := range p.inventory.Snapshot() {
		if item.Template == template && isBagRoom(item.Room) {
			count := int(item.Count)
			if count < 1 {
				count = 1
			}
			total += count
		}
	}
	return total
}

func isBagRoom(room uint8) bool {
	switch room {
	case gsitem.RoomMainBag, gsitem.RoomExtBagBar, gsitem.RoomExtBag1, gsitem.RoomExtBag2, gsitem.RoomExtBag3:
		return true
	default:
		return false
	}
}

// skillLevels trích cấp thật của mọi kỹ năng đã biết từ ảnh chụp 217.
func skillLevels(snapshot gsskill.Snapshot) map[int32]int32 {
	levels := make(map[int32]int32, len(snapshot.Skills))
	for _, skill := range snapshot.Skills {
		if skill.HasLevel {
			levels[skill.SkillID] = skill.Level
		}
	}
	return levels
}

// skillLevel trả về cấp của một kỹ năng từ ảnh chụp 217.
func skillLevel(snapshot gsskill.Snapshot, skillID int32) (int32, bool) {
	for _, skill := range snapshot.Skills {
		if skill.SkillID == skillID && skill.HasLevel {
			return skill.Level, true
		}
	}
	return 0, false
}

func skillState(snapshot gsskill.Snapshot, skillID int32) (gsskill.SkillState, bool) {
	for _, skill := range snapshot.Skills {
		if skill.SkillID == skillID {
			return skill, true
		}
	}
	return gsskill.SkillState{}, false
}

// allRouteSkillsZero kiểm "mọi kỹ năng của nhánh đã biết đều cấp 0" — điều
// kiện thứ ba của WAIT_RESET_STATE (spec 03 §3.5).
func allRouteSkillsZero(snapshot gsskill.Snapshot, faction, route uint8) bool {
	for _, skillID := range routeSkillIDs(nil, fmt.Sprintf("%d:%d", faction, route)) {
		if level, known := skillLevel(snapshot, skillID); known && level != 0 {
			return false
		}
	}
	return true
}

// overAllocated true khi một kỹ năng của nhánh đang CAO HƠN mục tiêu — dấu
// hiệu build_version đổi chính sách (hạ target). Phải tẩy lại, không được
// bỏ qua (spec 03 §3.8: lệch → ALLOC_STATE_DIVERGED).
func overAllocated(plan SkillPlan, snapshot gsskill.Snapshot) bool {
	for _, skillID := range routeSkillIDs(nil, plan.RouteKey) {
		level, _ := skillLevel(snapshot, skillID)
		if level > plan.Desired[skillID] {
			return true
		}
	}
	return false
}

// auraForRoute trả về vòng sáng bắt buộc của nhánh (spec 03 §6), 0 nếu nhánh
// không có vòng sáng.
func auraForRoute(faction, route uint8) int32 {
	data := gsfightplan.Canonical()
	routeKey := fmt.Sprintf("%d:%d", faction, route)
	for _, buff := range data.Buffs {
		if buff.RouteKey == routeKey && buff.Kind == gsfightplan.BuffAura {
			return buff.SkillID
		}
	}
	return 0
}

// bookTemplateString để ghi log dạng 1/14/<chỉ số>/<bậc>.
func bookTemplateString(template gsitem.Template) string {
	return fmt.Sprintf("1/%d/%d/%d", template.Detail, template.Particular, template.Level)
}

// grantQueueTemplate chuyển một Template gsitem sang dạng grantqueue để xin
// vật phẩm qua kênh grants.tsv → bot_item_grant.lua (cùng đường Càn Khôn Phù).
func grantQueueTemplate(template gsitem.Template) grantqueue.Template {
	return grantqueue.Template{
		Genre:      int(template.Genre),
		Detail:     int(template.Detail),
		Particular: int(template.Particular),
		Level:      int(template.Level),
	}
}

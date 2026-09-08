package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

// Equipper giữ cho nhân vật luôn mặc bộ đồ tốt nhất mà cấp hiện tại cho phép.
//
// Đây là phần KHÁC HẲN với việc mặc đồ trong Onboarder, và tách ra là có lý do:
//
//   - Onboarder chạy MỘT LẦN lúc tạo nhân vật, mặc đúng bộ đồ hỗ trợ mà Túi Tân
//     Thủ vừa cho. Nó là một chuỗi thao tác có thứ tự, xong là thôi.
//   - Equipper chạy MÃI. Nhân vật lên cấp thì mốc trang bị mở ra theo: bộ 4x
//     mặc được ở cấp 40 sẽ bị bộ 5x, rồi 8x thay thế khi tới cấp. Không có phần
//     này thì bot mặc bộ đồ đầu đời cho tới lúc ngừng chạy.
//
// Trang bị thường được xếp theo YÊU CẦU CẤP đọc từ setting của server. Riêng
// ngựa xếp theo ItemValue vì tài phú mới phân biệt đúng các ngựa cùng Level=4.
// Bot không cộng toàn bộ chỉ số; cường hoá chỉ là tie-breaker cuối cùng sau
// phẩm chất nền, còn ngọc và hiệu ứng bộ không được suy đoán.
type Equipper struct {
	config       Config
	log          *botlog.Logger
	send         Sender
	character    *gschar.Tracker
	inventory    *gsitem.Inventory
	arbiter      *ItemOperationArbiter
	limiter      *OperationLimiter
	craftCatalog *CraftCatalog

	nextScan  time.Time
	lastLevel byte
	started   bool

	// idleRevision ghi lại ảnh túi mà vòng quét gần nhất đã soi HẾT mà không
	// tìm được món nào mặc được. idleKnown false nghĩa là chưa quét lần nào từ
	// khi túi đổi.
	//
	// Vì sao phải có: bộ điều phối task hỏi "có món tốt hơn không" bằng
	// snapshotDirectEquipmentUpgradeSlots — thước đó đọc thẳng
	// snapshot.Equipment.Upgrades. Vòng quét ở đây lại lọc thêm bằng
	// classifyBagEquipmentCandidate (đúng loại vũ khí, đủ điều kiện mặc, đúng
	// chất lượng F8 cam 4%). Hai thước lệch nhau thì task READY mỗi phút, bước
	// chạy không làm gì, rồi COOLDOWN 60 giây — lặp vô hạn.
	//
	// Đo trên phase18: MộDungPhục (char_id=42a7a80c4e6a) lặp đúng cặp
	// READY/confirmed_equipment_upgrade -> COOLDOWN/equipment_scan_cooldown mỗi
	// 60 giây tới hết log, kéo theo ENHANCE_EQUIPMENT đỗ ở
	// dependency_pending:EQUIP_NEW_EQUIPMENT và MOVE ở forge_workflow_pending —
	// tức nhân vật đứng chết tại quầy tạp hoá Đạo Hương Thôn. Cả hạm đội có
	// 4.311 dòng EQUIP_CRAFTED_SKIPPED, đúng những món mà hai thước bất đồng.
	idleRevision uint64
	idleKnown    bool

	// profileIdleRevision/profileIdleKnown là bản sao của cặp trên cho vòng quét
	// TickMinimumCombatProfile.
	//
	// Vì sao cần bản riêng: cặp idleRevision chỉ được ghi cho vòng quét ĐẦY ĐỦ,
	// nên nhánh sửa hồ sơ chiến đấu tối thiểu — nhánh chạy khi onboard_phase =
	// profile_repair_pending — không bao giờ có cách nào nói "đã soi hết, không
	// mặc được gì". Kết quả là đúng cái livelock hai-thước-đo mà idleRevision
	// sinh ra để chặn, chỉ ở một bản sao khác:
	// reconcileMinimumCombatProfileEquip trả READY vì
	// snapshotDirectCombatProfileUpgradeSlots thấy món tốt hơn, còn vòng quét
	// lọc thêm bằng ma trận cường hoá +8 rồi bỏ qua chính món đó.
	//
	// Đo trên soak 25/08: Raiden (char_id=f9e4143a4ed5) đứng ở
	// onboard_phase=profile_repair_pending với equipped=0 suốt phiên, kèm 11
	// dòng EQUIP_CRAFTED_SKIPPED reason=not_f8_orange_4_percent.
	profileIdleRevision uint64
	profileIdleKnown    bool

	// waiting covers the whole transaction, from request through authoritative
	// inventory confirmation. A successful receipt alone must not release the
	// item lane because a resend on stale positions can swap the equipment back.
	waiting                bool
	waitingID              uint32
	waitingDropID          uint32
	waitingPickRoom        uint8
	waitingPickX           uint8
	waitingPickY           uint8
	waitingSlot            uint8
	waitingSent            time.Time
	waitingRevision        uint64
	waitingReceipt         bool
	waitingReceiptAt       time.Time
	waitingTerminalUntil   time.Time
	waitingReceiptConflict bool
	waitingConflictReason  string
	waitingResult          gsitem.SwitchResult
	waitingConfirmed       bool
	waitingConfirmation    string
	waitingConflictRev     uint64
	waitingConflictLog     bool

	// inventoryDirty đánh thức vòng quét khi vật phẩm đến muộn. Các gói sync của
	// một đợt cấp đồ đến rời nhau, nên chờ AutoEquipDelay kể từ gói cuối cùng để
	// không quyết định trên một ảnh túi mới đồng bộ được một nửa.
	inventoryDirty   bool
	inventoryChanged time.Time

	// retryAt chặn tạm từng món sau lỗi. Không được gửi lại trên ảnh túi cũ: ô
	// nguồn lúc đó có thể đã chứa món bị thay ra và lệnh lặp sẽ mặc ngược.
	retryAt         map[uint32]time.Time
	failures        map[uint32]int
	reconcileFence  map[uint8]equipReconcileFence
	qualityRejected map[uint32]struct{}

	equipped int
	rejected int
}

// genreRank xếp hạng độ quý của trang bị, chỉ dùng để phân định khi hai món đòi
// CÙNG một cấp. KE_ITEM_GENRE: 1 thường/lam, 2 tím, 3 hoàng kim, 4 xanh.
var genreRank = map[uint8]int{
	gsitem.GenreEquipGeneral: 0,
	gsitem.GenreEquipPurple:  1,
	gsitem.GenreEquipGold:    2,
	gsitem.GenreEquipGreen:   3,
}

// candidate là một món đang xét cho một ô trang bị, kèm điểm để so sánh.
type candidate struct {
	item          gsitem.Item
	score         [5]int64
	requiredLevel uint8
	itemValue     uint32
	known         bool
}

// equipReconcileFence blocks one slot after an unknown switch outcome. A seen
// terminal packet may allow exact postcondition recovery; a missing terminal
// packet always requires a rebuilt session because server unlock is unknown.
type equipReconcileFence struct {
	reason                  string
	postconditionCanRecover bool
	itemID                  uint32
	dropID                  uint32
	pickRoom                uint8
	pickX                   uint8
	pickY                   uint8
	sendRevision            uint64
	conflictRev             uint64
	blockedRev              uint64
}

// EquipRecoveryDetail identifies the exact switch that cannot be made safe
// from the current local inventory and therefore requires a fresh login snapshot.
type EquipRecoveryDetail struct {
	Reason           string
	ItemID           uint32
	ReplacedItemID   uint32
	Slot             uint8
	PickRoom         uint8
	PickX            uint8
	PickY            uint8
	SendRevision     uint64
	ConflictRevision uint64
	BlockedRevision  uint64
}

// better cho biết món này có hơn hẳn món kia không.
//
// So sánh CHẶT: bằng điểm thì giữ nguyên món đang mặc. Nếu cho phép hoán đổi khi
// bằng điểm, hai món giống hệt nhau sẽ đổi chỗ cho nhau mãi mãi, mỗi vòng một
// gói tin gửi lên GameServer.
func (c candidate) better(other candidate) bool {
	for index := range c.score {
		if c.score[index] != other.score[index] {
			return c.score[index] > other.score[index]
		}
	}
	return false
}

// NewEquipper tạo bộ giữ trang bị.
func NewEquipper(config Config, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory) *Equipper {
	return NewControlledEquipper(config, log, send, character, inventory, nil, nil)
}

// NewControlledEquipper shares the inventory lane and process-wide action
// budget with the other item workflows.
func NewControlledEquipper(config Config, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory, arbiter *ItemOperationArbiter,
	limiter *OperationLimiter) *Equipper {

	return &Equipper{
		config:          config,
		log:             log,
		send:            send,
		character:       character,
		inventory:       inventory,
		arbiter:         arbiter,
		limiter:         limiter,
		retryAt:         make(map[uint32]time.Time),
		failures:        make(map[uint32]int),
		reconcileFence:  make(map[uint8]equipReconcileFence),
		qualityRejected: make(map[uint32]struct{}),
	}
}

func (e *Equipper) SetCraftCatalog(catalog *CraftCatalog) {
	if e != nil {
		e.craftCatalog = catalog
	}
}

// OnInventoryChanged wakes the normal scanner after a quiet delay. An active
// acknowledged transaction is the exception: every authoritative inventory
// mutation is immediately checked against its exact item/slot postcondition.
func (e *Equipper) OnInventoryChanged(now time.Time) {
	if e == nil {
		return
	}
	e.inventoryDirty = true
	e.inventoryChanged = now
	e.clearIdleScan()
	if e.waiting && e.waitingReceipt {
		e.confirmWaiting(now)
	}
}

// Handle nhận kết quả của lệnh mặc đồ. Trả về true khi gói này thuộc về Equipper.
func (e *Equipper) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if e == nil || !e.waiting {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			e.markWaitingProtocolConflict("malformed_switch_result")
			e.log.Error("EQUIP_RECEIPT_MALFORMED",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"bytes", len(packet.Payload),
				"action", "keep_lane_and_request_authoritative_reconnect")
			return true
		}
		if !e.matchesWaitingResult(result) {
			e.markWaitingProtocolConflict("switch_result_endpoint_mismatch")
			e.log.Error("EQUIP_RECEIPT_MISMATCH",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"expected_pick_room", e.waitingPickRoom,
				"expected_pick_x", e.waitingPickX,
				"expected_pick_y", e.waitingPickY,
				"pick_room", result.PickRoom,
				"pick_x", result.PickX,
				"pick_y", result.PickY,
				"drop_room", result.DropRoom,
				"drop_x", result.DropX,
				"drop_y", result.DropY,
				"action", "keep_lane_and_request_authoritative_reconnect")
			return true
		}
		if e.waitingReceipt {
			if result.Success != e.waitingResult.Success {
				e.markWaitingProtocolConflict("conflicting_switch_results")
				e.log.Error("EQUIP_RECEIPT_CONFLICT",
					"item_id", e.waitingID,
					"slot", gsitem.SlotName(e.waitingSlot),
					"first_success", e.waitingResult.Success,
					"duplicate_success", result.Success,
					"action", "wait_switch_end_then_reconnect")
			} else if result.Success && !e.waitingConfirmed {
				e.confirmWaiting(now)
			}
			return true
		}
		e.waitingReceipt = true
		e.waitingReceiptAt = now
		e.waitingTerminalUntil = now.Add(positiveDuration(e.config.AutoEquipTimeout, 5*time.Second))
		e.waitingResult = result
		if !result.Success {
			e.log.Event("EQUIP_RECEIPT_REJECTED",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"terminal_pending", true)
			return true
		}
		e.log.Event("EQUIP_RECEIPT_OK",
			"item_id", e.waitingID,
			"slot", gsitem.SlotName(e.waitingSlot),
			"replaces_item_id", e.waitingDropID,
			"terminal_pending", true)
		e.log.Event("EQUIP_CONFIRM_PENDING",
			"item_id", e.waitingID,
			"slot", gsitem.SlotName(e.waitingSlot),
			"until", e.waitingTerminalUntil)
		e.confirmWaiting(now)
		return true
	case gsitem.ProtocolSwitchEnd:
		if e.waitingReceiptConflict {
			reason := e.waitingConflictReason
			if reason == "" {
				reason = "conflicting_switch_results"
			}
			e.fenceWaiting(reason, false)
			e.log.Error("EQUIP_SWITCH_END_CONFLICT",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"reason", reason,
				"receipt_seen", e.waitingReceipt,
				"action", "request_authoritative_reconnect")
			e.finish(now, false, "session_recovery_required")
			return true
		}
		if !e.waitingReceipt {
			e.log.Event("EQUIP_SWITCH_END_NO_RESULT",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot))
			e.finish(now, false, "no_result")
			return true
		}
		e.log.Event("EQUIP_SWITCH_END",
			"item_id", e.waitingID,
			"slot", gsitem.SlotName(e.waitingSlot),
			"receipt_success", e.waitingResult.Success,
			"postcondition_confirmed", e.waitingConfirmed)
		if !e.waitingResult.Success {
			e.finish(now, false, "server_result")
			return true
		}
		if !e.waitingConfirmed {
			e.confirmWaiting(now)
		}
		if e.waitingConfirmed {
			e.finish(now, true, e.waitingConfirmation)
			return true
		}
		e.fenceWaiting("postcondition_unresolved_after_switch_end", true)
		e.log.Error("EQUIP_CONFIRM_UNRESOLVED",
			"item_id", e.waitingID,
			"slot", gsitem.SlotName(e.waitingSlot),
			"send_revision", e.waitingRevision,
			"conflict_revision", e.waitingConflictRev,
			"action", "release_lane_and_request_authoritative_reconnect")
		e.finish(now, false, "reconcile_required")
		return true
	}
	return false
}

// Active reports an equip request already sent to the server. A dirty
// inventory alone is only queued work and must not interrupt PK/activity maps.
func (e *Equipper) Active() bool {
	return e != nil && e.waiting
}

// RecoveryRequired reports a fail-closed switch that released the shared item
// lane but must rebuild inventory from a fresh authoritative login snapshot.
func (e *Equipper) RecoveryRequired() bool {
	_, required := e.RecoveryDetail()
	return required
}

// RecoveryDetail returns the lowest fenced slot deterministically for logging
// and session-recovery routing. An exact late postcondition needs no reconnect.
func (e *Equipper) RecoveryDetail() (EquipRecoveryDetail, bool) {
	if e == nil || e.inventory == nil || len(e.reconcileFence) == 0 {
		return EquipRecoveryDetail{}, false
	}
	selected := -1
	var selectedFence equipReconcileFence
	for slot, fence := range e.reconcileFence {
		if fence.postconditionCanRecover && e.inventory.EquipTransactionConfirmed(fence.itemID, fence.dropID,
			fence.pickRoom, fence.pickX, fence.pickY, slot) {
			continue
		}
		if selected < 0 || int(slot) < selected {
			selected = int(slot)
			selectedFence = fence
		}
	}
	if selected < 0 {
		return EquipRecoveryDetail{}, false
	}
	return EquipRecoveryDetail{
		Reason:           selectedFence.reason,
		ItemID:           selectedFence.itemID,
		ReplacedItemID:   selectedFence.dropID,
		Slot:             uint8(selected),
		PickRoom:         selectedFence.pickRoom,
		PickX:            selectedFence.pickX,
		PickY:            selectedFence.pickY,
		SendRevision:     selectedFence.sendRevision,
		ConflictRevision: selectedFence.conflictRev,
		BlockedRevision:  selectedFence.blockedRev,
	}, true
}

func (e *Equipper) Queued() bool {
	return e != nil && e.inventoryDirty
}

func (e *Equipper) NextEligibleAt(now time.Time) (time.Time, bool) {
	if e == nil || e.waiting {
		return time.Time{}, false
	}
	if e.inventoryDirty {
		next := e.inventoryChanged.Add(e.config.AutoEquipDelay)
		if now.Before(next) {
			return next, true
		}
		return time.Time{}, false
	}
	if e.character != nil {
		state := e.character.State()
		if state.HasLevel && state.Level != e.lastLevel {
			return time.Time{}, false
		}
	}
	if !e.nextScan.IsZero() && now.Before(e.nextScan) {
		return e.nextScan, true
	}
	return time.Time{}, false
}

// Tick rà lại túi đồ theo chu kỳ và mặc món tốt hơn nếu có.
func (e *Equipper) Tick(now time.Time) {
	e.tick(now, nil, 0)
}

func (e *Equipper) TickCombatSlots(now time.Time, slots []uint8) {
	allowed := make(map[uint8]bool, len(slots))
	for _, slot := range slots {
		allowed[slot] = true
	}
	e.tick(now, allowed, 0)
}

// TickMinimumCombatProfile scans only the ten mandatory combat slots and
// rejects equipment whose enhancement matrix cannot reach the +8 profile.
func (e *Equipper) TickMinimumCombatProfile(now time.Time) {
	allowed := make(map[uint8]bool, len(primaryEquipmentSlots))
	for _, slot := range primaryEquipmentSlots {
		allowed[slot] = true
	}
	e.tick(now, allowed, minimumCombatEnhanceTarget)
}

func (e *Equipper) tick(now time.Time, allowedSlots map[uint8]bool, minimumEnhanceCapacity uint8) {
	if e == nil {
		return
	}
	if e.waiting {
		if e.waitingReceipt && e.waitingResult.Success && !e.waitingConfirmed {
			e.confirmWaiting(now)
		}
		deadline := e.waitingSent.Add(positiveDuration(e.config.AutoEquipTimeout, 5*time.Second))
		if e.waitingReceipt {
			deadline = e.waitingTerminalUntil
		}
		if now.Before(deadline) {
			return
		}
		recoveryReason := "switch_end_timeout"
		if e.waitingReceiptConflict {
			recoveryReason = e.waitingConflictReason
			if recoveryReason == "" {
				recoveryReason = "conflicting_switch_results_end_timeout"
			}
		} else if !e.waitingReceipt {
			recoveryReason = "switch_result_and_end_timeout"
		}
		e.fenceWaiting(recoveryReason, false)
		e.log.Error("EQUIP_TERMINAL_TIMEOUT",
			"item_id", e.waitingID,
			"slot", gsitem.SlotName(e.waitingSlot),
			"receipt_seen", e.waitingReceipt,
			"receipt_at", e.waitingReceiptAt,
			"terminal_deadline", deadline,
			"receipt_success", e.waitingReceipt && e.waitingResult.Success,
			"postcondition_confirmed", e.waitingConfirmed,
			"action", "request_authoritative_reconnect")
		e.finish(now, false, "session_recovery_required")
		return
	}
	if e.inventoryDirty {
		if now.Sub(e.inventoryChanged) < e.config.AutoEquipDelay {
			return
		}
		e.inventoryDirty = false
		e.nextScan = time.Time{}
		e.clearIdleScan()
	}

	state := e.character.State()
	if !state.HasLevel {
		return // chưa biết cấp thì chưa so được điều kiện mặc
	}
	// Lên cấp có thể làm những món từng bị từ chối mặc được. Rà lại ngay thay vì
	// đợi hết chu kỳ, đồng thời xoá backoff để cho chúng cơ hội mới.
	if state.Level != e.lastLevel {
		if e.started {
			e.log.Event("EQUIP_LEVEL_CHANGED", "from", e.lastLevel, "to", state.Level)
		}
		e.lastLevel = state.Level
		e.started = true
		clear(e.retryAt)
		clear(e.failures)
		e.nextScan = time.Time{}
		e.clearIdleScan()
	}
	if now.Before(e.nextScan) {
		return
	}
	e.nextScan = now.Add(e.config.AutoEquipInterval)
	e.scan(now, state, allowedSlots, minimumEnhanceCapacity)
}

// scan tìm ô trang bị đầu tiên có món tốt hơn trong túi và gửi lệnh mặc.
//
// Mỗi nhịp chỉ xử lý MỘT ô: lệnh mặc làm đổi vị trí ô của cả hai món liên quan,
// nên mọi tính toán dựa trên ảnh chụp túi cũ đều hết hiệu lực ngay sau đó.
func (e *Equipper) scan(now time.Time, state gschar.State, allowedSlots map[uint8]bool,
	minimumEnhanceCapacity uint8) {
	who := characterFor(state)
	snapshot, inventoryRevision := e.inventory.SnapshotWithRevision()
	e.pruneItemState(snapshot)

	worn := make(map[uint8]candidate)
	ambiguousWorn := make(map[uint8]bool)
	best := make(map[uint8]candidate)
	var earliestRetry time.Time
	for slot, fence := range e.reconcileFence {
		if !fence.postconditionCanRecover || !e.inventory.EquipTransactionConfirmed(fence.itemID, fence.dropID,
			fence.pickRoom, fence.pickX, fence.pickY, slot) {
			continue
		}
		delete(e.reconcileFence, slot)
		delete(e.retryAt, fence.itemID)
		e.log.Event("EQUIP_RECONCILE_RECOVERED",
			"reason", fence.reason,
			"item_id", fence.itemID,
			"slot", gsitem.SlotName(slot),
			"send_revision", fence.sendRevision,
			"conflict_revision", fence.conflictRev,
			"blocked_revision", fence.blockedRev,
			"inventory_revision", inventoryRevision)
	}

	// Inventory iteration order is unstable, so learn every worn slot before
	// filtering direct candidates by the current enhancement level.
	for _, item := range snapshot {
		slot, valid := exactWornEquipmentSlot(item)
		if !valid || allowedSlots != nil && !allowedSlots[slot] {
			continue
		}
		if ambiguousWorn[slot] {
			continue
		}
		if _, duplicate := worn[slot]; duplicate {
			delete(worn, slot)
			ambiguousWorn[slot] = true
			continue
		}
		worn[slot] = scoreCandidate(item, who)
	}

	for _, item := range snapshot {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		if allowedSlots != nil && !allowedSlots[slot] {
			continue
		}
		switch {
		case item.Room == gsitem.RoomEquip:
			continue
		case gsitem.IsBagRoom(item.Room):
			entry, candidateSlot, reason, eligible := classifyBagEquipmentCandidate(item, who, e.craftCatalog)
			if !eligible {
				if reason != "maker_sync_incomplete" && reason != "not_f8_orange_4_percent" {
					continue
				}
				if _, logged := e.qualityRejected[item.ID]; !logged {
					e.qualityRejected[item.ID] = struct{}{}
					// custom_type/custom_synced để đối chiếu THẲNG với
					// FORGE_REPLACEMENT_SKIPPED của cùng item_id: hai gác cổng
					// dùng chung classifyBagEquipmentCandidate, nên hai kết luận
					// khác nhau trên cùng một món chỉ có thể do gói đồng bộ
					// custom tới giữa hai lần hỏi. Không có hai cột này thì
					// không phân biệt được "chính sách chất lượng từ chối" với
					// "hai thước đo lệch nhau" — đúng câu hỏi bỏ ngỏ của mục 4.
					e.log.Event("EQUIP_CRAFTED_SKIPPED", "item_id", item.ID,
						"reason", reason, "genre", item.Template.Genre,
						"detail", item.Template.Detail,
						"particular", item.Template.Particular,
						"level", item.Template.Level,
						"custom_type", item.CustomType,
						"custom_synced", item.HasSyncFields(gsitem.SyncCustom),
						// [FIX_ORANGE_4PC_DIAG 2026-09-08] series của MÓN và các
						// series mà catalog đăng ký cho ĐÚNG template này. Hai cột
						// khác nhau = khoá tra cứu lệch ở vế Series, tức món 4%
						// thật bị gạch nhầm; catalog_series rỗng = món này thật sự
						// không phải sản phẩm 4%.
						"series", item.Series,
						"catalog_series", formatUint8List(
							e.craftCatalog.OrangeFourPercentTemplateSeries(item.Template)),
						"enhance", item.Enhance)
				}
				continue
			}
			slot = candidateSlot
			if ambiguousWorn[slot] {
				continue
			}
			if minimumEnhanceCapacity != 0 && entry.item.Enhance < minimumEnhanceCapacity &&
				matrixEnhanceLimit(entry.item) < minimumEnhanceCapacity {
				continue
			}
			if _, blocked := e.reconcileFence[slot]; blocked {
				continue
			}
			if current, occupied := worn[slot]; occupied {
				if !current.item.HasSyncFields(gsitem.SyncEquipmentFields) ||
					entry.item.Enhance < current.item.Enhance {
					continue
				}
			}
			if retry, seen := e.retryAt[item.ID]; seen && now.Before(retry) {
				if earliestRetry.IsZero() || retry.Before(earliestRetry) {
					earliestRetry = retry
				}
				continue
			}
			delete(e.retryAt, item.ID)
			if current, exists := best[slot]; exists && !entry.better(current) {
				continue
			}
			best[slot] = entry
		}
	}

	for _, target := range slotOrder {
		entry, has := best[target]
		if !has {
			continue
		}
		current, occupied := worn[target]
		if occupied {
			if !current.item.HasSyncFields(gsitem.SyncEquipmentFields) {
				continue
			}
			// Món chưa có trong bảng setting thì không có cơ sở nào để nói nó
			// hơn món đang mặc. Đừng cởi đồ tốt ra vì một dấu hỏi.
			if !entry.known || !entry.better(current) {
				continue
			}
			// A lower enhancement needs the private transfer workflow. Equipper
			// must never bypass it when the feature is disabled or rejected.
			if entry.item.Enhance < current.item.Enhance {
				continue
			}
		}
		// Ô trống thì món lạ vẫn đáng mặc: không biết yêu cầu của nó không có
		// nghĩa là không mặc được, mà mặc hụt cũng chỉ tốn đúng một gói.
		e.clearIdleScan()
		e.equip(now, entry, current, occupied, target)
		return
	}
	// Tick đã đặt lịch quét định kỳ trước khi vào scan. Nếu một món đang backoff
	// ngắn hơn chu kỳ đó thì giữ đúng mốc thử lại, không bỏ quên nó thêm 60 giây.
	if !earliestRetry.IsZero() {
		// Còn món đang chờ hết backoff thì vòng quét này CHƯA kết luận được gì.
		if earliestRetry.Before(e.nextScan) {
			e.nextScan = earliestRetry
		}
		e.clearIdleScan()
		return
	}
	// Quét hết ảnh túi này mà không có gì mặc được, và cũng không có món nào
	// đang chờ thử lại. Ghi lại để bộ điều phối chốt NOT_APPLICABLE thay vì
	// READY lại sau mỗi chu kỳ. Chỉ ghi cho vòng quét ĐẦY ĐỦ: hai biến thể lọc
	// theo ô (TickCombatSlots, TickMinimumCombatProfile) không soi hết túi.
	if allowedSlots == nil && minimumEnhanceCapacity == 0 {
		e.idleRevision = inventoryRevision
		e.idleKnown = true
		return
	}
	if minimumEnhanceCapacity == minimumCombatEnhanceTarget {
		e.profileIdleRevision = inventoryRevision
		e.profileIdleKnown = true
	}
}

func (e *Equipper) clearIdleScan() {
	if e == nil {
		return
	}
	e.idleRevision = 0
	e.idleKnown = false
	e.profileIdleRevision = 0
	e.profileIdleKnown = false
}

// IdleForCurrentInventory đúng khi vòng quét ĐẦY ĐỦ gần nhất đã soi hết đúng
// ảnh túi hiện tại và không tìm được món nào mặc được.
func (e *Equipper) IdleForCurrentInventory() bool {
	if e == nil || !e.idleKnown || e.waiting || e.inventoryDirty || e.inventory == nil {
		return false
	}
	return e.inventory.Revision() == e.idleRevision
}

// IdleForMinimumCombatProfile đúng khi vòng quét hồ sơ chiến đấu tối thiểu gần
// nhất đã soi hết đúng ảnh túi hiện tại và không tìm được món nào mặc được.
//
// Một vòng quét ĐẦY ĐỦ kết luận "không có gì" cũng đủ trả lời câu hỏi hẹp hơn
// này: tập ô của nó bao trùm mười ô bắt buộc.
func (e *Equipper) IdleForMinimumCombatProfile() bool {
	if e == nil || e.waiting || e.inventoryDirty || e.inventory == nil {
		return false
	}
	revision := e.inventory.Revision()
	if e.profileIdleKnown && revision == e.profileIdleRevision {
		return true
	}
	return e.idleKnown && revision == e.idleRevision
}

func exactWornEquipmentSlot(item gsitem.Item) (uint8, bool) {
	if item.Room != gsitem.RoomEquip || item.Y != 0 ||
		!gsitem.IsEquipGenre(item.Template.Genre) ||
		!item.HasSyncFields(gsitem.SyncEquipmentFields) {
		return 0, false
	}
	slot, known := gsitem.EquipSlot(item.Template.Detail)
	return slot, known && slot == item.X
}

func (e *Equipper) pruneItemState(snapshot []gsitem.Item) {
	if len(e.retryAt) == 0 && len(e.failures) == 0 && len(e.qualityRejected) == 0 {
		return
	}
	present := make(map[uint32]struct{}, len(snapshot))
	for _, item := range snapshot {
		present[item.ID] = struct{}{}
	}
	for itemID := range e.retryAt {
		if _, exists := present[itemID]; !exists {
			delete(e.retryAt, itemID)
		}
	}
	for itemID := range e.failures {
		if _, exists := present[itemID]; !exists {
			delete(e.failures, itemID)
		}
	}
	for itemID := range e.qualityRejected {
		if _, exists := present[itemID]; !exists {
			delete(e.qualityRejected, itemID)
		}
	}
}

// usable loại sớm những món chắc chắn không mặc được ở trạng thái hiện tại.
func (c candidate) usable() bool { return c.score[0] >= 0 }

// classifyBagEquipmentCandidate is the single policy gate shared by onboarding,
// continuous auto-equip, snapshots, and forge replacement. It is deliberately
// pure so every caller reaches the same decision without hidden controller state.
func classifyBagEquipmentCandidate(item gsitem.Item, who gsequip.Character,
	catalog *CraftCatalog) (candidate, uint8, string, bool) {

	if !gsitem.IsEquipGenre(item.Template.Genre) {
		return candidate{}, 0, "not_equipment", false
	}
	if !gsitem.IsBagRoom(item.Room) {
		return candidate{}, 0, "not_in_bag", false
	}
	slot, ok := gsitem.EquipSlot(item.Template.Detail)
	if !ok {
		return candidate{}, 0, "unknown_equipment_slot", false
	}
	if !item.HasSyncFields(gsitem.SyncEquipmentFields) {
		return candidate{}, slot, "equipment_sync_incomplete", false
	}
	if !exactWeaponAllowed(item, who) {
		return candidate{}, slot, "weapon_category_mismatch", false
	}
	if allowed, reason := craftedEquipmentAllowed(item, catalog); !allowed {
		return candidate{}, slot, reason, false
	}
	entry := scoreCandidate(item, who)
	if !entry.usable() {
		return entry, slot, "requirements_not_met", false
	}
	return entry, slot, "", true
}

// characterFor đổi trạng thái nhân vật sang dạng gsequip dùng để đối chiếu điều
// kiện mặc. Ngũ hành không có trong gói nào của server mà suy ra từ môn phái.
func characterFor(state gschar.State) gsequip.Character {
	who := gsequip.Character{
		Level:   state.Level,
		Sex:     state.Sex,
		Faction: state.Faction,
		Route:   state.Route,
	}
	if faction, ok := gsfaction.Get(state.Faction); ok {
		who.Series = faction.Series
		if route, found := faction.Route(state.Route); found {
			who.WeaponCategory = route.WeaponCategory
		}
	}
	return who
}

func craftedEquipmentAllowed(item gsitem.Item, catalog *CraftCatalog) (bool, string) {
	if catalog != nil && catalog.IsCraftProduct(item.Template, item.Series) &&
		!item.HasSyncFields(gsitem.SyncCustom) {
		return false, "maker_sync_incomplete"
	}
	if item.CustomType != gsitem.CustomTypeMaker {
		return true, ""
	}
	if catalog == nil || !catalog.IsOrangeFourPercentProduct(item.Template, item.Series) {
		return false, "not_f8_orange_4_percent"
	}
	if !gsitem.IsWeaponDetail(item.Template.Detail) {
		return true, ""
	}
	return true, ""
}

func exactWeaponAllowed(item gsitem.Item, who gsequip.Character) bool {
	if !gsitem.IsWeaponDetail(item.Template.Detail) {
		return true
	}
	requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
		item.Template.Particular, item.Template.Level)
	return known && requirement.WeaponCategory != 0 && who.WeaponCategory != 0 &&
		requirement.WeaponCategory == who.WeaponCategory
}

// scoreCandidate chấm điểm một món. Trang bị thường ưu tiên yêu cầu cấp, độ quý
// và bậc đồ. Riêng ngựa ưu tiên ItemValue vì nhiều ngựa cùng bậc nhưng tài phú
// chênh nhau hàng trăm triệu.
//
// Điểm -1 ở vị trí đầu nghĩa là nhân vật KHÔNG mặc được món này.
//
// Hàm cấp package chứ không phải method: Onboarder cũng cần đúng thang điểm này
// để chọn một món cho mỗi ô, và hai nơi chấm điểm khác nhau thì bot sẽ tự cởi ra
// mặc vào giữa hai lần rà.
func scoreCandidate(item gsitem.Item, who gsequip.Character) candidate {
	requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
		item.Template.Particular, item.Template.Level)
	entry := candidate{
		item:          item,
		known:         known,
		requiredLevel: requirement.Level,
		itemValue:     requirement.ItemValue,
	}
	if known && !requirement.Allows(who) {
		entry.score = [5]int64{-1, 0, 0, 0, 0}
		return entry
	}
	if slot, ok := gsitem.EquipSlot(item.Template.Detail); ok && slot == gsitem.SlotHorse {
		entry.score = [5]int64{
			int64(requirement.ItemValue),
			int64(requirement.Level),
			int64(genreRank[item.Template.Genre]),
			int64(item.Template.Level),
			int64(item.Enhance),
		}
		return entry
	}
	entry.score = [5]int64{
		int64(requirement.Level),
		int64(genreRank[item.Template.Genre]),
		int64(item.Template.Level),
		0,
		int64(item.Enhance),
	}
	return entry
}

// equip gửi lệnh mặc một món và chuyển sang trạng thái chờ kết quả.
func (e *Equipper) equip(now time.Time, entry, current candidate, occupied bool, slot uint8) {
	// Tra lại vị trí ô theo id ngay trước khi gửi: ảnh chụp túi có thể đã cũ.
	item, dropItem, dropOccupied, sendRevision, ok := e.inventory.EquipEndpoints(entry.item.ID, slot)
	if !ok {
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	actualSlot, slotOK := gsitem.EquipSlot(item.Template.Detail)
	if !slotOK || actualSlot != slot {
		e.log.Error("EQUIP_PREPARE_CONFLICT",
			"item_id", item.ID,
			"slot", gsitem.SlotName(slot),
			"reason", "candidate_slot_changed")
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	expectedDropID := uint32(0)
	switch {
	case occupied && (!dropOccupied || current.item.ID == 0 || dropItem.ID != current.item.ID):
		e.log.Error("EQUIP_PREPARE_CONFLICT",
			"item_id", item.ID,
			"slot", gsitem.SlotName(slot),
			"reason", "worn_item_changed",
			"expected_item_id", current.item.ID,
			"observed_item_id", dropItem.ID,
			"observed", dropOccupied)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	case !occupied && dropOccupied:
		e.log.Error("EQUIP_PREPARE_CONFLICT",
			"item_id", item.ID,
			"slot", gsitem.SlotName(slot),
			"reason", "empty_slot_became_occupied",
			"observed_item_id", dropItem.ID)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	case dropOccupied:
		expectedDropID = dropItem.ID
	}
	if e.arbiter != nil && !e.arbiter.Acquire("equipper", now) {
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	if e.limiter != nil && !e.limiter.Allow(now) {
		if e.arbiter != nil {
			e.arbiter.Release("equipper")
		}
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	if err := e.send.Send(gsitem.BuildEquip(item.Room, item.X, item.Y, slot)); err != nil {
		if e.arbiter != nil {
			e.arbiter.Release("equipper")
		}
		if SendThrottled(err) {
			e.nextScan = now.Add(taskPollInterval)
			return
		}
		e.log.Error("EQUIP_SEND_FAIL", "slot", gsitem.SlotName(slot), "error", err)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
		return
	}
	fields := []any{
		"item_id", item.ID,
		"slot", gsitem.SlotName(slot),
		"pick_room", item.Room,
		"pick_x", item.X,
		"pick_y", item.Y,
		"genre", item.Template.Genre,
		"detail", item.Template.Detail,
		"particular", item.Template.Particular,
		"item_level", item.Template.Level,
		"enhance", item.Enhance,
		"req_level", entry.requiredLevel,
		"char_level", e.lastLevel,
		"known", entry.known,
	}
	if slot == gsitem.SlotHorse {
		fields = append(fields, "item_value", entry.itemValue)
	}
	if occupied {
		fields = append(fields,
			"replaces_item_id", expectedDropID,
			"replaces_genre", current.item.Template.Genre,
			"replaces_detail", current.item.Template.Detail,
			"replaces_particular", current.item.Template.Particular,
			"replaces_item_level", current.item.Template.Level,
			"replaces_enhance", current.item.Enhance,
			"replaces_req_level", current.requiredLevel)
		if slot == gsitem.SlotHorse {
			fields = append(fields, "replaces_item_value", current.itemValue)
		}
	}
	e.log.Event("EQUIP_SENT", fields...)

	e.waiting = true
	e.waitingID = item.ID
	e.waitingDropID = expectedDropID
	e.waitingPickRoom = item.Room
	e.waitingPickX = item.X
	e.waitingPickY = item.Y
	e.waitingSlot = slot
	e.waitingSent = now
	e.waitingRevision = sendRevision
}

func (e *Equipper) matchesWaitingResult(result gsitem.SwitchResult) bool {
	return result.PickRoom == e.waitingPickRoom && result.PickX == e.waitingPickX &&
		result.PickY == e.waitingPickY && result.DropRoom == gsitem.RoomEquip &&
		result.DropX == e.waitingSlot && result.DropY == 0
}

// confirmWaiting reconciles the authoritative switch receipt with the exact
// pick/drop identities captured before send. It deliberately keeps waiting on
// a conflict so a late inventory sync can resolve the transaction safely.
func (e *Equipper) confirmWaiting(_ time.Time) bool {
	if e == nil || !e.waiting || !e.waitingReceipt || !e.waitingResult.Success {
		return false
	}
	if e.waitingConfirmed {
		return true
	}
	reconciled := e.inventory.ReconcileEquipResult(e.waitingResult, e.waitingID, e.waitingDropID)
	if reconciled == gsitem.SwitchConflict {
		e.waitingConflictRev = e.inventory.Revision()
		if !e.waitingConflictLog {
			e.waitingConflictLog = true
			candidate, candidateFound := e.inventory.FindID(e.waitingID)
			atPick, pickFound := e.inventory.FindAt(e.waitingPickRoom, e.waitingPickX, e.waitingPickY)
			atDrop, dropFound := e.inventory.FindAt(gsitem.RoomEquip, e.waitingSlot, 0)
			e.log.Error("EQUIP_RECONCILE_CONFLICT",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"replaces_item_id", e.waitingDropID,
				"candidate_found", candidateFound,
				"candidate_room", candidate.Room,
				"candidate_x", candidate.X,
				"candidate_y", candidate.Y,
				"pick_found", pickFound,
				"pick_item_id", atPick.ID,
				"drop_found", dropFound,
				"drop_item_id", atDrop.ID)
		}
		return false
	}
	if !e.waitingTransactionConfirmed() {
		e.waitingConflictRev = e.inventory.Revision()
		if !e.waitingConflictLog {
			e.waitingConflictLog = true
			e.log.Error("EQUIP_RECONCILE_CONFLICT",
				"item_id", e.waitingID,
				"slot", gsitem.SlotName(e.waitingSlot),
				"reason", "postcondition_not_met")
		}
		return false
	}
	reason := "already_confirmed"
	if reconciled == gsitem.SwitchApplied {
		reason = "receipt_reconciled"
	}
	e.waitingConfirmed = true
	e.waitingConfirmation = reason
	e.log.Event("EQUIP_POSTCONDITION_READY",
		"item_id", e.waitingID,
		"slot", gsitem.SlotName(e.waitingSlot),
		"confirmation", reason,
		"terminal_pending", true)
	return true
}

func (e *Equipper) fenceWaiting(reason string, postconditionCanRecover bool) {
	if e == nil || e.waitingID == 0 {
		return
	}
	if e.reconcileFence == nil {
		e.reconcileFence = make(map[uint8]equipReconcileFence)
	}
	if existing, ok := e.reconcileFence[e.waitingSlot]; ok && !existing.postconditionCanRecover {
		return
	}
	e.reconcileFence[e.waitingSlot] = equipReconcileFence{
		reason:                  reason,
		postconditionCanRecover: postconditionCanRecover,
		itemID:                  e.waitingID,
		dropID:                  e.waitingDropID,
		pickRoom:                e.waitingPickRoom,
		pickX:                   e.waitingPickX,
		pickY:                   e.waitingPickY,
		sendRevision:            e.waitingRevision,
		conflictRev:             e.waitingConflictRev,
		blockedRev:              e.inventory.Revision(),
	}
}

func (e *Equipper) markWaitingProtocolConflict(reason string) {
	if e == nil || !e.waiting {
		return
	}
	e.waitingReceiptConflict = true
	if e.waitingConflictReason == "" {
		e.waitingConflictReason = reason
	}
	// Keep the arbiter and transaction open until packet 141 or session teardown,
	// but expose recovery immediately so no stale source coordinate can be retried.
	e.fenceWaiting(e.waitingConflictReason, false)
}

// finish đóng lại một lệnh mặc đang chờ.
func (e *Equipper) finish(now time.Time, success bool, reason string) {
	id := e.waitingID
	slot := e.waitingSlot
	dropID := e.waitingDropID
	if success && !e.waitingTransactionConfirmed() {
		e.fenceWaiting("postcondition_lost_after_switch_end", true)
		success = false
		reason = "postcondition_lost"
	}
	if success {
		e.equipped++
		e.log.Event("EQUIP_CONFIRMED",
			"item_id", id,
			"slot", gsitem.SlotName(slot),
			"replaces_item_id", dropID,
			"confirmation", reason)
		delete(e.failures, id)
		delete(e.retryAt, id)
		// Vừa đổi đồ xong thì ảnh chụp túi đã khác; rà lại ngay ở nhịp sau để
		// mặc nốt những ô còn lại thay vì đợi hết chu kỳ.
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	} else {
		e.rejected++
		e.failures[id]++
		retryDelay := e.retryDelay(reason, e.failures[id])
		e.retryAt[id] = now.Add(retryDelay)
		e.log.Event("EQUIP_REJECTED",
			"item_id", id,
			"slot", gsitem.SlotName(slot),
			"replaces_item_id", dropID,
			"reason", reason,
			"receipt_seen", e.waitingReceipt,
			"char_level", e.lastLevel,
			"retry_in", retryDelay)
		e.nextScan = now.Add(e.config.AutoEquipDelay)
	}
	e.clearWaiting()
	if e.arbiter != nil {
		e.arbiter.Release("equipper")
	}
}

func (e *Equipper) waitingTransactionConfirmed() bool {
	return e.inventory.EquipTransactionConfirmed(e.waitingID, e.waitingDropID,
		e.waitingPickRoom, e.waitingPickX, e.waitingPickY, e.waitingSlot)
}

func (e *Equipper) clearWaiting() {
	e.waiting = false
	e.waitingID = 0
	e.waitingDropID = 0
	e.waitingPickRoom = 0
	e.waitingPickX = 0
	e.waitingPickY = 0
	e.waitingSlot = 0
	e.waitingSent = time.Time{}
	e.waitingRevision = 0
	e.waitingReceipt = false
	e.waitingReceiptAt = time.Time{}
	e.waitingTerminalUntil = time.Time{}
	e.waitingReceiptConflict = false
	e.waitingConflictReason = ""
	e.waitingResult = gsitem.SwitchResult{}
	e.waitingConfirmed = false
	e.waitingConfirmation = ""
	e.waitingConflictRev = 0
	e.waitingConflictLog = false
}

// retryDelay phân biệt từ chối thật với lỗi vận chuyển tạm thời. bSuccess=0 có
// thể là điều kiện mặc nên rà lại theo chu kỳ; thiếu result/timeout thường do
// trạng thái khoá thao tác hoặc packet đến trễ, dùng backoff tăng dần để tự chữa
// mà không bắn lặp liên tục.
func (e *Equipper) retryDelay(reason string, failures int) time.Duration {
	if reason == "server_result" {
		return positiveDuration(e.config.AutoEquipInterval, time.Minute)
	}
	delay := positiveDuration(e.config.AutoEquipDelay, 500*time.Millisecond)
	for attempt := 1; attempt < failures && attempt < 6; attempt++ {
		delay *= 2
	}
	if ceiling := positiveDuration(e.config.AutoEquipInterval, time.Minute); delay > ceiling {
		return ceiling
	}
	return delay
}

func positiveDuration(value, fallback time.Duration) time.Duration {
	if value > 0 {
		return value
	}
	return fallback
}

// Stats trả về bộ đếm để in ra định kỳ.
func (e *Equipper) Stats() (equipped, rejected int) {
	if e == nil {
		return 0, 0
	}
	return e.equipped, e.rejected
}

// slotOrder là thứ tự xét các ô trang bị.
//
// Vũ khí để CUỐI CÙNG vì nó luôn có mốc cấp cao nhất trong một bộ: nếu món nào
// phải trượt thì để nó trượt sau cùng, đừng chặn những ô còn lại.
var slotOrder = [...]uint8{
	gsitem.SlotHorse,
	gsitem.SlotHead,
	gsitem.SlotBody,
	gsitem.SlotBelt,
	gsitem.SlotFoot,
	gsitem.SlotCuff,
	gsitem.SlotAmulet,
	gsitem.SlotRing,
	gsitem.SlotNecklace,
	gsitem.SlotPendant,
	gsitem.SlotMask,
	gsitem.SlotBook,
	gsitem.SlotZhen,
	gsitem.SlotSignet,
	gsitem.SlotMantle,
	gsitem.SlotChop,
	gsitem.SlotWeapon,
}

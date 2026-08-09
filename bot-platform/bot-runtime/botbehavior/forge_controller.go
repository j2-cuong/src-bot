package botbehavior

import (
	"errors"
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	forgeOwner                       = "forge"
	maxCrystalExchangeBatches        = 8
	minAutomaticCrystalExchangeLevel = 4
	maxTransferEnhance               = 16
)

// ForgeControllerConfig contains the independent replacement and crystal
// exchange switches. The GameServer revalidates every direct transfer.
type ForgeControllerConfig struct {
	Role string

	ActionTimeout time.Duration
	RetryDelay    time.Duration
}

// CrystalExchangeRequest is executed directly through AdminOperations, never
// through the item grant queue.
type CrystalExchangeRequest struct {
	FromLevel uint8
	ToLevel   uint8
	Bind      bool
	Batches   int
	SourceID  uint32
}

type targetedCrystalExchangeOperations interface {
	RequestCrystalExchangeFrom(role string, fromLevel, toLevel, bind, batches int,
		sourceID uint32, now time.Time) (string, error)
}

type crystalExchangeFlight struct {
	request      CrystalExchangeRequest
	requestID    string
	origin       string
	inputBefore  int
	outputBefore int
	receiptOK    bool
	deadline     time.Time
}

type forgeState uint8

const (
	forgeIdle forgeState = iota
	forgeSubmitEnhance
	forgeWaitEnhanceReceipt
	forgeWaitEnhanceSync
	forgeSwitchNew
	forgeWaitSwitch
	forgeSubmitTransfer
	forgeWaitTransferReceipt
	forgeWaitTransferSync
	forgeRollbackOld
	forgeWaitRollback
)

func (state forgeState) name() string {
	switch state {
	case forgeSubmitEnhance:
		return "submit_enhance"
	case forgeWaitEnhanceReceipt:
		return "wait_enhance_receipt"
	case forgeWaitEnhanceSync:
		return "wait_enhance_sync"
	case forgeSwitchNew:
		return "switch_new"
	case forgeWaitSwitch:
		return "wait_switch"
	case forgeSubmitTransfer:
		return "submit_transfer"
	case forgeWaitTransferReceipt:
		return "wait_transfer_receipt"
	case forgeWaitTransferSync:
		return "wait_transfer_sync"
	case forgeRollbackOld:
		return "rollback_old"
	case forgeWaitRollback:
		return "wait_rollback"
	default:
		return "idle"
	}
}

// ForgeController serializes matrix enhancement, equipment replacement, and
// standalone crystal exchange. Replacement equips the candidate first, then
// asks the internal GameServer bridge to transfer the old enhancement.
type ForgeController struct {
	config         ForgeControllerConfig
	log            *botlog.Logger
	send           Sender
	character      *gschar.Tracker
	inventory      *gsitem.Inventory
	operations     AdminOperations
	arbiter        *ItemOperationArbiter
	limiter        *OperationLimiter
	craftCatalog   *CraftCatalog
	world          *gsworld.World
	mover          *Mover
	stationSpots   map[int32][]mapdata.Point
	stationReady   bool
	stationErrorAt time.Time

	state      forgeState
	stateSince time.Time
	blockedBy  string

	slot            uint8
	oldID           uint32
	newID           uint32
	expectedEnhance uint8

	switchResultSeen bool
	switchResultOK   bool
	switchResult     gsitem.SwitchResult
	transferRequest  string
	rollbackReason   string

	pendingExchange *CrystalExchangeRequest
	pendingOrigin   string
	exchangeFlight  *crystalExchangeFlight
	exchangeRetryAt time.Time
	skippedUntil    map[uint32]time.Time
	qualityRejected map[uint32]struct{}
	blockedUntil    time.Time

	enhancePlan            equipmentEnhancePlan
	enhanceRequest         string
	enhanceRetryAt         time.Time
	enhanceSuppressed      []equipmentEnhanceInventoryKey
	enhanceSuppressedUntil time.Time
}

func (c *ForgeController) SetCraftCatalog(catalog *CraftCatalog) {
	if c != nil {
		c.craftCatalog = catalog
	}
}

func NewForgeController(config ForgeControllerConfig, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory, operations AdminOperations,
	arbiter *ItemOperationArbiter, limiter *OperationLimiter, world *gsworld.World,
	mover *Mover, stationSpots map[int32][]mapdata.Point) *ForgeController {

	if config.ActionTimeout <= 0 {
		config.ActionTimeout = 30 * time.Second
	}
	if config.RetryDelay <= 0 {
		config.RetryDelay = 5 * time.Minute
	}
	return &ForgeController{
		config:          config,
		log:             log,
		send:            send,
		character:       character,
		inventory:       inventory,
		operations:      operations,
		arbiter:         arbiter,
		limiter:         limiter,
		world:           world,
		mover:           mover,
		stationSpots:    stationSpots,
		skippedUntil:    make(map[uint32]time.Time),
		qualityRejected: make(map[uint32]struct{}),
	}
}

// Active reports whether the controller owns an item workflow.
func (c *ForgeController) Active() bool {
	if c == nil {
		return false
	}
	pendingOwned := c.pendingExchange != nil && c.arbiter != nil && c.arbiter.OwnedBy(forgeOwner)
	return c.state != forgeIdle || c.exchangeFlight != nil || pendingOwned
}

func (c *ForgeController) Blocked() (string, bool) {
	if c == nil || c.blockedBy == "" {
		return "", false
	}
	return c.blockedBy, true
}

func (c *ForgeController) EnsureStation(now time.Time) (bool, error) {
	if c == nil {
		return false, errors.New("forge controller is nil")
	}
	ready, err := ensureNearNPCStation(c.world, c.mover, c.stationSpots,
		forgeMasterTemplateID, now, "at_forge_master")
	if err != nil {
		c.stationReady = false
		if c.stationErrorAt.IsZero() || now.Sub(c.stationErrorAt) >= 30*time.Second {
			c.stationErrorAt = now
			c.logError("FORGE_STATION_UNAVAILABLE", "error", err)
		}
		return false, err
	}
	if !ready {
		c.stationReady = false
		return false, nil
	}
	if !c.stationReady {
		c.stationReady = true
		c.stationErrorAt = time.Time{}
		c.logEvent("FORGE_STATION_READY", "template", forgeMasterTemplateID)
	}
	return true, nil
}

// QueueCrystalExchange schedules one adjacent-level exchange.
func (c *ForgeController) QueueCrystalExchange(request CrystalExchangeRequest) error {
	if c == nil {
		return errors.New("forge controller is nil")
	}
	if c.state != forgeIdle || c.pendingExchange != nil || c.exchangeFlight != nil {
		return errors.New("forge controller is already active")
	}
	if request.Batches < 1 || request.Batches > maxCrystalExchangeBatches {
		return fmt.Errorf("crystal exchange batches must be in 1..%d", maxCrystalExchangeBatches)
	}
	if request.ToLevel == request.FromLevel+1 {
		if _, err := gsenhance.UpgradeIntent(request.FromLevel); err != nil {
			return err
		}
	} else if request.FromLevel == request.ToLevel+1 {
		if _, err := gsenhance.DowngradeIntent(request.FromLevel); err != nil {
			return err
		}
	} else {
		return gsenhance.ErrInvalidExchangeLevel
	}
	copy := request
	c.pendingExchange = &copy
	c.pendingOrigin = "queued"
	return nil
}

// Handle records authoritative equipment-switch results. Direct enhancement
// uses the admin receipt plus inventory sync and has no native result packet.
func (c *ForgeController) Handle(packet gsprotocol.Packet, _ time.Time) bool {
	if c == nil {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		if c.state != forgeWaitSwitch && c.state != forgeWaitRollback {
			return false
		}
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			return false
		}
		c.switchResultSeen = true
		c.switchResultOK = result.Success
		c.switchResult = result
		return true
	case gsitem.ProtocolSwitchEnd:
		// Server luôn gửi gói "đã xử lý xong" này sau mỗi gói 85, kể cả khi
		// thất bại. Hai nhánh thoát sớm của c2sSwitchItem (ForbitTrade /
		// IsDupedItem) chỉ gửi 141 mà KHÔNG gửi 126, nên nhận 141 mà chưa thấy
		// 126 nghĩa là lệnh đã trượt.
		if (c.state == forgeWaitSwitch || c.state == forgeWaitRollback) && !c.switchResultSeen {
			c.switchResultSeen = true
			c.switchResultOK = false
			return true
		}
		return false
	}
	return false
}

// Tick advances at most one packet or internal admin request.
func (c *ForgeController) Tick(now time.Time) {
	if c == nil || now.IsZero() || c.inventory == nil || c.arbiter == nil {
		return
	}
	if c.blockedBy != "" && !now.Before(c.blockedUntil) {
		c.blockedBy = ""
		c.blockedUntil = time.Time{}
	}
	if c.exchangeFlight == nil && c.state == forgeIdle {
		ready, err := c.EnsureStation(now)
		if err != nil || !ready {
			return
		}
	}
	if c.exchangeFlight != nil {
		c.waitExchange(now)
		return
	}
	if c.state == forgeIdle {
		if c.pendingExchange != nil {
			c.tickExchange(now)
			return
		}
		if c.startReplacement(now) {
			c.tickActive(now)
			return
		}
		if c.startEnhance(now) {
			c.tickActive(now)
			return
		}
		if action, ok := c.nextEnhancementAction(c.inventory.Snapshot(), now); ok &&
			action.kind == enhancementActionExchange {
			request := action.exchange
			c.pendingExchange = &request
			c.pendingOrigin = "enhance_matrix"
			c.tickExchange(now)
		}
		return
	}
	c.tickActive(now)
}

func (c *ForgeController) CanStart(now time.Time) bool {
	if c == nil || c.inventory == nil || c.character == nil || c.Active() {
		return c != nil && c.Active()
	}
	state := c.character.State()
	if state.HasLevel {
		if _, _, _, ok := c.findReplacement(now, state); ok {
			return true
		}
	}
	_, ok := c.nextEnhancementAction(c.inventory.Snapshot(), now)
	return ok
}

func (c *ForgeController) tickActive(now time.Time) {
	switch c.state {
	case forgeSubmitEnhance:
		c.submitEnhance(now)
	case forgeWaitEnhanceReceipt:
		c.waitEnhanceReceipt(now)
	case forgeWaitEnhanceSync:
		c.waitEnhanceSync(now)
	case forgeSwitchNew:
		c.sendSwitchNew(now)
	case forgeWaitSwitch:
		c.waitSwitch(now)
	case forgeSubmitTransfer:
		c.submitTransfer(now)
	case forgeWaitTransferReceipt:
		c.waitTransferReceipt(now)
	case forgeWaitTransferSync:
		c.waitTransferSync(now)
	case forgeRollbackOld:
		c.sendRollbackOld(now)
	case forgeWaitRollback:
		c.waitRollback(now)
	}
}

func (c *ForgeController) tickExchange(now time.Time) {
	if c.pendingExchange == nil {
		return
	}
	if c.operations == nil {
		c.logError("FORGE_EXCHANGE_FAIL", "error", "admin operations unavailable")
		c.pendingExchange = nil
		c.pendingOrigin = ""
		c.exchangeRetryAt = now.Add(c.config.RetryDelay)
		if c.state != forgeIdle {
			c.block(now, "crystal_exchange_admin_unavailable")
		}
		return
	}
	if !c.arbiter.Acquire(forgeOwner, now) || !c.allow(now) {
		return
	}
	request := *c.pendingExchange
	origin := c.pendingOrigin
	if origin == "" {
		origin = "queued"
	}
	c.submitExchange(request, origin, now)
}

func (c *ForgeController) submitExchange(request CrystalExchangeRequest, origin string, now time.Time) {
	snapshot := c.inventory.Snapshot()
	inputBefore := crystalBoundCount(snapshot, request.FromLevel, request.Bind)
	outputBefore := crystalBoundCount(snapshot, request.ToLevel, request.Bind)
	bind := 0
	if request.Bind {
		bind = 1
	}
	var requestID string
	var err error
	if request.SourceID != 0 {
		targeted, ok := c.operations.(targetedCrystalExchangeOperations)
		if !ok {
			c.failExchange(now, "targeted_crystal_exchange_unavailable")
			return
		}
		requestID, err = targeted.RequestCrystalExchangeFrom(c.config.Role,
			int(request.FromLevel), int(request.ToLevel), bind, request.Batches,
			request.SourceID, now)
	} else {
		requestID, err = c.operations.RequestCrystalExchange(c.config.Role,
			int(request.FromLevel), int(request.ToLevel), bind, request.Batches, now)
	}
	if err != nil {
		c.logError("FORGE_EXCHANGE_FAIL", "error", err)
		c.pendingExchange = nil
		c.pendingOrigin = ""
		c.exchangeRetryAt = now.Add(c.config.RetryDelay)
		c.arbiter.Release(forgeOwner)
		return
	}
	c.logEvent("FORGE_EXCHANGE_REQUESTED", "request_id", requestID,
		"from", request.FromLevel, "to", request.ToLevel, "bind", bind,
		"batches", request.Batches, "source_id", request.SourceID, "origin", origin)
	c.exchangeFlight = &crystalExchangeFlight{
		request: request, requestID: requestID, origin: origin,
		inputBefore: inputBefore, outputBefore: outputBefore,
		deadline: now.Add(c.config.ActionTimeout),
	}
	c.pendingExchange = nil
	c.pendingOrigin = ""
}

func (c *ForgeController) waitExchange(now time.Time) {
	flight := c.exchangeFlight
	if flight == nil {
		return
	}
	status, detail, receiptFound := c.operations.OperationStatus(flight.requestID)
	if receiptFound && status != "OK" {
		c.failExchange(now, "crystal_exchange_rejected: "+detail)
		return
	}

	request := flight.request
	inputPerBatch, outputPerBatch := exchangeBatchCounts(request)
	snapshot := c.inventory.Snapshot()
	inputNow := crystalBoundCount(snapshot, request.FromLevel, request.Bind)
	outputNow := crystalBoundCount(snapshot, request.ToLevel, request.Bind)
	inputSynced := inputNow <= flight.inputBefore-inputPerBatch*request.Batches
	outputSynced := outputNow >= flight.outputBefore+outputPerBatch*request.Batches
	if inputSynced && outputSynced {
		c.logEvent("FORGE_EXCHANGE_OK", "request_id", flight.requestID,
			"from", request.FromLevel, "to", request.ToLevel, "batches", request.Batches,
			"origin", flight.origin, "receipt_found", receiptFound)
		c.exchangeFlight = nil
		c.exchangeRetryAt = now
		c.arbiter.Release(forgeOwner)
		return
	}
	if !flight.receiptOK {
		if !receiptFound {
			if !flight.deadline.IsZero() && !now.Before(flight.deadline) {
				c.failExchange(now, "crystal_exchange_receipt_timeout")
			}
			return
		}
		flight.receiptOK = true
		flight.deadline = now.Add(c.config.ActionTimeout)
	}
	if !flight.deadline.IsZero() && !now.Before(flight.deadline) {
		c.failExchange(now, "crystal_exchange_inventory_timeout")
	}
}

func (c *ForgeController) failExchange(now time.Time, reason string) {
	origin := ""
	requestID := ""
	if c.exchangeFlight != nil {
		origin = c.exchangeFlight.origin
		requestID = c.exchangeFlight.requestID
	}
	c.logError("FORGE_EXCHANGE_ABORT", "reason", reason, "request_id", requestID, "origin", origin)
	c.exchangeFlight = nil
	c.pendingExchange = nil
	c.pendingOrigin = ""
	c.exchangeRetryAt = now.Add(c.config.RetryDelay)
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) startReplacement(now time.Time) bool {
	if c.character == nil {
		return false
	}
	state := c.character.State()
	if !state.HasLevel {
		return false
	}
	oldItem, newItem, slot, ok := c.findReplacement(now, state)
	if !ok {
		return false
	}
	needsTransfer := newItem.Enhance < oldItem.Enhance
	if needsTransfer {
		if oldItem.Enhance == 0 || oldItem.Enhance > maxTransferEnhance {
			c.skip(newItem.ID, now, "enhance_transfer_level_unsupported")
			return false
		}
		// Both matrix enhancement and direct transfer are always registered;
		// availability is decided by the live inventory/receipt path below.
		if c.operations == nil {
			c.skip(newItem.ID, now, "forge_admin_unavailable")
			return false
		}
	}
	if !c.arbiter.Acquire(forgeOwner, now) {
		return false
	}
	c.slot = slot
	c.oldID = oldItem.ID
	c.newID = newItem.ID
	c.expectedEnhance = oldItem.Enhance
	c.setState(forgeSwitchNew, now)
	c.logEvent("FORGE_REPLACEMENT_START", "slot", gsitem.SlotName(slot),
		"old_id", oldItem.ID, "new_id", newItem.ID, "old_enhance", oldItem.Enhance,
		"new_enhance", newItem.Enhance, "direct_transfer", needsTransfer)
	return true
}

func (c *ForgeController) findReplacement(now time.Time, state gschar.State) (gsitem.Item, gsitem.Item, uint8, bool) {
	who := characterFor(state)
	worn := make(map[uint8]candidate)
	best := make(map[uint8]candidate)
	snapshot := c.inventory.Snapshot()
	c.pruneReplacementState(snapshot, now)
	for _, item := range snapshot {
		if !gsitem.IsEquipGenre(item.Template.Genre) || !item.HasSyncFields(gsitem.SyncEquipmentFields) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		if gsitem.IsBagRoom(item.Room) {
			if !exactWeaponAllowed(item, who) {
				continue
			}
			if allowed, reason := craftedEquipmentAllowed(item, c.craftCatalog); !allowed {
				if _, logged := c.qualityRejected[item.ID]; !logged {
					c.qualityRejected[item.ID] = struct{}{}
					c.logEvent("FORGE_REPLACEMENT_SKIPPED", "item_id", item.ID,
						"reason", reason)
				}
				continue
			}
		}
		entry := scoreCandidate(item, who)
		if item.Room == gsitem.RoomEquip {
			worn[item.X] = entry
			continue
		}
		if !gsitem.IsBagRoom(item.Room) || !entry.usable() {
			continue
		}
		if until := c.skippedUntil[item.ID]; now.Before(until) {
			continue
		}
		if current, exists := best[slot]; !exists || entry.better(current) {
			best[slot] = entry
		}
	}
	for _, slot := range slotOrder {
		oldEntry, occupied := worn[slot]
		newEntry, found := best[slot]
		if !occupied || !found || !newEntry.known || !newEntry.better(oldEntry) {
			continue
		}
		return oldEntry.item, newEntry.item, slot, true
	}
	return gsitem.Item{}, gsitem.Item{}, 0, false
}

func (c *ForgeController) pruneReplacementState(snapshot []gsitem.Item, now time.Time) {
	for itemID, until := range c.skippedUntil {
		if !now.Before(until) {
			delete(c.skippedUntil, itemID)
		}
	}
	if len(c.qualityRejected) == 0 {
		return
	}
	present := make(map[uint32]struct{}, len(snapshot))
	for _, item := range snapshot {
		present[item.ID] = struct{}{}
	}
	for itemID := range c.qualityRejected {
		if _, exists := present[itemID]; !exists {
			delete(c.qualityRejected, itemID)
		}
	}
}

func (c *ForgeController) sendSwitchNew(now time.Time) {
	item, ok := c.inventory.FindID(c.newID)
	if !ok || !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncEquipmentFields) {
		c.block(now, "new_item_not_in_bag")
		return
	}
	if !c.allow(now) {
		return
	}
	if c.send == nil {
		c.block(now, "sender_unavailable")
		return
	}
	if err := c.send.Send(gsitem.BuildEquip(item.Room, item.X, item.Y, c.slot)); err != nil {
		if SendThrottled(err) {
			return
		}
		c.block(now, "switch_send_failed: "+err.Error())
		return
	}
	c.switchResultSeen = false
	c.switchResultOK = false
	c.setState(forgeWaitSwitch, now)
}

func (c *ForgeController) waitSwitch(now time.Time) {
	newItem, newOK := c.inventory.FindID(c.newID)
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	if newOK && newItem.HasSyncFields(gsitem.SyncEquipmentFields) &&
		newItem.Room == gsitem.RoomEquip && newItem.X == c.slot && oldOK &&
		oldItem.HasSyncFields(gsitem.SyncEquipmentFields) && gsitem.IsBagRoom(oldItem.Room) {
		if newItem.Enhance >= c.expectedEnhance {
			c.complete("FORGE_REPLACEMENT_OK")
			return
		}
		c.setState(forgeSubmitTransfer, now)
		return
	}
	// Server không gửi s2c_syncitem sau lệnh mặc đồ: túi chỉ thay đổi qua gói
	// kết quả 126 (mang vị trí pick/drop). Nhận 126 thành công là đủ để xác
	// nhận lệnh, áp dụng cục bộ rồi đi tiếp thay vì chờ một gói không bao giờ tới.
	if c.switchResultSeen && c.switchResultOK {
		if !c.applySwitchLocal(now) {
			return
		}
		newItem, newOK = c.inventory.FindID(c.newID)
		oldItem, oldOK = c.inventory.FindID(c.oldID)
		if !newOK || !newItem.HasSyncFields(gsitem.SyncEquipmentFields) ||
			newItem.Room != gsitem.RoomEquip || newItem.X != c.slot || !oldOK ||
			!oldItem.HasSyncFields(gsitem.SyncEquipmentFields) ||
			!gsitem.IsBagRoom(oldItem.Room) {
			c.block(now, "switch_inventory_changed")
			return
		}
		if newItem.Enhance >= c.expectedEnhance {
			c.complete("FORGE_REPLACEMENT_OK")
			return
		}
		c.setState(forgeSubmitTransfer, now)
		return
	}
	if c.switchResultSeen && !c.switchResultOK {
		c.abort(now, "switch_rejected")
		return
	}
	if c.expired(now) {
		c.block(now, "switch_sync_timeout")
	}
}

// applySwitchLocal áp dụng kết quả gói 126 vào túi cục bộ. Trả về false khi
// kết quả không khớp kỳ vọng (pick phải là đồ trong túi, drop phải là ô trang
// bị) hoặc khi item tại hai ô không phải cặp đang xử lý.
func (c *ForgeController) applySwitchLocal(now time.Time) bool {
	result := c.switchResult
	if !gsitem.IsBagRoom(result.PickRoom) || result.DropRoom != gsitem.RoomEquip {
		c.logEvent("FORGE_SWITCH_UNEXPECTED_POSITIONS", "pick_room", result.PickRoom,
			"pick_x", result.PickX, "pick_y", result.PickY, "drop_room", result.DropRoom,
			"drop_x", result.DropX, "drop_y", result.DropY)
		c.block(now, "switch_inventory_changed")
		return false
	}
	expectedPick := c.newID
	expectedDrop := c.oldID
	if c.state == forgeWaitRollback {
		expectedPick = c.oldID
		expectedDrop = c.newID
	}
	pickItem, pickOK := c.inventory.FindAt(result.PickRoom, result.PickX, result.PickY)
	dropItem, dropOK := c.inventory.FindAt(result.DropRoom, result.DropX, result.DropY)
	if !pickOK || pickItem.ID != expectedPick || !dropOK || dropItem.ID != expectedDrop {
		c.logEvent("FORGE_SWITCH_INVENTORY_MISMATCH", "pick_item", pickItem.ID,
			"drop_item", dropItem.ID, "expected_pick", expectedPick, "expected_drop", expectedDrop)
		c.block(now, "switch_inventory_changed")
		return false
	}
	fromPick, fromDrop := c.inventory.ApplySwitch(result, expectedPick, expectedDrop)
	if fromPick == 0 || fromDrop == 0 {
		c.block(now, "switch_inventory_changed")
		return false
	}
	return true
}

func (c *ForgeController) submitTransfer(now time.Time) {
	if c.operations == nil {
		c.block(now, "enhance_transfer_admin_unavailable")
		return
	}
	newItem, newOK := c.inventory.FindID(c.newID)
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	if !newOK || !newItem.HasSyncFields(gsitem.SyncEquipmentFields) ||
		newItem.Room != gsitem.RoomEquip || newItem.X != c.slot || !oldOK ||
		!oldItem.HasSyncFields(gsitem.SyncEquipmentFields) || !gsitem.IsBagRoom(oldItem.Room) {
		c.block(now, "enhance_transfer_inventory_changed")
		return
	}
	if oldItem.Enhance != c.expectedEnhance || newItem.Enhance >= c.expectedEnhance {
		c.block(now, "enhance_transfer_level_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	requestID, err := c.operations.RequestEnhanceTransferDirect(c.config.Role,
		c.oldID, c.newID, c.expectedEnhance, now)
	if err != nil {
		c.block(now, "enhance_transfer_request_failed: "+err.Error())
		return
	}
	c.transferRequest = requestID
	c.logEvent("FORGE_TRANSFER_REQUESTED", "request_id", requestID,
		"old_id", c.oldID, "new_id", c.newID, "expected_enhance", c.expectedEnhance)
	c.setState(forgeWaitTransferReceipt, now)
}

func (c *ForgeController) waitTransferReceipt(now time.Time) {
	status, detail, found := c.operations.OperationStatus(c.transferRequest)
	if !found {
		newItem, newOK := c.inventory.FindID(c.newID)
		_, oldExists := c.inventory.FindID(c.oldID)
		if newOK && newItem.HasSyncFields(gsitem.SyncEquipmentFields) &&
			newItem.Room == gsitem.RoomEquip && newItem.X == c.slot &&
			!oldExists && newItem.Enhance == c.expectedEnhance {
			c.logEvent("FORGE_TRANSFER_RECONCILED", "request_id", c.transferRequest,
				"reason", "authoritative_inventory_without_receipt")
			c.complete("FORGE_TRANSFER_OK")
			return
		}
		// Keep the lane while the GS queue normally owns the request, but fail
		// boundedly if the receipt channel disappears instead of deadlocking all
		// later item workflows.
		if c.expired(now) {
			c.block(now, "enhance_transfer_receipt_timeout")
		}
		return
	}
	if status != "OK" {
		reason := "enhance_transfer_rejected: " + detail
		oldItem, oldExists := c.inventory.FindID(c.oldID)
		if oldExists && gsitem.IsBagRoom(oldItem.Room) {
			c.rollbackReason = reason
			c.setState(forgeRollbackOld, now)
			return
		}
		c.block(now, reason)
		return
	}
	c.logEvent("FORGE_TRANSFER_RECEIPT_OK", "request_id", c.transferRequest, "detail", detail)
	c.setState(forgeWaitTransferSync, now)
}

func (c *ForgeController) waitTransferSync(now time.Time) {
	newItem, newOK := c.inventory.FindID(c.newID)
	_, oldExists := c.inventory.FindID(c.oldID)
	if newOK && newItem.HasSyncFields(gsitem.SyncEquipmentFields) &&
		newItem.Room == gsitem.RoomEquip && newItem.X == c.slot &&
		!oldExists && newItem.Enhance == c.expectedEnhance {
		c.complete("FORGE_TRANSFER_OK")
		return
	}
	if newOK && newItem.HasSyncFields(gsitem.SyncEquipmentFields) && newItem.Enhance > c.expectedEnhance {
		c.block(now, "enhance_transfer_exceeded_expected_level")
		return
	}
	if c.expired(now) {
		c.block(now, "enhance_transfer_inventory_timeout")
	}
}

func (c *ForgeController) sendRollbackOld(now time.Time) {
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	newItem, newOK := c.inventory.FindID(c.newID)
	if !oldOK || !gsitem.IsBagRoom(oldItem.Room) || !newOK ||
		newItem.Room != gsitem.RoomEquip || newItem.X != c.slot {
		c.block(now, c.rollbackReason+": rollback_inventory_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	if c.send == nil {
		c.block(now, c.rollbackReason+": rollback_sender_unavailable")
		return
	}
	if err := c.send.Send(gsitem.BuildEquip(oldItem.Room, oldItem.X, oldItem.Y, c.slot)); err != nil {
		if SendThrottled(err) {
			return
		}
		c.block(now, c.rollbackReason+": rollback_send_failed: "+err.Error())
		return
	}
	c.switchResultSeen = false
	c.switchResultOK = false
	c.setState(forgeWaitRollback, now)
}

func (c *ForgeController) waitRollback(now time.Time) {
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	newItem, newOK := c.inventory.FindID(c.newID)
	if oldOK && oldItem.Room == gsitem.RoomEquip && oldItem.X == c.slot &&
		newOK && gsitem.IsBagRoom(newItem.Room) {
		c.logEvent("FORGE_TRANSFER_ROLLBACK_OK", "old_id", c.oldID, "new_id", c.newID)
		c.block(now, c.rollbackReason)
		return
	}
	// Cùng nguyên tắc waitSwitch: server không gửi syncitem sau lệnh mặc đồ,
	// kết quả 126 thành công là tín hiệu hoàn tất.
	if c.switchResultSeen && c.switchResultOK {
		if !c.applySwitchLocal(now) {
			return
		}
		oldItem, oldOK = c.inventory.FindID(c.oldID)
		newItem, newOK = c.inventory.FindID(c.newID)
		if !oldOK || oldItem.Room != gsitem.RoomEquip || oldItem.X != c.slot ||
			!newOK || !gsitem.IsBagRoom(newItem.Room) {
			c.block(now, c.rollbackReason+": rollback_inventory_changed")
			return
		}
		c.logEvent("FORGE_TRANSFER_ROLLBACK_OK", "old_id", c.oldID, "new_id", c.newID)
		c.block(now, c.rollbackReason)
		return
	}
	if c.switchResultSeen && !c.switchResultOK {
		c.block(now, c.rollbackReason+": rollback_rejected")
		return
	}
	if c.expired(now) {
		c.block(now, c.rollbackReason+": rollback_sync_timeout")
	}
}

func (c *ForgeController) complete(event string) {
	c.logEvent(event, "slot", gsitem.SlotName(c.slot), "new_id", c.newID)
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) abort(now time.Time, reason string) {
	if c.newID != 0 {
		c.skippedUntil[c.newID] = now.Add(c.config.RetryDelay)
	}
	c.logError("FORGE_ABORT", "reason", reason)
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) block(now time.Time, reason string) {
	oldID := c.oldID
	newID := c.newID
	if newID != 0 {
		c.skippedUntil[newID] = now.Add(c.config.RetryDelay)
	}
	c.logError("FORGE_BLOCKED", "reason", reason, "old_id", oldID, "new_id", newID,
		"retry_after", c.config.RetryDelay)
	c.reset()
	c.blockedBy = reason
	c.blockedUntil = now.Add(c.config.RetryDelay)
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) reset() {
	previous := c.state
	enteredAt := c.stateSince
	c.state = forgeIdle
	c.stateSince = time.Time{}
	c.blockedBy = ""
	c.blockedUntil = time.Time{}
	c.slot = 0
	c.oldID = 0
	c.newID = 0
	c.expectedEnhance = 0
	c.switchResultSeen = false
	c.switchResultOK = false
	c.switchResult = gsitem.SwitchResult{}
	c.transferRequest = ""
	c.rollbackReason = ""
	c.pendingExchange = nil
	c.pendingOrigin = ""
	c.exchangeFlight = nil
	c.enhancePlan = equipmentEnhancePlan{}
	c.enhanceRequest = ""
	logFSMTransition(c.log, "forge", previous.name(), forgeIdle.name(), "reset",
		time.Now(), enteredAt)
}

func (c *ForgeController) setState(state forgeState, now time.Time) {
	previous := c.state
	enteredAt := c.stateSince
	c.state = state
	c.stateSince = now
	logFSMTransition(c.log, "forge", previous.name(), state.name(), "advance",
		now, enteredAt,
		"slot", gsitem.SlotName(c.slot),
		"old_item", c.oldID,
		"new_item", c.newID,
		"transfer_request", c.transferRequest,
		"enhance_request", c.enhanceRequest)
}

func (c *ForgeController) expired(now time.Time) bool {
	return !c.stateSince.IsZero() && now.Sub(c.stateSince) >= c.config.ActionTimeout
}

func (c *ForgeController) allow(now time.Time) bool {
	return c.limiter == nil || c.limiter.Allow(now)
}

func (c *ForgeController) skip(itemID uint32, now time.Time, reason string) {
	c.skippedUntil[itemID] = now.Add(c.config.RetryDelay)
	c.logEvent("FORGE_REPLACEMENT_SKIPPED", "item_id", itemID, "reason", reason)
}

func (c *ForgeController) logEvent(event string, fields ...any) {
	if c.log != nil {
		c.log.Event(event, fields...)
	}
}

func (c *ForgeController) logError(event string, fields ...any) {
	if c.log != nil {
		c.log.Error(event, fields...)
	}
}

func isExchangeCrystal(item gsitem.Item, level uint8, bound bool) bool {
	return item.HasSyncFields(gsitem.SyncCraftFields) && gsitem.IsBagRoom(item.Room) &&
		gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level) &&
		item.Template.Level == level && item.Bound == bound
}

func crystalBoundCount(items []gsitem.Item, level uint8, bound bool) int {
	total := 0
	for _, item := range items {
		if isExchangeCrystal(item, level, bound) {
			total += int(item.Count)
		}
	}
	return total
}

func exchangeBatchCounts(request CrystalExchangeRequest) (input, output int) {
	if request.ToLevel == request.FromLevel+1 {
		return 3, 1
	}
	return 1, 3
}

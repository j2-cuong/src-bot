package botbehavior

import (
	"sort"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsrepair"
)

type repairWait uint8

const (
	repairWaitNone repairWait = iota
	repairWaitGrant
	repairWaitPrepare
	repairWaitCommit
	repairWaitDurability
)

const (
	repairDurabilityMax = 1000
	repairPacketTimeout = 15 * time.Second
	repairGrantTimeout  = 45 * time.Second
	repairRetryDelay    = 15 * time.Second
	repairSyncTimeout   = 45 * time.Second
)

type durabilityOverlay struct {
	originalMaxDurability uint16
	originalDurability    uint16
	maxDurability         uint16
	durability            uint16
}

type consumedOverlay struct {
	previousPoints int32
	recordedAt     time.Time
}

// RepairController repairs every tracked equipment item with durability loss.
// The GameServer quotes an exact Kim Te value for a concrete equipment ID only
// after every locally available residual stone has been tried.
type RepairController struct {
	log        *botlog.Logger
	send       Sender
	inventory  *gsitem.Inventory
	operations AdminOperations
	role       string
	arbiter    *ItemOperationArbiter
	limiter    *OperationLimiter
	acquired   bool
	active     bool

	waiting       repairWait
	waitSince     time.Time
	pendingID     string
	nextGrantTry  time.Time
	equipmentID   uint32
	useItemID     uint32
	useItemPoints int32

	durability map[uint32]durabilityOverlay
	consumed   map[uint32]consumedOverlay
	rejected   map[uint64]struct{}
}

func NewRepairController(log *botlog.Logger, send Sender, inventory *gsitem.Inventory,
	operations AdminOperations, role string, arbiter *ItemOperationArbiter,
	limiter *OperationLimiter) *RepairController {
	return &RepairController{
		log:        log,
		send:       send,
		inventory:  inventory,
		operations: operations,
		role:       role,
		arbiter:    arbiter,
		limiter:    limiter,
		durability: make(map[uint32]durabilityOverlay),
		consumed:   make(map[uint32]consumedOverlay),
		rejected:   make(map[uint64]struct{}),
	}
}

func (r *RepairController) Active() bool {
	return r != nil && (r.active || r.waiting != repairWaitNone)
}

func (r *RepairController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if r == nil || !r.Active() {
		return false
	}
	switch packet.Protocol {
	case gsrepair.ProtocolPrepareItemRepair:
		if r.waiting != repairWaitPrepare {
			return false
		}
		prepare, ok := gsrepair.ParsePrepareItemRepair(packet.Payload)
		if !ok || prepare.UseItemID != r.useItemID {
			return false
		}
		r.waiting = repairWaitCommit
		r.waitSince = now
		r.event("REPAIR_PREPARED", "equipment", r.equipmentID, "kimte", r.useItemID)
		return true
	case gsrepair.ProtocolItemDurability:
		if r.waiting != repairWaitDurability {
			return false
		}
		change, ok := gsrepair.ParseDurabilityChange(packet.Payload)
		if !ok || change.ItemID != r.equipmentID {
			return false
		}
		if item, found := r.inventory.FindID(change.ItemID); found {
			r.durability[change.ItemID] = durabilityOverlay{
				originalMaxDurability: item.MaxDurability,
				originalDurability:    item.Durability,
				maxDurability:         change.MaxDurability,
				durability:            change.Durability,
			}
		}
		r.markConsumableUsed(r.useItemID, r.useItemPoints, now)
		r.clearRejectedEquipment(r.equipmentID)
		if change.MaxDurability >= repairDurabilityMax && change.Durability >= change.MaxDurability {
			r.event("REPAIR_OK", "equipment", change.ItemID, "durability", change.Durability,
				"max", change.MaxDurability)
		} else {
			r.event("REPAIR_INCOMPLETE", "equipment", change.ItemID, "durability", change.Durability,
				"max", change.MaxDurability)
		}
		r.clearItemWait()
		return true
	case gsitem.ProtocolUseResult:
		if (r.waiting != repairWaitPrepare && r.waiting != repairWaitCommit) || len(packet.Payload) < 6 ||
			gsprotocol.U32(packet.Payload, 1) != r.useItemID {
			return false
		}
		if packet.Payload[5] == 0 {
			r.event("REPAIR_USE_REJECTED", "kimte", r.useItemID)
			r.rejected[repairPairKey(r.equipmentID, r.useItemID)] = struct{}{}
			r.clearItemWait()
		}
		return true
	}
	return false
}

// Tick automatically discovers damaged equipment and advances one repair step.
func (r *RepairController) Tick(now time.Time) bool {
	if r == nil || r.send == nil || r.inventory == nil {
		return false
	}
	snapshot := r.inventory.Snapshot()
	r.reconcileOverlays(snapshot)
	damaged := r.damagedEquipment(snapshot)
	if len(damaged) == 0 && r.waiting == repairWaitNone {
		r.finish()
		return false
	}
	if itemID, heldFor, stale := r.staleConsumedOverlay(now); stale {
		if r.nextGrantTry.IsZero() || !now.Before(r.nextGrantTry) {
			r.event("REPAIR_KIMTE_INVENTORY_SYNC_STALE", "kimte", itemID,
				"held_seconds", int(heldFor.Seconds()), "retry_seconds", int(repairRetryDelay.Seconds()))
			r.nextGrantTry = now.Add(repairRetryDelay)
		}
		r.finish()
		return false
	}
	if r.waiting != repairWaitNone {
		r.active = true
		if !r.acquire(now) {
			return true
		}
		r.reconcileWait(snapshot, damaged, now)
		return true
	}
	equipment := damaged[0]
	useItem, available := r.selectKimTe(snapshot, equipment.ID)
	if !available && hasIncompleteKimTe(snapshot) {
		if r.nextGrantTry.IsZero() || !now.Before(r.nextGrantTry) {
			r.event("REPAIR_KIMTE_SYNC_INCOMPLETE", "equipment", equipment.ID,
				"retry_seconds", int(repairRetryDelay.Seconds()))
			r.nextGrantTry = now.Add(repairRetryDelay)
		}
		r.finish()
		return false
	}
	r.active = true
	if !r.acquire(now) {
		return true
	}
	if !available {
		// A successful repair may arrive before the Kim Te inventory sync. Do
		// not request another stone until the old item's GenInfo changes or it
		// disappears, otherwise 100 bots can all accumulate unnecessary stones.
		if len(r.consumed) != 0 {
			return true
		}
		if r.operations == nil {
			r.event("REPAIR_BLOCKED", "reason", "kimte_admin_unavailable",
				"equipment", equipment.ID)
			return true
		}
		if !r.nextGrantTry.IsZero() && now.Before(r.nextGrantTry) {
			return true
		}
		if !allowItemAction(r.limiter, now) {
			return true
		}
		requestID, err := r.operations.RequestKimTe(r.role, equipment.ID, now)
		if err != nil {
			r.error("REPAIR_KIMTE_REQUEST_FAIL", err, "equipment", equipment.ID)
			r.nextGrantTry = now.Add(repairRetryDelay)
			return true
		}
		r.equipmentID = equipment.ID
		r.pendingID = requestID
		r.waiting = repairWaitGrant
		r.waitSince = now
		r.event("REPAIR_KIMTE_REQUESTED", "equipment", equipment.ID, "request", requestID)
		return true
	}
	if !allowItemAction(r.limiter, now) {
		return true
	}
	if err := r.send.Send(gsrepair.BuildUseItem(useItem.Room, useItem.X, useItem.Y)); err != nil {
		r.error("REPAIR_USE_SEND_FAIL", err, "kimte", useItem.ID)
		return true
	}
	r.equipmentID = equipment.ID
	r.useItemID = useItem.ID
	r.useItemPoints = useItem.GenInfo[0]
	r.waiting = repairWaitPrepare
	r.waitSince = now
	r.event("REPAIR_USE_SENT", "equipment", equipment.ID, "kimte", useItem.ID,
		"level", useItem.Template.Level, "points", useItem.GenInfo[0])
	return true
}

func (r *RepairController) damagedEquipment(snapshot []gsitem.Item) []gsitem.Item {
	result := make([]gsitem.Item, 0)
	for _, item := range snapshot {
		if !gsitem.IsEquipGenre(item.Template.Genre) ||
			(item.Room != gsitem.RoomEquip && !gsitem.IsBagRoom(item.Room)) {
			continue
		}
		if overlay, exists := r.durability[item.ID]; exists {
			item.MaxDurability = overlay.maxDurability
			item.Durability = overlay.durability
		} else if !item.HasSyncFields(gsitem.SyncPacked) {
			continue
		}
		if item.Durability >= item.MaxDurability && item.MaxDurability >= repairDurabilityMax {
			continue
		}
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Room != result[j].Room {
			return result[i].Room < result[j].Room
		}
		if result[i].X != result[j].X {
			return result[i].X < result[j].X
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func (r *RepairController) selectKimTe(snapshot []gsitem.Item, equipmentID uint32) (gsitem.Item, bool) {
	result := make([]gsitem.Item, 0, 4)
	for _, item := range snapshot {
		if item.Template.Genre != 18 || item.Template.Detail != 1 || item.Template.Particular != 2 ||
			item.Template.Level < 1 || item.Template.Level > 4 || !gsitem.IsBagRoom(item.Room) ||
			!item.HasSyncFields(gsitem.SyncGenInfo) || item.GenInfo[0] <= 0 {
			continue
		}
		if _, pending := r.consumed[item.ID]; pending {
			continue
		}
		if _, rejected := r.rejected[repairPairKey(equipmentID, item.ID)]; rejected {
			continue
		}
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].GenInfo[0] != result[j].GenInfo[0] {
			return result[i].GenInfo[0] > result[j].GenInfo[0]
		}
		return result[i].ID < result[j].ID
	})
	if len(result) == 0 {
		return gsitem.Item{}, false
	}
	return result[0], true
}

func (r *RepairController) reconcileWait(snapshot, damaged []gsitem.Item, now time.Time) {
	switch r.waiting {
	case repairWaitGrant:
		if !containsEquipment(damaged, r.equipmentID) {
			r.clearItemWait()
			return
		}
		status, detail, found := r.operations.OperationStatus(r.pendingID)
		if found && status != "OK" {
			r.event("REPAIR_KIMTE_RESULT", "equipment", r.equipmentID, "request", r.pendingID,
				"status", status, "detail", detail)
			if strings.HasPrefix(detail, "kimte_residual_usable") {
				r.clearRejectedEquipment(r.equipmentID)
			}
			r.nextGrantTry = now.Add(repairRetryDelay)
			r.clearItemWait()
			return
		}
		if found {
			if _, available := r.selectKimTe(snapshot, r.equipmentID); available {
				r.event("REPAIR_KIMTE_RESULT", "equipment", r.equipmentID,
					"request", r.pendingID, "status", status, "detail", detail)
				r.nextGrantTry = time.Time{}
				r.clearItemWait()
				return
			}
			if now.Sub(r.waitSince) >= repairGrantTimeout {
				r.event("REPAIR_KIMTE_SYNC_TIMEOUT", "equipment", r.equipmentID,
					"request", r.pendingID)
				r.nextGrantTry = now.Add(repairRetryDelay)
				r.clearItemWait()
			}
			return
		}
		if now.Sub(r.waitSince) >= repairGrantTimeout {
			r.event("REPAIR_KIMTE_REQUEST_TIMEOUT", "equipment", r.equipmentID,
				"request", r.pendingID)
			r.nextGrantTry = now.Add(repairRetryDelay)
			r.clearItemWait()
		}
		return
	case repairWaitPrepare:
		if now.Sub(r.waitSince) >= repairPacketTimeout {
			r.rejected[repairPairKey(r.equipmentID, r.useItemID)] = struct{}{}
			r.event("REPAIR_PREPARE_TIMEOUT", "equipment", r.equipmentID, "kimte", r.useItemID)
			r.clearItemWait()
		}
		return
	case repairWaitCommit:
		if !allowItemAction(r.limiter, now) {
			return
		}
		if err := r.send.Send(gsrepair.BuildRepairItem(r.equipmentID, r.useItemID)); err != nil {
			r.error("REPAIR_SEND_FAIL", err, "equipment", r.equipmentID)
			r.clearItemWait()
			return
		}
		r.waiting = repairWaitDurability
		r.waitSince = now
		r.event("REPAIR_SENT", "equipment", r.equipmentID, "kimte", r.useItemID)
		return
	case repairWaitDurability:
		if now.Sub(r.waitSince) >= repairPacketTimeout {
			r.rejected[repairPairKey(r.equipmentID, r.useItemID)] = struct{}{}
			r.event("REPAIR_DURABILITY_TIMEOUT", "equipment", r.equipmentID,
				"kimte", r.useItemID, "points", r.useItemPoints)
			r.clearItemWait()
		}
		return
	}
}

func containsEquipment(damaged []gsitem.Item, equipmentID uint32) bool {
	for _, item := range damaged {
		if item.ID == equipmentID {
			return true
		}
	}
	return false
}

func (r *RepairController) reconcileOverlays(snapshot []gsitem.Item) {
	items := make(map[uint32]gsitem.Item, len(snapshot))
	for _, item := range snapshot {
		items[item.ID] = item
	}
	for id, overlay := range r.durability {
		item, exists := items[id]
		if !exists || item.HasSyncFields(gsitem.SyncPacked) &&
			(item.MaxDurability != overlay.originalMaxDurability ||
				item.Durability != overlay.originalDurability) {
			delete(r.durability, id)
		}
	}
	for id, overlay := range r.consumed {
		item, exists := items[id]
		if !exists || item.HasSyncFields(gsitem.SyncGenInfo) && item.GenInfo[0] != overlay.previousPoints {
			delete(r.consumed, id)
		}
	}
	if len(r.consumed) == 0 {
		r.nextGrantTry = time.Time{}
	}
}

func (r *RepairController) markConsumableUsed(id uint32, points int32, now time.Time) {
	if id != 0 {
		r.consumed[id] = consumedOverlay{previousPoints: points, recordedAt: now}
	}
}

func (r *RepairController) staleConsumedOverlay(now time.Time) (uint32, time.Duration, bool) {
	for id, overlay := range r.consumed {
		if overlay.recordedAt.IsZero() {
			continue
		}
		heldFor := now.Sub(overlay.recordedAt)
		if heldFor >= repairSyncTimeout {
			return id, heldFor, true
		}
	}
	return 0, 0, false
}

func hasIncompleteKimTe(snapshot []gsitem.Item) bool {
	for _, item := range snapshot {
		if item.Template.Genre == 18 && item.Template.Detail == 1 && item.Template.Particular == 2 &&
			item.Template.Level >= 1 && item.Template.Level <= 4 && gsitem.IsBagRoom(item.Room) &&
			!item.HasSyncFields(gsitem.SyncGenInfo) {
			return true
		}
	}
	return false
}

func repairPairKey(equipmentID, useItemID uint32) uint64 {
	return uint64(equipmentID)<<32 | uint64(useItemID)
}

func (r *RepairController) clearRejectedEquipment(equipmentID uint32) {
	for key := range r.rejected {
		if uint32(key>>32) == equipmentID {
			delete(r.rejected, key)
		}
	}
}

func (r *RepairController) clearItemWait() {
	r.waiting = repairWaitNone
	r.waitSince = time.Time{}
	r.pendingID = ""
	r.equipmentID = 0
	r.useItemID = 0
	r.useItemPoints = 0
}

func (r *RepairController) acquire(now time.Time) bool {
	if r.acquired || r.arbiter == nil {
		r.acquired = true
		return true
	}
	r.acquired = r.arbiter.Acquire("repair", now)
	return r.acquired
}

func (r *RepairController) finish() {
	r.active = false
	if r.acquired && r.arbiter != nil {
		r.arbiter.Release("repair")
	}
	r.acquired = false
}

func (r *RepairController) event(name string, fields ...any) {
	if r.log != nil {
		r.log.Event(name, fields...)
	}
}

func (r *RepairController) error(name string, err error, fields ...any) {
	if r.log == nil {
		return
	}
	fields = append(fields, "error", err)
	r.log.Error(name, fields...)
}

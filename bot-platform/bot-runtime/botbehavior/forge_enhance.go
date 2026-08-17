package botbehavior

import (
	"slices"
	"sort"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

const (
	minimumEnhanceFailureBackoff = 5 * time.Minute
	forgeEnhancementSliceLimit   = 3
	forgeEnhancementSliceYield   = 15 * time.Second
	normalEquipmentEnhanceTarget = 12
)

// enhanceBands is retained for the mandatory +8 rescue profile. After that
// gate, normal progression completes one priority item at a time to +12.
var enhanceBands = [...]uint8{3, 5, 8, 12, 14, 16}

const minimumCombatEnhanceTarget uint8 = 8

type equipmentEnhancePlan struct {
	equipmentID   uint32
	fromEnhance   uint8
	targetEnhance uint8
	crystalIDs    []uint32
	crystalLevels []uint8
	crystalAfter  map[uint32]uint16
}

type enhancementActionKind uint8

const (
	enhancementActionNone enhancementActionKind = iota
	enhancementActionApply
	enhancementActionExchange
)

type enhancementAction struct {
	kind     enhancementActionKind
	enhance  equipmentEnhancePlan
	exchange CrystalExchangeRequest
}

type equipmentEnhanceInventoryKey struct {
	id         uint32
	kind       uint8
	room       uint8
	genre      uint8
	detail     uint16
	particular uint16
	level      uint8
	count      uint16
	enhance    uint8
	bound      bool
	synced     gsitem.SyncFields
}

func planNextEquipmentEnhance(items []gsitem.Item) (equipmentEnhancePlan, bool) {
	action, ok := planNextEnhancementAction(items)
	if !ok || action.kind != enhancementActionApply {
		return equipmentEnhancePlan{}, false
	}
	return action.enhance, true
}

func (c *ForgeController) nextEnhancementAction(items []gsitem.Item, now time.Time) (enhancementAction, bool) {
	if c == nil || c.operations == nil || c.enhanceStateSuppressed(items, now) {
		return enhancementAction{}, false
	}
	if retryAt := c.enhancementWorkflowRetryAt(); !retryAt.IsZero() && now.Before(retryAt) {
		return enhancementAction{}, false
	}
	action, ok := planNextEnhancementAction(items)
	if !ok {
		return enhancementAction{}, false
	}
	return action, true
}

func (c *ForgeController) enhancementWorkflowRetryAt() time.Time {
	if c == nil {
		return time.Time{}
	}
	retryAt := c.enhanceRetryAt
	if c.exchangeRetryAt.After(retryAt) {
		retryAt = c.exchangeRetryAt
	}
	if c.enhanceYieldUntil.After(retryAt) {
		retryAt = c.enhanceYieldUntil
	}
	return retryAt
}

func (c *ForgeController) recordEnhancementMutation(now time.Time, operation string) {
	if c == nil {
		return
	}
	c.enhanceSliceMutations++
	if c.enhanceSliceMutations < forgeEnhancementSliceLimit {
		return
	}
	c.enhanceSliceMutations = 0
	c.enhanceYieldUntil = now.Add(forgeEnhancementSliceYield)
	c.logEvent("FORGE_ENHANCEMENT_SLICE_YIELD", "operation", operation,
		"yield_seconds", int(forgeEnhancementSliceYield.Seconds()))
}

// planNextEnhancementAction keeps crystal conversion and direct enhancement on
// the same item until that priority item reaches its target.
func planNextEnhancementAction(items []gsitem.Item) (enhancementAction, bool) {
	// The minimum combat profile is not allowed to compete with horses, masks,
	// books, or other optional equipment. Raise the exact ten combat slots to
	// +8 first; only then resume the wider enhancement bands.
	combat := orderedEnhanceEquipment(items, true)
	for _, band := range enhanceBands {
		if band > minimumCombatEnhanceTarget {
			break
		}
		if action, ok := planEnhancementWithinBand(items, combat, band); ok {
			return action, true
		}
	}
	if !minimumCombatEquipmentEnhanceReady(items) {
		return enhancementAction{}, false
	}

	// Sau profile cứu hộ +8, dồn tài nguyên hoàn thành từng món tới +12 theo
	// thứ tự cứng. Không chuyển sang món rẻ hơn khi món ưu tiên đang thiếu đá.
	ordered := orderedEnhanceEquipmentByPriority(items)
	return planPrioritizedEnhancement(items, ordered, normalEquipmentEnhanceTarget)
}

func minimumCombatEquipmentEnhanceReady(items []gsitem.Item) bool {
	ready := make(map[uint8]bool, len(primaryEquipmentSlots))
	counts := make(map[uint8]int, len(primaryEquipmentSlots))
	for _, item := range items {
		slot, valid := exactWornEquipmentSlot(item)
		if !valid || !isPrimaryEquipmentSlot(slot) {
			continue
		}
		counts[slot]++
		ready[slot] = item.Enhance >= minimumCombatEnhanceTarget
	}
	for _, slot := range primaryEquipmentSlots {
		if counts[slot] != 1 || !ready[slot] {
			return false
		}
	}
	return true
}

func planEnhancementWithinBand(items, ordered []gsitem.Item, band uint8) (enhancementAction, bool) {
	counts := countExchangeCrystals(items)
	totals := totalExchangeCrystals(counts)
	for _, equipment := range ordered {
		// Món đã chạm trần của lượt này phải dừng lại, kể cả vũ khí: nhường đá
		// cho những món còn dưới mốc thì cả bộ mới lên đều.
		if equipment.Enhance >= band {
			continue
		}
		target := equipment.Enhance + 1
		row, err := gsenhance.PlanDetail(equipment.Template.Detail, target)
		if err != nil {
			continue
		}
		if err := gsenhance.ValidateDetailServerConstraints(equipment.Template.Detail, target, row); err != nil {
			continue
		}

		if ids, levels, ready := selectCrystalRow(items, row); ready {
			crystalAfter, targetsReady := crystalConsumptionTargets(items, ids)
			if !targetsReady {
				continue
			}
			return enhancementAction{
				kind: enhancementActionApply,
				enhance: equipmentEnhancePlan{
					equipmentID: equipment.ID, fromEnhance: equipment.Enhance,
					targetEnhance: target, crystalIDs: ids, crystalLevels: levels,
					crystalAfter: crystalAfter,
				},
			}, true
		}

		needed := crystalRowCounts(row)
		if crystalRowReady(totals, needed) {
			continue
		}
		if crystalExchangeValue(totals) < crystalExchangeValue(needed) {
			continue
		}
		if request, ready := exchangeTowardMissingCrystal(counts, totals, needed); ready {
			return enhancementAction{kind: enhancementActionExchange, exchange: request}, true
		}
	}
	return enhancementAction{}, false
}

func planPrioritizedEnhancement(items, ordered []gsitem.Item, targetEnhance uint8) (enhancementAction, bool) {
	counts := countExchangeCrystals(items)
	totals := totalExchangeCrystals(counts)
	for _, equipment := range ordered {
		if equipment.Enhance >= targetEnhance {
			continue
		}
		target := equipment.Enhance + 1
		row, err := gsenhance.PlanDetail(equipment.Template.Detail, target)
		if err != nil {
			return enhancementAction{}, false
		}
		if err := gsenhance.ValidateDetailServerConstraints(equipment.Template.Detail, target, row); err != nil {
			return enhancementAction{}, false
		}
		if ids, levels, ready := selectCrystalRow(items, row); ready {
			crystalAfter, targetsReady := crystalConsumptionTargets(items, ids)
			if !targetsReady {
				return enhancementAction{}, false
			}
			return enhancementAction{
				kind: enhancementActionApply,
				enhance: equipmentEnhancePlan{
					equipmentID: equipment.ID, fromEnhance: equipment.Enhance,
					targetEnhance: target, crystalIDs: ids, crystalLevels: levels,
					crystalAfter: crystalAfter,
				},
			}, true
		}

		needed := crystalRowCounts(row)
		if !crystalRowReady(totals, needed) &&
			crystalExchangeValue(totals) >= crystalExchangeValue(needed) {
			if request, ready := exchangeTowardMissingCrystal(counts, totals, needed); ready {
				return enhancementAction{kind: enhancementActionExchange, exchange: request}, true
			}
		}
		return enhancementAction{}, false
	}
	return enhancementAction{}, false
}

func orderedEnhanceEquipmentByPriority(items []gsitem.Item) []gsitem.Item {
	result := orderedEnhanceEquipment(items, true)
	sort.Slice(result, func(i, j int) bool {
		leftClass, leftSlot := enhancementPriority(result[i])
		rightClass, rightSlot := enhancementPriority(result[j])
		if leftClass != rightClass {
			return leftClass < rightClass
		}
		if leftSlot != rightSlot {
			return leftSlot < rightSlot
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func orderedEnhanceEquipment(items []gsitem.Item, combatOnly bool) []gsitem.Item {
	result := make([]gsitem.Item, 0, len(items))
	if combatOnly {
		bySlot := make(map[uint8]gsitem.Item, len(primaryEquipmentSlots))
		ambiguous := make(map[uint8]bool)
		for _, item := range items {
			slot, valid := exactWornEquipmentSlot(item)
			if !valid || !isPrimaryEquipmentSlot(slot) ||
				!isEnhanceExchangeCandidate(item) || item.ID == 0 {
				continue
			}
			if ambiguous[slot] {
				continue
			}
			if _, duplicate := bySlot[slot]; duplicate {
				delete(bySlot, slot)
				ambiguous[slot] = true
				continue
			}
			bySlot[slot] = item
		}
		for _, slot := range primaryEquipmentSlots {
			if item, ok := bySlot[slot]; ok {
				result = append(result, item)
			}
		}
	} else {
		for _, item := range items {
			if isEnhanceExchangeCandidate(item) && item.ID != 0 {
				result = append(result, item)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Enhance != result[j].Enhance {
			return result[i].Enhance < result[j].Enhance
		}
		leftClass, leftSlot := enhancementPriority(result[i])
		rightClass, rightSlot := enhancementPriority(result[j])
		if leftClass != rightClass {
			return leftClass < rightClass
		}
		if leftSlot != rightSlot {
			return leftSlot < rightSlot
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func enhancementPriority(item gsitem.Item) (class int, slot int) {
	equipmentClass, ok := gsenhance.ClassifyDetail(item.Template.Detail)
	if !ok {
		return 3, int(item.X)
	}
	switch equipmentClass {
	case gsenhance.ClassWeapon:
		class = 0
	case gsenhance.ClassAccessory:
		class = 1
	case gsenhance.ClassArmor:
		class = 2
	default:
		class = 3
	}
	equipmentSlot := item.X
	if classifiedSlot, known := gsitem.EquipSlot(item.Template.Detail); known {
		equipmentSlot = classifiedSlot
	}
	slot = enhancementSlotPriority(equipmentSlot)
	return class, slot
}

func enhancementSlotPriority(slot uint8) int {
	order := [...]uint8{
		gsitem.SlotWeapon,
		gsitem.SlotAmulet, gsitem.SlotRing, gsitem.SlotNecklace, gsitem.SlotPendant,
		gsitem.SlotHead, gsitem.SlotBody, gsitem.SlotBelt, gsitem.SlotFoot, gsitem.SlotCuff,
	}
	for index, candidate := range order {
		if candidate == slot {
			return index
		}
	}
	return len(order) + int(slot)
}

func selectCrystalRow(items []gsitem.Item, row []gsenhance.CrystalStack) ([]uint32, []uint8, bool) {
	byLevel := make(map[uint8][]gsitem.Item, len(row))
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncCraftFields) ||
			item.ID == 0 || item.Count == 0 ||
			item.Template.Genre != gsenhance.CrystalGenre ||
			item.Template.Detail != gsenhance.CrystalDetail ||
			!gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
				item.Template.Particular, item.Template.Level) {
			continue
		}
		byLevel[item.Template.Level] = append(byLevel[item.Template.Level], item)
	}
	for level := range byLevel {
		sort.Slice(byLevel[level], func(i, j int) bool {
			return byLevel[level][i].ID < byLevel[level][j].ID
		})
	}

	var ids []uint32
	var levels []uint8
	used := make(map[uint32]int)
	for _, stack := range row {
		remaining := int(stack.Count)
		for _, item := range byLevel[stack.Level] {
			available := int(item.Count) - used[item.ID]
			if available <= 0 {
				continue
			}
			consume := min(remaining, available)
			for range consume {
				ids = append(ids, item.ID)
				levels = append(levels, stack.Level)
			}
			used[item.ID] += consume
			remaining -= consume
			if remaining == 0 {
				break
			}
		}
		if remaining != 0 {
			return nil, nil, false
		}
	}
	return ids, levels, true
}

func crystalConsumptionTargets(items []gsitem.Item, ids []uint32) (map[uint32]uint16, bool) {
	counts := make(map[uint32]uint16, len(items))
	for _, item := range items {
		counts[item.ID] = item.Count
	}
	requested := make(map[uint32]uint16, len(ids))
	for _, id := range ids {
		requested[id]++
		if id == 0 || requested[id] > counts[id] {
			return nil, false
		}
	}
	targets := make(map[uint32]uint16, len(requested))
	for id, consumed := range requested {
		targets[id] = counts[id] - consumed
	}
	return targets, true
}

func validateEquipmentEnhancePlan(items []gsitem.Item, plan equipmentEnhancePlan) bool {
	var equipment gsitem.Item
	equipmentFound := false
	crystals := make(map[uint32]gsitem.Item, len(plan.crystalIDs))
	for _, item := range items {
		if item.ID == plan.equipmentID {
			equipment = item
			equipmentFound = true
		}
		crystals[item.ID] = item
	}
	if !equipmentFound || !isEnhanceExchangeCandidate(equipment) ||
		equipment.Enhance != plan.fromEnhance || equipment.Enhance+1 != plan.targetEnhance {
		return false
	}
	row, err := gsenhance.PlanDetail(equipment.Template.Detail, plan.targetEnhance)
	if err != nil || len(plan.crystalIDs) == 0 || len(plan.crystalIDs) > gsenhance.MaxCrystalItems ||
		len(plan.crystalIDs) != len(plan.crystalLevels) {
		return false
	}
	expectedLevels := make(map[uint8]int, len(row))
	expectedCount := 0
	for _, stack := range row {
		expectedLevels[stack.Level] += int(stack.Count)
		expectedCount += int(stack.Count)
	}
	if len(plan.crystalIDs) != expectedCount {
		return false
	}
	requested := make(map[uint32]int, len(plan.crystalIDs))
	for index, id := range plan.crystalIDs {
		if id == 0 {
			return false
		}
		item, ok := crystals[id]
		if !ok || !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncCraftFields) ||
			item.Count == 0 || item.Template.Genre != gsenhance.CrystalGenre ||
			item.Template.Detail != gsenhance.CrystalDetail ||
			!gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
				item.Template.Particular, item.Template.Level) ||
			item.Template.Level != plan.crystalLevels[index] {
			return false
		}
		expectedLevels[item.Template.Level]--
		if expectedLevels[item.Template.Level] < 0 {
			return false
		}
		requested[id]++
		if requested[id] > int(item.Count) {
			return false
		}
	}
	for _, remaining := range expectedLevels {
		if remaining != 0 {
			return false
		}
	}
	if len(plan.crystalAfter) != len(requested) {
		return false
	}
	for id, consumed := range requested {
		item := crystals[id]
		target, ok := plan.crystalAfter[id]
		if !ok || int(item.Count)-consumed != int(target) {
			return false
		}
	}
	return true
}

func (c *ForgeController) startEnhance(now time.Time) bool {
	if c == nil || !c.validStationProof(now) {
		return false
	}
	items := c.inventory.Snapshot()
	action, ok := c.nextEnhancementAction(items, now)
	if !ok || action.kind != enhancementActionApply || !c.arbiter.Acquire(forgeOwner, now) {
		return false
	}
	plan := action.enhance
	c.enhancePlan = plan
	c.enhanceRequest = ""
	c.enhanceReceiptDeadline = time.Time{}
	c.enhanceSyncDeadline = time.Time{}
	c.enhanceReceiptConfirmed = false
	c.setState(forgeSubmitEnhance, now)
	c.logEvent("FORGE_ENHANCE_START", "equipment_id", plan.equipmentID,
		"from", plan.fromEnhance, "target", plan.targetEnhance,
		"crystals", len(plan.crystalIDs))
	return true
}

func (c *ForgeController) submitEnhance(now time.Time) {
	if !c.validStationProof(now) {
		c.failEnhance(now, "forge_station_proof_invalid")
		return
	}
	if !validateEquipmentEnhancePlan(c.inventory.Snapshot(), c.enhancePlan) {
		c.failEnhance(now, "enhance_inventory_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	requestID, err := c.operations.RequestEnhanceEquipmentDirect(c.config.Role,
		c.enhancePlan.equipmentID, c.enhancePlan.fromEnhance,
		c.enhancePlan.targetEnhance, c.enhancePlan.crystalIDs, now)
	if err != nil {
		c.failEnhance(now, "enhance_direct_request_failed: "+err.Error())
		return
	}
	c.enhanceRequest = requestID
	c.enhanceReceiptDeadline = now.Add(c.config.ActionTimeout)
	c.logEvent("FORGE_ENHANCE_DIRECT_REQUESTED", "request_id", requestID,
		"equipment_id", c.enhancePlan.equipmentID, "from", c.enhancePlan.fromEnhance,
		"target", c.enhancePlan.targetEnhance, "crystals", len(c.enhancePlan.crystalIDs))
	c.setState(forgeWaitEnhanceReceipt, now)
}

func (c *ForgeController) waitEnhanceReceipt(now time.Time) {
	status, detail, found := c.operations.OperationStatus(c.enhanceRequest)
	if !found {
		if deadlineReached(now, c.enhanceReceiptDeadline) {
			c.suppressEnhance(now, "enhance_direct_receipt_timeout", c.inventory.Snapshot())
		}
		return
	}
	if status != "OK" {
		c.suppressEnhance(now, "enhance_direct_rejected: "+detail, c.inventory.Snapshot())
		return
	}
	c.logEvent("FORGE_ENHANCE_DIRECT_RECEIPT_OK", "request_id", c.enhanceRequest,
		"detail", detail)
	c.enhanceReceiptConfirmed = true
	c.enhanceSyncDeadline = now.Add(c.config.ActionTimeout)
	c.setState(forgeWaitEnhanceSync, now)
}

func (c *ForgeController) waitEnhanceSync(now time.Time) {
	if c.reconcileEnhanceInventory(now) {
		return
	}
	if deadlineReached(now, c.enhanceSyncDeadline) {
		c.fenceEnhanceReceipt(now, "enhance_inventory_timeout", c.inventory.Snapshot())
	}
}

func (c *ForgeController) reconcileEnhanceInventory(now time.Time) bool {
	items := c.inventory.Snapshot()
	equipment, applied := enhancementPlanInventorySynced(items, c.enhancePlan, false)
	if applied {
		c.logEvent("FORGE_ENHANCE_OK", "equipment_id", equipment.ID,
			"enhance", equipment.Enhance)
		c.enhanceReceiptFence = nil
		c.enhanceSuppressed = nil
		c.enhanceSuppressedUntil = time.Time{}
		c.enhanceRetryAt = now
		c.recordEnhancementMutation(now, "enhance")
		c.reset()
		c.arbiter.Release(forgeOwner)
		return true
	}
	equipment, ok := c.inventory.FindID(c.enhancePlan.equipmentID)
	if ok && equipment.HasSyncFields(gsitem.SyncEquipmentFields) &&
		equipment.Enhance > c.enhancePlan.targetEnhance {
		c.failEnhance(now, "enhance_exceeded_target")
		return true
	}
	return false
}

func (c *ForgeController) enhanceMaterialsConsumed() bool {
	for id, target := range c.enhancePlan.crystalAfter {
		item, ok := c.inventory.FindID(id)
		if target == 0 {
			if ok && (!item.HasSyncFields(gsitem.SyncCount) || item.Count != 0) {
				return false
			}
			continue
		}
		if !ok || !item.HasSyncFields(gsitem.SyncCount) || item.Count != target {
			return false
		}
	}
	return true
}

func (c *ForgeController) failEnhance(now time.Time, reason string) {
	c.logError("FORGE_ENHANCE_ABORT", "reason", reason,
		"equipment_id", c.enhancePlan.equipmentID, "target", c.enhancePlan.targetEnhance)
	c.enhanceRetryAt = now.Add(c.config.RetryDelay)
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) suppressEnhance(now time.Time, reason string, items []gsitem.Item) {
	delay := c.config.RetryDelay
	if delay < minimumEnhanceFailureBackoff {
		delay = minimumEnhanceFailureBackoff
	}
	c.enhanceSuppressed = snapshotEquipmentEnhanceInventory(items)
	c.enhanceSuppressedUntil = now.Add(delay)
	c.failEnhance(now, reason)
	c.enhanceRetryAt = now.Add(delay)
}

// fenceEnhanceReceipt terminates controller ownership after an authoritative OK
// receipt even when the expected inventory packets never arrive. The fence is
// session-local and blocks replay until a later snapshot proves the mutation.
func (c *ForgeController) fenceEnhanceReceipt(now time.Time, reason string, items []gsitem.Item) {
	plan := cloneEquipmentEnhancePlan(c.enhancePlan)
	c.logError("FORGE_ENHANCE_SYNC_FENCED", "reason", reason,
		"request_id", c.enhanceRequest, "receipt_ok", c.enhanceReceiptConfirmed,
		"equipment_id", plan.equipmentID, "target", plan.targetEnhance)
	c.enhanceReceiptFence = &plan
	c.enhanceSuppressed = snapshotEquipmentEnhanceInventory(items)
	c.enhanceSuppressedUntil = time.Time{}
	c.enhanceRetryAt = now
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) enhanceStateSuppressed(items []gsitem.Item, now time.Time) bool {
	if c.enhanceReceiptFence != nil {
		if equipment, applied := enhancementPlanInventorySynced(items, *c.enhanceReceiptFence, true); applied {
			c.logEvent("FORGE_ENHANCE_LATE_SYNC_OK", "equipment_id", equipment.ID,
				"enhance", equipment.Enhance)
			c.enhanceReceiptFence = nil
			c.enhanceSuppressed = nil
			c.enhanceSuppressedUntil = time.Time{}
			c.enhanceRetryAt = now
			c.recordEnhancementMutation(now, "enhance_late_sync")
		} else {
			return true
		}
	}
	if len(c.enhanceSuppressed) == 0 {
		return false
	}
	if !c.enhanceSuppressedUntil.IsZero() && !now.Before(c.enhanceSuppressedUntil) {
		c.enhanceSuppressed = nil
		c.enhanceSuppressedUntil = time.Time{}
		return false
	}
	current := snapshotEquipmentEnhanceInventory(items)
	if slices.Equal(current, c.enhanceSuppressed) {
		return true
	}
	c.enhanceSuppressed = nil
	c.enhanceSuppressedUntil = time.Time{}
	return false
}

func deadlineReached(now, deadline time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}

func cloneEquipmentEnhancePlan(plan equipmentEnhancePlan) equipmentEnhancePlan {
	result := plan
	result.crystalIDs = append([]uint32(nil), plan.crystalIDs...)
	result.crystalLevels = append([]uint8(nil), plan.crystalLevels...)
	result.crystalAfter = make(map[uint32]uint16, len(plan.crystalAfter))
	for id, count := range plan.crystalAfter {
		result.crystalAfter[id] = count
	}
	return result
}

func enhancementPlanInventorySynced(items []gsitem.Item, plan equipmentEnhancePlan,
	allowFurtherMutation bool) (gsitem.Item, bool) {

	byID := make(map[uint32]gsitem.Item, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	equipment, ok := byID[plan.equipmentID]
	if !ok || !equipment.HasSyncFields(gsitem.SyncEquipmentFields) ||
		equipment.Room != gsitem.RoomEquip {
		return gsitem.Item{}, false
	}
	if allowFurtherMutation {
		if equipment.Enhance < plan.targetEnhance {
			return gsitem.Item{}, false
		}
	} else if equipment.Enhance != plan.targetEnhance {
		return gsitem.Item{}, false
	}
	for id, target := range plan.crystalAfter {
		item, found := byID[id]
		if target == 0 {
			if found && (!item.HasSyncFields(gsitem.SyncCount) || item.Count != 0) {
				return gsitem.Item{}, false
			}
			continue
		}
		if !found || !item.HasSyncFields(gsitem.SyncCount) {
			return gsitem.Item{}, false
		}
		if allowFurtherMutation {
			if item.Count > target {
				return gsitem.Item{}, false
			}
		} else if item.Count != target {
			return gsitem.Item{}, false
		}
	}
	return equipment, true
}

func snapshotEquipmentEnhanceInventory(items []gsitem.Item) []equipmentEnhanceInventoryKey {
	result := make([]equipmentEnhanceInventoryKey, 0, len(items))
	for _, item := range items {
		kind := uint8(0)
		switch {
		case item.Room == gsitem.RoomEquip && gsitem.IsEquipGenre(item.Template.Genre):
			kind = 1
		case gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level):
			kind = 2
		default:
			continue
		}
		result = append(result, equipmentEnhanceInventoryKey{
			id: item.ID, kind: kind, room: item.Room, genre: item.Template.Genre,
			detail: item.Template.Detail, particular: item.Template.Particular,
			level: item.Template.Level, count: item.Count, enhance: item.Enhance,
			bound: item.Bound, synced: item.Synced,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].kind != result[j].kind {
			return result[i].kind < result[j].kind
		}
		return result[i].id < result[j].id
	})
	return result
}

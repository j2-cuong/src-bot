package botbehavior

import (
	"sort"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

type equipmentEnhancePlan struct {
	equipmentID   uint32
	fromEnhance   uint8
	targetEnhance uint8
	crystalIDs    []uint32
	crystalLevels []uint8
	probability   uint8
	money         gsenhance.MoneyType
}

func planNextEquipmentEnhance(items []gsitem.Item) (equipmentEnhancePlan, bool) {
	for _, equipment := range items {
		if !isEnhanceExchangeCandidate(equipment) || equipment.ID == 0 {
			continue
		}

		target := equipment.Enhance + 1
		row, err := gsenhance.PlanDetail(equipment.Template.Detail, target)
		if err != nil {
			continue
		}
		coverage, err := gsenhance.CoverageDetail(equipment.Template.Detail, target, row)
		if err != nil || coverage.Percent != 100 {
			continue
		}
		if err := gsenhance.ValidateDetailServerConstraints(equipment.Template.Detail, target, row); err != nil {
			continue
		}

		ids, levels, ok := selectSingletonCrystalRow(items, row)
		if !ok {
			continue
		}
		return equipmentEnhancePlan{
			equipmentID:   equipment.ID,
			fromEnhance:   equipment.Enhance,
			targetEnhance: target,
			crystalIDs:    ids,
			crystalLevels: levels,
			probability:   uint8(coverage.Percent),
			money:         gsenhance.MoneyBound,
		}, true
	}
	return equipmentEnhancePlan{}, false
}

func selectSingletonCrystalRow(items []gsitem.Item, row []gsenhance.CrystalStack) ([]uint32, []uint8, bool) {
	byLevel := make(map[uint8][]uint32, len(row))
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncCraftFields) ||
			item.ID == 0 || item.Count != 1 ||
			item.Template.Genre != gsenhance.CrystalGenre ||
			item.Template.Detail != gsenhance.CrystalDetail ||
			item.Template.Particular != gsenhance.CrystalParticular {
			continue
		}
		byLevel[item.Template.Level] = append(byLevel[item.Template.Level], item.ID)
	}
	for level := range byLevel {
		sort.Slice(byLevel[level], func(i, j int) bool { return byLevel[level][i] < byLevel[level][j] })
	}

	var ids []uint32
	var levels []uint8
	for _, stack := range row {
		available := byLevel[stack.Level]
		if len(available) < int(stack.Count) {
			return nil, nil, false
		}
		for index := 0; index < int(stack.Count); index++ {
			ids = append(ids, available[index])
			levels = append(levels, stack.Level)
		}
		byLevel[stack.Level] = available[stack.Count:]
	}
	return ids, levels, true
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
	if len(plan.crystalIDs) == 0 || len(plan.crystalIDs) != len(plan.crystalLevels) {
		return false
	}
	for index, id := range plan.crystalIDs {
		item, ok := crystals[id]
		if !ok || !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncCraftFields) ||
			item.Count != 1 || item.Template.Genre != gsenhance.CrystalGenre ||
			item.Template.Detail != gsenhance.CrystalDetail ||
			item.Template.Particular != gsenhance.CrystalParticular ||
			item.Template.Level != plan.crystalLevels[index] {
			return false
		}
	}
	return true
}

func (c *ForgeController) startEnhance(now time.Time) bool {
	if c.send == nil || now.Before(c.enhanceRetryAt) {
		return false
	}
	plan, ok := planNextEquipmentEnhance(c.inventory.Snapshot())
	if !ok || !c.arbiter.Acquire(forgeOwner, now) {
		return false
	}
	c.enhancePlan = plan
	c.enhanceResultSeen = false
	c.setState(forgeSubmitEnhance, now)
	c.logEvent("FORGE_ENHANCE_START", "equipment_id", plan.equipmentID,
		"from", plan.fromEnhance, "target", plan.targetEnhance,
		"crystals", len(plan.crystalIDs), "probability", plan.probability)
	return true
}

func (c *ForgeController) submitEnhance(now time.Time) {
	if !validateEquipmentEnhancePlan(c.inventory.Snapshot(), c.enhancePlan) {
		c.failEnhance(now, "enhance_inventory_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	packet, err := gsenhance.BuildEnhance(c.enhancePlan.equipmentID, c.enhancePlan.money,
		c.enhancePlan.crystalIDs, c.enhancePlan.probability)
	if err != nil {
		c.failEnhance(now, "enhance_packet_invalid: "+err.Error())
		return
	}
	if err := c.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return
		}
		c.failEnhance(now, "enhance_send_failed: "+err.Error())
		return
	}
	c.logEvent("FORGE_ENHANCE_SENT", "equipment_id", c.enhancePlan.equipmentID,
		"target", c.enhancePlan.targetEnhance, "crystals", len(c.enhancePlan.crystalIDs))
	c.setState(forgeWaitEnhanceResult, now)
}

func (c *ForgeController) waitEnhanceResult(now time.Time) {
	if !c.enhanceResultSeen {
		if c.expired(now) {
			// The result packet can be lost while equipment/material sync still
			// arrives. Keep ownership for one reconciliation window instead of
			// treating an unknown commit as a terminal failure.
			c.logEvent("FORGE_ENHANCE_RESULT_MISSING", "equipment_id", c.enhancePlan.equipmentID,
				"target", c.enhancePlan.targetEnhance)
			c.setState(forgeWaitEnhanceSync, now)
		}
		return
	}
	if c.enhanceResult.Code == gsenhance.ResultNoOperation {
		c.failEnhance(now, "enhance_server_result_"+enhanceResultName(c.enhanceResult.Code))
		return
	}
	c.setState(forgeWaitEnhanceSync, now)
}

func (c *ForgeController) waitEnhanceSync(now time.Time) {
	equipment, ok := c.inventory.FindID(c.enhancePlan.equipmentID)
	if ok && equipment.HasSyncFields(gsitem.SyncEquipmentFields) &&
		equipment.Room == gsitem.RoomEquip && equipment.Enhance == c.enhancePlan.targetEnhance &&
		c.enhanceMaterialsConsumed() {
		c.logEvent("FORGE_ENHANCE_OK", "equipment_id", equipment.ID,
			"enhance", equipment.Enhance)
		c.enhanceRetryAt = now
		c.reset()
		c.arbiter.Release(forgeOwner)
		return
	}
	if ok && equipment.HasSyncFields(gsitem.SyncEquipmentFields) &&
		equipment.Room == gsitem.RoomEquip && equipment.Enhance == c.enhancePlan.fromEnhance &&
		c.enhanceMaterialsConsumed() &&
		(!c.enhanceResultSeen || c.enhanceResult.Code == gsenhance.ResultFailure) {
		c.failEnhance(now, "enhance_server_result_failure")
		return
	}
	if ok && equipment.HasSyncFields(gsitem.SyncEquipmentFields) &&
		equipment.Enhance > c.enhancePlan.targetEnhance {
		c.failEnhance(now, "enhance_exceeded_target")
		return
	}
	if c.expired(now) {
		c.failEnhance(now, "enhance_inventory_timeout")
	}
}

func (c *ForgeController) enhanceMaterialsConsumed() bool {
	for _, id := range c.enhancePlan.crystalIDs {
		item, ok := c.inventory.FindID(id)
		if ok && item.Count > 0 {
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

func enhanceResultName(code gsenhance.ResultCode) string {
	switch code {
	case gsenhance.ResultNoOperation:
		return "no_operation"
	case gsenhance.ResultFailure:
		return "failure"
	case gsenhance.ResultSuccess:
		return "success"
	default:
		return "invalid"
	}
}

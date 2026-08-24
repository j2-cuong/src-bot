package botbehavior

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsitem"
)

type progressionWaveStage uint8

const (
	progressionWaveMantleFirst progressionWaveStage = iota + 1
	progressionWaveBook
	progressionWaveFormation
	progressionWaveCraftEquip
	progressionWaveForge
	progressionWaveMantleSecond
	progressionWaveYoulong
	progressionWaveComplete
)

func (stage progressionWaveStage) String() string {
	switch stage {
	case progressionWaveMantleFirst:
		return "mantle_first"
	case progressionWaveBook:
		return "book"
	case progressionWaveFormation:
		return "formation"
	case progressionWaveCraftEquip:
		return "craft_equip"
	case progressionWaveForge:
		return "forge"
	case progressionWaveMantleSecond:
		return "mantle_second"
	case progressionWaveYoulong:
		return "youlong"
	case progressionWaveComplete:
		return "complete"
	default:
		return "pending"
	}
}

func (stage progressionWaveStage) next() progressionWaveStage {
	if stage < progressionWaveComplete {
		return stage + 1
	}
	return progressionWaveComplete
}

func (b *Bot) updateProgressionWave(snapshot ServerSnapshot, now time.Time) {
	if b == nil || b.progressionWaveStage == 0 {
		return
	}
	for attempts := 0; attempts < int(progressionWaveComplete); attempts++ {
		stage := b.progressionWaveStage
		if stage == progressionWaveComplete ||
			!b.progressionWaveStageTerminal(stage, b.progressionWaveStageSince, snapshot, now) {
			break
		}
		b.setProgressionWaveStage(stage.next(), now)
	}
}

func (b *Bot) startProgressionWave(now time.Time) {
	if b == nil || b.progressionWaveStage != 0 {
		return
	}
	b.setProgressionWaveStage(progressionWaveMantleFirst, now)
}

func (b *Bot) setProgressionWaveStage(stage progressionWaveStage, now time.Time) {
	if b == nil || stage == 0 || stage > progressionWaveComplete {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	b.progressionWaveStage = stage
	b.progressionWaveStageSince = now
	b.wakeProgressionWave(stage, now)
	if b.log != nil {
		b.log.Event("PROGRESSION_STAGE", "stage", stage.String(),
			"generation", b.generation,
			"stage_since", formatTaskTime(now), "outbound", false)
	}
}

func (b *Bot) progressionWaveStageTerminal(stage progressionWaveStage, stageSince time.Time,
	snapshot ServerSnapshot, now time.Time) bool {
	switch stage {
	case progressionWaveMantleFirst:
		if !b.config.allowsTask(taskCapabilityMantle) {
			return true
		}
		equipped, known := b.mantleWorn()
		return known && equipped
	case progressionWaveBook:
		if !b.config.ProgressionBookEnabled || !snapshot.Character.LevelKnown || snapshot.Character.Level < 20 {
			return snapshot.Character.LevelKnown
		}
		return b.planner != nil && (b.planner.bookLevel >= snapshot.Character.Level ||
			b.planner.bookFailedLevel == snapshot.Character.Level)
	case progressionWaveFormation:
		if !b.config.ProgressionFormationEnabled || !snapshot.Character.LevelKnown || snapshot.Character.Level < 50 {
			return snapshot.Character.LevelKnown
		}
		if b.planner != nil && (b.planner.formationLevel >= snapshot.Character.Level ||
			b.planner.formationFailedLevel == snapshot.Character.Level) {
			return true
		}
		item, found := b.inventory.FindAt(gsitem.RoomEquip, gsitem.SlotZhen, 0)
		return found && item.Template == formationTemplate
	case progressionWaveCraftEquip:
		pending, _ := b.currentEquipmentWorkPending(snapshot)
		return !pending
	case progressionWaveForge:
		return b.forgeWorkSettled(snapshot, now)
	case progressionWaveMantleSecond:
		if !b.config.allowsTask(taskCapabilityMantle) {
			return true
		}
		return b.mantleSecondRunSucceeded(stageSince)
	case progressionWaveYoulong:
		return b.youlongSettledForDay()
	case progressionWaveComplete:
		return true
	default:
		return false
	}
}

func (b *Bot) currentEquipmentWorkPending(snapshot ServerSnapshot) (bool, string) {
	if b == nil || !snapshot.Crafting.Meta.Known || !snapshot.Inventory.Meta.Known ||
		!snapshot.Equipment.Meta.Known {
		return true, "equipment_snapshot_pending"
	}
	if b.crafter != nil && (b.crafter.Busy() || b.crafter.WaitingForMaterials()) {
		return true, "craft_controller_active"
	}
	if b.equipper != nil && (b.equipper.Active() || b.equipper.Queued()) {
		return true, "equip_controller_active"
	}
	if snapshotHasDirectEquipmentUpgrade(snapshot) &&
		(b.equipper == nil || !b.equipper.IdleForCurrentInventory()) {
		return true, "direct_equipment_upgrade_pending"
	}
	if snapshotNeedsEnhancementTransfer(snapshot) || snapshot.Equipment.CanTransferEnhance {
		return true, "enhancement_transfer_pending"
	}
	exhaustive := b.progressionWaveCraftExhaustive()
	if len(snapshot.Crafting.CurrentLevelMissingSlots) == 0 && !exhaustive {
		return false, "current_level_equipment_complete"
	}
	if b.crafter == nil {
		return false, "craft_controller_unavailable"
	}
	readiness := b.currentEquipmentCraftReadiness(snapshot)
	if readiness.ready || readiness.needsDaily {
		return true, "current_level_craft_ready"
	}
	if craftReadinessUnknown(readiness.reason) {
		return true, readiness.reason
	}
	if readiness.reason == "recipe_not_known" && b.operations != nil {
		return true, readiness.reason
	}
	// Terminal resource/catalog limitations end the startup craft stage. The
	// missing-slot snapshot may remain non-empty because it describes desired
	// recipes, not a currently executable action.
	return false, readiness.reason
}

func (b *Bot) forgeWorkSettled(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil || !snapshot.Crafting.Meta.Known || !snapshot.Inventory.Meta.Known ||
		!snapshot.Equipment.Meta.Known || b.forge == nil {
		return false
	}
	if b.forge.Active() || b.forge.InFlight() || b.forge.AwaitingSnapshot() || b.forge.taskOwner() != "" ||
		b.forge.HoldingStation(now) {
		return false
	}
	if snapshotNeedsEnhancementTransfer(snapshot) || snapshot.Equipment.CanTransferEnhance {
		return false
	}
	return snapshot.Crafting.NextEnhancement == nil && snapshot.Crafting.NextCrystalExchange == nil
}

func (b *Bot) mantleSecondRunSucceeded(stageSince time.Time) bool {
	if b == nil || b.mantle == nil || stageSince.IsZero() || b.mantle.lastTerminalAt.Before(stageSince) {
		return false
	}
	return mantleTerminalSuccessful(b.mantle.lastTerminalReason)
}

func mantleTerminalSuccessful(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "OK_EQUIPPED", "ALREADY_EQUIPPED", "ALREADY_OWNED_EQUIPPED",
		"SKIPPED_HIGHER_LEVEL_EQUIPPED":
		return true
	default:
		return false
	}
}

func (b *Bot) progressionMantleSecondForced() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage == progressionWaveMantleSecond &&
		!b.mantleSecondRunSucceeded(b.progressionWaveStageSince)
}

func (b *Bot) SkillPlannerProgressionStage() (progressionWaveStage, bool) {
	if b == nil || b.progressionWaveStage == 0 {
		return 0, false
	}
	return b.progressionWaveStage, true
}

func (b *Bot) progressionWaveAllowsSkillPlanner() bool {
	if b == nil || b.progressionWaveStage == 0 {
		return false
	}
	return b.progressionWaveStage == progressionWaveBook ||
		b.progressionWaveStage == progressionWaveFormation
}

func (b *Bot) progressionWaveAllowsMantleController() bool {
	if b == nil || b.progressionWaveStage == 0 {
		return false
	}
	return b.progressionWaveStage == progressionWaveMantleFirst ||
		b.progressionWaveStage == progressionWaveMantleSecond
}

func (b *Bot) progressionWaveCraftExhaustive() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage == progressionWaveCraftEquip
}

func (b *Bot) progressionWavePersonalWorkSettled() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage >= progressionWaveYoulong
}

func (b *Bot) onboardingProgressionBlocked() bool {
	return b != nil && b.onboarder != nil && b.onboarder.BlocksProgression() &&
		!b.progressionWavePersonalWorkSettled()
}

func (b *Bot) currentEquipmentCraftReadiness(snapshot ServerSnapshot) craftReadiness {
	if b == nil || b.crafter == nil {
		return craftReadiness{reason: "craft_controller_unavailable"}
	}
	dailyBonus := taskDailyResourceProjection(snapshot)
	if b.progressionWaveCraftExhaustive() {
		return b.crafter.equipmentReadinessExhaustive(dailyBonus)
	}
	return b.crafter.equipmentReadiness(dailyBonus)
}

func (b *Bot) wakeProgressionWave(stage progressionWaveStage, now time.Time) {
	if b == nil {
		return
	}
	if b.planner != nil {
		b.planner.WakeProgression(now)
	}
	if b.scheduler == nil {
		return
	}
	tasks := []TaskID{}
	switch stage {
	case progressionWaveMantleFirst, progressionWaveMantleSecond:
		tasks = append(tasks, TaskIDBuyMantle)
	case progressionWaveCraftEquip:
		tasks = append(tasks, TaskIDClaimDailyEnergy, TaskIDClaimCraftMaterials,
			TaskIDClaimCraftRecipe, TaskIDCraftCurrentEquipment,
			TaskIDEquipNewEquipment, TaskIDTransferEnhancement)
	case progressionWaveForge:
		tasks = append(tasks, TaskIDEnhanceEquipment, TaskIDConvertCrystals)
	case progressionWaveYoulong:
		tasks = append(tasks, TaskIDYoulongInstance)
	case progressionWaveComplete:
		tasks = append(tasks, TaskIDFutureTrainCreateTeam, TaskIDFutureTrainMoveRoute,
			TaskIDFutureTrainClearMonsters, TaskIDFutureTrainRepeat, TaskIDFutureDailyRestart,
			TaskIDPrestigeMaintenance, TaskIDActivityBuyback)
	}
	for _, id := range tasks {
		b.scheduler.RearmTask(id, "personal_progression_stage:"+stage.String())
	}
}

func (b *Bot) progressionWaveTaskBlock(id TaskID, group TaskGroup) (string, bool) {
	if b == nil || b.progressionWaveStage == 0 {
		return "", false
	}
	stage := b.progressionWaveStage
	blocked := func(want progressionWaveStage) (string, bool) {
		if stage == want {
			return "", false
		}
		return "personal_progression_wait:" + want.String() + ":current=" + stage.String(), true
	}
	switch id {
	case TaskIDRepairEquipment, TaskIDFutureAuraSelect:
		return "", false
	case TaskIDBuyMantle:
		if stage == progressionWaveMantleFirst || stage == progressionWaveMantleSecond {
			return "", false
		}
		return "personal_progression_wait:mantle:current=" + stage.String(), true
	case TaskIDClaimDailyEnergy, TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe,
		TaskIDCraftCurrentEquipment, TaskIDEquipNewEquipment, TaskIDTransferEnhancement:
		return blocked(progressionWaveCraftEquip)
	case TaskIDEnhanceEquipment, TaskIDConvertCrystals:
		return blocked(progressionWaveForge)
	case TaskIDCraftFutureEquipment, TaskIDCraftShell:
		return "personal_progression_background_craft_disabled", true
	case TaskIDYoulongInstance:
		return blocked(progressionWaveYoulong)
	case TaskIDPrestigeMaintenance, TaskIDActivityBuyback:
		if stage == progressionWaveComplete {
			return "", false
		}
		return "personal_progression_sequence_pending", true
	}
	if group == TaskGroupFutureTrain {
		return blocked(progressionWaveComplete)
	}
	return "", false
}

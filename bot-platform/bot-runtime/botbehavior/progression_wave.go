package botbehavior

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsitem"
)

const (
	progressionWaveRosterSettle = 8 * time.Second
	progressionWaveRosterCap    = 90 * time.Second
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
		return "pending_roster"
	}
}

func (stage progressionWaveStage) next() progressionWaveStage {
	if stage < progressionWaveComplete {
		return stage + 1
	}
	return progressionWaveComplete
}

type progressionWaveMember struct {
	generation uint64
	active     bool
	cohort     bool
	stage      progressionWaveStage
	stageSince time.Time
}

type progressionWaveDecision struct {
	Stage      progressionWaveStage
	StageSince time.Time
	Ready      bool
	CatchUp    bool
	RosterSize int
}

// ProgressionWaveCoordinator keeps the login fleet on one monotonic startup
// sequence. Reconnected or late roles catch up locally without moving the
// already-frozen cohort backwards.
type ProgressionWaveCoordinator struct {
	mu sync.Mutex

	members  map[string]progressionWaveMember
	firstAt  time.Time
	lastAt   time.Time
	sealed   bool
	global   progressionWaveStage
	globalAt time.Time
}

var processProgressionWave = &ProgressionWaveCoordinator{
	members: make(map[string]progressionWaveMember),
	global:  progressionWaveMantleFirst,
}

func ProcessProgressionWave() *ProgressionWaveCoordinator {
	return processProgressionWave
}

func (coordinator *ProgressionWaveCoordinator) Register(role string, generation uint64, now time.Time) {
	role = progressionWaveRole(role)
	if coordinator == nil || role == "" || generation == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	coordinator.mu.Lock()
	member, exists := coordinator.members[role]
	if !exists || member.generation != generation {
		member = progressionWaveMember{stage: progressionWaveMantleFirst, stageSince: now}
	}
	member.generation = generation
	member.active = true
	if !coordinator.sealed {
		member.cohort = true
		if coordinator.firstAt.IsZero() {
			coordinator.firstAt = now
		}
		coordinator.lastAt = now
	}
	coordinator.members[role] = member
	coordinator.mu.Unlock()
}

func (coordinator *ProgressionWaveCoordinator) Unregister(role string, generation uint64, now time.Time) {
	role = progressionWaveRole(role)
	if coordinator == nil || role == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	coordinator.mu.Lock()
	member, exists := coordinator.members[role]
	if exists && (generation == 0 || member.generation == generation) {
		member.active = false
		coordinator.members[role] = member
		coordinator.advanceLocked(now)
		coordinator.resetIfIdleLocked()
	}
	coordinator.mu.Unlock()
}

// A controller process can stop one batch and start another without exiting.
// Once the last session leaves, discard the sealed cohort so the next batch is
// coordinated from the first mantle pass instead of being treated as catch-up.
func (coordinator *ProgressionWaveCoordinator) resetIfIdleLocked() {
	for _, member := range coordinator.members {
		if member.active {
			return
		}
	}
	coordinator.members = make(map[string]progressionWaveMember)
	coordinator.firstAt = time.Time{}
	coordinator.lastAt = time.Time{}
	coordinator.sealed = false
	coordinator.global = progressionWaveMantleFirst
	coordinator.globalAt = time.Time{}
}

func (coordinator *ProgressionWaveCoordinator) Decision(role string, generation uint64,
	now time.Time) progressionWaveDecision {
	role = progressionWaveRole(role)
	if coordinator == nil || role == "" || generation == 0 {
		return progressionWaveDecision{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	coordinator.sealIfDueLocked(now)
	member, exists := coordinator.members[role]
	if !exists || !member.active || member.generation != generation {
		return progressionWaveDecision{}
	}
	return coordinator.decisionLocked(member)
}

func (coordinator *ProgressionWaveCoordinator) Complete(role string, generation uint64,
	stage progressionWaveStage, now time.Time) progressionWaveDecision {
	role = progressionWaveRole(role)
	if coordinator == nil || role == "" || generation == 0 || stage == 0 {
		return progressionWaveDecision{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	coordinator.sealIfDueLocked(now)
	member, exists := coordinator.members[role]
	if !exists || !member.active || member.generation != generation || !coordinator.sealed ||
		member.stage != stage || member.stage > coordinator.global {
		return coordinator.decisionLocked(member)
	}
	member.stage = member.stage.next()
	member.stageSince = now
	coordinator.members[role] = member
	coordinator.advanceLocked(now)
	return coordinator.decisionLocked(coordinator.members[role])
}

func (coordinator *ProgressionWaveCoordinator) sealIfDueLocked(now time.Time) {
	if coordinator.sealed || coordinator.firstAt.IsZero() {
		return
	}
	settled := !coordinator.lastAt.IsZero() && !now.Before(coordinator.lastAt.Add(progressionWaveRosterSettle))
	capped := !now.Before(coordinator.firstAt.Add(progressionWaveRosterCap))
	if !settled && !capped {
		return
	}
	coordinator.sealed = true
	coordinator.global = progressionWaveMantleFirst
	coordinator.globalAt = now
	coordinator.advanceLocked(now)
}

func (coordinator *ProgressionWaveCoordinator) advanceLocked(now time.Time) {
	if !coordinator.sealed {
		return
	}
	for coordinator.global < progressionWaveComplete {
		settled := true
		for _, member := range coordinator.members {
			if member.cohort && member.active && member.stage <= coordinator.global {
				settled = false
				break
			}
		}
		if !settled {
			return
		}
		coordinator.global = coordinator.global.next()
		coordinator.globalAt = now
	}
}

func (coordinator *ProgressionWaveCoordinator) decisionLocked(member progressionWaveMember) progressionWaveDecision {
	decision := progressionWaveDecision{Stage: member.stage, StageSince: member.stageSince}
	for _, candidate := range coordinator.members {
		if candidate.cohort {
			decision.RosterSize++
		}
	}
	if !coordinator.sealed || !member.active {
		return decision
	}
	decision.CatchUp = member.stage < coordinator.global
	decision.Ready = member.stage <= coordinator.global || member.stage == progressionWaveComplete
	if member.stage == coordinator.global && coordinator.globalAt.After(decision.StageSince) {
		decision.StageSince = coordinator.globalAt
	}
	return decision
}

func progressionWaveRole(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}

func (b *Bot) updateProgressionWave(snapshot ServerSnapshot, now time.Time) {
	if b == nil || !b.progressionWaveRegistered {
		return
	}
	decision := ProcessProgressionWave().Decision(b.role, b.generation, now)
	for attempts := 0; attempts < int(progressionWaveComplete); attempts++ {
		if !decision.Ready || decision.Stage == 0 || decision.Stage == progressionWaveComplete ||
			!b.progressionWaveStageTerminal(decision.Stage, decision.StageSince, snapshot, now) {
			break
		}
		decision = ProcessProgressionWave().Complete(b.role, b.generation, decision.Stage, now)
	}
	changed := b.progressionWaveStage != decision.Stage ||
		b.progressionWaveReady != decision.Ready || b.progressionWaveCatchUp != decision.CatchUp
	b.progressionWaveStage = decision.Stage
	b.progressionWaveStageSince = decision.StageSince
	b.progressionWaveReady = decision.Ready
	b.progressionWaveCatchUp = decision.CatchUp
	if changed {
		b.wakeProgressionWave(decision.Stage, now)
	}
	if changed && b.log != nil {
		b.log.Event("PROGRESSION_WAVE_STAGE", "stage", decision.Stage.String(),
			"ready", decision.Ready, "catch_up", decision.CatchUp,
			"roster", decision.RosterSize, "generation", b.generation,
			"stage_since", formatTaskTime(decision.StageSince), "outbound", false)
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
	return b != nil && b.progressionWaveRegistered && b.progressionWaveReady &&
		b.progressionWaveStage == progressionWaveMantleSecond &&
		!b.mantleSecondRunSucceeded(b.progressionWaveStageSince)
}

func (b *Bot) SkillPlannerProgressionStage() (progressionWaveStage, bool) {
	if b == nil || !b.progressionWaveRegistered {
		return 0, false
	}
	if b.progressionWaveStage == 0 {
		return progressionWaveMantleFirst, false
	}
	return b.progressionWaveStage, b.progressionWaveReady
}

func (b *Bot) progressionWaveAllowsSkillPlanner() bool {
	if b == nil || !b.progressionWaveRegistered || !b.progressionWaveReady {
		return false
	}
	return b.progressionWaveStage == progressionWaveBook ||
		b.progressionWaveStage == progressionWaveFormation
}

func (b *Bot) progressionWaveAllowsMantleController() bool {
	if b == nil || !b.progressionWaveRegistered || !b.progressionWaveReady {
		return false
	}
	return b.progressionWaveStage == progressionWaveMantleFirst ||
		b.progressionWaveStage == progressionWaveMantleSecond
}

func (b *Bot) progressionWaveCraftExhaustive() bool {
	return b != nil && b.progressionWaveRegistered && b.progressionWaveReady &&
		b.progressionWaveStage == progressionWaveCraftEquip
}

func (b *Bot) progressionWavePersonalWorkSettled() bool {
	return b != nil && b.progressionWaveRegistered && b.progressionWaveReady &&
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
		b.scheduler.RearmTask(id, "progression_wave_stage:"+stage.String())
	}
}

func (b *Bot) progressionWaveTaskBlock(id TaskID, group TaskGroup) (string, bool) {
	if b == nil || !b.progressionWaveRegistered {
		return "", false
	}
	stage, ready := b.progressionWaveStage, b.progressionWaveReady
	blocked := func(want progressionWaveStage) (string, bool) {
		if ready && stage == want {
			return "", false
		}
		return "progression_wave_wait:" + want.String() + ":current=" + stage.String(), true
	}
	switch id {
	case TaskIDRepairEquipment, TaskIDFutureAuraSelect:
		return "", false
	case TaskIDBuyMantle:
		if ready && (stage == progressionWaveMantleFirst || stage == progressionWaveMantleSecond) {
			return "", false
		}
		return "progression_wave_wait:mantle:current=" + stage.String(), true
	case TaskIDClaimDailyEnergy, TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe,
		TaskIDCraftCurrentEquipment, TaskIDEquipNewEquipment, TaskIDTransferEnhancement:
		return blocked(progressionWaveCraftEquip)
	case TaskIDEnhanceEquipment, TaskIDConvertCrystals:
		return blocked(progressionWaveForge)
	case TaskIDCraftFutureEquipment, TaskIDCraftShell:
		return "progression_wave_background_craft_disabled", true
	case TaskIDYoulongInstance:
		return blocked(progressionWaveYoulong)
	case TaskIDPrestigeMaintenance, TaskIDActivityBuyback:
		if ready && stage == progressionWaveComplete {
			return "", false
		}
		return "progression_wave_personal_sequence_pending", true
	}
	if group == TaskGroupFutureTrain {
		return blocked(progressionWaveComplete)
	}
	return "", false
}

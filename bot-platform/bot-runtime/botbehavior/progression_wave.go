package botbehavior

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// progressionWaveStageStall là hạn TỐI ĐA một bước được giữ cửa trước khi nhân
// vật được đi tiếp.
//
// Bước không xong KHÔNG có nghĩa là nhân vật phải đứng im. Đo trên log
// 24/08/2026: 129/165 nhân vật vào stage=craft_equip rồi không bao giờ ra, nên
// không một ai tới stage=forge và cả hạm đội KHÔNG cường hoá được món nào; bot
// p22388-s000002 nằm ở craft_equip từ 15:34:59 tới hết log và trong hai phút
// cuối chỉ còn sinh đúng FOLLOW_LEADER với REFRESH_SERVER_TIME.
//
// Chọn 120 giây cho khớp với ngưỡng TASK_BUSINESS_STUCK: quá mốc đó thì watchdog
// đã coi là kẹt, giữ cửa thêm cũng không đổi được gì.
const progressionWaveStageStall = 120 * time.Second

// progressionWaveYoulongStall là hạn RIÊNG của bước Mật Thất Du Long.
//
// 120 giây là hạn của những bước đo bằng ảnh chụp — chế đồ, cường hoá, phi
// phong — nơi "quá hạn" thật sự có nghĩa là server không trả biên nhận. Du Long
// thì khác: một lượt là một lần vào phòng đứng đủ mười tới mười bốn phút
// (youlongDwellMinimum + youlongDwellJitter), nên 120 giây LUÔN hết hạn trước
// khi nhân vật kịp đi ra.
//
// Đo trên log 24/08/2026 với bản đánh NPC cũ: cả 144 nhân vật đều đi qua bước
// này bằng PROGRESSION_STAGE stalled_from=youlong — không một ai xong Du Long,
// và ngay sau đó nhóm FUTURE_TRAIN mở cửa (335 lượt FUTURE_TRAIN_MOVE_ROUTE vào
// RUNNING trong khi task Du Long còn PARKED). Đó đúng là lỗi "bot không đi du
// long mà lại chuyển qua đi train".
//
// Ba mươi phút phủ được một lượt đầy đủ của bản hoàn tất nhanh: đọc sổ, vào
// phòng, đứng hết giờ, phát thưởng rải rác, đi ra — kể cả khi có một lần thử
// lại ở giữa. Quá mốc đó thì thứ hỏng nằm ngoài Du Long.
const progressionWaveYoulongStall = 30 * time.Minute

func progressionWaveStallBudget(stage progressionWaveStage) time.Duration {
	if stage == progressionWaveYoulong {
		return progressionWaveYoulongStall
	}
	return progressionWaveStageStall
}

// progressionWaveMemory nhớ bước đã đạt của TỪNG NHÂN VẬT trong cả tiến trình.
//
// Bậc tiến trình nằm trên Bot, mà Bot thì dựng lại mỗi lần vào game. Một lần
// GameServer bàn giao (SOAK_SESSION_END reason=gs_exchange) là một Bot mới, nên
// nhân vật bị kéo ngược về mantle_first dù đã đi tới đâu. Đo trên log
// 24/08/2026: 22 nhân vật dính 54 lượt bàn giao; riêng EzioAuditore bị tua lại
// hai lần (15:36:28 và 15:37:13) nên mãi 15:43 mới quay lại được craft_equip —
// mất 9 phút cho quãng đường nó đã đi xong từ 15:35.
//
// Khoá theo TÊN NHÂN VẬT chứ không theo generation, đúng như ProcessMantleFleet:
// generation đổi theo từng lượt vào game, mà thứ cần giữ lại là tiến độ của
// nhân vật.
var progressionWaveMemory = struct {
	mu     sync.Mutex
	stages map[string]progressionWaveStage
}{stages: make(map[string]progressionWaveStage)}

func rememberProgressionWaveStage(role string, stage progressionWaveStage) {
	role = strings.TrimSpace(role)
	if role == "" || stage == 0 {
		return
	}
	progressionWaveMemory.mu.Lock()
	if stage > progressionWaveMemory.stages[role] {
		progressionWaveMemory.stages[role] = stage
	}
	progressionWaveMemory.mu.Unlock()
}

func recallProgressionWaveStage(role string) progressionWaveStage {
	role = strings.TrimSpace(role)
	if role == "" {
		return 0
	}
	progressionWaveMemory.mu.Lock()
	stage := progressionWaveMemory.stages[role]
	progressionWaveMemory.mu.Unlock()
	return stage
}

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
	for range int(progressionWaveComplete) {
		stage := b.progressionWaveStage
		if stage == progressionWaveComplete {
			break
		}
		if b.progressionWaveStageTerminal(stage, b.progressionWaveStageSince, snapshot, now) {
			b.setProgressionWaveStage(stage.next(), now)
			continue
		}
		// Bước chưa xong nhưng đã quá hạn thì vẫn cho đi tiếp. An toàn được đúng
		// vì cổng ở progressionWaveTaskBlock là "bước này TRỞ ĐI": đi tiếp chỉ MỞ
		// thêm việc, không đóng việc nào đang dở — task của bước cũ vẫn chạy
		// được ở mọi bước sau.
		if !b.progressionWaveStageStalled(stage, now) {
			break
		}
		b.setProgressionWaveStageStalled(stage.next(), now, stage)
	}
}

func (b *Bot) progressionWaveStageStalled(stage progressionWaveStage, now time.Time) bool {
	if b == nil || b.progressionWaveStageSince.IsZero() {
		return false
	}
	return now.Sub(b.progressionWaveStageSince) >= progressionWaveStallBudget(stage)
}

func (b *Bot) startProgressionWave(now time.Time) {
	if b == nil || b.progressionWaveStage != 0 {
		return
	}
	// Nối lại đúng chỗ nhân vật đã đi tới ở phiên trước, không tua về đầu.
	stage := recallProgressionWaveStage(b.role)
	if stage == 0 {
		stage = progressionWaveMantleFirst
	}
	b.setProgressionWaveStage(stage, now)
}

func (b *Bot) setProgressionWaveStage(stage progressionWaveStage, now time.Time) {
	b.applyProgressionWaveStage(stage, now, "")
}

// setProgressionWaveStageStalled đi tiếp vì hết hạn chờ chứ không phải vì xong
// việc. Ghi rõ bước bị bỏ lại để lúc đọc log còn phân biệt được hai chuyện.
func (b *Bot) setProgressionWaveStageStalled(stage progressionWaveStage, now time.Time,
	stalled progressionWaveStage) {
	b.applyProgressionWaveStage(stage, now, stalled.String())
}

func (b *Bot) applyProgressionWaveStage(stage progressionWaveStage, now time.Time,
	stalledFrom string) {
	if b == nil || stage == 0 || stage > progressionWaveComplete {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	b.progressionWaveStage = stage
	b.progressionWaveStageSince = now
	rememberProgressionWaveStage(b.role, stage)
	b.wakeProgressionWave(stage, now)
	if b.log != nil {
		b.log.Event("PROGRESSION_STAGE", "stage", stage.String(),
			"generation", b.generation,
			"stage_since", formatTaskTime(now), "outbound", false,
			"stalled_from", stalledFrom)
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
	// Hai bước dưới đây CHỈ nhận "đã trang bị xong" là terminal.
	//
	// Bản cũ nhận thêm bookFailedLevel/formationFailedLevel == cấp hiện tại, tức
	// coi một lần THẤT BẠI là một bước ĐÃ XONG. Đó là chỗ hai thước đo lệch
	// nhau: làn sóng tiến trình đi tiếp như thể có bí kíp và trận pháp, trong
	// khi requiredEventEquipmentBlockReason vẫn thấy hai ô trang bị trống và trả
	// event_manual_missing / event_formation_missing. Task train đứng vĩnh viễn
	// ở WAITING_EXTERNAL còn nhân vật thì đứng im giữa thôn.
	//
	// Bỏ vế đó đi KHÔNG làm nhân vật kẹt lại ở bước này: quá
	// progressionWaveStageStall thì đường hết-hạn vẫn đẩy làn sóng đi tiếp, và
	// nó ghi rõ stalled_from=book / stalled_from=formation để đọc log biết được
	// đây là bước bị bỏ dở chứ không phải bước đã xong.
	case progressionWaveBook:
		if !b.config.ProgressionBookEnabled || !snapshot.Character.LevelKnown || snapshot.Character.Level < 20 {
			return snapshot.Character.LevelKnown
		}
		return b.planner != nil && b.planner.bookLevel >= snapshot.Character.Level
	case progressionWaveFormation:
		if !b.config.ProgressionFormationEnabled || !snapshot.Character.LevelKnown || snapshot.Character.Level < 50 {
			return snapshot.Character.LevelKnown
		}
		if b.planner != nil && b.planner.formationLevel >= snapshot.Character.Level {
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
		tasks = append(tasks, TaskIDYoulongVisit)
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
	if b == nil {
		return "", false
	}
	// Đang đứng TRONG phòng Du Long thì chỉ tự vệ và chính task Du Long được
	// chạy. Không có chốt này thì FUTURE_TRAIN_MOVE_ROUTE hoặc RETURN_TO_HOME_MAP
	// kéo nhân vật ra giữa chừng, và phần thưởng còn lại của lô sẽ nổ thông báo
	// thế giới trong lúc nhân vật đang đứng ngoài thôn — đúng cái phải tránh.
	//
	// Chốt này đứng TRƯỚC cửa làn sóng tiến trình vì nó không liên quan gì tới
	// bậc tiến trình: nhân vật ở trong phòng thì ở trong phòng, bất kể bậc nào.
	if b.youlong.InsideRoom() && id != TaskIDYoulongVisit && id != TaskIDSelfDefense &&
		group != TaskGroupSnapshot {
		return "youlong_room_occupied", true
	}
	if b.progressionWaveStage == 0 {
		return "", false
	}
	stage := b.progressionWaveStage
	// Cổng là "bước này TRỞ ĐI", không phải "đúng bước này".
	//
	// Với dấu bằng, một task chỉ sống đúng một bước rồi bị khoá vĩnh viễn khi
	// làn sóng đi qua: nhân vật ở forge không còn chế đồ được nữa, và ở complete
	// thì mất luôn cả mua phi phong lẫn chế đồ lẫn cường hoá. Nó cũng biến một
	// bước kẹt thành đứng im hoàn toàn, đúng cái đã thấy trên log 24/08/2026.
	//
	// Thứ tự lúc khởi động vẫn giữ nguyên: chưa tới bước thì vẫn chặn.
	blocked := func(want progressionWaveStage) (string, bool) {
		if stage >= want {
			return "", false
		}
		return "personal_progression_wait:" + want.String() + ":current=" + stage.String(), true
	}
	switch id {
	case TaskIDRepairEquipment, TaskIDFutureAuraSelect:
		return "", false
	case TaskIDBuyMantle:
		// Lượt phi phong thứ hai cố ý nằm SAU lò rèn, nên quãng book..forge vẫn
		// phải đóng; từ mantle_second trở đi thì mở hẳn.
		if stage == progressionWaveMantleFirst || stage >= progressionWaveMantleSecond {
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
	case TaskIDYoulongVisit:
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

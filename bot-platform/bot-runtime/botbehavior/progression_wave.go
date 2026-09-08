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
// thì khác: một lượt gồm đọc sổ, vào phòng, phát nhiều dòng thưởng có biên nhận
// riêng rồi chủ động rời trước timer sáu phút của server, nên 120 giây vẫn hết
// hạn trước một lượt hợp lệ.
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

// [FIX_INFO_COMPLETION_ESCAPE 2026-09-08] progressionWaveCompleteGrace là hạn
// chót của bậc CUỐI trước khi nhả sang complete dù chưa đủ bằng chứng.
//
// Dài hơn hẳn hạn thường vì bậc cuối phải chờ cả dây chuyền rèn: mỗi món cường
// hoá là một lượt xin trạm, mà trạm có thể vắng NPC vài phút. Nhưng hữu hạn:
// nhân vật không được đứng im hết đêm vì một trạm rèn không có ai.
const progressionWaveCompleteGrace = 20 * time.Minute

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
//
// Nhớ kèm cả MỐC VÀO BƯỚC, không chỉ số hiệu bước.
//
// Đồng hồ hết hạn nằm trên Bot, mà Bot dựng lại mỗi lần vào game, nên bản trước
// đặt lại mốc về "bây giờ" ở MỖI lượt đăng nhập. Nhân vật nào vào lại thưa hơn
// 120 giây thì đồng hồ không bao giờ chín: bước không xong bằng việc, cũng
// không hết hạn được, và nó đứng đó vĩnh viễn.
//
// Đo trên log 31/08/2026, GeneralNappa (char ebd5e7a01e0b) vào lại 8 lần trong
// 8 phút — các quãng 50, 178, 57, 13, 72, 30, 54, 8 giây — nên bước craft_equip
// chỉ chín được đúng một lần, lúc phiên sống đủ lâu (20:35:05 -> 20:37:05).
// Suốt quãng đó ENHANCE_EQUIPMENT nằm im ở PARKED và tài phú không nhích.
//
// Giữ mốc theo TÊN NHÂN VẬT, đúng như số hiệu bước.
var progressionWaveMemory = struct {
	mu     sync.Mutex
	stages map[string]progressionWaveStage
	since  map[string]time.Time
}{stages: make(map[string]progressionWaveStage), since: make(map[string]time.Time)}

func rememberProgressionWaveStage(role string, stage progressionWaveStage, since time.Time) {
	role = strings.TrimSpace(role)
	if role == "" || stage == 0 {
		return
	}
	progressionWaveMemory.mu.Lock()
	// Chỉ bước TIẾN LÊN mới đặt mốc mới. Vào lại game ở đúng bước cũ thì giữ
	// nguyên mốc đã có, nếu không mỗi lần vào lại là một chu kỳ được tặng thêm.
	if stage > progressionWaveMemory.stages[role] {
		progressionWaveMemory.stages[role] = stage
		progressionWaveMemory.since[role] = since
	}
	progressionWaveMemory.mu.Unlock()
}

// refreshProgressionWaveStageSince đẩy mốc lên khi bước ĐANG đứng thật sự nhích
// được một nấc, để lần vào lại sau nối đúng chỗ chứ không nối vào mốc quá cũ.
func refreshProgressionWaveStageSince(role string, stage progressionWaveStage, since time.Time) {
	role = strings.TrimSpace(role)
	if role == "" || stage == 0 {
		return
	}
	progressionWaveMemory.mu.Lock()
	if progressionWaveMemory.stages[role] == stage {
		progressionWaveMemory.since[role] = since
	}
	progressionWaveMemory.mu.Unlock()
}

func recallProgressionWaveStage(role string) (progressionWaveStage, time.Time) {
	role = strings.TrimSpace(role)
	if role == "" {
		return 0, time.Time{}
	}
	progressionWaveMemory.mu.Lock()
	stage := progressionWaveMemory.stages[role]
	since := progressionWaveMemory.since[role]
	progressionWaveMemory.mu.Unlock()
	return stage, since
}

type progressionWaveStage uint8

const (
	progressionWaveMantleFirst progressionWaveStage = iota + 1
	progressionWaveBook
	progressionWaveFormation
	progressionWaveCraftEquip
	// [FIX_INFO_CHAIN_ORDER 2026-09-08] Lò rèn chờ Du Long và kiểm hành trang;
	// đặt Du Long sau lò rèn khiến forge chỉ thoát bằng timeout (Kitana, Zamasu).
	progressionWaveYoulong
	progressionWaveForge
	progressionWaveMantleSecond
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
		b.noteProgressionWaveProgress(stage, snapshot, now)
		// Bước chưa xong nhưng đã đứng yên quá hạn thì vẫn cho đi tiếp. An toàn
		// được đúng vì cổng ở progressionWaveTaskBlock là "bước này TRỞ ĐI": đi
		// tiếp chỉ MỞ thêm việc, không đóng việc nào đang dở — task của bước cũ
		// vẫn chạy được ở mọi bước sau.
		if !b.progressionWaveStageStalled(stage, now) {
			break
		}
		// [FIX_INFO_COMPLETION_PROOF 2026-09-08] Timeout chỉ mở thêm công việc,
		// không được công nhận toàn bộ info đã xong rồi cho nhân vật đi train.
		//
		// [FIX_INFO_COMPLETION_ESCAPE 2026-09-08] NHƯNG PHẢI CÓ ĐƯỜNG RA.
		//
		// Cổng luyện công giờ đòi đúng `complete` (personalProgressionBlock),
		// nên "không bao giờ tới complete" đồng nghĩa "không bao giờ đi train".
		// Đó không phải giả thuyết: Kitana (char 3ec62f8435cd) chỉ có ĐÚNG một
		// FORGE_ENHANCE_START lúc 19:56:17 ngày 07/09/2026, bị trạm rèn từ chối
		// (`FORGE_STATION_REJECTED detail="forge_master_absent:seen=-2"`) và
		// không bao giờ chạy lại, nên snapshot.Crafting.NextEnhancement còn khác
		// nil vĩnh viễn -> forgeWorkSettled mãi false -> bậc mantle_second không
		// bao giờ terminal. Chặn cứng ở đây biến một trạm rèn vắng NPC thành
		// một nhân vật đứng im cả đêm.
		//
		// Nên: vẫn không cho timeout THƯỜNG đẩy sang complete, nhưng sau hạn
		// dài riêng thì nhả, và ghi lại đúng việc còn dở để vận hành đọc được.
		if stage.next() == progressionWaveComplete {
			if now.Sub(b.progressionWaveStageSince) < progressionWaveCompleteGrace {
				break
			}
			b.log.Event("PROGRESSION_WAVE_COMPLETE_FORCED",
				"stage", stage.String(),
				"waited_ms", int(now.Sub(b.progressionWaveStageSince).Milliseconds()),
				"forge_settled", b.forge == nil || b.forgeWorkSettled(snapshot, now),
				"youlong_settled", b.youlongSettledForDay(),
				"hourly_chain", b.hourlyChainBlocked(now),
				"outbound", false)
		}
		b.setProgressionWaveStageStalled(stage.next(), now, stage)
	}
}

// noteProgressionWaveProgress đặt lại đồng hồ hết hạn mỗi khi bước NÀY thật sự
// nhích lên được một nấc.
//
// Đây là chỗ sửa nghĩa của cái đáy. Bản cũ đo "đã vào bước bao lâu rồi", nên
// một bước đang chạy tốt nhưng chậm hơn 120 giây vẫn bị bỏ dở giữa chừng — và
// vì dây chuyền chế đồ / cường hoá gần như luôn chậm hơn thế (cầu nối lệnh chỉ
// 8 lệnh mỗi 3 giây), "quá hạn" trở thành hành vi mặc định chứ không phải ngoại
// lệ. Đo trên log 25/08/2026: cả 144 nhân vật đi hết bảy bước bằng đúng 120,0
// giây một bước, Shinnok không hoàn thành nổi một bước nào.
//
// Bản này đo "bao lâu rồi KHÔNG nhích được nấc nào". Một bước đang cường hoá
// từng món một vẫn được giữ cửa vô hạn định vì mỗi món xong là một lần đặt lại
// đồng hồ; một bước thật sự treo — server không trả biên nhận, không đổi được
// gì — vẫn hết hạn sau đúng 120 giây như cũ.
//
// Dấu vân tay phải là thứ mà CHÍNH BƯỚC NÀY làm đổi, không phải một số hiệu ảnh
// chụp nào đó. Lấy số hiệu revision thì mọi thay đổi vô can — độ bền tụt, một
// món rơi vào túi — cũng đặt lại đồng hồ, và cái đáy biến mất hoàn toàn.
func (b *Bot) noteProgressionWaveProgress(stage progressionWaveStage,
	snapshot ServerSnapshot, now time.Time) {
	mark, known := b.progressionWaveStageProgress(stage, snapshot)
	if !known {
		return
	}
	if b.progressionWaveProgressKnown && b.progressionWaveProgressStage == stage &&
		b.progressionWaveProgressMark == mark {
		return
	}
	first := !b.progressionWaveProgressKnown || b.progressionWaveProgressStage != stage
	b.progressionWaveProgressKnown = true
	b.progressionWaveProgressStage = stage
	b.progressionWaveProgressMark = mark
	if first {
		// Lần đầu ghi dấu vân tay của bước này thì chưa có gì để so; đừng đặt lại
		// đồng hồ, nếu không mỗi lần đổi bước lại được tặng thêm một chu kỳ.
		return
	}
	b.progressionWaveStageSince = now
	refreshProgressionWaveStageSince(b.role, stage, now)
	if b.log != nil {
		b.log.Event("PROGRESSION_STAGE_PROGRESS", "stage", stage.String(),
			"generation", b.generation, "mark", mark, "outbound", false)
	}
}

// progressionWaveStageProgress là dấu vân tay tiến độ của một bước: đổi giá trị
// nghĩa là bước đó vừa làm xong một nấc.
func (b *Bot) progressionWaveStageProgress(stage progressionWaveStage,
	snapshot ServerSnapshot) (uint64, bool) {
	switch stage {
	case progressionWaveMantleFirst, progressionWaveMantleSecond:
		// CHỈ nhận "đã đeo được phi phong" là một nấc.
		//
		// Không lấy mốc thời gian của lượt kết thúc gần nhất làm dấu vân tay, dù
		// nó đổi liên tục và nhìn thì giống như đang có tiến triển. Một chuỗi
		// thử-lại-rồi-hỏng lặp vô hạn cũng đổi mốc đó mỗi vòng, và đồng hồ hết
		// hạn sẽ không bao giờ chạm đáy — đúng cái bẫy "đếm vòng lặp X→X là tiến
		// triển".
		equipped, known := b.mantleWorn()
		if !known {
			return 0, false
		}
		if equipped {
			return 1, true
		}
		return 0, true
	case progressionWaveBook:
		if b.planner == nil {
			return 0, false
		}
		return uint64(b.planner.bookLevel)<<8 | uint64(b.planner.bookFailedLevel), true
	case progressionWaveFormation:
		if b.planner == nil {
			return 0, false
		}
		return uint64(b.planner.formationLevel)<<8 | uint64(b.planner.formationFailedLevel), true
	case progressionWaveCraftEquip:
		if !snapshot.Equipment.Meta.Known || !snapshot.Crafting.Meta.Known {
			return 0, false
		}
		// Mỗi món mặc vào đổi tổng id, mỗi ô lấp đầy giảm danh sách ô thiếu.
		mark := uint64(len(snapshot.Crafting.CurrentLevelMissingSlots))
		for _, entry := range snapshot.Equipment.Worn {
			mark = mark*31 + uint64(entry.Item.ID)
		}
		return mark, true
	case progressionWaveForge:
		if !snapshot.Equipment.Meta.Known || !snapshot.Inventory.Meta.Known {
			return 0, false
		}
		// Mỗi bậc cường hoá thành công đổi tổng bậc; mỗi lượt đổi huyền tinh đổi
		// tổng số viên trong túi.
		mark := uint64(0)
		for _, entry := range snapshot.Equipment.Worn {
			mark += uint64(entry.Item.Enhance)
		}
		mark <<= 24
		for level := range snapshot.Inventory.Crystals.Bound {
			mark += snapshot.Inventory.Crystals.Bound[level] +
				snapshot.Inventory.Crystals.Unbound[level]
		}
		return mark, true
	default:
		return 0, false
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
	stage, since := recallProgressionWaveStage(b.role)
	if stage == 0 {
		stage = progressionWaveMantleFirst
		since = time.Time{}
	}
	b.setProgressionWaveStage(stage, now)
	// Nối lại cả ĐỒNG HỒ, không chỉ số hiệu bước. Xem ghi chú ở
	// progressionWaveMemory: đặt lại mốc mỗi lần vào game làm bước không bao giờ
	// hết hạn được với những nhân vật hay mất kết nối.
	if !since.IsZero() && since.Before(now) {
		b.progressionWaveStageSince = since
	}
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
	rememberProgressionWaveStage(b.role, stage, now)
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
		// [FIX_INFO_COMPLETION_PROOF 2026-09-08] Bước từng timeout vẫn phải
		// có bằng chứng hoàn tất trước khi đóng cổng info.
		for _, required := range []progressionWaveStage{progressionWaveMantleFirst, progressionWaveBook, progressionWaveFormation} {
			if !b.progressionWaveStageTerminal(required, stageSince, snapshot, now) {
				return false
			}
		}
		if pending, _ := b.currentEquipmentWorkPending(snapshot); pending {
			return false
		}
		// [FIX_INFO_COMPLETION_ESCAPE 2026-09-08] KHÔNG hỏi hourlyChainBlocked ở
		// đây. Nó là cổng CHU KỲ (Du Long trong ngày + mốc kiểm túi 3 giờ), tức
		// nó đóng theo lịch chứ không theo việc còn dở; đưa nó vào điều kiện
		// terminal biến một mốc DB chưa ghi được thành cấm hoàn tất info vĩnh
		// viễn — đúng vòng khoá mà FIX_HOURLY_CHAIN_SELF_LOCK 06/09 đã gỡ.
		// Du Long thì vẫn hỏi: nó là một bậc thật của chuỗi.
		if b.forge != nil && !b.forgeWorkSettled(snapshot, now) || !b.youlongSettledForDay() {
			return false
		}
		if !b.config.allowsTask(taskCapabilityMantle) {
			return true
		}
		return b.mantleSecondRunSucceeded(stageSince) && !b.mantleUpgradeDue(snapshot)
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

// progressionWaveAllowsSkillPlanner mở cửa cho SkillPlanner từ bước bí kíp TRỞ
// ĐI, không phải ĐÚNG hai bước bí kíp và trận pháp.
//
// Dấu bằng cũ làm hai thước đo lệch nhau. Bước bí kíp chỉ sống 120 giây, trong
// khi một lần mua hụt hẹn thử lại sau skillPlannerBookRetryDelay = 2 phút (và
// skillPlannerBookGateRetry = 10 phút khi server từ chối). Nghĩa là planner
// LUÔN mất cửa trước khi tới lượt thử lại đầu tiên, và sau đó không bao giờ
// được vào lại. Đo trên log 25/08/2026: 83 nhân vật báo event_manual_missing,
// kênh cấp phát server không hề có một lượt cấp mật tịch (0 dòng Detail
// "1,14,*"), và EnyaGeil tới dòng cuối vẫn trống ô bí kíp.
//
// Mở "từ bước này trở đi" đúng với nguyên tắc đã ghi ở progressionWaveTaskBlock:
// đi tiếp chỉ MỞ thêm việc, không đóng việc nào đang dở.
func (b *Bot) progressionWaveAllowsSkillPlanner() bool {
	if b == nil || b.progressionWaveStage == 0 {
		return false
	}
	return b.progressionWaveStage >= progressionWaveBook
}

func (b *Bot) progressionWaveAllowsMantleController() bool {
	if b == nil || b.progressionWaveStage == 0 {
		return false
	}
	return b.progressionWaveStage == progressionWaveMantleFirst ||
		b.progressionWaveStage >= progressionWaveMantleSecond
}

func (b *Bot) progressionWaveCraftExhaustive() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage == progressionWaveCraftEquip
}

func (b *Bot) progressionWavePersonalWorkSettled() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage == progressionWaveComplete
}

// [FIX_HOME_RETURN_SETTLE_SCOPE 2026-09-08] progressionWaveOnboardingSettled là
// MỐC RIÊNG cho cổng "về thôn", tách khỏi mốc của cổng luyện công.
//
// Vì sao phải tách: bản 2026-09-08 nâng progressionWavePersonalWorkSettled từ
// ">= youlong" lên "== complete" để bắt nhân vật cường hoá xong mới đi train.
// Đúng cho cổng train, nhưng nó cũng là ruột của onboardingProgressionBlocked,
// mà hàm đó là CHÌA KHOÁ MỞ CỬA cho RETURN_TO_HOME_MAP: home_return.go:370 bỏ
// qua cổng training_route_owns_destination, và :403 bỏ qua cả khoảng lặng 45
// giây homeReturnMapSettle, khi onboardingProgressionBlocked() trả true.
//
// Hệ quả nếu để chung một mốc: mọi nhân vật chưa "complete" — tức gần như cả
// hạm đội trong cả tiếng đầu — đều mở sẵn cửa cho chuyến về thôn giật khỏi bãi
// luyện. Chú thích ngay tại home_return.go:387-397 đã đo đúng vòng này:
// "tuyến luyện cấp kéo ra bãi, vừa tới nơi thì RETURN_TO_HOME_MAP kéo về thôn,
// và vì bãi luyện với thôn nhà nằm trên hai GameServer khác nhau nên mỗi vòng
// là hai phiên TCP mới."
//
// Đo trên log 2026-09-07 (bản CŨ, mốc còn là ">= youlong"): 168 lượt
// onboarding_safe_zone_recovery_due + 66 lượt idle_home_return_due, và Kitana
// (3ec62f8435cd) dính 5 lần SOAK_SESSION_END reason=gs_exchange trong 8 phút
// (123s, 34s, 22s, 133s, 36s) — một trong số đó cắt ngang đúng lượt
// FORGE_STATION_PROBE_REQUESTED lúc 20:04:15. Nâng mốc lên "complete" chỉ làm
// cửa đó mở rộng hơn.
//
// Câu hỏi của cổng về thôn là "nhân vật đã có đồ để sống ngoài bãi chưa",
// KHÔNG phải "đã cường hoá xong chưa", nên nó giữ nguyên mốc cũ.
func (b *Bot) progressionWaveOnboardingSettled() bool {
	return b != nil && b.progressionWaveStage != 0 &&
		b.progressionWaveStage >= progressionWaveYoulong
}

// onboardingProgressionBlocked là cổng khởi tạo dành cho CHIẾN ĐẤU và di
// chuyển (phase6_cast, phase6_buff, phase6_combat_controller, home_return).
//
// [FIX_WAIT_READY_KHONG_CHAN_DANH 2026-09-03] Bước wait_ready KHÔNG được nằm
// trong cổng này.
//
// wait_ready chỉ là quãng ĐANG CHỜ NHÌN ảnh chụp nhân vật: nó không gửi gói và
// không quyết định gì (xem Onboarder.WaitingForSnapshot). Với một nhân vật mới
// thì đúng là chưa đánh được — nhưng chặn nó là thừa, vì chính luật game đã
// chặn: nhân vật chưa nhập môn không có chiêu để thi triển và không PK được.
// Với một nhân vật ĐÃ chơi xong từ trước và chỉ vừa đăng nhập lại, đây là vài
// giây chờ gói, mà bot lại đứng im suốt quãng đó.
//
// Vì sao nó quan trọng hơn vẻ ngoài: mỗi lần đổi phiên là một lần vào lại bước
// này. Log 03/09/2026 (300 nhân vật, 23 phút) có 1.139 lần ONBOARD_ARMED —
// gần 4 lần mỗi nhân vật — 299/300 nhân vật đổi phiên ít nhất một lần, và ở ảnh
// chụp BOT_STATS cuối cùng có 232/300 nhân vật còn ở onboard_phase=wait_ready.
// Hệ quả đo được: 781 dòng PK_IDLE mang block_reason=onboarding_active.
//
// Client gốc không có khái niệm khởi tạo nào cả: đăng nhập lại là đánh tiếp.
func (b *Bot) onboardingProgressionBlocked() bool {
	if b == nil || b.onboarder == nil || !b.onboarder.BlocksProgression() {
		return false
	}
	if b.onboarder.WaitingForSnapshot() {
		return false
	}
	// [FIX_HOME_RETURN_SETTLE_SCOPE 2026-09-08] Dùng mốc nhập môn, không dùng
	// mốc cường hoá — xem progressionWaveOnboardingSettled.
	return !b.progressionWaveOnboardingSettled()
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

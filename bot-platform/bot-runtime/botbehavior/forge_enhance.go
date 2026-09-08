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
	// forgeEnhancementSliceYield là quãng nghỉ SAU KHI một món đã lên tới mốc của
	// lượt này, không phải sau mỗi N lần cường hoá.
	//
	// Chốt cũ là "cứ 3 lần thay đổi thì nghỉ 15 giây", và nó cắt ngang giữa món:
	// mỗi lần nghỉ, làn vật phẩm được nhả, task ENHANCE_EQUIPMENT về COOLDOWN, MOVE
	// thắng lượt và bot đi lang thang rồi mới quay lại. Đo trên log 17/08/2026:
	// trung vị giữa hai lần cường hoá của cùng nhân vật là 176,7 giây (p90 375 s),
	// mỗi nhân vật chỉ nhích được 3,7 mức trong 26 phút.
	//
	// 2 giây là đủ cho ảnh chụp túi đồ lắng xuống; ngân sách khung hình cho phép:
	// sau khi vá D1 của Phase 8, cả phiên 38 phút chỉ mất 1.161 khung trên 9
	// GameServer, và 6 gai lớn nhất đều thuộc lúc GS khởi động, không phải lúc bot
	// làm việc.
	forgeEnhancementSliceYield = 2 * time.Second
	// forgeEnhancementSliceLimit là chốt an toàn cho MỘT món: nếu một món cần quá
	// nhiều bước liên tiếp (đổi đá + cường hoá xen kẽ) thì vẫn phải nhường lượt để
	// cầu ops không bị một nhân vật chiếm. 24 bước phủ trọn đường +0 → +12 kể cả
	// khi mỗi mức tốn một lần đổi ngũ hành hồn thạch.
	//
	// 18/08/2026 (đợt 1): nâng 24 → 36 cùng nhịp với bot_operations.lua
	// nMaxPerPoll 32 → 48. Hai con số phải đi cùng nhau: nới lượt của một nhân
	// vật mà không nới sức rút của cầu ops thì chỉ dồn thêm dòng vào bot_ops.tsv
	// rồi chạm trần, đúng cái bẫy mà chú thích trên đã mô tả.
	//
	// 18/08/2026 (đợt 2): nâng tiếp 36 → 54 (gấp 1,5 lần) cùng với nMaxPerPoll
	// 48 → 72 và nMaxWorkPerPoll 144 → 216. Đo trên log phiên 14:26–15:00: cả 9
	// GameServer cộng lại chỉ mất 200–320 khung hình trong 33 phút và phần lớn
	// là cụm lúc khởi động; không có một dòng "admin bridge saturated" nào. Tức
	// là trần cũ không phải trần của máy, nó là trần ta tự đặt.
	//
	// 18/08/2026 (đợt 3): nâng tiếp 54 → 81, lại gấp 1,5 lần, đi cùng
	// ItemActionsPerSecond 150 → 225 và nMaxPerPoll 72 → 108. Log phase12
	// (15:45–16:04) cho 350 mẫu LostFps với 161 mẫu bằng 0 và toàn bộ phần đuôi
	// nặng nằm trong 25 giây đầu; từ 15:45:30 trở đi cao nhất là 8.
	//
	// 19/08/2026: HẠ 81 → 54, đúng 1,5 lần, theo yêu cầu vận hành "giảm luồng
	// nhân vật cường hoá cùng lúc xuống 1,5 lần để an toàn ở mức ~300 bot". Đây
	// là bước lùi trọn vẹn về đợt 2 và phải đi cùng ba con số còn lại:
	// ItemActionsPerSecond 225 → 150, ItemBudgetPerSecond 90 → 60 và
	// bot_operations.lua nMaxPerPoll 108 → 72 / nMaxWorkPerPoll 324 → 216. Hạ lẻ
	// một con số chỉ dời nút thắt sang chỗ khác chứ không giảm tải.
	//
	// Số đo của phase14 (18/08/2026 21:58–22:30, 282 nhân vật): 1.138 mẫu
	// LostFps, 544 mẫu bằng 0, mức nền 3–6, và chỉ 23 mẫu vượt 10 — ba mẫu lớn
	// nhất (130, 100, 87) đều thuộc cụm khởi động GS lúc 21:59. Tức mức đợt 3
	// CHƯA chạm ngưỡng "8–10 đều đặn" ghi ở ItemActionsPerSecond; lần hạ này là
	// biên an toàn cho quy mô 300 bot chứ không phải bắt buộc theo số đo.
	forgeEnhancementSliceLimit = 54
	// forgeEnhancementStationHold là đáy thời gian cho việc GIỮ quầy Dã Luyện khi
	// vẫn còn kế hoạch cường hoá. Mốc được làm mới sau mỗi bước thành công, nên
	// một nhân vật còn huyền tinh và còn món để đập sẽ ở lại quầy làm cho xong.
	// Chỉ khi kẹt thật — còn kế hoạch nhưng suốt quãng này không nhích nổi một
	// bước — thì mới nhả quầy, để "làm cho xong" không biến thành "đứng chết".
	forgeEnhancementStationHold  = 6 * time.Minute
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
	if c.stationProbeRetryAt.After(retryAt) {
		retryAt = c.stationProbeRetryAt
	}
	return retryAt
}

// recordEnhancementMutation đếm các bước của LƯỢT ĐANG LÀM và chỉ nhường lượt ở
// ranh giới giữa hai món.
//
// "Ranh giới giữa hai món" = kế hoạch kế tiếp nhắm vào một trang bị khác, hoặc
// không còn kế hoạch nào. Cắt ở đó thì một món đã bắt đầu chắc chắn được làm cho
// xong tới mốc của lượt, đúng yêu cầu "đã cường hoá là phải làm cho xong".
func (c *ForgeController) recordEnhancementMutation(now time.Time, operation string) {
	if c == nil {
		return
	}
	c.enhanceSliceMutations++
	c.enhanceSliceItemID = c.enhancePlan.equipmentID
	// Có tiến triển: gia hạn quyền giữ quầy.
	c.enhanceStationHoldSince = now
	overBudget := c.enhanceSliceMutations >= forgeEnhancementSliceLimit
	if !overBudget && c.enhancementItemUnfinished() {
		// Vẫn cùng một món và còn bước tiếp: không nghỉ, không nhả nhịp.
		return
	}
	mutations := c.enhanceSliceMutations
	c.enhanceSliceMutations = 0
	c.enhanceSliceItemID = 0
	c.enhanceYieldUntil = now.Add(forgeEnhancementSliceYield)
	c.logEvent("FORGE_ENHANCEMENT_SLICE_YIELD", "operation", operation,
		"mutations", mutations, "over_budget", overBudget,
		"yield_seconds", int(forgeEnhancementSliceYield.Seconds()))
}

// enhancementItemUnfinished cho biết bước kế tiếp có còn nhắm vào ĐÚNG món vừa
// thao tác hay không.
//
// Cố ý đọc lại kế hoạch từ ảnh chụp túi đồ thay vì nhớ mốc mục tiêu: nguồn sự
// thật duy nhất về "món này còn thiếu mấy mức" là planNextEnhancementAction, và
// nó cũng là bên quyết định thứ tự ưu tiên.
func (c *ForgeController) enhancementItemUnfinished() bool {
	if c == nil || c.inventory == nil || c.enhanceSliceItemID == 0 {
		return false
	}
	action, ok := planNextEnhancementAction(c.inventory.Snapshot())
	if !ok {
		return false
	}
	switch action.kind {
	case enhancementActionApply:
		return action.enhance.equipmentID == c.enhanceSliceItemID
	case enhancementActionExchange:
		// Đổi ngũ hành hồn thạch là bước phụ thuộc của chính món đang làm: bảng
		// nguyên liệu thiếu đá cấp nào thì nó đổi cấp đó. Coi là cùng một món.
		return true
	default:
		return false
	}
}

// WorkPending cho biết bộ điều khiển rèn còn việc ở quầy Dã Luyện hay không, KỂ
// CẢ khi đang trong quãng nghỉ giữa hai bước.
//
// Task MOVE dùng hàm này để không giành lượt đi lang thang trong lúc còn dở
// việc. Quãng nghỉ là để cầu ops thở, không phải để bot bỏ quầy mà đi.
func (c *ForgeController) WorkPending(now time.Time) bool {
	if c == nil {
		return false
	}
	if c.Active() || c.InFlight() || c.AwaitingSnapshot() {
		return true
	}
	if c.inventory == nil || c.operations == nil {
		return false
	}
	// [FIX_PERSONAL_WORK_DEPARTURE 2026-09-09] Không giữ chân vì kế hoạch
	// đã bị từ chối/suppressed; chỉ giữ lượt còn khả năng tiếp tục thực tế.
	if c.enhanceStateSuppressed(c.inventory.Snapshot(), now) {
		return false
	}
	// Bậc thang lùi THẬT (enhanceRetryAt/exchangeRetryAt sau một lần server từ
	// chối, tối thiểu 5 phút) KHÔNG được giữ bot đứng im: đó là lúc quầy không
	// dùng được, không phải lúc còn dở việc. Chỉ quãng nghỉ giữa hai bước của
	// chính lượt này mới tính.
	//
	// Không có chốt này thì một lần suppressEnhance làm bot đóng băng 5 phút ở
	// quầy — đổi một lỗi ("làm một món rồi đi") thành một lỗi khác ("đứng chết").
	if c.workflowBackoffBeyondSlice(now) {
		return false
	}
	if c.enhanceSliceItemID != 0 && c.enhancementItemUnfinished() {
		return true
	}
	// Còn BẤT KỲ kế hoạch cường hoá nào — kể cả khi nó đã nhắm sang món khác —
	// thì vẫn là còn việc ở quầy.
	//
	// Bản trước chỉ giữ chỗ trong đúng quãng nghỉ forgeEnhancementSliceYield (2
	// giây); hết quãng đó là WorkPending trả false dù túi còn đầy huyền tinh và
	// còn cả loạt món chưa đập. MOVE thắng lượt ngay tại ranh giới giữa hai món,
	// nên nhân vật đập xong MỘT món là bỏ quầy đi rồi phải quay lại — đúng hiện
	// tượng quan sát được. Yêu cầu là "đã cường hoá là phải làm cho xong", nên
	// ranh giới đúng để nhả quầy là "hết kế hoạch", không phải "hết một món".
	_, planned := planNextEnhancementAction(c.inventory.Snapshot())
	if !planned {
		// Hết việc: trả mốc về 0 để lượt sau tính lại từ đầu.
		c.enhanceStationHoldSince = time.Time{}
		return false
	}
	// Đáy chống đứng chết: còn kế hoạch nhưng suốt forgeEnhancementStationHold
	// không nhích được bước nào thì nhả quầy. Mốc được gia hạn ở
	// recordEnhancementMutation sau mỗi bước thành công.
	//
	// Khởi tạo ngay tại đây chứ không ở startEnhance: kế hoạch có thể tồn tại
	// trong lúc startEnhance chưa chạy được (trọng tài bận, trạm chưa xác thực),
	// và một mốc bằng 0 sẽ làm nhánh đáy không bao giờ kích hoạt — tức giữ quầy
	// vĩnh viễn, đúng cái lỗi mà đáy này sinh ra để chặn.
	if c.enhanceStationHoldSince.IsZero() {
		c.enhanceStationHoldSince = now
		return true
	}
	return now.Sub(c.enhanceStationHoldSince) < forgeEnhancementStationHold
}

// workflowBackoffBeyondSlice đúng khi hạn chờ đang hiệu lực dài hơn quãng nghỉ
// giữa hai bước, tức nó đến từ một lần thất bại chứ không từ nhịp cắt lượt.
func (c *ForgeController) workflowBackoffBeyondSlice(now time.Time) bool {
	limit := now.Add(forgeEnhancementSliceYield)
	return c.enhanceRetryAt.After(limit) || c.exchangeRetryAt.After(limit) ||
		c.stationProbeRetryAt.After(limit)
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
		// Một món KHÔNG BAO GIỜ lập được kế hoạch thì bỏ qua món đó, không bỏ
		// cả kế hoạch.
		//
		// Hai lỗi này không phải "thiếu đá": chúng nói rằng chi tiết trang bị
		// không có dòng nào trong ma trận, hoặc dòng chuẩn của nó bị chính chốt
		// chống phí vật liệu của server từ chối. Chờ thêm bao lâu cũng không đổi
		// được kết quả. Bản cũ `return false` ở đây nên đúng một món hỏng là
		// TOÀN BỘ các món phía sau không bao giờ được đập nữa.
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
		// Túi ĐỦ GIÁ TRỊ để nuôi món này: giữ nguyên chính sách dồn tài nguyên.
		// Đổi đá tiến tới đúng cấp đang thiếu, và KHÔNG chuyển sang món rẻ hơn —
		// tiêu huyền tinh cấp cao vào đôi giày trong lúc vũ khí đang chờ là sai.
		if crystalExchangeValue(totals) >= crystalExchangeValue(needed) {
			if request, ready := exchangeTowardMissingCrystal(counts, totals, needed); ready {
				return enhancementAction{kind: enhancementActionExchange, exchange: request}, true
			}
			// KHÔNG dựng được lệnh đổi cho món NÀY thì đi tiếp món sau, đừng bỏ
			// dở cả vòng quét.
			//
			// "Đủ giá trị" chỉ nói tổng đá trong túi quy đổi ra là đủ; nó không
			// hứa rằng exchangeTowardMissingCrystal ghép được đúng cấp còn thiếu
			// từ những cấp đang có. Một túi lẻ — HT9 x1, HT8 x4, HT5 x7 — rơi
			// đúng vào khe đó: tổng thì đủ, mà không cấp nào ghép lên được cấp
			// đang cần cho món đứng đầu danh sách.
			//
			// Bản trước trả về ngay tại đây, nên MỘT món không ghép được là khoá
			// luôn chín món còn lại, và ENHANCE_EQUIPMENT khai
			// no_enhancement_plan trong khi túi vẫn đầy huyền tinh. Đó là mục 14
			// của báo cáo vận hành: "TưĐồNam còn dư quá nhiều Huyền tinh mà login
			// lại không tự hoàn thành info. HT9 x1, HT8 x4, HT5 x7".
			//
			// Nhánh "không đủ giá trị" ngay dưới đã continue vì đúng lý do này;
			// hai nhánh phải hành xử giống nhau.
			continue
		}
		// Túi KHÔNG đủ giá trị để nuôi món này, kể cả sau khi đổi. Chờ ở đây là
		// chờ vô hạn: huyền tinh chỉ về từ việc đi đánh, mà nhân vật thì đang
		// đứng ở quầy Dã Luyện vì vẫn còn kế hoạch. Đi tiếp xuống món sau để số
		// đá ĐANG CÓ được dùng, thay vì nằm chết trong túi.
		//
		// Đo trên log 30/08/2026: TiểuVũ chỉ đưa được 4/10 ô lên +12, Tarnak
		// 5/10, ENHANCE_EQUIPMENT vào NOT_APPLICABLE với
		// block_reason=no_enhancement_plan 10 lần, trong khi túi vẫn còn HT6 x7,
		// HT7 x5, HT8 x5, HT9 x2. Đó là "còn rất nhiều huyền tinh mà không
		// cường hoá".
		continue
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
	status, detail, tracking := inspectAdminOperation(c.operations, c.enhanceRequest)
	if tracking != adminOperationTrackingReceipt {
		if tracking == adminOperationTrackingMissing && deadlineReached(now, c.enhanceReceiptDeadline) {
			c.suppressEnhance(now, "enhance_direct_receipt_timeout", c.inventory.Snapshot())
		}
		return
	}
	if status != "OK" {
		if forgeStationRejection(detail) {
			retryAt := c.rejectForgeStation(now, detail)
			c.deferEnhanceAtStation(now, "enhance_direct_station_rejected: "+detail, retryAt)
			return
		}
		c.suppressEnhance(now, "enhance_direct_rejected: "+detail, c.inventory.Snapshot())
		return
	}
	c.recordStationProof(now)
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
		// [GAMESTATE 2026-09-05] Server đã phản ánh mức cường hóa mới — ghi dấu
		// theo GIỜ để chu kỳ 3 tiếng tính từ đây; phi phong được đổi SAU cường
		// hóa theo luồng mantle.
		if c.config.Role != "" {
			gameStateMarkHourly(c.config.Role, "last_enhance_at", now)
		}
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
	// Lượt cắt theo món kết thúc ở đây: món đang làm đã bỏ. Không xoá thì
	// WorkPending còn báo "đang dở việc" và task MOVE bị chặn suốt bậc thang lùi.
	c.enhanceSliceMutations = 0
	c.enhanceSliceItemID = 0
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

// deferEnhanceAtStation handles a location-proof rejection before the server
// mutates equipment. Keep the current item slice, but release the item lane so
// movement can establish a fresh station proof after the short station backoff.
func (c *ForgeController) deferEnhanceAtStation(now time.Time, reason string, retryAt time.Time) {
	c.logError("FORGE_ENHANCE_STATION_DEFERRED", "reason", reason,
		"request_id", c.enhanceRequest,
		"equipment_id", c.enhancePlan.equipmentID,
		"target", c.enhancePlan.targetEnhance,
		"retry_at", retryAt.Format(time.RFC3339Nano))
	c.enhanceRetryAt = retryAt
	c.reset()
	c.arbiter.Release(forgeOwner)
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

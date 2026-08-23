// skill_solver.go — Bộ giải phân bổ điểm kỹ năng (SkillSolver), hàm thuần.
//
// Spec: docs/phase6/03-cong-diem-ky-nang.md §2.
//
// Solver KHÔNG gửi gói, KHÔNG đọc đồng hồ, KHÔNG đọc trạng thái nào ngoài
// những thứ được truyền vào. Cùng đầu vào và cùng build_version phải cho cùng
// PlanHash — nhờ vậy kế hoạch kiểm chứng được ngoài môi trường chạy, và một
// phiên bị đứt giữa chừng nối lại được mà không cần đoán.
package botbehavior

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"kiemthe/bot-platform/bot-runtime/gsfightplan"
)

// SkillPlanBlockReason là lý do kế hoạch dừng sớm hơn mục tiêu đầy đủ.
type SkillPlanBlockReason string

const (
	// SkillPlanBlockedNone nghĩa là kế hoạch hoàn chỉnh: mọi ô đạt target.
	SkillPlanBlockedNone SkillPlanBlockReason = ""
	// SkillPlanBlockedInsufficientPoints nghĩa là hết điểm trước khi đạt đủ
	// target. Đây là trạng thái BÌNH THƯỜNG của nhân vật thấp cấp và của nhánh
	// Nga My Phụ Trợ (5:2) — không phải lỗi (spec 03 §2.2, §4.2).
	SkillPlanBlockedInsufficientPoints SkillPlanBlockReason = "ALLOC_BLOCKED_INSUFFICIENT_POINTS"
	// SkillPlanBlockedRouteUnsupported nghĩa là nhánh không có chính sách trong
	// skill-builds.csv — bot không cộng điểm, không giao tranh (spec 03 §4).
	SkillPlanBlockedRouteUnsupported SkillPlanBlockReason = "ALLOC_BLOCKED_ROUTE_UNSUPPORTED"
)

// SkillPlanBuildVersion là phiên bản bảng xây dựng mà solver đang áp dụng.
// Nâng phiên bản này có chủ ý là một kích hoạt hợp lệ để chạy lại tẩy tủy +
// phân bổ (spec 03 §3.2). Tham gia vào PlanHash.
const SkillPlanBuildVersion = "phase6-build-v2-emy107-cap1"

// SkillPointStep là một lần bấm cộng đúng 1 điểm vào một kỹ năng.
type SkillPointStep struct {
	Slot      uint8
	SkillID   int32
	FromLevel int32
	ToLevel   int32
}

// SkillPlan là kết quả của solver: cần tiêu bao nhiêu điểm, vào ô nào, theo
// thứ tự nào.
type SkillPlan struct {
	Faction     uint8
	Route       uint8
	RouteKey    string
	PlayerLevel uint8
	Quest110    bool
	// Desired là cấp cuối cùng mỗi kỹ năng sẽ đạt nếu thi hành hết Steps.
	// Khi bị chặn vì thiếu điểm, Desired phản ánh kế hoạch MỘT PHẦN.
	Desired map[int32]int32
	// Steps là chuỗi cộng điểm theo thứ tự gửi (fixed_priority tăng dần:
	// phần quan trọng nhất tiêu trước — spec 03 §3.6).
	Steps []SkillPointStep
	// PlanHash băm canonical của toàn bộ kế hoạch.
	PlanHash string
	Blocked  SkillPlanBlockReason
}

// legalItem là một ô kỹ năng hợp lệ trong nhánh, kèm chính sách.
type legalItem struct {
	build   gsfightplan.BuildRule
	catalog gsfightplan.RouteSkill
	// tier là true khi ô mang DynamicAttackTier: nhận phần dư theo slot giảm
	// dần sau khi mọi ưu tiên cố định xong (spec 03 §2.2).
	tier bool
}

// SolveSkillPlan phân bổ điểm kỹ năng cho một nhân vật.
//
// Đầu vào: môn phái, hệ phái, cấp nhân vật, đã xong nhiệm vụ cấp 110 chưa,
// cấp THẬT từng kỹ năng (gói 217 — không giả định 0), điểm còn lại THẬT
// (217 sub 6). Solver dùng cấp thật chứ không giả định 0 nhờ vậy cùng một
// solver chạy được cả sau khi tẩy tủy (mọi cấp = 0) lẫn khi nối lại phiên đứt
// giữa chừng (một số kỹ năng đã có điểm).
func SolveSkillPlan(data *gsfightplan.Data, faction, route uint8, playerLevel uint8,
	quest110Done bool, currentLevels map[int32]int32, currentPoints int32) SkillPlan {
	// TODO(SKILL-MATRIX-USER-REVIEW): The current allocation matrix is known to
	// need revision. Before changing targets, priorities, slot ordering, or the
	// generated Builds/Catalog inputs used here, stop and ask the user for the
	// replacement skill matrix. Do not infer or redesign that matrix locally.

	plan := SkillPlan{
		Faction:     faction,
		Route:       route,
		RouteKey:    fmt.Sprintf("%d:%d", faction, route),
		PlayerLevel: playerLevel,
		Quest110:    quest110Done,
		Desired:     make(map[int32]int32),
	}
	if data == nil {
		data = gsfightplan.Canonical()
	}

	// Lọc danh sách hợp lệ theo spec 03 §2.2 bước 1:
	//   source_valid && !is_exp_skill && req_level <= playerLevel
	//   && (slot != 11 || quest110Done) && fixed_priority != 999
	// (source_valid và is_exp_skill đã được lọc khi sinh dữ liệu; ở đây chỉ
	// cần lại req_level, ô 11 và 999.)
	var items []legalItem
	for _, build := range data.Builds {
		if build.RouteKey != plan.RouteKey || build.FixedPriority == 999 ||
			build.ReqLevel > playerLevel {
			continue
		}
		var catalog gsfightplan.RouteSkill
		for _, entry := range data.Catalog {
			if entry.RouteKey == plan.RouteKey && entry.SkillID == build.SkillID {
				catalog = entry
				break
			}
		}
		if catalog.SkillID == 0 || !catalog.SourceValid {
			continue
		}
		if catalog.Slot == 11 && !quest110Done {
			continue
		}
		items = append(items, legalItem{build: build, catalog: catalog,
			tier: build.DynamicAttackTier})
	}
	if len(items) == 0 {
		plan.Blocked = SkillPlanBlockedRouteUnsupported
		return plan
	}

	// Bước 2: kẹp mọi mục tiêu theo trần cấp mà server cho phép.
	legalCapFor := func(item legalItem) int32 {
		cap := int32(item.build.MaxLevel)
		if ceiling := int32(playerLevel) - int32(item.build.ReqLevel) + 1; ceiling < cap {
			cap = ceiling
		}
		return cap
	}
	fixedTargetFor := func(item legalItem) int32 {
		target := legalCapFor(item)
		if item.build.FixedTarget > 0 && int32(item.build.FixedTarget) < target {
			target = int32(item.build.FixedTarget)
		}
		return target
	}

	// Cấp kỹ năng MÔ PHỎNG bắt đầu từ cấp THẬT (spec 03 §2.2 bước 4).
	simulated := make(map[int32]int32, len(currentLevels))
	for skillID, level := range currentLevels {
		simulated[skillID] = level
	}
	simulatedPoints := currentPoints

	// Ghi nhớ thứ tự ổn định (thứ tự dòng trong CSV) để thứ tự step lặp lại
	// y hệt qua các lần chạy — điều kiện cần để PlanHash bền vững.
	order := make([]int, 0, len(items))
	for index := range items {
		order = append(order, index)
	}

	// addSteps cộng điểm mô phỏng từng bước tới target; hết ngân sách giữa
	// chừng là blocked-insufficient (BÌNH THƯỜNG với nhân vật thấp cấp —
	// spec 03 §4.2), kế hoạch dừng ở phần đã xong.
	addSteps := func(target int32, step SkillPointStep) bool {
		skillID := step.SkillID
		simulatedLevel := simulated[skillID]
		// Desired phải ghi cả skill không cần thêm step. Nếu không,
		// bảng đã khớp sẽ bị hiểu là desired=0 và kích hoạt tẩy lặp.
		if simulatedLevel >= target {
			plan.Desired[skillID] = target
			return true
		}
		plan.Desired[skillID] = simulatedLevel
		for simulatedLevel < target {
			if simulatedPoints <= 0 {
				plan.Blocked = SkillPlanBlockedInsufficientPoints
				return false
			}
			step.FromLevel = simulatedLevel
			step.ToLevel = simulatedLevel + 1
			plan.Steps = append(plan.Steps, step)
			// Desired phải điền NGAY theo từng step — các lối ra sớm (hết
			// điểm) cũng phải để lại bản đồ desired MỘT PHẦN, nếu không
			// VERIFY_DIGEST sẽ thấy level > desired=0 và tưởng lệch.
			plan.Desired[step.SkillID] = step.ToLevel
			simulatedLevel++
			simulated[skillID] = simulatedLevel
			simulatedPoints--
		}
		return true
	}

	// Đợt 10: MỌI ô hợp lệ (cả ô tier) mỗi ô được 1 điểm — "mọi kỹ năng đều
	// có 1 điểm". Đối chiếu ví dụ spec 03 §2.3: p10 = đúng 12 điểm, gồm cả
	// 59/62/66 là ô tier. Thứ tự slot tăng dần, nhất quán với đợt dư.
	sort.SliceStable(order, func(left, right int) bool {
		return items[order[left]].catalog.Slot < items[order[right]].catalog.Slot
	})
	for _, index := range order {
		item := items[index]
		if !addSteps(1, SkillPointStep{Slot: item.catalog.Slot, SkillID: item.build.SkillID}) {
			plan.PlanHash = HashSkillPlan(plan)
			return plan
		}
	}

	// Các đợt fixed sau sàn chạy theo fixed_priority tăng dần
	// (20 → 30 → 35). Một skill vừa có fixed target vừa thuộc dynamic
	// tier vẫn phải hoàn thành fixed target trước đợt dynamic 40.
	sort.SliceStable(order, func(left, right int) bool {
		return items[order[left]].build.FixedPriority < items[order[right]].build.FixedPriority
	})
	for _, index := range order {
		item := items[index]
		if item.build.FixedPriority <= 10 || item.build.FixedPriority >= 999 {
			continue
		}
		if !addSteps(fixedTargetFor(item), SkillPointStep{Slot: item.catalog.Slot, SkillID: item.build.SkillID}) {
			plan.PlanHash = HashSkillPlan(plan)
			return plan
		}
	}

	// Đợt dynamic: dynamic_priority tăng dần, rồi SLOT GIẢM DẦN trong
	// cùng đợt — ô cao là chiêu mạnh hơn (spec 03 §2.2).
	tierOrder := make([]int, 0, len(order))
	for _, index := range order {
		if items[index].tier {
			tierOrder = append(tierOrder, index)
		}
	}
	sort.SliceStable(tierOrder, func(left, right int) bool {
		leftPriority := items[tierOrder[left]].build.DynamicPriority
		rightPriority := items[tierOrder[right]].build.DynamicPriority
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		return items[tierOrder[left]].catalog.Slot > items[tierOrder[right]].catalog.Slot
	})
	for _, index := range tierOrder {
		item := items[index]
		if !addSteps(legalCapFor(item), SkillPointStep{Slot: item.catalog.Slot, SkillID: item.build.SkillID}) {
			plan.PlanHash = HashSkillPlan(plan)
			return plan
		}
	}

	// Phase dư: số điểm còn lại chảy vào mọi ô hợp lệ chưa đạt trần, theo slot
	// tăng dần. (Ví dụ kiểm chứng spec 03 §2.4: ô 3 Mê Ảnh Tung nhận phần dư.)
	remainder := make([]int, 0, len(order))
	for _, index := range order {
		remainder = append(remainder, index)
	}
	sort.SliceStable(remainder, func(left, right int) bool {
		return items[remainder[left]].catalog.Slot < items[remainder[right]].catalog.Slot
	})
	for _, index := range remainder {
		item := items[index]
		if !addSteps(legalCapFor(item), SkillPointStep{Slot: item.catalog.Slot, SkillID: item.build.SkillID}) {
			plan.PlanHash = HashSkillPlan(plan)
			return plan
		}
	}

	plan.PlanHash = HashSkillPlan(plan)
	return plan
}

// HashSkillPlan băm canonical của kế hoạch (spec 03 §2.2 bước 6):
// identity + build_version + desired + steps đã sắp thứ tự.
func HashSkillPlan(plan SkillPlan) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "skillplan|build=%s|faction=%d|route=%d|level=%d|quest110=%t",
		SkillPlanBuildVersion, plan.Faction, plan.Route, plan.PlayerLevel, plan.Quest110)
	skillIDs := make([]int, 0, len(plan.Desired))
	for skillID := range plan.Desired {
		skillIDs = append(skillIDs, int(skillID))
	}
	sort.Ints(skillIDs)
	builder.WriteString("|desired=")
	for index, skillID := range skillIDs {
		if index > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder, "%d:%d", skillID, plan.Desired[int32(skillID)])
	}
	builder.WriteString("|steps=")
	for index, step := range plan.Steps {
		if index > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder, "%d:%d:%d", step.SkillID, step.FromLevel, step.ToLevel)
	}
	builder.WriteString("|blocked=")
	builder.WriteString(string(plan.Blocked))
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}

// routeSkillLevels trả về cấp thật của từng kỹ năng của một nhánh dưới dạng
// map, kèm danh sách kỹ năng trong nhánh. Dùng cho WAIT_RESET_STATE và
// VERIFY_DIGEST.
func routeSkillIDs(data *gsfightplan.Data, routeKey string) []int32 {
	if data == nil {
		data = gsfightplan.Canonical()
	}
	seen := make(map[int32]struct{})
	var ids []int32
	for _, entry := range data.Catalog {
		if entry.RouteKey != routeKey {
			continue
		}
		if _, exists := seen[entry.SkillID]; exists {
			continue
		}
		seen[entry.SkillID] = struct{}{}
		ids = append(ids, entry.SkillID)
	}
	return ids
}

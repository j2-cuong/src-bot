// skill_point_budget.go — Ngân sách cộng điểm dùng chung cả tiến trình.
//
// Spec: docs/phase6/08-hieu-nang.md §7.
//
// Một nhân vật cấp 120 tiêu 119 gói cộng điểm trong ~15 giây nếu không bị
// chặn (1 gói / 120 ms mỗi bot). Nếu 300 bot cùng lên cấp trong một khoảng
// ngắn thì đỉnh là 300 / 0,12 = 2 500 gói/giây — quá cao. Governor này hạ
// xuống mặc định 60 gói/giây toàn tiến trình; cả đàn 300 bot xong sau
// 300 × 119 / 60 ≈ 10 phút, và trong lúc đó bot vẫn đánh được bằng phân bổ cũ.
package botbehavior

import (
	"sync"
	"time"
)

// SkillPointBudgetPerSecondDefault là mặc định trong spec 08 §7.
const SkillPointBudgetPerSecondDefault = 60

// SkillPointBudget là thùng token dùng chung mọi bot trong tiến trình.
// Mỗi gói cộng điểm tiêu đúng 1 token; hết token thì bot nhịn, không xếp
// hàng — khuôn y hệt OperationLimiter của Phase 5.
type SkillPointBudget struct {
	mu sync.Mutex

	perSecond float64
	tokens    float64
	last      time.Time
}

// NewSkillPointBudget tạo một ngân sách với tốc độ cho trước (gói/giây).
func NewSkillPointBudget(perSecond int) *SkillPointBudget {
	if perSecond < 1 {
		perSecond = SkillPointBudgetPerSecondDefault
	}
	return &SkillPointBudget{
		perSecond: float64(perSecond),
		tokens:    1,
	}
}

// Allow tiêu một token nếu còn. Trả về false nghĩa là chưa tới lượt gửi gói
// cộng điểm — bot phải chờ nhịp sau.
func (budget *SkillPointBudget) Allow(now time.Time) bool {
	if budget == nil {
		return true
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.last.IsZero() {
		budget.last = now
	} else if now.After(budget.last) {
		budget.tokens += now.Sub(budget.last).Seconds() * budget.perSecond
		if budget.tokens > 1 {
			budget.tokens = 1
		}
		budget.last = now
	}
	if budget.tokens < 1 {
		return false
	}
	budget.tokens--
	return true
}

// processSkillPointBudget là bản dùng chung cả tiến trình, tạo một lần.
// Nhiều bot dùng chung nên việc "cả đàn cùng lên cấp" không thể vượt trần.
var processSkillPointBudget = &SkillPointBudget{
	perSecond: SkillPointBudgetPerSecondDefault,
	tokens:    1,
}

// GetProcessSkillPointBudget trả về ngân sách toàn tiến trình. Lần gọi đầu
// tiên chốt tốc độ theo config của phiên đầu — các phiên sau đều dùng chung.
func GetProcessSkillPointBudget(perSecond int) *SkillPointBudget {
	if perSecond < 1 {
		return processSkillPointBudget
	}
	processSkillPointBudget.mu.Lock()
	defer processSkillPointBudget.mu.Unlock()
	if int(processSkillPointBudget.perSecond) != perSecond {
		processSkillPointBudget.perSecond = float64(perSecond)
		processSkillPointBudget.tokens = 1
	}
	return processSkillPointBudget
}

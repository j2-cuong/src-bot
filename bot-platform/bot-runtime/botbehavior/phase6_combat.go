package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsworld"
)

type phase6CombatPlanCacheKey struct {
	now               time.Time
	worldRevision     uint64
	characterRevision uint64
	combatRevision    uint64
	skillRevision     uint64
	equipmentRevision uint64
	teamRevision      uint64
	combatGeneration  uint64
}

type phase6CombatPlanCache struct {
	key            phase6CombatPlanCacheKey
	targetValid    bool
	targetFound    bool
	target         gsworld.Entity
	castValid      bool
	castPlan       Phase6CastPlan
	castStatus     TaskStatus
	castReason     string
	movementValid  bool
	movementPlan   Phase6CastPlan
	movementStatus TaskStatus
	movementReason string
}

func phase6CombatPlanKey(snapshot ServerSnapshot, now time.Time, worldRevision uint64) phase6CombatPlanCacheKey {
	return phase6CombatPlanCacheKey{
		now:               now,
		worldRevision:     worldRevision,
		characterRevision: snapshot.Character.Meta.Revision,
		combatRevision:    snapshot.Combat.ContentRevision,
		skillRevision:     snapshot.Skills.ContentRevision,
		equipmentRevision: snapshot.Equipment.Meta.Revision,
		teamRevision:      snapshot.Organization.Team.Meta.Revision,
		combatGeneration:  snapshot.Character.CombatGeneration,
	}
}

func (cache *phase6CombatPlanCache) matches(key phase6CombatPlanCacheKey) bool {
	return cache != nil && cache.key == key
}

// Phase6CastPlan là kế hoạch thi triển một chiêu do một driver đề xuất.
//
// Phase 6 dùng chung một cast engine cho mọi hoạt động có giao tranh: canary
// hiện tại (skill 21, route 1:1) và về sau boss/BHD/TK/TSH/train. Mỗi hoạt
// động đăng ký một phase6CastDriver; scheduler chọn plan READY duy nhất nên
// không có hai hoạt động gửi chiêu cùng một nhịp.
type Phase6CastPlan struct {
	Driver           string
	SkillID          uint32
	SkillLevel       int32
	RangeMPS         uint32
	IgnoreDistance   bool
	Target           gsworld.Entity
	Packet           []byte
	RequiresDismount bool
}

// phase6CastDriver là nguồn kế hoạch thi triển chiêu thức dùng chung.
//
// Plan phải trả về:
//   - TaskStatusReady cùng plan khi muốn thi triển;
//   - TaskStatusNotApplicable khi hoạt động của driver không cần thi triển;
//   - một trạng thái khác (WaitingData/Parked/Cooldown/FailedSafe) kèm lý do
//     khi bị cổng điều kiện chặn.
//
// Driver là pure function trên snapshot: không gửi gói, không giữ state. Mọi
// thông tin phiên đặt trong Bot để các driver dùng chung.
type phase6CastDriver interface {
	ID() string
	Plan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string)
}

// addPhase6CastDriver đăng ký một nguồn thi triển chiêu thức. Các task hoạt
// động khác gọi hàm này để dùng chung đúng một cast engine; driver READY đầu
// tiên theo thứ tự đăng ký thắng. Cùng ID không đăng ký được hai lần.
func (b *Bot) addPhase6CastDriver(driver phase6CastDriver) {
	if b == nil || driver == nil {
		return
	}
	for _, existing := range b.phase6CastDrivers {
		if existing.ID() == driver.ID() {
			return
		}
	}
	b.phase6CastDrivers = append(b.phase6CastDrivers, driver)
}

// phase6CombatCastPlan chọn plan READY đầu tiên giữa các driver. Nếu chưa
// driver nào READY thì trả về trạng thái của driver bị chặn đầu tiên (để
// scheduler không nói "không có việc" khi thực ra đang chờ dữ liệu).
func (b *Bot) phase6CombatCastPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	if b == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "combat_unconfigured"
	}
	worldRevision := uint64(0)
	if b.world != nil {
		worldRevision = b.world.Revision()
	}
	key := phase6CombatPlanKey(snapshot, now, worldRevision)
	if b.phase6CombatPlanCache.matches(key) && b.phase6CombatPlanCache.castValid {
		cache := &b.phase6CombatPlanCache
		return cache.castPlan, cache.castStatus, cache.castReason
	}
	plan, status, reason := b.phase6CombatCastPlanUncached(snapshot, now)
	cache := &b.phase6CombatPlanCache
	if !cache.matches(key) {
		*cache = phase6CombatPlanCache{key: key}
	}
	cache.castValid = true
	cache.castPlan, cache.castStatus, cache.castReason = plan, status, reason
	return plan, status, reason
}

func (b *Bot) phase6CombatCastPlanUncached(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	blocked := Phase6CastPlan{}
	blockedStatus := TaskStatusNotApplicable
	blockedReason := ""
	hasBlocked := false
	// idleReason giữ lại lý do của driver trả NotApplicable ĐẦU TIÊN.
	//
	// Vì sao cần: NotApplicable của rotation KHÔNG phải lúc nào cũng có nghĩa
	// "hoạt động này không cần đánh". Nó cũng là kết quả khi vòng chiêu chạy hết
	// mà không rule nào qua cổng — ví dụ mục tiêu nằm ngoài tầm mọi chiêu. Bản
	// trước vứt lý do đó đi và trả về "no_phase6_cast_driver_active", một cái
	// tên không nói gì cả. Đo trên log 26/08/2026: 9 trong 35 dòng
	// PK_IDLE_WITH_TARGET mang đúng chuỗi đó — tức đã CÓ địch trong tay mà log
	// vẫn khai là "không có driver nào hoạt động".
	idleReason := ""
	for _, driver := range b.phase6CastDrivers {
		plan, status, reason := driver.Plan(snapshot, now)
		switch status {
		case TaskStatusReady:
			return plan, TaskStatusReady, ""
		case TaskStatusNotApplicable:
			if idleReason == "" && reason != "" {
				idleReason = reason
			}
			continue
		default:
			// A blocked driver commonly returns a zero plan because it has not
			// selected a target yet. Track the status separately; using
			// blocked.Driver as the sentinel would silently turn WaitingData,
			// Parked, or FailedSafe into NotApplicable.
			if !hasBlocked {
				blocked = plan
				blockedStatus = status
				blockedReason = reason
				hasBlocked = true
			}
		}
	}
	if hasBlocked {
		return blocked, blockedStatus, blockedReason
	}
	if idleReason != "" {
		return Phase6CastPlan{}, TaskStatusNotApplicable, idleReason
	}
	return Phase6CastPlan{}, TaskStatusNotApplicable, "no_phase6_cast_driver_active"
}

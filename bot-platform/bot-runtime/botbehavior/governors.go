package botbehavior

import (
	"sync"
	"sync/atomic"
	"time"
)

// GovernorKind phân loại nhóm hành động gửi gói (spec 09 §3.4): mỗi nhóm có
// một thùng token riêng để hoạt động này không đè chết hoạt động kia.
type GovernorKind uint8

const (
	GovernorCombat GovernorKind = iota
	GovernorMovement
	GovernorDialog
	GovernorItem
	GovernorSnapshot
	governorKindCount
)

func (kind GovernorKind) String() string {
	switch kind {
	case GovernorCombat:
		return "combat"
	case GovernorMovement:
		return "movement"
	case GovernorDialog:
		return "dialog"
	case GovernorItem:
		return "item"
	case GovernorSnapshot:
		return "snapshot"
	default:
		return "unknown"
	}
}

// governorBucket là một thùng token theo nhóm hành động.
type governorBucket struct {
	configureMu sync.Mutex
	perSecond   float64
	burst       float64
	interval    atomic.Int64
	tolerance   atomic.Int64
	next        atomic.Int64
}

var processGovernorEpoch = time.Now()

// Governors là bộ 4 thùng token theo nhóm hành động (spec 09 §3.4). Đây là
// lớp hạn mức RIÊNG cho từng nhóm; lớp tổng toàn tiến trình vẫn do
// PacketLimiter trong sender đảm nhiệm. Nil governors là vô hiệu — mọi Allow
// trả true, giữ hành vi cũ khi chưa có số liệu đo lường.
type Governors struct {
	buckets [governorKindCount]governorBucket
}

func NewGovernors(combatPerSecond, movementPerSecond, dialogPerSecond, itemPerSecond,
	snapshotPerSecond, burst float64) *Governors {
	governors := &Governors{}
	governors.configure(combatPerSecond, movementPerSecond, dialogPerSecond, itemPerSecond,
		snapshotPerSecond, burst)
	return governors
}

func (governors *Governors) configure(combatPerSecond, movementPerSecond, dialogPerSecond,
	itemPerSecond, snapshotPerSecond, burst float64) {
	if governors == nil {
		return
	}
	rates := [governorKindCount]float64{
		combatPerSecond, movementPerSecond, dialogPerSecond, itemPerSecond, snapshotPerSecond,
	}
	if burst <= 0 {
		burst = 1
	}
	for index, rate := range rates {
		bucket := &governors.buckets[index]
		bucket.configureMu.Lock()
		if bucket.perSecond == rate && bucket.burst == burst {
			bucket.configureMu.Unlock()
			continue
		}
		bucket.perSecond = rate
		bucket.burst = burst
		interval := limiterInterval(rate)
		bucket.next.Store(0)
		bucket.tolerance.Store(limiterTolerance(interval, burst))
		bucket.interval.Store(interval)
		bucket.configureMu.Unlock()
	}
}

var (
	processGovernorsMu sync.Mutex
	processGovernors   *Governors
)

// AuraDamageQuota limits the persistent server-side work caused by damage
// auras. Claims are session-owned and released on death, route change, or close.
type AuraDamageQuota struct {
	mu     sync.Mutex
	limit  int
	owners map[*Bot]struct{}
}

var processAuraDamageQuota = &AuraDamageQuota{owners: make(map[*Bot]struct{})}

// EngagedQuota limits the number of bots that keep a combat engagement lease
// in one process. The lease persists across cast cooldowns.
type EngagedQuota struct {
	mu     sync.Mutex
	limit  int
	owners map[*Bot]struct{}
}

var processEngagedQuota = &EngagedQuota{owners: make(map[*Bot]struct{})}

func GetProcessEngagedQuota(limit int) *EngagedQuota {
	processEngagedQuota.mu.Lock()
	processEngagedQuota.limit = limit
	processEngagedQuota.mu.Unlock()
	return processEngagedQuota
}

func (quota *EngagedQuota) Acquire(bot *Bot) bool {
	if quota == nil || bot == nil {
		return false
	}
	quota.mu.Lock()
	defer quota.mu.Unlock()
	if _, exists := quota.owners[bot]; exists {
		return true
	}
	if quota.limit <= 0 || len(quota.owners) >= quota.limit {
		return false
	}
	quota.owners[bot] = struct{}{}
	return true
}

func (quota *EngagedQuota) Release(bot *Bot) {
	if quota == nil || bot == nil {
		return
	}
	quota.mu.Lock()
	delete(quota.owners, bot)
	quota.mu.Unlock()
}

func GetProcessAuraDamageQuota(limit int) *AuraDamageQuota {
	processAuraDamageQuota.mu.Lock()
	processAuraDamageQuota.limit = limit
	processAuraDamageQuota.mu.Unlock()
	return processAuraDamageQuota
}

func (quota *AuraDamageQuota) Acquire(bot *Bot) bool {
	if quota == nil || bot == nil {
		return false
	}
	quota.mu.Lock()
	defer quota.mu.Unlock()
	if _, exists := quota.owners[bot]; exists {
		return true
	}
	if quota.limit <= 0 || len(quota.owners) >= quota.limit {
		return false
	}
	quota.owners[bot] = struct{}{}
	return true
}

func (quota *AuraDamageQuota) Release(bot *Bot) {
	if quota == nil || bot == nil {
		return
	}
	quota.mu.Lock()
	delete(quota.owners, bot)
	quota.mu.Unlock()
}

// GetProcessGovernors returns the shared Phase 6 governor. All bots in one
// runtime therefore consume the same combat/movement/dialog/item budgets.
func GetProcessGovernors(combatPerSecond, movementPerSecond, dialogPerSecond,
	itemPerSecond, snapshotPerSecond, burst float64) *Governors {
	processGovernorsMu.Lock()
	defer processGovernorsMu.Unlock()
	if processGovernors == nil {
		processGovernors = NewGovernors(combatPerSecond, movementPerSecond, dialogPerSecond,
			itemPerSecond, snapshotPerSecond, burst)
	} else {
		processGovernors.configure(combatPerSecond, movementPerSecond, dialogPerSecond,
			itemPerSecond, snapshotPerSecond, burst)
	}
	return processGovernors
}

// Allow kiểm tra và tiêu thụ một token của nhóm. now zero dùng time.Now().
func (governors *Governors) Allow(kind GovernorKind, now time.Time) bool {
	if governors == nil || kind >= governorKindCount {
		return true
	}
	bucket := &governors.buckets[kind]
	interval := bucket.interval.Load()
	if interval <= 0 {
		return true
	}
	if now.IsZero() {
		now = time.Now()
	}
	elapsed := now.Sub(processGovernorEpoch).Nanoseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	return allowGCRA(&bucket.next, interval, bucket.tolerance.Load(), elapsed)
}

// Các hằng số quota chuyên dụng (spec 09 §3.5, §3.6).
const (
	// phase6AuraSwitchInterval là khoảng thời gian tối thiểu giữa hai lần đổi
	// aura (AuraDamageQuota): đổi aura là thao tác chuyển mạch chiến thuật,
	// spam đổi làm server tốn công mà không tăng sát thương.
	phase6AuraSwitchInterval = 10 * time.Second
	// phase6EngagedQuotaLimit là số mục tiêu tối đa một bot giữ đồng thời
	// (EngagedQuota): rotation chỉ giữ một mục tiêu; buff đang treo thì không
	// khởi động một cast chiến đấu mới (một thao tác tại một thời điểm).
	phase6EngagedQuotaLimit = 1 // per-bot in-flight operation guard
)

// phase6AuraSwitchAllowed kiểm tra AuraDamageQuota trước khi gửi BuildAura.
func (b *Bot) phase6AuraSwitchAllowed(now time.Time) bool {
	if b == nil || b.phase6AuraSwitchAt.IsZero() {
		return true
	}
	if now.Before(b.phase6AuraSwitchAt.Add(phase6AuraSwitchInterval)) {
		return false
	}
	return true
}

func (b *Bot) phase6AuraSwitchCommitted(now time.Time) {
	if b != nil {
		b.phase6AuraSwitchAt = now
	}
}

func (b *Bot) phase6AuraDamageAllowed(skillID int32) bool {
	if b == nil || skillID != 78 || b.auraDamageQuota == nil {
		return true
	}
	if b.phase6AuraDamageClaimed {
		return true
	}
	if !b.auraDamageQuota.Acquire(b) {
		return false
	}
	b.phase6AuraDamageClaimed = true
	return true
}

func (b *Bot) releasePhase6AuraDamage() {
	if b == nil || !b.phase6AuraDamageClaimed {
		return
	}
	if b.auraDamageQuota != nil {
		b.auraDamageQuota.Release(b)
	}
	b.phase6AuraDamageClaimed = false
}

// phase6EngagedAllowed kiểm tra EngagedQuota trước khi bắt đầu một cast chiến
// đấu mới: chỉ một thao tác chiến đấu đồng thời; buff attempt đang treo thì
// đợi (CombatController trạng thái buffing cũng chặn từ tầng cao hơn).
func (b *Bot) phase6EngagedAllowed(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending {
			return false
		}
	}
	if b.phase6CastFSM != nil {
		if _, pending := b.phase6CastFSM.Pending(); pending {
			return false
		}
	}
	return b.phase6EngagedQuotaAllowed()
}

func (b *Bot) phase6EngagedQuotaAllowed() bool {
	if b == nil || b.engagedQuota == nil || b.config.MaxConcurrentEngaged <= 0 {
		return true
	}
	if b.phase6EngagedClaimed {
		return true
	}
	if !b.engagedQuota.Acquire(b) {
		return false
	}
	b.phase6EngagedClaimed = true
	return true
}

func (b *Bot) releasePhase6Engaged() {
	if b == nil || !b.phase6EngagedClaimed {
		return
	}
	if b.engagedQuota != nil {
		b.engagedQuota.Release(b)
	}
	b.phase6EngagedClaimed = false
}

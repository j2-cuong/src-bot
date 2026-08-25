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
	GovernorProgression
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
	case GovernorProgression:
		return "progression"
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
	enabled     bool
	perSecond   float64
	burst       float64
	admit       atomic.Bool
	interval    atomic.Int64
	tolerance   atomic.Int64
	next        atomic.Int64
}

var processGovernorEpoch = time.Now()

// Governors is the per-lane policy boundary in front of PacketLimiter. A lane
// must be explicitly enabled with a positive rate and burst; missing or invalid
// policy rejects admission instead of silently becoming unlimited.
type Governors struct {
	buckets [governorKindCount]governorBucket
}

func NewGovernors(config Config) *Governors {
	governors := &Governors{}
	governors.configure(config)
	return governors
}

func (governors *Governors) configure(config Config) {
	if governors == nil {
		return
	}
	rates := [governorKindCount]float64{
		config.CombatBudgetPerSecond,
		config.ProgressionBudgetPerSecond,
		config.MovementBudgetPerSecond,
		config.DialogBudgetPerSecond,
		config.ItemBudgetPerSecond,
		config.SnapshotBudgetPerSecond,
	}
	enabled := [governorKindCount]bool{
		config.CombatGovernorEnabled,
		config.ProgressionGovernorEnabled,
		config.MovementGovernorEnabled,
		config.DialogGovernorEnabled,
		config.ItemGovernorEnabled,
		config.SnapshotGovernorEnabled,
	}
	for index, rate := range rates {
		bucket := &governors.buckets[index]
		bucket.configureMu.Lock()
		if bucket.enabled == enabled[index] && bucket.perSecond == rate &&
			bucket.burst == config.GovernorBurst {
			bucket.configureMu.Unlock()
			continue
		}
		// Disable admission before replacing the live GCRA parameters. Enabling is
		// published last so concurrent senders can only fail closed during a reload.
		bucket.admit.Store(false)
		bucket.enabled = enabled[index]
		bucket.perSecond = rate
		bucket.burst = config.GovernorBurst
		interval := limiterInterval(rate)
		bucket.next.Store(0)
		bucket.tolerance.Store(limiterTolerance(interval, config.GovernorBurst))
		bucket.interval.Store(interval)
		bucket.admit.Store(enabled[index] && interval > 0 && config.GovernorBurst > 0)
		bucket.configureMu.Unlock()
	}
}

var (
	processGovernorsMu sync.Mutex
	processGovernors   *Governors
)

// AuraDamageQuota is retained as a compatibility shell for older configuration
// and diagnostics. Aura state is mandatory per role, so it must never gate a
// bot permanently based on fleet occupancy; packet governors still rate-limit
// the actual outbound skill packet.
type AuraDamageQuota struct {
	mu     sync.Mutex
	limit  int
	owners map[*Bot]struct{}
}

var processAuraDamageQuota = &AuraDamageQuota{owners: make(map[*Bot]struct{})}

// EngagedQuota limits the number of bots that keep a combat engagement lease
// in one process. Owners renew a bounded lease and contenders wait FIFO, so a
// stopped bot cannot pin a slot and the same fast-ticking group cannot starve
// the rest of a large fleet.
type EngagedQuota struct {
	mu         sync.Mutex
	limit      int
	owners     map[*Bot]engagedQuotaOwner
	waiters    []*Bot
	waiterSeen map[*Bot]engagedQuotaWaiter
}

type engagedQuotaOwner struct {
	grantedAt time.Time
	expiresAt time.Time
}

type engagedQuotaWaiter struct {
	seenAt     time.Time
	eligibleAt time.Time
}

type engagedQuotaDecision struct {
	granted     bool
	queueDepth  int
	queuePlace  int
	active      int
	limit       int
	leaseUntil  time.Time
	leaseReaped int
	yielded     bool
	heldFor     time.Duration
}

var processEngagedQuota = &EngagedQuota{
	owners:     make(map[*Bot]engagedQuotaOwner),
	waiterSeen: make(map[*Bot]engagedQuotaWaiter),
}

func GetProcessEngagedQuota(limit int) *EngagedQuota {
	if limit < 0 {
		limit = 0
	}
	processEngagedQuota.mu.Lock()
	if processEngagedQuota.limit != limit {
		processEngagedQuota.limit = limit
		if limit == 0 {
			clear(processEngagedQuota.owners)
			clear(processEngagedQuota.waiterSeen)
			for index := range processEngagedQuota.waiters {
				processEngagedQuota.waiters[index] = nil
			}
			processEngagedQuota.waiters = processEngagedQuota.waiters[:0]
		}
	}
	processEngagedQuota.mu.Unlock()
	return processEngagedQuota
}

func (quota *EngagedQuota) Acquire(bot *Bot, now time.Time, canYield bool) engagedQuotaDecision {
	if quota == nil || bot == nil {
		return engagedQuotaDecision{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	quota.mu.Lock()
	defer quota.mu.Unlock()

	reaped := quota.pruneLocked(now)
	decision := engagedQuotaDecision{
		active: len(quota.owners), limit: quota.limit, leaseReaped: reaped,
	}
	if quota.limit <= 0 {
		decision.granted = true
		return decision
	}
	if owner, exists := quota.owners[bot]; exists {
		decision.heldFor = now.Sub(owner.grantedAt)
		if canYield && decision.heldFor >= phase6EngagedQuantum && len(quota.waiters) > 0 {
			delete(quota.owners, bot)
			quota.enqueueWaiterLocked(bot, now, now.Add(phase6EngagedYieldCooldown))
			decision.active = len(quota.owners)
			decision.queueDepth = len(quota.waiters)
			decision.queuePlace = quota.waiterPlaceLocked(bot)
			decision.yielded = true
			return decision
		}
		decision.granted = true
		decision.leaseUntil = now.Add(phase6EngagedLeaseTTL)
		owner.expiresAt = decision.leaseUntil
		quota.owners[bot] = owner
		return decision
	}

	waiter, waiting := quota.waiterSeen[bot]
	if !waiting {
		quota.enqueueWaiterLocked(bot, now, time.Time{})
		waiter = quota.waiterSeen[bot]
	} else {
		waiter.seenAt = now
		quota.waiterSeen[bot] = waiter
	}
	decision.queueDepth = len(quota.waiters)
	decision.queuePlace = quota.waiterPlaceLocked(bot)
	// Nhận MỌI người đang đứng trong tầm số suất còn trống, không chỉ người
	// đứng đầu.
	//
	// Bản cũ đòi `quota.waiters[0] == bot`, nên dù còn 59/60 suất trống thì mỗi
	// lượt Acquire cũng chỉ nhận được đúng một người, mà người đó phải TỰ gọi
	// Acquire mới vào được. Mỗi bot chỉ hỏi mỗi taskPollInterval (500 ms), nên
	// hàng đợi rút tối đa 2 người/giây bất kể còn bao nhiêu suất. Với 500 bot,
	// một vòng chờ mất hơn bốn phút — đúng cảnh "đánh một tí rồi nghỉ rất lâu".
	//
	// Vẫn giữ đúng thứ tự FIFO: chỉ `free` người đầu hàng được nhận, ai tới sau
	// vẫn phải đợi lượt.
	free := quota.limit - len(quota.owners)
	if free <= 0 || decision.queuePlace <= 0 || decision.queuePlace > free ||
		!waiter.eligibleAt.IsZero() && now.Before(waiter.eligibleAt) {
		return decision
	}

	quota.removeWaiterLocked(bot)
	decision.granted = true
	decision.queueDepth = len(quota.waiters)
	decision.queuePlace = 0
	decision.active = len(quota.owners) + 1
	decision.leaseUntil = now.Add(phase6EngagedLeaseTTL)
	quota.owners[bot] = engagedQuotaOwner{grantedAt: now, expiresAt: decision.leaseUntil}
	return decision
}

func (quota *EngagedQuota) Release(bot *Bot) (releasedOwner, removedWaiter bool) {
	if quota == nil || bot == nil {
		return false, false
	}
	quota.mu.Lock()
	if _, exists := quota.owners[bot]; exists {
		delete(quota.owners, bot)
		releasedOwner = true
	}
	removedWaiter = quota.removeWaiterLocked(bot)
	quota.mu.Unlock()
	return releasedOwner, removedWaiter
}

func (quota *EngagedQuota) pruneLocked(now time.Time) int {
	reaped := 0
	for bot, owner := range quota.owners {
		if !now.Before(owner.expiresAt) {
			delete(quota.owners, bot)
			reaped++
		}
	}
	write := 0
	for _, bot := range quota.waiters {
		waiter, tracked := quota.waiterSeen[bot]
		_, owner := quota.owners[bot]
		if bot == nil || !tracked || owner || !now.Before(waiter.seenAt.Add(phase6EngagedWaiterTTL)) {
			delete(quota.waiterSeen, bot)
			continue
		}
		quota.waiters[write] = bot
		write++
	}
	for index := write; index < len(quota.waiters); index++ {
		quota.waiters[index] = nil
	}
	quota.waiters = quota.waiters[:write]
	return reaped
}

func (quota *EngagedQuota) enqueueWaiterLocked(bot *Bot, now, eligibleAt time.Time) {
	if bot == nil {
		return
	}
	if waiter, exists := quota.waiterSeen[bot]; exists {
		waiter.seenAt = now
		if eligibleAt.After(waiter.eligibleAt) {
			waiter.eligibleAt = eligibleAt
		}
		quota.waiterSeen[bot] = waiter
		return
	}
	quota.waiters = append(quota.waiters, bot)
	quota.waiterSeen[bot] = engagedQuotaWaiter{seenAt: now, eligibleAt: eligibleAt}
}

func (quota *EngagedQuota) waiterPlaceLocked(bot *Bot) int {
	for index, waiter := range quota.waiters {
		if waiter == bot {
			return index + 1
		}
	}
	return 0
}

func (quota *EngagedQuota) removeWaiterLocked(bot *Bot) bool {
	if _, exists := quota.waiterSeen[bot]; !exists {
		return false
	}
	delete(quota.waiterSeen, bot)
	for index, waiter := range quota.waiters {
		if waiter != bot {
			continue
		}
		copy(quota.waiters[index:], quota.waiters[index+1:])
		last := len(quota.waiters) - 1
		quota.waiters[last] = nil
		quota.waiters = quota.waiters[:last]
		return true
	}
	return true
}

func GetProcessAuraDamageQuota(limit int) *AuraDamageQuota {
	processAuraDamageQuota.mu.Lock()
	processAuraDamageQuota.limit = limit
	processAuraDamageQuota.mu.Unlock()
	return processAuraDamageQuota
}

func (quota *AuraDamageQuota) Acquire(bot *Bot) bool {
	// Every configured aura is a persistent character invariant. Do not use the
	// old process-wide occupancy cap as an admission gate.
	return quota != nil && bot != nil
}

func (quota *AuraDamageQuota) Release(bot *Bot) {
	if quota == nil || bot == nil {
		return
	}
	quota.mu.Lock()
	delete(quota.owners, bot)
	quota.mu.Unlock()
}

// GetProcessGovernors returns the shared process governor. All bots in one
// runtime therefore consume the same combat/movement/dialog/item/snapshot budgets.
func GetProcessGovernors(config Config) *Governors {
	processGovernorsMu.Lock()
	defer processGovernorsMu.Unlock()
	if processGovernors == nil {
		processGovernors = NewGovernors(config)
	} else {
		processGovernors.configure(config)
	}
	return processGovernors
}

// Allow kiểm tra và tiêu thụ một token của nhóm. now zero dùng time.Now().
func (governors *Governors) Allow(kind GovernorKind, now time.Time) bool {
	if governors == nil || kind >= governorKindCount {
		return false
	}
	bucket := &governors.buckets[kind]
	if !bucket.admit.Load() {
		return false
	}
	interval := bucket.interval.Load()
	if interval <= 0 {
		return false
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
	// Every active bot reconciles at sub-second cadence. Fifteen seconds gives
	// ample scheduler/GC headroom while still recovering a leaked slot quickly.
	phase6EngagedLeaseTTL  = 15 * time.Second
	phase6EngagedWaiterTTL = 15 * time.Second
	// phase6EngagedQuantum chỉ còn là lưới an toàn. Đường đi bình thường nhả
	// suất ở finishPhase6CastTerminal, nên quãng giữ suất bằng một vòng biên
	// nhận. Mốc này chặn trường hợp một bot xin được suất rồi không bao giờ tới
	// trạng thái cuối; 15 giây ở đó là quá dài khi có người đang xếp hàng.
	phase6EngagedQuantum       = 5 * time.Second
	phase6EngagedYieldCooldown = time.Second
	phase6EngagedLogInterval   = 30 * time.Second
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
	// Skill 78 is a configured aura, not an optional fleet resource. The shared
	// combat governor handles packet rate; every eligible role may restore it.
	return b != nil && skillID > 0
}

func (b *Bot) releasePhase6AuraDamage() {
	if b == nil {
		return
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
	if b.phase6CombatAttemptPending() {
		// The packet was already admitted under this slot. Refresh the lease
		// until the FSM reaches a terminal instead of letting another bot cast
		// concurrently while this receipt is still outstanding.
		_ = b.phase6EngagedQuotaAllowed(now)
		return false
	}
	return b.phase6EngagedQuotaAllowed(now)
}

func (b *Bot) phase6CombatAttemptPending() bool {
	if b == nil {
		return false
	}
	if b.phase6CastFSM != nil {
		if _, pending := b.phase6CastFSM.Pending(); pending {
			return true
		}
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending {
			return true
		}
	}
	return false
}

func (b *Bot) phase6EngagedQuotaAllowed(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.engagedQuota == nil || b.config.MaxConcurrentEngaged <= 0 {
		if b.phase6EngagedClaimed || !b.phase6EngagedQueuedAt.IsZero() {
			b.releasePhase6Engaged()
		}
		return true
	}
	if now.IsZero() {
		now = time.Now()
	}
	wasClaimed := b.phase6EngagedClaimed
	canYield := !b.phase6CombatAttemptPending()
	decision := b.engagedQuota.Acquire(b, now, canYield)
	b.phase6EngagedClaimed = decision.granted
	if !decision.granted {
		if b.phase6EngagedQueuedAt.IsZero() {
			b.phase6EngagedQueuedAt = now
		}
		if b.log != nil && (wasClaimed || b.phase6EngagedLogAt.IsZero() ||
			now.Sub(b.phase6EngagedLogAt) >= phase6EngagedLogInterval) {
			b.phase6EngagedLogAt = now
			b.log.Debug("COMBAT_ENGAGEMENT_WAIT",
				"queue_place", decision.queuePlace, "queue_depth", decision.queueDepth,
				"active", decision.active, "limit", decision.limit,
				"wait_ms", now.Sub(b.phase6EngagedQueuedAt).Milliseconds(),
				"lease_reaped", decision.leaseReaped, "was_owner", wasClaimed,
				"quantum_yield", decision.yielded, "held_ms", decision.heldFor.Milliseconds())
		}
		return false
	}
	waited := time.Duration(0)
	if !b.phase6EngagedQueuedAt.IsZero() {
		waited = now.Sub(b.phase6EngagedQueuedAt)
	}
	if b.log != nil && !wasClaimed && (b.phase6EngagedLogAt.IsZero() ||
		now.Sub(b.phase6EngagedLogAt) >= phase6EngagedLogInterval || waited >= 5*time.Second) {
		b.phase6EngagedLogAt = now
		b.log.Debug("COMBAT_ENGAGEMENT_GRANTED",
			"active", decision.active, "limit", decision.limit,
			"wait_ms", waited.Milliseconds(), "lease_until", decision.leaseUntil.Format(time.RFC3339Nano),
			"lease_reaped", decision.leaseReaped)
	}
	b.phase6EngagedQueuedAt = time.Time{}
	return true
}

func (b *Bot) releasePhase6Engaged() {
	if b == nil {
		return
	}
	if b.engagedQuota != nil {
		b.engagedQuota.Release(b)
	}
	b.phase6EngagedClaimed = false
	b.phase6EngagedQueuedAt = time.Time{}
}

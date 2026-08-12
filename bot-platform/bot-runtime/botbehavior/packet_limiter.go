package botbehavior

import (
	"errors"
	"math"
	"sync/atomic"
	"time"
)

// ErrSendThrottled means the packet was not sent and no caller state may be
// committed. Callers must leave their operation pending and retry later.
var ErrSendThrottled = errors.New("outbound packet circuit breaker throttled send")

// PacketLimiter is a shared outbound circuit breaker. A nil limiter is an
// explicit opt-out; production defaults keep process and per-GS limits active.
type PacketLimiter struct {
	anchor time.Time
	lanes  [packetBucketCount]packetLimiterLane
}

// PacketLane is the final outbound QoS class. Combat and movement have
// reserved capacity, so login/onboarding/item traffic cannot consume every
// process or per-GS token and park live gameplay indefinitely.
type PacketLane uint8

const (
	PacketLaneCombat PacketLane = iota
	PacketLaneMovement
	PacketLaneOther
	packetLaneCount
)

const (
	packetLaneFlex = packetLaneCount + iota
	packetBucketCount
)

func (lane PacketLane) String() string {
	switch lane {
	case PacketLaneCombat:
		return "combat"
	case PacketLaneMovement:
		return "movement"
	case PacketLaneOther:
		return "other"
	default:
		return "unknown"
	}
}

const (
	// Tỉ lệ dành riêng cho từng lane.
	//
	// Bản trước để other = 0.05. Với trần per-GS 72 gói/giây thì lane other chỉ
	// còn 3.6 gói/giây cho TOÀN BỘ bot trên một GS — mà onboarding, ảnh chụp
	// NPC, ảnh chụp tổ đội và lệnh lên ngựa đều đi qua lane này. Đo thực tế
	// trên một lượt 100 bot: 3682 gói other bị chặn / 3976 gói được đi, tức
	// gần một nửa lượng gói nền bị vứt, trong khi lane combat giữ 60% ngân
	// sách mà chỉ dùng 16 gói trong cả phiên.
	//
	// Combat vẫn giữ phần lớn nhất và vẫn là phần ĐƯỢC BẢO ĐẢM: mục tiêu ban
	// đầu — lưu lượng nền không bao giờ ăn hết chỗ của combat/di chuyển — vẫn
	// đúng. Chỗ điều chỉnh chỉ là lấy bớt phần dự trữ thừa của combat trả cho
	// lane nền, để onboarding kịp xong trong một phiên.
	packetCombatShare   = 0.40
	packetMovementShare = 0.25
	packetOtherShare    = 0.20
	packetFlexShare     = 1 - packetCombatShare - packetMovementShare - packetOtherShare
	// The legacy GS main loop commonly runs around 18 frames/second. Capping
	// accumulated lane credit prevents a sleeping process from releasing its
	// whole configured burst into one 32-bit GS frame.
	packetShapingFramesPerSecond = 18
	// packetShapingBurstFrames là số khung hình tín dụng tối đa một lane được
	// tích. Một khung là quá chặt: chuỗi thao tác onboarding (mặc từng món đồ,
	// mở túi, chọn ngựa) là những chùm gói ngắn, và trần một-gói-mỗi-khung cắt
	// vụn chúng thành hàng chục lượt retry. Hai khung vẫn giữ đúng tính chất
	// "không dồn cả burst vào một khung GS" mà không băm nhỏ các chùm ngắn.
	packetShapingBurstFrames = 2
)

type packetLimiterLane struct {
	intervalNanos  int64
	toleranceNanos int64
	next           atomic.Int64
}

func NewPacketLimiter(perSecond, burst int) *PacketLimiter {
	if perSecond <= 0 || burst <= 0 {
		return nil
	}
	limiter := &PacketLimiter{anchor: time.Now()}
	rates := [packetBucketCount]float64{
		float64(perSecond) * packetCombatShare,
		float64(perSecond) * packetMovementShare,
		float64(perSecond) * packetOtherShare,
		float64(perSecond) * packetFlexShare,
	}
	bursts := [packetBucketCount]float64{
		float64(burst) * packetCombatShare,
		float64(burst) * packetMovementShare,
		float64(burst) * packetOtherShare,
		float64(burst) * packetFlexShare,
	}
	for index := range limiter.lanes {
		interval := limiterInterval(rates[index])
		frameBurst := math.Ceil(rates[index] * packetShapingBurstFrames / packetShapingFramesPerSecond)
		if frameBurst < 1 {
			frameBurst = 1
		}
		if bursts[index] > frameBurst {
			bursts[index] = frameBurst
		}
		limiter.lanes[index].intervalNanos = interval
		limiter.lanes[index].toleranceNanos = limiterTolerance(interval, bursts[index])
	}
	return limiter
}

func (limiter *PacketLimiter) Allow(now time.Time) bool {
	return limiter.AllowLane(PacketLaneOther, now)
}

// AllowPacket classifies at the last boundary before the socket. Keeping the
// classification here is intentional: controller retries and future callers
// cannot accidentally bypass the reserved combat/movement lanes.
func (limiter *PacketLimiter) AllowPacket(packet []byte, now time.Time) bool {
	return limiter.AllowLane(OutboundPacketLane(packet), now)
}

func (limiter *PacketLimiter) AllowLane(lane PacketLane, now time.Time) bool {
	if limiter == nil {
		return true
	}
	if lane >= packetLaneCount {
		lane = PacketLaneOther
	}
	if now.IsZero() {
		now = time.Now()
	}
	elapsed := now.Sub(limiter.anchor).Nanoseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	bucket := &limiter.lanes[lane]
	if allowGCRA(&bucket.next, bucket.intervalNanos, bucket.toleranceNanos, elapsed) {
		return true
	}
	// Flex is deliberately small and shared. Busy combat can use it after its
	// reservation, while onboarding/background traffic can never consume the
	// combat or movement reservations.
	flex := &limiter.lanes[packetLaneFlex]
	return allowGCRA(&flex.next, flex.intervalNanos, flex.toleranceNanos, elapsed)
}

func limiterInterval(perSecond float64) int64 {
	if perSecond <= 0 {
		return 0
	}
	interval := int64(float64(time.Second) / perSecond)
	if interval < 1 {
		return 1
	}
	return interval
}

func limiterTolerance(interval int64, burst float64) int64 {
	if interval <= 0 || burst <= 1 {
		return 0
	}
	tolerance := float64(interval) * (burst - 1)
	if tolerance >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(tolerance)
}

// allowGCRA is a lock-free token-bucket equivalent. The atomic theoretical
// arrival time keeps the shared outbound hot path from serializing bot
// goroutines on one process-wide mutex.
func allowGCRA(next *atomic.Int64, interval, tolerance, nowNanos int64) bool {
	if next == nil || interval <= 0 {
		return true
	}
	for {
		current := next.Load()
		if current > saturatingAddInt64(nowNanos, tolerance) {
			return false
		}
		base := current
		if base < nowNanos {
			base = nowNanos
		}
		updated := saturatingAddInt64(base, interval)
		if next.CompareAndSwap(current, updated) {
			return true
		}
	}
}

func saturatingAddInt64(left, right int64) int64 {
	if right > 0 && left > math.MaxInt64-right {
		return math.MaxInt64
	}
	if right < 0 && left < math.MinInt64-right {
		return math.MinInt64
	}
	return left + right
}

func SendThrottled(err error) bool {
	return errors.Is(err, ErrSendThrottled)
}

type packetBudgetReporter interface {
	PacketBudgetEnabled() bool
}

func senderPacketBudgetEnabled(sender Sender) bool {
	reporter, ok := sender.(packetBudgetReporter)
	return ok && reporter.PacketBudgetEnabled()
}

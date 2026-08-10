package botbehavior

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"
)

// WeightedLimiter is a lock-free GCRA limiter where one operation can consume
// several units. The configured burst is shaped to roughly one legacy GS frame.
type WeightedLimiter struct {
	anchor         time.Time
	intervalNanos  int64
	toleranceNanos int64
	next           atomic.Int64
}

func NewWeightedLimiter(perSecond float64, burst float64) *WeightedLimiter {
	if perSecond <= 0 || burst <= 0 {
		return nil
	}
	frameBurst := math.Ceil(perSecond / packetShapingFramesPerSecond)
	if frameBurst < 1 {
		frameBurst = 1
	}
	if burst > frameBurst {
		burst = frameBurst
	}
	interval := limiterInterval(perSecond)
	return &WeightedLimiter{
		anchor: time.Now(), intervalNanos: interval,
		toleranceNanos: limiterTolerance(interval, burst),
	}
}

// Reserve consumes cost units or returns the earliest retry time. A large
// operation may enter an idle limiter once, then creates proportional debt.
func (limiter *WeightedLimiter) Reserve(cost int, now time.Time) (bool, time.Time) {
	if limiter == nil || limiter.intervalNanos <= 0 {
		return true, time.Time{}
	}
	if cost < 1 {
		cost = 1
	}
	if now.IsZero() {
		now = time.Now()
	}
	elapsed := now.Sub(limiter.anchor).Nanoseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	advance := saturatingMultiplyInt64(limiter.intervalNanos, int64(cost))
	for {
		current := limiter.next.Load()
		if current > saturatingAddInt64(elapsed, limiter.toleranceNanos) {
			retryNanos := current - limiter.toleranceNanos
			if retryNanos < elapsed {
				retryNanos = elapsed
			}
			return false, limiter.anchor.Add(time.Duration(retryNanos))
		}
		base := current
		if base < elapsed {
			base = elapsed
		}
		if limiter.next.CompareAndSwap(current, saturatingAddInt64(base, advance)) {
			return true, time.Time{}
		}
	}
}

func saturatingMultiplyInt64(left, right int64) int64 {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > math.MaxInt64/right {
		return math.MaxInt64
	}
	return left * right
}

// CombatCostThrottle reports why a cast was not sent and when the caller may
// reconsider that skill. It still unwraps to ErrSendThrottled for old callers.
type CombatCostThrottle struct {
	SkillID       int32
	WorkUnits     uint32
	ScheduleUnits uint16
	RetryAt       time.Time
	Scope         string
}

func (throttle *CombatCostThrottle) Error() string {
	if throttle == nil {
		return ErrSendThrottled.Error()
	}
	return fmt.Sprintf("%s: combat cost scope=%s skill=%d work=%d schedule=%d retry_at=%s",
		ErrSendThrottled, throttle.Scope, throttle.SkillID, throttle.WorkUnits,
		throttle.ScheduleUnits, throttle.RetryAt.UTC().Format(time.RFC3339Nano))
}

func (throttle *CombatCostThrottle) Unwrap() error {
	return ErrSendThrottled
}

func AsCombatCostThrottle(err error) (*CombatCostThrottle, bool) {
	var throttle *CombatCostThrottle
	matched := errors.As(err, &throttle)
	return throttle, matched
}

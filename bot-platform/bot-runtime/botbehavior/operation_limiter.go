package botbehavior

import (
	"sync"
	"time"
)

// OperationLimiter caps expensive item actions across every bot session in
// the process, preventing synchronized craft/forge/trade bursts on GameServer.
type OperationLimiter struct {
	mu sync.Mutex

	perSecond float64
	burst     float64
	tokens    float64
	last      time.Time
}

func NewOperationLimiter(perSecond, burst int) *OperationLimiter {
	if perSecond < 1 {
		perSecond = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &OperationLimiter{
		perSecond: float64(perSecond),
		burst:     float64(burst),
		tokens:    float64(burst),
	}
}

func (limiter *OperationLimiter) Allow(now time.Time) bool {
	if limiter == nil {
		return true
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if limiter.last.IsZero() {
		limiter.last = now
	} else if now.After(limiter.last) {
		limiter.tokens += now.Sub(limiter.last).Seconds() * limiter.perSecond
		if limiter.tokens > limiter.burst {
			limiter.tokens = limiter.burst
		}
		limiter.last = now
	}
	if limiter.tokens < 1 {
		return false
	}
	limiter.tokens--
	return true
}

func allowItemAction(limiter *OperationLimiter, now time.Time) bool {
	return limiter == nil || limiter.Allow(now)
}

package botbehavior

import (
	"errors"
	"sync"
	"time"
)

// ErrSendThrottled means the packet was not sent and no caller state may be
// committed. Callers must leave their operation pending and retry later.
var ErrSendThrottled = errors.New("outbound packet circuit breaker throttled send")

// PacketLimiter is the single process-wide outbound circuit breaker. A nil
// limiter is intentionally disabled until fleet packet-rate measurements exist.
type PacketLimiter struct {
	mu sync.Mutex

	perSecond float64
	burst     float64
	tokens    float64
	last      time.Time
}

func NewPacketLimiter(perSecond, burst int) *PacketLimiter {
	if perSecond <= 0 || burst <= 0 {
		return nil
	}
	return &PacketLimiter{
		perSecond: float64(perSecond),
		burst:     float64(burst),
		tokens:    float64(burst),
	}
}

func (limiter *PacketLimiter) Allow(now time.Time) bool {
	if limiter == nil {
		return true
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if now.IsZero() {
		now = time.Now()
	}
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

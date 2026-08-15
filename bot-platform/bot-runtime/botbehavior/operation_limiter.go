package botbehavior

import (
	"sync"
	"time"
)

const (
	operationWaiterStaleAfter = 10 * time.Second
	operationCleanupInterval  = time.Second
)

type operationWaiter struct {
	lastSeen time.Time
	queued   bool
	granted  bool
}

type operationLimiterState struct {
	mu sync.Mutex

	enabled   bool
	perSecond float64
	burst     float64
	tokens    float64
	last      time.Time

	nextScope   uint64
	waiters     map[uint64]*operationWaiter
	queue       []uint64
	lastCleanup time.Time
}

// OperationLimiter caps expensive item actions across every bot session in
// the process. For creates a session-scoped lane; all lanes still consume the
// same process-wide token bucket, but waiting sessions are served FIFO.
type OperationLimiter struct {
	state *operationLimiterState
	scope uint64
}

// NewOperationLimiter keeps the configured gate distinct from its budget.
// Disabled or invalid policy remains a real limiter that rejects every request.
func NewOperationLimiter(enabled bool, perSecond, burst int) *OperationLimiter {
	valid := enabled && perSecond > 0 && burst > 0
	return &OperationLimiter{state: &operationLimiterState{
		enabled:   valid,
		perSecond: float64(perSecond),
		burst:     float64(burst),
		tokens:    float64(max(burst, 0)),
		waiters:   make(map[uint64]*operationWaiter),
	}}
}

// For returns a unique lane for one live bot session. role is intentionally
// accepted at this boundary so callers cannot accidentally scope individual
// controllers instead of the whole session.
func (limiter *OperationLimiter) For(_ string) *OperationLimiter {
	if limiter == nil || limiter.state == nil {
		return limiter
	}
	state := limiter.state
	state.mu.Lock()
	state.nextScope++
	scope := state.nextScope
	state.mu.Unlock()
	return &OperationLimiter{state: state, scope: scope}
}

func (limiter *OperationLimiter) Allow(now time.Time) bool {
	if limiter == nil {
		return true
	}
	state := limiter.state
	if state == nil {
		return false
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.enabled {
		return false
	}
	state.refill(now)
	state.cleanupStale(now)

	waiter := state.waiters[limiter.scope]
	if waiter == nil {
		waiter = &operationWaiter{}
		state.waiters[limiter.scope] = waiter
	}
	waiter.lastSeen = now
	if waiter.granted {
		waiter.granted = false
		return true
	}
	if !waiter.queued {
		waiter.queued = true
		state.queue = append(state.queue, limiter.scope)
	}

	state.grantWaiting()
	if !waiter.granted {
		return false
	}
	waiter.granted = false
	return true
}

func (state *operationLimiterState) refill(now time.Time) {
	if state.last.IsZero() {
		state.last = now
		return
	}
	if !now.After(state.last) {
		return
	}
	state.tokens += now.Sub(state.last).Seconds() * state.perSecond
	if state.tokens > state.burst {
		state.tokens = state.burst
	}
	state.last = now
}

func (state *operationLimiterState) grantWaiting() {
	for state.tokens >= 1 && len(state.queue) > 0 {
		scope := state.queue[0]
		state.queue = state.queue[1:]
		waiter := state.waiters[scope]
		if waiter == nil || !waiter.queued {
			continue
		}
		waiter.queued = false
		waiter.granted = true
		state.tokens--
	}
}

func (state *operationLimiterState) cleanupStale(now time.Time) {
	if !state.lastCleanup.IsZero() && now.Sub(state.lastCleanup) < operationCleanupInterval {
		return
	}
	state.lastCleanup = now
	removed := false
	for scope, waiter := range state.waiters {
		if waiter.lastSeen.IsZero() || !now.After(waiter.lastSeen) ||
			now.Sub(waiter.lastSeen) <= operationWaiterStaleAfter {
			continue
		}
		if waiter.granted {
			state.tokens++
			if state.tokens > state.burst {
				state.tokens = state.burst
			}
		}
		delete(state.waiters, scope)
		removed = true
	}
	if !removed || len(state.queue) == 0 {
		return
	}
	queue := state.queue[:0]
	for _, scope := range state.queue {
		if waiter := state.waiters[scope]; waiter != nil && waiter.queued {
			queue = append(queue, scope)
		}
	}
	state.queue = queue
}

func allowItemAction(limiter *OperationLimiter, now time.Time) bool {
	return limiter == nil || limiter.Allow(now)
}

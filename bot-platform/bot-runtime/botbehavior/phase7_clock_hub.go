package botbehavior

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsclock"
)

const maximumProcessClockHubs = 64

type phase7ClockHub struct {
	clock *gsclock.Clock

	mu              sync.Mutex
	requestOwner    *Bot
	requestAt       time.Time
	requestRevision uint64
}

type phase7ClockRequestState struct {
	Pending  bool
	Owned    bool
	Deadline time.Time
}

var processPhase7ClockHubs = struct {
	sync.Mutex
	hubs map[string]*phase7ClockHub
}{hubs: make(map[string]*phase7ClockHub)}

// processPhase7ClockHub coalesces the server-time query for sessions connected
// to the same GS endpoint. An empty scope deliberately gets a private hub.
func processPhase7ClockHub(scope string, staleAfter time.Duration) *phase7ClockHub {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		return &phase7ClockHub{clock: gsclock.New(staleAfter)}
	}
	processPhase7ClockHubs.Lock()
	defer processPhase7ClockHubs.Unlock()
	if hub := processPhase7ClockHubs.hubs[scope]; hub != nil {
		return hub
	}
	hub := &phase7ClockHub{clock: gsclock.New(staleAfter)}
	// GameServer endpoints are trusted deployment data. Keep the registry
	// bounded anyway so repeated handoffs cannot grow process memory forever.
	if len(processPhase7ClockHubs.hubs) < maximumProcessClockHubs {
		processPhase7ClockHubs.hubs[scope] = hub
	}
	return hub
}

func (hub *phase7ClockHub) requestState(owner *Bot, now time.Time, timeout time.Duration) phase7ClockRequestState {
	if hub == nil {
		return phase7ClockRequestState{}
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.expireRequestLocked(now, timeout)
	if hub.requestOwner == nil {
		return phase7ClockRequestState{}
	}
	return phase7ClockRequestState{
		Pending:  true,
		Owned:    hub.requestOwner == owner,
		Deadline: hub.requestAt.Add(timeout),
	}
}

func (hub *phase7ClockHub) tryClaim(owner *Bot, now time.Time, timeout time.Duration, revision uint64) bool {
	if hub == nil || owner == nil || now.IsZero() {
		return false
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	hub.expireRequestLocked(now, timeout)
	if hub.requestOwner != nil {
		return hub.requestOwner == owner
	}
	hub.requestOwner = owner
	hub.requestAt = now
	hub.requestRevision = revision
	return true
}

func (hub *phase7ClockHub) release(owner *Bot) {
	if hub == nil || owner == nil {
		return
	}
	hub.mu.Lock()
	if hub.requestOwner == owner {
		hub.clearRequestLocked()
	}
	hub.mu.Unlock()
}

func (hub *phase7ClockHub) complete(observedRevision uint64) {
	if hub == nil {
		return
	}
	hub.mu.Lock()
	if hub.requestOwner != nil && observedRevision > hub.requestRevision {
		hub.clearRequestLocked()
	}
	hub.mu.Unlock()
}

func (hub *phase7ClockHub) expireRequestLocked(now time.Time, timeout time.Duration) {
	if hub.requestOwner == nil || now.IsZero() || timeout <= 0 {
		return
	}
	if !now.Before(hub.requestAt.Add(timeout)) {
		hub.clearRequestLocked()
	}
}

func (hub *phase7ClockHub) clearRequestLocked() {
	hub.requestOwner = nil
	hub.requestAt = time.Time{}
	hub.requestRevision = 0
}

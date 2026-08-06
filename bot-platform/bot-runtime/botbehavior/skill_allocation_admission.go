package botbehavior

import (
	"sync"
	"time"
)

// SkillAllocationAdmission serializes the dangerous part of a skill
// allocation cycle (reset + point packets) across the process.  The GameServer
// budget limits point packets, but without admission every bot could reset
// first and leave its old allocation unusable while it waits for that budget.
//
// Waiters are ordered by the number of points already spent, then by a stable
// enqueue sequence.  A short collection window lets simultaneous level-ups be
// ordered as a group instead of whichever goroutine happened to tick first.
type SkillAllocationAdmission struct {
	mu      sync.Mutex
	nextSeq uint64
	active  map[uint64]*skillAllocationRequest
	waiters map[uint64]*skillAllocationRequest
}

type skillAllocationRequest struct {
	token      uint64
	owner      string
	spent      int32
	queuedAt   time.Time
	leaseUntil time.Time
}

const (
	skillAllocationAdmissionCollectWindow = 150 * time.Millisecond
	skillAllocationAdmissionLeaseTTL      = 45 * time.Second
	skillAllocationAdmissionMaxConcurrent = 8
	skillAllocationAdmissionMaxWait       = 30 * time.Second
)

// NewSkillAllocationAdmission creates an isolated admission lane. Most bots
// use GetProcessSkillAllocationAdmission so all sessions share one lane.
func NewSkillAllocationAdmission() *SkillAllocationAdmission {
	return &SkillAllocationAdmission{
		active:  make(map[uint64]*skillAllocationRequest),
		waiters: make(map[uint64]*skillAllocationRequest),
	}
}

var processSkillAllocationAdmission = NewSkillAllocationAdmission()

// GetProcessSkillAllocationAdmission returns the process-wide reset/allocate
// lane. A small bounded set of concurrent leases fills the process-wide point
// budget without letting hundreds of bots reset at once.
func GetProcessSkillAllocationAdmission() *SkillAllocationAdmission {
	return processSkillAllocationAdmission
}

// Enqueue adds a planner to the lane. The returned token identifies this
// request for all subsequent polls/releases. granted is normally false while
// the collection window is open.
func (a *SkillAllocationAdmission) Enqueue(owner string, spent int32, now time.Time) (token uint64, granted bool) {
	if a == nil {
		return 0, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextSeq++
	if a.nextSeq == 0 {
		a.nextSeq++
	}
	req := &skillAllocationRequest{
		token:    a.nextSeq,
		owner:    owner,
		spent:    spent,
		queuedAt: now,
	}
	a.waiters[req.token] = req
	a.promoteLocked(now)
	_, granted = a.active[req.token]
	return req.token, granted
}

// Poll renews an active lease or promotes the best eligible waiter. The TTL
// is a fail-safe for a disconnected session that never gets a Close call.
func (a *SkillAllocationAdmission) Poll(token uint64, now time.Time) bool {
	if a == nil || token == 0 {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireActiveLocked(now)
	a.promoteLocked(now)
	active, ok := a.active[token]
	if !ok {
		return false
	}
	active.leaseUntil = now.Add(skillAllocationAdmissionLeaseTTL)
	return true
}

// Release drops either an active lease or a queued request. It is safe to
// call more than once and also advances the next eligible waiter.
func (a *SkillAllocationAdmission) Release(token uint64, now time.Time) {
	if a == nil || token == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, active := a.active[token]; active {
		delete(a.active, token)
	} else {
		delete(a.waiters, token)
	}
	a.promoteLocked(now)
}

func (a *SkillAllocationAdmission) promoteLocked(now time.Time) {
	a.expireActiveLocked(now)
	for len(a.active) < skillAllocationAdmissionMaxConcurrent {
		var best *skillAllocationRequest
		var oldest *skillAllocationRequest
		for _, req := range a.waiters {
			if now.Sub(req.queuedAt) < skillAllocationAdmissionCollectWindow {
				continue
			}
			if now.Sub(req.queuedAt) >= skillAllocationAdmissionMaxWait &&
				(oldest == nil || req.queuedAt.Before(oldest.queuedAt) ||
					req.queuedAt.Equal(oldest.queuedAt) && req.token < oldest.token) {
				oldest = req
			}
			if best == nil || req.spent < best.spent ||
				(req.spent == best.spent && req.token < best.token) {
				best = req
			}
		}
		if oldest != nil {
			best = oldest
		}
		if best == nil {
			return
		}
		delete(a.waiters, best.token)
		best.leaseUntil = now.Add(skillAllocationAdmissionLeaseTTL)
		a.active[best.token] = best
	}
}

func (a *SkillAllocationAdmission) expireActiveLocked(now time.Time) {
	for token, req := range a.active {
		if !now.Before(req.leaseUntil) {
			delete(a.active, token)
		}
	}
}

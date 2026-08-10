package main

import (
	"fmt"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/gscombat"
)

// gsCombatCostBudget adds a cost-aware cast gate behind the ordinary packet
// ceiling. Long-lived/AOE missile skills consume more shared capacity, while a
// per-skill interval prevents one expensive rotation from monopolizing a GS.
type gsCombatCostBudget struct {
	shared    *botbehavior.WeightedLimiter
	mu        sync.Mutex
	next      map[gsCombatSkillKey]time.Time
	lastPrune time.Time
}

type gsCombatSkillKey struct {
	owner   [16]byte
	skillID int32
}

func newGSCombatCostBudget(perSecond, burst int) *gsCombatCostBudget {
	shared := botbehavior.NewWeightedLimiter(float64(perSecond), float64(burst))
	if shared == nil {
		return nil
	}
	return &gsCombatCostBudget{shared: shared, next: make(map[gsCombatSkillKey]time.Time, 256)}
}

func (budget *gsCombatCostBudget) allow(owner [16]byte, packet []byte,
	now time.Time) (gscombat.CombatCostProfile, error) {
	request, err := gscombat.ParseCastRequest(packet)
	if err != nil {
		return gscombat.CombatCostProfile{}, fmt.Errorf("combat budget parse cast: %w", err)
	}
	profile, _ := gscombat.CombatCost(request.SkillID)
	if budget == nil || budget.shared == nil {
		return profile, nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	budget.mu.Lock()
	defer budget.mu.Unlock()
	budget.pruneExpiredLocked(now)
	key := gsCombatSkillKey{owner: owner, skillID: request.SkillID}
	if retryAt := budget.next[key]; now.Before(retryAt) {
		return profile, &botbehavior.CombatCostThrottle{
			SkillID: request.SkillID, WorkUnits: profile.WorkUnits,
			ScheduleUnits: profile.ScheduleUnits, RetryAt: retryAt, Scope: "per_session_skill",
		}
	}
	allowed, retryAt := budget.shared.Reserve(int(profile.ScheduleUnits), now)
	if !allowed {
		return profile, &botbehavior.CombatCostThrottle{
			SkillID: request.SkillID, WorkUnits: profile.WorkUnits,
			ScheduleUnits: profile.ScheduleUnits, RetryAt: retryAt, Scope: "per_gs",
		}
	}
	if interval := profile.MinInterval(); interval > 0 {
		budget.next[key] = now.Add(interval)
	}
	return profile, nil
}

func (budget *gsCombatCostBudget) pruneExpiredLocked(now time.Time) {
	if budget == nil || len(budget.next) < 1024 ||
		!budget.lastPrune.IsZero() && now.Sub(budget.lastPrune) < time.Minute {
		return
	}
	for key, retryAt := range budget.next {
		if !now.Before(retryAt) {
			delete(budget.next, key)
		}
	}
	budget.lastPrune = now
}

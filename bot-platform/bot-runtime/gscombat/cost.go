package gscombat

import (
	"sort"
	"time"
)

// CombatCostProfile is a source-derived estimate of the work one cast creates
// in the legacy 32-bit GS. WorkUnits approximate collision-weighted active
// missile seconds; ScheduleUnits are deliberately capped so one expensive
// skill cannot park every other combatant for a long interval.
type CombatCostProfile struct {
	SkillID       int32
	WorkUnits     uint32
	ScheduleUnits uint16
	MissileCount  uint16
	MinIntervalMS uint32
}

func (profile CombatCostProfile) MinInterval() time.Duration {
	return time.Duration(profile.MinIntervalMS) * time.Millisecond
}

// CombatCost returns a conservative one-unit fallback for unknown skills.
// Generated profiles are sorted and shared without a runtime lookup map.
func CombatCost(skillID int32) (CombatCostProfile, bool) {
	index := sort.Search(len(generatedCombatCosts), func(index int) bool {
		return generatedCombatCosts[index].SkillID >= skillID
	})
	if index < len(generatedCombatCosts) && generatedCombatCosts[index].SkillID == skillID {
		return generatedCombatCosts[index], true
	}
	return CombatCostProfile{SkillID: skillID, WorkUnits: 1, ScheduleUnits: 1}, false
}

func CombatCostProfileCount() int {
	return len(generatedCombatCosts)
}

package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

func phase7PKActivity(activity gsactivity.ActivityID) bool {
	switch activity {
	case gsactivity.ActivityWorldBoss, gsactivity.ActivityWorldBoss55,
		gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95,
		gsactivity.ActivityTongKim, gsactivity.ActivityBachHoDuong:
		return true
	default:
		return false
	}
}

// pkTransportRestricted fences the ordinary follow/QianKun path for every
// accepted or server-owned PK occurrence. Cross-map recovery is handled by the
// event controller through Traveler and the unlimited teleport talisman.
func (b *Bot) pkTransportRestricted(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.rallyOwnsMovement() {
		return true
	}
	if b.baiHuTang != nil && (b.baiHuTang.TransportRestricted() || b.baiHuTang.ownsActiveOccurrence()) {
		return true
	}
	if b.tongKim != nil && b.tongKim.Active() {
		return true
	}
	if b.worldBoss != nil && b.worldBoss.OwnsMovement(now) {
		return true
	}
	if b.activityDirector == nil {
		return false
	}
	state := b.activityDirector.Snapshot()
	if state.HasBinding && phase7PKActivity(state.Binding.Activity) &&
		state.Gate.OwnsActivity() && b.activityBindingReadinessAccepted(state.Binding) {
		return true
	}
	return state.HasCandidate && phase7PKActivity(state.Candidate.Activity) &&
		b.activityOccurrenceAccepted(state.Candidate)
}

// pkRegroupDestinationMap returns only map-template IDs owned by a native
// event controller. TeamState.LeaderMapID is a SubWorld ID and must never be
// passed to Traveler as a template destination.
func (b *Bot) pkRegroupDestinationMap(now time.Time) (int32, bool) {
	if b == nil || b.world == nil {
		return 0, false
	}
	if b.worldBoss != nil && b.worldBoss.OwnsMovement(now) && b.worldBoss.spawn.MapID > 0 {
		return b.worldBoss.spawn.MapID, true
	}
	if b.tongKim != nil {
		if mapID, ok := b.tongKim.CombatMapID(); ok {
			return mapID, true
		}
	}
	if rally := ProcessRally(); rally != nil && rally.Enabled() {
		state := rally.Snapshot("")
		if state.Active && state.MapID > 0 && state.Generation != 0 &&
			b.rallyAcceptedGeneration == state.Generation &&
			processRallyDecisionAccepted(b.role, state.Generation) {
			return state.MapID, true
		}
	}
	return 0, false
}

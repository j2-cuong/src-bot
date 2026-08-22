package botbehavior

import (
	"math"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	formationTeamSize            = 6
	formationTankerFaction uint8 = 2
	guildAnchorFreshness         = 3 * time.Second
)

// formationLateralForSlot keeps every configured party slot on a distinct line.
func formationLateralForSlot(slot byte, spacing float64) float64 {
	if slot < 1 || slot > formationTeamSize || spacing <= 0 {
		return 0
	}
	// FollowSpacing historically meant the half-width of the row. A value of
	// 50 only leaves 20 MPS between six slots, so characters still overlap.
	// Preserve that meaning while enforcing two map cells between neighbours.
	spacing = max(spacing, float64((formationTeamSize-1)*mapdata.CellSize))
	ratio := float64(slot-1)/float64(formationTeamSize-1)*2 - 1
	return ratio * spacing
}

// partyFormationPoint projects a stable slot along the tanker's travel heading.
// A Thien Vuong member stays in front; all other non-leaders stay behind the
// party leader. The leader remains the coordination anchor in both cases.
func partyFormationPoint(anchor mapdata.Point, forwardX, forwardY float64, slot byte,
	distance, spacing float64, tanker bool) mapdata.Point {

	return partyFormationPointWithLateral(anchor, forwardX, forwardY, distance,
		formationLateralForSlot(slot, spacing), tanker)
}

func partyFormationPointWithLateral(anchor mapdata.Point, forwardX, forwardY,
	distance, lateral float64, tanker bool) mapdata.Point {

	forwardX, forwardY = normalizedFormationHeading(forwardX, forwardY)
	if distance < float64(mapdata.CellSize*2) {
		distance = float64(mapdata.CellSize * 2)
	}
	longitudinal := -distance
	if tanker {
		longitudinal = distance
	}
	return mapdata.Point{
		X: anchor.X + int32(math.Round(forwardX*longitudinal-forwardY*lateral)),
		Y: anchor.Y + int32(math.Round(forwardY*longitudinal+forwardX*lateral)),
	}
}

func normalizedFormationHeading(x, y float64) (float64, float64) {
	length := math.Hypot(x, y)
	if length < 1 {
		return 1, 0
	}
	return x / length, y / length
}

type guildFormationObservation struct {
	teamNumber uint16
	playerID   uint32
	mapID      int32
	position   mapdata.Point
	headingX   float64
	headingY   float64
	observedAt time.Time
}

var processGuildFormation = struct {
	sync.Mutex
	leaders map[string]map[uint32]guildFormationObservation
}{leaders: make(map[string]map[uint32]guildFormationObservation)}

func observeGuildFormationLeader(tongName string, observation guildFormationObservation,
	alive bool) {

	key := strings.ToLower(strings.TrimSpace(tongName))
	if key == "" || observation.playerID == 0 {
		return
	}
	processGuildFormation.Lock()
	defer processGuildFormation.Unlock()
	leaders := processGuildFormation.leaders[key]
	if !alive {
		if leaders != nil {
			delete(leaders, observation.playerID)
		}
		return
	}
	if leaders == nil {
		leaders = make(map[uint32]guildFormationObservation)
		processGuildFormation.leaders[key] = leaders
	}
	observation.headingX, observation.headingY = normalizedFormationHeading(
		observation.headingX, observation.headingY)
	leaders[observation.playerID] = observation
}

func selectGuildFormationLeader(tongName string, mapID int32,
	now time.Time) (guildFormationObservation, bool) {

	key := strings.ToLower(strings.TrimSpace(tongName))
	if key == "" {
		return guildFormationObservation{}, false
	}
	processGuildFormation.Lock()
	defer processGuildFormation.Unlock()
	leaders := processGuildFormation.leaders[key]
	var selected guildFormationObservation
	found := false
	for playerID, observation := range leaders {
		if observation.observedAt.IsZero() || now.Sub(observation.observedAt) > guildAnchorFreshness {
			delete(leaders, playerID)
			continue
		}
		if observation.mapID != mapID {
			continue
		}
		if !found || guildFormationLeaderLess(observation, selected) {
			selected, found = observation, true
		}
	}
	return selected, found
}

func guildFormationLeaderLess(left, right guildFormationObservation) bool {
	if left.teamNumber != right.teamNumber {
		if left.teamNumber == 0 {
			return false
		}
		if right.teamNumber == 0 {
			return true
		}
		return left.teamNumber < right.teamNumber
	}
	return left.playerID < right.playerID
}

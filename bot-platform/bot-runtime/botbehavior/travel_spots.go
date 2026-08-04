package botbehavior

import (
	"math"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const standardDriverTemplateID uint16 = 2597

// organizationDriverSpots mirrors the Xa Phu rows in the server's
// setting/map/map_info/<map>/info.txt files for normal cities and villages.
// Runtime NPC ids are deliberately not stored because they change on restart.
var fallbackOrganizationDriverSpots = map[int32][]mapdata.Point{
	1:  {{X: 49312, Y: 103616}, {X: 44736, Y: 96224}},
	2:  {{X: 54240, Y: 107776}, {X: 53856, Y: 115424}},
	3:  {{X: 53920, Y: 106464}, {X: 51360, Y: 100864}, {X: 57184, Y: 100928}},
	4:  {{X: 52352, Y: 106016}, {X: 49952, Y: 100512}},
	5:  {{X: 52416, Y: 100992}, {X: 50688, Y: 96736}},
	6:  {{X: 48576, Y: 105216}, {X: 54784, Y: 96288}},
	7:  {{X: 51456, Y: 106720}, {X: 47392, Y: 105440}},
	8:  {{X: 56288, Y: 111520}, {X: 52864, Y: 104544}},
	23: {{X: 50304, Y: 94208}, {X: 53024, Y: 101568}, {X: 48000, Y: 101536}, {X: 47744, Y: 96704}},
	24: {{X: 62208, Y: 114336}, {X: 54208, Y: 114176}, {X: 53824, Y: 107840}, {X: 61056, Y: 107808}},
	25: {{X: 55296, Y: 103392}, {X: 49632, Y: 103008}, {X: 49248, Y: 95136}, {X: 55360, Y: 96992}},
	27: {{X: 53088, Y: 103968}, {X: 50112, Y: 106112}, {X: 49600, Y: 100992}, {X: 53024, Y: 100256}},
	28: {{X: 45536, Y: 103808}, {X: 46368, Y: 107872}, {X: 50976, Y: 107456}, {X: 51488, Y: 101856}},
	29: {{X: 55872, Y: 122112}, {X: 55008, Y: 130464}, {X: 48832, Y: 131552}},
}

func nearestOrganizationDriverSpot(configured map[int32][]mapdata.Point, mapID int32, templateID uint16, from mapdata.Point) (mapdata.Point, bool) {
	if templateID != standardDriverTemplateID {
		return mapdata.Point{}, false
	}
	spots := configured[mapID]
	if len(spots) == 0 {
		spots = fallbackOrganizationDriverSpots[mapID]
	}
	if len(spots) == 0 {
		return mapdata.Point{}, false
	}

	best := spots[0]
	bestDistance := math.MaxFloat64
	for _, spot := range spots {
		distance := mapdata.Distance(from, spot)
		if distance < bestDistance {
			best = spot
			bestDistance = distance
		}
	}
	return best, true
}

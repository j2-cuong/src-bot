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

	// formationRegionSpan là bề rộng MỘT region của server, tính bằng MPS.
	//
	// REGION_WIDTH = 16 ô (kregion.h:18) và mỗi ô rộng defLOGIC_CELL_WIDTH = 32
	// MPS (ksubworld.cpp:69). Đây là đơn vị tự nhiên của "một màn hình": server
	// kích hoạt npc theo region, và mọi thứ người chơi thấy cùng lúc nằm trong
	// region của họ cộng các region kề.
	formationRegionSpan = 16 * mapdata.CellSize

	// formationCombatStandoff là khoảng LÙI RA XA NHẤT của một thành viên so với
	// đội trưởng khi đội đang giao tranh.
	//
	// Vì sao phải có trần: bản cũ lấy thẳng TẦM CHIÊU của route làm khoảng đứng
	// (task_adapters.go truyền phase6RouteCastRangeMPS, tới 800 MPS), với ý
	// "đứng ở rìa vòng chiến thay vì chồng lên đội trưởng". Nhưng 800 MPS là
	// một region rưỡi — nhìn trên màn hình thì thành viên biến mất khỏi khung
	// hình của đội trưởng. Đo trên log 26/08/2026, 2.527 dòng FOLLOW_MOVE:
	// trung vị khoảng cách 345 MPS, bách phân vị 90 là 1.109, bách phân vị 99 là
	// 3.960, lớn nhất 6.845.
	//
	// 248 là con số của chính server: KD_DIALOG_DISTANCE_SQUARE = 248 * 248
	// (knpcdef.h:40) — bán kính mà server coi là "đứng đủ gần để làm việc với
	// nhau". Nó rộng gấp gần ba lần FollowDistance (90) nên vẫn giữ đúng mục
	// đích ban đầu là không ép sát đội trưởng đang đánh, mà cả tổ đội vẫn nằm
	// gọn trong nửa region.
	formationCombatStandoff = 248.0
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

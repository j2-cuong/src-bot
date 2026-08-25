package botbehavior

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsshop"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	storageKeeperTemplateID  uint16 = 2599
	weaponVendorTemplateID   uint16 = 3561
	armorVendorTemplateID    uint16 = 3562
	jewelryVendorTemplateID  uint16 = 3563
	materialVendorTemplateID uint16 = 3565
	forgeMasterTemplateID    uint16 = 3574
	moneyBankTemplateID      uint16 = 3567

	craftStationDiscoveryLimit = 90 * time.Second
	craftStationTargetLimit    = 10 * time.Second
	craftStationLeaseTTL       = 2 * time.Minute
	craftStationMoveRetry      = 750 * time.Millisecond
	craftStationIdentityGrace  = 3 * time.Second
	craftStationIdentityRetry  = 5 * time.Second
	craftStationIdentityMax    = 3
	craftStationIdentityPace   = 100 * time.Millisecond
)

var materialShopOptions = map[int]string{
	16: "Khoáng thạch",
	17: "Vải",
	18: "Thuốc",
	19: "Gỗ",
	20: "Da",
}

type craftStationDefinition struct {
	templateID uint16
	name       string
	shopMask   uint8
}

var craftStationCatalog = [...]craftStationDefinition{
	{templateID: storageKeeperTemplateID, name: "storage"},
	{templateID: weaponVendorTemplateID, name: "weapon", shopMask: craftShopMask(16, 17, 19)},
	{templateID: armorVendorTemplateID, name: "armor", shopMask: craftShopMask(16, 17, 20)},
	{templateID: jewelryVendorTemplateID, name: "jewelry", shopMask: craftShopMask(16, 19, 20)},
	{templateID: materialVendorTemplateID, name: "grocery", shopMask: craftShopMask(16, 17, 18, 19, 20)},
}

func craftShopMask(shopIDs ...int) uint8 {
	var mask uint8
	for _, shopID := range shopIDs {
		if shopID >= 16 && shopID <= 20 {
			mask |= 1 << uint(shopID-16)
		}
	}
	return mask
}

func (station craftStationDefinition) supports(shopID int) bool {
	if shopID == 0 {
		return true
	}
	if shopID < 16 || shopID > 20 {
		return false
	}
	return station.shopMask&(1<<uint(shopID-16)) != 0
}

type craftStationSelection struct {
	TemplateID uint16
	Name       string
	NPCID      uint32
	VisualOnly bool
	MapID      int32
	MapIndex   int32
	NPCPoint   mapdata.Point
	StandPoint mapdata.Point
}

type craftStationDiscoveryTarget struct {
	templateID uint16
	name       string
	point      mapdata.Point
}

func (station craftStationSelection) valid() bool {
	return station.TemplateID != 0 && (station.VisualOnly || station.NPCID != 0)
}

type craftStationCellKey struct {
	mapID    int32
	mapIndex int32
	cellX    int32
	cellY    int32
}

type craftStationCellLease struct {
	owner   uint64
	touched time.Time
}

var processCraftStationCells = struct {
	sync.Mutex
	nextOwner          uint64
	nextIdentityPacket time.Time
	cells              map[craftStationCellKey]craftStationCellLease
}{cells: make(map[craftStationCellKey]craftStationCellLease)}

func nextCraftStationOwner() uint64 {
	processCraftStationCells.Lock()
	defer processCraftStationCells.Unlock()
	processCraftStationCells.nextOwner++
	return processCraftStationCells.nextOwner
}

func reserveCraftStationCell(key craftStationCellKey, owner uint64, now time.Time) bool {
	processCraftStationCells.Lock()
	defer processCraftStationCells.Unlock()
	for cell, lease := range processCraftStationCells.cells {
		if now.Sub(lease.touched) >= craftStationLeaseTTL {
			delete(processCraftStationCells.cells, cell)
		}
	}
	if lease, occupied := processCraftStationCells.cells[key]; occupied && lease.owner != owner {
		return false
	}
	processCraftStationCells.cells[key] = craftStationCellLease{owner: owner, touched: now}
	return true
}

func releaseCraftStationCell(key craftStationCellKey, owner uint64) {
	processCraftStationCells.Lock()
	defer processCraftStationCells.Unlock()
	if lease, occupied := processCraftStationCells.cells[key]; occupied && lease.owner == owner {
		delete(processCraftStationCells.cells, key)
	}
}

func allowCraftStationIdentityPacket(now time.Time) bool {
	processCraftStationCells.Lock()
	defer processCraftStationCells.Unlock()
	if now.Before(processCraftStationCells.nextIdentityPacket) {
		return false
	}
	processCraftStationCells.nextIdentityPacket = now.Add(craftStationIdentityPace)
	return true
}

// CraftShopTrigger only establishes visual presence at the material vendor.
// Material mutations go through the server-validated admin bridge.
type CraftShopTrigger interface {
	EnsureNearby(now time.Time) (ready bool, err error)
	EnsureMaterialNearby(now time.Time) (ready bool, err error)
	Reset()
}

// craftStationTrigger extends the legacy single-vendor trigger with
// capability-aware station selection and placement telemetry.
type craftStationTrigger interface {
	CraftShopTrigger
	CurrentStation() craftStationSelection
	SetOwner(role string)
}

type shopTriggerState uint8

const (
	shopTriggerIdle shopTriggerState = iota
	shopTriggerWaitDialog
	shopTriggerAnswerReady
	shopTriggerWaitSale
	shopTriggerReady
)

func (state shopTriggerState) name() string {
	switch state {
	case shopTriggerWaitDialog:
		return "wait_dialog"
	case shopTriggerAnswerReady:
		return "answer_ready"
	case shopTriggerWaitSale:
		return "wait_sale"
	case shopTriggerReady:
		return "ready"
	default:
		return "idle"
	}
}

type shopTriggerPacket uint8

const (
	shopPacketNone shopTriggerPacket = iota
	shopPacketOpen
	shopPacketAnswer
)

// NPCShopTrigger chooses a capable service NPC, walks to its reserved cell,
// selects the material category by text, and trusts only the matching
// SALE_BOX_SYNC before a buy is allowed.
type NPCShopTrigger struct {
	log   *botlog.Logger
	world *gsworld.World
	mover *Mover
	spots map[int32][]mapdata.Point
	owner string
	token uint64

	shopID       int
	state        shopTriggerState
	stateSince   time.Time
	vendorID     uint32
	answerPacket []byte
	nextPacket   shopTriggerPacket
	terminalErr  error

	station                   craftStationSelection
	stationRequest            int
	stationAttempts           int
	reservation               craftStationCellKey
	hasReservation            bool
	discoveryTarget           craftStationDiscoveryTarget
	discoveryStandPoint       mapdata.Point
	discoverySince            time.Time
	discoveryOverallSince     time.Time
	nextMovementAt            time.Time
	capacityWait              bool
	identityNextAt            time.Time
	identityAttempts          int
	identityExhaustedLoggedAt time.Time
	identityMismatchLoggedAt  time.Time
}

func NewNPCShopTrigger(log *botlog.Logger, world *gsworld.World, mover *Mover,
	spots map[int32][]mapdata.Point) *NPCShopTrigger {
	return &NPCShopTrigger{
		log: log, world: world, mover: mover, spots: spots,
		token: nextCraftStationOwner(),
	}
}

func (t *NPCShopTrigger) EnsureNearby(now time.Time) (bool, error) {
	return t.EnsureMaterialNearby(now)
}

func (t *NPCShopTrigger) EnsureMaterialNearby(now time.Time) (bool, error) {
	if t == nil || t.world == nil || t.mover == nil {
		return false, fmt.Errorf("craft station is unavailable")
	}
	self, known := t.world.Self()
	if !known {
		return false, nil
	}
	mapID, mapIndex := t.world.MapTemplateID(), t.world.MapIndex()
	selectionMatches := t.station.valid() && t.station.VisualOnly &&
		t.station.TemplateID == materialVendorTemplateID &&
		t.station.MapID == mapID && t.station.MapIndex == mapIndex &&
		t.hasReservation && t.reservation.mapID == mapID &&
		t.reservation.mapIndex == mapIndex &&
		!stationCellOccupied(mapdata.Cell{X: t.reservation.cellX, Y: t.reservation.cellY},
			t.world.Entities(), t.world.SelfID())
	if selectionMatches && !reserveCraftStationCell(t.reservation, t.token, now) {
		selectionMatches = false
	}
	if !selectionMatches {
		t.releaseStation()
		spots := staticCraftStationSpots[mapID][materialVendorTemplateID]
		var npcPoint mapdata.Point
		var npcID uint32
		if npc, found := t.world.NearestByTemplate(materialVendorTemplateID, self.Position); found {
			npcID = npc.ID
			npcPoint = mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}
		} else if len(spots) > 0 {
			npcPoint = spots[int(t.stableHash()%uint64(len(spots)))]
		} else {
			return false, fmt.Errorf("material vendor %d is unavailable on map %d",
				materialVendorTemplateID, mapID)
		}
		standPoint, key, reserved := reserveServiceStandPoint(t.world, t.mover, t.token,
			npcPoint, materialVendorTemplateID, t.world.Entities(), t.stableHash(), now)
		if !reserved {
			t.capacityWait = true
			return false, nil
		}
		t.station = craftStationSelection{
			TemplateID: materialVendorTemplateID,
			Name:       "grocery",
			NPCID:      npcID,
			VisualOnly: true,
			MapID:      mapID,
			MapIndex:   mapIndex,
			NPCPoint:   npcPoint,
			StandPoint: standPoint,
		}
		t.reservation = key
		t.hasReservation = true
		t.capacityWait = false
		if t.log != nil {
			t.log.Event("CRAFT_STATION_SELECTED",
				"template", materialVendorTemplateID,
				"station", "grocery",
				"npc_id", npcID,
				"visual_only", true,
				"source", "static_or_live_spawn",
				"map_id", mapID,
				"map_index", mapIndex,
				"npc_x", npcPoint.X,
				"npc_y", npcPoint.Y,
				"stand_x", standPoint.X,
				"stand_y", standPoint.Y)
		}
	}
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if !serviceStationArrived(t.mover, from, t.station.StandPoint, t.station.NPCPoint) {
		if t.mover.Busy() {
			t.mover.Tick(now)
		} else if !now.Before(t.nextMovementAt) {
			t.mover.GoToExactCell(now, t.station.StandPoint, true)
			t.nextMovementAt = now.Add(craftStationMoveRetry)
		}
		return false, nil
	}
	if t.mover.Busy() {
		t.mover.Stop(now, "at_visual_craft_station")
	}
	return true, nil
}

func (t *NPCShopTrigger) SetOwner(role string) {
	if t == nil || t.owner == role {
		return
	}
	t.releaseStation()
	t.owner = role
}

func (t *NPCShopTrigger) CurrentStation() craftStationSelection {
	if t == nil {
		return craftStationSelection{}
	}
	return t.station
}

// EnsureForAction selects a live service NPC that can serve shopID. A zero
// shopID is a direct craft and may use the storage keeper as well as vendors.
func (t *NPCShopTrigger) EnsureForAction(shopID int, now time.Time) (bool, error) {
	if t == nil || t.world == nil || t.mover == nil {
		return false, fmt.Errorf("craft station is unavailable")
	}
	if shopID != 0 {
		if _, supported := materialShopOptions[shopID]; !supported {
			return false, fmt.Errorf("unsupported material shop %d", shopID)
		}
	}
	self, known := t.world.Self()
	if !known {
		return false, nil
	}
	if t.stationRequest != shopID {
		t.resetShop(now, "station_action_changed")
		t.stationRequest = shopID
		t.stationAttempts = 0
		t.discoveryTarget = craftStationDiscoveryTarget{}
		t.discoverySince = time.Time{}
		t.discoveryOverallSince = time.Time{}
		t.capacityWait = false
		t.resetIdentityRequest()
	}
	if !t.keepCurrentStation(shopID, now) {
		if t.station.valid() {
			t.releaseStation()
		}
		target, seek := t.selectStation(self, shopID, now)
		if !t.station.valid() {
			return t.seekStationSnapshot(self, shopID, target, seek, now)
		}
	}
	t.discoverySince = time.Time{}
	t.discoveryOverallSince = time.Time{}
	t.vendorID = t.station.NPCID
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if !serviceStationArrived(t.mover, from, t.station.StandPoint, t.station.NPCPoint) {
		if t.mover.Busy() {
			t.mover.Tick(now)
		} else if !now.Before(t.nextMovementAt) {
			t.mover.GoToExactCell(now, t.station.StandPoint, true)
			t.nextMovementAt = now.Add(craftStationMoveRetry)
		}
		return false, nil
	}
	if t.mover.Busy() {
		t.mover.Stop(now, "at_craft_station")
	}
	return true, nil
}

func (t *NPCShopTrigger) NextPacket(shopID int, now time.Time) ([]byte, bool, error) {
	return nil, false, fmt.Errorf("material NPC shop packets are disabled")
}

func (t *NPCShopTrigger) MarkPacketSent(now time.Time) {
}

func (t *NPCShopTrigger) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	return false
}

func (t *NPCShopTrigger) HandleSaleBox(sale gsshop.SaleBox, now time.Time) bool {
	return false
}

func (t *NPCShopTrigger) Reset() {
	if t == nil {
		return
	}
	t.resetShop(time.Now(), "reset")
	t.releaseStation()
	t.stationRequest = 0
	t.stationAttempts = 0
	t.discoveryTarget = craftStationDiscoveryTarget{}
	t.discoveryStandPoint = mapdata.Point{}
	t.discoverySince = time.Time{}
	t.discoveryOverallSince = time.Time{}
	t.nextMovementAt = time.Time{}
	t.capacityWait = false
	t.resetIdentityRequest()
}

func (t *NPCShopTrigger) resetShop(now time.Time, reason string) {
	t.setState(now, shopTriggerIdle, reason)
	t.shopID = 0
	t.stateSince = time.Time{}
	t.answerPacket = nil
	t.nextPacket = shopPacketNone
	t.terminalErr = nil
}

func (t *NPCShopTrigger) keepCurrentStation(shopID int, now time.Time) bool {
	if !t.station.valid() || !stationSupports(t.station.TemplateID, shopID) ||
		t.station.MapID != t.world.MapTemplateID() || t.station.MapIndex != t.world.MapIndex() ||
		!t.hasReservation {
		return false
	}
	npc, found := t.world.Entity(t.station.NPCID)
	if !found || npc.TemplateID != 0 && npc.TemplateID != t.station.TemplateID ||
		mapdata.PointToCell(mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}) !=
			mapdata.PointToCell(t.station.NPCPoint) {
		return false
	}
	if stationCellOccupied(mapdata.Cell{X: t.reservation.cellX, Y: t.reservation.cellY},
		t.world.Entities(), t.world.SelfID()) {
		return false
	}
	return reserveCraftStationCell(t.reservation, t.token, now)
}

func stationSupports(templateID uint16, shopID int) bool {
	for _, station := range craftStationCatalog {
		if station.templateID == templateID {
			return station.supports(shopID)
		}
	}
	return false
}

func (t *NPCShopTrigger) selectStation(self gsworld.Entity, shopID int,
	now time.Time) (craftStationDiscoveryTarget, bool) {
	wasCapacityWait := t.capacityWait
	t.capacityWait = false
	if wasCapacityWait {
		t.stationAttempts++
	}
	targets := staticCraftDiscoveryTargets(t.world.MapTemplateID(), shopID, t.stationHash())
	if len(targets) > 0 {
		entities := t.world.Entities()
		for _, target := range targets {
			resolved := make([]gsworld.Entity, 0, 1)
			unresolved := make([]gsworld.Entity, 0, 1)
			targetCell := mapdata.PointToCell(target.point)
			for _, entity := range entities {
				if entity.ID == 0 || entity.ID == self.ID || entity.Kind == 1 || entity.PlayerID != 0 {
					continue
				}
				entityPoint := mapdata.Point{X: entity.Position.X, Y: entity.Position.Y}
				if mapdata.PointToCell(entityPoint) != targetCell {
					continue
				}
				switch entity.TemplateID {
				case target.templateID:
					resolved = append(resolved, entity)
				case 0:
					// Mini-NPC sync can expose a live entity before its full template.
					// The authoritative catalog cell supplies the missing identity.
					unresolved = append(unresolved, entity)
				}
			}
			matches := resolved
			if len(matches) == 0 && len(unresolved) == 1 &&
				t.discoveryTarget.point == target.point &&
				t.discoveryStandPoint != (mapdata.Point{}) &&
				mapdata.PointToCell(mapdata.Point{X: self.Position.X, Y: self.Position.Y}) ==
					mapdata.PointToCell(t.discoveryStandPoint) {
				matches = unresolved
			}
			if len(matches) == 0 {
				return target, true
			}
			for _, entity := range matches {
				if t.reserveStation(entity, target.templateID, target.name, shopID, entities, now) {
					return craftStationDiscoveryTarget{}, false
				}
			}
			// This occurrence is live but full; try the next deterministic one.
		}
		t.capacityWait = true
		return targets[0], true
	}

	definitions := make([]craftStationDefinition, 0, len(craftStationCatalog))
	for _, station := range craftStationCatalog {
		if station.supports(shopID) {
			definitions = append(definitions, station)
		}
	}
	if len(definitions) == 0 {
		return craftStationDiscoveryTarget{}, false
	}
	hash := t.stationHash()
	start := int(hash % uint64(len(definitions)))
	entities := t.world.Entities()
	selfPoint := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	for definitionOffset := range definitions {
		definition := definitions[(start+definitionOffset)%len(definitions)]
		matches := make([]gsworld.Entity, 0, 2)
		for _, entity := range entities {
			if entity.ID != self.ID && entity.TemplateID == definition.templateID {
				matches = append(matches, entity)
			}
		}
		sort.SliceStable(matches, func(left, right int) bool {
			leftPoint := mapdata.Point{X: matches[left].Position.X, Y: matches[left].Position.Y}
			rightPoint := mapdata.Point{X: matches[right].Position.X, Y: matches[right].Position.Y}
			leftDistance := mapdata.Distance(selfPoint, leftPoint)
			rightDistance := mapdata.Distance(selfPoint, rightPoint)
			if leftDistance != rightDistance {
				return leftDistance < rightDistance
			}
			if leftPoint.X != rightPoint.X {
				return leftPoint.X < rightPoint.X
			}
			return leftPoint.Y < rightPoint.Y
		})
		for _, entity := range matches {
			if t.reserveStation(entity, definition.templateID, definition.name, shopID, entities, now) {
				return craftStationDiscoveryTarget{}, false
			}
		}
	}
	return craftStationDiscoveryTarget{}, false
}

func staticCraftDiscoveryTargets(mapID int32, shopID int, hash uint64) []craftStationDiscoveryTarget {
	spotsByTemplate := staticCraftStationSpots[mapID]
	if len(spotsByTemplate) == 0 {
		return nil
	}
	definitions := make([]craftStationDefinition, 0, len(craftStationCatalog))
	for _, station := range craftStationCatalog {
		if station.supports(shopID) && len(spotsByTemplate[station.templateID]) > 0 {
			definitions = append(definitions, station)
		}
	}
	if len(definitions) == 0 {
		return nil
	}
	start := int(hash % uint64(len(definitions)))
	targets := make([]craftStationDiscoveryTarget, 0, len(definitions)+4)
	for definitionOffset := range definitions {
		definition := definitions[(start+definitionOffset)%len(definitions)]
		spots := spotsByTemplate[definition.templateID]
		spotStart := int((hash + uint64(definition.templateID)*97) % uint64(len(spots)))
		for spotOffset := range spots {
			targets = append(targets, craftStationDiscoveryTarget{
				templateID: definition.templateID,
				name:       definition.name,
				point:      spots[(spotStart+spotOffset)%len(spots)],
			})
		}
	}
	return targets
}

func (t *NPCShopTrigger) reserveStation(entity gsworld.Entity, templateID uint16, name string, shopID int,
	entities []gsworld.Entity, now time.Time) bool {
	standPoint, key, reserved := t.reserveStandPoint(entity, templateID, entities, t.stationHash(), now)
	if !reserved {
		return false
	}
	if t.hasReservation && t.reservation != key {
		releaseCraftStationCell(t.reservation, t.token)
	}
	t.stationAttempts = 0
	t.station = craftStationSelection{
		TemplateID: templateID,
		Name:       name,
		NPCID:      entity.ID,
		MapID:      t.world.MapTemplateID(),
		MapIndex:   t.world.MapIndex(),
		NPCPoint:   mapdata.Point{X: entity.Position.X, Y: entity.Position.Y},
		StandPoint: standPoint,
	}
	t.reservation = key
	t.hasReservation = true
	t.discoveryStandPoint = mapdata.Point{}
	t.discoveryOverallSince = time.Time{}
	if t.log != nil {
		t.log.Event("CRAFT_STATION_SELECTED",
			"template", templateID,
			"resolved_template", entity.TemplateID,
			"station", name,
			"npc_id", entity.ID,
			"shop", shopID,
			"map_id", t.station.MapID,
			"map_index", t.station.MapIndex,
			"npc_x", t.station.NPCPoint.X,
			"npc_y", t.station.NPCPoint.Y,
			"stand_x", standPoint.X,
			"stand_y", standPoint.Y)
	}
	return true
}

// Vành đứng quanh một NPC dịch vụ.
//
// Bot KHÔNG đối thoại với NPC nào cả. Cường hoá, chuyển cường hoá, đổi ngũ hành
// hồn thạch, mua nguyên liệu chế, nhận phi phong — tất cả đều đi qua cầu nối
// bot_ops / bot_item_grant: bot gọi thẳng lên server, server tự thao tác túi đồ.
// NPC chỉ là chốt VỊ TRÍ để cảnh trong game hợp lý (đứng ở Dã Luyện Đại Sư thì
// mới được chuyển cường hoá, đứng ở Tiền Trang thì mới được nhận phi phong).
//
// This is the fleet-wide placement contract for every service NPC: storage,
// weapon, armor, jewelry, grocery, forge master, and money bank. Active work,
// ambient hangout, and settled parking all share these rings.
//
// Keep the crowd inside the server's exact 8-cell validation range. Rings 2..8
// provide roughly 200 usable cells after the Euclidean distance and walkability
// checks, but bots no longer look detached from the service NPC.
const (
	serviceStandMinimumRadiusCells = 2
	serviceStandMaximumRadiusCells = 8
	// serviceStationBandMPS là cùng một ngưỡng, tính bằng MPS, dùng cho các phép
	// so khoảng cách không quy về ô.
	serviceStationBandMPS = float64(serviceStandMaximumRadiusCells * mapdata.CellSize)
)

// withinServiceStationBand cho biết nhân vật có đang đứng trong khu vực của NPC
// dịch vụ hay không. Đây là bản sao phía Go của chốt khoảng cách trong Lua.
func withinServiceStationBand(from, npcPoint mapdata.Point) bool {
	return mapdata.Distance(from, npcPoint) <= serviceStationBandMPS
}

// serviceStationArrived cho biết nhân vật đã đứng đủ gần quầy dịch vụ để gọi
// lên server hay chưa. Dùng chung cho Dã Luyện Đại Sư, Tiền Trang, tạp hoá và
// mọi quầy chế đồ.
//
// KHÔNG so ô đã đặt chỗ. Ô đặt chỗ chỉ là chỗ NGẮM, và phép so ô sai theo hai
// đường cùng lúc:
//
//   - Ô đặt chỗ không phải ô bot dừng chân. Bot không được đứng chồng nhau, nên
//     Mover.normalizedDestination nắn đích sang ô đi được gần nhất; đích tới nơi
//     thường lệch một hai ô so với ô đã giữ.
//   - Vị trí của CHÍNH bot đi theo vòng đồng bộ round-robin của region, tức ảnh
//     chụp của 5–10 giây trước (xem phase6_freshness.go). Ngay sau khi tới nơi,
//     phép so ô vẫn báo "chưa tới" thêm vài giây nữa.
//
// Hậu quả đo được trên log 26/08/2026: 46 lần
// "forge master station unresolvable for 1m30s" — nhân vật chạy tới quầy, không
// bao giờ được công nhận là đã tới, hết 90 giây thì FAILED_RETRYABLE nhả sạch
// lease, FOLLOW_LEADER cướp làn di chuyển và kéo nó đi, rồi vòng lặp lặp lại.
// Đó đúng là "chạy tới dã luyện đại sư xong bỏ đi rồi quay lại rất nhiều lần"
// (mục 1) và nửa sau của "cường hoá được 1 lần xong bỏ đi" (mục 2).
//
// Thước đúng là VÀNH DỊCH VỤ 8 ô — chính chốt mà server dùng
// (bot_item_grant.lua:ValidateMoneyBankProximity, probe trả range_cells = 8).
// Bot không đối thoại với NPC nào cả; nó chỉ cần đứng đủ gần rồi gọi thẳng lên
// server.
//
// Ba bằng chứng, xét theo thứ tự chắc chắn giảm dần:
//
//   - đứng đúng ô đã đặt chỗ;
//   - ảnh chụp vị trí nằm trong vành;
//   - hành trình vừa ĐI HẾT và đích của nó nằm trong vành — hiểu biết cục bộ của
//     Mover, có SỚM HƠN gói đồng bộ kế tiếp. Xem Mover.LastArrival.
func serviceStationArrived(mover *Mover, from, standPoint, npcPoint mapdata.Point) bool {
	arrived, _ := serviceStationArrival(mover, from, standPoint, npcPoint)
	return arrived
}

// serviceStationArrival trả thêm BẰNG CHỨNG đã dùng để kết luận, cho log.
//
// Cần tên của bằng chứng chứ không chỉ true/false: khi một nhân vật lại đứng
// loanh quanh ở quầy, câu hỏi đầu tiên luôn là "nó nghĩ nó đang ở đâu, và tin
// vào cái gì". Ba nguồn — ô đặt chỗ, ảnh chụp vị trí, trí nhớ của Mover — hỏng
// theo ba kiểu khác nhau và cần phân biệt được trong log.
func serviceStationArrival(mover *Mover, from, standPoint, npcPoint mapdata.Point) (bool, string) {
	if mapdata.PointToCell(from) == mapdata.PointToCell(standPoint) {
		return true, "reserved_cell"
	}
	if withinServiceStationBand(from, npcPoint) {
		return true, "snapshot_in_band"
	}
	if arrival, known := mover.LastArrival(); known {
		if withinServiceStationBand(arrival, npcPoint) {
			return true, "journey_ended_in_band"
		}
		return false, "journey_ended_outside_band"
	}
	if mover != nil && mover.Busy() {
		return false, "travelling"
	}
	return false, "snapshot_outside_band"
}

// serviceRingOffset trả về ô thứ index trên vành vuông bán kính radius quanh gốc,
// đi theo chiều kim đồng hồ. Dùng chung cho mọi quầy dịch vụ.
func serviceRingOffset(radius, index int) mapdata.Cell {
	side := radius * 2
	switch {
	case index < side:
		return mapdata.Cell{X: int32(-radius + index), Y: int32(-radius)}
	case index < side*2:
		return mapdata.Cell{X: int32(radius), Y: int32(-radius + index - side)}
	case index < side*3:
		return mapdata.Cell{X: int32(radius - index + side*2), Y: int32(radius)}
	default:
		return mapdata.Cell{X: int32(-radius), Y: int32(radius - index + side*3)}
	}
}

// This odd stride rotates adjacent spread slots to different cells in a ring.
const serviceStandSlotStride = 313

// Search inner rings before outer rings. The seed only rotates candidates
// inside a ring, so distance never grows while a closer cell remains free.
func forEachServiceStandCell(npcCell mapdata.Cell, seed uint64,
	visit func(cell mapdata.Cell) bool) bool {
	for radius := serviceStandMinimumRadiusCells; radius <= serviceStandMaximumRadiusCells; radius++ {
		ringCount := radius * 8
		start := int((seed + uint64(radius)*131) % uint64(ringCount))
		for index := 0; index < ringCount; index++ {
			offset := serviceRingOffset(radius, (start+index)%ringCount)
			if visit(mapdata.Cell{X: npcCell.X + offset.X, Y: npcCell.Y + offset.Y}) {
				return true
			}
		}
	}
	return false
}

func (t *NPCShopTrigger) reserveStandPoint(npc gsworld.Entity, templateID uint16, entities []gsworld.Entity,
	hash uint64, now time.Time) (mapdata.Point, craftStationCellKey, bool) {
	return reserveServiceStandPoint(t.world, t.mover, t.token,
		mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}, templateID, entities, hash, now)
}

func reserveServiceStandPoint(world *gsworld.World, mover *Mover, token uint64,
	npcPoint mapdata.Point, templateID uint16, entities []gsworld.Entity,
	hash uint64, now time.Time) (mapdata.Point, craftStationCellKey, bool) {
	if world == nil || mover == nil || token == 0 {
		return mapdata.Point{}, craftStationCellKey{}, false
	}
	npcCell := mapdata.PointToCell(npcPoint)
	seed := hash + uint64(templateID) + uint64(uint32(npcCell.X))*33 +
		uint64(uint32(npcCell.Y))*97
	if mover.config.SpreadSlot > 0 {
		seed = uint64(mover.config.SpreadSlot-1)*serviceStandSlotStride + uint64(templateID)*131 +
			uint64(uint32(npcCell.X))*33 + uint64(uint32(npcCell.Y))*97
	}
	var standPoint mapdata.Point
	var standKey craftStationCellKey
	reserved := forEachServiceStandCell(npcCell, seed, func(cell mapdata.Cell) bool {
		point := mapdata.CellCenter(cell)
		if !walkableServiceStationPoint(mover, world.MapTemplateID(), cell, &point) ||
			!withinServiceStationBand(point, npcPoint) ||
			configuredServiceStationCellOccupied(mover, world.MapTemplateID(), cell) ||
			stationCellOccupied(cell, entities, world.SelfID()) {
			return false
		}
		key := craftStationCellKey{
			mapID: world.MapTemplateID(), mapIndex: world.MapIndex(),
			cellX: cell.X, cellY: cell.Y,
		}
		if !reserveCraftStationCell(key, token, now) {
			return false
		}
		standPoint, standKey = point, key
		return true
	})
	if !reserved {
		return mapdata.Point{}, craftStationCellKey{}, false
	}
	return standPoint, standKey, true
}

func staticCraftStationCellOccupied(mapID int32, cell mapdata.Cell) bool {
	for _, spots := range staticCraftStationSpots[mapID] {
		for _, spot := range spots {
			if mapdata.PointToCell(spot) == cell {
				return true
			}
		}
	}
	return false
}

func configuredServiceStationCellOccupied(mover *Mover, mapID int32, cell mapdata.Cell) bool {
	if staticCraftStationCellOccupied(mapID, cell) {
		return true
	}
	if mover == nil {
		return false
	}
	for _, spot := range mover.config.ForgeMasterSpots[mapID] {
		if mapdata.PointToCell(spot) == cell {
			return true
		}
	}
	for _, spot := range mover.config.MoneyBankSpots[mapID] {
		if mapdata.PointToCell(spot) == cell {
			return true
		}
	}
	return false
}

func walkableServiceStationPoint(mover *Mover, mapID int32, cell mapdata.Cell,
	point *mapdata.Point) bool {
	if mover == nil || mover.router == nil || !mover.router.Known(mapID) {
		return true
	}
	walkable, ok := mover.router.NearestWalkable(mapID, *point)
	if !ok || mapdata.PointToCell(walkable) != cell {
		return false
	}
	*point = walkable
	return true
}

func stationCellOccupied(cell mapdata.Cell, entities []gsworld.Entity, selfID uint32) bool {
	for _, entity := range entities {
		if entity.ID == selfID {
			continue
		}
		if mapdata.PointToCell(mapdata.Point{X: entity.Position.X, Y: entity.Position.Y}) == cell {
			return true
		}
	}
	return false
}

func (t *NPCShopTrigger) seekStationSnapshot(self gsworld.Entity, shopID int,
	target craftStationDiscoveryTarget, hasTarget bool, now time.Time) (bool, error) {
	if hasTarget && (t.discoveryTarget.templateID != target.templateID ||
		t.discoveryTarget.point != target.point) {
		if t.hasReservation && !t.station.valid() {
			releaseCraftStationCell(t.reservation, t.token)
			t.reservation = craftStationCellKey{}
			t.hasReservation = false
		}
		t.discoveryTarget = target
		t.discoveryStandPoint = mapdata.Point{}
		t.discoverySince = now
		t.resetIdentityRequest()
		t.identityNextAt = now.Add(craftStationIdentityGrace +
			time.Duration(t.stableHash()%3000)*time.Millisecond)
		if t.log != nil {
			t.log.Event("CRAFT_STATION_DISCOVERY",
				"template", target.templateID,
				"station", target.name,
				"shop", shopID,
				"map_id", t.world.MapTemplateID(),
				"target_x", target.point.X,
				"target_y", target.point.Y,
				"capacity_wait", t.capacityWait)
		}
	} else if t.discoverySince.IsZero() {
		t.discoverySince = now
	}
	if t.discoveryOverallSince.IsZero() {
		t.discoveryOverallSince = now
	}
	if now.Sub(t.discoveryOverallSince) >= craftStationDiscoveryLimit {
		if t.log != nil {
			t.log.Event("CRAFT_STATION_DISCOVERY_LIMIT",
				"template", target.templateID,
				"station", target.name,
				"shop", shopID,
				"map_id", t.world.MapTemplateID(),
				"capacity_wait", t.capacityWait,
				"identity_attempts", t.identityAttempts,
				"limit_seconds", int(craftStationDiscoveryLimit.Seconds()),
				"target_seconds", int(craftStationTargetLimit.Seconds()))
		}
		if t.capacityWait {
			return false, fmt.Errorf("all craft station cells for shop %d are occupied on map %d",
				shopID, t.world.MapTemplateID())
		}
		return false, fmt.Errorf("live craft station for shop %d is unavailable on map %d",
			shopID, t.world.MapTemplateID())
	}
	if hasTarget && now.Sub(t.discoverySince) >= craftStationTargetLimit {
		if t.log != nil {
			t.log.Event("CRAFT_STATION_TARGET_ROTATE",
				"template", target.templateID, "station", target.name,
				"shop", shopID, "map_id", t.world.MapTemplateID(),
				"elapsed_seconds", int(now.Sub(t.discoverySince).Seconds()))
		}
		if t.hasReservation && !t.station.valid() {
			releaseCraftStationCell(t.reservation, t.token)
			t.reservation = craftStationCellKey{}
			t.hasReservation = false
		}
		t.stationAttempts++
		t.discoveryTarget = craftStationDiscoveryTarget{}
		t.discoveryStandPoint = mapdata.Point{}
		t.discoverySince = time.Time{}
		t.resetIdentityRequest()
		return false, nil
	}
	// Never walk to an unreserved legacy fallback. Every supported city and
	// village has an authoritative station catalog; unknown maps wait for a
	// live/catalog target and then fail safe at the bounded discovery limit.
	if !hasTarget {
		return false, nil
	}
	if t.discoveryStandPoint == (mapdata.Point{}) {
		pseudoNPC := gsworld.Entity{Position: gsworld.Position{X: target.point.X, Y: target.point.Y}}
		standPoint, key, reserved := t.reserveStandPoint(
			pseudoNPC, target.templateID, t.world.Entities(), t.stationHash(), now)
		if !reserved {
			t.capacityWait = true
			return false, nil
		}
		t.discoveryStandPoint = standPoint
		t.reservation = key
		t.hasReservation = true
		if t.log != nil {
			t.log.Event("CRAFT_STATION_DISCOVERY_SLOT",
				"template", target.templateID,
				"station", target.name,
				"shop", shopID,
				"npc_x", target.point.X,
				"npc_y", target.point.Y,
				"stand_x", standPoint.X,
				"stand_y", standPoint.Y)
		}
	}
	spot := t.discoveryStandPoint
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if !serviceStationArrived(t.mover, from, spot, target.point) {
		if t.mover.Busy() {
			t.mover.Tick(now)
		} else if !now.Before(t.nextMovementAt) {
			t.mover.GoToExactCell(now, spot, true)
			t.nextMovementAt = now.Add(craftStationMoveRetry)
		}
	} else if t.mover.Busy() {
		t.mover.Stop(now, "craft_station_discovery_range")
	}
	return false, nil
}

func (t *NPCShopTrigger) requestStationIdentity(target craftStationDiscoveryTarget, now time.Time) {
}

func (t *NPCShopTrigger) resetIdentityRequest() {
	t.identityNextAt = time.Time{}
	t.identityAttempts = 0
}

func (t *NPCShopTrigger) stableHash() uint64 {
	hash := uint64(1469598103934665603)
	identity := t.owner
	if identity == "" && t.mover != nil && t.mover.config.SpreadSlot > 0 {
		identity = fmt.Sprintf("slot:%d", t.mover.config.SpreadSlot)
	}
	if identity == "" {
		identity = fmt.Sprintf("owner:%d", t.token)
	}
	for index := range identity {
		hash ^= uint64(identity[index])
		hash *= 1099511628211
	}
	return hash
}

// stationHash làm rung điểm khởi đầu của vòng quay lựa chọn trạm theo mỗi lần
// thử lại. Cùng một bot luôn chọn cùng một thứ tự khi trạm còn trống, nhưng
// khi toàn bộ trạm đều đầy (capacity wait) thì mỗi lần thử lại lại bắt đầu từ
// một vị trí khác — tránh cả đàn bot 300 con dồn vào cùng một dãy thứ tự cố
// định như phase 4 (station_goal_collisions tới 7-8 bot/trạm, CRAFT_BLOCKED
// shop 16 = 428 lần).
func (t *NPCShopTrigger) stationHash() uint64 {
	hash := t.stableHash()
	if t.stationAttempts <= 0 {
		return hash
	}
	return hash ^ uint64(t.stationAttempts)*1099511628211
}

func (t *NPCShopTrigger) releaseStation() {
	if t == nil {
		return
	}
	if t.hasReservation {
		releaseCraftStationCell(t.reservation, t.token)
	}
	t.station = craftStationSelection{}
	t.reservation = craftStationCellKey{}
	t.hasReservation = false
	t.discoveryStandPoint = mapdata.Point{}
	t.vendorID = 0
}

func (t *NPCShopTrigger) setState(now time.Time, state shopTriggerState, reason string) {
	if t == nil || t.state == state {
		return
	}
	previous := t.state
	enteredAt := t.stateSince
	t.state = state
	t.stateSince = now
	logFSMTransition(t.log, "craft_shop", previous.name(), state.name(), reason,
		now, enteredAt,
		"shop", t.shopID,
		"vendor_id", t.vendorID,
		"terminal_error", t.terminalErr)
}

func nearestShopSpot(spots []mapdata.Point, from gsworld.Position) (mapdata.Point, bool) {
	if len(spots) == 0 {
		return mapdata.Point{}, false
	}
	fromPoint := mapdata.Point{X: from.X, Y: from.Y}
	best := spots[0]
	bestDistance := mapdata.Distance(fromPoint, best)
	for _, spot := range spots[1:] {
		if distance := mapdata.Distance(fromPoint, spot); distance < bestDistance {
			best = spot
			bestDistance = distance
		}
	}
	return best, true
}

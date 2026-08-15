package botbehavior

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsdialog"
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
	return station.TemplateID != 0 && station.NPCID != 0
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

// CraftShopTrigger opens and confirms a material shop without bypassing the
// NPC dialog. The controller remains responsible for pacing returned packets.
type CraftShopTrigger interface {
	EnsureNearby(now time.Time) (ready bool, err error)
	NextPacket(shopID int, now time.Time) (packet []byte, ready bool, err error)
	MarkPacketSent(now time.Time)
	HandleDialog(script gsitem.UIScript, now time.Time) bool
	HandleSaleBox(sale gsshop.SaleBox, now time.Time) bool
	Reset()
}

// craftStationTrigger extends the legacy single-vendor trigger with
// capability-aware station selection and placement telemetry.
type craftStationTrigger interface {
	CraftShopTrigger
	EnsureForAction(shopID int, now time.Time) (ready bool, err error)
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
	return t.EnsureForAction(0, now)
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
	if mapdata.PointToCell(from) != mapdata.PointToCell(t.station.StandPoint) {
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
	if t == nil || t.world == nil || t.mover == nil {
		return nil, false, fmt.Errorf("material shop trigger is unavailable")
	}
	if _, ok := materialShopOptions[shopID]; !ok {
		return nil, false, fmt.Errorf("unsupported material shop %d", shopID)
	}
	nearby, err := t.EnsureForAction(shopID, now)
	if err != nil || !nearby {
		return nil, false, err
	}
	if t.shopID != shopID {
		t.resetShop(now, "shop_changed")
		t.shopID = shopID
	}
	if t.terminalErr != nil {
		return nil, false, t.terminalErr
	}
	if t.state == shopTriggerReady {
		return nil, true, nil
	}
	if t.state == shopTriggerAnswerReady {
		t.nextPacket = shopPacketAnswer
		return append([]byte(nil), t.answerPacket...), false, nil
	}
	if t.state == shopTriggerWaitDialog || t.state == shopTriggerWaitSale {
		if now.Sub(t.stateSince) < 10*time.Second {
			return nil, false, nil
		}
		t.setState(now, shopTriggerIdle, "receipt_timeout")
		t.vendorID = 0
		t.answerPacket = nil
	}

	vendor, found := t.world.Entity(t.station.NPCID)
	if !found || vendor.TemplateID != 0 && vendor.TemplateID != t.station.TemplateID {
		t.releaseStation()
		return nil, false, nil
	}
	self, known := t.world.Self()
	if !known || mapdata.Distance(
		mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		mapdata.Point{X: vendor.Position.X, Y: vendor.Position.Y},
	) > gsdialog.InteractRadius {
		return nil, false, nil
	}
	t.vendorID = vendor.ID
	t.nextPacket = shopPacketOpen
	return gsdialog.BuildOpen(t.vendorID), false, nil
}

func (t *NPCShopTrigger) MarkPacketSent(now time.Time) {
	if t == nil {
		return
	}
	switch t.nextPacket {
	case shopPacketOpen:
		t.setState(now, shopTriggerWaitDialog, "open_sent")
	case shopPacketAnswer:
		t.setState(now, shopTriggerWaitSale, "answer_sent")
		t.answerPacket = nil
	}
	t.nextPacket = shopPacketNone
}

func (t *NPCShopTrigger) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if t == nil || t.state != shopTriggerWaitDialog || script.UIID != gsitem.UISelectDialog {
		return false
	}
	option := materialShopOptions[t.shopID]
	index, ok := matchDialogOption(script.Options, option)
	if !ok {
		return false
	}
	t.answerPacket = gsitem.BuildSelectUI(int32(index), 0, 0, 0)
	t.setState(now, shopTriggerAnswerReady, "dialog_matched")
	return true
}

func (t *NPCShopTrigger) HandleSaleBox(sale gsshop.SaleBox, now time.Time) bool {
	if t == nil || t.state != shopTriggerWaitSale || int(sale.ShopID) != t.shopID {
		return false
	}
	if sale.Scale != 100 || sale.CurrencyType != 1 {
		t.terminalErr = fmt.Errorf("material shop %d has scale=%d currency=%d, want 100/1",
			t.shopID, sale.Scale, sale.CurrencyType)
		if t.log != nil {
			t.log.Error("CRAFT_SHOP_RECEIPT_REJECTED",
				"shop", t.shopID,
				"vendor_id", t.vendorID,
				"scale", sale.Scale,
				"currency", sale.CurrencyType,
				"error", t.terminalErr)
		}
		return true
	}
	t.setState(now, shopTriggerReady, "sale_box_confirmed")
	if t.log != nil {
		t.log.Event("CRAFT_SHOP_READY", "shop", t.shopID, "vendor_id", t.vendorID)
	}
	return true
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
		t.station.MapID != t.world.MapTemplateID() || t.station.MapIndex != t.world.MapIndex() {
		return false
	}
	npc, found := t.world.Entity(t.station.NPCID)
	if !found || npc.TemplateID != 0 && npc.TemplateID != t.station.TemplateID ||
		mapdata.PointToCell(mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}) !=
			mapdata.PointToCell(t.station.NPCPoint) {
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

var craftStationOffsets = [...]mapdata.Cell{
	{X: 0, Y: -4}, {X: 2, Y: -4}, {X: 4, Y: -4}, {X: 4, Y: -2},
	{X: 4, Y: 0}, {X: 4, Y: 2}, {X: 4, Y: 4}, {X: 2, Y: 4},
	{X: 0, Y: 4}, {X: -2, Y: 4}, {X: -4, Y: 4}, {X: -4, Y: 2},
	{X: -4, Y: 0}, {X: -4, Y: -2}, {X: -4, Y: -4}, {X: -2, Y: -4},
	{X: 0, Y: -6}, {X: 2, Y: -6}, {X: 6, Y: -2}, {X: 6, Y: 0},
	{X: 6, Y: 2}, {X: 2, Y: 6}, {X: 0, Y: 6}, {X: -2, Y: 6},
	{X: -6, Y: 2}, {X: -6, Y: 0}, {X: -6, Y: -2}, {X: -2, Y: -6},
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
	start := int((hash + uint64(templateID) + uint64(uint32(npcCell.X))*33 +
		uint64(uint32(npcCell.Y))*97) % uint64(len(craftStationOffsets)))
	for offsetIndex := range craftStationOffsets {
		offset := craftStationOffsets[(start+offsetIndex)%len(craftStationOffsets)]
		cell := mapdata.Cell{X: npcCell.X + offset.X, Y: npcCell.Y + offset.Y}
		point := mapdata.CellCenter(cell)
		if !walkableServiceStationPoint(mover, world.MapTemplateID(), cell, &point) ||
			staticCraftStationCellOccupied(world.MapTemplateID(), cell) ||
			stationCellOccupied(cell, entities, world.SelfID()) {
			continue
		}
		key := craftStationCellKey{
			mapID: world.MapTemplateID(), mapIndex: world.MapIndex(),
			cellX: cell.X, cellY: cell.Y,
		}
		if reserveCraftStationCell(key, token, now) {
			return point, key, true
		}
	}
	return mapdata.Point{}, craftStationCellKey{}, false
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
	spot := target.point
	found := hasTarget
	if hasTarget {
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
		spot = t.discoveryStandPoint
	}
	if !found {
		spot, found = nearestShopSpot(t.spots[t.world.MapTemplateID()], self.Position)
	}
	if !found {
		return false, nil
	}
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if hasTarget && mapdata.PointToCell(from) != mapdata.PointToCell(spot) {
		if t.mover.Busy() {
			t.mover.Tick(now)
		} else if !now.Before(t.nextMovementAt) {
			t.mover.GoToExactCell(now, spot, true)
			t.nextMovementAt = now.Add(craftStationMoveRetry)
		}
	} else if !hasTarget && mapdata.Distance(from, spot) > gsdialog.InteractRadius {
		if t.mover.Busy() {
			t.mover.Tick(now)
		} else if !now.Before(t.nextMovementAt) {
			t.mover.GoTo(now, spot, true)
			t.nextMovementAt = now.Add(craftStationMoveRetry)
		}
	} else if t.mover.Busy() {
		t.mover.Stop(now, "craft_station_discovery_range")
	}
	if hasTarget && mapdata.PointToCell(from) == mapdata.PointToCell(spot) {
		t.requestStationIdentity(target, now)
	}
	return false, nil
}

func (t *NPCShopTrigger) requestStationIdentity(target craftStationDiscoveryTarget, now time.Time) {
	if t == nil || t.mover == nil || t.mover.send == nil {
		return
	}
	if t.identityAttempts >= craftStationIdentityMax {
		if t.identityExhaustedLoggedAt.IsZero() ||
			now.Sub(t.identityExhaustedLoggedAt) >= craftStationIdentityRetry {
			t.identityExhaustedLoggedAt = now
			if t.log != nil {
				t.log.Event("CRAFT_STATION_IDENTITY_EXHAUSTED",
					"template", target.templateID,
					"station", target.name,
					"attempts", t.identityAttempts,
					"max_attempts", craftStationIdentityMax,
					"hint", "npc_identity_unresolved_server_side")
			}
		}
		return
	}
	if now.Before(t.identityNextAt) {
		return
	}
	targetCell := mapdata.PointToCell(target.point)
	for _, entity := range t.world.Entities() {
		if entity.ID == 0 || entity.ID == t.world.SelfID() || entity.Kind == 1 || entity.PlayerID != 0 {
			continue
		}
		point := mapdata.Point{X: entity.Position.X, Y: entity.Position.Y}
		if mapdata.PointToCell(point) != targetCell {
			continue
		}
		if entity.TemplateID != 0 && entity.TemplateID != target.templateID {
			if t.identityMismatchLoggedAt.IsZero() ||
				now.Sub(t.identityMismatchLoggedAt) >= craftStationIdentityRetry {
				t.identityMismatchLoggedAt = now
				if t.log != nil {
					t.log.Event("CRAFT_STATION_NPC_TEMPLATE_MISMATCH",
						"npc_id", entity.ID,
						"resolved_template", entity.TemplateID,
						"expected_template", target.templateID,
						"station", target.name,
						"shop", t.shopID,
						"map_id", t.world.MapTemplateID(),
						"cell_x", targetCell.X,
						"cell_y", targetCell.Y,
						"hint", "npc_resolved_but_does_not_match_catalog")
				}
			}
			continue
		}
		if entity.TemplateID != 0 {
			continue
		}
		if !allowCraftStationIdentityPacket(now) {
			t.identityNextAt = now.Add(craftStationMoveRetry +
				time.Duration(t.stableHash()%500)*time.Millisecond)
			return
		}
		if err := t.mover.send.Send(buildRequestNpc(entity.ID)); err != nil {
			if SendThrottled(err) {
				t.identityNextAt = now.Add(craftStationMoveRetry)
				return
			}
			t.identityAttempts++
			t.identityNextAt = now.Add(craftStationIdentityRetry)
			if t.log != nil {
				t.log.Error("CRAFT_STATION_SYNC_REQUEST_FAIL",
					"npc_id", entity.ID,
					"template", target.templateID,
					"attempt", t.identityAttempts,
					"error", err)
			}
			return
		}
		t.identityAttempts++
		t.identityNextAt = now.Add(craftStationIdentityRetry)
		if t.log != nil {
			t.log.Debug("CRAFT_STATION_SYNC_REQUESTED",
				"npc_id", entity.ID,
				"template", target.templateID,
				"attempt", t.identityAttempts)
		}
		return
	}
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

func ensureNearNPCStation(world *gsworld.World, mover *Mover, spots map[int32][]mapdata.Point,
	templateID uint16, now time.Time, stopReason string) (bool, error) {
	if world == nil || mover == nil {
		return false, fmt.Errorf("npc station %d is unavailable", templateID)
	}
	self, known := world.Self()
	if !known {
		return false, nil
	}
	target := mapdata.Point{}
	if npc, found := world.NearestByTemplate(templateID, self.Position); found {
		target = mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}
	} else {
		var ok bool
		target, ok = nearestShopSpot(spots[world.MapTemplateID()], self.Position)
		if !ok {
			return false, fmt.Errorf("npc station %d is unavailable on map %d",
				templateID, world.MapTemplateID())
		}
	}
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if mapdata.Distance(from, target) > gsdialog.InteractRadius {
		if mover.Busy() {
			mover.Tick(now)
		} else {
			mover.GoTo(now, target, true)
		}
		return false, nil
	}
	if mover.Busy() {
		mover.Stop(now, stopReason)
	}
	return true, nil
}

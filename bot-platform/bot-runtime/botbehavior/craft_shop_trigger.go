package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsdialog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsshop"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	materialVendorTemplateID uint16 = 3565
	forgeMasterTemplateID    uint16 = 3574
	moneyBankTemplateID      uint16 = 3567
)

var materialShopOptions = map[int]string{
	16: "Khoáng thạch",
	17: "Vải",
	18: "Thuốc",
	19: "Gỗ",
	20: "Da",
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

// NPCShopTrigger walks to Bất Động Tiên Sinh, selects the material category by
// text, and trusts only the matching SALE_BOX_SYNC before a buy is allowed.
type NPCShopTrigger struct {
	log   *botlog.Logger
	world *gsworld.World
	mover *Mover
	spots map[int32][]mapdata.Point

	shopID       int
	state        shopTriggerState
	stateSince   time.Time
	vendorID     uint32
	answerPacket []byte
	nextPacket   shopTriggerPacket
	terminalErr  error
}

func NewNPCShopTrigger(log *botlog.Logger, world *gsworld.World, mover *Mover,
	spots map[int32][]mapdata.Point) *NPCShopTrigger {
	return &NPCShopTrigger{log: log, world: world, mover: mover, spots: spots}
}

func (t *NPCShopTrigger) EnsureNearby(now time.Time) (bool, error) {
	if t == nil {
		return false, fmt.Errorf("material vendor station is unavailable")
	}
	return ensureNearNPCStation(t.world, t.mover, t.spots, materialVendorTemplateID,
		now, "at_material_vendor")
}

func (t *NPCShopTrigger) NextPacket(shopID int, now time.Time) ([]byte, bool, error) {
	if t == nil || t.world == nil || t.mover == nil {
		return nil, false, fmt.Errorf("material shop trigger is unavailable")
	}
	if _, ok := materialShopOptions[shopID]; !ok {
		return nil, false, fmt.Errorf("unsupported material shop %d", shopID)
	}
	if t.shopID != shopID {
		t.Reset()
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

	self, known := t.world.Self()
	if !known {
		return nil, false, nil
	}
	vendor, found := t.world.NearestByTemplate(materialVendorTemplateID, self.Position)
	if !found {
		spot, ok := nearestShopSpot(t.spots[t.world.MapTemplateID()], self.Position)
		if !ok {
			return nil, false, fmt.Errorf("material vendor %d is unavailable on map %d",
				materialVendorTemplateID, t.world.MapTemplateID())
		}
		if mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y}, spot) > gsdialog.InteractRadius {
			if !t.mover.Busy() {
				t.mover.GoTo(now, spot, true)
			}
		}
		return nil, false, nil
	}

	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	target := mapdata.Point{X: vendor.Position.X, Y: vendor.Position.Y}
	if mapdata.Distance(from, target) > gsdialog.InteractRadius {
		if !t.mover.Busy() {
			t.mover.GoTo(now, target, true)
		}
		return nil, false, nil
	}
	if t.mover.Busy() {
		t.mover.Stop(now, "at_material_vendor")
	}
	t.vendorID = vendor.ID
	t.nextPacket = shopPacketOpen
	return gsdialog.BuildOpen(vendor.ID), false, nil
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
	t.setState(time.Now(), shopTriggerIdle, "reset")
	t.shopID = 0
	t.stateSince = time.Time{}
	t.vendorID = 0
	t.answerPacket = nil
	t.nextPacket = shopPacketNone
	t.terminalErr = nil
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

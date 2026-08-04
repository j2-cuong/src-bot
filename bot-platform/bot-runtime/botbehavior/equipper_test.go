package botbehavior

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func equipTestConfig() Config {
	config := DefaultConfig()
	config.EnableTeam = false
	config.EnableMovement = false
	config.EnableMount = false
	config.EnableFollowLeader = false
	config.EnableSpread = false
	config.EnableOnboard = false
	config.EnableItemGrant = false
	config.EnableOrganization = false
	config.EnableAutoEquip = true
	config.AutoEquipInterval = time.Hour
	config.AutoEquipDelay = 100 * time.Millisecond
	config.AutoEquipTimeout = time.Second
	return config
}

func equipCurPlayerPacket(npcID uint32, sex, faction, route byte) gsprotocol.Packet {
	payload := make([]byte, 50)
	payload[0] = gschar.ProtocolCurPlayer
	gsprotocol.PutU32(payload, 1, npcID)
	payload[34] = sex
	payload[35] = faction | route<<4
	return gsprotocol.Packet{Protocol: gschar.ProtocolCurPlayer, Payload: payload}
}

func equipNpcPacket(npcID uint32, level byte) gsprotocol.Packet {
	payload := make([]byte, 46)
	payload[0] = gschar.ProtocolSyncNpc
	gsprotocol.PutU16(payload, 1, uint16(len(payload)-1))
	gsprotocol.PutU32(payload, 3, npcID)
	gsprotocol.PutU16(payload, 11, uint16(level)<<4)
	return gsprotocol.Packet{Protocol: gschar.ProtocolSyncNpc, Payload: payload}
}

func equipHeadPacket(id uint32) gsprotocol.Packet {
	payload := make([]byte, 80)
	payload[0] = gsitem.ProtocolSyncItem
	gsprotocol.PutU16(payload, 1, uint16(len(payload)-1))
	payload[3] = gsitem.RoomMainBag
	payload[5] = 2
	gsprotocol.PutU32(payload, 14, id)
	payload[18] = gsitem.GenreEquipPurple
	gsprotocol.PutU16(payload, 19, 9)
	gsprotocol.PutU16(payload, 21, 825)
	payload[23] = 5
	gsprotocol.PutU16(payload, 78, 1)
	return gsprotocol.Packet{Protocol: gsitem.ProtocolSyncItem, Payload: payload}
}

func readyEquipCharacter(npcID uint32, level byte) *gschar.Tracker {
	character := gschar.NewTracker()
	character.Apply(equipNpcPacket(npcID, level))
	character.Apply(equipCurPlayerPacket(npcID, 0, 2, 1))
	return character
}

func TestAutoEquipWakesWhenEquipmentArrivesAfterIdleScan(t *testing.T) {
	config := equipTestConfig()
	sender := &captureSender{}
	bot := New(config, botlog.New("test", "equip", false), sender, nil, nil,
		"equip", 1, false, OrganizationHooks{})
	now := time.Unix(100, 0)
	bot.Handle(equipNpcPacket(77, 100), now)
	bot.Handle(equipCurPlayerPacket(77, 0, 2, 1), now)
	bot.Tick(now)
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 0 {
		t.Fatalf("initial empty scan sent %d switch packets", got)
	}

	arrived := now.Add(time.Second)
	bot.Handle(equipHeadPacket(10), arrived)
	bot.Tick(arrived.Add(config.AutoEquipDelay - time.Nanosecond))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 0 {
		t.Fatalf("equip started before inventory settle delay: %d packets", got)
	}
	bot.Tick(arrived.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 1 {
		t.Fatalf("late item did not wake auto equip: got %d switch packets", got)
	}
}

func TestAutoEquipDoesNotRepeatSuccessBeforeInventorySync(t *testing.T) {
	config := equipTestConfig()
	sender := &captureSender{}
	inventory := gsitem.NewInventory()
	character := readyEquipCharacter(88, 100)
	equipper := NewEquipper(config, botlog.New("test", "equip", false), sender, character, inventory)
	now := time.Unix(200, 0)
	inventory.Apply(equipHeadPacket(20))
	equipper.OnInventoryChanged(now)
	equipper.Tick(now.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 1 {
		t.Fatalf("first equip attempt count = %d", got)
	}

	resultAt := now.Add(config.AutoEquipDelay)
	equipper.Handle(switchResultPacket(true, gsitem.SlotHead), resultAt)
	// Deliberately omit s2c_syncitem moving the item to RoomEquip.
	equipper.Tick(resultAt.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 1 {
		t.Fatalf("success was repeated on stale inventory: got %d packets", got)
	}

	// A lost inventory sync must not suppress the item forever.
	equipper.Tick(resultAt.Add(config.AutoEquipTimeout))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 2 {
		t.Fatalf("item was not retried after sync timeout: got %d packets", got)
	}
}

func TestAutoEquipBlocksWholeSlotUntilSuccessInventorySync(t *testing.T) {
	config := equipTestConfig()
	sender := &captureSender{}
	inventory := gsitem.NewInventory()
	equipper := NewEquipper(config, botlog.New("test", "equip", false), sender,
		readyEquipCharacter(89, 100), inventory)
	now := time.Unix(250, 0)

	best := equipHeadPacket(21)
	lower := equipHeadPacket(22)
	lower.Payload[5] = 3
	// Unknown template scores below the known level-49 head but is still usable
	// when the stale snapshot incorrectly makes the slot look empty.
	gsprotocol.PutU16(lower.Payload, 21, 9999)
	lower.Payload[23] = 4
	inventory.Apply(best)
	inventory.Apply(lower)
	equipper.OnInventoryChanged(now)
	equipper.Tick(now.Add(config.AutoEquipDelay))
	packets := sender.protocolPackets(gsitem.ProtocolSwitchItem)
	if len(packets) != 1 || packets[0][2] != 2 {
		t.Fatalf("first attempt did not select best head: packets=%v", packets)
	}

	resultAt := now.Add(config.AutoEquipDelay)
	equipper.Handle(switchResultPacket(true, gsitem.SlotHead), resultAt)
	// No sync for item 21: both heads still appear in the bag and the equipped
	// slot still appears empty. The lower head must not be sent into that slot.
	equipper.Tick(resultAt.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 1 {
		t.Fatalf("lower head was sent while slot awaited success sync: got %d packets", got)
	}
	if _, pending := equipper.pendingSlot[gsitem.SlotHead]; !pending {
		t.Fatal("head slot was not held pending before inventory confirmation")
	}

	confirmedAt := resultAt.Add(2 * config.AutoEquipDelay)
	confirmed := equipHeadPacket(21)
	confirmed.Payload[3] = gsitem.RoomEquip
	confirmed.Payload[5] = gsitem.SlotHead
	inventory.Apply(confirmed)
	equipper.OnInventoryChanged(confirmedAt)
	equipper.Tick(confirmedAt.Add(config.AutoEquipDelay))
	if _, pending := equipper.pendingSlot[gsitem.SlotHead]; pending {
		t.Fatal("head slot stayed pending after inventory confirmed equipped item")
	}
}

func TestAutoEquipRetriesTransientNoResultWithBackoff(t *testing.T) {
	config := equipTestConfig()
	sender := &captureSender{}
	inventory := gsitem.NewInventory()
	equipper := NewEquipper(config, botlog.New("test", "equip", false), sender,
		readyEquipCharacter(99, 100), inventory)
	now := time.Unix(300, 0)
	inventory.Apply(equipHeadPacket(30))
	equipper.OnInventoryChanged(now)
	equipper.Tick(now.Add(config.AutoEquipDelay))

	firstFailure := now.Add(config.AutoEquipDelay)
	equipper.Handle(gsprotocol.Packet{Protocol: gsitem.ProtocolSwitchEnd,
		Payload: []byte{gsitem.ProtocolSwitchEnd}}, firstFailure)
	equipper.Tick(firstFailure.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 2 {
		t.Fatalf("transient failure was not retried: got %d packets", got)
	}

	secondFailure := firstFailure.Add(config.AutoEquipDelay)
	equipper.Handle(gsprotocol.Packet{Protocol: gsitem.ProtocolSwitchEnd,
		Payload: []byte{gsitem.ProtocolSwitchEnd}}, secondFailure)
	equipper.Tick(secondFailure.Add(config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 2 {
		t.Fatalf("second failure ignored exponential backoff: got %d packets", got)
	}
	equipper.Tick(secondFailure.Add(2 * config.AutoEquipDelay))
	if got := len(sender.protocolPackets(gsitem.ProtocolSwitchItem)); got != 3 {
		t.Fatalf("second retry did not resume after backoff: got %d packets", got)
	}
}

// Package gsrepair builds and parses the item-based equipment repair protocol.
package gsrepair

import "kiemthe/bot-platform/bot-runtime/gsprotocol"

const (
	ProtocolUseItem           uint8 = 89
	ProtocolRepairItem        uint8 = 118
	ProtocolItemDurability    uint8 = 153
	ProtocolPrepareItemRepair uint8 = 162
	RepairTypeItem            uint8 = 3
	repairPacketProtocolSize        = 11
)

// PrepareItemRepair is sent after a repair consumable script enables item repair.
type PrepareItemRepair struct {
	UseItemID uint32
}

// DurabilityChange is the authoritative durability state returned after repair.
type DurabilityChange struct {
	ItemID        uint32
	MaxDurability uint16
	Durability    uint16
}

// BuildUseItem builds KPLAYER_USEITEM: protocol followed by room, x and y.
func BuildUseItem(room, x, y uint8) []byte {
	return []byte{ProtocolUseItem, room, x, y}
}

// BuildRepairItem builds KSYNC_DO_ITEMREPAIR using repair type emREPAIR_ITEM.
func BuildRepairItem(equipmentID, useItemID uint32) []byte {
	packet := make([]byte, 12)
	packet[0] = ProtocolRepairItem
	gsprotocol.PutU16(packet, 1, repairPacketProtocolSize)
	gsprotocol.PutU32(packet, 3, equipmentID)
	packet[7] = RepairTypeItem
	gsprotocol.PutU32(packet, 8, useItemID)
	return packet
}

// ParsePrepareItemRepair parses KSYNC_PREPARE_ITEMREPAIR (5 bytes).
func ParsePrepareItemRepair(payload []byte) (PrepareItemRepair, bool) {
	if len(payload) < 5 || payload[0] != ProtocolPrepareItemRepair {
		return PrepareItemRepair{}, false
	}
	useItemID := gsprotocol.U32(payload, 1)
	if useItemID == 0 {
		return PrepareItemRepair{}, false
	}
	return PrepareItemRepair{UseItemID: useItemID}, true
}

// ParseDurabilityChange parses ITEM_DURABILITY_CHANGE (9 bytes).
func ParseDurabilityChange(payload []byte) (DurabilityChange, bool) {
	if len(payload) < 9 || payload[0] != ProtocolItemDurability {
		return DurabilityChange{}, false
	}
	itemID := gsprotocol.U32(payload, 1)
	if itemID == 0 {
		return DurabilityChange{}, false
	}
	return DurabilityChange{
		ItemID:        itemID,
		MaxDurability: gsprotocol.U16(payload, 5),
		Durability:    gsprotocol.U16(payload, 7),
	}, true
}

// Package gstrade builds and parses the player-trade family protocols.
//
// Both directions use a four-byte family header:
// [protocol:u8][length:u16 little-endian][subprotocol:u8]. The length field
// excludes the protocol byte, so a complete packet is always length+1 bytes.
package gstrade

import (
	"errors"
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolC2S uint8 = gsprotocol.C2SPlayertrade
	ProtocolS2C uint8 = gsprotocol.S2CPlayertrade

	MaxOfferItems = 15
	ConfirmWait   = 5 * time.Second
)

const (
	C2SRequest  uint8 = 1
	C2SResponse uint8 = 2
	C2SLock     uint8 = 3
	C2SConfirm  uint8 = 4
	C2SEnd      uint8 = 5
)

const (
	S2CRequest  uint8 = 1
	S2CResponse uint8 = 2
	S2CTrading  uint8 = 3
	S2CLock     uint8 = 4
	S2CConfirm  uint8 = 5
	S2CEnd      uint8 = 6
)

const (
	viewItemSize = 114
	lockItemSize = viewItemSize + 2
	lockBaseSize = 17
)

var (
	ErrInvalidNPCID        = errors.New("trade NPC ID must be non-zero")
	ErrTooManyOfferItems   = errors.New("trade offer exceeds 15 item stacks")
	ErrInvalidRuntimeID    = errors.New("trade item runtime ID must be non-zero")
	ErrDuplicateRuntimeID  = errors.New("trade offer contains a duplicate runtime item ID")
	ErrDuplicateBagCell    = errors.New("trade offer contains a duplicate bag cell")
	ErrDuplicateTradeCell  = errors.New("trade offer contains a duplicate trade cell")
	ErrTradeCellOutOfRange = errors.New("trade cell is outside the 3x5 trade room")
)

// OfferItem identifies one runtime item and maps its bag cell to the 3x5
// trade room. ItemID is not sent on the wire; it prevents a caller from
// accidentally offering the same runtime item more than once.
type OfferItem struct {
	ItemID uint32
	Room   uint8
	X      uint8
	Y      uint8
	TradeX uint8
	TradeY uint8
}

// Offer is the local side's locked trade offer.
type Offer struct {
	Money uint32
	Coin  uint32
	Items []OfferItem
}

// ViewItem is the KVIEWITEMINFO portion of an item in an S2C lock packet.
// ID is the runtime item ID required by the confirm checksum.
type ViewItem struct {
	ID                uint32
	Genre             uint8
	Detail            uint16
	Particular        uint16
	Level             uint8
	Lucky             uint8
	Count             uint16
	Enhance           uint8
	Series            uint8
	Bound             bool
	MaxDurability     uint16
	CurrentDurability uint16
	TimeoutType       uint8
	Timeout           uint32
	CustomType        uint8
	TradeX            uint8
	TradeY            uint8
}

// Event is one decoded S2C player-trade subprotocol. Fields not used by the
// selected Subprotocol remain zero-valued.
type Event struct {
	Subprotocol uint8
	NPCID       uint32
	Cancel      bool
	Accepted    bool
	Faction     uint8
	Checksum    uint32
	Money       uint32
	Coin        uint32
	Items       []ViewItem
	Success     bool
}

// ChecksumItem contains the fields used by KPlayerTrade::EncodeChecksum.
type ChecksumItem struct {
	RuntimeID  uint32
	Genre      uint8
	Detail     uint16
	Particular uint16
	Level      uint8
	Value      uint32
}

// BuildRequest creates KTRADE_C2S_REQUEST_SYNC.
func BuildRequest(targetNPCID uint32, cancel bool) ([]byte, error) {
	if targetNPCID == 0 {
		return nil, ErrInvalidNPCID
	}
	packet := newPacket(9, C2SRequest)
	gsprotocol.PutU32(packet, 4, targetNPCID)
	packet[8] = boolByte(cancel)
	return packet, nil
}

// BuildResponse creates KTRADE_C2S_RESPONSE_SYNC.
func BuildResponse(targetNPCID uint32, accept bool) ([]byte, error) {
	if targetNPCID == 0 {
		return nil, ErrInvalidNPCID
	}
	packet := newPacket(9, C2SResponse)
	packet[4] = boolByte(accept)
	gsprotocol.PutU32(packet, 5, targetNPCID)
	return packet, nil
}

// BuildLock creates KTRADE_C2S_LOCK_SYNC. A trade can contain at most 15
// stacks because its room is three columns by five rows.
func BuildLock(offer Offer) ([]byte, error) {
	if len(offer.Items) > MaxOfferItems {
		return nil, ErrTooManyOfferItems
	}

	seenIDs := make(map[uint32]struct{}, len(offer.Items))
	seenBagCells := make(map[[3]uint8]struct{}, len(offer.Items))
	seenTradeCells := make(map[[2]uint8]struct{}, len(offer.Items))
	for _, item := range offer.Items {
		if item.ItemID == 0 {
			return nil, ErrInvalidRuntimeID
		}
		if _, exists := seenIDs[item.ItemID]; exists {
			return nil, ErrDuplicateRuntimeID
		}
		seenIDs[item.ItemID] = struct{}{}

		bagCell := [3]uint8{item.Room, item.X, item.Y}
		if _, exists := seenBagCells[bagCell]; exists {
			return nil, ErrDuplicateBagCell
		}
		seenBagCells[bagCell] = struct{}{}

		if item.TradeX >= 3 || item.TradeY >= 5 {
			return nil, ErrTradeCellOutOfRange
		}
		tradeCell := [2]uint8{item.TradeX, item.TradeY}
		if _, exists := seenTradeCells[tradeCell]; exists {
			return nil, ErrDuplicateTradeCell
		}
		seenTradeCells[tradeCell] = struct{}{}
	}

	packet := newPacket(13+5*len(offer.Items), C2SLock)
	gsprotocol.PutU32(packet, 4, offer.Money)
	gsprotocol.PutU32(packet, 8, offer.Coin)
	packet[12] = uint8(len(offer.Items))
	for index, item := range offer.Items {
		offset := 13 + 5*index
		packet[offset] = item.Room
		packet[offset+1] = item.X
		packet[offset+2] = item.Y
		packet[offset+3] = item.TradeX
		packet[offset+4] = item.TradeY
	}
	return packet, nil
}

// BuildConfirm creates KTRADE_C2S_CONFIRM_SYNC from an already computed code.
func BuildConfirm(checkCode uint32) []byte {
	packet := newPacket(8, C2SConfirm)
	gsprotocol.PutU32(packet, 4, checkCode)
	return packet
}

// BuildEnd creates KTRADE_C2S_END_SYNC.
func BuildEnd() []byte {
	return newPacket(4, C2SEnd)
}

// ParseS2C decodes all six S2C player-trade subprotocols.
func ParseS2C(packet []byte) (Event, error) {
	if len(packet) < 4 {
		return Event{}, fmt.Errorf("trade packet too short: %d", len(packet))
	}
	if packet[0] != ProtocolS2C {
		return Event{}, fmt.Errorf("unexpected trade protocol %d", packet[0])
	}
	declaredSize := 1 + int(gsprotocol.U16(packet, 1))
	if declaredSize != len(packet) {
		return Event{}, fmt.Errorf("trade packet length mismatch: header=%d actual=%d", declaredSize, len(packet))
	}

	event := Event{Subprotocol: packet[3]}
	switch event.Subprotocol {
	case S2CRequest:
		if len(packet) != 9 {
			return Event{}, subprotocolSizeError(event.Subprotocol, len(packet), 9)
		}
		event.NPCID = gsprotocol.U32(packet, 4)
		event.Cancel = packet[8] != 0
	case S2CResponse:
		if len(packet) != 9 {
			return Event{}, subprotocolSizeError(event.Subprotocol, len(packet), 9)
		}
		event.Accepted = packet[4] != 0
		event.NPCID = gsprotocol.U32(packet, 5)
	case S2CTrading:
		if len(packet) != 9 {
			return Event{}, subprotocolSizeError(event.Subprotocol, len(packet), 9)
		}
		event.NPCID = gsprotocol.U32(packet, 4)
		event.Faction = packet[8]
	case S2CLock:
		if err := parseLock(packet, &event); err != nil {
			return Event{}, err
		}
	case S2CConfirm:
		if len(packet) != 4 {
			return Event{}, subprotocolSizeError(event.Subprotocol, len(packet), 4)
		}
	case S2CEnd:
		if len(packet) != 5 {
			return Event{}, subprotocolSizeError(event.Subprotocol, len(packet), 5)
		}
		event.Success = packet[4] != 0
	default:
		return Event{}, fmt.Errorf("unknown S2C trade subprotocol %d", event.Subprotocol)
	}
	return event, nil
}

// EncodeOfferChecksum ports KPlayerTrade::EncodeChecksum. It returns both the
// checksum sent to the peer and the private server check code used later to
// validate that peer's confirmation. Coin is intentionally absent because the
// original algorithm does not include it.
func EncodeOfferChecksum(items []ChecksumItem, money uint32) (checksum uint32, serverCheckCode uint32) {
	checksum = 0x81234567
	for _, item := range items {
		checksum ^= uint32(item.Genre)<<24 | uint32(item.Detail)<<12 | uint32(item.Particular)
		checksum ^= item.Value | uint32(item.Level)<<24
		serverCheckCode ^= item.RuntimeID
	}
	checksum += uint32(len(items))
	adjustedMoney := money + 123
	checksum = ^(checksum ^ ((adjustedMoney + 0x7654321f) * checksum))
	serverCheckCode ^= checksum
	return checksum, serverCheckCode
}

// ConfirmCode ports the client KPlayerTrade::Confirm calculation. Money and
// item IDs belong to the counterparty offer shown in the S2C lock event. Coin
// is not part of the legacy checksum. targetNPCID is the counterparty's live
// NPC/entity ID and selfNPCID is this character's live NPC/entity ID.
func ConfirmCode(counterpartyItemIDs []uint32, counterpartyChecksum, counterpartyMoney, targetNPCID, selfNPCID uint32) uint32 {
	var code uint32
	for _, itemID := range counterpartyItemIDs {
		code ^= itemID
	}
	code ^= counterpartyChecksum ^ (counterpartyMoney + 123)
	code ^= targetNPCID<<16 | selfNPCID&0xffff
	return code
}

// ConfirmCodeFromServerCheckCode is the equivalent server-side validation
// formula from KPlayerTrade::CheckDeal.
func ConfirmCodeFromServerCheckCode(serverCheckCode, counterpartyMoney, targetNPCID, selfNPCID uint32) uint32 {
	return serverCheckCode ^ (counterpartyMoney + 123) ^ (targetNPCID<<16 | selfNPCID&0xffff)
}

func parseLock(packet []byte, event *Event) error {
	if len(packet) < lockBaseSize {
		return subprotocolSizeError(S2CLock, len(packet), lockBaseSize)
	}
	count := int(packet[16])
	if count > MaxOfferItems {
		return fmt.Errorf("S2C trade lock contains %d items, max %d", count, MaxOfferItems)
	}
	wantSize := lockBaseSize + count*lockItemSize
	if len(packet) != wantSize {
		return subprotocolSizeError(S2CLock, len(packet), wantSize)
	}

	event.Checksum = gsprotocol.U32(packet, 4)
	event.Money = gsprotocol.U32(packet, 8)
	event.Coin = gsprotocol.U32(packet, 12)
	event.Items = make([]ViewItem, 0, count)
	for index := 0; index < count; index++ {
		offset := lockBaseSize + index*lockItemSize
		packed := gsprotocol.U32(packet, offset+73)
		event.Items = append(event.Items, ViewItem{
			ID:                gsprotocol.U32(packet, offset),
			Genre:             packet[offset+4],
			Detail:            gsprotocol.U16(packet, offset+5),
			Particular:        gsprotocol.U16(packet, offset+7),
			Level:             packet[offset+9],
			Lucky:             packet[offset+10],
			Count:             gsprotocol.U16(packet, offset+64),
			Enhance:           packet[offset+72],
			Series:            uint8(packed & 0x7),
			Bound:             packed&(1<<3) != 0,
			MaxDurability:     uint16((packed >> 4) & 0x3ff),
			CurrentDurability: uint16((packed >> 14) & 0x3ff),
			TimeoutType:       uint8((packed >> 24) & 0x3),
			Timeout:           gsprotocol.U32(packet, offset+77),
			CustomType:        packet[offset+81],
			TradeX:            packet[offset+114],
			TradeY:            packet[offset+115],
		})
	}
	return nil
}

func newPacket(size int, subprotocol uint8) []byte {
	packet := make([]byte, size)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, uint16(size-1))
	packet[3] = subprotocol
	return packet
}

func boolByte(value bool) uint8 {
	if value {
		return 1
	}
	return 0
}

func subprotocolSizeError(subprotocol uint8, got, want int) error {
	return fmt.Errorf("S2C trade subprotocol %d has size %d, want %d", subprotocol, got, want)
}

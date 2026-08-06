// Package gsshop implements the fixed-size NPC shop protocol.
package gsshop

import (
	"errors"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolOpenSale uint8 = 132 // s2c_opensalebox
	ProtocolBuyItem  uint8 = 93  // c2s_playerbuyitem
	ProtocolShopExit uint8 = 176 // c2s_shopexit
)

var (
	ErrInvalidBuyIndex = errors.New("shop buy index exceeds one byte")
	ErrInvalidBuyCount = errors.New("shop buy count must fit one word")
)

// SaleBox is the authoritative shop state installed by KBuySellMgr::OpenSale.
type SaleBox struct {
	ShopID       int32
	Scale        int32
	CurrencyType int32
}

// ParseSaleBox parses SALE_BOX_SYNC: protocol followed by three packed INTs.
func ParseSaleBox(payload []byte) (SaleBox, bool) {
	if len(payload) < 13 || payload[0] != ProtocolOpenSale {
		return SaleBox{}, false
	}
	return SaleBox{
		ShopID:       gsprotocol.I32(payload, 1),
		Scale:        gsprotocol.I32(payload, 5),
		CurrencyType: gsprotocol.I32(payload, 9),
	}, true
}

// BuildBuyItem builds KPLAYER_BUY_ITEM_SYNC. buyIndex is the zero-based
// position in the shop currently confirmed by SALE_BOX_SYNC, not a goods ID.
func BuildBuyItem(buyIndex, count int) ([]byte, error) {
	if buyIndex < 0 || buyIndex > 255 {
		return nil, ErrInvalidBuyIndex
	}
	if count < 1 || count > 65535 {
		return nil, ErrInvalidBuyCount
	}
	packet := make([]byte, 4)
	packet[0] = ProtocolBuyItem
	packet[1] = byte(buyIndex)
	gsprotocol.PutU16(packet, 2, uint16(count))
	return packet, nil
}

// BuildShopExit closes the NPC shop currently associated with shopID. The
// server rejects movement packets while this shop state remains open.
func BuildShopExit(shopID int32) []byte {
	packet := make([]byte, 5)
	packet[0] = ProtocolShopExit
	gsprotocol.PutI32(packet, 1, shopID)
	return packet
}

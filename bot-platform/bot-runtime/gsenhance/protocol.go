// Package gsenhance builds and parses the legacy equipment-enhancement protocol.
package gsenhance

import (
	"errors"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolApplyEnhance  uint8 = gsprotocol.C2SApplyenhance
	ProtocolEnhanceResult uint8 = gsprotocol.S2CEnhanceResult
	UIEnhance             uint8 = 15
	MaxCrystalItems             = 16
)

// Mode is KPlayerItem::KE_ENHANCE_MODE from the legacy client/server source.
type Mode uint8

const (
	ModeNone Mode = iota
	ModeEnhance
	ModePeel
	ModeCompose
	ModeUpgrade
	ModeRefine
	ModeStrengthen
)

// MoneyType selects bound or normal silver for an enhancement request.
type MoneyType uint8

const (
	MoneyBound MoneyType = iota
	MoneyNormal
)

// ResultCode is the signed meaning of KITEM_S2C_ENHANCE_RESULT_SYNC.byResult.
type ResultCode int8

const (
	ResultNoOperation ResultCode = -1
	ResultFailure     ResultCode = 0
	ResultSuccess     ResultCode = 1
)

// Result is the fixed three-byte enhancement result returned by the server.
type Result struct {
	Mode Mode
	Code ResultCode
}

var (
	ErrInvalidEquipmentID = errors.New("equipment runtime ID must be non-zero")
	ErrInvalidMoneyType   = errors.New("enhancement money type is invalid")
	ErrNoCrystals         = errors.New("enhancement requires at least one crystal")
	ErrTooManyCrystals    = errors.New("enhancement exceeds 16 crystal items")
	ErrInvalidCrystalID   = errors.New("crystal runtime ID must be non-zero")
	ErrDuplicateCrystalID = errors.New("enhancement contains a duplicate crystal runtime ID")
	ErrInvalidProbability = errors.New("enhancement probability must be in 1..100")
	ErrInvalidResult      = errors.New("invalid enhancement result packet")
)

// BuildEnhance builds mode-1 KITEM_C2S_ENHANCE_APPLY_SYNC. probability must be
// the displayed server-compatible coverage, including the canonical 99% row.
func BuildEnhance(equipmentID uint32, money MoneyType, crystalIDs []uint32, probability uint8) ([]byte, error) {
	if equipmentID == 0 {
		return nil, ErrInvalidEquipmentID
	}
	if !validMoneyType(money) {
		return nil, ErrInvalidMoneyType
	}
	if len(crystalIDs) == 0 {
		return nil, ErrNoCrystals
	}
	if len(crystalIDs) > MaxCrystalItems {
		return nil, ErrTooManyCrystals
	}
	if probability < 1 || probability > 100 {
		return nil, ErrInvalidProbability
	}

	seen := make(map[uint32]struct{}, len(crystalIDs))
	for _, crystalID := range crystalIDs {
		if crystalID == 0 {
			return nil, ErrInvalidCrystalID
		}
		if _, exists := seen[crystalID]; exists {
			return nil, ErrDuplicateCrystalID
		}
		seen[crystalID] = struct{}{}
	}

	packet := make([]byte, 11+4*len(crystalIDs))
	packet[0] = ProtocolApplyEnhance
	gsprotocol.PutU16(packet, 1, uint16(len(packet)-1))
	packet[3] = uint8(ModeEnhance)
	gsprotocol.PutU32(packet, 4, equipmentID)
	packet[8] = uint8(money)
	packet[9] = uint8(len(crystalIDs))
	packet[10] = probability
	for index, crystalID := range crystalIDs {
		gsprotocol.PutU32(packet, 11+index*4, crystalID)
	}
	return packet, nil
}

// BuildPeel reproduces the historical 10-byte client packet exactly. The old
// server reads byParam at offset 10 even though this packet ends at offset 9;
// live capture is required before changing this wire shape.
func BuildPeel(equipmentID uint32, money MoneyType) ([]byte, error) {
	if equipmentID == 0 {
		return nil, ErrInvalidEquipmentID
	}
	if !validMoneyType(money) {
		return nil, ErrInvalidMoneyType
	}

	packet := make([]byte, 10)
	packet[0] = ProtocolApplyEnhance
	gsprotocol.PutU16(packet, 1, uint16(len(packet)-1))
	packet[3] = uint8(ModePeel)
	gsprotocol.PutU32(packet, 4, equipmentID)
	packet[8] = uint8(money)
	return packet, nil
}

// ParseResult parses the exact fixed-size s2c_enhance_result packet.
func ParseResult(payload []byte) (Result, error) {
	if len(payload) != 3 || payload[0] != ProtocolEnhanceResult {
		return Result{}, ErrInvalidResult
	}

	mode := Mode(payload[1])
	if mode > ModeStrengthen {
		return Result{}, ErrInvalidResult
	}
	code := ResultCode(int8(payload[2]))
	if code != ResultNoOperation && code != ResultFailure && code != ResultSuccess {
		return Result{}, ErrInvalidResult
	}
	return Result{Mode: mode, Code: code}, nil
}

func validMoneyType(money MoneyType) bool {
	return money == MoneyBound || money == MoneyNormal
}

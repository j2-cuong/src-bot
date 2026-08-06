package gsenhance

import "errors"

const (
	CrystalGenre  uint8  = 18
	CrystalDetail uint16 = 1
	// Huyen Tinh has separate unbound and bound particulars on the server.
	CrystalParticular      uint16 = 1
	CrystalBoundParticular uint16 = 114
	MinCrystalLevel        uint8  = 1
	MaxCrystalLevel        uint8  = 12
)

var ErrInvalidExchangeLevel = errors.New("crystal exchange level is outside the adjacent 1..12 range")

// ItemTemplate identifies a Huyen Tinh template 18/1/{1|114}/L.
type ItemTemplate struct {
	Genre      uint8
	Detail     uint16
	Particular uint16
	Level      uint8
}

// ExchangeIntent describes a direct server-bridge adjacent-level exchange.
type ExchangeIntent struct {
	Input       ItemTemplate
	InputCount  uint8
	Output      ItemTemplate
	OutputCount uint8
}

// CrystalTemplate returns the canonical unbound crystal template for a valid level.
func CrystalTemplate(level uint8) (ItemTemplate, error) {
	if level < MinCrystalLevel || level > MaxCrystalLevel {
		return ItemTemplate{}, ErrInvalidCrystalLevel
	}
	return ItemTemplate{
		Genre:      CrystalGenre,
		Detail:     CrystalDetail,
		Particular: CrystalParticular,
		Level:      level,
	}, nil
}

// IsCrystalTemplate accepts both the unbound (particular 1) and bound
// (particular 114) Huyen Tinh variants used by the active server.
func IsCrystalTemplate(genre uint8, detail, particular uint16, level uint8) bool {
	return genre == CrystalGenre && detail == CrystalDetail &&
		(particular == CrystalParticular || particular == CrystalBoundParticular) &&
		level >= MinCrystalLevel && level <= MaxCrystalLevel
}

// UpgradeIntent returns 3 x level L -> 1 x level L+1.
func UpgradeIntent(lowerLevel uint8) (ExchangeIntent, error) {
	if lowerLevel < MinCrystalLevel || lowerLevel >= MaxCrystalLevel {
		return ExchangeIntent{}, ErrInvalidExchangeLevel
	}
	input, _ := CrystalTemplate(lowerLevel)
	output, _ := CrystalTemplate(lowerLevel + 1)
	return ExchangeIntent{Input: input, InputCount: 3, Output: output, OutputCount: 1}, nil
}

// DowngradeIntent returns 1 x level L -> 3 x level L-1.
func DowngradeIntent(upperLevel uint8) (ExchangeIntent, error) {
	if upperLevel <= MinCrystalLevel || upperLevel > MaxCrystalLevel {
		return ExchangeIntent{}, ErrInvalidExchangeLevel
	}
	input, _ := CrystalTemplate(upperLevel)
	output, _ := CrystalTemplate(upperLevel - 1)
	return ExchangeIntent{Input: input, InputCount: 1, Output: output, OutputCount: 3}, nil
}

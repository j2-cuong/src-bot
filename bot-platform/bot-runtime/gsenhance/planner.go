package gsenhance

import (
	"errors"
	"fmt"
)

const (
	MinEnhanceTarget uint8 = 1
	MaxEnhanceTarget uint8 = 12
)

// EquipmentClass groups equipment details that use the same enhancement rate.
type EquipmentClass uint8

const (
	ClassWeapon EquipmentClass = iota + 1
	ClassArmor
	ClassAccessory
)

// CrystalStack is one level/count entry in the canonical enhancement matrix.
type CrystalStack struct {
	Level uint8
	Count uint8
}

// CoverageResult mirrors the active server calculation. Percent is capped at
// 100 like the displayed success chance; TruePercent is the value before cap.
type CoverageResult struct {
	MaterialValue uint64
	RequiredValue uint64
	Percent       uint32
	TruePercent   uint32
}

var (
	ErrInvalidEquipmentClass  = errors.New("invalid equipment class")
	ErrInvalidEquipmentDetail = errors.New("unsupported equipment detail")
	ErrInvalidEnhanceTarget   = errors.New("enhance target must be between +1 and +12")
	ErrInvalidCrystalLevel    = errors.New("crystal level must be between 1 and 12")
	ErrInvalidCrystalCount    = errors.New("crystal count must be non-zero")
	ErrCoverageAbove120       = errors.New("enhancement coverage exceeds the server waste limit")
)

var weaponPlans = [MaxEnhanceTarget + 1][]CrystalStack{
	1:  {{Level: 5, Count: 1}},
	2:  {{Level: 5, Count: 1}},
	3:  {{Level: 5, Count: 1}},
	4:  {{Level: 5, Count: 3}},
	5:  {{Level: 6, Count: 1}},
	6:  {{Level: 5, Count: 2}, {Level: 6, Count: 1}},
	7:  {{Level: 6, Count: 3}},
	8:  {{Level: 8, Count: 1}},
	9:  {{Level: 7, Count: 1}, {Level: 8, Count: 1}},
	10: {{Level: 8, Count: 2}},
	11: {{Level: 6, Count: 1}, {Level: 9, Count: 1}},
	12: {{Level: 7, Count: 3}, {Level: 8, Count: 1}, {Level: 10, Count: 1}},
}

var armorPlans = [MaxEnhanceTarget + 1][]CrystalStack{
	1:  {{Level: 5, Count: 1}},
	2:  {{Level: 5, Count: 1}},
	3:  {{Level: 5, Count: 1}},
	4:  {{Level: 5, Count: 1}},
	5:  {{Level: 5, Count: 1}},
	6:  {{Level: 4, Count: 2}, {Level: 5, Count: 1}},
	7:  {{Level: 5, Count: 3}},
	8:  {{Level: 7, Count: 1}},
	9:  {{Level: 4, Count: 1}, {Level: 5, Count: 1}, {Level: 7, Count: 1}},
	10: {{Level: 6, Count: 3}, {Level: 7, Count: 1}},
	11: {{Level: 8, Count: 1}},
	12: {{Level: 6, Count: 1}, {Level: 9, Count: 1}},
}

var accessoryPlans = [MaxEnhanceTarget + 1][]CrystalStack{
	1:  {{Level: 5, Count: 1}},
	2:  {{Level: 5, Count: 1}},
	3:  {{Level: 5, Count: 1}},
	4:  {{Level: 5, Count: 1}},
	5:  {{Level: 4, Count: 1}, {Level: 5, Count: 1}},
	6:  {{Level: 4, Count: 1}, {Level: 5, Count: 2}},
	7:  {{Level: 5, Count: 1}, {Level: 6, Count: 1}},
	8:  {{Level: 5, Count: 1}, {Level: 6, Count: 1}, {Level: 7, Count: 1}},
	9:  {{Level: 4, Count: 1}, {Level: 5, Count: 1}, {Level: 6, Count: 2}, {Level: 7, Count: 1}},
	10: {{Level: 6, Count: 2}, {Level: 7, Count: 2}},
	11: {{Level: 6, Count: 2}, {Level: 7, Count: 1}, {Level: 8, Count: 1}},
	12: {{Level: 8, Count: 2}, {Level: 9, Count: 1}},
}

var enhanceValues = [MaxEnhanceTarget + 1]uint64{
	1: 400, 2: 1000, 3: 3000, 4: 12000, 5: 16000, 6: 25000,
	7: 50000, 8: 210000, 9: 265000, 10: 400000, 11: 800000, 12: 3200000,
}

var crystalValues = [MaxEnhanceTarget + 1]uint64{
	1: 100, 2: 360, 3: 1296, 4: 4665, 5: 16796, 6: 60466,
	7: 217678, 8: 783641, 9: 2821109, 10: 10155995, 11: 36565762, 12: 131636744,
}

// ClassifyDetail maps the legacy equipment detail to its enhancement class.
func ClassifyDetail(detail uint16) (EquipmentClass, bool) {
	switch detail {
	case 1, 2:
		return ClassWeapon, true
	case 3, 7, 8, 9, 10:
		return ClassArmor, true
	case 4, 5, 6, 11:
		return ClassAccessory, true
	default:
		return 0, false
	}
}

// Plan returns a fresh copy of the exact canonical row for one +N target.
// The matrix is authoritative and is never padded to alter its server result.
func Plan(class EquipmentClass, target uint8) ([]CrystalStack, error) {
	if target < MinEnhanceTarget || target > MaxEnhanceTarget {
		return nil, ErrInvalidEnhanceTarget
	}

	var row []CrystalStack
	switch class {
	case ClassWeapon:
		row = weaponPlans[target]
	case ClassArmor:
		row = armorPlans[target]
	case ClassAccessory:
		row = accessoryPlans[target]
	default:
		return nil, ErrInvalidEquipmentClass
	}
	return append([]CrystalStack(nil), row...), nil
}

// PlanDetail classifies an equipment detail and returns its canonical row.
func PlanDetail(detail uint16, target uint8) ([]CrystalStack, error) {
	class, ok := ClassifyDetail(detail)
	if !ok {
		return nil, ErrInvalidEquipmentDetail
	}
	return Plan(class, target)
}

// CrystalValue returns the active ItemValue for bound template 18/1/114/L.
func CrystalValue(level uint8) (uint64, bool) {
	if level < MinCrystalLevel || level > MaxCrystalLevel {
		return 0, false
	}
	return crystalValues[level], true
}

// Coverage applies the active server formula:
// floor(material / (enhanceValue * equipmentRate * 0.9) * 100).
func Coverage(class EquipmentClass, target uint8, crystals []CrystalStack) (CoverageResult, error) {
	ratePercent, ok := equipmentRatePercent(class)
	if !ok {
		return CoverageResult{}, ErrInvalidEquipmentClass
	}
	if target < MinEnhanceTarget || target > MaxEnhanceTarget {
		return CoverageResult{}, ErrInvalidEnhanceTarget
	}

	var materialValue uint64
	var itemCount uint16
	for _, crystal := range crystals {
		value, ok := CrystalValue(crystal.Level)
		if !ok {
			return CoverageResult{}, ErrInvalidCrystalLevel
		}
		if crystal.Count == 0 {
			return CoverageResult{}, ErrInvalidCrystalCount
		}
		itemCount += uint16(crystal.Count)
		if itemCount > MaxCrystalItems {
			return CoverageResult{}, ErrTooManyCrystals
		}
		materialValue += value * uint64(crystal.Count)
	}

	// equip_type_rate.txt stores percentages; strengthen.lua removes 10% from
	// the material requirement for silver, hence ratePercent*9/1000.
	requiredValue := enhanceValues[target] * ratePercent * 9 / 1000
	truePercent := uint32(materialValue * 100 / requiredValue)
	percent := truePercent
	if percent > 100 {
		percent = 100
	}
	return CoverageResult{
		MaterialValue: materialValue,
		RequiredValue: requiredValue,
		Percent:       percent,
		TruePercent:   truePercent,
	}, nil
}

// CoverageDetail classifies an equipment detail before calculating coverage.
func CoverageDetail(detail uint16, target uint8, crystals []CrystalStack) (CoverageResult, error) {
	class, ok := ClassifyDetail(detail)
	if !ok {
		return CoverageResult{}, ErrInvalidEquipmentDetail
	}
	return Coverage(class, target, crystals)
}

// ValidateServerConstraints mirrors the active server's material-waste guard.
// Targets +1..+12 are allowed below 100%; the canonical accessory +5 row is
// intentionally 99%. The supplied crystal multiset is never changed.
func ValidateServerConstraints(class EquipmentClass, target uint8, crystals []CrystalStack) error {
	coverage, err := Coverage(class, target, crystals)
	if err != nil {
		return err
	}
	if coverage.TruePercent > 120 && coverage.MaterialValue > crystalValues[5] {
		return fmt.Errorf("%w: got %d%% from material value %d, limit is 120%% above value %d", ErrCoverageAbove120, coverage.TruePercent, coverage.MaterialValue, crystalValues[5])
	}
	return nil
}

// ValidateDetailServerConstraints classifies a detail before validation.
func ValidateDetailServerConstraints(detail uint16, target uint8, crystals []CrystalStack) error {
	class, ok := ClassifyDetail(detail)
	if !ok {
		return ErrInvalidEquipmentDetail
	}
	return ValidateServerConstraints(class, target, crystals)
}

func equipmentRatePercent(class EquipmentClass) (uint64, bool) {
	switch class {
	case ClassWeapon:
		return 400, true
	case ClassArmor:
		return 100, true
	case ClassAccessory:
		return 150, true
	default:
		return 0, false
	}
}

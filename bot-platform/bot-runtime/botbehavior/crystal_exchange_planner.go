package botbehavior

import (
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// PlanNextCrystalExchange returns one adjacent exchange that moves the current
// inventory toward the canonical row for a worn item's next enhance level.
// It only plans; inventory mutation and server submission remain the caller's
// responsibility.
func PlanNextCrystalExchange(items []gsitem.Item) (CrystalExchangeRequest, bool) {
	counts := countExchangeCrystals(items)
	totals := totalExchangeCrystals(counts)

	for _, item := range items {
		if !isEnhanceExchangeCandidate(item) {
			continue
		}

		row, err := gsenhance.PlanDetail(item.Template.Detail, item.Enhance+1)
		if err != nil {
			continue
		}
		needed := crystalRowCounts(row)
		if crystalRowReady(totals, needed) {
			if request, ok := normalizeStackedCrystalRow(items, needed); ok {
				return request, true
			}
			continue
		}
		if crystalExchangeValue(totals) < crystalExchangeValue(needed) {
			continue
		}

		if request, ok := exchangeTowardMissingCrystal(counts, totals, needed); ok {
			return request, true
		}
	}

	return CrystalExchangeRequest{}, false
}

// normalizeStackedCrystalRow temporarily downgrades one exact stack item. The
// server emits singleton outputs, so the next matrix pass can exchange them
// back and obtain distinct runtime IDs required by the native enhance packet.
func normalizeStackedCrystalRow(items []gsitem.Item,
	needed [gsenhance.MaxCrystalLevel + 1]uint64) (CrystalExchangeRequest, bool) {
	var singleton [gsenhance.MaxCrystalLevel + 1]uint64
	counts := countExchangeCrystals(items)
	totals := totalExchangeCrystals(counts)
	for _, item := range items {
		if !isMatrixCrystal(item) || item.Count != 1 {
			continue
		}
		singleton[item.Template.Level]++
	}
	for level := uint8(2); level <= gsenhance.MaxCrystalLevel; level++ {
		if singleton[level] >= needed[level] {
			continue
		}
		// Recompose the three lower crystals produced by the previous targeted
		// downgrade before splitting another unit from the original stack.
		// This yields one new runtime ID per round trip without draining surplus.
		if request, ok := exchangeFromSurplus(counts, totals, needed, level-1, level, 3); ok {
			return request, true
		}
		for _, item := range items {
			if !isMatrixCrystal(item) || item.Template.Level != level || item.Count <= 1 {
				continue
			}
			return CrystalExchangeRequest{
				FromLevel: level,
				ToLevel:   level - 1,
				Bind:      item.Bound,
				Batches:   1,
				SourceID:  item.ID,
			}, true
		}
	}
	return CrystalExchangeRequest{}, false
}

func isMatrixCrystal(item gsitem.Item) bool {
	return gsitem.IsBagRoom(item.Room) && item.HasSyncFields(gsitem.SyncCraftFields) &&
		item.ID != 0 && item.Template.Genre == gsenhance.CrystalGenre &&
		item.Template.Detail == gsenhance.CrystalDetail &&
		item.Template.Particular == gsenhance.CrystalParticular &&
		item.Template.Level >= gsenhance.MinCrystalLevel &&
		item.Template.Level <= gsenhance.MaxCrystalLevel
}

func isEnhanceExchangeCandidate(item gsitem.Item) bool {
	return item.Room == gsitem.RoomEquip &&
		gsitem.IsEquipGenre(item.Template.Genre) &&
		item.HasSyncFields(gsitem.SyncEquipmentFields) &&
		item.Enhance < gsenhance.MaxEnhanceTarget
}

func countExchangeCrystals(items []gsitem.Item) [2][gsenhance.MaxCrystalLevel + 1]uint64 {
	var counts [2][gsenhance.MaxCrystalLevel + 1]uint64
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || !item.HasSyncFields(gsitem.SyncCraftFields) ||
			item.Template.Genre != gsenhance.CrystalGenre ||
			item.Template.Detail != gsenhance.CrystalDetail ||
			item.Template.Particular != gsenhance.CrystalParticular ||
			item.Template.Level < gsenhance.MinCrystalLevel ||
			item.Template.Level > gsenhance.MaxCrystalLevel {
			continue
		}

		bindIndex := 0
		if item.Bound {
			bindIndex = 1
		}
		counts[bindIndex][item.Template.Level] += uint64(item.Count)
	}
	return counts
}

func totalExchangeCrystals(counts [2][gsenhance.MaxCrystalLevel + 1]uint64) [gsenhance.MaxCrystalLevel + 1]uint64 {
	var totals [gsenhance.MaxCrystalLevel + 1]uint64
	for level := gsenhance.MinCrystalLevel; level <= gsenhance.MaxCrystalLevel; level++ {
		totals[level] = counts[0][level] + counts[1][level]
	}
	return totals
}

func crystalRowCounts(row []gsenhance.CrystalStack) [gsenhance.MaxCrystalLevel + 1]uint64 {
	var counts [gsenhance.MaxCrystalLevel + 1]uint64
	for _, stack := range row {
		counts[stack.Level] += uint64(stack.Count)
	}
	return counts
}

func crystalRowReady(have, needed [gsenhance.MaxCrystalLevel + 1]uint64) bool {
	for level := gsenhance.MinCrystalLevel; level <= gsenhance.MaxCrystalLevel; level++ {
		if have[level] < needed[level] {
			return false
		}
	}
	return true
}

// crystalExchangeValue uses the value conserved by 3 x L -> 1 x L+1.
// This is deliberately different from ItemValue used by enhance coverage.
func crystalExchangeValue(counts [gsenhance.MaxCrystalLevel + 1]uint64) uint64 {
	var total uint64
	levelValue := uint64(1)
	for level := gsenhance.MinCrystalLevel; level <= gsenhance.MaxCrystalLevel; level++ {
		total += counts[level] * levelValue
		levelValue *= 3
	}
	return total
}

func exchangeTowardMissingCrystal(
	counts [2][gsenhance.MaxCrystalLevel + 1]uint64,
	totals, needed [gsenhance.MaxCrystalLevel + 1]uint64,
) (CrystalExchangeRequest, bool) {
	for missing := gsenhance.MinCrystalLevel; missing <= gsenhance.MaxCrystalLevel; missing++ {
		if totals[missing] >= needed[missing] {
			continue
		}

		for distance := uint8(1); distance < gsenhance.MaxCrystalLevel; distance++ {
			if missing > distance {
				from := missing - distance
				if request, ok := exchangeFromSurplus(counts, totals, needed, from, from+1, 3); ok {
					return request, true
				}
			}
			if missing+distance <= gsenhance.MaxCrystalLevel {
				from := missing + distance
				if request, ok := exchangeFromSurplus(counts, totals, needed, from, from-1, 1); ok {
					return request, true
				}
			}
		}
	}

	return CrystalExchangeRequest{}, false
}

func exchangeFromSurplus(
	counts [2][gsenhance.MaxCrystalLevel + 1]uint64,
	totals, needed [gsenhance.MaxCrystalLevel + 1]uint64,
	from, to uint8,
	inputCount uint64,
) (CrystalExchangeRequest, bool) {
	if totals[from] <= needed[from] || totals[from]-needed[from] < inputCount {
		return CrystalExchangeRequest{}, false
	}

	for bindIndex, bound := range []bool{false, true} {
		if counts[bindIndex][from] < inputCount {
			continue
		}
		return CrystalExchangeRequest{
			FromLevel: from,
			ToLevel:   to,
			Bind:      bound,
			Batches:   1,
		}, true
	}
	return CrystalExchangeRequest{}, false
}

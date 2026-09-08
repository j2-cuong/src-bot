package botbehavior

import (
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsrepute"
)

const (
	PrestigePolicyVersion = "phase8-prestige-v1-deploy-d"
	PrestigeConvertCost   = uint64(10000)
)

var PrestigeCurrencyTemplate = gsitem.Template{
	Genre: 18, Detail: 1, Particular: 553, Level: 1,
}

type PrestigeSlot uint8

const (
	PrestigeSlotBelt PrestigeSlot = iota + 1
	PrestigeSlotRing
	PrestigeSlotPendant
	PrestigeSlotHead
	PrestigeSlotBody
	PrestigeSlotNecklace
	PrestigeSlotCuff
	PrestigeSlotShoes
)

// PrestigeCatalogEntry is an immutable, source-verified reputation token.
// LevelUp contains repute.xml thresholds indexed by the current level minus 1.
type PrestigeCatalogEntry struct {
	Priority            uint8
	Slot                PrestigeSlot
	Name                string
	Token               gsitem.Template
	Repute              gsrepute.Key
	Increment           int32
	LevelUp             [5]int32
	LevelUpCount        uint8
	DeploymentSupported bool
}

// Current Client and Server both deploy only 529/1..6. The fixed priority
// therefore permits 529/4, then fails closed at 529/7. Unsupported entries
// are retained in their real priority positions so selection can never skip
// a missing token and mutate a later, lower-priority reputation class.
var prestigePriorityCatalog = [...]PrestigeCatalogEntry{
	{
		Priority: 1, Slot: PrestigeSlotBelt, Name: "belt",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 4},
		Repute: gsrepute.Key{Camp: 5, Class: 2}, Increment: 1000,
		LevelUp: [5]int32{1000, 2000}, LevelUpCount: 2, DeploymentSupported: true,
	},
	{
		Priority: 2, Slot: PrestigeSlotRing, Name: "ring",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 7},
		Repute: gsrepute.Key{Camp: 11, Class: 1}, Increment: 4800,
		LevelUp: [5]int32{4800, 9600}, LevelUpCount: 2,
	},
	{
		Priority: 3, Slot: PrestigeSlotPendant, Name: "pendant",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 9},
		Repute: gsrepute.Key{Camp: 12, Class: 1}, Increment: 4800,
		LevelUp: [5]int32{4800, 9600}, LevelUpCount: 2,
	},
	{
		Priority: 4, Slot: PrestigeSlotHead, Name: "head",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 2},
		Repute: gsrepute.Key{Camp: 8, Class: 1}, Increment: 44000,
		LevelUp: [5]int32{1500, 3000, 4500, 35000, 70000}, LevelUpCount: 5,
		DeploymentSupported: true,
	},
	{
		Priority: 5, Slot: PrestigeSlotBody, Name: "body",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 3},
		Repute: gsrepute.Key{Camp: 7, Class: 1}, Increment: 57000,
		LevelUp: [5]int32{3000, 6000, 10000, 75000, 150000}, LevelUpCount: 5,
		DeploymentSupported: true,
	},
	{
		Priority: 6, Slot: PrestigeSlotNecklace, Name: "necklace",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 6},
		Repute: gsrepute.Key{Camp: 5, Class: 5}, Increment: 5000,
		LevelUp: [5]int32{5000, 10000}, LevelUpCount: 2, DeploymentSupported: true,
	},
	{
		Priority: 7, Slot: PrestigeSlotCuff, Name: "cuff",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 8},
		Repute: gsrepute.Key{Camp: 5, Class: 6}, Increment: 3000,
		LevelUp: [5]int32{3000, 6000}, LevelUpCount: 2,
	},
	{
		Priority: 8, Slot: PrestigeSlotShoes, Name: "shoes",
		Token:  gsitem.Template{Genre: 18, Detail: 1, Particular: 529, Level: 5},
		Repute: gsrepute.Key{Camp: 10, Class: 1}, Increment: 500,
		LevelUp: [5]int32{500, 1000}, LevelUpCount: 2, DeploymentSupported: true,
	},
}

// PrestigePriorityCatalog returns a value copy so callers cannot mutate the
// process-wide source of truth shared by all bot sessions.
func PrestigePriorityCatalog() [len(prestigePriorityCatalog)]PrestigeCatalogEntry {
	return prestigePriorityCatalog
}

func prestigeCatalogEntryByLevel(level uint8) (PrestigeCatalogEntry, bool) {
	for _, entry := range prestigePriorityCatalog {
		if entry.Token.Level == level {
			return entry, true
		}
	}
	return PrestigeCatalogEntry{}, false
}

func (entry PrestigeCatalogEntry) untouched(state gsrepute.State) bool {
	return state.Known && state.Level == 1 && state.Value == 0
}

// cumulativeValue converts the native level-relative value into one monotonic
// value. This mirrors KPlayerRepute::KData::ChangeValue in old_src.
func (entry PrestigeCatalogEntry) cumulativeValue(state gsrepute.State) (int64, bool) {
	maxLevel := entry.LevelUpCount + 1
	if !state.Known || state.Level < 1 || state.Level > maxLevel || state.Value < 0 {
		return 0, false
	}
	var total int64
	for level := uint8(1); level < state.Level; level++ {
		threshold := entry.LevelUp[level-1]
		if threshold <= 0 {
			return 0, false
		}
		total += int64(threshold)
	}
	if state.Level < maxLevel {
		threshold := entry.LevelUp[state.Level-1]
		if threshold <= 0 || state.Value >= threshold {
			return 0, false
		}
	}
	return total + int64(state.Value), true
}

func (entry PrestigeCatalogEntry) exactReputeDelta(before, after gsrepute.State) bool {
	beforeValue, beforeKnown := entry.cumulativeValue(before)
	afterValue, afterKnown := entry.cumulativeValue(after)
	return beforeKnown && afterKnown && afterValue-beforeValue == int64(entry.Increment)
}

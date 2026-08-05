package gscombat

import (
	"container/heap"
	"sort"
	"time"
)

const (
	DefaultTargetCandidateCap = 32
	MaximumTargetCandidateCap = 64
	NeutralMantleRank         = uint16(0x7fff)
	NeutralMatchupRank        = uint8(1)
)

type TargetReason uint8

const (
	TargetReasonUnknown TargetReason = iota
	TargetReasonLeaderLock
	TargetReasonLexicographic
)

type ObservationMeta struct {
	Known      bool
	Revision   uint64
	Generation uint64
	ObservedAt time.Time
}

type Uint8Observation struct {
	Value uint8
	Meta  ObservationMeta
}

type Uint16Observation struct {
	Value uint16
	Meta  ObservationMeta
}

type BoolObservation struct {
	Value bool
	Meta  ObservationMeta
}

type PositionObservation struct {
	X    int32
	Y    int32
	Meta ObservationMeta
}

type VitalsObservation struct {
	LifePermille      uint16
	CurrentLife       uint32
	MaxLife           uint32
	AbsoluteLifeKnown bool
	Meta              ObservationMeta
}

// HostilityResolver must interpret current camps for the active game mode. Its
// known result keeps unknown camp/relation fail-closed.
type HostilityResolver func(leaderCurrentCamp, targetCurrentCamp uint8) (hostile bool, known bool)

type TargetCandidate struct {
	NpcID      uint32
	PlayerID   uint32
	Kind       uint8
	MapID      int32
	SubWorldID int32

	KindAllowed bool
	Denied      bool

	Position           PositionObservation
	CurrentCamp        Uint8Observation
	Dead               BoolObservation
	Protected          BoolObservation
	Attackable         BoolObservation
	Vitals             VitalsObservation
	MantleRank         Uint16Observation
	MatchupRank        Uint8Observation
	ActivityPolicyRank uint8
}

type TargetFreshnessPolicy struct {
	PositionMaxAge       time.Duration
	LifeMaxAge           time.Duration
	LockedPositionMaxAge time.Duration
	LockedLifeMaxAge     time.Duration
	CampMaxAge           time.Duration
	StatusMaxAge         time.Duration
	MantleMaxAge         time.Duration
	MatchupMaxAge        time.Duration
}

func DefaultTargetFreshnessPolicy() TargetFreshnessPolicy {
	return TargetFreshnessPolicy{
		PositionMaxAge:       2 * time.Second,
		LifeMaxAge:           2 * time.Second,
		LockedPositionMaxAge: 5 * time.Second,
		LockedLifeMaxAge:     5 * time.Second,
		CampMaxAge:           5 * time.Second,
		StatusMaxAge:         5 * time.Second,
		MantleMaxAge:         5 * time.Minute,
		MatchupMaxAge:        5 * time.Minute,
	}
}

type TargetSelectionInput struct {
	Generation       uint64
	SnapshotRevision uint64
	BuiltAt          time.Time

	MapID             int32
	SubWorldID        int32
	LeaderNpcID       uint32
	MemberNpcIDs      []uint32
	LeaderPosition    PositionObservation
	LeaderCurrentCamp Uint8Observation

	AnchorX         int32
	AnchorY         int32
	HardLeashRadius uint32
	SafeCastMax     uint32
	LeaderLockNpcID uint32

	CandidateCap     int
	HPTieBand        uint16
	MantleTieBand    uint16
	ApproachTieBand  uint32
	Freshness        TargetFreshnessPolicy
	ResolveHostility HostilityResolver
	Candidates       []TargetCandidate
}

type TargetKey struct {
	LeaderLockRank     uint8
	ActivityPolicyRank uint8
	LifeClass          uint16
	MantleClass        uint16
	AbsoluteLife       uint32
	ApproachClass      uint16
	MatchupRank        uint8
	NpcID              uint32
}

type TargetSelectionResult struct {
	Generation       uint64
	SnapshotRevision uint64
	BuiltAt          time.Time
	Candidate        TargetCandidate
	Key              TargetKey
	Reason           TargetReason
	Examined         int
	Eligible         int
	Ranked           int
	Capped           bool
}

type rankedTarget struct {
	candidate             TargetCandidate
	distanceSquared       uint64
	leaderDistanceSquared uint64
	approachCost          uint32
	mantleEffective       uint16
	absoluteEffective     uint32
	key                   TargetKey
}

// SelectTarget filters into a bounded nearest set before median and ranking
// work. The caller remains responsible for supplying a spatially bounded query.
func SelectTarget(input TargetSelectionInput) (TargetSelectionResult, bool) {
	result := TargetSelectionResult{
		Generation: input.Generation, SnapshotRevision: input.SnapshotRevision,
		BuiltAt: input.BuiltAt, Examined: len(input.Candidates),
	}
	if !validSelectionInput(input) {
		return result, false
	}
	policy := normalizeFreshnessPolicy(input.Freshness)
	capLimit := normalizeCandidateCap(input.CandidateCap)
	lockedID := input.LeaderLockNpcID

	bounded := &targetMaxHeap{lockedNpcID: lockedID, targets: make([]rankedTarget, 0, capLimit)}
	heap.Init(bounded)
	for _, candidate := range input.Candidates {
		distanceSquared, leaderDistanceSquared, valid := validTargetCandidate(input, policy, candidate, candidate.NpcID == lockedID)
		if !valid {
			continue
		}
		result.Eligible++
		entry := rankedTarget{
			candidate: candidate, distanceSquared: distanceSquared,
			leaderDistanceSquared: leaderDistanceSquared,
		}
		if bounded.Len() < capLimit {
			heap.Push(bounded, entry)
			continue
		}
		if proximityLess(entry, bounded.targets[0], lockedID) {
			bounded.targets[0] = entry
			heap.Fix(bounded, 0)
		}
	}
	if bounded.Len() == 0 {
		return result, false
	}
	result.Capped = result.Eligible > bounded.Len()
	result.Ranked = bounded.Len()

	ranked := make([]rankedTarget, bounded.Len())
	copy(ranked, bounded.targets)
	prepareTargetKeys(ranked, input)
	sort.Slice(ranked, func(left, right int) bool {
		return CompareTargetKeys(ranked[left].key, ranked[right].key) < 0
	})
	winner := ranked[0]
	result.Candidate = winner.candidate
	result.Key = winner.key
	result.Reason = TargetReasonLexicographic
	if winner.candidate.NpcID == lockedID {
		result.Reason = TargetReasonLeaderLock
	}
	return result, true
}

// CompareTargetKeys returns a total deterministic ordering. Tie classes are
// frozen before this comparator runs, so it never reads clocks or mutable state.
func CompareTargetKeys(left, right TargetKey) int {
	switch {
	case left.LeaderLockRank != right.LeaderLockRank:
		return compareUnsigned(uint64(left.LeaderLockRank), uint64(right.LeaderLockRank))
	case left.ActivityPolicyRank != right.ActivityPolicyRank:
		return compareUnsigned(uint64(left.ActivityPolicyRank), uint64(right.ActivityPolicyRank))
	case left.LifeClass != right.LifeClass:
		return compareUnsigned(uint64(left.LifeClass), uint64(right.LifeClass))
	case left.MantleClass != right.MantleClass:
		return compareUnsigned(uint64(left.MantleClass), uint64(right.MantleClass))
	case left.AbsoluteLife != right.AbsoluteLife:
		return compareUnsigned(uint64(left.AbsoluteLife), uint64(right.AbsoluteLife))
	case left.ApproachClass != right.ApproachClass:
		return compareUnsigned(uint64(left.ApproachClass), uint64(right.ApproachClass))
	case left.MatchupRank != right.MatchupRank:
		return compareUnsigned(uint64(left.MatchupRank), uint64(right.MatchupRank))
	default:
		return compareUnsigned(uint64(left.NpcID), uint64(right.NpcID))
	}
}

func validSelectionInput(input TargetSelectionInput) bool {
	policy := normalizeFreshnessPolicy(input.Freshness)
	return input.Generation != 0 && input.SnapshotRevision != 0 && !input.BuiltAt.IsZero() &&
		input.LeaderNpcID != 0 && input.HardLeashRadius != 0 && input.ResolveHostility != nil &&
		observationFresh(input.LeaderPosition.Meta, input.Generation, input.BuiltAt, policy.PositionMaxAge) &&
		observationFresh(input.LeaderCurrentCamp.Meta, input.Generation, input.BuiltAt, policy.CampMaxAge)
}

func validTargetCandidate(input TargetSelectionInput, policy TargetFreshnessPolicy, candidate TargetCandidate, locked bool) (uint64, uint64, bool) {
	if candidate.NpcID == 0 || candidate.NpcID == input.LeaderNpcID || memberNpcID(input.MemberNpcIDs, candidate.NpcID) ||
		candidate.Denied || !candidate.KindAllowed ||
		candidate.MapID != input.MapID || candidate.SubWorldID != input.SubWorldID {
		return 0, 0, false
	}
	positionMaxAge := policy.PositionMaxAge
	lifeMaxAge := policy.LifeMaxAge
	if locked {
		positionMaxAge = policy.LockedPositionMaxAge
		lifeMaxAge = policy.LockedLifeMaxAge
	}
	if !observationFresh(candidate.Position.Meta, input.Generation, input.BuiltAt, positionMaxAge) ||
		!observationFresh(candidate.CurrentCamp.Meta, input.Generation, input.BuiltAt, policy.CampMaxAge) ||
		!observationFresh(candidate.Dead.Meta, input.Generation, input.BuiltAt, policy.StatusMaxAge) || candidate.Dead.Value ||
		!observationFresh(candidate.Protected.Meta, input.Generation, input.BuiltAt, policy.StatusMaxAge) || candidate.Protected.Value ||
		!observationFresh(candidate.Attackable.Meta, input.Generation, input.BuiltAt, policy.StatusMaxAge) || !candidate.Attackable.Value ||
		!observationFresh(candidate.Vitals.Meta, input.Generation, input.BuiltAt, lifeMaxAge) ||
		candidate.Vitals.MaxLife == 0 || candidate.Vitals.LifePermille > 1000 {
		return 0, 0, false
	}
	hostile, known := input.ResolveHostility(input.LeaderCurrentCamp.Value, candidate.CurrentCamp.Value)
	if !known || !hostile {
		return 0, 0, false
	}
	distanceSquared := squaredDistance(input.AnchorX, input.AnchorY, candidate.Position.X, candidate.Position.Y)
	hardLeashSquared := saturatingSquare(uint64(input.HardLeashRadius))
	if distanceSquared > hardLeashSquared {
		return 0, 0, false
	}
	leaderDistanceSquared := squaredDistance(
		input.LeaderPosition.X, input.LeaderPosition.Y, candidate.Position.X, candidate.Position.Y,
	)
	return distanceSquared, leaderDistanceSquared, true
}

func prepareTargetKeys(targets []rankedTarget, input TargetSelectionInput) {
	mantleKnown := make([]uint64, 0, len(targets))
	absoluteKnown := make([]uint64, 0, len(targets))
	policy := normalizeFreshnessPolicy(input.Freshness)
	for index := range targets {
		candidate := &targets[index].candidate
		if observationFresh(candidate.MantleRank.Meta, input.Generation, input.BuiltAt, policy.MantleMaxAge) {
			mantleKnown = append(mantleKnown, uint64(candidate.MantleRank.Value))
		}
		if candidate.Vitals.AbsoluteLifeKnown && observationFresh(candidate.Vitals.Meta, input.Generation, input.BuiltAt, policy.LifeMaxAge) {
			absoluteKnown = append(absoluteKnown, uint64(candidate.Vitals.CurrentLife))
		}
	}
	mantleMedian, hasMantle := integerMedian(mantleKnown)
	if !hasMantle {
		mantleMedian = uint64(NeutralMantleRank)
	}
	absoluteMedian, hasAbsolute := integerMedian(absoluteKnown)
	if !hasAbsolute {
		absoluteMedian = 0
	}

	lifeValues := make([]tieValue, len(targets))
	mantleValues := make([]tieValue, len(targets))
	approachValues := make([]tieValue, len(targets))
	for index := range targets {
		target := &targets[index]
		candidate := target.candidate
		target.mantleEffective = uint16(mantleMedian)
		if observationFresh(candidate.MantleRank.Meta, input.Generation, input.BuiltAt, policy.MantleMaxAge) {
			target.mantleEffective = candidate.MantleRank.Value
		}
		target.absoluteEffective = uint32(absoluteMedian)
		if candidate.Vitals.AbsoluteLifeKnown && observationFresh(candidate.Vitals.Meta, input.Generation, input.BuiltAt, policy.LifeMaxAge) {
			target.absoluteEffective = candidate.Vitals.CurrentLife
		}
		distance := integerSquareRoot(target.leaderDistanceSquared)
		if distance > uint64(input.SafeCastMax) {
			difference := distance - uint64(input.SafeCastMax)
			if difference > uint64(^uint32(0)) {
				target.approachCost = ^uint32(0)
			} else {
				target.approachCost = uint32(difference)
			}
		}
		lifeValues[index] = tieValue{value: uint64(candidate.Vitals.LifePermille), npcID: candidate.NpcID, index: index}
		mantleValues[index] = tieValue{value: uint64(target.mantleEffective), npcID: candidate.NpcID, index: index}
		approachValues[index] = tieValue{value: uint64(target.approachCost), npcID: candidate.NpcID, index: index}
	}
	lifeClasses := assignAnchoredTieClasses(lifeValues, uint64(input.HPTieBand))
	mantleClasses := assignAnchoredTieClasses(mantleValues, uint64(input.MantleTieBand))
	approachClasses := assignAnchoredTieClasses(approachValues, uint64(input.ApproachTieBand))
	for index := range targets {
		candidate := targets[index].candidate
		matchup := NeutralMatchupRank
		if observationFresh(candidate.MatchupRank.Meta, input.Generation, input.BuiltAt, policy.MatchupMaxAge) {
			matchup = candidate.MatchupRank.Value
		}
		lockRank := uint8(1)
		if candidate.NpcID == input.LeaderLockNpcID {
			lockRank = 0
		}
		targets[index].key = TargetKey{
			LeaderLockRank: lockRank, ActivityPolicyRank: candidate.ActivityPolicyRank,
			LifeClass: lifeClasses[index], MantleClass: mantleClasses[index],
			AbsoluteLife: targets[index].absoluteEffective, ApproachClass: approachClasses[index],
			MatchupRank: matchup, NpcID: candidate.NpcID,
		}
	}
}

type tieValue struct {
	value uint64
	npcID uint32
	index int
}

// Anchored classes preserve transitivity without origin-based buckets. Each
// class is anchored at its lowest frozen value; a new class starts only after
// that anchor's band is exceeded.
func assignAnchoredTieClasses(values []tieValue, band uint64) []uint16 {
	ordered := append([]tieValue(nil), values...)
	sort.Slice(ordered, func(left, right int) bool {
		if ordered[left].value != ordered[right].value {
			return ordered[left].value < ordered[right].value
		}
		return ordered[left].npcID < ordered[right].npcID
	})
	classes := make([]uint16, len(values))
	if len(ordered) == 0 {
		return classes
	}
	anchor := ordered[0].value
	class := uint16(0)
	for _, value := range ordered {
		if value.value > anchor && value.value-anchor > band {
			if class != ^uint16(0) {
				class++
			}
			anchor = value.value
		}
		classes[value.index] = class
	}
	return classes
}

type targetMaxHeap struct {
	lockedNpcID uint32
	targets     []rankedTarget
}

func (targets targetMaxHeap) Len() int { return len(targets.targets) }

func (targets targetMaxHeap) Less(left, right int) bool {
	return proximityLess(targets.targets[right], targets.targets[left], targets.lockedNpcID)
}

func (targets targetMaxHeap) Swap(left, right int) {
	targets.targets[left], targets.targets[right] = targets.targets[right], targets.targets[left]
}

func (targets *targetMaxHeap) Push(value any) {
	targets.targets = append(targets.targets, value.(rankedTarget))
}

func (targets *targetMaxHeap) Pop() any {
	old := targets.targets
	last := len(old) - 1
	value := old[last]
	old[last] = rankedTarget{}
	targets.targets = old[:last]
	return value
}

func proximityLess(left, right rankedTarget, lockedNpcID uint32) bool {
	leftLockRank := uint8(1)
	rightLockRank := uint8(1)
	if lockedNpcID != 0 && left.candidate.NpcID == lockedNpcID {
		leftLockRank = 0
	}
	if lockedNpcID != 0 && right.candidate.NpcID == lockedNpcID {
		rightLockRank = 0
	}
	if leftLockRank != rightLockRank {
		return leftLockRank < rightLockRank
	}
	if left.distanceSquared != right.distanceSquared {
		return left.distanceSquared < right.distanceSquared
	}
	return left.candidate.NpcID < right.candidate.NpcID
}

func normalizeCandidateCap(value int) int {
	if value <= 0 {
		return DefaultTargetCandidateCap
	}
	if value > MaximumTargetCandidateCap {
		return MaximumTargetCandidateCap
	}
	return value
}

func normalizeFreshnessPolicy(policy TargetFreshnessPolicy) TargetFreshnessPolicy {
	defaults := DefaultTargetFreshnessPolicy()
	if policy.PositionMaxAge <= 0 {
		policy.PositionMaxAge = defaults.PositionMaxAge
	}
	if policy.LifeMaxAge <= 0 {
		policy.LifeMaxAge = defaults.LifeMaxAge
	}
	if policy.LockedPositionMaxAge <= 0 {
		policy.LockedPositionMaxAge = defaults.LockedPositionMaxAge
	}
	if policy.LockedLifeMaxAge <= 0 {
		policy.LockedLifeMaxAge = defaults.LockedLifeMaxAge
	}
	if policy.CampMaxAge <= 0 {
		policy.CampMaxAge = defaults.CampMaxAge
	}
	if policy.StatusMaxAge <= 0 {
		policy.StatusMaxAge = defaults.StatusMaxAge
	}
	if policy.MantleMaxAge <= 0 {
		policy.MantleMaxAge = defaults.MantleMaxAge
	}
	if policy.MatchupMaxAge <= 0 {
		policy.MatchupMaxAge = defaults.MatchupMaxAge
	}
	return policy
}

func observationFresh(meta ObservationMeta, generation uint64, builtAt time.Time, maxAge time.Duration) bool {
	return meta.Known && meta.Generation == generation && meta.Revision != 0 && !meta.ObservedAt.IsZero() &&
		!meta.ObservedAt.After(builtAt) && builtAt.Sub(meta.ObservedAt) <= maxAge
}

func memberNpcID(memberIDs []uint32, npcID uint32) bool {
	for _, memberID := range memberIDs {
		if memberID == npcID {
			return true
		}
	}
	return false
}

func integerMedian(values []uint64) (uint64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	ordered := append([]uint64(nil), values...)
	sort.Slice(ordered, func(left, right int) bool { return ordered[left] < ordered[right] })
	middle := len(ordered) / 2
	if len(ordered)%2 != 0 {
		return ordered[middle], true
	}
	lower := ordered[middle-1]
	return lower + (ordered[middle]-lower)/2, true
}

func squaredDistance(leftX, leftY, rightX, rightY int32) uint64 {
	deltaX := absoluteInt64(int64(leftX) - int64(rightX))
	deltaY := absoluteInt64(int64(leftY) - int64(rightY))
	return saturatingAdd(saturatingSquare(deltaX), saturatingSquare(deltaY))
}

func absoluteInt64(value int64) uint64 {
	if value < 0 {
		return uint64(-value)
	}
	return uint64(value)
}

func saturatingSquare(value uint64) uint64 {
	maximum := ^uint64(0)
	if value != 0 && value > maximum/value {
		return maximum
	}
	return value * value
}

func saturatingAdd(left, right uint64) uint64 {
	maximum := ^uint64(0)
	if maximum-left < right {
		return maximum
	}
	return left + right
}

func integerSquareRoot(value uint64) uint64 {
	var result uint64
	var bit uint64 = 1 << 62
	for bit > value {
		bit >>= 2
	}
	for bit != 0 {
		if value >= result+bit {
			value -= result + bit
			result = (result >> 1) + bit
		} else {
			result >>= 1
		}
		bit >>= 2
	}
	return result
}

func compareUnsigned(left, right uint64) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

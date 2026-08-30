package gscombat

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	maximumTrackedStateEntries = 512
	stateTombstoneRetention    = 30 * time.Second
	statePruneInterval         = 10 * time.Second
)

type StateKnowledge uint8

const (
	StateUnknown StateKnowledge = iota
	StatePresent
	StateRemoved
)

type StateKey struct {
	AffectedID uint32
	SkillID    uint16
	StateType  uint8
}

type TrackedState struct {
	Key                 StateKey
	Knowledge           StateKnowledge
	Effect              StateEffect
	ObservationRevision uint64
	ObservedAt          time.Time
	Generation          uint64
	// ExpiresAt là thời điểm trạng thái này hết hạn theo chính server: mốc quan
	// sát + LeftFrames quy đổi qua StateEffectFramesPerSecond. Zero khi gói không
	// mang thời lượng (Removed, hoặc cả Left/TotalFrames == 0) — khi đó người đọc
	// phải coi trạng thái là có mặt vô thời hạn, không được tự bịa thời hạn.
	ExpiresAt time.Time
}

type SkillCastObservation struct {
	Cast       SkillCast
	ObservedAt time.Time
	Revision   uint64
	Generation uint64
}

type SkillFailureObservation struct {
	Failure    SkillFailure
	ObservedAt time.Time
	Revision   uint64
	Generation uint64
}

type DeathObservation struct {
	Death      Death
	ObservedAt time.Time
	Revision   uint64
	Generation uint64
}

type ReviveObservation struct {
	Revive     PlayerRevive
	ObservedAt time.Time
	Revision   uint64
	Generation uint64
}

type SkillLevelObservationRecord struct {
	Observation SkillLevelObservation
	ObservedAt  time.Time
	Revision    uint64
	Generation  uint64
}

type Snapshot struct {
	Known               bool
	Generation          uint64
	ObservationRevision uint64
	ContentRevision     uint64
	ObservedAt          time.Time
	// States is an immutable, revision-cached view. Callers must not modify it.
	States        []TrackedState
	Receipt       SkillCastObservation
	HasReceipt    bool
	DirectCast    SkillCastObservation
	HasDirectCast bool
	Failure       SkillFailureObservation
	HasFailure    bool
	Death         DeathObservation
	HasDeath      bool
	Revive        ReviveObservation
	HasRevive     bool
	SkillLevel    SkillLevelObservationRecord
	HasSkillLevel bool
}

// Tracker reduces combat observations. Death and revive remain events here;
// the character tracker remains authoritative for the bot's own life state.
// Opcode 133 is never correlated with a local cast, and timeout is not success.
type Tracker struct {
	mu sync.RWMutex

	generation           atomic.Uint64
	snapshot             Snapshot
	states               map[StateKey]TrackedState
	statesRevision       uint64
	cachedStatesRevision uint64
	cachedStates         []TrackedState
	nextStatePruneAt     time.Time
}

func NewTracker() *Tracker {
	return &Tracker{states: make(map[StateKey]TrackedState)}
}

func (tracker *Tracker) SetGeneration(generation uint64, observedAt time.Time) {
	if tracker == nil || generation == 0 {
		return
	}
	if tracker.generation.Load() == generation {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.snapshot.Generation == generation {
		tracker.generation.Store(generation)
		return
	}
	observationRevision := tracker.snapshot.ObservationRevision + 1
	tracker.snapshot = Snapshot{
		Generation: generation, ObservationRevision: observationRevision,
		ContentRevision: tracker.snapshot.ContentRevision + 1, ObservedAt: observedAt,
	}
	// A lifecycle boundary invalidates presence, but retaining tombstones keeps
	// unknown distinct from a state that was never observed.
	for key, state := range tracker.states {
		state.Knowledge = StateUnknown
		state.ObservationRevision = observationRevision
		state.ObservedAt = observedAt
		state.Generation = generation
		tracker.states[key] = state
	}
	if len(tracker.states) > 0 {
		tracker.statesRevision++
	}
	tracker.generation.Store(generation)
}

func (tracker *Tracker) ApplyAt(packet gsprotocol.Packet, observedAt time.Time) (bool, error) {
	if tracker == nil {
		return false, nil
	}
	switch packet.Protocol {
	case ProtocolNetCommandS2C, ProtocolDeathS2C, ProtocolSkillCastS2C,
		ProtocolDirectCastS2C, ProtocolSkillLevelS2C, ProtocolStateEffectS2C,
		ProtocolPlayerReviveS2C, ProtocolNpcRemoveS2C:
	default:
		return false, nil
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.pruneStaleStatesLocked(observedAt) {
		tracker.snapshot.ContentRevision++
	}

	nextObservation := func() uint64 {
		tracker.snapshot.ObservationRevision++
		tracker.snapshot.ObservedAt = observedAt
		return tracker.snapshot.ObservationRevision
	}
	markContentChanged := func(changed bool) {
		if changed {
			tracker.snapshot.ContentRevision++
		}
	}

	switch packet.Protocol {
	case ProtocolNetCommandS2C:
		command, err := ParseNetCommand(packet.Payload)
		if err != nil {
			return true, err
		}
		failure, ok := command.AsSkillFailure()
		if !ok {
			tracker.snapshot.Known = true
			nextObservation()
			return true, nil
		}
		revision := nextObservation()
		changed := !tracker.snapshot.HasFailure || tracker.snapshot.Failure.Failure != failure
		tracker.snapshot.Failure = SkillFailureObservation{Failure: failure, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasFailure = true
		markContentChanged(changed)
	case ProtocolDeathS2C:
		death, err := ParseDeath(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		statesChanged, statesTouched := tracker.invalidateActorStatesLocked(death.NpcID, revision, observedAt)
		changed := statesChanged
		if statesTouched {
			tracker.statesRevision++
		}
		changed = changed || !tracker.snapshot.HasDeath || tracker.snapshot.Death.Death != death
		tracker.snapshot.Death = DeathObservation{Death: death, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasDeath = true
		markContentChanged(changed)
	case ProtocolSkillCastS2C:
		cast, err := ParseSkillCast(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		changed := !tracker.snapshot.HasReceipt || tracker.snapshot.Receipt.Cast != cast
		tracker.snapshot.Receipt = SkillCastObservation{Cast: cast, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasReceipt = true
		markContentChanged(changed)
	case ProtocolDirectCastS2C:
		cast, err := ParseDirectSkillCast(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		changed := !tracker.snapshot.HasDirectCast || tracker.snapshot.DirectCast.Cast != cast
		tracker.snapshot.DirectCast = SkillCastObservation{Cast: cast, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasDirectCast = true
		markContentChanged(changed)
	case ProtocolSkillLevelS2C:
		observation, err := ParseSkillLevelObservation(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		changed := !tracker.snapshot.HasSkillLevel || tracker.snapshot.SkillLevel.Observation != observation
		tracker.snapshot.SkillLevel = SkillLevelObservationRecord{Observation: observation, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasSkillLevel = true
		markContentChanged(changed)
	case ProtocolStateEffectS2C:
		effect, err := ParseStateEffect(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		markContentChanged(tracker.applyStateEffectLocked(effect, revision, observedAt))
		tracker.statesRevision++
	case ProtocolPlayerReviveS2C:
		revive, err := ParsePlayerRevive(packet.Payload)
		if err != nil {
			return true, err
		}
		revision := nextObservation()
		statesChanged, statesTouched := tracker.invalidateActorStatesLocked(revive.NpcID, revision, observedAt)
		changed := statesChanged
		if statesTouched {
			tracker.statesRevision++
		}
		changed = changed || !tracker.snapshot.HasRevive || tracker.snapshot.Revive.Revive != revive
		tracker.snapshot.Revive = ReviveObservation{Revive: revive, ObservedAt: observedAt, Revision: revision, Generation: tracker.snapshot.Generation}
		tracker.snapshot.HasRevive = true
		markContentChanged(changed)
	case ProtocolNpcRemoveS2C:
		if err := validateFixed(packet.Payload, ProtocolNpcRemoveS2C, npcRemovePacketSize); err != nil {
			return true, err
		}
		actorID := gsprotocol.U32(packet.Payload, 1)
		if actorID == 0 || !tracker.hasActorStatesLocked(actorID) {
			return true, nil
		}
		revision := nextObservation()
		changed, touched := tracker.invalidateActorStatesLocked(actorID, revision, observedAt)
		if touched {
			tracker.statesRevision++
		}
		markContentChanged(changed)
	}
	tracker.snapshot.Known = true
	return true, nil
}

func (tracker *Tracker) applyStateEffectLocked(effect StateEffect, revision uint64, observedAt time.Time) bool {
	if !effect.Removed {
		key := StateKey{AffectedID: effect.AffectedID, SkillID: effect.SkillID, StateType: effect.StateType}
		previous, existed := tracker.states[key]
		changed := !existed || previous.Knowledge != StatePresent || !equalStateEffect(previous.Effect, effect)
		if !existed {
			tracker.makeStateRoomLocked(key)
		}
		tracker.states[key] = TrackedState{
			Key: key, Knowledge: StatePresent, Effect: effect,
			ObservationRevision: revision, ObservedAt: observedAt, Generation: tracker.snapshot.Generation,
			ExpiresAt: stateEffectExpiry(effect, observedAt),
		}
		return changed
	}

	matched := false
	changed := false
	for key, previous := range tracker.states {
		if key.AffectedID != effect.AffectedID || key.SkillID != effect.SkillID {
			continue
		}
		matched = true
		removed := effect
		removed.StateType = key.StateType
		changed = changed || previous.Knowledge != StateRemoved || !equalStateEffect(previous.Effect, removed)
		tracker.states[key] = TrackedState{
			Key: key, Knowledge: StateRemoved, Effect: removed,
			ObservationRevision: revision, ObservedAt: observedAt, Generation: tracker.snapshot.Generation,
		}
	}
	if matched {
		return changed
	}

	key := StateKey{AffectedID: effect.AffectedID, SkillID: effect.SkillID, StateType: effect.StateType}
	tracker.makeStateRoomLocked(key)
	tracker.states[key] = TrackedState{
		Key: key, Knowledge: StateRemoved, Effect: effect,
		ObservationRevision: revision, ObservedAt: observedAt, Generation: tracker.snapshot.Generation,
	}
	return true
}

// stateEffectExpiry quy LeftFrames của gói 135 thành thời điểm hết hạn tuyệt
// đối. Mỗi gói add/update đều mang số frame CÒN LẠI tại lúc gửi, nên mốc này có
// thể tính lại từ đầu ở mọi lần đồng bộ lại mà không cần đếm thời gian cục bộ.
// LeftFrames == 0 với trạng thái đang bật nghĩa là trạng thái không có hạn
// (permanent/aura) — trả về zero, không phải "đã hết hạn".
func stateEffectExpiry(effect StateEffect, observedAt time.Time) time.Time {
	if effect.Removed || observedAt.IsZero() || effect.LeftFrames <= 0 {
		return time.Time{}
	}
	return observedAt.Add(effect.Duration(effect.LeftFrames))
}

func (tracker *Tracker) hasActorStatesLocked(actorID uint32) bool {
	for key := range tracker.states {
		if key.AffectedID == actorID {
			return true
		}
	}
	return false
}

func (tracker *Tracker) pruneStaleStatesLocked(now time.Time) bool {
	if now.IsZero() || !tracker.nextStatePruneAt.IsZero() && now.Before(tracker.nextStatePruneAt) {
		return false
	}
	tracker.nextStatePruneAt = now.Add(statePruneInterval)
	changed := false
	for key, state := range tracker.states {
		if state.Knowledge == StatePresent || state.ObservedAt.IsZero() ||
			now.Before(state.ObservedAt.Add(stateTombstoneRetention)) {
			continue
		}
		delete(tracker.states, key)
		changed = true
	}
	if changed {
		tracker.statesRevision++
	}
	return changed
}

func (tracker *Tracker) makeStateRoomLocked(incoming StateKey) {
	if _, exists := tracker.states[incoming]; exists || len(tracker.states) < maximumTrackedStateEntries {
		return
	}
	var victim StateKey
	var victimState TrackedState
	found := false
	for key, state := range tracker.states {
		if !found || stateEvictionWorse(state, key, victimState, victim) {
			victim, victimState, found = key, state, true
		}
	}
	if found {
		delete(tracker.states, victim)
	}
}

func stateEvictionWorse(candidate TrackedState, candidateKey StateKey,
	current TrackedState, currentKey StateKey) bool {
	candidateDisposable := candidate.Knowledge != StatePresent
	currentDisposable := current.Knowledge != StatePresent
	if candidateDisposable != currentDisposable {
		return candidateDisposable
	}
	if !candidate.ObservedAt.Equal(current.ObservedAt) {
		return candidate.ObservedAt.Before(current.ObservedAt)
	}
	if candidateKey.AffectedID != currentKey.AffectedID {
		return candidateKey.AffectedID < currentKey.AffectedID
	}
	if candidateKey.SkillID != currentKey.SkillID {
		return candidateKey.SkillID < currentKey.SkillID
	}
	return candidateKey.StateType < currentKey.StateType
}

func (tracker *Tracker) invalidateActorStatesLocked(actorID uint32, revision uint64,
	observedAt time.Time) (changed, touched bool) {
	for key, state := range tracker.states {
		if key.AffectedID != actorID {
			continue
		}
		touched = true
		changed = changed || state.Knowledge != StateUnknown
		state.Knowledge = StateUnknown
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		state.Generation = tracker.snapshot.Generation
		tracker.states[key] = state
	}
	return changed, touched
}

func (tracker *Tracker) Snapshot() Snapshot {
	if tracker == nil {
		return Snapshot{}
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.cachedStatesRevision != tracker.statesRevision {
		tracker.cachedStates = make([]TrackedState, 0, len(tracker.states))
		for _, state := range tracker.states {
			// State effects are replaced, never mutated, so cached snapshots can
			// share their immutable magic backing arrays without per-tick copies.
			tracker.cachedStates = append(tracker.cachedStates, state)
		}
		sort.Slice(tracker.cachedStates, func(left, right int) bool {
			if tracker.cachedStates[left].Key.AffectedID != tracker.cachedStates[right].Key.AffectedID {
				return tracker.cachedStates[left].Key.AffectedID < tracker.cachedStates[right].Key.AffectedID
			}
			if tracker.cachedStates[left].Key.SkillID != tracker.cachedStates[right].Key.SkillID {
				return tracker.cachedStates[left].Key.SkillID < tracker.cachedStates[right].Key.SkillID
			}
			return tracker.cachedStates[left].Key.StateType < tracker.cachedStates[right].Key.StateType
		})
		tracker.cachedStatesRevision = tracker.statesRevision
	}
	snapshot := tracker.snapshot
	snapshot.States = tracker.cachedStates
	return snapshot
}

func equalStateEffect(left, right StateEffect) bool {
	if left.AffectedID != right.AffectedID || left.SkillID != right.SkillID ||
		left.Level != right.Level || left.StateType != right.StateType ||
		left.MagicCount != right.MagicCount || left.SaveOnDeath != right.SaveOnDeath ||
		left.LeftFrames != right.LeftFrames || left.TotalFrames != right.TotalFrames ||
		left.Removed != right.Removed || len(left.Magic) != len(right.Magic) {
		return false
	}
	for index := range left.Magic {
		if left.Magic[index] != right.Magic[index] {
			return false
		}
	}
	return true
}

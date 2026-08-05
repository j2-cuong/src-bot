package gsskill

import (
	"sort"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

type SkillState struct {
	SkillID             int32
	Level               int32
	Experience          int32
	Slot                int32
	Forbidden           int32
	HasLevel            bool
	HasExperience       bool
	HasSlot             bool
	HasForbidden        bool
	ObservationRevision uint64
	ObservedAt          time.Time
}

type Snapshot struct {
	Known               bool
	Generation          uint64
	ObservationRevision uint64
	ContentRevision     uint64
	ObservedAt          time.Time
	Skills              []SkillState
	RemainingPoints     int32
	PointsKnown         bool
	AllForbidden        int32
	AllForbiddenKnown   bool
}

type ApplyResult struct {
	Handled            bool
	UnknownSubprotocol uint16
}

// Tracker reduces authoritative S2C 217 events without inferring local success.
type Tracker struct {
	mu sync.RWMutex

	generation          uint64
	observationRevision uint64
	contentRevision     uint64
	observedAt          time.Time
	known               bool
	skills              map[int32]SkillState
	remainingPoints     int32
	pointsKnown         bool
	allForbidden        int32
	allForbiddenKnown   bool
	initialSyncComplete bool
}

func NewTracker() *Tracker {
	return &Tracker{skills: make(map[int32]SkillState)}
}

func (tracker *Tracker) SetGeneration(generation uint64, observedAt time.Time) {
	if tracker == nil || generation == 0 {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.generation == generation {
		return
	}
	tracker.generation = generation
	tracker.observationRevision++
	tracker.contentRevision++
	tracker.observedAt = observedAt
	tracker.known = false
	clear(tracker.skills)
	tracker.remainingPoints = 0
	tracker.pointsKnown = false
	tracker.allForbidden = 0
	tracker.allForbiddenKnown = false
	tracker.initialSyncComplete = false
}

func (tracker *Tracker) ApplyAt(packet gsprotocol.Packet, observedAt time.Time) (ApplyResult, error) {
	if tracker == nil || packet.Protocol != ProtocolS2C {
		return ApplyResult{}, nil
	}
	event, err := ParseS2C(packet.Payload)
	if err != nil {
		return ApplyResult{Handled: true}, err
	}

	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	tracker.observationRevision++
	tracker.observedAt = observedAt
	revision := tracker.observationRevision
	changed := false

	switch value := event.(type) {
	case SkillAdded:
		state, exists := tracker.skills[value.SkillID]
		changed = !state.HasLevel || !state.HasExperience || !state.HasSlot ||
			state.Level != value.Level || state.Experience != value.Experience || state.Slot != value.Slot
		state.SkillID = value.SkillID
		state.Level = value.Level
		state.Experience = value.Experience
		state.Slot = value.Slot
		state.HasLevel = true
		state.HasExperience = true
		state.HasSlot = true
		if tracker.initialSyncComplete && !exists {
			state.Forbidden = 0
			state.HasForbidden = true
		}
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		tracker.skills[value.SkillID] = state
	case SkillDeleted:
		_, changed = tracker.skills[value.SkillID]
		delete(tracker.skills, value.SkillID)
	case SkillLevelSet:
		state := tracker.skills[value.SkillID]
		changed = !state.HasLevel || state.Level != value.Level
		state.SkillID = value.SkillID
		state.Level = value.Level
		state.HasLevel = true
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		tracker.skills[value.SkillID] = state
	case SkillExperienceSet:
		state := tracker.skills[value.SkillID]
		changed = !state.HasExperience || state.Experience != value.Experience
		state.SkillID = value.SkillID
		state.Experience = value.Experience
		state.HasExperience = true
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		tracker.skills[value.SkillID] = state
	case SkillForbiddenSet:
		state := tracker.skills[value.SkillID]
		changed = !state.HasForbidden || state.Forbidden != value.Forbidden
		state.SkillID = value.SkillID
		state.Forbidden = value.Forbidden
		state.HasForbidden = true
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		tracker.skills[value.SkillID] = state
	case AllSkillsForbiddenSet:
		changed = !tracker.allForbiddenKnown || tracker.allForbidden != value.Forbidden
		tracker.allForbidden = value.Forbidden
		tracker.allForbiddenKnown = true
	case SkillPointsSet:
		changed = !tracker.pointsKnown || tracker.remainingPoints != value.Remaining
		tracker.remainingPoints = value.Remaining
		tracker.pointsKnown = true
	case UnknownS2C:
		return ApplyResult{Handled: true, UnknownSubprotocol: value.Subprotocol}, nil
	}
	tracker.known = true
	if changed {
		tracker.contentRevision++
	}
	return ApplyResult{Handled: true}, nil
}

// CompleteInitialSync seals native defaults after the ordered login snapshot.
// Newly loaded skills and the global skill gate start enabled in the server;
// subprotocols 4 and 5 override these defaults whenever the server changes them.
func (tracker *Tracker) CompleteInitialSync(observedAt time.Time) {
	if tracker == nil || observedAt.IsZero() {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	changed := false
	tracker.observationRevision++
	revision := tracker.observationRevision
	tracker.observedAt = observedAt
	tracker.initialSyncComplete = true
	if !tracker.allForbiddenKnown {
		tracker.allForbidden = 0
		tracker.allForbiddenKnown = true
		changed = true
	}
	for skillID, state := range tracker.skills {
		if state.HasForbidden {
			continue
		}
		state.Forbidden = 0
		state.HasForbidden = true
		state.ObservationRevision = revision
		state.ObservedAt = observedAt
		tracker.skills[skillID] = state
		changed = true
	}
	if changed {
		tracker.contentRevision++
	}
}

func (tracker *Tracker) Snapshot() Snapshot {
	if tracker == nil {
		return Snapshot{}
	}
	tracker.mu.RLock()
	defer tracker.mu.RUnlock()
	snapshot := Snapshot{
		Known: tracker.known, Generation: tracker.generation, ObservationRevision: tracker.observationRevision,
		ContentRevision: tracker.contentRevision, ObservedAt: tracker.observedAt,
		RemainingPoints: tracker.remainingPoints, PointsKnown: tracker.pointsKnown,
		AllForbidden: tracker.allForbidden, AllForbiddenKnown: tracker.allForbiddenKnown,
		Skills: make([]SkillState, 0, len(tracker.skills)),
	}
	for _, state := range tracker.skills {
		snapshot.Skills = append(snapshot.Skills, state)
	}
	sort.Slice(snapshot.Skills, func(left, right int) bool {
		return snapshot.Skills[left].SkillID < snapshot.Skills[right].SkillID
	})
	return snapshot
}

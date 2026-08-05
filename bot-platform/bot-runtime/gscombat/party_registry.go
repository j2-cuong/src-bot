package gscombat

import (
	"sort"
	"sync"
	"time"
)

// PartyMemberRef identifies one live runtime state without account data.
type PartyMemberRef struct {
	PlayerID   uint32
	NpcID      uint32
	Generation uint64
}

// PartyRosterMember is the authoritative membership state received from the
// GameServer. Names and account identifiers are deliberately excluded.
type PartyRosterMember struct {
	PlayerID uint32
	Online   bool
	MapID    uint32
}

// PartyRosterObservation is one session's immutable view of server party state.
type PartyRosterObservation struct {
	Known          bool
	TeamID         uint32
	LeaderPlayerID uint32
	Members        []PartyRosterMember
	Revision       uint64
	ObservedAt     time.Time
}

// PartyParticipantObservation registers state that is currently alive in this
// process. ScanReady is a lifecycle gate supplied by the later integration.
type PartyParticipantObservation struct {
	TeamNumber    uint16
	Member        PartyMemberRef
	Online        bool
	ScanReady     bool
	StateRevision uint64
	ObservedAt    time.Time
	Roster        PartyRosterObservation
}

// PartyScanOwner is the only runtime state allowed to build target proposals.
type PartyScanOwner struct {
	TeamNumber     uint16
	TeamID         uint32
	Member         PartyMemberRef
	PartyEpoch     uint64
	RosterRevision uint64
	AcquiredAt     time.Time
}

// TargetProposal is produced by the pure target selector. The registry fences
// it against owner, reconnect, roster, and snapshot changes before publishing.
type TargetProposal struct {
	TeamNumber       uint16
	TeamID           uint32
	Owner            PartyMemberRef
	PartyEpoch       uint64
	RosterRevision   uint64
	SnapshotRevision uint64
	TargetNpcID      uint32
	SelectedAt       time.Time
	ExpiresAt        time.Time
	Reason           TargetReason
}

// TargetLease is the single shared target state visible to party members.
type TargetLease struct {
	TargetProposal
	Revision  uint64
	UpdatedAt time.Time
}

func (lease TargetLease) ValidAt(now time.Time) bool {
	return lease.TargetNpcID != 0 && !lease.ExpiresAt.IsZero() && now.Before(lease.ExpiresAt)
}

// PartyRegistrySnapshot is a copy safe for readers outside the registry lock.
type PartyRegistrySnapshot struct {
	TeamNumber          uint16
	TeamID              uint32
	PartyEpoch          uint64
	ObservationRevision uint64
	ContentRevision     uint64
	RosterRevision      uint64
	ObservedAt          time.Time
	UpdatedAt           time.Time
	Owner               PartyScanOwner
	HasOwner            bool
	Target              TargetLease
	HasTarget           bool
	LiveMembers         []PartyMemberRef
}

func (snapshot PartyRegistrySnapshot) IsScanOwner(member PartyMemberRef) bool {
	return snapshot.HasOwner && samePartyMember(snapshot.Owner.Member, member)
}

// PartyCombatRegistry owns process-wide party state. TeamNumber is a namespace;
// authoritative TeamID and roster state decide membership and scan ownership.
type PartyCombatRegistry struct {
	mu      sync.RWMutex
	parties map[uint16]*partyRegistryState
}

type partyRegistryState struct {
	teamNumber uint16
	teamID     uint32
	epoch      uint64

	observationRevision uint64
	contentRevision     uint64
	rosterRevision      uint64
	observedAt          time.Time
	updatedAt           time.Time

	participants map[uint32]PartyParticipantObservation
	roster       PartyRosterObservation
	hasRoster    bool
	owner        PartyScanOwner
	hasOwner     bool
	target       TargetLease
	hasTarget    bool
	// Preserve the newest published world snapshot after invalidation/expiry so
	// a delayed proposal cannot resurrect an already-cleared target.
	targetSnapshotRevision uint64
}

// ProcessPartyCombatRegistry is the shared registry intended for runtime
// integration. Tests and tools may construct isolated registries with New.
var ProcessPartyCombatRegistry = NewPartyCombatRegistry()

func NewPartyCombatRegistry() *PartyCombatRegistry {
	return &PartyCombatRegistry{parties: make(map[uint16]*partyRegistryState)}
}

// ObserveParticipant accepts only the newest state for a PlayerID. A reconnect
// generation replaces the old session and stale packets can no longer mutate it.
func (registry *PartyCombatRegistry) ObserveParticipant(observation PartyParticipantObservation) (PartyRegistrySnapshot, bool) {
	if registry == nil || !validParticipantObservation(observation) {
		return PartyRegistrySnapshot{}, false
	}
	observation.Roster.Members = normalizeRosterMembers(observation.Roster.Members)

	registry.mu.Lock()
	defer registry.mu.Unlock()
	party := registry.parties[observation.TeamNumber]
	if party == nil {
		party = &partyRegistryState{
			teamNumber:   observation.TeamNumber,
			participants: make(map[uint32]PartyParticipantObservation),
		}
		registry.parties[observation.TeamNumber] = party
	}
	previous, exists := party.participants[observation.Member.PlayerID]
	if exists && staleParticipantObservation(previous, observation) {
		return snapshotPartyLocked(party, observation.ObservedAt), false
	}

	party.participants[observation.Member.PlayerID] = observation
	party.observationRevision++
	party.observedAt = laterTime(party.observedAt, observation.ObservedAt)
	if !exists || !sameParticipantContent(previous, observation) {
		party.contentRevision++
		party.updatedAt = observation.ObservedAt
	}
	recomputePartyOwnerLocked(party, observation.ObservedAt)
	return snapshotPartyLocked(party, observation.ObservedAt), true
}

// UnregisterParticipant removes exactly one reconnect generation. A delayed
// close from an old connection cannot evict the replacement session.
func (registry *PartyCombatRegistry) UnregisterParticipant(teamNumber uint16, member PartyMemberRef, observedAt time.Time) bool {
	if registry == nil || teamNumber == 0 || member.PlayerID == 0 || member.Generation == 0 || observedAt.IsZero() {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	party := registry.parties[teamNumber]
	if party == nil {
		return false
	}
	current, exists := party.participants[member.PlayerID]
	if !exists || current.Member.Generation != member.Generation {
		return false
	}
	delete(party.participants, member.PlayerID)
	party.observationRevision++
	party.contentRevision++
	party.observedAt = laterTime(party.observedAt, observedAt)
	party.updatedAt = observedAt
	recomputePartyOwnerLocked(party, observedAt)
	return true
}

// PublishTargetProposal replaces the shared lease only when all state fences
// still match the current scan owner.
func (registry *PartyCombatRegistry) PublishTargetProposal(proposal TargetProposal) (TargetLease, bool) {
	if registry == nil || !validTargetProposal(proposal) {
		return TargetLease{}, false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	party := registry.parties[proposal.TeamNumber]
	if party == nil || !party.hasOwner || party.teamID != proposal.TeamID || party.epoch != proposal.PartyEpoch ||
		party.rosterRevision != proposal.RosterRevision || !samePartyMember(party.owner.Member, proposal.Owner) {
		return TargetLease{}, false
	}
	if proposal.SelectedAt.Before(party.owner.AcquiredAt) {
		return TargetLease{}, false
	}
	if proposal.SnapshotRevision <= party.targetSnapshotRevision {
		return TargetLease{}, false
	}

	party.observationRevision++
	party.contentRevision++
	party.observedAt = laterTime(party.observedAt, proposal.SelectedAt)
	party.updatedAt = proposal.SelectedAt
	party.target = TargetLease{
		TargetProposal: proposal,
		Revision:       party.contentRevision,
		UpdatedAt:      proposal.SelectedAt,
	}
	party.hasTarget = true
	party.targetSnapshotRevision = proposal.SnapshotRevision
	return party.target, true
}

// InvalidateTarget accepts evidence from any current runtime member of the same
// authoritative team, while rejecting old reconnect generations.
func (registry *PartyCombatRegistry) InvalidateTarget(teamNumber uint16, observer PartyMemberRef, targetNpcID uint32, observedAt time.Time) bool {
	if registry == nil || teamNumber == 0 || observer.PlayerID == 0 || observer.Generation == 0 || observedAt.IsZero() {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	party := registry.parties[teamNumber]
	if party == nil || !party.hasTarget || targetNpcID != 0 && party.target.TargetNpcID != targetNpcID {
		return false
	}
	participant, exists := party.participants[observer.PlayerID]
	if !exists || !samePartyMember(participant.Member, observer) || !participant.Online || !participant.Roster.Known ||
		participant.Roster.TeamID != party.teamID || !party.hasRoster || !rosterContains(party.roster.Members, observer.PlayerID) {
		return false
	}
	if observedAt.Before(party.target.UpdatedAt) {
		return false
	}
	clearPartyTargetLocked(party, observedAt)
	return true
}

// ExpireTarget performs deadline cleanup from the caller's existing scheduler.
func (registry *PartyCombatRegistry) ExpireTarget(teamNumber uint16, now time.Time) bool {
	if registry == nil || teamNumber == 0 || now.IsZero() {
		return false
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	party := registry.parties[teamNumber]
	if party == nil || !party.hasTarget || now.Before(party.target.ExpiresAt) {
		return false
	}
	clearPartyTargetLocked(party, now)
	return true
}

func (registry *PartyCombatRegistry) Snapshot(teamNumber uint16, now time.Time) (PartyRegistrySnapshot, bool) {
	if registry == nil || teamNumber == 0 {
		return PartyRegistrySnapshot{}, false
	}
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	party := registry.parties[teamNumber]
	if party == nil {
		return PartyRegistrySnapshot{}, false
	}
	return snapshotPartyLocked(party, now), true
}

func validParticipantObservation(observation PartyParticipantObservation) bool {
	return observation.TeamNumber != 0 && observation.Member.PlayerID != 0 && observation.Member.Generation != 0 &&
		!observation.ObservedAt.IsZero() && !observation.Roster.ObservedAt.IsZero()
}

func staleParticipantObservation(previous, next PartyParticipantObservation) bool {
	if next.Member.Generation != previous.Member.Generation {
		return next.Member.Generation < previous.Member.Generation
	}
	if next.StateRevision < previous.StateRevision {
		return true
	}
	if previous.Roster.Known && next.Roster.Known {
		if next.Roster.Revision != previous.Roster.Revision {
			return next.Roster.Revision < previous.Roster.Revision
		}
		if next.Roster.ObservedAt.Before(previous.Roster.ObservedAt) {
			return true
		}
	}
	return !next.ObservedAt.After(previous.ObservedAt)
}

func sameParticipantContent(left, right PartyParticipantObservation) bool {
	if left.Member != right.Member || left.Online != right.Online || left.ScanReady != right.ScanReady ||
		left.Roster.Known != right.Roster.Known ||
		left.Roster.TeamID != right.Roster.TeamID || left.Roster.LeaderPlayerID != right.Roster.LeaderPlayerID ||
		len(left.Roster.Members) != len(right.Roster.Members) {
		return false
	}
	for index := range left.Roster.Members {
		if left.Roster.Members[index] != right.Roster.Members[index] {
			return false
		}
	}
	return true
}

func recomputePartyOwnerLocked(party *partyRegistryState, observedAt time.Time) {
	roster, hasRoster := canonicalRosterLocked(party)
	rosterChanged := party.hasRoster != hasRoster || hasRoster && !sameRosterContent(party.roster, roster)
	if rosterChanged {
		party.rosterRevision++
		if party.rosterRevision == 0 {
			party.rosterRevision = 1
		}
		party.contentRevision++
		party.updatedAt = observedAt
	}
	party.roster = roster
	party.hasRoster = hasRoster
	newTeamID := uint32(0)
	var owner PartyScanOwner
	hasOwner := false
	if hasRoster && roster.TeamID != 0 {
		newTeamID = roster.TeamID
		if participant, exists := party.participants[roster.LeaderPlayerID]; exists && participant.Online && participant.ScanReady &&
			participant.Roster.Known && participant.Roster.TeamID == roster.TeamID &&
			sameRosterIdentity(participant.Roster, roster) && rosterMemberOnline(roster.Members, roster.LeaderPlayerID) {
			hasOwner = true
			owner = PartyScanOwner{
				TeamNumber: party.teamNumber, TeamID: roster.TeamID, Member: participant.Member,
				RosterRevision: party.rosterRevision, AcquiredAt: observedAt,
			}
		}
	}

	ownerChanged := party.teamID != newTeamID || party.hasOwner != hasOwner ||
		(hasOwner && !samePartyMember(party.owner.Member, owner.Member))
	party.teamID = newTeamID
	if ownerChanged {
		party.epoch++
		if party.epoch == 0 {
			party.epoch = 1
		}
		party.contentRevision++
		party.updatedAt = observedAt
		party.targetSnapshotRevision = 0
		clearPartyTargetLocked(party, observedAt)
	} else if rosterChanged {
		party.targetSnapshotRevision = 0
		clearPartyTargetLocked(party, observedAt)
	}
	party.hasOwner = hasOwner
	if hasOwner {
		if !ownerChanged {
			owner.AcquiredAt = party.owner.AcquiredAt
		}
		owner.PartyEpoch = party.epoch
		party.owner = owner
	} else {
		party.owner = PartyScanOwner{}
	}
}

func canonicalRosterLocked(party *partyRegistryState) (PartyRosterObservation, bool) {
	var selected PartyRosterObservation
	var observer PartyMemberRef
	found := false
	for _, participant := range party.participants {
		roster := participant.Roster
		if !participant.Online || !roster.Known || roster.TeamID == 0 || roster.LeaderPlayerID == 0 ||
			!rosterContains(roster.Members, participant.Member.PlayerID) {
			continue
		}
		if found && !sameRosterIdentity(selected, roster) {
			return PartyRosterObservation{}, false
		}
		if !found || roster.ObservedAt.After(selected.ObservedAt) ||
			(roster.ObservedAt.Equal(selected.ObservedAt) && roster.Revision > selected.Revision) ||
			(roster.ObservedAt.Equal(selected.ObservedAt) && roster.Revision == selected.Revision && participant.Member.PlayerID < observer.PlayerID) {
			selected = roster
			observer = participant.Member
			found = true
		}
	}
	return selected, found
}

func sameRosterContent(left, right PartyRosterObservation) bool {
	if left.Known != right.Known || left.TeamID != right.TeamID || left.LeaderPlayerID != right.LeaderPlayerID ||
		len(left.Members) != len(right.Members) {
		return false
	}
	for index := range left.Members {
		if left.Members[index] != right.Members[index] {
			return false
		}
	}
	return true
}

func sameRosterIdentity(left, right PartyRosterObservation) bool {
	if left.TeamID != right.TeamID || left.LeaderPlayerID != right.LeaderPlayerID || len(left.Members) != len(right.Members) {
		return false
	}
	for index := range left.Members {
		if left.Members[index].PlayerID != right.Members[index].PlayerID {
			return false
		}
	}
	return true
}

func normalizeRosterMembers(members []PartyRosterMember) []PartyRosterMember {
	result := make([]PartyRosterMember, 0, len(members))
	for _, member := range members {
		if member.PlayerID != 0 {
			result = append(result, member)
		}
	}
	sort.Slice(result, func(left, right int) bool {
		return result[left].PlayerID < result[right].PlayerID
	})
	write := 0
	for _, member := range result {
		if write != 0 && result[write-1].PlayerID == member.PlayerID {
			result[write-1] = member
			continue
		}
		result[write] = member
		write++
	}
	return result[:write]
}

func rosterContains(members []PartyRosterMember, playerID uint32) bool {
	index := sort.Search(len(members), func(index int) bool { return members[index].PlayerID >= playerID })
	return index < len(members) && members[index].PlayerID == playerID
}

func rosterMemberOnline(members []PartyRosterMember, playerID uint32) bool {
	index := sort.Search(len(members), func(index int) bool { return members[index].PlayerID >= playerID })
	return index < len(members) && members[index].PlayerID == playerID && members[index].Online
}

func validTargetProposal(proposal TargetProposal) bool {
	return proposal.TeamNumber != 0 && proposal.TeamID != 0 && proposal.Owner.PlayerID != 0 &&
		proposal.Owner.Generation != 0 && proposal.PartyEpoch != 0 && proposal.RosterRevision != 0 &&
		proposal.SnapshotRevision != 0 && proposal.TargetNpcID != 0 && !proposal.SelectedAt.IsZero() &&
		proposal.ExpiresAt.After(proposal.SelectedAt)
}

func clearPartyTargetLocked(party *partyRegistryState, observedAt time.Time) {
	if !party.hasTarget {
		return
	}
	party.hasTarget = false
	party.target = TargetLease{}
	party.observationRevision++
	party.contentRevision++
	party.observedAt = laterTime(party.observedAt, observedAt)
	party.updatedAt = observedAt
}

func snapshotPartyLocked(party *partyRegistryState, now time.Time) PartyRegistrySnapshot {
	snapshot := PartyRegistrySnapshot{
		TeamNumber: party.teamNumber, TeamID: party.teamID, PartyEpoch: party.epoch,
		ObservationRevision: party.observationRevision, ContentRevision: party.contentRevision,
		RosterRevision: party.rosterRevision, ObservedAt: party.observedAt, UpdatedAt: party.updatedAt,
		Owner: party.owner, HasOwner: party.hasOwner,
		Target: party.target, HasTarget: party.hasTarget && (now.IsZero() || party.target.ValidAt(now)),
		LiveMembers: make([]PartyMemberRef, 0, len(party.participants)),
	}
	for _, participant := range party.participants {
		if participant.Online && party.teamID != 0 && party.hasRoster && participant.Roster.Known &&
			participant.Roster.TeamID == party.teamID && rosterContains(party.roster.Members, participant.Member.PlayerID) {
			snapshot.LiveMembers = append(snapshot.LiveMembers, participant.Member)
		}
	}
	sort.Slice(snapshot.LiveMembers, func(left, right int) bool {
		if snapshot.LiveMembers[left].PlayerID != snapshot.LiveMembers[right].PlayerID {
			return snapshot.LiveMembers[left].PlayerID < snapshot.LiveMembers[right].PlayerID
		}
		return snapshot.LiveMembers[left].Generation < snapshot.LiveMembers[right].Generation
	})
	return snapshot
}

func samePartyMember(left, right PartyMemberRef) bool {
	return left.PlayerID == right.PlayerID && left.NpcID == right.NpcID && left.Generation == right.Generation
}

func laterTime(left, right time.Time) time.Time {
	if right.After(left) {
		return right
	}
	return left
}

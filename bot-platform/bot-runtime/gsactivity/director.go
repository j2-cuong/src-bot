package gsactivity

import (
	"sync"
	"time"
)

// TickInput contains normalized observations. TimeKnown must come from an
// authoritative server clock; setting it false never releases an owned run.
type TickInput struct {
	Now          time.Time
	TimeKnown    bool
	Windows      []Window
	ReserveReady bool
	// SkipWindow excludes one occurrence for this role without affecting the
	// shared calendar. The caller latches it during the drain window, with
	// ReserveAt as the final fail-closed deadline for unknown observations.
	SkipOccurrenceID          string
	SkipScheduleRevision      uint64
	Evidence                  *Evidence
	AcceptUnscheduledEvidence bool
}

type Decision struct {
	Changed          bool
	EvidenceAccepted bool
	Reason           string
}

// Director is a shadow control plane. It emits only State and never sends a
// packet, acquires a lease, or mutates gameplay state.
type Director struct {
	mu    sync.RWMutex
	state State
}

func NewDirector() *Director {
	return &Director{state: IdleState()}
}

func (director *Director) Snapshot() State {
	if director == nil {
		return IdleState()
	}
	director.mu.RLock()
	defer director.mu.RUnlock()
	return director.state
}

func (director *Director) Tick(input TickInput) (State, Decision) {
	if director == nil {
		return IdleState(), Decision{Reason: "director_nil"}
	}
	director.mu.Lock()
	defer director.mu.Unlock()
	next, decision := Advance(director.state, input)
	if decision.Changed {
		next.Revision = director.state.Revision + 1
		next.UpdatedAt = input.Now
		director.state = next
	}
	return director.state, decision
}

// Advance is the pure reducer used by Director. Schedule time selects only a
// candidate occurrence and never claims that this role participates. Any
// non-normal role gate requires exact authoritative Evidence.
func Advance(current State, input TickInput) (State, Decision) {
	current = normalizeState(current)
	next := current
	decision := Decision{}
	next.TimeKnown = input.TimeKnown

	if input.Evidence != nil {
		var accepted bool
		var reason string
		next, accepted, reason = applyEvidence(next, *input.Evidence, input.AcceptUnscheduledEvidence)
		decision.EvidenceAccepted = accepted
		if accepted {
			decision.Reason = reason
		} else if reason != "" {
			decision.Reason = reason
		}
	}
	if decision.EvidenceAccepted {
		switch input.Evidence.Kind {
		case EvidenceServerWindowOpen, EvidenceServerWindowClosed, EvidenceRoleReleased:
			return finishAdvance(current, next, decision)
		}
	}

	// Exact role ownership is never released or rewritten by schedule/clock.
	if next.HasBinding {
		if next.Phase == PhasePreEventDrain && next.HasCandidate && input.TimeKnown &&
			!input.Now.Before(next.Candidate.ReserveAt) && input.ReserveReady {
			next.Phase = PhaseReserved
			next.Gate = GateForPhase(next.Phase)
			next.Reason = "role_reserved_after_safe_drain"
			decision.Reason = next.Reason
		}
		return finishAdvance(current, next, decision)
	}
	if !input.TimeKnown || input.Now.IsZero() {
		return finishAdvance(current, next, decision)
	}

	window, found := SelectWindow(input.Windows, input.Now)
	if found && input.SkipOccurrenceID == window.OccurrenceID &&
		input.SkipScheduleRevision == window.ScheduleRevision {
		if next.HasCandidate && sameWindow(next.Candidate, window) {
			lastWindowRevision := next.LastWindowRevision
			lastRoleRevision := next.LastRoleRevision
			next = IdleState()
			next.TimeKnown = true
			next.LastWindowRevision = lastWindowRevision
			next.LastRoleRevision = lastRoleRevision
			next.Reason = "candidate_skipped_not_ready"
			decision.Reason = next.Reason
		}
		return finishAdvance(current, next, decision)
	}
	if !found {
		if next.HasCandidate {
			lastWindowRevision := next.LastWindowRevision
			lastRoleRevision := next.LastRoleRevision
			next = IdleState()
			next.TimeKnown = true
			next.LastWindowRevision = lastWindowRevision
			next.LastRoleRevision = lastRoleRevision
			next.Reason = "candidate_expired_without_admission"
			decision.Reason = next.Reason
		}
		return finishAdvance(current, next, decision)
	}
	if next.HasCandidate && sameWindow(next.Candidate, window) {
		return finishAdvance(current, next, decision)
	}
	// A configured occurrence is only a server-calendar candidate. It is not
	// role participation: every bot may see the same schedule, while only a
	// roster/admission observer can assign this role. Keep the local gate
	// NORMAL until exact authoritative evidence arrives, otherwise an event
	// window would incorrectly park unselected roles.
	next.Activity = window.Activity
	next.Phase = PhaseIdle
	next.Gate = GateNormal
	next.Candidate = window
	next.HasCandidate = true
	next.ServerWindowOpen = false
	// Evidence revisions are scoped to the selected occurrence. Exact
	// occurrence/run matching still fences delayed packets from the old one.
	next.LastWindowRevision = 0
	next.LastRoleRevision = 0
	next.Reason = "schedule_candidate_selected"
	decision.Reason = next.Reason
	return finishAdvance(current, next, decision)
}

func sameWindow(left, right Window) bool {
	return left.Activity == right.Activity && left.OccurrenceID == right.OccurrenceID &&
		left.ScheduleRevision == right.ScheduleRevision && left.Origin == right.Origin &&
		left.DrainAt.Equal(right.DrainAt) && left.ReserveAt.Equal(right.ReserveAt) &&
		left.AdmissionUntil.Equal(right.AdmissionUntil) && left.EndAt.Equal(right.EndAt) &&
		left.Priority == right.Priority && left.Regroup == right.Regroup
}

func applyEvidence(state State, evidence Evidence, acceptUnscheduled bool) (State, bool, string) {
	if err := evidence.Validate(); err != nil {
		return state, false, "evidence_invalid"
	}

	switch evidence.Kind {
	case EvidenceServerWindowOpen, EvidenceServerWindowClosed:
		if evidence.Revision <= state.LastWindowRevision {
			return state, false, "window_evidence_stale_revision"
		}
		matchesSelectedWindow := state.HasCandidate && state.Candidate.Activity == evidence.Activity &&
			state.Candidate.OccurrenceID == evidence.OccurrenceID
		matchesOwnedRun := state.HasBinding && !evidence.Binding.Empty() && state.Binding.Matches(evidence.Binding)
		if state.HasBinding && !matchesOwnedRun {
			return state, false, "server_window_binding_mismatch"
		}
		if !state.HasBinding && state.HasCandidate && !matchesSelectedWindow {
			return state, false, "server_window_not_selected"
		}
		if !state.HasBinding && !state.HasCandidate {
			return state, false, "server_window_not_selected"
		}
		state.ServerWindowOpen = evidence.Kind == EvidenceServerWindowOpen
		state.LastWindowRevision = evidence.Revision
		if state.ServerWindowOpen {
			state.Reason = "server_window_open_observed"
		} else {
			state.Reason = "server_window_closed_observed"
		}
		return state, true, state.Reason
	}
	if evidence.Revision <= state.LastRoleRevision {
		return state, false, "role_evidence_stale_revision"
	}

	if state.HasBinding {
		if !state.Binding.Matches(evidence.Binding) {
			return state, false, "evidence_binding_mismatch"
		}
	} else if state.HasCandidate {
		if state.Candidate.Activity != evidence.Binding.Activity || state.Candidate.OccurrenceID != evidence.Binding.OccurrenceID {
			return state, false, "evidence_candidate_mismatch"
		}
	} else if !acceptUnscheduled {
		return state, false, "unscheduled_evidence_disabled"
	}

	if !evidenceTransitionAllowed(state.Phase, evidence.Kind, state.HasBinding) {
		return state, false, "evidence_phase_regression"
	}
	if evidence.Kind == EvidenceRoleReleased {
		released := IdleState()
		released.TimeKnown = state.TimeKnown
		released.LastWindowRevision = state.LastWindowRevision
		released.LastRoleRevision = evidence.Revision
		released.Reason = "authoritative_role_released"
		return released, true, released.Reason
	}
	if evidence.Kind == EvidenceRoleSelected {
		if state.HasCandidate && (state.Candidate.Activity != evidence.Binding.Activity ||
			state.Candidate.OccurrenceID != evidence.Binding.OccurrenceID) {
			return state, false, "role_selection_without_candidate"
		}
		state.Activity = evidence.Binding.Activity
		state.Binding = evidence.Binding
		state.HasBinding = true
		state.BindingRevision = evidence.Revision
		state.LastRoleRevision = evidence.Revision
		state.Phase = PhasePreEventDrain
		state.Gate = GateForPhase(state.Phase)
		state.Reason = "authoritative_role_selected"
		return state, true, state.Reason
	}

	wasBound := state.HasBinding
	state.Activity = evidence.Binding.Activity
	state.Binding = evidence.Binding
	state.HasBinding = true
	if !wasBound {
		state.BindingRevision = evidence.Revision
	}
	state.LastRoleRevision = evidence.Revision
	switch evidence.Kind {
	case EvidenceAdmissionStarted:
		state.Phase = PhaseAdmission
		state.ServerWindowOpen = true
		state.Reason = "authoritative_admission_started"
	case EvidenceRoleActive:
		state.Phase = PhaseActive
		state.ServerWindowOpen = true
		state.Reason = "authoritative_role_active"
	case EvidenceRoleClosing:
		state.Phase = PhaseClosing
		state.Reason = "authoritative_role_closing"
	case EvidenceRoleSettled:
		state.Phase = PhaseSettle
		state.ServerWindowOpen = false
		state.Reason = "authoritative_role_settled"
	}
	state.Gate = GateForPhase(state.Phase)
	return state, true, state.Reason
}

func evidenceTransitionAllowed(phase Phase, kind EvidenceKind, hasBinding bool) bool {
	switch kind {
	case EvidenceRoleSelected:
		return !hasBinding && phase == PhaseIdle
	case EvidenceAdmissionStarted:
		return (!hasBinding && phase == PhaseIdle) || (hasBinding &&
			(phase == PhasePreEventDrain || phase == PhaseReserved || phase == PhaseAdmission))
	case EvidenceRoleActive:
		return !hasBinding || phase == PhasePreEventDrain || phase == PhaseReserved ||
			phase == PhaseAdmission || phase == PhaseActive
	case EvidenceRoleClosing:
		return !hasBinding || phase == PhasePreEventDrain || phase == PhaseReserved ||
			phase == PhaseAdmission || phase == PhaseActive || phase == PhaseClosing
	case EvidenceRoleSettled:
		return !hasBinding || phase == PhasePreEventDrain || phase == PhaseReserved ||
			phase == PhaseAdmission || phase == PhaseActive || phase == PhaseClosing || phase == PhaseSettle
	case EvidenceRoleReleased:
		return hasBinding
	default:
		return false
	}
}

func finishAdvance(current, next State, decision Decision) (State, Decision) {
	next = normalizeState(next)
	decision.Changed = !stateEquivalent(current, next)
	return next, decision
}

func normalizeState(state State) State {
	if state.Phase == "" {
		state.Phase = PhaseIdle
	}
	if state.Activity == "" {
		state.Activity = ActivityNone
	}
	state.Gate = GateForPhase(state.Phase)
	return state
}

func stateEquivalent(left, right State) bool {
	left.Revision = 0
	right.Revision = 0
	left.UpdatedAt = time.Time{}
	right.UpdatedAt = time.Time{}
	return left == right
}

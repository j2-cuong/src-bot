// Package gsactivity provides a side-effect-free activity control plane.
package gsactivity

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type ActivityID string

const (
	ActivityNone        ActivityID = "NONE"
	ActivityWorldBoss   ActivityID = "WORLD_BOSS"
	ActivityWorldBoss55 ActivityID = "WORLD_BOSS_55"
	ActivityWorldBoss75 ActivityID = "WORLD_BOSS_75"
	ActivityWorldBoss95 ActivityID = "WORLD_BOSS_95"
	ActivityTongKim     ActivityID = "TONG_KIM"
	ActivityQin         ActivityID = "QIN"
	ActivityBachHoDuong ActivityID = "BHD"
	ActivityTerritory   ActivityID = "TERRITORY"
	ActivitySiege       ActivityID = "SIEGE"
)

func (activity ActivityID) Valid() bool {
	switch activity {
	case ActivityWorldBoss, ActivityWorldBoss55, ActivityWorldBoss75, ActivityWorldBoss95,
		ActivityTongKim, ActivityQin, ActivityBachHoDuong, ActivityTerritory, ActivitySiege:
		return true
	default:
		return false
	}
}

type Phase string

const (
	PhaseIdle          Phase = "IDLE"
	PhasePreEventDrain Phase = "PRE_EVENT_DRAIN"
	PhaseReserved      Phase = "EVENT_RESERVED"
	PhaseAdmission     Phase = "EVENT_ADMISSION"
	PhaseActive        Phase = "EVENT_ACTIVE"
	PhaseClosing       Phase = "EVENT_CLOSING"
	PhaseSettle        Phase = "POST_EVENT_SETTLE"
)

type Gate string

const (
	GateNormal          Gate = "NORMAL"
	GatePreEventDrain   Gate = "PRE_EVENT_DRAIN"
	GateEventReserved   Gate = "EVENT_RESERVED"
	GateEventAdmission  Gate = "EVENT_ADMISSION"
	GateEventActive     Gate = "EVENT_ACTIVE"
	GateEventClosing    Gate = "EVENT_CLOSING"
	GatePostEventSettle Gate = "POST_EVENT_SETTLE"
)

func GateForPhase(phase Phase) Gate {
	switch phase {
	case PhasePreEventDrain:
		return GatePreEventDrain
	case PhaseReserved:
		return GateEventReserved
	case PhaseAdmission:
		return GateEventAdmission
	case PhaseActive:
		return GateEventActive
	case PhaseClosing:
		return GateEventClosing
	case PhaseSettle:
		return GatePostEventSettle
	default:
		return GateNormal
	}
}

func (gate Gate) AllowsMaintenance() bool { return gate == GateNormal }

func (gate Gate) OwnsActivity() bool {
	return gate == GateEventReserved || gate == GateEventAdmission || gate == GateEventActive ||
		gate == GateEventClosing || gate == GatePostEventSettle
}

type WindowOrigin string

const (
	WindowConfigured WindowOrigin = "CONFIGURED"
	WindowManual     WindowOrigin = "SERVER_MANUAL"
)

// Window is a normalized occurrence supplied by configuration or an external
// authoritative observer. It is environment-neutral and contains no parser or
// host-clock fallback.
type Window struct {
	Activity         ActivityID
	OccurrenceID     string
	DrainAt          time.Time
	ReserveAt        time.Time
	AdmissionUntil   time.Time
	EndAt            time.Time
	Priority         int
	ScheduleRevision uint64
	Origin           WindowOrigin
	// Regroup là ngân sách rời việc cũ, về thôn và gom đội trước khi báo danh.
	// Xem TransitionSpec.Regroup.
	Regroup time.Duration
}

// SignupLeaveBy là mốc MUỘN NHẤT phải rời hoạt động đang làm dở để còn kịp gom
// quân và bấm báo danh cho mốc này. Bằng hạn báo danh trừ ngân sách gom quân.
func (window Window) SignupLeaveBy() time.Time {
	deadline := window.AdmissionDeadline()
	if deadline.IsZero() {
		return time.Time{}
	}
	return deadline.Add(-window.Regroup)
}

func (window Window) Validate() error {
	if !window.Activity.Valid() {
		return errors.New("gsactivity: window activity is missing")
	}
	if strings.TrimSpace(window.OccurrenceID) == "" {
		return errors.New("gsactivity: window occurrence id is missing")
	}
	if window.DrainAt.IsZero() || window.ReserveAt.IsZero() || window.EndAt.IsZero() {
		return errors.New("gsactivity: window timestamps are incomplete")
	}
	if window.ReserveAt.Before(window.DrainAt) {
		return errors.New("gsactivity: reserve time precedes drain time")
	}
	if !window.AdmissionUntil.IsZero() && window.AdmissionUntil.Before(window.ReserveAt) {
		return errors.New("gsactivity: admission deadline precedes reserve time")
	}
	if !window.EndAt.After(window.ReserveAt) {
		return errors.New("gsactivity: window end must follow reserve time")
	}
	if !window.AdmissionUntil.IsZero() && window.AdmissionUntil.After(window.EndAt) {
		return errors.New("gsactivity: admission deadline exceeds window end")
	}
	if window.Origin == "" {
		window.Origin = WindowConfigured
	}
	return nil
}

func (window Window) Contains(now time.Time) bool {
	return !now.IsZero() && !now.Before(window.DrainAt) && now.Before(window.EndAt)
}

func (window Window) AdmissionDeadline() time.Time {
	if !window.AdmissionUntil.IsZero() {
		return window.AdmissionUntil
	}
	return window.ReserveAt
}

// RunBinding exists only after authoritative role selection/admission evidence.
// A configured window is a candidate, never a run binding.
type RunBinding struct {
	Activity     ActivityID
	OccurrenceID string
	RunID        string
	Epoch        uint64
}

func (binding RunBinding) Validate() error {
	if !binding.Activity.Valid() {
		return errors.New("gsactivity: binding activity is missing")
	}
	if strings.TrimSpace(binding.OccurrenceID) == "" || strings.TrimSpace(binding.RunID) == "" || binding.Epoch == 0 {
		return errors.New("gsactivity: binding occurrence, run id, and epoch are required")
	}
	return nil
}

func (binding RunBinding) Matches(other RunBinding) bool {
	return binding.Activity == other.Activity && binding.OccurrenceID == other.OccurrenceID &&
		binding.RunID == other.RunID && binding.Epoch == other.Epoch
}

func (binding RunBinding) Empty() bool {
	return binding.Activity == "" && binding.OccurrenceID == "" && binding.RunID == "" && binding.Epoch == 0
}

type EvidenceKind string

const (
	EvidenceServerWindowOpen   EvidenceKind = "SERVER_WINDOW_OPEN"
	EvidenceServerWindowClosed EvidenceKind = "SERVER_WINDOW_CLOSED"
	EvidenceRoleSelected       EvidenceKind = "ROLE_SELECTED"
	EvidenceAdmissionStarted   EvidenceKind = "ADMISSION_STARTED"
	EvidenceRoleActive         EvidenceKind = "ROLE_ACTIVE"
	EvidenceRoleClosing        EvidenceKind = "ROLE_CLOSING"
	EvidenceRoleSettled        EvidenceKind = "ROLE_SETTLED"
	EvidenceRoleReleased       EvidenceKind = "ROLE_RELEASED"
)

// Evidence is produced by roster, packet/dialog, map, and mission observers
// outside this package. Role selection, admission, and later evidence must
// carry an exact run binding.
type Evidence struct {
	Kind         EvidenceKind
	Activity     ActivityID
	OccurrenceID string
	Binding      RunBinding
	Revision     uint64
	ObservedAt   time.Time
}

func (evidence Evidence) Validate() error {
	if evidence.Revision == 0 || evidence.ObservedAt.IsZero() {
		return errors.New("gsactivity: evidence revision and observation time are required")
	}
	if !evidence.Activity.Valid() {
		return errors.New("gsactivity: evidence activity is missing")
	}
	switch evidence.Kind {
	case EvidenceServerWindowOpen, EvidenceServerWindowClosed:
		if evidence.Binding.Empty() {
			if strings.TrimSpace(evidence.OccurrenceID) == "" {
				return errors.New("gsactivity: server-window evidence occurrence is missing")
			}
			return nil
		}
		if err := evidence.Binding.Validate(); err != nil {
			return err
		}
		if evidence.Binding.Activity != evidence.Activity {
			return errors.New("gsactivity: evidence activity and binding activity differ")
		}
		if evidence.OccurrenceID != "" && evidence.Binding.OccurrenceID != evidence.OccurrenceID {
			return errors.New("gsactivity: evidence occurrence and binding occurrence differ")
		}
		return nil
	case EvidenceRoleSelected, EvidenceAdmissionStarted, EvidenceRoleActive,
		EvidenceRoleClosing, EvidenceRoleSettled, EvidenceRoleReleased:
		if err := evidence.Binding.Validate(); err != nil {
			return err
		}
		if evidence.Binding.Activity != evidence.Activity {
			return errors.New("gsactivity: evidence activity and binding activity differ")
		}
		if evidence.OccurrenceID != "" && evidence.Binding.OccurrenceID != evidence.OccurrenceID {
			return errors.New("gsactivity: evidence occurrence and binding occurrence differ")
		}
		return nil
	default:
		return fmt.Errorf("gsactivity: unknown evidence kind %q", evidence.Kind)
	}
}

// State is role-local. Shared coordinators may publish candidate windows, but
// one role's death or admission never mutates another role through this type.
type State struct {
	Activity           ActivityID
	Phase              Phase
	Gate               Gate
	Candidate          Window
	HasCandidate       bool
	Binding            RunBinding
	HasBinding         bool
	BindingRevision    uint64
	ServerWindowOpen   bool
	TimeKnown          bool
	Revision           uint64
	LastWindowRevision uint64
	LastRoleRevision   uint64
	UpdatedAt          time.Time
	Reason             string
}

func IdleState() State {
	return State{Activity: ActivityNone, Phase: PhaseIdle, Gate: GateNormal}
}

func (state State) ExactBinding(binding RunBinding) bool {
	return state.HasBinding && state.Binding.Matches(binding)
}

func (state State) Valid() error {
	if state.Phase == "" {
		return errors.New("gsactivity: phase is missing")
	}
	if state.Gate != GateForPhase(state.Phase) {
		return fmt.Errorf("gsactivity: gate %q does not match phase %q", state.Gate, state.Phase)
	}
	if state.HasCandidate {
		if err := state.Candidate.Validate(); err != nil {
			return err
		}
		if state.Activity != state.Candidate.Activity {
			return errors.New("gsactivity: state and candidate activities differ")
		}
	}
	if state.HasBinding {
		if err := state.Binding.Validate(); err != nil {
			return err
		}
		if state.BindingRevision == 0 {
			return errors.New("gsactivity: binding revision is missing")
		}
		if state.Activity != state.Binding.Activity {
			return errors.New("gsactivity: state and binding activities differ")
		}
	} else if state.BindingRevision != 0 {
		return errors.New("gsactivity: unowned state has a binding revision")
	}
	if !state.HasCandidate && !state.HasBinding && state.Activity != ActivityNone {
		return errors.New("gsactivity: unowned state must use ActivityNone")
	}
	return nil
}

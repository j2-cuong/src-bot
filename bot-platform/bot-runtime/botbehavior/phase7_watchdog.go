package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

const (
	phase7PreDrainFallback    = 10 * time.Minute
	phase7PreDrainGrace       = 5 * time.Minute
	phase7ReservedTimeout     = 15 * time.Minute
	phase7RunFallback         = 4 * time.Hour
	phase7RunEndGrace         = 10 * time.Minute
	phase7ClosingTimeout      = 15 * time.Minute
	phase7SettleTimeout       = 10 * time.Minute
	phase7UnknownPhaseTimeout = 30 * time.Minute
)

// watchPhase7Binding never fabricates a release transition. If authoritative
// role progress disappears, reconnecting rebuilds every observer from fresh
// server snapshots instead of leaving normal work parked forever.
func (b *Bot) watchPhase7Binding(state gsactivity.State, localNow time.Time) {
	if b == nil || localNow.IsZero() {
		return
	}
	if !state.HasBinding {
		b.clearPhase7BindingWatch()
		return
	}

	progressed := !b.phase7WatchBinding.Matches(state.Binding) ||
		b.phase7WatchPhase != state.Phase ||
		b.phase7WatchRevision != state.LastRoleRevision
	if progressed || b.phase7WatchStarted.IsZero() {
		b.phase7WatchBinding = state.Binding
		b.phase7WatchPhase = state.Phase
		b.phase7WatchRevision = state.LastRoleRevision
		b.phase7WatchStarted = localNow
		b.phase7WatchDeadline = b.phase7BindingDeadline(state, localNow)
		return
	}
	if b.phase7WatchDeadline.IsZero() || localNow.Before(b.phase7WatchDeadline) || b.sessionRecoveryReason != "" {
		return
	}

	b.sessionRecoveryReason = "phase7_binding_watchdog:" + string(state.Activity) + ":" + string(state.Phase)
	if b.log != nil {
		b.log.Error("PHASE7_BINDING_WATCHDOG",
			"activity", state.Activity,
			"phase", state.Phase,
			"run_id", state.Binding.RunID,
			"epoch", state.Binding.Epoch,
			"role_revision", state.LastRoleRevision,
			"stalled_seconds", int(localNow.Sub(b.phase7WatchStarted).Seconds()),
			"action", "session_reconnect")
	}
}

func (b *Bot) phase7BindingDeadline(state gsactivity.State, localNow time.Time) time.Time {
	switch state.Phase {
	case gsactivity.PhasePreEventDrain:
		if state.HasCandidate {
			if deadline := b.phase7LocalDeadline(state.Candidate.ReserveAt, localNow, phase7PreDrainGrace); !deadline.IsZero() {
				return deadline
			}
			if span := state.Candidate.ReserveAt.Sub(state.Candidate.DrainAt); span >= 0 {
				return localNow.Add(span).Add(phase7PreDrainGrace)
			}
		}
		return localNow.Add(phase7PreDrainFallback)
	case gsactivity.PhaseReserved:
		return localNow.Add(phase7ReservedTimeout)
	case gsactivity.PhaseAdmission, gsactivity.PhaseActive:
		if state.HasCandidate {
			if deadline := b.phase7LocalDeadline(state.Candidate.EndAt, localNow, phase7RunEndGrace); !deadline.IsZero() {
				return deadline
			}
			if span := state.Candidate.EndAt.Sub(state.Candidate.DrainAt); span > 0 {
				return localNow.Add(span).Add(phase7RunEndGrace)
			}
		}
		return localNow.Add(phase7RunFallback)
	case gsactivity.PhaseClosing:
		return localNow.Add(phase7ClosingTimeout)
	case gsactivity.PhaseSettle:
		return localNow.Add(phase7SettleTimeout)
	default:
		return localNow.Add(phase7UnknownPhaseTimeout)
	}
}

func (b *Bot) phase7LocalDeadline(serverDeadline, localNow time.Time, grace time.Duration) time.Time {
	if b == nil || b.serverClock == nil || serverDeadline.IsZero() {
		return time.Time{}
	}
	clock := b.serverClock.Snapshot(localNow)
	if !clock.Known {
		return time.Time{}
	}
	remaining := serverDeadline.Sub(clock.ServerTime)
	if remaining < 0 {
		remaining = 0
	}
	return localNow.Add(remaining).Add(grace)
}

func (b *Bot) clearPhase7BindingWatch() {
	b.phase7WatchBinding = gsactivity.RunBinding{}
	b.phase7WatchPhase = ""
	b.phase7WatchRevision = 0
	b.phase7WatchStarted = time.Time{}
	b.phase7WatchDeadline = time.Time{}
}

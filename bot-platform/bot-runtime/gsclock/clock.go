package gsclock

import (
	"sync"
	"time"
)

const DefaultStaleAfter = 15 * time.Minute

// Snapshot is a projected view of the latest authoritative server sample.
// ServerTime may still be populated when Known is false so observability can
// report the stale projection without authorizing schedule decisions.
type Snapshot struct {
	ServerTime            time.Time
	Known                 bool
	Stale                 bool
	Unstable              bool
	Revision              uint64
	DiscontinuityRevision uint64
	SampledAt             time.Time
	Age                   time.Duration
	Correction            time.Duration
}

// Clock projects GameServer local time between authoritative samples. It does
// not poll, schedule activities, or fall back to the host wall clock.
type Clock struct {
	mu sync.RWMutex

	staleAfter            time.Duration
	serverAt              time.Time
	sampledAt             time.Time
	revision              uint64
	discontinuityRevision uint64
	correction            time.Duration
	unstable              bool
}

func New(staleAfter time.Duration) *Clock {
	if staleAfter <= 0 {
		staleAfter = DefaultStaleAfter
	}
	return &Clock{staleAfter: staleAfter}
}

// Observe accepts a validated server timestamp. Samples older than the latest
// observation are ignored so delayed packets cannot move the clock baseline
// backwards. discontinuityAt controls only the diagnostic revision; callers
// remain responsible for policy such as parking new admissions.
func (clock *Clock) Observe(serverTime, observedAt time.Time, discontinuityAt time.Duration) (Snapshot, bool) {
	if clock == nil || serverTime.IsZero() || observedAt.IsZero() {
		return Snapshot{}, false
	}
	if discontinuityAt < 0 {
		discontinuityAt = -discontinuityAt
	}
	clock.mu.Lock()
	defer clock.mu.Unlock()
	if !clock.sampledAt.IsZero() && observedAt.Before(clock.sampledAt) {
		return clock.snapshotLocked(observedAt), false
	}
	correction := time.Duration(0)
	if !clock.sampledAt.IsZero() {
		projected := clock.serverAt.Add(observedAt.Sub(clock.sampledAt))
		correction = serverTime.Sub(projected)
	}
	discontinuous := !clock.sampledAt.IsZero() && discontinuityAt > 0 &&
		absDuration(correction) >= discontinuityAt
	clock.serverAt = serverTime
	clock.sampledAt = observedAt
	clock.correction = correction
	clock.revision++
	if discontinuous {
		clock.discontinuityRevision++
		clock.unstable = true
	} else {
		// One subsequent authoritative sample with a bounded correction is
		// required before schedule/admission decisions may resume.
		clock.unstable = false
	}
	return clock.snapshotLocked(observedAt), true
}

// ObserveResponse parses and applies one s2c_daytime_res packet.
func (clock *Clock) ObserveResponse(payload []byte, observedAt time.Time, location *time.Location, discontinuityAt time.Duration) (Snapshot, RawDayTime, bool, error) {
	serverTime, raw, err := ParseResponse(payload, location)
	if err != nil {
		return clock.Snapshot(observedAt), raw, false, err
	}
	snapshot, accepted := clock.Observe(serverTime, observedAt, discontinuityAt)
	return snapshot, raw, accepted, nil
}

func (clock *Clock) Snapshot(now time.Time) Snapshot {
	if clock == nil {
		return Snapshot{}
	}
	clock.mu.RLock()
	defer clock.mu.RUnlock()
	return clock.snapshotLocked(now)
}

func (clock *Clock) snapshotLocked(now time.Time) Snapshot {
	if clock.sampledAt.IsZero() || clock.serverAt.IsZero() {
		return Snapshot{}
	}
	age := now.Sub(clock.sampledAt)
	if now.IsZero() || age < 0 {
		age = 0
	}
	stale := age > clock.staleAfter
	return Snapshot{
		ServerTime:            clock.serverAt.Add(age),
		Known:                 !stale && !clock.unstable,
		Stale:                 stale,
		Unstable:              clock.unstable,
		Revision:              clock.revision,
		DiscontinuityRevision: clock.discontinuityRevision,
		SampledAt:             clock.sampledAt,
		Age:                   age,
		Correction:            clock.correction,
	}
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

// Package gsrepute decodes and reduces the GameServer reputation stream.
package gsrepute

import (
	"fmt"
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolS2C uint8 = 201 // s2c_playerrepute_extend

	SubSyncData uint8 = 1 // emKREPUTE_SYNC_DATA
	SubLevelLow uint8 = 2 // emKREPUTE_LEVELLOW
)

// Key is the exact (camp, class) identity used by KPlayerRepute.
type Key struct {
	Camp  uint8
	Class uint8
}

// State is the latest authoritative value for one reputation class.
type State struct {
	Key
	Level    uint8
	Value    int32
	Week     int32
	Known    bool
	InitSync bool
	Revision uint64
}

// Event describes one accepted protocol-201 update.
type Event struct {
	Subprotocol uint8
	State       State
}

// Tracker keeps only the latest value per exact reputation key. Raw payloads
// are discarded after decode so 300 sessions do not retain duplicate buffers.
type Tracker struct {
	mu       sync.RWMutex
	values   map[Key]State
	revision uint64
}

func NewTracker() *Tracker {
	return &Tracker{values: make(map[Key]State, 16)}
}

// Apply accepts protocol 201 and returns whether the packet belonged to this
// reducer. A malformed reputation packet is handled with a non-nil error.
func (tracker *Tracker) Apply(packet gsprotocol.Packet) (Event, bool, error) {
	if packet.Protocol != ProtocolS2C {
		return Event{}, false, nil
	}
	event, err := Parse(packet.Payload)
	if err != nil {
		return Event{}, true, err
	}
	if event.Subprotocol != SubSyncData {
		return event, true, nil
	}

	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	previous, exists := tracker.values[event.State.Key]
	if exists && previous.Level == event.State.Level && previous.Value == event.State.Value &&
		previous.Week == event.State.Week && previous.InitSync == event.State.InitSync {
		event.State = previous
		return event, true, nil
	}
	tracker.revision++
	event.State.Known = true
	event.State.Revision = tracker.revision
	tracker.values[event.State.Key] = event.State
	return event, true, nil
}

// Get returns one exact reputation class without copying the complete map.
func (tracker *Tracker) Get(camp, class uint8) (State, bool) {
	if tracker == nil {
		return State{}, false
	}
	tracker.mu.RLock()
	defer tracker.mu.RUnlock()
	state, ok := tracker.values[Key{Camp: camp, Class: class}]
	return state, ok && state.Known
}

func (tracker *Tracker) Revision() uint64 {
	if tracker == nil {
		return 0
	}
	tracker.mu.RLock()
	defer tracker.mu.RUnlock()
	return tracker.revision
}

// Parse follows the packed KREPUTE_* structures from old_src/kprotocol.h.
func Parse(payload []byte) (Event, error) {
	if len(payload) < 4 {
		return Event{}, fmt.Errorf("gsrepute: truncated family header: %d bytes", len(payload))
	}
	if payload[0] != ProtocolS2C {
		return Event{}, fmt.Errorf("gsrepute: protocol=%d, want %d", payload[0], ProtocolS2C)
	}
	declared := int(gsprotocol.U16(payload, 1)) + 1
	if declared != len(payload) {
		return Event{}, fmt.Errorf("gsrepute: declared=%d actual=%d", declared, len(payload))
	}
	sub := gsprotocol.U8(payload, 3)
	switch sub {
	case SubSyncData:
		// protocol + size + sub + init/camp/class/level + value/week
		if len(payload) != 16 {
			return Event{}, fmt.Errorf("gsrepute: sync size=%d, want 16", len(payload))
		}
		camp := gsprotocol.U8(payload, 5)
		class := gsprotocol.U8(payload, 6)
		level := gsprotocol.U8(payload, 7)
		if camp == 0 || class == 0 || level == 0 {
			return Event{}, fmt.Errorf("gsrepute: invalid identity camp=%d class=%d level=%d", camp, class, level)
		}
		return Event{Subprotocol: sub, State: State{
			Key: Key{Camp: camp, Class: class}, Level: level,
			Value: gsprotocol.I32(payload, 8), Week: gsprotocol.I32(payload, 12),
			InitSync: gsprotocol.U8(payload, 4) != 0,
		}}, nil
	case SubLevelLow:
		if len(payload) != 7 {
			return Event{}, fmt.Errorf("gsrepute: level-low size=%d, want 7", len(payload))
		}
		camp := gsprotocol.U8(payload, 4)
		class := gsprotocol.U8(payload, 5)
		level := gsprotocol.U8(payload, 6)
		if camp == 0 || class == 0 || level == 0 {
			return Event{}, fmt.Errorf("gsrepute: invalid level-low identity camp=%d class=%d level=%d", camp, class, level)
		}
		return Event{Subprotocol: sub, State: State{
			Key: Key{Camp: camp, Class: class}, Level: level,
		}}, nil
	default:
		return Event{}, fmt.Errorf("gsrepute: unsupported subprotocol %d", sub)
	}
}

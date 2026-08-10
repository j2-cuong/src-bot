// Package gstask tracks server-owned task values used as persistent character state.
package gstask

import (
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolSyncTaskValue     uint8 = 163
	ProtocolSyncAllTaskValues uint8 = 178

	// BindCoinTaskID is MAKELONG(1, 2025), the task value backing bound coin.
	BindCoinTaskID uint32 = 0x07e90001
	// BindMoneyTaskID is MAKELONG(1, 2033), the task value backing bound silver.
	BindMoneyTaskID         uint32 = 0x07f10001
	maxTaskValues                  = 80
	allTaskValuesPacketSize        = 1 + maxTaskValues*8
)

// State contains task values with dedicated meaning to the bot runtime.
type State struct {
	BindMoney    int32
	HasBindMoney bool
}

// Tracker stores the latest value for every task id observed from the server.
type Tracker struct {
	mu     sync.RWMutex
	values map[uint32]int32
	state  State
}

func NewTracker() *Tracker {
	return &Tracker{values: make(map[uint32]int32)}
}

// Apply handles PLAYER_TASKVALUE_SYNC and PLAYER_ALL_TASKVALUE_SYNC.
func (t *Tracker) Apply(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case ProtocolSyncTaskValue:
		return t.applyOne(packet.Payload)
	case ProtocolSyncAllTaskValues:
		return t.applyAll(packet.Payload)
	default:
		return false
	}
}

func (t *Tracker) applyOne(payload []byte) bool {
	if len(payload) < 9 {
		return false
	}
	id := gsprotocol.U32(payload, 1)
	if id == 0 {
		return false
	}
	t.set(id, gsprotocol.I32(payload, 5))
	return true
}

func (t *Tracker) applyAll(payload []byte) bool {
	if len(payload) < allTaskValuesPacketSize {
		return false
	}
	for index := 0; index < maxTaskValues; index++ {
		offset := 1 + index*8
		if offset+8 > len(payload) {
			break
		}
		id := gsprotocol.U32(payload, offset)
		if id == 0 {
			break
		}
		t.set(id, gsprotocol.I32(payload, offset+4))
	}
	return true
}

func (t *Tracker) set(id uint32, value int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.values[id] = value
	if id == BindMoneyTaskID {
		t.state.BindMoney = value
		t.state.HasBindMoney = true
	}
}

// Value returns the latest value for a task id.
func (t *Tracker) Value(id uint32) (int32, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	value, ok := t.values[id]
	return value, ok
}

// State returns a snapshot of task values with dedicated runtime meaning.
func (t *Tracker) State() State {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state
}

// Snapshot returns a copy of all task values observed so far.
func (t *Tracker) Snapshot() map[uint32]int32 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	result := make(map[uint32]int32, len(t.values))
	for id, value := range t.values {
		result[id] = value
	}
	return result
}

package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
)

// RuntimeContextOwner protects a business transaction across scheduler steps.
// Scheduler leases remain the short-lived authority for each packet write.
type RuntimeContextOwner string

const (
	ContextNone     RuntimeContextOwner = ""
	ContextPrestige RuntimeContextOwner = "PRESTIGE_TRANSACTION"
	ContextYoulong  RuntimeContextOwner = "YOULONG_INSTANCE"
	ContextEvent    RuntimeContextOwner = "ACTIVITY_EVENT"
	ContextForge    RuntimeContextOwner = "FORGE_TRANSACTION"
	ContextBuyback  RuntimeContextOwner = "BUYBACK_TRANSACTION"
)

type RuntimeContextToken struct {
	Owner      RuntimeContextOwner
	TaskID     TaskID
	Key        string
	Generation uint64
	Epoch      uint64
}

func (token RuntimeContextToken) Valid() bool {
	return knownRuntimeContextOwner(token.Owner) && token.TaskID != "" && token.Key != "" &&
		token.Generation != 0 && token.Epoch != 0
}

type RuntimeContextState struct {
	RuntimeContextToken
	AcquiredAt time.Time
	Phase      string
}

func (state RuntimeContextState) Held() bool { return state.RuntimeContextToken.Valid() }

type RuntimeContextReleaseProof struct {
	// TerminalObserved means the controller reconciled an authoritative terminal
	// receipt instead of merely timing out a local wait.
	TerminalObserved bool
	// OutsideInstance is mandatory for YOULONG_INSTANCE so no timeout or callback
	// can release ownership while the character is still inside the room.
	OutsideInstance bool
	Reason          string
}

// RuntimeContextGate is role-local and used only by the serialized bot event
// loop. It deliberately has no force-release API.
type RuntimeContextGate struct {
	log   *botlog.Logger
	state RuntimeContextState
	epoch uint64
}

func NewRuntimeContextGate(log *botlog.Logger) *RuntimeContextGate {
	return &RuntimeContextGate{log: log}
}

func (gate *RuntimeContextGate) Acquire(owner RuntimeContextOwner, taskID TaskID, key string,
	generation uint64, phase string, now time.Time) (RuntimeContextToken, bool) {
	if gate == nil || !knownRuntimeContextOwner(owner) || taskID == "" || key == "" || generation == 0 || now.IsZero() {
		return RuntimeContextToken{}, false
	}
	if gate.state.Held() {
		current := gate.state.RuntimeContextToken
		if current.Owner != owner || current.TaskID != taskID || current.Key != key ||
			current.Generation != generation {
			return RuntimeContextToken{}, false
		}
		if phase != "" {
			gate.state.Phase = phase
		}
		return current, true
	}

	gate.epoch++
	if gate.epoch == 0 {
		gate.epoch++
	}
	token := RuntimeContextToken{
		Owner: owner, TaskID: taskID, Key: key, Generation: generation, Epoch: gate.epoch,
	}
	gate.state = RuntimeContextState{RuntimeContextToken: token, AcquiredAt: now, Phase: phase}
	gate.logChange("acquired", RuntimeContextState{}, gate.state, "")
	return token, true
}

// Adopt restores a context only from authoritative reconnect evidence. It does
// not replace an active context or weaken generation fencing.
func (gate *RuntimeContextGate) Adopt(owner RuntimeContextOwner, taskID TaskID, key string,
	generation uint64, phase string, acquiredAt, now time.Time) (RuntimeContextToken, bool) {
	if gate == nil || gate.state.Held() || !knownRuntimeContextOwner(owner) || taskID == "" ||
		key == "" || generation == 0 || now.IsZero() {
		return RuntimeContextToken{}, false
	}
	if acquiredAt.IsZero() || acquiredAt.After(now) {
		acquiredAt = now
	}
	gate.epoch++
	if gate.epoch == 0 {
		gate.epoch++
	}
	token := RuntimeContextToken{
		Owner: owner, TaskID: taskID, Key: key, Generation: generation, Epoch: gate.epoch,
	}
	gate.state = RuntimeContextState{RuntimeContextToken: token, AcquiredAt: acquiredAt, Phase: phase}
	gate.logChange("adopted", RuntimeContextState{}, gate.state, "reconnect_authority")
	return token, true
}

// Transfer performs an explicit CAS handoff, for example prestige -> forge.
// The logical key and generation stay stable across the handoff.
func (gate *RuntimeContextGate) Transfer(token RuntimeContextToken, owner RuntimeContextOwner,
	taskID TaskID, phase string, now time.Time) (RuntimeContextToken, bool) {
	if gate == nil || !gate.matches(token) || !knownRuntimeContextOwner(owner) || taskID == "" || now.IsZero() {
		return RuntimeContextToken{}, false
	}
	old := gate.state
	gate.epoch++
	if gate.epoch == 0 {
		gate.epoch++
	}
	next := RuntimeContextToken{
		Owner: owner, TaskID: taskID, Key: token.Key, Generation: token.Generation, Epoch: gate.epoch,
	}
	gate.state = RuntimeContextState{RuntimeContextToken: next, AcquiredAt: old.AcquiredAt, Phase: phase}
	gate.logChange("transferred", old, gate.state, "")
	return next, true
}

func (gate *RuntimeContextGate) UpdatePhase(token RuntimeContextToken, phase string) bool {
	if gate == nil || phase == "" || !gate.matches(token) {
		return false
	}
	gate.state.Phase = phase
	return true
}

func (gate *RuntimeContextGate) Release(token RuntimeContextToken, proof RuntimeContextReleaseProof) bool {
	if gate == nil || !gate.matches(token) || !proof.TerminalObserved {
		return false
	}
	if token.Owner == ContextYoulong && !proof.OutsideInstance {
		return false
	}
	old := gate.state
	gate.state = RuntimeContextState{}
	gate.logChange("released", old, RuntimeContextState{}, proof.Reason)
	return true
}

func (gate *RuntimeContextGate) State() RuntimeContextState {
	if gate == nil {
		return RuntimeContextState{}
	}
	return gate.state
}

func (gate *RuntimeContextGate) OwnedBy(token RuntimeContextToken) bool {
	return gate != nil && gate.matches(token)
}

// BlocksTask parks fresh side effects from competing tasks. Reconcile and
// packet reducers continue outside the scheduler and therefore remain live.
func (gate *RuntimeContextGate) BlocksTask(taskID TaskID, group TaskGroup) bool {
	if gate == nil || !gate.state.Held() || taskID == gate.state.TaskID {
		return false
	}
	return group != TaskGroupEmergency && group != TaskGroupSnapshot
}

func (gate *RuntimeContextGate) matches(token RuntimeContextToken) bool {
	return token.Valid() && gate.state.RuntimeContextToken == token
}

func (gate *RuntimeContextGate) logChange(action string, old, current RuntimeContextState, reason string) {
	if gate.log == nil {
		return
	}
	gate.log.Event("RUNTIME_CONTEXT_CHANGE",
		"action", action,
		"old_owner", old.Owner,
		"new_owner", current.Owner,
		"task_id", current.TaskID,
		"key", current.Key,
		"generation", current.Generation,
		"epoch", current.Epoch,
		"phase", current.Phase,
		"reason", reason)
}

func knownRuntimeContextOwner(owner RuntimeContextOwner) bool {
	switch owner {
	case ContextPrestige, ContextYoulong, ContextEvent, ContextForge, ContextBuyback:
		return true
	default:
		return false
	}
}

func (state RuntimeContextState) String() string {
	if !state.Held() {
		return "NONE"
	}
	return fmt.Sprintf("%s/%s/%s#%d", state.Owner, state.TaskID, state.Phase, state.Epoch)
}

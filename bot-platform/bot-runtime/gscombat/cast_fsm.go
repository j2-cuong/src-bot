package gscombat

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

type CastSignature struct {
	Generation  uint64
	LauncherID  uint32
	SkillID     uint32
	TargetNpcID uint32
	MpsX        int32
	MpsY        int32
}

type castWireSignature struct {
	LauncherID uint32
	SkillID    uint32
	MpsX       int32
	MpsY       int32
}

func (signature CastSignature) wireSignature() castWireSignature {
	return castWireSignature{
		LauncherID: signature.LauncherID,
		SkillID:    signature.SkillID,
		MpsX:       signature.MpsX,
		MpsY:       signature.MpsY,
	}
}

type CastAttempt struct {
	ID         uint64
	Signature  CastSignature
	SentAt     time.Time
	Deadline   time.Time
	PacketSize int
}

type CastTerminalKind string

const (
	CastTerminalReceipt CastTerminalKind = "RECEIPT"
	CastTerminalFailure CastTerminalKind = "FAILURE"
	CastTerminalTimeout CastTerminalKind = "TIMEOUT"
	CastTerminalAborted CastTerminalKind = "ABORTED"
)

type CastTerminal struct {
	Attempt    CastAttempt
	Kind       CastTerminalKind
	Reason     string
	ObservedAt time.Time
	Failure    SkillFailureReason
}

// CastFSM owns exactly one local cast attempt. Opcode 93 is the only positive
// receipt; opcode 133 is deliberately ignored.
type CastFSM struct {
	nextAttemptID uint64
	attempt       *CastAttempt
	terminal      *CastTerminal
	quarantine    map[castWireSignature]time.Time
	quarantineFor time.Duration
}

func NewCastFSM(quarantineFor time.Duration) *CastFSM {
	if quarantineFor <= 0 {
		quarantineFor = 4 * time.Second
	}
	return &CastFSM{
		quarantine:    make(map[castWireSignature]time.Time),
		quarantineFor: quarantineFor,
	}
}

func (fsm *CastFSM) Pending() (CastAttempt, bool) {
	if fsm == nil || fsm.attempt == nil {
		return CastAttempt{}, false
	}
	return *fsm.attempt, true
}

func (fsm *CastFSM) TerminalPending() bool {
	return fsm != nil && fsm.terminal != nil
}

func (fsm *CastFSM) RetryAt(signature CastSignature, now time.Time) (time.Time, bool) {
	if fsm == nil {
		return time.Time{}, false
	}
	fsm.expireQuarantine(now)
	retryAt, exists := fsm.quarantine[signature.wireSignature()]
	return retryAt, exists && now.Before(retryAt)
}

func (fsm *CastFSM) Begin(signature CastSignature, packetSize int, now, deadline time.Time) (CastAttempt, error) {
	if fsm == nil {
		return CastAttempt{}, fmt.Errorf("cast FSM is nil")
	}
	if fsm.attempt != nil || fsm.terminal != nil {
		return CastAttempt{}, fmt.Errorf("cast attempt already pending")
	}
	if signature.Generation == 0 || signature.LauncherID == 0 || signature.SkillID == 0 {
		return CastAttempt{}, fmt.Errorf("cast signature is incomplete")
	}
	if signature.MpsX == -1 {
		if signature.MpsY <= 0 || signature.TargetNpcID != uint32(signature.MpsY) {
			return CastAttempt{}, fmt.Errorf("targeted cast wire signature is invalid")
		}
	} else if signature.MpsX < 0 || signature.MpsY < 0 || signature.TargetNpcID != 0 {
		return CastAttempt{}, fmt.Errorf("coordinate cast wire signature is invalid")
	}
	if deadline.IsZero() || !deadline.After(now) {
		return CastAttempt{}, fmt.Errorf("cast deadline is invalid")
	}
	if retryAt, blocked := fsm.RetryAt(signature, now); blocked {
		return CastAttempt{}, fmt.Errorf("cast signature quarantined until %s", retryAt.UTC().Format(time.RFC3339Nano))
	}
	fsm.nextAttemptID++
	if fsm.nextAttemptID == 0 {
		fsm.nextAttemptID = 1
	}
	attempt := CastAttempt{
		ID: fsm.nextAttemptID, Signature: signature, SentAt: now,
		Deadline: deadline, PacketSize: packetSize,
	}
	fsm.attempt = &attempt
	return attempt, nil
}

func (fsm *CastFSM) ObservePacket(packet gsprotocol.Packet, observedAt time.Time) bool {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil {
		return false
	}
	attempt := *fsm.attempt
	if observedAt.Before(attempt.SentAt) || observedAt.After(attempt.Deadline) {
		return false
	}
	signature := attempt.Signature
	switch packet.Protocol {
	case ProtocolSkillCastS2C:
		cast, err := ParseSkillCast(packet.Payload)
		if err != nil || cast.LauncherID != signature.LauncherID || cast.SkillID != signature.SkillID ||
			cast.MpsX != signature.MpsX || cast.MpsY != signature.MpsY {
			return false
		}
		fsm.finish(attempt, CastTerminalReceipt, "opcode_93", observedAt, SkillFailureNone)
		return true
	case ProtocolNetCommandS2C:
		command, err := ParseNetCommand(packet.Payload)
		if err != nil {
			return false
		}
		failure, ok := command.AsSkillFailure()
		if !ok || failure.NpcID != signature.LauncherID || failure.SkillID != int32(signature.SkillID) {
			return false
		}
		fsm.finish(attempt, CastTerminalFailure, "opcode_89", observedAt, failure.Reason)
		return true
	case ProtocolDeathS2C:
		death, err := ParseDeath(packet.Payload)
		if err != nil || death.NpcID != signature.LauncherID {
			return false
		}
		fsm.quarantineAttempt(attempt, observedAt)
		fsm.finish(attempt, CastTerminalAborted, "self_death", observedAt, SkillFailureNone)
		return true
	default:
		return false
	}
}

func (fsm *CastFSM) Poll(now time.Time, generation uint64, alive, targetValid bool) {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil {
		return
	}
	attempt := *fsm.attempt
	switch {
	case generation == 0 || generation != attempt.Signature.Generation:
		fsm.quarantineAttempt(attempt, now)
		fsm.finish(attempt, CastTerminalAborted, "generation_changed", now, SkillFailureNone)
	case !alive:
		fsm.quarantineAttempt(attempt, now)
		fsm.finish(attempt, CastTerminalAborted, "self_not_alive", now, SkillFailureNone)
	case !now.Before(attempt.Deadline):
		fsm.quarantineAttempt(attempt, now)
		fsm.finish(attempt, CastTerminalTimeout, "receipt_timeout", now, SkillFailureNone)
	case !targetValid:
		fsm.quarantineAttempt(attempt, now)
		fsm.finish(attempt, CastTerminalAborted, "target_invalid", now, SkillFailureNone)
	}
}

func (fsm *CastFSM) Abort(now time.Time, reason string) {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil {
		return
	}
	if reason == "" {
		reason = "aborted"
	}
	fsm.quarantineAttempt(*fsm.attempt, now)
	fsm.finish(*fsm.attempt, CastTerminalAborted, reason, now, SkillFailureNone)
}

// CancelUnsent rolls back a reserved attempt when Sender.Send reports that no
// bytes were written, including ErrSendThrottled.
func (fsm *CastFSM) CancelUnsent(attemptID uint64) bool {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil || fsm.attempt.ID != attemptID {
		return false
	}
	fsm.attempt = nil
	return true
}

func (fsm *CastFSM) MarkSent(attemptID uint64, sentAt, deadline time.Time) (CastAttempt, bool) {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil || fsm.attempt.ID != attemptID ||
		deadline.IsZero() || !deadline.After(sentAt) {
		return CastAttempt{}, false
	}
	fsm.attempt.SentAt = sentAt
	fsm.attempt.Deadline = deadline
	return *fsm.attempt, true
}

// MarkSendUncertain fences a signature after a transport error because the
// caller cannot prove whether the server received a partial/complete packet.
func (fsm *CastFSM) MarkSendUncertain(attemptID uint64, now time.Time) bool {
	if fsm == nil || fsm.attempt == nil || fsm.terminal != nil || fsm.attempt.ID != attemptID {
		return false
	}
	attempt := *fsm.attempt
	fsm.quarantineAttempt(attempt, now)
	fsm.finish(attempt, CastTerminalFailure, "send_result_uncertain", now, SkillFailureNone)
	return true
}

func (fsm *CastFSM) TakeTerminal() (CastTerminal, bool) {
	if fsm == nil || fsm.terminal == nil {
		return CastTerminal{}, false
	}
	terminal := *fsm.terminal
	fsm.terminal = nil
	return terminal, true
}

func (fsm *CastFSM) Reset() {
	if fsm == nil {
		return
	}
	fsm.attempt = nil
	fsm.terminal = nil
}

func (fsm *CastFSM) finish(attempt CastAttempt, kind CastTerminalKind, reason string,
	observedAt time.Time, failure SkillFailureReason) {

	fsm.attempt = nil
	fsm.terminal = &CastTerminal{
		Attempt: attempt, Kind: kind, Reason: reason, ObservedAt: observedAt, Failure: failure,
	}
}

func (fsm *CastFSM) quarantineAttempt(attempt CastAttempt, now time.Time) {
	if fsm == nil {
		return
	}
	fsm.quarantine[attempt.Signature.wireSignature()] = now.Add(fsm.quarantineFor)
}

func (fsm *CastFSM) expireQuarantine(now time.Time) {
	for signature, retryAt := range fsm.quarantine {
		if !now.Before(retryAt) {
			delete(fsm.quarantine, signature)
		}
	}
}

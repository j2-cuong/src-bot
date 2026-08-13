package botbehavior

import (
	"fmt"
	"strings"
	"time"
)

const phase8CheckpointVersion uint8 = 2

// Phase8Checkpoint is a bounded process-lifetime handoff between two GS
// sessions. Server ledgers and authoritative snapshots remain completion
// authority; this value only preserves the reconciliation phase and fences.
type Phase8Checkpoint struct {
	Version            uint8
	Role               string
	CapturedAtUnixNano int64
	Forge              ForgeCheckpoint
	Prestige           PrestigeCheckpoint
	ActivityBuyback    ActivityBuybackCheckpoint
	Youlong            YoulongCheckpoint
}

func (checkpoint Phase8Checkpoint) HasState() bool {
	return checkpoint.Forge.HasState() || prestigeCheckpointHasState(checkpoint.Prestige) ||
		activityBuybackCheckpointHasState(checkpoint.ActivityBuyback) ||
		youlongCheckpointHasState(checkpoint.Youlong)
}

func prestigeCheckpointHasState(checkpoint PrestigeCheckpoint) bool {
	return checkpoint.DoneFor != "" || checkpoint.Phase != "" && checkpoint.Phase != "IDLE"
}

func activityBuybackCheckpointHasState(checkpoint ActivityBuybackCheckpoint) bool {
	return checkpoint.DoneFor != "" || checkpoint.Phase != "" && checkpoint.Phase != "IDLE"
}

func youlongCheckpointHasState(checkpoint YoulongCheckpoint) bool {
	return checkpoint.DoneFor != "" || checkpoint.Phase != "" && checkpoint.Phase != "IDLE"
}

func phase8ActiveCheckpointCount(checkpoint Phase8Checkpoint) int {
	count := 0
	if checkpoint.Forge.HasState() {
		count++
	}
	if checkpoint.Prestige.Phase != "" && checkpoint.Prestige.Phase != "IDLE" {
		count++
	}
	if checkpoint.ActivityBuyback.Phase != "" && checkpoint.ActivityBuyback.Phase != "IDLE" {
		count++
	}
	if checkpoint.Youlong.Phase != "" && checkpoint.Youlong.Phase != "IDLE" {
		count++
	}
	return count
}

// StagePhase8Checkpoint delays adoption until login packets have settled under
// the new generation. Calling controller Restore during login sync would let a
// stale bag/reputation snapshot drive a terminal decision.
func (b *Bot) StagePhase8Checkpoint(checkpoint Phase8Checkpoint) error {
	if b == nil || !checkpoint.HasState() {
		return nil
	}
	if checkpoint.Version != 1 && checkpoint.Version != phase8CheckpointVersion {
		return fmt.Errorf("phase8 checkpoint version %d is unsupported", checkpoint.Version)
	}
	if checkpoint.Role != "" && !strings.EqualFold(strings.TrimSpace(checkpoint.Role), strings.TrimSpace(b.role)) {
		return fmt.Errorf("phase8 checkpoint role mismatch")
	}
	if active := phase8ActiveCheckpointCount(checkpoint); active > 1 {
		return fmt.Errorf("phase8 checkpoint has %d simultaneous context owners", active)
	}
	b.phase8CheckpointPending = checkpoint
	b.phase8CheckpointPendingSet = true
	b.phase8CheckpointRestored = false
	return nil
}

// Phase8CheckpointSnapshot must be called before Close releases session-owned
// resources. If login never reached the restore barrier, keep the staged value
// so a transient connection failure cannot erase an in-flight transaction.
func (b *Bot) Phase8CheckpointSnapshot(now time.Time) Phase8Checkpoint {
	if b == nil {
		return Phase8Checkpoint{}
	}
	if b.phase8CheckpointPendingSet && !b.phase8CheckpointRestored {
		checkpoint := b.phase8CheckpointPending
		checkpoint.CapturedAtUnixNano = unixNano(now)
		return checkpoint
	}
	checkpoint := Phase8Checkpoint{
		Version: phase8CheckpointVersion, Role: b.role, CapturedAtUnixNano: unixNano(now),
	}
	if b.forge != nil {
		checkpoint.Forge = b.forge.Checkpoint(now)
	}
	if b.prestige != nil {
		checkpoint.Prestige = b.prestige.Checkpoint()
	}
	if b.activityBuyback != nil {
		checkpoint.ActivityBuyback = b.activityBuyback.Checkpoint()
	}
	if b.youlong != nil {
		checkpoint.Youlong = b.youlong.Checkpoint()
	}
	if !checkpoint.HasState() {
		return Phase8Checkpoint{}
	}
	return checkpoint
}

func (b *Bot) restorePhase8CheckpointIfReady(snapshot ServerSnapshot, now time.Time) {
	if b == nil || !b.phase8CheckpointPendingSet || b.phase8CheckpointRestored ||
		!b.loginReady || !b.snapshotLogged || b.generation == 0 || !b.seenMapID ||
		b.world == nil || b.world.MapGeneration() == 0 ||
		snapshot.Generation != b.generation || !snapshot.Character.LoginCompleted ||
		!snapshot.Character.Meta.Known || snapshot.Character.Meta.Generation != b.generation ||
		snapshot.Character.MapID != b.lastMapID || snapshot.Character.SubWorldID != b.lastSubWorldID {
		return
	}
	checkpoint := b.phase8CheckpointPending
	if b.forge == nil || b.prestige == nil || b.activityBuyback == nil || b.youlong == nil {
		b.rejectPhase8Checkpoint("controller_unavailable", nil)
		return
	}

	// Map authority wins over a process-local phase. Pre-entry work cannot resume
	// after the new login already proves that the role is inside. Post-ENTER work
	// remains compatible with an outside snapshot because teleport and native
	// timeout evidence can cross the reconnect boundary.
	youlongPhase, youlongPhaseValid := parseYoulongPhase(checkpoint.Youlong.Phase)
	if youlongCheckpointHasState(checkpoint.Youlong) && !youlongPhaseValid {
		b.rejectPhase8Checkpoint("youlong_phase", fmt.Errorf("invalid phase %q", checkpoint.Youlong.Phase))
		return
	}
	insideYoulong := youlongMap(snapshot.Character.MapID)
	forgeActive := checkpoint.Forge.HasState()
	prestigeActive := checkpoint.Prestige.Phase != "" && checkpoint.Prestige.Phase != "IDLE"
	buybackActive := checkpoint.ActivityBuyback.Phase != "" && checkpoint.ActivityBuyback.Phase != "IDLE"
	if forgeActive && !snapshot.Inventory.Meta.Known {
		return
	}
	if insideYoulong && forgeActive {
		b.rejectPhase8Checkpoint("forge_map", fmt.Errorf("forge replacement cannot resume on map %d", snapshot.Character.MapID))
		return
	}
	if insideYoulong && (prestigeActive || buybackActive) {
		if b.log != nil {
			b.log.Event("PHASE8_CHECKPOINT_OWNER_MAP_FENCED",
				"prestige_phase", checkpoint.Prestige.Phase,
				"buyback_phase", checkpoint.ActivityBuyback.Phase,
				"map_id", snapshot.Character.MapID)
		}
		checkpoint.Prestige = PrestigeCheckpoint{
			Version: prestigeCheckpointVersion, Role: b.role,
			Phase: "IDLE", DoneFor: checkpoint.Prestige.DoneFor,
		}
		checkpoint.ActivityBuyback = ActivityBuybackCheckpoint{
			Version: activityBuybackCheckpointVersion, Role: b.role,
			Phase: "IDLE", DoneFor: checkpoint.ActivityBuyback.DoneFor,
		}
		prestigeActive = false
		buybackActive = false
	}
	youlongActive := youlongPhaseValid && youlongPhase != youlongIdle
	if youlongActive && !youlongPhaseMapCompatible(youlongPhase, insideYoulong) {
		if b.log != nil {
			b.log.Event("PHASE8_YOULONG_CHECKPOINT_MAP_FENCED",
				"checkpoint_phase", checkpoint.Youlong.Phase,
				"map_id", snapshot.Character.MapID,
				"inside_instance", insideYoulong)
		}
		checkpoint.Youlong = YoulongCheckpoint{
			Version: youlongCheckpointVersion,
			Role:    b.role,
			Phase:   youlongIdle.String(),
			DoneFor: checkpoint.Youlong.DoneFor,
		}
		youlongActive = false
	}

	type restoreStep struct {
		stage    string
		active   bool
		hasState bool
		restore  func() error
	}
	steps := []restoreStep{
		{stage: "forge_restore", active: forgeActive,
			hasState: checkpoint.Forge.HasState(),
			restore:  func() error { return b.forge.Restore(checkpoint.Forge, b.generation, now) }},
		{stage: "prestige_restore",
			active:   prestigeActive,
			hasState: prestigeCheckpointHasState(checkpoint.Prestige),
			restore:  func() error { return b.prestige.Restore(checkpoint.Prestige, b.generation, now) }},
		{stage: "buyback_restore",
			active:   buybackActive,
			hasState: activityBuybackCheckpointHasState(checkpoint.ActivityBuyback),
			restore:  func() error { return b.activityBuyback.Restore(checkpoint.ActivityBuyback, b.generation, now) }},
		{stage: "youlong_restore", active: youlongActive,
			hasState: youlongCheckpointHasState(checkpoint.Youlong),
			restore: func() error {
				return b.youlong.Restore(checkpoint.Youlong, b.generation, snapshot, now)
			}},
	}
	// The sole active owner is adopted last. Passive done-for-period markers
	// cannot seize the context gate and are safe to restore first.
	for _, active := range []bool{false, true} {
		for _, step := range steps {
			if !step.hasState || step.active != active {
				continue
			}
			if err := step.restore(); err != nil {
				b.rejectPhase8Checkpoint(step.stage, err)
				return
			}
		}
	}
	b.phase8CheckpointRestored = true
	b.phase8CheckpointPendingSet = false
	b.phase8CheckpointPending = Phase8Checkpoint{}
	if b.log != nil {
		b.log.Event("PHASE8_CHECKPOINT_RESTORED", "generation", b.generation,
			"forge_phase", checkpoint.Forge.Phase,
			"prestige_phase", checkpoint.Prestige.Phase,
			"buyback_phase", checkpoint.ActivityBuyback.Phase,
			"youlong_phase", checkpoint.Youlong.Phase,
			"map_id", snapshot.Character.MapID)
	}
}

func (b *Bot) rejectPhase8Checkpoint(stage string, err error) {
	if b == nil {
		return
	}
	if b.log != nil {
		b.log.Error("PHASE8_CHECKPOINT_REJECTED", "stage", stage, "error", err)
	}
	b.phase8CheckpointRestored = true
	b.phase8CheckpointPendingSet = false
	b.phase8CheckpointPending = Phase8Checkpoint{}
}

func (b *Bot) requestPhase8ReconnectIfDue(now time.Time) bool {
	if b == nil || b.sessionRecoveryReason != "" {
		return b != nil && b.sessionRecoveryReason != ""
	}
	reason := ""
	switch {
	case b.youlong != nil && b.youlong.NeedsReconnect(now):
		reason = "youlong_authoritative_reconcile"
	case b.prestige != nil && b.prestige.NeedsReconnect(now):
		reason = "prestige_authoritative_reconcile"
	case b.activityBuyback != nil && b.activityBuyback.NeedsReconnect(now):
		reason = "buyback_authoritative_reconcile"
	}
	if reason == "" {
		return false
	}
	b.sessionRecoveryReason = "phase8:" + reason
	if b.log != nil {
		b.log.Event("PHASE8_SESSION_RECOVERY_REQUESTED", "reason", reason,
			"generation", b.generation)
	}
	return true
}

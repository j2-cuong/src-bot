package gamestate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// [GAMESTATE_PARTY_ACTIVITY 2026-09-09] Signal của cả PT, không giả làm
// state của một role và không dùng JSON multi-writer dễ ghi đè lẫn nhau.
type PartyActivityKey struct {
	TeamNumber uint16
	Activity   string
	Occurrence string
	RunID      string
	Epoch      uint64
	ExpiresAt  time.Time
}

type PartyActivityState struct {
	Key              PartyActivityKey
	Retreat          bool
	LeaderDeathSeq   uint64
	LeaderRevivedSeq uint64
	LeaderArrivedSeq uint64
	TriggerRole      string
}

type partyActivityCacheKey struct {
	team uint16
	run  [32]byte
}

func (key PartyActivityKey) valid() bool {
	return key.TeamNumber != 0 && key.Activity != "" && key.Occurrence != "" &&
		key.RunID != "" && key.Epoch != 0 && !key.ExpiresAt.IsZero()
}

func (key PartyActivityKey) cacheKey() partyActivityCacheKey {
	return partyActivityCacheKey{team: key.TeamNumber,
		run: sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", key.Activity, key.Occurrence, key.RunID, key.Epoch)))}
}

func mergePartyActivity(old, update PartyActivityState) PartyActivityState {
	if !old.Key.valid() {
		old.Key = update.Key
	}
	if update.Key.ExpiresAt.After(old.Key.ExpiresAt) {
		old.Key.ExpiresAt = update.Key.ExpiresAt
	}
	if update.Retreat && !old.Retreat || update.LeaderDeathSeq > old.LeaderDeathSeq {
		old.TriggerRole = update.TriggerRole
	}
	old.Retreat = old.Retreat || update.Retreat
	old.LeaderDeathSeq = max(old.LeaderDeathSeq, update.LeaderDeathSeq)
	old.LeaderRevivedSeq = max(old.LeaderRevivedSeq, update.LeaderRevivedSeq)
	old.LeaderArrivedSeq = max(old.LeaderArrivedSeq, update.LeaderArrivedSeq)
	return old
}

// PartyActivity chỉ đọc cache; Tick của600 bot không phát600 SELECT.
func (store *Store) PartyActivity(key PartyActivityKey) (PartyActivityState, bool) {
	if store == nil || !key.valid() {
		return PartyActivityState{}, false
	}
	store.mu.RLock()
	state, found := store.partyActivities[key.cacheKey()]
	store.mu.RUnlock()
	return state, found
}

// RecordPartyActivity ghi giá trị tuyệt đối và merge monotone; retry không
// tăng số lần chết hoặc xóa chốt rút lui của shard khác.
func (store *Store) RecordPartyActivity(update PartyActivityState) bool {
	if store == nil || store.closed.Load() || !update.Key.valid() {
		return false
	}
	update.Key.ExpiresAt = sqlSecond(update.Key.ExpiresAt.UTC())
	update.TriggerRole = strings.TrimSpace(update.TriggerRole)
	cacheKey := update.Key.cacheKey()
	store.mu.Lock()
	if store.partyActivities == nil {
		store.partyActivities = make(map[partyActivityCacheKey]PartyActivityState)
	}
	old := store.partyActivities[cacheKey]
	merged := mergePartyActivity(old, update)
	if old == merged {
		store.mu.Unlock()
		return false
	}
	store.partyActivities[cacheKey] = merged
	store.mu.Unlock()
	if store.queue == nil {
		return true
	}
	store.queue.enqueue(writeOp{desc: fmt.Sprintf("party_activity:%d:%s", update.Key.TeamNumber, update.Key.RunID),
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx, "INSERT INTO state_party_activity "+
				"(team_number,run_key,activity,occurrence_id,native_run_id,native_epoch,retreat_requested,leader_death_seq,leader_revived_seq,leader_arrived_seq,trigger_role,expires_at) "+
				"VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE "+
				"retreat_requested=GREATEST(retreat_requested,VALUES(retreat_requested)), "+
				"leader_death_seq=GREATEST(leader_death_seq,VALUES(leader_death_seq)), "+
				"leader_revived_seq=GREATEST(leader_revived_seq,VALUES(leader_revived_seq)), "+
				"leader_arrived_seq=GREATEST(leader_arrived_seq,VALUES(leader_arrived_seq)), "+
				"expires_at=GREATEST(expires_at,VALUES(expires_at))",
				update.Key.TeamNumber, cacheKey.run[:], update.Key.Activity, update.Key.Occurrence, update.Key.RunID, update.Key.Epoch,
				update.Retreat, update.LeaderDeathSeq, update.LeaderRevivedSeq, update.LeaderArrivedSeq, update.TriggerRole, update.Key.ExpiresAt)
			return err
		}})
	return true
}

// ReloadPartyActivities chạy một lần/shard mỗi giây. Không dùng timestamp
// cursor 1s vì có thể bỏ sót hai thay đổi cùng giây; query theo expiry có index.
func (store *Store) ReloadPartyActivities(ctx context.Context, now time.Time) error {
	if store == nil || store.db == nil || store.closed.Load() {
		return nil
	}
	rows, err := store.db.QueryContext(ctx, "SELECT team_number,activity,occurrence_id,native_run_id,native_epoch,"+
		"retreat_requested,leader_death_seq,leader_revived_seq,leader_arrived_seq,trigger_role,expires_at FROM state_party_activity WHERE expires_at>=?", sqlSecond(now.UTC()))
	if err != nil {
		return fmt.Errorf("reload party activity states: %w", err)
	}
	defer rows.Close()
	updates := make([]PartyActivityState, 0, 128)
	for rows.Next() {
		var state PartyActivityState
		if err := rows.Scan(&state.Key.TeamNumber, &state.Key.Activity, &state.Key.Occurrence, &state.Key.RunID, &state.Key.Epoch,
			&state.Retreat, &state.LeaderDeathSeq, &state.LeaderRevivedSeq, &state.LeaderArrivedSeq, &state.TriggerRole, &state.Key.ExpiresAt); err != nil {
			return err
		}
		updates = append(updates, state)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.partyActivities == nil {
		store.partyActivities = make(map[partyActivityCacheKey]PartyActivityState)
	}
	for key, state := range store.partyActivities {
		if state.Key.ExpiresAt.Before(now.Add(-time.Hour)) {
			delete(store.partyActivities, key)
		}
	}
	for _, state := range updates {
		key := state.Key.cacheKey()
		store.partyActivities[key] = mergePartyActivity(store.partyActivities[key], state)
	}
	return nil
}

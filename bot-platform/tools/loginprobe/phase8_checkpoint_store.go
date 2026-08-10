package main

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
)

const (
	phase8CheckpointStoreLimit = 2048
	phase8CheckpointStoreTTL   = 6 * time.Hour
)

type phase8CheckpointRecord struct {
	checkpoint botbehavior.Phase8Checkpoint
	savedAt    time.Time
}

type phase8CheckpointStore struct {
	mu      sync.Mutex
	records map[string]phase8CheckpointRecord
}

var runtimePhase8Checkpoints = phase8CheckpointStore{
	records: make(map[string]phase8CheckpointRecord),
}

func phase8CheckpointKey(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}

// Take atomically transfers one role checkpoint into a new gameSession. If the
// login fails before restore, gameSession.run saves its still-staged copy again.
func (store *phase8CheckpointStore) Take(role string, now time.Time) (botbehavior.Phase8Checkpoint, bool) {
	key := phase8CheckpointKey(role)
	if store == nil || key == "" {
		return botbehavior.Phase8Checkpoint{}, false
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	record, found := store.records[key]
	if !found {
		return botbehavior.Phase8Checkpoint{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if record.savedAt.IsZero() || now.Sub(record.savedAt) > phase8CheckpointStoreTTL ||
		!record.checkpoint.HasState() {
		delete(store.records, key)
		return botbehavior.Phase8Checkpoint{}, false
	}
	delete(store.records, key)
	return record.checkpoint, true
}

func (store *phase8CheckpointStore) Save(role string, checkpoint botbehavior.Phase8Checkpoint, now time.Time) {
	key := phase8CheckpointKey(role)
	if store == nil || key == "" {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if !checkpoint.HasState() {
		delete(store.records, key)
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	store.records[key] = phase8CheckpointRecord{checkpoint: checkpoint, savedAt: now}
	for len(store.records) > phase8CheckpointStoreLimit {
		oldestKey := ""
		oldestAt := now
		for candidateKey, candidate := range store.records {
			if oldestKey == "" || candidate.savedAt.Before(oldestAt) {
				oldestKey = candidateKey
				oldestAt = candidate.savedAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(store.records, oldestKey)
	}
}

func (store *phase8CheckpointStore) Delete(role string) {
	key := phase8CheckpointKey(role)
	if store == nil || key == "" {
		return
	}
	store.mu.Lock()
	delete(store.records, key)
	store.mu.Unlock()
}

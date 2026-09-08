package main

import (
	"context"
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gamestate"
)

// [GAMESTATE_PARTY_ACTIVITY 2026-09-09] Đồng bộ tín hiệu PT độc lập lịch
// 30s đang ngủ trong sự kiện; một query/shard, không một query/nhân vật.
func startPartyActivityPoller(parent context.Context, store *gamestate.Store) func() {
	if store == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var lastError time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				queryCtx, queryCancel := context.WithTimeout(ctx, 3*time.Second)
				err := store.ReloadPartyActivities(queryCtx, now)
				queryCancel()
				if err != nil && ctx.Err() == nil && (lastError.IsZero() || now.Sub(lastError) >= time.Minute) {
					lastError = now
					fmt.Printf("PARTY_ACTIVITY_SYNC_ERROR error=%q retry=true\n", clean(err))
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

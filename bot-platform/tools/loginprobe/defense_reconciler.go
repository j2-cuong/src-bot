package main

import (
	"context"
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
)

// runDefenseReconciler makes every shard honor the newest active incident.
// StartAll clamps against the licensed catalog before each shard selects its
// own accounts, so this cannot exceed the key's machine-wide bot allowance.
func runDefenseReconciler(ctx context.Context, controller *botController,
	operations botbehavior.AdminOperations) {
	if controller == nil || operations == nil {
		return
	}
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	var handled uint64
	var lastErrorAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			incident, active := operations.ActiveDefenseIncident(now)
			if !active || incident.Generation <= handled {
				continue
			}
			result, err := controller.StartAll(ctx)
			if err != nil {
				if lastErrorAt.IsZero() || now.Sub(lastErrorAt) >= 10*time.Second {
					lastErrorAt = now
					fmt.Printf("BOT_DEFENSE_START_RETRY generation=%d map=%d error=%q\n",
						incident.Generation, incident.MapTemplateID, clean(err))
				}
				continue
			}
			handled = incident.Generation
			lastErrorAt = time.Time{}
			fmt.Printf("BOT_DEFENSE_START_OK generation=%d map=%d requested=%d selected=%d started=%d already_active=%d shard=%d/%d\n",
				incident.Generation, incident.MapTemplateID, result.Requested, result.Selected,
				result.Started, result.AlreadyActive, controller.partition.config.Index,
				controller.partition.config.Count)
		}
	}
}

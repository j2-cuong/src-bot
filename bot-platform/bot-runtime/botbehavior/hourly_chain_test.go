package botbehavior

import (
	"testing"
	"time"
)

func TestHourlyMaintenanceSkipsFirstRunDuringActivity(t *testing.T) {
	now := time.Date(2026, 9, 6, 20, 55, 0, 0, time.FixedZone("ICT", 7*3600))
	PublishActivityTraffic([]ActivityTrafficEntry{{
		Activity: "TONG_KIM", OccurrenceID: "evening", StartsAt: now.Add(-5 * time.Minute),
		EndsAt: now.Add(50 * time.Minute),
	}}, "test", now)
	t.Cleanup(func() { PublishActivityTraffic(nil, "test_cleanup", now) })

	bot := &Bot{role: "role"}
	if bot.gameStateHourlyMaintenanceDue("last_inventory_check_at", now, 3*time.Hour) {
		t.Fatal("first hourly maintenance must yield while an activity is active")
	}
}

func TestHourlyChainAllowsMissingYoulongController(t *testing.T) {
	bot := &Bot{}
	if reason := bot.hourlyChainBlocked(time.Now()); reason != "" {
		t.Fatalf("missing Youlong controller should not block the chain, got %q", reason)
	}
}

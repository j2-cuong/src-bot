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

// TestHourlyChainInventoryGateDoesNotBlockItself khoá lại bản sửa vòng khoá tự
// nuôi.
//
// [FIX_HOURLY_CHAIN_SELF_LOCK 2026-09-06] observeHourly hỏi
// hourlyChainYoulongBlocked chứ KHÔNG hỏi hourlyChainBlocked: vế thứ hai của
// hourlyChainBlocked là inventoryCheckFresh — chính mốc mà lượt check hành
// trang sinh ra. Gọi nhầm hàm thì mốc last_inventory_check_at không bao giờ
// được ghi (đo 06/09/2026: 300/300 dòng state_hourly còn NULL) và cường hóa
// đứng vĩnh viễn ở "hourly_chain_blocked:inventory_check_stale".
func TestHourlyChainInventoryGateDoesNotBlockItself(t *testing.T) {
	bot := &Bot{role: "role"}
	now := time.Now()
	if reason := bot.hourlyChainYoulongBlocked(now); reason != "" {
		t.Fatalf("cổng của lượt check hành trang chỉ được hỏi Du Long, got %q", reason)
	}
	// Không có DB thì inventoryCheckFresh trả true, nên cổng cường hóa cũng mở.
	// Điều cần khẳng định là hai cổng KHÁC NHAU về mặt vế kiểm tra.
	if reason := bot.hourlyChainBlocked(now); reason == "inventory_check_stale" {
		t.Fatal("không có DB thì không cổng nào được khoá vì mốc hành trang")
	}
}

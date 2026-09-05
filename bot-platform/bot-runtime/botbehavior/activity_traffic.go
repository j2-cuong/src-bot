package botbehavior

import (
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

const activityTrafficStaleAfter = time.Minute

// activityTrafficEntry là một lần diễn ra (đang chạy hoặc sắp tới) của hoạt
// động, nguồn từ bảng activity_schedule trong DB (poller 30 giây của
// loginprobe gọi PublishActivityTraffic).
type activityTrafficEntry struct {
	Activity      string
	OccurrenceID  string
	StartsAt      time.Time
	EndsAt        time.Time
	Priority      int
	PartyRequired bool
	// Luật di chuyển đi kèm (đã chốt trong bảng DB).
	AllowQiankun     bool
	AllowTeleport    bool
	AllowCarriage    bool
	AllowMount       bool
	AllowMountCombat bool
}

var activityTrafficState struct {
	mu          sync.RWMutex
	entries     []activityTrafficEntry
	publishedAt time.Time
	source      string
}

// ActivityTrafficEntry là kiểu public để tiến trình (loginprobe) publish dữ
// liệu DB vào botbehavior. Tên activity là chuỗi ActivityID ("TONG_KIM"...).
type ActivityTrafficEntry struct {
	Activity         string
	OccurrenceID     string
	StartsAt         time.Time
	EndsAt           time.Time
	Priority         int
	PartyRequired    bool
	AllowQiankun     bool
	AllowTeleport    bool
	AllowCarriage    bool
	AllowMount       bool
	AllowMountCombat bool
}

// PublishActivityTraffic thay toàn bộ bảng lưu thông hoạt động. Gọi từ poller
// 30 giây; an toàn cho nhiều goroutine (Tick của từng bot đọc bằng các hàm
// phía dưới).
func PublishActivityTraffic(entries []ActivityTrafficEntry, source string, at time.Time) {
	converted := make([]activityTrafficEntry, 0, len(entries))
	for _, entry := range entries {
		converted = append(converted, activityTrafficEntry{
			Activity:         entry.Activity,
			OccurrenceID:     entry.OccurrenceID,
			StartsAt:         entry.StartsAt,
			EndsAt:           entry.EndsAt,
			Priority:         entry.Priority,
			PartyRequired:    entry.PartyRequired,
			AllowQiankun:     entry.AllowQiankun,
			AllowTeleport:    entry.AllowTeleport,
			AllowCarriage:    entry.AllowCarriage,
			AllowMount:       entry.AllowMount,
			AllowMountCombat: entry.AllowMountCombat,
		})
	}
	activityTrafficState.mu.Lock()
	activityTrafficState.entries = converted
	activityTrafficState.publishedAt = at
	activityTrafficState.source = source
	activityTrafficState.mu.Unlock()
}

func activityTrafficEntries() []activityTrafficEntry {
	activityTrafficState.mu.RLock()
	defer activityTrafficState.mu.RUnlock()
	return append([]activityTrafficEntry(nil), activityTrafficState.entries...)
}

// ActivityTrafficImminent trả về hoạt động enabled sắp bắt đầu trong `within`.
// Đây là tín hiệu "sắp tới hoạt động gì" để ra lệnh hủy state đang giữ lane,
// nhường lane cho lane khác.
func ActivityTrafficImminent(now time.Time, within time.Duration) (activityTrafficEntry, bool) {
	activityTrafficState.mu.RLock()
	published := activityTrafficState.publishedAt
	activityTrafficState.mu.RUnlock()
	if !published.IsZero() && now.Sub(published) > activityTrafficStaleAfter {
		return activityTrafficEntry{}, false
	}
	var best activityTrafficEntry
	found := false
	for _, entry := range activityTrafficEntries() {
		if entry.StartsAt.Before(now) {
			continue
		}
		if entry.StartsAt.After(now.Add(within)) {
			continue
		}
		if !found || entry.StartsAt.Before(best.StartsAt) ||
			(entry.StartsAt.Equal(best.StartsAt) && entry.Priority > best.Priority) {
			best, found = entry, true
		}
	}
	return best, found
}

// ActivityTrafficActive trả về hoạt động đang trong thời gian diễn ra.
func ActivityTrafficActive(now time.Time) (activityTrafficEntry, bool) {
	var best activityTrafficEntry
	found := false
	activityTrafficState.mu.RLock()
	entries := append([]activityTrafficEntry(nil), activityTrafficState.entries...)
	published := activityTrafficState.publishedAt
	activityTrafficState.mu.RUnlock()
	if !published.IsZero() && now.Sub(published) > activityTrafficStaleAfter {
		return activityTrafficEntry{}, false
	}
	for _, entry := range entries {
		// Poller là nguồn điều khiển; dữ liệu quá cũ không được phép giữ lane
		// sự kiện vô hạn nếu goroutine poller đã dừng.
		if !entry.StartsAt.After(now) && entry.EndsAt.After(now) {
			if !found || entry.Priority > best.Priority ||
				(entry.Priority == best.Priority && entry.StartsAt.Before(best.StartsAt)) {
				best, found = entry, true
			}
		}
	}
	return best, found
}

// activityWindowNear là cổng "đang gần/trong sự kiện không?" của BOT: true nếu
// director đã binding hoạt động, hoặc traffic DB báo đang chạy/sắp chạy trong
// 10 phút. Dùng để các việc theo giờ NHƯỜNG sự kiện.
func (b *Bot) activityWindowNear(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.phase7ActivityOwnsRole() || b.phase7ActivityReservedLocally(now) {
		return true
	}
	if entry, active := ActivityTrafficActive(now); active {
		_ = entry
		return true
	}
	if _, imminent := ActivityTrafficImminent(now, activityNearWindow); imminent {
		return true
	}
	// Cửa sổ director nội bộ (JSON) cũng tính: hai nguồn phải nói cùng một
	// chuyện, chặn sớm hơn bao giờ muộn.
	if b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.Activity != gsactivity.ActivityNone && activityPhaseInEvent(state.Phase) {
			return true
		}
	}
	return false
}

// activityNearWindow là khoảng "gần sự kiện" để các việc thường nhường lane.
const activityNearWindow = 10 * time.Minute

// activityPhaseInEvent báo phase của director có tính là "đang/ chuẩn bị sự
// kiện" hay không.
func activityPhaseInEvent(phase gsactivity.Phase) bool {
	switch phase {
	case gsactivity.PhaseReserved, gsactivity.PhaseAdmission,
		gsactivity.PhaseActive, gsactivity.PhaseClosing:
		return true
	}
	return false
}

package gamestate

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ActivityRuleRow là một dòng trong bảng activity_schedule — toàn bộ config
// của activity-schedule.json được "ném" vào đây, kèm các cột LUẬT di chuyển:
//   - allow_qiankun: được phép dùng Càn Khôn Phù
//   - allow_teleport: được phép dùng Truyền Tống Phù
//   - allow_carriage: được phép đi qua Xa Phu
//   - allow_mount: được phép cưỡi ngựa (di chuyển)
//   - allow_mount_combat: được phép ĐÁNH trên ngựa
//   - travel_mode: "onfoot" (thuần chạy bộ) | "mount" | "mixed"
//
// Tống Kim = thuần chạy bộ hoặc lên ngựa, KHÔNG đánh trên ngựa, KHÔNG phù.
type ActivityRuleRow struct {
	Activity        string
	OccurrenceID    string
	Enabled         bool
	Priority        int
	Days            []string
	StartTime       string // "HH:MM"
	DurationMinutes int
	TransitionJSON  string

	PartyRequired    bool
	AllowQiankun     bool
	AllowTeleport    bool
	AllowCarriage    bool
	AllowMount       bool
	AllowMountCombat bool
	TravelMode       string
}

// UpcomingActivity là một lần diễn ra sắp tới hoặc đang diễn ra của hoạt động.
type UpcomingActivity struct {
	Row      ActivityRuleRow
	StartsAt time.Time
	EndsAt   time.Time
}

// weekdayCodes map time.Weekday → mã ngày trong schedule JSON.
var weekdayCodes = map[time.Weekday]string{
	time.Monday: "MON", time.Tuesday: "TUE", time.Wednesday: "WED",
	time.Thursday: "THU", time.Friday: "FRI", time.Saturday: "SAT", time.Sunday: "SUN",
}

// rowMatchesDay báo dòng có diễn ra vào ngày `at` hay không.
func rowMatchesDay(row ActivityRuleRow, at time.Time) bool {
	if len(row.Days) == 0 {
		return true
	}
	code, ok := weekdayCodes[at.Weekday()]
	if !ok {
		return false
	}
	for _, day := range row.Days {
		if strings.EqualFold(day, "DAILY") || strings.EqualFold(day, code) {
			return true
		}
	}
	return false
}

// parseStartTime đọc "HH:MM" thành (giờ, phút).
func parseStartTime(value string) (int, int, error) {
	hourText, minuteText, found := strings.Cut(strings.TrimSpace(value), ":")
	if !found {
		return 0, 0, fmt.Errorf("start_time %q is not HH:MM", value)
	}
	var hour, minute int
	if _, err := fmt.Sscanf(hourText, "%d", &hour); err != nil {
		return 0, 0, fmt.Errorf("start_time %q hour invalid: %w", value, err)
	}
	if _, err := fmt.Sscanf(minuteText, "%d", &minute); err != nil {
		return 0, 0, fmt.Errorf("start_time %q minute invalid: %w", value, err)
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("start_time %q out of range", value)
	}
	return hour, minute, nil
}

// NextActivities tính các lần diễn ra (đang chạy hoặc sắp tới trong horizon)
// của các hoạt động enabled, sắp xếp theo thời gian bắt đầu.
//
// Đây là hàm mà poller 30s gọi MỖI LẦN: một "request nhỏ" chỉ chạm RAM cache
// (bảng activity_schedule đã nạp lúc Open), trả về sắp tới hoạt động gì để ra
// lệnh hủy state đang giữ lane nhường cho lane khác.
func (store *Store) NextActivities(now time.Time, horizon time.Duration) []UpcomingActivity {
	if store == nil {
		return nil
	}
	store.mu.RLock()
	rows := append([]ActivityRuleRow(nil), store.activities...)
	store.mu.RUnlock()

	horizonEnd := now.Add(horizon)
	result := make([]UpcomingActivity, 0, len(rows))
	for _, row := range rows {
		if !row.Enabled {
			continue
		}
		hour, minute, err := parseStartTime(row.StartTime)
		if err != nil {
			continue
		}
		// Xét hôm nay và hôm qua (occurrence muộn đêm vẫn có thể đang chạy).
		for _, dayOffset := range []int{0, -1, 1} {
			dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
				AddDate(0, 0, dayOffset)
			startsAt := time.Date(dayStart.Year(), dayStart.Month(), dayStart.Day(),
				hour, minute, 0, 0, now.Location())
			endsAt := startsAt.Add(time.Duration(row.DurationMinutes) * time.Minute)
			if !rowMatchesDay(row, startsAt) {
				continue
			}
			// Đang chạy, hoặc sắp bắt đầu trong horizon.
			if endsAt.After(now) && startsAt.Before(horizonEnd) {
				result = append(result, UpcomingActivity{Row: row, StartsAt: startsAt, EndsAt: endsAt})
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].StartsAt.Equal(result[j].StartsAt) {
			return result[i].StartsAt.Before(result[j].StartsAt)
		}
		return result[i].Row.Priority > result[j].Row.Priority
	})
	return result
}

// ActivityRules trả về toàn bộ luật hoạt động hiện có trong cache.
func (store *Store) ActivityRules() []ActivityRuleRow {
	if store == nil {
		return nil
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return append([]ActivityRuleRow(nil), store.activities...)
}

// ReloadActivityRules đọc lại lịch từ DB vào cache. Mỗi shard có một Store
// riêng; shard 0 có thể import lịch sau khi shard khác đã mở connection, nên
// poller dùng hook này để không giữ cache rỗng suốt cả phiên.
func (store *Store) ReloadActivityRules(ctx context.Context) error {
	if store == nil || store.closed.Load() {
		return fmt.Errorf("gamestate: store closed")
	}
	return store.loadActivities(ctx)
}

func (store *Store) loadActivities(ctx context.Context) error {
	rows, err := store.db.QueryContext(ctx,
		"SELECT `activity`, `occurrence_id`, `enabled`, `priority`, `days`, `start_time`, "+
			"`duration_minutes`, `transition_json`, `party_required`, `allow_qiankun`, "+
			"`allow_teleport`, `allow_carriage`, `allow_mount`, `allow_mount_combat`, `travel_mode` "+
			"FROM `activity_schedule`")
	if err != nil {
		return fmt.Errorf("cache activity rules: %w", err)
	}
	defer rows.Close()
	parsed := make([]ActivityRuleRow, 0, 16)
	for rows.Next() {
		var row ActivityRuleRow
		var days string
		var enabled, partyRequired, allowQiankun, allowTeleport, allowCarriage, allowMount, allowMountCombat bool
		if err := rows.Scan(&row.Activity, &row.OccurrenceID, &enabled, &row.Priority, &days,
			&row.StartTime, &row.DurationMinutes, &row.TransitionJSON, &partyRequired,
			&allowQiankun, &allowTeleport, &allowCarriage, &allowMount, &allowMountCombat,
			&row.TravelMode); err != nil {
			return fmt.Errorf("scan activity rule: %w", err)
		}
		row.Enabled = enabled
		row.PartyRequired = partyRequired
		row.AllowQiankun = allowQiankun
		row.AllowTeleport = allowTeleport
		row.AllowCarriage = allowCarriage
		row.AllowMount = allowMount
		row.AllowMountCombat = allowMountCombat
		row.Days = parseDaysCSV(days)
		parsed = append(parsed, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	store.mu.Lock()
	store.activities = parsed
	store.mu.Unlock()
	return nil
}

func parseDaysCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	days := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			days = append(days, trimmed)
		}
	}
	return days
}

// ImportActivityRules thay toàn bộ bảng activity_schedule bằng `rows`
// (nguồn: activity-schedule.json + luật mặc định theo code). Chạy đồng bộ —
// chỉ gọi lúc khởi động bởi shard 0, hiếm và cần chắc chắn xong trước khi
// poller 30s đọc.
func (store *Store) ImportActivityRules(ctx context.Context, rows []ActivityRuleRow) error {
	if store == nil || store.closed.Load() {
		return fmt.Errorf("gamestate: store closed")
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("import activity rules begin: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM `activity_schedule`"); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("import activity rules clear: %w", err)
	}
	statement, err := tx.PrepareContext(ctx,
		"INSERT INTO `activity_schedule` (`activity`, `occurrence_id`, `enabled`, `priority`, `days`, "+
			"`start_time`, `duration_minutes`, `transition_json`, `party_required`, `allow_qiankun`, "+
			"`allow_teleport`, `allow_carriage`, `allow_mount`, `allow_mount_combat`, `travel_mode`) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("import activity rules prepare: %w", err)
	}
	defer statement.Close()
	for _, row := range rows {
		if _, err := statement.ExecContext(ctx,
			row.Activity, row.OccurrenceID, row.Enabled, row.Priority, strings.Join(row.Days, ","),
			row.StartTime, row.DurationMinutes, row.TransitionJSON, row.PartyRequired,
			row.AllowQiankun, row.AllowTeleport, row.AllowCarriage, row.AllowMount,
			row.AllowMountCombat, row.TravelMode); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("import activity rule %s/%s: %w", row.Activity, row.OccurrenceID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("import activity rules commit: %w", err)
	}
	store.mu.Lock()
	store.activities = append([]ActivityRuleRow(nil), rows...)
	store.mu.Unlock()
	return nil
}

package gamestate

import (
	"context"
	"database/sql"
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
	Activity     string
	OccurrenceID string
	Enabled      bool
	Priority     int
	Days         []string
	// Dates là các ngày dương lịch cố định ("2026-09-06"), dùng cho mốc không
	// lặp theo thứ. Rỗng nghĩa là mốc chạy theo Days.
	Dates []string
	// DrainLead/ReserveLead giữ nguyên chuỗi thời lượng của lịch ("10m"): đây
	// là hai mốc dẫn trước giờ diễn ra, phải đi qua DB không mất mát.
	DrainLead       string
	ReserveLead     string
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

	// JoinedDate là ngày ("2006-01-02") bot đã báo danh mốc này gần nhất. Rỗng
	// hoặc khác hôm nay nghĩa là hôm nay CHƯA tham gia — xem MarkActivityJoined.
	JoinedDate string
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

// [FIX_ACTIVITY_JOIN_MARK 2026-09-06] Dấu "đã báo danh trong ngày".
//
// Vì sao cần: mốc hoạt động lặp lại mỗi ngày, và poller 30 giây có thể chạy qua
// cửa sổ báo danh nhiều lần. Không có dấu này thì không phân biệt được "chưa
// vào" với "vào rồi", mà cũng không có chỗ nào cho vận hành nhìn ra hôm nay bot
// đã đi Tống Kim chưa. Lưu NGÀY chứ không lưu cờ true/false: sang ngày mới là
// ngày lệch nên tự động coi như chưa tham gia — không cần job reset nửa đêm,
// không sợ máy tắt qua đêm rồi cờ kẹt ở "đã tham gia".

// ActivityJoinedOn cho biết mốc này đã được đánh dấu tham gia trong ngày `day`
// hay chưa (đọc RAM cache, không chạm DB).
func (store *Store) ActivityJoinedOn(activity, occurrenceID string, day time.Time) bool {
	if store == nil {
		return false
	}
	target := day.Format("2006-01-02")
	store.mu.RLock()
	defer store.mu.RUnlock()
	for _, row := range store.activities {
		if row.Activity == activity && row.OccurrenceID == occurrenceID {
			return row.JoinedDate == target
		}
	}
	return false
}

// MarkActivityJoined đánh dấu bot đã vào mốc này trong ngày `at`. Idempotent:
// gọi lại trong cùng ngày không sinh thêm gì (luật core §3).
func (store *Store) MarkActivityJoined(activity, occurrenceID string, at time.Time) {
	if store == nil || store.closed.Load() || activity == "" || occurrenceID == "" {
		return
	}
	day := at.Format("2006-01-02")
	store.mu.Lock()
	already := false
	for index := range store.activities {
		if store.activities[index].Activity != activity ||
			store.activities[index].OccurrenceID != occurrenceID {
			continue
		}
		if store.activities[index].JoinedDate == day {
			already = true
			break
		}
		store.activities[index].JoinedDate = day
	}
	store.mu.Unlock()
	if already {
		return
	}

	timestamp := sqlSecond(at)
	store.queue.enqueue(writeOp{
		desc: "activity_join:" + activity + "/" + occurrenceID + "@" + day,
		apply: func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx,
				"UPDATE `activity_schedule` SET `joined_date` = ?, `joined_at` = ? "+
					"WHERE `activity` = ? AND `occurrence_id` = ?",
				day, timestamp, activity, occurrenceID)
			if err != nil {
				return fmt.Errorf("mark activity joined %s/%s: %w", activity, occurrenceID, err)
			}
			return nil
		},
	})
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
		"SELECT `activity`, `occurrence_id`, `enabled`, `priority`, `days`, `dates`, "+
			"`drain_lead`, `reserve_lead`, `start_time`, "+
			"`duration_minutes`, `transition_json`, `party_required`, `allow_qiankun`, "+
			"`allow_teleport`, `allow_carriage`, `allow_mount`, `allow_mount_combat`, `travel_mode`, "+
			"`joined_date` "+
			"FROM `activity_schedule` ORDER BY `activity`, `occurrence_id`")
	if err != nil {
		return fmt.Errorf("cache activity rules: %w", err)
	}
	defer rows.Close()
	parsed := make([]ActivityRuleRow, 0, 16)
	for rows.Next() {
		var row ActivityRuleRow
		var days, dates string
		var joinedDate sql.NullString
		var enabled, partyRequired, allowQiankun, allowTeleport, allowCarriage, allowMount, allowMountCombat bool
		if err := rows.Scan(&row.Activity, &row.OccurrenceID, &enabled, &row.Priority, &days, &dates,
			&row.DrainLead, &row.ReserveLead,
			&row.StartTime, &row.DurationMinutes, &row.TransitionJSON, &partyRequired,
			&allowQiankun, &allowTeleport, &allowCarriage, &allowMount, &allowMountCombat,
			&row.TravelMode, &joinedDate); err != nil {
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
		row.Dates = parseDaysCSV(dates)
		if joinedDate.Valid && len(joinedDate.String) >= 10 {
			// MySQL trả DATE dạng "2026-09-06" (hoặc kèm giờ tùy driver): chỉ
			// giữ phần ngày để so khớp với hôm nay.
			row.JoinedDate = joinedDate.String[:10]
		}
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
			"`dates`, `drain_lead`, `reserve_lead`, "+
			"`start_time`, `duration_minutes`, `transition_json`, `party_required`, `allow_qiankun`, "+
			"`allow_teleport`, `allow_carriage`, `allow_mount`, `allow_mount_combat`, `travel_mode`) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("import activity rules prepare: %w", err)
	}
	defer statement.Close()
	for _, row := range rows {
		if _, err := statement.ExecContext(ctx,
			row.Activity, row.OccurrenceID, row.Enabled, row.Priority, strings.Join(row.Days, ","),
			strings.Join(row.Dates, ","), row.DrainLead, row.ReserveLead,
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

package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/gamestate"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// [FIX_SCHEDULE_FROM_DB 2026-09-06] Vì sao có file này: lịch hoạt động trước
// đây nằm ở activity-schedule.json cạnh exe — gói build phải sinh ra nó, vận
// hành muốn đổi giờ Tống Kim thì sửa file rồi khởi động lại, mà bảng
// activity_schedule trong DB thì lại bị ghi đè mỗi lần đổi revision. Hai nguồn
// cho cùng một sự thật là một nguồn sai.
//
// Nay DB LÀ NGUỒN CHÍNH:
//
//	– bảng trống  → gieo hạt từ lịch mặc định NHÚNG SẴN trong exe (hoặc từ
//	  activity-schedule.json nếu ai đó cố tình đặt cạnh exe — đường dành cho dev);
//	– bảng có dữ liệu → đọc thẳng từ DB, KHÔNG ghi đè. Sửa giờ giấc bằng menu
//	  "LỊCH HOẠT ĐỘNG" của AutoStart là có hiệu lực ở lần khởi động sau.
//
// Lịch dựng từ DB vẫn đi qua đúng bộ kiểm tra như khi đọc file (timezone, đủ ba
// hoạt động bắt buộc, Validate của gsactivity): sửa sai trong DB thì bot TỪ
// CHỐI KHỞI ĐỘNG chứ không chạy với lịch hỏng.

//go:embed activity-schedule.default.json
var embeddedActivitySchedule []byte

// scheduleTimezoneConfigKey lưu timezone của lịch trong bot_config: bảng
// activity_schedule chỉ chứa từng mốc, còn timezone là thuộc tính của cả lịch.
const scheduleTimezoneConfigKey = "activity_schedule_timezone"

// scheduleRevisionConfigKey lưu revision của lần gieo hạt gần nhất.
const scheduleRevisionConfigKey = "activity_schedule_revision"

// seedScheduleIfEmpty gieo lịch vào bảng activity_schedule khi bảng còn trống.
// Trả về true nếu vừa gieo. Bảng có dữ liệu thì KHÔNG đụng vào: mọi chỉnh sửa
// của vận hành phải sống sót qua mọi lần build lại bot.
func seedScheduleIfEmpty(store *gamestate.Store, seed gsactivity.ScheduleConfig, source string) (bool, error) {
	if len(store.ActivityRules()) > 0 {
		return false, nil
	}
	rows, err := scheduleToRows(seed)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := store.ImportActivityRules(ctx, rows); err != nil {
		return false, err
	}
	store.SetConfig(scheduleRevisionConfigKey, strconv.FormatUint(seed.Revision, 10))
	store.SetConfig(scheduleTimezoneConfigKey, seed.Timezone)
	if err := store.ReloadActivityRules(ctx); err != nil {
		return false, err
	}
	fmt.Printf("GAMESTATE_SCHEDULE_SEED_OK source=%q revision=%d rows=%d\n",
		source, seed.Revision, len(rows))
	return true, nil
}

// scheduleToRows đổi lịch dạng JSON thành các dòng của bảng activity_schedule,
// kèm luật di chuyển mặc định theo code (botbehavior.DefaultActivityTravelRules).
func scheduleToRows(schedule gsactivity.ScheduleConfig) ([]gamestate.ActivityRuleRow, error) {
	rows := make([]gamestate.ActivityRuleRow, 0, 16)
	for _, activity := range schedule.Activities {
		rule := botbehavior.DefaultActivityTravelRules(string(activity.Activity))
		for _, occurrence := range activity.Occurrences {
			durationMinutes, err := durationToMinutes(occurrence.Duration)
			if err != nil {
				return nil, fmt.Errorf("activity %s/%s duration %q: %w",
					activity.Activity, occurrence.ID, occurrence.Duration, err)
			}
			transitionJSON := "{}"
			if occurrence.Transition != nil {
				data, marshalErr := json.Marshal(occurrence.Transition)
				if marshalErr != nil {
					return nil, fmt.Errorf("activity %s/%s transition: %w",
						activity.Activity, occurrence.ID, marshalErr)
				}
				transitionJSON = string(data)
			}
			rows = append(rows, gamestate.ActivityRuleRow{
				Activity:         string(activity.Activity),
				OccurrenceID:     occurrence.ID,
				Enabled:          activity.Enabled,
				Priority:         activity.Priority,
				Days:             append([]string(nil), occurrence.Days...),
				Dates:            append([]string(nil), occurrence.Dates...),
				DrainLead:        occurrence.DrainLead,
				ReserveLead:      occurrence.ReserveLead,
				StartTime:        occurrence.Start,
				DurationMinutes:  durationMinutes,
				TransitionJSON:   transitionJSON,
				PartyRequired:    rule.PartyRequired,
				AllowQiankun:     rule.AllowQiankun,
				AllowTeleport:    rule.AllowTeleport,
				AllowCarriage:    rule.AllowCarriage,
				AllowMount:       rule.AllowMount,
				AllowMountCombat: rule.AllowMountCombat,
				TravelMode:       rule.TravelMode,
			})
		}
	}
	return rows, nil
}

// scheduleFromRows dựng lại lịch từ các dòng trong DB. Gộp theo hoạt động, giữ
// nguyên thứ tự ổn định (theo tên hoạt động rồi mã mốc) để mọi lần khởi động
// đều cho cùng một cấu hình — chữ ký sha256 in ra log mới có ý nghĩa đối soát.
func scheduleFromRows(rows []gamestate.ActivityRuleRow, revision uint64, timezone string) (gsactivity.ScheduleConfig, error) {
	schedule := gsactivity.ScheduleConfig{Revision: revision, Timezone: timezone}
	order := make([]string, 0, 8)
	grouped := make(map[string]*gsactivity.ActivitySchedule, 8)
	sorted := append([]gamestate.ActivityRuleRow(nil), rows...)
	sort.Slice(sorted, func(left, right int) bool {
		if sorted[left].Activity != sorted[right].Activity {
			return sorted[left].Activity < sorted[right].Activity
		}
		return sorted[left].OccurrenceID < sorted[right].OccurrenceID
	})
	for _, row := range sorted {
		entry, seen := grouped[row.Activity]
		if !seen {
			entry = &gsactivity.ActivitySchedule{
				Activity: gsactivity.ActivityID(row.Activity),
				Enabled:  row.Enabled,
				Priority: row.Priority,
			}
			grouped[row.Activity] = entry
			order = append(order, row.Activity)
		}
		// enabled/priority là thuộc tính của cả hoạt động nhưng bảng lưu theo
		// từng mốc: chỉ cần MỘT mốc bật là hoạt động được coi là bật, đúng với
		// cách người sửa bảng nghĩ ("tắt mốc 22:50" chứ không phải "tắt Tống Kim").
		if row.Enabled {
			entry.Enabled = true
		}
		if row.Priority > entry.Priority {
			entry.Priority = row.Priority
		}
		var transition *gsactivity.TransitionSpec
		if trimmed := strings.TrimSpace(row.TransitionJSON); trimmed != "" && trimmed != "{}" {
			parsed := new(gsactivity.TransitionSpec)
			if err := json.Unmarshal([]byte(trimmed), parsed); err != nil {
				return gsactivity.ScheduleConfig{}, fmt.Errorf(
					"activity %s/%s transition_json: %w", row.Activity, row.OccurrenceID, err)
			}
			transition = parsed
		}
		entry.Occurrences = append(entry.Occurrences, gsactivity.OccurrenceSpec{
			ID:          row.OccurrenceID,
			Days:        append([]string(nil), row.Days...),
			Dates:       append([]string(nil), row.Dates...),
			Start:       row.StartTime,
			DrainLead:   row.DrainLead,
			ReserveLead: row.ReserveLead,
			Duration:    strconv.Itoa(row.DurationMinutes) + "m",
			Transition:  transition,
		})
	}
	for _, activity := range order {
		schedule.Activities = append(schedule.Activities, *grouped[activity])
	}
	return schedule, nil
}

// scheduleDigest là chữ ký của lịch đang dùng, in ra log để đối soát giữa các
// lần khởi động (thay cho sha256 của file trước đây).
func scheduleDigest(schedule gsactivity.ScheduleConfig) string {
	encoded, err := json.Marshal(schedule)
	if err != nil {
		return "unknown"
	}
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", sum[:])
}

// embeddedScheduleSeed parse lịch mặc định nhúng trong exe.
func embeddedScheduleSeed() (gsactivity.ScheduleConfig, error) {
	schedule, err := gsactivity.ParseScheduleJSON(embeddedActivitySchedule)
	if err != nil {
		return gsactivity.ScheduleConfig{}, fmt.Errorf("parse embedded activity schedule: %w", err)
	}
	return schedule, nil
}

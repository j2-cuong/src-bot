package main

import (
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

// TestScheduleRoundTripThroughRows kiểm tra bảng activity_schedule chứa ĐỦ một
// mốc lịch: hạt giống nhúng trong exe → các dòng DB → dựng lại lịch phải cho ra
// đúng từng mốc (ngày, giờ, thời lượng, transition, dates/lead). Mất mát ở đây
// nghĩa là DB không thể làm nguồn chính — bot sẽ chạy sai giờ sau lần restart
// đầu tiên mà không ai nhận ra.
func TestScheduleRoundTripThroughRows(t *testing.T) {
	seed, err := embeddedScheduleSeed()
	if err != nil {
		t.Fatalf("đọc lịch mặc định nhúng trong exe: %v", err)
	}

	rows, err := scheduleToRows(seed)
	if err != nil {
		t.Fatalf("đổi lịch thành dòng DB: %v", err)
	}
	rebuilt, err := scheduleFromRows(rows, seed.Revision, seed.Timezone)
	if err != nil {
		t.Fatalf("dựng lại lịch từ dòng DB: %v", err)
	}

	if rebuilt.Revision != seed.Revision || rebuilt.Timezone != seed.Timezone {
		t.Fatalf("revision/timezone lệch: %d/%q ≠ %d/%q",
			rebuilt.Revision, rebuilt.Timezone, seed.Revision, seed.Timezone)
	}

	original := indexOccurrences(seed)
	restored := indexOccurrences(rebuilt)
	if len(original) != len(restored) {
		t.Fatalf("số mốc lệch: %d ≠ %d", len(restored), len(original))
	}
	for key, want := range original {
		got, ok := restored[key]
		if !ok {
			t.Errorf("mất mốc %s", key)
			continue
		}
		if got.Start != want.Start {
			t.Errorf("%s: giờ bắt đầu %q ≠ %q", key, got.Start, want.Start)
		}
		if len(got.Days) != len(want.Days) {
			t.Errorf("%s: số ngày %d ≠ %d", key, len(got.Days), len(want.Days))
		}
		if len(got.Dates) != len(want.Dates) {
			t.Errorf("%s: số ngày dương lịch %d ≠ %d", key, len(got.Dates), len(want.Dates))
		}
		if got.DrainLead != want.DrainLead || got.ReserveLead != want.ReserveLead {
			t.Errorf("%s: lead lệch (%q/%q ≠ %q/%q)", key,
				got.DrainLead, got.ReserveLead, want.DrainLead, want.ReserveLead)
		}
		if (got.Transition == nil) != (want.Transition == nil) {
			t.Errorf("%s: transition mất/thừa", key)
			continue
		}
		if got.Transition != nil && *got.Transition != *want.Transition {
			t.Errorf("%s: transition lệch: %+v ≠ %+v", key, *got.Transition, *want.Transition)
		}
	}

	// Lịch dựng từ DB phải qua đúng bộ kiểm tra fail-closed lúc khởi động.
	if err := validateActivitySchedule(rebuilt, seed.Timezone, "test"); err != nil {
		t.Fatalf("lịch dựng lại không qua kiểm tra khởi động: %v", err)
	}
}

func indexOccurrences(schedule gsactivity.ScheduleConfig) map[string]gsactivity.OccurrenceSpec {
	result := make(map[string]gsactivity.OccurrenceSpec)
	for _, activity := range schedule.Activities {
		for _, occurrence := range activity.Occurrences {
			result[string(activity.Activity)+"/"+occurrence.ID] = occurrence
		}
	}
	return result
}

// TestScheduleFromRowsRejectsBrokenTransition: sửa tay trong DB làm hỏng JSON
// thì phải BÁO LỖI chứ không âm thầm bỏ qua transition (mất mốc chuẩn bị =
// bot vào trận muộn mà không có dấu vết).
func TestScheduleFromRowsRejectsBrokenTransition(t *testing.T) {
	seed, err := embeddedScheduleSeed()
	if err != nil {
		t.Fatalf("đọc lịch mặc định: %v", err)
	}
	rows, err := scheduleToRows(seed)
	if err != nil {
		t.Fatalf("đổi lịch thành dòng DB: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("lịch mặc định không có mốc nào")
	}
	rows[0].TransitionJSON = "{khong-phai-json}"
	if _, err := scheduleFromRows(rows, seed.Revision, seed.Timezone); err == nil {
		t.Fatal("transition_json hỏng mà vẫn dựng được lịch")
	}
}

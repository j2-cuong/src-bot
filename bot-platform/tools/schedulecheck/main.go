package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
)

const (
	maximumScheduleBytes    = 1 << 20
	minimumRolloutRevision  = 12
	productionScheduleZone  = "Asia/Bangkok"
	productionTongKimLength = "55m"
)

func main() {
	path := flag.String("file", "", "path to an activity schedule JSON file")
	eventRollout := flag.Bool("event-rollout", false, "require the production World Boss, Tong Kim, and BHD rollout")
	timezone := flag.String("timezone", "", "required schedule timezone")
	flag.Parse()
	if *path == "" {
		fatal("schedule file is required")
	}

	info, err := os.Stat(*path)
	if err != nil {
		fatal("stat schedule: %v", err)
	}
	if info.Size() > maximumScheduleBytes {
		fatal("schedule exceeds %d bytes", maximumScheduleBytes)
	}

	data, err := os.ReadFile(*path)
	if err != nil {
		fatal("read schedule: %v", err)
	}
	schedule, err := gsactivity.ParseScheduleJSON(data)
	if err != nil {
		fatal("invalid schedule: %v", err)
	}
	if *timezone != "" && schedule.Timezone != *timezone {
		fatal("schedule timezone %q does not match required %q", schedule.Timezone, *timezone)
	}
	if *eventRollout {
		if err := validateEventRollout(schedule); err != nil {
			fatal("invalid event rollout: %v", err)
		}
	}

	occurrences := 0
	for _, activity := range schedule.Activities {
		occurrences += len(activity.Occurrences)
	}
	fmt.Printf("SCHEDULE_OK revision=%d timezone=%q activities=%d occurrences=%d\n",
		schedule.Revision, schedule.Timezone, len(schedule.Activities), occurrences)
}

func validateEventRollout(schedule gsactivity.ScheduleConfig) error {
	if schedule.Revision < minimumRolloutRevision {
		return fmt.Errorf("schedule revision must be at least %d", minimumRolloutRevision)
	}
	if schedule.Timezone != productionScheduleZone {
		return fmt.Errorf("schedule timezone must be %q", productionScheduleZone)
	}

	required := map[gsactivity.ActivityID]*gsactivity.ActivitySchedule{
		gsactivity.ActivityWorldBoss:   nil,
		gsactivity.ActivityTongKim:     nil,
		gsactivity.ActivityBachHoDuong: nil,
	}
	for index := range schedule.Activities {
		activity := &schedule.Activities[index]
		if !activity.Enabled {
			continue
		}
		group := activity.Activity
		switch group {
		case gsactivity.ActivityWorldBoss55, gsactivity.ActivityWorldBoss75,
			gsactivity.ActivityWorldBoss95:
			group = gsactivity.ActivityWorldBoss
		}
		if _, tracked := required[group]; tracked && required[group] == nil {
			required[group] = activity
		}
	}
	for _, activity := range []gsactivity.ActivityID{
		gsactivity.ActivityTongKim,
		gsactivity.ActivityWorldBoss,
		gsactivity.ActivityBachHoDuong,
	} {
		if required[activity] == nil {
			return fmt.Errorf("required activity %q is not enabled", activity)
		}
	}

	tongKim := required[gsactivity.ActivityTongKim]
	worldBoss := required[gsactivity.ActivityWorldBoss]
	bhd := required[gsactivity.ActivityBachHoDuong]
	if !(bhd.Priority > tongKim.Priority && tongKim.Priority > worldBoss.Priority) {
		return fmt.Errorf("night priorities must satisfy BHD > TONG_KIM > WORLD_BOSS")
	}

	// These are native GameCenter signup times. Preparation is modeled as a
	// separate lead and must never move the authoritative signup clock.
	for _, contract := range []struct {
		id    string
		start string
	}{
		{id: "morning", start: "10:50"},
		{id: "evening", start: "20:50"},
		{id: "late", start: "22:50"},
	} {
		if err := requireNativeOccurrence(*tongKim, contract.id, contract.start,
			productionTongKimLength); err != nil {
			return err
		}
	}
	if err := requireNativeOccurrence(*bhd, "night", "22:00", "30m"); err != nil {
		return err
	}
	if err := requireNativeOccurrence(*worldBoss, "22-30", "22:30", "30m"); err != nil {
		return err
	}
	return validateGeneratedHandoffs(schedule)
}

func requireNativeOccurrence(activity gsactivity.ActivitySchedule, id, start, duration string) error {
	for _, occurrence := range activity.Occurrences {
		if occurrence.ID != id {
			continue
		}
		if occurrence.Start != start || occurrence.Duration != duration {
			return fmt.Errorf("activity %q occurrence %q must be native start=%s duration=%s",
				activity.Activity, id, start, duration)
		}
		if occurrence.Transition == nil {
			return fmt.Errorf("activity %q occurrence %q must use transition budgets",
				activity.Activity, id)
		}
		if !containsDaily(occurrence.Days) {
			return fmt.Errorf("activity %q occurrence %q must run DAILY", activity.Activity, id)
		}
		return nil
	}
	return fmt.Errorf("activity %q occurrence %q is required", activity.Activity, id)
}

func containsDaily(days []string) bool {
	for _, day := range days {
		if strings.EqualFold(strings.TrimSpace(day), "DAILY") {
			return true
		}
	}
	return false
}

func validateGeneratedHandoffs(schedule gsactivity.ScheduleConfig) error {
	location, err := schedule.ResolveLocation(nil)
	if err != nil {
		return err
	}
	from := time.Date(2024, time.January, 1, 0, 0, 0, 0, location)
	windows, err := schedule.BuildWindows(from, from.AddDate(0, 0, 8), location)
	if err != nil {
		return fmt.Errorf("generate full-week handoffs: %w", err)
	}

	day := time.Date(2024, time.January, 2, 0, 0, 0, 0, location)
	expected := []expectedWindow{
		{activity: gsactivity.ActivityTongKim, id: "evening", drain: "20:40", reserve: "20:50", admission: "21:03", end: "21:45"},
		{activity: gsactivity.ActivityBachHoDuong, id: "night", drain: "21:47", reserve: "21:52", admission: "22:00", end: "22:30"},
		{activity: gsactivity.ActivityWorldBoss, id: "22-30", drain: "22:31", reserve: "22:32", admission: "22:34", end: "23:00"},
		{activity: gsactivity.ActivityTongKim, id: "late", drain: "22:50", reserve: "22:50", admission: "23:03", end: "23:45"},
	}
	for _, want := range expected {
		if err := requireGeneratedWindow(windows, day, want, location); err != nil {
			return err
		}
	}

	selectedAtLateSignup, found := gsactivity.SelectWindow(windows,
		clockOn(day, "22:50", location))
	if !found || selectedAtLateSignup.Activity != gsactivity.ActivityTongKim ||
		!strings.HasSuffix(selectedAtLateSignup.OccurrenceID, ":late") {
		return fmt.Errorf("22:50 must select native late TONG_KIM signup for an unbound role")
	}
	return nil
}

type expectedWindow struct {
	activity  gsactivity.ActivityID
	id        string
	drain     string
	reserve   string
	admission string
	end       string
}

func requireGeneratedWindow(windows []gsactivity.Window, day time.Time, want expectedWindow,
	location *time.Location) error {

	occurrenceID := fmt.Sprintf("%s:%s:%s", want.activity, day.Format("20060102"), want.id)
	for _, window := range windows {
		if window.OccurrenceID != occurrenceID {
			continue
		}
		wantDrain := clockOn(day, want.drain, location)
		wantReserve := clockOn(day, want.reserve, location)
		wantAdmission := clockOn(day, want.admission, location)
		wantEnd := clockOn(day, want.end, location)
		if want.end < want.drain {
			wantEnd = wantEnd.AddDate(0, 0, 1)
		}
		if want.admission < want.drain {
			wantAdmission = wantAdmission.AddDate(0, 0, 1)
		}
		if !window.DrainAt.Equal(wantDrain) || !window.ReserveAt.Equal(wantReserve) ||
			!window.AdmissionUntil.Equal(wantAdmission) || !window.EndAt.Equal(wantEnd) {
			return fmt.Errorf("generated %s must be drain=%s reserve=%s admission=%s end=%s; got %s/%s/%s/%s",
				occurrenceID, want.drain, want.reserve, want.admission, want.end,
				window.DrainAt.Format("15:04"), window.ReserveAt.Format("15:04"),
				window.AdmissionUntil.Format("15:04"), window.EndAt.Format("15:04"))
		}
		return nil
	}
	return fmt.Errorf("generated occurrence %s is missing", occurrenceID)
}

func clockOn(day time.Time, value string, location *time.Location) time.Time {
	parsed, err := time.ParseInLocation("15:04", value, location)
	if err != nil {
		panic(err)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), parsed.Hour(), parsed.Minute(), 0, 0, location)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "SCHEDULE_ERROR "+format+"\n", args...)
	os.Exit(1)
}

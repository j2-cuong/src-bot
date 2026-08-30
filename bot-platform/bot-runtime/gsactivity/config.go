package gsactivity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// ScheduleConfig is the external, server-specific calendar model. It contains
// no built-in activity times. Callers may replace fields after decoding to
// apply environment overrides before generating windows.
type ScheduleConfig struct {
	Revision   uint64             `json:"revision"`
	Timezone   string             `json:"timezone,omitempty"`
	Activities []ActivitySchedule `json:"activities"`
}

type ActivitySchedule struct {
	Activity    ActivityID       `json:"activity"`
	Enabled     bool             `json:"enabled"`
	Priority    int              `json:"priority"`
	Occurrences []OccurrenceSpec `json:"occurrences"`
}

// OccurrenceSpec supports recurring weekdays, DAILY, explicit calendar dates,
// and multiple entries on the same day. Start and Duration describe the native
// server window. Transition derives the bot preparation phases and may delay a
// flexible admission without extending the native end time.
type OccurrenceSpec struct {
	ID          string          `json:"id"`
	Days        []string        `json:"days,omitempty"`
	Dates       []string        `json:"dates,omitempty"`
	Start       string          `json:"start"`
	DrainLead   string          `json:"drain_lead,omitempty"`
	ReserveLead string          `json:"reserve_lead,omitempty"`
	Duration    string          `json:"duration"`
	Transition  *TransitionSpec `json:"transition,omitempty"`
}

// TransitionSpec is an explicit handoff budget. Settle belongs between the
// previous native window and this occurrence; Prepare covers profile/team
// assembly; Admission and Travel are the time reserved after readiness is
// committed. MaxDelay is zero for fixed events and positive only when the
// server permits late admission.
type TransitionSpec struct {
	Settle          string `json:"settle"`
	Prepare         string `json:"prepare"`
	HandoffPrepare  string `json:"handoff_prepare"`
	Admission       string `json:"admission"`
	Travel          string `json:"travel"`
	MaxDelay        string `json:"max_delay"`
	AdmissionWindow string `json:"admission_window"`
	// Regroup là thời gian cần để RỜI hoạt động đang làm dở, về thôn/thành và
	// gom đủ tổ đội TRƯỚC khi bấm báo danh.
	//
	// Chỉ có nghĩa khi mốc này nối tiếp một hoạt động khác còn đang chạy. Nó
	// trừ ngược từ hạn báo danh: bot phải rời việc cũ chậm nhất tại
	// AdmissionUntil − Regroup, để phần còn lại vừa đủ đi về và báo danh.
	//
	// Để trống hoặc "0m" nghĩa là không cần gom: báo danh ngay tại chỗ.
	Regroup string `json:"regroup,omitempty"`
}

type compiledOccurrence struct {
	spec            OccurrenceSpec
	hour            int
	minute          int
	second          int
	drainLead       time.Duration
	reserveLead     time.Duration
	duration        time.Duration
	settle          time.Duration
	handoffPrepare  time.Duration
	maxDelay        time.Duration
	admissionWindow time.Duration
	regroup         time.Duration
	daily           bool
	weekdays        map[time.Weekday]struct{}
	dates           map[string]struct{}
}

const (
	maximumScheduleLead     = 7 * 24 * time.Hour
	maximumScheduleDuration = 7 * 24 * time.Hour
)

// ParseScheduleJSON decodes a strict JSON document. Unknown fields and trailing
// JSON values are rejected so misspelled policy cannot silently disable a gate.
func ParseScheduleJSON(data []byte) (ScheduleConfig, error) {
	return DecodeScheduleJSON(bytes.NewReader(data))
}

func DecodeScheduleJSON(reader io.Reader) (ScheduleConfig, error) {
	if reader == nil {
		return ScheduleConfig{}, errors.New("gsactivity: schedule reader is nil")
	}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var config ScheduleConfig
	if err := decoder.Decode(&config); err != nil {
		return ScheduleConfig{}, fmt.Errorf("gsactivity: decode schedule: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return ScheduleConfig{}, errors.New("gsactivity: schedule contains trailing JSON")
		}
		return ScheduleConfig{}, fmt.Errorf("gsactivity: decode trailing schedule data: %w", err)
	}
	if err := config.Validate(); err != nil {
		return ScheduleConfig{}, err
	}
	return config, nil
}

func (config ScheduleConfig) Validate() error {
	if config.Revision == 0 {
		return errors.New("gsactivity: schedule revision must be non-zero")
	}
	seenActivities := make(map[ActivityID]struct{}, len(config.Activities))
	for activityIndex, activity := range config.Activities {
		if !activity.Activity.Valid() {
			return fmt.Errorf("gsactivity: activities[%d] has invalid activity", activityIndex)
		}
		if _, duplicate := seenActivities[activity.Activity]; duplicate {
			return fmt.Errorf("gsactivity: duplicate activity %q", activity.Activity)
		}
		seenActivities[activity.Activity] = struct{}{}
		if activity.Enabled && len(activity.Occurrences) == 0 {
			return fmt.Errorf("gsactivity: enabled activity %q has no occurrences", activity.Activity)
		}
		if len(activity.Occurrences) > 64 {
			return fmt.Errorf("gsactivity: activity %q has too many occurrences", activity.Activity)
		}
		seenOccurrences := make(map[string]struct{}, len(activity.Occurrences))
		for occurrenceIndex, occurrence := range activity.Occurrences {
			compiled, err := compileOccurrence(occurrence)
			if err != nil {
				return fmt.Errorf("gsactivity: activities[%d].occurrences[%d]: %w", activityIndex, occurrenceIndex, err)
			}
			if _, duplicate := seenOccurrences[compiled.spec.ID]; duplicate {
				return fmt.Errorf("gsactivity: duplicate occurrence id %q for activity %q", compiled.spec.ID, activity.Activity)
			}
			seenOccurrences[compiled.spec.ID] = struct{}{}
		}
	}
	if config.Timezone != "" {
		if _, err := time.LoadLocation(config.Timezone); err != nil {
			return fmt.Errorf("gsactivity: load timezone %q: %w", config.Timezone, err)
		}
	}
	return nil
}

// ResolveLocation uses the caller-supplied override first, then the JSON
// timezone. It never falls back to time.Local because server calendars must be
// explicit.
func (config ScheduleConfig) ResolveLocation(override *time.Location) (*time.Location, error) {
	if override != nil {
		return override, nil
	}
	if strings.TrimSpace(config.Timezone) == "" {
		return nil, errors.New("gsactivity: schedule timezone is required")
	}
	location, err := time.LoadLocation(config.Timezone)
	if err != nil {
		return nil, fmt.Errorf("gsactivity: load timezone %q: %w", config.Timezone, err)
	}
	return location, nil
}

// BuildWindows expands the external calendar over [from, to). The range and
// timezone are caller-controlled, so this package never consults the host clock
// or embeds production dates.
func (config ScheduleConfig) BuildWindows(from, to time.Time, locationOverride *time.Location) ([]Window, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, errors.New("gsactivity: invalid window generation range")
	}
	location, err := config.ResolveLocation(locationOverride)
	if err != nil {
		return nil, err
	}
	from = from.In(location)
	to = to.In(location)
	lookbackDays, err := config.calendarLookbackDays()
	if err != nil {
		return nil, err
	}
	lookaheadDays, err := config.calendarLookaheadDays()
	if err != nil {
		return nil, err
	}
	day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, location).AddDate(0, 0, -lookbackDays)
	endDay := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, location).AddDate(0, 0, lookaheadDays)
	plans := make([]plannedWindow, 0)
	for !day.After(endDay) {
		dateKey := day.Format("2006-01-02")
		for _, activity := range config.Activities {
			if !activity.Enabled {
				continue
			}
			for _, occurrence := range activity.Occurrences {
				compiled, compileErr := compileOccurrence(occurrence)
				if compileErr != nil {
					return nil, compileErr
				}
				if !compiled.matches(day.Weekday(), dateKey) {
					continue
				}
				startAt := time.Date(day.Year(), day.Month(), day.Day(), compiled.hour, compiled.minute, compiled.second, 0, location)
				window := Window{
					Activity:         activity.Activity,
					OccurrenceID:     fmt.Sprintf("%s:%s:%s", activity.Activity, day.Format("20060102"), compiled.spec.ID),
					DrainAt:          startAt.Add(-compiled.drainLead),
					ReserveAt:        startAt.Add(-compiled.reserveLead),
					EndAt:            startAt.Add(compiled.duration),
					Priority:         activity.Priority,
					ScheduleRevision: config.Revision,
					Origin:           WindowConfigured,
				}
				if compiled.spec.Transition != nil {
					window.AdmissionUntil = window.ReserveAt.Add(compiled.admissionWindow)
					window.Regroup = compiled.regroup
				}
				plans = append(plans, plannedWindow{window: window, startAt: startAt,
					settle: compiled.settle, handoffPrepare: compiled.handoffPrepare,
					maxDelay: compiled.maxDelay, hasTransition: compiled.spec.Transition != nil})
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	windows, err := resolveTransitionPlans(plans)
	if err != nil {
		return nil, err
	}
	filtered := windows[:0]
	for _, window := range windows {
		if window.EndAt.After(from) && window.DrainAt.Before(to) {
			filtered = append(filtered, window)
		}
	}
	return filtered, nil
}

type plannedWindow struct {
	window         Window
	startAt        time.Time
	settle         time.Duration
	handoffPrepare time.Duration
	maxDelay       time.Duration
	hasTransition  bool
}

// resolveTransitionPlans applies handoff budgets only between native windows
// that do not overlap. Overlapping windows are competing activities: priority
// selects an unbound role, while an existing authoritative binding keeps its
// role until release. Statically serializing those windows would incorrectly
// move a native signup time such as Tống Kim 22:50.
func resolveTransitionPlans(plans []plannedWindow) ([]Window, error) {
	sort.Slice(plans, func(left, right int) bool {
		if !plans[left].startAt.Equal(plans[right].startAt) {
			return plans[left].startAt.Before(plans[right].startAt)
		}
		if plans[left].window.Priority != plans[right].window.Priority {
			return plans[left].window.Priority > plans[right].window.Priority
		}
		return plans[left].window.OccurrenceID < plans[right].window.OccurrenceID
	})
	resolved := make([]Window, 0, len(plans))
	for _, plan := range plans {
		window := plan.window
		previous, found := latestCompletedPredecessor(resolved, plan.startAt)
		if plan.hasTransition && found {
			handoffDrain := previous.EndAt.Add(plan.settle)
			handoffReserve := handoffDrain.Add(plan.handoffPrepare)
			if window.DrainAt.Before(handoffDrain) {
				window.DrainAt = handoffDrain
			}
			if window.ReserveAt.Before(handoffReserve) {
				delay := handoffReserve.Sub(window.ReserveAt)
				if delay > plan.maxDelay {
					return nil, fmt.Errorf("gsactivity: transition %s -> %s needs delay %s but max_delay is %s",
						previous.OccurrenceID, window.OccurrenceID, delay, plan.maxDelay)
				}
				if !window.AdmissionUntil.IsZero() {
					window.AdmissionUntil = window.AdmissionUntil.Add(delay)
				}
				window.ReserveAt = handoffReserve
			}
		}
		if err := window.Validate(); err != nil {
			return nil, fmt.Errorf("gsactivity: resolved occurrence %s: %w", window.OccurrenceID, err)
		}
		resolved = append(resolved, window)
	}
	return resolved, nil
}

func latestCompletedPredecessor(windows []Window, nativeStart time.Time) (Window, bool) {
	var selected Window
	found := false
	for _, window := range windows {
		if window.EndAt.After(nativeStart) {
			continue
		}
		if !found || window.EndAt.After(selected.EndAt) ||
			(window.EndAt.Equal(selected.EndAt) && window.Priority > selected.Priority) {
			selected = window
			found = true
		}
	}
	return selected, found
}

func (config ScheduleConfig) calendarLookbackDays() (int, error) {
	maxSpan := time.Duration(0)
	for _, activity := range config.Activities {
		if !activity.Enabled {
			continue
		}
		for _, occurrence := range activity.Occurrences {
			compiled, err := compileOccurrence(occurrence)
			if err != nil {
				return 0, err
			}
			if compiled.duration > maxSpan {
				maxSpan = compiled.duration
			}
			if compiled.drainLead > maxSpan {
				maxSpan = compiled.drainLead
			}
			if compiled.maxDelay > maxSpan {
				maxSpan = compiled.maxDelay
			}
		}
	}
	return int(maxSpan/(24*time.Hour)) + 1, nil
}

func (config ScheduleConfig) calendarLookaheadDays() (int, error) {
	maxLead := time.Duration(0)
	for _, activity := range config.Activities {
		if !activity.Enabled {
			continue
		}
		for _, occurrence := range activity.Occurrences {
			compiled, err := compileOccurrence(occurrence)
			if err != nil {
				return 0, err
			}
			if compiled.drainLead > maxLead {
				maxLead = compiled.drainLead
			}
		}
	}
	return int(maxLead/(24*time.Hour)) + 1, nil
}

func compileOccurrence(spec OccurrenceSpec) (compiledOccurrence, error) {
	compiled := compiledOccurrence{spec: spec, weekdays: make(map[time.Weekday]struct{}), dates: make(map[string]struct{})}
	compiled.spec.ID = strings.TrimSpace(compiled.spec.ID)
	if compiled.spec.ID == "" {
		return compiled, errors.New("occurrence id is required")
	}
	var err error
	compiled.hour, compiled.minute, compiled.second, err = parseClock(spec.Start)
	if err != nil {
		return compiled, err
	}
	if spec.Transition != nil {
		if strings.TrimSpace(spec.DrainLead) != "" || strings.TrimSpace(spec.ReserveLead) != "" {
			return compiled, errors.New("transition cannot be combined with drain_lead or reserve_lead")
		}
		var prepare, admission, travel time.Duration
		if compiled.settle, err = parseTransitionDuration("settle", spec.Transition.Settle); err != nil {
			return compiled, err
		}
		if prepare, err = parseTransitionDuration("prepare", spec.Transition.Prepare); err != nil {
			return compiled, err
		}
		if compiled.handoffPrepare, err = parseTransitionDuration("handoff_prepare", spec.Transition.HandoffPrepare); err != nil {
			return compiled, err
		}
		if admission, err = parseTransitionDuration("admission", spec.Transition.Admission); err != nil {
			return compiled, err
		}
		if travel, err = parseTransitionDuration("travel", spec.Transition.Travel); err != nil {
			return compiled, err
		}
		if compiled.maxDelay, err = parseTransitionDuration("max_delay", spec.Transition.MaxDelay); err != nil {
			return compiled, err
		}
		if compiled.admissionWindow, err = parseTransitionDuration("admission_window", spec.Transition.AdmissionWindow); err != nil {
			return compiled, err
		}
		if strings.TrimSpace(spec.Transition.Regroup) != "" {
			if compiled.regroup, err = parseTransitionDuration("regroup", spec.Transition.Regroup); err != nil {
				return compiled, err
			}
		}
		// Gom quân không được ăn hết cửa nhận báo danh: rời việc cũ ở
		// AdmissionUntil − Regroup mà mốc đó đã trôi qua ReserveAt thì mốc này
		// không bao giờ báo danh kịp.
		if compiled.regroup > compiled.admissionWindow {
			return compiled, fmt.Errorf("regroup %s exceeds admission_window %s",
				compiled.regroup, compiled.admissionWindow)
		}
		compiled.reserveLead = admission + travel
		compiled.drainLead = prepare + compiled.reserveLead
	} else {
		if compiled.drainLead, err = time.ParseDuration(strings.TrimSpace(spec.DrainLead)); err != nil {
			return compiled, fmt.Errorf("invalid drain_lead: %w", err)
		}
		if compiled.reserveLead, err = time.ParseDuration(strings.TrimSpace(spec.ReserveLead)); err != nil {
			return compiled, fmt.Errorf("invalid reserve_lead: %w", err)
		}
	}
	if compiled.duration, err = time.ParseDuration(strings.TrimSpace(spec.Duration)); err != nil {
		return compiled, fmt.Errorf("invalid duration: %w", err)
	}
	if compiled.drainLead < 0 || compiled.reserveLead < 0 || compiled.settle < 0 ||
		compiled.handoffPrepare < 0 ||
		compiled.maxDelay < 0 || compiled.admissionWindow < 0 || compiled.regroup < 0 ||
		compiled.duration <= 0 {
		return compiled, errors.New("leads must be non-negative and duration must be positive")
	}
	if compiled.drainLead > maximumScheduleLead || compiled.reserveLead > maximumScheduleLead ||
		compiled.settle > maximumScheduleLead || compiled.handoffPrepare > maximumScheduleLead ||
		compiled.maxDelay > maximumScheduleLead || compiled.admissionWindow > maximumScheduleLead {
		return compiled, fmt.Errorf("lead exceeds maximum %s", maximumScheduleLead)
	}
	if compiled.duration > maximumScheduleDuration {
		return compiled, fmt.Errorf("duration exceeds maximum %s", maximumScheduleDuration)
	}
	if compiled.drainLead < compiled.reserveLead {
		return compiled, errors.New("drain_lead must be greater than or equal to reserve_lead")
	}
	for _, rawDay := range spec.Days {
		day := strings.ToUpper(strings.TrimSpace(rawDay))
		if day == "DAILY" {
			compiled.daily = true
			continue
		}
		weekday, ok := parseWeekday(day)
		if !ok {
			return compiled, fmt.Errorf("invalid weekday %q", rawDay)
		}
		compiled.weekdays[weekday] = struct{}{}
	}
	for _, rawDate := range spec.Dates {
		date := strings.TrimSpace(rawDate)
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return compiled, fmt.Errorf("invalid date %q: %w", rawDate, err)
		}
		compiled.dates[date] = struct{}{}
	}
	if !compiled.daily && len(compiled.weekdays) == 0 && len(compiled.dates) == 0 {
		return compiled, errors.New("at least one day selector or explicit date is required")
	}
	return compiled, nil
}

func parseTransitionDuration(field, value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, fmt.Errorf("transition.%s is required", field)
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid transition.%s: %w", field, err)
	}
	return duration, nil
}

func (compiled compiledOccurrence) matches(weekday time.Weekday, date string) bool {
	if compiled.daily {
		return true
	}
	if _, ok := compiled.weekdays[weekday]; ok {
		return true
	}
	_, ok := compiled.dates[date]
	return ok
}

func parseClock(value string) (hour, minute, second int, err error) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{"15:04", "15:04:05"} {
		parsed, parseErr := time.Parse(layout, value)
		if parseErr == nil {
			return parsed.Hour(), parsed.Minute(), parsed.Second(), nil
		}
	}
	return 0, 0, 0, fmt.Errorf("invalid start time %q; use HH:MM or HH:MM:SS", value)
}

func parseWeekday(value string) (time.Weekday, bool) {
	switch value {
	case "SUN", "SUNDAY":
		return time.Sunday, true
	case "MON", "MONDAY":
		return time.Monday, true
	case "TUE", "TUESDAY":
		return time.Tuesday, true
	case "WED", "WEDNESDAY":
		return time.Wednesday, true
	case "THU", "THURSDAY":
		return time.Thursday, true
	case "FRI", "FRIDAY":
		return time.Friday, true
	case "SAT", "SATURDAY":
		return time.Saturday, true
	default:
		return 0, false
	}
}

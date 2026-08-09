package gsactivity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
// and multiple entries on the same day. Start is the nominal event time;
// leads derive the two schedule-only gates before it.
type OccurrenceSpec struct {
	ID          string   `json:"id"`
	Days        []string `json:"days,omitempty"`
	Dates       []string `json:"dates,omitempty"`
	Start       string   `json:"start"`
	DrainLead   string   `json:"drain_lead"`
	ReserveLead string   `json:"reserve_lead"`
	Duration    string   `json:"duration"`
}

type compiledOccurrence struct {
	spec        OccurrenceSpec
	hour        int
	minute      int
	second      int
	drainLead   time.Duration
	reserveLead time.Duration
	duration    time.Duration
	daily       bool
	weekdays    map[time.Weekday]struct{}
	dates       map[string]struct{}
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
	windows := make([]Window, 0)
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
				if window.EndAt.After(from) && window.DrainAt.Before(to) {
					windows = append(windows, window)
				}
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return windows, nil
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
	if compiled.drainLead, err = time.ParseDuration(strings.TrimSpace(spec.DrainLead)); err != nil {
		return compiled, fmt.Errorf("invalid drain_lead: %w", err)
	}
	if compiled.reserveLead, err = time.ParseDuration(strings.TrimSpace(spec.ReserveLead)); err != nil {
		return compiled, fmt.Errorf("invalid reserve_lead: %w", err)
	}
	if compiled.duration, err = time.ParseDuration(strings.TrimSpace(spec.Duration)); err != nil {
		return compiled, fmt.Errorf("invalid duration: %w", err)
	}
	if compiled.drainLead < 0 || compiled.reserveLead < 0 || compiled.duration <= 0 {
		return compiled, errors.New("leads must be non-negative and duration must be positive")
	}
	if compiled.drainLead > maximumScheduleLead || compiled.reserveLead > maximumScheduleLead {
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

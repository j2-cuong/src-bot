package botbehavior

import (
	"strings"
	"time"
)

// AuthoritativeClockEnabled reports whether any feature needs the shared GS
// daytime reducer. ServerClockEnabled is the normalized runtime value; the
// phase-specific values keep direct Config construction backward compatible.
func (config Config) AuthoritativeClockEnabled() bool {
	return config.ServerClockEnabled || config.Phase7ClockEnabled || config.Phase8ClockEnabled
}

func (config Config) AuthoritativeClockTimezone() string {
	if value := strings.TrimSpace(config.ServerClockTimezone); value != "" {
		return value
	}
	if config.Phase8ClockEnabled {
		if value := strings.TrimSpace(config.Phase8ClockTimezone); value != "" {
			return value
		}
	}
	return strings.TrimSpace(config.Phase7ScheduleTimezone)
}

func (config Config) AuthoritativeClockScope() string {
	if value := strings.TrimSpace(config.ServerClockScope); value != "" {
		return value
	}
	return strings.TrimSpace(config.Phase7ClockScope)
}

func (config Config) AuthoritativeClockRefreshInterval() time.Duration {
	if config.ServerClockRefreshInterval > 0 {
		return config.ServerClockRefreshInterval
	}
	return config.Phase7ClockRefreshInterval
}

func (config Config) AuthoritativeClockStaleAfter() time.Duration {
	if config.ServerClockStaleAfter > 0 {
		return config.ServerClockStaleAfter
	}
	return config.Phase7ClockStaleAfter
}

func (config Config) AuthoritativeClockDiscontinuityLimit() time.Duration {
	if config.ServerClockDiscontinuityLimit >= 0 {
		return config.ServerClockDiscontinuityLimit
	}
	return config.Phase7ClockDiscontinuityLimit
}

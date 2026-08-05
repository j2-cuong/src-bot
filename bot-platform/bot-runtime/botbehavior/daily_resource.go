package botbehavior

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
)

// DailyResourceController lets only the configured leader request the daily
// party grant. The GameServer revalidates the live party and owns the durable
// once-per-day ledger.
type DailyResourceController struct {
	config     Config
	log        *botlog.Logger
	operations AdminOperations
	limiter    *OperationLimiter
	team       *TeamState
	role       string

	pendingID string
	nextTry   time.Time
	retries   int
	done      bool
	day       string
	clock     func() time.Time
	ledgerAt  time.Time
}

const (
	dailyRetryBase  = 30 * time.Second
	dailyRetryCap   = 30 * time.Minute
	dailyLedgerPoll = 2 * time.Second
)

type dailyResourceLedger interface {
	DailyResourceGranted(team uint16, role string, now time.Time) bool
}

func NewDailyResourceController(config Config, log *botlog.Logger, operations AdminOperations,
	limiter *OperationLimiter, team *TeamState, role string) *DailyResourceController {
	return &DailyResourceController{
		config: config, log: log, operations: operations, limiter: limiter, team: team, role: role,
		clock: time.Now,
	}
}

func (controller *DailyResourceController) Tick(now time.Time) {
	controller.refreshDay(now)
	controller.refreshLedger(now)
	if !controller.config.EnableDailyPartyResource || controller.operations == nil ||
		controller.config.TeamNumber == 0 || controller.config.TeamPosition != 1 || controller.done {
		return
	}
	if controller.pendingID != "" {
		status, detail, found := controller.operations.OperationStatus(controller.pendingID)
		if !found {
			return
		}
		controller.log.Event("DAILY_RESOURCE_RESULT", "request_id", controller.pendingID,
			"status", status, "detail", detail)
		controller.pendingID = ""
		if status == "OK" {
			controller.done = true
			controller.retries = 0
			return
		}
		if dailyResourceTerminal(detail) {
			controller.done = true
			controller.log.Event("DAILY_RESOURCE_STOPPED_FOR_DAY", "detail", detail,
				"day", controller.day)
			return
		}
		controller.scheduleRetry(now, detail)
		return
	}
	if !controller.nextTry.IsZero() && now.Before(controller.nextTry) {
		return
	}
	if !controller.team.InTeam() || len(controller.team.MemberNames()) < 2 {
		return
	}
	if !allowItemAction(controller.limiter, now) {
		return
	}
	requestID, err := controller.operations.RequestPartyDailyResource(
		controller.role, controller.config.TeamNumber, now)
	if err != nil {
		controller.log.Error("DAILY_RESOURCE_REQUEST_FAIL", "error", err)
		controller.scheduleRetry(now, "request_failed")
		return
	}
	controller.pendingID = requestID
	controller.log.Event("DAILY_RESOURCE_REQUESTED", "request_id", requestID,
		"team_number", controller.config.TeamNumber)
}

func (controller *DailyResourceController) Done() bool { return controller.done }

func (controller *DailyResourceController) Active() bool {
	return controller != nil && controller.pendingID != ""
}

func (controller *DailyResourceController) CanRequest() bool {
	if controller == nil {
		return false
	}
	now := controller.currentTime()
	controller.refreshDay(now)
	controller.refreshLedger(now)
	return controller.operations != nil && controller.config.TeamPosition == 1 && controller.canReceive()
}

func (controller *DailyResourceController) CanReceive() bool {
	if controller == nil {
		return false
	}
	now := controller.currentTime()
	controller.refreshDay(now)
	controller.refreshLedger(now)
	return controller.canReceive()
}

func (controller *DailyResourceController) canReceive() bool {
	return controller.config.EnableDailyPartyResource &&
		controller.config.TeamNumber != 0 && controller.config.TeamPosition >= 1 &&
		controller.config.TeamPosition <= 6 && !controller.done && controller.team != nil &&
		controller.team.InTeam() && len(controller.team.MemberNames()) >= 2
}

func (controller *DailyResourceController) currentTime() time.Time {
	if controller.clock != nil {
		return controller.clock()
	}
	return time.Now()
}

func (controller *DailyResourceController) refreshDay(now time.Time) {
	day := now.Format("20060102")
	if controller.day == day {
		return
	}
	controller.day = day
	controller.pendingID = ""
	controller.nextTry = time.Time{}
	controller.retries = 0
	controller.done = false
	controller.ledgerAt = time.Time{}
}

func (controller *DailyResourceController) refreshLedger(now time.Time) {
	if controller == nil || controller.done || controller.operations == nil ||
		controller.config.TeamNumber == 0 || controller.role == "" ||
		!controller.ledgerAt.IsZero() && now.Sub(controller.ledgerAt) < dailyLedgerPoll {
		return
	}
	controller.ledgerAt = now
	ledger, ok := controller.operations.(dailyResourceLedger)
	if !ok || !ledger.DailyResourceGranted(controller.config.TeamNumber, controller.role, now) {
		return
	}
	controller.pendingID = ""
	controller.nextTry = time.Time{}
	controller.retries = 0
	controller.done = true
	if controller.log != nil {
		controller.log.Event("DAILY_RESOURCE_LEDGER_CONFIRMED", "day", controller.day,
			"team_number", controller.config.TeamNumber)
	}
}

func (controller *DailyResourceController) scheduleRetry(now time.Time, detail string) {
	controller.retries++
	delay := dailyResourceRetryDelay(controller.retries, controller.role, controller.config.TeamNumber)
	controller.nextTry = now.Add(delay)
	controller.log.Event("DAILY_RESOURCE_RETRY_SCHEDULED", "detail", detail,
		"attempt", controller.retries, "retry_seconds", int(delay.Seconds()))
}

func dailyResourceTerminal(detail string) bool {
	return detail == "configured_leader_mismatch" ||
		strings.HasPrefix(detail, "daily_member_state_ambiguous")
}

func dailyResourceRetryDelay(attempt int, role string, team uint16) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := dailyRetryBase
	for retry := 1; retry < attempt; retry++ {
		if delay >= dailyRetryCap/2 {
			delay = dailyRetryCap
			break
		}
		delay *= 2
	}
	if delay >= dailyRetryCap {
		return dailyRetryCap
	}

	// Stable per-party jitter avoids all leaders retrying on the same second.
	hash := uint32(2166136261)
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	hash ^= uint32(team)
	hash *= 16777619
	hash ^= uint32(attempt)

	windowSeconds := uint32((delay / 10) / time.Second)
	if windowSeconds > 0 {
		delay += time.Duration(hash%(windowSeconds+1)) * time.Second
	}
	if delay > dailyRetryCap {
		return dailyRetryCap
	}
	return delay
}

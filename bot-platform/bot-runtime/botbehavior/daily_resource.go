package botbehavior

import (
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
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
	character  *gschar.Tracker
	role       string

	pendingID                  string
	pendingSince               time.Time
	nextTry                    time.Time
	retries                    int
	done                       bool
	confirmed                  bool
	day                        string
	clock                      func() time.Time
	ledgerAt                   time.Time
	receiptOK                  bool
	receiptID                  string
	gatherBaseline             uint64
	makeBaseline               uint64
	requireNewResourceRevision bool
	// requiredPartySize là cỡ tổ đội mà GameServer thật sự đòi cho tổ đội này,
	// học được từ chính câu trả lời party_size_mismatch:<đang có>:<cần>.
	// 0 nghĩa là chưa học được, khi đó dùng dailyResourceDefaultPartySize.
	requiredPartySize int
}

const (
	dailyRetryBase  = 30 * time.Second
	dailyRetryCap   = 30 * time.Minute
	dailyLedgerPoll = 2 * time.Second
	// dailyResourceDefaultPartySize là cỡ tổ đội đầy đủ của bảng tài khoản.
	// Cùng con số với formationTeamSize và phase6BuffPartyTeamSize, và cũng là
	// trần mà chính script server áp (nMemberCount > 6 là từ chối).
	dailyResourceDefaultPartySize = 6
)

type dailyResourceLedger interface {
	DailyResourceGranted(team uint16, role string, now time.Time) bool
}

func NewDailyResourceController(config Config, log *botlog.Logger, operations AdminOperations,
	limiter *OperationLimiter, team *TeamState, role string, character ...*gschar.Tracker) *DailyResourceController {
	var tracker *gschar.Tracker
	if len(character) != 0 {
		tracker = character[0]
	}
	return &DailyResourceController{
		config: config, log: log, operations: operations, limiter: limiter, team: team, role: role,
		character: tracker, clock: time.Now,
	}
}

// expectedPartySize trả về số người tối thiểu phải có mặt trước khi hỏi server.
func (controller *DailyResourceController) expectedPartySize() int {
	if controller != nil && controller.requiredPartySize > 0 {
		return controller.requiredPartySize
	}
	return dailyResourceDefaultPartySize
}

// learnRequiredPartySize đọc cỡ đội bắt buộc từ câu từ chối của server.
//
// Mặc định 6 đúng cho mọi tổ đội của bảng tài khoản hiện tại, nhưng một tổ đội
// được cấu hình nhỏ hơn thì cổng cứng 6 sẽ khoá vĩnh viễn phần thưởng của nó.
// Lấy con số ngay từ miệng server là cách duy nhất không phải đoán: sau ĐÚNG
// một lần bị từ chối, bot biết chính xác phải chờ bao nhiêu người.
func (controller *DailyResourceController) learnRequiredPartySize(detail string) {
	if controller == nil {
		return
	}
	const prefix = "party_size_mismatch:"
	if !strings.HasPrefix(detail, prefix) {
		return
	}
	parts := strings.Split(strings.TrimPrefix(detail, prefix), ":")
	if len(parts) < 2 {
		return
	}
	want, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || want < 1 || want > dailyResourceDefaultPartySize {
		return
	}
	if controller.requiredPartySize == want {
		return
	}
	controller.requiredPartySize = want
	controller.log.Event("DAILY_RESOURCE_PARTY_SIZE_LEARNED",
		"team_number", controller.config.TeamNumber, "required", want)
}

func (controller *DailyResourceController) Tick(now time.Time) {
	if controller.Reconcile(now) {
		return
	}
	// A successful receipt or durable ledger entry must be reconciled against
	// the resource snapshot before another request can be considered.
	if controller.receiptOK {
		return
	}
	if controller.operations == nil ||
		controller.config.TeamNumber == 0 || controller.config.TeamPosition != 1 || controller.done {
		return
	}
	if controller.pendingID != "" {
		status, detail, tracking := inspectAdminOperation(controller.operations, controller.pendingID)
		if tracking != adminOperationTrackingReceipt {
			// Hạn chót áp cho MỌI trạng thái không phải biên nhận: một request
			// đứng ở Pending, hoặc Unknown vì cầu nối thiếu
			// AdminOperationPendingReader, thì nhánh chỉ-bắt-Missing không bao giờ
			// hết hạn và cả chuỗi chế đồ đỗ ở daily_resource_dependency.
			if controller.config.AdminRequestWait > 0 &&
				now.Sub(controller.pendingSince) >= controller.config.AdminRequestWait {
				requestID := controller.pendingID
				waited := int(now.Sub(controller.pendingSince).Seconds())
				controller.pendingID = ""
				controller.pendingSince = time.Time{}
				controller.log.Event("DAILY_RESOURCE_RECEIPT_TIMEOUT", "request_id", requestID,
					"tracking", int(tracking), "waited_seconds", waited)
				controller.scheduleRetry(now, "receipt_timeout")
			}
			return
		}
		requestID := controller.pendingID
		controller.log.Event("DAILY_RESOURCE_RESULT", "request_id", requestID,
			"status", status, "detail", detail)
		controller.pendingID = ""
		controller.pendingSince = time.Time{}
		if status == "OK" {
			controller.receiptOK = true
			controller.receiptID = requestID
			// The authoritative ledger may already contain today's grant when a
			// reconnect races another GameServer's completed request. That result
			// performs no new resource mutation, so no post-request revision can
			// arrive; the settled current snapshot is the state to confirm.
			if detail == "already_granted_today" {
				controller.requireNewResourceRevision = false
			}
			controller.retries = 0
			return
		}
		controller.learnRequiredPartySize(detail)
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
	// Chỉ hỏi khi tổ đội đã ĐỦ người. Server đòi nMemberCount == ConfiguredTeamSize
	// và trả về party_size_mismatch nếu lệch, nên bắn sớm là ném đi một vòng
	// round-trip chắc chắn hỏng rồi hẹn thử lại — đúng cái vòng mà log
	// 24/08/2026 ghi được: 36 REJECTED / 50 lệnh PARTY_DAILY_RESOURCE (72%),
	// toàn bộ là party_size_mismatch:2..5:6.
	if controller.team == nil || !controller.team.InTeam() ||
		len(controller.team.MemberNames()) < controller.expectedPartySize() {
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
	controller.pendingSince = now
	if controller.character != nil && !controller.requireNewResourceRevision {
		controller.gatherBaseline, controller.makeBaseline = controller.character.ResourceRevisions()
		controller.requireNewResourceRevision = true
	}
	controller.log.Event("DAILY_RESOURCE_REQUESTED", "request_id", requestID,
		"team_number", controller.config.TeamNumber)
}

// Reconcile observes durable ledger and character snapshots without issuing a
// new operation. Bot.Tick calls it before ServerSnapshotBuilder.Capture so the
// snapshot builder remains a pure read of controller state.
func (controller *DailyResourceController) Reconcile(now time.Time) bool {
	if controller == nil {
		return false
	}
	controller.refreshDay(now)
	controller.refreshLedger(now)
	return controller.confirmResourceSnapshot()
}

func (controller *DailyResourceController) Done() bool { return controller.confirmed }

func (controller *DailyResourceController) Active() bool {
	return controller != nil && (controller.pendingID != "" || controller.receiptOK)
}

func (controller *DailyResourceController) InFlight() bool {
	return controller != nil && controller.pendingID != ""
}

func (controller *DailyResourceController) AwaitingSnapshot() bool {
	return controller != nil && controller.receiptOK && !controller.confirmed
}

// CanRequest phải hỏi ĐÚNG những gì Tick sẽ hỏi, kể cả cỡ tổ đội.
//
// Bản cũ chỉ đòi canReceive() (từ 2 người trở lên) trong khi Tick đòi đủ
// expectedPartySize() (mặc định 6). Hai thước đo lệch nhau sinh ra livelock:
// bộ điều phối đọc CanRequest thấy true nên đặt task về READY, bước chạy vào
// Tick thấy PT chưa đủ người nên lặng lẽ quay ra, controllerStepResult lại trả
// READY, và vòng đó quay mãi.
//
// Đo trên log 24/08/2026: ShaoKahn (char d3e6adc60094) sinh 9.865 lượt
// TASK_STATE_CHANGE của CLAIM_DAILY_ENERGY trong mười tám phút, tất cả đều là
// READY -> READY với hai lý do thay nhau daily_resource_request_allowed /
// daily_resource_step_complete. Tổ đội của nó không bao giờ đủ người vì các
// thành viên nằm trên GameServer vừa sập.
func (controller *DailyResourceController) CanRequest() bool {
	if controller == nil {
		return false
	}
	now := controller.currentTime()
	return controller.operations != nil && controller.config.TeamPosition == 1 && controller.canReceive() &&
		controller.PartyReady() &&
		(controller.nextTry.IsZero() || !now.Before(controller.nextTry))
}

// PartyReady là cổng cỡ tổ đội mà Tick dùng trước khi bắn lệnh.
//
// Server đòi nMemberCount == ConfiguredTeamSize và trả party_size_mismatch nếu
// lệch, nên hỏi sớm là ném đi một vòng round-trip chắc chắn hỏng.
func (controller *DailyResourceController) PartyReady() bool {
	if controller == nil || controller.team == nil || !controller.team.InTeam() {
		return false
	}
	return len(controller.team.MemberNames()) >= controller.expectedPartySize()
}

func (controller *DailyResourceController) NextEligibleAt(now time.Time) (time.Time, bool) {
	if controller == nil {
		return time.Time{}, false
	}
	if controller.nextTry.IsZero() || !now.Before(controller.nextTry) {
		return time.Time{}, false
	}
	return controller.nextTry, true
}

func (controller *DailyResourceController) CanReceive() bool {
	if controller == nil {
		return false
	}
	return controller.canReceive()
}

// ClaimableAmount returns the daily resource amount that may be used for a
// dependency projection. It deliberately does not require a ready party:
// an offline leader/member is an external wait, not proof that the grant is
// unavailable.
func (controller *DailyResourceController) ClaimableAmount(now time.Time) uint32 {
	if controller == nil {
		return 0
	}
	if now.IsZero() {
		now = controller.currentTime()
	}
	if controller.done || controller.receiptOK || controller.operations == nil || controller.config.TeamNumber == 0 ||
		controller.config.TeamPosition < 1 || controller.config.TeamPosition > 6 {
		return 0
	}
	return adminqueue.DailyResourceAmount
}

func (controller *DailyResourceController) canReceive() bool {
	return controller.config.TeamNumber != 0 && controller.config.TeamPosition >= 1 &&
		controller.config.TeamPosition <= 6 && !controller.done && !controller.receiptOK &&
		controller.team != nil &&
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
	if controller.day != "" && (controller.pendingID != "" || controller.receiptOK) {
		return
	}
	controller.day = day
	controller.pendingID = ""
	controller.pendingSince = time.Time{}
	controller.nextTry = time.Time{}
	controller.retries = 0
	controller.done = false
	controller.confirmed = false
	controller.ledgerAt = time.Time{}
	controller.receiptOK = false
	controller.receiptID = ""
	controller.gatherBaseline = 0
	controller.makeBaseline = 0
	controller.requireNewResourceRevision = false
}

func (controller *DailyResourceController) refreshLedger(now time.Time) {
	if controller == nil || controller.done || controller.operations == nil ||
		controller.config.TeamNumber == 0 || controller.role == "" ||
		controller.pendingID != "" ||
		!controller.ledgerAt.IsZero() && now.Sub(controller.ledgerAt) < dailyLedgerPoll {
		return
	}
	controller.ledgerAt = now
	ledger, ok := controller.operations.(dailyResourceLedger)
	if !ok || !ledger.DailyResourceGranted(controller.config.TeamNumber, controller.role, now) {
		return
	}
	controller.pendingID = ""
	controller.pendingSince = time.Time{}
	controller.nextTry = time.Time{}
	controller.retries = 0
	controller.receiptOK = true
	controller.receiptID = "ledger"
	// A durable ledger entry may predate this session or come from an
	// already-granted race, neither of which produces a post-request point
	// revision. Confirm it against the settled authoritative snapshot at hand.
	controller.requireNewResourceRevision = false
	if controller.log != nil {
		controller.log.Event("DAILY_RESOURCE_LEDGER_CONFIRMED", "day", controller.day,
			"team_number", controller.config.TeamNumber)
	}
}

func (controller *DailyResourceController) confirmResourceSnapshot() bool {
	if controller == nil || controller.done || !controller.receiptOK || controller.character == nil {
		return false
	}
	state := controller.character.State()
	if !state.HasGatherPoint || !state.HasMakePoint {
		return false
	}
	if controller.requireNewResourceRevision {
		gatherRevision, makeRevision := controller.character.ResourceRevisions()
		if gatherRevision <= controller.gatherBaseline || makeRevision <= controller.makeBaseline {
			return false
		}
	}
	controller.done = true
	controller.confirmed = true
	controller.receiptOK = false
	if controller.log != nil {
		controller.log.Event("DAILY_RESOURCE_SNAPSHOT_CONFIRMED", "request_id", controller.receiptID,
			"gather_point", state.GatherPoint, "make_point", state.MakePoint,
			"resource_revision", controller.character.ResourceRevision())
	}
	return true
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

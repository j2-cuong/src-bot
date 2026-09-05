package botbehavior

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	mantleControllerOwner     = "buy_mantle"
	mantleStationTemplateID   = uint16(3567)
	mantleMoveRetry           = 750 * time.Millisecond
	mantleInventoryWait       = 45 * time.Second
	mantleEquipWait           = 20 * time.Second
	mantleEgressDeadline      = 2 * time.Minute
	mantleEgressMaximumRadius = serviceStandMaximumRadiusCells
	// Chỗ đứng và chốt vị trí của phi phong dùng CHUNG vành dịch vụ với Dã Luyện
	// Đại Sư và các quầy nguyên liệu — xem serviceStandMinimumRadiusCells trong
	// craft_shop_trigger.go. Bot không đối thoại với Tạ Hiền; nó gọi thẳng lên
	// server, nên chốt chỉ cần chứng minh "đang đứng quanh Tiền Trang".
	//
	// Chốt cũ ở đây là max(dx, dy) == 1, tức đúng 8 ô kề NPC, trong khi vành đứng
	// mà bộ điều khiển này chọn cách NPC ít nhất 4 ô: điều kiện KHÔNG BAO GIỜ
	// đúng, nên bot đi tới Tiền Trang rồi đứng im cho tới khi hết hạn 60 phút của
	// lượt chạy mà không gửi nổi một yêu cầu nào.

	// One GameServer currently commits at most one grant receipt every three
	// seconds. Sixty minutes keeps a 960-bot fleet bounded while the station
	// queue drains on a single GS.
	mantleRunMaximumAge = 60 * time.Minute
)

// MantleFleetCommand is emitted only after the authoritative wealth ladder
// barrier has completed. SourceGS is audit metadata, never the expected GS for
// a bot session.
type MantleFleetCommand struct {
	RequestID   string
	RunID       string
	LadderEpoch uint64
	SourceGS    int
	IssuedAt    time.Time
}

type MantleFleetStart struct {
	Started bool
	Joined  bool
	Online  int
}

type mantleSessionKey struct {
	role       string
	generation uint64
}

type mantleFleetTarget struct {
	status string
	reason string
}

type mantleFleetRun struct {
	command  MantleFleetCommand
	started  time.Time
	targets  map[mantleSessionKey]mantleFleetTarget
	terminal bool
}

// MantleFleet freezes the login-ready roster at command admission. A session
// created later is never silently added to the run.
type MantleFleet struct {
	mu         sync.Mutex
	registered map[mantleSessionKey]struct{}
	active     *mantleFleetRun
}

var processMantleFleet = &MantleFleet{registered: make(map[mantleSessionKey]struct{})}

func ProcessMantleFleet() *MantleFleet { return processMantleFleet }

func (fleet *MantleFleet) Register(role string, generation uint64) {
	key, ok := mantleKey(role, generation)
	if !ok {
		return
	}
	fleet.mu.Lock()
	fleet.registered[key] = struct{}{}
	fleet.mu.Unlock()
}

func (fleet *MantleFleet) Unregister(role string, generation uint64) {
	key, ok := mantleKey(role, generation)
	if !ok {
		return
	}
	fleet.mu.Lock()
	delete(fleet.registered, key)
	if run := fleet.active; run != nil && !run.terminal {
		if target, found := run.targets[key]; found && target.status != "terminal" {
			run.targets[key] = mantleFleetTarget{status: "terminal", reason: "SESSION_CHANGED"}
			fleet.finishIfTerminalLocked(run)
		}
	}
	fleet.mu.Unlock()
}

func (fleet *MantleFleet) Start(command MantleFleetCommand, now time.Time) (MantleFleetStart, error) {
	command.RequestID = strings.TrimSpace(command.RequestID)
	command.RunID = strings.TrimSpace(command.RunID)
	if command.RequestID == "" || command.RunID == "" || command.LadderEpoch == 0 || command.SourceGS < 1 {
		return MantleFleetStart{}, errors.New("invalid mantle fleet command")
	}
	if command.IssuedAt.IsZero() {
		command.IssuedAt = now
	}
	if now.IsZero() {
		now = time.Now()
	}
	if command.IssuedAt.Before(now.Add(-mantleRunMaximumAge)) || command.IssuedAt.After(now.Add(5*time.Minute)) {
		return MantleFleetStart{}, errors.New("mantle fleet command is outside the allowed window")
	}

	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	if active := fleet.active; active != nil && !active.terminal {
		if active.command.RunID == command.RunID && active.command.LadderEpoch == command.LadderEpoch {
			return MantleFleetStart{Joined: true, Online: len(active.targets)}, nil
		}
		return MantleFleetStart{}, errors.New("another mantle fleet run is active")
	}
	targets := make(map[mantleSessionKey]mantleFleetTarget, len(fleet.registered))
	for key := range fleet.registered {
		targets[key] = mantleFleetTarget{status: "pending"}
	}
	run := &mantleFleetRun{command: command, started: now, targets: targets}
	fleet.active = run
	if len(targets) == 0 {
		run.terminal = true
		fmt.Printf("BOT_MANTLE_FLEET_DONE request=%s run=%s epoch=%d online=0 done=0 skipped=0 failed=0\n",
			command.RequestID, command.RunID, command.LadderEpoch)
	}
	return MantleFleetStart{Started: true, Online: len(targets)}, nil
}

// MantleSelfServeRunPrefix đánh dấu một lượt phi phong do CHÍNH nhân vật tự xin,
// không phải lượt hạm đội do GM bấm nút Admin. bot_item_grant.lua nhận diện tiền
// tố này để bỏ qua đối chiếu epoch Xếp Hạng tài phú.
//
// Vì sao phải tách: đường hạm đội bắt buộc có LadderEpoch hợp lệ, mà epoch chỉ
// sinh ra sau PlayerHonor:BeginBotMantleRefresh — tức là chạy lại hàng rào bảng
// xếp hạng trên MỌI GameServer. Bot tự bắn lệnh đó là sai: bảng xếp hạng là việc
// của người vận hành, không phải việc của nhân vật. Nhân vật chỉ cần đứng trong
// vành đối thoại của Tiền Trang rồi xin, đúng như ProcessMantle đã làm sẵn.
const MantleSelfServeRunPrefix = "mantle-self-"

// ArmSelfServe nạp một lượt tự phục vụ cho chính nhân vật này. Trả về false khi
// controller đang bận một lượt khác.
func (controller *MantleController) ArmSelfServe(now time.Time) (MantleFleetCommand, bool) {
	if controller == nil || controller.phase != mantleIdle || controller.selfServeArmed {
		return MantleFleetCommand{}, false
	}
	command, ok := ProcessMantleFleet().StartSelfServe(controller.role, controller.generation, now)
	if !ok {
		return MantleFleetCommand{}, false
	}
	controller.selfServe = command
	controller.selfServeArmed = true
	controller.terminal = false
	return command, true
}

// StartSelfServe mở một lượt phi phong CHỈ cho một phiên nhân vật.
//
// Khác Start ở ba điểm, và cả ba đều có chủ ý: không cần RequestID từ cầu ops,
// không cần SourceGS, và danh sách mục tiêu chỉ có đúng một người thay vì đóng
// băng cả roster. Nhờ vậy phi phong trở thành một bước trong chuỗi vật phẩm cá
// nhân, chạy được mà không cần ai bấm nút.
func (fleet *MantleFleet) StartSelfServe(role string, generation uint64,
	now time.Time) (MantleFleetCommand, bool) {

	key, ok := mantleKey(role, generation)
	if !ok {
		return MantleFleetCommand{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	if active := fleet.active; active != nil && !active.terminal {
		// Lượt hạm đội đang chạy thì nhường; nhân vật sẽ được phục vụ trong lượt đó.
		return MantleFleetCommand{}, false
	}
	_ = key
	// Epoch phải BIỂU DIỄN ĐƯỢC CHÍNH XÁC bằng số thực đôi của Lua.
	//
	// UnixNano ≈ 1,787e18 > 2^53, nên tonumber() bên bot_item_grant.lua làm tròn
	// nó rồi in lại bằng "%.0f" vào biên nhận. Go so sánh receipt.LadderEpoch ==
	// command.LadderEpoch nên biên nhận bị coi là giả mạo.
	//
	// Đo trên log 18/08/2026, grants_done.tsv: yêu cầu ...624500 quay về thành
	// ...624400, ...382700 thành ...382600 — mọi biên nhận đều lệch trừ vài cái
	// tình cờ tròn đúng. Đó là 4 dòng GRANT_RECEIPT_INVALID và là lý do chỉ 2
	// nhân vật mặc được phi phong trong khi hơn một trăm yêu cầu đã được cấp.
	//
	// Mili-giây ≈ 1,787e12, dư sức nằm trong 2^53 và vẫn đủ mịn: một lượt tự
	// phục vụ là duy nhất theo (role, generation).
	epoch := uint64(now.UnixMilli())
	// Tên nhân vật KHÔNG được ghép thẳng vào token — xem grantqueue.TokenizeRole.
	token := grantqueue.TokenizeRole(role)
	command := MantleFleetCommand{
		RequestID:   fmt.Sprintf("%s%s-%d", MantleSelfServeRunPrefix, token, generation),
		RunID:       fmt.Sprintf("%s%s-%d-%d", MantleSelfServeRunPrefix, token, generation, now.Unix()),
		LadderEpoch: epoch,
		SourceGS:    0,
		IssuedAt:    now,
	}
	// Cố ý KHÔNG ghi vào fleet.active. Ô đó là lượt hạm đội dùng chung cho cả
	// tiến trình; mượn nó cho việc tự phục vụ sẽ xếp 144 nhân vật thành một hàng
	// dọc, mỗi lần chỉ một con đi Tiền Trang. Lượt tự phục vụ là chuyện riêng của
	// từng MantleController nên nó tự giữ lệnh của mình.
	return command, true
}

func (fleet *MantleFleet) assignment(role string, generation uint64) (MantleFleetCommand, time.Time, bool) {
	key, ok := mantleKey(role, generation)
	if !ok {
		return MantleFleetCommand{}, time.Time{}, false
	}
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	run := fleet.active
	if run == nil || run.terminal {
		return MantleFleetCommand{}, time.Time{}, false
	}
	target, found := run.targets[key]
	if !found || target.status == "terminal" {
		return MantleFleetCommand{}, time.Time{}, false
	}
	return run.command, run.started, true
}

func (fleet *MantleFleet) markRunning(role string, generation uint64, command MantleFleetCommand) bool {
	key, ok := mantleKey(role, generation)
	if !ok {
		return false
	}
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	run := fleet.active
	if run == nil || run.terminal || run.command.RunID != command.RunID ||
		run.command.LadderEpoch != command.LadderEpoch {
		return false
	}
	target, found := run.targets[key]
	if !found || target.status == "terminal" {
		return false
	}
	run.targets[key] = mantleFleetTarget{status: "running"}
	return true
}

func (fleet *MantleFleet) complete(role string, generation uint64, command MantleFleetCommand, reason string) {
	key, ok := mantleKey(role, generation)
	if !ok {
		return
	}
	fleet.mu.Lock()
	defer fleet.mu.Unlock()
	run := fleet.active
	if run == nil || run.terminal || run.command.RunID != command.RunID ||
		run.command.LadderEpoch != command.LadderEpoch {
		return
	}
	if _, found := run.targets[key]; !found {
		return
	}
	run.targets[key] = mantleFleetTarget{status: "terminal", reason: reason}
	fleet.finishIfTerminalLocked(run)
}

func (fleet *MantleFleet) finishIfTerminalLocked(run *mantleFleetRun) {
	if run == nil || run.terminal {
		return
	}
	done, skipped, failed := 0, 0, 0
	reasons := make(map[string]int)
	for _, target := range run.targets {
		if target.status != "terminal" {
			return
		}
		reasons[target.reason]++
		switch {
		case target.reason == "OK_EQUIPPED", target.reason == "ALREADY_EQUIPPED",
			target.reason == "ALREADY_OWNED_EQUIPPED":
			done++
		case strings.HasPrefix(target.reason, "SKIPPED_"):
			skipped++
		default:
			failed++
		}
	}
	run.terminal = true
	reasonKeys := make([]string, 0, len(reasons))
	for reason := range reasons {
		reasonKeys = append(reasonKeys, reason)
	}
	sort.Strings(reasonKeys)
	parts := make([]string, 0, len(reasonKeys))
	for _, reason := range reasonKeys {
		parts = append(parts, fmt.Sprintf("%s:%d", reason, reasons[reason]))
	}
	fmt.Printf("BOT_MANTLE_FLEET_DONE request=%s run=%s epoch=%d online=%d done=%d skipped=%d failed=%d reasons=%s\n",
		run.command.RequestID, run.command.RunID, run.command.LadderEpoch,
		len(run.targets), done, skipped, failed, strings.Join(parts, ","))
}

func mantleKey(role string, generation uint64) (mantleSessionKey, bool) {
	role = strings.ToLower(strings.TrimSpace(role))
	return mantleSessionKey{role: role, generation: generation}, role != "" && generation != 0
}

type mantlePhase uint8

const (
	mantleIdle mantlePhase = iota
	mantleMoveToMoneyBank
	mantleWaitReceipt
	mantleWaitInventory
	mantleWaitEquipReceipt
	mantleVerifyEquipped
	mantleLeaveMoneyBank
)

func (phase mantlePhase) String() string {
	switch phase {
	case mantleMoveToMoneyBank:
		return "MOVE_TO_MONEY_BANK"
	case mantleWaitReceipt:
		return "WAITING_RECEIPT"
	case mantleWaitInventory:
		return "WAITING_INVENTORY_SNAPSHOT"
	case mantleWaitEquipReceipt:
		return "WAITING_EQUIP_RECEIPT"
	case mantleVerifyEquipped:
		return "VERIFY_EQUIPPED"
	case mantleLeaveMoneyBank:
		return "LEAVE_MONEY_BANK"
	default:
		return "IDLE"
	}
}

type mantleStation struct {
	world       *gsworld.World
	mover       *Mover
	spots       map[int32][]mapdata.Point
	role        string
	token       uint64
	npcID       uint32
	npcPoint    mapdata.Point
	standPoint  mapdata.Point
	reservation craftStationCellKey
	reserved    bool
	// npcConfigured đánh dấu mỏ neo lấy từ toạ độ sinh trong setting thay vì từ
	// một thực thể sống trong ảnh chụp. Xem selectStation.
	npcConfigured bool
	capacitySince time.Time
	nextMove      time.Time
}

type MantleController struct {
	bot        *Bot
	log        *botlog.Logger
	send       Sender
	granter    MantleGranter
	inventory  *gsitem.Inventory
	arbiter    *ItemOperationArbiter
	limiter    *OperationLimiter
	station    mantleStation
	generation uint64
	role       string

	phase      mantlePhase
	phaseSince time.Time
	runStarted time.Time
	command    MantleFleetCommand
	// selfServe giữ lệnh tự phục vụ của RIÊNG nhân vật này, tách khỏi ô lượt hạm
	// đội dùng chung. selfServeArmed phân biệt "chưa có lệnh" với "lệnh rỗng".
	selfServe           MantleFleetCommand
	selfServeArmed      bool
	series              byte
	sex                 byte
	particular          int
	requestRoleID       uint32
	requestID           string
	payloadHash         string
	receipt             grantqueue.MantleReceipt
	equipPick           gsitem.Item
	equipDropID         uint32
	equipRevision       uint64
	equipDeadline       time.Time
	switchSeen          bool
	switchResult        gsitem.SwitchResult
	equipRecoveryReason string
	terminal            bool
	lastTerminalAt      time.Time
	lastTerminalReason  string

	pendingTerminalReason string
	egressMapID           int32
	egressMapIndex        int32
	egressNPCPoint        mapdata.Point
	egressPoint           mapdata.Point
	egressReservation     craftStationCellKey
	egressReserved        bool
	egressSince           time.Time
	egressNextMove        time.Time
	egressRecoveryReason  string
}

func NewMantleController(bot *Bot, log *botlog.Logger, send Sender, granter ItemGranter,
	inventory *gsitem.Inventory, arbiter *ItemOperationArbiter, limiter *OperationLimiter,
	world *gsworld.World, mover *Mover, spots map[int32][]mapdata.Point,
	role string, generation uint64) *MantleController {
	semantic, _ := granter.(MantleGranter)
	return &MantleController{
		bot: bot, log: log, send: send, granter: semantic, inventory: inventory,
		arbiter: arbiter, limiter: limiter, generation: generation, role: role,
		station: mantleStation{world: world, mover: mover, spots: spots, role: role, token: nextCraftStationOwner()},
	}
}

// Tick returns true while this workflow owns the bot's action/movement lanes.
func (controller *MantleController) Tick(now time.Time) bool {
	if controller == nil || controller.bot == nil {
		return false
	}
	if controller.phase == mantleIdle {
		var command MantleFleetCommand
		var started time.Time
		var assigned bool
		if controller.selfServeArmed {
			// Lượt tự phục vụ: nhân vật tự đi Tiền Trang xin phi phong, không chờ
			// ai bấm nút Admin và không làm mới bảng xếp hạng. Giữ đúng lượt đã
			// nạp ngay cả khi một lượt hạm đội được mở sau đó; nếu không command
			// hạm đội sẽ bị đóng nhầm như một lượt tự phục vụ.
			command, started, assigned = controller.selfServe, controller.selfServe.IssuedAt, true
		} else {
			command, started, assigned = ProcessMantleFleet().assignment(controller.role, controller.generation)
		}
		if !assigned {
			return false
		}
		if now.Sub(started) >= mantleRunMaximumAge {
			if controller.selfServeArmed {
				controller.command = command
				controller.runStarted = started
				controller.completeTerminal(now, "CAPABILITY_BUSY_TIMEOUT")
			} else {
				ProcessMantleFleet().complete(controller.role, controller.generation, command, "CAPABILITY_BUSY_TIMEOUT")
			}
			return false
		}
		if !controller.safeToAdopt() {
			return false
		}
		// Lượt tự phục vụ không nằm trong sổ hạm đội nên không có gì để đánh dấu.
		if !controller.selfServeArmed &&
			!ProcessMantleFleet().markRunning(controller.role, controller.generation, command) {
			return false
		}
		controller.resetRun(command, started)
		controller.setPhase(mantleMoveToMoneyBank, now, "fleet_assignment")
		if !controller.precheck(now) {
			return false
		}
	}

	if controller.terminal {
		return false
	}
	switch controller.phase {
	case mantleMoveToMoneyBank:
		return controller.moveAndRequest(now)
	case mantleWaitReceipt:
		return controller.waitReceipt(now)
	case mantleWaitInventory:
		return controller.waitInventory(now)
	case mantleWaitEquipReceipt:
		if controller.equipRecoveryReason != "" {
			return controller.active()
		}
		if controller.switchSeen && controller.switchResult.Success {
			controller.reconcileEquipReceipt()
		}
		if !controller.equipDeadline.IsZero() && !now.Before(controller.equipDeadline) {
			controller.failClosedEquip(now, "EQUIP_TERMINAL_TIMEOUT")
		}
		return controller.active()
	case mantleVerifyEquipped:
		return controller.verifyEquipped(now)
	case mantleLeaveMoneyBank:
		return controller.leaveMoneyBank(now)
	default:
		return false
	}
}

func (controller *MantleController) resetRun(command MantleFleetCommand, started time.Time) {
	controller.station.release()
	controller.releaseEgressReservation()
	controller.station.capacitySince = time.Time{}
	controller.station.nextMove = time.Time{}
	controller.releaseItemLease()
	controller.phase = mantleIdle
	controller.phaseSince = time.Time{}
	controller.runStarted = started
	controller.command = command
	controller.series = 0
	controller.sex = 0
	controller.particular = 0
	controller.requestRoleID = 0
	controller.requestID = ""
	controller.payloadHash = ""
	controller.receipt = grantqueue.MantleReceipt{}
	controller.equipPick = gsitem.Item{}
	controller.equipDropID = 0
	controller.equipRevision = 0
	controller.equipDeadline = time.Time{}
	controller.switchSeen = false
	controller.switchResult = gsitem.SwitchResult{}
	controller.equipRecoveryReason = ""
	controller.terminal = false
	controller.pendingTerminalReason = ""
	controller.egressMapID = 0
	controller.egressMapIndex = 0
	controller.egressNPCPoint = mapdata.Point{}
	controller.egressPoint = mapdata.Point{}
	controller.egressSince = time.Time{}
	controller.egressNextMove = time.Time{}
	controller.egressRecoveryReason = ""
}

func (controller *MantleController) active() bool {
	return controller != nil && !controller.terminal && controller.phase != mantleIdle
}

func (controller *MantleController) OwnsRun() bool {
	return controller != nil && (controller.selfServeArmed || controller.active())
}

func (controller *MantleController) terminalRetryAt() (time.Time, string, bool) {
	if controller == nil || controller.lastTerminalAt.IsZero() || controller.lastTerminalReason == "" {
		return time.Time{}, "", false
	}
	return controller.lastTerminalAt.Add(mantleAutoRetryInterval), controller.lastTerminalReason, true
}

func (controller *MantleController) safeToAdopt() bool {
	bot := controller.bot
	profileBlocked := bot.onboarder != nil && bot.onboarder.BlocksProgression() &&
		!bot.progressionWaveAllowsMantleController()
	if !bot.loginReady || bot.sessionRecoveryReason != "" || profileBlocked ||
		bot.itemWorkflowInFlight() || bot.forge != nil && bot.forge.Active() ||
		bot.planner != nil && bot.planner.Blocking() {
		return false
	}
	if bot.mover != nil && bot.mover.Busy() {
		return false
	}
	if bot.scheduler != nil {
		leases := bot.scheduler.Leases()
		if leases.ActionLease.Held() || leases.MovementLease.Held() {
			return false
		}
	}
	busy, _ := bot.schedulerAtomicTransactionInFlight()
	return !busy && (controller.arbiter == nil || !controller.arbiter.Busy())
}

func (controller *MantleController) precheck(now time.Time) bool {
	if controller.granter == nil || controller.send == nil || controller.inventory == nil ||
		controller.station.world == nil || controller.station.mover == nil {
		controller.finish(now, "CAPABILITY_MISSING")
		return false
	}
	character := controller.bot.character.State()
	if !character.HasCurPlayer || character.Faction == 0 {
		controller.finish(now, "NO_SERIES")
		return false
	}
	faction, ok := gsfaction.Get(character.Faction)
	if !ok || faction.Series < 1 || faction.Series > 5 {
		controller.finish(now, "NO_SERIES")
		return false
	}
	if character.Sex > 1 {
		controller.finish(now, "INVALID_SEX")
		return false
	}
	controller.series = faction.Series
	controller.sex = character.Sex
	controller.particular = (int(controller.series)-1)*2 + int(controller.sex) + 1
	return true
}

func (controller *MantleController) moveAndRequest(now time.Time) bool {
	if controller.runStarted.IsZero() || !now.Before(controller.runStarted.Add(mantleRunMaximumAge)) {
		controller.finish(now, "CAPABILITY_BUSY_TIMEOUT")
		return controller.active()
	}
	ready, err := controller.station.ensure(now)
	if err != nil {
		controller.finish(now, "NOT_AT_MONEY_BANK")
		return controller.active()
	}
	if !ready {
		return true
	}
	if controller.arbiter != nil && !controller.arbiter.Acquire(mantleControllerOwner, now) {
		return true
	}
	roleID := controller.bot.stableSelfPlayerID()
	if roleID == 0 {
		controller.releaseItemLease()
		controller.bot.requestSelfSnapshot(now, "mantle_role_id_missing")
		return controller.active()
	}
	controller.requestRoleID = roleID
	requestID, payloadHash, err := controller.granter.RequestMantle(grantqueue.MantleRequest{
		RoleID: roleID, RoleName: controller.role, SessionGeneration: controller.generation,
		ExpectedGS: 0, RunID: controller.command.RunID, LadderEpoch: controller.command.LadderEpoch,
	}, now)
	if err != nil {
		controller.releaseItemLease()
		controller.finish(now, "GRANT_WRITE_FAILED")
		return controller.active()
	}
	controller.requestID = requestID
	controller.payloadHash = strings.ToLower(payloadHash)
	controller.setPhase(mantleWaitReceipt, now, "request_sent")
	controller.event("BOT_MANTLE_REQUESTED", "request", requestID, "run", controller.command.RunID,
		"epoch", controller.command.LadderEpoch, "role_id", roleID, "expected_gs", 0)
	return true
}

func (controller *MantleController) waitReceipt(now time.Time) bool {
	receipt, found, err := controller.granter.MantleReceipt(controller.requestID)
	if err != nil {
		controller.finish(now, "GRANT_RECEIPT_INVALID")
		return controller.active()
	}
	if !found {
		if now.Sub(controller.phaseSince) >= controller.requestWait() {
			controller.finish(now, "GRANT_RECEIPT_TIMEOUT")
			return controller.active()
		}
		return true
	}
	if !controller.acceptReceipt(receipt) {
		controller.finish(now, "GRANT_RECEIPT_INVALID")
		return controller.active()
	}
	controller.receipt = receipt
	switch receipt.Status {
	case grantqueue.MantleStatusOK, grantqueue.MantleStatusAlreadyOwned,
		grantqueue.MantleStatusGrantedWaitingSync:
		if receipt.ItemDWID == 0 {
			controller.finish(now, "GRANT_RECEIPT_INVALID")
			return controller.active()
		}
		controller.setPhase(mantleWaitInventory, now, "authoritative_item_ready")
	case grantqueue.MantleStatusAlreadyEquipped, grantqueue.MantleStatusOKEquipped,
		grantqueue.MantleStatusAlreadyOwnedEquipped:
		controller.setPhase(mantleVerifyEquipped, now, "already_equipped_receipt")
	default:
		controller.finish(now, receipt.Status)
		return controller.active()
	}
	return true
}

func (controller *MantleController) acceptReceipt(receipt grantqueue.MantleReceipt) bool {
	if controller.requestRoleID == 0 || receipt.RequestID != controller.requestID ||
		receipt.RoleID != controller.requestRoleID ||
		receipt.SessionGeneration != controller.generation || receipt.RunID != controller.command.RunID ||
		receipt.LadderEpoch != controller.command.LadderEpoch ||
		!strings.EqualFold(receipt.PayloadSHA256, controller.payloadHash) {
		return false
	}
	switch receipt.Status {
	case grantqueue.MantleStatusOK, grantqueue.MantleStatusAlreadyOwned,
		grantqueue.MantleStatusGrantedWaitingSync, grantqueue.MantleStatusAlreadyEquipped,
		grantqueue.MantleStatusOKEquipped, grantqueue.MantleStatusAlreadyOwnedEquipped:
		// Successful/owned receipts must carry the exact authoritative tuple.
	default:
		// Identity, session, run, epoch, and payload hash are already fenced. Any
		// other server terminal is safe to surface without trusting tuple fields.
		return true
	}
	return receipt.Template.Genre == grantqueue.MantleGenre &&
		receipt.Template.Detail == grantqueue.MantleDetail &&
		receipt.Template.Particular == controller.particular &&
		receipt.Template.Level >= 1 && receipt.Template.Level <= 10 && receipt.Bound &&
		receipt.TimeoutPolicy == grantqueue.MantleTimeoutPolicy
}

func (controller *MantleController) waitInventory(now time.Time) bool {
	item, found := controller.inventory.FindID(controller.receipt.ItemDWID)
	if !found {
		if now.Sub(controller.phaseSince) >= mantleInventoryWait {
			controller.finish(now, "INVENTORY_SYNC_TIMEOUT")
			return controller.active()
		}
		return true
	}
	if !controller.itemMatches(item) {
		controller.finish(now, "INVENTORY_ITEM_MISMATCH")
		return controller.active()
	}
	if item.Room == gsitem.RoomEquip && item.X == gsitem.SlotMantle {
		controller.setPhase(mantleVerifyEquipped, now, "inventory_already_equipped")
		return true
	}
	if !gsitem.IsBagRoom(item.Room) {
		controller.finish(now, "INVENTORY_ITEM_NOT_EQUIPPABLE")
		return controller.active()
	}
	pick, drop, dropOccupied, revision, endpointsOK := controller.inventory.EquipEndpoints(item.ID, gsitem.SlotMantle)
	if !endpointsOK || pick.ID != item.ID {
		controller.finish(now, "INVENTORY_EQUIP_ENDPOINT_CONFLICT")
		return controller.active()
	}
	if dropOccupied && drop.Template.Genre == grantqueue.MantleGenre &&
		drop.Template.Detail == grantqueue.MantleDetail &&
		int(drop.Template.Particular) == controller.particular &&
		int(drop.Template.Level) > controller.receipt.Template.Level {
		controller.finish(now, "SKIPPED_HIGHER_LEVEL_EQUIPPED")
		return controller.active()
	}
	if !allowItemAction(controller.limiter, now) {
		return true
	}
	if err := controller.send.Send(gsitem.BuildEquip(pick.Room, pick.X, pick.Y, gsitem.SlotMantle)); err != nil {
		if SendThrottled(err) {
			return true
		}
		controller.finish(now, "EQUIP_WRITE_FAILED")
		return controller.active()
	}
	controller.equipPick = pick
	controller.equipDropID = 0
	if dropOccupied {
		controller.equipDropID = drop.ID
	}
	controller.equipRevision = revision
	controller.equipDeadline = now.Add(mantleEquipWait)
	controller.switchSeen = false
	controller.switchResult = gsitem.SwitchResult{}
	controller.equipRecoveryReason = ""
	controller.setPhase(mantleWaitEquipReceipt, now, "equip_sent")
	controller.event("BOT_MANTLE_EQUIP_REQUESTED", "request", controller.requestID,
		"item_id", pick.ID, "room", pick.Room, "x", pick.X, "y", pick.Y,
		"slot", gsitem.SlotMantle, "replaces_item_id", controller.equipDropID,
		"inventory_revision", revision)
	return true
}

func (controller *MantleController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if controller == nil || controller.phase != mantleWaitEquipReceipt || controller.equipPick.ID == 0 {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			controller.failClosedEquip(now, "EQUIP_MALFORMED_RESULT")
			return true
		}
		if result.PickRoom != controller.equipPick.Room || result.PickX != controller.equipPick.X ||
			result.PickY != controller.equipPick.Y || result.DropRoom != gsitem.RoomEquip ||
			result.DropX != gsitem.SlotMantle || result.DropY != 0 {
			controller.failClosedEquip(now, "EQUIP_RESULT_ENDPOINT_MISMATCH")
			return true
		}
		if controller.switchSeen {
			if result != controller.switchResult {
				controller.failClosedEquip(now, "EQUIP_CONTRADICTORY_RESULT")
			}
			return true
		}
		controller.switchSeen = true
		controller.switchResult = result
		// Result 126 and terminal 141 are separate native packets. Give the first
		// valid result a fresh bounded terminal window; duplicates do not extend it.
		controller.equipDeadline = now.Add(mantleEquipWait)
		controller.event("BOT_MANTLE_EQUIP_RECEIPT", "request", controller.requestID,
			"item_id", controller.equipPick.ID, "replaces_item_id", controller.equipDropID,
			"success", result.Success, "inventory_revision", controller.equipRevision)
		if result.Success {
			controller.reconcileEquipReceipt()
		}
		return true
	case gsitem.ProtocolSwitchEnd:
		switch {
		case controller.equipRecoveryReason != "":
			return true
		case !controller.switchSeen:
			controller.finish(now, "EQUIP_REJECTED")
		case !controller.switchResult.Success:
			controller.finish(now, "EQUIP_REJECTED")
		case !controller.reconcileEquipReceipt():
			controller.failClosedEquip(now, "EQUIP_RECONCILE_CONFLICT")
		default:
			controller.setPhase(mantleVerifyEquipped, now, "switch_terminal_confirmed")
		}
		return true
	default:
		return false
	}
}

func (controller *MantleController) reconcileEquipReceipt() bool {
	if controller == nil || controller.inventory == nil || !controller.switchSeen ||
		!controller.switchResult.Success || controller.equipPick.ID == 0 {
		return false
	}
	reconciled := controller.inventory.ReconcileEquipResult(controller.switchResult,
		controller.equipPick.ID, controller.equipDropID)
	if reconciled == gsitem.SwitchConflict {
		return false
	}
	return controller.inventory.EquipTransactionConfirmed(controller.equipPick.ID,
		controller.equipDropID, controller.equipPick.Room, controller.equipPick.X,
		controller.equipPick.Y, gsitem.SlotMantle)
}

func (controller *MantleController) verifyEquipped(now time.Time) bool {
	if controller.equipPick.ID != 0 && !controller.inventory.EquipTransactionConfirmed(
		controller.equipPick.ID, controller.equipDropID, controller.equipPick.Room,
		controller.equipPick.X, controller.equipPick.Y, gsitem.SlotMantle) {
		controller.failClosedEquip(now, "EQUIP_POSTCONDITION_LOST")
		return controller.active()
	}
	var item gsitem.Item
	var found bool
	if controller.receipt.ItemDWID != 0 {
		item, found = controller.inventory.FindID(controller.receipt.ItemDWID)
	} else {
		item, found = controller.inventory.FindAt(gsitem.RoomEquip, gsitem.SlotMantle, 0)
	}
	if found && item.Room == gsitem.RoomEquip && item.X == gsitem.SlotMantle && controller.itemMatches(item) {
		result := "OK_EQUIPPED"
		if controller.receipt.Status == grantqueue.MantleStatusAlreadyEquipped {
			result = "ALREADY_EQUIPPED"
		} else if controller.receipt.Status == grantqueue.MantleStatusAlreadyOwned ||
			controller.receipt.Status == grantqueue.MantleStatusAlreadyOwnedEquipped {
			result = "ALREADY_OWNED_EQUIPPED"
		}
		controller.finish(now, result)
		return controller.active()
	}
	if now.Sub(controller.phaseSince) >= mantleEquipWait {
		controller.finish(now, "EQUIP_SYNC_TIMEOUT")
		return controller.active()
	}
	return true
}

func (controller *MantleController) itemMatches(item gsitem.Item) bool {
	return int(item.Template.Genre) == controller.receipt.Template.Genre &&
		int(item.Template.Detail) == controller.receipt.Template.Detail &&
		int(item.Template.Particular) == controller.receipt.Template.Particular &&
		int(item.Template.Level) == controller.receipt.Template.Level && item.Bound
}

func (controller *MantleController) requestWait() time.Duration {
	if controller.bot != nil && controller.bot.config.AdminRequestWait > 0 {
		return controller.bot.config.AdminRequestWait
	}
	return 5 * time.Minute
}

func (controller *MantleController) setPhase(next mantlePhase, now time.Time, reason string) {
	previous := controller.phase
	entered := controller.phaseSince
	controller.phase = next
	controller.phaseSince = now
	logFSMTransition(controller.log, "buy_mantle", previous.String(), next.String(), reason,
		now, entered, "run", controller.command.RunID, "epoch", controller.command.LadderEpoch,
		"request", controller.requestID)
}

func (controller *MantleController) finish(now time.Time, reason string) {
	if controller == nil || controller.terminal {
		return
	}
	controller.releaseItemLease()
	if controller.beginEgress(now, reason) {
		return
	}
	controller.completeTerminal(now, reason)
}

func (controller *MantleController) beginEgress(now time.Time, reason string) bool {
	station := &controller.station
	if !station.reserved {
		station.release()
		return false
	}
	npcPoint := station.npcPoint
	if station.mover != nil && station.mover.Busy() {
		station.mover.Stop(now, "mantle_egress_retarget")
	}
	controller.releaseEgressReservation()
	controller.pendingTerminalReason = reason
	controller.egressMapID = station.reservation.mapID
	controller.egressMapIndex = station.reservation.mapIndex
	if station.world != nil {
		controller.egressMapID = station.world.MapTemplateID()
		controller.egressMapIndex = station.world.MapIndex()
	}
	controller.egressNPCPoint = npcPoint
	controller.egressPoint = mapdata.Point{}
	controller.egressSince = now
	controller.egressNextMove = time.Time{}
	controller.setPhase(mantleLeaveMoneyBank, now, "terminal_egress")
	controller.event("BOT_MANTLE_EGRESS_BEGIN", "request", controller.requestID,
		"status", reason, "npc_x", npcPoint.X, "npc_y", npcPoint.Y)
	if station.world == nil || station.mover == nil || npcPoint == (mapdata.Point{}) {
		controller.failClosedEgress(now, "EGRESS_CAPABILITY_MISSING")
		return true
	}
	self, known := station.world.Self()
	if !known {
		return true
	}
	npcCell := mapdata.PointToCell(npcPoint)
	selfCell := mapdata.PointToCell(mapdata.Point{X: self.Position.X, Y: self.Position.Y})
	// Chỉ phải dọn chỗ khi nhân vật đang đứng sát mặt NPC. Chỗ đứng do
	// mantleStation.reserve cấp luôn cách NPC ít nhất serviceStandMinimumRadiusCells ô,
	// nên nhánh này không còn chạy trong luồng thường — giữ lại làm đường phục hồi
	// cho phiên khôi phục từ checkpoint với vị trí cũ.
	if max(abs32(selfCell.X-npcCell.X), abs32(selfCell.Y-npcCell.Y)) > 1 {
		station.release()
		return false
	}
	return true
}

func (controller *MantleController) leaveMoneyBank(now time.Time) bool {
	station := &controller.station
	if station.reserved && !reserveCraftStationCell(station.reservation, station.token, now) {
		return controller.failClosedEgress(now, "EGRESS_INNER_CLAIM_LOST")
	}
	if controller.egressReserved &&
		!reserveCraftStationCell(controller.egressReservation, station.token, now) {
		controller.egressReserved = false
		controller.egressReservation = craftStationCellKey{}
		controller.egressPoint = mapdata.Point{}
	}
	if station.world == nil || station.mover == nil {
		return controller.failClosedEgress(now, "EGRESS_CAPABILITY_MISSING")
	}
	self, known := station.world.Self()
	if !known {
		if !controller.egressSince.IsZero() && now.Sub(controller.egressSince) >= mantleEgressDeadline {
			return controller.failClosedEgress(now, "EGRESS_SNAPSHOT_TIMEOUT")
		}
		return true
	}
	if station.world.MapTemplateID() != controller.egressMapID ||
		station.world.MapIndex() != controller.egressMapIndex {
		controller.completeTerminal(now, controller.pendingTerminalReason)
		return false
	}
	selfCell := mapdata.PointToCell(mapdata.Point{X: self.Position.X, Y: self.Position.Y})
	npcCell := mapdata.PointToCell(controller.egressNPCPoint)
	if station.reserved {
		if max(abs32(selfCell.X-npcCell.X), abs32(selfCell.Y-npcCell.Y)) <= 1 {
			// Keep the inner claim until the authoritative world snapshot proves
			// this bot has physically vacated the service ring. The outer target
			// is a separate reservation held by the same session token.
			_ = reserveCraftStationCell(station.reservation, station.token, now)
		} else {
			station.release()
		}
	}
	if !controller.egressReserved && !controller.selectEgressPoint(self, now) {
		if now.Sub(controller.egressSince) >= mantleEgressDeadline {
			return controller.failClosedEgress(now, "EGRESS_CAPACITY_TIMEOUT")
		}
		return true
	}

	targetCell := mapdata.PointToCell(controller.egressPoint)
	if station.world.MapTemplateID() != controller.egressReservation.mapID ||
		station.world.MapIndex() != controller.egressReservation.mapIndex {
		controller.completeTerminal(now, controller.pendingTerminalReason)
		return false
	}
	if selfCell == targetCell {
		if station.mover.Busy() {
			station.mover.Stop(now, "mantle_egress_arrived")
		}
		controller.event("BOT_MANTLE_EGRESS_DONE", "request", controller.requestID,
			"cell_x", targetCell.X, "cell_y", targetCell.Y,
			"seconds", int(now.Sub(controller.egressSince).Seconds()))
		controller.completeTerminal(now, controller.pendingTerminalReason)
		return false
	}
	if now.Sub(controller.egressSince) >= mantleEgressDeadline {
		if max(abs32(selfCell.X-npcCell.X), abs32(selfCell.Y-npcCell.Y)) >= 2 {
			if station.mover.Busy() {
				station.mover.Stop(now, "mantle_egress_bounded")
			}
			controller.completeTerminal(now, controller.pendingTerminalReason)
		} else {
			return controller.failClosedEgress(now, "EGRESS_MOVE_TIMEOUT")
		}
		return false
	}
	if station.mover.Busy() {
		station.mover.Tick(now)
	} else if !now.Before(controller.egressNextMove) {
		station.mover.GoToExactCell(now, controller.egressPoint, true)
		controller.egressNextMove = now.Add(mantleMoveRetry)
	}
	return true
}

// failClosedEquip keeps the item-operation lane until the session is rebuilt.
// Without terminal 141 the next switch cannot safely tell whether a late end
// marker belongs to this request or to a newer one.
func (controller *MantleController) failClosedEquip(now time.Time, reason string) bool {
	if controller == nil || controller.terminal {
		return false
	}
	if controller.equipRecoveryReason == "" {
		controller.equipRecoveryReason = reason
		controller.event("BOT_MANTLE_EQUIP_RECOVERY_REQUIRED",
			"request", controller.requestID, "reason", reason,
			"item_id", controller.equipPick.ID,
			"replaces_item_id", controller.equipDropID,
			"send_revision", controller.equipRevision,
			"inventory_revision", controller.inventory.Revision())
	}
	if controller.bot != nil && controller.bot.sessionRecoveryReason == "" {
		controller.bot.sessionRecoveryReason = "mantle_equip:" + strings.ToLower(reason)
		if controller.log != nil {
			controller.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
				"reason", "mantle_equip_fail_closed", "equip_reason", reason,
				"request", controller.requestID, "run", controller.command.RunID,
				"epoch", controller.command.LadderEpoch)
		}
	}
	return true
}

// failClosedEgress keeps both station claims alive until the connection
// supervisor closes the session. Releasing an inner claim while the entity may
// still occupy that cell lets the next bot stack on the same NPC coordinate.
func (controller *MantleController) failClosedEgress(now time.Time, reason string) bool {
	if controller == nil || controller.terminal {
		return false
	}
	station := &controller.station
	innerHeld := !station.reserved || reserveCraftStationCell(station.reservation, station.token, now)
	outerHeld := !controller.egressReserved ||
		reserveCraftStationCell(controller.egressReservation, station.token, now)
	if station.mover != nil && station.mover.Busy() {
		station.mover.Stop(now, "mantle_egress_fail_closed")
	}
	if controller.egressRecoveryReason == "" {
		controller.egressRecoveryReason = reason
		controller.event("BOT_MANTLE_EGRESS_RECOVERY_REQUIRED",
			"request", controller.requestID, "reason", reason,
			"inner_claim_held", innerHeld, "outer_claim_held", outerHeld)
	}
	if controller.bot != nil && controller.bot.sessionRecoveryReason == "" {
		controller.bot.sessionRecoveryReason = "mantle_egress:" + strings.ToLower(reason)
		if controller.log != nil {
			controller.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
				"reason", "mantle_egress_fail_closed", "egress_reason", reason,
				"request", controller.requestID, "run", controller.command.RunID,
				"epoch", controller.command.LadderEpoch)
		}
	}
	return true
}

func (controller *MantleController) selectEgressPoint(self gsworld.Entity, now time.Time) bool {
	station := &controller.station
	entities := station.world.Entities()
	npcCell := mapdata.PointToCell(controller.egressNPCPoint)
	hash := mantleStableHash(controller.role)
	mapID := station.world.MapTemplateID()
	mapIndex := station.world.MapIndex()
	for radius := 2; radius <= mantleEgressMaximumRadius; radius++ {
		ringCount := radius * 8
		start := int((hash + uint64(radius)*131) % uint64(ringCount))
		for index := 0; index < ringCount; index++ {
			offset := serviceRingOffset(radius, (start+index)%ringCount)
			cell := mapdata.Cell{X: npcCell.X + offset.X, Y: npcCell.Y + offset.Y}
			point := mapdata.CellCenter(cell)
			if station.mover.router != nil && station.mover.router.Known(mapID) {
				walkable, ok := station.mover.router.NearestWalkable(mapID, point)
				if !ok || mapdata.PointToCell(walkable) != cell {
					continue
				}
				point = walkable
			}
			if staticCraftStationCellOccupied(mapID, cell) ||
				stationCellOccupied(cell, entities, self.ID) {
				continue
			}
			key := craftStationCellKey{mapID: mapID, mapIndex: mapIndex, cellX: cell.X, cellY: cell.Y}
			if !reserveCraftStationCell(key, station.token, now) {
				continue
			}
			controller.egressPoint = point
			controller.egressReservation = key
			controller.egressReserved = true
			controller.event("BOT_MANTLE_EGRESS_TARGET", "request", controller.requestID,
				"radius", radius, "cell_x", cell.X, "cell_y", cell.Y)
			return true
		}
	}
	return false
}

func (controller *MantleController) releaseEgressReservation() {
	if controller == nil || !controller.egressReserved {
		return
	}
	releaseCraftStationCell(controller.egressReservation, controller.station.token)
	controller.egressReservation = craftStationCellKey{}
	controller.egressReserved = false
}

func (controller *MantleController) completeTerminal(now time.Time, reason string) {
	if controller == nil || controller.terminal {
		return
	}
	controller.terminal = true
	controller.lastTerminalAt = now
	controller.lastTerminalReason = strings.TrimSpace(reason)
	if mantleTerminalSuccessful(reason) && controller.role != "" {
		// [GAMESTATE 2026-09-05] Phi phong được tính theo lần mua cuối và có hạn
		// 30 ngày; chỉ ghi sau terminal thành công/đã mặc, không ghi khi timeout.
		gameStateMarkMonthly(controller.role, "mantle", now, 30*24*time.Hour)
	}
	controller.station.release()
	controller.releaseEgressReservation()
	controller.releaseItemLease()
	if controller.station.mover != nil && controller.station.mover.Busy() {
		controller.station.mover.Stop(now, "mantle_terminal")
	}
	controller.event("BOT_MANTLE_TERMINAL", "request", controller.requestID,
		"run", controller.command.RunID, "epoch", controller.command.LadderEpoch,
		"status", reason, "item_id", controller.receipt.ItemDWID, "actual_gs", controller.receipt.GSID)
	if controller.selfServeArmed {
		// Lượt tự phục vụ đóng tại chỗ; sổ hạm đội không có dòng nào để chốt.
		controller.selfServeArmed = false
		controller.selfServe = MantleFleetCommand{}
	} else {
		ProcessMantleFleet().complete(controller.role, controller.generation, controller.command, reason)
	}
	controller.phase = mantleIdle
	controller.pendingTerminalReason = ""
	controller.egressRecoveryReason = ""
}

func (controller *MantleController) Close(now time.Time) {
	if controller == nil {
		return
	}
	if controller.phase != mantleIdle && !controller.terminal {
		reason := "SESSION_CHANGED"
		if controller.equipRecoveryReason != "" {
			reason = controller.equipRecoveryReason
		} else if controller.egressRecoveryReason != "" {
			reason = controller.egressRecoveryReason
		}
		controller.completeTerminal(now, reason)
		return
	}
	controller.station.release()
	controller.releaseEgressReservation()
	controller.releaseItemLease()
}

func (controller *MantleController) releaseItemLease() {
	if controller.arbiter != nil {
		controller.arbiter.Release(mantleControllerOwner)
	}
}

func (controller *MantleController) event(name string, fields ...any) {
	if controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func (station *mantleStation) ensure(now time.Time) (bool, error) {
	if station == nil || station.world == nil || station.mover == nil {
		return false, errors.New("money bank station unavailable")
	}
	self, known := station.world.Self()
	if !known {
		return false, nil
	}
	if !station.keep(now) {
		station.release()
		selected, err := station.selectStation(self, now)
		if err != nil {
			return false, err
		}
		if !selected {
			// All nearby service cells are occupied. Treat this as a bounded fleet
			// queue; the run deadline remains the terminal authority.
			if station.capacitySince.IsZero() {
				station.capacitySince = now
			}
			return false, nil
		}
	}
	station.capacitySince = time.Time{}
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if !serviceStationArrived(station.mover, from, station.standPoint, station.npcPoint) {
		if station.mover.Busy() {
			station.mover.Tick(now)
		} else if !now.Before(station.nextMove) {
			station.mover.GoToExactCell(now, station.standPoint, true)
			station.nextMove = now.Add(mantleMoveRetry)
		}
		return false, nil
	}
	if station.mover.Busy() {
		station.mover.Stop(now, "at_money_bank")
	}
	// Đã qua serviceStationArrived là đã đứng trong vành 8 ô — CHÍNH chốt của
	// server trong bot_item_grant.lua:ValidateMoneyBankProximity. Đo lại lần nữa
	// ở đây bằng riêng ảnh chụp vị trí là dựng lại đúng vòng lặp cũ: bot tới nơi,
	// gate trên cho qua, gate này bác bỏ vì ảnh chụp còn cũ 5–10 giây, và lượt
	// nhận phi phong bị hoãn thêm một nhịp nữa (mục 10).
	return true, nil
}

func (station *mantleStation) keep(now time.Time) bool {
	if !station.reserved {
		return false
	}
	if station.reservation.mapID != station.world.MapTemplateID() ||
		station.reservation.mapIndex != station.world.MapIndex() {
		return false
	}
	// Mỏ neo lấy từ setting không có thực thể để đối chiếu; giữ chỗ đứng là đủ,
	// vì toạ độ sinh trong info.txt chính là chỗ server đặt Tạ Hiền.
	if !station.npcConfigured {
		npc, found := station.world.Entity(station.npcID)
		if !found || npc.TemplateID != mantleStationTemplateID ||
			mapdata.PointToCell(mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}) != mapdata.PointToCell(station.npcPoint) {
			return false
		}
	}
	if stationCellOccupied(mapdata.Cell{X: station.reservation.cellX,
		Y: station.reservation.cellY}, station.world.Entities(), station.world.SelfID()) {
		return false
	}
	return reserveCraftStationCell(station.reservation, station.token, now)
}

// selectStation chọn một Tiền Trang để đứng: ưu tiên thực thể sống trong ảnh
// chụp, và khi chưa thấy con nào thì DÙNG LUÔN toạ độ sinh trong setting.
//
// Bản cũ đòi bằng được thực thể sống rồi mới cấp chỗ đứng, nên khi Tạ Hiền chưa
// lọt vào ảnh chụp thế giới thì bot chỉ lảng vảng quanh điểm cấu hình cho tới
// khi hết hạn dò 90 giây, rồi lượt chết với NOT_AT_MONEY_BANK. Đo trên log
// 18/08/2026: 290/290 lượt phi phong chết đúng như vậy, và cả 290 dòng đều có
// item_id=0 actual_gs=0 — tức là CHƯA MỘT YÊU CẦU NÀO tới được server, kể cả
// lượt do thẻ Admin gọi tay.
//
// Dã Luyện Đại Sư đã làm đúng từ đầu (forge_controller.go:forgeStationTarget):
// thấy thực thể thì dùng, không thấy thì lấy điểm trong setting rồi đi tới. Chốt
// phía server (bot_item_grant.lua:ValidateMoneyBankProximity, nMoneyBankRange =
// 8 ô) chỉ đo khoảng cách tới NPC, KHÔNG đòi bot phải "nhìn thấy" nó — cùng lý
// do bot không cần đối thoại với Tạ Hiền mà gọi thẳng lên server.
//
// Trả về lỗi chỉ khi bản đồ này không có Tiền Trang nào cả; hết chỗ đứng thì trả
// (false, nil) để bên gọi xếp hàng chờ.
func (station *mantleStation) selectStation(self gsworld.Entity, now time.Time) (bool, error) {
	entities := station.world.Entities()
	matches := make([]gsworld.Entity, 0, 2)
	for _, entity := range entities {
		if entity.ID != self.ID && entity.TemplateID == mantleStationTemplateID {
			matches = append(matches, entity)
		}
	}
	hash := mantleStableHash(station.role)
	if len(matches) != 0 {
		sort.Slice(matches, func(left, right int) bool {
			if matches[left].Position.X != matches[right].Position.X {
				return matches[left].Position.X < matches[right].Position.X
			}
			return matches[left].Position.Y < matches[right].Position.Y
		})
		start := int(hash % uint64(len(matches)))
		for offset := range matches {
			npc := matches[(start+offset)%len(matches)]
			npcPoint := mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}
			if station.reserveAt(npcPoint, npc.ID, false, entities, hash, now) {
				return true, nil
			}
		}
		return false, nil
	}

	spots := station.spots[station.world.MapTemplateID()]
	if len(spots) == 0 {
		return false, errors.New("money bank map occurrence is unknown")
	}
	anchor, ok := nearestShopSpot(spots, self.Position)
	if !ok {
		return false, errors.New("money bank map occurrence is unknown")
	}
	if station.reserveAt(anchor, 0, true, entities, hash, now) {
		return true, nil
	}
	return false, nil
}

// reserve uses the same 2..8-cell placement helper as every other service NPC.
func (station *mantleStation) reserveAt(npcPoint mapdata.Point, npcID uint32, configured bool,
	entities []gsworld.Entity, hash uint64, now time.Time) bool {
	standPoint, key, reserved := reserveServiceStandPoint(station.world, station.mover,
		station.token, npcPoint, moneyBankTemplateID, entities, hash, now)
	if !reserved {
		return false
	}
	station.npcID = npcID
	station.npcPoint = npcPoint
	station.standPoint = standPoint
	station.reservation = key
	station.reserved = true
	station.npcConfigured = configured
	return true
}

func (station *mantleStation) release() {
	if station == nil {
		return
	}
	if station.reserved {
		releaseCraftStationCell(station.reservation, station.token)
	}
	station.npcID = 0
	station.npcPoint = mapdata.Point{}
	station.standPoint = mapdata.Point{}
	station.reservation = craftStationCellKey{}
	station.reserved = false
	station.npcConfigured = false
}

func mantleStableHash(value string) uint64 {
	hash := uint64(1469598103934665603)
	for index := range value {
		hash ^= uint64(value[index])
		hash *= 1099511628211
	}
	return hash
}

func abs32(value int32) int32 {
	if value < 0 {
		return -value
	}
	return value
}

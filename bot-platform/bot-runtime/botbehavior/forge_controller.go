package botbehavior

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	forgeOwner                       = "forge"
	maxCrystalExchangeBatches        = 8
	minAutomaticCrystalExchangeLevel = 4
	maxTransferEnhance               = 16
	forgeCheckpointVersion           = 1
	forgeStationProofTTL             = 2 * time.Minute
	forgeStationProbePollInterval    = time.Second
	forgeStationProbeTimeout         = 7 * time.Minute
	forgeStationRejectBackoffBase    = 15 * time.Second
	forgeStationRejectBackoffCap     = 5 * time.Minute
	forgeStationResolveTimeout       = 90 * time.Second
	// forgeStationWaitLogInterval là nhịp ghi FORGE_STATION_WAIT cho mỗi nhân
	// vật. 15 giây: đủ dựng lại toàn bộ quá trình tới quầy, mà 500 bot cũng chỉ
	// thêm khoảng 33 dòng mỗi giây cho cả hạm đội.
	forgeStationWaitLogInterval = 15 * time.Second
	forgeStationBackoffBase     = 1 * time.Second
	// Trần bậc thang chờ chỗ đứng ở quầy. Hạ 30 -> 8 giây: đĩa dịch vụ giờ có 832
	// ô nên "hết chỗ" gần như không còn xảy ra, và một lần trượt không đáng để bot
	// nằm chờ nửa phút. Ngân sách khung hình cho phép — xem forgeEnhancementSliceYield.
	forgeStationBackoffCap     = 8 * time.Second
	forgeStationBackoffStrikes = 5
	// forgeReplacementParkStrikes là số lần park LIÊN TIẾP của cùng một cặp
	// (oldID, newID) trước khi bỏ hẳn món thay thế. Xem parkReplacementConflict:
	// park chỉ có nghĩa khi ảnh chụp túi đồ còn có thể đổi, mà 12 lần × 5 giây là
	// một phút — quá đủ để mọi biên nhận đang bay kịp về.
	forgeReplacementParkStrikes = 12
	// forgeReplacementParkCooldown là quãng bỏ qua món thay thế đã cạn lượt thử.
	// Phải DÀI hơn RetryDelay (5 giây) nhiều lần, nếu không bộ lập kế hoạch chọn
	// lại đúng món đó ngay nhịp sau và vòng lặp chỉ chậm đi chứ không mất.
	forgeReplacementParkCooldown = 10 * time.Minute
	// Quãng lắng sau một lượt đổi ngũ hành hồn thạch. Hạ 5 -> 2 giây: đây chỉ là
	// chờ ảnh chụp túi đồ về, và biên nhận đã có hàng rào riêng.
	forgeExchangeSettleDelay  = 2 * time.Second
	forgeExchangePollInterval = 2 * time.Second
)

// ForgeControllerConfig contains the independent replacement and crystal
// exchange switches. The GameServer revalidates every direct transfer.
type ForgeControllerConfig struct {
	Role       string
	Generation uint64

	ActionTimeout time.Duration
	RetryDelay    time.Duration
}

// CrystalExchangeRequest is executed directly through AdminOperations, never
// through the item grant queue.
type CrystalExchangeRequest struct {
	FromLevel uint8
	ToLevel   uint8
	Bind      bool
	Batches   int
	SourceID  uint32
}

type targetedCrystalExchangeOperations interface {
	RequestCrystalExchangeFrom(role string, fromLevel, toLevel, bind, batches int,
		sourceID uint32, now time.Time) (string, error)
}

type crystalExchangeFlight struct {
	request      CrystalExchangeRequest
	requestID    string
	origin       string
	inputBefore  int
	outputBefore int
	receiptOK    bool
	deadline     time.Time
	nextPollAt   time.Time
}

// ForgeCheckpoint preserves only replacement work. Enhancement and crystal
// exchange already have independent authoritative receipt paths and are not
// safe to infer from a partially synchronized inventory after reconnect.
type ForgeCheckpoint struct {
	Version            uint8
	Role               string
	Phase              string
	Slot               uint8
	OldID              uint32
	NewID              uint32
	ExpectedEnhance    uint8
	TransferRequest    string
	RollbackReason     string
	Generation         uint64
	CapturedAtUnixNano int64
}

// ForgeSwitchRecoveryDetail describes an equipment switch whose native
// terminal packet was not observed or whose exact old/new item pair could not
// be reconciled. The connection supervisor must rebuild the session before
// any item lane is allowed to continue.
type ForgeSwitchRecoveryDetail struct {
	Reason            string
	Phase             string
	Slot              uint8
	OldID             uint32
	NewID             uint32
	PickRoom          uint8
	PickX             uint8
	PickY             uint8
	SendRevision      uint64
	TerminalDeadline  time.Time
	ResultSeen        bool
	ResultSuccess     bool
	ResultReconciled  bool
	TerminalSeen      bool
	Generation        uint64
	InventoryRevision uint64
}

func (checkpoint ForgeCheckpoint) HasState() bool {
	return checkpoint.OldID != 0 && checkpoint.NewID != 0 && checkpoint.Phase != "" &&
		checkpoint.Phase != forgeIdle.name()
}

type forgeState uint8

const (
	forgeIdle forgeState = iota
	forgeSubmitEnhance
	forgeWaitEnhanceReceipt
	forgeWaitEnhanceSync
	forgeSwitchNew
	forgeWaitSwitch
	forgeSubmitTransfer
	forgeWaitTransferReceipt
	forgeWaitTransferSync
	forgeRollbackOld
	forgeWaitRollback
)

func (state forgeState) name() string {
	switch state {
	case forgeSubmitEnhance:
		return "submit_enhance"
	case forgeWaitEnhanceReceipt:
		return "wait_enhance_receipt"
	case forgeWaitEnhanceSync:
		return "wait_enhance_sync"
	case forgeSwitchNew:
		return "switch_new"
	case forgeWaitSwitch:
		return "wait_switch"
	case forgeSubmitTransfer:
		return "submit_transfer"
	case forgeWaitTransferReceipt:
		return "wait_transfer_receipt"
	case forgeWaitTransferSync:
		return "wait_transfer_sync"
	case forgeRollbackOld:
		return "rollback_old"
	case forgeWaitRollback:
		return "wait_rollback"
	default:
		return "idle"
	}
}

// ForgeController serializes matrix enhancement, equipment replacement, and
// standalone crystal exchange. Replacement equips the candidate first, then
// asks the internal GameServer bridge to transfer the old enhancement.
type ForgeController struct {
	config                  ForgeControllerConfig
	log                     *botlog.Logger
	send                    Sender
	character               *gschar.Tracker
	inventory               *gsitem.Inventory
	operations              AdminOperations
	arbiter                 *ItemOperationArbiter
	limiter                 *OperationLimiter
	craftCatalog            *CraftCatalog
	world                   *gsworld.World
	mover                   *Mover
	stationSpots            map[int32][]mapdata.Point
	stationToken            uint64
	stationMapID            int32
	stationMapIndex         int32
	stationNPCPoint         mapdata.Point
	stationStandPoint       mapdata.Point
	stationReservation      craftStationCellKey
	stationHasReservation   bool
	stationReady            bool
	stationErrorAt          time.Time
	stationWaitStartedAt    time.Time
	stationWaitBackoffIndex int
	// stationWaitLogAt giới hạn nhịp ghi FORGE_STATION_WAIT.
	stationWaitLogAt          time.Time
	stationProofAt            time.Time
	stationProofMapGeneration uint64
	stationProofMapTemplateID int32
	stationProofSubWorldID    int32
	stationProofSelfID        uint32
	stationProbeRequest       string
	stationProbeOwner         TaskID
	stationProbeDeadline      time.Time
	stationProbeNextPollAt    time.Time
	stationProbeMapGeneration uint64
	stationProbeMapTemplateID int32
	stationProbeSubWorldID    int32
	stationProbeSelfID        uint32
	stationProbeStandPoint    mapdata.Point
	stationProbeRetryAt       time.Time
	stationProbeFailures      int

	state      forgeState
	stateSince time.Time
	blockedBy  string

	slot            uint8
	oldID           uint32
	newID           uint32
	expectedEnhance uint8

	switchResultSeen       bool
	switchResultOK         bool
	switchResultReconciled bool
	switchEndSeen          bool
	switchReconcileReason  string
	switchRecoveryReason   string
	switchResult           gsitem.SwitchResult
	switchPickRoom         uint8
	switchPickX            uint8
	switchPickY            uint8
	switchSendRevision     uint64
	switchTerminalDeadline time.Time
	transferRequest        string
	rollbackReason         string
	intentGeneration       uint64

	pendingExchange *CrystalExchangeRequest
	pendingOrigin   string
	exchangeFlight  *crystalExchangeFlight
	exchangeRetryAt time.Time
	// exchangeRepositions đếm số lần server trả forge_master_not_nearby cho MỘT
	// lượt đổi. Xem retryExchangeAtStation.
	exchangeRepositions int
	skippedUntil        map[uint32]time.Time
	qualityRejected     map[uint32]struct{}
	transferRejected    map[uint32]uint8
	blockedUntil        time.Time
	// replacementParks đếm số lần park LIÊN TIẾP của cùng một cặp (oldID, newID).
	// Xem parkReplacementConflict.
	replacementParks    int
	replacementParkPair [2]uint32

	enhancePlan             equipmentEnhancePlan
	enhanceRequest          string
	enhanceReceiptDeadline  time.Time
	enhanceSyncDeadline     time.Time
	enhanceReceiptConfirmed bool
	enhanceReceiptFence     *equipmentEnhancePlan
	enhanceRetryAt          time.Time
	enhanceSuppressed       []equipmentEnhanceInventoryKey
	enhanceSuppressedUntil  time.Time
	enhanceSliceMutations   int
	// enhanceSliceItemID là trang bị mà lượt cường hoá đang làm. Dùng để cắt lượt
	// đúng ở ranh giới giữa hai món; xem recordEnhancementMutation.
	enhanceSliceItemID uint32
	enhanceYieldUntil  time.Time
	// enhanceStationHoldSince là mốc bắt đầu giữ quầy Dã Luyện của lượt hiện tại,
	// được làm mới sau MỖI lần cường hoá/đổi đá thành công. Nó là đáy chống đứng
	// chết: còn kế hoạch thì giữ quầy, nhưng hết forgeEnhancementStationHold mà
	// không nhích được bước nào thì nhả để bot đi làm việc khác.
	enhanceStationHoldSince time.Time
}

func (c *ForgeController) SetCraftCatalog(catalog *CraftCatalog) {
	if c != nil {
		c.craftCatalog = catalog
	}
}

func NewForgeController(config ForgeControllerConfig, log *botlog.Logger, send Sender,
	character *gschar.Tracker, inventory *gsitem.Inventory, operations AdminOperations,
	arbiter *ItemOperationArbiter, limiter *OperationLimiter, world *gsworld.World,
	mover *Mover, stationSpots map[int32][]mapdata.Point) *ForgeController {

	if config.ActionTimeout <= 0 {
		config.ActionTimeout = 30 * time.Second
	}
	if config.RetryDelay <= 0 {
		config.RetryDelay = 5 * time.Minute
	}
	return &ForgeController{
		config:           config,
		log:              log,
		send:             send,
		character:        character,
		inventory:        inventory,
		operations:       operations,
		arbiter:          arbiter,
		limiter:          limiter,
		world:            world,
		mover:            mover,
		stationSpots:     stationSpots,
		stationToken:     nextCraftStationOwner(),
		skippedUntil:     make(map[uint32]time.Time),
		qualityRejected:  make(map[uint32]struct{}),
		transferRejected: make(map[uint32]uint8),
	}
}

// HoldingStation cho biết nhân vật ĐANG ĐỨNG ở quầy Dã Luyện đã đặt chỗ và vẫn
// còn việc cường hoá ở đó.
//
// Dùng để chặn chuỗi chế đồ kéo nhân vật đi khỏi quầy giữa chừng. Đây là van
// MỘT CHIỀU và có đáy: nó chỉ đúng khi đã đặt được chỗ thật, còn WorkPending tự
// hết hiệu lực theo forgeEnhancementStationHold (6 phút) nếu suốt quãng đó
// không nhích được bước nào.
//
// Vì sao cần: chế đồ và cường hoá đứng ở HAI NPC khác nhau, và
// TaskPriorityCraftCurrentEquipment (960) cao hơn TaskPriorityEnhanceEquipment
// (920). Khi chuỗi chế đồ còn việc, nó giành lại làn vật phẩm ngay sau mỗi nhịp
// nghỉ 2 giây của cường hoá rồi kéo nhân vật sang quầy chế đồ, và cường hoá lại
// kéo về. Đo trên phase14: 754 lần FORGE_STATION_READY nhưng chỉ 608 lần
// FORGE_ENHANCE_START — 0,81 món mỗi lượt tới quầy, nhiều nhân vật tới quầy 5-9
// lần mà chỉ đập được 1-4 món. Đây đúng là hiện tượng người vận hành mô tả:
// "cường hoá 1 món xong vẫn chạy đi chạy lại để cường hoá tiếp".
func (c *ForgeController) HoldingStation(now time.Time) bool {
	if c == nil || !c.stationHasReservation || !c.stationReady {
		return false
	}
	if c.world == nil || c.stationMapID != c.world.MapTemplateID() {
		return false
	}
	return c.WorkPending(now)
}

// Active reports whether the controller owns an item workflow.
func (c *ForgeController) Active() bool {
	if c == nil {
		return false
	}
	pendingOwned := c.pendingExchange != nil && c.arbiter != nil && c.arbiter.OwnedBy(forgeOwner)
	return c.state != forgeIdle && c.blockedBy == "" || c.exchangeFlight != nil || pendingOwned
}

func (c *ForgeController) InFlight() bool {
	if c == nil {
		return false
	}
	switch c.state {
	case forgeWaitEnhanceReceipt, forgeWaitSwitch, forgeWaitTransferReceipt,
		forgeWaitRollback:
		return true
	default:
		return c.exchangeFlight != nil && !c.exchangeFlight.receiptOK
	}
}

func (c *ForgeController) AwaitingSnapshot() bool {
	if c == nil {
		return false
	}
	return c.state == forgeWaitEnhanceSync || c.state == forgeWaitTransferSync ||
		c.exchangeFlight != nil && c.exchangeFlight.receiptOK
}

func (c *ForgeController) Blocked() (string, bool) {
	if c == nil || c.blockedBy == "" {
		return "", false
	}
	return c.blockedBy, true
}

func (c *ForgeController) ParkedReplacement() bool {
	return c != nil && c.blockedBy != "" && c.isTransferActive()
}

// RecoveryRequired reports a fail-closed native switch. The Forge controller
// intentionally keeps the item arbiter until the connection is rebuilt, so a
// late packet from the old request cannot be mistaken for a later workflow.
func (c *ForgeController) RecoveryRequired() bool {
	_, required := c.RecoveryDetail()
	return required
}

// RecoveryDetail exposes enough transaction identity for the Bot/session
// supervisor to log and request an authoritative reconnect.
func (c *ForgeController) RecoveryDetail() (ForgeSwitchRecoveryDetail, bool) {
	if c == nil || c.switchRecoveryReason == "" {
		return ForgeSwitchRecoveryDetail{}, false
	}
	revision := uint64(0)
	if c.inventory != nil {
		revision = c.inventory.Revision()
	}
	return ForgeSwitchRecoveryDetail{
		Reason:            c.switchRecoveryReason,
		Phase:             c.state.name(),
		Slot:              c.slot,
		OldID:             c.oldID,
		NewID:             c.newID,
		PickRoom:          c.switchPickRoom,
		PickX:             c.switchPickX,
		PickY:             c.switchPickY,
		SendRevision:      c.switchSendRevision,
		TerminalDeadline:  c.switchTerminalDeadline,
		ResultSeen:        c.switchResultSeen,
		ResultSuccess:     c.switchResultSeen && c.switchResultOK,
		ResultReconciled:  c.switchResultReconciled,
		TerminalSeen:      c.switchEndSeen,
		Generation:        c.intentGeneration,
		InventoryRevision: revision,
	}, true
}

// forgeStationResolution phân loại vì sao quầy chưa sẵn sàng. Hạn 90 giây chỉ
// được chạy khi quầy THẬT SỰ không giải được — xem EnsureStation.
type forgeStationResolution uint8

const (
	// forgeStationResolutionReady: đã đứng ở quầy.
	forgeStationResolutionReady forgeStationResolution = iota
	// forgeStationResolutionUnresolved: chưa biết mình đứng đâu, hoặc không xin
	// được ô đứng nào quanh NPC. Đây mới là thứ đáng bỏ cuộc.
	forgeStationResolutionUnresolved
	// forgeStationResolutionTravelling: đã giữ được chỗ, chân đang trên đường
	// tới. Một chuyến đi đang chạy không phải bằng chứng quầy hỏng.
	forgeStationResolutionTravelling
)

func (c *ForgeController) EnsureStation(now time.Time) (bool, error) {
	if c == nil {
		return false, errors.New("forge controller is nil")
	}
	resolution, err := c.ensureReservedStation(now)
	if err != nil {
		c.invalidateStationProof()
		if c.stationErrorAt.IsZero() || now.Sub(c.stationErrorAt) >= 30*time.Second {
			c.stationErrorAt = now
			c.logError("FORGE_STATION_UNAVAILABLE", "error", err)
		}
		return false, err
	}
	if resolution != forgeStationResolutionReady {
		c.invalidateStationProof()
		// Quãng CHẠY TỚI quầy không được tiêu hạn chờ.
		//
		// forgeStationResolveTimeout là hạn cho câu hỏi "có quầy nào để tới
		// không", không phải cho câu hỏi "đi tới đó mất bao lâu". Bản cũ gộp cả
		// hai vào một đồng hồ tường chạy liên tục, kể cả trong những nhịp tác vụ
		// không cầm làn di chuyển, nên nợ thời gian của các lần trước dồn lại và
		// cú tới quầy kế tiếp bị đánh trượt ngay ở chặng đầu tiên.
		//
		// Đo trên log 26/08/2026, QuáchTĩnh lúc 01:10:14.295: FORGE_STATION_RESERVED,
		// MOVE_PLAN 7 chặng, MOVE_LEG_SENT chặng 1 — rồi FAILED_RETRYABLE
		// forge_station_unavailable trong CÙNG một mili giây, nhả sạch lease, và
		// FOLLOW_LEADER kéo nhân vật đi ngay nhịp sau. Toàn hạm đội 46 lần như
		// vậy. Đây là mục 1, và là vòng "quay lại cường hoá tiếp" ở mục 2.
		//
		// Chỉ đóng băng khi chân THẬT SỰ đang đi. Mover rảnh mà vẫn chưa tới nơi
		// là chuyện khác hẳn — lệnh đi bị từ chối — và cái đó thì phải tính giờ.
		if resolution == forgeStationResolutionTravelling {
			c.stationWaitStartedAt = time.Time{}
			c.stationWaitBackoffIndex = 0
			return false, nil
		}
		if c.stationWaitStartedAt.IsZero() {
			c.stationWaitStartedAt = now
			c.stationWaitBackoffIndex = 0
		}
		if now.Sub(c.stationWaitStartedAt) >= forgeStationResolveTimeout {
			c.stationWaitStartedAt = time.Time{}
			c.stationWaitBackoffIndex = 0
			c.releaseStationReservation()
			return false, fmt.Errorf("forge master station unresolvable for %s on map %d",
				forgeStationResolveTimeout, c.world.MapTemplateID())
		}
		return false, nil
	}
	self, known := c.world.Self()
	if !known {
		c.invalidateStationProof()
		if c.stationWaitStartedAt.IsZero() {
			c.stationWaitStartedAt = now
			c.stationWaitBackoffIndex = 0
		}
		return false, nil
	}
	if !c.nearForgeStation(self) {
		// Chỉ hạ cờ khi bằng chứng "đã rời quầy" còn MỚI. Xem stationEvidenceStale:
		// ảnh chụp cũ mà lật cờ thì quầy chớp tắt và probe bắn lại vô ích.
		if !c.stationReady || !c.stationEvidenceStale(self, now) {
			c.invalidateStationProof()
			if c.stationWaitStartedAt.IsZero() {
				c.stationWaitStartedAt = now
				c.stationWaitBackoffIndex = 0
			}
			return false, nil
		}
	}
	if !c.stationReady {
		c.stationReady = true
		c.stationErrorAt = time.Time{}
		c.stationWaitStartedAt = time.Time{}
		c.stationWaitBackoffIndex = 0
		c.logEvent("FORGE_STATION_READY", "template", forgeMasterTemplateID,
			"npc_x", c.stationNPCPoint.X, "npc_y", c.stationNPCPoint.Y,
			"stand_x", c.stationStandPoint.X, "stand_y", c.stationStandPoint.Y)
	}
	if c.validStationProof(now) {
		return true, nil
	}
	return c.ensureServerStationProof(now)
}

func (c *ForgeController) ensureReservedStation(now time.Time) (forgeStationResolution, error) {
	if c == nil || c.world == nil || c.mover == nil {
		return forgeStationResolutionUnresolved, errors.New("forge station is unavailable")
	}
	self, known := c.world.Self()
	if !known {
		return forgeStationResolutionUnresolved, nil
	}
	target, found := c.forgeStationTarget(self)
	if !found {
		c.releaseStationReservation()
		return forgeStationResolutionUnresolved,
			fmt.Errorf("forge master is unavailable on map %d", c.world.MapTemplateID())
	}
	targetCell := mapdata.PointToCell(target)
	selectionMatches := c.stationHasReservation &&
		c.stationMapID == c.world.MapTemplateID() && c.stationMapIndex == c.world.MapIndex() &&
		mapdata.PointToCell(c.stationNPCPoint) == targetCell &&
		!stationCellOccupied(mapdata.Cell{X: c.stationReservation.cellX,
			Y: c.stationReservation.cellY}, c.world.Entities(), c.world.SelfID())
	if selectionMatches && !reserveCraftStationCell(c.stationReservation, c.stationToken, now) {
		selectionMatches = false
	}
	if !selectionMatches {
		c.releaseStationReservation()
		standPoint, key, reserved := reserveServiceStandPoint(c.world, c.mover, c.stationToken,
			target, forgeMasterTemplateID, c.world.Entities(), c.stationHash(), now)
		if !reserved {
			return forgeStationResolutionUnresolved, nil
		}
		c.stationMapID = c.world.MapTemplateID()
		c.stationMapIndex = c.world.MapIndex()
		c.stationNPCPoint = target
		c.stationStandPoint = standPoint
		c.stationReservation = key
		c.stationHasReservation = true
		c.logEvent("FORGE_STATION_RESERVED",
			"template", forgeMasterTemplateID,
			"npc_x", target.X, "npc_y", target.Y,
			"stand_x", standPoint.X, "stand_y", standPoint.Y)
	} else {
		c.stationNPCPoint = target
	}

	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	arrived, evidence := serviceStationArrival(c.mover, from, c.stationStandPoint, c.stationNPCPoint)
	if !arrived {
		if c.mover.Busy() {
			c.mover.Tick(now)
		} else {
			c.mover.GoToExactCell(now, c.stationStandPoint, true)
		}
		travelling := c.mover.Busy()
		// Một dòng mỗi 15 giây cho mỗi nhân vật. Đây là chỗ duy nhất trả lời được
		// "nó đứng cách quầy bao xa và vì sao chưa được coi là đã tới" — thiếu nó
		// thì mọi vòng lặp ở quầy chỉ hiện ra dưới dạng station_resolution_pending
		// lặp đi lặp lại (3.804 dòng trong 27 phút, đo ngày 26/08/2026).
		if c.stationWaitLogAt.IsZero() || now.Sub(c.stationWaitLogAt) >= forgeStationWaitLogInterval {
			c.stationWaitLogAt = now
			c.logEvent("FORGE_STATION_WAIT",
				"evidence", evidence, "travelling", travelling,
				"self_x", from.X, "self_y", from.Y,
				"stand_x", c.stationStandPoint.X, "stand_y", c.stationStandPoint.Y,
				"npc_x", c.stationNPCPoint.X, "npc_y", c.stationNPCPoint.Y,
				"npc_distance", int(mapdata.Distance(from, c.stationNPCPoint)),
				"band_mps", int(serviceStationBandMPS),
				"position_age_ms", now.Sub(self.PositionObservedAt).Milliseconds(),
				"wait_started", !c.stationWaitStartedAt.IsZero())
		}
		if travelling {
			return forgeStationResolutionTravelling, nil
		}
		return forgeStationResolutionUnresolved, nil
	}
	if c.mover.Busy() {
		c.mover.Stop(now, "at_forge_master")
	}
	return forgeStationResolutionReady, nil
}

func (c *ForgeController) forgeStationTarget(self gsworld.Entity) (mapdata.Point, bool) {
	if c == nil || c.world == nil {
		return mapdata.Point{}, false
	}
	if npc, found := c.world.NearestByTemplate(forgeMasterTemplateID, self.Position); found {
		return mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}, true
	}
	return nearestShopSpot(c.stationSpots[c.world.MapTemplateID()], self.Position)
}

func (c *ForgeController) stationHash() uint64 {
	hash := uint64(1469598103934665603)
	identity := c.config.Role
	if identity == "" {
		identity = fmt.Sprintf("forge:%d", c.stationToken)
	}
	for index := range identity {
		hash ^= uint64(identity[index])
		hash *= 1099511628211
	}
	return hash
}

func (c *ForgeController) releaseStationReservation() {
	if c == nil {
		return
	}
	if c.stationHasReservation {
		releaseCraftStationCell(c.stationReservation, c.stationToken)
	}
	c.clearStationProof()
	c.clearStationProbe()
	c.stationMapID = 0
	c.stationMapIndex = 0
	c.stationNPCPoint = mapdata.Point{}
	c.stationStandPoint = mapdata.Point{}
	c.stationReservation = craftStationCellKey{}
	c.stationHasReservation = false
}

// StationWaitEligibleAt trả về thời điểm được thử lại tiếp theo theo bậc thang
// backoff 1s/2s/4s/8s/16s/30s. Giới hạn cap để việc chờ di chuyển tới trạm
// không còn quét lại mỗi 500ms — nguồn gốc churn 466-478 transition/s ở phase 4.
func (c *ForgeController) StationWaitEligibleAt(now time.Time) time.Time {
	if c == nil {
		return now.Add(forgeStationBackoffBase)
	}
	if c.stationProbeRetryAt.After(now) {
		return c.stationProbeRetryAt
	}
	if c.stationProbeRequest != "" {
		if c.stationProbeNextPollAt.After(now) {
			return c.stationProbeNextPollAt
		}
		return now.Add(forgeStationProbePollInterval)
	}
	if c.stationWaitBackoffIndex < 1 {
		c.stationWaitBackoffIndex = 1
	}
	delay := time.Duration(1<<(c.stationWaitBackoffIndex-1)) * forgeStationBackoffBase
	if delay > forgeStationBackoffCap {
		delay = forgeStationBackoffCap
	}
	if c.stationWaitBackoffIndex < forgeStationBackoffStrikes {
		c.stationWaitBackoffIndex++
	}
	return now.Add(delay)
}

func (c *ForgeController) recordStationProof(now time.Time) {
	if c == nil || c.world == nil {
		return
	}
	self, ok := c.world.Self()
	if !ok || !c.nearForgeStation(self) {
		c.invalidateStationProof()
		return
	}
	c.clearStationProbe()
	c.stationReady = true
	c.stationProofAt = now
	c.stationProofMapGeneration = c.world.MapGeneration()
	c.stationProofMapTemplateID = c.world.MapTemplateID()
	c.stationProofSubWorldID = c.world.MapIndex()
	c.stationProofSelfID = self.ID
	c.stationProbeFailures = 0
	c.stationProbeRetryAt = time.Time{}
}

// invalidateStationProof huỷ BẰNG CHỨNG chỗ đứng, và chỉ bằng chứng. Nó KHÔNG
// còn huỷ luôn lần thăm dò đang bay.
//
// Vứt probe ở đây là nguồn của một vòng lãng phí trọn vẹn. Ảnh chụp thế giới của
// bot chớp liên tục — NPC ra vào tầm nhìn, thực thể được đánh số lại — nên
// nearForgeStation trượt vài nhịp là chuyện thường. Mỗi lần trượt, hàm này xoá
// stationProbeRequest, biên nhận đang trên đường về không còn ai nhận, và nhịp
// sau bot gửi một gói thăm dò MỚI cho đúng NPC đó, đúng chỗ đứng đó.
//
// Đo trên log 24/08/2026: nhân vật LiuZhigang bắn 116 lần FORGE_STATION_PROBE
// trong 16 phút — đều đặn 2,4 giây một lần, cùng map 29, cùng stand
// (50672,129520), cùng NPC 3574 — và KHÔNG một lần nào ghi được
// FORGE_STATION_PROBE_OK. Trên toàn hạm đội, FORGE_STATION_PROBE chiếm
// 1.474/3.393 = 43% TOÀN BỘ lệnh bot, trong khi nó chỉ là một phép hỏi
// "tôi đứng đúng chỗ chưa". Phía Lua mỗi lệnh gọi KNpc.GetAroundNpcList bán
// kính 20 ô trên một tiến trình đơn luồng 18 FPS — đó là phần đóng góp của bot
// vào LostFps sau khi đăng nhập.
//
// Giữ lại probe là an toàn: ensureServerStationProof luôn gọi
// stationProbeContextMatches trước khi nhận biên nhận, và chính hàm đó dọn probe
// khi bối cảnh đã đổi thật (map, map index, thế hệ map, chỗ đứng, id nhân vật).
// Bối cảnh chớp rồi trở lại nguyên trạng thì biên nhận vẫn dùng được.
func (c *ForgeController) invalidateStationProof() {
	if c == nil {
		return
	}
	c.stationReady = false
	c.clearStationProof()
}

func (c *ForgeController) clearStationProof() {
	if c == nil {
		return
	}
	c.stationProofAt = time.Time{}
	c.stationProofMapGeneration = 0
	c.stationProofMapTemplateID = 0
	c.stationProofSubWorldID = 0
	c.stationProofSelfID = 0
}

func (c *ForgeController) clearStationProbe() {
	if c == nil {
		return
	}
	c.stationProbeRequest = ""
	c.stationProbeOwner = ""
	c.stationProbeDeadline = time.Time{}
	c.stationProbeNextPollAt = time.Time{}
	c.stationProbeMapGeneration = 0
	c.stationProbeMapTemplateID = 0
	c.stationProbeSubWorldID = 0
	c.stationProbeSelfID = 0
	c.stationProbeStandPoint = mapdata.Point{}
}

func (c *ForgeController) validStationProof(now time.Time) bool {
	if c == nil || c.world == nil || !c.stationReady {
		return false
	}
	if c.stationProofAt.IsZero() {
		return false
	}
	if c.world.MapGeneration() != c.stationProofMapGeneration ||
		c.world.MapTemplateID() != c.stationProofMapTemplateID ||
		c.world.MapIndex() != c.stationProofSubWorldID {
		c.invalidateStationProof()
		return false
	}
	if now.Before(c.stationProofAt) {
		c.invalidateStationProof()
		return false
	}
	self, ok := c.world.Self()
	if !ok || self.ID != c.stationProofSelfID {
		c.invalidateStationProof()
		return false
	}
	if !c.nearForgeStation(self) && !c.stationEvidenceStale(self, now) {
		c.invalidateStationProof()
		return false
	}
	if c.stationHasReservation && !reserveCraftStationCell(c.stationReservation, c.stationToken, now) {
		c.invalidateStationProof()
		return false
	}
	if now.Sub(c.stationProofAt) > forgeStationProofTTL {
		c.clearStationProof()
		return false
	}
	return true
}

func (c *ForgeController) ensureServerStationProof(now time.Time) (bool, error) {
	if c == nil || c.world == nil || !c.stationReady {
		return false, nil
	}
	if c.operations == nil {
		return false, errors.New("forge station server probe is unavailable")
	}
	if c.stationProbeRetryAt.After(now) {
		return false, nil
	}
	if c.stationProbeRequest != "" {
		if !c.stationProbeContextMatches() {
			c.clearStationProbe()
			c.clearStationProof()
			return false, nil
		}
		if c.stationProbeNextPollAt.After(now) {
			return false, nil
		}
		c.stationProbeNextPollAt = now.Add(forgeStationProbePollInterval)
		status, detail, tracking := inspectAdminOperation(c.operations, c.stationProbeRequest)
		if tracking != adminOperationTrackingReceipt {
			// Hạn chót áp cho MỌI trạng thái không phải biên nhận, không riêng
			// adminOperationTrackingMissing.
			//
			// Bản cũ chỉ dọn khi sổ lệnh nói "không thấy request này". Một request
			// đứng ở adminOperationTrackingPending — hoặc Unknown vì cầu nối không
			// cài AdminOperationPendingReader — thì KHÔNG nhánh nào chạm tới hạn
			// chót, và probe treo vĩnh viễn.
			//
			// Hậu quả lan xa hơn chính nó: ensureForgeStation trả WAITING_RECEIPT
			// với pending_operation = stationProbeRequest, nên ENHANCE_EQUIPMENT
			// đứng chờ biên nhận không bao giờ về; và youlongAdmissionBlock trả
			// "youlong_forge_station_probe_in_flight" nên Du Long cũng đứng theo.
			//
			// Đo trên soak 25/08: char_id=d04b10c1a41d giữ ENHANCE_EQUIPMENT ở
			// WAITING_RECEIPT với progress_age_ms=612211 (hơn mười phút) và
			// pending_operation là đúng một request_id probe; toàn hạm đội có 11
			// nhân vật đỗ cùng kiểu.
			if !c.stationProbeDeadline.IsZero() && !now.Before(c.stationProbeDeadline) {
				c.logEvent("FORGE_STATION_PROBE_TIMEOUT", "request_id", c.stationProbeRequest,
					"tracking", int(tracking),
					"waited_seconds", int(now.Sub(c.stationProbeDeadline.
						Add(-forgeStationProbeTimeout)).Seconds()))
				c.clearStationProbe()
				c.rejectForgeStation(now, "forge_station_probe_timeout")
			}
			return false, nil
		}
		requestID := c.stationProbeRequest
		c.clearStationProbe()
		if status != "OK" {
			c.rejectForgeStation(now, detail)
			return false, nil
		}
		c.recordStationProof(now)
		if !c.validStationProof(now) {
			return false, nil
		}
		c.logEvent("FORGE_STATION_PROBE_OK", "request_id", requestID, "detail", detail)
		return true, nil
	}
	operations, ok := c.operations.(ForgeStationProbeOperations)
	if !ok {
		return false, errors.New("forge station server probe is unavailable")
	}
	self, known := c.world.Self()
	if !known || !c.nearForgeStation(self) || !c.allow(now) {
		return false, nil
	}
	requestID, err := operations.RequestForgeStationProbe(c.config.Role, now)
	if err != nil {
		return false, fmt.Errorf("request forge station probe: %w", err)
	}
	if requestID == "" {
		return false, errors.New("forge station probe request id is missing")
	}
	c.stationProbeRequest = requestID
	c.stationProbeDeadline = now.Add(forgeStationProbeTimeout)
	c.stationProbeNextPollAt = now.Add(forgeStationProbePollInterval)
	c.stationProbeMapGeneration = c.world.MapGeneration()
	c.stationProbeMapTemplateID = c.world.MapTemplateID()
	c.stationProbeSubWorldID = c.world.MapIndex()
	c.stationProbeSelfID = self.ID
	c.stationProbeStandPoint = c.stationStandPoint
	c.logEvent("FORGE_STATION_PROBE_REQUESTED", "request_id", requestID,
		"map_id", c.stationProbeMapTemplateID, "map_index", c.stationProbeSubWorldID,
		"stand_x", c.stationProbeStandPoint.X, "stand_y", c.stationProbeStandPoint.Y)
	return false, nil
}

func (c *ForgeController) stationProbeContextMatches() bool {
	if c == nil || c.world == nil || c.stationProbeRequest == "" ||
		c.world.MapGeneration() != c.stationProbeMapGeneration ||
		c.world.MapTemplateID() != c.stationProbeMapTemplateID ||
		c.world.MapIndex() != c.stationProbeSubWorldID ||
		c.stationStandPoint != c.stationProbeStandPoint {
		return false
	}
	self, known := c.world.Self()
	return known && self.ID == c.stationProbeSelfID && c.nearForgeStation(self)
}

func (c *ForgeController) rejectForgeStation(now time.Time, detail string) time.Time {
	if c == nil {
		return now.Add(forgeStationRejectBackoffBase)
	}
	c.invalidateStationProof()
	c.releaseStationReservation()
	c.stationProbeFailures++
	delay := forgeStationRejectBackoffBase
	for strike := 1; strike < c.stationProbeFailures && delay < forgeStationRejectBackoffCap; strike++ {
		delay *= 2
		if delay >= forgeStationRejectBackoffCap {
			delay = forgeStationRejectBackoffCap
			break
		}
	}
	c.stationProbeRetryAt = now.Add(delay)
	c.stationWaitStartedAt = time.Time{}
	c.stationWaitBackoffIndex = 0
	c.logError("FORGE_STATION_REJECTED", "detail", detail,
		"failure", c.stationProbeFailures, "retry_after", delay)
	return c.stationProbeRetryAt
}

func forgeStationRejection(detail string) bool {
	detail = strings.ToLower(strings.TrimSpace(detail))
	return strings.Contains(detail, "forge_master_not_nearby") ||
		strings.Contains(detail, "forge_master_absent") ||
		strings.Contains(detail, "forge_player_position_unavailable") ||
		strings.Contains(detail, "forge_station_probe")
}

// nearForgeStation đo bằng VÀNH DỊCH VỤ của NPC, không đòi đúng ô đã đặt chỗ.
//
// Bản cũ đòi `PointToCell(from) == PointToCell(stationStandPoint)`, và đó là hai
// lỗi chồng lên nhau:
//
//   - Ô đã đặt chỗ không phải là ô bot dừng chân. Bot KHÔNG được đứng chồng lên
//     nhau, nên Mover.normalizedDestination thường nắn đích sang ô bên cạnh khi
//     ô kia đã có người; lúc đó phép so ô không bao giờ khớp.
//   - Vị trí của chính bot đi theo vòng đồng bộ round-robin của region, tức là
//     ảnh chụp của 5–10 giây trước. Ngay sau khi tới nơi, phép so vẫn báo "chưa
//     tới" thêm vài giây nữa.
//
// Cả hai làm stationReady chớp tắt: EnsureStation gọi invalidateStationProof rồi
// nhịp sau lại ghi FORGE_STATION_READY và bắn thêm một probe. Đo trên log
// 26/08/2026: 614 FORGE_STATION_READY nhưng chỉ 364 probe và 470 lần đập —
// đúng "chạy tới dã luyện đại sư rồi bỏ đi, quay lại rất nhiều lần" ở mục 1.
//
// Vành dịch vụ mới là thước đúng: chốt thật nằm ở server (probe proximity trả
// range_cells = 8) và bot không hề chạm vào NPC, nó chỉ cần đứng đủ gần.
func (c *ForgeController) nearForgeStation(self gsworld.Entity) bool {
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if c.stationHasReservation && c.stationMapID == c.world.MapTemplateID() &&
		c.stationMapIndex == c.world.MapIndex() {
		// Cùng một thước với ensureReservedStation. Hai nơi dùng hai bằng chứng
		// khác nhau là tự dựng lại đúng vòng lặp cũ ở một cổng muộn hơn:
		// ensureReservedStation công nhận "đã tới" nhờ trí nhớ của Mover, rồi
		// ngay dòng sau nearForgeStation lại chỉ nhìn ảnh chụp vị trí đã cũ 5–10
		// giây và bác bỏ, nên FORGE_STATION_READY không bao giờ được ghi.
		return serviceStationArrived(c.mover, from, c.stationStandPoint, c.stationNPCPoint)
	}
	target, found := c.forgeStationTarget(self)
	if !found {
		return false
	}
	return withinServiceStationBand(from, target)
}

// stationEvidenceStale cho biết ảnh chụp vị trí của chính bot đã cũ tới mức
// không còn là bằng chứng "đã rời quầy".
//
// Cùng một phép đo với phase6SyncWindow: hai vòng round-robin của region cộng
// một biên. Không biết thì GIỮ NGUYÊN kết luận cũ, đừng lật ngược nó — lật
// ngược chính là cái làm quầy chớp tắt.
func (c *ForgeController) stationEvidenceStale(self gsworld.Entity, now time.Time) bool {
	if c == nil || c.world == nil || self.PositionObservedAt.IsZero() || now.IsZero() {
		return false
	}
	cadence := c.world.SyncCadence()
	if cadence <= 0 {
		cadence = phase6AssumedSyncCadence
	}
	window := 2*cadence + phase6SyncWindowMargin
	if window > phase6SyncWindowCeiling {
		window = phase6SyncWindowCeiling
	}
	age := now.Sub(self.PositionObservedAt)
	return age > 0 && age > window
}

// StandingAtStation cho biết nhân vật ĐANG ĐỨNG ở quầy Dã Luyện đã đặt chỗ và
// còn một biên nhận đang chờ hoặc còn việc để làm ở đó.
//
// Dùng để giữ làn di chuyển suốt quãng chờ. Không có nó, ensureForgeStation trả
// WAITING_RECEIPT mà KHÔNG giữ lease MOVEMENT mỗi khi chân đã dừng, và trong
// đúng khe đó FOLLOW_LEADER / RETURN_TO_HOME_MAP / CRAFT_CURRENT_LEVEL_EQUIPMENT
// giành lấy làn rồi kéo nhân vật đi. Đo trên log 26/08/2026: 71 lần bàn giao
// ENHANCE_EQUIPMENT -> FOLLOW_LEADER và 106/110 lần giằng co
// TRANSFER_ENHANCEMENT <-> CRAFT_CURRENT_LEVEL_EQUIPMENT — đúng "cường hoá được
// 1 lần xong bỏ đi rồi quay lại" ở mục 2.
func (c *ForgeController) StandingAtStation(now time.Time) bool {
	return c != nil && c.stationReady && c.StationErrandActive(now)
}

// StationErrandActive cho biết CHUYẾN ĐI tới quầy còn dở dang: đã giữ được chỗ
// đứng trên đúng map hiện tại và vẫn còn việc phải làm ở đó — bất kể lúc này
// chân đang chạy hay đang đứng.
//
// Vì sao phải tách khỏi StandingAtStation: làn di chuyển trước đây chỉ được giữ
// khi Mover.Busy() hoặc khi ĐÃ tới quầy. Nhưng một hành trình tới quầy KHÔNG
// bận liên tục — Mover.rest() đưa state về idle giữa hai chặng, và giữa hai
// nhịp task cũng có khe. Trong đúng những khe đó FOLLOW_LEADER giành lấy làn và
// kéo nhân vật đi ngược lại; nhịp sau tác vụ vật phẩm lấy lại làn rồi đi lại từ
// đầu. Đó chính là "chạy tới Dã Luyện Đại Sư xong bỏ đi rồi quay lại rất nhiều
// lần" ở mục 1 và "cường hoá xong bỏ đi" ở mục 2, 3.
//
// Đo trên log 26/08/2026 (36 nhân vật, 24 phút): làn MOVEMENT đổi chủ 29.511
// lần — 11.179 lần về FOLLOW_LEADER và 8.409 lần về CRAFT_CURRENT_LEVEL_EQUIPMENT
// — và 671 dòng MOVE_STOP reason=movement_lease_preempted, trong đó 378 cắt
// ngang đúng CRAFT_CURRENT_LEVEL_EQUIPMENT. FORGE_STATION_WAIT ghi
// evidence=journey_ended_outside_band 68 lần: hành trình KẾT THÚC khi còn cách
// quầy 3.300–6.400 MPS, tức nó bị cắt chứ không phải đi chưa tới.
//
// Chuyến đi sở hữu làn, không phải chặng đi. Đáy chống ghim vẫn còn nguyên:
// WorkPending trả false khi bậc thang lùi vượt quá quãng nghỉ giữa hai bước, và
// watchdog lease vật phẩm vẫn gọi AbandonOverdue.
func (c *ForgeController) StationErrandActive(now time.Time) bool {
	if c == nil || !c.stationHasReservation || c.world == nil {
		return false
	}
	if c.stationMapID != c.world.MapTemplateID() || c.stationMapIndex != c.world.MapIndex() {
		return false
	}
	return c.stationProbeRequest != "" || c.WorkPending(now)
}

// QueueCrystalExchange schedules one adjacent-level exchange.
func (c *ForgeController) QueueCrystalExchange(request CrystalExchangeRequest) error {
	if c == nil {
		return errors.New("forge controller is nil")
	}
	if c.state != forgeIdle || c.pendingExchange != nil || c.exchangeFlight != nil {
		return errors.New("forge controller is already active")
	}
	if request.Batches < 1 || request.Batches > maxCrystalExchangeBatches {
		return fmt.Errorf("crystal exchange batches must be in 1..%d", maxCrystalExchangeBatches)
	}
	if request.ToLevel == request.FromLevel+1 {
		if _, err := gsenhance.UpgradeIntent(request.FromLevel); err != nil {
			return err
		}
	} else if request.FromLevel == request.ToLevel+1 {
		if _, err := gsenhance.DowngradeIntent(request.FromLevel); err != nil {
			return err
		}
	} else {
		return gsenhance.ErrInvalidExchangeLevel
	}
	copy := request
	c.pendingExchange = &copy
	c.pendingOrigin = "queued"
	return nil
}

// Handle records authoritative equipment-switch results. Direct enhancement
// uses the admin receipt plus inventory sync and has no native result packet.
func (c *ForgeController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if c == nil {
		return false
	}
	switch packet.Protocol {
	case gsitem.ProtocolSwitchResult:
		if c.state != forgeWaitSwitch && c.state != forgeWaitRollback {
			return false
		}
		result, ok := gsitem.ParseSwitchResult(packet.Payload)
		if !ok {
			c.requireSwitchRecovery(now, "malformed_switch_result")
			return true
		}
		if c.switchEndSeen {
			c.logError("FORGE_SWITCH_RESULT_AFTER_END", "phase", c.state.name(),
				"old_id", c.oldID, "new_id", c.newID, "success", result.Success)
			return true
		}
		if c.switchResultSeen {
			if result != c.switchResult {
				c.switchReconcileReason = "conflicting_switch_results"
				c.logError("FORGE_SWITCH_RESULT_CONFLICT", "phase", c.state.name(),
					"old_id", c.oldID, "new_id", c.newID,
					"first_success", c.switchResult.Success, "duplicate_success", result.Success)
			} else if result.Success && !c.switchResultReconciled &&
				c.switchReconcileReason != "conflicting_switch_results" {
				c.switchResultReconciled = c.applySwitchLocal()
				if c.switchResultReconciled {
					c.switchReconcileReason = ""
				}
			}
			return true
		}
		c.switchResultSeen = true
		c.switchResultOK = result.Success
		c.switchResult = result
		c.switchTerminalDeadline = now.Add(c.config.ActionTimeout)
		if result.Success {
			c.switchResultReconciled = c.applySwitchLocal()
			if !c.switchResultReconciled {
				c.switchReconcileReason = "switch_inventory_changed"
			}
		} else if !c.switchResultMatchesRequest(result) {
			c.switchReconcileReason = "switch_rejected_tuple_mismatch"
		}
		c.logEvent("FORGE_SWITCH_RESULT", "phase", c.state.name(), "old_id", c.oldID,
			"new_id", c.newID, "success", result.Success,
			"reconciled", c.switchResultReconciled, "terminal_pending", true)
		return true
	case gsitem.ProtocolSwitchEnd:
		if c.state != forgeWaitSwitch && c.state != forgeWaitRollback {
			return false
		}
		if c.switchEndSeen {
			return true
		}
		// Native code unlocks the switch context only here. A 141 without 126 is
		// its explicit early-rejection path; it must never be inferred as success.
		c.switchEndSeen = true
		if c.switchResultSeen && c.switchResultOK && !c.switchResultReconciled &&
			c.switchReconcileReason != "conflicting_switch_results" {
			c.switchResultReconciled = c.applySwitchLocal()
			if c.switchResultReconciled {
				c.switchReconcileReason = ""
			}
		}
		c.logEvent("FORGE_SWITCH_END", "phase", c.state.name(), "old_id", c.oldID,
			"new_id", c.newID, "result_seen", c.switchResultSeen,
			"result_success", c.switchResultSeen && c.switchResultOK,
			"reconciled", c.switchResultReconciled)
		if c.blockedBy != "" {
			c.resumeParkedSwitchTerminal(now)
		}
		return true
	}
	return false
}

// Tick advances at most one packet or internal admin request.
func (c *ForgeController) Tick(now time.Time) {
	if c == nil || now.IsZero() || c.inventory == nil || c.arbiter == nil {
		return
	}
	if c.switchRecoveryReason != "" {
		return
	}
	if c.blockedBy != "" && !now.Before(c.blockedUntil) {
		if c.isTransferActive() {
			c.reconcileParkedReplacement(now)
			return
		}
		c.clearBlock()
	} else if c.blockedBy != "" {
		return
	}
	if c.exchangeFlight == nil && c.state == forgeIdle {
		ready, err := c.EnsureStation(now)
		if err != nil || !ready {
			return
		}
	}
	if c.exchangeFlight != nil {
		c.waitExchange(now)
		return
	}
	if c.state == forgeIdle {
		if c.pendingExchange != nil {
			c.tickExchange(now)
			return
		}
		if c.startReplacement(now) {
			c.tickActive(now)
			return
		}
		if c.startEnhance(now) {
			c.tickActive(now)
			return
		}
		if action, ok := c.nextEnhancementAction(c.inventory.Snapshot(), now); ok &&
			action.kind == enhancementActionExchange {
			request := action.exchange
			c.pendingExchange = &request
			c.pendingOrigin = "enhance_matrix"
			c.tickExchange(now)
		}
		return
	}
	c.tickActive(now)
}

func (c *ForgeController) Checkpoint(now time.Time) ForgeCheckpoint {
	if c == nil || !c.isTransferActive() || c.oldID == 0 || c.newID == 0 {
		return ForgeCheckpoint{}
	}
	return ForgeCheckpoint{
		Version: forgeCheckpointVersion, Role: c.config.Role, Phase: c.state.name(), Slot: c.slot,
		OldID: c.oldID, NewID: c.newID, ExpectedEnhance: c.expectedEnhance,
		TransferRequest: c.transferRequest, RollbackReason: c.rollbackReason,
		Generation: c.intentGeneration, CapturedAtUnixNano: unixNano(now),
	}
}

func (c *ForgeController) Restore(checkpoint ForgeCheckpoint, generation uint64, now time.Time) error {
	if c == nil || !checkpoint.HasState() {
		return nil
	}
	if checkpoint.Version != forgeCheckpointVersion {
		return fmt.Errorf("forge checkpoint version %d is unsupported", checkpoint.Version)
	}
	if checkpoint.Role != "" && !strings.EqualFold(strings.TrimSpace(checkpoint.Role), strings.TrimSpace(c.config.Role)) {
		return errors.New("forge checkpoint role mismatch")
	}
	if checkpoint.Slot > gsitem.SlotChop || checkpoint.OldID == checkpoint.NewID {
		return errors.New("forge checkpoint item identity is invalid")
	}
	state, ok := parseForgeState(checkpoint.Phase)
	if !ok || state < forgeSwitchNew || state > forgeWaitRollback {
		return fmt.Errorf("forge checkpoint phase %q is invalid", checkpoint.Phase)
	}
	if c.arbiter == nil || !c.arbiter.Acquire(forgeOwner, now) {
		return errors.New("forge checkpoint cannot acquire item arbiter")
	}
	if (state == forgeWaitTransferReceipt || state == forgeWaitTransferSync) &&
		checkpoint.TransferRequest == "" {
		c.arbiter.Release(forgeOwner)
		return errors.New("forge transfer checkpoint is missing request id")
	}
	c.slot = checkpoint.Slot
	c.oldID = checkpoint.OldID
	c.newID = checkpoint.NewID
	c.expectedEnhance = checkpoint.ExpectedEnhance
	c.transferRequest = checkpoint.TransferRequest
	c.rollbackReason = checkpoint.RollbackReason
	c.intentGeneration = checkpoint.Generation
	c.blockedBy = ""
	c.blockedUntil = time.Time{}
	c.clearSwitchAttempt()
	c.state = state
	c.stateSince = now
	c.logEvent("FORGE_REPLACEMENT_RESTORED", "phase", state.name(), "old_id", c.oldID,
		"new_id", c.newID, "slot", gsitem.SlotName(c.slot), "source_generation", checkpoint.Generation,
		"generation", generation)
	c.reconcileRestoredReplacement(now, generation != checkpoint.Generation)
	return nil
}

func parseForgeState(value string) (forgeState, bool) {
	for state := forgeSwitchNew; state <= forgeWaitRollback; state++ {
		if state.name() == value {
			return state, true
		}
	}
	return forgeIdle, false
}

func (c *ForgeController) CanStart(now time.Time) bool {
	if c == nil || c.inventory == nil || c.character == nil || c.Active() {
		return c != nil && c.Active()
	}
	state := c.character.State()
	if state.HasLevel {
		if _, _, _, ok := c.findReplacement(now, state); ok {
			return true
		}
	}
	_, ok := c.nextEnhancementAction(c.inventory.Snapshot(), now)
	return ok
}

func (c *ForgeController) tickActive(now time.Time) {
	switch c.state {
	case forgeSubmitEnhance:
		c.submitEnhance(now)
	case forgeWaitEnhanceReceipt:
		c.waitEnhanceReceipt(now)
	case forgeWaitEnhanceSync:
		c.waitEnhanceSync(now)
	case forgeSwitchNew:
		c.sendSwitchNew(now)
	case forgeWaitSwitch:
		c.waitSwitch(now)
	case forgeSubmitTransfer:
		c.submitTransfer(now)
	case forgeWaitTransferReceipt:
		c.waitTransferReceipt(now)
	case forgeWaitTransferSync:
		c.waitTransferSync(now)
	case forgeRollbackOld:
		c.sendRollbackOld(now)
	case forgeWaitRollback:
		c.waitRollback(now)
	}
}

func (c *ForgeController) tickExchange(now time.Time) {
	if c.pendingExchange == nil {
		return
	}
	if !c.exchangeRetryAt.IsZero() && now.Before(c.exchangeRetryAt) {
		return
	}
	if !c.validStationProof(now) {
		return
	}
	if c.operations == nil {
		c.logError("FORGE_EXCHANGE_FAIL", "error", "admin operations unavailable")
		c.exchangeRetryAt = now.Add(c.config.RetryDelay)
		c.logEvent("FORGE_EXCHANGE_DEFERRED", "reason", "crystal_exchange_admin_unavailable",
			"retry_at", c.exchangeRetryAt)
		return
	}
	if !c.arbiter.Acquire(forgeOwner, now) || !c.allow(now) {
		return
	}
	request := *c.pendingExchange
	origin := c.pendingOrigin
	if origin == "" {
		origin = "queued"
	}
	c.submitExchange(request, origin, now)
}

func (c *ForgeController) submitExchange(request CrystalExchangeRequest, origin string, now time.Time) {
	if !c.validStationProof(now) {
		c.failExchange(now, "forge_station_proof_invalid")
		return
	}
	snapshot := c.inventory.Snapshot()
	inputBefore := crystalBoundCount(snapshot, request.FromLevel, request.Bind)
	outputBefore := crystalBoundCount(snapshot, request.ToLevel, request.Bind)
	bind := 0
	if request.Bind {
		bind = 1
	}
	var requestID string
	var err error
	if request.SourceID != 0 {
		targeted, ok := c.operations.(targetedCrystalExchangeOperations)
		if !ok {
			c.failExchange(now, "targeted_crystal_exchange_unavailable")
			return
		}
		requestID, err = targeted.RequestCrystalExchangeFrom(c.config.Role,
			int(request.FromLevel), int(request.ToLevel), bind, request.Batches,
			request.SourceID, now)
	} else {
		requestID, err = c.operations.RequestCrystalExchange(c.config.Role,
			int(request.FromLevel), int(request.ToLevel), bind, request.Batches, now)
	}
	if err != nil {
		c.logError("FORGE_EXCHANGE_FAIL", "error", err)
		c.pendingExchange = &request
		c.pendingOrigin = origin
		c.exchangeRetryAt = now.Add(c.config.RetryDelay)
		c.arbiter.Release(forgeOwner)
		c.logEvent("FORGE_EXCHANGE_DEFERRED", "reason", "request_enqueue_failed",
			"retry_at", c.exchangeRetryAt)
		return
	}
	c.logEvent("FORGE_EXCHANGE_REQUESTED", "request_id", requestID,
		"from", request.FromLevel, "to", request.ToLevel, "bind", bind,
		"batches", request.Batches, "source_id", request.SourceID, "origin", origin)
	c.exchangeFlight = &crystalExchangeFlight{
		request: request, requestID: requestID, origin: origin,
		inputBefore: inputBefore, outputBefore: outputBefore,
		deadline: now.Add(c.config.ActionTimeout), nextPollAt: now,
	}
	c.pendingExchange = nil
	c.pendingOrigin = ""
}

func (c *ForgeController) waitExchange(now time.Time) {
	flight := c.exchangeFlight
	if flight == nil {
		return
	}
	if !flight.nextPollAt.IsZero() && now.Before(flight.nextPollAt) {
		return
	}
	flight.nextPollAt = now.Add(forgeExchangePollInterval)
	status, detail, tracking := inspectAdminOperation(c.operations, flight.requestID)
	receiptFound := tracking == adminOperationTrackingReceipt
	if !flight.receiptOK {
		if !receiptFound {
			if tracking == adminOperationTrackingMissing && !flight.deadline.IsZero() &&
				!now.Before(flight.deadline) {
				c.failExchange(now, "crystal_exchange_receipt_timeout")
			}
			return
		}
		if status != "OK" {
			if forgeStationRejection(detail) {
				c.retryExchangeAtStation(now, detail)
				return
			}
			c.failExchange(now, "crystal_exchange_rejected: "+detail)
			return
		}
		c.recordStationProof(now)
		flight.receiptOK = true
		flight.deadline = now.Add(c.config.ActionTimeout)
	}

	request := flight.request
	inputPerBatch, outputPerBatch := exchangeBatchCounts(request)
	snapshot := c.inventory.Snapshot()
	inputNow := crystalBoundCount(snapshot, request.FromLevel, request.Bind)
	outputNow := crystalBoundCount(snapshot, request.ToLevel, request.Bind)
	inputSynced := inputNow <= flight.inputBefore-inputPerBatch*request.Batches
	outputSynced := outputNow >= flight.outputBefore+outputPerBatch*request.Batches
	if inputSynced && outputSynced {
		c.logEvent("FORGE_EXCHANGE_OK", "request_id", flight.requestID,
			"from", request.FromLevel, "to", request.ToLevel, "batches", request.Batches,
			"origin", flight.origin, "receipt_found", flight.receiptOK)
		origin := flight.origin
		c.exchangeFlight = nil
		c.exchangeRepositions = 0
		c.exchangeRetryAt = now.Add(forgeExchangeSettleDelay)
		if origin == "enhance_matrix" {
			c.recordEnhancementMutation(now, "crystal_exchange")
		}
		c.arbiter.Release(forgeOwner)
		return
	}
	if !flight.deadline.IsZero() && !now.Before(flight.deadline) {
		c.failExchange(now, "crystal_exchange_inventory_timeout")
	}
}

// A server rejection invalidates the local position proof immediately. The
// queued exchange is retained, but another mutation cannot be sent until a
// fresh server probe succeeds after the bounded station backoff.
func (c *ForgeController) retryExchangeAtStation(now time.Time, detail string) {
	flight := c.exchangeFlight
	if flight == nil {
		return
	}
	c.exchangeRepositions++
	c.logEvent("FORGE_EXCHANGE_REPOSITION",
		"request_id", flight.requestID,
		"from", flight.request.FromLevel,
		"to", flight.request.ToLevel,
		"batches", flight.request.Batches,
		"origin", flight.origin,
		"attempt", c.exchangeRepositions,
		"detail", detail)
	request := flight.request
	origin := flight.origin
	c.exchangeRepositions = 0
	c.exchangeFlight = nil
	c.pendingExchange = &request
	c.pendingOrigin = origin
	c.exchangeRetryAt = c.rejectForgeStation(now, detail)
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) failExchange(now time.Time, reason string) {
	origin := ""
	requestID := ""
	if c.exchangeFlight != nil {
		origin = c.exchangeFlight.origin
		requestID = c.exchangeFlight.requestID
	}
	c.logError("FORGE_EXCHANGE_ABORT", "reason", reason, "request_id", requestID, "origin", origin)
	c.exchangeFlight = nil
	c.pendingExchange = nil
	c.pendingOrigin = ""
	c.exchangeRepositions = 0
	c.exchangeRetryAt = now.Add(c.config.RetryDelay)
	c.arbiter.Release(forgeOwner)
}

// AbandonOverdue bỏ lượt đang giữ khoá túi đồ khi nó đã quá hạn watchdog.
//
// Vì sao phải có: waitExchange đã có hạn riêng (ActionTimeout), nhưng hạn đó chỉ
// được ĐỌC khi Tick còn được gọi. Đo trên log 18/08/2026: 7 nhân vật gửi
// FORGE_EXCHANGE_REQUESTED rồi không bao giờ nhận biên nhận, và khoá túi đồ của
// chúng tăng đơn điệu 360 → 720 → 1080 → 1440 giây tới hết log — tức Tick của
// forge đã ngừng chạy trong khi khoá vẫn nằm nguyên.
//
// Khoá đó bật itemWorkflowInFlight, mà cái đó khoá tiếp cả lời mời vào PT nghi
// thức lẫn mọi việc vật phẩm khác: 7 con bot chết hẳn suốt 24 phút.
//
// Việc nhả phải đi qua CHÍNH bộ điều khiển đang giữ — xem ItemOperationArbiter:
// nhả từ bên ngoài sẽ để lại máy trạng thái vẫn tưởng mình còn giữ khoá.
func (c *ForgeController) AbandonOverdue(now time.Time, reason string) bool {
	if c == nil || c.arbiter == nil || !c.arbiter.OwnedBy(forgeOwner) {
		return false
	}
	if c.exchangeFlight != nil {
		c.failExchange(now, reason)
		return true
	}
	c.block(now, reason)
	return true
}

func (c *ForgeController) startReplacement(now time.Time) bool {
	return c.startReplacementAllowed(now, nil)
}

// startProfileReplacement restricts strict onboarding repair to the ten
// primary combat slots. Optional horse/mask/book/zhen/signet/mantle/chop work
// remains available after the profile gate is complete.
func (c *ForgeController) startProfileReplacement(now time.Time) bool {
	return c.startReplacementAllowed(now, isPrimaryEquipmentSlot)
}

func (c *ForgeController) startReplacementAllowed(now time.Time, allowed func(uint8) bool) bool {
	if c.character == nil || !c.validStationProof(now) {
		return false
	}
	state := c.character.State()
	if !state.HasLevel {
		return false
	}
	oldItem, newItem, slot, ok := c.findReplacementAllowed(now, state, allowed)
	if !ok {
		return false
	}
	limit, required, capacitySupported := replacementEnhanceCapacity(oldItem, newItem, slot)
	if !capacitySupported {
		c.rejectReplacementCapacity(oldItem, newItem, slot, limit, required)
		return false
	}
	needsTransfer := newItem.Enhance < oldItem.Enhance
	if needsTransfer {
		if oldItem.Enhance == 0 || oldItem.Enhance > maxTransferEnhance {
			c.skip(newItem.ID, now, "enhance_transfer_level_unsupported")
			return false
		}
		// Both matrix enhancement and direct transfer are always registered;
		// availability is decided by the live inventory/receipt path below.
		if c.operations == nil {
			c.skip(newItem.ID, now, "forge_admin_unavailable")
			return false
		}
	}
	if !c.arbiter.Acquire(forgeOwner, now) {
		return false
	}
	c.slot = slot
	c.oldID = oldItem.ID
	c.newID = newItem.ID
	c.expectedEnhance = oldItem.Enhance
	c.intentGeneration = c.config.Generation
	c.setState(forgeSwitchNew, now)
	c.logEvent("FORGE_REPLACEMENT_START", "slot", gsitem.SlotName(slot),
		"old_id", oldItem.ID, "new_id", newItem.ID, "old_enhance", oldItem.Enhance,
		"new_enhance", newItem.Enhance, "direct_transfer", needsTransfer)
	return true
}

// replacementEnhanceCapacity rejects only limits proven by the matrix data.
// Enhance 13..16 also depends on refine fields not present in the inventory
// model, so those levels retain the existing direct-transfer policy.
func replacementEnhanceCapacity(oldItem, newItem gsitem.Item, slot uint8) (limit, required uint8, supported bool) {
	limit = matrixEnhanceLimit(newItem)
	required = oldItem.Enhance
	if isPrimaryEquipmentSlot(slot) && required < minimumCombatEnhanceTarget {
		required = minimumCombatEnhanceTarget
	}
	if newItem.Enhance >= required || required > gsenhance.MaxEnhanceTarget {
		return limit, required, true
	}
	return limit, required, limit >= required
}

func (c *ForgeController) rejectReplacementCapacity(oldItem, newItem gsitem.Item, slot uint8,
	limit, required uint8) {

	if c == nil {
		return
	}
	if c.transferRejected == nil {
		c.transferRejected = make(map[uint32]uint8)
	}
	if previous, logged := c.transferRejected[newItem.ID]; logged && previous == required {
		return
	}
	c.transferRejected[newItem.ID] = required
	c.logEvent("FORGE_REPLACEMENT_SKIPPED",
		"item_id", newItem.ID,
		"current_item_id", oldItem.ID,
		"slot", gsitem.SlotName(slot),
		"reason", "replacement_enhance_capacity_unsupported",
		"old_enhance", oldItem.Enhance,
		"new_enhance", newItem.Enhance,
		"required_enhance", required,
		"matrix_enhance_limit", limit,
		// Bốn cột định danh món đồ. Thiếu chúng thì FORGE_REPLACEMENT_SKIPPED
		// chỉ là "món 1607 bị bỏ qua" — không tra ngược được ra nó là món vừa
		// chế hay món nhặt được, và không đối chiếu được với EQUIP_CRAFTED_SKIPPED
		// của cùng món ở phía Equipper. Đúng chỗ mù của mục 4: "chế được vũ khí
		// đã đeo lên nhưng không chuyển cường hoá".
		"genre", newItem.Template.Genre,
		"detail", newItem.Template.Detail,
		"particular", newItem.Template.Particular,
		"level", newItem.Template.Level,
		"custom_type", newItem.CustomType,
		"custom_synced", newItem.HasSyncFields(gsitem.SyncCustom))
}

func (c *ForgeController) findReplacement(now time.Time, state gschar.State) (gsitem.Item, gsitem.Item, uint8, bool) {
	return c.findReplacementAllowed(now, state, nil)
}

func (c *ForgeController) findReplacementAllowed(now time.Time, state gschar.State,
	allowed func(uint8) bool) (gsitem.Item, gsitem.Item, uint8, bool) {

	who := characterFor(state)
	worn := make(map[uint8]candidate)
	ambiguousWorn := make(map[uint8]bool)
	best := make(map[uint8]candidate)
	snapshot := c.inventory.Snapshot()
	c.pruneReplacementState(snapshot, now)
	for _, item := range snapshot {
		slot, valid := exactWornEquipmentSlot(item)
		if !valid {
			continue
		}
		if ambiguousWorn[slot] {
			continue
		}
		if _, duplicate := worn[slot]; duplicate {
			delete(worn, slot)
			ambiguousWorn[slot] = true
			continue
		}
		worn[slot] = scoreCandidate(item, who)
	}
	for _, item := range snapshot {
		if !gsitem.IsBagRoom(item.Room) || !gsitem.IsEquipGenre(item.Template.Genre) ||
			!item.HasSyncFields(gsitem.SyncEquipmentFields) {
			continue
		}
		classified, slot, reason, eligible := classifyBagEquipmentCandidate(item, who, c.craftCatalog)
		if !eligible {
			if reason != "maker_sync_incomplete" && reason != "not_f8_orange_4_percent" {
				continue
			}
			if _, logged := c.qualityRejected[item.ID]; !logged {
				c.qualityRejected[item.ID] = struct{}{}
				// Cùng bộ cột định danh với rejectReplacementCapacity: hai gác
				// cổng chất lượng — Equipper (EQUIP_CRAFTED_SKIPPED) và chỗ này —
				// phải đối chiếu được với nhau trên CÙNG một món. Hai thước đo
				// lệch nhau ở đúng đây là lớp lỗi đã tái diễn nhiều vòng.
				c.logEvent("FORGE_REPLACEMENT_SKIPPED", "item_id", item.ID,
					"reason", reason,
					"genre", item.Template.Genre,
					"detail", item.Template.Detail,
					"particular", item.Template.Particular,
					"level", item.Template.Level,
					"custom_type", item.CustomType,
					"custom_synced", item.HasSyncFields(gsitem.SyncCustom),
					// [FIX_ORANGE_4PC_DIAG 2026-09-08] Cùng cặp cột với
					// EQUIP_CRAFTED_SKIPPED, xem chú thích ở equipper.go.
					"series", item.Series,
					"catalog_series", formatUint8List(
						c.craftCatalog.OrangeFourPercentTemplateSeries(item.Template)))
			}
			continue
		}
		if allowed != nil && !allowed(slot) {
			continue
		}
		if ambiguousWorn[slot] {
			continue
		}
		entry := classified
		if until := c.skippedUntil[item.ID]; now.Before(until) {
			continue
		}
		if oldEntry, occupied := worn[slot]; occupied && entry.known && entry.better(oldEntry) {
			limit, required, supported := replacementEnhanceCapacity(oldEntry.item, entry.item, slot)
			if !supported {
				c.rejectReplacementCapacity(oldEntry.item, entry.item, slot, limit, required)
				continue
			}
			delete(c.transferRejected, entry.item.ID)
		}
		if current, exists := best[slot]; !exists || entry.better(current) {
			best[slot] = entry
		}
	}
	for _, slot := range slotOrder {
		oldEntry, occupied := worn[slot]
		newEntry, found := best[slot]
		if !occupied || !found || !newEntry.known || !newEntry.better(oldEntry) {
			continue
		}
		return oldEntry.item, newEntry.item, slot, true
	}
	return gsitem.Item{}, gsitem.Item{}, 0, false
}

func (c *ForgeController) pruneReplacementState(snapshot []gsitem.Item, now time.Time) {
	for itemID, until := range c.skippedUntil {
		if !now.Before(until) {
			delete(c.skippedUntil, itemID)
		}
	}
	if len(c.qualityRejected) == 0 && len(c.transferRejected) == 0 {
		return
	}
	present := make(map[uint32]struct{}, len(snapshot))
	for _, item := range snapshot {
		present[item.ID] = struct{}{}
	}
	for itemID := range c.qualityRejected {
		if _, exists := present[itemID]; !exists {
			delete(c.qualityRejected, itemID)
		}
	}
	for itemID := range c.transferRejected {
		if _, exists := present[itemID]; !exists {
			delete(c.transferRejected, itemID)
		}
	}
}

func (c *ForgeController) sendSwitchNew(now time.Time) {
	item, worn, occupied, revision, ok := c.inventory.EquipEndpoints(c.newID, c.slot)
	if !ok || !occupied || worn.ID != c.oldID ||
		!item.HasSyncFields(gsitem.SyncEquipmentFields) ||
		!worn.HasSyncFields(gsitem.SyncEquipmentFields) {
		c.block(now, "switch_endpoints_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	if c.send == nil {
		c.block(now, "sender_unavailable")
		return
	}
	if err := c.send.Send(gsitem.BuildEquip(item.Room, item.X, item.Y, c.slot)); err != nil {
		if SendThrottled(err) {
			return
		}
		c.block(now, "switch_send_failed: "+err.Error())
		return
	}
	c.intentGeneration = c.config.Generation
	c.clearSwitchAttempt()
	c.switchPickRoom = item.Room
	c.switchPickX = item.X
	c.switchPickY = item.Y
	c.switchSendRevision = revision
	c.setState(forgeWaitSwitch, now)
}

func (c *ForgeController) waitSwitch(now time.Time) {
	if c.switchRecoveryReason != "" {
		return
	}
	if !c.switchEndSeen {
		if c.switchTerminalWaitExpired(now) {
			reason := "switch_result_and_end_timeout"
			if c.switchResultSeen {
				reason = "switch_end_timeout"
			}
			c.requireSwitchRecovery(now, reason)
		}
		return
	}
	if !c.switchResultSeen {
		if c.replacementPosition() != replacementPreSwitch {
			c.requireSwitchRecovery(now, "switch_no_result_inventory_changed")
			return
		}
		c.abort(now, "switch_no_result")
		return
	}
	if c.switchReconcileReason != "" {
		c.requireSwitchRecovery(now, c.switchReconcileReason)
		return
	}
	if !c.switchResultOK {
		if c.replacementPosition() != replacementPreSwitch {
			c.requireSwitchRecovery(now, "switch_rejected_inventory_changed")
			return
		}
		c.abort(now, "switch_rejected")
		return
	}
	if !c.switchResultReconciled || c.replacementPosition() != replacementPostSwitch {
		c.requireSwitchRecovery(now, "switch_postcondition_unresolved")
		return
	}
	newItem, ok := c.inventory.FindID(c.newID)
	if !ok {
		c.requireSwitchRecovery(now, "switch_new_item_missing_after_terminal")
		return
	}
	if newItem.Enhance >= c.expectedEnhance {
		c.complete("FORGE_REPLACEMENT_OK")
		return
	}
	c.setState(forgeSubmitTransfer, now)
}

type replacementPositionState uint8

const (
	replacementConflict replacementPositionState = iota
	replacementPreSwitch
	replacementPostSwitch
	replacementTransferred
)

func (c *ForgeController) replacementPosition() replacementPositionState {
	if c == nil || c.inventory == nil {
		return replacementConflict
	}
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	newItem, newOK := c.inventory.FindID(c.newID)
	if !newOK || !newItem.HasSyncFields(gsitem.SyncEquipmentFields) {
		return replacementConflict
	}
	newSlot, newWorn := exactWornEquipmentSlot(newItem)
	if !oldOK && newWorn && newSlot == c.slot && newItem.Enhance == c.expectedEnhance {
		return replacementTransferred
	}
	if !oldOK || !oldItem.HasSyncFields(gsitem.SyncEquipmentFields) {
		return replacementConflict
	}
	oldSlot, oldWorn := exactWornEquipmentSlot(oldItem)
	if oldWorn && oldSlot == c.slot && c.matchesSwitchSource(newItem) {
		return replacementPreSwitch
	}
	if newWorn && newSlot == c.slot && c.matchesSwitchSource(oldItem) {
		return replacementPostSwitch
	}
	return replacementConflict
}

func (c *ForgeController) matchesSwitchSource(item gsitem.Item) bool {
	if !gsitem.IsBagRoom(item.Room) {
		return false
	}
	// A restored checkpoint comes from a rebuilt authoritative session and may
	// predate source-coordinate persistence. Live transactions always require
	// the displaced item in the exact source cell captured before the send.
	if c.switchPickRoom == 0 {
		return true
	}
	return item.Room == c.switchPickRoom && item.X == c.switchPickX && item.Y == c.switchPickY
}

func (c *ForgeController) reconcileRestoredReplacement(now time.Time, freshGeneration bool) {
	if c == nil || !c.isTransferActive() {
		return
	}
	// Inventory is the authoritative postcondition. A missing native terminal
	// alone must not force a reconnect: the switch packet can already have
	// equipped the replacement, which is exactly when enhancement transfer must
	// continue. The position switch below resolves pre/post/transferred states;
	// only an actual inventory conflict remains fail-closed.
	switch c.replacementPosition() {
	case replacementTransferred:
		c.logEvent("FORGE_TRANSFER_RECONCILED", "request_id", c.transferRequest,
			"reason", "authoritative_inventory_after_reconnect")
		c.complete("FORGE_TRANSFER_OK")
	case replacementPostSwitch:
		newItem, _ := c.inventory.FindID(c.newID)
		if newItem.Enhance >= c.expectedEnhance {
			c.complete("FORGE_REPLACEMENT_OK")
			return
		}
		if c.state == forgeRollbackOld || c.state == forgeWaitRollback {
			c.setState(forgeRollbackOld, now)
			return
		}
		if c.transferRequest != "" {
			if c.operations == nil {
				c.parkReplacementConflict(now, "enhance_transfer_admin_unavailable")
				return
			}
			c.setState(forgeWaitTransferReceipt, now)
			return
		}
		// forgeSubmitTransfer + transferRequest rỗng KHÔNG phải "không rõ kết quả":
		// submitTransfer chỉ gán transferRequest sau khi cầu nối nhận lệnh, còn
		// adminqueue.admitLocked từ chối TRƯỚC khi ghi tệp. Vậy ca này là "chắc
		// chắn chưa gửi gì", gửi lại không thể áp dụng hai lần.
		//
		// Gộp nó vào nhánh park là nguồn của 3.862 lần FORGE_REPLACEMENT_PARKED
		// reason=transfer_outcome_unknown phase=submit_transfer (đo 17/08/2026):
		// park -> reconcile -> park, không bao giờ thoát, nên nhân vật đã chế và
		// mặc được đồ mới vẫn không chuyển nổi cường hoá.
		if c.state > forgeSubmitTransfer && c.state <= forgeWaitTransferSync {
			c.parkReplacementConflict(now, "transfer_outcome_unknown")
			return
		}
		c.setState(forgeSubmitTransfer, now)
	case replacementPreSwitch:
		if c.state == forgeRollbackOld || c.state == forgeWaitRollback ||
			c.state >= forgeSubmitTransfer && c.state <= forgeWaitTransferSync {
			c.finishRollback(now, "replacement_reconciled_pre_switch")
			return
		}
		if c.state == forgeSwitchNew || c.state == forgeWaitSwitch ||
			freshGeneration && c.transferRequest == "" {
			c.transferRequest = ""
			c.setState(forgeSwitchNew, now)
			return
		}
		c.parkReplacementConflict(now, "switch_outcome_unknown")
	default:
		// Một món đã BIẾN MẤT khỏi túi thì không có nhịp chờ nào mang nó về.
		//
		// parkReplacementConflict là "chờ rồi thử lại", đúng cho một ảnh chụp túi
		// tới muộn. Nhưng khi món cũ không còn tồn tại — bị thợ rèn nuốt, bị vòng
		// tái chế đồ chế xoá, hay bị đổi id sau một lần switch nửa vời — thì mọi
		// nhịp sau đều rơi lại đúng nhánh này. Nó ăn trọn 12 lần park (~8 phút)
		// rồi mới thoát bằng finishRollback, và suốt 8 phút đó nhân vật đứng im
		// tại quầy vì làn vật phẩm vẫn thuộc ý định này.
		//
		// Đo trên log phase12: 44 dòng reason=replacement_inventory_conflict
		// phase=wait_switch trên 10 nhân vật, strike chạy đủ 1..11, chỉ 4 lần tới
		// được FORGE_REPLACEMENT_ROLLBACK_TERMINAL. Khớp với mô tả của
		// VươngNgữYên: đã chuyển được cường hoá của nón, còn vũ khí thì không, và
		// đứng chết ở tạp hoá.
		//
		// Không mất mát gì khi thoát sớm: finishRollback giữ nguyên món mới trong
		// skippedUntil nên vòng sau vẫn thử lại được, chỉ khác là nhân vật rảnh
		// tay làm việc khác ngay thay vì sau tám phút.
		if c.inventory == nil {
			c.parkReplacementConflict(now, "replacement_inventory_unavailable")
			return
		}
		if _, oldOK := c.inventory.FindID(c.oldID); !oldOK {
			c.finishRollback(now, "replacement_source_item_gone")
			return
		}
		c.parkReplacementConflict(now, "replacement_inventory_conflict")
	}
}

func (c *ForgeController) reconcileParkedReplacement(now time.Time) {
	reason := c.blockedBy
	c.clearBlock()
	if c.arbiter == nil || !c.arbiter.Acquire(forgeOwner, now) {
		c.blockedBy = reason
		c.blockedUntil = now.Add(c.config.RetryDelay)
		return
	}
	if c.switchEndSeen && (c.state == forgeWaitSwitch || c.state == forgeWaitRollback) {
		if c.state == forgeWaitRollback {
			c.waitRollback(now)
		} else {
			c.waitSwitch(now)
		}
		return
	}
	position := c.replacementPosition()
	if position == replacementConflict {
		c.parkReplacementConflict(now, reason)
		return
	}
	if position == replacementPreSwitch && c.state == forgeWaitSwitch &&
		c.intentGeneration == c.config.Generation {
		c.parkReplacementConflict(now, "switch_outcome_unknown")
		return
	}
	c.reconcileRestoredReplacement(now, c.intentGeneration != c.config.Generation)
}

func (c *ForgeController) expectedSwitchIDs() (pickID, dropID uint32) {
	if c.state == forgeWaitRollback {
		return c.oldID, c.newID
	}
	return c.newID, c.oldID
}

// switchResultMatchesRequest validates a rejected 126 without mutating the
// inventory. Both request coordinates must still contain the exact item IDs;
// a coordinate collision is treated as an unsafe local view.
func (c *ForgeController) switchResultMatchesRequest(result gsitem.SwitchResult) bool {
	if c == nil || c.inventory == nil || !gsitem.IsBagRoom(result.PickRoom) ||
		result.PickRoom != c.switchPickRoom || result.PickX != c.switchPickX ||
		result.PickY != c.switchPickY || result.DropRoom != gsitem.RoomEquip ||
		result.DropX != c.slot || result.DropY != 0 {
		return false
	}
	expectedPick, expectedDrop := c.expectedSwitchIDs()
	pickMatches := 0
	dropMatches := 0
	pickOccupants := 0
	dropOccupants := 0
	for _, item := range c.inventory.Snapshot() {
		if item.Room == result.PickRoom && item.X == result.PickX && item.Y == result.PickY {
			pickOccupants++
			if item.ID == expectedPick {
				pickMatches++
			}
		}
		if item.Room == result.DropRoom && item.X == result.DropX && item.Y == result.DropY {
			dropOccupants++
			if item.ID == expectedDrop {
				dropMatches++
			}
		}
	}
	return pickOccupants == 1 && pickMatches == 1 && dropOccupants == 1 && dropMatches == 1
}

// applySwitchLocal applies packet 126 exactly once to the local inventory.
// It never advances the FSM: native switch ownership remains locked until 141.
func (c *ForgeController) applySwitchLocal() bool {
	result := c.switchResult
	if !gsitem.IsBagRoom(result.PickRoom) || result.DropRoom != gsitem.RoomEquip ||
		result.PickRoom != c.switchPickRoom || result.PickX != c.switchPickX ||
		result.PickY != c.switchPickY || result.DropX != c.slot || result.DropY != 0 {
		c.logEvent("FORGE_SWITCH_UNEXPECTED_POSITIONS", "pick_room", result.PickRoom,
			"pick_x", result.PickX, "pick_y", result.PickY, "drop_room", result.DropRoom,
			"drop_x", result.DropX, "drop_y", result.DropY)
		return false
	}
	expectedPick, expectedDrop := c.expectedSwitchIDs()
	switch c.inventory.ReconcileSwitch(result, expectedPick, expectedDrop) {
	case gsitem.SwitchApplied:
		return true
	case gsitem.SwitchAlreadyApplied:
		c.logEvent("FORGE_SWITCH_ALREADY_APPLIED", "expected_pick", expectedPick,
			"expected_drop", expectedDrop)
		return true
	default:
		c.logEvent("FORGE_SWITCH_INVENTORY_MISMATCH", "expected_pick", expectedPick,
			"expected_drop", expectedDrop)
		return false
	}
}

func (c *ForgeController) submitTransfer(now time.Time) {
	if c.operations == nil {
		c.block(now, "enhance_transfer_admin_unavailable")
		return
	}
	if !c.validStationProof(now) {
		c.block(now, "forge_station_proof_invalid")
		return
	}
	newItem, newOK := c.inventory.FindID(c.newID)
	oldItem, oldOK := c.inventory.FindID(c.oldID)
	newSlot, newWorn := exactWornEquipmentSlot(newItem)
	if !newOK || !newWorn || newSlot != c.slot || !oldOK ||
		!oldItem.HasSyncFields(gsitem.SyncEquipmentFields) || !c.matchesSwitchSource(oldItem) {
		c.block(now, "enhance_transfer_inventory_changed")
		return
	}
	if oldItem.Enhance != c.expectedEnhance || newItem.Enhance >= c.expectedEnhance {
		c.block(now, "enhance_transfer_level_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	requestID, err := c.operations.RequestEnhanceTransferDirect(c.config.Role,
		c.oldID, c.newID, c.expectedEnhance, now)
	if err != nil {
		c.block(now, "enhance_transfer_request_failed: "+err.Error())
		return
	}
	if requestID == "" {
		c.block(now, "enhance_transfer_request_id_missing")
		return
	}
	c.transferRequest = requestID
	c.logEvent("FORGE_TRANSFER_REQUESTED", "request_id", requestID,
		"old_id", c.oldID, "new_id", c.newID, "expected_enhance", c.expectedEnhance)
	c.setState(forgeWaitTransferReceipt, now)
}

func (c *ForgeController) waitTransferReceipt(now time.Time) {
	status, detail, tracking := inspectAdminOperation(c.operations, c.transferRequest)
	if tracking != adminOperationTrackingReceipt {
		newItem, newOK := c.inventory.FindID(c.newID)
		_, oldExists := c.inventory.FindID(c.oldID)
		newSlot, newWorn := exactWornEquipmentSlot(newItem)
		if newOK && newWorn && newSlot == c.slot && !oldExists &&
			newItem.Enhance == c.expectedEnhance {
			c.logEvent("FORGE_TRANSFER_RECONCILED", "request_id", c.transferRequest,
				"reason", "authoritative_inventory_without_receipt")
			c.complete("FORGE_TRANSFER_OK")
			return
		}
		// Keep the lane while the GS queue normally owns the request, but fail
		// boundedly if the receipt channel disappears instead of deadlocking all
		// later item workflows.
		if tracking == adminOperationTrackingMissing && c.expired(now) {
			c.block(now, "enhance_transfer_receipt_timeout")
		}
		return
	}
	if status != "OK" {
		if forgeStationRejection(detail) {
			c.transferRequest = ""
			c.setState(forgeSubmitTransfer, now)
			retryAt := c.rejectForgeStation(now, detail)
			c.parkReplacementForStation(now, "enhance_transfer_station_rejected: "+detail, retryAt)
			return
		}
		reason := "enhance_transfer_rejected: " + detail
		oldItem, oldExists := c.inventory.FindID(c.oldID)
		if oldExists && c.matchesSwitchSource(oldItem) {
			c.rollbackReason = reason
			c.setState(forgeRollbackOld, now)
			return
		}
		c.block(now, reason)
		return
	}
	c.recordStationProof(now)
	c.logEvent("FORGE_TRANSFER_RECEIPT_OK", "request_id", c.transferRequest, "detail", detail)
	c.setState(forgeWaitTransferSync, now)
}

func (c *ForgeController) parkReplacementForStation(now time.Time, reason string,
	retryAt time.Time) {

	if c == nil {
		return
	}
	if !retryAt.After(now) {
		retryAt = now.Add(forgeStationRejectBackoffBase)
	}
	c.blockedBy = reason
	c.blockedUntil = retryAt
	c.arbiter.Release(forgeOwner)
	c.logError("FORGE_REPLACEMENT_STATION_BACKOFF", "reason", reason,
		"old_id", c.oldID, "new_id", c.newID, "retry_at", retryAt)
}

func (c *ForgeController) waitTransferSync(now time.Time) {
	newItem, newOK := c.inventory.FindID(c.newID)
	_, oldExists := c.inventory.FindID(c.oldID)
	newSlot, newWorn := exactWornEquipmentSlot(newItem)
	if newOK && newWorn && newSlot == c.slot && !oldExists &&
		newItem.Enhance == c.expectedEnhance {
		c.complete("FORGE_TRANSFER_OK")
		return
	}
	if newOK && newItem.HasSyncFields(gsitem.SyncEquipmentFields) && newItem.Enhance > c.expectedEnhance {
		c.block(now, "enhance_transfer_exceeded_expected_level")
		return
	}
	if c.expired(now) {
		c.block(now, "enhance_transfer_inventory_timeout")
	}
}

func (c *ForgeController) sendRollbackOld(now time.Time) {
	oldItem, newItem, occupied, revision, ok := c.inventory.EquipEndpoints(c.oldID, c.slot)
	newSlot, newWorn := exactWornEquipmentSlot(newItem)
	if !ok || !occupied || newItem.ID != c.newID ||
		!oldItem.HasSyncFields(gsitem.SyncEquipmentFields) ||
		!c.matchesSwitchSource(oldItem) || !newWorn || newSlot != c.slot {
		c.block(now, c.rollbackReason+": rollback_inventory_changed")
		return
	}
	if !c.allow(now) {
		return
	}
	if c.send == nil {
		c.block(now, c.rollbackReason+": rollback_sender_unavailable")
		return
	}
	if err := c.send.Send(gsitem.BuildEquip(oldItem.Room, oldItem.X, oldItem.Y, c.slot)); err != nil {
		if SendThrottled(err) {
			return
		}
		c.block(now, c.rollbackReason+": rollback_send_failed: "+err.Error())
		return
	}
	c.intentGeneration = c.config.Generation
	c.clearSwitchAttempt()
	c.switchPickRoom = oldItem.Room
	c.switchPickX = oldItem.X
	c.switchPickY = oldItem.Y
	c.switchSendRevision = revision
	c.setState(forgeWaitRollback, now)
}

func (c *ForgeController) waitRollback(now time.Time) {
	if c.switchRecoveryReason != "" {
		return
	}
	if !c.switchEndSeen {
		if c.switchTerminalWaitExpired(now) {
			reason := "rollback_result_and_end_timeout"
			if c.switchResultSeen {
				reason = "rollback_end_timeout"
			}
			c.requireSwitchRecovery(now, reason)
		}
		return
	}
	if !c.switchResultSeen {
		if c.replacementPosition() != replacementPostSwitch {
			c.requireSwitchRecovery(now, "rollback_no_result_inventory_changed")
			return
		}
		c.block(now, c.rollbackReason+": rollback_no_result")
		return
	}
	if c.switchReconcileReason != "" {
		c.requireSwitchRecovery(now, "rollback_"+c.switchReconcileReason)
		return
	}
	if !c.switchResultOK {
		if c.replacementPosition() != replacementPostSwitch {
			c.requireSwitchRecovery(now, "rollback_rejected_inventory_changed")
			return
		}
		c.block(now, c.rollbackReason+": rollback_rejected")
		return
	}
	if !c.switchResultReconciled || c.replacementPosition() != replacementPreSwitch {
		c.requireSwitchRecovery(now, "rollback_postcondition_unresolved")
		return
	}
	c.logEvent("FORGE_TRANSFER_ROLLBACK_OK", "old_id", c.oldID, "new_id", c.newID)
	c.finishRollback(now, c.rollbackReason)
}

func (c *ForgeController) complete(event string) {
	c.logEvent(event, "slot", gsitem.SlotName(c.slot), "new_id", c.newID)
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) abort(now time.Time, reason string) {
	if c.newID != 0 {
		c.skippedUntil[c.newID] = now.Add(c.config.RetryDelay)
	}
	c.logError("FORGE_ABORT", "reason", reason)
	c.reset()
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) block(now time.Time, reason string) {
	if c.isTransferActive() && c.oldID != 0 && c.newID != 0 {
		c.parkReplacementConflict(now, reason)
		return
	}
	oldID := c.oldID
	newID := c.newID
	if newID != 0 {
		c.skippedUntil[newID] = now.Add(c.config.RetryDelay)
	}
	c.logError("FORGE_BLOCKED", "reason", reason, "old_id", oldID, "new_id", newID,
		"retry_after", c.config.RetryDelay)
	c.reset()
	c.blockedBy = reason
	c.blockedUntil = now.Add(c.config.RetryDelay)
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) parkReplacementConflict(now time.Time, reason string) {
	if c == nil {
		return
	}
	if (c.state == forgeWaitSwitch || c.state == forgeWaitRollback) &&
		c.intentGeneration == c.config.Generation && !c.switchEndSeen {
		c.requireSwitchRecovery(now, "terminal_pending:"+reason)
		return
	}
	// Park là chờ ĐỂ THỬ LẠI, nên nó phải có đáy. Ý định chuyển cường hoá vẫn
	// sống sau khi park, nên nhịp sau reconcileRestoredReplacement lại chạy, lại
	// rơi vào đúng nhánh cũ, lại park — không có gì trong vòng đó làm ảnh chụp
	// túi đồ đổi khác.
	//
	// Đo trên log 18/08/2026: hai nhân vật quay đúng vòng này
	// 176 và 109 lần, mỗi 5 giây, cùng một cặp (old_id, new_id) suốt tới hết log
	// — reason=replacement_inventory_conflict phase=wait_switch. Một trong hai là
	// ĐinhLinhLâm: chế xong vũ khí và nón, chuyển được cường hoá, rồi đứng chết
	// tại quầy tạp hoá không làm gì thêm.
	//
	// finishRollback đã có sẵn đường thoát đúng (reset + skippedUntil); nhánh này
	// thiếu nó. Sau forgeReplacementParkStrikes lần liên tiếp thì bỏ hẳn món thay
	// thế đó và trả nhân vật về việc khác, thay vì giữ nó trong vòng lặp 5 giây.
	if c.replacementParkPair != [2]uint32{c.oldID, c.newID} {
		c.replacementParkPair = [2]uint32{c.oldID, c.newID}
		c.replacementParks = 0
	}
	c.replacementParks++
	if c.replacementParks >= forgeReplacementParkStrikes {
		newID := c.newID
		c.replacementParks = 0
		c.replacementParkPair = [2]uint32{}
		c.finishRollback(now, "replacement_park_exhausted:"+reason)
		if newID != 0 {
			c.skippedUntil[newID] = now.Add(forgeReplacementParkCooldown)
		}
		return
	}
	previous := c.state
	enteredAt := c.stateSince
	c.stateSince = now
	c.clearSwitchAttempt()
	c.blockedBy = reason
	c.blockedUntil = now.Add(c.config.RetryDelay)
	c.arbiter.Release(forgeOwner)
	c.logError("FORGE_REPLACEMENT_PARKED", "reason", reason, "old_id", c.oldID,
		"new_id", c.newID, "phase", c.state.name(), "retry_after", c.config.RetryDelay,
		"strike", c.replacementParks, "strikes", forgeReplacementParkStrikes)
	logFSMTransition(c.log, "forge", previous.name(), c.state.name(), "park_reconcile",
		now, enteredAt, "old_item", c.oldID, "new_item", c.newID)
}

func (c *ForgeController) finishRollback(now time.Time, reason string) {
	oldID := c.oldID
	newID := c.newID
	c.logEvent("FORGE_REPLACEMENT_ROLLBACK_TERMINAL", "reason", reason,
		"old_id", oldID, "new_id", newID)
	c.reset()
	c.blockedBy = reason
	c.blockedUntil = now.Add(c.config.RetryDelay)
	if newID != 0 {
		c.skippedUntil[newID] = c.blockedUntil
	}
	c.arbiter.Release(forgeOwner)
}

func (c *ForgeController) requireSwitchRecovery(now time.Time, reason string) {
	if c == nil || c.switchRecoveryReason != "" {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "switch_outcome_unknown"
	}
	c.switchRecoveryReason = reason
	revision := uint64(0)
	itemLaneHeld := false
	if c.inventory != nil {
		revision = c.inventory.Revision()
	}
	if c.arbiter != nil {
		itemLaneHeld = c.arbiter.OwnedBy(forgeOwner)
	}
	c.logError("FORGE_SWITCH_RECOVERY_REQUIRED",
		"reason", reason,
		"phase", c.state.name(),
		"slot", gsitem.SlotName(c.slot),
		"old_id", c.oldID,
		"new_id", c.newID,
		"pick_room", c.switchPickRoom,
		"pick_x", c.switchPickX,
		"pick_y", c.switchPickY,
		"send_revision", c.switchSendRevision,
		"terminal_deadline", c.switchTerminalDeadline.Format(time.RFC3339Nano),
		"result_seen", c.switchResultSeen,
		"result_success", c.switchResultSeen && c.switchResultOK,
		"result_reconciled", c.switchResultReconciled,
		"terminal_seen", c.switchEndSeen,
		"inventory_revision", revision,
		"item_lane_held", itemLaneHeld,
		"generation", c.intentGeneration,
		"detected_at", now.Format(time.RFC3339Nano),
		"action", "request_authoritative_session_rebuild")
}

func (c *ForgeController) resumeParkedSwitchTerminal(now time.Time) {
	if c == nil || !c.switchEndSeen ||
		(c.state != forgeWaitSwitch && c.state != forgeWaitRollback) {
		return
	}
	if c.switchReconcileReason != "" {
		c.requireSwitchRecovery(now, c.switchReconcileReason)
		return
	}
	if c.arbiter == nil || !c.arbiter.Acquire(forgeOwner, now) {
		return
	}
	c.clearBlock()
	if c.state == forgeWaitRollback {
		c.waitRollback(now)
		return
	}
	c.waitSwitch(now)
}

func (c *ForgeController) clearBlock() {
	c.blockedBy = ""
	c.blockedUntil = time.Time{}
}

func (c *ForgeController) clearSwitchAttempt() {
	c.switchResultSeen = false
	c.switchResultOK = false
	c.switchResultReconciled = false
	c.switchEndSeen = false
	c.switchReconcileReason = ""
	c.switchRecoveryReason = ""
	c.switchResult = gsitem.SwitchResult{}
	c.switchPickRoom = 0
	c.switchPickX = 0
	c.switchPickY = 0
	c.switchSendRevision = 0
	c.switchTerminalDeadline = time.Time{}
}

func (c *ForgeController) reset() {
	previous := c.state
	enteredAt := c.stateSince
	c.state = forgeIdle
	c.stateSince = time.Time{}
	c.blockedBy = ""
	c.blockedUntil = time.Time{}
	c.slot = 0
	c.oldID = 0
	c.newID = 0
	c.expectedEnhance = 0
	c.clearSwitchAttempt()
	c.transferRequest = ""
	c.rollbackReason = ""
	c.replacementParks = 0
	c.replacementParkPair = [2]uint32{}
	c.intentGeneration = 0
	c.pendingExchange = nil
	c.pendingOrigin = ""
	c.exchangeFlight = nil
	c.enhancePlan = equipmentEnhancePlan{}
	c.enhanceRequest = ""
	c.enhanceReceiptDeadline = time.Time{}
	c.enhanceSyncDeadline = time.Time{}
	c.enhanceReceiptConfirmed = false
	logFSMTransition(c.log, "forge", previous.name(), forgeIdle.name(), "reset",
		time.Now(), enteredAt)
}

func (c *ForgeController) setState(state forgeState, now time.Time) {
	previous := c.state
	enteredAt := c.stateSince
	c.state = state
	c.stateSince = now
	logFSMTransition(c.log, "forge", previous.name(), state.name(), "advance",
		now, enteredAt,
		"slot", gsitem.SlotName(c.slot),
		"old_item", c.oldID,
		"new_item", c.newID,
		"transfer_request", c.transferRequest,
		"enhance_request", c.enhanceRequest)
}

func (c *ForgeController) expired(now time.Time) bool {
	return !c.stateSince.IsZero() && now.Sub(c.stateSince) >= c.config.ActionTimeout
}

func (c *ForgeController) switchTerminalWaitExpired(now time.Time) bool {
	if c == nil {
		return false
	}
	deadline := time.Time{}
	if !c.stateSince.IsZero() {
		deadline = c.stateSince.Add(c.config.ActionTimeout)
	}
	if c.switchResultSeen && !c.switchTerminalDeadline.IsZero() {
		deadline = c.switchTerminalDeadline
	}
	return !deadline.IsZero() && !now.Before(deadline)
}

func (c *ForgeController) allow(now time.Time) bool {
	return c.limiter == nil || c.limiter.Allow(now)
}

func (c *ForgeController) skip(itemID uint32, now time.Time, reason string) {
	c.skippedUntil[itemID] = now.Add(c.config.RetryDelay)
	c.logEvent("FORGE_REPLACEMENT_SKIPPED", "item_id", itemID, "reason", reason)
}

func (c *ForgeController) logEvent(event string, fields ...any) {
	if c.log != nil {
		c.log.Event(event, fields...)
	}
}

func (c *ForgeController) logError(event string, fields ...any) {
	if c.log != nil {
		c.log.Error(event, fields...)
	}
}

func isExchangeCrystal(item gsitem.Item, level uint8, bound bool) bool {
	return item.HasSyncFields(gsitem.SyncCraftFields) && gsitem.IsBagRoom(item.Room) &&
		gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level) &&
		item.Template.Level == level && item.Bound == bound
}

func crystalBoundCount(items []gsitem.Item, level uint8, bound bool) int {
	total := 0
	for _, item := range items {
		if isExchangeCrystal(item, level, bound) {
			total += int(item.Count)
		}
	}
	return total
}

func exchangeBatchCounts(request CrystalExchangeRequest) (input, output int) {
	if request.ToLevel == request.FromLevel+1 {
		return 3, 1
	}
	return 1, 3
}

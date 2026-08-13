package botbehavior

import (
	"errors"
	"math"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gstrade"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

const (
	shellTradeOwner         = "shell_trade"
	shellTradeReplyTimeout  = 10 * time.Second
	shellTradeResultTimeout = 15 * time.Second
	shellTradeSyncTimeout   = 10 * time.Second
	shellTradeRetryDelay    = 3 * time.Second
	shellTradeRequestTTL    = 30 * time.Second
	shellTradeMaxDistance   = 1200.0
	shellTradeRequestLimit  = 16
)

var shellTradeTemplates = map[gsitem.Template]struct{}{
	{Genre: 22, Detail: 1, Particular: 61, Level: 1}:   {},
	{Genre: 18, Detail: 1, Particular: 325, Level: 1}:  {},
	{Genre: 18, Detail: 1, Particular: 337, Level: 1}:  {},
	{Genre: 18, Detail: 1, Particular: 338, Level: 1}:  {},
	{Genre: 18, Detail: 1, Particular: 1339, Level: 2}: {},
}

type shellTradeState uint8

const (
	shellTradeIdle shellTradeState = iota
	shellTradeWaiting
	shellTradePeerLock
	shellTradeConfirmDelay
	shellTradeResult
	shellTradeInventorySync
	shellTradeCancelling
)

func (state shellTradeState) name() string {
	switch state {
	case shellTradeWaiting:
		return "waiting"
	case shellTradePeerLock:
		return "peer_lock"
	case shellTradeConfirmDelay:
		return "confirm_delay"
	case shellTradeResult:
		return "result"
	case shellTradeInventorySync:
		return "inventory_sync"
	case shellTradeCancelling:
		return "cancelling"
	default:
		return "idle"
	}
}

type pendingShellTradeSend struct {
	packet  []byte
	onSent  func(time.Time)
	onError func(time.Time, error)
}

type pendingShellTradeRequest struct {
	event         gstrade.Event
	receivedAt    time.Time
	generation    uint64
	mapGeneration uint64
	mapID         int32
}

// ShellTradeController transfers complete unbound shell stacks from a party
// member to the current party leader. A leader accepts requests only when the
// requester's live NPC resolves to a PlayerID in the current TeamState roster.
// The controller is deliberately not wired into Bot; callers opt in by calling
// Handle and Tick from their own coordinator.
type ShellTradeController struct {
	log        *botlog.Logger
	send       Sender
	world      *gsworld.World
	team       *TeamState
	inventory  *gsitem.Inventory
	arbiter    *ItemOperationArbiter
	limiter    *OperationLimiter
	generation uint64

	state          shellTradeState
	stateEnteredAt time.Time
	deadline       time.Time
	nextAttempt    time.Time

	initiator       bool
	leaderSide      bool
	peerNPCID       uint32
	peerPlayerID    uint32
	batch           []gsitem.Item
	batchIDs        []uint32
	ownLockSent     time.Time
	confirmAt       time.Time
	confirmCode     uint32
	requestSent     bool
	trading         bool
	deferredLock    *gstrade.Event
	pendingRequests []pendingShellTradeRequest
	outbox          []pendingShellTradeSend
	flushing        bool
	initiatedPeriod string
	completedPeriod string
}

func NewShellTradeController(log *botlog.Logger, send Sender, world *gsworld.World,
	team *TeamState, inventory *gsitem.Inventory, arbiter *ItemOperationArbiter,
	limiter *OperationLimiter, generation ...uint64) *ShellTradeController {
	currentGeneration := uint64(0)
	if len(generation) != 0 {
		currentGeneration = generation[0]
	}

	return &ShellTradeController{
		log:        log,
		send:       send,
		world:      world,
		team:       team,
		inventory:  inventory,
		arbiter:    arbiter,
		limiter:    limiter,
		generation: currentGeneration,
	}
}

// Active reports whether a shell trade or its inventory reconciliation is in progress.
func (controller *ShellTradeController) Active() bool {
	return controller != nil && (controller.state != shellTradeIdle || len(controller.outbox) != 0)
}

// InFlight excludes packets that are merely queued behind the outbound
// limiter. Once onSent advances the protocol, the server owns the outcome.
func (controller *ShellTradeController) InFlight() bool {
	if controller == nil {
		return false
	}
	switch controller.state {
	case shellTradePeerLock:
		return !controller.ownLockSent.IsZero()
	case shellTradeResult:
		return true
	case shellTradeWaiting:
		return controller.requestSent
	default:
		return false
	}
}

func (controller *ShellTradeController) AwaitingSnapshot() bool {
	return controller != nil && controller.state == shellTradeInventorySync
}

func (controller *ShellTradeController) CompletedForPeriod(now time.Time) bool {
	return controller != nil && controller.completedPeriod == now.Format("20060102")
}

func (controller *ShellTradeController) CanStartMemberTransfer() bool {
	return controller.CanStartMemberTransferAt(time.Now())
}

func (controller *ShellTradeController) BackoffUntil(now time.Time) (time.Time, bool) {
	if controller == nil || controller.nextAttempt.IsZero() || !now.Before(controller.nextAttempt) {
		return time.Time{}, false
	}
	return controller.nextAttempt, true
}

func (controller *ShellTradeController) CanStartMemberTransferAt(now time.Time) bool {
	if controller == nil || controller.world == nil || controller.team == nil ||
		controller.inventory == nil {
		return false
	}
	if controller.initiatedPeriod == now.Format("20060102") {
		return false
	}
	self, known := controller.world.Self()
	if !known || self.PlayerID == 0 || controller.team.TeamID() == 0 {
		return false
	}
	leaderPlayerID := controller.team.LeaderID()
	if leaderPlayerID == 0 || leaderPlayerID == self.PlayerID {
		return false
	}
	leader, visible := controller.world.EntityByPlayerID(leaderPlayerID)
	return visible && leader.ID != 0 && withinShellTradeDistance(self, leader) && len(controller.shellBatch()) > 0
}

// Handle processes the S2C player-trade family. It returns true for every
// player-trade packet, including rejected or malformed requests.
func (controller *ShellTradeController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if controller == nil || packet.Protocol != gstrade.ProtocolS2C {
		return false
	}
	if controller.world == nil || controller.team == nil || controller.inventory == nil {
		return true
	}
	event, err := gstrade.ParseS2C(packet.Payload)
	if err != nil {
		controller.logError("SHELL_TRADE_PACKET_INVALID", "error", err, "bytes", len(packet.Payload))
		return true
	}

	switch event.Subprotocol {
	case gstrade.S2CRequest:
		if event.Cancel {
			controller.handleRequest(event, now)
		} else {
			controller.enqueueRequest(event, now)
		}
	case gstrade.S2CResponse:
		controller.handleResponse(event, now)
	case gstrade.S2CTrading:
		controller.handleTrading(event, now)
	case gstrade.S2CLock:
		controller.handlePeerLock(event, now)
	case gstrade.S2CConfirm:
		controller.logDebug("SHELL_TRADE_PEER_CONFIRMED", "peer_npc_id", controller.peerNPCID)
	case gstrade.S2CEnd:
		controller.handleEnd(event.Success, now)
	}
	return true
}

// PendingRequest reports an inbound leader-side trade intent. Packet handling
// only records it; Bot starts it after higher-priority organization work yields.
func (controller *ShellTradeController) PendingRequest() bool {
	return controller != nil && len(controller.pendingRequests) != 0
}

func (controller *ShellTradeController) StartPendingRequest(now time.Time) bool {
	if controller == nil || len(controller.pendingRequests) == 0 || controller.Active() {
		return false
	}
	pending := controller.pendingRequests[0]
	if pending.generation != controller.generation || now.Sub(pending.receivedAt) > shellTradeRequestTTL ||
		pending.mapGeneration != controller.world.MapGeneration() || pending.mapID != controller.world.MapTemplateID() {
		controller.pendingRequests[0] = pendingShellTradeRequest{}
		controller.pendingRequests = controller.pendingRequests[1:]
		controller.logEvent("SHELL_TRADE_REQUEST_EXPIRED", "peer_npc_id", pending.event.NPCID)
		return false
	}
	if !controller.handleRequest(pending.event, now) {
		return false
	}
	controller.pendingRequests[0] = pendingShellTradeRequest{}
	controller.pendingRequests = controller.pendingRequests[1:]
	return controller.Active()
}

func (controller *ShellTradeController) enqueueRequest(event gstrade.Event, now time.Time) {
	if event.NPCID == 0 {
		return
	}
	if controller.Active() && controller.peerNPCID == event.NPCID {
		controller.logDebug("SHELL_TRADE_REQUEST_DUPLICATE", "peer_npc_id", event.NPCID)
		return
	}
	controller.prunePendingRequests(now)
	for _, pending := range controller.pendingRequests {
		if pending.event.NPCID == event.NPCID {
			controller.logDebug("SHELL_TRADE_REQUEST_DUPLICATE", "peer_npc_id", event.NPCID)
			return
		}
	}
	if len(controller.pendingRequests) >= shellTradeRequestLimit {
		controller.logEvent("SHELL_TRADE_REQUEST_DROPPED", "peer_npc_id", event.NPCID,
			"reason", "queue_full", "queue_depth", len(controller.pendingRequests))
		return
	}
	controller.pendingRequests = append(controller.pendingRequests, pendingShellTradeRequest{
		event: event, receivedAt: now, generation: controller.generation,
		mapGeneration: controller.world.MapGeneration(), mapID: controller.world.MapTemplateID(),
	})
	controller.logEvent("SHELL_TRADE_REQUEST_QUEUED", "peer_npc_id", event.NPCID,
		"queue_depth", len(controller.pendingRequests))
}

func (controller *ShellTradeController) prunePendingRequests(now time.Time) {
	if len(controller.pendingRequests) == 0 || controller.world == nil {
		return
	}
	mapGeneration := controller.world.MapGeneration()
	mapID := controller.world.MapTemplateID()
	kept := controller.pendingRequests[:0]
	for _, pending := range controller.pendingRequests {
		if pending.generation == controller.generation &&
			now.Sub(pending.receivedAt) <= shellTradeRequestTTL &&
			pending.mapGeneration == mapGeneration && pending.mapID == mapID {
			kept = append(kept, pending)
		}
	}
	clear(controller.pendingRequests[len(kept):])
	controller.pendingRequests = kept
}

// Tick starts member transfers and advances timeout/confirmation timers.
// It returns true while the controller owns an active trade operation.
func (controller *ShellTradeController) Tick(now time.Time) bool {
	if controller == nil || controller.send == nil || controller.world == nil ||
		controller.team == nil || controller.inventory == nil {
		return false
	}
	if len(controller.outbox) != 0 {
		controller.flushTradeSend(now)
		return controller.Active()
	}

	switch controller.state {
	case shellTradeIdle:
		if now.Before(controller.nextAttempt) {
			return false
		}
		controller.startMemberTransfer(now)
	case shellTradeConfirmDelay:
		if !now.Before(controller.confirmAt) {
			controller.queueTradeSend(now, gstrade.BuildConfirm(controller.confirmCode),
				func(sentAt time.Time) {
					controller.deadline = sentAt.Add(shellTradeResultTimeout)
					controller.setState(sentAt, shellTradeResult, "confirm_sent")
					controller.logEvent("SHELL_TRADE_CONFIRM_SENT", "peer_npc_id", controller.peerNPCID)
				},
				func(failedAt time.Time, err error) {
					controller.logError("SHELL_TRADE_CONFIRM_SEND_FAIL", "error", err)
					controller.abort(failedAt, "confirm_send_failed", true)
				})
		}
	case shellTradeInventorySync:
		if controller.batchRemoved() {
			count := len(controller.batchIDs)
			controller.finish(now, false)
			controller.logEvent("SHELL_TRADE_BATCH_SYNCED", "stacks", count)
		} else if !now.Before(controller.deadline) {
			controller.logError("SHELL_TRADE_INVENTORY_SYNC_TIMEOUT", "stacks", len(controller.batchIDs))
			controller.finish(now, true)
		}
	default:
		if !controller.deadline.IsZero() && !now.Before(controller.deadline) {
			controller.abort(now, "timeout", true)
		}
	}
	return controller.Active()
}

func (controller *ShellTradeController) startMemberTransfer(now time.Time) {
	if controller.initiatedPeriod == now.Format("20060102") {
		return
	}
	self, known := controller.world.Self()
	if !known || self.PlayerID == 0 || controller.team.TeamID() == 0 {
		return
	}
	leaderPlayerID := controller.team.LeaderID()
	if leaderPlayerID == 0 || leaderPlayerID == self.PlayerID {
		return
	}
	leader, visible := controller.world.EntityByPlayerID(leaderPlayerID)
	if !visible || leader.ID == 0 || !withinShellTradeDistance(self, leader) {
		return
	}
	batch := controller.shellBatch()
	if len(batch) == 0 || !controller.acquire(now) {
		return
	}
	packet, err := gstrade.BuildRequest(leader.ID, false)
	if err != nil {
		controller.finish(now, true)
		return
	}
	controller.initiator = true
	controller.leaderSide = false
	controller.peerNPCID = leader.ID
	controller.peerPlayerID = leaderPlayerID
	controller.batch = batch
	controller.batchIDs = itemIDs(batch)
	controller.setState(now, shellTradeWaiting, "member_request_started")
	controller.queueTradeSend(now, packet,
		func(sentAt time.Time) {
			controller.requestSent = true
			controller.initiatedPeriod = sentAt.Format("20060102")
			controller.deadline = sentAt.Add(shellTradeReplyTimeout)
			controller.logEvent("SHELL_TRADE_REQUEST_SENT", "leader_npc_id", leader.ID, "stacks", len(batch))
		},
		func(failedAt time.Time, err error) {
			controller.logError("SHELL_TRADE_REQUEST_SEND_FAIL", "error", err, "leader_npc_id", leader.ID)
			controller.finish(failedAt, true)
		})
}

// handleRequest returns false only when the head request must remain queued
// until the server has supplied authoritative Team/World identity data.
func (controller *ShellTradeController) handleRequest(event gstrade.Event, now time.Time) bool {
	if event.NPCID == 0 {
		return true
	}
	if event.Cancel {
		controller.removePendingRequests(event.NPCID)
		if controller.Active() && controller.peerNPCID == event.NPCID {
			controller.abort(now, "peer_cancelled", false)
		}
		return true
	}
	if controller.Active() || !controller.team.SnapshotKnown() {
		return false
	}
	self, selfKnown := controller.world.Self()
	if !selfKnown || self.PlayerID == 0 {
		return false
	}
	if controller.team.TeamID() != 0 && controller.team.LeaderID() == 0 {
		return false
	}

	requester, known := controller.world.Entity(event.NPCID)
	if !known || requester.PlayerID == 0 {
		return false
	}
	allowed := len(hangoutSpotsFor(controller.world.MapTemplateID())) != 0 &&
		self.PlayerID == controller.team.LeaderID() && controller.currentTeamMember(requester.PlayerID) &&
		withinShellTradeDistance(self, requester)
	if allowed && !controller.acquire(now) {
		return false
	}
	response, err := gstrade.BuildResponse(event.NPCID, allowed)
	if err != nil {
		if allowed {
			controller.finish(now, true)
		}
		return true
	}
	if !allowed {
		controller.queueTradeSend(now, response,
			func(time.Time) {
				controller.logEvent("SHELL_TRADE_REQUEST_REJECTED", "peer_npc_id", event.NPCID)
			},
			func(_ time.Time, err error) {
				controller.logError("SHELL_TRADE_RESPONSE_SEND_FAIL", "error", err,
					"peer_npc_id", event.NPCID)
			})
		return true
	}

	controller.initiator = false
	controller.leaderSide = true
	controller.peerNPCID = event.NPCID
	controller.peerPlayerID = requester.PlayerID
	controller.setState(now, shellTradeWaiting, "leader_request_accepted")
	controller.queueTradeSend(now, response,
		func(sentAt time.Time) {
			controller.requestSent = true
			controller.deadline = sentAt.Add(shellTradeReplyTimeout)
			controller.logEvent("SHELL_TRADE_REQUEST_ACCEPTED", "member_player_id", requester.PlayerID,
				"member_npc_id", requester.ID)
		},
		func(failedAt time.Time, err error) {
			controller.logError("SHELL_TRADE_RESPONSE_SEND_FAIL", "error", err,
				"peer_npc_id", event.NPCID)
			controller.finish(failedAt, true)
		})
	return true
}

func (controller *ShellTradeController) removePendingRequests(npcID uint32) {
	if npcID == 0 || len(controller.pendingRequests) == 0 {
		return
	}
	kept := controller.pendingRequests[:0]
	for _, pending := range controller.pendingRequests {
		if pending.event.NPCID != npcID {
			kept = append(kept, pending)
		}
	}
	removed := len(controller.pendingRequests) - len(kept)
	clear(controller.pendingRequests[len(kept):])
	controller.pendingRequests = kept
	if removed != 0 {
		controller.logEvent("SHELL_TRADE_PENDING_CANCELLED", "peer_npc_id", npcID,
			"removed", removed, "queue_depth", len(controller.pendingRequests))
	}
}

func (controller *ShellTradeController) handleResponse(event gstrade.Event, now time.Time) {
	if controller.state != shellTradeWaiting || !controller.initiator || event.NPCID != controller.peerNPCID {
		return
	}
	if !event.Accepted {
		controller.abort(now, "request_refused", false)
	}
}

func (controller *ShellTradeController) handleTrading(event gstrade.Event, now time.Time) {
	if controller.state != shellTradeWaiting || event.NPCID != controller.peerNPCID {
		return
	}
	if !controller.peerStillAllowed() {
		controller.abort(now, "peer_not_in_current_team", true)
		return
	}

	offer := gstrade.Offer{}
	if !controller.leaderSide {
		items, ok := controller.refreshBatch()
		if !ok {
			controller.abort(now, "member_inventory_changed", true)
			return
		}
		offer.Items = make([]gstrade.OfferItem, 0, len(items))
		for index, item := range items {
			offer.Items = append(offer.Items, gstrade.OfferItem{
				ItemID: item.ID,
				Room:   item.Room,
				X:      item.X,
				Y:      item.Y,
				TradeX: uint8(index % 3),
				TradeY: uint8(index / 3),
			})
		}
		controller.batch = items
		controller.batchIDs = itemIDs(items)
	}

	packet, err := gstrade.BuildLock(offer)
	if err != nil {
		controller.abort(now, "lock_build_failed", true)
		return
	}
	controller.trading = true
	controller.setState(now, shellTradePeerLock, "trade_opened")
	controller.queueTradeSend(now, packet,
		func(sentAt time.Time) {
			controller.ownLockSent = sentAt
			controller.deadline = sentAt.Add(shellTradeReplyTimeout)
			controller.logEvent("SHELL_TRADE_LOCK_SENT", "leader_side", controller.leaderSide,
				"stacks", len(offer.Items))
			if controller.deferredLock != nil {
				event := *controller.deferredLock
				controller.deferredLock = nil
				controller.processPeerLock(event, sentAt)
			}
		},
		func(failedAt time.Time, err error) {
			controller.logError("SHELL_TRADE_LOCK_SEND_FAIL", "error", err,
				"peer_npc_id", controller.peerNPCID)
			controller.abort(failedAt, "lock_send_failed", true)
		})
}

func (controller *ShellTradeController) handlePeerLock(event gstrade.Event, now time.Time) {
	if controller.state != shellTradePeerLock {
		return
	}
	if controller.ownLockSent.IsZero() {
		deferred := event
		controller.deferredLock = &deferred
		return
	}
	controller.processPeerLock(event, now)
}

func (controller *ShellTradeController) processPeerLock(event gstrade.Event, now time.Time) {
	if !controller.validPeerOffer(event) || !controller.peerStillAllowed() {
		controller.abort(now, "invalid_peer_offer", true)
		return
	}
	selfNPCID := controller.world.SelfID()
	if selfNPCID == 0 || controller.peerNPCID == 0 {
		controller.abort(now, "missing_npc_identity", true)
		return
	}
	peerIDs := make([]uint32, 0, len(event.Items))
	for _, item := range event.Items {
		peerIDs = append(peerIDs, item.ID)
	}
	controller.confirmCode = gstrade.ConfirmCode(peerIDs, event.Checksum, event.Money,
		controller.peerNPCID, selfNPCID)
	controller.confirmAt = now.Add(gstrade.ConfirmWait)
	if ownReady := controller.ownLockSent.Add(gstrade.ConfirmWait); ownReady.After(controller.confirmAt) {
		controller.confirmAt = ownReady
	}
	controller.setState(now, shellTradeConfirmDelay, "both_sides_locked")
	controller.deadline = controller.confirmAt.Add(shellTradeResultTimeout)
	controller.logEvent("SHELL_TRADE_BOTH_LOCKED", "confirm_at", controller.confirmAt,
		"peer_stacks", len(event.Items))
}

func (controller *ShellTradeController) handleEnd(success bool, now time.Time) {
	if !controller.Active() {
		return
	}
	if !success {
		controller.abort(now, "server_end_failed", false)
		return
	}
	if controller.leaderSide {
		controller.logEvent("SHELL_TRADE_RECEIVE_COMPLETE", "member_player_id", controller.peerPlayerID)
		controller.finish(now, false)
		return
	}
	controller.setState(now, shellTradeInventorySync, "server_end_confirmed")
	controller.deadline = now.Add(shellTradeSyncTimeout)
	controller.logEvent("SHELL_TRADE_SEND_COMPLETE", "stacks", len(controller.batchIDs))
}

func (controller *ShellTradeController) validPeerOffer(event gstrade.Event) bool {
	if event.Money != 0 || event.Coin != 0 {
		return false
	}
	if !controller.leaderSide {
		return len(event.Items) == 0
	}
	if len(event.Items) == 0 || len(event.Items) > gstrade.MaxOfferItems {
		return false
	}
	for _, item := range event.Items {
		if item.ID == 0 || item.Bound || !isShellTemplate(gsitem.Template{
			Genre: item.Genre, Detail: item.Detail, Particular: item.Particular, Level: item.Level,
		}) {
			return false
		}
	}
	return true
}

func (controller *ShellTradeController) shellBatch() []gsitem.Item {
	items := controller.inventory.Snapshot()
	batch := make([]gsitem.Item, 0, gstrade.MaxOfferItems)
	for _, item := range items {
		if item.ID == 0 || !isShellTemplate(item.Template) {
			continue
		}
		if !item.HasSyncFields(gsitem.SyncCraftFields) {
			return nil
		}
		if item.Count == 0 || item.Bound {
			continue
		}
		batch = append(batch, item)
		if len(batch) == gstrade.MaxOfferItems {
			break
		}
	}
	return batch
}

func (controller *ShellTradeController) refreshBatch() ([]gsitem.Item, bool) {
	items := make([]gsitem.Item, 0, len(controller.batchIDs))
	for _, itemID := range controller.batchIDs {
		item, ok := controller.inventory.FindID(itemID)
		if !ok || !item.HasSyncFields(gsitem.SyncCraftFields) || item.Count == 0 || item.Bound ||
			!isShellTemplate(item.Template) {
			return nil, false
		}
		items = append(items, item)
	}
	return items, len(items) > 0
}

func (controller *ShellTradeController) batchRemoved() bool {
	for _, itemID := range controller.batchIDs {
		if item, exists := controller.inventory.FindID(itemID); exists {
			if !item.HasSyncFields(gsitem.SyncCount) || item.Count > 0 {
				return false
			}
		}
	}
	return true
}

func (controller *ShellTradeController) isLeader() bool {
	self, known := controller.world.Self()
	return known && self.PlayerID != 0 && self.PlayerID == controller.team.LeaderID()
}

func (controller *ShellTradeController) currentTeamMember(playerID uint32) bool {
	if playerID == 0 || controller.team.teamID == 0 {
		return false
	}
	for _, member := range controller.team.members {
		if member.PlayerID == playerID && member.Online {
			return true
		}
	}
	return false
}

func (controller *ShellTradeController) peerStillAllowed() bool {
	self, selfKnown := controller.world.Self()
	peer, peerKnown := controller.world.Entity(controller.peerNPCID)
	if !selfKnown || !peerKnown || peer.PlayerID != controller.peerPlayerID ||
		!withinShellTradeDistance(self, peer) {
		return false
	}
	if controller.leaderSide {
		return controller.isLeader() && controller.currentTeamMember(controller.peerPlayerID)
	}
	return controller.team.TeamID() != 0 && controller.team.LeaderID() == controller.peerPlayerID
}

func withinShellTradeDistance(left, right gsworld.Entity) bool {
	deltaX := float64(left.Position.X - right.Position.X)
	deltaY := float64(left.Position.Y - right.Position.Y)
	return math.Hypot(deltaX, deltaY) <= shellTradeMaxDistance
}

func (controller *ShellTradeController) acquire(now time.Time) bool {
	return controller.arbiter == nil || controller.arbiter.Acquire(shellTradeOwner, now)
}

func (controller *ShellTradeController) setState(now time.Time, state shellTradeState, reason string) {
	if controller == nil || controller.state == state {
		return
	}
	previous := controller.state
	enteredAt := controller.stateEnteredAt
	controller.state = state
	controller.stateEnteredAt = now
	logFSMTransition(controller.log, "shell_trade", previous.name(), state.name(), reason,
		now, enteredAt,
		"peer_npc_id", controller.peerNPCID,
		"peer_player_id", controller.peerPlayerID,
		"leader_side", controller.leaderSide,
		"initiator", controller.initiator,
		"request_sent", controller.requestSent,
		"deadline", formatTaskTime(controller.deadline),
		"batch_stacks", len(controller.batchIDs))
}

func (controller *ShellTradeController) abort(now time.Time, reason string, notifyServer bool) {
	controller.logEvent("SHELL_TRADE_ABORT", "reason", reason, "peer_npc_id", controller.peerNPCID)
	controller.outbox = nil
	if notifyServer && controller.send != nil && controller.state != shellTradeInventorySync {
		var packet []byte
		if controller.initiator && controller.requestSent && !controller.trading {
			packet, _ = gstrade.BuildRequest(controller.peerNPCID, true)
		} else if controller.trading || controller.requestSent {
			packet = gstrade.BuildEnd()
		}
		if len(packet) != 0 {
			controller.setState(now, shellTradeCancelling, "abort_notify_server")
			controller.deadline = time.Time{}
			controller.queueTradeSend(now, packet,
				func(sentAt time.Time) { controller.finish(sentAt, true) },
				func(failedAt time.Time, err error) {
					controller.logError("SHELL_TRADE_CANCEL_SEND_FAIL", "error", err)
					controller.finish(failedAt, true)
				})
			return
		}
	}
	controller.finish(now, true)
}

func (controller *ShellTradeController) finish(now time.Time, retryDelay bool) {
	completedOutboundTransfer := controller.initiator && !controller.leaderSide
	if controller.arbiter != nil {
		controller.arbiter.Release(shellTradeOwner)
	}
	controller.setState(now, shellTradeIdle, "finish")
	controller.deadline = time.Time{}
	controller.initiator = false
	controller.leaderSide = false
	controller.peerNPCID = 0
	controller.peerPlayerID = 0
	controller.batch = nil
	controller.batchIDs = nil
	controller.ownLockSent = time.Time{}
	controller.confirmAt = time.Time{}
	controller.confirmCode = 0
	controller.requestSent = false
	controller.trading = false
	controller.deferredLock = nil
	controller.outbox = nil
	if retryDelay {
		controller.nextAttempt = now.Add(shellTradeRetryDelay)
	} else if completedOutboundTransfer {
		controller.completedPeriod = now.Format("20060102")
		controller.nextAttempt = time.Time{}
	}
}

func (controller *ShellTradeController) queueTradeSend(now time.Time, packet []byte,
	onSent func(time.Time), onError func(time.Time, error)) {

	controller.outbox = append(controller.outbox, pendingShellTradeSend{
		packet: packet, onSent: onSent, onError: onError,
	})
	if !controller.flushing {
		controller.flushTradeSend(now)
	}
}

func (controller *ShellTradeController) flushTradeSend(now time.Time) bool {
	if len(controller.outbox) == 0 {
		return false
	}
	if controller.limiter != nil && !controller.limiter.Allow(now) {
		return false
	}
	pending := controller.outbox[0]
	controller.flushing = true
	var err error
	if controller.send == nil {
		err = errors.New("shell trade sender is nil")
	} else {
		err = controller.send.Send(pending.packet)
	}
	if err != nil {
		if SendThrottled(err) {
			controller.flushing = false
			return false
		}
		controller.outbox[0] = pendingShellTradeSend{}
		controller.outbox = controller.outbox[1:]
		if pending.onError != nil {
			pending.onError(now, err)
		}
	} else {
		controller.outbox[0] = pendingShellTradeSend{}
		controller.outbox = controller.outbox[1:]
		if pending.onSent != nil {
			pending.onSent(now)
		}
	}
	controller.flushing = false
	return true
}

func (controller *ShellTradeController) logEvent(name string, fields ...any) {
	if controller.log != nil {
		controller.log.Event(name, fields...)
	}
}

func (controller *ShellTradeController) logDebug(name string, fields ...any) {
	if controller.log != nil {
		controller.log.Debug(name, fields...)
	}
}

func (controller *ShellTradeController) logError(name string, fields ...any) {
	if controller.log != nil {
		controller.log.Error(name, fields...)
	}
}

func isShellTemplate(template gsitem.Template) bool {
	_, ok := shellTradeTemplates[template]
	return ok
}

func itemIDs(items []gsitem.Item) []uint32 {
	ids := make([]uint32, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

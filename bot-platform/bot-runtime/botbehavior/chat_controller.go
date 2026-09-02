package botbehavior

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	chatMaxThreads        = 64
	chatMaxPending        = 8
	chatThreadTTL         = 15 * time.Minute
	chatReplyTTL          = 18 * time.Second
	chatInsultWindow      = 2 * time.Minute
	chatInsultMute        = 10 * time.Minute
	chatFleetOwnerTTL     = chatThreadTTL
	chatFleetOwnerLimit   = 1024
	chatDuplicateInputTTL = 20 * time.Second
	chatRecentInputLimit  = 8
	chatRejectLogInterval = 30 * time.Second
	chatMaxTextBytes      = 1023
)

type chatThreadKey struct {
	private bool
	channel gschat.Channel
	peer    string
}

type chatRecentInput struct {
	fingerprint uint64
	receivedAt  int64
}

type chatThread struct {
	lastSeen       time.Time
	lastIntent     gschat.Intent
	lastTopic      string
	lastEntity     string
	lastReplyHash  uint64
	recentInputs   [chatRecentInputLimit]chatRecentInput
	turns          uint16
	insultWindowAt time.Time
	insultCount    uint8
	mutedUntil     time.Time
}

type pendingChatReply struct {
	key              chatThreadKey
	private          bool
	channel          gschat.Channel
	receiver         string
	text             string
	intent           gschat.Intent
	inputFingerprint uint64
	queuedAt         time.Time
	readyAt          time.Time
	expiresAt        time.Time
	attempts         uint8
	refreshSelfState bool
	replyInput       gschat.ReplyInput
}

type chatCounters struct {
	rxAccepted uint64
	rxRejected uint64
	queued     uint64
	sent       uint64
	dropped    uint64
	evicted    uint64
}

// ChatController is tick-driven. It owns no goroutine or timer and keeps only
// bounded summaries, never a received packet or full conversation transcript.
type ChatController struct {
	role        string
	roleExact   string
	instance    string
	log         *botlog.Logger
	send        Sender
	persona     gschat.Persona
	random      *rand.Rand
	threads     map[chatThreadKey]*chatThread
	pending     []pendingChatReply
	nextNearby  time.Time
	nextWorld   time.Time
	nextTong    time.Time
	nextKin     time.Time
	nextPrivate time.Time
	lastPrune   time.Time
	lastStats   time.Time
	lastReject  time.Time
	counters    chatCounters
	closed      bool
}

type chatFleetOwner struct {
	instance string
	expires  time.Time
}

type chatFleetState struct {
	mu         sync.Mutex
	roles      map[string]int
	shardIndex int
	shardCount int
	instances  map[string]string
	owners     map[uint64]chatFleetOwner
	lastPrune  time.Time
}

type chatRoleIdentity struct {
	exact string
	owner int
}

// chatFleetCatalog is built once before sessions start, then read without the
// mutable fleet lock on every broadcast chat packet.
type chatFleetCatalog struct {
	shardIndex       int
	shardCount       int
	activeShards     []int
	exactOwners      map[string]int
	uniqueAliases    map[string]chatRoleIdentity
	ambiguousAliases map[string]struct{}
	maxAliasTokens   int
	maxExactBytes    int
	maxExactTokens   int
}

var processChatCatalog atomic.Pointer[chatFleetCatalog]

var processChatFleet = chatFleetState{
	roles:      make(map[string]int),
	shardCount: 1,
	instances:  make(map[string]string),
	owners:     make(map[uint64]chatFleetOwner),
}

// ConfigureChatFleet installs the full offline role catalog and the exact
// shard ownership computed by loginprobe. Exact Unicode names are authoritative;
// accent-folded aliases are retained only when they resolve to one role.
func ConfigureChatFleet(shardIndex, shardCount int, roleOwners map[string]int) {
	if shardCount < 1 || shardIndex < 0 || shardIndex >= shardCount {
		shardIndex, shardCount = 0, 1
	}
	catalog := buildChatFleetCatalog(shardIndex, shardCount, roleOwners)
	processChatCatalog.Store(catalog)

	// Keep only the shard values for callers constructed without a configured
	// catalog. Production hot-path reads use the immutable catalog above.
	processChatFleet.mu.Lock()
	processChatFleet.shardIndex = shardIndex
	processChatFleet.shardCount = shardCount
	processChatFleet.mu.Unlock()
}

func buildChatFleetCatalog(shardIndex, shardCount int, roleOwners map[string]int) *chatFleetCatalog {
	roles := make([]string, 0, len(roleOwners))
	for role := range roleOwners {
		roles = append(roles, role)
	}
	sort.Slice(roles, func(left, right int) bool {
		leftExact, rightExact := chatExactRoleKey(roles[left]), chatExactRoleKey(roles[right])
		if leftExact != rightExact {
			return leftExact < rightExact
		}
		return roles[left] < roles[right]
	})

	exactOwners := make(map[string]int, min(len(roleOwners), 4096))
	activeSet := make(map[int]struct{}, shardCount)
	maxExactBytes := 0
	maxExactTokens := 0
	for _, role := range roles {
		owner := roleOwners[role]
		if owner < 0 || owner >= shardCount {
			continue
		}
		exact := chatExactRoleKey(role)
		if exact == "" {
			continue
		}
		previous, exists := exactOwners[exact]
		if !exists && len(exactOwners) >= 4096 {
			continue
		}
		if exists && previous != owner {
			exactOwners[exact] = -1
		} else {
			exactOwners[exact] = owner
		}
		maxExactBytes = max(maxExactBytes, len(exact))
		maxExactTokens = max(maxExactTokens, len(strings.Fields(exact)))
		activeSet[owner] = struct{}{}
	}

	aliases := make(map[string]chatRoleIdentity, len(exactOwners))
	ambiguousAliases := make(map[string]struct{})
	maxAliasTokens := 0
	for exact, owner := range exactOwners {
		if owner < 0 {
			continue
		}
		alias := gschat.Normalize(exact)
		if alias == "" {
			continue
		}
		if _, ambiguous := ambiguousAliases[alias]; ambiguous {
			continue
		}
		if previous, exists := aliases[alias]; exists && previous.exact != exact {
			delete(aliases, alias)
			ambiguousAliases[alias] = struct{}{}
			maxAliasTokens = max(maxAliasTokens, len(strings.Fields(alias)))
			continue
		}
		aliases[alias] = chatRoleIdentity{exact: exact, owner: owner}
		maxAliasTokens = max(maxAliasTokens, len(strings.Fields(alias)))
	}

	active := make([]int, 0, len(activeSet))
	for owner := 0; owner < shardCount; owner++ {
		if _, found := activeSet[owner]; found {
			active = append(active, owner)
		}
	}
	if len(active) == 0 {
		for owner := 0; owner < shardCount; owner++ {
			active = append(active, owner)
		}
	}
	return &chatFleetCatalog{
		shardIndex: shardIndex, shardCount: shardCount, activeShards: active,
		exactOwners: exactOwners, uniqueAliases: aliases, ambiguousAliases: ambiguousAliases,
		maxAliasTokens: maxAliasTokens, maxExactBytes: maxExactBytes, maxExactTokens: maxExactTokens,
	}
}

func NewChatController(log *botlog.Logger, send Sender, role string, seed int64) *ChatController {
	role = strings.TrimSpace(role)
	roleExact := chatExactRoleKey(role)
	roleNorm := gschat.Normalize(role)
	instance := roleExact
	if instance == "" {
		instance = roleNorm
	}
	if log != nil && log.BotID() != "" {
		instance += "#" + log.BotID()
	}
	controller := &ChatController{
		role:      role,
		roleExact: roleExact,
		instance:  instance,
		log:       log,
		send:      send,
		persona:   gschat.PersonaFor(role),
		random:    rand.New(rand.NewSource(seed ^ 0x43484154)),
		threads:   make(map[chatThreadKey]*chatThread),
		pending:   make([]pendingChatReply, 0, chatMaxPending),
	}
	chatFleetRegister(instance, roleExact)
	return controller
}

// Handle consumes protocol 233 even when the command is not conversational.
func (controller *ChatController) Handle(packet gsprotocol.Packet, now time.Time, snapshot gschat.Snapshot) bool {
	if packet.Protocol != gschat.ProtocolServer {
		return false
	}
	if controller == nil || controller.closed {
		return true
	}
	message, err := gschat.Parse(packet)
	if err != nil {
		controller.rejectPacket(err, now)
		return true
	}
	controller.prune(now)

	senderExact := chatExactRoleKey(message.Sender)
	senderNorm := gschat.Normalize(message.Sender)
	if senderExact == "" || senderExact == controller.roleExact {
		controller.drop(now, "self_sender", message, 0)
		return true
	}
	if chatSystemSender(senderNorm) {
		controller.drop(now, "system_sender", message, 0)
		return true
	}
	if chatFleetKnownRole(senderExact) {
		controller.drop(now, "local_bot_sender", message, 0)
		return true
	}
	if message.Command == gschat.CommandPrivate && chatExactRoleKey(message.Receiver) != controller.roleExact {
		controller.drop(now, "private_receiver_mismatch", message, 0)
		return true
	}
	peerKey := chatPeerKey(message.Sender)
	if peerKey == "" {
		controller.drop(now, "sender_identity_missing", message, 0)
		return true
	}

	inputFingerprint := gschat.Fingerprint(
		strconv.Itoa(int(message.Command)), strconv.Itoa(int(message.Channel)), peerKey,
		gschat.Normalize(message.Text),
	)
	private := message.Command == gschat.CommandPrivate
	direct := private
	if !private {
		mentionedRole, mentionedOwner, explicitMention := chatFleetMentionedRole(message.Text)
		switch {
		case mentionedRole != "" && mentionedOwner != chatFleetShardIndex():
			controller.drop(now, "mention_owned_by_other_shard", message, inputFingerprint)
			return true
		case mentionedRole == controller.roleExact:
			direct = true
		case mentionedRole != "":
			controller.drop(now, "mentions_other_bot", message, inputFingerprint)
			return true
		case explicitMention:
			controller.drop(now, "unknown_explicit_mention", message, inputFingerprint)
			return true
		}
	}
	addressedRole := ""
	if direct {
		addressedRole = controller.role
	}
	analysis := gschat.AnalyzeForRole(message.Text, direct, addressedRole)
	if direct && analysis.Intent == gschat.IntentStatement && analysis.Confidence < 60 &&
		!chatAcknowledgement(message.Text) {
		analysis.Intent = gschat.IntentUnknownQuestion
		analysis.Question = true
		analysis.Confidence = 65
	}
	var knowledge gschat.KnowledgeAnswer
	grounded := false
	if !private {
		if !chatFleetClaim(controller.instance, controller.roleExact, message.Channel,
			peerKey, direct, now) {
			controller.drop(now, "fleet_arbitration", message, inputFingerprint)
			return true
		}
		if !direct && (!chatGroupIntentEligible(analysis.Intent) || analysis.Confidence < 60) {
			// Resolve only after fleet arbitration, so a source-grounded command
			// without a question mark does not run the knowledge matcher 300 times.
			knowledge, grounded = gschat.AnswerKnowledge(message.Text, "")
			if !grounded {
				controller.drop(now, "unaddressed_intent", message, inputFingerprint)
				return true
			}
		}
	}

	key := chatThreadKey{private: private, channel: message.Channel, peer: peerKey}
	thread := controller.thread(key, now)
	if now.Before(thread.mutedUntil) {
		controller.drop(now, "peer_muted", message, inputFingerprint)
		return true
	}
	if thread.duplicateInput(inputFingerprint, now) {
		controller.drop(now, "duplicate_input", message, inputFingerprint)
		return true
	}
	if !thread.insultWindowAt.IsZero() && now.Sub(thread.insultWindowAt) > chatInsultWindow {
		thread.insultWindowAt = time.Time{}
		thread.insultCount = 0
	}

	disengage := false
	if analysis.Toxic {
		if thread.insultWindowAt.IsZero() {
			thread.insultWindowAt = now
		}
		thread.insultCount++
		if thread.insultCount > 3 {
			disengage = true
			thread.mutedUntil = now.Add(chatInsultMute)
		}
	}

	previousIntent := thread.lastIntent
	previousTopic := thread.lastTopic
	if !grounded {
		knowledge, grounded = gschat.AnswerKnowledge(message.Text, thread.lastEntity)
	}
	replyInput := gschat.ReplyInput{
		Text:            message.Text,
		Analysis:        analysis,
		PreviousIntent:  previousIntent,
		PreviousTopic:   previousTopic,
		Turns:           thread.turns,
		InsultCount:     thread.insultCount,
		DisengageInsult: disengage,
		Channel:         message.Channel,
		Private:         private,
		Persona:         controller.persona,
		Snapshot:        snapshot,
		LastReplyHash:   thread.lastReplyHash,
	}
	var reply string
	if grounded {
		analysis.Intent = gschat.IntentGameKnowledge
		analysis.Topic = gschat.ShortTopic(knowledge.Topic)
		analysis.Confidence = 100
		reply = knowledge.Reply
		if analysis.Toxic {
			replyInput.Analysis = analysis
			reply = chatCombineGroundedReaction(reply, chatComposeInsultReaction(replyInput))
		}
	} else {
		reply = chatComposeAnalyzed(replyInput)
	}
	if strings.TrimSpace(reply) == "" {
		controller.drop(now, "empty_reply", message, inputFingerprint)
		return true
	}

	thread.lastSeen = now
	thread.lastIntent = analysis.Intent
	if grounded {
		thread.lastEntity = knowledge.ContextKey
	} else if !chatGenericFollowup(message.Text) {
		thread.lastEntity = ""
	}
	if grounded || !chatGenericFollowup(message.Text) || thread.lastTopic == "" {
		thread.lastTopic = analysis.Topic
	}
	thread.lastReplyHash = gschat.Fingerprint(reply)
	if thread.turns < ^uint16(0) {
		thread.turns++
	}

	delay := controller.replyDelay(private, direct)
	refreshSelfState := !grounded && (chatSelfStateIntent(analysis.Intent) ||
		chatGenericFollowup(message.Text) && chatSelfStateIntent(previousIntent))
	pending := pendingChatReply{
		key:              key,
		private:          private,
		channel:          message.Channel,
		receiver:         message.Sender,
		text:             reply,
		intent:           analysis.Intent,
		inputFingerprint: inputFingerprint,
		queuedAt:         now,
		readyAt:          now.Add(delay),
		expiresAt:        now.Add(chatReplyTTL),
		refreshSelfState: refreshSelfState,
	}
	if pending.refreshSelfState {
		pending.replyInput = replyInput
	}
	controller.queue(pending, now)
	controller.counters.rxAccepted++
	// SUMMARY, KHÔNG PHẢI DETAIL. Đây là bằng chứng "gói chat CÓ tới bot", và
	// nó phải đếm được trên TOÀN hạm đội chứ không trên một mẫu 32 phiên. Lượt
	// 02/09/2026 ghi 0 dòng CHAT_* trên cả 300 nhân vật, mà với mức detail thì
	// con số 0 đó không phân biệt được "không có gói nào tới" với "bot nhận gói
	// nhưng phiên đó không nằm trong mẫu" — tức không kết luận được gì.
	controller.logEvent("CHAT_RX_ACCEPTED",
		"channel", chatRouteName(private, message.Channel), "command", message.Command,
		"sender_hash", chatHash(peerKey), "source_player_id", message.SourcePlayerID, "bytes", message.WireBytes,
		"intent", analysis.Intent, "confidence", analysis.Confidence, "grounded_kind", knowledge.Kind,
		"fingerprint", fmt.Sprintf("%016x", inputFingerprint))
	return true
}

func chatCombineGroundedReaction(answer, reaction string) string {
	answer = strings.TrimSpace(answer)
	reaction = strings.TrimSpace(reaction)
	if answer == "" {
		return gschat.TruncateUTF8(reaction, chatMaxTextBytes)
	}
	if reaction == "" {
		return gschat.TruncateUTF8(answer, chatMaxTextBytes)
	}
	return gschat.TruncateUTF8(answer+" "+reaction, chatMaxTextBytes)
}

func chatComposeAnalyzed(input gschat.ReplyInput) string {
	if !input.Analysis.Toxic || input.Analysis.Intent == gschat.IntentInsult {
		return gschat.Compose(input)
	}
	factInput := input
	factInput.DisengageInsult = false
	fact := gschat.Compose(factInput)
	return chatCombineGroundedReaction(fact, chatComposeInsultReaction(input))
}

func chatComposeInsultReaction(input gschat.ReplyInput) string {
	input.Analysis.Intent = gschat.IntentInsult
	return gschat.Compose(input)
}

func chatSelfStateIntent(intent gschat.Intent) bool {
	switch intent {
	case gschat.IntentLocation, gschat.IntentActivity, gschat.IntentLevel,
		gschat.IntentFaction, gschat.IntentTeam:
		return true
	default:
		return false
	}
}

// Tick sends at most one due reply, and only when the enclosing Bot tick has
// not already emitted another packet.
func (controller *ChatController) Tick(now time.Time, sourcePlayerID uint32, allowSend bool,
	snapshot gschat.Snapshot) bool {
	if controller == nil || controller.closed {
		return false
	}
	controller.prune(now)
	controller.emitStats(now)
	if !allowSend || controller.send == nil || sourcePlayerID == 0 {
		return false
	}

	selected := -1
	for index := range controller.pending {
		pending := &controller.pending[index]
		if now.Before(pending.readyAt) || !controller.cooldownReady(*pending, now) {
			continue
		}
		if selected < 0 || pending.readyAt.Before(controller.pending[selected].readyAt) {
			selected = index
		}
	}
	if selected < 0 {
		return false
	}

	pending := controller.pending[selected]
	if pending.refreshSelfState {
		pending.replyInput.Snapshot = snapshot
		pending.text = chatComposeAnalyzed(pending.replyInput)
		if strings.TrimSpace(pending.text) == "" {
			controller.removePending(selected)
			controller.counters.dropped++
			controller.logReject(now, "CHAT_REPLY_DROPPED", "reason", "refresh_empty",
				"channel", chatRouteName(pending.private, pending.channel))
			return false
		}
		controller.pending[selected].text = pending.text
	}
	var (
		packet []byte
		err    error
	)
	if pending.private {
		packet, err = gschat.BuildPrivate(sourcePlayerID, controller.role, pending.receiver, pending.text)
	} else {
		packet, err = gschat.BuildChannel(sourcePlayerID, controller.role, pending.channel, pending.text)
	}
	if err == nil {
		err = controller.send.Send(packet)
	}
	if err != nil {
		if SendThrottled(err) {
			controller.pending[selected].readyAt = now.Add(500 * time.Millisecond)
			return false
		}
		controller.pending[selected].attempts++
		if controller.pending[selected].attempts < 3 && now.Add(time.Second).Before(pending.expiresAt) {
			controller.pending[selected].readyAt = now.Add(time.Second)
			controller.logReject(now, "CHAT_REPLY_SEND_FAILED", "error", err,
				"channel", chatRouteName(pending.private, pending.channel), "attempt", controller.pending[selected].attempts)
			return false
		}
		controller.removePending(selected)
		controller.counters.dropped++
		controller.logReject(now, "CHAT_REPLY_DROPPED", "reason", "send_failed",
			"channel", chatRouteName(pending.private, pending.channel), "error", err)
		return false
	}

	controller.removePending(selected)
	controller.setCooldown(pending, now)
	if thread := controller.threads[pending.key]; thread != nil {
		thread.lastReplyHash = gschat.Fingerprint(pending.text)
	}
	controller.counters.sent++
	controller.logEvent("CHAT_REPLY_SENT",
		"channel", chatRouteName(pending.private, pending.channel), "intent", pending.intent,
		"bytes", len(packet), "latency_ms", now.Sub(pending.queuedAt).Milliseconds(),
		"fingerprint", fmt.Sprintf("%016x", pending.inputFingerprint))
	return true
}

func (controller *ChatController) needsFreshSnapshot(now time.Time) bool {
	if controller == nil || controller.closed {
		return false
	}
	for index := range controller.pending {
		pending := controller.pending[index]
		if pending.refreshSelfState && !now.Before(pending.readyAt) &&
			controller.cooldownReady(pending, now) {
			return true
		}
	}
	return false
}

func (controller *ChatController) Close(now time.Time) {
	if controller == nil || controller.closed {
		return
	}
	controller.closed = true
	chatFleetUnregister(controller.instance, controller.roleExact, now)
	clear(controller.pending)
	controller.pending = nil
	clear(controller.threads)
	controller.threads = nil
}

func (controller *ChatController) thread(key chatThreadKey, now time.Time) *chatThread {
	if thread := controller.threads[key]; thread != nil {
		thread.lastSeen = now
		return thread
	}
	if len(controller.threads) >= chatMaxThreads {
		var oldestKey chatThreadKey
		var oldestAt time.Time
		found := false
		for candidate, thread := range controller.threads {
			if controller.pendingFor(candidate) {
				continue
			}
			if !found || thread.lastSeen.Before(oldestAt) {
				oldestKey, oldestAt, found = candidate, thread.lastSeen, true
			}
		}
		if found {
			delete(controller.threads, oldestKey)
			controller.counters.evicted++
			controller.logDebug("CHAT_THREAD_EVICTED", "reason", "lru", "threads", len(controller.threads))
		}
	}
	thread := &chatThread{lastSeen: now}
	controller.threads[key] = thread
	return thread
}

func (thread *chatThread) duplicateInput(fingerprint uint64, now time.Time) bool {
	nowNanos := now.UnixNano()
	ttlNanos := int64(chatDuplicateInputTTL)
	oldest := 0
	oldestAt := int64(^uint64(0) >> 1)
	available := -1
	for index := range thread.recentInputs {
		entry := thread.recentInputs[index]
		if entry.receivedAt == 0 {
			if available < 0 {
				available = index
			}
			continue
		}
		age := nowNanos - entry.receivedAt
		if entry.fingerprint == fingerprint && age < ttlNanos {
			return true
		}
		if age >= ttlNanos && available < 0 {
			available = index
		}
		if entry.receivedAt < oldestAt {
			oldest = index
			oldestAt = entry.receivedAt
		}
	}
	if available < 0 {
		available = oldest
	}
	thread.recentInputs[available] = chatRecentInput{fingerprint: fingerprint, receivedAt: nowNanos}
	return false
}

func (controller *ChatController) queue(pending pendingChatReply, now time.Time) {
	for index := range controller.pending {
		if controller.pending[index].key == pending.key {
			controller.pending[index] = pending
			controller.counters.dropped++
			controller.logDebug("CHAT_REPLY_DROPPED", "reason", "superseded_by_newer_context",
				"channel", chatRouteName(pending.private, pending.channel))
			controller.logQueued(pending, now)
			return
		}
	}
	if len(controller.pending) >= chatMaxPending {
		evict := -1
		for index := range controller.pending {
			if !controller.pending[index].private &&
				(evict < 0 || controller.pending[index].queuedAt.Before(controller.pending[evict].queuedAt)) {
				evict = index
			}
		}
		if evict < 0 && !pending.private {
			controller.counters.dropped++
			controller.logDebug("CHAT_REPLY_DROPPED", "reason", "pending_queue_reserved_for_private",
				"channel", chatRouteName(pending.private, pending.channel))
			return
		}
		if evict < 0 {
			for index := range controller.pending {
				if evict < 0 || controller.pending[index].queuedAt.Before(controller.pending[evict].queuedAt) {
					evict = index
				}
			}
		}
		controller.removePending(evict)
		controller.counters.dropped++
		controller.logDebug("CHAT_REPLY_DROPPED", "reason", "pending_queue_full")
	}
	controller.pending = append(controller.pending, pending)
	controller.logQueued(pending, now)
}

func (controller *ChatController) logQueued(pending pendingChatReply, now time.Time) {
	controller.counters.queued++
	controller.logDebug("CHAT_REPLY_QUEUED",
		"channel", chatRouteName(pending.private, pending.channel), "intent", pending.intent,
		"delay_ms", pending.readyAt.Sub(now).Milliseconds(), "pending", len(controller.pending))
}

func (controller *ChatController) removePending(index int) {
	if index < 0 || index >= len(controller.pending) {
		return
	}
	copy(controller.pending[index:], controller.pending[index+1:])
	last := len(controller.pending) - 1
	controller.pending[last] = pendingChatReply{}
	controller.pending = controller.pending[:last]
}

func (controller *ChatController) pendingFor(key chatThreadKey) bool {
	for index := range controller.pending {
		if controller.pending[index].key == key {
			return true
		}
	}
	return false
}

func (controller *ChatController) prune(now time.Time) {
	for index := len(controller.pending) - 1; index >= 0; index-- {
		if now.Before(controller.pending[index].expiresAt) {
			continue
		}
		pending := controller.pending[index]
		controller.removePending(index)
		controller.counters.dropped++
		controller.logReject(now, "CHAT_REPLY_DROPPED", "reason", "expired",
			"channel", chatRouteName(pending.private, pending.channel))
	}
	if !controller.lastPrune.IsZero() && now.Sub(controller.lastPrune) < time.Minute {
		return
	}
	controller.lastPrune = now
	for key, thread := range controller.threads {
		if !controller.pendingFor(key) && now.Sub(thread.lastSeen) >= chatThreadTTL {
			delete(controller.threads, key)
		}
	}
}

func (controller *ChatController) cooldownReady(pending pendingChatReply, now time.Time) bool {
	var next time.Time
	if pending.private {
		next = controller.nextPrivate
	} else {
		switch pending.channel {
		case gschat.ChannelNearby:
			next = controller.nextNearby
		case gschat.ChannelWorld:
			next = controller.nextWorld
		case gschat.ChannelTong:
			next = controller.nextTong
		case gschat.ChannelKin:
			next = controller.nextKin
		}
	}
	return !now.Before(next)
}

func (controller *ChatController) setCooldown(pending pendingChatReply, now time.Time) {
	if pending.private {
		controller.nextPrivate = now.Add(3 * time.Second)
		return
	}
	switch pending.channel {
	case gschat.ChannelNearby:
		controller.nextNearby = now.Add(3 * time.Second)
	case gschat.ChannelWorld:
		controller.nextWorld = now.Add(62 * time.Second)
	case gschat.ChannelTong:
		controller.nextTong = now.Add(12 * time.Second)
	case gschat.ChannelKin:
		controller.nextKin = now.Add(12 * time.Second)
	}
}

func (controller *ChatController) replyDelay(private, direct bool) time.Duration {
	minimum, spread := 900*time.Millisecond, 2200*time.Millisecond
	if private || direct {
		minimum, spread = 700*time.Millisecond, 1400*time.Millisecond
	}
	return minimum + time.Duration(controller.random.Int63n(int64(spread)))
}

func (controller *ChatController) rejectPacket(err error, now time.Time) {
	controller.counters.rxRejected++
	reason := gschat.RejectReason(err)
	var parseErr *gschat.ParseError
	if errors.As(err, &parseErr) {
		controller.logReject(now, "CHAT_RX_REJECTED", "reason", reason,
			"bytes", parseErr.Bytes, "command", parseErr.Command, "channel", parseErr.Channel)
		return
	}
	controller.logReject(now, "CHAT_RX_REJECTED", "reason", reason)
}

func (controller *ChatController) drop(now time.Time, reason string, message gschat.Message, fingerprint uint64) {
	controller.counters.dropped++
	controller.logReject(now, "CHAT_REPLY_DROPPED", "reason", reason,
		"channel", chatRouteName(message.Command == gschat.CommandPrivate, message.Channel),
		"intent_fingerprint", fmt.Sprintf("%016x", fingerprint))
}

func (controller *ChatController) logReject(now time.Time, event string, keyValues ...any) {
	if !controller.lastReject.IsZero() && now.Sub(controller.lastReject) < chatRejectLogInterval {
		return
	}
	controller.lastReject = now
	// Cùng lý do như CHAT_RX_ACCEPTED: đây là nửa còn lại của câu trả lời "gói
	// tới rồi thì chốt nào gạch nó" (CHAT_RX_REJECTED khi gói không phân tích
	// nổi, CHAT_REPLY_DROPPED kèm reason khi gói hợp lệ nhưng bị lọc). Đã có
	// chốt nhịp chatRejectLogInterval ở ngay trên nên mức summary không thành
	// nguồn ngập log: mỗi controller chỉ ghi một dòng mỗi khoảng.
	controller.logEvent(event, keyValues...)
}

func (controller *ChatController) emitStats(now time.Time) {
	if controller.lastStats.IsZero() {
		controller.lastStats = now
		return
	}
	if now.Sub(controller.lastStats) < time.Minute {
		return
	}
	controller.lastStats = now
	if controller.counters == (chatCounters{}) && len(controller.pending) == 0 {
		return
	}
	controller.logDebug("CHAT_STATS",
		"rx_accepted", controller.counters.rxAccepted, "rx_rejected", controller.counters.rxRejected,
		"queued", controller.counters.queued, "sent", controller.counters.sent,
		"dropped", controller.counters.dropped, "evicted", controller.counters.evicted,
		"threads", len(controller.threads), "pending", len(controller.pending),
		"persona", controller.persona.String())
	controller.counters = chatCounters{}
}

func (controller *ChatController) logDebug(event string, keyValues ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Debug(event, keyValues...)
	}
}

func (controller *ChatController) logEvent(event string, keyValues ...any) {
	if controller != nil && controller.log != nil {
		controller.log.Event(event, keyValues...)
	}
}

func chatGroupIntentEligible(intent gschat.Intent) bool {
	switch intent {
	case gschat.IntentGreeting, gschat.IntentIdentity, gschat.IntentLocation,
		gschat.IntentActivity, gschat.IntentLevel, gschat.IntentFaction,
		gschat.IntentTeam, gschat.IntentHelp, gschat.IntentPK,
		gschat.IntentTrade, gschat.IntentGameKnowledge, gschat.IntentUnknownQuestion:
		return true
	default:
		return false
	}
}

func chatGenericFollowup(text string) bool {
	folded := gschat.Normalize(text)
	return folded == "sao" || folded == "sao vay" || folded == "tai sao" ||
		folded == "the a" || folded == "vay a" || folded == "roi sao" ||
		folded == "con gi nua" || folded == "the nao"
}

func chatAcknowledgement(text string) bool {
	switch gschat.Normalize(text) {
	case "ok", "oke", "okay", "uh", "u", "ừ", "duoc", "biet roi", "hieu roi", "ro roi":
		return true
	default:
		return false
	}
}

func chatSystemSender(sender string) bool {
	switch sender {
	case "system", "he thong", "thong bao", "gm", "server":
		return true
	default:
		return false
	}
}

func chatRouteName(private bool, channel gschat.Channel) string {
	if private {
		return "private"
	}
	return channel.String()
}

func chatHash(value string) string {
	return fmt.Sprintf("%016x", gschat.Fingerprint(value))
}

func chatExactRoleKey(role string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(role))), " ")
}

func chatExactMentionText(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(char rune) bool {
		return !unicode.IsLetter(char) && !unicode.IsDigit(char)
	})
	return strings.Join(words, " ")
}

func chatPeerKey(sender string) string {
	// Channel chat in the legacy GS does not bind SourcePlayerID to the client
	// connection. Keep the exact sender as conversation identity; the numeric ID
	// remains protocol/debug evidence and must not merge or split context.
	sender = strings.TrimSpace(sender)
	if sender == "" {
		return ""
	}
	return "name:" + sender
}

func (b *Bot) chatSnapshot(now time.Time) gschat.Snapshot {
	if b == nil {
		return gschat.Snapshot{}
	}
	header := b.world.SnapshotHeader()
	character := b.character.State()
	snapshot := gschat.Snapshot{
		Role:       b.role,
		MapName:    header.MapName,
		MapID:      header.MapTemplateID,
		Level:      character.Level,
		LevelKnown: character.HasLevel,
		TeamKnown:  b.team != nil && b.team.SnapshotKnown(),
		InTeam:     b.team != nil && b.team.InTeam(),
		Moving:     b.mover != nil && b.mover.Moving(),
		LifeKnown:  character.HasLife,
		Alive:      character.CurrentLife > 0,
		Reviving:   character.Reviving,
	}
	snapshot.Activity, snapshot.ActivityKnown = b.chatActivity(now)
	if faction, ok := gsfaction.Get(character.Faction); ok {
		snapshot.FactionName = faction.Name
		snapshot.FactionKnown = true
	} else if character.HasCurPlayer {
		snapshot.FactionKnown = true
	}
	return snapshot
}

func (b *Bot) chatActivity(now time.Time) (string, bool) {
	if b == nil || !b.loginReady {
		return "", false
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() {
			switch state.Owner {
			case ContextPrestige:
				return "xử lý danh vọng và trang bị", true
			case ContextForge:
				return "xử lý cường hóa trang bị", true
			case ContextBuyback:
				return "xử lý phần hoạt động bù", true
			case ContextEvent:
				return "tham gia hoạt động", true
			}
		}
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return "tập trung tự vệ và PK", true
	}
	if b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.Gate != gsactivity.GateNormal && state.Activity != gsactivity.ActivityNone {
			return chatActivityName(state.Activity), true
		}
	}
	if b.phase6EngagedClaimed || b.phase6FollowerCombatActive(now) || b.phase6CombatAttemptPending() {
		return "giao tranh", true
	}
	if b.scheduler != nil {
		leases := b.scheduler.Leases()
		if activity := chatTaskActivity(firstHeldTaskOwner(
			leases.ActionLease, leases.MovementLease, leases.ItemLease, leases.DialogLease)); activity != "" {
			return activity, true
		}
	}
	if b.mover != nil && b.mover.Moving() {
		return "di chuyển", true
	}
	return "chờ việc tiếp theo", true
}

func chatActivityName(activity gsactivity.ActivityID) string {
	switch activity {
	case gsactivity.ActivityWorldBoss, gsactivity.ActivityWorldBoss55,
		gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95:
		return "tham gia đánh Boss Thế Giới"
	case gsactivity.ActivityTongKim:
		return "tham gia Tống Kim"
	case gsactivity.ActivityQin:
		return "tham gia Tần Lăng"
	case gsactivity.ActivityBachHoDuong:
		return "tham gia Bạch Hổ Đường"
	case gsactivity.ActivityTerritory:
		return "tham gia Tranh Đoạt Lãnh Thổ"
	case gsactivity.ActivitySiege:
		return "tham gia Công Thành"
	default:
		return "tham gia hoạt động"
	}
}

func chatTaskActivity(owner TaskID) string {
	switch owner {
	case TaskIDSelfDefense:
		return "tập trung tự vệ và PK"
	case TaskIDFutureTrainCreateTeam, TaskIDFutureTrainMoveRoute,
		TaskIDFutureTrainClearMonsters, TaskIDFutureTrainRepeat:
		return "train và đánh quái"
	case TaskIDFutureCombatPrepare, TaskIDFutureCombatTargetSelect, TaskIDFutureCombatApproach,
		TaskIDFutureCombatRotation, TaskIDFutureCombatCast, TaskIDFuturePartyCombat,
		TaskIDFutureFollowCombatArbitration:
		return "giao tranh"
	case TaskIDReturnHome, TaskIDMove, TaskIDFormation, TaskIDFollowLeader, TaskIDUseQianKunTalisman:
		return "di chuyển"
	case TaskIDOnboardGrantItems, TaskIDOnboardInitializeCharacter, TaskIDOnboardHorse, TaskIDAutoEquip,
		TaskIDEnsureMounted:
		return "chuẩn bị nhân vật"
	case TaskIDClanCreateTeam, TaskIDClanJoinCreateTeam, TaskIDClanCreate, TaskIDClanReleaseCreateTeam,
		TaskIDClanInviteMembers, TaskIDClanAppointOfficers, TaskIDClanFriendship:
		return "lo việc gia tộc"
	case TaskIDGuildCreateTeam, TaskIDGuildJoinCreateTeam, TaskIDGuildCreate,
		TaskIDGuildReleaseCreateTeam, TaskIDGuildAppointOfficers:
		return "lo việc bang hội"
	case TaskIDRepairEquipment, TaskIDClaimDailyEnergy, TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe,
		TaskIDCraftCurrentEquipment, TaskIDCraftFutureEquipment, TaskIDEquipNewEquipment,
		TaskIDTransferEnhancement, TaskIDEnhanceEquipment, TaskIDConvertCrystals, TaskIDCraftShell:
		return "xử lý trang bị và vật phẩm"
	case TaskIDTradeShell:
		return "giao dịch"
	default:
		return ""
	}
}

func chatFleetRegister(instance, role string) {
	if instance == "" || role == "" {
		return
	}
	processChatFleet.mu.Lock()
	processChatFleet.instances[instance] = role
	processChatFleet.roles[role]++
	processChatFleet.mu.Unlock()
}

func chatFleetUnregister(instance, role string, now time.Time) {
	if instance == "" || role == "" {
		return
	}
	processChatFleet.mu.Lock()
	delete(processChatFleet.instances, instance)
	if processChatFleet.roles[role] <= 1 {
		delete(processChatFleet.roles, role)
	} else {
		processChatFleet.roles[role]--
	}
	chatFleetPruneLocked(now)
	processChatFleet.mu.Unlock()
}

func chatFleetKnownRole(exactRole string) bool {
	if exactRole == "" {
		return false
	}
	if catalog := processChatCatalog.Load(); catalog != nil {
		_, known := catalog.exactOwners[exactRole]
		return known
	}
	processChatFleet.mu.Lock()
	known := processChatFleet.roles[exactRole] > 0
	processChatFleet.mu.Unlock()
	return known
}

func chatFleetMentionedRole(text string) (string, int, bool) {
	catalog := chatFleetCatalogSnapshot()
	if catalog == nil {
		return "", -1, false
	}
	explicitTail, explicitMention := chatMentionTail(text)
	if explicitMention {
		if identity, found := catalog.exactMention(explicitTail); found {
			return identity.exact, identity.owner, true
		}
		if identity, found := catalog.aliasMention(gschat.Normalize(explicitTail), true); found {
			return identity.exact, identity.owner, true
		}
		return "", -1, true
	}
	if identity, found := catalog.exactDirectMention(text); found {
		return identity.exact, identity.owner, false
	}
	if identity, found := catalog.aliasDirectMention(text); found {
		return identity.exact, identity.owner, false
	}
	// A non-@ alias that maps to multiple roles is not an authoritative target.
	// Treat it as ordinary conversation so entity knowledge can still resolve it.
	return "", -1, false
}

func chatFleetCatalogSnapshot() *chatFleetCatalog {
	if catalog := processChatCatalog.Load(); catalog != nil {
		return catalog
	}
	processChatFleet.mu.Lock()
	if len(processChatFleet.roles) == 0 {
		processChatFleet.mu.Unlock()
		return nil
	}
	owners := make(map[string]int, len(processChatFleet.roles))
	for role := range processChatFleet.roles {
		owners[role] = processChatFleet.shardIndex
	}
	shardIndex, shardCount := processChatFleet.shardIndex, processChatFleet.shardCount
	processChatFleet.mu.Unlock()
	return buildChatFleetCatalog(shardIndex, shardCount, owners)
}

func chatMentionTail(text string) (string, bool) {
	marker := strings.IndexRune(text, '@')
	if marker < 0 {
		return "", false
	}
	return strings.TrimSpace(text[marker+1:]), true
}

func (catalog *chatFleetCatalog) exactMention(tail string) (chatRoleIdentity, bool) {
	if catalog == nil || catalog.maxExactBytes <= 0 {
		return chatRoleIdentity{}, false
	}
	tail = chatExactRoleKey(tail)
	if tail == "" {
		return chatRoleIdentity{}, false
	}
	best := chatRoleIdentity{}
	bestBytes := 0
	consider := func(end int) {
		candidate := strings.TrimSpace(tail[:end])
		if len(candidate) <= bestBytes {
			return
		}
		if owner, found := catalog.exactOwners[candidate]; found {
			best = chatRoleIdentity{exact: candidate, owner: owner}
			bestBytes = len(candidate)
		}
	}
	for index, char := range tail {
		if index > catalog.maxExactBytes {
			break
		}
		if index > 0 && chatMentionBoundary(char) {
			consider(index)
		}
	}
	if len(tail) <= catalog.maxExactBytes {
		consider(len(tail))
	}
	return best, bestBytes != 0
}

func (catalog *chatFleetCatalog) aliasMention(normalized string, prefixOnly bool) (chatRoleIdentity, bool) {
	if catalog == nil || normalized == "" || catalog.maxAliasTokens <= 0 {
		return chatRoleIdentity{}, false
	}
	words := strings.Fields(normalized)
	maxTokens := min(catalog.maxAliasTokens, len(words))
	best := chatRoleIdentity{}
	bestAliasBytes := 0
	for width := 1; width <= maxTokens; width++ {
		lastStart := len(words) - width
		if prefixOnly {
			lastStart = 0
		}
		for start := 0; start <= lastStart; start++ {
			alias := strings.Join(words[start:start+width], " ")
			if !prefixOnly && len(alias) < 3 {
				continue
			}
			if len(alias) <= bestAliasBytes {
				continue
			}
			if identity, found := catalog.uniqueAliases[alias]; found {
				best = identity
				bestAliasBytes = len(alias)
			}
		}
	}
	return best, bestAliasBytes != 0
}

func (catalog *chatFleetCatalog) exactDirectMention(text string) (chatRoleIdentity, bool) {
	tokenized := chatExactMentionText(text)
	if catalog == nil || tokenized == "" || catalog.maxExactTokens <= 0 {
		return chatRoleIdentity{}, false
	}
	words := strings.Fields(tokenized)
	maxTokens := min(catalog.maxExactTokens, len(words))
	best := chatRoleIdentity{}
	bestBytes := 0
	for width := 1; width <= maxTokens; width++ {
		for start := 0; start+width <= len(words); start++ {
			candidate := strings.Join(words[start:start+width], " ")
			if len(candidate) < 3 || len(candidate) <= bestBytes {
				continue
			}
			if owner, found := catalog.exactOwners[candidate]; found &&
				chatBareRoleAddressed(text, candidate) {
				best = chatRoleIdentity{exact: candidate, owner: owner}
				bestBytes = len(candidate)
			}
		}
	}
	return best, bestBytes != 0
}

func (catalog *chatFleetCatalog) aliasDirectMention(text string) (chatRoleIdentity, bool) {
	if catalog == nil || catalog.maxAliasTokens <= 0 {
		return chatRoleIdentity{}, false
	}
	normalized := gschat.Normalize(text)
	words := strings.Fields(normalized)
	maxTokens := min(catalog.maxAliasTokens, len(words))
	best := chatRoleIdentity{}
	bestAliasBytes := 0
	for width := 1; width <= maxTokens; width++ {
		for start := 0; start+width <= len(words); start++ {
			alias := strings.Join(words[start:start+width], " ")
			if len(alias) < 3 || len(alias) <= bestAliasBytes {
				continue
			}
			identity, found := catalog.uniqueAliases[alias]
			if !found || !chatBareRoleAddressed(text, alias) {
				continue
			}
			best = identity
			bestAliasBytes = len(alias)
		}
	}
	return best, bestAliasBytes != 0
}

func chatBareRoleAddressed(text, role string) bool {
	normalizedText := gschat.Normalize(text)
	normalizedRole := gschat.Normalize(role)
	if normalizedText == "" || normalizedRole == "" {
		return false
	}
	if chatExplicitBareRoleAddress(normalizedText, normalizedRole, text) {
		return true
	}
	if gschat.KnowledgeEntityQuestion(text, role) {
		return false
	}
	return strings.HasPrefix(normalizedText, normalizedRole+" ")
}

func chatExplicitBareRoleAddress(normalizedText, normalizedRole, rawText string) bool {
	if normalizedText == normalizedRole {
		return true
	}
	for _, phrase := range []string{
		normalizedRole + " oi",
		"oi " + normalizedRole,
		"alo " + normalizedRole,
		"e " + normalizedRole,
		"nay " + normalizedRole,
		normalizedRole + " nay",
	} {
		if normalizedText == phrase || strings.HasPrefix(normalizedText, phrase+" ") {
			return true
		}
	}
	for index, char := range rawText {
		if (unicode.IsPunct(char) || unicode.IsSymbol(char)) &&
			gschat.Normalize(rawText[:index]) == normalizedRole {
			return true
		}
	}
	return false
}

func chatMentionBoundary(char rune) bool {
	return unicode.IsSpace(char) || unicode.IsPunct(char) || unicode.IsSymbol(char)
}

func chatFleetClaim(instance, role string, channel gschat.Channel, sender string,
	direct bool, now time.Time) bool {
	ownerKey := gschat.Fingerprint(channel.String(), sender)
	// Process-local direct owners are not visible to other shards. Enforcing the
	// deterministic shard first for every unaddressed message prevents both the
	// old direct-owner shard and the hash-selected shard from replying.
	if !direct && !chatFleetShardOwns(ownerKey) {
		return false
	}
	processChatFleet.mu.Lock()
	defer processChatFleet.mu.Unlock()
	chatFleetPruneLocked(now)
	if direct {
		if owner, ok := processChatFleet.owners[ownerKey]; ok && now.Before(owner.expires) {
			if ownerRole, live := processChatFleet.instances[owner.instance]; live && ownerRole == role {
				if owner.instance == instance {
					owner.expires = now.Add(chatFleetOwnerTTL)
					processChatFleet.owners[ownerKey] = owner
					return true
				}
				return false
			}
		}
		processChatFleet.owners[ownerKey] = chatFleetOwner{instance: instance, expires: now.Add(chatFleetOwnerTTL)}
		chatFleetBoundOwnersLocked()
		return true
	}
	if owner, ok := processChatFleet.owners[ownerKey]; ok && now.Before(owner.expires) {
		if _, live := processChatFleet.instances[owner.instance]; live {
			if owner.instance == instance {
				owner.expires = now.Add(chatFleetOwnerTTL)
				processChatFleet.owners[ownerKey] = owner
				return true
			}
			return false
		}
	}
	processChatFleet.owners[ownerKey] = chatFleetOwner{instance: instance, expires: now.Add(chatFleetOwnerTTL)}
	chatFleetBoundOwnersLocked()
	return true
}

func chatFleetShardOwns(ownerKey uint64) bool {
	if catalog := processChatCatalog.Load(); catalog != nil {
		if len(catalog.activeShards) == 0 {
			return catalog.shardIndex == 0
		}
		selected := catalog.activeShards[int(ownerKey%uint64(len(catalog.activeShards)))]
		return selected == catalog.shardIndex
	}
	processChatFleet.mu.Lock()
	shardIndex, shardCount := processChatFleet.shardIndex, processChatFleet.shardCount
	processChatFleet.mu.Unlock()
	if shardCount < 1 {
		return shardIndex == 0
	}
	return int(ownerKey%uint64(shardCount)) == shardIndex
}

func chatFleetShardIndex() int {
	if catalog := processChatCatalog.Load(); catalog != nil {
		return catalog.shardIndex
	}
	processChatFleet.mu.Lock()
	index := processChatFleet.shardIndex
	processChatFleet.mu.Unlock()
	return index
}

func chatFleetPruneLocked(now time.Time) {
	if !processChatFleet.lastPrune.IsZero() && now.Sub(processChatFleet.lastPrune) < 30*time.Second &&
		len(processChatFleet.owners) <= chatFleetOwnerLimit {
		return
	}
	processChatFleet.lastPrune = now
	for key, owner := range processChatFleet.owners {
		if !now.Before(owner.expires) {
			delete(processChatFleet.owners, key)
		}
	}
}

func chatFleetBoundOwnersLocked() {
	for len(processChatFleet.owners) > chatFleetOwnerLimit {
		var oldestKey uint64
		var oldest time.Time
		first := true
		for key, owner := range processChatFleet.owners {
			if first || owner.expires.Before(oldest) {
				oldestKey, oldest, first = key, owner.expires, false
			}
		}
		delete(processChatFleet.owners, oldestKey)
	}
}

package main

import (
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gscapture"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfriend"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gstrade"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// Id các protocol phiên phải tự trả lời để giữ kết nối. Những cái này không
// thuộc về hành vi game nên xử lý ngay tại đây thay vì đẩy cho botbehavior.
const (
	protocolNotifyPlayerExchange uint8 = 66  // s2c_notifyplayerexchange -> đổi GameServer trực tiếp
	protocolSyncPlayerEnd        uint8 = 67  // s2c_syncplayerend -> gửi sync ack
	protocolLockCode             uint8 = 88  // s2c_lockcode      -> phản hồi chống bot
	protocolPing                 uint8 = 130 // s2c_ping          -> giữ kết nối
	protocolPlayerLoginEnd       uint8 = 165 // s2c_playerloginend
	protocolAskGameCode          uint8 = 219 // s2c_askgamecode   -> phản hồi chống bot
	protocolSyncCurPlayer        uint8 = 68  // s2c_synccurplayer -> lấy playerID

	replyLockCode uint8 = 79  // c2s_lockcode
	replyPing     uint8 = 108 // c2s_ping
	replyGameCode uint8 = 183 // c2s_retgamecode
)

const playerExchangePacketSize = 23

const minBrainInterval = 150 * time.Millisecond

const licenseSessionDisconnectSpread = 10 * time.Second

const (
	// sessionReadWakeInterval là nhịp bot TỰ THỨC DẬY khi server im lặng.
	//
	// Bản cũ 2s: trong vùng vắng (không gói nào tới) não bot chỉ chạy mỗi 2
	// giây — đúng quãng "1-2s mới nhận diện ra kẻ địch" mà người vận hành đo
	// được, trong khi client JX1 quét target mỗi 10ms (knpcai.cpp:340,
	// m_nNextAITime = nCurTime + 10). 500ms là nhịp quyết định của mọi poller
	// trong bot (taskPollInterval), nên đây là nhịp não tự nhiên thấp nhất mà
	// không phá mô hình poll: 300 bot ~ 600 nhịp/giây, thi hành Tick rỗng rẻ
	// hơn nhiều so với quãng đứng im 2s mỗi lần mất gói.
	sessionReadWakeInterval = 500 * time.Millisecond
	securityFrameStallLimit = 8 * time.Second
	writeDeadlineWindow     = 3 * time.Second
	writeDeadlineMinimum    = 2 * time.Second
	sendThrottleLogInterval = 30 * time.Second
)

type reconnectClass uint8

const (
	reconnectNone reconnectClass = iota
	reconnectNetwork
	reconnectTimeout
	reconnectProtocol
	reconnectRecovery
	reconnectLicense
	reconnectOther
)

// gameServerExchange là tín hiệu điều khiển transport, không phải lỗi phiên.
// Server gửi GUID mới cùng cổng GS đích; client phải nối thẳng sang GS đó thay
// vì chờ socket cũ bị đóng rồi đăng nhập lại từ Bishop.
type gameServerExchange struct {
	GUID         [16]byte
	AdvertisedIP net.IP
	Port         uint16
}

func (exchange *gameServerExchange) Error() string {
	return "GAME_SERVER_EXCHANGE"
}

func parseGameServerExchange(payload []byte) (*gameServerExchange, error) {
	if len(payload) != playerExchangePacketSize {
		return nil, fmt.Errorf("GAME_SERVER_EXCHANGE_LENGTH_INVALID: got=%d want=%d", len(payload), playerExchangePacketSize)
	}
	if payload[0] != protocolNotifyPlayerExchange {
		return nil, fmt.Errorf("GAME_SERVER_EXCHANGE_PROTOCOL_INVALID: got=%d", payload[0])
	}
	exchange := &gameServerExchange{
		AdvertisedIP: net.IPv4(payload[17], payload[18], payload[19], payload[20]),
		Port:         binary.LittleEndian.Uint16(payload[21:23]),
	}
	copy(exchange.GUID[:], payload[1:17])
	return exchange, nil
}

// secureSender bọc luồng đã mã hoá thành interface gửi gói cho botbehavior,
// đồng thời khoá ghi để nhiều goroutine không xen kẽ gói vào nhau.
type secureSender struct {
	mu           sync.Mutex
	stream       *securityStream
	conn         net.Conn
	limiter      *botbehavior.PacketLimiter
	gsLimiter    *botbehavior.PacketLimiter
	gsCombat     *gsCombatCostBudget
	combatOwner  [16]byte
	metrics      *gsNetworkMetrics
	sentPackets  atomic.Uint64
	failed       atomic.Bool
	writeUntil   time.Time
	capture      *gscapture.Recorder
	captureErr   func(error)
	throttled    func(uint8, string)
	licenseCheck func() error
}

func (s *secureSender) allowsLicensedAction() error {
	if s.licenseCheck != nil {
		return s.licenseCheck()
	}
	return runtimeLicenseAllowed()
}

// Send gửi một gói đã dựng sẵn ra GameServer.
func (s *secureSender) Send(packet []byte) error {
	if len(packet) == 0 {
		if s.metrics != nil {
			s.metrics.sendRejected.Add(1)
		}
		return errors.New("cannot send an empty packet")
	}
	if s.failed.Load() {
		if s.metrics != nil {
			s.metrics.sendRejected.Add(1)
		}
		return errSecurityStreamClosed
	}
	if !licenseTransportReply(packet[0]) {
		if err := s.allowsLicensedAction(); err != nil {
			if s.metrics != nil {
				s.metrics.sendRejected.Add(1)
			}
			return err
		}
	}
	now := time.Now()
	lane := botbehavior.OutboundProtocolLane(packet[0])
	if !packetLimiterExempt(packet[0]) {
		if !s.limiter.AllowPacket(packet, now) {
			if s.metrics != nil {
				s.metrics.packetThrottled(lane, false)
			}
			if s.throttled != nil {
				s.throttled(packet[0], "session_packet_limit")
			}
			return botbehavior.ErrSendThrottled
		}
		if !s.gsLimiter.AllowPacket(packet, now) {
			if s.metrics != nil {
				s.metrics.packetThrottled(lane, true)
			}
			if s.throttled != nil {
				s.throttled(packet[0], "gs_packet_limit")
			}
			return botbehavior.ErrSendThrottled
		}
		// Combat admission commits a per-skill retry time. Run it only after both
		// packet ceilings accept, otherwise a cast that never reached the socket
		// can park its own rotation.
		if packet[0] == gscombat.ProtocolCastC2S && s.gsCombat != nil {
			profile, err := s.gsCombat.allow(s.combatOwner, packet, now)
			if err != nil {
				if throttle, matched := botbehavior.AsCombatCostThrottle(err); matched {
					if s.metrics != nil {
						s.metrics.combatCostResult(throttle.WorkUnits, throttle.ScheduleUnits, false)
					}
					if s.throttled != nil {
						s.throttled(packet[0], "gs_combat_cost")
					}
				} else if s.metrics != nil {
					s.metrics.sendRejected.Add(1)
				}
				return err
			}
			if s.metrics != nil {
				s.metrics.combatCostResult(profile.WorkUnits, profile.ScheduleUnits, true)
			}
		}
		if s.metrics != nil {
			s.metrics.packetAllowed(lane)
		}
	} else if s.metrics != nil {
		s.metrics.exemptPackets.Add(1)
	}
	s.mu.Lock()
	if s.failed.Load() {
		s.mu.Unlock()
		if s.metrics != nil {
			s.metrics.sendRejected.Add(1)
		}
		return errSecurityStreamClosed
	}
	if !licenseTransportReply(packet[0]) {
		if err := s.allowsLicensedAction(); err != nil {
			s.mu.Unlock()
			if s.metrics != nil {
				s.metrics.sendRejected.Add(1)
			}
			return err
		}
	}
	var err error
	if s.writeUntil.Sub(now) < writeDeadlineMinimum {
		s.writeUntil = now.Add(writeDeadlineWindow)
		err = s.conn.SetWriteDeadline(s.writeUntil)
	}
	if err == nil {
		err = s.stream.send(packet)
	}
	if err == nil {
		s.sentPackets.Add(1)
		if s.metrics != nil {
			s.metrics.sent(len(packet))
		}
	} else {
		// A failed framed write has uncertain delivery. Fence the stream and
		// force a reconnect so the bot first rebuilds authoritative GS state
		// instead of retrying another action on a damaged cipher stream.
		s.failed.Store(true)
		if s.metrics != nil {
			s.metrics.sendFailures.Add(1)
		}
		_ = s.conn.Close()
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.capture != nil {
		if err := s.capture.Record(gscapture.DirectionC2S, packet, now); err != nil && s.captureErr != nil {
			s.captureErr(err)
		}
	}
	return nil
}

func licenseTransportReply(protocol uint8) bool {
	switch protocol {
	case replyLockCode, replyPing, replyGameCode:
		return true
	default:
		return false
	}
}

func packetLimiterExempt(protocol uint8) bool {
	switch protocol {
	case replyLockCode, replyPing, replyGameCode, protocolSyncPlayerEnd:
		return true
	default:
		return false
	}
}

func (s *secureSender) SentPackets() uint64 {
	return s.sentPackets.Load()
}

func (s *secureSender) PacketBudgetEnabled() bool {
	return s != nil && (s.limiter != nil || s.gsLimiter != nil || s.gsCombat != nil)
}

// gameSession là một phiên đã vào game: đọc luồng packet, tự trả lời các gói
// giữ kết nối và đẩy phần còn lại cho hành vi bot.
type gameSession struct {
	account     string
	role        string
	conn        net.Conn
	stream      *securityStream
	table       *gsprotocol.Table
	packets     *gsprotocol.Stream
	sender      *secureSender
	bot         *botbehavior.Bot
	log         *botlog.Logger
	started     time.Time
	gsEndpoint  string
	metrics     *gsNetworkMetrics
	accountHash [16]byte
	playerID    uint32
	onLoggedIn  func()

	syncAckSent         bool
	syncAckSentAt       time.Time
	loginCompletedAt    time.Time
	lastUnknownLog      time.Time
	capture             *gscapture.Recorder
	lastCaptureError    atomic.Int64
	lastThrottleLog     atomic.Int64
	finished            atomic.Bool
	lastLifeState       botbehavior.CharacterLifeState
	sawReviving         bool
	initialReadWake     time.Duration
	packetBatch         []gsprotocol.Packet
	unknownBatch        []gsprotocol.UnknownProtocol
	protocolAnomalies   []time.Time
	lastProtocolDesyncs int
	licenseDrainUntil   time.Time
	licenseCheck        func() error
	gameCodeReplies     [3]atomic.Uint64
	gameCodeFailures    atomic.Uint64
}

// newGameSession dựng một phiên trên kết nối GameServer đã bắt tay xong.
//
// roleCreated phải là true CHỈ KHI phiên này vừa tạo nhân vật. Nó bật phần khởi
// tạo nhân vật (nhập môn, chốt hệ phái, nhận và mặc đồ hỗ trợ) — cả ba đều
// không quay lại được nên tuyệt đối không chạy ở lần đăng nhập sau.
func newGameSession(account, role string, conn net.Conn, stream *securityStream,
	table *gsprotocol.Table, router botbehavior.Router, granter botbehavior.ItemGranter,
	config botbehavior.Config, log *botlog.Logger, roleCreated bool,
	organization botbehavior.OrganizationHooks, onLoggedIn func(), licenseCheck func() error) *gameSession {
	if conn != nil && conn.RemoteAddr() != nil && config.AuthoritativeClockEnabled() {
		config.ServerClockScope = strings.ToLower(conn.RemoteAddr().Network() + ":" + conn.RemoteAddr().String() +
			"|" + config.AuthoritativeClockTimezone())
	}

	// Danh tính bền của nhân vật, băm một chiều để log không mang tên tài
	// khoản. Giá trị chỉ phụ thuộc tài khoản + tên nhân vật, nên nó GIỮ NGUYÊN
	// qua mọi lần chuyển GameServer — khác bot_id, vốn là mới ở mỗi kết nối.
	characterHash := md5Sum(strings.ToLower(account) + "|" + strings.ToLower(role))
	log.SetCharacterID(hexString(characterHash[:6]))
	// [FIX_LOG_ROLE_NAME 2026-09-09] Tên role đi kèm hash, mặc định bật và
	// có thể tắt bằng BOT_LOG_ROLE_NAMES=false. Account/credential luôn che.
	log.SetRoleName(role)

	capture := gscapture.New(log.BotID())
	if capture != nil {
		log.SetStateObserver(capture.ObserveState)
	}
	var endpoint string
	var budget *gsPacketBudget
	if conn != nil && conn.RemoteAddr() != nil {
		endpoint = strings.ToLower(conn.RemoteAddr().Network() + ":" + conn.RemoteAddr().String())
		config.SkillAllocationScope = endpoint
		budget = runtimeGSPacketBudgets.For(conn.RemoteAddr())
	}
	accountHash := md5Sum(strings.ToLower(account))
	sender := &secureSender{
		stream: stream, conn: conn, limiter: runtimePacketLimiter, capture: capture,
		licenseCheck: licenseCheck, combatOwner: accountHash,
	}
	if budget != nil {
		sender.gsLimiter = budget.limiter
		sender.gsCombat = budget.combat
		sender.metrics = budget.metrics
	}
	// Mỗi tài khoản một seed riêng để đàn bot không đồng pha: nếu tất cả cùng
	// chọn đích và cùng đổi region một lúc thì tải dồn vào GameServer theo đợt.
	seed := int64(binary.LittleEndian.Uint32(accountHash[:4]))
	session := &gameSession{
		account: account,
		role:    role,
		conn:    conn,
		stream:  stream,
		table:   table,
		packets: gsprotocol.NewStream(table),
		sender:  sender,
		capture: capture,
		bot: botbehavior.NewWithOperations(config, log, sender, router, granter, runtimeAdminQueue,
			runtimeItemLimiter, runtimeCraftCatalog,
			role, seed, roleCreated,
			organization),
		log:               log,
		started:           time.Now(),
		gsEndpoint:        endpoint,
		metrics:           sender.metrics,
		accountHash:       accountHash,
		licenseCheck:      licenseCheck,
		onLoggedIn:        onLoggedIn,
		initialReadWake:   initialSessionReadWake(accountHash),
		packetBatch:       make([]gsprotocol.Packet, 0, 8),
		unknownBatch:      make([]gsprotocol.UnknownProtocol, 0, 2),
		protocolAnomalies: make([]time.Time, 0, runtimeProtocolAnomalyLimit),
	}
	if session.metrics != nil {
		session.metrics.sessionStarted()
	}
	sender.captureErr = session.reportCaptureError
	sender.throttled = session.reportSendThrottled
	if checkpoint, found := runtimePhase8Checkpoints.Take(role, time.Now()); found {
		if err := session.bot.StagePhase8Checkpoint(checkpoint); err != nil {
			log.Error("PHASE8_CHECKPOINT_STAGE_REJECTED", "error", err)
		} else {
			log.Event("PHASE8_CHECKPOINT_STAGED",
				"forge_phase", checkpoint.Forge.Phase,
				"prestige_phase", checkpoint.Prestige.Phase,
				"buyback_phase", checkpoint.ActivityBuyback.Phase,
				"youlong_phase", checkpoint.Youlong.Phase)
		}
	}
	return session
}

// run chạy vòng lặp đọc cho tới khi mất kết nối hoặc gặp lỗi không phục hồi được.
func (s *gameSession) run() (runErr error) {
	defer func() {
		if s.capture != nil {
			s.reportCaptureError(s.capture.Close())
		}
	}()
	fixed, dynamic := s.table.Counts()
	s.log.ObserveState("LIFECYCLE:LOGIN_SYNC", "LOGIN_SYNC")
	s.log.Event("GS_SESSION_START",
		"gs_endpoint", s.gsEndpoint,
		"protocol_table", s.table.Len(), "fixed", fixed, "dynamic", dynamic,
		"verified_overrides", fmt.Sprint(s.table.VerifiedIDs()))

	defer func() {
		now := time.Now()
		runtimePhase8Checkpoints.Save(s.role, s.bot.Phase8CheckpointSnapshot(now), now)
		// Bàn giao GameServer giữ nguyên nhịp tim. Xem
		// Bot.CloseForGameServerExchange: nhân vật không rời game, và phiên mới
		// cho đúng vai đó đang mở ngay sau đây.
		var exchange *gameServerExchange
		if errors.As(runErr, &exchange) {
			s.bot.CloseForGameServerExchange(now)
			return
		}
		s.bot.Close(now)
	}()

	lastBrain := time.Time{}
	combatWakePending := false
	readWakeAt := time.Now().Add(s.initialReadWake)
	if err := s.conn.SetReadDeadline(readWakeAt); err != nil {
		return fmt.Errorf("set GS read deadline: %w", err)
	}
	for {
		payload, err := s.stream.recv()
		now := time.Now()
		if err != nil {
			if networkError, ok := err.(net.Error); ok && networkError.Timeout() {
				partialFrameAge := s.stream.partialFrameAge(now)
				if s.metrics != nil {
					s.metrics.readWakes.Add(1)
					if partialFrameAge > 0 {
						s.metrics.partialReadWakes.Add(1)
					}
					s.metrics.maybeReport(s.log, now)
				}
				if partialFrameAge >= securityFrameStallLimit {
					return fmt.Errorf("SECURITY_FRAME_STALLED: age=%s", partialFrameAge.Round(time.Millisecond))
				}
				if s.loginCompletedAt.IsZero() {
					if s.syncAckSent && !s.syncAckSentAt.IsZero() {
						if now.Sub(s.syncAckSentAt) >= runtimeGameEnterTimeout {
							return errors.New("GAME_READY_TIMEOUT")
						}
					} else if now.Sub(s.started) >= runtimeGameEnterTimeout {
						return errors.New("GAME_ENTER_TIMEOUT")
					}
				}
				// Hết thời gian chờ đọc là bình thường: server chỉ gửi khi có
				// việc. Dùng nhịp này để chạy các quyết định theo thời gian.
				if partialFrameAge == 0 && (lastBrain.IsZero() ||
					(combatWakePending && now.Sub(lastBrain) >= npcCombatWakeInterval) ||
					(!combatWakePending && now.Sub(lastBrain) >= minBrainInterval)) {
					if err := s.tickBot(now); err != nil {
						return err
					}
					lastBrain = now
					combatWakePending = false
				}
				readWakeAt = s.nextDecisionReadWake(now, lastBrain, false)
				if err := s.conn.SetReadDeadline(readWakeAt); err != nil {
					return fmt.Errorf("refresh GS read deadline: %w", err)
				}
				continue
			}
			return err
		}

		packets, unknowns := s.packets.FeedInto(payload, s.packetBatch, s.unknownBatch)
		s.packetBatch, s.unknownBatch = packets, unknowns
		if s.metrics != nil {
			s.metrics.received(len(payload), len(packets))
		}
		for _, unknown := range unknowns {
			s.reportUnknown(unknown, now)
		}
		if anomalies, tripped := s.observeProtocolAnomalies(now, len(unknowns), s.packets.Desyncs()); tripped {
			s.log.Error("GS_PROTOCOL_FAIL_CLOSED",
				"anomalies", anomalies,
				"threshold", runtimeProtocolAnomalyLimit,
				"window", runtimeProtocolAnomalyWindow,
				"desyncs", s.packets.Desyncs(),
				"seen", s.packets.UnknownSummary(),
				"action", "reconnect")
			return fmt.Errorf("GS_PROTOCOL_FAIL_CLOSED: anomalies=%d threshold=%d window=%s desyncs=%d",
				anomalies, runtimeProtocolAnomalyLimit, runtimeProtocolAnomalyWindow, s.packets.Desyncs())
		}
		if s.metrics != nil {
			s.metrics.maybeReport(s.log, now)
		}
		urgent := false
		combatWake := false
		for _, packet := range packets {
			if err := s.dispatch(packet, now); err != nil {
				return err
			}
			s.observeLifecycleState()
			if s.capture != nil {
				s.reportCaptureError(s.capture.Record(gscapture.DirectionS2C, packet.Payload, now))
			}
			urgent = urgent || urgentBrainPacket(packet)
			combatWake = combatWake || combatWakePacket(packet)
		}
		combatWakePending = combatWakePending || combatWake
		// [FIX_NPC_COMBAT_WAKE 2026-09-12] Đồng bộ NPC cập nhật target sau khi
		// dispatch xong nhưng trước đây phải chờ read-wake; chỉ đánh thức ở
		// nhịp brain kế tiếp để không tạo full Tick cho từng NPC packet.
		normalWake := lastBrain.IsZero() || now.Sub(lastBrain) >= minBrainInterval
		npcWake := combatWake && (lastBrain.IsZero() ||
			now.Sub(lastBrain) >= npcCombatWakeInterval)
		brainWake := urgent || npcWake || (!combatWake && normalWake)
		if brainWake {
			if err := s.tickBot(now); err != nil {
				return err
			}
			lastBrain = now
			combatWakePending = false
		}
		// [FIX_COMBAT_DEADLINE_WAKE 2026-09-09] Packet thường vừa cập nhật
		// radar mà chưa tới nhịp brain phải được thức lại khi đến hạn, kể cả
		// sau đó mạng im lặng. Không biến mọi packet xung quanh thành full Tick.
		nextWake := s.nextDecisionReadWake(time.Now(), lastBrain, !brainWake && lastBrain.Before(now))
		if combatWakePending && !lastBrain.IsZero() {
			combatWakeAt := lastBrain.Add(npcCombatWakeInterval)
			if combatWakeAt.Before(nextWake) {
				nextWake = combatWakeAt
			}
		}
		if !readWakeAt.After(time.Now()) || nextWake.Before(readWakeAt) {
			readWakeAt = nextWake
			if err := s.conn.SetReadDeadline(readWakeAt); err != nil {
				return fmt.Errorf("schedule GS decision deadline: %w", err)
			}
		}
	}
}

func (s *gameSession) nextDecisionReadWake(now, lastBrain time.Time, pendingPacketDecision bool) time.Time {
	combatAt, _ := s.bot.NextCombatDecisionAt(now)
	return nextDecisionReadWake(now, lastBrain, combatAt, pendingPacketDecision)
}

func nextDecisionReadWake(now, lastBrain, combatAt time.Time, pendingPacketDecision bool) time.Time {
	next := now.Add(sessionReadWakeInterval)
	if pendingPacketDecision && !lastBrain.IsZero() {
		if at := lastBrain.Add(minBrainInterval); at.Before(next) {
			next = at
		}
	}
	if !combatAt.IsZero() && combatAt.Before(next) {
		next = combatAt
	}
	// Hạn task bị lease chặn không được làm full Tick chạy 40Hz/role.
	if earliest := lastBrain.Add(minBrainInterval); !lastBrain.IsZero() && next.Before(earliest) {
		next = earliest
	}
	// Hạn cũ chưa chạy được do lease không được tạo vòng recv-timeout nóng.
	if floor := now.Add(25 * time.Millisecond); next.Before(floor) {
		next = floor
	}
	return next
}

// observeProtocolAnomalies counts dropped/misaligned protocol buffers in a
// bounded sliding window. Reaching the limit is checked before dispatch and
// Tick, so the session cannot act on a threshold-crossing partial snapshot.
func (s *gameSession) observeProtocolAnomalies(now time.Time, unknownCount, totalDesyncs int) (int, bool) {
	if s == nil {
		return 0, false
	}
	desyncDelta := totalDesyncs - s.lastProtocolDesyncs
	if desyncDelta < 0 {
		desyncDelta = totalDesyncs
	}
	s.lastProtocolDesyncs = totalDesyncs
	anomalyCount := unknownCount
	if desyncDelta > anomalyCount {
		anomalyCount = desyncDelta
	}
	if anomalyCount <= 0 {
		return len(s.protocolAnomalies), false
	}

	limit := runtimeProtocolAnomalyLimit
	if limit < 1 {
		limit = 1
	}
	window := runtimeProtocolAnomalyWindow
	if window <= 0 {
		window = 30 * time.Second
	}
	cutoff := now.Add(-window)
	kept := 0
	for _, observedAt := range s.protocolAnomalies {
		if observedAt.Before(cutoff) {
			continue
		}
		s.protocolAnomalies[kept] = observedAt
		kept++
	}
	s.protocolAnomalies = s.protocolAnomalies[:kept]
	for i := 0; i < anomalyCount && len(s.protocolAnomalies) < limit; i++ {
		s.protocolAnomalies = append(s.protocolAnomalies, now)
	}
	tripped := len(s.protocolAnomalies) >= limit
	if s.metrics != nil {
		s.metrics.protocolAnomaly(unknownCount, desyncDelta, anomalyCount, tripped)
	}
	return len(s.protocolAnomalies), tripped
}

func (s *gameSession) tickBot(now time.Time) error {
	licenseCheck := s.licenseCheck
	if licenseCheck == nil {
		licenseCheck = runtimeLicenseAllowed
	}
	if err := licenseCheck(); err != nil {
		if s.licenseDrainUntil.IsZero() {
			delay := licenseSessionDisconnectDelay(s.accountHash)
			s.licenseDrainUntil = now.Add(delay)
			s.log.Event("LICENSE_SESSION_QUIESCE",
				"disconnect_delay_ms", delay.Milliseconds(),
				"error", clean(err))
		}
		// The sender already rejects gameplay packets. Keeping only transport
		// replies alive for a bounded, deterministic delay avoids 300 sockets
		// closing on the same scheduler tick without extending licensed actions.
		if now.Before(s.licenseDrainUntil) {
			return nil
		}
		return fmt.Errorf("LICENSE_GUARD: %w", err)
	}
	if !s.licenseDrainUntil.IsZero() {
		s.log.Event("LICENSE_SESSION_RESUMED")
		s.licenseDrainUntil = time.Time{}
	}
	s.bot.Tick(now)
	if reason, requested := s.bot.TakeSessionRecoveryRequest(); requested {
		return fmt.Errorf("BOT_SESSION_RECOVERY: %s", reason)
	}
	return nil
}

func licenseSessionDisconnectDelay(accountHash [16]byte) time.Duration {
	spreadMilliseconds := uint64(licenseSessionDisconnectSpread / time.Millisecond)
	if spreadMilliseconds == 0 {
		return 0
	}
	return time.Duration(binary.LittleEndian.Uint64(accountHash[8:])%spreadMilliseconds) * time.Millisecond
}

func (s *gameSession) observeLifecycleState() {
	if s == nil || s.bot == nil || s.log == nil {
		return
	}
	state := s.bot.CharacterLifeState()
	if state == s.lastLifeState {
		return
	}
	previous := s.lastLifeState
	s.lastLifeState = state
	switch state {
	case botbehavior.CharacterLifeDead:
		s.log.ObserveState("LIFECYCLE:DEAD", "DEAD")
	case botbehavior.CharacterLifeReviving:
		s.sawReviving = true
		s.log.ObserveState("LIFECYCLE:REVIVING", "REVIVING")
	case botbehavior.CharacterLifeAlive:
		if s.sawReviving || previous == botbehavior.CharacterLifeReviving {
			s.sawReviving = false
			s.log.ObserveState("LIFECYCLE:POST_REVIVE", "POST_REVIVE", "LIFECYCLE:ALIVE", "ALIVE")
			return
		}
		s.log.ObserveState("LIFECYCLE:ALIVE", "ALIVE")
	}
}

func (s *gameSession) reportCaptureError(err error) {
	if err == nil {
		return
	}
	now := time.Now()
	if !claimRateLimitedLog(&s.lastCaptureError, now, time.Minute) {
		return
	}
	s.log.Error("PHASE6_CAPTURE_ERROR", "error", err)
}

func (s *gameSession) reportSendThrottled(protocol uint8, scope string) {
	now := time.Now()
	if !claimRateLimitedLog(&s.lastThrottleLog, now, sendThrottleLogInterval) {
		return
	}
	s.log.Error("PACKET_CIRCUIT_BREAKER_OPEN", "protocol", protocol,
		// [FIX_COMBAT_THROTTLE_TRACE 2026-09-09] Ba budget khác nhau từng
		// mang cùng một log, không thể quy delay cho đúng cổng khi thiếu scope.
		"scope", scope,
		"lane", botbehavior.OutboundProtocolLane(protocol),
		"sent", false, "retry", true)
}

func claimRateLimitedLog(last *atomic.Int64, now time.Time, interval time.Duration) bool {
	current := now.UnixNano()
	for {
		previous := last.Load()
		if previous != 0 && current-previous < interval.Nanoseconds() {
			return false
		}
		if last.CompareAndSwap(previous, current) {
			return true
		}
	}
}

func urgentBrainPacket(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case protocolPlayerLoginEnd,
		gscombat.ProtocolNetCommandS2C,
		gscombat.ProtocolSkillCastS2C,
		gschar.ProtocolNpcDeath,
		gschar.ProtocolPlayerRevive,
		gsitem.ProtocolUIScript,
		gsscript.ProtocolS2C,
		gstrade.ProtocolS2C,
		gsfriend.ProtocolApplyS2C:
		return true
	case gsteam.ProtocolS2C:
		subMessage, ok := gsteam.SubMessage(packet.Payload)
		return ok && (subMessage == gsteam.SyncInviteAdd || subMessage == gsteam.SyncGetApply)
	default:
		return false
	}
}

// combatWakePacket đánh thức combat sau khi world tracker đã nhận entity mới.
// Không đánh thức tức thì như tự vệ: minBrainInterval vẫn là hàng rào chống
// full Tick theo từng NPC sync trong vùng đông quái.
func combatWakePacket(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case gsworld.ProtocolSyncNpc, gsworld.ProtocolSyncNpcMin,
		gsworld.ProtocolSyncNpcMin2, gsprotocol.S2CNpcwalk,
		gsprotocol.S2CNpcrun, gsprotocol.S2CNpcjump, gsworld.ProtocolNpcPos:
		return true
	default:
		return false
	}
}

const npcCombatWakeInterval = 50 * time.Millisecond

// dispatch xử lý một gói: tự trả lời các gói giữ kết nối, còn lại đẩy cho bot.
func (s *gameSession) dispatch(packet gsprotocol.Packet, now time.Time) error {
	switch packet.Protocol {
	case protocolNotifyPlayerExchange:
		exchange, err := parseGameServerExchange(packet.Payload)
		if err != nil {
			return err
		}
		if exchange.Port == 0 || exchange.AdvertisedIP.IsUnspecified() {
			s.log.Event("GS_EXCHANGE_REFUSED",
				"advertised_ip", exchange.AdvertisedIP.String(),
				"port", exchange.Port)
			return nil
		}
		s.log.Event("GS_EXCHANGE_NOTICE",
			"advertised_ip", exchange.AdvertisedIP.String(),
			"port", exchange.Port)
		return exchange
	case protocolSyncCurPlayer:
		if id := gsprotocol.U32(packet.Payload, 1); id != 0 {
			s.playerID = id
		}
	case protocolLockCode:
		return s.replyLockCode(packet.Payload)
	case protocolPing:
		return s.replyPing(packet.Payload)
	case protocolAskGameCode:
		return s.replyGameCode(packet.Payload)
	case protocolSyncPlayerEnd:
		if err := s.sendSyncAck(now); err != nil {
			return err
		}
	case protocolPlayerLoginEnd:
		s.markLoggedIn(now, "login_end")
	}

	s.bot.Handle(packet, now)
	return nil
}

// replyLockCode trả lời thử thách chống bot bằng chính mã server gửi tới.
func (s *gameSession) replyLockCode(payload []byte) error {
	reply := make([]byte, 5)
	reply[0] = replyLockCode
	gsprotocol.PutU32(reply, 1, gsprotocol.U32(payload, 1))
	if err := s.sender.Send(reply); err != nil {
		return fmt.Errorf("gửi phản hồi lock code: %w", err)
	}
	s.log.Debug("GS_LOCKCODE_REPLY")
	return nil
}

// replyPing trả lời ping của server kèm thời gian chạy của tiến trình.
func (s *gameSession) replyPing(payload []byte) error {
	reply := make([]byte, 9)
	reply[0] = replyPing
	gsprotocol.PutU32(reply, 1, gsprotocol.U32(payload, 1))
	gsprotocol.PutU32(reply, 5, uint32(time.Since(s.started)/time.Millisecond))
	if err := s.sender.Send(reply); err != nil {
		return fmt.Errorf("gửi phản hồi ping: %w", err)
	}
	s.log.Debug("GS_PING_REPLY")
	return nil
}

// replyGameCode mirrors the three formulas in the deployed player/gamecode.lua.
func (s *gameSession) replyGameCode(payload []byte) error {
	if len(payload) < 4 {
		s.gameCodeFailures.Add(1)
		s.log.Error("GS_GAMECODE_PACKET_INVALID", "bytes", len(payload), "action", "reconnect")
		return fmt.Errorf("GS_PROTOCOL_FAIL_CLOSED: gamecode packet bytes=%d", len(payload))
	}
	codeType := gsprotocol.U8(payload, 3)
	state := botbehavior.GameCodeSnapshot{}
	if s.bot != nil {
		state = s.bot.GameCodeSnapshot()
	}
	// s2c_synccurplayer is the direct source for me.nId. It can arrive before
	// the full NPC identity snapshot has populated the world tracker.
	if !state.PlayerIDKnown && s.playerID != 0 {
		state.PlayerID = s.playerID
		state.PlayerIDKnown = true
	}
	value, missing, ok := gameCodeValue(codeType, s.account, state)
	if !ok {
		event := "GS_GAMECODE_STATE_INCOMPLETE"
		if missing == "unsupported_type" {
			event = "GS_GAMECODE_UNSUPPORTED"
		}
		s.gameCodeFailures.Add(1)
		s.log.Error(event, "type", codeType, "challenge", gameCodeTypeName(codeType),
			"missing", missing, "action", "reconnect")
		if missing == "unsupported_type" {
			return fmt.Errorf("GS_PROTOCOL_FAIL_CLOSED: unsupported gamecode type=%d", codeType)
		}
		return fmt.Errorf("BOT_SESSION_RECOVERY: gamecode type=%d missing=%s", codeType, missing)
	}
	reply := make([]byte, 6)
	reply[0] = replyGameCode
	reply[1] = codeType
	gsprotocol.PutU32(reply, 2, uint32(value))
	if err := s.sender.Send(reply); err != nil {
		s.gameCodeFailures.Add(1)
		s.log.Error("GS_GAMECODE_REPLY_SEND_FAIL", "type", codeType,
			"challenge", gameCodeTypeName(codeType), "bytes", len(reply), "action", "reconnect")
		return fmt.Errorf("gửi phản hồi game code: %w", err)
	}
	count := s.gameCodeReplies[codeType].Add(1)
	if gameCodeReplyMilestone(count) {
		s.log.Event("GS_GAMECODE_REPLY_OK", "type", codeType,
			"challenge", gameCodeTypeName(codeType), "bytes", len(reply),
			"count", count, "payload_logged", false)
	}
	return nil
}

// sendSyncAck gửi xác nhận đồng bộ, bước cuối để server coi bot đã vào game.
func (s *gameSession) sendSyncAck(now time.Time) error {
	if s.syncAckSent {
		return nil
	}
	if s.playerID == 0 {
		s.log.Error("GS_SYNC_ACK_SKIP", "reason", "chưa biết player id")
		return errors.New("PLAYER_ID_MISSING")
	}
	hardwareID := binary.LittleEndian.Uint32(s.accountHash[:4])
	seed := binary.LittleEndian.Uint32(s.accountHash[4:8])
	if err := s.sender.Send(buildSyncEnd(s.playerID, hardwareID, 0, seed)); err != nil {
		return fmt.Errorf("gửi sync ack: %w", err)
	}
	s.syncAckSent = true
	s.syncAckSentAt = now
	s.log.Event("GS_SYNC_ACK_SENT")
	return nil
}

// markLoggedIn ghi nhận thời điểm vào game thành công, chỉ log một lần.
func (s *gameSession) markLoggedIn(now time.Time, evidence string) {
	if !s.loginCompletedAt.IsZero() {
		return
	}
	s.loginCompletedAt = now
	s.log.ObserveState("LIFECYCLE:ONLINE", "ONLINE")
	if s.onLoggedIn != nil {
		s.onLoggedIn()
	}
	s.log.Event("GAME_ENTER_OK", "evidence", evidence)
	s.log.Event("LOGIN_OK")
}

// reportUnknown ghi log protocol lạ, có tiết chế để không tràn log.
//
// Đây chính là danh sách cần đối chiếu với Ghidra khi nghi bảng kích thước sinh
// từ old_src đã lệch so với server đang chạy.
func (s *gameSession) reportUnknown(unknown gsprotocol.UnknownProtocol, now time.Time) {
	if now.Sub(s.lastUnknownLog) < 10*time.Second {
		return
	}
	s.lastUnknownLog = now
	s.log.Error("GS_PROTOCOL_UNKNOWN",
		"id", unknown.Protocol,
		"count", unknown.Count,
		"head_hex", hexString(unknown.Head),
		"desyncs", s.packets.Desyncs(),
		"seen", s.packets.UnknownSummary())
}

// loggedIn cho biết phiên đã vào game thành công hay chưa.
func (s *gameSession) loggedIn() bool {
	return !s.loginCompletedAt.IsZero()
}

func (s *gameSession) finish(err error) string {
	reason, class := classifyReconnect(err)
	if s == nil {
		return reason
	}
	if !s.finished.CompareAndSwap(false, true) {
		return reason
	}
	s.logGameCodeSummary()
	if s.metrics != nil {
		s.metrics.sessionEnded(class)
		s.metrics.maybeReport(s.log, time.Now())
	}
	if s.log != nil {
		s.log.Event("SOAK_SESSION_END",
			"scope", "gs_session",
			"gs_endpoint", s.gsEndpoint,
			"duration_ms", time.Since(s.started).Milliseconds(),
			"logged_in", s.loggedIn(),
			"reason", reason,
			"reconnect", class != reconnectNone)
	}
	return reason
}

func (s *gameSession) logGameCodeSummary() {
	if s == nil || s.log == nil {
		return
	}
	login := s.gameCodeReplies[gameCodeLogin].Load()
	ping := s.gameCodeReplies[gameCodePing].Load()
	actionLock := s.gameCodeReplies[gameCodeActionLock].Load()
	failures := s.gameCodeFailures.Load()
	if login+ping+actionLock+failures == 0 {
		return
	}
	s.log.Event("GS_GAMECODE_SESSION_SUMMARY",
		"login_ok", login,
		"ping_ok", ping,
		"action_lock_ok", actionLock,
		"failures", failures,
		"reply_bytes", 6,
		"payload_logged", false)
}

func classifyReconnect(err error) (string, reconnectClass) {
	if err == nil {
		return "session_complete", reconnectNone
	}
	var exchange *gameServerExchange
	if errors.As(err, &exchange) {
		return "gs_exchange", reconnectNone
	}
	var stageErr *gameServerStageError
	if errors.As(err, &stageErr) {
		switch strings.ToLower(strings.TrimSpace(stageErr.Stage)) {
		case "connect":
			return "gs_connect", reconnectNetwork
		case "security":
			return "gs_security", reconnectProtocol
		case "send":
			return "gs_send", reconnectNetwork
		default:
			return "gs_" + strings.ToLower(strings.TrimSpace(stageErr.Stage)), reconnectNetwork
		}
	}
	upper := strings.ToUpper(err.Error())
	switch {
	case strings.Contains(upper, "BOT_SESSION_RECOVERY"):
		return "bot_session_recovery", reconnectRecovery
	case strings.Contains(upper, "GS_PROTOCOL_FAIL_CLOSED"):
		return "protocol_fail_closed", reconnectProtocol
	case strings.Contains(upper, "SECURITY_FRAME_STALLED"):
		return "security_frame_stalled", reconnectTimeout
	case strings.Contains(upper, "GAME_READY_TIMEOUT"):
		return "game_ready_timeout", reconnectTimeout
	case strings.Contains(upper, "GAME_ENTER_TIMEOUT"):
		return "game_enter_timeout", reconnectTimeout
	case strings.Contains(upper, "LICENSE_GUARD"):
		return "license_guard", reconnectLicense
	case strings.Contains(upper, "PLAYER_ID_MISSING"):
		return "player_id_missing", reconnectProtocol
	case errors.Is(err, errSecurityStreamClosed):
		return "security_stream_closed", reconnectNetwork
	case errors.Is(err, io.EOF):
		return "network_eof", reconnectNetwork
	case errors.Is(err, net.ErrClosed):
		return "network_closed", reconnectNetwork
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		if networkErr.Timeout() {
			return "network_timeout", reconnectTimeout
		}
		return "network_error", reconnectNetwork
	}
	return "session_error", reconnectOther
}

// md5Sum tính MD5 của một chuỗi, dùng để sinh hardware id và seed ngẫu nhiên.
func md5Sum(value string) [16]byte {
	return md5.Sum([]byte(value))
}

func initialSessionReadWake(accountHash [16]byte) time.Duration {
	const minimum = 1500 * time.Millisecond
	const spreadMilliseconds = 500
	offset := binary.LittleEndian.Uint16(accountHash[8:10]) % (spreadMilliseconds + 1)
	return minimum + time.Duration(offset)*time.Millisecond
}

// hexString đổi một dãy byte thành chuỗi hex để in ra log.
func hexString(data []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(data)*2)
	for _, value := range data {
		out = append(out, digits[value>>4], digits[value&0xf])
	}
	return string(out)
}

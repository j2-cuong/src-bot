package main

import (
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gscapture"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsfriend"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gstrade"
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

const gameLoginTimeout = 30 * time.Second

const minBrainInterval = 150 * time.Millisecond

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
	mu          sync.Mutex
	stream      *securityStream
	conn        net.Conn
	limiter     *botbehavior.PacketLimiter
	sentPackets uint64
	capture     *gscapture.Recorder
	captureErr  func(error)
	throttled   func(uint8)
}

// Send gửi một gói đã dựng sẵn ra GameServer.
func (s *secureSender) Send(packet []byte) error {
	if len(packet) == 0 {
		return errors.New("cannot send an empty packet")
	}
	if !packetLimiterExempt(packet[0]) && !s.limiter.Allow(time.Now()) {
		if s.throttled != nil {
			s.throttled(packet[0])
		}
		return botbehavior.ErrSendThrottled
	}
	s.mu.Lock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	err := s.stream.send(packet)
	_ = s.conn.SetWriteDeadline(time.Time{})
	if err == nil {
		s.sentPackets++
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.capture != nil {
		if err := s.capture.Record(gscapture.DirectionC2S, packet, time.Now()); err != nil && s.captureErr != nil {
			s.captureErr(err)
		}
	}
	return nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sentPackets
}

func (s *secureSender) PacketBudgetEnabled() bool {
	return s != nil && s.limiter != nil
}

// gameSession là một phiên đã vào game: đọc luồng packet, tự trả lời các gói
// giữ kết nối và đẩy phần còn lại cho hành vi bot.
type gameSession struct {
	account    string
	role       string
	conn       net.Conn
	stream     *securityStream
	table      *gsprotocol.Table
	packets    *gsprotocol.Stream
	sender     *secureSender
	bot        *botbehavior.Bot
	log        *botlog.Logger
	started    time.Time
	playerID   uint32
	onLoggedIn func()

	syncAckSent      bool
	loginCompletedAt time.Time
	lastUnknownLog   time.Time
	capture          *gscapture.Recorder
	lastCaptureError time.Time
	throttleMu       sync.Mutex
	lastThrottleLog  time.Time
	lastLifeState    botbehavior.CharacterLifeState
	sawReviving      bool
}

// newGameSession dựng một phiên trên kết nối GameServer đã bắt tay xong.
//
// roleCreated phải là true CHỈ KHI phiên này vừa tạo nhân vật. Nó bật phần khởi
// tạo nhân vật (nhập môn, chốt hệ phái, nhận và mặc đồ hỗ trợ) — cả ba đều
// không quay lại được nên tuyệt đối không chạy ở lần đăng nhập sau.
func newGameSession(account, role string, conn net.Conn, stream *securityStream,
	table *gsprotocol.Table, router botbehavior.Router, granter botbehavior.ItemGranter,
	config botbehavior.Config, log *botlog.Logger, roleCreated bool,
	organization botbehavior.OrganizationHooks, onLoggedIn func()) *gameSession {

	capture := gscapture.New(log.BotID())
	if capture != nil {
		log.SetStateObserver(capture.ObserveState)
	}
	sender := &secureSender{stream: stream, conn: conn, limiter: runtimePacketLimiter, capture: capture}
	// Mỗi tài khoản một seed riêng để đàn bot không đồng pha: nếu tất cả cùng
	// chọn đích và cùng đổi region một lúc thì tải dồn vào GameServer theo đợt.
	seed := int64(binary.LittleEndian.Uint32(md5Sum(strings.ToLower(account))[:4]))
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
		log:        log,
		started:    time.Now(),
		onLoggedIn: onLoggedIn,
	}
	sender.captureErr = session.reportCaptureError
	sender.throttled = session.reportSendThrottled
	return session
}

// run chạy vòng lặp đọc cho tới khi mất kết nối hoặc gặp lỗi không phục hồi được.
func (s *gameSession) run() error {
	defer s.log.Close()
	defer func() {
		if s.capture != nil {
			s.reportCaptureError(s.capture.Close())
		}
	}()
	fixed, dynamic := s.table.Counts()
	s.log.ObserveState("LIFECYCLE:LOGIN_SYNC", "LOGIN_SYNC")
	s.log.Event("GS_SESSION_START",
		"protocol_table", s.table.Len(), "fixed", fixed, "dynamic", dynamic,
		"verified_overrides", fmt.Sprint(s.table.VerifiedIDs()))

	defer s.bot.Close(time.Now())

	lastBrain := time.Time{}
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		payload, err := s.stream.recv()
		now := time.Now()
		if err != nil {
			if networkError, ok := err.(net.Error); ok && networkError.Timeout() {
				if s.loginCompletedAt.IsZero() && now.Sub(s.started) >= gameLoginTimeout {
					return errors.New("GAME_ENTER_TIMEOUT")
				}
				// Hết thời gian chờ đọc là bình thường: server chỉ gửi khi có
				// việc. Dùng nhịp này để chạy các quyết định theo thời gian.
				if err := s.tickBot(now); err != nil {
					return err
				}
				lastBrain = now
				continue
			}
			return err
		}

		packets, unknowns := s.packets.Feed(payload)
		for _, unknown := range unknowns {
			s.reportUnknown(unknown, now)
		}
		urgent := false
		for _, packet := range packets {
			if err := s.dispatch(packet, now); err != nil {
				return err
			}
			s.observeLifecycleState()
			if s.capture != nil {
				s.reportCaptureError(s.capture.Record(gscapture.DirectionS2C, packet.Payload, now))
			}
			urgent = urgent || urgentBrainPacket(packet)
		}
		if urgent || lastBrain.IsZero() || now.Sub(lastBrain) >= minBrainInterval {
			if err := s.tickBot(now); err != nil {
				return err
			}
			lastBrain = now
		}
	}
}

func (s *gameSession) tickBot(now time.Time) error {
	s.bot.Tick(now)
	if reason, requested := s.bot.TakeSessionRecoveryRequest(); requested {
		return fmt.Errorf("BOT_SESSION_RECOVERY: %s", reason)
	}
	return nil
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
	if !s.lastCaptureError.IsZero() && now.Sub(s.lastCaptureError) < time.Minute {
		return
	}
	s.lastCaptureError = now
	s.log.Error("PHASE6_CAPTURE_ERROR", "error", err)
}

func (s *gameSession) reportSendThrottled(protocol uint8) {
	now := time.Now()
	s.throttleMu.Lock()
	if !s.lastThrottleLog.IsZero() && now.Sub(s.lastThrottleLog) < time.Second {
		s.throttleMu.Unlock()
		return
	}
	s.lastThrottleLog = now
	s.throttleMu.Unlock()
	s.log.Error("PACKET_CIRCUIT_BREAKER_OPEN", "protocol", protocol,
		"sent", false, "retry", true)
}

func urgentBrainPacket(packet gsprotocol.Packet) bool {
	switch packet.Protocol {
	case protocolPlayerLoginEnd,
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

// replyGameCode trả lời thử thách game code, giá trị tính từ tên tài khoản.
func (s *gameSession) replyGameCode(payload []byte) error {
	codeType := gsprotocol.U8(payload, 3)
	value, ok := loginGameCodeValue(codeType, s.account)
	if !ok {
		s.log.Error("GS_GAMECODE_UNSUPPORTED", "type", codeType)
		return nil
	}
	reply := make([]byte, 6)
	reply[0] = replyGameCode
	reply[1] = codeType
	gsprotocol.PutU32(reply, 2, uint32(value))
	if err := s.sender.Send(reply); err != nil {
		return fmt.Errorf("gửi phản hồi game code: %w", err)
	}
	s.log.Debug("GS_GAMECODE_REPLY", "type", codeType)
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
	accountHash := md5Sum(strings.ToLower(s.account))
	hardwareID := binary.LittleEndian.Uint32(accountHash[:4])
	seed := binary.LittleEndian.Uint32(accountHash[4:8])
	if err := s.sender.Send(buildSyncEnd(s.playerID, hardwareID, 0, seed)); err != nil {
		return fmt.Errorf("gửi sync ack: %w", err)
	}
	s.syncAckSent = true
	s.markLoggedIn(now, "sync_ack")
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

// md5Sum tính MD5 của một chuỗi, dùng để sinh hardware id và seed ngẫu nhiên.
func md5Sum(value string) []byte {
	sum := md5.Sum([]byte(value))
	return sum[:]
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

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/bishop"
	"kiemthe/bot-platform/bot-runtime/botlog"
)

// loadLocalEnvironment nạp file cấu hình nằm cạnh executable.
//
// Only deployment and diagnostics keys are accepted. Character behavior is
// code-owned, so a stale or edited client env file cannot alter an FSM.
func loadLocalEnvironment() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	path := filepath.Join(filepath.Dir(executable), "loginprobe.env")
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ENV_FILE_SKIP path=%q reason=%q\n", path, "không đọc được, dùng biến môi trường của tiến trình")
		return
	}
	applied := make([]string, 0, 32)
	skipped := make([]string, 0, 4)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !found {
			continue
		}
		if !localEnvironmentKeyAllowed(key) {
			skipped = append(skipped, key)
			continue
		}
		// Process overrides are accepted only for the same narrow allowlist. The
		// supervisor applies this rule before it starts workers as well.
		if os.Getenv(key) != "" {
			continue
		}
		_ = os.Setenv(key, strings.TrimSpace(value))
		applied = append(applied, key)
	}
	// Chỉ in TÊN khoá, không bao giờ in giá trị: file này chứa mật khẩu cơ sở dữ
	// liệu. Có dòng này thì lần sau nhìn log là biết ngay tham số nào đã vào.
	fmt.Printf("ENV_FILE_OK path=%q applied=%d keys=%s\n", path, len(applied), strings.Join(applied, ","))
	if len(skipped) > 0 {
		fmt.Fprintf(os.Stderr, "ENV_FILE_IGNORED keys=%s reason=%q\n",
			strings.Join(skipped, ","), "key is not deployment or diagnostics configuration")
	}
}

func localEnvironmentKeyAllowed(key string) bool {
	if strings.HasPrefix(key, "BOT_LOG_") || strings.HasPrefix(key, "BOT_CAPTURE_") {
		return true
	}
	switch key {
	case "BOT_DB_HOST", "BOT_DB_PORT", "BOT_DB_USER", "BOT_DB_PASSWORD", "BOT_DB_NAME",
		// [GAMESTATE 2026-09-05] Đường dẫn GS1servercfg.ini chứa [WebjxDatabase]
		// — nguồn connection MySQL cho state lâu dài của bot. Đây là khóa TRIỂN
		// KHAI (đường dẫn file), không phải hành vi FSM, đúng phạm vi allowlist.
		"BOT_GS_INI",
		// [FIX_GAMESTATE_OPTIONAL 2026-09-06] Công tắc chạy suy giảm khi DB
		// state hỏng. Khóa TRIỂN KHAI (có/không dùng DB), không phải hành vi FSM.
		"BOT_GS_STATE_OPTIONAL",
		"BOT_GAMESERVER_DIR", "BOT_LICENSE_DIR", "BOT_LICENSE_BYPASS_KEY",
		"BOT_SHARD_COUNT", "BOT_SHARD_INDEX", "BOT_ADMIN_BASE_PORT",
		// Số nhân vật là ĐẦU VÀO CHẨN ĐOÁN của botlog, không phải hành vi FSM:
		// clampLogVolumeToFleetSize hạ mức log theo đúng con số này và chỉ đọc
		// được nó qua môi trường. Thiếu khoá này trong allowlist thì botlog luôn
		// thấy 0 và không bao giờ hạ mức — xem ghi chú ở configureRuntimeShard.
		"BOT_FLEET_MAX_ACTIVE_BOTS",
		"BOT_GOMAXPROCS", "BOT_GOMEMLIMIT_MB",
		// [FIX_GOGC_ENV_ALLOWLIST 2026-09-04] BOT_GOGC là núm điều chỉnh đứng cạnh
		// hai khóa trên trong cùng một hàm (configureShardProcessRuntime,
		// shard.go:417) và được loginprobe.env tài liệu hóa, nhưng thiếu ở đây thì
		// dòng trong env rơi sang nhánh default rồi bị vứt kèm ENV_FILE_IGNORED —
		// đúng cái bẫy của [FIX_PPROF_ENV_ALLOWLIST] ngay bên dưới. Không có nó thì
		// mỗi lần quét GOGC để đo CPU phải sửa code và build lại.
		"BOT_GOGC",
		// [FIX_PPROF_ENV_ALLOWLIST 2026-09-03] Cổng pprof là khoá CHẨN ĐOÁN,
		// đúng loại mà hàm này nhận ("Only deployment and diagnostics keys").
		//
		// Thiếu nó ở đây thì đặt BOT_PPROF_ADDR trong loginprobe.env KHÔNG BAO
		// GIỜ có tác dụng: dòng bị đẩy sang nhánh `default` rồi vứt kèm
		// ENV_FILE_IGNORED, và startPprofServer đọc os.Getenv ra chuỗi rỗng nên
		// im lặng không mở cổng nào. Người vận hành làm đúng mọi thứ mà vẫn
		// không có gì lắng nghe — không có triệu chứng nào ngoài một dòng
		// stderr dễ trôi.
		//
		// Cả hai chỗ tài liệu đều chỉ sang đây: khối chú thích của chính
		// loginprobe.env và tools/loginprobe/pprof.go:15. Đo 03/09/2026: tiến
		// trình pid 22836 chạy với BOT_PPROF_ADDR=127.0.0.1:6170 đã bỏ comment
		// mà chỉ lắng nghe cổng admin 18080; curl tới 6170 trả connection
		// refused.
		"BOT_PPROF_ADDR":
		return true
	default:
		return false
	}
}

func main() {
	shardConfigured := false
	// License commands are short-lived. Run them before installing the
	// asynchronous console filter so their instructions are flushed reliably.
	if len(os.Args) > 1 {
		loadLocalEnvironment()
		handled, err := handleLicenseCommand(os.Args[1:])
		if handled {
			if err != nil {
				fmt.Fprintf(os.Stderr, "LICENSE_COMMAND_ERROR error=%q\n", clean(err))
				os.Exit(2)
			}
			return
		}
		if err := configureRuntimeShard(os.Args[1:]); err != nil {
			reportStartupError(err)
			os.Exit(2)
		}
		shardConfigured = true
	}
	installConsoleFilter()
	loadLocalEnvironment()
	if !shardConfigured {
		if err := configureRuntimeShard(nil); err != nil {
			reportStartupError(err)
			os.Exit(2)
		}
	}
	if err := openRuntimeLicense(); err != nil {
		reportStartupError(err)
		os.Exit(2)
	}
	defer closeRuntimeLicense()
	defer closeMachineBotCap()
	stopPprof, err := startPprofListener()
	if err != nil {
		reportStartupError(err)
		os.Exit(2)
	}
	defer stopPprof()
	if err := runApplication(); err != nil {
		reportStartupError(err)
		os.Exit(2)
	}
}

type accountRunResult struct {
	Permanent bool
	LoggedIn  bool
	Duration  time.Duration
	Reason    string
}

func runAccount(record accounts.Account, port int, gameVersion int32, nativePlace uint16,
	licenseCheck func() error,
	onLoggedIn func(), acquireHandoff func() bool, releaseHandoff func()) accountRunResult {
	return runBot(record, port, gameVersion, nativePlace, licenseCheck,
		onLoggedIn, acquireHandoff, releaseHandoff)
}

func nativePlaceForAccount(record accounts.Account, fallback uint16) uint16 {
	if _, supported := accounts.HomeMapName(record.HomeMapID); supported {
		return uint16(record.HomeMapID)
	}
	return fallback
}

func sendLicensedSecurityFrame(stream *securityStream, payload []byte, licenseCheck func() error) error {
	if licenseCheck == nil {
		licenseCheck = runtimeLicenseAllowed
	}
	if err := licenseCheck(); err != nil {
		return fmt.Errorf("LICENSE_GUARD: %w", err)
	}
	return stream.send(payload)
}

func runBot(record accounts.Account, port int, gameVersion int32, nativePlace uint16,
	licenseCheck func() error,
	onLoggedIn func(), acquireHandoff func() bool, releaseHandoff func()) (result accountRunResult) {
	started := time.Now()
	result.Reason = "connection_ended"
	defer func() { result.Duration = time.Since(started) }()

	account, password := record.Username, record.Password
	packet, err := bishop.BuildOldLoginPacket(account, password, gameVersion, 3)
	if err != nil {
		logBishopLoginError(account, "packet", err)
		result.Permanent = true
		result.Reason = "login_packet_invalid"
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := net.Dialer{}
	c, err := d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		logLoginError(account, "", "bishop_connect", err)
		return
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	secure, err := acceptSecurity(c)
	if err != nil {
		logLoginError(account, "", "bishop_security", err)
		return
	}
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err = sendLicensedSecurityFrame(secure, packet, licenseCheck); err != nil {
		logBishopLoginError(account, "send", err)
		return
	}
	_ = c.SetWriteDeadline(time.Time{})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var roleList []byte
	loginResponseReceived := false
	for attempt := 0; attempt < 16; attempt++ {
		response, readErr := secure.recv()
		if readErr != nil {
			logBishopLoginError(account, "receive", readErr)
			return
		}
		if len(response) == 0 {
			continue
		}
		switch response[0] {
		case bishop.LoginProtocol:
			loginResult, err := bishop.ParseLoginResponse(response)
			if err != nil {
				logBishopLoginError(account, "response", err)
				return
			}
			loginResponseReceived = true
			if loginResult != 1 {
				logBishopLoginError(account, "result", fmt.Errorf("result=%d", loginResult))
				resultPermanent := bishopLoginFailurePermanent(loginResult)
				if resultPermanent {
					// Account/password and policy failures cannot recover by reconnecting.
					result.Permanent = true
				}
				result.Reason = fmt.Sprintf("bishop_result_%d", loginResult)
				return
			}
			fmt.Printf("BISHOP_LOGIN_OK account=%s\n", account)
		case bishop.RoleListProtocol:
			roleList = response
		}
		if roleList != nil {
			break
		}
	}
	if roleList == nil {
		if !loginResponseReceived {
			logBishopLoginError(account, "role_list", errors.New("ROLE_LIST_NOT_RECEIVED"))
		} else {
			logLoginError(account, "", "role_list", errors.New("ROLE_LIST_NOT_RECEIVED"))
		}
		return
	}

	roles, err := bishop.ParseRoles(roleList)
	if err != nil {
		logLoginError(account, "", "role_list", err)
		return
	}
	var roleName string
	// roleCreated chỉ nói "phiên này vừa tạo nhân vật". Nó KHÔNG còn là điều kiện
	// bật phần khởi tạo — điều kiện đó là nhân vật chưa có môn phái, đọc từ gói
	// server sau khi vào game (xem Onboarder.tickWaitReady). Cờ này chỉ mở đường
	// cho trường hợp nhân vật vừa tạo xong đã kịp nhập môn rồi mới đứt chuỗi.
	roleCreated := false
	if len(roles) == 0 {
		if record.RoleName == "" {
			logRoleCreateError(account, "", "config", errors.New("BOT_ROLE_NAME is required when the account file has no matching row"))
			result.Permanent = true
			result.Reason = "role_name_missing"
			return
		}
		roleNativePlace := nativePlaceForAccount(record, nativePlace)
		createRequest, err := bishop.BuildCreateRolePacket(record.RoleName, record.Gender, roleNativePlace)
		if err != nil {
			logRoleCreateError(account, record.RoleName, "build", err)
			result.Permanent = true
			result.Reason = "role_create_packet_invalid"
			return
		}
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if err := sendLicensedSecurityFrame(secure, createRequest, licenseCheck); err != nil {
			logRoleCreateError(account, record.RoleName, "send", err)
			return
		}
		_ = c.SetWriteDeadline(time.Time{})
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		createResult, err := receiveCreateRoleResult(secure)
		if err != nil {
			logRoleCreateError(account, record.RoleName, "response", err)
			return
		}
		if !createResult.Succeeded {
			logRoleCreateRejected(account, record.RoleName, createResult.FailReason)
			result.Permanent = createRoleFailurePermanent(createResult.FailReason)
			result.Reason = "role_create_" + strings.ToLower(bishop.RoleCreateFailureName(createResult.FailReason))
			return
		}
		roleName = createResult.RoleName
		if roleName == "" {
			roleName = record.RoleName
		}
		roleCreated = true
		fmt.Printf("ROLE_CREATE_OK account=%s role=%s gender=%s native_place=%d home_map=%q\n",
			account, roleName, accounts.GenderName(record.Gender), roleNativePlace, record.HomeMapName)
	} else {
		for _, existingRole := range roles {
			if existingRole == record.RoleName {
				roleName = existingRole
				fmt.Printf("ROLE_CREATE_SKIP account=%s role=%s reason=existing\n", account, roleName)
				break
			}
		}
		if roleName == "" {
			logLoginError(account, record.RoleName, "role_select",
				fmt.Errorf("configured role is not present on the account; existing_roles=%s",
					strings.Join(roles, ",")))
			result.Permanent = true
			result.Reason = "configured_role_missing"
			return
		}
	}
	request, err := bishop.BuildRoleSelectPacket(roleName, password)
	if err != nil {
		logRoleSelectError(account, roleName, "build", err)
		result.Permanent = true
		result.Reason = "role_select_packet_invalid"
		return
	}
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err := sendLicensedSecurityFrame(secure, request, licenseCheck); err != nil {
		logRoleSelectError(account, roleName, "send", err)
		return
	}
	_ = c.SetWriteDeadline(time.Time{})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	gameNotice, err := receiveRoleSelectResult(secure)
	if err != nil {
		logRoleSelectError(account, roleName, "response", err)
		return
	}
	if len(gameNotice) < 59 || gameNotice[0] != 0x23 {
		logRoleSelectError(account, roleName, "response", fmt.Errorf("invalid response bytes=%d", len(gameNotice)))
		return
	}
	ip := net.IP(gameNotice[53:57])
	gsPort := binary.LittleEndian.Uint16(gameNotice[57:59])
	gameResult := binary.LittleEndian.Uint32(gameNotice[33:37])
	if gameResult != 1 {
		logRoleSelectError(account, roleName, "result", fmt.Errorf("result=%d", gameResult))
		// Ghi ĐÚNG lý do thay vì để nguyên "connection_ended" mặc định.
		//
		// Đây là chỗ 24 tài khoản của GameServer 2 kẹt lại sau lần sập
		// 24/08/2026 20:36: tất cả đều DISCONNECTED khỏi cổng 6042 rồi thử lại
		// tám lượt, lượt nào cũng dừng ở ROLE_SELECT result=2
		// (ACTION_FAILED của accountlogindef.h) — nhưng RECONNECT_SCHEDULED lại
		// in reason=connection_ended, nên nhìn log không thể biết chuyện gì đang
		// xảy ra. Nhãn này là điều kiện để lớp thử lại phân biệt được lỗi phiên
		// cũ chưa dọn với một lần rớt mạng bình thường.
		result.Reason = fmt.Sprintf("role_select_result_%d", gameResult)
		return
	}
	fmt.Printf("ROLE_SELECT_OK account=%s role=%s\n", account, roleName)
	var guid [16]byte
	copy(guid[:], gameNotice[37:53])
	target := gameServerTarget{
		Hosts: []string{ip.String()},
		Port:  gsPort,
		GUID:  guid,
	}
	currentRoleCreated := roleCreated
	handoffCount := 0
	handoffStarted := time.Now()
	handoffSlotHeld := false
	for {
		if time.Since(handoffStarted) >= runtimeGSHandoffTimeout {
			if handoffSlotHeld && releaseHandoff != nil {
				releaseHandoff()
				handoffSlotHeld = false
			}
			result.Reason = "gs_handoff_guard"
			fmt.Fprintf(os.Stderr, "GS_HANDOFF_STOP account=%s role=%s count=%d elapsed_seconds=%d\n",
				account, roleName, handoffCount, int(time.Since(handoffStarted).Seconds()))
			return
		}
		var releaseStarted func()
		if handoffSlotHeld && releaseHandoff != nil {
			releaseStarted = func() {
				if handoffSlotHeld {
					releaseHandoff()
					handoffSlotHeld = false
				}
			}
		}
		exchange, connectedHost, loggedIn, sessionErr := runGameServerTarget(
			record, roleName, target, gameVersion, currentRoleCreated, licenseCheck,
			onLoggedIn, releaseStarted)
		if handoffSlotHeld && releaseHandoff != nil {
			releaseHandoff()
			handoffSlotHeld = false
		}
		result.LoggedIn = result.LoggedIn || loggedIn
		if loggedIn {
			// A completed S2C 165 starts a new steady-state session. Bound only
			// rapid pre-ready exchange chains; normal cross-GS travel may happen
			// repeatedly over a long-lived character session.
			handoffCount = 0
			handoffStarted = time.Now()
		}
		if sessionErr != nil {
			result.Reason, _ = classifyReconnect(sessionErr)
			if handoffCount > 0 {
				fmt.Fprintf(os.Stderr,
					"GS_EXCHANGE_CONNECT_ERROR account=%s role=%s port=%d error=%q\n",
					account, roleName, target.Port, clean(sessionErr))
			}
			if loggedIn {
				logDisconnected(account, roleName, sessionErr)
				return
			}
			stage := "receive"
			var stageErr *gameServerStageError
			if errors.As(sessionErr, &stageErr) {
				stage = stageErr.Stage
			}
			logGameEnterError(account, roleName, stage, sessionErr)
			return
		}
		if exchange == nil {
			return
		}

		if handoffCount >= runtimeGSHandoffMax {
			result.Reason = "gs_handoff_guard"
			fmt.Fprintf(os.Stderr, "GS_HANDOFF_STOP account=%s role=%s count=%d elapsed_seconds=%d\n",
				account, roleName, handoffCount, int(time.Since(handoffStarted).Seconds()))
			return
		}
		handoffCount++
		if acquireHandoff != nil && !acquireHandoff() {
			result.Reason = "gs_handoff_admission_cancelled"
			return
		}
		currentRoleCreated = false
		target = gameServerTarget{
			// Bản client đang chạy dùng host GS/login hiện tại với cổng mới.
			// IP trong packet chỉ là đường dự phòng vì có thể là địa chỉ nội bộ.
			Hosts: exchangeHostCandidates(connectedHost, exchange.AdvertisedIP),
			Port:  exchange.Port,
			GUID:  exchange.GUID,
		}
		fmt.Printf("GS_EXCHANGE_START account=%s role=%s hosts=%s port=%d handoff=%d\n",
			account, roleName, strings.Join(target.Hosts, ","), target.Port, handoffCount)
		handoffSlotHeld = acquireHandoff != nil
	}
}

type gameServerTarget struct {
	Hosts []string
	Port  uint16
	GUID  [16]byte
}

type gameServerStageError struct {
	Stage string
	Err   error
}

func (stageErr *gameServerStageError) Error() string {
	return stageErr.Err.Error()
}

func (stageErr *gameServerStageError) Unwrap() error {
	return stageErr.Err
}

func exchangeHostCandidates(currentHost string, advertisedIP net.IP) []string {
	hosts := make([]string, 0, 2)
	appendHost := func(host string) {
		host = strings.TrimSpace(host)
		if host == "" {
			return
		}
		for _, existing := range hosts {
			if strings.EqualFold(existing, host) {
				return
			}
		}
		hosts = append(hosts, host)
	}
	appendHost(currentHost)
	if advertisedIP != nil && !advertisedIP.IsUnspecified() {
		appendHost(advertisedIP.String())
	}
	return hosts
}

func buildLogicLogin(guid [16]byte, gameVersion int32) []byte {
	packet := make([]byte, 19)
	packet[0] = 0x42
	copy(packet[1:17], guid[:])
	packet[18] = byte(gameVersion)
	return packet
}

func runGameServerTarget(record accounts.Account, roleName string, target gameServerTarget,
	gameVersion int32, roleCreated bool, licenseCheck func() error,
	onLoggedIn func(), onTargetReady func()) (*gameServerExchange, string, bool, error) {

	gsConn, gsSecure, connectedHost, err := connectGameServer(target)
	if err != nil {
		return nil, "", false, err
	}
	defer gsConn.Close()
	// Ghi socket vào sổ phiên sống để lúc tắt fleet còn rút có nhịp được. Xem
	// session_drain.go: đóng cùng lúc vài trăm socket là một đợt gói dồn ngay
	// trong một khung hình của GameServer.
	releaseLiveSession := runtimeLiveSessions.add(gsConn)
	defer releaseLiveSession()

	if err := sendLicensedSecurityFrame(gsSecure, buildLogicLogin(target.GUID, gameVersion), licenseCheck); err != nil {
		return nil, connectedHost, false, &gameServerStageError{
			Stage: "send",
			Err:   fmt.Errorf("send logic login: %w", err),
		}
	}
	// The handshake deadline must not remain as the write deadline for the
	// server's later ping challenge, which normally arrives minutes later.
	_ = gsConn.SetWriteDeadline(time.Time{})
	markTargetReady := onLoggedIn
	if onTargetReady != nil {
		markTargetReady = func() {
			onTargetReady()
			if onLoggedIn != nil {
				onLoggedIn()
			}
		}
	}
	session := newGameSession(record.Username, roleName, gsConn, gsSecure, runtimeProtocolTable,
		runtimeRouter, runtimeGranter, behaviorForAccount(record),
		botlog.New(), roleCreated,
		organizationHooks(), markTargetReady, licenseCheck)
	defer session.log.Close()
	err = session.run()
	session.finish(err)
	if err == nil {
		return nil, connectedHost, session.loggedIn(), nil
	}
	var exchange *gameServerExchange
	if errors.As(err, &exchange) {
		return exchange, connectedHost, session.loggedIn(), nil
	}
	return nil, connectedHost, session.loggedIn(), err
}

func connectGameServer(target gameServerTarget) (net.Conn, *securityStream, string, error) {
	if target.Port == 0 || len(target.Hosts) == 0 {
		return nil, nil, "", &gameServerStageError{
			Stage: "connect",
			Err:   errors.New("GAME_SERVER_TARGET_INVALID"),
		}
	}
	var lastErr *gameServerStageError
	for _, host := range target.Hosts {
		address := net.JoinHostPort(host, strconv.Itoa(int(target.Port)))
		conn, err := net.DialTimeout("tcp", address, 3*time.Second)
		if err != nil {
			lastErr = &gameServerStageError{
				Stage: "connect",
				Err:   fmt.Errorf("connect %s: %w", address, err),
			}
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		secure, err := acceptSecurity(conn)
		if err == nil {
			return conn, secure, host, nil
		}
		_ = conn.Close()
		lastErr = &gameServerStageError{
			Stage: "security",
			Err:   fmt.Errorf("security %s: %w", address, err),
		}
	}
	return nil, nil, "", lastErr
}

func receiveCreateRoleResult(secure *securityStream) (bishop.CreateRoleResult, error) {
	for {
		payload, err := secure.recv()
		if err != nil {
			return bishop.CreateRoleResult{}, err
		}
		if len(payload) == 0 || payload[0] != bishop.CreateRoleResponseProtocol {
			continue
		}
		return bishop.ParseCreateRoleResponse(payload)
	}
}

func receiveRoleSelectResult(secure *securityStream) ([]byte, error) {
	// Bishop can send version/hometown notifications before the game-server
	// notice. Keep one absolute deadline while ignoring those unrelated frames.
	const maxFrames = 16
	for attempt := 0; attempt < maxFrames; attempt++ {
		payload, err := secure.recv()
		if err != nil {
			return nil, err
		}
		if len(payload) == 0 || payload[0] != bishop.SelectRoleProtocol {
			continue
		}
		return payload, nil
	}
	return nil, errors.New("ROLE_SELECT_RESULT_NOT_RECEIVED")
}

// bishopLoginFailurePermanent cho biết một mã lỗi đăng nhập Bishop có phải loại
// KHÔNG BAO GIỜ tự khỏi hay không.
//
// Mặc định phải là THỬ LẠI, không phải vĩnh viễn. Hai vế của phép chọn sai này
// không đối xứng chút nào: đoán nhầm "thử lại" chỉ tốn vài lần lùi có jitter,
// còn đoán nhầm "vĩnh viễn" là mất hẳn tài khoản đó cho tới hết phiên.
//
// Đo trên phase15 (19/08/2026): 64 tài khoản bị chặn vĩnh viễn với
// reason=bishop_result_4, trong đó có 9 TỘC TRƯỞNG — TiêuPhong (bang chủ
// TrườngVân), MãKhôngQuần (bang chủ BắcMạc), ShaoKahn, SungJinwoo, JotaroKujo,
// DioBrando, Inuyasha, Naraku, EzioAuditore. Bot cố ý không đôn người khác lên
// làm tộc trưởng, nên mỗi tộc trưởng chết là một tộc không bao giờ được lập.
//
// Mà mã 4 là gì: accountlogindef.h:35 định nghĩa E_ACCOUNT_EXIST = 0x4 — tài
// khoản ĐANG CÒN PHIÊN. Đây là lỗi tạm thời điển hình nhất: phiên cũ chưa được
// Bishop dọn xong thì lần nối lại ngay sau đó bị từ chối, và nó tự hết sau vài
// giây. Xếp nó vào nhóm vĩnh viễn là tự giết tài khoản vì đúng cái lỗi mà việc
// thử lại sinh ra để chữa.
//
// Danh sách vĩnh viễn dưới đây chỉ gồm những mã nói về DỮ LIỆU TÀI KHOẢN, thứ mà
// không lần thử lại nào sửa được (accountlogindef.h):
//
//	0x3  E_ACCOUNT_OR_PASSWORD  sai tài khoản hoặc mật khẩu
//	0x8  E_ACCOUNT_FREEZE       tài khoản bị đóng băng
//	0xC  E_ACCOUNT_SMS_LOCK     tài khoản bị khoá bằng tin nhắn
//	0xD  E_ACCOUNT_NOT_ACTIVE   tài khoản chưa kích hoạt
//
// Mọi mã còn lại — kể cả 0x4 trùng phiên, 0x7 sai địa chỉ/cổng, 0x10 hệ thống
// bận — đều đi qua đường lùi mũ có jitter và trần sẵn có.
func bishopLoginFailurePermanent(result uint32) bool {
	switch result {
	case 0x3, 0x8, 0xC, 0xD:
		return true
	default:
		return false
	}
}

func createRoleFailurePermanent(reason byte) bool {
	return reason != bishop.CreateRoleFailureNone && reason != bishop.CreateRoleFailureUnknown
}

func logLoginError(account, role, stage string, err error) {
	fmt.Fprintf(os.Stderr, "LOGIN_ERROR account=%s role=%s stage=%s error=%q\n", account, role, stage, clean(err))
}

func logBishopLoginError(account, stage string, err error) {
	fmt.Fprintf(os.Stderr, "BISHOP_LOGIN_ERROR account=%s stage=%s error=%q\n", account, stage, clean(err))
}

func logRegistrationError(account, stage string, err error) {
	fmt.Fprintf(os.Stderr, "REGISTER_ERROR account=%s stage=%s error=%q\n", account, stage, clean(err))
}

func logRoleCreateError(account, role, stage string, err error) {
	fmt.Fprintf(os.Stderr, "ROLE_CREATE_ERROR account=%s role=%s stage=%s error=%q\n", account, role, stage, clean(err))
}

func logRoleCreateRejected(account, role string, reason byte) {
	fmt.Fprintf(os.Stderr, "ROLE_CREATE_ERROR account=%s role=%s stage=response reason_code=%d reason=%s\n",
		account, role, reason, bishop.RoleCreateFailureName(reason))
}

func logRoleSelectError(account, role, stage string, err error) {
	fmt.Fprintf(os.Stderr, "ROLE_SELECT_ERROR account=%s role=%s stage=%s error=%q\n", account, role, stage, clean(err))
}

func logGameEnterError(account, role, stage string, err error) {
	fmt.Fprintf(os.Stderr, "GAME_ENTER_ERROR account=%s role=%s stage=%s error=%q\n", account, role, stage, clean(err))
}

func logDisconnected(account, role string, err error) {
	fmt.Fprintf(os.Stderr, "DISCONNECTED account=%s role=%s error=%q\n", account, role, clean(err))
}

func logConnectionError(account, role string, loginCompletedAt time.Time, stage string, err error) {
	if loginCompletedAt.IsZero() {
		logGameEnterError(account, role, stage, err)
		return
	}
	logDisconnected(account, role, err)
}

func clean(e error) string {
	if e == nil {
		return "none"
	}
	if ne, ok := e.(net.Error); ok && ne.Timeout() {
		return "timeout"
	}
	return e.Error()
}

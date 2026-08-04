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
// Điều kiện nhận là TIỀN TỐ `BOT_`, không phải danh sách liệt kê tay. Mục đích
// của bộ lọc là chặn file này đụng tới biến môi trường của hệ thống (PATH, TEMP)
// — tiền tố làm đúng việc đó mà không thể lạc hậu so với cấu hình.
//
// Trước đây chỗ này là một danh sách trắng viết tay, và nó thiếu TOÀN BỘ nhóm
// `BOT_ORG*` cùng `BOT_ONBOARD*`, `BOT_SPREAD*`, `BOT_AUTO_EQUIP`. Hậu quả: làm
// đúng từng chữ theo tài liệu vẫn không bật được phần tổ chức, và không có dấu
// hiệu nào báo là dòng cấu hình đã bị bỏ. Một danh sách phải sửa mỗi lần thêm
// tham số là một danh sách sẽ quên.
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
		if !strings.HasPrefix(key, "BOT_") {
			skipped = append(skipped, key)
			continue
		}
		// Biến đặt sẵn ở tiến trình thắng file: đó là đường tạm thời đổi một tham số
		// cho đúng một lần chạy mà không phải sửa file.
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
			strings.Join(skipped, ","), "chỉ nhận khoá bắt đầu bằng BOT_")
	}
}

func main() {
	installConsoleFilter()
	loadLocalEnvironment()
	if err := runApplication(); err != nil {
		fmt.Fprintf(os.Stderr, "STARTUP_ERROR error=%q\n", clean(err))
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
	onLoggedIn func()) accountRunResult {
	return runBot(record, port, gameVersion, nativePlace, onLoggedIn)
}

func runHandshake(port int) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d := net.Dialer{}
	c, err := d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		logLoginError("", "", "bishop_connect", err)
		return
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err = acceptSecurity(c)
	if err != nil {
		logLoginError("", "", "bishop_security", err)
		return
	}
	fmt.Println("HANDSHAKE_OK service=bishop")
}

func runBot(record accounts.Account, port int, gameVersion int32, nativePlace uint16,
	onLoggedIn func()) (result accountRunResult) {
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
	if err = secure.send(packet); err != nil {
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
		createRequest, err := bishop.BuildCreateRolePacket(record.RoleName, record.Gender, nativePlace)
		if err != nil {
			logRoleCreateError(account, record.RoleName, "build", err)
			result.Permanent = true
			result.Reason = "role_create_packet_invalid"
			return
		}
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if err := secure.send(createRequest); err != nil {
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
		fmt.Printf("ROLE_CREATE_OK account=%s role=%s gender=%s\n", account, roleName, accounts.GenderName(record.Gender))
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
	if err := secure.send(request); err != nil {
		logRoleSelectError(account, roleName, "send", err)
		return
	}
	_ = c.SetWriteDeadline(time.Time{})
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	gameNotice, err := secure.recv()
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
	for {
		exchange, connectedHost, loggedIn, sessionErr := runGameServerTarget(
			record, roleName, target, gameVersion, currentRoleCreated, onLoggedIn)
		result.LoggedIn = result.LoggedIn || loggedIn
		if sessionErr != nil {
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

		handoffCount++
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
	gameVersion int32, roleCreated bool, onLoggedIn func()) (*gameServerExchange, string, bool, error) {

	gsConn, gsSecure, connectedHost, err := connectGameServer(target)
	if err != nil {
		return nil, "", false, err
	}
	defer gsConn.Close()

	if err := gsSecure.send(buildLogicLogin(target.GUID, gameVersion)); err != nil {
		return nil, connectedHost, false, &gameServerStageError{
			Stage: "send",
			Err:   fmt.Errorf("send logic login: %w", err),
		}
	}
	// The handshake deadline must not remain as the write deadline for the
	// server's later ping challenge, which normally arrives minutes later.
	_ = gsConn.SetWriteDeadline(time.Time{})
	session := newGameSession(record.Username, roleName, gsConn, gsSecure, runtimeProtocolTable,
		runtimeRouter, runtimeGranter, behaviorForAccount(record),
		botlog.New(record.Username, roleName, runtimeVerboseLog), roleCreated,
		organizationHooks(), onLoggedIn)
	err = session.run()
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

func bishopLoginFailurePermanent(result uint32) bool {
	switch result {
	case 2, 5, 6, 14, 15, 20, 21:
		return false
	default:
		return true
	}
}

func createRoleFailurePermanent(reason byte) bool {
	return reason != bishop.CreateRoleFailureNone && reason != bishop.CreateRoleFailureUnknown
}

// loginGameCodeValue tính giá trị trả lời cho thử thách game code của server.
// Công thức lấy từ client gốc: ghép tiền tố "tt" vào tên tài khoản viết thường
// rồi tính trên hai ký tự cuối.
func loginGameCodeValue(gameCodeType byte, account string) (int32, bool) {
	if gameCodeType != 0 {
		return 0, false
	}
	s := "tt" + strings.ToLower(account)
	if len(s) < 2 {
		return 0, false
	}
	value := int64(s[len(s)-2])*45678 + int64(s[len(s)-1])*56789*213 - int64(len(s))*110
	return int32(value), true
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

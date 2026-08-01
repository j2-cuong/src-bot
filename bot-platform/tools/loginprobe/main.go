package main

import (
	"context"
	"crypto/md5"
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
)

func loadLocalEnvironment() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(executable), "loginprobe.env"))
	if err != nil {
		return
	}
	allowed := map[string]struct{}{
		"BOT_DB_HOST": {}, "BOT_DB_PORT": {}, "BOT_DB_USER": {}, "BOT_DB_PASSWORD": {}, "BOT_DB_NAME": {},
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if _, ok := allowed[key]; !found || !ok || os.Getenv(key) != "" {
			continue
		}
		_ = os.Setenv(key, strings.TrimSpace(value))
	}
}

func main() {
	loadLocalEnvironment()
	if err := runApplication(); err != nil {
		fmt.Fprintf(os.Stderr, "STARTUP_ERROR error=%q\n", clean(err))
		os.Exit(2)
	}
}

func runAccount(record accounts.Account, port int, gameVersion int32, nativePlace uint16) {
	runBot(record, port, gameVersion, nativePlace)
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

func runBot(record accounts.Account, port int, gameVersion int32, nativePlace uint16) {
	account, password := record.Username, record.Password
	packet, err := bishop.BuildOldLoginPacket(account, password, gameVersion, 3)
	if err != nil {
		logBishopLoginError(account, "packet", err)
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
			result, err := bishop.ParseLoginResponse(response)
			if err != nil {
				logBishopLoginError(account, "response", err)
				return
			}
			loginResponseReceived = true
			if result != 1 {
				logBishopLoginError(account, "result", fmt.Errorf("result=%d", result))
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
	if len(roles) == 0 {
		if record.RoleName == "" {
			logRoleCreateError(account, "", "config", errors.New("BOT_ROLE_NAME is required when the account file has no matching row"))
			return
		}
		createRequest, err := bishop.BuildCreateRolePacket(record.RoleName, record.Gender, nativePlace)
		if err != nil {
			logRoleCreateError(account, record.RoleName, "build", err)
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
			return
		}
		roleName = createResult.RoleName
		if roleName == "" {
			roleName = record.RoleName
		}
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
			logLoginError(account, record.RoleName, "role_select", errors.New("configured role is not present on the account"))
			return
		}
	}
	request, err := bishop.BuildRoleSelectPacket(roleName, password)
	if err != nil {
		logRoleSelectError(account, roleName, "build", err)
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
	gsConn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(int(gsPort))), 3*time.Second)
	if err != nil {
		logGameEnterError(account, roleName, "connect", err)
		return
	}
	defer gsConn.Close()
	_ = gsConn.SetDeadline(time.Now().Add(8 * time.Second))
	gsSecure, err := acceptSecurity(gsConn)
	if err != nil {
		logGameEnterError(account, roleName, "security", err)
		return
	}
	logicLogin := make([]byte, 19)
	logicLogin[0] = 0x42
	copy(logicLogin[1:17], gameNotice[37:53])
	logicLogin[18] = byte(gameVersion)
	if err := gsSecure.send(logicLogin); err != nil {
		logGameEnterError(account, roleName, "send", err)
		return
	}
	// The handshake deadline must not remain as the write deadline for the
	// server's later ping challenge, which normally arrives minutes later.
	_ = gsConn.SetWriteDeadline(time.Time{})
	fixedSizes, err := loadProtocolSizes()
	if err != nil {
		logGameEnterError(account, roleName, "protocol_table", err)
		return
	}
	var playerID uint32
	var syncAckSent bool
	var loginCompletedAt time.Time
	processStartedAt := time.Now()
	var protocolStream gsProtocolStream
	for frame := 0; ; frame++ {
		_ = gsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		payload, recvErr := gsSecure.recv()
		if recvErr != nil {
			if ne, ok := recvErr.(net.Error); ok && ne.Timeout() {
				frame--
				continue
			}
			if loginCompletedAt.IsZero() {
				logGameEnterError(account, roleName, "receive", recvErr)
			} else {
				logDisconnected(account, roleName, recvErr)
			}
			return
		}
		var events gsEvents
		var inspectErr error
		events, inspectErr = protocolStream.feed(payload, fixedSizes)
		if inspectErr != nil {
			events.lockCode = nil
			events.ping = nil
			// Unknown gameplay protocols must not abort the authenticated session.
			// The protocol table is learned from ptcstat and can be incomplete.
		}
		if events.playerID != 0 {
			playerID = events.playerID
		}
		for _, code := range events.lockCode {
			reply := make([]byte, 5)
			reply[0] = 0x4f
			binary.LittleEndian.PutUint32(reply[1:], code)
			if err := gsSecure.send(reply); err != nil {
				logConnectionError(account, roleName, loginCompletedAt, "gs_lockcode_reply", err)
				return
			}
		}
		for _, serverTime := range events.ping {
			reply := make([]byte, 9)
			reply[0] = 108 // c2s_ping
			binary.LittleEndian.PutUint32(reply[1:5], serverTime)
			binary.LittleEndian.PutUint32(reply[5:9], uint32(time.Since(processStartedAt)/time.Millisecond))
			_ = gsConn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if err := gsSecure.send(reply); err != nil {
				logConnectionError(account, roleName, loginCompletedAt, "gs_ping_reply", err)
				return
			}
			_ = gsConn.SetWriteDeadline(time.Time{})
		}
		for _, gameCodeType := range events.gameCode {
			value, ok := loginGameCodeValue(gameCodeType, account)
			if !ok {
				logLoginError(account, roleName, "gs_gamecode", fmt.Errorf("unsupported type=%d", gameCodeType))
				continue
			}
			reply := make([]byte, 6)
			reply[0] = 183 // c2s_retgamecode
			reply[1] = gameCodeType
			binary.LittleEndian.PutUint32(reply[2:], uint32(value))
			if err := gsSecure.send(reply); err != nil {
				logConnectionError(account, roleName, loginCompletedAt, "gs_gamecode_reply", err)
				return
			}
		}
		if events.syncEnd && !syncAckSent {
			if playerID == 0 {
				logLoginError(account, roleName, "gs_sync_ack", errors.New("PLAYER_ID_MISSING"))
				return
			}
			accountHash := md5.Sum([]byte(strings.ToLower(account)))
			hardwareID := binary.LittleEndian.Uint32(accountHash[:4])
			seed := binary.LittleEndian.Uint32(accountHash[4:8])
			syncAck := buildSyncEnd(playerID, hardwareID, 0, seed)
			if err := gsSecure.send(syncAck); err != nil {
				logConnectionError(account, roleName, loginCompletedAt, "gs_sync_ack", err)
				return
			}
			syncAckSent = true
			if loginCompletedAt.IsZero() {
				loginCompletedAt = time.Now()
				fmt.Printf("GAME_ENTER_OK account=%s role=%s evidence=sync_ack\n", account, roleName)
				fmt.Printf("LOGIN_OK account=%s role=%s\n", account, roleName)
			}
		}
		if events.loginEnd && loginCompletedAt.IsZero() {
			loginCompletedAt = time.Now()
			fmt.Printf("GAME_ENTER_OK account=%s role=%s evidence=login_end\n", account, roleName)
			fmt.Printf("LOGIN_OK account=%s role=%s\n", account, roleName)
		}
	}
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

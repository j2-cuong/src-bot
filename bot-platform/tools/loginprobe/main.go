package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const oldLoginPacketSize = 203

func loadLocalEnvironment() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(executable), "loginprobe.env"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || !strings.HasPrefix(key, "BOT_") || os.Getenv(key) != "" {
			continue
		}
		_ = os.Setenv(key, strings.TrimSpace(value))
	}
}

func oldLoginPacket(account, password string, gameVersion, bishopVersion int32) ([]byte, error) {
	account = strings.ToLower(strings.TrimSpace(account))
	if len(account) < 1 || len(account) > 31 {
		return nil, errors.New("ACCOUNT_LENGTH")
	}
	sum := md5.Sum([]byte(password))
	digest := hex.EncodeToString(sum[:])
	b := make([]byte, oldLoginPacketSize)
	b[0] = 32
	binary.LittleEndian.PutUint16(b[1:3], 202)
	binary.LittleEndian.PutUint32(b[3:7], 0x050000)
	copy(b[7:39], account)
	copy(b[39:103], digest)
	binary.LittleEndian.PutUint32(b[107:111], uint32(gameVersion))
	binary.LittleEndian.PutUint32(b[111:115], uint32(bishopVersion))
	return b, nil
}
func main() {
	loadLocalEnvironment()
	account, password := os.Getenv("BOT_ACCOUNT"), os.Getenv("BOT_PASSWORD")
	handshakeOnly := os.Getenv("BOT_HANDSHAKE_ONLY") == "1"
	if !handshakeOnly && (account == "" || password == "") {
		logLoginError(account, "", "config", errors.New("BOT_ACCOUNT and BOT_PASSWORD are required"))
		os.Exit(2)
	}
	port := 3517
	if v := os.Getenv("BOT_BISHOP_PORT"); v != "" {
		port, _ = strconv.Atoi(v)
	}
	var packet []byte
	if !handshakeOnly {
		var err error
		gameVersion := int32(79)
		bishopVersion := int32(3)
		if value := os.Getenv("BOT_GAME_PROTOCOL_VERSION"); value != "" {
			parsed, parseErr := strconv.ParseInt(value, 10, 32)
			if parseErr != nil {
				panic(parseErr)
			}
			gameVersion = int32(parsed)
		}
		packet, err = oldLoginPacket(account, password, gameVersion, bishopVersion)
		if err != nil {
			panic(err)
		}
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
	if handshakeOnly {
		fmt.Println("HANDSHAKE_OK service=bishop")
		return
	}
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if err = secure.send(packet); err != nil {
		logLoginError(account, "", "bishop_login_send", err)
		return
	}
	response, readErr := secure.recv()
	if readErr != nil {
		logLoginError(account, "", "bishop_login_recv", readErr)
		return
	}
	result, err := parseLoginResponse(response)
	if err != nil {
		logLoginError(account, "", "bishop_login_response", err)
		return
	}
	if result != 1 {
		logLoginError(account, "", "bishop_login", fmt.Errorf("result=%d", result))
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var roleName string
	var roleCount int
	for attempt := 0; attempt < 8; attempt++ {
		roleList, err := secure.recv()
		if err != nil {
			logLoginError(account, "", "role_list", err)
			return
		}
		if roleList[0] != 0x21 {
			continue
		}
		roleName, roleCount, err = parseFirstRole(roleList)
		if err != nil {
			logLoginError(account, "", "role_list", err)
			return
		}
		break
	}
	if roleName == "" {
		logLoginError(account, "", "role_select", fmt.Errorf("no role found (count=%d)", roleCount))
		return
	}
	digestBytes := md5.Sum([]byte(password))
	digest := hex.EncodeToString(digestBytes[:])
	encryptedRole := encryptRoleName(roleName, digest)
	reverseCrypt(encryptedRole)
	request := make([]byte, 9+len(encryptedRole))
	request[0] = 0x23
	binary.LittleEndian.PutUint32(request[5:9], uint32(len(encryptedRole)))
	copy(request[9:], encryptedRole)
	if err := secure.send(request); err != nil {
		logLoginError(account, roleName, "role_select_send", err)
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	gameNotice, err := secure.recv()
	if err != nil {
		logLoginError(account, roleName, "game_notice", err)
		return
	}
	if len(gameNotice) < 59 || gameNotice[0] != 0x23 {
		logLoginError(account, roleName, "game_notice", fmt.Errorf("invalid response bytes=%d", len(gameNotice)))
		return
	}
	ip := net.IP(gameNotice[53:57])
	gsPort := binary.LittleEndian.Uint16(gameNotice[57:59])
	gameResult := binary.LittleEndian.Uint32(gameNotice[33:37])
	if gameResult != 1 {
		logLoginError(account, roleName, "game_notice", fmt.Errorf("result=%d", gameResult))
		return
	}
	gsConn, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(int(gsPort))), 3*time.Second)
	if err != nil {
		logLoginError(account, roleName, "gs_connect", err)
		return
	}
	defer gsConn.Close()
	_ = gsConn.SetDeadline(time.Now().Add(8 * time.Second))
	gsSecure, err := acceptSecurity(gsConn)
	if err != nil {
		logLoginError(account, roleName, "gs_security", err)
		return
	}
	logicLogin := make([]byte, 19)
	logicLogin[0] = 0x42
	copy(logicLogin[1:17], gameNotice[37:53])
	logicLogin[18] = 79
	if err := gsSecure.send(logicLogin); err != nil {
		logLoginError(account, roleName, "gs_login_send", err)
		return
	}
	// The handshake deadline must not remain as the write deadline for the
	// server's later ping challenge, which normally arrives minutes later.
	_ = gsConn.SetWriteDeadline(time.Time{})
	fixedSizes, err := loadProtocolSizes(`D:\Soucre\dev_kiemthe\Sever\Gameserver\log\ptcstat.txt`)
	if err != nil {
		logLoginError(account, roleName, "gs_protocol_table", err)
		return
	}
	var playerID uint32
	var syncAckSent bool
	var loginCompletedAt time.Time
	processStartedAt := time.Now()
	var protocolStream gsProtocolStream
	holdSeconds := 0
	if value := os.Getenv("BOT_HOLD_SECONDS"); value != "" {
		holdSeconds, _ = strconv.Atoi(value)
	}
	for frame := 0; ; frame++ {
		_ = gsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		payload, recvErr := gsSecure.recv()
		if recvErr != nil {
			if ne, ok := recvErr.(net.Error); ok && ne.Timeout() {
				if holdSeconds > 0 && !loginCompletedAt.IsZero() && time.Since(loginCompletedAt) >= time.Duration(holdSeconds)*time.Second {
					return
				}
				frame--
				continue
			}
			if loginCompletedAt.IsZero() {
				logLoginError(account, roleName, "gs_recv", recvErr)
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
		}
		if events.loginEnd && loginCompletedAt.IsZero() {
			loginCompletedAt = time.Now()
			fmt.Printf("LOGIN_OK account=%s role=%s\n", account, roleName)
		}
		if holdSeconds > 0 && !loginCompletedAt.IsZero() && time.Since(loginCompletedAt) >= time.Duration(holdSeconds)*time.Second {
			return
		}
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

func parseLoginResponse(response []byte) (uint32, error) {
	if len(response) < 115 || response[0] != 0x20 {
		return 0, fmt.Errorf("invalid response bytes=%d", len(response))
	}
	param := binary.LittleEndian.Uint32(response[3:7])
	return param & 0xff, nil
}

func logLoginError(account, role, stage string, err error) {
	fmt.Fprintf(os.Stderr, "LOGIN_ERROR account=%s role=%s stage=%s error=%q\n", account, role, stage, clean(err))
}

func logDisconnected(account, role string, err error) {
	fmt.Fprintf(os.Stderr, "DISCONNECTED account=%s role=%s error=%q\n", account, role, clean(err))
}

func logConnectionError(account, role string, loginCompletedAt time.Time, stage string, err error) {
	if loginCompletedAt.IsZero() {
		logLoginError(account, role, stage, err)
		return
	}
	logDisconnected(account, role, err)
}

func parseFirstRole(payload []byte) (string, int, error) {
	if len(payload) < 11 || payload[0] != 0x21 {
		return "", 0, errors.New("ROLE_LIST_INVALID")
	}
	dataLength := int(binary.LittleEndian.Uint32(payload[1:5]))
	if dataLength < 1 || dataLength > len(payload)-10 {
		return "", 0, errors.New("ROLE_LIST_LENGTH_INVALID")
	}
	data := append([]byte(nil), payload[10:10+dataLength]...)
	reverseCrypt(data)
	count := int(data[0])
	if count == 0 {
		return "", 0, nil
	}
	if len(data) < 33 {
		return "", count, errors.New("ROLE_LIST_TRUNCATED")
	}
	name := data[1:33]
	if end := bytes.IndexByte(name, 0); end >= 0 {
		name = name[:end]
	}
	return string(name), count, nil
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

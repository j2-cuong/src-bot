package bishop

import (
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// BuildOldLoginPacket builds the legacy 203-byte Bishop login request.
func BuildOldLoginPacket(account, password string, gameVersion, bishopVersion int32) ([]byte, error) {
	account = strings.ToLower(strings.TrimSpace(account))
	if len(account) < 1 || len(account) > 31 {
		return nil, errors.New("ACCOUNT_LENGTH")
	}

	sum := md5.Sum([]byte(password))
	digest := hex.EncodeToString(sum[:])
	packet := make([]byte, OldLoginPacketSize)
	packet[0] = LoginProtocol
	binary.LittleEndian.PutUint16(packet[1:3], OldLoginPacketSize-1)
	binary.LittleEndian.PutUint32(packet[3:7], 0x050000)
	copy(packet[7:39], account)
	copy(packet[39:103], digest)
	binary.LittleEndian.PutUint32(packet[107:111], uint32(gameVersion))
	binary.LittleEndian.PutUint32(packet[111:115], uint32(bishopVersion))
	return packet, nil
}

// ParseLoginResponse returns the low-byte Bishop login result.
func ParseLoginResponse(response []byte) (uint32, error) {
	if len(response) < 115 || response[0] != LoginProtocol {
		return 0, fmt.Errorf("invalid response bytes=%d", len(response))
	}
	return binary.LittleEndian.Uint32(response[3:7]) & 0xff, nil
}

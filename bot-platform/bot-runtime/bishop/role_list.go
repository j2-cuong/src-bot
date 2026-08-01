package bishop

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const roleBaseInfoSize = 54

// ParseRoles decrypts a Bishop role-list response and returns every role name
// in server order.
func ParseRoles(payload []byte) ([]string, error) {
	if len(payload) < 11 || payload[0] != RoleListProtocol {
		return nil, errors.New("ROLE_LIST_INVALID")
	}

	dataLength := int(binary.LittleEndian.Uint32(payload[1:5]))
	if dataLength < 1 || dataLength > len(payload)-10 {
		return nil, errors.New("ROLE_LIST_LENGTH_INVALID")
	}
	data := append([]byte(nil), payload[10:10+dataLength]...)
	ReverseCrypt(data)

	count := int(data[0])
	if count == 0 {
		return []string{}, nil
	}
	if count > (len(data)-1)/roleBaseInfoSize {
		return nil, errors.New("ROLE_LIST_TRUNCATED")
	}
	roles := make([]string, 0, count)
	for index := 0; index < count; index++ {
		offset := 1 + index*roleBaseInfoSize
		name := data[offset : offset+32]
		if end := bytes.IndexByte(name, 0); end >= 0 {
			name = name[:end]
		}
		if len(name) == 0 {
			break
		}
		roles = append(roles, string(name))
	}
	return roles, nil
}

// ParseFirstRole decrypts a Bishop role-list response and returns its first
// role name and the reported role count.
func ParseFirstRole(payload []byte) (string, int, error) {
	roles, err := ParseRoles(payload)
	if err != nil {
		return "", 0, err
	}
	if len(roles) == 0 {
		return "", 0, nil
	}
	return roles[0], len(roles), nil
}

// ReverseCrypt applies the symmetric legacy role-data obfuscation in place.
func ReverseCrypt(data []byte) {
	key := uint32(len(data))
	words := len(data) / 4
	for remaining, offset := words, 0; remaining > 0; remaining, offset = remaining-1, offset+4 {
		key += uint32(remaining-1) + 778232422
		value := binary.LittleEndian.Uint32(data[offset : offset+4])
		binary.LittleEndian.PutUint32(data[offset:offset+4], value^key)
	}

	tail := len(data) % 4
	key ^= uint32(tail)
	for i := len(data) - tail; i < len(data); i++ {
		data[i] ^= byte(key & 0xaf)
		key >>= 8
	}
}

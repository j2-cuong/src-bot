package bishop

import (
	"bytes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
)

// BuildRoleSelectPacket encrypts a role name with the account password and
// wraps it in a Bishop select-role request.
func BuildRoleSelectPacket(roleName, password string) ([]byte, error) {
	sum := md5.Sum([]byte(password))
	return buildRoleSelectPacket(roleName, hex.EncodeToString(sum[:]), rand.Reader)
}

// BuildRoleSelectPacketWithDigest is useful when the caller already stores
// the lower-case hexadecimal MD5 password digest used by the legacy client.
func BuildRoleSelectPacketWithDigest(roleName, passwordDigest string) ([]byte, error) {
	return buildRoleSelectPacket(roleName, passwordDigest, rand.Reader)
}

func buildRoleSelectPacket(roleName, passwordDigest string, random io.Reader) ([]byte, error) {
	if len(roleName) < 1 || len(roleName) > 31 || bytes.IndexByte([]byte(roleName), 0) >= 0 {
		return nil, errors.New("ROLE_NAME_LENGTH_INVALID")
	}
	if len(passwordDigest) != md5.Size*2 {
		return nil, errors.New("PASSWORD_DIGEST_INVALID")
	}
	if _, err := hex.DecodeString(passwordDigest); err != nil {
		return nil, errors.New("PASSWORD_DIGEST_INVALID")
	}

	encryptedRole, err := encryptRoleName(roleName, passwordDigest, random)
	if err != nil {
		return nil, err
	}
	ReverseCrypt(encryptedRole)

	packet := make([]byte, 9+len(encryptedRole))
	packet[0] = SelectRoleProtocol
	binary.LittleEndian.PutUint32(packet[5:9], uint32(len(encryptedRole)))
	copy(packet[9:], encryptedRole)
	return packet, nil
}

func encryptRoleName(roleName, passwordDigest string, random io.Reader) ([]byte, error) {
	key := append([]byte(nil), []byte("JxOnLiNeKinGSofT")[:16]...)
	for i := len(passwordDigest) - 1; i >= 0; i-- {
		key[(-i)&0xf] |= ^passwordDigest[i]
	}

	in := []byte(roleName)
	padding := (8 - ((len(in) + 10) % 8)) % 8
	plain := make([]byte, padding+3+len(in)+7)
	if _, err := io.ReadFull(random, plain); err != nil {
		return nil, err
	}
	plain[0] = plain[0]&0xf8 | byte(padding)
	copy(plain[padding+3:], in)
	clear(plain[len(plain)-7:])
	return qqEncrypt(plain, key), nil
}

func qqEncrypt(plain, key []byte) []byte {
	out := make([]byte, len(plain))
	previousPlain := make([]byte, 8)
	previousCipher := make([]byte, 8)
	for offset := 0; offset < len(plain); offset += 8 {
		block := append([]byte(nil), plain[offset:offset+8]...)
		for i := range block {
			block[i] ^= previousCipher[i]
		}
		cipher := teaEncrypt(block, key)
		for i := range cipher {
			cipher[i] ^= previousPlain[i]
		}
		copy(out[offset:], cipher)
		previousPlain = block
		previousCipher = cipher
	}
	return out
}

func teaEncrypt(block, key []byte) []byte {
	v0 := binary.BigEndian.Uint32(block[:4])
	v1 := binary.BigEndian.Uint32(block[4:])
	k0 := binary.BigEndian.Uint32(key[0:4])
	k1 := binary.BigEndian.Uint32(key[4:8])
	k2 := binary.BigEndian.Uint32(key[8:12])
	k3 := binary.BigEndian.Uint32(key[12:16])
	var sum uint32
	for range 16 {
		sum += 0x9e3779b9
		v0 += ((v1 >> 5) + k1) ^ ((v1 << 4) + k0) ^ (sum + v1)
		v1 += ((v0 >> 5) + k3) ^ ((v0 << 4) + k2) ^ (sum + v0)
	}
	out := make([]byte, 8)
	binary.BigEndian.PutUint32(out[:4], v0)
	binary.BigEndian.PutUint32(out[4:], v1)
	return out
}

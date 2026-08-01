package main

import (
	"crypto/rand"
	"encoding/binary"
)

func reverseCrypt(data []byte) {
	key := uint32(len(data))
	words := len(data) / 4
	for remaining, offset := words, 0; remaining > 0; remaining, offset = remaining-1, offset+4 {
		key += uint32(remaining-1) + 778232422
		binary.LittleEndian.PutUint32(data[offset:offset+4], binary.LittleEndian.Uint32(data[offset:offset+4])^key)
	}
	tail := len(data) % 4
	key ^= uint32(tail)
	for i := len(data) - tail; i < len(data); i++ {
		data[i] ^= byte(key & 0xaf)
		key >>= 8
	}
}

func encryptRoleName(roleName, passwordDigest string) []byte {
	key := []byte("JxOnLiNeKinGSofT")
	key = append([]byte(nil), key[:16]...)
	for i := len(passwordDigest) - 1; i >= 0; i-- {
		key[(-i)&0xf] |= ^passwordDigest[i]
	}
	in := []byte(roleName)
	padding := (8 - ((len(in) + 10) % 8)) % 8
	plain := make([]byte, padding+3+len(in)+7)
	if _, err := rand.Read(plain); err != nil {
		panic(err)
	}
	plain[0] = plain[0]&0xf8 | byte(padding)
	copy(plain[padding+3:], in)
	clear(plain[len(plain)-7:])
	return qqEncrypt(plain, key)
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

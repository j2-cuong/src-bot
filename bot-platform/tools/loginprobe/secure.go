package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
)

const securityKeyPayloadSize = 42

type securityStream struct {
	conn    net.Conn
	sendKey uint32
	recvKey uint32
}

func acceptSecurity(conn net.Conn) (*securityStream, error) {
	payload, err := readFrame(conn)
	if err != nil {
		return nil, err
	}
	if len(payload) != securityKeyPayloadSize || payload[0] != 0x20 || payload[1] != 0 {
		return nil, errors.New("SECURITY_HANDSHAKE_INVALID")
	}
	return &securityStream{
		conn:    conn,
		sendKey: decodeHandshakeKey(binary.LittleEndian.Uint32(payload[8:12])),
		recvKey: decodeHandshakeKey(binary.LittleEndian.Uint32(payload[17:21])),
	}, nil
}

func decodeHandshakeKey(value uint32) uint32 {
	value = ^((value ^ 0x2e6d23cf) + 0xd192dc67)
	return value>>24 | value<<24 | value&0x00ffff00
}

func (s *securityStream) send(payload []byte) error {
	encoded := append([]byte(nil), payload...)
	cryptBuffer(encoded, &s.sendKey)
	frame := make([]byte, len(encoded)+2)
	binary.LittleEndian.PutUint16(frame, uint16(len(frame)))
	copy(frame[2:], encoded)
	_, err := s.conn.Write(frame)
	return err
}

func (s *securityStream) recv() ([]byte, error) {
	payload, err := readFrame(s.conn)
	if err != nil {
		return nil, err
	}
	cryptBuffer(payload, &s.recvKey)
	return payload, nil
}

func readFrame(reader io.Reader) ([]byte, error) {
	header := make([]byte, 2)
	if _, err := io.ReadFull(reader, header); err != nil {
		return nil, err
	}
	size := int(binary.LittleEndian.Uint16(header))
	if size < 2 || size > 65535 {
		return nil, errors.New("SECURITY_FRAME_LENGTH_INVALID")
	}
	payload := make([]byte, size-2)
	_, err := io.ReadFull(reader, payload)
	return payload, err
}

func cryptBuffer(payload []byte, key *uint32) {
	state := *key
	words := len(payload) / 4
	for remaining, offset := words, 0; remaining > 0; remaining, offset = remaining-1, offset+4 {
		state = publicKeys[(remaining-1+int(state))%len(publicKeys)] + 0x2e6d23c1
		binary.LittleEndian.PutUint32(payload[offset:offset+4], binary.LittleEndian.Uint32(payload[offset:offset+4])^state)
	}
	tail := len(payload) % 4
	state ^= publicKeys[tail%len(publicKeys)]
	for i := len(payload) - tail; i < len(payload); i++ {
		payload[i] ^= byte(state)
		state >>= 8
	}
}

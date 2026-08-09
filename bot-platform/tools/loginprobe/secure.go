package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

const securityKeyPayloadSize = 42

// Keep the common case allocation-free without retaining a rare near-64 KiB
// frame for the lifetime of every bot session.
const maxReusableSecurityPayload = 16 * 1024

var errSecurityStreamClosed = errors.New("SECURITY_STREAM_CLOSED")

type securityStream struct {
	conn    net.Conn
	sendKey uint32
	recvKey uint32

	// sendBuffer is only touched by the caller's write serialization. recv* is
	// resumed across read-deadline timeouts so a timeout cannot discard a
	// partially read frame.
	sendBuffer       []byte
	recvBuffer       []byte
	recvHeader       [2]byte
	recvHeaderBytes  int
	recvPayloadBytes int
	recvFrameStarted int64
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
	if s == nil || s.conn == nil {
		return errSecurityStreamClosed
	}
	if len(payload) > 0xffff-2 {
		return errors.New("SECURITY_FRAME_LENGTH_INVALID")
	}
	frameSize := len(payload) + 2
	frame := s.sendBuffer
	if cap(frame) < frameSize {
		frame = make([]byte, frameSize)
	} else {
		frame = frame[:frameSize]
	}
	binary.LittleEndian.PutUint16(frame, uint16(len(frame)))
	copy(frame[2:], payload)
	cryptBuffer(frame[2:], &s.sendKey)
	err := writeFull(s.conn, frame)
	if cap(frame) <= maxReusableSecurityPayload {
		s.sendBuffer = frame[:0]
	} else {
		s.sendBuffer = nil
	}
	return err
}

func (s *securityStream) recv() ([]byte, error) {
	if s == nil || s.conn == nil {
		return nil, errSecurityStreamClosed
	}
	for s.recvHeaderBytes < len(s.recvHeader) {
		n, err := s.conn.Read(s.recvHeader[s.recvHeaderBytes:])
		if n > 0 && s.recvFrameStarted == 0 {
			s.recvFrameStarted = time.Now().UnixNano()
		}
		s.recvHeaderBytes += n
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, io.ErrNoProgress
		}
	}

	size := int(binary.LittleEndian.Uint16(s.recvHeader[:]))
	if size < 2 || size > 65535 {
		s.resetReceiveFrame()
		return nil, errors.New("SECURITY_FRAME_LENGTH_INVALID")
	}
	payloadSize := size - 2
	if s.recvPayloadBytes == 0 {
		if cap(s.recvBuffer) < payloadSize {
			s.recvBuffer = make([]byte, payloadSize)
		} else {
			s.recvBuffer = s.recvBuffer[:payloadSize]
		}
	}
	for s.recvPayloadBytes < payloadSize {
		n, err := s.conn.Read(s.recvBuffer[s.recvPayloadBytes:payloadSize])
		if n > 0 && s.recvFrameStarted == 0 {
			s.recvFrameStarted = time.Now().UnixNano()
		}
		s.recvPayloadBytes += n
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, io.ErrNoProgress
		}
	}
	cryptBuffer(s.recvBuffer, &s.recvKey)
	payload := s.recvBuffer
	s.resetReceiveFrame()
	return payload, nil
}

func (s *securityStream) resetReceiveFrame() {
	s.recvHeaderBytes = 0
	s.recvPayloadBytes = 0
	s.recvFrameStarted = 0
	if cap(s.recvBuffer) > maxReusableSecurityPayload {
		s.recvBuffer = nil
	}
}

func (s *securityStream) partialFrameAge(now time.Time) time.Duration {
	if s == nil || s.recvHeaderBytes == 0 && s.recvPayloadBytes == 0 {
		return 0
	}
	if s.recvFrameStarted == 0 {
		s.recvFrameStarted = now.UnixNano()
		return time.Nanosecond
	}
	started := time.Unix(0, s.recvFrameStarted)
	age := now.Sub(started)
	if age <= 0 {
		return time.Nanosecond
	}
	return age
}

func readFrame(reader io.Reader) ([]byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := int(binary.LittleEndian.Uint16(header[:]))
	if size < 2 || size > 65535 {
		return nil, errors.New("SECURITY_FRAME_LENGTH_INVALID")
	}
	payload := make([]byte, size-2)
	_, err := io.ReadFull(reader, payload)
	return payload, err
}

func writeFull(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		written, err := writer.Write(data)
		if written > 0 {
			data = data[written:]
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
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

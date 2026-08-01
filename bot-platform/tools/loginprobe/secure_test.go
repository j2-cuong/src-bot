package main

import (
	"bytes"
	"encoding/hex"
	"net"
	"testing"
	"time"
)

func TestAcceptSecuritySample(t *testing.T) {
	raw, err := hex.DecodeString("2c002000cdcdcdcdcdcdc5027ad9cdcdcdcdcd3ccae687cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := acceptSecurity(&memoryConn{Reader: bytes.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if stream.sendKey == 0 || stream.recvKey == 0 || stream.sendKey == stream.recvKey {
		t.Fatalf("unexpected session keys: %08x %08x", stream.sendKey, stream.recvKey)
	}
}

type memoryConn struct{ *bytes.Reader }

func (m *memoryConn) Write([]byte) (int, error)        { return 0, nil }
func (m *memoryConn) Close() error                     { return nil }
func (m *memoryConn) LocalAddr() net.Addr              { return nil }
func (m *memoryConn) RemoteAddr() net.Addr             { return nil }
func (m *memoryConn) SetDeadline(time.Time) error      { return nil }
func (m *memoryConn) SetReadDeadline(time.Time) error  { return nil }
func (m *memoryConn) SetWriteDeadline(time.Time) error { return nil }

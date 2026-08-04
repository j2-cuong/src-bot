package gsteam

import (
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestParseCreateResult(t *testing.T) {
	payload := make([]byte, 8)
	payload[0] = ProtocolS2C
	payload[3] = SyncCreateOK
	gsprotocol.PutU32(payload, 4, 77)

	result, ok := ParseCreateResult(payload)
	if !ok || result.TeamID != 77 {
		t.Fatalf("result = %+v, ok = %v, want TeamID 77", result, ok)
	}
}

func TestParseCreateResultRejectsMissingTeamID(t *testing.T) {
	for _, payload := range [][]byte{make([]byte, 7), make([]byte, 8)} {
		if result, ok := ParseCreateResult(payload); ok {
			t.Fatalf("payload length %d parsed as %+v", len(payload), result)
		}
	}
}

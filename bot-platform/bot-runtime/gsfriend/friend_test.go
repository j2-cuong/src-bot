package gsfriend

import (
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestBuildApplyMatchesNativeDynamicLayout(t *testing.T) {
	packet := BuildApply(0x12345678, "xin ket ban")
	if packet[0] != ProtocolApplyC2S {
		t.Fatalf("protocol = %d, want %d", packet[0], ProtocolApplyC2S)
	}
	if got := gsprotocol.U16(packet, 1); int(got) != len(packet)-1 {
		t.Fatalf("wLength = %d, packet bytes = %d", got, len(packet))
	}
	if got := gsprotocol.U32(packet, 3); got != 0x12345678 {
		t.Fatalf("target npc id = %#x", got)
	}
	if got := string(packet[7:]); got != "xin ket ban" {
		t.Fatalf("message = %q", got)
	}
}

func TestParseRequestAndBuildAccept(t *testing.T) {
	payload := make([]byte, 421)
	payload[0] = ProtocolApplyS2C
	gsprotocol.PutU32(payload, 1, 77)
	gsprotocol.PutCString(payload, 5, nameSize, "HoangDung")
	gsprotocol.PutCString(payload, 5+nameSize, maxSentenceSize, "PT1")

	request, ok := ParseRequest(payload)
	if !ok || request.SourcePlayerIndex != 77 || request.SourceName != "HoangDung" || request.Message != "PT1" {
		t.Fatalf("request = %+v, ok = %v", request, ok)
	}
	accept := BuildAccept(request.SourcePlayerIndex)
	if len(accept) != 5 || accept[0] != ProtocolAcceptC2S || gsprotocol.U32(accept, 1) != 77 {
		t.Fatalf("accept = %x", accept)
	}
}

func TestParseAdded(t *testing.T) {
	payload := make([]byte, 41)
	payload[0] = ProtocolAddedS2C
	gsprotocol.PutU32(payload, 1, 101)
	gsprotocol.PutU32(payload, 5, 7)
	gsprotocol.PutCString(payload, 9, nameSize, "QuachTinh")

	added, ok := ParseAdded(payload)
	if !ok || added.PlayerID != 101 || added.PlayerIndex != 7 || added.Name != "QuachTinh" {
		t.Fatalf("added = %+v, ok = %v", added, ok)
	}
}

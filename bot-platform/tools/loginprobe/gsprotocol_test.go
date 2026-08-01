package main

import (
	"encoding/binary"
	"testing"
)

func TestInspectGSProtocols(t *testing.T) {
	payload := make([]byte, 50+5+5+1)
	payload[0] = 68
	binary.LittleEndian.PutUint32(payload[1:5], 23450)
	payload[50] = 88
	binary.LittleEndian.PutUint32(payload[51:55], 0x11223344)
	payload[55] = 130
	binary.LittleEndian.PutUint32(payload[56:60], 0x55667788)
	payload[60] = 67
	events, err := inspectGSProtocols(payload, map[byte]int{67: 1, 68: 50, 88: 5, 130: 5})
	if err != nil {
		t.Fatal(err)
	}
	if events.playerID != 23450 || !events.syncEnd || len(events.lockCode) != 1 || len(events.ping) != 1 {
		t.Fatalf("unexpected events: %+v", events)
	}
}

func TestGSProtocolStreamKeepsPartialPacket(t *testing.T) {
	packet := make([]byte, 17)
	packet[0] = 79
	ping := make([]byte, 5)
	ping[0] = 130
	binary.LittleEndian.PutUint32(ping[1:], 0x11223344)
	stream := gsProtocolStream{}
	first := append(append([]byte{}, packet...), ping[:1]...)
	events, err := stream.feed(first, map[byte]int{79: 17, 130: 5})
	if err != nil || len(events.ping) != 0 {
		t.Fatalf("unexpected first feed: events=%+v err=%v", events, err)
	}
	events, err = stream.feed(ping[1:], map[byte]int{79: 17, 130: 5})
	if err != nil || len(events.ping) != 1 || events.ping[0] != 0x11223344 {
		t.Fatalf("unexpected second feed: events=%+v err=%v", events, err)
	}
}

func TestGSProtocolStreamParsesManyPacketsFromOneRecv(t *testing.T) {
	first := append([]byte{79}, make([]byte, 16)...)
	second := append([]byte{79}, make([]byte, 16)...)
	ping := make([]byte, 5)
	ping[0] = 130
	binary.LittleEndian.PutUint32(ping[1:], 0xaabbccdd)

	stream := gsProtocolStream{}
	payload := append(append(first, second...), ping...)
	events, err := stream.feed(payload, map[byte]int{79: 17, 130: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(events.ping) != 1 || events.ping[0] != 0xaabbccdd || len(stream.buffer) != 0 {
		t.Fatalf("unexpected parse result: events=%+v buffered=%d", events, len(stream.buffer))
	}
}

func TestGSProtocolStreamKeepsPartialDynamicPacket(t *testing.T) {
	// wLength excludes the one-byte protocol type.
	dynamic := []byte{195, 4, 0, 0x11, 0x22}
	ping := []byte{130, 0x78, 0x56, 0x34, 0x12}
	stream := gsProtocolStream{}

	events, err := stream.feed(dynamic[:3], map[byte]int{130: 5})
	if err != nil || len(events.ping) != 0 {
		t.Fatalf("unexpected first feed: events=%+v err=%v", events, err)
	}
	events, err = stream.feed(append(dynamic[3:], ping...), map[byte]int{130: 5})
	if err != nil || len(events.ping) != 1 || events.ping[0] != 0x12345678 {
		t.Fatalf("unexpected second feed: events=%+v err=%v", events, err)
	}
}

func TestGSProtocolStreamHandlesOneByteMarkerAtRecvBoundary(t *testing.T) {
	stream := gsProtocolStream{}
	fixed := map[byte]int{103: 5, 130: 5, 205: 1}

	events, err := stream.feed([]byte{205}, fixed)
	if err != nil || len(events.ping) != 0 || len(stream.buffer) != 0 {
		t.Fatalf("unexpected marker feed: events=%+v buffered=%d err=%v", events, len(stream.buffer), err)
	}
	payload := []byte{103, 1, 2, 3, 4, 130, 0x44, 0x33, 0x22, 0x11}
	events, err = stream.feed(payload, fixed)
	if err != nil || len(events.ping) != 1 || events.ping[0] != 0x11223344 {
		t.Fatalf("unexpected following feed: events=%+v err=%v", events, err)
	}
}

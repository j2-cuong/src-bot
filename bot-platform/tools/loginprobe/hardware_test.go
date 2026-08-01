package main

import (
	"encoding/binary"
	"testing"
)

func TestSyncEndPassesServerVerification(t *testing.T) {
	const playerID = 23450
	const hardwareID = 0x12345678
	const timestamp = 0x10203040
	const seed = 0x55667788
	packet := buildSyncEnd(playerID, hardwareID, timestamp, seed)
	if len(packet) != 17 || packet[0] != 0x43 {
		t.Fatalf("invalid packet layout: %x", packet)
	}
	mask := uint32(playerID&0xffff) * uint32(playerID&0xffff)
	var values [4]uint32
	for i := range values {
		mask = hardwareRand(mask)
		values[i] = binary.LittleEndian.Uint32(packet[1+i*4:5+i*4]) ^ mask
	}
	enc1 := hardwareRand(values[2] ^ 0x20080612)
	enc2 := hardwareRand(enc1)
	enc3 := hardwareRand(enc2)
	decodedHardware := values[0] ^ enc1
	decodedTime := values[3] ^ enc2
	if values[1] != decodedHardware^decodedTime^enc3 {
		t.Fatal("server checksum would reject packet")
	}
	if decodedHardware != hardwareID || decodedTime != timestamp {
		t.Fatalf("decoded values differ: %08x %08x", decodedHardware, decodedTime)
	}
}

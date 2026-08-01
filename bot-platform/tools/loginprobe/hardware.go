package main

import "encoding/binary"

func buildSyncEnd(playerID, hardwareID, timestamp, seed uint32) []byte {
	enc1 := hardwareRand(seed ^ 0x20080612)
	enc2 := hardwareRand(enc1)
	enc3 := hardwareRand(enc2)
	values := [4]uint32{
		hardwareID ^ enc1,
		hardwareID ^ timestamp ^ enc3,
		seed,
		timestamp ^ enc2,
	}
	mask := (playerID & 0xffff) * (playerID & 0xffff)
	packet := make([]byte, 17)
	packet[0] = 0x43
	for i := range values {
		mask = hardwareRand(mask)
		binary.LittleEndian.PutUint32(packet[1+i*4:5+i*4], values[i]^mask)
	}
	return packet
}

func hardwareRand(seed uint32) uint32 {
	hi := (((seed>>16)^(seed&0xffff))*65497 + 5242801) & 0xffff
	lo := ((seed&0xffff)*65497 + 5242801) & 0xffff
	return hi<<16 | lo
}

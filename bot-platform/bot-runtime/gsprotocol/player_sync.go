package gsprotocol

import "fmt"

const (
	// PLAYER_SYNC is packed to one byte. The dynamic guild title starts here.
	PlayerSyncFixedPrefixSize = 39
	maximumPlayerPKMode       = uint8(4)
)

// PlayerSync is the authoritative player relation prefix carried by opcode 74.
type PlayerSync struct {
	NpcID             uint32
	PKMode            uint8
	PKModeKnown       bool
	FightMode         bool
	KinID             uint32
	TongID            uint32
	UnionID           uint32
	OrganizationKnown bool
}

// ParsePlayerSync parses the fixed PLAYER_SYNC prefix and validates its dynamic
// wLength framing. The trailing guild title is intentionally ignored.
func ParsePlayerSync(payload []byte) (PlayerSync, error) {
	if len(payload) < 3 {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player sync size=%d, want at least 3", len(payload))
	}
	if payload[0] != S2CSyncplayer {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player sync protocol=%d", payload[0])
	}
	declared := 1 + int(U16(payload, 1))
	if declared != len(payload) {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player sync declared=%d, actual=%d", declared, len(payload))
	}
	if declared < PlayerSyncFixedPrefixSize {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player sync size=%d, want at least %d", declared, PlayerSyncFixedPrefixSize)
	}

	npcID := U32(payload, 3)
	if npcID == 0 {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player sync npc id is zero")
	}
	flags := U8(payload, 14)
	mode := flags & 0x07
	return PlayerSync{
		NpcID:             npcID,
		PKMode:            mode,
		PKModeKnown:       mode <= maximumPlayerPKMode,
		FightMode:         flags&0x08 != 0,
		KinID:             U32(payload, 22),
		TongID:            U32(payload, 26),
		UnionID:           U32(payload, 30),
		OrganizationKnown: true,
	}, nil
}

// [FIX_PLAYER_MINI_PK 2026-09-08] Client cập nhật PK/FightMode từ cả ba gói
// PLAYER_NORMAL_SYNC (kprotocolmgr.cpp:2487); chúng không mang tộc/bang.
func ParsePlayerNormalSync(payload []byte) (PlayerSync, error) {
	if len(payload) == 0 {
		return PlayerSync{}, fmt.Errorf("gsprotocol: empty player normal sync")
	}
	size := 0
	switch payload[0] {
	case S2CSyncplayermin:
		size = 7
	case S2CSyncplayermin2:
		size = 11
	case S2CSyncplayermin3:
		size = 22
	}
	if size == 0 || len(payload) != size {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player normal sync protocol=%d size=%d", payload[0], len(payload))
	}
	id := U32(payload, 1)
	if id == 0 {
		return PlayerSync{}, fmt.Errorf("gsprotocol: player normal sync npc id is zero")
	}
	flags := payload[6]
	mode := flags & 0x07
	return PlayerSync{NpcID: id, PKMode: mode, PKModeKnown: mode <= maximumPlayerPKMode,
		FightMode: flags&0x08 != 0}, nil
}

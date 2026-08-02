package gsworld

import (
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestEntityByPlayerIDSurvivesMiniSync(t *testing.T) {
	const (
		npcID    uint32 = 0x10203040
		playerID uint32 = 0x00543210
		initialX uint32 = 123456
		initialY uint32 = 234567
		updatedX uint32 = 345678
		updatedY uint32 = 456789
	)

	world := NewWorld()
	full := make([]byte, 46)
	full[0] = ProtocolSyncNpc
	gsprotocol.PutU32(full, 3, npcID)
	gsprotocol.PutU16(full, 11, 1) // NPCKIND::kind_player
	gsprotocol.PutU32(full, 30, initialX<<6)
	gsprotocol.PutU32(full, 34, initialY<<6)
	gsprotocol.PutU32(full, 42, playerID)

	if !world.Apply(gsprotocol.Packet{Protocol: ProtocolSyncNpc, Payload: full}) {
		t.Fatal("full NPC sync was not handled")
	}
	entity, ok := world.EntityByPlayerID(playerID)
	if !ok {
		t.Fatalf("player %d was not mapped to an NPC entity", playerID)
	}
	if entity.ID != npcID || entity.PlayerID != playerID {
		t.Fatalf("unexpected entity identity: got ID=%d PlayerID=%d", entity.ID, entity.PlayerID)
	}
	if entity.Position != (Position{X: int32(initialX), Y: int32(initialY)}) {
		t.Fatalf("unexpected full-sync position: got %+v", entity.Position)
	}

	mini := make([]byte, 17)
	mini[0] = ProtocolSyncNpcMin
	gsprotocol.PutU32(mini, 1, npcID)
	gsprotocol.PutU32(mini, 5, updatedX<<4)
	gsprotocol.PutU32(mini, 9, updatedY<<6|7)
	gsprotocol.PutU16(mini, 13, 0xfff4) // -12 as a signed 16-bit delta.
	gsprotocol.PutU16(mini, 15, 34)

	if !world.Apply(gsprotocol.Packet{Protocol: ProtocolSyncNpcMin, Payload: mini}) {
		t.Fatal("mini NPC sync was not handled")
	}
	entity, ok = world.EntityByPlayerID(playerID)
	if !ok {
		t.Fatalf("player mapping was lost after mini sync")
	}
	if entity.ID != npcID || entity.PlayerID != playerID {
		t.Fatalf("mini sync overwrote identity: got ID=%d PlayerID=%d", entity.ID, entity.PlayerID)
	}
	if entity.Position != (Position{X: int32(updatedX), Y: int32(updatedY)}) {
		t.Fatalf("unexpected mini-sync position: got %+v", entity.Position)
	}
	if entity.DeltaX != -12 || entity.DeltaY != 34 || entity.Doing != 7 {
		t.Fatalf("unexpected mini-sync movement: dx=%d dy=%d doing=%d", entity.DeltaX, entity.DeltaY, entity.Doing)
	}
}

func TestNpcRemoveClearsPlayerMapping(t *testing.T) {
	const (
		npcID    uint32 = 1001
		playerID uint32 = 2002
	)

	world := NewWorld()
	full := make([]byte, 46)
	full[0] = ProtocolSyncNpc
	gsprotocol.PutU32(full, 3, npcID)
	gsprotocol.PutU16(full, 11, 1)
	gsprotocol.PutU32(full, 42, playerID)
	world.Apply(gsprotocol.Packet{Protocol: ProtocolSyncNpc, Payload: full})

	remove := make([]byte, 5)
	remove[0] = ProtocolNpcRemove
	gsprotocol.PutU32(remove, 1, npcID)
	world.Apply(gsprotocol.Packet{Protocol: ProtocolNpcRemove, Payload: remove})

	if _, ok := world.EntityByPlayerID(playerID); ok {
		t.Fatalf("player %d still resolves after NPC %d was removed", playerID, npcID)
	}
}

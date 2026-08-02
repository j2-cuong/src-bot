package botbehavior

import (
	"bytes"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

type captureSender struct {
	packets [][]byte
}

func (s *captureSender) Send(packet []byte) error {
	s.packets = append(s.packets, append([]byte(nil), packet...))
	return nil
}

// runPackets returns the run commands captured so far, ignoring mount packets.
func (s *captureSender) runPackets() [][]byte {
	result := make([][]byte, 0, len(s.packets))
	for _, packet := range s.packets {
		if len(packet) > 0 && packet[0] == gsmove.ProtocolRun {
			result = append(result, packet)
		}
	}
	return result
}

func TestFollowLeaderSameMapWithoutTerrainSendsDirectRun(t *testing.T) {
	const (
		mapID          = 4
		selfNPCID      = 100
		leaderNPCID    = 200
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	config.FollowSpacing = 0
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1)
	bot.team.teamID = 1
	bot.team.leaderID = leaderPlayerID
	bot.team.members = []gsteam.Member{{PlayerID: leaderPlayerID, MapID: mapID, Name: "Administrator", Online: true}}

	bot.Handle(worldPacket(mapID, mapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 2600, 1000), now)

	if !bot.follower.Tick(now) {
		t.Fatal("follower did not take control while in a team")
	}
	bot.mover.Tick(now)

	runs := sender.runPackets()
	if len(runs) != 1 {
		t.Fatalf("sent %d run packets, want exactly one", len(runs))
	}
	// The bot stops FollowDistance short of the captain, on its own side.
	wantX := int32(2600 - config.FollowDistance)
	want := gsmove.BuildRun(0, 0, wantX, 1000)
	if !bytes.Equal(runs[0], want) {
		t.Fatalf("run packet = %v, want %v", runs[0], want)
	}
}

func TestFollowLeaderStaysPutWhenAlreadyInRange(t *testing.T) {
	const (
		mapID          = 4
		selfNPCID      = 100
		leaderNPCID    = 200
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1)
	bot.team.teamID = 1
	bot.team.leaderID = leaderPlayerID
	bot.team.members = []gsteam.Member{{PlayerID: leaderPlayerID, MapID: mapID, Name: "Administrator", Online: true}}

	bot.Handle(worldPacket(mapID, mapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 1100, 1000), now)

	bot.follower.Tick(now)
	bot.mover.Tick(now)

	if runs := sender.runPackets(); len(runs) != 0 {
		t.Fatalf("sent %d run packets while already in range, want none", len(runs))
	}
}

func TestTeleportDialogSelectsMatchingLeaderWithZeroBasedIndex(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(DefaultConfig(), botlog.New("test", "follower", false), sender, nil, nil, "follower", 1)
	bot.follower.phase = phaseUsedItem
	bot.follower.phaseSince = now
	bot.follower.dialogLeader = "Administrator"

	content := []byte("Choose teammate|Other[Online]|Administrator[Online]|Close")
	payload := make([]byte, 13+len(content))
	payload[0] = gsitem.ProtocolUIScript
	payload[3] = gsitem.UISelectDialog
	payload[4] = 3
	payload[5] = 0
	payload[6] = 1
	gsprotocol.PutU16(payload, 11, uint16(len(content)))
	copy(payload[13:], content)

	bot.Handle(gsprotocol.Packet{Protocol: gsitem.ProtocolUIScript, Payload: payload}, now)

	want := gsitem.BuildSelectUI(1, 0, 0, 0)
	if len(sender.packets) != 1 {
		t.Fatalf("sent %d packets, want one dialog selection", len(sender.packets))
	}
	if !bytes.Equal(sender.packets[0], want) {
		t.Fatalf("selection packet = %v, want %v", sender.packets[0], want)
	}
	if bot.follower.phase != phaseDialogAnswered {
		t.Fatalf("phase = %v, want phaseDialogAnswered", bot.follower.phase.name())
	}
}

func TestMapChangeAfterTeleportRemountsAndForgetsLeaderPosition(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(DefaultConfig(), botlog.New("test", "follower", false), sender, nil, nil, "follower", 1)
	bot.team.teamID = 1
	bot.team.leaderID = 1
	bot.team.members = []gsteam.Member{{PlayerID: 1, MapID: 24, Name: "Administrator", Online: true}}
	bot.follower.phase = phaseDialogAnswered
	bot.follower.phaseSince = now
	bot.follower.hasLeaderPos = true

	bot.Handle(worldPacket(24, 24), now.Add(3*time.Second))

	if bot.follower.phase != phaseIdle {
		t.Fatalf("phase = %v after arriving, want phaseIdle", bot.follower.phase.name())
	}
	if bot.follower.hasLeaderPos {
		t.Fatal("stale captain position from the previous map was kept")
	}
	want := gsmove.BuildRide(true)
	if len(sender.packets) != 1 || !bytes.Equal(sender.packets[0], want) {
		t.Fatalf("packets = %v, want a single mount request %v", sender.packets, want)
	}
}

func worldPacket(templateID, subWorldID int32) gsprotocol.Packet {
	payload := make([]byte, 34)
	payload[0] = gsworld.ProtocolSyncWorld
	gsprotocol.PutI32(payload, 1, templateID)
	gsprotocol.PutI32(payload, 5, subWorldID)
	return gsprotocol.Packet{Protocol: gsworld.ProtocolSyncWorld, Payload: payload}
}

func currentPlayerPacket(npcID uint32) gsprotocol.Packet {
	payload := make([]byte, 5)
	payload[0] = gsworld.ProtocolSyncCurPlayer
	gsprotocol.PutU32(payload, 1, npcID)
	return gsprotocol.Packet{Protocol: gsworld.ProtocolSyncCurPlayer, Payload: payload}
}

func playerNPCPacket(npcID, playerID uint32, x, y int32) gsprotocol.Packet {
	payload := make([]byte, 46)
	payload[0] = gsworld.ProtocolSyncNpc
	gsprotocol.PutU32(payload, 3, npcID)
	gsprotocol.PutU16(payload, 11, 1)
	gsprotocol.PutU32(payload, 30, uint32(x)<<6)
	gsprotocol.PutU32(payload, 34, uint32(y)<<6)
	gsprotocol.PutU32(payload, 42, playerID)
	return gsprotocol.Packet{Protocol: gsworld.ProtocolSyncNpc, Payload: payload}
}

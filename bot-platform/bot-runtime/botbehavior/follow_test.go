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

func (s *captureSender) protocolPackets(protocol uint8) [][]byte {
	result := make([][]byte, 0, len(s.packets))
	for _, packet := range s.packets {
		if len(packet) > 0 && packet[0] == protocol {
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
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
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
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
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

func TestFollowLeaderSameMapVeryFarRunsWithoutUsingTeleport(t *testing.T) {
	const (
		mapID          = 4
		selfNPCID      = 100
		leaderNPCID    = 200
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 3, 7, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	config.FollowSpacing = 0
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	setTestTeam(bot, leaderPlayerID, mapID, "Administrator")

	bot.Handle(worldPacket(mapID, mapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 7000, 1000), now)
	bot.Handle(teleportItemPacket(500, 1, 2, 3), now)

	bot.follower.Tick(now)
	bot.mover.Tick(now)

	if used := sender.protocolPackets(gsitem.ProtocolUseItem); len(used) != 0 {
		t.Fatalf("used Càn Khôn Phù %d times while captain was on the same map", len(used))
	}
	if runs := sender.runPackets(); len(runs) != 1 {
		t.Fatalf("sent %d run packets, want one long same-map run", len(runs))
	}
}

func TestVisibleLeaderOverridesStaleDifferentTeamMap(t *testing.T) {
	const (
		selfMapID      = 4
		staleLeaderMap = 99
		selfNPCID      = 100
		leaderNPCID    = 200
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 3, 7, 1, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	config.FollowSpacing = 0
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	setTestTeam(bot, leaderPlayerID, staleLeaderMap, "Administrator")

	bot.Handle(worldPacket(selfMapID, selfMapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(playerNPCPacket(leaderNPCID, leaderPlayerID, 2600, 1000), now)
	bot.Handle(teleportItemPacket(501, 1, 2, 3), now)

	bot.follower.Tick(now)
	bot.mover.Tick(now)

	if used := sender.protocolPackets(gsitem.ProtocolUseItem); len(used) != 0 {
		t.Fatalf("used Càn Khôn Phù with visible captain and stale team MapID")
	}
	if runs := sender.runPackets(); len(runs) != 1 {
		t.Fatalf("sent %d run packets, want one because visible captain proves same map", len(runs))
	}
}

func TestUnknownLeaderMapNeverUsesTeleportAndRefreshesTeam(t *testing.T) {
	const (
		selfMapID      = 4
		selfNPCID      = 100
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 3, 7, 2, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	setTestTeam(bot, leaderPlayerID, 0, "Administrator")

	bot.Handle(worldPacket(selfMapID, selfMapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(teleportItemPacket(502, 1, 2, 3), now)

	for step := 0; step < 4; step++ {
		bot.follower.Tick(now.Add(time.Duration(step) * 10 * time.Second))
	}

	if used := sender.protocolPackets(gsitem.ProtocolUseItem); len(used) != 0 {
		t.Fatalf("used Càn Khôn Phù %d times while captain map was unknown", len(used))
	}
	refreshes := sender.protocolPackets(gsteam.ProtocolC2S)
	if len(refreshes) == 0 || !bytes.Equal(refreshes[0], gsteam.BuildApplyInfo(selfNPCID)) {
		t.Fatalf("packets = %v, want a throttled team SELF_INFO refresh", sender.packets)
	}
}

func TestDifferentMapUsesTeleportImmediately(t *testing.T) {
	const (
		selfMapID      = 4
		leaderMapID    = 5
		selfNPCID      = 100
		leaderPlayerID = 1
	)
	now := time.Date(2026, 8, 3, 7, 3, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	setTestTeam(bot, leaderPlayerID, leaderMapID, "Administrator")

	bot.Handle(worldPacket(selfMapID, selfMapID), now)
	bot.Handle(currentPlayerPacket(selfNPCID), now)
	bot.Handle(playerNPCPacket(selfNPCID, 2, 1000, 1000), now)
	bot.Handle(teleportItemPacket(503, 1, 2, 3), now)

	bot.follower.Tick(now)

	used := sender.protocolPackets(gsitem.ProtocolUseItem)
	if len(used) != 1 {
		t.Fatalf("used Càn Khôn Phù %d times, want exactly one on first cross-map tick", len(used))
	}
	if bot.follower.phase != phaseUsedItem {
		t.Fatalf("phase = %s, want used_item", bot.follower.phase.name())
	}
}

func TestTeleportDialogSelectsMatchingLeaderWithZeroBasedIndex(t *testing.T) {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	sender := &captureSender{}
	bot := New(DefaultConfig(), botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	bot.follower.phase = phaseUsedItem
	bot.follower.phaseSince = now
	bot.follower.dialogLeader = "Administrator"

	content := []byte("Choose teammate|AdministratorClone[Online]|Administrator[Online]|Close")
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
	bot := New(DefaultConfig(), botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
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

func TestSubWorldChangeWithSameTemplateCompletesTeleport(t *testing.T) {
	now := time.Date(2026, 8, 3, 7, 4, 0, 0, time.UTC)
	sender := &captureSender{}
	config := DefaultConfig()
	config.EnableMount = false
	bot := New(config, botlog.New("test", "follower", false), sender, nil, nil, "follower", 1, false, OrganizationHooks{})
	setTestTeam(bot, 1, 1004, "Administrator")

	bot.Handle(worldPacket(24, 24), now)
	bot.follower.phase = phaseDialogAnswered
	bot.follower.phaseSince = now
	bot.follower.dialogLeader = "Administrator"
	bot.follower.hasLeaderPos = true

	bot.Handle(worldPacket(24, 1004), now.Add(3*time.Second))

	if bot.follower.phase != phaseIdle {
		t.Fatalf("phase = %s after SubWorld change, want idle", bot.follower.phase.name())
	}
	if bot.follower.hasLeaderPos {
		t.Fatal("kept stale captain position across a same-template SubWorld change")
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

func teleportItemPacket(itemID uint32, room, x, y uint8) gsprotocol.Packet {
	payload := make([]byte, 80)
	payload[0] = gsitem.ProtocolSyncItem
	payload[3] = room
	payload[4] = y
	payload[5] = x
	gsprotocol.PutU32(payload, 14, itemID)
	payload[18] = gsitem.QianKunFu10.Genre
	gsprotocol.PutU16(payload, 19, gsitem.QianKunFu10.Detail)
	gsprotocol.PutU16(payload, 21, gsitem.QianKunFu10.Particular)
	payload[23] = gsitem.QianKunFu10.Level
	gsprotocol.PutU16(payload, 78, 1)
	return gsprotocol.Packet{Protocol: gsitem.ProtocolSyncItem, Payload: payload}
}

func setTestTeam(bot *Bot, leaderPlayerID, leaderMapID uint32, leaderName string) {
	bot.team.teamID = 1
	bot.team.leaderID = leaderPlayerID
	bot.team.members = []gsteam.Member{{
		PlayerID: leaderPlayerID,
		MapID:    leaderMapID,
		Name:     leaderName,
		Online:   true,
	}}
}

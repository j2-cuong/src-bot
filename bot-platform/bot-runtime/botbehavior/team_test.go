package botbehavior

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

func TestTeamSelfInfoUsesInviteNameWhenLeaderNameIsMissing(t *testing.T) {
	const leaderID = 1
	sender := &captureSender{}
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), sender, testRandom())
	team.pendingInvite = gsteam.Invite{LeaderID: leaderID, Name: "Administrator"}

	payload := make([]byte, 13+46*gsteam.MaxMember)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncSelfInfo
	gsprotocol.PutU32(payload, 5, 7)
	gsprotocol.PutU32(payload, 13, leaderID)
	payload[20] = 1
	gsprotocol.PutU32(payload, 23, 5)

	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	mapID, name, known := team.LeaderMapID()
	if !known || mapID != 5 || name != "Administrator" {
		t.Fatalf("leader = (%d, %q, %v), want (5, Administrator, true)", mapID, name, known)
	}
}

func TestTeamCreateOKImmediatelyUpdatesCaptainState(t *testing.T) {
	const selfPlayerID = 101
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
	team.SetSelfName("Leader")
	team.SetSelfPlayerID(selfPlayerID)
	team.pendingReplyAt = time.Now().Add(time.Second)
	team.pendingInvite = gsteam.Invite{LeaderID: 202, Name: "StaleCaptain"}
	previousRevision := team.Revision()

	payload := make([]byte, 8)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncCreateOK
	gsprotocol.PutU32(payload, 4, 77)
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	if team.TeamID() != 77 || team.LeaderID() != selfPlayerID {
		t.Fatalf("created team = id %d leader %d, want 77 and %d",
			team.TeamID(), team.LeaderID(), selfPlayerID)
	}
	if len(team.members) != 1 || team.members[0].PlayerID != selfPlayerID || team.members[0].Name != "Leader" {
		t.Fatalf("created roster = %+v, want only self", team.members)
	}
	if !team.pendingReplyAt.IsZero() || team.pendingInvite.LeaderID != 0 {
		t.Fatal("create acknowledgement kept a stale invitation")
	}
	if team.Revision() != previousRevision+1 {
		t.Fatalf("revision = %d, want %d", team.Revision(), previousRevision+1)
	}
}

func TestTeamCreateOKBeforeSelfSyncHydratesCaptainLater(t *testing.T) {
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
	team.SetSelfName("Leader")
	payload := make([]byte, 8)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncCreateOK
	gsprotocol.PutU32(payload, 4, 77)
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	if team.TeamID() != 77 || team.LeaderID() != 0 {
		t.Fatalf("pre-sync team = id %d leader %d, want 77 and 0", team.TeamID(), team.LeaderID())
	}
	team.SetSelfPlayerID(101)
	if team.LeaderID() != 101 || len(team.members) != 1 || team.members[0].PlayerID != 101 ||
		team.members[0].Name != "Leader" {
		t.Fatalf("hydrated captain = leader %d members %+v", team.LeaderID(), team.members)
	}
}

func TestEmptySelfInfoDoesNotInferCaptainFromLaterWorldSync(t *testing.T) {
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
	payload := make([]byte, 13)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncSelfInfo
	gsprotocol.PutU32(payload, 5, 77)
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	team.SetSelfPlayerID(101)
	if team.TeamID() != 77 || team.LeaderID() != 0 || len(team.members) != 0 {
		t.Fatalf("incomplete SELF_INFO inferred captain: team=%d leader=%d members=%+v",
			team.TeamID(), team.LeaderID(), team.members)
	}
}

func TestTeamAddMemberThenMemberStateKeepsFreshMap(t *testing.T) {
	sender := &captureSender{}
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), sender, testRandom())
	team.teamID = 7
	team.leaderID = 1
	team.members = []gsteam.Member{{PlayerID: 1, Name: "Leader", MapID: 4}}

	add := make([]byte, 50)
	add[0] = gsteam.ProtocolS2C
	add[3] = gsteam.SyncAddMember
	add[4] = 10
	add[7] = 1
	gsprotocol.PutU32(add, 10, 4)
	gsprotocol.PutU32(add, 14, 2)
	copy(add[18:], []byte("Member"))
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: add}, time.Now())

	state := make([]byte, 14)
	state[0] = gsteam.ProtocolS2C
	state[3] = gsteam.SyncMemberState
	gsprotocol.PutU32(state, 4, 2)
	state[8] = 1
	state[9] = 11
	gsprotocol.PutU32(state, 10, 9)
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: state}, time.Now())

	if len(team.members) != 2 {
		t.Fatalf("members = %d, want 2", len(team.members))
	}
	if got := team.members[1]; got.PlayerID != 2 || got.MapID != 9 || got.Name != "Member" {
		t.Fatalf("member = %+v, want player 2 on map 9", got)
	}
}

func TestTeamSelfLeaveResetsCompleteState(t *testing.T) {
	for _, memberCount := range []int{4, 6} {
		t.Run(fmt.Sprintf("members_%d", memberCount), func(t *testing.T) {
			const selfPlayerID = 2
			team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
			team.SetSelfPlayerID(selfPlayerID)
			team.teamID = 7
			team.leaderID = 1
			team.pendingReplyAt = time.Now().Add(time.Second)
			team.pendingInvite = gsteam.Invite{LeaderID: 99, Name: "StaleInvite"}
			for playerID := 1; playerID <= memberCount; playerID++ {
				team.members = append(team.members, gsteam.Member{PlayerID: uint32(playerID)})
			}
			previousRevision := team.Revision()

			team.Handle(teamLeavePacket(selfPlayerID), time.Now())

			if team.TeamID() != 0 || team.LeaderID() != 0 || len(team.members) != 0 {
				t.Fatalf("team state after self leave = id %d leader %d members %d, want all zero",
					team.TeamID(), team.LeaderID(), len(team.members))
			}
			if !team.pendingReplyAt.IsZero() || team.pendingInvite.LeaderID != 0 {
				t.Fatal("self leave kept a pending invite")
			}
			if team.Revision() != previousRevision+1 {
				t.Fatalf("revision = %d, want %d", team.Revision(), previousRevision+1)
			}
		})
	}
}

func TestTeamOtherMemberLeaveKeepsOwnTeam(t *testing.T) {
	const (
		selfPlayerID  = 2
		otherPlayerID = 4
	)
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
	team.SetSelfPlayerID(selfPlayerID)
	team.teamID = 7
	team.leaderID = 1
	team.members = []gsteam.Member{
		{PlayerID: 1},
		{PlayerID: selfPlayerID},
		{PlayerID: 3},
		{PlayerID: otherPlayerID},
	}

	team.Handle(teamLeavePacket(otherPlayerID), time.Now())

	if team.TeamID() != 7 || team.LeaderID() != 1 {
		t.Fatalf("team after another member left = id %d leader %d, want 7 and 1", team.TeamID(), team.LeaderID())
	}
	if len(team.members) != 3 {
		t.Fatalf("members = %d, want 3", len(team.members))
	}
	for _, member := range team.members {
		if member.PlayerID == otherPlayerID {
			t.Fatal("departed member remains in roster")
		}
	}
}

func TestTeamJoinGateRejectsOutsiderApplication(t *testing.T) {
	sender := &captureSender{}
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), sender, testRandom())
	team.SetJoinGate(func(applicant string) bool { return applicant == "Member" })

	team.Handle(teamNamedPacket(gsteam.SyncGetApply, 44, "Outsider"), time.Now())
	if len(sender.packets) != 0 {
		t.Fatalf("outsider application sent %d packets", len(sender.packets))
	}
	team.Handle(teamNamedPacket(gsteam.SyncGetApply, 45, "Member"), time.Now())
	if len(sender.packets) != 1 || sender.packets[0][3] != gsteam.CommandAcceptMember {
		t.Fatalf("configured member packets = %v", sender.packets)
	}
}

func TestTeamInviteGateIsRecheckedBeforeDelayedReply(t *testing.T) {
	sender := &captureSender{}
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), sender, testRandom())
	allowed := true
	team.SetInviteGate(func(string) bool { return allowed })
	now := time.Now()
	team.Handle(teamNamedPacket(gsteam.SyncInviteAdd, 44, "Leader"), now)
	allowed = false
	team.Tick(now.Add(3 * time.Second))
	if len(sender.packets) != 0 {
		t.Fatalf("stale invite sent %d packets", len(sender.packets))
	}
}

func TestTeamAcceptsManualInviteWhenGroupFree(t *testing.T) {
	sender := &captureSender{}
	config := DefaultConfig()
	config.TeamReplyDelayMin = 0
	config.TeamReplyDelayMax = 0
	team := NewTeamState(config, botlog.New("test", "team", false), sender, testRandom())
	team.SetInviteGate(func(string) bool { return true })
	now := time.Now()

	team.Handle(teamNamedPacket(gsteam.SyncInviteAdd, 44, "ManualCaptain"), now)
	team.Tick(now)

	if len(sender.packets) != 1 || sender.packets[0][3] != gsteam.CommandReplyInvite {
		t.Fatalf("manual invite packets = %v", sender.packets)
	}
}

func TestTeamDoesNotAcceptInviteWhenAlreadyGrouped(t *testing.T) {
	sender := &captureSender{}
	config := DefaultConfig()
	config.TeamReplyDelayMin = 0
	config.TeamReplyDelayMax = 0
	team := NewTeamState(config, botlog.New("test", "team", false), sender, testRandom())
	team.SetInviteGate(func(string) bool { return true })
	team.teamID = 77
	now := time.Now()

	team.Handle(teamNamedPacket(gsteam.SyncInviteAdd, 44, "ManualCaptain"), now)
	team.Tick(now)

	if len(sender.packets) != 0 {
		t.Fatalf("grouped bot replied with %d packets", len(sender.packets))
	}
}

func TestTeamLeaveClearsInviteDedupe(t *testing.T) {
	const selfPlayerID = 2
	sender := &captureSender{}
	config := DefaultConfig()
	config.TeamReplyDelayMin = 0
	config.TeamReplyDelayMax = 0
	team := NewTeamState(config, botlog.New("test", "team", false), sender, testRandom())
	team.SetSelfPlayerID(selfPlayerID)
	team.SetInviteGate(func(string) bool { return true })
	team.teamID = 77
	now := time.Now()
	team.repliedTo[44] = now

	team.Handle(teamLeavePacket(selfPlayerID), now)

	if len(team.repliedTo) != 0 {
		t.Fatalf("invite dedupe retained %d entries after leaving", len(team.repliedTo))
	}
	team.Handle(teamNamedPacket(gsteam.SyncInviteAdd, 44, "ManualCaptain"), now.Add(time.Second))
	team.Tick(now.Add(time.Second))
	if len(sender.packets) != 1 || sender.packets[0][3] != gsteam.CommandReplyInvite {
		t.Fatalf("same captain could not invite after Admin leave: %v", sender.packets)
	}
}

func TestTeamZeroSelfInfoClearsInviteDedupe(t *testing.T) {
	team := NewTeamState(DefaultConfig(), botlog.New("test", "team", false), &captureSender{}, testRandom())
	team.teamID = 77
	team.repliedTo[44] = time.Now()
	payload := make([]byte, 13+46*gsteam.MaxMember)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncSelfInfo

	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	if team.TeamID() != 0 || len(team.repliedTo) != 0 {
		t.Fatalf("zero SELF_INFO left team=%d dedupe=%d", team.TeamID(), len(team.repliedTo))
	}
}

func teamNamedPacket(subMessage uint8, playerID uint32, name string) gsprotocol.Packet {
	payload := make([]byte, 40)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = subMessage
	gsprotocol.PutU32(payload, 4, playerID)
	copy(payload[8:], []byte(name))
	return gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}
}

func teamLeavePacket(playerID uint32) gsprotocol.Packet {
	payload := make([]byte, 8)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncLeave
	gsprotocol.PutU32(payload, 4, playerID)
	return gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}
}

func testRandom() *rand.Rand {
	return rand.New(rand.NewSource(1))
}

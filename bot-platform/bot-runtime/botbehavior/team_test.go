package botbehavior

import (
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

func testRandom() *rand.Rand {
	return rand.New(rand.NewSource(1))
}

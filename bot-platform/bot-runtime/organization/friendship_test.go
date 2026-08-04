package organization

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

func TestConfiguredTeamAddsFriendsInBothDirections(t *testing.T) {
	coordinator, config, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation: 1, PlayerID: 101, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: 202, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"},
	}

	if plan := coordinator.Plan("Member", member, now); len(plan.Packets) != 0 {
		t.Fatalf("member readiness plan = %+v, want no immediate relation request", plan)
	}
	if plan := coordinator.Plan("Leader", leader, now); len(plan.Packets) != 0 {
		t.Fatalf("leader readiness plan = %+v, want no immediate relation request", plan)
	}

	ready := now.Add(config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Leader", leader, ready), "Member")
	assertFriendRequest(t, coordinator.Plan("Member", member, ready), "Leader")

	if plan := coordinator.Plan("Leader", leader, ready.Add(config.FriendshipInterval/2)); len(plan.Packets) != 0 {
		t.Fatalf("early retry plan = %+v, want backoff", plan)
	}
	assertFriendRequest(t,
		coordinator.Plan("Leader", leader, ready.Add(config.FriendshipInterval)), "Member")
	assertFriendRequest(t,
		coordinator.Plan("Leader", leader, ready.Add(3*config.FriendshipInterval)), "Member")
	if plan := coordinator.Plan("Leader", leader, ready.Add(3*config.FriendshipInterval+time.Nanosecond)); len(plan.Packets) != 0 {
		t.Fatalf("exhausted retry plan = %+v, want bounded attempts", plan)
	}
}

func TestConfiguredTeamFriendshipWaitsForOnlineTargetToBecomeReady(t *testing.T) {
	coordinator, config, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation: 1, PlayerID: 101, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: 202, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"},
	}

	coordinator.Plan("Leader", leader, now)
	if plan := coordinator.Plan("Leader", leader, now.Add(2*config.FriendshipInterval)); len(plan.Packets) != 0 {
		t.Fatalf("offline target plan = %+v, want no friend request", plan)
	}

	targetSeen := now.Add(3 * config.FriendshipInterval)
	coordinator.Plan("Member", member, targetSeen)
	if plan := coordinator.Plan("Leader", leader, targetSeen); len(plan.Packets) != 0 {
		t.Fatalf("fresh target plan = %+v, want relation-load grace period", plan)
	}
	assertFriendRequest(t,
		coordinator.Plan("Leader", leader, targetSeen.Add(config.FriendshipInterval)), "Member")
}

func TestTeamAndKinFriendshipShareAttemptHistory(t *testing.T) {
	team := &TeamSpec{Number: 1, LeaderName: "Leader", MemberNames: []string{"Leader", "Member"}}
	kin := &KinSpec{Name: "ConfiguredKin", LeaderName: "Leader",
		MemberNames: []string{"Leader", "Member", "KinMate"}}
	catalog := &Catalog{
		teams: map[uint16]*TeamSpec{1: team},
		kins:  map[string]*KinSpec{"configuredkin": kin},
		tongs: make(map[string]*TongSpec),
		roles: map[string]RoleInfo{
			"leader":  {RoleName: "Leader", TeamNumber: 1, TeamPosition: 1, KinName: kin.Name},
			"member":  {RoleName: "Member", TeamNumber: 1, TeamPosition: 2, KinName: kin.Name},
			"kinmate": {RoleName: "KinMate", KinName: kin.Name},
		},
	}
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, catalog)
	for _, name := range []string{"Leader", "Member", "KinMate"} {
		if !coordinator.Register(name, 1) {
			t.Fatalf("Register(%q) failed", name)
		}
	}

	now := time.Unix(1_700_200_000, 0)
	leader := Snapshot{Generation: 1, PlayerID: 101, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"}}
	member := Snapshot{Generation: 1, PlayerID: 202, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"}}
	kinMate := Snapshot{Generation: 1, PlayerID: 303}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)
	coordinator.Plan("KinMate", kinMate, now)

	first := now.Add(config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Member", member, first), "Leader")
	assertFriendRequest(t,
		coordinator.Plan("Member", member, first.Add(config.FriendshipInterval)), "Leader")
	third := first.Add(3 * config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Member", member, third), "Leader")
	kinFirst := third.Add(config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Member", member, kinFirst), "KinMate")
	assertFriendRequest(t,
		coordinator.Plan("Member", member, kinFirst.Add(config.FriendshipInterval)), "KinMate")
	kinThird := kinFirst.Add(3 * config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Member", member, kinThird), "KinMate")
	if plan := coordinator.Plan("Member", member, kinThird.Add(config.FriendshipInterval)); len(plan.Packets) != 0 {
		t.Fatalf("overlapping team/Kin plan = %+v, want no duplicate request", plan)
	}
	if !coordinator.teams[1].friendDone["member"] || !coordinator.kins["configuredkin"].friendDone["member"] {
		t.Fatalf("friendship completion team=%v kin=%v, want both true",
			coordinator.teams[1].friendDone, coordinator.kins["configuredkin"].friendDone)
	}
}

func TestKinLeaderAppendsFriendshipToActiveFoundingPlan(t *testing.T) {
	team := &TeamSpec{Number: 1, LeaderName: "Leader", MemberNames: []string{"Leader", "Member"}}
	kin := &KinSpec{Name: "ConfiguredKin", LeaderName: "Leader",
		MemberNames: []string{"Leader", "Member"}}
	catalog := &Catalog{
		teams: map[uint16]*TeamSpec{1: team},
		kins:  map[string]*KinSpec{"configuredkin": kin},
		tongs: make(map[string]*TongSpec),
		roles: map[string]RoleInfo{
			"leader": {RoleName: "Leader", TeamNumber: 1, TeamPosition: 1, KinName: kin.Name},
			"member": {RoleName: "Member", TeamNumber: 1, TeamPosition: 2, KinName: kin.Name},
		},
	}
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	config.RequireYangzhou = false
	config.TravelEnabled = false
	config.KinPartySize = 2
	coordinator := New(config, catalog)
	for _, name := range []string{"Leader", "Member"} {
		if !coordinator.Register(name, 1) {
			t.Fatalf("Register(%q) failed", name)
		}
	}

	now := time.Unix(1_700_300_000, 0)
	member := Snapshot{Generation: 1, PlayerID: 202, Level: 50, Camp: gsscript.Camp(1)}
	leader := Snapshot{Generation: 1, PlayerID: 101, Level: 50, Camp: gsscript.Camp(1)}
	coordinator.Plan("Member", member, now)
	initial := coordinator.Plan("Leader", leader, now)
	if !initial.Hold {
		t.Fatalf("initial founding plan = %+v, want Hold", initial)
	}
	assertTeamCommand(t, initial, gsteam.CommandCreate)

	plan := coordinator.Plan("Leader", leader, now.Add(config.FriendshipInterval))
	if !plan.Hold {
		t.Fatalf("active founding plan = %+v, want Hold preserved", plan)
	}
	if len(plan.Packets) < 1 || len(plan.Packets[0]) < 4 ||
		plan.Packets[0][0] != gsteam.ProtocolC2S || plan.Packets[0][3] != gsteam.CommandCreate {
		t.Fatalf("active founding plan = %+v, want team create as primary packet", plan)
	}
	assertFriendRequest(t, plan, "Member")
}

func TestFriendshipRetryBudgetResetsWhenTargetReconnects(t *testing.T) {
	coordinator, config, now := configuredTeamCoordinator(t)
	leader := Snapshot{Generation: 1, PlayerID: 101, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"}}
	member := Snapshot{Generation: 1, PlayerID: 202, TeamID: 77, TeamLeaderID: 101,
		TeamMembers: []string{"Leader", "Member"}}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)

	first := now.Add(config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Leader", leader, first), "Member")
	assertFriendRequest(t,
		coordinator.Plan("Leader", leader, first.Add(config.FriendshipInterval)), "Member")
	third := first.Add(3 * config.FriendshipInterval)
	assertFriendRequest(t, coordinator.Plan("Leader", leader, third), "Member")
	completeAt := third.Add(config.FriendshipInterval)
	coordinator.Plan("Leader", leader, completeAt)
	if !coordinator.teams[1].friendDone["leader"] {
		t.Fatal("leader retry schedule was not marked complete")
	}

	coordinator.Unregister("Member", 1)
	if !coordinator.Register("Member", 2) {
		t.Fatal("re-register member failed")
	}
	reconnectedAt := completeAt.Add(time.Second)
	member.Generation = 2
	coordinator.Plan("Member", member, reconnectedAt)
	if coordinator.teams[1].friendDone["leader"] {
		t.Fatal("target reconnect kept stale friendship completion")
	}
	assertFriendRequest(t,
		coordinator.Plan("Leader", leader, reconnectedAt.Add(config.FriendshipInterval)), "Member")
}

func assertFriendRequest(t *testing.T, plan Plan, target string) {
	t.Helper()
	var relationPackets [][]byte
	for _, packet := range plan.Packets {
		if len(packet) > 0 && packet[0] == gsscript.ProtocolC2S {
			relationPackets = append(relationPackets, packet)
		}
	}
	if len(relationPackets) != 1 {
		t.Fatalf("friend plan = %+v, want one relation packet", plan)
	}
	call, err := gsscript.ParseCall(relationPackets[0])
	if err != nil {
		t.Fatalf("ParseCall() error = %v", err)
	}
	wantStrings := map[int]string{0: "RelationCmd", 1: "AddRelation_C2S", 2: target}
	for index, want := range wantStrings {
		got, ok := call.StringField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %q, %v; want %q", index, got, ok, want)
		}
	}
	if relationType, ok := call.IntField(3); !ok || relationType != 0 {
		t.Fatalf("relation type = %d, %v; want TMPFRIEND(0)", relationType, ok)
	}
}

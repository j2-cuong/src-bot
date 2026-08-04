package organization

import (
	"fmt"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

func soloCatalog(t *testing.T, config Config) *Catalog {
	t.Helper()
	catalog, err := BuildCatalog([]accounts.Account{{
		CharacterData: accounts.CharacterData{
			Sequence:      1,
			TeamNumber:    1,
			TeamPosition:  1,
			KinName:       "SoloKin",
			KinLeaderName: "SoloLeader",
			RoleName:      "SoloLeader",
		},
	}}, config)
	if err != nil {
		t.Fatalf("BuildCatalog() error = %v", err)
	}
	return catalog
}

func foundingTeamCatalog(t *testing.T, config Config) *Catalog {
	t.Helper()
	records := []accounts.Account{
		{CharacterData: accounts.CharacterData{
			Sequence: 1, TeamNumber: 1, TeamPosition: 1, RoleName: "Leader",
			KinName: "Founders", KinLeaderName: "Leader",
		}},
		{CharacterData: accounts.CharacterData{
			Sequence: 2, TeamNumber: 1, TeamPosition: 2, RoleName: "Member",
			KinName: "Founders", KinLeaderName: "Leader",
		}},
		{CharacterData: accounts.CharacterData{
			Sequence: 3, TeamNumber: 2, TeamPosition: 1, RoleName: "OtherTeam",
			KinName: "Founders", KinLeaderName: "Leader",
		}},
	}
	catalog, err := BuildCatalog(records, config)
	if err != nil {
		t.Fatalf("BuildCatalog() error = %v", err)
	}
	return catalog
}

func TestConfigAllowsSoloKinParty(t *testing.T) {
	config := DefaultConfig()
	if config.KinPartySize != 1 {
		t.Fatalf("KinPartySize = %d, want 1", config.KinPartySize)
	}
	if config.ServerKinCap != 42 {
		t.Fatalf("ServerKinCap = %d, want 42", config.ServerKinCap)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() rejected solo Kin party: %v", err)
	}
}

func TestBuildCatalogIncludesPersistentTeamMetadata(t *testing.T) {
	config := DefaultConfig()
	catalog := soloCatalog(t, config)
	team, ok := catalog.Team(1)
	if !ok || team.LeaderName != "SoloLeader" || len(team.MemberNames) != 1 {
		t.Fatalf("Team(1) = %+v, %v", team, ok)
	}
	role, ok := catalog.Role("SoloLeader")
	if !ok || role.TeamNumber != 1 || role.TeamPosition != 1 {
		t.Fatalf("Role(SoloLeader) = %+v, %v", role, ok)
	}
}

func TestExistingKinInvitesOnlineConfiguredMember(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)

	now := time.Unix(1_700_050_000, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1,
		PlayerID:   102,
		Level:      config.KinInviteMinLevel,
		Camp:       gsscript.Camp(1),
	}, now)

	kinID := gsscript.KinID(77)
	plan := coordinator.Plan("Leader", Snapshot{
		Generation: 1,
		PlayerID:   101,
		Kin:        gskin.State{KinID: kinID, MemberID: 1, Figure: gskin.FigureCaptain},
		KinRoster: &gskin.BaseInfo{
			KinID: kinID,
			Name:  "Founders",
			Members: []gskin.Member{{
				MemberID: 1,
				PlayerID: 101,
				Figure:   gskin.FigureCaptain,
				Name:     "Leader",
			}},
		},
	}, now)
	if len(plan.Packets) != 1 {
		t.Fatalf("plan = %+v, want one Kin invite packet", plan)
	}
	call, err := gsscript.ParseCall(plan.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if command, ok := call.StringField(0); !ok || command != "KinCmd" {
		t.Fatalf("command = %q, %v; want KinCmd", command, ok)
	}
	if action, ok := call.StringField(1); !ok || action != "InviteAdd" {
		t.Fatalf("action = %q, %v; want InviteAdd", action, ok)
	}
	if target, ok := call.IntField(2); !ok || target != 102 {
		t.Fatalf("target = %d, %v; want PlayerID 102", target, ok)
	}
}

func TestSoloKinReachesCreateWithoutOtherMembers(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.TravelEnabled = false
	config.RequireYangzhou = false
	config.ActionInterval = 0

	coordinator := New(config, soloCatalog(t, config))
	const generation = 1
	if !coordinator.Register("SoloLeader", generation) {
		t.Fatal("Register() rejected configured leader")
	}

	now := time.Unix(1_700_000_000, 0)
	base := Snapshot{
		Generation: generation,
		PlayerID:   gsscript.PlayerID(101),
		Level:      config.KinCreateMinLevel,
		Camp:       gsscript.Camp(1),
		Cash:       uint32(config.CashCreateKin),
		HasCash:    true,
	}

	plan := coordinator.Plan("SoloLeader", base, now)
	assertTeamCommand(t, plan, gsteam.CommandCreate)
	if coordinator.kins["solokin"].state != kinBuildParty {
		t.Fatalf("state = %s, want build_party until configured PT exists",
			coordinator.kins["solokin"].state.String())
	}

	base.TeamID = 77
	base.TeamLeaderID = base.PlayerID
	base.TeamMembers = []string{"SoloLeader"}

	coordinator.Plan("SoloLeader", base, now.Add(time.Second))
	coordinator.Plan("SoloLeader", base, now.Add(2*time.Second))
	coordinator.Plan("SoloLeader", base, now.Add(3*time.Second))
	plan = coordinator.Plan("SoloLeader", base, now.Add(4*time.Second))

	if coordinator.kins["solokin"].state != kinWaitSync {
		t.Fatalf("state = %s, want wait_sync", coordinator.kins["solokin"].state.String())
	}
	if len(plan.Packets) != 1 || len(plan.Packets[0]) == 0 || plan.Packets[0][0] != gsscript.ProtocolC2S {
		t.Fatalf("create plan = %+v, want one scriptcall packet", plan)
	}
}

func TestSoloKinLeavesExistingManualTeamUntouched(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.TravelEnabled = false
	config.RequireYangzhou = false
	config.ActionInterval = 0

	coordinator := New(config, soloCatalog(t, config))
	const generation = 1
	coordinator.Register("SoloLeader", generation)
	now := time.Unix(1_700_000_000, 0)
	snapshot := Snapshot{
		Generation:   generation,
		PlayerID:     gsscript.PlayerID(101),
		Level:        config.KinCreateMinLevel,
		Camp:         gsscript.Camp(1),
		Cash:         uint32(config.CashCreateKin),
		HasCash:      true,
		TeamID:       77,
		TeamLeaderID: gsscript.PlayerID(101),
		TeamMembers:  []string{"SoloLeader", "UnexpectedMember"},
	}

	plan := coordinator.Plan("SoloLeader", snapshot, now)
	if len(plan.Packets) != 0 {
		t.Fatalf("plan = %+v, want manual team left untouched", plan)
	}
	kin := coordinator.kins["solokin"]
	if kin.state != kinWaitParty || len(kin.party) != 0 {
		t.Fatalf("state = %s, party = %v; want unclaimed wait_party", kin.state, kin.party)
	}
}

func TestKinLeaderBuildsRitualPartyFromFreeOnlineConfiguredMembers(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.TravelEnabled = false
	config.RequireYangzhou = false
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	for _, role := range []string{"Leader", "Member", "OtherTeam"} {
		if !coordinator.Register(role, 1) {
			t.Fatalf("Register(%q) failed", role)
		}
	}
	now := time.Unix(1_700_100_000, 0)
	eligible := func(playerID gsscript.PlayerID) Snapshot {
		return Snapshot{Generation: 1, PlayerID: playerID,
			Level: config.KinCreateMinLevel, Camp: gsscript.Camp(1)}
	}
	coordinator.Plan("Member", eligible(102), now)
	coordinator.Plan("OtherTeam", eligible(103), now)

	plan := coordinator.Plan("Leader", eligible(101), now)
	assertTeamCommand(t, plan, gsteam.CommandCreate)
	party := coordinator.kins["founders"].party
	if len(party) != 2 || party[0] != "Leader" || party[1] != "Member" {
		t.Fatalf("party = %v, want only the leader's configured PT", party)
	}

	leader := eligible(101)
	leader.TeamID = 77
	leader.TeamLeaderID = leader.PlayerID
	leader.TeamMembers = []string{"Leader"}
	plan = coordinator.Plan("Leader", leader, now.Add(time.Second))
	assertTeamCommand(t, plan, gsteam.CommandInviteAddName)
	if plan.Reason != "invite:Member" {
		t.Fatalf("invite reason = %q, want invite:Member", plan.Reason)
	}
}

func TestKinLeaderDoesNotTakeMemberFromManualParty(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)
	now := time.Unix(1_700_200_000, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1, PlayerID: 102, Level: config.KinCreateMinLevel, Camp: 1,
		TeamID: 88, TeamLeaderID: 999, TeamMembers: []string{"Manual", "Member"},
	}, now)

	plan := coordinator.Plan("Leader", Snapshot{
		Generation: 1, PlayerID: 101, Level: config.KinCreateMinLevel, Camp: 1,
	}, now)
	assertTeamCommand(t, plan, gsteam.CommandCreate)
	if party := coordinator.kins["founders"].party; len(party) != 1 || party[0] != "Leader" {
		t.Fatalf("party = %v, want leader-only founding PT", party)
	}
}

func TestKinLeaderAdoptsMatchingConfiguredTeam(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)
	now := time.Unix(1_700_300_000, 0)
	member := Snapshot{
		Generation: 1, PlayerID: 102, Level: config.KinCreateMinLevel, Camp: 1,
		TeamID: 77, TeamLeaderID: 101, TeamMembers: []string{"Leader", "Member"},
	}
	coordinator.Plan("Member", member, now)
	leader := Snapshot{
		Generation: 1, PlayerID: 101, Level: config.KinCreateMinLevel, Camp: 1,
		TeamID: 77, TeamLeaderID: 101, TeamMembers: []string{"Leader", "Member"},
	}
	plan := coordinator.Plan("Leader", leader, now)
	if len(plan.Packets) != 0 || plan.Reason != "adopt_existing_team" {
		t.Fatalf("plan = %+v, want existing configured team adoption", plan)
	}
	if party := coordinator.kins["founders"].party; len(party) != 2 {
		t.Fatalf("party = %v, want Leader+Member", party)
	}
}

func TestKinLeaderWaitsWithoutChangingManualTeam(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)
	now := time.Unix(1_700_400_000, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1, PlayerID: 102, Level: config.KinCreateMinLevel, Camp: 1,
	}, now)

	plan := coordinator.Plan("Leader", Snapshot{
		Generation: 1, PlayerID: 101, Level: config.KinCreateMinLevel, Camp: 1,
		TeamID: 91, TeamLeaderID: 303, TeamMembers: []string{"ManualCaptain", "Leader"},
	}, now)
	if len(plan.Packets) != 0 {
		t.Fatalf("plan = %+v, want wait without leaving manual PT", plan)
	}
	kin := coordinator.kins["founders"]
	if kin.state != kinWaitParty || len(kin.party) != 0 {
		t.Fatalf("state = %s, party = %v; want unclaimed wait_party", kin.state, kin.party)
	}
}

func TestKinLeaderDoesNotAdoptPartyWithOutsider(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)
	now := time.Unix(1_700_500_000, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1, PlayerID: 102, Level: config.KinCreateMinLevel, Camp: 1,
	}, now)

	plan := coordinator.Plan("Leader", Snapshot{
		Generation: 1, PlayerID: 101, Level: config.KinCreateMinLevel, Camp: 1,
		TeamID: 92, TeamLeaderID: 101, TeamMembers: []string{"Leader", "Outsider"},
	}, now)
	if len(plan.Packets) != 0 {
		t.Fatalf("plan = %+v, want manual party with outsider left untouched", plan)
	}
	kin := coordinator.kins["founders"]
	if kin.state != kinWaitParty || len(kin.party) != 0 {
		t.Fatalf("state = %s, party = %v; want unclaimed wait_party", kin.state, kin.party)
	}
}

func TestKinCreateRejectionBlocksWithoutWaitingForTimeout(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	coordinator := New(config, soloCatalog(t, config))
	coordinator.Register("SoloLeader", 1)
	kin := coordinator.kins["solokin"]
	kin.state = kinWaitSync
	kin.party = []string{"SoloLeader"}
	kin.createAttempt = 7
	now := time.Unix(1_700_600_000, 0)

	coordinator.OnKinCreateResult("SoloLeader", "SoloKin", -2, 7, "name_characters", now)
	if kin.state != kinBlocked || kin.party != nil {
		t.Fatalf("state = %s, party = %v; want blocked and released", kin.state, kin.party)
	}
	if kin.blockedReason != "create_rejected:-2:name_characters" {
		t.Fatalf("blocked reason = %q", kin.blockedReason)
	}
	events := coordinator.DrainEvents()
	if !organizationHasEvent(events, "ORG_KIN_CREATE_REJECTED") {
		t.Fatalf("events = %+v, want ORG_KIN_CREATE_REJECTED", events)
	}
}

func TestKinCreateRejectionIgnoresWrongKinNameAndSuccess(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	coordinator := New(config, soloCatalog(t, config))
	coordinator.Register("SoloLeader", 1)
	kin := coordinator.kins["solokin"]
	kin.state = kinWaitSync
	kin.createAttempt = 3

	coordinator.OnKinCreateResult("SoloLeader", "OtherKin", -2, 3, "name_characters", time.Now())
	coordinator.OnKinCreateResult("SoloLeader", "SoloKin", 1, 3, "accepted", time.Now())
	if kin.state != kinWaitSync {
		t.Fatalf("state = %s, want wait_sync for ignored callbacks", kin.state)
	}
}

func TestKinCreateTransientRejectionRetriesInsteadOfBlocking(t *testing.T) {
	for _, result := range []int32{0, -5, -6, -7, -8} {
		t.Run(fmt.Sprintf("result_%d", result), func(t *testing.T) {
			config := DefaultConfig()
			config.Enabled = true
			coordinator := New(config, soloCatalog(t, config))
			coordinator.Register("SoloLeader", 1)
			kin := coordinator.kins["solokin"]
			kin.state = kinWaitSync
			kin.party = []string{"SoloLeader"}
			kin.createAttempt = 4
			now := time.Unix(1_700_600_100, 0)

			coordinator.OnKinCreateResult("SoloLeader", "SoloKin", result, 4, "retryable", now)
			if kin.state != kinWaitParty || kin.party != nil || kin.blockedReason != "" {
				t.Fatalf("state = %s, party = %v, blocked = %q; want retryable wait_party",
					kin.state, kin.party, kin.blockedReason)
			}
			if events := coordinator.DrainEvents(); !organizationHasEvent(events, "ORG_KIN_CREATE_RETRYABLE") {
				t.Fatalf("events = %+v, want ORG_KIN_CREATE_RETRYABLE", events)
			}
		})
	}
}

func TestKinCreateLateRejectionFromOldAttemptIsIgnored(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	coordinator := New(config, soloCatalog(t, config))
	coordinator.Register("SoloLeader", 1)
	kin := coordinator.kins["solokin"]
	kin.state = kinWaitSync
	kin.party = []string{"SoloLeader"}
	kin.createAttempt = 9

	coordinator.OnKinCreateResult("SoloLeader", "SoloKin", -2, 8, "name_characters", time.Now())
	if kin.state != kinWaitSync || kin.party == nil {
		t.Fatalf("state = %s, party = %v; want current attempt untouched", kin.state, kin.party)
	}
	if events := coordinator.DrainEvents(); !organizationHasEvent(events, "ORG_KIN_CREATE_RESULT_STALE") {
		t.Fatalf("events = %+v, want ORG_KIN_CREATE_RESULT_STALE", events)
	}
}

func TestKinAuthoritativeStateRecoversFromCreateRejection(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	coordinator := New(config, soloCatalog(t, config))
	coordinator.Register("SoloLeader", 1)
	kin := coordinator.kins["solokin"]
	kin.state = kinBlocked
	kin.blockedReason = "create_rejected:-4:name_exists"

	plan := coordinator.Plan("SoloLeader", Snapshot{
		Generation: 1, PlayerID: 101, Kin: gskin.State{KinID: 77},
	}, time.Now())
	if kin.state == kinBlocked {
		t.Fatalf("state = %s, plan = %+v; authoritative KinID should recover blocked FSM", kin.state, plan)
	}
}

func organizationHasEvent(events []Event, name string) bool {
	for _, event := range events {
		if event.Name == name {
			return true
		}
	}
	return false
}

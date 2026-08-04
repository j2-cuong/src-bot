package organization

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

func configuredTeamCatalog() *Catalog {
	spec := &TeamSpec{
		Number:      1,
		LeaderName:  "Leader",
		MemberNames: []string{"Leader", "Member"},
	}
	return &Catalog{
		teams: map[uint16]*TeamSpec{1: spec},
		kins:  make(map[string]*KinSpec),
		tongs: make(map[string]*TongSpec),
		roles: map[string]RoleInfo{
			"leader": {RoleName: "Leader", Sequence: 1, TeamNumber: 1, TeamPosition: 1},
			"member": {RoleName: "Member", Sequence: 2, TeamNumber: 1, TeamPosition: 2},
		},
	}
}

func configuredTeamCoordinator(t *testing.T) (*Coordinator, Config, time.Time) {
	t.Helper()
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	config.InviteInterval = time.Second
	config.TeamRecreateDelay = 10 * time.Minute
	coordinator := New(config, configuredTeamCatalog())
	if !coordinator.Register("Leader", 1) || !coordinator.Register("Member", 1) {
		t.Fatal("Register() rejected configured team roles")
	}
	return coordinator, config, time.Unix(1_700_000_000, 0)
}

func TestConfiguredTeamLeaderCreatesAndInvitesFreeOnlineMember(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	member := Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(202)}
	leader := Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(101)}
	coordinator.Plan("Member", member, now)

	plan := coordinator.Plan("Leader", leader, now)
	assertTeamCommand(t, plan, gsteam.CommandCreate)

	leader.TeamID = 77
	leader.TeamLeaderID = leader.PlayerID
	leader.TeamMembers = []string{"Leader"}
	plan = coordinator.Plan("Leader", leader, now.Add(2*time.Second))
	assertTeamCommand(t, plan, gsteam.CommandInviteAddName)
	if plan.Reason != "Member" {
		t.Fatalf("invite reason = %q, want Member", plan.Reason)
	}
	if !coordinator.AllowTeamInvite("Member", "Leader") {
		t.Fatal("configured member rejected its configured leader")
	}
	if !coordinator.AllowTeamInvite("Member", "Stranger") {
		t.Fatal("group-free configured member rejected a manual invitation")
	}
	if !coordinator.AllowTeamJoin("Leader", "Member") {
		t.Fatal("configured leader rejected a configured member application")
	}
	if !coordinator.AllowTeamJoin("Leader", "Outsider") {
		t.Fatal("ordinary configured captain rejected a manual applicant")
	}
}

func TestTeamInviteGateDoesNotTrustPossiblyStaleTeamSnapshot(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	member := Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(202)}
	coordinator.Plan("Member", member, now)
	if !coordinator.AllowTeamInvite("Member", "ManualCaptain") {
		t.Fatal("group-free member rejected a manual invitation")
	}

	member.TeamID = 88
	member.TeamLeaderID = gsscript.PlayerID(303)
	coordinator.Plan("Member", member, now.Add(time.Second))
	if !coordinator.AllowTeamInvite("Member", "ManualCaptain") {
		t.Fatal("coordinator snapshot blocked an invite after local TeamState may already be free")
	}
}

func TestConfiguredNonLeaderKeepsManualCaptaincy(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	plan := coordinator.Plan("Member", Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(202),
		TeamID:       88,
		TeamLeaderID: gsscript.PlayerID(202),
		TeamMembers:  []string{"Member"},
	}, now)
	if len(plan.Packets) != 0 {
		t.Fatalf("manual captain plan = %+v, want retained team", plan)
	}
}

func TestConfiguredTeamKeepsManualPartyAndDoesNotCreateSecondKey(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	member := Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(202),
		TeamID:       88,
		TeamLeaderID: gsscript.PlayerID(303),
		TeamMembers:  []string{"ManualCaptain", "Member"},
	}
	coordinator.Plan("Member", member, now)

	leader := Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(101)}
	plan := coordinator.Plan("Leader", leader, now.Add(time.Second))
	if len(plan.Packets) != 0 {
		t.Fatalf("leader plan = %+v, want no second party while member is grouped", plan)
	}

	plan = coordinator.Plan("Member", member, now.Add(2*time.Second))
	if len(plan.Packets) != 0 {
		t.Fatalf("member manual-party plan = %+v, want retained team", plan)
	}
}

func TestConfiguredTeamRecoversPromotedCaptainAfterLeaderReconnects(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 88,
		TeamLeaderID: gsscript.PlayerID(202), TeamMembers: []string{"Member"},
	}
	if plan := coordinator.Plan("Member", member, now); len(plan.Packets) != 0 {
		t.Fatalf("leader-offline plan = %+v, want orphan retained until leader reconnects", plan)
	}

	leader := Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(101)}
	if plan := coordinator.Plan("Leader", leader, now.Add(time.Second)); len(plan.Packets) != 0 {
		t.Fatalf("reconnected leader plan = %+v, want no second key while orphan exists", plan)
	}
	plan := coordinator.Plan("Member", member, now.Add(2*time.Second))
	assertTeamCommand(t, plan, gsteam.CommandDismiss)
}

func TestConfiguredTeamKeepsPromotedCaptainPartyWithOutsider(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 88,
		TeamLeaderID: gsscript.PlayerID(202), TeamMembers: []string{"Member", "HumanPlayer"},
	}
	coordinator.Plan("Member", member, now)
	coordinator.Plan("Leader", Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(101)}, now.Add(time.Second))
	if plan := coordinator.Plan("Member", member, now.Add(2*time.Second)); len(plan.Packets) != 0 {
		t.Fatalf("manual outsider party plan = %+v, want retained team", plan)
	}
}

func TestConfiguredLeaderKeepsManualParty(t *testing.T) {
	for _, test := range []struct {
		name     string
		leaderID gsscript.PlayerID
	}{
		{name: "human_is_captain", leaderID: gsscript.PlayerID(303)},
		{name: "bot_is_captain", leaderID: gsscript.PlayerID(101)},
	} {
		t.Run(test.name, func(t *testing.T) {
			coordinator, _, now := configuredTeamCoordinator(t)
			plan := coordinator.Plan("Leader", Snapshot{
				Generation:   1,
				PlayerID:     gsscript.PlayerID(101),
				TeamID:       88,
				TeamLeaderID: test.leaderID,
				TeamMembers:  []string{"ManualCaptain", "Leader"},
			}, now)
			if len(plan.Packets) != 0 {
				t.Fatalf("manual-party plan = %+v, want retained team", plan)
			}
		})
	}
}

func TestAdminCooldownAllowsManualTeamInvite(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.Plan("Leader", Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(101)}, now)
	coordinator.Plan("Member", Snapshot{Generation: 1, PlayerID: gsscript.PlayerID(202)}, now)
	coordinator.teams[1].cooldownUntil = now.Add(10 * time.Minute)

	for _, role := range []string{"Leader", "Member"} {
		if !coordinator.AllowTeamInvite(role, "ManualCaptain") {
			t.Fatalf("Admin cooldown blocked a manual invitation for %s", role)
		}
		if !coordinator.AllowTeamJoin(role, "ManualApplicant") {
			t.Fatalf("Admin cooldown blocked a manual join request for %s", role)
		}
	}
}

func TestAdminCooldownOverridesStaleRitualInviteGate(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.kins["ritual"] = &kinRuntime{
		spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
		state: kinBuildParty,
		party: []string{"Leader", "Member"},
	}
	coordinator.teams[1].cooldownUntil = now.Add(10 * time.Minute)

	for _, role := range []string{"Leader", "Member"} {
		if !coordinator.AllowTeamInvite(role, "ManualCaptain") {
			t.Fatalf("Admin cooldown left stale Kin gate blocking %s", role)
		}
	}
	if !coordinator.AllowTeamJoin("Leader", "ManualApplicant") {
		t.Fatal("Admin cooldown left stale Kin gate blocking a manual applicant")
	}
}

func TestAdminCooldownKeepsLeaderAndMemberInManualParty(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.teams[1].cooldownUntil = now.Add(10 * time.Minute)
	leader := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 88,
		TeamLeaderID: gsscript.PlayerID(303), TeamMembers: []string{"ManualCaptain", "Leader", "Member"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 88,
		TeamLeaderID: gsscript.PlayerID(303), TeamMembers: []string{"ManualCaptain", "Leader", "Member"},
	}
	for role, snapshot := range map[string]Snapshot{"Leader": leader, "Member": member} {
		plan := coordinator.Plan(role, snapshot, now.Add(time.Second))
		if len(plan.Packets) != 0 {
			t.Fatalf("%s manual-party cooldown plan = %+v, want no leave/dismiss", role, plan)
		}
	}
}

func TestActiveKinRitualStillRestrictsTeamInviter(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.Plan("Member", Snapshot{
		Generation: 1,
		PlayerID:   gsscript.PlayerID(202),
	}, now)
	coordinator.kins["ritual"] = &kinRuntime{
		spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
		state: kinBuildParty,
		party: []string{"Leader", "Member"},
	}
	if coordinator.AllowTeamInvite("Member", "ManualCaptain") {
		t.Fatal("active Kin ritual accepted an unrelated captain")
	}
	if !coordinator.AllowTeamInvite("Member", "Leader") {
		t.Fatal("active Kin ritual rejected its configured leader")
	}
	if coordinator.AllowTeamJoin("Leader", "ManualApplicant") {
		t.Fatal("active Kin ritual accepted an unrelated applicant")
	}
	if !coordinator.AllowTeamJoin("Leader", "Member") {
		t.Fatal("active Kin ritual rejected a configured participant")
	}
}

func TestActiveKinRitualStillReleasesManualParty(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.kins["ritual"] = &kinRuntime{
		spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
		state: kinBuildParty,
		party: []string{"Leader", "Member"},
	}
	plan := coordinator.Plan("Member", Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(202),
		TeamID:       88,
		TeamLeaderID: gsscript.PlayerID(303),
		TeamMembers:  []string{"ManualCaptain", "Member"},
	}, now)
	assertTeamCommand(t, plan, gsteam.CommandLeave)
}

func TestAdminDismissWaitsForAllMembersThenTenMinuteCooldown(t *testing.T) {
	coordinator, config, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(101),
		TeamID:       77,
		TeamLeaderID: gsscript.PlayerID(101),
		TeamMembers:  []string{"Leader", "Member"},
	}
	member := Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(202),
		TeamID:       77,
		TeamLeaderID: gsscript.PlayerID(101),
		TeamMembers:  []string{"Leader", "Member"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)

	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatalf("RequestTeamDismiss() error = %v", err)
	}
	assertTeamCommand(t, coordinator.Plan("Leader", leader, now.Add(time.Second)), gsteam.CommandDismiss)
	assertTeamCommand(t, coordinator.Plan("Member", member, now.Add(time.Second)), gsteam.CommandLeave)

	member.TeamID, member.TeamLeaderID, member.TeamMembers = 0, 0, nil
	coordinator.Plan("Member", member, now.Add(2*time.Second))
	if coordinator.teams[1].cooldownUntil.IsZero() {
		leader.TeamID, leader.TeamLeaderID, leader.TeamMembers = 0, 0, nil
		coordinator.Plan("Leader", leader, now.Add(3*time.Second))
	}
	if coordinator.teams[1].cooldownUntil.IsZero() {
		t.Fatal("cooldown did not start after every online member became group-free")
	}
	plan := coordinator.Plan("Leader", leader, now.Add(3*time.Second).Add(config.TeamRecreateDelay-time.Second))
	if len(plan.Packets) != 0 {
		t.Fatalf("team recreated before cooldown: %+v", plan)
	}
	plan = coordinator.Plan("Leader", leader, now.Add(3*time.Second).Add(config.TeamRecreateDelay+time.Second))
	assertTeamCommand(t, plan, gsteam.CommandCreate)
}

func TestTeamSummariesListsOnlyDistinctActiveServerTeams(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	if summaries := coordinator.TeamSummaries(); len(summaries) != 0 {
		t.Fatalf("free/offline summaries = %+v, want none", summaries)
	}
	leader := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)
	summaries := coordinator.TeamSummaries()
	if len(summaries) != 1 || summaries[0].TeamID != 77 || summaries[0].OnlineCount != 2 ||
		summaries[0].Leader != "Leader" {
		t.Fatalf("TeamSummaries() = %+v", summaries)
	}
}

func TestAdminDismissTargetsActualTeamEvenDuringRitual(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(101),
		TeamID:       77,
		TeamLeaderID: gsscript.PlayerID(101),
		TeamMembers:  []string{"Leader", "Member"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.kins["ritual"] = &kinRuntime{
		spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
		state: kinBuildParty,
		party: []string{"Leader", "Member"},
	}
	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatal(err)
	}
	plan := coordinator.Plan("Leader", leader, now.Add(time.Second))
	assertTeamCommand(t, plan, gsteam.CommandDismiss)
}

func TestAdminDismissCompletionPausesKinAndTongRituals(t *testing.T) {
	for _, test := range []struct {
		name   string
		setup  func(*Coordinator)
		assert func(*testing.T, *Coordinator)
	}{
		{
			name: "kin",
			setup: func(coordinator *Coordinator) {
				coordinator.kins["ritual"] = &kinRuntime{
					spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
					state: kinTravel,
					party: []string{"Leader", "Member"},
				}
			},
			assert: func(t *testing.T, coordinator *Coordinator) {
				t.Helper()
				ritual := coordinator.kins["ritual"]
				if ritual.state != kinWaitParty || ritual.party != nil {
					t.Fatalf("Kin ritual state = %s, party = %v; want wait_party with released intent",
						ritual.state, ritual.party)
				}
			},
		},
		{
			name: "tong",
			setup: func(coordinator *Coordinator) {
				coordinator.tongs["ritual"] = &tongRuntime{
					spec:  &TongSpec{Name: "Ritual"},
					state: tongTravel,
					party: []string{"Leader", "Member"},
				}
			},
			assert: func(t *testing.T, coordinator *Coordinator) {
				t.Helper()
				ritual := coordinator.tongs["ritual"]
				if ritual.state != tongWaitKins || ritual.party != nil {
					t.Fatalf("Tong ritual state = %s, party = %v; want wait_kins with released intent",
						ritual.state, ritual.party)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			coordinator, config, now := configuredTeamCoordinator(t)
			leader := Snapshot{
				Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 77,
				TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
			}
			member := Snapshot{
				Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 77,
				TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
			}
			coordinator.Plan("Leader", leader, now)
			coordinator.Plan("Member", member, now)
			test.setup(coordinator)

			if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
				t.Fatal(err)
			}
			assertTeamCommand(t, coordinator.Plan("Leader", leader, now.Add(time.Second)), gsteam.CommandDismiss)
			assertTeamCommand(t, coordinator.Plan("Member", member, now.Add(time.Second)), gsteam.CommandLeave)

			leader.TeamID, leader.TeamLeaderID, leader.TeamMembers = 0, 0, nil
			member.TeamID, member.TeamLeaderID, member.TeamMembers = 0, 0, nil
			coordinator.Plan("Member", member, now.Add(2*time.Second))
			coordinator.Plan("Leader", leader, now.Add(3*time.Second))

			test.assert(t, coordinator)
			if until := coordinator.teams[1].cooldownUntil; !until.Equal(now.Add(3 * time.Second).Add(config.TeamRecreateDelay)) {
				t.Fatalf("cooldownUntil = %s, want %s", until,
					now.Add(3*time.Second).Add(config.TeamRecreateDelay))
			}
		})
	}
}

func TestAdminDismissCooldownAllowsManualPartyThenRecreatesConfiguredTeam(t *testing.T) {
	coordinator, config, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)
	coordinator.kins["ritual"] = &kinRuntime{
		spec:  &KinSpec{Name: "Ritual", LeaderName: "Leader"},
		state: kinTravel,
		party: []string{"Leader", "Member"},
	}

	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatal(err)
	}
	assertTeamCommand(t, coordinator.Plan("Leader", leader, now.Add(time.Second)), gsteam.CommandDismiss)
	assertTeamCommand(t, coordinator.Plan("Member", member, now.Add(time.Second)), gsteam.CommandLeave)
	leader.TeamID, leader.TeamLeaderID, leader.TeamMembers = 0, 0, nil
	member.TeamID, member.TeamLeaderID, member.TeamMembers = 0, 0, nil
	coordinator.Plan("Member", member, now.Add(2*time.Second))
	coordinator.Plan("Leader", leader, now.Add(3*time.Second))
	cooldownUntil := coordinator.teams[1].cooldownUntil
	if plan := coordinator.Plan("Leader", leader, now.Add(4*time.Second)); len(plan.Packets) != 0 {
		t.Fatalf("configured team recreated during Admin cooldown: %+v", plan)
	}

	if !coordinator.AllowTeamInvite("Leader", "ManualCaptain") ||
		!coordinator.AllowTeamInvite("Member", "ManualCaptain") {
		t.Fatal("released ritual still blocked a manual invitation during Admin cooldown")
	}
	manualLeader := leader
	manualLeader.TeamID = 88
	manualLeader.TeamLeaderID = gsscript.PlayerID(303)
	manualLeader.TeamMembers = []string{"ManualCaptain", "Leader", "Member"}
	manualMember := member
	manualMember.TeamID = 88
	manualMember.TeamLeaderID = gsscript.PlayerID(303)
	manualMember.TeamMembers = []string{"ManualCaptain", "Leader", "Member"}
	for role, snapshot := range map[string]Snapshot{"Leader": manualLeader, "Member": manualMember} {
		plan := coordinator.Plan(role, snapshot, now.Add(5*time.Second))
		if len(plan.Packets) != 0 {
			t.Fatalf("%s manual party plan = %+v, want party retained during cooldown", role, plan)
		}
	}

	plan := coordinator.Plan("Leader", manualLeader, cooldownUntil.Add(-time.Second))
	if len(plan.Packets) != 0 {
		t.Fatalf("configured team recreated before cooldown while manual party existed: %+v", plan)
	}

	coordinator.Plan("Member", member, cooldownUntil.Add(-500*time.Millisecond))
	plan = coordinator.Plan("Leader", leader, cooldownUntil.Add(time.Second))
	assertTeamCommand(t, plan, gsteam.CommandCreate)
	if coordinator.teams[1].cooldownUntil != (time.Time{}) {
		t.Fatalf("cooldown was not cleared after %s", config.TeamRecreateDelay)
	}
}

func TestAdminDismissIsRateLimited(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	coordinator.config.ActionInterval = 2 * time.Second
	leader := Snapshot{
		Generation:   1,
		PlayerID:     gsscript.PlayerID(101),
		TeamID:       77,
		TeamLeaderID: gsscript.PlayerID(101),
		TeamMembers:  []string{"Leader"},
	}
	coordinator.Plan("Leader", leader, now)
	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatal(err)
	}
	assertTeamCommand(t, coordinator.Plan("Leader", leader, now.Add(3*time.Second)), gsteam.CommandDismiss)
	plan := coordinator.Plan("Leader", leader, now.Add(3100*time.Millisecond))
	if len(plan.Packets) != 0 {
		t.Fatalf("duplicate dismiss was not rate-limited: %+v", plan)
	}
}

func TestAdminDismissRejectsOfflineOrFreeConfiguredTeam(t *testing.T) {
	coordinator, _, _ := configuredTeamCoordinator(t)
	coordinator.Unregister("Leader", 1)
	coordinator.Unregister("Member", 1)
	if _, err := coordinator.RequestTeamDismiss("team", "77"); err == nil {
		t.Fatal("offline/nonexistent server team was accepted")
	}
	if summaries := coordinator.TeamSummaries(); len(summaries) != 0 {
		t.Fatalf("offline summaries = %+v, want none", summaries)
	}
}

func TestAdminDismissAffectsOnlyBotsInSelectedServerTeam(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	leader := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 88,
		TeamLeaderID: gsscript.PlayerID(303), TeamMembers: []string{"ManualCaptain", "Member"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)
	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatal(err)
	}
	assertTeamCommand(t, coordinator.Plan("Leader", leader, now.Add(time.Second)), gsteam.CommandDismiss)
	if plan := coordinator.Plan("Member", member, now.Add(time.Second)); len(plan.Packets) != 0 {
		t.Fatalf("unselected server team received command: %+v", plan)
	}
}

func TestAdminDismissCooldownIncludesConfiguredTeamsFromCaptainRoster(t *testing.T) {
	coordinator, _, now := configuredTeamCoordinator(t)
	otherSpec := &TeamSpec{Number: 2, LeaderName: "OtherLeader", MemberNames: []string{"OtherLeader"}}
	coordinator.catalog.teams[2] = otherSpec
	coordinator.catalog.roles["otherleader"] = RoleInfo{
		RoleName: "OtherLeader", TeamNumber: 2, TeamPosition: 1,
	}
	coordinator.teams[2] = &teamRuntime{spec: otherSpec, invited: make(map[string]time.Time)}
	if !coordinator.Register("OtherLeader", 1) {
		t.Fatal("Register() rejected second configured-team leader")
	}

	leader := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(101), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member", "OtherLeader"},
	}
	member := Snapshot{
		Generation: 1, PlayerID: gsscript.PlayerID(202), TeamID: 77,
		TeamLeaderID: gsscript.PlayerID(101), TeamMembers: []string{"Leader", "Member", "OtherLeader"},
	}
	coordinator.Plan("Leader", leader, now)
	coordinator.Plan("Member", member, now)
	if _, err := coordinator.RequestTeamDismiss("team", "77"); err != nil {
		t.Fatal(err)
	}

	leader.TeamID, leader.TeamLeaderID, leader.TeamMembers = 0, 0, nil
	member.TeamID, member.TeamLeaderID, member.TeamMembers = 0, 0, nil
	coordinator.Plan("Member", member, now.Add(time.Second))
	coordinator.Plan("Leader", leader, now.Add(2*time.Second))
	if coordinator.teams[1].cooldownUntil.IsZero() || coordinator.teams[2].cooldownUntil.IsZero() {
		t.Fatalf("cooldowns = team1:%s team2:%s; want both affected configured teams paused",
			coordinator.teams[1].cooldownUntil, coordinator.teams[2].cooldownUntil)
	}
}

func assertTeamCommand(t *testing.T, plan Plan, command uint8) {
	t.Helper()
	if len(plan.Packets) != 1 || len(plan.Packets[0]) < 4 ||
		plan.Packets[0][0] != gsteam.ProtocolC2S || plan.Packets[0][3] != command {
		t.Fatalf("plan = %+v, want team command %d", plan, command)
	}
}

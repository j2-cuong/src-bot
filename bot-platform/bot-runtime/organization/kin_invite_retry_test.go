package organization

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

func TestKinInviteRetriesUnacknowledgedAttemptAfterSyncTimeout(t *testing.T) {
	coordinator, kin, leader, roster, now := kinInviteRetryFixture(t)

	plan, done := coordinator.stepKinInvite(kin, leader, roster, now)
	assertKinInvitePlan(t, plan, done, 102)

	plan, done = coordinator.stepKinInvite(kin, leader, roster,
		now.Add(coordinator.config.SyncTimeout-time.Nanosecond))
	if !done || len(plan.Packets) != 0 {
		t.Fatalf("attempt before SyncTimeout = (%+v, %v), want no resend", plan, done)
	}

	plan, done = coordinator.stepKinInvite(kin, leader, roster,
		now.Add(coordinator.config.SyncTimeout))
	assertKinInvitePlan(t, plan, done, 102)
}

func TestKinInviteGenerationChangeAllowsImmediateResend(t *testing.T) {
	coordinator, kin, leader, roster, now := kinInviteRetryFixture(t)

	plan, done := coordinator.stepKinInvite(kin, leader, roster, now)
	assertKinInvitePlan(t, plan, done, 102)

	target := coordinator.roles["member"]
	target.snapshot.Generation = 2
	target.snapshot.PlayerID = 202
	plan, done = coordinator.stepKinInvite(kin, leader, roster, now.Add(time.Second))
	assertKinInvitePlan(t, plan, done, 202)

	attempt := kin.invited["member"]
	if attempt.generation != 2 {
		t.Fatalf("attempt generation = %d, want 2", attempt.generation)
	}
}

func TestKinInviteRosterMembershipClearsAttempt(t *testing.T) {
	coordinator, kin, leader, roster, now := kinInviteRetryFixture(t)

	plan, done := coordinator.stepKinInvite(kin, leader, roster, now)
	assertKinInvitePlan(t, plan, done, 102)
	if _, ok := kin.invited["member"]; !ok {
		t.Fatal("invite attempt was not recorded")
	}

	roster.Members = append(roster.Members, gskin.Member{
		MemberID: 2,
		PlayerID: 102,
		Figure:   gskin.FigureSigned,
		Name:     "Member",
	})
	plan, done = coordinator.stepKinInvite(kin, leader, roster, now.Add(time.Second))
	if !done || len(plan.Packets) != 0 {
		t.Fatalf("member already in roster = (%+v, %v), want no invite", plan, done)
	}
	if _, ok := kin.invited["member"]; ok {
		t.Fatal("roster membership did not clear invite attempt")
	}
}

func kinInviteRetryFixture(t *testing.T) (*Coordinator, *kinRuntime, *roleState, *gskin.BaseInfo, time.Time) {
	t.Helper()
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)

	kinID := gsscript.KinID(77)
	leader := coordinator.roles["leader"]
	leader.snapshot = Snapshot{
		Generation: 1,
		PlayerID:   101,
		Kin: gskin.State{
			KinID:    kinID,
			MemberID: 1,
			Figure:   gskin.FigureCaptain,
		},
	}
	target := coordinator.roles["member"]
	target.online = true
	target.snapshot = Snapshot{
		Generation: 1,
		PlayerID:   102,
		Level:      config.KinInviteMinLevel,
		Camp:       gsscript.Camp(1),
	}
	roster := &gskin.BaseInfo{
		KinID: kinID,
		Name:  "Founders",
		Members: []gskin.Member{{
			MemberID: 1,
			PlayerID: 101,
			Figure:   gskin.FigureCaptain,
			Name:     "Leader",
		}},
	}
	return coordinator, coordinator.kins["founders"], leader, roster,
		time.Unix(1_700_053_000, 0)
}

func assertKinInvitePlan(t *testing.T, plan Plan, done bool, wantPlayerID int32) {
	t.Helper()
	if done || len(plan.Packets) != 1 {
		t.Fatalf("invite plan = (%+v, %v), want one pending invite", plan, done)
	}
	call, err := gsscript.ParseCall(plan.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if action, ok := call.StringField(1); !ok || action != "InviteAdd" {
		t.Fatalf("action = %q, %v; want InviteAdd", action, ok)
	}
	if playerID, ok := call.IntField(2); !ok || playerID != wantPlayerID {
		t.Fatalf("target player ID = %d, %v; want %d", playerID, ok, wantPlayerID)
	}
}

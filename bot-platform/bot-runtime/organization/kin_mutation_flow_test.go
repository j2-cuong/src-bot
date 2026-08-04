package organization

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

func kinMutationCatalog(t *testing.T, config Config) *Catalog {
	t.Helper()
	records := []accounts.Account{
		{CharacterData: accounts.CharacterData{
			Sequence: 1, RoleName: "Leader", KinName: "TestKin",
			KinLeaderName: "Leader", KinAssistantName: "Member",
		}},
		{CharacterData: accounts.CharacterData{
			Sequence: 2, RoleName: "Member", KinName: "TestKin",
			KinLeaderName: "Leader", KinAssistantName: "Member",
		}},
	}
	catalog, err := BuildCatalog(records, config)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestKinJoinPromoteAssistantRefreshFlow(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.InviteEnabled = false
	config.ActionInterval = 0
	config.RefreshInterval = time.Hour
	coordinator := New(config, kinMutationCatalog(t, config))
	coordinator.Register("Leader", 1)

	const kinID = gsscript.KinID(77)
	const memberID = gsscript.KinMemberID(2)
	now := time.Unix(1_800_000_000, 0)
	base := Snapshot{
		Generation: 1,
		PlayerID:   101,
		Kin: gskin.State{
			KinID: kinID, MemberID: 1, Figure: gskin.FigureCaptain,
		},
	}
	base.KinRoster = rosterWithMember(kinID, 0)
	plan := coordinator.Plan("Leader", base, now)
	if len(plan.Packets) != 0 {
		t.Fatalf("pre-join plan = %+v", plan)
	}

	coordinator.OnKinMemberAdded("Leader")
	base.KinRoster = nil
	plan = coordinator.Plan("Leader", base, now.Add(time.Second))
	assertKinFullRefresh(t, plan)

	base.KinRoster = rosterWithMember(kinID, gskin.FigureSigned)
	plan = coordinator.Plan("Leader", base, now.Add(2*time.Second))
	assertKinMutation(t, plan, "Member2Regular", KinMutationPromote, memberID)
	if len(plan.Packets) != 1 {
		t.Fatalf("promote packets = %d, want RPC only", len(plan.Packets))
	}
	coordinator.ConfirmPlanSent("Leader", plan, now.Add(2*time.Second))

	coordinator.OnKinMemberPromoted("Leader", memberID)
	base.KinRoster = nil
	plan = coordinator.Plan("Leader", base, now.Add(3*time.Second))
	assertKinFullRefresh(t, plan)

	base.KinRoster = rosterWithMember(kinID, gskin.FigureRegular)
	plan = coordinator.Plan("Leader", base, now.Add(4*time.Second))
	assertKinMutation(t, plan, "SetAssistant", KinMutationSetAssistant, memberID)
	if len(plan.Packets) != 1 {
		t.Fatalf("assistant packets = %d, want RPC only", len(plan.Packets))
	}
	coordinator.ConfirmPlanSent("Leader", plan, now.Add(4*time.Second))
	kin := coordinator.kins["testkin"]
	if !kin.lastAssistant.IsZero() {
		t.Fatalf("assistant cooldown started before callback: %v", kin.lastAssistant)
	}

	callbackAt := now.Add(5 * time.Second)
	coordinator.OnKinAssistantSet("Leader", callbackAt)
	if !kin.lastAssistant.Equal(callbackAt) {
		t.Fatalf("assistant cooldown = %v, want callback time %v", kin.lastAssistant, callbackAt)
	}
	base.KinRoster = nil
	plan = coordinator.Plan("Leader", base, now.Add(6*time.Second))
	assertKinFullRefresh(t, plan)

	base.KinRoster = rosterWithMember(kinID, gskin.FigureAssistant)
	plan = coordinator.Plan("Leader", base, now.Add(7*time.Second))
	if len(plan.Packets) != 0 || kin.state != kinDone {
		t.Fatalf("final plan = %+v, want done", plan)
	}
}

func TestKinMutationBookkeepingRequiresConfirmedSend(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.InviteEnabled = false
	config.ActionInterval = 0
	config.SyncTimeout = 5 * time.Second
	coordinator := New(config, kinMutationCatalog(t, config))
	coordinator.Register("Leader", 1)

	now := time.Unix(1_800_000_100, 0)
	snapshot := Snapshot{
		Generation: 1, PlayerID: 101,
		Kin:       gskin.State{KinID: 77, MemberID: 1, Figure: gskin.FigureCaptain},
		KinRoster: rosterWithMember(77, gskin.FigureRegular),
	}
	failedPlan := coordinator.Plan("Leader", snapshot, now)
	assertKinMutation(t, failedPlan, "SetAssistant", KinMutationSetAssistant, 2)

	// Simulate Organizer.Send returning an error by not confirming failedPlan.
	retry := coordinator.Plan("Leader", snapshot, now.Add(time.Second))
	assertKinMutation(t, retry, "SetAssistant", KinMutationSetAssistant, 2)
	kin := coordinator.kins["testkin"]
	if !kin.lastAssistant.IsZero() || !kin.assistantAsked.IsZero() {
		t.Fatalf("failed send changed assistant timers: %+v", kin)
	}

	coordinator.ConfirmPlanSent("Leader", retry, now.Add(time.Second))
	waiting := coordinator.Plan("Leader", snapshot, now.Add(2*time.Second))
	if len(waiting.Packets) != 0 {
		t.Fatalf("waiting plan = %+v", waiting)
	}
	retry = coordinator.Plan("Leader", snapshot, now.Add(7*time.Second))
	assertKinMutation(t, retry, "SetAssistant", KinMutationSetAssistant, 2)
}

func TestKinPromoteIntervalStartsAfterConfirmedSend(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.InviteEnabled = false
	config.OfficeEnabled = false
	config.ActionInterval = 0
	config.PromoteInterval = 5 * time.Second
	coordinator := New(config, kinMutationCatalog(t, config))
	coordinator.Register("Leader", 1)

	now := time.Unix(1_800_000_200, 0)
	snapshot := Snapshot{
		Generation: 1, PlayerID: 101,
		Kin:       gskin.State{KinID: 77, MemberID: 1, Figure: gskin.FigureCaptain},
		KinRoster: rosterWithMember(77, gskin.FigureSigned),
	}
	failedPlan := coordinator.Plan("Leader", snapshot, now)
	assertKinMutation(t, failedPlan, "Member2Regular", KinMutationPromote, 2)

	// No confirmation means no send interval or SyncTimeout retry penalty.
	retry := coordinator.Plan("Leader", snapshot, now.Add(time.Second))
	assertKinMutation(t, retry, "Member2Regular", KinMutationPromote, 2)
	coordinator.ConfirmPlanSent("Leader", retry, now.Add(time.Second))

	coordinator.OnKinMemberPromoted("Leader", 2)
	waiting := coordinator.Plan("Leader", snapshot, now.Add(2*time.Second))
	if len(waiting.Packets) != 0 {
		t.Fatalf("promote interval plan = %+v", waiting)
	}
	retry = coordinator.Plan("Leader", snapshot, now.Add(6*time.Second))
	assertKinMutation(t, retry, "Member2Regular", KinMutationPromote, 2)
}

func TestKinMutationPlanDefersReadyFriendship(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.InviteEnabled = false
	config.ActionInterval = 0
	config.FriendshipInterval = 0
	coordinator := New(config, kinMutationCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)

	now := time.Unix(1_800_000_300, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1, PlayerID: 102,
		Kin: gskin.State{KinID: 77, MemberID: 2, Figure: gskin.FigureSigned},
	}, now)
	plan := coordinator.Plan("Leader", Snapshot{
		Generation: 1, PlayerID: 101,
		Kin:       gskin.State{KinID: 77, MemberID: 1, Figure: gskin.FigureCaptain},
		KinRoster: rosterWithMember(77, gskin.FigureSigned),
	}, now.Add(time.Second))

	assertKinMutation(t, plan, "Member2Regular", KinMutationPromote, 2)
	if len(plan.Packets) != 1 {
		t.Fatalf("mutation plan appended friendship packet: %+v", plan)
	}
}

func rosterWithMember(kinID gsscript.KinID, memberFigure gskin.Figure) *gskin.BaseInfo {
	members := []gskin.Member{{
		MemberID: 1, PlayerID: 101, Figure: gskin.FigureCaptain, Name: "Leader",
	}}
	if memberFigure != 0 {
		members = append(members, gskin.Member{
			MemberID: 2, PlayerID: 102, Figure: memberFigure, Name: "Member",
		})
	}
	return &gskin.BaseInfo{KinID: kinID, Name: "TestKin", Members: members}
}

func assertKinFullRefresh(t *testing.T, plan Plan) {
	t.Helper()
	want := gskin.BuildRefreshFull()
	if len(plan.Packets) != 1 || string(plan.Packets[0]) != string(want) {
		t.Fatalf("plan = %+v, want one BASEINFO -1 refresh", plan)
	}
}

func assertKinMutation(t *testing.T, plan Plan, action string, kind KinMutationKind,
	memberID gsscript.KinMemberID) {
	t.Helper()
	if len(plan.Packets) != 1 {
		t.Fatalf("plan = %+v, want one mutation packet", plan)
	}
	call, err := gsscript.ParseCall(plan.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	gotAction, ok := call.StringField(1)
	if !ok || gotAction != action {
		t.Fatalf("action = %q, %v; want %q", gotAction, ok, action)
	}
	if plan.KinMutation.Kind != kind || plan.KinMutation.MemberID != memberID {
		t.Fatalf("mutation = %+v, want kind=%d member=%d", plan.KinMutation, kind, memberID)
	}
}

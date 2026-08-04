package organization

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
)

func TestKinInviteSkipDiagnosticIsDeduplicatedAndClearsWhenEligible(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)
	coordinator.Register("Member", 1)

	now := time.Unix(1_700_051_000, 0)
	coordinator.Plan("Member", Snapshot{
		Generation: 1,
		PlayerID:   102,
		Camp:       gsscript.Camp(1),
	}, now)
	kinID := gsscript.KinID(77)
	leader := Snapshot{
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
	}

	coordinator.Plan("Leader", leader, now)
	events := coordinator.DrainEvents()
	if got := countOrganizationEvents(events, "ORG_KIN_INVITE_SKIP"); got != 1 {
		t.Fatalf("first scan emitted %d skip diagnostics, want 1: %+v", got, events)
	}
	coordinator.Plan("Leader", leader, now.Add(time.Second))
	if events := coordinator.DrainEvents(); countOrganizationEvents(events, "ORG_KIN_INVITE_SKIP") != 0 {
		t.Fatalf("unchanged skip reason was logged again: %+v", events)
	}

	coordinator.Plan("Member", Snapshot{
		Generation: 1,
		PlayerID:   102,
		Level:      config.KinInviteMinLevel,
		Camp:       gsscript.Camp(1),
	}, now.Add(2*time.Second))
	plan := coordinator.Plan("Leader", leader, now.Add(2*time.Second))
	if len(plan.Packets) != 1 {
		t.Fatalf("eligible member plan = %+v, want one Kin invite", plan)
	}
	call, err := gsscript.ParseCall(plan.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if action, ok := call.StringField(1); !ok || action != "InviteAdd" {
		t.Fatalf("action = %q, %v; want InviteAdd", action, ok)
	}
	if status := coordinator.KinSummaries()[0].InviteStatus; status != "" {
		t.Fatalf("InviteStatus = %q, want cleared after target became eligible", status)
	}
}

func TestKinInviteWaitRosterDiagnosticIsDeduplicated(t *testing.T) {
	config := DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	coordinator := New(config, foundingTeamCatalog(t, config))
	coordinator.Register("Leader", 1)

	now := time.Unix(1_700_052_000, 0)
	leader := Snapshot{
		Generation: 1,
		PlayerID:   101,
		Kin:        gskin.State{KinID: 77, MemberID: 1, Figure: gskin.FigureCaptain},
	}
	coordinator.Plan("Leader", leader, now)
	events := coordinator.DrainEvents()
	if got := countOrganizationEvents(events, "ORG_KIN_INVITE_WAIT"); got != 1 {
		t.Fatalf("first wait emitted %d diagnostics, want 1: %+v", got, events)
	}
	coordinator.Plan("Leader", leader, now.Add(time.Second))
	if events := coordinator.DrainEvents(); countOrganizationEvents(events, "ORG_KIN_INVITE_WAIT") != 0 {
		t.Fatalf("unchanged roster wait was logged again: %+v", events)
	}
	if status := coordinator.KinSummaries()[0].InviteStatus; status != "roster_missing" {
		t.Fatalf("InviteStatus = %q, want roster_missing", status)
	}
}

func countOrganizationEvents(events []Event, name string) int {
	count := 0
	for _, event := range events {
		if event.Name == name {
			count++
		}
	}
	return count
}

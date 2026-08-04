package botbehavior

import (
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gstong"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/organization"
)

func TestOrganizerSnapshotKeepsObservedOrganizationState(t *testing.T) {
	kinRoster := &gskin.BaseInfo{KinID: 11, Name: "TestKin"}
	tongBase := &gstong.BaseInfo{TongID: 21, Name: "TestTong"}
	tongKins := &gstong.AllKinInfo{Kins: []gstong.KinEntry{{KinID: 11, Name: "TestKin"}}}
	organizer := &Organizer{
		world:      gsworld.NewWorld(),
		character:  gschar.NewTracker(),
		team:       &TeamState{},
		mover:      &Mover{},
		generation: 7,
		kinState: gskin.State{
			KinID:    gsscript.KinID(11),
			MemberID: gsscript.KinMemberID(12),
			TongID:   gsscript.TongID(21),
			Figure:   gskin.FigureCaptain,
		},
		kinRoster: kinRoster,
		tongBase:  tongBase,
		tongKins:  tongKins,
	}

	snapshot := organizer.snapshot()
	if snapshot.Kin.KinID != 11 || snapshot.Kin.MemberID != 12 || snapshot.Kin.TongID != 21 {
		t.Fatalf("Kin state lost from snapshot: %+v", snapshot.Kin)
	}
	if snapshot.KinRoster != kinRoster || snapshot.TongBase != tongBase || snapshot.TongKins != tongKins {
		t.Fatalf("organization pointers lost from snapshot: roster=%p tong=%p kins=%p",
			snapshot.KinRoster, snapshot.TongBase, snapshot.TongKins)
	}
}

func TestTeamCreateAcknowledgementFeedsCoordinatorAndAdminSummary(t *testing.T) {
	config := organization.DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	config.TravelEnabled = false
	config.RequireYangzhou = false
	catalog, err := organization.BuildCatalog([]accounts.Account{{
		CharacterData: accounts.CharacterData{
			Sequence: 1, TeamNumber: 1, TeamPosition: 1,
			RoleName: "Leader", KinName: "TestKin", KinLeaderName: "Leader",
		},
	}}, config)
	if err != nil {
		t.Fatal(err)
	}
	coordinator := organization.New(config, catalog)
	if !coordinator.Register("Leader", 1) {
		t.Fatal("Register() failed")
	}

	team := NewTeamState(DefaultConfig(), botlog.New("test", "Leader", false), &captureSender{}, testRandom())
	team.SetSelfName("Leader")
	team.SetSelfPlayerID(101)
	payload := make([]byte, 8)
	payload[0] = gsteam.ProtocolS2C
	payload[3] = gsteam.SyncCreateOK
	gsprotocol.PutU32(payload, 4, 77)
	team.Handle(gsprotocol.Packet{Protocol: gsteam.ProtocolS2C, Payload: payload}, time.Now())

	organizer := &Organizer{
		world: gsworld.NewWorld(), character: gschar.NewTracker(), team: team,
		mover: &Mover{}, coordinator: coordinator, role: "Leader", generation: 1,
	}
	snapshot := organizer.snapshot()
	snapshot.PlayerID = 101
	now := time.Unix(1_700_800_000, 0)
	for step := 0; step < 3; step++ {
		plan := coordinator.Plan("Leader", snapshot, now.Add(time.Duration(step)*time.Second))
		for _, packet := range plan.Packets {
			if len(packet) >= 4 && packet[0] == gsteam.ProtocolC2S && packet[3] == gsteam.CommandCreate {
				t.Fatal("coordinator repeated team creation after server acknowledgement")
			}
		}
	}

	summaries := coordinator.TeamSummaries()
	if len(summaries) != 1 || summaries[0].TeamID != 77 || summaries[0].Leader != "Leader" ||
		len(summaries[0].Members) != 1 || summaries[0].Members[0] != "Leader" {
		t.Fatalf("admin summaries = %+v, want live server team 77", summaries)
	}
}

func TestOrganizerRoutesKinCreateRejectionCallback(t *testing.T) {
	config := organization.DefaultConfig()
	config.Enabled = true
	config.TravelEnabled = false
	config.RequireYangzhou = false
	config.ActionInterval = 0
	catalog, err := organization.BuildCatalog([]accounts.Account{{
		CharacterData: accounts.CharacterData{
			Sequence: 1, TeamNumber: 1, TeamPosition: 1,
			RoleName: "Leader", KinName: "HuyếtẢnh", KinLeaderName: "Leader",
		},
	}}, config)
	if err != nil {
		t.Fatal(err)
	}
	coordinator := organization.New(config, catalog)
	if !coordinator.Register("Leader", 1) {
		t.Fatal("Register() failed")
	}
	organizer := &Organizer{
		log: botlog.New("test", "Leader", false), coordinator: coordinator,
		role: "Leader", registered: true,
	}

	now := time.Unix(1_700_700_000, 0)
	snapshot := organization.Snapshot{
		Generation: 1, PlayerID: 101, Level: config.KinCreateMinLevel,
		Camp: 1, Cash: uint32(config.CashCreateKin), HasCash: true,
		TeamID: 77, TeamLeaderID: 101, TeamMembers: []string{"Leader"},
	}
	for step := 0; step < 5; step++ {
		coordinator.Plan("Leader", snapshot, now.Add(time.Duration(step)*time.Second))
	}
	coordinator.DrainEvents()

	organizer.onCallback(gsscript.Table(
		gsscript.Str("Kin:CreateKinResult_C2"),
		gsscript.Str("HuyếtẢnh"),
		gsscript.Int(1),
		gsscript.Int(-2),
		gsscript.Str("name_characters"),
	), "s2c_scriptcall", now.Add(6*time.Second))

	events := coordinator.DrainEvents()
	for _, event := range events {
		if event.Name == "ORG_KIN_CREATE_REJECTED" {
			return
		}
	}
	t.Fatalf("events = %+v, want routed rejection", events)
}

func TestOrganizerRoutesKinInviteCallbackToAutomaticReply(t *testing.T) {
	const kinID = uint32(3325499811)
	config := organization.DefaultConfig()
	config.Enabled = true
	config.ActionInterval = 0
	config.TravelEnabled = false
	config.RequireYangzhou = false
	catalog, err := organization.BuildCatalog([]accounts.Account{
		{CharacterData: accounts.CharacterData{
			Sequence: 1, RoleName: "Leader", KinName: "TestKin", KinLeaderName: "Leader",
		}},
		{CharacterData: accounts.CharacterData{
			Sequence: 2, RoleName: "Member", KinName: "TestKin", KinLeaderName: "Leader",
		}},
	}, config)
	if err != nil {
		t.Fatal(err)
	}
	coordinator := organization.New(config, catalog)
	if !coordinator.Register("Member", 1) {
		t.Fatal("Register() failed")
	}
	organizer := &Organizer{
		log: botlog.New("test", "Member", false), coordinator: coordinator,
		role: "Member", registered: true,
	}

	payload, err := gsscript.BuildCall(gsscript.Table(
		gsscript.Str("Kin:InviteAdd_C2"),
		gsscript.Uint32(kinID),
		gsscript.Int(7),
		gsscript.Str("TestKin"),
		gsscript.Str("Leader"),
	))
	if err != nil {
		t.Fatal(err)
	}
	payload[0] = gsscript.ProtocolS2C
	now := time.Unix(1_700_900_000, 0)
	if !organizer.Handle(gsprotocol.Packet{
		Protocol: gsscript.ProtocolS2C,
		Payload:  payload,
	}, now) {
		t.Fatal("Organizer did not handle s2c_scriptcall")
	}

	plan := coordinator.Plan("Member", organization.Snapshot{
		Generation: 1,
		PlayerID:   202,
		Level:      config.KinInviteMinLevel,
		Camp:       1,
	}, now.Add(time.Second))
	if len(plan.Packets) != 1 {
		t.Fatalf("reply packet count = %d, want 1; plan=%+v", len(plan.Packets), plan)
	}
	value, err := gsscript.ParseCall(plan.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := len(value.Array); got != 5 {
		t.Fatalf("reply field count = %d, want 5", got)
	}
	if got, ok := value.Uint32Field(2); !ok || got != kinID {
		t.Fatalf("KinID = %d, %v; want %d", got, ok, kinID)
	}
	wantStrings := map[int]string{0: "KinCmd", 1: "InviteAddReply"}
	for index, want := range wantStrings {
		got, ok := value.StringField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %q, %v; want %q", index, got, ok, want)
		}
	}
	wantInts := map[int]int32{3: 7, 4: 1}
	for index, want := range wantInts {
		got, ok := value.IntField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %d, %v; want %d", index, got, ok, want)
		}
	}
}

func TestOrganizerKinMutationCallbacksInvalidateLocalAndSharedRoster(t *testing.T) {
	tests := []struct {
		name     string
		callback gsscript.Value
	}{
		{
			name: "member added",
			callback: gsscript.Table(
				gsscript.Str("Kin:MemberAdd_C2"), gsscript.Int(2),
				gsscript.Uint32(102), gsscript.Uint32(2),
			),
		},
		{
			name: "member promoted",
			callback: gsscript.Table(
				gsscript.Str("Kin:Member2Regular_C2"), gsscript.Uint32(2), gsscript.Str("Member"),
			),
		},
		{
			name: "assistant set",
			callback: gsscript.Table(
				gsscript.Str("Kin:SetAssistant_C2"), gsscript.Int(3),
				gsscript.Uint32(2), gsscript.Str("Member"),
			),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := organization.DefaultConfig()
			catalog, err := organization.BuildCatalog([]accounts.Account{
				{CharacterData: accounts.CharacterData{
					Sequence: 1, RoleName: "Leader", KinName: "TestKin",
					KinLeaderName: "Leader", KinAssistantName: "Member",
				}},
				{CharacterData: accounts.CharacterData{
					Sequence: 2, RoleName: "Member", KinName: "TestKin",
					KinLeaderName: "Leader", KinAssistantName: "Member",
				}},
			}, config)
			if err != nil {
				t.Fatal(err)
			}
			coordinator := organization.New(config, catalog)
			coordinator.Register("Leader", 1)
			coordinator.ObserveKinState("Leader", gskin.State{
				KinID: 77, MemberID: 1, Figure: gskin.FigureCaptain,
			})
			roster := &gskin.BaseInfo{
				KinID: 77, Name: "TestKin",
				Members: []gskin.Member{
					{MemberID: 1, Figure: gskin.FigureCaptain, Name: "Leader"},
					{MemberID: 2, Figure: gskin.FigureSigned, Name: "Member"},
				},
			}
			coordinator.ObserveKinRoster("Leader", *roster)
			organizer := &Organizer{
				log: botlog.New("test", "Leader", false), coordinator: coordinator,
				role: "Leader", kinRoster: roster,
			}

			organizer.onCallback(test.callback, "test", time.Unix(1_800_000_000, 0))
			if organizer.kinRoster != nil {
				t.Fatal("Organizer retained stale Kin roster")
			}
			summaries := coordinator.KinSummaries()
			if len(summaries) != 1 || summaries[0].RosterCount != 0 {
				t.Fatalf("shared roster was not invalidated: %+v", summaries)
			}
		})
	}
}

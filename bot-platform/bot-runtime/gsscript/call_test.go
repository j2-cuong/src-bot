package gsscript

import (
	"math"
	"testing"
)

func TestBuildKinCreateAttempt(t *testing.T) {
	packet, err := BuildKinCreateAttempt("HuyếtẢnh", Camp(2), 73)
	if err != nil {
		t.Fatal(err)
	}
	value, err := ParseCall(packet)
	if err != nil {
		t.Fatal(err)
	}
	wantStrings := map[int]string{0: "KinCmd", 1: "CreateKin", 2: "HuyếtẢnh"}
	for index, want := range wantStrings {
		got, ok := value.StringField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %q, %v; want %q", index, got, ok, want)
		}
	}
	if camp, ok := value.IntField(3); !ok || camp != 2 {
		t.Fatalf("camp = %d, %v; want 2", camp, ok)
	}
	if attempt, ok := value.IntField(4); !ok || attempt != 73 {
		t.Fatalf("attempt = %d, %v; want 73", attempt, ok)
	}
}

func TestBuildKinCreateAttemptRejectsNonPositiveAttempt(t *testing.T) {
	for _, attempt := range []int32{0, -1} {
		if _, err := BuildKinCreateAttempt("HuyếtẢnh", Camp(1), attempt); err == nil {
			t.Fatalf("attempt %d was accepted", attempt)
		}
	}
}

func TestBuildKinCreateKeepsLegacyShape(t *testing.T) {
	packet, err := BuildKinCreate("HuyếtẢnh", Camp(1))
	if err != nil {
		t.Fatal(err)
	}
	value, err := ParseCall(packet)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(value.Array); got != 4 {
		t.Fatalf("legacy field count = %d, want 4", got)
	}
}

func TestBuildKinInviteIncludesUnicodeTargetName(t *testing.T) {
	const (
		targetID   = PlayerID(12)
		targetName = "DươngKhang"
	)
	packet, err := BuildKinInvite(targetID, targetName)
	if err != nil {
		t.Fatal(err)
	}

	value, err := ParseCall(packet)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(value.Array); got != 4 {
		t.Fatalf("kin invite field count = %d, want 4", got)
	}
	wantStrings := map[int]string{0: "KinCmd", 1: "InviteAdd", 3: targetName}
	for index, want := range wantStrings {
		got, ok := value.StringField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %q, %v; want %q", index, got, ok, want)
		}
	}
	if target, ok := value.IntField(2); !ok || target != int32(targetID) {
		t.Fatalf("target PlayerID = %d, %v; want %d", target, ok, targetID)
	}
}

func TestBuildKinInviteRejectsMissingTargetIdentity(t *testing.T) {
	if _, err := BuildKinInvite(0, "DươngKhang"); err == nil {
		t.Fatal("zero target PlayerID was accepted")
	}
	if _, err := BuildKinInvite(PlayerID(12), ""); err == nil {
		t.Fatal("empty target name was accepted")
	}
}

func TestBuildKinInviteReplyPreservesHighUint32KinID(t *testing.T) {
	const kinID = KinID(3325499811)
	packet, err := BuildKinInviteReply(kinID, KinMemberID(1), true)
	if err != nil {
		t.Fatal(err)
	}
	value, err := ParseCall(packet)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := value.Uint32Field(2); !ok || got != uint32(kinID) {
		t.Fatalf("KinID = %d, %v; want %d", got, ok, kinID)
	}
	field, _ := value.Field(2)
	if field.Kind != KindFloat {
		t.Fatalf("high KinID kind = %d, want KindFloat", field.Kind)
	}
}

func TestOrganizationCommandsPreserveHighUint32IDs(t *testing.T) {
	const kinID = KinID(3325499811)
	tests := []struct {
		name  string
		build func() ([]byte, error)
		field int
	}{
		{
			name: "invite Kin member",
			build: func() ([]byte, error) {
				return BuildKinInvite(PlayerID(kinID), "Target")
			},
			field: 2,
		},
		{
			name: "officialize Kin member",
			build: func() ([]byte, error) {
				return BuildKinMember2Regular(kinID, KinMemberID(2))
			},
			field: 2,
		},
		{
			name: "appoint Tong vice master",
			build: func() ([]byte, error) {
				return BuildTongSetViceMaster(kinID, KinMemberID(1))
			},
			field: 3,
		},
		{
			name: "invite Kin into Tong",
			build: func() ([]byte, error) {
				return BuildTongInvite(PlayerID(kinID))
			},
			field: 2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			packet, err := test.build()
			if err != nil {
				t.Fatal(err)
			}
			value, err := ParseCall(packet)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := value.Uint32Field(test.field); !ok || got != uint32(kinID) {
				t.Fatalf("KinID = %d, %v; want %d", got, ok, kinID)
			}
		})
	}
}

func TestCallbackUint32ValidatesLuaNumbers(t *testing.T) {
	const want = uint32(3325499811)
	callback, ok := AsCallback(Table(Str("Kin:InviteAdd_C2"), Uint32(want)))
	if !ok {
		t.Fatal("AsCallback() failed")
	}
	if got, ok := callback.Uint32(0); !ok || got != want {
		t.Fatalf("Uint32() = %d, %v; want %d", got, ok, want)
	}

	invalid := []float64{-1, float64(uint64(1 << 32)), 1.5, math.NaN(), math.Inf(1)}
	for _, number := range invalid {
		callback.Args[0] = Value{Kind: KindFloat, Float: number}
		if got, ok := callback.Uint32(0); ok {
			t.Fatalf("Uint32(%v) = %d, true; want rejection", number, got)
		}
	}
}

func TestBuildRelationAddFriendMatchesServerDispatch(t *testing.T) {
	const target = "HoàngDung"
	packet, err := BuildRelationAddFriend(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet) == 0 || packet[0] != ProtocolC2S {
		t.Fatalf("protocol = %v, want c2s_scriptcall(%d)", packet, ProtocolC2S)
	}

	value, err := ParseCall(packet)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(value.Array); got != 4 {
		t.Fatalf("relation field count = %d, want 4", got)
	}
	wantStrings := map[int]string{0: "RelationCmd", 1: "AddRelation_C2S", 2: target}
	for index, want := range wantStrings {
		got, ok := value.StringField(index)
		if !ok || got != want {
			t.Fatalf("field %d = %q, %v; want %q", index, got, ok, want)
		}
	}
	if relationType, ok := value.IntField(3); !ok || relationType != 0 {
		t.Fatalf("relation type = %d, %v; want TMPFRIEND(0)", relationType, ok)
	}
}

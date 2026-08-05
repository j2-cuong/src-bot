package gscombat

import (
	"bytes"
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestBuildCastGolden(t *testing.T) {
	got := BuildCast(CastRequest{
		AntiBotKey: 0x01020304,
		MpsY:       0x11223344,
		SkillID:    0x55667788,
		MpsX:       -1,
	})
	want := []byte{
		0x4d,
		0x04, 0x03, 0x02, 0x01,
		0x44, 0x33, 0x22, 0x11,
		0x88, 0x77, 0x66, 0x55,
		0xff, 0xff, 0xff, 0xff,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildCast() = % x, want % x", got, want)
	}
}

func TestBuildAuraGolden(t *testing.T) {
	got := BuildAura(0x12345678)
	want := []byte{0x6b, 0x78, 0x56, 0x34, 0x12}
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildAura() = % x, want % x", got, want)
	}
	if got := BuildAura(0); !bytes.Equal(got, []byte{0x6b, 0, 0, 0, 0}) {
		t.Fatalf("BuildAura(0) = % x", got)
	}
}

func TestParseNetCommandSkillFailureGolden(t *testing.T) {
	payload := netCommandGolden()
	command, err := ParseNetCommand(payload)
	if err != nil {
		t.Fatal(err)
	}
	if command.NpcID != 0x11223344 || command.Command != CommandSkill ||
		command.X != -2 || command.Y != 0x01020304 ||
		command.Param1 != 0x55667788 || command.Param2 != -240 {
		t.Fatalf("unexpected command: %+v", command)
	}
	failure, ok := command.AsSkillFailure()
	if !ok {
		t.Fatal("do_skill negative Param2 was not classified as a failure")
	}
	if failure.NpcID != command.NpcID || failure.SkillID != command.Param1 ||
		failure.X != command.X || failure.Y != command.Y ||
		failure.Reason != SkillFailureRadius || !failure.Reason.Known() {
		t.Fatalf("unexpected failure: %+v", failure)
	}

	notFailure := command
	notFailure.Command = 4
	if _, ok := notFailure.AsSkillFailure(); ok {
		t.Fatal("non-skill command classified as skill failure")
	}
	notFailure = command
	notFailure.Param2 = 16
	if _, ok := notFailure.AsSkillFailure(); ok {
		t.Fatal("non-negative Param2 classified as skill failure")
	}
	unknown := command
	unknown.Param2 = -256 + 99
	unknownFailure, ok := unknown.AsSkillFailure()
	if !ok || unknownFailure.Reason.Known() {
		t.Fatalf("unknown failure reason was not preserved: %+v ok=%v", unknownFailure, ok)
	}
}

func TestParseDeathGolden(t *testing.T) {
	base := []byte{0x5a, 0x44, 0x33, 0x22, 0x11}
	death, err := ParseDeath(base)
	if err != nil {
		t.Fatal(err)
	}
	if death.NpcID != 0x11223344 || death.HasKiller {
		t.Fatalf("unexpected reference death: %+v", death)
	}

	extended := append(append([]byte(nil), base...), 0x88, 0x77, 0x66, 0x55)
	death, err = ParseDeath(extended)
	if err != nil {
		t.Fatal(err)
	}
	if !death.HasKiller || death.KillerID != 0x55667788 {
		t.Fatalf("unexpected extended death: %+v", death)
	}
}

func TestParseSkillCastGolden(t *testing.T) {
	payload := skillCastGolden()
	cast, err := ParseSkillCast(payload)
	if err != nil {
		t.Fatal(err)
	}
	if cast.MpsX != -1 || cast.MpsY != 0x11223344 || cast.SkillID != 0x12345 ||
		cast.SkillLevel != 10 || !cast.DeadlyStrike || cast.LauncherID != 0x55667788 {
		t.Fatalf("unexpected skill cast: %+v", cast)
	}
}

func TestParseSkillLevelObservationGolden(t *testing.T) {
	payload := []byte{
		0x61,
		0xef, 0xcd, 0xab, 0x14,
		0x07, 0x00, 0x00, 0x00,
		0xfe, 0xff,
	}
	observation, err := ParseSkillLevelObservation(payload)
	if err != nil {
		t.Fatal(err)
	}
	if observation.SkillID != 0xabcdef || observation.SkillLevel != 20 ||
		observation.RemainingPoints != 7 || observation.ExperiencePercent != -2 {
		t.Fatalf("unexpected observation: %+v", observation)
	}
}

func TestParseStateEffectRemovalGolden(t *testing.T) {
	effect, err := ParseStateEffect(stateRemovalGolden())
	if err != nil {
		t.Fatal(err)
	}
	if effect.AffectedID != 0x11223344 || effect.SkillID != 846 || effect.Level != 0 ||
		!effect.Removed || effect.MagicCount != 0 || len(effect.Magic) != 0 ||
		effect.LegacyTrailingByte {
		t.Fatalf("unexpected removed state: %+v", effect)
	}
}

func TestParseStateEffectLegacyAndCanonicalGolden(t *testing.T) {
	legacy := statePresentLegacyGolden()
	effect, err := ParseStateEffect(legacy)
	if err != nil {
		t.Fatal(err)
	}
	assertPresentState(t, effect, true)

	canonical := append([]byte(nil), legacy[:len(legacy)-1]...)
	gsprotocol.PutU16(canonical, 1, uint16(len(canonical)-1))
	effect, err = ParseStateEffect(canonical)
	if err != nil {
		t.Fatal(err)
	}
	assertPresentState(t, effect, false)
}

func TestParseStateEffectRejectsMalformedTail(t *testing.T) {
	payload := make([]byte, stateEffectBaseSize+21*magicAttributeSize)
	payload[0] = ProtocolStateEffectS2C
	gsprotocol.PutU16(payload, 1, uint16(len(payload)-1))
	packed := uint32(1) | uint32(1)<<14 | uint32(21)<<24
	gsprotocol.PutU32(payload, 7, packed)
	if _, err := ParseStateEffect(payload); err == nil {
		t.Fatal("magic count above native maximum was accepted")
	}

	removedWithMagic := make([]byte, stateEffectBaseSize+magicAttributeSize)
	removedWithMagic[0] = ProtocolStateEffectS2C
	gsprotocol.PutU16(removedWithMagic, 1, uint16(len(removedWithMagic)-1))
	gsprotocol.PutU32(removedWithMagic, 7, uint32(846)|uint32(1)<<24)
	if _, err := ParseStateEffect(removedWithMagic); err == nil {
		t.Fatal("removed state with magic tail was accepted")
	}

	extra := append(statePresentLegacyGolden(), 0)
	gsprotocol.PutU16(extra, 1, uint16(len(extra)-1))
	if _, err := ParseStateEffect(extra); err == nil {
		t.Fatal("more than one trailing byte was accepted")
	}
}

func TestParsePlayerReviveGolden(t *testing.T) {
	payload := []byte{0x89, 0x44, 0x33, 0x22, 0x11, 0x02}
	revive, err := ParsePlayerRevive(payload)
	if err != nil {
		t.Fatal(err)
	}
	if revive.NpcID != 0x11223344 || revive.Type != ReviveAcceptCure || !revive.Type.Known() {
		t.Fatalf("unexpected revive: %+v", revive)
	}
	payload[5] = 99
	revive, err = ParsePlayerRevive(payload)
	if err != nil || revive.Type.Known() {
		t.Fatalf("unknown revive type not preserved: %+v err=%v", revive, err)
	}
}

func TestFixedParsersRejectTruncationAndWrongProtocol(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		parse   func([]byte) error
	}{
		{"net_command", netCommandGolden(), func(data []byte) error { _, err := ParseNetCommand(data); return err }},
		{"death", []byte{0x5a, 1, 2, 3, 4}, func(data []byte) error { _, err := ParseDeath(data); return err }},
		{"skill_cast", skillCastGolden(), func(data []byte) error { _, err := ParseSkillCast(data); return err }},
		{"skill_level", []byte{0x61, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, func(data []byte) error { _, err := ParseSkillLevelObservation(data); return err }},
		{"revive", []byte{0x89, 1, 2, 3, 4, 0}, func(data []byte) error { _, err := ParsePlayerRevive(data); return err }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			for size := 0; size < len(test.payload); size++ {
				if err := test.parse(test.payload[:size]); err == nil {
					t.Fatalf("truncated size %d was accepted", size)
				}
			}
			wrong := append([]byte(nil), test.payload...)
			wrong[0] ^= 0xff
			if err := test.parse(wrong); err == nil {
				t.Fatal("wrong protocol was accepted")
			}
			extra := append(append([]byte(nil), test.payload...), 0)
			if err := test.parse(extra); err == nil {
				t.Fatal("oversized fixed packet was accepted")
			}
		})
	}
}

func TestStateEffectRejectsEveryTruncationAndLengthMismatch(t *testing.T) {
	payload := statePresentLegacyGolden()
	for size := 0; size < len(payload); size++ {
		if _, err := ParseStateEffect(payload[:size]); err == nil {
			t.Fatalf("truncated size %d was accepted", size)
		}
	}
	wrongProtocol := append([]byte(nil), payload...)
	wrongProtocol[0] = 0
	if _, err := ParseStateEffect(wrongProtocol); err == nil {
		t.Fatal("wrong protocol was accepted")
	}
	wrongLength := append([]byte(nil), payload...)
	gsprotocol.PutU16(wrongLength, 1, uint16(len(wrongLength)-2))
	if _, err := ParseStateEffect(wrongLength); err == nil {
		t.Fatal("mismatched wLength was accepted")
	}
}

func FuzzCombatParsers(f *testing.F) {
	f.Add(netCommandGolden())
	f.Add(skillCastGolden())
	f.Add(stateRemovalGolden())
	f.Add(statePresentLegacyGolden())
	f.Fuzz(func(t *testing.T, payload []byte) {
		_, _ = ParseNetCommand(payload)
		_, _ = ParseDeath(payload)
		_, _ = ParseSkillCast(payload)
		_, _ = ParseSkillLevelObservation(payload)
		_, _ = ParseStateEffect(payload)
		_, _ = ParsePlayerRevive(payload)
	})
}

func assertPresentState(t *testing.T, effect StateEffect, legacy bool) {
	t.Helper()
	if effect.AffectedID != 0x11223344 || effect.SkillID != 846 || effect.Level != 5 ||
		effect.StateType != 2 || effect.MagicCount != 1 || !effect.SaveOnDeath ||
		effect.LeftFrames != 18 || effect.TotalFrames != -1 || effect.Removed ||
		effect.LegacyTrailingByte != legacy || len(effect.Magic) != 1 {
		t.Fatalf("unexpected present state: %+v", effect)
	}
	wantMagic := MagicAttribute{Type: 7, Values: [3]int32{1, 2, 3}}
	if effect.Magic[0] != wantMagic {
		t.Fatalf("magic = %+v, want %+v", effect.Magic[0], wantMagic)
	}
}

func netCommandGolden() []byte {
	return []byte{
		0x59,
		0x44, 0x33, 0x22, 0x11,
		0x05,
		0xfe, 0xff, 0xff, 0xff,
		0x04, 0x03, 0x02, 0x01,
		0x88, 0x77, 0x66, 0x55,
		0x10, 0xff, 0xff, 0xff,
	}
}

func skillCastGolden() []byte {
	return []byte{
		0x5d,
		0xff, 0xff, 0xff, 0xff,
		0x45, 0x23, 0x81, 0x0a,
		0x44, 0x33, 0x22, 0x11,
		0x88, 0x77, 0x66, 0x55,
	}
}

func stateRemovalGolden() []byte {
	return []byte{
		0x87, 0x12, 0x00,
		0x44, 0x33, 0x22, 0x11,
		0x4e, 0x03, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
}

func statePresentLegacyGolden() []byte {
	return []byte{
		0x87, 0x23, 0x00,
		0x44, 0x33, 0x22, 0x11,
		0x4e, 0x43, 0x21, 0x81,
		0x12, 0x00, 0x00, 0x00,
		0xff, 0xff, 0xff, 0xff,
		0x07, 0x00, 0x00, 0x00,
		0x01, 0x00, 0x00, 0x00,
		0x02, 0x00, 0x00, 0x00,
		0x03, 0x00, 0x00, 0x00,
		0xab,
	}
}

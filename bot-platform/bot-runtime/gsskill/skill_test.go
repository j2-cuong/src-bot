package gsskill

import (
	"bytes"
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestBuildAndParseAddSkillPointGolden(t *testing.T) {
	want := []byte{
		0xb6, 0x0c, 0x00, 0x65, 0x00,
		0x02, 0x00, 0x00, 0x00,
		0x32, 0x00, 0x00, 0x00,
	}
	got := BuildAddSkillPoint(2, 50)
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildAddSkillPoint() = % x, want % x", got, want)
	}
	request, err := ParseAddSkillPoint(got)
	if err != nil {
		t.Fatal(err)
	}
	if request.RouteID != 2 || request.SkillID != 50 {
		t.Fatalf("unexpected request: %+v", request)
	}
}

func TestParseS2CGoldenSubprotocols(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		check   func(*testing.T, S2CEvent)
	}{
		{
			name: "add_skill",
			payload: []byte{
				0xd9, 0x14, 0x00, 0x00, 0x00,
				0x32, 0x00, 0x00, 0x00,
				0x01, 0x00, 0x00, 0x00,
				0xff, 0xff, 0xff, 0xff,
				0x0b, 0x00, 0x00, 0x00,
			},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillAdded)
				if !ok || got != (SkillAdded{SkillID: 50, Level: 1, Experience: -1, Slot: 11}) {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name:    "delete_skill",
			payload: []byte{0xd9, 0x08, 0x00, 0x01, 0x00, 0x32, 0x00, 0x00, 0x00},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillDeleted)
				if !ok || got.SkillID != 50 {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name: "set_level",
			payload: []byte{
				0xd9, 0x0c, 0x00, 0x02, 0x00,
				0x32, 0x00, 0x00, 0x00,
				0x0a, 0x00, 0x00, 0x00,
			},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillLevelSet)
				if !ok || got != (SkillLevelSet{SkillID: 50, Level: 10}) {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name: "set_experience",
			payload: []byte{
				0xd9, 0x0c, 0x00, 0x03, 0x00,
				0x32, 0x00, 0x00, 0x00,
				0xd2, 0x04, 0x00, 0x00,
			},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillExperienceSet)
				if !ok || got != (SkillExperienceSet{SkillID: 50, Experience: 1234}) {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name: "set_skill_forbidden",
			payload: []byte{
				0xd9, 0x0c, 0x00, 0x04, 0x00,
				0x32, 0x00, 0x00, 0x00,
				0x01, 0x00, 0x00, 0x00,
			},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillForbiddenSet)
				if !ok || got != (SkillForbiddenSet{SkillID: 50, Forbidden: 1}) {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name:    "set_all_forbidden",
			payload: []byte{0xd9, 0x08, 0x00, 0x05, 0x00, 0x01, 0x00, 0x00, 0x00},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(AllSkillsForbiddenSet)
				if !ok || got.Forbidden != 1 {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
		{
			name:    "skill_points",
			payload: []byte{0xd9, 0x08, 0x00, 0x06, 0x00, 0x07, 0x00, 0x00, 0x00},
			check: func(t *testing.T, event S2CEvent) {
				got, ok := event.(SkillPointsSet)
				if !ok || got.Remaining != 7 {
					t.Fatalf("unexpected event: %#v", event)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event, err := ParseS2C(test.payload)
			if err != nil {
				t.Fatal(err)
			}
			test.check(t, event)
			if event.FightSkillSubprotocol() != gsprotocol.U16(test.payload, 3) {
				t.Fatalf("subprotocol = %d", event.FightSkillSubprotocol())
			}
		})
	}
}

func TestParseS2CUnknownIsSafeAndCopied(t *testing.T) {
	payload := []byte{0xd9, 0x06, 0x00, 0x63, 0x00, 0xaa, 0xbb}
	event, err := ParseS2C(payload)
	if err != nil {
		t.Fatal(err)
	}
	unknown, ok := event.(UnknownS2C)
	if !ok || unknown.Subprotocol != 99 || !bytes.Equal(unknown.Body, []byte{0xaa, 0xbb}) {
		t.Fatalf("unexpected unknown event: %#v", event)
	}
	payload[5] = 0
	if !bytes.Equal(unknown.Body, []byte{0xaa, 0xbb}) {
		t.Fatal("unknown body aliases the packet buffer")
	}
}

func TestParseSkillPointCompatibility(t *testing.T) {
	payload := []byte{0xd9, 0x08, 0x00, 0x06, 0x00, 0x07, 0x00, 0x00, 0x00}
	points, ok := ParseSkillPoint(payload)
	if !ok || points != 7 {
		t.Fatalf("ParseSkillPoint() = %d, %v", points, ok)
	}
	payload[0] = 0
	if _, ok := ParseSkillPoint(payload); ok {
		t.Fatal("wrong protocol accepted by compatibility parser")
	}
}

func TestFightSkillParsersRejectTruncationAndMalformedHeaders(t *testing.T) {
	c2s := BuildAddSkillPoint(2, 50)
	for size := 0; size < len(c2s); size++ {
		if _, err := ParseAddSkillPoint(c2s[:size]); err == nil {
			t.Fatalf("C2S truncated size %d was accepted", size)
		}
	}
	wrongC2S := append([]byte(nil), c2s...)
	wrongC2S[0] = 0
	if _, err := ParseAddSkillPoint(wrongC2S); err == nil {
		t.Fatal("wrong C2S protocol was accepted")
	}
	wrongC2S = append([]byte(nil), c2s...)
	gsprotocol.PutU16(wrongC2S, 1, 1)
	if _, err := ParseAddSkillPoint(wrongC2S); err == nil {
		t.Fatal("wrong C2S wLength was accepted")
	}
	wrongC2S = append([]byte(nil), c2s...)
	gsprotocol.PutU16(wrongC2S, 3, 100)
	if _, err := ParseAddSkillPoint(wrongC2S); err == nil {
		t.Fatal("wrong C2S subprotocol was accepted")
	}

	knownPackets := [][]byte{
		{0xd9, 0x14, 0x00, 0x00, 0x00, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0},
		{0xd9, 0x08, 0x00, 0x01, 0x00, 1, 0, 0, 0},
		{0xd9, 0x0c, 0x00, 0x02, 0x00, 1, 0, 0, 0, 1, 0, 0, 0},
		{0xd9, 0x0c, 0x00, 0x03, 0x00, 1, 0, 0, 0, 1, 0, 0, 0},
		{0xd9, 0x0c, 0x00, 0x04, 0x00, 1, 0, 0, 0, 1, 0, 0, 0},
		{0xd9, 0x08, 0x00, 0x05, 0x00, 1, 0, 0, 0},
		{0xd9, 0x08, 0x00, 0x06, 0x00, 1, 0, 0, 0},
	}
	for _, payload := range knownPackets {
		sub := gsprotocol.U16(payload, 3)
		for size := 0; size < len(payload); size++ {
			if _, err := ParseS2C(payload[:size]); err == nil {
				t.Fatalf("sub %d truncated size %d was accepted", sub, size)
			}
		}
		wrong := append([]byte(nil), payload...)
		wrong[0] = 0
		if _, err := ParseS2C(wrong); err == nil {
			t.Fatalf("sub %d wrong protocol was accepted", sub)
		}
		wrong = append([]byte(nil), payload...)
		gsprotocol.PutU16(wrong, 1, uint16(len(wrong)-2))
		if _, err := ParseS2C(wrong); err == nil {
			t.Fatalf("sub %d wrong wLength was accepted", sub)
		}
		extra := append(append([]byte(nil), payload...), 0)
		gsprotocol.PutU16(extra, 1, uint16(len(extra)-1))
		if _, err := ParseS2C(extra); err == nil {
			t.Fatalf("sub %d oversized packet was accepted", sub)
		}
	}
}

func TestSubMessageRequiresValidDynamicHeader(t *testing.T) {
	payload := []byte{0xd9, 0x04, 0x00, 0x63, 0x00}
	if sub, ok := SubMessage(payload); !ok || sub != 99 {
		t.Fatalf("SubMessage() = %d, %v", sub, ok)
	}
	gsprotocol.PutU16(payload, 1, 3)
	if _, ok := SubMessage(payload); ok {
		t.Fatal("SubMessage accepted mismatched length")
	}
}

func FuzzParseFightSkill(f *testing.F) {
	f.Add(BuildAddSkillPoint(2, 50))
	f.Add([]byte{0xd9, 0x08, 0x00, 0x06, 0x00, 0x07, 0x00, 0x00, 0x00})
	f.Add([]byte{0xd9, 0x06, 0x00, 0x63, 0x00, 0xaa, 0xbb})
	f.Fuzz(func(t *testing.T, payload []byte) {
		_, _ = ParseAddSkillPoint(payload)
		_, _ = ParseS2C(payload)
		_, _ = SubMessage(payload)
		_, _ = ParseSkillPoint(payload)
	})
}

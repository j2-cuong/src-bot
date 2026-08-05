// Package gsskill contains pure codecs for the fight-skill extension family.
package gsskill

import (
	"fmt"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolC2S uint8 = gsprotocol.C2SFightskillExtend
	ProtocolS2C uint8 = gsprotocol.S2CFightskillExtend

	SubAddSkill           uint16 = 0
	SubDeleteSkill        uint16 = 1
	SubSetSkillLevel      uint16 = 2
	SubSetSkillExperience uint16 = 3
	SubSetSkillForbidden  uint16 = 4
	SubSetAllForbidden    uint16 = 5
	SubSkillPoint         uint16 = 6
	SubAddSkillPoint      uint16 = 101

	addSkillPointSize  = 13
	protocolHeaderSize = 5
)

// AddSkillPointRequest is KFIGHTSKILL_ADDSKILLPOINT.
type AddSkillPointRequest struct {
	RouteID int32
	SkillID int32
}

// BuildAddSkillPoint builds the 13-byte C2S subprotocol 101 request.
func BuildAddSkillPoint(routeID, skillID int32) []byte {
	packet := make([]byte, addSkillPointSize)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, uint16(addSkillPointSize-1))
	gsprotocol.PutU16(packet, 3, SubAddSkillPoint)
	gsprotocol.PutI32(packet, 5, routeID)
	gsprotocol.PutI32(packet, 9, skillID)
	return packet
}

// ParseAddSkillPoint validates and decodes a C2S subprotocol 101 request.
func ParseAddSkillPoint(payload []byte) (AddSkillPointRequest, error) {
	if err := validateDynamic(payload, ProtocolC2S); err != nil {
		return AddSkillPointRequest{}, err
	}
	if len(payload) != addSkillPointSize {
		return AddSkillPointRequest{}, fmt.Errorf("gsskill: add-point size=%d, want %d", len(payload), addSkillPointSize)
	}
	if sub := gsprotocol.U16(payload, 3); sub != SubAddSkillPoint {
		return AddSkillPointRequest{}, fmt.Errorf("gsskill: C2S subprotocol=%d, want %d", sub, SubAddSkillPoint)
	}
	return AddSkillPointRequest{
		RouteID: gsprotocol.I32(payload, 5),
		SkillID: gsprotocol.I32(payload, 9),
	}, nil
}

// S2CEvent is one decoded s2c_fightskill_extend subprotocol.
type S2CEvent interface {
	FightSkillSubprotocol() uint16
	isFightSkillEvent()
}

type SkillAdded struct {
	SkillID    int32
	Level      int32
	Experience int32
	Slot       int32
}

func (SkillAdded) FightSkillSubprotocol() uint16 { return SubAddSkill }
func (SkillAdded) isFightSkillEvent()            {}

type SkillDeleted struct {
	SkillID int32
}

func (SkillDeleted) FightSkillSubprotocol() uint16 { return SubDeleteSkill }
func (SkillDeleted) isFightSkillEvent()            {}

type SkillLevelSet struct {
	SkillID int32
	Level   int32
}

func (SkillLevelSet) FightSkillSubprotocol() uint16 { return SubSetSkillLevel }
func (SkillLevelSet) isFightSkillEvent()            {}

type SkillExperienceSet struct {
	SkillID    int32
	Experience int32
}

func (SkillExperienceSet) FightSkillSubprotocol() uint16 { return SubSetSkillExperience }
func (SkillExperienceSet) isFightSkillEvent()            {}

type SkillForbiddenSet struct {
	SkillID   int32
	Forbidden int32
}

func (SkillForbiddenSet) FightSkillSubprotocol() uint16 { return SubSetSkillForbidden }
func (SkillForbiddenSet) isFightSkillEvent()            {}

type AllSkillsForbiddenSet struct {
	Forbidden int32
}

func (AllSkillsForbiddenSet) FightSkillSubprotocol() uint16 { return SubSetAllForbidden }
func (AllSkillsForbiddenSet) isFightSkillEvent()            {}

type SkillPointsSet struct {
	Remaining int32
}

func (SkillPointsSet) FightSkillSubprotocol() uint16 { return SubSkillPoint }
func (SkillPointsSet) isFightSkillEvent()            {}

// UnknownS2C preserves a future subprotocol without assigning gameplay meaning.
type UnknownS2C struct {
	Subprotocol uint16
	Body        []byte
}

func (event UnknownS2C) FightSkillSubprotocol() uint16 { return event.Subprotocol }
func (UnknownS2C) isFightSkillEvent()                  {}

// ParseS2C validates the dynamic header and decodes authoritative subprotocols
// 0 through 6. Unknown subprotocols are returned without an error.
func ParseS2C(payload []byte) (S2CEvent, error) {
	if err := validateDynamic(payload, ProtocolS2C); err != nil {
		return nil, err
	}
	if len(payload) < protocolHeaderSize {
		return nil, fmt.Errorf("gsskill: S2C size=%d, minimum=%d", len(payload), protocolHeaderSize)
	}
	sub := gsprotocol.U16(payload, 3)
	switch sub {
	case SubAddSkill:
		if err := requireSize(payload, 21, sub); err != nil {
			return nil, err
		}
		return SkillAdded{
			SkillID:    gsprotocol.I32(payload, 5),
			Level:      gsprotocol.I32(payload, 9),
			Experience: gsprotocol.I32(payload, 13),
			Slot:       gsprotocol.I32(payload, 17),
		}, nil
	case SubDeleteSkill:
		if err := requireSize(payload, 9, sub); err != nil {
			return nil, err
		}
		return SkillDeleted{SkillID: gsprotocol.I32(payload, 5)}, nil
	case SubSetSkillLevel:
		if err := requireSize(payload, 13, sub); err != nil {
			return nil, err
		}
		return SkillLevelSet{SkillID: gsprotocol.I32(payload, 5), Level: gsprotocol.I32(payload, 9)}, nil
	case SubSetSkillExperience:
		if err := requireSize(payload, 13, sub); err != nil {
			return nil, err
		}
		return SkillExperienceSet{SkillID: gsprotocol.I32(payload, 5), Experience: gsprotocol.I32(payload, 9)}, nil
	case SubSetSkillForbidden:
		if err := requireSize(payload, 13, sub); err != nil {
			return nil, err
		}
		return SkillForbiddenSet{SkillID: gsprotocol.I32(payload, 5), Forbidden: gsprotocol.I32(payload, 9)}, nil
	case SubSetAllForbidden:
		if err := requireSize(payload, 9, sub); err != nil {
			return nil, err
		}
		return AllSkillsForbiddenSet{Forbidden: gsprotocol.I32(payload, 5)}, nil
	case SubSkillPoint:
		if err := requireSize(payload, 9, sub); err != nil {
			return nil, err
		}
		return SkillPointsSet{Remaining: gsprotocol.I32(payload, 5)}, nil
	default:
		return UnknownS2C{
			Subprotocol: sub,
			Body:        append([]byte(nil), payload[protocolHeaderSize:]...),
		}, nil
	}
}

// SubMessage returns a subprotocol only when the full dynamic header is valid.
func SubMessage(payload []byte) (uint16, bool) {
	if err := validateDynamic(payload, ProtocolS2C); err != nil || len(payload) < protocolHeaderSize {
		return 0, false
	}
	return gsprotocol.U16(payload, 3), true
}

// ParseSkillPoint preserves the existing convenience API for onboarding code.
func ParseSkillPoint(payload []byte) (int32, bool) {
	event, err := ParseS2C(payload)
	if err != nil {
		return 0, false
	}
	points, ok := event.(SkillPointsSet)
	if !ok {
		return 0, false
	}
	return points.Remaining, true
}

func validateDynamic(payload []byte, protocol uint8) error {
	if len(payload) < 3 {
		return fmt.Errorf("gsskill: protocol %d header truncated: size=%d", protocol, len(payload))
	}
	if payload[0] != protocol {
		return fmt.Errorf("gsskill: protocol=%d, want %d", payload[0], protocol)
	}
	declared := 1 + int(gsprotocol.U16(payload, 1))
	if declared != len(payload) {
		return fmt.Errorf("gsskill: protocol %d declared size=%d, actual=%d", protocol, declared, len(payload))
	}
	return nil
}

func requireSize(payload []byte, size int, sub uint16) error {
	if len(payload) != size {
		return fmt.Errorf("gsskill: S2C subprotocol %d size=%d, want %d", sub, len(payload), size)
	}
	return nil
}

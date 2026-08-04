// Package gslifeskill implements recipe requests and the life-skill protocol family.
package gslifeskill

import "kiemthe/bot-platform/bot-runtime/gsprotocol"

const (
	ProtocolDoRecipe uint8 = 170
	ProtocolExtend   uint8 = 213
)

// EventType is the WORD subprotocol carried by s2c_lifeskill_extend.
type EventType uint16

const (
	EventAddSkill EventType = iota
	EventDeleteSkill
	EventSetSkillLevel
	EventSetSkillExp
	EventAddRecipe
	EventDeleteRecipe
	EventProductResult
)

// Event contains fields relevant to one life-skill subprotocol.
type Event struct {
	Type     EventType
	SkillID  int32
	Level    int32
	Exp      int32
	RecipeID int32
	Result   int32
}

// BuildDoRecipe builds KPLAYER_DO_RECIPE. The reserved WORD is always zero.
func BuildDoRecipe(recipeID uint16) []byte {
	packet := make([]byte, 5)
	packet[0] = ProtocolDoRecipe
	gsprotocol.PutU16(packet, 1, recipeID)
	return packet
}

// ParseExtend parses a length-prefixed s2c_lifeskill_extend packet.
func ParseExtend(payload []byte) (Event, bool) {
	if len(payload) < 5 || payload[0] != ProtocolExtend {
		return Event{}, false
	}
	declaredSize := int(gsprotocol.U16(payload, 1)) + 1
	if declaredSize < 5 || declaredSize > len(payload) {
		return Event{}, false
	}
	payload = payload[:declaredSize]
	event := Event{Type: EventType(gsprotocol.U16(payload, 3))}
	switch event.Type {
	case EventAddSkill:
		if len(payload) < 17 {
			return Event{}, false
		}
		event.SkillID = gsprotocol.I32(payload, 5)
		event.Level = gsprotocol.I32(payload, 9)
		event.Exp = gsprotocol.I32(payload, 13)
	case EventDeleteSkill:
		if len(payload) < 9 {
			return Event{}, false
		}
		event.SkillID = gsprotocol.I32(payload, 5)
	case EventSetSkillLevel:
		if len(payload) < 13 {
			return Event{}, false
		}
		event.SkillID = gsprotocol.I32(payload, 5)
		event.Level = gsprotocol.I32(payload, 9)
	case EventSetSkillExp:
		if len(payload) < 13 {
			return Event{}, false
		}
		event.SkillID = gsprotocol.I32(payload, 5)
		event.Exp = gsprotocol.I32(payload, 9)
	case EventAddRecipe, EventDeleteRecipe:
		if len(payload) < 9 {
			return Event{}, false
		}
		event.RecipeID = gsprotocol.I32(payload, 5)
	case EventProductResult:
		if len(payload) < 13 {
			return Event{}, false
		}
		event.RecipeID = gsprotocol.I32(payload, 5)
		event.Result = gsprotocol.I32(payload, 9)
	default:
		return Event{}, false
	}
	return event, true
}

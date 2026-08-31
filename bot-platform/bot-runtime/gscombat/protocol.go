// Package gscombat contains pure wire codecs for the Phase 6 combat protocol.
// It does not send packets or mutate runtime behavior.
package gscombat

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolCastC2S uint8 = gsprotocol.C2SNpcskill
	ProtocolAuraC2S uint8 = gsprotocol.C2SChangeauraskill
	// ProtocolReviveC2S là c2s_playerrevive — gói mà chính client gốc gửi khi
	// người chơi bấm nút trong hộp thoại lúc chết. Xem BuildRevive.
	ProtocolReviveC2S uint8 = gsprotocol.C2SPlayerrevive

	ProtocolNetCommandS2C   uint8 = gsprotocol.S2CNpcnetcmd
	ProtocolDeathS2C        uint8 = gsprotocol.S2CNpcdeath
	ProtocolSkillCastS2C    uint8 = gsprotocol.S2CSkillcast
	ProtocolDirectCastS2C   uint8 = gsprotocol.S2CCastskilldirectly
	ProtocolSkillLevelS2C   uint8 = gsprotocol.S2CPlayerskilllevel
	ProtocolStateEffectS2C  uint8 = gsprotocol.S2CSyncstateeffect
	ProtocolPlayerReviveS2C uint8 = gsprotocol.S2CPlayerrevive
	ProtocolNpcRemoveS2C    uint8 = gsprotocol.S2CNpcremove
	CommandSkill            uint8 = 5
	MaxStateMagicAttributes       = 20
)

const (
	castPacketSize       = 17
	auraPacketSize       = 5
	netCommandPacketSize = 22
	skillCastPacketSize  = 17
	skillLevelPacketSize = 11
	stateEffectBaseSize  = 19
	revivePacketSize     = 6
	reviveCommandSize    = 14
	npcRemovePacketSize  = 5
	magicAttributeSize   = 16
)

// CastRequest is the native NPC_SKILL_COMMAND payload. The unusual Y, skill,
// X wire order is preserved by BuildCast.
type CastRequest struct {
	AntiBotKey int32
	MpsY       int32
	SkillID    int32
	MpsX       int32
}

// BuildCast builds a 17-byte c2s_npcskill packet.
func BuildCast(request CastRequest) []byte {
	packet := make([]byte, castPacketSize)
	packet[0] = ProtocolCastC2S
	gsprotocol.PutI32(packet, 1, request.AntiBotKey)
	gsprotocol.PutI32(packet, 5, request.MpsY)
	gsprotocol.PutI32(packet, 9, request.SkillID)
	gsprotocol.PutI32(packet, 13, request.MpsX)
	return packet
}

// ParseCastRequest parses the exact 17-byte native c2s_npcskill payload. It is
// also used at the final socket boundary to classify server work by skill ID.
func ParseCastRequest(payload []byte) (CastRequest, error) {
	if err := validateFixed(payload, ProtocolCastC2S, castPacketSize); err != nil {
		return CastRequest{}, err
	}
	request := CastRequest{
		AntiBotKey: gsprotocol.I32(payload, 1),
		MpsY:       gsprotocol.I32(payload, 5),
		SkillID:    gsprotocol.I32(payload, 9),
		MpsX:       gsprotocol.I32(payload, 13),
	}
	if request.SkillID <= 0 {
		return CastRequest{}, fmt.Errorf("gscombat: cast skill id=%d is invalid", request.SkillID)
	}
	return request, nil
}

// BuildAura builds an enable/reassert packet. Zero is deliberately rejected:
// the bot's support aura is a persistent post-profile invariant and this
// protocol helper must never provide a disable path to runtime callers.
func BuildAura(skillID int32) []byte {
	if skillID <= 0 {
		return nil
	}
	packet := make([]byte, auraPacketSize)
	packet[0] = ProtocolAuraC2S
	gsprotocol.PutI32(packet, 1, skillID)
	return packet
}

// NetCommand is the generic NPC_NET_COMMAND carried by S2C opcode 89.
type NetCommand struct {
	NpcID   uint32
	Command uint8
	X       int32
	Y       int32
	Param1  int32
	Param2  int32
}

// SkillFailure is the do_skill failure encoding inside an opcode 89 command.
type SkillFailure struct {
	NpcID   uint32
	X       int32
	Y       int32
	SkillID int32
	Reason  SkillFailureReason
}

// SkillFailureReason is KE_FIGHTSKILL_USEFAILED from the native runtime.
type SkillFailureReason uint8

const (
	SkillFailureNone SkillFailureReason = iota
	SkillFailureNoSkill
	SkillFailureNotLearned
	SkillFailureNoTarget
	SkillFailureNoMana
	SkillFailureFightState
	SkillFailureFaction
	SkillFailureRoute
	SkillFailureWeapon
	SkillFailureTarget
	SkillFailureDomain
	SkillFailureRideState
	SkillFailureAnger
	SkillFailureForbidden
	SkillFailureMovementForbidden
	SkillFailureCooldown
	SkillFailureRadius
	SkillFailureNoSteal
	SkillFailurePKValue
)

// Known reports whether the reason exists in the audited native enum.
func (reason SkillFailureReason) Known() bool {
	return reason <= SkillFailurePKValue
}

// ParseNetCommand parses the fixed 22-byte S2C opcode 89 payload.
func ParseNetCommand(payload []byte) (NetCommand, error) {
	if err := validateFixed(payload, ProtocolNetCommandS2C, netCommandPacketSize); err != nil {
		return NetCommand{}, err
	}
	return NetCommand{
		NpcID:   gsprotocol.U32(payload, 1),
		Command: payload[5],
		X:       gsprotocol.I32(payload, 6),
		Y:       gsprotocol.I32(payload, 10),
		Param1:  gsprotocol.I32(payload, 14),
		Param2:  gsprotocol.I32(payload, 18),
	}, nil
}

// AsSkillFailure classifies the native do_skill negative-param encoding.
func (command NetCommand) AsSkillFailure() (SkillFailure, bool) {
	if command.Command != CommandSkill || command.Param2>>8 >= 0 {
		return SkillFailure{}, false
	}
	return SkillFailure{
		NpcID:   command.NpcID,
		X:       command.X,
		Y:       command.Y,
		SkillID: command.Param1,
		Reason:  SkillFailureReason(uint8(command.Param2)),
	}, true
}

// Death is NPC_DEATH_SYNC. HasKiller is only true for the optional
// _DEATH_EVENT build variant; the reference packet is five bytes.
type Death struct {
	NpcID     uint32
	KillerID  uint32
	HasKiller bool
}

// ParseDeath accepts the two native struct variants: 5 bytes or 9 bytes.
func ParseDeath(payload []byte) (Death, error) {
	if len(payload) != 5 && len(payload) != 9 {
		return Death{}, fmt.Errorf("gscombat: protocol %d size=%d, want 5 or 9", ProtocolDeathS2C, len(payload))
	}
	if payload[0] != ProtocolDeathS2C {
		return Death{}, wrongProtocol(payload[0], ProtocolDeathS2C)
	}
	death := Death{NpcID: gsprotocol.U32(payload, 1)}
	if len(payload) == 9 {
		death.KillerID = gsprotocol.U32(payload, 5)
		death.HasKiller = true
	}
	return death, nil
}

// SkillCast is NPC_SKILL_SYNC from opcode 93.
type SkillCast struct {
	MpsX         int32
	MpsY         int32
	SkillID      uint32
	SkillLevel   uint8
	DeadlyStrike bool
	LauncherID   uint32
}

// ParseSkillCast parses S2C opcode 93.
func ParseSkillCast(payload []byte) (SkillCast, error) {
	return parseSkillCast(payload, ProtocolSkillCastS2C)
}

// ParseDirectSkillCast parses observation-only opcode 133. It has the same
// NPC_SKILL_SYNC layout as opcode 93 but is not a positive local receipt.
func ParseDirectSkillCast(payload []byte) (SkillCast, error) {
	return parseSkillCast(payload, ProtocolDirectCastS2C)
}

func parseSkillCast(payload []byte, protocol uint8) (SkillCast, error) {
	if err := validateFixed(payload, protocol, skillCastPacketSize); err != nil {
		return SkillCast{}, err
	}
	packed := gsprotocol.U32(payload, 5)
	return SkillCast{
		MpsX:         gsprotocol.I32(payload, 1),
		MpsY:         gsprotocol.I32(payload, 9),
		SkillID:      gsprotocol.Bits(packed, 0, 23),
		DeadlyStrike: gsprotocol.Bits(packed, 23, 1) != 0,
		SkillLevel:   uint8(gsprotocol.Bits(packed, 24, 8)),
		LauncherID:   gsprotocol.U32(payload, 13),
	}, nil
}

// SkillLevelObservation is the legacy PLAYER_SKILL_LEVEL_SYNC payload. The
// audited old server has no emission path and its client handler is empty, so
// this must not be treated as authoritative skill state without live capture.
type SkillLevelObservation struct {
	SkillID           uint32
	SkillLevel        uint8
	RemainingPoints   int32
	ExperiencePercent int16
}

// ParseSkillLevelObservation parses the observation-only S2C opcode 97.
func ParseSkillLevelObservation(payload []byte) (SkillLevelObservation, error) {
	if err := validateFixed(payload, ProtocolSkillLevelS2C, skillLevelPacketSize); err != nil {
		return SkillLevelObservation{}, err
	}
	packed := gsprotocol.U32(payload, 1)
	return SkillLevelObservation{
		SkillID:           gsprotocol.Bits(packed, 0, 24),
		SkillLevel:        uint8(gsprotocol.Bits(packed, 24, 8)),
		RemainingPoints:   gsprotocol.I32(payload, 5),
		ExperiencePercent: gsprotocol.I16(payload, 9),
	}, nil
}

// MagicAttribute is the packed 16-byte KMagicAttrib tail used by opcode 135.
type MagicAttribute struct {
	Type   int32
	Values [3]int32
}

// StateEffectFramesPerSecond là số frame logic mỗi giây của GameServer
// (Env.GAME_FPS trong script/common/env.lua). LeftFrames/TotalFrames của gói
// 135 đếm theo đơn vị frame này.
const StateEffectFramesPerSecond = 18

// Duration converts a frame count reported by opcode 135 into real time.
func (effect StateEffect) Duration(frames int32) time.Duration {
	if frames <= 0 {
		return 0
	}
	return time.Duration(frames) * time.Second / StateEffectFramesPerSecond
}

// StateEffect is STATE_EFFECT_SYNC. Removed is authoritative when Level is
// zero. LegacyTrailingByte records the old server's add/update off-by-one send.
type StateEffect struct {
	AffectedID         uint32
	SkillID            uint16
	Level              uint8
	StateType          uint8
	MagicCount         uint8
	SaveOnDeath        bool
	LeftFrames         int32
	TotalFrames        int32
	Removed            bool
	LegacyTrailingByte bool
	Magic              []MagicAttribute
}

// ParseStateEffect parses dynamic S2C opcode 135. Add/update packets from the
// audited server contain one extra trailing byte; both canonical and legacy
// shapes are accepted, while the meaningful magic tail remains strict.
func ParseStateEffect(payload []byte) (StateEffect, error) {
	if err := validateDynamic(payload, ProtocolStateEffectS2C, stateEffectBaseSize); err != nil {
		return StateEffect{}, err
	}
	packed := gsprotocol.U32(payload, 7)
	count := uint8(gsprotocol.Bits(packed, 24, 7))
	if count > MaxStateMagicAttributes {
		return StateEffect{}, fmt.Errorf("gscombat: state magic count=%d exceeds %d", count, MaxStateMagicAttributes)
	}
	level := uint8(gsprotocol.Bits(packed, 14, 6))
	meaningfulSize := stateEffectBaseSize + int(count)*magicAttributeSize
	legacyTrailing := false
	if level == 0 {
		if count != 0 || len(payload) != stateEffectBaseSize {
			return StateEffect{}, fmt.Errorf("gscombat: removed state has count=%d size=%d", count, len(payload))
		}
	} else {
		switch len(payload) {
		case meaningfulSize:
		case meaningfulSize + 1:
			legacyTrailing = true
		default:
			return StateEffect{}, fmt.Errorf("gscombat: state size=%d, want %d or %d", len(payload), meaningfulSize, meaningfulSize+1)
		}
	}

	effect := StateEffect{
		AffectedID:         gsprotocol.U32(payload, 3),
		SkillID:            uint16(gsprotocol.Bits(packed, 0, 14)),
		Level:              level,
		StateType:          uint8(gsprotocol.Bits(packed, 20, 4)),
		MagicCount:         count,
		SaveOnDeath:        gsprotocol.Bits(packed, 31, 1) != 0,
		LeftFrames:         gsprotocol.I32(payload, 11),
		TotalFrames:        gsprotocol.I32(payload, 15),
		Removed:            level == 0,
		LegacyTrailingByte: legacyTrailing,
		Magic:              make([]MagicAttribute, int(count)),
	}
	for index := range effect.Magic {
		offset := stateEffectBaseSize + index*magicAttributeSize
		effect.Magic[index] = MagicAttribute{
			Type: gsprotocol.I32(payload, offset),
			Values: [3]int32{
				gsprotocol.I32(payload, offset+4),
				gsprotocol.I32(payload, offset+8),
				gsprotocol.I32(payload, offset+12),
			},
		}
	}
	return effect, nil
}

// ReviveType is KE_PLAYER_REVIVE_TYPE.
type ReviveType uint8

const (
	ReviveRemote ReviveType = iota
	ReviveLocal
	ReviveAcceptCure
)

// Known reports whether the revive type exists in the audited native enum.
func (reviveType ReviveType) Known() bool {
	return reviveType <= ReviveAcceptCure
}

// BuildRevive dựng gói c2s_playerrevive — đường HỒI SINH GỐC của client.
//
// Vì sao gói này chứ không phải một thao tác trên cầu nối ops: cầu ops có trần
// 8 lệnh mỗi 3 giây trên mỗi GameServer, và RALLY_REVIVE của nó còn từ chối mọi
// bản đồ không phải chiến trường ("rally_map_not_allowed"). Nghĩa là một nhân
// vật chết trên bãi luyện cấp KHÔNG có đường hồi sinh nào — nó nằm đó tới khi
// watchdog dựng lại cả phiên. Gói 112 không đi qua cầu ops, dùng được trên MỌI
// bản đồ, và là đúng thứ client thật gửi.
//
// NPC_REVIVE_COMMAND : ProtocolHeader { BYTE ReviveType; DWORD Reserved[3]; }
// dưới #pragma pack(1) — 1 + 1 + 12 = 14 byte. Server đọc đúng ReviveType rồi
// gọi KPlayer::Revive(nType):
//
//	ReviveRemote (0) : GetDeathRevivalPos + ChangeWorld + đầy máu/nội/thể lực.
//	                   Đây là VỀ THÀNH.
//	ReviveLocal  (1) : gọi script Player:OnLocalRevive — hồi sinh tại chỗ, có
//	                   giá phải trả, và script có quyền từ chối.
//	ReviveAcceptCure (2) : nhận cứu của Nga My, chỉ hợp lệ khi đang có m_dwCureState.
func BuildRevive(reviveType ReviveType) []byte {
	if !reviveType.Known() {
		return nil
	}
	packet := make([]byte, reviveCommandSize)
	packet[0] = ProtocolReviveC2S
	packet[1] = byte(reviveType)
	return packet
}

// PlayerRevive is NPC_REVIVE_SYNC.
type PlayerRevive struct {
	NpcID uint32
	Type  ReviveType
}

// ParsePlayerRevive parses fixed S2C opcode 137.
func ParsePlayerRevive(payload []byte) (PlayerRevive, error) {
	if err := validateFixed(payload, ProtocolPlayerReviveS2C, revivePacketSize); err != nil {
		return PlayerRevive{}, err
	}
	return PlayerRevive{NpcID: gsprotocol.U32(payload, 1), Type: ReviveType(payload[5])}, nil
}

func validateFixed(payload []byte, protocol uint8, size int) error {
	if len(payload) != size {
		return fmt.Errorf("gscombat: protocol %d size=%d, want %d", protocol, len(payload), size)
	}
	if payload[0] != protocol {
		return wrongProtocol(payload[0], protocol)
	}
	return nil
}

func validateDynamic(payload []byte, protocol uint8, minimum int) error {
	if len(payload) < 3 {
		return fmt.Errorf("gscombat: protocol %d header truncated: size=%d", protocol, len(payload))
	}
	if payload[0] != protocol {
		return wrongProtocol(payload[0], protocol)
	}
	declared := 1 + int(gsprotocol.U16(payload, 1))
	if declared != len(payload) {
		return fmt.Errorf("gscombat: protocol %d declared size=%d, actual=%d", protocol, declared, len(payload))
	}
	if len(payload) < minimum {
		return fmt.Errorf("gscombat: protocol %d size=%d, minimum=%d", protocol, len(payload), minimum)
	}
	return nil
}

func wrongProtocol(got, want uint8) error {
	return fmt.Errorf("gscombat: protocol=%d, want %d", got, want)
}

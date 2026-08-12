// Package gspk contains the audited player-PK wire codecs.
package gspk

import (
	"fmt"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

const (
	ProtocolChangeFlagC2S uint8 = gsprotocol.C2SPlayerpkExtend
	ProtocolNormalFlagS2C uint8 = gsprotocol.S2CPlayerpkExtend
	ProtocolLegacyFlagS2C uint8 = gsprotocol.S2CPksyncnormalflag
	ProtocolPKValueS2C    uint8 = gsprotocol.S2CPksyncpkvalue

	SubprotocolNormalFlagS2C uint8 = 2
	// old_src KE_PK_SUBPROTOCOL sets BOUNDARY=128, so the first C2S value is 129.
	SubprotocolChangeFlagC2S uint8 = 129
)

const (
	StatePractice uint8 = iota
	StateCamp
	StateTong
	StateButcher
	StateUnion
)

const flagPacketSize = 5

// BuildButcherFlag builds the native 5-byte c2s_playerpk_extend request.
func BuildButcherFlag() []byte {
	return BuildFlag(StateButcher)
}

// BuildFlag builds the c2s_playerpk_extend request for any PK state.
//
// Bản đồ quyết định chế độ nào có nghĩa: Hán Thủy Cổ Độ (map 88, MapType
// "fight") dùng StateTong — đánh người KHÁC BANG, cùng bang là phe ta. Chiến
// trường Tống Kim dùng StateCamp — đánh khác PHE. Gửi sai chế độ thì bot đứng
// giữa trận mà không ai đánh được ai.
//
// Trạng thái ngoài dải hợp lệ trả về nil để nơi gọi không bao giờ đẩy một byte
// lạ lên server.
func BuildFlag(state uint8) []byte {
	if state > StateUnion {
		return nil
	}
	return []byte{ProtocolChangeFlagC2S, 4, 0, SubprotocolChangeFlagC2S, state}
}

// ParseNormalFlag accepts the canonical opcode 202 and the legacy opcode 143.
func ParseNormalFlag(payload []byte) (uint8, error) {
	if len(payload) != flagPacketSize {
		return 0, fmt.Errorf("gspk: normal flag size=%d, want %d", len(payload), flagPacketSize)
	}
	if payload[0] != ProtocolNormalFlagS2C && payload[0] != ProtocolLegacyFlagS2C {
		return 0, fmt.Errorf("gspk: normal flag protocol=%d", payload[0])
	}
	// Opcode 202 is the active KFAMILYPROTOCOL emitter. Opcode 143 is the old
	// direct dispatch of the same 5-byte struct; that handler reads only byFlag.
	if payload[0] == ProtocolNormalFlagS2C &&
		(gsprotocol.U16(payload, 1) != 4 || payload[3] != SubprotocolNormalFlagS2C) {
		return 0, fmt.Errorf("gspk: invalid normal flag header")
	}
	if payload[4] > StateUnion {
		return 0, fmt.Errorf("gspk: invalid normal flag=%d", payload[4])
	}
	return payload[4], nil
}

// ParsePKValue parses the fixed s2c_pksyncpkvalue packet.
func ParsePKValue(payload []byte) (int32, error) {
	if len(payload) != flagPacketSize {
		return 0, fmt.Errorf("gspk: PK value size=%d, want %d", len(payload), flagPacketSize)
	}
	if payload[0] != ProtocolPKValueS2C {
		return 0, fmt.Errorf("gspk: PK value protocol=%d", payload[0])
	}
	value := gsprotocol.I32(payload, 1)
	if value < 0 {
		return 0, fmt.Errorf("gspk: invalid PK value=%d", value)
	}
	return value, nil
}

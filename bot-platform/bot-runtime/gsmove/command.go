// Package gsmove dựng và phân tích các gói di chuyển, cưỡi ngựa của GameServer.
//
// Toàn bộ toạ độ ở đây là hệ MPS (toạ độ thế giới). Package chỉ làm việc với
// byte, không giữ trạng thái và không mở socket.
package gsmove

import "kiemthe/bot-platform/bot-runtime/gsprotocol"

// Id protocol chiều client -> server.
const (
	ProtocolWalk uint8 = 75  // c2s_npcwalk
	ProtocolRun  uint8 = 76  // c2s_npcrun
	ProtocolJump uint8 = 78  // c2s_npcjump
	ProtocolRide uint8 = 119 // c2s_itemride
)

// Id protocol chiều server -> client.
const (
	ProtocolWalkSync uint8 = 83  // s2c_npcwalk
	ProtocolRunSync  uint8 = 84  // s2c_npcrun
	ProtocolJumpSync uint8 = 87  // s2c_npcjump
	ProtocolRideSync uint8 = 125 // s2c_itemride
)

// MaxMoveDistance là ngưỡng server huỷ lệnh di chuyển (MAX_MOVE_DIS trong
// KNpc::ServeMove). Mọi chặng bot gửi phải ngắn hơn con số này.
const MaxMoveDistance = 5000

// MoveSync là nội dung gói đồng bộ di chuyển do server phát ra.
type MoveSync struct {
	NpcID uint32
	MpsX  int32
	MpsY  int32
}

// BuildWalk dựng gói đi bộ tới một điểm (NPC_WALK_COMMAND, 17 byte).
//
// Quy ước nOrg lấy từ client thật (KNpc::ClientGotoPos): đang đứng yên mà bắt
// đầu đi thì gửi origin = 0,0; đang đi dở mà nối chặng mới thì gửi vị trí hiện
// tại để server nối tiếp đường đi thay vì giật nhân vật về. Gửi sai quy ước này
// là dấu hiệu bot rõ nhất ở tầng protocol.
func BuildWalk(originX, originY, targetX, targetY int32) []byte {
	return buildMove(ProtocolWalk, originX, originY, targetX, targetY)
}

// BuildRun dựng gói chạy tới một điểm (NPC_RUN_COMMAND, 17 byte). Quy ước nOrg
// giống hệt BuildWalk.
func BuildRun(originX, originY, targetX, targetY int32) []byte {
	return buildMove(ProtocolRun, originX, originY, targetX, targetY)
}

// BuildJump builds the native 13-byte c2s_npcjump command. The reserved DWORD
// is kept zero, matching KNpc::SendCommand(do_jump, X, Y) in the GS source.
func BuildJump(targetX, targetY int32) []byte {
	packet := make([]byte, 13)
	packet[0] = ProtocolJump
	gsprotocol.PutI32(packet, 1, targetX)
	gsprotocol.PutI32(packet, 5, targetY)
	// bytes 9..12 are the native reserved field and remain zero.
	return packet
}

// buildMove dựng phần thân chung của gói đi bộ và chạy.
func buildMove(protocol uint8, originX, originY, targetX, targetY int32) []byte {
	packet := make([]byte, 17)
	packet[0] = protocol
	gsprotocol.PutI32(packet, 1, originX)
	gsprotocol.PutI32(packet, 5, originY)
	gsprotocol.PutI32(packet, 9, targetX)
	gsprotocol.PutI32(packet, 13, targetY)
	return packet
}

// BuildRide dựng gói lên/xuống ngựa (ITEM_RIDE, 2 byte).
//
// Server chỉ chấp nhận khi nhân vật ĐANG MẶC ngựa ở ô trang bị: nếu ô trống,
// KPlayer::DoRideHorse thoát ngay và không phản hồi gì. Bot phải coi việc không
// nhận được s2c_itemride là "chưa có ngựa" chứ không phải lỗi mạng.
func BuildRide(ride bool) []byte {
	packet := make([]byte, 2)
	packet[0] = ProtocolRide
	if ride {
		packet[1] = 1
	}
	return packet
}

// ParseRideSync đọc xác nhận trạng thái cưỡi ngựa từ server (s2c_itemride).
func ParseRideSync(payload []byte) (bool, bool) {
	if len(payload) < 2 {
		return false, false
	}
	return payload[1] != 0, true
}

// ParseWalkSync đọc gói đồng bộ đi bộ (NPC_WALK_SYNC, 21 byte):
// [1..4] ID, [5..8] nOrgX, [9..12] nOrgY, [13..16] nMpsY, [17..20] nMpsX.
// Thứ tự nMpsY trước nMpsX là đúng theo khai báo trong source gốc.
func ParseWalkSync(payload []byte) (MoveSync, bool) {
	if len(payload) < 21 {
		return MoveSync{}, false
	}
	return MoveSync{
		NpcID: gsprotocol.U32(payload, 1),
		MpsY:  gsprotocol.I32(payload, 13),
		MpsX:  gsprotocol.I32(payload, 17),
	}, true
}

// ParseRunSync đọc gói đồng bộ chạy (NPC_RUN_SYNC, 13 byte):
// [1..4] ID, [5..8] nMpsY, [9..12] nMpsX.
func ParseRunSync(payload []byte) (MoveSync, bool) {
	if len(payload) < 13 {
		return MoveSync{}, false
	}
	return MoveSync{
		NpcID: gsprotocol.U32(payload, 1),
		MpsY:  gsprotocol.I32(payload, 5),
		MpsX:  gsprotocol.I32(payload, 9),
	}, true
}

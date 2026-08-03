// Package gsskill dựng gói cộng điểm kỹ năng.
//
// Đây là cách DUY NHẤT chốt hệ phái (nRouteId). Không có NPC hay hộp thoại nào
// làm việc đó: server gán route ngay lần đầu người chơi tiêu một điểm kỹ năng
// vào một skill thuộc route ấy — $OLDSRC\gameworld\coregroup\framework\fightskill
// \knpcskill.cpp:1261.
//
// Route đã chốt là VĨNH VIỄN tới cấp 60 (đổi phải qua Tẩy Tuỷ Đảo), nên gói này
// không bao giờ được gửi với giá trị đoán.
package gsskill

import "kiemthe/bot-platform/bot-runtime/gsprotocol"

const (
	// ProtocolC2S là c2s_fightskill_extend.
	ProtocolC2S uint8 = 182
	// ProtocolS2C là s2c_fightskill_extend.
	ProtocolS2C uint8 = 217

	// SubAddSkillPoint là emFIGHTSKILL_C2S_ADDSKILLPOINT. Enum đặt
	// emFIGHTSKILL_S2C_END = 100 rồi tới nó, nên giá trị là 101
	// ($OLDSRC\gameworld\coregroup\include\fightskill\kfightskillutility.h:28).
	SubAddSkillPoint uint16 = 101
	// SubSkillPoint là emFIGHTSKILL_S2C_SKILLPOINT — server báo số điểm còn lại.
	SubSkillPoint uint16 = 6

	// addSkillPointSize là sizeof(KFIGHTSKILL_ADDSKILLPOINT) với #pragma pack(1):
	// 1 (ProtocolType) + 2 (wLength) + 2 (wProtocol) + 4 (nRouteId) + 4 (nSkillId).
	addSkillPointSize = 13
)

// BuildAddSkillPoint dựng gói cộng một điểm kỹ năng (13 byte):
//
//	[0]     ProtocolType = 182
//	[1..2]  wLength      = 12  (sizeof struct trừ 1 byte header)
//	[3..4]  wProtocol    = 101
//	[5..8]  nRouteId
//	[9..12] nSkillId
func BuildAddSkillPoint(routeID, skillID int32) []byte {
	packet := make([]byte, addSkillPointSize)
	packet[0] = ProtocolC2S
	gsprotocol.PutU16(packet, 1, uint16(addSkillPointSize-1))
	gsprotocol.PutU16(packet, 3, SubAddSkillPoint)
	gsprotocol.PutI32(packet, 5, routeID)
	gsprotocol.PutI32(packet, 9, skillID)
	return packet
}

// SubMessage đọc mã lệnh con của một gói s2c_fightskill_extend. Kết quả thứ hai
// là false khi gói ngắn hơn phần đầu.
func SubMessage(payload []byte) (uint16, bool) {
	if len(payload) < 5 {
		return 0, false
	}
	return gsprotocol.U16(payload, 3), true
}

// ParseSkillPoint đọc số điểm kỹ năng còn lại từ gói
// emFIGHTSKILL_S2C_SKILLPOINT (KFIGHTSKILL_SKILLPOINT: phần đầu 5 byte rồi
// INT nSkillPoint).
func ParseSkillPoint(payload []byte) (int32, bool) {
	if len(payload) < 9 {
		return 0, false
	}
	if sub, ok := SubMessage(payload); !ok || sub != SubSkillPoint {
		return 0, false
	}
	return gsprotocol.I32(payload, 5), true
}

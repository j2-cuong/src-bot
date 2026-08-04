// Package gsdialog dựng gói mở hộp thoại của một NPC.
//
// Đây là gói duy nhất trong phase 3 phải gửi tới một NPC thật: Xa Phu đưa bot
// từ Phượng Tường sang Dương Châu. Lập tộc và lập bang KHÔNG cần NPC — chúng đi
// thẳng bằng scriptcall.
package gsdialog

import "kiemthe/bot-platform/bot-runtime/gsprotocol"

// ProtocolC2S là c2s_dialognpc.
//
// Số hiệu đúng là 106, lấy từ bảng sinh tự động
// (bot-runtime/gsprotocol/sizes_generated.go). Comment `= 110` trong header cũ
// của old_src đã lỗi thời; thứ tự khai báo enum mới là nguồn chuẩn.
const ProtocolC2S uint8 = 106

// InteractRadius là ngưỡng khoảng cách MPS bot tự áp trước khi mở hộp thoại.
//
// Server chấp nhận tới 248 MPS; dùng 220 làm biên an toàn vì vị trí bot đọc
// được luôn trễ hơn vị trí thật vài gói đồng bộ.
const InteractRadius = 220.0

// BuildOpen dựng gói mở hộp thoại NPC. Đúng 13 byte, pack(1):
//
//	[0]      106
//	[1..4]   dwID của NPC SỐNG (little-endian)
//	[5..12]  Reserved[2] = 0
//
// npcID là dwID trong thế giới, không phải id bản mẫu. Dùng
// gsworld.NearestByTemplate để đổi từ bản mẫu sang dwID sống.
func BuildOpen(npcID uint32) []byte {
	packet := make([]byte, 13)
	packet[0] = ProtocolC2S
	gsprotocol.PutU32(packet, 1, npcID)
	return packet
}

// c2s_playertalk (82) chỉ phát bong bóng thoại trên đầu nhân vật và KHÔNG mở
// được NPC. Ghi lại ở đây vì đó là nhầm lẫn dễ mắc khi đọc tên protocol.

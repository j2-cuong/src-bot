package botbehavior

// Lời xin vào tộc đến từ NGƯỜI CHƠI THẬT, qua chát mật.
//
// Luật của người vận hành, chốt 02/09/2026:
//
//	Người chơi chát mật đúng nội dung "Tộc" cho một tộc trưởng. Tộc trưởng kiểm
//	tộc mình đã đủ thành viên trong danh sách chưa; nếu đã đủ thì chuyển lệnh
//	sang tộc trưởng của một tộc CÒN THIẾU để tộc đó mời vào.
//
// Vì sao đường này rẻ: bước định tuyến chạy hoàn toàn trong Coordinator — một
// thể dùng chung cho cả tiến trình — nên nó KHÔNG tốn gói nào. Gói duy nhất đi
// ra là lời mời thật của tộc trưởng nhận việc, và nó chỉ phát khi có người thật
// hỏi. Không có người hỏi thì không có gì chạy.

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gschat"
)

// playerKinRequestKeyword là nội dung DUY NHẤT được nhận.
//
// So khớp chặt, sau khi bỏ khoảng trắng và chuẩn hoá hoa thường — chấp nhận cả
// bản không dấu để người chơi gõ nhanh không bị trượt. Cố ý KHÔNG nhận câu dài
// có chứa chữ "tộc": kênh chát là nơi người ta nói đủ thứ, và một bộ so khớp
// lỏng sẽ biến mọi câu bâng quơ thành một lời mời vào tộc.
var playerKinRequestKeyword = map[string]bool{
	"tộc": true,
	"toc": true,
}

// notePlayerKinRequest xử lý một tin nhắn riêng có thể là lời xin vào tộc.
//
// Trả về true khi tin này đã được nhận là lời xin — kể cả khi không xếp được
// việc — để người gọi không đưa nó tiếp vào hàng đợi hội thoại thường.
func (b *Bot) notePlayerKinRequest(message gschat.Message, now time.Time) bool {
	if b == nil || b.organizer == nil || b.log == nil {
		return false
	}
	if message.Command != gschat.CommandPrivate {
		return false
	}
	if !playerKinRequestKeyword[strings.ToLower(strings.TrimSpace(message.Text))] {
		return false
	}
	// Cùng hàng rào với luồng "PT": tự xác nhận mình là người nhận, để một câu
	// chát không thể làm nhiều bot cùng xếp việc.
	if !strings.EqualFold(strings.TrimSpace(message.Receiver), strings.TrimSpace(b.role)) {
		return false
	}
	sender := strings.TrimSpace(message.Sender)
	if sender == "" || message.SourcePlayerID == 0 {
		b.log.Debug("ORG_PLAYER_KIN_REQUEST_IGNORED", "reason", "sender_identity_unknown",
			"sender", sender, "source_player_id", message.SourcePlayerID)
		return true
	}
	// Người gửi là một vai trong catalog thì đây KHÔNG phải người chơi thật —
	// bot của chính hạm đội đã có đường vào tộc riêng (kinAdmissionDue), và mở
	// thêm đường thứ hai cho chúng là nhân đôi lời mời.
	if b.organizer.RoleInCatalog(sender) {
		b.log.Debug("ORG_PLAYER_KIN_REQUEST_IGNORED", "reason", "sender_is_fleet_role",
			"sender", sender)
		return true
	}
	kinName, err := b.organizer.RequestPlayerKinAdmission(message.SourcePlayerID, sender)
	if err != nil {
		b.log.Event("ORG_PLAYER_KIN_REQUEST_REJECTED", "sender", sender,
			"source_player_id", message.SourcePlayerID, "error", err.Error(), "outbound", false)
		return true
	}
	b.log.Event("ORG_PLAYER_KIN_REQUEST_QUEUED", "sender", sender,
		"source_player_id", message.SourcePlayerID, "kin", kinName, "outbound", false)
	return true
}

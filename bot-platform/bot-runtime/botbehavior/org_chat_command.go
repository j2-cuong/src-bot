package botbehavior

import (
	"strings"

	"kiemthe/bot-platform/bot-runtime/gschat"
)

// Lệnh của người chơi gửi cho MỘT bot, và đường đi của nó khi hạm đội rải trên
// nhiều GameServer.
//
// VÌ SAO CHÁT MẬT KHÔNG ĐỦ. Chát mật là gói c2s_chat lệnh 32
// (KCHATPROTO_PRIVATECHAT). GS nhận nó ở KGS_ChatChannel::ProcessClient_PrivateMsg
// (old_src, kgs_chatchannel.cpp:64) và tra người nhận BẰNG TÊN:
//
//	INT nReceiverId = g_PlayerManager.GetPlayerIDByName(pMsg->szReceiver);
//	if (nReceiverId <= 0)
//	{
//		PostSystemMessage(... G_PLAYER_42 ...);   // "không có người này"
//		return TRUE;                              // KHÔNG chuyển lên GameCenter
//	}
//	SendData_GC(...);                             // chỉ tới đây khi đã tra ra
//
// Bảng tên đó (KGC_PlayerData::m_mpNameId2PlayerId) là bảng CỦA GS ĐANG CHẠY.
// Người nhận ở GS khác thì không tra ra, và nhánh trên trả về ngay — gói không
// bao giờ được chuyển tiếp. Đây đúng điều người vận hành đo được: *"chát mật
// Tộc cùng GS thì được nhưng phải chuyển sang GS của tộc trưởng"*.
//
// Sửa được ở đâu? Không ở bot: bot không phải bên gửi, người chơi mới là. Không
// ở Lua: nhánh này nằm trong GS binary, mà binary thì không sửa được.
//
// ĐƯỜNG ĐI ĐƯỢC: kênh Tộc và kênh Bang của CÙNG gói c2s_chat (lệnh 33,
// KCHATPROTO_CHANNELCHAT) đi qua GameCenter nên phủ mọi GS — đúng cơ chế mà
// Kin:InviteAdd_GS1 dùng để mời người vào tộc xuyên GS
// (kinlogic_gs.lua:257 GlobalExcute), và cũng là cơ chế PHASE10-SPEC.md §4.6 đã
// chốt cho lời gọi bang.
//
// Cái giá của kênh chung là ai cũng nghe thấy. Nên lệnh trên kênh chung BẮT
// BUỘC phải gọi đích danh một bot: "Tộc @TênBot". chatFleetMentionedRole đã làm
// sẵn việc phân giải tên đó, kể cả khi hạm đội chia nhiều tiến trình — vai
// thuộc tiến trình khác bị bỏ qua chứ không bị hai bot cùng nhận.
//
// Chát mật giữ nguyên và KHÔNG cần gọi tên: nó vốn đã tới đúng một người.
func (b *Bot) chatCommandAddressedToSelf(message gschat.Message, keywords map[string]bool) bool {
	if b == nil || len(keywords) == 0 {
		return false
	}
	text := strings.TrimSpace(message.Text)
	if text == "" {
		return false
	}
	if message.Command == gschat.CommandPrivate {
		if !chatCommandKeywordPresent(text, keywords) {
			return false
		}
		// Tự xác nhận MÌNH là người nhận. Gói chát mật mang sẵn tên người nhận
		// và server chỉ giao cho đúng người đó, nhưng chốt lại ở đây là hàng rào
		// cuối chống đúng cái hỏng nặng nhất của luồng này: một câu chát làm
		// NHIỀU PT cùng đá người.
		return strings.EqualFold(strings.TrimSpace(message.Receiver), strings.TrimSpace(b.role))
	}
	// Kênh tổ đội (6) CỐ Ý không nhận: nó chỉ tới các thành viên trong PT nên
	// không xuyên GS được, mà lại tới mọi thành viên cùng lúc — vừa không giải
	// quyết được vấn đề vừa mang đúng rủi ro nhân bản lệnh.
	if message.Channel != gschat.ChannelKin && message.Channel != gschat.ChannelTong {
		return false
	}
	mentionedRole, mentionedOwner, _ := chatFleetMentionedRole(text)
	if mentionedRole == "" {
		// Trên kênh chung, không gọi tên thì không phải lệnh. Im lặng bỏ qua để
		// một câu chát bình thường có chữ "Tộc" không khởi động luồng nào.
		return false
	}
	if mentionedOwner != chatFleetShardIndex() ||
		!strings.EqualFold(mentionedRole, strings.TrimSpace(b.role)) {
		return false
	}
	return chatCommandKeywordPresent(chatCommandStripMention(text, mentionedRole), keywords)
}

// chatCommandMaxWords là độ dài tối đa của một câu còn được coi là LỆNH.
//
// Ngắn thì mới là lệnh. Giữ trần này để một đoạn hội thoại dài tình cờ có chữ
// "tộc" hay "pt" không khởi động luồng nào — đúng nỗi lo đã ghi trong
// playerKinRequestKeyword.
const chatCommandMaxWords = 8

// chatCommandKeywordPresent hỏi "câu này CÓ từ khoá lệnh không", thay cho câu
// hỏi cũ "câu này CÓ PHẢI đúng một từ khoá không".
//
// VÌ SAO NỚI. Bản trước đòi TOÀN BỘ câu bằng đúng từ khoá, nên "pt" chạy còn
// "cho tôi vào pt" thì im lặng tuyệt đối — không một dòng log nào, vì nhánh
// không khớp trả false trước mọi chỗ ghi sổ. Người vận hành gõ một câu tự nhiên
// rồi kết luận luồng chát hỏng, mà không có gì để đối chiếu.
//
// Lý lẽ của chốt chặt nằm ở ghi chú playerKinRequestKeyword: "kênh chát là nơi
// người ta nói đủ thứ". Lý lẽ đó đúng với KÊNH CHUNG, và trên kênh chung câu
// lệnh vẫn buộc phải gọi đích danh tên bot — mention đã là hàng rào rồi. Với
// chát mật thì gói vốn đã tới đúng một người và đã đối chiếu tên người nhận.
// Hai hàng rào ấy làm việc phân biệt lệnh với chuyện phiếm, không phải việc bắt
// người chơi gõ chính xác hai ký tự.
//
// Vẫn chặt ở hai điểm: so khớp theo TỪ (không phải chuỗi con, nên "ptx" hay
// "toàn" không khớp), và chỉ nhận câu ngắn.
func chatCommandKeywordPresent(text string, keywords map[string]bool) bool {
	if len(keywords) == 0 {
		return false
	}
	if keywords[strings.ToLower(strings.TrimSpace(text))] {
		return true
	}
	fields := strings.Fields(text)
	if len(fields) == 0 || len(fields) > chatCommandMaxWords {
		return false
	}
	for _, field := range fields {
		if keywords[strings.ToLower(strings.Trim(field, chatCommandTrimCutset))] {
			return true
		}
	}
	return false
}

// chatCommandTrimCutset là dấu câu bám quanh một từ. "pt." và "pt!" vẫn là "pt".
const chatCommandTrimCutset = ".,!?;:\"'()[]{}<>@"

// chatCommandWordCount đếm số từ, để nơi ghi sổ nói được câu chát dài bao nhiêu
// mà KHÔNG ghi nội dung — chát của người chơi không thuộc về tệp log.
func chatCommandWordCount(text string) int {
	return len(strings.Fields(text))
}

// chatCommandStripMention bóc phần gọi tên ra khỏi câu lệnh, để phần còn lại đối
// chiếu được với đúng bộ từ khoá mà chát mật dùng.
//
// Bóc theo TỪ chứ không cắt chuỗi con: tên vai có thể trùng một đoạn trong từ
// khoá, và cắt chuỗi con sẽ để lại rác làm câu lệnh không khớp.
func chatCommandStripMention(text, role string) string {
	fields := strings.Fields(text)
	kept := make([]string, 0, len(fields))
	dropped := false
	for _, field := range fields {
		candidate := strings.TrimPrefix(field, "@")
		if !dropped && strings.EqualFold(candidate, strings.TrimSpace(role)) {
			dropped = true
			continue
		}
		kept = append(kept, field)
	}
	return strings.TrimSpace(strings.Join(kept, " "))
}

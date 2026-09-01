package botbehavior

// Chát cứu hộ: gọi người ngoài tổ đội khi bị PK.
//
// Vì sao là CHÁT chứ không phải một sự vụ dùng chung: bản trước gọi hạm đội qua
// bot_defense_active.json — một tệp dùng chung có khoá tiến trình. Nó không tốn
// gói nào (không script Lua nào đọc tệp đó), nhưng nó CHẬM: các bot khác chỉ
// thấy ở vòng đọc sau, tính bằng chục giây, trong khi một vụ PK xong trong vài
// giây. Nó còn im lặng đúng lúc cần nhất vì đòi bằng chứng "đang luyện cấp" và
// đòi nhân vật có tộc/bang.
//
// Kênh bang đi bằng gói native `c2s_chat` qua GameCenter nên tới NGAY và xuyên
// mọi GameServer — đúng thứ hạm đội rải 9 GS cần.
//
// CÓ HAI HỆ CHÁT, đừng nhầm:
//
//	c2s_playersendchat (86)  kênh bang CHAT_CUR_CHANNEL_TONG = 6  — chỉ trong một GS
//	c2s_chat                 kênh bang emKCHANNEL_TONG      = 7  — xuyên mọi GS
//
// Dùng cái thứ hai (kchanneldef.h:51). gschat đã dựng sẵn theo
// KChatChannel_Client::SendChannelMsg.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gschat"
)

const (
	// rescueChatTag mở đầu mọi tin cứu hộ. Cố định để bot khác nhận ra ngay và
	// người đọc cũng hiểu.
	rescueChatTag = "[CỨU]"

	// pkDisbandTag là nhãn RIÊNG của lệnh giải tán.
	//
	// Cố ý không bám ké nhãn [CỨU]: bản trước ghép "giải tán" vào cuối một tin
	// [CỨU] rồi phân tích lại bằng parseRescueChat, mà hàm đó đòi trường thứ hai
	// phải là "x,y" — tin giải tán không có toạ độ nên KHÔNG BAO GIỜ khớp, và
	// lệnh giải tán không ai nhận ra. Hai loại tin thì hai nhãn.
	pkDisbandTag = "[TAN]"

	// rescueCallWindow là hiệu lực của một lời gọi cứu: lên đó đánh nhau chừng
	// này rồi tất cả về.
	//
	// Đây KHÔNG phải hạn chờ kiểu "quá giờ thì bỏ" — vụ đóng sớm hơn khi bên
	// phát về thôn. Nó chỉ là trần trên để một lời gọi bị bỏ quên không treo mãi.
	rescueCallWindow = 30 * time.Minute
)

// rescueCall là một lời gọi cứu đang có hiệu lực.
type rescueCall struct {
	mapID    int32
	x, y     int32
	victim   string
	received time.Time
}

// rescueState giữ cả bên phát lẫn bên nhận trên cùng một bot.
type rescueState struct {
	// sentMapID / sentAt là chốt "một map chỉ chát một lần".
	//
	// Khoá theo MAP chứ không theo đồng hồ: bạn đã chốt vòng đời là bị đánh ->
	// đánh nhau -> về thôn -> chạy lại bãi. Về thôn là đổi map, nên chốt tự mở,
	// và lên bãi lại là một map mới. Không cần thêm hạn chờ nào.
	sentMapID int32
	sentAt    time.Time

	inbound rescueCall
}

// rescueChatText dựng tin theo đúng định dạng đã chốt.
func rescueChatText(mapID, x, y int32, victim string) string {
	victim = strings.TrimSpace(victim)
	if victim == "" {
		victim = "?"
	}
	return fmt.Sprintf("%s %d %d,%d — %s", rescueChatTag, mapID, x, y, victim)
}

// parseRescueChat đọc lại tin do chính hạm đội phát ra.
//
// Trả về false với mọi thứ không khớp khuôn, kể cả tin người thật gõ tay có chữ
// "cứu" — chỉ nhận đúng khuôn máy sinh, để một câu nói đùa trên kênh bang không
// kéo cả hạm đội đi.
func parseRescueChat(text string) (rescueCall, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, rescueChatTag) {
		return rescueCall{}, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, rescueChatTag))
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return rescueCall{}, false
	}
	mapID, err := strconv.ParseInt(fields[0], 10, 32)
	if err != nil || mapID <= 0 {
		return rescueCall{}, false
	}
	coords := strings.SplitN(fields[1], ",", 2)
	if len(coords) != 2 {
		return rescueCall{}, false
	}
	x, errX := strconv.ParseInt(coords[0], 10, 32)
	y, errY := strconv.ParseInt(coords[1], 10, 32)
	if errX != nil || errY != nil {
		return rescueCall{}, false
	}
	victim := ""
	if index := strings.Index(rest, "—"); index >= 0 {
		victim = strings.TrimSpace(rest[index+len("—"):])
	}
	return rescueCall{mapID: int32(mapID), x: int32(x), y: int32(y), victim: victim}, true
}

// maybeSendRescueCall phát một lời gọi cứu, nhiều nhất một lần cho mỗi map.
//
// Gọi từ đường quan sát gói khi bot vừa bị đánh. Chỉ CHÍNH NGƯỜI BỊ ĐÁNH chát —
// một vụ vây đánh sáu người thì ra một tin, không phải sáu.
func (b *Bot) maybeSendRescueCall(playerID uint32, now time.Time) {
	if b == nil || b.send == nil || b.world == nil || b.log == nil {
		return
	}
	// PlayerID của chính bot có thể bằng 0 — nó chỉ học được từ một số gói nhất
	// định. gschat.BuildChannel từ chối id 0, nên chặn sớm ở đây cho có lý do rõ
	// ràng trong log thay vì một lỗi dựng gói khó hiểu.
	if playerID == 0 {
		b.log.Debug("RESCUE_CALL_SKIPPED", "reason", "self_player_id_unknown")
		return
	}
	mapID := b.world.MapTemplateID()
	if mapID <= 0 {
		return
	}
	if b.rescue.sentMapID == mapID {
		return
	}
	// Chỉ gọi cứu khi ĐANG TRÊN TUYẾN LUYỆN CẤP — đúng luật "các thành viên
	// trong toạ độ train đó mới có quyền chát kênh bang".
	//
	// Dùng OnTrainingRoute chứ KHÔNG dùng Enabled: Enabled chỉ nói tính năng
	// train có bật cho nhân vật này, nên nó vẫn true khi bot đang ở Tống Kim,
	// đang đi boss hay đang hành quân — những nơi đã có cơ chế riêng và một lời
	// gọi cứu ở đó chỉ kéo người ra khỏi việc của họ.
	if b.training == nil || !b.training.OnTrainingRoute() {
		return
	}
	self, known := b.world.Self()
	if !known || self.ID == 0 {
		return
	}
	text := rescueChatText(mapID, self.Position.X, self.Position.Y, b.role)
	packet, err := gschat.BuildChannel(playerID, b.role, gschat.ChannelTong, text)
	if err != nil {
		b.log.Debug("RESCUE_CALL_SKIPPED", "reason", "build_failed", "error", err)
		return
	}
	if err := b.send.Send(packet); err != nil {
		// Nghẽn làn gửi thì THÔI, không xếp hàng thử lại: lời gọi cứu chỉ có giá
		// trị trong vài giây đầu, và một hàng đợi thử lại chính là thứ biến một
		// vụ PK thành một tràng tin rác trên kênh bang.
		b.log.Debug("RESCUE_CALL_SKIPPED", "reason", "send_failed", "error", err)
		return
	}
	b.rescue.sentMapID = mapID
	b.rescue.sentAt = now
	b.log.Event("RESCUE_CALL_SENT", "map_id", mapID,
		"x", self.Position.X, "y", self.Position.Y, "outbound", true)
}

// noteRescueChat ghi nhận một lời gọi cứu đọc được trên kênh bang.
func (b *Bot) noteRescueChat(message gschat.Message, now time.Time) bool {
	if b == nil || message.Channel != gschat.ChannelTong {
		return false
	}
	// Lệnh giải tán đóng vụ đang mở, và phải xét TRƯỚC lời gọi cứu vì nó cũng
	// mang khuôn [CỨU].
	if mapID, disband := parsePKDisband(message.Text); disband {
		if b.rescue.inbound.mapID == mapID {
			b.rescue.inbound = rescueCall{}
			if b.log != nil {
				b.log.Event("RESCUE_CALL_CLOSED", "map_id", mapID,
					"reason", "disband_announced", "outbound", false)
			}
		}
		return true
	}
	call, ok := parseRescueChat(message.Text)
	if !ok {
		return false
	}
	// Tin của chính mình thì bỏ qua: kênh bang dội lại cho người phát.
	if strings.EqualFold(strings.TrimSpace(call.victim), strings.TrimSpace(b.role)) {
		return true
	}
	call.received = now
	b.rescue.inbound = call
	if b.log != nil {
		b.log.Event("RESCUE_CALL_RECEIVED", "map_id", call.mapID,
			"x", call.x, "y", call.y, "victim", call.victim,
			"free", b.rescueResponderFree(now), "outbound", false)
	}
	return true
}

// ActiveRescueCall trả về lời gọi cứu còn hiệu lực, nếu có.
func (b *Bot) ActiveRescueCall(now time.Time) (rescueCall, bool) {
	if b == nil || b.rescue.inbound.mapID == 0 || b.rescue.inbound.received.IsZero() {
		return rescueCall{}, false
	}
	if now.Sub(b.rescue.inbound.received) > rescueCallWindow {
		return rescueCall{}, false
	}
	return b.rescue.inbound, true
}

// rescueResponderFree cho biết bot này có được phép bỏ việc đang làm để đi cứu
// hay không.
//
// Định nghĩa của người vận hành, chốt ngày 02/09/2026:
//
//	RẢNH     = đang ở chính map đó, hoặc đang đi train ở nơi khác.
//	KHÔNG    = đang hoàn thiện thông tin nhân vật, đang Du Long, đang cường hóa.
//
// Vì sao ba việc kia không được ngắt: cả ba đều là nghi thức có gói đang bay
// hoặc có tài nguyên đã trả tiền. Bỏ dở giữa chừng không chỉ mất lượt, nó còn để
// lại một biên nhận không ai nhận — đúng loại treo đã ăn của hạm đội hàng chục
// phút mỗi lần (xem han-cho-bien-nhan-chi-bat-missing).
//
// Đang train thì được ngắt: bãi train không mất gì khi bỏ dở, và chạy lại được.
func (b *Bot) rescueResponderFree(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.onboardingProgressionBlocked() {
		return false
	}
	if b.youlong != nil && b.youlong.Active() {
		return false
	}
	if b.forge != nil && b.forge.Active() {
		return false
	}
	// Đang tự mình bị đánh thì lo thân trước.
	if b.selfDefense != nil && b.selfDefense.retaliationFresh(now) {
		return false
	}
	call, active := b.ActiveRescueCall(now)
	if !active {
		return false
	}
	if b.world != nil && b.world.MapTemplateID() == call.mapID {
		return true
	}
	// "Đang đi train ở nơi khác" — lại là OnTrainingRoute, không phải Enabled.
	// Enabled true cả khi bot đang giữa Tống Kim, mà kéo người khỏi chiến trường
	// đi cứu một vụ PK ở bãi là đổi một việc lớn lấy một việc nhỏ.
	return b.training != nil && b.training.OnTrainingRoute()
}

// sendPKDisbandChat phát lệnh giải tán lên kênh bang.
//
// Dùng lại đúng đường của chát cứu hộ nên không thêm loại gói nào vào hệ thống,
// và người đọc thấy hai tin cùng khuôn nên hiểu ngay chúng thuộc một vụ.
func (b *Bot) sendPKDisbandChat(playerID uint32, mapID int32) {
	if b == nil || b.send == nil || b.log == nil {
		return
	}
	text := fmt.Sprintf("%s %d — giải tán, ai về nhà nấy", pkDisbandTag, mapID)
	packet, err := gschat.BuildChannel(playerID, b.role, gschat.ChannelTong, text)
	if err != nil {
		b.log.Debug("PK_DISBAND_SKIPPED", "reason", "build_failed", "error", err)
		return
	}
	if err := b.send.Send(packet); err != nil {
		b.log.Debug("PK_DISBAND_SKIPPED", "reason", "send_failed", "error", err)
	}
}

// parsePKDisband nhận ra lệnh giải tán để bên nhận đóng vụ.
func parsePKDisband(text string) (int32, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, pkDisbandTag) {
		return 0, false
	}
	fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(trimmed, pkDisbandTag)))
	if len(fields) < 1 {
		return 0, false
	}
	mapID, err := strconv.ParseInt(fields[0], 10, 32)
	if err != nil || mapID <= 0 {
		return 0, false
	}
	return int32(mapID), true
}

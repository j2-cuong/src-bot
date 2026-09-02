package botbehavior

import (
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// Báo danh Tống Kim bằng TRUYỀN TỐNG PHÙ — đúng luồng của client thật.
//
// VÌ SAO ĐƯỜNG NÀY, KHÔNG PHẢI GỌI THẲNG SCRIPT.
//
// Tống Kim chỉ chạy trên MỘT GameServer, mà `Battle.tbMissions` là bảng trong
// tiến trình của từng GS. Nhân vật đứng trên GS luyện cấp hỏi GS của chính nó
// thì không bao giờ thấy trận nào — mọi đường báo danh nào phải "hỏi trận trước"
// đều tự khoá mình ở đó.
//
// Truyền tống phù thì KHÔNG hỏi trận nào cả. Chuỗi thoại của nó dựng lựa chọn
// từ `Battle.MAPID_LEVEL_CAMP` — một bảng CẤU HÌNH TĨNH nạp trên mọi GS — nên nó
// chạy được từ bất kỳ đâu. Đó cũng là đường mà một người chơi thật dùng:
// `Battle:SendBTOpenInfo` nói thẳng "tìm Quan Mộ Binh hoặc dùng Chiêu Thư Tống
// Kim".
//
// Chuỗi ba bước, tất cả đã có sẵn phía server, không sửa một dòng Lua nào:
//
//	dùng phù  -> Dialog "Bạn muốn đi đâu"          -> chọn "Chiến Trường Tống Kim"
//	          -> chuansongfu:OnTransBattle          -> songjinzhaoshu:OnUse
//	          -> Dialog "Bạn muốn đến điểm báo danh nào?"
//	          -> chọn "Báo danh chiến trường_Tống|Kim(...)"
//	          -> songjinzhaoshu:TransPlayer         -> Battle:EnterRegistPlace
//
// `EnterRegistPlace` mới là bước làm đủ ba việc của đường chính thức: xếp lại
// phe theo bang hội (`ResolveTongKimCamp`), thả người xuống `Battle.POS_SIGNUP`,
// và `SetFightState(0)`. Vì thế phải đi hết chuỗi thoại chứ không tự dịch chuyển
// tới map báo danh bằng đường truyền tống thường — map báo danh cũng không nằm
// trong `tbBaseMap` lẫn `tbBotTrainMap` nên đường đó trả "Nơi này không thể đến!".
//
// PHÙ KHÔNG BỊ TIÊU HAO: `songjinzhaoshu.tbItemId` khai `[195] = 0` và
// `[235] = 0`, tức hai loại truyền tống phù vô hạn dùng bao nhiêu lần cũng được.
// Chỉ Chiêu Thư thường (`[27] = 1`) mới bị trừ.

const (
	// tongKimSignupDialogTimeout là hạn chờ cho MỘT bước thoại.
	//
	// Server trả hộp thoại ngay trong khung hình xử lý gói dùng vật phẩm, nên
	// quá mốc này nghĩa là gói rơi hoặc script từ chối — thử lại cả chuỗi từ
	// đầu rẻ hơn là chờ tiếp một hộp thoại không bao giờ tới.
	tongKimSignupDialogTimeout = 8 * time.Second

	// tongKimSignupUseRetry là giãn cách giữa hai lần dùng phù.
	//
	// songjinzhaoshu:TransPlayer niệm 10 giây khi nhân vật đang ở trạng thái
	// chiến đấu, và 13 sự kiện huỷ nó — trong đó có emEVENT_MOVE và
	// emEVENT_ATTACKED. Nên nhịp thử lại phải dài hơn quãng niệm đó, nếu không
	// lần thử sau tự huỷ lần trước bằng chính emEVENT_USEITEM.
	tongKimSignupUseRetry = 14 * time.Second
)

// tongKimSignupPhase là bước đang chờ trong chuỗi thoại.
type tongKimSignupPhase uint8

const (
	tongKimSignupIdle tongKimSignupPhase = iota
	// tongKimSignupWantBattle: đã dùng phù, đang chờ hộp thoại "Bạn muốn đi đâu".
	tongKimSignupWantBattle
	// tongKimSignupWantCamp: đã chọn "Chiến Trường Tống Kim", đang chờ hộp thoại
	// chọn điểm báo danh.
	tongKimSignupWantCamp
	// tongKimSignupSent: đã chọn xong, đang chờ server dịch chuyển.
	tongKimSignupSent
)

type tongKimSignupTalisman struct {
	phase      tongKimSignupPhase
	phaseSince time.Time
	nextUseAt  time.Time
	grantAt    time.Time
	requestID  string
}

// signupTalismanReady cho biết chuỗi thoại có đang chạy dở không. Đang dở thì
// nhánh REGISTER không được gửi thêm gói nào.
func (controller *TongKimController) signupTalismanBusy(now time.Time) bool {
	if controller == nil || controller.signup.phase == tongKimSignupIdle {
		return false
	}
	if now.Sub(controller.signup.phaseSince) > tongKimSignupDialogTimeout {
		controller.resetSignupTalisman(now, "dialog_timeout")
		return false
	}
	return true
}

func (controller *TongKimController) resetSignupTalisman(now time.Time, reason string) {
	if controller == nil {
		return
	}
	if controller.signup.phase != tongKimSignupIdle && controller.bot != nil {
		controller.bot.log.Event("TONG_KIM_SIGNUP_TALISMAN_RESET",
			"phase", int(controller.signup.phase), "reason", reason, "outbound", false)
	}
	controller.signup.phase = tongKimSignupIdle
	controller.signup.phaseSince = time.Time{}
	if reason == "dialog_timeout" {
		controller.signup.nextUseAt = now.Add(tongKimSignupUseRetry)
	}
}

func (controller *TongKimController) setSignupPhase(phase tongKimSignupPhase, now time.Time) {
	controller.signup.phase = phase
	controller.signup.phaseSince = now
}

// useSignupTalisman dùng truyền tống phù để mở chuỗi thoại báo danh.
//
// Trả về true khi đã gửi gói (hoặc đang trong giãn cách hợp lệ), false khi
// không có phù và đã xin cấp.
func (controller *TongKimController) useSignupTalisman(now time.Time) bool {
	bot := controller.bot
	if bot == nil || bot.inventory == nil {
		return false
	}
	if !controller.signup.nextUseAt.IsZero() && now.Before(controller.signup.nextUseAt) {
		return true
	}
	item, found := bot.inventory.Find(gsitem.UnlimitedTeleport195, gsitem.UnlimitedTeleport235)
	if !found {
		controller.requestSignupTalisman(now)
		return false
	}
	if err := controller.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		if SendThrottled(err) {
			return true
		}
		bot.log.Error("TONG_KIM_SIGNUP_TALISMAN_USE_FAIL", "error", err)
		controller.signup.nextUseAt = now.Add(tongKimSignupUseRetry)
		return false
	}
	controller.signup.nextUseAt = now.Add(tongKimSignupUseRetry)
	controller.setSignupPhase(tongKimSignupWantBattle, now)
	bot.log.Event("TONG_KIM_SIGNUP_TALISMAN_USED",
		"item_id", item.ID, "particular", item.Template.Particular,
		"map_id", bot.world.MapTemplateID(), "outbound", true)
	return true
}

// requestSignupTalisman xin một truyền tống phù vô hạn. Xin loại 235 giống hệt
// Traveler: đây là cùng một vật phẩm, không phải một loại riêng cho Tống Kim.
func (controller *TongKimController) requestSignupTalisman(now time.Time) {
	bot := controller.bot
	if bot == nil || bot.granter == nil || strings.TrimSpace(bot.role) == "" {
		return
	}
	cooldown := bot.config.GrantCooldown
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	if !controller.signup.grantAt.IsZero() && now.Sub(controller.signup.grantAt) < cooldown {
		return
	}
	controller.signup.grantAt = now
	template := grantqueue.Template{
		Genre:      int(gsitem.UnlimitedTeleport235.Genre),
		Detail:     int(gsitem.UnlimitedTeleport235.Detail),
		Particular: int(gsitem.UnlimitedTeleport235.Particular),
		Level:      int(gsitem.UnlimitedTeleport235.Level),
	}
	requestID, err := bot.granter.RequestItem(bot.role, template, 1, now)
	if err != nil {
		bot.log.Error("TONG_KIM_SIGNUP_TALISMAN_GRANT_FAIL", "error", err)
		return
	}
	controller.signup.requestID = requestID
	bot.log.Event("TONG_KIM_SIGNUP_TALISMAN_GRANT_REQUESTED",
		"request", requestID, "item", template.String(), "outbound", false)
}

// HandleSignupDialog trả lời hai hộp thoại của chuỗi báo danh.
//
// Khớp theo VĂN BẢN của lựa chọn, không theo chỉ số. Chỉ số của hộp thoại thứ
// hai phụ thuộc `Battle:GetOpenCount` — số thứ tự trận đang mở — nên nó đổi theo
// cấu hình từng ngày; khớp theo chỉ số là cách chắc chắn để một hôm nào đó cả
// hạm đội báo danh nhầm phe.
func (controller *TongKimController) HandleSignupDialog(script gsitem.UIScript, now time.Time) bool {
	if controller == nil || controller.bot == nil {
		return false
	}
	if script.UIID != gsitem.UISelectDialog {
		return false
	}
	switch controller.signup.phase {
	case tongKimSignupWantBattle:
		return controller.selectSignupOption(script, now, tongKimSignupWantCamp,
			"chiến trường tống kim")
	case tongKimSignupWantCamp:
		return controller.selectSignupOption(script, now, tongKimSignupSent,
			controller.signupCampNeedle())
	default:
		return false
	}
}

// signupCampNeedle là đoạn văn bản nhận ra đúng phe của bang hội mình.
//
// songjinzhaoshu.tbCamp dựng nhãn "Báo danh chiến trường_Tống(...)" và
// "..._Kim(...)". Phe do server chốt theo bang hội (Battle.TONG_KIM_BOT_TONGS),
// và authoritativeCamp đọc lại đúng con số đó, nên hai bên không lệch nhau.
func (controller *TongKimController) signupCampNeedle() string {
	if controller.authoritativeCamp() == tongKimCampJin {
		return "chiến trường_kim"
	}
	return "chiến trường_tống"
}

func (controller *TongKimController) selectSignupOption(script gsitem.UIScript, now time.Time,
	next tongKimSignupPhase, needle string) bool {

	bot := controller.bot
	for index, option := range script.Options {
		if !strings.Contains(tongKimDialogFold(option), needle) {
			continue
		}
		if err := controller.send.Send(gsitem.BuildSelectUI(int32(index), 0, 0, 0)); err != nil {
			if SendThrottled(err) {
				return true
			}
			bot.log.Error("TONG_KIM_SIGNUP_DIALOG_SELECT_FAIL",
				"needle", needle, "option", index, "error", err)
			controller.resetSignupTalisman(now, "select_failed")
			return true
		}
		controller.setSignupPhase(next, now)
		bot.log.Event("TONG_KIM_SIGNUP_DIALOG_SELECTED",
			"needle", needle, "option", index, "options", len(script.Options),
			"outbound", true)
		return true
	}
	// Không tìm thấy lựa chọn: ghi RA CẢ danh sách. Nhãn do script server dựng
	// nên nó đổi được bất cứ lúc nào, và không có dòng này thì lần sau lại phải
	// đoán xem chuỗi khớp đã hỏng ở đâu.
	bot.log.Event("TONG_KIM_SIGNUP_DIALOG_NO_MATCH",
		"needle", needle, "options", len(script.Options),
		"text", strings.Join(script.Options, "|"), "outbound", false)
	controller.resetSignupTalisman(now, "option_not_found")
	return true
}

// tongKimDialogFold bỏ thẻ màu và hạ chữ thường để so khớp.
//
// Nhãn của server bọc trong <color=orange>...<color>, và các thẻ đó là một phần
// của chuỗi gửi xuống client. So khớp thẳng trên chuỗi thô sẽ trượt.
func tongKimDialogFold(option string) string {
	folded := strings.ToLower(strings.TrimSpace(option))
	for {
		open := strings.IndexByte(folded, '<')
		if open < 0 {
			break
		}
		close := strings.IndexByte(folded[open:], '>')
		if close < 0 {
			folded = folded[:open]
			break
		}
		folded = folded[:open] + folded[open+close+1:]
	}
	return strings.TrimSpace(folded)
}

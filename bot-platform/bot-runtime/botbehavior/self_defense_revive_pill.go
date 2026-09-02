package botbehavior

// Cục hồi sinh của một vụ PK: xin theo luồng Càn Khôn Phù, dùng cho tới khi hết,
// hết thì giải tán.
//
// Luật của người vận hành, chốt 02/09/2026:
//
//	Bị tấn công  -> XIN LUÔN 20 cục.
//	Chết         -> dùng một cục.
//	Dùng hết     -> lệnh dùng báo lỗi -> bắt lỗi đó -> phát lệnh giải tán PK.
//	Giữa hai mốc -> KHÔNG giữ một state nào.
//
// "Không giữ state" là phần quan trọng nhất, và nó không phải để tiết kiệm mã.
// Bot đã trả giá nhiều lần cho những bộ đếm tự bịa: một con số đếm cục thuốc
// trong RAM Go sẽ lệch với túi đồ thật ngay lần reconnect đầu tiên (soak có 119
// reconnect trong 30 phút), rồi bot hoặc dừng sớm khi vẫn còn thuốc, hoặc đòi
// dùng thuốc không tồn tại mãi mãi.
//
// TÚI ĐỒ CHÍNH LÀ STATE. Nó do server đồng bộ, sống qua reconnect, và không bịa
// được. Vì thế ở đây chỉ có đúng một chốt nhớ: "đã xin cho map này chưa" — cùng
// một chốt với chát cứu hộ, và cũng tự mở khi về thôn.
//
// Cạm bẫy đã lường: KHÔNG đếm số cục còn lại để quyết định. Đếm là dựng lại state
// vừa nói. Cứ thử dùng; không tìm thấy trong túi CHÍNH LÀ tín hiệu đã hết.

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

const (
	// revivePillCount là số cục xin cho mỗi vụ PK.
	//
	// PHẢI ≤ TRẦN CỦA CẢ HAI PHÍA, và cả hai đều chốt 5:
	// grantqueue.MaxCountPerRequest = 5, và bot_item_grant.lua:56
	// tb.nMaxCount = 5. Giá trị cũ là 20, tức mọi lời xin đều bị hàng đợi trả
	// lỗi "số lượng phải trong khoảng 1..5" TRƯỚC KHI chạm tới server — tính
	// năng thuốc hồi sinh chưa từng cấp được một cục nào. Đo trên log
	// 02/09/2026: 115 dòng PK_REVIVE_PILL_GRANT_FAIL, 0 dòng
	// PK_REVIVE_PILL_REQUESTED.
	revivePillCount = 5

	// Cửu Chuyển Tục Mệnh Hoàn — setting/item/001/other/scriptitem.txt dòng 356.
	// Genre 18 / Detail 1 / Particular 218 / Level 1, ClassName jiuzhuanxumingwan.
	revivePillGenre      = 18
	revivePillDetail     = 1
	revivePillParticular = 218
	revivePillLevel      = 1
)

// revivePillTemplate là khuôn tra túi đồ và khuôn xin cấp.
func revivePillTemplate() gsitem.Template {
	return gsitem.Template{
		Genre: revivePillGenre, Detail: revivePillDetail,
		Particular: revivePillParticular, Level: revivePillLevel,
	}
}

// requestRevivePills xin 20 cục khi vừa bị tấn công.
//
// Đi qua ĐÚNG luồng Càn Khôn Phù: ghi một yêu cầu vào hàng đợi cấp vật phẩm, để
// script phía server gọi AddItem. Xác nhận KHÔNG lấy từ hàng đợi mà lấy từ chính
// gói đồng bộ túi đồ — thuốc xuất hiện trong túi là xong.
//
// Chốt một lần mỗi map, giống chát cứu hộ: một vụ PK ra đúng một lời xin, và về
// thôn thì chốt tự mở cho vụ sau.
func (b *Bot) requestRevivePills(now time.Time) {
	if b == nil || b.granter == nil || b.world == nil || b.log == nil {
		return
	}
	mapID := b.world.MapTemplateID()
	if mapID <= 0 || b.revivePillMapID == mapID {
		return
	}
	template := revivePillTemplate()
	requestID, err := b.granter.RequestItem(b.role, grantqueue.Template{
		Genre: int(template.Genre), Detail: int(template.Detail),
		Particular: int(template.Particular), Level: int(template.Level),
	}, revivePillCount, now)
	if err != nil {
		// Không thử lại theo đồng hồ. Lần bị đánh sau trên một map khác là cơ hội
		// tiếp theo, và một vòng thử lại ở đây chỉ đổ thêm yêu cầu vào hàng đợi
		// đúng lúc hạm đội đang bận nhất.
		//
		// Chốt phải đóng Ở ĐÂY chứ không chỉ ở nhánh thành công. Bản trước chỉ
		// ghi revivePillMapID khi xin được, nên một lời xin hỏng được lặp lại ở
		// MỌI nhịp — đúng như ghi chú ngay trên nói là không được làm. Đo trên
		// log 02/09/2026: 9 nhân vật sinh 115 dòng lỗi, riêng MộDungPhục 9 dòng
		// trong 14 giây, đều trên cùng một map.
		b.revivePillMapID = mapID
		b.log.Error("PK_REVIVE_PILL_GRANT_FAIL", "map_id", mapID, "error", err)
		return
	}
	b.revivePillMapID = mapID
	b.log.Event("PK_REVIVE_PILL_REQUESTED", "request", requestID, "map_id", mapID,
		"count", revivePillCount, "outbound", false)
}

// useRevivePill dùng một cục.
//
// Trả về lỗi khi KHÔNG CÒN CỤC NÀO — đó là tín hiệu kết thúc vụ PK mà người vận
// hành đã chốt, không phải một sự cố. Nơi gọi bắt lỗi này và phát lệnh giải tán.
//
// Không đếm, không nhớ. Túi đồ là nguồn duy nhất.
func (b *Bot) useRevivePill(now time.Time) error {
	if b == nil || b.inventory == nil || b.send == nil {
		return fmt.Errorf("revive pill: bot chua san sang")
	}
	item, found := b.inventory.Find(revivePillTemplate())
	if !found {
		return errRevivePillExhausted
	}
	// Chỉ dùng cục nằm trong TÚI. Vật phẩm ở kho hay ở ô trang bị không dùng
	// được, và gửi lệnh dùng lên một ô sai là một gói chết cộng một biên nhận
	// không ai nhận.
	if !gsitem.IsBagRoom(item.Room) {
		return errRevivePillExhausted
	}
	if err := b.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		return fmt.Errorf("revive pill: gui lenh dung: %w", err)
	}
	if b.log != nil {
		b.log.Event("PK_REVIVE_PILL_USED", "item_id", item.ID,
			"room", item.Room, "x", item.X, "y", item.Y, "outbound", true)
	}
	return nil
}

// errRevivePillExhausted là tín hiệu "hết 20 cục".
var errRevivePillExhausted = fmt.Errorf("revive pill: het cuc")

// RevivePillExhausted cho biết một lỗi có phải là tín hiệu hết cục hay không.
func RevivePillExhausted(err error) bool { return err == errRevivePillExhausted }

// announcePKDisband phát lệnh giải tán vụ PK lên kênh bang.
//
// Gọi khi đã dùng hết cục. Sau tin này, ai về nhà nấy: đội đi cứu quay lại bãi
// train của mình, đội bị đánh cũng vậy, qua đường về thôn sẵn có
// (config.HomeMapID).
//
// Dùng lại đúng đường chát cứu hộ nên không thêm gói mới nào vào hệ thống.
func (b *Bot) announcePKDisband(playerID uint32, now time.Time) {
	if b == nil || b.send == nil || b.world == nil || b.log == nil {
		return
	}
	if playerID == 0 {
		b.log.Debug("PK_DISBAND_SKIPPED", "reason", "self_player_id_unknown")
		return
	}
	mapID := b.world.MapTemplateID()
	if mapID <= 0 || b.pkDisbandMapID == mapID {
		return
	}
	b.pkDisbandMapID = mapID
	b.log.Event("PK_DISBAND_ANNOUNCED", "map_id", mapID, "outbound", true)
	b.sendPKDisbandChat(playerID, mapID)
}

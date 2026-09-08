package botbehavior

// ==================================================================================
// CHUỖI THEO GIỜ (mục 16 của luật vận hành, chốt 2026-09-05)
//
//	ĐI DU LONG XONG  →  CHECK HÀNH TRANG  →  CƯỜNG HÓA
//
// Luật bất biến, KHÔNG được đảo:
//   1. Check hành trang (state_hourly.last_inventory_check_at) chỉ được chạy sau
//      khi Du Long của ngày đó XONG (doneFor == ngày server, không có lượt dở).
//   2. Cường hóa (forge workflow) không được bắt đầu trước khi Du Long xong.
//   3. Cường hóa phải đứng SAU một lượt check hành trang còn hạn (trong chu kỳ
//      3 tiếng) — hành trang phải được soi trước khi đập đồ, không được ngược.
//
// Vì sao phải có cổng này: bộ trước từng để check hành trang và cường hóa chạy
// chen ngang Du Long — mỗi thay đổi hành trang trong lúc Du Long đang giữ item
// lane sinh thêm vòng xin ảnh chụp hành trang, spam gói tới mức CPU tăng vọt.
// Cổng này đóng chuỗi lại theo đúng thứ tự; các bước đang DỞ của lượt cường hóa
// trước cổng không bị đá (một món đã đập là phải làm cho xong — luật riêng đã
// có ở forge slice).
// ==================================================================================

import (
	"strings"
	"time"
)

// hourlyChainYoulongWaitTimeout là hạn chờ TỐI ĐA của cổng Du Long trong một
// ngày server. Du Long retry vô hạn với backoff có trần — nếu server từ chối lì
// cả ngày (phòng đầy, cửa đóng) thì không có finishDay nào chốt, và không có
// van này thì cả chuỗi hành trang + cường hóa của bot đó đông cứng tới hết
// ngày. Hết hạn: chuỗi MỞ có chủ đích kèm log lớn để vận hành biết luật đã bị
// bỏ qua vì lỗi Du Long, chứ không phải luật bị phá ngầm.
const hourlyChainYoulongWaitTimeout = 8 * time.Hour

// hourlyChainBlocked trả về lý do chuỗi theo giờ CHƯA được mở; rỗng = mở.
//
// Thứ tự đánh giá cố ý: Du Long trước, check hành trang sau — để log luôn chỉ
// ra viên đá bị chặn ĐẦU TIÊN trong chuỗi, không phải cả danh sách.
//
// Đây là cổng của MẮT XÍCH CUỐI (cường hóa). Mắt xích giữa — chính lượt check
// hành trang — phải hỏi hourlyChainYoulongBlocked, xem chú thích ở đó.
func (b *Bot) hourlyChainBlocked(now time.Time) string {
	if b == nil {
		return ""
	}
	if reason := b.hourlyChainYoulongBlocked(now); reason != "" {
		return reason
	}
	// (2) Check hành trang phải còn hạn trong chu kỳ 3 tiếng. Không có DB thì
	// không có mốc nào để so — giữ hành vi cũ (không khoá).
	if !b.inventoryCheckFresh(now) {
		return "inventory_check_stale"
	}
	return ""
}

// hourlyChainYoulongBlocked là cổng của MẮT XÍCH GIỮA: chỉ hỏi "Du Long của
// ngày xong chưa", KHÔNG hỏi "đã check hành trang chưa".
//
// [FIX_HOURLY_CHAIN_SELF_LOCK 2026-09-06] Bản trước observeHourly gọi thẳng
// hourlyChainBlocked, nên lượt check hành trang bị chặn bởi CHÍNH ĐIỀU KIỆN mà
// nó sinh ra: mốc last_inventory_check_at chưa có -> inventoryCheckFresh false
// -> "inventory_check_stale" -> observeHourly return, KHÔNG ghi mốc -> mốc mãi
// mãi không có. Một vòng khoá tự nuôi, và nó đã đóng thật.
//
// Bằng chứng đo ngày 06/09/2026 trên DB thật: `state_hourly` có 300/300 dòng
// last_inventory_check_at = NULL trong khi 288/300 dòng có last_enhance_at, và
// log sinh 739 dòng LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED reason=inventory_check_stale.
// Hệ quả dây chuyền: tryStartForge trả taskDefer "hourly_chain_blocked:
// inventory_check_stale" cho mọi nhân vật đã đi Du Long xong, và vì phi phong
// được đổi SAU cường hóa nên mắt xích phi phong cũng không bao giờ tới lượt.
//
// Luật mục 16 KHÔNG bị nới: thứ tự Du Long -> check hành trang -> cường hóa vẫn
// nguyên vẹn, chỉ khác là mỗi mắt xích hỏi mắt xích ĐỨNG TRƯỚC nó thay vì hỏi
// cả chuỗi kể cả chính mình.
func (b *Bot) hourlyChainYoulongBlocked(now time.Time) string {
	if b == nil {
		return ""
	}
	// (1) Du Long của ngày server phải xong.
	day := compactDay(b.gameStateDay(now))
	// Controller có thể chưa được gán trong test hoặc profile tắt Du Long;
	// khi đó không có cổng Du Long để chặn chuỗi.
	if b.youlong != nil {
		if reason := b.youlong.HourlyChainPendingReason(day); reason != "" {
			// Van an toàn: chờ Du Long quá hạn trong ngày thì nhường chuỗi, log
			// đúng MỘT dòng mỗi ngày server để không lụt mà không mất tín hiệu.
			if strings.HasPrefix(reason, "youlong") {
				// [FIX_HOURLY_CHAIN_VAN_LATCH 2026-09-06] Van đã mở thì mở CẢ
				// NGÀY, không phải mở đúng một lần gọi.
				//
				// Bản trước xoá hourlyChainWaitSince rồi return "" — lượt hỏi kế
				// tiếp lại thấy waitSince rỗng, đặt lại = now và khoá thêm 8 giờ
				// nữa. Với một người gọi mỗi nhịp thì van gần như vô dụng; từ khi
				// partyEventEligible cũng hỏi chuỗi này (FIX_EVENT_ELIGIBLE_DAILY_INFO)
				// thì hai người gọi trong CÙNG một nhịp còn chia nhau một lần mở.
				// Dùng chính mốc đã ghi log làm chốt: ngày nào đã kêu timeout thì
				// ngày đó chuỗi mở, tới khi rollDay đổi `day`.
				if b.hourlyChainTimeoutLoggedFor == day && day != "" {
					return ""
				}
				if b.hourlyChainWaitSince.IsZero() {
					b.hourlyChainWaitSince = now
				} else if now.Sub(b.hourlyChainWaitSince) >= hourlyChainYoulongWaitTimeout {
					b.hourlyChainTimeoutLoggedFor = day
					b.log.Event("HOURLY_CHAIN_YOULONG_WAIT_TIMEOUT",
						"reason", reason, "day", day,
						"waited_hours", int(now.Sub(b.hourlyChainWaitSince).Hours()),
						"policy", "open_chain_after_timeout_expect_youlong_investigation")
					b.hourlyChainWaitSince = time.Time{}
					return ""
				}
			}
			return reason
		}
	}
	b.hourlyChainWaitSince = time.Time{}
	return ""
}

// inventoryCheckFresh báo lượt check hành trang gần nhất còn trong chu kỳ hiện
// hành (3 tiếng). Chưa từng check (mốc zero) là chưa fresh — cường hóa chờ.
// [FIX_INVENTORY_MARK_NEVER_SET 2026-09-08] inventoryCheckMarkExists chỉ hỏi
// "cột này đã từng được ghi chưa", tách khỏi câu hỏi "còn hạn không". Cổng sự
// kiện dùng vế đầu, chuỗi theo giờ dùng vế sau.
func (b *Bot) inventoryCheckMarkExists() bool {
	if b == nil {
		return false
	}
	store := gameStateStore()
	if store == nil || b.role == "" {
		// Không có DB thì không có mốc nào để chờ; giữ hành vi cũ là không mở
		// ngoại lệ, vì inventoryCheckFresh cũng đã trả true ở chế độ đó.
		return true
	}
	last := store.HourlyState(b.role).LastInventoryCheck
	return !last.IsZero() && !last.Before(time.Unix(0, 0).Add(48*time.Hour))
}

func (b *Bot) inventoryCheckFresh(now time.Time) bool {
	if b == nil {
		return false
	}
	store := gameStateStore()
	if store == nil || b.role == "" {
		// Không có DB: chuỗi state không tồn tại, không ai bị khoá (chất lượng
		// giảm như mọi cổng state khác — xem state_store.go).
		return true
	}
	last := store.HourlyState(b.role).LastInventoryCheck
	if last.IsZero() || last.Before(time.Unix(0, 0).Add(48*time.Hour)) {
		return false
	}
	return now.Sub(last) < hourlyMaintenanceInterval
}

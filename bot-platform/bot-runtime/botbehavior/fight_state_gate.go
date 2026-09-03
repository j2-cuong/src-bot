package botbehavior

import (
	"sync"
	"time"
)

// Cổng gửi gói TRẠNG THÁI CHIẾN ĐẤU (bot_selfdefense.lua) cho TOÀN TIẾN TRÌNH.
//
// VÌ SAO PHẢI CÓ: GameServer là tiến trình 32-bit và script lua chạy trên
// luồng chính của GS. Một cú đánh quét cả đội/cả bãi làm hàng chục bot bật
// phản kháng CÙNG MỘT VÀI TICK — nếu mỗi bot gửi một gói scriptcall ngay lập
// tức thì GS phải chạy script hàng loạt trong cùng khung hình, đúng kiểu dồn
// cụm gây sập mà chủ server đã phải viết hết các luồng spam NPC sang lua.
// Cổng này nhường nhau tối thiểu fightStateSendGap giữa hai gói trên TOÀN tiến
// trình (loginprobe chạy cả hạm đội trong một process, nên một mutex là đủ):
// 300 bot cùng bị đánh thì lần lượt bật trong ~1 phút, còn từng bot riêng thì
// chỉ chậm hơn vài trăm ms — PK flag (gói 166, KHÔNG qua lua) vẫn bật ngay.
//
// Nhường nhau chứ không xếp hàng: hàm trả false thì caller bỏ lượt và nhịp sau
// (500ms) thử lại; trạng thái nào cần gửi cũng đã được dedup ở nơi gọi, nên
// không sinh bão gói.
const fightStateSendGap = 200 * time.Millisecond

var fightStateSendGate struct {
	mu     sync.Mutex
	nextAt time.Time
}

func fightStateSendSlotAvailable(now time.Time) bool {
	fightStateSendGate.mu.Lock()
	defer fightStateSendGate.mu.Unlock()
	if now.Before(fightStateSendGate.nextAt) {
		return false
	}
	fightStateSendGate.nextAt = now.Add(fightStateSendGap)
	return true
}

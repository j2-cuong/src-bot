package main

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"
)

// Rút phiên có nhịp khi tắt fleet.
//
// Vì sao cần: lúc tiến trình thoát, mọi socket GS chết CÙNG MỘT LÚC. Mỗi lần
// một nhân vật rời map, KRegion::BroadCast duyệt toàn bộ danh sách người chơi
// trong region và phát gói cho từng người, nên 300 lượt logout trong một giây là
// một đợt bùng nổ O(n²) gói ngay bên trong ngân sách 55,6 ms của một khung hình.
//
// Đo trên phase14 (login_logout_*.log): 282 lượt logout dồn vào ĐÚNG một phút
// 22:30, tức 9,4 lượt/giây, và LostFps của phút đó là 58 mẫu — ngang với đỉnh
// lúc gọi bot lên. Người vận hành mô tả đúng hiện tượng này: "khi tắt bot cũng
// thấy các GS có lostFPS do số lượng bot logout quá nhiều".
//
// Cách chữa rẻ nhất là RẢI, không phải giảm số lượng: đóng socket theo lô nhỏ
// đều nhịp thì tổng số gói không đổi nhưng đỉnh tức thời thấp hơn nhiều lần.
const (
	// sessionDrainPerSecond là số phiên được đóng mỗi giây khi tắt fleet.
	//
	// 8/giây rải 300 bot trong khoảng 38 giây. Chọn cùng bậc với thông lượng cầu
	// nối ops (8 lệnh/3 giây trước đây) chứ không chọn số tròn: đây là nhịp mà
	// GameServer đã chứng minh chịu được mà không mất khung hình.
	sessionDrainPerSecond = 8
	// sessionDrainBudget là trần thời gian rút. Hết ngân sách thì đóng nốt phần
	// còn lại một lượt — tắt chậm còn tệ hơn một đợt gói dồn.
	sessionDrainBudget = 60 * time.Second
)

// liveSessionRegistry giữ socket GS của các phiên đang sống.
//
// Chỉ dùng cho việc rút khi tắt. Không có đường nào khác được đóng socket ở đây:
// vòng đời bình thường của một phiên vẫn do runGameServerTarget sở hữu.
type liveSessionRegistry struct {
	mu       sync.Mutex
	nextID   uint64
	sessions map[uint64]net.Conn
	draining bool
}

var runtimeLiveSessions = &liveSessionRegistry{sessions: make(map[uint64]net.Conn)}

// add ghi nhận một socket GS vừa mở. Trả về hàm gỡ đăng ký.
//
// Khi fleet ĐANG rút thì phiên mới bị đóng ngay: không có lý do gì để một lượt
// đăng nhập vừa kịp chen vào giữa lúc đang tắt.
func (registry *liveSessionRegistry) add(conn net.Conn) func() {
	if registry == nil || conn == nil {
		return func() {}
	}
	registry.mu.Lock()
	if registry.draining {
		registry.mu.Unlock()
		_ = conn.Close()
		return func() {}
	}
	registry.nextID++
	id := registry.nextID
	registry.sessions[id] = conn
	registry.mu.Unlock()
	return func() {
		registry.mu.Lock()
		delete(registry.sessions, id)
		registry.mu.Unlock()
	}
}

// snapshot trả về danh sách socket theo thứ tự đăng ký, cũ trước.
//
// Cũ trước chứ không ngẫu nhiên: phiên đăng nhập sớm nhất thường là tộc
// trưởng/bang chủ đã xong việc, còn phiên mới nhất có thể đang giữa một nghi
// thức. Rút theo đúng thứ tự vào là thứ tự dễ đoán nhất khi đọc log.
func (registry *liveSessionRegistry) snapshot() []net.Conn {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	ids := make([]uint64, 0, len(registry.sessions))
	for id := range registry.sessions {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(left, right int) bool { return ids[left] < ids[right] })
	conns := make([]net.Conn, 0, len(ids))
	for _, id := range ids {
		conns = append(conns, registry.sessions[id])
	}
	return conns
}

func (registry *liveSessionRegistry) beginDrain() {
	registry.mu.Lock()
	registry.draining = true
	registry.mu.Unlock()
}

// drainLiveSessions đóng mọi socket GS theo nhịp sessionDrainPerSecond.
//
// Trả về khi đã đóng hết hoặc hết ngân sách. Hàm này KHÔNG chờ các phiên tự dọn
// dẹp: đóng socket là đủ để GameServer đưa nhân vật ra khỏi map, còn phía bot
// thì vòng lặp phiên tự thoát khi đọc lỗi.
func drainLiveSessions(ctx context.Context) {
	registry := runtimeLiveSessions
	registry.beginDrain()
	conns := registry.snapshot()
	if len(conns) == 0 {
		return
	}
	deadline := time.Now().Add(sessionDrainBudget)
	fmt.Printf("BOT_SESSION_DRAIN_START sessions=%d rate_per_second=%d budget_seconds=%d\n",
		len(conns), sessionDrainPerSecond, int(sessionDrainBudget.Seconds()))

	closed := 0
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for closed < len(conns) {
		limit := closed + sessionDrainPerSecond
		if limit > len(conns) {
			limit = len(conns)
		}
		for ; closed < limit; closed++ {
			_ = conns[closed].Close()
		}
		if closed >= len(conns) {
			break
		}
		if time.Now().After(deadline) {
			for ; closed < len(conns); closed++ {
				_ = conns[closed].Close()
			}
			fmt.Printf("BOT_SESSION_DRAIN_BUDGET_EXPIRED closed=%d total=%d\n", closed, len(conns))
			break
		}
		select {
		case <-ctx.Done():
			for ; closed < len(conns); closed++ {
				_ = conns[closed].Close()
			}
		case <-ticker.C:
		}
	}
	fmt.Printf("BOT_SESSION_DRAIN_DONE closed=%d\n", closed)
}

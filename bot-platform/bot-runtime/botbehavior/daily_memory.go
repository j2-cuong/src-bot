package botbehavior

import (
	"strings"
	"sync"
)

// dailyRoleMemory nhớ tiến độ NGÀY của từng nhân vật trong cả tiến trình.
//
// Vì sao không để trên Bot: Bot dựng lại mỗi lần vào game. Một lần rớt mạng,
// một lần GameServer bàn giao, một lần watchdog dựng lại phiên — mỗi lần là một
// Bot mới với mọi trường về 0. Cái gì chỉ được làm MỘT LẦN MỖI NGÀY mà lại nhớ
// trên Bot thì thành "một lần mỗi phiên đăng nhập", tức mỗi giờ vài lần.
//
// Đây đúng là vết đã có ở progressionWaveMemory và ProcessMantleFleet, nên khoá
// cũng đặt giống hệt: theo TÊN NHÂN VẬT, không theo generation.
//
// Bản ghi chỉ sống trong tiến trình. Tiến trình khởi động lại thì mất — chấp
// nhận được, vì nó hiếm hơn rớt mạng nhiều bậc, và với những việc có dấu vết
// phía server (lệnh bài chúc phúc có TSK_USEDPRAYITEMFLAG, Du Long có bộ đếm
// 2106:14) thì bộ nhớ này chỉ là lớp che nhanh, còn nguồn xác thực vẫn ở server.
var dailyRoleMemory = struct {
	mu      sync.Mutex
	entries map[string]dailyRoleEntry
}{entries: make(map[string]dailyRoleEntry)}

type dailyRoleEntry struct {
	day   string
	value int32
}

func dailyRoleKey(role, key string) string {
	return strings.ToLower(strings.TrimSpace(role)) + "\x00" + key
}

// recallDailyRoleValue đọc giá trị đã ghi cho NGÀY đang hỏi. Sang ngày khác thì
// coi như chưa có gì, nên không cần dọn rác theo lịch.
func recallDailyRoleValue(role, key, day string) int32 {
	if strings.TrimSpace(role) == "" || key == "" || day == "" {
		return 0
	}
	dailyRoleMemory.mu.Lock()
	entry := dailyRoleMemory.entries[dailyRoleKey(role, key)]
	dailyRoleMemory.mu.Unlock()
	if entry.day != day {
		return 0
	}
	return entry.value
}

// addDailyRoleValue cộng dồn trong ngày và trả về tổng mới. Dùng cho bộ đếm
// tiến độ như số lượt Du Long đã ghi nhận hôm nay.
func addDailyRoleValue(role, key, day string, delta int32) int32 {
	if strings.TrimSpace(role) == "" || key == "" || day == "" {
		return 0
	}
	mapKey := dailyRoleKey(role, key)
	dailyRoleMemory.mu.Lock()
	defer dailyRoleMemory.mu.Unlock()
	entry := dailyRoleMemory.entries[mapKey]
	if entry.day != day {
		entry = dailyRoleEntry{day: day}
	}
	entry.value += delta
	dailyRoleMemory.entries[mapKey] = entry
	return entry.value
}

// markDailyRoleDone đặt cờ "việc này đã làm hôm nay". Chỉ tiến, không lùi.
func markDailyRoleDone(role, key, day string) {
	if recallDailyRoleValue(role, key, day) == 0 {
		addDailyRoleValue(role, key, day, 1)
	}
}

func dailyRoleDone(role, key, day string) bool {
	return recallDailyRoleValue(role, key, day) > 0
}

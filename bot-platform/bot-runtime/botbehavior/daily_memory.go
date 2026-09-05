package botbehavior

import (
	"strings"
	"sync"
	"time"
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
	grants  map[string]dailyGrantEntry
}{
	entries: make(map[string]dailyRoleEntry),
	grants:  make(map[string]dailyGrantEntry),
}

type dailyRoleEntry struct {
	day   string
	value int32
}

// dailyGrantEntry fences a queue request across reconnects in the same bot
// process. GameServer accepts one grant row for five minutes, so losing this
// identity would allow a second row to overlap the first one.
type dailyGrantEntry struct {
	day       string
	requestID string
	issuedAt  time.Time
	before    int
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
//
// Mỗi lần thay đổi đều được mirror sang DB state (wsjx_botstate) qua
// gameStatePersistDailyValue — bộ nhớ trong là lớp che nhanh, DB là nơi lưu
// lâu dài để restart tiến trình không làm lại việc đã làm trong ngày.
func addDailyRoleValue(role, key, day string, delta int32) int32 {
	if strings.TrimSpace(role) == "" || key == "" || day == "" {
		return 0
	}
	value := addDailyRoleValueNoPersist(role, key, day, delta)
	if delta > 0 {
		gameStatePersistDailyValue(role, key, day, value)
	}
	return value
}

// addDailyRoleValueNoPersist là phần nhân của addDailyRoleValue KHÔNG ghi DB.
// Duy nhất gameStateHydrateDaily được phép gọi hàm này (nạp từ DB về RAM,
// chiều ngược lại thì không được ghi đè DB).
func addDailyRoleValueNoPersist(role, key, day string, delta int32) int32 {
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

// reconcileDailyRoleCounter folds a monotonic server counter into one daily
// total. The first observation establishes a baseline; initialDelta is used
// only when that first observation is itself a mutation receipt. Older,
// out-of-order observations never move the watermark backwards.
func reconcileDailyRoleCounter(role, totalKey, watermarkKey, day string,
	observed, initialDelta int32) (total, delta int32) {

	if strings.TrimSpace(role) == "" || totalKey == "" || watermarkKey == "" ||
		day == "" || observed < 0 {
		return 0, 0
	}
	if initialDelta < 0 {
		initialDelta = 0
	}
	if initialDelta > observed {
		initialDelta = observed
	}

	totalMapKey := dailyRoleKey(role, totalKey)
	watermarkMapKey := dailyRoleKey(role, watermarkKey)
	dailyRoleMemory.mu.Lock()
	defer dailyRoleMemory.mu.Unlock()

	totalEntry := dailyRoleMemory.entries[totalMapKey]
	if totalEntry.day != day {
		totalEntry = dailyRoleEntry{day: day}
	}
	watermark := dailyRoleMemory.entries[watermarkMapKey]
	if watermark.day != day {
		watermark = dailyRoleEntry{day: day, value: observed}
		delta = initialDelta
	} else if observed > watermark.value {
		delta = observed - watermark.value
		watermark.value = observed
	}
	if delta > 0 {
		totalEntry.value += delta
	}
	dailyRoleMemory.entries[totalMapKey] = totalEntry
	dailyRoleMemory.entries[watermarkMapKey] = watermark
	if delta > 0 {
		gameStatePersistDailyValue(role, totalKey, day, totalEntry.value)
	}
	return totalEntry.value, delta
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

func recallDailyGrant(role, key, day string) (dailyGrantEntry, bool) {
	if strings.TrimSpace(role) == "" || key == "" || day == "" {
		return dailyGrantEntry{}, false
	}
	dailyRoleMemory.mu.Lock()
	entry, found := dailyRoleMemory.grants[dailyRoleKey(role, key)]
	dailyRoleMemory.mu.Unlock()
	if !found || entry.day != day || entry.requestID == "" || entry.issuedAt.IsZero() {
		return dailyGrantEntry{}, false
	}
	return entry, true
}

func rememberDailyGrant(role, key, day, requestID string, issuedAt time.Time, before int) {
	if strings.TrimSpace(role) == "" || key == "" || day == "" || requestID == "" ||
		issuedAt.IsZero() {
		return
	}
	dailyRoleMemory.mu.Lock()
	dailyRoleMemory.grants[dailyRoleKey(role, key)] = dailyGrantEntry{
		day: day, requestID: requestID, issuedAt: issuedAt, before: before,
	}
	dailyRoleMemory.mu.Unlock()
}

func clearDailyGrant(role, key, day, requestID string) {
	if strings.TrimSpace(role) == "" || key == "" || day == "" {
		return
	}
	mapKey := dailyRoleKey(role, key)
	dailyRoleMemory.mu.Lock()
	entry, found := dailyRoleMemory.grants[mapKey]
	if found && entry.day == day && (requestID == "" || entry.requestID == requestID) {
		delete(dailyRoleMemory.grants, mapKey)
	}
	dailyRoleMemory.mu.Unlock()
}

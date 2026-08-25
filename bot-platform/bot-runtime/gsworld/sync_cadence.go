package gsworld

import (
	"sort"
	"time"
)

// Nhịp làm mới của server, và vì sao bot phải ĐO nó thay vì đoán.
//
// GameServer không đẩy trạng thái npc theo sự kiện. KRegion::Activate
// (kregion.cpp) duyệt danh sách npc của region mỗi khung hình nhưng chỉ gọi
// NormalSync cho ĐÚNG MỘT con — con có `(nCounter << 1) == m_nNpcSyncCounter` —
// rồi tăng bộ đếm và cuộn vòng ở `NodeCount * 2`. Với GAME_FPS = 18 thì mỗi
// npc trong region, KỂ CẢ CHÍNH BOT, chỉ được làm mới vị trí / byDoing / máu
// mỗi `NodeCount / 9` giây: 18 con là 2 giây, 90 con là 10 giây.
//
// Bãi luyện công có vài chục con quái trong một region, nên chính sách tươi mới
// 2 giây của gscombat gạch gần hết ứng viên và loại luôn cả ảnh chụp vị trí của
// bản thân bot — SelectTarget trả về "không có mục tiêu" trong khi quái đứng
// ngay cạnh. Đó là triệu chứng "chạy tới toạ độ rồi đứng im" và "chục giây sau
// mới đánh".
//
// Đo thay vì đoán vì mẫu số `NodeCount` là của server và đổi theo từng bãi, còn
// GAME_FPS thực tế thì tụt khi máy chủ quá tải. Khoảng cách giữa hai lần cùng
// một npc được đồng bộ chính là con số cần biết, và bot nhìn thấy nó trực tiếp.
const (
	// syncCadenceSamples là số mẫu giữ lại. Đủ để phủ vài vòng round-robin mà
	// vẫn bám kịp khi bot đổi sang region đông hơn.
	syncCadenceSamples = 48
	// syncCadenceSampleCeiling loại những mẫu không phải nhịp round-robin: npc
	// vừa vào tầm nhìn, hoặc bot vừa treo một nhịp dài vì kẹt khung hình.
	syncCadenceSampleCeiling = 30 * time.Second
	// syncCadenceFloor là sàn: dưới mốc này thì không phải nhịp mà là nhiễu.
	syncCadenceFloor = 250 * time.Millisecond
)

// noteSyncCadenceLocked ghi một khoảng cách giữa hai lần đồng bộ của CÙNG một
// npc. Gọi từ mọi nhánh 78/79/80 trước khi ghi đè mốc thời gian cũ.
func (w *World) noteSyncCadenceLocked(previous, observedAt time.Time) {
	if previous.IsZero() || observedAt.IsZero() || !observedAt.After(previous) {
		return
	}
	interval := observedAt.Sub(previous)
	if interval < syncCadenceFloor || interval > syncCadenceSampleCeiling {
		return
	}
	w.syncCadenceRing[w.syncCadenceIndex] = interval
	w.syncCadenceIndex = (w.syncCadenceIndex + 1) % syncCadenceSamples
	if w.syncCadenceIndex == 0 {
		w.syncCadenceFilled = true
	}
	w.syncCadenceVersion++
}

// SyncCadence trả về nhịp làm mới quan sát được, lấy bách phân vị 90 của các
// mẫu gần đây.
//
// Dùng bách phân vị chứ không dùng trung bình: cái cần biết là "chờ bao lâu thì
// gần như chắc chắn đã có gói mới", tức là đuôi trên của phân phối. Dùng giá
// trị lớn nhất thì một lần lag khung hình đơn lẻ sẽ kéo cả chính sách đi.
//
// Trả về 0 khi chưa đủ mẫu; bên gọi phải tự có mặc định.
func (w *World) SyncCadence() time.Duration {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.syncCadenceVersion == w.syncCadenceCachedVersion {
		return w.syncCadenceCached
	}
	count := int(w.syncCadenceIndex)
	if w.syncCadenceFilled {
		count = syncCadenceSamples
	}
	// Dưới một phần tư vòng mẫu thì con số chưa nói lên nhịp nào cả.
	if count < syncCadenceSamples/4 {
		return 0
	}
	scratch := w.syncCadenceScratch[:0]
	scratch = append(scratch, w.syncCadenceRing[:count]...)
	sort.Slice(scratch, func(left, right int) bool { return scratch[left] < scratch[right] })
	index := (count * 9) / 10
	if index >= count {
		index = count - 1
	}
	w.syncCadenceScratch = scratch
	w.syncCadenceCached = scratch[index]
	w.syncCadenceCachedVersion = w.syncCadenceVersion
	return w.syncCadenceCached
}

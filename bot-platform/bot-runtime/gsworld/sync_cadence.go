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
	// syncCadenceMinEntities là số npc TỐI THIỂU phải có mẫu riêng trước khi con
	// số đo được coi là nói lên nhịp của region. Dưới mốc này thì trả 0 và bên
	// gọi dùng mặc định của nó.
	syncCadenceMinEntities = 12
	// syncCadenceRecomputeEvery giới hạn số lần xếp lại bảng: cứ mỗi ngần này
	// mẫu mới thì tính lại một lần. Đây là bộ nhớ đệm, không phải cổng — nó chỉ
	// quyết định con số cũ đi bao nhiêu, không quyết định hành vi nào cả.
	syncCadenceRecomputeEvery = 16
	// syncCadenceSampleCeiling loại những mẫu không phải nhịp round-robin: npc
	// vừa vào tầm nhìn, hoặc bot vừa treo một nhịp dài vì kẹt khung hình.
	syncCadenceSampleCeiling = 30 * time.Second
	// syncCadenceFloor là sàn: dưới mốc này thì không phải nhịp mà là nhiễu.
	syncCadenceFloor = 250 * time.Millisecond
)

// noteSyncCadenceLocked ghi khoảng cách giữa hai lần đồng bộ của CHÍNH thực thể
// này. Gọi từ mọi nhánh 78/79/80 TRƯỚC khi ghi đè mốc thời gian cũ.
//
// Mỗi npc giữ đúng MỘT ô. Đó là điểm khác cốt lõi so với bản trước — xem
// SyncCadence.
func (w *World) noteSyncCadenceLocked(entity *Entity, observedAt time.Time) {
	if entity == nil {
		return
	}
	previous := entity.PositionObservedAt
	if previous.IsZero() || observedAt.IsZero() || !observedAt.After(previous) {
		return
	}
	interval := observedAt.Sub(previous)
	if interval < syncCadenceFloor || interval > syncCadenceSampleCeiling {
		return
	}
	entity.SyncInterval = interval
	w.syncCadenceVersion++
}

// SyncCadence trả về nhịp làm mới quan sát được: bách phân vị 90 của các npc
// ĐANG THẤY, mỗi npc góp đúng một mẫu.
//
// Vì sao phải là "mỗi npc một mẫu" chứ không phải "48 mẫu gần nhất":
//
// Câu hỏi cần trả lời là "một con quái bất kỳ trong region bao lâu mới được làm
// mới một lần". Nhưng một vòng mẫu chung nhận mẫu theo TẦN SUẤT: con nào được
// đồng bộ dày thì đẩy vào vòng nhiều mẫu hơn hẳn. Đội hình sáu người bám nhau,
// vài con quái đang giao tranh, mỗi con nộp hơn một mẫu mỗi giây; một con quái
// đứng yên ở rìa bãi nộp một mẫu mỗi mười mấy giây. Bách phân vị 90 của vòng
// mẫu đó vì thế mô tả nhóm ồn ào nhất, không mô tả region.
//
// Đo trên log 27/08/2026: PK_IDLE_NO_TARGET trên map 110 ghi
// world_entities=115..132 mà sync_window chỉ 2,3–2,8 giây, tức nhịp đo được
// chưa tới 0,9 giây. Nhịp THẬT của một region ngần ấy npc là NodeCount/9 giây
// (KRegion::Activate mỗi khung hình đồng bộ đúng một npc, bộ đếm cuộn ở
// NodeCount*2, GAME_FPS = 18) — khoảng 13–15 giây. Kết quả là
// scan_examined=20 scan_eligible=0 với reject_stale_position 15–21: bãi đầy
// quái, bot gạch sạch vì "quá hạn" theo một cái hạn đo sai gấp năm lần.
//
// Bách phân vị chứ không phải giá trị lớn nhất: một npc vừa vào tầm nhìn hoặc
// một nhịp khung hình bị mất không được kéo cả chính sách đi.
func (w *World) SyncCadence() time.Duration {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.syncCadenceCachedVersion != 0 &&
		w.syncCadenceVersion-w.syncCadenceCachedVersion < syncCadenceRecomputeEvery {
		return w.syncCadenceCached
	}
	scratch := w.syncCadenceScratch[:0]
	for _, entity := range w.entities {
		if entity.SyncInterval <= 0 || entity.Generation != w.combatGeneration {
			continue
		}
		scratch = append(scratch, entity.SyncInterval)
	}
	w.syncCadenceScratch = scratch
	count := len(scratch)
	if count < syncCadenceMinEntities {
		// Chưa đủ npc có mẫu riêng: không kết luận gì, và cũng KHÔNG ghim con số
		// cũ lại — nhịp sẽ được tính lại ngay khi có đủ mẫu.
		return 0
	}
	sort.Slice(scratch, func(left, right int) bool { return scratch[left] < scratch[right] })
	index := (count * 9) / 10
	if index >= count {
		index = count - 1
	}
	w.syncCadenceCached = scratch[index]
	w.syncCadenceCachedVersion = w.syncCadenceVersion
	if w.syncCadenceCachedVersion == 0 {
		// Phiên bản 0 là mã "chưa từng tính"; đừng để bộ đếm cuộn về đó.
		w.syncCadenceCachedVersion = 1
	}
	return w.syncCadenceCached
}

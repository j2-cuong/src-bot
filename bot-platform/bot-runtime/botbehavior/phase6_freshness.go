package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
)

// Chính sách tươi mới của việc chọn mục tiêu phải bám theo nhịp thật của
// GameServer, không phải một hằng số đoán trước.
//
// GameServer đồng bộ npc theo vòng round-robin: KRegion::Activate duyệt danh
// sách npc của region mỗi khung hình nhưng chỉ gọi KNpc::NormalSync cho ĐÚNG
// MỘT con, rồi cuộn bộ đếm ở `NodeCount * 2`. GAME_FPS = 18, nên một npc —
// KỂ CẢ CHÍNH BOT — chỉ được làm mới vị trí, byDoing, wDx/wDy và máu mỗi
// `NodeCount / 9` giây. Region bãi luyện có vài chục con quái, tức nhịp thật
// nằm quanh 5–10 giây.
//
// gscombat.DefaultTargetFreshnessPolicy đặt PositionMaxAge và LifeMaxAge ở 2
// giây, tức chặt hơn nhịp của server nhiều lần. Hậu quả đo được trên bãi:
// validTargetCandidate gạch gần hết ứng viên vì "quá hạn", và validSelectionInput
// gạch luôn cả ảnh chụp vị trí của bản thân bot — SelectTarget trả về không có
// mục tiêu trong khi quái đứng ngay cạnh. Đó chính là "chạy tới toạ độ rồi đứng
// im" và "đứng nhìn mục tiêu chục giây sau mới đánh".
//
// Nới bằng con số ĐO ĐƯỢC chứ không bằng một hằng số lớn hơn: nhịp phụ thuộc
// số npc trong region (đổi theo từng bãi) và FPS thực tế (tụt khi máy chủ quá
// tải). gsworld.World.SyncCadence đo trực tiếp khoảng cách giữa hai lần cùng
// một npc được đồng bộ.
const (
	// phase6AssumedSyncCadence dùng khi chưa gom đủ mẫu. Tương ứng một region
	// khoảng 54 npc ở 18 khung hình/giây.
	phase6AssumedSyncCadence = 6 * time.Second
	// phase6SyncWindowMargin bù cho trễ đường truyền và một nhịp khung hình bị
	// mất, để một gói tới muộn không làm hỏng cả vòng chọn mục tiêu.
	phase6SyncWindowMargin = time.Second
	// phase6SyncWindowCeiling là trần. Quá mốc này thì quan sát cũ tới mức
	// không còn là bằng chứng nữa, và đứng im còn hơn đánh vào chỗ trống.
	phase6SyncWindowCeiling = 30 * time.Second
)

// phase6SyncWindow là "chờ bao lâu thì gần như chắc chắn đã có gói mới".
//
// Hai lần nhịp: một vòng round-robin để tới lượt npc đó, cộng một vòng nữa cho
// trường hợp lượt vừa rồi rơi vào lúc bot đang xử lý gói khác.
func (b *Bot) phase6SyncWindow() time.Duration {
	cadence := time.Duration(0)
	if b != nil && b.world != nil {
		cadence = b.world.SyncCadence()
	}
	if cadence <= 0 {
		cadence = phase6AssumedSyncCadence
	}
	window := 2*cadence + phase6SyncWindowMargin
	if window > phase6SyncWindowCeiling {
		window = phase6SyncWindowCeiling
	}
	return window
}

// phase6TargetFreshness dựng chính sách tươi mới theo nhịp đo được.
//
// Chỉ NỚI, không bao giờ siết: mặc định của gscombat vẫn là sàn, nên một region
// vắng npc (nhịp nhanh) giữ nguyên chính sách chặt như cũ.
func (b *Bot) phase6TargetFreshness() gscombat.TargetFreshnessPolicy {
	policy := gscombat.DefaultTargetFreshnessPolicy()
	window := b.phase6SyncWindow()
	// Mục tiêu đã khoá được thêm một vòng nhịp: đổi mục tiêu giữa chừng tốn hơn
	// nhiều so với việc bắn thêm một đòn vào ứng viên vừa mất dấu.
	locked := window + window/2
	if locked > phase6SyncWindowCeiling {
		locked = phase6SyncWindowCeiling
	}
	policy.PositionMaxAge = maxDuration(policy.PositionMaxAge, window)
	policy.LeaderPositionMaxAge = maxDuration(policy.LeaderPositionMaxAge, window)
	policy.LifeMaxAge = maxDuration(policy.LifeMaxAge, window)
	policy.LockedPositionMaxAge = maxDuration(policy.LockedPositionMaxAge, locked)
	policy.LockedLifeMaxAge = maxDuration(policy.LockedLifeMaxAge, locked)
	policy.CampMaxAge = maxDuration(policy.CampMaxAge, locked)
	// Dead/Protected/Attackable đi cùng nhịp máu. Bắn nhầm vào xác thì server
	// trả NOTARGET và phase6BanTarget loại nó 30 giây — sai lầm này tự sửa
	// được, còn đứng im thì không.
	policy.StatusMaxAge = maxDuration(policy.StatusMaxAge, locked)
	return policy
}

func maxDuration(left, right time.Duration) time.Duration {
	if left > right {
		return left
	}
	return right
}

// phase6SelfAtRest cho biết nhân vật ĐANG ĐỨNG IM.
//
// Không thể chỉ đọc ảnh chụp: byDoing và wDx/wDy của chính bot cũng đi theo
// vòng round-robin ở trên, nên sau khi chạy tới nơi thì ảnh chụp còn báo
// "do_run, wDx≠0" thêm vài giây nữa. phase6RotationPlan trả
// "self_not_stably_stationary" suốt quãng đó và không đòn nào được bắn — đúng
// triệu chứng đã thấy trên bãi luyện. Sau mỗi đòn cũng vậy: ảnh chụp đọng lại ở
// do_attack nên đòn kế tiếp bị hoãn cả một vòng nhịp.
//
// Client thật dự đoán y hệt: nó biết mình vừa dừng chân nên chuyển sang tư thế
// đứng ngay, không chờ gói đồng bộ kế tiếp. Bot có đúng cùng thông tin đó —
// Mover biết hành trình đã kết thúc và FSM thi triển biết không còn đòn nào
// đang chờ biên nhận.
//
// Server KHÔNG đòi nhân vật phải đứng yên mới cho thi triển: bảng
// KE_FIGHTSKILL_USEFAILED không có mã nào cho tư thế, và KNpcSkill::CanCastOutSkill
// chỉ xét mục tiêu, vũ khí, nội lực, hồi chiêu và trạng thái ngựa. Chốt "đứng
// yên" ở đây là quy ước của bot để không cắt ngang một hành trình đang chạy,
// nên đo bằng hiểu biết cục bộ mới đúng.
func (b *Bot) phase6SelfAtRest(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil {
		return false
	}
	if snapshot.Character.MovingKnown && !snapshot.Character.Moving &&
		snapshot.Character.DoingKnown && phase6DoingAtRest(snapshot.Character.Doing) {
		return true
	}
	// Dự đoán cục bộ chỉ dùng khi bot còn giữ được ảnh chụp của chính mình.
	if !snapshot.Character.PositionKnown || !snapshot.Character.LifeStateKnown ||
		snapshot.Character.LifeState != CharacterLifeAlive || b.lifecycleBlocked {
		return false
	}
	if b.mover == nil || b.mover.Busy() {
		return false
	}
	// Còn đòn đang chờ biên nhận thì nhân vật thật sự đang trong một động tác.
	return !b.phase6CombatAttemptPending()
}

package botbehavior

import (
	"time"
)

// Luồng quét đối thủ — luật vận hành: "Tấn công 5 lần mà đối thủ không mất máu
// lập tức chuyển qua đối thủ khác".
//
// witness ghi lại máu của mục tiêu LÚC ĐÒN ĐẦU TIÊN rời nòng. Mỗi đòn gửi đi
// tiếp theo, so máu hiện tại (bảng thế giới, đồng bộ vitals của server) với
// mốc đầu: chưa nhích một điểm nào sau đủ 5 đòn thì mục tiêu bị COI LÀ KHÔNG
// HIỆU LỰC — cấm 15 giây qua phase6Banned để bộ chọn chuyển mục tiêu khác ngay
// ở nhịp kế tiếp, không delay chờ hết hồi chiêu.
//
// Vì sao đo ở biên gửi đòn: đó là điểm duy nhất chắc chắn "một đòn vừa bay đi"
// (xem stepPhase6Cast), và vitals của server là bằng chứng duy nhất về sát
// thương — bot không tự đoán từ packet cast.
const (
	phase6NoEffectCastLimit   = 5
	phase6NoEffectBanDuration = 15 * time.Second
	phase6NoEffectPruneAfter  = 60 * time.Second
)

type phase6NoEffectWitness struct {
	firstLife uint32
	hasLife   bool
	casts     int
	firstAt   time.Time
	lastAt    time.Time
}

// notePhase6CastEffect ghi nhận một đòn vừa được GỬI vào npcID và đánh giá
// hiệu lực. Gọi đúng một lần cho mỗi đòn đã MarkSent.
func (b *Bot) notePhase6CastEffect(npcID uint32, now time.Time) {
	if b == nil || npcID == 0 {
		return
	}
	if b.phase6NoEffect == nil {
		b.phase6NoEffect = make(map[uint32]*phase6NoEffectWitness)
	}
	b.prunePhase6NoEffect(now)
	entity, known := b.world.Entity(npcID)
	if !known || entity.Dead {
		delete(b.phase6NoEffect, npcID)
		return
	}
	witness, ok := b.phase6NoEffect[npcID]
	if !ok || now.Sub(witness.firstAt) > phase6NoEffectPruneAfter {
		witness = &phase6NoEffectWitness{firstAt: now}
		b.phase6NoEffect[npcID] = witness
	}
	witness.casts++
	witness.lastAt = now

	// Máu ĐÃ NHÍCH so với mốc đầu → đòn có hiệu lực, sổ sạch.
	if witness.hasLife && entity.HasVitals && entity.CurrentLife != witness.firstLife {
		delete(b.phase6NoEffect, npcID)
		return
	}
	if !witness.hasLife && entity.HasVitals {
		witness.firstLife = entity.CurrentLife
		witness.hasLife = true
		return
	}
	if witness.casts < phase6NoEffectCastLimit {
		return
	}
	// Đủ 5 đòn mà máu không đổi: mục tiêu không ăn đòn (kháng, bất tử tạm
	// thời, giáy...) — cấm ngắn hạn để bộ chọn nhảy sang mục tiêu khác.
	if !entity.HasVitals {
		// Không có bằng chứng máu thì không kết án: chỉ sổ lại đếm để chờ vitals.
		return
	}
	// [FIX_NO_EFFECT_NIL_MAP 2026-09-08] Lượt không mất máu có thể tới trước
	// lỗi NOTARGET đầu tiên; sổ loại mục tiêu chưa chắc đã được khởi tạo.
	if b.phase6Banned == nil {
		b.phase6Banned = make(map[uint32]time.Time)
	}
	b.phase6Banned[npcID] = now.Add(phase6NoEffectBanDuration)
	b.flowLogScanWitness(npcID, witness.casts, now)
	delete(b.phase6NoEffect, npcID)
}

// prunePhase6NoEffect dọn witness của mục tiêu đã bỏ lâu không bắn.
func (b *Bot) prunePhase6NoEffect(now time.Time) {
	if len(b.phase6NoEffect) == 0 {
		return
	}
	for npcID, witness := range b.phase6NoEffect {
		if now.Sub(witness.lastAt) > phase6NoEffectPruneAfter {
			delete(b.phase6NoEffect, npcID)
		}
	}
}

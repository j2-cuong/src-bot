package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// Vết PK theo TỪNG MỤC TIÊU — một dòng trả lời trọn vẹn "thấy lúc nào, đánh
// lúc nào, chết lúc nào".
//
// [PK_TRACE_FULL 2026-09-07] Vì sao cần thêm dù đã có WORLD_ENEMY_SCAN /
// FLOW_SCAN_ENGAGE / COMBAT_CAST_SENT / COMBAT_CAST_TERMINAL: bốn dòng đó nằm
// rải rác và KHÔNG dòng nào biết mục tiêu chết lúc nào. Muốn trả lời câu vận
// hành hỏi ("npc hiện ra ngay chân mà bao lâu mới ra đòn, và bao lâu mới hạ
// xong") thì phải nối tay bốn dòng đó lại theo char_id + npc, tức phải viết
// script mỗi lần điều tra. Ba phiên gần nhất đều tốn đúng bước đó.
//
// Vết này gom một mục tiêu thành MỘT dòng PK_TARGET_TRACE lúc kết thúc, nên nó
// không nhân với 300 bot mỗi nhịp: một dòng cho mỗi lần giao chiến, chứ không
// phải một dòng cho mỗi nhịp Tick.
type pkTargetTrace struct {
	npcID      uint32
	kind       string
	mapID      int32
	firstSeen  time.Time // FirstObservedAt của thực thể — lúc npc lọt vào radar
	engagedAt  time.Time // lúc bộ chọn chốt mục tiêu này
	firstCast  time.Time
	lastCast   time.Time
	casts      int
	receipts   int
	timeouts   int
	aborts     int
	failures   int
	skills     map[uint32]int
	lifeAtOpen uint16
	lifeLast   uint16
}

// pkTraceOpen mở vết cho một mục tiêu MỚI. Gọi từ đúng chỗ đã log
// FLOW_SCAN_ENGAGE, nên "mục tiêu mới" ở đây cùng nghĩa với ở đó.
func (b *Bot) pkTraceOpen(snapshot ServerSnapshot, target gsworld.Entity, now time.Time) {
	if b == nil || target.ID == 0 {
		return
	}
	if b.pkTrace != nil && b.pkTrace.npcID == target.ID {
		return
	}
	b.pkTraceClose("target_switched", now)
	kind := "npc"
	if target.Kind == 1 {
		kind = "player"
	}
	b.pkTrace = &pkTargetTrace{
		npcID:      target.ID,
		kind:       kind,
		mapID:      snapshot.Character.MapID,
		firstSeen:  target.FirstObservedAt,
		engagedAt:  now,
		skills:     make(map[uint32]int, 4),
		lifeAtOpen: target.LifePermille,
		lifeLast:   target.LifePermille,
	}
}

// pkTraceNoteCast đếm một đòn ĐÃ RỜI NÒNG vào mục tiêu đang theo dõi.
func (b *Bot) pkTraceNoteCast(npcID uint32, skillID uint32, sentAt time.Time) {
	if b == nil || b.pkTrace == nil || b.pkTrace.npcID != npcID {
		return
	}
	trace := b.pkTrace
	if trace.firstCast.IsZero() {
		trace.firstCast = sentAt
	}
	trace.lastCast = sentAt
	trace.casts++
	if trace.skills == nil {
		trace.skills = make(map[uint32]int, 4)
	}
	trace.skills[skillID]++
}

// pkTraceNoteTerminal ghi kết cục của một đòn để dòng tổng kết nói được "đánh
// bao nhiêu đòn thì bao nhiêu đòn thật sự vào".
func (b *Bot) pkTraceNoteTerminal(npcID uint32, kind string) {
	if b == nil || b.pkTrace == nil || b.pkTrace.npcID != npcID {
		return
	}
	switch kind {
	case "RECEIPT":
		b.pkTrace.receipts++
	case "TIMEOUT":
		b.pkTrace.timeouts++
	case "ABORTED":
		b.pkTrace.aborts++
	case "FAILURE":
		b.pkTrace.failures++
	}
}

// pkTraceObserve theo dõi mục tiêu đang mở và tự đóng vết khi nó chết hoặc rời
// bảng thế giới. Chỉ chạm world khi có vết đang mở nên đường nóng không đổi.
func (b *Bot) pkTraceObserve(now time.Time) {
	if b == nil || b.pkTrace == nil || b.world == nil {
		return
	}
	entity, known := b.world.Entity(b.pkTrace.npcID)
	if !known {
		b.pkTraceClose("left_world", now)
		return
	}
	if entity.HasVitals {
		b.pkTrace.lifeLast = entity.LifePermille
	}
	if phase6AuthoritativeEntityDead(entity) {
		b.pkTraceClose("killed", now)
	}
}

// pkTraceClose ghi dòng tổng kết và đóng vết. reason rỗng thì không ghi gì.
func (b *Bot) pkTraceClose(reason string, now time.Time) {
	if b == nil || b.pkTrace == nil {
		return
	}
	trace := b.pkTrace
	b.pkTrace = nil
	// Mục tiêu chốt xong rồi bỏ ngay mà chưa đánh đòn nào thì không có gì để
	// điều tra — bỏ để không nhấn chìm những lần giao chiến thật.
	if trace.casts == 0 && reason != "killed" {
		return
	}
	seenToEngage := int64(-1)
	if !trace.firstSeen.IsZero() {
		seenToEngage = trace.engagedAt.Sub(trace.firstSeen).Milliseconds()
	}
	engageToFirstCast := int64(-1)
	if !trace.firstCast.IsZero() {
		engageToFirstCast = trace.firstCast.Sub(trace.engagedAt).Milliseconds()
	}
	seenToFirstCast := int64(-1)
	if !trace.firstSeen.IsZero() && !trace.firstCast.IsZero() {
		seenToFirstCast = trace.firstCast.Sub(trace.firstSeen).Milliseconds()
	}
	firstCastToEnd := int64(-1)
	if !trace.firstCast.IsZero() {
		firstCastToEnd = now.Sub(trace.firstCast).Milliseconds()
	}
	b.log.Event("PK_TARGET_TRACE",
		"role", b.role,
		"target_npc_id", trace.npcID, "target_kind", trace.kind, "map_id", trace.mapID,
		// Bốn mốc thời gian tuyệt đối: đọc được thẳng, không phải trừ tay.
		"npc_first_seen_at", pkTraceStamp(trace.firstSeen),
		"engaged_at", pkTraceStamp(trace.engagedAt),
		"first_cast_at", pkTraceStamp(trace.firstCast),
		"ended_at", pkTraceStamp(now),
		// Ba quãng của đúng câu hỏi vận hành đang hỏi.
		"seen_to_engage_ms", seenToEngage,
		"engage_to_first_cast_ms", engageToFirstCast,
		"seen_to_first_cast_ms", seenToFirstCast,
		"first_cast_to_end_ms", firstCastToEnd,
		"casts", trace.casts, "receipts", trace.receipts,
		"timeouts", trace.timeouts, "aborts", trace.aborts, "failures", trace.failures,
		"skills", pkTraceSkillDigest(trace.skills),
		"life_permille_open", trace.lifeAtOpen, "life_permille_end", trace.lifeLast,
		// [FIX_CAST_MANA_GATE 2026-09-07] Nội lực lúc KẾT THÚC giao chiến: cạn
		// nội lực là một trong hai lý do làm server nuốt gói mà không báo gì.
		"self_mana_end", phase6SelfMana(b.world),
		"self_mana_max", phase6SelfManaMax(b.world),
		"end_reason", reason, "outbound", false)
}

func pkTraceStamp(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format("15:04:05.000")
}

// pkTraceSkillDigest dựng "198x3,199x2,194x5" — thấy ngay vòng chiêu có chạy
// đúng thứ tự trộn chiêu hay không mà không phải lọc lại COMBAT_CAST_SENT.
func pkTraceSkillDigest(skills map[uint32]int) string {
	if len(skills) == 0 {
		return ""
	}
	ordered := make([]uint32, 0, len(skills))
	for skillID := range skills {
		ordered = append(ordered, skillID)
	}
	for index := 1; index < len(ordered); index++ {
		for cursor := index; cursor > 0 && ordered[cursor] < ordered[cursor-1]; cursor-- {
			ordered[cursor], ordered[cursor-1] = ordered[cursor-1], ordered[cursor]
		}
	}
	digest := make([]byte, 0, len(ordered)*8)
	for index, skillID := range ordered {
		if index > 0 {
			digest = append(digest, ',')
		}
		digest = appendUint(digest, uint64(skillID))
		digest = append(digest, 'x')
		digest = appendUint(digest, uint64(skills[skillID]))
	}
	return string(digest)
}

func appendUint(target []byte, value uint64) []byte {
	if value == 0 {
		return append(target, '0')
	}
	var scratch [20]byte
	position := len(scratch)
	for value > 0 {
		position--
		scratch[position] = byte('0' + value%10)
		value /= 10
	}
	return append(target, scratch[position:]...)
}

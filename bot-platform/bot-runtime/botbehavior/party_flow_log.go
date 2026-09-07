package botbehavior

import (
	"time"
)

// ==================================================================================
// PARTY FLOW LOG — logger dùng chung cho MỌI action của luồng, tự gắn bối cảnh
// theo TỪNG PT: party (số PT), leader trực tiếp, role, activity, occurrence.
//
// Mục tiêu của vận hành: đọc log là debug được "trong sự kiện nào, nhân vật
// nào, PT nào, lúc nào, dùng gì, kết quả ra sao, quét NPC thế nào, bao lâu sau
// khi quét thì tấn công". Log nhiều không phải vấn đề — RÕ RÀNG là vấn đề.
//
// Quy ước tên event flow: tiền tố FLOW_* cho action của luồng,
// PARTY_SESSION_* cho vòng đời session.
// ==================================================================================

// flowLog ghi một event flow với bối cảnh PT hiện tại của bot.
func (b *Bot) flowLog(event string, fields ...any) {
	b.flowLogAt(time.Now(), event, fields...)
}

// flowLogAt như flowLog nhưng cho phép truyền `now` của nhịp (tránh lệch mốc
// giữa các bước trong cùng một Tick).
func (b *Bot) flowLogAt(now time.Time, event string, fields ...any) {
	if b == nil {
		return
	}
	plan := b.currentFlowPlan()
	context := make([]any, 0, len(fields)+12)
	context = append(context,
		"party", b.config.TeamNumber,
		"role", b.role,
		"leader", b.flowPartyLeader,
		"activity", plan.Activity,
		"occurrence", plan.OccurrenceID,
	)
	context = append(context, fields...)
	b.log.Event(event, context...)
}

// ---------- Quét đối thủ: thấy → nhắm → bắn ----------

// flowLogScanEngage ghi nhận bot NHẮM MỤC TIÊU MỚI sau khi quét: khoảng cách,
// bao lâu từ lúc quét THẤY mục tiêu tới lúc quyết định đánh (seen_ms), loại
// mục tiêu (người chơi/NPC), mục tiêu có phải leader PT đang nhắm không.
// Chỉ log khi ĐỔI mục tiêu — mỗi mục tiêu một dòng engage.
func (b *Bot) flowLogScanEngage(snapshot ServerSnapshot, plan Phase6CastPlan, now time.Time) {
	targetID := plan.Target.ID
	if targetID == 0 || targetID == b.flowLastEngageTarget {
		return
	}
	b.flowLastEngageTarget = targetID
	// [PK_TRACE_FULL 2026-09-07] Cùng một định nghĩa "mục tiêu MỚI" với dòng
	// FLOW_SCAN_ENGAGE ngay dưới, nên hai log không bao giờ lệch nhau.
	b.pkTraceOpen(snapshot, plan.Target, now)
	seenMs := int64(-1)
	kind := "unknown"
	targetIsLeaderLock := false
	if entity, known := b.world.Entity(targetID); known {
		if !entity.FirstObservedAt.IsZero() {
			seenMs = now.Sub(entity.FirstObservedAt).Milliseconds()
		}
		if entity.Kind == 1 {
			kind = "player"
		} else {
			kind = "npc"
		}
		if leaderID := b.teamLeaderNpcID(); leaderID != 0 && entity.PlayerID == leaderID {
			targetIsLeaderLock = true
		}
	}
	b.flowLogAt(now, "FLOW_SCAN_ENGAGE",
		"target_npc_id", targetID, "target_kind", kind,
		"skill_id", plan.SkillID, "range_mps", plan.RangeMPS,
		"distance_sq", phase6DistanceSquared(snapshot.Character.Position, plan.Target.Position),
		"seen_to_engage_ms", seenMs, "leader_lock", targetIsLeaderLock,
		"driver", plan.Driver)
}

// flowLogScanBlocked ghi lý do đang MUỐN đánh mà CHƯA đánh được (throttle 5s
// để vẫn nhìn được xu hướng mà không triệt tiêu log khác). Idle thuần (không
// có gì quanh bot: NotApplicable + no_driver) được lọc bỏ.
func (b *Bot) flowLogScanBlocked(now time.Time, status TaskStatus, reason string) {
	if status == TaskStatusNotApplicable && reason == "no_phase6_cast_driver_active" {
		return
	}
	if !b.flowScanBlockedLogAt.IsZero() && now.Sub(b.flowScanBlockedLogAt) < 5*time.Second {
		return
	}
	b.flowScanBlockedLogAt = now
	b.flowLogAt(now, "FLOW_SCAN_BLOCKED", "status", string(status), "reason", reason)
}

// flowLogScanWitness kết quả witness "đánh không mất máu" — chuyển mục tiêu.
func (b *Bot) flowLogScanWitness(npcID uint32, casts int, now time.Time) {
	b.flowLogAt(now, "FLOW_SCAN_NO_EFFECT_SWITCH",
		"target_npc_id", npcID, "casts", casts,
		"ban_ms", phase6NoEffectBanDuration.Milliseconds())
}

// teamLeaderNpcID trả về NPC ID của leader trực tiếp (0 nếu không biết) —
// dùng để đánh dấu "mục tiêu chính là leader PT đang nhắm".
func (b *Bot) teamLeaderNpcID() uint32 {
	if b == nil || b.team == nil || !b.team.InTeam() {
		return 0
	}
	leaderID := b.team.LeaderID()
	if leaderID == 0 || b.world == nil {
		return 0
	}
	// Dò bảng thế giới theo PlayerID của leader: entity trả về mang ID là
	// NPC ID dùng bởi mọi packet cast.
	if entity, found := b.world.EntityByPlayerID(leaderID); found {
		return entity.ID
	}
	return 0
}

// ---------- Follow leader: mốc pha của Follower ----------

// flowFollowPhaseEvent là callback cắm vào Follower để mọi chuyển pha bám
// leader đều mang bối cảnh PT (setPhase gọi nó mỗi khi đổi pha).
func (b *Bot) flowFollowPhaseEvent(event string, fields ...any) {
	b.flowLog(event, fields...)
}

// ---------- Buff / aura / tự vệ: log kèm bối cảnh PT ----------

// flowLogBuffSent ghi một lần bot đã gửi buff (skill, mục tiêu đích là ai,
// thời hạn còn lại của trạng thái cũ).
func (b *Bot) flowLogBuffSent(skillID int32, skillName string, teamBuff bool, now time.Time) {
	b.flowLogAt(now, "FLOW_BUFF_SENT",
		"skill_id", skillID, "skill", skillName, "team_buff", teamBuff)
}

// flowLogAuraSent ghi một lần chọn/bật aura.
func (b *Bot) flowLogAuraSent(skillID int32, skillName string, now time.Time) {
	b.flowLogAt(now, "FLOW_AURA_SENT", "skill_id", skillID, "skill", skillName)
}

// flowLogSelfDefenseAttacked ghi nhận ST bằng chứng đòn thù địch mới nhắm vào
// mình/đồng đội PT (chỉ khi ĐỔI attacker — mỗi kẻ tấn công một dòng).
func (b *Bot) flowLogSelfDefenseAttacked(attackerNpcID, attackerPlayerID uint32,
	mapID int32, identityProven bool, now time.Time) {
	b.flowLogAt(now, "FLOW_SELF_DEFENSE_ATTACKED",
		"attacker_npc_id", attackerNpcID, "attacker_player_id", attackerPlayerID,
		"map_id", mapID, "identity_proven", identityProven)
}

// flowLogDeath ghi nhân vật chết trong session (nguồn: phase6 survival).
func (b *Bot) flowLogDeath(now time.Time, detail string) {
	b.flowLogAt(now, "FLOW_DEATH", "detail", detail)
}

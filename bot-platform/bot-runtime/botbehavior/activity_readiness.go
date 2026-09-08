package botbehavior

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsitem"
)

// [FIX_TONGKIM_BOSS_DOOR 2026-09-07] Độ dài PHÒNG CHỜ của một trận Tống Kim,
// bằng Battle.TIMER_SIGNUP trong mission/battle/define.lua.
//
// Đây là hằng số ĐƯỢC ĐỐI SOÁT chứ không phải con số chép tay bỏ đó:
// tools/loginprobe/server_timers.go đọc thẳng define.lua lúc khởi động và in
// SERVER_TIMER_MISMATCH nếu ai đó sửa Lua mà quên chỗ này.
const tongKimNativeSignupWindow = 10 * time.Minute

const (
	activityMinimumEnhance                     uint8 = 8
	activityReadinessBoundaryObservationMaxAge       = 5 * time.Second
	activityReadinessLedgerRetention                 = 2 * time.Hour
)

var activityCombatSlots = [...]uint8{
	gsitem.SlotHead,
	gsitem.SlotBody,
	gsitem.SlotBelt,
	gsitem.SlotWeapon,
	gsitem.SlotFoot,
	gsitem.SlotCuff,
	gsitem.SlotAmulet,
	gsitem.SlotRing,
	gsitem.SlotNecklace,
	gsitem.SlotPendant,
}

// isActivityCombatSlot cho biết một ô trang bị có thuộc mười ô chiến đấu không.
//
// Mười ô này là thước đo DUY NHẤT của tiến độ cường hoá trong mọi cổng hoạt
// động. Ngựa, mặt nạ, sách, trấn, Ngũ Hành Ấn, phi phong và ấn ký nằm ngoài vì
// server không cho cường hoá chúng.
func isActivityCombatSlot(slot uint8) bool {
	for _, candidate := range activityCombatSlots {
		if candidate == slot {
			return true
		}
	}
	return false
}

type activityReadinessDecision string

const (
	activityReadinessReady   activityReadinessDecision = "READY"
	activityReadinessSkipped activityReadinessDecision = "SKIPPED_NOT_READY"
	activityReadinessPending activityReadinessDecision = "WAITING_AUTHORITATIVE_SNAPSHOT"
)

type activityReadinessLatch struct {
	OccurrenceID      string
	ScheduleRevision  uint64
	Decision          activityReadinessDecision
	Reason            string
	EvaluatedAt       time.Time
	ServerEvaluatedAt time.Time
	ObservedDecision  activityReadinessDecision
	Source            string
	RetainUntil       time.Time
}

func (latch activityReadinessLatch) matches(window gsactivity.Window) bool {
	return latch.OccurrenceID == window.OccurrenceID &&
		latch.ScheduleRevision == window.ScheduleRevision && latch.Decision != ""
}

func (latch activityReadinessLatch) decided() bool {
	return latch.Decision == activityReadinessReady ||
		latch.Decision == activityReadinessSkipped
}

type activityReadinessLedgerKey struct {
	Role             string
	OccurrenceID     string
	ScheduleRevision uint64
}

var processActivityReadinessLedger = struct {
	sync.RWMutex
	decisions map[activityReadinessLedgerKey]activityReadinessLatch
}{decisions: make(map[activityReadinessLedgerKey]activityReadinessLatch)}

func activityReadinessKey(role string, window gsactivity.Window) (activityReadinessLedgerKey, bool) {
	key := activityReadinessLedgerKey{
		Role: strings.TrimSpace(role), OccurrenceID: window.OccurrenceID,
		ScheduleRevision: window.ScheduleRevision,
	}
	return key, key.Role != "" && key.OccurrenceID != "" && key.ScheduleRevision != 0
}

func loadProcessActivityReadiness(role string, window gsactivity.Window) (activityReadinessLatch, bool) {
	key, valid := activityReadinessKey(role, window)
	if !valid {
		return activityReadinessLatch{}, false
	}
	processActivityReadinessLedger.RLock()
	decision, found := processActivityReadinessLedger.decisions[key]
	processActivityReadinessLedger.RUnlock()
	return decision, found && decision.decided()
}

func commitProcessActivityReadiness(role string, window gsactivity.Window,
	decision activityReadinessLatch) (activityReadinessLatch, bool, bool) {

	key, valid := activityReadinessKey(role, window)
	if !valid {
		return decision, true, false
	}
	processActivityReadinessLedger.Lock()
	defer processActivityReadinessLedger.Unlock()
	pruneProcessActivityReadinessLocked(decision.EvaluatedAt)
	if existing, found := processActivityReadinessLedger.decisions[key]; found {
		return existing, false, true
	}
	processActivityReadinessLedger.decisions[key] = decision
	return decision, true, true
}

// rejectProcessActivityReadiness applies an authoritative server rejection even
// when the local ReserveAt decision was READY. READY is optimistic client-side
// admission; a native NOT_READY/REJECTED/WINDOW_CLOSED receipt is final for the
// occurrence and must prevent reconnect from trying to join the same run again.
func rejectProcessActivityReadiness(role string, window gsactivity.Window,
	decision activityReadinessLatch) (activityReadinessLatch, bool, bool) {

	key, valid := activityReadinessKey(role, window)
	if !valid {
		return decision, true, false
	}
	processActivityReadinessLedger.Lock()
	defer processActivityReadinessLedger.Unlock()
	pruneProcessActivityReadinessLocked(decision.EvaluatedAt)
	existing, found := processActivityReadinessLedger.decisions[key]
	if found && existing.Decision == activityReadinessSkipped {
		return existing, false, true
	}
	processActivityReadinessLedger.decisions[key] = decision
	return decision, true, true
}

func pruneProcessActivityReadinessLocked(now time.Time) {
	if now.IsZero() {
		return
	}
	for key, decision := range processActivityReadinessLedger.decisions {
		if !decision.RetainUntil.IsZero() && !now.Before(decision.RetainUntil) {
			delete(processActivityReadinessLedger.decisions, key)
		}
	}
}

func (b *Bot) decidedActivityReadiness(window gsactivity.Window) (activityReadinessLatch, bool) {
	if b == nil {
		return activityReadinessLatch{}, false
	}
	if b.activityReadiness.matches(window) && b.activityReadiness.decided() {
		return b.activityReadiness, true
	}
	decision, found := loadProcessActivityReadiness(b.role, window)
	if !found {
		return activityReadinessLatch{}, false
	}
	b.activityReadiness = decision
	if b.log != nil {
		b.log.Event("ACTIVITY_READINESS_RESTORED",
			"activity", window.Activity,
			"occurrence_id", window.OccurrenceID,
			"schedule_revision", window.ScheduleRevision,
			"decision", decision.Decision,
			"reason", decision.Reason,
			"source", decision.Source,
			"outbound", false)
	}
	return decision, true
}

func (b *Bot) evaluateActivityReadiness(window gsactivity.Window, now time.Time) activityReadinessLatch {
	if decision, found := b.decidedActivityReadiness(window); found {
		return decision
	}
	decision := activityReadinessLatch{
		OccurrenceID: window.OccurrenceID, ScheduleRevision: window.ScheduleRevision,
		Decision: activityReadinessSkipped, EvaluatedAt: now, Source: "profile_snapshot",
	}
	if b == nil || b.snapshots == nil {
		decision.Decision = activityReadinessPending
		decision.Reason = "snapshot_builder_unavailable"
		return decision
	}
	if strings.TrimSpace(b.role) == "" {
		decision.Reason = "role_identity_unavailable"
		return decision
	}
	snapshot := b.snapshots.Capture(b, now, b.generation)
	decision.Reason = activityReadinessBlockReason(snapshot, b, now)
	if activityReadinessDataPending(decision.Reason) {
		decision.Decision = activityReadinessPending
		return decision
	}
	if decision.Reason != "" {
		return decision
	}
	decision.Decision = activityReadinessReady
	decision.Reason = "minimum_combat_profile_ready"
	return decision
}

// refreshActivityReadiness observes readiness during the drain window and
// commits one immutable decision at ReserveAt. Before that deadline normal
// profile work may continue; after it, every blocker (including unknown data)
// skips the whole occurrence so a late-ready role cannot join midway.
func (b *Bot) refreshActivityReadiness(window gsactivity.Window, _ time.Time, localNow time.Time) activityReadinessLatch {
	if decision, found := b.decidedActivityReadiness(window); found {
		return decision
	}
	if window.ReserveAt.IsZero() {
		return b.commitActivityReadiness(window, activityReadinessLatch{
			OccurrenceID: window.OccurrenceID, ScheduleRevision: window.ScheduleRevision,
			Decision: activityReadinessSkipped, Reason: "activity_reserve_deadline_invalid",
			EvaluatedAt: localNow, Source: "reserve_deadline",
		})
	}
	serverNow, clockReason := b.authoritativeActivityServerNow(localNow)
	if clockReason != "" {
		decision := activityReadinessLatch{
			OccurrenceID: window.OccurrenceID, ScheduleRevision: window.ScheduleRevision,
			Decision: activityReadinessPending, Reason: clockReason, EvaluatedAt: localNow,
			Source: "server_clock",
		}
		// A clock gap invalidates the last pre-boundary observation. Once time is
		// unknown we cannot prove that observation still represents ReserveAt.
		if b != nil {
			b.activityReadiness = decision
		}
		return decision
	}
	if b.activityReadinessWaitsForWorldBoss(window, serverNow) {
		decision := activityReadinessLatch{
			OccurrenceID: window.OccurrenceID, ScheduleRevision: window.ScheduleRevision,
			Decision: activityReadinessPending, Reason: "tong_kim_wait_world_boss_end",
			EvaluatedAt: localNow, ServerEvaluatedAt: serverNow,
			Source: "world_boss_handoff",
		}
		b.activityReadiness = decision
		return decision
	}
	previous := b.activityReadiness
	current := b.evaluateActivityReadiness(window, localNow)
	current.ServerEvaluatedAt = serverNow
	if serverNow.Before(window.ReserveAt) {
		current.ObservedDecision = current.Decision
		current.Decision = activityReadinessPending
		if b != nil {
			b.activityReadiness = current
		}
		return current
	}
	// CỬA SỔ BÁO DANH CÒN MỞ THÌ CHƯA ĐƯỢC CHỐT "BỎ QUA".
	//
	// Đây là chốt then chốt của cả hoạt động. Bản trước quyết định một lần duy
	// nhất, tại đúng khoảnh khắc ReserveAt, rồi ghi vào sổ toàn tiến trình —
	// decidedActivityReadiness trả lại quyết định đó mãi mãi. Nhân vật nào chưa
	// xong việc tại giây đó thì bị loại khỏi cả suất, kể cả khi nó sẵn sàng ở
	// giây tiếp theo và cửa sổ báo danh còn mở thêm 13 phút.
	//
	// Với một hạm đội, "sẵn sàng tại một khoảnh khắc" là điều kiện không bao giờ
	// đạt được đồng loạt: cầu ops có trần 8 lệnh mỗi 3 giây trên mỗi GameServer,
	// nên riêng việc soát trang bị của vài trăm nhân vật đã trải dài nhiều phút.
	// Đo trên log 31/08/2026: 285 nhân vật gửi báo danh, chỉ 106 vào được, và
	// 255 nhân vật mang WINDOW_CLOSED — trong khi cửa sổ mở tới 21:03.
	//
	// Luật đúng, và cũng là luật vận hành yêu cầu: KHÔNG cần vào cùng một đợt,
	// nhưng mọi nhân vật đang online đều phải vào được. Vì thế trong lúc cửa sổ
	// còn mở, "chưa sẵn sàng" là ĐANG CHỜ chứ không phải BỊ LOẠI — quyết định
	// loại chỉ được chốt khi cửa sổ đã thật sự đóng.
	//
	// Không nới lỏng điều kiện nào: vẫn đúng bộ điều kiện sẵn sàng cũ, vẫn phải
	// READY mới báo danh. Chỗ thay đổi là số LẦN được hỏi — một lần thành nhiều
	// lần trong suốt cửa sổ.
	admissionDeadline := window.AdmissionDeadline()
	admissionStillOpen := !admissionDeadline.IsZero() && serverNow.Before(admissionDeadline) &&
		(window.EndAt.IsZero() || serverNow.Before(window.EndAt))
	if admissionStillOpen && current.Decision != activityReadinessReady {
		current.Decision = activityReadinessPending
		if current.Reason == "" {
			current.Reason = "activity_readiness_retry_while_admission_open"
		}
		current.Source = "admission_window_open"
		if b != nil {
			b.activityReadiness = current
		}
		return current
	}
	if !activityReadinessBoundaryObserved(previous, window) {
		if activityLateHandoffReadinessAllowed(window, serverNow) {
			current.Source = "late_activity_handoff"
			if current.Decision == activityReadinessPending ||
				activityReadinessTemporaryAdmissionBlock(current.Reason) {
				current.Decision = activityReadinessPending
				b.activityReadiness = current
				return current
			}
			if current.Decision == activityReadinessReady {
				current.Reason = "minimum_combat_profile_ready_after_activity_handoff"
			}
			return b.commitActivityReadiness(window, current)
		}
		current.Decision = activityReadinessSkipped
		current.Reason = "readiness_not_observed_at_reserve"
		current.Source = "reserve_deadline"
		return b.commitActivityReadiness(window, current)
	}
	decision := previous
	decision.EvaluatedAt = localNow
	decision.Source = "reserve_deadline"
	if decision.ObservedDecision == activityReadinessReady &&
		current.Decision == activityReadinessReady {
		decision.Decision = activityReadinessReady
	} else {
		decision.Decision = activityReadinessSkipped
		if current.Decision != activityReadinessReady {
			decision.Reason = current.Reason
		}
		if decision.Reason == "" || decision.Reason == "minimum_combat_profile_ready" {
			decision.Reason = "authoritative_readiness_unavailable_at_reserve"
		}
	}
	return b.commitActivityReadiness(window, decision)
}

func (b *Bot) authoritativeActivityServerNow(localNow time.Time) (time.Time, string) {
	if b == nil || b.serverClock == nil {
		return time.Time{}, "server_clock_unavailable"
	}
	clock := b.serverClock.Snapshot(localNow)
	switch {
	case clock.Stale:
		return time.Time{}, "server_clock_stale"
	case clock.Unstable:
		return time.Time{}, "server_clock_unstable"
	case !clock.Known:
		return time.Time{}, "server_clock_unknown"
	case clock.ServerTime.IsZero():
		return time.Time{}, "server_clock_time_unknown"
	default:
		return clock.ServerTime, ""
	}
}

func activityReadinessBoundaryObserved(observation activityReadinessLatch,
	window gsactivity.Window) bool {

	if !observation.matches(window) || observation.Decision != activityReadinessPending ||
		observation.ObservedDecision == "" ||
		observation.ServerEvaluatedAt.IsZero() ||
		!observation.ServerEvaluatedAt.Before(window.ReserveAt) {
		return false
	}
	age := window.ReserveAt.Sub(observation.ServerEvaluatedAt)
	return age >= 0 && age <= activityReadinessBoundaryObservationMaxAge
}

func activityLateHandoffReadinessAllowed(window gsactivity.Window, serverNow time.Time) bool {
	deadline := window.AdmissionUntil
	return !window.ReserveAt.IsZero() && !deadline.IsZero() && deadline.After(window.ReserveAt) &&
		!serverNow.IsZero() && !serverNow.Before(window.ReserveAt) && !serverNow.After(deadline)
}

func (b *Bot) activityReadinessWaitsForWorldBoss(window gsactivity.Window,
	serverNow time.Time) bool {

	if b == nil || b.worldBoss == nil || window.Activity != gsactivity.ActivityTongKim {
		return false
	}
	// PHẢI CÒN KỊP VỀ THÔN VÀ BẤM BÁO DANH.
	//
	// Cổng bàn giao này sinh ra để một nhân vật đang đánh boss dở không bị giật
	// đi giữa chừng. Nhưng nó đo bằng ĐỒNG HỒ của cửa sổ boss, mà cửa sổ đó
	// chạy tới tận EndAt kể cả khi boss đã chết từ lâu — nên cái giá của việc
	// chờ hoàn toàn không bị chặn.
	//
	// Số của lịch tối nay: boss 22-30 giữ cửa sổ 22:32–23:00, Tống Kim báo danh
	// 22:50. Chờ hết cửa sổ boss là bấm báo danh lúc 23:00 — muộn 10 phút, quá
	// hạn 5 phút, mất trắng lượt Tống Kim; mà AdmissionUntil phía lịch (23:03)
	// thì vẫn trông như còn hiệu lực nên không ai báo lỗi.
	//
	// Mốc phải rời boss = HẠN BÁO DANH − NGÂN SÁCH GOM QUÂN.
	//
	// Cả hai số đều nằm trong activity-schedule.json (`admission_window` và
	// `regroup` của chính mốc Tống Kim), không có hằng số nào trong mã. Đổi giờ
	// sự kiện, nới cửa nhận muộn, hay cho boss chết nhanh hơn nên chỉ cần vài
	// phút — tất cả sửa ở JSON là xong, không phải build lại.
	//
	// Cấu hình hiện tại: hạn báo danh 23:05, gom quân 3 phút ⇒ mốc rời boss
	// 23:02. Cửa sổ boss tự kết thúc lúc 23:00, nên thực tế bot đánh trọn boss
	// tới 23:00 rồi mới về; chốt này là lưới an toàn cho trường hợp boss bị kéo
	// dài, chứ không cắt ngang trận đang đánh.
	// [FIX_TONGKIM_BOSS_DOOR 2026-09-07] Hai cửa thả, xét theo thứ tự.
	//
	// CỬA 2 — mốc cứng: muộn nhất là lúc server ĐÓNG PHÒNG CHỜ, tức
	// ReserveAt + TIMER_SIGNUP. Bản cũ chỉ có SignupLeaveBy (hạn báo danh trừ
	// ngân sách gom quân = 23:02 với lịch hiện tại), muộn hơn mốc đóng phòng
	// chờ 23:00 hai phút. Vào được sau khi đóng phòng chờ thì vẫn vào được
	// (mission.lua tbMSBase:OnJoin không xét trạng thái trận), nhưng nhắm vào
	// mốc muộn hơn thì không còn biên nào cho việc gom quân.
	if deadline := tongKimBossWaitDeadline(window); !deadline.IsZero() &&
		!serverNow.Before(deadline) {
		return false
	}
	bossWindow, retained := b.worldBoss.retainedActivityWindow(serverNow)
	if !retained {
		return false
	}
	// CỬA 1 — hết boss thì thả NGAY, không đợi hết cửa sổ.
	//
	// Đây là cửa quan trọng hơn: cửa sổ boss chạy tới EndAt bất kể boss đã chết
	// từ lúc nào, nên bản cũ giữ hạm đội đứng không suốt quãng còn lại. Sổ boss
	// đã ghi sẵn DEFEATED/EXHAUSTED cho từng con — xem worldBossOccurrenceSettled.
	if settled, known := worldBossOccurrenceSettled(serverNow,
		bossWindow.OccurrenceID); known && settled {
		b.worldBoss.noteHandoffReleased(bossWindow.OccurrenceID, window.OccurrenceID, serverNow)
		return false
	}
	return true
}

// tongKimBossWaitDeadline là mốc MUỘN NHẤT còn được phép nán lại chỗ boss.
//
// Bằng cái SỚM HƠN giữa hai mốc: hạn báo danh trừ ngân sách gom quân
// (SignupLeaveBy, cấu hình trong bảng activity_schedule), và mốc server đóng
// phòng chờ Tống Kim (ReserveAt + TIMER_SIGNUP).
func tongKimBossWaitDeadline(window gsactivity.Window) time.Time {
	deadline := window.SignupLeaveBy()
	if window.ReserveAt.IsZero() {
		return deadline
	}
	native := window.ReserveAt.Add(tongKimNativeSignupWindow)
	if deadline.IsZero() || native.Before(deadline) {
		return native
	}
	return deadline
}

func activityReadinessTemporaryAdmissionBlock(reason string) bool {
	return reason == "item_or_instance_transaction_in_flight" ||
		reason == "item_or_dialog_lease_in_flight" ||
		strings.HasPrefix(reason, "organization_profile_pending:") ||
		strings.HasPrefix(reason, "scheduler_transaction_in_flight:")
}

func activityReadinessBlockReason(snapshot ServerSnapshot, bot *Bot, now time.Time) string {
	return activityReadinessBlockReasonForTask(snapshot, bot, now, "")
}

func activityReadinessBlockReasonForTask(snapshot ServerSnapshot, bot *Bot, now time.Time,
	allowedOwner TaskID) string {

	if reason := minimumCombatProfileBlockReason(snapshot); reason != "" {
		return reason
	}
	if reason := requiredEventEquipmentBlockReason(snapshot); reason != "" {
		return reason
	}
	if reason := requiredSocialProfileBlockReason(snapshot, bot); reason != "" {
		return reason
	}
	if bot != nil && bot.organizer != nil {
		// Hảo hữu không nằm trên đường chặn. Xem organizationTaskBlocksProgress.
		if pending, reason := bot.organizer.TaskPending(now); pending &&
			organizationTaskBlocksProgress(reason) {
			return "organization_profile_pending:" + reason
		}
	}
	if settled, taskID := requiredCharacterProfileWorkSettled(bot); !settled {
		return "profile_task_pending:" + string(taskID)
	}
	if reason := mandatorySkillProfileBlockReason(snapshot, bot); reason != "" {
		return reason
	}
	if reason := combatAdmissionTransactionBlockReasonForTask(bot, allowedOwner); reason != "" {
		return reason
	}
	return ""
}

func requiredProfileWorkSettled(bot *Bot) (bool, TaskID) {
	return requiredCharacterProfileWorkSettled(bot)
}

func requiredCombatProfileBlockReason(bot *Bot, now time.Time) string {
	return requiredCombatProfileBlockReasonForTask(bot, now, "")
}

func requiredCombatProfileBlockReasonForTask(bot *Bot, now time.Time, allowedOwner TaskID) string {
	if bot == nil || bot.snapshots == nil {
		return "snapshot_builder_unavailable"
	}
	// [FIX_PERSONAL_WORK_DEPARTURE 2026-09-09] Cùng một cổng cho cả
	// reconcile và step, không để phù vượt qua khe nghỉ của craft/forge.
	if allowedOwner == TaskIDFollowLeader || allowedOwner == TaskIDUseQianKunTalisman {
		if reason := bot.normalDeparturePersonalWorkReason(now); reason != "" {
			return reason
		}
	}
	snapshot := bot.snapshots.Capture(bot, now, bot.generation)
	return activityReadinessBlockReasonForTask(snapshot, bot, now, allowedOwner)
}

func combatAdmissionTransactionBlockReason(bot *Bot) string {
	return combatAdmissionTransactionBlockReasonForTask(bot, "")
}

func combatAdmissionTransactionBlockReasonForTask(bot *Bot, allowedOwner TaskID) string {
	if bot == nil {
		return "runtime_unavailable"
	}
	if bot.itemWorkflowInFlight() || bot.phase8CheckpointPendingSet ||
		bot.youlong != nil && bot.youlong.Active() || bot.planner != nil && bot.planner.Blocking() ||
		bot.contextGate != nil && bot.contextGate.State().Held() {
		return "item_or_instance_transaction_in_flight"
	}
	if bot.scheduler != nil {
		leases := bot.scheduler.Leases()
		if leases.ItemLease.Held() && leases.ItemLease.Owner != allowedOwner ||
			leases.DialogLease.Held() && leases.DialogLease.Owner != allowedOwner {
			return "item_or_dialog_lease_in_flight"
		}
	}
	if busy, owner := bot.schedulerAtomicTransactionInFlight(); busy && owner != allowedOwner {
		return "scheduler_transaction_in_flight:" + string(owner)
	}
	return ""
}

// minimumCombatProfileBlockReason is the reusable admission contract for any
// PK flow. Social/profile completion may continue later, but a role cannot be
// sent into combat before faction, route, and the ten +8 combat slots are
// authoritative.
func minimumCombatProfileBlockReason(snapshot ServerSnapshot) string {
	return minimumCombatProfileBlockReasonWithEnhancement(snapshot, true)
}

// postForgeCombatProfileBlockReason relaxes only the +8 threshold after the
// startup forge stage has definitively run out of enhancement work. Missing or
// non-authoritative equipment remains a hard admission failure.
func postForgeCombatProfileBlockReason(snapshot ServerSnapshot, bot *Bot) string {
	requireEnhancement := bot == nil || !bot.progressionWavePersonalWorkSettled()
	return minimumCombatProfileBlockReasonWithEnhancement(snapshot, requireEnhancement)
}

func minimumCombatProfileBlockReasonWithEnhancement(snapshot ServerSnapshot,
	requireEnhancement bool) string {
	character := snapshot.Character
	if !character.LoginCompleted || !character.IdentityKnown {
		return "character_snapshot_not_authoritative"
	}
	if !character.LevelKnown {
		return "character_level_not_authoritative"
	}
	// The native server defines a fresh player as level < 50 or camp_begin.
	// Such a role cannot enter PK modes, so reject it before any combat flow
	// acquires ownership or moves to a battlefield.
	if character.Level < 50 || character.Camp == 0 {
		return "fresh_player_protection_active"
	}
	if character.Faction == 0 || character.Route == 0 {
		return "faction_or_route_incomplete"
	}
	_, missingSlots, unknownSlots, underSlots := profileSnapshotStatus(snapshot)
	missing := make([]string, 0, len(missingSlots))
	for _, slot := range missingSlots {
		missing = append(missing, gsitem.SlotName(slot))
	}
	if len(missing) != 0 {
		return "combat_equipment_missing:" + strings.Join(missing, ",")
	}
	unknown := make([]string, 0, len(unknownSlots))
	for _, slot := range unknownSlots {
		unknown = append(unknown, gsitem.SlotName(slot))
	}
	if len(unknown) != 0 {
		return "combat_equipment_not_authoritative:" + strings.Join(unknown, ",")
	}
	if requireEnhancement {
		under := make([]string, 0, len(underSlots))
		for _, slot := range underSlots {
			under = append(under, gsitem.SlotName(slot))
		}
		if len(under) != 0 {
			return "combat_equipment_below_+8:" + strings.Join(under, ",")
		}
	}
	return ""
}

// requiredEventEquipmentBlockReason checks the non-combat pieces that are
// still part of the event admission contract. The profile repair controllers
// own the mutations; this function only decides whether the next occurrence
// may be entered from an authoritative snapshot.
func requiredEventEquipmentBlockReason(snapshot ServerSnapshot) string {
	if !snapshot.Inventory.Meta.Known || !snapshot.Equipment.Meta.Known ||
		!snapshot.Equipment.FieldsKnown {
		return "event_special_equipment_not_authoritative"
	}
	worn := make(map[uint8][]gsitem.Item, len(snapshot.Equipment.Worn))
	for _, entry := range snapshot.Equipment.Worn {
		if entry.Item.Room != gsitem.RoomEquip || entry.Item.Y != 0 {
			continue
		}
		slot := entry.Slot
		if entry.Item.X != slot {
			slot = entry.Item.X
		}
		worn[slot] = append(worn[slot], entry.Item)
	}
	wornItem := func(slot uint8, label string) (gsitem.Item, string) {
		items := worn[slot]
		switch {
		case len(items) == 0:
			return gsitem.Item{}, "event_" + label + "_missing"
		case len(items) != 1:
			return gsitem.Item{}, "event_" + label + "_not_authoritative"
		}
		item := items[0]
		if !item.HasSyncFields(gsitem.SyncEquipmentFields) {
			return gsitem.Item{}, "event_" + label + "_not_authoritative"
		}
		return item, ""
	}
	exact := func(slot uint8, wanted gsitem.Template, label string) string {
		item, reason := wornItem(slot, label)
		if reason != "" {
			return reason
		}
		if item.Template != wanted {
			return "event_" + label + "_wrong_template"
		}
		return ""
	}
	mantle, reason := wornItem(gsitem.SlotMantle, "mantle")
	if reason != "" {
		return reason
	}
	if int(mantle.Template.Genre) != grantqueue.MantleGenre ||
		int(mantle.Template.Detail) != grantqueue.MantleDetail {
		return "event_mantle_wrong_template"
	}
	tier := manualTierForLevel(snapshot.Character.Level)
	if tier == 0 {
		return "event_manual_not_required"
	}
	manual, found := manualRuleFor(snapshot.Character.Faction, snapshot.Character.Route, tier)
	if !found {
		return "event_manual_template_unavailable"
	}
	book := gsitem.Template{Genre: manual.Genre, Detail: manual.Detail,
		Particular: manual.Particular, Level: manual.ItemLevel}
	if reason := exact(gsitem.SlotBook, book, "manual"); reason != "" {
		return reason
	}
	if reason := exact(gsitem.SlotZhen, formationTemplate, "formation"); reason != "" {
		return reason
	}
	return ""
}

func requiredSocialProfileBlockReason(snapshot ServerSnapshot, bot *Bot) string {
	if bot == nil || bot.organizer == nil {
		return "organization_controller_unavailable"
	}
	if !bot.organizer.Active() {
		return "organization_profile_unregistered"
	}
	if !snapshot.Organization.Kin.Meta.Known || !snapshot.Organization.Tong.Meta.Known {
		return "organization_membership_not_authoritative"
	}
	if !snapshot.Organization.Kin.HasKin || snapshot.Organization.Kin.KinID == 0 {
		return "kin_membership_incomplete"
	}
	if !snapshot.Organization.Tong.HasTong || snapshot.Organization.Tong.TongID == 0 {
		return "tong_membership_incomplete"
	}
	return ""
}

func mandatorySkillProfileBlockReason(snapshot ServerSnapshot, bot *Bot) string {
	if bot == nil || bot.planner == nil {
		return "skill_planner_unavailable"
	}
	if !bot.config.ProgressionAllocateEnabled {
		return "mandatory_skill_policy_disabled"
	}
	if bot.planner.Blocking() {
		return "mandatory_skill_profile_pending"
	}
	if !snapshot.Character.LevelKnown {
		return "skill_profile_not_authoritative"
	}
	// Below level 10 the planner deliberately has no mandatory allocation yet.
	if snapshot.Character.Level < 10 {
		return ""
	}
	if !snapshot.Skills.Known || !snapshot.Skills.PointsKnown ||
		snapshot.Skills.Generation != bot.sessionObserverGeneration() {
		return "skill_profile_not_authoritative"
	}
	plan := SolveSkillPlan(gsfightplan.Canonical(), snapshot.Character.Faction,
		snapshot.Character.Route, snapshot.Character.Level, bot.planner.quest110Done(),
		skillLevels(snapshot.Skills), snapshot.Skills.RemainingPoints)
	if plan.Blocked == SkillPlanBlockedRouteUnsupported {
		return "mandatory_skill_route_unsupported"
	}
	if len(plan.Steps) != 0 || overAllocated(plan, snapshot.Skills) {
		return "mandatory_skill_profile_pending"
	}
	return ""
}

// requiredCharacterProfileWorkSettled checks the finite onboarding controller,
// not the transient status of its multiplexed scheduler tasks. Those task IDs
// are NOT_APPLICABLE whenever another onboarding phase owns the controller, so
// their statuses cannot prove completion. Faction, route, and equipment remain
// authoritative snapshot gates above.
func requiredCharacterProfileWorkSettled(bot *Bot) (bool, TaskID) {
	if bot == nil || bot.onboarder == nil {
		return false, TaskIDOnboardGrantItems
	}
	if bot.progressionWavePersonalWorkSettled() {
		return true, ""
	}
	switch bot.onboarder.Phase() {
	case "done", "idle":
		// Authoritative faction/route/equipment checks remain the actual success
		// proof; controller phase only ensures an active/failed onboarding FSM is
		// never mistaken for a settled profile by multiplexed task statuses.
	case "failed", "profile_repair_pending":
		return false, TaskIDOnboardGrantItems
	default:
		return false, onboardingTaskForPhase(bot.onboarder.Phase())
	}
	return true, ""
}

// personalItemWorkGap trả về việc CÁ NHÂN còn dở đang chặn một hoạt động.
//
// Cố ý dùng lại loginStateGaps thay vì dựng danh sách task riêng. Đó là bên duy
// nhất đọc ảnh chụp CÓ THẨM QUYỀN của server để biết còn thiếu ô trang bị nào,
// món nào dưới +8, còn chuyển cường hoá được không, ô phi phong trống hay chưa.
// Trạng thái task thì KHÔNG trả lời được câu đó: một task có thể đang
// NOT_APPLICABLE chỉ vì controller đang bận việc khác, và đó chính là cái bẫy đã
// làm cổng cũ mở ngay sau khi đăng nhập.
//
// Tộc và bang bị loại khỏi cổng: chúng phụ thuộc vào nhân vật KHÁC (trưởng tộc
// phải online, phải đủ người), nên buộc hoạt động chờ chúng là tự khoá chết —
// đúng bài học đã ghi ở TaskPriorityBuyMantle. settledParkEvaluation cũng loại
// hai nhóm này vì cùng lý do.
func personalItemWorkGap(b *Bot, snapshot ServerSnapshot) (TaskID, string, bool) {
	if b == nil {
		return TaskIDCraftCurrentEquipment, "bot_unavailable", true
	}
	if !snapshot.Crafting.Meta.Known {
		return TaskIDCraftCurrentEquipment, "crafting_snapshot_not_authoritative", true
	}
	if pending, detail := b.currentEquipmentWorkPending(snapshot); pending {
		return TaskIDCraftCurrentEquipment, detail, true
	}
	for _, gap := range blockingLoginStateGaps(b.loginStateGaps(snapshot)) {
		switch gap.task {
		case TaskIDClanCreate, TaskIDClanJoinCreateTeam,
			TaskIDGuildCreate, TaskIDGuildJoinCreateTeam,
			TaskIDCraftCurrentEquipment, TaskIDEquipNewEquipment:
			continue
		}
		return gap.task, gap.detail, true
	}
	// Scheduler states are transient and survive controller ownership changes,
	// reconnects and future-equipment crafting. They cannot be an admission
	// authority: Phase 2 recorded tens of thousands of READY/WAITING_RECEIPT
	// states blocking characters whose authoritative equipment profile was
	// already complete. loginStateGaps above remains the server-backed gate for
	// missing gear, enhancement, transfer and mantle work.
	return "", "", false
}

func (b *Bot) latchActivityReadiness(window gsactivity.Window, now time.Time) activityReadinessLatch {
	return b.refreshActivityReadiness(window, time.Time{}, now)
}

func (b *Bot) commitActivityReadiness(window gsactivity.Window,
	decision activityReadinessLatch) activityReadinessLatch {

	if b == nil || !decision.decided() {
		return decision
	}
	if existing, found := b.decidedActivityReadiness(window); found {
		return existing
	}
	decision.OccurrenceID = window.OccurrenceID
	decision.ScheduleRevision = window.ScheduleRevision
	if !window.EndAt.IsZero() {
		decision.RetainUntil = window.EndAt.Add(activityReadinessLedgerRetention)
	}
	if decision.RetainUntil.IsZero() {
		decision.RetainUntil = decision.EvaluatedAt.Add(activityReadinessLedgerRetention)
	}
	if strings.TrimSpace(b.role) == "" {
		decision.Decision = activityReadinessSkipped
		decision.Reason = "role_identity_unavailable"
	}
	canonical, first, shared := commitProcessActivityReadiness(b.role, window, decision)
	b.activityReadiness = canonical
	if first && b.log != nil {
		b.log.Event("ACTIVITY_READINESS_DECISION",
			"activity", window.Activity,
			"occurrence_id", window.OccurrenceID,
			"schedule_revision", window.ScheduleRevision,
			"decision", canonical.Decision,
			"reason", canonical.Reason,
			"source", canonical.Source,
			"process_shared", shared,
			"minimum_enhance", activityMinimumEnhance,
			"required_slots", len(activityCombatSlots),
			"outbound", false)
	}
	return canonical
}

// rejectActivityOccurrence records an authoritative server-side admission
// rejection before any callback can create role evidence. The occurrence key
// is immutable once decided, so later equipment/profile changes cannot join a
// battle that this role already skipped.
func (b *Bot) rejectActivityOccurrence(window gsactivity.Window, now time.Time, reason string) activityReadinessLatch {
	if b == nil {
		return activityReadinessLatch{}
	}
	decision := activityReadinessLatch{
		OccurrenceID: window.OccurrenceID, ScheduleRevision: window.ScheduleRevision,
		Decision: activityReadinessSkipped, Reason: reason, EvaluatedAt: now,
		Source: "gameserver",
	}
	if !window.EndAt.IsZero() {
		decision.RetainUntil = window.EndAt.Add(activityReadinessLedgerRetention)
	}
	if decision.RetainUntil.IsZero() {
		decision.RetainUntil = now.Add(activityReadinessLedgerRetention)
	}
	canonical, changed, shared := rejectProcessActivityReadiness(b.role, window, decision)
	b.activityReadiness = canonical
	if changed && b.log != nil {
		b.log.Event("ACTIVITY_READINESS_REJECTED_BY_SERVER",
			"activity", window.Activity,
			"occurrence_id", window.OccurrenceID,
			"schedule_revision", window.ScheduleRevision,
			"decision", canonical.Decision,
			"reason", canonical.Reason,
			"source", canonical.Source,
			"process_shared", shared,
			"outbound", false)
	}
	return canonical
}

func activityReadinessDataPending(reason string) bool {
	if strings.HasPrefix(reason, "event_") &&
		strings.HasSuffix(reason, "_not_authoritative") {
		return true
	}
	if strings.HasPrefix(reason, "combat_equipment_not_authoritative:") {
		return true
	}
	switch reason {
	case "snapshot_builder_unavailable", "character_snapshot_not_authoritative",
		"character_level_not_authoritative",
		"equipment_snapshot_not_authoritative", "organization_membership_not_authoritative",
		"skill_profile_not_authoritative":
		return true
	default:
		return false
	}
}

func (b *Bot) activityOccurrenceAccepted(window gsactivity.Window) bool {
	decision, found := b.decidedActivityReadiness(window)
	return found && decision.Decision == activityReadinessReady
}

func (b *Bot) selectedActivityWindow(activity gsactivity.ActivityID) (gsactivity.Window, bool) {
	if b == nil || b.activityDirector == nil {
		return gsactivity.Window{}, false
	}
	state := b.activityDirector.Snapshot()
	if state.HasCandidate && state.Candidate.Activity == activity {
		return state.Candidate, true
	}
	if state.HasBinding && state.Binding.Activity == activity &&
		b.activityReadiness.OccurrenceID == state.Binding.OccurrenceID &&
		b.activityReadiness.ScheduleRevision != 0 &&
		b.activityReadiness.Decision == activityReadinessReady {
		return gsactivity.Window{
			Activity: activity, OccurrenceID: state.Binding.OccurrenceID,
			ScheduleRevision: b.activityReadiness.ScheduleRevision,
		}, true
	}
	return gsactivity.Window{}, false
}

// scheduledActivityWindow trả cửa sổ lịch của một hoạt động mà KHÔNG hỏi
// readiness và KHÔNG hỏi director.
//
// selectedActivityWindow là "lượt mà nhân vật này được nhận"; hàm này là "mốc
// lịch đang/vừa chạy của cả máy chủ". Hai câu hỏi khác nhau, và chỗ cần câu thứ
// hai là đường THOÁT: một nhân vật bị bỏ lại trong bản đồ sự kiện sau khi lượt
// của nó bị đánh dấu bỏ qua thì không còn candidate nào, nên mọi task Bạch Hổ
// Đường — kể cả task đi xa phu ra ngoài — đều trả NOT_APPLICABLE và nhân vật
// đứng đó tới hết phiên. Đo trên log 2026-09-07: 54 nhân vật ở map 225 "Đại
// điện" từ 21:52 tới cuối log 22:11, 0 dòng WORLD_MAP_CHANGED from_map_id=225.
//
// Lấy cửa sổ ĐANG chạy trước; không có thì lấy mốc GẦN NHẤT ĐÃ QUA trong ngày,
// vì gói EXIT chỉ cần một occurrence hợp lệ của hôm nay để cầu Lua nhận
// (bot_baihutang.lua ParseOccurrence khoá theo GetLocalDate) — cầu Lua tự trả
// RELEASED/stale_bai_hu_map_requires_coach cho một nhân vật còn sót trong bản đồ.
func (b *Bot) scheduledActivityWindow(activity gsactivity.ActivityID) (gsactivity.Window, bool) {
	if b == nil || b.serverClock == nil {
		return gsactivity.Window{}, false
	}
	clock := b.serverClock.Snapshot(time.Now())
	if !clock.Known || clock.ServerTime.IsZero() {
		return gsactivity.Window{}, false
	}
	windows, err := b.phase7ScheduleWindows(clock.ServerTime)
	if err != nil || len(windows) == 0 {
		return gsactivity.Window{}, false
	}
	if window, found := gsactivity.SelectWindow(windows, clock.ServerTime); found &&
		window.Activity == activity {
		return window, true
	}
	var latest gsactivity.Window
	found := false
	serverDay := clock.ServerTime.YearDay()
	serverYear := clock.ServerTime.Year()
	for _, window := range windows {
		if window.Activity != activity || window.Validate() != nil {
			continue
		}
		if window.DrainAt.After(clock.ServerTime) {
			continue
		}
		// Chỉ mốc của CHÍNH NGÀY HÔM NAY theo giờ máy chủ. Cầu Lua khoá
		// occurrence theo GetLocalDate (bot_baihutang.lua ParseOccurrence), nên
		// một mốc của hôm qua bị từ chối thẳng và nhân vật vẫn kẹt — đưa một
		// occurrence chắc chắn hỏng cho task thoát còn tệ hơn là không đưa gì.
		if window.DrainAt.Year() != serverYear || window.DrainAt.YearDay() != serverDay {
			continue
		}
		if !found || window.DrainAt.After(latest.DrainAt) {
			latest, found = window, true
		}
	}
	return latest, found
}

// personalItemWorkActionable trả về việc CÁ NHÂN còn làm được NGAY: kế hoạch đã
// dựng xong và tài nguyên đã nằm trong túi.
//
// Khác hẳn mọi cổng khác trong tệp này ở một điểm: nó KHÔNG có đáy, và cố ý như
// vậy.
//
// Mọi cổng đo bằng đồng hồ đều đã bị thủng đúng một kiểu: hết hạn thì mở, và vì
// dây chuyền chế đồ thường xuyên chậm hơn hạn nên "hết hạn" trở thành hành vi
// mặc định chứ không phải ngoại lệ. Đo trên log 25/08/2026: cả 144 nhân vật đi
// hết bảy bước của làn sóng tiến trình bằng đúng 120,0 giây một bước, không một
// dòng `personal_progression_wait:complete:current=*` nào trong 28 phút — tức
// cổng làn sóng CHƯA TỪNG chặn ai đi luyện cấp. Kết quả là LiuKang ra bãi với
// 18 viên huyền tinh trong túi và mười món giáp cấp 70 trên người trong khi đã
// lên cấp 80.
//
// Cổng này thì không thủng được vì nó không đếm thời gian: nó đọc thẳng ảnh
// chụp có thẩm quyền của server và tự tắt ngay khi việc xong. Còn huyền tinh
// khớp một bậc cường hoá thì NextEnhancement khác nil; cường hoá xong thì nó
// thành nil. Không có trạng thái "đã chờ đủ lâu nên thôi".
//
// Nó CŨNG không khoá chết được, nhưng lý do nằm ở chỗ khác: nếu việc không chạy
// được vì nhân vật đang đứng ngoài vùng an toàn thì reconcileHomeReturn lấy
// đúng tín hiệu này làm bằng chứng để đưa nhân vật về thôn — xem
// itemWorkStrandedOutsideSafeZone. Hai bên khép thành một vòng kín: còn việc thì
// về chỗ làm được, làm xong thì tín hiệu tắt và cổng mở.
//
// Chỉ nhận bằng chứng ĐỦ THẨM QUYỀN. Ảnh chụp chưa biết thì không chặn: chưa
// biết không phải là bằng chứng còn việc.
func personalItemWorkActionable(snapshot ServerSnapshot) string {
	if !snapshot.Crafting.Meta.Known || !snapshot.Equipment.Meta.Known ||
		!snapshot.Inventory.Meta.Known {
		return ""
	}
	if snapshot.Crafting.NextEnhancement != nil {
		return "enhancement_plan_ready"
	}
	if snapshot.Crafting.NextCrystalExchange != nil {
		return "crystal_exchange_ready"
	}
	if snapshot.Equipment.CanTransferEnhance || snapshotNeedsEnhancementTransfer(snapshot) {
		return "enhancement_transfer_ready"
	}
	if snapshotHasDirectEquipmentUpgrade(snapshot) {
		return "equipment_upgrade_in_bag"
	}
	return ""
}

// botPersonalItemWorkActionable là personalItemWorkActionable cộng thêm vế PHI
// PHONG, vế duy nhất cần biết trạng thái cục bộ của nhân vật chứ không đọc được
// từ ảnh chụp.
//
// Tách làm hai hàm chứ không nhét tất cả vào một: bốn vế đầu là kết luận thuần
// từ ảnh chụp có thẩm quyền và được dùng ở cả nơi không có con trỏ Bot. Vế phi
// phong thì phải so điểm tài phú với mốc đã ghim của lượt gần nhất — xem
// Bot.mantleUpgradeActionable.
func (b *Bot) botPersonalItemWorkActionable(snapshot ServerSnapshot) string {
	if reason := personalItemWorkActionable(snapshot); reason != "" {
		return reason
	}
	if b.mantleUpgradeActionable(snapshot) {
		return "mantle_upgrade_ready"
	}
	return ""
}

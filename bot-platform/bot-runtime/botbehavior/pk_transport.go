package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// [FIX_TALISMAN_VLCT_ALLOWED 2026-09-04] phase7PKActivity liệt kê các hoạt động
// CẤM Càn Khôn Phù theo chủ quyền (04/09/2026): Tống Kim và Bạch Hổ Đường.
// WORLD BOSS (Võ Lâm Cao Thủ) bị LOẠI KHỎI danh sách cấm — thành viên chết hồi
// sinh ở thành được phù lên theo đội trưởng; bản cũ xếp worldboss vào cấm làm
// thành viên chết phải chạy bộ cả map. Truyền Tống Phù vô hạn (Traveler) là
// đường dịch chuyển riêng, không nằm trong chốt này.
func phase7PKActivity(activity gsactivity.ActivityID) bool {
	switch activity {
	case gsactivity.ActivityTongKim, gsactivity.ActivityBachHoDuong:
		return true
	default:
		return false
	}
}

// pkTransportRestricted fences the ordinary follow/QianKun path for every
// accepted or server-owned PK occurrence. Cross-map recovery is handled by the
// event controller through Traveler and the unlimited teleport talisman.
//
// [FIX_TALISMAN_VLCT_ALLOWED 2026-09-04] World boss KHÔNG còn nằm trong chốt
// này (bỏ cả nhánh `worldBoss.OwnsMovement` lẫn ActivityWorldBoss trong
// phase7PKActivity): Càn Khôn Phù được phép ở săn boss Võ Lâm Cao Thủ theo
// chủ quyền chốt 04/09/2026 — thành viên chết hồi sinh rồi phù lên theo đội
// trưởng. Còn cấm: Tống Kim, Bạch Hổ Đường, rally và mọi hoạt động khác.
func (b *Bot) pkTransportRestricted(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.rallyOwnsMovement() {
		return true
	}
	if b.baiHuTang != nil && (b.baiHuTang.TransportRestricted() || b.baiHuTang.ownsActiveOccurrence()) {
		return true
	}
	if b.tongKim != nil && b.tongKim.Active() {
		return true
	}
	if b.activityDirector == nil {
		return false
	}
	state := b.activityDirector.Snapshot()
	if state.HasBinding && phase7PKActivity(state.Binding.Activity) &&
		state.Gate.OwnsActivity() && b.activityBindingReadinessAccepted(state.Binding) {
		return true
	}
	return state.HasCandidate && phase7PKActivity(state.Candidate.Activity) &&
		b.activityOccurrenceAccepted(state.Candidate)
}

// pkRegroupDestinationMap returns only map-template IDs owned by a native
// event controller. TeamState.LeaderMapID is a SubWorld ID and must never be
// passed to Traveler as a template destination.
func (b *Bot) pkRegroupDestinationMap(now time.Time) (int32, bool) {
	if b == nil || b.world == nil {
		return 0, false
	}
	if b.worldBoss != nil && b.worldBoss.OwnsMovement(now) && b.worldBoss.spawn.MapID > 0 {
		return b.worldBoss.spawn.MapID, true
	}
	if b.tongKim != nil {
		if mapID, ok := b.tongKim.CombatMapID(); ok {
			return mapID, true
		}
	}
	if rally := ProcessRally(); rally != nil && rally.Enabled() {
		state := rally.Snapshot("")
		if state.Active && state.MapID > 0 && state.Generation != 0 &&
			b.rallyAcceptedGeneration == state.Generation &&
			processRallyDecisionAccepted(b.role, state.Generation) {
			return state.MapID, true
		}
	}
	return 0, false
}

// [FIX_TALISMAN_FIGHT_OFF 2026-09-04] CỔNG "PHẢI RA KHỎI TRẠNG THÁI CHIẾN ĐẤU
// MỚI NIỆM PHÙ" — viết lại từ FIX_TALISMAN_FIGHTMODE của lượt trước.
//
// Luật server (đã kiểm nguyên văn, item/class/qiankunfu.lua):
//
//	:11  tbItem.nTime = 10                       -- niệm 10 giây
//	:65-79 tbEvent = { emEVENT_MOVE, emEVENT_ATTACK, emEVENT_SITE, emEVENT_USEITEM,
//	                   emEVENT_ARRANGEITEM, emEVENT_DROPITEM, emEVENT_SENDMAIL,
//	                   emEVENT_TRADE, emEVENT_CHANGEFIGHTSTATE, emEVENT_CLIENTCOMMAND,
//	                   emEVENT_LOGOUT, emEVENT_DEATH, emEVENT_ATTACKED }
//	:80-83 if (0 == pPlayer.nFightState) then DoSelectMember(...) return 0; end
//	       -- NGOÀI trạng thái chiến đấu thì đi TỨC THÌ, không niệm giây nào
//	:84   GeneralProcess:StartProcess(..., self.nTime * Env.GAME_FPS, ..., tbEvent)
//
// item/class/chuansongfu.lua nTime = 5, cùng cơ chế (Truyền Tống Phù của
// Traveler) — nên cổng này phải gắn cho CẢ hai đường, không riêng Càn Khôn Phù.
//
// BA KHIẾM KHUYẾT CỦA BẢN TRƯỚC, ĐÃ SỬA:
//
//  1. Fail-OPEN khi chưa biết cờ (`!known || !HasFightMode` ⇒ cho qua). Gói sync
//     đầy đủ của chính mình thiếu khá thường xuyên (801 lần mount_state_unknown
//     trên cùng bộ log), nên "chưa biết" là trạng thái hay gặp chứ không hiếm.
//     Nay FAIL-CLOSED: chưa biết thì coi như đang đánh.
//
//  2. Chỉ NGỒI CHỜ cờ tự tắt. Không có đường nào trong engine tự tắt
//     m_FightMode của người chơi theo thời gian — census SetFightMode trên toàn
//     old_src chỉ có 5 đường: Lua me.SetFightState (kluaplayer.cpp:11530), hồi
//     sinh (kplayer.cpp:3487), Hồi Thành (kplayer.cpp:3463), nạp DB
//     (kplayerdbfuns.cpp:1328), khôi phục bàn giao GS (kplayer.cpp:4288). Hai
//     chỗ còn lại (kprotocolmgr.cpp:2447, :2510) là handler PHÍA CLIENT đọc cờ
//     0x08 của gói PLAYER_SYNC, tức nhận chứ không phát. Nay bot TỰ GỬI
//     FIGHT_OFF qua cầu bot_selfdefense.lua rồi mới niệm — và vì lúc đó
//     nFightState đã về 0 nên phù đi TỨC THÌ theo nhánh :80-83, không còn 10
//     giây nào để mà bị huỷ.
//
//  3. Đáy 60 giây bằng ĐỒNG HỒ (CLAUDE.md §5.6: cổng đo bằng đồng hồ luôn
//     thủng). Hết 60 giây là cổng tự mở lại giữa lúc đang đánh — đúng cái vòng
//     phù-về-thôn-rồi-phù-lên mà nó sinh ra để chặn. Nay đáy đếm SỐ LẦN ĐÃ THỬ:
//     gửi đủ teleportFightOffMaxAttempts lần mà server vẫn báo còn cờ thì thôi
//     chặn, nhường cho nhịp lùi của từng luồng.
const (
	// teleportFightOffMaxAttempts là ĐÁY của cổng: hết ngần này lần gửi
	// FIGHT_OFF mà server vẫn chưa hạ cờ thì không chặn nữa. Đáy đếm việc, không
	// đếm thời gian, nên nó không tự mở ra khi bot đang bị đánh liên tục.
	teleportFightOffMaxAttempts = 5
	// teleportFightOffRetryGap giãn hai lần gửi của CÙNG một nhân vật. Cổng
	// fightStateSendSlotAvailable (200 ms) đã giãn theo toàn tiến trình; cái này
	// là để chờ gói PLAYER_SYNC xác nhận trước khi gửi lại.
	teleportFightOffRetryGap = 3 * time.Second
)

// teleportFightStateGate giữ tiến độ của cổng cho MỘT đường niệm phù. Bot và
// Traveler mỗi bên một bản, nhưng dùng chung đúng một hàm quyết định — một sự
// thật một hàm (CLAUDE.md §5.2).
type teleportFightStateGate struct {
	attempts int
	lastAt   time.Time
}

// blocks trả true khi CHƯA được niệm phù. Nó cũng là nơi GỬI FIGHT_OFF, vì câu
// hỏi "còn cờ không" và việc "hạ cờ xuống" là cùng một việc: tách ra hai nơi thì
// lại thành hai thước đo cho một sự thật.
func (g *teleportFightStateGate) blocks(now time.Time, world *gsworld.World, send Sender,
	log *botlog.Logger, enabled bool, reason string) bool {

	if g == nil || world == nil {
		return false
	}
	self, known := world.Self()
	if known && self.HasFightMode && !self.FightMode {
		g.attempts = 0
		g.lastAt = time.Time{}
		return false
	}
	// Từ đây: hoặc server báo ĐANG có cờ, hoặc bot chưa biết. Cả hai đều xử như
	// đang đánh (fail-closed), và cả hai đều thoát ra bằng cùng một việc: gửi
	// FIGHT_OFF. Gói đó buộc server phát lại PLAYER_SYNC nên nó cũng chính là
	// đường TỰ XIN LẠI DỮ LIỆU mà CLAUDE.md §5.3 đòi cho mọi cổng chờ dữ liệu.
	if g.attempts >= teleportFightOffMaxAttempts {
		return false
	}
	if !enabled || send == nil {
		return false
	}
	if !g.lastAt.IsZero() && now.Sub(g.lastAt) < teleportFightOffRetryGap {
		return true
	}
	if !fightStateSendSlotAvailable(now) {
		return true
	}
	packet, err := gsscript.BuildSelfDefenseFightState(false, reason)
	if err != nil {
		if log != nil {
			log.Error("TELEPORT_FIGHT_OFF_BUILD_FAIL", "reason", reason, "error", err)
		}
		return false
	}
	if err := send.Send(packet); err != nil {
		if SendThrottled(err) {
			return true
		}
		if log != nil {
			log.Error("TELEPORT_FIGHT_OFF_SEND_FAIL", "reason", reason, "error", err)
		}
		return true
	}
	g.attempts++
	g.lastAt = now
	if log != nil {
		log.Event("TELEPORT_FIGHT_OFF_SENT", "reason", reason,
			"attempt", g.attempts, "fight_mode_known", known && self.HasFightMode,
			"outbound", true)
	}
	return true
}

func (b *Bot) fightStateBlocksTeleport(now time.Time) bool {
	if b == nil {
		return false
	}
	return b.teleportFightState.blocks(now, b.world, b.send, b.log,
		b.config.CombatShadow, "teleport")
}

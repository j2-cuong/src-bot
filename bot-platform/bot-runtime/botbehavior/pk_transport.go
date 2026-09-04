package botbehavior

import (
	"math"
	"strconv"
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

// [FIX_EVENT_OWNS_PK_MODE 2026-09-05] pkModeOwnedByEvent trả lời: chế độ PK
// của nhân vật này ĐANG do một bộ điều khiển sự kiện làm chủ hay không.
//
// Vì sao phải có: chế độ PK trong sự kiện là do SERVER đặt và server CẤM đổi
// (CLAUDE.md §6.15, đã kiểm nguyên văn script):
//
//	mission/battle/mission.lua:308-309  JoinPlayer -> ép emKPK_STATE_CAMP,
//	                                    nForbidChangePK = 1
//	pvp/baihutang_gs.lua:130-140        ProcessFightStart -> ép TONG/UNION
//
// và phía engine, m_bForbidClientChangePKFlag làm mọi gói đổi chế độ của client
// thành vô nghĩa (kprotocolmgr.cpp:4588 c2sPKApplyChangeNormalFlag).
//
// Nhưng selfDefenseController vẫn giữ đường riêng của nó: mỗi lượt đánh trả gửi
// PK Bang, và khi lượt đó hết hạn thì stepPKRestore gửi PK Luyện Công KÈM
// sendRetaliationFightState(false) — tức HẠ CỜ CHIẾN ĐẤU giữa chiến trường.
// Hai hậu quả, cả hai đều là luật của engine chứ không phải suy đoán:
//
//	knpcrelation.cpp:275  m_FightMode == 0 ở BẤT KỲ bên nào -> không phải địch
//	knpcrelation.cpp:464  m_nPKFlag == PRACTISE            -> không phải địch
//
// Nghĩa là nhân vật vừa không đánh được ai, vừa không ai đánh được nó.
//
// Đo trên log 04/09/2026, cửa sổ trận Tống Kim 21:00-21:11 (map 1638):
//
//	SELF_DEFENSE_RETALIATION_PK_SENT  1.852 gói cho 631 lượt đánh trả (~3/lượt)
//	SELF_DEFENSE_PK_RESTORE_SENT        342 gói TRẢ VỀ LUYỆN CÔNG giữa trận
//	SELF_DEFENSE_FIGHT_STATE_SENT       218 gói
//
// HoắcĐô (char_id ae97a334633a) là ví dụ nguyên văn: từ 21:02:48 tới 21:03:45
// nó bắn ĐÚNG 2 đòn và gửi 8 gói đổi chế độ PK. Đúng báo cáo vận hành "tôi pk
// chết HoắcĐô lúc 21h03p14 mà nó không đánh lại".
//
// Chủ sở hữu đúng đã có sẵn và làm đúng luật: TongKimController.
// battlefieldPKModeDue giữ CAMP suốt trận rồi trả PRACTICE sau mốc 185 giây,
// và BaiHuTang/WorldBoss có đường tương đương. Hàm này chỉ nói cho self-defense
// biết hãy đứng ngoài — một sự thật, một chủ sở hữu (CLAUDE.md §5.2).
func (b *Bot) pkModeOwnedByEvent() bool {
	if b == nil {
		return false
	}
	if b.tongKim != nil && b.tongKim.Active() {
		return true
	}
	if b.baiHuTang != nil && b.baiHuTang.ownsActiveOccurrence() {
		return true
	}
	if b.activityDirector == nil {
		return false
	}
	state := b.activityDirector.Snapshot()
	return state.HasBinding && state.Gate == gsactivity.GateEventActive &&
		b.activityBindingReadinessAccepted(state.Binding)
}

// [FIX_COMBAT_FIGHT_STATE 2026-09-05] HAI ĐÁY CHO ĐƯỜNG BẬT CỜ CHỦ ĐỘNG, và
// đáy quan trọng hơn là đáy ĐẾM VIỆC chứ không phải đáy đếm thời gian.
//
// Vì sao đếm việc là đúng ở đây: cờ rút vũ khí KHÔNG tự tắt theo thời gian.
// Census SetFightMode trên toàn old_src chỉ có 5 đường và không đường nào là
// hẹn giờ (xem khối FIX_TALISMAN_FIGHT_OFF ở trên). Nghĩa là một nhân vật chỉ
// cần bật cờ MỘT LẦN cho mỗi lần sống — sau đó server giữ nguyên. Một cổng đo
// bằng đồng hồ ở đây sẽ biến thành đường gửi định kỳ vĩnh viễn, đúng cái bẫy
// CLAUDE.md §5.6.
//
// Tính theo §4 (nhân với 300, không nhân với 1): với trần 3 lần cho mỗi lượt
// sống, cả hạm đội 300 nhân vật sinh tối đa 900 gói cho một vòng hồi sinh
// toàn bộ, chứ không phải một dòng chảy liên tục. Cổng toàn tiến trình
// fightStateSendSlotAvailable (200 ms) vẫn kẹp đỉnh ở 5 gói/giây.
const (
	// combatFightStateRetryGap giãn hai lần thử của CÙNG một nhân vật, đủ rộng
	// để gói PLAYER_SYNC quay về xác nhận (vòng đồng bộ npc theo region đo được
	// 2-10 giây trên bộ log này) trước khi tiêu một lần thử nữa.
	combatFightStateRetryGap = 15 * time.Second
	// combatFightStateMaxAttempts là ĐÁY THẬT: hết ngần này lần trong cùng một
	// lượt sống mà server vẫn không xác nhận cờ thì thôi, đừng gửi nữa. Bộ đếm
	// nạp lại khi combat generation đổi — tức khi nhân vật chết và sống lại,
	// đúng lúc engine thật sự đặt lại cờ (kplayer.cpp:3487).
	combatFightStateMaxAttempts = 3
)

// [FIX_COMBAT_FIGHT_STATE 2026-09-05] ensureCombatFightState bật cờ rút vũ khí
// TRƯỚC khi ra đòn, không chỉ khi đang bị đánh.
//
// ĐÂY LÀ CÂU TRẢ LỜI CHO "BOT KHÔNG ĐÁNH QUÁI" VÀ CHO 4.581 LƯỢT RA CHIÊU BỊ
// SERVER NUỐT IM LẶNG.
//
// Luật engine, nguyên văn (knpc.cpp:2666, KNpc::DoSkill nhánh IsPlayer):
//
//	if (!m_FightMode && !spSkill->PeaceCanUse())
//		return;
//
// Không phát s2c_skillcast, không gửi mã lỗi — bản _SERVER của macro báo lỗi là
// nhánh im lặng (kfightskillsetting.h:26-33). Phía bot đó đúng là
// COMBAT_CAST_TERMINAL terminal=TIMEOUT reason=receipt_timeout failure=0.
//
// Số đo trên log 04/09/2026, cắt theo cờ của CHÍNH bot tại lượt ra đòn:
//
//	fight_mode=1  (bot biết cờ đã bật) : 983 nhận / 171 mất -> 85,2% vào đòn
//	fight_mode=-1 (bot chưa biết cờ)   : 6.714 / 4.410      -> 60,4% vào đòn
//
// và nhánh -1 chiếm 11.124/12.278 lượt (91%). Không một lượt nào quan sát được
// fight_mode=0: bot hoặc thấy cờ đã bật, hoặc không thấy gì cả.
//
// Đường bật cờ ĐÃ CÓ và đã được kiểm chứng — selfDefenseController dùng nó mỗi
// lượt đánh trả (sendRetaliationFightState) — nhưng nó chỉ chạy khi bot BỊ
// ĐÁNH. Nhân vật chủ động đánh quái trên bãi luyện, hay đi tuyến Tống Kim, thì
// không có đường nào bật cờ cho mình.
//
// Không có gói c2s nào đặt m_FightMode: census SetFightMode trên toàn old_src
// chỉ có 5 đường và đường duy nhất do client kích hoạt là Lua me.SetFightState
// (kluaplayer.cpp:11530). Vì vậy phải đi qua cầu bot_selfdefense.lua, và vì vậy
// phải chịu đủ ba lớp tiết chế của §4: dedup theo ẢNH CHỤP (server nói đã bật
// thì không gửi), giãn cách theo NGƯỜI (combatFightStateRetryGap), và cổng
// TOÀN TIẾN TRÌNH (fightStateSendSlotAvailable, 200 ms).
//
// Fail-CLOSED có chủ đích ở nhánh "chưa biết cờ": gói FIGHT_ON buộc server phát
// lại PLAYER_SYNC, nên chính nó là đường TỰ XIN LẠI DỮ LIỆU mà CLAUDE.md §5.3
// đòi cho mọi cổng chờ dữ liệu. Đây là lý do nhánh -1 không phải là một vòng
// chờ kín.
func (b *Bot) ensureCombatFightState(now time.Time) {
	if b == nil || b.send == nil || b.world == nil || !b.config.CombatShadow {
		return
	}
	// Chết đi sống lại là một LƯỢT SỐNG mới: engine đặt lại cờ ở
	// KPlayer::Revive (kplayer.cpp:3487), nên ngân sách cũng nạp lại.
	if generation := b.world.CombatGeneration(); generation != b.combatFightStateGeneration {
		b.combatFightStateGeneration = generation
		b.combatFightStateAttempts = 0
		b.combatFightStateAt = time.Time{}
	}
	// Server đã xác nhận cờ đang bật: không gửi gì cả. Đây là dedup mạnh nhất
	// và nó là lý do đường này không sinh tải ở trạng thái bình thường.
	if self, known := b.world.Self(); known && self.HasFightMode && self.FightMode {
		b.combatFightStateAttempts = 0
		b.combatFightStateAt = time.Time{}
		return
	}
	if b.combatFightStateAttempts >= combatFightStateMaxAttempts {
		return
	}
	if !b.combatFightStateAt.IsZero() && now.Sub(b.combatFightStateAt) < combatFightStateRetryGap {
		return
	}
	if !fightStateSendSlotAvailable(now) {
		return
	}
	packet, err := gsscript.BuildSelfDefenseFightState(true, "combat_engage")
	if err != nil {
		b.log.Error("COMBAT_FIGHT_STATE_BUILD_FAIL", "error", err)
		return
	}
	if err := b.send.Send(packet); err != nil {
		if !SendThrottled(err) {
			b.log.Error("COMBAT_FIGHT_STATE_SEND_FAIL", "error", err)
		}
		return
	}
	b.combatFightStateAt = now
	b.combatFightStateAttempts++
	b.log.Event("COMBAT_FIGHT_STATE_SENT", "reason", "combat_engage",
		"attempt", b.combatFightStateAttempts,
		"combat_generation", b.combatFightStateGeneration, "outbound", true)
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

// [FIX_PK_TRACE 2026-09-04] pkTraceFields chụp TOÀN BỘ trạng thái mà engine
// dùng để trả lời "nhân vật này đánh được / bị đánh được không", để mọi sự kiện
// liên quan tới PK đều mang cùng một bộ trường.
//
// Vì sao cần: điều tra 04/09/2026 đứng lại ở chỗ không giải thích được vì sao
// CÙNG một tổ đội, cùng map, cùng giây, có nhân vật vào 86% số đòn còn nhân vật
// khác vào 0% (TiêuPhong 290/340 vs ĐoànDự 0/89). Log cũ không mang theo trạng
// thái nào của engine tại thời điểm ra đòn, nên chỉ suy đoán được.
//
// Ba cổng của engine, theo đúng thứ tự chúng chặn (knpcrelation.cpp fnEnemy):
//
//	:249 npcTag.m_nDefenseState > 0     -> miễn nhiễm hoàn toàn
//	:275 m_FightMode == 0 || m_bProtected ở BẤT KỲ bên nào -> không phải địch
//	:464 m_nPKFlag == PRACTISE          -> không phải địch (nhánh người-vs-người)
//
// và cổng ra chiêu knpcskill.cpp:1449 / knpc.cpp:2666 DoSkill:
// m_FightMode || PeaceCanUse. Bản _SERVER của macro báo lỗi là nhánh IM LẶNG
// (kfightskillsetting.h:26-33) nên server nuốt gói mà không trả mã lỗi — đó
// chính là receipt_timeout với failure=0.
//
// -1 nghĩa là BOT CHƯA BIẾT, không phải bằng 0. Phân biệt hai cái này là mục
// đích chính của bộ trường: log 04/09 có fight_mode chưa biết ở 4.683/4.742 mẫu
// BOT_STATS, và mọi cổng dựa vào cờ đó đều đang đoán.
func pkTraceFields(world *gsworld.World) []any {
	fightMode, pkMode := -1, -1
	protected := false
	selfID := uint32(0)
	mapID := int32(0)
	if world != nil {
		mapID = world.MapTemplateID()
		selfID = world.SelfID()
		if self, known := world.Self(); known {
			if self.HasFightMode {
				fightMode = 0
				if self.FightMode {
					fightMode = 1
				}
			}
			if self.HasPKMode {
				pkMode = int(self.PKMode)
			}
			protected = self.Protected
		}
	}
	return []any{
		"self_npc_id", selfID,
		"map_id", mapID,
		"fight_mode", fightMode,
		"pk_mode", pkMode,
		"protected", protected,
	}
}

// [FIX_PK_TRACE 2026-09-04] tracePKState ghi MỘT dòng mỗi khi trạng thái PK
// của chính bot ĐỔI — không ghi theo nhịp.
//
// Vì sao theo SƯỜN chứ không theo MỨC: đây đúng là cái bẫy đã tạo ra 182.503
// dòng SKILL_ALLOC_GUARD_SUMMARY trong 45 phút (CLAUDE.md §4). Ghi theo mức thì
// 300 bot × mỗi nhịp = lụt log; ghi theo sườn thì mỗi nhân vật chỉ tốn một dòng
// cho mỗi lần cờ thật sự đổi, và số lần đổi chính là thứ cần đo.
//
// Trường "chưa biết" (-1) cũng là một trạng thái và cũng sinh sườn: chuyển từ
// -1 sang 0 hoặc 1 là lúc bot LẦN ĐẦU nhìn thấy cờ của chính mình, và trên log
// 04/09/2026 điều đó gần như không xảy ra (4.683/4.742 mẫu vẫn là -1). Nếu lượt
// chạy tới cũng vậy thì chính dòng này là bằng chứng.
// pkTraceMinGap là ĐÁY THỜI GIAN giữa hai dòng PK_TRACE_STATE của cùng một
// nhân vật.
//
// Vì sao cần dù đã ghi theo sườn: pkTraceFields trả -1 khi World.Self() chưa
// biết, mà cờ hasSelf CÓ thể tắt/bật lại (tracker.go:428-429, :491). Một nhân
// vật nhấp nháy -1 ↔ 0 sẽ sinh sườn mỗi nhịp — đúng khuôn đã tạo ra 182.503
// dòng SKILL_ALLOC_GUARD_SUMMARY vì tiết chế theo "lý do có đổi không" trong
// khi hai lý do thay nhau nhấp nháy.
//
// Cách chốt đúng theo CLAUDE.md §4: tiết chế theo THỜI GIAN, và đính kèm bộ
// đếm số lần đổi (changes) để không mất tín hiệu — nhìn changes nhảy vọt giữa
// hai dòng là biết đang nhấp nháy.
const pkTraceMinGap = 5 * time.Second

func (b *Bot) tracePKState(now time.Time) {
	if b == nil || b.log == nil || b.world == nil {
		return
	}
	fields := pkTraceFields(b.world)
	fightMode, _ := fields[5].(int)
	pkMode, _ := fields[7].(int)
	protected, _ := fields[9].(bool)
	mapID, _ := fields[3].(int32)
	signature := [4]int{fightMode, pkMode, int(mapID), 0}
	if protected {
		signature[3] = 1
	}
	if b.pkTraceKnown && b.pkTraceSignature == signature {
		return
	}
	activity := gsactivity.ActivityID("")
	if b.activityDirector != nil {
		activity = b.activityDirector.Snapshot().Activity
	}
	previousFight, previousPK := -1, -1
	if b.pkTraceKnown {
		previousFight = b.pkTraceSignature[0]
		previousPK = b.pkTraceSignature[1]
	}
	b.pkTraceSignature = signature
	b.pkTraceKnown = true
	b.pkTraceChanges++
	// Đáy thời gian: đổi thì vẫn GHI NHẬN vào bộ đếm ở trên, nhưng chỉ IN ra
	// khi đã đủ giãn cách. Dòng in kế tiếp mang changes đã cộng dồn nên số lần
	// nhấp nháy không bị mất.
	if !b.pkTraceAt.IsZero() && now.Sub(b.pkTraceAt) < pkTraceMinGap {
		return
	}
	b.pkTraceAt = now
	b.log.Event("PK_TRACE_STATE", append([]any{
		"previous_fight_mode", previousFight,
		"previous_pk_mode", previousPK,
		"changes", b.pkTraceChanges,
		"activity", activity,
		"in_team", b.team != nil && b.team.TeamID() != 0,
	}, fields...)...)
}

// [FIX_WORLD_SCAN_TRACE 2026-09-04] worldScanInterval là nhịp ghi
// WORLD_ENEMY_SCAN — ảnh chụp "quanh tôi có gì" của MỖI nhân vật.
//
// 5 giây: đủ dày để dựng lại diễn biến một pha giao tranh (nhịp đồng bộ npc
// của server là 13-15 giây cho một vòng region, nên 5 giây đã bắt được mọi
// lần bảng thay đổi), và 300 bot ra khoảng 60 dòng/giây cho cả hạm đội.
//
// Đây là dòng log ĐẮT NHẤT trong bộ này và nó cố ý như vậy: bốn vòng điều tra
// liên tiếp bế tắc vì không có dòng nào trả lời được "lúc đó nó CÓ nhìn thấy
// địch không", nên mọi kết luận đều phải suy từ bảng đếm gạch ứng viên.
const worldScanInterval = 5 * time.Second

// worldScanNeighbours là số ứng viên gần nhất được in chi tiết từng người.
const worldScanNeighbours = 3

// traceWorldScan ghi ảnh chụp thế giới quanh bot: đếm theo loại, và chi tiết
// ba thực thể gần nhất kèm ĐỦ các cờ mà engine dùng để quyết định địch/ta.
//
// Trả lời thẳng bốn câu hỏi đã phải đoán suốt bốn vòng:
//
//   - "quét được npc hay không"      -> entities / npcs / players
//   - "có thấy địch không"           -> n<i>_kind, n<i>_camp, n<i>_dist
//   - "thấy người bật pk hay không"  -> players_pk_on, n<i>_pk
//   - "nó ở trạng thái nào"          -> n<i>_fight, n<i>_prot, n<i>_dead
//
// Cờ của TỪNG người xung quanh quan trọng ngang cờ của chính mình: fnEnemy
// (knpcrelation.cpp:275) đòi m_FightMode != 0 ở CẢ HAI bên, nên một hạm đội mà
// mọi người xung quanh đều fight=0 thì không ai đánh được ai, và điều đó chỉ
// nhìn thấy khi log cả hai phía.
func (b *Bot) traceWorldScan(now time.Time) {
	if b == nil || b.log == nil || b.world == nil {
		return
	}
	if !b.worldScanAt.IsZero() && now.Sub(b.worldScanAt) < worldScanInterval {
		return
	}
	b.worldScanAt = now
	self, selfKnown := b.world.Self()
	entities := b.world.Entities()
	players, npcs, dead, protected, pkOn, fightOn, fightKnown := 0, 0, 0, 0, 0, 0, 0
	type neighbour struct {
		entity   gsworld.Entity
		distance int64
	}
	nearest := make([]neighbour, 0, worldScanNeighbours+1)
	for _, entity := range entities {
		if entity.ID == 0 || entity.ID == self.ID {
			continue
		}
		if entity.Kind == 1 {
			players++
			if entity.HasPKMode && entity.PKMode != 0 {
				pkOn++
			}
			if entity.HasFightMode {
				fightKnown++
				if entity.FightMode {
					fightOn++
				}
			}
		} else {
			npcs++
		}
		if entity.Dead {
			dead++
		}
		if entity.Protected {
			protected++
		}
		if !selfKnown {
			continue
		}
		dx := int64(entity.Position.X) - int64(self.Position.X)
		dy := int64(entity.Position.Y) - int64(self.Position.Y)
		candidate := neighbour{entity: entity, distance: dx*dx + dy*dy}
		inserted := false
		for index := range nearest {
			if candidate.distance < nearest[index].distance {
				nearest = append(nearest, neighbour{})
				copy(nearest[index+1:], nearest[index:])
				nearest[index] = candidate
				inserted = true
				break
			}
		}
		if !inserted {
			nearest = append(nearest, candidate)
		}
		if len(nearest) > worldScanNeighbours {
			nearest = nearest[:worldScanNeighbours]
		}
	}
	fields := []any{
		"entities", len(entities),
		"players", players,
		"npcs", npcs,
		"dead", dead,
		"protected_n", protected,
		// Ba cột này là câu trả lời cho "thấy người bật pk hay không". Chú ý
		// fight_known: bằng 0 nghĩa là bot KHÔNG BIẾT cờ của bất kỳ ai, khác
		// hẳn "biết và tất cả đều tắt".
		"players_pk_on", pkOn,
		"players_fight_on", fightOn,
		"players_fight_known", fightKnown,
		"self_known", selfKnown,
		"self_x", self.Position.X,
		"self_y", self.Position.Y,
	}
	for index := 0; index < worldScanNeighbours; index++ {
		prefix := "n" + strconv.Itoa(index+1) + "_"
		if index >= len(nearest) {
			fields = append(fields, prefix+"id", 0)
			continue
		}
		entity := nearest[index].entity
		pkMode, fightMode := -1, -1
		if entity.HasPKMode {
			pkMode = int(entity.PKMode)
		}
		if entity.HasFightMode {
			fightMode = 0
			if entity.FightMode {
				fightMode = 1
			}
		}
		fields = append(fields,
			prefix+"id", entity.ID,
			prefix+"kind", entity.Kind,
			prefix+"dist", isqrt(nearest[index].distance),
			prefix+"camp", entity.CurrentCamp,
			prefix+"pk", pkMode,
			prefix+"fight", fightMode,
			prefix+"prot", entity.Protected,
			prefix+"dead", entity.Dead,
			prefix+"life", entity.LifePermille,
			prefix+"age_ms", ageMilliseconds(now, entity.ObservedAt),
		)
	}
	b.log.Event("WORLD_ENEMY_SCAN", append(fields, pkTraceFields(b.world)...)...)
}

// [FIX_WORLD_SCAN_TRACE 2026-09-04] enemySightFields là bản GỌN của
// traceWorldScan, để đính vào các sự kiện DI CHUYỂN mà không thêm dòng log nào.
//
// Câu hỏi nó trả lời: "lúc đang chạy tuyến, nó CÓ nhìn thấy địch không, và nếu
// có thì người gần nhất đang ở trạng thái nào". Trước đây TONG_KIM_LANE_ADVANCE
// chỉ nói bot đi tới điểm nào — 1.838 dòng như vậy trên log 04/09 mà không một
// dòng nào cho biết quanh đó có ai.
//
// "Địch" ở đây là ƯỚC LƯỢNG PHÍA BOT: người chơi khác doanh trại hiện tại. Quan
// hệ địch thật do server quyết (fnEnemy), nhưng chính vì thế mà cần cả hai số:
// bot THẤY bao nhiêu người khác phe, và trong số đó bao nhiêu người thật sự
// đánh được — lệch nhau ở đâu là lỗi ở đó.
func enemySightFields(world *gsworld.World) []any {
	seen, sameCamp := 0, 0
	nearestID := uint32(0)
	nearestDistance := int64(-1)
	nearestPK, nearestFight := -1, -1
	nearestProtected, nearestDead := false, false
	if world == nil {
		return []any{"enemy_seen", 0, "allies_seen", 0, "enemy_id", uint32(0),
			"enemy_dist", int64(-1), "enemy_pk", -1, "enemy_fight", -1,
			"enemy_prot", false, "enemy_dead", false}
	}
	self, selfKnown := world.Self()
	if selfKnown {
		for _, entity := range world.Entities() {
			if entity.ID == 0 || entity.ID == self.ID || entity.Kind != 1 {
				continue
			}
			if entity.HasCurrentCamp && self.HasCurrentCamp &&
				entity.CurrentCamp == self.CurrentCamp {
				sameCamp++
				continue
			}
			seen++
			dx := int64(entity.Position.X) - int64(self.Position.X)
			dy := int64(entity.Position.Y) - int64(self.Position.Y)
			distance := dx*dx + dy*dy
			if nearestDistance >= 0 && distance >= nearestDistance {
				continue
			}
			nearestDistance = distance
			nearestID = entity.ID
			nearestProtected = entity.Protected
			nearestDead = entity.Dead
			nearestPK, nearestFight = -1, -1
			if entity.HasPKMode {
				nearestPK = int(entity.PKMode)
			}
			if entity.HasFightMode {
				nearestFight = 0
				if entity.FightMode {
					nearestFight = 1
				}
			}
		}
	}
	distance := int64(-1)
	if nearestDistance >= 0 {
		distance = isqrt(nearestDistance)
	}
	return []any{
		"enemy_seen", seen,
		"allies_seen", sameCamp,
		"enemy_id", nearestID,
		"enemy_dist", distance,
		"enemy_pk", nearestPK,
		"enemy_fight", nearestFight,
		"enemy_prot", nearestProtected,
		"enemy_dead", nearestDead,
	}
}

// isqrt trả căn bậc hai nguyên của bình phương khoảng cách, để log in ra MPS
// thay vì một con số bình phương khó đọc.
func isqrt(square int64) int64 {
	if square <= 0 {
		return 0
	}
	root := int64(math.Sqrt(float64(square)))
	return root
}

// ageMilliseconds trả tuổi của một quan sát; -1 khi chưa từng quan sát được.
func ageMilliseconds(now, observedAt time.Time) int64 {
	if observedAt.IsZero() {
		return -1
	}
	return now.Sub(observedAt).Milliseconds()
}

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

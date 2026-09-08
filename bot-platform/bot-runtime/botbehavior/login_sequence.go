package botbehavior

import (
	"strings"
	"time"
)

// loginSequence là TRÌNH TỰ KIỂM TRA khi một nhân vật online, đúng nguyên tắc
// vận hành đã chốt:
//
//	(1) state vĩnh viễn — thiếu gì làm cái đó (hồ sơ login đã có sẵn bằng chứng)
//	(2) tộc — tộc trưởng chưa có tộc thì lập; thành viên chưa có tên thì xin vào
//	    (kèm hảo hữu); xong thì update DB bảng tộc/bang
//	(3) bang — chỉ tộc trưởng mới check/đề nghị vào bang
//	(4) dữ liệu NGÀY — quyết định state nào được kích hoạt hôm nay; chỉ update
//	    DB SAU khi hành động hoàn thành (hook tại từng điểm hoàn thành)
//	(5) dữ liệu GIỜ — chu kỳ 3 tiếng kể từ lần ghi đầu trong ngày, KHÔNG chạy
//	    trong cửa sổ sự kiện
//
// Việc THỰC THI (lập tộc, xin ấn, mặc đồ, chế đồ...) vẫn thuộc về các FSM đã
// chạy ổn định: onboarder, organizer, scheduler. loginSequence chỉ đọc bằng
// chứng, ghi DB, và ghi log để vận hành nhìn thấy thứ tự quyết định.
type loginSequenceState struct {
	hydratedDay         string
	initialized         bool
	lastRosterSync      time.Time
	lastMaintenanceLog  time.Time
	lastHydrateErrorLog time.Time
	lastLevelSeen       int32
	// lastChainBlockLog giữ nhịp log LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED:
	// chuỗi theo giờ bị chặn là trạng thái kéo dài hàng chục phút, in mỗi nhịp
	// là lụt log (bài học SKILL_ALLOC_GUARD_SUMMARY).
	lastChainBlockLog time.Time
	// [FIX_INVENTORY_PROOF_FLOOR 2026-09-08] Mốc bắt đầu chờ ảnh chụp hành
	// trang/trang bị đủ trường, để cổng bằng chứng có đáy thay vì chờ vô hạn.
	inventoryProofWaitSince time.Time
}

const loginSequenceRosterSyncInterval = 5 * time.Minute

// Observe chạy mỗi nhịp Tick sau khi có snapshot. Các bước chỉ log/ghi MỘT
// lần mỗi phiên hoặc khi có thay đổi, không gửi gói game.
func (state *loginSequenceState) Observe(b *Bot, snapshot ServerSnapshot, now time.Time) {
	if b == nil || state == nil || !b.loginReady || b.role == "" {
		return
	}
	store := gameStateStore()
	if store == nil {
		return
	}

	// ---- (4) hydrate dữ liệu NGÀY của role từ DB đúng MỘT lần mỗi ngày ----
	day := b.gameStateDay(now)
	if day != "" && state.hydratedDay != day {
		gameStateSetDayProvider(b)
		if gameStateHydrateDaily(b.role, day) {
			state.hydratedDay = day
		} else if state.lastHydrateErrorLog.IsZero() || now.Sub(state.lastHydrateErrorLog) >= 5*time.Minute {
			state.lastHydrateErrorLog = now
			b.log.Event("LOGIN_SEQUENCE_DAILY_HYDRATE_FAILED", "day", day,
				"retry", "next_tick")
		}
	}

	// ---- (1) state vĩnh viễn: đối chiếu bằng chứng hồ sơ login với DB ----
	state.reconcilePermanent(b, snapshot, now)

	// ---- (2)(3) tộc / bang: phản chiếu roster vào DB (throttle) ----
	if state.lastRosterSync.IsZero() || now.Sub(state.lastRosterSync) >= loginSequenceRosterSyncInterval {
		if gameStateSyncOrganizationFromSnapshot(b.role, snapshot) {
			state.lastRosterSync = now
		} else if state.lastRosterSync.IsZero() {
			// Chưa có tộc/bang (hoặc snapshot chưa Known): thử lại sau, không
			// spam log — organizer FSM đang chạy việc lập/xin vào theo cách của
			// nó, loginSequence chỉ ghi DB khi server phản ánh đã có.
			state.lastRosterSync = now.Add(loginSequenceRosterSyncInterval / 4)
		} else {
			state.lastRosterSync = now
		}
	}

	// ---- (5) dữ liệu GIỜ: level + check hành trang, 3 tiếng/lần, né sự kiện ----
	state.observeHourly(b, snapshot, now)
}

// reconcilePermanent ghi nhận bằng chứng state vĩnh viễn từ snapshot, và đối
// soát các hàng rào PENDING sót lại sau crash: có bằng chứng → hoàn tất; không
// có → để organizer/onboarder tự xử theo quy trình hiện có (KHÔNG tự chạy lại
// từ đầu, đúng yêu cầu vận hành).
func (state *loginSequenceState) reconcilePermanent(b *Bot, snapshot ServerSnapshot, now time.Time) {
	if !state.initialized {
		state.initialized = true
		// Bằng chứng đã có trong hồ sơ login thì ghi DB ngay (idempotent):
		// nhập môn rồi, mặc đồ đủ rồi — không cần làm lại.
		if snapshot.Character.Faction != 0 {
			gameStateMarkPermanent(b.role, "faction_done")
			b.gameStateCompleteFence(gameStateFenceFaction)
		}
		if len(mandatoryCombatEquipmentMissingSlots(snapshot)) == 0 {
			gameStateMarkPermanent(b.role, "newbie_gear_done")
			b.gameStateCompleteFence(gameStateFenceGear)
		}
		// Đối soát hàng rào crash: còn PENDING thì ghi lại vào log để vận hành
		// biết bot sẽ tiếp tục từ đúng chỗ, không chạy lại từ đầu.
		for _, kind := range []string{
			gameStateFenceFaction, gameStateFenceSignet, gameStateFenceGear,
			gameStateFenceHorse, gameStateFenceKinCreate, gameStateFenceTongJoin,
		} {
			if b.gameStateFencePending(kind) {
				b.log.Event("LOGIN_SEQUENCE_FENCE_PENDING", "fence", kind,
					"policy", "reconcile_with_server_evidence_no_restart")
			}
		}
	}
}

// observeHourly ghi dấu vết theo giờ: level seen (phát hiện lên cấp) và check
// hành trang định kỳ. Chu kỳ do DB state_hourly quyết định; trong cửa sổ sự
// kiện thì bỏ qua (b.gameStateHourlyMaintenanceDue đã chặn sẵn).
func (state *loginSequenceState) observeHourly(b *Bot, snapshot ServerSnapshot, now time.Time) {
	level := int32(snapshot.Character.Level)
	if level > 0 && level != state.lastLevelSeen {
		if state.lastLevelSeen > 0 && level > state.lastLevelSeen {
			b.log.Event("LOGIN_SEQUENCE_LEVEL_UP", "from", state.lastLevelSeen, "to", level)
		}
		state.lastLevelSeen = level
		gameStateSetHourlyLevel(b.role, level, now)
	}
	if b.gameStateHourlyMaintenanceDue("last_inventory_check_at", now, hourlyMaintenanceInterval) {
		// [REQ16_HOURLY_CHAIN 2026-09-05] Check hành trang chỉ được chạy SAU khi
		// Du Long của ngày xong (mục 16: du long xong → check hành trang → cường
		// hóa). Đang chờ Du Long thì không ghi mốc, không đụng tới hành trang —
		// đúng luật và tránh lặp vòng xin ảnh chụp hành trang từng gây CPU tăng
		// vọt ở các commit trước. Log tiết chế để vận hành nhìn thấy bot đang
		// chờ ở pha nào.
		// [FIX_HOURLY_CHAIN_SELF_LOCK 2026-09-06] Hỏi ĐÚNG mắt xích đứng trước
		// (Du Long), không hỏi cả chuỗi. hourlyChainBlocked có thêm vế
		// inventoryCheckFresh — chính mốc mà khối này sinh ra — nên gọi nó ở đây
		// là tự khoá vĩnh viễn: 300/300 dòng state_hourly.last_inventory_check_at
		// còn NULL ngày 06/09/2026 là hậu quả trực tiếp.
		if reason := b.hourlyChainYoulongBlocked(now); reason != "" {
			if state.lastChainBlockLog.IsZero() || now.Sub(state.lastChainBlockLog) >= 5*time.Minute {
				state.lastChainBlockLog = now
				b.log.Event("LOGIN_SEQUENCE_HOURLY_CHAIN_BLOCKED", "reason", reason,
					"stage", "inventory_check", "day", b.gameStateDay(now))
			}
			return
		}
		// "Check hành trang" = ghi nhận số liệu hành trang hiện có trong
		// snapshot (đã Capture ở Tick) và dấu thời gian lên DB. Không gửi gói
		// nào mới: builder chụp inventory mỗi nhịp rồi.
		// [FIX_INFO_INVENTORY_PROOF 2026-09-08] Không ghi mốc 3 giờ từ ảnh
		// hành trang chưa đủ dữ liệu ngay sau chuyến đổi GS của Du Long.
		//
		// [FIX_INVENTORY_PROOF_FLOOR 2026-09-08] Có ĐÁY, vì cổng này nằm ngay
		// trước mắt xích mà cả dây chuyền rèn phụ thuộc vào: mốc không ghi
		// được -> inventoryCheckFresh false -> hourlyChainBlocked
		// "inventory_check_stale" -> tryStartForge defer -> không cường hoá
		// -> (từ bản 08/09) không hoàn tất info -> không đi train. Đúng vòng
		// khoá mà FIX_HOURLY_CHAIN_SELF_LOCK 06/09 đã gỡ một lần, chỉ khác chỗ
		// bấu víu. Đo hôm đó: 300/300 dòng state_hourly.last_inventory_check_at
		// còn NULL.
		//
		// Nên: chờ ảnh chụp đủ trường, nhưng chỉ chờ trong hạn. Quá hạn thì ghi
		// mốc bằng ảnh đang có và để lại một dòng nói rõ đã ghi thiếu gì.
		if !snapshot.Inventory.Meta.Known || !snapshot.Equipment.Meta.Known ||
			!snapshot.Equipment.FieldsKnown {
			if state.inventoryProofWaitSince.IsZero() {
				state.inventoryProofWaitSince = now
			}
			if now.Sub(state.inventoryProofWaitSince) < inventoryCheckProofGrace {
				return
			}
			b.log.Event("LOGIN_SEQUENCE_INVENTORY_PROOF_FORCED",
				"inventory_known", snapshot.Inventory.Meta.Known,
				"equipment_known", snapshot.Equipment.Meta.Known,
				"equipment_fields_known", snapshot.Equipment.FieldsKnown,
				"waited_ms", int(now.Sub(state.inventoryProofWaitSince).Milliseconds()),
				"outbound", false)
		}
		state.inventoryProofWaitSince = time.Time{}
		gameStateMarkHourly(b.role, "last_inventory_check_at", now)
		if state.lastMaintenanceLog.IsZero() || now.Sub(state.lastMaintenanceLog) >= time.Hour {
			state.lastMaintenanceLog = now
			b.log.Event("LOGIN_SEQUENCE_HOURLY_CHECK", "level", level,
				"items", len(snapshot.Inventory.Items),
				"occupied_slots", snapshot.Inventory.OccupiedSlots,
				"day", b.gameStateDay(now))
		}
	}
}

// hourlyMaintenanceInterval là chu kỳ chuẩn của các việc theo giờ.
const hourlyMaintenanceInterval = 3 * time.Hour

// [FIX_INVENTORY_PROOF_FLOOR 2026-09-08] inventoryCheckProofGrace là hạn chờ
// ảnh chụp hành trang/trang bị đủ trường trước khi ghi mốc kiểm túi bằng ảnh
// đang có. Đủ dài để đi qua một chuyến đổi GameServer (đo ngày 07/09: hai lần
// gs_exchange của Gothmog cách nhau 59 giây), đủ ngắn để không nuốt mất một
// chu kỳ rèn.
const inventoryCheckProofGrace = 5 * time.Minute

// gameStateSetHourlyLevel wrapper nil-safe cho store.
func gameStateSetHourlyLevel(role string, level int32, at time.Time) {
	if store := gameStateStore(); store != nil && role != "" {
		store.SetHourlyLevel(role, level, at)
	}
}

// gameStateKinMemberName kiểm tra role đã có trong tộc `kinName` trên DB chưa
// (state ngủ vĩnh viễn — có nghĩa là đã được mời và đã vào).
func gameStateKinMemberName(kinName, role string) (string, bool) {
	store := gameStateStore()
	if store == nil {
		return "", false
	}
	info, ok := store.Kin(kinName)
	if !ok {
		return "", false
	}
	office, ok := info.Members[strings.ToLower(strings.TrimSpace(role))]
	return office, ok
}

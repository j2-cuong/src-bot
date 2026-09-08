package botbehavior

import (
	"math"
	"strconv"
	"time"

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

// [FIX_PK_CLIENT_OWNERSHIP 2026-09-09] Các flow tự vệ không được chọn mode
// thay hoạt động. Init/SetNormalPKState của client là cập nhật local; chỉ
// ApplySetNormalPKState mới là thao tác gửi yêu cầu chọn mode.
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

// [FIX_FIGHT_STATE_CLIENT_GATE 2026-09-09] Cờ chiến đấu KHÁC mode PK.
// Client KNpc::DoSkill (knpc.cpp:2762) tự kiểm cờ trước SendClientCmdSkill.
// Bỏ các đường bot tự FIGHT_OFF/ép PK; giữ bridge FIGHT_ON đã có như đường
// phục hồi hữu hạn khi muốn giao chiến, không thêm yêu cầu PK lúc login.
const (
	combatFightStateRetryGap    = 15 * time.Second
	combatFightStateMaxAttempts = 3
	combatFightStateRearmGap    = 90 * time.Second
)

// ensureCombatFightState không tự sửa snapshot thành Fight1. Chỉ sync thật
// xác nhận cờ; stepPhase6Cast chặn gói chiêu khi đã biết Fight0. Đây là bridge
// tùy chỉnh hiện có, KHÔNG phải API SetFightState của client (API đó chỉ server).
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
	// [FIX_FIGHT_STATE_STICKY 2026-09-08] Hết chùm thì NGHỈ, không bỏ cuộc.
	// Xem khối số đo ở combatFightStateMaxAttempts.
	if b.combatFightStateAttempts >= combatFightStateMaxAttempts {
		if b.combatFightStateAt.IsZero() ||
			now.Sub(b.combatFightStateAt) < combatFightStateRearmGap {
			return
		}
		b.combatFightStateAttempts = 0
		b.combatFightStateAt = time.Time{}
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

// [FIX_FIGHT_STATE_DEADLOCK 2026-09-09] Đường phục hồi cũng chạy được khi
// kế hoạch đang cooldown/quarantine, không nằm sau chính cổng cờ đang khóa.
// Không có target và không có event thì không phát lệnh; đã Fight1 thì im lặng.
func (b *Bot) ensureCombatFightStateWhenEngaging(snapshot ServerSnapshot, now time.Time) {
	if b == nil || b.send == nil || b.world == nil || !b.config.CombatShadow {
		return
	}
	// Rẻ trước, đắt sau: ảnh chụp nói cờ đã bật thì không phải hỏi gì thêm.
	if self, known := b.world.Self(); known && self.HasFightMode && self.FightMode {
		return
	}
	if _, found := b.phase6RotationTarget(snapshot, now); !found && !b.pkModeOwnedByEvent() {
		return
	}
	b.ensureCombatFightState(now)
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

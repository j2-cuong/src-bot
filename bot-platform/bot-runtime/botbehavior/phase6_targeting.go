package botbehavior

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// Các hằng số chính sách chọn mục tiêu (spec 04 §2.1, §4.2, §6).
const (
	// phase6BannedDuration là thời gian loại một mục tiêu sau khi server trả
	// mã NOTARGET/TARGERERR (spec 04 §2.1).
	phase6BannedDuration = 30 * time.Second
	// phase6LeaderTargetTTL là thời hạn tin tưởng mục tiêu của đội trưởng quan
	// sát từ gói 93/133 (spec 04 §4.2).
	phase6LeaderTargetTTL = 6 * time.Second
	// phase6TargetSwitchGrace là thời gian tối thiểu phải giữ mục tiêu hiện
	// tại trước khi được đổi sang ứng viên "tốt hơn hẳn" (spec 04 §6).
	//
	// [FIX_TARGET_HOLD 2026-09-03] ĐỌC LẠI CLIENT: 600ms là sai chiều.
	//
	// Bản 600ms viết rằng "client đổi mục tiêu ngay nhịp AI kế tiếp". Điều đó
	// chỉ đúng cho ĐÚNG MỘT lối: khi đang KHÔNG có mục tiêu và
	// GetLastDamageNpcIdx() > 0 (kautoai.cpp:454-465) — tức lối đánh trả, mà
	// trong bot lối đó đi bằng ForceHostile/defenseTarget và không đi qua cửa
	// sổ này.
	//
	// Lối thường thì ngược hẳn: đang có mục tiêu thì AutoAi::RunAutoAttack chỉ
	// hỏi PlayerCanAttack rồi GIỮ NGUYÊN, gọi Lua đổi chiêu chứ không đổi mục
	// tiêu (kautoai.cpp:408-422). Nó chỉ buông khi TargetCircle::IsDoIt trả
	// false, và điều kiện đó là 15 nhịp AI liên tiếp không tụt máu
	// (AI_TIMES_ADDBLACK, kautoai.cpp:40) rồi vào sổ đen 3 giây
	// (AI_TIME_BLACK_LAST = 1000*3, kautoai.cpp:42).
	//
	// 3 giây lấy đúng từ AI_TIME_BLACK_LAST: đó là quãng client cam kết với một
	// mục tiêu trước khi cho phép quay lại nó. Ngắn hơn thì bot nhảy mục tiêu
	// theo từng gói đồng bộ và không con quái nào chết.
	phase6TargetSwitchGrace = 3 * time.Second
	// phase6SwitchHPBand gấp đôi LifeStep (50‰) — biên "tốt hơn hẳn" của bậc
	// tỉ lệ máu (spec 04 §6).
	phase6SwitchHPBand = uint16(100)
	// phase6HostilePlayerTTL là thời hạn CẢ TỔ ĐỘI được phép đánh một người chơi
	// đã ra tay trước.
	//
	// Phải bằng đúng selfDefenseRetaliationWindow. Hai con số này nói về cùng
	// một sự việc — "kẻ vừa đánh chúng tôi còn đáng đánh trả tới bao giờ" — nên
	// lệch nhau là hỏng: bản cũ cho nạn nhân đánh trả 45 giây nhưng sổ dùng
	// chung của PT chỉ giữ 6 giây, tức năm người còn lại mất quyền đánh sau ba
	// nhịp đồng bộ, đúng lúc đang dồn đòn. Kết quả là mỗi người tự đánh trả một
	// mình rồi lần lượt chết, thay vì cả đội dồn vào một mục tiêu.
	phase6HostilePlayerTTL = selfDefenseRetaliationWindow
)

var phase6ApproachBudgetCache struct {
	sync.Once
	byRouteLevel map[uint32]uint32
}

func phase6CombatApproachBudget(faction, route, level uint8) uint32 {
	phase6ApproachBudgetCache.Do(func() {
		phase6ApproachBudgetCache.byRouteLevel = make(map[uint32]uint32)
		data := gsfightplan.Canonical()
		for _, rule := range data.Rotations {
			if rule.Action != gsfightplan.ActionPrimaryAttack || rule.TargetMode != gsfightplan.TargetEnemy {
				continue
			}
			parts := strings.SplitN(rule.RouteKey, ":", 2)
			if len(parts) != 2 {
				continue
			}
			factionValue, errFaction := strconv.ParseUint(parts[0], 10, 8)
			routeValue, errRoute := strconv.ParseUint(parts[1], 10, 8)
			if errFaction != nil || errRoute != nil {
				continue
			}
			budget := uint32(400)
			if profile, ok := data.Profile(rule.SkillID); ok && profile.IsMelee {
				budget = 700
			}
			maxLevel := rule.MaxLevel
			if maxLevel == 0 {
				maxLevel = ^uint8(0)
			}
			for candidateLevel := rule.MinLevel; ; candidateLevel++ {
				key := uint32(factionValue)<<16 | uint32(routeValue)<<8 | uint32(candidateLevel)
				if _, exists := phase6ApproachBudgetCache.byRouteLevel[key]; !exists {
					phase6ApproachBudgetCache.byRouteLevel[key] = budget
				}
				if candidateLevel == maxLevel {
					break
				}
			}
		}
	})
	key := uint32(faction)<<16 | uint32(route)<<8 | uint32(level)
	if budget, ok := phase6ApproachBudgetCache.byRouteLevel[key]; ok {
		return budget
	}
	return 400
}

type phase6HostilePlayerKey struct {
	teamNumber uint16
	teamID     uint32
	bot        *Bot
}

type phase6HostileParty struct {
	mu        sync.RWMutex
	attackers map[uint32]time.Time
	touchedAt time.Time
}

var phase6HostilePlayers sync.Map

var phase6HostilePrune struct {
	sync.Mutex
	last time.Time
}

func phase6HostilePartyFor(key phase6HostilePlayerKey) *phase6HostileParty {
	if stored, exists := phase6HostilePlayers.Load(key); exists {
		return stored.(*phase6HostileParty)
	}
	created := &phase6HostileParty{attackers: make(map[uint32]time.Time)}
	stored, _ := phase6HostilePlayers.LoadOrStore(key, created)
	return stored.(*phase6HostileParty)
}

// phase6BanTarget đưa một mục tiêu vào danh sách loại trừ có thời hạn. Gọi khi
// cast FSM nhận mã lý do 3 (NOTARGET) hoặc 9 (TARGERERR) — server đã chứng
// minh thực thể đó không đánh được, bắn lại chỉ tốn CPU của nó.
func (b *Bot) phase6BanTarget(targetNpcID uint32, now time.Time) {
	if b == nil || targetNpcID == 0 {
		return
	}
	if b.phase6Banned == nil {
		b.phase6Banned = make(map[uint32]time.Time)
	}
	b.phase6Banned[targetNpcID] = now.Add(phase6BannedDuration)
	b.log.Event("TARGET_BANNED", "npc_id", targetNpcID,
		"until_ms", int(phase6BannedDuration.Milliseconds()), "outbound", false)
}

// [FIX_CAST_SILENT_DROP 2026-09-05] phase6CastSilentDropLimit là số lượt LIÊN
// TIẾP bị server nuốt im lặng trước khi bot bỏ mục tiêu đó.
//
// Vì sao cần một cổng riêng cho TIMEOUT: nhánh CastTerminalFailure đã hoãn
// theo mã lỗi của server, nhưng nhánh CastTerminalTimeout không hoãn gì cả —
// không mục tiêu, không chiêu, không nhịp lùi. Server im lặng thì bot chọn lại
// đúng mục tiêu ấy, đúng chiêu ấy, mãi mãi.
//
// Server nuốt im lặng ở đâu, đọc nguyên văn từ engine (bốn nhánh, không nhánh
// nào phát gói trả lời):
//
//	kprotocolmgr.cpp:4196  NpcSkillCommand -> FindAroundNpc(ParamZ) == 0
//	                       (mục tiêu không nằm trong vùng 3x3 region quanh
//	                       người bắn; SearchAroundID, knpc.cpp) -> không đẩy
//	                       lệnh nào vào hàng đợi
//	knpccmdlist.cpp:48-52  CmdListPushCmd -> GetSkillLevel(nParam1) == 0 hoặc
//	                       hàng đợi đầy (defMAX_NPC_CMD = 5) -> return FALSE
//	knpc.cpp:2666          DoSkill -> !m_FightMode && !PeaceCanUse()
//	knpc.cpp:2670          DoSkill -> PKValue >= m_nPkValueForbidSkill
//
// Đo trên log 04/09/2026: 4.581/13.361 lượt ra chiêu (34%) kết thúc bằng
// receipt_timeout với failure=0. Trường hợp cực đoan là DươngQuá
// (char_id 666a33e1d3fa): 121 lượt LIÊN TIẾP vào ĐÚNG một mục tiêu (npc 8884)
// từ 20:39:33 tới 20:53, không một lượt nào được nhận, không một lần đổi mục
// tiêu — trong khi WORLD_ENEMY_SCAN cùng lúc cho thấy npc 8882 đứng cách 67
// MPS. Đúng báo cáo vận hành "lên tới bãi train mà không đánh quái".
//
// Ba là con số nhỏ nhất còn phân biệt được nhiễu (một gói lạc, một khung hình
// server bỏ lỡ) với một mục tiêu thật sự không bắn được.
const phase6CastSilentDropLimit = 3

// [FIX_CAST_SILENT_DROP 2026-09-05] phase6NoteCastTimeout ghi nhận một lượt bị
// nuốt im lặng và trả về true khi đã đủ ngưỡng để bỏ mục tiêu.
func (b *Bot) phase6NoteCastTimeout(targetNpcID uint32, now time.Time) bool {
	if b == nil || targetNpcID == 0 {
		return false
	}
	if b.phase6CastTimeouts == nil {
		b.phase6CastTimeouts = make(map[uint32]int)
	}
	b.phase6CastTimeouts[targetNpcID]++
	if b.phase6CastTimeouts[targetNpcID] < phase6CastSilentDropLimit {
		return false
	}
	delete(b.phase6CastTimeouts, targetNpcID)
	b.phase6BanTarget(targetNpcID, now)
	return true
}

// [FIX_CAST_SILENT_DROP 2026-09-05] phase6ClearCastTimeouts xoá bộ đếm khi
// server đã nhận một đòn vào mục tiêu này.
//
// Bộ đếm phải đếm LIÊN TIẾP, không đếm cộng dồn: một mục tiêu bị lỡ vài lượt
// rải rác giữa hàng trăm lượt trúng là bình thường (round-robin đồng bộ npc
// của server, xem MEMORY.md), và cấm nó thì bot bỏ mất con quái mình đang đánh
// dở.
func (b *Bot) phase6ClearCastTimeouts(targetNpcID uint32) {
	if b == nil || targetNpcID == 0 || b.phase6CastTimeouts == nil {
		return
	}
	delete(b.phase6CastTimeouts, targetNpcID)
}

// phase6BannedNpcIDs trả danh sách mục tiêu đang bị loại trừ, dọn các mục đã
// hết hạn trên đường đi.
func (b *Bot) phase6BannedNpcIDs(now time.Time) []uint32 {
	if b == nil || len(b.phase6Banned) == 0 {
		return nil
	}
	var banned []uint32
	for id, until := range b.phase6Banned {
		if now.Before(until) {
			banned = append(banned, id)
			continue
		}
		delete(b.phase6Banned, id)
	}
	return banned
}

// observePhase6LeaderHit đọc gói 93/133 để bắt mục tiêu mà đội trưởng đang
// đánh (spec 04 §4.1): caster == leaderNpcID và nMpsX == -1 thì nMpsY là mục
// tiêu. Chỉ áp dụng khi đội trưởng khác chính bot (leader của mình cũng có
// thể là chính mình trong đội 1 người — khi đó mục tiêu do bộ chọn quyết).
func (b *Bot) observePhase6LeaderHit(packet gsprotocol.Packet, now time.Time) {
	if b == nil || b.world == nil {
		return
	}
	var cast gscombat.SkillCast
	var err error
	switch packet.Protocol {
	case gscombat.ProtocolSkillCastS2C:
		cast, err = gscombat.ParseSkillCast(packet.Payload)
	case gscombat.ProtocolDirectCastS2C:
		cast, err = gscombat.ParseDirectSkillCast(packet.Payload)
	default:
		return
	}
	// nMpsX == -1 là dấu hiệu "nMpsY mang id mục tiêu" chứ không phải toạ độ.
	// Ngoài dạng này thì nMpsY là một con số toạ độ và đọc nó như id là sai.
	//
	// [FIX_AOE_ATTACKER 2026-09-04] NHƯNG chiêu toạ độ (AoE) cũng là đòn đánh:
	// bản cũ `return` ngay tại đây, nên kẻ dùng chiêu nhắm TOẠ ĐỘ vào đám mình
	// đứng không bao giờ được ghi là kẻ tấn công — đúng dạng đánh của rất nhiều
	// môn phái. Client gốc cũng bỏ lỡ chỗ này (kprotocolmgr.cpp:1046-1049 chỉ
	// nhận diện từ gói nhắm-id), nhưng bù lại nó có đường damage-time
	// (knpc.cpp:3488 SetLastDamageNpcIdx từ CalcDamage). Bot không có đường
	// damage, nên chiêu toạ độ được nhận diện bằng khoảng cách tới đồng đội
	// cộng lọc thù địch theo sync — xem phase6PartyMemberNearCast.
	if err != nil {
		return
	}
	b.observePhase6PartyAttacker(cast, now)
	if cast.MpsX != -1 {
		return
	}
	// PHÁT HIỆN BỊ TẤN CÔNG CHẠY TRƯỚC VÀ ĐỘC LẬP VỚI TỔ ĐỘI.
	//
	// Bản trước để cả hàm thoát sớm khi b.team == nil, nên đường phát hiện kẻ
	// tấn công — thứ chỉ cần biết "ai vừa nhắm chiêu vào mình" — bị treo vào một
	// hệ thống chẳng liên quan. Một nhân vật chưa lập tổ đội, hoặc vừa đăng nhập
	// lại và tổ đội chưa dựng xong, thì bị đánh cũng không nhận ra.
	//
	// Đo trên log 31/08/2026: cả 35 lượt đánh trả của toàn hạm đội đều đến từ
	// SELF_DEFENSE_DAMAGE_ATTACKER_INFERRED — tức đường suy ra từ cú tụt máu.
	// Không lượt nào đến từ đường đọc gói, dù đường đọc gói mới là đường có danh
	// tính chắc chắn.
	b.observePhase6PartyAttacker(cast, now)
	if b.team == nil {
		return
	}
	leaderID := b.team.LeaderID()
	if leaderID == 0 {
		return
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.ID == 0 || self.PlayerID == 0 {
		return
	}
	if self.PlayerID == leaderID {
		return
	}
	leader, visible := b.world.EntityByPlayerID(leaderID)
	if !visible || leader.ID == 0 || leader.ID != cast.LauncherID || cast.MpsY <= 0 {
		return
	}
	b.phase6LeaderHitNpcID = uint32(cast.MpsY)
	b.phase6LeaderHitAt = now
	b.log.Debug("TARGET_LEADER_HIT", "npc_id", cast.MpsY, "leader_npc_id", leader.ID)
}

// observePhase6PartyAttacker ghi nhận đúng trường hợp PK phòng vệ trong spec
// 04 §2.2: một người chơi vừa nhắm chiêu vào bot hoặc đồng đội đang thấy được.
func (b *Bot) observePhase6PartyAttacker(cast gscombat.SkillCast, now time.Time) {
	if cast.LauncherID == 0 {
		return
	}
	// [FIX_AOE_ATTACKER 2026-09-04] Hai dạng gói chiêu, hai cách tìm người bị
	// đánh:
	//   - MpsX == -1 (nhắm-id): MpsY CHÍNH là id mục tiêu — phải là self/đồng
	//     đội, nếu không thì đó là đòn đánh người khác.
	//   - MpsX != -1 (nhắm-toạ độ): tìm thành viên PT ĐỨNG GẦN điểm chiêu nhất,
	//     kèm lọc thù địch theo sync (phase6PartyMemberNearCast).
	var targetNPCID uint32
	if cast.MpsX == -1 {
		if cast.MpsY <= 0 || !b.phase6PartyMemberNpcID(uint32(cast.MpsY)) {
			return
		}
		targetNPCID = uint32(cast.MpsY)
	} else {
		targetNPCID = b.phase6PartyMemberNearCast(cast)
		if targetNPCID == 0 {
			return
		}
	}
	target, targetKnown := b.world.Entity(targetNPCID)
	if !targetKnown {
		if self, selfKnown := b.world.Self(); selfKnown && self.ID == targetNPCID {
			target, targetKnown = self, true
		}
	}
	if !targetKnown || target.Kind != 1 {
		return
	}
	// KHÔNG đòi launcher.PlayerID khác 0.
	//
	// Kind == 1 đã đủ chứng minh kẻ bắn là người chơi, và cast.LauncherID là
	// danh tính dùng để đánh trả. PlayerID là dữ liệu bot học được muộn hơn, nên
	// đòi nó ở đây tức là bỏ qua đúng những kẻ vừa bước vào vùng đồng bộ — dạng
	// tấn công bất ngờ phổ biến nhất. Xem noteLocalAttack.
	launcher, known := b.world.Entity(cast.LauncherID)
	if b.phase6PartyMemberNpcID(cast.LauncherID) {
		return
	}
	if !phase6HostileCastEvidence(cast) {
		return
	}
	// CHƯA ĐỊNH DANH ĐƯỢC KẺ BẮN THÌ HỎI SERVER, KHÔNG PHẢI IM LẶNG BỎ QUA.
	//
	// Kind chỉ đến từ gói 78, mà server rải gói đó theo vòng tròn từng npc một
	// cho mỗi region — nên người vừa tiến vào đánh bot thường mang Kind == 0.
	// Bản trước `return` ngay tại đây, tức chính dạng tấn công bất ngờ phổ biến
	// nhất không bao giờ được ghi nhận. Xem notePendingAttack để biết số đo và
	// vì sao cũng không được arm ngay.
	if !known || launcher.ID == 0 || launcher.Kind == 0 {
		// [FIX_RETALIATE_LATENCY 2026-09-03] CHIÊU THỨC LÀ BẰNG CHỨNG ĐỊNH
		// DANH, KHÔNG CẦN CHỜ GÓI 78.
		//
		// Client học "ai vừa đánh mình" ngay từ chính gói chiêu thức:
		// kprotocolmgr.cpp:1048 gọi Npc[MapY].SetLastDamageNpcIdx(nIdx) khi
		// nhận gói cast, KHÔNG hỏi Kind, KHÔNG hỏi PKMode, KHÔNG chờ đồng bộ
		// nào. AutoAi::RunAutoAttack (kautoai.cpp:454) nhận thẳng id đó làm
		// mục tiêu, chỉ qua PlayerCanAttack.
		//
		// Bot không copy được nguyên vẹn vì nó CÒN PHẢI đổi chế độ PK, mà đổi
		// PK vì một con quái đánh mình là sai. Nhưng có một bằng chứng định
		// danh sẵn trong chính gói: chiêu có FactionLimit khác 0 là chiêu môn
		// phái, và engine chỉ cho người chơi ĐÚNG môn phái đó thi triển
		// (knpcskill.cpp:1628 __CheckLimit:
		// `spFightSkill->GetFactionLimited() == rcPlayer.m_cPlayerFaction.GetFactionId()`).
		// Quái không có môn phái, nên chiêu môn phái ⇒ kẻ bắn là người chơi.
		//
		// Vì sao đáng: gói 78 tới theo vòng tròn mỗi khung hình một npc cho mỗi
		// region, nên đúng dạng tấn công bất ngờ (người lạ vừa bước vào) phải
		// chờ cả quãng xin-định-danh 1,2s × 3. Đo trên log 03/09/2026: 6 lượt
		// SELF_DEFENSE_RETALIATION_STARTED trên cả hạm đội, độ trễ tới đòn đầu
		// tiên lên tới 4,3 giây — đúng mục 3 của vận hành.
		if phase6PlayerOnlySkill(cast.SkillID) {
			if b.selfDefense != nil {
				b.selfDefense.noteLocalAttack(cast.LauncherID, launcher.PlayerID, now, true)
			}
		} else if b.selfDefense != nil {
			b.selfDefense.notePendingAttack(cast.LauncherID, now)
		}
		return
	}
	if launcher.Kind != 1 {
		return
	}
	// ĐÁNH TRẢ TẠI CHỖ, và không tự đăng sự vụ điều động nữa.
	//
	// ĐỌC KỸ LÝ DO — nó KHÔNG phải "để giảm tải server".
	//
	// publishSelfDefenseIncident ghi vào bot_defense_active.json qua adminqueue.
	// Đã kiểm: KHÔNG script Lua nào đọc tệp đó. Nó là phối hợp thuần phía Go
	// giữa các tiến trình bot, tốn 0 gói và 0 lệnh Lua. Đừng nhầm nó với
	// bot_ops.tsv — tệp kia thì bot_operations.lua có đọc, và đó mới là chỗ đắt.
	//
	// Bỏ nó vì hai lý do khác, đều về HÀNH VI:
	//
	// 1. Nó im lặng đúng lúc cần nhất. Nó đòi bằng chứng "đang luyện cấp" VÀ đòi
	//    nhân vật có tộc/bang, nên người đứng một mình ở bãi bị đánh thì không
	//    đăng được gì.
	// 2. Nó chậm. Sự vụ đi qua một tệp dùng chung có khoá tiến trình, các bot
	//    khác chỉ thấy ở vòng đọc sau — tính bằng chục giây, trong khi một vụ PK
	//    xong trong vài giây.
	//
	// Thay bằng hai đường nhanh hơn hẳn, và cũng không tốn lệnh Lua nào:
	//   - PT tại chỗ: đồng đội tự đọc gói 93/133, không cần ai báo (dòng dưới).
	//   - Ngoài PT: chát kênh bang — gói native, tới ngay, xuyên mọi GS.
	//
	// Bên NGHE giữ nguyên (ActiveDefenseIncident): người vận hành vẫn ra lệnh
	// điều động tay được, chỉ không còn đường nào TỰ ĐỘNG đẩy vào.
	if b.selfDefense != nil {
		b.selfDefense.noteLocalAttack(cast.LauncherID, launcher.PlayerID, now, true)
	}
	// Chỉ CHÍNH NGƯỜI BỊ ĐÁNH mới gọi cứu. Một vụ vây đánh sáu người ra đúng một
	// tin, không phải sáu — đồng đội đã tự thấy gói 93/133 rồi.
	if self, selfKnown := b.world.Self(); selfKnown && self.ID == targetNPCID {
		b.maybeSendRescueCall(self.PlayerID, now)
		// Xin cục hồi sinh NGAY lúc bị đánh, theo đúng luồng Càn Khôn Phù. Xin
		// sớm vì hàng đợi cấp vật phẩm mất một quãng mới tới túi, mà lúc chết
		// mới xin thì đã muộn.
		b.requestRevivePills(now)
	}
	key := b.phase6HostilePlayerKey()
	party := phase6HostilePartyFor(key)
	party.mu.Lock()
	party.attackers[cast.LauncherID] = now.Add(phase6HostilePlayerTTL)
	party.touchedAt = now
	party.mu.Unlock()
	phase6PruneHostilePlayerRegistry(now)
	b.log.Debug("TARGET_HOSTILE_PLAYER_OBSERVED", "npc_id", cast.LauncherID,
		"party_target_npc_id", cast.MpsY)
}

func phase6HostileCastEvidence(cast gscombat.SkillCast) bool {
	if profile, known := gsfightplan.Canonical().Profile(int32(cast.SkillID)); known {
		switch profile.Relation {
		case "enemy":
			return true
		case "ally", "allynoself", "self", "revivable", "teamnoself":
			return false
		}
		if profile.IsDamage {
			return true
		}
	}
	// CÙNG PHE KHÔNG PHẢI LÀ BẰNG CHỨNG VÔ HẠI.
	//
	// Tới được đây thì nơi gọi đã chốt ba việc: người bắn là NGƯỜI CHƠI, người
	// bắn KHÔNG thuộc tổ đội của mình, và mục tiêu là một thành viên tổ đội.
	// Một người lạ nhắm chiêu vào đồng đội mình thì đó là đòn đánh — server đã
	// cho đòn đó đi, và đó mới là bằng chứng.
	//
	// Bản cũ hỏi thêm phe (camp) và CHỈ đánh trả khi hai bên khác phe. Trong
	// vùng PK tự do thì hai người cùng phe vẫn đánh nhau được, nên chốt đó biến
	// mọi cú đánh cùng phe thành "không có gì xảy ra". Đo trên log 30/08/2026,
	// cả lượt chỉ có 7 dòng SELF_DEFENSE_RETALIATION_STARTED và 15 dòng
	// SELF_DEFENSE_RETALIATION_PK_SENT trên 300 nhân vật — tất cả đều trên
	// map 108 với attacker_player_id=1. Đó là "PK Admin và các nhân vật trên
	// bãi train cùng là Đồ Sát mà không thấy nó đánh lại".
	//
	// Phe vẫn được dùng, nhưng chỉ theo chiều KHẲNG ĐỊNH: khác phe thì chắc
	// chắn là địch. Cùng phe hoặc chưa biết phe thì không kết luận gì, và câu
	// trả lời rơi về bằng chứng mạnh hơn ở trên — có người lạ nhắm chiêu vào
	// đồng đội mình.
	return true
}

func phase6PruneHostilePlayerRegistry(now time.Time) {
	phase6HostilePrune.Lock()
	if !phase6HostilePrune.last.IsZero() && now.Sub(phase6HostilePrune.last) < 30*time.Second {
		phase6HostilePrune.Unlock()
		return
	}
	phase6HostilePrune.last = now
	phase6HostilePrune.Unlock()

	phase6HostilePlayers.Range(func(key, value any) bool {
		party, ok := value.(*phase6HostileParty)
		if !ok || party == nil {
			phase6HostilePlayers.Delete(key)
			return true
		}
		party.mu.Lock()
		for npcID, until := range party.attackers {
			if !now.Before(until) {
				delete(party.attackers, npcID)
			}
		}
		empty := len(party.attackers) == 0
		stale := party.touchedAt.IsZero() || !now.Before(party.touchedAt.Add(phase6HostilePlayerTTL))
		party.mu.Unlock()
		if empty && stale {
			phase6HostilePlayers.CompareAndDelete(key, party)
		}
		return true
	})
}

func (b *Bot) phase6PartyMemberNpcID(npcID uint32) bool {
	if b == nil || b.world == nil || npcID == 0 {
		return false
	}
	var playerIDs [6]uint32
	count := 0
	if b.team != nil {
		for _, member := range b.team.members {
			if member.PlayerID == 0 || count == len(playerIDs) {
				continue
			}
			playerIDs[count] = member.PlayerID
			count++
		}
	}
	return b.world.IsSelfOrPlayerNPC(npcID, playerIDs[:count])
}

// phase6AoEAttributionRadiusMPS là vành coi một chiêu nhắm-toạ độ là "đánh vào
// người mình": điểm nổ của chiêu cách thành viên PT gần nhất không quá 15 ô
// (480 MPS) thì kẻ bắn được ghi là kẻ tấn công. Đủ rộng cho hầu hết vòng nổ
// AoE, đủ hẹp để không quy chiêu của người đánh quái cách đó nửa màn hình cho
// đám mình.
const phase6AoEAttributionRadiusMPS = 480.0

// [FIX_AOE_ATTACKER_RADIUS 2026-09-04] Vành 480 MPS cố định là NGUỒN DƯƠNG GIẢ
// trên bãi luyện công, và dương giả ở đây đắt hơn âm giả: nó làm bot tự rời chế
// độ Luyện Công — đúng điều chủ quyền cấm.
//
// Hình thái đo được: bãi luyện 41-49 bot cùng map, một người chơi khác dùng
// chiêu môn phái nhắm-toạ-độ để đánh QUÁI, điểm nổ rơi trong 15 ô quanh một
// thành viên PT (15 ô là gần nửa màn hình — trên bãi đông thì gần như luôn
// đúng). Kẻ bắn chưa kịp sync (gói 78 đi vòng tròn mỗi khung một npc) nên nhánh
// phase6PlayerOnlySkill arm NGAY. Hai điều kiện "có người phe mình trong 15 ô"
// + "chiêu là chiêu môn phái" là quá dễ thoả.
//
// Hai chốt siết:
//
//  1. phase6CastAttributionRadiusMPS lấy vành theo CHÍNH CHIÊU ĐÓ thay vì một
//     hằng số. LƯU Ý VỀ ĐƠN VỊ, đừng đọc nhầm: gsfightplan.AttackRadiusMPS là
//     TẦM THI TRIỂN (khoảng cách người bắn → mục tiêu, chốt ở
//     knpcskill.cpp:559 `nDistance <= GetAttackRadius()`), KHÔNG phải bán kính
//     vùng nổ — bán kính vùng nổ là `missile_range`, mà bảng chiêu của bot
//     không mang (skilltable.go:55-58 nói rõ). Vì vậy nó chỉ được dùng làm
//     TRẦN TRÊN và chỉ để SIẾT: vành = min(480, tầm thi triển). Một chiêu tầm
//     140 MPS thì điểm nổ cách người mình 15 ô không thể là đòn nhắm vào người
//     mình. Vì chỉ siết nên chốt này không thể sinh dương giả MỚI.
//
//  2. Kẻ bắn CHƯA sync (Kind==0) phải qua vành hẹp hơn: bằng chứng duy nhất khi
//     đó là "chiêu môn phái", quá mỏng để dựa vào một mình. Xem
//     phase6UnsyncedCastAttributionRatio.
const (
	// phase6UnsyncedCastAttributionRatioNum/Den là phần vành còn lại khi CHƯA
	// định danh được kẻ bắn: một nửa. "Nổ cách người mình nửa tầm chiêu" mới đủ
	// giống "đang nhắm vào người mình" để tự rời Luyện Công.
	phase6UnsyncedCastAttributionRatioNum = 1
	phase6UnsyncedCastAttributionRatioDen = 2
	// phase6CastRadiusProbeLevel là cấp dùng để tra tầm chiêu. Bot không quan
	// sát được cấp chiêu của người khác, nên tra ở cấp trần để lấy giá trị LỚN
	// NHẤT — lệch về phía vành rộng, tức về phía KHÔNG siết nhầm.
	phase6CastRadiusProbeLevel = 20
)

// phase6CastAttributionRadiusMPS trả vành quy trách nhiệm cho một chiêu nhắm-
// toạ-độ. launcherIdentified=false thì thu về một nửa (chốt 2 ở trên).
func phase6CastAttributionRadiusMPS(skillID uint32, launcherIdentified bool) uint32 {
	radius := uint32(phase6AoEAttributionRadiusMPS)
	if skill, found := gsfightplan.Skill(int32(skillID)); found {
		if attack := skill.AttackRadiusMPS(phase6CastRadiusProbeLevel); attack > 0 &&
			uint32(attack) < radius {
			radius = uint32(attack)
		}
	}
	if !launcherIdentified {
		radius = radius * phase6UnsyncedCastAttributionRatioNum /
			phase6UnsyncedCastAttributionRatioDen
	}
	return radius
}

// [FIX_AOE_ATTACKER 2026-09-04] phase6PartyMemberNearCast trả id NPC của
// thành viên PT (hoặc chính bot) ĐỨNG GẦN điểm chiêu toạ độ nhất, với các điều
// kiện chặn dương giả:
//
//  1. Khoảng cách ≤ phase6AoEAttributionRadiusMPS.
//  2. Kẻ bắn KHÔNG cùng tổ đội/bang/tộc/liên minh với người bị đánh — một đồng
//     đội AoE gần mình là hình thái đánh quái bình thường, không phải bị đánh.
//  3. Kẻ bắn đã sync là người chơi (Kind==1) thì phải thoả quan hệ địch của
//     engine: đang m_FightMode (knpcrelation.cpp:275), PK mode != PRACTISE
//     (466-469), và khác doanh trại khi hai bên đều đã biết camp (fnCamp,
//     476-486). Người chơi chưa sync đủ thì để phần thân của
//     observePhase6PartyAttacker quyết theo bằng chứng chiêu (môn phái/hại
//     máu) — đúng tầng đó đã có sẵn.
//
// Trả 0 khi không có ai đủ điều kiện.
func (b *Bot) phase6PartyMemberNearCast(cast gscombat.SkillCast) uint32 {
	if b == nil || b.world == nil {
		return 0
	}
	castPoint := gsworld.Position{X: cast.MpsX, Y: cast.MpsY}
	launcher, launcherKnown := b.world.Entity(cast.LauncherID)
	// [FIX_AOE_ATTACKER_RADIUS 2026-09-04] Vành theo chính chiêu đó, và thu một
	// nửa khi kẻ bắn chưa được định danh. "Định danh" ở đây đúng bằng điều kiện
	// mà observePhase6PartyAttacker dùng để chọn nhánh arm-ngay
	// (phase6PlayerOnlySkill) — một sự thật, một phép đo (CLAUDE.md §5.2).
	launcherIdentified := launcherKnown && launcher.ID != 0 && launcher.Kind != 0
	limit := phase6DistanceSquaredLimit(
		phase6CastAttributionRadiusMPS(cast.SkillID, launcherIdentified))
	var playerIDs [6]uint32
	playerCount := 0
	if b.team != nil {
		for _, member := range b.team.members {
			if member.PlayerID == 0 || playerCount == len(playerIDs) {
				continue
			}
			dup := false
			for _, seen := range playerIDs[:playerCount] {
				if seen == member.PlayerID {
					dup = true
					break
				}
			}
			if !dup {
				playerIDs[playerCount] = member.PlayerID
				playerCount++
			}
		}
	}
	self, selfKnown := b.world.Self()
	bestNPCID := uint32(0)
	bestDistSq := uint64(0)
	consider := func(entity gsworld.Entity, known bool) {
		if !known || entity.ID == 0 || entity.Kind != 1 {
			return
		}
		distSq := phase6DistanceSquared(entity.Position, castPoint)
		if distSq > limit {
			return
		}
		if bestNPCID != 0 && distSq >= bestDistSq {
			return
		}
		if launcherKnown && launcher.ID != 0 && launcher.Kind == 1 {
			// Đồng bộ đủ thì chặn thẳng đồng minh ở đây, khỏi để sổ kẻ địch
			// nhận nhầm người phe mình.
			if launcher.TongID != 0 && launcher.TongID == entity.TongID {
				return
			}
			if launcher.UnionID != 0 && launcher.UnionID == entity.UnionID {
				return
			}
			if launcher.KinID != 0 && launcher.KinID == entity.KinID {
				return
			}
			if launcher.HasFightMode && !launcher.FightMode {
				return
			}
			if launcher.HasPKMode && launcher.PKMode == 0 {
				return
			}
			if launcher.HasCurrentCamp && entity.HasCurrentCamp &&
				launcher.CurrentCamp == entity.CurrentCamp {
				return
			}
		}
		bestNPCID = entity.ID
		bestDistSq = distSq
	}
	consider(self, selfKnown)
	for _, playerID := range playerIDs[:playerCount] {
		if entity, known := b.world.EntityByPlayerID(playerID); known {
			consider(entity, true)
		}
	}
	return bestNPCID
}

// phase6ApplyHostilePlayerPolicy evaluates all visible player candidates under
// one read lock. Combat target scans are frequent and a per-candidate RLock
// causes needless contention when many bots share the same party registry.
// phase6OnActivityBattleground cho biết nhân vật ĐANG ĐỨNG trên bản đồ chiến
// trường của đúng hoạt động đang chạy.
//
// [FIX_ACTIVITY_HOSTILITY 2026-09-03] Đây là bằng chứng thay thế cho
// ActivityBinding khi Director chưa kịp bind. Đứng trên map 1638 giữa giờ Tống
// Kim là một sự thật không thể nhầm: chính server đã dịch chuyển nhân vật vào
// đó. Bắt nó chờ thêm một cái binding của bộ điều phối phía bot mới cho đánh là
// dựng một cổng mà server không hề có — và log 03/09/2026 cho thấy cái binding
// đó KHÔNG BAO GIỜ tới: 320/320 dòng PHASE7_ACTIVITY_STATE mang
// has_binding=false trong khi 298 nhân vật đã đứng sẵn trên map 1638.
//
// Săn boss chưa có mốc bản đồ tĩnh: map của boss do thông báo trong game quyết
// định lúc chạy. Nó vẫn nằm trong họ hoạt động ở allowActivityHostility nên
// đường bind thường vẫn mở cổng cho nó; chỉ là chưa có đường dự phòng theo bản
// đồ. Ghi ra đây để lần sau không tưởng là đã phủ hết.
func (b *Bot) phase6OnActivityBattleground(snapshot ServerSnapshot) bool {
	if b == nil || b.world == nil {
		return false
	}
	mapID := b.world.MapTemplateID()
	if mapID == 0 {
		return false
	}
	switch snapshot.Event.ActivityType {
	case ActivityTongKim:
		return mapID == tongKimBattleMapID
	case ActivityBHD:
		return baiHuTangMap(mapID)
	}
	return false
}

func (b *Bot) phase6ApplyHostilePlayerPolicy(candidates []gscombat.TargetCandidate,
	leaderHit uint32, leaderHitValid bool, defenseTarget uint32, defenseTargetValid bool,
	allowRelationHostility bool, now time.Time) {
	if b == nil || len(candidates) == 0 {
		return
	}
	key := b.phase6HostilePlayerKey()
	hasPlayer := false
	for index := range candidates {
		if candidates[index].Kind == 1 {
			hasPlayer = true
			break
		}
	}
	if !hasPlayer {
		return
	}
	if allowRelationHostility {
		for index := range candidates {
			if candidates[index].Kind == 1 {
				candidates[index].KindAllowed = true
				candidates[index].Denied = false
			}
		}
		return
	}
	value, found := phase6HostilePlayers.Load(key)
	if !found {
		for index := range candidates {
			if candidates[index].Kind == 1 {
				candidates[index].KindAllowed =
					leaderHitValid && candidates[index].NpcID == leaderHit ||
						defenseTargetValid && candidates[index].NpcID == defenseTarget
				candidates[index].Denied = !candidates[index].KindAllowed
			}
		}
		return
	}
	party := value.(*phase6HostileParty)
	party.mu.RLock()
	hasExpired := false
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.Kind != 1 {
			continue
		}
		allowed := leaderHitValid && candidate.NpcID == leaderHit ||
			defenseTargetValid && candidate.NpcID == defenseTarget
		if !allowed {
			until, exists := party.attackers[candidate.NpcID]
			if exists {
				if now.Before(until) {
					allowed = true
				} else {
					hasExpired = true
				}
			}
		}
		candidate.KindAllowed = allowed
		candidate.Denied = !allowed
	}
	party.mu.RUnlock()
	if !hasExpired {
		return
	}
	// Expiry cleanup is rare; upgrade only this party's lock after the read pass.
	party.mu.Lock()
	for npcID, until := range party.attackers {
		if !now.Before(until) {
			delete(party.attackers, npcID)
		}
	}
	empty := len(party.attackers) == 0
	party.mu.Unlock()
	if empty {
		phase6HostilePlayers.CompareAndDelete(key, party)
	}
}

func (b *Bot) clearPhase6HostilePlayers() {
	if b == nil {
		return
	}
	key := b.phase6HostilePlayerKey()
	if key.bot == nil {
		return
	}
	phase6HostilePlayers.Delete(key)
}

func (b *Bot) phase6HostilePlayerKey() phase6HostilePlayerKey {
	if b != nil && b.team != nil && b.config.TeamNumber != 0 {
		if teamID := b.team.TeamID(); teamID != 0 {
			return phase6HostilePlayerKey{teamNumber: b.config.TeamNumber, teamID: teamID}
		}
	}
	return phase6HostilePlayerKey{bot: b}
}

// phase6LeaderHitTarget trả mục tiêu của đội trưởng nếu vẫn còn trong thời
// hạn TTL (spec 04 §4.2). Thực thể phải còn tồn tại và không bị loại trừ.
func (b *Bot) phase6LeaderHitTarget(now time.Time) (uint32, bool) {
	if b == nil || b.phase6LeaderHitNpcID == 0 || b.phase6LeaderHitAt.IsZero() {
		return 0, false
	}
	if now.Sub(b.phase6LeaderHitAt) > phase6LeaderTargetTTL {
		b.phase6LeaderHitNpcID = 0
		return 0, false
	}
	if b.phase6TargetBanned(b.phase6LeaderHitNpcID, now) {
		b.phase6LeaderHitNpcID = 0
		return 0, false
	}
	if _, known := b.world.Entity(b.phase6LeaderHitNpcID); !known {
		b.phase6LeaderHitNpcID = 0
		return 0, false
	}
	return b.phase6LeaderHitNpcID, true
}

func (b *Bot) phase6TargetBanned(targetNpcID uint32, now time.Time) bool {
	if b == nil || len(b.phase6Banned) == 0 {
		return false
	}
	until, exists := b.phase6Banned[targetNpcID]
	if !exists {
		return false
	}
	if now.Before(until) {
		return true
	}
	delete(b.phase6Banned, targetNpcID)
	return false
}

// phase6TargetSelectionInputWithHold mở rộng phase6TargetSelectionInput với
// chính sách giữ mục tiêu và loại trừ mục tiêu bị ban (spec 04 §6, §2.1).
// holdNpcID == 0 thì không áp dụng chính sách giữ.
// phase6UnderLocalAttack cho biết CHÍNH nhân vật này (hoặc đồng đội của nó)
// vừa ăn một đòn từ người chơi khác và cửa sổ đánh trả còn hiệu lực.
//
// Một vị từ dùng chung cho hai tầng, và phải là cùng một vị từ ở cả hai:
// tầng QUÉT (phase6TargetSelectionInput quyết định có lấy người chơi vào
// danh sách ứng viên không) và tầng LỌC (nhánh NPCOnlyTargeting quyết định
// ứng viên nào bị Denied). Lệch nhau thì một tầng mở còn tầng kia đóng, và
// kết quả đúng bằng đóng cả hai.
func (b *Bot) phase6UnderLocalAttack(now time.Time) bool {
	if b == nil || b.selfDefense == nil {
		return false
	}
	if b.selfDefense.retaliationFresh(now) {
		return true
	}
	_, found := b.selfDefense.AttackerNPCID(now)
	return found
}

// phase6PlayerTargetsAllowed cho biết vòng quét vùng có được lấy NGƯỜI CHƠI
// vào danh sách ứng viên hay không, khi nhân vật đang trên tuyến luyện cấp.
//
// Hai lối, và cả hai đều là chốt của vận hành:
//
//   - Đang bị đánh: kẻ tấn công phải vào được danh sách, nếu không mọi ngoại lệ
//     đánh trả phía sau không có gì để mở.
//   - Đã đứng trên chỗ được giao: *"nó bật PK là nó chuẩn bị đánh mình đó, có
//     thể bụp nó luôn"*. Xem chú thích dài ở allowRelationHostility.
//
// Vị từ này phải dùng ở CẢ HAI tầng — tầng quét (phase6TargetSelectionInput) và
// tầng lọc (nhánh NPCOnlyTargeting bên dưới). Lệch nhau thì một tầng mở còn
// tầng kia đóng, và kết quả đúng bằng đóng cả hai.
func (b *Bot) phase6PlayerTargetsAllowed(now time.Time) bool {
	if b == nil {
		return false
	}
	if b.phase6UnderLocalAttack(now) {
		return true
	}
	return b.training != nil && b.training.CombatReady()
}

func (b *Bot) phase6TargetSelectionInputWithHold(snapshot ServerSnapshot, now time.Time,
	lockedNpcID uint32, entities []gsworld.Entity, holdNpcID uint32, holdSince time.Time) (gscombat.TargetSelectionInput, bool) {

	scanAll := entities == nil
	input, ok := b.phase6TargetSelectionInput(snapshot, now, lockedNpcID, entities)
	if !ok {
		return gscombat.TargetSelectionInput{}, false
	}
	input.ExcludedNpcIDs = b.phase6BannedNpcIDs(now)
	leaderHit, leaderHitValid := b.phase6LeaderHitTarget(now)
	defenseTarget, defenseTargetValid := uint32(0), false
	retaliationTarget, retaliationValid := uint32(0), false
	if b.selfDefense != nil {
		defenseTarget, defenseTargetValid = b.selfDefense.AttackerNPCID(now)
		retaliationTarget, retaliationValid = b.selfDefense.RetaliationTarget(now)
	}
	if !defenseTargetValid && retaliationValid {
		defenseTarget, defenseTargetValid = retaliationTarget, true
	}
	// KẺ ĐANG ĐÁNH MÌNH THẮNG CẢ MỤC TIÊU ĐANG KHOÁ.
	//
	// Bản cũ chỉ đặt khoá khi lockedNpcID == 0, tức khi nhân vật chưa nhắm gì
	// cả. Nhưng lockedNpcID chính là mục tiêu dùng chung của tổ đội (xem
	// stepPhase6TargetShadow), nên trên bãi luyện nó gần như luôn khác 0 —
	// đúng lúc bị đánh thì cả PT đang bám một con quái. Kết quả: người chơi
	// vừa đánh mình không bao giờ được khoá, và bot đánh nốt con quái.
	//
	// Đây cũng là điều người vận hành mô tả: "quét thấy thanh máu có màu sắc
	// khác khi các tổ đội đang train thì tự động ưu tiên đánh nhân vật đó, bỏ
	// qua npc". Ưu tiên nghĩa là GIÀNH mục tiêu, không phải chờ trống chỗ.
	//
	// [FIX_PK_SINGLE_VS_TEAM 2026-09-05] Khoá theo mục tiêu đội trưởng (PK Team)
	// là LUỒNG của session PT, không phải hành vi mặc định: chỉ áp khi plan của
	// PT đang gắn luồng pk_team (Tống Kim, Săn Boss, BHD). Đi train/idle plan
	// gắn pk_single — từng thành viên TỰ chọn mục tiêu (vẫn trong đội, vẫn bám
	// leader) đúng mục 4/15 của luật vận hành. Kẻ đang tấn công mình/đồng đội
	// thì luôn thắng cả hai (nhánh đầu), không phụ thuộc luồng.
	switch {
	case defenseTargetValid:
		input.LeaderLockNpcID = defenseTarget
	case lockedNpcID == 0 && leaderHitValid && (b.flowHas(partyFlowPKTeam) || b.rallyOwnsMovement()):
		// rally ("gọi PT cùng bang lên PK giúp") không nằm trong activity_schedule
		// nên plan session vẫn idle — coi rally là chủ quyền PK Team tương đương.
		input.LeaderLockNpcID = leaderHit
	}
	if scanAll {
		for _, npcID := range []uint32{holdNpcID, leaderHit, defenseTarget, retaliationTarget} {
			if npcID == 0 || phase6CandidatePresent(input.Candidates, npcID) {
				continue
			}
			if entity, known := b.world.Entity(npcID); known {
				input.Candidates = append(input.Candidates, b.phase6TargetCandidate(snapshot, entity))
			}
		}
	}
	// [FIX_ACTIVITY_HOSTILITY 2026-09-03] TRONG GIỜ HOẠT ĐỘNG THÌ KHÔNG CÒN
	// LUYỆN CÔNG, nên cổng dưới đây là ĐƯỜNG DUY NHẤT mở quyền đánh người chơi.
	//
	// Hai chỗ hỏng, cả hai đều đo được trên log 03/09/2026:
	//
	// 1. THIẾU SĂN BOSS. Danh sách chỉ có Tống Kim và Bạch Hổ Đường, trong khi
	//    vận hành chạy ba hoạt động. Giờ săn boss server ép cả map sang Đồ Sát
	//    (map.lua, xem MEMORY §giờ boss), tức mọi bot khác bang là địch hợp lệ
	//    của nhau — mà bot vẫn cấm nhau vì WORLD_BOSS không nằm trong cổng này.
	//
	// 2. ĐÒI BINDING HOÀN CHỈNH. Trong 320/320 dòng PHASE7_ACTIVITY_STATE của
	//    lượt Tống Kim 03/09, has_binding=false và phase=IDLE — nên cả
	//    ActivityGate==EventActive lẫn ActivityBinding.Complete() đều sai, cổng
	//    không bao giờ mở, và 298 nhân vật cùng đứng trên map 1638 chạy xuyên
	//    qua nhau. Chốt "đang ở bản đồ chiến trường của đúng hoạt động đang
	//    chạy" là bằng chứng ĐỦ MẠNH và luôn có, không phụ thuộc vào việc
	//    Director có kịp bind hay không.
	//
	// An toàn KHÔNG đổi: ba lưới lọc bên dưới vẫn nguyên vẹn —
	// playerRelationAllowsTarget (cùng tộc/bang/liên minh/tổ đội, người luyện
	// công, tân thủ), phase6CurrentCampHostility (cùng phe), và dây xích/tầm
	// với. Cổng này chỉ thôi bắt bot đứng nhìn kẻ mà server đã xếp là địch.
	activityHostilityFamily := snapshot.Event.ActivityType == ActivityTongKim ||
		snapshot.Event.ActivityType == ActivityBHD ||
		snapshot.Event.ActivityType == ActivityWorldBoss
	allowActivityHostility := snapshot.Event.Active && snapshot.Event.ActivityKnown &&
		activityHostilityFamily &&
		(snapshot.Event.ActivityGate == ActivityGateEventActive &&
			snapshot.Event.ActivityBinding.Complete() &&
			snapshot.Event.ActivityBinding.Type == snapshot.Event.ActivityType ||
			b.phase6OnActivityBattleground(snapshot))
	// CHÍNH MÌNH ĐANG BẬT PK thì bảng quan hệ được quyền quyết định, không cần
	// đợi bị đánh trước.
	//
	// Đây là cách client làm: AutoAi::PlayerCanAttack chỉ hỏi đúng
	// KNpcRelation::CheckRelationSet(..., relation_enemy) — không hề có khái
	// niệm "phải bị đánh trước". Cùng một bảng quan hệ ấy quyết định màu thanh
	// máu, nên thứ người vận hành nhìn thấy đổi màu trên giao diện chính là thứ
	// bot phải coi là địch.
	//
	// An toàn nằm ở chính bảng quan hệ chứ không ở cổng này, và nó tự khoá:
	//
	//	- fnEnemy loại ngay khi MỘT trong hai bên ở chế độ luyện công
	//	  (emKPK_STATE_PRACTISE = 0) — xem playerRelationAllowsTarget. Bot để chế
	//	  độ luyện công thì tập hợp mục tiêu người chơi luôn rỗng.
	//	- cùng tộc / cùng bang / cùng liên minh / cùng tổ đội đều bị loại.
	//	- phase6CurrentCampHostility loại người cùng phe, và chỉ mở khi có bên
	//	  bật Đồ Sát hoặc hai bên khác phe.
	//
	// Nói cách khác: mở cổng này KHÔNG làm bot đi gây sự. Nó chỉ thôi bắt bot
	// đứng nhìn một người mà chính server đã xếp là địch.
	// Chế độ PK CỦA CHÍNH MÌNH phải đọc từ gói cờ trả thẳng, không đợi đồng bộ
	// vòng tròn.
	//
	// world.Self().PKMode chỉ được đặt trong applyPlayerSync, tức gói
	// s2c_syncplayer — thứ server rải theo vòng tròn mỗi khung hình một npc cho
	// mỗi region, nên trễ 5–10 giây. Trong khi đó server trả cờ PK mới NGAY trên
	// kênh riêng (ProtocolNormalFlagS2C), và selfDefenseController đã đọc sẵn
	// vào d.pkMode.
	//
	// Đó chính là quãng "thấy chuyển PK mà 5-6 giây sau mới bắt đầu đánh": gói
	// đổi chế độ đi và về gần như tức thì, nhưng cổng này vẫn nhìn vào bản chụp
	// cũ nên tập mục tiêu người chơi còn rỗng suốt quãng chờ đồng bộ.
	//
	// Vẫn giữ đường ảnh chụp làm dự phòng cho lúc chưa nhận được gói cờ nào.
	// CHẾ ĐỘ PK CỦA CHÍNH MÌNH KHÔNG MỞ ĐƯỢC QUYỀN ĐÁNH NGƯỜI LẠ.
	//
	// Ở đây từng có selfPKFighting: hễ chế độ PK của bot khác Hoà Bình thì
	// allowRelationHostility bật, và phase6ApplyHostilePlayerPolicy khi đó cho
	// phép MỌI người chơi nhìn thấy được — không kiểm tổ đội, không kiểm ai đánh
	// ai. Lưới an toàn cuối (NPCOnlyTargeting: trên tuyến train chỉ đánh quái)
	// cũng bị chính cờ đó tắt.
	//
	// Lập luận bảo vệ nó là "bảng quan hệ tự lọc, fnEnemy loại ngay khi MỘT
	// trong hai bên ở chế độ luyện công". Lập luận đó thủng đúng ở nơi nguy
	// hiểm nhất: script bản đồ có quyền ép cả map sang Đồ Sát
	// (me.nPkModel = emKPK_STATE_BUTCHER). Khi đó KHÔNG CÒN AI ở luyện công, nên
	// lưới lọc rỗng sạch và mọi bot khác bang thành mục tiêu hợp lệ của mọi bot
	// khác — cả bản đồ đánh nhau vì một cờ do server đặt, không phải vì ai bị
	// đánh.
	//
	// Cờ ấy cũng không phân biệt được "bot tự xin đổi PK" với "server ép đổi",
	// nên không có cách nào giữ nó mà vẫn đúng luật vận hành đã chốt
	// (02/09/2026): "tôi đánh team nào thì team đó phản kháng thôi".
	//
	// Hai đường đánh loạn HỢP LỆ vẫn nguyên vẹn, và chúng có phạm vi rõ ràng:
	// allowActivityHostility (Tống Kim, Bạch Hổ Đường) và rallyCombatAdmissionOpen
	// (chiến trường Hán Thủy). Ngoài hai chỗ đó, bot chỉ đánh đúng kẻ đã đánh
	// mình hoặc đánh đồng đội mình — qua defenseTarget/retaliationTarget/leaderHit
	// và sổ kẻ địch dùng chung của TỔ ĐỘI.
	// ĐỨNG TRÊN TOẠ ĐỘ TRAIN THÌ BẢNG QUAN HỆ ĐƯỢC QUYẾT ĐỊNH.
	//
	// Chốt của vận hành (02/09/2026): *"nó bật PK là nó chuẩn bị đánh mình đó,
	// có thể bụp nó luôn, miễn là nhân vật đã tới toạ độ train"*. Và tài liệu
	// mục 1: *"quét thấy thanh máu có màu sắc khác khi các tổ đội đang train
	// thì tự động ưu tiên đánh nhân vật đó, bỏ qua npc"*.
	//
	// Thanh máu đổi màu CHÍNH LÀ bảng quan hệ: client tô màu bằng cùng
	// KNpcRelation::CheckRelationSet mà AutoAi::PlayerCanAttack hỏi. Nên "thấy
	// màu khác thì đánh" dịch đúng ra là "để ResolveHostility +
	// playerRelationAllowsTarget quyết định", không phải chờ ăn đòn trước.
	//
	// Điều kiện CombatReady là hàng rào mà chốt vận hành nêu ra: ĐÃ TỚI chỗ
	// đứng được giao. Nhân vật đang đi đường không mở cổng này, nên bot không
	// bao giờ rẽ ngang đi gây sự — nó chỉ giữ chỗ đứng của mình.
	//
	// Ba lưới lọc vẫn nguyên và chúng mới là thứ giữ an toàn:
	//   - playerRelationAllowsTarget loại người ở chế độ luyện công, người mới
	//     (chưa môn phái / dưới cấp 50), người đang được bảo hộ, và cùng
	//     tộc/bang/liên minh/tổ đội.
	//   - Dây xích quanh đội trưởng + tầm với vẫn giới hạn ai với tới được.
	//   - Trong hoạt động (Tống Kim, BHD, boss) NPCOnlyTargeting đã tự tắt, nên
	//     cổng này không chồng lên allowActivityHostility.
	//
	// RỦI RO CÒN LẠI, ghi ra để người vận hành thấy: script bản đồ có quyền ép
	// cả map sang Đồ Sát (me.nPkModel = emKPK_STATE_BUTCHER, xem
	// PHASE10-SPEC.md §2). Trong khung giờ đó không còn ai ở luyện công, nên
	// hai bot KHÁC BANG trên cùng một bãi là mục tiêu hợp lệ của nhau. Hàng rào
	// duy nhất khi ấy là cùng bang/cùng tộc — nên hạm đội phải xếp mỗi bãi
	// train về cùng một bang.
	atTrainingSpot := b.training != nil && b.training.CombatReady()
	allowRelationHostility := allowActivityHostility || b.rallyCombatAdmissionOpen(now) ||
		atTrainingSpot
	b.phase6ApplyHostilePlayerPolicy(input.Candidates, leaderHit, leaderHitValid,
		defenseTarget, defenseTargetValid, allowRelationHostility, now)
	// Kẻ vừa đánh mình được bỏ qua bảng doanh trại, và được xét ĐÁNH ĐƯỢC theo
	// đúng luật của một con quái.
	//
	// Vì sao phải chạm tới Attackable: ứng viên Kind==1 phải qua thêm một vế mà
	// Kind==0 không có — `attackable = ... && HasFightMode && FightMode`
	// (phase6TargetCandidateWithFullSync). Cờ m_FightMode chỉ về theo gói đồng
	// bộ đầy đủ, mà PHASE10-SPEC.md §1.3 đã cảnh báo thẳng: chốt theo
	// m_FightMode ở TẦNG CHỌN MỤC TIÊU là cách chắc chắn để không đánh một đòn
	// nào (Battle:SignUp đặt cả hai phe về 0 lúc vào Tống Kim).
	//
	// Với đúng kẻ vừa đánh mình thì bot có bằng chứng TRỰC TIẾP và mới hơn mọi
	// cờ đồng bộ: gói chiêu thức 93/133 vừa nhắm vào mình. Nên ở đây ứng viên
	// đó được xét bằng chính công thức của quái — còn sống, có máu, máu còn
	// tươi — chứ không phải bằng một cờ có thể chưa bao giờ về.
	//
	// KHÔNG nới cho ai khác: vòng lặp chỉ chạm đúng defenseTarget/
	// retaliationTarget, và cả hai đều đã khoá về đúng một npc id.
	if defenseTargetValid || retaliationValid {
		for index := range input.Candidates {
			candidate := &input.Candidates[index]
			if candidate.Kind != 1 {
				continue
			}
			if defenseTargetValid && candidate.NpcID == defenseTarget ||
				retaliationValid && candidate.NpcID == retaliationTarget {
				candidate.ForceHostile = true
				candidate.KindAllowed = true
				candidate.Denied = false
				candidate.Attackable = gscombat.BoolObservation{
					Value: candidate.Vitals.MaxLife > 0,
					Meta:  candidate.Vitals.Meta,
				}
			}
		}
	}
	// NGƯỜI CHƠI ĐI TRƯỚC QUÁI, không phải ngược lại.
	//
	// Chốt vận hành (02/09/2026): *"còn phải ưu tiên bụp nó trước, chứ không
	// phải là ưu tiên npc"*, và tài liệu mục 1: *"tự động ưu tiên đánh nhân vật
	// đó, bỏ qua npc"*.
	//
	// Không thể để bậc so sánh máu/khoảng cách quyết định: một con quái đầy máu
	// đứng sát chân luôn thắng một người chơi cách vài ô, nên "cho người chơi
	// vào danh sách" mà không xếp bậc thì bot vẫn đánh quái tới hết trận.
	//
	// ActivityPolicyRank là bậc SẴN CÓ, xếp ngay sau LeaderLockRank và trước
	// mọi bậc máu (CompareTargetKeys). Trước thay đổi này chưa nơi nào trong
	// botbehavior đặt nó, nên nó luôn bằng 0 cho tất cả — tức là một bậc đang
	// bỏ trống, đúng chỗ để diễn đạt luật này mà không phải thêm trường mới.
	//
	// Chỉ xếp bậc khi người chơi ĐƯỢC PHÉP làm mục tiêu. Ngoài lúc đó, mọi ứng
	// viên giữ nguyên bậc 0 và thứ tự cũ không đổi một li.
	if b.phase6PlayerTargetsAllowed(now) || allowActivityHostility {
		// Bạch Hổ Đường: người chơi địch vẫn bậc cao nhất (luật "đi vòng quanh
		// map tìm và tiêu diệt địch"), boss đài xếp ngay sau, quái lính sau
		// cùng. Boss là chìa khoá mở cửa lên tầng, không phải quái lính.
		bhdActive := snapshot.Event.ActivityKnown && snapshot.Event.ActivityType == ActivityBHD &&
			snapshot.Event.ActivityBinding.Type == ActivityBHD
		// [FIX_BOSS_TARGET_PRIORITY 2026-09-04] Săn boss Võ Lâm Cao Thủ: cùng
		// luật — người chơi khác phe bậc cao nhất (owner chốt 04/09/2026: "gặp
		// boss và bot AI bên phe khác thì ưu tiên đánh người chơi khác phe"),
		// boss xếp ngay sau (nó là mục tiêu phải diệt mới có thưởng), quái lính
		// sau cùng. Điều kiện cũ chỉ mở bảng xếp hạng khi
		// phase6PlayerTargetsAllowed (đang bị đánh hoặc đã đứng xong chỗ train)
		// — bot săn boss vừa tới nơi, chưa bị ai đánh thì bảng không chạy, bot
		// cày boss trong khi kẻ địch đứng cạnh.
		worldBossActive := snapshot.Event.ActivityKnown && snapshot.Event.ActivityType == ActivityWorldBoss &&
			snapshot.Event.ActivityBinding.Type == ActivityWorldBoss
		worldBossBossTemplate := uint16(0)
		if worldBossActive && b.worldBoss != nil {
			worldBossBossTemplate = b.worldBoss.HuntTemplateID()
		}
		for index := range input.Candidates {
			candidate := &input.Candidates[index]
			if candidate.Kind == 1 {
				candidate.ActivityPolicyRank = 0
				continue
			}
			if bhdActive {
				if bhdBossTemplates[candidate.TemplateID] {
					candidate.ActivityPolicyRank = 1
				} else {
					candidate.ActivityPolicyRank = 2
				}
				continue
			}
			if worldBossActive && worldBossBossTemplate != 0 {
				if candidate.TemplateID == worldBossBossTemplate {
					candidate.ActivityPolicyRank = 1
				} else {
					candidate.ActivityPolicyRank = 2
				}
				continue
			}
			candidate.ActivityPolicyRank = 1
		}
	}
	if b.training != nil && b.training.NPCOnlyTargeting(now) &&
		!b.phase6PlayerTargetsAllowed(now) {
		// Trên tuyến luyện cấp chỉ đánh quái — TRỪ đúng người vừa đánh mình.
		//
		// Bản cũ chặn thẳng mọi ứng viên Kind==1 ở đây, kể cả người đã được
		// phase6ApplyHostilePlayerPolicy cho phép vì là kẻ tấn công. Đó là nút
		// cuối cùng làm bot đứng yên chịu đòn: mục tiêu đã chọn xong rồi bị gạch
		// lại ngay trước khi ra quyết định. Ba ngoại lệ dưới đây giữ nguyên.
		//
		// Điều kiện "trừ khi chính bot đang bật PK" đã bị bỏ cùng selfPKFighting:
		// một cờ PK do script bản đồ ép không phải là lệnh đánh loạn. Xem chú
		// thích ở allowRelationHostility.
		for index := range input.Candidates {
			candidate := &input.Candidates[index]
			if candidate.Kind != 1 {
				continue
			}
			if retaliationValid && candidate.NpcID == retaliationTarget ||
				defenseTargetValid && candidate.NpcID == defenseTarget ||
				leaderHitValid && candidate.NpcID == leaderHit {
				candidate.KindAllowed = true
				candidate.Denied = false
				continue
			}
			candidate.Denied = true
		}
	}
	input.HoldNpcID = holdNpcID
	input.HoldSince = holdSince
	input.SwitchGrace = phase6TargetSwitchGrace
	input.SwitchHPBand = phase6SwitchHPBand
	return input, true
}

func phase6CandidatePresent(candidates []gscombat.TargetCandidate, npcID uint32) bool {
	for _, candidate := range candidates {
		if candidate.NpcID == npcID {
			return true
		}
	}
	return false
}

// phase6PartyHostileAttacker trả kẻ tấn công MỚI NHẤT mà TỔ ĐỘI đã ghi nhận,
// kể cả khi chính bot này không thấy gói chiêu nào.
//
// [FIX_PARTY_RETALIATE 2026-09-03] VÌ SAO CẦN.
//
// Gói chiêu thức 93/133 chỉ tới những người ĐANG Ở TRONG VÙNG của kẻ bắn, nên
// trong một PT sáu người bị đánh, chỉ vài người đọc được nó. Bản trước chỉ
// những người đó gọi noteLocalAttack, tức chỉ họ đổi chế độ PK. Những người còn
// lại đứng ở Luyện Công, mà fnEnemy loại ngay khi MỘT trong hai bên ở Luyện
// Công (knpcrelation.cpp:275 chốt m_FightMode, và bảng quan hệ chốt PK mode) —
// nên họ không đánh được ai dù mục tiêu đã được mở khoá.
//
// Vận hành mô tả đúng hiện tượng này (mục 2, 03/09): "team DươngQuá bật PK
// không đồng đều, Hồng Thất và Tiểu Long Nữ không bật PK".
//
// Sổ kẻ địch dùng chung của PT (phase6HostilePlayers) đã có sẵn và đã được
// dùng để MỞ KHOÁ mục tiêu cho cả đội. Đây chỉ là đọc thêm nó cho việc thứ hai:
// đổi chế độ PK. Không tốn một gói mạng nào — sổ nằm trong cùng tiến trình.
func (b *Bot) phase6PartyHostileAttacker(now time.Time) (uint32, bool) {
	if b == nil {
		return 0, false
	}
	key := b.phase6HostilePlayerKey()
	// Khoá dự phòng theo con trỏ bot là sổ RIÊNG của chính nó — đọc lại chính
	// mình thì không có gì để lan.
	if key.bot != nil {
		return 0, false
	}
	value, found := phase6HostilePlayers.Load(key)
	if !found {
		return 0, false
	}
	party := value.(*phase6HostileParty)
	party.mu.RLock()
	defer party.mu.RUnlock()
	var latestNpcID uint32
	var latestUntil time.Time
	for npcID, until := range party.attackers {
		if !now.Before(until) {
			continue
		}
		if latestNpcID == 0 || until.After(latestUntil) {
			latestNpcID, latestUntil = npcID, until
		}
	}
	return latestNpcID, latestNpcID != 0
}

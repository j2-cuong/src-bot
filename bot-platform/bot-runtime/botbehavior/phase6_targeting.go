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
	phase6TargetSwitchGrace = 2 * time.Second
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
	if err != nil || cast.MpsX != -1 {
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
	if cast.LauncherID == 0 || cast.MpsY <= 0 {
		return
	}
	// Most observed casts target an enemy. Resolve the party target first so
	// the common path avoids a second member-by-member world scan.
	if !b.phase6PartyMemberNpcID(uint32(cast.MpsY)) {
		return
	}
	targetNPCID := uint32(cast.MpsY)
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
	if !known || launcher.Kind != 1 || b.phase6PartyMemberNpcID(cast.LauncherID) {
		return
	}
	if !phase6HostileCastEvidence(cast) {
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
		b.selfDefense.noteLocalAttack(cast.LauncherID, launcher.PlayerID, now)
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

// phase6ApplyHostilePlayerPolicy evaluates all visible player candidates under
// one read lock. Combat target scans are frequent and a per-candidate RLock
// causes needless contention when many bots share the same party registry.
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
	if lockedNpcID == 0 && defenseTargetValid {
		input.LeaderLockNpcID = defenseTarget
	} else if lockedNpcID == 0 && leaderHitValid {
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
	allowActivityHostility := snapshot.Event.Active && snapshot.Event.ActivityKnown &&
		snapshot.Event.ActivityGate == ActivityGateEventActive &&
		snapshot.Event.ActivityBinding.Complete() &&
		(snapshot.Event.ActivityType == ActivityTongKim &&
			snapshot.Event.ActivityBinding.Type == ActivityTongKim ||
			snapshot.Event.ActivityType == ActivityBHD &&
				snapshot.Event.ActivityBinding.Type == ActivityBHD)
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
	allowRelationHostility := allowActivityHostility || b.rallyCombatAdmissionOpen(now)
	b.phase6ApplyHostilePlayerPolicy(input.Candidates, leaderHit, leaderHitValid,
		defenseTarget, defenseTargetValid, allowRelationHostility, now)
	// Kẻ vừa đánh mình được bỏ qua bảng doanh trại. Xem TargetCandidate.ForceHostile.
	if defenseTargetValid || retaliationValid {
		for index := range input.Candidates {
			candidate := &input.Candidates[index]
			if candidate.Kind != 1 {
				continue
			}
			if defenseTargetValid && candidate.NpcID == defenseTarget ||
				retaliationValid && candidate.NpcID == retaliationTarget {
				candidate.ForceHostile = true
			}
		}
	}
	if b.training != nil && b.training.NPCOnlyTargeting(now) {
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

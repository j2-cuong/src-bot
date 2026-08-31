package botbehavior

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// phase6MaxCastRangeMPS là trần tuyệt đối của tầm thi triển đọc từ bảng kỹ
// năng. Chiêu công kích xa nhất trong bảng là 800 MPS; 1000 là tầm của Khinh
// công (kỹ năng 10) và không phải chiêu tấn công. Trần này chỉ để một dòng dữ
// liệu hỏng không biến thành một cú đuổi vô tận.
const phase6MaxCastRangeMPS = uint32(1000)

// phase6ServerFramesPerSecond là nhịp khung hình của GameServer. Mọi con số thời
// gian trong bảng kỹ năng gốc (TimePerCast, StateTime) đều tính bằng khung hình.
const phase6ServerFramesPerSecond = 18.0

// phase6RouteCombatPolicy là ba câu trả lời rút TỪ BẢNG KỸ NĂNG cho một route
// Ở MỘT CẤP ĐỘ: có đánh được trên lưng ngựa không, tầm XA NHẤT của vòng chiêu,
// và tầm mà vòng chiêu thật sự CẦN để chạy trọn vẹn.
type phase6RouteCombatPolicy struct {
	mounted bool
	// rangeMPS là tầm XA NHẤT — bán kính quét mục tiêu.
	rangeMPS uint32
	// engageMPS là tầm GẦN NHẤT mà một chiêu SÁT THƯƠNG của vòng chiêu đòi hỏi:
	// khoảng cách mà đứng ở đó thì cả vòng chiêu dùng được, không chỉ chiêu tầm
	// xa nhất. Xem phase6RouteEngageRangeMPS. Bằng 0 nghĩa là route không có
	// chiêu sát thương nào bị ràng buộc khoảng cách ở cấp này.
	engageMPS uint32
}

var phase6RouteCombatCache struct {
	sync.Once
	// byRouteLevel khoá theo (faction, route, level). Cấp độ là một phần của
	// khoá vì bảng vòng chiêu gắn MinLevel/MaxLevel cho từng dòng, và một chiêu
	// chưa tới cấp thì KHÔNG được góp mặt vào bất kỳ câu trả lời nào.
	//
	// Vì sao chuyện này quan trọng: route 3:2 (Đường Môn) có Tang Hồn Đinh tầm
	// 800 nhưng đòi cấp 120, còn chiêu dùng được ở cấp 80 chỉ tầm 520. Bản cũ
	// lấy MAX trên MỌI dòng nên trả về 800, tức bán kính quét mục tiêu rộng hơn
	// tầm đánh thật 280 MPS. Hậu quả đo được trên log 30/08/2026: HoắcĐô chọn
	// mục tiêu ở 474–734 MPS rồi tự trả block_reason=rotation_target_out_of_range
	// 28 lần, ThiênNhận 23 lần — đúng "trong phạm vi của nó có npc mà nó không
	// đánh" ở mục 3.
	byRouteLevel map[uint32]phase6RouteCombatPolicy
}

func phase6RouteKey(faction, route uint8) uint16 {
	return uint16(faction)<<8 | uint16(route)
}

func phase6RouteLevelKey(faction, route, level uint8) uint32 {
	return uint32(faction)<<16 | uint32(route)<<8 | uint32(level)
}

// phase6RuleAppliesAtLevel áp đúng cửa sổ cấp độ của một dòng vòng chiêu.
// MaxLevel = 0 nghĩa là không có trần, theo quy ước của bảng sinh tự động.
func phase6RuleAppliesAtLevel(rule gsfightplan.RotationRule, level uint8) bool {
	if level < rule.MinLevel {
		return false
	}
	return rule.MaxLevel == 0 || level <= rule.MaxLevel
}

func phase6ParseRouteKey(key string) (uint16, bool) {
	parts := strings.SplitN(key, ":", 2)
	if len(parts) != 2 {
		return 0, false
	}
	faction, errFaction := strconv.ParseUint(parts[0], 10, 8)
	route, errRoute := strconv.ParseUint(parts[1], 10, 8)
	if errFaction != nil || errRoute != nil || faction == 0 || route == 0 {
		return 0, false
	}
	return phase6RouteKey(uint8(faction), uint8(route)), true
}

// phase6RouteCombatPolicyFor dựng bảng chính sách chiến đấu theo route MỘT LẦN,
// đọc thẳng từ gsfightplan thay vì chép tay.
//
// Cột HorseLimit của bảng kỹ năng gốc (kfightskilltemplate.cpp:67) được
// KNpcSkill::CanCastOutSkill diễn giải đúng ba giá trị (knpcskill.cpp:1613):
//
//	0 = không hạn chế, 1 = chỉ dùng được khi KHÔNG cưỡi ngựa,
//	2 = chỉ dùng được khi ĐANG cưỡi ngựa.
//
// Một route đánh được trên ngựa khi KHÔNG chiêu công kích nào của nó đòi xuống
// ngựa: chỉ cần một chiêu HorseLimit == 1 là vòng chiêu gãy giữa chừng và nhân
// vật đứng chịu đòn.
func phase6RouteCombatPolicyFor(faction, route, level uint8) phase6RouteCombatPolicy {
	if faction == 0 || route == 0 {
		return phase6RouteCombatPolicy{}
	}
	phase6RouteCombatCache.Do(func() {
		data := gsfightplan.Canonical()
		byRouteLevel := make(map[uint32]phase6RouteCombatPolicy)
		dismount := make(map[uint32]bool)
		engage := make(map[uint32]uint32)
		for _, rule := range data.Rotations {
			if _, combat := phase6RotationCombatActions[rule.Action]; !combat {
				continue
			}
			routeKey, ok := phase6ParseRouteKey(rule.RouteKey)
			if !ok {
				continue
			}
			profile, known := data.Profile(rule.SkillID)
			radius := uint32(rule.AttackRadiusMPS)
			if radius == 0 && known && profile.AttackRadiusMPS > 0 {
				radius = uint32(profile.AttackRadiusMPS)
			}
			if radius > phase6MaxCastRangeMPS {
				radius = phase6MaxCastRangeMPS
			}
			// Chỉ chiêu SÁT THƯƠNG mới đặt ra yêu cầu về chỗ đứng. Debuff và
			// khống chế tầm xa là thứ bắn thêm khi tiện, không phải lý do để
			// dừng chân ở vành ngoài.
			//
			// IgnoreDistance KHÔNG còn được dùng để loại: cột đó chỉ nói
			// "server sẽ không trả RADIUSERR cho lần thi triển này", chứ không
			// nói chiêu đó không có tầm. Bảng gốc chứng minh: Mục Dã Lưu Tinh
			// (skill 123, chiêu đánh CHÍNH của Thúy Yên Đao ở cấp 50–89) có
			// IgnoreDistance=1 nhưng AttackRadius=80 và IsUseAR=1 — nó là chiêu
			// phóng ám khí, server không chặn lúc bấm, nhưng chỗ đứng đúng vẫn là
			// 80 MPS.
			//
			// Đo trên log 30/08/2026, CôngTônChỉ (Thúy Yên Đao): 460 lượt thi
			// triển skill 123 với khoảng cách TRUNG VỊ 502 MPS, bách phân vị 90
			// là 742, xa nhất 904 — trong khi tầm khai báo của chính chiêu đó là
			// 80. Đó là "Thúy Yên Đao là đánh tầm gần, sao nó đứng xa thế".
			//
			// radius > 0 vẫn giữ nguyên và nó là cái chốt thật: chiêu nào không
			// khai báo tầm (Dạ Lai Tây Phong, radius=0) mới thật sự không ràng
			// buộc chỗ đứng.
			damage := rule.Action == gsfightplan.ActionPrimaryAttack ||
				rule.Action == gsfightplan.ActionAttack ||
				rule.Action == gsfightplan.ActionAlternateAttack ||
				rule.Action == gsfightplan.ActionFillerAttack
			needsRange := damage && radius > 0
			// Cửa sổ cấp độ của MỘT dòng có thể hở ở phía trên (MaxLevel = 0).
			// Duyệt tới trần của kiểu uint8 là đủ và vẫn hữu hạn.
			maxLevel := rule.MaxLevel
			if maxLevel == 0 {
				maxLevel = ^uint8(0)
			}
			for candidate := rule.MinLevel; ; candidate++ {
				key := uint32(routeKey)<<8 | uint32(candidate)
				if !known || profile.HorseLimit == 1 {
					dismount[key] = true
				}
				policy := byRouteLevel[key]
				if radius > policy.rangeMPS {
					policy.rangeMPS = radius
				}
				byRouteLevel[key] = policy
				if needsRange {
					if current, seen := engage[key]; !seen || radius < current {
						engage[key] = radius
					}
				}
				if candidate == maxLevel {
					break
				}
			}
		}
		for key, policy := range byRouteLevel {
			policy.mounted = !dismount[key]
			if policy.rangeMPS < phase6SafeCastMax {
				policy.rangeMPS = phase6SafeCastMax
			}
			policy.engageMPS = engage[key]
			byRouteLevel[key] = policy
		}
		phase6RouteCombatCache.byRouteLevel = byRouteLevel
	})
	policy, known := phase6RouteCombatCache.byRouteLevel[phase6RouteLevelKey(faction, route, level)]
	if !known {
		return phase6RouteCombatPolicy{rangeMPS: phase6SafeCastMax}
	}
	return policy
}

// phase6RouteEngageRangeMPS là khoảng cách mà nhân vật PHẢI tiến vào thì cả
// vòng chiêu của nó mới chạy được, chứ không phải khoảng cách của riêng chiêu
// đang sẵn sàng.
//
// Vì sao phải tách khỏi phase6RouteCastRangeMPS: nhánh tiến vào lấy tầm của
// chiêu ĐẦU TIÊN sẵn sàng theo thứ tự ưu tiên, và với Thiên Vương Thương (2:1)
// dòng ưu tiên cao nhất ở cấp 80 là Đoạn Hồn Thích — tầm 550, hồi 3 giây. Chiêu
// đánh CHÍNH của nó, Dương Quan Tam Điệp, chỉ với tới 140.
//
// Hệ quả đo được trên log 30/08/2026 (DươngKhang, 35 phút): chân dừng ở
// 0,9 × 550 = 495 MPS, rồi đứng đó bắn đúng một chiêu — 164 lần Đoạn Hồn Thích
// đối lại 91 lần Dương Quan Tam Điệp, và giữa hai lần đó là
// block_reason=rotation_target_out_of_range. Đúng "đánh thì không đánh, dùng
// mỗi Đoạn Hồn Thích lao tới npc" ở mục 2.
//
// Lấy tầm NHỎ NHẤT trong các chiêu sát thương dùng được ở cấp hiện tại thì chỗ
// đứng thoả mãn TẤT CẢ: tanker cận chiến áp sát thật, còn route tầm xa
// (Đường Môn 520, Ngũ Độc 520–640) giữ nguyên chỗ đứng cũ vì chiêu sát thương
// của nó vốn đã cùng một tầm.
//
// Trả về 0 khi route không có chiêu sát thương nào bị ràng buộc khoảng cách ở
// cấp này (Côn Lôn 6:2 cấp 80 chỉ có chiêu IgnoreDistance); nơi gọi phải tự
// lùi về tầm của chính chiêu sắp bắn.
func phase6RouteEngageRangeMPS(faction, route, level uint8) uint32 {
	return phase6RouteCombatPolicyFor(faction, route, level).engageMPS
}

// phase6CanFightMounted cho biết route này có thi triển được cả vòng chiêu trên
// lưng ngựa không.
//
// Bản cũ chép tay "1:1 || 3:2 || 5:2" và thiếu đúng hai route mà bảng dữ liệu
// cho phép: 4:1 Ngũ Độc Đao và 11:1 Minh Giáo Chùy. Đo trên log 26/08/2026:
// 241 trong 872 dòng PK_IDLE_NO_TARGET mang block_reason=combat_mounted, và
// trong PT của ShaoKahn chỉ Nga My Phụ Trợ (5:2) vào đánh ngay — đúng hai hiện
// tượng người vận hành mô tả ở mục 4 và mục 9.
func phase6CanFightMounted(faction, route, level uint8) bool {
	return phase6RouteCombatPolicyFor(faction, route, level).mounted
}

// phase6RouteCastRangeMPS là tầm thi triển XA NHẤT của route, dùng làm bán kính
// quét mục tiêu. Server chỉ đòi `nDistance <= GetAttackRadius()` của CHÍNH chiêu
// đang bắn (knpcskill.cpp:559), nên ép mọi route về 520 MPS là tự thu hẹp tầm
// đánh của những chiêu tầm 640 và 800.
func phase6RouteCastRangeMPS(faction, route, level uint8) uint32 {
	policy := phase6RouteCombatPolicyFor(faction, route, level)
	if policy.rangeMPS < phase6SafeCastMax {
		return phase6SafeCastMax
	}
	return policy.rangeMPS
}

// phase6PartyTargetGapGiveUp là ĐÁY của khoảng follower nhường quyền quét mục
// tiêu cho đội trưởng.
//
// Nhường là đúng: giữa 100–200 thực thể, để cả sáu người cùng duyệt một danh
// sách là lãng phí thật. Nhưng điều kiện nhường (hasOwner) chỉ chứng minh đội
// trưởng còn online, KHÔNG chứng minh nó đang quét. Quá mốc này mà vẫn chưa có
// mục tiêu chung thì tự quét — chậm một nhịp còn hơn cả PT đứng nhìn.
//
// Ba giây ≈ nửa vòng đồng bộ round-robin của một region đông, đủ để đội trưởng
// công bố trong trường hợp bình thường.
const phase6PartyTargetGapGiveUp = 3 * time.Second

const (
	phase6EmeiFaction       uint8  = 5
	phase6EmeiSupportRoute  uint8  = 2
	phase6EmeiHealSkillID   int32  = 98
	phase6EmeiReviveSkillID int32  = 110
	phase6EmeiHealThreshold uint16 = 600
	phase6EmeiSupportMaxAge        = 2 * time.Second
)

// phase6RotationCombatActions là các nhóm hành động RotationEngine thi triển.
// buff/self_buff/team_buff/heal thuộc về BuffKeeper (spec 09), ngoại lệ heal
// và revive của Nga My Phụ Trợ được xử lý bằng policy target riêng bên dưới.
var phase6RotationCombatActions = map[gsfightplan.Action]struct{}{
	gsfightplan.ActionPrimaryAttack:   {},
	gsfightplan.ActionAttack:          {},
	gsfightplan.ActionAlternateAttack: {},
	gsfightplan.ActionFillerAttack:    {},
	gsfightplan.ActionControl:         {},
	gsfightplan.ActionDebuff:          {},
}

// rotationCastDriver thi triển chuỗi chiêu của rotation (spec 05) qua cast
// engine dùng chung. Driver READY đầu tiên theo thứ tự đăng ký thắng nên
// rotation đăng ký trước canary trong các cấu hình hoạt động mới.
type rotationCastDriver struct {
	bot *Bot
}

func newRotationCastDriver(bot *Bot) *rotationCastDriver {
	return &rotationCastDriver{bot: bot}
}

func (driver *rotationCastDriver) ID() string {
	return "rotation"
}

func (driver *rotationCastDriver) Plan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	if driver.bot == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "rotation_driver_unconfigured"
	}
	return driver.bot.phase6RotationCastPlan(snapshot, now)
}

// phase6RotationCastPlan duyệt rotation của route hiện tại theo thứ tự ưu
// tiên và chọn chiêu đầu tiên vượt qua mọi cổng (spec 05 §1.1):
//
//	learned (gói 217) → forbidAll (217 sub 5) → forbidSkill (217 sub 4)
//	→ [MinLevel, MaxLevel] → cooldown (Curve.At theo cấp kỹ năng, đồng hồ cục
//	bộ mốc gói 93, CDERR +1s) → vũ khí (WeaponLimit) → target hợp lệ
//	→ trong tầm (AttackRadiusMPS, cap SafeCastMax; IgnoreDistance bỏ qua)
//
// Không có chiêu nào vượt cổng là đứng yên hợp lệ (không phải lỗi).
func (b *Bot) phase6RotationCastPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	return b.phase6RotationPlan(snapshot, now, phase6PlanCast)
}

// phase6RotationApproachPlan chạy cùng các guard rotation nhưng cho phép trả
// plan khi mục tiêu còn ngoài tầm. Controller dùng plan này để đi tới mép tầm;
// cast task vẫn gọi phase6RotationCastPlan và không bao giờ bắn ngoài tầm.
func (b *Bot) phase6RotationApproachPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	return b.phase6RotationPlan(snapshot, now, phase6PlanApproach)
}

// phase6RotationHaltPlan trả lời câu hỏi của CHÂN ĐANG CHẠY: "đã tới chỗ dừng
// lại bắn được chưa?".
//
// Đây là chế độ thứ ba, và nó phải tồn tại riêng vì hai chế độ kia không trả
// lời được câu này. phase6RotationCastPlan đòi nhân vật đứng yên, mà chân thì
// đang chạy — hỏi nó lúc này thì câu trả lời luôn là "chưa". Còn
// phase6RotationApproachPlan bỏ luôn cổng tầm, nên nó nói "được" kể cả khi mục
// tiêu còn ở đầu kia bãi. Cả hai đều sai chỗ này.
//
// Halt bỏ ĐÚNG MỘT cổng: cổng đứng yên. Cổng tầm và cổng ngựa giữ nguyên, nên
// nó READY khi và chỉ khi dừng chân ngay tại đây là bắn được thật.
func (b *Bot) phase6RotationHaltPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	return b.phase6RotationPlan(snapshot, now, phase6PlanHalt)
}

// phase6PlanMode nói rõ CÂU HỎI mà một lượt duyệt vòng chiêu đang trả lời.
//
// Trước đây chỗ này là một biến bool tên allowOutOfRange, và nó gộp ba nới
// lỏng khác hẳn nhau vào một cái công tắc: bỏ cổng đứng yên, bỏ cổng ngựa, bỏ
// cổng tầm. Gộp như vậy thì chỉ diễn đạt được hai câu hỏi, trong khi mã cần
// ba — và câu thứ ba (của phase6StopApproachWithinCastRange) buộc phải mượn
// câu hỏi của cast, tạo ra một vòng khoá chết: muốn dừng chân thì phải có kế
// hoạch chiêu READY, mà kế hoạch chiêu chỉ READY khi chân đã dừng.
type phase6PlanMode uint8

const (
	// phase6PlanCast: "ngay bây giờ bắn được không?" — đủ mọi cổng.
	phase6PlanCast phase6PlanMode = iota
	// phase6PlanApproach: "có đáng đi tới không?" — bỏ cổng đứng yên, cổng
	// ngựa và cổng tầm, vì cả ba đều là thứ chuyến đi sinh ra để giải quyết.
	phase6PlanApproach
	// phase6PlanHalt: "chân đang chạy, dừng lại ngay đây thì bắn được chưa?"
	// — bỏ đúng cổng đứng yên.
	phase6PlanHalt
)

func (b *Bot) phase6RotationPlan(snapshot ServerSnapshot, now time.Time, mode phase6PlanMode) (Phase6CastPlan, TaskStatus, string) {
	if b == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "rotation_unconfigured"
	}
	if b.phase6SurvivalBlocksCombat(snapshot, now) {
		return Phase6CastPlan{}, TaskStatusParked, "combat_survival_active"
	}
	character := snapshot.Character
	if !character.IdentityKnown || character.Faction == 0 || character.Route == 0 {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "rotation_route_state_mismatch"
	}
	if !character.LevelKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "character_level_unknown"
	}
	if !character.LifeStateKnown || character.LifeState != CharacterLifeAlive || b.lifecycleBlocked ||
		character.CombatGeneration == 0 {
		return Phase6CastPlan{}, TaskStatusParked, "combat_lifecycle_blocked"
	}
	if !character.PositionKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "self_position_unknown"
	}
	if mode == phase6PlanCast && !b.phase6SelfAtRest(snapshot, now) {
		return Phase6CastPlan{}, TaskStatusWaitingData, "self_not_stably_stationary"
	}
	// Cổng NGỰA chỉ thuộc về câu hỏi của CAST.
	//
	// Halt hỏi "dừng chân ngay đây thì tới nơi chưa", và câu trả lời của nó là
	// điều kiện để LÀM hai việc: đứng yên, rồi xuống ngựa. Bắt nó phải đã ở dưới
	// đất trước khi được phép dừng chân là để điều kiện thoát tự phủ định điều
	// kiện vào — đúng cái bẫy mà phase6PlanMode sinh ra để gỡ cho cổng đứng yên,
	// nhưng cổng ngựa thì vẫn còn nguyên.
	//
	// Vòng khoá đo được trên log 31/08/2026: nhân vật đang cưỡi ngựa, chân đang
	// chạy dưới quyền FUTURE_TRAIN_REPEAT, mục tiêu ĐÃ trong tầm bắn. Halt hỏi
	// vòng chiêu -> vòng chiêu trả PARKED combat_mounted -> phase6StopApproachWithinCastRange
	// trả false -> cổng ra đòn trả "movement_in_progress" -> reconcilePhase6Cast
	// park ngay tại đó nên KHÔNG BAO GIỜ chạy tới phase6CastNeedsDismount (hàm
	// này còn đòi reason == "combat_mounted" và !mover.Busy()). Nhân vật cứ thế
	// vừa cưỡi ngựa vừa chạy qua chạy lại giữa đám quái mà không ra một đòn.
	//
	// Số đo: 505 dòng PK_IDLE_WITH_TARGET mang block_reason=movement_in_progress,
	// trong đó 198 dòng có distance_sq <= client_cast_range_mps², và 154/198 dòng
	// (78%) mang mounted=true kèm route_fights_mounted=false. Đội trưởng GreyWarden
	// (83cb6dd2347f) dính đúng thế này: 17 dòng movement_in_progress đều
	// movement_owner=FUTURE_TRAIN_REPEAT, mounted=true, needs_dismount=false.
	//
	// Bỏ cổng ngựa khỏi halt KHÔNG nới lỏng gì: halt không bắn, nó chỉ dừng chân.
	// Cổng TẦM giữ nguyên nên nó vẫn chỉ dừng khi thật sự tới nơi, và nhịp sau —
	// lúc Mover đã rảnh — cổng ra đòn trả đúng "combat_mounted" để nhánh xuống
	// ngựa nhận việc.
	if mode == phase6PlanCast {
		if !character.MountedKnown {
			return Phase6CastPlan{}, TaskStatusWaitingData, "mount_state_unknown"
		}
		if character.Mounted && !phase6CanFightMounted(character.Faction, character.Route, character.Level) {
			return Phase6CastPlan{}, TaskStatusParked, "combat_mounted"
		}
	}
	if !character.SafeZoneKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "safe_zone_unknown"
	}
	if character.SafeZone {
		return Phase6CastPlan{}, TaskStatusParked, "safe_zone"
	}
	if !snapshot.Skills.Known || snapshot.Skills.Generation != b.sessionObserverGeneration() {
		return Phase6CastPlan{}, TaskStatusWaitingData, "skill_snapshot_unknown"
	}
	if !snapshot.Skills.AllForbiddenKnown {
		return Phase6CastPlan{}, TaskStatusWaitingData, "skill_forbid_unknown"
	}
	if snapshot.Skills.AllForbidden != 0 {
		return Phase6CastPlan{}, TaskStatusParked, "all_skills_forbidden"
	}

	data := gsfightplan.Canonical()
	// Incomplete ally telemetry disables this support pass, not the whole Nga My
	// rotation. Crowded regions cannot refresh every party member within 2s.
	if supportPlan, supportStatus, supportReason := b.phase6EmeiSupportPlan(snapshot, now); supportStatus == TaskStatusReady ||
		supportStatus == TaskStatusFailedSafe {

		return supportPlan, supportStatus, supportReason
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	rules := b.phase6RotationRules(data, character.Faction, character.Route, character.Level)
	if len(rules) == 0 {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "rotation_route_unsupported"
	}

	blockedStatus := TaskStatusNotApplicable
	blockedReason := "rotation_no_rule_ready"
	for _, rule := range rules {
		skillLevel, learned := b.phase6RotationSkillLevel(snapshot, rule.SkillID)
		if !learned {
			continue
		}
		forbidden, known := b.phase6RotationSkillForbidden(snapshot, rule.SkillID)
		if !known {
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusWaitingData
				blockedReason = "skill_forbid_unknown"
			}
			continue
		}
		if forbidden != 0 {
			continue
		}
		// CỔNG HỒI CHIÊU CHỈ THUỘC VỀ CÂU HỎI CỦA CAST.
		//
		// Halt hỏi "chân đang chạy, dừng lại ngay đây thì tới nơi chưa" và
		// Approach hỏi "có đáng đi tới không". Hồi chiêu không trả lời được câu
		// nào trong hai câu đó: nó là một trạng thái tạm, và nó TỰ HẾT trong lúc
		// nhân vật đứng yên.
		//
		// Để nó ở đây là dựng lại đúng cái vòng tự phủ định mà phase6PlanMode
		// sinh ra để gỡ. Chuỗi thật: mục tiêu đã trong tầm -> chiêu chính đang
		// hồi -> halt trả COOLDOWN thay vì READY -> phase6StopApproachWithinCastRange
		// trả false -> cổng ra đòn trả "movement_in_progress" -> chân không dừng.
		// Nhịp sau chiêu đã hồi xong, nhưng chân vẫn đang chạy nên cổng ra đòn
		// vẫn chặn, và vòng lặp lại từ đầu. Nhân vật chạy xuyên qua mục tiêu.
		//
		// Số đo trên log 31/08/2026: 8.183 dòng PK_IDLE_WITH_TARGET, trong đó
		// 2.026 dòng mang movement_owner=FUTURE_COMBAT_APPROACH — tức chính
		// chuyến đi tiếp cận đang khoá đòn của mình — và
		// COMBAT_APPROACH_HALTED_IN_RANGE bằng 0 trong cả lượt.
		//
		// Bỏ cổng này khỏi halt/approach KHÔNG cho phép bắn sớm một đòn nào:
		// đường bắn thật vẫn là phase6PlanCast, và nó giữ nguyên cổng hồi chiêu.
		// Cái thay đổi là nhân vật ĐỨNG LẠI cạnh mục tiêu để chờ hồi chiêu, thay
		// vì chạy tiếp rồi bỏ lỡ cả cửa sổ.
		if mode == phase6PlanCast && b.phase6RotationSkillCooldown(rule.SkillID, now) {
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusCooldown
				blockedReason = "rotation_cooldown"
			}
			continue
		}
		profile, valid := data.Profile(rule.SkillID)
		if !valid {
			continue
		}
		if profile.WeaponLimit != 0 {
			if !weaponKnown {
				return Phase6CastPlan{}, TaskStatusWaitingData, "weapon_state_unknown"
			}
			if int16(weaponCategory) != profile.WeaponLimit {
				continue
			}
		}
		target, targetReady := b.phase6RotationTarget(snapshot, now)
		if !targetReady {
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusWaitingData
				blockedReason = "rotation_target_unavailable"
			}
			continue
		}
		rangeMPS := b.phase6RotationRangeMPS(rule, profile)
		// IgnoreDistance không miễn cổng tầm ở đây nữa — xem ghi chú tại
		// needsRange trong phase6RouteCombatPolicyFor. Ba nơi cùng hỏi "chiêu
		// này có tầm không" (chọn chỗ đứng, tiến vào, ra đòn) phải trả lời
		// giống nhau, nếu không chân đứng một đằng còn tay bắn một nẻo.
		if rangeMPS > 0 && mode != phase6PlanApproach &&
			!phase6WithinRange(character.Position, target.Position,
				phase6ClientCastRangeMPS(rangeMPS)) {
			// Đặt TÊN cho lý do này. "Có mục tiêu nhưng ngoài tầm mọi chiêu" và
			// "vòng chiêu không có rule nào sẵn sàng" là hai tình huống khác
			// hẳn nhau: cái đầu cần tiến vào, cái sau chỉ cần chờ hồi chiêu.
			// Trước đây cả hai cùng ra "rotation_no_rule_ready" rồi bị
			// phase6CombatCastPlanUncached nuốt thành "no_phase6_cast_driver_active".
			//
			// Lý do chỉ được ghi đè khi CHƯA có blocker nào khác, để status và
			// reason luôn khớp nhau: ghi đè vô điều kiện sinh ra cặp lệch kiểu
			// status=Cooldown đi với reason=rotation_target_out_of_range, và nuốt
			// mất các chẩn đoán rotation_target_unavailable / skill_forbid_unknown.
			// Việc chủ động tiến vào tầm không phụ thuộc chuỗi này — nó do
			// phase6RotationApproachPlan lo, chạy độc lập trong
			// phase6CombatMovementPlan.
			if blockedStatus == TaskStatusNotApplicable && blockedReason == "rotation_no_rule_ready" {
				blockedReason = "rotation_target_out_of_range"
			}
			continue
		}
		if target.ID > 0x7fffffff {
			return Phase6CastPlan{}, TaskStatusFailedSafe, "target_id_out_of_wire_range"
		}
		packet := gscombat.BuildCast(gscombat.CastRequest{
			AntiBotKey: 0, MpsY: int32(target.ID), SkillID: int32(rule.SkillID), MpsX: -1,
		})
		b.phase6RotationRecordCastLevel(int32(rule.SkillID), skillLevel)
		return Phase6CastPlan{
			Driver: "rotation", SkillID: uint32(rule.SkillID), SkillLevel: skillLevel,
			RangeMPS: rangeMPS, IgnoreDistance: rule.IgnoreDistance,
			Target: target, Packet: packet,
		}, TaskStatusReady, ""
	}
	return Phase6CastPlan{}, blockedStatus, blockedReason
}

type phase6EmeiAlly struct {
	entity gsworld.Entity
}

// phase6EmeiSupportPlan handles the two exceptional active skills on Nga My
// Phu Tro. They share the normal combat cast FSM, but their target policy is
// ally/dead-ally rather than enemy selection and they never pass through the
// full-party buff gate.
func (b *Bot) phase6EmeiSupportPlan(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	if b == nil || snapshot.Character.Faction != phase6EmeiFaction || snapshot.Character.Route != phase6EmeiSupportRoute {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "emei_support_route_mismatch"
	}
	if !snapshot.Organization.Team.Meta.Known && b.team != nil && b.team.InTeam() {
		return Phase6CastPlan{}, TaskStatusWaitingData, "emei_support_party_snapshot_unknown"
	}
	allies, ready := b.phase6EmeiPartyAllies(snapshot, now)
	if !ready {
		return Phase6CastPlan{}, TaskStatusWaitingData, "emei_support_ally_state_unknown"
	}
	data := gsfightplan.Canonical()
	for _, skillID := range []int32{phase6EmeiReviveSkillID, phase6EmeiHealSkillID} {
		level, learned := b.phase6RotationSkillLevel(snapshot, skillID)
		if !learned {
			continue
		}
		forbidden, known := b.phase6RotationSkillForbidden(snapshot, skillID)
		if !known {
			return Phase6CastPlan{}, TaskStatusWaitingData, "emei_support_skill_state_unknown"
		}
		if forbidden != 0 || b.phase6RotationSkillCooldown(skillID, now) {
			continue
		}
		profile, valid := data.Profile(skillID)
		if !valid || profile.Relation != "ally" && profile.Relation != "revivable" {
			return Phase6CastPlan{}, TaskStatusFailedSafe, "emei_support_skill_definition_invalid"
		}
		target, found := phase6EmeiSupportTarget(allies, skillID, profile.AttackRadiusMPS, snapshot.Character.Position)
		if !found {
			continue
		}
		if target.entity.ID > 0x7fffffff {
			return Phase6CastPlan{}, TaskStatusFailedSafe, "target_id_out_of_wire_range"
		}
		packet := gscombat.BuildCast(gscombat.CastRequest{
			AntiBotKey: 0, MpsY: int32(target.entity.ID), SkillID: skillID, MpsX: -1,
		})
		b.phase6RotationRecordCastLevel(skillID, level)
		return Phase6CastPlan{
			Driver: "rotation_support", SkillID: uint32(skillID), SkillLevel: level,
			RangeMPS: phase6SupportRange(profile.AttackRadiusMPS), IgnoreDistance: profile.IgnoreDistance,
			Target: target.entity, Packet: packet,
		}, TaskStatusReady, "emei_support_ready"
	}
	return Phase6CastPlan{}, TaskStatusNotApplicable, "emei_support_not_needed"
}

func (b *Bot) phase6EmeiPartyAllies(snapshot ServerSnapshot, now time.Time) ([]phase6EmeiAlly, bool) {
	if b == nil || b.world == nil {
		return nil, false
	}
	team := snapshot.Organization.Team
	if !team.InTeam {
		return nil, true
	}
	if !team.Meta.Known || snapshot.Character.RoleID == 0 || snapshot.Character.CombatGeneration == 0 {
		return nil, false
	}
	allies := make([]phase6EmeiAlly, 0, len(team.Members))
	maxAge := maxDuration(phase6EmeiSupportMaxAge, b.phase6SyncWindow())
	for _, member := range team.Members {
		if !member.Online || member.PlayerID == 0 {
			continue
		}
		if member.MapID != 0 && int32(member.MapID) != snapshot.Character.SubWorldID {
			continue
		}
		entity, known := b.world.EntityByPlayerID(member.PlayerID)
		if !known || entity.ID == 0 || entity.Generation != snapshot.Character.CombatGeneration ||
			!entity.HasVitals || entity.MaxLife == 0 || entity.VitalsRevision == 0 || entity.VitalsObservedAt.IsZero() ||
			now.Before(entity.VitalsObservedAt) || now.Sub(entity.VitalsObservedAt) > maxAge ||
			entity.PositionRevision == 0 || entity.PositionObservedAt.IsZero() || now.Before(entity.PositionObservedAt) ||
			now.Sub(entity.PositionObservedAt) > maxAge {
			// A remote or stale ally is not a heal target for this pass. It must not
			// stall the damage rotation while crowded regions sync round-robin.
			continue
		}
		allies = append(allies, phase6EmeiAlly{entity: entity})
	}
	sort.Slice(allies, func(left, right int) bool {
		return allies[left].entity.ID < allies[right].entity.ID
	})
	return allies, true
}

func phase6EmeiSupportTarget(allies []phase6EmeiAlly, skillID int32, radius int32,
	self gsworld.Position) (phase6EmeiAlly, bool) {
	maxRange := phase6SupportRange(radius)
	var selected phase6EmeiAlly
	found := false
	for _, ally := range allies {
		if ally.entity.Dead || ally.entity.CurrentLife == 0 {
			if skillID != phase6EmeiReviveSkillID && skillID != phase6EmeiHealSkillID {
				continue
			}
			if skillID == phase6EmeiReviveSkillID && ally.entity.Reviving {
				continue
			}
			if skillID == phase6EmeiHealSkillID {
				continue
			}
		} else if skillID == phase6EmeiReviveSkillID {
			continue
		}
		if ally.entity.ID == 0 || !phase6WithinRange(self, ally.entity.Position, maxRange) {
			continue
		}
		if skillID == phase6EmeiHealSkillID && ally.entity.LifePermille >= phase6EmeiHealThreshold {
			continue
		}
		if !found || skillID == phase6EmeiHealSkillID && phase6EmeiAllyLessInjured(ally, selected) {
			selected, found = ally, true
		}
	}
	return selected, found
}

func phase6EmeiAllyLessInjured(left, right phase6EmeiAlly) bool {
	if left.entity.LifePermille != right.entity.LifePermille {
		return left.entity.LifePermille < right.entity.LifePermille
	}
	if left.entity.CurrentLife != right.entity.CurrentLife {
		return left.entity.CurrentLife < right.entity.CurrentLife
	}
	return left.entity.ID < right.entity.ID
}

func phase6SupportRange(radius int32) uint32 {
	if radius <= 0 || uint32(radius) > phase6SafeCastMax {
		return phase6SafeCastMax
	}
	return uint32(radius)
}

// phase6RotationRules lọc rotation của route theo cấp nhân vật và nhóm hành
// động sát thương/khống chế, sắp theo Priority tăng dần.
func (b *Bot) phase6RotationRules(data *gsfightplan.Data, faction, route, playerLevel uint8) []gsfightplan.RotationRule {
	if b == nil || data == nil {
		return nil
	}
	if b.phase6RotationRulesData == data && b.phase6RotationRulesFaction == faction &&
		b.phase6RotationRulesRoute == route && b.phase6RotationRulesLevel == playerLevel {
		return b.phase6RotationRulesCached
	}
	routeKey := fmt.Sprintf("%d:%d", faction, route)
	rules := make([]gsfightplan.RotationRule, 0, 8)
	for _, rule := range data.Rotations {
		if rule.RouteKey != routeKey {
			continue
		}
		if _, combat := phase6RotationCombatActions[rule.Action]; !combat {
			continue
		}
		if playerLevel < rule.MinLevel || rule.MaxLevel != 0 && playerLevel > rule.MaxLevel {
			continue
		}
		rules = append(rules, rule)
	}
	for index := 1; index < len(rules); index++ {
		for cursor := index; cursor > 0 && rules[cursor].Priority < rules[cursor-1].Priority; cursor-- {
			rules[cursor], rules[cursor-1] = rules[cursor-1], rules[cursor]
		}
	}
	b.phase6RotationRulesData = data
	b.phase6RotationRulesFaction = faction
	b.phase6RotationRulesRoute = route
	b.phase6RotationRulesLevel = playerLevel
	b.phase6RotationRulesCached = rules
	return rules
}

func (b *Bot) phase6RotationSkillLevel(snapshot ServerSnapshot, skillID int32) (int32, bool) {
	for _, skill := range snapshot.Skills.Skills {
		if skill.SkillID != skillID {
			continue
		}
		return skill.Level, skill.HasLevel && skill.Level > 0
	}
	return 0, false
}

func (b *Bot) phase6RotationSkillForbidden(snapshot ServerSnapshot, skillID int32) (int32, bool) {
	for _, skill := range snapshot.Skills.Skills {
		if skill.SkillID != skillID {
			continue
		}
		return skill.Forbidden, skill.HasForbidden
	}
	return 0, false
}

// phase6RotationRecordCastLevel ghi cấp chiêu vừa tung, dùng lại ở
// phase6RotationMarkCooldown để tra đường cong hồi chiêu theo cấp.
//
// Bắt buộc đi qua hàm này chứ không gán thẳng vào map: phase6RotationLastCastLevel
// KHÔNG được khởi tạo ở NewBot, nên mọi phép gán trực tiếp là
// "assignment to entry in nil map" và làm panic đúng lúc nhân vật chuẩn bị đánh.
// Đo trên log phase10: 236 dòng TASK_STATE_CHANGE ... trigger_reason=reconcile_panic
// block_reason="panic:assignment to entry in nil map" trên task Du Long, khiến
// task về FAILED_SAFE mà không nhả RuntimeContextGate — 126 nhân vật chiếm ngữ
// cảnh, chỉ 6 nhân vật nhả ra.
func (b *Bot) phase6RotationRecordCastLevel(skillID, level int32) {
	if b == nil {
		return
	}
	if b.phase6RotationLastCastLevel == nil {
		b.phase6RotationLastCastLevel = make(map[int32]int32)
	}
	b.phase6RotationLastCastLevel[skillID] = level
}

// phase6RotationSkillCooldown kiểm tra đồng hồ hồi chiêu cục bộ. Mốc khởi
// động là gói 93/89 (xem phase6RotationMarkCooldown); CDERR (89 lý do
// Cooldown) cộng thêm một giây an toàn.
func (b *Bot) phase6RotationSkillCooldown(skillID int32, now time.Time) bool {
	if b.phase6RotationReadyAt == nil {
		return false
	}
	readyAt, exists := b.phase6RotationReadyAt[skillID]
	return exists && now.Before(readyAt)
}

// phase6RotationMarkCooldown đặt đồng hồ hồi chiêu cho skillID sau khi gói 93
// xác nhận cast.
//
// KHÔNG CÓ đường cong hồi chiêu và BaseTimePerCastFrames = 0 nghĩa là chiêu này
// THẬT SỰ không có hồi chiêu, chứ không phải "chưa biết". Hai cột đó đọc từ hai
// nguồn khác nhau của server và phải khớp nhau: đường cong lấy từ
// skill_mintimepercast_v trong script môn phái, còn BaseTimePerCastFrames lấy
// thẳng cột TimePerCast của setting/fightskill/skill.txt.
//
// Bản cũ đặt một giây mặc định cho mọi chiêu không có đường cong, và đó là hồi
// chiêu do BOT tự bịa ra. Nó rơi đúng vào chiêu đánh CHÍNH của những tuyến chỉ
// có một chiêu: Mục Dã Lưu Tinh (123, Thúy Yên Đao), Kim Ngọc Mãn Đường (229,
// Đoàn Thị Khí Đoàn), Khai Thiên Thức (194, Minh Giáo Chùy), Dương Quan Tam
// Điệp (43, Thiên Vương Thương) — cả bốn đều có TimePerCast = 0 trong bảng gốc.
// Đo trên log 30/08/2026, ba tuyến chậm nhất hạm đội đúng là ba trong số đó:
// Khí Đoàn 3,78 s, Thương Thiên 3,33 s, Chùy Minh 3,34 s trung vị giữa hai đòn.
//
// Giãn cách vẫn còn và vẫn đủ: castFloorDuration là sàn chung của cả nhân vật,
// còn CDERR của server (phase6RotationMarkCooldownError) tự nới thêm nếu đồng hồ
// cục bộ chạy nhanh hơn đồng hồ server.
func (b *Bot) phase6RotationMarkCooldown(skillID int32, now time.Time) {
	if b == nil {
		return
	}
	if b.phase6RotationReadyAt == nil {
		b.phase6RotationReadyAt = make(map[int32]time.Time)
	}
	level := b.phase6RotationLastCastLevel[skillID]
	cooldown := 0.0
	known := false
	if data := gsfightplan.Canonical(); data != nil {
		if curve, exists := data.Curve(skillID); exists {
			known = true
			if level > 0 && level < 256 {
				cooldown = curve.At(uint8(level))
			} else if len(curve.Cooldown) > 0 {
				cooldown = curve.At(curve.Cooldown[len(curve.Cooldown)-1].Level)
			}
			if cooldown <= 0 && curve.BaseTimePerCastFrames > 0 {
				cooldown = float64(curve.BaseTimePerCastFrames) / phase6ServerFramesPerSecond
			}
		}
	}
	if cooldown <= 0 {
		if known {
			// Bảng nói rõ: chiêu này không có hồi chiêu riêng.
			delete(b.phase6RotationReadyAt, skillID)
			return
		}
		// Không tra được chiêu trong bảng thì mới đoán, và đoán về phía an toàn.
		cooldown = 1
	}
	b.phase6RotationReadyAt[skillID] = now.Add(time.Duration(cooldown * float64(time.Second)))
}

// phase6RotationMarkCooldownError thực hiện chính sách CDERR +1s: server báo
// hồi chiêu chưa xong dù đồng hồ cục bộ đã hết — lệch đồng hồ, nới thêm một
// giây cho lần sau.
func (b *Bot) phase6RotationMarkCooldownError(skillID int32, now time.Time) {
	if b == nil {
		return
	}
	readyAt := now.Add(time.Second)
	if previous, exists := b.phase6RotationReadyAt[skillID]; exists && previous.After(readyAt) {
		readyAt = previous
	}
	if b.phase6RotationReadyAt == nil {
		b.phase6RotationReadyAt = make(map[int32]time.Time)
	}
	b.phase6RotationReadyAt[skillID] = readyAt
}

// phase6RotationTarget chọn mục tiêu cho rotation: ưu tiên lease dùng chung
// của đội (đồng bộ với targeting), không có thì tự chọn qua bộ so sánh với
// chính sách giữ mục tiêu cục bộ.
// phase6RotationDeferSkill temporarily removes one expensive skill from the
// candidate set. Other ready rules remain eligible, so GS pressure control does
// not turn into a character-wide combat pause.
func (b *Bot) phase6RotationDeferSkill(skillID int32, readyAt time.Time) {
	if b == nil || skillID <= 0 || readyAt.IsZero() {
		return
	}
	if previous, exists := b.phase6RotationReadyAt[skillID]; exists && previous.After(readyAt) {
		return
	}
	if b.phase6RotationReadyAt == nil {
		b.phase6RotationReadyAt = make(map[int32]time.Time)
	}
	b.phase6RotationReadyAt[skillID] = readyAt
}

func (b *Bot) phase6RotationTarget(snapshot ServerSnapshot, now time.Time) (gsworld.Entity, bool) {
	if b == nil || b.world == nil {
		return gsworld.Entity{}, false
	}
	worldRevision := b.world.Revision()
	key := phase6CombatPlanKey(snapshot, now, worldRevision)
	if b.phase6CombatPlanCache.matches(key) && b.phase6CombatPlanCache.targetValid {
		cache := &b.phase6CombatPlanCache
		return cache.target, cache.targetFound
	}
	registrySnapshot, member, partyKnown := b.observePhase6Party(snapshot, now)
	// LUYỆN CẤP: mỗi người tự chọn mục tiêu. PK: cả đội dồn vào mục tiêu của
	// đội trưởng.
	//
	// Mục tiêu dùng chung sinh ra cho PK, nơi dồn đòn vào đúng một người là
	// cách thắng. Trên bãi luyện nó làm ngược lại: sáu nhân vật xếp hàng đánh
	// lần lượt MỘT con quái, năm người còn lại chỉ chờ, nên cụm quái quanh chỗ
	// đứng không bao giờ sạch và advanceSpotIfClear không bao giờ đủ điều kiện
	// sang bãi kế tiếp.
	//
	// Số đo trên log 30/08/2026: 437/443 dòng TRAINING_SPOT_PLAN còn ở
	// spot_index=0 sau 35 phút (chỉ 13 dòng tới được spot_index=1), và
	// FUTURE_COMBAT_TARGET_SELECT của các thành viên chỉ có hai kết cục —
	// 214 lượt NOT_APPLICABLE party_scan_owned_by_leader và 212 lượt COOLDOWN
	// shared_target_lease_valid — tức không một thành viên nào từng tự chọn
	// mục tiêu.
	//
	// Đội trưởng vẫn công bố mục tiêu như cũ (stepPhase6TargetShadow không đổi):
	// khi rời tuyến luyện cấp sang PK, cùng bản ghi đó lập tức có hiệu lực trở
	// lại. Đây chỉ là chỗ ĐỌC bản ghi, và nó không đọc trên bãi luyện.
	trainingScan := b.training != nil && b.training.NPCOnlyTargeting(now)
	if !trainingScan && partyKnown && registrySnapshot.HasTarget && registrySnapshot.Target.ValidAt(now) &&
		b.phase6TargetLeaseValid(snapshot, registrySnapshot.Target, now) {
		targetNpcID := registrySnapshot.Target.TargetNpcID
		// Mục tiêu dùng chung phải còn SỐNG và chưa bị loại trừ.
		//
		// Bản cũ nhận thẳng thực thể chỉ vì World còn biết id của nó. Xác quái
		// vẫn nằm trong World một lúc sau khi chết, nên cả PT tiếp tục nhắm vào
		// đó tới khi lease của registry hết hạn; server trả NOTARGET, mỗi người
		// tự ban 30 giây, và không ai quét lại. Con quái hồi sinh mang id MỚI nên
		// cũng không ai thấy. Đây đúng là "quái chết xong spon lại không tự đánh
		// nữa" ở mục 7.
		if entity, known := b.world.Entity(targetNpcID); known {
			if phase6AuthoritativeEntityDead(entity) {
				b.invalidatePhase6SharedTarget(targetNpcID, now)
			} else if !b.phase6TargetBanned(targetNpcID, now) {
				b.phase6RotationHoldTarget(entity.ID, registrySnapshot.Target.SelectedAt)
				return b.cachePhase6RotationTarget(key, entity, true)
			}
		}
		// Unknown, stale, or locally banned targets must not erase the party
		// lease. The observer may select a local replacement while the owner
		// keeps the authoritative lease alive.
	}
	if partyKnown && registrySnapshot.HasOwner && !registrySnapshot.HasTarget &&
		!registrySnapshot.IsScanOwner(member) {

		// The leader-owned shadow task will publish the next proposal. Avoid all
		// followers traversing the same 1-200 visible entities in this gap.
		//
		// Nhưng khoảng chờ này PHẢI CÓ ĐÁY. Điều kiện hasOwner chỉ đòi đội
		// trưởng còn online và ScanReady; nó vẫn đúng khi tác vụ quét của đội
		// trưởng bị đói lượt — TARGET_SELECT ưu tiên 2220, thấp nhất trong nhóm
		// PK, nên giữa một trận đánh nó thường xuyên thua CAST (2240) và
		// APPROACH (2230), lại còn bị target_shadow_budget hoãn thêm. Khi đó cả
		// PT đứng nhìn địch mà không ai quét, và không có gì mở khoá được.
		if b.phase6PartyTargetGapSince.IsZero() {
			b.phase6PartyTargetGapSince = now
		}
		// Trên tuyến LUYỆN CẤP thì không nhường lượt quét một nhịp nào.
		//
		// Nhường chỉ đáng giá khi cả PT cần dồn đòn vào đúng một mục tiêu, tức
		// là trong PK. Ở bãi luyện, mỗi người đánh con quái gần mình mới là
		// đúng, mà cái giá của việc chờ thì đo được: mỗi lần con quái đang đánh
		// chết là cả năm follower đứng im tới 3 giây chờ đội trưởng công bố mục
		// tiêu mới, rồi quái hồi sinh lại vào đúng khoảng chờ đó. Đây chính là
		// "quái chết xong spon lại không tự đánh nữa" ở mục 7 và "nhiều nhân vật
		// trong team không thi triển chiêu thức" ở mục 8.
		// ĐANG BỊ ĐÁNH thì không nhường lượt quét một nhịp nào.
		//
		// Đây là khác biệt cốt lõi giữa bãi luyện và PK, và bản cũ bỏ sót đúng
		// vế nguy hiểm. Trên bãi, quái không chủ động tìm mình; đứng chờ ba giây
		// chỉ tốn thời gian. Trong PK, người chơi khác đánh mình ngay khi mình
		// lọt vào tầm của họ — ba giây đứng im giữa trận là ba giây ăn đòn không
		// trả lại được đòn nào, và với một tổ đội thì đó là cả PT bị dọn lần lượt.
		//
		// Cơ chế đánh trả tại chỗ ĐÃ CÓ (selfDefenseController.RetaliationTarget)
		// nhưng nó nằm trong bộ lọc ứng viên ở phase6TargetSelectionInput, tức
		// mãi phía SAU nhánh nhường lượt này. Nhánh này return trước khi vòng
		// chọn kịp chạy, nên ngoại lệ đánh trả không bao giờ tới lượt: kẻ tấn
		// công đứng ngay trước mặt mà bot vẫn trả "không có mục tiêu".
		//
		// Nhường lượt sinh ra để tiết kiệm O(N) khi cả PT cùng dồn đòn vào một
		// mục tiêu. Một nhân vật đang bị đánh thì đã có sẵn mục tiêu của riêng
		// nó — kẻ đang đánh nó — nên chẳng còn gì để tiết kiệm.
		underAttack := b.selfDefense != nil && b.selfDefense.retaliationFresh(now)
		if !trainingScan && !underAttack &&
			now.Sub(b.phase6PartyTargetGapSince) < phase6PartyTargetGapGiveUp {
			return b.cachePhase6RotationTarget(key, gsworld.Entity{}, false)
		}
		// Quá hạn thì tự quét. Mất phần tiết kiệm O(N) của nhịp này, nhưng đứng
		// im giữa PK thì đắt hơn nhiều.
		if !b.phase6PartyTargetGapLogged {
			b.phase6PartyTargetGapLogged = true
			b.log.Event("COMBAT_PARTY_SCAN_FALLBACK",
				"team_number", b.config.TeamNumber,
				"waited_ms", now.Sub(b.phase6PartyTargetGapSince).Milliseconds(),
				"party_epoch", registrySnapshot.PartyEpoch,
				"reason", "owner_published_no_target", "outbound", false)
		}
	} else {
		b.phase6PartyTargetGapSince = time.Time{}
		b.phase6PartyTargetGapLogged = false
	}
	input, ok := b.phase6TargetSelectionInputWithHold(snapshot, now, 0, nil,
		b.phase6RotationHoldNpcID, b.phase6RotationHoldSince)
	if !ok {
		return b.cachePhase6RotationTarget(key, gsworld.Entity{}, false)
	}
	selection, selected := gscombat.SelectTarget(input)
	b.phase6LastSelection = selection
	b.phase6LastSelectionAt = now
	b.phase6LastSelectionOK = selected
	if !selected {
		b.phase6RotationHoldNpcID = 0
		b.phase6RotationHoldSince = time.Time{}
		return b.cachePhase6RotationTarget(key, gsworld.Entity{}, false)
	}
	b.phase6RotationHoldTarget(selection.Candidate.NpcID, selection.BuiltAt)
	entity, known := b.world.Entity(selection.Candidate.NpcID)
	return b.cachePhase6RotationTarget(key, entity, known)
}

func (b *Bot) cachePhase6RotationTarget(key phase6CombatPlanCacheKey,
	target gsworld.Entity, found bool) (gsworld.Entity, bool) {
	cache := &b.phase6CombatPlanCache
	if !cache.matches(key) {
		*cache = phase6CombatPlanCache{key: key}
	}
	cache.targetValid = true
	cache.targetFound = found
	cache.target = target
	return target, found
}

// invalidatePhase6SharedTarget nhả quyền dùng chung của một mục tiêu đã chết.
//
// Chỉ chạm vào sổ của PT; hold cục bộ do nơi gọi tự dọn nếu cần. Registry là
// nguồn duy nhất, nên nhả ở đây là đủ để đội trưởng công bố mục tiêu mới.
func (b *Bot) invalidatePhase6SharedTarget(npcID uint32, now time.Time) {
	if b == nil || npcID == 0 || b.phase6PartyMember.PlayerID == 0 {
		return
	}
	gscombat.ProcessPartyCombatRegistry.InvalidateTarget(
		b.config.TeamNumber, b.phase6PartyMember, npcID, now,
	)
	if b.phase6RotationHoldNpcID == npcID {
		b.phase6RotationHoldNpcID = 0
		b.phase6RotationHoldSince = time.Time{}
	}
}

// phase6AuthoritativeEntityDead is deliberately narrow: absence from a local
// snapshot and local target bans are not proof that the shared NPC died.
func phase6AuthoritativeEntityDead(entity gsworld.Entity) bool {
	return entity.Dead || entity.Reviving || entity.HasVitals && entity.CurrentLife == 0
}

func (b *Bot) phase6RotationHoldTarget(npcID uint32, selectedAt time.Time) {
	if b == nil || npcID == 0 || npcID == b.phase6RotationHoldNpcID {
		return
	}
	b.phase6RotationHoldNpcID = npcID
	b.phase6RotationHoldSince = selectedAt
}

// phase6RotationRangeMPS xác định tầm thi triển của một rule: ưu tiên tầm của
// rule, sau đó tầm profile.
//
// Trần là phase6MaxCastRangeMPS chứ KHÔNG còn là phase6SafeCastMax. Server chỉ
// kiểm `nDistance <= spFightSkill->GetAttackRadius()` của đúng chiêu đang bắn
// (knpcskill.cpp:559), nên ép mọi chiêu về 520 MPS là tự bỏ đi phần tầm mà bảng
// kỹ năng đã cho: Đường Môn Tụ Tiễn, Cái Bang Đả Cẩu, Thiên Vương và Đoàn Thị
// đều có chiêu tầm 640–800. Nhân vật phải chạy sát thêm 120–280 MPS mới chịu ra
// đòn, và trên bãi đông thì quãng đó là vài giây đứng im mỗi lần đổi mục tiêu —
// đúng hiện tượng "phạm vi đánh quái quá hẹp" ở mục 7.
// phase6ClientCastRangeMPS áp đúng biên an toàn mà CLIENT GỐC dùng khi tự đánh.
//
// Tính năng tự đánh của client (Ctrl+F, AutoAi trong kautoai.cpp) không bắn ở
// mép tầm. libscriptfuns_ai.cpp:69 thu tầm lại còn 90% trước khi cho phép:
//
//	nAttackRadius = min(spSkill->GetAttackRadius() * 9 / 10, nAttackRadius);
//
// Lý do nằm ở phía server: KSkillCast kiểm `nDistance <= GetAttackRadius()` tại
// THỜI ĐIỂM XỬ LÝ gói (kskillcast.cpp:246), còn mục tiêu thì vẫn đang chạy suốt
// quãng gói bay và suốt vòng đồng bộ round-robin mà bot dùng để đọc vị trí nó.
// Bắn đúng ở mép tầm là bắn vào một khoảng cách đã hết hạn — server trả
// KE_FIGHTSKILL_USEFAILED và cả nhịp đó mất trắng.
//
// Đo trên log 26/08/2026: 24 trong 99 dòng COMBAT_CAST_TERMINAL là
// terminal=FAILURE reason=opcode_89, tức gần một phần tư số đòn đã gửi bị server
// từ chối.
//
// Chỉ thu ở CỔNG RA ĐÒN. Điểm dừng khi tiến vào vẫn tính theo tầm đầy đủ trừ
// phase6CombatApproachMargin, nên nhân vật không phải chạy sát thêm.
func phase6ClientCastRangeMPS(rangeMPS uint32) uint32 {
	if rangeMPS == 0 {
		return 0
	}
	return rangeMPS * 9 / 10
}

func (b *Bot) phase6RotationRangeMPS(rule gsfightplan.RotationRule, profile gsfightplan.SkillProfile) uint32 {
	rangeMPS := uint32(rule.AttackRadiusMPS)
	if rangeMPS == 0 {
		if profile.AttackRadiusMPS > 0 {
			rangeMPS = uint32(profile.AttackRadiusMPS)
		} else {
			rangeMPS = phase6SafeCastMax
		}
	}
	if rangeMPS > phase6MaxCastRangeMPS {
		return phase6MaxCastRangeMPS
	}
	return rangeMPS
}

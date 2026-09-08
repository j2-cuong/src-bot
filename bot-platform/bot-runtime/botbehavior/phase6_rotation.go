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
func phase6CanFightMounted(faction, route, _ uint8) bool {
	// [FIX_MOUNT_POLICY 2026-09-09] Luật vận hành chỉ cho bốn hệ giữ
	// ngựa khi đánh; khả năng của từng chiêu vẫn được kiểm riêng bên dưới.
	return faction == 1 && route == 1 || faction == 3 && route == 2 ||
		faction == 5 && route == 2 || faction == 11 && route == 1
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
// Một giây ≈ một vòng round-robin của một region đông, đủ để đội trưởng công
// bố trong trường hợp bình thường; quá mốc thì thành viên tự quét — chậm một
// nhịp còn hơn cả PT đứng nhìn.
//
// Bản cũ 3s: thành viên chờ mù tới 3 giây trước khi tự quét — đúng quãng
// "thấy địch mà cả đội đứng nhìn".
const phase6PartyTargetGapGiveUp = 1 * time.Second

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

// [FIX_EXECUTABLE_COMBAT_INTENT 2026-09-09] Muốn giành chân/ngựa phải có
// chiêu khả thi. Bỏ đúng điều kiện chân đã dừng, không bỏ mana/CD/cách ly.
func (b *Bot) phase6EngagementIntent(snapshot ServerSnapshot, now time.Time) (Phase6CastPlan, TaskStatus, string) {
	return b.phase6RotationPlan(snapshot, now, phase6PlanIntent)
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
	phase6PlanIntent
)

func (mode phase6PlanMode) checksSkillReadiness() bool {
	return mode == phase6PlanCast || mode == phase6PlanIntent
}

func (b *Bot) phase6RotationPlan(snapshot ServerSnapshot, now time.Time, mode phase6PlanMode) (Phase6CastPlan, TaskStatus, string) {
	if b == nil {
		return Phase6CastPlan{}, TaskStatusFailedSafe, "rotation_unconfigured"
	}
	// [FIX_TK_START_CLOCK 2026-09-08] Cả đánh, đuổi và dừng tuyến dùng cùng
	// cổng giờ; địch hiện gần đại doanh không được kéo bot đi sớm.
	// [FIX_TK_CLOCK_FAIL_OPEN 2026-09-08] Nhưng dùng bản CHIẾN ĐẤU của cổng:
	// thiếu ảnh chụp vị trí hoặc thiếu đồng hồ server không được biến thành
	// lệnh cấm đánh suốt trận.
	if reason := b.tongKim.battlefieldCombatHoldReason(now); reason != "" {
		return Phase6CastPlan{}, TaskStatusParked, reason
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
		// [FIX_MOUNT_UNKNOWN_NOT_A_GATE 2026-09-04] CHƯA BIẾT MÌNH CÓ CƯỠI NGỰA
		// KHÔNG THÌ CỨ ĐÁNH.
		//
		// Bản trước trả WaitingData và không ra đòn nào. Nhưng "đang cưỡi ngựa"
		// tự nó KHÔNG cấm thi triển: engine chốt theo TỪNG CHIÊU, bằng cột
		// HorseLimit —
		//
		//	framework/fightskill/knpcskill.cpp:1613-1624
		//	  case 0: break;                       // không ràng buộc
		//	  case 1: đòi !GetRideHorse()          // phải xuống ngựa
		//	  case 2: đòi  GetRideHorse()          // phải đang cưỡi
		//	include/fightskill/kfightskilltemplate.h:50  m_nHorseLimited
		//	framework/fightskill/kfightskilltemplate.cpp:67  mặc định 0
		//
		// Đếm trên chính bảng của server (gamedata/setting/fightskill/skill.txt,
		// cột HorseLimit): 1.731 chiêu mang 0 và chỉ 144 chiêu mang 1. Nghĩa là
		// 92% số chiêu không quan tâm con ngựa, và trạng thái ngựa KHÔNG PHẢI
		// điều kiện để bắt đầu một vòng chiêu.
		//
		// Sai thì server nói ngay, có mã lỗi riêng:
		// emFIGHTSKILL_USEFAILED_RIDESTATEERR (kfightskillsetting.h:38-58) — và
		// nhánh xuống ngựa nhận việc ở nhịp sau. Đứng im chờ một gói đồng bộ thì
		// không có gì nói cho bot biết cả.
		//
		// Đo trên log 04/09/2026: 616 lượt PK_IDLE_NO_TARGET mang
		// block_reason=mount_state_unknown (602 lúc luyện công + 14 lúc báo danh
		// Tống Kim). Cùng bộ log, ảnh chụp ngựa thiếu là chuyện thường xuyên:
		// 10.885/11.136 dòng BOT_STATS mang fight_mode=-1, tức bot rất hay không
		// biết trạng thái của chính mình.
		//
		// Cổng CHẮC CHẮN ĐANG CƯỠI giữ nguyên: biết chắc mình trên lưng ngựa và
		// route có chiêu đòi xuống thì vẫn park để nhánh xuống ngựa chạy.
		if character.MountedKnown && character.Mounted &&
			!phase6CanFightMounted(character.Faction, character.Route, character.Level) {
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
	if mode != phase6PlanIntent {
		// Luồng hỗ trợ giữ nguyên; radar di chuyển chỉ xét địch, không lấy
		// mục tiêu hồi máu làm lý do giành quyền chân của Follow.
		if supportPlan, supportStatus, supportReason := b.phase6EmeiSupportPlan(snapshot, now); supportStatus == TaskStatusReady ||
			supportStatus == TaskStatusFailedSafe {
			return supportPlan, supportStatus, supportReason
		}
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	rules, primaryRules := b.phase6RotationRules(data, character.Faction, character.Route, character.Level)
	if len(rules) == 0 {
		return Phase6CastPlan{}, TaskStatusNotApplicable, "rotation_route_unsupported"
	}
	// Chỉ ghi mốc trên đường CAST: approach và halt cùng chạy qua hàm này, và
	// ghi ba lần một nhịp thì "vào tầm" mất nghĩa thời điểm.
	if mode == phase6PlanCast {
		b.phase6NoteTargetInRange(snapshot, now, data, rules)
		// [PK_TRACE_FULL 2026-09-07] Đóng vết PK khi mục tiêu chết/rời bảng.
		// Chỉ chạm world khi đang có vết mở, và chỉ trên đường CAST — approach
		// và halt cùng chạy qua hàm này nên đặt ngoài là đếm ba lần một nhịp.
		b.pkTraceObserve(now)
	}

	blockedStatus := TaskStatusNotApplicable
	blockedReason := "rotation_no_rule_ready"
	// [FIX_ROTATION_TIER_TRANSIENT 2026-09-07] LƯỚI ĐỠ ĐỜI TRƯỚC KHÔNG PHẢI LÀ
	// CHIÊU DỰ BỊ CHO MỘT CỔNG TẠM.
	//
	// [FIX_ROTATION_TIER_FALLBACK 2026-09-07] thêm chiêu quá trần cấp vào cuối
	// danh sách để lấp đúng MỘT lỗ hổng: nhân vật vừa lên cấp, chiêu đời mới
	// chưa được cộng điểm nên chưa học, và vòng chiêu mất hẳn chiêu chính. Đó
	// là một trạng thái kéo dài hàng phút và không tự hết.
	//
	// Nhưng vòng duyệt bên dưới `continue` cho CẢ những lý do chỉ sống vài trăm
	// mili giây — hồi chiêu, thiếu nội lực, ngoài tầm, và nhất là CÁCH LY CHỮ
	// KÝ 4 giây sau một biên nhận muộn. Với những lý do đó, rơi xuống chiêu đời
	// trước là tự hạ sát thương của mình trong suốt cửa sổ ấy, trong khi chỉ
	// cần chờ 0,45 giây là chiêu chính bắn lại được.
	//
	// Bằng chứng, log 07/09/2026 char 97780996c30e (Cái Bang, route 7:1, cấp
	// 80; vòng chiêu giải ra là "131@p100/max89,128@p100/max49"):
	//
	//	15:18:54.369 attempt_id=161 skill_id=131 target=8888 TERMINAL TIMEOUT receipt_timeout
	//	15:18:54.369 attempt_id=162 skill_id=128 target=8888 RECEIPT
	//	15:18:54.989 attempt_id=163 skill_id=128 target=8888 RECEIPT
	//	15:18:55.709 attempt_id=164 skill_id=128 target=8888 RECEIPT
	//	15:18:56.xxx attempt_id=165 skill_id=131 target=8887 RECEIPT   (đổi mục tiêu ⇒ hết cách ly)
	//
	// Ba đòn liền bằng Kiến Nhân Thân Thủ — chiêu của cấp 10–49, ShotNumber=1 —
	// thay cho Hàng Long Hữu Hối (ShotNumber=2, ChildSkillNum=15). Cả hai đều
	// TimePerCast=0 nên KHÔNG chiêu nào có hồi, và nội lực lúc đó là 940/940
	// trong khi chiêu đắt hơn chỉ tốn 128: không có lý do "chính đáng" nào để
	// đổi chiêu, chỉ có cách ly. Cả phiên: 23/626 đòn của nhân vật này là chiêu
	// đời trước. Đó đúng là "Hàng Long Hữu Hối làm gì có delay, sao nó lại mix
	// cả Kiến Nhân Thân Thủ".
	//
	// Cùng khuôn ấy dính cả hạm đội vì mọi route đều xếp cặp max89/max49: đội
	// trưởng DươngQuá (6:1) xen 111 vào giữa 114 đúng sau mỗi receipt_timeout.
	//
	// Luật đúng: chỉ rơi xuống lưới đỡ khi mọi luật CHÍNH bị loại vì lý do
	// KHÔNG TỰ HẾT (chưa học, bị cấm, sai vũ khí). Còn một lý do tạm nào thì
	// chờ nó hết, và trả về đúng tên lý do đó thay vì hạ cấp chiêu.
	// [FIX_ROTATION_TIER_SCOPE 2026-09-08] KHOÁ LƯỚI ĐỠ THEO ĐÚNG BẬC ƯU TIÊN
	// CỦA NÓ, KHÔNG KHOÁ CẢ BẢNG.
	//
	// Bản 07/09 dùng MỘT cờ dùng chung: bất kỳ luật CHÍNH nào bị loại vì lý do
	// tạm là mọi lưới đỡ tắt hết. Nhưng một lưới đỡ chỉ thay thế đúng luật CÙNG
	// BẬC ƯU TIÊN với nó (xem phase6RotationRules: `rule.Priority ==
	// fallback.Priority` mới cho phép nối vào), nên một chiêu ở bậc khác đang
	// hồi thì không liên quan gì tới nó.
	//
	// Chỗ hỏng đo được, Chùy Minh (11:1) cấp 90+, vòng chiêu giải ra là
	// 198@p10/cd10s, 199@p20/cd3s, 202@p30 và lưới đỡ 194@p30:
	// 198 hồi 10 giây nên gần như lúc nào cũng đang hồi, mà chính nó bật cờ
	// dùng chung — nên khi 202 CHƯA HỌC (SkillPlanner cấp điểm theo lượt riêng)
	// thì 194 cũng bị tắt theo, và nhân vật không còn chiêu chính nào để đánh.
	// Đúng "Minh Giáo Chùy có mix skill 50 mà sao không thấy nó đánh".
	//
	// Mảng cố định thay cho map: số luật một route luôn dưới 8, và vòng này
	// chạy mỗi nhịp Tick cho từng nhân vật nên không được cấp phát heap.
	var blockedPriorities [16]uint32
	blockedCount := 0
	tierFallbackBlocked := func(priority uint32) bool {
		for index := 0; index < blockedCount; index++ {
			if blockedPriorities[index] == priority {
				return true
			}
		}
		return false
	}
	blockTierFallback := func(priority uint32) {
		if blockedCount >= len(blockedPriorities) || tierFallbackBlocked(priority) {
			return
		}
		blockedPriorities[blockedCount] = priority
		blockedCount++
	}
	for index, rule := range rules {
		fallbackRule := index >= primaryRules
		if fallbackRule && tierFallbackBlocked(uint32(rule.Priority)) {
			continue
		}
		// primaryRule = "luật này có ai ở dưới để mà chặn không". Mỗi lần một
		// luật CHÍNH bị loại vì lý do TẠM, khoá lưới đỡ CÙNG BẬC ngay tại chỗ
		// loại.
		primaryRule := !fallbackRule
		rulePriority := uint32(rule.Priority)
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
		if mode.checksSkillReadiness() && b.phase6RotationSkillCooldown(rule.SkillID, now) {
			if blockedStatus == TaskStatusNotApplicable {
				blockedStatus = TaskStatusCooldown
				blockedReason = "rotation_cooldown"
			}
			// Hồi chiêu TỰ HẾT: không phải lý do để hạ cấp chiêu.
			if primaryRule {
				blockTierFallback(rulePriority)
			}
			continue
		}
		profile, valid := data.Profile(rule.SkillID)
		if !valid {
			continue
		}
		requiresDismount := character.MountedKnown && character.Mounted &&
			!phase6CanFightMounted(character.Faction, character.Route, character.Level)
		if mode.checksSkillReadiness() {
			if profile.HorseLimit != 0 && !character.MountedKnown {
				blockedStatus, blockedReason = TaskStatusWaitingData, "mounted_state_unknown"
				continue
			}
			if profile.HorseLimit == 1 && character.Mounted {
				requiresDismount = true
				if mode == phase6PlanCast {
					blockedStatus, blockedReason = TaskStatusParked, "combat_mounted"
					continue
				}
			}
			if profile.HorseLimit == 2 && (!character.Mounted || requiresDismount) {
				blockedStatus, blockedReason = TaskStatusParked, "skill_requires_mount"
				continue
			}
			if profile.HorseLimit < 0 || profile.HorseLimit > 2 {
				continue
			}
		}
		if profile.WeaponLimit != 0 {
			if !weaponKnown {
				return Phase6CastPlan{}, TaskStatusWaitingData, "weapon_state_unknown"
			}
			if int16(weaponCategory) != profile.WeaponLimit {
				continue
			}
		}
		if mode.checksSkillReadiness() {
			if short, reason := b.phase6SkillCostShort(int32(rule.SkillID), skillLevel); short {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusCooldown
					blockedReason = reason
				}
				// [FIX_MANA_TIER_FALLBACK 2026-09-09] Thiếu mana của chiêu
				// chính không có nghĩa mọi chiêu đều thiếu. Thor 62->59 bị
				// khóa ở đây 185 lần/10 phút; cho thử chiêu rẻ đã học theo
				// vòng sẵn có, vẫn kiểm mana/vũ khí/tầm của chính chiêu đó.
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
		rangeMPS := b.phase6RotationRangeMPS(rule, profile, skillLevel)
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
			// Ngoài tầm là chuyện của ĐÔI CHÂN, không phải của bảng chiêu: chiêu
			// đời trước ở đây cùng tầm 520 nên hạ cấp cũng chẳng với tới. Để làn
			// tiếp cận làm việc của nó.
			if primaryRule {
				blockTierFallback(rulePriority)
			}
			continue
		}
		if target.ID > 0x7fffffff {
			return Phase6CastPlan{}, TaskStatusFailedSafe, "target_id_out_of_wire_range"
		}
		// [FIX_CAST_QUARANTINE_SCOPE 2026-09-07] Cặp (chiêu, mục tiêu) đang bị
		// cách ly thì THỬ LUẬT KẾ TIẾP, đừng dựng gói rồi để cổng gửi park cả
		// làn ra đòn.
		//
		// Cách ly là của lớp vận chuyển: nó chỉ nói "đừng gửi lại ĐÚNG chữ ký
		// này trong 4 giây" (để một biên nhận tới muộn không bị gán nhầm cho đòn
		// mới). Nó không nói gì về việc bot có được đánh hay không.
		//
		// Bản trước bộ chọn không biết chuyện đó: nó vẫn trả kế hoạch cũ, rồi
		// stepPhase6Cast mới phát hiện và trả Cooldown với NextEligibleAt bằng
		// hết hạn cách ly — tức scheduler park NGUYÊN tác vụ ra đòn 4 giây. Đo
		// trên log 07/09/2026: sau một TERMINAL kiểu TIMEOUT/ABORTED, khoảng
		// cách tới đòn kế tiếp có p50 = 4,2 s, trong khi sau một RECEIPT chỉ là
		// 0,45 s. Đây là nửa còn lại của "npc ngay chân mà 2–5 giây mới đánh".
		//
		// Bỏ qua luật này thì vòng chiêu tự rơi xuống chiêu kế (Chùy Minh: 198
		// bị cách ly thì còn 199, rồi 194/202), và nếu hết luật thì lý do trả về
		// nói đúng tên chứ không núp dưới rotation_no_rule_ready.
		//
		// Cổng này CHỈ thuộc câu hỏi của CAST, đúng như cổng hồi chiêu ở trên:
		// halt hỏi "dừng ngay đây thì tới nơi chưa" và approach hỏi "có đáng đi
		// tới không", cách ly không trả lời được câu nào trong hai câu đó và nó
		// tự hết trong lúc nhân vật đứng yên. Để nó chặn halt là dựng lại đúng
		// vòng livelock đã ghi ở khối cổng hồi chiêu: halt trả non-Ready →
		// phase6StopApproachWithinCastRange false → movement_in_progress → chân
		// không dừng → nhịp sau lặp lại.
		if mode.checksSkillReadiness() && b.phase6CastFSM != nil {
			signature := gscombat.CastSignature{
				Generation: character.CombatGeneration, LauncherID: character.NpcID,
				SkillID: uint32(rule.SkillID), TargetNpcID: target.ID,
				MpsX: -1, MpsY: int32(target.ID),
			}
			if _, blocked := b.phase6CastFSM.RetryAt(signature, now); blocked {
				if blockedStatus == TaskStatusNotApplicable {
					blockedStatus = TaskStatusCooldown
					blockedReason = "cast_signature_quarantined"
				}
				// [FIX_ROTATION_TIER_TRANSIENT 2026-09-07] ĐÂY LÀ THỦ PHẠM
				// CHÍNH của việc trộn nhầm chiêu — xem bằng chứng ở đầu vòng
				// duyệt.
				//
				// Cách ly chỉ nói "đừng gửi lại ĐÚNG chữ ký này trong 4 giây".
				// Rơi xuống một LUẬT KHÁC vẫn đúng và vẫn cần (Chùy Minh: 198
				// bị cách ly thì còn 199) — nhưng rơi xuống chiêu ĐỜI TRƯỚC của
				// chính mình là hạ cấp vòng chiêu, không phải đổi chiêu.
				if primaryRule {
					blockTierFallback(rulePriority)
				}
				continue
			}
		}
		packet := gscombat.BuildCast(gscombat.CastRequest{
			AntiBotKey: 0, MpsY: int32(target.ID), SkillID: int32(rule.SkillID), MpsX: -1,
		})
		if mode == phase6PlanCast {
			b.phase6RotationRecordCastLevel(int32(rule.SkillID), skillLevel, snapshot.Character.Mounted)
		}
		return Phase6CastPlan{
			Driver: "rotation", SkillID: uint32(rule.SkillID), SkillLevel: skillLevel,
			RangeMPS: rangeMPS, IgnoreDistance: rule.IgnoreDistance,
			Target: target, Packet: packet, RequiresDismount: requiresDismount,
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
		b.phase6RotationRecordCastLevel(skillID, level, snapshot.Character.Mounted)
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
// Trả về danh sách luật ĐÃ XẾP và số luật CHÍNH ở đầu danh sách. Phần đuôi
// (index >= primary) là lưới đỡ đời trước; nơi gọi phải tự quyết định khi nào
// được rơi xuống đó — xem [FIX_ROTATION_TIER_TRANSIENT 2026-09-07].
func (b *Bot) phase6RotationRules(data *gsfightplan.Data, faction, route, playerLevel uint8) ([]gsfightplan.RotationRule, int) {
	if b == nil || data == nil {
		return nil, 0
	}
	if b.phase6RotationRulesData == data && b.phase6RotationRulesFaction == faction &&
		b.phase6RotationRulesRoute == route && b.phase6RotationRulesLevel == playerLevel {
		return b.phase6RotationRulesCached, b.phase6RotationRulesPrimary
	}
	routeKey := fmt.Sprintf("%d:%d", faction, route)
	rules := make([]gsfightplan.RotationRule, 0, 8)
	// superseded giữ các luật bị loại CHỈ vì đã quá trần cấp — tức chiêu đời
	// trước của một chiêu thay thế. Xem khối [FIX_ROTATION_TIER_FALLBACK] bên
	// dưới.
	superseded := make([]gsfightplan.RotationRule, 0, 2)
	for _, rule := range data.Rotations {
		if rule.RouteKey != routeKey {
			continue
		}
		if _, combat := phase6RotationCombatActions[rule.Action]; !combat {
			continue
		}
		if playerLevel < rule.MinLevel {
			continue
		}
		if rule.MaxLevel != 0 && playerLevel > rule.MaxLevel {
			superseded = append(superseded, rule)
			continue
		}
		rules = append(rules, rule)
	}
	for index := 1; index < len(rules); index++ {
		for cursor := index; cursor > 0 && rules[cursor].Priority < rules[cursor-1].Priority; cursor-- {
			rules[cursor], rules[cursor-1] = rules[cursor-1], rules[cursor]
		}
	}
	// [FIX_ROTATION_TIER_FALLBACK 2026-09-07] Chiêu đời trước được giữ làm LƯỚI
	// ĐỠ, xếp sau cùng.
	//
	// Bảng vòng chiêu thay chiêu theo cấp bằng một cặp CÙNG độ ưu tiên: Chùy
	// Minh (11:1) có Khai Thiên Thức (194, cấp 10–89) và Long Thôn Thức (202,
	// từ cấp 90) cùng priority 30, và 202 mang StateGate "learned".
	//
	// Lỗ hổng: đúng lúc nhân vật lên 90, 194 bị trần cấp loại khỏi danh sách
	// còn 202 thì CHƯA được cộng điểm (SkillPlanner cấp điểm theo lượt riêng,
	// baseline_one). Trong khoảng đó vòng chiêu MẤT HẲN chiêu cận chiến lấp chỗ
	// trống, nên trong lúc Phách Địa Thế (198, hồi 10 s) và Khốn Hổ Vân Tiếu
	// (199, hồi 3 s) đang hồi thì bot không có gì để đánh — đúng triệu chứng
	// "trộn chiêu không chạy" vận hành báo.
	//
	// Giữ 194 ở CUỐI danh sách sửa đúng lỗ đó mà không đổi thứ tự mong muốn:
	// vòng duyệt luôn thử 202 trước, và chỉ rơi xuống 194 khi 202 chưa học được.
	// Khi 202 đã học thì 194 không bao giờ tới lượt (202 không có hồi chiêu).
	primary := len(rules)
	for _, fallback := range superseded {
		replaced := false
		duplicate := false
		for _, rule := range rules {
			if rule.SkillID == fallback.SkillID {
				duplicate = true
				break
			}
			if rule.Priority == fallback.Priority {
				replaced = true
			}
		}
		if duplicate || !replaced {
			continue
		}
		rules = append(rules, fallback)
	}
	b.phase6RotationRulesData = data
	b.phase6RotationRulesFaction = faction
	b.phase6RotationRulesRoute = route
	b.phase6RotationRulesLevel = playerLevel
	b.phase6RotationRulesCached = rules
	b.phase6RotationRulesPrimary = primary
	// [PK_TRACE_FULL 2026-09-07] Công bố THỨ TỰ TRỘN CHIÊU đã giải ra, một dòng
	// mỗi lần đổi (route, cấp) — tức vài dòng cho cả đời một nhân vật, không
	// phải mỗi nhịp.
	//
	// Không có dòng này thì "vòng chiêu có đúng thứ tự không" chỉ trả lời được
	// bằng cách lọc COMBAT_CAST_SENT rồi suy ngược, và suy ngược không phân biệt
	// được "luật xếp sai" với "luật đúng nhưng chiêu chưa học / ngoài tầm".
	b.log.Event("PK_ROTATION_PLAN", "role", b.role,
		"faction", faction, "route", route, "level", playerLevel,
		"order", phase6RotationOrderDigest(rules),
		"primary_rules", primary, "tier_fallbacks", len(rules)-primary,
		"outbound", false)
	return rules, primary
}

// phase6RotationOrderDigest dựng "198@p10/cd10s,199@p20/cd3s,202@p30/cd?" —
// đọc một dòng là biết chiêu nào ưu tiên trước và hồi chiêu bảng khai bao nhiêu.
func phase6RotationOrderDigest(rules []gsfightplan.RotationRule) string {
	if len(rules) == 0 {
		return ""
	}
	var builder strings.Builder
	for index, rule := range rules {
		if index > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder, "%d@p%d/r%d/cd%s", rule.SkillID, rule.Priority,
			rule.AttackRadiusMPS, rule.EffectiveCooldown)
		if rule.MaxLevel != 0 {
			fmt.Fprintf(&builder, "/max%d", rule.MaxLevel)
		}
	}
	return builder.String()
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

// phase6RotationRecordCastLevel ghi cấp chiêu và trạng thái cưỡi ngựa lúc tung,
// dùng lại ở phase6RotationMarkCooldown để tra đúng ô của bảng game.
//
// Phải ghi cả NGỰA vì bảng có hai cột riêng và chúng khác nhau thật: 10 chiêu
// trong bảng có TimePerCastOnHorse khác TimePerCast, và cả 10 đều bằng 0 trên
// ngựa — tức không hồi chiêu. Dùng nhầm cột trên ngựa là bot tự chờ vô cớ.
//
// Bắt buộc đi qua hàm này chứ không gán thẳng vào map: phase6RotationLastCastLevel
// KHÔNG được khởi tạo ở NewBot, nên mọi phép gán trực tiếp là
// "assignment to entry in nil map" và làm panic đúng lúc nhân vật chuẩn bị đánh.
// Đo trên log phase10: 236 dòng TASK_STATE_CHANGE ... trigger_reason=reconcile_panic
// block_reason="panic:assignment to entry in nil map" trên task Du Long, khiến
// task về FAILED_SAFE mà không nhả RuntimeContextGate — 126 nhân vật chiếm ngữ
// cảnh, chỉ 6 nhân vật nhả ra.
func (b *Bot) phase6RotationRecordCastLevel(skillID, level int32, mounted bool) {
	if b == nil {
		return
	}
	if b.phase6RotationLastCastLevel == nil {
		b.phase6RotationLastCastLevel = make(map[int32]int32)
	}
	b.phase6RotationLastCastLevel[skillID] = level
	if b.phase6RotationLastCastMounted == nil {
		b.phase6RotationLastCastMounted = make(map[int32]bool)
	}
	b.phase6RotationLastCastMounted[skillID] = mounted
}

// phase6NoteTargetInRange ghi mốc "mục tiêu vào tầm" — nửa đầu của phép đo độ
// trễ ra chiêu.
//
// Chạy TRƯỚC vòng duyệt luật chiêu và hoàn toàn CHỈ ĐỌC: nó không mở, không
// đóng, không đổi lý do của bất kỳ cổng nào. Đặt ở đây thay vì trong vòng lặp vì
// vòng lặp `continue` ở cổng hồi chiêu TRƯỚC khi tính tầm — mốc đặt trong đó sẽ
// bỏ qua đúng những lần mục tiêu vào tầm trong lúc chiêu đang hồi, tức tự giấu
// mất phần độ trễ cần đo nhất.
//
// Thước đo là "trong tầm của ÍT NHẤT MỘT chiêu dùng được ngay": đúng thời điểm
// bot đã có thể bắt đầu bắn. Vì thế lấy tầm LỚN NHẤT trong các luật đã học,
// không bị cấm, và khớp vũ khí. Không dùng phase6RouteCastRangeMPS ở đây —
// hàm đó lấy sàn 520 MPS nên với ba hệ phái cận chiến (Thương Thiên 140, Chuỳ
// Minh 80, Chỉ Đoàn 80) nó sẽ báo "vào tầm" từ lúc còn cách bốn lần tầm thật.
func (b *Bot) phase6NoteTargetInRange(snapshot ServerSnapshot, now time.Time,
	data *gsfightplan.Data, rules []gsfightplan.RotationRule) {

	if b == nil || data == nil {
		return
	}
	target, targetReady := b.phase6RotationTarget(snapshot, now)
	if !targetReady || target.ID == 0 {
		b.phase6ClearTargetInRange()
		return
	}
	weaponCategory, weaponKnown := phase6WeaponCategory(snapshot)
	reach := uint32(0)
	for _, rule := range rules {
		skillLevel, learned := b.phase6RotationSkillLevel(snapshot, rule.SkillID)
		if !learned {
			continue
		}
		if forbidden, known := b.phase6RotationSkillForbidden(snapshot, rule.SkillID); !known || forbidden != 0 {
			continue
		}
		profile, valid := data.Profile(rule.SkillID)
		if !valid {
			continue
		}
		if profile.WeaponLimit != 0 {
			if !weaponKnown || int16(weaponCategory) != profile.WeaponLimit {
				continue
			}
		}
		rangeMPS := b.phase6RotationRangeMPS(rule, profile, skillLevel)
		if rangeMPS == 0 {
			continue
		}
		if clientRange := phase6ClientCastRangeMPS(rangeMPS); clientRange > reach {
			reach = clientRange
		}
	}
	if reach == 0 {
		b.phase6ClearTargetInRange()
		return
	}
	if !phase6WithinRange(snapshot.Character.Position, target.Position, reach) {
		b.phase6ClearTargetInRange()
		return
	}
	if b.phase6InRangeNpcID == target.ID {
		return
	}
	b.phase6InRangeNpcID = target.ID
	b.phase6InRangeAt = now
	if b.log != nil {
		// self_fight_mode / target_fight_mode là PHÉP ĐO, không phải cổng.
		//
		// fnEnemy đòi m_FightMode != 0 ở CẢ HAI bên (knpcrelation.cpp:275), mà
		// không có gói c2s nào bật cờ đó — engine chỉ khôi phục nó từ DB lúc vào
		// thế giới (kplayer.cpp:3562). Nếu hạm đội chạy với cờ đã bật sẵn thì
		// KHÔNG cần thêm lệnh Lua SetFightState nào cả, tiết kiệm đúng một lệnh
		// script mỗi bot mỗi map.
		//
		// Đo trước, quyết sau. Cố tình KHÔNG chặn theo cờ này ở đây: chốt theo
		// m_FightMode ở tầng chọn mục tiêu là cách chắc chắn để không đánh một
		// đòn nào trong cả trận Tống Kim (Battle:SignUp đặt cả hai phe về 0).
		selfFightMode, selfFightModeKnown := false, false
		if self, ok := b.world.Self(); ok {
			selfFightMode, selfFightModeKnown = self.FightMode, self.HasFightMode
		}
		b.log.Event("COMBAT_TARGET_IN_RANGE",
			"target_npc_id", target.ID, "reach_mps", reach,
			"distance_sq", phase6DistanceSquared(snapshot.Character.Position, target.Position),
			"self_fight_mode", selfFightMode, "self_fight_mode_known", selfFightModeKnown,
			"target_fight_mode", target.FightMode, "target_fight_mode_known", target.HasFightMode,
			"target_level", target.Level, "target_camp", target.CurrentCamp,
			"outbound", false)
	}
}

func (b *Bot) phase6ClearTargetInRange() {
	if b == nil {
		return
	}
	b.phase6InRangeNpcID = 0
	b.phase6InRangeAt = time.Time{}
}

// phase6TargetInRangeLatency trả về độ trễ từ lúc mục tiêu vào tầm tới bây giờ,
// và false nếu mốc thuộc về một mục tiêu khác. Mốc lệch mục tiêu thì KHÔNG được
// suy ra số nào cả — thà thiếu một mẫu còn hơn có một mẫu sai.
func (b *Bot) phase6TargetInRangeLatency(targetNpcID uint32, now time.Time) (time.Duration, bool) {
	if b == nil || targetNpcID == 0 || b.phase6InRangeNpcID != targetNpcID || b.phase6InRangeAt.IsZero() {
		return 0, false
	}
	latency := now.Sub(b.phase6InRangeAt)
	if latency < 0 {
		return 0, false
	}
	return latency, true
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
	// TRA THẲNG BẢNG GAME. Không còn đường cong của bảng cũ.
	//
	// gsfightplan.SkillTable sinh từ setting/fightskill/skill.txt cộng ghi đè
	// theo cấp tính bằng CHÍNH hàm FightSkill:GetLevelData của game, nên con số
	// ở đây là con số server dùng, không phải bản xấp xỉ.
	//
	// Đơn vị của bảng là KHUNG HÌNH — đúng đơn vị engine lưu
	// (m_nMinTimePerCast, kfightskilltemplate.cpp:208). Đổi ra giây ở đúng một
	// chỗ, tại đây.
	level := clampSkillLevel(b.phase6RotationLastCastLevel[skillID])
	mounted := b.phase6RotationLastCastMounted[skillID]
	frames := int64(0)
	if skill, found := gsfightplan.Skill(skillID); found {
		frames = skill.CastFrames(level, mounted)
	}
	if frames <= 0 {
		// KHÔNG ĐOÁN. Bảng nói chiêu này không có giãn cách riêng, hoặc bot
		// không tra được chiêu. Client cũng không có nhánh đoán nào: nó chạy
		// cùng bộ mã với server nên GetDelayPerCast luôn trả một con số thật,
		// và 0 nghĩa là THẬT SỰ không có hồi chiêu.
		//
		// Giãn cách vẫn còn và vẫn đủ: castFloorDuration là sàn chung của cả
		// nhân vật, áp cho mọi chiêu, đo từ lúc GỬI.
		delete(b.phase6RotationReadyAt, skillID)
		return
	}
	cooldown := float64(frames) / phase6ServerFramesPerSecond
	b.phase6RotationReadyAt[skillID] = now.Add(time.Duration(cooldown * float64(time.Second)))
}

// Không còn phase6RotationMarkCooldownError.
//
// Chính sách CDERR +1 giây đã bị xoá. Nó là lớp trạng thái thứ hai do bot tự
// bịa, và nó ĐẦU ĐỘC vĩnh viễn đồng hồ cục bộ: mốc chỉ bị nới ra, không bao giờ
// co lại, nên một lần lệch đồng hồ làm chiêu đó chậm mãi tới hết phiên.
//
// Client làm gì khi thi triển thất bại: nó ghi lại CD TỪ BẢNG, không cộng biên.
// knpc.cpp:3131 gọi thẳng SetNextCastTime(m_ActiveSkillID, dwCurrentTime,
// spSkill->GetDelayPerCast(m_bRideHorse)) trên nhánh thất bại, kèm đúng ghi chú
// của tác giả rằng client vẫn ghi CD dù phóng chiêu hỏng. Đó là hành vi Task 1
// sao chép: xem nhánh SkillFailureCooldown trong finishPhase6CastTerminal, nó
// gọi lại phase6RotationMarkCooldown với mốc "bây giờ".
//
// Công thức thật của client, để đối chiếu khi bảng số nghi ngờ có sai:
//
//	delay = bRideHorse ? TimePerCastOnHorse : TimePerCast   (kfightskill.cpp:362)
//	next  = now + delay - GetDecreaseSkillCastTime(skillId) (knpcskill.cpp:597)
//	cổng  = dwNextCastTime <= dwCurrTime, sai thì CDERR     (knpcskill.cpp:1683)
//
// Hai vế bot CHƯA có dữ liệu, và cả hai đều lệch về phía AN TOÀN (bot chờ lâu
// hơn client, nên không sinh thêm CDERR):
//   - TimePerCastOnHorse: gsfightplan chỉ sinh BaseTimePerCastFrames từ cột
//     TimePerCast. Bot xuống ngựa mới đánh (xem cổng combat_mounted) nên đường
//     đi ngựa gần như không chạm tới.
//   - GetDecreaseSkillCastTime: giảm hồi chiêu từ trang bị/hiệu ứng. Bỏ qua nó
//     làm bot chờ DÀI hơn mức cần, không bao giờ ngắn hơn.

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
		// [FLOW_MOVING_RADAR 2026-09-09] TK/BHD tự quét ngay khi leader
		// chưa có target; không đứng chờ khoảng trống target của cả PT.
		if !trainingScan && !underAttack && !b.radarWhileMoving() &&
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
// phase6ClientCastRangeMPS trả về tầm cho phép RA ĐÒN: 100% tầm thật của chiêu.
//
// XUẤT XỨ — hai vế, đừng nhầm vế nào với vế nào (đã kiểm chứng lại trên engine
// gốc sau phản hồi "quái khá gần, client đánh tới mà bot không đánh tới"):
//
// (1) ENGINE cho phép bắn ở ĐÚNG 100%. knpcskill.cpp:559 chốt
// `nDistance <= spFightSkill->GetAttackRadius()`, sai thì trả
// emFIGHTSKILL_USEFAILED_RADIUSERR; client tự kiểm y hệt trước khi gửi
// (KNpc::DoSkill — knpc.cpp:2776). Không có biên thu nào ở cổng cho phép bắn.
//
// (2) CON SỐ 90% chỉ là bán kính TIẾN VÀO của auto-AI. libscriptfuns_ai.cpp:69
// (LuaSetActiveSkill) thu tầm còn 90% rồi gán vào g_cAutoAi.m_nAttackRadius —
// đại lượng mà FollowPeople (knpcai.cpp:3666) dùng để quyết định ĐÁNH ngay hay
// CHẠY ĐẾN, KHÔNG phải cổng cho phép bắn. Bản cũ của hàm này trả
// rangeMPS*9/10 và dùng chung cho CẢ cổng ra đòn lẫn nhánh tiến vào, nên bot
// tự siết hẹp hơn client 10% ở cổng ra đòn: mục tiêu đứng trong dải 90–100%
// tầm thì client bắn được còn bot đứng nhìn.
//
// Mọi nơi hỏi "chiêu này với tới được không" (rotation gate, freshness gate,
// dây xích, follow lane) đều qua hàm này, nên đổi về 100% là đổi toàn bộ các
// câu hỏi "với tới" về đúng chuẩn engine cùng một lúc — các thước đo vẫn khớp
// nhau, không sinh livelock "chân dừng ở vành ngoài, tay không bắn".
func phase6ClientCastRangeMPS(rangeMPS uint32) uint32 {
	return rangeMPS
}

// phase6ClientApproachRangeMPS trả về bán kính bot TIẾN VÀO tới là dừng: 90%
// tầm thật, đúng theo auto-AI của client gốc — libscriptfuns_ai.cpp:69:
//
//	nAttackRadius = min(spSkill->GetAttackRadius() * 9 / 10, nAttackRadius);
//
// Dừng sâu hơn mép tầm 10% là quãng đệm chống mục tiêu chạy tiếp trong quãng
// gói bay: server kiểm khoảng cách tại thời điểm xử lý gói (kskillcast.cpp:246),
// bắn đúng mép tầm là bắn vào một khoảng cách đã hết hạn. Chỉ được siết VÀO so
// với cổng ra đòn (phase6ClientCastRangeMPS), không bao giờ nới RA.
func phase6ClientApproachRangeMPS(rangeMPS uint32) uint32 {
	if rangeMPS == 0 {
		return 0
	}
	return rangeMPS * 9 / 10
}

// phase6RotationRangeMPS lấy tầm đánh từ gsfightplan.SkillTable — bảng sinh
// THẲNG từ dữ liệu game — chứ không lấy từ rule hay profile của bảng cũ.
//
// Vì sao đổi nguồn: bảng cũ sinh từ một bộ CSV mà người vận hành viết để minh
// hoạ cách cộng điểm, và nó lệch thật. Đo ngày 02/09/2026 ở cấp chiêu 20, chín
// chiêu sai tầm, trong đó hai chiêu bắn NGOÀI tầm server cho phép nên mọi đòn ở
// dải đó ăn RADIUSERR:
//
//	Huyền Âm Trảm (83)       bảng cũ 640 -> thật 520   (chiêu chính)
//	Hỏa Liên Phần Hoa (494)  bảng cũ 800 -> thật 520
//	Lệ Ma Đoạt Hồn (154)     bảng cũ 800 -> thật 520
//	Nhiếp Hồn Loạn Tâm (155) bảng cũ 800 -> thật 520
//
// Hai chiêu nữa cho thấy vì sao phải chạy script chứ không đọc suông skill.txt:
// Thiên Trúc Tuyệt Đao (27) và Thiên Ngoại Lưu Tinh (156) có tầm NỀN 640/520
// trong skill.txt, nhưng script môn phái ghi đè cả hai thành 600.
//
// Rule vẫn giữ quyền quyết định DÙNG CHIÊU NÀO Ở CẤP NÀO — đó là lựa chọn của
// người vận hành. Nhưng TẦM ĐÁNH là sự thật của game, và chỉ có một nguồn.
func (b *Bot) phase6RotationRangeMPS(rule gsfightplan.RotationRule,
	profile gsfightplan.SkillProfile, skillLevel int32) uint32 {

	rangeMPS := uint32(0)
	if skill, found := gsfightplan.Skill(int32(rule.SkillID)); found {
		if radius := skill.AttackRadiusMPS(clampSkillLevel(skillLevel)); radius > 0 {
			rangeMPS = uint32(radius)
		}
	}
	if rangeMPS == 0 {
		// Không tra được chiêu trong bảng game: giữ nguyên đường cũ thay vì đoán
		// một con số. Bảng game phủ 1.863 chiêu nên nhánh này gần như không tới.
		rangeMPS = uint32(rule.AttackRadiusMPS)
		if rangeMPS == 0 {
			if profile.AttackRadiusMPS > 0 {
				rangeMPS = uint32(profile.AttackRadiusMPS)
			} else {
				rangeMPS = phase6SafeCastMax
			}
		}
	}
	if rangeMPS > phase6MaxCastRangeMPS {
		return phase6MaxCastRangeMPS
	}
	return rangeMPS
}

// clampSkillLevel đưa cấp chiêu về miền tra bảng.
//
// Cấp 0 (chưa biết) tra như cấp 1: 75 trong 1.863 chiêu có đường cong theo cấp,
// và ở cấp 1 đường cong luôn cho tầm NGẮN nhất, hồi chiêu DÀI nhất — sai về phía
// an toàn, không bao giờ sinh RADIUSERR hay CDERR.
func clampSkillLevel(level int32) uint8 {
	if level <= 0 {
		return 1
	}
	if level > 255 {
		return 255
	}
	return uint8(level)
}

// phase6SkillCostShort trả true khi BIẾT CHẮC không đủ tài nguyên để thi triển
// chiêu này ở cấp hiện tại.
//
// [FIX_CAST_MANA_GATE 2026-09-07] Đây là cổng client mà bot đang thiếu, và là
// một đường IM LẶNG THẬT của server chứ không phải suy đoán. Truy theo code:
//
//	knpc.cpp:2677  if (CanCastOutSkill(...) && (m_Kind != kind_player ||
//	                   m_SkillList.CostForCast(m_ActiveSkillID)))
//	knpcskill.cpp:994  CostForCast -> m_rNpc.Cost(GetSkillCostType(), GetSkillCost())
//
// Cost() trả FALSE khi thiếu ⇒ cả khối if hỏng ⇒ server `return`, KHÔNG gửi gói
// 93 và cũng KHÔNG gửi gói báo lỗi (macro __PROCESS_USESKL_FAILED__ chỉ notify ở
// bản client). Bot ngồi chờ hết CombatCastTimeout rồi ghi receipt_timeout.
// Client không bao giờ rơi vào đó vì nó gọi CheckCastCost (knpcskill.cpp:979)
// TRƯỚC khi gửi, và lặng lẽ dùng chiêu khác.
//
// Số thật, lấy từ skill_cost_v của script môn phái (KHÔNG phải cột CostValue
// của skill.txt — cột đó bằng 0 ở cả 1.875 dòng): Chùy Minh cấp chiêu tối đa
// tốn 250 nội lực cho Phách Địa Thế, 50 cho Khốn Hổ Vân Tiếu, 20 cho Khai Thiên
// Thức. Một vòng chiêu đầy đủ là hơn 300 nội lực.
//
// Trả false khi CHƯA BIẾT (không có ảnh chụp sinh lực, chưa có MaxMana, hoặc
// bảng không có số cho chiêu này) — thiếu dữ liệu thì cứ bắn như cũ, đúng
// hướng an toàn: cùng lắm là mất một lượt như hiện nay, còn chặn nhầm là bot
// đứng nhìn.
func (b *Bot) phase6SkillCostShort(skillID, skillLevel int32) (bool, string) {
	if b == nil || b.world == nil {
		return false, ""
	}
	skill, found := gsfightplan.Skill(skillID)
	if !found {
		return false, ""
	}
	cost := skill.CostAt(clampSkillLevel(skillLevel))
	if cost <= 0 {
		return false, ""
	}
	self, known := b.world.Self()
	if !known || !self.HasVitals || self.MaxMana == 0 {
		return false, ""
	}
	if int64(self.CurrentMana) >= cost {
		return false, ""
	}
	return true, "skill_cost_short"
}

package gsfightplan

// Bảng thông số chiêu thức lấy THẲNG từ dữ liệu game.
//
// Vì sao có tệp này, tách khỏi data_generated.go: bảng cũ sinh từ một bộ CSV mà
// người vận hành viết để MINH HOẠ cách cộng điểm và cách trộn delay. Bộ CSV đó
// bị .gitignore và không còn trên đĩa, nên bảng cũ KHÔNG tái sinh được — và nó
// đã lệch thật: 7 chiêu sai AttackRadius so với skill.txt, 5 nằm trong vòng
// chiêu, 2 trong đó bắn ngoài tầm server cho phép nên mọi đòn ở dải đó ăn
// RADIUSERR.
//
// Phân vai rõ ràng từ nay:
//
//	SkillTable (tệp này)  — SỰ THẬT của game: tầm đánh, giãn cách thi triển.
//	                        Sinh bằng tools/skilldatagen từ gamedata/.
//	data_generated.go     — QUYẾT ĐỊNH của người vận hành: cách cộng điểm,
//	                        chiêu nào dùng ở cấp nào, đội hình, phi phong.
//
// Khi hai bên bất đồng về một con số của game, SkillTable đúng.

// MẬT TỊCH (tu luyện) — VÌ SAO BẢNG TĨNH NÀY VẪN AN TOÀN
//
// Bảng này KHÔNG bao gồm mật tịch, và không thể bao gồm: mật tịch là trang bị
// của từng nhân vật, nên nó là trạng thái ĐỘNG chứ không phải dữ liệu tĩnh.
//
// KEnchantSkill ghi đè cả hai trường bot dùng, hỏi bảng magic của chính nó
// trước rồi mới rơi về chiêu gốc:
//
//	KEnchantSkill::GetAttackRadius   (kenchantskill.cpp:266)
//	KEnchantSkill::GetDelayPerCast   (kenchantskill.cpp:359)
//
// Cách trộn: SET đè thẳng, còn ADD/MUL trộn với magic gốc lấy từ
// GetSkillMagic(skillId, skillLevel) — tức đúng bảng này (kenchantskill.cpp:114-144).
//
// ĐÃ KHẢO SÁT TOÀN BỘ 12 tệp enchant/book/*.lua ngày 02/09/2026. Mọi hiệu ứng
// trên hai trường này đều đi MỘT HƯỚNG:
//
//	skill_attackradius        ADD, LUÔN DƯƠNG   (+48..+275 tuỳ phái và cấp sách)
//	skill_mintimepercast_v    ADD, LUÔN ÂM      (tới -33*18 khung ở Nga My)
//	                          + một MUL -90 ở Đường Môn
//
// Suy ra một bảo đảm chắc chắn, không phải phỏng đoán:
//
//	tầm thật     >= tầm trong bảng này  => bot đứng GẦN hơn cần, không RADIUSERR
//	hồi chiêu thật <= số trong bảng này => bot CHỜ LÂU hơn cần, không CDERR
//
// Nên bảng tĩnh là CẬN DƯỚI AN TOÀN của năng lực thật. Bot chậm hơn mức tối ưu ở
// nhân vật có mật tịch cao, nhưng không bao giờ sinh gói bị từ chối.
//
// Chỗ mất mát lớn nhất, đáng làm tiếp: Nga My giảm tới 33 giây hồi chiêu
// (emei.lua), nên chiêu hỗ trợ của Nga My đang bị bot chờ lâu hơn thực tế rất
// nhiều. Muốn hết thì phải đọc được trạng thái mật tịch của nhân vật rồi áp cùng
// phép trộn ở trên.
//
// LƯU Ý RIÊNG VỀ AURA: mật tịch Nga My còn nới `missile_range` (+1..+6), và đó
// là PHẠM VI ẢNH HƯỞNG của aura — một magic KHÁC HẲN skill_attackradius. Bảng
// này không mang missile_range, nên đừng dùng AttackRadiusMPS để suy ra vùng phủ
// aura.

// SkillLevelValue là một mốc đổi giá trị theo cấp kỹ năng.
//
// Bảng nén theo ĐIỂM ĐỔI, không phải một ô mỗi cấp: script môn phái mô tả giá
// trị bằng đường cong, và phần lớn chiêu giữ nguyên một giá trị suốt 20+ cấp.
type SkillLevelValue struct {
	Level uint8
	Value int32
}

// SkillLevels là toàn bộ thông số của một chiêu, theo đúng thứ tự engine áp:
// giá trị nền từ setting/fightskill/skill.txt, rồi ghi đè theo cấp từ script
// môn phái.
type SkillLevels struct {
	ID        int32
	Name      string
	ClassName string
	MaxLevel  int

	// Giá trị nền, đọc từ skill.txt.
	BaseAttackRadiusMPS   int64
	BaseCastFrames        int64
	BaseCastFramesOnHorse int64
	BaseCost              int64
	IgnoreDistance        bool

	// Ghi đè theo cấp, tính bằng FightSkill:GetLevelData của chính game.
	AttackRadiusByLevel      []SkillLevelValue
	CastFramesByLevel        []SkillLevelValue
	CastFramesOnHorseByLevel []SkillLevelValue
	CostByLevel              []SkillLevelValue
}

// CostAt trả chi phí (nội lực/nộ khí, theo SkillCostType) của MỘT lần thi triển
// ở cấp chiêu đã cho.
//
// [FIX_CAST_MANA_GATE 2026-09-07] Engine trừ tài nguyên NGAY trên đường quyết
// định có bắn hay không: KNpc::DoSkill (knpc.cpp:2677) chạy
//
//	if (CanCastOutSkill(...) && (m_Kind != kind_player || CostForCast(m_ActiveSkillID)))
//
// và CostForCast → KNpc::Cost(type, value) trả FALSE khi không đủ ⇒ cả khối if
// hỏng ⇒ server `return` KHÔNG gửi gói 93, cũng không gửi gói báo lỗi nào. Bot
// chờ hết CombatCastTimeout rồi tự kết luận receipt_timeout.
//
// Client không bao giờ rơi vào đó vì nó gọi CheckCastCost (knpcskill.cpp:979)
// TRƯỚC khi gửi và im lặng đổi chiêu khác. Bot phải làm đúng như vậy.
func (skill SkillLevels) CostAt(level uint8) int64 {
	return valueAtLevel(skill.CostByLevel, skill.BaseCost, level)
}

// AttackRadiusMPS trả về tầm đánh THẬT của chiêu ở cấp đã cho.
//
// Đây là con số server dùng để chấp nhận hay từ chối gói chiêu:
// knpcskill.cpp:559 chốt `nDistance <= GetAttackRadius()`, sai thì trả
// emFIGHTSKILL_USEFAILED_RADIUSERR. Không có biên nới nào ở phía server.
func (skill SkillLevels) AttackRadiusMPS(level uint8) int64 {
	return valueAtLevel(skill.AttackRadiusByLevel, skill.BaseAttackRadiusMPS, level)
}

// CastFrames trả về giãn cách tối thiểu giữa hai lần thi triển, tính bằng KHUNG
// HÌNH, đúng vế tĩnh của công thức client:
//
//	delay = bRideHorse ? TimePerCastOnHorse : TimePerCast    (kfightskill.cpp:362)
//	next  = now + delay - GetDecreaseSkillCastTime(skillId)  (knpcskill.cpp:597)
//
// Vế trừ là phần ĐỘNG (giảm hồi chiêu từ trang bị/hiệu ứng) và bot không quan
// sát được. Bỏ qua nó làm bot chờ DÀI hơn client, không bao giờ ngắn hơn — nên
// nó không thể sinh thêm CDERR.
func (skill SkillLevels) CastFrames(level uint8, onHorse bool) int64 {
	if onHorse {
		return valueAtLevel(skill.CastFramesOnHorseByLevel, skill.BaseCastFramesOnHorse, level)
	}
	return valueAtLevel(skill.CastFramesByLevel, skill.BaseCastFrames, level)
}

// valueAtLevel lấy mốc cuối cùng có Level <= level; chưa tới mốc nào thì dùng
// giá trị nền của skill.txt.
func valueAtLevel(points []SkillLevelValue, base int64, level uint8) int64 {
	value := base
	for _, point := range points {
		if point.Level > level {
			break
		}
		value = int64(point.Value)
	}
	return value
}

var skillTableIndex map[int32]int

// Skill tra một chiêu theo id.
func Skill(skillID int32) (SkillLevels, bool) {
	if skillTableIndex == nil {
		skillTableIndex = make(map[int32]int, len(SkillTable))
		for position := range SkillTable {
			skillTableIndex[SkillTable[position].ID] = position
		}
	}
	position, found := skillTableIndex[skillID]
	if !found {
		return SkillLevels{}, false
	}
	return SkillTable[position], true
}

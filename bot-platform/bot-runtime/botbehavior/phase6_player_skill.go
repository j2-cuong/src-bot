package botbehavior

import (
	"sync"

	"kiemthe/bot-platform/bot-runtime/gsfightplan"
)

// phase6PlayerOnlySkill cho biết một chiêu CHỈ người chơi mới thi triển được.
//
// Nguồn: engine chốt môn phái ngay ở cổng cho phép thi triển —
// knpcskill.cpp:1628 (__CheckLimit):
//
//	spFightSkill->GetFactionLimited() == rcPlayer.m_cPlayerFaction.GetFactionId()
//
// Quái không có môn phái (m_cPlayerFaction chỉ tồn tại trên KPlayer), nên một
// chiêu có FactionLimit khác 0 bay ra thì kẻ bắn chắc chắn là NGƯỜI CHƠI.
//
// Dùng để làm gì: gói chiêu thức 93/133 mang LauncherID nhưng KHÔNG mang Kind.
// Kind chỉ có trong gói toàn trạng, mà gói đó đi theo vòng tròn của region
// (KRegion::Activate — mỗi khung hình đúng một npc, quấn tại 2×N). Chờ nó mới
// dám kết luận "kẻ bắn là người chơi" là tự thêm một quãng chết vào đúng lúc
// đang bị đánh. Client không chờ gì cả: nó ghi thẳng SetLastDamageNpcIdx từ
// chính gói chiêu (kprotocolmgr.cpp:1048) rồi đánh trả ở nhịp AI kế tiếp
// (kautoai.cpp:454).
//
// Bot vẫn phải cẩn thận hơn client ở đúng một điểm — nó còn phải ĐỔI CHẾ ĐỘ PK,
// mà đổi PK vì một con quái đánh mình là sai. FactionLimit là bằng chứng đủ để
// tách hai trường hợp đó mà không tốn một gói nào.
var (
	phase6PlayerOnlySkillOnce sync.Once
	phase6PlayerOnlySkillSet  map[uint32]struct{}
)

func phase6PlayerOnlySkill(skillID uint32) bool {
	if skillID == 0 {
		return false
	}
	phase6PlayerOnlySkillOnce.Do(func() {
		data := gsfightplan.Canonical()
		set := make(map[uint32]struct{}, len(data.Profiles))
		for _, profile := range data.Profiles {
			if profile.ID > 0 && profile.FactionLimit != 0 {
				set[uint32(profile.ID)] = struct{}{}
			}
		}
		phase6PlayerOnlySkillSet = set
	})
	_, found := phase6PlayerOnlySkillSet[skillID]
	return found
}

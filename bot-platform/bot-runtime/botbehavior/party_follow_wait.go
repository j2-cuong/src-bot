package botbehavior

import (
	"time"
)

// [FIX_LEADER_WAITS_FOR_TEAM 2026-09-08] Đội trưởng dừng chờ đội trong sự kiện
// CẤM PHÙ.
//
// Vì sao cần, và vì sao chỉ ở đây:
//
// Client KHÔNG có nguồn toạ độ đồng đội. S2C_TEAM_MEMBER_STATE
// (old_src/gameworld/include/protocol/kprotocol.h:686) chỉ mang
// nPlayerId/btOnline/btLevel/dwMapId — không có x,y. Đó chính là lý do Càn Khôn
// Phù phải hỏi GameCenter (Item.tbQianKunFu:SelectMemberPos) mới biết đồng đội
// đứng đâu.
//
// Hệ quả: ở bãi boss (ĐƯỢC dùng phù) thành viên bám được đội trưởng ở mọi
// khoảng cách. Nhưng trong Tống Kim và Bạch Hổ Đường (CẤM phù), đội trưởng chạy
// ra ngoài tầm đồng bộ là thành viên mù hoàn toàn — nó chỉ còn đi tới được chỗ
// cuối cùng còn thấy đội trưởng. Muốn giữ luật "bám đội trưởng 100%" mà vẫn cấm
// phù thì chỉ còn một cách: ĐỘI TRƯỞNG PHẢI CHỜ.
//
// KHÔNG áp cho LUYỆN CÔNG. Vận hành chốt riêng cho bãi luyện: "đội trưởng đến
// trước rồi tự đánh, không phải chờ ai hết; thành viên phù lên sau hoặc chạy
// lên sau thì tùy". Đó đúng là hành vi của FIX_LEADER_FIGHTS_ON_ARRIVAL
// (training_controller.go:2451) và nó phải giữ nguyên.
const (
	// partyLeaderWaitRadius là khoảng cách tối đa cho phép giữa đội trưởng và
	// một thành viên trước khi đội trưởng dừng lại.
	//
	// Lấy theo tầm đồng bộ chứ không lấy theo thẩm mỹ đội hình: mục đích của
	// việc chờ là giữ thành viên NẰM TRONG tầm mà đội trưởng còn nhìn thấy
	// được, vì ngoài tầm đó thành viên mất hẳn toạ độ để bám.
	partyLeaderWaitRadius = 1600
	// partyLeaderWaitCeiling là trần chờ cho MỘT lần dừng.
	//
	// Phải có trần: một thành viên chết, mất kết nối hoặc kẹt đường sẽ giữ chân
	// cả cánh quân tới hết trận. Quá trần thì đội trưởng đi tiếp và thành viên
	// đó tự bám theo vết cuối.
	partyLeaderWaitCeiling = 45 * time.Second
)

// partyLeaderWaitForTeamReason trả lý do đội trưởng nên dừng chờ, rỗng nếu được
// đi tiếp.
//
// Chỉ đếm đồng đội ĐANG Ở CÙNG BẢN ĐỒ theo ảnh chụp tổ đội (dwMapId là trường
// DUY NHẤT đáng tin về vị trí đồng đội mà server có gửi). Đồng đội ở bản đồ
// khác chưa vào trận thì không phải việc của cổng này — chờ họ là đứng im vô
// hạn.
//
// Thành viên ở cùng bản đồ mà KHÔNG nhìn thấy trong world nghĩa là đã ra ngoài
// tầm đồng bộ — đó đúng là tín hiệu phải dừng, vì lúc đó chính họ cũng đã mất
// dấu đội trưởng.
func (b *Bot) partyLeaderWaitForTeamReason(now time.Time) string {
	if b == nil || b.world == nil || b.team == nil {
		return ""
	}
	self, selfKnown := b.world.Self()
	if !selfKnown || self.PositionRevision == 0 {
		return ""
	}
	members := b.team.Members()
	if len(members) <= 1 {
		return ""
	}
	mapID := b.world.MapTemplateID()
	selfPlayerID := self.PlayerID
	if selfPlayerID == 0 {
		selfPlayerID = b.team.SelfPlayerID()
	}
	behind, offSync := 0, 0
	for _, member := range members {
		if member.PlayerID == 0 || member.PlayerID == selfPlayerID || !member.Online {
			continue
		}
		// CHƯA BIẾT ĐỒNG ĐỘI Ở BẢN ĐỒ NÀO THÌ KHÔNG ĐƯỢC BẮT ĐỘI TRƯỞNG CHỜ.
		//
		// Member.MapID = 0 nghĩa là ảnh chụp tổ đội chưa mang bản đồ của người
		// đó, không phải "người đó ở cùng bản đồ". Đếm nó là chờ sẽ giữ chân
		// đội trưởng ngay lúc vừa vào trận, khi ảnh chụp tổ đội còn trống —
		// đúng lớp lỗi "một trường chưa biết bị coi là bằng chứng" đã lặp nhiều
		// vòng trong repo này.
		if member.MapID == 0 || int32(member.MapID) != mapID {
			continue
		}
		entity, visible := b.world.EntityByPlayerID(member.PlayerID)
		if !visible || entity.ID == 0 {
			offSync++
			continue
		}
		dx := int64(entity.Position.X) - int64(self.Position.X)
		dy := int64(entity.Position.Y) - int64(self.Position.Y)
		if dx*dx+dy*dy > int64(partyLeaderWaitRadius)*int64(partyLeaderWaitRadius) {
			behind++
		}
	}
	if behind == 0 && offSync == 0 {
		b.partyLeaderWaitSince = time.Time{}
		return ""
	}
	if b.partyLeaderWaitSince.IsZero() {
		b.partyLeaderWaitSince = now
	}
	if now.Sub(b.partyLeaderWaitSince) >= partyLeaderWaitCeiling {
		// Quá trần: đi tiếp, đừng để một người kẹt giữ chân cả cánh quân. Đặt
		// lại mốc để lần tụt sau vẫn được trọn quãng chờ.
		b.partyLeaderWaitSince = time.Time{}
		return ""
	}
	if offSync > 0 {
		return "party_wait_member_off_sync"
	}
	return "party_wait_member_behind"
}

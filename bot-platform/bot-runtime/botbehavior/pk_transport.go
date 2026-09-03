package botbehavior

import (
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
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

// [FIX_TALISMAN_FIGHTMODE 2026-09-04] fightStateBlocksTeleport cho biết nhân
// vật đang Ở TRẠNG THÁI CHIẾN ĐẤU (m_FightMode=1, cờ 0x08 của PLAYER_SYNC —
// knpc.cpp:5641-5642) nên CHƯA được niệm phù dịch chuyển.
//
// Vì sao: script Càn Khôn Phù/Truyền Tống Phù niệm 10 giây và BỊ HUỸ khi nhân
// vật đang chiến đấu hoặc nhúc nhích — đo trên log 03/09/2026: 20 lần
// TELEPORT_TIMEOUT task USE_QIANKUN_TALISMAN (hint của chính code cũ thừa nhận
// cơ chế này), 2 bot bị lặp 12 và 6 lần; 1.126 WORLD_MAP_CHANGED / 297 char
// chỉ trong 16 phút train. Client gốc: người chơi chờ nhịp hoàn衣食 (ngoài
// chiến đấu) mới dùng phù — bot cũng phải vậy.
//
// Đáy thời gian (CLAUDE.md §5.6 — cổng đo bằng đồng hồ luôn thủng): nếu
// FightMode giữ nguyên quá teleportFightStateGrace (60 giây —FightMode của
// người chơi tự tắt khi thoát giao tranh, còn script sự kiện tự trả 0 khi trận
// đóng) thì thôi chặn, để đường TELEPORT_TIMEOUT/nhịp lùi của từng luồng tự
// xử lý. Không chặn thì khi FightMode bị kẹt bật, bot mất luôn đường về nhà.
const teleportFightStateGrace = 60 * time.Second

func (b *Bot) fightStateBlocksTeleport(now time.Time) bool {
	if b == nil || b.world == nil {
		return false
	}
	self, known := b.world.Self()
	if !known || !self.HasFightMode || !self.FightMode {
		b.teleportFightStateSince = time.Time{}
		return false
	}
	if b.teleportFightStateSince.IsZero() {
		b.teleportFightStateSince = now
		return true
	}
	return now.Sub(b.teleportFightStateSince) < teleportFightStateGrace
}

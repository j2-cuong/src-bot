package botbehavior

import (
	"math"
	"math/rand"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// ItemGranter xin GameServer cấp vật phẩm cho một nhân vật bot.
//
// Tách thành interface để phần hành vi không phụ thuộc vào việc kênh xin đồ
// được hiện thực bằng file, DB hay gì khác sau này.
type ItemGranter interface {
	RequestItem(role string, template grantqueue.Template, count int, now time.Time) (string, error)
	// MarkOnline báo phiên game của nhân vật này đang sống. Phía GameServer chỉ
	// cấp vật phẩm khi thấy nhịp tim còn tươi, nên nếu một người thật đăng nhập
	// vào tài khoản bot thì nhịp tim tắt và không cấp được nữa.
	MarkOnline(role string, now time.Time)
	// MarkOffline tắt nhịp tim ngay khi phiên kết thúc.
	MarkOffline(role string, now time.Time)
}

// MantleGranter is the semantic v3 extension. Keeping it separate preserves
// compatibility with deployments that only expose the legacy item channel;
// the mantle workflow then fails closed with CAPABILITY_MISSING.
type MantleGranter interface {
	RequestMantle(request grantqueue.MantleRequest, now time.Time) (requestID, payloadSHA256 string, err error)
	MantleReceipt(requestID string) (grantqueue.MantleReceipt, bool, error)
}

// SessionPresenceMarker upgrades the legacy role-only heartbeat with the
// immutable identity required by semantic server operations.
type SessionPresenceMarker interface {
	MarkOnlineSession(role string, roleID uint32, generation uint64, gsID int, now time.Time)
}

// followPhase là bước hiện tại của việc bám theo đội trưởng.
type followPhase int

const (
	phaseIdle           followPhase = iota // chưa làm gì đặc biệt
	phaseWaitItem                          // đã xin Càn Khôn Phù, chờ vào túi
	phaseUsedItem                          // đã dùng phù, chờ hộp thoại chọn đồng đội
	phaseDialogAnswered                    // đã chọn đồng đội, chờ server đổi map
)

// name trả về tên bước để in ra log.
func (p followPhase) name() string {
	switch p {
	case phaseWaitItem:
		return "wait_item"
	case phaseUsedItem:
		return "used_item"
	case phaseDialogAnswered:
		return "dialog_answered"
	}
	return "idle"
}

// Follower giữ bot đi theo đội trưởng.
//
// Có hai đường bám theo tách biệt hoàn toàn:
//
//   - Cùng SubWorld: di chuyển tới đội trưởng, ở xa bắt buộc cưỡi ngựa.
//   - Khác SubWorld: mới được dùng Càn Khôn Phù.
//
// Một lần nhìn thấy đội trưởng CÒN TƯƠI là bằng chứng cùng SubWorld mạnh hơn
// MapID trong gói tổ đội, vì MapID đó có thể cũ. Chữ "còn tươi" là bắt buộc —
// xem visibleTeamLeader. Invariant này được kiểm tra cả ở Tick lẫn recall để một
// thay đổi sau này không vô tình đốt phù khi đang cùng map.
type Follower struct {
	config    Config
	log       *botlog.Logger
	send      Sender
	world     *gsworld.World
	team      *TeamState
	inventory *gsitem.Inventory
	mover     *Mover
	granter   ItemGranter
	role      string
	// flowEvent (tùy chọn) do Bot cắm vào: mọi chuyển pha bám leader được
	// chuyển tiếp thành log flow mang bối cảnh PT. Xem party_flow_log.go.
	flowEvent func(name string, fields ...any)

	phase      followPhase
	phaseSince time.Time
	lastCheck  time.Time
	// teamRevision là trạng thái đội ở nhịp xem xét gần nhất. Khác đi nghĩa là
	// có tin mới đáng phản ứng ngay, bỏ qua nhịp chờ định kỳ.
	teamRevision uint64

	// lateral là độ lệch ngang riêng của bot này khi đứng sau đội trưởng. Không
	// có nó thì cả đội xếp chồng lên một điểm.
	lateral float64
	// Keep the last leader heading in-process. This preserves the useful part
	// of Auto Tanker without its client timer and team-chat transport.
	formationLeaderID    uint32
	formationHeadingX    float64
	formationHeadingY    float64
	formationHeadingSet  bool
	mountedCombatAllowed bool
	// [FIX_TK_FOLLOW_LEADER 2026-09-05] transportRestricted = "sự kiện này cấm
	// Càn Khôn Phù". Cập nhật mỗi nhịp từ pkTransportRestricted, đúng kiểu
	// mountedCombatAllowed ngay trên, vì Follower không thấy được Bot.
	//
	// Nó CHỈ đóng nhánh vượt map (recall/niệm phù). Nhánh cùng map vẫn chạy:
	// đó là hành vi vận hành yêu cầu trong Tống Kim và Bạch Hổ Đường.
	transportRestricted  bool
	sameMapRecallAllowed bool
	// leaderNear tạo hysteresis cho việc lên/xuống ngựa: sau khi đã tới gần, đội
	// trưởng phải ra khỏi một vòng rộng hơn mới khiến bot lên ngựa đuổi tiếp.
	leaderNear bool

	lastLeaderPos  mapdata.Point
	hasLeaderPos   bool
	lastLeaderSeen time.Time
	lastNotVisible time.Time
	// blindSince là lúc bot bắt đầu KHÔNG tra ra đội trưởng trong tầm nhìn. Cần
	// mốc riêng vì lastLeaderSeen chỉ có nghĩa khi đã từng nhìn thấy họ.
	blindSince time.Time
	// lastTeamRefresh giữ nhịp xin lại SELF_INFO khi map/tên đội trưởng đang
	// thiếu hoặc có vẻ cũ. Đây thay cho việc phải reconnect để server gửi lại.
	lastTeamRefresh      time.Time
	teamRefreshRequested bool
	teamRefreshReason    string

	dialogLeader         string
	dialogSelectPacket   []byte
	dialogSelectOption   int
	dialogSelectDeadline time.Time
	dialogSelectThrottle time.Time
	lastTeleport         time.Time
	lastRepath           time.Time

	// jumpsAtUse là số lần bot bị server dời chỗ, đọc ngay trước khi dùng phù.
	// Con số này nhích lên là bằng chứng cú dịch chuyển đã tới nơi trong trường
	// hợp CÙNG MAP, nơi không có gói đổi map nào để trông vào.
	jumpsAtUse uint64

	lastGrant      time.Time
	grantRequestID string

	// combatActive là trạng thái đội đang chiến đấu do Observe cập nhật mỗi
	// nhịp (spec 09 §3.7): khi đội trưởng đang đánh nhau, vòng bám nới ra bằng
	// tầm đánh an toàn để bot dừng ở rìa vòng chiến thay vì ép sát chồng lên
	// đội trưởng.
	combatActive  bool
	combatRadius  uint32
	lastObserveAt time.Time

	// Bộ đếm phục vụ log định kỳ.
	teleports    int
	teleportFail int
	// [FIX_TALISMAN_GIVEUP 2026-09-04] teleportGaveUp là chốt một-chiều cho MỘT
	// chuỗi hỏng: dedup dòng TELEPORT_GIVEUP để 300 bot kẹt không sinh một dòng
	// mỗi nhịp. Xoá cùng lúc với teleportFail khi có bằng chứng đã đi được.
	teleportGaveUp bool
	repaths        int
	recalls        int
}

// NewFollower tạo bộ bám theo đội trưởng.
func NewFollower(config Config, log *botlog.Logger, send Sender, world *gsworld.World,
	team *TeamState, inventory *gsitem.Inventory, mover *Mover, granter ItemGranter,
	role string, random *rand.Rand) *Follower {

	return &Follower{
		config:    config,
		log:       log,
		send:      send,
		world:     world,
		team:      team,
		inventory: inventory,
		mover:     mover,
		granter:   granter,
		role:      role,
		lateral:   formationLateral(config, random),
	}
}

// formationLateral chia chỗ đứng ngang cho bot này trong hàng sau đội trưởng.
//
// Chia theo VỊ TRÍ TRONG TỔ ĐỘI chứ không bốc ngẫu nhiên: tổ đội có đúng 6 chỗ
// và mỗi bot giữ một chỗ cố định, nên sáu con giãn đều và không bao giờ đụng
// nhau. Bốc ngẫu nhiên thì hai con cùng đội hoàn toàn có thể ra hai số gần bằng
// nhau, và vì chúng còn dùng chung FollowDistance nữa nên kết quả là chồng khít.
//
// Không có cột "Nhóm" trong bảng tài khoản thì lùi về ngẫu nhiên — vẫn hơn là
// mọi con cùng lệch 0.
func formationLateral(config Config, random *rand.Rand) float64 {
	if config.TeamPosition < 1 || config.TeamPosition > formationTeamSize {
		return (random.Float64()*2 - 1) * config.FollowSpacing
	}
	// Vị trí 1..6 trải đều lên đoạn [-FollowSpacing, +FollowSpacing].
	return formationLateralForSlot(config.TeamPosition, config.FollowSpacing)
}

// phase6FollowerCombatActive báo cho Follower biết đội đang giao tranh: đội
// trưởng vừa thi triển chiêu (gói 93/133 trong thời hạn TTL) hoặc rotation
// đang giữ một mục tiêu. Bán kính nới vòng bám bằng tầm đánh an toàn.
func (b *Bot) phase6FollowerCombatActive(now time.Time) bool {
	if b == nil {
		return false
	}
	if !b.phase6LeaderHitAt.IsZero() && now.Sub(b.phase6LeaderHitAt) <= phase6LeaderTargetTTL {
		if b.world != nil {
			generation := b.world.CombatGeneration()
			if target, known := b.world.Entity(b.phase6LeaderHitNpcID); known && generation != 0 &&
				target.Generation == generation && !target.Dead && !target.Reviving {
				return true
			}
		}
		b.phase6LeaderHitNpcID = 0
		b.phase6LeaderHitAt = time.Time{}
	}
	if b.phase6RotationHoldNpcID == 0 || b.world == nil {
		return false
	}
	generation := b.world.CombatGeneration()
	target, known := b.world.Entity(b.phase6RotationHoldNpcID)
	if !known || generation == 0 || target.Generation != generation || target.Dead || target.Reviving ||
		target.HasVitals && target.CurrentLife == 0 {
		b.invalidatePhase6SurvivalCombat(now)
		return false
	}
	return true
}

// Observe cập nhật ngữ cảnh chiến đấu cho quyết định bám theo (spec 09
// §3.7). combatActive true nghĩa là đội đang giao tranh: follower nới vòng
// bám ra combatRadius thay vì ép bot chồng lên đội trưởng đang đứng đánh.
// combatRadius nhỏ hơn khoảng cách đội hình mặc định thì không có tác dụng.
func (f *Follower) Observe(now time.Time, combatActive bool, combatRadius uint32) {
	if f == nil {
		return
	}
	changed := f.combatActive != combatActive || f.combatRadius != combatRadius
	if changed {
		f.combatActive = combatActive
		f.combatRadius = combatRadius
	}
	f.lastObserveAt = now
	// Keep leader memory fresh even when Combat owns the movement lease and
	// the Follow task is not selected by the scheduler.
	if f.team != nil && f.world != nil && f.team.InTeam() && f.team.LeaderID() != 0 {
		if leader, visible := f.visibleLeader(now); visible {
			if leader.Moving() {
				f.observeFormationHeading(f.team.LeaderID(),
					float64(leader.DeltaX), float64(leader.DeltaY))
			}
			f.lastLeaderPos = mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
			f.hasLeaderPos = true
			f.lastLeaderSeen = now
			f.blindSince = time.Time{}
		} else {
			if f.hasLeaderPos && now.Sub(f.lastLeaderSeen) > f.config.LeaderMemory &&
				f.blindSince.IsZero() {
				f.blindSince = now
			}
			// Combat may own movement for a long interval, so the Follow task
			// cannot refresh a stale team MapID itself. Queue the same throttled
			// SELF_INFO refresh used by Tick once leader memory has expired.
			if !f.hasLeaderPos || now.Sub(f.lastLeaderSeen) > f.config.LeaderMemory {
				f.refreshTeamInfo(now, "leader_memory_expired")
			}
		}
	}
	if changed && combatActive {
		f.log.Debug("FOLLOW_COMBAT_OBSERVED", "radius", combatRadius)
	}
}

// SetMountedCombatAllowed is updated from the authoritative character route.
// Outside combat, reaching a formation slot must not change mount state.
func (f *Follower) SetMountedCombatAllowed(allowed bool) {
	if f != nil {
		f.mountedCombatAllowed = allowed
	}
}

// [FIX_TK_FOLLOW_LEADER 2026-09-05] SetTransportRestricted đóng riêng nhánh
// vượt map của việc bám đội trưởng, để nhánh đi bộ cùng map vẫn chạy trong các
// sự kiện cấm Càn Khôn Phù (Tống Kim, Bạch Hổ Đường — CLAUDE.md §6.14).
func (f *Follower) SetTransportRestricted(restricted bool) {
	if f != nil {
		f.transportRestricted = restricted
	}
}

// Tick chạy một nhịp quyết định của việc bám theo đội trưởng.
//
// Trả về true khi Follower đang nắm quyền điều khiển di chuyển, để nơi gọi
// không bật chế độ đi lang thang đè lên.
// clearLeaderNear thoát khỏi trạng thái "đang đứng cạnh đội trưởng".
//
// Phải gỡ luôn ý định đứng dưới đất ở ĐÂY chứ không chỉ ở nhánh đuổi theo:
// nếu bot rời tổ đội, tự thành đội trưởng, hay vừa đổi map trong lúc đang
// giữ ý định đó, thì không còn ai gỡ nữa và bot sẽ không bao giờ lên ngựa lại.
func (f *Follower) clearLeaderNear(reason string) {
	f.leaderNear = false
	f.mover.ReleaseDismountHold(DismountOwnerFollow, reason)
}

func (f *Follower) Tick(now time.Time) bool {
	if !f.team.InTeam() {
		f.resetFormationHeading()
		f.clearLeaderNear("left_team")
		if f.phase != phaseIdle {
			f.setPhase(now, phaseIdle, "left_team")
		}
		return false
	}
	// Chính mình là đội trưởng thì không có ai để bám theo.
	//
	// Không có nhánh này, đội trưởng tự tra ra CHÍNH MÌNH trong World, thấy
	// khoảng cách bằng 0 nên tưởng đã tới nơi, rồi gọi Mover.Stop mỗi nhịp —
	// tức là tự khoá chân mình vĩnh viễn. Chuyện này chỉ lộ ra từ phase 3, khi
	// bot bắt đầu tự tạo tổ đội thay vì luôn được người khác mời.
	if self, known := f.world.Self(); known && self.PlayerID != 0 &&
		self.PlayerID == f.team.LeaderID() {
		f.clearLeaderNear("self_is_leader")
		if f.phase != phaseIdle {
			f.setPhase(now, phaseIdle, "self_is_leader")
		}
		return false
	}

	// Một cú dịch chuyển đang chạy dở thì phải xem xét mỗi nhịp: hộp thoại có
	// thể vừa tới, hoặc thời gian chờ vừa hết.
	teleporting := f.phase == phaseUsedItem || f.phase == phaseDialogAnswered
	// Đội vừa báo tin mới (đổi map, đổi đội trưởng) thì bỏ qua nhịp chờ: đây
	// đúng là lúc mỗi giây chậm trễ đều cộng thẳng vào thời gian đuổi kịp.
	fresh := f.team.Revision() != f.teamRevision
	if !fresh && !teleporting && now.Sub(f.lastCheck) < f.config.FollowRecheck {
		return true // vẫn giữ quyền, chỉ là chưa tới nhịp xem xét
	}
	f.teamRevision = f.team.Revision()
	f.lastCheck = now

	leaderMapID, leaderName, known := f.team.LeaderMapID()
	_, leaderVisible := f.visibleLeader(now)
	if leaderVisible {
		// Còn nhận được toạ độ TƯƠI của đội trưởng thì hai bên chắc chắn cùng
		// SubWorld, nên MapID trong gói team đang cũ: huỷ ý định dùng phù và
		// chạy bộ. Xem visibleTeamLeader về việc vì sao phải là toạ độ tươi.
		if f.phase != phaseIdle {
			f.setPhase(now, phaseIdle, "leader_visible_same_map")
			f.dialogLeader = ""
		}
		f.followSameMap(now, leaderName, false)
		return true
	}

	if f.advanceTeleport(now) {
		return true // đang giữa chừng một cú dịch chuyển, không làm gì khác
	}
	if !known {
		f.refreshTeamInfo(now, "leader_unknown")
		return true
	}

	selfMapID := uint32(f.world.MapIndex())
	// leaderMapID = 0 nghĩa là server chưa báo map của đội trưởng. Không suy
	// diễn: chỉ bám nếu nhìn thấy họ, và tuyệt đối không tiêu phù.
	if selfMapID == 0 || leaderMapID == 0 {
		if f.refreshTeamInfo(now, "leader_map_unknown") {
			return true
		}
		f.followSameMap(now, leaderName, true)
		return true
	}
	if leaderMapID != selfMapID || f.sameMapRecallDue(now) {
		// [FIX_TK_FOLLOW_LEADER 2026-09-05] Sự kiện cấm phù thì buông hẳn quyền
		// điều khiển, đừng niệm và cũng đừng giữ làn. Đội trưởng ở map khác
		// giữa Tống Kim nghĩa là nó vừa chết hoặc vừa ra khỏi trận; lối về đúng
		// là đường của chính bộ điều khiển sự kiện, không phải Càn Khôn Phù.
		if f.transportRestricted {
			if f.phase != phaseIdle {
				f.setPhase(now, phaseIdle, "pk_event_transport_restricted")
			}
			return false
		}
		if strings.TrimSpace(leaderName) == "" {
			// Không có tên thì không thể chọn đúng dòng trong hộp thoại của phù.
			f.refreshTeamInfo(now, "leader_name_unknown")
			return true
		}
		reason := "khác map"
		if leaderMapID == selfMapID {
			reason = "mất dấu cùng map"
		}
		f.recall(now, leaderName, reason,
			"leader_map", leaderMapID, "self_map", selfMapID)
		return true
	}

	f.followSameMap(now, leaderName, false)
	return true
}

// NextDecisionAt nói lại ĐÚNG điều kiện thoát sớm của Tick, để bộ lập lịch
// đừng đánh thức task bám đội trưởng sớm hơn nhịp mà Tick thật sự làm việc.
//
// Không có nó, reconcile trả READY mỗi nhịp, step gọi Tick, Tick thấy chưa tới
// nhịp xem xét nên trả về ngay, task rơi xuống COOLDOWN rồi lại READY. Đo trên
// log 24/08/2026: FOLLOW_LEADER chiếm 48.238/66.134 TASK_STATE_CHANGE trong hai
// phút — nhiều hơn mọi task khác cộng lại — trong khi bot chỉ đang đứng yên
// đúng chỗ của mình cạnh đội trưởng.
func (f *Follower) NextDecisionAt(now time.Time) (time.Time, bool) {
	if f == nil || f.team == nil || f.config.FollowRecheck <= 0 {
		return time.Time{}, true
	}
	// Dịch chuyển đang dở thì Tick phải chạy mỗi nhịp: hộp thoại có thể vừa tới.
	if f.phase == phaseUsedItem || f.phase == phaseDialogAnswered {
		return time.Time{}, true
	}
	if f.lastCheck.IsZero() || f.team.Revision() != f.teamRevision {
		return time.Time{}, true
	}
	due := f.lastCheck.Add(f.config.FollowRecheck)
	if !now.Before(due) {
		return time.Time{}, true
	}
	return due, false
}

func (f *Follower) followDecisionDue(now time.Time) bool {
	if f == nil || f.team == nil {
		return false
	}
	return f.team.Revision() != f.teamRevision || f.lastCheck.IsZero() ||
		now.Sub(f.lastCheck) >= f.config.FollowRecheck
}

// visibleTeamLeader trả lời đúng một câu: đội trưởng có đang ở CÙNG SubWorld
// với bot ngay lúc này không.
//
// Vì sao không hỏi thẳng World.EntityByPlayerID: cờ Visible của một thực thể
// người chơi chỉ TẮT khi gói s2c_npcremove tới, mà gói đó KHÔNG tới cho mọi
// đồng đội. Hai đường tin của server hoàn toàn khác nhau:
//
//   - Vị trí đồng đội đi bằng KNpc::NormalSync, gửi THẲNG theo net connection
//     cho từng thành viên tổ đội, không giới hạn khoảng cách, nhưng CHỈ cho
//     thành viên có `m_SubWorldIndex` trùng người phát (knpc.cpp).
//   - s2c_npcremove lúc đổi SubWorld đi bằng KNpc::SendDataToNearRegion từ chỗ
//     VỪA RỜI, và KRegion::BroadCast lọc theo khoảng cách MAX_SYNC_RANGE
//     (kregion.cpp) — tức nó là gói CÓ ĐIỀU KIỆN theo từng người nhận.
//
// Nên khi đội trưởng đổi map, dòng vị trí tắt cho tất cả, còn dấu hiệu xoá thì
// chỉ tới một số người. Ai không nhận được thì giữ lại thực thể đội trưởng với
// cờ Visible bật và toạ độ CỦA MAP CŨ, đóng băng vĩnh viễn.
//
// Đó là lý do lỗi này chỉ LỌT vài người chứ không hỏng cả đội. Đo trên log
// 31/08/2026, PT TâyĐộc đổi sang map 108 lúc 14:19:36,362:
//
//   - DươngKhang nhận được npcremove: FOLLOW_RECALL reason="khác map" lúc
//     14:19:36,366 — bốn mili giây sau gói tổ đội — rồi TELEPORT_ARRIVED
//     map_id=108 sau 212 ms.
//   - HoắcĐô vào đội lúc 14:19:38, tức SAU khi đội trưởng đã đi, nên chưa từng
//     học npc id của họ: cũng đi thẳng nhánh "khác map", tới nơi lúc 14:19:44.
//   - CôngTônChỉ, LýMạcSầu, ThiênNhận giữ lại thực thể ma: teleports=0
//     recalls=0, KHÔNG một dòng FOLLOW_LEADER_NOT_VISIBLE nào, FOLLOW_MOVE lặp
//     đúng leader_x=53456 leader_y=102864 (toạ độ trong Long Môn Trấn, không
//     phải mốc bãi 62752/102912 trên map 108) với gap không đổi suốt 33 phút.
//
// Vì thế bằng chứng "cùng SubWorld" phải qua hai cửa, và cửa thứ nhất mới là
// cửa quyết định:
//
//  1. Gói tổ đội là NGUỒN CÓ THẨM QUYỀN về map. Nếu nó báo đội trưởng đổi map
//     SAU lần cuối ta thấy họ, thì lần thấy đó là ảnh của map cũ — bỏ.
//  2. Toạ độ phải còn trong Config.LeaderMemory. Đây là đáy cho trường hợp gói
//     tổ đội cũng im: cùng con số mà phase6 nâng LeaderPositionMaxAge lên, nên
//     cổng bám theo và bộ chọn mục tiêu không thể kết luận ngược nhau.
//
// Kết luận SAI theo hướng "không thấy" không đốt phù oan: nhánh dùng Càn Khôn
// Phù vẫn phải qua so sánh MapID của chính gói tổ đội đó (leaderMapID !=
// selfMapID), và cùng map thì mọi nhánh đều rơi về followSameMap.
func visibleTeamLeader(world *gsworld.World, team *TeamState, memory time.Duration,
	now time.Time) (gsworld.Entity, bool) {

	if world == nil || team == nil {
		return gsworld.Entity{}, false
	}
	leaderID := team.LeaderID()
	if leaderID == 0 {
		return gsworld.Entity{}, false
	}
	leader, visible := world.EntityByPlayerID(leaderID)
	if !visible || leader.ID == 0 {
		return gsworld.Entity{}, false
	}
	if changedAt := team.LeaderMapChangedAt(); !changedAt.IsZero() &&
		leader.PositionObservedAt.Before(changedAt) {
		return gsworld.Entity{}, false
	}
	if memory <= 0 {
		// Cấu hình đã tắt hạn nhớ đội trưởng: chỉ còn cửa thẩm quyền ở trên.
		return leader, true
	}
	if leader.PositionObservedAt.IsZero() || now.Sub(leader.PositionObservedAt) > memory {
		return gsworld.Entity{}, false
	}
	return leader, true
}

// visibleLeader là visibleTeamLeader cho đội trưởng của tổ đội hiện tại.
func (f *Follower) visibleLeader(now time.Time) (gsworld.Entity, bool) {
	if f == nil {
		return gsworld.Entity{}, false
	}
	return visibleTeamLeader(f.world, f.team, f.config.LeaderMemory, now)
}

// followSameMap giữ bot ở phía sau đội trưởng trong cùng một map.
//
// Ở đây có một chuyện về giao thức phải nắm cho đúng, nếu không sẽ tưởng bot
// hỏng: server gửi s2c_syncnpcmin của MỌI thành viên tổ đội cùng SubWorld cho
// nhau, KHÔNG phụ thuộc khoảng cách (KNpc::SyncMin). Nghĩa là toạ độ đội trưởng
// vẫn chảy về đều đặn ngay cả khi họ ở đầu kia bản đồ. Thứ duy nhất mất đi khi
// họ ra khỏi region là gói s2c_syncnpc — gói mang PlayerID — nên gsworld phải
// giữ liên kết PlayerID <-> npc id qua cả s2c_npcremove thì chỗ này mới thấy họ.
func (f *Follower) followSameMap(now time.Time, leaderName string, mapUnknown bool) {
	self, ok := f.world.Self()
	if !ok {
		return
	}
	selfPoint := mapdata.Point{X: self.Position.X, Y: self.Position.Y}

	leader, seen := f.visibleLeader(now)
	var leaderPoint mapdata.Point
	var leaderMoving bool
	var leaderDelta mapdata.Point
	switch {
	case seen:
		leaderPoint = mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
		leaderDelta = mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)}
		leaderMoving = leader.Moving()
		f.lastLeaderPos = leaderPoint
		f.hasLeaderPos = true
		f.lastLeaderSeen = now
		f.blindSince = time.Time{}
	case f.hasLeaderPos && now.Sub(f.lastLeaderSeen) <= f.config.LeaderMemory:
		// Vừa mất dấu: đi tới chỗ biết lần cuối, thường là đủ để luồng đồng bộ
		// nối lại.
		leaderPoint = f.lastLeaderPos
	default:
		// Chưa tra ra đội trưởng. Trước khi kết luận là mất dấu, phải cho luồng
		// đồng bộ một khoảng thời gian: liên kết PlayerID <-> npc id CHỈ tới theo
		// gói s2c_syncnpc của region, và nó bị xoá sạch mỗi lần đổi map.
		//
		// Không có khoảng chờ này thì mỗi lần vừa dịch chuyển xong bot lại kết
		// luận ngay "mất dấu" và gọi phù tiếp — trong khi nó đang đứng cạnh đội
		// trưởng, chỉ là chưa học lại được npc id của họ.
		if f.blindSince.IsZero() {
			f.blindSince = now
		}
		if now.Sub(f.lastNotVisible) >= 10*time.Second {
			f.lastNotVisible = now
			f.log.Event("FOLLOW_LEADER_NOT_VISIBLE",
				"leader", leaderName,
				"map_unknown", mapUnknown,
				"known_npc_id", f.world.KnowsPlayer(f.team.LeaderID()),
				"map_id", f.world.MapTemplateID())
		}
		// Cùng map hoặc map chưa rõ thì tuyệt đối không dùng phù. Xin SELF_INFO
		// mới để phát hiện nhanh trường hợp đội trưởng thực ra đã đổi map.
		f.refreshTeamInfo(now, "leader_not_visible")
		return
	}
	if !seen {
		// A remembered coordinate lets us keep moving, but the team snapshot may
		// be stale if the captain just changed map. Refresh in parallel so recall
		// can start as soon as the server reports the new SubWorld.
		if f.refreshTeamInfo(now, "leader_position_remembered") {
			return
		}
	}

	gap := mapdata.Distance(selfPoint, leaderPoint)
	formationDistance := f.config.FollowDistance
	if f.combatActive && f.combatRadius > uint32(formationDistance) {
		// Nới ra để không chồng lên đội trưởng đang đánh, nhưng KHÔNG nới tới
		// tầm chiêu. Xem formationCombatStandoff.
		formationDistance = min(float64(f.combatRadius), formationCombatStandoff)
	}
	target := f.formationPointAtDistance(selfPoint, leaderPoint, leaderDelta,
		mapdata.Point{}, leaderMoving, formationDistance, 0)
	// ArriveRadius vừa là sai số vị trí thực tế, vừa tạo một vành đủ rộng để đội
	// trưởng nhích vài bước không làm bot lên/xuống ngựa liên tục. Khoảng cách
	// phải đo tới SLOT đã phân công, không đo tới đội trưởng; nếu không tanker có
	// thể dừng ngay phía sau chỉ vì đã lọt vào bán kính chung.
	nearSlack := max(16.0, min(f.config.ArriveRadius, float64(mapdata.CellSize)))
	resumeRadius := nearSlack * 2
	// Measure and repath against the point Mover can really reach. A formation
	// slot inside an obstacle may be repaired onto the follower's current cell;
	// comparing against the raw slot would then emit FOLLOW_MOVE forever while
	// Mover correctly produces no route.
	//
	// Việc nắn phải bị chặn trong đúng một vành quanh slot. Bán kính nắn mặc
	// định là 24 ô (768 MPS) trong khi slot chỉ cách đội trưởng 90–183 MPS, nên
	// vòng xoáy repair() được phép nhảy xa gấp bốn lần khoảng cách đội hình và
	// rơi vào bất cứ ô trống nào gặp trước — thường là chính ô bot đang đứng.
	// Khi đó slot_gap ≈ 0 và bot kết luận "đã vào đội hình" trong lúc đội trưởng
	// còn cách hàng trăm MPS: 8.535/8.723 lần FOLLOW_IN_RANGE trong log
	// 27/08/2026 (97,8%, trên 28 nhân vật) là ca này. Nắn quá vành thì coi như
	// KHÔNG nắn được và bám thẳng theo đội trưởng; slot sẽ tính lại đúng khi bot
	// tiến gần.
	slotRepairRadius := max(nearSlack, formationDistance/2)
	slotReachable := true
	if fixed, ok := f.mover.normalizedNearbyDestination(
		f.world.MapTemplateID(), target, slotRepairRadius); ok {
		target = fixed
	} else {
		slotReachable = false
	}
	slotGap := mapdata.Distance(selfPoint, target)
	inNearRange := slotReachable &&
		(slotGap <= nearSlack || (f.leaderNear && slotGap <= resumeRadius))
	if inNearRange {
		f.leaderNear = true
		if f.mover.Busy() {
			f.mover.Stop(now, "leader_in_range")
		}
		// Chỉ giữ dưới đất khi route không thi triển được trên ngựa. Đi tới điểm
		// đứng trong thành không được đổi mount state.
		//
		// Bản cũ đòi thêm f.combatActive — tức PHẢI có người đang đánh. Vòng
		// phụ thuộc: ở bãi train thứ 2/3 chủ PT còn kẹt trên ngựa (không ai đánh
		// được), combatActive=false → follower không xuống ngựa → không ai cast
		// được → combatActive mãi=false. Route mà phase6CanFightMounted chặn
		// (HorseLimit) thì đứng tại chỗ đội hình cũng phải xuống: lý do duy nhất
		// để cưỡi ngựa là đi đường xa, và cái đó do GoToMounted (>=
		// moverMountDistanceFloor) quyết định, không phải chỗ đứng.
		if !f.mountedCombatAllowed {
			f.mover.HoldDismounted(DismountOwnerFollow, "leader_near")
			f.mover.Dismount(now, "leader_near")
		} else {
			f.mover.ReleaseDismountHold(DismountOwnerFollow, "formation_no_dismount")
		}
		f.log.Debug("FOLLOW_IN_RANGE",
			"leader", leaderName,
			"gap", int(gap),
			"slot_gap", int(slotGap),
			"near_radius", int(nearSlack),
			"resume_radius", int(resumeRadius))
		return
	}
	// Ra khỏi vành gần thì lại phải đuổi theo, nên ý định đứng dưới đất hết
	// hiệu lực ngay tại đây — không đợi tới lúc goTo chạy, vì chặng mới có thể
	// bị hoãn vì lease hoặc trần packet.
	f.clearLeaderNear("leader_far")
	// Không nắn được slot trong vành cho phép thì bám thẳng theo đội trưởng: bot
	// tiến gần trước đã, slot đội hình sẽ tính lại và với tới được khi khoảng
	// cách rút ngắn. KHÔNG đụng vào f.lastRepath ở đây — mốc đó thuộc về cổng
	// tính lại đường ngay bên dưới, đặt sớm ở đây thì cổng luôn thấy "vừa tính
	// lại xong" và follower không bao giờ đổi đích giữa chặng.
	if !slotReachable {
		target = f.mover.normalizedDestination(f.world.MapTemplateID(), leaderPoint)
		slotGap = mapdata.Distance(selfPoint, target)
	}
	if goal, hasGoal := f.mover.Goal(); f.mover.Busy() && hasGoal {
		// Ngưỡng tính lại đường nới rộng theo khoảng cách còn lại. Ở xa 4000 MPS
		// thì đội trưởng nhích 300 MPS chẳng đổi được hướng đi, tính lại chỉ tốn
		// A* và thêm một loạt lệnh chạy; tới gần rồi mới cần chính xác.
		threshold := max(f.config.FollowRepath, gap*0.25)
		if mapdata.Distance(goal, target) <= threshold {
			return // đích cũ vẫn còn tốt, cứ đi tiếp cho hết chặng
		}
		if now.Sub(f.lastRepath) < f.config.FollowRepathInterval {
			return // vừa tính lại xong, để bot đi được một đoạn đã
		}
		f.repaths++
		f.lastRepath = now
		f.mover.Stop(now, "leader_moved")
	}

	f.log.Event("FOLLOW_MOVE",
		"leader", leaderName,
		"gap", int(gap),
		"leader_x", leaderPoint.X, "leader_y", leaderPoint.Y,
		"target_x", target.X, "target_y", target.Y,
		"leader_moving", leaderMoving,
		"visible", seen)
	// Bắt buộc cưỡi ngựa chỉ dành cho cú đuổi THẬT SỰ xa.
	//
	// GoToMounted không cho xuất phát trước khi server xác nhận đã lên ngựa. Đó
	// là đúng khi đội trưởng ở đầu kia bãi. Nhưng nhánh này chạy cho MỌI khoảng
	// cách lớn hơn vành đứng — vành đó chỉ rộng max(16, min(ArriveRadius, 32))
	// MPS, tức đúng một ô. Nhích một ô cũng phải trả trọn một vòng bắt tay lên
	// ngựa, rồi lần thi triển kế tiếp lại cho xuống.
	//
	// Đo trên log 27/08/2026: 402 lệnh MOUNT_REQUEST ride=true reason=journey do
	// FOLLOW_LEADER phát ra, đối lại 443 lệnh xuống ngựa từ phía chiến đấu
	// (combat_cast_mounted 201, combat_cast_range 170, arrived 72). Nhân vật nặng
	// nhất nộp 198 lệnh ngựa trong 21 phút. Ngoài việc đốt trần gói, mỗi lần đổi
	// trạng thái ngựa còn kéo theo một mẫu máu vô nghĩa — xem
	// notePhase6MountRegime.
	//
	// moverMountDistanceFloor chính là ngưỡng mà Mover đã dùng để trả lời "lên
	// ngựa có đáng không". Dùng lại đúng con số đó thì hai bên không thể mâu
	// thuẫn: dưới ngưỡng, GoTo cho chạy bộ; trên ngưỡng, giữ nguyên hành vi cũ.
	if slotGap >= moverMountDistanceFloor {
		f.mover.GoToMounted(now, target, true)
		return
	}
	f.mover.GoTo(now, target, true)
}

// formationPoint tính điểm đứng phía sau đội trưởng.
//
// Hướng "phía sau" lấy theo vector di chuyển của đội trưởng khi họ đang đi; khi
// họ đứng yên thì lấy hướng từ họ về phía bot, để bot dừng lại ở phía mình đang
// tới thay vì chạy vòng qua người họ.
//
// Cộng thêm độ lệch ngang riêng của từng bot: cả đội nhắm đúng một điểm thì
// server phải xử lý một đống nhân vật chồng nhau, mà nhìn cũng lộ ngay.
func (f *Follower) formationPoint(self, leader, delta mapdata.Point, moving bool) mapdata.Point {
	return f.formationPointAtDistance(self, leader, delta, mapdata.Point{}, moving,
		f.config.FollowDistance, 0)
}

// formationPointAtDistance is the Go equivalent of the useful Auto Tanker
// primitive: retain a stable heading and project a deterministic member offset
// from the captain. intent is an optional event objective vector (boss/gate),
// used while the captain is standing still.
func (f *Follower) formationPointAtDistance(self, leader, delta, intent mapdata.Point,
	moving bool, distance float64, faction uint8) mapdata.Point {

	leaderID := f.team.LeaderID()
	if moving && (delta.X != 0 || delta.Y != 0) {
		f.observeFormationHeading(leaderID, float64(delta.X), float64(delta.Y))
	} else if intent.X != 0 || intent.Y != 0 {
		f.observeFormationHeading(leaderID, float64(intent.X), float64(intent.Y))
	}
	if !f.formationHeadingSet {
		f.observeFormationHeading(leaderID,
			float64(leader.X-self.X), float64(leader.Y-self.Y))
	}
	if faction == 0 {
		faction = f.config.OnboardFaction
		if current, known := f.world.Self(); known && current.HasFactionID && current.FactionID != 0 {
			faction = current.FactionID
		}
	}
	return partyFormationPointWithLateral(leader, f.formationHeadingX, f.formationHeadingY,
		distance, f.lateral, faction == formationTankerFaction)
}

func (f *Follower) observeFormationHeading(leaderID uint32, x, y float64) {
	if f == nil || leaderID == 0 || (x == 0 && y == 0) {
		return
	}
	if leaderID != f.formationLeaderID {
		f.resetFormationHeading()
		f.formationLeaderID = leaderID
	}
	f.formationHeadingX, f.formationHeadingY = normalizedFormationHeading(x, y)
	f.formationHeadingSet = true
}

func (f *Follower) resetFormationHeading() {
	if f == nil {
		return
	}
	f.formationLeaderID = 0
	f.formationHeadingX = 0
	f.formationHeadingY = 0
	f.formationHeadingSet = false
}

// advanceTeleport chạy phần giữa chừng của một cú dịch chuyển đang dở.
//
// Trả về true khi cú dịch chuyển còn đang chạy và phần còn lại của Follower
// phải đứng ngoài. Điều này quan trọng hơn vẻ ngoài của nó: script Càn Khôn Phù
// huỷ tiến trình niệm khi nhận sự kiện DI CHUYỂN hoặc DÙNG ĐỒ
// (Player.ProcessBreakEvent trong qiankunfu.lua). Bot mà tự đi một bước trong
// lúc chờ là tự huỷ cú dịch chuyển của chính mình rồi lại chờ hết thời gian.
func (f *Follower) advanceTeleport(now time.Time) bool {
	switch f.phase {
	case phaseWaitItem:
		if _, has := f.teleportItem(); has {
			f.log.Event("GRANT_ARRIVED", "request", f.grantRequestID)
			f.setPhase(now, phaseIdle, "item_arrived")
			return false
		}
		if now.Sub(f.phaseSince) > f.config.GrantWait {
			f.log.Event("GRANT_WAIT_TIMEOUT", "request", f.grantRequestID)
			f.setPhase(now, phaseIdle, "grant_timeout")
			return false
		}
		return true

	case phaseUsedItem:
		if f.flushTeleportDialogSelect(now) {
			return true
		}
		if now.Sub(f.phaseSince) > f.config.TeleportDialogTimeout {
			f.teleportFail++
			f.log.Event("TELEPORT_DIALOG_TIMEOUT",
				"leader", f.dialogLeader,
				"waited_ms", now.Sub(f.phaseSince).Milliseconds())
			f.setPhase(now, phaseIdle, "dialog_timeout")
			return false
		}
		return true

	case phaseDialogAnswered:
		if f.arrivedAfterTeleport(now) {
			return false
		}
		if now.Sub(f.phaseSince) > f.config.TeleportTimeout {
			f.teleportFail++
			f.log.Event("TELEPORT_TIMEOUT", append([]any{
				"leader", f.dialogLeader,
				"waited_ms", now.Sub(f.phaseSince).Milliseconds(),
				"hint", "server không dịch chuyển; nếu nhân vật đang ở trạng thái " +
					"chiến đấu thì script niệm 10 giây và bị huỷ nếu bot nhúc nhích",
			}, pkTraceFields(f.world)...)...)
			f.setPhase(now, phaseIdle, "teleport_timeout")
			return false
		}
		return true
	}
	return false
}

// arrivedAfterTeleport nhận biết cú dịch chuyển CÙNG MAP đã tới nơi.
//
// Khác map thì đã có OnMapChanged lo. Cùng map thì không có gói nào báo cả:
// KNpc::ChangeWorld thấy SubWorld không đổi nên chỉ gọi SetPos + SyncPos, tức
// là chỉ có mỗi s2c_npcpos. Đếm số lần bị dời chỗ là cách duy nhất biết được.
func (f *Follower) arrivedAfterTeleport(now time.Time) bool {
	if f.world.SelfJumps() == f.jumpsAtUse {
		return false
	}
	f.log.Event("TELEPORT_ARRIVED_SAME_MAP",
		"leader", f.dialogLeader,
		"map_id", f.world.MapTemplateID(),
		"waited_ms", now.Sub(f.phaseSince).Milliseconds())
	f.setPhase(now, phaseIdle, "self_moved")
	f.hasLeaderPos = false
	f.clearLeaderNear("teleport_arrived")
	// Khoảng chờ "mất dấu" phải đếm lại từ đây: npc id của đội trưởng chỉ học
	// được qua gói s2c_syncnpc của region, và bot vừa bị dời sang chỗ khác.
	f.blindSince = time.Time{}
	f.dialogLeader = ""
	// Tới nơi là bằng chứng chuỗi thao tác lành lặn; xoá lịch sử trượt để lần
	// sau không phải chịu thời gian chờ dài dành cho việc thử lại.
	f.teleportFail = 0
	f.teleportGaveUp = false
	if f.team.InTeam() {
		f.mover.EnsureMounted(now)
	}
	return true
}

// recall dùng Càn Khôn Phù để kéo bot tới cạnh đội trưởng.
//
// Trả về true khi đã bắt đầu một cú dịch chuyển (hoặc đang chờ vật phẩm cho nó),
// tức là nơi gọi không nên tự đi lại nữa.
func (f *Follower) recall(now time.Time, leaderName, reason string, fields ...any) bool {
	// Chặn cứng invariant ở ngay cổng dùng vật phẩm. Một lần nhìn thấy đội
	// trưởng CÒN TƯƠI là bằng chứng cùng SubWorld; MapID bằng 0 hoặc bằng map
	// hiện tại đều không đủ điều kiện tiêu phù.
	if _, visible := f.visibleLeader(now); visible {
		return false
	}
	leaderMapID, currentName, known := f.team.LeaderMapID()
	selfMapID := uint32(f.world.MapIndex())
	if !known || selfMapID == 0 || leaderMapID == 0 || leaderMapID == selfMapID {
		return false
	}
	if strings.TrimSpace(leaderName) == "" {
		leaderName = currentName
	}
	if strings.TrimSpace(leaderName) == "" {
		f.refreshTeamInfo(now, "leader_name_unknown")
		return false
	}
	if f.mover.Busy() {
		// Đường đi hiện tại sắp hết nghĩa, mà quan trọng hơn là mọi bước chân
		// đều huỷ tiến trình niệm phù của script.
		f.mover.Stop(now, "recall")
	}
	// [FIX_TALISMAN_GIVEUP 2026-09-04] ĐÁY CHO CHUỖI NIỆM PHÙ HỎNG.
	//
	// Bản trước chỉ có nhịp lùi, KHÔNG có trần: hỏng bao nhiêu lần cũng thử
	// tiếp, mà mỗi lần thử giữ nguyên ba quyền sở hữu (action/movement/item)
	// của USE_QIANKUN_TALISMAN. Đó là một vòng chờ kín không đáy —
	// CLAUDE.md §5.3 — và nó khoá chết nhân vật tại chỗ.
	//
	// Đo trên log 04/09/2026: 2.674 dòng TELEPORT_TIMEOUT, TẤT CẢ mang
	// task_id=USE_QIANKUN_TALISMAN; HưTrúc và VươngNgữYên mỗi người 29 lần
	// liên tiếp, regions_visited=1, và cả hai chưa từng rời map đăng nhập 182.
	// Trên toàn hạm đội 139/300 nhân vật chưa bao giờ đặt chân lên bãi luyện
	// (map 107-113) — trong khi 159/159 nhân vật CÓ ra đòn đều đã tới bãi.
	//
	// Bỏ cuộc là an toàn: đích đến vẫn tới được bằng đường đi bộ/xa phu, chỉ
	// lâu hơn. Còn giữ phù thì không tới được bằng đường nào cả.
	//
	// Trần đếm VIỆC (số lần hỏng liên tiếp), không đếm thời gian, nên nó không
	// tự mở lại giữa chừng (CLAUDE.md §5.6). Nó được xoá về 0 ở đúng hai chỗ
	// có bằng chứng chuỗi thao tác lành lặn: tới nơi cùng map
	// (arrivedAfterTeleport) và đổi map (OnMapChanged).
	if f.teleportFail >= followTeleportFailCap {
		if !f.teleportGaveUp {
			f.teleportGaveUp = true
			f.log.Event("TELEPORT_GIVEUP",
				"leader", leaderName, "reason", reason,
				"failures", f.teleportFail,
				"map_id", f.world.MapTemplateID(),
				"hint", "nha ba quyen so huu, di bang duong bo/xa phu",
				"outbound", false)
		}
		return false
	}
	cooldown := f.config.TeleportCooldown
	if f.teleportFail > 0 && f.phase == phaseIdle {
		cooldown = max(cooldown, f.config.TeleportRetryCooldown)
	}
	if !f.lastTeleport.IsZero() && now.Sub(f.lastTeleport) < cooldown {
		f.log.Debug("TELEPORT_COOLDOWN",
			"reason", reason,
			"seconds_left", int((cooldown - now.Sub(f.lastTeleport)).Seconds()))
		return false
	}

	item, has := f.teleportItem()
	if !has {
		return f.requestTeleportItem(now, true)
	}
	if !f.useTeleport(now, item, leaderName) {
		return false
	}
	f.recalls++
	f.log.Event("FOLLOW_RECALL", append([]any{
		"leader", leaderName,
		"reason", reason,
		"self_map", f.world.MapIndex(),
		"self_map_template", f.world.MapTemplateID(),
	}, fields...)...)
	return true
}

// [FIX_TALISMAN_GIVEUP 2026-09-04] followTeleportFailCap là số lần niệm phù
// hỏng LIÊN TIẾP trước khi bỏ đường phù cho chuyến này.
//
// 3 lần: đủ để vượt qua một cú trượt lẻ do gói tổ đội tới trễ, và đủ ngắn để
// không đốt hơn ~50 giây (mỗi lần chờ TeleportTimeout rồi còn TeleportRetryCooldown)
// trước khi chuyển sang đường đi bộ. Log 04/09/2026 cho thấy để mở là 29 lần
// một người mà vẫn không thoát.
const followTeleportFailCap = 3

// teleportItem tìm Càn Khôn Phù trong túi, không phân biệt loại 10 hay 100 lần.
func (f *Follower) teleportItem() (gsitem.Item, bool) {
	return f.inventory.Find(gsitem.QianKunFu10, gsitem.QianKunFu100)
}

// useTeleport dùng Càn Khôn Phù. Script phía server sẽ mở hộp thoại chọn đồng
// đội, nên bước này chưa xong việc: còn phải trả lời hộp thoại đó.
func (f *Follower) useTeleport(now time.Time, item gsitem.Item, leaderName string) bool {
	// Chốt số lần bị dời chỗ TRƯỚC khi gửi gói: đây là mốc so sánh để biết cú
	// dịch chuyển trong cùng map đã tới nơi.
	jumpsAtUse := f.world.SelfJumps()
	if err := f.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		if SendThrottled(err) {
			return false
		}
		f.log.Error("TELEPORT_SEND_FAIL", "error", err)
		return false
	}
	f.jumpsAtUse = jumpsAtUse
	f.teleports++
	f.lastTeleport = now
	f.dialogLeader = leaderName
	f.setPhase(now, phaseUsedItem, "item_used")
	// [FIX_PK_TRACE 2026-09-04] Ghi kèm trạng thái PK lúc NIỆM PHÙ.
	//
	// qiankunfu.lua:80-83 rẽ nhánh theo đúng cờ này: nFightState == 0 thì đi
	// TỨC THÌ, còn khác 0 thì niệm 10 giây (:11 nTime=10) và bị huỷ bởi
	// emEVENT_MOVE/emEVENT_ATTACKED (:65-79). Không ghi cờ ở đây thì không thể
	// phân biệt "phù hỏng" với "đang trong trạng thái chiến đấu nên phải niệm".
	f.log.Event("TELEPORT_ITEM_USED", append([]any{
		"leader", leaderName,
		"item_id", item.ID, "room", item.Room, "x", item.X, "y", item.Y,
		"particular", item.Template.Particular,
	}, pkTraceFields(f.world)...)...)
	return true
}

// HandleDialog trả lời hộp thoại chọn đồng đội mà Càn Khôn Phù mở ra.
//
// Trả về true khi đã xử lý hộp thoại này. Chỉ chọn khi ĐANG chờ đúng hộp thoại
// đó: chọn bừa vào một hộp thoại khác của script còn tệ hơn là không chọn.
func (f *Follower) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if f.phase != phaseUsedItem || f.dialogLeader == "" {
		return false
	}
	if now.Sub(f.phaseSince) > f.config.TeleportDialogTimeout {
		return false
	}
	if script.UIID != gsitem.UISelectDialog || script.Param2 != 1 {
		return false
	}
	for index, option := range script.Options {
		if !strings.EqualFold(dialogMemberName(option), strings.TrimSpace(f.dialogLeader)) {
			continue
		}
		f.dialogSelectPacket = gsitem.BuildSelectUI(int32(index), 0, 0, 0)
		f.dialogSelectOption = index
		f.dialogSelectDeadline = f.phaseSince.Add(f.config.TeleportDialogTimeout)
		f.flushTeleportDialogSelect(now)
		return true
	}
	f.log.Event("TELEPORT_TARGET_NOT_FOUND",
		"leader", f.dialogLeader,
		"options", len(script.Options),
		"text", strings.Join(script.Options, "|"))
	return true
}

func (f *Follower) flushTeleportDialogSelect(now time.Time) bool {
	if len(f.dialogSelectPacket) == 0 {
		return false
	}
	if !f.dialogSelectThrottle.IsZero() {
		f.dialogSelectThrottle = time.Time{}
	}
	if !f.dialogSelectDeadline.IsZero() && !now.Before(f.dialogSelectDeadline) {
		f.clearTeleportDialogSelect()
		return false
	}
	if err := f.send.Send(f.dialogSelectPacket); err != nil {
		if SendThrottled(err) {
			f.dialogSelectThrottle = now
			return true
		}
		f.log.Error("TELEPORT_TARGET_SELECT_FAIL", "leader", f.dialogLeader, "error", err)
		f.clearTeleportDialogSelect()
		return false
	}
	option := f.dialogSelectOption
	f.clearTeleportDialogSelect()
	f.log.Event("TELEPORT_TARGET_SELECTED", "leader", f.dialogLeader, "option", option)
	f.setPhase(now, phaseDialogAnswered, "dialog_answered")
	return true
}

func (f *Follower) clearTeleportDialogSelect() {
	f.dialogSelectPacket = nil
	f.dialogSelectOption = 0
	f.dialogSelectDeadline = time.Time{}
	f.dialogSelectThrottle = time.Time{}
}

func dialogMemberName(option string) string {
	name := strings.TrimSpace(option)
	if open := strings.LastIndexByte(name, '['); open > 0 && strings.HasSuffix(name, "]") {
		return strings.TrimSpace(name[:open])
	}
	return name
}

// OnMapChanged xử lý thời điểm bot vừa sang map khác.
//
// Mọi thứ nhớ về map cũ bị xoá và nhịp xem xét kế tiếp chạy ngay. Việc lên ngựa
// được scheduler thực hiện ở bước tiếp theo khi task đã có MovementLease.
func (f *Follower) OnMapChanged(now time.Time) {
	arriving := f.phase == phaseUsedItem || f.phase == phaseDialogAnswered
	if arriving {
		// [FIX_PK_TRACE 2026-09-04] Cờ PK NGAY SAU khi tới nơi: đây là mẫu đối
		// chứng của mẫu chụp lúc niệm phù ở useTeleport. Hai mẫu cạnh nhau trả
		// lời được câu "chuyến dịch chuyển có làm đổi cờ chiến đấu không".
		f.log.Event("TELEPORT_ARRIVED", append([]any{
			"leader", f.dialogLeader,
			"sub_world", f.world.MapIndex(),
			"waited_ms", now.Sub(f.phaseSince).Milliseconds(),
		}, pkTraceFields(f.world)...)...)
		// Tới nơi là bằng chứng chuỗi thao tác lành lặn; xoá lịch sử trượt để
		// lần sau không phải chịu thời gian chờ dài dành cho việc thử lại.
		f.teleportFail = 0
		f.teleportGaveUp = false
	}
	f.setPhase(now, phaseIdle, "map_changed")
	f.hasLeaderPos = false
	f.resetFormationHeading()
	f.clearLeaderNear("map_changed")
	f.blindSince = time.Time{}
	f.lastCheck = time.Time{}
	f.dialogLeader = ""
	f.jumpsAtUse = f.world.SelfJumps()
}

// refreshTeamInfo asks the server for a fresh SELF_INFO snapshot. Team MapID is
// maintained through GameCenter and can arrive late; refreshing this small
// packet is enough to recover without disconnecting and reconnecting.
func (f *Follower) refreshTeamInfo(now time.Time, reason string) bool {
	const cooldown = 5 * time.Second
	if !f.lastTeamRefresh.IsZero() && now.Sub(f.lastTeamRefresh) < cooldown {
		return false
	}
	if f.world.SelfID() == 0 {
		return false
	}
	f.lastTeamRefresh = now
	f.teamRefreshRequested = true
	f.teamRefreshReason = reason
	f.log.Debug("TEAM_REFRESH_QUEUED", "reason", reason, "self_npc_id", f.world.SelfID())
	return true
}

func (f *Follower) teamRefreshPending() bool {
	return f != nil && f.teamRefreshRequested
}

func (f *Follower) clearTeamRefresh() {
	if f == nil {
		return
	}
	f.teamRefreshRequested = false
	f.teamRefreshReason = ""
}

// prefetchTeleportItem xin sẵn Càn Khôn Phù khi túi đã hết mà bot vẫn đang yên
// ổn bám theo đội trưởng.
//
// Chờ vật phẩm mất hàng chục giây (script Lua phía server đọc file theo chu kỳ).
// Để việc chờ đó xảy ra đúng lúc đội trưởng vừa sang map khác là tự đẩy toàn bộ
// thời gian chờ vào đường găng. Xin trước thì lúc cần đã có sẵn trong túi.
//
// Không đổi bước: đây là việc nền, bot vẫn chạy bộ bám theo bình thường.
func (f *Follower) canPrefetchTeleportItem(now time.Time) bool {
	if f == nil || f.phase != phaseIdle || f.granter == nil {
		return false
	}
	if _, has := f.teleportItem(); has {
		return false
	}
	return f.lastGrant.IsZero() || now.Sub(f.lastGrant) >= f.config.GrantCooldown
}

func (f *Follower) backgroundGrantPending(now time.Time) bool {
	if f == nil || f.phase != phaseIdle || f.grantRequestID == "" || f.lastGrant.IsZero() {
		return false
	}
	if _, has := f.teleportItem(); has {
		return false
	}
	return now.Sub(f.lastGrant) <= f.config.GrantWait
}

func (f *Follower) grantWaitExpired(now time.Time) bool {
	return f != nil && f.phase == phaseWaitItem && !f.phaseSince.IsZero() &&
		now.Sub(f.phaseSince) > f.config.GrantWait
}

func (f *Follower) prefetchTeleportItem(now time.Time) bool {
	if !f.canPrefetchTeleportItem(now) {
		return false
	}
	previousRequest := f.grantRequestID
	previousGrant := f.lastGrant
	f.requestTeleportItem(now, false)
	return f.grantRequestID != previousRequest || f.lastGrant.After(previousGrant)
}

// requestTeleportItem xin GameServer cấp Càn Khôn Phù khi túi đã hết.
//
// Yêu cầu được ghi ra file trong bot-control; script Lua phía server đọc rồi
// gọi AddItem. Không có gói tin nào từ client tham gia, nên đây là kênh MỘT
// CHIỀU mà người chơi thật không thể kích hoạt.
//
// Xác nhận không lấy từ file mà lấy từ chính gói đồng bộ túi đồ của game: khi
// phù xuất hiện trong túi là xong.
//
// blocking = true nghĩa là bot đang cần phù NGAY để đuổi theo, nên chuyển sang
// bước chờ vật phẩm. false là xin sẵn cho lần sau, bot cứ làm việc khác.
// Trả về true khi đã chuyển sang bước chờ.
func (f *Follower) requestTeleportItem(now time.Time, blocking bool) bool {
	if f.granter == nil {
		if blocking {
			f.log.Event("GRANT_SKIP", "reason", "disabled_or_no_channel")
		}
		return false
	}
	if !f.lastGrant.IsZero() && now.Sub(f.lastGrant) < f.config.GrantCooldown {
		if blocking {
			// A background prefetch is already in flight. Promote it to the blocking
			// wait state instead of waiting for the grant cooldown to expire.
			f.setPhase(now, phaseWaitItem, "grant_already_pending")
			return true
		}
		f.log.Debug("GRANT_COOLDOWN", "seconds_left", int((f.config.GrantCooldown - now.Sub(f.lastGrant)).Seconds()))
		return false
	}

	// Xin đúng loại Càn Khôn Phù 10 lần mà bot vẫn tìm trong túi, lấy thẳng từ
	// bảng phân loại của gsitem để hai chỗ không thể lệch nhau.
	template := grantqueue.Template{
		Genre:      int(gsitem.QianKunFu10.Genre),
		Detail:     int(gsitem.QianKunFu10.Detail),
		Particular: int(gsitem.QianKunFu10.Particular),
		Level:      int(gsitem.QianKunFu10.Level),
	}
	requestID, err := f.granter.RequestItem(f.role, template, f.config.GrantCount, now)
	if err != nil {
		f.log.Error("GRANT_REQUEST_FAIL", "error", err)
		return false
	}
	f.grantRequestID = requestID
	f.lastGrant = now
	if blocking {
		f.setPhase(now, phaseWaitItem, "grant_requested")
	}
	f.log.Event("GRANT_REQUESTED",
		"request", requestID,
		"item", template.String(),
		"count", f.config.GrantCount,
		"blocking", blocking,
		"reason", "túi hết Càn Khôn Phù")
	return blocking
}

// cancelTeleport drops every local continuation of an in-flight recall. A grant
// may still arrive, but no item/dialog action continues the cancelled recall.
func (f *Follower) cancelTeleport(now time.Time, reason string) bool {
	if f == nil {
		return false
	}
	pending := f.phase != phaseIdle || len(f.dialogSelectPacket) != 0 || f.dialogLeader != ""
	if f.phase != phaseIdle {
		f.setPhase(now, phaseIdle, reason)
	} else {
		f.clearTeleportDialogSelect()
	}
	f.dialogLeader = ""
	// A one-way grant may still arrive later, but it is no longer an in-flight
	// QianKun operation and must not keep the scheduler waiting during PK.
	f.grantRequestID = ""
	return pending
}

// setPhase đổi bước và ghi lại thời điểm, để mọi thời gian chờ đều đo từ một chỗ.
// SetFlowEvent cắm callback log flow (Bot gọi một lần lúc dựng Follower).
func (f *Follower) SetFlowEvent(fn func(name string, fields ...any)) {
	if f == nil {
		return
	}
	f.flowEvent = fn
}

func (f *Follower) setPhase(now time.Time, phase followPhase, reason string) {
	if phase != phaseUsedItem || f.phase != phaseUsedItem {
		f.clearTeleportDialogSelect()
	}
	if f.phase == phase {
		f.phaseSince = now
		return
	}
	previous := f.phase
	enteredAt := f.phaseSince
	f.phase = phase
	f.phaseSince = now
	if f.flowEvent != nil {
		f.flowEvent("FLOW_FOLLOW_PHASE", "phase", phase.name(), "from", previous.name(), "reason", reason)
	}
	logFSMTransition(f.log, "follow", previous.name(), phase.name(), reason,
		now, enteredAt,
		"grant_request", f.grantRequestID,
		"teleports", f.teleports,
		"teleport_failures", f.teleportFail,
		"team_revision", f.teamRevision)
}

// Stats trả về các bộ đếm để in ra định kỳ.
func (f *Follower) Stats() (teleports, repaths, recalls int, phase string) {
	return f.teleports, f.repaths, f.recalls, f.phase.name()
}

// followLeaderYieldsToEngagedCombat cho biết FOLLOW_LEADER phải NHƯỜNG làn di
// chuyển vì nhân vật đang đứng đúng chỗ để ra đòn.
//
// Đây là chỗ sinh ra "chạy lung tung xung quanh bãi train". Hai tác vụ cùng
// muốn đặt chân nhân vật vào hai điểm khác nhau và thay nhau giành làn:
// FUTURE_COMBAT_APPROACH kéo tới vành tầm chiêu của con quái, FOLLOW_LEADER kéo
// về chỗ đứng đội hình phía sau đội trưởng. Không bên nào sai theo luật riêng,
// nhưng hợp lại thì nhân vật đi được nửa đường rồi bị cắt, quay ngược, lại bị
// cắt. Đo trên log 26/08/2026: 2.874 trong 3.999 dòng MOVE_STOP (71,9%) là
// movement_lease_preempted/released, chủ cũ là FOLLOW_LEADER 97,3% và người
// giành là FUTURE_COMBAT_APPROACH 89,9%.
//
// Luật đúng: ĐÃ ĐỨNG TRONG TẦM ĐÁNH thì không có lý do gì phải xê dịch nữa —
// chỗ đứng đội hình là để đi tới đâu đó, mà nhân vật đã tới nơi cần tới. Điều
// này KHÔNG thả nổi nhân vật: chốt cuối vẫn là vành quanh tâm đội hình
// (phase6MoveLeashRadius), nên đội trưởng đi xa quá vành là quyền nhường hết
// hiệu lực và bám theo giành lại làn ngay. Vành đó rộng hẹp theo NGỮ CẢNH: chật
// ở bãi luyện cấp, giữ nguyên bề rộng cũ trong Tống Kim / boss / Bạch Hổ Đường.
//
// Cùng một luật với cổng tập hợp đội hình, chỉ ngược chiều: đứng tại chỗ mà có
// địch trong tầm thì ĐÁNH, và không ai được kéo chân đi.
func (b *Bot) followLeaderYieldsToEngagedCombat(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil || b.world == nil {
		return false
	}
	if b.trainingFollowInTransit(snapshot, now) {
		return false
	}
	// Đang rút lui vì sắp chết thì chỗ đứng do phase6Survival quyết định.
	if b.phase6SurvivalBlocksCombat(snapshot, now) {
		return false
	}
	self, known := b.world.Self()
	if !known {
		return false
	}
	target, found := b.phase6RotationTarget(snapshot, now)
	if !found || target.ID == 0 {
		return false
	}
	// [FIX_EXECUTABLE_COMBAT_INTENT 2026-09-09] Không nhả Follow chỉ vì
	// thấy địch trong tầm nhưng toàn bộ chiêu còn CD/thiếu mana/bị cách ly.
	if !b.phase6CombatAttemptPending() {
		plan, status, _ := b.phase6EngagementIntent(snapshot, now)
		if status != TaskStatusReady || plan.Target.ID != target.ID {
			return false
		}
	}
	// Cùng một thước với cổng ra đòn (90% tầm chiêu): nhường làn ở 100% tầm mà
	// tay chỉ bắn ở 90% là nhân vật đứng chết ở vành ngoài không làm gì cả.
	castRange := phase6ClientCastRangeMPS(
		phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level))
	if phase6DistanceSquared(self.Position, target.Position) >
		phase6DistanceSquaredLimit(castRange) {
		return false
	}
	_, anchor, _, _, anchorKnown := b.phase6CombatLeaderAnchor(
		snapshot, now, self, b.world.Revision())
	if !anchorKnown {
		return false
	}
	return phase6DistanceSquared(self.Position, anchor) <=
		phase6DistanceSquaredLimit(uint32(b.phase6MoveLeashRadius(snapshot, now)))
}

// [FIX_FOLLOW_TRANSIT_OWNER 2026-09-09] Quái ven đường không được giành chân
// khi member còn đang đuổi đội trưởng tới bãi. Dùng vị trí hiện tại và vành
// đội hình, không dùng Busy sau khi combat đã Stop (lúc đó luôn là false).
// PK sự kiện/tự vệ giữ nguyên quyền ưu tiên; tới gần leader thì lại đánh ngay.
func (b *Bot) trainingFollowInTransit(snapshot ServerSnapshot, now time.Time) bool {
	if b.radarWhileMoving() {
		return false
	}
	if b != nil && b.worldBoss != nil && b.worldBoss.OwnsMovement(now) &&
		b.worldBoss.TravellingToBoss(snapshot) {
		return true
	}
	if b == nil || b.follower == nil || b.training == nil || !b.training.HasTrainingAssignment() ||
		!b.shouldFollowLeader() || b.phase6PriorityCombatOwner(now) || !snapshot.Character.PositionKnown {
		return false
	}
	if b.selfDefense != nil && b.selfDefense.retaliationFresh(now) {
		return false
	}
	if b.training.admission.valid && !b.training.admission.selfLeader &&
		!b.training.followerRallyReady(now) && !b.training.followerAtLeaderPost(now) {
		return true
	}
	leader, visible := b.follower.visibleLeader(now)
	if !visible {
		return b.mover != nil && b.mover.Busy() &&
			b.phase6MovementLeaseOwner() == string(TaskIDFollowLeader)
	}
	selfPoint := mapdata.Point{X: snapshot.Character.Position.X, Y: snapshot.Character.Position.Y}
	leaderPoint := mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
	slack := max(16.0, min(b.follower.config.ArriveRadius, float64(mapdata.CellSize)))
	formationRadius := max(b.follower.config.FollowDistance, formationCombatStandoff) +
		math.Abs(b.follower.lateral) + 2*slack
	if mapdata.Distance(selfPoint, leaderPoint) > formationRadius {
		return true
	}
	if !leader.Moving() {
		return false
	}
	// Leader đang di chuyển: hỏi đúng slot và hysteresis như followSameMap,
	// tránh khe gần leader nhưng Follow vẫn đuổi còn combat đã giành ngựa.
	distance := b.follower.config.FollowDistance
	if b.follower.combatActive && b.follower.combatRadius > uint32(distance) {
		distance = min(float64(b.follower.combatRadius), formationCombatStandoff)
	}
	slot := b.follower.formationPointAtDistance(selfPoint, leaderPoint,
		mapdata.Point{X: int32(leader.DeltaX), Y: int32(leader.DeltaY)}, mapdata.Point{}, true, distance, 0)
	if b.mover != nil {
		if fixed, reachable := b.mover.normalizedNearbyDestination(b.world.MapTemplateID(), slot, max(slack, distance/2)); reachable {
			slot = fixed
		}
	}
	gap := mapdata.Distance(selfPoint, slot)
	return !(gap <= slack || b.follower.leaderNear && gap <= 2*slack)
}

func (f *Follower) atLeaderPost(now time.Time) bool {
	if f == nil || !f.leaderNear || f.world == nil {
		return false
	}
	leader, known := f.visibleLeader(now)
	self, selfKnown := f.world.Self()
	if !known || !selfKnown || leader.Dead || leader.Reviving {
		return false
	}
	radius := max(f.config.FollowDistance, formationCombatStandoff) + math.Abs(f.lateral) +
		2*max(16.0, min(f.config.ArriveRadius, float64(mapdata.CellSize)))
	return mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}) <= radius
}

// [FLOW_REVIVE_FOLLOW_RECALL 2026-09-09] Mất dấu ở cùng map có thể phù,
// chỉ train/boss, giữ cooldown/fail-cap của recall và cấm phù TK/BHD.
func (f *Follower) sameMapRecallDue(now time.Time) bool {
	if f == nil || !f.sameMapRecallAllowed || f.transportRestricted || f.world == nil ||
		f.team == nil || f.blindSince.IsZero() || now.Sub(f.blindSince) < 10*time.Second ||
		f.teleportFail >= followTeleportFailCap {
		return false
	}
	if _, seen := f.visibleLeader(now); seen {
		return false
	}
	leaderMap, name, known := f.team.LeaderMapID()
	return known && name != "" && leaderMap != 0 && leaderMap == uint32(f.world.MapIndex())
}

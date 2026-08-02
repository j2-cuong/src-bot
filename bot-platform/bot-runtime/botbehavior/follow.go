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

// Follower giữ bot đi theo đội trưởng, cả khi cùng map lẫn khi khác map.
//
// Hai đường hoàn toàn khác nhau, và phân biệt đúng là điều quan trọng nhất ở
// đây:
//
//   - Cùng map: chạy bộ (trên lưng ngựa) tới một điểm PHÍA SAU đội trưởng, giữ
//     khoảng cách cố định. Không tiêu vật phẩm nào.
//   - Khác map: dùng Càn Khôn Phù. Việc này có nhiều bước và có thời gian chờ:
//     dùng phù -> server mở hộp thoại chọn đồng đội -> chọn -> server chuyển
//     map. Trong lúc chờ, đội trưởng hoàn toàn có thể đã đi chỗ khác, nên ngay
//     khi tới nơi bot phải lên ngựa và bám theo toạ độ MỚI chứ không phải toạ
//     độ đã ghi nhớ trước đó.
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

	phase      followPhase
	phaseSince time.Time
	lastCheck  time.Time

	// lateral là độ lệch ngang riêng của bot này khi đứng sau đội trưởng, sinh
	// từ seed của tài khoản. Không có nó thì cả đội xếp chồng lên một điểm.
	lateral float64

	lastLeaderPos  mapdata.Point
	hasLeaderPos   bool
	lastLeaderSeen time.Time
	lastNotVisible time.Time

	dialogLeader string
	lastTeleport time.Time
	lastRepath   time.Time

	lastGrant      time.Time
	grantRequestID string

	// Bộ đếm phục vụ log định kỳ.
	teleports   int
	repaths     int
	crossMapTry int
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
		lateral:   (random.Float64()*2 - 1) * config.FollowSpacing,
	}
}

// Tick chạy một nhịp quyết định của việc bám theo đội trưởng.
//
// Trả về true khi Follower đang nắm quyền điều khiển di chuyển, để nơi gọi
// không bật chế độ đi lang thang đè lên.
func (f *Follower) Tick(now time.Time) bool {
	if !f.config.EnableFollowLeader || !f.team.InTeam() {
		if f.phase != phaseIdle {
			f.setPhase(now, phaseIdle, "left_team")
		}
		return false
	}
	if now.Sub(f.lastCheck) < f.config.FollowRecheck {
		return true // vẫn giữ quyền, chỉ là chưa tới nhịp xem xét
	}
	f.lastCheck = now

	leaderMapID, leaderName, known := f.team.LeaderMapID()
	if !known {
		return true
	}

	selfMapID := uint32(f.world.MapIndex())
	// leaderMapID = 0 nghĩa là server chưa báo map của đội trưởng. Không suy
	// diễn: chỉ bám nếu nhìn thấy họ, và tuyệt đối không tiêu phù.
	if leaderMapID == 0 || leaderMapID == selfMapID {
		f.followSameMap(now, leaderName, leaderMapID == 0)
		return true
	}
	f.followCrossMap(now, leaderMapID, leaderName)
	return true
}

// followSameMap giữ bot ở phía sau đội trưởng trong cùng một map.
func (f *Follower) followSameMap(now time.Time, leaderName string, mapUnknown bool) {
	if f.phase != phaseIdle {
		// Vừa tới cùng map với đội trưởng thì coi như cú dịch chuyển đã xong.
		f.setPhase(now, phaseIdle, "same_map")
	}

	self, ok := f.world.Self()
	if !ok {
		return
	}
	selfPoint := mapdata.Point{X: self.Position.X, Y: self.Position.Y}

	leader, seen := f.world.EntityByPlayerID(f.team.LeaderID())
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
	case f.hasLeaderPos && now.Sub(f.lastLeaderSeen) <= f.config.LeaderMemory:
		// Ra khỏi tầm nhìn: đi tới chỗ nhìn thấy lần cuối, thường là đủ để họ
		// hiện lại trong luồng đồng bộ.
		leaderPoint = f.lastLeaderPos
	default:
		if now.Sub(f.lastNotVisible) >= 10*time.Second {
			f.lastNotVisible = now
			f.log.Event("FOLLOW_LEADER_NOT_VISIBLE",
				"leader", leaderName,
				"map_unknown", mapUnknown,
				"map_id", f.world.MapTemplateID())
		}
		return
	}

	gap := mapdata.Distance(selfPoint, leaderPoint)
	if gap <= f.config.FollowDistance {
		if f.mover.Busy() {
			f.mover.Stop(now, "leader_in_range")
		}
		f.log.Debug("FOLLOW_IN_RANGE", "leader", leaderName, "gap", int(gap))
		return
	}

	target := f.formationPoint(selfPoint, leaderPoint, leaderDelta, leaderMoving)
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
	dirX, dirY := float64(self.X-leader.X), float64(self.Y-leader.Y)
	if moving && (delta.X != 0 || delta.Y != 0) {
		dirX, dirY = -float64(delta.X), -float64(delta.Y)
	}
	length := math.Hypot(dirX, dirY)
	if length < 1 {
		dirX, dirY, length = 1, 0, 1
	}
	dirX, dirY = dirX/length, dirY/length

	target := mapdata.Point{
		X: leader.X + int32(dirX*f.config.FollowDistance - dirY*f.lateral),
		Y: leader.Y + int32(dirY*f.config.FollowDistance + dirX*f.lateral),
	}
	return target
}

// followCrossMap xử lý trường hợp đội trưởng ở map khác: đây là trường hợp DUY
// NHẤT được phép tiêu Càn Khôn Phù.
func (f *Follower) followCrossMap(now time.Time, leaderMapID uint32, leaderName string) {
	if !f.config.EnableTeleportItem {
		return
	}
	if f.mover.Busy() {
		// Đường đi hiện tại thuộc về map cũ và không còn ý nghĩa gì.
		f.mover.Stop(now, "leader_changed_map")
	}

	switch f.phase {
	case phaseUsedItem:
		if now.Sub(f.phaseSince) > f.config.TeleportDialogTimeout {
			f.log.Event("TELEPORT_DIALOG_TIMEOUT", "leader", f.dialogLeader)
			f.setPhase(now, phaseIdle, "dialog_timeout")
		}
		return
	case phaseDialogAnswered:
		if now.Sub(f.phaseSince) > f.config.TeleportTimeout {
			f.log.Event("TELEPORT_TIMEOUT", "leader", f.dialogLeader, "hint", "server không chuyển map")
			f.setPhase(now, phaseIdle, "teleport_timeout")
		}
		return
	case phaseWaitItem:
		if _, has := f.teleportItem(); !has {
			if now.Sub(f.phaseSince) > f.config.GrantWait {
				f.log.Event("GRANT_WAIT_TIMEOUT", "request", f.grantRequestID)
				f.setPhase(now, phaseIdle, "grant_timeout")
			}
			return
		}
		f.log.Event("GRANT_ARRIVED", "request", f.grantRequestID)
		f.setPhase(now, phaseIdle, "item_arrived")
	}

	if now.Sub(f.lastTeleport) < f.config.TeleportCooldown {
		return
	}
	f.crossMapTry++
	f.log.Event("FOLLOW_CROSS_MAP",
		"leader", leaderName,
		"leader_map", leaderMapID,
		"self_map", f.world.MapIndex(),
		"self_map_template", f.world.MapTemplateID())

	item, has := f.teleportItem()
	if !has {
		f.requestTeleportItem(now)
		return
	}
	f.useTeleport(now, item, leaderName)
}

// teleportItem tìm Càn Khôn Phù trong túi, không phân biệt loại 10 hay 100 lần.
func (f *Follower) teleportItem() (gsitem.Item, bool) {
	return f.inventory.Find(gsitem.QianKunFu10, gsitem.QianKunFu100)
}

// useTeleport dùng Càn Khôn Phù. Script phía server sẽ mở hộp thoại chọn đồng
// đội, nên bước này chưa xong việc: còn phải trả lời hộp thoại đó.
func (f *Follower) useTeleport(now time.Time, item gsitem.Item, leaderName string) {
	if err := f.send.Send(gsitem.BuildUseItem(item.Room, item.X, item.Y)); err != nil {
		f.log.Error("TELEPORT_SEND_FAIL", "error", err)
		return
	}
	f.teleports++
	f.lastTeleport = now
	f.dialogLeader = leaderName
	f.setPhase(now, phaseUsedItem, "item_used")
	f.log.Event("TELEPORT_ITEM_USED",
		"leader", leaderName,
		"item_id", item.ID, "room", item.Room, "x", item.X, "y", item.Y,
		"particular", item.Template.Particular)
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
		if !strings.Contains(option, f.dialogLeader) {
			continue
		}
		if err := f.send.Send(gsitem.BuildSelectUI(int32(index), 0, 0, 0)); err != nil {
			f.log.Error("TELEPORT_TARGET_SELECT_FAIL", "leader", f.dialogLeader, "error", err)
			return true
		}
		f.log.Event("TELEPORT_TARGET_SELECTED", "leader", f.dialogLeader, "option", index)
		f.setPhase(now, phaseDialogAnswered, "dialog_answered")
		return true
	}
	f.log.Event("TELEPORT_TARGET_NOT_FOUND",
		"leader", f.dialogLeader,
		"options", len(script.Options),
		"text", strings.Join(script.Options, "|"))
	return true
}

// OnMapChanged xử lý thời điểm bot vừa sang map khác.
//
// Đây là chỗ đáp ứng yêu cầu "phù xong phải lập tức lên ngựa đi tiếp": mọi thứ
// nhớ về map cũ bị xoá, bot lên ngựa ngay, và nhịp xem xét kế tiếp chạy luôn
// thay vì đợi hết chu kỳ — vì đội trưởng rất có thể đã đi chỗ khác trong lúc
// chờ dịch chuyển.
func (f *Follower) OnMapChanged(now time.Time) {
	arriving := f.phase == phaseUsedItem || f.phase == phaseDialogAnswered
	if arriving {
		f.log.Event("TELEPORT_ARRIVED",
			"leader", f.dialogLeader,
			"map_id", f.world.MapTemplateID(),
			"sub_world", f.world.MapIndex(),
			"waited_ms", now.Sub(f.phaseSince).Milliseconds())
	}
	f.setPhase(now, phaseIdle, "map_changed")
	f.hasLeaderPos = false
	f.lastCheck = time.Time{}
	f.dialogLeader = ""

	if f.config.EnableFollowLeader && f.team.InTeam() {
		f.mover.EnsureMounted(now)
	}
}

// requestTeleportItem xin GameServer cấp Càn Khôn Phù khi túi đã hết.
//
// Yêu cầu được ghi ra file trong bot-control; script Lua phía server đọc rồi
// gọi AddItem. Không có gói tin nào từ client tham gia, nên đây là kênh MỘT
// CHIỀU mà người chơi thật không thể kích hoạt.
//
// Xác nhận không lấy từ file mà lấy từ chính gói đồng bộ túi đồ của game: khi
// phù xuất hiện trong túi là xong.
func (f *Follower) requestTeleportItem(now time.Time) {
	if !f.config.EnableItemGrant || f.granter == nil {
		f.log.Event("GRANT_SKIP", "reason", "disabled_or_no_channel")
		return
	}
	if now.Sub(f.lastGrant) < f.config.GrantCooldown {
		f.log.Debug("GRANT_COOLDOWN", "seconds_left", int((f.config.GrantCooldown - now.Sub(f.lastGrant)).Seconds()))
		return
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
		return
	}
	f.grantRequestID = requestID
	f.lastGrant = now
	f.setPhase(now, phaseWaitItem, "grant_requested")
	f.log.Event("GRANT_REQUESTED",
		"request", requestID,
		"item", template.String(),
		"count", f.config.GrantCount,
		"reason", "túi hết Càn Khôn Phù")
}

// setPhase đổi bước và ghi lại thời điểm, để mọi thời gian chờ đều đo từ một chỗ.
func (f *Follower) setPhase(now time.Time, phase followPhase, reason string) {
	if f.phase == phase {
		f.phaseSince = now
		return
	}
	f.log.Debug("FOLLOW_PHASE", "from", f.phase.name(), "to", phase.name(), "reason", reason)
	f.phase = phase
	f.phaseSince = now
}

// Stats trả về các bộ đếm để in ra định kỳ.
func (f *Follower) Stats() (teleports, repaths, crossMapTries int, phase string) {
	return f.teleports, f.repaths, f.crossMapTry, f.phase.name()
}

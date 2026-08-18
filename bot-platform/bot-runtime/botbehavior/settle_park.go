package botbehavior

import (
	"strings"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Chỗ đỗ cuối cùng của một nhân vật đã xong toàn bộ chuỗi việc cá nhân.
//
// Yêu cầu vận hành: "sau khi đi du long xong ... thì kích hoạt pt tổ đội và di
// chuyển theo nhóm. lúc này bot sẽ phân bố ở các npc thủ khố hoặc gần gần điểm
// phù đến ở các thôn. không cần di chuyển nữa. nhưng phải đi theo tổ đội".
//
// Ba điều đó nghĩa là ba hành vi khác nhau, và hai trong ba đã có sẵn:
//
//   - "đi theo tổ đội": FOLLOW_LEADER và FORMATION đã lo, và task MOVE vốn đã tự
//     nhường khi nhân vật đang trong PT (specialized_movement_has_priority). Chỗ
//     thiếu là ĐỘI TRƯỞNG: nó không bám ai cả, nên cả đội đứng ở bất cứ nơi nào
//     đội trưởng vô tình dừng lại.
//   - "không cần di chuyển nữa": phải TẮT đi lang thang, không phải giảm tần suất.
//     Wander hiện chọn LẠI một điểm tụ tập ngẫu nhiên mỗi chu kỳ nghỉ, nên bot đã
//     xong việc vẫn đi vòng vòng giữa các tiệm — và mỗi bước là một gói
//     s2c_syncnpcmin cho mọi người cùng region.
//   - "phân bố ở các npc thủ khố": chọn MỘT chỗ đỗ tất định theo tên vai rồi đi tới
//     đó đúng một lần.
//
// Tất định theo tên vai chứ không ngẫu nhiên: sau mỗi lần đăng nhập lại, nhân vật
// phải tính ra ĐÚNG chỗ đỗ cũ, nếu không cả đàn sẽ đổi chỗ mỗi phiên và sinh ra
// một đợt di chuyển toàn cụm chẳng để làm gì.
const (
	// botParkRadius là bán kính coi như "đã đỗ". Rộng hơn vành rải của PT để một
	// bot bị đẩy lệch vài bước không đi lại từ đầu.
	botParkRadius = 900.0
	// parkSpotClassName là lớp NPC được chọn làm chỗ đỗ. Thủ Khố (wupinbaoguanren,
	// template 2599) là NPC mà người thật cũng đứng quanh nhiều nhất, và mọi map
	// thành thị lẫn tân thủ thôn đều có ít nhất hai cái.
	parkSpotClassName = "Thủ Khố"
)

// parkSpot chọn chỗ đỗ tất định của nhân vật trên map hiện tại.
//
// Ưu tiên Thủ Khố; map nào không có thì lấy điểm tụ tập đầu tiên theo cùng phép
// băm, để một map lạ vẫn có chỗ đỗ ổn định thay vì quay lại đi lang thang.
func (b *Bot) parkSpot(mapID int32) (mapdata.Point, bool) {
	if b == nil {
		return mapdata.Point{}, false
	}
	spots := hangoutSpotsFor(mapID)
	if len(spots) == 0 {
		return mapdata.Point{}, false
	}
	preferred := make([]hangoutSpot, 0, len(spots))
	for _, spot := range spots {
		if strings.EqualFold(spot.Name, parkSpotClassName) {
			preferred = append(preferred, spot)
		}
	}
	if len(preferred) == 0 {
		preferred = spots
	}
	index := int(parkSpotHash(b.role, mapID) % uint32(len(preferred)))
	spot := preferred[index]
	center := mapdata.Point{X: spot.X, Y: spot.Y}
	// Rải quanh NPC bằng cùng đội hình lục giác mà Spreader dùng, để nhiều bot đỗ
	// cùng một Thủ Khố không chồng hình lên nhau hay lên NPC.
	offsetX, offsetY := hexOffset(b.config.SpreadSlot+1, b.config.HangoutSpacing)
	target := mapdata.Point{X: center.X + int32(offsetX), Y: center.Y + int32(offsetY)}
	if b.mover != nil && b.mover.router != nil {
		if walkable, ok := b.mover.router.NearestWalkable(mapID, target); ok {
			return walkable, true
		}
	}
	return target, true
}

func parkSpotHash(role string, mapID int32) uint32 {
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	hash ^= uint32(mapID)
	hash *= 16777619
	return hash
}

// personalProgressionSettled cho biết chuỗi việc CÁ NHÂN đã xong hẳn chưa.
//
// "Xong" ở đây đo bằng đúng bộ thước mà bước soát đăng nhập dùng
// (loginStateGaps), trừ hai nhánh tổ chức: vào tộc và lập bang là việc của cả
// đàn, không phải điều kiện để một nhân vật ngừng đi lang thang. Thêm một chốt
// nữa: Mật Thất Du Long phải đã xong trong ngày hoặc không áp dụng cho vai này.
func (b *Bot) personalProgressionSettled(snapshot ServerSnapshot) (bool, string) {
	if b == nil {
		return false, "bot_unavailable"
	}
	// Chưa có thẩm quyền về trang bị thì chưa kết luận được gì.
	if !snapshot.Character.LoginCompleted || !snapshot.Character.IdentityKnown ||
		!snapshot.Character.LevelKnown || !snapshot.Equipment.Meta.Known ||
		!snapshot.Inventory.Meta.Known {
		return false, "profile_snapshot_pending"
	}
	// Chỉ những khoảng cách THẬT SỰ chặn mới giữ nhân vật ở chế độ đi lang thang.
	// Đích cường hoá +12 là mục tiêu chạy nền của ENHANCE_EQUIPMENT; nó không
	// được quyền giữ cả hạm đội đi vòng vòng giữa các tiệm cho tới hết phiên.
	for _, gap := range blockingLoginStateGaps(b.loginStateGaps(snapshot)) {
		switch gap.task {
		case TaskIDClanCreate, TaskIDClanJoinCreateTeam,
			TaskIDGuildCreate, TaskIDGuildJoinCreateTeam:
			continue
		}
		return false, string(gap.task) + ":" + gap.detail
	}
	if b.youlong != nil && b.config.Phase8YoulongDirectEnabled &&
		!b.youlongSettledForDay() {
		return false, "youlong_pending"
	}
	return true, "personal_progression_complete"
}

// youlongSettledForDay đọc trạng thái "đã xong Mật Thất trong ngày" từ chính bộ
// lập lịch, không thêm một nguồn sự thật thứ hai.
//
// DONE_FOR_PERIOD và NOT_APPLICABLE là hai câu trả lời đều có nghĩa "hôm nay
// không còn việc Du Long": một là đã chạy xong, một là vai này không đủ điều kiện
// tham gia. PARKED thì KHÔNG tính — đó là "đang chờ tới lượt".
func (b *Bot) youlongSettledForDay() bool {
	if b == nil || b.scheduler == nil {
		return true
	}
	state, exists := b.scheduler.State(TaskIDYoulongInstance)
	if !exists {
		return true
	}
	switch state.Status {
	case TaskStatusDoneForPeriod, TaskStatusNotApplicable:
		return true
	default:
		return false
	}
}

// teamMovementLeader đúng khi nhân vật là đội trưởng của PT hiện tại, tức không
// có ai để bám theo.
func (b *Bot) teamMovementLeader() bool {
	if b == nil || b.team == nil || b.world == nil || !b.team.InTeam() {
		return false
	}
	self, known := b.world.Self()
	if !known || self.PlayerID == 0 {
		return false
	}
	return b.team.LeaderID() == self.PlayerID
}

// settledParkEvaluation là quyết định của task MOVE cho một nhân vật đã xong việc.
//
// Trả về (kết quả, true) khi bước đỗ này quyết định lượt; (rỗng, false) khi nhân
// vật chưa xong việc và MOVE phải xử lý như cũ.
func (b *Bot) settledParkEvaluation(snapshot ServerSnapshot, context TaskContext) (TaskEvaluation, bool) {
	if b == nil || b.world == nil || b.mover == nil {
		return TaskEvaluation{}, false
	}
	settled, reason := b.personalProgressionSettled(snapshot)
	if !settled {
		return TaskEvaluation{}, false
	}
	mapID := b.world.MapTemplateID()
	target, ok := b.parkSpot(mapID)
	if !ok {
		// Map không có bảng điểm tụ tập: đứng yên tại chỗ vẫn đúng yêu cầu "không
		// cần di chuyển nữa", và tốt hơn là đi lang thang trên một map lạ.
		return taskNotApplicable("settled_no_park_spot"), true
	}
	self, known := b.world.Self()
	if !known {
		return taskWaitingData("park_self_unknown"), true
	}
	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if mapdata.Distance(from, target) <= botParkRadius {
		return taskNotApplicable("settled_at_park_spot"), true
	}
	if b.mover.Busy() {
		return taskMovementPolling(context, "park_movement_in_progress"), true
	}
	if rest := b.mover.WanderRestUntil(); !rest.IsZero() && context.Now.Before(rest) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "park_rest",
			BlockReason: "next_eligible_at", NextEligibleAt: rest}, true
	}
	return taskReady("settled_walk_to_park_spot:" + reason), true
}

// settledParkStep đưa nhân vật tới chỗ đỗ của nó. Đi bộ, một lần.
func (b *Bot) settledParkStep(context TaskStepContext) (TaskStepResult, bool) {
	if b == nil || b.world == nil || b.mover == nil {
		return TaskStepResult{}, false
	}
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{}, false
	}
	if settled, _ := b.personalProgressionSettled(snapshot); !settled {
		return TaskStepResult{}, false
	}
	target, found := b.parkSpot(b.world.MapTemplateID())
	if !found {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "settled_no_park_spot"}, true
	}
	if b.mover.Busy() {
		b.mover.Tick(context.Now)
		return b.movementStepResult("park", context.Now), true
	}
	if !b.mover.GoTo(context.Now, target, false) {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "park_route_unavailable",
			BlockReason:    "next_eligible_at",
			NextEligibleAt: context.Now.Add(taskPollInterval)}, true
	}
	b.log.Event("BOT_SETTLED_PARK", "map_id", b.world.MapTemplateID(),
		"x", target.X, "y", target.Y, "spot", parkSpotClassName)
	return b.movementStepResult("park", context.Now), true
}

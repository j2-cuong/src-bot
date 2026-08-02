package botbehavior

import (
	"math"
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Sender là cách gửi một gói đã dựng sẵn ra GameServer.
type Sender interface {
	Send(packet []byte) error
}

// Router cấp đường đi trên dữ liệu địa hình gốc của game.
//
// Tách thành interface để phần hành vi không dính vào chuyện dữ liệu nằm ở
// SQLite, trong bộ nhớ hay đâu khác. Mọi map id ở đây là ID BẢN MẪU (maplist),
// không phải SubWorldID.
type Router interface {
	// Route trả về các chặng MPS từ from tới to. Mỗi chặng là một lệnh
	// c2s_npcrun và đã được bảo đảm là đoạn thẳng đi được.
	Route(mapID int32, from, to mapdata.Point) (mapdata.Route, error)
	// NearestWalkable nắn một điểm về ô đi được gần nhất, né cả ô bẫy dịch
	// chuyển sang map khác.
	NearestWalkable(mapID int32, point mapdata.Point) (mapdata.Point, bool)
	// RandomWalkable chọn một đích đi lang thang trong bán kính cho trước.
	RandomWalkable(mapID int32, from mapdata.Point, radius float64, random *rand.Rand) (mapdata.Point, bool)
	// Known cho biết map có dữ liệu địa hình được cấp phép hay không.
	Known(mapID int32) bool
	// Describe mô tả ngắn gọn một map để ghi log.
	Describe(mapID int32) string
}

// moveState là trạng thái của máy trạng thái di chuyển.
type moveState int

const (
	stateIdle     moveState = iota // đang nghỉ, chờ lệnh mới
	stateMounting                  // đã gửi lệnh lên ngựa, chờ xác nhận
	stateMoving                    // đang đi hết các chặng của đường đã tìm
)

// Mover thực thi việc di chuyển: nhận một đích, tìm đường trên địa hình thật,
// lên ngựa, rồi gửi từng chặng và theo dõi tiến độ.
//
// Mover KHÔNG quyết định đi đâu. Chọn đích là việc của Follower (bám đội trưởng)
// hoặc của chế độ đi lang thang. Tách như vậy thì đổi chính sách chọn đích không
// đụng tới tìm đường hay thực thi.
type Mover struct {
	config Config
	log    *botlog.Logger
	send   Sender
	world  *gsworld.World
	router Router
	random *rand.Rand

	state      moveState
	nextAction time.Time
	path       []mapdata.Point
	legIndex   int
	legSentAt  time.Time
	lastSeen   gsworld.Position
	lastSample time.Time
	sameCount  int

	// goal là đích cuối của hành trình hiện tại, để nơi gọi biết có cần tính
	// lại đường hay không khi đội trưởng nhích đi vài bước.
	goal    mapdata.Point
	hasGoal bool
	// keepMounted giữ bot trên lưng ngựa sau khi tới nơi. Bám theo đội trưởng
	// thì xuống ngựa mỗi lần đuổi kịp là vô nghĩa, vài giây sau lại phải lên.
	keepMounted bool

	// mounted là trạng thái ngựa theo xác nhận của server, không phải theo ý bot.
	mounted bool
	// mountUnavailable bật lên khi server không xác nhận lên ngựa, thường vì
	// nhân vật chưa mặc ngựa. Bật rồi thì thôi không thử nữa để khỏi spam.
	mountUnavailable bool
	// mountRequestedAt là lần gần nhất đã gửi lệnh lên ngựa. Server chỉ trả lời
	// một lần, nên gửi lại khi chưa hết thời gian chờ chỉ tốn gói.
	mountRequestedAt time.Time

	// regionWindow đếm số region MỚI đã bước vào trong cửa sổ một phút. Đây là
	// đại lượng đắt nhất với GameServer nên phải khống chế trực tiếp.
	regionWindowStart time.Time
	regionsThisWindow int
	visitedRegions    map[mapdata.RegionIndex]bool

	// Bộ đếm để in ra định kỳ, phục vụ đo tải thật thay vì đoán.
	legsSent   int
	stuckCount int
	pathsFound int
	pathsFail  int
	directRuns int
}

// NewMover tạo bộ thực thi di chuyển.
func NewMover(config Config, log *botlog.Logger, send Sender, world *gsworld.World, router Router, random *rand.Rand) *Mover {
	return &Mover{
		config:         config,
		log:            log,
		send:           send,
		world:          world,
		router:         router,
		random:         random,
		visitedRegions: make(map[mapdata.RegionIndex]bool),
	}
}

// Handle xử lý các gói liên quan tới cưỡi ngựa.
func (m *Mover) Handle(protocol uint8, payload []byte) bool {
	if protocol != gsmove.ProtocolRideSync {
		return false
	}
	mounted, ok := gsmove.ParseRideSync(payload)
	if !ok {
		return true
	}
	if mounted != m.mounted {
		m.log.Event("MOUNT_STATE", "mounted", mounted)
	}
	m.mounted = mounted
	if mounted {
		// Server đã xác nhận nên lần lỗi trước không còn ý nghĩa.
		m.mountUnavailable = false
	}
	return true
}

// Tick chạy một bước của máy trạng thái. Gọi định kỳ từ vòng lặp chính.
func (m *Mover) Tick(now time.Time) {
	if !m.config.EnableMovement {
		return
	}
	self, ok := m.world.Self()
	if !ok {
		return // chưa biết mình đứng đâu thì chưa đi được
	}
	switch m.state {
	case stateMounting:
		m.continueAfterMount(now)
	case stateMoving:
		m.advance(now, self)
	}
}

// Wander chọn một đích ngẫu nhiên và đi tới đó. Dùng khi bot không bám theo ai.
func (m *Mover) Wander(now time.Time) {
	if !m.config.EnableMovement || m.state != stateIdle || now.Before(m.nextAction) {
		return
	}
	self, ok := m.world.Self()
	if !ok {
		return
	}
	if !m.regionBudgetAvailable(now) {
		m.rest(now, "region_budget")
		return
	}
	mapID := m.world.MapTemplateID()
	if m.router == nil || !m.router.Known(mapID) {
		m.log.Debug("MOVE_NO_TERRAIN", "map_id", mapID, "map", m.world.MapName())
		m.rest(now, "no_terrain")
		return
	}
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	target, ok := m.router.RandomWalkable(mapID, current, m.config.WanderRadius, m.random)
	if !ok {
		m.rest(now, "no_target")
		return
	}
	if !m.GoTo(now, target, false) {
		m.rest(now, "no_path")
	}
}

// GoTo huỷ hành trình hiện tại và đi tới một điểm cụ thể.
//
// keepMounted = true nghĩa là không xuống ngựa khi tới nơi, dùng cho chế độ bám
// đội trưởng vì gần như chắc chắn vài giây nữa lại phải đi tiếp.
func (m *Mover) GoTo(now time.Time, destination mapdata.Point, keepMounted bool) bool {
	if !m.config.EnableMovement {
		return false
	}
	self, ok := m.world.Self()
	if !ok {
		return false
	}
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	mapID := m.world.MapTemplateID()
	m.keepMounted = keepMounted

	if m.router == nil || !m.router.Known(mapID) {
		return m.goDirect(now, current, destination, "no_terrain")
	}
	// Nắn đích về ô đi được trước: toạ độ đội trưởng do server báo có thể rơi
	// đúng vào ô mà lưới địa hình coi là vật cản, và gửi lệnh đi vào tường thì
	// server chỉ cho nhân vật đứng chết tại chỗ.
	target := destination
	if fixed, ok := m.router.NearestWalkable(mapID, destination); ok {
		target = fixed
	}

	route, err := m.router.Route(mapID, current, target)
	if err != nil {
		m.pathsFail++
		return m.goDirect(now, current, target, err.Error())
	}
	if len(route.Legs) == 0 {
		// Đích rơi đúng ô bot đang đứng: đã tới nơi, không có gì để gửi.
		return false
	}

	m.pathsFound++
	m.path = route.Legs
	m.legIndex = 0
	m.goal = route.Legs[len(route.Legs)-1]
	m.hasGoal = true
	m.log.Event("MOVE_PLAN",
		"map_id", mapID,
		"from_x", current.X, "from_y", current.Y,
		"to_x", m.goal.X, "to_y", m.goal.Y,
		"legs", len(route.Legs),
		"bus_hops", route.BusHops,
		"cells", route.GridCells,
		"expanded", route.Expanded,
		"repaired_goal", route.RepairedGoal)
	m.beginJourney(now)
	return true
}

// goDirect là đường lui khi không có dữ liệu địa hình: bắn thẳng tới đích, cắt
// thành nhiều chặng ngắn hơn ngưỡng server chấp nhận.
//
// Không né được vật cản, nên chỉ dùng khi đã hết cách. Log ghi rõ lý do để lúc
// chạy thật nhìn log là biết ngay map nào đang thiếu dữ liệu.
func (m *Mover) goDirect(now time.Time, from, destination mapdata.Point, reason string) bool {
	const directLegLimit = float64(gsmove.MaxMoveDistance - 1000)
	distance := mapdata.Distance(from, destination)
	if distance < 1 {
		return false
	}
	legCount := int(math.Ceil(distance / directLegLimit))
	path := make([]mapdata.Point, 0, legCount)
	for leg := 1; leg <= legCount; leg++ {
		ratio := float64(leg) / float64(legCount)
		path = append(path, mapdata.Point{
			X: from.X + int32(float64(destination.X-from.X)*ratio),
			Y: from.Y + int32(float64(destination.Y-from.Y)*ratio),
		})
	}
	m.directRuns++
	m.path = path
	m.legIndex = 0
	m.goal = destination
	m.hasGoal = true
	m.log.Event("MOVE_DIRECT",
		"reason", reason,
		"map_id", m.world.MapTemplateID(),
		"to_x", destination.X, "to_y", destination.Y,
		"legs", len(path))
	m.beginJourney(now)
	return true
}

// beginJourney lên ngựa trước khi xuất phát.
func (m *Mover) beginJourney(now time.Time) {
	if !m.config.EnableMount || m.mounted || m.mountUnavailable {
		m.state = stateMoving
		m.sendLeg(now)
		return
	}
	// Vừa gửi lệnh lên ngựa xong (ví dụ ngay sau khi dịch chuyển sang map mới)
	// thì chỉ chờ nốt, không gửi lại.
	if !m.mountRequestedAt.IsZero() && now.Sub(m.mountRequestedAt) < m.config.MountWait {
		m.state = stateMounting
		m.nextAction = m.mountRequestedAt.Add(m.config.MountWait)
		return
	}
	if err := m.send.Send(gsmove.BuildRide(true)); err != nil {
		m.log.Error("MOUNT_SEND_FAIL", "error", err)
		m.state = stateMoving
		m.sendLeg(now)
		return
	}
	m.mountRequestedAt = now
	m.log.Event("MOUNT_REQUEST", "ride", true)
	m.state = stateMounting
	// Chờ ngắn để server kịp gửi s2c_itemride xác nhận.
	m.nextAction = now.Add(m.config.MountWait)
}

// continueAfterMount xuất phát sau khi đã chờ xác nhận lên ngựa.
//
// Nếu server không xác nhận, gần như chắc chắn là nhân vật chưa mặc ngựa ở ô
// trang bị: KPlayer::DoRideHorse thoát ngay và không phản hồi gì. Trường hợp đó
// vẫn đi bộ tiếp chứ không đứng chờ mãi.
func (m *Mover) continueAfterMount(now time.Time) {
	if now.Before(m.nextAction) {
		return
	}
	if !m.mounted {
		m.mountUnavailable = true
		m.log.Event("MOUNT_UNAVAILABLE", "reason", "no_confirm_from_server", "hint", "nhân vật có thể chưa mặc ngựa")
	}
	m.state = stateMoving
	m.sendLeg(now)
}

// EnsureMounted gửi lệnh lên ngựa mà không cần có đích, dùng ngay khi vừa dịch
// chuyển sang map mới để bot xuất phát là đã ở trên lưng ngựa.
func (m *Mover) EnsureMounted(now time.Time) {
	if !m.config.EnableMount || m.mounted || m.mountUnavailable || m.state != stateIdle {
		return
	}
	if !m.mountRequestedAt.IsZero() && now.Sub(m.mountRequestedAt) < m.config.MountWait {
		return
	}
	if err := m.send.Send(gsmove.BuildRide(true)); err != nil {
		m.log.Error("MOUNT_SEND_FAIL", "error", err)
		return
	}
	m.mountRequestedAt = now
	m.log.Event("MOUNT_REQUEST", "ride", true, "reason", "chuẩn bị bám theo")
}

// sendLeg gửi lệnh đi chặng hiện tại.
//
// Quy ước nOrg lấy từ client thật (KNpc::ClientGotoPos): đang đứng thì gửi 0,0;
// đang đi dở mà nối chặng thì gửi vị trí hiện tại để server nối tiếp đường đi.
func (m *Mover) sendLeg(now time.Time) {
	if m.legIndex >= len(m.path) {
		m.finishJourney(now)
		return
	}
	target := m.path[m.legIndex]
	var originX, originY int32
	if m.legIndex > 0 {
		if self, ok := m.world.Self(); ok {
			originX, originY = self.Position.X, self.Position.Y
		}
	}
	if err := m.send.Send(gsmove.BuildRun(originX, originY, target.X, target.Y)); err != nil {
		m.log.Error("MOVE_SEND_FAIL", "error", err)
		m.rest(now, "send_fail")
		return
	}
	m.legsSent++
	m.legSentAt = now
	m.lastSample = now
	if self, ok := m.world.Self(); ok {
		m.lastSeen = self.Position
	}
	m.sameCount = 0
	m.noteRegion(now, target)
	m.log.Debug("MOVE_LEG_SENT",
		"leg", m.legIndex+1, "of", len(m.path),
		"x", target.X, "y", target.Y,
		"origin_x", originX, "origin_y", originY)
}

// advance kiểm tra đã đi hết chặng chưa và chuyển sang chặng kế tiếp.
func (m *Mover) advance(now time.Time, self gsworld.Entity) {
	if m.legIndex >= len(m.path) {
		m.finishJourney(now)
		return
	}
	target := m.path[m.legIndex]
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if mapdata.Distance(current, target) <= m.config.ArriveRadius {
		m.legIndex++
		m.sendLeg(now)
		return
	}

	// Phát hiện kẹt: vị trí không đổi qua nhiều lần đọc, hoặc quá thời gian.
	if now.Sub(m.lastSample) >= time.Second {
		m.lastSample = now
		if self.Position == m.lastSeen {
			m.sameCount++
		} else {
			m.sameCount = 0
			m.lastSeen = self.Position
		}
	}
	if m.sameCount >= m.config.StuckSamples || now.Sub(m.legSentAt) > m.config.LegTimeout {
		m.stuckCount++
		m.log.Event("MOVE_STUCK",
			"leg", m.legIndex+1, "of", len(m.path),
			"x", current.X, "y", current.Y,
			"target_x", target.X, "target_y", target.Y,
			"waited_s", int(now.Sub(m.legSentAt).Seconds()))
		m.rest(now, "stuck")
	}
}

// finishJourney kết thúc hành trình khi đã đi hết mọi chặng.
func (m *Mover) finishJourney(now time.Time) {
	m.log.Event("MOVE_ARRIVED", "legs", len(m.path), "legs_total_sent", m.legsSent)
	if !m.keepMounted {
		m.dismount()
	}
	m.rest(now, "arrived")
}

// dismount gửi lệnh xuống ngựa.
func (m *Mover) dismount() {
	if !m.config.EnableMount || !m.mounted {
		return
	}
	if err := m.send.Send(gsmove.BuildRide(false)); err != nil {
		m.log.Error("MOUNT_SEND_FAIL", "ride", false, "error", err)
		return
	}
	m.log.Event("MOUNT_REQUEST", "ride", false)
}

// rest chuyển sang trạng thái nghỉ với thời gian ngẫu nhiên.
func (m *Mover) rest(now time.Time, reason string) {
	m.state = stateIdle
	m.path = nil
	m.legIndex = 0
	m.hasGoal = false
	delay := randomDuration(m.random, m.config.IdleMin, m.config.IdleMax)
	m.nextAction = now.Add(delay)
	m.log.Debug("MOVE_REST", "reason", reason, "seconds", int(delay.Seconds()))
}

// Stop dừng hành trình ngay và cho phép nhận lệnh mới ở nhịp kế tiếp. Khác rest
// ở chỗ không hẹn giờ nghỉ, dùng khi có việc gấp hơn (đội trưởng vừa đổi map).
func (m *Mover) Stop(now time.Time, reason string) {
	if m.state == stateIdle && len(m.path) == 0 {
		return
	}
	m.state = stateIdle
	m.path = nil
	m.legIndex = 0
	m.sameCount = 0
	m.hasGoal = false
	m.nextAction = now
	m.log.Debug("MOVE_STOP", "reason", reason)
}

// Reset xoá đường đi thuộc về map cũ và quên luôn trạng thái ngựa: server tự
// cho xuống ngựa khi dịch chuyển, nên tin vào cờ cũ là sai.
func (m *Mover) Reset(now time.Time, reason string) {
	m.Stop(now, reason)
	m.mounted = false
	m.mountRequestedAt = time.Time{}
	m.nextAction = now
}

// Busy cho biết bot có đang trên đường đi hay không.
func (m *Mover) Busy() bool { return m.state != stateIdle }

// Mounted cho biết server đã xác nhận bot đang cưỡi ngựa hay chưa.
func (m *Mover) Mounted() bool { return m.mounted }

// Goal trả về đích của hành trình đang chạy.
func (m *Mover) Goal() (mapdata.Point, bool) { return m.goal, m.hasGoal }

// Stats trả về các bộ đếm để in ra định kỳ, phục vụ đo tải thật.
func (m *Mover) Stats() (legs, stuck, paths, failures, direct, regions int) {
	return m.legsSent, m.stuckCount, m.pathsFound, m.pathsFail, m.directRuns, len(m.visitedRegions)
}

// regionBudgetAvailable kiểm tra còn ngân sách bước vào region mới hay không.
//
// Mỗi lần bot vào một region mới, server phải kích hoạt region đó và 8 region
// kề, khiến toàn bộ NPC trong đó tick mỗi khung hình. Đây là chi phí lớn nhất
// mà việc di chuyển gây ra, lớn hơn nhiều so với bản thân gói tin.
//
// Ngân sách CHỈ áp cho chế độ đi lang thang. Bám theo đội trưởng là việc do
// người chơi thật kéo đi, chặn nó lại chỉ làm bot rớt đội chứ không giảm tải:
// region đó dù sao cũng đã bị người chơi thật đánh thức.
func (m *Mover) regionBudgetAvailable(now time.Time) bool {
	if m.config.MaxNewRegionsPerMinute <= 0 {
		return true
	}
	if now.Sub(m.regionWindowStart) >= time.Minute {
		m.regionWindowStart = now
		m.regionsThisWindow = 0
	}
	return m.regionsThisWindow < m.config.MaxNewRegionsPerMinute
}

// noteRegion ghi nhận region của đích chặng vào ngân sách nếu đó là region mới.
func (m *Mover) noteRegion(now time.Time, target mapdata.Point) {
	index := mapdata.PointToRegion(target)
	if m.visitedRegions[index] {
		return
	}
	m.visitedRegions[index] = true
	if now.Sub(m.regionWindowStart) >= time.Minute {
		m.regionWindowStart = now
		m.regionsThisWindow = 0
	}
	m.regionsThisWindow++
	m.log.Debug("MOVE_NEW_REGION", "region_x", index.X, "region_y", index.Y, "in_window", m.regionsThisWindow)
}

package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsdialog"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// travelPhase là bước hiện tại của chuyến đi Dương Châu.
type travelPhase int

const (
	travelIdle       travelPhase = iota
	travelToDriver               // đi tới chỗ Xa Phu
	travelOpenDriver             // đã gửi gói mở hộp thoại, chờ hộp thoại
	travelWaitMap                // đã chọn Dương Châu, chờ server đổi map
	travelToEnvoy                // đã ở map đích, đi tới chỗ NPC Đặc sứ
	travelArrived                // đã đứng đúng chỗ
)

func (phase travelPhase) name() string {
	switch phase {
	case travelToDriver:
		return "to_driver"
	case travelOpenDriver:
		return "open_driver"
	case travelWaitMap:
		return "wait_map"
	case travelToEnvoy:
		return "to_envoy"
	case travelArrived:
		return "arrived"
	}
	return "idle"
}

// Traveler đưa một bot tới đứng cạnh NPC Đặc sứ Võ Lâm Minh Chủ ở Dương Châu.
//
// Mỗi thành viên nghi thức tự dùng Vô Hạn Truyền Tống Phù. Cách này không phụ
// thuộc follow/QianKun của đội thường và tránh kéo cả đàn qua Xa Phu.
type Traveler struct {
	config    Config
	log       *botlog.Logger
	send      Sender
	world     *gsworld.World
	inventory *gsitem.Inventory
	mover     *Mover
	granter   ItemGranter
	role      string

	phase                   travelPhase
	phaseSince              time.Time
	targetMapID             int32
	waitMode                string
	talismanMissingSince    time.Time
	lastTalismanMissingLog  time.Time
	lastTalismanGrant       time.Time
	talismanGrantRequestID  string
	driverID                uint32
	attempts                int
	lastSendError           error
	pendingSelectPacket     []byte
	pendingSelectOption     int
	pendingSelectText       string
	pendingSelectDeadline   time.Time
	pendingSelectThrottleAt time.Time
	// Missing driver syncs used to produce one line per behavior tick. Keep the
	// diagnostic useful without flooding the console while the bot walks there.
	lastDriverMissingLog time.Time
	// lastEnvoyUnreachableLog giãn cách log khi cả ô riêng lẫn tâm điểm hẹn đều
	// không có đường đi.
	lastEnvoyUnreachableLog time.Time
	// slot quyết định chỗ đứng riêng quanh NPC để nhiều bot không chồng hình.
	slot int
	// [FIX_TRAVEL_BACKOFF 2026-09-04] Mốc không được niệm phù tiếp theo sau một
	// cú ORG_TRAVEL_MAP_TIMEOUT. Xem tryUnlimitedTeleport.
	nextTeleportAt time.Time

	// [FIX_TALISMAN_FIGHT_OFF 2026-09-04] Cổng hạ cờ chiến đấu trước khi niệm
	// Truyền Tống Phù. Xem teleportFightStateGate ở pk_transport.go.
	fightState teleportFightStateGate

	// [FIX_BHD_TRANSPORT_TRAP 2026-09-07] "Lượt Bạch Hổ Đường có đang chạy
	// không". Nil nghĩa là chưa nối — coi như KHÔNG chạy. Xem TickTo.
	baiHuTangRunActive func() bool
}

// SetBaiHuTangRunActive nối câu hỏi "lượt Bạch Hổ Đường có đang chạy không" vào
// Traveler. Bot gọi một lần lúc dựng, sau khi cả hai đã có.
func (t *Traveler) SetBaiHuTangRunActive(active func() bool) {
	if t != nil {
		t.baiHuTangRunActive = active
	}
}

// NewTraveler tạo bộ điều khiển chuyến đi.
func NewTraveler(config Config, log *botlog.Logger, send Sender, world *gsworld.World,
	inventory *gsitem.Inventory, mover *Mover, granter ItemGranter, role string) *Traveler {
	return &Traveler{config: config, log: log, send: send, world: world,
		inventory: inventory, mover: mover, granter: granter, role: role, slot: config.SpreadSlot}
}

// ownsJourney cho biết chuyến đi mà Mover đang chạy có phải do Traveler mở hay
// không. Chỉ hai pha dưới đây gọi Mover.GoTo; mọi pha khác thì chân đang phục vụ
// một controller khác.
func (t *Traveler) ownsJourney() bool {
	if t == nil {
		return false
	}
	return t.phase == travelToDriver || t.phase == travelToEnvoy
}

// Arrived cho biết bot đã đứng đúng chỗ tập kết chưa.
func (t *Traveler) Arrived() bool { return t.phase == travelArrived }

// Phase trả về tên bước hiện tại, dùng cho log.
func (t *Traveler) Phase() string { return t.phase.name() }

func (t *Traveler) TakeSendError() error {
	if t == nil {
		return nil
	}
	err := t.lastSendError
	t.lastSendError = nil
	return err
}

// Reset đưa chuyến đi về trạng thái chưa bắt đầu.
func (t *Traveler) Reset(now time.Time, reason string) {
	t.lastSendError = nil
	t.clearPendingDestinationSelect()
	t.setPhase(now, travelIdle, reason)
	t.targetMapID = 0
	t.waitMode = ""
	t.talismanMissingSince = time.Time{}
	t.lastTalismanMissingLog = time.Time{}
	t.talismanGrantRequestID = ""
	t.driverID = 0
	t.attempts = 0
	t.lastDriverMissingLog = time.Time{}
}

// Tick chạy một nhịp của chuyến đi. Trả về true khi Traveler đang giữ quyền
// điều khiển di chuyển.
func (t *Traveler) Tick(now time.Time) bool {
	return t.TickTo(now, t.config.OrganizationMapID)
}

// TickTo travels to organization maps through the unlimited teleport talisman.
// A timeout retries the talisman; it never sends these bots back to Xa Phu.
func (t *Traveler) TickTo(now time.Time, targetMapID int32) bool {
	// [FIX_BHD_TRANSPORT_TRAP 2026-09-07] Cấm phương tiện trong Bạch Hổ Đường
	// CHỈ áp khi lượt còn đang chạy — hết lượt mà vẫn cấm là giam người.
	//
	// Bản cũ chặn theo MAP: đứng trên bản đồ Bạch Hổ Đường là mọi chuyến đều bị
	// nuốt, và nuốt IM LẶNG (trả true, không đặt lastSendError). Nơi gọi đọc
	// "không lỗi, chưa tới đích" thành WAITING_RECEIPT rồi giữ làn vô hạn.
	//
	// Đo trên log 2026-09-07 (bot dừng lúc 22:31): 54 nhân vật ở map 225 "Đại
	// điện" từ 21:52 tới hết phiên, 0 dòng WORLD_MAP_CHANGED from_map_id=225.
	// RETURN_TO_HOME_MAP của 8 nhân vật đứng READY với progress_age_ms
	// 1.698.332 (28 phút) và steps_top RETURN_TO_HOME_MAP:54 — tức CÓ chạy,
	// chỉ là mỗi bước đều bị nuốt ở đây. USE_QIANKUN_TALISMAN cũng kẹt READY
	// 18 phút với task_wake_reason=team_leader_on_different_map.
	//
	// Đường ra đúng đắn vẫn là xa phu của hoạt động (FUTURE_BHD_EXIT, ưu tiên
	// 2350) và nó không đi qua Traveler. Nới cổng này là ĐÁY: khi lượt đã hết
	// mà xa phu vì lý do nào đó không đưa được ra, các làn thường ít nhất còn
	// được thử và còn báo lỗi để watchdog nhìn thấy.
	if t.world != nil && baiHuTangMap(t.world.MapTemplateID()) &&
		t.baiHuTangRunActive != nil && t.baiHuTangRunActive() {
		if t.phase != travelIdle || t.targetMapID != 0 || len(t.pendingSelectPacket) != 0 {
			t.Reset(now, "bhd_transport_restricted")
		}
		return true
	}
	if targetMapID <= 0 {
		t.lastSendError = fmt.Errorf("organization travel target map id must be positive")
		return true
	}
	if t.targetMapID != targetMapID {
		t.Reset(now, "destination_changed")
		t.targetMapID = targetMapID
		// [FIX_TRAVEL_BACKOFF 2026-09-04] Chuyến MỚI thì không mang theo phạt
		// chờ của chuyến cũ — phạt chỉ áp cho việc niệm lại CÙNG một đích.
		t.nextTeleportAt = time.Time{}
	}
	if t.flushPendingDestinationSelect(now) {
		return true
	}
	self, known := t.world.Self()
	if !known {
		return true // giữ quyền, chờ biết mình đang ở đâu
	}
	selfPoint := mapdata.Point{X: self.Position.X, Y: self.Position.Y}

	// Đã ở map đích rồi thì mọi bước liên quan tới Xa Phu đều thừa. Kiểm điều này
	// TRƯỚC mọi bước khác để một cú dịch chuyển bằng Càn Khôn Phù cũng được nhận ra.
	if t.world.MapTemplateID() == t.targetMapID {
		// The rally gate is about reaching the destination map, not the later
		// staging coordinate. Release the per-role transport claim immediately so
		// the next controller pass cannot remain queued behind a stale request.
		ProcessRally().ClearRequest(t.role)
		if t.targetMapID == t.config.OrganizationMapID {
			return t.tickAtDestination(now, selfPoint)
		}
		if t.phase != travelArrived {
			// Cắt chân đúng MỘT lần, và chỉ khi chuyến đang chạy là chuyến do
			// chính Traveler mở.
			//
			// Bản cũ gọi Stop vô điều kiện ở đây, mỗi nhịp một lần. Mà TickTo được
			// gọi lại ở MỌI bước của tuyến luyện cấp — TrainingController.
			// stepMoveRoute gọi nó để đồng bộ Traveler với lần đổi map, kể cả khi
			// nhân vật đã đứng sẵn trên map bãi. Hệ quả: chuyến đi tới chỗ đứng
			// luyện công bị chính dòng này giết ở mỗi nhịp, rồi nhịp sau
			// stepMoveRoute thấy Mover rảnh nên lập đường mới và gửi lại lệnh lên
			// ngựa. Đó đúng là "tới điểm giao nhau tìm tiếp tuyến đường thì đội
			// trưởng lại xuống ngựa check state".
			//
			// Đo trên log 27/08/2026: FUTURE_TRAIN_MOVE_ROUTE có 178 dòng MOVE_PLAN
			// và 80 dòng MOVE_STOP reason=organization_map_reached — gần một nửa số
			// chuyến bị cắt trước khi tới nơi. Vết rõ nhất là đội trưởng TâyĐộc lúc
			// 16:16: MOVE_PLAN -> MOUNT_REQUEST ride=true -> MOUNT_STATE mounted=true
			// -> MOVE_STOP organization_map_reached, cả chu kỳ gọn trong 0,67 giây và
			// lặp lại liên tục, kết thúc bằng MOVE_LEASE_STALLED stall_ms=210877
			// mover_state=mounting.
			//
			// Traveler chỉ sở hữu chuyến đi khi CHÍNH nó vừa gọi GoTo — tức đang đi
			// tới Xa Phu hoặc tới NPC hẹn. Ngoài hai pha đó, chân thuộc về controller
			// khác và Traveler không có quyền cắt.
			if t.ownsJourney() && t.mover.Busy() {
				t.mover.Stop(now, "organization_map_reached")
			}
			t.setPhase(now, travelArrived, "map_reached")
			t.log.Event("ORG_TRAVEL_ARRIVED", "map_id", t.world.MapTemplateID(),
				"x", selfPoint.X, "y", selfPoint.Y, "mode", t.waitMode)
		}
		return true
	}

	switch t.phase {
	case travelWaitMap:
		if now.Sub(t.phaseSince) <= t.config.OrganizationTravelStepTimeout {
			return true
		}
		t.log.Event("ORG_TRAVEL_MAP_TIMEOUT", "map_id", t.world.MapTemplateID(),
			"target_map_id", t.targetMapID, "mode", t.waitMode)
		t.attempts++
		// [FIX_TRAVEL_BACKOFF 2026-09-04] Nhịp lùi nhân đôi theo số lần hụt
		// (20 s → 40 → 80 → trần 120 s). Xem tryUnlimitedTeleport.
		shift := t.attempts - 1
		if shift > 3 {
			shift = 3
		}
		backoff := t.config.OrganizationTravelStepTimeout << uint(shift)
		if backoff <= 0 || backoff > 120*time.Second {
			backoff = 120 * time.Second
		}
		t.nextTeleportAt = now.Add(backoff)
		t.waitMode = ""
		t.setPhase(now, travelIdle, "map_timeout")

	case travelOpenDriver:
		if now.Sub(t.phaseSince) <= t.config.OrganizationTravelStepTimeout {
			return true
		}
		t.attempts++
		t.log.Event("ORG_TRAVEL_DIALOG_TIMEOUT", "attempts", t.attempts, "driver_id", t.driverID)
		t.setPhase(now, travelIdle, "dialog_timeout")
		return true
	}

	if t.tryUnlimitedTeleport(now) {
		return true
	}
	if t.targetMapID != t.config.OrganizationMapID {
		// Arbitrary dispersal maps have no stable driver dialog route. A direct
		// send timeout returns here and retries under the enclosing FSM timeout.
		return true
	}

	// Tìm Xa Phu gần nhất trong tầm nhìn. NPC là đối tượng tĩnh nên chỉ cần một
	// lần đồng bộ đầy đủ là biết; không hard-code dwID vì id đó đổi mỗi lần
	// server dựng lại thế giới.
	driver, found := t.world.NearestByTemplate(t.config.OrganizationDriverTemplateID, self.Position)
	if !found {
		t.seekDriver(now, selfPoint)
		return true
	}
	t.lastDriverMissingLog = time.Time{}

	driverPoint := mapdata.Point{X: driver.Position.X, Y: driver.Position.Y}
	distance := mapdata.Distance(selfPoint, driverPoint)
	if distance > gsdialog.InteractRadius {
		if !t.mover.Busy() {
			t.setPhase(now, travelToDriver, "walk_to_driver")
			t.mover.GoTo(now, driverPoint, true)
		}
		return true
	}
	if t.mover.Busy() {
		// Hộp thoại NPC không mở được khi nhân vật còn đang chạy dở một chặng.
		t.mover.Stop(now, "at_driver")
	}
	if err := t.send.Send(gsdialog.BuildOpen(driver.ID)); err != nil {
		if SendThrottled(err) {
			return true
		}
		t.log.Error("ORG_TRAVEL_OPEN_FAIL", "driver_id", driver.ID, "error", err)
		t.lastSendError = err
		return true
	}
	t.driverID = driver.ID
	t.setPhase(now, travelOpenDriver, "dialog_sent")
	t.log.Event("ORG_TRAVEL_DRIVER_OPENED",
		"driver_id", driver.ID, "template", driver.TemplateID, "distance", int(distance))
	return true
}

func (t *Traveler) tryUnlimitedTeleport(now time.Time) bool {
	// [FIX_TRAVEL_BACKOFF 2026-09-04] Vừa timeout thì nhịn một quãng nhân đôi
	// theo số lần hụt (20 s → trần 120 s) trước khi niệm lại.
	//
	// Bản cũ: ORG_TRAVEL_MAP_TIMEOUT xong là setPhase(travelIdle) rồi nhịp kế
	// tiếp niệm lại NGAY — với bot đứng trong trạng thái chiến đấu (script niệm
	// 10 giây rồi huỷ) thì đó là một dòng gói phù + một dòng timeout lặp đều
	// đặn không bao giờ đạt được gì. Đo 03/09/2026: 2 bot bị 12 và 6 lần
	// TELEPORT_TIMEOUT, 1 bot lắc bãi↔thị trấn 10 lần/9 phút.
	if !t.nextTeleportAt.IsZero() {
		if now.Before(t.nextTeleportAt) {
			return false
		}
		t.nextTeleportAt = time.Time{}
	}
	// [FIX_TALISMAN_FIGHT_OFF 2026-09-04] Truyền Tống Phù vô hạn đi qua đúng cơ
	// chế của Càn Khôn Phù: item/class/chuansongfu.lua nTime = 5 giây, cùng bảng
	// tbEvent huỷ (emEVENT_MOVE/ATTACK/ATTACKED/CHANGEFIGHTSTATE…), và cũng đi
	// TỨC THÌ khi nFightState == 0. Vòng trước chỉ gắn cổng cho home_return và
	// task_adapters nên đường này vẫn niệm giữa lúc đang đánh rồi ăn
	// ORG_TRAVEL_MAP_TIMEOUT — 2 bot bị 12 và 6 lần TELEPORT_TIMEOUT trên log
	// 03/09/2026. Cùng một hàm quyết định với Bot, không phải bản sao.
	if t.fightState.blocks(now, t.world, t.send, t.log, true, "org_travel") {
		return true
	}
	if t.inventory == nil {
		return t.waitForTalisman(now)
	}
	if _, found := t.inventory.Find(gsitem.UnlimitedTeleport195, gsitem.UnlimitedTeleport235); !found {
		return t.waitForTalisman(now)
	}
	t.talismanMissingSince = time.Time{}
	t.talismanGrantRequestID = ""
	packet, err := gsscript.BuildUseUnlimitedTrans(t.targetMapID)
	if err != nil {
		t.lastSendError = err
		return true
	}
	if err := t.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return true
		}
		t.log.Error("ORG_TRAVEL_TALISMAN_SEND_FAIL", "target_map_id", t.targetMapID, "error", err)
		t.lastSendError = err
		return true
	}
	t.waitMode = "talisman"
	t.setPhase(now, travelWaitMap, "talisman_sent")
	t.log.Event("ORG_TRAVEL_TALISMAN_SENT", "target_map_id", t.targetMapID)
	return true
}

func (t *Traveler) waitForTalisman(now time.Time) bool {
	if t.talismanMissingSince.IsZero() {
		t.talismanMissingSince = now
	}
	t.requestUnlimitedTalisman(now)
	if now.Sub(t.talismanMissingSince) < t.config.OrganizationTravelStepTimeout {
		return true
	}
	if t.lastTalismanMissingLog.IsZero() || now.Sub(t.lastTalismanMissingLog) >= 30*time.Second {
		t.lastTalismanMissingLog = now
		if t.talismanGrantRequestID != "" {
			t.log.Event("ORG_TRAVEL_TALISMAN_PENDING", "target_map_id", t.targetMapID,
				"request", t.talismanGrantRequestID)
		} else {
			t.log.Event("ORG_TRAVEL_TALISMAN_MISSING", "target_map_id", t.targetMapID)
			t.lastSendError = fmt.Errorf("unlimited teleport talisman missing for map %d", t.targetMapID)
		}
	}
	return true
}

func (t *Traveler) requestUnlimitedTalisman(now time.Time) {
	if t.granter == nil || strings.TrimSpace(t.role) == "" {
		return
	}
	cooldown := t.config.GrantCooldown
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	if !t.lastTalismanGrant.IsZero() && now.Sub(t.lastTalismanGrant) < cooldown {
		return
	}
	t.lastTalismanGrant = now
	template := grantqueue.Template{
		Genre:      int(gsitem.UnlimitedTeleport235.Genre),
		Detail:     int(gsitem.UnlimitedTeleport235.Detail),
		Particular: int(gsitem.UnlimitedTeleport235.Particular),
		Level:      int(gsitem.UnlimitedTeleport235.Level),
	}
	requestID, err := t.granter.RequestItem(t.role, template, 1, now)
	if err != nil {
		t.lastSendError = fmt.Errorf("request unlimited teleport talisman: %w", err)
		t.log.Error("ORG_TRAVEL_TALISMAN_GRANT_FAIL", "target_map_id", t.targetMapID, "error", err)
		return
	}
	t.talismanGrantRequestID = requestID
	t.log.Event("ORG_TRAVEL_TALISMAN_GRANT_REQUESTED",
		"target_map_id", t.targetMapID, "request", requestID, "item", template.String())
}

// seekDriver walks to a static Xa Phu spawn from the server's map_info data.
// The NPC's runtime id is still resolved from world sync before interaction;
// the static point only gets the bot close enough for that sync to arrive.
func (t *Traveler) seekDriver(now time.Time, selfPoint mapdata.Point) {
	mapID := t.world.MapTemplateID()
	target, known := nearestOrganizationDriverSpot(
		t.config.OrganizationDriverSpots, mapID, t.config.OrganizationDriverTemplateID, selfPoint)
	if !known {
		t.logDriverMissing(now, mapID, mapdata.Point{}, false)
		t.mover.Wander(now)
		return
	}

	if mapdata.Distance(selfPoint, target) <= t.config.ArriveRadius {
		if t.mover.Busy() {
			t.mover.Stop(now, "at_driver_spawn")
		}
		t.logDriverMissing(now, mapID, target, true)
		return
	}
	if t.mover.Busy() {
		return
	}
	if t.mover.GoTo(now, target, true) {
		t.setPhase(now, travelToDriver, "seek_driver_spawn")
		t.log.Debug("ORG_TRAVEL_DRIVER_SEEK",
			"template", t.config.OrganizationDriverTemplateID,
			"map_id", mapID,
			"x", target.X,
			"y", target.Y)
		return
	}

	// No route was available. Wait instead of falling back to random movement;
	// another full NPC sync may still resolve the runtime id.
	t.logDriverMissing(now, mapID, target, true)
}

func (t *Traveler) logDriverMissing(now time.Time, mapID int32, target mapdata.Point, hasTarget bool) {
	const interval = 30 * time.Second
	if !t.lastDriverMissingLog.IsZero() && now.Sub(t.lastDriverMissingLog) < interval {
		return
	}
	t.lastDriverMissingLog = now
	if hasTarget {
		t.log.Debug("ORG_TRAVEL_DRIVER_NOT_VISIBLE",
			"template", t.config.OrganizationDriverTemplateID,
			"map_id", mapID,
			"waiting_at_x", target.X,
			"waiting_at_y", target.Y)
		return
	}
	t.log.Debug("ORG_TRAVEL_DRIVER_NOT_VISIBLE",
		"template", t.config.OrganizationDriverTemplateID,
		"map_id", mapID,
		"reason", "no_static_spawn")
}

// envoyGatherRadius là bán kính coi như "đã tập kết ở chỗ Đặc sứ" khi không định
// tuyến được tới đúng ô riêng của mình.
//
// Phải nhỏ hơn organization.Config.EnvoyRadius (800 MPS) — đó mới là điều kiện
// THẬT mà FSM tộc/bang dùng để chốt partyAtEnvoy. 640 phủ trọn vành đứng rộng
// nhất (envoySlotRingCount=4 vòng x envoySlotSpacing=120 = 480 MPS) và vẫn còn
// dư biên an toàn.
const envoyGatherRadius = 640.0

const (
	// envoySlotSpacing là khoảng cách MPS giữa hai chỗ đứng CẠNH NHAU quanh NPC
	// Đặc sứ. Lấy đúng bậc của HangoutSpacing (120) vì đó là khoảng cách đã được
	// dùng cho chỗ đỗ ở Thủ Khố và không làm nhân vật chồng hình.
	//
	// Bản trước rải 64 chỗ trên một vòng bán kính 96, tức 2*pi*96/64 = 9,4 MPS
	// giữa hai chỗ — nhỏ hơn thân nhân vật cả chục lần, nên cả đám tộc trưởng
	// đứng đè lên nhau ở Dương Châu đúng như quan sát của đợt phase14.
	envoySlotSpacing = 120.0
	// envoySlotCount là số chỗ đứng riêng biệt. 49 KHÔNG phải số làm tròn: STT của
	// 24 tộc trưởng trong catalog đều đồng dư 1 theo modulo 6 (1, 7, 13, 19, 25,
	// 31, 253, 259, ...), nên mọi modulo là bội của 6 sẽ dồn họ vào chung một chỗ.
	// 49 là modulo nhỏ nhất từ 12 trở lên mà 24 tộc trưởng không ai trùng ai.
	//
	// 49 chỗ nằm gọn trong vòng lục giác thứ 4 (vòng r có 6r chỗ, tổng tới vòng 4
	// là 60), nên bán kính lớn nhất là 4 x 120 = 480 MPS.
	envoySlotCount = 49
)

// tickAtDestination xử lý phần sau khi đã ở Dương Châu.
func (t *Traveler) tickAtDestination(now time.Time, selfPoint mapdata.Point) bool {
	target := t.envoySlot()
	distance := mapdata.Distance(selfPoint, target)
	if distance <= t.config.ArriveRadius {
		if t.mover.Busy() {
			t.mover.Stop(now, "at_envoy")
		}
		if t.phase != travelArrived {
			t.setPhase(now, travelArrived, "at_envoy")
			t.log.Event("ORG_TRAVEL_ARRIVED",
				"map_id", t.world.MapTemplateID(), "x", selfPoint.X, "y", selfPoint.Y)
		}
		return true
	}
	if t.phase != travelToEnvoy {
		t.setPhase(now, travelToEnvoy, "walk_to_envoy")
	}
	if t.mover.Busy() {
		return true
	}
	if t.mover.GoTo(now, target, true) {
		return true
	}
	// GoTo vừa từ chối và KHÔNG có gì đang chạy. Mover trả false im lặng khi ô
	// đích sau khi nắn về ô đi được lại chính là ô bot đang đứng (mover.go: "Đích
	// rơi đúng ô bot đang đứng"), trong khi hàm này đo khoảng cách tới điểm CHƯA
	// nắn. Hai bên không bao giờ đồng ý, và vòng lặp cũ bỏ qua giá trị trả về nên
	// cứ thử lại tới khi TravelTimeout (180s) xé đội rồi lập lại từ đầu.
	//
	// Đo 17/08/2026: char_id=4e5d3e672759 (tộc trưởng ThiếtKỵ) lặp đúng chu kỳ 3
	// phút travel_timeout_teardown -> solo_party_ready 11 lần trong 32 phút, phát
	// 2.659 lần "organization_travel_pending/movement_in_progress" mà KHÔNG có
	// một sự kiện MOVE nào. Tộc ThiếtKỵ vì vậy không bao giờ được lập.
	//
	// Đứng rải là để bot không chồng hình, không phải điều kiện nghiệp vụ. Đã ở
	// trong bán kính tập kết thì coi như tới nơi thay vì kẹt vĩnh viễn.
	center := mapdata.Point{X: t.config.OrganizationEnvoyX, Y: t.config.OrganizationEnvoyY}
	if mapdata.Distance(selfPoint, center) <= envoyGatherRadius {
		t.setPhase(now, travelArrived, "envoy_slot_unroutable")
		t.log.Event("ORG_TRAVEL_ARRIVED",
			"map_id", t.world.MapTemplateID(), "x", selfPoint.X, "y", selfPoint.Y,
			"reason", "envoy_slot_unroutable",
			"slot_x", target.X, "slot_y", target.Y,
			"center_distance", int(mapdata.Distance(selfPoint, center)))
		return true
	}
	// Còn ở xa thật: nhắm vào tâm điểm hẹn để ít nhất vào được trong bán kính tập
	// kết, rồi vòng sau mới nắn về ô riêng.
	if t.mover.GoTo(now, center, true) {
		return true
	}
	t.logEnvoyUnreachable(now, selfPoint, target, center)
	return true
}

// logEnvoyUnreachable báo đúng một lần mỗi 30 giây khi cả ô riêng lẫn tâm điểm
// hẹn đều không định tuyến được, để lỗi này không còn im lặng như trước.
//
// Có ghi kèm mốc throttle của Mover. Bản trước không ghi, và đó là lý do 37 dòng
// ORG_TRAVEL_ENVOY_UNREACHABLE của log phase9 bị đọc sai thành "địa hình không có
// đường": thủ phạm thật là giờ nghỉ đi lang thang 45-180 giây, vì rest() hẹn giờ
// bằng chính nextAction mà goTo lại lấy nextAction làm van chặn. Có hai con số này
// trong log thì lần sau phân biệt được ngay hai nguyên nhân.
func (t *Traveler) logEnvoyUnreachable(now time.Time, selfPoint, slot, center mapdata.Point) {
	const interval = 30 * time.Second
	if !t.lastEnvoyUnreachableLog.IsZero() && now.Sub(t.lastEnvoyUnreachableLog) < interval {
		return
	}
	t.lastEnvoyUnreachableLog = now
	throttleFor := 0
	if rest := t.mover.WanderRestUntil(); rest.After(now) {
		throttleFor = int(rest.Sub(now).Seconds())
	}
	t.log.Error("ORG_TRAVEL_ENVOY_UNREACHABLE",
		"map_id", t.world.MapTemplateID(),
		"x", selfPoint.X, "y", selfPoint.Y,
		"slot_x", slot.X, "slot_y", slot.Y,
		"center_x", center.X, "center_y", center.Y,
		"slot_index", t.slot,
		"center_distance", int(mapdata.Distance(selfPoint, center)),
		"mover_state", t.mover.StateName(),
		"mover_throttled_seconds", throttleFor)
}

// envoySlot chia cho mỗi bot một chỗ đứng riêng trên vòng tròn quanh NPC.
//
// Dùng STT thay vì toạ độ ngẫu nhiên: STT liên tục và duy nhất nên hai bot không
// bao giờ chọn trúng cùng một điểm, trong khi ngẫu nhiên trên một vòng tròn nhỏ
// thì trùng chỗ là chuyện thường.
func (t *Traveler) envoySlot() mapdata.Point {
	center := mapdata.Point{X: t.config.OrganizationEnvoyX, Y: t.config.OrganizationEnvoyY}
	if t.slot <= 0 {
		return center
	}
	// Dùng chung phép rải lục giác với chỗ đỗ Thủ Khố và đội hình PT: khoảng cách
	// giữa hai chỗ cạnh nhau bằng đúng envoySlotSpacing ở MỌI vòng, khác hẳn phép
	// chia góc đều trên một vòng tròn cố định (chỗ càng nhiều thì càng sát nhau).
	//
	// Nén STT về envoySlotCount chỗ chứ không dùng thẳng STT: chỉ tộc trưởng và
	// bang chủ mới tới đây (KinPartySize = TongPartySize = 1), nhiều nhất vài
	// chục người cùng lúc, nên một vành rộng 4 vòng là thừa — trong khi dùng
	// thẳng STT 960 sẽ đẩy người ở cuối bảng ra ngoài bán kính tập kết.
	index := (t.slot-1)%envoySlotCount + 1
	offsetX, offsetY := hexOffset(index, envoySlotSpacing)
	target := mapdata.Point{X: center.X + int32(offsetX), Y: center.Y + int32(offsetY)}
	if t.mover != nil && t.mover.router != nil {
		if walkable, ok := t.mover.router.NearestWalkable(t.config.OrganizationMapID, target); ok {
			return walkable
		}
	}
	return target
}

// HandleDialog trả lời hộp thoại của Xa Phu.
//
// Trả về true khi đã xử lý hộp thoại này. Chỉ nhận khi ĐANG chờ đúng nó: một
// hộp thoại khác bị bấm nhầm còn tệ hơn là không bấm.
func (t *Traveler) HandleDialog(script gsitem.UIScript, now time.Time) bool {
	if t.world != nil && baiHuTangMap(t.world.MapTemplateID()) {
		if t.phase != travelIdle || t.targetMapID != 0 || len(t.pendingSelectPacket) != 0 {
			t.Reset(now, "bhd_dialog_rejected")
		}
		return true
	}
	if t.phase != travelOpenDriver || t.targetMapID != t.config.OrganizationMapID {
		return false
	}
	if script.UIID != gsitem.UISelectDialog {
		return false
	}
	// Chọn theo CHỮ chứ không theo chỉ số: chefu.lua dựng danh sách động và chèn
	// thêm mục "Xa Phu chinh chiến" khi đang có chiến trường. matchDialogOption
	// dùng chung với phần khởi tạo nhân vật, và nó từ chối khi có nhiều dòng
	// khớp mập mờ thay vì đoán bừa.
	index, found := matchDialogOption(script.Options, t.config.OrganizationMapName)
	if !found {
		t.log.Event("ORG_TRAVEL_DESTINATION_NOT_FOUND",
			"want", t.config.OrganizationMapName,
			"options", strings.Join(script.Options, "|"))
		t.setPhase(now, travelIdle, "destination_missing")
		return true
	}
	t.pendingSelectPacket = gsitem.BuildSelectUI(int32(index), 0, 0, 0)
	t.pendingSelectOption = index
	t.pendingSelectText = script.Options[index]
	t.pendingSelectDeadline = t.phaseSince.Add(t.config.OrganizationTravelStepTimeout)
	t.flushPendingDestinationSelect(now)
	return true
}

func (t *Traveler) flushPendingDestinationSelect(now time.Time) bool {
	if len(t.pendingSelectPacket) == 0 {
		return false
	}
	if !t.pendingSelectThrottleAt.IsZero() {
		t.pendingSelectThrottleAt = time.Time{}
	}
	if !t.pendingSelectDeadline.IsZero() && now.After(t.pendingSelectDeadline) {
		t.clearPendingDestinationSelect()
		return false
	}
	if err := t.send.Send(t.pendingSelectPacket); err != nil {
		if SendThrottled(err) {
			t.pendingSelectThrottleAt = now
			return true
		}
		t.log.Error("ORG_TRAVEL_SELECT_FAIL", "option", t.pendingSelectOption, "error", err)
		t.lastSendError = err
		t.clearPendingDestinationSelect()
		return false
	}
	option := t.pendingSelectOption
	text := t.pendingSelectText
	t.clearPendingDestinationSelect()
	t.waitMode = "driver"
	t.setPhase(now, travelWaitMap, "destination_selected")
	t.log.Event("ORG_TRAVEL_DESTINATION_SELECTED",
		"option", option, "text", text, "want", t.config.OrganizationMapName)
	return true
}

func (t *Traveler) clearPendingDestinationSelect() {
	t.pendingSelectPacket = nil
	t.pendingSelectOption = 0
	t.pendingSelectText = ""
	t.pendingSelectDeadline = time.Time{}
	t.pendingSelectThrottleAt = time.Time{}
}

// OnMapChanged xử lý thời điểm server vừa chuyển bot sang map khác.
func (t *Traveler) OnMapChanged(now time.Time) {
	t.lastSendError = nil
	if t.phase == travelWaitMap && t.world.MapTemplateID() == t.targetMapID {
		t.log.Event("ORG_TRAVEL_MAP_REACHED", "map_id", t.world.MapTemplateID(), "mode", t.waitMode)
		if t.targetMapID == t.config.OrganizationMapID {
			t.setPhase(now, travelToEnvoy, "map_reached")
		} else {
			t.setPhase(now, travelArrived, "map_reached")
		}
		return
	}
	if t.phase != travelIdle && t.phase != travelArrived {
		t.setPhase(now, travelIdle, "map_changed")
	}
}

func (t *Traveler) setPhase(now time.Time, phase travelPhase, reason string) {
	if phase != travelOpenDriver || t.phase != travelOpenDriver {
		t.clearPendingDestinationSelect()
	}
	if t.phase == phase {
		t.phaseSince = now
		return
	}
	previous := t.phase
	enteredAt := t.phaseSince
	t.phase = phase
	t.phaseSince = now
	logFSMTransition(t.log, "organization_travel", previous.name(), phase.name(), reason,
		now, enteredAt,
		"target_map", t.targetMapID,
		"driver_id", t.driverID,
		"attempts", t.attempts)
}

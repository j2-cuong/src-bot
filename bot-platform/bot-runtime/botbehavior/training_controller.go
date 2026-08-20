package botbehavior

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	trainingMovePriority   = 890
	trainingClearPriority  = 880
	trainingRepeatPriority = 870
	trainingRallyTTL       = 30 * time.Minute
	trainingRallyRefresh   = 10 * time.Minute
	trainingWaitTimeout    = 4 * time.Minute

	// Số lần watchdog training sửa cục bộ liên tiếp trước khi chấp nhận rằng
	// chỉ còn rebuild session mới gỡ được.
	trainingWatchdogReconnectStrikes = 3

	// Khoảng cấp được nhận vào vòng train. Cận trên phải phủ được cấp mà
	// server cấp cho nhân vật mới (playerevent.lua OnFirstLogin: AddLevel về 90),
	// nếu không thì trainingDestinationFor luôn trả false và kéo theo
	// FUTURE_AURA_SELECT + toàn bộ FUTURE_COMBAT_* bị PARK vĩnh viễn.
	trainingMinLevel = 75
	trainingMaxLevel = 119

	// trainingProgressionGrace là hạn chờ chuỗi việc cá nhân trước khi mở cổng
	// luyện cấp bằng mọi giá. Cùng tinh thần với youlongProgressionGrace: sai
	// thứ tự thì chỉ chậm một nhịp, mất hẳn hoạt động thì tệ hơn.
	trainingProgressionGrace = 20 * time.Minute

	// trainingLatchGrace là hạn sống của chốt điểm đến sau lần CUỐI admission
	// còn hợp lệ.
	//
	// Đây là cái đáy của chốt: nhấp nháy do ảnh chụp thì tính bằng phần giây nên
	// chốt luôn còn hiệu lực, còn hỏng thật (rời PT, tộc tan, cấu hình đổi) thì
	// quá mười phút chốt tự nhả và nhân vật lại về thôn được như cũ.
	trainingLatchGrace = 10 * time.Minute
)

type trainingPhase string

const (
	trainingPhaseDisabled  trainingPhase = "disabled"
	trainingPhaseWaiting   trainingPhase = "waiting"
	trainingPhaseTraveling trainingPhase = "traveling"
	trainingPhaseFollowing trainingPhase = "following"
	trainingPhaseActive    trainingPhase = "active"
)

type trainingDestination struct {
	MapID  int32
	Anchor mapdata.Point
}

var level75TrainingDestinations = [...]trainingDestination{
	{MapID: 100, Anchor: mapdata.Point{X: 63136, Y: 106240}},
	{MapID: 101, Anchor: mapdata.Point{X: 51296, Y: 123200}},
	{MapID: 102, Anchor: mapdata.Point{X: 51168, Y: 101088}},
	{MapID: 103, Anchor: mapdata.Point{X: 58656, Y: 124672}},
	{MapID: 104, Anchor: mapdata.Point{X: 50400, Y: 119680}},
	{MapID: 105, Anchor: mapdata.Point{X: 43712, Y: 112032}},
	{MapID: 106, Anchor: mapdata.Point{X: 61344, Y: 105824}},
}

var level85TrainingDestinations = [...]trainingDestination{
	{MapID: 107, Anchor: mapdata.Point{X: 63584, Y: 109280}},
	{MapID: 108, Anchor: mapdata.Point{X: 53440, Y: 102848}},
	{MapID: 109, Anchor: mapdata.Point{X: 61728, Y: 113440}},
	{MapID: 110, Anchor: mapdata.Point{X: 44224, Y: 104928}},
	{MapID: 111, Anchor: mapdata.Point{X: 62592, Y: 113568}},
	{MapID: 112, Anchor: mapdata.Point{X: 61216, Y: 113184}},
	{MapID: 113, Anchor: mapdata.Point{X: 60576, Y: 108256}},
}

var level95TrainingDestinations = [...]trainingDestination{
	{MapID: 114, Anchor: mapdata.Point{X: 61568, Y: 121856}},
	{MapID: 115, Anchor: mapdata.Point{X: 57248, Y: 102752}},
	{MapID: 116, Anchor: mapdata.Point{X: 60448, Y: 122272}},
	{MapID: 117, Anchor: mapdata.Point{X: 56704, Y: 107456}},
	{MapID: 118, Anchor: mapdata.Point{X: 51424, Y: 125120}},
	{MapID: 119, Anchor: mapdata.Point{X: 49504, Y: 119136}},
	{MapID: 120, Anchor: mapdata.Point{X: 57088, Y: 106432}},
	{MapID: 121, Anchor: mapdata.Point{X: 57600, Y: 107168}},
}

var level105TrainingDestinations = [...]trainingDestination{
	{MapID: 122, Anchor: mapdata.Point{X: 57504, Y: 120224}},
	{MapID: 123, Anchor: mapdata.Point{X: 60864, Y: 125120}},
	{MapID: 125, Anchor: mapdata.Point{X: 56000, Y: 123360}},
	{MapID: 126, Anchor: mapdata.Point{X: 48736, Y: 114944}},
	{MapID: 127, Anchor: mapdata.Point{X: 51360, Y: 103264}},
	{MapID: 128, Anchor: mapdata.Point{X: 61920, Y: 108992}},
	{MapID: 129, Anchor: mapdata.Point{X: 60704, Y: 114752}},
}

var level115TrainingDestinations = [...]trainingDestination{
	{MapID: 130, Anchor: mapdata.Point{X: 56928, Y: 118912}},
	{MapID: 131, Anchor: mapdata.Point{X: 62016, Y: 115872}},
	{MapID: 132, Anchor: mapdata.Point{X: 63136, Y: 120448}},
	{MapID: 133, Anchor: mapdata.Point{X: 50240, Y: 105472}},
	{MapID: 134, Anchor: mapdata.Point{X: 56864, Y: 102208}},
	{MapID: 135, Anchor: mapdata.Point{X: 51296, Y: 117984}},
	{MapID: 136, Anchor: mapdata.Point{X: 50816, Y: 101408}},
	{MapID: 137, Anchor: mapdata.Point{X: 59136, Y: 104352}},
}

type trainingAdmission struct {
	valid      bool
	target     trainingDestination
	teamID     uint32
	leaderID   uint32
	memberIDs  []uint32
	selfLeader bool
	reason     string
}

type trainingRallyState struct {
	teamID      uint32
	leaderID    uint32
	mapID       int32
	publishedAt time.Time
}

var processTrainingRallies = struct {
	sync.RWMutex
	byTeam map[uint16]trainingRallyState
}{byTeam: make(map[uint16]trainingRallyState)}

// TrainingController promotes the existing FUTURE_TRAIN route tasks without
// replacing the configured authoritative party assembled by Organizer.
type TrainingController struct {
	bot *Bot

	phase           trainingPhase
	phaseSince      time.Time
	phaseReason     string
	admission       trainingAdmission
	ready           bool
	rallyKey        trainingRallyState
	followerRallied bool

	// latchedTarget là bãi luyện của vai này theo CẤU HÌNH (cấp + số PT). Nó
	// tồn tại độc lập với trainingAdmission và sống xuyên qua mọi lần đăng nhập
	// lại, vì trainingDestinationFor là hàm thuần của hai giá trị đó.
	//
	// Vì sao phải có: admission còn đòi ảnh chụp tổ đội, ảnh chụp tổ chức, lease
	// vật phẩm và bộ lập kế hoạch kỹ năng — tất cả đều nhấp nháy theo từng nhịp
	// và đều bị xoá sạch sau một lần đổi GameServer. Mỗi lần nó rơi xuống false
	// thì RETURN_TO_HOME_MAP thấy cửa mở và kéo nhân vật về thôn nhà; nhịp sau
	// admission hợp lệ lại, tuyến luyện cấp kéo ngược ra bãi. Đo trên phase18
	// (19/08/2026, 17:44-18:07, 174 nhân vật): 8.147 lượt
	// RETURN_TO_HOME_MAP READY/idle_home_return_due xen kẽ đúng 8.146 lượt PARKED
	// training_route_owns_destination, 2.124 lượt training waiting->traveling và
	// 2.087 lượt traveling->disabled/session_close. Vì hai đầu dao động nằm trên
	// hai GameServer khác nhau nên mỗi vòng là hai phiên TCP mới: 4.199
	// SOAK_SESSION_END reason=gs_exchange và 4.376 LOGIN_OK cho 174 bot, tức
	// 25 lần đăng nhập mỗi con trong 24 phút.
	latchedTarget  trainingDestination
	latchedValid   bool
	latchedLevel   uint8
	admissionValid time.Time
	lastObservedAt time.Time

	// progressionWaitSince là mốc lần ĐẦU chuỗi việc cá nhân chặn luyện cấp.
	progressionWaitSince time.Time
	// Event time does not consume the personal-progression grace window.
	progressionPausedAt time.Time
}

func NewTrainingController(bot *Bot) *TrainingController {
	return &TrainingController{bot: bot, phase: trainingPhaseDisabled}
}

func (c *TrainingController) Enabled() bool {
	return c != nil && c.bot != nil && c.bot.config.CombatShadow &&
		c.bot.config.CombatCast && c.bot.config.TeamNumber != 0
}

func (c *TrainingController) Observe(snapshot ServerSnapshot, now time.Time) {
	if c == nil {
		return
	}
	// Self-defense owns the whole scheduler while handling an incident. Keep the
	// training phase parked so a temporary map change cannot start a return trip.
	if c.bot != nil && c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		c.ready = false
		return
	}
	if !c.Enabled() {
		c.ready = false
		c.admission = trainingAdmission{reason: "training_disabled"}
		c.setPhase(trainingPhaseDisabled, now, "training_disabled")
		return
	}

	c.lastObservedAt = now
	c.refreshDestinationLatch(snapshot)

	admission := c.evaluateAdmission(snapshot, now)
	previous := c.admission
	c.admission = admission
	if admission.valid {
		c.admissionValid = now
	}
	if !admission.valid {
		c.ready = false
		if c.phase != trainingPhaseWaiting || c.phaseReason != admission.reason {
			c.clearPublishedRally()
			c.setPhase(trainingPhaseWaiting, now, admission.reason)
		}
		return
	}

	identityChanged := previous.valid && (previous.teamID != admission.teamID ||
		previous.leaderID != admission.leaderID || previous.target.MapID != admission.target.MapID)
	if identityChanged {
		c.ready = false
		c.clearPublishedRally()
		c.setPhase(trainingPhaseWaiting, now, "authoritative_party_changed")
	}
	if c.phase == trainingPhaseDisabled {
		c.setPhase(trainingPhaseWaiting, now, "training_enabled")
	}
	if c.bot.world == nil || c.bot.world.MapTemplateID() != admission.target.MapID {
		c.ready = false
		if c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing {
			c.setPhase(trainingPhaseWaiting, now, "training_map_changed")
		}
		return
	}
	if c.phase != trainingPhaseActive {
		c.ready = false
		return
	}
	c.ready = c.configuredRosterWithinLeaderLeash()
	if admission.selfLeader {
		c.refreshRally(now)
		return
	}
}

func (c *TrainingController) CombatReady() bool {
	return c != nil && c.Enabled() && c.ready && c.phase == trainingPhaseActive
}

func (c *TrainingController) TargetingActive() bool {
	return c != nil && c.Enabled() && c.phase == trainingPhaseActive
}

func (c *TrainingController) NPCOnlyTargeting(now time.Time) bool {
	return c != nil && c.TargetingActive() &&
		(c.bot.selfDefense == nil || !c.bot.selfDefense.OwnsScheduler(now))
}

func (c *TrainingController) RouteOwnsMovement() bool {
	return c != nil && c.Enabled() && c.admission.valid &&
		c.phase != trainingPhaseFollowing && c.phase != trainingPhaseActive
}

// refreshDestinationLatch ghi lại bãi luyện theo cấu hình ngay khi biết cấp.
//
// Chốt này KHÔNG đi qua evaluateAdmission: nó chỉ cần cấp nhân vật và số PT,
// hai thứ không đổi trong một phiên soak. Nhờ vậy nó vẫn đúng ngay sau khi đổi
// GameServer, lúc mọi ảnh chụp khác còn rỗng.
func (c *TrainingController) refreshDestinationLatch(snapshot ServerSnapshot) {
	if c == nil || !c.Enabled() || !snapshot.Character.LevelKnown {
		return
	}
	target, ok := trainingDestinationFor(snapshot.Character.Level, c.bot.config.TeamNumber)
	if !ok {
		// Cấp ra ngoài khoảng luyện thì bãi cũ hết hiệu lực thật, phải nhả chốt
		// nếu không nhân vật sẽ không bao giờ về được thôn nhà nữa.
		c.latchedValid = false
		c.latchedLevel = snapshot.Character.Level
		return
	}
	c.latchedTarget = target
	c.latchedValid = true
	c.latchedLevel = snapshot.Character.Level
}

// DestinationLatched cho biết nhân vật đang đứng ĐÚNG trên bãi luyện của nó và
// chốt vẫn còn hạn.
func (c *TrainingController) DestinationLatched() bool {
	if c == nil || !c.Enabled() || !c.latchedValid || c.bot == nil || c.bot.world == nil {
		return false
	}
	if c.bot.world.MapTemplateID() != c.latchedTarget.MapID {
		return false
	}
	// Chưa từng có admission hợp lệ thì nhân vật không tới đây theo tuyến luyện
	// cấp; đừng giữ nó lại.
	if c.admissionValid.IsZero() || c.lastObservedAt.IsZero() {
		return false
	}
	return c.lastObservedAt.Sub(c.admissionValid) <= trainingLatchGrace
}

// BlocksLeaderTeleport keeps QianKun recall from overriding the authoritative
// training destination. Same-map follow remains available in Following/Active.
func (c *TrainingController) BlocksLeaderTeleport() bool {
	if c == nil || !c.Enabled() {
		return false
	}
	if c.admission.valid {
		switch c.phase {
		case trainingPhaseWaiting, trainingPhaseTraveling, trainingPhaseFollowing, trainingPhaseActive:
			return true
		}
	}
	// Đã ĐỨNG trên bãi luyện thì không ai được kéo đi, kể cả khi admission vừa
	// rơi xuống false. Một chuyến về thôn ở đây không sửa được gì — nó chỉ đổi
	// GameServer, xoá sạch ảnh chụp, rồi nhịp sau lại phải đi ngược ra.
	return c.DestinationLatched()
}

func (c *TrainingController) AdmissionBlockReason() string {
	if c == nil || !c.Enabled() || c.CombatReady() {
		return ""
	}
	if c.admission.reason != "" {
		return "training_" + c.admission.reason
	}
	if c.phase == trainingPhaseActive && !c.ready {
		return "training_roster_not_within_leash"
	}
	return "training_route_not_active:" + string(c.phase)
}

func (c *TrainingController) OnMapChanged(now time.Time) {
	if c == nil {
		return
	}
	if c.bot != nil && c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		return
	}
	c.ready = false
	if c.admission.valid && c.bot != nil && c.bot.world != nil &&
		c.bot.world.MapTemplateID() != c.admission.target.MapID &&
		(c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing) {
		c.setPhase(trainingPhaseWaiting, now, "map_changed")
	}
}

func (c *TrainingController) Close(now time.Time) {
	if c == nil {
		return
	}
	c.ready = false
	c.clearPublishedRally()
	c.setPhase(trainingPhaseDisabled, now, "session_close")
}

func (c *TrainingController) evaluateAdmission(snapshot ServerSnapshot, now time.Time) trainingAdmission {
	admission := trainingAdmission{}
	if !snapshot.Character.LevelKnown {
		admission.reason = "level_snapshot_unknown"
		return admission
	}
	target, ok := trainingDestinationFor(snapshot.Character.Level, c.bot.config.TeamNumber)
	if !ok {
		admission.reason = fmt.Sprintf("level_%d_has_no_authoritative_route", snapshot.Character.Level)
		return admission
	}
	admission.target = target
	if activity := snapshot.ActivityState(); !activity.Known {
		admission.reason = "activity_snapshot_unknown"
		return admission
	} else if !activity.Normal() {
		c.pauseProgressionClock(now)
		admission.reason = "activity_gate_" + string(activity.Gate)
		return admission
	}
	c.resumeProgressionClock(now)
	if reason := minimumCombatProfileBlockReason(snapshot); reason != "" {
		admission.reason = reason
		return admission
	}
	if reason := requiredSocialProfileBlockReason(snapshot, c.bot); reason != "" {
		admission.reason = reason
		return admission
	}
	if settled, taskID := c.profileWorkSettled(); !settled {
		admission.reason = "profile_task_pending_" + string(taskID)
		return admission
	}
	if c.bot.planner != nil && (c.bot.planner.Blocking() || c.bot.planner.MandatoryPending(now)) {
		admission.reason = "mandatory_skill_planner_pending"
		return admission
	}
	if reason := c.itemWorkflowBlock(); reason != "" {
		admission.reason = reason
		return admission
	}
	if reason := c.personalProgressionBlock(snapshot, now); reason != "" {
		admission.reason = reason
		return admission
	}
	if reason := c.maintenanceRetryBlock(snapshot, target); reason != "" {
		admission.reason = reason
		return admission
	}
	if c.bot.organizer == nil || !c.bot.organizer.Active() || c.bot.organizer.coordinator == nil {
		admission.reason = "organization_coordinator_unavailable"
		return admission
	}
	if !c.bot.organizer.MembershipKnown() {
		admission.reason = "organization_membership_unknown"
		return admission
	}
	if c.bot.organizer.RitualActive() {
		admission.reason = "organization_ritual_active"
		return admission
	}
	if pending, reason := c.bot.organizer.TaskPending(now); pending {
		admission.reason = "organization_task_pending_" + reason
		return admission
	}

	team, reason := c.authoritativeConfiguredTeam(snapshot)
	if reason != "" {
		admission.reason = reason
		return admission
	}
	admission.valid = true
	admission.teamID = team.TeamID
	admission.leaderID = team.LeaderID
	admission.memberIDs = make([]uint32, len(team.Members))
	for index, member := range team.Members {
		admission.memberIDs[index] = member.PlayerID
	}
	admission.selfLeader = snapshot.Character.RoleIDKnown &&
		snapshot.Character.RoleID != 0 && snapshot.Character.RoleID == team.LeaderID
	return admission
}

// profileWorkSettled keeps training behind the finite character-state work.
// These tasks reconcile from authoritative snapshots and therefore become
// terminal without needing a separate runtime profile or ENV switch.
func (c *TrainingController) profileWorkSettled() (bool, TaskID) {
	if c == nil {
		return false, TaskIDRepairEquipment
	}
	return requiredCharacterProfileWorkSettled(c.bot)
}

func (c *TrainingController) onboardingSettled() (bool, TaskID) {
	if c == nil {
		return false, TaskIDOnboardGrantItems
	}
	return taskSetSettled(c.bot, requiredCharacterProfileTaskIDs[:])
}

// personalProgressionBlock giữ luyện cấp SAU chuỗi việc cá nhân.
//
// Thứ tự yêu cầu: nhập môn -> chế đồ -> mặc đồ -> cường hoá -> phi phong -> Mật
// Thất Du Long -> mới ra bãi luyện. itemWorkflowBlock() chỉ hỏi "có giao dịch
// vật phẩm nào ĐANG BAY không", nên nó mở ngay trong khe nghỉ giữa hai bước và
// không hề đo tiến độ. Đó là lý do log phase18 thấy TiêuPhong ra bãi luyện lúc
// 18:03:38 trong khi BUY_MANTLE còn PARKED và chưa có một sự kiện FORGE_ENHANCE
// nào — đúng báo cáo "chưa hoàn thành info mà đã ra luyện công rồi".
//
// Có đáy: quá trainingProgressionGrace thì mở, vì chuỗi vật phẩm có thể đậu vì
// lý do ngoài tầm với (thiếu nguyên liệu, cầu ops nghẽn).
func (c *TrainingController) personalProgressionBlock(snapshot ServerSnapshot, now time.Time) string {
	if c == nil || c.bot == nil {
		return ""
	}
	taskID, detail, pending := personalItemWorkGap(c.bot, snapshot)
	if !pending && c.bot.youlongSettledForDay() {
		c.progressionWaitSince = time.Time{}
		return ""
	}
	if c.progressionWaitSince.IsZero() {
		c.progressionWaitSince = now
	}
	if !now.Before(c.progressionWaitSince.Add(trainingProgressionGrace)) {
		return ""
	}
	if pending {
		return "personal_progression_pending_" + string(taskID) + ":" + detail
	}
	return "personal_progression_pending_" + string(TaskIDYoulongInstance)
}

func (c *TrainingController) pauseProgressionClock(now time.Time) {
	if c == nil || !c.progressionPausedAt.IsZero() {
		return
	}
	c.progressionPausedAt = now
}

func (c *TrainingController) resumeProgressionClock(now time.Time) {
	if c == nil || c.progressionPausedAt.IsZero() {
		return
	}
	if !c.progressionWaitSince.IsZero() && now.After(c.progressionPausedAt) {
		c.progressionWaitSince = c.progressionWaitSince.Add(now.Sub(c.progressionPausedAt))
	}
	c.progressionPausedAt = time.Time{}
}

func (c *TrainingController) itemWorkflowBlock() string {
	if c.bot.itemWorkflowInFlight() || c.bot.forge != nil && c.bot.forge.Active() {
		return "item_workflow_in_flight"
	}
	if c.bot.scheduler == nil {
		return "scheduler_unavailable"
	}
	leases := c.bot.scheduler.Leases()
	for _, lease := range []TaskLease{leases.ItemLease, leases.DialogLease} {
		if lease.Held() && !trainingTaskID(lease.Owner) {
			return "scheduler_lease_owned_by_" + string(lease.Owner)
		}
	}
	return ""
}

func (c *TrainingController) maintenanceRetryBlock(snapshot ServerSnapshot, target trainingDestination) string {
	if c == nil || c.bot == nil || c.bot.scheduler == nil || c.bot.world == nil ||
		c.bot.world.MapTemplateID() == target.MapID {
		return ""
	}
	safe, known := snapshot.SafeZoneState()
	if !known || !safe {
		return ""
	}
	checks := []struct {
		id      TaskID
		pending bool
	}{
		{TaskIDEnhanceEquipment, snapshot.Crafting.NextEnhancement != nil},
		{TaskIDConvertCrystals, snapshot.Crafting.NextCrystalExchange != nil},
	}
	for _, check := range checks {
		if !check.pending {
			continue
		}
		state, exists := c.bot.scheduler.State(check.id)
		if exists && state.RetryCount > 0 &&
			(state.Status == TaskStatusFailedRetryable || state.Status == TaskStatusCooldown) {
			return "maintenance_retry_pending_" + string(check.id)
		}
	}
	return ""
}

func (c *TrainingController) taskBlockReason(now time.Time) string {
	if c == nil || c.bot == nil {
		return "training_controller_unavailable"
	}
	if c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		return "self_defense_active"
	}
	if c.bot.contextGate != nil {
		state := c.bot.contextGate.State()
		if state.Held() {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	return ""
}

func (c *TrainingController) authoritativeConfiguredTeam(snapshot ServerSnapshot) (TeamSnapshot, string) {
	team := snapshot.Organization.Team
	if !team.Meta.Known || !team.PurposeKnown {
		return TeamSnapshot{}, "team_snapshot_unknown"
	}
	if !team.InTeam || team.TeamID == 0 || team.LeaderID == 0 {
		return TeamSnapshot{}, "configured_team_not_assembled"
	}
	if team.Purpose != TeamPurposeNormalGroup {
		return TeamSnapshot{}, "team_purpose_" + string(team.Purpose)
	}
	catalog := c.bot.organizer.coordinator.Catalog()
	if catalog == nil {
		return TeamSnapshot{}, "organization_catalog_unavailable"
	}
	spec, ok := catalog.Team(c.bot.config.TeamNumber)
	if !ok || spec == nil || len(spec.MemberNames) == 0 {
		return TeamSnapshot{}, "configured_team_missing"
	}
	if len(team.Members) != len(spec.MemberNames) {
		return TeamSnapshot{}, "configured_team_roster_incomplete"
	}
	wanted := make(map[string]struct{}, len(spec.MemberNames))
	for _, name := range spec.MemberNames {
		wanted[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	selfPresent := false
	leaderName := ""
	for _, member := range team.Members {
		name := strings.ToLower(strings.TrimSpace(member.Name))
		if member.PlayerID == 0 || name == "" {
			return TeamSnapshot{}, "configured_team_identity_incomplete"
		}
		if !member.Online {
			return TeamSnapshot{}, "configured_team_member_offline"
		}
		if _, exists := wanted[name]; !exists {
			return TeamSnapshot{}, "configured_team_has_outsider"
		}
		delete(wanted, name)
		if strings.EqualFold(member.Name, c.bot.role) {
			selfPresent = true
		}
		if member.PlayerID == team.LeaderID {
			leaderName = member.Name
		}
	}
	if len(wanted) != 0 || !selfPresent {
		return TeamSnapshot{}, "configured_team_roster_incomplete"
	}
	if !strings.EqualFold(strings.TrimSpace(leaderName), strings.TrimSpace(spec.LeaderName)) {
		return TeamSnapshot{}, "configured_team_leader_mismatch"
	}
	return team, ""
}

func trainingDestinationFor(level uint8, teamNumber uint16) (trainingDestination, bool) {
	if level < trainingMinLevel || level > trainingMaxLevel || teamNumber == 0 {
		return trainingDestination{}, false
	}
	var destinations []trainingDestination
	switch {
	case level < 80:
		destinations = level75TrainingDestinations[:]
	case level < 90:
		destinations = level85TrainingDestinations[:]
	case level < 100:
		destinations = level95TrainingDestinations[:]
	case level < 110:
		destinations = level105TrainingDestinations[:]
	default:
		destinations = level115TrainingDestinations[:]
	}
	index := int(teamNumber-1) % len(destinations)
	return destinations[index], true
}

func (c *TrainingController) reconcileMoveRoute(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if !c.admission.valid {
		if strings.Contains(c.admission.reason, "unknown") {
			return taskWaitingData(c.admission.reason)
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "training_admission_pending", BlockReason: c.admission.reason,
			RequiredLeases: []LeaseKind{}}
	}
	period := c.periodKey()
	if c.bot.world.MapTemplateID() == c.admission.target.MapID {
		if c.phase == trainingPhaseActive || !c.admission.selfLeader && c.phase == trainingPhaseFollowing {
			return taskDone(period, "training_map_reached")
		}
		if c.admission.selfLeader && c.atRallyAnchor(snapshot) {
			if !snapshot.Character.MountedKnown && !c.bot.mover.MountSnapshotSettled(context.Now) {
				return taskWaitingData("training_mount_snapshot_unknown")
			}
			return taskReadyWithLeases("training_rally_confirmation_due", []LeaseKind{LeaseMovement})
		}
	}
	if retained, pending := c.bot.organizationTravelWaitLeases(TaskIDFutureTrainMoveRoute); pending {
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_travel_pending", BlockReason: "travel_state_in_progress",
			NextEligibleAt: context.Now.Add(taskPollInterval), PendingOperation: "training_travel",
			RequiredLeases: retained}
	}
	if c.bot.mover != nil && c.bot.mover.Busy() &&
		c.bot.scheduler.Leases().MovementLease.Owner == TaskIDFutureTrainMoveRoute {
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_rally_pending", BlockReason: "movement_in_progress",
			NextEligibleAt: context.Now.Add(taskPollInterval), PendingOperation: "training_rally",
			RequiredLeases: []LeaseKind{LeaseMovement}}
	}
	return taskReadyWithLeases("training_route_due",
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
}

func (c *TrainingController) stepMoveRoute(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_route_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	c.bot.claimMovementLease(TaskIDFutureTrainMoveRoute, context)
	if !c.admission.valid || c.bot.world == nil || c.bot.traveler == nil || c.bot.mover == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_admission_closed",
			BlockReason: c.admission.reason}
	}

	if c.bot.world.MapTemplateID() != c.admission.target.MapID {
		c.setPhase(trainingPhaseTraveling, context.Now, "travel_to_training_map")
		c.bot.traveler.TickTo(context.Now, c.admission.target.MapID)
		if err := c.bot.traveler.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_travel_failed", BlockReason: err.Error()}
		}
		if c.bot.world.MapTemplateID() != c.admission.target.MapID {
			retained, pending := c.bot.organizationTravelWaitLeases(TaskIDFutureTrainMoveRoute)
			if !pending {
				retained = []LeaseKind{LeaseAction, LeaseMovement, LeaseItem}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_travel_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				BlockReason: "travel_state_in_progress", PendingOperation: "training_travel",
				RetainLeases: retained,
				Result:       fmt.Sprintf("map:%d", c.admission.target.MapID)}
		}
	}

	// Synchronize Traveler with the authoritative map change before handing its
	// movement lane to rally/follow behavior.
	c.bot.traveler.TickTo(context.Now, c.admission.target.MapID)
	if !c.admission.selfLeader {
		c.setPhase(trainingPhaseFollowing, context.Now, "training_map_reached_follow_leader")
		return TaskStepResult{Status: TaskStatusDoneForPeriod,
			TriggerReason: "training_map_reached", PeriodKey: c.periodKey(), Result: "follow_leader"}
	}

	if c.atRallyAnchor(snapshot) {
		if c.bot.mover.Busy() {
			c.bot.mover.Stop(context.Now, "training_rally_reached")
		}
		if !snapshot.Character.MountedKnown {
			if !c.bot.mover.AssumeUnmountedAfterSettle(context.Now) {
				return TaskStepResult{Status: TaskStatusWaitingData,
					TriggerReason: "training_mount_snapshot_unknown", BlockReason: "mounted_snapshot_pending"}
			}
			snapshot.Character.MountedKnown = true
			snapshot.Character.Mounted = false
		}
		if snapshot.Character.Mounted {
			c.bot.mover.DismountAndHold(context.Now, "training_rally_reached")
			if err := c.bot.mover.TakeSendError(); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "training_dismount_failed", BlockReason: err.Error()}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_dismount_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				BlockReason: "mounted_snapshot_pending", PendingOperation: "training_dismount",
				RetainLeases: []LeaseKind{LeaseMovement}}
		}
		c.publishRally(context.Now)
		c.setPhase(trainingPhaseActive, context.Now, "training_rally_reached")
		c.ready = c.configuredRosterWithinLeaderLeash()
		result := "waiting_for_roster"
		if c.ready {
			result = "combat_active"
		}
		return TaskStepResult{Status: TaskStatusDoneForPeriod,
			TriggerReason: "training_rally_reached", PeriodKey: c.periodKey(), Result: result}
	}
	if c.bot.mover.Busy() {
		c.bot.mover.Tick(context.Now)
	} else if !c.bot.mover.GoTo(context.Now, c.admission.target.Anchor, false) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "training_rally_path_failed", BlockReason: "no_route_to_training_anchor"}
	}
	if err := c.bot.mover.TakeSendError(); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "training_rally_send_failed", BlockReason: err.Error()}
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "training_rally_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
		BlockReason: "movement_in_progress", PendingOperation: "training_rally",
		RetainLeases: []LeaseKind{LeaseMovement},
		Result: fmt.Sprintf("map:%d,x:%d,y:%d", c.admission.target.MapID,
			c.admission.target.Anchor.X, c.admission.target.Anchor.Y)}
}

func (c *TrainingController) reconcileClearMonsters(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if !c.admission.valid || c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return taskParked("training_route_not_ready")
	}
	if c.phase == trainingPhaseFollowing {
		if !c.followerRallyAvailable(context.Now) {
			c.followerRallied = false
			return taskWaitingExternal("training_follower_waiting_for_rally")
		}
		if !c.followerRallyReady(context.Now) {
			if c.followerRallied || c.atRallyAnchor(snapshot) {
				c.followerRallied = true
				return taskWaitingExternal("training_follower_waiting_for_leader_at_rally")
			}
			if c.bot.mover == nil {
				return taskParked("training_mover_unavailable")
			}
			return taskReadyWithLeases("training_follower_rally_approach_due", []LeaseKind{LeaseMovement})
		}
		if !snapshot.Character.MountedKnown {
			if c.bot.mover == nil || !c.bot.mover.MountSnapshotSettled(context.Now) {
				return taskWaitingData("training_mount_snapshot_unknown")
			}
			return taskReadyWithLeases("training_follower_mount_settle_due", []LeaseKind{LeaseMovement})
		}
		if snapshot.Character.Mounted {
			return taskReadyWithLeases("training_follower_dismount_due", []LeaseKind{LeaseMovement})
		}
		return taskReady("training_follower_admission_due")
	}
	if c.phase != trainingPhaseActive {
		return taskWaitingExternal("training_rally_not_active")
	}
	if c.hasCombatTarget(context.Now) || c.bot.phase6CombatAttemptPending() {
		return taskWaitingExternal("phase6_combat_controller_active")
	}
	return taskDone(c.periodKey()+":clear", "training_area_clear")
}

func (c *TrainingController) stepClearMonsters(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_clear_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	if c.phase != trainingPhaseFollowing || !c.followerRallyAvailable(context.Now) {
		c.followerRallied = false
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "training_follower_waiting", BlockReason: "leader_rally_pending"}
	}
	if !c.followerRallyReady(context.Now) {
		if c.followerRallied || c.atRallyAnchor(snapshot) {
			c.followerRallied = true
			return TaskStepResult{Status: TaskStatusWaitingExternal,
				TriggerReason: "training_follower_at_rally", BlockReason: "leader_visibility_or_leash_pending"}
		}
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "training_rally_movement_unavailable", BlockReason: "training_mover_unavailable"}
		}
		if c.bot.mover.Busy() {
			c.bot.mover.Tick(context.Now)
		} else if !c.bot.mover.GoTo(context.Now, c.admission.target.Anchor, false) {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_follower_rally_path_failed", BlockReason: "no_route_to_training_anchor"}
		}
		if err := c.bot.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_follower_rally_send_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_follower_rally_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
			BlockReason: "movement_in_progress", PendingOperation: "training_follower_rally",
			RetainLeases: []LeaseKind{LeaseMovement},
			Result: fmt.Sprintf("map:%d,x:%d,y:%d", c.admission.target.MapID,
				c.admission.target.Anchor.X, c.admission.target.Anchor.Y)}
	}
	if !snapshot.Character.MountedKnown {
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil || !c.bot.mover.AssumeUnmountedAfterSettle(context.Now) {
			return TaskStepResult{Status: TaskStatusWaitingData,
				TriggerReason: "training_mount_snapshot_unknown", BlockReason: "mounted_snapshot_pending"}
		}
		snapshot.Character.MountedKnown = true
		snapshot.Character.Mounted = false
	}
	if snapshot.Character.Mounted {
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "training_dismount_unavailable", BlockReason: "training_mover_unavailable"}
		}
		if c.bot.mover.Busy() {
			c.bot.mover.Stop(context.Now, "training_follower_rally_reached")
		}
		c.bot.mover.DismountAndHold(context.Now, "training_follower_rally_reached")
		if err := c.bot.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_dismount_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_dismount_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
			BlockReason: "mounted_snapshot_pending", PendingOperation: "training_follower_dismount",
			RetainLeases: []LeaseKind{LeaseMovement}}
	}
	c.setPhase(trainingPhaseActive, context.Now, "follower_joined_training_rally")
	c.ready = c.configuredRosterWithinLeaderLeash()
	result := "waiting_for_roster"
	if c.ready {
		result = "combat_active"
	}
	return TaskStepResult{Status: TaskStatusDoneForPeriod,
		TriggerReason: "training_follower_active", PeriodKey: c.periodKey(), Result: result}
}

func (c *TrainingController) reconcileRepeat(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if !c.admission.selfLeader {
		return taskNotApplicable("training_follower_uses_follow_leader")
	}
	if !c.configuredRosterWithinLeaderLeash() {
		return taskWaitingExternal("training_roster_gathering")
	}
	if !c.CombatReady() {
		return taskParked("training_combat_not_active")
	}
	if c.hasCombatTarget(context.Now) || c.bot.phase6CombatAttemptPending() {
		return taskWaitingExternal("phase6_combat_controller_active")
	}
	if c.bot.mover == nil {
		return taskParked("training_mover_unavailable")
	}
	if c.bot.mover.Busy() {
		if c.bot.scheduler.Leases().MovementLease.Owner == TaskIDFutureTrainRepeat {
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_wander_pending", BlockReason: "movement_in_progress",
				NextEligibleAt:   context.Now.Add(taskPollInterval),
				PendingOperation: "training_wander",
				RequiredLeases:   []LeaseKind{LeaseMovement}}
		}
		return taskParked("training_movement_owned_by_other_task")
	}
	if rest := c.bot.mover.WanderRestUntil(); !rest.IsZero() && context.Now.Before(rest) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "training_wander_rest",
			BlockReason: "next_eligible_at", NextEligibleAt: rest}
	}
	return taskReadyWithLeases("training_repeat_route_due", []LeaseKind{LeaseMovement})
}

func (c *TrainingController) stepRepeat(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_repeat_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	if !c.admission.selfLeader {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_repeat_not_leader", BlockReason: c.AdmissionBlockReason()}
	}
	if !c.configuredRosterWithinLeaderLeash() {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "training_roster_gathering", BlockReason: "configured_roster_not_within_leash"}
	}
	if !c.CombatReady() {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_repeat_not_ready", BlockReason: c.AdmissionBlockReason()}
	}
	c.bot.claimMovementLease(TaskIDFutureTrainRepeat, context)
	if c.hasCombatTarget(context.Now) || c.bot.phase6CombatAttemptPending() {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_combat_started", Result: "movement_released"}
	}
	if c.bot.mover.Busy() {
		c.bot.mover.Tick(context.Now)
	} else {
		c.bot.mover.Wander(context.Now)
	}
	return c.bot.movementStepResult("training_wander", context.Now)
}

func (c *TrainingController) atRallyAnchor(snapshot ServerSnapshot) bool {
	if c == nil || !c.admission.valid || !snapshot.Character.PositionKnown ||
		snapshot.Character.MapID != c.admission.target.MapID {
		return false
	}
	radius := c.bot.config.ArriveRadius
	if radius <= 0 {
		radius = 160
	}
	point := mapdata.Point{X: snapshot.Character.Position.X, Y: snapshot.Character.Position.Y}
	return mapdata.Distance(point, c.admission.target.Anchor) <= radius
}

func (c *TrainingController) followerRallyAvailable(now time.Time) bool {
	if c == nil || !c.admission.valid || c.admission.selfLeader || c.bot.world == nil ||
		c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return false
	}
	processTrainingRallies.RLock()
	rally, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	processTrainingRallies.RUnlock()
	if !exists || rally.teamID != c.admission.teamID || rally.leaderID != c.admission.leaderID ||
		rally.mapID != c.admission.target.MapID || rally.publishedAt.IsZero() ||
		now.Sub(rally.publishedAt) > trainingRallyTTL {
		return false
	}
	return true
}

func (c *TrainingController) followerRallyReady(now time.Time) bool {
	return c.followerRallyAvailable(now) && c.configuredRosterWithinLeaderLeash()
}

func (c *TrainingController) configuredRosterWithinLeaderLeash() bool {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.admission.valid ||
		c.admission.leaderID == 0 || len(c.admission.memberIDs) == 0 {
		return false
	}
	self, selfKnown := c.bot.world.Self()
	leader, leaderKnown := c.bot.world.EntityByPlayerID(c.admission.leaderID)
	if selfKnown && self.PlayerID == c.admission.leaderID {
		leader = self
		leaderKnown = true
	}
	if !leaderKnown || leader.ID == 0 {
		return false
	}
	leaderPoint := mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
	for _, memberID := range c.admission.memberIDs {
		if memberID == 0 {
			return false
		}
		member := leader
		memberKnown := memberID == c.admission.leaderID
		if !memberKnown && selfKnown && self.PlayerID == memberID {
			member = self
			memberKnown = true
		}
		if !memberKnown {
			member, memberKnown = c.bot.world.EntityByPlayerID(memberID)
		}
		if !memberKnown || member.ID == 0 {
			return false
		}
		memberPoint := mapdata.Point{X: member.Position.X, Y: member.Position.Y}
		if mapdata.Distance(memberPoint, leaderPoint) > float64(phase6HardLeashRadius) {
			return false
		}
	}
	return true
}

func (c *TrainingController) hasCombatTarget(now time.Time) bool {
	if c == nil || !c.admission.valid {
		return false
	}
	registry, ok := gscombat.ProcessPartyCombatRegistry.Snapshot(c.bot.config.TeamNumber, now)
	return ok && registry.TeamID == c.admission.teamID && registry.HasTarget && registry.Target.ValidAt(now)
}

func (c *TrainingController) publishRally(now time.Time) {
	c.storeRally(now, "TRAINING_RALLY_READY")
}

func (c *TrainingController) refreshRally(now time.Time) {
	if c == nil || c.phase != trainingPhaseActive || !c.admission.valid ||
		!c.admission.selfLeader || c.bot == nil {
		return
	}
	processTrainingRallies.RLock()
	current, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	processTrainingRallies.RUnlock()
	if exists && c.rallyMatchesAdmission(current) && !current.publishedAt.IsZero() &&
		now.Sub(current.publishedAt) < trainingRallyRefresh {
		// Adopt a matching rally after reconnect/controller reconstruction.
		c.rallyKey = current
		return
	}
	c.storeRally(now, "TRAINING_RALLY_REFRESHED")
}

func (c *TrainingController) rallyMatchesAdmission(rally trainingRallyState) bool {
	return c != nil && c.admission.valid && rally.teamID == c.admission.teamID &&
		rally.leaderID == c.admission.leaderID && rally.mapID == c.admission.target.MapID
}

func (c *TrainingController) storeRally(now time.Time, event string) {
	if c == nil || !c.admission.valid || !c.admission.selfLeader {
		return
	}
	rally := trainingRallyState{
		teamID: c.admission.teamID, leaderID: c.admission.leaderID,
		mapID: c.admission.target.MapID, publishedAt: now,
	}
	processTrainingRallies.Lock()
	processTrainingRallies.byTeam[c.bot.config.TeamNumber] = rally
	processTrainingRallies.Unlock()
	c.rallyKey = rally
	if c.bot.log != nil {
		c.bot.log.Event(event, "team_number", c.bot.config.TeamNumber,
			"team_id", rally.teamID, "leader_id", rally.leaderID, "map_id", rally.mapID,
			"x", c.admission.target.Anchor.X, "y", c.admission.target.Anchor.Y, "outbound", false)
	}
}

func (c *TrainingController) clearPublishedRally() {
	if c == nil || c.rallyKey.teamID == 0 || c.bot == nil {
		return
	}
	processTrainingRallies.Lock()
	current, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	if exists && current == c.rallyKey {
		delete(processTrainingRallies.byTeam, c.bot.config.TeamNumber)
	}
	processTrainingRallies.Unlock()
	c.rallyKey = trainingRallyState{}
}

func (c *TrainingController) periodKey() string {
	if c == nil || !c.admission.valid {
		return "training"
	}
	return fmt.Sprintf("training:%d:%d:%d", c.bot.config.TeamNumber,
		c.admission.teamID, c.admission.target.MapID)
}

func (c *TrainingController) setPhase(next trainingPhase, now time.Time, reason string) {
	if c == nil {
		return
	}
	if c.phase == next {
		if next == trainingPhaseWaiting && c.phaseReason != reason {
			c.phaseSince = now
			c.phaseReason = reason
		}
		return
	}
	previous := c.phase
	enteredAt := c.phaseSince
	c.followerRallied = false
	c.phase = next
	c.phaseSince = now
	c.phaseReason = reason
	if c.bot != nil && (next == trainingPhaseFollowing || next == trainingPhaseActive) {
		// Về được tới đội hình nghĩa là lần sửa cục bộ vừa rồi có tác dụng: xoá
		// bộ đếm để lần kẹt sau lại được sửa cục bộ trước khi nghĩ tới reconnect.
		c.bot.trainingWatchdogStrikes = 0
	}
	if c.bot != nil {
		logFSMTransition(c.bot.log, "training", string(previous), string(next), reason,
			now, enteredAt, "team_number", c.bot.config.TeamNumber,
			"target_map_id", c.admission.target.MapID)
	}
}

func trainingTaskID(id TaskID) bool {
	switch id {
	case TaskIDFutureTrainMoveRoute, TaskIDFutureTrainClearMonsters, TaskIDFutureTrainRepeat:
		return true
	default:
		return false
	}
}

func (b *Bot) registerTrainingTaskAdapters() error {
	if b == nil || b.scheduler == nil || b.training == nil || !b.training.Enabled() {
		return nil
	}
	registrations := []struct {
		id        TaskID
		priority  int
		dependsOn []TaskID
		leases    []LeaseKind
		reconcile TaskReconcileFunc
		step      TaskStepFunc
	}{
		{TaskIDFutureTrainMoveRoute, trainingMovePriority, []TaskID{},
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
			b.training.reconcileMoveRoute, b.training.stepMoveRoute},
		{TaskIDFutureTrainClearMonsters, trainingClearPriority,
			[]TaskID{TaskIDFutureTrainMoveRoute}, []LeaseKind{},
			b.training.reconcileClearMonsters, b.training.stepClearMonsters},
		{TaskIDFutureTrainRepeat, trainingRepeatPriority,
			[]TaskID{TaskIDFutureTrainClearMonsters}, []LeaseKind{LeaseMovement},
			b.training.reconcileRepeat, b.training.stepRepeat},
	}
	for _, registration := range registrations {
		id := registration.id
		definition, ok := FutureTaskDefinition(registration.id)
		if !ok {
			return fmt.Errorf("training task definition missing: %s", registration.id)
		}
		definition.Priority = registration.priority
		definition.Dependencies = registration.dependsOn
		definition.TeamPurpose = TeamPurposeNone
		definition.SafeZoneRequired = false
		definition.EventConflictPolicy = EventConflictParkWhenActive
		definition.RequiredLeases = registration.leases
		definition.ConflictsWithItemWorkflow = registration.id != TaskIDFutureTrainClearMonsters
		definition.WatchdogTimeout = trainingWaitTimeout
		definition.RequiredSnapshots = []SnapshotKind{
			SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotInventory,
			SnapshotEquipment, SnapshotCrafting, SnapshotEvent,
		}
		if err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile:  registration.reconcile,
			Step:       registration.step,
			Recover: func(context TaskRecoveryContext) TaskRecoveryResult {
				return b.recoverTask(id, context)
			},
		}); err != nil {
			return fmt.Errorf("register %s: %w", registration.id, err)
		}
	}
	return nil
}

package botbehavior

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gspk"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

var processDefenseDecisions = struct {
	sync.RWMutex
	byRole map[string]map[uint64]selfDefenseDecision
}{byRole: make(map[string]map[uint64]selfDefenseDecision)}

type selfDefenseDecision struct {
	accepted bool
	reason   string
	decided  time.Time
}

// processPKRestoreDebts là SỔ NỢ "còn phải trả chế độ PK về Luyện Công", sống ở
// mức TIẾN TRÌNH chứ không ở mức phiên.
//
// [FIX_PK_RESTORE_SURVIVES_RECONNECT 2026-09-03] selfDefenseController được tạo
// mới cho MỖI phiên (newSelfDefenseController trong Bot). Vì vậy cờ pkRestoreDue
// — một việc BỀN, phải sống tới khi server thật sự nhận — chết theo mỗi lần
// đăng nhập lại. Đó đúng là bẫy §5.8 của CLAUDE.md, chỉ ở một tầng cao hơn.
//
// Bằng chứng ngày 03/09/2026: char_id=460af0f38a1a (Scorpion) ghi
// SELF_DEFENSE_PK_RESTORE_ARMED lúc 20:30:34 dưới bot_id p12668-s000590, rồi
// đổi phiên sang s000665 lúc 20:30:47 và s000673 lúc 20:31:08 — tức cờ bị xoá
// 13 giây sau khi đặt, TRƯỚC cả mốc 195 giây của server (hết hạn ~20:32:51).
// Cả 5 đồng đội không đổi phiên trong khoảnh khắc đó đều _SENT rồi _DONE lúc
// 20:32:49. Trên toàn hạm đội, 299/300 nhân vật đổi phiên ít nhất một lần trong
// 23 phút (173 nhân vật 3 phiên, đuôi tới 15 phiên), nên đây KHÔNG phải ca hiếm.
//
// Khoá bằng role vì đó là danh tính bền duy nhất đi xuyên qua các phiên.
var processPKRestoreDebts = struct {
	sync.RWMutex
	byRole map[string]time.Time
}{byRole: make(map[string]time.Time)}

// selfDefensePKRestoreDebtTTL là đáy thời gian của sổ nợ. Không có nó thì một
// bản ghi hỏng nằm lại vĩnh viễn và bắt nhân vật gửi gói đổi PK mãi mãi — đúng
// kiểu "cổng chờ không có đáy" ở §5.3. Rộng hơn mốc 195 giây của server vài
// lần là đủ để đi qua một chuỗi đăng nhập lại, nhưng vẫn tự hết hạn.
const selfDefensePKRestoreDebtTTL = 10 * time.Minute

func loadPKRestoreDebt(role string, now time.Time) bool {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return false
	}
	processPKRestoreDebts.RLock()
	armedAt, found := processPKRestoreDebts.byRole[key]
	processPKRestoreDebts.RUnlock()
	if !found {
		return false
	}
	if now.Sub(armedAt) > selfDefensePKRestoreDebtTTL {
		clearPKRestoreDebt(role)
		return false
	}
	return true
}

func storePKRestoreDebt(role string, now time.Time) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return
	}
	processPKRestoreDebts.Lock()
	defer processPKRestoreDebts.Unlock()
	if _, found := processPKRestoreDebts.byRole[key]; found {
		return
	}
	processPKRestoreDebts.byRole[key] = now
}

func clearPKRestoreDebt(role string) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return
	}
	processPKRestoreDebts.Lock()
	defer processPKRestoreDebts.Unlock()
	delete(processPKRestoreDebts.byRole, key)
}

const (
	selfDefenseWatchdog       = 2 * time.Minute
	selfDefenseTravelAttempt  = 90 * time.Second
	selfDefenseFormationLimit = 90 * time.Second
	// selfDefensePKAckWait là quãng chờ gói 202 xác nhận đổi PK trước khi coi
	// là mất gói. Bản cũ 5s: server trả ack gần như ngay khi gói tới, chờ 5s
	// nghĩa là mỗi lần đổi chế độ tự vệ bị kéo dài thêm 5 giây vô nghĩa. 2s
	// vẫn dư cho một nhịp frame lag của GS.
	selfDefensePKAckWait      = 2 * time.Second
	selfDefensePKRetryGap     = 2 * time.Second
	selfDefensePKEnsureGap    = 30 * time.Second
	selfDefenseResetRetryGap  = 5 * time.Second
	selfDefensePKResetTimeout = 60 * time.Second
	selfDefensePollInterval   = 500 * time.Millisecond
	selfDefenseAttackerFresh  = 10 * time.Second
	selfDefenseCombatQuiet    = 30 * time.Second
	selfDefenseTrainFresh     = 6 * time.Second

	// selfDefensePKPracticeFloor là quãng server BẮT phải giữ một chế độ PK
	// trước khi cho quay về Hoà Bình.
	//
	// Lấy từ engine, không phải từ tài liệu: kplayerpksetting.cpp:56 đọc
	// PKRegular/PKStateChangeLimitTime với mặc định 180 giây, và
	// KPlayerPk::SetNormalPKState (kplayerpk.cpp:476) chỉ nhận nhánh
	// emKPK_STATE_PRACTISE khi `m_nNormalPKTime >= GetPKStateChangeLimitTime()`.
	// Xin sớm hơn thì server trả về đúng chế độ cũ kèm enumMSG_ID_PK_ERROR_8 —
	// không phải lỗi, chỉ là chưa tới lúc.
	//
	// Cộng thêm một quãng đệm vì đồng hồ của server đếm bằng KHUNG HÌNH
	// (ms_nPKStateChangeLimitTime *= GAME_FPS) chứ không bằng đồng hồ treo
	// tường, mà GameServer đang mất khung đều đặn.
	selfDefensePKPracticeFloor = 195 * time.Second
)

type selfDefenseStage uint8

const (
	selfDefenseIdle selfDefenseStage = iota
	selfDefenseStagger
	selfDefenseTravel
	selfDefenseFormation
	selfDefenseEnablePK
	selfDefenseCombat
	selfDefenseReleasePK
	selfDefenseReturnHome
)

func (stage selfDefenseStage) String() string {
	switch stage {
	case selfDefenseStagger:
		return "stagger"
	case selfDefenseTravel:
		return "travel_map"
	case selfDefenseFormation:
		return "formation_move"
	case selfDefenseEnablePK:
		return "enable_pk_mode"
	case selfDefenseCombat:
		return "combat_active"
	case selfDefenseReleasePK:
		return "release_pk"
	case selfDefenseReturnHome:
		return "return_home"
	default:
		return "inactive"
	}
}

type selfDefenseController struct {
	bot *Bot

	incident            adminqueue.DefenseIncident
	stage               selfDefenseStage
	stageSince          time.Time
	stageDeadline       time.Time
	staggerUntil        time.Time
	ownsScheduler       bool
	travelRetries       int
	attackerLastSeenAt  time.Time
	completedGeneration uint64
	acceptedGeneration  uint64
	retiringGeneration  uint64
	retireReason        string
	retireToHome        bool

	pkMode      uint8
	pkModeKnown bool
	// pkModeSince là lúc server xác nhận chế độ PK HIỆN TẠI. Nó là mẫu số của
	// mốc 180 giây mà server bắt phải giữ trước khi cho quay về Hoà Bình; xem
	// selfDefensePKPracticeFloor.
	pkModeSince time.Time
	// [FIX_PK_RESTORE 2026-09-03] TRẢ VỀ LUYỆN CÔNG LÀ MỘT VIỆC BỀN, KHÔNG
	// PHẢI MỘT PHẦN CỦA LƯỢT ĐÁNH TRẢ.
	//
	// Bản trước để ba biến đếm này nằm trong selfDefenseRetaliation, mà
	// clearRetaliation() xoá sạch cả bản ghi. Hết ba lần thử là nhân vật mang
	// chế độ PK bang tới hết phiên: đo trên log 03/09/2026, 6 lượt
	// SELF_DEFENSE_RETALIATION_STARTED và 0 lượt trả về Hoà Bình; hai nhân vật
	// 666a33e1d3fa và 97780996c30e còn ở PK lúc 20:53:50 sau khi bật lúc
	// 20:34:30 — đúng mục 4 và 5 của vận hành ("5 phút sau quay lại nó vẫn
	// đang ở PK phe, không tự tắt PK và quay về bãi train").
	//
	// Vì sao ba lần là không đủ, theo đúng engine: server chỉ nhận nhánh về
	// Hoà Bình khi đã giữ chế độ hiện tại đủ PKStateChangeLimitTime = 180 giây
	// (kplayerpk.cpp:476), và nó bị nuốt hẳn khi script bản đồ bật
	// m_bForbidClientChangePKFlag (kplayerpk.cpp:469). Cả hai điều kiện đó TỰ
	// HẾT theo thời gian hoặc khi rời map — nên câu trả lời đúng là thử lại có
	// nhịp lùi, không phải bỏ cuộc.
	//
	// Cái giá: đúng một gói mỗi lần thử, nhịp lùi tới trần
	// selfDefensePKRestoreMaxGap. Không có lượt nào giữ lease.
	pkRestoreDue      bool
	pkRestoreNextAt   time.Time
	pkRestoreAttempts int

	pkModeMapTemplateID   int32
	pkModeSubWorldID      int32
	pkValue               int32
	pkValueKnown          bool
	pkObservationSequence uint64

	pkSendAttempts int
	pkAckDeadline  time.Time
	pkNextEnsureAt time.Time
	// pkWantState là chế độ PK đã chốt cho lượt phản kháng hiện tại: 0 nghĩa là
	// chưa chốt. Xem desiredPKState.
	pkWantState uint8

	pkResetRequestID           string
	pkResetRequestedAt         time.Time
	pkResetObservationSequence uint64
	pkResetStaleRetrySequence  uint64
	pkResetGeneration          uint64
	pkResetRetryGeneration     uint64
	pkResetRetryExpected       int32
	pkResetSubmitAttempts      int
	pkResetNextAt              time.Time

	// retaliation là đường đánh trả TẠI CHỖ, độc lập với sự vụ toàn hạm đội.
	// Xem self_defense_retaliate.go.
	retaliation selfDefenseRetaliation
}

func newSelfDefenseController(bot *Bot) *selfDefenseController {
	return &selfDefenseController{bot: bot}
}

func loadSelfDefenseDecision(role string, generation uint64) (selfDefenseDecision, bool) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" || generation == 0 {
		return selfDefenseDecision{}, false
	}
	processDefenseDecisions.RLock()
	defer processDefenseDecisions.RUnlock()
	decisions := processDefenseDecisions.byRole[key]
	decision, found := decisions[generation]
	return decision, found
}

func commitSelfDefenseDecision(role string, generation uint64, accepted bool,
	reason string, now time.Time) selfDefenseDecision {
	key := strings.ToLower(strings.TrimSpace(role))
	decision := selfDefenseDecision{accepted: accepted, reason: reason, decided: now}
	if key == "" || generation == 0 {
		return decision
	}
	processDefenseDecisions.Lock()
	defer processDefenseDecisions.Unlock()
	decisions := processDefenseDecisions.byRole[key]
	if decisions == nil {
		decisions = make(map[uint64]selfDefenseDecision)
		processDefenseDecisions.byRole[key] = decisions
	}
	if existing, found := decisions[generation]; found {
		return existing
	}
	decisions[generation] = decision
	for oldGeneration := range decisions {
		if oldGeneration+2 < generation {
			delete(decisions, oldGeneration)
		}
	}
	return decision
}

func (d *selfDefenseController) register() error {
	if d == nil || d.bot == nil || d.bot.scheduler == nil {
		return nil
	}
	return d.bot.scheduler.Register(TaskRegistration{
		Definition: TaskDefinition{
			TaskID: TaskIDSelfDefense, TaskGroup: TaskGroupEmergency,
			Priority: TaskPrioritySelfDefense,
			RequiredSnapshots: []SnapshotKind{
				SnapshotLogin, SnapshotCharacter, SnapshotEquipment,
				SnapshotOrganization, SnapshotWorld, SnapshotSkills,
			},
			RequiredLeases:      []LeaseKind{LeaseAction, LeaseMovement},
			EventConflictPolicy: EventConflictAllow,
			WatchdogTimeout:     selfDefenseWatchdog,
			Description:         "Gather the licensed fleet and defend an attacked training party",
		},
		Reconcile: d.reconcile,
		Step:      d.step,
		Recover:   d.recover,
	})
}

func (d *selfDefenseController) ObservePacket(packet gsprotocol.Packet, now time.Time) {
	if d == nil {
		return
	}
	switch packet.Protocol {
	case gspk.ProtocolNormalFlagS2C, gspk.ProtocolLegacyFlagS2C:
		flag, err := gspk.ParseNormalFlag(packet.Payload)
		if err != nil {
			return
		}
		changed := !d.pkModeKnown || d.pkMode != flag
		if changed {
			d.pkModeSince = now
		}
		d.pkMode = flag
		d.pkModeKnown = true
		if d.bot != nil && d.bot.world != nil {
			d.pkModeMapTemplateID = d.bot.world.MapTemplateID()
			d.pkModeSubWorldID = d.bot.world.MapIndex()
		}
		if changed && d.bot != nil && d.bot.log != nil {
			d.bot.log.Debug("SELF_DEFENSE_PK_MODE", "mode", flag,
				"map_id", d.pkModeMapTemplateID, "subworld_id", d.pkModeSubWorldID,
				"incident_generation", d.incident.Generation)
		}
	case gspk.ProtocolPKValueS2C:
		value, err := gspk.ParsePKValue(packet.Payload)
		if err != nil {
			return
		}
		changed := !d.pkValueKnown || d.pkValue != value
		d.pkValue = value
		d.pkValueKnown = true
		d.pkObservationSequence++
		if d.pkObservationSequence == 0 {
			d.pkObservationSequence = 1
		}
		if changed && d.bot != nil && d.bot.log != nil {
			d.bot.log.Debug("SELF_DEFENSE_PK_VALUE", "value", value,
				"reset_required", value > 8, "incident_generation", d.incident.Generation)
		}
	}
}

func (d *selfDefenseController) reconcile(context TaskContext) TaskEvaluation {
	if d == nil || d.bot == nil || d.bot.operations == nil ||
		!d.bot.config.CombatShadow || !d.bot.config.CombatCast {
		d.teardown(context.Now, "feature_disabled")
		return taskNotApplicable("self_defense_disabled")
	}
	if d.retiringGeneration != 0 {
		if d.scheduledActivityPreempts() {
			d.completedGeneration = d.retiringGeneration
			d.teardown(context.Now, "scheduled_activity_preempted_retirement")
			return taskNotApplicable("phase7_activity_has_priority")
		}
		return d.retirementEvaluation(context)
	}
	incident, active := d.bot.operations.ActiveDefenseIncident(context.Now)
	if !active {
		if d.scheduledActivityPreempts() {
			if d.incident.Generation != 0 {
				d.completedGeneration = d.incident.Generation
				d.teardown(context.Now, "scheduled_activity_preempted")
			}
			// [FIX_DEFEND_DURING_ACTIVITY 2026-09-03] Hoạt động theo lịch giành
			// quyền trên SỰ VỤ TOÀN HẠM ĐỘI — đi cứu đồng bang ở bản đồ khác —
			// chứ KHÔNG giành quyền trên phản xạ "đang bị đánh thì đánh lại".
			//
			// Chốt vận hành §6.6: trên đường tham gia hoạt động mà gặp địch thì
			// dừng tuyến, PK ngay. Client cũng đúng như thế: AutoAi::RunAutoAttack
			// (kautoai.cpp:454-462) lấy GetLastDamageNpcIdx() làm mục tiêu TRƯỚC
			// cả vòng quét, và không có nhánh nào hỏi "đang bận hoạt động không".
			//
			// Nhánh này còn giữ luôn việc TRẢ CHẾ ĐỘ PK (reconcilePKRestore nằm
			// trong reconcileRetaliation). Bỏ qua nó nghĩa là một nhân vật đã bật
			// PK Bang lúc bị đánh sẽ mang chế độ đó tới hết phiên khi cửa sổ Tống
			// Kim mở — đúng lỗi đã thấy ngày 03/09/2026: char_id=460af0f38a1a
			// SELF_DEFENSE_PK_RESTORE_ARMED lúc 20:30:34 rồi không bao giờ có
			// _SENT, trong khi cả 5 đồng đội đã _DONE lúc 20:32:49.
			if evaluation, handled := d.reconcileRetaliation(context); handled {
				return evaluation
			}
			return taskNotApplicable("phase7_activity_has_priority")
		}
		if d.ownsScheduler && d.incident.Generation != 0 {
			d.beginRetirement(context.Now, "incident_expired", true)
			return d.retirementEvaluation(context)
		}
		d.teardown(context.Now, "incident_expired")
		// Không có sự vụ toàn hạm đội, nhưng chính mình vừa bị người chơi khác
		// đánh: bật PK bang hội tại chỗ rồi đánh trả, không gọi ai tới.
		if evaluation, handled := d.reconcileRetaliation(context); handled {
			return evaluation
		}
		return taskNotApplicable("no_active_defense_incident")
	}
	d.clearRetaliation()
	if incident.Generation == d.completedGeneration {
		return taskNotApplicable("defense_incident_complete_or_skipped")
	}
	issuedAt := time.Unix(0, incident.IssuedAtUnixNano)
	if !d.bot.loginReadyAt.IsZero() && issuedAt.Before(d.bot.loginReadyAt) {
		const reason = "reconnected_after_incident_issued"
		if _, found := loadSelfDefenseDecision(d.bot.role, incident.Generation); !found {
			commitSelfDefenseDecision(d.bot.role, incident.Generation, false, reason, context.Now)
		}
		d.completedGeneration = incident.Generation
		d.bot.log.Event("SELF_DEFENSE_READINESS_DECISION",
			"generation", incident.Generation, "decision", activityReadinessSkipped,
			"reason", reason, "incident_issued_at", issuedAt.Format(time.RFC3339Nano),
			"login_ready_at", d.bot.loginReadyAt.Format(time.RFC3339Nano), "outbound", false)
		return taskNotApplicable("defense_incident_skipped_not_ready:" + reason)
	}
	if decision, found := loadSelfDefenseDecision(d.bot.role, incident.Generation); found {
		if !decision.accepted {
			d.completedGeneration = incident.Generation
			return taskNotApplicable("defense_incident_skipped_not_ready:" + decision.reason)
		}
		d.acceptedGeneration = incident.Generation
	}
	if d.scheduledActivityPreempts() {
		if d.incident.Generation != 0 {
			d.completedGeneration = d.incident.Generation
			d.teardown(context.Now, "scheduled_activity_preempted")
		}
		return taskNotApplicable("phase7_activity_has_priority")
	}
	snapshot, snapshotKnown := taskServerSnapshot(context.Snapshot)
	if !snapshotKnown {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if !snapshot.Organization.Tong.Meta.Known {
		return taskWaitingData("organization_membership_unknown")
	}
	if incident.TongID == 0 || snapshot.Organization.Tong.TongID != incident.TongID {
		if d.ownsScheduler {
			d.teardown(context.Now, "different_tong_incident")
		}
		decision := commitSelfDefenseDecision(d.bot.role, incident.Generation, false,
			"defense_incident_for_other_tong", context.Now)
		d.completedGeneration = incident.Generation
		d.bot.log.Event("SELF_DEFENSE_READINESS_DECISION",
			"generation", incident.Generation, "decision", activityReadinessSkipped,
			"reason", decision.reason, "outbound", false)
		return taskNotApplicable("defense_incident_for_other_tong")
	}
	if incident.Generation != d.incident.Generation {
		d.acceptIncident(incident, context.Now)
	}
	if !d.ownsScheduler {
		if d.acceptedGeneration == incident.Generation {
			d.activate(context.Now)
		} else {
			if blocker := d.startBlocker(context.Snapshot, context.Now); blocker != "" {
				decision := commitSelfDefenseDecision(d.bot.role, incident.Generation,
					false, blocker, context.Now)
				d.completedGeneration = incident.Generation
				d.bot.log.Event("SELF_DEFENSE_READINESS_DECISION",
					"generation", incident.Generation, "decision", activityReadinessSkipped,
					"reason", decision.reason, "outbound", false)
				return taskNotApplicable("defense_incident_skipped_not_ready:" + decision.reason)
			}
			decision := commitSelfDefenseDecision(d.bot.role, incident.Generation,
				true, "required_combat_profile_ready", context.Now)
			if !decision.accepted {
				d.completedGeneration = incident.Generation
				return taskNotApplicable("defense_incident_skipped_not_ready:" + decision.reason)
			}
			d.acceptedGeneration = incident.Generation
			d.bot.log.Event("SELF_DEFENSE_READINESS_DECISION",
				"generation", incident.Generation, "decision", activityReadinessReady,
				"reason", "required_combat_profile_ready", "outbound", false)
			d.activate(context.Now)
		}
	}
	if context.Now.UnixNano() >= d.incident.DeadlineUnixNano {
		d.completedGeneration = d.incident.Generation
		d.beginRetirement(context.Now, "incident_deadline", true)
		return d.retirementEvaluation(context)
	}
	if d.bot.sessionRecoveryReason != "" || d.bot.lifecycleBlocked || d.bot.postRevivePending ||
		d.bot.CharacterLifeState() != CharacterLifeAlive {
		return TaskEvaluation{Status: TaskStatusWaitingData,
			TriggerReason: "defense_lifecycle_wait", BlockReason: "character_not_stable",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey()}
	}
	if d.bot.world.MapTemplateID() != d.incident.MapTemplateID && d.stage != selfDefenseTravel {
		d.transition(context.Now, selfDefenseTravel, "map_mismatch")
	}
	if d.stage == selfDefenseCombat && d.bot.world.MapTemplateID() == d.incident.MapTemplateID &&
		!d.defensePKModeConfirmed() &&
		(d.pkNextEnsureAt.IsZero() || !context.Now.Before(d.pkNextEnsureAt)) {
		d.pkSendAttempts = 0
		d.pkAckDeadline = time.Time{}
		d.transition(context.Now, selfDefenseEnablePK, "pk_mode_not_engaged")
	}

	switch d.stage {
	case selfDefenseStagger:
		if context.Now.Before(d.staggerUntil) {
			return TaskEvaluation{Status: TaskStatusWaitingExternal,
				TriggerReason: "defense_stagger", BlockReason: "fleet_packet_smoothing",
				NextEligibleAt: d.staggerUntil, PeriodKey: d.periodKey()}
		}
		return d.readyEvaluation("defense_stagger_complete")
	case selfDefenseTravel, selfDefenseFormation:
		// [FIX_DEFENSE_FORMATION_BLOCKS_FIGHT 2026-09-03] ĐÃ ĐỨNG CẠNH KẺ TẤN
		// CÔNG THÌ ĐÁNH NGAY, KHÔNG ĐI XẾP ĐỘI HÌNH TRƯỚC.
		//
		// formationTarget() đẩy nhân vật ra một chỗ trên vành 120-450 MPS quanh
		// điểm sự vụ. Với người đang ở xa thì đó là việc ĐI đúng đắn — nó giữ
		// cho cả đội không chồng lên nhau khi ập tới. Nhưng với người ĐANG
		// ĐỨNG NGAY ĐÓ và kẻ tấn công đã ở trong tầm, nó là một chuyến đi
		// ngược: bot quay lưng chạy ra vành rồi mới quay lại đánh.
		//
		// Client không có bước này. AutoAi::RunAutoAttack (kautoai.cpp:451-461)
		// lấy GetLastDamageNpcIdx(), thử AutoAi::PlayerCanAttack — chỉ ba phép
		// kiểm: chưa chết/hồi sinh, InEyeshot, quan hệ địch (kautoai.cpp:1045-
		// 1058) — rồi nhắm luôn trong cùng nhịp. Không có khái niệm đội hình.
		//
		// Đây cũng là luật vận hành đã chốt: đứng tại vị trí mà có địch thì
		// đánh ngay; tập hợp là điều kiện của việc ĐI, không phải của việc ĐÁNH.
		if d.bot.world.MapTemplateID() == d.incident.MapTemplateID &&
			d.attackerPresent(context.Now) {
			d.attackerLastSeenAt = context.Now
			// Chế độ PK đã đúng thì vào đánh ngay trong chính nhịp này; chưa
			// đúng thì sang nhánh bật PK, nhánh đó đã có đủ hạn và trần thử
			// lại riêng. Không gọi đệ quy lại hàm đánh giá.
			if d.defensePKModeConfirmed() {
				d.transition(context.Now, selfDefenseCombat, "attacker_already_in_reach")
				return d.combatEvaluation(context)
			}
			d.transition(context.Now, selfDefenseEnablePK, "attacker_already_in_reach")
			return d.readyEvaluation("enable_butcher_required")
		}
		return d.waitOrReadyEvaluation(context, d.stage.String())
	case selfDefenseEnablePK:
		if d.defensePKModeConfirmed() {
			d.transition(context.Now, selfDefenseCombat, "pk_mode_confirmed")
			return d.combatEvaluation(context)
		}
		if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
			d.bot.log.Event("SELF_DEFENSE_PK_ENABLE_TIMEOUT",
				"generation", d.incident.Generation, "attempts", d.pkSendAttempts,
				"map_id", d.bot.world.MapTemplateID(), "outbound", false)
			d.transition(context.Now, selfDefenseCombat, "pk_enable_timeout_bounded")
			return d.combatEvaluation(context)
		}
		if !d.pkAckDeadline.IsZero() && context.Now.Before(d.pkAckDeadline) {
			return d.waitEvaluation(context, "defense:pk_ack", "waiting_pk_mode_ack",
				minTime(context.Now.Add(selfDefensePollInterval), d.pkAckDeadline))
		}
		if d.pkSendAttempts >= 3 {
			d.pkNextEnsureAt = context.Now.Add(selfDefensePKEnsureGap)
			d.transition(context.Now, selfDefenseCombat, "pk_ack_timeout_bounded")
			return d.combatEvaluation(context)
		}
		return d.readyEvaluation("enable_butcher_required")
	case selfDefenseCombat:
		return d.combatEvaluation(context)
	case selfDefenseReleasePK, selfDefenseReturnHome:
		return d.retirementEvaluation(context)
	default:
		return taskNotApplicable("defense_inactive")
	}
}

func (d *selfDefenseController) combatEvaluation(context TaskContext) TaskEvaluation {
	if d.attackerPresent(context.Now) {
		d.attackerLastSeenAt = context.Now
	} else if !d.attackerLastSeenAt.IsZero() &&
		!context.Now.Before(d.attackerLastSeenAt.Add(selfDefenseCombatQuiet)) {
		generation := d.incident.Generation
		d.completedGeneration = generation
		d.beginRetirement(context.Now, "attacker_quiet_timeout", true)
		if d.bot != nil && d.bot.log != nil {
			d.bot.log.Event("SELF_DEFENSE_COMBAT_COMPLETE", "generation", generation,
				"reason", "attacker_absent", "quiet_seconds", int(selfDefenseCombatQuiet.Seconds()))
		}
		return d.retirementEvaluation(context)
	}
	if d.pollPKReset(context.Now) {
		return d.readyEvaluation("pk_value_reset_required")
	}
	if d.pkResetRequestID != "" {
		return TaskEvaluation{Status: TaskStatusWaitingReceipt,
			TriggerReason: "pk_reset_receipt_pending", BlockReason: "admin_operation_pending",
			NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
			PendingOperation: d.pkResetRequestID, Receipt: d.pkResetRequestID,
			Result: fmt.Sprintf("attacker_player=%d", d.incident.AttackerPlayerID)}
	}
	return TaskEvaluation{Status: TaskStatusWaitingExternal,
		TriggerReason: "defense_combat_active", BlockReason: "phase6_combat_owns_actions",
		NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
		Result: fmt.Sprintf("attacker_player=%d", d.incident.AttackerPlayerID)}
}

func (d *selfDefenseController) retirementEvaluation(context TaskContext) TaskEvaluation {
	if d == nil || !d.ownsScheduler || d.retiringGeneration == 0 {
		return taskNotApplicable("defense_retirement_inactive")
	}
	if d.stage == selfDefenseReleasePK && d.pkModeKnown && d.pkMode == gspk.StatePractice {
		if d.retireToHome && d.bot != nil && d.bot.config.HomeMapID > 0 && d.bot.world != nil &&
			d.bot.world.MapTemplateID() != d.bot.config.HomeMapID {
			d.transition(context.Now, selfDefenseReturnHome, "pk_mode_released")
		} else {
			d.finishRetirement(context.Now, "pk_mode_released")
			return taskNotApplicable("defense_retirement_complete")
		}
	}
	if d.stage == selfDefenseReturnHome && d.bot != nil && d.bot.world != nil &&
		d.bot.world.MapTemplateID() == d.bot.config.HomeMapID {
		d.finishRetirement(context.Now, "home_map_reached")
		return taskNotApplicable("defense_home_reached")
	}
	return d.readyEvaluation("defense_" + d.stage.String())
}

func (d *selfDefenseController) step(context TaskStepContext) TaskStepResult {
	retiring := d != nil && d.retiringGeneration != 0 &&
		(d.stage == selfDefenseReleasePK || d.stage == selfDefenseReturnHome)
	if result, handled := d.stepRetaliation(context); handled {
		return result
	}
	if d == nil || !d.ownsScheduler || !retiring && !d.incident.Active(context.Now) {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "defense_incident_inactive"}
	}
	if !retiring && d.acceptedGeneration != d.incident.Generation {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "defense_incident_not_accepted"}
	}
	switch d.stage {
	case selfDefenseStagger:
		if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
			d.transition(context.Now, selfDefenseFormation, "already_on_incident_map")
		} else {
			d.transition(context.Now, selfDefenseTravel, "stagger_complete")
		}
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_stage_advanced",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	case selfDefenseTravel:
		return d.stepTravel(context)
	case selfDefenseFormation:
		return d.stepFormation(context)
	case selfDefenseEnablePK:
		return d.stepEnablePK(context)
	case selfDefenseCombat:
		return d.stepPKReset(context)
	case selfDefenseReleasePK:
		return d.stepReleasePK(context)
	case selfDefenseReturnHome:
		return d.stepReturnHome(context)
	default:
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "defense_inactive"}
	}
}

func (d *selfDefenseController) stepTravel(context TaskStepContext) TaskStepResult {
	if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseFormation, "incident_map_reached")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_map_reached",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
		d.travelRetries++
		d.bot.traveler.Reset(context.Now, "self_defense_travel_retry")
		d.bot.mover.Reset(context.Now, "self_defense_travel_retry")
		d.stageDeadline = boundedDefenseDeadline(context.Now, selfDefenseTravelAttempt,
			d.incident.DeadlineUnixNano)
		d.bot.log.Event("SELF_DEFENSE_TRAVEL_RETRY", "generation", d.incident.Generation,
			"attempt", d.travelRetries, "map_id", d.bot.world.MapTemplateID(),
			"target_map_id", d.incident.MapTemplateID)
	}
	d.bot.traveler.TickTo(context.Now, d.incident.MapTemplateID)
	d.bot.mover.Tick(context.Now)
	if err := d.bot.traveler.TakeSendError(); err != nil {
		d.bot.log.Error("SELF_DEFENSE_TRAVEL_ERROR", "generation", d.incident.Generation,
			"error", err)
	}
	return d.waitStep("defense:travel", d.bot.traveler.Phase(),
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepFormation(context TaskStepContext) TaskStepResult {
	if d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseTravel, "formation_map_lost")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_map_lost",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	target := d.formationTarget()
	self, known := d.bot.world.Self()
	if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
		fields := []any{
			"generation", d.incident.Generation, "position_known", known,
			"target_x", target.X, "target_y", target.Y,
		}
		if known {
			distance := mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y}, target)
			fields = append(fields, "distance", int(distance), "x", self.Position.X, "y", self.Position.Y)
		}
		d.bot.log.Event("SELF_DEFENSE_FORMATION_TIMEOUT", fields...)
		if d.bot.mover.Busy() {
			d.bot.mover.Stop(context.Now, "self_defense_formation_timeout")
		}
		d.transition(context.Now, selfDefenseEnablePK, "formation_timeout_bounded")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_formation_timeout",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if !known {
		return d.waitStep("defense:formation", "self_position_unknown",
			context.Now.Add(selfDefensePollInterval), true)
	}
	distance := mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y}, target)
	arrive := d.bot.config.ArriveRadius
	if arrive < 96 {
		arrive = 96
	}
	if distance <= arrive {
		if d.bot.mover.Busy() {
			d.bot.mover.Stop(context.Now, "self_defense_formation_reached")
		}
		d.transition(context.Now, selfDefenseEnablePK, "formation_reached")
		return TaskStepResult{Status: TaskStatusReady, TriggerReason: "defense_formation_reached",
			PeriodKey: d.periodKey(), Result: d.stage.String()}
	}
	if d.bot.mover.Busy() {
		d.bot.mover.Tick(context.Now)
	} else {
		d.bot.mover.GoTo(context.Now, target, true)
	}
	return d.waitStep("defense:formation", fmt.Sprintf("distance=%d", int(distance)),
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepEnablePK(context TaskStepContext) TaskStepResult {
	if d.defensePKModeConfirmed() {
		d.transition(context.Now, selfDefenseCombat, "pk_mode_already_confirmed")
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_combat_active", NextEligibleAt: context.Now.Add(selfDefensePollInterval),
			PeriodKey: d.periodKey()}
	}
	want := d.desiredPKState()
	packet := gspk.BuildFlag(want)
	if packet == nil {
		d.transition(context.Now, selfDefenseCombat, "pk_state_invalid")
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_combat_active", NextEligibleAt: context.Now.Add(selfDefensePollInterval),
			PeriodKey: d.periodKey()}
	}
	if err := d.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return d.waitStep("defense:pk_send", "send_throttled",
				context.Now.Add(250*time.Millisecond), true)
		}
		d.pkSendAttempts++
		d.bot.log.Error("SELF_DEFENSE_PK_SEND_FAIL", "generation", d.incident.Generation,
			"attempt", d.pkSendAttempts, "error", err)
		return d.waitStep("defense:pk_send", "send_failed",
			context.Now.Add(selfDefensePKRetryGap), true)
	}
	d.pkSendAttempts++
	d.pkAckDeadline = context.Now.Add(selfDefensePKAckWait)
	d.bot.log.Event("SELF_DEFENSE_PK_MODE_SENT", "generation", d.incident.Generation,
		"pk_state", want, "attempt", d.pkSendAttempts, "bytes", len(packet), "outbound", true)
	return d.waitStep("defense:pk_ack", "packet_sent",
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepPKReset(context TaskStepContext) TaskStepResult {
	if d.bot.operations == nil || !d.pkValueKnown || d.pkValue <= 8 ||
		d.pkResetRequestID != "" || context.Now.Before(d.pkResetNextAt) {
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "defense_combat_active", NextEligibleAt: context.Now.Add(selfDefensePollInterval),
			PeriodKey: d.periodKey()}
	}
	generation := d.pkResetRetryGeneration
	if generation == 0 || d.pkResetRetryExpected != d.pkValue {
		d.pkResetRetryGeneration = 0
		d.pkResetRetryExpected = 0
		d.pkResetSubmitAttempts = 0
		if unixMilli := context.Now.UnixMilli(); unixMilli > 0 {
			generation = uint64(unixMilli)
		}
		// The active incident is durable across process restarts, so it is also a
		// useful floor when the host wall clock moved backwards.
		if generation < d.incident.Generation {
			generation = d.incident.Generation
		}
		if generation <= d.pkResetGeneration {
			generation = d.pkResetGeneration + 1
		}
	}
	requestID, err := d.bot.operations.RequestResetPKValue(
		d.bot.role, d.pkValue, generation, context.Now)
	if err != nil {
		d.pkResetGeneration = generation
		d.pkResetRetryGeneration = generation
		d.pkResetRetryExpected = d.pkValue
		d.pkResetSubmitAttempts++
		d.pkResetNextAt = context.Now.Add(selfDefenseResetRetryGap)
		fenced := d.pkResetSubmitAttempts >= 3
		if fenced {
			// The queue append may have completed before Sync/Close reported an
			// error. Reuse one generation only for bounded retries, then require a
			// fresh authoritative PK packet instead of creating an unbounded loop.
			d.pkResetObservationSequence = d.pkObservationSequence
			d.pkResetRetryGeneration = 0
			d.pkResetRetryExpected = 0
			d.pkResetSubmitAttempts = 0
		}
		d.bot.log.Error("SELF_DEFENSE_PK_RESET_REQUEST_FAIL", "generation", generation,
			"expected_pk", d.pkValue, "error", err,
			"retry_same_generation", !fenced, "observation_fenced", fenced)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "pk_reset_request_failed", BlockReason: err.Error(),
			NextEligibleAt: d.pkResetNextAt, PeriodKey: d.periodKey()}
	}
	d.pkResetRetryGeneration = 0
	d.pkResetRetryExpected = 0
	d.pkResetSubmitAttempts = 0
	d.pkResetRequestID = requestID
	d.pkResetRequestedAt = context.Now
	d.pkResetObservationSequence = d.pkObservationSequence
	d.pkResetGeneration = generation
	d.bot.log.Event("SELF_DEFENSE_PK_RESET_REQUESTED", "request", requestID,
		"generation", generation, "expected_pk", d.pkValue, "outbound", false)
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "pk_reset_receipt_pending", BlockReason: "admin_operation_pending",
		NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey(),
		PendingOperation: requestID, Receipt: requestID}
}

func (d *selfDefenseController) stepReleasePK(context TaskStepContext) TaskStepResult {
	if d.pkModeKnown && d.pkMode == gspk.StatePractice {
		return TaskStepResult{Status: TaskStatusReady,
			TriggerReason: "defense_pk_mode_released", PeriodKey: d.periodKey()}
	}
	if !d.pkAckDeadline.IsZero() && context.Now.Before(d.pkAckDeadline) {
		return d.waitStep("defense:release_pk_ack", "waiting_practice_mode_ack",
			minTime(context.Now.Add(selfDefensePollInterval), d.pkAckDeadline), true)
	}
	if d.pkSendAttempts >= 3 {
		d.bot.log.Event("SELF_DEFENSE_PK_RELEASE_TIMEOUT",
			"generation", d.retiringGeneration, "attempts", d.pkSendAttempts,
			"map_id", d.bot.world.MapTemplateID(), "outbound", false)
		if d.retireToHome && d.bot.config.HomeMapID > 0 &&
			d.bot.world.MapTemplateID() != d.bot.config.HomeMapID {
			d.transition(context.Now, selfDefenseReturnHome, "pk_release_timeout_bounded")
			return TaskStepResult{Status: TaskStatusReady,
				TriggerReason: "defense_return_home_required", PeriodKey: d.periodKey()}
		}
		d.finishRetirement(context.Now, "pk_release_timeout_bounded")
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "defense_retirement_complete"}
	}
	packet := gspk.BuildFlag(gspk.StatePractice)
	if err := d.bot.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return TaskStepResult{Status: TaskStatusCooldown,
				TriggerReason:  "defense_pk_release_throttled",
				NextEligibleAt: context.Now.Add(250 * time.Millisecond), PeriodKey: d.periodKey()}
		}
		d.pkSendAttempts++
		d.bot.log.Error("SELF_DEFENSE_PK_RELEASE_FAIL", "generation", d.retiringGeneration,
			"attempt", d.pkSendAttempts, "error", err)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "defense_pk_release_failed", BlockReason: err.Error(),
			NextEligibleAt: context.Now.Add(selfDefensePKRetryGap), PeriodKey: d.periodKey()}
	}
	d.pkSendAttempts++
	d.pkAckDeadline = context.Now.Add(selfDefensePKAckWait)
	d.bot.log.Event("SELF_DEFENSE_PK_PRACTICE_SENT", "generation", d.retiringGeneration,
		"attempt", d.pkSendAttempts, "outbound", true)
	return d.waitStep("defense:release_pk_ack", "packet_sent",
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) stepReturnHome(context TaskStepContext) TaskStepResult {
	if d.bot == nil || d.bot.world == nil || d.bot.traveler == nil || d.bot.config.HomeMapID <= 0 {
		d.finishRetirement(context.Now, "home_map_unavailable")
		return TaskStepResult{Status: TaskStatusParked,
			TriggerReason: "defense_home_unavailable", BlockReason: "home_map_not_configured"}
	}
	if d.bot.world.MapTemplateID() == d.bot.config.HomeMapID {
		d.finishRetirement(context.Now, "home_map_reached")
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "defense_home_reached", Result: d.bot.config.HomeMapName}
	}
	if !d.stageDeadline.IsZero() && !context.Now.Before(d.stageDeadline) {
		d.bot.traveler.Reset(context.Now, "self_defense_return_home_retry")
		d.bot.mover.Reset(context.Now, "self_defense_return_home_retry")
		d.stageDeadline = context.Now.Add(selfDefenseTravelAttempt)
		d.bot.log.Event("SELF_DEFENSE_RETURN_HOME_RETRY",
			"generation", d.retiringGeneration, "map_id", d.bot.world.MapTemplateID(),
			"home_map_id", d.bot.config.HomeMapID, "outbound", false)
	}
	d.bot.traveler.TickTo(context.Now, d.bot.config.HomeMapID)
	d.bot.mover.Tick(context.Now)
	if err := d.bot.traveler.TakeSendError(); err != nil {
		d.bot.log.Error("SELF_DEFENSE_RETURN_HOME_ERROR", "generation", d.retiringGeneration,
			"home_map_id", d.bot.config.HomeMapID, "error", err)
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "defense_return_home_failed", BlockReason: err.Error(),
			NextEligibleAt: context.Now.Add(selfDefensePollInterval), PeriodKey: d.periodKey()}
	}
	return d.waitStep("defense:return_home", d.bot.traveler.Phase(),
		context.Now.Add(selfDefensePollInterval), true)
}

func (d *selfDefenseController) pollPKReset(now time.Time) bool {
	if d.pkResetRequestID != "" {
		status, detail, tracking := inspectAdminOperation(d.bot.operations, d.pkResetRequestID)
		if tracking == adminOperationTrackingReceipt {
			requestID := d.pkResetRequestID
			d.pkResetRequestID = ""
			d.pkResetRequestedAt = time.Time{}
			d.pkResetNextAt = now.Add(selfDefenseResetRetryGap)
			if status == "OK" {
				d.bot.log.Event("SELF_DEFENSE_PK_RESET_OK", "request", requestID,
					"detail", detail, "generation", d.pkResetGeneration)
				// [GAMESTATE 2026-09-05] Tẩy pk đã được server xác nhận — dấu
				// vết theo GIỜ để chu kỳ check kế tiếp tính từ đây.
				if d.bot.role != "" {
					gameStateMarkHourly(d.bot.role, "last_pkreset_at", now)
				}
			} else {
				rejectedGeneration := d.pkResetGeneration
				reported, floor, stale := resetPKStaleGeneration(detail)
				validStale := status == "REJECTED" && stale &&
					reported == rejectedGeneration && floor > rejectedGeneration
				staleRetry := validStale && d.pkResetObservationSequence != 0 &&
					d.pkResetStaleRetrySequence != d.pkResetObservationSequence
				if validStale {
					d.pkResetGeneration = floor
				}
				if staleRetry {
					observationSequence := d.pkResetObservationSequence
					d.pkResetStaleRetrySequence = observationSequence
					// Lua rejects stale generations before creating a mutation
					// intent, so one bounded retry may safely reuse this PK value.
					d.pkResetObservationSequence = 0
					d.bot.log.Event("SELF_DEFENSE_PK_RESET_STALE_RETRY_ARMED",
						"request", requestID, "rejected_generation", reported,
						"server_generation_floor", floor,
						"observation_sequence", observationSequence,
						"retry_at", d.pkResetNextAt.Format(time.RFC3339Nano))
				}
				d.bot.log.Event("SELF_DEFENSE_PK_RESET_REJECTED", "request", requestID,
					"status", status, "detail", detail, "generation", rejectedGeneration,
					"same_observation_retry", staleRetry)
			}
		} else if tracking == adminOperationTrackingMissing && !d.pkResetRequestedAt.IsZero() &&
			!now.Before(d.pkResetRequestedAt.Add(selfDefensePKResetTimeout)) {
			requestID := d.pkResetRequestID
			waited := now.Sub(d.pkResetRequestedAt)
			d.pkResetRequestID = ""
			d.pkResetRequestedAt = time.Time{}
			d.pkResetNextAt = now.Add(selfDefenseResetRetryGap)
			d.bot.log.Error("SELF_DEFENSE_PK_RESET_TIMEOUT", "request", requestID,
				"status", "unknown", "generation", d.pkResetGeneration,
				"latest_pk", d.pkValue, "waited_seconds", int(waited.Seconds()),
				"retry", "requires_new_authoritative_pk_packet")
		}
		return false
	}
	if !d.pkValueKnown || d.pkValue <= 8 || now.Before(d.pkResetNextAt) {
		return false
	}
	// Unknown results and ordinary rejects require a fresh authoritative packet.
	// A validated stale-generation receipt may clear the stored sequence once,
	// because the server contract proves no mutation intent was written.
	return d.pkResetObservationSequence == 0 ||
		d.pkObservationSequence != d.pkResetObservationSequence
}

func resetPKStaleGeneration(detail string) (reported, floor uint64, ok bool) {
	matched, err := fmt.Sscanf(detail, "reset_pk_stale_generation:%d:%d", &reported, &floor)
	return reported, floor, err == nil && matched == 2 && reported > 0 &&
		floor > reported && floor <= 9007199254740991
}

func (d *selfDefenseController) recover(context TaskRecoveryContext) TaskRecoveryResult {
	if d == nil || d.bot == nil || !d.ownsScheduler {
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "defense_inactive"}
	}
	d.bot.traveler.Reset(context.Now, "self_defense_watchdog")
	d.bot.mover.Reset(context.Now, "self_defense_watchdog")
	if d.retiringGeneration != 0 {
		if d.stage == selfDefenseReturnHome {
			d.stageDeadline = context.Now.Add(selfDefenseTravelAttempt)
		} else {
			d.pkSendAttempts = 0
			d.pkAckDeadline = time.Time{}
			d.stageDeadline = context.Now.Add(3*selfDefensePKAckWait + 2*selfDefensePKRetryGap)
		}
		return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "bounded_defense_retirement_retry"}
	}
	if d.bot.world.MapTemplateID() == d.incident.MapTemplateID {
		d.transition(context.Now, selfDefenseFormation, "watchdog_retry")
	} else {
		d.transition(context.Now, selfDefenseTravel, "watchdog_retry")
	}
	return TaskRecoveryResult{Action: TaskRecoveryRetry, Detail: "bounded_defense_stage_retry"}
}

func (d *selfDefenseController) acceptIncident(incident adminqueue.DefenseIncident, now time.Time) {
	if d.incident.Generation != 0 {
		d.teardown(now, "incident_superseded")
	}
	d.acceptedGeneration = 0
	if decision, found := loadSelfDefenseDecision(d.bot.role, incident.Generation); found && decision.accepted {
		d.acceptedGeneration = incident.Generation
	}
	d.incident = incident
	d.stage = selfDefenseStagger
	d.stageSince = now
	// Sự vụ mới thì chọn lại chế độ PK từ đầu: kẻ tấn công khác, doanh trại khác.
	d.pkWantState = 0
	d.bot.log.Event("SELF_DEFENSE_INCIDENT_ACCEPTED", "generation", incident.Generation,
		"request", incident.RequestID, "map_id", incident.MapTemplateID,
		"x", incident.X, "y", incident.Y, "attacker_npc_id", incident.AttackerNPCID,
		"attacker_player_id", incident.AttackerPlayerID, "source_role", incident.SourceRole,
		"deadline", time.Unix(0, incident.DeadlineUnixNano).Format(time.RFC3339Nano))
}

func (d *selfDefenseController) activate(now time.Time) {
	d.ownsScheduler = true
	d.retiringGeneration = 0
	d.retireReason = ""
	d.retireToHome = false
	d.travelRetries = 0
	d.pkSendAttempts = 0
	d.pkAckDeadline = time.Time{}
	d.bot.traveler.Reset(now, "self_defense_activate")
	if d.bot.mover.Busy() {
		d.bot.mover.Stop(now, "self_defense_activate")
	}
	delay := d.staggerDelay()
	d.staggerUntil = now.Add(delay)
	d.stage = selfDefenseStagger
	d.stageSince = now
	d.stageDeadline = time.Time{}
	d.bot.log.Event("SELF_DEFENSE_ACTIVATED", "generation", d.incident.Generation,
		"stagger_ms", delay.Milliseconds(), "map_id", d.incident.MapTemplateID)
}

func (d *selfDefenseController) beginRetirement(now time.Time, reason string, returnHome bool) {
	if d == nil || d.bot == nil || d.incident.Generation == 0 {
		return
	}
	if d.retiringGeneration == d.incident.Generation {
		if returnHome {
			d.retireToHome = true
		}
		return
	}
	d.retiringGeneration = d.incident.Generation
	d.completedGeneration = d.incident.Generation
	d.retireReason = reason
	d.retireToHome = returnHome
	// Bị gọi đi TỪ BÃI LUYỆN thì lui về BÃI, không lui về thôn nhà.
	//
	// Về thôn là một chuyến đi phù nữa, và tuyến luyện cấp sẽ kéo ngược ra ngay
	// nhịp sau — đúng cái dao động luyện cấp ↔ về nhà đã đo được trên phase18.
	// Cứ đứng yên tại chỗ, FUTURE_TRAIN_MOVE_ROUTE tự đưa nhân vật về chỗ đứng
	// của nó.
	if returnHome && (d.bot.config.HomeMapID <= 0 || d.bot.world == nil ||
		d.bot.world.MapTemplateID() == d.bot.config.HomeMapID ||
		d.bot.training.HasTrainingAssignment()) {
		d.retireToHome = false
	}
	d.ownsScheduler = true
	d.pkSendAttempts = 0
	d.pkAckDeadline = time.Time{}
	d.pkNextEnsureAt = time.Time{}
	if d.bot.world == nil || d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		d.pkModeKnown = false
	}
	if d.bot.mover != nil && d.bot.mover.Busy() {
		d.bot.mover.Stop(now, "self_defense_retire_"+reason)
	}
	if d.bot.traveler != nil {
		d.bot.traveler.Reset(now, "self_defense_retire_"+reason)
	}
	d.transition(now, selfDefenseReleasePK, reason)
	if d.bot.log != nil {
		d.bot.log.Event("SELF_DEFENSE_RETIREMENT_STARTED",
			"generation", d.retiringGeneration, "reason", reason,
			"return_home", returnHome, "home_map_id", d.bot.config.HomeMapID,
			"outbound", false)
	}
}

func (d *selfDefenseController) finishRetirement(now time.Time, detail string) {
	if d == nil {
		return
	}
	generation := d.retiringGeneration
	reason := d.retireReason
	returnHome := d.retireToHome
	d.teardown(now, reason+":"+detail)
	if d.bot != nil && d.bot.log != nil {
		d.bot.log.Event("SELF_DEFENSE_RETIREMENT_COMPLETE",
			"generation", generation, "reason", reason, "detail", detail,
			"returned_home", returnHome && d.bot.world != nil &&
				d.bot.world.MapTemplateID() == d.bot.config.HomeMapID,
			"outbound", false)
	}
}

func (d *selfDefenseController) teardown(now time.Time, reason string) {
	if d == nil {
		return
	}
	if d.incident.Generation == 0 {
		d.ownsScheduler = false
		d.acceptedGeneration = 0
		d.retiringGeneration = 0
		d.retireReason = ""
		d.retireToHome = false
		return
	}
	old := d.incident
	oldStage := d.stage
	if d.bot != nil {
		if d.bot.mover != nil && d.bot.mover.Busy() {
			d.bot.mover.Stop(now, "self_defense_"+reason)
		}
		if d.bot.traveler != nil {
			d.bot.traveler.Reset(now, "self_defense_"+reason)
		}
		if d.bot.log != nil {
			resume := "profile_or_train"
			if d.scheduledActivityPreempts() {
				resume = "scheduled_activity"
			}
			d.bot.log.Event("SELF_DEFENSE_RELEASED", "generation", old.Generation,
				"stage", oldStage.String(), "reason", reason, "resume", resume)
		}
	}
	d.incident = adminqueue.DefenseIncident{}
	d.stage = selfDefenseIdle
	d.stageSince = time.Time{}
	d.stageDeadline = time.Time{}
	d.staggerUntil = time.Time{}
	d.ownsScheduler = false
	d.travelRetries = 0
	d.pkSendAttempts = 0
	d.pkAckDeadline = time.Time{}
	d.pkNextEnsureAt = time.Time{}
	d.attackerLastSeenAt = time.Time{}
	d.acceptedGeneration = 0
	d.retiringGeneration = 0
	d.retireReason = ""
	d.retireToHome = false
}

func (d *selfDefenseController) transition(now time.Time, stage selfDefenseStage, reason string) {
	if d.stage == stage {
		return
	}
	previous := d.stage
	enteredAt := d.stageSince
	d.stage = stage
	d.stageSince = now
	switch stage {
	case selfDefenseTravel:
		d.stageDeadline = boundedDefenseDeadline(now, selfDefenseTravelAttempt,
			d.incident.DeadlineUnixNano)
	case selfDefenseFormation:
		d.bot.traveler.Reset(now, "self_defense_formation")
		d.stageDeadline = boundedDefenseDeadline(now, selfDefenseFormationLimit,
			d.incident.DeadlineUnixNano)
	case selfDefenseEnablePK:
		d.stageDeadline = boundedDefenseDeadline(now, 3*selfDefensePKAckWait+2*selfDefensePKRetryGap,
			d.incident.DeadlineUnixNano)
		d.pkAckDeadline = time.Time{}
	case selfDefenseCombat:
		d.stageDeadline = time.Unix(0, d.incident.DeadlineUnixNano)
		d.pkNextEnsureAt = now.Add(selfDefensePKEnsureGap)
		d.attackerLastSeenAt = now
	case selfDefenseReleasePK:
		d.stageDeadline = now.Add(3*selfDefensePKAckWait + 2*selfDefensePKRetryGap)
		d.pkAckDeadline = time.Time{}
	case selfDefenseReturnHome:
		d.stageDeadline = now.Add(selfDefenseTravelAttempt)
		d.bot.traveler.Reset(now, "self_defense_return_home")
	}
	logFSMTransition(d.bot.log, "self_defense", previous.String(), stage.String(), reason,
		now, enteredAt, "generation", d.incident.Generation,
		"map_id", d.bot.world.MapTemplateID(), "target_map_id", d.incident.MapTemplateID)
}

func (d *selfDefenseController) startBlocker(view TaskSnapshotView, now time.Time) string {
	b := d.bot
	if !b.loginReady {
		return "login_not_ready"
	}
	snapshot, ok := taskServerSnapshot(view)
	if !ok {
		return "server_snapshot_unavailable"
	}
	if reason := activityReadinessBlockReason(snapshot, b, now); reason != "" {
		return reason
	}
	if _, known := b.world.Self(); !known || b.world.MapTemplateID() <= 0 {
		return "world_snapshot_unknown"
	}
	if b.sessionRecoveryReason != "" || b.lifecycleBlocked || b.postRevivePending ||
		b.CharacterLifeState() != CharacterLifeAlive {
		return "character_not_stable"
	}
	if reason := b.selfDefenseBusyReason(); reason != "" {
		return reason
	}
	return ""
}

// selfDefenseBusyReason nói vì sao nhân vật này KHÔNG rảnh để được gọi lên đánh
// tiếp viện.
//
// Yêu cầu vận hành là "call thêm các team trong bang ĐANG RẢNH". Không có bộ lọc
// này thì một sự vụ kéo cả nhân vật đang trong phòng Mật Thất, đang giữ lượt lò
// rèn, hay đang dở nghi thức lập tộc ra ngoài — và những việc đó đều mất trắng
// khi bị cắt ngang, khác hẳn một vòng dọn quái bỏ dở.
//
// Ba nhóm, theo đúng thứ tự thiệt hại nếu cắt ngang:
//
//   - Đang trong một phiên có phòng/lượt riêng: Mật Thất Du Long, lò rèn.
//   - Đang giữ một giao dịch vật phẩm hoặc một cổng ngữ cảnh chưa nhả.
//   - Chưa xong chuỗi việc cá nhân bắt buộc — nhân vật còn đang chế đồ thì mang
//     ra trận cũng không đánh được gì.
func (b *Bot) selfDefenseBusyReason() string {
	if b == nil {
		return "bot_unavailable"
	}
	if b.youlong != nil && b.youlong.Active() {
		return "youlong_session_active"
	}
	if b.forge != nil && b.forge.Active() {
		return "forge_session_active"
	}
	if b.onboarder != nil && b.onboarder.Active() {
		return "onboarding_active"
	}
	if b.organizer != nil && b.organizer.RitualActive() {
		return "organization_ritual_active"
	}
	if b.itemWorkflowInFlight() {
		return "item_workflow_in_flight"
	}
	if b.contextGate != nil && b.contextGate.State().Held() {
		return "runtime_context_held"
	}
	if b.planner != nil && b.planner.Blocking() {
		return "mandatory_skill_planner_pending"
	}
	if b.progressionWaveStage != 0 && b.progressionWaveStage < progressionWaveYoulong {
		return "personal_progression_pending:" + b.progressionWaveStage.String()
	}
	return ""
}

// scheduledActivityPreempts is deliberately tied to the exact occurrence
// readiness latch. A merely configured window, or one skipped for an
// incomplete combat profile, must not interrupt profile work or guild rescue.
func (d *selfDefenseController) scheduledActivityPreempts() bool {
	if d == nil || d.bot == nil {
		return false
	}
	window, selected := d.bot.selectedActivityWindow(gsactivity.ActivityTongKim)
	return selected && d.bot.activityOccurrenceAccepted(window)
}

func (d *selfDefenseController) BlocksTask(id TaskID, now time.Time) bool {
	if d == nil || !d.OwnsScheduler(now) {
		return false
	}
	switch id {
	case TaskIDRefreshNPCSnapshot, TaskIDRefreshServerTime, TaskIDRefreshTeamSnapshot:
		return false
	}
	return true
}

func (d *selfDefenseController) OwnsScheduler(now time.Time) bool {
	if d == nil || !d.ownsScheduler || d.scheduledActivityPreempts() {
		return false
	}
	if d.retiringGeneration != 0 {
		return d.stage == selfDefenseReleasePK || d.stage == selfDefenseReturnHome
	}
	return d.incident.Active(now) && (d.incident.Generation != d.completedGeneration ||
		d.acceptedGeneration == d.incident.Generation)
}

func (d *selfDefenseController) attackerPresent(now time.Time) bool {
	if d == nil || d.bot == nil || d.bot.world == nil {
		return false
	}
	entity, found := d.bot.world.EntityByPlayerID(d.incident.AttackerPlayerID)
	if !found && d.incident.AttackerNPCID != 0 {
		entity, found = d.bot.world.Entity(d.incident.AttackerNPCID)
	}
	if !found || entity.Kind != 1 || entity.PlayerID != d.incident.AttackerPlayerID ||
		entity.Generation != d.bot.world.CombatGeneration() || entity.Dead || entity.Reviving ||
		entity.ObservedAt.IsZero() || entity.ObservedAt.After(now) {
		return false
	}
	return now.Sub(entity.ObservedAt) <= selfDefenseAttackerFresh
}

// CombatAnchor keeps summoned followers independent of a party leader that is
// still offline or travelling. The fixed incident point also prevents a bot
// from chasing the attacker beyond the normal Phase 6 hard leash.
func (d *selfDefenseController) CombatAnchor(now time.Time) (gsworld.Position, bool) {
	if d == nil || d.bot == nil || d.bot.world == nil || d.stage != selfDefenseCombat ||
		!d.OwnsScheduler(now) || d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		return gsworld.Position{}, false
	}
	return gsworld.Position{X: d.incident.X, Y: d.incident.Y}, true
}

// defensePKModeConfirmed kiểm chế độ PK mà LƯỢT NÀY cần.
//
// Phản kháng luôn dùng PK BANG HỘI: đánh được kẻ tấn công cùng phe nhưng không
// đánh nhầm người cùng bang và không dồn sát khí như Đồ Sát. Xem defensePKState.
func (d *selfDefenseController) defensePKModeConfirmed() bool {
	return d.pkModeConfirmed(d.desiredPKState())
}

// desiredPKState chốt chế độ PK cho lượt phản kháng hiện tại và giữ nguyên tới
// hết lượt.
//
// Chốt lại chứ không tính lại mỗi nhịp: quan sát doanh trại của kẻ tấn công tới
// muộn hoặc mất đi sẽ làm chế độ mong muốn nhảy qua lại, và mỗi lần nhảy là một
// gói đổi chế độ nữa gửi lên server.
func (d *selfDefenseController) desiredPKState() uint8 {
	if d == nil {
		return gspk.StateTong
	}
	if d.pkWantState != 0 {
		return d.pkWantState
	}
	state := d.defensePKState()
	d.pkWantState = state
	if d.bot != nil && d.bot.log != nil {
		d.bot.log.Event("SELF_DEFENSE_PK_MODE_CHOSEN", "generation", d.incident.Generation,
			"pk_state", state, "tong_mode", state == gspk.StateTong,
			"attacker_npc_id", d.incident.AttackerNPCID, "outbound", false)
	}
	return state
}

// pkModeConfirmed cho biết server đã xác nhận chế độ PK mong muốn TRÊN ĐÚNG
// bản đồ hiện tại chưa.
//
// Phải so cả map lẫn subworld: đổi bản đồ có thể làm server đặt lại chế độ
// (map 88 tự ép chế độ bang vào cuối tuần), nên một xác nhận cũ ở map khác
// không nói lên gì về chỗ đang đứng.
func (d *selfDefenseController) pkModeConfirmed(want uint8) bool {
	return d != nil && d.bot != nil && d.bot.world != nil && d.pkModeKnown &&
		d.pkMode == want &&
		d.pkModeMapTemplateID == d.bot.world.MapTemplateID() &&
		d.pkModeSubWorldID == d.bot.world.MapIndex()
}

// PKModeConfirmed là bản công khai cho các controller khác.
func (d *selfDefenseController) PKModeConfirmed(want uint8) bool {
	return d.pkModeConfirmed(want)
}

func (d *selfDefenseController) AttackerNPCID(now time.Time) (uint32, bool) {
	if !d.OwnsScheduler(now) || d.bot.world.MapTemplateID() != d.incident.MapTemplateID {
		return 0, false
	}
	if !d.attackerPresent(now) {
		return 0, false
	}
	if entity, found := d.bot.world.EntityByPlayerID(d.incident.AttackerPlayerID); found &&
		entity.ID != 0 && entity.Kind == 1 {
		return entity.ID, true
	}
	if entity, found := d.bot.world.Entity(d.incident.AttackerNPCID); found &&
		entity.Kind == 1 && entity.PlayerID == d.incident.AttackerPlayerID {
		return entity.ID, true
	}
	return 0, false
}

func (d *selfDefenseController) readyEvaluation(reason string) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusReady, TriggerReason: reason,
		PeriodKey: d.periodKey(), Result: d.stage.String()}
}

func (d *selfDefenseController) waitOrReadyEvaluation(context TaskContext, operation string) TaskEvaluation {
	if context.State.PendingOperation != "" {
		return d.waitEvaluation(context, context.State.PendingOperation, d.stage.String(),
			context.Now.Add(selfDefensePollInterval))
	}
	if d.pkAckWaitActive(context.Now) {
		return d.waitEvaluation(context, "defense:"+operation, d.stage.String(),
			context.Now.Add(selfDefensePollInterval))
	}
	if d.stage == selfDefenseTravel || d.stage == selfDefenseFormation ||
		d.stage == selfDefenseReturnHome {
		return d.readyEvaluation("defense_" + operation)
	}
	return d.readyEvaluation("defense_" + operation)
}

func (d *selfDefenseController) waitEvaluation(context TaskContext, operation, result string,
	next time.Time) TaskEvaluation {
	return TaskEvaluation{Status: TaskStatusWaitingReceipt, TriggerReason: "defense_stage_wait",
		BlockReason: d.stage.String(), NextEligibleAt: next, PeriodKey: d.periodKey(),
		PendingOperation: operation, Result: result,
		RequiredLeases: context.State.RequiredLeases}
}

func (d *selfDefenseController) waitStep(operation, result string, next time.Time,
	retain bool) TaskStepResult {
	step := TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "defense_stage_wait", BlockReason: d.stage.String(),
		NextEligibleAt: next, PeriodKey: d.periodKey(),
		PendingOperation: operation, Result: result}
	if retain {
		step.RetainLeases = []LeaseKind{LeaseAction, LeaseMovement}
	}
	return step
}

func (d *selfDefenseController) pkAckWaitActive(now time.Time) bool {
	if d == nil || d.pkAckDeadline.IsZero() || !now.Before(d.pkAckDeadline) {
		return false
	}
	return d.stage == selfDefenseEnablePK || d.stage == selfDefenseReleasePK
}

func (d *selfDefenseController) periodKey() string {
	if d.retiringGeneration != 0 {
		return fmt.Sprintf("defense:%d", d.retiringGeneration)
	}
	return fmt.Sprintf("defense:%d", d.incident.Generation)
}

// staggerDelay giãn nhịp phản ứng TRONG MỘT TỔ ĐỘI, không giãn theo cả hạm đội.
//
// [FIX_DEFENSE_STAGGER_PARTY 2026-09-03] Bản trước lấy vành 300 (cả hạm đội)
// nhân 50 ms, tức 0 tới 14,95 GIÂY. Nhưng một vụ đánh trả chỉ gọi đúng những
// người trong PT của nạn nhân — nhiều nhất 6 — nên trải 6 người trên một cửa sổ
// 15 giây là vô nghĩa: hai người cùng đội có thể lệch nhau 14 giây, và đó đúng
// là hiện tượng vận hành báo, "cả đội không cùng lúc phản ứng, mà phải đợi".
//
// Client không có giãn cách nào cả: AutoAi::RunAutoAttack (kautoai.cpp:451-461)
// đọc GetLastDamageNpcIdx() rồi nếu PlayerCanAttack thì nhắm luôn NGAY TRONG
// NHỊP ĐÓ. Giãn cách ở đây chỉ tồn tại để tránh dồn gói, nên nó phải tỉ lệ với
// SỐ NGƯỜI THẬT SỰ ĐÁP LỜI, không phải với quy mô hạm đội.
//
// Vành 6 là số người tối đa của một PT. Bước 40 ms cho cửa sổ tối đa 200 ms —
// đủ để sáu người không bắn cùng một khung hình, mà vẫn nằm gọn dưới ngưỡng
// người chơi cảm nhận được. Trần gói không đổi theo hướng xấu: sáu lượt đáp lời
// trong 200 ms là 30 gói/giây trên một GS trong đúng một phần năm giây, còn
// trần PK đo được là 25 đòn/giây mỗi GS DUY TRÌ — và làn chiến đấu vẫn qua
// PACKET_CIRCUIT_BREAKER như mọi khi.
//
// Nạn nhân vẫn phản ứng ở 0 ms: nó có bằng chứng trực tiếp, không phải chờ ai.
func (d *selfDefenseController) staggerDelay() time.Duration {
	if d.bot.role == d.incident.SourceRole {
		return 0
	}
	const defenseStaggerPartySize = 6
	const defenseStaggerStep = 40 * time.Millisecond
	slot := stableDefenseSlot(d.bot.role, d.bot.config.SpreadSlot, defenseStaggerPartySize)
	return time.Duration(slot) * defenseStaggerStep
}

func (d *selfDefenseController) formationTarget() mapdata.Point {
	const slotsPerRing = 64
	const totalSlots = 640
	slot := stableDefenseSlot(d.bot.role, d.bot.config.SpreadSlot, totalSlots)
	ring := slot / slotsPerRing
	angleIndex := slot % slotsPerRing
	radius := 120.0 + float64(ring)*55.0
	angle := 2 * math.Pi * float64(angleIndex) / slotsPerRing
	return mapdata.Point{
		X: d.incident.X + int32(radius*math.Cos(angle)),
		Y: d.incident.Y + int32(radius*math.Sin(angle)),
	}
}

func stableDefenseSlot(role string, configured, modulo int) int {
	if modulo <= 0 {
		return 0
	}
	if configured > 0 {
		return (configured - 1) % modulo
	}
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return int(hash % uint32(modulo))
}

func boundedDefenseDeadline(now time.Time, duration time.Duration, incidentDeadline int64) time.Time {
	deadline := now.Add(duration)
	incident := time.Unix(0, incidentDeadline)
	if incident.Before(deadline) {
		return incident
	}
	return deadline
}

func minTime(left, right time.Time) time.Time {
	if left.Before(right) {
		return left
	}
	return right
}

// selfDefenseTriggerEligible trả lời câu hỏi của NGƯỜI BỊ ĐÁNH: "tôi có được
// phép kêu bang lên không".
//
// Đây KHÔNG phải câu hỏi "tôi có rảnh không". Hai câu đó khác nhau, và bản trước
// gộp làm một: nó lặp lại gần đủ bộ lọc bận của selfDefenseBusyReason — lò rèn
// đang chạy, làn vật phẩm đang bay, cổng ngữ cảnh chưa nhả, bộ hoạch định kỹ
// năng đang chặn, còn đang onboarding, giao dịch nguyên tử đang dở.
//
// Bộ lọc bận đó là ĐÚNG, nhưng đúng ở PHÍA NGƯỜI NHẬN. Yêu cầu vận hành là "call
// thêm các team trong bang đang rảnh" — tức lọc ai được kéo đi, chứ không phải
// lọc ai được kêu cứu. Đăng một sự vụ chỉ là gửi một tin nhắn: nó không tiêu làn
// vật phẩm, không cắt lượt lò rèn, không đụng gì tới việc đang dở của chính
// người báo.
//
// Hậu quả của việc gộp: trong một lượt soak thì gần như lúc nào cũng có một
// trong các việc trên đang chạy, nên người bị đánh gần như KHÔNG BAO GIỜ báo
// được. Đo trên log 31/08/2026: 9 lượt SELF_DEFENSE_RETALIATION_STARTED — tức
// chín lần thật sự bị người chơi đánh — mà KHÔNG một sự vụ nào được đăng, không
// một con nào lên đường; task SELF_DEFENSE nằm ở no_active_defense_incident
// 1.040 lượt. Cơ chế gọi viện có đủ (travel → formation → PK → về nhà) nhưng
// chưa bao giờ nổ.
//
// Giữ lại đúng những thứ làm cho một BÁO CÁO trở nên vô nghĩa: chưa vào game
// xong, phiên đang hỏng, nhân vật chết hoặc đang hồi sinh, tính năng chiến đấu
// tắt. Giữ cả cổng hoạt động: trong Tống Kim / BHD thì phòng vệ đi theo luật
// riêng của sự kiện, không được để một sự vụ cướp lượt.
//
// Ai được kéo đi ứng cứu thì vẫn do selfDefenseBusyReason quyết, nguyên vẹn.
func (b *Bot) selfDefenseTriggerEligible(now time.Time) bool {
	if b == nil || b.operations == nil || !b.config.CombatShadow || !b.config.CombatCast ||
		!b.loginReady || b.sessionRecoveryReason != "" || b.lifecycleBlocked ||
		b.postRevivePending || b.CharacterLifeState() != CharacterLifeAlive ||
		b.phase7ActivityReservedLocally(now) {
		return false
	}
	if b.activityDirector != nil && b.activityDirector.Snapshot().Gate != gsactivity.GateNormal {
		return false
	}
	_, _, eligible := b.selfDefenseTrainEvidence(now)
	return eligible
}

func (b *Bot) selfDefenseTrainEvidence(now time.Time) (string, uint32, bool) {
	purpose := TeamPurposeNone
	if b != nil && b.team != nil {
		purpose = b.team.ReservedPurpose()
	}
	switch purpose {
	case TeamPurposeTrain:
		// A future registered train owner may reserve the route while it is moving
		// between packs, so its authoritative binding is sufficient evidence.
		return "team_binding", 0, true
	case TeamPurposeNone, TeamPurposeNormalGroup:
		// Đang ĐỨNG TRÊN BÃI LUYỆN của mình thì bị đánh ở đây là bị đánh khi đang
		// luyện cấp, kể cả lúc chưa giữ mục tiêu quái nào.
		//
		// Đây là chỗ bịt kín cả cơ chế gọi viện: điều kiện cũ đòi một mục tiêu
		// quái TƯƠI đang được giữ, mà nhân vật đứng chờ quái hồi thì không có.
		// Log 24/08/2026 không có lấy một sự vụ nào được đăng — 221 lượt
		// SELF_DEFENSE vào NOT_APPLICABLE với no_active_defense_incident.
		if b.training != nil && b.training.OnTrainingRoute() {
			return "training_route", 0, true
		}
		// Ngoài bãi luyện thì vẫn đòi mục tiêu quái tươi, để một trận PK ngoài
		// đường hay một ràng buộc PT cũ không gọi được cả hạm đội.
		targetID, active := b.phase6OpenWorldTrainTarget(now)
		return "phase6_hostile_npc", targetID, active
	default:
		return "purpose_blocked", 0, false
	}
}

func (b *Bot) phase6OpenWorldTrainTarget(now time.Time) (uint32, bool) {
	if b == nil || b.world == nil || now.IsZero() {
		return 0, false
	}
	character := b.character.State()
	if !character.HasCurPlayer || character.Faction == 0 || character.Route == 0 {
		return 0, false
	}
	self, known := b.world.Self()
	generation := b.world.CombatGeneration()
	if !known || self.ID == 0 || generation == 0 || self.Generation != generation ||
		!self.HasCurrentCamp {
		return 0, false
	}
	targetIDs := [2]uint32{b.phase6RotationHoldNpcID, b.phase6LeaderHitNpcID}
	for index, targetID := range targetIDs {
		if targetID == 0 || index == 1 && targetID == targetIDs[0] {
			continue
		}
		if index == 0 {
			if b.phase6RotationHoldSince.IsZero() || b.phase6RotationHoldSince.After(now) {
				continue
			}
		} else if b.phase6LeaderHitAt.IsZero() || b.phase6LeaderHitAt.After(now) ||
			now.Sub(b.phase6LeaderHitAt) > phase6LeaderTargetTTL {
			continue
		}
		target, found := b.world.Entity(targetID)
		if !found || !b.world.HasFullNpc(targetID) || target.Kind != 0 || target.PlayerID != 0 ||
			target.Generation != generation || target.Dead || target.Reviving || target.Protected ||
			!target.HasVitals || target.CurrentLife == 0 || target.MaxLife == 0 ||
			!target.HasCurrentCamp || !freshDefenseTrainObservation(target.ObservedAt, now) {
			continue
		}
		hostile, hostilityKnown := phase6CurrentCampHostility(self.CurrentCamp, target.CurrentCamp)
		if hostilityKnown && hostile {
			return targetID, true
		}
	}
	return 0, false
}

func freshDefenseTrainObservation(observedAt, now time.Time) bool {
	return !observedAt.IsZero() && !observedAt.After(now) &&
		now.Sub(observedAt) <= selfDefenseTrainFresh
}

// publishSelfDefenseIncident ĐÃ BỊ XOÁ (02/09/2026).
//
// Nó là bên PHÁT của cơ chế điều động toàn hạm đội: mỗi đòn thù địch quan sát
// được ghi một dòng vào bot_defense_active.json.
//
// KHÔNG phải bỏ vì tải server — đã kiểm, không script Lua nào đọc tệp đó; nó là
// phối hợp thuần phía Go giữa các tiến trình bot, tốn 0 gói.
//
// Bỏ vì hành vi: nó đòi bằng chứng "đang luyện cấp" và đòi có tộc/bang nên im
// lặng đúng lúc cần nhất, và nó đi qua một tệp dùng chung nên các bot khác chỉ
// thấy sau hàng chục giây — trong khi một vụ PK xong trong vài giây.
//
// Thay bằng: PT tại chỗ tự đọc gói 93/133 (tức thì), và chát kênh bang để gọi
// người ngoài PT (gói native, xuyên mọi GS).
//
// Bên NGHE giữ nguyên: acceptIncident + ActiveDefenseIncident vẫn còn, nên người
// vận hành ra lệnh điều động tay vẫn tới được hạm đội. Chỉ không còn đường TỰ
// ĐỘNG nào đẩy vào.

func (b *Bot) organizerTongID() uint32 {
	if b == nil || b.organizer == nil || !b.organizer.MembershipKnown() || !b.organizer.hasKinState {
		return 0
	}
	return uint32(b.organizer.kinState.TongID)
}

package botbehavior

import "time"

// maintenanceTaskRecheckInterval là nhịp xét lại một tác vụ bảo dưỡng đang ở
// NOT_APPLICABLE/DONE_FOR_PERIOD khi ảnh chụp KHÔNG đổi.
//
// Hạ 3 giờ -> 15 phút. Chốt này chỉ chạm tới trường hợp "không có gì thay đổi":
// reuseCadencedTaskState còn đòi số hiệu bản ảnh chụp y nguyên, nên mọi thay đổi
// thật (túi đồ, trang bị, tài nguyên) vẫn kích hoạt đánh giá lại NGAY. 3 giờ là
// quá dài cho một nhân vật đang lên đồ: một tác vụ bị đánh NOT_APPLICABLE đúng
// lúc ảnh chụp chưa về sẽ ngủ hết ba tiếng — đúng thứ đã thấy ở phiên login lại,
// nơi 116/144 nhân vật (80,6%) không đưa nổi ENHANCE hay CRAFT về READY.
const maintenanceTaskRecheckInterval = 15 * time.Minute

// TaskID is a stable scheduler identity. It must not encode transient progress.
type TaskID string

// TaskGroup groups related tasks for policy, logging, and future expansion.
type TaskGroup string

const (
	TaskGroupOnboarding  TaskGroup = "ONBOARDING"
	TaskGroupSnapshot    TaskGroup = "SNAPSHOT"
	TaskGroupClan        TaskGroup = "CLAN"
	TaskGroupGuild       TaskGroup = "GUILD"
	TaskGroupMaintenance TaskGroup = "MAINTENANCE"
	TaskGroupNormal      TaskGroup = "NORMAL"
	TaskGroupEmergency   TaskGroup = "EMERGENCY"

	TaskGroupFutureBoss         TaskGroup = "FUTURE_BOSS"
	TaskGroupFutureBachHoDuong  TaskGroup = "FUTURE_BACH_HO_DUONG"
	TaskGroupFutureTongKim      TaskGroup = "FUTURE_TONG_KIM"
	TaskGroupFutureTanThuyHoang TaskGroup = "FUTURE_TAN_THUY_HOANG"
	TaskGroupFutureTerritory    TaskGroup = "FUTURE_TERRITORY"
	TaskGroupFutureSiege        TaskGroup = "FUTURE_SIEGE"
	TaskGroupFutureTrain        TaskGroup = "FUTURE_TRAIN"
	TaskGroupFuturePhase6       TaskGroup = "FUTURE_PHASE6"
)

// ActivityType identifies one Phase 7 activity family. Empty means that a
// task is not scoped to an activity run.
type ActivityType string

const (
	ActivityNone      ActivityType = ""
	ActivityWorldBoss ActivityType = "WORLD_BOSS"
	ActivityTongKim   ActivityType = "TONG_KIM"
	ActivityQin       ActivityType = "QIN"
	ActivityBHD       ActivityType = "BHD"
	ActivityTerritory ActivityType = "TERRITORY"
	ActivitySiege     ActivityType = "SIEGE"
)

// ActivityGate is role-local scheduler ownership. Server windows alone must
// not park a role that was not selected to participate.
type ActivityGate string

const (
	ActivityGateNormal          ActivityGate = "NORMAL"
	ActivityGatePreEventDrain   ActivityGate = "PRE_EVENT_DRAIN"
	ActivityGateEventReserved   ActivityGate = "EVENT_RESERVED"
	ActivityGateEventAdmission  ActivityGate = "EVENT_ADMISSION"
	ActivityGateEventActive     ActivityGate = "EVENT_ACTIVE"
	ActivityGateEventClosing    ActivityGate = "EVENT_CLOSING"
	ActivityGatePostEventSettle ActivityGate = "POST_EVENT_SETTLE"
)

// ActivityBinding fences a task to one exact role participation. RunID and
// Epoch are both required; a type-only match is never enough for side effects.
type ActivityBinding struct {
	Type                  ActivityType
	RunID                 string
	Epoch                 uint64
	ParticipationRevision uint64
}

func (binding ActivityBinding) Complete() bool {
	return binding.Type != ActivityNone && binding.RunID != "" && binding.Epoch != 0 &&
		binding.ParticipationRevision != 0
}

func (binding ActivityBinding) SameRun(other ActivityBinding) bool {
	return binding.Type == other.Type && binding.RunID == other.RunID && binding.Epoch == other.Epoch
}

func (binding ActivityBinding) SameParticipation(other ActivityBinding) bool {
	return binding.SameRun(other) &&
		binding.ParticipationRevision == other.ParticipationRevision
}

// ActivityRuntimeState is the immutable role-local activity view exposed to
// the scheduler by ServerSnapshot.
type ActivityRuntimeState struct {
	Known   bool
	Gate    ActivityGate
	Binding ActivityBinding
}

func (state ActivityRuntimeState) Normal() bool {
	return state.Known && (state.Gate == "" || state.Gate == ActivityGateNormal)
}

type TaskActivitySnapshotView interface {
	ActivityState() ActivityRuntimeState
}

// Current task IDs are deliberately finer grained than the legacy controller
// FSMs. Adapters may keep using those controllers while exposing one runtime
// state per business capability.
const (
	TaskIDRefreshNPCSnapshot  TaskID = "REFRESH_NPC_SNAPSHOT"
	TaskIDRefreshServerTime   TaskID = "REFRESH_SERVER_TIME"
	TaskIDRefreshTeamSnapshot TaskID = "REFRESH_TEAM_SNAPSHOT"

	TaskIDOnboardGrantItems          TaskID = "ONBOARD_GRANT_ITEMS"
	TaskIDOnboardInitializeCharacter TaskID = "ONBOARD_INITIALIZE_CHARACTER"
	TaskIDOnboardHorse               TaskID = "ONBOARD_HORSE"
	TaskIDAutoEquip                  TaskID = "AUTO_EQUIP"
	TaskIDEnsureMounted              TaskID = "ENSURE_MOUNTED"

	// TaskIDRallyBattlefield đưa nhân vật ra chiến trường PK và giữ nó ở đó.
	// Cùng một task lo cả ba việc: ghép PT/bang cho con còn thiếu, dịch chuyển
	// ra bãi chiến, và đưa trở lại sau mỗi lần chết.
	TaskIDRallyBattlefield TaskID = "RALLY_BATTLEFIELD"

	TaskIDClanCreateTeam        TaskID = "CLAN_CREATE_TEAM"
	TaskIDClanJoinCreateTeam    TaskID = "CLAN_JOIN_CREATE_TEAM"
	TaskIDClanCreate            TaskID = "CLAN_CREATE"
	TaskIDClanReleaseCreateTeam TaskID = "CLAN_RELEASE_CREATE_TEAM"
	TaskIDClanInviteMembers     TaskID = "CLAN_INVITE_MEMBERS"
	TaskIDClanAppointOfficers   TaskID = "CLAN_APPOINT_OFFICERS"
	TaskIDClanFriendship        TaskID = "CLAN_FRIENDSHIP"

	TaskIDGuildCreateTeam        TaskID = "GUILD_CREATE_TEAM"
	TaskIDGuildJoinCreateTeam    TaskID = "GUILD_JOIN_CREATE_TEAM"
	TaskIDGuildCreate            TaskID = "GUILD_CREATE"
	TaskIDGuildReleaseCreateTeam TaskID = "GUILD_RELEASE_CREATE_TEAM"
	TaskIDGuildAppointOfficers   TaskID = "GUILD_APPOINT_OFFICERS"

	TaskIDRepairEquipment       TaskID = "REPAIR_EQUIPMENT"
	TaskIDClaimDailyEnergy      TaskID = "CLAIM_DAILY_ENERGY"
	TaskIDClaimCraftMaterials   TaskID = "CLAIM_CRAFT_MATERIALS"
	TaskIDClaimCraftRecipe      TaskID = "CLAIM_CRAFT_RECIPE"
	TaskIDCraftCurrentEquipment TaskID = "CRAFT_CURRENT_LEVEL_EQUIPMENT"
	TaskIDCraftFutureEquipment  TaskID = "CRAFT_FUTURE_LEVEL_EQUIPMENT"
	TaskIDEquipNewEquipment     TaskID = "EQUIP_NEW_EQUIPMENT"
	TaskIDTransferEnhancement   TaskID = "TRANSFER_ENHANCEMENT"
	TaskIDEnhanceEquipment      TaskID = "ENHANCE_EQUIPMENT"
	TaskIDConvertCrystals       TaskID = "CONVERT_CRYSTALS"
	TaskIDCraftShell            TaskID = "CRAFT_SHELL"

	// TaskIDBuyMantle là bước phi phong, mục CUỐI của chuỗi vật phẩm định kỳ.
	//
	// Vì sao phải là một task thật: Phase 8 nối phi phong vào
	// periodicTaskPriority/tickItemWorkflowCycle, nhưng KHÔNG có ai gọi
	// tickItemWorkflowCycle — cả bảng đó là mã chết, mọi công việc vật phẩm thực
	// tế đều do bộ lập lịch này lo. Đo trên log phase9: 0 dòng
	// ITEM_WORKFLOW_CYCLE_STARTED, 0 dòng BOT_MANTLE_AUTO_REQUESTED, và "mantle"
	// chỉ xuất hiện trong task_capabilities của LOGIN_TASK_SNAPSHOT — tức năng lực
	// đã bật nhưng không có đường nào gọi tới nó.
	TaskIDBuyMantle TaskID = "BUY_MANTLE"

	TaskIDAutoAcceptNormalTeam TaskID = "AUTO_ACCEPT_NORMAL_TEAM"
	TaskIDMove                 TaskID = "MOVE"
	TaskIDFormation            TaskID = "FORMATION"
	TaskIDFollowLeader         TaskID = "FOLLOW_LEADER"
	TaskIDUseQianKunTalisman   TaskID = "USE_QIANKUN_TALISMAN"
	TaskIDFriendship           TaskID = "FRIENDSHIP"
	TaskIDTradeShell           TaskID = "TRADE_SHELL"
	TaskIDReturnHome           TaskID = "RETURN_TO_HOME_MAP"
	TaskIDSelfDefense          TaskID = "SELF_DEFENSE"
)

// Priorities are ordered from highest to lowest inside each requested group.
// Large gaps leave room for deployment policy without changing task identity.
const (
	TaskPrioritySelfDefense = 2300

	// Snapshot requests stay below every combat step. They refresh read-only
	// state and must never take a scheduler turn or lease ahead of live combat.
	TaskPriorityRefreshServerTime   = 1530
	TaskPriorityRefreshTeamSnapshot = 1510

	TaskPriorityOnboardGrantItems          = 1500
	TaskPriorityOnboardInitializeCharacter = 1490
	TaskPriorityOnboardHorse               = 1480
	TaskPriorityAutoEquip                  = 1470
	TaskPriorityEnsureMounted              = 1460
	// Full NPC discovery may burst at login, so onboarding gets the first turns.
	// Full NPC identity is required before an in-range enemy can be validated
	// for casting. Keep this read-only request above event movement and cast
	// tasks while a PK controller has queued it; otherwise identity resolution
	// can sit behind a long movement queue for several seconds.
	TaskPriorityRefreshNPCSnapshot = 2235

	// Tập kết PK đứng NGAY TRÊN nhóm lập tộc/bang và dưới onboarding.
	//
	// Trên nhóm tổ chức: khi admin đã bấm ra chiến trường thì việc đi ra trận
	// phải thắng các nghi thức lập tộc còn dở, nếu không cả đàn đứng ở Dương
	// Châu chờ nghi thức trong khi trận đánh đang diễn ra ở nơi khác.
	// Dưới onboarding: một nhân vật chưa mặc xong đồ mà ném ra chiến trường
	// thì chết ngay, không test được gì.
	TaskPriorityRallyBattlefield = 1310

	TaskPriorityClanCreateTeam        = 1300
	TaskPriorityClanJoinCreateTeam    = 1290
	TaskPriorityClanCreate            = 1280
	TaskPriorityClanReleaseCreateTeam = 1270
	TaskPriorityClanInviteMembers     = 1260
	TaskPriorityClanAppointOfficers   = 1250
	TaskPriorityClanFriendship        = 1240

	TaskPriorityGuildCreateTeam        = 1200
	TaskPriorityGuildJoinCreateTeam    = 1190
	TaskPriorityGuildCreate            = 1180
	TaskPriorityGuildReleaseCreateTeam = 1170
	TaskPriorityGuildAppointOfficers   = 1160

	TaskPriorityRepairEquipment     = 1000
	TaskPriorityClaimDailyEnergy    = 990
	TaskPriorityClaimCraftMaterials = 980
	TaskPriorityClaimCraftRecipe    = 970
	// A newly crafted 4% item is equipped before the next recipe/material batch
	// is prepared, so each slot immediately feeds the following craft decision.
	TaskPriorityEquipNewEquipment     = 985
	TaskPriorityCraftCurrentEquipment = 960
	TaskPriorityCraftFutureEquipment  = 950
	TaskPriorityTransferEnhancement   = 930
	TaskPriorityEnhanceEquipment      = 920
	TaskPriorityConvertCrystals       = 910
	TaskPriorityCraftShell            = 900
	// Phi phong đứng DƯỚI mọi việc vật phẩm khác: chỉ khi chế đồ, cường hoá, mặc
	// đồ và sửa đồ của vòng này không còn gì làm thì nó mới tới lượt. Thứ tự bằng
	// priority chứ KHÔNG bằng Dependencies — phụ thuộc cứng chỉ mở khi task kia về
	// DONE_FOR_PERIOD/NOT_APPLICABLE, mà CRAFT_CURRENT_LEVEL_EQUIPMENT đậu vô hạn
	// ở daily_resource_dependency nên buộc phụ thuộc vào nó là tự khoá chết.
	TaskPriorityBuyMantle = 890

	TaskPriorityAutoAcceptNormalTeam = 500
	TaskPriorityReturnHome           = 495
	TaskPriorityMove                 = 490
	TaskPriorityFormation            = 480
	TaskPriorityFollowLeader         = 470
	TaskPriorityUseQianKunTalisman   = 460
	TaskPriorityFriendship           = 450
	TaskPriorityTradeShell           = 440
)

// TaskStatus describes whether a task has an immediate finite step to run.
type TaskStatus string

const (
	TaskStatusReady           TaskStatus = "READY"
	TaskStatusRunning         TaskStatus = "RUNNING"
	TaskStatusWaitingSnapshot TaskStatus = "WAITING_SNAPSHOT"
	TaskStatusWaitingData     TaskStatus = "WAITING_DATA"
	TaskStatusWaitingReceipt  TaskStatus = "WAITING_RECEIPT"
	TaskStatusWaitingExternal TaskStatus = "WAITING_EXTERNAL"
	TaskStatusParked          TaskStatus = "PARKED"
	TaskStatusCooldown        TaskStatus = "COOLDOWN"
	TaskStatusDoneForPeriod   TaskStatus = "DONE_FOR_PERIOD"
	TaskStatusNotApplicable   TaskStatus = "NOT_APPLICABLE"
	TaskStatusFailedRetryable TaskStatus = "FAILED_RETRYABLE"
	TaskStatusFailedSafe      TaskStatus = "FAILED_SAFE"
)

// SnapshotKind identifies one independently known and revisioned server view.
type SnapshotKind string

const (
	SnapshotLogin        SnapshotKind = "LOGIN"
	SnapshotCharacter    SnapshotKind = "CHARACTER"
	SnapshotEquipment    SnapshotKind = "EQUIPMENT"
	SnapshotInventory    SnapshotKind = "INVENTORY"
	SnapshotResources    SnapshotKind = "RESOURCES"
	SnapshotCrafting     SnapshotKind = "CRAFTING"
	SnapshotTeam         SnapshotKind = "TEAM"
	SnapshotOrganization SnapshotKind = "ORGANIZATION"
	SnapshotFriends      SnapshotKind = "FRIENDS"
	SnapshotWorld        SnapshotKind = "WORLD"
	SnapshotCombat       SnapshotKind = "COMBAT"
	SnapshotSkills       SnapshotKind = "SKILLS"
	SnapshotServerTime   SnapshotKind = "SERVER_TIME"
	SnapshotEvent        SnapshotKind = "EVENT"
)

// TeamPurpose prevents normal, organization, and event parties from taking
// over one another merely because they share the same server team protocol.
type TeamPurpose string

const (
	TeamPurposeNone        TeamPurpose = ""
	TeamPurposeCreateClan  TeamPurpose = "CREATE_CLAN"
	TeamPurposeCreateGuild TeamPurpose = "CREATE_GUILD"
	TeamPurposeNormalGroup TeamPurpose = "NORMAL_GROUP"
	TeamPurposeEvent       TeamPurpose = "EVENT"
	TeamPurposeBoss        TeamPurpose = "BOSS"
	TeamPurposeTrain       TeamPurpose = "TRAIN"
)

// EventConflictPolicy tells the scheduler how an active event window affects a task.
type EventConflictPolicy string

const (
	EventConflictAllow          EventConflictPolicy = "ALLOW"
	EventConflictParkWhenActive EventConflictPolicy = "PARK_WHEN_ACTIVE"
	EventConflictRequireActive  EventConflictPolicy = "REQUIRE_ACTIVE"
)

// LeaseKind identifies an exclusive action resource.
type LeaseKind string

const (
	LeaseAction   LeaseKind = "ACTION"
	LeaseMovement LeaseKind = "MOVEMENT"
	LeaseItem     LeaseKind = "ITEM"
	LeaseDialog   LeaseKind = "DIALOG"
)

// TaskLease is generation-scoped. Epoch prevents a released token from being
// accepted after the same task reacquires the same lease.
type TaskLease struct {
	Kind       LeaseKind
	Owner      TaskID
	AcquiredAt time.Time
	Generation uint64
	Epoch      uint64
}

// TaskOperationFence keeps one in-flight operation stable while scheduler
// policy and authoritative snapshots are reconciled. The fence is scoped to a
// login generation so stale callbacks cannot wake a new session.
type TaskOperationFence struct {
	ID                        string
	Kind                      TaskStatus
	SessionGeneration         uint64
	SentAt                    time.Time
	ReceiptAt                 time.Time
	Deadline                  time.Time
	SnapshotRevisionAtSend    uint64
	SnapshotRevisionAtReceipt uint64
	ExpectedDeltaFingerprint  string
}

// TaskRetryFence is independent from the displayed scheduler status. A task
// parked by cross-task policy therefore cannot lose or shorten its retry delay.
type TaskRetryFence struct {
	Attempt        int
	NextEligibleAt time.Time
	Cause          string
	Generation     uint64
}

func (lease TaskLease) Held() bool {
	return lease.Kind != "" && lease.Owner != ""
}

// SchedulerState owns only exclusivity state; it does not contain server or
// task progress state.
type SchedulerState struct {
	ActionLease   TaskLease
	MovementLease TaskLease
	ItemLease     TaskLease
	DialogLease   TaskLease
	Epoch         uint64
}

func (state SchedulerState) Lease(kind LeaseKind) TaskLease {
	switch kind {
	case LeaseAction:
		return state.ActionLease
	case LeaseMovement:
		return state.MovementLease
	case LeaseItem:
		return state.ItemLease
	case LeaseDialog:
		return state.DialogLease
	default:
		return TaskLease{}
	}
}

// TaskDefinition is immutable registration metadata. Future placeholders use
// the same shape but are intentionally never registered with a runner.
type TaskDefinition struct {
	TaskID            TaskID
	TaskGroup         TaskGroup
	Priority          int
	RequiredSnapshots []SnapshotKind
	// Recheck policy caches only terminal no-work decisions; receipt and data
	// waits still reconcile on every scheduler pass.
	RecheckInterval           time.Duration
	RecheckSnapshots          []SnapshotKind
	Dependencies              []TaskID
	TeamPurpose               TeamPurpose
	RequiredActivityType      ActivityType
	SafeZoneRequired          bool
	EventConflictPolicy       EventConflictPolicy
	RequiredLeases            []LeaseKind
	ConflictsWithItemWorkflow bool
	// WatchdogTimeout bounds one in-flight scheduler wait. Zero leaves recovery
	// to a controller's narrower state-specific timeout.
	WatchdogTimeout time.Duration
	Description     string
}

// TaskRuntimeState is the mutable progress record for exactly one task.
type TaskRuntimeState struct {
	TaskID               TaskID
	TaskGroup            TaskGroup
	Priority             int
	Status               TaskStatus
	TriggerReason        string
	RequiredSnapshots    []SnapshotKind
	Dependencies         []TaskID
	RequiredLeases       []LeaseKind
	TeamPurpose          TeamPurpose
	RequiredActivityType ActivityType
	ActivityBinding      ActivityBinding
	SafeZoneRequired     bool
	EventConflictPolicy  EventConflictPolicy
	LastAttemptAt        time.Time
	LastSuccessAt        time.Time
	WaitingSince         time.Time
	NextEligibleAt       time.Time
	PeriodKey            string
	SnapshotRevision     uint64
	Generation           uint64
	RetryCount           int
	BlockReason          string
	PendingOperation     string
	Receipt              string
	OperationFence       TaskOperationFence
	RetryFence           TaskRetryFence
	SnapshotWakePending  bool
	ActionLease          TaskLease
	HeldLeases           []LeaseKind
	Result               string
}

// TaskEvaluation is the complete desired state after reconciling authoritative
// data. Scalar zero values clear prior progress; nil slice fields keep the
// current runtime value, while a non-nil empty slice clears it.
type TaskEvaluation struct {
	Status            TaskStatus
	Priority          int
	TriggerReason     string
	BlockReason       string
	RequiredSnapshots []SnapshotKind
	Dependencies      []TaskID
	RequiredLeases    []LeaseKind
	// ActivityBinding is required for activity-scoped tasks. A nil pointer keeps
	// the previous binding; a pointer to the zero value clears it.
	ActivityBinding  *ActivityBinding
	NextEligibleAt   time.Time
	PeriodKey        string
	PendingOperation string
	Receipt          string
	Result           string
}

// TaskStepResult is returned after one bounded task step. Its scalar fields
// replace prior progress. RetainLeases is explicit so a receipt wait can keep
// an atomic item/dialog lease without accidentally retaining movement ownership.
type TaskStepResult struct {
	Status           TaskStatus
	TriggerReason    string
	BlockReason      string
	NextEligibleAt   time.Time
	PeriodKey        string
	PendingOperation string
	Receipt          string
	Result           string
	RetainLeases     []LeaseKind
}

// TaskSnapshotView exposes only scheduler metadata. Task adapters may type
// assert the concrete snapshot when they need feature-specific data.
type TaskSnapshotView interface {
	SnapshotKnown(kind SnapshotKind) bool
	SnapshotRevision(kind SnapshotKind) uint64
	SnapshotGeneration() uint64
	SafeZoneState() (safe bool, known bool)
	EventWindowState() (active bool, known bool)
}

type TaskContext struct {
	Now      time.Time
	Snapshot TaskSnapshotView
	State    TaskRuntimeState
}

type TaskStepContext struct {
	TaskContext
	Leases SchedulerState
}

type TaskReconcileFunc func(TaskContext) TaskEvaluation
type TaskStepFunc func(TaskStepContext) TaskStepResult
type TaskRecoveryAction string

const (
	// TaskRecoveryRetry is reserved for read-only operations that can be
	// repeated locally without duplicating a server mutation.
	TaskRecoveryRetry TaskRecoveryAction = "RETRY"
	// TaskRecoveryReconnect rebuilds every controller from authoritative login
	// snapshots before any mutating workflow can run again.
	TaskRecoveryReconnect TaskRecoveryAction = "RECONNECT"
)

type TaskRecoveryResult struct {
	Action TaskRecoveryAction
	Detail string
}

type TaskRecoverFunc func(TaskRecoveryContext) TaskRecoveryResult

type TaskRecoveryContext struct {
	Now     time.Time
	State   TaskRuntimeState
	Timeout time.Duration
}

type TaskRegistration struct {
	Definition TaskDefinition
	Reconcile  TaskReconcileFunc
	Step       TaskStepFunc
	Recover    TaskRecoverFunc
	// CombatLane đưa tác vụ ra khỏi suất MỘT-TASK-MỖI-NHỊP và cho nó một làn
	// chạy riêng (TaskScheduler.RunCombatLane), chạy mỗi nhịp, trước mọi việc
	// vặt.
	//
	// Vì sao phải có ở tầng kiến trúc chứ không phải một ngoại lệ rải rác:
	// client không có bộ lập lịch cho chiến đấu. AutoAi kiểm mỗi khung hình,
	// không xin phép ai, không xếp hàng với việc gì (kautoai.cpp:1045). Bot đặt
	// PK ngang hàng với chế đồ và mua bán, nên mỗi nhịp chỉ một trong số đó được
	// chạy. Đo trên log 31/08/2026: 8.183 dòng PK_IDLE_WITH_TARGET, trong đó
	// 2.026 dòng (80% số dòng bị chặn) mang movement_owner=FUTURE_COMBAT_APPROACH
	// — chính chuyến đi tiếp cận khoá đòn của nó — và
	// COMBAT_APPROACH_HALTED_IN_RANGE bằng 0 trong cả lượt.
	//
	// Làn riêng KHÔNG bỏ lease: hai tay hai chân vẫn phải loại trừ lẫn nhau, đó
	// là ràng buộc vật lý chứ không phải thủ tục. Nó cũng KHÔNG bỏ
	// NextEligibleAt: sàn nhịp ra chiêu và hạn chờ biên nhận là hợp đồng với
	// server. Cái bị bỏ đúng một thứ — việc phải XẾP HÀNG với những tác vụ
	// không liên quan.
	CombatLane bool
}

// CurrentTaskDefinitions is a catalog, not an active registry. Wiring code
// registers adapters explicitly so no definition can emit actions by itself.
var CurrentTaskDefinitions = []TaskDefinition{
	currentTask(TaskIDRefreshServerTime, TaskGroupSnapshot, TaskPriorityRefreshServerTime,
		[]SnapshotKind{SnapshotLogin}, nil, TeamPurposeNone, false, EventConflictAllow,
		nil, "Refresh authoritative GameServer daytime"),
	currentTask(TaskIDRefreshNPCSnapshot, TaskGroupSnapshot, TaskPriorityRefreshNPCSnapshot,
		[]SnapshotKind{SnapshotLogin}, nil, TeamPurposeNone, false, EventConflictAllow,
		nil, "Request full NPC snapshots discovered through mini sync"),
	currentTask(TaskIDRefreshTeamSnapshot, TaskGroupSnapshot, TaskPriorityRefreshTeamSnapshot,
		[]SnapshotKind{SnapshotLogin}, nil, TeamPurposeNone, false, EventConflictAllow,
		nil, "Request the authoritative team snapshot"),

	currentTask(TaskIDOnboardGrantItems, TaskGroupOnboarding, TaskPriorityOnboardGrantItems,
		[]SnapshotKind{SnapshotLogin, SnapshotInventory}, nil, TeamPurposeNone, true,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Grant onboarding items"),
	currentTask(TaskIDOnboardInitializeCharacter, TaskGroupOnboarding, TaskPriorityOnboardInitializeCharacter,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory}, []TaskID{TaskIDOnboardGrantItems}, TeamPurposeNone,
		true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Initialize faction and route"),
	currentTask(TaskIDOnboardHorse, TaskGroupOnboarding, TaskPriorityOnboardHorse,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotEquipment},
		[]TaskID{TaskIDOnboardInitializeCharacter}, TeamPurposeNone, true, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Receive and equip onboarding horse"),
	currentTask(TaskIDAutoEquip, TaskGroupOnboarding, TaskPriorityAutoEquip,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotEquipment}, nil, TeamPurposeNone,
		true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Equip onboarding equipment"),
	currentTask(TaskIDEnsureMounted, TaskGroupOnboarding, TaskPriorityEnsureMounted,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory, SnapshotWorld},
		[]TaskID{TaskIDOnboardHorse},
		TeamPurposeNone, false, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Ensure mounted state"),

	currentTask(TaskIDRallyBattlefield, TaskGroupNormal, TaskPriorityRallyBattlefield,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotTeam,
			SnapshotOrganization, SnapshotWorld, SnapshotSkills},
		nil, TeamPurposeNone, false, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Rally to the PK battlefield and re-enter after death"),

	currentTask(TaskIDClanCreateTeam, TaskGroupClan, TaskPriorityClanCreateTeam,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotOrganization}, nil, TeamPurposeCreateClan,
		true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Create the clan founding party"),
	currentTask(TaskIDClanJoinCreateTeam, TaskGroupClan, TaskPriorityClanJoinCreateTeam,
		[]SnapshotKind{SnapshotTeam, SnapshotOrganization}, nil, TeamPurposeCreateClan, false,
		EventConflictAllow, []LeaseKind{LeaseAction}, "Join the clan founding party"),
	currentTask(TaskIDClanCreate, TaskGroupClan, TaskPriorityClanCreate,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotOrganization, SnapshotWorld, SnapshotInventory},
		[]TaskID{TaskIDClanCreateTeam, TaskIDClanJoinCreateTeam}, TeamPurposeCreateClan, true,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Create the clan"),
	currentTask(TaskIDClanReleaseCreateTeam, TaskGroupClan, TaskPriorityClanReleaseCreateTeam,
		[]SnapshotKind{SnapshotTeam, SnapshotOrganization}, []TaskID{TaskIDClanCreate}, TeamPurposeCreateClan,
		true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Release the clan founding party"),
	// Bốn tác vụ HẬU LẬP dưới đây KHÔNG đòi vùng an toàn. Xem chú thích dài ở
	// TaskIDGuildAppointOfficers: chúng chỉ gửi lệnh script, không mở hộp thoại
	// NPC nào, và đòi vùng an toàn tạo ra một vòng khoá chết với
	// RETURN_TO_HOME_MAP.
	currentTask(TaskIDClanInviteMembers, TaskGroupClan, TaskPriorityClanInviteMembers,
		[]SnapshotKind{SnapshotOrganization}, []TaskID{TaskIDClanCreate}, TeamPurposeNone, false,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Invite configured clan members"),
	currentTask(TaskIDClanAppointOfficers, TaskGroupClan, TaskPriorityClanAppointOfficers,
		[]SnapshotKind{SnapshotOrganization}, []TaskID{TaskIDClanCreate}, TeamPurposeNone, false,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Appoint clan officers"),
	currentTask(TaskIDClanFriendship, TaskGroupClan, TaskPriorityClanFriendship,
		[]SnapshotKind{SnapshotOrganization, SnapshotWorld}, []TaskID{TaskIDClanCreate}, TeamPurposeNone, false,
		EventConflictAllow, []LeaseKind{LeaseAction}, "Add configured clan friends"),

	currentTask(TaskIDGuildCreateTeam, TaskGroupGuild, TaskPriorityGuildCreateTeam,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotOrganization}, []TaskID{TaskIDClanCreate},
		TeamPurposeCreateGuild, true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Create the guild founding party"),
	currentTask(TaskIDGuildJoinCreateTeam, TaskGroupGuild, TaskPriorityGuildJoinCreateTeam,
		[]SnapshotKind{SnapshotTeam, SnapshotOrganization}, []TaskID{TaskIDClanCreate}, TeamPurposeCreateGuild,
		false, EventConflictAllow, []LeaseKind{LeaseAction}, "Join the guild founding party"),
	currentTask(TaskIDGuildCreate, TaskGroupGuild, TaskPriorityGuildCreate,
		[]SnapshotKind{SnapshotCharacter, SnapshotTeam, SnapshotOrganization, SnapshotWorld, SnapshotInventory},
		[]TaskID{TaskIDGuildCreateTeam, TaskIDGuildJoinCreateTeam}, TeamPurposeCreateGuild, true,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Create the guild"),
	currentTask(TaskIDGuildReleaseCreateTeam, TaskGroupGuild, TaskPriorityGuildReleaseCreateTeam,
		[]SnapshotKind{SnapshotTeam, SnapshotOrganization}, []TaskID{TaskIDGuildCreate}, TeamPurposeCreateGuild,
		true, EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Release the guild founding party"),
	// KẾT NẠP TỘC VÀO BANG KHÔNG ĐÒI VÙNG AN TOÀN.
	//
	// Đây là một VÒNG KHOÁ CHẾT, không phải một chốt an toàn bị đặt hơi chặt.
	// Đo trên phase17 (19/08/2026), hai bang chủ dừng hẳn ở đúng cặp trạng thái
	// này và không bao giờ thoát ra:
	//
	//	HồngTuyết (bang VânMộng), 11:08:15 -> hết log lúc 11:21, ở map 104:
	//	  GUILD_APPOINT_OFFICERS  PARKED  safe_zone_required
	//	  RETURN_TO_HOME_MAP      PARKED  organization_task_pending:tong_invite_kins
	//	TâyĐộc (bang HắcMinh), 11:16:30 -> hết log, ở map 101: y hệt.
	//
	// Đọc theo chiều nào cũng thấy vòng: kết nạp tộc đòi đứng trong vùng an
	// toàn, mà việc DUY NHẤT đưa nhân vật về vùng an toàn — RETURN_TO_HOME_MAP —
	// lại bị đỗ vì chính việc kết nạp tộc đang chờ. Không bên nào tự nhả.
	//
	// Hậu quả đo được: 11 lời mời tộc vào bang được gửi trong khoảng
	// 11:04:34-11:07:52, rồi TUYỆT ĐỐI không thêm lời nào nữa trong 13 phút cuối,
	// kể cả khi LinhSơn, MộngĐiệp, ThủyKính (bang VânMộng) và UMinh (bang
	// HắcMinh) đã lập xong tộc lúc 11:10 và đủ mọi điều kiện kết nạp. Đúng 5
	// trong 9 tộc "chưa vào bang" của phiên nằm ở hai bang này.
	//
	// Vì sao bỏ chốt là ĐÚNG chứ không phải nới ẩu: bước này gửi đúng một gói
	// script — Tong:JoinReply với KinID và MemberID — và server xử lý nó trong
	// KKin.GetKin(nKinId), dữ liệu tộc do GameCenter đồng bộ cho mọi
	// GameServer. Không có hộp thoại NPC, không có giao dịch túi đồ, không có
	// mốc thời gian nào để nhân vật phải đứng yên bảo toàn. Vùng an toàn sinh ra
	// cho những bước MỞ HỘP THOẠI (lập tộc/lập bang ở NPC Đặc sứ) — và các bước
	// đó vẫn giữ nguyên chốt.
	currentTask(TaskIDGuildAppointOfficers, TaskGroupGuild, TaskPriorityGuildAppointOfficers,
		[]SnapshotKind{SnapshotOrganization}, []TaskID{TaskIDGuildCreate}, TeamPurposeNone, false,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement}, "Invite guild clans and appoint offices"),

	periodicMaintenanceTask(TaskIDRepairEquipment, TaskPriorityRepairEquipment,
		[]SnapshotKind{SnapshotEquipment, SnapshotInventory}, nil,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Repair worn equipment"),
	maintenanceTask(TaskIDClaimDailyEnergy, TaskPriorityClaimDailyEnergy,
		[]SnapshotKind{SnapshotResources, SnapshotTeam}, nil,
		[]LeaseKind{LeaseAction}, "Claim daily gather and make points"),
	maintenanceTask(TaskIDClaimCraftMaterials, TaskPriorityClaimCraftMaterials,
		[]SnapshotKind{SnapshotInventory, SnapshotCrafting}, nil,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Claim server-verified craft material targets"),
	maintenanceTask(TaskIDClaimCraftRecipe, TaskPriorityClaimCraftRecipe,
		[]SnapshotKind{SnapshotCrafting, SnapshotResources}, nil,
		[]LeaseKind{LeaseAction}, "Claim a missing required recipe"),
	maintenanceTask(TaskIDCraftCurrentEquipment, TaskPriorityCraftCurrentEquipment,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]TaskID{TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe}, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
		"Craft current-level equipment"),
	periodicMaintenanceTask(TaskIDCraftFutureEquipment, TaskPriorityCraftFutureEquipment,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]TaskID{TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe, TaskIDCraftCurrentEquipment},
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
		"Craft equipment for a future level"),
	periodicMaintenanceTask(TaskIDEquipNewEquipment, TaskPriorityEquipNewEquipment,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory}, nil,
		[]SnapshotKind{SnapshotCharacter, SnapshotEquipment, SnapshotInventory},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Equip a confirmed upgrade"),
	periodicMaintenanceTask(TaskIDTransferEnhancement, TaskPriorityTransferEnhancement,
		[]SnapshotKind{SnapshotEquipment, SnapshotInventory, SnapshotResources}, nil,
		[]SnapshotKind{SnapshotEquipment, SnapshotInventory, SnapshotResources},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Transfer enhancement to replacement equipment"),
	periodicMaintenanceTask(TaskIDEnhanceEquipment, TaskPriorityEnhanceEquipment,
		[]SnapshotKind{SnapshotEquipment, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		// Không cường hoá một món sắp bị thay: mặc đồ mới và rút cường hoá phải
		// xong trước. Hai task đó luôn về NOT_APPLICABLE khi không còn việc, nên
		// chờ chúng không kẹt được.
		//
		// KHÔNG thêm CRAFT_CURRENT_EQUIPMENT vào đây: nó đậu vô hạn ở
		// daily_resource_dependency/cash_dependency, mà phụ thuộc chỉ được gỡ khi
		// task kia DONE_FOR_PERIOD hoặc NOT_APPLICABLE. Thứ tự chế đồ trước cường
		// hoá đã nằm sẵn trong priority 960 > 920.
		[]TaskID{TaskIDEquipNewEquipment, TaskIDTransferEnhancement},
		[]SnapshotKind{SnapshotEquipment, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Enhance equipment from a complete matrix plan"),
	periodicMaintenanceTask(TaskIDConvertCrystals, TaskPriorityConvertCrystals,
		[]SnapshotKind{SnapshotInventory, SnapshotCrafting}, nil,
		[]SnapshotKind{SnapshotInventory, SnapshotCrafting},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Convert crystals required by another valid plan"),
	periodicMaintenanceTask(TaskIDCraftShell, TaskPriorityCraftShell,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]TaskID{TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe, TaskIDCraftCurrentEquipment},
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotResources, SnapshotCrafting},
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
		"Craft shells from surplus resources"),
	// Phi phong KHÔNG giữ làn vật phẩm: bước này chỉ xin Gamecenter mở một lượt
	// cho cả hạm đội rồi trả lượt ngay, còn việc đi Tiền Trang và mặc đồ do
	// MantleController lo — và bộ điều khiển đó bị safeToAdopt() từ chối khi làn
	// vật phẩm còn bận. Vì thế danh sách lease để rỗng.
	periodicMaintenanceTask(TaskIDBuyMantle, TaskPriorityBuyMantle,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotEquipment}, nil,
		[]SnapshotKind{SnapshotCharacter, SnapshotInventory, SnapshotEquipment},
		nil, "Open a fleet mantle run once the item cycle is idle"),

	currentTask(TaskIDAutoAcceptNormalTeam, TaskGroupNormal, TaskPriorityAutoAcceptNormalTeam,
		[]SnapshotKind{SnapshotTeam, SnapshotInventory}, nil, TeamPurposeNormalGroup, false, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Accept a normal party invite"),
	currentTask(TaskIDReturnHome, TaskGroupNormal, TaskPriorityReturnHome,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotInventory}, nil,
		TeamPurposeNone, false, EventConflictParkWhenActive,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem}, "Return an idle character to its configured home map"),
	currentTask(TaskIDMove, TaskGroupNormal, TaskPriorityMove,
		[]SnapshotKind{SnapshotCharacter, SnapshotWorld}, nil, TeamPurposeNone, false, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Execute requested movement"),
	currentTask(TaskIDFormation, TaskGroupNormal, TaskPriorityFormation,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam}, nil, TeamPurposeNormalGroup, false, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Move to the assigned formation slot"),
	currentTask(TaskIDFollowLeader, TaskGroupNormal, TaskPriorityFollowLeader,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam}, nil, TeamPurposeNormalGroup, false, EventConflictAllow,
		[]LeaseKind{LeaseAction, LeaseMovement}, "Follow the current party leader"),
	currentTask(TaskIDUseQianKunTalisman, TaskGroupNormal, TaskPriorityUseQianKunTalisman,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotInventory}, nil, TeamPurposeNormalGroup, false,
		EventConflictAllow, []LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Use a Qian Kun talisman"),
	currentTask(TaskIDFriendship, TaskGroupNormal, TaskPriorityFriendship,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotOrganization}, nil, TeamPurposeNone, false,
		EventConflictAllow, []LeaseKind{LeaseAction}, "Add a validated friend"),
	currentTask(TaskIDTradeShell, TaskGroupNormal, TaskPriorityTradeShell,
		[]SnapshotKind{SnapshotWorld, SnapshotTeam, SnapshotInventory}, nil,
		TeamPurposeNormalGroup, true, EventConflictParkWhenActive,
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem, LeaseDialog}, "Trade confirmed shell inventory"),
}

func currentTask(id TaskID, group TaskGroup, priority int, snapshots []SnapshotKind,
	dependencies []TaskID, purpose TeamPurpose, safeZone bool, eventPolicy EventConflictPolicy,
	leases []LeaseKind, description string) TaskDefinition {
	// Normal, onboarding, and organization work must drain before a role-local
	// activity reservation. Snapshot refresh remains explicitly allowed.
	//
	// [FIX_EVENT_PARK_TEAM 2026-09-03] AUTO_ACCEPT_NORMAL_TEAM ĐƯỢC MIỄN TRỪ
	// như ENSURE_MOUNTED.
	//
	// Lập tổ đội KHÔNG phải việc vặt tranh lượt với sự kiện — nó là ĐIỀU KIỆN
	// CẦN của chính sự kiện. Vào Tống Kim là mất PT (server đẩy mỗi người vào
	// chiến trường rồi rã đội), mà cổng Hậu Doanh lại đòi GetTeamMemberList()
	// khác rỗng (battle_trap.lua:_BaseToOuter) nên phải PT LẠI NGAY TRONG ĐÓ
	// mới ra khỏi được. Đỗ đường lập đội trong lúc sự kiện chạy là tự khoá
	// chính mình: cổng chờ tổ đội, mà tổ đội thì chờ sự kiện kết thúc.
	//
	// Đo trên log 03/09/2026: in_team đạt 300/300 lúc 20:47 khi còn đi train,
	// rồi sụp 274 -> 188 -> 97 -> 24 -> 0 trong bốn phút từ 20:50 (lúc vào Tống
	// Kim) và ĐỨNG NGUYÊN 0 suốt tới 21:05. Sau 20:54 danh sách task chỉ còn
	// FUTURE_TK_COMBAT và FUTURE_TK_MOVE; REFRESH_TEAM_SNAPSHOT từ 361 xuống 0.
	// Kết quả: 4.855 dòng TONG_KIM_REAR_CAMP_GATE_BLOCKED, không một ai ra khỏi
	// Hậu Doanh.
	//
	// Tác vụ này ĐÃ khai báo EventConflictAllow ở nơi định nghĩa — ý định của
	// tác giả là cho chạy trong sự kiện — nhưng luật ép kiểu bên dưới ghi đè
	// mất vì nó thuộc TaskGroupNormal.
	// [FIX_EVENT_FOLLOW_POLICY 2026-09-08] Đi bộ theo đội trưởng vẫn chạy trong
	// sự kiện; đổi ALLOW thành PARK ở đây làm mất toàn bộ lượt FOLLOW_LEADER.
	if id != TaskIDEnsureMounted && id != TaskIDAutoAcceptNormalTeam && id != TaskIDFollowLeader &&
		eventPolicy == EventConflictAllow && group != TaskGroupSnapshot &&
		(group == TaskGroupOnboarding || group == TaskGroupClan ||
			group == TaskGroupGuild || group == TaskGroupNormal) {
		eventPolicy = EventConflictParkWhenActive
	}
	definition := TaskDefinition{
		TaskID: id, TaskGroup: group, Priority: priority,
		RequiredSnapshots: cloneSnapshotKinds(snapshots), Dependencies: cloneTaskIDs(dependencies),
		TeamPurpose: purpose, SafeZoneRequired: safeZone, EventConflictPolicy: eventPolicy,
		RequiredLeases: cloneLeaseKinds(leases), Description: description,
	}
	definition.WatchdogTimeout = taskWatchdogTimeout(id, group)
	return definition
}

func maintenanceTask(id TaskID, priority int, snapshots []SnapshotKind, dependencies []TaskID,
	leases []LeaseKind, description string) TaskDefinition {
	definition := currentTask(id, TaskGroupMaintenance, priority, snapshots, dependencies, TeamPurposeNone,
		true, EventConflictParkWhenActive, leases, description)
	definition.ConflictsWithItemWorkflow = true
	return definition
}

func taskWatchdogTimeout(id TaskID, group TaskGroup) time.Duration {
	switch group {
	case TaskGroupSnapshot:
		return snapshotTaskWatchdogTimeout
	case TaskGroupOnboarding:
		return longTaskWatchdogTimeout
	case TaskGroupClan, TaskGroupGuild:
		return organizationTaskWatchdogTimeout
	}
	switch id {
	case TaskIDAutoAcceptNormalTeam, TaskIDReturnHome:
		return organizationTaskWatchdogTimeout
	case TaskIDClaimCraftMaterials, TaskIDClaimCraftRecipe, TaskIDClaimDailyEnergy,
		TaskIDRepairEquipment:
		return adminTaskWatchdogTimeout
	case TaskIDEquipNewEquipment, TaskIDTradeShell:
		return defaultTaskWatchdogTimeout
	case TaskIDCraftCurrentEquipment, TaskIDCraftFutureEquipment, TaskIDCraftShell,
		TaskIDTransferEnhancement, TaskIDEnhanceEquipment, TaskIDConvertCrystals:
		return longTaskWatchdogTimeout
	default:
		// Movement/follow and continuous phase-6 controllers own progress-aware
		// deadlines. A scheduler wall clock would cancel valid travel or combat.
		return 0
	}
}

func periodicMaintenanceTask(id TaskID, priority int, snapshots []SnapshotKind, dependencies []TaskID,
	recheckSnapshots []SnapshotKind, leases []LeaseKind, description string) TaskDefinition {
	definition := maintenanceTask(id, priority, snapshots, dependencies, leases, description)
	definition.RecheckInterval = maintenanceTaskRecheckInterval
	definition.RecheckSnapshots = cloneSnapshotKinds(recheckSnapshots)
	return definition
}

func cloneTaskDefinition(definition TaskDefinition) TaskDefinition {
	definition.RequiredSnapshots = cloneSnapshotKinds(definition.RequiredSnapshots)
	definition.RecheckSnapshots = cloneSnapshotKinds(definition.RecheckSnapshots)
	definition.Dependencies = cloneTaskIDs(definition.Dependencies)
	definition.RequiredLeases = cloneLeaseKinds(definition.RequiredLeases)
	return definition
}

func cloneTaskRuntimeState(state TaskRuntimeState) TaskRuntimeState {
	// Definition-backed slices are immutable inside the scheduler. HeldLeases
	// remains task-local because syncTaskLeases reuses its backing array.
	state.HeldLeases = cloneLeaseKinds(state.HeldLeases)
	return state
}

func cloneTaskRuntimeStateForBoundary(state TaskRuntimeState) TaskRuntimeState {
	state = cloneTaskRuntimeState(state)
	state.RequiredSnapshots = cloneSnapshotKinds(state.RequiredSnapshots)
	state.Dependencies = cloneTaskIDs(state.Dependencies)
	state.RequiredLeases = cloneLeaseKinds(state.RequiredLeases)
	return state
}

func cloneSnapshotKinds(values []SnapshotKind) []SnapshotKind {
	return append([]SnapshotKind(nil), values...)
}

func cloneTaskIDs(values []TaskID) []TaskID {
	return append([]TaskID(nil), values...)
}

func cloneLeaseKinds(values []LeaseKind) []LeaseKind {
	return append([]LeaseKind(nil), values...)
}

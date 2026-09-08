package botbehavior

import (
	"errors"
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gsclock"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsfriend"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gslifeskill"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsrepute"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsskill"
	"kiemthe/bot-platform/bot-runtime/gstask"
	"kiemthe/bot-platform/bot-runtime/gsteam"
	"kiemthe/bot-platform/bot-runtime/gstong"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
	"kiemthe/bot-platform/bot-runtime/organization"
)

// Bot ghép các mảnh hành vi lại: theo dõi thế giới, túi đồ, tổ đội, bám theo
// đội trưởng và di chuyển.
//
// Bot chỉ điều phối. Mọi quyết định cụ thể nằm ở TeamState, Follower và Mover,
// còn việc dựng gói nằm ở các package gs*. Nhờ tách như vậy, thêm hành vi mới
// (đánh quái, nhặt đồ, làm nhiệm vụ) không phải đụng vào những phần đã chạy được.
type Bot struct {
	config           Config
	log              *botlog.Logger
	send             Sender
	world            *gsworld.World
	character        *gschar.Tracker
	combat           *gscombat.Tracker
	skills           *gsskill.Tracker
	tasks            *gstask.Tracker
	repute           *gsrepute.Tracker
	planner          *SkillPlanner
	inventory        *gsitem.Inventory
	team             *TeamState
	mover            *Mover
	follower         *Follower
	spreader         *Spreader
	chat             *ChatController
	onboarder        *Onboarder
	equipper         *Equipper
	traveler         *Traveler
	organizer        *Organizer
	training         *TrainingController
	crafter          *CraftController
	trader           *ShellTradeController
	daily            *DailyResourceController
	repairer         *RepairController
	forge            *ForgeController
	arbiter          *ItemOperationArbiter
	items            *itemWorkflowScheduler // Legacy planner is retained inert for compatibility helpers.
	scheduler        *TaskScheduler
	snapshots        *ServerSnapshotBuilder
	serverClock      *gsclock.Clock
	serverClockHub   *phase7ClockHub
	activityDirector *gsactivity.Director
	selfDefense      *selfDefenseController
	prestige         *PrestigeController
	activityBuyback  *ActivityBuybackController
	youlong          *YoulongController
	dailyJadeFlower  *DailyBoonController
	dailyBlessing    *DailyBoonController
	goldenBags       *GoldenBagController
	tongKim          *TongKimController
	baiHuTang        *BaiHuTangController
	worldBoss        *WorldBossController
	mantle           *MantleController

	contextGate         *RuntimeContextGate
	scriptCallbacks     []scriptCallbackSubscriber
	serverClockLocation *time.Location
	phase7Windows       []gsactivity.Window
	phase7WindowsFrom   time.Time
	phase7WindowsUntil  time.Time
	activityReadiness   activityReadinessLatch
	phase7WatchBinding  gsactivity.RunBinding
	phase7WatchPhase    gsactivity.Phase
	phase7WatchRevision uint64
	phase7WatchStarted  time.Time
	phase7WatchDeadline time.Time
	phase6EntityScratch []gsworld.Entity
	phase6TargetScratch []gscombat.TargetCandidate
	phase6TargetWork    gscombat.TargetSelectionWorkspace
	// phase6LastSelection giữ kết quả của lần quét mục tiêu gần nhất, CHỈ để ghi
	// log. Xem TargetSelectionResult.Reject: không có nó thì mọi lần "không có
	// mục tiêu" đều in ra như nhau và không suy luận được gì.
	phase6LastSelection   gscombat.TargetSelectionResult
	phase6LastSelectionAt time.Time
	phase6LastSelectionOK bool
	// movementStallLoggedAt giữ nhịp ghi MOVE_LEASE_STALLED.
	movementStallLoggedAt time.Time
	random                *rand.Rand

	role                      string
	granter                   ItemGranter
	operations                AdminOperations
	limiter                   *OperationLimiter
	generation                uint64
	loginReady                bool
	loginReadyAt              time.Time
	progressionWaveStage      progressionWaveStage
	progressionWaveStageSince time.Time
	// Dấu vân tay tiến độ của bước hiện tại. Xem noteProgressionWaveProgress:
	// đồng hồ hết hạn đo "bao lâu rồi không nhích được nấc nào", không phải "đã
	// vào bước bao lâu rồi".
	progressionWaveProgressStage progressionWaveStage
	progressionWaveProgressMark  uint64
	progressionWaveProgressKnown bool

	loginSelfRepairs          int
	loginSelfRepairAt         time.Time
	snapshotQuietAt           time.Time
	snapshotLogged            bool
	movementLease             TaskLease
	normalTeamBinding         TeamBindingToken
	homeReturnSuppressedUntil time.Time
	// [FIX_PK_TRACE 2026-09-04] Sườn của trạng thái PK: chữ ký gần nhất đã ghi
	// và số lần đã đổi. Ghi theo sườn nên 300 bot đứng yên không tốn dòng nào;
	// bộ đếm changes đi kèm để một chuỗi nhấp nháy không bị đọc nhầm thành
	// "chỉ đổi một lần" (bài học SKILL_ALLOC_GUARD_SUMMARY, CLAUDE.md §4).
	pkTraceSignature [4]int
	pkTraceKnown     bool
	pkTraceChanges   int
	pkTraceAt        time.Time
	worldScanAt      time.Time
	// loginSeq giữ trạng thái trình tự kiểm tra khi nhân vật online
	// (state vĩnh viễn → tộc → bang → ngày → giờ). Xem login_sequence.go.
	loginSeq loginSequenceState
	// phase6NoEffect là sổ witness "đánh N phát không mất máu" theo mục tiêu.
	// Xem phase6_no_effect.go.
	phase6NoEffect map[uint32]*phase6NoEffectWitness
	// Session luồng của TỪNG PT: plan hiện thời, leader trực tiếp, mốc engage
	// cuối, và trạng thái luồng giải tán. Xem party_session.go.
	flowPlan                 partyFlowPlan
	flowPlanAt               time.Time
	flowPartyLeader          string
	flowLastEngageTarget     uint32
	flowScanBlockedLogAt     time.Time
	flowDissolveRequestAt    time.Time
	flowDissolveNextAt       time.Time
	flowDissolveLastSentAt   time.Time
	flowDissolveStuckLogged  time.Time
	flowDissolveAttempts     int
	flowDissolvedForActivity string
	flowEventExemptLogAt     time.Time
	// [REQ16_HOURLY_CHAIN 2026-09-05] Van chờ Du Long của chuỗi theo giờ: mốc
	// bắt đầu chờ và ngày đã log hết hạn. Xem hourly_chain.go.
	hourlyChainWaitSince        time.Time
	hourlyChainTimeoutLoggedFor string
	// [FIX_SIGHTING_LATENCY 2026-09-04] Sổ ghi npc đã từng ra đòn, để
	// COMBAT_FIRST_REACTION chỉ ghi một dòng cho mỗi mục tiêu.
	phase6Reacted map[uint32]struct{}
	// [FIX_QIANKUN_SPAM 2026-09-04] Nhịp in PK_QIANKUN_DIALOG_IGNORED: hộp
	// thoại Càn Khôn Phù cũ/trễ tới là một dòng, và log 03/09/2026 ghi 1.065
	// dòng chỉ vì Tống Kim sở hữu vai trong lúc recall cũ còn treo. Việc HUỶ
	// teleport vẫn chạy mọi nhịp; chỉ có dòng LOG được tiết chế, kèm bộ đếm
	// số dòng đã nuốt để không mất tín hiệu (bài học SKILL_ALLOC_GUARD_SUMMARY:
	// tiết chế theo thời gian, đính kèm bộ đếm).
	qiankunIgnoreLogAt      time.Time
	qiankunIgnoreSuppressed int
	mapChangedAt            time.Time

	lastStats                 time.Time
	lastSentPackets           uint64
	lastOnlineMark            time.Time
	lastMapID                 int32
	lastSubWorldID            int32
	seenMapID                 bool
	lastDialog                time.Time
	lastMoveSnapshotRequest   time.Time
	moveSnapshotBudgetNextAt  time.Time
	moveSnapshotBudgetBackoff time.Duration
	npcSnapshotBudgetNextAt   time.Time
	npcSnapshotBudgetBackoff  time.Duration
	npcRequests               map[uint32]npcSnapshotRequest
	itemStationary            bool // Used only by inert compatibility helpers.
	teamSnapshotRequestedAt   time.Time
	teamSnapshotAttempts      int
	// teamSnapshotForcedMuteUntil là mốc hết nghỉ sau khi ngừng ép xin ảnh chụp
	// đội. Xem teamSnapshotForcedGiveUp.
	teamSnapshotForcedMuteUntil time.Time
	teamSnapshotNextAt          time.Time
	teamSnapshotBackoff         time.Duration
	lastClockErrorAt            time.Time
	// strandedEscapeAt là lần cuối đã đánh thức lối thoát khỏi ô chết. Xem
	// escapeStrandedCell.
	strandedEscapeAt      time.Time
	lastCombatParseLog    time.Time
	lastSkillParseLog     time.Time
	lastSkillUnknownLog   time.Time
	lastScriptParseLog    time.Time
	lastReputeParseLog    time.Time
	lastRequestNpcFailLog time.Time
	lastShadowLifeState   CharacterLifeState
	phase6DeadSince       time.Time
	lifecycleBlocked      bool
	postRevivePending     bool
	postReviveStableAt    time.Time
	postReviveStableKey   phase6PostReviveStableKey
	sessionRecoveryReason string
	deathShadowGeneration uint64
	// reviveSentAt/reviveAttempts giãn nhịp gói c2s_playerrevive cho chính
	// nhân vật này. Xem requestSelfRevive.
	reviveSentAt time.Time
	// reviveSnapshotAskedAt là lần gần nhất bot tự xin gói 78 cho CHÍNH nó
	// trong lúc còn mắc chốt "đang hồi sinh". Xem stepPhase6ReviveSelfSnapshot.
	reviveSnapshotAskedAt      time.Time
	reviveAttempts             int
	reviveShadowGeneration     uint64
	postReviveShadowGeneration uint64
	// Trạng thái tập kết PK của riêng phiên này. rallyGeneration nhận ra một
	// lượt tập kết mới (admin bấm lại), rallyArrivedAt chặn ghi log tới nơi
	// lặp lại, rallyNudgedAt giãn nhịp báo còn thiếu PT/bang.
	rallyGeneration         uint64
	rallyAcceptedGeneration uint64
	rallySkippedGeneration  uint64
	rallyArrivedAt          time.Time
	rallyNudgedAt           time.Time
	// rallyOrgWaitSince/rallyOrgTimedOut bao thời gian chờ ghép PT/bang, để
	// một bot không bao giờ được xếp vẫn ra được trận thay vì đứng trong thành.
	rallyOrgWaitSince time.Time
	rallyOrgTimedOut  bool
	// rallyTeleportFails đếm lỗi gửi liên tiếp, chặn vòng thử lại vô tận khi
	// server từ chối vĩnh viễn. rallyTeleportAttempts đếm lần gửi THÀNH CÔNG
	// mà nhân vật vẫn chưa đổi map — trường hợp GS từ chối lặng lẽ.
	rallyTeleportFails    int
	rallyTeleportAttempts int
	// rallyPKModeSentAt giãn nhịp gửi lệnh đổi chế độ PK trên chiến trường.
	rallyPKModeSentAt time.Time
	// rallyReviveSentAt giãn nhịp xin hồi sinh TẠI CHỖ sau khi chết trên chiến
	// trường. Chết thì hồi sinh rồi chạy bộ ra, không dịch chuyển — xem
	// adminqueue.OpRallyRevive.
	rallyReviveSentAt time.Time
	rallyRecovering   bool
	rallyRegrouped    bool
	rallyRecoverySpot mapdata.Point
	rallyRecoverySet  bool

	// pkRegroupPending is latched when a role dies/revives during a PK
	// occurrence. It is cleared only after the authoritative leader/team anchor
	// is reached; a transient map or NPC snapshot gap must not drop the request.
	pkRegroupPending bool
	// [FIX_REGROUP_SNAPSHOT_GIVEUP 2026-09-08] Mốc bắt đầu chờ ảnh chụp đội
	// trưởng khi hai bên CÙNG bản đồ mà không nhìn thấy nhau.
	pkRegroupBlindSince time.Time
	// [FIX_LEADER_WAITS_FOR_TEAM 2026-09-08] Mốc đội trưởng bắt đầu dừng chờ
	// đồng đội tụt lại, dùng cho trần chờ. Xem party_follow_wait.go.
	partyLeaderWaitSince time.Time
	phase6Survival       phase6SurvivalRuntime

	// loginStateAudited/loginStateAuditDueAt bao bước soát trạng thái một lần mỗi
	// lần đăng nhập. Xem login_state_audit.go.
	loginStateAudited    bool
	loginStateAuditDueAt time.Time

	phase6PartyMember             gscombat.PartyMemberRef
	phase6PartyTeamNumber         uint16
	phase6PartyStateKey           phase6PartyStateKey
	phase6PartyStateRevision      uint64
	phase6PartyObservedAt         time.Time
	phase6TargetCombatGeneration  uint64
	phase6TargetPlanWorldRevision uint64
	phase6CastFSM                 *gscombat.CastFSM
	phase6CastNextAt              time.Time
	// pkTrace là vết PK của MỤC TIÊU đang giao chiến — xem pk_target_trace.go.
	// Nil khi không đánh ai; một con trỏ cho mỗi bot, không phải map theo npc.
	pkTrace *pkTargetTrace
	// [FIX_COMBAT_FIGHT_STATE 2026-09-05] Ngân sách xin bật cờ rút vũ khí để ra
	// đòn: lần gửi gần nhất, số lần đã gửi trong lượt sống này, và lượt sống mà
	// bộ đếm đang thuộc về. Xem ensureCombatFightState.
	combatFightStateAt         time.Time
	combatFightStateAttempts   int
	combatFightStateGeneration uint64
	// [FIX_MOUNT_THRASH 2026-09-08] Mốc tiết chế dòng COMBAT_DISMOUNT_FOR_CAST.
	phase6DismountLogAt       time.Time
	phase6CastGeneration      uint64
	phase6CastDrivers         []phase6CastDriver
	phase6BuffFSM             *gscombat.CastFSM
	phase6BuffReadyAt         map[int32]time.Time
	phase6BuffPendingSkillID  int32
	phase6BuffPendingCooldown time.Duration
	phase6BuffNextAt          time.Time
	phase6BuffHoldLogAt       time.Time
	phase6Banned              map[uint32]time.Time
	// [FIX_CAST_SILENT_DROP 2026-09-05] Đếm số lượt LIÊN TIẾP mà server nuốt
	// gói ra chiêu trong im lặng, theo TỪNG mục tiêu. Xem
	// phase6NoteCastTimeout.
	phase6CastTimeouts            map[uint32]int
	phase6LeaderHitNpcID          uint32
	phase6LeaderHitAt             time.Time
	phase6RotationReadyAt         map[int32]time.Time
	phase6RotationLastCastLevel   map[int32]int32
	phase6RotationLastCastMounted map[int32]bool
	// rescue giữ chát cứu hộ: bên phát (chốt một tin mỗi map) và bên nhận.
	rescue rescueState
	// revivePillMapID / pkDisbandMapID là hai chốt "một lần mỗi map", cùng họ
	// với rescue.sentMapID. Về thôn là đổi map nên cả ba tự mở cho vụ PK sau.
	revivePillMapID int32
	pkDisbandMapID  int32
	// handover là lượt nhường tổ đội cho người chơi thật đang chạy.
	handover partyHandover
	// phase6InRangeNpcID / phase6InRangeAt là mốc "mục tiêu vào tầm" — nửa đầu
	// của phép đo độ trễ ra chiêu. Nửa sau là COMBAT_CAST_SENT.
	//
	// Vì sao phải đo: tiêu chí nghiệm thu Task 1 là p90 từ lúc mục tiêu vào tầm
	// đến lúc gói chiêu đi < 1 giây, mà hiện KHÔNG có mốc nào cho vế đầu. Cảm
	// nhận "chậm 10-15 giây" không kiểm chứng được, và sau khi tách lõi chiến
	// đấu ra khỏi TaskScheduler thì cũng không có gì để so trước/sau.
	//
	// Mốc gắn với ĐÚNG MỘT npc id: đổi mục tiêu là đổi mốc. Rời tầm thì xoá,
	// nên một mục tiêu chạy ra chạy vào sinh nhiều mốc — đúng ý, vì mỗi lần vào
	// tầm là một cơ hội ra đòn riêng.
	phase6InRangeNpcID         uint32
	phase6InRangeAt            time.Time
	phase6RotationRulesData    *gsfightplan.Data
	phase6RotationRulesFaction uint8
	phase6RotationRulesRoute   uint8
	phase6RotationRulesLevel   uint8
	phase6RotationRulesCached  []gsfightplan.RotationRule
	// [FIX_ROTATION_TIER_TRANSIENT 2026-09-07] Số luật CHÍNH ở đầu
	// phase6RotationRulesCached. Phần đuôi là lưới đỡ đời trước (chiêu đã quá
	// trần cấp) và chỉ được dùng khi chiêu đời mới CHƯA HỌC — xem vòng duyệt
	// trong phase6CombatCastPlanUncached.
	phase6RotationRulesPrimary int
	phase6RotationHoldNpcID    uint32
	phase6RotationHoldSince    time.Time
	phase6CombatPlanCache      phase6CombatPlanCache
	phase6LeashBreakLogTarget  uint32
	phase6LeashBreakLogAt      time.Time
	auraDamageQuota            *AuraDamageQuota
	phase6AuraDamageClaimed    bool
	engagedQuota               *EngagedQuota
	phase6EngagedClaimed       bool
	phase6EngagedQueuedAt      time.Time
	phase6EngagedLogAt         time.Time
	phase6AuraSwitchAt         time.Time
	phase6AuraRevision         uint64
	phase6AuraUrgentRevision   uint64
	// phase6AuraConfirmedPeriod là khoá chu kỳ của lần aura được máy chủ xác
	// nhận gần nhất. Khác chu kỳ hiện tại nghĩa là aura KHÔNG còn chắc chắn
	// đang bật — xem notePhase6AuraNeedsRefresh.
	phase6AuraConfirmedPeriod string
	phase6AuraMissingSince    time.Time
	// Đo nhịp NHẤP NHÁY của trạng thái aura ngay trong lúc PK — xem
	// observePhase6AuraState. Server re-cast aura mỗi GAME_NORMALAURA_UPDATE_TIME
	// (2,0 giây) trong khi trạng thái chỉ sống 2,5 giây, nên chỉ có 0,5 giây dự
	// phòng: lỡ một nhịp là aura tắt thấy được bằng mắt rồi bật lại.
	phase6AuraStateSkillID   int32
	phase6AuraStateSeenAt    time.Time
	phase6AuraStatePresent   bool
	phase6AuraStateGoneAt    time.Time
	phase6AuraStateWindowAt  time.Time
	phase6AuraRefreshCount   int
	phase6AuraRefreshMaxGap  time.Duration
	phase6AuraStateLapses    int
	phase6AuraStateLapseTime time.Duration
	phase6AuraStateLapseMax  time.Duration
	// Nhấp nháy của HIỆU ỨNG nhìn thấy, đọc từ gói broadcast s2c_syncnpcstate —
	// xem phase6_aura_visual.go. Khác hẳn ba nhóm trên: chúng đo trạng thái của
	// riêng bot qua gói 135, còn nhóm này đo đúng thứ người đứng cạnh nhìn thấy
	// trên cả tổ đội.
	phase6AuraVisualWatch    map[uint32]bool
	phase6AuraVisualState    map[uint32]*auraVisualEntry
	phase6AuraVisualFlickers int
	phase6AuraVisualMaxGap   time.Duration
	phase6AuraVisualWorstID  uint16
	phase6AuraVisualWorstNpc uint32
	// Đáy của khoảng follower nhường quyền quét cho đội trưởng, xem
	// phase6PartyTargetGapGiveUp.
	phase6PartyTargetGapSince  time.Time
	phase6PartyTargetGapLogged bool
	// Nhịp ghi chẩn đoán "thấy địch mà chưa đánh", xem phase6PKIdleLogInterval.
	phase6PKIdleLogAt          time.Time
	phase6PKNoTargetLogAt      time.Time
	phase6AuraPendingRequestID string
	phase6AuraPendingSkillID   int32
	phase6AuraPendingPeriod    string
	phase6AuraPendingDeadline  time.Time
	// phase6AuraPendingLifecycle là lifecycle generation của nhân vật TẠI LÚC gửi
	// request aura. Hồi sinh/đổi GameServer làm generation thay đổi và trạng thái
	// aura phía server không còn chắc chắn; giữ mối liên hệ này cho phép nhận ra
	// request cũ đã lạc ngữ cảnh và gửi lại NGAY thay vì chờ hết trần chờ biên
	// nhận — aura phải bật lại gần như tức thì sau hồi sinh.
	phase6AuraPendingLifecycle uint64
	phase6ThrottleSequence     uint64
	phase8CheckpointPending    Phase8Checkpoint
	phase8CheckpointPendingSet bool
	phase8CheckpointRestored   bool
}

const (
	protocolRequestNpc     uint8 = 73
	protocolNpcRequestFail uint8 = 138
	protocolPlayerLoginEnd uint8 = 165
	// npcRequestRetry/maxNpcRequestAttempts: nhịp hỏi lại định danh npc (gói
	// 73/78). Bản cũ 5s × 2 lần = kẻ tấn công có thể ẩn danh tới 10 giây, trong
	// khi tự vệ và chọn mục tiêu đều phải chờ định danh đó. 1.2s × 3 lần rút
	// quãng chết về tối đa ~3.6s. TRẦN GÓI tăng tối đa +1 gói 73 cho mỗi npc
	// chưa định danh (gói 73 đi qua GovernorSnapshot nên vẫn bị tiết chế, và
	// 73 kéo theo fan-out gói 78 của server) — đổi này phải đo trước/sau bằng
	// pprof BOT_PPROF_ADDR, xem F5 của bản thẩm định 03/09.
	npcRequestRetry              = 1200 * time.Millisecond
	npcSnapshotBudgetMaxBackoff  = 15 * time.Second
	maxNpcRequestAttempts        = 3
	maxTrackedNpcRequests        = 64
	moveSnapshotStaleAfter       = 3 * time.Second
	moveSnapshotRequestInterval  = 5 * time.Second
	teamSnapshotRetry            = 5 * time.Second
	teamSnapshotMaxAttempts      = 3
	teamSnapshotForcedMinBackoff = 10 * time.Second
	teamSnapshotForcedMaxBackoff = 30 * time.Second
	// teamSnapshotForcedGiveUp là số lần XIN LẠI LIÊN TIẾP không nhận được gói
	// đội nào trước khi ngừng ép, và teamSnapshotForcedCooloff là thời gian nghỉ
	// sau đó.
	//
	// Vòng này trước đây KHÔNG CÓ ĐÁY và nó tự nuôi chính nó:
	// Follower.Observe thấy đội trưởng khuất tầm nhìn (khác map) -> đặt
	// teamRefreshRequested -> requestTeamSnapshot gửi ApplyInfo -> task
	// REFRESH_TEAM_SNAPSHOT vào WAITING_SNAPSHOT -> server không trả lời ->
	// watchdog bắn ở giây 30 -> FAILED_RETRYABLE -> COOLDOWN -> READY -> gửi
	// lại. Không nhánh nào trong chuỗi đó dừng được, vì assumeNoTeamSnapshot chỉ
	// mở khi teamID == 0 mà nhân vật thì ĐANG ở trong đội.
	//
	// Đo trên phase17 (19/08/2026, 23 phút): 140/215 lần TASK_WATCHDOG_TIMEOUT
	// của toàn hạm đội là REFRESH_TEAM_SNAPSHOT — nhiều hơn mọi task khác cộng
	// lại. Riêng char_id=d828a87e472d 15 lần, 33d227575a13 14 lần.
	//
	// Ngừng ép KHÔNG làm mất dữ liệu: ảnh chụp đội cũ vẫn còn và vẫn dùng được;
	// mọi gói đội do server tự đẩy (SyncSelfInfo, SyncAddMember, SyncLeave) đều
	// đặt lại bộ đếm ngay, nên đội thay đổi thật là hết nghỉ.
	teamSnapshotForcedGiveUp      = 5
	teamSnapshotForcedCooloff     = 5 * time.Minute
	clockResponseTimeout          = 10 * time.Second
	loginCriticalSnapshotDeadline = 60 * time.Second
	// loginSelfRepairInterval là giãn cách giữa hai lần XIN LẠI ảnh chụp NPC của
	// chính mình khi gói tự đồng bộ lúc đăng nhập bị mất.
	loginSelfRepairInterval = 5 * time.Second
	// loginSelfRepairAttempts là số lần xin lại trước khi chấp nhận dựng lại
	// phiên. Bốn lần cách nhau 5 giây phủ 20 giây, dài hơn hẳn một vòng
	// yêu cầu/đáp của GameServer ở tải cao nhất đo được.
	loginSelfRepairAttempts = 4
	maxNpcRequestsInFlight  = 4
	// Queue heartbeats are process-wide files. Refreshing once per brain tick
	// makes 300 sessions contend on the same mutex without improving liveness;
	// keep a 2s cadence, well below the 10s stale-entry cutoff.
	onlineMarkInterval = 2 * time.Second
)

type npcSnapshotRequest struct {
	requestedAt time.Time
	attempts    uint8
}

// New tạo bộ hành vi cho một phiên bot đã vào game.
//
// router và granter đều có thể để nil: khi đó bot vẫn đăng nhập, giữ phiên và
// nhận tổ đội bình thường, chỉ mất phần tương ứng.
//
// roleCreated cho biết phiên NÀY vừa tạo nhân vật xong. Phần khởi tạo nhân vật
// chạy khi nhân vật CHƯA CÓ MÔN PHÁI, đọc từ gói server chứ không từ cờ này;
// roleCreated chỉ cho phép chạy tiếp trên nhân vật đã có phái, tức khi chuỗi
// khởi tạo đứt giữa chừng ngay trong phiên vừa rồi.
func New(config Config, log *botlog.Logger, send Sender, router Router, granter ItemGranter,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {
	return newBot(config, log, send, router, granter, nil, nil, nil, role, seed, roleCreated, organization)
}

// NewWithOperations keeps New backward compatible while allowing the runtime
// to attach the independent bot-only server bridge.
func NewWithOperations(config Config, log *botlog.Logger, send Sender, router Router,
	granter ItemGranter, operations AdminOperations, limiter *OperationLimiter, craftCatalog *CraftCatalog,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {
	return newBot(config, log, send, router, granter, operations, limiter, craftCatalog,
		role, seed, roleCreated, organization)
}

func newBot(config Config, log *botlog.Logger, send Sender, router Router, granter ItemGranter,
	operations AdminOperations, limiter *OperationLimiter, craftCatalog *CraftCatalog,
	role string, seed int64, roleCreated bool, organization OrganizationHooks) *Bot {
	// Aura is a mandatory post-allocation invariant, not a rollout capability.
	// Keep the legacy config field enabled for diagnostics and old profiles, but
	// never let a stale/partial profile unregister permanent aura maintenance.
	config.ProgressionAuraEnabled = true

	if limiter == nil {
		// A missing shared limiter is a wiring error, not permission to bypass the
		// fleet item-action policy.
		limiter = NewOperationLimiter(false, 0, 0)
	}
	limiter = limiter.For(role)
	random := rand.New(rand.NewSource(seed))
	governors := GetProcessGovernors(config)
	governedSend := send
	if send != nil {
		governedSend = &governedSender{inner: send, governors: governors}
	}
	world := gsworld.NewWorld()
	character := gschar.NewTracker()
	skills := gsskill.NewTracker()
	inventory := gsitem.NewInventory()
	team := NewTeamState(config, log, governedSend, random)
	team.SetSelfName(role)
	mover := NewMover(config, log, governedSend, world, router, random)
	traveler := NewTraveler(config, log, governedSend, world, inventory, mover, granter, role)
	arbiter := &ItemOperationArbiter{log: log}
	bot := &Bot{
		config:     config,
		log:        log,
		send:       governedSend,
		role:       role,
		granter:    granter,
		operations: operations,
		limiter:    limiter,
		world:      world,
		character:  character,
		combat:     gscombat.NewTracker(),
		skills:     skills,
		tasks:      gstask.NewTracker(),
		repute:     gsrepute.NewTracker(),
		inventory:  inventory,
		team:       team,
		mover:      mover,
		follower:   NewFollower(config, log, governedSend, world, team, inventory, mover, granter, role, random),
		spreader:   NewSpreader(config, log, world, mover, random),
		chat:       nil,
		onboarder: NewOnboarderWithGranter(config, log, governedSend, character, skills,
			inventory, team, roleCreated, granter, role),
		equipper:        NewControlledEquipper(config, log, governedSend, character, inventory, arbiter, limiter),
		traveler:        traveler,
		arbiter:         arbiter,
		items:           newItemWorkflowScheduler(config.ItemWorkflowInterval, config.LoginSnapshotSettle),
		scheduler:       NewTaskScheduler(role, log),
		snapshots:       NewServerSnapshotBuilder(),
		generation:      organization.Generation,
		random:          random,
		npcRequests:     make(map[uint32]npcSnapshotRequest),
		phase6CastFSM:   gscombat.NewCastFSM(config.CombatCastQuarantine),
		phase6BuffFSM:   gscombat.NewCastFSM(config.CombatCastQuarantine),
		auraDamageQuota: GetProcessAuraDamageQuota(config.AuraDamageQuota),
		engagedQuota:    GetProcessEngagedQuota(config.MaxConcurrentEngaged),
		contextGate:     NewRuntimeContextGate(log),
	}
	if config.AuthoritativeClockEnabled() {
		location, err := time.LoadLocation(config.AuthoritativeClockTimezone())
		if err == nil {
			bot.serverClockLocation = location
			bot.serverClockHub = processPhase7ClockHub(config.AuthoritativeClockScope(),
				config.AuthoritativeClockStaleAfter())
			bot.serverClock = bot.serverClockHub.clock
		}
	}
	if config.Phase7Enabled {
		bot.activityDirector = gsactivity.NewDirector()
	}
	if config.ChatEnabled {
		bot.chat = NewChatController(log, governedSend, role, seed)
	}
	bot.selfDefense = newSelfDefenseController(bot)
	bot.tongKim = NewTongKimController(bot, governedSend)
	bot.baiHuTang = NewBaiHuTangController(bot, governedSend)
	// [FIX_BHD_TRANSPORT_TRAP 2026-09-07] Nối câu hỏi "lượt Bạch Hổ Đường có
	// đang chạy không" vào Traveler. Cấm phương tiện trong Bạch Hổ Đường chỉ
	// đúng khi lượt còn chạy; hết lượt mà vẫn cấm là giam nhân vật lại trong
	// đại điện — xem Traveler.TickTo.
	traveler.SetBaiHuTangRunActive(bot.baiHuTang.ownsActiveOccurrence)
	bot.worldBoss = NewWorldBossController(bot)
	bot.scheduler.SetFatalHandler(bot.requestTaskFatalRecovery)
	bot.scheduler.SetAdmissionGate(bot.profileTaskAdmission)
	bot.addPhase6CastDriver(newRotationCastDriver(bot))
	bot.addPhase6CastDriver(newPhase6CanaryDriver(bot, config.CombatCanaryPartyMax))
	bot.onboarder.SetCraftCatalog(craftCatalog)
	bot.equipper.SetCraftCatalog(craftCatalog)
	shopTrigger := NewNPCShopTrigger(log, world, mover, config.MaterialVendorSpots)
	bot.crafter = NewCraftController(log, governedSend, character, inventory, operations, role,
		craftCatalog, arbiter, limiter, shopTrigger, world, mover, config.MoneyBankSpots)
	bot.trader = NewShellTradeController(log, governedSend, world, team, inventory, arbiter, limiter,
		organization.Generation)
	bot.daily = NewDailyResourceController(config, log, operations, limiter, team, role, character)
	bot.repairer = NewRepairController(log, governedSend, inventory, operations, role, arbiter, limiter)
	bot.forge = NewForgeController(ForgeControllerConfig{
		Role: role, Generation: organization.Generation,
		ActionTimeout: config.AdminRequestWait, RetryDelay: config.AdminRequestCooldown,
	}, log, governedSend, character, inventory, operations, arbiter, limiter, world, mover,
		config.ForgeMasterSpots)
	bot.forge.SetCraftCatalog(craftCatalog)
	bot.mantle = NewMantleController(bot, log, governedSend, granter, inventory, arbiter, limiter,
		world, mover, config.MoneyBankSpots, role, organization.Generation)
	// Controllers exist even while admission flags are off so an in-flight
	// checkpoint can still reconcile after a restart without reopening mutation.
	bot.prestige = NewPrestigeController(PrestigeControllerConfig{
		Role: role, ShadowEnabled: config.Phase8ShadowEnabled,
		DirectEnabled:           config.Phase8PrestigeDirectEnabled,
		SharedPeriodLedgerReady: config.Phase8PrestigeLedgerReady,
		ConvertTimeout:          config.AdminRequestWait,
		ReconnectAfter:          config.AdminRequestWait + time.Minute,
	}, log, governedSend, operations, limiter, inventory, bot.repute, bot.serverClock,
		bot.contextGate, arbiter)
	bot.activityBuyback = NewActivityBuybackController(ActivityBuybackControllerConfig{
		Role: role, ShadowEnabled: config.Phase8ShadowEnabled,
		DirectEnabled:           config.Phase8BuybackDirectEnabled,
		AuthoritativeHooksReady: config.Phase8BuybackHooksReady,
		SharedPeriodLedgerReady: config.Phase8BuybackLedgerReady,
		SubmitTimeout:           config.AdminRequestWait,
		ReconnectAfter:          config.AdminRequestWait + time.Minute,
	}, log, operations, limiter, bot.serverClock, bot.contextGate, arbiter)
	bot.youlong = NewYoulongController(YoulongControllerConfig{
		Role: role, Enabled: config.Phase8YoulongEnabled,
	}, log, bot, governedSend, limiter, random)
	// Hai việc hằng ngày: xin Ngọc Trúc Mai Hoa Tháng để dùng, và xin lệnh bài
	// chúc phúc rồi quay hết lượt. Xem daily_boon.go.
	bot.dailyJadeFlower = NewDailyBoonController(bot, log, governedSend, granter, limiter,
		TaskIDDailyJadeFlower, jadeFlowerTemplate, false)
	bot.dailyBlessing = NewDailyBoonController(bot, log, governedSend, granter, limiter,
		TaskIDDailyBlessing, blessingTokenTemplate, true)
	bot.goldenBags = NewGoldenBagController(bot, log, governedSend, limiter)
	bot.organizer = NewOrganizer(config, log, governedSend, world, character, team, mover, traveler,
		organization.Coordinator, organization.Cash, role, organization.Generation)
	bot.training = NewTrainingController(bot)
	bot.addScriptCallbackSubscriber(bot.organizer)
	bot.addScriptCallbackSubscriber(bot.youlong)
	bot.addScriptCallbackSubscriber(bot.tongKim)
	bot.addScriptCallbackSubscriber(bot.baiHuTang)
	bot.addScriptCallbackSubscriber(bot.worldBoss)
	bot.registerTaskAdapters()
	// SkillPlanner dựng sau cùng: nó cần Bot làm nguồn "đã yên cast chưa"
	// (SkillCombatQuiesce) và arbiter để giữ khoá túi đồ khi chạy mật tịch /
	// trận pháp (spec 09 §7).
	bot.planner = NewSkillPlanner(config, log, governedSend, bot, character, bot.tasks, bot.skills,
		inventory, operations, granter, limiter, role)
	bot.planner.SetItemArbiter(arbiter)
	// Team replies share the outbound action lane: onboarding and a committed
	// item transaction must finish before normal PT mutations can be sent.
	team.SetWorkflowGate(func() bool {
		// Đội hình nghi thức đã bị đóng băng thì xếp TRÊN làn vật phẩm.
		//
		// Coordinator chỉ đóng băng một vai vào PT lập tộc/lập bang khi đã chọn
		// xong đội hình, và profileTaskAdmission đã chặn mọi việc vật phẩm MỚI
		// trong suốt nghi thức. Thứ duy nhất còn lại là giao dịch đang bay, mà
		// chờ nó rút cạn thì quá muộn: hạn dựng PT chỉ 120 giây.
		//
		// Đo trên log 18/08/2026: 179/181 lời mời vào PT nghi thức bị xếp hàng
		// với reason=item_workflow và KHÔNG BAO GIỜ được gửi lại — chỉ 2 dòng
		// TEAM_REPLY_SENT trên toàn bộ 383MB log. Hệ quả dây chuyền: PT lập bang
		// luôn chọn đủ 3 tộc trưởng (13/13 lần, size=3) rồi chết vì
		// assemble_timeout_teardown (12/13), nên KHÔNG MỘT BANG NÀO được lập;
		// đồng thời bước promote quay busy-loop 2,6-5,5 giây (ORG_PLAN_DISCARDED
		// 24/24 đều là GUILD_JOIN_CREATE_TEAM state=promote).
		//
		// Gói trả lời là một gói nhỏ trên làn hành động, còn chế đồ và cường hoá
		// là thao tác cục bộ trên túi đồ của chính nhân vật: vào PT không đụng
		// tới giao dịch nào đang chạy.
		//
		// Nhánh này còn phải đứng TRƯỚC cả Onboarder.BlocksProgression, không chỉ
		// trước làn vật phẩm. Đo trên log 18/08/2026: tộc trưởng LiuKang đổi
		// GameServer lúc 14:42:08 (SOAK_SESSION_END reason=gs_exchange), phiên mới
		// bắt đầu onboarding lại từ đầu, và đúng 5 giây sau bang chủ QuáchTĩnh mời
		// nó vào PT lập bang. BlocksProgression còn bật nên cổng đóng, và 524/539
		// lời mời trong toàn bộ log đi thẳng vào TEAM_INVITE_QUEUED
		// reason=item_workflow — chỉ 17 dòng TEAM_REPLY_SENT.
		if bot.organizer != nil && bot.organizer.RitualActive() {
			return true
		}
		if bot.onboardingProgressionBlocked() {
			return false
		}
		return !bot.itemWorkflowInFlight()
	})
	// [FLOW_LOG 2026-09-05] Mọi chuyển pha bám leader của Follower chuyển tiếp
	// thành log flow mang bối cảnh PT (party/leader/role/activity).
	bot.follower.SetFlowEvent(bot.flowFollowPhaseEvent)
	return bot
}

// profileTaskAdmission keeps organization, activity, and ordinary idle work
// behind the authoritative minimum equipment profile. The repair phase may run
// only the bounded tasks that can fill, equip, and enhance that profile.
func (b *Bot) profileTaskAdmission(id TaskID, group TaskGroup) (string, bool) {
	// Aura is a permanent post-allocation state. Once the skill exists, profile
	// repair and onboarding status must not stop it from being restored.
	if id == TaskIDFutureAuraSelect {
		return "", false
	}
	// Admin world-boss smoke test is a movement-only diagnostic. It must be able
	// to move even a role whose combat profile is still incomplete.
	if group == TaskGroupFutureBoss {
		if _, _, active := worldBossTestSpawn(time.Now()); active {
			return "", false
		}
	}
	if reason, blocked := b.progressionWaveTaskBlock(id, group); blocked {
		return reason, true
	}
	if b != nil && b.organizer != nil && b.organizer.RitualActive() &&
		group != TaskGroupSnapshot && group != TaskGroupClan && group != TaskGroupGuild {
		return "organization_ritual_active", true
	}
	if b == nil || !b.onboardingProgressionBlocked() {
		return "", false
	}
	if group == TaskGroupSnapshot || id == TaskIDSelfDefense || id == TaskIDReturnHome {
		return "", false
	}
	if !b.onboarder.ProfileRepairPending() {
		if group == TaskGroupOnboarding {
			return "", false
		}
		return "onboarding_progression_blocked:" + b.onboarder.Phase(), true
	}
	if id == TaskIDAutoEquip {
		return "", false
	}
	// Lập tộc và lập bang xếp TRÊN giai đoạn sửa hồ sơ trang bị.
	//
	// Nhánh phía trên đã bảo đảm điều mà server thật sự đòi: nhân vật đã vào môn
	// phái và đã mặc bộ đồ tối thiểu (BlocksProgression còn bật thì mọi thứ ngoài
	// onboarding đều bị chặn). Giai đoạn còn lại ở đây là NÂNG CẤP đồ, và nó
	// không có điểm dừng tự nhiên: còn công thức để chế thì ProfileRepairPending
	// còn bật, nên CLAN_*/GUILD_* không bao giờ được nạp.
	//
	// Đo trên log 18/08/2026: 5 tộc trưởng — HànGiang (Gilgamesh), BắcĐẩu
	// (Naraku), HỏaVũ, ThủyKính, VôThường — nằm ở org_state=travel
	// travel_phase=idle steps_total=0 suốt 24 phút, task duy nhất từng chạy là
	// REFRESH_SERVER_TIME. Năm tộc đó không bao giờ được lập, và vì bang cần ba
	// tộc trưởng nên nó kéo theo cả sáu bang.
	if group == TaskGroupClan || group == TaskGroupGuild {
		return "", false
	}
	switch id {
	case TaskIDRepairEquipment,
		TaskIDClaimDailyEnergy,
		TaskIDClaimCraftMaterials,
		TaskIDClaimCraftRecipe,
		TaskIDCraftCurrentEquipment,
		TaskIDEquipNewEquipment,
		TaskIDTransferEnhancement,
		TaskIDEnhanceEquipment,
		TaskIDConvertCrystals,
		TaskIDBuyMantle:
		return "", false
	default:
		return "minimum_combat_profile_pending", true
	}
}

// OrganizationHooks là các thứ phần tổ chức cần từ bên ngoài phiên.
//
// Gom thành một struct thay vì thêm ba tham số nữa vào New: New đã có tám tham
// số, và ba trong số đó luôn đi cùng nhau.
type OrganizationHooks struct {
	// Coordinator là bộ điều phối dùng chung cho cả tiến trình. nil để tắt.
	Coordinator *organization.Coordinator
	// Cash là kênh xin cấp bạc. nil thì bot chỉ lập được tộc/bang khi đã sẵn tiền.
	Cash CashGranter
	// Generation tăng mỗi lần phiên kết nối lại, để coordinator bỏ được ảnh chụp
	// của phiên đã chết.
	Generation uint64
}

// Handle nạp một packet đã tách khung và phân phối cho các thành phần con.
//
// gschar chạy TRƯỚC và không kết thúc việc phân phối: nó dùng chung protocol 68
// và 78 với gsworld, nên dừng ở thành phần đầu tiên nhận packet sẽ làm hỏng
// theo dõi vị trí.
func (b *Bot) Handle(packet gsprotocol.Packet, now time.Time) {
	if packet.Protocol == gsclock.ProtocolResponse && b.serverClock != nil {
		snapshot, raw, accepted, err := b.serverClock.ObserveResponse(packet.Payload, now,
			b.serverClockLocation, b.config.AuthoritativeClockDiscontinuityLimit())
		if err != nil {
			if b.lastClockErrorAt.IsZero() || now.Sub(b.lastClockErrorAt) >= time.Minute {
				b.log.Error("GS_CLOCK_PACKET_REJECTED", "bytes", len(packet.Payload), "error", err)
				b.lastClockErrorAt = now
			}
		} else if accepted {
			b.serverClockHub.complete(snapshot.Revision)
			event := "GS_CLOCK_SYNC"
			if snapshot.Unstable {
				event = "GS_CLOCK_DISCONTINUITY"
			}
			b.log.Event(event, "server_time", snapshot.ServerTime.Format(time.RFC3339),
				"revision", snapshot.Revision, "correction_ms", snapshot.Correction.Milliseconds(),
				"discontinuity_revision", snapshot.DiscontinuityRevision,
				"raw_year", raw.YearSince1900, "raw_month", raw.MonthZeroBased)
		}
		return
	}
	if packet.Protocol == gsprotocol.S2CChat {
		message, parseErr := gschat.Parse(packet)
		if parseErr == nil {
			if b.worldBoss != nil {
				b.worldBoss.HandleChat(message, now)
			}
			// Lời gọi cứu và lời xin vào tộc đọc TRƯỚC ChatController: chúng là
			// LỆNH, không phải câu hội thoại, và không được rơi vào hàng đợi trả
			// lời tự động.
			rescue := b.noteRescueChat(message, now)
			kin := b.notePlayerKinRequest(message, now)
			party := b.notePartyHandoverRequest(message, now)
			// MỘT CÂU CHÁT MẬT KHÔNG KHỚP LỆNH NÀO PHẢI ĐỂ LẠI DẤU VẾT.
			//
			// Ba nhánh trên trả false rồi thoát mà không ghi gì, nên khi người
			// vận hành gõ sai từ khoá thì log sạch trơn — không phân biệt được
			// "gói không tới" với "gói tới nhưng không khớp". Lượt 02/09/2026 có
			// 0 dòng CHAT_* trên cả 300 nhân vật, và chính khoảng trắng đó làm
			// không kết luận nổi điều gì.
			//
			// Chỉ ghi cho chát MẬT: gói đó đã tới đúng một người nên mỗi câu ra
			// đúng một dòng. Kênh chung thì không, vì một câu tới cả bang.
			if message.Command == gschat.CommandPrivate && !rescue && !kin && !party {
				b.log.Event("CHAT_COMMAND_NO_MATCH", "sender", message.Sender,
					"source_player_id", message.SourcePlayerID,
					"words", chatCommandWordCount(message.Text),
					"accepted", "tộc|toc|pt", "outbound", false)
			}
		}
	}
	if packet.Protocol == gsprotocol.S2CChat && b.chat != nil {
		// Most chat intents only need the stable role name. Self-state replies
		// take a fresh gameplay snapshot when the queued reply is actually due.
		chatState := gschat.Snapshot{Role: b.role}
		if b.chat.Handle(packet, now, chatState) {
			return
		}
	}
	if packet.Protocol == gsscript.ProtocolS2C {
		event, err := gsscript.ParseCallback(packet.Payload)
		if err != nil {
			if b.lastScriptParseLog.IsZero() || now.Sub(b.lastScriptParseLog) >= time.Minute {
				b.lastScriptParseLog = now
				b.log.Error("SCRIPTCALL_PACKET_REJECTED", "bytes", len(packet.Payload),
					"error", err, "hex", hexPreview(packet.Payload, 128))
			}
			return
		}
		for _, subscriber := range b.scriptCallbacks {
			if subscriber != nil {
				subscriber.HandleScriptCallback(event, now)
			}
		}
		return
	}
	if b.repute != nil {
		_, handled, err := b.repute.Apply(packet)
		if handled {
			if err != nil && (b.lastReputeParseLog.IsZero() || now.Sub(b.lastReputeParseLog) >= time.Minute) {
				b.lastReputeParseLog = now
				b.log.Error("REPUTE_PACKET_REJECTED", "bytes", len(packet.Payload), "error", err)
			}
			return
		}
	}
	if packet.Protocol == protocolPlayerLoginEnd {
		if !b.loginReady {
			b.loginReady = true
			b.loginReadyAt = now
			b.snapshotQuietAt = now
			ProcessMantleFleet().Register(b.role, b.generation)
			b.startProgressionWave(now)
			if b.organizer != nil {
				b.organizer.MarkLoginReady(now)
			}
		}
	} else if isTaskSnapshotProtocol(packet.Protocol) {
		b.markSnapshotActivity(now)
	}
	characterBefore := b.character.State()
	b.character.Apply(packet)
	_ = characterTaskKnowledgeAdvanced(characterBefore, b.character.State())
	if b.mover != nil {
		selfNPCID := b.character.State().NpcID
		b.mover.ObservePlayerMountSync(packet.Protocol, packet.Payload, selfNPCID)
		b.mover.ObserveMoveSync(packet.Protocol, packet.Payload, selfNPCID, now)
	}
	b.handleNpcDiscovery(packet, now)

	worldHandled := b.world.ApplyAt(packet, now)
	b.observePhase6Packet(packet, now)
	if b.handlePhase6SurvivalPacket(packet, now) {
		return
	}
	b.observePhase6Lifecycle(now)
	b.observePartyActivityLifecycle(now)
	if worldHandled {
		if self, known := b.world.Self(); known && self.PlayerID != 0 {
			b.team.SetSelfPlayerID(self.PlayerID)
		}
		if packet.Protocol == gsworld.ProtocolSyncWorld {
			b.onWorldSync(now)
		}
		return
	}
	if b.inventory.Apply(packet) {
		b.equipper.OnInventoryChanged(now)
		b.wakeItemEvidenceTasks()
		return
	}
	teamIDBefore := b.team.TeamID()
	teamSnapshotBefore := b.teamSnapshotSignature()
	memberMutationBefore := b.team.MemberMutationPending()
	if b.team.Handle(packet, now) {
		teamSnapshotChanged := teamSnapshotBefore != b.teamSnapshotSignature()
		if subMessage, ok := gsteam.SubMessage(packet.Payload); ok {
			switch subMessage {
			case gsteam.SyncSelfInfo, gsteam.SyncCreateOK:
				if teamSnapshotChanged {
					b.resetTeamSnapshotBackoff()
				}
				b.teamSnapshotRequestedAt = time.Time{}
				b.teamSnapshotAttempts = 0
				b.follower.clearTeamRefresh()
			case gsteam.SyncSelfAdd, gsteam.SyncAddMember, gsteam.SyncChangeLeader, gsteam.SyncMemberState:
				if subMessage == gsteam.SyncSelfAdd || teamSnapshotChanged {
					b.resetTeamSnapshotBackoff()
				}
				if subMessage == gsteam.SyncAddMember && memberMutationBefore &&
					!b.team.MemberMutationPending() {
					b.teamSnapshotRequestedAt = time.Time{}
					b.teamSnapshotAttempts = 0
				}
			case gsteam.SyncLeave:
				// A member leaving does not satisfy an unrelated forced refresh.
				// Reset the probe only when this packet actually ended our team.
				if teamIDBefore != 0 && !b.team.InTeam() {
					b.resetTeamSnapshotBackoff()
					b.teamSnapshotRequestedAt = time.Time{}
					b.teamSnapshotAttempts = 0
					b.follower.clearTeamRefresh()
				}
			}
		}
		return
	}
	organizationKnownBefore := b.organizer.MembershipKnown()
	if b.organizer.Handle(packet, now) {
		_ = organizationKnownBefore
		return
	}
	if b.mover.Handle(packet.Protocol, packet.Payload) {
		return
	}
	if b.onboarder.Handle(packet, now) {
		return
	}
	// Prestige owns its exact use-item receipt before generic repair/equip
	// consumers can classify protocol 140 as their own transaction.
	if b.prestige != nil && b.prestige.Handle(packet, now) {
		return
	}
	if b.dailyJadeFlower != nil && b.dailyJadeFlower.Handle(packet, now) {
		return
	}
	if b.dailyBlessing != nil && b.dailyBlessing.Handle(packet, now) {
		return
	}
	if b.goldenBags != nil && b.goldenBags.Handle(packet, now) {
		return
	}
	itemHandled := b.handleItemPacket(packet, now)
	// Hộp thoại phải đi qua onDialog để các workflow NPC đọc đúng nội dung menu.
	if packet.Protocol == gsitem.ProtocolUIScript {
		b.onDialog(packet.Payload, now)
		return
	}
	if itemHandled {
		return
	}
	if b.planner != nil && b.planner.Handle(packet, now) {
		b.equipper.OnInventoryChanged(now)
		return
	}
	// Onboarder được quyền nhận kết quả đổi chỗ vật phẩm TRƯỚC: lúc nó còn chạy
	// thì Equipper phải đứng ngoài, nếu không hai bên cùng nhận một kết quả và
	// cùng tưởng đó là của lệnh mình vừa gửi.
	if b.equipper.Handle(packet, now) {
		return
	}
	if packet.Protocol == gsitem.ProtocolUseResult {
		b.log.Debug("USE_ITEM_RESULT", "bytes", len(packet.Payload))
	}
}

func (b *Bot) wakeItemEvidenceTasks() {
	if b == nil || b.scheduler == nil {
		return
	}
	if b.dailyJadeFlower != nil && (b.dailyJadeFlower.phase == dailyBoonWaitGrant ||
		b.dailyJadeFlower.phase == dailyBoonWaitUse) {
		b.scheduler.WakeTaskFromEvidence(TaskIDDailyJadeFlower,
			"daily_boon_inventory_changed")
	}
	if b.dailyBlessing != nil && (b.dailyBlessing.phase == dailyBoonWaitGrant ||
		b.dailyBlessing.phase == dailyBoonWaitUse) {
		b.scheduler.WakeTaskFromEvidence(TaskIDDailyBlessing,
			"daily_boon_inventory_changed")
	}
	if b.goldenBags != nil && b.goldenBags.phase == goldenBagWaitSettle {
		b.scheduler.WakeTaskFromEvidence(TaskIDOpenGoldenFortuneBags,
			"golden_bag_inventory_changed")
	}
}

func (b *Bot) observePhase6Packet(packet gsprotocol.Packet, now time.Time) {
	if b == nil {
		return
	}
	sessionGeneration := b.sessionObserverGeneration()
	if b.combat != nil {
		b.combat.SetGeneration(b.combatObserverGeneration(sessionGeneration), now)
		if _, err := b.combat.ApplyAt(packet, now); err != nil &&
			(b.lastCombatParseLog.IsZero() || now.Sub(b.lastCombatParseLog) >= time.Minute) {
			b.lastCombatParseLog = now
			b.log.Error("COMBAT_PACKET_REJECTED", "protocol", packet.Protocol, "bytes", len(packet.Payload), "error", err)
		}
	}
	if b.selfDefense != nil {
		b.selfDefense.ObservePacket(packet, now)
	}
	b.observeAuraVisualPacket(packet, now)
	b.observePhase6LeaderHit(packet, now)
	if b.phase6CastFSM != nil {
		b.phase6CastFSM.ObservePacket(packet, now)
	}
	if b.phase6BuffFSM != nil {
		b.phase6BuffFSM.ObservePacket(packet, now)
	}
	if b.skills != nil {
		// Learned skills, points, and forbid flags survive map and life epochs.
		b.skills.SetGeneration(sessionGeneration, now)
		result, err := b.skills.ApplyAt(packet, now)
		if err != nil && (b.lastSkillParseLog.IsZero() || now.Sub(b.lastSkillParseLog) >= time.Minute) {
			b.lastSkillParseLog = now
			b.log.Error("SKILL_PACKET_REJECTED", "protocol", packet.Protocol, "bytes", len(packet.Payload), "error", err)
		}
		if result.UnknownSubprotocol != 0 &&
			(b.lastSkillUnknownLog.IsZero() || now.Sub(b.lastSkillUnknownLog) >= time.Minute) {
			b.lastSkillUnknownLog = now
			b.log.Event("SKILL_SUB_UNKNOWN", "protocol", packet.Protocol, "sub", result.UnknownSubprotocol, "bytes", len(packet.Payload))
		}
		if packet.Protocol == gschar.ProtocolCurPlayer || packet.Protocol == protocolPlayerLoginEnd {
			character := b.character.State()
			if character.HasSkillPoints &&
				b.skills.SeedRemainingPoints(int32(character.SkillPoints), now) {
				b.log.Event("SKILL_POINTS_SEED_RESULT", "status", "applied",
					"source", "curplayer", "points", character.SkillPoints,
					"generation", sessionGeneration, "outbound", false)
			}
		}
		if packet.Protocol == protocolPlayerLoginEnd {
			b.skills.CompleteInitialSync(now)
		}
	}
	if b.tasks != nil {
		// Task values (163/178) lái các cổng phân bổ: nhiệm vụ cấp 110 mở ô 11,
		// mốc nạp thẻ mở "Tu Luyện Nhanh Mật Tịch" (spec 03 §2.2, §5.6).
		b.tasks.Apply(packet)
	}
}

func (b *Bot) sessionObserverGeneration() uint64 {
	sessionGeneration := b.generation
	if sessionGeneration == 0 {
		sessionGeneration = 1
	}
	return sessionGeneration
}

func (b *Bot) combatObserverGeneration(sessionGeneration uint64) uint64 {
	worldGeneration := uint64(0)
	if b.world != nil {
		worldGeneration = b.world.CombatGeneration()
	}
	return sessionGeneration<<32 | uint64(uint32(worldGeneration))
}

func isTaskSnapshotProtocol(protocol uint8) bool {
	switch protocol {
	case gschar.ProtocolCurPlayer, gschar.ProtocolFactionData, gschar.ProtocolSyncNpc,
		gschar.ProtocolSyncMoney, gschar.ProtocolSyncGatherPoint, gschar.ProtocolSyncMakePoint,
		gschar.ProtocolSyncGatherPointEx, gschar.ProtocolSyncMakePointEx,
		gsitem.ProtocolSyncItem, gsitem.ProtocolRemoveItem, gsitem.ProtocolItemCountSync,
		gslifeskill.ProtocolExtend, gsteam.ProtocolS2C, gskin.ProtocolS2C, gstong.ProtocolS2C,
		gsfriend.ProtocolAddedS2C,
		gsfriend.ProtocolLoginNoNameS2C, gsfriend.ProtocolLoginNameS2C,
		gsfriend.ProtocolOneDataS2C, gsfriend.ProtocolOnlineS2C,
		gsfriend.ProtocolDeleteS2C, gsfriend.ProtocolOfflineS2C:
		return true
	default:
		return false
	}
}

func characterTaskKnowledgeAdvanced(before, after gschar.State) bool {
	return !before.HasCurPlayer && after.HasCurPlayer ||
		!before.HasLevel && after.HasLevel ||
		!before.HasCash && after.HasCash ||
		!before.HasGatherPoint && after.HasGatherPoint ||
		!before.HasMakePoint && after.HasMakePoint
}

func (b *Bot) handleItemPacket(packet gsprotocol.Packet, now time.Time) bool {
	if b.mantle != nil && b.mantle.Handle(packet, now) {
		return true
	}
	if packet.Protocol != gsitem.ProtocolUIScript && b.forge != nil && b.forge.Handle(packet, now) {
		return true
	}
	if b.repairer != nil && b.repairer.Handle(packet, now) {
		return true
	}
	if b.crafter != nil && b.crafter.Handle(packet, now) {
		return true
	}
	return b.trader != nil && b.trader.Handle(packet, now)
}

// handleNpcDiscovery mirrors the original client's SyncNpcMin recovery path.
// Mini sync has coordinates but no PlayerID, so following a distant same-map
// team leader requires requesting the corresponding full NPC sync first.
func (b *Bot) handleNpcDiscovery(packet gsprotocol.Packet, now time.Time) {
	switch packet.Protocol {
	case gsworld.ProtocolSyncWorld:
		clear(b.npcRequests)
		return
	case gsworld.ProtocolSyncNpc:
		delete(b.npcRequests, gsprotocol.U32(packet.Payload, 3))
		return
	case protocolNpcRequestFail:
		id := gsprotocol.U32(packet.Payload, 1)
		request, pending := b.npcRequests[id]
		if pending {
			request.attempts = maxNpcRequestAttempts
			request.requestedAt = now
			b.npcRequests[id] = request
		}
		if id != 0 && (b.lastRequestNpcFailLog.IsZero() ||
			now.Sub(b.lastRequestNpcFailLog) >= 10*time.Second) {
			b.lastRequestNpcFailLog = now
			b.log.Event("REQUEST_NPC_FAIL_RECEIVED",
				"npc_id", id,
				"map_id", b.world.MapTemplateID(),
				"tracked", pending)
		}
		return
	case gsworld.ProtocolSyncNpcMin, gsworld.ProtocolSyncNpcMin2:
		// Continue below.
	default:
		return
	}

	id := gsprotocol.U32(packet.Payload, 1)
	if id == 0 || id == b.world.SelfID() || b.world.HasFullNpc(id) {
		return
	}
	if !b.npcSnapshotConsumerActive(now) {
		b.clearNPCSnapshotRequests()
		return
	}
	if request, pending := b.npcRequests[id]; pending {
		if request.attempts >= maxNpcRequestAttempts || request.requestedAt.IsZero() ||
			now.Sub(request.requestedAt) < npcRequestRetry {
			return
		}
		// Preserve the attempt count across a retry window. The send path is the
		// only place that increments it, so repeated mini-sync cannot bypass the
		// per-NPC retry fence.
		request.requestedAt = time.Time{}
		b.npcRequests[id] = request
		return
	} else if len(b.npcRequests) >= maxTrackedNpcRequests {
		// Unknown mini-sync is untrusted discovery input. Bound it per session so
		// a dense event map cannot grow a permanent request/timer set per bot.
		return
	}
	b.npcRequests[id] = npcSnapshotRequest{}
}

// requestAttackerIdentity xếp hàng xin ảnh chụp đầy đủ của một npc VỪA ĐÁNH bot
// hoặc đồng đội.
//
// Khác handleNpcDiscovery ở đúng một điểm, và đó là điểm quan trọng: nó KHÔNG
// hỏi npcSnapshotConsumerActive. Hàm kia là hàng rào chống bão gói cho đường
// khám phá thường — "đang có ai dùng được danh tính này không". Ở đây câu trả
// lời luôn là có: bot vừa ăn một chiêu từ id này, và cả đường đánh trả lẫn
// đường bỏ chạy đều đang chờ đúng cái Kind mà chỉ gói 78 mang tới.
//
// Vẫn giữ nguyên mọi chốt còn lại — trần số npc theo dõi, trần số lần thử, nhịp
// thử lại, và ngân sách gói của sendNPCSnapshotRequest — nên nó không mở được
// đường nào cho một bão gói.
func (b *Bot) requestAttackerIdentity(id uint32, now time.Time) {
	if b == nil || b.world == nil || b.npcRequests == nil {
		return
	}
	if id == 0 || id == b.world.SelfID() || b.world.HasFullNpc(id) {
		return
	}
	if request, pending := b.npcRequests[id]; pending {
		if request.attempts >= maxNpcRequestAttempts || request.requestedAt.IsZero() ||
			now.Sub(request.requestedAt) < npcRequestRetry {
			return
		}
		request.requestedAt = time.Time{}
		b.npcRequests[id] = request
		return
	} else if len(b.npcRequests) >= maxTrackedNpcRequests {
		return
	}
	b.npcRequests[id] = npcSnapshotRequest{}
}

// visibleTeamLeader hỏi đúng câu mà Follower hỏi, và bằng đúng thước đo đó:
// đội trưởng có đang ở CÙNG SubWorld với bot không. Xem visibleTeamLeader trong
// follow.go về việc vì sao cờ Visible một mình không trả lời được câu này.
func (b *Bot) visibleTeamLeader(now time.Time) (gsworld.Entity, bool) {
	if b == nil || b.team == nil {
		return gsworld.Entity{}, false
	}
	return visibleTeamLeader(b.world, b.team, b.config.LeaderMemory, now)
}

// npcSnapshotConsumerActive admits the expensive mini-sync recovery path only
// while a controller can consume a newly resolved NPC identity. Normal idle,
// onboarding, organization, and item work rely on the server's regular full
// sync stream and must not turn every unknown mini-sync into a request storm.
func (b *Bot) npcSnapshotConsumerActive(now time.Time) bool {
	if b == nil || b.world == nil {
		return false
	}
	if b.npcSnapshotFollowerConsumerActive(now) {
		return true
	}
	// OnTrainingRoute chứ không phải TargetingActive.
	//
	// TargetingActive đòi pha ĐÚNG BẰNG active. Nhưng bot cần dòng npc mini-sync
	// từ lúc nó ĐẶT CHÂN lên bãi, không phải từ lúc pha kịp chuyển: không có
	// dòng đó thì thế giới trong bộ nhớ rỗng, bộ chọn mục tiêu không có ứng viên
	// nào, và nhân vật đứng giữa bãi quái mà báo "không tìm thấy mục tiêu".
	// Đúng cái vòng luẩn quẩn: pha không vào được active vì chưa đánh được, mà
	// chưa đánh được vì pha chưa active.
	if b.training != nil && b.training.OnTrainingRoute() {
		return true
	}
	if b.selfDefense != nil && b.selfDefense.OwnsScheduler(now) {
		return true
	}
	if b.contextGate != nil {
		state := b.contextGate.State()
		if state.Held() && state.Owner == ContextEvent {
			return true
		}
	}
	if b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.HasBinding && activityGateOwnsRun(ActivityGate(state.Gate)) {
			return true
		}
	}
	rally := ProcessRally().Snapshot("")
	if b.config.CombatShadow && b.config.CombatCast && rally.Active &&
		b.world.MapTemplateID() == rally.MapID &&
		processRallyDecisionAccepted(b.role, rally.Generation) {
		return true
	}
	if b.youlong != nil && b.youlong.Active() {
		return true
	}
	return b.phase6EngagedClaimed || b.phase6FollowerCombatActive(now) ||
		b.phase6CombatAttemptPending()
}

func (b *Bot) npcSnapshotFollowerConsumerActive(now time.Time) bool {
	if !b.shouldFollowLeader() || b.team.LeaderID() == 0 {
		return false
	}
	if _, visible := b.visibleTeamLeader(now); visible {
		return false
	}
	leaderMapID, _, known := b.team.LeaderMapID()
	selfMapID := uint32(b.world.MapIndex())
	return known && leaderMapID != 0 && selfMapID != 0 && leaderMapID == selfMapID
}

func (b *Bot) clearNPCSnapshotRequests() {
	if b == nil {
		return
	}
	clear(b.npcRequests)
	b.npcSnapshotBudgetNextAt = time.Time{}
	b.npcSnapshotBudgetBackoff = 0
}

func (b *Bot) nextNPCSnapshotRequest(now time.Time) (uint32, time.Time, bool, bool) {
	if b == nil || b.send == nil || b.world == nil {
		return 0, time.Time{}, false, false
	}
	if !b.npcSnapshotConsumerActive(now) {
		b.clearNPCSnapshotRequests()
		return 0, time.Time{}, false, false
	}
	if len(b.npcRequests) == 0 {
		return 0, time.Time{}, false, false
	}
	var candidate uint32
	bestRank, bestDistance := int(^uint(0)>>1), uint64(^uint64(0))
	var next time.Time
	inFlight := 0
	active := false
	for id, request := range b.npcRequests {
		if id == 0 || b.world.HasFullNpc(id) {
			delete(b.npcRequests, id)
			continue
		}
		if request.attempts >= maxNpcRequestAttempts {
			continue
		}
		active = true
		if request.requestedAt.IsZero() || !now.Before(request.requestedAt.Add(npcRequestRetry)) {
			rank, distance := b.npcSnapshotRequestRank(id, request, now)
			if candidate == 0 || rank < bestRank ||
				rank == bestRank && (distance < bestDistance ||
					distance == bestDistance && id < candidate) {
				candidate, bestRank, bestDistance = id, rank, distance
			}
			continue
		}
		inFlight++
		eligibleAt := request.requestedAt.Add(npcRequestRetry)
		if next.IsZero() || eligibleAt.Before(next) {
			next = eligibleAt
		}
	}
	pending := active
	urgentSlot := bestRank <= 1 && inFlight < maxNpcRequestsInFlight+1
	if candidate != 0 && (inFlight < maxNpcRequestsInFlight || urgentSlot) {
		return candidate, now, true, pending
	}
	if pending && next.IsZero() {
		next = now.Add(taskPollInterval)
	}
	return 0, next, false, pending
}

func (b *Bot) npcSnapshotRequestRank(id uint32, request npcSnapshotRequest, now time.Time) (int, uint64) {
	if b == nil || id == 0 {
		return 99, ^uint64(0)
	}
	if id == b.phase6LeaderHitNpcID || id == b.phase6RotationHoldNpcID {
		return 0, 0
	}
	if b.selfDefense != nil {
		if attacker, ok := b.selfDefense.AttackerNPCID(now); ok && attacker == id {
			return 0, 0
		}
	}
	entity, known := b.world.Entity(id)
	if known {
		if b.worldBoss != nil && b.worldBoss.spawn.TemplateID != 0 &&
			entity.TemplateID == b.worldBoss.spawn.TemplateID {
			return 1, 0
		}
		self, selfKnown := b.world.Self()
		if selfKnown {
			distance := phase6DistanceSquared(self.Position, entity.Position)
			if self.HasCurrentCamp && entity.HasCurrentCamp {
				if hostile, hostilityKnown := phase6CurrentCampHostility(self.CurrentCamp, entity.CurrentCamp); hostilityKnown && hostile {
					return 1, distance
				}
			}
			if distance <= uint64(phase6SafeCastMax*phase6SafeCastMax) {
				return 2, distance
			}
			if distance <= uint64(phase6HardLeashRadius*phase6HardLeashRadius) {
				return 3, distance
			}
			return 4, distance
		}
	}
	// An old request must eventually win over newly discovered IDs, but a
	// fresh combat-near request gets the lower rank while it is actionable.
	if !request.requestedAt.IsZero() && now.Sub(request.requestedAt) > 15*time.Second {
		return 3, uint64(id)
	}
	return 5, uint64(id)
}

func (b *Bot) sendNPCSnapshotRequest(id uint32, now time.Time) error {
	if b == nil || b.send == nil || id == 0 {
		return errors.New("npc snapshot request prerequisites unavailable")
	}
	if err := b.send.Send(buildRequestNpc(id)); err != nil {
		if SendThrottled(err) {
			if b.npcSnapshotBudgetBackoff < taskPollInterval {
				b.npcSnapshotBudgetBackoff = taskPollInterval
			} else {
				b.npcSnapshotBudgetBackoff *= 2
				if b.npcSnapshotBudgetBackoff > npcSnapshotBudgetMaxBackoff {
					b.npcSnapshotBudgetBackoff = npcSnapshotBudgetMaxBackoff
				}
			}
			b.npcSnapshotBudgetNextAt = now.Add(b.npcSnapshotBudgetBackoff)
			return err
		}
		b.log.Error("NPC_FULL_SYNC_REQUEST_FAIL", "npc_id", id, "error", err)
		return err
	}
	b.npcSnapshotBudgetNextAt = time.Time{}
	b.npcSnapshotBudgetBackoff = 0
	request := b.npcRequests[id]
	request.requestedAt = now
	request.attempts++
	b.npcRequests[id] = request
	b.log.Debug("NPC_FULL_SYNC_REQUESTED", "npc_id", id)
	return nil
}

// buildRequestNpc creates NPC_REQUEST_COMMAND: protocol, NPC id, and two
// reserved DWORD fields. The normal single-client path leaves both reserved.
func buildRequestNpc(id uint32) []byte {
	packet := make([]byte, 13)
	packet[0] = protocolRequestNpc
	gsprotocol.PutU32(packet, 1, id)
	return packet
}

// onWorldSync xử lý gói đồng bộ thế giới và phát hiện đổi map.
//
// Chỉ coi là đổi map khi id BẢN MẪU hoặc SubWorldID thực sự khác lần trước:
// server gửi lại gói này cả khi không đổi map, và reset đường đi mỗi lần như
// vậy sẽ khiến bot đứng khựng liên tục.
func (b *Bot) onWorldSync(now time.Time) {
	mapID := b.world.MapTemplateID()
	subWorldID := b.world.MapIndex()
	if b.seenMapID && mapID == b.lastMapID && subWorldID == b.lastSubWorldID {
		return
	}
	previous := b.lastMapID
	// Gói WORLD_SYNC đầu tiên của một phiên không có map trước — nhưng nhân vật
	// thì có. Một chuyến đổi map cắt qua biên GameServer kết thúc phiên cũ và
	// mở phiên mới, nên nếu chỉ trông vào Bot.lastMapID thì ĐÚNG những cú đổi
	// map đắt nhất lại là những cú không đếm được. Xem roleMapMemory.
	fromSessionStart := previous == 0
	if fromSessionStart {
		if remembered, known := recallRoleMap(b.role); known {
			previous = remembered
		}
	}
	b.lastMapID = mapID
	b.lastSubWorldID = subWorldID
	b.seenMapID = true
	// [FIX_MAP_DESTINATION_OWNER 2026-09-04] Hỏi sổ TRƯỚC khi ghi vào nó: sau
	// rememberRoleMap thì `prior` đã cuộn sang map vừa rời, và phép so sẽ hỏng.
	reversal := roleMapReversal(b.role, mapID)
	rememberRoleMap(b.role, mapID)

	b.mapChangedAt = now
	// Đếm chuyến VỀ NHÀ, không đếm cú BỊ ĐẨY VỀ NHÀ.
	//
	// Trong PK thì thua trận là bị server cho hồi sinh ở thôn nhà — đúng cùng
	// một cú đổi map, đúng cùng một map đích. Nếu tính nó vào bộ đếm dao động
	// thì bốn lần chết trong mười phút ở Tống Kim sẽ bóp phanh
	// RETURN_TO_HOME_MAP suốt ba mươi phút, trong khi chẳng có dao động nào cả.
	// Cái phanh đó sinh ra để chặn vòng lặp tuyến-luyện-cấp kéo ra / về-thôn kéo
	// về, không phải để phạt nhân vật vì đã chết.
	//
	// Phân biệt bằng vòng đời: chết, đang hồi sinh, hay vừa hồi sinh xong đều
	// bật lifecycleBlocked/postRevivePending trước khi gói đổi map tới (xem
	// observeShadowLifeState). Một chuyến về thôn do bot tự quyết thì nhân vật
	// đang sống bình thường.
	forcedByDeath := b.lifecycleBlocked || b.postRevivePending
	// [FIX_MAP_DESTINATION_OWNER 2026-09-04] ĐẾM CÚ QUAY ĐẦU, KHÔNG ĐẾM CHUYẾN
	// VỀ NHÀ.
	//
	// Điều kiện cũ (`mapID == HomeMapID && previous != HomeMapID`) chỉ nhìn thấy
	// nửa "về thôn" của mỗi vòng dao động, nên trần 4 lần/10 phút thật ra phải
	// đợi TÁM lần đổi map. Nhân vật ThiênNhận về thị trấn 20:45:14 rồi lên bãi
	// lại 20:45:15, mà HOME_RETURN_THRASH_SUPPRESSED tới 20:50 mới bắn.
	//
	// Nay đếm A → B → A: bắt được cả hai nửa, và bắt được cả những vòng KHÔNG đi
	// qua thôn nhà (bãi luyện ↔ bãi luyện, bãi ↔ map sự kiện) — những vòng mà
	// phép đếm cũ hoàn toàn mù.
	//
	// Vế forcedByDeath giữ nguyên và vẫn cần: thua trận trong Tống Kim là bị
	// server cho hồi sinh ở thôn rồi bot tự lên lại, đúng hình dạng A → B → A
	// nhưng không phải dao động do hai chủ ra lệnh.
	if reversal && previous != 0 && !forcedByDeath {
		b.noteMapOscillation(now, mapID, previous)
	}

	b.log.Event("WORLD_MAP_CHANGED",
		"from_map_id", previous,
		"from_session_start", fromSessionStart,
		"map_id", mapID,
		"sub_world", subWorldID,
		"map", b.world.MapName())
	b.log.Event("ITEM_WORKFLOW_ZONE",
		"map_id", mapID,
		"map", b.world.MapName(),
		"safe", b.itemWorkflowSafeMap())
	b.abortPhase6Cast(now, "map_changed")
	b.abortPhase6Buff(now, "map_changed")
	b.phase6LeaderHitNpcID = 0
	b.phase6LeaderHitAt = time.Time{}
	b.invalidatePhase6SurvivalCombat(now)
	b.mover.Reset(now, "map_changed")
	b.moveSnapshotBudgetNextAt = time.Time{}
	b.moveSnapshotBudgetBackoff = 0
	b.lastMoveSnapshotRequest = time.Time{}
	b.follower.OnMapChanged(now)
	b.organizer.OnMapChanged(now)
	if b.training != nil {
		b.training.OnMapChanged(now)
	}
	// Cả đội cùng dịch chuyển thì server thả tất cả xuống đúng một toạ độ, y như
	// lúc mới tạo nhân vật — phải tản lại.
	b.spreader.OnMapChanged(now)
}

// onDialog ghi nhận hộp thoại script server gửi tới và giao cho phần bám theo
// đội trưởng trả lời nếu đó là hộp thoại chọn đồng đội của Càn Khôn Phù.
func (b *Bot) onDialog(payload []byte, now time.Time) {
	script, ok := gsitem.ParseUIScript(payload)
	if !ok {
		b.log.Error("DIALOG_PARSE_FAIL", "bytes", len(payload))
		return
	}
	b.lastDialog = now
	b.log.Event("DIALOG_RECEIVED",
		"ui_id", script.UIID,
		"options", script.OptionNum,
		"parsed_options", len(script.Options),
		"param", script.Param,
		"text", dialogText(script))
	b.log.Debug("DIALOG_RAW", "hex", hexPreview(script.Raw, 96))
	owner := TaskID("")
	if b.scheduler != nil {
		owner = b.scheduler.Leases().DialogLease.Owner
	}
	// BÁO DANH TỐNG KIM PHẢI ĐỨNG TRƯỚC CHỐT pkTransportRestricted.
	//
	// Chốt đó bỏ MỌI hộp thoại trong suốt sự kiện PK, và chú thích của chính nó
	// nói rõ ngoại lệ: "trong mỗi sự kiện PK, đường dịch chuyển liên map DUY
	// NHẤT được phép là truyền tống phù vô hạn". Chuỗi báo danh chạy bằng đúng
	// vật phẩm đó, và nó chạy đúng trong cửa sổ sự kiện — đặt sau chốt thì hộp
	// thoại của nó bị vứt cùng với hộp thoại Càn Khôn Phù, và bot không bao giờ
	// báo danh được.
	//
	// Đặt trước là an toàn: HandleSignupDialog tự trả false khi chuỗi thoại
	// không đang chạy dở, nên nó không cướp hộp thoại của bất kỳ ai.
	if b.tongKim != nil && b.tongKim.HandleSignupDialog(script, now) {
		return
	}
	itemDialogOwner := owner == TaskIDDailyBlessing || owner == TaskIDOpenGoldenFortuneBags
	if b.pkTransportRestricted(now) && !itemDialogOwner {
		// Càn Khôn Phù opens a team-selection dialog. During every PK event the
		// only permitted cross-map transport is the unlimited truyền tống phù;
		// never let a delayed dialog continue an old recall.
		if b.follower != nil {
			b.follower.cancelTeleport(now, "pk_event_transport_restricted")
		}
		// [FIX_QIANKUN_SPAM 2026-09-04] Tiết chế dòng log theo thời gian (30
		// giây/lần) và giữ bộ đếm số dòng đã nuốt. Huỷ teleport vẫn chạy đầy đủ
		// ở trên — chỉ tín hiệu log bị nhịp lại.
		if b.qiankunIgnoreLogAt.IsZero() || now.Sub(b.qiankunIgnoreLogAt) >= 30*time.Second {
			b.log.Event("PK_QIANKUN_DIALOG_IGNORED", "reason", "pk_event_transport_restricted",
				"suppressed", b.qiankunIgnoreSuppressed, "outbound", false)
			b.qiankunIgnoreLogAt = now
			b.qiankunIgnoreSuppressed = 0
		} else {
			b.qiankunIgnoreSuppressed++
		}
		return
	}
	if (owner == TaskIDUseQianKunTalisman || owner == TaskIDFollowLeader) &&
		b.follower.HandleDialog(script, now) {
		return
	}
	// Xa Phu đứng sau Càn Khôn Phù nhưng trước phần khởi tạo nhân vật: hai bên
	// chỉ nhận hộp thoại khi đang thực sự chờ đúng nó, nên thứ tự ở đây chỉ
	// quyết định ai được hỏi trước chứ không ai nhận nhầm của ai.
	// [FIX_YOULONG_TOWN_ROUTE 2026-09-09] Traveler cũng nhận thoại xa phu
	// của hành trình chuẩn bị Du Long, nhưng chỉ khi chính task giữ Dialog.
	if (organizationDialogOwner(owner) || owner == TaskIDYoulongVisit &&
		b.youlong != nil && b.youlong.phase == youlongTravelTown) && b.traveler.HandleDialog(script, now) {
		return
	}
	// Lệnh bài chúc phúc mở hộp thoại hai lựa chọn. Chỉ nhận khi task đó ĐANG
	// giữ khoá hộp thoại, nên không cướp hộp thoại của Càn Khôn Phù hay Xa Phu.
	if b.dailyBlessing != nil && owner == TaskIDDailyBlessing &&
		b.dailyBlessing.HandleDialog(script, now) {
		return
	}
	if b.goldenBags != nil && owner == TaskIDOpenGoldenFortuneBags &&
		b.goldenBags.HandleDialog(script, now) {
		return
	}
	if b.onboarder != nil && owner == onboardingTaskForPhase(b.onboarder.Phase()) {
		b.onboarder.HandleDialog(script, now)
	}
}

func organizationDialogOwner(owner TaskID) bool {
	switch owner {
	case TaskIDClanCreate, TaskIDGuildCreate:
		return true
	default:
		return false
	}
}

func (b *Bot) refreshPhase7Activity(now time.Time) {
	if b == nil || !b.config.Phase7Enabled || b.activityDirector == nil {
		return
	}
	b.cancelHomeReturnForPhase7(b.activityDirector.Snapshot(), now)
	input := gsactivity.TickInput{}
	if b.serverClock != nil {
		clock := b.serverClock.Snapshot(now)
		input.Now = clock.ServerTime
		input.TimeKnown = clock.Known
		if clock.Known {
			windows, err := b.phase7ScheduleWindows(clock.ServerTime)
			if err != nil {
				if b.lastClockErrorAt.IsZero() || now.Sub(b.lastClockErrorAt) >= time.Minute {
					b.log.Error("PHASE7_SCHEDULE_WINDOW_ERROR", "error", err)
					b.lastClockErrorAt = now
				}
				input.TimeKnown = false
			} else {
				input.Windows = windows
				if window, found := gsactivity.SelectWindow(windows, clock.ServerTime); found {
					readiness := b.refreshActivityReadiness(window, clock.ServerTime, now)
					if readiness.Decision == activityReadinessSkipped {
						input.SkipOccurrenceID = window.OccurrenceID
						input.SkipScheduleRevision = window.ScheduleRevision
					}
				}
			}
		}
	}
	input.ReserveReady = b.phase7ReserveReady()
	input.AcceptUnscheduledEvidence = b.config.Phase7AcceptUnscheduledEvidence
	state, decision := b.activityDirector.Tick(input)
	b.cancelHomeReturnForPhase7(state, now)
	b.watchPhase7Binding(state, now)
	b.syncPhase7DrainPolicy(state)
	// PRE_EVENT_DRAIN is cooperative for committed workflows. Interruptible home
	// travel is cancelled above so it cannot delay the selected event role.
	if state.Gate != gsactivity.GateNormal && state.Gate != gsactivity.GatePreEventDrain {
		b.releaseNormalTeamBinding()
		if b.organizer != nil {
			b.organizer.releaseRitualTeamBinding()
		}
	}
	if decision.Changed {
		b.log.Event("PHASE7_ACTIVITY_STATE", "activity", state.Activity, "phase", state.Phase,
			"gate", state.Gate, "has_candidate", state.HasCandidate,
			"has_binding", state.HasBinding, "revision", state.Revision,
			"reason", decision.Reason)
	}
}

const (
	phase7WindowCacheHorizon = 24 * time.Hour
	phase7WindowCacheTTL     = 30 * time.Minute
)

// phase7ScheduleConfigured cho biết hồ sơ CÓ khai báo lịch hoạt động hay không.
//
// "Không khai báo" khác hẳn "khai báo sai". Hồ sơ youlong-rollout cố ý xoá sạch
// Phase7Schedule (characterStateOnly), nên ScheduleConfig.Validate() trả về lỗi
// "schedule revision must be non-zero".
//
// Vì sao vẫn phải tách bạch dù chỗ từng dính lỗi đã biến mất: bản Du Long cũ có
// một cổng admissionGap đọc lỗi đó thành event_schedule_invalid rồi fail-closed
// vĩnh viễn — trên log phase9, 34/35 nhịp Du Long của phiên A dừng ở đúng đó và
// không một nhân vật nào trong 144 vào được Mật Thất. Cổng đó nay không còn,
// nhưng mọi cổng tương lai đọc lịch đều sẽ vấp lại đúng cái bẫy này nếu hàm dưới
// đây trả "chưa biết" thay vì "không có".
//
// Không có lịch nghĩa là không có hoạt động nào phải nhường đường, tức KHÔNG có
// cửa sổ nào — chứ không phải "chưa biết".
func (b *Bot) phase7ScheduleConfigured() bool {
	if b == nil {
		return false
	}
	schedule := b.config.Phase7Schedule
	return schedule.Revision != 0 || len(schedule.Activities) != 0
}

func (b *Bot) phase7ScheduleWindows(serverTime time.Time) ([]gsactivity.Window, error) {
	if b == nil || serverTime.IsZero() {
		return nil, nil
	}
	if !b.phase7ScheduleConfigured() {
		return nil, nil
	}
	if !b.phase7WindowsFrom.IsZero() && !serverTime.Before(b.phase7WindowsFrom) &&
		serverTime.Before(b.phase7WindowsUntil) {
		return b.phase7Windows, nil
	}
	windows, err := b.config.Phase7Schedule.BuildWindows(serverTime,
		serverTime.Add(phase7WindowCacheHorizon), b.serverClockLocation)
	if err != nil {
		return nil, err
	}
	filtered := make([]gsactivity.Window, 0, len(windows))
	for _, window := range windows {
		if b.phase7ActivityEnabled(window.Activity) {
			filtered = append(filtered, window)
		}
	}
	b.phase7Windows = filtered
	b.phase7WindowsFrom = serverTime
	b.phase7WindowsUntil = serverTime.Add(phase7WindowCacheTTL)
	return b.phase7Windows, nil
}

// ObservePhase7Evidence lets a verified packet/dialog adapter feed one exact
// server/role evidence transition into the shadow Director. It deliberately
// accepts no packet-building callback, so control-plane observation cannot emit
// gameplay side effects by accident.
func (b *Bot) ObservePhase7Evidence(evidence gsactivity.Evidence, now time.Time) (gsactivity.State, bool) {
	if b == nil || b.activityDirector == nil {
		return gsactivity.IdleState(), false
	}
	if phase7ShadowOnlyActivity(evidence.Activity) &&
		evidence.Kind != gsactivity.EvidenceServerWindowOpen &&
		evidence.Kind != gsactivity.EvidenceServerWindowClosed {
		// Territory and Siege remain server-window shadows in Phase 7. Never
		// create role ownership or gameplay gates from their evidence yet.
		return b.activityDirector.Snapshot(), false
	}
	if evidence.Kind == gsactivity.EvidenceRoleSelected ||
		evidence.Kind == gsactivity.EvidenceAdmissionStarted ||
		evidence.Kind == gsactivity.EvidenceRoleActive {
		window, selected := b.selectedActivityWindow(evidence.Activity)
		if !selected || window.OccurrenceID != evidence.Binding.OccurrenceID {
			return b.activityDirector.Snapshot(), false
		}
		decision := b.refreshActivityReadiness(window, b.phase7EvidenceServerNow(now), now)
		if decision.Decision != activityReadinessReady {
			if b.log != nil {
				b.log.Event("PHASE7_ROLE_EVIDENCE_REJECTED",
					"activity", evidence.Activity,
					"occurrence_id", evidence.Binding.OccurrenceID,
					"kind", evidence.Kind,
					"readiness", decision.Decision,
					"reason", decision.Reason,
					"outbound", false)
			}
			return b.activityDirector.Snapshot(), false
		}
	}
	input := gsactivity.TickInput{
		Now: now, Evidence: &evidence,
		AcceptUnscheduledEvidence: b.config.Phase7AcceptUnscheduledEvidence,
	}
	if b.serverClock != nil {
		clock := b.serverClock.Snapshot(now)
		input.Now = clock.ServerTime
		input.TimeKnown = clock.Known
	}
	state, decision := b.activityDirector.Tick(input)
	b.cancelHomeReturnForPhase7(state, now)
	b.watchPhase7Binding(state, now)
	b.syncPhase7DrainPolicy(state)
	return state, decision.EvidenceAccepted
}

func (b *Bot) phase7EvidenceServerNow(localNow time.Time) time.Time {
	if b != nil && b.serverClock != nil {
		clock := b.serverClock.Snapshot(localNow)
		if clock.Known && !clock.ServerTime.IsZero() && !clock.Stale && !clock.Unstable {
			return clock.ServerTime
		}
	}
	return localNow
}

func (b *Bot) cancelHomeReturnForPhase7(state gsactivity.State, now time.Time) {
	if b == nil || !state.HasBinding || state.Gate == gsactivity.GateNormal {
		return
	}
	if busy, owner := b.schedulerAtomicTransactionInFlight(); busy && owner == TaskIDReturnHome {
		if b.log != nil {
			b.log.Event("HOME_RETURN_CANCEL_DEFERRED", "reason", "transaction_in_flight",
				"activity_gate", state.Gate, "outbound", false)
		}
		return
	}
	b.cancelHomeReturn(now, "phase7_activity:"+string(state.Gate))
}

func (b *Bot) syncPhase7DrainPolicy(state gsactivity.State) {
	if b == nil || b.scheduler == nil {
		return
	}
	if state.Gate != gsactivity.GatePreEventDrain || !state.HasBinding {
		b.scheduler.SetActivityDrain(0, false)
		return
	}
	onboardingBlocked := b.onboardingProgressionBlocked()
	b.scheduler.SetActivityDrain(state.BindingRevision, onboardingBlocked)
}

func phase7ShadowOnlyActivity(activity gsactivity.ActivityID) bool {
	return activity == gsactivity.ActivityTerritory || activity == gsactivity.ActivitySiege
}

func (b *Bot) phase7ActivityEnabled(activity gsactivity.ActivityID) bool {
	switch activity {
	case gsactivity.ActivityWorldBoss, gsactivity.ActivityWorldBoss55,
		gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95:
		return b.config.Phase7WorldBossEnabled
	case gsactivity.ActivityTongKim:
		return b.config.Phase7TongKimEnabled
	case gsactivity.ActivityQin:
		return b.config.Phase7QinEnabled
	case gsactivity.ActivityBachHoDuong:
		return b.config.Phase7BHDEnabled
	case gsactivity.ActivityTerritory:
		return b.config.Phase7TerritoryEnabled
	case gsactivity.ActivitySiege:
		return b.config.Phase7SiegeEnabled
	default:
		return false
	}
}

func (b *Bot) phase7ReserveReady() bool {
	return b.phase7ReserveReadyFor("")
}

// [FIX_TK_DIALOG_OWNER 2026-09-08] Step da lay lease cua chinh task;
// van phai doi soat cong viec khac nhu luc reconcile truoc khi huy thoai.
func (b *Bot) phase7ReserveReadyFor(owner TaskID) bool {
	if b == nil || b.scheduler == nil || b.itemWorkflowInFlight() ||
		b.phase8CheckpointPendingSet || b.youlong != nil && b.youlong.Active() ||
		b.onboardingProgressionBlocked() ||
		b.planner != nil && b.planner.Blocking() ||
		b.team != nil && (b.team.MembershipPending() || b.team.MemberMutationPending()) {
		return false
	}
	leases := b.scheduler.Leases()
	for _, lease := range []TaskLease{leases.ActionLease, leases.MovementLease,
		leases.ItemLease, leases.DialogLease} {
		if lease.Held() && (owner == "" || lease.Owner != owner) {
			return false
		}
	}
	return true
}

func (b *Bot) phase7ActivityOwnsRole() bool {
	if b == nil || b.activityDirector == nil {
		return false
	}
	state := b.activityDirector.Snapshot()
	return state.HasBinding && state.Gate.OwnsActivity()
}

// phase7ActivityReservedLocally covers the short admission interval after the
// immutable ReserveAt decision is READY but before GameServer returns the exact
// native run binding. This is a local no-new-profile-work gate only; it never
// fabricates role ownership or an activity binding.
func (b *Bot) phase7ActivityReservedLocally(now time.Time) bool {
	if b == nil || b.activityDirector == nil {
		return false
	}
	state := b.activityDirector.Snapshot()
	if state.HasBinding {
		return false
	}
	if b.worldBoss != nil {
		if _, retained := b.worldBoss.retainedActivityWindowAt(now); retained {
			return true
		}
	}
	if !state.HasCandidate {
		return false
	}
	return b.activityOccurrenceAccepted(state.Candidate)
}

// Tick chạy một nhịp quyết định. Gọi định kỳ từ vòng lặp đọc packet.
func (b *Bot) Tick(now time.Time) {
	b.requestItemStateRecovery()
	if b.sessionRecoveryReason != "" {
		return
	}
	b.observePhase6Lifecycle(now)
	b.tracePKState(now)
	b.traceWorldScan(now)
	b.escapeStrandedCell(now)
	b.refreshPhase7Activity(now)
	if b.pkTransportRestricted(now) && b.follower != nil {
		b.follower.cancelTeleport(now, "pk_event_transport_restricted")
	}
	if b.sessionRecoveryReason != "" {
		return
	}
	sentAtTickStart := b.sentPackets()
	if b.lastStats.IsZero() {
		b.lastStats = now
		b.lastSentPackets = b.sentPackets()
	}
	if b.role != "" && (b.lastOnlineMark.IsZero() || now.Sub(b.lastOnlineMark) >= onlineMarkInterval) {
		if b.granter != nil {
			if marker, ok := b.granter.(SessionPresenceMarker); ok && b.loginReady {
				if roleID := b.stableSelfPlayerID(); roleID != 0 {
					marker.MarkOnlineSession(b.role, roleID, b.generation, 0, now)
				} else {
					b.granter.MarkOnline(b.role, now)
				}
			} else {
				b.granter.MarkOnline(b.role, now)
			}
		}
		if b.operations != nil {
			b.operations.MarkOnline(b.role, now)
		}
		b.lastOnlineMark = now
	}
	watchdogThreshold := 3 * b.config.AdminRequestWait
	if watchdogThreshold <= 0 {
		watchdogThreshold = 90 * time.Second
	}
	b.arbiter.WarnIfOverdue(b.log, now, watchdogThreshold)
	b.recoverOverdueItemLease(now, watchdogThreshold)
	if b.daily != nil {
		b.daily.Reconcile(now)
	}
	if b.organizer != nil {
		b.organizer.SettleMembership(now)
	}
	if b.shouldLogLoginSnapshot(now) {
		b.logLoginTaskSnapshot(now)
	}
	snapshot := b.snapshots.Capture(b, now, b.generation)
	b.updateProgressionWave(snapshot, now)
	if b.items != nil {
		if activity := snapshot.ActivityState(); activity.Known && !activity.Normal() {
			b.items.pause(now)
		} else if activity.Known {
			b.items.resume(now)
		}
	}
	b.auditLoginTaskState(snapshot, now)
	// Trình tự kiểm tra khi nhân vật online (state vĩnh viễn → tộc → bang →
	// ngày → giờ): chỉ đọc bằng chứng + ghi DB, không gửi gói game. Xem
	// login_sequence.go.
	b.loginSeq.Observe(b, snapshot, now)
	// [FIX_FLOW_SESSION_WIRING 2026-09-05] Session luồng THEO TỪNG PT phải được
	// cập nhật TRƯỚC mọi làn chạy: nó chọn plan (sự kiện nào, bộ luồng nào, luật
	// di chuyển nào) và áp bối cảnh cho mọi cổng chính sách phía dưới
	// (flowTeleportAllowed, SetMountedCombatAllowed, FLOW_* log). Bỏ dòng này
	// thì flowPlan mãi là plan idle — cổng chính sách của Tống Kim/BHD thành
	// trang trí và không PT nào được miễn sự kiện đúng luật. Chỉ chọn plan +
	// mở cổng, KHÔNG lái nhân vật ở đây; giải tán PT là ngoại lệ duy nhất tự
	// gửi gói và đã tự chặn khi session recovery đang giữ bot.
	b.partySessionTick(snapshot, now)
	if b.onboarder != nil {
		b.onboarder.ReconcileProfileSnapshot(snapshot, now, !b.itemWorkflowInFlight())
	}
	if b.training != nil {
		b.training.Observe(snapshot, now)
	}
	if b.requestCriticalSnapshotRecovery(snapshot, now) {
		return
	}
	b.restorePhase8CheckpointIfReady(snapshot, now)
	if b.phase8CheckpointPendingSet {
		// Do not let a controller acquire a fresh context while an older owner is
		// waiting for authoritative login/map evidence. Packet reducers continue
		// through Handle and the critical-snapshot watchdog remains live above.
		return
	}
	if b.youlong != nil && !b.phase8CheckpointPendingSet {
		b.youlong.ObserveAuthoritativeWorld(snapshot, b.generation, now)
	}
	if b.requestPhase8ReconnectIfDue(now) {
		return
	}
	if b.mantle != nil && b.mantle.Tick(now) {
		b.requestMovingSelfSnapshot(now)
		b.syncMovementLease(now)
		return
	}
	b.logMovementLeaseStall(now)
	b.settlePhase6CombatAttempts(snapshot, now)
	b.observePhase6SurvivalEmergency(snapshot, now)
	// [FIX_COMBAT_MOUNT_HOLD_RELEASE 2026-09-07] CHỐT ĐỨNG-DƯỚI-ĐẤT CỦA CHIẾN
	// ĐẤU PHẢI CÓ NGƯỜI GỠ, VÀ NGƯỜI ĐÓ LÀ CHÍNH CHIẾN ĐẤU.
	//
	// Trước đây không nơi nào gọi ReleaseDismountHold(DismountOwnerCombat):
	// chốt chỉ biến mất khi ReleaseAllDismountHolds chạy (mỗi hành trình dài)
	// hoặc khi Reset (đổi map). Chính vì thiếu người gỡ mà goTo buộc phải nhả
	// sạch mọi chốt, và đó là nửa còn lại của vòng lên/xuống ngựa đo được ở
	// DươngQuá 15:20 ngày 07/09/2026 — xem [FIX_COMBAT_MOUNT_TUG] trong
	// mover.go.
	//
	// Với người gỡ đúng, chốt sống đúng bằng trận đánh sinh ra nó: hết mục tiêu
	// sống và không còn đòn nào đang bay thì nhả ngay, nên chuyến đi kế tiếp
	// được lên ngựa bình thường mà không cần ai nhả hộ.
	//
	// combatActive tính MỘT LẦN mỗi nhịp: phase6FollowerCombatActive có tác
	// dụng phụ (invalidatePhase6SurvivalCombat khi mục tiêu đã chết), gọi hai
	// lần một nhịp là đếm hai lần cùng một sự kiện.
	phase6CombatActive := b.phase6FollowerCombatActive(now)
	if b.mover != nil && !phase6CombatActive && !b.phase6CombatAttemptPending() {
		b.mover.ReleaseDismountHold(DismountOwnerCombat, "combat_target_cleared")
	}
	if b.follower != nil {
		// Chính sách ngựa = thuộc tính route AND plan của session PT đang chạy
		// (Tống Kim cấm đánh trên ngựa kể cả route cho phép; ngoài sự kiện giữ
		// nguyên thuộc tính route). Session đã chọn ở partySessionTick phía trên.
		// Điều kiện pkTransportRestricted cũ khiến ngoài
		// chiến trường mọi nhân vật đều bị lùa xuống ngựa mỗi lần đứng cạnh đội
		// trưởng trong lúc giao tranh, kể cả Ngũ Độc Đao và Minh Giáo Chùy.
		b.follower.SetMountedCombatAllowed(
			// [FLOW_MOUNT_POLICY 2026-09-09] Mask event đã được chuẩn hóa
			// theo luật mới; từng chiêu vẫn có HorseLimit riêng.
			phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) &&
				b.currentFlowPlan().Travel.AllowMountCombat)
		b.follower.sameMapRecallAllowed = b.flowQiankunAllowed() &&
			(b.training != nil && b.training.HasTrainingAssignment() || b.worldBoss != nil && b.worldBoss.OwnsMovement(now))
		b.follower.Observe(now, phase6CombatActive,
			phase6RouteCastRangeMPS(snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level))
	}
	// Reconcile once before the standalone planner so a newly eligible item
	// task is visible to its lane gate. The prepared scheduler step below reuses
	// this decision after the planner yields.
	b.scheduler.Reconcile(snapshot, now)
	if b.sessionRecoveryReason != "" {
		return
	}
	defensePriority := b.selfDefense != nil && b.selfDefense.OwnsScheduler(now)
	// SkillPlanner giữ quyền: tẩy tủy + phân bổ điểm phải là hành động duy nhất
	// của bot trong lúc chạy (spec 09 §7). Không chạy scheduler để không có
	// workflow nào giành túi đồ hay giành chân giữa chừng; dừng luôn quãng
	// đường đang đi để không đánh/lê chân trong lúc tẩy.
	//
	// Một lượt planner mới chỉ phải chờ giao dịch túi đồ đã thực sự bắt đầu.
	// Task item mới ở READY không được chặn planner đánh giá: nếu không, craft có
	// thể liên tục giành lượt trước và khiến cộng skill nằm IDLE vô thời hạn.
	skillBlocking := false
	itemLaneBusy := b.itemWorkflowInFlight()
	forgeActive := b.forge != nil && b.forge.Active()
	castSettled := b.SkillPlannerCastSettled()
	onboardingBlocked := b.onboardingProgressionBlocked() &&
		!b.progressionWaveAllowsSkillPlanner()
	activityOwnsRole := b.phase7ActivityOwnsRole()
	activityReserved := b.phase7ActivityReservedLocally(now)
	schedulerTransactionBusy, schedulerTransactionOwner := b.schedulerTransactionInFlight()
	plannerTicked := false
	if b.planner != nil && (b.planner.Blocking() ||
		!activityOwnsRole && !activityReserved && !defensePriority && !onboardingBlocked && !itemLaneBusy && !forgeActive &&
			!schedulerTransactionBusy && castSettled) {
		plannerTicked = true
		skillBlocking = b.planner.Tick(now, b.sessionObserverGeneration())
	}
	if b.planner != nil && b.config.ProgressionAllocateEnabled && !plannerTicked {
		reason := "planner_gate_closed"
		switch {
		case activityOwnsRole:
			reason = "activity_role_owned"
		case activityReserved:
			reason = "activity_occurrence_reserved"
		case defensePriority:
			reason = "self_defense_active"
		case onboardingBlocked:
			reason = "onboarding_progression_blocked"
		case itemLaneBusy:
			reason = "item_operation_in_flight"
		case forgeActive:
			reason = "forge_operation_in_flight"
		case schedulerTransactionBusy:
			reason = "scheduler_transaction_in_flight"
		case !castSettled:
			reason = "combat_cast_in_flight"
		}
		b.planner.guardSummary(now, reason, "item_owner", b.itemWorkflowOwner(),
			"task_owner", schedulerTransactionOwner)
	}
	blocksNewItemWork := b.planner != nil && !activityOwnsRole && !activityReserved && !defensePriority &&
		!onboardingBlocked && b.planner.BlocksNewItemWork(now)
	// LÀN CHIẾN ĐẤU CHẠY TRƯỚC, MỖI NHỊP, KHÔNG ĐIỀU KIỆN.
	//
	// Đây là chỗ bot thôi coi PK như một việc vặt. Client kiểm chiến đấu mỗi
	// khung hình và không xin phép ai (AutoAi::PlayerCanAttack, kautoai.cpp:1045);
	// bot trước đây để PK xếp hàng cùng chế đồ, mua bán và onboarding, nên mỗi
	// nhịp chỉ một trong số đó được chạy.
	//
	// Đặt TRƯỚC khối dưới, không phải trong một nhánh của nó: mọi cổng ở dưới —
	// planner giữ nhân vật, làn vật phẩm bận, giao dịch đang bay — đều là lý do
	// hoãn VIỆC VẶT, không phải lý do ngừng đánh trả. Đặt vào trong là dựng lại
	// đúng cái nó vừa gỡ.
	//
	// Làn vẫn tôn trọng lease và NextEligibleAt: chân vẫn không bị hai nơi điều
	// khiển, và sàn nhịp ra chiêu vẫn nguyên. Xem TaskScheduler.RunCombatLane.
	// Bước trao quyền của lượt nhường tổ đội chạy mỗi nhịp: nó chỉ CHỜ bằng chứng
	// người chơi đã vào đội, không gửi gì khi chưa có.
	b.tickPartyHandover(now)

	b.scheduler.RunCombatLane(snapshot, now)
	if b.sessionRecoveryReason != "" {
		return
	}

	if skillBlocking {
		b.mover.ResetMovement(now, "skill_alloc")
		// Aura selection only changes server-side aura state. Let exactly this
		// task pass while the planner owns the bot, without opening item, combat,
		// or movement work before book and formation maintenance finish.
		b.scheduler.RunOnePreparedTask(snapshot, now, TaskIDFutureAuraSelect)
	} else if blocksNewItemWork {
		b.scheduler.RunOnePreparedBlockNewItems(snapshot, now)
	} else {
		b.scheduler.RunOnePrepared(snapshot, now)
	}
	b.requestItemStateRecovery()
	if b.sessionRecoveryReason != "" {
		return
	}
	b.requestMovingSelfSnapshot(now)
	b.syncMovementLease(now)
	if b.chat != nil {
		noPacketSent := b.sentPackets() == sentAtTickStart
		allowChat := !skillBlocking && noPacketSent
		chatState := gschat.Snapshot{}
		if allowChat && b.chat.needsFreshSnapshot(now) {
			chatState = b.chatSnapshot(now)
		}
		b.chat.Tick(now, snapshot.Character.RoleID, allowChat, chatState)
	}

	if now.Sub(b.lastStats) >= time.Minute {
		statsWindow := now.Sub(b.lastStats)
		b.lastStats = now
		stepsTotal, stepsTop := b.scheduler.TakeStepStats()
		sentPackets := b.sentPackets()
		packetsSent := sentPackets - b.lastSentPackets
		b.lastSentPackets = sentPackets
		legs, stuck, paths, failures, direct, regions := b.mover.Stats()
		teleports, repaths, recalls, phase := b.follower.Stats()
		equipped, equipRejected := b.equipper.Stats()
		character := b.character.State()
		skillState, skillReason, skillAge, skillFailure := b.planner.Diagnostics(now)
		skillSnapshot := b.skills.Snapshot()
		auraStatus, auraReason := b.phase6AuraDiagnostics()
		organizationPending, organizationReason := b.organizer.TaskPending(now)
		leases := b.scheduler.Leases()
		clockSnapshot := gsclock.Snapshot{}
		if b.serverClock != nil {
			clockSnapshot = b.serverClock.Snapshot(now)
		}
		activityState := gsactivity.IdleState()
		if b.activityDirector != nil {
			activityState = b.activityDirector.Snapshot()
		}
		// [FIX_STATS_PK_FIGHT_MOUNT 2026-09-04] Ba cột trạng thái CHIẾN ĐẤU của
		// chính nhân vật. Thêm cột vào dòng đã có — 0 dòng log mới, nên không có
		// nguy cơ lụt log (CLAUDE.md §4).
		//
		// Vì sao cần: trên bộ log 03/09/2026 `grep "fight_state=" *.log` trả về
		// 0 dòng. Không một câu hỏi nào của vận hành về chế độ chiến đấu trả lời
		// được — "Scorpion mãi ở PK khác không phải luyện công à" là một khẳng
		// định KHÔNG kiểm chứng được, và mọi kết luận về FightMode trong hai bản
		// thẩm định đều phải suy ra từ script server thay vì đọc thẳng.
		//
		// pk_mode/fight_mode lấy từ ảnh chụp của CHÍNH bot (cờ 0x07 và 0x08 của
		// PLAYER_SYNC), không lấy từ cờ nội bộ — cờ nội bộ là thứ cần đối chiếu,
		// không phải thứ để tự xác nhận. -1 nghĩa là chưa nhận được gói.
		selfPKMode, selfFightMode := -1, -1
		if self, selfKnown := b.world.Self(); selfKnown {
			if self.HasPKMode {
				selfPKMode = int(self.PKMode)
			}
			if self.HasFightMode {
				selfFightMode = 0
				if self.FightMode {
					selfFightMode = 1
				}
			}
		}
		selfMounted := -1
		if b.mover != nil {
			if b.mover.MountedKnown() {
				selfMounted = 0
				if b.mover.Mounted() {
					selfMounted = 1
				}
			}
		}
		b.log.Event("BOT_STATS",
			"stats_window_ms", statsWindow.Milliseconds(),
			"pk_mode", selfPKMode,
			"fight_mode", selfFightMode,
			"mounted", selfMounted,
			"graph_ok", b.scheduler.GraphOK(),
			"map_id", b.world.MapTemplateID(),
			"map", b.world.MapName(),
			"home_map_id", b.config.HomeMapID,
			"home_map", b.config.HomeMapName,
			"entities", b.world.EntityCount(),
			"items", b.inventory.Count(),
			"in_team", b.team.InTeam(),
			"faction", character.Faction,
			"route", character.Route,
			"level", character.Level,
			"skill_alloc", skillState,
			"skill_alloc_reason", skillReason,
			"skill_alloc_age_seconds", skillAge,
			"skill_alloc_failure", skillFailure,
			"skills_known", skillSnapshot.Known,
			"skill_points_known", skillSnapshot.PointsKnown,
			"skill_points", skillSnapshot.RemainingPoints,
			"aura_status", auraStatus,
			"aura_reason", auraReason,
			"equipped", equipped,
			"equip_rejected", equipRejected,
			"onboard_phase", b.onboarder.Phase(),
			"spread_moves", b.spreader.Moves(),
			"follow_phase", phase,
			"org_enabled", b.organizer.Active(),
			"org_ritual", b.organizer.RitualActive(),
			"org_state", b.organizer.State(),
			"org_pending", organizationPending,
			"org_pending_reason", organizationReason,
			"server_clock_known", clockSnapshot.Known,
			"server_clock_stale", clockSnapshot.Stale,
			"server_clock_unstable", clockSnapshot.Unstable,
			"server_clock_revision", clockSnapshot.Revision,
			"server_clock_discontinuity_revision", clockSnapshot.DiscontinuityRevision,
			"phase7_activity", activityState.Activity,
			"phase7_phase", activityState.Phase,
			"phase7_gate", activityState.Gate,
			"phase7_activity_revision", activityState.Revision,
			"item_safe_map", b.itemWorkflowSafeMap(),
			"action_owner", leases.ActionLease.Owner,
			"movement_owner", leases.MovementLease.Owner,
			"item_owner", leases.ItemLease.Owner,
			"travel_phase", b.traveler.Phase(),
			"mounted", b.mover.Mounted(),
			"legs_sent", legs,
			"stuck", stuck,
			"paths", paths,
			"path_failures", failures,
			"direct_runs", direct,
			"repaths", repaths,
			"teleports", teleports,
			"recalls", recalls,
			"regions_visited", regions,
			"steps_total", stepsTotal,
			"steps_top", stepsTop,
			"packets_sent", packetsSent)
		botlog.MaybeRuntimeSummary(b.log, now)
	}
}

// escapeStrandedCell đưa nhân vật ra khỏi một ô mà server không cho đi bộ ra.
//
// Đây là lối thoát DUY NHẤT đúng cho trường hợp đó. Tìm đường lại không cứu
// được: vận hành đã xác nhận đưa tài khoản quản trị vào đúng điểm TrươngTinh
// đứng (map 23, x=47600 y=101584) thì cũng kẹt cứng, tức không có ô kề nào đi
// vào được. Chỉ dịch chuyển đổi map mới ra khỏi đó.
//
// Đo trên log 30/08/2026: TrươngTinh sinh 1.036 dòng MOVE_STUCK trùng khít —
// 96% toàn bộ MOVE_STUCK của cả 300 nhân vật — suốt trọn lượt 1, và KHÔNG một
// lần TELEPORT nào. Nhân vật vừa được tạo ra (role_created=true) đã rơi vào ô
// đó và nằm lại tới hết lượt.
//
// Chỉ đánh thức RETURN_TO_HOME_MAP chứ không tự gửi gói: mọi gói đi ra phải qua
// bước task để còn chịu governor và trần gói.
func (b *Bot) escapeStrandedCell(now time.Time) {
	if b == nil || b.mover == nil || b.scheduler == nil || !b.mover.Stranded() {
		return
	}
	if b.strandedEscapeAt.IsZero() || now.Sub(b.strandedEscapeAt) >= moverStrandedEscapeRetry {
		b.strandedEscapeAt = now
		b.scheduler.RearmTask(TaskIDReturnHome, "mover_stranded_needs_teleport")
		b.log.Event("MOVE_STRANDED_ESCAPE_REQUESTED", "task_id", string(TaskIDReturnHome),
			"outbound", false)
	}
}

// moverStrandedEscapeRetry giới hạn nhịp đánh thức lối thoát. Một lần mỗi ba
// mươi giây là đủ: chuyến dịch chuyển tự nó dài hơn thế, và nhắc dày hơn chỉ
// làm task bị dựng lại giữa chừng.
const moverStrandedEscapeRetry = 30 * time.Second

func (b *Bot) requestItemStateRecovery() bool {
	if b == nil || b.sessionRecoveryReason != "" {
		return b != nil && b.sessionRecoveryReason != ""
	}
	if b.onboarder != nil {
		if detail, required := b.onboarder.RecoveryDetail(); required {
			b.sessionRecoveryReason = "onboard_item_reconcile:" + detail.Operation + ":" + detail.Reason
			if b.log != nil {
				b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
					"reason", detail.Reason,
					"operation", detail.Operation,
					"item_id", detail.ItemID,
					"replaced_item_id", detail.ReplacedItemID,
					"pick_room", detail.PickRoom,
					"pick_x", detail.PickX,
					"pick_y", detail.PickY,
					"drop_room", detail.DropRoom,
					"drop_x", detail.DropX,
					"drop_y", detail.DropY,
					"send_revision", detail.SendRevision,
					"conflict_revision", detail.ConflictRevision,
					"blocked_revision", detail.BlockedRevision,
					"receipt_seen", detail.ReceiptSeen,
					"receipt_success", detail.ReceiptSuccess,
					"action", "authoritative_session_rebuild")
			}
			return true
		}
	}
	if b.inventory != nil {
		if detail, required := b.inventory.RecoveryDetail(); required {
			b.sessionRecoveryReason = "inventory_reconcile:" + detail.Reason
			if b.log != nil {
				b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
					"reason", "inventory_coordinate_conflict",
					"detail", detail.Reason,
					"incoming_item_id", detail.IncomingItemID,
					"occupant_item_id", detail.OccupantItemID,
					"occupant_count", detail.OccupantCount,
					"room", detail.Room, "x", detail.X, "y", detail.Y,
					"genre", detail.IncomingTemplate.Genre,
					"item_detail", detail.IncomingTemplate.Detail,
					"particular", detail.IncomingTemplate.Particular,
					"item_level", detail.IncomingTemplate.Level,
					"inventory_revision", detail.Revision,
					"action", "authoritative_session_rebuild")
			}
			return true
		}
	}
	if b.equipper != nil {
		if detail, required := b.equipper.RecoveryDetail(); required {
			b.sessionRecoveryReason = "equip_reconcile:" + gsitem.SlotName(detail.Slot) + ":" + detail.Reason
			if b.log != nil {
				b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
					"reason", detail.Reason,
					"operation", "equipment_switch",
					"item_id", detail.ItemID,
					"replaces_item_id", detail.ReplacedItemID,
					"slot", gsitem.SlotName(detail.Slot),
					"pick_room", detail.PickRoom,
					"pick_x", detail.PickX,
					"pick_y", detail.PickY,
					"send_revision", detail.SendRevision,
					"conflict_revision", detail.ConflictRevision,
					"blocked_revision", detail.BlockedRevision,
					"action", "authoritative_session_rebuild")
			}
			return true
		}
	}
	if b.forge != nil {
		if detail, required := b.forge.RecoveryDetail(); required {
			b.sessionRecoveryReason = "forge_switch_reconcile:" + detail.Phase + ":" + detail.Reason
			if b.log != nil {
				b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
					"reason", detail.Reason,
					"phase", detail.Phase,
					"slot", gsitem.SlotName(detail.Slot),
					"old_item_id", detail.OldID,
					"new_item_id", detail.NewID,
					"pick_room", detail.PickRoom,
					"pick_x", detail.PickX,
					"pick_y", detail.PickY,
					"send_revision", detail.SendRevision,
					"terminal_deadline", detail.TerminalDeadline,
					"inventory_revision", detail.InventoryRevision,
					"result_seen", detail.ResultSeen,
					"result_success", detail.ResultSuccess,
					"result_reconciled", detail.ResultReconciled,
					"terminal_seen", detail.TerminalSeen,
					"generation", detail.Generation,
					"action", "authoritative_session_rebuild")
			}
			return true
		}
	}
	return false
}

func (b *Bot) requestSessionRecovery(id TaskID, context TaskRecoveryContext) {
	if b == nil || b.sessionRecoveryReason != "" {
		return
	}
	b.sessionRecoveryReason = "task_watchdog:" + string(id)
	if b.log != nil {
		b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
			"task_id", id,
			"generation", context.State.Generation,
			"status", context.State.Status,
			"timeout_seconds", int(context.Timeout.Seconds()),
			"waiting_since", formatTaskTime(context.State.WaitingSince),
			"pending_operation", context.State.PendingOperation,
			"receipt", context.State.Receipt,
			"result", context.State.Result,
			"lease_owner", taskLeaseSummary(context.State))
	}
}

func (b *Bot) requestTaskFatalRecovery(id TaskID, state TaskRuntimeState) {
	if b == nil || b.sessionRecoveryReason != "" {
		return
	}
	reason := "task_callback_panic"
	prefix := "task_panic:"
	if state.TriggerReason == "watchdog_session_recovery" {
		reason = "task_watchdog_reconnect"
		prefix = "task_watchdog:"
	}
	b.sessionRecoveryReason = prefix + string(id)
	if b.log != nil {
		b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
			"reason", reason,
			"task_id", id,
			"generation", state.Generation,
			"status", state.Status,
			"trigger_reason", state.TriggerReason,
			"block_reason", state.BlockReason,
			"pending_operation", state.PendingOperation,
			"receipt", state.Receipt,
			"lease_owner", taskLeaseSummary(state))
	}
}

func (b *Bot) requestCriticalSnapshotRecovery(snapshot ServerSnapshot, now time.Time) bool {
	if b == nil || b.sessionRecoveryReason != "" || !b.loginReady || b.loginReadyAt.IsZero() ||
		now.Before(b.loginReadyAt.Add(loginCriticalSnapshotDeadline)) {
		return false
	}
	characterKnown := snapshot.Known(SnapshotCharacter)
	worldKnown := snapshot.Known(SnapshotWorld)
	if characterKnown && worldKnown {
		b.loginSelfRepairs = 0
		b.loginSelfRepairAt = time.Time{}
		return false
	}
	// SỬA TẠI CHỖ trước, dựng lại phiên sau.
	//
	// Cả hai cờ này hỏng vì cùng MỘT nguyên nhân: World.hasSelf còn false.
	// Character.Meta.Known đòi PositionKnown, mà PositionKnown lấy từ
	// SnapshotHeader().SelfKnown; SnapshotWorld thì là PositionKnown &&
	// SafeZoneKnown. Vì thế "missing=character,world" gần như luôn là MỘT lỗi,
	// không phải hai — và nó là lỗi MẤT GÓI: s2c_synccurplayer đã tới (nên
	// selfID khác 0) nhưng gói đồng bộ NPC của chính mình thì không.
	//
	// Đo trên phase16 (19/08/2026): 94/105 lần dựng lại phiên mang đúng lý do
	// login_snapshot_timeout:character,world, và cả 94 lần đều
	// character_known=false world_known=false — không một lần nào chỉ thiếu một
	// vế. Cũng trên log đó, elapsed_seconds trải từ 129 tới 480 giây trong khi
	// hạn là 60, tức phiên nằm im rất lâu trước khi ai đó nhận ra.
	//
	// Dựng lại phiên chữa được lỗi này, nhưng bằng cách đắt nhất có thể: một
	// lượt Bishop cộng một lượt vào GameServer cho mỗi lần, và 94 lượt như vậy
	// đổ vào đúng cái bão đăng nhập đang đo. Xin lại đúng một gói NPC rẻ hơn
	// hàng trăm lần và chữa đúng chỗ hỏng. World.SelfID() vẫn trả về id kể cả
	// khi hasSelf còn false, nên yêu cầu này luôn dựng được.
	if b.repairMissingSelfSnapshot(now) {
		return false
	}
	missing := "character"
	if characterKnown {
		missing = "world"
	} else if !worldKnown {
		missing = "character,world"
	}
	b.sessionRecoveryReason = "login_snapshot_timeout:" + missing
	if b.log != nil {
		b.log.Error("BOT_SESSION_RECOVERY_REQUESTED",
			"reason", "critical_login_snapshot_timeout",
			"missing", missing,
			"generation", snapshot.Generation,
			"character_known", characterKnown,
			"world_known", worldKnown,
			"self_repairs", b.loginSelfRepairs,
			"elapsed_seconds", int(now.Sub(b.loginReadyAt).Seconds()))
	}
	return true
}

// repairMissingSelfSnapshot xin lại ảnh chụp NPC của chính nhân vật.
//
// Trả về true khi đã xin (hoặc đang trong giãn cách của một lần xin trước), tức
// người gọi phải CHỜ thêm thay vì dựng lại phiên. Trả về false khi không còn
// đường sửa tại chỗ: chưa biết id của chính mình (s2c_synccurplayer cũng mất,
// lúc đó chỉ dựng lại phiên mới cứu được), hoặc đã xin đủ số lần cho phép.
//
// Bot.loginSelfRepairs và Bot.loginSelfRepairAt đếm số lần đã xin và mốc lần
// gần nhất; cả hai chỉ có nghĩa ở đây.
func (b *Bot) repairMissingSelfSnapshot(now time.Time) bool {
	if b == nil || b.world == nil || b.send == nil {
		return false
	}
	id := b.world.SelfID()
	if id == 0 {
		return false
	}
	if b.loginSelfRepairs >= loginSelfRepairAttempts {
		return false
	}
	if !b.loginSelfRepairAt.IsZero() && now.Before(b.loginSelfRepairAt.Add(loginSelfRepairInterval)) {
		return true
	}
	if err := b.send.Send(buildRequestNpc(id)); err != nil {
		if SendThrottled(err) {
			// Làn gói đầy là chuyện tạm; đừng tính vào hạn ngạch thử lại và cũng
			// đừng leo thang lên dựng lại phiên vì nó.
			b.loginSelfRepairAt = now
			return true
		}
		if b.log != nil {
			b.log.Error("LOGIN_SELF_SNAPSHOT_REPAIR_FAIL", "npc_id", id, "error", err)
		}
		return false
	}
	b.loginSelfRepairs++
	b.loginSelfRepairAt = now
	if b.log != nil {
		b.log.Event("LOGIN_SELF_SNAPSHOT_REPAIR_SENT", "npc_id", id,
			"attempt", b.loginSelfRepairs, "limit", loginSelfRepairAttempts,
			"elapsed_seconds", int(now.Sub(b.loginReadyAt).Seconds()))
	}
	return true
}

// TakeSessionRecoveryRequest lets the connection supervisor rebuild every FSM
// from fresh login snapshots after a mutating workflow exceeds its hard limit.
func (b *Bot) TakeSessionRecoveryRequest() (string, bool) {
	if b == nil || b.sessionRecoveryReason == "" {
		return "", false
	}
	reason := b.sessionRecoveryReason
	b.sessionRecoveryReason = ""
	if b.log != nil {
		b.log.Event("BOT_SESSION_RECOVERY_TAKEN", "reason", reason,
			"action", "connection_supervisor_rebuild")
	}
	return reason, true
}

func (b *Bot) stableSelfPlayerID() uint32 {
	if b == nil {
		return 0
	}
	if b.world != nil {
		if self, known := b.world.Self(); known && self.PlayerID != 0 {
			return self.PlayerID
		}
	}
	if b.team != nil {
		return b.team.selfPlayerID
	}
	return 0
}

func (b *Bot) requestSelfSnapshot(now time.Time, reason string) bool {
	if b == nil || b.send == nil || b.world == nil {
		return false
	}
	if !b.lastMoveSnapshotRequest.IsZero() &&
		now.Before(b.lastMoveSnapshotRequest.Add(moveSnapshotRequestInterval)) {
		return false
	}
	if now.Before(b.moveSnapshotBudgetNextAt) {
		return false
	}
	id := b.world.SelfID()
	if id == 0 {
		return false
	}
	if err := b.send.Send(buildRequestNpc(id)); err != nil {
		if SendThrottled(err) {
			if b.moveSnapshotBudgetBackoff < taskPollInterval {
				b.moveSnapshotBudgetBackoff = taskPollInterval
			} else {
				b.moveSnapshotBudgetBackoff *= 2
				if b.moveSnapshotBudgetBackoff > npcSnapshotBudgetMaxBackoff {
					b.moveSnapshotBudgetBackoff = npcSnapshotBudgetMaxBackoff
				}
			}
			b.moveSnapshotBudgetNextAt = now.Add(b.moveSnapshotBudgetBackoff)
		} else {
			b.log.Error("SELF_FULL_SYNC_REQUEST_FAIL", "npc_id", id, "reason", reason, "error", err)
		}
		return false
	}
	b.moveSnapshotBudgetBackoff = 0
	b.moveSnapshotBudgetNextAt = time.Time{}
	b.lastMoveSnapshotRequest = now
	b.log.Debug("SELF_FULL_SYNC_REQUESTED", "npc_id", id, "reason", reason)
	return true
}

// requestMovingSelfSnapshot asks the server for an authoritative self snapshot
// while a leg is active. Movement sync packets carry only destinations; the
// full NPC snapshot is the source of the actual server position.
func (b *Bot) requestMovingSelfSnapshot(now time.Time) {
	if b == nil || b.mover == nil || !b.mover.Moving() || b.send == nil || b.world == nil {
		return
	}
	self, known := b.world.Self()
	if !known || self.PositionObservedAt.IsZero() ||
		now.Before(self.PositionObservedAt.Add(moveSnapshotStaleAfter)) {
		// old_src KNpc::NormalSync broadcasts the authoritative position to the
		// nearby region. Request explicitly only when that passive stream stalls;
		// otherwise 300 moving bots would add hundreds of redundant GS requests.
		return
	}
	b.requestSelfSnapshot(now, "movement_stale")
}

func (b *Bot) sentPackets() uint64 {
	counter, ok := b.send.(SendCounter)
	if !ok {
		return 0
	}
	return counter.SentPackets()
}

func (b *Bot) markSnapshotActivity(now time.Time) {
	if b == nil || !b.loginReady || b.snapshotLogged ||
		now.After(b.loginReadyAt.Add(loginSnapshotHardDeadline)) {
		return
	}
	b.snapshotQuietAt = now
}

func (b *Bot) shouldLogLoginSnapshot(now time.Time) bool {
	if b == nil || !b.loginReady || b.snapshotLogged {
		return false
	}
	readyAt := b.snapshotQuietAt.Add(b.config.LoginSnapshotSettle)
	deadline := b.loginReadyAt.Add(loginSnapshotHardDeadline)
	if readyAt.After(deadline) {
		readyAt = deadline
	}
	if now.Before(readyAt) {
		return false
	}
	b.snapshotLogged = true
	return true
}

func (b *Bot) requestTeamSnapshot(now time.Time) (bool, error) {
	followerForced := b != nil && b.follower != nil && b.follower.teamRefreshPending()
	mutationForced := b != nil && b.team != nil && b.team.MemberMutationNeedsReconcile(now)
	// Đang trong kỳ nghỉ thì bỏ luôn yêu cầu của Follower — và phải XOÁ cờ, nếu
	// không nó còn nguyên và task vẫn được đánh thức mỗi nhịp. Hết kỳ nghỉ thì
	// xoá cả mốc lẫn bộ đếm để lượt sau đo lại từ đầu.
	if b != nil && !b.teamSnapshotForcedMuteUntil.IsZero() {
		if now.Before(b.teamSnapshotForcedMuteUntil) {
			if followerForced {
				b.follower.clearTeamRefresh()
				followerForced = false
			}
		} else {
			b.teamSnapshotForcedMuteUntil = time.Time{}
			b.teamSnapshotAttempts = 0
		}
	}
	forced := followerForced || mutationForced
	if b == nil || b.team == nil || b.send == nil || !b.loginReady || b.team.SnapshotKnown() && !forced {
		return false, nil
	}
	if forced && !b.teamSnapshotNextAt.IsZero() && now.Before(b.teamSnapshotNextAt) {
		return false, nil
	}
	if !b.teamSnapshotRequestedAt.IsZero() &&
		now.Sub(b.teamSnapshotRequestedAt) < teamSnapshotRetry {
		return false, nil
	}
	npcID := b.character.State().NpcID
	if npcID == 0 {
		return false, nil
	}
	if err := b.send.Send(gsteam.BuildApplyInfo(npcID)); err != nil {
		if SendThrottled(err) {
			return false, err
		}
		b.log.Error("TEAM_SNAPSHOT_REQUEST_FAIL", "npc_id", npcID, "error", err)
		return false, err
	}
	b.teamSnapshotRequestedAt = now
	b.teamSnapshotAttempts++
	if forced {
		if followerForced {
			b.follower.clearTeamRefresh()
		}
		b.advanceTeamSnapshotBackoff(now)
		if followerForced && b.teamSnapshotAttempts >= teamSnapshotForcedGiveUp &&
			b.teamSnapshotForcedMuteUntil.IsZero() {
			b.teamSnapshotForcedMuteUntil = now.Add(teamSnapshotForcedCooloff)
			b.log.Event("TEAM_SNAPSHOT_FORCED_MUTED", "attempts", b.teamSnapshotAttempts,
				"limit", teamSnapshotForcedGiveUp,
				"cooloff_seconds", int(teamSnapshotForcedCooloff.Seconds()),
				"in_team", b.team.InTeam())
		}
	}
	b.log.Event("TEAM_SNAPSHOT_REQUESTED", "npc_id", npcID, "at", now.Unix())
	return true, nil
}

func (b *Bot) advanceTeamSnapshotBackoff(now time.Time) {
	if b == nil {
		return
	}
	next := b.teamSnapshotBackoff
	if next < teamSnapshotForcedMinBackoff {
		next = teamSnapshotForcedMinBackoff
	} else {
		next *= 2
		if next > teamSnapshotForcedMaxBackoff {
			next = teamSnapshotForcedMaxBackoff
		}
	}
	b.teamSnapshotBackoff = next
	b.teamSnapshotNextAt = now.Add(next)
}

func (b *Bot) resetTeamSnapshotBackoff() {
	if b == nil {
		return
	}
	b.teamSnapshotNextAt = time.Time{}
	b.teamSnapshotBackoff = 0
	// Một gói đội thật vừa tới nghĩa là kênh đã thông trở lại: hết nghỉ ngay.
	b.teamSnapshotForcedMuteUntil = time.Time{}
}

func (b *Bot) teamSnapshotSignature() uint64 {
	if b == nil || b.team == nil {
		return 0
	}
	const (
		offset = uint64(1469598103934665603)
		prime  = uint64(1099511628211)
	)
	hash := offset
	mix := func(value uint64) {
		hash ^= value
		hash *= prime
	}
	if b.team.SnapshotKnown() {
		mix(1)
	}
	mix(uint64(b.team.teamID))
	mix(uint64(b.team.leaderID))
	mix(uint64(len(b.team.members)))
	for _, member := range b.team.members {
		mix(uint64(member.PlayerID))
		mix(uint64(member.Level))
		if member.Online {
			mix(1)
		}
		mix(uint64(member.MapID))
		for index := 0; index < len(member.Name); index++ {
			mix(uint64(member.Name[index]))
		}
	}
	return hash
}

func (b *Bot) shouldAssumeSoloTeamSnapshot(now time.Time) bool {
	if b == nil || b.team == nil || b.team.SnapshotKnown() ||
		b.follower != nil && b.follower.teamRefreshPending() ||
		b.teamSnapshotAttempts < teamSnapshotMaxAttempts || b.teamSnapshotRequestedAt.IsZero() ||
		now.Before(b.teamSnapshotRequestedAt.Add(teamSnapshotRetry)) {
		return false
	}
	return b.team.canAssumeNoTeamSnapshot(now)
}

func (b *Bot) assumeSoloTeamSnapshot(now time.Time) bool {
	if !b.shouldAssumeSoloTeamSnapshot(now) || !b.team.assumeNoTeamSnapshot(now) {
		return false
	}
	b.teamSnapshotRequestedAt = time.Time{}
	b.teamSnapshotAttempts = 0
	b.resetTeamSnapshotBackoff()
	return true
}

func (b *Bot) tryStartPendingShellTrade(snapshot botTaskSnapshot, now time.Time) bool {
	if b == nil || b.trader == nil || !b.trader.PendingRequest() || !snapshot.World.SafeMap ||
		!snapshot.Team.Known || b.items.active != itemWorkflowNone {
		return false
	}
	if !b.trader.StartPendingRequest(now) {
		return false
	}
	b.activateItemWorkflow(itemWorkflowShellTrade, now, "direction", "incoming")
	return true
}

// tickItemWorkflows chạy tối đa một workflow giữ túi đồ. Forge được hỏi trước
// auto-equip để bảo toàn cường hóa; các luồng còn lại dừng đường đi cũ trong
// lúc chờ GeneralProcess/kết quả vật phẩm.
const dailyResourceProjection uint32 = 22500

type taskDefinition struct {
	kind         itemWorkflowKind
	capabilities []taskCapability
	tryStart     func(*Bot, botTaskSnapshot, time.Time) (taskDisposition, string)
}

type taskDisposition uint8

const (
	taskDefer taskDisposition = iota
	taskSkip
	taskStart
)

func (task taskDefinition) enabled(config Config) bool {
	for _, capability := range task.capabilities {
		if config.allowsTask(capability) {
			return true
		}
	}
	return false
}

// periodicTaskPriority is the code-owned ordering for snapshot-derived item
// work. The scheduler adapters use the same character-state policy; no ENV key
// can admit, suppress, or reorder these workflows.
var periodicTaskPriority = []taskDefinition{
	{itemWorkflowCraftEquipment, []taskCapability{taskCapabilityCraftEquipment}, (*Bot).tryStartCraftEquipment},
	{itemWorkflowForge, []taskCapability{
		taskCapabilityForge, taskCapabilityCrystalExchange, taskCapabilityEnhanceTransfer,
	}, (*Bot).tryStartForge},
	{itemWorkflowEquip, []taskCapability{taskCapabilityAutoEquip}, (*Bot).tryStartEquip},
	{itemWorkflowCraftShell, []taskCapability{taskCapabilityCraftShell}, (*Bot).tryStartCraftShell},
	{itemWorkflowShellTrade, []taskCapability{taskCapabilityShellTrade}, (*Bot).tryStartShellTrade},
	{itemWorkflowDailyResource, []taskCapability{taskCapabilityDailyResource}, (*Bot).tryStartDailyResource},
	{itemWorkflowRepair, []taskCapability{taskCapabilityRepair}, (*Bot).tryStartRepair},
	// Phi phong nằm CUỐI: chỉ khi chế đồ, cường hoá, mặc đồ và sửa đồ của vòng
	// này đã xử lý xong thì mới xin mở lượt mua phi phong. Xem mantle_auto.go.
	{itemWorkflowMantle, []taskCapability{taskCapabilityMantle}, (*Bot).tryStartMantle},
}

func (b *Bot) tickItemWorkflowCycle(snapshot botTaskSnapshot, now time.Time) bool {
	if b == nil || b.items == nil {
		return false
	}
	wasActive := b.items.cycle
	if !b.items.ensureCycle(now, snapshot.World.SafeMap) {
		return false
	}
	if !wasActive {
		b.log.Event("ITEM_WORKFLOW_CYCLE_STARTED",
			"level", snapshot.Character.Level,
			"gather_point", snapshot.Character.GatherPoint,
			"make_point", snapshot.Character.MakePoint,
			"inventory_items", len(snapshot.Items),
			"team_members", len(snapshot.Team.MemberNames),
			"kin_members", len(snapshot.Organization.KinMembers),
			"tong_kins", len(snapshot.Organization.TongKins),
			"capabilities", snapshot.TaskCapabilities)
	}
	if b.items.active != itemWorkflowNone {
		return b.tickActiveItemWorkflow(now)
	}

	deferred := false
	for _, task := range periodicTaskPriority {
		if b.items.wasAttempted(task.kind) {
			continue
		}
		if !task.enabled(b.config) {
			b.skipItemWorkflow(task.kind, "disabled_by_capability")
			continue
		}
		disposition, reason := task.tryStart(b, snapshot, now)
		switch disposition {
		case taskStart:
			return true
		case taskDefer:
			// Unknown data postpones only this task. Lower-priority work may
			// still be fully decidable from the same login snapshot.
			if !deferred && b.items.deferTask(task.kind, reason) {
				b.log.Event("ITEM_WORKFLOW_DEFERRED", "workflow", task.kind.String(), "reason", reason)
			}
			deferred = true
			continue
		default:
			b.skipItemWorkflow(task.kind, reason)
		}
	}
	if deferred {
		// Keep the cycle open so deferred tasks are reconsidered as soon as
		// their missing snapshot arrives; do not apply the three-hour delay.
		return false
	}

	b.items.finishCycle(now)
	b.log.Event("ITEM_WORKFLOW_CYCLE_FINISHED",
		"next_seconds", int(b.config.ItemWorkflowInterval.Seconds()))
	return false
}

func (b *Bot) tryStartCraftEquipment(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if !snapshot.LifeSkill.Known {
		return taskDefer, "life_skill_snapshot_unknown"
	}
	if !snapshot.Character.HasCurPlayer || !snapshot.Character.HasLevel {
		return taskDefer, "character_requirements_unknown"
	}
	if !snapshot.Character.HasGatherPoint || !snapshot.Character.HasMakePoint {
		return taskDefer, "life_points_unknown"
	}
	if snapshot.Character.Faction == 0 || snapshot.Character.Route == 0 {
		return taskSkip, "faction_or_route_missing"
	}
	bonus := uint32(0)
	if !b.items.wasAttempted(itemWorkflowDailyResource) && b.daily != nil && b.daily.CanReceive() {
		bonus = dailyResourceProjection
	}
	readiness := b.crafter.equipmentReadiness(bonus)
	if readiness.needsDaily && !b.items.wasAttempted(itemWorkflowDailyResource) &&
		b.daily != nil && b.daily.CanReceive() {
		b.items.setResourceTarget(itemWorkflowCraftEquipment)
		b.activateItemWorkflow(itemWorkflowCraftResource, now,
			"recipe", readiness.recipe.ID, "reason", readiness.reason)
		b.daily.Tick(now)
		return taskStart, ""
	}
	if !readiness.ready {
		if craftReadinessUnknown(readiness.reason) {
			return taskDefer, readiness.reason
		}
		return taskSkip, readiness.reason
	}
	if err := b.crafter.QueueEquipment(b.config.CraftCount); err != nil {
		b.log.Error("ITEM_WORKFLOW_QUEUE_FAILED", "workflow", "craft_equipment", "error", err)
		return taskSkip, "queue_failed"
	}
	b.activateItemWorkflow(itemWorkflowCraftEquipment, now,
		"recipe", readiness.recipe.ID, "count", b.config.CraftCount)
	return taskStart, ""
}

func (b *Bot) tryStartForge(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	// [REQ16_HOURLY_CHAIN 2026-09-05] Luật bất biến: DU LONG XONG → CHECK HÀNH
	// TRANG → CƯỜNG HÓA. Forge (cường hóa + đổi phi phong sau cường hóa) không
	// được bắt đầu khi (1) Du Long của ngày chưa xong, hoặc (2) chưa có lượt
	// check hành trang còn hạn trong chu kỳ 3 tiếng. Trả defer để lượt được thử
	// lại ngay khi chuỗi mở (không nhảy sang chu kỳ 3 tiếng kế tiếp); lý do
	// không đổi thì deferTask tự tiết chế, không spam log.
	//
	// Lượt cường hóa ĐANG DỞ không đi qua đây (active workflow) nên "một món đã
	// đập là phải làm cho xong" vẫn nguyên vẹn.
	if reason := b.hourlyChainBlocked(now); reason != "" {
		return taskDefer, "hourly_chain_blocked:" + reason
	}
	if b.forge == nil || !b.forge.CanStart(now) {
		if !snapshot.Character.HasLevel {
			return taskDefer, "character_level_unknown"
		}
		return taskSkip, "no_replacement_or_matrix_action"
	}
	b.activateItemWorkflow(itemWorkflowForge, now)
	b.forge.Tick(now)
	return taskStart, ""
}

func (b *Bot) tryStartEquip(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if !snapshot.Character.HasLevel {
		return taskDefer, "character_level_unknown"
	}
	if b.equipper == nil {
		return taskSkip, "controller_unavailable"
	}
	b.equipper.Tick(now)
	if !b.equipper.Active() && !b.equipper.Queued() {
		return taskSkip, "no_wearable_upgrade"
	}
	b.activateItemWorkflow(itemWorkflowEquip, now)
	return taskStart, ""
}

func (b *Bot) tryStartCraftShell(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if !snapshot.LifeSkill.Known {
		return taskDefer, "life_skill_snapshot_unknown"
	}
	if !snapshot.Character.HasGatherPoint || !snapshot.Character.HasMakePoint {
		return taskDefer, "life_points_unknown"
	}
	if snapshot.Inventory.UnboundSoulStones == 0 {
		return taskSkip, "no_unbound_soul_stones"
	}
	recipe, ok := b.crafter.preferredShellRecipe()
	if !ok {
		return taskSkip, "shell_recipe_data_missing"
	}
	readiness := b.crafter.shellReadiness(recipe.ID)
	if readiness.reason == "life_points_insufficient" &&
		!b.items.wasAttempted(itemWorkflowDailyResource) && b.daily != nil && b.daily.CanReceive() &&
		hasProjectedLifePoints(snapshot.Character, readiness.recipe, dailyResourceProjection) {
		b.items.setResourceTarget(itemWorkflowCraftShell)
		b.activateItemWorkflow(itemWorkflowCraftResource, now,
			"recipe", readiness.recipe.ID, "reason", "daily_resource_required_for_shell")
		b.daily.Tick(now)
		return taskStart, ""
	}
	if !readiness.ready {
		if craftReadinessUnknown(readiness.reason) {
			return taskDefer, readiness.reason
		}
		return taskSkip, readiness.reason
	}
	if err := b.crafter.QueueShell(recipe.ID, b.config.ShellCraftCount); err != nil {
		b.log.Error("ITEM_WORKFLOW_QUEUE_FAILED", "workflow", "craft_shell", "error", err)
		return taskSkip, "queue_failed"
	}
	b.activateItemWorkflow(itemWorkflowCraftShell, now,
		"recipe", recipe.ID, "count", b.config.ShellCraftCount)
	return taskStart, ""
}

func (b *Bot) tryStartShellTrade(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if !snapshot.Team.Known {
		return taskDefer, "team_snapshot_unknown"
	}
	if snapshot.Inventory.UnboundShells == 0 {
		return taskSkip, "no_unbound_shell_transfer"
	}
	if b.trader == nil || !b.trader.CanStartMemberTransfer() {
		return taskSkip, "shell_transfer_unavailable"
	}
	b.activateItemWorkflow(itemWorkflowShellTrade, now)
	b.trader.Tick(now)
	return taskStart, ""
}

func (b *Bot) tryStartDailyResource(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Team.Known {
		return taskDefer, "team_snapshot_unknown"
	}
	if b.daily == nil || !b.daily.CanRequest() {
		return taskSkip, "daily_not_required_or_unavailable"
	}
	b.activateItemWorkflow(itemWorkflowDailyResource, now)
	b.daily.Tick(now)
	return taskStart, ""
}

func (b *Bot) tryStartRepair(snapshot botTaskSnapshot, now time.Time) (taskDisposition, string) {
	if !snapshot.Inventory.Known {
		return taskDefer, "inventory_snapshot_unknown"
	}
	if snapshot.Inventory.DamagedWornItems == 0 {
		return taskSkip, "no_damaged_equipment"
	}
	if b.repairer == nil || !b.repairer.HasDamagedEquipment() {
		return taskSkip, "repair_unavailable"
	}
	b.activateItemWorkflow(itemWorkflowRepair, now)
	b.repairer.Tick(now)
	return taskStart, ""
}

func craftReadinessUnknown(reason string) bool {
	return reason == "character_requirements_unknown" || reason == "life_points_unknown"
}

func hasProjectedLifePoints(state gschar.State, recipe CraftRecipe, bonus uint32) bool {
	return uint64(state.GatherPoint)+uint64(bonus) >= uint64(recipe.GatherCost) &&
		uint64(state.MakePoint)+uint64(bonus) >= uint64(recipe.MakeCost)
}

func (b *Bot) tickActiveItemWorkflow(now time.Time) bool {
	if b == nil || b.items == nil || b.items.active == itemWorkflowNone {
		return false
	}
	kind := b.items.active
	b.holdStillForItems(now, kind.String())
	complete := false
	switch kind {
	case itemWorkflowCraftResource:
		if b.daily == nil {
			complete = true
		} else {
			b.daily.Tick(now)
			// Receipt/ledger confirmation can arrive before the character-point
			// sync packet. Keep the prerequisite lane until its actual consumer is
			// ready, or until the bounded sync window expires.
			complete = b.resourcePrerequisiteReady(b.items.resourceTarget) ||
				!b.daily.Active() && now.Sub(b.items.activeSince) >= b.config.AdminRequestWait
		}
	case itemWorkflowCraftEquipment, itemWorkflowCraftShell:
		if b.crafter == nil {
			complete = true
		} else {
			b.crafter.Tick(now)
			complete = !b.crafter.Busy()
		}
	case itemWorkflowForge:
		if b.forge == nil {
			complete = true
		} else {
			b.forge.Tick(now)
			complete = !b.forge.Active() && !b.forge.CanStart(now)
		}
	case itemWorkflowEquip:
		if b.equipper == nil {
			complete = true
		} else {
			b.equipper.Tick(now)
			complete = !b.equipper.Active() && !b.equipper.Queued()
		}
	case itemWorkflowShellTrade:
		if b.trader == nil {
			complete = true
		} else {
			b.trader.Tick(now)
			complete = !b.trader.Active() && !b.trader.CanStartMemberTransfer()
		}
	case itemWorkflowDailyResource:
		if b.daily == nil {
			complete = true
		} else {
			b.daily.Tick(now)
			complete = b.daily.Done() || !b.daily.Active() && !b.daily.CanRequest()
		}
	case itemWorkflowRepair:
		if b.repairer == nil {
			complete = true
		} else {
			b.repairer.Tick(now)
			complete = !b.repairer.Active() && !b.repairer.HasDamagedEquipment()
		}
	}
	if complete {
		finished := b.items.completeActive()
		b.log.Event("ITEM_WORKFLOW_FINISHED", "workflow", finished.String())
	}
	return true
}

func (b *Bot) resourcePrerequisiteReady(target itemWorkflowKind) bool {
	if b == nil || b.crafter == nil {
		return false
	}
	switch target {
	case itemWorkflowCraftShell:
		recipe, ok := b.crafter.preferredShellRecipe()
		return ok && b.crafter.shellReadiness(recipe.ID).ready
	case itemWorkflowCraftEquipment, itemWorkflowNone:
		return b.crafter.equipmentReadiness(0).ready
	default:
		return false
	}
}

func (b *Bot) tickUnplannedItemFlight(now time.Time) bool {
	if b == nil || !b.itemWorkflowInFlight() {
		return false
	}
	switch {
	case b.forge != nil && b.forge.Active():
		b.holdStillForItems(now, "forge")
		b.forge.Tick(now)
	case b.repairer != nil && b.repairer.Active():
		b.holdStillForItems(now, "repair")
		b.repairer.Tick(now)
	case b.crafter != nil && b.crafter.InFlight():
		b.holdStillForItems(now, "craft")
		b.crafter.Tick(now)
	case b.trader != nil && b.trader.Active():
		b.holdStillForItems(now, "shell_trade")
		b.trader.Tick(now)
	case b.equipper != nil && b.equipper.Active():
		b.holdStillForItems(now, "equip")
		b.equipper.Tick(now)
	case b.daily != nil && b.daily.Active():
		b.holdStillForItems(now, "daily_resource")
		b.daily.Tick(now)
	default:
		return false
	}
	return true
}

func (b *Bot) activateItemWorkflow(kind itemWorkflowKind, now time.Time, fields ...any) {
	b.items.activate(kind, now)
	fields = append([]any{"workflow", kind.String()}, fields...)
	b.log.Event("ITEM_WORKFLOW_ACTIVATED", fields...)
	b.holdStillForItems(now, kind.String())
}

func (b *Bot) skipItemWorkflow(kind itemWorkflowKind, reason string) {
	b.items.skip(kind)
	b.log.Event("ITEM_WORKFLOW_SKIPPED", "workflow", kind.String(), "reason", reason)
}

// recoverOverdueItemLease trả lại khoá túi đồ khi bộ điều khiển đang giữ nó đã
// ngừng tiến triển hẳn.
//
// WarnIfOverdue chỉ kêu chứ không đụng vào quyền sở hữu, và đó là đúng: nhả khoá
// từ bên ngoài sẽ để hai luồng cùng sửa túi đồ. Nhưng chỉ kêu thôi thì không đủ —
// đo trên log 18/08/2026, bảy nhân vật kêu đủ bốn nhịp 360/720/1080/1440 giây rồi
// vẫn nằm im tới hết phiên. Ở đây watchdog đi qua chính bộ điều khiển sở hữu để
// nó tự dọn máy trạng thái rồi mới nhả.
//
// Ngưỡng lấy GẤP ĐÔI mốc cảnh báo (720 giây, tức 6 lần ActionTimeout): đủ xa để
// không bao giờ cắt ngang một giao dịch chậm-nhưng-còn-sống, và vẫn cứu được con
// bot trong vòng một phần tư thời gian nó từng nằm chết.
func (b *Bot) recoverOverdueItemLease(now time.Time, threshold time.Duration) {
	if b == nil || b.arbiter == nil || b.forge == nil || threshold <= 0 {
		return
	}
	since := b.arbiter.Since()
	if since.IsZero() || now.Sub(since) < 2*threshold {
		return
	}
	if b.arbiter.Owner() != forgeOwner {
		return
	}
	if b.forge.AbandonOverdue(now, "item_lease_watchdog") {
		b.log.Event("ITEM_ARBITER_RECOVERED", "owner", forgeOwner,
			"held_seconds", int(now.Sub(since).Seconds()))
	}
}

func (b *Bot) itemWorkflowSafeMap() bool {
	return b != nil && b.world != nil && len(hangoutSpotsFor(b.world.MapTemplateID())) != 0
}

func (b *Bot) itemWorkflowInFlight() bool {
	if b == nil {
		return false
	}
	arbiterBusy := b.arbiter != nil && b.arbiter.Busy() && b.arbiter.Owner() != "equipper"
	return arbiterBusy ||
		b.forge != nil && (b.forge.InFlight() || b.forge.AwaitingSnapshot()) ||
		b.repairer != nil && b.repairer.InFlight() ||
		b.crafter != nil && b.crafter.InFlight() ||
		b.trader != nil && (b.trader.InFlight() || b.trader.AwaitingSnapshot()) ||
		b.equipper != nil && b.equipper.Active() ||
		b.daily != nil && (b.daily.InFlight() || b.daily.AwaitingSnapshot())
}

func (b *Bot) itemWorkflowClaimsLane() bool {
	return b != nil && (b.items != nil && b.items.claimsLane() || b.itemWorkflowInFlight())
}

func (b *Bot) schedulerTransactionInFlight() (bool, TaskID) {
	if b == nil || b.scheduler == nil {
		return false, ""
	}
	leases := b.scheduler.Leases()
	for _, lease := range []TaskLease{leases.ActionLease, leases.DialogLease} {
		if lease.Held() {
			return true, lease.Owner
		}
	}
	return false, ""
}

func (b *Bot) schedulerAtomicTransactionInFlight() (bool, TaskID) {
	if b == nil || b.scheduler == nil {
		return false, ""
	}
	leases := b.scheduler.Leases()
	for _, lease := range []TaskLease{leases.ItemLease, leases.DialogLease} {
		if lease.Held() {
			return true, lease.Owner
		}
	}
	return false, ""
}

func (b *Bot) itemWorkflowOwner() string {
	if b == nil {
		return ""
	}
	if b.arbiter != nil && b.arbiter.Owner() != "" {
		return b.arbiter.Owner()
	}
	if b.items != nil && b.items.active != itemWorkflowNone {
		return b.items.active.String()
	}
	switch {
	case b.forge != nil && b.forge.Active():
		return "forge"
	case b.repairer != nil && b.repairer.Active():
		return "repair"
	case b.crafter != nil && (b.crafter.InFlight() || b.crafter.Active()):
		return "craft"
	case b.trader != nil && b.trader.Active():
		return "shell_trade"
	case b.equipper != nil && b.equipper.Active():
		return "equip"
	case b.daily != nil && b.daily.Active():
		return "daily_resource"
	default:
		return ""
	}
}

func (b *Bot) holdStillForItems(now time.Time, owner string) {
	if b.itemStationary {
		return
	}
	b.itemStationary = true
	b.mover.ResetMovement(now, "item_workflow_"+owner)
}

func (b *Bot) releaseNormalTeamBinding() {
	if b == nil || b.team == nil || !b.normalTeamBinding.Valid() {
		return
	}
	if b.team.ReleaseBinding(b.normalTeamBinding) {
		b.normalTeamBinding = TeamBindingToken{}
	}
}

// Close tắt nhịp tim khi phiên game kết thúc, thu hẹp khoảng thời gian mà một
// yêu cầu cũ còn có thể được GameServer chấp nhận.
func (b *Bot) Close(now time.Time) {
	b.closeSession(now, false)
}

// CloseForGameServerExchange đóng phiên mà GIỮ NGUYÊN nhịp tim.
//
// Bàn giao GameServer không phải là "nhân vật rời game": nhân vật vẫn ở trong
// thế giới, chỉ đổi tiến trình phục vụ, và một phiên mới cho đúng vai đó đang
// được mở ngay lập tức. Xoá nhịp tim ở đây làm hai việc sai cùng lúc:
//
//   - Thẻ Admin đếm số bot online từ bot_online.tsv, nên mỗi lần bàn giao là
//     một lần con số tụt xuống rồi lại lên — đúng câu hỏi của vận hành ở mục 2
//     ("khi chuyển gs nó đâu có ảnh hưởng tới phần Số lượng bot đang online").
//   - Phiên CŨ đóng có thể chạy SAU khi phiên MỚI đã kịp ghi nhịp tim. Khi đó
//     lệnh xoá của phiên đã chết xoá mất bản ghi của phiên đang sống, và nhân
//     vật biến mất khỏi danh sách online cho tới nhịp ghi kế tiếp.
//
// Hàng rào bảo mật KHÔNG bị nới: flushHeartbeatLocked đã tự bỏ mọi bản ghi cũ
// hơn 2*heartbeatInterval (10 giây), nên một lần bàn giao hỏng vẫn tự rụng khỏi
// danh sách đúng như trước. MarkOffline chỉ là đường tắt cho trường hợp thoát
// hẳn — và trường hợp đó vẫn gọi Close như cũ.
func (b *Bot) CloseForGameServerExchange(now time.Time) {
	b.closeSession(now, true)
}

func (b *Bot) closeSession(now time.Time, retainPresence bool) {
	if b.mantle != nil {
		b.mantle.Close(now)
	}
	ProcessMantleFleet().Unregister(b.role, b.generation)
	if b.chat != nil {
		b.chat.Close(now)
	}
	if b.selfDefense != nil {
		b.selfDefense.teardown(now, "session_close")
	}
	if b.serverClockHub != nil {
		b.serverClockHub.release(b)
	}
	if b.planner != nil {
		b.planner.Close(now)
	}
	b.clearPhase6AuraPending()
	b.releasePhase6AuraDamage()
	b.releasePhase6Engaged()
	b.unregisterPhase6Party(now)
	if b.training != nil {
		b.training.Close(now)
	}
	b.releaseNormalTeamBinding()
	if !retainPresence {
		if b.granter != nil && b.role != "" {
			b.granter.MarkOffline(b.role, now)
		}
		if b.operations != nil && b.role != "" {
			b.operations.MarkOffline(b.role, now)
		}
	}
	b.organizer.Close()
}

// World cho phép nơi gọi đọc trạng thái thế giới, phục vụ log và chẩn đoán.
func (b *Bot) World() *gsworld.World {
	return b.world
}

// CombatSnapshot returns the passive combat reducer independently from the
// maintenance ServerSnapshot graph.
func (b *Bot) CombatSnapshot() gscombat.Snapshot {
	if b == nil || b.combat == nil {
		return gscombat.Snapshot{}
	}
	return b.combat.Snapshot()
}

// SkillSnapshot returns authoritative S2C 217 observations without treating a
// sent add-point request as a local level change.
func (b *Bot) SkillSnapshot() gsskill.Snapshot {
	if b == nil || b.skills == nil {
		return gsskill.Snapshot{}
	}
	return b.skills.Snapshot()
}

// skillPlannerState trả về tên trạng thái của SkillPlanner để ghi BOT_STATS.
func (b *Bot) skillPlannerState() string {
	if b == nil || b.planner == nil {
		return ""
	}
	return string(b.planner.state)
}

func (b *Bot) phase6AuraDiagnostics() (status, reason string) {
	if b == nil || b.scheduler == nil {
		return "UNAVAILABLE", "scheduler_unavailable"
	}
	state, registered := b.scheduler.State(TaskIDFutureAuraSelect)
	if !registered {
		return "UNREGISTERED", "config_disabled"
	}
	reason = state.BlockReason
	if reason == "" {
		reason = state.TriggerReason
	}
	return string(state.Status), reason
}

// SkillPlannerCastSettled implements SkillCombatQuiesce: an allocation reset
// may only start once no cast attempt is in flight and no terminal is pending
// (spec 03 §3.3).
func (b *Bot) SkillPlannerCastSettled() bool {
	if b == nil {
		return true
	}
	if b.phase6CastFSM != nil {
		if _, pending := b.phase6CastFSM.Pending(); pending || b.phase6CastFSM.TerminalPending() {
			return false
		}
	}
	if b.phase6BuffFSM != nil {
		if _, pending := b.phase6BuffFSM.Pending(); pending || b.phase6BuffFSM.TerminalPending() {
			return false
		}
	}
	return true
}

// SkillPlannerSafeZone implements SkillCombatQuiesce: allocation runs only
// inside the safe zone (city / starter village) where PK is disabled.
func (b *Bot) SkillPlannerSafeZone() (bool, bool) {
	if b == nil {
		return false, false
	}
	return b.itemWorkflowSafeMap(), b.seenMapID
}

// SkillPlannerInvalidateAura marks the next aura selection as a new period
// after a verified skill-point allocation. Skill EXP updates must not do this:
// they are frequent during PK and would make hundreds of bots resend aura.
func (b *Bot) SkillPlannerInvalidateAura() {
	if b == nil {
		return
	}
	b.phase6AuraRevision++
	b.phase6AuraUrgentRevision = b.phase6AuraRevision
}

// SkillPlannerRequestRecovery implements the dangerous-failure escape hatch:
// the connection supervisor rebuilds all trackers and FSMs from login state.
func (b *Bot) SkillPlannerRequestRecovery(reason string) {
	if b == nil || b.sessionRecoveryReason != "" {
		return
	}
	b.sessionRecoveryReason = "skill_planner:" + reason
	if b.log != nil {
		b.log.Error("SKILL_ALLOC_RECOVERY_RESULT", "status", "session_reconnect_queued",
			"reason", reason, "outbound", false)
	}
}

// CharacterLifeState returns the authoritative self lifecycle reduced by
// gschar. Revive packets know the transition even though they carry no HP.
func (b *Bot) CharacterLifeState() CharacterLifeState {
	if b == nil || b.character == nil {
		return CharacterLifeUnknown
	}
	state := b.character.State()
	if state.Reviving {
		return CharacterLifeReviving
	}
	if state.HasLife && state.CurrentLife == 0 {
		return CharacterLifeDead
	}
	// [FIX_SELF_DEATH_UNSEEN 2026-09-05] CÁI CHẾT CỦA CHÍNH MÌNH CÓ HAI ĐƯỜNG
	// VỀ, VÀ BOT CHỈ ĐANG NGHE MỘT.
	//
	// Đường đang nghe là ảnh chụp máu của gschar. Trên chiến trường đông người
	// nó tới muộn hoặc không tới — cùng lý do đã ghi ở MEMORY.md về vòng đồng bộ
	// round-robin của region. Khi nó chưa tới, hàm này trả UNKNOWN, và mọi cổng
	// hồi sinh đòi đúng CharacterLifeDead (phase6_shadow.go:153, :280) nên
	// KHÔNG AI xin hồi sinh. Đó là một vòng chờ kín không có đáy, đúng CLAUDE.md
	// §5.3: cổng đóng vì thiếu gói tin, mà thiếu gói tin thì không có mốc nào mở
	// nó ra.
	//
	// Đường thứ hai đã có sẵn trong World và là gói ĐẨY, không phải gói hỏi:
	// applyNpcDeath (gsworld/tracker.go:847) đặt Dead=true từ gói chết của
	// server cho BẤT KỲ thực thể nào trong tầm nhìn, kể cả chính mình. Chính bộ
	// mã này đã tin cờ đó cho người khác — phase6TeamGathered đọc `leader.Dead`
	// để biết đội trưởng đã nằm xuống. Không có lý do gì tin nó cho đội trưởng
	// mà không tin cho chính mình.
	//
	// Hiện tượng vận hành: "Nhân vật ThiênNhận chết mà nằm im tại chỗ một lúc,
	// không thấy về hậu doanh". Log 04/09/2026 khớp: char_id d5908245ecf8 không
	// có một dòng SELF_REVIVE_REQUESTED nào trong cả trận, mà vẫn sinh 315 dòng
	// TONG_KIM_LANE_ADVANCE và 79 dòng MOVE_ARRIVED — bot đang lái một cái xác
	// vì nó không biết mình đã chết. Toàn hạm đội chỉ có 88 lượt hồi sinh trong
	// 11 phút Tống Kim.
	//
	// Chỉ nhận thêm hướng UNKNOWN -> DEAD. Không có chiều ngược lại: cờ Dead của
	// World không bao giờ được dùng để tuyên bố một nhân vật còn sống, vì ảnh
	// chụp máu mới là nguồn chính xác cho việc đó.
	if b.world != nil {
		if self, known := b.world.Self(); known && self.ID != 0 && self.Dead {
			return CharacterLifeDead
		}
	}
	if !state.HasLife {
		return CharacterLifeUnknown
	}
	return CharacterLifeAlive
}

// dialogText trả về dòng văn bản đại diện của hộp thoại, hoặc chuỗi rỗng.
func dialogText(script gsitem.UIScript) string {
	if script.Question != "" {
		return script.Question
	}
	if len(script.Options) > 0 {
		return script.Options[0]
	}
	return ""
}

// hexPreview đổi vài byte đầu thành chuỗi hex để in ra log khi cần đối chiếu
// định dạng với server thật.
func hexPreview(data []byte, limit int) string {
	if len(data) > limit {
		data = data[:limit]
	}
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(data)*2)
	for _, value := range data {
		out = append(out, digits[value>>4], digits[value&0xf])
	}
	return string(out)
}

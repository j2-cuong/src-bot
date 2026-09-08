// Package botbehavior chứa toàn bộ hành vi trong game của bot: nhận tổ đội,
// bám theo đội trưởng, đi lại trong map, lên/xuống ngựa và dùng Càn Khôn Phù.
//
// Nguyên tắc chi phối cả package: GameServer là nút cổ chai của hệ thống, nên
// mọi quyết định ở đây đều nhắm giảm việc cho nó. Cụ thể là ba điều:
//
//  1. Chỉ đọc thụ động những gì server đã broadcast, không bao giờ hỏi thêm.
//  2. Khống chế số lần ĐỔI REGION mỗi phút khi đi lang thang, vì mỗi lần bot
//     bước sang region mới là server phải kích hoạt AI của region đó và 8
//     region kề.
//  3. Một chặng một lệnh, không gửi lặp theo chu kỳ.
package botbehavior

import (
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const BehaviorProfileCharacterStateOnly = "character-state-only"

// BehaviorProfileYoulongRollout là hồ sơ đang chạy: character-state-only cộng
// ĐÚNG hoạt động Mật Thất Du Long. Xem YoulongRolloutConfig.
const BehaviorProfileYoulongRollout = "youlong-rollout"

// BehaviorProfileEventRollout enables the three scheduled activities that are
// implemented end to end, while keeping the Youlong fallback available.
const BehaviorProfileEventRollout = "event-rollout"

// Config gom mọi tham số điều chỉnh hành vi. Tất cả đều sửa được ở một chỗ,
// không rải hằng số trong thân hàm, để siết tải về gần 0 mà không phải sửa code.
type Config struct {
	// Phase 7 stays fail-closed until both the authoritative server clock and at
	// least one validated external schedule are enabled for this deployment.
	Phase7Enabled                   bool
	Phase7ClockEnabled              bool
	Phase7WorldBossEnabled          bool
	Phase7TongKimEnabled            bool
	Phase7QinEnabled                bool
	Phase7BHDEnabled                bool
	Phase7TerritoryEnabled          bool
	Phase7SiegeEnabled              bool
	Phase7AcceptUnscheduledEvidence bool
	Phase7ScheduleFile              string
	Phase7ScheduleTimezone          string
	Phase7ScheduleRevision          string
	Phase7Schedule                  gsactivity.ScheduleConfig
	// TongKimCamp is immutable character catalog data: 1 is Song, 2 is Jin.
	// It is not a behavior switch and cannot be overridden by the client env.
	TongKimCamp uint8
	// Phase7ClockScope identifies one authoritative GS endpoint inside this
	// process. Runtime code supplies it; it is not a user-facing setting.
	Phase7ClockScope              string
	Phase7ClockRefreshInterval    time.Duration
	Phase7ClockStaleAfter         time.Duration
	Phase7ClockDiscontinuityLimit time.Duration

	// The authoritative GS clock is shared by Phase 7 and Phase 8, but its
	// runtime configuration is no longer coupled to a Phase 7 schedule file.
	ServerClockEnabled            bool
	ServerClockTimezone           string
	ServerClockScope              string
	ServerClockRefreshInterval    time.Duration
	ServerClockStaleAfter         time.Duration
	ServerClockDiscontinuityLimit time.Duration

	// Phase 8 mutation gates are independent and fail closed by default.
	Phase8ClockEnabled          bool
	Phase8ClockTimezone         string
	Phase8ShadowEnabled         bool
	Phase8PrestigeDirectEnabled bool
	Phase8PrestigeLedgerReady   bool
	Phase8BuybackDirectEnabled  bool
	Phase8BuybackHooksReady     bool
	Phase8BuybackLedgerReady    bool
	Phase8YoulongEnabled        bool

	// Chat is opt-in so a new build cannot unexpectedly speak on public or
	// private channels before its response policy has been reviewed.
	ChatEnabled bool

	// CombatShadow enables Phase 6 observation and planning only. The remaining
	// combat switches permit specific outbound behavior and stay off by default.
	CombatShadow    bool
	CombatCast      bool
	CombatBuff      bool
	CombatAllocate  bool
	CombatBook      bool
	CombatFormation bool
	CombatViewEquip bool
	// Progression capabilities are safe character-state mutations. They remain
	// independent from combat so the state-only profile can allocate skills,
	// maintain manuals/formations, and select non-damage auras without admitting
	// casts, PK, activities, or combat shadow work.
	ProgressionAllocateEnabled  bool
	ProgressionBookEnabled      bool
	ProgressionFormationEnabled bool
	ProgressionAuraEnabled      bool
	// SkillPointBudgetPerSecond là trần gói cộng điểm toàn tiến trình
	// (spec 08 §7, mặc định 60 gói/giây). Nhỏ hơn 1 thì dùng mặc định.
	SkillPointBudgetPerSecond int
	// Reset starts are staggered independently from the bounded active allocation
	// leases so mass login cannot mutate many skill tables in one frame.
	SkillResetStartsPerSecond float64
	SkillResetStartBurst      int
	// SkillAllocationScope identifies the connected GameServer endpoint. Skill
	// reset admission and point packets are limited per GS, not across unrelated
	// GameServers in the same bot process.
	SkillAllocationScope string
	// Shadow budgets bound passive target planning and post-revive stabilization.
	CombatCandidateCap   int
	CombatProposalTTL    time.Duration
	CombatReviveSettle   time.Duration
	CombatCastTimeout    time.Duration
	CombatCastQuarantine time.Duration
	CombatCastFloor      time.Duration
	CombatCanaryPartyMax int
	// AuraDamageQuota caps the number of damage-aura bots in one process.
	AuraDamageQuota int
	// MaxConcurrentEngaged caps bots holding the fleet combat lease. Multi-shard
	// startup apportions this value before each process creates its local quota.
	// Zero disables this additional cap.
	MaxConcurrentEngaged int
	// Each governor lane has an explicit fail-closed switch. A disabled lane is
	// never inferred from a numeric rate, and runtime normalization must keep its
	// effective rate at zero.
	CombatGovernorEnabled      bool
	ProgressionGovernorEnabled bool
	MovementGovernorEnabled    bool
	DialogGovernorEnabled      bool
	ItemGovernorEnabled        bool
	SnapshotGovernorEnabled    bool
	CombatBudgetPerSecond      float64
	ProgressionBudgetPerSecond float64
	MovementBudgetPerSecond    float64
	DialogBudgetPerSecond      float64
	ItemBudgetPerSecond        float64
	SnapshotBudgetPerSecond    float64
	GovernorBurst              float64
	// PacketsPerSecond and PacketBurst configure the process-wide circuit
	// breaker. Both values must be zero to disable it explicitly.
	PacketsPerSecond int
	PacketBurst      int

	// TeamWhitelist giới hạn chỉ nhận lời mời từ những tên này. Rỗng nghĩa là
	// nhận của tất cả.
	TeamWhitelist []string
	// TeamReplyDelayMin/Max là khoảng trễ ngẫu nhiên trước khi trả lời lời mời.
	// Người thật không bấm đồng ý trong vài mili giây.
	TeamReplyDelayMin time.Duration
	TeamReplyDelayMax time.Duration

	// IdleMin/IdleMax là thời gian nghỉ ngẫu nhiên giữa hai hành trình khi đi
	// lang thang.
	IdleMin time.Duration
	IdleMax time.Duration
	// LegTimeout là thời gian tối đa chờ đi hết một chặng trước khi coi là kẹt.
	LegTimeout time.Duration
	// StuckSamples là số lần đọc vị trí liên tiếp không đổi thì coi như bị chặn.
	StuckSamples int
	// WanderRadius là bán kính MPS chọn đích khi đi lang thang.
	WanderRadius float64
	// MaxNewRegionsPerMinute giới hạn số region MỚI bot được bước vào mỗi phút
	// KHI ĐI LANG THANG. Bám theo đội trưởng không bị chặn bởi ngân sách này.
	MaxNewRegionsPerMinute int
	// ArriveRadius là bán kính MPS coi như đã tới nơi.
	ArriveRadius float64

	// SpreadSpacing điều khiển việc tản ra khỏi điểm hồi sinh ngay sau khi vào game.
	//
	// Mọi nhân vật mới đều xuất hiện ở đúng một toạ độ (playerevent.lua:172 gọi
	// me.NewWorld(24, 1767, 3540)), nên gọi 20 bot lên là 20 nhân vật chồng khít
	// lên nhau. Không có bước này thì chúng đứng nguyên như vậy cho tới lần đi
	// lang thang đầu tiên, mà lần đó còn phải chờ hết IdleMin.
	// SpreadSpacing là khoảng cách MPS giữa hai bot cạnh nhau trong đội hình tản.
	SpreadSpacing float64
	// SpreadSlot là chỗ của bot này trong đội hình, lấy từ STT của nhân vật trong
	// bảng tài khoản.
	//
	// Dùng số thứ tự thay vì toạ độ ngẫu nhiên là có chủ ý: STT liên tục và duy
	// nhất, nên hai bot KHÔNG BAO GIỜ chọn trúng cùng một chỗ. Ngẫu nhiên thì với
	// 20 bot trên một vòng tròn nhỏ, trùng chỗ là chuyện thường.
	//
	// 0 nghĩa là bảng tài khoản không có cột STT; khi đó bot lùi về offset ngẫu
	// nhiên, vẫn hơn là đứng chồng.
	SpreadSlot int
	// SpreadMapSlot is the ordinal among characters assigned to the same home
	// map. Spreader uses this bounded value while SpreadSlot remains the stable
	// fleet-wide identity for workflows that may converge on another map.
	SpreadMapSlot int
	// SpreadReadyTimeout là thời gian chờ biết vị trí của chính mình trước khi bỏ
	// qua bước tản.
	SpreadReadyTimeout time.Duration

	// HangoutSpacing là khoảng cách MPS giữa hai bot cạnh nhau khi tụ tập quanh
	// một NPC tiệm/dịch vụ trong thành thị lúc đi lang thang (xem hangout.go).
	// Dùng chung đội hình lục giác với SpreadSpacing (hexOffset), tách hằng số
	// riêng vì khoảng sân trước một NPC hẹp hơn hẳn khoảng tản lúc mới hồi sinh.
	HangoutSpacing float64

	// MountWait là thời gian chờ server xác nhận lên ngựa trước khi xuất phát.
	MountWait time.Duration

	// FollowDistance là khoảng cách MPS bot cố giữ phía sau đội trưởng.
	FollowDistance float64
	// FollowSpacing là độ lệch ngang tối đa giữa các thành viên, để nhiều bot
	// không chồng lên nhau thành một cột.
	FollowSpacing float64
	// TeamPosition là chỗ của bot này trong tổ đội (1..6), lấy từ bảng tài khoản.
	// Nó quyết định bot đứng lệch sang bên nào khi bám theo đội trưởng. 0 nghĩa
	// là bảng không có cột Nhóm, khi đó độ lệch bốc ngẫu nhiên.
	TeamPosition byte
	// TeamNumber là số tổ đội ổn định trong bảng tài khoản. Nó được dùng làm
	// khóa sổ nhận tinh lực/hoạt lực theo ngày, không dùng TeamID tạm của server.
	TeamNumber uint16
	// HomeMapID/HomeMapName identify this team's idle residence. Account data
	// supplies both values; zero leaves automatic home return disabled.
	HomeMapID   int32
	HomeMapName string
	// FollowRecheck là chu kỳ xem xét lại tình hình đội trưởng. Xem xét không
	// tốn gói tin nào, chỉ khi quyết định thay đổi mới có lệnh gửi đi.
	FollowRecheck time.Duration
	// FollowRepath là khoảng cách MPS đội trưởng phải rời khỏi đích cũ thì bot
	// mới tính lại đường. Đặt thấp quá là spam lệnh, cao quá là bám lệt bệt.
	// Ngưỡng thật được nới rộng theo khoảng cách còn lại, đây là mức sàn.
	FollowRepath float64
	// FollowRepathInterval là khoảng cách tối thiểu giữa hai lần tính lại đường,
	// để đội trưởng chạy loanh quanh cũng không biến thành một tràng lệnh.
	FollowRepathInterval time.Duration
	// LeaderMemory là thời gian còn tin vào vị trí cuối cùng nhìn thấy của đội
	// trưởng sau khi họ ra khỏi tầm nhìn.
	LeaderMemory time.Duration
	// FollowRecallDistance được giữ để tương thích cấu hình cũ nhưng không còn
	// dùng. Cùng map luôn chạy bộ; chỉ khác SubWorld mới được dùng Càn Khôn Phù.
	FollowRecallDistance float64
	// LeaderLostRecall được giữ để tương thích cấu hình cũ. Mất dấu không còn là
	// điều kiện dùng phù; bot xin lại thông tin đội để xác định map chính xác.
	LeaderLostRecall time.Duration
	// FollowRecallMinGap được giữ để tương thích cấu hình cũ. Hàng rào hiện tại
	// mạnh hơn: một lần nhìn thấy đội trưởng CÒN TƯƠI trong World (xem
	// visibleTeamLeader) là cấm dùng phù ở mọi khoảng cách.
	FollowRecallMinGap float64

	// TeleportCooldown là nhịp tối thiểu giữa hai lần dùng phù THÀNH CÔNG. Chỉ
	// để tránh dùng dồn dập, không phải hàng rào của server.
	TeleportCooldown time.Duration
	// TeleportRetryCooldown là thời gian chờ sau một lần dùng phù TRƯỢT. Dài hơn
	// hẳn cooldown thường: trượt nghĩa là có gì đó sai, thử lại ngay chỉ đốt phù.
	TeleportRetryCooldown time.Duration
	// TeleportDialogTimeout là thời gian chờ hộp thoại chọn đồng đội hiện ra
	// sau khi dùng phù. Hộp thoại do script sinh ngay trong lượt xử lý gói dùng
	// đồ, nên chờ lâu là vô ích.
	TeleportDialogTimeout time.Duration
	// TeleportTimeout là thời gian chờ tới nơi sau khi đã chọn đồng đội.
	//
	// Phải đủ để bọc THỜI GIAN NIỆM 10 GIÂY của script: khi nhân vật đang ở
	// trạng thái chiến đấu, qiankunfu.lua không dịch chuyển ngay mà chạy
	// GeneralProcess 10 giây. Đặt ngắn hơn con số đó là bot bỏ cuộc đúng lúc
	// server sắp chuyển nó đi.
	TeleportTimeout time.Duration

	// OnboardFaction là môn phái muốn gia nhập (1..12), 0 nghĩa là không cấu
	// hình và bỏ qua toàn bộ phần này. Giá trị lấy từ bảng tạo nhân vật.
	OnboardFaction byte
	// OnboardRoute là hệ phái (1 hoặc 2). Chốt rồi thì khoá tới cấp 60.
	OnboardRoute byte
	// OnboardReadyTimeout là thời gian chờ đủ điều kiện bắt đầu: nhận được gói
	// s2c_synccurplayer và thấy Túi Tân Thủ trong túi đồ.
	OnboardReadyTimeout time.Duration
	// OnboardStepTimeout là thời gian chờ tối đa cho một bước hộp thoại hoặc
	// một lệnh mặc đồ.
	OnboardStepTimeout time.Duration
	// OnboardRetryDelay là giãn cách giữa hai lần gửi lại lệnh cộng điểm kỹ năng.
	OnboardRetryDelay time.Duration
	// OnboardEquipDelay là khoảng nghỉ giữa hai lệnh mặc đồ, để 11 gói không
	// dồn vào một nhịp.
	OnboardEquipDelay time.Duration
	// OnboardGearSettle là thời gian chờ cho đủ các gói s2c_syncitem sau khi
	// nhận đồ, trước khi bắt đầu mặc.
	OnboardGearSettle time.Duration
	// OnboardBagRetries là số lần mở lại Túi Tân Thủ khi hộp thoại không tới.
	// Chỉ áp dụng cho thao tác mở túi; bấm chọn thì không bao giờ thử lại.
	OnboardBagRetries int
	// OnboardHorseName là tên con ngựa muốn chọn trong hộp thoại dây cương, ví
	// dụ "Hãn Huyết Bảo Mã". Để trống thì bot lấy dòng đầu tiên không phải dòng
	// huỷ — bốn con trong danh sách chỉ khác nhau ở tạo hình.
	OnboardHorseName string

	// AutoEquipInterval là chu kỳ rà lại túi đồ. Không cần dày: túi chỉ đổi khi
	// nhặt được đồ, mà việc rà không sinh gói tin nào.
	AutoEquipInterval time.Duration
	// AutoEquipDelay là khoảng nghỉ giữa hai lệnh mặc, để cả bộ 11 món không dồn
	// vào một nhịp.
	AutoEquipDelay time.Duration
	// AutoEquipTimeout là thời gian chờ server trả kết quả một lệnh mặc.
	AutoEquipTimeout time.Duration

	// OrganizationCashInterval là giãn cách tối thiểu giữa hai lần xin bạc.
	OrganizationCashInterval time.Duration
	// OrganizationMapID / OrganizationMapName là map tập kết: Dương Châu Phủ.
	// Tên dùng để chọn đúng dòng trong hộp thoại Xa Phu.
	OrganizationMapID   int32
	OrganizationMapName string
	// OrganizationDriverTemplateID là id bản mẫu NPC Xa Phu.
	OrganizationDriverTemplateID uint16
	// OrganizationDriverSpots contains static spawn points keyed by map template
	// id. Runtime loads these from Gameserver setting; defaults cover deployments
	// where the source setting tree is unavailable.
	OrganizationDriverSpots map[int32][]mapdata.Point
	// OrganizationEnvoyX/Y là toạ độ MPS của NPC Đặc sứ Võ Lâm Minh Chủ.
	OrganizationEnvoyX int32
	OrganizationEnvoyY int32
	// OrganizationTravelStepTimeout là thời gian chờ tối đa cho một bước của
	// chuyến đi: hộp thoại Xa Phu hiện ra, hoặc server đổi map.
	OrganizationTravelStepTimeout time.Duration

	// GrantCount là số phù xin mỗi lần.
	GrantCount int
	// GrantCooldown là khoảng cách tối thiểu giữa hai lần xin, để một lỗi ở
	// phía nào đó cũng không biến thành vòng lặp xin liên tục.
	GrantCooldown time.Duration
	// GrantWait là thời gian chờ vật phẩm xuất hiện trong túi trước khi cho
	// phép xin lại.
	GrantWait time.Duration

	// CraftCount là số trang bị thuộc đúng dòng 4% màu cam của F8 cần chế được trong một phiên.
	CraftCount int
	// ShellCraftCount là số Sò chế trong một phiên. Công thức được chọn từ
	// catalog và recipe/life-skill state thật của nhân vật.
	ShellCraftCount int
	// ItemWorkflowInterval is the delay between two complete login-state
	// evaluations. Item workflows still finish an in-flight transaction after a
	// map change, but a new transaction starts only in a safe city/village.
	ItemWorkflowInterval time.Duration
	// LoginSnapshotSettle gives late login packets (especially PT/Tộc/Bang and
	// life-skill state) a short window before the first periodic evaluation.
	// Unknown task data is still deferred after this window, never skipped.
	LoginSnapshotSettle time.Duration

	// MaterialVendorSpots là vị trí Bất Động Tiên Sinh dùng để mở đúng shop
	// nguyên liệu đã xác minh trước khi gửi chỉ số món mua.
	MaterialVendorSpots map[int32][]mapdata.Point
	// ForgeMasterSpots is the verified location of the enhancement NPC. Bot-only
	// enhancement and crystal conversion still walk here before mutating items.
	ForgeMasterSpots map[int32][]mapdata.Point
	// MoneyBankSpots is the verified location of the Qianzhuang owner. Bot-only
	// craft recycling walks here before deleting crafted equipment.
	MoneyBankSpots       map[int32][]mapdata.Point
	AdminRequestCooldown time.Duration
	// AdminRequestWait là hạn chờ một biên nhận bot-op. Phải đủ dài để cả chuỗi
	// thử lại phủ được cửa sổ hết hạn phía server (bot_operations.lua:
	// nMaxAgeSeconds = 300). Đặt ngắn hơn thì bot bỏ cuộc trước khi server kịp
	// trả lời, gửi lại request mới, làm hàng đợi phình thêm - rồi chính cái phình
	// đó đẩy request cũ quá hạn. Vòng tự khuếch đại này là nguồn reconnect lớn
	// nhất của skill planner.
	AdminRequestWait         time.Duration
	ItemActionLimiterEnabled bool
	ItemActionsPerSecond     int
	ItemActionBurst          int
}

// DefaultConfig is intentionally the current production profile. A future
// combat rollout must use a separately named constructor instead of silently
// widening this safe default.
func DefaultConfig() Config {
	return YoulongRolloutConfig()
}

// EventRolloutConfig enables only World Boss, Tong Kim, and Bach Ho Duong from
// Phase 7. The external calendar is loaded beside loginprobe.exe during
// startup; the constructor deliberately does not embed event times.
func EventRolloutConfig() Config {
	config := YoulongRolloutConfig()
	reference := baseConfig()
	config.Phase7Enabled = true
	config.Phase7ClockEnabled = true
	config.Phase7WorldBossEnabled = true
	config.Phase7TongKimEnabled = true
	config.Phase7BHDEnabled = true
	config.Phase7QinEnabled = false
	config.Phase7TerritoryEnabled = false
	config.Phase7SiegeEnabled = false
	config.Phase7AcceptUnscheduledEvidence = false
	config.Phase7ScheduleFile = "activity-schedule.json"
	config.Phase7ScheduleTimezone = reference.Phase7ScheduleTimezone
	config.Phase7ScheduleRevision = ""
	config.Phase7Schedule = gsactivity.ScheduleConfig{}
	config.Phase7ClockRefreshInterval = reference.Phase7ClockRefreshInterval
	config.Phase7ClockStaleAfter = reference.Phase7ClockStaleAfter
	config.Phase7ClockDiscontinuityLimit = reference.Phase7ClockDiscontinuityLimit
	return config
}

// IsEventRollout verifies the exact production feature set after the external
// activity schedule has been loaded. Any extra scheduled activity fails closed.
func (config Config) IsEventRollout() bool {
	if !config.Phase7Enabled || !config.Phase7ClockEnabled ||
		!config.Phase7WorldBossEnabled || !config.Phase7TongKimEnabled ||
		!config.Phase7BHDEnabled || config.Phase7QinEnabled ||
		config.Phase7TerritoryEnabled || config.Phase7SiegeEnabled ||
		config.Phase7AcceptUnscheduledEvidence ||
		strings.TrimSpace(config.Phase7ScheduleFile) == "" ||
		strings.TrimSpace(config.Phase7ScheduleTimezone) == "" ||
		config.Phase7Schedule.Revision == 0 ||
		strings.TrimSpace(config.Phase7Schedule.Timezone) == "" ||
		len(config.Phase7Schedule.Activities) == 0 ||
		config.Phase7ScheduleRevision != strconv.FormatUint(config.Phase7Schedule.Revision, 10) {
		return false
	}
	if config.Phase7Schedule.Timezone != config.Phase7ScheduleTimezone ||
		config.Phase7ScheduleTimezone != config.AuthoritativeClockTimezone() ||
		config.Phase7Schedule.Validate() != nil {
		return false
	}
	required := map[gsactivity.ActivityID]bool{
		gsactivity.ActivityWorldBoss:   false,
		gsactivity.ActivityTongKim:     false,
		gsactivity.ActivityBachHoDuong: false,
	}
	for _, activity := range config.Phase7Schedule.Activities {
		group := activity.Activity
		switch group {
		case gsactivity.ActivityWorldBoss55, gsactivity.ActivityWorldBoss75,
			gsactivity.ActivityWorldBoss95:
			group = gsactivity.ActivityWorldBoss
		}
		if activity.Enabled {
			if _, allowed := required[group]; !allowed {
				return false
			}
			required[group] = true
		}
	}
	for _, enabled := range required {
		if !enabled {
			return false
		}
	}
	if !config.Phase8YoulongEnabled ||
		config.Phase8ClockEnabled || config.Phase8ShadowEnabled ||
		config.Phase8PrestigeDirectEnabled || config.Phase8PrestigeLedgerReady ||
		config.Phase8BuybackDirectEnabled || config.Phase8BuybackHooksReady ||
		config.Phase8BuybackLedgerReady || config.ChatEnabled ||
		!config.CombatShadow || !config.CombatCast || !config.CombatBuff ||
		!config.CombatGovernorEnabled || config.CombatBudgetPerSecond <= 0 ||
		config.AuraDamageQuota <= 0 || config.MaxConcurrentEngaged <= 0 {
		return false
	}
	if !config.AuthoritativeClockEnabled() ||
		config.ServerClockRefreshInterval <= 0 || config.ServerClockStaleAfter <= 0 {
		return false
	}
	return config.ProgressionAllocateEnabled && config.ProgressionBookEnabled &&
		config.ProgressionFormationEnabled && config.ProgressionAuraEnabled &&
		config.ProgressionGovernorEnabled && config.ProgressionBudgetPerSecond > 0 &&
		config.MovementGovernorEnabled && config.DialogGovernorEnabled &&
		config.ItemGovernorEnabled && config.SnapshotGovernorEnabled &&
		config.ItemActionLimiterEnabled
}

// YoulongRolloutConfig mở ĐÚNG một hoạt động trên nền hồ sơ an toàn: Mật Thất
// Du Long.
//
// Vì sao là hàm riêng chứ không nới CharacterStateOnlyConfig: hồ sơ kia là mốc
// an toàn có bộ kiểm fail-closed riêng và còn dùng để quay về khi cần. Nới nó
// thì mất luôn cái mốc.
//
// Một cờ, không phải ba. Bản trước đòi Enabled VÀ HooksReady VÀ Combat vì
// controller còn phải đánh NPC trong phòng; bản hoàn tất nhanh không đánh gì
// nữa nên hai cờ kia chỉ còn là chỗ để cấu hình sai. Vẫn giữ nguyên giá trị
// chiến đấu của baseConfig cho phần tự vệ trên đường đi.
//
// Sự kiện theo lịch (Tống Kim, Công Thành, Lãnh Thổ, World Boss, Qin, BHD) vẫn
// TẮT. Yêu cầu là "lúc không có sự kiện thì ít nhất phải đi được Mật Thất Du
// Long", nên chỉ mở đúng phần đó.
//
// Cấu hình này nằm TRONG binary. Tệp env chỉ là cấu hình vận hành (log, DB, quy
// mô fleet) và không được phép đổi hành vi nhân vật — xem ghi chú ở
// organizationConfigFromCode trong tools/loginprobe/runtime.go.
func YoulongRolloutConfig() Config {
	config := CharacterStateOnlyConfig()
	reference := baseConfig()
	config.Phase8YoulongEnabled = true
	// Đồng hồ GS là ĐIỀU KIỆN CỨNG của Mật Thất Du Long, không phải tuỳ chọn.
	//
	// YoulongController.Reconcile gọi serverDay(), mà serverDay() đọc
	// bot.serverClock; bot.serverClock chỉ được dựng khi
	// Config.AuthoritativeClockEnabled() đúng (bot.go:328). Hồ sơ trước đây bật Du
	// Long nhưng vẫn để ServerClockEnabled = false theo nền character-state-only,
	// nên serverDay() luôn trả về "không biết" và mọi lượt Du Long dừng vĩnh viễn
	// ở WAITING_DATA/youlong_server_day_unknown.
	//
	// Đo trên log 17/08/2026: 10 nhân vật vào được nhánh Du Long, cả 10 kẹt đúng
	// tại youlong_server_day_unknown, 0 lượt hoàn thành.
	//
	// Đồng hồ là bộ thu THỤ ĐỘNG, không phải một hoạt động: nó chỉ hỏi giờ GS theo
	// nhịp ServerClockRefreshInterval, dùng chung một chủ sở hữu cho cả tiến trình
	// (phase7ClockHub), nên không mở thêm hành vi nhân vật nào.
	config.ServerClockEnabled = true
	config.ServerClockTimezone = reference.ServerClockTimezone
	config.ServerClockRefreshInterval = reference.ServerClockRefreshInterval
	config.ServerClockStaleAfter = reference.ServerClockStaleAfter
	config.ServerClockDiscontinuityLimit = reference.ServerClockDiscontinuityLimit
	// CombatShadow phải bật cùng CombatCast: enforceReleaseBehaviorSafety kẹp
	// ngân sách làn combat về 0 khi thiếu một trong hai.
	config.CombatShadow = true
	config.CombatCast = true
	// CombatBuff mở hai task duy trì trạng thái dùng chung: buff bản thân và
	// buff lan đội (registerPhase6BuffTasks trả về ngay khi cờ này tắt).
	//
	// Nền character-state-only tắt nó, và hồ sơ này quên bật lại — nên cả hạm
	// đội chạy Mật Thất mà KHÔNG có một gói buff nào. Log phase18 không có lấy
	// một sự kiện BUFF_* trong 850MB, đúng với báo cáo "toàn bộ trạng thái aura
	// mất hết khi ở trạng thái pk, không thi triển chiêu thức".
	//
	// Không nới thêm gì khác: CombatAllocate/CombatBook/CombatFormation vẫn tắt
	// vì phần tiến cấp đã do nhóm Progression* lo.
	config.CombatBuff = true
	config.CombatGovernorEnabled = true
	config.CombatBudgetPerSecond = reference.CombatBudgetPerSecond
	config.AuraDamageQuota = reference.AuraDamageQuota
	config.MaxConcurrentEngaged = reference.MaxConcurrentEngaged
	return config
}

// IsYoulongRollout kiểm bộ tính năng fail-closed của hồ sơ youlong-rollout
// trước khi tạo phiên bot nào.
//
// Giữ nguyên tinh thần của IsCharacterStateOnly: liệt kê tường minh cái gì được
// mở, phần còn lại phải đóng. Một cờ hoạt động khác lọt vào là từ chối khởi động.
func (config Config) IsYoulongRollout() bool {
	if config.Phase7Enabled || config.Phase7ClockEnabled ||
		config.Phase7WorldBossEnabled || config.Phase7TongKimEnabled ||
		config.Phase7QinEnabled || config.Phase7BHDEnabled ||
		config.Phase7TerritoryEnabled || config.Phase7SiegeEnabled ||
		config.Phase7AcceptUnscheduledEvidence ||
		config.Phase7ScheduleFile != "" || config.Phase7ScheduleRevision != "" ||
		config.Phase7Schedule.Revision != 0 || config.Phase7Schedule.Timezone != "" ||
		len(config.Phase7Schedule.Activities) != 0 ||
		config.Phase8ClockEnabled ||
		config.Phase8ShadowEnabled ||
		config.Phase8PrestigeDirectEnabled || config.Phase8PrestigeLedgerReady ||
		config.Phase8BuybackDirectEnabled || config.Phase8BuybackHooksReady ||
		config.Phase8BuybackLedgerReady || config.ChatEnabled {
		return false
	}
	if !config.Phase8YoulongEnabled ||
		!config.CombatShadow || !config.CombatCast || !config.CombatGovernorEnabled ||
		config.CombatBudgetPerSecond <= 0 || config.AuraDamageQuota <= 0 ||
		config.MaxConcurrentEngaged <= 0 {
		return false
	}
	// Đồng hồ GS phải BẬT, không phải phải tắt: xem ghi chú trong
	// YoulongRolloutConfig. Thiếu nó thì Du Long kẹt ở
	// youlong_server_day_unknown, tức hồ sơ tự nhận là sẵn sàng trong khi hoạt
	// động duy nhất nó mở không thể chạy.
	if !config.AuthoritativeClockEnabled() || config.ServerClockTimezone == "" ||
		config.ServerClockRefreshInterval <= 0 || config.ServerClockStaleAfter <= 0 {
		return false
	}
	return config.ProgressionAllocateEnabled && config.ProgressionBookEnabled &&
		config.ProgressionFormationEnabled && config.ProgressionAuraEnabled &&
		config.ProgressionGovernorEnabled && config.ProgressionBudgetPerSecond > 0 &&
		config.MovementGovernorEnabled && config.DialogGovernorEnabled &&
		config.ItemGovernorEnabled && config.SnapshotGovernorEnabled &&
		config.ItemActionLimiterEnabled
}

// CharacterStateOnlyConfig keeps the current soak focused on authoritative
// character state. No combat, PK, scheduled activity, or activity clock may be
// admitted by this profile.
func CharacterStateOnlyConfig() Config {
	config := baseConfig()
	config.Phase7Enabled = false
	config.Phase7ClockEnabled = false
	config.Phase7WorldBossEnabled = false
	config.Phase7TongKimEnabled = false
	config.Phase7QinEnabled = false
	config.Phase7BHDEnabled = false
	config.Phase7TerritoryEnabled = false
	config.Phase7SiegeEnabled = false
	config.Phase7AcceptUnscheduledEvidence = false
	config.Phase7ScheduleFile = ""
	config.Phase7ScheduleRevision = ""
	config.Phase7Schedule = gsactivity.ScheduleConfig{}
	config.ServerClockEnabled = false
	config.Phase8ClockEnabled = false
	config.Phase8ShadowEnabled = false
	config.Phase8PrestigeDirectEnabled = false
	config.Phase8PrestigeLedgerReady = false
	config.Phase8BuybackDirectEnabled = false
	config.Phase8BuybackHooksReady = false
	config.Phase8BuybackLedgerReady = false
	config.Phase8YoulongEnabled = false
	config.ChatEnabled = false
	config.CombatShadow = false
	config.CombatCast = false
	config.CombatBuff = false
	config.CombatAllocate = false
	config.CombatBook = false
	config.CombatFormation = false
	config.CombatViewEquip = false
	config.ProgressionAllocateEnabled = true
	config.ProgressionBookEnabled = true
	config.ProgressionFormationEnabled = true
	config.ProgressionAuraEnabled = true
	config.CombatGovernorEnabled = false
	config.ProgressionGovernorEnabled = true
	config.MovementGovernorEnabled = true
	config.DialogGovernorEnabled = true
	config.ItemGovernorEnabled = true
	config.SnapshotGovernorEnabled = true
	config.ItemActionLimiterEnabled = true
	config.CombatBudgetPerSecond = 0
	config.AuraDamageQuota = 0
	config.MaxConcurrentEngaged = 0
	return config
}

// IsCharacterStateOnly verifies the fail-closed feature set before any bot
// session is created.
func (config Config) IsCharacterStateOnly() bool {
	return !config.Phase7Enabled && !config.Phase7ClockEnabled &&
		!config.Phase7WorldBossEnabled && !config.Phase7TongKimEnabled &&
		!config.Phase7QinEnabled && !config.Phase7BHDEnabled &&
		!config.Phase7TerritoryEnabled && !config.Phase7SiegeEnabled &&
		!config.Phase7AcceptUnscheduledEvidence && config.Phase7ScheduleFile == "" &&
		config.Phase7ScheduleRevision == "" && config.Phase7Schedule.Revision == 0 &&
		config.Phase7Schedule.Timezone == "" && len(config.Phase7Schedule.Activities) == 0 &&
		!config.ServerClockEnabled &&
		!config.Phase8ClockEnabled && !config.Phase8ShadowEnabled &&
		!config.Phase8PrestigeDirectEnabled && !config.Phase8PrestigeLedgerReady &&
		!config.Phase8BuybackDirectEnabled && !config.Phase8BuybackHooksReady &&
		!config.Phase8BuybackLedgerReady && !config.Phase8YoulongEnabled &&
		!config.ChatEnabled &&
		!config.CombatShadow && !config.CombatCast && !config.CombatBuff &&
		!config.CombatAllocate && !config.CombatBook && !config.CombatFormation &&
		!config.CombatViewEquip && config.ProgressionAllocateEnabled &&
		config.ProgressionBookEnabled && config.ProgressionFormationEnabled &&
		config.ProgressionAuraEnabled && !config.CombatGovernorEnabled &&
		config.ProgressionGovernorEnabled && config.ProgressionBudgetPerSecond > 0 &&
		config.MovementGovernorEnabled && config.DialogGovernorEnabled &&
		config.ItemGovernorEnabled && config.SnapshotGovernorEnabled &&
		config.ItemActionLimiterEnabled &&
		config.CombatBudgetPerSecond == 0 && config.AuraDamageQuota == 0 &&
		config.MaxConcurrentEngaged == 0
}

func baseConfig() Config {
	return Config{
		Phase7Enabled:                   true,
		Phase7ClockEnabled:              true,
		Phase7WorldBossEnabled:          true,
		Phase7TongKimEnabled:            true,
		Phase7QinEnabled:                false,
		Phase7BHDEnabled:                true,
		Phase7TerritoryEnabled:          false,
		Phase7SiegeEnabled:              false,
		Phase7AcceptUnscheduledEvidence: false,
		Phase7ScheduleTimezone:          "Asia/Bangkok",
		Phase7ClockRefreshInterval:      5 * time.Minute,
		Phase7ClockStaleAfter:           15 * time.Minute,
		Phase7ClockDiscontinuityLimit:   2 * time.Minute,
		ServerClockEnabled:              true,
		ServerClockTimezone:             "Asia/Bangkok",
		ServerClockRefreshInterval:      5 * time.Minute,
		ServerClockStaleAfter:           15 * time.Minute,
		ServerClockDiscontinuityLimit:   2 * time.Minute,
		Phase8ClockEnabled:              false,
		Phase8ShadowEnabled:             false,
		Phase8PrestigeDirectEnabled:     false,
		Phase8PrestigeLedgerReady:       false,
		Phase8BuybackDirectEnabled:      false,
		Phase8BuybackHooksReady:         false,
		Phase8BuybackLedgerReady:        false,
		Phase8YoulongEnabled:            false,
		ChatEnabled:                     false,
		CombatShadow:                    true,
		CombatCast:                      true,
		CombatBuff:                      true,
		CombatAllocate:                  true,
		CombatBook:                      true,
		CombatFormation:                 true,
		CombatViewEquip:                 true,
		ProgressionAllocateEnabled:      true,
		ProgressionBookEnabled:          true,
		ProgressionFormationEnabled:     true,
		ProgressionAuraEnabled:          true,
		SkillPointBudgetPerSecond:       SkillPointBudgetPerSecondDefault,
		SkillResetStartsPerSecond:       4,
		SkillResetStartBurst:            2,
		CombatCandidateCap:              64,
		CombatProposalTTL:               2 * time.Second,
		CombatReviveSettle:              1500 * time.Millisecond,
		CombatCastTimeout:               2500 * time.Millisecond,
		CombatCastQuarantine:            4 * time.Second,
		// Sàn nhịp thi triển. Lấy đúng taskPollInterval: bộ lịch chỉ đánh thức
		// tác vụ mỗi 500 ms nên một sàn mịn hơn không thể tôn trọng được, còn
		// sàn thô hơn thì lãng phí đúng những nhịp đã đánh thức. Xem
		// castFloorDuration để biết vì sao 1 giây cũ là con số ghìm tốc độ thật.
		CombatCastFloor:      500 * time.Millisecond,
		CombatCanaryPartyMax: 3,
		// [FIX_PK_CLIENT_OWNERSHIP 2026-09-09] Không tự ép PK nền;
		// giữ nguyên chế độ đồng bộ/người dùng đã chọn.
		AuraDamageQuota: 60,
		// Every bot may gather and enable PK, while only a fair rotating subset
		// can create active combat work on the 32-bit GameServer at once.
		//
		// Đây là trần SỐ GÓI CAST ĐANG BAY, không phải trần số bot được đánh.
		// Kể từ khi finishPhase6CastTerminal nhả suất ngay lúc có biên nhận, một
		// suất chỉ bị giữ trong đúng một vòng biên nhận (~0,3 s, trần
		// CombatCastTimeout 2,5 s) chứ không còn giữ trọn 15 giây.
		//
		// Chỗ ghìm tốc độ thật là CombatBudgetPerSecond = 300 gói/giây. Để cái
		// trần đó là chốt chặn cuối, trần đồng thời phải đủ rộng nuôi nó:
		// 300 gói/giây × ~0,66 giây chờ biên nhận ≈ 200 gói đang bay. Đặt 60 như
		// cũ thì trần đồng thời siết xuống dưới cả ngân sách gói — 60/0,3 ≈ 200
		// lượt/giây — và cái siết đó không bảo vệ thêm được gì.
		//
		// Vẫn giữ một con số hữu hạn: một GameServer treo không được phép để
		// 500 gói cast nằm chờ cùng lúc.
		MaxConcurrentEngaged:       200,
		CombatGovernorEnabled:      true,
		ProgressionGovernorEnabled: true,
		MovementGovernorEnabled:    true,
		DialogGovernorEnabled:      true,
		ItemGovernorEnabled:        true,
		SnapshotGovernorEnabled:    true,
		CombatBudgetPerSecond:      300,
		ProgressionBudgetPerSecond: 24,
		MovementBudgetPerSecond:    180,
		DialogBudgetPerSecond:      24,
		// Làn gói vật phẩm phải rộng ra cùng tỉ lệ với ItemActionsPerSecond, nếu
		// không thì thao tác được cấp phép rồi lại nằm chờ ở governor.
		// 18/08/2026 (đợt 3): 60 -> 90, giữ đúng tỉ lệ với 150 -> 225.
		// 19/08/2026: 90 -> 60 cùng đợt hạ 1,5 lần; xem ItemActionsPerSecond.
		ItemBudgetPerSecond:     60,
		SnapshotBudgetPerSecond: 24,
		GovernorBurst:           6,
		PacketsPerSecond:        600,
		PacketBurst:             48,

		TeamReplyDelayMin: 500 * time.Millisecond,
		TeamReplyDelayMax: 2 * time.Second,

		// Nhịp và tầm đi lang thang là NGÂN SÁCH KHUNG HÌNH của GameServer, không
		// chỉ là tham số thẩm mỹ.
		//
		// Mỗi bước của một nhân vật làm KRegion::BroadCast duyệt TOÀN BỘ danh sách
		// người chơi trong region và gửi s2c_syncnpcmin cho từng người
		// (old_src kregion.cpp:1030). Chi phí vì thế là O(bước) × O(người cùng
		// region) — hai bot đứng chung region thì mỗi bước của con này là một gói
		// cho con kia.
		//
		// Đo 17/08/2026 (ptcstat.txt): s2c_syncnpcmin chiếm 866.790 gói, tức 56,8%
		// TOÀN BỘ gói server phát ra, và 57,5% tổng byte. Trong 37 giây của bots.log
		// có 7.759 dòng pending_operation=wander trên 144 nhân vật — đi lang thang
		// là nguồn di chuyển áp đảo, và phần lớn hạm đội lúc đó đang đỗ chờ nên
		// những bước ấy không đổi lấy tiến triển nào.
		//
		// Đi lang thang là hành vi LẤP CHỖ TRỐNG: nó chỉ cần làm nhân vật trông
		// sống. Thưa hơn ba lần và ngắn hơn hai lần rưỡi vẫn giữ nguyên tác dụng đó
		// mà bỏ đi phần lớn lưu lượng. Đây cũng chính là ba con số cần nới lại nếu
		// muốn bot trông linh hoạt hơn.
		IdleMin:                45 * time.Second,
		IdleMax:                180 * time.Second,
		LegTimeout:             25 * time.Second,
		StuckSamples:           4,
		WanderRadius:           1200,
		MaxNewRegionsPerMinute: 2,
		ArriveRadius:           96,

		// Cùng bậc với FollowSpacing: đủ để nhìn ra từng nhân vật riêng biệt mà
		// vẫn là một cụm, không phải một đám rải khắp map.
		SpreadSpacing:      150,
		SpreadReadyTimeout: 20 * time.Second,
		HangoutSpacing:     120,

		MountWait: time.Second,

		FollowDistance:       90,
		FollowSpacing:        50,
		FollowRecheck:        time.Second,
		FollowRepath:         260,
		FollowRepathInterval: 3 * time.Second,
		LeaderMemory:         45 * time.Second,
		FollowRecallDistance: 3000,
		LeaderLostRecall:     8 * time.Second,
		// Rộng hơn hẳn FollowDistance (90): sau một cú phù bot rơi đâu đó quanh
		// đội trưởng, và mọi chỗ trong bán kính này đều thừa gần để chạy bộ.
		FollowRecallMinGap: 600,

		TeleportCooldown: 3 * time.Second,
		// Trượt thì chờ lâu, thành công thì đi tiếp gần như ngay: hai tình huống
		// này khác hẳn nhau nên không dùng chung một con số.
		TeleportRetryCooldown: 20 * time.Second,
		TeleportDialogTimeout: 8 * time.Second,
		// 10 giây niệm của script khi ở trạng thái chiến đấu, cộng biên an toàn.
		TeleportTimeout: 16 * time.Second,

		OnboardReadyTimeout: 30 * time.Second,
		OnboardStepTimeout:  15 * time.Second,
		OnboardRetryDelay:   3 * time.Second,
		OnboardEquipDelay:   400 * time.Millisecond,
		OnboardGearSettle:   2 * time.Second,
		OnboardBagRetries:   2,

		AutoEquipInterval: 60 * time.Second,
		AutoEquipDelay:    600 * time.Millisecond,
		AutoEquipTimeout:  10 * time.Second,

		GrantCount:    5,
		GrantCooldown: 5 * time.Minute,
		GrantWait:     30 * time.Second,

		AdminRequestCooldown: 5 * time.Second,
		// Sáu phút vượt TTL 300 giây của server, nên request nào thật sự quá hạn
		// cũng kịp về tới bot dưới dạng biên nhận REJECTED thay vì bị đoán mò
		// thành "mất biên nhận" rồi ép reconnect.
		AdminRequestWait:         6 * time.Minute,
		ItemActionLimiterEnabled: true,
		// 18/08/2026 (đợt 2): nâng 100 -> 150 (gấp 1,5 lần) cùng đợt với
		// forgeEnhancementSliceLimit 36 -> 54 và bot_operations.lua nMaxPerPoll
		// 48 -> 72. Đây là thùng token DÙNG CHUNG cho cả tiến trình, nên nó là cái
		// trần thật sự của "bao nhiêu nhân vật đang thao tác túi đồ cùng lúc".
		//
		// 18/08/2026 (đợt 3): nâng tiếp 150 -> 225, lại gấp 1,5 lần, cùng đợt với
		// forgeEnhancementSliceLimit 54 -> 81, ItemBudgetPerSecond 60 -> 90 và
		// bot_operations.lua nMaxPerPoll 72 -> 108.
		//
		// Căn cứ để tin là còn dư chỗ: trên log phase12 (15:45-16:04, một
		// GameServer) chỉ có 350 mẫu LostFps, trong đó 161 mẫu bằng 0 và toàn bộ
		// phần đuôi nặng nằm gọn trong 25 giây đầu lúc khởi động (147, 138, 105,
		// 101, 99...). Từ 15:45:30 trở đi giá trị cao nhất là 8. Không có dòng
		// "admin bridge saturated", và ptcstat.txt không có dấu tràn nào.
		//
		// Đây là mốc để ĐO GIỚI HẠN. Nếu LostFps ở mức nền vượt quá 8-10 một cách
		// đều đặn (không phải cụm khởi động) thì hạ đúng bốn con số này về đợt 2.
		//
		// 19/08/2026: ĐÃ HẠ về đợt 2 theo yêu cầu vận hành — "giảm luồng nhân vật
		// cường hoá cùng lúc xuống 1,5 lần để an toàn ở mức ~300 bot". Bốn con số
		// đi cùng nhau: ItemActionsPerSecond/Burst 225 -> 150,
		// ItemBudgetPerSecond 90 -> 60, forgeEnhancementSliceLimit 81 -> 54 và
		// bot_operations.lua nMaxPerPoll 108 -> 72, nMaxWorkPerPoll 324 -> 216.
		//
		// Số đo phase14 (282 nhân vật, 32 phút): 1.138 mẫu LostFps, mức nền 3-6,
		// 544 mẫu bằng 0, 23 mẫu vượt 10 và ba mẫu lớn nhất (130/100/87) đều nằm
		// trong cụm khởi động GS lúc 21:59. Ngưỡng "8-10 đều đặn" ở trên KHÔNG bị
		// chạm; đây là biên an toàn có chủ ý, không phải bắt buộc theo số đo.
		ItemActionsPerSecond: 150,
		ItemActionBurst:      150,
		CraftCount:           1,
		ShellCraftCount:      1,
		ItemWorkflowInterval: 3 * time.Hour,
		LoginSnapshotSettle:  0,

		OrganizationCashInterval:      30 * time.Second,
		OrganizationMapID:             26,
		OrganizationMapName:           "Dương Châu Phủ",
		OrganizationDriverTemplateID:  2597,
		OrganizationDriverSpots:       fallbackOrganizationDriverSpots,
		OrganizationEnvoyX:            50368,
		OrganizationEnvoyY:            107968,
		OrganizationTravelStepTimeout: 20 * time.Second,
	}
}

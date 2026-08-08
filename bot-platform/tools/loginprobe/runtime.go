package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/mapdata"
	"kiemthe/bot-platform/bot-runtime/organization"
)

// Trạng thái dùng chung cho mọi phiên bot trong tiến trình. Bảng protocol và
// dữ liệu địa hình chỉ nạp một lần rồi dùng chung: chúng chỉ đọc, không đổi.
var (
	runtimeProtocolTable = gsprotocol.NewTable()
	runtimeRouter        botbehavior.Router
	runtimeBehavior      = botbehavior.DefaultConfig()
	runtimeVerboseLog    bool
	runtimeMapLibrary    *mapdata.Library
	runtimeGranter       botbehavior.ItemGranter
	runtimeCashGranter   botbehavior.CashGranter
	// Giữ dưới dạng interface để giá trị zero thực sự là nil khi các nghiệp vụ
	// server chưa bật; con trỏ *adminqueue.Queue nil đặt trong interface vẫn khác nil.
	runtimeAdminQueue    botbehavior.AdminOperations
	runtimeItemLimiter   *botbehavior.OperationLimiter
	runtimePacketLimiter *botbehavior.PacketLimiter
	runtimeCraftCatalog  *botbehavior.CraftCatalog
	runtimeFightPlan     *gsfightplan.Data

	// runtimeCoordinator là bộ điều phối tổ chức DÙNG CHUNG cho cả tiến trình.
	// Đúng một cái: việc chọn đội hình lập tộc cần nhìn nhiều phiên cùng lúc.
	runtimeCoordinator *organization.Coordinator
	// runtimeGeneration cấp số thế hệ cho từng lần một phiên vào game, để
	// coordinator bỏ được ảnh chụp của phiên đã chết.
	runtimeGeneration atomic.Uint64

	// stderrTarget tách ra để phần còn lại của package ghi lỗi qua một đường duy nhất.
	stderrTarget = os.Stderr
)

// organizationHooks dựng bộ móc nối cho một phiên sắp vào game.
func organizationHooks() botbehavior.OrganizationHooks {
	return botbehavior.OrganizationHooks{
		Coordinator: runtimeCoordinator,
		Cash:        runtimeCashGranter,
		Generation:  runtimeGeneration.Add(1),
	}
}

// initOrganization dựng catalog tổ chức và bộ điều phối dùng chung.
//
// Thất bại ở đây KHÔNG dừng tiến trình: mọi thứ khác của bot vẫn chạy được, chỉ
// mất phần lập tộc/bang. Nhưng phải ghi rõ lý do, vì im lặng bỏ qua một tính
// năng đã bật là cách chắc chắn nhất để mất cả buổi đi tìm xem nó chạy chưa.
func initOrganization(records []accounts.Account) bool {
	config := organizationConfigFromEnvironment()
	if err := config.Validate(); err != nil {
		fmt.Fprintf(stderrTarget, "ORGANIZATION_CONFIG_ERROR error=%q\n", clean(err))
		return false
	}
	catalog, err := organization.BuildCatalog(records, config)
	if err != nil {
		fmt.Fprintf(stderrTarget, "ORGANIZATION_CATALOG_ERROR error=%q\n", clean(err))
		return false
	}
	runtimeCoordinator = organization.New(config, catalog)

	roles, kins, tongs, assistants, largestKin := catalog.Summary()
	fmt.Printf("ORGANIZATION_OK roles=%d kins=%d tongs=%d assistants=%d largest_kin=%d "+
		"kin_party=%d tong_party=%d server_kin_cap=%d\n",
		roles, kins, tongs, assistants, largestKin,
		config.KinPartySize, config.TongPartySize, config.ServerKinCap)
	// Tộc đông hơn cap của server là lệch DỮ LIỆU, không phải lỗi kỹ thuật: các
	// tộc còn lại vẫn chạy đúng. Cảnh báo một lần rồi đi tiếp thay vì từ chối
	// khởi động.
	if largestKin > config.ServerKinCap {
		fmt.Fprintf(stderrTarget,
			"ORGANIZATION_CAP_MISMATCH largest_kin=%d server_cap=%d hint=%q\n",
			largestKin, config.ServerKinCap,
			"nâng MEMBER_LIMITED ở cả Gameserver và Gamecenter, hoặc chuyển bớt nhân vật sang tộc khác")
	}
	return true
}

// organizationConfigFromEnvironment dựng policy tổ chức từ mặc định đã kiểm
// chứng. Snapshot server và task state quyết định nghiệp vụ nào thực sự chạy.
func organizationConfigFromEnvironment() organization.Config {
	config := organization.DefaultConfig()
	config.RequireTeamSnapshot = true
	if value := envFloat("BOT_ORG_FRIEND_PACKETS_PER_SECOND", config.FriendshipPacketsPerSecond); value >= 0 && value <= 1000 {
		config.FriendshipPacketsPerSecond = value
	}
	if value := envInt("BOT_ORG_FRIEND_PACKET_BURST", config.FriendshipPacketBurst); value >= 1 && value <= 1000 {
		config.FriendshipPacketBurst = value
	}
	return config
}

// mapDataFileName là tên file dữ liệu địa hình nằm cạnh executable, do
// tools/mapdb sinh ra lúc build.
const mapDataFileName = "mapdata.db"

// initRuntime nạp cấu hình hành vi và dữ liệu địa hình lúc khởi động.
//
// Thiếu file địa hình KHÔNG phải lỗi chết người: bot vẫn đăng nhập, giữ phiên,
// nhận tổ đội và vẫn bám theo đội trưởng được bằng cách đi thẳng — chỉ là không
// né được vật cản. Ghi log rõ ràng rồi chạy tiếp.
func initRuntime() {
	runtimeBehavior = behaviorConfigFromEnvironment()
	botbehavior.ConfigureProcessSkillAllocationAdmission(
		runtimeBehavior.SkillResetStartsPerSecond, runtimeBehavior.SkillResetStartBurst)
	runtimeItemLimiter = botbehavior.NewOperationLimiter(
		runtimeBehavior.ItemActionsPerSecond, runtimeBehavior.ItemActionBurst)
	runtimePacketLimiter = botbehavior.NewPacketLimiter(
		runtimeBehavior.PacketsPerSecond, runtimeBehavior.PacketBurst)
	runtimeVerboseLog = envBool("BOT_VERBOSE_LOG", false)
	plan := gsfightplan.Canonical()
	if err := gsfightplan.Validate(*plan); err != nil {
		fmt.Fprintf(stderrTarget, "FIGHTPLAN_INVALID error=%q\n", clean(err))
	} else {
		runtimeFightPlan = plan
		fmt.Printf("FIGHTPLAN_OK schema=%s source_sha256=%s profiles=%d catalog_rows=%d unsupported_rows=%d\n",
			plan.SchemaVersion, plan.SourceSHA256, len(plan.Profiles), len(plan.Catalog), len(plan.UnsupportedCatalog))
	}
	initOrganizationDriverSpots()
	initMaterialVendorSpots()
	initForgeMasterSpots()
	initMoneyBankSpots()

	fixed, dynamic := runtimeProtocolTable.Counts()
	fmt.Printf("PROTOCOL_TABLE_OK entries=%d fixed=%d dynamic=%d verified_overrides=%v\n",
		runtimeProtocolTable.Len(), fixed, dynamic, runtimeProtocolTable.VerifiedIDs())

	path, err := mapDataPath()
	if err != nil {
		fmt.Fprintf(stderrTarget, "MAPDATA_PATH_ERROR error=%q\n", clean(err))
		return
	}
	if _, err := os.Stat(path); err != nil {
		fmt.Fprintf(stderrTarget, "MAPDATA_MISSING path=%q hint=%q\n", path,
			"chạy tools/mapdb để sinh file; bot vẫn chạy nhưng di chuyển sẽ đi thẳng, không né vật cản")
		return
	}
	library, stats, err := mapdata.OpenLibrary(path, envInt("BOT_MAP_CACHE", 20))
	if err != nil {
		fmt.Fprintf(stderrTarget, "MAPDATA_OPEN_ERROR path=%q error=%q\n", path, clean(err))
		return
	}
	runtimeMapLibrary = library
	runtimeRouter = library
	fmt.Printf("MAPDATA_OK path=%q maps=%d resources=%d traps=%d manifest=%s\n",
		path, stats.Maps, stats.Resources, stats.Traps, stats.Manifest)
}

func initOrganizationDriverSpots() {
	checked := make([]string, 0, 8)
	for _, gameServerRoot := range gameServerDirectories() {
		settingRoot := filepath.Join(gameServerRoot, "setting")
		mapList := mapdata.MapListPath(settingRoot)
		if _, err := os.Stat(mapList); err != nil {
			continue
		}
		checked = append(checked, settingRoot)
		spots, err := mapdata.LoadNpcTemplateSpots(
			settingRoot, runtimeBehavior.OrganizationDriverTemplateID)
		if err != nil {
			fmt.Fprintf(stderrTarget,
				"ORG_TRAVEL_DRIVER_SETTING_ERROR path=%q error=%q\n", settingRoot, clean(err))
			continue
		}
		runtimeBehavior.OrganizationDriverSpots = spots
		pointCount := 0
		for _, mapSpots := range spots {
			pointCount += len(mapSpots)
		}
		fmt.Printf("ORG_TRAVEL_DRIVER_SETTING_OK path=%q template=%d maps=%d points=%d\n",
			settingRoot, runtimeBehavior.OrganizationDriverTemplateID, len(spots), pointCount)
		return
	}
	fmt.Printf("ORG_TRAVEL_DRIVER_SETTING_FALLBACK template=%d checked=%q\n",
		runtimeBehavior.OrganizationDriverTemplateID, strings.Join(checked, ","))
}

func initMaterialVendorSpots() {
	const vendorTemplateID uint16 = 3565
	for _, gameServerRoot := range gameServerDirectories() {
		settingRoot := filepath.Join(gameServerRoot, "setting")
		if _, err := os.Stat(mapdata.MapListPath(settingRoot)); err != nil {
			continue
		}
		spots, err := mapdata.LoadNpcTemplateSpots(settingRoot, vendorTemplateID)
		if err != nil {
			fmt.Fprintf(stderrTarget, "CRAFT_VENDOR_SETTING_ERROR path=%q error=%q\n",
				settingRoot, clean(err))
			continue
		}
		runtimeBehavior.MaterialVendorSpots = spots
		pointCount := 0
		for _, mapSpots := range spots {
			pointCount += len(mapSpots)
		}
		fmt.Printf("CRAFT_VENDOR_SETTING_OK path=%q maps=%d points=%d\n",
			settingRoot, len(spots), pointCount)
		return
	}
	fmt.Fprintf(stderrTarget, "CRAFT_VENDOR_SETTING_MISSING template=%d\n", vendorTemplateID)
}

func initForgeMasterSpots() {
	const forgeTemplateID uint16 = 3574
	for _, gameServerRoot := range gameServerDirectories() {
		settingRoot := filepath.Join(gameServerRoot, "setting")
		if _, err := os.Stat(mapdata.MapListPath(settingRoot)); err != nil {
			continue
		}
		spots, err := mapdata.LoadNpcTemplateSpots(settingRoot, forgeTemplateID)
		if err != nil {
			fmt.Fprintf(stderrTarget, "FORGE_MASTER_SETTING_ERROR path=%q error=%q\n",
				settingRoot, clean(err))
			continue
		}
		runtimeBehavior.ForgeMasterSpots = spots
		pointCount := 0
		for _, mapSpots := range spots {
			pointCount += len(mapSpots)
		}
		fmt.Printf("FORGE_MASTER_SETTING_OK path=%q maps=%d points=%d\n",
			settingRoot, len(spots), pointCount)
		return
	}
	fmt.Fprintf(stderrTarget, "FORGE_MASTER_SETTING_MISSING template=%d\n", forgeTemplateID)
}

func initMoneyBankSpots() {
	const moneyBankTemplateID uint16 = 3567
	for _, gameServerRoot := range gameServerDirectories() {
		settingRoot := filepath.Join(gameServerRoot, "setting")
		if _, err := os.Stat(mapdata.MapListPath(settingRoot)); err != nil {
			continue
		}
		spots, err := mapdata.LoadNpcTemplateSpots(settingRoot, moneyBankTemplateID)
		if err != nil {
			fmt.Fprintf(stderrTarget, "MONEY_BANK_SETTING_ERROR path=%q error=%q\n",
				settingRoot, clean(err))
			continue
		}
		runtimeBehavior.MoneyBankSpots = spots
		pointCount := 0
		for _, mapSpots := range spots {
			pointCount += len(mapSpots)
		}
		fmt.Printf("MONEY_BANK_SETTING_OK path=%q template=%d maps=%d points=%d\n",
			settingRoot, moneyBankTemplateID, len(spots), pointCount)
		return
	}
	fmt.Fprintf(stderrTarget, "MONEY_BANK_SETTING_MISSING template=%d\n", moneyBankTemplateID)
}

// initItemGrant mở hàng đợi cấp tài nguyên và công bố danh bạ nhân vật bot.
//
// Danh bạ là lớp bảo vệ cuối: script Lua chỉ cấp đồ cho tên có trong đó, nên
// dù một dòng yêu cầu bị sai hay còn sót lại từ lần chạy trước, nó cũng không
// thể cấp đồ cho người chơi thật.
func initItemGrant(queueDirectory string, roles []string) {
	queue, err := grantqueue.Open(queueDirectory)
	if err != nil {
		fmt.Fprintf(stderrTarget, "ITEM_GRANT_OPEN_ERROR dir=%q error=%q\n", queueDirectory, clean(err))
		return
	}
	if err := queue.PublishRoster(roles); err != nil {
		fmt.Fprintf(stderrTarget, "ITEM_GRANT_ROSTER_ERROR error=%q\n", clean(err))
		return
	}
	if err := queue.Cleanup(); err != nil {
		fmt.Fprintf(stderrTarget, "ITEM_GRANT_CLEANUP_ERROR error=%q\n", clean(err))
	}
	runtimeGranter = queue
	runtimeCashGranter = queue
	fmt.Printf("GRANT_QUEUE_OK dir=%q roster=%d max_per_request=%d cash_targets=%d/%d\n",
		queueDirectory, len(roles), grantqueue.MaxCountPerRequest,
		grantqueue.CashCreateKin, grantqueue.CashCreateTong)
}

func initAdminOperations(queueDirectory string, records []accounts.Account) {
	catalog, catalogErr := botbehavior.LoadCraftCatalog(filepath.Dir(queueDirectory))
	if catalogErr != nil {
		fmt.Fprintf(stderrTarget, "CRAFT_CATALOG_ERROR error=%q\n", clean(catalogErr))
	} else {
		runtimeCraftCatalog = catalog
		fmt.Printf("CRAFT_CATALOG_OK gameserver=%q\n", filepath.Dir(queueDirectory))
	}
	queue, err := adminqueue.Open(queueDirectory)
	if err != nil {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_OPEN_ERROR dir=%q error=%q\n", queueDirectory, clean(err))
		return
	}
	roster := make([]adminqueue.RosterEntry, 0, len(records))
	for _, record := range records {
		if record.RoleName == "" || record.TeamNumber == 0 || record.TeamPosition == 0 {
			continue
		}
		roster = append(roster, adminqueue.RosterEntry{
			RoleName: record.RoleName, TeamNumber: record.TeamNumber, TeamPosition: record.TeamPosition,
		})
	}
	if err := queue.PublishRoster(roster); err != nil {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_ROSTER_ERROR error=%q\n", clean(err))
		return
	}
	if err := queue.PublishPolicy(adminqueue.Policy{}); err != nil {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_POLICY_ERROR error=%q\n", clean(err))
		return
	}
	// Preserve unfinished request rows so the GameServer can resume WAL-backed
	// operations after the bot process restarts. Completed rows are compacted by
	// adminqueue as new requests are appended.
	runtimeAdminQueue = queue
	fmt.Printf("BOT_OPERATIONS_OK dir=%q roster=%d catalog=%v\n",
		queueDirectory, len(roster), runtimeCraftCatalog != nil)
}

// closeRuntime đóng file dữ liệu địa hình khi tiến trình kết thúc.
func closeRuntime() {
	if runtimeMapLibrary != nil {
		_ = runtimeMapLibrary.Close()
	}
}

// mapDataPath trả về đường dẫn file dữ liệu địa hình, mặc định nằm cạnh executable.
func mapDataPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("BOT_MAPDATA_PATH")); override != "" {
		return override, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), mapDataFileName), nil
}

// behaviorConfigFromEnvironment dựng cấu hình hành vi từ biến môi trường.
//
// Mọi tham số ảnh hưởng tới tải GameServer đều chỉnh được ở đây mà không phải
// build lại, để siết về gần 0 ngay khi thấy server có dấu hiệu quá tải.
func behaviorConfigFromEnvironment() botbehavior.Config {
	config := botbehavior.DefaultConfig()
	config.CombatShadow = envBool("BOT_COMBAT_SHADOW", config.CombatShadow)
	config.CombatCast = envBool("BOT_COMBAT_CAST", config.CombatCast)
	config.CombatBuff = envBool("BOT_COMBAT_BUFF", config.CombatBuff)
	config.CombatAllocate = envBool("BOT_COMBAT_ALLOCATE", config.CombatAllocate)
	config.CombatBook = envBool("BOT_COMBAT_BOOK", config.CombatBook)
	config.CombatFormation = envBool("BOT_COMBAT_FORMATION", config.CombatFormation)
	config.CombatViewEquip = envBool("BOT_COMBAT_VIEWEQUIP", config.CombatViewEquip)
	if value := envFloat("BOT_SKILL_RESET_STARTS_PER_SECOND", config.SkillResetStartsPerSecond); value >= 0 && value <= 100 {
		config.SkillResetStartsPerSecond = value
	}
	if value := envInt("BOT_SKILL_RESET_START_BURST", config.SkillResetStartBurst); value >= 1 && value <= 20 {
		config.SkillResetStartBurst = value
	}
	if value := envInt("BOT_COMBAT_CANDIDATE_CAP", config.CombatCandidateCap); value >= 8 && value <= 64 {
		config.CombatCandidateCap = value
	}
	if value := envInt("BOT_COMBAT_PROPOSAL_TTL_MS", int(config.CombatProposalTTL/time.Millisecond)); value >= 250 && value <= 10000 {
		config.CombatProposalTTL = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_COMBAT_REVIVE_SETTLE_MS", int(config.CombatReviveSettle/time.Millisecond)); value >= 250 && value <= 30000 {
		config.CombatReviveSettle = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_COMBAT_CAST_TIMEOUT_MS", int(config.CombatCastTimeout/time.Millisecond)); value >= 500 && value <= 10000 {
		config.CombatCastTimeout = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_COMBAT_CAST_QUARANTINE_MS", int(config.CombatCastQuarantine/time.Millisecond)); value >= 1000 && value <= 30000 {
		config.CombatCastQuarantine = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_COMBAT_CAST_FLOOR_MS", int(config.CombatCastFloor/time.Millisecond)); value >= 1000 && value <= 10000 {
		config.CombatCastFloor = time.Duration(value) * time.Millisecond
	}
	if value := envInt("BOT_COMBAT_CANARY_PARTY_MAX", config.CombatCanaryPartyMax); value >= 2 && value <= 3 {
		config.CombatCanaryPartyMax = value
	}
	if value := envInt("BOT_COMBAT_AURA_DAMAGE_QUOTA", config.AuraDamageQuota); value >= 0 && value <= 300 {
		config.AuraDamageQuota = value
	}
	if value := envInt("BOT_COMBAT_MAX_CONCURRENT_ENGAGED", config.MaxConcurrentEngaged); value >= 0 && value <= 1000 {
		config.MaxConcurrentEngaged = value
	}
	// BOT_*_BUDGET_PER_SECOND bật governors (spec 09 §3.4). Combat is the
	// fleet-wide default for the other lanes, while each lane may override it
	// independently for large PK areas.
	if _, configured := os.LookupEnv("BOT_COMBAT_BUDGET_PER_SECOND"); configured {
		if value := envFloat("BOT_COMBAT_BUDGET_PER_SECOND", config.CombatBudgetPerSecond); value >= 0 && value <= 1000 {
			config.CombatBudgetPerSecond = value
			config.MovementBudgetPerSecond = value
			config.DialogBudgetPerSecond = value
			config.ItemBudgetPerSecond = value
		}
	}
	if value := envFloat("BOT_MOVEMENT_BUDGET_PER_SECOND", config.MovementBudgetPerSecond); value >= 0 && value <= 1000 {
		config.MovementBudgetPerSecond = value
	}
	if value := envFloat("BOT_DIALOG_BUDGET_PER_SECOND", config.DialogBudgetPerSecond); value >= 0 && value <= 1000 {
		config.DialogBudgetPerSecond = value
	}
	if value := envFloat("BOT_ITEM_BUDGET_PER_SECOND", config.ItemBudgetPerSecond); value >= 0 && value <= 1000 {
		config.ItemBudgetPerSecond = value
	}
	if value := envFloat("BOT_SNAPSHOT_BUDGET_PER_SECOND", config.SnapshotBudgetPerSecond); value >= 0 && value <= 1000 {
		config.SnapshotBudgetPerSecond = value
	}
	if value := envFloat("BOT_GOVERNOR_BURST", config.GovernorBurst); value == 0 || value >= 1 && value <= 1000 {
		config.GovernorBurst = value
	} else {
		fmt.Fprintf(stderrTarget,
			"CONFIG_WARN name=BOT_GOVERNOR_BURST error=%q using_default=%g\n",
			"must be zero or between 1 and 1000", config.GovernorBurst)
	}
	if value := envInt("BOT_PACKETS_PER_SECOND", config.PacketsPerSecond); value >= 0 && value <= 100000 {
		config.PacketsPerSecond = value
	}
	if value := envInt("BOT_PACKET_BURST", config.PacketBurst); value >= 0 && value <= 100000 {
		config.PacketBurst = value
	}
	if value := envInt("BOT_ITEM_ACTIONS_PER_SECOND", config.ItemActionsPerSecond); value > 0 && value <= 100 {
		config.ItemActionsPerSecond = value
	}
	if value := envInt("BOT_ITEM_ACTION_BURST", config.ItemActionBurst); value > 0 && value <= 500 {
		config.ItemActionBurst = value
	}
	if seconds := envInt("BOT_LOGIN_SNAPSHOT_SETTLE_SECONDS",
		int(config.LoginSnapshotSettle.Seconds())); seconds >= 0 && seconds <= 60 {
		config.LoginSnapshotSettle = durationSeconds(seconds)
	}
	if value := envInt("BOT_GRANT_COUNT", config.GrantCount); value >= 1 && value <= grantqueue.MaxCountPerRequest {
		config.GrantCount = value
	}

	if value := envInt("BOT_MAX_NEW_REGIONS_PER_MINUTE", config.MaxNewRegionsPerMinute); value >= 0 {
		config.MaxNewRegionsPerMinute = value
	}
	if seconds := envInt("BOT_IDLE_MIN_SECONDS", int(config.IdleMin.Seconds())); seconds > 0 {
		config.IdleMin = durationSeconds(seconds)
	}
	if seconds := envInt("BOT_IDLE_MAX_SECONDS", int(config.IdleMax.Seconds())); seconds > 0 {
		config.IdleMax = durationSeconds(seconds)
	}
	if config.IdleMax < config.IdleMin {
		config.IdleMax = config.IdleMin
	}

	// Tham số bám theo đội trưởng. Khoảng cách quá nhỏ khiến bot bám sát tới mức
	// liên tục tính lại đường, quá lớn thì rớt khỏi tầm nhìn của đội trưởng.
	if value := envInt("BOT_FOLLOW_DISTANCE", int(config.FollowDistance)); value >= 64 && value <= 2000 {
		config.FollowDistance = float64(value)
	}
	if value := envInt("BOT_FOLLOW_SPACING", int(config.FollowSpacing)); value >= 0 && value <= 1000 {
		config.FollowSpacing = float64(value)
	}
	// Khoảng cách giữa hai bot cạnh nhau lúc tản. Quá nhỏ thì vẫn nhìn như chồng
	// nhau, quá lớn thì cả nhóm trải ra nhiều region và tự làm nặng server.
	if value := envInt("BOT_SPREAD_SPACING", int(config.SpreadSpacing)); value >= 32 && value <= 1000 {
		config.SpreadSpacing = float64(value)
	}
	// Khoảng cách giữa hai bot cạnh nhau khi tụ tập quanh NPC tiệm trong thành
	// thị lúc đi lang thang — xem botbehavior/hangout.go.
	if value := envInt("BOT_HANGOUT_SPACING", int(config.HangoutSpacing)); value >= 32 && value <= 1000 {
		config.HangoutSpacing = float64(value)
	}
	if value := envInt("BOT_FOLLOW_REPATH", int(config.FollowRepath)); value >= 32 && value <= 4000 {
		config.FollowRepath = float64(value)
	}
	if seconds := envInt("BOT_FOLLOW_RECHECK_SECONDS", int(config.FollowRecheck.Seconds())); seconds >= 1 && seconds <= 60 {
		config.FollowRecheck = durationSeconds(seconds)
	}
	// Hai biến này chỉ còn được đọc để tương thích file env cũ. Logic hiện tại
	// luôn chạy bộ cùng map và chỉ dùng phù khi khác SubWorld.
	if value := envInt("BOT_FOLLOW_RECALL_DISTANCE", int(config.FollowRecallDistance)); value >= 0 && value <= 100000 {
		config.FollowRecallDistance = float64(value)
	}
	if value := envInt("BOT_FOLLOW_RECALL_MIN_GAP", int(config.FollowRecallMinGap)); value >= 0 && value <= 10000 {
		config.FollowRecallMinGap = float64(value)
	}
	if seconds := envInt("BOT_TELEPORT_COOLDOWN_SECONDS", int(config.TeleportCooldown.Seconds())); seconds >= 1 {
		config.TeleportCooldown = durationSeconds(seconds)
	}
	if seconds := envInt("BOT_TELEPORT_RETRY_COOLDOWN_SECONDS", int(config.TeleportRetryCooldown.Seconds())); seconds >= 1 {
		config.TeleportRetryCooldown = durationSeconds(seconds)
	}

	if whitelist := strings.TrimSpace(os.Getenv("BOT_TEAM_WHITELIST")); whitelist != "" {
		config.TeamWhitelist = splitAndTrim(whitelist)
	}
	return config
}

// behaviorForAccount ghép cấu hình toàn tiến trình với phần riêng của từng
// nhân vật (môn phái, hệ phái) lấy từ bảng tạo nhân vật.
//
// Hai giá trị này KHÔNG phải cấu hình tiến trình: mỗi nhân vật một phái, và
// chọn rồi thì không đổi được. Chúng nằm ở bảng tài khoản cùng chỗ với tên nhân
// vật và giới tính, là nơi duy nhất biết chúng thuộc về ai.
func behaviorForAccount(record accounts.Account) botbehavior.Config {
	config := runtimeBehavior
	config.OnboardFaction = record.Faction
	config.OnboardRoute = record.Route
	// STT là chỗ của bot này trong đội hình tản. Nó phải liên tục và duy nhất —
	// đúng thứ accounts.ValidateCatalog đã bảo đảm — nên hai bot không bao giờ
	// đứng chồng lên nhau.
	config.SpreadSlot = int(record.Sequence)
	// Chỗ đứng trong hàng khi bám theo đội trưởng, để sáu con cùng đội giãn đều
	// thay vì bốc ngẫu nhiên rồi trùng nhau.
	config.TeamPosition = record.TeamPosition
	config.TeamNumber = record.TeamNumber
	if record.Faction == 0 {
		fmt.Printf("ONBOARD_NOT_CONFIGURED account=%s role=%s hint=%q\n",
			record.Username, record.RoleName,
			"thêm cột Môn phái và Hệ phái vào data_account/data.txt rồi chạy lại tools/accountpack")
		return config
	}
	// Kiểm lại một lần nữa dù accounts.Validate đã kiểm lúc nạp: dữ liệu nhúng
	// có thể được sinh từ một phiên bản bảng cũ hơn.
	if err := accounts.ValidateFaction(record); err != nil {
		fmt.Fprintf(stderrTarget, "ONBOARD_CONFIG_ERROR account=%s error=%q\n", record.Username, clean(err))
		config.OnboardFaction = 0
		config.OnboardRoute = 0
	}
	return config
}

// envBool đọc một biến môi trường kiểu bật/tắt, trả về mặc định khi không đặt.
func envBool(name string, fallback bool) bool {
	value, err := configuredBool(name, fallback)
	if err != nil {
		fmt.Fprintf(stderrTarget, "CONFIG_WARN name=%s error=%q using_default=%v\n", name, clean(err), fallback)
		return fallback
	}
	return value
}

// envInt đọc một biến môi trường kiểu số nguyên, trả về mặc định khi không đặt.
func envInt(name string, fallback int) int {
	value, err := configuredInt(name, fallback, 0, 86400)
	if err != nil {
		fmt.Fprintf(stderrTarget, "CONFIG_WARN name=%s error=%q using_default=%d\n", name, clean(err), fallback)
		return fallback
	}
	return value
}

// envFloat đọc một biến môi trường kiểu số thực, trả về mặc định khi không đặt.
func envFloat(name string, fallback float64) float64 {
	value, err := configuredFloat(name, fallback, 0, 1e9)
	if err != nil {
		fmt.Fprintf(stderrTarget, "CONFIG_WARN name=%s error=%q using_default=%g\n", name, clean(err), fallback)
		return fallback
	}
	return value
}

// splitAndTrim tách chuỗi theo dấu phẩy và bỏ khoảng trắng thừa.
func splitAndTrim(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// durationSeconds đổi số giây thành time.Duration.
func durationSeconds(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}

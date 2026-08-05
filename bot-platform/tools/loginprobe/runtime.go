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
	runtimeAdminQueue   botbehavior.AdminOperations
	runtimeItemLimiter  *botbehavior.OperationLimiter
	runtimeCraftCatalog *botbehavior.CraftCatalog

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
	if !runtimeBehavior.EnableOrganization {
		fmt.Printf("ORGANIZATION_DISABLED reason=config\n")
		return false
	}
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
		"kin_party=%d tong_party=%d server_kin_cap=%d team=%v create=%v invite=%v promote=%v office=%v travel=%v cash=%v friendship=%v\n",
		roles, kins, tongs, assistants, largestKin,
		config.KinPartySize, config.TongPartySize, config.ServerKinCap,
		config.TeamEnabled, config.CreateEnabled, config.InviteEnabled, config.PromotionEnabled,
		config.OfficeEnabled, config.TravelEnabled, config.CashGrantEnabled, config.FriendshipEnabled)
	// Tộc đông hơn cap của server là lệch DỮ LIỆU, không phải lỗi kỹ thuật: các
	// tộc còn lại vẫn chạy đúng. Cảnh báo một lần rồi đi tiếp thay vì từ chối
	// khởi động.
	if largestKin > config.ServerKinCap {
		fmt.Fprintf(stderrTarget,
			"ORGANIZATION_CAP_MISMATCH largest_kin=%d server_cap=%d hint=%q\n",
			largestKin, config.ServerKinCap,
			"nâng MEMBER_LIMITED ở cả Gameserver và Gamecenter, hoặc chuyển bớt nhân vật sang tộc khác")
	}
	return config.CreateEnabled
}

// organizationConfigFromEnvironment dựng cấu hình tổ chức từ biến môi trường.
//
// Chỉ những thứ VẬN HÀNH mới ở đây. Server figure, tên hàm RPC và mốc bạc là
// hằng số compile-time trong gsscript/grantqueue: server không kiểm khoảng hợp
// lệ của chúng, nên một giá trị sai lọt từ file cấu hình sẽ gán chức vụ bừa.
func organizationConfigFromEnvironment() organization.Config {
	config := organization.DefaultConfig()
	config.Enabled = true
	config.RequireTeamSnapshot = true
	// The master flag only creates the observer/planner. Every mutation
	// capability must be explicitly enabled by the deployment environment.
	config.TeamEnabled = envBool("BOT_ORG_TEAM", false)
	config.CreateEnabled = envBool("BOT_ORG_CREATE", false)
	config.InviteEnabled = envBool("BOT_ORG_INVITE", false)
	config.PromotionEnabled = envBool("BOT_ORG_PROMOTE", false)
	config.OfficeEnabled = envBool("BOT_ORG_OFFICE", false)
	config.TravelEnabled = envBool("BOT_ORG_TRAVEL", false)
	config.CashGrantEnabled = envBool("BOT_ORG_CASH_GRANT", false)
	config.FriendshipEnabled = envBool("BOT_ORG_FRIENDSHIP", false)
	config.ReplaceOffice = envBool("BOT_ORG_REPLACE_OFFICE", config.ReplaceOffice)
	config.RequireYangzhou = envBool("BOT_ORG_REQUIRE_YANGZHOU", config.RequireYangzhou)

	if value := envInt("BOT_ORG_KIN_PARTY_SIZE", config.KinPartySize); value > 0 {
		config.KinPartySize = value
	}
	if value := envInt("BOT_ORG_TONG_PARTY_SIZE", config.TongPartySize); value > 0 {
		config.TongPartySize = value
	}
	if value := envInt("BOT_ORG_SERVER_KIN_CAP", config.ServerKinCap); value > 0 {
		config.ServerKinCap = value
	}
	if value := envInt("BOT_ORG_KIN_MIN_LEVEL", int(config.KinCreateMinLevel)); value > 0 && value < 256 {
		config.KinCreateMinLevel = byte(value)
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
	runtimeItemLimiter = botbehavior.NewOperationLimiter(
		runtimeBehavior.ItemActionsPerSecond, runtimeBehavior.ItemActionBurst)
	runtimeVerboseLog = runtimeBehavior.EnableMovement && envBool("BOT_VERBOSE_LOG", false)
	initOrganizationDriverSpots()
	initMaterialVendorSpots()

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
	library, stats, err := mapdata.OpenLibrary(path, envInt("BOT_MAP_CACHE", 8))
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
	if !runtimeBehavior.EnableOrganization || !runtimeBehavior.EnableMovement {
		return
	}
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
	if (!runtimeBehavior.EnableCraft && !runtimeBehavior.EnableShellCraft) ||
		!runtimeBehavior.EnableMovement {
		return
	}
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

// initItemGrant mở hàng đợi cấp tài nguyên và công bố danh bạ nhân vật bot.
//
// Danh bạ là lớp bảo vệ cuối: script Lua chỉ cấp đồ cho tên có trong đó, nên
// dù một dòng yêu cầu bị sai hay còn sót lại từ lần chạy trước, nó cũng không
// thể cấp đồ cho người chơi thật.
func initItemGrant(queueDirectory string, roles []string) {
	itemEnabled := runtimeBehavior.EnableItemGrant
	cashEnabled := runtimeBehavior.EnableOrganization && runtimeBehavior.EnableOrganizationCashGrant
	if !itemEnabled && !cashEnabled {
		fmt.Printf("GRANT_QUEUE_DISABLED reason=config\n")
		return
	}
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
	// Cùng một hàng đợi phục vụ cả vật phẩm lẫn bạc, nhưng hai quyền được bật
	// độc lập. Tắt cấp item không được vô tình cắt luôn bạc lập tộc/bang.
	if itemEnabled {
		runtimeGranter = queue
	}
	if cashEnabled {
		runtimeCashGranter = queue
	}
	fmt.Printf("GRANT_QUEUE_OK dir=%q roster=%d items=%v cash=%v max_per_request=%d cash_targets=%d/%d\n",
		queueDirectory, len(roles), itemEnabled, cashEnabled, grantqueue.MaxCountPerRequest,
		grantqueue.CashCreateKin, grantqueue.CashCreateTong)
}

func initAdminOperations(queueDirectory string, records []accounts.Account) {
	if runtimeBehavior.EnableEnhanceTransfer && runtimeBehavior.EnhanceTransferRechargeThreshold <= 0 {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_CONFIG_ERROR error=%q\n",
			"BOT_ENHANCE_TRANSFER_RECHARGE_THRESHOLD must be positive when transfer is enabled")
		runtimeBehavior.EnableEnhanceTransfer = false
	}
	if runtimeBehavior.EnableShellCraft &&
		(runtimeBehavior.ShellCraftRecipeID < 1557 || runtimeBehavior.ShellCraftRecipeID > 1561) {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_CONFIG_ERROR error=%q\n",
			"BOT_SHELL_CRAFT_RECIPE_ID must be in 1557..1561 when shell craft is enabled")
		runtimeBehavior.EnableShellCraft = false
	}
	if craftCatalogRequired(runtimeBehavior) {
		catalog, catalogErr := botbehavior.LoadCraftCatalog(filepath.Dir(queueDirectory))
		if catalogErr != nil {
			fmt.Fprintf(stderrTarget, "CRAFT_CATALOG_ERROR error=%q\n", clean(catalogErr))
			runtimeBehavior.EnableCraft = false
			runtimeBehavior.EnableShellCraft = false
		} else {
			runtimeCraftCatalog = catalog
			fmt.Printf("CRAFT_CATALOG_OK gameserver=%q\n", filepath.Dir(queueDirectory))
		}
	}
	if !adminOperationsRequired(runtimeBehavior) {
		fmt.Printf("BOT_OPERATIONS_DISABLED reason=config\n")
		return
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
	if err := queue.PublishPolicy(adminqueue.Policy{
		EnhanceTransferRechargeThreshold: runtimeBehavior.EnhanceTransferRechargeThreshold,
	}); err != nil {
		fmt.Fprintf(stderrTarget, "BOT_OPERATIONS_POLICY_ERROR error=%q\n", clean(err))
		return
	}
	// Preserve unfinished request rows so the GameServer can resume WAL-backed
	// operations after the bot process restarts. Completed rows are compacted by
	// adminqueue as new requests are appended.
	runtimeAdminQueue = queue
	fmt.Printf("BOT_OPERATIONS_OK dir=%q roster=%d craft=%v shell_craft=%v shell_trade=%v daily=%v forge=%v repair=%v exchange=%v transfer=%v transfer_threshold=%d\n",
		queueDirectory, len(roster), runtimeBehavior.EnableCraft, runtimeBehavior.EnableShellCraft,
		runtimeBehavior.EnableShellTrade, runtimeBehavior.EnableDailyPartyResource,
		runtimeBehavior.EnableForge, runtimeBehavior.EnableRepair,
		runtimeBehavior.EnableCrystalExchange, runtimeBehavior.EnableEnhanceTransfer,
		runtimeBehavior.EnhanceTransferRechargeThreshold)
}

func adminOperationsRequired(config botbehavior.Config) bool {
	return config.EnableCraft || config.EnableShellCraft || config.EnableShellTrade ||
		config.EnableDailyPartyResource || config.EnableForge || config.EnableRepair ||
		config.EnableCrystalExchange || config.EnableEnhanceTransfer
}

func craftCatalogRequired(config botbehavior.Config) bool {
	return config.EnableCraft || config.EnableShellCraft || config.EnableAutoEquip ||
		config.EnableForge || config.EnableEnhanceTransfer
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
	config.EnableTeam = envBool("BOT_TEAM_AUTO_ACCEPT", false)
	config.EnableMovement = envBool("BOT_MOVEMENT", false)
	config.EnableMount = envBool("BOT_MOUNT", false)
	config.EnableSpread = envBool("BOT_SPREAD", false)
	config.EnableFollowLeader = envBool("BOT_FOLLOW_LEADER", false)
	config.EnableTeleportItem = envBool("BOT_TELEPORT_ITEM", false)
	config.EnableItemGrant = envBool("BOT_ITEM_GRANT", false)
	config.EnableAutoEquip = envBool("BOT_AUTO_EQUIP", false)
	config.EnableCraft = envBool("BOT_CRAFT", false)
	config.EnableShellCraft = envBool("BOT_SHELL_CRAFT", false)
	config.EnableShellTrade = envBool("BOT_SHELL_TRADE", false)
	config.EnableDailyPartyResource = envBool("BOT_DAILY_PARTY_RESOURCE", false)
	config.EnableForge = envBool("BOT_FORGE", false)
	config.EnableRepair = envBool("BOT_REPAIR", false)
	config.EnableCrystalExchange = envBool("BOT_CRYSTAL_EXCHANGE", false)
	config.EnableEnhanceTransfer = envBool("BOT_ENHANCE_TRANSFER", false)
	if value := envInt("BOT_CRAFT_COUNT", config.CraftCount); value >= 1 && value <= 16 {
		config.CraftCount = value
	}
	if value := envInt("BOT_SHELL_CRAFT_RECIPE_ID", 0); value >= 1557 && value <= 1561 {
		config.ShellCraftRecipeID = uint16(value)
	}
	if value := envInt("BOT_SHELL_CRAFT_COUNT", config.ShellCraftCount); value >= 1 && value <= 16 {
		config.ShellCraftCount = value
	}
	if value := envInt("BOT_ENHANCE_TRANSFER_RECHARGE_THRESHOLD", 0); value > 0 {
		config.EnhanceTransferRechargeThreshold = value
	}
	if value := envInt("BOT_ITEM_ACTIONS_PER_SECOND", config.ItemActionsPerSecond); value > 0 && value <= 100 {
		config.ItemActionsPerSecond = value
	}
	if value := envInt("BOT_ITEM_ACTION_BURST", config.ItemActionBurst); value > 0 && value <= 20 {
		config.ItemActionBurst = value
	}
	if seconds := envInt("BOT_ITEM_WORKFLOW_INTERVAL_SECONDS",
		int(config.ItemWorkflowInterval.Seconds())); seconds >= 60 {
		config.ItemWorkflowInterval = durationSeconds(seconds)
	}
	if seconds := envInt("BOT_LOGIN_SNAPSHOT_SETTLE_SECONDS",
		int(config.LoginSnapshotSettle.Seconds())); seconds >= 0 && seconds <= 60 {
		config.LoginSnapshotSettle = durationSeconds(seconds)
	}
	// Phần tổ chức tắt sẵn: nó gửi những lệnh không quay lại được (tạo tộc, tạo
	// bang, bổ nhiệm chức vụ) và tiêu tiền thật của nhân vật.
	config.EnableOrganization = envBool("BOT_ORGANIZATION", config.EnableOrganization)
	config.EnableOrganizationCashGrant = envBool("BOT_ORG_CASH_GRANT", false)
	// Công tắc dừng khẩn cho phần khởi tạo nhân vật. Môn phái và hệ phái KHÔNG
	// đặt qua biến môi trường: chúng là thuộc tính của từng nhân vật, nằm ở
	// bảng tạo nhân vật, không phải cấu hình tiến trình.
	config.EnableOnboard = envBool("BOT_ONBOARD", false)
	config.OnboardExistingRole = envBool("BOT_ONBOARD_EXISTING_ROLE", config.OnboardExistingRole)
	config.OnboardHorse = envBool("BOT_ONBOARD_HORSE", false)
	// Tên ngựa là sở thích chứ không phải ràng buộc: bốn con trong dây cương chỉ
	// khác tạo hình, nên nó ở biến môi trường chứ không ở bảng tạo nhân vật.
	config.OnboardHorseName = strings.TrimSpace(os.Getenv("BOT_ONBOARD_HORSE_NAME"))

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
	if !config.EnableOnboard {
		return config
	}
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

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	_ "time/tzdata"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/grantqueue"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gsfightplan"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/mapdata"
	"kiemthe/bot-platform/bot-runtime/organization"
	"kiemthe/bot-platform/bot-runtime/rolename"
)

// Trạng thái dùng chung cho mọi phiên bot trong tiến trình. Bảng protocol và
// dữ liệu địa hình chỉ nạp một lần rồi dùng chung: chúng chỉ đọc, không đổi.
var (
	runtimeProtocolTable          = gsprotocol.NewTable()
	runtimeRouter                 botbehavior.Router
	runtimeBehavior               = botbehavior.CharacterStateOnlyConfig()
	runtimeGameEnterTimeout       = 60 * time.Second
	runtimeGSHandoffMax           = 3
	runtimeGSHandoffTimeout       = 45 * time.Second
	runtimeGSHandoffConcurrent    = 16
	runtimeGSHandoffInterval      = 20 * time.Millisecond
	runtimeProtocolAnomalyLimit   = 3
	runtimeProtocolAnomalyWindow  = 30 * time.Second
	runtimeNetworkSummaryInterval = 60 * time.Second
	runtimeMapLibrary             *mapdata.Library
	runtimeGranter                botbehavior.ItemGranter
	runtimeCashGranter            botbehavior.CashGranter
	// Giữ dưới dạng interface để giá trị zero thực sự là nil khi các nghiệp vụ
	// server chưa bật; con trỏ *adminqueue.Queue nil đặt trong interface vẫn khác nil.
	runtimeAdminQueue      botbehavior.AdminOperations
	runtimeItemLimiter     *botbehavior.OperationLimiter
	runtimePacketLimiter   *botbehavior.PacketLimiter
	runtimeGSPacketBudgets = newGSPacketBudgetRegistry(0, 0, 0, 0)
	runtimeCraftCatalog    *botbehavior.CraftCatalog
	runtimeFightPlan       *gsfightplan.Data
	runtimeSpreadMapSlots  map[string]int

	// runtimeCoordinator là bộ điều phối tổ chức DÙNG CHUNG cho cả tiến trình.
	// Đúng một cái: việc chọn đội hình lập tộc cần nhìn nhiều phiên cùng lúc.
	runtimeCoordinator *organization.Coordinator
	// runtimeGeneration cấp số thế hệ cho từng lần một phiên vào game, để
	// coordinator bỏ được ảnh chụp của phiên đã chết.
	runtimeGeneration atomic.Uint64

	// stderrTarget tách ra để phần còn lại của package ghi lỗi qua một đường duy nhất.
	stderrTarget = os.Stderr
)

const (
	runtimeGSPacketRate      = 240
	runtimeGSPacketBurst     = 48
	runtimeGSCombatCostRate  = 180
	runtimeGSCombatCostBurst = 48
	runtimeMapCacheSize      = 20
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
	config := organizationConfigFromCode()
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

// organizationConfigFromCode keeps organization behavior in the binary. The
// local env file is operational configuration and cannot change character FSMs.
func organizationConfigFromCode() organization.Config {
	config := organization.DefaultConfig()
	config.RequireTeamSnapshot = true
	config.FriendshipPacketsPerSecond = shardFleetFloat(config.FriendshipPacketsPerSecond)
	config.FriendshipPacketBurst = shardFleetInt(config.FriendshipPacketBurst)
	fmt.Printf("ORG_SCALE_OK kin_members=%d tong_kins=%d kin_party_size=%d tong_party_size=%d\n",
		config.ServerKinCap, config.TongKinCap, config.KinPartySize, config.TongPartySize)
	return config
}

// initRuntime loads runtime behavior and the terrain database. Release builds
// accept only the protected executable overlay; local diagnostics use the raw
// database packaged beside the executable.
func initRuntime() error {
	runtimeBehavior = behaviorConfigFromCode()
	if err := loadActivitySchedule(&runtimeBehavior); err != nil {
		return err
	}
	if runtimeBehavior.Phase7WorldBossEnabled {
		if err := botbehavior.ValidateWorldBossSchedule(runtimeBehavior.Phase7ScheduleTimezone); err != nil {
			return err
		}
	}
	if !runtimeBehavior.IsEventRollout() {
		return fmt.Errorf("behavior profile %q violated its fail-closed feature set",
			botbehavior.BehaviorProfileEventRollout)
	}
	fmt.Printf("ROLE_NAME_POLICY_OK windows_code_page=65001 max_display_width=%d char_show_width=2 width_rule=codepoint_lte_255_one\n",
		rolename.MaxServerDisplayWidth)
	enforceReleaseBehaviorSafety(&runtimeBehavior)
	applyShardFleetBehaviorBudget(&runtimeBehavior)
	if !runtimeBehavior.IsEventRollout() {
		return fmt.Errorf("behavior profile %q was widened during runtime normalization",
			botbehavior.BehaviorProfileEventRollout)
	}
	if runtimeBehavior.CombatCast {
		if err := verifyCombatCostSources(); err != nil {
			return err
		}
	}
	gameEnterTimeoutSeconds := int(runtimeGameEnterTimeout / time.Second)
	fmt.Printf("GAME_ENTER_TIMEOUT_OK seconds=%d source=code\n", gameEnterTimeoutSeconds)
	handoffTimeoutSeconds := int(runtimeGSHandoffTimeout / time.Second)
	handoffIntervalMs := int(runtimeGSHandoffInterval / time.Millisecond)
	runtimeGSHandoffConcurrent = shardFleetInt(runtimeGSHandoffConcurrent)
	runtimeGSHandoffInterval = shardFleetInterval(time.Duration(handoffIntervalMs) * time.Millisecond)
	fmt.Printf("GS_HANDOFF_GUARD_OK max=%d timeout_seconds=%d concurrent=%d interval_ms=%d\n",
		runtimeGSHandoffMax, handoffTimeoutSeconds, runtimeGSHandoffConcurrent,
		int(runtimeGSHandoffInterval/time.Millisecond))
	protocolAnomalyWindowSeconds := int(runtimeProtocolAnomalyWindow / time.Second)
	runtimeProtocolAnomalyWindow = time.Duration(protocolAnomalyWindowSeconds) * time.Second
	fmt.Printf("GS_PROTOCOL_GUARD_OK threshold=%d window_seconds=%d action=reconnect\n",
		runtimeProtocolAnomalyLimit, protocolAnomalyWindowSeconds)
	networkSummarySeconds := int(runtimeNetworkSummaryInterval / time.Second)
	runtimeNetworkSummaryInterval = time.Duration(networkSummarySeconds) * time.Second
	botbehavior.ConfigureProcessSkillAllocationAdmission(
		runtimeBehavior.SkillResetStartsPerSecond, runtimeBehavior.SkillResetStartBurst)
	runtimeItemLimiter = botbehavior.NewOperationLimiter(
		runtimeBehavior.ItemActionLimiterEnabled,
		runtimeBehavior.ItemActionsPerSecond, runtimeBehavior.ItemActionBurst)
	runtimePacketLimiter = botbehavior.NewPacketLimiter(
		runtimeBehavior.PacketsPerSecond, runtimeBehavior.PacketBurst)
	gsPacketRate := runtimeGSPacketRate
	gsPacketBurst := runtimeGSPacketBurst
	gsCombatCostRate := runtimeGSCombatCostRate
	gsCombatCostBurst := runtimeGSCombatCostBurst
	if releaseBuild {
		gsPacketRate, gsPacketBurst = releaseBudgetPair(
			"gs_packet_budget", gsPacketRate, gsPacketBurst, 240, 48)
		gsCombatCostRate, gsCombatCostBurst = releaseBudgetPair(
			"gs_combat_cost_budget", gsCombatCostRate, gsCombatCostBurst, 180, 48)
	}
	gsPacketRate = shardFleetInt(gsPacketRate)
	gsPacketBurst = shardFleetInt(gsPacketBurst)
	gsCombatCostRate = shardFleetInt(gsCombatCostRate)
	gsCombatCostBurst = shardFleetInt(gsCombatCostBurst)
	runtimeGSPacketBudgets = newGSPacketBudgetRegistry(
		gsPacketRate, gsPacketBurst, gsCombatCostRate, gsCombatCostBurst, runtimeNetworkSummaryInterval)
	fmt.Printf("SOAK_NETWORK_METRICS_OK summary_seconds=%d max_gs=%d scope=per_gs\n",
		networkSummarySeconds, maxTrackedGameServers)
	if runtimePacketLimiter != nil || gsPacketRate > 0 && gsPacketBurst > 0 ||
		gsCombatCostRate > 0 && gsCombatCostBurst > 0 {
		fmt.Printf("PACKET_BUDGET_OK process_rate=%d process_burst=%d gs_rate=%d gs_burst=%d gs_combat_cost_rate=%d gs_combat_cost_burst=%d network_summary_seconds=%d\n",
			runtimeBehavior.PacketsPerSecond, runtimeBehavior.PacketBurst, gsPacketRate, gsPacketBurst,
			gsCombatCostRate, gsCombatCostBurst, networkSummarySeconds)
	} else {
		fmt.Fprintln(stderrTarget,
			"PACKET_BUDGET_WARN process=disabled gs=disabled gs_combat_cost=disabled risk=outbound_burst_unbounded")
	}
	runtimeFightPlan = nil
	requiresFightPlan := runtimeBehavior.CombatShadow || runtimeBehavior.CombatCast ||
		runtimeBehavior.ProgressionAllocateEnabled || runtimeBehavior.ProgressionBookEnabled ||
		runtimeBehavior.ProgressionFormationEnabled || runtimeBehavior.ProgressionAuraEnabled
	if requiresFightPlan {
		plan := gsfightplan.Canonical()
		if err := gsfightplan.Validate(*plan); err != nil {
			return fmt.Errorf("fight plan invalid for enabled progression: %w", err)
		}
		runtimeFightPlan = plan
		fmt.Printf("FIGHTPLAN_OK schema=%s source_sha256=%s profiles=%d catalog_rows=%d unsupported_rows=%d\n",
			plan.SchemaVersion, plan.SourceSHA256, len(plan.Profiles), len(plan.Catalog), len(plan.UnsupportedCatalog))
	}
	initOrganizationDriverSpots()
	initMaterialVendorSpots()
	initForgeMasterSpots()
	initMoneyBankSpots()
	if err := logBehaviorProfile(runtimeBehavior); err != nil {
		return err
	}
	initChatKnowledge()

	fixed, dynamic := runtimeProtocolTable.Counts()
	fmt.Printf("PROTOCOL_TABLE_OK entries=%d fixed=%d dynamic=%d verified_overrides=%v\n",
		runtimeProtocolTable.Len(), fixed, dynamic, runtimeProtocolTable.VerifiedIDs())

	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable for protected mapdata: %w", err)
	}
	maxLoadedMaps := runtimeMapCacheSize
	var library *mapdata.Library
	var stats mapdata.LibraryStats
	var mapSource string
	if releaseBuild {
		var mapInfo mapdata.ProtectedMapInfo
		library, stats, mapInfo, err = mapdata.OpenProtectedLibrary(executable, maxLoadedMaps)
		if err != nil {
			return fmt.Errorf("open protected mapdata: %w", err)
		}
		mapSource = fmt.Sprintf("embedded_memory sha256=%x", mapInfo.SHA256)
	} else {
		mapPath := filepath.Join(filepath.Dir(executable), "mapdata.db")
		library, stats, err = mapdata.OpenLibrary(mapPath, maxLoadedMaps)
		if err != nil {
			return fmt.Errorf("open local mapdata %q: %w", mapPath, err)
		}
		mapSource = mapPath
	}
	runtimeMapLibrary = library
	runtimeRouter = library
	fmt.Printf("MAPDATA_OK source=%s maps=%d resources=%d traps=%d manifest=%s\n",
		mapSource, stats.Maps, stats.Resources, stats.Traps, stats.Manifest)
	return nil
}

func enforceReleaseBehaviorSafety(config *botbehavior.Config) {
	if !releaseBuild || config == nil {
		return
	}
	defaults := botbehavior.DefaultConfig()
	adjusted := make([]string, 0, 12)
	clampFloat := func(name string, current *float64, ceiling float64) {
		if *current < 0 {
			*current = 0
			adjusted = append(adjusted, name)
		} else if *current > ceiling {
			*current = ceiling
			adjusted = append(adjusted, name)
		}
	}
	clampLane := func(name string, enabled bool, current *float64, ceiling float64) {
		if !enabled {
			if *current != 0 {
				*current = 0
				adjusted = append(adjusted, name)
			}
			return
		}
		clampFloat(name, current, ceiling)
	}
	if !config.CombatShadow || !config.CombatCast {
		config.MaxConcurrentEngaged = 0
		config.AuraDamageQuota = 0
	} else if config.MaxConcurrentEngaged <= 0 ||
		config.MaxConcurrentEngaged > defaults.MaxConcurrentEngaged {
		config.MaxConcurrentEngaged = defaults.MaxConcurrentEngaged
		adjusted = append(adjusted, "MaxConcurrentEngaged")
	}
	clampLane("CombatBudgetPerSecond", config.CombatGovernorEnabled,
		&config.CombatBudgetPerSecond, defaults.CombatBudgetPerSecond)
	clampLane("ProgressionBudgetPerSecond", config.ProgressionGovernorEnabled,
		&config.ProgressionBudgetPerSecond, defaults.ProgressionBudgetPerSecond)
	clampLane("MovementBudgetPerSecond", config.MovementGovernorEnabled,
		&config.MovementBudgetPerSecond, defaults.MovementBudgetPerSecond)
	clampLane("DialogBudgetPerSecond", config.DialogGovernorEnabled,
		&config.DialogBudgetPerSecond, defaults.DialogBudgetPerSecond)
	clampLane("ItemBudgetPerSecond", config.ItemGovernorEnabled,
		&config.ItemBudgetPerSecond, defaults.ItemBudgetPerSecond)
	clampLane("SnapshotBudgetPerSecond", config.SnapshotGovernorEnabled,
		&config.SnapshotBudgetPerSecond, defaults.SnapshotBudgetPerSecond)
	if config.CombatGovernorEnabled || config.ProgressionGovernorEnabled || config.MovementGovernorEnabled ||
		config.DialogGovernorEnabled || config.ItemGovernorEnabled ||
		config.SnapshotGovernorEnabled {
		clampFloat("GovernorBurst", &config.GovernorBurst, defaults.GovernorBurst)
	} else {
		config.GovernorBurst = 0
	}
	config.PacketsPerSecond, config.PacketBurst = releaseBudgetPair(
		"process_packet_budget", config.PacketsPerSecond, config.PacketBurst,
		defaults.PacketsPerSecond, defaults.PacketBurst)
	if len(adjusted) > 0 {
		fmt.Printf("RELEASE_FLEET_SAFETY_CLAMPED keys=%s reason=gs_x86_address_space\n",
			strings.Join(adjusted, ","))
	}
}

func releaseBudgetPair(name string, rate, burst, maxRate, maxBurst int) (int, int) {
	adjusted := false
	if rate <= 0 || rate > maxRate {
		rate = maxRate
		adjusted = true
	}
	if burst <= 0 || burst > maxBurst {
		burst = maxBurst
		adjusted = true
	}
	if adjusted {
		fmt.Printf("RELEASE_BUDGET_CLAMPED name=%s rate=%d burst=%d reason=gs_x86_address_space\n",
			name, rate, burst)
	}
	return rate, burst
}

func initChatKnowledge() {
	checked := make([]string, 0, 8)
	for _, gameServerRoot := range gameServerDirectories() {
		if !isOperationalGameServerDirectory(gameServerRoot) {
			continue
		}
		settingRoot := filepath.Join(gameServerRoot, "setting")
		checked = append(checked, settingRoot)
		index, stats, err := gschat.LoadKnowledge(settingRoot)
		if err != nil {
			fmt.Fprintf(stderrTarget, "CHAT_KNOWLEDGE_SETTING_ERROR path=%q error=%q\n",
				settingRoot, clean(err))
			continue
		}
		gschat.ConfigureKnowledge(index)
		fmt.Printf("CHAT_KNOWLEDGE_OK path=%q maps=%d npc_aliases=%d npc_spawns=%d item_aliases=%d item_rows=%d items_truncated=%t skill_aliases=%d skill_rows=%d skills_truncated=%t source_sha256=%s\n",
			settingRoot, stats.Maps, stats.NPCAliases, stats.NPCSpawns,
			stats.ItemAliases, stats.ItemRows, stats.ItemsTruncated,
			stats.SkillAliases, stats.SkillRows, stats.SkillsTruncated,
			stats.SourceSHA256)
		return
	}
	fmt.Fprintf(stderrTarget, "CHAT_KNOWLEDGE_MISSING checked=%q\n", strings.Join(checked, ","))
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

func initRemoteAdminOperations(queueDirectory string, records []accounts.Account,
	operations botbehavior.AdminOperations) {
	catalog, catalogErr := botbehavior.LoadCraftCatalog(filepath.Dir(queueDirectory))
	if catalogErr != nil {
		fmt.Fprintf(stderrTarget, "CRAFT_CATALOG_ERROR error=%q\n", clean(catalogErr))
		runtimeCraftCatalog = nil
	} else {
		runtimeCraftCatalog = catalog
		fmt.Printf("CRAFT_CATALOG_OK gameserver=%q\n", filepath.Dir(queueDirectory))
	}
	runtimeAdminQueue = operations
	fmt.Printf("BOT_OPERATIONS_OK mode=shard_proxy roster=%d catalog=%v\n",
		len(records), runtimeCraftCatalog != nil)
}

// closeRuntime giải phóng bản SQLite chỉ tồn tại trong RAM.
func closeRuntime() {
	if runtimeMapLibrary != nil {
		_ = runtimeMapLibrary.Close()
		runtimeMapLibrary = nil
	}
}

// behaviorConfigFromCode is the single ordered source of character behavior.
// Machine-local env files remain limited to deployment and diagnostics.
//
// Hồ sơ phải khớp với bộ kiểm fail-closed mà initRuntime dùng
// (IsYoulongRollout). Trả về CharacterStateOnlyConfig ở đây là worker chết ngay
// lúc khởi động với STARTUP_ERROR, không phiên bot nào được tạo.
func behaviorConfigFromCode() botbehavior.Config {
	return botbehavior.EventRolloutConfig()
}

// loadActivitySchedule nạp lịch hoạt động — nguồn CHÍNH là bảng
// activity_schedule trong DB state (xem schedule_db.go). Bảng trống thì gieo
// hạt từ lịch mặc định nhúng sẵn trong exe, hoặc từ activity-schedule.json nếu
// ai đó cố tình đặt cạnh exe (đường dành cho dev). Lịch thiếu, sai timezone hay
// thiếu hoạt động bắt buộc đều CHẶN khởi động — sửa hỏng trong DB thì bot từ
// chối chạy chứ không chạy với lịch sai.
func loadActivitySchedule(config *botbehavior.Config) error {
	if config == nil {
		return fmt.Errorf("activity schedule: behavior config is nil")
	}
	fileName := strings.TrimSpace(config.Phase7ScheduleFile)
	if fileName == "" || filepath.Base(fileName) != fileName {
		return fmt.Errorf("activity schedule: invalid code-controlled file name %q", fileName)
	}

	seed, seedSource, err := activityScheduleSeed(fileName)
	if err != nil {
		return err
	}

	store := gameStateStoreVar
	schedule := seed
	source := seedSource
	if store != nil {
		if _, seedErr := seedScheduleIfEmpty(store, seed, seedSource); seedErr != nil {
			return fmt.Errorf("activity schedule: gieo hạt vào DB: %w", seedErr)
		}
		rows := store.ActivityRules()
		if len(rows) == 0 {
			return fmt.Errorf("activity schedule: bảng activity_schedule vẫn trống sau khi gieo hạt")
		}
		revision := seed.Revision
		if stored := strings.TrimSpace(store.ConfigValue(scheduleRevisionConfigKey)); stored != "" {
			if parsed, parseErr := strconv.ParseUint(stored, 10, 64); parseErr == nil && parsed > 0 {
				revision = parsed
			}
		}
		timezone := strings.TrimSpace(store.ConfigValue(scheduleTimezoneConfigKey))
		if timezone == "" {
			// DB tạo trước bản này chưa lưu timezone: ghi lại một lần cho các
			// lần sau đọc thẳng từ DB, khỏi phụ thuộc hạt giống.
			timezone = seed.Timezone
			store.SetConfig(scheduleTimezoneConfigKey, timezone)
		}
		schedule, err = scheduleFromRows(rows, revision, timezone)
		if err != nil {
			return fmt.Errorf("activity schedule: dựng lịch từ DB: %w", err)
		}
		source = "db:activity_schedule"
	}

	if err := validateActivitySchedule(schedule, config.Phase7ScheduleTimezone, source); err != nil {
		return err
	}

	config.Phase7ScheduleRevision = strconv.FormatUint(schedule.Revision, 10)
	config.Phase7Schedule = schedule
	fmt.Printf("PHASE7_SCHEDULE_OK source=%q revision=%d timezone=%q activities=%d sha256=%s\n",
		source, schedule.Revision, schedule.Timezone, len(schedule.Activities), scheduleDigest(schedule))
	return nil
}

// activityScheduleSeed lấy lịch dùng để gieo hạt: file cạnh exe nếu có (dev),
// còn lại là lịch mặc định nhúng trong exe. Gói phát hành KHÔNG còn kèm file
// json nữa — dữ liệu đã nằm trong DB.
func activityScheduleSeed(fileName string) (gsactivity.ScheduleConfig, string, error) {
	executable, err := os.Executable()
	if err != nil {
		return gsactivity.ScheduleConfig{}, "", fmt.Errorf("activity schedule: resolve executable: %w", err)
	}
	path := filepath.Join(filepath.Dir(executable), fileName)
	info, statErr := os.Stat(path)
	if statErr == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 1<<20 {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return gsactivity.ScheduleConfig{}, "", fmt.Errorf("read activity schedule %q: %w", path, readErr)
		}
		schedule, parseErr := gsactivity.ParseScheduleJSON(data)
		if parseErr != nil {
			return gsactivity.ScheduleConfig{}, "", fmt.Errorf("parse activity schedule %q: %w", path, parseErr)
		}
		return schedule, path, nil
	}
	schedule, embedErr := embeddedScheduleSeed()
	if embedErr != nil {
		return gsactivity.ScheduleConfig{}, "", embedErr
	}
	return schedule, "embedded", nil
}

// validateActivitySchedule giữ nguyên bộ kiểm tra fail-closed của bản đọc file:
// đúng timezone, chỉ bật các hoạt động được hỗ trợ, và đủ ba hoạt động bắt buộc.
func validateActivitySchedule(schedule gsactivity.ScheduleConfig, requiredTimezone, source string) error {
	if schedule.Revision == 0 {
		return fmt.Errorf("activity schedule %q has no revision", source)
	}
	if strings.TrimSpace(schedule.Timezone) == "" || schedule.Timezone != requiredTimezone {
		return fmt.Errorf("activity schedule %q timezone %q does not match required %q",
			source, schedule.Timezone, requiredTimezone)
	}
	if err := schedule.Validate(); err != nil {
		return fmt.Errorf("activity schedule %q: %w", source, err)
	}
	required := map[gsactivity.ActivityID]bool{
		gsactivity.ActivityWorldBoss:   false,
		gsactivity.ActivityTongKim:     false,
		gsactivity.ActivityBachHoDuong: false,
	}
	for _, activity := range schedule.Activities {
		group := activity.Activity
		switch group {
		case gsactivity.ActivityWorldBoss55, gsactivity.ActivityWorldBoss75,
			gsactivity.ActivityWorldBoss95:
			group = gsactivity.ActivityWorldBoss
		}
		if !activity.Enabled {
			continue
		}
		if _, allowed := required[group]; !allowed {
			return fmt.Errorf("activity schedule %q enables unsupported activity %q", source, activity.Activity)
		}
		required[group] = true
	}
	for activity, enabled := range required {
		if !enabled {
			return fmt.Errorf("activity schedule %q does not enable required activity %q", source, activity)
		}
	}
	return nil
}

func logBehaviorProfile(config botbehavior.Config) error {
	encoded, err := json.Marshal(config)
	if err != nil {
		return fmt.Errorf("encode behavior profile: %w", err)
	}
	digest := sha256.Sum256(encoded)
	// Banner phải nói ĐÚNG cái đang bật. Bản cũ in cứng combat=false
	// activities=false, nên sau khi mở Mật Thất Du Long thì dòng này thành sai
	// sự thật — mà đây chính là dòng dùng để đối chiếu hồ sơ lúc soak.
	fmt.Printf("BEHAVIOR_PROFILE_OK source=code profile=%s sha256=%x combat_cast=%t pk=true world_boss=%t tong_kim=%t bhd=%t youlong=%t chat=%t progression_allocate=%t progression_book=%t progression_formation=%t progression_aura=%t progression_governor=%t\n",
		botbehavior.BehaviorProfileEventRollout, digest,
		config.CombatCast, config.Phase7WorldBossEnabled, config.Phase7TongKimEnabled,
		config.Phase7BHDEnabled,
		config.Phase8YoulongEnabled, config.ChatEnabled,
		config.ProgressionAllocateEnabled, config.ProgressionBookEnabled,
		config.ProgressionFormationEnabled, config.ProgressionAuraEnabled,
		config.ProgressionGovernorEnabled)
	return nil
}

func applyShardFleetBehaviorBudget(config *botbehavior.Config) {
	if config == nil || runtimeShardBudgetCount <= 1 {
		return
	}
	// Endpoint-scoped lanes are process-local. When several loginprobe
	// processes connect to the same GS, leaving the full rate in every process
	// multiplies the server load by the active shard count.
	config.SkillPointBudgetPerSecond = shardFleetInt(config.SkillPointBudgetPerSecond)
	config.SkillResetStartsPerSecond = shardFleetFloat(config.SkillResetStartsPerSecond)
	config.SkillResetStartBurst = shardFleetInt(config.SkillResetStartBurst)
	config.AuraDamageQuota = shardFleetInt(config.AuraDamageQuota)
	if config.MaxConcurrentEngaged > 0 {
		config.MaxConcurrentEngaged = shardFleetInt(config.MaxConcurrentEngaged)
	}
	config.CombatBudgetPerSecond = shardFleetFloat(config.CombatBudgetPerSecond)
	config.ProgressionBudgetPerSecond = shardFleetFloat(config.ProgressionBudgetPerSecond)
	config.MovementBudgetPerSecond = shardFleetFloat(config.MovementBudgetPerSecond)
	config.DialogBudgetPerSecond = shardFleetFloat(config.DialogBudgetPerSecond)
	config.ItemBudgetPerSecond = shardFleetFloat(config.ItemBudgetPerSecond)
	config.SnapshotBudgetPerSecond = shardFleetFloat(config.SnapshotBudgetPerSecond)
	config.GovernorBurst = shardFleetFloat(config.GovernorBurst)
	config.PacketsPerSecond = shardFleetInt(config.PacketsPerSecond)
	config.PacketBurst = shardFleetInt(config.PacketBurst)
	config.ItemActionsPerSecond = shardFleetInt(config.ItemActionsPerSecond)
	config.ItemActionBurst = shardFleetInt(config.ItemActionBurst)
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
	config.TongKimCamp = uint8(record.TongKimCamp)
	config.HomeMapID = record.HomeMapID
	config.HomeMapName = record.HomeMapName
	// STT là chỗ của bot này trong đội hình tản. Nó phải liên tục và duy nhất —
	// đúng thứ accounts.ValidateCatalog đã bảo đảm — nên hai bot không bao giờ
	// đứng chồng lên nhau.
	config.SpreadSlot = int(record.Sequence)
	config.SpreadMapSlot = runtimeSpreadMapSlots[strings.ToLower(record.Username)]
	if config.SpreadMapSlot <= 0 {
		config.SpreadMapSlot = config.SpreadSlot
	}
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

// configureMapSpreadSlots assigns a compact 1-based formation independently
// for every home map. It uses the full catalog even in shard mode so positions
// stay stable when the fleet is repartitioned.
func configureMapSpreadSlots(records []accounts.Account) {
	ordered := append([]accounts.Account(nil), records...)
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].Sequence != ordered[right].Sequence {
			return ordered[left].Sequence < ordered[right].Sequence
		}
		return ordered[left].Username < ordered[right].Username
	})
	counters := make(map[int32]int)
	slots := make(map[string]int, len(ordered))
	maxSlots := 0
	for _, record := range ordered {
		if record.HomeMapID <= 0 || strings.TrimSpace(record.Username) == "" {
			continue
		}
		counters[record.HomeMapID]++
		slot := counters[record.HomeMapID]
		slots[strings.ToLower(record.Username)] = slot
		if slot > maxSlots {
			maxSlots = slot
		}
	}
	runtimeSpreadMapSlots = slots
	fmt.Printf("SPREAD_CATALOG_OK maps=%d roles=%d max_map_slots=%d scope=home_map\n",
		len(counters), len(slots), maxSlots)
}

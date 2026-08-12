package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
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
)

// Trạng thái dùng chung cho mọi phiên bot trong tiến trình. Bảng protocol và
// dữ liệu địa hình chỉ nạp một lần rồi dùng chung: chúng chỉ đọc, không đổi.
var (
	runtimeProtocolTable          = gsprotocol.NewTable()
	runtimeRouter                 botbehavior.Router
	runtimeBehavior               = botbehavior.DefaultConfig()
	runtimeVerboseLog             bool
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
	config.FriendshipPacketsPerSecond = shardFleetFloat(config.FriendshipPacketsPerSecond)
	config.FriendshipPacketBurst = shardFleetInt(config.FriendshipPacketBurst)

	// Quy mô tổ chức tuỳ theo từng server. Trần lấy đúng theo hằng số server đang
	// chạy, vượt quá thì server từ chối trong im lặng và không có cách nào phân
	// biệt với các lý do thất bại khác khi đọc log:
	//   Gameserver/script/kin/kindef.lua   MEMBER_LIMITED = 42  (người / tộc)
	//   Gamecenter/script/tong/tongdef.lua MAX_KIN_NUM    = 4   (tộc / bang)
	// Giá trị ngoài khoảng bị bỏ qua và giữ mặc định, có log để đối chiếu.
	kinMembers := envInt("BOT_ORG_KIN_MEMBERS", config.ServerKinCap)
	if kinMembers >= 1 && kinMembers <= organizationServerKinMemberCap {
		config.ServerKinCap = kinMembers
	} else if kinMembers != config.ServerKinCap {
		fmt.Fprintf(stderrTarget, "ORG_CONFIG_IGNORED key=%q value=%d allowed=\"1..%d\"\n",
			"BOT_ORG_KIN_MEMBERS", kinMembers, organizationServerKinMemberCap)
	}
	tongKins := envInt("BOT_ORG_TONG_KINS", config.TongKinCap)
	if tongKins >= 1 && tongKins <= organizationServerTongKinCap {
		config.TongKinCap = tongKins
	} else if tongKins != config.TongKinCap {
		fmt.Fprintf(stderrTarget, "ORG_CONFIG_IGNORED key=%q value=%d allowed=\"1..%d\"\n",
			"BOT_ORG_TONG_KINS", tongKins, organizationServerTongKinCap)
	}
	fmt.Printf("ORG_SCALE_OK kin_members=%d tong_kins=%d kin_party_size=%d tong_party_size=%d\n",
		config.ServerKinCap, config.TongKinCap, config.KinPartySize, config.TongPartySize)
	return config
}

// Trần cứng của server đang chạy. Không đọc từ env: đây là hằng số phía server,
// nếu bot tự nới thì mọi lệnh vượt trần đều bị từ chối mà không báo lý do.
const (
	organizationServerKinMemberCap = 42
	organizationServerTongKinCap   = 4
)

// initRuntime loads runtime behavior and the terrain database. Release builds
// accept only the protected executable overlay; local diagnostics use the raw
// database packaged beside the executable.
func initRuntime() error {
	runtimeBehavior = behaviorConfigFromEnvironment()
	enforceReleaseBehaviorSafety(&runtimeBehavior)
	applyShardFleetBehaviorBudget(&runtimeBehavior)
	if runtimeBehavior.CombatCast {
		if err := verifyCombatCostSources(); err != nil {
			return err
		}
	}
	gameEnterTimeoutSeconds := envInt("BOT_GAME_ENTER_TIMEOUT_SECONDS", 60)
	if gameEnterTimeoutSeconds < 10 || gameEnterTimeoutSeconds > 120 {
		gameEnterTimeoutSeconds = 60
	}
	runtimeGameEnterTimeout = time.Duration(gameEnterTimeoutSeconds) * time.Second
	fmt.Printf("GAME_ENTER_TIMEOUT_OK seconds=%d source=runtime_config\n", gameEnterTimeoutSeconds)
	runtimeGSHandoffMax = envInt("BOT_GS_MAX_HANDOFFS", 3)
	if runtimeGSHandoffMax < 1 || runtimeGSHandoffMax > 8 {
		runtimeGSHandoffMax = 3
	}
	handoffTimeoutSeconds := envInt("BOT_GS_HANDOFF_TIMEOUT_SECONDS", 45)
	if handoffTimeoutSeconds < 10 || handoffTimeoutSeconds > 180 {
		handoffTimeoutSeconds = 45
	}
	runtimeGSHandoffTimeout = time.Duration(handoffTimeoutSeconds) * time.Second
	runtimeGSHandoffConcurrent = envInt("BOT_GS_HANDOFF_MAX_CONCURRENT", 16)
	if runtimeGSHandoffConcurrent < 1 || runtimeGSHandoffConcurrent > 64 {
		runtimeGSHandoffConcurrent = 16
	}
	handoffIntervalMs := envInt("BOT_GS_HANDOFF_START_INTERVAL_MS", 20)
	if handoffIntervalMs < 10 || handoffIntervalMs > 1000 {
		handoffIntervalMs = 20
	}
	runtimeGSHandoffConcurrent = shardFleetInt(runtimeGSHandoffConcurrent)
	runtimeGSHandoffInterval = shardFleetInterval(time.Duration(handoffIntervalMs) * time.Millisecond)
	fmt.Printf("GS_HANDOFF_GUARD_OK max=%d timeout_seconds=%d concurrent=%d interval_ms=%d\n",
		runtimeGSHandoffMax, handoffTimeoutSeconds, runtimeGSHandoffConcurrent,
		int(runtimeGSHandoffInterval/time.Millisecond))
	runtimeProtocolAnomalyLimit = envInt("BOT_GS_PROTOCOL_ANOMALY_THRESHOLD", 3)
	if runtimeProtocolAnomalyLimit < 1 || runtimeProtocolAnomalyLimit > 64 {
		runtimeProtocolAnomalyLimit = 3
	}
	protocolAnomalyWindowSeconds := envInt("BOT_GS_PROTOCOL_ANOMALY_WINDOW_SECONDS", 30)
	if protocolAnomalyWindowSeconds < 5 || protocolAnomalyWindowSeconds > 300 {
		protocolAnomalyWindowSeconds = 30
	}
	runtimeProtocolAnomalyWindow = time.Duration(protocolAnomalyWindowSeconds) * time.Second
	fmt.Printf("GS_PROTOCOL_GUARD_OK threshold=%d window_seconds=%d action=reconnect\n",
		runtimeProtocolAnomalyLimit, protocolAnomalyWindowSeconds)
	networkSummarySeconds := envInt("BOT_NETWORK_SUMMARY_SECONDS", 60)
	if networkSummarySeconds < 10 || networkSummarySeconds > 3600 {
		networkSummarySeconds = 60
	}
	runtimeNetworkSummaryInterval = time.Duration(networkSummarySeconds) * time.Second
	botbehavior.ConfigureProcessSkillAllocationAdmission(
		runtimeBehavior.SkillResetStartsPerSecond, runtimeBehavior.SkillResetStartBurst)
	runtimeItemLimiter = botbehavior.NewOperationLimiter(
		runtimeBehavior.ItemActionsPerSecond, runtimeBehavior.ItemActionBurst)
	if (runtimeBehavior.PacketsPerSecond <= 0) != (runtimeBehavior.PacketBurst <= 0) {
		fmt.Fprintf(stderrTarget,
			"CONFIG_WARN name=BOT_PACKET_BUDGET error=%q action=%q\n",
			"BOT_PACKETS_PER_SECOND và BOT_PACKET_BURST phải cùng bật hoặc cùng tắt",
			"packet_budget_disabled")
		runtimeBehavior.PacketsPerSecond = 0
		runtimeBehavior.PacketBurst = 0
	}
	runtimePacketLimiter = botbehavior.NewPacketLimiter(
		runtimeBehavior.PacketsPerSecond, runtimeBehavior.PacketBurst)
	gsPacketRate := envInt("BOT_GS_PACKETS_PER_SECOND", 72)
	gsPacketBurst := envInt("BOT_GS_PACKET_BURST", 16)
	if gsPacketRate < 0 || gsPacketRate > 100000 {
		gsPacketRate = 0
	}
	if gsPacketBurst < 0 || gsPacketBurst > 100000 {
		gsPacketBurst = 0
	}
	if (gsPacketRate <= 0) != (gsPacketBurst <= 0) {
		fmt.Fprintf(stderrTarget,
			"CONFIG_WARN name=BOT_GS_PACKET_BUDGET error=%q action=%q\n",
			"BOT_GS_PACKETS_PER_SECOND và BOT_GS_PACKET_BURST phải cùng bật hoặc cùng tắt",
			"gs_packet_budget_disabled")
		gsPacketRate = 0
		gsPacketBurst = 0
	}
	gsCombatCostRate := envInt("BOT_GS_COMBAT_COST_PER_SECOND", 36)
	gsCombatCostBurst := envInt("BOT_GS_COMBAT_COST_BURST", 16)
	if gsCombatCostRate < 0 || gsCombatCostRate > 100000 {
		gsCombatCostRate = 0
	}
	if gsCombatCostBurst < 0 || gsCombatCostBurst > 100000 {
		gsCombatCostBurst = 0
	}
	if (gsCombatCostRate <= 0) != (gsCombatCostBurst <= 0) {
		fmt.Fprintf(stderrTarget,
			"CONFIG_WARN name=BOT_GS_COMBAT_COST_BUDGET error=%q action=%q\n",
			"BOT_GS_COMBAT_COST_PER_SECOND và BOT_GS_COMBAT_COST_BURST phải cùng bật hoặc cùng tắt",
			"gs_combat_cost_budget_disabled")
		gsCombatCostRate = 0
		gsCombatCostBurst = 0
	}
	if releaseBuild {
		gsPacketRate, gsPacketBurst = releaseBudgetPair(
			"BOT_GS_PACKET_BUDGET", gsPacketRate, gsPacketBurst, 72, 16)
		gsCombatCostRate, gsCombatCostBurst = releaseBudgetPair(
			"BOT_GS_COMBAT_COST_BUDGET", gsCombatCostRate, gsCombatCostBurst, 36, 16)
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
	initChatKnowledge()

	fixed, dynamic := runtimeProtocolTable.Counts()
	fmt.Printf("PROTOCOL_TABLE_OK entries=%d fixed=%d dynamic=%d verified_overrides=%v\n",
		runtimeProtocolTable.Len(), fixed, dynamic, runtimeProtocolTable.VerifiedIDs())

	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable for protected mapdata: %w", err)
	}
	maxLoadedMaps := envInt("BOT_MAP_CACHE", 20)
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
	adjusted := make([]string, 0, 9)
	clampFloat := func(name string, current *float64, ceiling float64) {
		if *current <= 0 || *current > ceiling {
			*current = ceiling
			adjusted = append(adjusted, name)
		}
	}
	if config.MaxConcurrentEngaged <= 0 || config.MaxConcurrentEngaged > defaults.MaxConcurrentEngaged {
		config.MaxConcurrentEngaged = defaults.MaxConcurrentEngaged
		adjusted = append(adjusted, "BOT_COMBAT_MAX_CONCURRENT_ENGAGED")
	}
	clampFloat("BOT_COMBAT_BUDGET_PER_SECOND", &config.CombatBudgetPerSecond, defaults.CombatBudgetPerSecond)
	clampFloat("BOT_MOVEMENT_BUDGET_PER_SECOND", &config.MovementBudgetPerSecond, defaults.MovementBudgetPerSecond)
	clampFloat("BOT_DIALOG_BUDGET_PER_SECOND", &config.DialogBudgetPerSecond, defaults.DialogBudgetPerSecond)
	clampFloat("BOT_ITEM_BUDGET_PER_SECOND", &config.ItemBudgetPerSecond, defaults.ItemBudgetPerSecond)
	clampFloat("BOT_SNAPSHOT_BUDGET_PER_SECOND", &config.SnapshotBudgetPerSecond, defaults.SnapshotBudgetPerSecond)
	clampFloat("BOT_GOVERNOR_BURST", &config.GovernorBurst, defaults.GovernorBurst)
	config.PacketsPerSecond, config.PacketBurst = releaseBudgetPair(
		"BOT_PACKET_BUDGET", config.PacketsPerSecond, config.PacketBurst,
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

// behaviorConfigFromEnvironment dựng cấu hình hành vi từ biến môi trường.
//
// Mọi tham số ảnh hưởng tới tải GameServer đều chỉnh được ở đây mà không phải
// build lại, để siết về gần 0 ngay khi thấy server có dấu hiệu quá tải.
func behaviorConfigFromEnvironment() botbehavior.Config {
	config := botbehavior.DefaultConfig()
	configurePhase7FromEnvironment(&config)
	normalizePhase7ServerClock(&config)
	config.ChatEnabled = envBool("BOT_CHAT_ENABLED", config.ChatEnabled)
	config.CombatShadow = envBool("BOT_COMBAT_SHADOW", config.CombatShadow)
	config.CombatCast = envBool("BOT_COMBAT_CAST", config.CombatCast)
	config.CombatBuff = envBool("BOT_COMBAT_BUFF", config.CombatBuff)
	config.CombatAllocate = envBool("BOT_COMBAT_ALLOCATE", config.CombatAllocate)
	config.CombatBook = envBool("BOT_COMBAT_BOOK", config.CombatBook)
	config.CombatFormation = envBool("BOT_COMBAT_FORMATION", config.CombatFormation)
	config.CombatViewEquip = envBool("BOT_COMBAT_VIEWEQUIP", config.CombatViewEquip)
	configurePhase8FromEnvironment(&config)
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

func applyShardFleetBehaviorBudget(config *botbehavior.Config) {
	if config == nil || runtimeShardBudgetCount <= 1 {
		return
	}
	config.SkillResetStartsPerSecond = shardFleetFloat(config.SkillResetStartsPerSecond)
	config.SkillResetStartBurst = shardFleetInt(config.SkillResetStartBurst)
	config.AuraDamageQuota = shardFleetInt(config.AuraDamageQuota)
	if config.MaxConcurrentEngaged > 0 {
		config.MaxConcurrentEngaged = shardFleetInt(config.MaxConcurrentEngaged)
	}
	config.CombatBudgetPerSecond = shardFleetFloat(config.CombatBudgetPerSecond)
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

func normalizePhase7ServerClock(config *botbehavior.Config) {
	if config == nil || !config.Phase7ClockEnabled {
		return
	}
	config.ServerClockEnabled = true
	config.ServerClockTimezone = strings.TrimSpace(config.Phase7ScheduleTimezone)
	config.ServerClockRefreshInterval = config.Phase7ClockRefreshInterval
	config.ServerClockStaleAfter = config.Phase7ClockStaleAfter
	config.ServerClockDiscontinuityLimit = config.Phase7ClockDiscontinuityLimit
}

func configurePhase8FromEnvironment(config *botbehavior.Config) {
	if config == nil {
		return
	}
	config.Phase8ClockEnabled = envBool("BOT_P8_CLOCK_ENABLED", config.Phase8ClockEnabled)
	config.Phase8ClockTimezone = strings.TrimSpace(os.Getenv("BOT_P8_CLOCK_TIMEZONE"))
	config.Phase8ShadowEnabled = envBool("BOT_P8_SHADOW_ENABLED", config.Phase8ShadowEnabled)
	config.Phase8PrestigeDirectEnabled = envBool("BOT_P8_PRESTIGE_DIRECT_ENABLED",
		config.Phase8PrestigeDirectEnabled)
	config.Phase8PrestigeLedgerReady = envBool("BOT_P8_PRESTIGE_SHARED_LEDGER_READY",
		config.Phase8PrestigeLedgerReady)
	config.Phase8BuybackDirectEnabled = envBool("BOT_P8_BUYBACK_DIRECT_ENABLED",
		config.Phase8BuybackDirectEnabled)
	config.Phase8BuybackHooksReady = envBool("BOT_P8_BUYBACK_HOOKS_READY",
		config.Phase8BuybackHooksReady)
	config.Phase8BuybackLedgerReady = envBool("BOT_P8_BUYBACK_SHARED_LEDGER_READY",
		config.Phase8BuybackLedgerReady)
	config.Phase8YoulongDirectEnabled = envBool("BOT_P8_YOULONG_DIRECT_ENABLED",
		config.Phase8YoulongDirectEnabled)
	config.Phase8YoulongHooksReady = envBool("BOT_P8_YOULONG_HOOKS_READY",
		config.Phase8YoulongHooksReady)
	if config.Phase8YoulongDirectEnabled && !config.Phase8YoulongHooksReady {
		fmt.Fprintf(stderrTarget, "PHASE8_YOULONG_CONFIG_ERROR error=%q action=%q\n",
			"BOT_P8_YOULONG_HOOKS_READY must be true for direct mode",
			"youlong_admission_disabled")
		config.Phase8YoulongDirectEnabled = false
	}
	if config.Phase8YoulongDirectEnabled && !config.CombatCast {
		fmt.Fprintf(stderrTarget, "PHASE8_YOULONG_CONFIG_ERROR error=%q action=%q\n",
			"BOT_COMBAT_CAST must be true for Youlong direct mode",
			"youlong_admission_disabled")
		config.Phase8YoulongDirectEnabled = false
	}

	requested := config.Phase8ShadowEnabled || config.Phase8PrestigeDirectEnabled ||
		config.Phase8BuybackDirectEnabled || config.Phase8YoulongDirectEnabled
	if requested && !config.Phase8ClockEnabled {
		fmt.Fprintf(stderrTarget, "PHASE8_CONFIG_ERROR error=%q action=%q\n",
			"BOT_P8_CLOCK_ENABLED must be true when a Phase 8 controller is enabled",
			"all_phase8_admission_disabled")
		disablePhase8Admission(config)
		return
	}
	if !config.Phase8ClockEnabled {
		return
	}
	if config.Phase8ClockTimezone == "" {
		fmt.Fprintf(stderrTarget, "PHASE8_CLOCK_CONFIG_ERROR error=%q action=%q\n",
			"BOT_P8_CLOCK_TIMEZONE is required", "all_phase8_admission_disabled")
		disablePhase8Admission(config)
		config.Phase8ClockEnabled = false
		return
	}
	if _, err := time.LoadLocation(config.Phase8ClockTimezone); err != nil {
		fmt.Fprintf(stderrTarget, "PHASE8_CLOCK_CONFIG_ERROR error=%q action=%q\n",
			clean(err), "all_phase8_admission_disabled")
		disablePhase8Admission(config)
		config.Phase8ClockEnabled = false
		return
	}
	if config.ServerClockEnabled && !strings.EqualFold(strings.TrimSpace(config.ServerClockTimezone),
		config.Phase8ClockTimezone) {
		fmt.Fprintf(stderrTarget, "PHASE8_CLOCK_CONFIG_ERROR error=%q action=%q\n",
			"Phase 7 and Phase 8 clock timezones must match", "all_phase8_admission_disabled")
		disablePhase8Admission(config)
		config.Phase8ClockEnabled = false
		return
	}

	refresh := durationSeconds(envInt("BOT_P8_CLOCK_REFRESH_SECONDS", 300))
	stale := durationSeconds(envInt("BOT_P8_CLOCK_STALE_SECONDS", 900))
	discontinuity := durationSeconds(envInt("BOT_P8_CLOCK_DISCONTINUITY_SECONDS", 120))
	if refresh < 5*time.Second || refresh > time.Hour {
		refresh = 5 * time.Minute
	}
	if stale < 30*time.Second || stale > 24*time.Hour {
		stale = 15 * time.Minute
	}
	if discontinuity < 0 || discontinuity > 24*time.Hour {
		discontinuity = 2 * time.Minute
	}
	if !config.ServerClockEnabled {
		config.ServerClockEnabled = true
		config.ServerClockTimezone = config.Phase8ClockTimezone
		config.ServerClockRefreshInterval = refresh
		config.ServerClockStaleAfter = stale
		config.ServerClockDiscontinuityLimit = discontinuity
	} else {
		if refresh < config.ServerClockRefreshInterval {
			config.ServerClockRefreshInterval = refresh
		}
		if stale < config.ServerClockStaleAfter {
			config.ServerClockStaleAfter = stale
		}
		if discontinuity < config.ServerClockDiscontinuityLimit {
			config.ServerClockDiscontinuityLimit = discontinuity
		}
	}
	fmt.Printf("PHASE8_CONFIG_OK shadow=%t prestige_direct=%t prestige_ledger=%t buyback_direct=%t buyback_hooks=%t buyback_ledger=%t youlong_direct=%t youlong_hooks=%t clock_timezone=%q\n",
		config.Phase8ShadowEnabled, config.Phase8PrestigeDirectEnabled,
		config.Phase8PrestigeLedgerReady, config.Phase8BuybackDirectEnabled,
		config.Phase8BuybackHooksReady, config.Phase8BuybackLedgerReady,
		config.Phase8YoulongDirectEnabled, config.Phase8YoulongHooksReady,
		config.Phase8ClockTimezone)
}

func disablePhase8Admission(config *botbehavior.Config) {
	config.Phase8ShadowEnabled = false
	config.Phase8PrestigeDirectEnabled = false
	config.Phase8BuybackDirectEnabled = false
	config.Phase8YoulongDirectEnabled = false
}

func configurePhase7FromEnvironment(config *botbehavior.Config) {
	if config == nil {
		return
	}
	activityOverrides := map[gsactivity.ActivityID]phase7ActivityOverride{
		gsactivity.ActivityWorldBoss:   readPhase7ActivityOverride("BOT_P7_WORLD_BOSS_ENABLED"),
		gsactivity.ActivityTongKim:     readPhase7ActivityOverride("BOT_P7_TONG_KIM_ENABLED"),
		gsactivity.ActivityQin:         readPhase7ActivityOverride("BOT_P7_QIN_ENABLED"),
		gsactivity.ActivityBachHoDuong: readPhase7ActivityOverride("BOT_P7_BHD_ENABLED"),
		gsactivity.ActivityTerritory:   readPhase7ActivityOverride("BOT_P7_TERRITORY_ENABLED"),
		gsactivity.ActivitySiege:       readPhase7ActivityOverride("BOT_P7_SIEGE_ENABLED"),
	}
	config.Phase7ClockEnabled = envBool("BOT_P7_CLOCK_ENABLED", config.Phase7ClockEnabled)
	config.Phase7AcceptUnscheduledEvidence = envBool("BOT_P7_ACCEPT_UNSCHEDULED_ROLE_EVIDENCE",
		config.Phase7AcceptUnscheduledEvidence)
	config.Phase7ScheduleFile = strings.TrimSpace(os.Getenv("BOT_P7_SCHEDULE_FILE"))
	if config.Phase7ScheduleFile != "" && !filepath.IsAbs(config.Phase7ScheduleFile) {
		executable, err := os.Executable()
		if err != nil {
			phase7ConfigError(config, fmt.Sprintf("resolve executable for schedule file: %v", err))
			return
		}
		config.Phase7ScheduleFile = filepath.Join(filepath.Dir(executable), config.Phase7ScheduleFile)
	}
	if timezone := strings.TrimSpace(os.Getenv("BOT_P7_SCHEDULE_TIMEZONE")); timezone != "" {
		config.Phase7ScheduleTimezone = timezone
	}
	if seconds := envInt("BOT_P7_CLOCK_REFRESH_SECONDS", int(config.Phase7ClockRefreshInterval.Seconds())); seconds >= 5 && seconds <= 3600 {
		config.Phase7ClockRefreshInterval = durationSeconds(seconds)
	}
	if seconds := envInt("BOT_P7_CLOCK_STALE_SECONDS", int(config.Phase7ClockStaleAfter.Seconds())); seconds >= 30 && seconds <= 86400 {
		config.Phase7ClockStaleAfter = durationSeconds(seconds)
	}
	if seconds := envInt("BOT_P7_CLOCK_DISCONTINUITY_SECONDS", int(config.Phase7ClockDiscontinuityLimit.Seconds())); seconds >= 0 && seconds <= 86400 {
		config.Phase7ClockDiscontinuityLimit = durationSeconds(seconds)
	}
	setPhase7ActivityFlags(config, map[gsactivity.ActivityID]bool{
		gsactivity.ActivityWorldBoss:   activityOverrides[gsactivity.ActivityWorldBoss].Value,
		gsactivity.ActivityTongKim:     activityOverrides[gsactivity.ActivityTongKim].Value,
		gsactivity.ActivityQin:         activityOverrides[gsactivity.ActivityQin].Value,
		gsactivity.ActivityBachHoDuong: activityOverrides[gsactivity.ActivityBachHoDuong].Value,
		gsactivity.ActivityTerritory:   activityOverrides[gsactivity.ActivityTerritory].Value,
		gsactivity.ActivitySiege:       activityOverrides[gsactivity.ActivitySiege].Value,
	})
	config.Phase7ScheduleRevision = strings.TrimSpace(os.Getenv("BOT_P7_SCHEDULE_CONFIG_REVISION"))

	if config.Phase7ScheduleFile == "" {
		if config.Phase7ClockEnabled {
			if strings.TrimSpace(config.Phase7ScheduleTimezone) == "" {
				fmt.Fprintf(stderrTarget, "PHASE7_CLOCK_CONFIG_ERROR error=%q action=%q\n",
					"BOT_P7_SCHEDULE_TIMEZONE is required without a schedule file", "clock_disabled")
				config.Phase7ClockEnabled = false
			} else if _, err := time.LoadLocation(config.Phase7ScheduleTimezone); err != nil {
				fmt.Fprintf(stderrTarget, "PHASE7_CLOCK_CONFIG_ERROR error=%q action=%q\n",
					clean(err), "clock_disabled")
				config.Phase7ClockEnabled = false
			}
		}
		if phase7RunnableRequested(*config) {
			phase7ConfigError(config, "BOT_P7_SCHEDULE_FILE is required when a Phase 7 activity is enabled")
		}
		return
	}
	info, statErr := os.Stat(config.Phase7ScheduleFile)
	if statErr != nil {
		phase7ConfigError(config, fmt.Sprintf("schedule file: %v", statErr))
		return
	}
	if info.Size() > 1<<20 {
		phase7ConfigError(config, "schedule file exceeds 1 MiB")
		return
	}
	data, readErr := os.ReadFile(config.Phase7ScheduleFile)
	if readErr != nil {
		phase7ConfigError(config, fmt.Sprintf("read schedule file: %v", readErr))
		return
	}
	schedule, parseErr := gsactivity.ParseScheduleJSON(data)
	if parseErr != nil {
		phase7ConfigError(config, parseErr.Error())
		return
	}
	if timezone := strings.TrimSpace(os.Getenv("BOT_P7_SCHEDULE_TIMEZONE")); timezone != "" {
		schedule.Timezone = timezone
	}
	if config.Phase7ScheduleRevision != "" {
		schedule.Revision = stableScheduleRevision(config.Phase7ScheduleRevision)
	} else {
		config.Phase7ScheduleRevision = strconv.FormatUint(schedule.Revision, 10)
	}
	if schedule.Timezone == "" {
		schedule.Timezone = config.Phase7ScheduleTimezone
	}
	if config.Phase7ClockEnabled && strings.TrimSpace(schedule.Timezone) == "" {
		phase7ConfigError(config, "schedule timezone is required when the Phase 7 server clock is enabled")
		return
	}
	config.Phase7ScheduleTimezone = schedule.Timezone
	if strings.TrimSpace(schedule.Timezone) == "" {
		phase7ConfigError(config, "schedule timezone is required")
		return
	}
	if _, err := time.LoadLocation(schedule.Timezone); err != nil {
		phase7ConfigError(config, fmt.Sprintf("load schedule timezone %q: %v", schedule.Timezone, err))
		return
	}
	presentGroups := make(map[gsactivity.ActivityID]bool, len(schedule.Activities))
	enabledGroups := make(map[gsactivity.ActivityID]bool, len(schedule.Activities))
	for index := range schedule.Activities {
		group := phase7ScheduleGroup(schedule.Activities[index].Activity)
		presentGroups[group] = true
		if override := activityOverrides[group]; override.Set {
			schedule.Activities[index].Enabled = override.Value
		}
		if schedule.Activities[index].Enabled {
			enabledGroups[group] = true
		}
	}
	setPhase7ActivityFlags(config, enabledGroups)
	for group, override := range activityOverrides {
		if override.Set && override.Value && !presentGroups[group] {
			phase7ConfigError(config, fmt.Sprintf("enabled activity group %q is missing from schedule file", group))
			return
		}
	}
	if err := schedule.Validate(); err != nil {
		phase7ConfigError(config, err.Error())
		return
	}
	config.Phase7Schedule = schedule
	config.Phase7Enabled = phase7RunnableRequested(*config)
	if config.Phase7Enabled && !config.Phase7ClockEnabled {
		phase7ConfigError(config, "BOT_P7_CLOCK_ENABLED must be true when a Phase 7 activity is enabled")
		return
	}
	digest := sha256.Sum256(data)
	fmt.Printf("PHASE7_SCHEDULE_OK file=%q revision=%d timezone=%q sha256=%x\n",
		config.Phase7ScheduleFile, schedule.Revision, schedule.Timezone, digest[:])
}

func phase7RunnableRequested(config botbehavior.Config) bool {
	return config.Phase7WorldBossEnabled || config.Phase7TongKimEnabled || config.Phase7QinEnabled ||
		config.Phase7BHDEnabled || config.Phase7TerritoryEnabled || config.Phase7SiegeEnabled
}

func phase7ScheduleGroup(activity gsactivity.ActivityID) gsactivity.ActivityID {
	switch activity {
	case gsactivity.ActivityWorldBoss55, gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95:
		return gsactivity.ActivityWorldBoss
	default:
		return activity
	}
}

type phase7ActivityOverride struct {
	Value bool
	Set   bool
}

func readPhase7ActivityOverride(name string) phase7ActivityOverride {
	value, exists := os.LookupEnv(name)
	if !exists || strings.TrimSpace(value) == "" {
		return phase7ActivityOverride{}
	}
	return phase7ActivityOverride{Value: envBool(name, false), Set: true}
}

func setPhase7ActivityFlags(config *botbehavior.Config, enabled map[gsactivity.ActivityID]bool) {
	if config == nil {
		return
	}
	config.Phase7WorldBossEnabled = enabled[gsactivity.ActivityWorldBoss]
	config.Phase7TongKimEnabled = enabled[gsactivity.ActivityTongKim]
	config.Phase7QinEnabled = enabled[gsactivity.ActivityQin]
	config.Phase7BHDEnabled = enabled[gsactivity.ActivityBachHoDuong]
	config.Phase7TerritoryEnabled = enabled[gsactivity.ActivityTerritory]
	config.Phase7SiegeEnabled = enabled[gsactivity.ActivitySiege]
}

func phase7ConfigError(config *botbehavior.Config, reason string) {
	if config == nil {
		return
	}
	fmt.Fprintf(stderrTarget, "PHASE7_CONFIG_ERROR error=%q action=%q\n",
		clean(fmt.Errorf("%s", reason)), "all_activity_disabled")
	config.Phase7Enabled = false
	config.Phase7WorldBossEnabled = false
	config.Phase7TongKimEnabled = false
	config.Phase7QinEnabled = false
	config.Phase7BHDEnabled = false
	config.Phase7TerritoryEnabled = false
	config.Phase7SiegeEnabled = false
	config.Phase7Schedule = gsactivity.ScheduleConfig{}
}

func stableScheduleRevision(value string) uint64 {
	if parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64); err == nil && parsed != 0 {
		return parsed
	}
	digest := sha256.Sum256([]byte(value))
	revision := binary.LittleEndian.Uint64(digest[:8])
	if revision == 0 {
		return 1
	}
	return revision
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
	config.HomeMapID = record.HomeMapID
	config.HomeMapName = record.HomeMapName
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

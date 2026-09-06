package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/accounts"
	"kiemthe/bot-platform/bot-runtime/accountvault"
	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/organization"
)

const (
	shardAffinityOrganization = "organization"
)

type shardConfig struct {
	Index    int
	Count    int
	Affinity string
}

var runtimeShardConfig = shardConfig{Count: 1, Affinity: shardAffinityOrganization}
var runtimeAdminBasePortOverride int
var runtimeFleetMaxActiveBots int

var (
	runtimeShardBudgetCount = 1
	runtimeShardBudgetIndex int
)

func configureRuntimeShard(arguments []string) error {
	count, err := configuredInt("BOT_SHARD_COUNT", 1, 1, 64)
	if err != nil {
		return err
	}
	index, err := configuredInt("BOT_SHARD_INDEX", 0, 0, 63)
	if err != nil {
		return err
	}
	affinity := shardAffinityOrganization
	maxActiveBots := 0
	seenArguments := make(map[string]struct{})

	for position := 0; position < len(arguments); position++ {
		name, value, inline := strings.Cut(arguments[position], "=")
		normalizedName := strings.ToLower(strings.TrimSpace(name))
		readValue := func() (string, error) {
			if inline {
				if strings.TrimSpace(value) == "" {
					return "", fmt.Errorf("%s requires a value", name)
				}
				return value, nil
			}
			position++
			if position >= len(arguments) {
				return "", fmt.Errorf("%s requires a value", name)
			}
			return arguments[position], nil
		}

		switch normalizedName {
		case "--shard-count":
			if _, duplicate := seenArguments[normalizedName]; duplicate {
				return errors.New("--shard-count may only be specified once")
			}
			seenArguments[normalizedName] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			count, valueErr = parseShardInteger(name, raw, 1, 64)
			if valueErr != nil {
				return valueErr
			}
		case "--shard-index":
			if _, duplicate := seenArguments[normalizedName]; duplicate {
				return errors.New("--shard-index may only be specified once")
			}
			seenArguments[normalizedName] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			index, valueErr = parseShardInteger(name, raw, 0, 63)
			if valueErr != nil {
				return valueErr
			}
		case "--admin-base-port":
			if _, duplicate := seenArguments[normalizedName]; duplicate {
				return errors.New("--admin-base-port may only be specified once")
			}
			seenArguments[normalizedName] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			runtimeAdminBasePortOverride, valueErr = parseShardInteger(name, raw, 1024, 65472)
			if valueErr != nil {
				return valueErr
			}
		case "--fleet-max-active-bots":
			if _, duplicate := seenArguments[normalizedName]; duplicate {
				return errors.New("--fleet-max-active-bots may only be specified once")
			}
			seenArguments[normalizedName] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			maxActiveBots, valueErr = parseShardInteger(name, raw, 0, 960)
			if valueErr != nil {
				return valueErr
			}
		// [FIX_DB_AUTOPROVISION 2026-09-06] Đường dẫn file config của server
		// (GS<n>servercfg.ini). Trong đó có [WebjxDatabase] — connection MySQL
		// mà chính server đang dùng, và cũng là nguồn DB tài khoản + DB state
		// của bot. AutoStart biết thư mục server nên truyền thẳng vào đây;
		// người vận hành không phải khai lại connection ở env nữa.
		case "--gs-ini", "--server-config":
			if _, duplicate := seenArguments["--gs-ini"]; duplicate {
				return errors.New("--gs-ini may only be specified once")
			}
			seenArguments["--gs-ini"] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			absolute, pathErr := filepath.Abs(strings.TrimSpace(raw))
			if pathErr != nil {
				return fmt.Errorf("%s: %w", name, pathErr)
			}
			if _, statErr := os.Stat(absolute); statErr != nil {
				return fmt.Errorf("%s %q: %w", name, absolute, statErr)
			}
			runtimeServerConfigPath = absolute
		default:
			return fmt.Errorf("unknown argument %q", arguments[position])
		}
	}

	if index >= count {
		return fmt.Errorf("BOT_SHARD_INDEX/--shard-index must be between 0 and shard count minus 1")
	}
	runtimeShardConfig = shardConfig{Index: index, Count: count, Affinity: affinity}
	runtimeFleetMaxActiveBots = maxActiveBots

	// CÔNG BỐ SỐ NHÂN VẬT CHO botlog.
	//
	// clampLogVolumeToFleetSize (botlog/sink.go) hạ mức log xuống hồ sơ dành cho
	// hạm đội lớn khi số nhân vật vượt logFleetDetailCeiling. Nó chỉ đọc được
	// con số đó qua biến môi trường, mà cờ --fleet-max-active-bots thì không đi
	// qua môi trường. Trước bản sửa này botlog luôn thấy 0, nên chốt ấy KHÔNG
	// BAO GIỜ nổ dù người vận hành khai báo bao nhiêu bot.
	//
	// Đo được của lượt 02/09/2026 (300 nhân vật, cờ dòng lệnh): 42 tệp × 64 MB
	// = 2,7 GB trong 38 phút, đỉnh 1,77 MB/s và ~5.000 dòng/giây; riêng nhóm
	// TASK_* chiếm 90,4% khối lượng vì taskTransitions vẫn ở `audit`.
	//
	// Đặt tại đây vì đây là nơi đầu tiên biết con số cuối cùng (cờ đè lên tệp
	// env) và nó chạy trước mọi lần ghi log — activeConfig() chốt cấu hình một
	// lần duy nhất ở lần ghi đầu tiên.
	if maxActiveBots > 0 {
		if err := os.Setenv("BOT_FLEET_MAX_ACTIVE_BOTS", strconv.Itoa(maxActiveBots)); err != nil {
			return fmt.Errorf("publish fleet size for log volume clamp: %w", err)
		}
	}
	return nil
}

func parseShardInteger(name, raw string, minimum, maximum int) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be between %d and %d", name, minimum, maximum)
	}
	return value, nil
}

type shardPartition struct {
	config     shardConfig
	owners     map[string]int
	ownedCount int
	domains    int
	active     int
	budgetRank int
	loads      []int
}

func newShardPartition(metadata []accountvault.Account, config shardConfig) *shardPartition {
	partition := &shardPartition{
		config: config,
		owners: make(map[string]int, len(metadata)),
	}
	domainWeights := make(map[string]int)
	accountDomains := make(map[string]string, len(metadata))
	for _, account := range metadata {
		domain := shardDomain(account, config.Affinity)
		accountDomains[strings.ToLower(account.Username)] = domain
		domainWeights[domain]++
	}
	domains := make([]string, 0, len(domainWeights))
	for domain := range domainWeights {
		domains = append(domains, domain)
	}
	sort.Slice(domains, func(left, right int) bool {
		leftWeight, rightWeight := domainWeights[domains[left]], domainWeights[domains[right]]
		if leftWeight != rightWeight {
			return leftWeight > rightWeight
		}
		return domains[left] < domains[right]
	})
	domainOwners := make(map[string]int, len(domains))
	activeOwners := make(map[int]struct{})
	loads := make([]int, config.Count)
	for _, domain := range domains {
		owner := 0
		for candidate := 1; candidate < config.Count; candidate++ {
			if loads[candidate] < loads[owner] {
				owner = candidate
			}
		}
		domainOwners[domain] = owner
		loads[owner] += domainWeights[domain]
		activeOwners[owner] = struct{}{}
	}
	for _, account := range metadata {
		owner := domainOwners[accountDomains[strings.ToLower(account.Username)]]
		partition.owners[strings.ToLower(account.Username)] = owner
		if owner == config.Index {
			partition.ownedCount++
		}
	}
	partition.domains = len(domainOwners)
	partition.loads = loads
	partition.active = len(activeOwners)
	if partition.active < 1 {
		partition.active = 1
	}
	for owner := 0; owner < config.Index; owner++ {
		if _, active := activeOwners[owner]; active {
			partition.budgetRank++
		}
	}
	return partition
}

func (partition *shardPartition) distribution() string {
	if partition == nil {
		return ""
	}
	parts := make([]string, len(partition.loads))
	for index, count := range partition.loads {
		parts[index] = fmt.Sprintf("%d:%d", index, count)
	}
	return strings.Join(parts, ",")
}

func shardDomain(account accountvault.Account, affinity string) string {
	if affinity == shardAffinityOrganization {
		if value := strings.ToLower(strings.TrimSpace(account.TongName)); value != "" {
			return "tong:" + value
		}
		if value := strings.ToLower(strings.TrimSpace(account.KinName)); value != "" {
			return "kin:" + value
		}
	}
	if account.TeamNumber != 0 {
		return fmt.Sprintf("team:%d", account.TeamNumber)
	}
	if account.Sequence != 0 {
		return fmt.Sprintf("sequence:%d", account.Sequence)
	}
	return "account:" + strings.ToLower(strings.TrimSpace(account.Username))
}

func (partition *shardPartition) ownerUsername(username string) (int, bool) {
	if partition == nil {
		return 0, true
	}
	owner, found := partition.owners[strings.ToLower(strings.TrimSpace(username))]
	return owner, found
}

func (partition *shardPartition) ownsUsername(username string) bool {
	owner, found := partition.ownerUsername(username)
	return found && owner == partition.config.Index
}

func (partition *shardPartition) ownsCredential(credential accountvault.Credential) bool {
	return partition.ownsUsername(credential.Username)
}

func (partition *shardPartition) filterRecords(records []accounts.Account) []accounts.Account {
	if partition == nil || partition.config.Count == 1 {
		return records
	}
	result := make([]accounts.Account, 0, partition.ownedCount)
	for _, record := range records {
		if partition.ownsUsername(record.Username) {
			result = append(result, record)
		}
	}
	return result
}

func (partition *shardPartition) stateSuffix() string {
	if partition == nil || partition.config.Count == 1 {
		return ""
	}
	return fmt.Sprintf(".shard-%02d-of-%02d", partition.config.Index, partition.config.Count)
}

func configureShardBudgetPartition(partition *shardPartition) {
	if partition == nil {
		runtimeShardBudgetCount = 1
		runtimeShardBudgetIndex = 0
		return
	}
	runtimeShardBudgetCount = partition.active
	runtimeShardBudgetIndex = partition.budgetRank
}

func validateShardFleetCeilings(partition *shardPartition) error {
	active := 1
	if partition != nil && partition.active > 0 {
		active = partition.active
	}
	behavior := botbehavior.DefaultConfig()
	if active > 1 {
		organizationConfig := organization.DefaultConfig()
		type ceiling struct {
			name     string
			fallback int
		}
		ceilings := []ceiling{
			{name: "login concurrency", fallback: 4},
			{name: "GS handoff concurrency", fallback: 16},
			{name: "friendship packet burst", fallback: organizationConfig.FriendshipPacketBurst},
			{name: "skill reset burst", fallback: behavior.SkillResetStartBurst},
			{name: "item actions per second", fallback: behavior.ItemActionsPerSecond},
			{name: "item action burst", fallback: behavior.ItemActionBurst},
		}
		for _, item := range ceilings {
			if item.fallback < active {
				return fmt.Errorf("%s=%d is smaller than %d active shards; reduce shard count", item.name, item.fallback, active)
			}
		}
		optional := []ceiling{
			{name: "combat aura quota", fallback: behavior.AuraDamageQuota},
			{name: "combat engagement quota", fallback: behavior.MaxConcurrentEngaged},
		}
		for _, item := range optional {
			if item.fallback > 0 && item.fallback < active {
				return fmt.Errorf("%s=%d cannot be divided across %d active shards", item.name, item.fallback, active)
			}
		}
	}
	if err := validateShardCeilingPair("process packet rate", behavior.PacketsPerSecond,
		"process packet burst", behavior.PacketBurst, active); err != nil {
		return err
	}
	if err := validateShardCeilingPair("GS packet rate", runtimeGSPacketRate,
		"GS packet burst", runtimeGSPacketBurst, active); err != nil {
		return err
	}
	return validateShardCeilingPair("GS combat cost rate", runtimeGSCombatCostRate,
		"GS combat cost burst", runtimeGSCombatCostBurst, active)
}

func validateShardCeilingPair(rateName string, rateFallback int, burstName string, burstFallback int,
	active int) error {
	rate := rateFallback
	burst := burstFallback
	if rate <= 0 || burst <= 0 {
		return fmt.Errorf("%s=%d and %s=%d must both be positive for %d active shards",
			rateName, rate, burstName, burst, active)
	}
	if rate < active {
		return fmt.Errorf("%s=%d is smaller than %d active shards", rateName, rate, active)
	}
	if burst < active {
		return fmt.Errorf("%s=%d is smaller than %d active shards", burstName, burst, active)
	}
	return nil
}

func configureShardProcessRuntime(partition *shardPartition) error {
	active := 1
	if partition != nil && partition.active > 0 {
		active = partition.active
	}
	processors := goruntime.NumCPU() / active
	if processors < 1 {
		processors = 1
	}
	if strings.TrimSpace(os.Getenv("GOMAXPROCS")) != "" {
		processors = goruntime.GOMAXPROCS(0)
	}
	if configured := strings.TrimSpace(os.Getenv("BOT_GOMAXPROCS")); configured != "" {
		value, err := parseShardInteger("BOT_GOMAXPROCS", configured, 1, 1024)
		if err != nil {
			return err
		}
		processors = value
	}
	if partition != nil && partition.ownedCount == 0 {
		processors = 1
	}
	goruntime.GOMAXPROCS(processors)
	// [FIX_GOMEMLIMIT_DEFAULT 2026-09-04] TRẦN BỘ NHỚ PHẢI ĐI KÈM GOGC=300.
	//
	// Mặc định cũ là 0, tức SetMemoryLimit KHÔNG BAO GIỜ được gọi — GOGC=300 của
	// [FIX_GC_RUNTIME] chạy hoàn toàn không trần. Nâng GOGC lên gấp ba nghĩa là
	// cho phép heap phình gấp ba trước mỗi chu kỳ, nên bỏ trần là đổi một vấn đề
	// CPU lấy một vấn đề bộ nhớ.
	//
	// Số đo trên soak 03/09/2026 (SOAK_RUNTIME_SUMMARY, 28 mẫu/29 phút, một
	// process_id 22836): heap_inuse 94,5-716,1 MB, heap_alloc 79-657 MB. Với
	// GOGC=300 mức đỉnh đó có thể lên quanh 2 GB. Trần 2048 MB là mềm (Go co GC
	// lại khi tới gần chứ không OOM), nên nó chỉ giới hạn phần phình chứ không
	// làm hỏng gì khi hạm đội chạy bình thường.
	//
	// Vẫn chỉnh được bằng BOT_GOMEMLIMIT_MB; đặt 0 là tắt hẳn trần như trước.
	memoryLimitMB, err := configuredInt("BOT_GOMEMLIMIT_MB", 2048, 0, 1048576)
	if err != nil {
		return err
	}
	if memoryLimitMB > 0 {
		debug.SetMemoryLimit(int64(memoryLimitMB) * 1024 * 1024)
	}
	// [FIX_GC_RUNTIME 2026-09-04] GOGC mặc định 100 là hóa đơn CPU lớn nhất của
	// tiến trình: đo trên soak 03/09/2026 (SOAK_RUNTIME_SUMMARY, 28 mẫu trong 29
	// phút) hạm đội 300 bot tạo rác ~2,3-3,4 triệu object/s (~1,3-1,7 GB/s) trên
	// live heap ~350 MB, nên GC phải chạy 4,2-5,2 chu kỳ/GIÂY (mỗi chu kỳ mark
	// 1,0-1,45 triệu object) — phần concurrent mark + write barrier + GC assist
	// chiếm phần lớn 80% CPU owner thấy. GOGC=300 chỉ còn ~1,6 chu kỳ/s, đánh
	// đổi bằng heap mục tiêu ~3 lần (vẫn dưới ~1,5 GB với live ~350 MB).
	// BOT_GOGC cho chỉnh riêng (50-1000); nếu môi trường đã đặt GOGC chuẩn Go
	// thì runtime tự áp và không đè.
	gcPercent := 300
	if strings.TrimSpace(os.Getenv("GOGC")) == "" {
		if configured := strings.TrimSpace(os.Getenv("BOT_GOGC")); configured != "" {
			value, err := parseShardInteger("BOT_GOGC", configured, 50, 1000)
			if err != nil {
				return err
			}
			gcPercent = value
		}
		debug.SetGCPercent(gcPercent)
	}
	if err := configureShardDiagnosticEnvironment(); err != nil {
		return err
	}
	fmt.Printf("SHARD_RUNTIME_OK gomaxprocs=%d logical_cpus=%d active_shards=%d gomemlimit_mb=%d gogc=%d\n",
		processors, goruntime.NumCPU(), active, memoryLimitMB, gcPercent)
	return nil
}

func configureShardDiagnosticEnvironment() error {
	if runtimeShardBudgetCount <= 1 {
		return nil
	}
	logBudgetPerShard, err := configuredBool("BOT_SUPERVISOR_LOG_BUDGET_PER_SHARD", false)
	if err != nil {
		return err
	}
	type diagnosticLimit struct {
		name         string
		fallback     int
		minimum      int
		maximum      int
		allowZeroOut bool
		logBudget    bool
	}
	limits := []diagnosticLimit{
		{name: "BOT_LOG_MAX_FILE_MB", fallback: 64, minimum: 1, maximum: 128, logBudget: true},
		{name: "BOT_LOG_MAX_TOTAL_MB", fallback: 0, minimum: 0, maximum: 1024, allowZeroOut: true, logBudget: true},
		{name: "BOT_LOG_SAMPLE_SIZE", fallback: 2, minimum: 0, maximum: 32, allowZeroOut: true},
		{name: "BOT_CAPTURE_SLOTS", fallback: 1, minimum: 0, maximum: 8, allowZeroOut: true},
		{name: "BOT_CAPTURE_MAX_MB", fallback: 1, minimum: 1, maximum: 4},
		{name: "BOT_CAPTURE_MAX_TOTAL_MB", fallback: 128, minimum: 1, maximum: 4096},
	}
	for _, limit := range limits {
		value, err := configuredInt(limit.name, limit.fallback, limit.minimum, limit.maximum)
		if err != nil {
			return err
		}
		if limit.logBudget && logBudgetPerShard {
			// The supervisor already assigned an exact per-process log quota.
			// Sample/capture budgets remain fleet totals and still scale below.
		} else if limit.allowZeroOut {
			value = shardFleetIntAllowZero(value)
		} else {
			value = shardFleetInt(value)
		}
		if err := os.Setenv(limit.name, strconv.Itoa(value)); err != nil {
			return fmt.Errorf("set scaled %s: %w", limit.name, err)
		}
	}
	return nil
}

func shardFleetInt(total int) int {
	if total <= 0 || runtimeShardBudgetCount <= 1 {
		return total
	}
	value := total / runtimeShardBudgetCount
	if runtimeShardBudgetIndex < total%runtimeShardBudgetCount {
		value++
	}
	if value == 0 {
		// Zero disables existing limiters, which would turn a small fleet total
		// into an unbounded shard. Keep a hard one-unit ceiling instead.
		return 1
	}
	return value
}

func shardFleetFloat(total float64) float64 {
	if total <= 0 || runtimeShardBudgetCount <= 1 {
		return total
	}
	return total / float64(runtimeShardBudgetCount)
}

func shardFleetIntAllowZero(total int) int {
	if total <= 0 || runtimeShardBudgetCount <= 1 {
		return total
	}
	value := total / runtimeShardBudgetCount
	if runtimeShardBudgetIndex < total%runtimeShardBudgetCount {
		value++
	}
	return value
}

func shardFleetInterval(interval time.Duration) time.Duration {
	if interval <= 0 || runtimeShardBudgetCount <= 1 {
		return interval
	}
	return interval * time.Duration(runtimeShardBudgetCount)
}

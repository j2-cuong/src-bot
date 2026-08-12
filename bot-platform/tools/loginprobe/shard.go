package main

import (
	"errors"
	"fmt"
	"os"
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
	shardAffinityTeam         = "team"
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
	affinity := strings.ToLower(strings.TrimSpace(os.Getenv("BOT_SHARD_AFFINITY")))
	if affinity == "" {
		affinity = shardAffinityOrganization
	}
	configuredMaxActiveBots, err := configuredInt("BOT_FLEET_MAX_ACTIVE_BOTS", 0, 0, 960)
	if err != nil {
		return err
	}
	maxActiveBots := configuredMaxActiveBots
	maxActiveBotsArgumentSet := false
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
		case "--shard-affinity":
			if _, duplicate := seenArguments[normalizedName]; duplicate {
				return errors.New("--shard-affinity may only be specified once")
			}
			seenArguments[normalizedName] = struct{}{}
			raw, valueErr := readValue()
			if valueErr != nil {
				return valueErr
			}
			affinity = strings.ToLower(strings.TrimSpace(raw))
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
			maxActiveBotsArgumentSet = true
		default:
			return fmt.Errorf("unknown argument %q", arguments[position])
		}
	}

	if index >= count {
		return fmt.Errorf("BOT_SHARD_INDEX/--shard-index must be between 0 and shard count minus 1")
	}
	if affinity != shardAffinityOrganization && affinity != shardAffinityTeam {
		return errors.New("BOT_SHARD_AFFINITY/--shard-affinity must be organization or team")
	}
	if maxActiveBotsArgumentSet && maxActiveBots != configuredMaxActiveBots {
		return errors.New("BOT_FLEET_MAX_ACTIVE_BOTS and --fleet-max-active-bots must match")
	}
	runtimeShardConfig = shardConfig{Index: index, Count: count, Affinity: affinity}
	runtimeFleetMaxActiveBots = maxActiveBots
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
	allowUnbounded, err := configuredBool("BOT_FLEET_ALLOW_UNBOUNDED", false)
	if err != nil {
		return err
	}
	if releaseBuild && allowUnbounded {
		return fmt.Errorf("BOT_FLEET_ALLOW_UNBOUNDED is forbidden in release builds")
	}
	behavior := botbehavior.DefaultConfig()
	if active > 1 {
		organizationConfig := organization.DefaultConfig()
		type ceiling struct {
			name               string
			fallback, min, max int
		}
		ceilings := []ceiling{
			{name: "BOT_LOGIN_MAX_CONCURRENT", fallback: 4, min: 1, max: 32},
			{name: "BOT_GS_HANDOFF_MAX_CONCURRENT", fallback: 16, min: 1, max: 64},
			{name: "BOT_ORG_FRIEND_PACKET_BURST", fallback: organizationConfig.FriendshipPacketBurst, min: 1, max: 1000},
			{name: "BOT_SKILL_RESET_START_BURST", fallback: behavior.SkillResetStartBurst, min: 1, max: 20},
			{name: "BOT_ITEM_ACTIONS_PER_SECOND", fallback: behavior.ItemActionsPerSecond, min: 1, max: 100},
			{name: "BOT_ITEM_ACTION_BURST", fallback: behavior.ItemActionBurst, min: 1, max: 500},
		}
		for _, item := range ceilings {
			value := effectiveShardCeiling(item.name, item.fallback, item.min, item.max)
			if value < active {
				return fmt.Errorf("%s=%d is smaller than %d active shards; increase the fleet total or reduce shard count", item.name, value, active)
			}
		}
		optional := []ceiling{
			{name: "BOT_COMBAT_AURA_DAMAGE_QUOTA", fallback: behavior.AuraDamageQuota, min: 0, max: 300},
			{name: "BOT_COMBAT_MAX_CONCURRENT_ENGAGED", fallback: behavior.MaxConcurrentEngaged, min: 0, max: 1000},
		}
		for _, item := range optional {
			value := effectiveShardCeiling(item.name, item.fallback, item.min, item.max)
			if value > 0 && value < active {
				return fmt.Errorf("%s=%d cannot be divided across %d active shards without exceeding the fleet ceiling", item.name, value, active)
			}
		}
	}
	if err := validateShardCeilingPair("BOT_PACKETS_PER_SECOND", behavior.PacketsPerSecond,
		"BOT_PACKET_BURST", behavior.PacketBurst, 100000, active, allowUnbounded); err != nil {
		return err
	}
	if err := validateShardCeilingPair("BOT_GS_PACKETS_PER_SECOND", 72,
		"BOT_GS_PACKET_BURST", 16, 100000, active, allowUnbounded); err != nil {
		return err
	}
	return validateShardCeilingPair("BOT_GS_COMBAT_COST_PER_SECOND", 36,
		"BOT_GS_COMBAT_COST_BURST", 16, 100000, active, allowUnbounded)
}

func validateShardCeilingPair(rateName string, rateFallback int, burstName string, burstFallback int,
	maximum, active int, allowUnbounded bool) error {
	rate := effectiveShardCeiling(rateName, rateFallback, 0, maximum)
	burst := effectiveShardCeiling(burstName, burstFallback, 0, maximum)
	if rate <= 0 || burst <= 0 {
		if allowUnbounded && rate <= 0 && burst <= 0 {
			return nil
		}
		return fmt.Errorf("%s=%d and %s=%d must both be positive for %d active shards; set BOT_FLEET_ALLOW_UNBOUNDED=true only for an intentional unbounded run",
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

func effectiveShardCeiling(name string, fallback, minimum, maximum int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return fallback
	}
	return value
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
	memoryLimitMB, err := configuredInt("BOT_GOMEMLIMIT_MB", 0, 0, 1048576)
	if err != nil {
		return err
	}
	if memoryLimitMB > 0 {
		debug.SetMemoryLimit(int64(memoryLimitMB) * 1024 * 1024)
	}
	if err := configureShardDiagnosticEnvironment(); err != nil {
		return err
	}
	fmt.Printf("SHARD_RUNTIME_OK gomaxprocs=%d logical_cpus=%d active_shards=%d gomemlimit_mb=%d\n",
		processors, goruntime.NumCPU(), active, memoryLimitMB)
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
		{name: "BOT_LOG_MAX_TOTAL_MB", fallback: 1024, minimum: 1, maximum: 1024, logBudget: true},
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

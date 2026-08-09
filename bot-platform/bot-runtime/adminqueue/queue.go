// Package adminqueue provides the typed file bridge for bot-only server
// operations. It stays separate from grantqueue so the deployed item grant
// protocol and its cooldown behavior remain unchanged.
package adminqueue

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	RequestFileName = "bot_ops.tsv"
	DoneFileName    = "bot_ops_done.tsv"
	RosterFileName  = "bot_ops_roster.tsv"
	PolicyFileName  = "bot_ops_policy.tsv"
	OnlineFileName  = "bot_ops_online.tsv"
	DailyFileName   = "bot_ops_daily.tsv"

	DailyResourceAmount = 22500
	// One batch performs four item mutations (3->1 or 1->3). Eight batches
	// stay within the GameServer's 32-work budget for a single poll.
	MaxExchangeBatches = 8
	MaxEnhanceCrystals = 16
	MaxRecycleItems    = 256
	// KLib.LoadTabFile requires every request row to have one fixed width.
	requestArgumentColumns = 5
	requestColumnCount     = 6 + requestArgumentColumns
	maxReceiptCache        = 16384
	receiptCacheTrim       = 1024
	dailyLedgerCheck       = time.Second
)

type Operation string

const (
	OpLifeSkillLevel         Operation = "LIFESKILL_LEVEL"
	OpPartyDailyResource     Operation = "PARTY_DAILY_RESOURCE"
	OpCraftGoodsCash         Operation = "CRAFT_GOODS_CASH"
	OpRecycleCraftItems      Operation = "RECYCLE_CRAFT_ITEMS"
	OpRepairKimTe            Operation = "REPAIR_KIMTE"
	OpCrystalExchange        Operation = "CRYSTAL_EXCHANGE"
	OpEnhanceEquipmentDirect Operation = "ENHANCE_EQUIPMENT_DIRECT"
	OpEnhanceTransferDirect  Operation = "ENHANCE_TRANSFER_DIRECT"
	OpResetSkillPoint        Operation = "RESET_SKILL_POINT"
	OpSkillBookPurchase      Operation = "SKILLBOOK_PURCHASE"
	OpSkillBookTrain         Operation = "SKILLBOOK_TRAIN"
)

type RosterEntry struct {
	RoleName     string
	TeamNumber   uint16
	TeamPosition byte
}

type Policy struct{}

type Receipt struct {
	RequestID string
	RoleName  string
	Operation Operation
	Status    string
	Detail    string
	UnixTime  int64
}

type Queue struct {
	directory string
	// bootID also binds roster, heartbeat, and requests to one bot process.
	// The bot-control directory ACL remains the local trust boundary.
	bootID string

	mu             sync.Mutex
	sequence       uint64
	online         map[string]time.Time
	lastHeartbeat  time.Time
	receipts       map[string]Receipt
	receiptOrder   []string
	receiptOffset  int64
	receiptTail    string
	receiptMod     time.Time
	receiptChecked time.Time
	compactPending bool
	dailyGranted   map[string]struct{}
	dailyDay       string
	dailySize      int64
	dailyMod       time.Time
	dailyChecked   time.Time
}

func Open(directory string) (*Queue, error) {
	info, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", directory)
	}
	var boot [16]byte
	if _, err := rand.Read(boot[:]); err != nil {
		return nil, fmt.Errorf("create boot id: %w", err)
	}
	queue := &Queue{
		directory:    directory,
		bootID:       hex.EncodeToString(boot[:]),
		online:       make(map[string]time.Time),
		receipts:     make(map[string]Receipt),
		dailyGranted: make(map[string]struct{}),
	}
	if err := queue.normalizeRequestFile(); err != nil {
		return nil, fmt.Errorf("normalize request queue: %w", err)
	}
	return queue, nil
}

func (q *Queue) Directory() string { return q.directory }

// DailyResourceGranted reads the GameServer-owned durable daily ledger. It is
// intentionally read-only and lets every party member avoid projecting a
// second grant after reconnecting later on the same day.
func (q *Queue) DailyResourceGranted(team uint16, role string, now time.Time) bool {
	if q == nil || team == 0 || strings.TrimSpace(role) == "" || now.IsZero() {
		return false
	}
	day := now.Format("20060102")
	q.mu.Lock()
	defer q.mu.Unlock()
	q.refreshDailyLedgerLocked(day, now)
	_, granted := q.dailyGranted[dailyGrantKey(day, team, role)]
	return granted
}

func (q *Queue) refreshDailyLedgerLocked(day string, now time.Time) {
	if q.dailyDay != day {
		q.dailyGranted = make(map[string]struct{})
		q.dailyDay = day
		q.dailySize = 0
		q.dailyMod = time.Time{}
		q.dailyChecked = time.Time{}
	}
	if !q.dailyChecked.IsZero() && now.Sub(q.dailyChecked) < dailyLedgerCheck {
		return
	}
	q.dailyChecked = now
	path := filepath.Join(q.directory, DailyFileName)
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if info.Size() == q.dailySize && info.ModTime().Equal(q.dailyMod) {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	granted := make(map[string]struct{})
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) < 4 || fields[0] != "MEMBER_DONE" || fields[1] != day {
			continue
		}
		value, err := strconv.ParseUint(fields[2], 10, 16)
		if err == nil && value != 0 && strings.TrimSpace(fields[3]) != "" {
			granted[dailyGrantKey(day, uint16(value), fields[3])] = struct{}{}
		}
	}
	q.dailyGranted = granted
	q.dailySize = info.Size()
	q.dailyMod = info.ModTime()
}

func dailyGrantKey(day string, team uint16, role string) string {
	return day + ":" + strconv.FormatUint(uint64(team), 10) + ":" + strings.ToLower(strings.TrimSpace(role))
}

func (q *Queue) PublishRoster(entries []RosterEntry) error {
	var builder strings.Builder
	builder.WriteString("RoleName\tTeamNumber\tTeamPosition\tSessionToken\n")
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		role := strings.TrimSpace(entry.RoleName)
		key := strings.ToLower(role)
		if validateRole(role) != nil || entry.TeamNumber == 0 || entry.TeamPosition < 1 || entry.TeamPosition > 6 {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		fmt.Fprintf(&builder, "%s\t%d\t%d\t%s\n", role, entry.TeamNumber, entry.TeamPosition, q.bootID)
	}
	return writeFileAtomic(filepath.Join(q.directory, RosterFileName), builder.String())
}

func (q *Queue) PublishPolicy(_ Policy) error {
	content := fmt.Sprintf("Key\tValue\nDailyResourceAmount\t%d\n", DailyResourceAmount)
	return writeFileAtomic(filepath.Join(q.directory, PolicyFileName), content)
}

func (q *Queue) RequestLifeSkillRecipe(role string, recipeID uint16, now time.Time) (string, error) {
	return q.requestLifeSkillRecipe("", role, recipeID, now)
}

func (q *Queue) RequestLifeSkillRecipeWithID(requestID, role string, recipeID uint16, now time.Time) (string, error) {
	return q.requestLifeSkillRecipe(requestID, role, recipeID, now)
}

func (q *Queue) requestLifeSkillRecipe(requestID, role string, recipeID uint16, now time.Time) (string, error) {
	if recipeID == 0 {
		return "", fmt.Errorf("recipe id must be positive")
	}
	return q.requestWithID(requestID, role, OpLifeSkillLevel, now, recipeID)
}

func (q *Queue) RequestPartyDailyResource(role string, teamNumber uint16, now time.Time) (string, error) {
	return q.requestPartyDailyResource("", role, teamNumber, now)
}

func (q *Queue) RequestPartyDailyResourceWithID(requestID, role string, teamNumber uint16, now time.Time) (string, error) {
	return q.requestPartyDailyResource(requestID, role, teamNumber, now)
}

func (q *Queue) requestPartyDailyResource(requestID, role string, teamNumber uint16, now time.Time) (string, error) {
	if teamNumber == 0 {
		return "", fmt.Errorf("team number must be positive")
	}
	return q.requestWithID(requestID, role, OpPartyDailyResource, now, teamNumber)
}

func (q *Queue) RequestCraftGoodsCash(role string, shopID, goodsID, count int, now time.Time) (string, error) {
	return q.requestCraftGoodsCash("", role, shopID, goodsID, count, now)
}

func (q *Queue) RequestCraftGoodsCashWithID(requestID, role string, shopID, goodsID, count int, now time.Time) (string, error) {
	return q.requestCraftGoodsCash(requestID, role, shopID, goodsID, count, now)
}

func (q *Queue) requestCraftGoodsCash(requestID, role string, shopID, goodsID, count int, now time.Time) (string, error) {
	if shopID < 1 || shopID > 65535 {
		return "", fmt.Errorf("shop id must be in 1..65535")
	}
	if goodsID < 1 {
		return "", fmt.Errorf("goods id must be positive")
	}
	if count < 1 || count > 65535 {
		return "", fmt.Errorf("goods count must be in 1..65535")
	}
	return q.requestWithID(requestID, role, OpCraftGoodsCash, now, shopID, goodsID, count)
}

// RequestRecycleCraftItems asks the GameServer to validate exact bot-crafted
// equipment IDs and apply the native aggregate conversion rounding once.
func (q *Queue) RequestRecycleCraftItems(role string, itemIDs []uint32, now time.Time) (string, error) {
	return q.requestRecycleCraftItems("", role, itemIDs, now)
}

func (q *Queue) RequestRecycleCraftItemsWithID(requestID, role string, itemIDs []uint32, now time.Time) (string, error) {
	return q.requestRecycleCraftItems(requestID, role, itemIDs, now)
}

func (q *Queue) requestRecycleCraftItems(requestID, role string, itemIDs []uint32, now time.Time) (string, error) {
	if len(itemIDs) < 1 || len(itemIDs) > MaxRecycleItems {
		return "", fmt.Errorf("craft recycle item count must be in 1..%d", MaxRecycleItems)
	}
	canonical := append([]uint32(nil), itemIDs...)
	sort.Slice(canonical, func(i, j int) bool { return canonical[i] < canonical[j] })
	parts := make([]string, len(canonical))
	for index, itemID := range canonical {
		if itemID == 0 {
			return "", fmt.Errorf("craft recycle item ids must be positive")
		}
		if index > 0 && itemID == canonical[index-1] {
			return "", fmt.Errorf("craft recycle item ids must be distinct")
		}
		parts[index] = strconv.FormatUint(uint64(itemID), 10)
	}
	return q.requestWithID(requestID, role, OpRecycleCraftItems, now, strings.Join(parts, ","))
}

func (q *Queue) RequestKimTe(role string, equipmentID uint32, now time.Time) (string, error) {
	return q.requestKimTe("", role, equipmentID, now)
}

func (q *Queue) RequestKimTeWithID(requestID, role string, equipmentID uint32, now time.Time) (string, error) {
	return q.requestKimTe(requestID, role, equipmentID, now)
}

func (q *Queue) requestKimTe(requestID, role string, equipmentID uint32, now time.Time) (string, error) {
	if equipmentID == 0 {
		return "", fmt.Errorf("equipment id must be positive")
	}
	return q.requestWithID(requestID, role, OpRepairKimTe, now, equipmentID)
}

// RequestResetSkillPoint xin tẩy tủy kỹ năng. Đúng 5 cột tham số: level,
// faction, route, buildVersion, generation. Server phải từ chối yêu cầu mà
// expected_level/faction/route không khớp nhân vật hiện tại, và bỏ qua yêu
// cầu có generation nhỏ hơn cái đã áp — idempotent qua restart (spec 03 §3.4).
func (q *Queue) RequestResetSkillPoint(role string, level, faction, route uint8,
	buildVersion string, generation uint64, now time.Time) (string, error) {
	return q.requestResetSkillPoint("", role, level, faction, route, buildVersion, generation, now)
}

func (q *Queue) RequestResetSkillPointWithID(requestID, role string, level, faction, route uint8,
	buildVersion string, generation uint64, now time.Time) (string, error) {
	return q.requestResetSkillPoint(requestID, role, level, faction, route, buildVersion, generation, now)
}

func (q *Queue) requestResetSkillPoint(requestID, role string, level, faction, route uint8,
	buildVersion string, generation uint64, now time.Time) (string, error) {
	if level == 0 {
		return "", fmt.Errorf("expected level must be positive")
	}
	if faction == 0 || route == 0 {
		return "", fmt.Errorf("expected faction and route are required")
	}
	if buildVersion == "" {
		return "", fmt.Errorf("build version is required")
	}
	if generation == 0 {
		return "", fmt.Errorf("generation must be positive")
	}
	return q.requestWithID(requestID, role, OpResetSkillPoint, now, level, faction, route, buildVersion, generation)
}

// RequestSkillBookPurchase xin phát đúng quyển mật tịch (môn phái, hệ phái)
// và bậc cho cấp hiện tại. Server phải từ chối nếu cấp chưa đạt mốc bậc
// (spec 03 §5.2).
func (q *Queue) RequestSkillBookPurchase(role string, faction, route uint8, level byte, now time.Time) (string, error) {
	return q.requestSkillBookPurchase("", role, faction, route, level, now)
}

func (q *Queue) RequestSkillBookPurchaseWithID(requestID, role string, faction, route uint8, level byte, now time.Time) (string, error) {
	return q.requestSkillBookPurchase(requestID, role, faction, route, level, now)
}

func (q *Queue) requestSkillBookPurchase(requestID, role string, faction, route uint8, level byte, now time.Time) (string, error) {
	if faction == 0 || route == 0 {
		return "", fmt.Errorf("faction and route are required")
	}
	if level == 0 {
		return "", fmt.Errorf("level must be positive")
	}
	return q.requestWithID(requestID, role, OpSkillBookPurchase, now, faction, route, level)
}

// RequestSkillBookTrain asks the GameServer to run the bounded fast-training
// flow against the currently equipped manual. The server owns every guard and
// mutation, and the request carries no template that could select another book.
func (q *Queue) RequestSkillBookTrain(role string, now time.Time) (string, error) {
	return q.requestWithID("", role, OpSkillBookTrain, now)
}

func (q *Queue) RequestSkillBookTrainWithID(requestID, role string, now time.Time) (string, error) {
	return q.requestWithID(requestID, role, OpSkillBookTrain, now)
}

// RequestCrystalExchange exchanges adjacent levels and keeps the input binding
// state on every produced crystal.
func (q *Queue) RequestCrystalExchange(role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error) {
	return q.requestCrystalExchange("", role, fromLevel, toLevel, bind, batches, 0, now)
}

func (q *Queue) RequestCrystalExchangeWithID(requestID, role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error) {
	return q.requestCrystalExchange(requestID, role, fromLevel, toLevel, bind, batches, 0, now)
}

// RequestCrystalExchangeFrom targets one exact stack. It is used only to
// normalize stacked crystals into singleton runtime IDs before enhancement.
func (q *Queue) RequestCrystalExchangeFrom(role string, fromLevel, toLevel, bind, batches int,
	sourceID uint32, now time.Time) (string, error) {
	return q.requestCrystalExchangeFrom("", role, fromLevel, toLevel, bind, batches, sourceID, now)
}

func (q *Queue) RequestCrystalExchangeFromWithID(requestID, role string, fromLevel, toLevel, bind, batches int,
	sourceID uint32, now time.Time) (string, error) {
	return q.requestCrystalExchangeFrom(requestID, role, fromLevel, toLevel, bind, batches, sourceID, now)
}

func (q *Queue) requestCrystalExchangeFrom(requestID, role string, fromLevel, toLevel, bind, batches int,
	sourceID uint32, now time.Time) (string, error) {
	if sourceID == 0 {
		return "", fmt.Errorf("source crystal id must be positive")
	}
	return q.requestCrystalExchange(requestID, role, fromLevel, toLevel, bind, batches, sourceID, now)
}

func (q *Queue) requestCrystalExchange(requestID, role string, fromLevel, toLevel, bind, batches int,
	sourceID uint32, now time.Time) (string, error) {
	if fromLevel < 1 || fromLevel > 12 || toLevel < 1 || toLevel > 12 {
		return "", fmt.Errorf("crystal levels must be in 1..12")
	}
	if fromLevel-toLevel != 1 && toLevel-fromLevel != 1 {
		return "", fmt.Errorf("crystal exchange must use adjacent levels")
	}
	if bind != 0 && bind != 1 {
		return "", fmt.Errorf("bind must be 0 or 1")
	}
	if batches < 1 || batches > MaxExchangeBatches {
		return "", fmt.Errorf("exchange batches must be in 1..%d", MaxExchangeBatches)
	}
	if sourceID != 0 {
		return q.requestWithID(requestID, role, OpCrystalExchange, now, fromLevel, toLevel, bind, batches, sourceID)
	}
	return q.requestWithID(requestID, role, OpCrystalExchange, now, fromLevel, toLevel, bind, batches)
}

func (q *Queue) RequestEnhanceTransferDirect(role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error) {
	return q.requestEnhanceTransferDirect("", role, oldID, newID, expectedEnhance, now)
}

func (q *Queue) RequestEnhanceTransferDirectWithID(requestID, role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error) {
	return q.requestEnhanceTransferDirect(requestID, role, oldID, newID, expectedEnhance, now)
}

func (q *Queue) requestEnhanceTransferDirect(requestID, role string, oldID, newID uint32, expectedEnhance uint8, now time.Time) (string, error) {
	if oldID == 0 || newID == 0 || oldID == newID {
		return "", fmt.Errorf("transfer equipment ids must be distinct and positive")
	}
	if expectedEnhance < 1 || expectedEnhance > 16 {
		return "", fmt.Errorf("transfer enhancement must be in 1..16")
	}
	return q.requestWithID(requestID, role, OpEnhanceTransferDirect, now, oldID, newID, expectedEnhance)
}

// RequestEnhanceEquipmentDirect asks the GameServer to consume the exact
// singleton crystals and regenerate the equipped item at the next level.
func (q *Queue) RequestEnhanceEquipmentDirect(role string, equipmentID uint32,
	fromEnhance, targetEnhance uint8, crystalIDs []uint32, now time.Time) (string, error) {
	return q.requestEnhanceEquipmentDirect("", role, equipmentID, fromEnhance, targetEnhance, crystalIDs, now)
}

func (q *Queue) RequestEnhanceEquipmentDirectWithID(requestID, role string, equipmentID uint32,
	fromEnhance, targetEnhance uint8, crystalIDs []uint32, now time.Time) (string, error) {
	return q.requestEnhanceEquipmentDirect(requestID, role, equipmentID, fromEnhance, targetEnhance, crystalIDs, now)
}

func (q *Queue) requestEnhanceEquipmentDirect(requestID, role string, equipmentID uint32,
	fromEnhance, targetEnhance uint8, crystalIDs []uint32, now time.Time) (string, error) {
	if equipmentID == 0 {
		return "", fmt.Errorf("equipment id must be positive")
	}
	if targetEnhance < 1 || targetEnhance > 12 || int(targetEnhance) != int(fromEnhance)+1 {
		return "", fmt.Errorf("target enhancement must be the next level in 1..12")
	}
	if len(crystalIDs) < 1 || len(crystalIDs) > MaxEnhanceCrystals {
		return "", fmt.Errorf("enhancement crystal count must be in 1..%d", MaxEnhanceCrystals)
	}
	seen := make(map[uint32]struct{}, len(crystalIDs))
	parts := make([]string, len(crystalIDs))
	for index, id := range crystalIDs {
		if id == 0 {
			return "", fmt.Errorf("enhancement crystal ids must be positive")
		}
		if _, exists := seen[id]; exists {
			return "", fmt.Errorf("enhancement crystal ids must be distinct")
		}
		seen[id] = struct{}{}
		parts[index] = strconv.FormatUint(uint64(id), 10)
	}
	return q.requestWithID(requestID, role, OpEnhanceEquipmentDirect, now, equipmentID, fromEnhance,
		targetEnhance, strings.Join(parts, ","))
}

func (q *Queue) request(role string, operation Operation, now time.Time, args ...any) (string, error) {
	return q.requestWithID("", role, operation, now, args...)
}

func (q *Queue) requestWithID(requestID, role string, operation Operation, now time.Time, args ...any) (string, error) {
	role = strings.TrimSpace(role)
	if err := validateRole(role); err != nil {
		return "", err
	}
	if _, allowed := allowedOperations[operation]; !allowed {
		return "", fmt.Errorf("unsupported admin operation %q", operation)
	}
	if now.IsZero() {
		return "", fmt.Errorf("issued time is required")
	}
	if len(args) > requestArgumentColumns {
		return "", fmt.Errorf("too many admin operation arguments")
	}

	if requestID != "" && !validRequestID(requestID) {
		return "", fmt.Errorf("request id is invalid")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if requestID == "" {
		q.sequence++
		requestID = fmt.Sprintf("%s-%d-%s-%d", q.bootID, now.Unix(), sanitize(role), q.sequence)
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "v2\t%s\t%s\t%s\t%s", requestID, role, operation, q.bootID)
	for index := 0; index < requestArgumentColumns; index++ {
		value := "0"
		if index < len(args) {
			value = fmt.Sprint(args[index])
		}
		if strings.ContainsAny(value, "\t\r\n") {
			return "", fmt.Errorf("invalid admin operation argument")
		}
		builder.WriteByte('\t')
		builder.WriteString(value)
	}
	fmt.Fprintf(&builder, "\t%d\n", now.Unix())
	if err := q.appendLocked(builder.String()); err != nil {
		return "", err
	}
	return requestID, nil
}

var allowedOperations = map[Operation]struct{}{
	OpLifeSkillLevel: {}, OpPartyDailyResource: {}, OpCraftGoodsCash: {}, OpRecycleCraftItems: {},
	OpRepairKimTe: {}, OpCrystalExchange: {}, OpEnhanceEquipmentDirect: {},
	OpEnhanceTransferDirect: {}, OpResetSkillPoint: {}, OpSkillBookPurchase: {},
	OpSkillBookTrain: {},
}

func (q *Queue) Receipt(requestID string) (Receipt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.refreshReceiptsLocked(); err != nil {
		return Receipt{}, false
	}
	receipt, ok := q.receipts[requestID]
	return receipt, ok
}

func (q *Queue) refreshReceiptsLocked() error {
	return q.refreshReceiptsLockedForce(false)
}

func (q *Queue) refreshReceiptsLockedForce(force bool) error {
	// All bot sessions share this queue. Avoid one filesystem stat per session
	// tick while still making receipts visible quickly.
	now := time.Now()
	if !force && !q.receiptChecked.IsZero() && now.Sub(q.receiptChecked) < 250*time.Millisecond {
		return nil
	}
	q.receiptChecked = now
	path := filepath.Join(q.directory, DoneFileName)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			q.receipts = make(map[string]Receipt)
			q.receiptOrder = nil
			q.receiptOffset = 0
			q.receiptTail = ""
			q.receiptMod = time.Time{}
			return nil
		}
		return err
	}
	if info.Size() == q.receiptOffset && info.ModTime().Equal(q.receiptMod) {
		return nil
	}
	if info.Size() < q.receiptOffset ||
		(info.Size() == q.receiptOffset && !q.receiptMod.IsZero() && !info.ModTime().Equal(q.receiptMod)) {
		q.receipts = make(map[string]Receipt)
		q.receiptOrder = nil
		q.receiptOffset = 0
		q.receiptTail = ""
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(q.receiptOffset, io.SeekStart); err != nil {
		return err
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	q.receiptOffset += int64(len(raw))
	data := q.receiptTail + string(raw)
	lastNewline := strings.LastIndexByte(data, '\n')
	if lastNewline < 0 {
		q.receiptTail = data
	} else {
		q.receiptTail = data[lastNewline+1:]
		for _, line := range strings.Split(data[:lastNewline], "\n") {
			receipt, ok := parseReceiptLine(line)
			if ok {
				q.storeReceiptLocked(receipt)
			}
		}
	}
	q.receiptMod = info.ModTime()
	return nil
}

func normalizeRequestLine(line string) string {
	line = strings.TrimSuffix(line, "\r")
	fields := strings.Split(line, "\t")
	if len(fields) < 6 || fields[0] != "v2" || len(fields)-6 > requestArgumentColumns {
		return line
	}
	issuedAt := strings.TrimSpace(fields[len(fields)-1])
	if _, err := strconv.ParseInt(issuedAt, 10, 64); err != nil {
		return line
	}
	normalized := make([]string, 0, requestColumnCount)
	normalized = append(normalized, fields[:5]...)
	normalized = append(normalized, fields[5:len(fields)-1]...)
	for len(normalized) < requestColumnCount-1 {
		normalized = append(normalized, "0")
	}
	normalized = append(normalized, issuedAt)
	return strings.Join(normalized, "\t")
}

func (q *Queue) normalizeRequestFile() error {
	path := filepath.Join(q.directory, RequestFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	for index, line := range lines {
		if line == "" {
			continue
		}
		normalized := normalizeRequestLine(line)
		if normalized != line {
			lines[index] = normalized
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeFileAtomic(path, strings.Join(lines, "\n"))
}

func (q *Queue) storeReceiptLocked(receipt Receipt) {
	if _, exists := q.receipts[receipt.RequestID]; !exists {
		q.receiptOrder = append(q.receiptOrder, receipt.RequestID)
	}
	q.receipts[receipt.RequestID] = receipt
	if len(q.receiptOrder) <= maxReceiptCache+receiptCacheTrim {
		return
	}
	drop := len(q.receiptOrder) - maxReceiptCache
	for _, requestID := range q.receiptOrder[:drop] {
		delete(q.receipts, requestID)
	}
	copy(q.receiptOrder, q.receiptOrder[drop:])
	q.receiptOrder = q.receiptOrder[:len(q.receiptOrder)-drop]
}

func parseReceiptLine(line string) (Receipt, bool) {
	fields := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
	if len(fields) < 6 || fields[0] == "" || fields[0] == "RequestId" {
		return Receipt{}, false
	}
	unixTime, err := strconv.ParseInt(strings.TrimSpace(fields[len(fields)-1]), 10, 64)
	if err != nil {
		return Receipt{}, false
	}
	return Receipt{
		RequestID: fields[0], RoleName: fields[1], Operation: Operation(fields[2]),
		Status: fields[3], Detail: strings.Join(fields[4:len(fields)-1], "\t"), UnixTime: unixTime,
	}, true
}

func (q *Queue) Completed(requestID string) bool {
	receipt, ok := q.Receipt(requestID)
	return ok && receipt.Status == "OK"
}

func (q *Queue) OperationStatus(requestID string) (status, detail string, found bool) {
	receipt, ok := q.Receipt(requestID)
	if !ok {
		return "", "", false
	}
	return receipt.Status, receipt.Detail, true
}

func (q *Queue) Cleanup() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return writeFileAtomic(filepath.Join(q.directory, RequestFileName), "")
}

const heartbeatInterval = 5 * time.Second

func (q *Queue) MarkOnline(role string, now time.Time) {
	role = strings.TrimSpace(role)
	if validateRole(role) != nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.online[role] = now
	if now.Sub(q.lastHeartbeat) < heartbeatInterval {
		return
	}
	q.lastHeartbeat = now
	if err := q.flushHeartbeatLocked(now); err != nil {
		q.lastHeartbeat = time.Time{}
	}
}

func (q *Queue) MarkOffline(role string, now time.Time) {
	q.MarkOfflineBatch([]string{role}, now)
}

// MarkOfflineBatch collapses a mass disconnect into one durable heartbeat rewrite.
func (q *Queue) MarkOfflineBatch(roles []string, now time.Time) {
	if len(roles) == 0 {
		return
	}
	valid := make([]string, 0, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role != "" {
			valid = append(valid, role)
		}
	}
	if len(valid) == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, role := range valid {
		delete(q.online, role)
	}
	q.lastHeartbeat = now
	if err := q.flushHeartbeatLocked(now); err != nil {
		q.lastHeartbeat = time.Time{}
	}
}

func (q *Queue) flushHeartbeatLocked(now time.Time) error {
	var builder strings.Builder
	builder.WriteString("RoleName\tUnixTime\tSessionToken\n")
	for role, seen := range q.online {
		if now.Sub(seen) > 2*heartbeatInterval {
			delete(q.online, role)
			continue
		}
		fmt.Fprintf(&builder, "%s\t%d\t%s\n", role, seen.Unix(), q.bootID)
	}
	return writeFileAtomic(filepath.Join(q.directory, OnlineFileName), builder.String())
}

func (q *Queue) appendLocked(line string) error {
	if q.compactPending || q.sequence%128 == 0 {
		if err := q.compactLocked(); err != nil {
			q.compactPending = true
			return fmt.Errorf("compact request queue: %w", err)
		}
		q.compactPending = false
	}
	file, err := os.OpenFile(filepath.Join(q.directory, RequestFileName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(line); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return nil
}

func (q *Queue) compactLocked() error {
	if err := q.refreshReceiptsLockedForce(true); err != nil {
		return err
	}
	requestRaw, err := os.ReadFile(filepath.Join(q.directory, RequestFileName))
	if err != nil {
		return err
	}
	var builder strings.Builder
	for _, line := range strings.Split(string(requestRaw), "\n") {
		if line == "" {
			continue
		}
		line = normalizeRequestLine(line)
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		if _, completed := q.receipts[fields[1]]; completed {
			continue
		}
		builder.WriteString(line)
		builder.WriteByte('\n')
	}
	return writeFileAtomic(filepath.Join(q.directory, RequestFileName), builder.String())
}

func validateRole(role string) error {
	if strings.TrimSpace(role) == "" || strings.ContainsAny(role, "\t\r\n") {
		return fmt.Errorf("invalid role name")
	}
	return nil
}

func validRequestID(value string) bool {
	if len(value) < 1 || len(value) > 128 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || strings.ContainsRune("._:-", rune(character)) {
			continue
		}
		return false
	}
	return true
}

func writeFileAtomic(path, content string) error {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 7
	}
	var renameErr error
	for attempt := 0; attempt < attempts; attempt++ {
		renameErr = os.Rename(temporary, path)
		if renameErr == nil {
			return nil
		}
		if attempt+1 < attempts {
			time.Sleep((10 * time.Millisecond) << attempt)
		}
	}
	return fmt.Errorf("replace %s: %w", path, renameErr)
}

func sanitize(value string) string {
	var builder strings.Builder
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		default:
			builder.WriteByte('_')
		}
	}
	return builder.String()
}

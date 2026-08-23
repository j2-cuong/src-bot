// Package adminqueue provides the typed file bridge for bot-only server
// operations. It stays separate from grantqueue so the deployed item grant
// protocol and its cooldown behavior remain unchanged.
package adminqueue

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
	DefenseFileName = "bot_defense_active.json"

	DailyResourceAmount = 22500
	// One batch performs four item mutations (3->1 or 1->3). Eight batches
	// stay within the GameServer's 32-work budget for a single poll.
	MaxExchangeBatches       = 8
	MaxEnhanceCrystals       = 16
	MaxRecycleItems          = 256
	MaxCraftGoodsKinds       = 16
	MaxCraftGoodsTarget      = 30
	MaxCraftGoodsTargetTotal = MaxCraftGoodsKinds * MaxCraftGoodsTarget
	MaxCraftGoodsPayloadSize = 8192
	// KLib.LoadTabFile requires every request row to have one fixed width.
	requestArgumentColumns = 5
	requestColumnCount     = 6 + requestArgumentColumns
	maxReceiptCache        = 16384
	receiptCacheTrim       = 1024
	dailyLedgerCheck       = time.Second
	receiptShardPrefix     = "bot_ops_done_gs_"
	receiptShardSuffix     = ".tsv"
	dailyShardPrefix       = "bot_ops_daily_gs_"
	dailyShardSuffix       = ".tsv"
	receiptLedgerVersion   = "v2"
	maxReceiptLineBytes    = 256 * 1024
	defenseIncidentCheck   = 250 * time.Millisecond
	// A single AOE can be observed by hundreds of bots before their shared
	// incident cache catches up. Keep that publish burst on one generation.
	DefenseIncidentDedupe = 5 * time.Second
	DefenseIncidentTTL    = 30 * time.Minute
	DefenseIncidentMaxTTL = 30 * time.Minute
)

type Operation string

const (
	OpLifeSkillLevel         Operation = "LIFESKILL_LEVEL"
	OpPartyDailyResource     Operation = "PARTY_DAILY_RESOURCE"
	OpCraftGoodsCash         Operation = "CRAFT_GOODS_CASH"
	OpCraftGoodsTargetBatch  Operation = "CRAFT_GOODS_TARGET_BATCH"
	OpRecycleCraftItems      Operation = "RECYCLE_CRAFT_ITEMS"
	OpRepairKimTe            Operation = "REPAIR_KIMTE"
	OpForgeStationProbe      Operation = "FORGE_STATION_PROBE"
	OpCrystalExchange        Operation = "CRYSTAL_EXCHANGE"
	OpEnhanceEquipmentDirect Operation = "ENHANCE_EQUIPMENT_DIRECT"
	OpEnhanceTransferDirect  Operation = "ENHANCE_TRANSFER_DIRECT"
	OpResetSkillPoint        Operation = "RESET_SKILL_POINT"
	OpSkillBookPurchase      Operation = "SKILLBOOK_PURCHASE"
	OpSkillBookTrain         Operation = "SKILLBOOK_TRAIN"
	OpAuraEnsure             Operation = "AURA_ENSURE"
	OpResetPKValue           Operation = "RESET_PK_VALUE"
	OpDuLongReputeConvert    Operation = "DU_LONG_REPUTE_CONVERT"
	// OpRallyTeleport dời một nhân vật sang bản đồ chiến trường PK.
	//
	// Phải đi qua GameServer chứ không gửi gói di chuyển từ bot: đổi bản đồ là
	// việc chỉ server làm được (me.NewWorld), và đây cũng là cách duy nhất đưa
	// bot tới đúng toạ độ tập kết của bang mà không phải chạy bộ xuyên map.
	// Không ngắt kết nối: nhân vật giữ nguyên phiên, chỉ đổi vị trí.
	OpRallyTeleport Operation = "RALLY_TELEPORT"
	// OpRallyRevive hồi sinh TẠI CHỖ trên bản đồ chiến trường, không dời vị trí.
	//
	// Vì sao tách khỏi OpRallyTeleport: cơ chế hoạt động phải giống Tống Kim —
	// chết thì hồi sinh rồi CHẠY BỘ ra đánh tiếp, không dùng Càn Khôn Phù và không
	// dịch chuyển. Chỉ hoạt động săn boss mới được phù. RALLY_TELEPORT luôn gọi
	// NewWorld, nên dùng nó cho mỗi lần chết là dồn một chùm NewWorld vào đúng lúc
	// mật độ giao tranh cao nhất — và theo dữ liệu vận hành thì chùm đổi bản đồ
	// mới là thứ làm GameServer sập.
	OpRallyRevive Operation = "RALLY_REVIVE"
	// OpMantleLadderRefresh xin GameServer mở một lượt làm mới Xếp Hạng tài phú —
	// đúng việc mà nút "Bot mua phi phong" trong thẻ Admin đang làm.
	//
	// Vì sao phải đi vòng qua GameServer: cấp phi phong bị chặn bởi
	// ValidateMantleEpoch, và epoch chỉ hợp lệ sau khi Gamecenter chạy xong hàng
	// rào PlayerHonor:BeginBotMantleRefresh trên MỌI GameServer đang có người.
	// Tiến trình bot không nói chuyện được với Gamecenter, nên nó nhờ GS đang giữ
	// phiên của mình phát lệnh đó.
	//
	// Một lượt là của CẢ HẠM ĐỘI, không phải của một nhân vật: hàng rào tự chặn
	// lượt thứ hai khi còn lượt đang chạy, và phía Go còn chặn thêm ở
	// MantleAutoTrigger để không rải chín yêu cầu giống nhau.
	OpMantleLadderRefresh Operation = "MANTLE_LADDER_REFRESH"
)

// CraftGoodsTarget is an inventory postcondition, not an additive grant.
// Retrying the same semantic request therefore cannot over-grant materials.
type CraftGoodsTarget struct {
	GoodsID     uint32
	TargetCount uint32
}

// DefenseIncident is the bounded fleet-wide response to one verified hostile
// player cast. Coordinates and map IDs are map-template/MPS values.
type DefenseIncident struct {
	RequestID        string `json:"request_id"`
	Generation       uint64 `json:"generation"`
	MapTemplateID    int32  `json:"map_template_id"`
	X                int32  `json:"x"`
	Y                int32  `json:"y"`
	AttackerNPCID    uint32 `json:"attacker_npc_id"`
	AttackerPlayerID uint32 `json:"attacker_player_id"`
	TargetNPCID      uint32 `json:"target_npc_id"`
	TargetPlayerID   uint32 `json:"target_player_id"`
	TongID           uint32 `json:"tong_id"`
	SourceRole       string `json:"source_role"`
	IssuedAtUnixNano int64  `json:"issued_at_unix_nano"`
	DeadlineUnixNano int64  `json:"deadline_unix_nano"`
}

func (incident DefenseIncident) Active(now time.Time) bool {
	nowUnixNano := now.UnixNano()
	return incident.Generation != 0 && incident.MapTemplateID > 0 &&
		incident.AttackerNPCID != 0 && incident.AttackerPlayerID != 0 &&
		incident.TargetNPCID != 0 && incident.IssuedAtUnixNano > 0 &&
		incident.DeadlineUnixNano > incident.IssuedAtUnixNano &&
		nowUnixNano >= incident.IssuedAtUnixNano && nowUnixNano < incident.DeadlineUnixNano
}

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

	ledgerVersion int
	serverID      int
	generation    string
	sequence      uint64
	source        string
	fileOrder     uint64
}

type receiptFileState struct {
	offset            int64
	tail              string
	mod               time.Time
	discardUntilBreak bool
	sequences         map[string]uint64
}

type receiptSource struct {
	path             string
	name             string
	expectedServerID int
	info             os.FileInfo
}

type dailyFileState struct {
	size int64
	mod  time.Time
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
	receiptFiles   map[string]*receiptFileState
	receiptChecked time.Time
	compactPending bool
	// Fence duplicate mutations while the original row still awaits a receipt.
	pendingRequests   map[string]string
	pendingSignatures map[string]string
	pendingIndexedAt  time.Time
	// pending là số dòng yêu cầu chưa có biên nhận trong RequestFileName, đếm
	// tăng dần từ lần compact gần nhất. Xem MaxPendingRequests.
	pending       int
	pendingKnown  bool
	lastRecountAt time.Time
	// lastCompactAt là lần viết lại RequestFileName gần nhất. Dùng để dọn theo
	// THỜI GIAN chứ không chỉ theo số lần nạp — xem appendLocked.
	lastCompactAt  time.Time
	dailyGranted   map[string]struct{}
	dailyDay       string
	dailyFiles     map[string]dailyFileState
	dailyChecked   time.Time
	defense        DefenseIncident
	defenseLoaded  bool
	defenseSize    int64
	defenseMod     time.Time
	defenseChecked time.Time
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
		directory:         directory,
		bootID:            hex.EncodeToString(boot[:]),
		online:            make(map[string]time.Time),
		receipts:          make(map[string]Receipt),
		receiptFiles:      make(map[string]*receiptFileState),
		pendingRequests:   make(map[string]string),
		pendingSignatures: make(map[string]string),
		dailyGranted:      make(map[string]struct{}),
		dailyFiles:        make(map[string]dailyFileState),
	}
	if err := queue.normalizeRequestFile(); err != nil {
		return nil, fmt.Errorf("normalize request queue: %w", err)
	}
	queue.mu.Lock()
	if err := queue.refreshReceiptsLockedForce(true); err != nil {
		queue.mu.Unlock()
		return nil, fmt.Errorf("load request receipts: %w", err)
	}
	if err := queue.reloadPendingRequestIndexLocked(time.Now()); err != nil {
		queue.mu.Unlock()
		return nil, fmt.Errorf("index pending request queue: %w", err)
	}
	queue.mu.Unlock()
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
		q.dailyFiles = make(map[string]dailyFileState)
		q.dailyChecked = time.Time{}
	}
	if !q.dailyChecked.IsZero() && now.Sub(q.dailyChecked) < dailyLedgerCheck {
		return
	}
	q.dailyChecked = now
	sources, err := q.dailySourcesLocked()
	if err != nil {
		return
	}
	unchanged := len(sources) == len(q.dailyFiles)
	for _, source := range sources {
		state, exists := q.dailyFiles[source.name]
		if !exists || state.size != source.info.Size() || !state.mod.Equal(source.info.ModTime()) {
			unchanged = false
			break
		}
	}
	if unchanged {
		return
	}
	granted := make(map[string]struct{})
	files := make(map[string]dailyFileState, len(sources))
	for _, source := range sources {
		data, readErr := os.ReadFile(source.path)
		if readErr != nil {
			return
		}
		sequences := make(map[string]uint64)
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
			kind, rowDay, teamText, role, generation, sequence, ok := parseDailyLedgerFields(fields, source)
			if !ok {
				continue
			}
			if generation != "" {
				if sequence <= sequences[generation] {
					continue
				}
				sequences[generation] = sequence
			}
			if kind != "MEMBER_DONE" || rowDay != day {
				continue
			}
			value, parseErr := strconv.ParseUint(teamText, 10, 16)
			if parseErr == nil && value != 0 && strings.TrimSpace(role) != "" {
				granted[dailyGrantKey(day, uint16(value), role)] = struct{}{}
			}
		}
		files[source.name] = dailyFileState{size: source.info.Size(), mod: source.info.ModTime()}
	}
	q.dailyGranted = granted
	q.dailyFiles = files
}

func (q *Queue) dailySourcesLocked() ([]receiptSource, error) {
	entries, err := os.ReadDir(q.directory)
	if err != nil {
		return nil, err
	}
	sources := make([]receiptSource, 0, 10)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		expectedServerID := 0
		if name != DailyFileName {
			if !strings.HasPrefix(name, dailyShardPrefix) || !strings.HasSuffix(name, dailyShardSuffix) {
				continue
			}
			value := strings.TrimSuffix(strings.TrimPrefix(name, dailyShardPrefix), dailyShardSuffix)
			parsed, parseErr := strconv.Atoi(value)
			if parseErr != nil || parsed <= 0 {
				continue
			}
			expectedServerID = parsed
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		sources = append(sources, receiptSource{
			path: filepath.Join(q.directory, name), name: name,
			expectedServerID: expectedServerID, info: info,
		})
	}
	sort.Slice(sources, func(i, j int) bool {
		leftLegacy := sources[i].name == DailyFileName
		rightLegacy := sources[j].name == DailyFileName
		if leftLegacy != rightLegacy {
			return leftLegacy
		}
		return sources[i].name < sources[j].name
	})
	return sources, nil
}

func parseDailyLedgerFields(fields []string, source receiptSource) (kind, day, team, role, generation string, sequence uint64, ok bool) {
	if len(fields) == 0 || fields[0] == "" || fields[0] == "Kind" || fields[0] == "Version" {
		return "", "", "", "", "", 0, false
	}
	if source.expectedServerID == 0 {
		if fields[0] == receiptLedgerVersion || len(fields) < 8 {
			return "", "", "", "", "", 0, false
		}
		return fields[0], fields[1], fields[2], fields[3], "", 0, true
	}
	if len(fields) != 13 || fields[0] != receiptLedgerVersion {
		return "", "", "", "", "", 0, false
	}
	serverID, err := strconv.Atoi(strings.TrimSpace(fields[1]))
	if err != nil || serverID != source.expectedServerID {
		return "", "", "", "", "", 0, false
	}
	generation = strings.TrimSpace(fields[2])
	if !validLedgerGeneration(generation) {
		return "", "", "", "", "", 0, false
	}
	sequence, err = strconv.ParseUint(strings.TrimSpace(fields[3]), 10, 64)
	if err != nil || sequence == 0 {
		return "", "", "", "", "", 0, false
	}
	payload := strings.Join(fields[:len(fields)-1], "\t")
	if strings.ToLower(strings.TrimSpace(fields[len(fields)-1])) != ledgerChecksum(payload) {
		return "", "", "", "", "", 0, false
	}
	return fields[4], fields[5], fields[6], fields[7], generation, sequence, true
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

func (q *Queue) RequestCraftGoodsTargetBatch(role string, goods []CraftGoodsTarget,
	now time.Time) (string, error) {
	return q.requestCraftGoodsTargetBatch("", role, goods, now)
}

func (q *Queue) RequestCraftGoodsTargetBatchWithID(requestID, role string,
	goods []CraftGoodsTarget, now time.Time) (string, error) {
	return q.requestCraftGoodsTargetBatch(requestID, role, goods, now)
}

func (q *Queue) requestCraftGoodsTargetBatch(requestID, role string,
	goods []CraftGoodsTarget, now time.Time) (string, error) {
	if len(goods) < 1 || len(goods) > MaxCraftGoodsKinds {
		return "", fmt.Errorf("craft goods target kinds must be in 1..%d", MaxCraftGoodsKinds)
	}
	canonical := append([]CraftGoodsTarget(nil), goods...)
	sort.Slice(canonical, func(i, j int) bool { return canonical[i].GoodsID < canonical[j].GoodsID })
	parts := make([]string, len(canonical))
	total := uint64(0)
	for index, target := range canonical {
		if target.GoodsID == 0 || target.GoodsID > math.MaxInt32 {
			return "", fmt.Errorf("craft goods id must be in 1..%d", math.MaxInt32)
		}
		if target.TargetCount == 0 || target.TargetCount > MaxCraftGoodsTarget {
			return "", fmt.Errorf("craft goods target must be in 1..%d", MaxCraftGoodsTarget)
		}
		if index > 0 && target.GoodsID == canonical[index-1].GoodsID {
			return "", fmt.Errorf("craft goods ids must be distinct")
		}
		total += uint64(target.TargetCount)
		if total > MaxCraftGoodsTargetTotal {
			return "", fmt.Errorf("craft goods target total exceeds %d", MaxCraftGoodsTargetTotal)
		}
		parts[index] = strconv.FormatUint(uint64(target.GoodsID), 10) + ":" +
			strconv.FormatUint(uint64(target.TargetCount), 10)
	}
	payload := strings.Join(parts, ",")
	if len(payload) > MaxCraftGoodsPayloadSize {
		return "", fmt.Errorf("craft goods payload exceeds %d bytes", MaxCraftGoodsPayloadSize)
	}
	return q.requestWithID(requestID, role, OpCraftGoodsTargetBatch, now, payload)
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

// RequestAuraEnsure asks the GameServer to select and persist one learned aura.
// The server validates the skill type and confirms the active aura before it
// writes a terminal receipt.
func (q *Queue) RequestAuraEnsure(role string, skillID int32, now time.Time) (string, error) {
	return q.requestAuraEnsure("", role, skillID, now)
}

func (q *Queue) RequestAuraEnsureWithID(requestID, role string, skillID int32,
	now time.Time) (string, error) {
	return q.requestAuraEnsure(requestID, role, skillID, now)
}

func (q *Queue) requestAuraEnsure(requestID, role string, skillID int32,
	now time.Time) (string, error) {
	if skillID <= 0 {
		return "", fmt.Errorf("aura skill id must be positive")
	}
	return q.requestWithID(requestID, role, OpAuraEnsure, now, skillID)
}

// RequestResetPKValue asks the GameServer to atomically clear one authoritative
// PK value observation. Generation makes retries idempotent across restarts.
func (q *Queue) RequestResetPKValue(role string, expected int32, generation uint64, now time.Time) (string, error) {
	return q.requestResetPKValue("", role, expected, generation, now)
}

func (q *Queue) RequestResetPKValueWithID(requestID, role string, expected int32,
	generation uint64, now time.Time) (string, error) {
	return q.requestResetPKValue(requestID, role, expected, generation, now)
}

func (q *Queue) requestResetPKValue(requestID, role string, expected int32,
	generation uint64, now time.Time) (string, error) {
	if expected <= 8 {
		return "", fmt.Errorf("expected PK value must be greater than 8")
	}
	// Lua numbers preserve integers exactly only through 2^53-1.
	if generation == 0 || generation > 9007199254740991 {
		return "", fmt.Errorf("PK reset generation is invalid")
	}
	return q.requestWithID(requestID, role, OpResetPKValue, now, expected, generation)
}

func (q *Queue) PublishDefenseIncident(incident DefenseIncident, now time.Time) (string, error) {
	return q.publishDefenseIncident("", incident, now)
}

func (q *Queue) PublishDefenseIncidentWithID(requestID string, incident DefenseIncident,
	now time.Time) (string, error) {
	return q.publishDefenseIncident(requestID, incident, now)
}

func (q *Queue) publishDefenseIncident(requestID string, incident DefenseIncident,
	now time.Time) (string, error) {
	if now.IsZero() {
		return "", fmt.Errorf("issued time is required")
	}
	incident.SourceRole = strings.TrimSpace(incident.SourceRole)
	if err := validateRole(incident.SourceRole); err != nil {
		return "", err
	}
	if incident.MapTemplateID <= 0 || incident.AttackerNPCID == 0 ||
		incident.AttackerPlayerID == 0 || incident.TargetNPCID == 0 || incident.TongID == 0 {
		return "", fmt.Errorf("defense incident identity is incomplete")
	}
	deadline := time.Unix(0, incident.DeadlineUnixNano)
	if incident.DeadlineUnixNano == 0 {
		deadline = now.Add(DefenseIncidentTTL)
	}
	if !deadline.After(now) || deadline.After(now.Add(DefenseIncidentMaxTTL)) {
		return "", fmt.Errorf("defense incident deadline is invalid")
	}
	if requestID != "" && !validRequestID(requestID) {
		return "", fmt.Errorf("request id is invalid")
	}

	releaseProcessLock, err := acquireDefenseIncidentProcessLock(q.directory)
	if err != nil {
		return "", fmt.Errorf("lock defense incident publisher: %w", err)
	}
	defer func() { _ = releaseProcessLock() }()

	q.mu.Lock()
	defer q.mu.Unlock()
	q.refreshDefenseIncidentLocked(now, true)
	if requestID != "" && q.defense.RequestID == requestID {
		return requestID, nil
	}
	if q.defense.Active(now) && sameDefenseIncidentBurst(q.defense, incident) &&
		absInt64(q.defense.IssuedAtUnixNano-now.UnixNano()) <= DefenseIncidentDedupe.Nanoseconds() {
		return q.defense.RequestID, nil
	}
	q.sequence++
	if requestID == "" {
		requestID = fmt.Sprintf("defense-%s-%d", q.bootID, q.sequence)
	}
	generation := uint64(now.Unix())*1000 + q.sequence%1000
	if generation <= q.defense.Generation {
		generation = q.defense.Generation + 1
	}
	incident.RequestID = requestID
	incident.Generation = generation
	incident.IssuedAtUnixNano = now.UnixNano()
	incident.DeadlineUnixNano = deadline.UnixNano()
	payload, err := json.Marshal(incident)
	if err != nil {
		return "", fmt.Errorf("encode defense incident: %w", err)
	}
	path := filepath.Join(q.directory, DefenseFileName)
	if err := writeFileAtomic(path, string(payload)+"\n"); err != nil {
		return "", fmt.Errorf("publish defense incident: %w", err)
	}
	q.defense = incident
	q.defenseLoaded = true
	q.defenseChecked = now
	if info, statErr := os.Stat(path); statErr == nil {
		q.defenseSize = info.Size()
		q.defenseMod = info.ModTime()
	}
	return requestID, nil
}

func (q *Queue) ActiveDefenseIncident(now time.Time) (DefenseIncident, bool) {
	if q == nil || now.IsZero() {
		return DefenseIncident{}, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.refreshDefenseIncidentLocked(now, false)
	if !q.defense.Active(now) {
		return DefenseIncident{}, false
	}
	return q.defense, true
}

func (q *Queue) refreshDefenseIncidentLocked(now time.Time, force bool) {
	if !force && !q.defenseChecked.IsZero() {
		elapsed := now.Sub(q.defenseChecked)
		if elapsed >= 0 && elapsed < defenseIncidentCheck {
			return
		}
	}
	q.defenseChecked = now
	path := filepath.Join(q.directory, DefenseFileName)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			q.defense = DefenseIncident{}
			q.defenseLoaded = true
			q.defenseSize = 0
			q.defenseMod = time.Time{}
		}
		return
	}
	if !force && q.defenseLoaded && info.Size() == q.defenseSize && info.ModTime().Equal(q.defenseMod) {
		return
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var incident DefenseIncident
	if json.Unmarshal(payload, &incident) != nil {
		return
	}
	q.defense = incident
	q.defenseLoaded = true
	q.defenseSize = info.Size()
	q.defenseMod = info.ModTime()
}

func sameDefenseIncidentBurst(left, right DefenseIncident) bool {
	return left.MapTemplateID == right.MapTemplateID &&
		left.AttackerPlayerID == right.AttackerPlayerID && left.TongID == right.TongID
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

// RequestForgeStationProbe asks the GameServer to confirm that the role is
// currently inside the forge master's service radius. It does not mutate any
// item and exists only as a server-authoritative precondition for forge work.
func (q *Queue) RequestForgeStationProbe(role string, now time.Time) (string, error) {
	return q.RequestForgeStationProbeWithID("", role, now)
}

func (q *Queue) RequestForgeStationProbeWithID(requestID, role string,
	now time.Time) (string, error) {
	return q.requestWithID(requestID, role, OpForgeStationProbe, now)
}

// RequestCrystalExchange exchanges adjacent levels and keeps the input binding
// state on every produced crystal.
func (q *Queue) RequestCrystalExchange(role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error) {
	return q.requestCrystalExchange("", role, fromLevel, toLevel, bind, batches, 0, now)
}

func (q *Queue) RequestCrystalExchangeWithID(requestID, role string, fromLevel, toLevel, bind, batches int, now time.Time) (string, error) {
	return q.requestCrystalExchange(requestID, role, fromLevel, toLevel, bind, batches, 0, now)
}

// RequestCrystalExchangeFrom targets one exact input stack when deterministic
// source consumption is required.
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
// crystal units and regenerate the equipped item at the next level. Repeated
// runtime IDs represent multiple units consumed from the same stack.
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
	parts := make([]string, len(crystalIDs))
	for index, id := range crystalIDs {
		if id == 0 {
			return "", fmt.Errorf("enhancement crystal ids must be positive")
		}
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
	arguments := make([]string, requestArgumentColumns)
	for index := range arguments {
		arguments[index] = "0"
		if index < len(args) {
			arguments[index] = fmt.Sprint(args[index])
		}
		if strings.ContainsAny(arguments[index], "\t\r\n") {
			return "", fmt.Errorf("invalid admin operation argument")
		}
	}
	signature := pendingRequestSignature(role, operation, arguments)
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.refreshReceiptsLocked(); err != nil {
		return "", fmt.Errorf("refresh admin operation receipts: %w", err)
	}
	if requestID != "" {
		if receipt, completed := q.receipts[requestID]; completed {
			if !strings.EqualFold(strings.TrimSpace(receipt.RoleName), role) ||
				receipt.Operation != operation {
				return "", fmt.Errorf("request id already belongs to another operation")
			}
			return requestID, nil
		}
	}
	if err := q.refreshPendingRequestIndexLocked(now); err != nil {
		return "", fmt.Errorf("refresh pending request index: %w", err)
	}
	if requestID != "" {
		if existingSignature, exists := q.pendingRequests[requestID]; exists {
			if existingSignature != signature {
				return "", fmt.Errorf("request id is already pending with a different payload")
			}
			return requestID, nil
		}
	}
	// A restarted shard generates a new local idempotency key. Return the
	// durable canonical row for the same mutation instead of appending an alias.
	if existingID := q.pendingSignatures[signature]; existingID != "" {
		return existingID, nil
	}
	if requestID == "" {
		q.sequence++
		requestID = fmt.Sprintf("%s-%d-%s-%d", q.bootID, now.Unix(), sanitize(role), q.sequence)
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "v2\t%s\t%s\t%s\t%s", requestID, role, operation, q.bootID)
	for _, value := range arguments {
		builder.WriteByte('\t')
		builder.WriteString(value)
	}
	fmt.Fprintf(&builder, "\t%d\n", now.Unix())
	if err := q.appendLocked(builder.String()); err != nil {
		return "", err
	}
	q.indexPendingRequestLocked(requestID, signature)
	return requestID, nil
}

var allowedOperations = map[Operation]struct{}{
	OpLifeSkillLevel: {}, OpPartyDailyResource: {}, OpCraftGoodsCash: {}, OpCraftGoodsTargetBatch: {},
	OpRecycleCraftItems: {},
	OpRepairKimTe:       {}, OpForgeStationProbe: {}, OpCrystalExchange: {}, OpEnhanceEquipmentDirect: {},
	OpEnhanceTransferDirect: {}, OpResetSkillPoint: {}, OpSkillBookPurchase: {},
	OpSkillBookTrain: {}, OpAuraEnsure: {}, OpResetPKValue: {}, OpDuLongReputeConvert: {},
	OpRallyTeleport: {}, OpRallyRevive: {}, OpMantleLadderRefresh: {},
}

// RequestMantleLadderRefresh nhờ GameServer mở một lượt phi phong cho cả hạm đội.
//
// runID và epoch do phía Go quyết định để biên nhận đối chiếu được, y như đường
// admin: admincard.lua dựng "mantle-run-<time>-<gs>-<role>-<seq>" rồi truyền
// thẳng cho PlayerHonor:BeginBotMantleRefresh.
func (q *Queue) RequestMantleLadderRefresh(role, runID string, epoch uint64,
	now time.Time) (string, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" || !validRequestID(runID) {
		return "", fmt.Errorf("mantle run id is invalid")
	}
	if epoch == 0 {
		return "", fmt.Errorf("mantle ladder epoch must be positive")
	}
	// runID làm luôn request id: hai shard cùng xin một lượt thì ghi ra CÙNG một
	// dòng thay vì hai, và biên nhận đối chiếu được với lượt tương ứng.
	return q.requestWithID(runID, role, OpMantleLadderRefresh, now, runID, epoch)
}

// RequestRallyTeleport xin GameServer dời nhân vật sang (mapID, x, y).
//
// Toạ độ là MPS thế giới, đúng hệ mà mapdata dùng; Lua chia lại cho 32 để ra ô
// lưới mà NewWorld cần. Truyền MPS ở đây để mọi tính toán khoảng cách phía Go
// dùng chung một đơn vị, không phải đổi qua đổi lại giữa hai hệ.
func (q *Queue) RequestRallyTeleport(role string, mapID, x, y int32, now time.Time) (string, error) {
	return q.RequestRallyTeleportWithID("", role, mapID, x, y, now)
}

func (q *Queue) RequestRallyTeleportWithID(requestID, role string,
	mapID, x, y int32, now time.Time) (string, error) {
	if mapID <= 0 {
		return "", fmt.Errorf("rally map id must be positive")
	}
	if x <= 0 || y <= 0 {
		return "", fmt.Errorf("rally coordinates must be positive")
	}
	return q.requestWithID(requestID, role, OpRallyTeleport, now, mapID, x, y)
}

// RequestRallyRevive xin GameServer hồi sinh nhân vật TẠI CHỖ trên chiến trường.
//
// Không có toạ độ: điểm hồi sinh chính là nơi nhân vật ngã xuống, và phần chạy
// bộ ra lại vòng giao tranh do Mover lo. mapID chỉ để phía Lua từ chối yêu cầu
// nếu nhân vật đã rời chiến trường trong lúc gói còn nằm trong hàng đợi.
func (q *Queue) RequestRallyRevive(role string, mapID int32, now time.Time) (string, error) {
	if mapID <= 0 {
		return "", fmt.Errorf("rally map id must be positive")
	}
	return q.requestWithID("", role, OpRallyRevive, now, mapID)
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
	sources, err := q.receiptSourcesLocked()
	if err != nil {
		return err
	}
	if q.receiptFiles == nil {
		q.receiptFiles = make(map[string]*receiptFileState)
	}
	active := make(map[string]struct{}, len(sources))
	rebuild := false
	for _, source := range sources {
		active[source.name] = struct{}{}
		state := q.receiptFiles[source.name]
		if state != nil && (source.info.Size() < state.offset ||
			(source.info.Size() == state.offset && !state.mod.IsZero() &&
				!source.info.ModTime().Equal(state.mod))) {
			rebuild = true
			break
		}
	}
	if !rebuild {
		for name := range q.receiptFiles {
			if _, exists := active[name]; !exists {
				rebuild = true
				break
			}
		}
	}
	if rebuild {
		q.receipts = make(map[string]Receipt)
		q.receiptOrder = nil
		q.receiptFiles = make(map[string]*receiptFileState)
	}
	for _, source := range sources {
		if err := q.refreshReceiptSourceLocked(source); err != nil {
			return err
		}
	}
	return nil
}

func (q *Queue) receiptSourcesLocked() ([]receiptSource, error) {
	entries, err := os.ReadDir(q.directory)
	if err != nil {
		return nil, err
	}
	sources := make([]receiptSource, 0, 10)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		expectedServerID := 0
		if name != DoneFileName {
			if !strings.HasPrefix(name, receiptShardPrefix) ||
				!strings.HasSuffix(name, receiptShardSuffix) {
				continue
			}
			value := strings.TrimSuffix(strings.TrimPrefix(name, receiptShardPrefix), receiptShardSuffix)
			parsed, parseErr := strconv.Atoi(value)
			if parseErr != nil || parsed <= 0 {
				continue
			}
			expectedServerID = parsed
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		sources = append(sources, receiptSource{
			path: filepath.Join(q.directory, name), name: name,
			expectedServerID: expectedServerID, info: info,
		})
	}
	sort.Slice(sources, func(i, j int) bool {
		leftLegacy := sources[i].name == DoneFileName
		rightLegacy := sources[j].name == DoneFileName
		if leftLegacy != rightLegacy {
			return leftLegacy
		}
		return sources[i].name < sources[j].name
	})
	return sources, nil
}

func (q *Queue) refreshReceiptSourceLocked(source receiptSource) error {
	state := q.receiptFiles[source.name]
	if state == nil {
		state = &receiptFileState{sequences: make(map[string]uint64)}
		q.receiptFiles[source.name] = state
	}
	if source.info.Size() == state.offset && source.info.ModTime().Equal(state.mod) {
		return nil
	}
	// Tệp NHỎ đi nghĩa là GS vừa dọn bớt shard của chính nó. Bộ đọc này là
	// tail-follow: cứ giữ offset cũ thì lần seek sau vượt quá EOF, ReadAll trả về
	// rỗng, và Go NGỪNG THẤY biên nhận mới của shard đó vĩnh viễn — bot sẽ chờ
	// receipt cho tới hết hạn rồi gửi lại, đúng vòng tự khuếch đại cần tránh.
	//
	// Đọc lại từ đầu. state.sequences giữ nguyên: cổng sequence của bản ghi v2
	// chặn việc xử lý lại dòng cũ, còn storeReceiptLocked vốn đã idempotent.
	if source.info.Size() < state.offset {
		state.offset = 0
		state.tail = ""
		state.discardUntilBreak = false
	}
	file, err := os.Open(source.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(state.offset, io.SeekStart); err != nil {
		return err
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	state.offset += int64(len(raw))
	data := state.tail + string(raw)
	if state.discardUntilBreak {
		newline := strings.IndexByte(data, '\n')
		if newline < 0 {
			state.mod = source.info.ModTime()
			return nil
		}
		data = data[newline+1:]
		state.discardUntilBreak = false
	}
	lastNewline := strings.LastIndexByte(data, '\n')
	if lastNewline < 0 {
		if len(data) > maxReceiptLineBytes {
			state.tail = ""
			state.discardUntilBreak = true
		} else {
			state.tail = data
		}
		state.mod = source.info.ModTime()
		return nil
	}
	complete := data[:lastNewline]
	state.tail = data[lastNewline+1:]
	if len(state.tail) > maxReceiptLineBytes {
		state.tail = ""
		state.discardUntilBreak = true
	}
	startOffset := state.offset - int64(len(raw)) - int64(len(data)-len(raw))
	if startOffset < 0 {
		startOffset = 0
	}
	lineOffset := uint64(startOffset)
	for _, line := range strings.Split(complete, "\n") {
		if len(line) > maxReceiptLineBytes {
			lineOffset += uint64(len(line) + 1)
			continue
		}
		receipt, ok := parseReceiptLineFromSource(line, source)
		if !ok {
			lineOffset += uint64(len(line) + 1)
			continue
		}
		if receipt.ledgerVersion >= 2 {
			lastSequence := state.sequences[receipt.generation]
			if receipt.sequence <= lastSequence {
				lineOffset += uint64(len(line) + 1)
				continue
			}
			state.sequences[receipt.generation] = receipt.sequence
		}
		receipt.fileOrder = lineOffset
		q.storeReceiptLocked(receipt)
		lineOffset += uint64(len(line) + 1)
	}
	state.mod = source.info.ModTime()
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

func pendingRequestSignature(role string, operation Operation, arguments []string) string {
	parts := make([]string, 0, 2+len(arguments))
	parts = append(parts, strings.ToLower(strings.TrimSpace(role)), string(operation))
	parts = append(parts, arguments...)
	return strings.Join(parts, "\x1f")
}

func (q *Queue) pendingRequestFromFields(fields []string) (requestID, signature string, ok bool) {
	if q == nil || len(fields) != requestColumnCount || fields[0] != "v2" ||
		!validRequestID(fields[1]) {
		return "", "", false
	}
	operation := Operation(fields[3])
	if _, allowed := allowedOperations[operation]; !allowed {
		return "", "", false
	}
	return fields[1], pendingRequestSignature(fields[2], operation,
		append([]string(nil), fields[5:5+requestArgumentColumns]...)), true
}

func (q *Queue) indexPendingRequestLocked(requestID, signature string) {
	if requestID == "" || signature == "" {
		return
	}
	if q.pendingRequests == nil {
		q.pendingRequests = make(map[string]string)
	}
	if q.pendingSignatures == nil {
		q.pendingSignatures = make(map[string]string)
	}
	q.pendingRequests[requestID] = signature
	q.pendingSignatures[signature] = requestID
	q.pendingIndexedAt = time.Now()
}

func (q *Queue) removePendingRequestLocked(requestID string) {
	signature, exists := q.pendingRequests[requestID]
	if !exists {
		return
	}
	delete(q.pendingRequests, requestID)
	if q.pendingSignatures[signature] == requestID {
		delete(q.pendingSignatures, signature)
		for candidateID, candidateSignature := range q.pendingRequests {
			if candidateSignature == signature {
				q.pendingSignatures[signature] = candidateID
				break
			}
		}
	}
}

func (q *Queue) refreshPendingRequestIndexLocked(now time.Time) error {
	if q.pendingRequests == nil || q.pendingSignatures == nil || q.pendingIndexedAt.IsZero() {
		return q.reloadPendingRequestIndexLocked(now)
	}
	for requestID := range q.pendingRequests {
		if _, completed := q.receipts[requestID]; completed {
			q.removePendingRequestLocked(requestID)
		}
	}
	return nil
}

func (q *Queue) reloadPendingRequestIndexLocked(now time.Time) error {
	raw, err := os.ReadFile(filepath.Join(q.directory, RequestFileName))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	requests := make(map[string]string)
	signatures := make(map[string]string)
	pending := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(normalizeRequestLine(line), "\t")
		if len(fields) < 2 {
			continue
		}
		if _, completed := q.receipts[fields[1]]; completed {
			continue
		}
		pending++
		if validRequestID(fields[1]) {
			requests[fields[1]] = ""
		}
		requestID, signature, indexed := q.pendingRequestFromFields(fields)
		if !indexed {
			continue
		}
		requests[requestID] = signature
		if _, exists := signatures[signature]; !exists {
			signatures[signature] = requestID
		}
	}
	q.pendingRequests = requests
	q.pendingSignatures = signatures
	q.pending = pending
	q.pendingKnown = true
	q.pendingIndexedAt = now
	return nil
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
	existing, exists := q.receipts[receipt.RequestID]
	if exists && !receiptSupersedes(receipt, existing) {
		return
	}
	if !exists {
		q.receiptOrder = append(q.receiptOrder, receipt.RequestID)
	}
	q.receipts[receipt.RequestID] = receipt
	q.removePendingRequestLocked(receipt.RequestID)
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
	return parseReceiptLineFromSource(line, receiptSource{name: DoneFileName})
}

func parseReceiptLineFromSource(line string, source receiptSource) (Receipt, bool) {
	fields := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
	if len(fields) == 0 || fields[0] == "" || fields[0] == "RequestId" || fields[0] == "Version" {
		return Receipt{}, false
	}
	if fields[0] == receiptLedgerVersion {
		return parseReceiptV2(fields, source)
	}
	if len(fields) < 6 {
		return Receipt{}, false
	}
	if len(line) > maxReceiptLineBytes || !validRequestID(fields[0]) ||
		validateRole(fields[1]) != nil || strings.TrimSpace(fields[2]) == "" ||
		strings.TrimSpace(fields[3]) == "" {
		return Receipt{}, false
	}
	unixTime, err := strconv.ParseInt(strings.TrimSpace(fields[len(fields)-1]), 10, 64)
	if err != nil {
		return Receipt{}, false
	}
	return Receipt{
		RequestID: fields[0], RoleName: fields[1], Operation: Operation(fields[2]),
		Status: fields[3], Detail: strings.Join(fields[4:len(fields)-1], "\t"), UnixTime: unixTime,
		ledgerVersion: 1, source: source.name,
	}, true
}

func parseReceiptV2(fields []string, source receiptSource) (Receipt, bool) {
	if len(fields) != 11 || source.expectedServerID <= 0 ||
		validateRole(fields[5]) != nil || strings.TrimSpace(fields[6]) == "" ||
		strings.TrimSpace(fields[7]) == "" {
		return Receipt{}, false
	}
	serverID, err := strconv.Atoi(strings.TrimSpace(fields[1]))
	if err != nil || serverID != source.expectedServerID {
		return Receipt{}, false
	}
	generation := strings.TrimSpace(fields[2])
	if !validLedgerGeneration(generation) {
		return Receipt{}, false
	}
	sequence, err := strconv.ParseUint(strings.TrimSpace(fields[3]), 10, 64)
	if err != nil || sequence == 0 {
		return Receipt{}, false
	}
	payload := strings.Join(fields[:len(fields)-1], "\t")
	checksum := strings.ToLower(strings.TrimSpace(fields[len(fields)-1]))
	if checksum != ledgerChecksum(payload) {
		return Receipt{}, false
	}
	unixTime, err := strconv.ParseInt(strings.TrimSpace(fields[len(fields)-2]), 10, 64)
	if err != nil || !validRequestID(fields[4]) {
		return Receipt{}, false
	}
	return Receipt{
		RequestID: fields[4], RoleName: fields[5], Operation: Operation(fields[6]),
		Status: fields[7], Detail: strings.Join(fields[8:len(fields)-2], "\t"), UnixTime: unixTime,
		ledgerVersion: 2, serverID: serverID, generation: generation,
		sequence: sequence, source: source.name,
	}, true
}

func receiptSupersedes(candidate, current Receipt) bool {
	if candidate.UnixTime != current.UnixTime {
		return candidate.UnixTime > current.UnixTime
	}
	if candidate.source == current.source && candidate.generation == current.generation {
		return candidate.sequence > current.sequence
	}
	if candidate.source == current.source {
		return candidate.fileOrder > current.fileOrder
	}
	if candidate.ledgerVersion != current.ledgerVersion {
		return candidate.ledgerVersion > current.ledgerVersion
	}
	return candidate.source > current.source
}

func validLedgerGeneration(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '-' || character == '_' {
			continue
		}
		return false
	}
	return true
}

func ledgerChecksum(value string) string {
	a := uint32(1)
	b := uint32(0)
	for index := 0; index < len(value); index++ {
		a = (a + uint32(value[index])) % 65521
		b = (b + a) % 65521
	}
	return fmt.Sprintf("%08x", b<<16|a)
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

// OperationPending distinguishes a slow GameServer receipt from a request that
// no longer exists in bot_ops.tsv. Callers can keep the original correlation
// while pending and retry only after the durable row is genuinely gone.
func (q *Queue) OperationPending(requestID string) (pending, known bool) {
	if q == nil || strings.TrimSpace(requestID) == "" {
		return false, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.refreshReceiptsLocked(); err != nil {
		return false, false
	}
	if _, completed := q.receipts[requestID]; completed {
		return false, true
	}
	if err := q.refreshPendingRequestIndexLocked(time.Now()); err != nil {
		return false, false
	}
	_, pending = q.pendingRequests[requestID]
	return pending, true
}

func (q *Queue) Cleanup() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := writeFileAtomic(filepath.Join(q.directory, RequestFileName), ""); err != nil {
		return err
	}
	q.pending = 0
	q.pendingKnown = true
	q.pendingRequests = make(map[string]string)
	q.pendingSignatures = make(map[string]string)
	q.pendingIndexedAt = time.Now()
	return nil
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
	// Dọn theo THỜI GIAN, không chỉ theo số lần nạp.
	//
	// Vì sao: chi phí mỗi nhịp poll của bot_operations.lua bị chi phối bởi
	// KLib.LoadTabFile đọc LẠI CẢ TỆP, nhân với 9 tiến trình GS, ngay trong ngân
	// sách 55,6 ms của một frame. Tệp càng to thì GS càng chậm. Mốc cũ
	// `sequence%128` nghĩa là một fleet nạp chậm có thể để hàng trăm dòng đã xong
	// nằm lại trong tệp hàng phút — 9 GS phải phân tích lại đúng những dòng đó
	// mỗi 3 giây mà không thu được gì.
	now := time.Now()
	dueByTime := q.pending > 0 && !q.lastCompactAt.IsZero() &&
		now.Sub(q.lastCompactAt) >= compactInterval
	if q.compactPending || q.sequence%128 == 0 || dueByTime {
		if err := q.compactLocked(); err != nil {
			q.compactPending = true
			return fmt.Errorf("compact request queue: %w", err)
		}
		q.compactPending = false
	}
	if err := q.admitLocked(time.Now()); err != nil {
		return err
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
	q.pending++
	return nil
}

// ErrQueueSaturated báo cầu nối đang tồn quá nhiều lệnh chưa xử lý.
//
// Đây là TỪ CHỐI CÓ CHỦ Ý, không phải lỗi I/O: nơi gọi nên coi như "chưa gửi
// được, thử lại sau", đúng như mọi lỗi enqueue khác.
var ErrQueueSaturated = errors.New("admin bridge saturated; request not enqueued")

// MaxPendingRequests là trần số lệnh chưa có biên nhận được phép nằm trong
// bot_ops.tsv.
//
// Vì sao phải có trần: script bot_operations.lua rút tối đa nMaxPerPoll lệnh
// mỗi nPollSeconds=3 (72 lệnh / 3 giây kể từ đợt 2 ngày 18/08/2026; trước đó là
// 48, 32, rồi 8), nhưng MỖI lần poll nó gọi KLib.LoadTabFile đọc lại TOÀN BỘ
// tệp, và chi phí đó nhân với 9 tiến trình GameServer. Đo 13/08/2026: hàng đợi
// phình tới 1.798 dòng / 234 KB trong khi chỉ 301 lệnh hoàn tất — mỗi GS phân
// tích lại ~19.778 ô chuỗi Lua mỗi 3 giây, ngay bên trong ngân sách 55,6 ms của
// một frame. Đó là vòng phản hồi dương: nạp nhanh hơn rút → tệp to ra → GS chậm
// đi → lệnh lâu xong hơn → tệp to thêm.
//
// Chặn ở đầu nạp là chỗ rẻ nhất để cắt vòng đó. Trần này giữ tệp ở mức vài chục
// KB, tức là hàng đợi vẫn sâu hơn nhiều lần thông lượng một phút của cầu nối.
//
// 18/08/2026: nâng 400 -> 600 CÙNG với nMaxPerPoll 48 -> 72. Trần và sức rút
// phải đi cùng tỉ lệ: giữ 400 trong khi phía bot đặt lệnh nhanh hơn 1,5 lần chỉ
// đổi "hàng đợi dài" thành "bot bị từ chối", còn nâng trần mà không rút nhanh
// hơn thì đúng là cái vòng phản hồi dương ở trên. Ở 72 lệnh/3 giây, 600 dòng là
// khoảng 25 giây tồn đọng — vẫn nằm gọn trong hạn 300 giây của nMaxAgeSeconds.
//
// 19/08/2026: hạ 900 -> 600 cùng đợt giảm 1,5 lần của cả bốn con số cường hoá
// (ItemActionsPerSecond 225 -> 150, ItemBudgetPerSecond 90 -> 60,
// forgeEnhancementSliceLimit 81 -> 54, nMaxPerPoll 108 -> 72). Trần hàng đợi
// phải đi cùng tỉ lệ với SỨC RÚT: giữ 900 trong khi script chỉ còn rút 72
// lệnh / 3 giây là kéo tồn đọng từ ~25 giây lên ~37 giây, tức tự tạo lại đúng
// vòng phản hồi dương mà trần này sinh ra để cắt.
const MaxPendingRequests = 600

// saturatedRecountInterval giãn cách hai lần đếm lại khi hàng đợi đã đầy.
//
// q.pending chỉ giảm khi compact, nên lúc bão hoà nó là cận TRÊN: có thể nhiều
// lệnh đã xong rồi. Phải đếm lại trước khi từ chối, nhưng đếm lại là đọc + ghi
// lại cả tệp, nên không được làm mỗi lần gọi — đúng lúc bão hoà là lúc bị gọi
// nhiều nhất.
const saturatedRecountInterval = 2 * time.Second

// admitLocked chặn nạp thêm khi hàng đợi đã quá sâu.
func (q *Queue) admitLocked(now time.Time) error {
	if q.pending < MaxPendingRequests && q.pendingKnown {
		return nil
	}
	if q.pendingKnown && !q.lastRecountAt.IsZero() && now.Sub(q.lastRecountAt) < saturatedRecountInterval {
		return fmt.Errorf("%w: %d pending (cap %d)", ErrQueueSaturated, q.pending, MaxPendingRequests)
	}
	q.lastRecountAt = now
	if err := q.compactLocked(); err != nil {
		// Không đếm được thì cho qua: chặn nhầm làm đứng cả fleet, còn nạp thừa
		// chỉ làm chậm.
		return nil
	}
	if q.pending < MaxPendingRequests {
		return nil
	}
	return fmt.Errorf("%w: %d pending (cap %d)", ErrQueueSaturated, q.pending, MaxPendingRequests)
}

// compactInterval giãn cách hai lần viết lại tệp yêu cầu. Đủ ngắn để tệp không
// phình giữa hai chu kỳ poll 3 giây của GS, đủ dài để không ghi đĩa liên tục.
const compactInterval = 2 * time.Second

// offlineRequestGrace là thời gian chờ trước khi bỏ dòng của một vai không còn
// online.
//
// Phải dài hơn một nhịp đánh dấu online: một yêu cầu vừa nạp cho nhân vật vừa
// vào game có thể chưa kịp xuất hiện trong q.online. Bỏ sớm thì lệnh hợp lệ bị
// xoá và bot chờ receipt tới hết hạn.
const offlineRequestGrace = 90 * time.Second

func (q *Queue) compactLocked() error {
	if err := q.refreshReceiptsLockedForce(true); err != nil {
		return err
	}
	requestRaw, err := os.ReadFile(filepath.Join(q.directory, RequestFileName))
	if err != nil {
		if os.IsNotExist(err) {
			q.pending = 0
			q.pendingKnown = true
			q.lastCompactAt = time.Now()
			q.pendingRequests = make(map[string]string)
			q.pendingSignatures = make(map[string]string)
			q.pendingIndexedAt = q.lastCompactAt
			return nil
		}
		return err
	}
	now := time.Now()
	var builder strings.Builder
	pending := 0
	dropped := 0
	requests := make(map[string]string)
	signatures := make(map[string]string)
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
		if q.abandonedRequestLocked(fields, now) {
			dropped++
			continue
		}
		requestID, signature, indexed := q.pendingRequestFromFields(fields)
		if indexed {
			if canonicalID := signatures[signature]; canonicalID != "" && canonicalID != requestID {
				// Keep one durable mutation row per semantic payload. A restarted
				// shard receives canonicalID when it resubmits and follows that receipt.
				dropped++
				continue
			}
			signatures[signature] = requestID
		}
		builder.WriteString(line)
		builder.WriteByte('\n')
		pending++
		if validRequestID(fields[1]) {
			requests[fields[1]] = ""
		}
		if indexed {
			requests[requestID] = signature
		}
	}
	if err := writeFileAtomic(filepath.Join(q.directory, RequestFileName), builder.String()); err != nil {
		return err
	}
	q.pending = pending
	q.pendingKnown = true
	q.lastCompactAt = now
	q.pendingRequests = requests
	q.pendingSignatures = signatures
	q.pendingIndexedAt = now
	return nil
}

// abandonedRequestLocked cho biết một dòng yêu cầu đã mất chủ.
//
// Phiên đã kết thúc thì lệnh của nó vô nghĩa: nhân vật không còn trong game nên
// bot_operations.lua sẽ bỏ qua dòng đó ở mọi lần poll (nó tra tbLocalPlayers),
// nhưng KLib.LoadTabFile vẫn phải phân tích lại dòng đó mỗi 3 giây trên cả 9 GS
// cho tới khi hết hạn nMaxAgeSeconds = 300. Bỏ sớm ngay khi phiên đóng giữ tệp ở
// mức chỉ còn việc đang chạy.
//
// Chỉ bỏ khi CẢ HAI đúng: vai không còn online, và dòng đã cũ hơn
// offlineRequestGrace. Lệnh của phiên đang chạy và lệnh vừa nạp đều được giữ.
func (q *Queue) abandonedRequestLocked(fields []string, now time.Time) bool {
	if len(fields) < 3 {
		return false
	}
	role := strings.TrimSpace(fields[2])
	if role == "" {
		return false
	}
	if _, online := q.online[role]; online {
		return false
	}
	issuedAt, err := strconv.ParseInt(strings.TrimSpace(fields[len(fields)-1]), 10, 64)
	if err != nil || issuedAt <= 0 {
		return false
	}
	return now.Sub(time.Unix(issuedAt, 0)) > offlineRequestGrace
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

package botbehavior

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsenhance"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gsskill"
	"kiemthe/bot-platform/bot-runtime/gsworld"
)

// SnapshotMeta describes the freshness of one independently observed group.
type SnapshotMeta struct {
	Known      bool
	Revision   uint64
	UpdatedAt  time.Time
	Generation uint64
}

// ServerSnapshot is the read-only, server-derived input shared by task planners.
type ServerSnapshot struct {
	CapturedAt    time.Time
	Generation    uint64
	WorldRevision uint64
	Character     CharacterSnapshot
	Equipment     EquipmentSnapshot
	Inventory     InventorySnapshot
	Resources     ResourcesSnapshot
	Crafting      CraftingSnapshot
	Organization  OrganizationSnapshot
	Event         EventSnapshot
	Combat        gscombat.Snapshot
	Skills        gsskill.Snapshot
}

type CharacterLifeState string

const (
	CharacterLifeUnknown  CharacterLifeState = "UNKNOWN"
	CharacterLifeAlive    CharacterLifeState = "ALIVE"
	CharacterLifeDead     CharacterLifeState = "DEAD"
	CharacterLifeReviving CharacterLifeState = "REVIVING"
)

type CharacterSnapshot struct {
	Meta SnapshotMeta

	LoginCompleted   bool
	RoleName         string
	RoleID           uint32
	RoleIDKnown      bool
	PlayerIndex      uint32
	PlayerIndexKnown bool
	NpcID            uint32

	Level         uint8
	LevelKnown    bool
	Faction       uint8
	Route         uint8
	Sex           uint8
	Camp          uint8
	IdentityKnown bool

	MapID         int32
	SubWorldID    int32
	RegionID      int32
	MapName       string
	Position      gsworld.Position
	PositionKnown bool
	SafeZone      bool
	SafeZoneKnown bool

	LifeState           CharacterLifeState
	LifeStateKnown      bool
	CurrentLife         uint32
	LifeKnown           bool
	Doing               uint8
	DoingKnown          bool
	Moving              bool
	MovingKnown         bool
	Mounted             bool
	MountedKnown        bool
	CombatGeneration    uint64
	LifecycleGeneration uint64
}

type EquipmentItemSnapshot struct {
	Item             gsitem.Item
	Slot             uint8
	SlotName         string
	RequiredLevel    uint8
	RequirementKnown bool
	Damaged          bool
	Broken           bool
}

type EquipmentUpgradeSnapshot struct {
	Slot                   uint8
	CurrentItemID          uint32
	CandidateItemID        uint32
	CandidateRequiredLevel uint8
	TransferRequired       bool
	TransferAvailable      bool
}

type EquipmentSnapshot struct {
	Meta SnapshotMeta

	Worn        []EquipmentItemSnapshot
	FieldsKnown bool

	DamagedCount int
	// MinEnhance / MaxEnhance quét MỌI món đang mặc, kể cả những ô KHÔNG BAO GIỜ
	// cường hoá được: ngựa, mặt nạ, sách, trấn, Ngũ Hành Ấn, phi phong, ấn ký.
	// Giữ nguyên ý nghĩa đó vì các nơi khác đang dùng để báo cáo.
	MinEnhance uint8
	MaxEnhance uint8
	// CombatMinEnhance chỉ quét MƯỜI Ô CHIẾN ĐẤU (activityCombatSlots) — đúng
	// tập ô mà mọi cổng hoạt động dùng để đo tiến độ cường hoá.
	//
	// Vì sao phải tách khỏi MinEnhance: một nhân vật đã đập đủ 10 ô lên +12 vẫn
	// có MinEnhance = 0, vì con ngựa và Ngũ Hành Ấn đang đeo luôn ở +0. Cổng
	// tiến độ cá nhân của Du Long so MinEnhance với mốc +12, nên nó KHÔNG BAO GIỜ
	// thoả và nhân vật hoàn thiện nhất lại là nhân vật đứng im lâu nhất.
	//
	// Đo trên log phase12: AdaWong (p24544-s000135) đỗ task Du Long với
	// block_reason="ENHANCE_EQUIPMENT:min_enhance=0" trong khi không có ô chiến
	// đấu nào dưới +8 (underSlots rỗng — hai điều kiện đó mâu thuẫn nhau nếu cùng
	// đo trên một tập ô). Toàn hạm đội có 105 lần phải chờ hết 45 phút ân hạn rồi
	// mới đi Du Long được.
	CombatMinEnhance   uint8
	CombatEnhanceKnown bool
	RequiredLevel      uint8
	Upgrades           []EquipmentUpgradeSnapshot
	CanReplace         bool
	CanTransferEnhance bool
}

type CrystalInventorySnapshot struct {
	Bound   [gsenhance.MaxCrystalLevel + 1]uint64
	Unbound [gsenhance.MaxCrystalLevel + 1]uint64
}

type InventorySnapshot struct {
	Meta SnapshotMeta

	Items             []gsitem.Item
	BagEquipment      []gsitem.Item
	HorseItems        []gsitem.Item
	Reins             []gsitem.Item
	CapacityKnown     bool
	CapacitySlots     int
	OccupiedSlots     int
	EmptySlots        int
	CraftFieldsKnown  bool
	Crystals          CrystalInventorySnapshot
	BoundSoulStones   int
	UnboundSoulStones int
	BoundShells       int
	UnboundShells     int
}

type ResourcesSnapshot struct {
	Meta SnapshotMeta

	GatherPoint         uint32
	GatherPointKnown    bool
	GatherPointMax      uint32
	GatherPointMaxKnown bool
	MakePoint           uint32
	MakePointKnown      bool
	MakePointMax        uint32
	MakePointMaxKnown   bool
	Cash                uint32
	SaveMoney           uint32
	CashKnown           bool

	CanRequestCash             bool
	CanRequestOrganizationCash bool
	CanRequestCraftMaterials   bool

	PeriodKey            string
	DailyGrantAmount     uint32
	DailyGrantDone       bool
	DailyGrantCanRequest bool
	DailyGrantCanReceive bool
	DailyGrantTeamReady  bool
	ProjectedGatherPoint uint64
	ProjectedMakePoint   uint64
}

type LifeSkillSnapshot struct {
	SkillID int
	Level   int
}

type EnhancementMatrixRowSnapshot struct {
	Class         gsenhance.EquipmentClass
	Target        uint8
	Crystals      []gsenhance.CrystalStack
	MaterialValue uint64
	RequiredValue uint64
	Percent       uint32
}

type EnhancementPlanSnapshot struct {
	EquipmentID   uint32
	FromEnhance   uint8
	TargetEnhance uint8
	CrystalIDs    []uint32
	CrystalLevels []uint8
}

type CraftingSnapshot struct {
	Meta SnapshotMeta

	RecipeStateKnown               bool
	LifeSkills                     []LifeSkillSnapshot
	LearnedRecipes                 []uint16
	MissingRecipes                 []uint16
	CatalogRecipeCount             int
	WearableEquipmentLevel         uint8
	CurrentLevelMissingSlots       []uint8
	PreparedFutureEquipment        []gsitem.Item
	WearableBagEquipment           []gsitem.Item
	EnhancementMatrixKnown         bool
	EnhancementMatrix              []EnhancementMatrixRowSnapshot
	CrystalUpgradeAvailable        bool
	CrystalDowngradeAvailable      bool
	SelectedEquipmentRecipe        *CraftRecipe
	SelectedRecipeLearned          bool
	SelectedRecipeReady            bool
	SelectedRecipeBlockReason      string
	SelectedShellRecipe            *CraftRecipe
	SelectedShellRecipeLearned     bool
	SelectedShellRecipeReady       bool
	SelectedShellRecipeBlockReason string
	ReservedGatherPoint            uint32
	ReservedMakePoint              uint32
	RemainingGatherPoint           uint32
	RemainingMakePoint             uint32
	NextEnhancement                *EnhancementPlanSnapshot
	NextCrystalExchange            *CrystalExchangeRequest
}

type TeamMemberSnapshot struct {
	PlayerID      uint32
	Name          string
	Level         uint8
	Online        bool
	MapID         uint32
	Position      gsworld.Position
	PositionKnown bool
}

type TeamSnapshot struct {
	Meta SnapshotMeta

	TeamID       uint32
	InTeam       bool
	LeaderID     uint32
	Members      []TeamMemberSnapshot
	Purpose      TeamPurpose
	PurposeKnown bool
}

type KinMemberSnapshot struct {
	MemberID uint32
	PlayerID uint32
	Name     string
	Level    uint8
	Online   bool
	Office   string
}

type KinSnapshot struct {
	Meta       SnapshotMeta
	RosterMeta SnapshotMeta

	HasKin   bool
	KinID    uint32
	Name     string
	MemberID uint32
	Office   string
	Members  []KinMemberSnapshot
}

type TongKinSnapshot struct {
	KinID       uint32
	Name        string
	Office      string
	MemberCount int
	Members     []KinMemberSnapshot
}

type TongSnapshot struct {
	// Meta trả lời đúng MỘT câu: "đã biết nhân vật này thuộc bang nào chưa".
	// Nguồn của nó là KINSTATE, gói mà server tự đẩy sau mỗi lần đổi tư cách,
	// nên nó KHÔNG được phụ thuộc vào một gói phải tự đi xin.
	//
	// Vì sao đây là chốt sống còn: SnapshotOrganization.Known gộp Meta của Team,
	// Kin và Tong, mà MỌI tác vụ CLAN_*/GUILD_* đều đòi SnapshotOrganization.
	// Nếu Meta ở đây đòi có TONG BASEINFO thì sinh ra một vòng chờ kín — gói
	// BASEINFO chỉ được gửi bởi stepTong, stepTong chỉ chạy khi tác vụ GUILD_*
	// được xếp, mà tác vụ đó lại đang chờ chính Meta này.
	//
	// Đo trên phase14 (18/08/2026 22:11): 5 bang được lập, và đúng 5 bang chủ đó
	// treo ở "snapshot_unknown:ORGANIZATION" tới hết phiên — 0 lời mời tộc, tộc
	// của chính họ tuyển được 0-1 người (org_kins.tsv: Roster=0/1,
	// OnlineMissing=23-29), và cả 5 nằm lại Dương Châu. Tộc ViêmLong là đối
	// chứng: nó KHÔNG lập được bang nên không dính vòng chờ, và tuyển đủ 30
	// người.
	Meta SnapshotMeta
	// BaseMeta là "đã có BASEINFO của bang chưa" (tên bang, tộc chủ). Chỉ những
	// bước cần chi tiết bang mới được nhìn vào nó.
	BaseMeta SnapshotMeta
	// RosterMeta là "đã có danh sách tộc trong bang chưa" (ALL_KIN_INFO).
	RosterMeta SnapshotMeta

	HasTong bool
	TongID  uint32
	Name    string
	Office  string
	Kins    []TongKinSnapshot
}

type FriendSnapshot struct {
	PlayerID    uint32
	PlayerIndex uint32
	Name        string
	Online      bool
}

type FriendListSnapshot struct {
	Meta    SnapshotMeta
	Friends []FriendSnapshot
}

type OrganizationSnapshot struct {
	Meta SnapshotMeta

	Team    TeamSnapshot
	Kin     KinSnapshot
	Tong    TongSnapshot
	Friends FriendListSnapshot
}

type EventWindowSnapshot struct {
	ID          string
	Active      bool
	StartsAt    time.Time
	EndsAt      time.Time
	TeamPurpose TeamPurpose
}

type EventSnapshot struct {
	Meta SnapshotMeta

	ServerTime         time.Time
	ServerTimeKnown    bool
	ServerTimeRevision uint64
	PeriodKey          string
	PeriodKeyKnown     bool
	Active             bool
	Window             EventWindowSnapshot
	WindowKnown        bool
	TeamPurpose        TeamPurpose
	PurposeKnown       bool
	ActivityKnown      bool
	ActivityType       ActivityType
	ActivityGate       ActivityGate
	ActivityBinding    ActivityBinding
}

type snapshotObservation struct {
	known      bool
	generation uint64
	revision   uint64
	updatedAt  time.Time
	value      any
}

type equipmentSnapshotCacheKey struct {
	inventorySource   *gsitem.Inventory
	inventoryRevision uint64
	catalog           *CraftCatalog
	level             uint8
	faction           uint8
	route             uint8
	sex               uint8
	loginReady        bool
	operationsReady   bool
}

type craftingSnapshotCacheKey struct {
	inventorySource   *gsitem.Inventory
	inventoryRevision uint64
	crafter           *CraftController
	crafterRevision   uint64
	catalog           *CraftCatalog
	level             uint8
	faction           uint8
	route             uint8
	sex               uint8
	gatherPoint       uint32
	makePoint         uint32
	hasLevel          bool
	hasGatherPoint    bool
	hasMakePoint      bool
	loginReady        bool
	operationsReady   bool
}

type organizationStaticCacheKey struct {
	organizer         *Organizer
	stateRevision     uint64
	kinRosterRevision uint64
	tongBaseRevision  uint64
	tongKinsRevision  uint64
	active            bool
	friendsKnown      bool
	membershipKnown   bool
}

// ServerSnapshotBuilder preserves revisions across captures without mixing
// task runtime state into the server snapshot.
type ServerSnapshotBuilder struct {
	mu                sync.Mutex
	observations      map[string]snapshotObservation
	enhancementMatrix []EnhancementMatrixRowSnapshot

	// Inventory snapshots are immutable copies owned by this builder. Reusing
	// them while the source revision is unchanged avoids sorting and copying the
	// same bag on every bot tick.
	inventorySource       *gsitem.Inventory
	inventoryRevision     uint64
	inventoryItems        []gsitem.Item
	inventoryItemsKnown   bool
	inventorySnapshot     InventorySnapshot
	inventoryCacheValid   bool
	inventoryCacheSettled bool

	equipmentCacheKey      equipmentSnapshotCacheKey
	equipmentSnapshot      EquipmentSnapshot
	equipmentCacheValid    bool
	craftingCacheKey       craftingSnapshotCacheKey
	craftingSnapshot       CraftingSnapshot
	craftingCacheValid     bool
	organizationCacheKey   organizationStaticCacheKey
	organizationSnapshot   OrganizationSnapshot
	organizationCacheValid bool
}

func NewServerSnapshotBuilder() *ServerSnapshotBuilder {
	return &ServerSnapshotBuilder{
		observations:      make(map[string]snapshotObservation),
		enhancementMatrix: computeEnhancementMatrixSnapshot(),
	}
}

func (builder *ServerSnapshotBuilder) Capture(bot *Bot, now time.Time, generation uint64) ServerSnapshot {
	if builder == nil {
		builder = NewServerSnapshotBuilder()
	}
	if now.IsZero() {
		now = time.Now()
	}

	builder.mu.Lock()
	defer builder.mu.Unlock()
	if builder.enhancementMatrix == nil {
		builder.enhancementMatrix = computeEnhancementMatrixSnapshot()
	}

	snapshot := ServerSnapshot{CapturedAt: now, Generation: generation}
	if bot != nil {
		snapshot.Combat = bot.CombatSnapshot()
		snapshot.Skills = bot.SkillSnapshot()
		if bot.world != nil {
			snapshot.WorldRevision = bot.world.Revision()
		}
	}
	loginReady := bot != nil && bot.loginReady
	snapshotSettled := loginReady && bot.snapshotLogged
	items := []gsitem.Item(nil)
	inventoryChanged := false
	var inventorySource *gsitem.Inventory
	if bot != nil {
		inventorySource = bot.inventory
	}
	if inventorySource != nil {
		if !builder.inventoryItemsKnown || builder.inventorySource != inventorySource {
			items, builder.inventoryRevision = inventorySource.SnapshotWithRevision()
			builder.inventorySource = inventorySource
			builder.inventoryItems = items
			builder.inventoryItemsKnown = true
			inventoryChanged = true
		} else if updated, revision, changed := inventorySource.SnapshotIfChanged(builder.inventoryRevision); changed {
			items = updated
			builder.inventoryRevision = revision
			builder.inventoryItems = updated
			inventoryChanged = true
		} else {
			items = builder.inventoryItems
		}
	} else if builder.inventoryItemsKnown {
		builder.inventorySource = nil
		builder.inventoryRevision = 0
		builder.inventoryItems = nil
		builder.inventoryItemsKnown = false
		inventoryChanged = true
	}

	snapshot.Character = buildCharacterSnapshot(bot, loginReady)
	snapshot.Character.Meta = builder.observe("character", snapshot.Character.Meta.Known,
		generation, withoutCharacterMeta(snapshot.Character), now)

	if !builder.inventoryCacheValid || inventoryChanged ||
		builder.inventoryCacheSettled != snapshotSettled {
		builder.inventorySnapshot = buildInventorySnapshot(items, snapshotSettled)
		builder.inventoryCacheValid = true
		builder.inventoryCacheSettled = snapshotSettled
	}
	snapshot.Inventory = builder.inventorySnapshot
	snapshot.Inventory.Meta = builder.observe("inventory", snapshot.Inventory.Meta.Known,
		generation, withoutInventoryMeta(snapshot.Inventory), now)

	equipmentKey := equipmentCacheKey(bot, snapshot.Character, inventorySource,
		builder.inventoryRevision, snapshotSettled)
	if !builder.equipmentCacheValid || builder.equipmentCacheKey != equipmentKey {
		builder.equipmentSnapshot = buildEquipmentSnapshot(bot, items, snapshotSettled)
		builder.equipmentCacheKey = equipmentKey
		builder.equipmentCacheValid = true
	}
	snapshot.Equipment = builder.equipmentSnapshot
	snapshot.Equipment.Meta = builder.observe("equipment", snapshot.Equipment.Meta.Known,
		generation, withoutEquipmentMeta(snapshot.Equipment), now)

	snapshot.Resources = buildResourcesSnapshot(bot, now, loginReady)
	snapshot.Resources.Meta = builder.observe("resources", snapshot.Resources.Meta.Known,
		generation, withoutResourcesMeta(snapshot.Resources), now)

	craftingKey := craftingCacheKey(bot, snapshot.Character, snapshot.Resources,
		inventorySource, builder.inventoryRevision, snapshotSettled)
	if !builder.craftingCacheValid || builder.craftingCacheKey != craftingKey {
		builder.craftingSnapshot = buildCraftingSnapshot(bot, items, snapshotSettled,
			builder.enhancementMatrix)
		builder.craftingCacheKey = craftingKey
		builder.craftingCacheValid = true
	}
	snapshot.Crafting = builder.craftingSnapshot
	snapshot.Crafting.Meta = builder.observe("crafting", snapshot.Crafting.Meta.Known,
		generation, withoutCraftingMeta(snapshot.Crafting), now)

	organizationKey := organizationStaticSnapshotKey(bot)
	if !builder.organizationCacheValid || builder.organizationCacheKey != organizationKey {
		builder.organizationSnapshot = buildOrganizationStaticSnapshot(bot, organizationKey.membershipKnown)
		builder.organizationCacheKey = organizationKey
		builder.organizationCacheValid = true
	}
	snapshot.Organization = builder.organizationSnapshot
	snapshot.Organization.Team = buildTeamSnapshot(bot)
	snapshot.Organization.Meta.Known = snapshot.Organization.Team.Meta.Known &&
		snapshot.Organization.Kin.Meta.Known && snapshot.Organization.Tong.Meta.Known
	snapshot.Organization.Team.Meta = builder.observe("organization.team",
		snapshot.Organization.Team.Meta.Known, generation,
		withoutTeamMeta(snapshot.Organization.Team), now)
	snapshot.Organization.Kin.RosterMeta = builder.observe("organization.kin.roster",
		snapshot.Organization.Kin.RosterMeta.Known, generation,
		withoutKinMeta(snapshot.Organization.Kin), now)
	snapshot.Organization.Kin.Meta = builder.observe("organization.kin",
		snapshot.Organization.Kin.Meta.Known, generation,
		withoutKinAllMeta(snapshot.Organization.Kin), now)
	snapshot.Organization.Tong.RosterMeta = builder.observe("organization.tong.roster",
		snapshot.Organization.Tong.RosterMeta.Known, generation,
		withoutTongMeta(snapshot.Organization.Tong), now)
	snapshot.Organization.Tong.BaseMeta = builder.observe("organization.tong.base",
		snapshot.Organization.Tong.BaseMeta.Known, generation,
		withoutTongBaseMeta(snapshot.Organization.Tong), now)
	snapshot.Organization.Tong.Meta = builder.observe("organization.tong",
		snapshot.Organization.Tong.Meta.Known, generation,
		withoutTongAllMeta(snapshot.Organization.Tong), now)
	snapshot.Organization.Friends.Meta = builder.observe("organization.friends",
		snapshot.Organization.Friends.Meta.Known, generation,
		snapshot.Organization.Friends.Friends, now)
	snapshot.Organization.Meta = builder.observe("organization",
		snapshot.Organization.Meta.Known, generation,
		withoutOrganizationMeta(snapshot.Organization), now)

	snapshot.Event = buildEventSnapshot(bot, now)
	snapshot.Event.Meta = builder.observe("event", snapshot.Event.ActivityKnown, generation,
		withoutEventMeta(snapshot.Event), now)
	return snapshot
}

func (builder *ServerSnapshotBuilder) observe(key string, known bool, generation uint64,
	value any, now time.Time) SnapshotMeta {
	if builder.observations == nil {
		builder.observations = make(map[string]snapshotObservation)
	}
	previous, exists := builder.observations[key]
	changed := !exists || previous.generation != generation || previous.known != known ||
		!snapshotValueEqual(previous.value, value)
	if !changed {
		return SnapshotMeta{Known: known, Revision: previous.revision,
			UpdatedAt: previous.updatedAt, Generation: generation}
	}
	revision := previous.revision + 1
	if !exists || previous.generation != generation {
		revision = 1
	}
	builder.observations[key] = snapshotObservation{
		known: known, generation: generation, revision: revision, updatedAt: now, value: value,
	}
	return SnapshotMeta{Known: known, Revision: revision, UpdatedAt: now, Generation: generation}
}

func snapshotValueEqual(left, right any) bool {
	switch previous := left.(type) {
	case CharacterSnapshot:
		current, ok := right.(CharacterSnapshot)
		return ok && previous == current
	case InventorySnapshot:
		current, ok := right.(InventorySnapshot)
		return ok && inventorySnapshotEqual(previous, current)
	case EquipmentSnapshot:
		current, ok := right.(EquipmentSnapshot)
		return ok && equipmentSnapshotEqual(previous, current)
	case ResourcesSnapshot:
		current, ok := right.(ResourcesSnapshot)
		return ok && previous == current
	case CraftingSnapshot:
		current, ok := right.(CraftingSnapshot)
		return ok && craftingSnapshotEqual(previous, current)
	case TeamSnapshot:
		current, ok := right.(TeamSnapshot)
		return ok && teamSnapshotEqual(previous, current)
	case KinSnapshot:
		current, ok := right.(KinSnapshot)
		return ok && kinSnapshotEqual(previous, current)
	case TongSnapshot:
		current, ok := right.(TongSnapshot)
		return ok && tongSnapshotEqual(previous, current)
	case []FriendSnapshot:
		current, ok := right.([]FriendSnapshot)
		return ok && equalComparableSlice(previous, current)
	case OrganizationSnapshot:
		current, ok := right.(OrganizationSnapshot)
		return ok && organizationSnapshotEqual(previous, current)
	case EventSnapshot:
		current, ok := right.(EventSnapshot)
		return ok && previous == current
	default:
		// Every observation currently has an explicit comparator above. Failing
		// closed keeps a future shape from adding reflection to the per-bot tick.
		return false
	}
}

func teamSnapshotEqual(left, right TeamSnapshot) bool {
	return left.Meta == right.Meta && left.TeamID == right.TeamID && left.InTeam == right.InTeam &&
		left.LeaderID == right.LeaderID && left.Purpose == right.Purpose &&
		left.PurposeKnown == right.PurposeKnown && equalComparableSlice(left.Members, right.Members)
}

func kinSnapshotEqual(left, right KinSnapshot) bool {
	return left.Meta == right.Meta && left.RosterMeta == right.RosterMeta &&
		left.HasKin == right.HasKin && left.KinID == right.KinID && left.Name == right.Name &&
		left.MemberID == right.MemberID && left.Office == right.Office &&
		equalComparableSlice(left.Members, right.Members)
}

func tongSnapshotEqual(left, right TongSnapshot) bool {
	if left.Meta != right.Meta || left.RosterMeta != right.RosterMeta || left.HasTong != right.HasTong ||
		left.TongID != right.TongID || left.Name != right.Name || left.Office != right.Office ||
		len(left.Kins) != len(right.Kins) {
		return false
	}
	for index := range left.Kins {
		leftKin := left.Kins[index]
		rightKin := right.Kins[index]
		if leftKin.KinID != rightKin.KinID || leftKin.Name != rightKin.Name ||
			leftKin.Office != rightKin.Office || leftKin.MemberCount != rightKin.MemberCount ||
			!equalComparableSlice(leftKin.Members, rightKin.Members) {
			return false
		}
	}
	return true
}

func organizationSnapshotEqual(left, right OrganizationSnapshot) bool {
	return left.Meta == right.Meta && teamSnapshotEqual(left.Team, right.Team) &&
		kinSnapshotEqual(left.Kin, right.Kin) && tongSnapshotEqual(left.Tong, right.Tong) &&
		left.Friends.Meta == right.Friends.Meta &&
		equalComparableSlice(left.Friends.Friends, right.Friends.Friends)
}

func inventorySnapshotEqual(left, right InventorySnapshot) bool {
	return left.CapacityKnown == right.CapacityKnown &&
		left.CapacitySlots == right.CapacitySlots &&
		left.OccupiedSlots == right.OccupiedSlots &&
		left.EmptySlots == right.EmptySlots &&
		left.CraftFieldsKnown == right.CraftFieldsKnown &&
		left.Crystals == right.Crystals &&
		left.BoundSoulStones == right.BoundSoulStones &&
		left.UnboundSoulStones == right.UnboundSoulStones &&
		left.BoundShells == right.BoundShells &&
		left.UnboundShells == right.UnboundShells &&
		equalComparableSlice(left.Items, right.Items) &&
		equalComparableSlice(left.BagEquipment, right.BagEquipment) &&
		equalComparableSlice(left.HorseItems, right.HorseItems) &&
		equalComparableSlice(left.Reins, right.Reins)
}

func equipmentSnapshotEqual(left, right EquipmentSnapshot) bool {
	return left.FieldsKnown == right.FieldsKnown &&
		left.DamagedCount == right.DamagedCount &&
		left.MinEnhance == right.MinEnhance &&
		left.CombatMinEnhance == right.CombatMinEnhance &&
		left.CombatEnhanceKnown == right.CombatEnhanceKnown &&
		left.MaxEnhance == right.MaxEnhance &&
		left.RequiredLevel == right.RequiredLevel &&
		left.CanReplace == right.CanReplace &&
		left.CanTransferEnhance == right.CanTransferEnhance &&
		equalComparableSlice(left.Worn, right.Worn) &&
		equalComparableSlice(left.Upgrades, right.Upgrades)
}

func craftingSnapshotEqual(left, right CraftingSnapshot) bool {
	if left.RecipeStateKnown != right.RecipeStateKnown ||
		left.CatalogRecipeCount != right.CatalogRecipeCount ||
		left.WearableEquipmentLevel != right.WearableEquipmentLevel ||
		left.EnhancementMatrixKnown != right.EnhancementMatrixKnown ||
		left.CrystalUpgradeAvailable != right.CrystalUpgradeAvailable ||
		left.CrystalDowngradeAvailable != right.CrystalDowngradeAvailable ||
		left.SelectedRecipeLearned != right.SelectedRecipeLearned ||
		left.SelectedRecipeReady != right.SelectedRecipeReady ||
		left.SelectedRecipeBlockReason != right.SelectedRecipeBlockReason ||
		left.SelectedShellRecipeLearned != right.SelectedShellRecipeLearned ||
		left.SelectedShellRecipeReady != right.SelectedShellRecipeReady ||
		left.SelectedShellRecipeBlockReason != right.SelectedShellRecipeBlockReason ||
		left.ReservedGatherPoint != right.ReservedGatherPoint ||
		left.ReservedMakePoint != right.ReservedMakePoint ||
		left.RemainingGatherPoint != right.RemainingGatherPoint ||
		left.RemainingMakePoint != right.RemainingMakePoint {
		return false
	}
	return equalComparableSlice(left.LifeSkills, right.LifeSkills) &&
		equalComparableSlice(left.LearnedRecipes, right.LearnedRecipes) &&
		equalComparableSlice(left.MissingRecipes, right.MissingRecipes) &&
		equalComparableSlice(left.CurrentLevelMissingSlots, right.CurrentLevelMissingSlots) &&
		equalComparableSlice(left.PreparedFutureEquipment, right.PreparedFutureEquipment) &&
		equalComparableSlice(left.WearableBagEquipment, right.WearableBagEquipment) &&
		equalEnhancementMatrix(left.EnhancementMatrix, right.EnhancementMatrix) &&
		equalCraftRecipe(left.SelectedEquipmentRecipe, right.SelectedEquipmentRecipe) &&
		equalCraftRecipe(left.SelectedShellRecipe, right.SelectedShellRecipe) &&
		equalEnhancementPlan(left.NextEnhancement, right.NextEnhancement) &&
		equalCrystalExchange(left.NextCrystalExchange, right.NextCrystalExchange)
}

func equalEnhancementMatrix(left, right []EnhancementMatrixRowSnapshot) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	if len(left) != len(right) {
		return false
	}
	if len(left) > 0 && &left[0] == &right[0] {
		return true
	}
	for index := range left {
		leftRow, rightRow := left[index], right[index]
		if leftRow.Class != rightRow.Class || leftRow.Target != rightRow.Target ||
			leftRow.MaterialValue != rightRow.MaterialValue ||
			leftRow.RequiredValue != rightRow.RequiredValue || leftRow.Percent != rightRow.Percent ||
			!equalComparableSlice(leftRow.Crystals, rightRow.Crystals) {
			return false
		}
	}
	return true
}

func equalCraftRecipe(left, right *CraftRecipe) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left == right {
		return true
	}
	return left.ID == right.ID && left.SkillID == right.SkillID &&
		left.RequiredSkillLevel == right.RequiredSkillLevel &&
		left.GatherCost == right.GatherCost && left.MakeCost == right.MakeCost &&
		left.Product == right.Product && left.ProductBound == right.ProductBound &&
		left.RequiredLevel == right.RequiredLevel && left.Faction == right.Faction &&
		left.Series == right.Series && left.WeaponCategory == right.WeaponCategory &&
		left.SoulStoneCount == right.SoulStoneCount &&
		equalComparableSlice(left.Products, right.Products) &&
		equalComparableSlice(left.Materials, right.Materials)
}

func equalEnhancementPlan(left, right *EnhancementPlanSnapshot) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left == right {
		return true
	}
	return left.EquipmentID == right.EquipmentID && left.FromEnhance == right.FromEnhance &&
		left.TargetEnhance == right.TargetEnhance &&
		equalComparableSlice(left.CrystalIDs, right.CrystalIDs) &&
		equalComparableSlice(left.CrystalLevels, right.CrystalLevels)
}

func equalCrystalExchange(left, right *CrystalExchangeRequest) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func equalComparableSlice[T comparable](left, right []T) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	if len(left) != len(right) {
		return false
	}
	if len(left) > 0 && &left[0] == &right[0] {
		return true
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func craftCatalogFor(bot *Bot) *CraftCatalog {
	if bot == nil {
		return nil
	}
	if bot.equipper != nil {
		return bot.equipper.craftCatalog
	}
	if bot.crafter != nil {
		return bot.crafter.catalog
	}
	return nil
}

func equipmentCacheKey(bot *Bot, character CharacterSnapshot, inventory *gsitem.Inventory,
	inventoryRevision uint64, loginReady bool) equipmentSnapshotCacheKey {
	return equipmentSnapshotCacheKey{
		inventorySource: inventory, inventoryRevision: inventoryRevision,
		catalog: craftCatalogFor(bot), level: character.Level, faction: character.Faction,
		route: character.Route, sex: character.Sex, loginReady: loginReady,
		operationsReady: bot != nil && bot.operations != nil,
	}
}

func craftingCacheKey(bot *Bot, character CharacterSnapshot, resources ResourcesSnapshot,
	inventory *gsitem.Inventory, inventoryRevision uint64, loginReady bool) craftingSnapshotCacheKey {
	var crafter *CraftController
	var crafterRevision uint64
	if bot != nil {
		crafter = bot.crafter
		if crafter != nil {
			crafterRevision = crafter.SnapshotRevision()
		}
	}
	return craftingSnapshotCacheKey{
		inventorySource: inventory, inventoryRevision: inventoryRevision,
		crafter: crafter, crafterRevision: crafterRevision, catalog: craftCatalogFor(bot),
		level: character.Level, faction: character.Faction, route: character.Route, sex: character.Sex,
		gatherPoint: resources.GatherPoint, makePoint: resources.MakePoint,
		hasLevel: character.LevelKnown, hasGatherPoint: resources.GatherPointKnown,
		hasMakePoint: resources.MakePointKnown, loginReady: loginReady,
		operationsReady: bot != nil && bot.operations != nil,
	}
}

func buildCharacterSnapshot(bot *Bot, loginReady bool) CharacterSnapshot {
	snapshot := CharacterSnapshot{
		Meta:           SnapshotMeta{Known: false},
		LoginCompleted: loginReady,
		LifeState:      CharacterLifeUnknown,
	}
	if bot == nil {
		return snapshot
	}
	snapshot.RoleName = bot.role
	if bot.character != nil {
		state := bot.character.State()
		snapshot.NpcID = state.NpcID
		snapshot.Level = state.Level
		snapshot.LevelKnown = state.HasLevel
		snapshot.Faction = state.Faction
		snapshot.Route = state.Route
		snapshot.Sex = state.Sex
		snapshot.Camp = state.Camp
		snapshot.IdentityKnown = state.HasCurPlayer
		snapshot.CurrentLife = state.CurrentLife
		snapshot.LifeKnown = state.HasLife
		if state.Reviving {
			snapshot.LifeStateKnown = true
			snapshot.LifeState = CharacterLifeReviving
		} else if state.HasLife {
			snapshot.LifeStateKnown = true
			if state.CurrentLife == 0 {
				snapshot.LifeState = CharacterLifeDead
			} else {
				snapshot.LifeState = CharacterLifeAlive
			}
		}
	}
	if bot.team != nil && bot.team.selfPlayerID != 0 {
		snapshot.RoleID = bot.team.selfPlayerID
		snapshot.RoleIDKnown = true
	}
	if bot.world != nil {
		worldHeader := bot.world.SnapshotHeader()
		snapshot.MapID = worldHeader.MapTemplateID
		snapshot.SubWorldID = worldHeader.SubWorldID
		snapshot.RegionID = worldHeader.RegionID
		snapshot.MapName = worldHeader.MapName
		if worldHeader.SelfKnown {
			self := worldHeader.Self
			if self.PlayerID != 0 {
				snapshot.RoleID = self.PlayerID
				snapshot.RoleIDKnown = true
			}
			snapshot.Position = self.Position
			snapshot.PositionKnown = true
			snapshot.Doing = self.Doing
			snapshot.DoingKnown = !self.LastFullSyncAt.IsZero() || !self.LastMiniSyncAt.IsZero()
			snapshot.Moving = self.Moving()
			snapshot.MovingKnown = true
			snapshot.CombatGeneration = self.Generation
			snapshot.LifecycleGeneration = self.LifecycleGeneration
			// SỰ SỐNG LẤY TỪ NGUỒN NGHE ĐƯỢC NHIỀU GÓI NHẤT.
			//
			// Hai bộ theo dõi cùng giữ MỘT chốt "đang hồi sinh", nhưng nghe hai
			// tập gói khác nhau:
			//
			//   gschar.Tracker  chỉ đọc s2c_syncnpc (gói 78)
			//   gsworld.World   đọc thêm s2c_syncnpcmin2 (gói 80)
			//
			// Gói 78 CHỈ tới khi nhân vật bước vào một region; gói 80 là nhịp
			// đồng bộ round-robin và vẫn chảy đều cho mọi thực thể đang đứng
			// trong region. Vì thế chốt của gschar có đúng một lối thoát, và lối
			// thoát đó đòi nhân vật phải DI CHUYỂN.
			//
			// Đó là một vòng kín tự nuôi, và nó đã đóng thật: hồi sinh đặt
			// Reviving = true -> LifeState = REVIVING -> FUTURE_REVIVE_RECOVERY
			// nằm ở WAITING_DATA (revive_hp_position_pending) -> lifecycleBlocked
			// không bao giờ mở -> mọi tác vụ đòi lease bị PARKED bằng
			// lifecycle_action_gate -> nhân vật không đi được -> không vào region
			// nào -> gói 78 không bao giờ tới -> chốt không bao giờ gỡ.
			//
			// Đo trên log 01/09/2026, TâyĐộc (char_id=56046ae821e5): chết
			// 20:12:12.641 ở map 108, hồi sinh về map 2 lúc 20:12:12.841, rồi
			// đứng bất động 1.220 giây tới hết lượt — cùng bot_id, không đổi
			// GameServer, 0 lệnh di chuyển. Trước khi chết bot nhận máu của chính
			// nó đều đặn mỗi 4,85 giây; sau khi hồi sinh là 0 lần trong 10 phút
			// 20 giây.
			//
			// Hàm dựng ảnh chụp này VỐN ĐÃ tin thực thể self của gsworld cho vị
			// trí, byDoing, và cả hai bộ đếm thế hệ ngay bên trên. Chỉ riêng sự
			// sống — trường gác toàn bộ bộ lập lịch — là đọc từ bộ theo dõi nghe
			// ít gói hơn. Đây chỉ là sửa lại chỗ lệch đó.
			//
			// applyVitalsLifecycleLocked bảo đảm HasVitals kèm CurrentLife > 0
			// thì Reviving và Dead đều đã tắt, nên ba nhánh dưới đây không chồng
			// nhau. Ngay sau gói hồi sinh thì HasVitals = false, và lúc đó ảnh
			// chụp giữ nguyên câu trả lời của gschar — tức vẫn REVIVING cho tới
			// khi có mẫu máu thật.
			if self.HasVitals {
				snapshot.CurrentLife = self.CurrentLife
				snapshot.LifeKnown = true
				snapshot.LifeStateKnown = true
				switch {
				case self.Reviving:
					snapshot.LifeState = CharacterLifeReviving
				case self.Dead || self.CurrentLife == 0:
					snapshot.LifeState = CharacterLifeDead
				default:
					snapshot.LifeState = CharacterLifeAlive
				}
			}
		}
	}
	// [FIX_AURA_LIFECYCLE 2026-09-06] Nhân vật SỐNG thì thế hệ vòng đời tối
	// thiểu là 1, kể cả khi gsworld chưa kịp đóng dấu.
	//
	// Vì sao cần: LifecycleGeneration của thực thể self chỉ khác 0 sau khi
	// applyVitalsLifecycleLocked chạy, mà hàm đó đòi self CÓ MÁU trong gói 78
	// (KNPC_SYNC) hoặc gói 80 (NPC_NORMAL_SYNC — chỉ gửi cho người chơi đang ở
	// chế độ chiến đấu). Một nhân vật sống, đứng trong thành, không đánh nhau và
	// chưa bước qua ranh giới region nào kể từ lúc đăng nhập thì KHÔNG nhận cái
	// nào trong hai gói đó — thế hệ nằm ở 0 vĩnh viễn.
	//
	// Hậu quả nằm trọn ở aura: reconcilePhase6Aura đã qua hết các cổng sống
	// (LifeState lấy từ nguồn nghe nhiều gói hơn — sửa ngay bên trên) rồi mới
	// vấp `LifecycleGeneration == 0` và trả WAITING_DATA
	// aura_lifecycle_generation_unknown. Đo trên log 06/09/2026: 2.501/9.532 mẫu
	// BOT_STATS (26,2%) mang đúng lý do đó, và bot p13620-s000003 nằm ở trạng
	// thái này trọn 37 phút không một lần tự thoát.
	//
	// Sàn 1 là AN TOÀN cho khoá chu kỳ aura (phase6AuraPeriod): giá trị thật đầu
	// tiên mà applyVitalsLifecycleLocked ghi cũng là 1, nên khi máu thật tới,
	// chu kỳ KHÔNG đổi và aura đang bật không bị đắp lại thừa. Chết rồi hồi sinh
	// luôn đẩy bộ đếm lên >= 2, nên chu kỳ mới vẫn sinh ra đúng lúc cần.
	if snapshot.LifecycleGeneration == 0 && snapshot.LifeStateKnown &&
		snapshot.LifeState == CharacterLifeAlive {
		snapshot.LifecycleGeneration = 1
	}
	if bot.mover != nil {
		snapshot.Mounted = bot.mover.Mounted()
		snapshot.MountedKnown = bot.mover.MountedKnown()
	}
	if bot.world != nil {
		snapshot.SafeZone = len(hangoutSpotsFor(snapshot.MapID)) != 0
		snapshot.SafeZoneKnown = bot.seenMapID
	}
	snapshot.Meta.Known = loginReady && snapshot.IdentityKnown && snapshot.LevelKnown &&
		snapshot.SafeZoneKnown && snapshot.PositionKnown
	return snapshot
}

func buildInventorySnapshot(items []gsitem.Item, loginReady bool) InventorySnapshot {
	snapshot := InventorySnapshot{
		Meta: SnapshotMeta{Known: loginReady},
		// items is already a private, sorted copy produced by Inventory. Snapshot
		// consumers are read-only, so copying it again only doubles the hot-path
		// allocation without adding isolation.
		Items:            items,
		CapacityKnown:    loginReady,
		CapacitySlots:    40,
		CraftFieldsKnown: loginReady,
	}
	for _, item := range items {
		if item.Room == gsitem.RoomExtBagBar && gsitem.IsExtBag(item.Template.Genre) {
			if capacity, ok := extBagCapacity(item.Template.Detail); ok {
				snapshot.CapacitySlots += capacity
			} else {
				snapshot.CapacityKnown = false
			}
		}
		if !gsitem.IsBagRoom(item.Room) {
			continue
		}
		snapshot.OccupiedSlots++
		if gsitem.IsEquipGenre(item.Template.Genre) {
			snapshot.BagEquipment = append(snapshot.BagEquipment, item)
			if slot, ok := gsitem.EquipSlot(item.Template.Detail); ok && slot == gsitem.SlotHorse {
				snapshot.HorseItems = append(snapshot.HorseItems, item)
			}
		}
		if matchesAnyTemplate(item.Template, MysticReins) {
			snapshot.Reins = append(snapshot.Reins, item)
		}
		if !item.HasSyncFields(gsitem.SyncCraftFields) {
			snapshot.CraftFieldsKnown = false
			continue
		}
		count := itemStackCount(item)
		switch {
		case item.Template.Genre == gsenhance.CrystalGenre &&
			item.Template.Detail == gsenhance.CrystalDetail &&
			gsenhance.IsCrystalTemplate(item.Template.Genre, item.Template.Detail,
				item.Template.Particular, item.Template.Level) &&
			item.Template.Level >= gsenhance.MinCrystalLevel &&
			item.Template.Level <= gsenhance.MaxCrystalLevel:
			if item.Bound {
				snapshot.Crystals.Bound[item.Template.Level] += uint64(count)
			} else {
				snapshot.Crystals.Unbound[item.Template.Level] += uint64(count)
			}
		case item.Template == soulStoneTemplate:
			if item.Bound {
				snapshot.BoundSoulStones += count
			} else {
				snapshot.UnboundSoulStones += count
			}
		case isShellTemplate(item.Template):
			if item.Bound {
				snapshot.BoundShells += count
			} else {
				snapshot.UnboundShells += count
			}
		}
	}
	if snapshot.CapacityKnown {
		snapshot.EmptySlots = snapshot.CapacitySlots - snapshot.OccupiedSlots
		if snapshot.EmptySlots < 0 {
			snapshot.CapacityKnown = false
			snapshot.EmptySlots = 0
		}
	}
	snapshot.Meta.Known = loginReady && snapshot.CapacityKnown && snapshot.CraftFieldsKnown
	return snapshot
}

func buildEquipmentSnapshot(bot *Bot, items []gsitem.Item, loginReady bool) EquipmentSnapshot {
	snapshot := EquipmentSnapshot{Meta: SnapshotMeta{Known: loginReady}, FieldsKnown: loginReady}
	hasEnhance := false
	combatSeen := 0
	for _, item := range items {
		if item.Room != gsitem.RoomEquip || !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		requirement, requirementKnown := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level)
		damaged := false
		if item.HasSyncFields(gsitem.SyncEquipmentFields) {
			damaged = isRepairEquipment(item) &&
				(item.Durability < item.MaxDurability || item.MaxDurability < repairDurabilityMax)
		} else {
			snapshot.FieldsKnown = false
		}
		entry := EquipmentItemSnapshot{
			Item: item, Slot: item.X, SlotName: gsitem.SlotName(item.X),
			RequirementKnown: requirementKnown, Damaged: damaged,
			Broken: item.HasSyncFields(gsitem.SyncEquipmentFields) &&
				isRepairEquipment(item) && item.Durability == 0,
		}
		if requirementKnown {
			entry.RequiredLevel = requirement.Level
			if requirement.Level > snapshot.RequiredLevel {
				snapshot.RequiredLevel = requirement.Level
			}
		}
		if damaged {
			snapshot.DamagedCount++
		}
		if !hasEnhance || item.Enhance < snapshot.MinEnhance {
			snapshot.MinEnhance = item.Enhance
		}
		if item.Enhance > snapshot.MaxEnhance {
			snapshot.MaxEnhance = item.Enhance
		}
		if isActivityCombatSlot(item.X) {
			if combatSeen == 0 || item.Enhance < snapshot.CombatMinEnhance {
				snapshot.CombatMinEnhance = item.Enhance
			}
			combatSeen++
		}
		hasEnhance = true
		snapshot.Worn = append(snapshot.Worn, entry)
	}
	// Chỉ coi là BIẾT khi đủ cả mười ô: thiếu một ô thì "món thấp nhất" đo được
	// không phải món thấp nhất thật, và một con số sai ở đây mở cổng cho một
	// nhân vật chưa đủ đồ đi đánh.
	snapshot.CombatEnhanceKnown = snapshot.FieldsKnown && combatSeen == len(activityCombatSlots)
	snapshot.Upgrades = equipmentUpgradeSnapshots(bot, items)
	for _, upgrade := range snapshot.Upgrades {
		snapshot.CanReplace = true
		if upgrade.TransferRequired && upgrade.TransferAvailable {
			snapshot.CanTransferEnhance = true
		}
	}
	snapshot.Meta.Known = loginReady && snapshot.FieldsKnown
	return snapshot
}

func equipmentUpgradeSnapshots(bot *Bot, items []gsitem.Item) []EquipmentUpgradeSnapshot {
	if bot == nil || bot.character == nil {
		return nil
	}
	var catalog *CraftCatalog
	if bot.equipper != nil {
		catalog = bot.equipper.craftCatalog
	} else if bot.crafter != nil {
		catalog = bot.crafter.catalog
	}
	who := characterFor(bot.character.State())
	worn := make(map[uint8]candidate)
	ambiguousWorn := make(map[uint8]bool)
	best := make(map[uint8]candidate)
	bestDirect := make(map[uint8]candidate)
	for _, item := range items {
		slot, valid := exactWornEquipmentSlot(item)
		if !valid {
			continue
		}
		if ambiguousWorn[slot] {
			continue
		}
		if _, duplicate := worn[slot]; duplicate {
			delete(worn, slot)
			ambiguousWorn[slot] = true
			continue
		}
		worn[slot] = scoreCandidate(item, who)
	}
	for _, item := range items {
		if !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		slot, ok := gsitem.EquipSlot(item.Template.Detail)
		if !ok {
			continue
		}
		if item.Room == gsitem.RoomEquip {
			continue
		}
		entry, candidateSlot, _, eligible := classifyBagEquipmentCandidate(item, who, catalog)
		if !eligible {
			continue
		}
		slot = candidateSlot
		if ambiguousWorn[slot] {
			continue
		}
		current, occupied := worn[slot]
		if occupied && (!current.item.HasSyncFields(gsitem.SyncEquipmentFields) ||
			!entry.known || !entry.better(current)) {
			continue
		}
		oldItem := gsitem.Item{}
		if occupied {
			oldItem = current.item
		}
		limit, required, supported := replacementEnhanceCapacity(oldItem, entry.item, slot)
		if !supported {
			if bot.forge != nil {
				bot.forge.rejectReplacementCapacity(oldItem, entry.item, slot, limit, required)
			}
			continue
		}
		if previous, exists := best[slot]; !exists || entry.better(previous) {
			best[slot] = entry
		}
		if !occupied || entry.item.Enhance >= current.item.Enhance {
			if previous, exists := bestDirect[slot]; !exists || entry.better(previous) {
				bestDirect[slot] = entry
			}
		}
	}
	result := make([]EquipmentUpgradeSnapshot, 0, len(best)+len(bestDirect))
	for _, slot := range slotOrder {
		current, occupied := worn[slot]
		appendUpgrade := func(entry candidate) {
			requirement, _ := gsequip.Lookup(entry.item.Template.Genre, entry.item.Template.Detail,
				entry.item.Template.Particular, entry.item.Template.Level)
			upgrade := EquipmentUpgradeSnapshot{
				Slot: slot, CandidateItemID: entry.item.ID,
				CandidateRequiredLevel: requirement.Level,
			}
			if occupied {
				upgrade.CurrentItemID = current.item.ID
				upgrade.TransferRequired = entry.item.Enhance < current.item.Enhance
				_, _, capacitySupported := replacementEnhanceCapacity(current.item, entry.item, slot)
				upgrade.TransferAvailable = upgrade.TransferRequired && bot.operations != nil &&
					current.item.Enhance > 0 && current.item.Enhance <= maxTransferEnhance &&
					capacitySupported
			}
			result = append(result, upgrade)
		}
		entry, exists := best[slot]
		if exists {
			appendUpgrade(entry)
		}
		if direct, directExists := bestDirect[slot]; directExists &&
			(!exists || direct.item.ID != entry.item.ID) {
			appendUpgrade(direct)
		}
	}
	return result
}

func buildResourcesSnapshot(bot *Bot, now time.Time, loginReady bool) ResourcesSnapshot {
	snapshot := ResourcesSnapshot{
		Meta:             SnapshotMeta{Known: false},
		PeriodKey:        now.Format("20060102"),
		DailyGrantAmount: adminqueue.DailyResourceAmount,
	}
	if bot == nil {
		return snapshot
	}
	if bot.character != nil {
		state := bot.character.State()
		snapshot.GatherPoint = state.GatherPoint
		snapshot.GatherPointKnown = state.HasGatherPoint
		snapshot.GatherPointMax = state.GatherPointMax
		snapshot.GatherPointMaxKnown = state.HasGatherPointMax
		snapshot.MakePoint = state.MakePoint
		snapshot.MakePointKnown = state.HasMakePoint
		snapshot.MakePointMax = state.MakePointMax
		snapshot.MakePointMaxKnown = state.HasMakePointMax
		snapshot.Cash = state.Cash
		snapshot.SaveMoney = state.SaveMoney
		snapshot.CashKnown = state.HasCash
	}
	snapshot.CanRequestCraftMaterials = bot.operations != nil
	snapshot.CanRequestOrganizationCash = bot.organizer != nil && bot.organizer.cash != nil
	snapshot.CanRequestCash = snapshot.CanRequestOrganizationCash
	if bot.daily != nil {
		if bot.daily.day != "" {
			snapshot.PeriodKey = bot.daily.day
		}
		snapshot.DailyGrantDone = bot.daily.Done()
		snapshot.DailyGrantTeamReady = bot.team != nil && bot.team.InTeam() &&
			len(bot.team.MemberNames()) >= 2
		positionValid := bot.config.TeamPosition >= 1 && bot.config.TeamPosition <= 6
		snapshot.DailyGrantCanReceive = bot.operations != nil && bot.config.TeamNumber != 0 && positionValid &&
			!bot.daily.done && !bot.daily.receiptOK
		snapshot.DailyGrantCanRequest = snapshot.DailyGrantCanReceive &&
			bot.config.TeamPosition == 1 && bot.operations != nil && snapshot.DailyGrantTeamReady
	}
	snapshot.ProjectedGatherPoint = uint64(snapshot.GatherPoint)
	snapshot.ProjectedMakePoint = uint64(snapshot.MakePoint)
	if snapshot.DailyGrantCanReceive {
		snapshot.ProjectedGatherPoint += uint64(snapshot.DailyGrantAmount)
		snapshot.ProjectedMakePoint += uint64(snapshot.DailyGrantAmount)
	}
	snapshot.Meta.Known = loginReady && snapshot.GatherPointKnown &&
		snapshot.MakePointKnown && snapshot.CashKnown
	return snapshot
}

func buildCraftingSnapshot(bot *Bot, items []gsitem.Item, loginReady bool,
	enhancementMatrix []EnhancementMatrixRowSnapshot) CraftingSnapshot {
	snapshot := CraftingSnapshot{
		Meta:                   SnapshotMeta{Known: loginReady},
		WearableEquipmentLevel: 0,
		EnhancementMatrixKnown: true,
		EnhancementMatrix:      enhancementMatrix,
	}
	if bot == nil {
		return snapshot
	}
	var characterLevel uint8
	if bot.character != nil {
		characterLevel = bot.character.State().Level
		snapshot.WearableEquipmentLevel = characterLevel
	}
	for _, item := range items {
		if !gsitem.IsBagRoom(item.Room) || !gsitem.IsEquipGenre(item.Template.Genre) {
			continue
		}
		requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level)
		if !known {
			continue
		}
		if requirement.Level > characterLevel {
			snapshot.PreparedFutureEquipment = append(snapshot.PreparedFutureEquipment, item)
		} else {
			snapshot.WearableBagEquipment = append(snapshot.WearableBagEquipment, item)
		}
	}
	var catalog *CraftCatalog
	if bot.equipper != nil {
		catalog = bot.equipper.craftCatalog
	} else if bot.crafter != nil {
		catalog = bot.crafter.catalog
	}
	if catalog != nil {
		snapshot.CatalogRecipeCount = len(catalog.recipes)
	}
	if bot.crafter != nil {
		if bot.character != nil {
			for _, plan := range bot.crafter.currentLevelMissingEquipment(bot.character.State()) {
				snapshot.CurrentLevelMissingSlots = append(snapshot.CurrentLevelMissingSlots, plan.slot)
				snapshot.ReservedGatherPoint = addSaturatingUint32(snapshot.ReservedGatherPoint,
					plan.recipe.GatherCost)
				snapshot.ReservedMakePoint = addSaturatingUint32(snapshot.ReservedMakePoint,
					plan.recipe.MakeCost)
			}
		}
		snapshot.RecipeStateKnown = loginReady
		for skillID, level := range bot.crafter.skillLevels {
			snapshot.LifeSkills = append(snapshot.LifeSkills, LifeSkillSnapshot{SkillID: skillID, Level: level})
		}
		sort.Slice(snapshot.LifeSkills, func(i, j int) bool {
			return snapshot.LifeSkills[i].SkillID < snapshot.LifeSkills[j].SkillID
		})
		for recipeID := range bot.crafter.knownRecipes {
			snapshot.LearnedRecipes = append(snapshot.LearnedRecipes, recipeID)
		}
		sort.Slice(snapshot.LearnedRecipes, func(i, j int) bool {
			return snapshot.LearnedRecipes[i] < snapshot.LearnedRecipes[j]
		})
		if catalog != nil {
			for recipeID := range catalog.recipes {
				if !bot.crafter.knownRecipes[recipeID] {
					snapshot.MissingRecipes = append(snapshot.MissingRecipes, recipeID)
				}
			}
			sort.Slice(snapshot.MissingRecipes, func(i, j int) bool {
				return snapshot.MissingRecipes[i] < snapshot.MissingRecipes[j]
			})
		}
		if bot.character != nil {
			state := bot.character.State()
			if recipe, ok := bot.crafter.bestEquipmentRecipe(state); ok {
				copy := recipe
				snapshot.SelectedEquipmentRecipe = &copy
				snapshot.SelectedRecipeLearned = bot.crafter.knownRecipes[recipe.ID]
				readiness := bot.crafter.equipmentReadiness(0)
				snapshot.SelectedRecipeReady = readiness.ready
				snapshot.SelectedRecipeBlockReason = readiness.reason
			}
		}
		if recipe, ok := bot.crafter.preferredShellRecipe(); ok {
			copy := recipe
			snapshot.SelectedShellRecipe = &copy
			snapshot.SelectedShellRecipeLearned = bot.crafter.knownRecipes[recipe.ID]
			readiness := bot.crafter.shellReadiness(recipe.ID)
			snapshot.SelectedShellRecipeReady = readiness.ready
			snapshot.SelectedShellRecipeBlockReason = readiness.reason
		}
	}
	if bot.character != nil {
		state := bot.character.State()
		snapshot.RemainingGatherPoint = subtractFloor(state.GatherPoint, snapshot.ReservedGatherPoint)
		snapshot.RemainingMakePoint = subtractFloor(state.MakePoint, snapshot.ReservedMakePoint)
	}
	snapshot.CrystalUpgradeAvailable = bot.operations != nil
	snapshot.CrystalDowngradeAvailable = snapshot.CrystalUpgradeAvailable
	if bot.operations != nil {
		if action, ok := planNextEnhancementAction(items); ok {
			switch action.kind {
			case enhancementActionApply:
				plan := action.enhance
				snapshot.NextEnhancement = &EnhancementPlanSnapshot{
					EquipmentID: plan.equipmentID, FromEnhance: plan.fromEnhance,
					TargetEnhance: plan.targetEnhance,
					CrystalIDs:    append([]uint32(nil), plan.crystalIDs...),
					CrystalLevels: append([]uint8(nil), plan.crystalLevels...),
				}
			case enhancementActionExchange:
				request := action.exchange
				snapshot.NextCrystalExchange = &request
			}
		}
	}
	snapshot.Meta.Known = loginReady && snapshot.RecipeStateKnown &&
		snapshot.EnhancementMatrixKnown
	return snapshot
}

func organizationStaticSnapshotKey(bot *Bot) organizationStaticCacheKey {
	if bot == nil || bot.organizer == nil {
		return organizationStaticCacheKey{friendsKnown: true, membershipKnown: true}
	}
	organizer := bot.organizer
	membershipKnown := organizer.MembershipKnown()
	return organizationStaticCacheKey{
		organizer:         organizer,
		stateRevision:     organizer.stateRevision,
		kinRosterRevision: organizer.kinRosterRevision,
		tongBaseRevision:  organizer.tongBaseRevision,
		tongKinsRevision:  organizer.tongKinsRevision,
		active:            organizer.Active(),
		friendsKnown:      organizer.friendsKnown,
		membershipKnown:   membershipKnown,
	}
}

func buildTeamSnapshot(bot *Bot) TeamSnapshot {
	snapshot := TeamSnapshot{}
	if bot == nil {
		return snapshot
	}
	teamKnown := bot.team != nil && bot.team.SnapshotKnown()
	snapshot.Meta.Known = teamKnown
	if bot.team != nil {
		snapshot.TeamID = bot.team.teamID
		snapshot.InTeam = bot.team.InTeam()
		snapshot.LeaderID = bot.team.leaderID
		snapshot.Purpose = bot.team.Purpose()
		snapshot.PurposeKnown = teamKnown
		memberCount := len(bot.team.members)
		if memberCount > 0 {
			snapshot.Members = make([]TeamMemberSnapshot, memberCount)
			var stackPlayerIDs [6]uint32
			var stackEntities [6]gsworld.Entity
			var stackKnown [6]bool
			playerIDs := stackPlayerIDs[:]
			entities := stackEntities[:]
			known := stackKnown[:]
			if memberCount > len(stackPlayerIDs) {
				playerIDs = make([]uint32, memberCount)
				entities = make([]gsworld.Entity, memberCount)
				known = make([]bool, memberCount)
			} else {
				playerIDs = playerIDs[:memberCount]
				entities = entities[:memberCount]
				known = known[:memberCount]
			}
			for index, member := range bot.team.members {
				snapshot.Members[index] = TeamMemberSnapshot{
					PlayerID: member.PlayerID, Name: member.Name, Level: member.Level,
					Online: member.Online, MapID: member.MapID,
				}
				playerIDs[index] = member.PlayerID
			}
			if bot.world != nil {
				bot.world.EntitiesByPlayerIDs(playerIDs, entities, known)
				for index, entity := range entities {
					if !known[index] {
						continue
					}
					snapshot.Members[index].Position = entity.Position
					snapshot.Members[index].PositionKnown = true
				}
			}
		}
	}
	return snapshot
}

func buildOrganizationStaticSnapshot(bot *Bot, membershipKnown bool) OrganizationSnapshot {
	snapshot := OrganizationSnapshot{}
	if bot == nil {
		return snapshot
	}
	snapshot.Kin.Meta.Known = membershipKnown
	snapshot.Tong.Meta.Known = membershipKnown
	if bot.organizer != nil {
		organizer := bot.organizer
		if organizer.hasKinState {
			snapshot.Kin.KinID = uint32(organizer.kinState.KinID)
			snapshot.Kin.HasKin = organizer.kinState.KinID != 0
			snapshot.Kin.MemberID = uint32(organizer.kinState.MemberID)
			snapshot.Kin.Office = organizer.kinState.Figure.Name()
			snapshot.Tong.TongID = uint32(organizer.kinState.TongID)
			snapshot.Tong.HasTong = organizer.kinState.TongID != 0
		}
		snapshot.Kin.RosterMeta.Known = membershipKnown &&
			(!snapshot.Kin.HasKin || organizer.kinRoster != nil)
		if organizer.kinRoster != nil {
			snapshot.Kin.Name = organizer.kinRoster.Name
			for _, member := range organizer.kinRoster.Members {
				snapshot.Kin.Members = append(snapshot.Kin.Members, KinMemberSnapshot{
					MemberID: uint32(member.MemberID), PlayerID: uint32(member.PlayerID),
					Name: member.Name, Level: member.Level, Online: member.Online,
					Office: member.Figure.Name(),
				})
			}
		}
		snapshot.Tong.BaseMeta.Known = membershipKnown &&
			(!snapshot.Tong.HasTong || organizer.tongBase != nil)
		snapshot.Tong.RosterMeta.Known = membershipKnown &&
			(!snapshot.Tong.HasTong || organizer.tongKins != nil)
		if organizer.tongBase != nil {
			snapshot.Tong.Name = organizer.tongBase.Name
		}
		if organizer.tongKins != nil {
			for _, kin := range organizer.tongKins.Kins {
				if kin.Deleted {
					continue
				}
				entry := TongKinSnapshot{
					KinID: uint32(kin.KinID), Name: kin.Name,
					Office: kin.TongFigure.Name(), MemberCount: kin.MemberCount,
				}
				if uint32(kin.KinID) == snapshot.Kin.KinID {
					snapshot.Tong.Office = kin.TongFigure.Name()
				}
				for _, member := range kin.Members {
					entry.Members = append(entry.Members, KinMemberSnapshot{
						MemberID: uint32(member.MemberID), Name: member.Name,
						Online: member.Online, Office: kinMemberFigureName(member.Figure),
					})
				}
				snapshot.Tong.Kins = append(snapshot.Tong.Kins, entry)
			}
		}
	} else {
		snapshot.Kin.RosterMeta.Known = true
		snapshot.Tong.BaseMeta.Known = true
		snapshot.Tong.RosterMeta.Known = true
	}
	if bot.organizer == nil {
		snapshot.Friends.Meta.Known = true
	} else if friends, known := bot.organizer.FriendSnapshot(); known {
		snapshot.Friends.Meta.Known = true
		for _, friend := range friends {
			snapshot.Friends.Friends = append(snapshot.Friends.Friends, FriendSnapshot{
				PlayerID: friend.PlayerID, PlayerIndex: friend.PlayerIndex,
				Name: friend.Name, Online: friend.Online,
			})
		}
		sort.Slice(snapshot.Friends.Friends, func(i, j int) bool {
			if snapshot.Friends.Friends[i].PlayerID != snapshot.Friends.Friends[j].PlayerID {
				return snapshot.Friends.Friends[i].PlayerID < snapshot.Friends.Friends[j].PlayerID
			}
			return snapshot.Friends.Friends[i].Name < snapshot.Friends.Friends[j].Name
		})
	}
	snapshot.Meta.Known = snapshot.Kin.Meta.Known && snapshot.Tong.Meta.Known
	return snapshot
}

func (snapshot ServerSnapshot) Known(kind SnapshotKind) bool {
	switch kind {
	case SnapshotLogin:
		return snapshot.Character.LoginCompleted
	case SnapshotCharacter:
		return snapshot.Character.Meta.Known
	case SnapshotWorld:
		return snapshot.Character.PositionKnown && snapshot.Character.SafeZoneKnown
	case SnapshotCombat:
		return snapshot.Combat.Known
	case SnapshotSkills:
		return snapshot.Skills.Known
	case SnapshotEquipment:
		return snapshot.Equipment.Meta.Known
	case SnapshotInventory:
		return snapshot.Inventory.Meta.Known
	case SnapshotResources:
		return snapshot.Resources.Meta.Known
	case SnapshotCrafting:
		return snapshot.Crafting.Meta.Known
	case SnapshotTeam:
		return snapshot.Organization.Team.Meta.Known
	case SnapshotOrganization:
		return snapshot.Organization.Meta.Known
	case SnapshotFriends:
		return snapshot.Organization.Friends.Meta.Known
	case SnapshotServerTime:
		return snapshot.Event.ServerTimeKnown
	case SnapshotEvent:
		return snapshot.Event.Meta.Known
	default:
		return false
	}
}

func (snapshot ServerSnapshot) Revision(kind SnapshotKind) uint64 {
	switch kind {
	case SnapshotLogin, SnapshotCharacter:
		return snapshot.Character.Meta.Revision
	case SnapshotWorld:
		return snapshot.WorldRevision
	case SnapshotCombat:
		return snapshot.Combat.ContentRevision
	case SnapshotSkills:
		return snapshot.Skills.ContentRevision
	case SnapshotEquipment:
		return snapshot.Equipment.Meta.Revision
	case SnapshotInventory:
		return snapshot.Inventory.Meta.Revision
	case SnapshotResources:
		return snapshot.Resources.Meta.Revision
	case SnapshotCrafting:
		return snapshot.Crafting.Meta.Revision
	case SnapshotTeam:
		return snapshot.Organization.Team.Meta.Revision
	case SnapshotOrganization:
		return snapshot.Organization.Meta.Revision
	case SnapshotFriends:
		return snapshot.Organization.Friends.Meta.Revision
	case SnapshotServerTime, SnapshotEvent:
		return snapshot.Event.Meta.Revision
	default:
		return 0
	}
}

func (snapshot ServerSnapshot) MaxRevision() uint64 {
	maximum := uint64(0)
	for _, revision := range []uint64{
		snapshot.Character.Meta.Revision,
		snapshot.WorldRevision,
		snapshot.Equipment.Meta.Revision,
		snapshot.Inventory.Meta.Revision,
		snapshot.Resources.Meta.Revision,
		snapshot.Crafting.Meta.Revision,
		snapshot.Organization.Meta.Revision,
		snapshot.Organization.Friends.Meta.Revision,
		snapshot.Event.Meta.Revision,
		snapshot.Combat.ContentRevision,
		snapshot.Skills.ContentRevision,
	} {
		if revision > maximum {
			maximum = revision
		}
	}
	return maximum
}

func (snapshot ServerSnapshot) RevisionKey() string {
	values := []uint64{
		snapshot.Generation,
		snapshot.Character.Meta.Revision,
		snapshot.WorldRevision,
		snapshot.Equipment.Meta.Revision,
		snapshot.Inventory.Meta.Revision,
		snapshot.Resources.Meta.Revision,
		snapshot.Crafting.Meta.Revision,
		snapshot.Organization.Meta.Revision,
		snapshot.Organization.Friends.Meta.Revision,
		snapshot.Event.Meta.Revision,
		snapshot.Combat.ContentRevision,
		snapshot.Skills.ContentRevision,
	}
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.FormatUint(value, 10)
	}
	return strings.Join(parts, ":")
}

func (snapshot ServerSnapshot) SnapshotKnown(kind SnapshotKind) bool {
	return snapshot.Known(kind)
}

func (snapshot ServerSnapshot) SnapshotRevision(kind SnapshotKind) uint64 {
	return snapshot.Revision(kind)
}

func (snapshot ServerSnapshot) SnapshotGeneration() uint64 {
	return snapshot.Generation
}

func (snapshot ServerSnapshot) SafeZoneState() (safe, known bool) {
	return snapshot.Character.SafeZone, snapshot.Character.SafeZoneKnown
}

func (snapshot ServerSnapshot) EventWindowState() (active, known bool) {
	return snapshot.Event.Active, snapshot.Event.WindowKnown
}

func (snapshot ServerSnapshot) ActivityState() ActivityRuntimeState {
	gate := snapshot.Event.ActivityGate
	if gate == "" {
		gate = ActivityGateNormal
	}
	return ActivityRuntimeState{
		Known:   snapshot.Event.ActivityKnown,
		Gate:    gate,
		Binding: snapshot.Event.ActivityBinding,
	}
}

func buildEventSnapshot(bot *Bot, now time.Time) EventSnapshot {
	// With Phase 7 disabled the local gate is explicitly NORMAL. This preserves
	// existing maintenance behavior while keeping the provider contract known.
	event := EventSnapshot{
		ActivityKnown: true,
		WindowKnown:   true,
		ActivityGate:  ActivityGateNormal,
	}
	if bot == nil {
		return event
	}
	if bot.serverClock != nil {
		clock := bot.serverClock.Snapshot(now)
		event.ServerTime = clock.ServerTime
		event.ServerTimeKnown = clock.Known
		event.ServerTimeRevision = clock.Revision
		if clock.Known {
			event.PeriodKey = clock.ServerTime.Format("2006-01-02")
			event.PeriodKeyKnown = true
		}
	}
	if !bot.config.Phase7Enabled || bot.activityDirector == nil {
		return event
	}
	state := bot.activityDirector.Snapshot()
	localReservation := !state.HasBinding && state.HasCandidate &&
		bot.activityOccurrenceAccepted(state.Candidate)
	// The role-local gate remains authoritative even while the shared calendar
	// clock is warming up or stale. Clock uncertainty blocks candidate planning
	// and admission; it must not pause normal work for an unselected role.
	event.ActivityKnown = true
	event.WindowKnown = state.TimeKnown || state.HasCandidate || state.HasBinding
	event.ActivityType = activityTypeFromProvider(state.Activity)
	event.ActivityGate = ActivityGate(state.Gate)
	if localReservation {
		// A READY ReserveAt decision blocks fresh profile/training work while the
		// native registration receipt is pending, but leaves ActivityBinding empty
		// until authoritative role evidence supplies the exact run identity.
		event.ActivityGate = ActivityGateEventReserved
	}
	event.Active = state.Gate != gsactivity.GateNormal && (state.HasCandidate || state.HasBinding)
	if localReservation {
		event.Active = true
	}
	if state.HasCandidate {
		event.Window = EventWindowSnapshot{
			ID: state.Candidate.OccurrenceID, Active: event.Active,
			StartsAt: state.Candidate.ReserveAt, EndsAt: state.Candidate.EndAt,
			TeamPurpose: activityTeamPurpose(event.ActivityType),
		}
	}
	if state.HasBinding {
		event.ActivityBinding = ActivityBinding{
			Type: activityTypeFromProvider(state.Binding.Activity), RunID: state.Binding.RunID,
			Epoch: state.Binding.Epoch, ParticipationRevision: state.BindingRevision,
		}
		event.PurposeKnown = true
		event.TeamPurpose = activityTeamPurpose(event.ActivityType)
	}
	if event.ActivityType != ActivityNone {
		event.PurposeKnown = true
		event.TeamPurpose = activityTeamPurpose(event.ActivityType)
	}
	if !state.HasBinding && bot.worldBoss != nil {
		serverNow := time.Time{}
		if event.ServerTimeKnown {
			serverNow = event.ServerTime
		}
		if window, retained := bot.worldBoss.retainedActivityWindow(serverNow); retained {
			// World Boss has no authoritative per-role run binding. Preserve the
			// accepted local reservation until EndAt while the Director evaluates
			// an overlapping candidate such as late Tong Kim.
			event.ActivityKnown = true
			event.WindowKnown = true
			event.ActivityType = ActivityWorldBoss
			event.ActivityGate = ActivityGateEventReserved
			event.Active = true
			event.Window = EventWindowSnapshot{
				ID: window.OccurrenceID, Active: true,
				StartsAt: window.ReserveAt, EndsAt: window.EndAt,
				TeamPurpose: TeamPurposeBoss,
			}
			event.PurposeKnown = true
			event.TeamPurpose = TeamPurposeBoss
		}
	}
	return event
}

func activityTypeFromProvider(activity gsactivity.ActivityID) ActivityType {
	switch activity {
	case gsactivity.ActivityWorldBoss, gsactivity.ActivityWorldBoss55,
		gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95:
		return ActivityWorldBoss
	case gsactivity.ActivityTongKim:
		return ActivityTongKim
	case gsactivity.ActivityQin:
		return ActivityQin
	case gsactivity.ActivityBachHoDuong:
		return ActivityBHD
	case gsactivity.ActivityTerritory:
		return ActivityTerritory
	case gsactivity.ActivitySiege:
		return ActivitySiege
	default:
		return ActivityNone
	}
}

func activityTeamPurpose(activity ActivityType) TeamPurpose {
	if activity == ActivityWorldBoss {
		return TeamPurposeBoss
	}
	if activity != ActivityNone {
		return TeamPurposeEvent
	}
	return TeamPurposeNone
}

func computeEnhancementMatrixSnapshot() []EnhancementMatrixRowSnapshot {
	classes := []gsenhance.EquipmentClass{
		gsenhance.ClassWeapon, gsenhance.ClassArmor, gsenhance.ClassAccessory,
	}
	rows := make([]EnhancementMatrixRowSnapshot, 0,
		len(classes)*int(gsenhance.MaxEnhanceTarget))
	for _, class := range classes {
		for target := gsenhance.MinEnhanceTarget; target <= gsenhance.MaxEnhanceTarget; target++ {
			crystals, err := gsenhance.Plan(class, target)
			if err != nil {
				continue
			}
			coverage, err := gsenhance.Coverage(class, target, crystals)
			if err != nil {
				continue
			}
			rows = append(rows, EnhancementMatrixRowSnapshot{
				Class: class, Target: target, Crystals: crystals,
				MaterialValue: coverage.MaterialValue, RequiredValue: coverage.RequiredValue,
				Percent: coverage.Percent,
			})
		}
	}
	return rows
}

func extBagCapacity(detail uint16) (int, bool) {
	capacities := [...]int{0, 4, 6, 8, 10, 12, 15, 18, 20, 24}
	if int(detail) <= 0 || int(detail) >= len(capacities) {
		return 0, false
	}
	return capacities[detail], true
}

func itemStackCount(item gsitem.Item) int {
	if item.Count == 0 {
		return 1
	}
	return int(item.Count)
}

func matchesAnyTemplate(template gsitem.Template, candidates []gsitem.Template) bool {
	for _, candidate := range candidates {
		if template == candidate {
			return true
		}
	}
	return false
}

func subtractFloor(value, cost uint32) uint32 {
	if cost >= value {
		return 0
	}
	return value - cost
}

func addSaturatingUint32(value, increment uint32) uint32 {
	const maxUint32 = ^uint32(0)
	if increment > maxUint32-value {
		return maxUint32
	}
	return value + increment
}

func kinMemberFigureName(figure uint8) string {
	switch figure {
	case 1:
		return "toc_truong"
	case 2:
		return "toc_pho"
	case 3:
		return "chinh_thuc"
	case 4:
		return "ky_danh"
	case 5:
		return "danh_du"
	default:
		return "khong"
	}
}

func withoutCharacterMeta(value CharacterSnapshot) CharacterSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutEquipmentMeta(value EquipmentSnapshot) EquipmentSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutInventoryMeta(value InventorySnapshot) InventorySnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutResourcesMeta(value ResourcesSnapshot) ResourcesSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutCraftingMeta(value CraftingSnapshot) CraftingSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutTeamMeta(value TeamSnapshot) TeamSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutKinMeta(value KinSnapshot) KinSnapshot {
	value.Meta = SnapshotMeta{}
	value.RosterMeta = SnapshotMeta{}
	return value
}

func withoutKinAllMeta(value KinSnapshot) KinSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutTongMeta(value TongSnapshot) TongSnapshot {
	value.Meta = SnapshotMeta{}
	value.BaseMeta = SnapshotMeta{}
	value.RosterMeta = SnapshotMeta{}
	return value
}

func withoutTongBaseMeta(value TongSnapshot) TongSnapshot {
	value.Meta = SnapshotMeta{}
	value.BaseMeta = SnapshotMeta{}
	return value
}

func withoutTongAllMeta(value TongSnapshot) TongSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutOrganizationMeta(value OrganizationSnapshot) OrganizationSnapshot {
	value.Meta = SnapshotMeta{}
	return value
}

func withoutEventMeta(value EventSnapshot) EventSnapshot {
	value.Meta = SnapshotMeta{}
	// Projected server time advances every bot tick; authoritative clock
	// revision and the derived period key carry the meaningful changes.
	value.ServerTime = time.Time{}
	return value
}

package botbehavior

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/adminqueue"
	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gslifeskill"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

var (
	ErrCraftBusy         = errors.New("craft controller is already active")
	ErrNoCraftRecipeData = errors.New("no usable equipment recipe data")
)

const (
	craftAdminPollInterval = 2 * time.Second
	craftAdminSyncTimeout  = 15 * time.Second
	craftResultTimeout     = 20 * time.Second
	craftInventoryTimeout  = 15 * time.Second
	craftPurchaseTimeout   = 45 * time.Second
	craftShopTimeout       = 45 * time.Second
	craftOperationTimeout  = 60 * time.Second
	// Hạ 30 -> 10 giây. Đo trên log phase9: CRAFT_RESULT_OK/CRAFT_SENT = 99,9% ở cả
	// hai phiên, tức lỗi chế đồ là ngoại lệ chứ không phải luật; giữ 30 giây chỉ làm
	// một lần trượt lẻ tốn thêm 20 giây đứng im.
	craftRetryBackoff          = 10 * time.Second
	craftRecycleMaxItems       = 256
	craftEquipmentBatchMax     = 10
	craftMaterialReserveTarget = adminqueue.MaxCraftGoodsTarget
	craftBlockStrikeLimit      = 10
)

var soulStoneTemplate = gsitem.Template{Genre: 18, Detail: 1, Particular: 205, Level: 1}

// CraftCatalog is immutable after construction and shared by every bot session.
type CraftCatalog struct {
	recipes                   map[uint16]CraftRecipe
	producers                 map[gsitem.Template][]CraftRecipe
	shopItems                 map[gsitem.Template]CraftShopItem
	craftedProducts           map[craftProductKey]struct{}
	orangeFourPercentProducts map[craftProductKey]struct{}
}

type craftProductKey struct {
	Template gsitem.Template
	Series   uint8
}

func NewCraftCatalog(recipes []CraftRecipe) *CraftCatalog {
	catalog := &CraftCatalog{
		recipes:                   make(map[uint16]CraftRecipe, len(recipes)),
		producers:                 make(map[gsitem.Template][]CraftRecipe),
		shopItems:                 make(map[gsitem.Template]CraftShopItem),
		craftedProducts:           make(map[craftProductKey]struct{}),
		orangeFourPercentProducts: make(map[craftProductKey]struct{}),
	}
	for _, recipe := range recipes {
		recipe = normalizeCraftRecipeProducts(recipe)
		if recipe.ID != 0 {
			catalog.recipes[recipe.ID] = recipe
			catalog.producers[recipe.Product] = append(catalog.producers[recipe.Product], recipe)
			for _, product := range recipeProducts(recipe) {
				if !gsitem.IsEquipGenre(product.Template.Genre) {
					continue
				}
				key := craftProductKey{Template: product.Template, Series: product.Series}
				catalog.craftedProducts[key] = struct{}{}
				if product.Rate == 4 {
					catalog.orangeFourPercentProducts[key] = struct{}{}
				}
			}
		}
	}
	return catalog
}

// GameServer ưu tiên hệ gốc của template trang bị thay cho ProduceNSeries khi
// tạo vật phẩm. Chuẩn hóa catalog giống server để chọn công thức và đối chiếu
// inventory không sai với các dòng recipe có Series lệch dữ liệu.
func normalizeCraftRecipeProducts(recipe CraftRecipe) CraftRecipe {
	products := recipeProducts(recipe)
	normalized := make([]CraftProduct, len(products))
	for index, product := range products {
		if gsitem.IsEquipGenre(product.Template.Genre) {
			if requirement, known := gsequip.Lookup(product.Template.Genre, product.Template.Detail,
				product.Template.Particular, product.Template.Level); known && requirement.BaseSeries != 0 {
				product.Series = requirement.BaseSeries
			}
		}
		normalized[index] = product
	}
	if len(normalized) > 0 {
		recipe.Products = normalized
		recipe.Product = normalized[0].Template
		recipe.ProductBound = normalized[0].Bound
		recipe.Series = normalized[0].Series
	}
	return recipe
}

func (c *CraftCatalog) IsCraftProduct(template gsitem.Template, series uint8) bool {
	if c == nil {
		return false
	}
	_, ok := c.craftedProducts[craftProductKey{Template: template, Series: series}]
	return ok
}

func (c *CraftCatalog) IsOrangeFourPercentProduct(template gsitem.Template, series uint8) bool {
	if c == nil {
		return false
	}
	_, ok := c.orangeFourPercentProducts[craftProductKey{Template: template, Series: series}]
	return ok
}

// [FIX_ORANGE_4PC_DIAG 2026-09-08] OrangeFourPercentTemplateSeries trả các hệ
// mà catalog CÓ đăng ký cho đúng template này, bỏ qua hệ của món trong túi.
//
// Vì sao cần: vận hành báo "Zamasu có đồ 4% chế được mà không thấy thay", còn
// log chỉ có `reason=not_f8_orange_4_percent` — không phân biệt được hai khả
// năng hoàn toàn khác nhau: (a) món đó thật sự không phải sản phẩm 4%, hay
// (b) đúng template 4% nhưng KHÓA TRA CỨU lệch ở vế Series. Khoá là cặp
// (Template, Series), nên chỉ cần server trả Series khác với Series ghi trong
// công thức là món hợp lệ bị gạch âm thầm.
//
// Trả về danh sách để dòng log tự nói ra sự lệch, thay vì phải đoán ở vòng sau.
func (c *CraftCatalog) OrangeFourPercentTemplateSeries(template gsitem.Template) []uint8 {
	if c == nil {
		return nil
	}
	var found []uint8
	for key := range c.orangeFourPercentProducts {
		if key.Template == template {
			found = append(found, key.Series)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i] < found[j] })
	return found
}

// CraftShopItem is one exact goods-table entry and its zero-based position in
// the corresponding material shop.
type CraftShopItem struct {
	Template gsitem.Template
	ShopID   int
	BuyIndex int
	GoodsID  int
	Price    uint64
	Series   uint8
	Bound    bool
}

// CraftMaterial describes one material requirement loaded from recipe data.
type CraftMaterial struct {
	Template       gsitem.Template
	Series         uint8
	Count          int
	RequireBound   bool
	RequireUnbound bool
}

// CraftProduct is one weighted ProduceN branch of an F8 recipe.
type CraftProduct struct {
	Template gsitem.Template
	Lucky    uint8
	Series   uint8
	Bind     uint8
	Bound    bool
	Rate     uint8
}

// CraftRecipe is the runtime subset of setting/lifeskill/recipe.txt and the
// corresponding item settings needed to make a safe decision.
type CraftRecipe struct {
	ID                 uint16
	SkillID            int
	RequiredSkillLevel int
	GatherCost         uint32
	MakeCost           uint32
	Product            gsitem.Template
	ProductBound       bool
	Products           []CraftProduct
	RequiredLevel      uint8
	Faction            uint8
	Series             uint8
	WeaponCategory     uint8
	Materials          []CraftMaterial
	SoulStoneCount     int
}

type craftGoalKind uint8

const (
	craftGoalEquipment craftGoalKind = iota + 1
	craftGoalFutureEquipment
	craftGoalShell
)

func (kind craftGoalKind) name() string {
	switch kind {
	case craftGoalEquipment:
		return "equipment"
	case craftGoalFutureEquipment:
		return "future_equipment"
	case craftGoalShell:
		return "shell"
	default:
		return "none"
	}
}

type craftGoal struct {
	kind       craftGoalKind
	recipeID   uint16
	remaining  int
	attempts   int
	exhaustive bool
}

type craftPlanFingerprint struct {
	inventoryRevision uint64
	resourceRevision  uint64
	craftRevision     uint64
	level             uint8
	faction           uint8
	route             uint8
	sex               uint8
	gatherPoint       uint32
	makePoint         uint32
	hasLevel          bool
	hasGatherPoint    bool
	hasMakePoint      bool
}

type craftWait uint8

const (
	craftWaitNone craftWait = iota
	craftWaitSkill
	craftWaitMaterialDependency
	craftWaitResult
	craftWaitInventory
	craftWaitBackoff
	craftWaitRecycleStation
	craftWaitRecycleReceipt
)

func (wait craftWait) name() string {
	switch wait {
	case craftWaitSkill:
		return "skill_receipt"
	case craftWaitMaterialDependency:
		return "material_batch_dependency"
	case craftWaitResult:
		return "craft_result"
	case craftWaitInventory:
		return "inventory_sync"
	case craftWaitBackoff:
		return "backoff"
	case craftWaitRecycleStation:
		return "recycle_station"
	case craftWaitRecycleReceipt:
		return "recycle_receipt"
	default:
		return "none"
	}
}

type craftActionKind uint8

const (
	craftActionNone craftActionKind = iota
	craftActionBuy
	craftActionRecipe
)

type craftAction struct {
	kind     craftActionKind
	shop     CraftShopItem
	material CraftMaterial
	count    int
	recipe   CraftRecipe
}

type craftMaterialTarget struct {
	ShopItem CraftShopItem
	Material CraftMaterial
	Target   int
}

type craftMaterialBatch struct {
	Items       []adminqueue.CraftGoodsTarget
	Targets     []craftMaterialTarget
	Fingerprint craftPlanFingerprint
}

// CraftController plans and executes one explicitly queued crafting goal.
// Recipe data is injected because the repository does not currently contain
// the deployed recipe table.
type CraftController struct {
	log            *botlog.Logger
	send           Sender
	character      *gschar.Tracker
	inventory      *gsitem.Inventory
	operations     AdminOperations
	role           string
	arbiter        *ItemOperationArbiter
	limiter        *OperationLimiter
	shopTrigger    CraftShopTrigger
	world          *gsworld.World
	mover          *Mover
	moneyBankSpots map[int32][]mapdata.Point
	stationReady   bool
	acquired       bool

	catalog      *CraftCatalog
	recipes      map[uint16]CraftRecipe
	skillLevels  map[int]int
	knownRecipes map[uint16]bool
	// snapshotRevision advances when authoritative skill/recipe state changes.
	// ServerSnapshotBuilder uses it to avoid re-planning the immutable catalog
	// on every bot tick.
	snapshotRevision uint64

	// [FIX_CRAFT_SNAPSHOT_PER_RECIPE 2026-09-04] Ảnh chụp túi đồ dùng chung cho
	// mọi phép xét công thức, làm mới theo revision của Inventory chứ không theo
	// nhịp gọi. Xem cachedItems bên dưới để biết số đo bắt buộc phải có ô nhớ này.
	items         []gsitem.Item
	itemsRevision uint64
	itemsLoaded   bool

	goal               *craftGoal
	selected           CraftRecipe
	hasSelected        bool
	waiting            craftWait
	waitSince          time.Time
	waitSkillID        int
	waitSkillLevel     int
	waitSkillRecipe    uint16
	waitRecipeID       uint16
	waitFinal          bool
	waitProducts       []CraftProduct
	waitBaselines      []int
	waitBaselineIDs    map[uint32]struct{}
	waitRequestID      string
	waitConfirmed      time.Time
	waitPollAt         time.Time
	waitLogged         bool
	materialNeed       craftMaterialBatch
	materialEligibleAt time.Time
	materialRevision   uint64

	blockedReason string
	blockedAt     time.Time
	blockStrikes  int
	// idleSince là lúc trạng thái quan sát được của chuỗi chế đồ đứng yên lần
	// gần nhất. Xem craftNoProgressTimeout.
	idleSince    time.Time
	nextActionAt time.Time
	actionRetry  time.Duration

	autoEquipmentCount    int
	autoShellCount        int
	autoShellRecipeID     uint16
	lastFailureKind       craftGoalKind
	lastFailureReason     string
	batchAttemptsLeft     int
	noCandidateKind       craftGoalKind
	noCandidateReason     string
	noCandidateUntil      time.Time
	noCandidateFence      craftPlanFingerprint
	equipmentRepeatCursor int

	recycleIDs             []uint32
	recycleIndex           int
	recycleBatchIDs        []uint32
	recycleStoneBefore     int
	recycleAfterGoal       bool
	recycleStationMapID    int32
	recycleStationMapIndex int32
	recycleNPCPoint        mapdata.Point
	recycleStandPoint      mapdata.Point
	recycleReservation     craftStationCellKey
	recycleHasReservation  bool
	recycleStationToken    uint64
	recycleNextMovementAt  time.Time
}

type craftReadiness struct {
	ready      bool
	needsDaily bool
	reason     string
	recipe     CraftRecipe
}

func NewCraftController(log *botlog.Logger, send Sender, character *gschar.Tracker,
	inventory *gsitem.Inventory, operations AdminOperations, role string,
	catalog *CraftCatalog, arbiter *ItemOperationArbiter,
	limiter *OperationLimiter, shopTrigger CraftShopTrigger, world *gsworld.World,
	mover *Mover, moneyBankSpots map[int32][]mapdata.Point) *CraftController {
	var recipes map[uint16]CraftRecipe
	if catalog != nil {
		recipes = catalog.recipes
	}
	if stationTrigger, ok := shopTrigger.(craftStationTrigger); ok {
		stationTrigger.SetOwner(role)
	}
	return &CraftController{
		log:                 log,
		send:                send,
		character:           character,
		inventory:           inventory,
		operations:          operations,
		role:                role,
		arbiter:             arbiter,
		limiter:             limiter,
		shopTrigger:         shopTrigger,
		world:               world,
		mover:               mover,
		moneyBankSpots:      moneyBankSpots,
		catalog:             catalog,
		recipes:             recipes,
		skillLevels:         make(map[int]int),
		knownRecipes:        make(map[uint16]bool),
		actionRetry:         craftActionRetryDelay(role),
		recycleStationToken: nextCraftStationOwner(),
	}
}

func craftActionRetryDelay(role string) time.Duration {
	var spread uint32
	for index := range role {
		spread = spread*33 + uint32(role[index])
	}
	return 200*time.Millisecond + time.Duration(spread%800)*time.Millisecond
}

// QueueEquipment selects the strongest known recipe compatible with the
// character's current level, faction and elemental series.
func (c *CraftController) QueueEquipment(count int) error {
	return c.queueEquipment(count, false)
}

func (c *CraftController) queueEquipmentExhaustive(count int) error {
	return c.queueEquipment(count, true)
}

func (c *CraftController) queueEquipment(count int, exhaustive bool) error {
	if c == nil || count < 1 {
		return fmt.Errorf("craft count must be positive")
	}
	if c.busy() {
		return ErrCraftBusy
	}
	if len(c.recipes) == 0 {
		return ErrNoCraftRecipeData
	}
	c.goal = &craftGoal{kind: craftGoalEquipment, remaining: count, exhaustive: exhaustive}
	c.hasSelected = false
	c.batchAttemptsLeft = 0
	return nil
}

func (c *CraftController) QueueFutureEquipment(count int) error {
	if c == nil || count < 1 {
		return fmt.Errorf("future craft count must be positive")
	}
	if c.busy() {
		return ErrCraftBusy
	}
	if len(c.recipes) == 0 {
		return ErrNoCraftRecipeData
	}
	c.goal = &craftGoal{kind: craftGoalFutureEquipment, remaining: count}
	c.hasSelected = false
	c.batchAttemptsLeft = 0
	return nil
}

// QueueShell queues one verified shell recipe. Unknown recipes fail closed so
// the bot never guesses skill, point, or material requirements.
func (c *CraftController) QueueShell(recipeID uint16, count int) error {
	if c == nil || count < 1 {
		return fmt.Errorf("craft count must be positive")
	}
	if !isShellRecipe(recipeID) {
		return fmt.Errorf("recipe %d is not a shell recipe", recipeID)
	}
	if c.busy() {
		return ErrCraftBusy
	}
	if _, ok := c.recipes[recipeID]; !ok {
		return fmt.Errorf("shell recipe %d is unavailable: %w", recipeID, ErrNoCraftRecipeData)
	}
	c.goal = &craftGoal{kind: craftGoalShell, recipeID: recipeID, remaining: count}
	c.hasSelected = false
	return nil
}

// QueueAutomatic schedules at most one equipment batch followed by one shell
// batch. A shell recipe is mandatory because the active table has five equal
// soul-stone recipes tied to different processing skills.
func (c *CraftController) QueueAutomatic(equipmentCount int, shellRecipeID uint16, shellCount int) error {
	if c == nil || equipmentCount < 0 || shellCount < 0 || equipmentCount+shellCount == 0 {
		return fmt.Errorf("automatic craft count must be positive")
	}
	if len(c.recipes) == 0 {
		return ErrNoCraftRecipeData
	}
	if shellCount > 0 {
		if !isSoulStoneShellRecipe(shellRecipeID) {
			return fmt.Errorf("recipe %d does not craft shells from soul stones", shellRecipeID)
		}
		if _, ok := c.recipes[shellRecipeID]; !ok {
			return fmt.Errorf("shell recipe %d is unavailable: %w", shellRecipeID, ErrNoCraftRecipeData)
		}
	}
	if c.busy() {
		return ErrCraftBusy
	}
	c.autoEquipmentCount = equipmentCount
	c.autoShellCount = shellCount
	c.autoShellRecipeID = shellRecipeID
	return nil
}

func isShellRecipe(recipeID uint16) bool {
	return recipeID >= 1557 && recipeID <= 1566 || recipeID >= 1577 && recipeID <= 1586
}

func isSoulStoneShellRecipe(recipeID uint16) bool {
	return recipeID >= 1557 && recipeID <= 1561
}

// preferredShellRecipe chooses from the verified shell recipes using the
// character's authoritative recipe and life-skill snapshots. Lower IDs are a
// stable tie-breaker because the five recipes have equivalent costs and skill.
func (c *CraftController) preferredShellRecipe() (CraftRecipe, bool) {
	if c == nil {
		return CraftRecipe{}, false
	}
	var selected CraftRecipe
	selectedScore := -1
	selectedSkill := -1
	for recipeID := uint16(1557); recipeID <= 1561; recipeID++ {
		recipe, ok := c.recipes[recipeID]
		if !ok || !isSoulStoneShellRecipe(recipe.ID) {
			continue
		}
		skillLevel := c.skillLevels[recipe.SkillID]
		score := 0
		if recipe.RequiredSkillLevel <= 0 || skillLevel >= recipe.RequiredSkillLevel {
			score = 1
		}
		if c.knownRecipes[recipe.ID] {
			score = 2
		}
		if selected.ID == 0 || score > selectedScore ||
			score == selectedScore && skillLevel > selectedSkill ||
			score == selectedScore && skillLevel == selectedSkill && recipe.ID < selected.ID {
			selected = recipe
			selectedScore = score
			selectedSkill = skillLevel
		}
	}
	return selected, selected.ID != 0
}

// Active reports whether craft currently owns the item workflow. Transaction
// waits remain exclusive; only a pre-transaction retry backoff yields.
func (c *CraftController) Active() bool {
	return c != nil && c.busy() && c.waiting != craftWaitBackoff &&
		c.waiting != craftWaitMaterialDependency
}

// InFlight remains true only while an already-issued craft-side request must
// be reconciled. It lets the bot finish a transaction if the map changes,
// without starting the next recipe outside a city or newbie village.
func (c *CraftController) InFlight() bool {
	if c == nil {
		return false
	}
	switch c.waiting {
	case craftWaitSkill, craftWaitResult:
		return true
	case craftWaitRecycleReceipt:
		return c.waitConfirmed.IsZero()
	default:
		return false
	}
}

func (c *CraftController) AwaitingSnapshot() bool {
	if c == nil {
		return false
	}
	return c.waiting == craftWaitInventory ||
		c.waiting == craftWaitRecycleReceipt && !c.waitConfirmed.IsZero()
}

func (c *CraftController) busy() bool {
	return c != nil && (c.goal != nil || c.autoEquipmentCount > 0 || c.autoShellCount > 0)
}

func (c *CraftController) Busy() bool { return c.busy() }

// GoalKind identifies which scheduler task owns the controller's current or
// queued automatic work. Callers must not treat an unrelated craft goal as
// progress for their own task.
func (c *CraftController) GoalKind() craftGoalKind {
	if c == nil {
		return 0
	}
	if c.goal != nil {
		return c.goal.kind
	}
	if c.autoEquipmentCount > 0 {
		return craftGoalEquipment
	}
	if c.autoShellCount > 0 {
		return craftGoalShell
	}
	return 0
}

func (c *CraftController) HasGoal(kind craftGoalKind) bool {
	return kind != 0 && c.GoalKind() == kind
}

func (c *CraftController) BackoffUntil(now time.Time) (time.Time, bool) {
	if c == nil || c.waiting != craftWaitBackoff {
		return time.Time{}, false
	}
	next := c.waitSince.Add(craftRetryBackoff)
	if !now.Before(next) {
		return time.Time{}, false
	}
	return next, true
}

// NoCandidateBackoff prevents an unchanged equipment plan from being queued
// hundreds of times per minute. Any authoritative planning input clears it.
func (c *CraftController) NoCandidateBackoff(kind craftGoalKind,
	now time.Time) (time.Time, string, bool) {
	if c == nil || kind == 0 || c.noCandidateKind != kind || c.noCandidateReason == "" {
		return time.Time{}, "", false
	}
	if c.noCandidateFence != c.planFingerprint() || !now.Before(c.noCandidateUntil) {
		c.clearNoCandidateBackoff()
		return time.Time{}, "", false
	}
	return c.noCandidateUntil, c.noCandidateReason, true
}

func (c *CraftController) TakeFailure(kind craftGoalKind) (string, bool) {
	if c == nil || kind == 0 || c.lastFailureKind != kind || c.lastFailureReason == "" {
		return "", false
	}
	reason := c.lastFailureReason
	c.lastFailureKind = 0
	c.lastFailureReason = ""
	return reason, true
}

func (c *CraftController) WaitingForMaterials() bool {
	return c != nil && c.waiting == craftWaitMaterialDependency && len(c.materialNeed.Items) > 0
}

func (c *CraftController) MaterialRequirement() (craftMaterialBatch, time.Time, bool) {
	if !c.WaitingForMaterials() {
		return craftMaterialBatch{}, time.Time{}, false
	}
	batch := c.materialNeed
	batch.Items = append([]adminqueue.CraftGoodsTarget(nil), batch.Items...)
	batch.Targets = append([]craftMaterialTarget(nil), batch.Targets...)
	return batch, c.materialEligibleAt, true
}

func (c *CraftController) MaterialTargetsSatisfied() bool {
	if !c.WaitingForMaterials() || c.inventory == nil {
		return false
	}
	snapshot := c.inventory.Snapshot()
	for _, target := range c.materialNeed.Targets {
		if countCraftMaterial(snapshot, target.Material) < target.Target {
			return false
		}
	}
	return true
}

func (c *CraftController) ResolveMaterialRequirement(now time.Time) bool {
	if !c.MaterialTargetsSatisfied() {
		return false
	}
	c.event("CRAFT_MATERIAL_BATCH_SYNCED", "kinds", len(c.materialNeed.Items),
		"inventory_revision", c.inventory.Revision())
	c.materialNeed = craftMaterialBatch{}
	c.materialEligibleAt = time.Time{}
	c.materialRevision = 0
	c.clearWait("material_batch_confirmed")
	c.nextActionAt = time.Time{}
	return true
}

func (c *CraftController) craftPointRequirement(recipe CraftRecipe) (gather, make uint64, ok bool) {
	if c == nil || c.inventory == nil {
		return 0, 0, false
	}
	gather, make, _, ok = c.estimateCraftDependencies(recipe, 1, c.inventory.Snapshot())
	return gather, make, ok
}

func (c *CraftController) equipmentReadiness(dailyBonus uint32) craftReadiness {
	return c.equipmentReadinessMode(dailyBonus, false)
}

func (c *CraftController) equipmentReadinessExhaustive(dailyBonus uint32) craftReadiness {
	return c.equipmentReadinessMode(dailyBonus, true)
}

func (c *CraftController) equipmentReadinessMode(dailyBonus uint32, exhaustive bool) craftReadiness {
	if c == nil || c.character == nil || c.inventory == nil || len(c.recipes) == 0 {
		return craftReadiness{reason: "craft_unavailable"}
	}
	state := c.character.State()
	if !state.HasLevel || state.Faction == 0 || state.Route == 0 {
		return craftReadiness{reason: "character_requirements_unknown"}
	}
	if !state.HasGatherPoint || !state.HasMakePoint {
		return craftReadiness{reason: "life_points_unknown"}
	}
	if exhaustive {
		return c.exhaustiveEquipmentReadiness(state, dailyBonus, false)
	}
	recipe, ok := c.bestEquipmentRecipe(state)
	if !ok {
		return craftReadiness{reason: "no_matching_equipment_recipe"}
	}
	return c.equipmentRecipeReadiness(state, recipe, dailyBonus)
}

func (c *CraftController) equipmentRecipeReadiness(state gschar.State, recipe CraftRecipe,
	dailyBonus uint32) craftReadiness {
	recipeKnown := c.knownRecipes[recipe.ID]
	if recipe.RequiredSkillLevel > 0 && c.skillLevels[recipe.SkillID] < recipe.RequiredSkillLevel &&
		c.operations == nil {
		return craftReadiness{reason: "life_skill_admin_unavailable", recipe: recipe}
	}
	if _, _, _, err := c.nextMaterialBatch(recipe); err != nil {
		return craftReadiness{reason: err.Error(), recipe: recipe}
	}
	requiredGather, requiredMake, ok := c.craftPointRequirement(recipe)
	if !ok {
		return craftReadiness{reason: "craft_dependency_plan_unavailable", recipe: recipe}
	}
	readyNow := uint64(state.GatherPoint) >= requiredGather && uint64(state.MakePoint) >= requiredMake
	projectedGather := uint64(state.GatherPoint) + uint64(dailyBonus)
	projectedMake := uint64(state.MakePoint) + uint64(dailyBonus)
	readyAfterDaily := dailyBonus > 0 && projectedGather >= requiredGather && projectedMake >= requiredMake
	if !recipeKnown && (readyNow || readyAfterDaily) {
		return craftReadiness{reason: "recipe_not_known", recipe: recipe}
	}
	if readyNow {
		return craftReadiness{ready: true, recipe: recipe}
	}
	if readyAfterDaily {
		return craftReadiness{needsDaily: true, reason: "daily_resource_required", recipe: recipe}
	}
	return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
}

// exhaustiveEquipmentReadiness checks the strongest current recipe for every
// combat slot. One expensive slot must not end the craft stage while another
// slot can still consume the remaining life-skill points.
func (c *CraftController) exhaustiveEquipmentReadiness(state gschar.State, dailyBonus uint32,
	advance bool) craftReadiness {
	recipes := c.exhaustiveEquipmentRecipes(state)
	if len(recipes) == 0 {
		return craftReadiness{reason: "no_matching_equipment_recipe"}
	}
	start := c.equipmentRepeatCursor % len(recipes)
	var learnable craftReadiness
	var projected craftReadiness
	var terminal craftReadiness
	var fallback craftReadiness
	for offset := 0; offset < len(recipes); offset++ {
		index := (start + offset) % len(recipes)
		readiness := c.equipmentRecipeReadiness(state, recipes[index], dailyBonus)
		if readiness.ready {
			if advance {
				c.equipmentRepeatCursor = (index + 1) % len(recipes)
			}
			return readiness
		}
		if fallback.reason == "" {
			fallback = readiness
		}
		if learnable.reason == "" && readiness.reason == "recipe_not_known" && c.operations != nil {
			learnable = readiness
		}
		if projected.reason == "" && readiness.needsDaily {
			projected = readiness
		}
		if terminal.reason == "" && readiness.reason == "life_points_insufficient" {
			terminal = readiness
		}
	}
	if learnable.reason != "" {
		return learnable
	}
	if projected.reason != "" {
		return projected
	}
	if terminal.reason != "" {
		return terminal
	}
	if fallback.reason != "" {
		return fallback
	}
	return craftReadiness{reason: "no_executable_equipment_recipe"}
}

func (c *CraftController) shellReadiness(recipeID uint16) craftReadiness {
	return c.shellReadinessWithDaily(recipeID, 0)
}

func (c *CraftController) shellReadinessWithDaily(recipeID uint16, dailyBonus uint32) craftReadiness {
	if c == nil || c.character == nil || c.inventory == nil {
		return craftReadiness{reason: "craft_unavailable"}
	}
	recipe, ok := c.recipes[recipeID]
	if !ok || !isSoulStoneShellRecipe(recipeID) {
		return craftReadiness{reason: "shell_recipe_data_missing"}
	}
	state := c.character.State()
	if !state.HasGatherPoint || !state.HasMakePoint {
		return craftReadiness{reason: "life_points_unknown", recipe: recipe}
	}
	if !c.knownRecipes[recipe.ID] {
		return craftReadiness{reason: "recipe_not_known", recipe: recipe}
	}
	if recipe.RequiredSkillLevel > 0 && c.skillLevels[recipe.SkillID] < recipe.RequiredSkillLevel &&
		c.operations == nil {
		return craftReadiness{reason: "life_skill_admin_unavailable", recipe: recipe}
	}
	if _, _, _, err := c.nextMaterialBatch(recipe); err != nil {
		return craftReadiness{reason: err.Error(), recipe: recipe}
	}
	requiredGather, requiredMake, ok := c.craftPointRequirement(recipe)
	if !ok {
		return craftReadiness{reason: "craft_dependency_plan_unavailable", recipe: recipe}
	}
	if uint64(state.GatherPoint) >= requiredGather && uint64(state.MakePoint) >= requiredMake {
		return craftReadiness{ready: true, recipe: recipe}
	}
	if dailyBonus > 0 && uint64(state.GatherPoint)+uint64(dailyBonus) >= requiredGather &&
		uint64(state.MakePoint)+uint64(dailyBonus) >= requiredMake {
		return craftReadiness{needsDaily: true, reason: "daily_resource_required", recipe: recipe}
	}
	return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
}

// Handle records life-skill state and consumes the product result belonging to
// the current request.
func (c *CraftController) Handle(packet gsprotocol.Packet, now time.Time) bool {
	if c == nil {
		return false
	}
	if packet.Protocol != gslifeskill.ProtocolExtend {
		return false
	}
	event, ok := gslifeskill.ParseExtend(packet.Payload)
	if !ok {
		return false
	}
	switch event.Type {
	case gslifeskill.EventAddSkill, gslifeskill.EventSetSkillLevel:
		c.skillLevels[int(event.SkillID)] = int(event.Level)
		c.snapshotRevision++
	case gslifeskill.EventDeleteSkill:
		delete(c.skillLevels, int(event.SkillID))
		c.snapshotRevision++
	case gslifeskill.EventAddRecipe:
		c.knownRecipes[uint16(event.RecipeID)] = true
		c.snapshotRevision++
	case gslifeskill.EventDeleteRecipe:
		delete(c.knownRecipes, uint16(event.RecipeID))
		c.snapshotRevision++
	case gslifeskill.EventProductResult:
		if c.waiting != craftWaitResult || uint16(event.RecipeID) != c.waitRecipeID {
			break
		}
		if event.Result > 0 {
			c.setWait(now, craftWaitInventory, "craft_result_confirmed")
			c.waitLogged = false
			c.event("CRAFT_RESULT_OK", "recipe", event.RecipeID,
				"outputs", len(c.waitProducts), "material_step", !c.waitFinal)
			if product, ready := c.completedRecipeProduct(c.inventory.Snapshot()); ready {
				c.completeRecipe(product, false, now)
			}
		} else {
			c.event("CRAFT_REJECTED", "recipe", event.RecipeID, "result", event.Result)
			c.abort(now, "recipe_rejected")
		}
	}
	return true
}

// Tick advances at most one external request or one recipe packet.
// craftNoProgressTimeout là khoảng thời gian một chuỗi chế đồ được phép KHÔNG
// đổi bất kỳ trạng thái quan sát được nào trước khi bị coi là đứng.
//
// Vì sao phải có: một nửa số nhánh `return false` trong tickOnce là IM LẶNG —
// không sự kiện, không backoff, không đổi trạng thái. Bộ điều phối thì vẫn thấy
// crafter Busy() nên vẫn trả READY mỗi 500 ms, rồi bước chạy trả WAITING_RECEIPT
// vì Active() đúng. Kết quả là vòng quay nóng 2 Hz GIỮ NGUYÊN làn vật phẩm.
//
// Đo trên soak 25/08: Raiden (char_id=f9e4143a4ed5) quay đúng cặp
// craft_controller_step_due -> craft_current_equipment_step_pending suốt 17,5
// phút với "wait=0 remaining=1 recipe=928 request=" không đổi một chữ, 6.032
// TASK_STATE_CHANGE sau mốc 13:13, làn vật phẩm không bao giờ nhả nên
// ENHANCE_EQUIPMENT và cả FORGE không bao giờ tới lượt. Nhân vật đứng chết ở
// tạp hoá Thành Đô Phủ.
//
// Đo bằng THỜI GIAN chứ không bằng số lần gọi: Tick được gọi từ hai nơi có nhịp
// khác hẳn nhau — bước của task (500 ms) và vòng giữ-yên-cho-vật-phẩm trong
// bot.go chạy theo khung hình. Đếm số lần gọi thì cùng một ngưỡng có nghĩa là
// hai mươi giây ở nơi này và hai giây ở nơi kia.
//
// Ba mươi giây rộng hơn mọi khoảng nghỉ hợp lệ của nhánh KHÔNG chờ biên nhận
// (những nhánh có chờ đã bị loại ở craftIdleWatchApplies), và vẫn ngắn hơn
// nhiều so với việc đứng chết cả phiên. Hết ngưỡng thì đi qua block() — tức có
// backoff 10 giây, có sự kiện, và sau craftBlockStrikeLimit lần thì abort() nhả
// làn vật phẩm.
const craftNoProgressTimeout = 30 * time.Second

// craftProgressFingerprint là toàn bộ trạng thái quan sát được của một lượt chế
// đồ. Bất kỳ tiến triển thật nào cũng đổi ít nhất một trường.
//
// nextActionAt CỐ Ý không nằm trong này: nhánh giới hạn gói đẩy nó lên
// now+500ms mỗi lần gọi, nên tính nó vào thì bộ dò đứng máy không bao giờ bắt
// được đúng cái vòng lặp nó sinh ra.
type craftProgressFingerprint struct {
	waiting           craftWait
	goalKind          craftGoalKind
	goalRemaining     int
	goalAttempts      int
	hasSelected       bool
	selectedRecipe    uint16
	batchAttemptsLeft int
	recycleIndex      int
	recycleCount      int
	waitRequestID     string
	stationReady      bool
	blockStrikes      int
	inventoryRevision uint64
}

func (c *CraftController) progressFingerprint() craftProgressFingerprint {
	fingerprint := craftProgressFingerprint{
		waiting:           c.waiting,
		hasSelected:       c.hasSelected,
		batchAttemptsLeft: c.batchAttemptsLeft,
		recycleIndex:      c.recycleIndex,
		recycleCount:      len(c.recycleIDs),
		waitRequestID:     c.waitRequestID,
		stationReady:      c.stationReady,
		blockStrikes:      c.blockStrikes,
	}
	if c.hasSelected {
		fingerprint.selectedRecipe = c.selected.ID
	}
	if c.goal != nil {
		fingerprint.goalKind = c.goal.kind
		fingerprint.goalRemaining = c.goal.remaining
		fingerprint.goalAttempts = c.goal.attempts
	}
	if c.inventory != nil {
		fingerprint.inventoryRevision = c.inventory.Revision()
	}
	return fingerprint
}

// craftIdleWatchApplies cho biết bộ dò đứng máy có được phép chạy ở nhịp này
// không.
//
// Chỉ canh chừng đúng cái vòng lặp IM LẶNG: crafter đang bận, KHÔNG chờ biên
// nhận hay quầy hay nguyên liệu (mọi giá trị waiting khác craftWaitNone đều đã
// có hạn chót riêng và sự kiện riêng), và cũng không đang đi bộ. Đi bộ tới quầy
// đổi vị trí chứ không đổi trạng thái crafter, mà bộ điều phối đã trả
// craft_*_station_pending cho nó rồi.
func (c *CraftController) craftIdleWatchApplies() bool {
	return c.busy() && c.waiting == craftWaitNone &&
		(c.mover == nil || !c.mover.Busy())
}

// Tick chạy một nhịp của chuỗi chế đồ và canh chừng chính nó: nếu trạng thái
// quan sát được đứng yên quá craftNoProgressTimeout thì chuyển sang backoff có
// sự kiện thay vì quay nóng im lặng.
func (c *CraftController) Tick(now time.Time) bool {
	if c == nil {
		return false
	}
	before := c.progressFingerprint()
	acted := c.tickOnce(now)
	if !c.craftIdleWatchApplies() || c.progressFingerprint() != before {
		c.idleSince = time.Time{}
		return acted
	}
	if c.idleSince.IsZero() {
		c.idleSince = now
		return acted
	}
	idleFor := now.Sub(c.idleSince)
	if idleFor < craftNoProgressTimeout {
		return acted
	}
	c.idleSince = time.Time{}
	c.event("CRAFT_NO_PROGRESS", "goal", c.GoalKind(),
		"recipe", before.selectedRecipe, "remaining", before.goalRemaining,
		"batch_left", before.batchAttemptsLeft, "station_ready", before.stationReady,
		"recycle_index", before.recycleIndex, "recycle_count", before.recycleCount,
		"idle_seconds", int(idleFor.Seconds()))
	c.block(now, "craft_no_progress")
	return true
}

func (c *CraftController) tickOnce(now time.Time) bool {
	if !c.busy() || c.send == nil || c.character == nil || c.inventory == nil {
		return false
	}
	if c.waiting != craftWaitNone {
		return c.reconcileWait(now)
	}
	if c.goal == nil {
		if !c.queueNextAutomatic() {
			return false
		}
	}
	if !c.nextActionAt.IsZero() && now.Before(c.nextActionAt) {
		return false
	}
	if c.shopTrigger == nil {
		c.block(now, "craft_station_unavailable")
		return false
	}
	if !c.hasSelected {
		if !c.selectRecipe(now) {
			return false
		}
	}
	if c.goal != nil && (c.goal.kind == craftGoalEquipment || c.goal.kind == craftGoalFutureEquipment) {
		future := c.goal.kind == craftGoalFutureEquipment
		if !c.goal.exhaustive && c.hasPreparedEquipmentSlot(c.selected, c.character.State(), future) {
			c.event("CRAFT_PLAN_INVALIDATED", "reason", "equipment_slot_already_prepared",
				"recipe", c.selected.ID, "goal", c.goal.kind)
			c.hasSelected = false
			c.selected = CraftRecipe{}
			if !c.selectRecipe(now) {
				return false
			}
		}
	}
	recipe := c.selected
	batch, nextRecipe, found, err := c.nextMaterialBatch(recipe)
	if err != nil {
		c.block(now, err.Error())
		return true
	}
	station, stationReady, err := c.ensureCraftStation(now)
	if err != nil {
		c.block(now, err.Error())
		return false
	}
	if !stationReady {
		c.stationReady = false
		return false
	}
	// Inventory can change while walking. Re-plan before taking the item lease;
	// a newly required purchase may need a different capable vendor.
	batch, nextRecipe, found, err = c.nextMaterialBatch(recipe)
	if err != nil {
		c.block(now, err.Error())
		return true
	}
	station, stationReady, err = c.ensureCraftStation(now)
	if err != nil {
		c.block(now, err.Error())
		return false
	}
	if !stationReady {
		c.stationReady = false
		return false
	}
	if !c.stationReady {
		c.stationReady = true
		c.event("CRAFT_STATION_READY",
			"template", station.TemplateID,
			"station", station.Name,
			"npc_id", station.NPCID,
			"map_id", station.MapID,
			"map_index", station.MapIndex,
			"npc_x", station.NPCPoint.X,
			"npc_y", station.NPCPoint.Y,
			"stand_x", station.StandPoint.X,
			"stand_y", station.StandPoint.Y,
			"visual_only", station.VisualOnly)
	}
	if !c.acquire(now) {
		return false
	}
	if !c.ensureRecipeReady(recipe, now) {
		return true
	}
	if c.goal != nil &&
		(c.goal.kind == craftGoalEquipment || c.goal.kind == craftGoalFutureEquipment) &&
		!c.ensureEquipmentCraftBatch(recipe, now) {
		return true
	}
	if found {
		if len(batch.Items) > 0 {
			c.publishMaterialRequirement(batch, now)
		} else if nextRecipe != nil && c.ensureRecipeReady(*nextRecipe, now) {
			c.executeRecipe(*nextRecipe, false, now)
		}
		return true
	}
	c.executeRecipe(recipe, true, now)
	return true
}

func (c *CraftController) ensureCraftStation(now time.Time) (craftStationSelection, bool, error) {
	if trigger, ok := c.shopTrigger.(craftStationTrigger); ok {
		ready, err := trigger.EnsureMaterialNearby(now)
		return trigger.CurrentStation(), ready, err
	}
	ready, err := c.shopTrigger.EnsureMaterialNearby(now)
	return craftStationSelection{
		TemplateID: materialVendorTemplateID,
		Name:       "legacy_material_vendor",
		VisualOnly: true,
	}, ready, err
}

func (c *CraftController) ensureRecipeReady(recipe CraftRecipe, now time.Time) bool {
	state := c.character.State()
	if recipe.RequiredSkillLevel > 0 && recipe.SkillID > 0 {
		current := c.skillLevels[recipe.SkillID]
		if current < recipe.RequiredSkillLevel || !c.knownRecipes[recipe.ID] {
			if c.operations == nil {
				c.block(now, "life_skill_admin_unavailable")
				return false
			}
			if !c.allowAction(now) {
				return false
			}
			requestID, err := c.operations.RequestLifeSkillRecipe(c.role, recipe.ID, now)
			if err != nil {
				c.error("CRAFT_SKILL_REQUEST_FAIL", err, "recipe", recipe.ID,
					"skill", recipe.SkillID, "target", recipe.RequiredSkillLevel)
				c.abort(now, "life_skill_request_failed")
				return false
			}
			c.setWait(now, craftWaitSkill, "life_skill_request_sent")
			c.waitSkillID = recipe.SkillID
			c.waitSkillLevel = recipe.RequiredSkillLevel
			c.waitSkillRecipe = recipe.ID
			c.waitRequestID = requestID
			c.waitPollAt = now.Add(craftAdminPollInterval)
			c.event("CRAFT_SKILL_REQUESTED", "recipe", recipe.ID, "skill", recipe.SkillID,
				"target", recipe.RequiredSkillLevel, "request", requestID)
			return false
		}
	}
	if !c.knownRecipes[recipe.ID] {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "recipe_not_known")
		} else {
			c.block(now, "recipe_not_known")
		}
		return false
	}
	if recipe.GatherCost > 0 && !state.HasGatherPoint || recipe.MakeCost > 0 && !state.HasMakePoint {
		c.block(now, "life_points_unknown")
		return false
	}
	if state.GatherPoint < recipe.GatherCost || state.MakePoint < recipe.MakeCost {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "life_points_exhausted")
			return false
		}
		c.block(now, "life_points_insufficient")
		return false
	}
	return true
}

func (c *CraftController) executeRecipe(recipe CraftRecipe, final bool, now time.Time) {
	if !c.allowAction(now) {
		return
	}
	products := recipeProducts(recipe)
	baselines := make([]int, len(products))
	snapshot := c.inventory.Snapshot()
	c.waitBaselineIDs = snapshotItemIDs(snapshot)
	for index, product := range products {
		baseline := countCraftMaterial(snapshot, craftProductMaterial(product))
		if baseline < 0 {
			c.block(now, "craft_product_sync_incomplete")
			return
		}
		baselines[index] = baseline
	}
	if err := c.send.Send(gslifeskill.BuildDoRecipe(recipe.ID)); err != nil {
		if SendThrottled(err) {
			return
		}
		c.error("CRAFT_SEND_FAIL", err, "recipe", recipe.ID)
		c.abort(now, "recipe_send_failed")
		return
	}
	c.waitRecipeID = recipe.ID
	c.setWait(now, craftWaitResult, "recipe_sent")
	c.waitFinal = final
	c.waitProducts = append(c.waitProducts[:0], products...)
	c.waitBaselines = append(c.waitBaselines[:0], baselines...)
	expectedRate := 0
	if final && c.goal != nil &&
		(c.goal.kind == craftGoalEquipment || c.goal.kind == craftGoalFutureEquipment) {
		expectedRate = 4
	}
	c.event("CRAFT_SENT", "recipe", recipe.ID, "remaining", c.goal.remaining,
		"material_step", !final, "equip_required_rate", expectedRate)
}

func (c *CraftController) queueNextAutomatic() bool {
	if c.autoEquipmentCount > 0 {
		count := c.autoEquipmentCount
		c.autoEquipmentCount = 0
		c.goal = &craftGoal{kind: craftGoalEquipment, remaining: count}
		c.hasSelected = false
		c.batchAttemptsLeft = 0
		return true
	}
	if c.autoShellCount <= 0 {
		return false
	}
	count := c.autoShellCount
	c.autoShellCount = 0
	recipeID := c.autoShellRecipeID
	c.autoShellRecipeID = 0
	c.goal = &craftGoal{kind: craftGoalShell, recipeID: recipeID, remaining: count}
	c.hasSelected = false
	return true
}

func (c *CraftController) selectRecipe(now time.Time) bool {
	if c.goal.kind == craftGoalShell {
		recipe, ok := c.recipes[c.goal.recipeID]
		if !ok {
			c.block(now, "shell_recipe_data_missing")
			return false
		}
		c.selected = recipe
		c.hasSelected = true
		return true
	}
	state := c.character.State()
	if !state.HasLevel || state.Faction == 0 || state.Route == 0 {
		c.block(now, "character_requirements_unknown")
		return false
	}
	var selected CraftRecipe
	found := false
	reason := "no_matching_equipment_recipe"
	if c.goal.kind == craftGoalFutureEquipment {
		selected, found = c.bestFutureEquipmentRecipe(state)
		reason = "no_future_equipment_recipe"
	} else if c.goal.kind == craftGoalEquipment && c.goal.exhaustive {
		readiness := c.exhaustiveEquipmentReadiness(state, 0, true)
		selected, found = readiness.recipe, readiness.ready
		if readiness.reason != "" {
			reason = readiness.reason
		}
	} else {
		selected, found = c.bestEquipmentRecipe(state)
	}
	if !found {
		kind := c.goal.kind
		c.noCandidateKind = kind
		c.noCandidateReason = reason
		c.noCandidateUntil = now.Add(craftRetryBackoff)
		c.noCandidateFence = c.planFingerprint()
		c.event("CRAFT_NO_CANDIDATE", "reason", reason, "goal", kind,
			"retry_seconds", int(craftRetryBackoff.Seconds()))
		c.finish(false)
		return false
	}
	c.clearNoCandidateBackoff()
	c.selected = selected
	c.hasSelected = true
	c.event("CRAFT_PLANNED", "recipe", c.selected.ID, "required_level", c.selected.RequiredLevel,
		"faction", c.selected.Faction, "route", state.Route, "series", c.selected.Series,
		"detail", c.selected.Product.Detail, "particular", c.selected.Product.Particular,
		"weapon_category", c.selected.WeaponCategory, "quality_rate", 4)
	return true
}

func (c *CraftController) bestEquipmentRecipe(state gschar.State) (CraftRecipe, bool) {
	factionInfo, ok := gsfaction.Get(state.Faction)
	if !ok {
		return CraftRecipe{}, false
	}
	routeInfo, ok := factionInfo.Route(state.Route)
	if !ok || routeInfo.WeaponCategory == 0 {
		return CraftRecipe{}, false
	}
	who := characterFor(state)
	var selected CraftRecipe
	found := false
	for _, recipe := range c.recipes {
		prepared, _, valid := prepareEquipmentRecipe(recipe, state, who, routeInfo.WeaponCategory, false)
		if !valid || c.hasPreparedEquipmentSlot(prepared, state, false) {
			continue
		}
		if !found || strongerCraftRecipe(prepared, selected) {
			selected = prepared
			found = true
		}
	}
	return selected, found
}

func (c *CraftController) strongestEquipmentRecipes(state gschar.State) []CraftRecipe {
	factionInfo, ok := gsfaction.Get(state.Faction)
	if !ok {
		return nil
	}
	routeInfo, ok := factionInfo.Route(state.Route)
	if !ok || routeInfo.WeaponCategory == 0 {
		return nil
	}
	who := characterFor(state)
	bestBySlot := make(map[uint8]CraftRecipe, len(primaryEquipmentSlots))
	for _, recipe := range c.recipes {
		prepared, slot, valid := prepareEquipmentRecipe(recipe, state, who, routeInfo.WeaponCategory, false)
		if !valid {
			continue
		}
		current, exists := bestBySlot[slot]
		if !exists || strongerCraftRecipe(prepared, current) {
			bestBySlot[slot] = prepared
		}
	}
	available := make([]CraftRecipe, 0, len(primaryEquipmentSlots))
	for _, slot := range primaryEquipmentSlots {
		if recipe, exists := bestBySlot[slot]; exists {
			available = append(available, recipe)
		}
	}
	return available
}

func (c *CraftController) exhaustiveEquipmentRecipes(state gschar.State) []CraftRecipe {
	recipes := c.strongestEquipmentRecipes(state)
	missing := make([]CraftRecipe, 0, len(recipes))
	prepared := make([]CraftRecipe, 0, len(recipes))
	for _, recipe := range recipes {
		if c.hasPreparedEquipmentSlot(recipe, state, false) {
			prepared = append(prepared, recipe)
		} else {
			missing = append(missing, recipe)
		}
	}
	return append(missing, prepared...)
}

func (c *CraftController) bestFutureEquipmentRecipe(state gschar.State) (CraftRecipe, bool) {
	factionInfo, ok := gsfaction.Get(state.Faction)
	if !ok {
		return CraftRecipe{}, false
	}
	routeInfo, ok := factionInfo.Route(state.Route)
	if !ok || routeInfo.WeaponCategory == 0 {
		return CraftRecipe{}, false
	}
	who := characterFor(state)
	who.Level = 0
	tierCeiling := nextEquipmentTierCeiling(state.Level)
	var selected CraftRecipe
	found := false
	for _, recipe := range c.recipes {
		prepared, _, valid := prepareEquipmentRecipe(recipe, state, who, routeInfo.WeaponCategory, true)
		if !valid || prepared.RequiredLevel > tierCeiling ||
			c.hasPreparedEquipmentSlot(prepared, state, true) {
			continue
		}
		if !found || prepared.RequiredLevel < selected.RequiredLevel ||
			prepared.RequiredLevel == selected.RequiredLevel && strongerCraftRecipe(prepared, selected) {
			selected = prepared
			found = true
		}
	}
	return selected, found
}

func nextEquipmentTierCeiling(level uint8) uint8 {
	ceiling := (int(level)/10 + 1) * 10
	if ceiling > 255 {
		return 255
	}
	return uint8(ceiling)
}

func prepareEquipmentRecipe(recipe CraftRecipe, state gschar.State, who gsequip.Character,
	weaponCategory uint8, future bool) (CraftRecipe, uint8, bool) {

	orangeProduct, ok := orangeFourPercentEquipmentProduct(recipe)
	if !ok {
		return CraftRecipe{}, 0, false
	}
	recipe.Product = orangeProduct.Template
	recipe.ProductBound = orangeProduct.Bound
	recipe.Series = orangeProduct.Series
	level, faction, series, category, ok := craftRequirement(recipe, who)
	if !ok || level == 0 || series == 0 || series != who.Series {
		return CraftRecipe{}, 0, false
	}
	if future && level <= state.Level || !future && level > state.Level {
		return CraftRecipe{}, 0, false
	}
	if faction != 0 && faction != state.Faction {
		return CraftRecipe{}, 0, false
	}
	recipe.RequiredLevel = level
	recipe.Faction = faction
	recipe.Series = series
	recipe.WeaponCategory = category
	if gsitem.IsWeaponDetail(recipe.Product.Detail) && category != weaponCategory {
		return CraftRecipe{}, 0, false
	}
	slot, known := gsitem.EquipSlot(recipe.Product.Detail)
	if !known || !isPrimaryEquipmentSlot(slot) {
		return CraftRecipe{}, 0, false
	}
	return recipe, slot, true
}

type equipmentRecipePlan struct {
	slot   uint8
	recipe CraftRecipe
}

func (c *CraftController) currentLevelMissingEquipment(state gschar.State) []equipmentRecipePlan {
	factionInfo, ok := gsfaction.Get(state.Faction)
	if !ok {
		return nil
	}
	routeInfo, ok := factionInfo.Route(state.Route)
	if !ok || routeInfo.WeaponCategory == 0 {
		return nil
	}
	who := characterFor(state)
	bestBySlot := make(map[uint8]CraftRecipe, len(primaryEquipmentSlots))
	for _, recipe := range c.recipes {
		prepared, slot, valid := prepareEquipmentRecipe(recipe, state, who, routeInfo.WeaponCategory, false)
		if !valid {
			continue
		}
		current, exists := bestBySlot[slot]
		if !exists || strongerCraftRecipe(prepared, current) {
			bestBySlot[slot] = prepared
		}
	}
	missing := make([]equipmentRecipePlan, 0, len(primaryEquipmentSlots))
	for _, slot := range primaryEquipmentSlots {
		recipe, available := bestBySlot[slot]
		if available && !c.hasPreparedEquipmentSlot(recipe, state, false) {
			missing = append(missing, equipmentRecipePlan{slot: slot, recipe: recipe})
		}
	}
	return missing
}

func (c *CraftController) currentLevelMissingSlots(state gschar.State) []uint8 {
	plans := c.currentLevelMissingEquipment(state)
	missing := make([]uint8, 0, len(plans))
	for _, plan := range plans {
		missing = append(missing, plan.slot)
	}
	return missing
}

var primaryEquipmentSlots = []uint8{
	gsitem.SlotHead, gsitem.SlotBody, gsitem.SlotBelt, gsitem.SlotWeapon,
	gsitem.SlotFoot, gsitem.SlotCuff, gsitem.SlotAmulet, gsitem.SlotRing,
	gsitem.SlotNecklace, gsitem.SlotPendant,
}

func isPrimaryEquipmentSlot(slot uint8) bool {
	switch slot {
	case gsitem.SlotHead, gsitem.SlotBody, gsitem.SlotBelt, gsitem.SlotWeapon,
		gsitem.SlotFoot, gsitem.SlotCuff, gsitem.SlotAmulet, gsitem.SlotRing,
		gsitem.SlotNecklace, gsitem.SlotPendant:
		return true
	default:
		return false
	}
}

// cachedItems trả về ảnh chụp túi đồ của lượt hiện tại, chỉ chụp lại khi
// Inventory thật sự đổi (so theo revision, không theo đồng hồ hay theo nhịp gọi).
//
// [FIX_CRAFT_SNAPSHOT_PER_RECIPE 2026-09-04] VÌ SAO PHẢI CÓ:
// hasPreparedEquipmentSlot gọi `c.inventory.Snapshot()` NGAY TRONG ĐẦU VÒNG LẶP
// của nó, mà bản thân nó lại bị gọi trong bốn vòng lặp duyệt TỪNG công thức
// (bestEquipmentRecipe:1307, exhaustiveEquipmentRecipes, bestFutureEquipmentRecipe,
// currentLevelMissingEquipment). Mỗi Snapshot là một lần chép TOÀN BỘ túi đồ rồi
// sort.Slice lại từ đầu (inventory.go:685), nên chi phí một lần xét "đủ đồ chưa"
// là O(số công thức × số món × log số món) — và readiness được hỏi lại mỗi nhịp
// reconcile của mỗi nhân vật.
//
// Đo trên hạm đội 300 nhân vật đang chạy 04/09/2026 (pprof, cửa sổ 7 phút):
// snapshotItemsLocked cấp phát 290,84 GB / tổng 372,29 GB = 78,12% toàn bộ rác
// của tiến trình (~890 MB/giây), và chiếm 35,86% CPU trong profile 30 giây.
// Đó là lời giải thích cho "CPU tăng mãi không xuống": số món trong túi chỉ tăng
// (mở Càn Khôn Bảo Hạp, nhận đồ onboarding) và không bao giờ giảm, nên tích
// công thức × món cũng chỉ tăng.
//
// gsitem đã có sẵn đúng công cụ cho việc này (SnapshotIfChanged/Revision) —
// đường craft chỉ là chưa dùng.
func (c *CraftController) cachedItems() []gsitem.Item {
	if c == nil || c.inventory == nil {
		return nil
	}
	if !c.itemsLoaded {
		c.items, c.itemsRevision = c.inventory.SnapshotWithRevision()
		c.itemsLoaded = true
		return c.items
	}
	if items, revision, changed := c.inventory.SnapshotIfChanged(c.itemsRevision); changed {
		c.items, c.itemsRevision = items, revision
	}
	return c.items
}

func (c *CraftController) hasPreparedEquipmentSlot(recipe CraftRecipe, state gschar.State, future bool) bool {
	if c == nil || c.inventory == nil {
		return false
	}
	slot, ok := gsitem.EquipSlot(recipe.Product.Detail)
	if !ok {
		return false
	}
	who := characterFor(state)
	if future {
		who.Level = 0
	}
	for _, item := range c.cachedItems() {
		if !gsitem.IsEquipGenre(item.Template.Genre) ||
			!item.HasSyncFields(gsitem.SyncEquipmentFields) {
			continue
		}
		itemSlot, known := gsitem.EquipSlot(item.Template.Detail)
		if !known || itemSlot != slot {
			continue
		}
		if item.Room != gsitem.RoomEquip && !gsitem.IsBagRoom(item.Room) {
			continue
		}
		if item.Room == gsitem.RoomEquip {
			wornSlot, valid := exactWornEquipmentSlot(item)
			if !valid || wornSlot != slot {
				continue
			}
		}
		if gsitem.IsBagRoom(item.Room) {
			if allowed, _ := craftedEquipmentAllowed(item, c.catalog); !allowed {
				continue
			}
		}
		if !future && item.Enhance < minimumCombatEnhanceTarget &&
			matrixEnhanceLimit(item) < minimumCombatEnhanceTarget {
			// Low-tier equipment can never satisfy the mandatory +8 profile. Keep
			// the slot in the current-level craft plan until a replaceable tier exists.
			continue
		}
		requirement, known := gsequip.Lookup(item.Template.Genre, item.Template.Detail,
			item.Template.Particular, item.Template.Level)
		if !known || !requirement.Allows(who) {
			continue
		}
		if future && gsitem.IsBagRoom(item.Room) && requirement.Level >= recipe.RequiredLevel {
			return true
		}
		if !future && requirement.Level >= recipe.RequiredLevel && requirement.Level <= state.Level {
			return true
		}
	}
	return false
}

func (c *CraftController) futureEquipmentReadiness(dailyBonus uint32) craftReadiness {
	if c == nil || c.character == nil || c.inventory == nil || len(c.recipes) == 0 {
		return craftReadiness{reason: "craft_unavailable"}
	}
	state := c.character.State()
	if !state.HasLevel || state.Faction == 0 || state.Route == 0 {
		return craftReadiness{reason: "character_requirements_unknown"}
	}
	if !state.HasGatherPoint || !state.HasMakePoint {
		return craftReadiness{reason: "life_points_unknown"}
	}
	recipe, ok := c.bestFutureEquipmentRecipe(state)
	if !ok {
		return craftReadiness{reason: "no_future_equipment_recipe"}
	}
	if !c.knownRecipes[recipe.ID] {
		return craftReadiness{reason: "recipe_not_known", recipe: recipe}
	}
	if recipe.RequiredSkillLevel > 0 && c.skillLevels[recipe.SkillID] < recipe.RequiredSkillLevel &&
		c.operations == nil {
		return craftReadiness{reason: "life_skill_admin_unavailable", recipe: recipe}
	}
	if _, _, _, err := c.nextMaterialBatch(recipe); err != nil {
		return craftReadiness{reason: err.Error(), recipe: recipe}
	}
	if state.GatherPoint >= recipe.GatherCost && state.MakePoint >= recipe.MakeCost {
		return craftReadiness{ready: true, recipe: recipe}
	}
	if uint64(state.GatherPoint)+uint64(dailyBonus) >= uint64(recipe.GatherCost) &&
		uint64(state.MakePoint)+uint64(dailyBonus) >= uint64(recipe.MakeCost) {
		return craftReadiness{needsDaily: true, reason: "daily_resource_required", recipe: recipe}
	}
	return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
}

func strongerCraftRecipe(candidate, current CraftRecipe) bool {
	if candidate.RequiredLevel != current.RequiredLevel {
		return candidate.RequiredLevel > current.RequiredLevel
	}
	if candidate.Product.Level != current.Product.Level {
		return candidate.Product.Level > current.Product.Level
	}
	return candidate.ID < current.ID
}

func craftRequirement(recipe CraftRecipe, who gsequip.Character) (level, faction, series, category uint8, ok bool) {
	level, faction, series = recipe.RequiredLevel, recipe.Faction, recipe.Series
	requirement, known := gsequip.Lookup(recipe.Product.Genre, recipe.Product.Detail,
		recipe.Product.Particular, recipe.Product.Level)
	if gsitem.IsWeaponDetail(recipe.Product.Detail) &&
		(!known || requirement.WeaponCategory == 0 || who.WeaponCategory == 0) {
		return 0, 0, 0, 0, false
	}
	if known {
		if !requirement.Allows(who) {
			return 0, 0, 0, 0, false
		}
		if level == 0 {
			level = requirement.Level
		}
		if faction == 0 {
			faction = requirement.Faction
		}
		if series == 0 {
			series = requirement.Series
		}
		category = requirement.WeaponCategory
	}
	return level, faction, series, category, true
}

type craftMaterialKey struct {
	Template       gsitem.Template
	Series         uint8
	RequireBound   bool
	RequireUnbound bool
}

type craftMaterialPlanner struct {
	controller *CraftController
	snapshot   []gsitem.Item
	available  map[craftMaterialKey]int
	targets    map[uint32]craftMaterialTarget
	visiting   map[uint16]bool
	nextRecipe *CraftRecipe
	planned    int
}

func (c *CraftController) nextMaterialBatch(recipe CraftRecipe) (craftMaterialBatch,
	*CraftRecipe, bool, error) {
	if c.catalog == nil || c.inventory == nil {
		return craftMaterialBatch{}, nil, false, fmt.Errorf("craft_catalog_unavailable")
	}
	planner := craftMaterialPlanner{
		controller: c,
		snapshot:   c.inventory.Snapshot(),
		available:  make(map[craftMaterialKey]int),
		targets:    make(map[uint32]craftMaterialTarget),
		visiting:   make(map[uint16]bool),
	}
	for _, material := range recipe.Materials {
		if material.Count <= 0 {
			continue
		}
		if err := planner.require(material, material.Count); err != nil {
			return craftMaterialBatch{}, nil, false, err
		}
	}
	if isSoulStoneShellRecipe(recipe.ID) {
		required := recipe.SoulStoneCount
		if required < 1 {
			required = 1
		}
		if countTemplate(planner.snapshot, soulStoneTemplate, true) < required {
			return craftMaterialBatch{}, nil, false, fmt.Errorf("unbound_soul_stone_insufficient")
		}
	}

	goodsIDs := make([]uint32, 0, len(planner.targets))
	for goodsID := range planner.targets {
		goodsIDs = append(goodsIDs, goodsID)
	}
	sort.Slice(goodsIDs, func(i, j int) bool { return goodsIDs[i] < goodsIDs[j] })
	batch := craftMaterialBatch{Fingerprint: c.planFingerprint()}
	for _, goodsID := range goodsIDs {
		target := planner.targets[goodsID]
		if target.Target < 1 || target.Target > adminqueue.MaxCraftGoodsTarget {
			return craftMaterialBatch{}, nil, false, fmt.Errorf("craft_material_target_out_of_range")
		}
		batch.Items = append(batch.Items, adminqueue.CraftGoodsTarget{
			GoodsID: goodsID, TargetCount: uint32(target.Target),
		})
		batch.Targets = append(batch.Targets, target)
	}
	if len(batch.Items) > adminqueue.MaxCraftGoodsKinds {
		return craftMaterialBatch{}, nil, false, fmt.Errorf("craft_material_batch_too_large")
	}
	return batch, planner.nextRecipe, len(batch.Items) > 0 || planner.nextRecipe != nil, nil
}

func (p *craftMaterialPlanner) require(material CraftMaterial, required int) error {
	if required < 1 {
		return fmt.Errorf("invalid_material_deficit")
	}
	key := craftMaterialKey{Template: material.Template, Series: material.Series,
		RequireBound: material.RequireBound, RequireUnbound: material.RequireUnbound}
	available, loaded := p.available[key]
	if !loaded {
		available = countCraftMaterial(p.snapshot, material)
		if available < 0 {
			return fmt.Errorf("craft_material_sync_incomplete")
		}
	}
	used := required
	if used > available {
		used = available
	}
	p.available[key] = available - used
	missing := required - used
	if missing <= 0 {
		return nil
	}

	if item, ok := p.controller.catalog.shopItems[material.Template]; ok && shopItemMatches(item, material) {
		if item.GoodsID <= 0 || uint64(item.GoodsID) > math.MaxInt32 {
			return fmt.Errorf("craft_material_goods_invalid")
		}
		goodsID := uint32(item.GoodsID)
		target, exists := p.targets[goodsID]
		if !exists {
			baseline := countCraftMaterial(p.snapshot, material)
			if baseline < 0 {
				return fmt.Errorf("craft_material_sync_incomplete")
			}
			target = craftMaterialTarget{ShopItem: item, Material: material, Target: baseline}
		} else if !sameCraftMaterialFilter(target.Material, material) ||
			target.ShopItem.Template != item.Template {
			return fmt.Errorf("craft_material_goods_conflict_%d", goodsID)
		}
		if missing > math.MaxInt-target.Target {
			return fmt.Errorf("material_count_overflow")
		}
		target.Target += missing
		if target.Target < craftMaterialReserveTarget {
			target.Target = craftMaterialReserveTarget
		}
		p.targets[goodsID] = target
		p.planned += missing
		return nil
	}

	producer, err := p.controller.materialProducer(material)
	if err != nil {
		return err
	}
	if p.visiting[producer.ID] {
		return fmt.Errorf("material_recipe_cycle_%d", producer.ID)
	}
	p.visiting[producer.ID] = true
	plannedBefore := p.planned
	for _, input := range producer.Materials {
		if input.Count <= 0 {
			continue
		}
		if missing > math.MaxInt/input.Count {
			delete(p.visiting, producer.ID)
			return fmt.Errorf("material_count_overflow")
		}
		if err := p.require(input, input.Count*missing); err != nil {
			delete(p.visiting, producer.ID)
			return err
		}
	}
	delete(p.visiting, producer.ID)
	if p.planned == plannedBefore && p.nextRecipe == nil {
		copy := producer
		p.nextRecipe = &copy
	}
	return nil
}

func sameCraftMaterialFilter(left, right CraftMaterial) bool {
	return left.Template == right.Template && left.Series == right.Series &&
		left.RequireBound == right.RequireBound && left.RequireUnbound == right.RequireUnbound
}

func (c *CraftController) materialProducer(material CraftMaterial) (CraftRecipe, error) {
	compatible := make([]CraftRecipe, 0, 2)
	known := make([]CraftRecipe, 0, 2)
	for _, recipe := range c.catalog.producers[material.Template] {
		if !recipeProducesMaterial(recipe, material) {
			continue
		}
		compatible = append(compatible, recipe)
		if c.knownRecipes[recipe.ID] {
			known = append(known, recipe)
		}
	}
	switch {
	case len(known) == 1:
		return known[0], nil
	case len(known) > 1, len(known) == 0 && len(compatible) > 1:
		return CraftRecipe{}, fmt.Errorf("material_%d_%d_%d_%d_producer_ambiguous",
			material.Template.Genre, material.Template.Detail,
			material.Template.Particular, material.Template.Level)
	case len(compatible) == 1:
		return compatible[0], nil
	default:
		if material.Template == soulStoneTemplate && material.RequireUnbound {
			return CraftRecipe{}, fmt.Errorf("unbound_soul_stone_insufficient")
		}
		return CraftRecipe{}, fmt.Errorf("material_%d_%d_%d_%d_source_unavailable",
			material.Template.Genre, material.Template.Detail,
			material.Template.Particular, material.Template.Level)
	}
}

func shopItemMatches(item CraftShopItem, material CraftMaterial) bool {
	if material.Series > 0 && item.Series != material.Series {
		return false
	}
	if material.RequireBound && !item.Bound || material.RequireUnbound && item.Bound {
		return false
	}
	return true
}

func recipeProducesMaterial(recipe CraftRecipe, material CraftMaterial) bool {
	if material.Series > 0 && recipe.Series != material.Series {
		return false
	}
	if material.RequireBound && !recipe.ProductBound || material.RequireUnbound && recipe.ProductBound {
		return false
	}
	return true
}

func recipeProducts(recipe CraftRecipe) []CraftProduct {
	if len(recipe.Products) > 0 {
		return recipe.Products
	}
	return []CraftProduct{{
		Template: recipe.Product,
		Series:   recipe.Series,
		Bound:    recipe.ProductBound,
		Rate:     100,
	}}
}

func orangeFourPercentEquipmentProduct(recipe CraftRecipe) (CraftProduct, bool) {
	for _, product := range recipeProducts(recipe) {
		if product.Rate == 4 && gsitem.IsEquipGenre(product.Template.Genre) {
			return product, true
		}
	}
	return CraftProduct{}, false
}

func craftProductMaterial(product CraftProduct) CraftMaterial {
	return CraftMaterial{
		Template:       product.Template,
		Series:         product.Series,
		Count:          1,
		RequireBound:   product.Bind == 1,
		RequireUnbound: product.Bind == 2,
	}
}

func (c *CraftController) publishMaterialRequirement(batch craftMaterialBatch, now time.Time) {
	if len(batch.Items) == 0 || len(batch.Items) != len(batch.Targets) {
		c.block(now, "craft_material_batch_invalid")
		return
	}
	c.materialNeed = batch
	c.materialRevision = c.inventory.Revision()
	c.materialEligibleAt = now.Add(craftMaterialClusterDelay(c.role))
	c.setWait(now, craftWaitMaterialDependency, "material_batch_dependency")
	c.release()
	parts := make([]string, 0, len(batch.Items))
	for _, item := range batch.Items {
		parts = append(parts, fmt.Sprintf("%d:%d", item.GoodsID, item.TargetCount))
	}
	c.event("CRAFT_MATERIAL_BATCH_REQUIRED", "kinds", len(batch.Items),
		"targets", strings.Join(parts, ","),
		"reserve", craftMaterialReserveTarget,
		"eligible_at", c.materialEligibleAt.Format(time.RFC3339Nano),
		"inventory_revision", c.materialRevision)
}

func craftMaterialClusterDelay(role string) time.Duration {
	var hash uint32 = 2166136261
	for index := range role {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return time.Duration(hash%16) * 3 * time.Second
}

func (c *CraftController) materialsAvailable(recipe CraftRecipe) (string, bool) {
	snapshot := c.inventory.Snapshot()
	for _, material := range recipe.Materials {
		if material.Count <= 0 {
			continue
		}
		available := countCraftMaterial(snapshot, material)
		if available < 0 {
			return "craft_material_sync_incomplete", false
		}
		if available < material.Count {
			return fmt.Sprintf("material_%d_%d_%d_%d_insufficient", material.Template.Genre,
				material.Template.Detail, material.Template.Particular, material.Template.Level), false
		}
	}
	if isSoulStoneShellRecipe(recipe.ID) {
		required := recipe.SoulStoneCount
		if required < 1 {
			required = 1
		}
		available := countTemplate(snapshot, soulStoneTemplate, true)
		if available < 0 {
			return "soul_stone_sync_incomplete", false
		}
		if available < required {
			return "unbound_soul_stone_insufficient", false
		}
	}
	return "", true
}

func countCraftMaterial(items []gsitem.Item, material CraftMaterial) int {
	total := 0
	for _, item := range items {
		if item.Template != material.Template || !gsitem.IsBagRoom(item.Room) {
			continue
		}
		if !item.HasSyncFields(gsitem.SyncCraftFields) {
			return -1
		}
		if material.Series > 0 && item.Series != material.Series ||
			material.RequireBound && !item.Bound || material.RequireUnbound && item.Bound {
			continue
		}
		count := int(item.Count)
		if count < 1 {
			count = 1
		}
		total += count
	}
	return total
}

func countTemplate(items []gsitem.Item, template gsitem.Template, requireUnbound bool) int {
	total := 0
	for _, item := range items {
		if item.Template != template || !gsitem.IsBagRoom(item.Room) {
			continue
		}
		if !item.HasSyncFields(gsitem.SyncCraftFields) {
			return -1
		}
		if requireUnbound && item.Bound {
			continue
		}
		count := int(item.Count)
		if count < 1 {
			count = 1
		}
		total += count
	}
	return total
}

func (c *CraftController) reconcileWait(now time.Time) bool {
	switch c.waiting {
	case craftWaitSkill:
		return c.reconcileAdminReceipt(now)
	case craftWaitResult:
		if product, ready := c.completedRecipeProduct(c.inventory.Snapshot()); ready {
			c.completeRecipe(product, true, now)
			return false
		}
		if now.Sub(c.waitSince) >= craftResultTimeout {
			c.event("CRAFT_RESULT_TIMEOUT", "recipe", c.waitRecipeID)
			c.abort(now, "recipe_result_timeout")
			return false
		}
	case craftWaitInventory:
		if product, ready := c.completedRecipeProduct(c.inventory.Snapshot()); ready {
			c.completeRecipe(product, false, now)
			return false
		}
		if now.Sub(c.waitSince) >= craftInventoryTimeout {
			c.event("CRAFT_INVENTORY_TIMEOUT", "recipe", c.waitRecipeID)
			c.abort(now, "crafted_item_sync_timeout")
			return false
		}
	case craftWaitMaterialDependency:
		return false
	case craftWaitBackoff:
		if now.Sub(c.waitSince) >= craftRetryBackoff {
			c.clearWait("backoff_elapsed")
		}
		return false
	case craftWaitRecycleStation:
		return c.reconcileRecycleStation(now)
	case craftWaitRecycleReceipt:
		return c.reconcileRecycleReceipt(now)
	}
	if !c.waitLogged && now.Sub(c.waitSince) >= 30*time.Second {
		c.waitLogged = true
		c.event("CRAFT_WAITING", "state", c.waiting, "seconds", int(now.Sub(c.waitSince).Seconds()))
	}
	return false
}

func (c *CraftController) reconcileAdminReceipt(now time.Time) bool {
	if c.operations == nil || c.waitRequestID == "" {
		c.abort(now, "admin_request_tracking_unavailable")
		return false
	}
	if !c.waitPollAt.IsZero() && now.Before(c.waitPollAt) {
		return false
	}
	c.waitPollAt = now.Add(craftAdminPollInterval)
	status, detail, tracking := inspectAdminOperation(c.operations, c.waitRequestID)
	found := tracking == adminOperationTrackingReceipt
	// Hạn chót áp cho MỌI trạng thái không phải biên nhận. Một request đứng ở
	// adminOperationTrackingPending, hoặc Unknown vì cầu nối không cài
	// AdminOperationPendingReader, thì nhánh cũ (chỉ Missing) không bao giờ chạm
	// tới hạn chót và chuỗi chế đồ treo vĩnh viễn trong khi vẫn GIỮ làn vật phẩm.
	if !found && now.Sub(c.waitSince) >= craftOperationTimeout {
		c.event("CRAFT_ADMIN_TIMEOUT", "request", c.waitRequestID,
			"tracking", int(tracking),
			"waited_seconds", int(now.Sub(c.waitSince).Seconds()))
		c.abort(now, "admin_result_timeout")
		return false
	}
	if found && status != "OK" {
		c.event("CRAFT_ADMIN_RESULT", "request", c.waitRequestID,
			"status", status, "detail", detail)
		c.abort(now, "admin_request_rejected")
		return false
	}
	if found {
		if c.waiting == craftWaitSkill {
			receipt, valid := parseLifeSkillReceipt(detail)
			if !valid || receipt.recipeID != c.waitSkillRecipe ||
				receipt.skillID != c.waitSkillID || receipt.target != c.waitSkillLevel {
				c.event("CRAFT_ADMIN_RESULT", "request", c.waitRequestID,
					"status", status, "detail", detail)
				c.abort(now, "life_skill_receipt_invalid")
				return false
			}
			c.skillLevels[receipt.skillID] = receipt.after
			c.knownRecipes[receipt.recipeID] = true
			c.snapshotRevision++
			c.event("CRAFT_SKILL_RECEIPT_APPLIED", "request", c.waitRequestID,
				"recipe", receipt.recipeID, "skill", receipt.skillID,
				"target", receipt.target, "after", receipt.after)
		}
		if c.waitConfirmed.IsZero() {
			c.waitConfirmed = now
			c.event("CRAFT_ADMIN_RESULT", "request", c.waitRequestID,
				"status", status, "detail", detail)
		}
		if c.adminTargetReady() {
			c.clearWait("admin_state_confirmed")
			return false
		}
		if now.Sub(c.waitConfirmed) >= craftAdminSyncTimeout {
			c.event("CRAFT_ADMIN_SYNC_TIMEOUT", "request", c.waitRequestID,
				"state", c.waiting)
			c.abort(now, "admin_result_sync_timeout")
		}
		return false
	}
	if !c.waitLogged && now.Sub(c.waitSince) >= 30*time.Second {
		c.waitLogged = true
		c.event("CRAFT_ADMIN_WAITING", "request", c.waitRequestID,
			"state", c.waiting, "seconds", int(now.Sub(c.waitSince).Seconds()))
	}
	return false
}

// SnapshotRevision identifies changes that can affect CraftingSnapshot while
// the inventory and character state remain unchanged.
func (c *CraftController) SnapshotRevision() uint64 {
	if c == nil {
		return 0
	}
	return c.snapshotRevision
}

func (c *CraftController) adminTargetReady() bool {
	switch c.waiting {
	case craftWaitSkill:
		if c.skillLevels[c.waitSkillID] < c.waitSkillLevel ||
			!c.knownRecipes[c.waitSkillRecipe] {
			return false
		}
		c.event("CRAFT_SKILL_SYNCED", "recipe", c.waitSkillRecipe,
			"skill", c.waitSkillID, "level", c.waitSkillLevel, "request", c.waitRequestID)
		return true
	default:
		return false
	}
}

type lifeSkillReceipt struct {
	recipeID uint16
	skillID  int
	target   int
	after    int
}

func parseLifeSkillReceipt(detail string) (lifeSkillReceipt, bool) {
	values := make(map[string]int, 6)
	for _, field := range strings.Fields(detail) {
		key, raw, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		value, err := strconv.Atoi(raw)
		if err == nil {
			values[key] = value
		}
	}
	recipeID, recipeOK := values["recipe"]
	skillID, skillOK := values["skill"]
	_, beforeOK := values["before"]
	target, targetOK := values["target"]
	after, afterOK := values["after"]
	known, knownOK := values["known"]
	valid := recipeOK && recipeID > 0 && recipeID <= math.MaxUint16 &&
		skillOK && skillID > 0 && beforeOK && targetOK && target > 0 &&
		afterOK && after >= target && knownOK && known == 1
	if !valid {
		return lifeSkillReceipt{}, false
	}
	return lifeSkillReceipt{
		recipeID: uint16(recipeID),
		skillID:  skillID,
		target:   target,
		after:    after,
	}, true
}

func (c *CraftController) completedRecipeProduct(snapshot []gsitem.Item) (CraftProduct, bool) {
	if len(c.waitProducts) == 0 || len(c.waitProducts) != len(c.waitBaselines) {
		return CraftProduct{}, false
	}
	for index, product := range c.waitProducts {
		count := countCraftMaterial(snapshot, craftProductMaterial(product))
		if count >= 0 && count > c.waitBaselines[index] {
			return product, true
		}
	}
	return CraftProduct{}, false
}

func (c *CraftController) completeRecipe(product CraftProduct, inferred bool, now time.Time) {
	recipeID := c.waitRecipeID
	final := c.waitFinal
	snapshot := c.inventory.Snapshot()
	newItemIDs := c.newCraftProductIDs(snapshot, product)
	equipmentGoal := c.goal != nil &&
		(c.goal.kind == craftGoalEquipment || c.goal.kind == craftGoalFutureEquipment)
	if final && equipmentGoal && product.Rate != 4 && len(newItemIDs) == 0 {
		if c.waiting != craftWaitInventory {
			c.setWait(now, craftWaitInventory, "product_inventory_pending")
			c.waitLogged = false
		}
		return
	}
	c.clearWait("product_confirmed")
	if final {
		if c.goal == nil || c.goal.remaining <= 0 {
			c.abort(now, "craft_goal_state_invalid")
			return
		}
		c.goal.attempts++
		if equipmentGoal {
			if product.Rate != 4 {
				c.queueCraftRecycleItems(newItemIDs)
				c.event("CRAFT_QUALITY_SKIPPED", "recipe", recipeID,
					"quality_rate", product.Rate, "genre", product.Template.Genre,
					"detail", product.Template.Detail, "particular", product.Template.Particular,
					"level", product.Template.Level, "remaining", c.goal.remaining,
					"inventory_inferred", inferred, "recycle_queued", len(newItemIDs))
			} else {
				c.goal.remaining--
				c.event("CRAFT_OK", "recipe", recipeID, "quality_rate", product.Rate,
					"genre", product.Template.Genre, "detail", product.Template.Detail,
					"particular", product.Template.Particular, "level", product.Template.Level,
					"remaining", c.goal.remaining, "inventory_inferred", inferred)
			}
			if c.batchAttemptsLeft > 0 {
				c.batchAttemptsLeft--
			}
			if c.goal.remaining <= 0 {
				// The goal is over: include any eligible crafted item that was not
				// observed in an individual result packet before visiting the bank.
				c.queueEligibleCraftRecycleItems(snapshot)
				if !c.startCraftRecycleIfNeeded(now, true) {
					c.finish(true)
				}
				return
			}
			if product.Rate == 4 {
				// A successful item ends the batch for this equipment slot. Recycle
				// its failed attempts before selecting and sizing the next slot.
				c.batchAttemptsLeft = 0
				c.hasSelected = false
				c.selected = CraftRecipe{}
				if c.startCraftRecycleIfNeeded(now, false) {
					return
				}
				return
			}
			if c.batchAttemptsLeft <= 0 {
				c.hasSelected = false
				c.selected = CraftRecipe{}
				if c.startCraftRecycleIfNeeded(now, false) {
					return
				}
				return
			}
			return
		}
		c.goal.remaining--
		c.event("CRAFT_OK", "recipe", recipeID, "quality_rate", product.Rate,
			"genre", product.Template.Genre, "detail", product.Template.Detail,
			"particular", product.Template.Particular, "level", product.Template.Level,
			"remaining", c.goal.remaining, "inventory_inferred", inferred)
		if c.goal.remaining <= 0 {
			c.finish(true)
		}
		return
	}
	c.event("CRAFT_MATERIAL_OK", "recipe", recipeID, "quality_rate", product.Rate,
		"genre", product.Template.Genre, "detail", product.Template.Detail,
		"particular", product.Template.Particular, "level", product.Template.Level,
		"inventory_inferred", inferred)
	// A dependency craft is a completed atomic item operation. Release the
	// arbiter between dependency steps so organization/event work cannot be
	// starved if the next planner tick is delayed or no longer owns the task.
	c.release()
}

func (c *CraftController) setWait(now time.Time, wait craftWait, reason string) {
	if c == nil {
		return
	}
	previous := c.waiting
	enteredAt := c.waitSince
	c.waiting = wait
	c.waitSince = now
	goal := ""
	remaining := 0
	if c.goal != nil {
		goal = c.goal.kind.name()
		remaining = c.goal.remaining
	}
	logFSMTransition(c.log, "craft", previous.name(), wait.name(), reason,
		now, enteredAt,
		"goal", goal,
		"remaining", remaining,
		"recipe", c.waitRecipeID,
		"request", c.waitRequestID,
		"recycle_index", c.recycleIndex)
}

func (c *CraftController) clearWait(reason string) {
	c.setWait(time.Now(), craftWaitNone, reason)
	c.waitSince = time.Time{}
	c.waitSkillID = 0
	c.waitSkillLevel = 0
	c.waitSkillRecipe = 0
	c.waitRecipeID = 0
	c.waitFinal = false
	c.waitProducts = c.waitProducts[:0]
	c.waitBaselines = c.waitBaselines[:0]
	c.waitBaselineIDs = nil
	c.waitRequestID = ""
	c.waitConfirmed = time.Time{}
	c.waitPollAt = time.Time{}
	c.waitLogged = false
}

func snapshotItemIDs(items []gsitem.Item) map[uint32]struct{} {
	ids := make(map[uint32]struct{}, len(items))
	for _, item := range items {
		if item.ID != 0 {
			ids[item.ID] = struct{}{}
		}
	}
	return ids
}

func (c *CraftController) newCraftProductIDs(items []gsitem.Item, product CraftProduct) []uint32 {
	if c == nil || c.catalog == nil || product.Rate == 4 ||
		!gsitem.IsEquipGenre(product.Template.Genre) {
		return nil
	}
	result := make([]uint32, 0, 1)
	for _, item := range items {
		if _, existed := c.waitBaselineIDs[item.ID]; existed || !c.isRecyclableCraftItem(item) {
			continue
		}
		if item.Template != product.Template || item.Series != product.Series || item.Bound != product.Bound {
			continue
		}
		result = append(result, item.ID)
	}
	return result
}

func (c *CraftController) isRecyclableCraftItem(item gsitem.Item) bool {
	return c != nil && c.catalog != nil && item.ID != 0 && gsitem.IsBagRoom(item.Room) &&
		gsitem.IsEquipGenre(item.Template.Genre) && item.Count == 1 &&
		item.HasSyncFields(gsitem.SyncCraftFields|gsitem.SyncCustom) &&
		item.CustomType == gsitem.CustomTypeMaker && item.Custom == c.role && !item.Bound &&
		item.Enhance == 0 && item.Strengthen == 0 &&
		c.catalog.IsCraftProduct(item.Template, item.Series) &&
		!c.catalog.IsOrangeFourPercentProduct(item.Template, item.Series)
}

func (c *CraftController) queueEligibleCraftRecycleItems(items []gsitem.Item) {
	for _, item := range items {
		if c.isRecyclableCraftItem(item) {
			c.queueCraftRecycleItems([]uint32{item.ID})
		}
	}
}

type craftPlanSlotKey struct {
	template CraftMaterial
}

func (c *CraftController) maxFinalCraftAttempts(state gschar.State, recipe CraftRecipe,
	snapshot []gsitem.Item) (attempts, workspaceSlots int, known bool, err error) {
	if recipe.GatherCost > 0 && !state.HasGatherPoint ||
		recipe.MakeCost > 0 && !state.HasMakePoint {
		return 0, 0, false, nil
	}
	for candidate := craftEquipmentBatchMax; candidate >= 1; candidate-- {
		gather, makeCost, workspace, ok := c.estimateCraftDependencies(recipe, candidate, snapshot)
		if !ok {
			return 0, 0, false, fmt.Errorf("craft_dependency_plan_unavailable")
		}
		if gather > 0 && !state.HasGatherPoint || makeCost > 0 && !state.HasMakePoint {
			return 0, workspace, false, nil
		}
		if uint64(state.GatherPoint) >= gather && uint64(state.MakePoint) >= makeCost {
			return candidate, workspace, true, nil
		}
		workspaceSlots = workspace
	}
	return 0, workspaceSlots, true, nil
}

// estimateCraftDependencies conservatively budgets the life-skill points and
// temporary bag workspace needed for a batch. Producer recipes are expanded
// recursively; direct shop materials have no life-skill cost but still need a
// workspace slot while they are purchased.
func (c *CraftController) estimateCraftDependencies(recipe CraftRecipe, attempts int,
	snapshot []gsitem.Item) (gather, makeCost uint64, workspace int, ok bool) {
	if attempts < 1 {
		return 0, 0, 0, false
	}
	visiting := make(map[uint16]bool)
	slots := make(map[craftPlanSlotKey]struct{})
	gather, makeCost, ok = c.estimateRecipeDependencies(recipe, attempts, snapshot, visiting, slots)
	if !ok {
		return 0, 0, 0, false
	}
	// The caller reserves one slot per final output separately; keep this value
	// limited to temporary material workspace so it is not double-counted.
	return gather, makeCost, len(slots), true
}

func (c *CraftController) estimateRecipeDependencies(recipe CraftRecipe, runs int,
	snapshot []gsitem.Item, visiting map[uint16]bool,
	slots map[craftPlanSlotKey]struct{}) (gather, makeCost uint64, ok bool) {
	if runs < 1 || visiting[recipe.ID] {
		return 0, 0, false
	}
	visiting[recipe.ID] = true
	defer delete(visiting, recipe.ID)
	for _, material := range recipe.Materials {
		if material.Count <= 0 {
			continue
		}
		required := int64(material.Count) * int64(runs)
		if required > int64(math.MaxInt) {
			return 0, 0, false
		}
		available := countCraftMaterial(snapshot, material)
		if available < 0 {
			return 0, 0, false
		}
		missing := int(required) - available
		if missing <= 0 {
			continue
		}
		slots[craftPlanSlotKey{template: material}] = struct{}{}
		if item, purchasable := c.catalog.shopItems[material.Template]; purchasable &&
			shopItemMatches(item, material) {
			continue
		}
		producer, found := c.findMaterialProducer(material)
		if !found {
			return 0, 0, false
		}
		// The recursive call includes the producer's own life-skill cost. Do not
		// add it here as well, otherwise one missing material is charged twice.
		childGather, childMake, childOK := c.estimateRecipeDependencies(
			producer, missing, snapshot, visiting, slots)
		if !childOK {
			return 0, 0, false
		}
		gather += childGather
		makeCost += childMake
	}
	if recipe.GatherCost > 0 {
		gather += uint64(recipe.GatherCost) * uint64(runs)
	}
	if recipe.MakeCost > 0 {
		makeCost += uint64(recipe.MakeCost) * uint64(runs)
	}
	return gather, makeCost, true
}

func (c *CraftController) findMaterialProducer(material CraftMaterial) (CraftRecipe, bool) {
	if c == nil || c.catalog == nil {
		return CraftRecipe{}, false
	}
	compatible := make([]CraftRecipe, 0, 2)
	known := make([]CraftRecipe, 0, 2)
	for _, candidate := range c.catalog.producers[material.Template] {
		if !recipeProducesMaterial(candidate, material) {
			continue
		}
		compatible = append(compatible, candidate)
		if c.knownRecipes[candidate.ID] {
			known = append(known, candidate)
		}
	}
	if len(known) == 1 {
		return known[0], true
	}
	if len(known) > 1 || len(compatible) != 1 {
		return CraftRecipe{}, false
	}
	return compatible[0], true
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

// ensureEquipmentCraftBatch reserves one bounded run of final attempts. It
// runs before any material purchase so a full bag can be cleaned up safely;
// once the first packet is sent, failed products remain until the batch ends.
func (c *CraftController) ensureEquipmentCraftBatch(recipe CraftRecipe, now time.Time) bool {
	if c.batchAttemptsLeft > 0 {
		return true
	}
	state := c.character.State()
	items := c.inventory.Snapshot()
	maxAttempts, workspaceSlots, known, err := c.maxFinalCraftAttempts(state, recipe, items)
	if err != nil {
		c.block(now, err.Error())
		return false
	}
	if !known {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "craft_life_points_unknown")
		} else {
			c.block(now, "life_points_unknown")
		}
		return false
	}
	if maxAttempts <= 0 {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "life_points_exhausted")
		} else {
			c.block(now, "life_points_insufficient")
		}
		return false
	}
	batch := minInt(maxAttempts, craftEquipmentBatchMax)
	if batch <= 0 {
		c.abort(now, "craft_goal_state_invalid")
		return false
	}
	snapshot := buildInventorySnapshot(items, true)
	if !snapshot.CapacityKnown {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "craft_bag_capacity_unknown")
		} else {
			c.block(now, "craft_bag_capacity_unknown")
		}
		return false
	}
	outputSlots := snapshot.EmptySlots - workspaceSlots
	if outputSlots < batch {
		c.queueEligibleCraftRecycleItems(snapshot.Items)
		if len(c.recycleIDs) > 0 && c.startCraftRecycleIfNeeded(now, false) {
			return false
		}
		batch = minInt(batch, outputSlots)
	}
	if batch <= 0 {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort(now, "craft_bag_full")
		} else {
			c.block(now, "craft_bag_full")
		}
		return false
	}
	c.batchAttemptsLeft = batch
	c.event("CRAFT_BATCH_PLANNED", "recipe", recipe.ID, "attempts", batch,
		"max_points_attempts", maxAttempts, "remaining", c.goal.remaining,
		"empty_slots", snapshot.EmptySlots, "workspace_slots", workspaceSlots)
	return true
}

func (c *CraftController) queueCraftRecycleItems(ids []uint32) {
	for _, id := range ids {
		if id == 0 {
			continue
		}
		seen := false
		for _, queued := range c.recycleIDs {
			if queued == id {
				seen = true
				break
			}
		}
		if !seen {
			c.recycleIDs = append(c.recycleIDs, id)
		}
	}
}

func (c *CraftController) startCraftRecycleIfNeeded(now time.Time, afterGoal bool) bool {
	if len(c.recycleIDs) == 0 {
		return false
	}
	if c.operations == nil || c.world == nil || c.mover == nil {
		c.abort(now, "craft_recycle_unavailable")
		return true
	}
	c.recycleAfterGoal = afterGoal
	c.recycleIndex = 0
	c.recycleBatchIDs = nil
	c.recycleStoneBefore = 0
	c.waitRequestID = ""
	c.waitPollAt = time.Time{}
	c.waitConfirmed = time.Time{}
	c.waitLogged = false
	c.releaseRecycleStation()
	c.setWait(now, craftWaitRecycleStation, "recycle_station_required")
	c.stationReady = false
	if c.shopTrigger != nil {
		c.shopTrigger.Reset()
	}
	c.event("CRAFT_RECYCLE_START", "items", len(c.recycleIDs), "after_goal", afterGoal)
	return true
}

func (c *CraftController) reconcileRecycleStation(now time.Time) bool {
	if c.operations == nil || c.world == nil || c.mover == nil {
		c.abort(now, "craft_recycle_unavailable")
		return false
	}
	ready, err := c.ensureRecycleStation(now)
	if err != nil {
		c.abort(now, "craft_recycle_station_unavailable")
		return false
	}
	if !ready {
		return false
	}
	if c.recycleIndex >= len(c.recycleIDs) {
		c.recycleIDs = nil
		c.recycleIndex = 0
		c.releaseRecycleStation()
		if c.recycleAfterGoal {
			c.finish(true)
		} else {
			c.recycleAfterGoal = false
			c.clearWait("recycle_complete")
		}
		return false
	}
	remaining := c.recycleIDs[c.recycleIndex:]
	eligible := make([]uint32, 0, len(remaining))
	for _, itemID := range remaining {
		item, ok := c.inventory.FindID(itemID)
		if !ok {
			c.event("CRAFT_RECYCLE_SKIP", "item_id", itemID, "reason", "item_missing")
			continue
		}
		if !c.isRecyclableCraftItem(item) {
			c.event("CRAFT_RECYCLE_SKIP", "item_id", itemID, "reason", "item_not_eligible")
			continue
		}
		eligible = append(eligible, itemID)
	}
	c.recycleIDs = append(c.recycleIDs[:c.recycleIndex], eligible...)
	if c.recycleIndex >= len(c.recycleIDs) {
		return false
	}
	batch := eligible
	if len(batch) > craftRecycleMaxItems {
		batch = batch[:craftRecycleMaxItems]
	}
	stoneBefore := countTemplate(c.inventory.Snapshot(), soulStoneTemplate, true)
	if stoneBefore < 0 {
		return false
	}
	requestID, err := c.operations.RequestRecycleCraftItems(c.role, batch, now)
	if err != nil {
		c.abort(now, "craft_recycle_request_failed")
		return false
	}
	c.recycleBatchIDs = append(c.recycleBatchIDs[:0], batch...)
	c.recycleStoneBefore = stoneBefore
	c.waitRequestID = requestID
	c.waitPollAt = now.Add(craftAdminPollInterval)
	c.waitConfirmed = time.Time{}
	c.setWait(now, craftWaitRecycleReceipt, "recycle_request_sent")
	c.event("CRAFT_RECYCLE_REQUESTED", "request", requestID, "items", len(batch),
		"remaining", len(c.recycleIDs)-c.recycleIndex)
	return true
}

func (c *CraftController) ensureRecycleStation(now time.Time) (bool, error) {
	if c == nil || c.world == nil || c.mover == nil {
		return false, fmt.Errorf("npc station %d is unavailable", moneyBankTemplateID)
	}
	self, known := c.world.Self()
	if !known {
		return false, nil
	}
	mapID, mapIndex := c.world.MapTemplateID(), c.world.MapIndex()
	selectionMatches := c.recycleHasReservation &&
		c.recycleStationMapID == mapID && c.recycleStationMapIndex == mapIndex &&
		!stationCellOccupied(mapdata.Cell{X: c.recycleReservation.cellX,
			Y: c.recycleReservation.cellY}, c.world.Entities(), c.world.SelfID())
	if selectionMatches && !reserveCraftStationCell(c.recycleReservation,
		c.recycleStationToken, now) {
		selectionMatches = false
	}
	if !selectionMatches {
		c.releaseRecycleStation()
		npcPoint := mapdata.Point{}
		if npc, found := c.world.NearestByTemplate(moneyBankTemplateID, self.Position); found {
			npcPoint = mapdata.Point{X: npc.Position.X, Y: npc.Position.Y}
		} else {
			var found bool
			npcPoint, found = nearestShopSpot(c.moneyBankSpots[mapID], self.Position)
			if !found {
				return false, fmt.Errorf("npc station %d is unavailable on map %d",
					moneyBankTemplateID, mapID)
			}
		}
		standPoint, key, reserved := reserveServiceStandPoint(c.world, c.mover,
			c.recycleStationToken, npcPoint, moneyBankTemplateID, c.world.Entities(),
			c.recycleStationHash(), now)
		if !reserved {
			return false, nil
		}
		c.recycleStationMapID = mapID
		c.recycleStationMapIndex = mapIndex
		c.recycleNPCPoint = npcPoint
		c.recycleStandPoint = standPoint
		c.recycleReservation = key
		c.recycleHasReservation = true
		c.event("CRAFT_RECYCLE_STATION_RESERVED",
			"template", moneyBankTemplateID,
			"npc_x", npcPoint.X, "npc_y", npcPoint.Y,
			"stand_x", standPoint.X, "stand_y", standPoint.Y)
	}

	from := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if !serviceStationArrived(c.mover, from, c.recycleStandPoint, c.recycleNPCPoint) {
		if c.mover.Busy() {
			c.mover.Tick(now)
		} else if !now.Before(c.recycleNextMovementAt) {
			c.mover.GoToExactCell(now, c.recycleStandPoint, true)
			c.recycleNextMovementAt = now.Add(craftStationMoveRetry)
		}
		return false, nil
	}
	if c.mover.Busy() {
		c.mover.Stop(now, "at_money_bank")
	}
	return true, nil
}

func (c *CraftController) recycleStationHash() uint64 {
	hash := uint64(1469598103934665603)
	identity := c.role
	if identity == "" {
		identity = fmt.Sprintf("recycle:%d", c.recycleStationToken)
	}
	for index := range identity {
		hash ^= uint64(identity[index])
		hash *= 1099511628211
	}
	return hash
}

func (c *CraftController) releaseRecycleStation() {
	if c == nil {
		return
	}
	if c.recycleHasReservation {
		releaseCraftStationCell(c.recycleReservation, c.recycleStationToken)
	}
	c.recycleStationMapID = 0
	c.recycleStationMapIndex = 0
	c.recycleNPCPoint = mapdata.Point{}
	c.recycleStandPoint = mapdata.Point{}
	c.recycleReservation = craftStationCellKey{}
	c.recycleHasReservation = false
	c.recycleNextMovementAt = time.Time{}
}

func (c *CraftController) reconcileRecycleReceipt(now time.Time) bool {
	if c.operations == nil || c.waitRequestID == "" {
		c.abort(now, "craft_recycle_tracking_unavailable")
		return false
	}
	if !c.waitPollAt.IsZero() && now.Before(c.waitPollAt) {
		return false
	}
	c.waitPollAt = now.Add(craftAdminPollInterval)
	status, detail, tracking := inspectAdminOperation(c.operations, c.waitRequestID)
	found := tracking == adminOperationTrackingReceipt
	// Cùng lý do như reconcileAdminWait: chỉ bắt Missing là bỏ sót đúng trạng
	// thái hay treo nhất.
	if !found && now.Sub(c.waitSince) >= craftOperationTimeout {
		c.event("CRAFT_RECYCLE_TIMEOUT", "request", c.waitRequestID,
			"tracking", int(tracking),
			"waited_seconds", int(now.Sub(c.waitSince).Seconds()))
		c.abort(now, "craft_recycle_receipt_timeout")
		return false
	}
	if found && status != "OK" {
		c.event("CRAFT_RECYCLE_RESULT", "request", c.waitRequestID,
			"status", status, "detail", detail)
		c.abort(now, "craft_recycle_rejected")
		return false
	}
	if found && c.waitConfirmed.IsZero() {
		receiptItems, receiptAward, valid := parseCraftRecycleReceipt(detail)
		if !valid || receiptItems != len(c.recycleBatchIDs) {
			c.event("CRAFT_RECYCLE_RESULT", "request", c.waitRequestID,
				"status", status, "detail", detail)
			c.abort(now, "craft_recycle_receipt_invalid")
			return false
		}
		c.waitConfirmed = now
		c.event("CRAFT_RECYCLE_RESULT", "request", c.waitRequestID,
			"status", status, "detail", detail, "award", receiptAward)
	}
	itemsRemoved := true
	for _, itemID := range c.recycleBatchIDs {
		if _, present := c.inventory.FindID(itemID); present {
			itemsRemoved = false
			break
		}
	}
	stoneNow := countTemplate(c.inventory.Snapshot(), soulStoneTemplate, true)
	receiptItems, receiptAward, receiptValid := parseCraftRecycleReceipt(detail)
	if found && receiptValid && receiptItems == len(c.recycleBatchIDs) && itemsRemoved &&
		stoneNow == c.recycleStoneBefore+receiptAward {
		c.event("CRAFT_RECYCLE_OK", "request", c.waitRequestID,
			"items", len(c.recycleBatchIDs), "stones_before", c.recycleStoneBefore,
			"stones_after", stoneNow, "stones_awarded", receiptAward)
		c.recycleIndex += len(c.recycleBatchIDs)
		c.recycleBatchIDs = nil
		c.recycleStoneBefore = 0
		c.waitRequestID = ""
		c.waitPollAt = time.Time{}
		c.waitConfirmed = time.Time{}
		c.setWait(now, craftWaitRecycleStation, "recycle_batch_confirmed")
		return false
	}
	if found && receiptValid && stoneNow >= 0 &&
		stoneNow > c.recycleStoneBefore+receiptAward {
		c.abort(now, "craft_recycle_soulstone_mismatch")
		return false
	}
	if found && !c.waitConfirmed.IsZero() && now.Sub(c.waitConfirmed) >= craftAdminSyncTimeout {
		c.abort(now, "craft_recycle_sync_timeout")
	}
	return false
}

func parseCraftRecycleReceipt(detail string) (itemCount, award int, ok bool) {
	for _, field := range strings.Fields(detail) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			continue
		}
		switch key {
		case "items":
			itemCount = parsed
		case "award":
			award = parsed
		}
	}
	return itemCount, award, itemCount > 0 && award > 0
}

func (c *CraftController) allowAction(now time.Time) bool {
	if !c.nextActionAt.IsZero() && now.Before(c.nextActionAt) {
		return false
	}
	if allowItemAction(c.limiter, now) {
		c.nextActionAt = time.Time{}
		return true
	}
	delay := c.actionRetry
	if delay <= 0 {
		delay = 500 * time.Millisecond
	}
	c.nextActionAt = now.Add(delay)
	return false
}

func (c *CraftController) planFingerprint() craftPlanFingerprint {
	if c == nil {
		return craftPlanFingerprint{}
	}
	fingerprint := craftPlanFingerprint{craftRevision: c.snapshotRevision}
	if c.inventory != nil {
		fingerprint.inventoryRevision = c.inventory.Revision()
	}
	if c.character != nil {
		state := c.character.State()
		fingerprint.resourceRevision = c.character.ResourceRevision()
		fingerprint.level = state.Level
		fingerprint.faction = state.Faction
		fingerprint.route = state.Route
		fingerprint.sex = state.Sex
		fingerprint.gatherPoint = state.GatherPoint
		fingerprint.makePoint = state.MakePoint
		fingerprint.hasLevel = state.HasLevel
		fingerprint.hasGatherPoint = state.HasGatherPoint
		fingerprint.hasMakePoint = state.HasMakePoint
	}
	return fingerprint
}

func (c *CraftController) clearNoCandidateBackoff() {
	if c == nil {
		return
	}
	c.noCandidateKind = 0
	c.noCandidateReason = ""
	c.noCandidateUntil = time.Time{}
	c.noCandidateFence = craftPlanFingerprint{}
}

func (c *CraftController) acquire(now time.Time) bool {
	if c.acquired || c.arbiter == nil {
		c.acquired = true
		return true
	}
	c.acquired = c.arbiter.Acquire("craft", now)
	return c.acquired
}

func (c *CraftController) release() {
	if c.acquired && c.arbiter != nil {
		c.arbiter.Release("craft")
	}
	c.acquired = false
}

// finish kết thúc goal hiện thời. [FIX_CRAFT_DAILY_EVIDENCE 2026-09-05] chỉ
// `completed == true` (goal đã chế đủ — đi qua CRAFT_OK với remaining <= 0, hoặc
// recycle sau goal kết thúc) mới được ghi state_daily — nguyên tắc "xong hẳn mới
// update DB". abort(), CRAFT_NO_CANDIDATE hay recycle-station không sẵn sàng đều
// là CHƯA XONG: ghi ở những đường đó là khoá cả ngày cho một việc chưa làm xong.
func (c *CraftController) finish(completed bool) {
	if completed && c.goal != nil && c.role != "" {
		day := gameStateServerDay(time.Now())
		switch c.goal.kind {
		case craftGoalEquipment, craftGoalFutureEquipment:
			if day != "" {
				gameStateMarkDailyDone(c.role, day, "craft_done")
			}
		case craftGoalShell:
			if day != "" {
				gameStateMarkDailyDone(c.role, day, "shell_swapped")
			}
		}
	}
	c.releaseRecycleStation()
	c.goal = nil
	c.hasSelected = false
	c.selected = CraftRecipe{}
	c.batchAttemptsLeft = 0
	c.clearWait("finish")
	c.recycleIDs = nil
	c.recycleIndex = 0
	c.recycleBatchIDs = nil
	c.recycleStoneBefore = 0
	c.recycleAfterGoal = false
	c.materialNeed = craftMaterialBatch{}
	c.materialEligibleAt = time.Time{}
	c.materialRevision = 0
	c.stationReady = false
	if c.shopTrigger != nil {
		c.shopTrigger.Reset()
	}
	c.release()
	c.blockedReason = ""
	c.blockedAt = time.Time{}
	c.blockStrikes = 0
}

func (c *CraftController) abort(now time.Time, reason string) {
	c.event("CRAFT_ABORTED", "reason", reason)
	c.lastFailureKind = c.GoalKind()
	c.lastFailureReason = reason
	c.autoEquipmentCount = 0
	c.autoShellCount = 0
	c.autoShellRecipeID = 0
	recycling := c.waiting == craftWaitRecycleStation || c.waiting == craftWaitRecycleReceipt
	equipmentGoal := c.goal != nil &&
		(c.goal.kind == craftGoalEquipment || c.goal.kind == craftGoalFutureEquipment)
	if !recycling && reason != "craft_recycle_unavailable" &&
		equipmentGoal && c.goal.attempts > 0 {
		c.batchAttemptsLeft = 0
		c.queueEligibleCraftRecycleItems(c.inventory.Snapshot())
		if c.startCraftRecycleIfNeeded(now, true) {
			return
		}
	}
	c.finish(false)
}

func (c *CraftController) block(now time.Time, reason string) {
	if reason != c.blockedReason || now.Sub(c.blockedAt) >= craftRetryBackoff {
		c.blockedReason = reason
		c.blockedAt = now
		c.blockStrikes++
		c.event("CRAFT_BLOCKED", "reason", reason,
			"retry_seconds", int(craftRetryBackoff.Seconds()),
			"strikes", c.blockStrikes)
		if c.blockStrikes >= craftBlockStrikeLimit {
			c.abort(now, "craft_goal_blocked:"+reason)
			return
		}
	}
	c.setWait(now, craftWaitBackoff, reason)
	c.release()
}

func (c *CraftController) event(name string, fields ...any) {
	if c.log != nil {
		c.log.Event(name, fields...)
	}
}

func (c *CraftController) error(name string, err error, fields ...any) {
	if c.log == nil {
		return
	}
	fields = append(fields, "error", err)
	c.log.Error(name, fields...)
}

// formatUint8List in danh sách hệ thành chuỗi gọn cho một cột log, rỗng thì trả
// "-" để cột không biến mất khi ghép dòng.
func formatUint8List(values []uint8) string {
	if len(values) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.Itoa(int(value)))
	}
	return strings.Join(parts, "/")
}

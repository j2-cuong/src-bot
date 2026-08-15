package botbehavior

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gslifeskill"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsshop"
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
	craftRetryBackoff      = 30 * time.Second
	craftRecycleMaxItems   = 256
	craftEquipmentBatchMax = 10
	craftBlockStrikeLimit  = 10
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
	kind      craftGoalKind
	recipeID  uint16
	remaining int
	attempts  int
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
	craftWaitCash
	craftWaitCashDependency
	craftWaitResult
	craftWaitPurchase
	craftWaitInventory
	craftWaitShop
	craftWaitBackoff
	craftWaitRecycleStation
	craftWaitRecycleReceipt
)

func (wait craftWait) name() string {
	switch wait {
	case craftWaitSkill:
		return "skill_receipt"
	case craftWaitCash:
		return "cash"
	case craftWaitCashDependency:
		return "cash_dependency"
	case craftWaitResult:
		return "craft_result"
	case craftWaitPurchase:
		return "purchase_receipt"
	case craftWaitInventory:
		return "inventory_sync"
	case craftWaitShop:
		return "shop_receipt"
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

type craftGoodsCashKey struct {
	shopID  int
	goodsID int
	count   int
}

func goodsCashKey(action craftAction) craftGoodsCashKey {
	return craftGoodsCashKey{shopID: action.shop.ShopID, goodsID: action.shop.GoodsID, count: action.count}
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

	goal            *craftGoal
	selected        CraftRecipe
	hasSelected     bool
	waiting         craftWait
	waitSince       time.Time
	shopThrottleAt  time.Time
	waitSkillID     int
	waitSkillLevel  int
	waitSkillRecipe uint16
	waitCashKey     craftGoodsCashKey
	waitRecipeID    uint16
	waitFinal       bool
	waitMaterial    CraftMaterial
	waitItemTarget  int
	waitProducts    []CraftProduct
	waitBaselines   []int
	waitBaselineIDs map[uint32]struct{}
	waitRequestID   string
	waitConfirmed   time.Time
	waitPollAt      time.Time
	waitShopID      int
	shopExitID      int
	waitLogged      bool
	approvedCash    craftGoodsCashKey
	cashNeedKey     craftGoodsCashKey
	cashNeedCost    uint64
	cashBaseline    uint64

	blockedReason string
	blockedAt     time.Time
	blockStrikes  int
	nextActionAt  time.Time
	actionRetry   time.Duration

	autoEquipmentCount int
	autoShellCount     int
	autoShellRecipeID  uint16
	lastFailureKind    craftGoalKind
	lastFailureReason  string
	batchAttemptsLeft  int
	noCandidateKind    craftGoalKind
	noCandidateReason  string
	noCandidateUntil   time.Time
	noCandidateFence   craftPlanFingerprint

	recycleIDs         []uint32
	recycleIndex       int
	recycleBatchIDs    []uint32
	recycleStoneBefore int
	recycleAfterGoal   bool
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
		log:            log,
		send:           send,
		character:      character,
		inventory:      inventory,
		operations:     operations,
		role:           role,
		arbiter:        arbiter,
		limiter:        limiter,
		shopTrigger:    shopTrigger,
		world:          world,
		mover:          mover,
		moneyBankSpots: moneyBankSpots,
		catalog:        catalog,
		recipes:        recipes,
		skillLevels:    make(map[int]int),
		knownRecipes:   make(map[uint16]bool),
		actionRetry:    craftActionRetryDelay(role),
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
	if c == nil || count < 1 {
		return fmt.Errorf("craft count must be positive")
	}
	if c.busy() {
		return ErrCraftBusy
	}
	if len(c.recipes) == 0 {
		return ErrNoCraftRecipeData
	}
	c.goal = &craftGoal{kind: craftGoalEquipment, remaining: count}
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
		c.waiting != craftWaitCashDependency
}

// InFlight remains true only while an already-issued craft-side request must
// be reconciled. It lets the bot finish a transaction if the map changes,
// without starting the next recipe outside a city or newbie village.
func (c *CraftController) InFlight() bool {
	if c == nil {
		return false
	}
	switch c.waiting {
	case craftWaitSkill, craftWaitCash, craftWaitResult, craftWaitShop:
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
	return c.waiting == craftWaitPurchase || c.waiting == craftWaitInventory ||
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

func (c *CraftController) WaitingForCash() bool {
	return c != nil && c.waiting == craftWaitCashDependency && c.cashNeedKey.shopID > 0 &&
		c.cashNeedKey.goodsID > 0 && c.cashNeedKey.count > 0 && c.cashNeedCost > 0
}

func (c *CraftController) CashRequirement() (craftGoodsCashKey, uint64, bool) {
	if !c.WaitingForCash() {
		return craftGoodsCashKey{}, 0, false
	}
	return c.cashNeedKey, c.cashNeedCost, true
}

func (c *CraftController) ResolveCashRequirement() bool {
	if !c.WaitingForCash() || c.character == nil {
		return false
	}
	state := c.character.State()
	if !state.HasCash || uint64(state.Cash) < c.cashNeedCost {
		return false
	}
	c.setWait(time.Now(), craftWaitNone, "cash_requirement_resolved")
	c.cashNeedKey = craftGoodsCashKey{}
	c.cashNeedCost = 0
	c.cashBaseline = 0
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
	recipe, ok := c.bestEquipmentRecipe(state)
	if !ok {
		return craftReadiness{reason: "no_matching_equipment_recipe"}
	}
	if !c.knownRecipes[recipe.ID] {
		return craftReadiness{reason: "recipe_not_known", recipe: recipe}
	}
	if recipe.RequiredSkillLevel > 0 && c.skillLevels[recipe.SkillID] < recipe.RequiredSkillLevel &&
		c.operations == nil {
		return craftReadiness{reason: "life_skill_admin_unavailable", recipe: recipe}
	}
	if _, _, err := c.nextMaterialAction(recipe); err != nil {
		return craftReadiness{reason: err.Error(), recipe: recipe}
	}
	requiredGather, requiredMake, ok := c.craftPointRequirement(recipe)
	if !ok {
		return craftReadiness{reason: "craft_dependency_plan_unavailable", recipe: recipe}
	}
	if uint64(state.GatherPoint) >= requiredGather && uint64(state.MakePoint) >= requiredMake {
		return craftReadiness{ready: true, recipe: recipe}
	}
	projectedGather := uint64(state.GatherPoint) + uint64(dailyBonus)
	projectedMake := uint64(state.MakePoint) + uint64(dailyBonus)
	if dailyBonus > 0 && projectedGather >= requiredGather && projectedMake >= requiredMake {
		return craftReadiness{needsDaily: true, reason: "daily_resource_required", recipe: recipe}
	}
	return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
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
	if reason, available := c.materialsAvailable(recipe); !available {
		return craftReadiness{reason: reason, recipe: recipe}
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
	if c.shopTrigger != nil {
		switch packet.Protocol {
		case gsitem.ProtocolUIScript:
			script, ok := gsitem.ParseUIScript(packet.Payload)
			if ok && c.shopTrigger.HandleDialog(script, now) {
				return true
			}
		case gsshop.ProtocolOpenSale:
			sale, ok := gsshop.ParseSaleBox(packet.Payload)
			if ok && c.shopTrigger.HandleSaleBox(sale, now) {
				return true
			}
		}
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
func (c *CraftController) Tick(now time.Time) bool {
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
		if c.hasPreparedEquipmentSlot(c.selected, c.character.State(), future) {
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
	action, found, err := c.nextMaterialAction(recipe)
	if err != nil {
		c.block(now, err.Error())
		return true
	}
	shopID := craftActionShopID(action, found)
	station, stationReady, err := c.ensureCraftStation(shopID, now)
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
	action, found, err = c.nextMaterialAction(recipe)
	if err != nil {
		c.block(now, err.Error())
		return true
	}
	shopID = craftActionShopID(action, found)
	station, stationReady, err = c.ensureCraftStation(shopID, now)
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
			"shop", shopID)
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
		switch action.kind {
		case craftActionBuy:
			c.executeMaterialBuy(action, now)
		case craftActionRecipe:
			if c.ensureRecipeReady(action.recipe, now) {
				c.executeRecipe(action.recipe, false, now)
			}
		}
		return true
	}
	c.executeRecipe(recipe, true, now)
	return true
}

func (c *CraftController) ensureCraftStation(shopID int,
	now time.Time) (craftStationSelection, bool, error) {
	if trigger, ok := c.shopTrigger.(craftStationTrigger); ok {
		ready, err := trigger.EnsureForAction(shopID, now)
		return trigger.CurrentStation(), ready, err
	}
	ready, err := c.shopTrigger.EnsureNearby(now)
	return craftStationSelection{
		TemplateID: materialVendorTemplateID,
		Name:       "legacy_material_vendor",
	}, ready, err
}

func craftActionShopID(action craftAction, found bool) int {
	if found && action.kind == craftActionBuy {
		return action.shop.ShopID
	}
	return 0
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
	selected, found := c.bestEquipmentRecipe(state)
	if c.goal.kind == craftGoalFutureEquipment {
		selected, found = c.bestFutureEquipmentRecipe(state)
	}
	if !found {
		reason := "no_matching_equipment_recipe"
		if c.goal.kind == craftGoalFutureEquipment {
			reason = "no_future_equipment_recipe"
		}
		kind := c.goal.kind
		c.noCandidateKind = kind
		c.noCandidateReason = reason
		c.noCandidateUntil = now.Add(craftRetryBackoff)
		c.noCandidateFence = c.planFingerprint()
		c.event("CRAFT_NO_CANDIDATE", "reason", reason, "goal", kind,
			"retry_seconds", int(craftRetryBackoff.Seconds()))
		c.finish()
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
	for _, item := range c.inventory.Snapshot() {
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
	if _, _, err := c.nextMaterialAction(recipe); err != nil {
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

func (c *CraftController) nextMaterialAction(recipe CraftRecipe) (craftAction, bool, error) {
	if c.catalog == nil {
		return craftAction{}, false, fmt.Errorf("craft_catalog_unavailable")
	}
	snapshot := c.inventory.Snapshot()
	for _, material := range recipe.Materials {
		if material.Count <= 0 {
			continue
		}
		available := countCraftMaterial(snapshot, material)
		if available < 0 {
			return craftAction{}, false, fmt.Errorf("craft_material_sync_incomplete")
		}
		missing := material.Count - available
		if missing <= 0 {
			continue
		}
		action, err := c.resolveMaterial(material, missing, snapshot, make(map[uint16]bool))
		if err != nil {
			return craftAction{}, false, err
		}
		return action, true, nil
	}
	return craftAction{}, false, nil
}

func (c *CraftController) resolveMaterial(material CraftMaterial, missing int,
	snapshot []gsitem.Item, visiting map[uint16]bool) (craftAction, error) {
	if missing < 1 {
		return craftAction{}, fmt.Errorf("invalid_material_deficit")
	}
	if item, ok := c.catalog.shopItems[material.Template]; ok && shopItemMatches(item, material) {
		return craftAction{kind: craftActionBuy, shop: item, material: material, count: missing}, nil
	}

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
	var producer CraftRecipe
	switch {
	case len(known) == 1:
		producer = known[0]
	case len(known) > 1:
		return craftAction{}, fmt.Errorf("material_%d_%d_%d_%d_producer_ambiguous",
			material.Template.Genre, material.Template.Detail,
			material.Template.Particular, material.Template.Level)
	case len(compatible) == 1:
		producer = compatible[0]
	case len(compatible) > 1:
		return craftAction{}, fmt.Errorf("material_%d_%d_%d_%d_producer_ambiguous",
			material.Template.Genre, material.Template.Detail,
			material.Template.Particular, material.Template.Level)
	default:
		if material.Template == soulStoneTemplate && material.RequireUnbound {
			return craftAction{}, fmt.Errorf("unbound_soul_stone_insufficient")
		}
		return craftAction{}, fmt.Errorf("material_%d_%d_%d_%d_source_unavailable",
			material.Template.Genre, material.Template.Detail,
			material.Template.Particular, material.Template.Level)
	}
	if visiting[producer.ID] {
		return craftAction{}, fmt.Errorf("material_recipe_cycle_%d", producer.ID)
	}
	visiting[producer.ID] = true
	defer delete(visiting, producer.ID)

	for _, input := range producer.Materials {
		if input.Count <= 0 {
			continue
		}
		if missing > math.MaxInt/input.Count {
			return craftAction{}, fmt.Errorf("material_count_overflow")
		}
		required := input.Count * missing
		available := countCraftMaterial(snapshot, input)
		if available < 0 {
			return craftAction{}, fmt.Errorf("craft_material_sync_incomplete")
		}
		deficit := required - available
		if deficit <= 0 {
			continue
		}
		return c.resolveMaterial(input, deficit, snapshot, visiting)
	}
	return craftAction{kind: craftActionRecipe, recipe: producer}, nil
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

func (c *CraftController) executeMaterialBuy(action craftAction, now time.Time) {
	if action.count < 1 || action.count > math.MaxUint16 || action.shop.ShopID <= 0 ||
		action.shop.GoodsID <= 0 || action.shop.Price == 0 {
		c.block(now, "material_purchase_invalid")
		return
	}
	if uint64(action.count) > math.MaxUint64/action.shop.Price {
		c.block(now, "material_purchase_cost_overflow")
		return
	}
	cost := uint64(action.count) * action.shop.Price
	material := action.material
	if material.Template != action.shop.Template {
		c.block(now, "material_purchase_template_mismatch")
		return
	}
	if countCraftMaterial(c.inventory.Snapshot(), material) < 0 {
		c.block(now, "craft_material_sync_incomplete")
		return
	}
	if c.shopTrigger == nil {
		c.block(now, "material_shop_trigger_unavailable")
		return
	}
	// Remember the SALE_BOX shop index as soon as this action starts. The shop
	// can already be open while waiting for cash or a purchase receipt.
	c.shopExitID = action.shop.ShopID
	packet, ready, err := c.shopTrigger.NextPacket(action.shop.ShopID, now)
	if err != nil {
		c.abort(now, err.Error())
		return
	}
	if packet != nil {
		if !c.allowAction(now) {
			return
		}
		if err := c.send.Send(packet); err != nil {
			if SendThrottled(err) {
				return
			}
			c.error("CRAFT_SHOP_SEND_FAIL", err, "shop", action.shop.ShopID)
			c.abort(now, "material_shop_send_failed")
			return
		}
		c.shopTrigger.MarkPacketSent(now)
		c.setWait(now, craftWaitShop, "shop_packet_sent")
		c.shopThrottleAt = time.Time{}
		c.waitShopID = action.shop.ShopID
		return
	}
	if !ready {
		c.setWait(now, craftWaitShop, "shop_receipt_pending")
		c.shopThrottleAt = time.Time{}
		c.waitShopID = action.shop.ShopID
		return
	}
	state := c.character.State()
	if !state.HasCash {
		c.block(now, "cash_unknown")
		return
	}
	key := goodsCashKey(action)
	if uint64(state.Cash) < cost {
		c.setWait(now, craftWaitCashDependency, "cash_dependency")
		c.cashNeedKey = key
		c.cashNeedCost = cost
		c.cashBaseline = c.character.CashRevision()
		c.release()
		c.event("CRAFT_CASH_REQUIRED", "shop", action.shop.ShopID,
			"goods", action.shop.GoodsID, "count", action.count, "current", state.Cash,
			"local_cost", cost)
		return
	}
	packet, err = gsshop.BuildBuyItem(action.shop.BuyIndex, action.count)
	if err != nil {
		c.error("CRAFT_BUY_BUILD_FAIL", err, "shop", action.shop.ShopID,
			"index", action.shop.BuyIndex, "count", action.count)
		return
	}
	baseline := countCraftMaterial(c.inventory.Snapshot(), material)
	if baseline < 0 {
		c.block(now, "craft_material_sync_incomplete")
		return
	}
	if !c.allowAction(now) {
		return
	}
	if err := c.send.Send(packet); err != nil {
		if SendThrottled(err) {
			return
		}
		c.error("CRAFT_BUY_SEND_FAIL", err, "shop", action.shop.ShopID,
			"goods", action.shop.GoodsID, "index", action.shop.BuyIndex)
		c.abort(now, "material_purchase_send_failed")
		return
	}
	c.setWait(now, craftWaitPurchase, "purchase_sent")
	c.waitMaterial = material
	c.waitItemTarget = baseline + action.count
	c.approvedCash = craftGoodsCashKey{}
	c.cashNeedKey = craftGoodsCashKey{}
	c.cashNeedCost = 0
	c.cashBaseline = 0
	c.event("CRAFT_BUY_SENT", "shop", action.shop.ShopID, "goods", action.shop.GoodsID,
		"index", action.shop.BuyIndex, "count", action.count, "local_cost", cost)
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
	case craftWaitCash:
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
	case craftWaitPurchase:
		observed := countCraftMaterial(c.inventory.Snapshot(), c.waitMaterial)
		if observed >= c.waitItemTarget {
			c.event("CRAFT_BUY_SYNCED", "target", c.waitItemTarget)
			if !c.closeMaterialShop(now) {
				return false
			}
			c.clearWait("inventory_receipt_reconciled")
			return false
		}
		if now.Sub(c.waitSince) >= craftPurchaseTimeout {
			c.event("CRAFT_BUY_TIMEOUT", "target", c.waitItemTarget, "observed", observed,
				"template", fmt.Sprintf("%d:%d:%d:%d", c.waitMaterial.Template.Genre,
					c.waitMaterial.Template.Detail, c.waitMaterial.Template.Particular,
					c.waitMaterial.Template.Level),
				"require_bound", c.waitMaterial.RequireBound,
				"require_unbound", c.waitMaterial.RequireUnbound)
			c.abort(now, "material_purchase_timeout")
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
	case craftWaitShop:
		return c.reconcileShopWait(now)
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
	status, detail, found := c.operations.OperationStatus(c.waitRequestID)
	if !found && now.Sub(c.waitSince) >= craftOperationTimeout {
		c.event("CRAFT_ADMIN_TIMEOUT", "request", c.waitRequestID)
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
	case craftWaitCash:
		if c.waitCashKey.shopID <= 0 || c.waitCashKey.goodsID <= 0 || c.waitCashKey.count <= 0 {
			return false
		}
		c.approvedCash = c.waitCashKey
		c.event("CRAFT_CASH_APPROVED", "shop", c.waitCashKey.shopID,
			"goods", c.waitCashKey.goodsID, "count", c.waitCashKey.count,
			"request", c.waitRequestID)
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

func (c *CraftController) reconcileShopWait(now time.Time) bool {
	if c.shopTrigger == nil || c.waitShopID == 0 {
		c.abort(now, "material_shop_tracking_unavailable")
		return false
	}
	if !c.shopThrottleAt.IsZero() {
		throttledFor := now.Sub(c.shopThrottleAt)
		if throttledFor > 0 {
			c.waitSince = c.waitSince.Add(throttledFor)
		}
		c.shopThrottleAt = now
	}
	if now.Sub(c.waitSince) >= craftShopTimeout {
		c.event("CRAFT_SHOP_TIMEOUT", "shop", c.waitShopID)
		c.abort(now, "material_shop_timeout")
		return false
	}
	packet, ready, err := c.shopTrigger.NextPacket(c.waitShopID, now)
	if err != nil {
		c.abort(now, err.Error())
		return false
	}
	if ready {
		c.clearWait("shop_receipt_confirmed")
		return false
	}
	if packet == nil || !c.acquire(now) {
		return false
	}
	if !c.allowAction(now) {
		return false
	}
	if err := c.send.Send(packet); err != nil {
		if SendThrottled(err) {
			c.shopThrottleAt = now
			return false
		}
		c.shopThrottleAt = time.Time{}
		c.error("CRAFT_SHOP_SEND_FAIL", err, "shop", c.waitShopID)
		c.abort(now, "material_shop_send_failed")
		return false
	}
	c.shopThrottleAt = time.Time{}
	c.shopTrigger.MarkPacketSent(now)
	return true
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
					c.finish()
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
			c.finish()
		}
		return
	}
	c.event("CRAFT_MATERIAL_OK", "recipe", recipeID, "quality_rate", product.Rate,
		"genre", product.Template.Genre, "detail", product.Template.Detail,
		"particular", product.Template.Particular, "level", product.Template.Level,
		"inventory_inferred", inferred)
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
		"shop", c.waitShopID,
		"recycle_index", c.recycleIndex)
}

func (c *CraftController) clearWait(reason string) {
	c.setWait(time.Now(), craftWaitNone, reason)
	c.waitSince = time.Time{}
	c.shopThrottleAt = time.Time{}
	c.waitSkillID = 0
	c.waitSkillLevel = 0
	c.waitSkillRecipe = 0
	c.waitCashKey = craftGoodsCashKey{}
	c.waitRecipeID = 0
	c.waitFinal = false
	c.waitMaterial = CraftMaterial{}
	c.waitItemTarget = 0
	c.waitProducts = c.waitProducts[:0]
	c.waitBaselines = c.waitBaselines[:0]
	c.waitBaselineIDs = nil
	c.waitRequestID = ""
	c.waitConfirmed = time.Time{}
	c.waitPollAt = time.Time{}
	c.waitShopID = 0
	c.shopExitID = 0
	c.waitLogged = false
}

// closeMaterialShop releases the server-side shop lock before the workflow
// asks Mover to leave the vendor. GameServer rejects c2s_npcwalk/c2s_npcrun
// while KPlayer::m_BuyInfo still points at an open NPC shop.
func (c *CraftController) closeMaterialShop(now time.Time) bool {
	if c == nil || c.shopExitID == 0 {
		return true
	}
	if !c.allowAction(now) {
		return false
	}
	if err := c.send.Send(gsshop.BuildShopExit(int32(c.shopExitID))); err != nil {
		if SendThrottled(err) {
			return false
		}
		c.error("CRAFT_SHOP_EXIT_SEND_FAIL", err, "shop", c.shopExitID)
		c.abort(now, "material_shop_exit_failed")
		return false
	}
	c.event("CRAFT_SHOP_EXIT_SENT", "shop", c.shopExitID)
	c.shopExitID = 0
	if c.shopTrigger != nil {
		c.shopTrigger.Reset()
	}
	return true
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
	ready, err := ensureNearNPCStation(c.world, c.mover, c.moneyBankSpots,
		moneyBankTemplateID, now, "at_money_bank")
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
		if c.recycleAfterGoal {
			c.finish()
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

func (c *CraftController) reconcileRecycleReceipt(now time.Time) bool {
	if c.operations == nil || c.waitRequestID == "" {
		c.abort(now, "craft_recycle_tracking_unavailable")
		return false
	}
	if !c.waitPollAt.IsZero() && now.Before(c.waitPollAt) {
		return false
	}
	c.waitPollAt = now.Add(craftAdminPollInterval)
	status, detail, found := c.operations.OperationStatus(c.waitRequestID)
	if !found && now.Sub(c.waitSince) >= craftOperationTimeout {
		c.event("CRAFT_RECYCLE_TIMEOUT", "request", c.waitRequestID)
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

func (c *CraftController) finish() {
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
	c.approvedCash = craftGoodsCashKey{}
	c.cashNeedKey = craftGoodsCashKey{}
	c.cashNeedCost = 0
	c.cashBaseline = 0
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
	c.finish()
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

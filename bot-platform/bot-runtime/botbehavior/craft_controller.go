package botbehavior

import (
	"errors"
	"fmt"
	"math"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gschar"
	"kiemthe/bot-platform/bot-runtime/gsequip"
	"kiemthe/bot-platform/bot-runtime/gsfaction"
	"kiemthe/bot-platform/bot-runtime/gsitem"
	"kiemthe/bot-platform/bot-runtime/gslifeskill"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsshop"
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
	craftPurchaseTimeout   = 20 * time.Second
	craftShopTimeout       = 45 * time.Second
	craftRetryBackoff      = 30 * time.Second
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
	craftGoalShell
)

type craftGoal struct {
	kind      craftGoalKind
	recipeID  uint16
	remaining int
	attempts  int
}

type craftWait uint8

const (
	craftWaitNone craftWait = iota
	craftWaitSkill
	craftWaitCash
	craftWaitResult
	craftWaitPurchase
	craftWaitInventory
	craftWaitShop
	craftWaitBackoff
)

type craftActionKind uint8

const (
	craftActionNone craftActionKind = iota
	craftActionBuy
	craftActionRecipe
)

type craftAction struct {
	kind   craftActionKind
	shop   CraftShopItem
	count  int
	recipe CraftRecipe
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
	log         *botlog.Logger
	send        Sender
	character   *gschar.Tracker
	inventory   *gsitem.Inventory
	operations  AdminOperations
	role        string
	arbiter     *ItemOperationArbiter
	limiter     *OperationLimiter
	shopTrigger CraftShopTrigger
	acquired    bool

	catalog      *CraftCatalog
	recipes      map[uint16]CraftRecipe
	skillLevels  map[int]int
	knownRecipes map[uint16]bool

	goal           *craftGoal
	selected       CraftRecipe
	hasSelected    bool
	waiting        craftWait
	waitSince      time.Time
	waitSkillID    int
	waitSkillLevel int
	waitCashKey    craftGoodsCashKey
	waitRecipeID   uint16
	waitFinal      bool
	waitMaterial   CraftMaterial
	waitItemTarget int
	waitProducts   []CraftProduct
	waitBaselines  []int
	waitRequestID  string
	waitConfirmed  time.Time
	waitPollAt     time.Time
	waitShopID     int
	waitLogged     bool
	approvedCash   craftGoodsCashKey

	blockedReason string
	blockedAt     time.Time
	nextActionAt  time.Time
	actionRetry   time.Duration

	autoEquipmentCount int
	autoShellCount     int
	autoShellRecipeID  uint16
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
	limiter *OperationLimiter, shopTrigger CraftShopTrigger) *CraftController {
	var recipes map[uint16]CraftRecipe
	if catalog != nil {
		recipes = catalog.recipes
	}
	return &CraftController{
		log:          log,
		send:         send,
		character:    character,
		inventory:    inventory,
		operations:   operations,
		role:         role,
		arbiter:      arbiter,
		limiter:      limiter,
		shopTrigger:  shopTrigger,
		catalog:      catalog,
		recipes:      recipes,
		skillLevels:  make(map[int]int),
		knownRecipes: make(map[uint16]bool),
		actionRetry:  craftActionRetryDelay(role),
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

// Active reports whether craft currently owns the item workflow. Transaction
// waits remain exclusive; only a pre-transaction retry backoff yields.
func (c *CraftController) Active() bool {
	return c != nil && c.busy() && c.waiting != craftWaitBackoff
}

// InFlight remains true only while an already-issued craft-side request must
// be reconciled. It lets the bot finish a transaction if the map changes,
// without starting the next recipe outside a city or newbie village.
func (c *CraftController) InFlight() bool {
	return c != nil && c.waiting != craftWaitNone && c.waiting != craftWaitBackoff
}

func (c *CraftController) busy() bool {
	return c != nil && (c.goal != nil || c.autoEquipmentCount > 0 || c.autoShellCount > 0)
}

func (c *CraftController) Busy() bool { return c.busy() }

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
	if state.GatherPoint >= recipe.GatherCost && state.MakePoint >= recipe.MakeCost {
		return craftReadiness{ready: true, recipe: recipe}
	}
	projectedGather := uint64(state.GatherPoint) + uint64(dailyBonus)
	projectedMake := uint64(state.MakePoint) + uint64(dailyBonus)
	if dailyBonus > 0 && projectedGather >= uint64(recipe.GatherCost) &&
		projectedMake >= uint64(recipe.MakeCost) {
		return craftReadiness{needsDaily: true, reason: "daily_resource_required", recipe: recipe}
	}
	return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
}

func (c *CraftController) shellReadiness(recipeID uint16) craftReadiness {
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
	if state.GatherPoint < recipe.GatherCost || state.MakePoint < recipe.MakeCost {
		return craftReadiness{reason: "life_points_insufficient", recipe: recipe}
	}
	return craftReadiness{ready: true, recipe: recipe}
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
	case gslifeskill.EventDeleteSkill:
		delete(c.skillLevels, int(event.SkillID))
	case gslifeskill.EventAddRecipe:
		c.knownRecipes[uint16(event.RecipeID)] = true
	case gslifeskill.EventDeleteRecipe:
		delete(c.knownRecipes, uint16(event.RecipeID))
	case gslifeskill.EventProductResult:
		if c.waiting != craftWaitResult || uint16(event.RecipeID) != c.waitRecipeID {
			break
		}
		if event.Result > 0 {
			c.waiting = craftWaitInventory
			c.waitSince = now
			c.waitLogged = false
			c.event("CRAFT_RESULT_OK", "recipe", event.RecipeID,
				"outputs", len(c.waitProducts), "material_step", !c.waitFinal)
			if product, ready := c.completedRecipeProduct(c.inventory.Snapshot()); ready {
				c.completeRecipe(product, false)
			}
		} else {
			c.event("CRAFT_REJECTED", "recipe", event.RecipeID, "result", event.Result)
			c.abort("recipe_rejected")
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
	if !c.acquire(now) {
		return false
	}
	if !c.hasSelected {
		if !c.selectRecipe(now) {
			return false
		}
	}
	recipe := c.selected
	if !c.ensureRecipeReady(recipe, now) {
		return true
	}
	action, found, err := c.nextMaterialAction(recipe)
	if err != nil {
		c.block(now, err.Error())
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

func (c *CraftController) ensureRecipeReady(recipe CraftRecipe, now time.Time) bool {
	state := c.character.State()
	if recipe.RequiredSkillLevel > 0 && recipe.SkillID > 0 {
		current := c.skillLevels[recipe.SkillID]
		if current < recipe.RequiredSkillLevel {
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
				c.abort("life_skill_request_failed")
				return false
			}
			c.waiting = craftWaitSkill
			c.waitSince = now
			c.waitSkillID = recipe.SkillID
			c.waitSkillLevel = recipe.RequiredSkillLevel
			c.waitRequestID = requestID
			c.waitPollAt = now.Add(craftAdminPollInterval)
			c.event("CRAFT_SKILL_REQUESTED", "recipe", recipe.ID, "skill", recipe.SkillID,
				"target", recipe.RequiredSkillLevel, "request", requestID)
			return false
		}
	}
	if !c.knownRecipes[recipe.ID] {
		c.block(now, "recipe_not_known")
		return false
	}
	if recipe.GatherCost > 0 && !state.HasGatherPoint || recipe.MakeCost > 0 && !state.HasMakePoint {
		c.block(now, "life_points_unknown")
		return false
	}
	if state.GatherPoint < recipe.GatherCost || state.MakePoint < recipe.MakeCost {
		if c.goal != nil && c.goal.attempts > 0 {
			c.abort("life_points_exhausted")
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
	for index, product := range products {
		baseline := countCraftMaterial(snapshot, craftProductMaterial(product))
		if baseline < 0 {
			c.block(now, "craft_product_sync_incomplete")
			return
		}
		baselines[index] = baseline
	}
	if err := c.send.Send(gslifeskill.BuildDoRecipe(recipe.ID)); err != nil {
		c.error("CRAFT_SEND_FAIL", err, "recipe", recipe.ID)
		c.abort("recipe_send_failed")
		return
	}
	c.waiting = craftWaitResult
	c.waitSince = now
	c.waitRecipeID = recipe.ID
	c.waitFinal = final
	c.waitProducts = append(c.waitProducts[:0], products...)
	c.waitBaselines = append(c.waitBaselines[:0], baselines...)
	expectedRate := 0
	if final && c.goal != nil && c.goal.kind == craftGoalEquipment {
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
	if !found {
		c.block(now, "no_matching_equipment_recipe")
		return false
	}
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
		orangeProduct, hasOrangeFourPercent := orangeFourPercentEquipmentProduct(recipe)
		if !hasOrangeFourPercent {
			continue
		}
		recipe.Product = orangeProduct.Template
		recipe.ProductBound = orangeProduct.Bound
		recipe.Series = orangeProduct.Series
		level, faction, series, category, ok := craftRequirement(recipe, who)
		if !ok || level == 0 || level > state.Level || series == 0 || series != who.Series {
			continue
		}
		if faction != 0 && faction != state.Faction {
			continue
		}
		recipe.RequiredLevel = level
		recipe.Faction = faction
		recipe.Series = series
		recipe.WeaponCategory = category
		if gsitem.IsWeaponDetail(recipe.Product.Detail) && category != routeInfo.WeaponCategory {
			continue
		}
		if !found || strongerCraftRecipe(recipe, selected) {
			selected = recipe
			found = true
		}
	}
	return selected, found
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
		return craftAction{kind: craftActionBuy, shop: item, count: missing}, nil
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
	material := CraftMaterial{
		Template:       action.shop.Template,
		Series:         action.shop.Series,
		Count:          action.count,
		RequireBound:   action.shop.Bound,
		RequireUnbound: !action.shop.Bound,
	}
	if countCraftMaterial(c.inventory.Snapshot(), material) < 0 {
		c.block(now, "craft_material_sync_incomplete")
		return
	}
	if c.shopTrigger == nil {
		c.block(now, "material_shop_trigger_unavailable")
		return
	}
	packet, ready, err := c.shopTrigger.NextPacket(action.shop.ShopID, now)
	if err != nil {
		c.abort(err.Error())
		return
	}
	if packet != nil {
		if !c.allowAction(now) {
			return
		}
		if err := c.send.Send(packet); err != nil {
			c.error("CRAFT_SHOP_SEND_FAIL", err, "shop", action.shop.ShopID)
			c.abort("material_shop_send_failed")
			return
		}
		c.shopTrigger.MarkPacketSent(now)
		c.waiting = craftWaitShop
		c.waitSince = now
		c.waitShopID = action.shop.ShopID
		return
	}
	if !ready {
		c.waiting = craftWaitShop
		c.waitSince = now
		c.waitShopID = action.shop.ShopID
		return
	}
	state := c.character.State()
	if !state.HasCash {
		c.block(now, "cash_unknown")
		return
	}
	key := goodsCashKey(action)
	if uint64(state.Cash) < cost && c.approvedCash != key {
		c.approvedCash = craftGoodsCashKey{}
		if c.operations == nil {
			c.block(now, "craft_cash_admin_unavailable")
			return
		}
		if !c.allowAction(now) {
			return
		}
		requestID, err := c.operations.RequestCraftGoodsCash(c.role,
			action.shop.ShopID, action.shop.GoodsID, action.count, now)
		if err != nil {
			c.error("CRAFT_CASH_REQUEST_FAIL", err, "shop", action.shop.ShopID,
				"goods", action.shop.GoodsID, "count", action.count)
			c.abort("craft_cash_request_failed")
			return
		}
		c.waiting = craftWaitCash
		c.waitSince = now
		c.waitCashKey = key
		c.waitRequestID = requestID
		c.waitPollAt = now.Add(craftAdminPollInterval)
		c.event("CRAFT_CASH_REQUESTED", "shop", action.shop.ShopID,
			"goods", action.shop.GoodsID, "count", action.count, "current", state.Cash,
			"local_cost", cost, "request", requestID)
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
		c.error("CRAFT_BUY_SEND_FAIL", err, "shop", action.shop.ShopID,
			"goods", action.shop.GoodsID, "index", action.shop.BuyIndex)
		c.abort("material_purchase_send_failed")
		return
	}
	c.waiting = craftWaitPurchase
	c.waitSince = now
	c.waitMaterial = material
	c.waitItemTarget = baseline + action.count
	c.approvedCash = craftGoodsCashKey{}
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
			c.completeRecipe(product, true)
			return false
		}
		if now.Sub(c.waitSince) >= craftResultTimeout {
			c.event("CRAFT_RESULT_TIMEOUT", "recipe", c.waitRecipeID)
			c.abort("recipe_result_timeout")
			return false
		}
	case craftWaitPurchase:
		if countCraftMaterial(c.inventory.Snapshot(), c.waitMaterial) >= c.waitItemTarget {
			c.event("CRAFT_BUY_SYNCED", "target", c.waitItemTarget)
			c.clearWait()
			return false
		}
		if now.Sub(c.waitSince) >= craftPurchaseTimeout {
			c.event("CRAFT_BUY_TIMEOUT", "target", c.waitItemTarget)
			c.abort("material_purchase_timeout")
			return false
		}
	case craftWaitInventory:
		if product, ready := c.completedRecipeProduct(c.inventory.Snapshot()); ready {
			c.completeRecipe(product, false)
			return false
		}
		if now.Sub(c.waitSince) >= craftInventoryTimeout {
			c.event("CRAFT_INVENTORY_TIMEOUT", "recipe", c.waitRecipeID)
			c.abort("crafted_item_sync_timeout")
			return false
		}
	case craftWaitShop:
		return c.reconcileShopWait(now)
	case craftWaitBackoff:
		if now.Sub(c.waitSince) >= craftRetryBackoff {
			c.clearWait()
		}
		return false
	}
	if !c.waitLogged && now.Sub(c.waitSince) >= 30*time.Second {
		c.waitLogged = true
		c.event("CRAFT_WAITING", "state", c.waiting, "seconds", int(now.Sub(c.waitSince).Seconds()))
	}
	return false
}

func (c *CraftController) reconcileAdminReceipt(now time.Time) bool {
	if c.operations == nil || c.waitRequestID == "" {
		c.abort("admin_request_tracking_unavailable")
		return false
	}
	if !c.waitPollAt.IsZero() && now.Before(c.waitPollAt) {
		return false
	}
	c.waitPollAt = now.Add(craftAdminPollInterval)
	status, detail, found := c.operations.OperationStatus(c.waitRequestID)
	if found && status != "OK" {
		c.event("CRAFT_ADMIN_RESULT", "request", c.waitRequestID,
			"status", status, "detail", detail)
		c.abort("admin_request_rejected")
		return false
	}
	if found {
		if c.waitConfirmed.IsZero() {
			c.waitConfirmed = now
			c.event("CRAFT_ADMIN_RESULT", "request", c.waitRequestID,
				"status", status, "detail", detail)
		}
		if c.adminTargetReady() {
			c.clearWait()
			return false
		}
		if now.Sub(c.waitConfirmed) >= craftAdminSyncTimeout {
			c.event("CRAFT_ADMIN_SYNC_TIMEOUT", "request", c.waitRequestID,
				"state", c.waiting)
			c.abort("admin_result_sync_timeout")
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

func (c *CraftController) adminTargetReady() bool {
	switch c.waiting {
	case craftWaitSkill:
		if c.skillLevels[c.waitSkillID] < c.waitSkillLevel {
			return false
		}
		c.event("CRAFT_SKILL_SYNCED", "skill", c.waitSkillID, "level", c.waitSkillLevel,
			"request", c.waitRequestID)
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

func (c *CraftController) reconcileShopWait(now time.Time) bool {
	if c.shopTrigger == nil || c.waitShopID == 0 {
		c.abort("material_shop_tracking_unavailable")
		return false
	}
	if now.Sub(c.waitSince) >= craftShopTimeout {
		c.event("CRAFT_SHOP_TIMEOUT", "shop", c.waitShopID)
		c.abort("material_shop_timeout")
		return false
	}
	packet, ready, err := c.shopTrigger.NextPacket(c.waitShopID, now)
	if err != nil {
		c.abort(err.Error())
		return false
	}
	if ready {
		c.clearWait()
		return false
	}
	if packet == nil || !c.acquire(now) {
		return false
	}
	if !c.allowAction(now) {
		return false
	}
	if err := c.send.Send(packet); err != nil {
		c.error("CRAFT_SHOP_SEND_FAIL", err, "shop", c.waitShopID)
		c.abort("material_shop_send_failed")
		return false
	}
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

func (c *CraftController) completeRecipe(product CraftProduct, inferred bool) {
	recipeID := c.waitRecipeID
	final := c.waitFinal
	c.clearWait()
	if final {
		if c.goal == nil || c.goal.remaining <= 0 {
			c.abort("craft_goal_state_invalid")
			return
		}
		c.goal.attempts++
		if c.goal.kind == craftGoalEquipment && product.Rate != 4 {
			c.event("CRAFT_QUALITY_SKIPPED", "recipe", recipeID,
				"quality_rate", product.Rate, "genre", product.Template.Genre,
				"detail", product.Template.Detail, "particular", product.Template.Particular,
				"level", product.Template.Level, "remaining", c.goal.remaining,
				"inventory_inferred", inferred)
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

func (c *CraftController) clearWait() {
	c.waiting = craftWaitNone
	c.waitSince = time.Time{}
	c.waitSkillID = 0
	c.waitSkillLevel = 0
	c.waitCashKey = craftGoodsCashKey{}
	c.waitRecipeID = 0
	c.waitFinal = false
	c.waitMaterial = CraftMaterial{}
	c.waitItemTarget = 0
	c.waitProducts = c.waitProducts[:0]
	c.waitBaselines = c.waitBaselines[:0]
	c.waitRequestID = ""
	c.waitConfirmed = time.Time{}
	c.waitPollAt = time.Time{}
	c.waitShopID = 0
	c.waitLogged = false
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
	c.clearWait()
	c.approvedCash = craftGoodsCashKey{}
	if c.shopTrigger != nil {
		c.shopTrigger.Reset()
	}
	c.release()
	c.blockedReason = ""
	c.blockedAt = time.Time{}
}

func (c *CraftController) abort(reason string) {
	c.event("CRAFT_ABORTED", "reason", reason)
	c.autoEquipmentCount = 0
	c.autoShellCount = 0
	c.autoShellRecipeID = 0
	c.finish()
}

func (c *CraftController) block(now time.Time, reason string) {
	if reason != c.blockedReason || now.Sub(c.blockedAt) >= craftRetryBackoff {
		c.blockedReason = reason
		c.blockedAt = now
		c.event("CRAFT_BLOCKED", "reason", reason,
			"retry_seconds", int(craftRetryBackoff.Seconds()))
	}
	c.waiting = craftWaitBackoff
	c.waitSince = now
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

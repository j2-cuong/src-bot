package botbehavior

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"kiemthe/bot-platform/bot-runtime/gsitem"
)

const (
	craftRecipeRelativePath  = "setting/lifeskill/recipe.txt"
	craftSkillRelativePath   = "setting/lifeskill/skills_compose.txt"
	craftRecipePackagePath   = "bot-data/lifeskill/recipe.txt"
	craftSkillPackagePath    = "bot-data/lifeskill/skills_compose.txt"
	craftBuySellRelativePath = "setting/shop/buysell.txt"
	craftGoodsRelativePath   = "setting/shop/goods.txt"
	craftStuffRelativePath   = "setting/item/001/other/stuffitem.txt"
	craftBuySellPackagePath  = "bot-data/shop/buysell.txt"
	craftGoodsPackagePath    = "bot-data/shop/goods.txt"
	craftStuffPackagePath    = "bot-data/item/stuffitem.txt"
)

// LoadCraftCatalog loads the deployed GameServer tables once for reuse by all
// bot sessions. All recipes are retained so equipment materials can be
// resolved recursively; only equipment and verified shells are final goals.
func LoadCraftCatalog(gameServerDir string) (*CraftCatalog, error) {
	skillPath := craftSettingPath(gameServerDir, craftSkillRelativePath, craftSkillPackagePath)
	genes, err := loadLifeSkillGenes(skillPath)
	if err != nil {
		return nil, err
	}
	path := craftSettingPath(gameServerDir, craftRecipeRelativePath, craftRecipePackagePath)
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open craft recipe table: %w", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	if !scanner.Scan() {
		return nil, fmt.Errorf("read craft recipe header: %w", scanner.Err())
	}
	header := tabHeader(scanner.Text())
	required := []string{
		"ID", "Belong", "SkillLevel", "Cost",
		"Produce1Genre", "Produce1Detail", "Produce1Parti", "Produce1Level",
		"Produce1Luck", "Produce1Series", "Produce1Bind", "Produce1Rate",
		"Produce2Genre", "Produce2Detail", "Produce2Parti", "Produce2Level",
		"Produce2Luck", "Produce2Series", "Produce2Bind", "Produce2Rate",
		"Produce3Genre", "Produce3Detail", "Produce3Parti", "Produce3Level",
		"Produce3Luck", "Produce3Series", "Produce3Bind", "Produce3Rate",
	}
	for _, name := range required {
		if _, ok := header[name]; !ok {
			return nil, fmt.Errorf("craft recipe table is missing column %q", name)
		}
	}

	recipes := make([]CraftRecipe, 0, 1800)
	usable := 0
	lineNumber := 1
	for scanner.Scan() {
		lineNumber++
		cells := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		id, err := tabUint(cells, header, "ID", 16)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		productGenre, err := tabUint(cells, header, "Produce1Genre", 8)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		recipe, err := parseCraftRecipe(cells, header, genes)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		recipes = append(recipes, recipe)
		if gsitem.IsEquipGenre(uint8(productGenre)) || isShellRecipe(uint16(id)) {
			usable++
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read craft recipe table: %w", err)
	}
	if usable == 0 {
		return nil, ErrNoCraftRecipeData
	}
	catalog := NewCraftCatalog(recipes)
	shopItems, err := loadCraftShopItems(gameServerDir)
	if err != nil {
		return nil, err
	}
	catalog.shopItems = shopItems
	return catalog, nil
}

func craftSettingPath(gameServerDir, liveRelative, packageRelative string) string {
	live := filepath.Join(gameServerDir, filepath.FromSlash(liveRelative))
	if _, err := os.Stat(live); err == nil {
		return live
	}
	return filepath.Join(gameServerDir, filepath.FromSlash(packageRelative))
}

func loadLifeSkillGenes(path string) (map[int]int, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open life-skill table: %w", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return nil, fmt.Errorf("read life-skill header: %w", scanner.Err())
	}
	header := tabHeader(scanner.Text())
	if _, ok := header["ID"]; !ok {
		return nil, fmt.Errorf("life-skill table is missing column %q", "ID")
	}
	if _, ok := header["Gene"]; !ok {
		return nil, fmt.Errorf("life-skill table is missing column %q", "Gene")
	}
	genes := make(map[int]int, 11)
	lineNumber := 1
	for scanner.Scan() {
		lineNumber++
		cells := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		id, err := tabUint(cells, header, "ID", 16)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		gene, err := tabUint(cells, header, "Gene", 8)
		if err != nil || gene > 1 {
			if err == nil {
				err = fmt.Errorf("Gene must be 0 or 1")
			}
			return nil, recipeCellError(path, lineNumber, err)
		}
		genes[int(id)] = int(gene)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read life-skill table: %w", err)
	}
	return genes, nil
}

func parseCraftRecipe(cells []string, header map[string]int, genes map[int]int) (CraftRecipe, error) {
	id, err := tabUint(cells, header, "ID", 16)
	if err != nil {
		return CraftRecipe{}, err
	}
	skillID, err := tabUint(cells, header, "Belong", 16)
	if err != nil {
		return CraftRecipe{}, err
	}
	gene, ok := genes[int(skillID)]
	if !ok {
		return CraftRecipe{}, fmt.Errorf("unknown life skill %d", skillID)
	}
	skillLevel, err := tabUint(cells, header, "SkillLevel", 16)
	if err != nil {
		return CraftRecipe{}, err
	}
	cost, err := tabUint(cells, header, "Cost", 32)
	if err != nil {
		return CraftRecipe{}, err
	}
	recipe := CraftRecipe{
		ID:                 uint16(id),
		SkillID:            int(skillID),
		RequiredSkillLevel: int(skillLevel),
	}
	for index := 1; index <= 3; index++ {
		product, exists, err := parseCraftProduct(cells, header, index)
		if err != nil {
			return CraftRecipe{}, err
		}
		if exists {
			recipe.Products = append(recipe.Products, product)
		}
	}
	if len(recipe.Products) == 0 {
		return CraftRecipe{}, fmt.Errorf("recipe has no product")
	}
	recipe.Product = recipe.Products[0].Template
	recipe.ProductBound = recipe.Products[0].Bound
	recipe.Series = recipe.Products[0].Series
	if gene == 0 {
		recipe.MakeCost = uint32(cost)
	} else {
		recipe.GatherCost = uint32(cost)
	}
	for index := 1; index <= 5; index++ {
		prefix := fmt.Sprintf("Stuff%d", index)
		count, err := tabUintOptional(cells, header, prefix+"Num", 32)
		if err != nil {
			return CraftRecipe{}, err
		}
		if count == 0 {
			continue
		}
		template, err := tabTemplate(cells, header, prefix)
		if err != nil {
			return CraftRecipe{}, err
		}
		materialSeries, err := tabUintOptional(cells, header, prefix+"Series", 8)
		if err != nil {
			return CraftRecipe{}, err
		}
		bind, err := tabUintOptional(cells, header, prefix+"Bind", 8)
		if err != nil || bind > 2 {
			if err == nil {
				err = fmt.Errorf("%sBind must be 0, 1, or 2", prefix)
			}
			return CraftRecipe{}, err
		}
		material := CraftMaterial{
			Template:       template,
			Series:         uint8(materialSeries),
			Count:          int(count),
			RequireBound:   bind == 1,
			RequireUnbound: bind == 2,
		}
		recipe.Materials = append(recipe.Materials, material)
		if isSoulStoneShellRecipe(recipe.ID) && template == soulStoneTemplate && bind == 2 {
			recipe.SoulStoneCount += int(count)
		}
	}
	return recipe, nil
}

func parseCraftProduct(cells []string, header map[string]int, index int) (CraftProduct, bool, error) {
	prefix := fmt.Sprintf("Produce%d", index)
	genre, err := tabUintOptional(cells, header, prefix+"Genre", 8)
	if err != nil {
		return CraftProduct{}, false, err
	}
	if genre == 0 {
		return CraftProduct{}, false, nil
	}
	template, err := tabTemplate(cells, header, prefix)
	if err != nil {
		return CraftProduct{}, false, err
	}
	lucky, err := tabUintOptional(cells, header, prefix+"Luck", 8)
	if err != nil {
		return CraftProduct{}, false, err
	}
	series, err := tabUintOptional(cells, header, prefix+"Series", 8)
	if err != nil {
		return CraftProduct{}, false, err
	}
	bind, err := tabUintOptional(cells, header, prefix+"Bind", 8)
	if err != nil || bind > 2 {
		if err == nil {
			err = fmt.Errorf("%sBind must be 0, 1, or 2", prefix)
		}
		return CraftProduct{}, false, err
	}
	rate, err := tabUintOptional(cells, header, prefix+"Rate", 8)
	if err != nil || rate > 100 {
		if err == nil {
			err = fmt.Errorf("%sRate must be in 0..100", prefix)
		}
		return CraftProduct{}, false, err
	}
	return CraftProduct{
		Template: template,
		Lucky:    uint8(lucky),
		Series:   uint8(series),
		Bind:     uint8(bind),
		Bound:    bind == 1,
		Rate:     uint8(rate),
	}, true, nil
}

func loadCraftShopItems(gameServerDir string) (map[gsitem.Template]CraftShopItem, error) {
	settings, err := loadCraftItemSettings(craftSettingPath(gameServerDir,
		craftStuffRelativePath, craftStuffPackagePath))
	if err != nil {
		return nil, err
	}
	goods, err := loadCraftGoods(craftSettingPath(gameServerDir,
		craftGoodsRelativePath, craftGoodsPackagePath), settings)
	if err != nil {
		return nil, err
	}
	path := craftSettingPath(gameServerDir, craftBuySellRelativePath, craftBuySellPackagePath)
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open shop table: %w", err)
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	if !scanner.Scan() {
		return nil, fmt.Errorf("read shop header: %w", scanner.Err())
	}
	header := tabHeader(scanner.Text())
	if _, ok := header["ShopId"]; !ok {
		return nil, fmt.Errorf("shop table is missing column %q", "ShopId")
	}
	items := make(map[gsitem.Template]CraftShopItem, 105)
	lineNumber := 1
	for scanner.Scan() {
		lineNumber++
		cells := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		shopID, err := tabUint(cells, header, "ShopId", 16)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		if shopID < 16 || shopID > 20 {
			continue
		}
		for position := 1; position <= 150; position++ {
			goodsID, err := tabUintOptional(cells, header, fmt.Sprintf("Item%d", position), 32)
			if err != nil {
				return nil, recipeCellError(path, lineNumber, err)
			}
			if goodsID == 0 {
				break
			}
			item, ok := goods[int(goodsID)]
			if !ok {
				return nil, fmt.Errorf("shop %d references unknown or unpriced goods %d", shopID, goodsID)
			}
			item.ShopID = int(shopID)
			item.BuyIndex = position - 1
			if previous, exists := items[item.Template]; exists &&
				(previous.ShopID != item.ShopID || previous.BuyIndex != item.BuyIndex) {
				return nil, fmt.Errorf("material %v appears in multiple shop positions", item.Template)
			}
			items[item.Template] = item
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read shop table: %w", err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("material shops contain no usable goods")
	}
	return items, nil
}

type craftItemSetting struct {
	Price uint64
	Bound bool
}

func loadCraftGoods(path string, settings map[gsitem.Template]craftItemSetting) (map[int]CraftShopItem, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open goods table: %w", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return nil, fmt.Errorf("read goods header: %w", scanner.Err())
	}
	header := tabHeader(scanner.Text())
	for _, name := range []string{"Id", "Genre", "DetailType", "ParticularType", "Level"} {
		if _, ok := header[name]; !ok {
			return nil, fmt.Errorf("goods table is missing column %q", name)
		}
	}
	goods := make(map[int]CraftShopItem, 256)
	lineNumber := 1
	for scanner.Scan() {
		lineNumber++
		cells := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		id, err := tabUint(cells, header, "Id", 32)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		template, err := tabShopTemplate(cells, header)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		setting, priced := settings[template]
		if !priced || setting.Price == 0 {
			continue
		}
		series, err := tabUintOptional(cells, header, "Series", 8)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		bind, err := tabUintOptional(cells, header, "Bind", 8)
		if err != nil || bind > 1 {
			if err == nil {
				err = fmt.Errorf("Bind must be 0 or 1")
			}
			return nil, recipeCellError(path, lineNumber, err)
		}
		goods[int(id)] = CraftShopItem{
			Template: template,
			GoodsID:  int(id),
			Price:    setting.Price,
			Series:   uint8(series),
			Bound:    bind == 1 || setting.Bound,
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read goods table: %w", err)
	}
	return goods, nil
}

func loadCraftItemSettings(path string) (map[gsitem.Template]craftItemSetting, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open material item table: %w", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	if !scanner.Scan() {
		return nil, fmt.Errorf("read material item header: %w", scanner.Err())
	}
	header := tabHeader(scanner.Text())
	for _, name := range []string{"Genre", "DetailType", "ParticularType", "Level", "Price", "BindType"} {
		if _, ok := header[name]; !ok {
			return nil, fmt.Errorf("material item table is missing column %q", name)
		}
	}
	settings := make(map[gsitem.Template]craftItemSetting, 220)
	lineNumber := 1
	for scanner.Scan() {
		lineNumber++
		cells := strings.Split(strings.TrimRight(scanner.Text(), "\r"), "\t")
		template, err := tabShopTemplate(cells, header)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		price, err := tabUint(cells, header, "Price", 32)
		if err != nil {
			return nil, recipeCellError(path, lineNumber, err)
		}
		bind, err := tabUintOptional(cells, header, "BindType", 8)
		if err != nil || bind > 1 {
			if err == nil {
				err = fmt.Errorf("BindType must be 0 or 1")
			}
			return nil, recipeCellError(path, lineNumber, err)
		}
		settings[template] = craftItemSetting{Price: price, Bound: bind == 1}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read material item table: %w", err)
	}
	return settings, nil
}

func tabShopTemplate(cells []string, header map[string]int) (gsitem.Template, error) {
	genre, err := tabUint(cells, header, "Genre", 8)
	if err != nil {
		return gsitem.Template{}, err
	}
	detail, err := tabUint(cells, header, "DetailType", 16)
	if err != nil {
		return gsitem.Template{}, err
	}
	particular, err := tabUint(cells, header, "ParticularType", 16)
	if err != nil {
		return gsitem.Template{}, err
	}
	level, err := tabUint(cells, header, "Level", 8)
	if err != nil {
		return gsitem.Template{}, err
	}
	return gsitem.Template{Genre: uint8(genre), Detail: uint16(detail),
		Particular: uint16(particular), Level: uint8(level)}, nil
}

func tabHeader(line string) map[string]int {
	columns := strings.Split(strings.TrimRight(strings.TrimPrefix(line, "\ufeff"), "\r"), "\t")
	header := make(map[string]int, len(columns))
	for index, name := range columns {
		header[name] = index
	}
	return header
}

func tabTemplate(cells []string, header map[string]int, prefix string) (gsitem.Template, error) {
	genre, err := tabUint(cells, header, prefix+"Genre", 8)
	if err != nil {
		return gsitem.Template{}, err
	}
	detail, err := tabUint(cells, header, prefix+"Detail", 16)
	if err != nil {
		return gsitem.Template{}, err
	}
	particular, err := tabUint(cells, header, prefix+"Parti", 16)
	if err != nil {
		return gsitem.Template{}, err
	}
	level, err := tabUint(cells, header, prefix+"Level", 8)
	if err != nil {
		return gsitem.Template{}, err
	}
	return gsitem.Template{Genre: uint8(genre), Detail: uint16(detail), Particular: uint16(particular), Level: uint8(level)}, nil
}

func tabUint(cells []string, header map[string]int, name string, bits int) (uint64, error) {
	index, ok := header[name]
	if !ok || index >= len(cells) {
		return 0, fmt.Errorf("missing column %s", name)
	}
	value := strings.TrimSpace(cells[index])
	if value == "" {
		return 0, fmt.Errorf("column %s is empty", name)
	}
	parsed, err := strconv.ParseUint(value, 10, bits)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	return parsed, nil
}

func tabUintOptional(cells []string, header map[string]int, name string, bits int) (uint64, error) {
	index, ok := header[name]
	if !ok || index >= len(cells) || strings.TrimSpace(cells[index]) == "" {
		return 0, nil
	}
	return tabUint(cells, header, name, bits)
}

func recipeCellError(path string, line int, err error) error {
	return fmt.Errorf("parse %s line %d: %w", path, line, err)
}

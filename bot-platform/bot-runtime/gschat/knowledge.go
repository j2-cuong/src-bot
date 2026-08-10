package gschat

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	knowledgeMaxAliasTokens = 12
	knowledgeMaxItems       = 40000
	knowledgeMaxSkills      = 10000
)

type KnowledgeStats struct {
	Maps            int
	NPCAliases      int
	NPCSpawns       int
	ItemAliases     int
	ItemRows        int
	ItemsTruncated  bool
	SkillAliases    int
	SkillRows       int
	SkillsTruncated bool
	SourceSHA256    string
}

type knowledgeMap struct {
	name     string
	id       int
	mapType  string
	resource string
}

type knowledgeNPCSpawn struct {
	mapName string
	mapID   int
	x       int32
	y       int32
}

type knowledgeNPCSpawnIdentity struct {
	alias string
	mapID int
	x     int32
	y     int32
}

type knowledgeNPC struct {
	name   string
	spawns []knowledgeNPCSpawn
}

type knowledgeItem struct {
	name       string
	genre      int
	detail     int
	particular int
	level      int
	price      int64
	priceKnown bool
}

type knowledgeSkill struct {
	name          string
	id            int
	property      string
	required      int
	maxLevel      int
	radius        int
	description   string
	requiredKnown bool
	maxKnown      bool
	radiusKnown   bool
}

type KnowledgeIndex struct {
	maps           map[string][]knowledgeMap
	npcs           map[string]*knowledgeNPC
	items          map[string][]knowledgeItem
	skills         map[string][]knowledgeSkill
	maxMapTokens   int
	maxNPCTokens   int
	maxItemTokens  int
	maxSkillTokens int
	stats          KnowledgeStats
}

type KnowledgeAnswer struct {
	Reply      string
	ContextKey string
	Topic      string
	Kind       string
}

var processKnowledge atomic.Pointer[KnowledgeIndex]

func ConfigureKnowledge(index *KnowledgeIndex) {
	processKnowledge.Store(index)
}

func KnowledgeSnapshot() KnowledgeStats {
	index := processKnowledge.Load()
	if index == nil {
		return KnowledgeStats{}
	}
	return index.stats
}

// LoadKnowledge builds one immutable process-wide index from the deployed
// server settings. Chat sessions retain only a compact context key.
func LoadKnowledge(settingRoot string) (*KnowledgeIndex, KnowledgeStats, error) {
	settingRoot = filepath.Clean(strings.TrimSpace(settingRoot))
	if settingRoot == "." || settingRoot == "" {
		return nil, KnowledgeStats{}, fmt.Errorf("chat knowledge setting root is empty")
	}
	index := &KnowledgeIndex{
		maps:   make(map[string][]knowledgeMap),
		npcs:   make(map[string]*knowledgeNPC),
		items:  make(map[string][]knowledgeItem),
		skills: make(map[string][]knowledgeSkill),
	}
	digest := sha256.New()

	maps, err := mapdata.LoadMapList(mapdata.MapListPath(settingRoot))
	if err != nil {
		return nil, KnowledgeStats{}, fmt.Errorf("load chat map knowledge: %w", err)
	}
	if err := digestKnowledgeFile(digest, settingRoot, mapdata.MapListPath(settingRoot)); err != nil {
		return nil, KnowledgeStats{}, err
	}
	index.loadMaps(maps)
	if err := index.loadNPCs(settingRoot, maps, digest); err != nil {
		return nil, KnowledgeStats{}, err
	}
	if err := index.loadSkills(settingRoot, digest); err != nil {
		return nil, KnowledgeStats{}, err
	}
	if err := index.loadItems(settingRoot, digest); err != nil {
		return nil, KnowledgeStats{}, err
	}

	index.stats.NPCAliases = len(index.npcs)
	index.stats.ItemAliases = len(index.items)
	index.stats.SkillAliases = len(index.skills)
	index.stats.SourceSHA256 = hex.EncodeToString(digest.Sum(nil))
	return index, index.stats, nil
}

func (index *KnowledgeIndex) loadMaps(maps []mapdata.MapInfo) {
	seenMapIDs := make(map[int]struct{}, len(maps))
	for _, info := range maps {
		if info.TemplateID <= 0 || strings.TrimSpace(info.Name) == "" {
			continue
		}
		if _, seen := seenMapIDs[info.TemplateID]; !seen {
			seenMapIDs[info.TemplateID] = struct{}{}
			index.stats.Maps++
		}
		fact := knowledgeMap{
			name: strings.TrimSpace(info.Name), id: info.TemplateID,
			mapType: strings.TrimSpace(info.Type), resource: strings.TrimSpace(info.Resource),
		}
		for _, alias := range []string{fact.name, fact.resource} {
			key, tokens := knowledgeAlias(alias)
			if key == "" {
				continue
			}
			index.maps[key] = appendUniqueMap(index.maps[key], fact)
			index.maxMapTokens = max(index.maxMapTokens, tokens)
		}
	}
}

func (index *KnowledgeIndex) loadNPCs(settingRoot string, maps []mapdata.MapInfo, digest hash.Hash) error {
	loaded := make(map[string][]mapdata.NpcSpot)
	missing := make(map[string]bool)
	seenSpawns := make(map[knowledgeNPCSpawnIdentity]struct{})
	for _, info := range maps {
		if info.TemplateID <= 0 || strings.TrimSpace(info.InfoFile) == "" || missing[info.InfoFile] {
			continue
		}
		path := mapdata.NpcInfoPath(settingRoot, info.InfoFile)
		spots, found := loaded[info.InfoFile]
		if !found {
			var err error
			spots, err = mapdata.LoadNpcSpots(path)
			if err != nil {
				if os.IsNotExist(err) {
					missing[info.InfoFile] = true
					continue
				}
				return fmt.Errorf("load chat NPC knowledge for map %d: %w", info.TemplateID, err)
			}
			if err := digestKnowledgeFile(digest, settingRoot, path); err != nil {
				return err
			}
			loaded[info.InfoFile] = spots
		}
		for _, spot := range spots {
			key, tokens := knowledgeAlias(spot.Name)
			if key == "" {
				continue
			}
			npc := index.npcs[key]
			if npc == nil {
				npc = &knowledgeNPC{name: strings.TrimSpace(spot.Name)}
				index.npcs[key] = npc
			}
			spawn := knowledgeNPCSpawn{
				mapName: strings.TrimSpace(info.Name), mapID: info.TemplateID,
				x: spot.Position.X, y: spot.Position.Y,
			}
			identity := knowledgeNPCSpawnIdentity{alias: key, mapID: spawn.mapID, x: spawn.x, y: spawn.y}
			if _, duplicate := seenSpawns[identity]; !duplicate {
				seenSpawns[identity] = struct{}{}
				npc.spawns = append(npc.spawns, spawn)
				index.stats.NPCSpawns++
			}
			index.maxNPCTokens = max(index.maxNPCTokens, tokens)
		}
	}
	return nil
}

func (index *KnowledgeIndex) loadSkills(settingRoot string, digest hash.Hash) error {
	path := filepath.Join(settingRoot, "fightskill", "skill.txt")
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("load chat skill knowledge: %w", err)
	}
	defer file.Close()
	if err := digestKnowledgeFile(digest, settingRoot, path); err != nil {
		return err
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	if !scanner.Scan() {
		return fmt.Errorf("chat skill knowledge has no header: %s", path)
	}
	header := tabHeader(scanner.Text())
	required := []string{"skillname", "skillid"}
	if !headerContains(header, required...) {
		return fmt.Errorf("chat skill knowledge header is unsupported: %s", path)
	}
	for scanner.Scan() {
		if index.stats.SkillRows >= knowledgeMaxSkills {
			index.stats.SkillsTruncated = true
			break
		}
		columns := splitTSV(scanner.Text())
		name := fieldAt(columns, header["skillname"])
		id, ok := parsePositiveInt(fieldAt(columns, header["skillid"]))
		key, tokens := knowledgeAlias(name)
		if !ok || key == "" {
			continue
		}
		fact := knowledgeSkill{
			name: name, id: id,
			property:    fieldByHeader(columns, header, "property"),
			description: TruncateUTF8(fieldByHeader(columns, header, "skilldesc"), 180),
		}
		fact.required, fact.requiredKnown = parseNonNegativeInt(fieldByHeader(columns, header, "reqlevel"))
		fact.maxLevel, fact.maxKnown = parseNonNegativeInt(fieldByHeader(columns, header, "maxlevel"))
		fact.radius, fact.radiusKnown = parseNonNegativeInt(fieldByHeader(columns, header, "attackradius"))
		index.skills[key] = appendUniqueSkill(index.skills[key], fact)
		index.maxSkillTokens = max(index.maxSkillTokens, tokens)
		index.stats.SkillRows++
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan chat skill knowledge: %w", err)
	}
	return nil
}

func (index *KnowledgeIndex) loadItems(settingRoot string, digest hash.Hash) error {
	root := filepath.Join(settingRoot, "item")
	paths := make([]string, 0, 128)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".txt") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("enumerate chat item knowledge: %w", err)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if index.stats.ItemRows >= knowledgeMaxItems {
			index.stats.ItemsTruncated = true
			break
		}
		if err := index.loadItemFile(settingRoot, path, digest); err != nil {
			return err
		}
	}
	return nil
}

func (index *KnowledgeIndex) loadItemFile(settingRoot, path string, digest hash.Hash) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	if !scanner.Scan() {
		return nil
	}
	header := tabHeader(scanner.Text())
	if !headerContains(header, "name", "genre", "detailtype", "particulartype", "level") {
		return nil
	}
	if err := digestKnowledgeFile(digest, settingRoot, path); err != nil {
		return err
	}
	for scanner.Scan() {
		if index.stats.ItemRows >= knowledgeMaxItems {
			index.stats.ItemsTruncated = true
			break
		}
		columns := splitTSV(scanner.Text())
		name := fieldByHeader(columns, header, "name")
		genre, genreOK := parseNonNegativeInt(fieldByHeader(columns, header, "genre"))
		detail, detailOK := parseNonNegativeInt(fieldByHeader(columns, header, "detailtype"))
		particular, particularOK := parseNonNegativeInt(fieldByHeader(columns, header, "particulartype"))
		level, levelOK := parseNonNegativeInt(fieldByHeader(columns, header, "level"))
		key, tokens := knowledgeAlias(name)
		if key == "" || !genreOK || !detailOK || !particularOK || !levelOK {
			continue
		}
		fact := knowledgeItem{
			name: name, genre: genre, detail: detail, particular: particular, level: level,
		}
		if price, ok := parseNonNegativeInt64(fieldByHeader(columns, header, "price")); ok {
			fact.price, fact.priceKnown = price, true
		}
		index.items[key] = appendUniqueItem(index.items[key], fact)
		index.maxItemTokens = max(index.maxItemTokens, tokens)
		index.stats.ItemRows++
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scan chat item knowledge %s: %w", path, err)
	}
	return nil
}

// AnswerKnowledge resolves only source-grounded game entities. It never
// guesses routes, market prices, drop locations, or skill behavior absent from
// the indexed setting fields.
func AnswerKnowledge(text, previousContext string) (KnowledgeAnswer, bool) {
	index := processKnowledge.Load()
	if index == nil {
		return KnowledgeAnswer{}, false
	}
	folded := Normalize(text)
	if folded == "" {
		return KnowledgeAnswer{}, false
	}
	if insultIntent(text, folded) {
		folded = stripInsultLanguage(folded)
		if folded == "" {
			return KnowledgeAnswer{}, false
		}
	}
	kind, alias := index.matchQuery(folded)
	if alias == "" && knowledgeFollowup(folded) {
		previousKind, previousAlias := splitKnowledgeContext(previousContext)
		if previousAlias != "" && knowledgeFollowupKindCompatible(folded, previousKind) {
			kind, alias = previousKind, previousAlias
		}
	}
	if alias == "" || !knowledgeQuestion(text, folded, kind) {
		return KnowledgeAnswer{}, false
	}
	if !knowledgeQueryKindCompatible(text, folded, kind) {
		answer, ok := index.unsupportedAttributeAnswer(kind, alias)
		if !ok {
			return KnowledgeAnswer{}, false
		}
		answer.Reply = TruncateUTF8(strings.TrimSpace(answer.Reply), maxMessageBytes-1)
		return answer, answer.Reply != ""
	}

	answer := KnowledgeAnswer{ContextKey: kind + "\x00" + alias, Kind: kind}
	switch kind {
	case "npc":
		npc := index.npcs[alias]
		if npc == nil || len(npc.spawns) == 0 {
			return KnowledgeAnswer{}, false
		}
		answer.Topic = npc.name
		answer.Reply = composeNPCAnswer(index, npc, folded)
	case "map":
		facts := index.maps[alias]
		if len(facts) == 0 {
			return KnowledgeAnswer{}, false
		}
		answer.Topic = facts[0].name
		answer.Reply = composeMapAnswer(facts, folded)
	case "skill":
		facts := index.skills[alias]
		if len(facts) == 0 {
			return KnowledgeAnswer{}, false
		}
		answer.Topic = facts[0].name
		answer.Reply = composeSkillAnswer(facts, folded, !index.stats.SkillsTruncated)
	case "item":
		facts := index.items[alias]
		if len(facts) == 0 {
			return KnowledgeAnswer{}, false
		}
		answer.Topic = facts[0].name
		answer.Reply = composeItemAnswer(facts, folded, !index.stats.ItemsTruncated)
	default:
		return KnowledgeAnswer{}, false
	}
	answer.Reply = TruncateUTF8(strings.TrimSpace(answer.Reply), maxMessageBytes-1)
	return answer, answer.Reply != ""
}

// KnowledgeEntityQuestion reports whether an addressed role name collides
// with a source-grounded entity that the text is actually asking about. It is
// intentionally O(1) over the immutable indexes so group-chat routing does not
// run the full knowledge matcher on every bot that receives a broadcast.
func KnowledgeEntityQuestion(text, entity string) bool {
	index := processKnowledge.Load()
	if index == nil {
		return false
	}
	folded := Normalize(text)
	alias := Normalize(entity)
	if folded == "" || alias == "" ||
		!strings.Contains(" "+folded+" ", " "+alias+" ") {
		return false
	}
	if insultIntent(text, folded) {
		folded = stripInsultLanguage(folded)
		if folded == "" {
			return false
		}
	}
	if npc := index.npcs[alias]; npc != nil && len(npc.spawns) > 0 &&
		knowledgeQuestion(text, folded, "npc") {
		return true
	}
	if len(index.maps[alias]) > 0 && knowledgeQuestion(text, folded, "map") {
		return true
	}
	if len(index.skills[alias]) > 0 && knowledgeQuestion(text, folded, "skill") {
		return true
	}
	return len(index.items[alias]) > 0 && knowledgeQuestion(text, folded, "item")
}

func (index *KnowledgeIndex) matchQuery(folded string) (string, string) {
	type candidate struct {
		kind  string
		alias string
		words int
		score int
	}
	candidates := make([]candidate, 0, 4)
	add := func(kind, alias string, words, cue int) {
		if alias != "" && !(words == 1 && knowledgeReferenceStopword(alias)) {
			candidates = append(candidates, candidate{kind: kind, alias: alias, words: words, score: words*10 + cue})
		}
	}

	npcCue := cueScore(folded, "npc", "xa phu", "bo dau", "tap hoa", "chu tiem", "o dau", "map nao", "toa do", "tim", "gap")
	mapCue := cueScore(folded, "map", "ban do", "map id", "id map", "den dau", "o dau")
	skillCue := cueScore(folded, "skill", "ky nang", "chieu", "tam danh", "ban kinh", "hoi chieu")
	itemCue := cueScore(folded, "item", "vat pham", "mon do", "trang bi", "gia", "tuple", "g d p l")

	if alias, words := longestKnowledgeAlias(index.npcs, folded, index.maxNPCTokens); npcCue > 0 || words > 1 {
		add("npc", alias, words, npcCue+kindPriority("npc", folded))
	}
	if alias, words := longestKnowledgeAlias(index.maps, folded, index.maxMapTokens); mapCue > 0 || words > 1 {
		add("map", alias, words, mapCue+kindPriority("map", folded))
	}
	if alias, words := longestKnowledgeAlias(index.skills, folded, index.maxSkillTokens); skillCue > 0 {
		add("skill", alias, words, skillCue+kindPriority("skill", folded))
	}
	if alias, words := longestKnowledgeAlias(index.items, folded, index.maxItemTokens); itemCue > 0 {
		add("item", alias, words, itemCue+kindPriority("item", folded))
	}
	if len(candidates) == 0 {
		return "", ""
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		if candidates[left].score != candidates[right].score {
			return candidates[left].score > candidates[right].score
		}
		return candidates[left].kind < candidates[right].kind
	})
	return candidates[0].kind, candidates[0].alias
}

func knowledgeReferenceStopword(alias string) bool {
	switch alias {
	case "may", "ban", "minh", "toi", "tao", "no", "bot", "ong", "ba", "anh", "em",
		"day", "do", "nay", "kia", "gi", "sao", "dau", "map", "npc", "skill", "item":
		return true
	default:
		return false
	}
}

func longestKnowledgeAlias[T any](catalog map[string]T, folded string, maxTokens int) (string, int) {
	words := strings.Fields(folded)
	if len(words) == 0 || maxTokens <= 0 {
		return "", 0
	}
	maxTokens = min(maxTokens, knowledgeMaxAliasTokens, len(words))
	for width := maxTokens; width > 0; width-- {
		for start := 0; start+width <= len(words); start++ {
			alias := strings.Join(words[start:start+width], " ")
			if _, found := catalog[alias]; found {
				return alias, width
			}
		}
	}
	return "", 0
}

func composeNPCAnswer(index *KnowledgeIndex, npc *knowledgeNPC, folded string) string {
	spawns := append([]knowledgeNPCSpawn(nil), npc.spawns...)
	mapAlias, _ := longestKnowledgeAlias(index.maps, folded, index.maxMapTokens)
	if mapAlias != "" {
		allowed := make(map[int]bool)
		for _, fact := range index.maps[mapAlias] {
			allowed[fact.id] = true
		}
		filtered := spawns[:0]
		for _, spawn := range spawns {
			if allowed[spawn.mapID] {
				filtered = append(filtered, spawn)
			}
		}
		spawns = filtered
		if len(spawns) == 0 {
			mapName := index.maps[mapAlias][0].name
			return fmt.Sprintf("NPC spawn setting không ghi nhận %s ở %s; mình không đoán một vị trí khác.", npc.name, mapName)
		}
	}
	sort.Slice(spawns, func(left, right int) bool {
		if spawns[left].mapID != spawns[right].mapID {
			return spawns[left].mapID < spawns[right].mapID
		}
		if spawns[left].x != spawns[right].x {
			return spawns[left].x < spawns[right].x
		}
		return spawns[left].y < spawns[right].y
	})
	uniqueMaps := make([]knowledgeNPCSpawn, 0, 4)
	seen := make(map[int]bool)
	for _, spawn := range spawns {
		if seen[spawn.mapID] {
			continue
		}
		seen[spawn.mapID] = true
		uniqueMaps = append(uniqueMaps, spawn)
	}
	if containsAny(folded, "toa do", "vi tri cu the") {
		points := make([]string, 0, min(3, len(spawns)))
		for _, spawn := range spawns[:min(3, len(spawns))] {
			points = append(points, fmt.Sprintf("%d,%d", spawn.x, spawn.y))
		}
		spawn := spawns[0]
		reply := fmt.Sprintf("Theo NPC spawn setting, %s ở %s (map %d), tọa độ MPS: %s.",
			npc.name, displayMapName(spawn), spawn.mapID, strings.Join(points, "; "))
		if len(spawns) > len(points) {
			reply += fmt.Sprintf(" Còn %d điểm khác trên map này.", len(spawns)-len(points))
		}
		return reply
	}
	parts := make([]string, 0, min(3, len(uniqueMaps)))
	for _, spawn := range uniqueMaps[:min(3, len(uniqueMaps))] {
		parts = append(parts, fmt.Sprintf("%s (map %d)", displayMapName(spawn), spawn.mapID))
	}
	reply := fmt.Sprintf("Theo NPC spawn setting, %s có ở %s.", npc.name, strings.Join(parts, ", "))
	if len(uniqueMaps) > len(parts) {
		reply += fmt.Sprintf(" Còn %d map khác; nói rõ khu vực để mình lọc đúng.", len(uniqueMaps)-len(parts))
	}
	return reply
}

func composeMapAnswer(facts []knowledgeMap, folded string) string {
	fact := facts[0]
	if len(facts) > 1 {
		ids := make([]string, 0, min(4, len(facts)))
		for _, candidate := range facts[:min(4, len(facts))] {
			ids = append(ids, strconv.Itoa(candidate.id))
		}
		return fmt.Sprintf("Tên %s khớp nhiều map trong setting, ID: %s. Nói thêm khu vực hoặc ID để mình chốt đúng.",
			fact.name, strings.Join(ids, ", "))
	}
	typeText := ""
	if fact.mapType != "" {
		typeText = fmt.Sprintf(", loại %s", fact.mapType)
	}
	if containsAny(folded, "o dau", "duong nao", "di the nao", "den bang cach") {
		return fmt.Sprintf("%s là map ID %d%s. Setting này chưa đủ để suy ra đường đi từ chỗ hiện tại; nói điểm xuất phát thì mình mới trả lời không lệch.",
			fact.name, fact.id, typeText)
	}
	return fmt.Sprintf("Trong maplist server, %s là map ID %d%s.", fact.name, fact.id, typeText)
}

func composeSkillAnswer(facts []knowledgeSkill, folded string, catalogComplete bool) string {
	fact := facts[0]
	if len(facts) > 1 {
		ids := make([]string, 0, min(4, len(facts)))
		for _, candidate := range facts[:min(4, len(facts))] {
			ids = append(ids, strconv.Itoa(candidate.id))
		}
		quantifier := "có"
		if !catalogComplete {
			quantifier = "đã thấy ít nhất"
		}
		return fmt.Sprintf("%s %s %d entry skill trong setting, các ID đầu là %s. Cần nói môn phái hoặc nhánh để chọn đúng bản.",
			fact.name, quantifier, len(facts), strings.Join(ids, ", "))
	}
	if containsAny(folded, "tam danh", "ban kinh", "xa bao nhieu") {
		if fact.radiusKnown {
			return fmt.Sprintf("%s (skill ID %d) có AttackRadius=%d trong skill.txt.", fact.name, fact.id, fact.radius)
		}
		return fmt.Sprintf("%s là skill ID %d, nhưng entry này không khai AttackRadius ổn định nên mình không đoán tầm đánh.", fact.name, fact.id)
	}
	if containsAny(folded, "cap", "level", "max", "hoc") {
		parts := make([]string, 0, 2)
		if fact.requiredKnown {
			parts = append(parts, fmt.Sprintf("yêu cầu cấp %d", fact.required))
		}
		if fact.maxKnown {
			parts = append(parts, fmt.Sprintf("tối đa %d cấp skill", fact.maxLevel))
		}
		if len(parts) > 0 {
			return fmt.Sprintf("%s là skill ID %d: %s.", fact.name, fact.id, strings.Join(parts, ", "))
		}
	}
	parts := []string{fmt.Sprintf("%s là skill ID %d", fact.name, fact.id)}
	if fact.property != "" {
		parts = append(parts, fact.property)
	}
	if fact.description != "" {
		parts = append(parts, fact.description)
	}
	return strings.Join(parts, ". ") + "."
}

func composeItemAnswer(facts []knowledgeItem, folded string, catalogComplete bool) string {
	fact := facts[0]
	if containsAny(folded, "gia", "bao nhieu tien", "bao nhieu dong") {
		if catalogComplete && len(facts) == 1 && fact.priceKnown {
			return fmt.Sprintf("%s có giá cấu hình gốc %d; đây không phải giá thị trường người chơi.", fact.name, fact.price)
		}
		if !catalogComplete {
			return fmt.Sprintf("Index item đã chạm giới hạn và mới thấy %d biến thể của %s; mình không khẳng định một giá duy nhất.", len(facts), fact.name)
		}
		return fmt.Sprintf("%s có %d biến thể trong item setting nên không có một giá duy nhất; cần nói đúng cấp hoặc biến thể.", fact.name, len(facts))
	}
	if len(facts) > 1 {
		levels := make([]string, 0, min(6, len(facts)))
		seen := make(map[int]bool)
		for _, candidate := range facts {
			if seen[candidate.level] {
				continue
			}
			seen[candidate.level] = true
			levels = append(levels, strconv.Itoa(candidate.level))
			if len(levels) == 6 {
				break
			}
		}
		quantifier := "có"
		if !catalogComplete {
			quantifier = "đã thấy ít nhất"
		}
		return fmt.Sprintf("%s %s %d biến thể trong item setting, các cấp thấy được: %s. Nói rõ cấp để mình chốt đúng món.",
			fact.name, quantifier, len(facts), strings.Join(levels, ", "))
	}
	return fmt.Sprintf("%s là item cấp %d, tuple server {%d,%d,%d,%d}. Setting này không tự chứng minh nơi rơi hay giá thị trường.",
		fact.name, fact.level, fact.genre, fact.detail, fact.particular, fact.level)
}

func knowledgeQuestion(raw, folded, kind string) bool {
	if strings.ContainsRune(raw, '?') || knowledgeFollowup(folded) || knowledgeAttributeQuestion(raw, folded) {
		return true
	}
	switch kind {
	case "npc":
		return containsAny(folded, "o dau", "map nao", "toa do", "vi tri", "tim", "gap", "spawn", "co o", "co tai")
	case "map":
		return containsAny(folded, "id", "o dau", "duong nao", "di the nao", "den bang cach", "loai gi")
	case "skill":
		return containsAny(folded, "id", "cap", "level", "max", "hoc", "tam danh", "ban kinh", "thuoc tinh", "mo ta")
	case "item":
		return containsAny(folded, "id", "cap", "level", "gia", "tuple", "mua o dau", "ban o dau")
	default:
		return false
	}
}

func knowledgeAttributeQuestion(raw, folded string) bool {
	rawWords := normalizeRawWords(raw)
	return containsAny(rawWords, "giá") || containsAny(folded,
		"gia bao nhieu", "gia cua", "gia la", "bao nhieu tien", "bao nhieu dong",
		"tuple", "g d p l", "toa do", "vi tri cu the", "tam danh", "ban kinh",
		"attackradius", "hoi chieu", "map id", "id map", "skill id", "id skill",
		"ky nang id", "id bao nhieu", "cap may", "o dau", "map nao", "duong nao",
		"di the nao", "den bang cach", "mua o dau", "hoc o dau", "lay o dau", "roi o dau", "drop o dau")
}

// Explicit attribute words are authoritative. An entity-name collision must
// not turn an unsupported NPC price or map skill-radius question into a
// confident answer about another attribute.
func knowledgeQueryKindCompatible(raw, folded, kind string) bool {
	rawWords := normalizeRawWords(raw)
	switch {
	case containsAny(rawWords, "giá") ||
		containsAny(folded, "gia bao nhieu", "gia cua", "gia la", "bao nhieu tien", "bao nhieu dong", "tuple", "g d p l"):
		return kind == "item"
	case containsAny(folded, "mua o dau", "hoc o dau", "lay o dau", "roi o dau", "drop o dau"):
		return false
	case containsAny(folded, "toa do", "vi tri cu the"):
		return kind == "npc"
	case containsAny(folded, "tam danh", "ban kinh", "attackradius", "hoi chieu"):
		return kind == "skill"
	case containsAny(folded, "map id", "id map"):
		return kind == "map"
	case containsAny(folded, "skill id", "id skill", "ky nang id"):
		return kind == "skill"
	case containsAny(folded, "id bao nhieu"):
		return kind == "map" || kind == "skill"
	case containsAny(folded, "cap may"):
		return kind == "item" || kind == "skill"
	case containsAny(folded, "o dau", "map nao", "duong nao", "di the nao", "den bang cach"):
		return kind == "npc" || kind == "map"
	default:
		return true
	}
}

func (index *KnowledgeIndex) unsupportedAttributeAnswer(kind, alias string) (KnowledgeAnswer, bool) {
	name, label, available := "", "", ""
	switch kind {
	case "npc":
		if fact := index.npcs[alias]; fact != nil {
			name, label, available = fact.name, "NPC", "map spawn và tọa độ"
		}
	case "map":
		if facts := index.maps[alias]; len(facts) > 0 {
			name, label, available = facts[0].name, "map", "ID và loại map"
		}
	case "skill":
		if facts := index.skills[alias]; len(facts) > 0 {
			name, label, available = facts[0].name, "skill", "ID, mô tả, cấp và tầm đánh được khai trong setting"
		}
	case "item":
		if facts := index.items[alias]; len(facts) > 0 {
			name, label, available = facts[0].name, "item", "tuple, cấp và giá cấu hình khi field đó tồn tại"
		}
	}
	if strings.TrimSpace(name) == "" {
		return KnowledgeAnswer{}, false
	}
	return KnowledgeAnswer{
		ContextKey: kind + "\x00" + alias,
		Topic:      name,
		Kind:       kind,
		Reply: fmt.Sprintf("Mình nhận ra %s là %s, nhưng nguồn hiện tại chỉ có %s; không có thuộc tính bạn vừa hỏi nên mình không đoán.",
			name, label, available),
	}, true
}

func knowledgeFollowup(folded string) bool {
	return folded == "no o dau" || folded == "o dau" || folded == "map nao" ||
		folded == "cai do" || folded == "mon do" || folded == "skill do" ||
		folded == "cap may" || folded == "gia bao nhieu" || folded == "id bao nhieu" ||
		folded == "toa do nao" || folded == "con gi nua"
}

// A short follow-up may reuse an entity only when its requested attribute is
// meaningful for that entity kind. This prevents stale NPC/map/item/skill
// context from turning an unrelated question into a confident wrong answer.
func knowledgeFollowupKindCompatible(folded, kind string) bool {
	switch folded {
	case "no o dau", "o dau", "map nao":
		return kind == "npc" || kind == "map"
	case "toa do nao":
		return kind == "npc"
	case "mon do", "gia bao nhieu":
		return kind == "item"
	case "skill do":
		return kind == "skill"
	case "cap may":
		return kind == "item" || kind == "skill"
	case "id bao nhieu":
		return kind == "map" || kind == "skill"
	case "cai do", "con gi nua":
		switch kind {
		case "map", "npc", "item", "skill":
			return true
		}
	}
	return false
}

func splitKnowledgeContext(context string) (string, string) {
	kind, alias, found := strings.Cut(context, "\x00")
	if !found {
		return "", ""
	}
	switch kind {
	case "map", "npc", "item", "skill":
		return kind, alias
	default:
		return "", ""
	}
}

func cueScore(text string, phrases ...string) int {
	score := 0
	for _, phrase := range phrases {
		if containsAny(text, phrase) {
			score += 8
		}
	}
	return score
}

func kindPriority(kind, folded string) int {
	if containsAny(folded, "o dau", "map nao", "toa do", "tim", "gap") {
		if kind == "npc" {
			return 7
		}
		if kind == "map" {
			return 4
		}
	}
	return 0
}

func knowledgeAlias(value string) (string, int) {
	value = stripKnowledgeMarkup(strings.TrimSpace(value))
	alias := Normalize(value)
	if len(alias) < 3 || allDigits(alias) {
		return "", 0
	}
	tokens := len(strings.Fields(alias))
	if tokens == 0 || tokens > knowledgeMaxAliasTokens {
		return "", 0
	}
	return alias, tokens
}

func stripKnowledgeMarkup(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	inTag := false
	for _, char := range value {
		switch char {
		case '<', '[':
			inTag = true
		case '>', ']':
			inTag = false
		default:
			if !inTag && !unicode.IsControl(char) {
				builder.WriteRune(char)
			}
		}
	}
	return strings.TrimSpace(builder.String())
}

func tabHeader(line string) map[string]int {
	columns := splitTSV(strings.TrimPrefix(line, "\ufeff"))
	header := make(map[string]int, len(columns))
	for index, column := range columns {
		key := strings.ToLower(strings.TrimSpace(column))
		if key != "" {
			header[key] = index
		}
	}
	return header
}

func headerContains(header map[string]int, names ...string) bool {
	for _, name := range names {
		if _, found := header[name]; !found {
			return false
		}
	}
	return true
}

func splitTSV(line string) []string {
	return strings.Split(strings.TrimRight(line, "\r\n"), "\t")
}

func fieldByHeader(columns []string, header map[string]int, name string) string {
	index, found := header[name]
	if !found {
		return ""
	}
	return fieldAt(columns, index)
}

func fieldAt(columns []string, index int) string {
	if index < 0 || index >= len(columns) {
		return ""
	}
	return strings.TrimSpace(columns[index])
}

func parsePositiveInt(value string) (int, bool) {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	return parsed, err == nil && parsed > 0
}

func parseNonNegativeInt(value string) (int, bool) {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	return parsed, err == nil && parsed >= 0
}

func parseNonNegativeInt64(value string) (int64, bool) {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	return parsed, err == nil && parsed >= 0
}

func appendUniqueMap(current []knowledgeMap, candidate knowledgeMap) []knowledgeMap {
	for _, existing := range current {
		if existing.id == candidate.id {
			return current
		}
	}
	return append(current, candidate)
}

func appendUniqueSkill(current []knowledgeSkill, candidate knowledgeSkill) []knowledgeSkill {
	for _, existing := range current {
		if existing.id == candidate.id {
			return current
		}
	}
	return append(current, candidate)
}

func appendUniqueItem(current []knowledgeItem, candidate knowledgeItem) []knowledgeItem {
	for _, existing := range current {
		if existing.genre == candidate.genre && existing.detail == candidate.detail &&
			existing.particular == candidate.particular && existing.level == candidate.level {
			return current
		}
	}
	return append(current, candidate)
}

func displayMapName(spawn knowledgeNPCSpawn) string {
	if spawn.mapName != "" {
		return spawn.mapName
	}
	return fmt.Sprintf("map %d", spawn.mapID)
}

func allDigits(value string) bool {
	for _, char := range value {
		if char != ' ' && (char < '0' || char > '9') {
			return false
		}
	}
	return value != ""
}

func digestKnowledgeFile(digest hash.Hash, root, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("hash chat knowledge source %s: %w", path, err)
	}
	defer file.Close()
	relative, err := filepath.Rel(root, path)
	if err != nil {
		relative = filepath.Clean(path)
	}
	digest.Write([]byte(filepath.ToSlash(relative)))
	digest.Write([]byte{0})
	if _, err := io.Copy(digest, file); err != nil {
		return fmt.Errorf("hash chat knowledge source %s: %w", path, err)
	}
	digest.Write([]byte{0})
	return nil
}

package botbehavior

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"kiemthe/bot-platform/bot-runtime/gschat"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

const (
	worldBossSearchRadius = 5 * mapdata.CellSize
	worldBossScanRadius   = 8 * mapdata.CellSize
	worldBossArriveRadius = 2 * mapdata.CellSize
	worldBossNoticeTTL    = 25 * time.Minute
	worldBossPoll         = 500 * time.Millisecond
)

type worldBossSpawn struct {
	Name       string
	Level      uint8
	TemplateID uint16
	MapID      int32
	MapName    string
	X          int32
	Y          int32
}

type worldBossNotice struct {
	Name, MapName string
	Element       string
	Occurrence    string
	Status        string
	Level         uint8
	TemplateID    uint16
	MapID         int32
	X, Y          int32
	ObservedAt    time.Time
}

const (
	worldBossLedgerFile   = "world-boss.tsv"
	worldBossScheduleFile = "world-boss-schedule.json"
	worldBossAnnounced    = "ANNOUNCED"
	worldBossDiscovered   = "DISCOVERED"
	worldBossDefeated     = "DEFEATED"
)

type worldBossTimeConfig struct {
	Level    uint8    `json:"level"`
	Times    []string `json:"times"`
	Duration string   `json:"duration"`
}

type worldBossScheduleConfig struct {
	Timezone string                `json:"timezone"`
	Bosses   []worldBossTimeConfig `json:"bosses"`
}

var processWorldBossSchedule = struct {
	sync.Once
	config   worldBossScheduleConfig
	location *time.Location
}{}

var processWorldBossLedger = struct {
	sync.Mutex
	written map[string]struct{}
}{written: make(map[string]struct{})}

func worldBossLedgerPath() string {
	if executable, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(executable), worldBossLedgerFile)
	}
	return worldBossLedgerFile
}

func loadWorldBossSchedule() (worldBossScheduleConfig, *time.Location) {
	processWorldBossSchedule.Do(func() {
		location := time.Local
		if executable, err := os.Executable(); err == nil {
			path := filepath.Join(filepath.Dir(executable), worldBossScheduleFile)
			if data, readErr := os.ReadFile(path); readErr == nil && json.Unmarshal(data, &processWorldBossSchedule.config) == nil {
				if loaded, loadErr := time.LoadLocation(processWorldBossSchedule.config.Timezone); loadErr == nil {
					location = loaded
				}
			}
		}
		processWorldBossSchedule.location = location
	})
	return processWorldBossSchedule.config, processWorldBossSchedule.location
}

func worldBossOccurrence(now time.Time, level uint8) (string, bool) {
	config, location := loadWorldBossSchedule()
	if now.IsZero() || location == nil {
		return "", false
	}
	local := now.In(location)
	for _, boss := range config.Bosses {
		if boss.Level != level {
			continue
		}
		duration, err := time.ParseDuration(boss.Duration)
		if err != nil || duration <= 0 {
			continue
		}
		for _, clock := range boss.Times {
			start, err := time.ParseInLocation("2006-01-02 15:04", local.Format("2006-01-02")+" "+clock, location)
			if err == nil && !local.Before(start) && local.Before(start.Add(duration)) {
				return start.Format("2006-01-02-15:04") + "-L" + strconv.Itoa(int(level)), true
			}
		}
	}
	return "", false
}

func writeWorldBossLedger(notice worldBossNotice) {
	if notice.ObservedAt.IsZero() || notice.Occurrence == "" || notice.Status == "" ||
		notice.Level == 0 || notice.TemplateID == 0 || notice.MapID == 0 ||
		notice.Status != "ANNOUNCED" && (notice.X == 0 || notice.Y == 0) {
		return
	}
	day := notice.ObservedAt.Format("2006-01-02")
	key := strings.Join([]string{notice.Occurrence, notice.Status, strconv.Itoa(int(notice.Level)),
		normalizeWorldBossText(notice.Name), strconv.Itoa(int(notice.MapID)),
		strconv.FormatInt(int64(notice.X), 10), strconv.FormatInt(int64(notice.Y), 10)}, "|")
	processWorldBossLedger.Lock()
	defer processWorldBossLedger.Unlock()
	if _, exists := processWorldBossLedger.written[key]; exists {
		return
	}
	f, err := os.OpenFile(worldBossLedgerPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Comma = '\t'
	_ = w.Write([]string{day, notice.Occurrence, notice.Status, notice.ObservedAt.Format(time.RFC3339),
		strconv.Itoa(int(notice.Level)), notice.Element, notice.Name,
		strconv.Itoa(int(notice.TemplateID)), notice.MapName,
		strconv.FormatInt(int64(notice.MapID), 10), strconv.FormatInt(int64(notice.X), 10),
		strconv.FormatInt(int64(notice.Y), 10)})
	w.Flush()
	if w.Error() == nil {
		processWorldBossLedger.written[key] = struct{}{}
	}
}

func readWorldBossLedger(now time.Time, occurrence, name, mapName string, level uint8) (worldBossNotice, bool) {
	f, err := os.Open(worldBossLedgerPath())
	if err != nil {
		return worldBossNotice{}, false
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comma = '\t'
	r.FieldsPerRecord = -1
	var latest worldBossNotice
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || len(row) != 12 || row[0] != now.Format("2006-01-02") || row[1] != occurrence {
			continue
		}
		at, e1 := time.Parse(time.RFC3339, row[3])
		storedLevel, e2 := strconv.ParseUint(row[4], 10, 8)
		templateID, e3 := strconv.ParseUint(row[7], 10, 16)
		mapID, e4 := strconv.ParseInt(row[9], 10, 32)
		x, e5 := strconv.ParseInt(row[10], 10, 32)
		y, e6 := strconv.ParseInt(row[11], 10, 32)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil ||
			uint8(storedLevel) != level || normalizeWorldBossText(row[6]) != normalizeWorldBossText(name) ||
			mapName != "" && normalizeWorldBossText(row[8]) != normalizeWorldBossText(mapName) {
			continue
		}
		if latest.ObservedAt.IsZero() || at.After(latest.ObservedAt) {
			latest = worldBossNotice{Name: row[6], MapName: row[8], Element: row[5],
				Occurrence: row[1], Status: row[2],
				Level: uint8(storedLevel), TemplateID: uint16(templateID), MapID: int32(mapID),
				X: int32(x), Y: int32(y), ObservedAt: at}
		}
	}
	return latest, !latest.ObservedAt.IsZero() && latest.Status == worldBossDiscovered
}

func worldBossElement(name string) string {
	switch normalizeWorldBossText(name) {
	case normalizeWorldBossText("NHU TIỂU THÚY"), normalizeWorldBossText("THẦN THƯƠNG PHƯƠNG VÃN"), normalizeWorldBossText("THÁC BẠC SƠN UYÊN"):
		return "KIM"
	case normalizeWorldBossText("TRƯƠNG THIỆN ĐỨC"), normalizeWorldBossText("TRIỆU ỨNG TIÊN"), normalizeWorldBossText("VÂN TUYẾT SƠN"):
		return "MỘC"
	case normalizeWorldBossText("GIẢ DẬT SƠN"), normalizeWorldBossText("HƯƠNG NGỌC TIÊN"), normalizeWorldBossText("DƯƠNG LIỄU"):
		return "THỦY"
	case normalizeWorldBossText("Ô SƠN THÀNH"), normalizeWorldBossText("MAN TĂNG BẤT GIỚI HÒA THƯỢNG"), normalizeWorldBossText("VẠN LÃO ĐIÊN"):
		return "HỎA"
	case normalizeWorldBossText("TRẦN VÔ MỆNH"), normalizeWorldBossText("NAM QUÁCH NHO"), normalizeWorldBossText("CAO SĨ HIỀN"), normalizeWorldBossText("HINH BỘ ĐẦU"):
		return "THỔ"
	default:
		return ""
	}
}

var processWorldBossNotices = struct {
	sync.RWMutex
	items map[string]worldBossNotice
}{items: make(map[string]worldBossNotice)}

var processWorldBossTest = struct {
	sync.RWMutex
	active     bool
	spawn      worldBossSpawn
	generation uint64
	startedAt  time.Time
}{}

func StartWorldBossTestTruongThienDuc() {
	for _, spawn := range worldBossCatalog {
		if spawn.Name == "TRƯƠNG THIỆN ĐỨC" && spawn.MapID == 114 {
			processWorldBossTest.Lock()
			processWorldBossTest.generation++
			processWorldBossTest.active, processWorldBossTest.spawn = true, spawn
			processWorldBossTest.startedAt = time.Now()
			processWorldBossTest.Unlock()
			return
		}
	}
}

func worldBossTestSpawn(now time.Time) (worldBossSpawn, uint64, bool) {
	processWorldBossTest.Lock()
	defer processWorldBossTest.Unlock()
	if processWorldBossTest.active && !processWorldBossTest.startedAt.IsZero() &&
		now.Sub(processWorldBossTest.startedAt) >= 15*time.Minute {
		processWorldBossTest.active = false
	}
	return processWorldBossTest.spawn, processWorldBossTest.generation, processWorldBossTest.active
}

type WorldBossController struct {
	bot *Bot

	spawn      worldBossSpawn
	candidates []worldBossSpawn
	candidate  int
	probe      int
	observedAt time.Time
	foundNpcID uint32
	travelling bool
	testDone   uint64
}

func NewWorldBossController(bot *Bot) *WorldBossController { return &WorldBossController{bot: bot} }

func normalizeWorldBossText(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	space := false
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.WriteRune(r)
			space = false
		} else if !space {
			out.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(out.String())
}

func worldBossAnnouncement(message gschat.Message, now time.Time) (worldBossNotice, bool) {
	// System announcements are rendered on the "Chung" tab. Depending on the
	// GS build they arrive as nearby (1) or world (3), so accept both broadcast
	// channels but never private/tong/kin chatter.
	if message.Channel != gschat.ChannelWorld && message.Channel != gschat.ChannelNearby {
		return worldBossNotice{}, false
	}
	text := normalizeWorldBossText(message.Text)
	if !strings.Contains(text, "xuat hien") && !strings.Contains(text, "xuất hiện") {
		return worldBossNotice{}, false
	}
	for _, spawn := range worldBossCatalog {
		if !worldBossNameMentioned(text, spawn.Name) {
			continue
		}
		mapName := ""
		for _, candidate := range worldBossCatalog {
			if candidate.Name == spawn.Name && strings.Contains(text, normalizeWorldBossText(candidate.MapName)) {
				mapName = candidate.MapName
				break
			}
		}
		for _, candidate := range worldBossCatalog {
			if candidate.Name == spawn.Name && candidate.MapName == mapName {
				occurrence, _ := worldBossOccurrence(now, candidate.Level)
				return worldBossNotice{Name: spawn.Name, MapName: mapName,
					Element: worldBossElement(spawn.Name), Occurrence: occurrence,
					Level: candidate.Level, TemplateID: candidate.TemplateID,
					MapID: candidate.MapID, ObservedAt: now}, true
			}
		}
		occurrence, _ := worldBossOccurrence(now, spawn.Level)
		return worldBossNotice{Name: spawn.Name, MapName: mapName,
			Element: worldBossElement(spawn.Name), Occurrence: occurrence,
			Level: spawn.Level, TemplateID: spawn.TemplateID, ObservedAt: now}, true
	}
	return worldBossNotice{}, false
}

func worldBossNameMentioned(text, catalogName string) bool {
	aliases := []string{catalogName}
	switch catalogName {
	case "THÁC BẠC SƠN UYÊN":
		aliases = append(aliases, "THÁC BẠT SƠN UYÊN")
	case "HINH BỘ ĐẦU":
		aliases = append(aliases, "HÌNH BỔ ĐẦU", "HÌNH BỘ ĐẦU")
	case "Ô SƠN THÀNH":
		aliases = append(aliases, "Ô SƠN THANH")
	}
	for _, alias := range aliases {
		if strings.Contains(text, normalizeWorldBossText(alias)) {
			return true
		}
	}
	return false
}

func observeProcessWorldBossNotice(notice worldBossNotice) {
	processWorldBossNotices.Lock()
	processWorldBossNotices.items[normalizeWorldBossText(notice.Name)] = notice
	processWorldBossNotices.Unlock()
}

func (c *WorldBossController) HandleChat(packetMessage gschat.Message, now time.Time) bool {
	notice, ok := worldBossAnnouncement(packetMessage, now)
	if !ok {
		return false
	}
	observeProcessWorldBossNotice(notice)
	notice.Status = worldBossAnnounced
	writeWorldBossLedger(notice)
	if c != nil && c.bot != nil && c.bot.log != nil {
		c.bot.log.Event("WORLD_BOSS_ANNOUNCED", "boss", notice.Name, "map", notice.MapName, "outbound", false)
	}
	return true
}

func (c *WorldBossController) register() error {
	if c == nil || c.bot == nil || c.bot.scheduler == nil || !c.bot.config.Phase7WorldBossEnabled {
		return nil
	}
	for _, id := range []TaskID{TaskIDFutureBossCreateTeam, TaskIDFutureBossGather, TaskIDFutureBossFight} {
		def, ok := FutureTaskDefinition(id)
		if !ok {
			continue
		}
		def.Dependencies = nil
		def.Priority += 180
		def.EventConflictPolicy = EventConflictAllow
		def.RequiredActivityType = ActivityNone
		id := id
		if err := c.bot.scheduler.Register(TaskRegistration{Definition: def,
			Reconcile: func(ctx TaskContext) TaskEvaluation { return c.reconcile(id, ctx) },
			Step:      func(ctx TaskStepContext) TaskStepResult { return c.step(id, ctx) }}); err != nil {
			return err
		}
	}
	return nil
}

func (c *WorldBossController) selectNotice(now time.Time, level uint8) bool {
	if spawn, generation, active := worldBossTestSpawn(now); active && generation != c.testDone {
		c.candidates, c.candidate, c.probe, c.foundNpcID = []worldBossSpawn{spawn}, 0, 0, 0
		c.spawn, c.observedAt = spawn, now
		return true
	}
	if !c.observedAt.IsZero() && now.Sub(c.observedAt) < worldBossNoticeTTL {
		return true
	}
	processWorldBossNotices.RLock()
	defer processWorldBossNotices.RUnlock()
	var selected worldBossNotice
	var selectedCandidates []worldBossSpawn
	for _, notice := range processWorldBossNotices.items {
		if now.Sub(notice.ObservedAt) > worldBossNoticeTTL {
			continue
		}
		var candidates []worldBossSpawn
		for _, spawn := range worldBossCatalog {
			if spawn.Name == notice.Name &&
				(notice.MapName == "" || spawn.MapName == notice.MapName) {
				candidates = append(candidates, spawn)
			}
		}
		if len(candidates) != 0 && c.assigned(candidates[0]) {
			if notice.ObservedAt.After(selected.ObservedAt) {
				selected = notice
			}
			selectedCandidates = append(selectedCandidates, candidates...)
		}
	}
	sort.SliceStable(selectedCandidates, func(i, j int) bool {
		if selectedCandidates[i].Level != selectedCandidates[j].Level {
			return selectedCandidates[i].Level < selectedCandidates[j].Level
		}
		return selectedCandidates[i].Name < selectedCandidates[j].Name
	})
	if selected.Name != "" && selected.MapName != "" && selected.Occurrence != "" {
		if shared, ok := readWorldBossLedger(now, selected.Occurrence, selected.Name, selected.MapName, selected.Level); ok {
			selected = shared
			exact := worldBossSpawn{Name: shared.Name, Level: shared.Level, TemplateID: shared.TemplateID,
				MapID: shared.MapID, MapName: shared.MapName, X: shared.X, Y: shared.Y}
			selectedCandidates = append([]worldBossSpawn{exact}, selectedCandidates...)
		}
	}
	if selected.ObservedAt.IsZero() {
		return false
	}
	c.candidates, c.candidate, c.probe, c.foundNpcID = selectedCandidates, 0, 0, 0
	c.spawn, c.observedAt = selectedCandidates[0], selected.ObservedAt
	return true
}

func (c *WorldBossController) assigned(spawn worldBossSpawn) bool {
	if c == nil || c.bot == nil {
		return false
	}
	index := 0
	seen := map[string]bool{}
	for _, row := range worldBossCatalog {
		if row.Level != spawn.Level || seen[row.Name] {
			continue
		}
		seen[row.Name] = true
		if row.Name == spawn.Name {
			break
		}
		index++
	}
	team := int(c.bot.config.TeamNumber)
	if team <= 0 && c.bot.team != nil {
		team = int(c.bot.team.TeamID())
	}
	if team <= 0 {
		team = 1
	}
	return (team-1)%5 == index%5
}

func (c *WorldBossController) reconcile(id TaskID, ctx TaskContext) TaskEvaluation {
	if c == nil || c.bot == nil || !c.bot.config.Phase7WorldBossEnabled {
		return taskNotApplicable("world_boss_disabled")
	}
	snapshot, ok := taskServerSnapshot(ctx.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := minimumCombatProfileBlockReason(snapshot); reason != "" {
		return taskParked("world_boss_profile_incomplete:" + reason)
	}
	_, testGeneration, adminTest := worldBossTestSpawn(ctx.Now)
	adminTest = adminTest && testGeneration != c.testDone
	activity := snapshot.ActivityState()
	worldBossWindow := snapshot.Event.ActivityType == ActivityWorldBoss &&
		activity.Known && !activity.Normal()
	if !adminTest && !worldBossWindow {
		return taskNotApplicable("world_boss_window_inactive")
	}
	switch id {
	case TaskIDFutureBossCreateTeam:
		// Team formation starts at the calendar drain/reserve gate. It must not
		// wait for the spawn announcement, which only arrives when combat opens.
		if adminTest {
			return taskDone("admin-test", "world_boss_test_no_team_required")
		}
		if snapshot.Organization.Team.InTeam {
			period := snapshot.Event.Window.ID
			if period == "" {
				period = snapshot.Event.PeriodKey + ":world-boss"
			}
			return taskDone(period, "world_boss_team_ready")
		}
		return taskReadyWithLeases("world_boss_team_pending", []LeaseKind{LeaseAction})
	case TaskIDFutureBossGather:
		if adminTest {
			return taskReadyWithLeases("world_boss_test_move_due", []LeaseKind{LeaseMovement})
		}
		if !c.selectNotice(ctx.Now, snapshot.Character.Level) {
			return taskParked("world_boss_spawn_announcement_pending")
		}
		if entity, visible := c.visibleBoss(); visible && c.teamGathered(snapshot, entity) {
			return taskDone(c.observedAt.Format(time.RFC3339), "world_boss_gathered")
		}
		return taskReadyWithLeases("world_boss_gather_due", []LeaseKind{LeaseMovement})
	case TaskIDFutureBossFight:
		if adminTest {
			return taskNotApplicable("world_boss_test_combat_disabled")
		}
		if !c.selectNotice(ctx.Now, snapshot.Character.Level) {
			return taskParked("world_boss_spawn_announcement_pending")
		}
		if !c.bossVisible() {
			return taskParked("world_boss_not_visible")
		}
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "world_boss_combat_active", NextEligibleAt: ctx.Now.Add(worldBossPoll)}
	}
	return taskNotApplicable("world_boss_unknown_task")
}

func (c *WorldBossController) step(id TaskID, ctx TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(ctx.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "world_boss_snapshot_pending"}
	}
	if id == TaskIDFutureBossCreateTeam {
		if c.bot.organizer != nil {
			c.bot.organizer.RequestRallyPriority(true, ctx.Now)
		}
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "world_boss_team_requested",
			NextEligibleAt: ctx.Now.Add(2 * time.Second)}
	}
	if id != TaskIDFutureBossGather {
		return TaskStepResult{Status: TaskStatusCooldown, TriggerReason: "world_boss_phase6_combat", NextEligibleAt: ctx.Now.Add(worldBossPoll)}
	}
	if _, generation, test := worldBossTestSpawn(ctx.Now); test && generation != c.testDone {
		if c.bot.world.MapTemplateID() != c.spawn.MapID {
			c.bot.traveler.TickTo(ctx.Now, c.spawn.MapID)
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_test_travel", NextEligibleAt: ctx.Now.Add(worldBossPoll), PendingOperation: "world_boss_test_travel", RetainLeases: []LeaseKind{LeaseMovement}}
		}
		if snapshot.Character.PositionKnown &&
			phase6DistanceSquared(snapshot.Character.Position, gsworld.Position{X: c.spawn.X, Y: c.spawn.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius) {
			if c.bot.mover != nil && c.bot.mover.Busy() {
				c.bot.mover.Stop(ctx.Now, "world_boss_test_parked")
			}
			c.testDone = generation
			c.bot.traveler.Reset(ctx.Now, "world_boss_test_complete")
			return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "world_boss_test_parked",
				Result: "admin_test_complete"}
		}
		return c.moveTo(ctx.Now, mapdata.Point{X: c.spawn.X, Y: c.spawn.Y}, "world_boss_test_move")
	}
	if c.bot.world.MapTemplateID() != c.spawn.MapID {
		c.travelling = true
		c.bot.traveler.TickTo(ctx.Now, c.spawn.MapID)
		return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_travel", NextEligibleAt: ctx.Now.Add(worldBossPoll), PendingOperation: "world_boss_travel", RetainLeases: []LeaseKind{LeaseMovement}}
	}
	if c.travelling {
		c.bot.traveler.Reset(ctx.Now, "world_boss_map_reached")
		c.travelling = false
	}
	if entity, found := c.visibleBossState(); found && entity.Dead {
		occurrence, _ := worldBossOccurrence(ctx.Now, c.spawn.Level)
		writeWorldBossLedger(worldBossNotice{Name: c.spawn.Name, MapName: c.spawn.MapName,
			Element: worldBossElement(c.spawn.Name), Occurrence: occurrence, Status: worldBossDefeated,
			Level: c.spawn.Level, TemplateID: c.spawn.TemplateID, MapID: c.spawn.MapID,
			X: entity.Position.X, Y: entity.Position.Y, ObservedAt: ctx.Now})
		processWorldBossNotices.Lock()
		delete(processWorldBossNotices.items, normalizeWorldBossText(c.spawn.Name))
		processWorldBossNotices.Unlock()
		c.observedAt = time.Time{}
		return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "world_boss_defeated"}
	}
	if entity, found := c.visibleBoss(); found {
		c.foundNpcID = entity.ID
		occurrence, _ := worldBossOccurrence(ctx.Now, c.spawn.Level)
		writeWorldBossLedger(worldBossNotice{Name: c.spawn.Name, MapName: c.spawn.MapName,
			Element: worldBossElement(c.spawn.Name), Occurrence: occurrence, Status: worldBossDiscovered,
			Level: c.spawn.Level, TemplateID: c.spawn.TemplateID, MapID: c.spawn.MapID,
			X: entity.Position.X, Y: entity.Position.Y, ObservedAt: ctx.Now})
		c.spawn.X, c.spawn.Y = entity.Position.X, entity.Position.Y
		// Feed the authoritative boss identity into the existing Phase 6 target
		// lock so nearby trash mobs cannot steal the first cast after gathering.
		c.bot.phase6RotationHoldNpcID = entity.ID
		c.bot.phase6RotationHoldSince = ctx.Now
		target := c.formationTarget(snapshot, mapdata.Point{X: entity.Position.X, Y: entity.Position.Y})
		return c.moveTo(ctx.Now, target, "world_boss_formation")
	}
	self := snapshot.Character.Position
	target := c.probePoint()
	if phase6DistanceSquared(self, gsworld.Position{X: target.X, Y: target.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius) {
		c.probe++
		if c.probe >= len(worldBossProbeOffsets) {
			c.probe = 0
			c.candidate++
			if c.candidate >= len(c.candidates) {
				c.observedAt = time.Time{}
				return TaskStepResult{Status: TaskStatusNotApplicable, TriggerReason: "world_boss_candidates_exhausted"}
			}
			c.spawn = c.candidates[c.candidate]
		}
		target = c.probePoint()
	}
	return c.moveTo(ctx.Now, target, "world_boss_search")
}

var worldBossProbeOffsets = []mapdata.Point{{0, 0}, {5, 0}, {0, 5}, {-5, 0}, {0, -5}, {5, 5}, {-5, 5}, {-5, -5}, {5, -5}}

func (c *WorldBossController) probePoint() mapdata.Point {
	o := worldBossProbeOffsets[c.probe%len(worldBossProbeOffsets)]
	return mapdata.Point{X: c.spawn.X + o.X*mapdata.CellSize, Y: c.spawn.Y + o.Y*mapdata.CellSize}
}

func (c *WorldBossController) visibleBoss() (gsworld.Entity, bool) {
	entity, found := c.visibleBossState()
	return entity, found && !entity.Dead
}

func (c *WorldBossController) visibleBossState() (gsworld.Entity, bool) {
	if c == nil || c.bot == nil || c.bot.world == nil || c.bot.world.MapTemplateID() != c.spawn.MapID {
		return gsworld.Entity{}, false
	}
	self, ok := c.bot.world.Self()
	if !ok {
		return gsworld.Entity{}, false
	}
	for _, entity := range c.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{Anchor: self.Position, Radius: worldBossScanRadius, Limit: gsworld.MaximumNearbyEntityLimit, RequireFullSync: true}) {
		if entity.TemplateID == c.spawn.TemplateID {
			return entity, true
		}
	}
	return gsworld.Entity{}, false
}

func (c *WorldBossController) bossVisible() bool { _, ok := c.visibleBoss(); return ok }

func (c *WorldBossController) teamGathered(snapshot ServerSnapshot, boss gsworld.Entity) bool {
	if !snapshot.Organization.Team.InTeam {
		return true
	}
	if !c.bot.phase6TeamGathered(snapshot) || !snapshot.Character.PositionKnown {
		return false
	}
	target := c.formationTarget(snapshot, mapdata.Point{X: boss.Position.X, Y: boss.Position.Y})
	return phase6DistanceSquared(snapshot.Character.Position,
		gsworld.Position{X: target.X, Y: target.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius)
}

func (c *WorldBossController) formationTarget(snapshot ServerSnapshot, boss mapdata.Point) mapdata.Point {
	self, _ := c.bot.world.Self()
	leader, known := c.bot.world.EntityByPlayerID(snapshot.Organization.Team.LeaderID)
	if !known || leader.Dead {
		return boss
	}
	dx, dy := float64(boss.X-leader.Position.X), float64(boss.Y-leader.Position.Y)
	d := sqrtFloat(dx*dx + dy*dy)
	if d < 1 {
		d = 1
	}
	ux, uy := dx/d, dy/d
	if snapshot.Character.Faction == 1 && snapshot.Character.Route == 1 {
		return mapdata.Point{X: leader.Position.X + int32(ux*mapdata.CellSize), Y: leader.Position.Y + int32(uy*mapdata.CellSize)}
	}
	if self.PlayerID == snapshot.Organization.Team.LeaderID {
		return boss
	}
	behind := float64(mapdata.CellSize * int32(1+c.bot.config.TeamPosition%3))
	side := float64(int(c.bot.config.TeamPosition)%2*2-1) * float64(mapdata.CellSize)
	return mapdata.Point{X: leader.Position.X - int32(ux*behind) - int32(uy*side), Y: leader.Position.Y - int32(uy*behind) + int32(ux*side)}
}

func (c *WorldBossController) moveTo(now time.Time, target mapdata.Point, reason string) TaskStepResult {
	if c.bot.mover.Busy() {
		c.bot.mover.Tick(now)
	} else {
		c.bot.mover.GoTo(now, target, true)
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: reason, NextEligibleAt: now.Add(worldBossPoll), PendingOperation: reason, RetainLeases: []LeaseKind{LeaseMovement}}
}

func (c *WorldBossController) OwnsMovement(now time.Time) bool {
	return c != nil && !c.observedAt.IsZero() && now.Sub(c.observedAt) < worldBossNoticeTTL
}

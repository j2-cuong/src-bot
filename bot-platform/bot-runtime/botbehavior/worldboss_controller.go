package botbehavior

import (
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
	ObservedAt    time.Time
}

var processWorldBossNotices = struct {
	sync.RWMutex
	items map[string]worldBossNotice
}{items: make(map[string]worldBossNotice)}

var processWorldBossTest = struct {
	sync.RWMutex
	active bool
	spawn  worldBossSpawn
}{}

func StartWorldBossTestTruongThienDuc() {
	for _, spawn := range worldBossCatalog {
		if spawn.Name == "TRƯƠNG THIỆN ĐỨC" && spawn.MapID == 114 {
			processWorldBossTest.Lock()
			processWorldBossTest.active, processWorldBossTest.spawn = true, spawn
			processWorldBossTest.Unlock()
			return
		}
	}
}

func worldBossTestSpawn() (worldBossSpawn, bool) {
	processWorldBossTest.RLock()
	defer processWorldBossTest.RUnlock()
	return processWorldBossTest.spawn, processWorldBossTest.active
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
		return worldBossNotice{Name: spawn.Name, MapName: mapName, ObservedAt: now}, true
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
	if spawn, active := worldBossTestSpawn(); active {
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
			if spawn.Name == notice.Name && spawn.Level <= level &&
				(notice.MapName == "" || spawn.MapName == notice.MapName) {
				candidates = append(candidates, spawn)
			}
		}
		if len(candidates) != 0 && c.assigned(candidates[0]) && notice.ObservedAt.After(selected.ObservedAt) {
			selected, selectedCandidates = notice, candidates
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
	if !c.selectNotice(ctx.Now, snapshot.Character.Level) {
		return taskNotApplicable("world_boss_notice_or_assignment_missing")
	}
	switch id {
	case TaskIDFutureBossCreateTeam:
		if _, test := worldBossTestSpawn(); test {
			return taskDone("admin-test", "world_boss_test_no_team_required")
		}
		if snapshot.Organization.Team.InTeam {
			return taskDone(c.observedAt.Format(time.RFC3339), "world_boss_team_ready")
		}
		return taskReadyWithLeases("world_boss_team_pending", []LeaseKind{LeaseAction})
	case TaskIDFutureBossGather:
		if _, test := worldBossTestSpawn(); test {
			return taskReadyWithLeases("world_boss_test_move_due", []LeaseKind{LeaseMovement})
		}
		if entity, visible := c.visibleBoss(); visible && c.teamGathered(snapshot, entity) {
			return taskDone(c.observedAt.Format(time.RFC3339), "world_boss_gathered")
		}
		return taskReadyWithLeases("world_boss_gather_due", []LeaseKind{LeaseMovement})
	case TaskIDFutureBossFight:
		if _, test := worldBossTestSpawn(); test {
			return taskNotApplicable("world_boss_test_combat_disabled")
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
	if _, test := worldBossTestSpawn(); test {
		if c.bot.world.MapTemplateID() != c.spawn.MapID {
			c.bot.traveler.TickTo(ctx.Now, c.spawn.MapID)
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_test_travel", NextEligibleAt: ctx.Now.Add(worldBossPoll), PendingOperation: "world_boss_test_travel", RetainLeases: []LeaseKind{LeaseMovement}}
		}
		if snapshot.Character.PositionKnown &&
			phase6DistanceSquared(snapshot.Character.Position, gsworld.Position{X: c.spawn.X, Y: c.spawn.Y}) <= uint64(worldBossArriveRadius*worldBossArriveRadius) {
			if c.bot.mover != nil && c.bot.mover.Busy() {
				c.bot.mover.Stop(ctx.Now, "world_boss_test_parked")
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt, TriggerReason: "world_boss_test_parked",
				NextEligibleAt: ctx.Now.Add(5 * time.Second), PendingOperation: "world_boss_test_hold",
				RetainLeases: []LeaseKind{LeaseMovement}}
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
	if entity, found := c.visibleBoss(); found {
		c.foundNpcID = entity.ID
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
	if c == nil || c.bot == nil || c.bot.world == nil || c.bot.world.MapTemplateID() != c.spawn.MapID {
		return gsworld.Entity{}, false
	}
	self, ok := c.bot.world.Self()
	if !ok {
		return gsworld.Entity{}, false
	}
	for _, entity := range c.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{Anchor: self.Position, Radius: worldBossScanRadius, Limit: gsworld.MaximumNearbyEntityLimit, RequireFullSync: true}) {
		if entity.TemplateID == c.spawn.TemplateID && !entity.Dead {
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

package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/gamestate"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

type worldBossArrivalIdentity struct {
	generation     uint64
	occurrence     string
	mapID          int32
	template       uint16
	name           string
	candidate      int
	leaderID       uint32
	leaderDeathSeq uint64
}

// [FLOW_BOSS_ARRIVAL 2026-09-09] Thấy boss không có nghĩa đã tới điểm.
// Leader mở đánh theo vị trí của chính mình, không đợi cả roster. Latch
// theo đời sống/selection để combat nhích vài ô không bắt đi lại từ đầu.
func (c *WorldBossController) selfArrivedAtBoss(snapshot ServerSnapshot) bool {
	if c == nil || c.bot == nil || c.bot.world == nil || c.spawn.MapID == 0 ||
		c.occurrence == "" || c.provisional || !c.exhaustedAt.IsZero() ||
		!snapshot.Character.PositionKnown || snapshot.Character.CombatGeneration == 0 ||
		!snapshot.Character.LifeStateKnown || snapshot.Character.LifeState != CharacterLifeAlive ||
		c.bot.world.MapTemplateID() != c.spawn.MapID {
		return false
	}
	key := worldBossArrivalIdentity{generation: snapshot.Character.CombatGeneration,
		occurrence: c.occurrence, mapID: c.spawn.MapID, template: c.spawn.TemplateID,
		name: c.spawn.Name, candidate: c.candidate}
	target := mapdata.Point{X: c.spawn.X, Y: c.spawn.Y}
	if boss, visible := c.visibleBoss(); visible {
		target = mapdata.Point{X: boss.Position.X, Y: boss.Position.Y}
	}
	member := c.bot.shouldFollowLeader()
	if member {
		leader, known := c.bot.visibleTeamLeader(snapshot.CapturedAt)
		if !known || leader.Dead || leader.Reviving {
			c.arrivalKnown = false
			return false
		}
		key.leaderID = leader.ID
		shared, sharedKnown := gameStateStore().PartyActivity(c.partyActivityKey())
		key.leaderDeathSeq = shared.LeaderDeathSeq
		leaderArrived := shared.LeaderArrivedSeq > shared.LeaderDeathSeq
		if sharedKnown && !leaderArrived {
			c.arrivalKnown = false
			return false
		}
		if c.arrivalKnown && c.arrival == key {
			return true
		}
		if !sharedKnown && mapdata.Distance(mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}, target) > float64(worldBossArriveRadius) {
			return false
		}
		// Member đã đi theo slot do FOLLOW tính/nắn vật cản, không buộc
		// đến một formationTarget khác mà không controller nào còn lái tới.
		if c.bot.follower == nil || !c.bot.follower.atLeaderPost(snapshot.CapturedAt) {
			return false
		}
		c.arrival, c.arrivalKnown = key, true
		return true
	}
	if c.arrivalKnown && c.arrival == key {
		c.publishArrival()
		return true
	}
	if phase6DistanceSquared(snapshot.Character.Position, gsworld.Position{X: target.X, Y: target.Y}) >
		uint64(worldBossArriveRadius*worldBossArriveRadius) {
		return false
	}
	c.arrival, c.arrivalKnown = key, true
	c.publishArrival()
	return true
}

// [FLOW_BOSS_ARRIVAL_SHARED 2026-09-09] Member đến muộn không buộc leader
// đã vào đánh quay lại tọa độ ban đầu. Chết làm vô hiệu đời-arrival trước.
func (c *WorldBossController) partyActivityKey() gamestate.PartyActivityKey {
	if c == nil || c.bot == nil || c.occurrence == "" {
		return gamestate.PartyActivityKey{}
	}
	expires := c.retainedWindow.EndAt
	if expires.IsZero() {
		expires = c.observedAt.Add(worldBossNoticeTTL)
	}
	return gamestate.PartyActivityKey{TeamNumber: c.bot.config.TeamNumber,
		Activity: "WORLD_BOSS", Occurrence: c.occurrence,
		RunID: fmt.Sprintf("boss:%d:%d:%s", c.spawn.MapID, c.spawn.TemplateID, c.spawn.Name),
		Epoch: 1, ExpiresAt: expires.Add(6 * time.Hour)}
}

func (c *WorldBossController) publishArrival() {
	if store := gameStateStore(); store != nil {
		key := c.partyActivityKey()
		state, _ := store.PartyActivity(key)
		if state.LeaderArrivedSeq <= state.LeaderDeathSeq {
			store.RecordPartyActivity(gamestate.PartyActivityState{Key: key,
				LeaderArrivedSeq: state.LeaderDeathSeq + 1, TriggerRole: c.bot.role})
		}
	}
}

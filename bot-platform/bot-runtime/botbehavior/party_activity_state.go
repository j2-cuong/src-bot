package botbehavior

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gamestate"
	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// [FLOW_PARTY_LIFECYCLE 2026-09-09] Một khóa chung các role/shard của PT,
// scope native run; đọc chỉ qua cache đã được poller toàn shard cập nhật.
func partyActivityKey(team uint16, activity gsactivity.ActivityID, window gsactivity.Window,
	run string, epoch uint64) gamestate.PartyActivityKey {
	return gamestate.PartyActivityKey{TeamNumber: team, Activity: string(activity),
		Occurrence: window.OccurrenceID, RunID: run, Epoch: epoch, ExpiresAt: window.EndAt.Add(6 * time.Hour)}
}

func (c *BaiHuTangController) partyActivityKey() gamestate.PartyActivityKey {
	if c == nil || c.bot == nil || !c.hasReply {
		return gamestate.PartyActivityKey{}
	}
	return partyActivityKey(c.bot.config.TeamNumber, gsactivity.ActivityBachHoDuong, c.window, c.callback.RunID, c.callback.Epoch)
}

func (c *TongKimController) partyActivityKey() gamestate.PartyActivityKey {
	if c == nil || c.bot == nil || !c.hasReply {
		return gamestate.PartyActivityKey{}
	}
	return partyActivityKey(c.bot.config.TeamNumber, gsactivity.ActivityTongKim, c.window, c.callback.RunID, c.callback.Epoch)
}

func (c *BaiHuTangController) partyRetreatRequested() bool {
	if c == nil {
		return false
	}
	if c.diedInRun {
		return true
	}
	state, _ := gameStateStore().PartyActivity(c.partyActivityKey())
	return state.Retreat
}

func (b *Bot) observePartyActivityLifecycle(now time.Time) {
	store := gameStateStore()
	if b == nil || store == nil {
		return
	}
	if c := b.baiHuTang; c != nil && c.diedInRun {
		if store.RecordPartyActivity(gamestate.PartyActivityState{Key: c.partyActivityKey(), Retreat: true, TriggerRole: b.role}) {
			b.flowLog("FLOW_PARTY_RETREAT", "reason", "bhd_member_died", "trigger_role", b.role, "outbound", false)
		}
	}
	if c := b.worldBoss; c != nil && c.OwnsMovement(now) && !b.radarWhileMoving() &&
		b.organizer != nil {
		leader, known := b.organizer.ConfiguredTeamLeader()
		if known && strings.EqualFold(leader, b.role) {
			b.recordPartyLeaderLife(c.partyActivityKey(), now)
		}
	}
	c := b.tongKim
	if c == nil || b.world == nil || b.world.MapTemplateID() != tongKimBattleMapID ||
		!c.hasReply || (c.callback.Phase != "ACTIVE" && c.callback.Phase != "ADMISSION") || !c.tongKimIsTeamLeader() {
		return
	}
	key := c.partyActivityKey()
	b.recordPartyLeaderLife(key, now)
}

func (b *Bot) recordPartyLeaderLife(key gamestate.PartyActivityKey, now time.Time) {
	store := gameStateStore()
	state, _ := store.PartyActivity(key)
	update := gamestate.PartyActivityState{Key: key, TriggerRole: b.role}
	switch b.CharacterLifeState() {
	case CharacterLifeDead:
		if state.LeaderDeathSeq > state.LeaderRevivedSeq {
			return
		}
		update.LeaderDeathSeq = state.LeaderDeathSeq + 1
	case CharacterLifeAlive:
		if state.LeaderDeathSeq <= state.LeaderRevivedSeq {
			return
		}
		update.LeaderRevivedSeq = state.LeaderDeathSeq
	default:
		return
	}
	if store.RecordPartyActivity(update) {
		b.flowLog("FLOW_PARTY_LEADER_LIFE", "life_state", b.CharacterLifeState(),
			"death_seq", max(state.LeaderDeathSeq, update.LeaderDeathSeq), "outbound", false)
	}
}

// TK member gặp leader ở đại doanh phía mình; không chạy xuyên tường đến
// điểm hồi sinh hậu doanh. Có leader sống tươi ngoài hậu thì Follow nhận lại.
func (c *TongKimController) leaderRegroupPoint(now time.Time) (mapdata.Point, bool) {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.tongKimInParty() || c.tongKimIsTeamLeader() ||
		c.bot.world.MapTemplateID() != tongKimBattleMapID {
		return mapdata.Point{}, false
	}
	key := c.partyActivityKey()
	state, _ := gameStateStore().PartyActivity(key)
	run := fmt.Sprintf("%s:%d", key.RunID, key.Epoch)
	if c.leaderRegroupRun != run || c.leaderRegroupSeq != state.LeaderDeathSeq {
		c.leaderRegroupRun, c.leaderRegroupSeq = run, state.LeaderDeathSeq
		c.leaderRegroupObservedAt = now
	}
	leader, leaderVisible := c.bot.visibleTeamLeader(now)
	localDeath := leaderVisible && (leader.Dead || leader.Reviving)
	if state.LeaderDeathSeq == 0 && !localDeath {
		return mapdata.Point{}, false
	}
	day := c.window.ReserveAt.Format("2006-01-02")
	memoryKey := fmt.Sprintf("tongkim.follow_death_seen.%s.%d", key.RunID, key.Epoch)
	if store := gameStateStore(); store != nil {
		if uint64(store.DailyState(c.bot.role, day).Extra[memoryKey]) >= state.LeaderDeathSeq && !localDeath {
			return mapdata.Point{}, false
		}
	}
	side := c.battlefieldSide()
	if side == 0 {
		return mapdata.Point{}, false
	}
	if leaderVisible && !leader.Dead && !leader.Reviving && state.LeaderRevivedSeq >= state.LeaderDeathSeq &&
		!leader.ObservedAt.Before(c.leaderRegroupObservedAt) {
		position := mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
		if !tongKimInRearCamp(side, position) {
			gameStateSetDailyExtra(c.bot.role, day, memoryKey, int32(state.LeaderDeathSeq))
			return mapdata.Point{}, false
		}
	}
	self, known := c.bot.world.Self()
	if !known {
		return mapdata.Point{}, false
	}
	point, found := tongKimNearestCell(tongKimMainCamp[side], mapdata.Point{X: self.Position.X, Y: self.Position.Y})
	return point, found
}

func (c *BaiHuTangController) retreatEvaluation(window gsactivity.Window, context TaskContext) TaskEvaluation {
	mapID := c.bot.world.MapTemplateID()
	if mapID == 0 {
		return taskWaitingData("bhd_retreat_map_unknown")
	}
	if !baiHuTangMap(mapID) {
		if baiHuTangMap(c.callback.MapID) {
			return c.readyAction(window, "bhd_retreat_confirm_outside", "QUERY")
		}
		return taskDone(window.OccurrenceID, "bhd_retreat_member_outside")
	}
	if baiHuTangHallMap(mapID) {
		if c.atCoach(context.Snapshot, mapID) {
			return c.readyAction(window, "bhd_retreat_coach_exit", "EXIT")
		}
		return c.readyAction(window, "bhd_retreat_move_coach", "MOVE_COACH")
	}
	if c.callback.MapID != mapID {
		return c.readyAction(window, "bhd_retreat_floor_refresh", "QUERY")
	}
	if !c.atFloorExit(context.Snapshot) {
		return c.readyAction(window, "bhd_retreat_move_exit", "MOVE_EXIT")
	}
	if c.callback.ExitOpen {
		return c.readyAction(window, "bhd_retreat_advance", "ADVANCE")
	}
	if c.nextPollDue(context.Now) {
		return c.readyAction(window, "bhd_retreat_wait_gate_query", "QUERY")
	}
	return TaskEvaluation{Status: TaskStatusWaitingExternal, TriggerReason: "bhd_retreat_wait_gate",
		NextEligibleAt: c.nextPoll, PeriodKey: window.OccurrenceID}
}

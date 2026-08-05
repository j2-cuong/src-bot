package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
)

const friendshipMaxAttempts = 3

type friendRetry struct {
	attempts int
	nextAt   time.Time
}

// AllowFriendship limits automatic acceptance to pairs explicitly configured
// in the same persistent PT or Kin.
func (c *Coordinator) AllowFriendship(role, requester string) bool {
	if c == nil {
		return false
	}
	self, selfOK := c.catalog.Role(role)
	other, otherOK := c.catalog.Role(requester)
	if !selfOK || !otherOK {
		return false
	}
	if self.TeamNumber != 0 && self.TeamNumber == other.TeamNumber {
		return true
	}
	return self.KinName != "" && strings.EqualFold(self.KinName, other.KinName)
}

// ConfirmFriendship consumes the authoritative s2c_chataddfriend result so a
// successful pair is not retried merely because the scheduler has no local UI.
func (c *Coordinator) ConfirmFriendship(role string, generation uint64, friend string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	roleKey, friendKey := friendshipKey(role), friendshipKey(friend)
	if c.friendRetries[roleKey] == nil {
		c.friendRetries[roleKey] = make(map[string]friendRetry)
	}
	retry := c.friendRetries[roleKey][friendKey]
	retry.attempts = friendshipMaxAttempts
	retry.nextAt = time.Time{}
	c.friendRetries[roleKey][friendKey] = retry
	c.log("ORG_FRIEND_ADD_CONFIRMED", "role", role, "friend", friend)
}

// ForgetFriendship invalidates a relation removed by the authoritative friend
// snapshot so both configured directions may establish it again.
func (c *Coordinator) ForgetFriendship(role string, generation uint64, friend string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForGenerationLocked(role, generation) == nil {
		return
	}
	roleKey, friendKey := friendshipKey(role), friendshipKey(friend)
	if retries := c.friendRetries[roleKey]; retries != nil {
		delete(retries, friendKey)
		if len(retries) == 0 {
			delete(c.friendRetries, roleKey)
		}
	}
	if retries := c.friendRetries[friendKey]; retries != nil {
		delete(retries, roleKey)
		if len(retries) == 0 {
			delete(c.friendRetries, friendKey)
		}
	}
	delete(c.lastFriendAction, roleKey)
	delete(c.lastFriendAction, friendKey)
	for _, team := range c.teams {
		if containsFold(team.spec.MemberNames, roleKey) && containsFold(team.spec.MemberNames, friendKey) {
			delete(team.friendDone, roleKey)
			delete(team.friendDone, friendKey)
		}
	}
	for _, kin := range c.kins {
		if containsFold(kin.spec.MemberNames, roleKey) && containsFold(kin.spec.MemberNames, friendKey) {
			delete(kin.friendDone, roleKey)
			delete(kin.friendDone, friendKey)
		}
	}
	c.log("ORG_FRIEND_REMOVED", "role", role, "friend", friend)
}

// stepTeamFriendship covers the configured PT roster even before a Kin exists.
func (c *Coordinator) stepTeamFriendship(team *teamRuntime, state *roleState, now time.Time) (Plan, bool) {
	return c.stepFriendship("team", fmt.Sprint(team.spec.Number), team.spec.MemberNames,
		team.friendDone, state, now)
}

// stepKinFriendship adds configured Kin members outside the role's PT as well.
// Actual Kin membership is deliberately not required: the requested policy is
// based on the configuration, and otherwise late Kin creation blocks friendship.
func (c *Coordinator) stepKinFriendship(kin *kinRuntime, state *roleState, now time.Time) (Plan, bool) {
	return c.stepFriendship("kin", kin.spec.Name, kin.spec.MemberNames,
		kin.friendDone, state, now)
}

// appendFriendship adds at most one relation packet without replacing the
// primary organization plan. Founding can therefore keep Hold/Travel/Cash and
// still make progress on PT/Kin friendships.
func (c *Coordinator) appendFriendship(primary Plan, state *roleState, now time.Time) Plan {
	// Keep every packet mutation as a single-packet plan. If a later friendship
	// write failed, replaying an already-sent create/invite packet would corrupt
	// retry bookkeeping and could duplicate the server action.
	if len(primary.Packets) != 0 {
		return primary
	}
	friend := Plan{}
	sent := false
	if team := c.configuredTeamFor(state); team != nil {
		friend, sent = c.stepTeamFriendship(team, state, now)
	}
	if !sent && state.info.KinName != "" {
		if kin := c.kins[strings.ToLower(state.info.KinName)]; kin != nil {
			friend, sent = c.stepKinFriendship(kin, state, now)
		}
	}
	if !sent {
		return primary
	}
	primary.Packets = append(primary.Packets, friend.Packets...)
	primary.FriendMutation = friend.FriendMutation
	if primary.State == "" {
		primary.State = friend.State
		primary.Reason = friend.Reason
	}
	return primary
}

// stepFriendship sends at most one RelationCmd request per role and tick. Both
// configured bots send the one-way TMPFRIEND request, which the server promotes
// to BIDFRIEND after seeing the reverse direction.
func (c *Coordinator) stepFriendship(scope, scopeName string, members []string,
	done map[string]bool, state *roleState, now time.Time) (Plan, bool) {

	roleKey := friendshipKey(state.info.RoleName)
	if done[roleKey] || !c.friendshipReady(state, now) {
		return Plan{}, false
	}
	if last, sent := c.lastFriendAction[roleKey]; sent &&
		now.Sub(last) < c.config.FriendshipInterval {
		return Plan{}, false
	}
	if c.friendRetries[roleKey] == nil {
		c.friendRetries[roleKey] = make(map[string]friendRetry)
	}
	retries := c.friendRetries[roleKey]

	allComplete := true
	for _, name := range members {
		if strings.EqualFold(name, state.info.RoleName) {
			continue
		}
		targetKey := friendshipKey(name)
		retry := retries[targetKey]
		if retry.attempts >= friendshipMaxAttempts {
			continue
		}
		allComplete = false
		target := c.roleSnapshot(name)
		if !c.friendshipReady(target, now) || (!retry.nextAt.IsZero() && now.Before(retry.nextAt)) {
			continue
		}
		packet, err := gsscript.BuildRelationAddFriend(name)
		if err != nil {
			c.log("ORG_FRIEND_ADD_BUILD_ERROR", "scope", scope, "name", scopeName,
				"from", state.info.RoleName, "to", name, "error", err)
			continue
		}
		attempt := retry.attempts + 1
		nextAt := now.Add(c.friendshipRetryDelay(attempt))
		return Plan{Packets: [][]byte{packet}, State: "friendship",
			Reason: scope + ":" + scopeName + ":" + name,
			FriendMutation: FriendMutation{
				Target: name, Scope: scope, ScopeName: scopeName,
				Attempt: attempt, NextAt: nextAt,
			}}, true
	}
	if allComplete {
		done[roleKey] = true
	}
	return Plan{}, false
}

func (c *Coordinator) friendshipRetryDelay(attempt int) time.Duration {
	base := c.config.FriendshipInterval
	if base <= 0 {
		base = time.Second
	}
	return base * time.Duration(1<<(attempt-1))
}

// resetFriendshipGeneration makes both directions retry after either endpoint
// reconnects. Relation data is loaded per session, so an exhausted budget from
// the previous generation is not evidence for the new one.
func (c *Coordinator) resetFriendshipGeneration(roleKey string) {
	roleKey = friendshipKey(roleKey)
	delete(c.friendRetries, roleKey)
	delete(c.lastFriendAction, roleKey)
	for sender, retries := range c.friendRetries {
		delete(retries, roleKey)
		if len(retries) == 0 {
			delete(c.friendRetries, sender)
		}
	}
	for _, team := range c.teams {
		if containsFold(team.spec.MemberNames, roleKey) {
			clearFriendshipDone(team.friendDone, team.spec.MemberNames)
		}
	}
	for _, kin := range c.kins {
		if containsFold(kin.spec.MemberNames, roleKey) {
			clearFriendshipDone(kin.friendDone, kin.spec.MemberNames)
		}
	}
}

func clearFriendshipDone(done map[string]bool, members []string) {
	for _, name := range members {
		delete(done, friendshipKey(name))
	}
}

func friendshipKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func (c *Coordinator) friendshipReady(state *roleState, now time.Time) bool {
	if state == nil || !state.online || state.snapshot.PlayerID == 0 || state.friendReadyAt.IsZero() {
		return false
	}
	return c.config.FriendshipInterval <= 0 || now.Sub(state.friendReadyAt) >= c.config.FriendshipInterval
}

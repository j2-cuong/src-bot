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

type friendshipScope struct {
	kind    string
	name    string
	targets []string
	done    map[string]bool
}

// AllowFriendship accepts only the bounded star edges that the coordinator can
// itself emit: persistent team leader/member pairs and active ritual parties.
func (c *Coordinator) AllowFriendship(role, requester string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roleSnapshot(role)
	if state == nil {
		return false
	}
	for _, scope := range c.friendshipScopes(state) {
		if containsFold(scope.targets, requester) {
			return true
		}
	}
	return false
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
	for _, team := range c.teams {
		if friendshipStarPair(team.spec.LeaderName, team.spec.MemberNames, roleKey, friendKey) {
			delete(team.friendDone, roleKey)
			delete(team.friendDone, friendKey)
		}
	}
	for _, kin := range c.kins {
		if friendshipStarPair(kin.spec.LeaderName, kin.party, roleKey, friendKey) {
			delete(kin.friendDone, roleKey)
			delete(kin.friendDone, friendKey)
		}
	}
	for _, tong := range c.tongs {
		if len(tong.party) != 0 && friendshipStarPair(tong.party[0], tong.party, roleKey, friendKey) {
			delete(tong.friendDone, roleKey)
			delete(tong.friendDone, friendKey)
		}
	}
	c.log("ORG_FRIEND_REMOVED", "role", role, "friend", friend)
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
	for _, scope := range c.friendshipScopes(state) {
		friend, sent := c.stepFriendship(scope.kind, scope.name, scope.targets,
			scope.done, state, now)
		if !sent {
			continue
		}
		primary.Packets = append(primary.Packets, friend.Packets...)
		primary.FriendMutation = friend.FriendMutation
		if primary.State == "" {
			primary.State = friend.State
			primary.Reason = friend.Reason
		}
		return primary
	}
	return primary
}

func (c *Coordinator) friendshipScopes(state *roleState) []friendshipScope {
	if state == nil {
		return nil
	}
	role := state.info.RoleName
	scopes := make([]friendshipScope, 0, 3)
	if team := c.configuredTeamFor(state); team != nil {
		scopes = append(scopes, friendshipScope{
			kind: "team", name: fmt.Sprint(team.spec.Number),
			targets: friendshipStarTargets(team.spec.LeaderName, team.spec.MemberNames, role),
			done:    team.friendDone,
		})
	}
	if kin := c.activeKinIntentFor(role); kin != nil && len(kin.party) != 0 {
		scopes = append(scopes, friendshipScope{
			kind: "kin_ritual", name: kin.spec.Name,
			targets: friendshipStarTargets(kin.party[0], kin.party, role),
			done:    kin.friendDone,
		})
	}
	if tong := c.activeTongIntentFor(role); tong != nil && len(tong.party) != 0 {
		scopes = append(scopes, friendshipScope{
			kind: "tong_ritual", name: tong.spec.Name,
			targets: friendshipStarTargets(tong.party[0], tong.party, role),
			done:    tong.friendDone,
		})
	}
	return scopes
}

func friendshipStarTargets(leader string, members []string, role string) []string {
	if len(members) < 2 || strings.TrimSpace(leader) == "" {
		return nil
	}
	if strings.EqualFold(role, leader) {
		targets := make([]string, 0, len(members)-1)
		for _, member := range members {
			if !strings.EqualFold(member, leader) {
				targets = append(targets, member)
			}
		}
		return targets
	}
	if containsFold(members, role) {
		return []string{leader}
	}
	return nil
}

func friendshipStarPair(leader string, members []string, left, right string) bool {
	if strings.EqualFold(left, right) || !containsFold(members, left) || !containsFold(members, right) {
		return false
	}
	return strings.EqualFold(left, leader) || strings.EqualFold(right, leader)
}

// stepFriendship sends at most one RelationCmd request per role and tick. Both
// configured bots send the one-way TMPFRIEND request, which the server promotes
// to BIDFRIEND after seeing the reverse direction.
func (c *Coordinator) stepFriendship(scope, scopeName string, targets []string,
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
	for _, name := range targets {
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
		if !c.takeFriendshipToken(now) {
			return Plan{}, false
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

func (c *Coordinator) takeFriendshipToken(now time.Time) bool {
	rate := c.config.FriendshipPacketsPerSecond
	if rate <= 0 {
		return true
	}
	burst := float64(c.config.FriendshipPacketBurst)
	if burst < 1 {
		return false
	}
	if c.friendRefillAt.IsZero() {
		c.friendRefillAt = now
	} else if now.After(c.friendRefillAt) {
		c.friendTokens += now.Sub(c.friendRefillAt).Seconds() * rate
		if c.friendTokens > burst {
			c.friendTokens = burst
		}
		c.friendRefillAt = now
	} else if now.Before(c.friendRefillAt) {
		c.friendRefillAt = now
	}
	if c.friendTokens < 1 {
		return false
	}
	c.friendTokens--
	return true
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
		if containsFold(kin.party, roleKey) {
			clearFriendshipDone(kin.friendDone, kin.party)
		}
	}
	for _, tong := range c.tongs {
		if containsFold(tong.party, roleKey) {
			clearFriendshipDone(tong.friendDone, tong.party)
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

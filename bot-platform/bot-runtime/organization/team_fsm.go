package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsteam"
)

type teamRuntime struct {
	spec          *TeamSpec
	dismissing    bool
	cooldownUntil time.Time
	lastCreate    time.Time
	invited       map[string]time.Time
	// friendDone marks senders whose bounded retry schedule is exhausted for
	// every configured PT peer. It is not confirmation from the relation server.
	friendDone map[string]bool
}

// teamDismissRuntime tracks one Admin command against an actual GS TeamID.
// affectedTeams are the configured bot teams whose members were in that party;
// their automatic recreation cooldown starts only after the server party is gone.
type teamDismissRuntime struct {
	affectedTeams map[uint16]struct{}
}

func (c *Coordinator) finishTeamDismissals(now time.Time) {
	for teamID, dismissal := range c.teamDismissals {
		stillActive := false
		for _, state := range c.roles {
			if state.online && state.snapshot.TeamID == teamID {
				stillActive = true
				break
			}
		}
		if stillActive {
			continue
		}
		for number := range dismissal.affectedTeams {
			team := c.teams[number]
			if team == nil {
				continue
			}
			team.dismissing = false
			team.cooldownUntil = now.Add(c.config.TeamRecreateDelay)
			clear(team.invited)
			c.pauseRitualsForConfiguredTeam(team, now)
		}
		delete(c.teamDismissals, teamID)
		c.log("ORG_SERVER_TEAM_COOLDOWN", "team_id", teamID,
			"until", now.Add(c.config.TeamRecreateDelay).Format(time.RFC3339))
	}
}

func (c *Coordinator) configuredTeamFor(state *roleState) *teamRuntime {
	if state == nil || state.info.TeamNumber == 0 {
		return nil
	}
	return c.teams[state.info.TeamNumber]
}

// planAdminTeamDismiss keeps issuing per-session cleanup until every online
// configured member reports TeamID=0. Only then does the ten-minute timer start.
func (c *Coordinator) planAdminTeamDismiss(state *roleState, now time.Time) (Plan, bool) {
	team := c.configuredTeamFor(state)
	if team == nil || !team.dismissing {
		return Plan{}, false
	}
	if c.activeKinIntentFor(state.info.RoleName) != nil || c.activeTongIntentFor(state.info.RoleName) != nil {
		return Plan{State: "team_dismiss_wait_ritual"}, true
	}
	if state.snapshot.TeamID != 0 {
		if !state.lastAction.IsZero() && now.Sub(state.lastAction) < c.config.ActionInterval {
			return Plan{State: "team_dismissing"}, true
		}
		packet := gsteam.BuildLeave()
		action := "admin_leave_team"
		if state.snapshot.TeamLeaderID != 0 && state.snapshot.TeamLeaderID == state.snapshot.PlayerID {
			packet = gsteam.BuildDismiss()
			action = "admin_dismiss_team"
		}
		return Plan{Packets: [][]byte{packet}, State: action}, true
	}
	if c.allOnlineTeamMembersFree(team) {
		team.dismissing = false
		team.cooldownUntil = now.Add(c.config.TeamRecreateDelay)
		clear(team.invited)
		c.pauseRitualsForConfiguredTeam(team, now)
		c.log("ORG_CONFIG_TEAM_COOLDOWN", "team", team.spec.Number,
			"until", team.cooldownUntil.Format(time.RFC3339))
	}
	return Plan{State: "team_dismissing", Reason: fmt.Sprintf("team:%d", team.spec.Number)}, true
}

func (c *Coordinator) configuredTeamAutomationPaused(state *roleState, now time.Time) (time.Time, bool) {
	team := c.configuredTeamFor(state)
	if team == nil {
		return time.Time{}, false
	}
	if team.dismissing {
		return time.Time{}, true
	}
	if !team.cooldownUntil.IsZero() && now.Before(team.cooldownUntil) {
		return team.cooldownUntil, true
	}
	return time.Time{}, false
}

// Admin dismissal owns the whole actual server party. Pause any Kin/Tong
// ritual that had frozen members from the affected configured team, otherwise
// it would immediately rebuild a second party and block manual invitations.
func (c *Coordinator) pauseRitualsForConfiguredTeam(team *teamRuntime, now time.Time) {
	for _, kin := range c.kins {
		if kin.state < kinBuildParty || kin.state > kinCreate ||
			!rostersOverlap(kin.party, team.spec.MemberNames) {
			continue
		}
		c.log("ORG_RITUAL_PAUSED_BY_ADMIN", "kind", "kin", "kin", kin.spec.Name,
			"team", team.spec.Number)
		kin.party = nil
		c.setKinState(kin, kinWaitParty, now, "admin_team_cooldown")
	}
	for _, tong := range c.tongs {
		if tong.state < tongBuildParty || tong.state > tongCreate ||
			!rostersOverlap(tong.party, team.spec.MemberNames) {
			continue
		}
		c.log("ORG_RITUAL_PAUSED_BY_ADMIN", "kind", "tong", "tong", tong.spec.Name,
			"team", team.spec.Number)
		tong.party = nil
		c.setTongState(tong, tongWaitKins, now, "admin_team_cooldown")
	}
}

func rostersOverlap(left, right []string) bool {
	for _, name := range left {
		if containsFold(right, name) {
			return true
		}
	}
	return false
}

func (c *Coordinator) allOnlineTeamMembersFree(team *teamRuntime) bool {
	for _, name := range team.spec.MemberNames {
		member := c.roleSnapshot(name)
		if member != nil && member.online && member.snapshot.TeamID != 0 {
			return false
		}
	}
	return true
}

func (c *Coordinator) teamHasActiveRitual(team *teamRuntime) bool {
	for _, name := range team.spec.MemberNames {
		if c.activeKinIntentFor(name) != nil || c.activeTongIntentFor(name) != nil {
			return true
		}
	}
	return false
}

func (c *Coordinator) planConfiguredTeam(state *roleState, now time.Time) Plan {
	if c.config.RequireTeamSnapshot && !state.snapshot.TeamKnown {
		return Plan{}
	}
	team := c.configuredTeamFor(state)
	if team == nil {
		return Plan{}
	}
	if c.activeKinIntentFor(state.info.RoleName) != nil || c.activeTongIntentFor(state.info.RoleName) != nil {
		return Plan{}
	}
	if !team.cooldownUntil.IsZero() {
		if now.Before(team.cooldownUntil) {
			return Plan{State: "team_cooldown", Reason: team.cooldownUntil.Format(time.RFC3339)}
		}
		if !c.allOnlineTeamMembersFree(team) {
			return Plan{State: "team_wait_free", Reason: fmt.Sprintf("team:%d", team.spec.Number)}
		}
		team.cooldownUntil = time.Time{}
		c.log("ORG_CONFIG_TEAM_RECREATE_READY", "team", team.spec.Number)
	}

	leader := c.roleSnapshot(team.spec.LeaderName)
	if leader == nil || !leader.online || leader.snapshot.PlayerID == 0 {
		return Plan{State: "team_leader_offline", Reason: team.spec.LeaderName}
	}
	if !strings.EqualFold(state.info.RoleName, team.spec.LeaderName) {
		if c.shouldDismissOrphanedConfiguredTeam(team, state, leader) {
			c.log("ORG_ORPHANED_TEAM_DISMISS", "team", team.spec.Number,
				"captain", state.info.RoleName, "team_id", state.snapshot.TeamID,
				"leader", team.spec.LeaderName)
			return Plan{Packets: [][]byte{gsteam.BuildDismiss()}, State: "team_orphaned_dismiss"}
		}
		if state.snapshot.TeamID == 0 {
			return Plan{State: "team_wait_invite", Reason: team.spec.LeaderName}
		}
		if state.snapshot.TeamLeaderID == leader.snapshot.PlayerID {
			return Plan{State: "team_active", Reason: fmt.Sprintf("team:%d", team.spec.Number)}
		}
		return Plan{State: "team_manual", Reason: fmt.Sprintf("team:%d", state.snapshot.TeamID)}
	}

	snapshot := state.snapshot
	if snapshot.TeamID == 0 {
		// A configured member may currently be using a manually-created party.
		// Do not create a second key while any online member is still grouped.
		if !c.allOnlineTeamMembersFree(team) {
			return Plan{State: "team_wait_free", Reason: fmt.Sprintf("team:%d", team.spec.Number)}
		}
		if team.lastCreate.IsZero() || now.Sub(team.lastCreate) >= c.config.InviteInterval {
			return Plan{Packets: [][]byte{gsteam.BuildCreate()}, State: "team_create",
				TeamMutation: TeamMutation{Kind: TeamMutationCreate, TeamNumber: team.spec.Number}}
		}
		return Plan{State: "team_wait_sync"}
	}
	if snapshot.TeamLeaderID != 0 && snapshot.TeamLeaderID != snapshot.PlayerID {
		return Plan{State: "team_manual", Reason: fmt.Sprintf("team:%d", snapshot.TeamID)}
	}
	if rosterHasOutsider(snapshot.TeamMembers, team.spec.MemberNames) {
		return Plan{State: "team_manual", Reason: fmt.Sprintf("team:%d", snapshot.TeamID)}
	}

	for _, name := range team.spec.MemberNames[1:] {
		if containsFold(snapshot.TeamMembers, name) {
			continue
		}
		member := c.roleSnapshot(name)
		if member == nil || !member.online || member.snapshot.TeamID != 0 {
			continue
		}
		key := strings.ToLower(name)
		if last := team.invited[key]; !last.IsZero() && now.Sub(last) < c.config.InviteInterval {
			continue
		}
		return Plan{
			Packets: [][]byte{gsteam.BuildInviteByName(name)},
			State:   "team_invite",
			Reason:  name,
			TeamMutation: TeamMutation{Kind: TeamMutationInvite,
				TeamNumber: team.spec.Number, Target: name},
		}
	}
	return Plan{State: "team_active", Reason: fmt.Sprintf("team:%d", team.spec.Number)}
}

// When the configured captain disconnects, GameCenter promotes another member.
// Once the configured captain is back and free, a party containing only this
// configured roster is an orphaned automatic party, not a manual party. Its
// promoted captain dismisses it so the configured captain can rebuild one key.
func (c *Coordinator) shouldDismissOrphanedConfiguredTeam(team *teamRuntime, state, leader *roleState) bool {
	snapshot := state.snapshot
	if snapshot.TeamID == 0 || snapshot.PlayerID == 0 ||
		snapshot.TeamLeaderID != snapshot.PlayerID || leader.snapshot.TeamID != 0 {
		return false
	}
	if containsFold(snapshot.TeamMembers, team.spec.LeaderName) {
		return false
	}
	return rosterOnlyConfigured(snapshot.TeamMembers, team.spec.MemberNames)
}

func rosterOnlyConfigured(roster, configured []string) bool {
	if len(roster) == 0 {
		return false
	}
	for _, name := range roster {
		if strings.TrimSpace(name) == "" || !containsFold(configured, name) {
			return false
		}
	}
	return true
}

func rosterHasOutsider(roster, configured []string) bool {
	for _, name := range roster {
		if strings.TrimSpace(name) != "" && !containsFold(configured, name) {
			return true
		}
	}
	return false
}

// planRitualTeamRelease gives Kin/Tong founding teams priority over persistent
// teams. A Kin member may leave, but every Tong participant is a Kin captain
// and must dismiss the old party so the server cannot transfer its captaincy.
func (c *Coordinator) planRitualTeamRelease(state *roleState, now time.Time) (Plan, bool) {
	leaderName, party, ok := c.ritualPartyFor(state.info.RoleName)
	if !ok || state.snapshot.TeamID == 0 {
		return Plan{}, false
	}
	releaseRequired := false
	kinIntent := c.activeKinIntentFor(state.info.RoleName)
	if kin := kinIntent; kin != nil {
		leader := c.roleSnapshot(kin.spec.LeaderName)
		releaseRequired = kin.state == kinBlocked ||
			leader != nil && leader.snapshot.Kin.KinID != 0
	}
	tongIntent := c.activeTongIntentFor(state.info.RoleName)
	if tong := tongIntent; tong != nil {
		leader := c.roleSnapshot(tong.party[0])
		releaseRequired = releaseRequired || tong.state == tongBlocked ||
			leader != nil && leader.snapshot.Kin.TongID != 0
	}
	if !state.lastAction.IsZero() && now.Sub(state.lastAction) < c.config.ActionInterval {
		return Plan{Hold: true, State: "ritual_release_wait"}, true
	}
	leader := c.roleSnapshot(leaderName)
	if leader != nil && leader.snapshot.PlayerID != 0 &&
		state.snapshot.TeamLeaderID == leader.snapshot.PlayerID &&
		!rosterHasOutsider(state.snapshot.TeamMembers, party) && !releaseRequired {
		return Plan{}, false
	}
	packet := gsteam.BuildLeave()
	action := "ritual_leave_team"
	// Before the Tong ritual is assembled, every participant can still captain
	// a distinct persistent team and must dismiss it. Once all participants
	// share the master's team, only the ritual master dismisses; members leave.
	tongDismissRequired := false
	if tongIntent != nil && len(tongIntent.party) != 0 {
		master := c.roleSnapshot(tongIntent.party[0])
		tongTeamAssembled := master != nil && master.snapshot.TeamID != 0 &&
			master.snapshot.TeamID == state.snapshot.TeamID
		tongDismissRequired = !tongTeamAssembled ||
			strings.EqualFold(state.info.RoleName, tongIntent.party[0])
	}
	if tongDismissRequired ||
		(state.snapshot.TeamLeaderID != 0 && state.snapshot.TeamLeaderID == state.snapshot.PlayerID) {
		packet = gsteam.BuildDismiss()
		action = "ritual_dismiss_team"
	}
	return Plan{Packets: [][]byte{packet}, Hold: true, State: action}, true
}

func (c *Coordinator) ritualPartyFor(role string) (string, []string, bool) {
	if kin := c.activeKinIntentFor(role); kin != nil && len(kin.party) > 0 {
		return kin.party[0], kin.party, true
	}
	if tong := c.activeTongIntentFor(role); tong != nil && len(tong.party) > 0 {
		return tong.party[0], tong.party, true
	}
	return "", nil, false
}

func (c *Coordinator) ritualPartyReleased(party []string) bool {
	for _, name := range party {
		state := c.roleSnapshot(name)
		if state != nil && state.online && state.snapshot.TeamID != 0 {
			return false
		}
	}
	return true
}

// queueRitualTeamTeardown preserves cleanup after a pre-create roster is
// cancelled. The ritual intent can then be rebuilt without leaving the
// remaining online roles stranded in the old server party.
func (c *Coordinator) queueRitualTeamTeardown(party []string, kind, name string) {
	for _, role := range party {
		state := c.roleSnapshot(role)
		if state == nil || !state.online || state.snapshot.TeamID == 0 {
			continue
		}
		state.pendingTeamDismissID = state.snapshot.TeamID
		c.log("ORG_RITUAL_TEAM_TEARDOWN_QUEUED", "kind", kind, "name", name,
			"role", state.info.RoleName, "team_id", state.snapshot.TeamID)
	}
}

// finalizeReleasedRitualParties clears a completed release from any online
// participant's tick. This must not depend on the Kin/Tong leader remaining
// connected after a create confirmation or a blocked ritual.
func (c *Coordinator) finalizeReleasedRitualParties() {
	for _, kin := range c.kins {
		if len(kin.party) == 0 || !c.kinPartyReleaseFinalizable(kin) ||
			!c.ritualPartyReleased(kin.party) {
			continue
		}
		kin.party = nil
		c.log("ORG_PARTY_RELEASED", "kind", "kin", "kin", kin.spec.Name,
			"reason", "server_team_teardown_confirmed")
	}
	for _, tong := range c.tongs {
		if len(tong.party) == 0 || !c.tongPartyReleaseFinalizable(tong) ||
			!c.ritualPartyReleased(tong.party) {
			continue
		}
		tong.party = nil
		c.log("ORG_PARTY_RELEASED", "kind", "tong", "tong", tong.spec.Name,
			"reason", "server_team_teardown_confirmed")
	}
}

func (c *Coordinator) kinPartyReleaseFinalizable(kin *kinRuntime) bool {
	if kin == nil {
		return false
	}
	if kin.state == kinBlocked {
		return true
	}
	leader := c.roleSnapshot(kin.spec.LeaderName)
	return leader != nil && leader.snapshot.Kin.KinID != 0
}

func (c *Coordinator) tongPartyReleaseFinalizable(tong *tongRuntime) bool {
	if tong == nil {
		return false
	}
	if tong.state == tongBlocked {
		return true
	}
	if len(tong.party) == 0 {
		return false
	}
	master := c.roleSnapshot(tong.party[0])
	return master != nil && master.snapshot.Kin.TongID != 0
}

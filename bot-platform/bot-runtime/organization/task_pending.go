package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gstong"
)

// RoleTaskPending reports whether actionable login-time organization work still
// has priority over lower-level bot tasks. Open-ended convergence waits are not
// pending: Plan keeps observing them after item workflows finish.
func (c *Coordinator) RoleTaskPending(role string, now time.Time) (bool, string) {
	if c == nil {
		return false, ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.config.Enabled {
		return false, ""
	}

	state := c.roleSnapshot(role)
	if state == nil || !state.online {
		return false, ""
	}
	if state.pendingKinInvite != nil || state.pendingTongInvite != nil ||
		state.pendingLeaveTeam || state.pendingTeamDismissID != 0 {
		return true, "pending_reply"
	}
	if c.activeKinIntentFor(role) != nil || c.activeTongIntentFor(role) != nil {
		return true, "founding_ritual"
	}

	if pending, reason := c.configuredTeamTaskPending(state, now); pending {
		return true, reason
	}
	if pending, reason := c.kinTaskPending(state, now); pending {
		return true, reason
	}
	if pending, reason := c.tongTaskPending(state, now); pending {
		return true, reason
	}
	if c.config.FriendshipEnabled {
		roleKey := friendshipKey(role)
		if team := c.configuredTeamFor(state); team != nil &&
			c.friendshipTaskPending(team.spec.MemberNames, team.friendDone, roleKey, state, now) {
			return true, "team_friendship"
		}
		if kin := c.kins[strings.ToLower(state.info.KinName)]; kin != nil &&
			c.friendshipTaskPending(kin.spec.MemberNames, kin.friendDone, roleKey, state, now) {
			return true, "kin_friendship"
		}
	}
	return false, ""
}

func (c *Coordinator) configuredTeamTaskPending(state *roleState, now time.Time) (bool, string) {
	if !c.config.TeamEnabled {
		return false, ""
	}
	if c.config.RequireTeamSnapshot && !state.snapshot.TeamKnown {
		if state.seenAt.IsZero() || now.Sub(state.seenAt) < c.config.SyncTimeout {
			return true, "team_snapshot_pending"
		}
		return false, ""
	}
	team := c.configuredTeamFor(state)
	if team == nil {
		return false, ""
	}
	if team.dismissing {
		return state.snapshot.TeamID != 0, "team_dismissing"
	}
	if !team.cooldownUntil.IsZero() && now.Before(team.cooldownUntil) {
		return false, ""
	}
	if !team.cooldownUntil.IsZero() && !c.allOnlineTeamMembersFree(team) {
		return false, ""
	}

	leader := c.roleSnapshot(team.spec.LeaderName)
	if leader == nil || !leader.online || leader.snapshot.PlayerID == 0 {
		return false, ""
	}
	if !strings.EqualFold(state.info.RoleName, team.spec.LeaderName) {
		if c.shouldDismissOrphanedConfiguredTeam(team, state, leader) {
			return true, "team_orphaned_dismiss"
		}
		if state.snapshot.TeamID != 0 {
			return false, ""
		}
		if leader.snapshot.TeamID == 0 {
			if c.allOnlineTeamMembersFree(team) {
				return true, "team_wait_invite"
			}
			return false, ""
		}
		if leader.snapshot.TeamLeaderID != 0 &&
			leader.snapshot.TeamLeaderID != leader.snapshot.PlayerID {
			return false, ""
		}
		if rosterHasOutsider(leader.snapshot.TeamMembers, team.spec.MemberNames) {
			return false, ""
		}
		return true, "team_wait_invite"
	}

	if state.snapshot.TeamID == 0 {
		if !c.allOnlineTeamMembersFree(team) {
			return false, ""
		}
		return true, "team_create"
	}
	if state.snapshot.TeamLeaderID != 0 && state.snapshot.TeamLeaderID != state.snapshot.PlayerID {
		return false, ""
	}
	if rosterHasOutsider(state.snapshot.TeamMembers, team.spec.MemberNames) {
		return false, ""
	}
	for _, name := range team.spec.MemberNames[1:] {
		if containsFold(state.snapshot.TeamMembers, name) {
			continue
		}
		member := c.roleSnapshot(name)
		if member != nil && member.online && member.snapshot.TeamID == 0 {
			return true, "team_invite:" + name
		}
	}
	return false, ""
}

func (c *Coordinator) kinTaskPending(state *roleState, now time.Time) (bool, string) {
	kin := c.kins[strings.ToLower(state.info.KinName)]
	if kin == nil || kin.state == kinDone || kin.state == kinBlocked ||
		!strings.EqualFold(state.info.RoleName, kin.spec.LeaderName) {
		return false, ""
	}

	snapshot := state.snapshot
	if snapshot.Kin.KinID != 0 {
		if c.kinPostCreateTaskPending(kin, state, now) {
			return true, "kin_" + kin.state.String()
		}
		return false, ""
	}
	if !c.config.CreateEnabled {
		return false, ""
	}

	switch kin.state {
	case kinWaitSelf, kinWaitParty:
		// The leader's own PlayerID and camp arrive during login. Keep this
		// self-readiness phase ahead of item work; unlike another
		// configured member being offline, it can become actionable this session.
		if snapshot.PlayerID == 0 || !snapshot.Camp.Valid() {
			return true, "kin_" + kin.state.String()
		}
		if snapshot.Level < c.config.KinCreateMinLevel {
			return false, ""
		}
		party, ok := c.selectKinParty(kin, state)
		if !ok || snapshot.TeamID != 0 && !foundingTeamAdoptable(snapshot, party) {
			return false, ""
		}
		return true, "kin_" + kin.state.String()
	case kinBuildParty, kinTravel, kinEnsureCash, kinCreate, kinWaitSync:
		return true, "kin_" + kin.state.String()
	default:
		return false, ""
	}
}

func (c *Coordinator) kinPostCreateTaskPending(kin *kinRuntime, leader *roleState, now time.Time) bool {
	snapshot := leader.snapshot
	roster := snapshot.KinRoster
	if roster == nil || roster.KinID != snapshot.Kin.KinID ||
		!strings.EqualFold(roster.Name, kin.spec.Name) {
		return false
	}

	if c.config.InviteEnabled && roster.Occupancy() < c.config.ServerKinCap {
		for _, name := range kin.spec.MemberNames {
			if strings.EqualFold(name, kin.spec.LeaderName) {
				continue
			}
			if _, inKin := roster.FindName(name); inKin {
				continue
			}
			target := c.roleSnapshot(name)
			if target != nil && target.online && kinInviteSkipReason(target, c.config) == "" {
				return true
			}
		}
	}

	if c.config.PromotionEnabled {
		for _, member := range roster.Members {
			if member.Figure != gskin.FigureSigned {
				continue
			}
			if asked := kin.asked[member.MemberID]; !asked.IsZero() &&
				now.Sub(asked) < c.config.SyncTimeout {
				return true
			}
			return kin.lastPromote.IsZero() || now.Sub(kin.lastPromote) >= c.config.PromoteInterval
		}
	}

	if !c.config.OfficeEnabled || kin.spec.AssistantName == "" {
		return false
	}
	desired, inKin := roster.FindName(kin.spec.AssistantName)
	if !inKin || desired.Figure != gskin.FigureRegular {
		return false
	}
	if current, exists := roster.Assistant(); exists && current.MemberID != desired.MemberID &&
		!c.config.ReplaceOffice {
		return false
	}
	if kin.assistantMemberID == desired.MemberID && !kin.assistantAsked.IsZero() &&
		now.Sub(kin.assistantAsked) < c.config.SyncTimeout {
		return true
	}
	return kin.lastAssistant.IsZero() || now.Sub(kin.lastAssistant) >= c.config.AssistantCooldown
}

func (c *Coordinator) tongTaskPending(state *roleState, now time.Time) (bool, string) {
	tong := c.tongs[strings.ToLower(state.info.TongName)]
	if tong == nil || tong.state == tongDone || tong.state == tongBlocked {
		return false, ""
	}
	masterKin := c.kins[strings.ToLower(tong.spec.MasterKin)]
	if masterKin == nil || !strings.EqualFold(state.info.RoleName, masterKin.spec.LeaderName) {
		return false, ""
	}
	if state.snapshot.Kin.KinID == 0 || state.snapshot.Kin.Figure != gskin.FigureCaptain {
		return false, ""
	}
	if state.snapshot.Kin.TongID != 0 {
		if c.tongPostCreateTaskPending(tong, state) {
			return true, fmt.Sprintf("tong_%s", tong.state.String())
		}
		return false, ""
	}
	if !c.config.CreateEnabled {
		return false, ""
	}

	switch tong.state {
	case tongWaitKins:
		if party, ok := c.selectTongParty(tong, state); ok && len(party) == c.config.TongPartySize {
			return true, fmt.Sprintf("tong_%s", tong.state.String())
		}
		return false, ""
	case tongBuildParty, tongTravel, tongEnsureCash, tongCreate, tongWaitSync:
		return true, fmt.Sprintf("tong_%s", tong.state.String())
	default:
		return false, ""
	}
}

func (c *Coordinator) tongPostCreateTaskPending(tong *tongRuntime, master *roleState) bool {
	snapshot := master.snapshot
	kins := snapshot.TongKins
	if kins == nil || snapshot.TongBase != nil &&
		!strings.EqualFold(snapshot.TongBase.Name, tong.spec.Name) {
		return false
	}

	if c.config.InviteEnabled && kins.Count() < c.config.TongKinCap {
		for _, kinName := range tong.spec.KinNames {
			if _, joined := kins.FindName(kinName); joined {
				continue
			}
			kinSpec, ok := c.catalog.Kin(kinName)
			if !ok {
				continue
			}
			target := c.roleSnapshot(kinSpec.LeaderName)
			if target != nil && target.online && target.snapshot.PlayerID != 0 &&
				target.snapshot.Kin.KinID != 0 && target.snapshot.Kin.Figure == gskin.FigureCaptain &&
				target.snapshot.Kin.TongID == 0 {
				return true
			}
		}
	}

	if !c.config.OfficeEnabled {
		return false
	}
	masterKin, joined := kins.FindName(tong.spec.MasterKin)
	if !joined || masterKin.TongFigure != gstong.FigureMaster {
		return false
	}
	for _, elderKin := range tong.spec.ElderKins {
		entry, joined := kins.FindName(elderKin)
		if !joined || entry.TongFigure != gstong.FigureElder {
			return false
		}
	}
	if tong.spec.ViceKin == "" {
		return false
	}
	vice, joined := kins.FindName(tong.spec.ViceKin)
	if !joined || vice.TongFigure != gstong.FigureElder {
		return false
	}
	for _, entry := range kins.Kins {
		if !entry.Deleted && entry.KinID != vice.KinID &&
			entry.TongFigure == gstong.FigureViceMaster && !c.config.ReplaceOffice {
			return false
		}
	}
	_, hasCaptain := vice.Captain()
	return hasCaptain
}

func (c *Coordinator) friendshipTaskPending(members []string, done map[string]bool, roleKey string,
	state *roleState, now time.Time) bool {
	if done[roleKey] || !c.friendshipReady(state, now) {
		return false
	}
	for _, name := range members {
		if friendshipKey(name) == roleKey {
			continue
		}
		peer := c.roleSnapshot(name)
		if !c.friendshipReady(peer, now) {
			continue
		}
		if c.friendRetries[roleKey][friendshipKey(name)].attempts < friendshipMaxAttempts {
			return true
		}
	}
	return false
}

package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsteam"
)

type teamRuntime struct {
	spec                 *TeamSpec
	dismissing           bool
	cooldownUntil        time.Time
	relocateBeforeCreate bool
	relocateMapID        int32
	relocateSince        time.Time
	relocateAttempts     int
	relocateRetryAt      time.Time
	// relocateFromMapID là map đã SINH RA yêu cầu dời đội. Lối thoát "cả đội
	// đang co cụm thì lập ngay tại chỗ" không được phép nhận map này: co cụm
	// TRÊN CHÍNH map phải rời đi chính là tình huống mà việc dời sinh ra để
	// xử lý, nên nhận nó ở đó là gỡ cờ mà không dời được một bước nào.
	relocateFromMapID int32
	// tongRecoveryDone chốt rằng đội này ĐÃ hoàn tất một lần dời sau khi lập
	// bang ở Dương Châu. Đây là một lần PHỤC HỒI, không phải một chính sách
	// thường trực: nếu để nó bật lại theo điều kiện mức (đội trưởng đang đứng
	// ở Dương Châu và đã có bang), mỗi lần đội trưởng quay lại Dương Châu —
	// nghi lễ tộc/bang nào cũng đưa nó về đó — là một lần giải tán đội.
	tongRecoveryDone bool
	lastCreate       time.Time
	invited          map[string]time.Time
	// friendDone marks senders whose bounded leader/member star is exhausted.
	// It is not confirmation from the relation server.
	friendDone map[string]bool
}

func (c *Coordinator) dispersalMapForRole(role string, offset int) int32 {
	if info, ok := c.catalog.Role(role); ok && info.HomeMapID > 0 {
		return info.HomeMapID
	}
	maps := c.config.DispersalMapIDs
	if len(maps) == 0 {
		return c.config.YangzhouMapID
	}
	index := 0
	if info, ok := c.catalog.Role(role); ok && info.TeamNumber > 0 {
		index = int(info.TeamNumber - 1)
	} else {
		for _, char := range strings.ToLower(role) {
			index += int(char)
		}
	}
	index = (index + offset) % len(maps)
	if index < 0 {
		index += len(maps)
	}
	return maps[index]
}

func (c *Coordinator) markConfiguredTeamsForRelocation(party []string, now time.Time, reason string) {
	marked := make(map[uint16]struct{})
	for _, role := range party {
		info, ok := c.catalog.Role(role)
		if !ok || info.TeamNumber == 0 {
			continue
		}
		if _, exists := marked[info.TeamNumber]; exists {
			continue
		}
		team := c.teams[info.TeamNumber]
		if team == nil {
			continue
		}
		marked[info.TeamNumber] = struct{}{}
		team.relocateBeforeCreate = true
		team.relocateAttempts = 0
		team.relocateMapID = c.dispersalMapForRole(team.spec.LeaderName, 0)
		team.relocateFromMapID = c.leaderMapID(team)
		team.relocateSince = now
		team.relocateRetryAt = time.Time{}
		c.log("ORG_CONFIG_TEAM_RELOCATE_REQUIRED", "team", team.spec.Number,
			"leader", team.spec.LeaderName, "map_id", team.relocateMapID, "reason", reason)
	}
}

// leaderMapID trả map hiện tại của đội trưởng cấu hình, 0 nếu chưa biết.
func (c *Coordinator) leaderMapID(team *teamRuntime) int32 {
	if team == nil {
		return 0
	}
	leader := c.roleSnapshot(team.spec.LeaderName)
	if leader == nil || !leader.online {
		return 0
	}
	return leader.snapshot.MapTemplateID
}

// ensureConfiguredTeamRelocation là một lần PHỤC HỒI, chạy đúng một lần cho
// mỗi đội trong một phiên: đội trưởng vừa lập bang ở Dương Châu thì tổ đội
// được dựng ngay tại đó, và cả hạm đội dồn về một map là điều phải gỡ.
//
// VÌ SAO PHẢI CÓ CHỐT tongRecoveryDone.
//
// Điều kiện của hàm này là MỨC, không phải SƯỜN: "đội trưởng đang ở Dương Châu
// và đã có bang". Sau khi bang lập xong, vế thứ hai đúng vĩnh viễn, còn vế thứ
// nhất đúng lại mỗi lần một nghi lễ tộc/bang kéo đội trưởng về Dương Châu. Ghép
// với lối thoát co cụm ở planConfiguredTeam, hai cái đó tạo thành một vòng kín:
//
//	đặt cờ dời -> giải tán đội -> thấy cả đội co cụm (ở CHÍNH Dương Châu) ->
//	gỡ cờ -> lập lại đội -> nhịp sau đặt cờ dời lại...
//
// Đo trên log 03/09/2026: 443 dòng ORG_CONFIG_TEAM_RELOCATED map_id=26 (Dương
// Châu) và 488 dòng TEAM_CREATED, mỗi đội tạo rồi rã cứ 4-6 giây liên tục từ
// 20:18 tới hết phiên; số hiệu tổ đội của một nhân vật chạy từ 3 tới 251. Hậu
// quả dây chuyền: 0/300 nhân vật ở trong tổ đội lúc Tống Kim mở, nên 4.806 dòng
// TONG_KIM_REAR_CAMP_GATE_BLOCKED (cổng Hậu Doanh đòi tổ đội), không PT nào
// theo được đội trưởng, và không ai đánh trả theo đội. Đây cũng là nguồn tải
// CPU thường trực: mỗi vòng là một gói lập đội + một gói giải tán + cả chuỗi
// tính lại kế hoạch tổ chức cho từng thành viên.
func (c *Coordinator) ensureConfiguredTeamRelocation(team *teamRuntime, state *roleState,
	now time.Time) {
	if team == nil || state == nil || team.relocateBeforeCreate || team.tongRecoveryDone ||
		!strings.EqualFold(team.spec.LeaderName, state.info.RoleName) ||
		state.snapshot.Kin.TongID == 0 || state.snapshot.MapTemplateID != c.config.YangzhouMapID {
		return
	}
	team.relocateBeforeCreate = true
	team.relocateAttempts = 0
	team.relocateMapID = c.dispersalMapForRole(team.spec.LeaderName, 0)
	team.relocateFromMapID = state.snapshot.MapTemplateID
	team.relocateSince = now
	team.relocateRetryAt = time.Time{}
	c.log("ORG_CONFIG_TEAM_RELOCATE_REQUIRED", "team", team.spec.Number,
		"leader", team.spec.LeaderName, "map_id", team.relocateMapID,
		"reason", "recover_tong_created_in_yangzhou")
}

// teamDismissRuntime tracks one Admin command against an actual GS TeamID.
// affectedTeams are the configured bot teams whose members were in that party;
// their automatic recreation cooldown starts only after the server party is gone.
type teamDismissRuntime struct {
	ownerRole     string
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
		c.log("ORG_SERVER_TEAM_COOLDOWN", "role", dismissal.ownerRole, "team_id", teamID,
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

// ConfiguredTeamPaused cho biết PT cấu hình của một nhân vật có đang bị admin
// giải tán hoặc còn trong thời gian chờ tạo lại không.
//
// Cần công khai vì phía hành vi phải PHÂN BIỆT hai lý do "chưa có PT": chưa
// tới lượt ghép, hay admin CỐ Ý giải tán để cho đánh nhau. Hai trường hợp đó
// đòi hai xử lý ngược nhau.
func (c *Coordinator) ConfiguredTeamPaused(role string, now time.Time) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil {
		return time.Time{}, false
	}
	return c.configuredTeamAutomationPaused(state, now)
}

// HoldConfiguredTeamPaused đẩy hạn chờ tạo lại PT về phía trước.
//
// Dùng khi một hoạt động PK đang chạy: hạn mặc định là mười phút, mà một trận
// PK có thể dài hơn thế. Hết hạn giữa trận thì Coordinator lập lại PT cũ và
// các thành viên vừa được tách ra lại thành đồng đội — không đánh nhau được
// nữa, đúng cái hỏng cần tránh. Chỉ đẩy hạn, không bao giờ rút ngắn.
func (c *Coordinator) HoldConfiguredTeamPaused(role string, until time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil {
		return false
	}
	team := c.configuredTeamFor(state)
	if team == nil || team.cooldownUntil.IsZero() {
		return false
	}
	if until.After(team.cooldownUntil) {
		team.cooldownUntil = until
	}
	return true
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
		clearKinParty(kin)
		c.setKinState(kin, kinWaitParty, now, "admin_team_cooldown")
	}
	for _, tong := range c.tongs {
		if tong.state < tongBuildParty || tong.state > tongCreate ||
			!rostersOverlap(tong.party, team.spec.MemberNames) {
			continue
		}
		c.log("ORG_RITUAL_PAUSED_BY_ADMIN", "kind", "tong", "tong", tong.spec.Name,
			"team", team.spec.Number)
		clearTongParty(tong)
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

// configuredTeamCoLocated cho biết PT đủ người để lập ngay tại map đưa vào:
// tối thiểu đội trưởng + 1 thành viên đang online và TẤT CẢ thành viên đang
// online đều đứng cùng map đó.
//
// Bản đầu đòi MỌI thành viên cấu hình phải online — một con rớt mạng (hoặc
// 3 con chưa tới nổi map báo danh như lượt 02/09) là khoá luôn việc lập đội
// tại chỗ giữa trận, cả PT đứng chết trong Hậu Doanh. Cổng server ở cổng
// Hậu Doanh chỉ đòi danh sách thành viên khác rỗng, nên đội 4-5 người vẫn
// ra được cổng; thành viên online sau sẽ được mời bổ sung theo nhịp thường.
// Cột sàn "đội trưởng + 1" là để không sinh tổ đội một người — server chấp
// nhận đội đó nhưng nó phá cấu hình PT (xem ghi chú cổng tổ đội trong
// botbehavior/tongkim_movement.go).
func (c *Coordinator) configuredTeamCoLocated(team *teamRuntime, mapID int32) bool {
	if team == nil || mapID <= 0 {
		return false
	}
	online := 0
	for _, name := range team.spec.MemberNames {
		member := c.roleSnapshot(name)
		if member == nil || !member.online {
			continue
		}
		if member.snapshot.MapTemplateID != mapID {
			return false
		}
		online++
	}
	return online >= 2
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

// ConfiguredTeamLeader trả về tên đội trưởng của PT cấu hình mà role thuộc về.
//
// Phía hành vi (Tống Kim, Bạch Hổ...) cần biết CHÍNH MÌNH có phải đội trưởng
// cấu hình không, để chỉ đội trưởng dẫn tuyến và dừng đánh địch trên đường,
// còn thành viên bám theo đội trưởng (nguyên tắc vận hành mục 11).
func (c *Coordinator) ConfiguredTeamLeader(role string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil {
		return "", false
	}
	team := c.configuredTeamFor(state)
	if team == nil || team.spec.LeaderName == "" {
		return "", false
	}
	return team.spec.LeaderName, true
}

// [FIX_TK_LEADER_ONLY_TEAM 2026-09-04] ConfiguredTeamMembers trả danh sách
// đồng đội PT của một vai, KHÔNG kể chính nó.
//
// Vì sao cần: cổng Hậu Doanh của Tống Kim đòi tổ đội (battle_trap.lua:69-73),
// và luật của vận hành là ĐỘI TRƯỞNG lập đội rồi MỜI thành viên — không phải
// mỗi bot tự lập một đội. Muốn mời thì phải biết mời AI, mà trước đây tầng
// botbehavior chỉ hỏi được mỗi tên đội trưởng.
//
// Trả về tên chứ không phải PlayerID: PlayerID chỉ học được qua gói đồng bộ
// theo vùng và thường bằng 0 lúc vừa vào chiến trường, còn tên thì có sẵn
// trong bảng tài khoản. gsteam.BuildInviteByName nhận đúng tên.
func (c *Coordinator) ConfiguredTeamMembers(role string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil {
		return nil, false
	}
	team := c.configuredTeamFor(state)
	if team == nil || len(team.spec.MemberNames) == 0 {
		return nil, false
	}
	members := make([]string, 0, len(team.spec.MemberNames))
	for _, name := range team.spec.MemberNames {
		if name == "" || strings.EqualFold(name, role) {
			continue
		}
		members = append(members, name)
	}
	return members, len(members) > 0
}

func (c *Coordinator) planConfiguredTeam(state *roleState, now time.Time) Plan {
	if c.config.RequireTeamSnapshot && !state.snapshot.TeamKnown {
		return Plan{}
	}
	team := c.configuredTeamFor(state)
	if team == nil {
		return Plan{}
	}
	c.ensureConfiguredTeamRelocation(team, state, now)
	if c.activeKinIntentFor(state.info.RoleName) != nil || c.activeTongIntentFor(state.info.RoleName) != nil {
		return Plan{}
	}
	if c.configuredTeamAwaitingTong(team) {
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
	// [FIX_TEAM_RELOCATE_LOOP 2026-09-03] ĐANG TRONG CHIẾN TRƯỜNG THÌ HUỶ HẲN
	// YÊU CẦU DỜI ĐỘI, lập đội ngay tại chỗ.
	//
	// Rời chiến trường giữa trận để "phân tán" là bỏ trận, mà cổng Hậu Doanh
	// của Tống Kim lại đòi tổ đội khác rỗng (battle_trap.lua:_BaseToOuter) nên
	// dời đội ở đó khoá chết cả PT. Xem Config.ActivityMapIDs.
	if team.relocateBeforeCreate && c.onActivityMap(state.snapshot.MapTemplateID) {
		team.relocateBeforeCreate = false
		team.relocateSince = time.Time{}
		team.relocateAttempts = 0
		team.relocateRetryAt = time.Time{}
		team.tongRecoveryDone = true
		c.log("ORG_CONFIG_TEAM_RELOCATE_CANCELLED", "team", team.spec.Number,
			"leader", team.spec.LeaderName, "map_id", state.snapshot.MapTemplateID,
			"reason", "inside_activity_battlefield")
	}
	if team.relocateBeforeCreate {
		if !strings.EqualFold(state.info.RoleName, team.spec.LeaderName) {
			return Plan{}
		}
		if state.snapshot.TeamID != 0 {
			packet := gsteam.BuildLeave()
			reason := "leave_before_relocate"
			if state.snapshot.TeamLeaderID != 0 &&
				state.snapshot.TeamLeaderID == state.snapshot.PlayerID {
				packet = gsteam.BuildDismiss()
				reason = "dismiss_before_relocate"
			}
			return Plan{Packets: [][]byte{packet}, Hold: true,
				State: "team_relocate_release", Reason: reason}
		}
		if !team.relocateRetryAt.IsZero() && now.Before(team.relocateRetryAt) {
			return Plan{Hold: true, State: "team_relocate_backoff",
				Reason: team.relocateRetryAt.Format(time.RFC3339)}
		}
		if !team.relocateRetryAt.IsZero() {
			team.relocateRetryAt = time.Time{}
			team.relocateSince = now
		}
		// [FIX_TK_TEAM_IN_BATTLE 2026-09-03] CẢ ĐỘI ĐANG CO CỤM TRÊN CÙNG MAP
		// THÌ LẬP ĐỘI NGAY TẠI ĐÓ, khỏi dời về map phân tán.
		//
		// Chiến trường Tống Kim (map 1638) là nơi cả PT bị server thả xuống cùng
		// lúc, mà cổng ra Hậu Doanh đòi tổ đội (battle_trap.lua:69). Nếu lúc đó
		// cờ relocate-before-create còn bật (hạm đội restart giữa chừng, hoặc
		// leader có bang và đứng ở Dương Châu), bản cũ ép đội trưởng TRAVEL về
		// map phân tán — tức rời trận giữa chừng — và cả PT kẹt vĩnh viễn trong
		// Hậu Doanh với 4.817 dòng TONG_KIM_REAR_CAMP_GATE_BLOCKED. Co cụm là
		// bằng chứng đủ để lập đội tại chỗ: mục đích của relocate chỉ là phân
		// tán, mà đã co cụm thì không có gì để phân tán nữa.
		//
		// [FIX_TEAM_RELOCATE_LOOP 2026-09-03] LỐI THOÁT NÀY KHÔNG ĐƯỢC NHẬN
		// CHÍNH MAP ĐÃ SINH RA YÊU CẦU DỜI.
		//
		// Co cụm TRÊN map phải rời đi không phải là bằng chứng "khỏi cần dời" —
		// nó chính là tình huống mà việc dời sinh ra để xử lý. Bản trước không
		// phân biệt, nên ở Dương Châu (map 26) nó gỡ cờ ngay tại chỗ, đội được
		// lập lại, rồi ensureConfiguredTeamRelocation đặt cờ lại ở nhịp sau —
		// vòng lập/rã đội vô hạn, 443 dòng ORG_CONFIG_TEAM_RELOCATED map_id=26
		// và 488 dòng TEAM_CREATED trong một phiên 45 phút.
		if state.snapshot.MapTemplateID != team.relocateMapID &&
			state.snapshot.MapTemplateID != team.relocateFromMapID &&
			c.configuredTeamCoLocated(team, state.snapshot.MapTemplateID) {
			team.relocateBeforeCreate = false
			team.relocateSince = time.Time{}
			team.relocateAttempts = 0
			team.tongRecoveryDone = true
			c.log("ORG_CONFIG_TEAM_RELOCATED", "team", team.spec.Number,
				"leader", team.spec.LeaderName, "map_id", state.snapshot.MapTemplateID,
				"note", "team_co_located_in_activity_map")
		}
		if state.snapshot.MapTemplateID == team.relocateMapID {
			team.relocateBeforeCreate = false
			team.relocateSince = time.Time{}
			team.relocateAttempts = 0
			team.tongRecoveryDone = true
			c.log("ORG_CONFIG_TEAM_RELOCATED", "team", team.spec.Number,
				"leader", team.spec.LeaderName, "map_id", team.relocateMapID)
		} else {
			if team.relocateSince.IsZero() {
				team.relocateSince = now
			}
			if now.Sub(team.relocateSince) > c.config.TravelTimeout {
				team.relocateAttempts++
				team.relocateMapID = c.dispersalMapForRole(team.spec.LeaderName, team.relocateAttempts)
				team.relocateSince = now
				if team.relocateAttempts%3 == 0 {
					team.relocateRetryAt = now.Add(c.config.SyncTimeout)
					c.log("ORG_CONFIG_TEAM_RELOCATE_BACKOFF", "team", team.spec.Number,
						"attempt", team.relocateAttempts+1, "map_id", team.relocateMapID,
						"retry_at", team.relocateRetryAt.Format(time.RFC3339))
					return Plan{Hold: true, State: "team_relocate_backoff",
						Reason: team.relocateRetryAt.Format(time.RFC3339)}
				}
				c.log("ORG_CONFIG_TEAM_RELOCATE_RETRY", "team", team.spec.Number,
					"attempt", team.relocateAttempts+1, "map_id", team.relocateMapID)
			}
			return Plan{Travel: true, TravelMapID: team.relocateMapID,
				State: "team_relocate", Reason: fmt.Sprintf("team:%d", team.spec.Number)}
		}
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

func (c *Coordinator) configuredTeamAwaitingTong(team *teamRuntime) bool {
	if team == nil {
		return false
	}
	leader := c.roleSnapshot(team.spec.LeaderName)
	if leader == nil || leader.snapshot.Kin.KinID == 0 || leader.snapshot.Kin.TongID != 0 {
		return false
	}
	info, ok := c.catalog.Role(team.spec.LeaderName)
	if !ok || info.TongName == "" {
		return false
	}
	kin, ok := c.catalog.Kin(info.KinName)
	if !ok || !strings.EqualFold(kin.LeaderName, team.spec.LeaderName) {
		return false
	}
	tong := c.tongs[strings.ToLower(info.TongName)]
	return tong != nil && tong.state != tongDone && tong.state != tongBlocked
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
// teams. Only the actual server captain may dismiss; ordinary members leave
// during pre-create teardown and wait for the captain after a ritual succeeds.
func (c *Coordinator) planRitualTeamRelease(state *roleState, now time.Time) (Plan, bool) {
	leaderName, party, ok := c.ritualPartyFor(state.info.RoleName)
	if !ok || state.snapshot.TeamID == 0 {
		return Plan{}, false
	}
	releaseRequired := false
	kinIntent := c.activeKinIntentFor(state.info.RoleName)
	if kin := kinIntent; kin != nil {
		releaseRequired = kin.state == kinBlocked || kin.state == kinReturnRelease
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
	if kinIntent != nil && kinIntent.state == kinReturnRelease && leader != nil &&
		state.snapshot.TeamLeaderID == leader.snapshot.PlayerID &&
		!rosterHasOutsider(state.snapshot.TeamMembers, party) {
		if !strings.EqualFold(state.info.RoleName, leaderName) {
			return Plan{Hold: true, State: "ritual_release_wait", Reason: "captain_dismiss_pending"}, true
		}
		return Plan{Packets: [][]byte{gsteam.BuildDismiss()}, Hold: true,
			State: "ritual_dismiss_team", Reason: "kin_transport_complete"}, true
	}
	if tongIntent != nil && releaseRequired && leader != nil &&
		state.snapshot.TeamLeaderID == leader.snapshot.PlayerID &&
		!rosterHasOutsider(state.snapshot.TeamMembers, party) {
		if !strings.EqualFold(state.info.RoleName, leaderName) {
			return Plan{Hold: true, State: "ritual_release_wait", Reason: "guild_captain_dismiss_pending"}, true
		}
		return Plan{Packets: [][]byte{gsteam.BuildDismiss()}, Hold: true,
			State: "ritual_dismiss_team", Reason: "tong_ritual_complete"}, true
	}
	packet := gsteam.BuildLeave()
	action := "ritual_leave_team"
	// The server accepts Dismiss only from the actual captain. Tong participants
	// can still be ordinary members of their persistent party during teardown.
	if state.snapshot.TeamLeaderID != 0 && state.snapshot.TeamLeaderID == state.snapshot.PlayerID {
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

// teardownWait là kết quả một nhịp chờ giải tán đội hình nghi thức.
type teardownWait int

const (
	// teardownReleased: mọi thành viên online đã rời PT, đi tiếp được.
	teardownReleased teardownWait = iota
	// teardownHold: còn người trong PT, vẫn trong hạn chờ.
	teardownHold
	// teardownAbandoned: quá hạn. Người gọi phải bỏ đội hình cũ và dựng lại.
	teardownAbandoned
)

// stepRitualTeardown chạy một nhịp chờ giải tán CÓ GIỚI HẠN.
//
// Trước đây cả tộc lẫn bang đều `return Plan{Hold: true, Reason:
// "wait_party_teardown"}` trần trụi, không đồng hồ nào chạy. Một lệnh giải tán
// rơi mất là FSM đứng vĩnh viễn, kéo theo mọi thành viên trong đội hình bị
// RoleTaskPending báo "kin_founding_ritual" và không bao giờ vào được vòng train.
//
// Nhịp này làm ba việc: phát lại lệnh giải tán theo giãn cách (lệnh có thể đã
// rơi khi cầu nối ops bão hoà), và khi quá hạn thì trả teardownAbandoned để
// người gọi bỏ đội hình cũ thay vì chờ tiếp.
func (c *Coordinator) stepRitualTeardown(party []string, kind, name string,
	since *time.Time, requeuedAt *time.Time, now time.Time) teardownWait {

	if len(party) == 0 || c.ritualPartyReleased(party) {
		*since = time.Time{}
		*requeuedAt = time.Time{}
		return teardownReleased
	}
	if since.IsZero() {
		*since = now
	}
	if timeout := c.config.PartyTeardownTimeout; timeout > 0 && now.Sub(*since) > timeout {
		c.log("ORG_RITUAL_TEAM_TEARDOWN_ABANDONED", "kind", kind, "name", name,
			"waited_seconds", int(now.Sub(*since).Seconds()),
			"members", strings.Join(party, ","))
		*since = time.Time{}
		*requeuedAt = time.Time{}
		return teardownAbandoned
	}
	if interval := c.config.TeardownRequeueInterval; interval > 0 &&
		(requeuedAt.IsZero() || now.Sub(*requeuedAt) >= interval) {
		*requeuedAt = now
		c.queueRitualTeamTeardown(party, kind, name)
	}
	return teardownHold
}

// finalizeReleasedRitualParties clears a completed release from any online
// participant's tick. This must not depend on the Kin/Tong leader remaining
// connected after a create confirmation or a blocked ritual.
func (c *Coordinator) finalizeReleasedRitualParties(now time.Time) {
	c.sweepAbsentKinLeaders(now)
	for _, kin := range c.kins {
		if len(kin.party) == 0 || !c.kinPartyReleaseFinalizable(kin) ||
			!c.ritualPartyReleased(kin.party) {
			continue
		}
		clearKinParty(kin)
		leader := c.roleSnapshot(kin.spec.LeaderName)
		if leader != nil && leader.snapshot.Kin.KinID != 0 {
			kin.relocationDone = true
			c.setKinState(kin, kinInviteMembers, now, "server_team_teardown_confirmed")
		}
		c.log("ORG_PARTY_RELEASED", "kind", "kin", "kin", kin.spec.Name,
			"reason", "server_team_teardown_confirmed")
	}
	for _, tong := range c.tongs {
		if len(tong.party) == 0 || !c.tongPartyReleaseFinalizable(tong) ||
			!c.ritualPartyReleased(tong.party) {
			continue
		}
		master := c.roleSnapshot(tong.party[0])
		if (master != nil && master.snapshot.Kin.TongID != 0) || tong.state == tongBlocked {
			reason := "tong_created"
			if tong.state == tongBlocked {
				reason = "tong_ritual_blocked"
			}
			c.markConfiguredTeamsForRelocation(tong.party, now, reason)
		}
		clearTongParty(tong)
		c.log("ORG_PARTY_RELEASED", "kind", "tong", "tong", tong.spec.Name,
			"reason", "server_team_teardown_confirmed")
	}
}

func (c *Coordinator) kinPartyReleaseFinalizable(kin *kinRuntime) bool {
	if kin == nil {
		return false
	}
	return kin.state == kinBlocked || kin.state == kinReturnRelease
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

// RequestLogoff đặt cờ "nhân vật này phải thoát game".
//
// Vì sao đặt ở Coordinator: nó là một thể dùng chung cho cả tiến trình, nên một
// bot ghi cờ và một bot khác đọc được — KHÔNG tốn gói tin nào. Bot này không thể
// điều khiển phiên của bot kia; nó chỉ để lại lời nhắn.
//
// Cờ là CHUNG CUỘC trong phiên: đã yêu cầu thoát thì không rút lại. Phiên sau
// đăng nhập lại sẽ có generation mới và cờ không còn hiệu lực.
func (c *Coordinator) RequestLogoff(role, reason string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil || state.logoffReason != "" {
		return
	}
	state.logoffReason = reason
	c.log("ORG_LOGOFF_REQUESTED", "role", role, "reason", reason)
}

// LogoffRequested trả về lý do thoát, nếu có.
func (c *Coordinator) LogoffRequested(role string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil || state.logoffReason == "" {
		return "", false
	}
	return state.logoffReason, true
}

// TeamLeaderRoleFor trả về TÊN VAI đội trưởng cấu hình của PT chứa vai này.
//
// Dùng cho luồng nhường tổ đội: người chơi chát mật cho một bot bất kỳ, nhưng
// chỉ đội trưởng mới gửi được gói đá / mời / trao quyền. Bot nhận tin tra ra
// đội trưởng của CHÍNH PT MÌNH rồi chuyển việc — nên đúng một PT hành động, chứ
// không phải mọi PT nghe thấy.
func (c *Coordinator) TeamLeaderRoleFor(role string) string {
	if c == nil {
		return ""
	}
	info, ok := c.catalog.Role(role)
	if !ok || info.TeamNumber == 0 {
		return ""
	}
	team, ok := c.catalog.Team(info.TeamNumber)
	if !ok {
		return ""
	}
	return team.LeaderName
}

// PartyHandoverRequest là lời xin nhường PT đang chờ đội trưởng xử lý.
type PartyHandoverRequest struct {
	PlayerName string
	PlayerID   uint32
}

// RequestPartyHandover giao việc nhường PT cho ĐÚNG MỘT đội trưởng.
//
// Ghi vào sổ dùng chung của tiến trình nên không tốn gói. Lời xin thứ hai tới
// khi lời xin cũ chưa xử lý xong thì BỊ BỎ, không xếp hàng: một PT chỉ nhường
// được một lần, và hàng đợi ở đây chỉ đẻ ra lời mời chồng nhau.
func (c *Coordinator) RequestPartyHandover(leaderRole, playerName string, playerID uint32) bool {
	if c == nil || playerID == 0 || strings.TrimSpace(playerName) == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(leaderRole))]
	if state == nil || !state.online || state.partyHandover != nil {
		return false
	}
	state.partyHandover = &PartyHandoverRequest{PlayerName: playerName, PlayerID: playerID}
	c.log("ORG_PARTY_HANDOVER_ASSIGNED", "leader", leaderRole, "player", playerName)
	return true
}

// TakePartyHandover lấy và XOÁ lời xin đang chờ của vai này.
func (c *Coordinator) TakePartyHandover(role string) (PartyHandoverRequest, bool) {
	if c == nil {
		return PartyHandoverRequest{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.roles[strings.ToLower(strings.TrimSpace(role))]
	if state == nil || state.partyHandover == nil {
		return PartyHandoverRequest{}, false
	}
	request := *state.partyHandover
	state.partyHandover = nil
	return request, true
}

// onActivityMap cho biết bản đồ này là một CHIẾN TRƯỜNG. Xem Config.ActivityMapIDs.
func (c *Coordinator) onActivityMap(mapID int32) bool {
	if c == nil || mapID <= 0 {
		return false
	}
	for _, activityMapID := range c.config.ActivityMapIDs {
		if activityMapID == mapID {
			return true
		}
	}
	return false
}

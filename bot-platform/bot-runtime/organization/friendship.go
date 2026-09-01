package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsscript"
)

const (
	friendResultFailed    int32 = 0
	friendResultSucceeded int32 = 1
	friendResultExists    int32 = 2
	friendResultOffline   int32 = 3

	// friendshipMaxAttempts là số lần thử tối đa cho MỘT cặp trong một phiên,
	// sau đó cặp đó được coi là ĐÃ NGÃ NGŨ chứ không phải còn việc phải làm.
	//
	// Vì sao phải có trần, và vì sao trần đúng bằng bậc thang giãn cách:
	// emKEADDRELATION_FAIL = 0 KHÔNG chỉ có nghĩa "thất bại tạm thời". Ở
	// GameCenter, Relation:AddRelation_GC -> CheckCanAddRelation ->
	// KRelation.CanCreateRelation, và bản dựng cho TMPFRIEND trả FALSE ngay khi
	// quan hệ ĐÃ TỒN TẠI theo bất kỳ chiều nào
	// (kbidunequalrelationfactory_t.h: FindRelation(A,B) || FindRelation(B,A));
	// krelationrulemanager.cpp còn cấm tạo TMPFRIEND khi hai người đã là
	// BINDFRIEND. Nghĩa là ở MỌI lần đăng nhập sau lần đầu, câu trả lời đúng của
	// server cho một cặp đã kết bạn chính là 0.
	//
	// Không có trần thì cặp đó nằm mãi trong friendshipTaskPending. Đo trên log
	// phiên đăng nhập lại 30/08/2026: 810 dòng ORG_FRIEND_ADD_REJECTED, tất cả
	// result=0, thử tới attempt=17, và 0 dòng ORG_FRIEND_ADD_CONFIRMED — trong
	// khi phiên chạy từ đầu cùng ngày có 60 gửi / 60 xác nhận.
	//
	// Nay chỉ còn nhánh OFFLINE dùng trần này (nhánh FAILED chốt ngay lần đầu),
	// và số 3 là luật người vận hành: "thử lại mỗi 5 phút, tối đa 3 lần trong
	// một phiên login".
	friendshipMaxAttempts = 3

	// friendshipRetryInterval là giãn cách giữa hai lần thử lại cho MỘT cặp.
	//
	// Cố định 5 phút thay cho bậc thang nhân đôi cũ (3s → 96s). Bậc thang sinh
	// ra để dò một lỗi TẠM, nhưng lý do duy nhất còn thử lại bây giờ là "người
	// kia đang offline" — trạng thái chỉ đổi khi họ đăng nhập, tức tính bằng
	// phút chứ không phải giây. Dò nhanh ở đây chỉ tạo gói thừa.
	//
	// Cùng con số với kinAdmissionInterval là có chủ ý: lời mời tộc và lệnh hảo
	// hữu đi cùng một nhịp, đúng như luật "phát lệnh mời vào tộc, kèm theo lệnh
	// hảo hữu nữa".
	friendshipRetryInterval = 5 * time.Minute
)

type friendRetry struct {
	attempts      int
	sequence      uint64
	nextAt        time.Time
	requestID     uint32
	generation    uint64
	ackDeadline   time.Time
	awaitingReply bool
	confirmed     bool
	// settled: server đã từ chối đủ số lần để kết luận cặp này KHÔNG lập được
	// trong phiên này. Khác confirmed ở chỗ nó không khẳng định quan hệ đã có;
	// nó chỉ nói "không còn việc gì để làm ở đây". Xem friendshipMaxAttempts.
	settled bool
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
	if c.roleForServerEventLocked(role, generation, "friend_confirm") == nil {
		return
	}
	roleKey, friendKey := friendshipKey(role), friendshipKey(friend)
	if c.friendRetries[roleKey] == nil {
		c.friendRetries[roleKey] = make(map[string]friendRetry)
	}
	retry := c.friendRetries[roleKey][friendKey]
	retry.attempts = 0
	retry.nextAt = time.Time{}
	retry.awaitingReply = false
	retry.ackDeadline = time.Time{}
	retry.confirmed = true
	c.friendRetries[roleKey][friendKey] = retry
	c.log("ORG_FRIEND_ADD_CONFIRMED", "role", role, "friend", friend)
}

// OnFriendshipResult consumes one exact GS/GC relation result. Delayed replies
// from an older retry or reconnect cannot complete the current flight.
func (c *Coordinator) OnFriendshipResult(role string, generation uint64, friend string,
	requestID uint32, result int32, now time.Time) {

	if c == nil || requestID == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForServerEventLocked(role, generation, "friend_result") == nil {
		return
	}
	roleKey, friendKey := friendshipKey(role), friendshipKey(friend)
	retries := c.friendRetries[roleKey]
	if retries == nil {
		return
	}
	retry, exists := retries[friendKey]
	if !exists || retry.generation != generation || retry.requestID != requestID {
		c.log("ORG_FRIEND_ADD_RESULT_STALE", "role", role, "friend", friend,
			"request_id", requestID, "result", result)
		return
	}
	retry.awaitingReply = false
	retry.ackDeadline = time.Time{}
	switch result {
	case friendResultSucceeded, friendResultExists:
		retry.attempts = 0
		retry.nextAt = time.Time{}
		retry.confirmed = true
		retries[friendKey] = retry
		c.log("ORG_FRIEND_ADD_CONFIRMED", "role", role, "friend", friend,
			"request_id", requestID, "result", result)
	case friendResultFailed:
		// result=0 LÀ CÂU TRẢ LỜI ĐÚNG VÀ VĨNH VIỄN, KHÔNG PHẢI LỖI TẠM.
		//
		// Với emKPLAYERRELATION_TYPE_TMPFRIEND, server trả emKEADDRELATION_FAIL
		// ngay khi quan hệ ĐÃ TỒN TẠI — theo cả hai chiều:
		//
		//	relation_gc.lua:52 -> CheckCanAddRelation -> KRelation.CanCreateRelation
		//	kbidunequalrelationfactory_t.h: FALSE khi FindRelation(A,B) HOẶC (B,A)
		//	krelationrulemanager.cpp:41: cấm TMPFRIEND khi đã là BINDFRIEND
		//
		// GS-side KPlayer.CheckRelation KHÔNG bắt được (nó chỉ soi đúng loại
		// TMPFRIEND), nên bot không nhận emKEHAVE_RELATION = 2 mà nhận thẳng 0.
		//
		// Nghĩa là: thử lại KHÔNG BAO GIỜ đổi được kết quả. Bậc thang 6 lần chỉ
		// nhân sáu một câu hỏi đã có đáp án. Đo phiên đăng nhập lại 30/08/2026:
		// 811 gửi / 810 rejected / 0 xác nhận, và chuỗi
		// organization_profile_pending:team_friendship chiếm 17,7% TOÀN BỘ log.
		//
		// Chốt ngay từ lần đầu. Lời mời vẫn được gửi đúng một lần như cũ — logic
		// không mất gì; cái bỏ đi chỉ là việc hỏi lại.
		//
		// friendResultOffline thì NGƯỢC LẠI, vẫn thử lại: người kia offline là
		// trạng thái tạm thật, và nó tự đổi khi họ đăng nhập.
		retry.settled = true
		retry.nextAt = time.Time{}
		retries[friendKey] = retry
		c.log("ORG_FRIEND_ADD_SETTLED", "role", role, "friend", friend,
			"request_id", requestID, "result", result, "attempt", retry.attempts,
			"reason", "server_rejects_relation_already_present")
	case friendResultOffline:
		retry.nextAt = now.Add(c.friendshipRetryDelay(retry.attempts))
		if retry.attempts >= friendshipMaxAttempts {
			retry.settled = true
			retry.nextAt = time.Time{}
			retries[friendKey] = retry
			c.log("ORG_FRIEND_ADD_SETTLED", "role", role, "friend", friend,
				"request_id", requestID, "result", result, "attempt", retry.attempts,
				"reason", "offline_retry_ladder_exhausted")
			return
		}
		retries[friendKey] = retry
		c.log("ORG_FRIEND_ADD_REJECTED", "role", role, "friend", friend,
			"request_id", requestID, "result", result, "attempt", retry.attempts,
			"retry_at", retry.nextAt.Format(time.RFC3339))
	default:
		retry.nextAt = now.Add(c.friendshipRetryDelay(retry.attempts))
		retries[friendKey] = retry
		c.log("ORG_FRIEND_ADD_RESULT_UNKNOWN", "role", role, "friend", friend,
			"request_id", requestID, "result", result)
	}
}

// ForgetFriendship invalidates a relation removed by the authoritative friend
// snapshot so both configured directions may establish it again.
func (c *Coordinator) ForgetFriendship(role string, generation uint64, friend string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roleForServerEventLocked(role, generation, "friend_forget") == nil {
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
		if friendshipStarPair(kin.spec.LeaderName, kin.spec.MemberNames, roleKey, friendKey) {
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
	if kin := c.kins[strings.ToLower(strings.TrimSpace(state.info.KinName))]; kin != nil {
		leader := c.roleSnapshot(kin.spec.LeaderName)
		kinID := state.snapshot.Kin.KinID
		if leader != nil && leader.snapshot.Kin.KinID != 0 && kinID == leader.snapshot.Kin.KinID {
			scopes = append(scopes, friendshipScope{
				kind: "kin", name: kin.spec.Name,
				targets: friendshipStarTargets(kin.spec.LeaderName, kin.spec.MemberNames, role),
				done:    kin.friendDone,
			})
		}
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
		if retry.confirmed || retry.settled {
			continue
		}
		allComplete = false
		target := c.roleSnapshot(name)
		if !c.friendshipReady(target, now) || retry.awaitingReply && now.Before(retry.ackDeadline) ||
			(!retry.nextAt.IsZero() && now.Before(retry.nextAt)) {
			continue
		}
		// The sequence is only committed after the socket accepts this plan.
		// Rebuilding a throttled/discarded plan therefore keeps the same request id.
		sequence := c.peekFriendshipSequence(roleKey, targetKey)
		requestID := friendshipRequestID(state.snapshot.Generation, sequence,
			state.info.RoleName, name)
		packet, err := gsscript.BuildRelationAddFriendRequest(name, requestID)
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
				Attempt: attempt, Sequence: sequence, NextAt: nextAt, RequestID: requestID,
				Generation: state.snapshot.Generation,
			}}, true
	}
	if allComplete {
		done[roleKey] = true
	}
	return Plan{}, false
}

func friendshipRequestID(generation, sequence uint64, role, target string) uint32 {
	value := uint32(generation) ^ uint32(generation>>32) ^
		uint32(sequence) ^ uint32(sequence>>32)*0x9e3779b9
	for _, text := range []string{friendshipKey(role), friendshipKey(target)} {
		for _, char := range []byte(text) {
			value ^= uint32(char)
			value *= 16777619
		}
	}
	if value == 0 {
		return 1
	}
	return value
}

func (c *Coordinator) commitFriendshipSequence(roleKey, targetKey string, sequence uint64) bool {
	if c.friendSequences[roleKey] == nil {
		c.friendSequences[roleKey] = make(map[string]uint64)
	}
	expected := c.friendSequences[roleKey][targetKey] + 1
	if expected == 0 {
		expected = 1
	}
	if sequence != expected {
		return false
	}
	c.friendSequences[roleKey][targetKey] = sequence
	return true
}

func (c *Coordinator) peekFriendshipSequence(roleKey, targetKey string) uint64 {
	sequence := uint64(1)
	if targets := c.friendSequences[roleKey]; targets != nil {
		sequence = targets[targetKey] + 1
	}
	if sequence == 0 {
		return 1
	}
	return sequence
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

func (c *Coordinator) friendshipRetryDelay(int) time.Duration {
	return friendshipRetryInterval
}

// resetFriendshipGeneration drops only flights owned by the disconnected
// endpoint. A confirmed server relation survives session generations; an
// authoritative friend snapshot calls ForgetFriendship if it was removed.
func (c *Coordinator) resetFriendshipGeneration(roleKey string) {
	roleKey = friendshipKey(roleKey)
	delete(c.lastFriendAction, roleKey)
	if retries := c.friendRetries[roleKey]; retries != nil {
		for target, retry := range retries {
			// Cặp đã ngã ngũ được giữ lại y như cặp đã xác nhận: lý do khiến
			// server từ chối nằm ở phía server và không đổi theo lần kết nối,
			// nên xoá nó ở đây chỉ dựng lại đúng cơn bão gói tin vừa dập.
			if !retry.confirmed && !retry.settled {
				delete(retries, target)
			}
		}
		if len(retries) == 0 {
			delete(c.friendRetries, roleKey)
		}
	}
	// Sequence counters deliberately survive reconnects. Generation is also
	// folded into the request id, while the monotonic sequence keeps old
	// callbacks from matching later flights after retries resume.
	for sender, retries := range c.friendRetries {
		if retry, exists := retries[roleKey]; exists && !retry.confirmed && !retry.settled {
			delete(retries, roleKey)
		}
		if len(retries) == 0 {
			delete(c.friendRetries, sender)
		}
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

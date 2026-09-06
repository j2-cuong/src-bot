package organization

import (
	"fmt"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/gskin"
	"kiemthe/bot-platform/bot-runtime/gsscript"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

// maxKinRelocationAttempts là số lần thử đưa tộc trưởng rời Dương Châu trước
// khi bỏ hẳn chuyến đi. Mỗi lượt kéo dài TravelTimeout (180 giây) và cứ 3 lượt
// lại thêm một quãng nghỉ SyncTimeout, nên 6 lượt là hơn 20 phút — quá đủ cho
// một chuyến đi lẽ ra chỉ mất vài chục giây.
const maxKinRelocationAttempts = 6

// kinState là bước hiện tại của việc lập một tộc.
type kinState int

const (
	kinWaitSelf   kinState = iota // chờ biết trạng thái của chính tộc trưởng
	kinWaitParty                  // chờ đủ người đủ điều kiện online
	kinBuildParty                 // đã đóng băng đội hình, đang dựng PT
	kinTravel                     // đưa cả nhóm về Dương Châu
	kinEnsureCash                 // xin cấp bạc
	kinCreate                     // đã gửi CreateKin, chờ server
	kinWaitSync                   // chờ KINSTATE xác nhận
	kinCreateReconcile
	kinReturnBuildParty
	kinReturnTravel
	kinReturnRelease
	kinInviteMembers
	kinPromote
	kinAssistant
	kinDone
	kinBlocked
)

func (state kinState) String() string {
	switch state {
	case kinWaitSelf:
		return "wait_self"
	case kinWaitParty:
		return "wait_party"
	case kinBuildParty:
		return "build_party"
	case kinTravel:
		return "travel"
	case kinEnsureCash:
		return "ensure_cash"
	case kinCreate:
		return "create"
	case kinWaitSync:
		return "wait_sync"
	case kinCreateReconcile:
		return "create_reconcile"
	case kinReturnBuildParty:
		return "return_build_party"
	case kinReturnTravel:
		return "return_travel"
	case kinReturnRelease:
		return "return_release"
	case kinInviteMembers:
		return "invite_members"
	case kinPromote:
		return "promote"
	case kinAssistant:
		return "assistant"
	case kinDone:
		return "done"
	case kinBlocked:
		return "blocked"
	}
	return "unknown"
}

// kinRuntime là trạng thái chạy của một tộc.
type kinRuntime struct {
	spec  *KinSpec
	state kinState
	since time.Time

	// party là đội hình đã đóng băng: tên tộc trưởng đứng đầu.
	party            []string
	partyGenerations map[string]uint64
	// invited remembers the last invite sent to each live character session.
	// A new generation has no pending server invite and must be retried at once.
	invited map[string]kinInviteAttempt
	// asked nhớ lần gần nhất đã gửi lệnh chuyển chính thức cho một memberID.
	asked map[gsscript.KinMemberID]time.Time

	// teardownSince / teardownRequeuedAt giới hạn thời gian chờ giải tán đội hình
	// nghi thức cũ. Xem stepRitualTeardown.
	teardownSince      time.Time
	teardownRequeuedAt time.Time

	lastRefresh   time.Time
	lastAssistant time.Time
	lastPromote   time.Time
	// assistantAsked throttles retries while the success callback is in flight.
	// The one-hour business cooldown starts only from Kin:SetAssistant_C2.
	assistantAsked         time.Time
	assistantMemberID      gsscript.KinMemberID
	lastCreate             time.Time
	createAttempt          int32
	createGeneration       uint64
	createBaselineRevision uint64
	createRefreshRevision  uint64
	createConfirmed        bool
	relocationDone         bool
	// postTongDispersal đánh dấu chuyến ĐI VỀ sau nghi thức lập bang, để nó
	// không ăn một suất của trần MaxConcurrentKinRituals.
	//
	// Trần đó là hạn ngạch VÀO nghi thức ở Dương Châu. Bang chủ đang làm nghi
	// thức lập bang vốn không tính vào trần này (relocationDone = true,
	// party rỗng), nên chuyến đi về của chính nó cũng không được tính — nếu
	// không thì sáu bang chủ rời Dương Châu sẽ khoá sáu trên tám suất, đúng
	// vào lúc 19 tộc còn lại đang xếp hàng chờ tới lượt lập tộc.
	postTongDispersal  bool
	returnMapID        int32
	relocationAttempts int
	relocationRetryAt  time.Time
	kinFullLogged      bool
	blockedReason      string
	// lastReason là lý do của nhịp GẦN NHẤT, kể cả khi tộc không bị "blocked".
	// Danh sách Tộc/Bang trong Thẻ Admin trước đây chỉ in được tên trạng thái
	// ("wait_party, chưa lập"), không cho biết đang chờ CÁI GÌ — mà chờ người,
	// chờ slot nghi thức hay chờ giải tán PT cũ là ba nguyên nhân khác hẳn nhau.
	lastReason string
	// leaderSeenAt là lần gần nhất coordinator có ảnh chụp của tộc trưởng.
	// Tộc đứng ở wait_self mãi hầu như luôn là do tộc trưởng không hề online
	// trong lô bot đang chạy, chứ không phải FSM hỏng.
	leaderSeenAt time.Time
	// leaderAbsentBlocked đánh dấu tộc đã bị chặn vì trưởng tộc không có trong lô.
	// Giữ cờ riêng để phân biệt với các lý do blocked khác khi gỡ chặn.
	leaderAbsentBlocked bool

	// inviteWaitReason and inviteSkipReasons are diagnostic state only. They
	// suppress identical logs while keeping the Admin status specific enough to
	// explain why an online configured member was not invited.
	inviteWaitReason     string
	inviteWaitGeneration uint64
	inviteSkipReasons    map[string]kinInviteSkip
	// rosterWaitSince là lúc tộc bắt đầu chờ BASEINFO mà chưa có. Dùng để mở
	// đường mời KHÔNG CẦN roster sau một hạn chờ — xem stepKinPostCreate.
	rosterWaitSince   time.Time
	rosterStallLogged bool
	// manualInvites là hàng đợi lời mời THỦ CÔNG do admin đặt (Thẻ Admin).
	// Chúng đi trước vòng mời tự động và không đụng tới bộ nhớ invited/asked.
	manualInvites []manualKinInvite

	// friendDone[role] is true after the server confirmed every configured
	// leader/member friendship edge owned by that role.
	friendDone map[string]bool
}

// manualKinInvite là một lời mời do admin đặt tay cho một nhân vật BẤT KỲ,
// kể cả nhân vật không có trong catalog bot.
type manualKinInvite struct {
	PlayerID  gsscript.PlayerID
	Name      string
	QueuedAt  time.Time
	Attempts  int
	LastSent  time.Time
	RequestBy string
}

type kinInviteSkip struct {
	generation uint64
	reason     string
	loggedAt   time.Time
}

// kinInviteSkipRelogInterval buộc một lý do bỏ qua DAI DẲNG phải nói lại.
//
// Bản cũ chỉ ghi log khi cặp (generation, reason) đổi. Generation là số lần vào
// game, nên một nhân vật online liên tục giữ nguyên generation cả phiên: lý do
// bỏ qua được ghi ĐÚNG MỘT LẦN rồi im lặng mãi mãi. Trên soak 25/08, hai nhân
// vật không bao giờ vào được tộc chỉ để lại đúng một dòng ORG_KIN_INVITE_SKIP
// mỗi người — nhìn vào log thì tưởng là sự cố thoáng qua, trong khi nó khoá
// chết cả một tộc và một bang suốt phiên.
const kinInviteSkipRelogInterval = 2 * time.Minute

type kinInviteAttempt struct {
	sentAt     time.Time
	generation uint64
	attempts   uint8
}

// LỜI XIN VÀO TỘC DO THÀNH VIÊN PHÁT — cơ chế chốt ngày 02/09/2026.
//
// Luật của người vận hành:
//
//	Thành viên nào online thì TỰ PHÁT lệnh tới tộc trưởng để được mời vào tộc,
//	kèm luôn lệnh hảo hữu. Thử lại mỗi 5 phút, tối đa 3 lần trong một lượt
//	đăng nhập. Ai đã trong tộc và đã kết bạn rồi thì state nằm im, không khởi
//	động lại nữa.
//
// Vì sao đảo chiều: bản trước để TỘC TRƯỞNG quét lại mọi thành viên online chưa
// vào tộc, cứ mỗi SyncTimeout, VÔ HẠN — kể cả người sẽ không bao giờ vào (ngoài
// lô account đang chạy, hoặc đã từ chối). Đó là động cơ thật của 6.932 lệnh thừa
// mỗi nửa giờ, và nó tỉ lệ với THỜI GIAN CHẠY.
//
// Đảo lại thì tải tỉ lệ với SỐ LƯỢT ĐĂNG NHẬP, và có trần cứng: mỗi vai góp
// nhiều nhất 3 lời mời cho mỗi lượt vào game của nó, không bao giờ hơn.
//
// Tín hiệu member -> leader không tốn gói: Coordinator là một thể dùng chung cho
// cả tiến trình, nên "phát lệnh" ở đây là ghi một trường trong sổ chung. Gói duy
// nhất đi ra vẫn là lời mời thật của tộc trưởng.
const (
	kinAdmissionInterval      = 5 * time.Minute
	kinAdmissionMaxPerSession = 3

	// kinAdmissionStagger rải lượt ĐẦU TIÊN của mỗi vai trong một cửa sổ, để
	// hàng trăm bot cùng đăng nhập không bắn cùng một giây.
	//
	// Người vận hành nói thẳng: "lựa chọn các luồng này tách nhau ra, đừng có
	// sát nhau quá". Đây là chỗ thực thi câu đó. Rải TẤT ĐỊNH theo tên vai —
	// cùng một vai luôn ra cùng một độ trễ — nên hành vi lặp lại được giữa các
	// lượt chạy và log đọc được.
	kinAdmissionStagger = 90 * time.Second
)

type kinAdmissionRequest struct {
	generation uint64
	attempts   uint8
	nextAt     time.Time
}

// kinAdmissionStaggerFor rải tất định theo tên vai.
//
// Dùng bội số NGUYÊN TỐ (37) chứ không phải bội của 6: STT của 24 tộc trưởng đều
// đồng dư 1 mod 6, nên mọi modulo là bội của 6 sẽ dồn họ vào chung một chỗ —
// đúng cái bẫy đã gặp ở vành đứng NPC.
func kinAdmissionStaggerFor(role string) time.Duration {
	sum := uint32(0)
	for _, char := range strings.ToLower(strings.TrimSpace(role)) {
		sum = sum*37 + uint32(char)
	}
	slots := uint32(kinAdmissionStagger / time.Second)
	if slots == 0 {
		return 0
	}
	return time.Duration(sum%slots) * time.Second
}

// kinAdmissionDue cho biết thành viên này có đang xin vào tộc hay không.
//
// CỔNG DUY NHẤT, dùng chung giữa bên sinh kế hoạch (stepKin*) và bên báo có việc
// (kinPostCreateTaskPending). Hai bên viết lại điều kiện riêng là lỗi tái đi tái
// lại ở phase 8, 9 và 12.
func (c *Coordinator) kinAdmissionDue(state *roleState, now time.Time) bool {
	if state == nil {
		return false
	}
	generation := state.snapshot.Generation
	if state.admission.generation != generation {
		// Lượt đăng nhập MỚI: đây chính là "thành viên online". Nạp lại ngân
		// sách và rải lượt đầu.
		state.admission = kinAdmissionRequest{
			generation: generation,
			nextAt:     now.Add(kinAdmissionStaggerFor(state.info.RoleName)),
		}
	}
	if state.admission.attempts >= kinAdmissionMaxPerSession {
		// NGỦ. Chỉ lượt đăng nhập sau mới đánh thức lại.
		return false
	}
	return !now.Before(state.admission.nextAt)
}

// noteKinAdmissionSent ghi nhận tộc trưởng vừa gửi lời mời cho thành viên này.
func (c *Coordinator) noteKinAdmissionSent(role string, now time.Time) {
	state := c.roleSnapshot(role)
	if state == nil {
		return
	}
	if state.admission.generation != state.snapshot.Generation {
		state.admission = kinAdmissionRequest{generation: state.snapshot.Generation}
	}
	state.admission.attempts++
	state.admission.nextAt = now.Add(kinAdmissionInterval)
}

// kinForLeader trả về tộc mà nhân vật này làm tộc trưởng. Người gọi giữ khoá.
func (c *Coordinator) kinForLeader(role string) *kinRuntime {
	info, ok := c.catalog.Role(role)
	if !ok {
		return nil
	}
	kin := c.kins[strings.ToLower(info.KinName)]
	if kin == nil || !strings.EqualFold(kin.spec.LeaderName, role) {
		return nil
	}
	return kin
}

// resetCompletedKinForRole makes a completed FSM re-read authoritative state
// after the leader reconnects or KINSTATE reports that the configured Kin is gone.
func (c *Coordinator) resetCompletedKinForRole(role, reason string) {
	kin := c.kinForLeader(role)
	if kin == nil || kin.state != kinDone {
		return
	}
	clearKinParty(kin)
	clear(kin.invited)
	clear(kin.asked)
	kin.lastRefresh = time.Time{}
	kin.lastAssistant = time.Time{}
	kin.lastPromote = time.Time{}
	kin.assistantAsked = time.Time{}
	kin.assistantMemberID = 0
	kin.lastCreate = time.Time{}
	kin.createGeneration = 0
	kin.createBaselineRevision = 0
	kin.createRefreshRevision = 0
	kin.createConfirmed = false
	kin.relocationDone = false
	kin.postTongDispersal = false
	kin.returnMapID = 0
	kin.relocationAttempts = 0
	kin.relocationRetryAt = time.Time{}
	kin.kinFullLogged = false
	kin.blockedReason = ""
	kin.inviteWaitReason = ""
	kin.inviteWaitGeneration = 0
	kin.rosterWaitSince = time.Time{}
	kin.rosterStallLogged = false
	clear(kin.inviteSkipReasons)
	c.setKinState(kin, kinWaitSelf, time.Time{}, reason)
}

// activeKinIntentFor trả về tộc đang giữ nhân vật này trong PT nghi thức.
func (c *Coordinator) activeKinIntentFor(role string) *kinRuntime {
	for _, kin := range c.kins {
		if len(kin.party) == 0 || kin.state == kinDone {
			continue
		}
		if containsFold(kin.party, role) {
			state := c.roleSnapshot(role)
			if state == nil || kin.partyGenerations == nil ||
				kin.partyGenerations[friendshipKey(role)] != state.snapshot.Generation {
				continue
			}
			return kin
		}
	}
	return nil
}

func (c *Coordinator) freezePartyGenerations(party []string) map[string]uint64 {
	generations := make(map[string]uint64, len(party))
	for _, role := range party {
		if state := c.roleSnapshot(role); state != nil && state.online {
			generations[friendshipKey(role)] = state.snapshot.Generation
		}
	}
	return generations
}

func (c *Coordinator) ritualPartyGenerationValid(party []string, generations map[string]uint64) bool {
	if len(party) == 0 || len(generations) != len(party) {
		return false
	}
	for _, role := range party {
		state := c.roleSnapshot(role)
		if state == nil || !state.online || state.snapshot.Generation == 0 ||
			generations[friendshipKey(role)] != state.snapshot.Generation {
			return false
		}
	}
	return true
}

// resetKinPartyGeneration fences a frozen founding party from newer login
// sessions. Before CreateKin is sent the old intent is safe to tear down and
// rebuild; after that point only authoritative create reconciliation may move
// the FSM because the server mutation can no longer be revoked locally.
func (c *Coordinator) resetKinPartyGeneration(kin *kinRuntime, now time.Time) Plan {
	if kin == nil || len(kin.party) == 0 ||
		c.ritualPartyGenerationValid(kin.party, kin.partyGenerations) {
		return Plan{}
	}
	if kin.state >= kinWaitSync && kin.state <= kinCreateReconcile {
		return Plan{Hold: true, State: kin.state.String(), Reason: "wait_create_after_party_generation_change"}
	}
	c.log("ORG_RITUAL_GENERATION_CHANGED", "kind", "kin", "kin", kin.spec.Name,
		"members", strings.Join(kin.party, ","), "state", kin.state.String())
	c.queueRitualTeamTeardown(kin.party, "kin", kin.spec.Name)
	c.setKinState(kin, kinWaitParty, now, "party_generation_changed")
	return Plan{Hold: true, State: kin.state.String(), Reason: "wait_party_teardown"}
}

func (c *Coordinator) freezeKinParty(kin *kinRuntime, party []string) {
	if kin == nil {
		return
	}
	kin.party = append(kin.party[:0], party...)
	kin.partyGenerations = c.freezePartyGenerations(kin.party)
}

func clearKinParty(kin *kinRuntime) {
	if kin == nil {
		return
	}
	kin.party = nil
	kin.partyGenerations = nil
}

// dropIntentsFor huỷ mọi đội hình đã đóng băng có chứa nhân vật vừa rớt mạng.
//
// [FIX_ORG_ZERO_SINCE 2026-09-06] `now` là THAM SỐ, không còn là time.Time{}.
// setKinState/setTongState ghi thẳng `now` vào kin.since/tong.since, mà mọi
// hạn giờ của nghi thức đều tính bằng `now.Sub(since)` (PartyAssembleTimeout,
// TravelTimeout, CashTimeout). Đưa mốc zero vào đó thì hiệu số là hơn hai nghìn
// năm: nhịp đầu tiên sau khi quay lại wait_party đã coi như quá hạn và tự phá
// đội hình vừa dựng, nên tộc quay vòng wait_party -> travel -> wait_party mà
// không lần nào đi hết chuyến. Đo 06/09/2026: 7/24 tộc kẹt ở FSM `travel` với
// lý do nhịp cuối `solo_party_ready` và 0 dòng travel_timeout trong toàn bộ log.
func (c *Coordinator) dropIntentsFor(roleKey string, now time.Time) {
	for _, kin := range c.kins {
		if kin.state < kinBuildParty || kin.state == kinDone || len(kin.party) == 0 {
			continue
		}
		if !containsFold(kin.party, roleKey) {
			continue
		}
		// Đã gửi CreateKin rồi thì KHÔNG huỷ: server có thể đang xử lý, và bỏ dở
		// ở đây sẽ khiến lượt sau tưởng chưa tạo rồi gửi lần hai.
		if kin.state >= kinCreate {
			continue
		}
		c.log("ORG_PARTY_RELEASED", "kind", "kin", "kin", kin.spec.Name, "reason", "member_offline")
		c.queueRitualTeamTeardown(kin.party, "kin", kin.spec.Name)
		c.setKinState(kin, kinWaitParty, now, "member_offline")
	}
	for _, tong := range c.tongs {
		if tong.state < tongBuildParty || tong.state == tongDone || len(tong.party) == 0 {
			continue
		}
		if !containsFold(tong.party, roleKey) {
			continue
		}
		if tong.state >= tongCreate {
			continue
		}
		c.log("ORG_PARTY_RELEASED", "kind", "tong", "tong", tong.spec.Name, "reason", "member_offline")
		c.queueRitualTeamTeardown(tong.party, "tong", tong.spec.Name)
		c.setTongState(tong, tongWaitKins, now, "member_offline")
	}
}

func (c *Coordinator) setKinState(kin *kinRuntime, next kinState, now time.Time, reason string) {
	if kin.state == next {
		return
	}
	c.log("ORG_STATE_CHANGE", "scope", "kin", "kin", kin.spec.Name,
		"from", kin.state.String(), "to", next.String(), "reason", reason)
	kin.state = next
	kin.since = now
	if next == kinWaitParty {
		// Mỗi lần quay lại chờ đội hình là một lần chờ giải tán MỚI. Không mang
		// theo đồng hồ của lần trước, nếu không lần này sẽ bị bỏ ngay lập tức.
		kin.teardownSince = time.Time{}
		kin.teardownRequeuedAt = time.Time{}
	}
}

func (c *Coordinator) blockKin(kin *kinRuntime, now time.Time, reason string) Plan {
	if kin.blockedReason != reason {
		kin.blockedReason = reason
		c.log("ORG_BLOCKED", "scope", "kin", "kin", kin.spec.Name, "reason", reason)
	}
	c.setKinState(kin, kinBlocked, now, reason)
	return Plan{State: kinBlocked.String(), Reason: reason}
}

// sweepAbsentKinLeaders kết luận một tộc không thể lập được vì trưởng tộc không
// nằm trong lô bot đang chạy, rồi đưa nó về trạng thái cuối có lý do rõ ràng.
//
// Phải chạy ở vòng quét TOÀN CỤC chứ không trong stepKin: stepKin chỉ được gọi
// khi chính trưởng tộc online, đúng cái điều kiện đang thiếu. Không có vòng quét
// này thì tộc nằm im ở wait_self tới hết phiên mà không một dòng log nào nói vì
// sao — đúng như 12 tộc của phiên 13/08/2026.
//
// Đây là CHẨN ĐOÁN, không phải phục hồi: bot cố ý không tự đôn người khác lên
// làm trưởng tộc, vì server ghi nhận người gửi CreateKin làm tộc trưởng thật, và
// chức vụ trong bang lại buộc theo trưởng tộc cấu hình. Lập tộc sai người sẽ hỏng
// tiếp khâu lập bang. Việc cần làm là sửa lô account cho phủ hết trưởng tộc.
func (c *Coordinator) sweepAbsentKinLeaders(now time.Time) {
	timeout := c.config.LeaderAbsentTimeout
	if timeout <= 0 || c.startedAt.IsZero() || now.Sub(c.startedAt) <= timeout {
		return
	}
	for _, kin := range c.kins {
		if kin.state != kinWaitSelf || !kin.leaderSeenAt.IsZero() || kin.leaderAbsentBlocked {
			continue
		}
		if state := c.roleSnapshot(kin.spec.LeaderName); state != nil && state.online {
			continue
		}
		kin.leaderAbsentBlocked = true
		c.log("ORG_KIN_LEADER_NOT_IN_FLEET", "kin", kin.spec.Name,
			"leader", kin.spec.LeaderName, "tong", kin.spec.TongName,
			"waited_seconds", int(now.Sub(c.startedAt).Seconds()),
			"hint", "trưởng tộc chưa từng online trong lô đang chạy; mở rộng lô account "+
				"để phủ hết trưởng tộc, hoặc bỏ tộc này khỏi catalog")
		c.blockKin(kin, now, "leader_not_in_fleet:"+kin.spec.LeaderName)
	}
}

// stepKin chạy một nhịp của FSM tộc. leader là trạng thái của tộc trưởng.
func (c *Coordinator) stepKin(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	// Ghi lại lý do của nhịp này để danh sách Tộc/Bang giải thích được vì sao
	// một tộc đứng yên, thay vì chỉ in tên trạng thái.
	defer func() { kin.leaderSeenAt = now }()
	plan := c.stepKinLocked(kin, leader, now)
	kin.lastReason = plan.Reason
	return plan
}

func (c *Coordinator) stepKinLocked(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	// Được gọi tới đây tức là trưởng tộc đang online — chính bằng chứng phủ nhận
	// kết luận của sweepAbsentKinLeaders. Gỡ chặn và chạy lại từ đầu.
	if kin.leaderAbsentBlocked {
		kin.leaderAbsentBlocked = false
		kin.blockedReason = ""
		c.log("ORG_KIN_LEADER_RETURNED", "kin", kin.spec.Name, "leader", kin.spec.LeaderName)
		c.setKinState(kin, kinWaitSelf, now, "leader_returned_to_fleet")
	}
	snapshot := leader.snapshot
	if snapshot.Kin.KinID == 0 && c.confirmKinFromFreshRoster(kin, leader) {
		snapshot = leader.snapshot
	}

	// Đã có tộc: nhảy thẳng sang phần hậu kỳ. Đây cũng là đường phục hồi sau khi
	// bot khởi động lại giữa chừng — postcondition được đọc trước mọi hành động.
	if snapshot.Kin.KinID != 0 {
		if !kin.relocationDone {
			if len(kin.party) == 0 && kin.createGeneration == 0 {
				if !snapshot.HasPosition {
					return Plan{Hold: true, State: kin.state.String(), Reason: "wait_recovery_position"}
				}
				// VỊ TRÍ được hỏi TRƯỚC tư cách bang, không phải sau.
				//
				// Bản trước chốt relocationDone ngay khi TongID khác 0. Chốt đó
				// đúng cho đường phục hồi (đăng nhập lại và đã ở sẵn trong bang),
				// nhưng nó cũng bắn ngay sau nghi thức LẬP BANG — mà nghi thức đó
				// vừa kéo bang chủ tới Dương Châu xong. Kết quả: bang chủ không bao
				// giờ được đưa về, và Dương Châu là nơi nó đứng tới hết phiên.
				//
				// Đo trên phase14: 23 nhân vật kết thúc phiên ở map 26 "Dương Châu
				// Phủ", trong đó có đủ cả 5 bang chủ đã lập được bang.
				if snapshot.MapTemplateID != c.config.YangzhouMapID {
					reason := "preexisting_kin_outside_yangzhou"
					if snapshot.Kin.TongID != 0 {
						reason = "preexisting_tong_member"
					}
					kin.relocationDone = true
					kin.postTongDispersal = false
					c.setKinState(kin, kinInviteMembers, now, reason)
					return c.stepKinPostCreate(kin, leader, now)
				}
				c.freezeKinParty(kin, c.recoverKinTransportParty(kin, leader))
			}
			if len(kin.party) == 0 {
				c.freezeKinParty(kin, []string{kin.spec.LeaderName})
			}
			if kin.state < kinReturnBuildParty || kin.state > kinReturnRelease {
				kin.blockedReason = ""
				kin.returnMapID = c.dispersalMapForRole(kin.spec.LeaderName, 0)
				c.setKinState(kin, kinReturnBuildParty, now, "kin_created_rebuild_transport_party")
			}
			return c.stepKinReturn(kin, leader, now)
		}
		if kin.state < kinInviteMembers || kin.state == kinBlocked {
			kin.blockedReason = ""
			c.setKinState(kin, kinInviteMembers, now, "kin_relocation_complete")
		}
		return c.stepKinPostCreate(kin, leader, now)
	}
	if kin.state == kinBlocked || kin.state == kinDone {
		if kin.state == kinBlocked && len(kin.party) != 0 && c.ritualPartyReleased(kin.party) {
			clearKinParty(kin)
		}
		return Plan{State: kin.state.String(), Reason: kin.blockedReason}
	}

	switch kin.state {
	case kinWaitSelf:
		if snapshot.PlayerID == 0 {
			return Plan{State: kin.state.String(), Reason: "wait_player_id"}
		}
		if !snapshot.Camp.Valid() {
			return Plan{State: kin.state.String(), Reason: "wait_camp"}
		}
		if snapshot.Level < c.config.KinCreateMinLevel {
			return Plan{State: kin.state.String(), Reason: "leader_level"}
		}
		c.setKinState(kin, kinWaitParty, now, "self_ready")
		fallthrough

	case kinWaitParty:
		if len(kin.party) != 0 {
			switch c.stepRitualTeardown(kin.party, "kin", kin.spec.Name,
				&kin.teardownSince, &kin.teardownRequeuedAt, now) {
			case teardownHold:
				return Plan{Hold: true, State: kin.state.String(), Reason: "wait_party_teardown"}
			case teardownAbandoned:
				// Bỏ đội hình cũ và chọn lại từ đầu. Thành viên còn kẹt trong PT cũ
				// sẽ không được selectKinParty lấy lại (TeamID != 0), nên nghi thức
				// tự né họ thay vì đứng chờ mãi.
				clearKinParty(kin)
				clear(kin.friendDone)
				kin.since = now
			case teardownReleased:
				clearKinParty(kin)
				clear(kin.friendDone)
				kin.since = now
			}
		}
		if !c.kinRitualSlotAvailable(kin) {
			return Plan{State: kin.state.String(), Reason: "wait_ritual_slot"}
		}
		party, ok := c.selectKinParty(kin, leader)
		if !ok {
			return Plan{State: kin.state.String(), Reason: "wait_members"}
		}
		if snapshot.TeamID != 0 && !foundingTeamAdoptable(snapshot, party) {
			// A manually formed party remains under the player's control. Starting the
			// ritual here would make planRitualTeamRelease leave or dismiss that party.
			return Plan{State: kin.state.String(), Reason: "leader_manual_team"}
		}
		if snapshot.TeamID != 0 {
			c.freezeKinParty(kin, party)
			c.log("ORG_PARTY_SELECTED", "kind", "kin", "kin", kin.spec.Name,
				"key", kin.spec.LeaderName, "members", strings.Join(party[1:], ","), "size", len(party))
			c.setKinState(kin, kinBuildParty, now, "party_selected")
			return Plan{Hold: true, State: kin.state.String(), Reason: "adopt_existing_team"}
		}
		c.freezeKinParty(kin, party)
		clear(kin.friendDone)
		c.log("ORG_PARTY_SELECTED", "kind", "kin", "kin", kin.spec.Name,
			"key", kin.spec.LeaderName, "members", strings.Join(party[1:], ","), "size", len(party))
		if len(party) == 1 {
			c.setKinState(kin, kinTravel, now, "solo_party_ready")
			return Plan{Hold: true, State: kin.state.String(), Reason: "solo_party_ready"}
		}
		c.setKinState(kin, kinBuildParty, now, "party_selected")
		return Plan{Packets: [][]byte{gsteam.BuildCreate()}, Hold: true, State: kin.state.String(),
			Reason: "create_ritual_team"}

	case kinBuildParty:
		if plan := c.resetKinPartyGeneration(kin, now); !plan.Empty() {
			return plan
		}
		if now.Sub(kin.since) > c.config.PartyAssembleTimeout {
			c.queueRitualTeamTeardown(kin.party, "kin", kin.spec.Name)
			c.setKinState(kin, kinWaitParty, now, "assemble_timeout_teardown")
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_party_teardown"}
		}
		return c.stepBuildParty(kin.party, snapshot, now, kin.since,
			c.config.PartyAssembleTimeout,
			func(reason string) RitualMutation {
				return RitualMutation{Kind: RitualMutationResetKinParty, Name: kin.spec.Name, Reason: reason}
			},
			func() { c.setKinState(kin, kinTravel, now, "party_ready") },
			kin.state.String())

	case kinTravel:
		if plan := c.resetKinPartyGeneration(kin, now); !plan.Empty() {
			return plan
		}
		if now.Sub(kin.since) > c.config.TravelTimeout {
			c.queueRitualTeamTeardown(kin.party, "kin", kin.spec.Name)
			c.setKinState(kin, kinWaitParty, now, "travel_timeout_teardown")
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_party_teardown"}
		}
		if c.partyAtEnvoy(kin.party) {
			c.setKinState(kin, kinEnsureCash, now, "party_at_envoy")
			return Plan{Hold: true, State: kin.state.String()}
		}
		return Plan{Travel: true, TravelMapID: c.config.YangzhouMapID,
			State: kin.state.String(), Reason: "rally_yangzhou"}

	case kinEnsureCash:
		if plan := c.resetKinPartyGeneration(kin, now); !plan.Empty() {
			return plan
		}
		if !snapshot.HasCash {
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_cash_sync"}
		}
		if uint64(snapshot.Cash) >= c.config.CashCreateKin {
			c.setKinState(kin, kinCreate, now, "cash_ready")
			return Plan{Hold: true, State: kin.state.String()}
		}
		if now.Sub(kin.since) > c.config.CashTimeout {
			c.setKinState(kin, kinEnsureCash, now, "cash_retry")
			kin.since = now
		}
		return Plan{Hold: true, CashTarget: c.config.CashCreateKin, State: kin.state.String()}

	case kinCreate:
		if plan := c.resetKinPartyGeneration(kin, now); !plan.Empty() {
			return plan
		}
		if drifted, near := c.partyNearEnvoy(kin.party); !near {
			c.logEnvoyDrift("kin", kin.spec.Name, drifted)
			c.setKinState(kin, kinTravel, now, "party_left_envoy")
			return Plan{}
		}
		if !foundingPartyMatches(snapshot, kin.party) {
			c.queueRitualTeamTeardown(kin.party, "kin", kin.spec.Name)
			c.setKinState(kin, kinWaitParty, now, "party_drifted_teardown")
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_party_teardown"}
		}
		attempt := kin.createAttempt + 1
		if attempt <= 0 {
			attempt = 1
		}
		packet, err := gsscript.BuildKinCreateAttempt(kin.spec.Name, snapshot.Camp, attempt)
		if err != nil {
			return c.blockKin(kin, now, "build_create_failed:"+err.Error())
		}
		return Plan{Packets: [][]byte{packet}, Hold: true, State: kin.state.String(),
			KinMutation: KinMutation{Kind: KinMutationCreate, Attempt: attempt,
				Revision: snapshot.KinRosterRevision}}

	case kinWaitSync:
		if !kin.createConfirmed && now.Sub(kin.since) <= c.config.CreateTimeout {
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_kin_sync"}
		}
		// Hết giờ mà chưa thấy tộc. Không gửi lại ngay: luồng tạo tộc đi qua
		// GameCenter nên chậm là bình thường, còn gửi hai lần thì tiền bị trừ hai
		// lần nếu lần đầu thực ra đã thành công.
		if !kin.createConfirmed {
			c.log("ORG_KIN_CREATE_TIMEOUT", "kin", kin.spec.Name,
				"waited_seconds", int(now.Sub(kin.since).Seconds()))
		}
		return Plan{Packets: [][]byte{gskin.BuildRefreshFull()}, Hold: true,
			State: kin.state.String(), Reason: "reconcile_create",
			KinMutation: KinMutation{Kind: KinMutationReconcileCreate,
				Revision: snapshot.KinRosterRevision}}

	case kinCreateReconcile:
		if now.Sub(kin.since) <= c.config.SyncTimeout {
			return Plan{Hold: true, State: kin.state.String(), Reason: "wait_create_baseinfo"}
		}
		return c.blockKin(kin, now, "create_result_unconfirmed")
	}
	return Plan{State: kin.state.String()}
}

// stepBuildParty là phần dùng chung của việc dựng PT nghi thức cho tộc và bang.
func (c *Coordinator) stepKinReturn(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	snapshot := leader.snapshot
	if !c.ritualPartyGenerationValid(kin.party, kin.partyGenerations) {
		c.log("ORG_RITUAL_GENERATION_CHANGED", "kind", "kin_return", "kin", kin.spec.Name,
			"members", strings.Join(kin.party, ","), "state", kin.state.String())
		c.freezeKinParty(kin, c.recoverKinTransportParty(kin, leader))
		kin.since = now
		if kin.state != kinReturnBuildParty {
			c.setKinState(kin, kinReturnBuildParty, now, "transport_party_generation_changed")
		}
		return Plan{Hold: true, State: kin.state.String(), Reason: "transport_party_generation_refreshed"}
	}
	switch kin.state {
	case kinReturnBuildParty:
		if len(kin.party) == 1 && snapshot.TeamID == 0 {
			c.setKinState(kin, kinReturnTravel, now, "solo_transport_ready")
			return Plan{Hold: true, State: kin.state.String(), Reason: "solo_transport_ready"}
		}
		if now.Sub(kin.since) > c.config.PartyAssembleTimeout {
			present := []string{kin.spec.LeaderName}
			for _, name := range kin.party[1:] {
				if containsFold(snapshot.TeamMembers, name) {
					present = append(present, name)
				}
			}
			c.freezeKinParty(kin, present)
			kin.since = now
			c.log("ORG_KIN_RETURN_PARTY_TIMEOUT", "kin", kin.spec.Name,
				"continuing_size", len(present))
		}
		if snapshot.TeamID == 0 {
			return Plan{Packets: [][]byte{gsteam.BuildCreate()}, Hold: true,
				State: kin.state.String(), Reason: "create_transport_team"}
		}
		if snapshot.TeamLeaderID != 0 && snapshot.TeamLeaderID != snapshot.PlayerID ||
			rosterHasOutsider(snapshot.TeamMembers, kin.party) {
			c.freezeKinParty(kin, []string{kin.spec.LeaderName})
			kin.since = now
			packet := gsteam.BuildLeave()
			if snapshot.TeamLeaderID == snapshot.PlayerID {
				packet = gsteam.BuildDismiss()
			}
			return Plan{Packets: [][]byte{packet}, Hold: true,
				State: kin.state.String(), Reason: "reset_transport_team"}
		}
		if teamMatches(snapshot.TeamMembers, kin.party) {
			c.setKinState(kin, kinReturnTravel, now, "transport_party_ready")
			return Plan{Hold: true, State: kin.state.String()}
		}
		for _, name := range kin.party[1:] {
			if !containsFold(snapshot.TeamMembers, name) {
				return Plan{Packets: [][]byte{gsteam.BuildInviteByName(name)}, Hold: true,
					State: kin.state.String(), Reason: "invite_transport:" + name}
			}
		}
		return Plan{Hold: true, State: kin.state.String(), Reason: "wait_transport_team_sync"}

	case kinReturnTravel:
		if kin.returnMapID == 0 {
			kin.returnMapID = c.dispersalMapForRole(kin.spec.LeaderName, kin.relocationAttempts)
		}
		if !kin.relocationRetryAt.IsZero() && now.Before(kin.relocationRetryAt) {
			return Plan{Hold: true, State: kin.state.String(),
				Reason: "transport_retry_backoff:" + kin.relocationRetryAt.Format(time.RFC3339)}
		}
		kin.relocationRetryAt = time.Time{}
		if c.partyAtMap(kin.party, kin.returnMapID) {
			c.setKinState(kin, kinReturnRelease, now, "transport_party_arrived")
			return Plan{Hold: true, State: kin.state.String()}
		}
		if now.Sub(kin.since) > c.config.TravelTimeout {
			c.pruneUnavailableReturnMembers(kin, snapshot.TeamID)
			if c.partyAtMap(kin.party, kin.returnMapID) {
				c.setKinState(kin, kinReturnRelease, now, "remaining_members_arrived")
				return Plan{Hold: true, State: kin.state.String()}
			}
			kin.relocationAttempts++
			// Phân tán là việc DỌN DẸP, không phải điều kiện của bang.
			//
			// Bước này chỉ đưa tộc trưởng rời Dương Châu sau nghi thức lập tộc.
			// Nhưng kinFoundationReady lại đòi relocationDone, mà tongTaskPending
			// và stepTong đều đi qua cổng đó — nên một chuyến đi không bao giờ
			// tới đích sẽ giam cả BANG ở wait_kins vĩnh viễn. Bản trước không có
			// trần: cứ hết hạn là đổi map rồi thử lại, không đường nào thoát.
			//
			// Đo trên log 24/08/2026: tộc HuyếtẢnh của bang chủ TâyĐộc nằm ở
			// return_travel từ 12:35:07 tới hết phiên, và bang HắcMinh không bao
			// giờ được lập — kéo theo 4 tộc (HuyếtẢnh, MaDiễm, UMinh, VôThường)
			// không vào được bang.
			//
			// Hết lượt thì bỏ chuyến đi và đi tiếp: chuyển sang kinReturnRelease
			// để giải tán PT vận chuyển đúng quy trình, ở đó relocationDone được
			// bật và tộc trở lại kinInviteMembers. Tộc trưởng đứng lại Dương Châu
			// là một khiếm khuyết về chỗ đứng; giam cả bang mới là lỗi.
			if kin.relocationAttempts >= maxKinRelocationAttempts {
				c.log("ORG_KIN_RELOCATION_ABANDONED", "kin", kin.spec.Name,
					"leader", kin.spec.LeaderName,
					"attempts", kin.relocationAttempts,
					"map_id", kin.returnMapID,
					"leader_map_id", snapshot.MapTemplateID,
					"action", "release_transport_and_continue")
				c.setKinState(kin, kinReturnRelease, now, "relocation_abandoned")
				return Plan{Hold: true, State: kin.state.String(),
					Reason: "relocation_abandoned"}
			}
			leaderArrived := snapshot.MapTemplateID == kin.returnMapID
			if !leaderArrived {
				kin.returnMapID = c.dispersalMapForRole(kin.spec.LeaderName, kin.relocationAttempts)
			}
			kin.since = now
			if kin.relocationAttempts%3 == 0 {
				kin.relocationRetryAt = now.Add(c.config.SyncTimeout)
			}
			c.log("ORG_KIN_RETURN_TRAVEL_RETRY", "kin", kin.spec.Name,
				"attempt", kin.relocationAttempts+1, "map_id", kin.returnMapID,
				"leader_arrived", leaderArrived,
				"retry_at", kin.relocationRetryAt.Format(time.RFC3339))
			if !kin.relocationRetryAt.IsZero() {
				return Plan{Hold: true, State: kin.state.String(), Reason: "transport_retry_backoff"}
			}
		}
		return Plan{Travel: true, TravelMapID: kin.returnMapID,
			State: kin.state.String(), Reason: "disperse_after_kin_create"}

	case kinReturnRelease:
		if c.ritualPartyReleased(kin.party) {
			clearKinParty(kin)
			kin.relocationDone = true
			kin.postTongDispersal = false
			c.setKinState(kin, kinInviteMembers, now, "transport_team_dismissed")
			return c.stepKinPostCreate(kin, leader, now)
		}
		if now.Sub(kin.since) > c.config.PartyAssembleTimeout {
			kin.since = now
			c.log("ORG_KIN_RETURN_RELEASE_RETRY", "kin", kin.spec.Name,
				"reason", "captain_dismiss_pending")
		}
		return Plan{Hold: true, State: kin.state.String(), Reason: "dismiss_transport_team"}
	}
	return Plan{Hold: true, State: kin.state.String()}
}

func (c *Coordinator) partyAtMap(party []string, mapID int32) bool {
	if mapID <= 0 || len(party) == 0 {
		return false
	}
	for _, name := range party {
		state := c.roleSnapshot(name)
		if state == nil || !state.online || state.snapshot.MapTemplateID != mapID {
			return false
		}
	}
	return true
}

// kinRitualSlotAvailable cho biết còn suất làm nghi thức ở Dương Châu không.
//
// Trần MaxConcurrentKinRituals là hạn ngạch CHỖ ĐỨNG THẬT ở map 26, nơi mọi
// nghi thức lập tộc đều đi tới cùng một NPC Đặc sứ. Vì thế phép đếm phải hỏi
// "còn ai đang thật sự ở đó" chứ không hỏi "FSM nào chưa chạy xong".
//
// Chốt sống còn là leader.online ở NHÁNH ĐẦU. Bản trước đếm suất chỉ theo
// kin.state, nên một tộc trưởng rớt mạng giữa nghi thức giữ suất đó VĨNH VIỄN:
//
//   - stepKin chỉ chạy khi chính tộc trưởng online, nên FSM đứng nguyên tại chỗ;
//   - dropIntentsFor cố ý KHÔNG huỷ khi state >= kinCreate (gói CreateKin có thể
//     đang bay, huỷ ở đây sẽ làm lượt sau gửi lần hai);
//   - sweepAbsentKinLeaders chỉ quét state == kinWaitSelf, không chạm tới đây.
//
// Ba đường đó cộng lại thành một suất không ai trả. Tám lần như vậy là toàn hạm
// đội ngừng lập tộc mà không một dòng log nào nói vì sao. Đo trên phase14:
// 7/24 tộc trưởng phải kết nối lại, riêng pavirim ba lần, tất cả đều
// reason=bot_session_recovery.
//
// Không cần lo tộc đang dở bị mất suất khi tộc trưởng quay lại: cổng này CHỈ
// được hỏi ở kinWaitParty. Tộc đã qua bước đó không xin suất lần nữa.
func (c *Coordinator) kinRitualSlotAvailable(current *kinRuntime) bool {
	active := 0
	for _, kin := range c.kins {
		if kin == current {
			continue
		}
		// Chuyến đi VỀ sau nghi thức lập bang không phải một suất nghi thức: nó
		// đang rời Dương Châu chứ không xin vào. Xem kinRuntime.postTongDispersal.
		if kin.postTongDispersal {
			continue
		}
		leader := c.roleSnapshot(kin.spec.LeaderName)
		if leader == nil || !leader.online {
			continue
		}
		if kin.state >= kinBuildParty && kin.state <= kinCreateReconcile {
			active++
			continue
		}
		if len(kin.party) != 0 && !kin.relocationDone &&
			leader.snapshot.MapTemplateID == c.config.YangzhouMapID {
			active++
		}
	}
	return active < c.config.MaxConcurrentKinRituals
}

func (c *Coordinator) pruneUnavailableReturnMembers(kin *kinRuntime, leaderTeamID uint32) {
	if kin == nil || len(kin.party) <= 1 || leaderTeamID == 0 {
		return
	}
	kept := kin.party[:1]
	for _, name := range kin.party[1:] {
		state := c.roleSnapshot(name)
		if state != nil && state.online && state.snapshot.TeamID == leaderTeamID {
			kept = append(kept, name)
		}
	}
	c.freezeKinParty(kin, kept)
}

func (c *Coordinator) recoverKinTransportParty(kin *kinRuntime, leader *roleState) []string {
	party := []string{kin.spec.LeaderName}
	if leader == nil {
		return party
	}
	if leader.snapshot.TeamID != 0 {
		for _, name := range leader.snapshot.TeamMembers {
			if strings.EqualFold(name, kin.spec.LeaderName) || !containsFold(kin.spec.MemberNames, name) {
				continue
			}
			party = append(party, name)
			if len(party) >= gsteam.MaxMember {
				return party
			}
		}
	}
	for _, name := range kin.spec.MemberNames {
		if len(party) >= gsteam.MaxMember {
			break
		}
		if strings.EqualFold(name, kin.spec.LeaderName) || containsFold(party, name) {
			continue
		}
		state := c.roleSnapshot(name)
		if state != nil && state.online && state.snapshot.MapTemplateID == c.config.YangzhouMapID {
			party = append(party, name)
		}
	}
	c.log("ORG_KIN_RETURN_RECOVERED", "kin", kin.spec.Name,
		"members", strings.Join(party, ","), "size", len(party))
	return party
}

func (c *Coordinator) confirmKinFromFreshRoster(kin *kinRuntime, leader *roleState) bool {
	if kin == nil || leader == nil || (kin.state != kinWaitSync && kin.state != kinCreateReconcile) {
		return false
	}
	threshold := kin.createBaselineRevision
	if kin.state == kinCreateReconcile {
		threshold = kin.createRefreshRevision
	}
	snapshot := &leader.snapshot
	roster := snapshot.KinRoster
	if roster == nil || snapshot.KinRosterRevision <= threshold || roster.KinID == 0 ||
		!strings.EqualFold(roster.Name, kin.spec.Name) || snapshot.PlayerID == 0 {
		return false
	}
	member, found := roster.FindPlayer(snapshot.PlayerID)
	if !found || member.Figure != gskin.FigureCaptain {
		return false
	}
	snapshot.Kin.KinID = roster.KinID
	snapshot.Kin.MemberID = member.MemberID
	snapshot.Kin.Figure = member.Figure
	kin.createConfirmed = false
	kin.createRefreshRevision = 0
	c.log("ORG_KIN_CREATE_CONFIRMED_BY_ROSTER", "kin", kin.spec.Name,
		"kin_id", uint32(roster.KinID), "revision", snapshot.KinRosterRevision)
	return true
}

func (c *Coordinator) stepBuildParty(party []string, snapshot Snapshot, now, since time.Time,
	timeout time.Duration, teardown func(string) RitualMutation, ready func(), stateName string) Plan {

	if len(party) == 1 && snapshot.TeamID == 0 {
		ready()
		return Plan{Hold: true, State: stateName, Reason: "solo_party_ready"}
	}
	if now.Sub(since) > timeout {
		return Plan{Packets: [][]byte{gsteam.BuildDismiss()},
			RitualMutation: teardown("assemble_timeout")}
	}
	if snapshot.TeamID == 0 {
		return Plan{Packets: [][]byte{gsteam.BuildCreate()}, Hold: true,
			State: stateName, Reason: "create_ritual_team"}
	}
	if snapshot.TeamID != 0 && snapshot.TeamLeaderID != 0 &&
		snapshot.TeamLeaderID != snapshot.PlayerID {
		// Bị kéo vào đội của người khác: bỏ đội rồi dựng lại từ đầu.
		return Plan{Packets: [][]byte{gsteam.BuildLeave()},
			RitualMutation: teardown("not_team_leader")}
	}
	if len(party) == 1 {
		// Đội hình một người mà vẫn còn PT thường: giải tán NGAY thay vì đứng chờ
		// hết hạn dựng đội. Nhánh mời ở dưới không có ai để mời (party[1:] rỗng),
		// nên chờ ở đây chỉ là 120 giây chết rồi cũng đi tới đúng lệnh giải tán
		// này qua đường quá hạn.
		return Plan{Packets: [][]byte{gsteam.BuildDismiss()},
			RitualMutation: teardown("solo_party_release_team")}
	}
	if teamMatches(snapshot.TeamMembers, party) {
		ready()
		return Plan{Hold: true, State: stateName}
	}
	// Mời từng người còn thiếu, mỗi nhịp một người: server xử lý lời mời tuần tự
	// và gửi dồn chỉ làm khó việc đối chiếu log.
	for _, name := range party[1:] {
		if containsFold(snapshot.TeamMembers, name) {
			continue
		}
		return Plan{
			Packets: [][]byte{gsteam.BuildInviteByName(name)},
			Hold:    true,
			State:   stateName,
			Reason:  "invite:" + name,
		}
	}
	return Plan{Hold: true, State: stateName, Reason: "wait_team_sync"}
}

func foundingPartyMatches(snapshot Snapshot, expected []string) bool {
	if len(expected) == 1 && snapshot.TeamID == 0 {
		// Solo Kin/Tong creation does not address another player. PlayerID can be
		// temporarily zero after a GameServer handoff while Camp/Kin state and the
		// no-party postcondition are already authoritative.
		return true
	}
	return snapshot.TeamID != 0 && snapshot.PlayerID != 0 &&
		snapshot.TeamLeaderID == snapshot.PlayerID &&
		teamMatches(snapshot.TeamMembers, expected)
}

// foundingTeamAdoptable permits reuse only when the configured leader owns the
// current party and every visible member belongs to the selected ritual roster.
func foundingTeamAdoptable(snapshot Snapshot, expected []string) bool {
	return snapshot.TeamID != 0 && snapshot.PlayerID != 0 &&
		snapshot.TeamLeaderID == snapshot.PlayerID &&
		containsFold(snapshot.TeamMembers, expected[0]) &&
		!rosterHasOutsider(snapshot.TeamMembers, expected)
}

// selectKinParty freezes exactly the configured founding size. The default
// size is one, so unrelated online members cannot destabilize a solo ritual.
func (c *Coordinator) selectKinParty(kin *kinRuntime, leader *roleState) ([]string, bool) {
	if !leader.eligibleForKinCreate(c.config) {
		return nil, false
	}

	candidateNames := kin.spec.MemberNames
	if team := c.configuredTeamFor(leader); team != nil &&
		strings.EqualFold(team.spec.LeaderName, leader.info.RoleName) {
		candidateNames = team.spec.MemberNames
	}

	targetSize := c.config.KinPartySize
	if targetSize < 1 {
		targetSize = 1
	}
	if targetSize > gsteam.MaxMember {
		targetSize = gsteam.MaxMember
	}
	party := make([]string, 0, targetSize)
	party = append(party, kin.spec.LeaderName)
	if len(party) == targetSize {
		return party, true
	}
	for _, name := range candidateNames {
		if strings.EqualFold(name, kin.spec.LeaderName) {
			continue
		}
		state := c.roleSnapshot(name)
		if state == nil || !state.eligibleForKinCreate(c.config) {
			continue
		}
		if !strings.EqualFold(state.info.KinName, kin.spec.Name) {
			continue
		}
		if c.activeKinIntentFor(name) != nil || c.activeTongIntentFor(name) != nil {
			continue // đang bị một nghi thức khác giữ
		}
		if state.snapshot.TeamID != 0 && !c.inLeadersCurrentTeam(leader, state) {
			continue // đang dùng PT thủ công; không cưỡng bức rời để lập tộc
		}
		party = append(party, state.info.RoleName)
		if len(party) == targetSize {
			break
		}
	}
	if len(party) != targetSize {
		return nil, false
	}
	return party, true
}

func (c *Coordinator) inLeadersCurrentTeam(leader, member *roleState) bool {
	teamID := leader.snapshot.TeamID
	if teamID == 0 || leader.snapshot.TeamLeaderID != leader.snapshot.PlayerID ||
		member.snapshot.TeamID != teamID {
		return false
	}
	return containsFold(leader.snapshot.TeamMembers, member.info.RoleName)
}

// kinFoundationReady cho biết TỘC đã đủ tư cách làm nền cho việc lập BANG chưa.
//
// Đây KHÔNG phải kinDone. Hai câu hỏi khác nhau:
//
//   - kinDone = "tộc đã tuyển xong mọi thành viên cấu hình". Theo đúng chủ ý của
//     stepKinPostCreate, trạng thái này MỞ VÔ HẠN khi còn người chưa vào tộc, để
//     người đăng nhập muộn vẫn được mời. Với lô 144/960 tài khoản của đợt soak
//     17/08/2026 thì mỗi tộc chỉ có 5-6/36-42 thành viên, nên kinDone không bao
//     giờ tới.
//   - kinFoundationReady = "server sẽ chấp nhận nhân vật này gọi CreateTong".
//     Server chỉ đòi người gọi là TỘC TRƯỞNG của một tộc ĐANG TỒN TẠI. Phần còn
//     lại ở đây là điều kiện của riêng bot: nghi thức lập tộc phải xong hẳn để
//     hai nghi thức không giành cùng một chỗ trong PT.
//
// Dùng kinDone làm cổng cho FSM bang là nguồn của một livelock trọn vẹn: đo
// 17/08/2026, 78/81 tộc trưởng lập được tộc nhưng 0/90 bang được lập, và tác vụ
// GUILD_* không bao giờ rời hàng chờ.
func (c *Coordinator) kinFoundationReady(kin *kinRuntime, role string) bool {
	if kin == nil {
		// Nhân vật không sở hữu tộc nào thì không có gì phải chờ.
		return true
	}
	return kin.relocationDone && len(kin.party) == 0 &&
		kin.state >= kinInviteMembers && kin.state != kinBlocked &&
		c.activeKinIntentFor(role) == nil
}

// partyAtEnvoy cho biết cả đội hình đã tập kết quanh NPC Đặc sứ chưa.
func (c *Coordinator) partyAtEnvoy(party []string) bool {
	if !c.config.RequireYangzhou {
		return true
	}
	for _, name := range party {
		state := c.roleSnapshot(name)
		if state == nil || !state.atEnvoy(c.config) {
			return false
		}
	}
	return true
}

// partyNearEnvoy là chốt GIỮ dùng cho bước gửi lệnh lập tộc/bang. Xem
// roleState.nearEnvoy và Config.EnvoyHoldRadius.
//
// drifted trả về tên người đầu tiên đã rời hẳn khu vực, để log nói được nguyên
// nhân thay vì chỉ "party_left_envoy".
func (c *Coordinator) partyNearEnvoy(party []string) (drifted string, ok bool) {
	if !c.config.RequireYangzhou {
		return "", true
	}
	for _, name := range party {
		state := c.roleSnapshot(name)
		if state == nil || !state.nearEnvoy(c.config) {
			return name, false
		}
	}
	return "", true
}

// logEnvoyDrift ghi lại đúng vị trí của người đã trôi ra ngoài vành giữ.
func (c *Coordinator) logEnvoyDrift(kind, name, member string) {
	state := c.roleSnapshot(member)
	if state == nil {
		c.log("ORG_ENVOY_DRIFT", "kind", kind, "name", name,
			"member", member, "reason", "no_snapshot")
		return
	}
	c.log("ORG_ENVOY_DRIFT", "kind", kind, "name", name, "member", member,
		"online", state.online, "has_position", state.snapshot.HasPosition,
		"map_template_id", state.snapshot.MapTemplateID,
		"x", state.snapshot.X, "y", state.snapshot.Y,
		"envoy_x", c.config.EnvoyX, "envoy_y", c.config.EnvoyY,
		"hold_radius", int(c.config.EnvoyHoldRadius))
}

// stepKinPostCreate chạy phần sau khi tộc đã tồn tại: mời, chuyển chính thức,
// bổ nhiệm tộc phó.
func (c *Coordinator) stepKinPostCreate(kin *kinRuntime, leader *roleState, now time.Time) Plan {
	snapshot := leader.snapshot
	roster := snapshot.KinRoster

	// Không có roster thì KHÔNG làm được phần cần memberID (chuyển chính thức,
	// bổ nhiệm tộc phó): memberID đoán ra là memberID sai.
	//
	// Nhưng MỜI NGƯỜI thì không cần roster. Lời mời chỉ cần PlayerID và tên của
	// người được mời, cả hai đều nằm trong ảnh chụp của CHÍNH người đó mà
	// coordinator đang giữ; còn "đã ở trong tộc chưa" thì KINSTATE của họ trả
	// lời chính xác hơn roster (kinInviteSkipReason đã chốt already_in_kin).
	// Server cũng tự kiểm lại lần nữa trong Kin:InviteAdd_GS2.
	//
	// Vì sao phải mở đường này: chặn TOÀN BỘ bước hậu kỳ sau một gói BASEINFO
	// chưa về biến một sự cố đồng bộ thành "tộc ngừng tuyển người vĩnh viễn".
	// Đo trên org_kins.tsv của phase12: 5/6 bang chủ có Roster=0, tức KinRoster
	// nil, và đúng 5 tộc đó không mời được ai — trong khi 19 tộc còn lại đều đủ
	// 6/6 người đang online. Toàn hạm đội: 153/200 bot vào được tộc, 47 con còn
	// lại gần như toàn bộ thuộc 5 tộc này.
	if roster == nil || roster.KinID != snapshot.Kin.KinID {
		reason := "roster_missing"
		if roster != nil {
			reason = "roster_kin_mismatch"
		}
		c.noteKinInviteWait(kin, leader, reason)
		if kin.rosterWaitSince.IsZero() {
			kin.rosterWaitSince = now
		}
		// MỜI NGƯỜI chạy NGAY, không chờ hết RosterStallTimeout.
		//
		// Hạn 45 giây cũ dựa trên giả định "roster vắng mặt là sự cố hiếm, chờ một
		// lúc rồi hẵng đi đường vòng". Giả định đó sai: chính bot làm roster rỗng.
		// Kin:MemberAdd_C2, Kin:Member2Regular_C2 và Kin:SetAssistant_C2 đều đặt
		// o.kinRoster = nil để buộc đọc lại. Một tộc đang tuyển người vì thế rơi
		// vào nhịp nil → BASEINFO → nil, và mỗi lần roster hợp lệ trở lại là
		// rosterWaitSince bị xoá — đồng hồ 45 giây không bao giờ chạy hết.
		//
		// Đo trên phase15: 59 lần ORG_KIN_INVITE_WAIT reason=roster_missing và
		// ĐÚNG 0 lần ORG_KIN_ROSTER_STALLED, tức đường dự phòng chưa từng mở. Tộc
		// HuyếtẢnh đứng ở FSM assistant với 4/42 người trong khi LýMạcSầu đứng
		// ngay cạnh tộc trưởng mà không bao giờ được mời.
		//
		// Mời người vốn KHÔNG cần roster: nó chỉ cần PlayerID và tên của người
		// được mời, cả hai nằm trong ảnh chụp của chính người đó. Mọi van tiết chế
		// vẫn nguyên (InviteTTL 5 phút mỗi mục tiêu, đòi mục tiêu online và chưa có
		// tộc theo KINSTATE), và server còn kiểm lại lần nữa trong Kin:InviteAdd_GS2.
		if plan, done := c.stepKinManualInvite(kin, leader, now); !done {
			return plan
		}
		if plan, done := c.stepKinInviteWithoutRoster(kin, leader, now); !done {
			return plan
		}
		// Hết người để mời thì mới quay lại xin roster. Hạn 45 giây giờ chỉ còn
		// dùng để GHI LOG một lần, không còn chặn việc mời.
		if now.Sub(kin.rosterWaitSince) >= c.config.RosterStallTimeout && !kin.rosterStallLogged {
			kin.rosterStallLogged = true
			c.log("ORG_KIN_ROSTER_STALLED", "kin", kin.spec.Name,
				"leader", leader.info.RoleName, "reason", reason,
				"kin_id", uint32(snapshot.Kin.KinID),
				"waited_seconds", int(now.Sub(kin.rosterWaitSince).Seconds()),
				"action", "invite_without_roster")
		}
		return c.refreshKin(kin, now, "wait_roster_after_invite")
	}
	kin.inviteWaitReason = ""
	kin.inviteWaitGeneration = 0
	kin.rosterWaitSince = time.Time{}
	kin.rosterStallLogged = false
	if !strings.EqualFold(roster.Name, kin.spec.Name) {
		return c.blockKin(kin, now, "kin_name_drift:"+roster.Name)
	}

	if plan, done := c.stepKinManualInvite(kin, leader, now); !done {
		return plan
	}
	if plan, done := c.stepKinInvite(kin, leader, roster, now); !done {
		return plan
	}
	if plan, done := c.stepKinPromote(kin, snapshot.Kin.KinID, roster, now); !done {
		return plan
	}
	if plan, done := c.stepKinAssistant(kin, roster, now); !done {
		return plan
	}

	// Chỉ chốt DONE khi mọi nhân vật cấu hình đã ở trong tộc, hoặc tộc đã chạm
	// cap của server.
	//
	// Đây là điểm dễ sai nhất của cả FSM: "không còn việc để làm ngay bây giờ"
	// KHÔNG đồng nghĩa với "đã xong". Người chưa vào tộc phần lớn chỉ là đang
	// offline, và nếu chốt DONE ở đây thì tộc trưởng ngừng quan sát vĩnh viễn —
	// những người đăng nhập sau sẽ không bao giờ được mời.
	missing := c.missingKinMembers(kin, roster)
	if len(missing) > 0 && roster.Occupancy() < c.config.ServerKinCap {
		return c.refreshKin(kin, now, "waiting_members_offline:"+strings.Join(missing, ","))
	}
	c.setKinState(kin, kinDone, now, "postconditions_met")
	c.log("ORG_KIN_DONE", "kin", kin.spec.Name, "kin_id", uint32(roster.KinID),
		"members", len(roster.Members), "occupancy", roster.Occupancy())
	return Plan{State: kinDone.String()}
}

func (c *Coordinator) noteKinInviteWait(kin *kinRuntime, leader *roleState, reason string) {
	generation := leader.snapshot.Generation
	if kin.inviteWaitReason == reason && kin.inviteWaitGeneration == generation {
		return
	}
	kin.inviteWaitReason = reason
	kin.inviteWaitGeneration = generation
	rosterKinID := gsscript.KinID(0)
	if leader.snapshot.KinRoster != nil {
		rosterKinID = leader.snapshot.KinRoster.KinID
	}
	c.log("ORG_KIN_INVITE_WAIT", "kin", kin.spec.Name,
		"leader", leader.info.RoleName, "reason", reason,
		"kin_id", uint32(leader.snapshot.Kin.KinID),
		"roster_kin_id", uint32(rosterKinID), "generation", generation)
}

// missingKinMembers liệt kê nhân vật cấu hình chưa có trong roster của server.
func (c *Coordinator) missingKinMembers(kin *kinRuntime, roster *gskin.BaseInfo) []string {
	var missing []string
	for _, name := range kin.spec.MemberNames {
		if _, inKin := roster.FindName(name); !inKin {
			missing = append(missing, name)
		}
	}
	return missing
}

// refreshKin xin lại BASEINFO đầy đủ, có tiết chế.
func (c *Coordinator) refreshKin(kin *kinRuntime, now time.Time, reason string) Plan {
	if !kin.lastRefresh.IsZero() && now.Sub(kin.lastRefresh) < c.config.RefreshInterval {
		return Plan{State: kin.state.String(), Reason: reason}
	}
	return Plan{Packets: [][]byte{gskin.BuildRefreshFull()}, State: kin.state.String(), Reason: reason,
		KinMutation: KinMutation{Kind: KinMutationRefresh}}
}

// stepKinInvite mời các nhân vật cấu hình đang online mà chưa vào tộc.
func (c *Coordinator) stepKinInvite(kin *kinRuntime, leader *roleState,
	roster *gskin.BaseInfo, now time.Time) (Plan, bool) {

	if roster.Occupancy() >= c.config.ServerKinCap {
		if !kin.kinFullLogged {
			kin.kinFullLogged = true
			c.log("ORG_KIN_FULL", "kin", kin.spec.Name,
				"occupancy", roster.Occupancy(), "server_cap", c.config.ServerKinCap,
				"configured", len(kin.spec.MemberNames))
		}
		return Plan{}, true
	}
	kin.kinFullLogged = false

	for _, name := range kin.spec.MemberNames {
		if strings.EqualFold(name, kin.spec.LeaderName) {
			continue
		}
		key := strings.ToLower(name)
		if _, inKin := roster.FindName(name); inKin {
			delete(kin.invited, key)
			kin.clearInviteSkip(name)
			continue
		}
		state := c.roleSnapshot(name)
		if state == nil || !state.online {
			continue
		}
		if reason := kinInviteSkipReason(state, c.config); reason != "" {
			c.noteKinInviteSkip(kin, leader, state, reason, now)
			continue
		}
		kin.clearInviteSkip(name)
		if !c.kinAdmissionDue(state, now) {
			continue
		}
		packet, err := gsscript.BuildKinInvite(state.snapshot.PlayerID, name)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "kin", "kin", kin.spec.Name,
				"target", name, "error", err.Error())
			continue
		}
		return Plan{Packets: [][]byte{packet}, State: kinInviteMembers.String(),
			KinMutation: KinMutation{Kind: KinMutationInvite, Target: name,
				Generation: state.snapshot.Generation}}, false
	}

	// Mời hết lượt: nếu vẫn còn người cấu hình chưa vào tộc thì chỉ là họ chưa
	// online. Không coi đó là lỗi, cũng không chặn các bước sau.
	return Plan{}, true
}

// manualKinInviteAttempts là số lần gửi lại một lời mời thủ công.
//
// Lời mời hết hạn sau 5 phút ở phía server (Kin:InviteCancel_GS), và người được
// mời có thể đang bận hộp thoại khác lúc gói tới. Ba lần là đủ để vượt qua một
// lần lỡ mà không biến thành spam.
const manualKinInviteAttempts = 3

// manualKinInviteInterval là giãn cách giữa hai lần gửi lại.
const manualKinInviteInterval = 20 * time.Second

// manualKinInviteTTL là hạn sống của một lời mời thủ công trong hàng đợi.
const manualKinInviteTTL = 10 * time.Minute

// RequestManualKinInvite xếp một lời mời thủ công cho tộc đã chỉ định.
//
// Đây là đường DUY NHẤT để một nhân vật ngoài catalog nhận được lời mời vào tộc
// của bot. Vòng mời tự động cố ý chỉ nhắm vào kin.spec.MemberNames — mời người
// lạ một cách tự động là hành vi không ai yêu cầu — nên thao tác này phải do
// admin bấm tay từng lần.
func (c *Coordinator) RequestManualKinInvite(kinName string, playerID uint32,
	roleName, requestedBy string) error {

	if c == nil {
		return fmt.Errorf("organization: coordinator chưa khởi tạo")
	}
	roleName = strings.TrimSpace(roleName)
	if playerID == 0 || roleName == "" {
		return fmt.Errorf("organization: PlayerID hoặc tên nhân vật đích rỗng")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	kin := c.kins[strings.ToLower(strings.TrimSpace(kinName))]
	if kin == nil {
		return fmt.Errorf("organization: không có tộc %q trong catalog", kinName)
	}
	leader := c.roleSnapshot(kin.spec.LeaderName)
	if leader == nil || !leader.online {
		return fmt.Errorf("organization: tộc trưởng %s của tộc %s đang offline",
			kin.spec.LeaderName, kin.spec.Name)
	}
	if leader.snapshot.Kin.KinID == 0 {
		return fmt.Errorf("organization: tộc %s chưa được lập", kin.spec.Name)
	}
	now := time.Now()
	for index, pending := range kin.manualInvites {
		if pending.PlayerID == gsscript.PlayerID(playerID) {
			// Đặt lại đồng hồ thay vì xếp thêm một bản sao: admin bấm hai lần là
			// "thử lại", không phải "mời hai lần".
			kin.manualInvites[index].QueuedAt = now
			kin.manualInvites[index].Attempts = 0
			kin.manualInvites[index].LastSent = time.Time{}
			return nil
		}
	}
	kin.manualInvites = append(kin.manualInvites, manualKinInvite{
		PlayerID: gsscript.PlayerID(playerID), Name: roleName,
		QueuedAt: now, RequestBy: requestedBy,
	})
	c.log("ORG_KIN_MANUAL_INVITE_QUEUED", "kin", kin.spec.Name,
		"leader", kin.spec.LeaderName, "target", roleName,
		"target_player_id", playerID, "requested_by", requestedBy)
	return nil
}

// stepKinManualInvite phát lời mời thủ công đang chờ, mỗi nhịp một gói.
func (c *Coordinator) stepKinManualInvite(kin *kinRuntime, leader *roleState,
	now time.Time) (Plan, bool) {

	for len(kin.manualInvites) > 0 {
		pending := &kin.manualInvites[0]
		expired := now.Sub(pending.QueuedAt) > manualKinInviteTTL
		if expired || pending.Attempts >= manualKinInviteAttempts {
			reason := "attempts_exhausted"
			if expired {
				reason = "ttl_expired"
			}
			c.log("ORG_KIN_MANUAL_INVITE_DROPPED", "kin", kin.spec.Name,
				"target", pending.Name, "target_player_id", uint32(pending.PlayerID),
				"attempts", pending.Attempts, "reason", reason)
			kin.manualInvites = kin.manualInvites[1:]
			continue
		}
		if !pending.LastSent.IsZero() && now.Sub(pending.LastSent) < manualKinInviteInterval {
			return Plan{}, true
		}
		packet, err := gsscript.BuildKinInvite(pending.PlayerID, pending.Name)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "kin_manual", "kin", kin.spec.Name,
				"target", pending.Name, "error", err.Error())
			kin.manualInvites = kin.manualInvites[1:]
			continue
		}
		return Plan{Packets: [][]byte{packet}, State: kinInviteMembers.String(),
			Reason: "manual_invite",
			KinMutation: KinMutation{Kind: KinMutationManualInvite,
				PlayerID: pending.PlayerID, Target: pending.Name}}, false
	}
	return Plan{}, true
}

// stepKinInviteWithoutRoster mời người khi BASEINFO chưa về.
//
// Khác stepKinInvite đúng MỘT điểm: không tra roster để biết ai đã ở trong tộc,
// mà đọc KINSTATE của chính người được mời. Mọi van tiết chế khác giữ nguyên —
// một gói mỗi nhịp, nhớ lần mời gần nhất theo generation, và tôn trọng
// SyncTimeout — nên đường này không thể phát nhanh hơn đường thường.
//
// Trần số người thì dùng số ĐẾM ĐƯỢC: bao nhiêu nhân vật cấu hình đang online mà
// KINSTATE nói đã thuộc đúng tộc này. Đó là cận dưới của sức chứa thật, nên
// không bao giờ vượt cap của server; phần dôi ra server tự từ chối.
func (c *Coordinator) stepKinInviteWithoutRoster(kin *kinRuntime, leader *roleState,
	now time.Time) (Plan, bool) {

	kinID := leader.snapshot.Kin.KinID
	if kinID == 0 {
		return Plan{}, true
	}
	occupancy := 0
	for _, name := range kin.spec.MemberNames {
		if state := c.roleSnapshot(name); state != nil && state.snapshot.Kin.KinID == kinID {
			occupancy++
		}
	}
	if occupancy >= c.config.ServerKinCap {
		if !kin.kinFullLogged {
			kin.kinFullLogged = true
			c.log("ORG_KIN_FULL", "kin", kin.spec.Name, "occupancy", occupancy,
				"server_cap", c.config.ServerKinCap, "source", "no_roster")
		}
		return Plan{}, true
	}

	for _, name := range kin.spec.MemberNames {
		if strings.EqualFold(name, kin.spec.LeaderName) {
			continue
		}
		key := strings.ToLower(name)
		state := c.roleSnapshot(name)
		if state == nil || !state.online {
			continue
		}
		if state.snapshot.Kin.KinID == kinID {
			delete(kin.invited, key)
			kin.clearInviteSkip(name)
			continue
		}
		if reason := kinInviteSkipReason(state, c.config); reason != "" {
			c.noteKinInviteSkip(kin, leader, state, reason, now)
			continue
		}
		kin.clearInviteSkip(name)
		if !c.kinAdmissionDue(state, now) {
			continue
		}
		packet, err := gsscript.BuildKinInvite(state.snapshot.PlayerID, name)
		if err != nil {
			c.log("ORG_INVITE_BUILD_FAIL", "type", "kin", "kin", kin.spec.Name,
				"target", name, "error", err.Error(), "source", "no_roster")
			continue
		}
		c.log("ORG_INVITE_SENT", "type", "kin", "kin", kin.spec.Name,
			"target", name, "target_player_id", uint32(state.snapshot.PlayerID),
			"occupancy", occupancy, "source", "no_roster")
		return Plan{Packets: [][]byte{packet}, State: kinInviteMembers.String(),
			KinMutation: KinMutation{Kind: KinMutationInvite, Target: name,
				Generation: state.snapshot.Generation}}, false
	}
	return Plan{}, true
}

func kinInviteSkipReason(state *roleState, config Config) string {
	switch {
	case state.snapshot.PlayerID == 0:
		return "player_id_missing"
	// CHƯA BIẾT thì KHÔNG mời.
	//
	// KinID == 0 có hai nghĩa hoàn toàn khác nhau: "chắc chắn chưa vào tộc nào"
	// và "chưa nhận được gói KINSTATE nên chưa biết gì cả". Nhánh
	// already_in_kin bên dưới chỉ phân biệt được nghĩa thứ nhất, nên nghĩa thứ
	// hai lọt xuống default và một lời mời được gửi đi dựa trên KHÔNG có bằng
	// chứng nào.
	//
	// Ảnh chụp rơi về "chưa biết" đúng vào lúc nhân vật vừa rời một phòng hoạt
	// động (Mật Thất Du Long) hoặc vừa đổi GameServer — và đó chính là báo cáo
	// "đi hết du long xong thoát ra thì được mời vào bang". Người đã ở trong
	// tộc/bang rồi vẫn bị mời lại vì lúc đó bot không nhìn thấy gì.
	//
	// Cổng này có đáy tự nhiên: KinKnown được bật ở Coordinator ngay khi gói
	// KINSTATE kế tiếp về, mà bot đẩy ảnh chụp tổ chức theo nhịp đều.
	case !state.snapshot.KinKnown:
		return "kin_snapshot_unknown"
	case state.snapshot.Kin.KinID != 0:
		return "already_in_kin"
	case state.snapshot.Level < config.KinInviteMinLevel:
		return "level_below_minimum"
	case !state.snapshot.Camp.Valid():
		return "camp_invalid"
	default:
		return ""
	}
}

func (c *Coordinator) noteKinInviteSkip(kin *kinRuntime, leader, target *roleState,
	reason string, now time.Time) {
	if kin.inviteSkipReasons == nil {
		kin.inviteSkipReasons = make(map[string]kinInviteSkip)
	}
	key := strings.ToLower(target.info.RoleName)
	previous := kin.inviteSkipReasons[key]
	if previous.generation == target.snapshot.Generation && previous.reason == reason &&
		!previous.loggedAt.IsZero() && now.Sub(previous.loggedAt) < kinInviteSkipRelogInterval {
		return
	}
	kin.inviteSkipReasons[key] = kinInviteSkip{
		generation: target.snapshot.Generation,
		reason:     reason,
		loggedAt:   now,
	}
	c.log("ORG_KIN_INVITE_SKIP", "kin", kin.spec.Name,
		"leader", leader.info.RoleName, "target", target.info.RoleName,
		"reason", reason, "online", target.online,
		"player_id", uint32(target.snapshot.PlayerID),
		"level", target.snapshot.Level, "camp", uint8(target.snapshot.Camp),
		"target_kin_id", uint32(target.snapshot.Kin.KinID),
		"team_id", target.snapshot.TeamID,
		"generation", target.snapshot.Generation)
}

func (kin *kinRuntime) clearInviteSkip(name string) {
	if kin.inviteSkipReasons != nil {
		delete(kin.inviteSkipReasons, strings.ToLower(name))
	}
}

// stepKinPromote chuyển mọi thành viên đang ký danh lên chính thức.
//
// Quét TOÀN BỘ roster của server chứ không chỉ danh sách trong catalog: figure 4
// là trạng thái của server, và một nhân vật ngoài catalog lọt vào tộc vẫn phải
// được xử lý đúng thay vì bị bỏ quên.
func (c *Coordinator) stepKinPromote(kin *kinRuntime, kinID gsscript.KinID,
	roster *gskin.BaseInfo, now time.Time) (Plan, bool) {

	if !kin.lastPromote.IsZero() && now.Sub(kin.lastPromote) < c.config.PromoteInterval {
		return Plan{State: kinPromote.String(), Reason: "promote_interval"}, false
	}
	waitingReceipt := false
	for _, member := range roster.Members {
		switch member.Figure {
		case gskin.FigureRetire:
			return c.blockKin(kin, now, "member_retired:"+member.Name), false
		case gskin.FigureSigned:
		default:
			continue
		}
		if last, asked := kin.asked[member.MemberID]; asked && now.Sub(last) < c.config.SyncTimeout {
			waitingReceipt = true
			continue
		}
		packet, err := gsscript.BuildKinMember2Regular(kinID, member.MemberID)
		if err != nil {
			return c.blockKin(kin, now, "build_promote_failed:"+err.Error()), false
		}
		c.setKinState(kin, kinPromote, now, "promote_member")
		c.log("ORG_MEMBER_OFFICIALIZE", "kin", kin.spec.Name, "kin_id", uint32(kinID),
			"member_id", uint32(member.MemberID), "member", member.Name, "from_figure", 4)
		// The GC mutation is asynchronous. Its callback invalidates this roster,
		// then BASEINFO -1 is requested on a later tick.
		return Plan{
			Packets: [][]byte{packet}, State: kinPromote.String(),
			KinMutation: KinMutation{Kind: KinMutationPromote, MemberID: member.MemberID},
		}, false
	}
	if waitingReceipt {
		return Plan{State: kinPromote.String(), Reason: "promote_receipt"}, false
	}
	return Plan{}, true
}

// stepKinAssistant bổ nhiệm tộc phó theo cấu hình.
func (c *Coordinator) stepKinAssistant(kin *kinRuntime, roster *gskin.BaseInfo, now time.Time) (Plan, bool) {
	if kin.spec.AssistantName == "" {
		return Plan{}, true
	}
	desired, inKin := roster.FindName(kin.spec.AssistantName)
	if !inKin {
		// Chưa vào tộc thì chưa bổ nhiệm được. Không phải lỗi: người đó sẽ được
		// mời khi online.
		return Plan{State: kinAssistant.String(), Reason: "assistant_not_in_kin"}, false
	}
	if desired.Figure == gskin.FigureAssistant {
		kin.assistantAsked = time.Time{}
		kin.assistantMemberID = 0
		return Plan{}, true
	}
	if desired.Figure != gskin.FigureRegular {
		// Đang là ký danh: bước chuyển chính thức phải xong trước. Server đòi
		// đúng figure 3 mới bổ nhiệm được.
		return Plan{State: kinAssistant.String(), Reason: "assistant_not_regular"}, false
	}
	if current, exists := roster.Assistant(); exists && current.MemberID != desired.MemberID {
		if !c.config.ReplaceOffice {
			return c.blockKin(kin, now, "office_drift_assistant:"+current.Name), false
		}
	}
	if !kin.lastAssistant.IsZero() && now.Sub(kin.lastAssistant) < c.config.AssistantCooldown {
		return Plan{State: kinAssistant.String(), Reason: "assistant_cooldown"}, false
	}
	if kin.assistantMemberID == desired.MemberID && !kin.assistantAsked.IsZero() &&
		now.Sub(kin.assistantAsked) < c.config.SyncTimeout {
		return Plan{State: kinAssistant.String(), Reason: "assistant_wait_callback"}, false
	}
	packet, err := gsscript.BuildKinSetAssistant(desired.MemberID)
	if err != nil {
		return c.blockKin(kin, now, "build_assistant_failed:"+err.Error()), false
	}
	c.setKinState(kin, kinAssistant, now, "set_assistant")
	c.log("ORG_KIN_ASSISTANT_SET", "kin", kin.spec.Name,
		"member_id", uint32(desired.MemberID), "member", desired.Name)
	return Plan{
		Packets: [][]byte{packet}, State: kinAssistant.String(),
		KinMutation: KinMutation{Kind: KinMutationSetAssistant, MemberID: desired.MemberID},
	}, false
}

// RequestPlayerKinAdmission là đường vào cho LỜI XIN CỦA NGƯỜI CHƠI THẬT.
//
// Luật của người vận hành, chốt 02/09/2026:
//
//	Người chơi chát mật nội dung "Tộc" cho một tộc trưởng. Tộc trưởng đó kiểm
//	tộc mình đã đủ thành viên trong danh sách chưa; nếu đã đủ thì chuyển lệnh
//	sang tộc trưởng của một tộc CÒN THIẾU để tộc đó mời vào.
//
// Vì sao định tuyến ở đây chứ không bắt người chơi tự tìm đúng tộc: người chơi
// không nhìn thấy tộc nào còn chỗ. Bắt họ chát thử từng tộc trưởng là đúng cái
// vòng hỏi-lại mà cả Task 3 sinh ra để diệt, chỉ là đổi người hỏi.
//
// Coordinator dùng chung cho cả tiến trình nên bước chuyển lệnh này KHÔNG tốn
// một gói nào: nó chỉ là xếp một mục vào hàng đợi của tộc kia. Gói duy nhất đi
// ra vẫn là lời mời thật của tộc trưởng nhận việc.
//
// Trả về tên tộc đã nhận việc.
func (c *Coordinator) RequestPlayerKinAdmission(preferredKin string, playerID uint32,
	roleName, requestedBy string) (string, error) {

	if c == nil {
		return "", fmt.Errorf("organization: coordinator chưa khởi tạo")
	}
	roleName = strings.TrimSpace(roleName)
	if playerID == 0 || roleName == "" {
		return "", fmt.Errorf("organization: PlayerID hoặc tên nhân vật đích rỗng")
	}
	target := ""
	c.mu.Lock()
	if kin := c.kins[strings.ToLower(strings.TrimSpace(preferredKin))]; kin != nil &&
		c.kinHasRoomLocked(kin) {
		target = kin.spec.Name
	}
	if target == "" {
		// Tộc được hỏi đã đủ: tìm tộc còn thiếu. Duyệt theo thứ tự catalog để
		// kết quả TẤT ĐỊNH — hai người chơi hỏi cùng lúc thì được xếp vào cùng
		// một tộc, và tộc đó đầy lên trước khi mở tộc kế tiếp, thay vì rải mỏng
		// mỗi tộc một người.
		for _, name := range c.catalog.KinNames() {
			kin := c.kins[strings.ToLower(name)]
			if kin != nil && c.kinHasRoomLocked(kin) {
				target = kin.spec.Name
				break
			}
		}
	}
	c.mu.Unlock()
	if target == "" {
		return "", fmt.Errorf("organization: không còn tộc nào trống chỗ")
	}
	if err := c.RequestManualKinInvite(target, playerID, roleName, requestedBy); err != nil {
		return "", err
	}
	return target, nil
}

// kinHasRoomLocked cho biết tộc này còn chỗ nhận người ngoài. Người gọi giữ khoá.
//
// Đo bằng roster THẬT của server, không bằng sổ cấu hình: danh sách cấu hình nói
// tộc NÊN có ai, còn roster nói tộc ĐANG có bao nhiêu người — và trần chỗ ngồi là
// của server.
func (c *Coordinator) kinHasRoomLocked(kin *kinRuntime) bool {
	leader := c.roleSnapshot(kin.spec.LeaderName)
	if leader == nil || !leader.online || leader.snapshot.Kin.KinID == 0 {
		return false
	}
	roster := leader.snapshot.KinRoster
	if roster == nil || roster.KinID != leader.snapshot.Kin.KinID {
		// Chưa biết roster thì KHÔNG đoán là còn chỗ: mời vào một tộc đã đầy chỉ
		// tạo ra một gói bị server từ chối.
		return false
	}
	return roster.Occupancy() < c.config.ServerKinCap
}

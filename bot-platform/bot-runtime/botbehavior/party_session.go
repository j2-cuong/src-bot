package botbehavior

// ==================================================================================
// PARTY FLOW SESSION — tầng luồng hoạt động theo TỪNG TỔ ĐỘI (PT).
//
// Nguyên tắc vận hành chốt 2026-09-05: các luồng (aura, follow, PK team, quét,
// tự vệ, buff...) là SESSION CỦA TỪNG PT — PT nào đang làm sự kiện gì thì PT đó
// TỰ kích hoạt bộ luồng của sự kiện đó, độc lập với các PT khác. Một PT đang
// Tống Kim, một PT đang săn boss, một PT đang train là BA session song song,
// không có nút "bật một phát cho cả fleet".
//
// Định danh PT: TeamNumber trong bảng tài khoản (cột PT) — ổn định qua mọi lần
// đăng nhập, mọi shard. PT không cấu hình (solo) chạy session key 0.
//
// Ranh giới an toàn (chống xung đột với state machine cũ):
//   - Session KHÔNG tự lái nhân vật. Nó chỉ (1) chọn plan cho PT, (2) mở các
//     CỔNG chính sách mà code cũ đang hỏi (flowTeleportAllowed,
//     SetMountedCombatAllowed...), (3) GHI LOG mọi action theo party.
//   - Lái vẫn thuộc về các FSM sẵn có: organization/team_fsm (lập PT, mời),
//     Follower (bám leader), selfDefenseController (tự vệ), phase6 (quét/đánh),
//     phase6 buff (buff thời hạn), scheduler (lease, ưu tiên).
//   - Luồng "giải tán PT" là NGOẠI LỆ duy nhất tự gửi gói (gsteam.BuildLeave)
//     vì không FSM nào sở hữu việc "cả team tự rời" — và nó tự giới hạn: chỉ
//     chạy khi session đang ở sự kiện CẤM PT, có throttle, có xác nhận qua
//     TEAM state, có log từng thành viên.
// ==================================================================================

import (
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gsactivity"
	"kiemthe/bot-platform/bot-runtime/gsteam"
)

// partyFlowID là một LUỔNG có thể gắn vào session của một PT.
type partyFlowID string

const (
	// partyFlowAura: sau khi cộng điểm xong 100% bật, không tắt; tẩy điểm lên
	// cấp cộng lại là bật luôn. Base đã ổn định: TaskIDFutureAuraSelect.
	partyFlowAura partyFlowID = "aura"
	// partyFlowFollow: PT giữ nguyên đội hình, 100% bám sau leader CỦA CHÍNH
	// PT NÀY. Chỉ leader PT phát lệnh (di chuyển/tập kết), thành viên PT nghe
	// lệnh. Base: organization team FSM + Follower.
	partyFlowFollow partyFlowID = "follow_leader"
	// partyFlowDissolve: giải tán PT NÀY = toàn bộ thành viên PT tự rời (không
	// phải leader thoát trước cho key tự chuyển). Dùng khi sự kiện cấm PT.
	partyFlowDissolve partyFlowID = "dissolve_party"
	// partyFlowScan: quét đối thủ trong phạm vi (NPC + người chơi PK được):
	// thấy là đánh NGAY không delay; 5 đòn không mất máu → chuyển mục tiêu.
	// Base: gscombat target selection + phase6 witness.
	partyFlowScan partyFlowID = "scan_enemies"
	// partyFlowPKTeam: cả PT ưu tiên mục tiêu leader PT đang nhắm.
	partyFlowPKTeam partyFlowID = "pk_team"
	// partyFlowPKSingle: từng thành viên PK mục tiêu riêng mình quét được.
	partyFlowPKSingle partyFlowID = "pk_single"
	// partyFlowSelfDefense: bị đánh là tự vệ + kêu cả PT đánh lại. Base đã ổn
	// định: selfDefenseController.
	partyFlowSelfDefense partyFlowID = "self_defense"
	// partyFlowTimedBuff: buff có thời hạn — buff lại khi HẾT hạn, không theo
	// hồi chiêu. Base đã ổn định: phase6 buff.
	partyFlowTimedBuff partyFlowID = "timed_buff"
)

// partyTravelPolicy là luật di chuyển của session. Đối chiếu 1:1 với cột
// allow_* trong bảng activity_schedule (DB).
type partyTravelPolicy struct {
	AllowQiankun     bool
	AllowTeleport    bool
	AllowCarriage    bool
	AllowMount       bool
	AllowMountCombat bool
}

// idlePartyPolicy là chính sách ngoài sự kiện: thoáng tối đa.
func idlePartyPolicy() partyTravelPolicy {
	return partyTravelPolicy{AllowQiankun: true, AllowTeleport: true, AllowCarriage: true,
		AllowMount: true, AllowMountCombat: true}
}

// partyFlowPlan là bộ luồng + luật của một session PT tại một thời điểm.
type partyFlowPlan struct {
	Activity      string // rỗng = ngoài sự kiện (train/idle)
	OccurrenceID  string
	Flows         []partyFlowID
	Travel        partyTravelPolicy
	PartyRequired bool
	// Source: db_traffic_active | db_traffic_imminent | director | idle.
	Source string
	Notes  string
}

// idlePartyPlan: luồng đi train theo mục 5.4 — chỉ áp dụng CHO TỪNG PT đang
// rảnh, không đụng các PT đang sự kiện.
func idlePartyPlan() partyFlowPlan {
	return partyFlowPlan{
		Activity: "",
		Flows: []partyFlowID{partyFlowAura, partyFlowFollow, partyFlowPKSingle,
			partyFlowSelfDefense, partyFlowScan, partyFlowTimedBuff},
		Travel:        idlePartyPolicy(),
		PartyRequired: false,
		Source:        "idle",
		Notes:         "train/idle: aura+follow+pk_single+self_defense+scan+timed_buff",
	}
}

// partyPlanForActivity: bộ luồng chuẩn theo mục 5 của yêu cầu vận hành.
func partyPlanForActivity(activity gsactivity.ActivityID) (partyFlowPlan, bool) {
	switch activity {
	case gsactivity.ActivityTongKim:
		return partyFlowPlan{
			Activity:      string(gsactivity.ActivityTongKim),
			Flows:         []partyFlowID{partyFlowAura, partyFlowFollow, partyFlowPKTeam, partyFlowScan, partyFlowTimedBuff},
			Travel:        partyTravelPolicy{AllowMount: true, AllowMountCombat: true},
			PartyRequired: true,
			Source:        "plan_table",
			Notes: "tong_kim: aura+follow+pk_team+scan+timed_buff; không phù nào; " +
				"chạy bộ/ngựa, đánh trên ngựa theo bốn hệ đã chốt",
		}, true
	case gsactivity.ActivityWorldBoss, gsactivity.ActivityWorldBoss55,
		gsactivity.ActivityWorldBoss75, gsactivity.ActivityWorldBoss95:
		return partyFlowPlan{
			Activity:      string(gsactivity.ActivityWorldBoss),
			Flows:         []partyFlowID{partyFlowAura, partyFlowFollow, partyFlowPKTeam, partyFlowScan, partyFlowTimedBuff},
			Travel:        partyTravelPolicy{AllowQiankun: true, AllowMount: true, AllowMountCombat: true},
			PartyRequired: true,
			Source:        "plan_table",
			Notes: "world_boss: aura+follow+pk_team+scan+timed_buff; càn khôn phù lên " +
				"cùng leader; đi tới boss không PK; tới nơi ưu tiên người rồi boss",
		}, true
	case gsactivity.ActivityBachHoDuong:
		return partyFlowPlan{
			Activity:      string(gsactivity.ActivityBachHoDuong),
			Flows:         []partyFlowID{partyFlowAura, partyFlowFollow, partyFlowPKTeam, partyFlowScan, partyFlowTimedBuff},
			Travel:        partyTravelPolicy{AllowCarriage: true, AllowMount: true, AllowMountCombat: true},
			PartyRequired: true,
			Source:        "plan_table",
			Notes: "bhd: aura+follow+pk_team+scan+timed_buff; cấm truyền tống/càn khôn; " +
				"chỉ xa phu về thôn (map nhà trong data tài khoản)",
		}, true
	default:
		return partyFlowPlan{}, false
	}
}

// partyPlanFromTraffic: dựng plan từ dữ liệu DB của CHÍNH hoạt động đó.
// `active` chỉ để ghi nguồn; luật như nhau cho đang chạy và sắp tới.
func partyPlanFromTraffic(entry activityTrafficEntry, active bool) (partyFlowPlan, bool) {
	plan, ok := partyPlanForActivity(gsactivity.ActivityID(entry.Activity))
	if !ok {
		return partyFlowPlan{}, false
	}
	plan.OccurrenceID = entry.OccurrenceID
	// [FIX_FLOW_PARTY_REQUIRED 2026-09-05] Đây là thuộc tính của occurrence
	// trong DB, không được giữ giá trị mặc định của catalogue. Nếu bỏ qua,
	// các sự kiện không PT tương lai sẽ không bao giờ đi qua luồng giải tán.
	plan.PartyRequired = entry.PartyRequired
	plan.Travel = partyTravelPolicy{
		AllowQiankun:     entry.AllowQiankun,
		AllowTeleport:    entry.AllowTeleport,
		AllowCarriage:    entry.AllowCarriage,
		AllowMount:       entry.AllowMount,
		AllowMountCombat: entry.AllowMountCombat,
	}
	// [FLOW_MOUNT_POLICY 2026-09-09] Chốt mới thay mask cũ của lịch:
	// event không phủ quyết bốn hệ cưỡi ngựa; vẫn kiểm HorseLimit của chiêu.
	if plan.Activity == string(gsactivity.ActivityTongKim) || plan.Activity == string(gsactivity.ActivityBachHoDuong) {
		plan.Travel.AllowMount = true
		plan.Travel.AllowMountCombat = true
	}
	if active {
		plan.Source = "db_traffic_active"
	} else {
		plan.Source = "db_traffic_imminent"
	}
	return plan, true
}

// ActivityTravelRule là luật di chuyển xuất khẩu cho loginprobe import DB.
type ActivityTravelRule struct {
	PartyRequired    bool
	AllowQiankun     bool
	AllowTeleport    bool
	AllowCarriage    bool
	AllowMount       bool
	AllowMountCombat bool
	TravelMode       string
}

// DefaultActivityTravelRules: luật mặc định khi import activity-schedule.json
// vào bảng activity_schedule. DB là nguồn chính sau khi import.
func DefaultActivityTravelRules(activity string) ActivityTravelRule {
	if plan, ok := partyPlanForActivity(gsactivity.ActivityID(activity)); ok {
		return ActivityTravelRule{
			PartyRequired:    plan.PartyRequired,
			AllowQiankun:     plan.Travel.AllowQiankun,
			AllowTeleport:    plan.Travel.AllowTeleport,
			AllowCarriage:    plan.Travel.AllowCarriage,
			AllowMount:       plan.Travel.AllowMount,
			AllowMountCombat: plan.Travel.AllowMountCombat,
			TravelMode:       partyTravelModeLabel(plan.Travel),
		}
	}
	return ActivityTravelRule{
		PartyRequired: true, AllowQiankun: true, AllowTeleport: true,
		AllowCarriage: true, AllowMount: true, AllowMountCombat: true,
		TravelMode: "mixed",
	}
}

func partyTravelModeLabel(policy partyTravelPolicy) string {
	switch {
	case !policy.AllowQiankun && !policy.AllowTeleport && !policy.AllowCarriage &&
		policy.AllowMount && !policy.AllowMountCombat:
		return "onfoot_or_mount_no_combat"
	case policy.AllowQiankun && !policy.AllowTeleport && !policy.AllowCarriage:
		return "qiankun"
	case policy.AllowCarriage && !policy.AllowQiankun && !policy.AllowTeleport:
		return "carriage_only"
	case !policy.AllowQiankun && !policy.AllowTeleport && !policy.AllowCarriage &&
		!policy.AllowMount:
		return "onfoot"
	default:
		return "mixed"
	}
}

// ---------- Registry session per-PT (toàn tiến trình) ----------

type partySession struct {
	TeamNumber   uint16
	LeaderRole   string   // leader quan sát được gần nhất của PT NÀY
	LiveMembers  []string // roster PT quan sát gần nhất
	Writer       string   // role ghi session lần cuối
	Activity     string
	OccurrenceID string
	Plan         partyFlowPlan
	OpenedAt     time.Time
	UpdatedAt    time.Time
	// RosterOwner là role DUY NHẤT được ghi LiveMembers/LeaderRole của session
	// này. Xem partySessionClaimRosterLocked.
	RosterOwner   string
	RosterOwnerAt time.Time
	// Bộ đếm debug của session (cộng dồn bởi các thành viên).
	MembershipChanges int
	DissolveSents     int
	Dissolved         int
}

type partySessionRegistry struct {
	mu     sync.RWMutex
	byTeam map[uint16]*partySession
}

var partySessions partySessionRegistry

func init() {
	partySessions.byTeam = make(map[uint16]*partySession)
}

// partySessionIdleTTL: session PT không có ai cập nhật trong khoảng này thì
// đóng (mọi bot của PT offline / chuyển việc).
const partySessionIdleTTL = 20 * time.Minute

// partySessionPruneInterval: quét dọn session quá hạn là việc rẻ nhưng không
// cần thiết mỗi nhịp × 300 bot; quét một lần mỗi khoảng này là đủ với TTL 20
// phút. [FLOW_SESSION_PRUNE_THROTTLE 2026-09-05]
const partySessionPruneInterval = 30 * time.Second

var partySessionLastPrune time.Time

// upsertPartySession tạo/cập nhật session của một PT.
//
// Trả về (session, mở mới?, roster trước đó, writer này có sở hữu roster
// không). Chỉ chủ roster mới được so sánh/ghi nhật ký vào-rời — xem
// partySessionClaimRosterLocked.
func upsertPartySession(team uint16, leader string, members []string,
	activity, occurrence string, plan partyFlowPlan, writer string, now time.Time) (*partySession, bool, []string, bool) {
	partySessions.mu.Lock()
	defer partySessions.mu.Unlock()
	session, ok := partySessions.byTeam[team]
	opened := false
	previousMembers := []string(nil)
	if !ok || now.Sub(session.UpdatedAt) > partySessionIdleTTL {
		session = &partySession{TeamNumber: team, OpenedAt: now}
		partySessions.byTeam[team] = session
		opened = true
	}
	session.Writer = writer
	session.Activity = activity
	session.OccurrenceID = occurrence
	session.Plan = plan
	session.UpdatedAt = now

	// [FIX_PARTY_ROSTER_STORM 2026-09-06] Roster của session CHỈ có MỘT người
	// ghi. Trước đây MỌI thành viên PT ghi đè LiveMembers bằng cách nhìn của
	// riêng mình, mà các cách nhìn đó lệch nhau từng nhịp — một bot chưa đồng bộ
	// TEAM state ghi roster rỗng, bot kế ghi lại đủ 5 người, và cứ thế.
	//
	// Đo trên log 06/09/2026: 173.828 dòng FLOW_PARTY_MEMBER_JOINED và 173.625
	// dòng FLOW_PARTY_MEMBER_LEFT — 47% TOÀN BỘ log của hạm đội. Riêng PT 9 có
	// 48 bot cùng ghi, trong đó p13620-s000115 ghi size=0 cả 1.289 lần trong
	// một cửa sổ 60 giây, còn p13620-s000110 ghi size=5 320 lần trong cùng cửa
	// sổ; bộ đếm `changes` chạy tới 82.695. Đây đúng là "một dòng log × 300 bot
	// = lụt" mà claude.md §3 cấm, và nó còn ngốn CPU của mọi nhịp Tick.
	//
	// Roster phía SERVER thì ổn định: 505 TEAM_MEMBER_ADDED, 169 TEAM_JOINED và
	// 0 TEAM_MEMBER_REMOVED/TEAM_LEFT trong cùng quãng. Nghĩa là dao động nằm
	// trọn ở tầng session dùng chung, không phải ở đội thật.
	ownsRoster := partySessionClaimRosterLocked(session, writer, leader, members, now)
	if ownsRoster {
		if !opened {
			previousMembers = append(previousMembers, session.LiveMembers...)
		}
		session.LeaderRole = leader
		session.LiveMembers = append(session.LiveMembers[:0], members...)
		session.RosterOwner = writer
		session.RosterOwnerAt = now
	}

	// Dọn session của các PT khác đã quá hạn — tiết chế theo thời gian, không
	// quét map mỗi nhịp của từng bot.
	if now.Sub(partySessionLastPrune) >= partySessionPruneInterval {
		partySessionLastPrune = now
		for key, stale := range partySessions.byTeam {
			if now.Sub(stale.UpdatedAt) > partySessionIdleTTL {
				delete(partySessions.byTeam, key)
			}
		}
	}
	return session, opened, previousMembers, ownsRoster
}

// partySessionRosterOwnerTTL là hạn im lặng của chủ roster. Chủ rớt mạng hoặc
// đổi GameServer thì sau hạn này người còn nói được phép nhận quyền, nếu không
// session sẽ đông cứng ở roster của một nhân vật đã biến mất.
const partySessionRosterOwnerTTL = 30 * time.Second

// partySessionClaimRosterLocked trả lời: writer NÀY có được ghi roster của
// session không? Người gọi phải đang giữ partySessions.mu.
//
// Luật, theo đúng thứ tự:
//  1. Đội trưởng PT luôn thắng — nó là nguồn DUY NHẤT nhìn thấy roster đầy đủ.
//  2. Chủ hiện tại giữ quyền, trừ khi chính nó đã rời đội (roster rỗng) thì nó
//     NHẢ quyền thay vì xoá trắng roster của cả PT.
//  3. Không có chủ, hoặc chủ im quá partySessionRosterOwnerTTL, thì người có
//     roster THẬT được nhận quyền.
//  4. Roster rỗng KHÔNG BAO GIỜ giành được quyền. Đây là vế chặn đúng con
//     p13620-s000115 của PT 9: nó báo size=0 suốt phiên và một mình sinh ra
//     41.136 dòng FLOW_PARTY_MEMBER_*.
func partySessionClaimRosterLocked(session *partySession, writer, leader string,
	members []string, now time.Time) bool {

	if session == nil || strings.TrimSpace(writer) == "" {
		return false
	}
	isLeader := leader != "" && strings.EqualFold(leader, writer)
	switch {
	case session.RosterOwner == "":
	case strings.EqualFold(session.RosterOwner, writer):
		if len(members) == 0 {
			session.RosterOwner = ""
			session.RosterOwnerAt = time.Time{}
			return false
		}
		return true
	case isLeader:
	case now.Sub(session.RosterOwnerAt) > partySessionRosterOwnerTTL:
	default:
		return false
	}
	return len(members) != 0
}

// PartySessionSnapshot trả về bản sao session của một PT (debug/API).
func PartySessionSnapshot(team uint16) (partySession, bool) {
	partySessions.mu.RLock()
	defer partySessions.mu.RUnlock()
	session, ok := partySessions.byTeam[team]
	if !ok {
		return partySession{}, false
	}
	copy := *session
	copy.LiveMembers = append([]string(nil), session.LiveMembers...)
	return copy, true
}

// ---------- Tick per-bot: nuôi session của PT mình ----------

// partySessionTick chạy mỗi nhịp từ Bot.Tick: bot NÀY đại diện PT CỦA NÓ cập
// nhật session, log các chuyển đổi, và chạy luồng giải tán nếu sự kiện cấm PT.
func (b *Bot) partySessionTick(snapshot ServerSnapshot, now time.Time) {
	if b == nil {
		return
	}
	team := b.config.TeamNumber

	// 1) Chọn activity + plan cho PT này (nguồn: DB traffic → director → idle).
	//
	// [PER-PARTY 2026-09-05][SUA_THEO_VAN_HANH] LUẬT THAM GIA: đến giờ sự kiện
	// thì TOÀN BỘ PT online PHẢI tham gia — KHÔNG có PT nào được đi train trong
	// giờ Tống Kim. Ngoại lệ DUY NHẤT: PT chưa hoàn thành info theo bước 3
	// (onboarding/progression còn dở — chưa nhập môn, chưa đủ đồ, chưa xong hồ
	// sơ). Đây là logic GẮN KÈM các luồng PT/PK và đi liền sự kiện: event plan
	// phủ lên mọi PT đủ điều kiện, PT thiếu info được miễn và tiếp tục hoàn
	// thiện hồ sơ.
	activity, occurrence := "", ""
	plan := idlePartyPlan()
	eligible, exemptReason := b.partyEventEligible(now)
	if entry, active := ActivityTrafficActive(now); active {
		if fromDB, ok := partyPlanFromTraffic(entry, true); ok {
			if eligible {
				plan, activity, occurrence = fromDB, entry.Activity, entry.OccurrenceID
			} else {
				b.flowLogEventExempt(now, entry.Activity, "active", exemptReason)
			}
		}
	} else if entry, imminent := ActivityTrafficImminent(now, activityNearWindow); imminent {
		// ARM SỚM cho MỌI PT đủ điều kiện: hủy phù/hạ ngựa kịp trước giờ G.
		if fromDB, ok := partyPlanFromTraffic(entry, false); ok {
			if eligible {
				plan, activity, occurrence = fromDB, entry.Activity, entry.OccurrenceID
			} else {
				b.flowLogEventExempt(now, entry.Activity, "imminent", exemptReason)
			}
		}
	}
	if activity == "" && b.activityDirector != nil {
		state := b.activityDirector.Snapshot()
		if state.Activity != gsactivity.ActivityNone && activityPhaseInEvent(state.Phase) {
			if fromDirector, ok := partyPlanForActivity(state.Activity); ok {
				plan = fromDirector
				plan.OccurrenceID = state.Candidate.OccurrenceID
				plan.Source = "director"
				activity = string(state.Activity)
				occurrence = plan.OccurrenceID
			}
		}
	}

	// 2) Leader + roster TRỰC TIẾP của PT này (bằng chứng TEAM state).
	leader := b.partyLeaderName()
	members := []string{}
	if b.team != nil {
		members = b.team.MemberNames()
	}

	// Áp plan lên cache bot TRƯỚC để mọi log (kể cả dissolve) có bối cảnh.
	previous := b.flowPlan
	b.flowPlan = plan
	b.flowPlanAt = now
	b.flowPartyLeader = leader
	if previous.planLabel() != plan.planLabel() || previous.Source != plan.Source {
		// Đổi hoạt động HOẶC đổi nguồn (imminent sang active): log để biết
		// chính xác lúc PT bước vào giờ G.
		b.flowLogAt(now, "FLOW_PLAN_SWITCH",
			"from", previous.planLabel(), "to", plan.planLabel(),
			"flows", plan.flowList(), "travel", plan.travelLabel(),
			"source", plan.Source, "party_required", plan.PartyRequired, "notes", plan.Notes)
	}

	// Luồng giải tán PT chạy cho cả solo-keyed bot (có thể đang ở trong một
	// team trực tiếp dù không cấu hình PT).
	b.partyDissolveTick(snapshot, plan, now)

	// 3) Solo (không cấu hình PT, TeamNumber=0) thì KHÔNG dùng registry chung:
	// plan cục bộ là đủ, tránh các bot solo ghi đè session của nhau.
	if team == 0 {
		return
	}

	// 4) Upsert session PT + log vòng đời.
	session, opened, previousMembers, ownsRoster := upsertPartySession(
		team, leader, members, activity, occurrence, plan, b.role, now)
	if opened {
		b.flowLogAt(now, "PARTY_SESSION_OPEN",
			"leader", leader, "members", strings.Join(members, ","),
			"activity", activity, "occurrence", occurrence,
			"flows", plan.flowList(), "travel", plan.travelLabel(), "source", plan.Source)
	}

	// 5) Log thay đổi roster PT (vào/rời) — evidence-based từ TEAM state.
	//
	// [FIX_PARTY_ROSTER_STORM 2026-09-06] CHỈ chủ roster được so sánh. Bot không
	// sở hữu roster mà vẫn vào đây thì previousMembers rỗng và cả danh sách của
	// nó bị ghi là JOINED — đúng cơn lụt log mà bản sửa này dẹp, chỉ đổi chỗ.
	if ownsRoster {
		b.notePartyMembership(session, previousMembers, members, now)
	}
}

// partyEventEligible trả lời: PT này có ĐỦ ĐIỀU KIỆN tham gia sự kiện không?
//
// LUẬT VẬN HÀNH: đến giờ sự kiện mọi PT online phải tham gia, trừ PT chưa
// hoàn thành info (bước 3 của trình tự online). "Chưa hoàn thành info" được
// đo bằng ĐÚNG state machine cũ, không chế tín hiệu mới:
//   - onboarding FSM còn đang giữ nhân vật (chưa nhập môn/mặc đồ/xong hồ sơ)
//     → onboardingProgressionBlocked() == true;
//   - tiến độ personal-work của progression wave chưa tới mốc Youlong
//     (progressionWavePersonalWorkSettled() == false — cùng mốc mà
//     activity_readiness dùng để chặn claim sự kiện từ trước).
//
// PT được miễn thì giữ plan train/idle và TIẾP TỤC hoàn thiện hồ sơ; PT đủ
// điều kiện nhận event plan (follow + pk_team + scan + timed_buff + aura,
// kèm luật di chuyển của sự kiện) — việc báo danh/di chuyển ra trận do
// readiness và controller sự kiện sẵn có điều khiển.
func (b *Bot) partyEventEligible(now time.Time) (bool, string) {
	if b == nil {
		return false, "bot_nil"
	}
	if b.onboardingProgressionBlocked() {
		phase := "unknown"
		if b.onboarder != nil {
			phase = b.onboarder.Phase()
		}
		return false, "onboarding_active:" + phase
	}
	if !b.progressionWavePersonalWorkSettled() {
		return false, "profile_work_pending:" + b.progressionWaveStage.String()
	}
	// [FIX_EVENT_ELIGIBLE_DAILY_INFO 2026-09-06] HỒ SƠ NGÀY PHẢI XONG HẲN, không
	// phải "đã bước tới mắt xích cuối".
	//
	// Yêu cầu vận hành: "chưa hoàn thành info ngày thì đừng vào PT nữa — phải đi
	// Du Long, cường hóa đồ, đổi phi phong xong mới đi". Hai vế dưới đây đo đúng
	// hai việc đó bằng state machine sẵn có, không chế tín hiệu mới:
	//
	//   - progressionWaveComplete: làn sóng đã đi hết mantle_first → book →
	//     formation → craft_equip → forge → mantle_second → youlong. Mốc
	//     progressionWavePersonalWorkSettled cũ chỉ đòi ">= youlong", tức nhân
	//     vật VỪA BƯỚC VÀO Du Long đã được tính là xong việc riêng và bị kéo
	//     thẳng vào sự kiện;
	//   - hourlyChainBlocked: chuỗi bất biến mục 16 (Du Long → check hành trang
	//     → cường hóa) phải đang MỞ. Đây là thước đo duy nhất biết cường hóa và
	//     đổi phi phong đã tới lượt hay chưa.
	//
	// Bằng chứng phiên 22:43–23:20 ngày 06/09/2026: 0 dòng FLOW_EVENT_EXEMPT
	// trên toàn bộ log, 36/36 nhân vật nhảy vào tong_kim/late lúc 23:00:02 trong
	// khi 0 nhân vật có trận pháp và 5 nhân vật của PT2 vẫn kẹt
	// `youlong_day_pending`. Không PT nào lẽ ra đủ điều kiện.
	if b.progressionWaveStage < progressionWaveComplete {
		return false, "daily_info_pending:" + b.progressionWaveStage.String()
	}
	if reason := b.hourlyChainBlocked(now); reason != "" {
		return false, "hourly_chain_pending:" + reason
	}
	return true, ""
}

// flowLogEventExempt ghi lý do PT được MIỄN khỏi sự kiện (throttle 60s để log
// vẫn nhìn được nguyên nhân mà không triệt tiêu dòng khác).
func (b *Bot) flowLogEventExempt(now time.Time, activity, windowKind, reason string) {
	if !b.flowEventExemptLogAt.IsZero() && now.Sub(b.flowEventExemptLogAt) < time.Minute {
		return
	}
	b.flowEventExemptLogAt = now
	b.flowLogAt(now, "FLOW_EVENT_EXEMPT",
		"exempt_activity", activity, "window", windowKind, "reason", reason)
}

// partyLeaderName trả về tên leader trực tiếp của PT này (rỗng nếu chưa biết).
func (b *Bot) partyLeaderName() string {
	if b == nil || b.team == nil || !b.team.InTeam() {
		return ""
	}
	leaderID := b.team.LeaderID()
	if leaderID == 0 {
		return ""
	}
	for _, member := range b.team.Members() {
		if member.PlayerID == leaderID && member.Name != "" {
			return member.Name
		}
	}
	// Fallback: LeaderMapID mang tên leader khi server báo map của leader.
	if _, name, known := b.team.LeaderMapID(); known && name != "" {
		return name
	}
	return ""
}

// notePartyMembership so roster trực tiếp với session và log từng thay đổi.
func (b *Bot) notePartyMembership(session *partySession, previousMembers, members []string, now time.Time) {
	if b == nil || session == nil {
		return
	}
	team := session.TeamNumber
	previous := map[string]struct{}{}
	for _, name := range previousMembers {
		previous[name] = struct{}{}
	}
	current := map[string]struct{}{}
	for _, name := range members {
		current[name] = struct{}{}
	}
	for _, name := range members {
		if _, seen := previous[name]; !seen && name != "" {
			changes := partySessions.incrementMembershipChange(team)
			b.flowLogAt(now, "FLOW_PARTY_MEMBER_JOINED", "member", name,
				"size", len(members), "changes", changes)
		}
	}
	for _, name := range previousMembers {
		if _, still := current[name]; !still && name != "" {
			changes := partySessions.incrementMembershipChange(team)
			b.flowLogAt(now, "FLOW_PARTY_MEMBER_LEFT", "member", name,
				"size", len(members), "changes", changes)
		}
	}
}

// ---------- Luồng giải tán PT (per-PT) ----------

// partyDissolveTick: khi session PT đang ở sự kiện CẤM PT (PartyRequired=false
// VÀ đang có activity), TOÀN BỘ thành viên PT phải tự rời đội. Thành viên
// thường rời trước; leader rời CUỐI (để key không tự chuyển sang ai đó trước
// khi mọi người đã ra). Mỗi bot tự chịu phần của mình — không cần ai ra lệnh.
func (b *Bot) partyDissolveTick(snapshot ServerSnapshot, plan partyFlowPlan, now time.Time) {
	// [FIX_DISSOLVE_RECOVERY_GUARD 2026-09-05] Khi session recovery / checkpoint
	// phase8 đang giữ bot (đang chờ bằng chứng login/map), LUỒN KHÔNG có ai được
	// gửi gói ngoài cuộc — kể cả gói rời đội. Đây là ranh giới "một chủ tại một
	// thời điểm": recovery là chủ, dissolve chờ nhịp sau.
	if b.sessionRecoveryReason != "" || b.phase8CheckpointPendingSet {
		return
	}
	should := plan.Activity != "" && !plan.PartyRequired
	if !should {
		// Điều kiện giải tán tắt: nếu còn nợ request thì huỷ có log.
		if !b.flowDissolveRequestAt.IsZero() {
			b.flowLogAt(now, "FLOW_PARTY_DISSOLVE_CANCEL",
				"reason", "condition_gone", "activity", plan.Activity,
				"party_required", plan.PartyRequired)
			b.flowDissolveRequestAt = time.Time{}
			b.flowDissolveAttempts = 0
			b.flowDissolvedForActivity = ""
		}
		return
	}
	if b.team == nil || !b.team.InTeam() {
		// Không còn đội: nếu từng có request thì xác nhận đã giải xong.
		if !b.flowDissolveRequestAt.IsZero() {
			b.flowDissolveRequestAt = time.Time{}
			b.flowDissolveAttempts = 0
			b.flowDissolvedForActivity = plan.Activity
			partySessions.incrementDissolved(b.config.TeamNumber)
			b.flowLogAt(now, "FLOW_PARTY_DISSOLVED", "reason", "not_in_team",
				"attempts", 0, "activity", plan.Activity)
		}
		return
	}
	if b.flowDissolvedForActivity == plan.Activity {
		return // đã rời đội cho sự kiện này rồi, không lặp.
	}
	if b.flowDissolveRequestAt.IsZero() {
		b.flowDissolveRequestAt = now
		b.flowDissolveAttempts = 0
		b.flowLogAt(now, "FLOW_PARTY_DISSOLVE_START",
			"activity", plan.Activity, "source", plan.Source,
			"self_is_leader", b.selfIsTeamLeader(),
			"members", strings.Join(b.team.MemberNames(), ","))
	}
	// Leader chờ tới khi mình là người cuối (đúng nguyên tắc của đề bài).
	if b.selfIsTeamLeader() && len(b.team.MemberNames()) > 1 {
		return // log nhịp chờ tiết chế ở dưới.
	}
	if now.Before(b.flowDissolveNextAt) {
		return
	}
	if b.flowDissolveAttempts >= partyDissolveMaxAttempts {
		if b.flowDissolveStuckLogged.Before(now.Add(-time.Minute)) {
			b.flowDissolveStuckLogged = now
			b.flowLogAt(now, "FLOW_PARTY_DISSOLVE_STUCK",
				"attempts", b.flowDissolveAttempts,
				"in_team", b.team.InTeam(), "members", strings.Join(b.team.MemberNames(), ","))
		}
		return
	}
	if b.send == nil {
		return
	}
	if err := b.send.Send(gsteam.BuildLeave()); err != nil {
		b.flowDissolveNextAt = now.Add(partyDissolveRetryGap)
		b.flowLogAt(now, "FLOW_PARTY_DISSOLVE_SEND_FAIL",
			"attempt", b.flowDissolveAttempts+1, "error", err.Error())
		return
	}
	b.flowDissolveAttempts++
	b.flowDissolveLastSentAt = now
	b.flowDissolveNextAt = now.Add(partyDissolveRetryGap)
	partySessions.incrementDissolveSent(b.config.TeamNumber)
	b.flowLogAt(now, "FLOW_PARTY_DISSOLVE_SENT",
		"attempt", b.flowDissolveAttempts, "packet", "C2S_APPLY_LEAVE_TEAM",
		"self_is_leader", b.selfIsTeamLeader())
}

// partyDissolveConfirmed được gọi khi TEAM state xác nhận bot đã rời đội sau
// khi có request giải tán (từ partySessionTick qua nhánh InTeam()==false, hoặc
// từ onLeave). Đặt ở partySessionTick: nhánh "not_in_team" đã log
// FLOW_PARTY_DISSOLVED và đánh dấu theo activity.
const (
	partyDissolveMaxAttempts = 12
	partyDissolveRetryGap    = 5 * time.Second
)

// Các bộ đếm debug được cập nhật qua lock; không trả con trỏ nội bộ cho
// goroutine khác vì session được nhiều bot trong cùng PT chạm đồng thời.
func (s *partySessionRegistry) incrementDissolved(team uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.byTeam[team]; session != nil {
		session.Dissolved++
	}
}

func (s *partySessionRegistry) incrementDissolveSent(team uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.byTeam[team]; session != nil {
		session.DissolveSents++
	}
}

func (s *partySessionRegistry) incrementMembershipChange(team uint16) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session := s.byTeam[team]; session != nil {
		session.MembershipChanges++
		return session.MembershipChanges
	}
	return 0
}

// ---------- Gates mà code cũ hỏi (chính sách per-PT) ----------

// currentFlowPlan trả về plan session hiện thời của PT; trước nhịp đầu dùng
// plan idle để không tự khoá mình.
func (b *Bot) currentFlowPlan() partyFlowPlan {
	if b == nil || b.flowPlanAt.IsZero() {
		return idlePartyPlan()
	}
	return b.flowPlan
}

// flowTeleportAllowed: Truyền tống/Càn khôn tới leader có được phép theo plan
// PT không (Tống Kim cấm, BHD cấm).
func (b *Bot) flowTeleportAllowed() bool {
	plan := b.currentFlowPlan()
	return plan.Travel.AllowQiankun || plan.Travel.AllowTeleport
}

// flowQiankunAllowed: Càn Khôn Phù (xin/prefetch).
func (b *Bot) flowQiankunAllowed() bool {
	return b.currentFlowPlan().Travel.AllowQiankun
}

// flowCarriageAllowed: Xa Phu (BHD về thôn).
func (b *Bot) flowCarriageAllowed() bool {
	return b.currentFlowPlan().Travel.AllowCarriage
}

// flowHas: session PT có gắn một luồng không.
func (b *Bot) flowHas(flow partyFlowID) bool {
	for _, candidate := range b.currentFlowPlan().Flows {
		if candidate == flow {
			return true
		}
	}
	return false
}

func (plan partyFlowPlan) planLabel() string {
	if plan.Activity == "" {
		return "train_idle"
	}
	return strings.ToLower(plan.Activity) + "/" + plan.OccurrenceID
}

func (plan partyFlowPlan) flowList() string {
	names := make([]string, 0, len(plan.Flows))
	for _, flow := range plan.Flows {
		names = append(names, string(flow))
	}
	return strings.Join(names, ",")
}

func (plan partyFlowPlan) travelLabel() string {
	return partyTravelModeLabel(plan.Travel)
}

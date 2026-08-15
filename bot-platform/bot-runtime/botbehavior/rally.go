package botbehavior

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Tập kết PK — Hán Thủy Cổ Độ.
//
// Đây là một CHẾ ĐỘ của fleet, không phải một lệnh gọi đăng nhập: bật lên thì
// mọi phiên ĐANG SỐNG đủ điều kiện tự dịch chuyển sang bản đồ chiến trường,
// tắt đi thì quay về thành. Không phiên nào bị ngắt kết nối — ngắt rồi nối lại
// sẽ xoá sạch tiến độ tổ đội/bang hội mà chính bài test này cần.

// RallyMapHanThuy là map Hán Thủy Cổ Độ, DomainId 14 trong
// setting/domainbattle/domainsetting.txt (FightMap = 88).
const RallyMapHanThuy int32 = 88

// Hình học hai vòng.
//
// Vòng 1 — TẬP KẾT (staging): nơi từng bang phù xuống, cách nhau 2376 MPS.
// Xa hẳn tầm giao tranh, nên trong lúc chùm dịch chuyển còn đang rơi xuống thì
// CHƯA có trận đánh nào. Đây là chỗ quan trọng nhất của thiết kế: chùm
// NewWorld và chùm combat không bao giờ chồng lên nhau.
//
// Vòng 2 — GIAO TRANH (engage): nơi các bang ĐI BỘ tới sau khi tập hợp đủ,
// cách nhau 300 MPS (đối diện 600). Cả sáu bang gặp nhau ở giữa bản đồ.
//
// Đi bộ ~2100 MPS từ vòng 1 vào vòng 2 nên mật độ ở tâm TĂNG DẦN thay vì nhảy
// vọt — khác hẳn việc phù thẳng vào cự ly đánh nhau.
//
// Cả hai vòng đã đối chiếu với dữ liệu vật cản đóng gói của server
// (tools/rallycheck): mọi điểm nằm trên ô đi được, và đường từ vòng 1 vào
// vòng 2 chỉ vướng vài mẫu lẻ mà router tự vòng qua được.
var rallyStagingSpots = map[string]mapdata.Point{
	"ThiênMinh": {X: 58432, Y: 115680},
	"HắcMinh":   {X: 57200, Y: 117712},
	"TrườngVân": {X: 54832, Y: 117758},
	"XíchDiễm":  {X: 53632, Y: 115680},
	"VânMộng":   {X: 54832, Y: 113602},
	"BắcMạc":    {X: 57232, Y: 113602},
}

var rallyEngageSpots = map[string]mapdata.Point{
	"ThiênMinh": {X: 56332, Y: 115680},
	"HắcMinh":   {X: 56182, Y: 115940},
	"TrườngVân": {X: 55882, Y: 115940},
	"XíchDiễm":  {X: 55732, Y: 115680},
	"VânMộng":   {X: 55882, Y: 115420},
	"BắcMạc":    {X: 56182, Y: 115420},
}

// rallyCenter là tâm tranh chấp; bang nào không có trong bảng thì đứng ở đây.
var rallyCenter = mapdata.Point{X: 56032, Y: 115680}

// rallyPhase là giai đoạn của MỘT BANG trong lượt tập kết.
type rallyPhase uint8

const (
	// rallyPhaseStaging: đang phù về điểm tập kết riêng, chưa được đánh nhau.
	rallyPhaseStaging rallyPhase = iota
	// rallyPhaseAdvancing: đã tập hợp đủ, đang đi bộ vào giữa bản đồ.
	rallyPhaseAdvancing
)

func (phase rallyPhase) String() string {
	if phase == rallyPhaseAdvancing {
		return "advancing"
	}
	return "staging"
}

// Mốc thời gian của pha tập hợp.
const (
	// rallyAssembleQuiet là khoảng LẶNG cần thiết trước khi coi là đã tập hợp
	// xong: không có thêm ai tới điểm tập kết trong ngần này thời gian.
	//
	// Dùng "hết người tới" thay vì "đủ N người" vì không biết trước bang có bao
	// nhiêu bot online — số đó đổi theo lệnh gọi PT và theo bot chết/vào lại.
	rallyAssembleQuiet = 15 * time.Second
	// rallyAssembleTimeout là hạn cứng: dù còn người lẻ tẻ tới, quá hạn này là
	// tiến quân, để một bot kẹt ở đâu đó không giữ cả bang đứng chờ mãi.
	rallyAssembleTimeout = 120 * time.Second
	// rallyMinAssembled là số bot tối thiểu của một bang trước khi tiến quân.
	rallyMinAssembled = 2
	// rallyOrgGraceTimeout là thời gian tối đa chờ phần tổ chức ghép PT/bang
	// trước khi CỨ RA TRẬN với bang thay thế.
	//
	// Không có hạn này thì một bot mà Coordinator không bao giờ xếp được vào
	// đâu sẽ đứng trong thành suốt phiên — đúng cái "bỏ qua" mà ta muốn tránh,
	// chỉ khác là nó im lặng hơn. Ra trận không bang vẫn đo được tải; đứng
	// trong thành thì không đo được gì.
	rallyOrgGraceTimeout = 90 * time.Second
	// rallyAdvanceSpread rải thời điểm BẮT ĐẦU đi bộ của từng bot.
	//
	// Cả bang lật sang pha tiến quân trong cùng một nhịp, nên nếu không rải thì
	// 300 bot cùng lúc dựng đường A* trên map 190k ô và cùng bắn lệnh chạy —
	// một chùm di chuyển đồng thời. Mà di chuyển mới là thứ tốn khung GS
	// (hồi quy trên log thật: R²=0,937), nên chùm này đáng ngại đúng như chùm
	// dịch chuyển. Rải đều theo băm tên nhân vật.
	rallyAdvanceSpread = 20 * time.Second
	// Manual guild PK is bounded to one 30-minute occurrence.
	rallyCombatLimit = 30 * time.Minute
)

// rallySpreadRadius là bán kính rải quanh điểm tập kết của bang. Sáu người một
// PT đứng chồng lên một điểm thì server phải giải va chạm mỗi khung; rải ra
// cũng làm trận đánh trông giống người thật hơn.
const rallySpreadRadius = 220.0

// rallyPriorityTTL là hạn của một yêu cầu "ghép PT/bang gấp". Hết hạn thì phần
// tổ chức quay lại thứ tự thường — một lần tập kết cũ không giữ ưu tiên mãi.
const rallyPriorityTTL = 30 * time.Second

// rallySoloHoldExtension là khoảng thời gian đẩy hạn chờ tạo lại PT mỗi lần
// kiểm, khi bot đang phải đứng một mình để PK.
//
// Đẩy liên tục thay vì đặt một hạn dài cố định: chế độ PK tắt lúc nào thì hạn
// ngừng được đẩy lúc đó và tự hết sau ít phút, PT cấu hình quay lại bình
// thường mà không cần ai dọn.
const rallySoloHoldExtension = 5 * time.Minute

// Nhịp dịch chuyển TOÀN FLEET.
//
// Đây là chỗ nguy hiểm nhất của cả tính năng, và nó không phải suy đoán: bản
// GS này đã chạy được 450~500 người thật cùng lúc trong Tống Kim, và lần duy
// nhất nó chết là lúc KẾT THÚC TRẬN — khi toàn bộ thành viên bị phù cùng một
// lúc về cùng một điểm. Tức là thứ giết GS không phải tải thường xuyên mà là
// một chùm NewWorld đồng thời: mỗi lần đổi bản đồ phải gỡ nhân vật khỏi
// region cũ, nạp vào region mới, rồi phát lại toàn bộ ảnh chụp cho mọi người
// trong tầm nhìn — dồn 300 cú vào một khung là đúng kịch bản đã làm sập GS.
//
// Bấm "Tập kết" là 300 bot cùng đủ điều kiện trong CÙNG một nhịp, nên nếu
// không có van này thì tính năng sẽ tái hiện chính xác sự cố đó.
const (
	// rallyTeleportsPerSecond là số cú dịch chuyển tối đa mỗi giây trên toàn
	// fleet. 12/giây rải 300 bot ra khoảng 25 giây.
	rallyTeleportsPerSecond = 12
	// rallyTeleportBurst cho phép một chùm nhỏ lúc mới bật, vẫn nằm trong một
	// khung GS (18 khung/giây) nên không bao giờ dồn quá vài cú vào một khung.
	rallyTeleportBurst = 4
)

// RallyState là trạng thái tập kết dùng chung cho cả tiến trình.
//
// Để ở mức tiến trình chứ không mức phiên: lệnh từ Thẻ Admin tới một lần, còn
// các phiên thì liên tục sinh ra và mất đi (mỗi lần đổi GameServer là một
// phiên mới). Phiên mới phải đọc được chế độ đang bật để tự đi ra chiến
// trường, không cần admin bấm lại.
type RallyState struct {
	enabled    atomic.Bool
	generation atomic.Uint64

	mu        sync.RWMutex
	mapID     int32
	since     time.Time
	requests  map[string]time.Time // role đã gửi yêu cầu dịch chuyển -> lúc gửi
	guilds    map[string]*rallyGuild
	decisions map[rallyDecisionKey]rallyDecision
	// admission rải các cú dịch chuyển ra theo thời gian. Xem ghi chú ở
	// rallyTeleportsPerSecond: chùm NewWorld đồng thời là thứ đã làm sập GS
	// thật lúc kết thúc trận Tống Kim, không phải tải thường xuyên.
	admission *OperationLimiter
}

// RallySnapshot is one coherent view of the process rally and, optionally,
// one guild. Generation, map and guild phase are read under the same lock so a
// caller never combines a new administrator run with state from the old run.
type RallySnapshot struct {
	Enabled        bool
	Active         bool
	Generation     uint64
	MapID          int32
	Since          time.Time
	Deadline       time.Time
	GuildKnown     bool
	GuildPhase     rallyPhase
	GuildAssembled int
	GuildAdvanceAt time.Time
}

type rallyDecisionKey struct {
	role       string
	generation uint64
}

type rallyDecision struct {
	accepted bool
	reason   string
	decided  time.Time
}

// rallyGuild theo dõi tiến độ tập hợp của một bang.
type rallyGuild struct {
	phase rallyPhase
	// firstArrival và lastArrival là mốc để quyết định "đã tập hợp xong".
	firstArrival time.Time
	lastArrival  time.Time
	// arrived là những nhân vật đã đứng ở điểm tập kết. Dùng tập hợp thay vì
	// bộ đếm để một bot báo tới nhiều lần không làm phồng số.
	arrived map[string]struct{}
	// advanceAt là lúc bang lật sang pha tiến quân, làm mốc cho độ trễ rải.
	advanceAt time.Time
}

var processRally = &RallyState{
	requests:  make(map[string]time.Time),
	guilds:    make(map[string]*rallyGuild),
	decisions: make(map[rallyDecisionKey]rallyDecision),
	admission: NewOperationLimiter(true, rallyTeleportsPerSecond, rallyTeleportBurst),
}

// ProcessRally trả về trạng thái tập kết dùng chung.
func ProcessRally() *RallyState { return processRally }

func (state *RallyState) Snapshot(tongName string) RallySnapshot {
	if state == nil {
		return RallySnapshot{}
	}
	state.mu.RLock()
	defer state.mu.RUnlock()

	snapshot := RallySnapshot{
		Enabled:    state.enabled.Load(),
		Generation: state.generation.Load(),
		MapID:      state.mapID,
		Since:      state.since,
	}
	snapshot.Active = snapshot.Enabled && snapshot.MapID > 0
	if snapshot.Active && !snapshot.Since.IsZero() {
		snapshot.Deadline = snapshot.Since.Add(rallyCombatLimit)
	}
	if key := strings.TrimSpace(tongName); key != "" {
		if guild := state.guilds[key]; guild != nil {
			snapshot.GuildKnown = true
			snapshot.GuildPhase = guild.phase
			snapshot.GuildAssembled = len(guild.arrived)
			snapshot.GuildAdvanceAt = guild.advanceAt
		}
	}
	return snapshot
}

// Enable bật chế độ tập kết cho một bản đồ. Mỗi lần bật là một generation mới
// nên các phiên đang chạy biết là phải đi lại từ đầu.
func (state *RallyState) Enable(mapID int32, now time.Time) uint64 {
	if state == nil {
		return 0
	}
	state.mu.Lock()
	generation := state.generation.Add(1)
	state.mapID = mapID
	state.since = now
	state.requests = make(map[string]time.Time)
	state.guilds = make(map[string]*rallyGuild)
	state.pruneDecisionsLocked(generation)
	state.enabled.Store(true)
	state.mu.Unlock()
	return generation
}

// MarkStaged ghi nhận một nhân vật đã đứng tới điểm tập kết của bang mình, và
// trả về pha hiện tại của bang đó sau khi cập nhật.
//
// Quy tắc chuyển sang tiến quân: đủ số tối thiểu, VÀ (đã lặng một lúc không
// còn ai tới, HOẶC quá hạn cứng). Không dùng "đủ N người" vì số bot online của
// một bang thay đổi theo lệnh gọi PT và theo việc bot chết rồi vào lại.
func (state *RallyState) MarkStaged(tongName, role string, now time.Time) rallyPhase {
	if state == nil {
		return rallyPhaseStaging
	}
	key := strings.TrimSpace(tongName)
	if key == "" || role == "" {
		return rallyPhaseStaging
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	guild := state.guilds[key]
	if guild == nil {
		guild = &rallyGuild{arrived: make(map[string]struct{})}
		state.guilds[key] = guild
	}
	if guild.phase == rallyPhaseAdvancing {
		return guild.phase
	}
	roleKey := strings.ToLower(role)
	if _, seen := guild.arrived[roleKey]; !seen {
		guild.arrived[roleKey] = struct{}{}
		guild.lastArrival = now
		if guild.firstArrival.IsZero() {
			guild.firstArrival = now
		}
	}
	// KẸT #1 (đã sửa): bản đầu kiểm rallyMinAssembled TRƯỚC rồi mới xét hạn.
	// Một bang chỉ có 1 bot online thì không bao giờ đủ 2 người, nên không bao
	// giờ chạy tới nhánh xét hạn — con đó đứng ở điểm tập kết vĩnh viễn. Hạn
	// cứng phải thắng mọi điều kiện khác, kể cả số người tối thiểu.
	if now.Sub(guild.firstArrival) >= rallyAssembleTimeout {
		guild.phase = rallyPhaseAdvancing
		guild.advanceAt = now
		return guild.phase
	}
	if len(guild.arrived) < rallyMinAssembled {
		return guild.phase
	}
	if now.Sub(guild.lastArrival) >= rallyAssembleQuiet {
		guild.phase = rallyPhaseAdvancing
		guild.advanceAt = now
	}
	return guild.phase
}

// AdvanceDelayFor rải thời điểm bắt đầu đi bộ của một nhân vật trong khoảng
// rallyAdvanceSpread, tất định theo tên nhân vật.
//
// Tất định chứ không ngẫu nhiên: sau một lần đổi GameServer, phiên mới phải
// tính ra đúng độ trễ cũ, nếu không bot sẽ nhảy vị trí trong hàng mỗi lần
// reconnect và cả đàn dồn cục trở lại.
func AdvanceDelayFor(role string) time.Duration {
	if role == "" || rallyAdvanceSpread <= 0 {
		return 0
	}
	var hash uint32 = 2166136261
	for index := 0; index < len(role); index++ {
		hash ^= uint32(role[index])
		hash *= 16777619
	}
	return time.Duration(uint64(hash%1000) * uint64(rallyAdvanceSpread) / 1000)
}

// AdvanceStartedAt là lúc một bang chuyển sang pha tiến quân, dùng làm mốc cho
// độ trễ rải của từng bot.
func (state *RallyState) AdvanceStartedAt(tongName string) (time.Time, bool) {
	snapshot := state.Snapshot(tongName)
	if !snapshot.GuildKnown || snapshot.GuildPhase != rallyPhaseAdvancing {
		return time.Time{}, false
	}
	return snapshot.GuildAdvanceAt, true
}

// GuildPhase đọc pha của một bang mà không ghi nhận thêm ai.
func (state *RallyState) GuildPhase(tongName string) (rallyPhase, int) {
	snapshot := state.Snapshot(tongName)
	if !snapshot.GuildKnown {
		return rallyPhaseStaging, 0
	}
	return snapshot.GuildPhase, snapshot.GuildAssembled
}

// DropStaged xoá một nhân vật khỏi danh sách đã tập kết (chết, rời map). Không
// kéo bang ngược về pha tập kết: đã tiến quân thì cả bang tiến, con chết chỉ
// việc quay lại điểm tập kết rồi đi vào lại.
func (state *RallyState) DropStaged(tongName, role string) {
	if state == nil || role == "" {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if guild := state.guilds[strings.TrimSpace(tongName)]; guild != nil {
		delete(guild.arrived, strings.ToLower(role))
	}
}

// Disable tắt chế độ tập kết. Các phiên sẽ tự quay về bản đồ nhà.
func (state *RallyState) Disable(now time.Time) uint64 {
	if state == nil {
		return 0
	}
	state.mu.Lock()
	generation := state.generation.Add(1)
	state.mapID = 0
	state.since = now
	state.requests = make(map[string]time.Time)
	state.guilds = make(map[string]*rallyGuild)
	state.pruneDecisionsLocked(generation)
	state.enabled.Store(false)
	state.mu.Unlock()
	return generation
}

// Active cho biết chế độ đang bật và bản đồ đích.
func (state *RallyState) Active() (int32, bool) {
	snapshot := state.Snapshot("")
	return snapshot.MapID, snapshot.Active
}

// Enabled cho biết chế độ tập kết PK có đang bật không, không quan tâm bản đồ.
func (state *RallyState) Enabled() bool {
	return state.Snapshot("").Enabled
}

// Generation dùng để nhận ra một lượt tập kết mới.
func (state *RallyState) Generation() uint64 {
	return state.Snapshot("").Generation
}

// Expire atomically closes only the generation whose combat budget elapsed.
// A stale session cannot disable a newer administrator request.
func (state *RallyState) Expire(generation uint64, now time.Time) bool {
	if state == nil || generation == 0 {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.enabled.Load() || state.generation.Load() != generation ||
		state.since.IsZero() || now.Before(state.since.Add(rallyCombatLimit)) {
		return false
	}
	state.mapID = 0
	state.since = now
	state.requests = make(map[string]time.Time)
	state.guilds = make(map[string]*rallyGuild)
	state.enabled.Store(false)
	current := state.generation.Add(1)
	state.pruneDecisionsLocked(current)
	return true
}

func (state *RallyState) Deadline(generation uint64) (time.Time, bool) {
	if generation == 0 {
		return time.Time{}, false
	}
	snapshot := state.Snapshot("")
	if !snapshot.Active || snapshot.Generation != generation || snapshot.Deadline.IsZero() {
		return time.Time{}, false
	}
	return snapshot.Deadline, true
}

func (state *RallyState) Decision(role string, generation uint64) (rallyDecision, bool) {
	if state == nil || generation == 0 {
		return rallyDecision{}, false
	}
	key := rallyDecisionKey{role: strings.ToLower(strings.TrimSpace(role)), generation: generation}
	if key.role == "" {
		return rallyDecision{}, false
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	decision, found := state.decisions[key]
	return decision, found
}

func (state *RallyState) CommitDecision(role string, generation uint64,
	accepted bool, reason string, now time.Time) rallyDecision {
	key := rallyDecisionKey{role: strings.ToLower(strings.TrimSpace(role)), generation: generation}
	decision := rallyDecision{accepted: accepted, reason: reason, decided: now}
	if state == nil || key.role == "" || generation == 0 {
		return decision
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if existing, found := state.decisions[key]; found {
		return existing
	}
	state.decisions[key] = decision
	return decision
}

func (state *RallyState) pruneDecisionsLocked(current uint64) {
	if state.decisions == nil {
		state.decisions = make(map[rallyDecisionKey]rallyDecision)
		return
	}
	for key := range state.decisions {
		if key.generation+2 < current {
			delete(state.decisions, key)
		}
	}
}

func processRallyDecisionAccepted(role string, generation uint64) bool {
	decision, found := ProcessRally().Decision(role, generation)
	return found && decision.accepted
}

// MarkRequested ghi nhận một nhân vật vừa được yêu cầu dịch chuyển, và trả về
// false nếu yêu cầu trước đó còn trong thời gian chờ.
//
// Cần chặn lặp vì cầu bot_ops là bất đồng bộ: gói đi rồi nhưng phải vài giây
// sau GameServer mới đổi map, và trong khoảng đó bot vẫn thấy mình sai chỗ.
func (state *RallyState) MarkRequested(role string, now time.Time, cooldown time.Duration) bool {
	if state == nil || role == "" {
		return false
	}
	key := strings.ToLower(role)
	state.mu.Lock()
	if last, seen := state.requests[key]; seen && now.Sub(last) < cooldown {
		state.mu.Unlock()
		return false
	}
	state.mu.Unlock()

	// Van rải nhịp toàn fleet, lấy SAU khi đã qua khoảng chờ riêng của nhân
	// vật: không tiêu token cho một yêu cầu vốn đã bị chặn vì lặp.
	//
	// Bấm "Tập kết" là cả 300 bot cùng đủ điều kiện trong một nhịp. Không có
	// van này thì 300 cú NewWorld rơi vào cùng một khung GS — đúng kịch bản
	// đã làm sập server thật lúc kết thúc trận Tống Kim.
	if state.admission != nil && !state.admission.Allow(now) {
		return false
	}

	state.mu.Lock()
	state.requests[key] = now
	state.mu.Unlock()
	return true
}

// ClearRequest xoá dấu chờ khi đã xác nhận nhân vật tới nơi hoặc đã bỏ cuộc.
func (state *RallyState) ClearRequest(role string) {
	if state == nil || role == "" {
		return
	}
	state.mu.Lock()
	delete(state.requests, strings.ToLower(role))
	state.mu.Unlock()
}

// RallyStagingSpot là chỗ PHÙ XUỐNG của một nhân vật — điểm tập kết riêng của
// bang, lệch theo vị trí trong PT để sáu người không chồng lên nhau.
//
// teamPosition là 1..6 như cột Nhóm trong bảng tài khoản; giá trị ngoài khoảng
// thì đứng đúng tâm điểm của bang.
func RallyStagingSpot(tongName string, teamPosition byte) mapdata.Point {
	return rallySpotIn(rallyStagingSpots, tongName, teamPosition)
}

// RallyEngageSpot là chỗ ĐI BỘ TỚI sau khi bang đã tập hợp đủ: vòng trong,
// giữa bản đồ, nơi các bang gặp nhau.
func RallyEngageSpot(tongName string, teamPosition byte) mapdata.Point {
	return rallySpotIn(rallyEngageSpots, tongName, teamPosition)
}

func rallySpotIn(table map[string]mapdata.Point, tongName string, teamPosition byte) mapdata.Point {
	base, known := table[strings.TrimSpace(tongName)]
	if !known {
		base = rallyCenter
	}
	if teamPosition < 1 || teamPosition > 6 {
		return base
	}
	// Sáu chỗ chia đều trên vòng tròn nhỏ quanh điểm của bang. hexOffset dùng
	// chung với đội hình tản (spread.go) nên hai bot cùng vị trí PT ở hai bang
	// khác nhau vẫn không bao giờ trùng chỗ.
	offsetX, offsetY := hexOffset(int(teamPosition), rallySpreadRadius)
	return mapdata.Point{
		X: base.X + int32(offsetX),
		Y: base.Y + int32(offsetY),
	}
}

// RallyGuildKnown cho biết một bang có điểm tập kết riêng hay không.
func RallyGuildKnown(tongName string) bool {
	_, known := rallyStagingSpots[strings.TrimSpace(tongName)]
	return known
}

// RallyGuildFor chọn một bang thay thế cho nhân vật chưa vào bang nào, dựa
// trên số PT, để nó vẫn có chỗ đứng và vẫn theo được nhịp tập kết/tiến quân.
func RallyGuildFor(teamNumber uint16) string {
	names := make([]string, 0, len(rallyStagingSpots))
	for name := range rallyStagingSpots {
		names = append(names, name)
	}
	sortStrings(names)
	if len(names) == 0 {
		return ""
	}
	return names[int(teamNumber)%len(names)]
}

// RallyReadiness là việc còn thiếu trước khi một nhân vật được ra chiến trường.
type RallyReadiness uint8

const (
	// RallyNeedTeam: chưa vào PT. Phải ĐẨY vào PT chứ không bỏ qua — một con
	// đứng ngoài đội là một con không bao giờ được test, và PT thiếu người thì
	// hỏng luôn phần bám đội trưởng lẫn phần đánh theo đội.
	RallyNeedTeam RallyReadiness = iota
	// RallyNeedGuild: đã có PT nhưng chưa vào bang. Cũng phải đẩy vào bang, vì
	// toạ độ tập kết chia THEO BANG; không có bang thì không biết đứng phe nào.
	RallyNeedGuild
	// RallyReady: đủ PT và bang, được phép dịch chuyển ra chiến trường.
	RallyReady
)

func (readiness RallyReadiness) String() string {
	switch readiness {
	case RallyNeedTeam:
		return "need_team"
	case RallyNeedGuild:
		return "need_guild"
	case RallyReady:
		return "ready"
	}
	return "unknown"
}

// RallyEvaluate cho biết một nhân vật còn thiếu gì trước khi ra trận.
//
// Thứ tự kiểm là PT trước rồi mới tới bang: nghi thức lập tộc/bang của server
// chạy TRÊN một PT nghi thức, nên chưa có PT thì không thể vào bang được.
func RallyEvaluate(inTeam bool, teamSize int, tongName string) RallyReadiness {
	if !inTeam || teamSize < 1 {
		return RallyNeedTeam
	}
	if strings.TrimSpace(tongName) == "" {
		return RallyNeedGuild
	}
	return RallyReady
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

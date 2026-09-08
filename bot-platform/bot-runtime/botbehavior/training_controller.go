package botbehavior

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/gscombat"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
	"kiemthe/bot-platform/bot-runtime/organization"
)

const (
	trainingMovePriority   = 890
	trainingClearPriority  = 880
	trainingRepeatPriority = 870
	trainingRallyTTL       = 30 * time.Minute
	trainingRallyRefresh   = 10 * time.Minute
	trainingWaitTimeout    = 4 * time.Minute

	// Khoảng cấp được nhận vào vòng train. Cận trên phải phủ được cấp mà
	// server cấp cho nhân vật mới (playerevent.lua OnFirstLogin: AddLevel về 90),
	// nếu không thì trainingDestinationFor luôn trả false và kéo theo
	// FUTURE_AURA_SELECT + toàn bộ FUTURE_COMBAT_* bị PARK vĩnh viễn.
	trainingMinLevel = 75
	trainingMaxLevel = 119

	// trainingMinPartyMembers là số người ONLINE tối thiểu để PT được ra bãi.
	// Đội trưởng cộng một người: dưới mức đó thì không còn là tổ đội và cơ chế
	// leash mất ý nghĩa.
	trainingMinPartyMembers = 2

	// trainingYoulongGiveUp là đáy của cổng Du Long: quá mốc này mà task vẫn
	// không ra được kết luận terminal thì cho đi luyện cấp và ghi log. Xem
	// youlongGateBlock.
	trainingYoulongGiveUp = 45 * time.Minute

	// trainingEventEquipmentGiveUp là đáy của cổng phi phong / bí kíp / trận
	// pháp.
	//
	// Ba món này là hợp đồng vào hoạt động, nên requiredEventEquipmentBlockReason
	// chặn cứng khi thiếu — và chặn cứng KHÔNG CÓ ĐÁY là cách một nhân vật đứng
	// im tới hết phiên. Đo trên log 24/08/2026: ShaoKahn (char d3e6adc60094) lập
	// tộc xong, cộng skill xong, có aura xong, rồi FUTURE_TRAIN_MOVE_ROUTE đỗ ở
	// WAITING_EXTERNAL với block_reason=event_manual_missing lúc 20:35:54 và
	// không bao giờ chạy lại; mười tám phút cuối của log nó chỉ còn quay vòng
	// CLAIM_DAILY_ENERGY.
	//
	// Mười lăm phút đủ cho hai lượt thử lại của SkillPlanner
	// (skillPlannerBookRetryDelay là hai phút, skillPlannerBookGateRetry là mười
	// phút). Quá mốc đó thì thứ hỏng nằm ngoài tầm với của cổng này, và một nhân
	// vật thiếu bí kíp mà vẫn đi luyện cấp thì hơn hẳn một nhân vật đủ đồ mà
	// đứng im.
	trainingEventEquipmentGiveUp = 15 * time.Minute

	// trainingLatchGrace là hạn sống của chốt điểm đến sau lần CUỐI admission
	// còn hợp lệ.
	//
	// Đây là cái đáy của chốt: nhấp nháy do ảnh chụp thì tính bằng phần giây nên
	// chốt luôn còn hiệu lực, còn hỏng thật (rời PT, tộc tan, cấu hình đổi) thì
	// quá mười phút chốt tự nhả và nhân vật lại về thôn được như cũ.
	trainingLatchGrace = 10 * time.Minute

	// trainingSpotClearRadius là "phạm vi cố định" quanh chỗ đứng mà PT phải dọn
	// sạch trước khi sang chỗ kế tiếp.
	//
	// Nhỏ hơn phase6HardLeashRadius (1200) để cụm quái của chỗ đứng này nằm gọn
	// trong tầm quét mục tiêu — nếu lấy bằng hoặc lớn hơn thì "dọn sạch" sẽ đếm
	// cả quái mà bộ chọn mục tiêu không với tới và PT đứng lì tại chỗ.
	//
	// Lấy đúng formationRegionSpan (16 ô × 32 MPS = 512), tức bề rộng MỘT region
	// của server, và cũng đúng bằng phase6TrainingMoveLeashRadius. Hai thước đo
	// khớp nhau là điều kiện bắt buộc ở đây: "cụm phải dọn" và "chân được đi tới
	// đâu" mà lệch nhau thì vòng bãi đếm cả những con mà chính nó cấm nhân vật
	// đi tới.
	//
	// Số đo của bãi thật: bốn góc chỗ đứng của PT LiuKang trên map 109 là
	// <1848,3821> <1845,3789> <1860,3797> <1830,3801>, mốc bãi ở <1847,3803>
	// (anchor 59104/121696 MPS). Khoảng cách từ mốc tới bốn góc là 14,1–18,0 ô,
	// tức 452–577 MPS. Vành 700 MPS cũ là đường tròn NGOẠI TIẾP hộp đó, nên nó
	// luôn đếm thêm quái của cụm bên cạnh và "dọn sạch" không bao giờ xảy ra.
	trainingSpotClearRadius = uint32(formationRegionSpan)

	// trainingSpotClearThreshold là số quái CÒN LẠI mà dưới mức đó thì cụm coi
	// như đã dọn xong.
	//
	// Vì sao không phải 0: một hai con sót lại quanh mốc bãi không đủ nuôi sáu
	// nhân vật, mà chờ chúng chết hẳn thì cả PT đứng nhìn. Đo trên log
	// 30/08/2026: TRAINING_SPOT_HOLD của PT JosephJoestar ghi
	// remaining_npcs=2 với dwell_ms=85775 — tức đã đứng gần một phút rưỡi chỉ vì
	// còn đúng hai con, và nó sẽ đứng tiếp tới hết trainingSpotMaxDwell 4 phút.
	trainingSpotClearThreshold = 3

	// trainingSpotClearDwell là khoảng lặng phải giữ trước khi công nhận đã dọn
	// sạch. Quái chết theo đợt và ảnh chụp thế giới tới rời rạc, nên một nhịp
	// rỗng chưa đủ kết luận.
	trainingSpotClearDwell = 6 * time.Second

	// trainingSpotMaxDwell buộc đổi chỗ đứng dù quái vẫn hồi liên tục. Không có
	// nó thì bãi nhiều chỗ đứng thoái hoá thành bãi một chỗ.
	trainingSpotMaxDwell = 4 * time.Minute

	// [FIX_SPOT_MIGRATION 2026-09-07] trainingSpotMigrateTimeout là ĐÁY của
	// chuyến dời chỗ đứng: quá mốc này mà chưa tới nơi thì nhả chốt để nhân vật
	// đánh lại như bình thường.
	//
	// Chốt dời chỗ TẮT cổng đánh của tuyến luyện cấp, nên nó bắt buộc phải có
	// đáy. Đường hỏng, ô đích bị vật cản, hoặc server nuốt gói di chuyển đều
	// biến "đang đi" thành "đứng im vĩnh viễn không được đánh" — đúng loại bế
	// tắc mà mọi cổng không đáy trong file này đã từng gây ra.
	//
	// Chín mươi giây: chặng dài nhất trong một bãi là từ chỗ đứng này sang chỗ
	// đứng kia, đo trên bãi thật của PT DươngQuá (map 112) là <59360,111072> →
	// <57824,109696>, tức 2.062 MPS. Đi bộ (tốc độ chạy nền của server) mất
	// khoảng 25 giây, cưỡi ngựa dưới 10 giây. Chín mươi giây phủ ba lần chặng
	// dài nhất kể cả khi phải vòng tránh vật cản.
	trainingSpotMigrateTimeout = 90 * time.Second

	// [FIX_SPOT_RETURN 2026-09-07] trainingAnchorReturnRadius là quãng xa nhất
	// nhân vật còn được coi là "đang đứng trên chỗ đứng của nó".
	//
	// Vượt mốc này thì việc lui về mốc bãi THẮNG mọi lý do ở lại, kể cả
	// spotClusterEngaged. Vì sao đúng mốc này chứ không phải một con số mới:
	// phase6TrainingMoveLeashRadius là vành mà bộ chọn mục tiêu được phép với
	// tới, và tâm của vành đó là CHỖ ĐỨNG ĐƯỢC GIAO chứ không phải vị trí đội
	// trưởng (xem phase6CombatLeaderAnchor). Đứng ngoài nó thì KHÔNG mục tiêu
	// nào hợp lệ — nhân vật đứng đó không đánh được gì, và mọi giây ở lại là
	// giây chết. Lấy đúng một thước đo với dây xích nên hai bên không thể kết
	// luận ngược nhau.
	//
	// KHÔNG CẦN VÀNH TRỄ RIÊNG. Chuyến lui về kết thúc ở atRallyAnchor, tức
	// trong ArriveRadius (mặc định 160 MPS) quanh mốc. Từ 160 ra tới 512 còn
	// 352 MPS tự do, nên sau một chuyến về, chiến đấu phải kéo nhân vật đi hơn
	// gấp đôi tầm chiêu nữa mới chạm lại ngưỡng này — không có vòng bật/tắt
	// sát ngưỡng.
	//
	// Nếu chuyến về hỏng (không tìm được đường), chốt tự nhả sau
	// trainingSpotMigrateTimeout rồi nhánh này lại mở một chuyến mới. Lặp lại
	// là ĐÚNG: ngoài vành thì đánh cũng không được, đi về là việc có ích duy
	// nhất còn lại — và mỗi vòng để lại một cặp TRAINING_SPOT_MIGRATE_BEGIN /
	// _END detail=timeout nên nó không thể lặp trong im lặng.
	trainingAnchorReturnRadius = phase6TrainingMoveLeashRadius

	// trainingSpotScanLimit chặn trên số thực thể lấy về mỗi lần đếm quái. Một
	// cụm bãi khoảng 19 con; lấy dư gấp đôi là đủ để biết "còn hay hết".
	trainingSpotScanLimit = 48

	// trainingRosterGatherGiveUp là ĐÁY của cổng tập hợp đội.
	//
	// configuredRosterWithinLeaderLeash đòi NHÌN THẤY mọi thành viên đang online
	// trong bán kính leash. Đòi hỏi đó không có đáy, mà nó phụ thuộc vào những
	// nhân vật KHÁC: một người kẹt ở bước tạo info, một người rơi sang
	// GameServer khác, một người chết chưa hồi sinh — thì cả PT đứng im vĩnh
	// viễn trên bãi. CombatReady() false kéo theo phase6CombatGatherBlockReason
	// trả "training_gathering", và FUTURE_COMBAT_CAST bị PARK: nhân vật chạy ra
	// đúng toạ độ rồi không đánh một đòn nào.
	//
	// Đúng bài học đã ghi ở TaskPriorityBuyMantle và ở
	// requiredSocialProfileBlockReason: một cổng phụ thuộc vai khác thì phải có
	// đáy. Ba phút phủ được một chuyến Càn Khôn Phù cộng một lần hồi sinh; quá
	// mốc đó thì người còn thiếu sẽ không tới trong tương lai gần, và người đã
	// đứng trên bãi phải được đánh quái.
	//
	// Mở cổng KHÔNG làm PT tan hàng: bộ chọn mục tiêu vẫn quét quanh đội trưởng
	// trong phase6HardLeashRadius, nên ai đứng xa vẫn không tìm được ứng viên
	// nào — họ chỉ thôi khoá người khác lại.
	trainingRosterGatherGiveUp = 3 * time.Minute

	// trainingRosterGatherDwell là thời gian đội hình phải LIÊN TỤC đủ thì mới
	// được coi là đã tập hợp xong.
	//
	// Đáy ba phút ở trên chỉ chạy được nếu đồng hồ không bị ai bấm lại. Bản cũ
	// xoá rosterGatherSince ngay khi rosterGathered() trả true MỘT mẫu, mà mẫu
	// đó lấy từ ảnh chụp thế giới — thứ mà GameServer đồng bộ round-robin mỗi
	// npc một khung hình (xem phase6_freshness.go), nên nó nhấp nháy true/false
	// vài giây một lần dù không ai đi đâu cả. Mỗi nhấp nháy đặt lại đồng hồ về
	// 0 và ba phút không bao giờ tới.
	//
	// Đo trên log 25/08/2026: 144/144 nhân vật bị chặn bởi block_reason=
	// training_gathering, mà TRAINING_ROSTER_GATHER_ABANDONED chỉ bắn 13 lần —
	// tức 131 nhân vật kẹt ở cổng này suốt cả phiên. Chỉ 18/144 nhân vật từng
	// gửi được một đòn.
	//
	// Đây đúng là cái bẫy "watchdog bỏ sót task tự làm mới hạn chờ": phải đếm
	// quãng LIÊN TỤC, không đếm số mẫu rời rạc.
	trainingRosterGatherDwell = 10 * time.Second
)

type trainingPhase string

const (
	trainingPhaseDisabled  trainingPhase = "disabled"
	trainingPhaseWaiting   trainingPhase = "waiting"
	trainingPhaseTraveling trainingPhase = "traveling"
	trainingPhaseFollowing trainingPhase = "following"
	trainingPhaseActive    trainingPhase = "active"
)

// trainingDestination là CHỖ ĐỨNG hiện tại của PT, không phải cả bãi.
//
// Ground/SpotIndex nói bãi nào và đang ở chỗ đứng thứ mấy; Anchor là toạ độ của
// đúng chỗ đứng đó. Giữ Anchor lại vì mọi thứ đã dựng quanh nó — rally, leash,
// atRallyAnchor, RETURN_TO_HOME_MAP — chỉ cần biết một điểm.
type trainingDestination struct {
	MapID     int32
	Anchor    mapdata.Point
	Spot      trainingSpotRef
	SpotIndex int
	SpotCount int
}

// Cấp dưới 90 dùng bảng bãi thật ở training_grounds.go (under90TrainingGrounds),
// không còn dùng một anchor cho mỗi map nữa. Hai bảng anchor cũ cho cấp 75 và 85
// đã bỏ hẳn: chúng chỉ ghi chỗ phù đưa tới, không phải chỗ có quái.

var level95TrainingDestinations = [...]trainingDestination{
	{MapID: 114, Anchor: mapdata.Point{X: 61568, Y: 121856}},
	{MapID: 115, Anchor: mapdata.Point{X: 57248, Y: 102752}},
	{MapID: 116, Anchor: mapdata.Point{X: 60448, Y: 122272}},
	{MapID: 117, Anchor: mapdata.Point{X: 56704, Y: 107456}},
	{MapID: 118, Anchor: mapdata.Point{X: 51424, Y: 125120}},
	{MapID: 119, Anchor: mapdata.Point{X: 49504, Y: 119136}},
	{MapID: 120, Anchor: mapdata.Point{X: 57088, Y: 106432}},
	{MapID: 121, Anchor: mapdata.Point{X: 57600, Y: 107168}},
}

var level105TrainingDestinations = [...]trainingDestination{
	{MapID: 122, Anchor: mapdata.Point{X: 57504, Y: 120224}},
	{MapID: 123, Anchor: mapdata.Point{X: 60864, Y: 125120}},
	{MapID: 125, Anchor: mapdata.Point{X: 56000, Y: 123360}},
	{MapID: 126, Anchor: mapdata.Point{X: 48736, Y: 114944}},
	{MapID: 127, Anchor: mapdata.Point{X: 51360, Y: 103264}},
	{MapID: 128, Anchor: mapdata.Point{X: 61920, Y: 108992}},
	{MapID: 129, Anchor: mapdata.Point{X: 60704, Y: 114752}},
}

var level115TrainingDestinations = [...]trainingDestination{
	{MapID: 130, Anchor: mapdata.Point{X: 56928, Y: 118912}},
	{MapID: 131, Anchor: mapdata.Point{X: 62016, Y: 115872}},
	{MapID: 132, Anchor: mapdata.Point{X: 63136, Y: 120448}},
	{MapID: 133, Anchor: mapdata.Point{X: 50240, Y: 105472}},
	{MapID: 134, Anchor: mapdata.Point{X: 56864, Y: 102208}},
	{MapID: 135, Anchor: mapdata.Point{X: 51296, Y: 117984}},
	{MapID: 136, Anchor: mapdata.Point{X: 50816, Y: 101408}},
	{MapID: 137, Anchor: mapdata.Point{X: 59136, Y: 104352}},
}

type trainingAdmission struct {
	valid      bool
	target     trainingDestination
	teamID     uint32
	leaderID   uint32
	memberIDs  []uint32
	selfLeader bool
	reason     string
}

type trainingRallyState struct {
	teamID       uint32
	leaderID     uint32
	mapID        int32
	spotRevision uint64
	spotIndex    int
	publishedAt  time.Time
}

var processTrainingRallies = struct {
	sync.RWMutex
	byTeam map[uint16]trainingRallyState
}{byTeam: make(map[uint16]trainingRallyState)}

// processTrainingGateClocks giữ đồng hồ của các cổng CÓ ĐÁY theo TÊN VAI, sống
// xuyên qua mọi lần đăng nhập lại.
//
// Vì sao không để trên TrainingController: controller được dựng lại trong
// NewBot, tức mỗi phiên TCP một cái mới. Log 25/08/2026 đếm 320 lượt
// training waiting->disabled reason=session_close trong 22 phút cho 144 nhân
// vật — trung bình mỗi nhân vật đổi phiên hơn hai lần. Đáy Du Long là 45 phút
// mà không phiên nào sống nổi 5 phút, nên TRAINING_YOULONG_GATE_ABANDONED bắn
// đúng 0 lần: cái đáy tồn tại trên giấy chứ chưa bao giờ chạm được.
//
// Đây đúng cái bẫy đã ghi lại: một cái đồng hồ bị bấm lại thì cái đáy nó canh
// không bao giờ tới.
var processTrainingGateClocks = struct {
	sync.RWMutex
	byRole map[string]trainingGateClock
}{byRole: make(map[string]trainingGateClock)}

// processTrainingAdmissionMarks giữ lần CUỐI CÙNG tuyến luyện cấp còn quyền
// tuyển, theo TÊN VAI, sống xuyên qua mọi lần đổi GameServer.
//
// Cùng một cái bẫy với processTrainingGateClocks ngay trên, nhưng hậu quả nặng
// hơn hẳn vì nó khoá cái phanh của RETURN_TO_HOME_MAP. DestinationLatched() đòi
// admissionValid khác rỗng để chứng minh "nhân vật tới bãi này THEO TUYẾN"; mà
// admissionValid nằm trên controller, và controller dựng lại mỗi phiên. Chuyến
// đi ra bãi luyện thì luôn cắt qua biên GameServer, nên phiên vừa mở ra ở bãi
// LUÔN có admissionValid rỗng — chốt không bao giờ đóng, OwnsDestination() trả
// false, và 45 giây sau (homeReturnMapSettle) chuyến về thôn thắng.
//
// Đo trên log 26/08/2026: 33 dòng ORG_TRAVEL_MAP_TIMEOUT, TẤT CẢ mang
// task_id=RETURN_TO_HOME_MAP đi từ bãi luyện về thành (110->24, 108->2). Nhân
// vật 3bd31184618b trụ trên map 110 đúng 50 giây rồi bị kéo về, ba lần liên
// tiếp trong sáu phút.
var processTrainingAdmissionMarks = struct {
	sync.RWMutex
	byRole map[string]time.Time
}{byRole: make(map[string]time.Time)}

func markTrainingAdmissionValid(role string, now time.Time) {
	if role == "" || now.IsZero() {
		return
	}
	processTrainingAdmissionMarks.Lock()
	processTrainingAdmissionMarks.byRole[role] = now
	processTrainingAdmissionMarks.Unlock()
}

func recallTrainingAdmissionValid(role string) (time.Time, bool) {
	if role == "" {
		return time.Time{}, false
	}
	processTrainingAdmissionMarks.RLock()
	at, ok := processTrainingAdmissionMarks.byRole[role]
	processTrainingAdmissionMarks.RUnlock()
	return at, ok && !at.IsZero()
}

// trainingGateClock là phần trạng thái cổng phải sống lâu hơn một phiên.
type trainingGateClock struct {
	day             string
	youlongSince    time.Time
	youlongAbandon  bool
	youlongSettled  bool
	equipmentSince  time.Time
	equipmentReason string
	equipmentGaveUp bool
}

// loadTrainingGateClock đọc đồng hồ của vai, tự dọn khi sang ngày mới.
func loadTrainingGateClock(role, day string) trainingGateClock {
	processTrainingGateClocks.RLock()
	clock, ok := processTrainingGateClocks.byRole[role]
	processTrainingGateClocks.RUnlock()
	if !ok || clock.day != day {
		return trainingGateClock{day: day}
	}
	return clock
}

func storeTrainingGateClock(role string, clock trainingGateClock) {
	if role == "" {
		return
	}
	processTrainingGateClocks.Lock()
	processTrainingGateClocks.byRole[role] = clock
	processTrainingGateClocks.Unlock()
}

// TrainingController promotes the existing FUTURE_TRAIN route tasks without
// replacing the configured authoritative party assembled by Organizer.
type TrainingController struct {
	bot *Bot

	phase           trainingPhase
	phaseSince      time.Time
	phaseReason     string
	admission       trainingAdmission
	ready           bool
	rallyKey        trainingRallyState
	followerRallied bool

	// latchedTarget là bãi luyện của vai này theo CẤU HÌNH (cấp + số PT). Nó
	// tồn tại độc lập với trainingAdmission và sống xuyên qua mọi lần đăng nhập
	// lại, vì trainingDestinationFor là hàm thuần của hai giá trị đó.
	//
	// Vì sao phải có: admission còn đòi ảnh chụp tổ đội, ảnh chụp tổ chức, lease
	// vật phẩm và bộ lập kế hoạch kỹ năng — tất cả đều nhấp nháy theo từng nhịp
	// và đều bị xoá sạch sau một lần đổi GameServer. Mỗi lần nó rơi xuống false
	// thì RETURN_TO_HOME_MAP thấy cửa mở và kéo nhân vật về thôn nhà; nhịp sau
	// admission hợp lệ lại, tuyến luyện cấp kéo ngược ra bãi. Đo trên phase18
	// (19/08/2026, 17:44-18:07, 174 nhân vật): 8.147 lượt
	// RETURN_TO_HOME_MAP READY/idle_home_return_due xen kẽ đúng 8.146 lượt PARKED
	// training_route_owns_destination, 2.124 lượt training waiting->traveling và
	// 2.087 lượt traveling->disabled/session_close. Vì hai đầu dao động nằm trên
	// hai GameServer khác nhau nên mỗi vòng là hai phiên TCP mới: 4.199
	// SOAK_SESSION_END reason=gs_exchange và 4.376 LOGIN_OK cho 174 bot, tức
	// 25 lần đăng nhập mỗi con trong 24 phút.
	latchedTarget  trainingDestination
	latchedValid   bool
	latchedLevel   uint8
	admissionValid time.Time
	lastObservedAt time.Time

	// Vòng chỗ đứng trong bãi. spotIndex là chỗ đứng hiện tại; spotEnteredAt và
	// spotClearSince là hai đồng hồ quyết định lúc nào được sang chỗ kế tiếp.
	// Cả ba chỉ có nghĩa với ĐỘI TRƯỞNG — follower đọc chỗ đứng từ rally.
	spots        []trainingSpotRef
	spotRevision uint64
	// Cổng Du Long: đồng hồ chỉ chạy khi mọi việc trước Du Long đã xong.
	youlongGateSince     time.Time
	youlongGateAbandoned bool
	// Cổng trang bị hoạt động (phi phong / bí kíp / trận pháp), xem
	// eventEquipmentGateBlock.
	equipmentGateSince     time.Time
	equipmentGateReason    string
	equipmentGateAbandoned bool
	spotCursor             int
	spotEnteredAt          time.Time
	spotClearSince         time.Time
	spotHoldLogAt          time.Time

	// [FIX_SPOT_MIGRATION 2026-09-07] CHUYẾN DỜI CHỖ ĐỨNG LÀ MỘT TRẠNG THÁI CÓ
	// TÊN, không phải một tác dụng phụ của việc đổi con trỏ.
	//
	// Vì sao phải có: pha của máy trạng thái không phủ được chặng này. Chuyến
	// sang MAP luyện cấp nằm ở pha `traveling`, còn chặng chạy từ chỗ đứng này
	// sang chỗ đứng kia chạy TRONG pha `active` — advanceSpotIfClear dời mốc mà
	// không đụng tới pha. TravellingToSpot trước đây phải đoán bằng vị trí
	// (atRallyAnchor), rồi buộc phải tự vô hiệu hoá trong pha active/following
	// để đội trưởng còn ra được đòn. Kết quả là trong đúng chặng dời chỗ, cổng
	// đánh MỞ TOANG.
	//
	// Hậu quả đo được trên log 07/09/2026, đội trưởng DươngQuá (666a33e1d3fa),
	// map 112, 15:20:08 → 15:20:20:
	//
	//	15:20:08.588  TRAINING_SPOT_ADVANCED  from_spot=1 to_spot=2  remaining_npcs=2
	//	15:20:08.812  COMBAT_DISMOUNT_FOR_CAST
	//	15:20:09.037  TRAINING_SPOT_HOLD cluster_clear_confirming remaining_npcs=0 dwell_ms=448
	//	15:20:09.477  COMBAT_DISMOUNT_FOR_CAST      (rồi lặp lại mỗi 0,66 s)
	//	15:20:15.043  TRAINING_SPOT_ADVANCED  from_spot=2 to_spot=0  remaining_npcs=0
	//	...
	//	15:20:19.477  COMBAT_DISMOUNT_FOR_CAST
	//
	// Hai lỗi trong một đoạn:
	//
	//  1. GIẰNG CO NGỰA. stepRepeat gọi Mover.GoTo tới chỗ đứng mới; chặng dài
	//     hơn moverMountDistanceFloor nên goTo gọi ReleaseAllDismountHolds rồi
	//     xin lên ngựa. Nhịp sau làn chiến đấu thấy "đang cưỡi + route không
	//     đánh được trên ngựa" nên xuống ngựa. Cả hai bên cùng poll ở
	//     taskPollInterval, nên chu kỳ đúng bằng 0,66 giây và không bên nào
	//     thắng: 21 dòng COMBAT_DISMOUNT_FOR_CAST liên tiếp trong 36 giây và
	//     KHÔNG một dòng COMBAT_CAST_SENT nào trong 12 giây.
	//
	//  2. CON TRỎ CHỖ ĐỨNG QUAY VÒNG TRONG KHI NHÂN VẬT ĐỨNG YÊN.
	//     advanceSpotIfClear đếm quái quanh c.admission.target.Anchor — mà mốc
	//     đó ĐÃ được dời sang chỗ mới ngay khi con trỏ nhảy. Nhân vật chưa tới
	//     nơi nên không nhìn thấy cụm quái ở đó, hostileNPCsNearSpot trả 0, và
	//     6 giây sau (trainingSpotClearDwell) "đã dọn sạch" lại đúng lần nữa.
	//     Bãi 3 chỗ quay hết một vòng 1→2→0 trong 6,5 giây mà chân không nhích.
	//     PT DioBrando (78ed763c77e8) dính đúng thế lúc 15:24:51,988 → 15:24:58,879,
	//     và đó là "tự nhiên đứng im không đánh dù quái rất nhiều" của mục 5.
	//
	// Chốt này là câu trả lời cho cả hai: đã QUYẾT ĐỊNH đi thì đi cho xong —
	// cổng đánh của tuyến luyện cấp đóng (TravellingToSpot), và con trỏ chỗ
	// đứng KHÔNG được nhảy tiếp (advanceSpotIfClear). Luật của người vận hành:
	// đi train thì chạy tới toạ độ rồi mới đánh; PK thì ngược lại, và PK không
	// đi qua đây (phase6PriorityCombatOwner loại nó ra trước).
	//
	// Đáy chống kẹt: trainingSpotMigrateTimeout, cộng với việc mất admission /
	// đổi map đều nhả chốt. Xem settleSpotMigration.
	spotMigrating        bool
	spotMigrateFrom      int
	spotMigrateStartedAt time.Time
	spotMigrateReason    string
	// Cổng tập hợp đội, xem trainingRosterGatherGiveUp.
	rosterGatherSince time.Time
	// rosterGatheredSince là mốc đội hình bắt đầu đủ LIÊN TỤC. Đồng hồ chờ chỉ
	// được xoá sau khi mốc này đủ trainingRosterGatherDwell, để một mẫu nhấp
	// nháy do đồng bộ round-robin không bấm lại đáy ba phút.
	rosterGatheredSince   time.Time
	rosterGatherAbandoned bool

	// rosterGatheredForAdvance là kết quả mới nhất của cổng tập hợp đội, giữ
	// riêng khỏi `ready`. `ready` trả lời "tôi đứng đúng chỗ chưa" và gác việc
	// ĐÁNH; cờ này trả lời "đội đã tụ đủ chưa" và gác việc ĐI sang chỗ kế tiếp.
	rosterGatheredForAdvance bool

	// softGatesLatched: nhân vật ĐÃ ĐỨNG trên bãi luyện của nó rồi.
	//
	// Vì sao phải có, và vì sao bốn phase trước không sửa được lỗi "không tự
	// đánh": evaluateAdmission trộn ĐIỀU KIỆN VÀO với ĐIỀU KIỆN Ở LẠI. Nó chạy
	// lại mỗi nhịp, nên bất kỳ cổng mềm nào chớp tắt một nhịp cũng kéo
	// admission.valid xuống false; Observe thấy vậy liền setPhase(waiting), pha
	// rời active/following, CombatReady() thành false và
	// phase6RawGatherBlockReason trả "training_gathering". Tệ hơn: setPhase gọi
	// resetRosterGather(), tức xoá sạch chính những cái đáy mà các phase trước
	// đã thêm vào để chống kẹt. Cái đáy không bao giờ chạm tới được vì thứ nó
	// canh bị đặt lại trước đó.
	//
	// Đo trên log 25/08/2026 (144 nhân vật, 23:26-23:48):
	//   176 lượt waiting->following  (tới được bãi)
	//    27 lượt vào được active     (15 đội trưởng + 12 follower)
	//    89 lượt bị đá khỏi tuyến vì personal_progression_pending_YOULONG_FAST_COMPLETE
	//    28 lượt vì scheduler_lease_owned_by_OPEN_GOLDEN_FORTUNE_BAGS
	//     0 lượt TRAINING_YOULONG_GATE_ABANDONED (đáy 45 phút chưa bao giờ nổ)
	//     0 gói COMBAT_CAST_SENT trong 22 phút, trong khi BUFF_CAST_SENT là 109.
	// Tức cast engine chạy tốt; chỉ có cổng vào là không bao giờ mở.
	//
	// Chốt này biến các cổng mềm thành CỔNG VÀO: đã đứng trên bãi rồi thì việc
	// chế đồ/mở túi/Du Long chưa xong không đá nhân vật ra nữa. Chỉ thay đổi
	// DANH TÍNH mới được hạ pha — xem trainingHardAdmissionChanged.
	fallbackSpotMap    int32
	fallbackSpotLogged bool

	softGatesLatched  bool
	softGateLatchedAt time.Time
	softGateLogged    bool
}

func NewTrainingController(bot *Bot) *TrainingController {
	return &TrainingController{bot: bot, phase: trainingPhaseDisabled}
}

func (c *TrainingController) Enabled() bool {
	return c != nil && c.bot != nil && c.bot.config.CombatShadow &&
		c.bot.config.CombatCast && c.bot.config.TeamNumber != 0
}

func (c *TrainingController) Observe(snapshot ServerSnapshot, now time.Time) {
	if c == nil {
		return
	}
	// Bot.Tick and all three scheduler adapters share the same tick timestamp.
	// Admission is expensive and authoritative; evaluate it once per tick rather
	// than four times against the identical snapshot.
	if !now.IsZero() && c.lastObservedAt.Equal(now) {
		return
	}
	c.lastObservedAt = now
	// Self-defense owns the whole scheduler while handling an incident. Keep the
	// training phase parked so a temporary map change cannot start a return trip.
	if c.bot != nil && c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		c.ready = false
		return
	}
	if !c.Enabled() {
		c.ready = false
		c.admission = trainingAdmission{reason: "training_disabled"}
		c.setPhase(trainingPhaseDisabled, now, "training_disabled")
		return
	}

	c.refreshDestinationLatch(snapshot, now)

	admission := c.evaluateAdmission(snapshot, now)
	if admission.valid {
		// Chỉ tới đây PT mới được tính vào bảng chia chỗ đứng. Đập nhịp sớm hơn
		// là để một PT còn đang chế đồ trong thành khoá mất bãi víp của PT đã
		// lên tới nơi.
		if target, claimed := c.resolveDestination(snapshot.Character.Level, now, true); claimed {
			admission.target = target
			if c.latchedValid {
				c.latchedTarget = target
			}
		}
	}
	previous := c.admission
	c.admission = admission
	if admission.valid {
		c.admissionValid = now
		if c.bot != nil {
			markTrainingAdmissionValid(c.bot.role, now)
		}
	}
	// [FIX_SPOT_MIGRATION 2026-09-07] Đóng chốt dời chỗ đứng ở ĐÂY, không ở
	// trong lane.
	//
	// Chốt tắt cổng đánh, nên việc nhả nó không được phụ thuộc vào lane nào có
	// được lập lịch hay không. Đặt trong stepRepeat là dựng lại đúng cái bẫy
	// "cái đáy nằm sau chính cánh cổng nó canh": FUTURE_TRAIN_REPEAT bị park vì
	// bất kỳ lý do gì (lease bận, cách ly gói, planner giữ nhân vật) thì chốt
	// không bao giờ được xét lại và nhân vật cấm đánh vĩnh viễn.
	//
	// Observe chạy mỗi nhịp Tick, nên đáy thời gian ở đây là đáy THẬT.
	c.settleSpotMigration(snapshot, now)
	if !admission.valid {
		c.ready = false
		if c.phase != trainingPhaseWaiting || c.phaseReason != admission.reason {
			c.clearPublishedRally()
			c.setPhase(trainingPhaseWaiting, now, admission.reason)
		}
		return
	}

	// So MAP chứ không so chỗ đứng.
	//
	// Đổi chỗ đứng là việc bình thường: hết vòng bãi, hoặc bảng vừa chia lại vì
	// có PT mới lên. Cả hai chỉ cần đi bộ vài trăm MPS, mà một PT có thể được
	// chia chỗ đứng thuộc hai bãi khác nhau trên CÙNG map. Đưa chỗ đứng vào đây
	// là mỗi lần xoay bãi lại kéo cả PT về pha waiting rồi dựng lại rally từ
	// đầu — vòng bãi sẽ không bao giờ chạy hết được một lượt.
	identityChanged := previous.valid && (previous.teamID != admission.teamID ||
		previous.leaderID != admission.leaderID || previous.target.MapID != admission.target.MapID)
	if identityChanged {
		c.ready = false
		c.clearPublishedRally()
		c.setPhase(trainingPhaseWaiting, now, "authoritative_party_changed")
	}
	if c.phase == trainingPhaseDisabled {
		c.setPhase(trainingPhaseWaiting, now, "training_enabled")
	}
	if c.bot.world == nil || c.bot.world.MapTemplateID() != admission.target.MapID {
		c.ready = false
		if !admission.selfLeader {
			// A follower is intentionally allowed to be on the leader's map,
			// not on its independently allocated training map. Keep the phase in
			// delegation so FOLLOW_LEADER/QianKun can close the gap.
			if c.phase != trainingPhaseFollowing {
				c.setPhase(trainingPhaseFollowing, now, "training_follower_following_leader")
			}
		} else if c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing {
			c.setPhase(trainingPhaseWaiting, now, "training_map_changed")
		}
		return
	}
	if c.phase != trainingPhaseActive {
		if !admission.selfLeader && c.phase == trainingPhaseFollowing {
			// Thành viên sẵn sàng đánh khi CHÍNH NÓ đã đứng đúng chỗ: cùng map
			// với đội trưởng và trong dây xích quanh đội trưởng.
			//
			// Bản trước đòi followerRallyAvailable(), tức đòi đội trưởng đã công
			// bố rally. Đó là một phụ thuộc cứng vào việc đội trưởng đi trọn
			// chuyến của nó, và nó hỏng đúng lúc quan trọng nhất. Đo trên log
			// 26/08/2026: chỉ 3 dòng TRAINING_RALLY_READY trong 24 phút cho 36
			// nhân vật, nên gần như mọi thành viên đều CombatReady()=false vĩnh
			// viễn — đúng "PT Tây Độc các nhân vật trừ đội trưởng không đánh một
			// chút nào cả" ở mục 7.
			//
			// Rally vẫn được dùng khi có: nó là bằng chứng mạnh hơn (đội trưởng
			// đã tới đúng mốc bãi). Đứng cạnh đội trưởng là bằng chứng yếu hơn
			// nhưng đủ, và quan trọng là nó KHÔNG phụ thuộc vào ai khác.
			c.ready = c.followerRallyReady(now) || c.followerAtLeaderPost()
			return
		}
		c.ready = false
		return
	}
	// Cổng TẬP HỢP ĐỘI quyết định việc ĐI, không quyết định việc ĐÁNH.
	//
	// configuredRosterWithinLeaderLeash vẫn phải chạy mỗi nhịp vì nó nuôi máy
	// trạng thái của đáy bỏ cuộc (rosterGatherSince / rosterGatheredSince /
	// rosterGatherAbandoned) mà advanceSpotIfClear đọc. Nhưng kết quả của nó
	// KHÔNG còn là điều kiện để ra đòn.
	//
	// Vì sao tách: một cờ `ready` đang gánh hai câu hỏi khác hẳn nhau — "đội đã
	// tụ đủ chưa" (điều kiện để sang chỗ đứng kế tiếp) và "tôi đã đứng đúng chỗ
	// của tôi chưa" (điều kiện để đánh). Gộp lại thì một người đứng đúng vị trí,
	// có quái trong tầm, vẫn phải đứng nhìn chỉ vì đồng đội chưa lên tới.
	//
	// Đo trên log 30/08/2026: 1.257 dòng mang
	// training_detail=training_roster_not_within_leash, và trong 29 nhân vật
	// đánh tốt lượt 1 rồi tắt hẳn ở lượt 2 thì đây là lý do đứng đầu (181/380 =
	// 48%), trong khi nhóm khoẻ mạnh cùng cửa sổ thì training_combat_ready áp
	// đảo. Đáy cũ không cứu được: TRAINING_ROSTER_GATHER_ABANDONED chỉ bắn 53
	// lần vì nó vừa cần 3 phút đồng hồ vừa cần selfSettledAtTrainingAnchor()
	// — mà hàm đó đòi Mover rảnh, nên một nhân vật cứ phải đi lại thì đáy không
	// bao giờ chạm. Cổng đo bằng đồng hồ luôn thủng; cổng đúng là một câu hỏi
	// không có đồng hồ: "tôi đã ở chỗ của tôi chưa".
	c.rosterGatheredForAdvance = c.configuredRosterWithinLeaderLeash()
	c.ready = c.selfAtTrainingAnchor()
	if admission.selfLeader {
		c.refreshRally(now)
		return
	}
}

// selfAtTrainingAnchor cho biết CHÍNH nhân vật này đã đứng trong vành chỗ đứng
// được giao chưa. Đây là điều kiện đúng để ra đòn.
//
// Khác selfSettledAtTrainingAnchor ở đúng một điểm và đó là điểm cốt lõi: hàm
// kia đòi Mover rảnh và không ai giữ làn, vì nó dùng để cho phép BỎ QUA đồng
// đội — một quyết định chỉ được ra khi đã đứng yên hẳn. Còn ra đòn thì không
// cần đứng yên: cổng phase6FreshCastBlockReason đã lo phần "chân đang bận", và
// một nhân vật vừa nhích trong vành vẫn bắn được.
//
// Vành lấy đúng trainingSpotClearRadius — cùng thước với "cụm phải dọn" và với
// phase6TrainingMoveLeashRadius — nên chỗ được phép đứng, chỗ được phép đi tới
// và cụm quái phải dọn là cùng một hình.
func (c *TrainingController) selfAtTrainingAnchor() bool {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.admission.valid ||
		c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return false
	}
	self, known := c.bot.world.Self()
	if !known || self.ID == 0 {
		return false
	}
	return mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		c.admission.target.Anchor) <= float64(trainingSpotClearRadius)
}

func (c *TrainingController) CombatReady() bool {
	return c != nil && c.Enabled() && c.ready &&
		(c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing && !c.admission.selfLeader)
}

// CombatAnchor trả về CHỖ ĐỨNG luyện cấp đang được giao, để dùng làm tâm của
// vành đánh.
//
// Đây là cách plugin tự đánh của client làm (TuDongDanh.lua): nó neo vành vào
// auto_fight_pos — một toạ độ CỐ ĐỊNH — rồi bỏ mọi mục tiêu nằm ngoài
// keep_range tính từ toạ độ đó. Bot đang neo vào VỊ TRÍ ĐỘI TRƯỞNG, và đó là
// hai khác biệt thật:
//
//	Một: vành neo vào đội trưởng thì TRÔI theo đội trưởng. Đội trưởng nhích dần
//	trong lúc đánh, vành nhích theo, cả PT loang dần ra khỏi bãi.
//
//	Hai: vành neo vào đội trưởng cần GÓI TIN mới biết tâm ở đâu. Mất dấu đội
//	trưởng là mất luôn vành — đúng đường sinh ra combat_leader_anchor_unknown và
//	scan_input_reject=leader_position_stale. Một toạ độ cấu hình thì không bao
//	giờ cũ và không bao giờ mất.
//
// Chỉ trả về khi nhân vật đang đứng đúng map của bãi. Ngoài bãi (PK, hoạt động)
// thì không có chỗ đứng nào và nơi gọi tự lui về mốc đội trưởng.
func (c *TrainingController) CombatAnchor() (mapdata.Point, bool) {
	if c == nil || !c.Enabled() || c.bot == nil || c.bot.world == nil {
		return mapdata.Point{}, false
	}
	target, ok := c.admission.target, c.admission.valid
	if !ok && c.DestinationLatched() {
		target, ok = c.latchedTarget, true
	}
	if !ok || target.MapID == 0 || c.bot.world.MapTemplateID() != target.MapID {
		return mapdata.Point{}, false
	}
	return target.Anchor, true
}

// OwnsCombatAdmission cho biết tuyến luyện cấp có đang CẦM LÁI nhân vật không.
//
// Enabled() chỉ nói cấu hình có bật luyện cấp; nó đúng cả khi nhân vật đang
// đứng giữa Tống Kim. Dùng Enabled() làm điều kiện chặn chiến đấu thì mọi hoạt
// động đều thừa hưởng luật đội hình của bãi luyện — mà đúng lúc đó
// evaluateAdmission đã hỏng vì gate khác NORMAL, nên CombatReady() không bao
// giờ true và chiến trường bị khoá vĩnh viễn.
//
// Một hoạt động đang chạy thì hoạt động đó mới là chủ; tuyến luyện cấp lui về
// và không có quyền phát biểu về việc có được đánh hay không.
// Cùng một lý do, một bậc nữa: admission KHÔNG hợp lệ cũng là "không cầm lái".
//
// Một admission hỏng nghĩa là tuyến luyện cấp không có bãi, không có rally,
// không có điểm đến — nó đang không điều khiển nhân vật đi đâu cả. Vẫn để nó
// phủ quyết mọi đòn đánh là để một tác vụ đã nghỉ việc khoá chân người khác.
//
// Đo trên log 26/08/2026: 705 trong 844 dòng PK_IDLE_NO_TARGET mang
// training_detail=training_admission_invalid:* — item_workflow_in_flight (127),
// personal_item_work_actionable (169), personal_progression_pending (98),
// kin/tong_membership_incomplete (114), event_manual_missing (43)... Không lý do
// nào trong số đó nói nhân vật đang bận DI CHUYỂN theo tuyến; chúng chỉ nói nó
// chưa đủ điều kiện để ĐƯỢC GIAO một bãi luyện. Hai câu hỏi khác nhau, một cái
// cổng — đúng kiểu hai thước đo lệch nhau đã gây livelock ở các vòng trước.
//
// DestinationLatched giữ lại phần đúng: nhân vật đang ĐỨNG trên bãi luyện nhờ
// một admission vừa hợp lệ gần đây thì tuyến vẫn còn quyền, kể cả khi admission
// vừa rơi xuống false một nhịp.
func (c *TrainingController) OwnsCombatAdmission(snapshot ServerSnapshot) bool {
	if c == nil || !c.Enabled() {
		return false
	}
	if state := snapshot.ActivityState(); state.Known && !state.Normal() {
		return false
	}
	return c.admission.valid || c.DestinationLatched()
}

func (c *TrainingController) TargetingActive() bool {
	return c != nil && c.Enabled() && c.phase == trainingPhaseActive
}

func (c *TrainingController) NPCOnlyTargeting(now time.Time) bool {
	return c != nil && c.TargetingActive() &&
		(c.bot.selfDefense == nil || !c.bot.selfDefense.OwnsScheduler(now))
}

// OnTrainingRoute cho biết nhân vật ĐANG ở trên tuyến luyện cấp của nó: hoặc
// đang đứng trên bãi, hoặc đang bám đội trưởng trên bãi.
//
// Cơ chế tự vệ dùng nó làm bằng chứng "bị đánh khi đang luyện cấp". Chốt chặt
// hơn RouteOwnsMovement một bậc: chốt kia đúng cả lúc còn đang đi đường, mà bị
// đánh giữa đường thì không phải là bị phá bãi.
func (c *TrainingController) OnTrainingRoute() bool {
	if c == nil || !c.Enabled() {
		return false
	}
	if c.DestinationLatched() {
		return true
	}
	return c.admission.valid &&
		(c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing)
}

// HasTrainingAssignment cho biết nhân vật này có một chỗ đứng luyện cấp để lui
// về. Cơ chế tự vệ dùng nó để không lùa nhân vật về thôn sau một trận PK.
func (c *TrainingController) HasTrainingAssignment() bool {
	return c != nil && c.Enabled() && (c.admission.valid || c.latchedValid)
}

// LeadsRoute cho biết chính nhân vật này là người dẫn tuyến luyện cấp của PT.
// Người dẫn không có ai để bám theo, nên tuyến của nó không bao giờ phải nhường
// làn cho FOLLOW_LEADER.
func (c *TrainingController) LeadsRoute() bool {
	return c != nil && c.Enabled() && c.admission.valid && c.admission.selfLeader
}

func (c *TrainingController) RouteOwnsMovement() bool {
	// A training allocation is shared by the party, but only its leader may
	// drive the route. Followers must leave this lane to FOLLOW_LEADER or the
	// event-specific transport controller.
	return c != nil && c.Enabled() && c.admission.valid && c.admission.selfLeader &&
		c.phase != trainingPhaseFollowing && c.phase != trainingPhaseActive
}

// refreshDestinationLatch ghi lại bãi luyện theo cấu hình ngay khi biết cấp.
//
// Chốt này KHÔNG đi qua evaluateAdmission: nó chỉ cần cấp nhân vật và số PT,
// hai thứ không đổi trong một phiên soak. Nhờ vậy nó vẫn đúng ngay sau khi đổi
// GameServer, lúc mọi ảnh chụp khác còn rỗng.
func (c *TrainingController) refreshDestinationLatch(snapshot ServerSnapshot, now time.Time) {
	if c == nil || !c.Enabled() || !snapshot.Character.LevelKnown {
		return
	}
	target, ok := c.resolveDestination(snapshot.Character.Level, now, false)
	if !ok {
		// Cấp ra ngoài khoảng luyện thì bãi cũ hết hiệu lực thật, phải nhả chốt
		// nếu không nhân vật sẽ không bao giờ về được thôn nhà nữa.
		c.latchedValid = false
		c.latchedLevel = snapshot.Character.Level
		return
	}
	c.latchedTarget = target
	c.latchedValid = true
	c.latchedLevel = snapshot.Character.Level
}

// DestinationLatched cho biết nhân vật đang đứng ĐÚNG trên bãi luyện của nó và
// chốt vẫn còn hạn.
func (c *TrainingController) DestinationLatched() bool {
	if c == nil || !c.Enabled() || !c.latchedValid || c.bot == nil || c.bot.world == nil {
		return false
	}
	if c.bot.world.MapTemplateID() != c.latchedTarget.MapID {
		return false
	}
	// Chưa từng có admission hợp lệ thì nhân vật không tới đây theo tuyến luyện
	// cấp; đừng giữ nó lại.
	//
	// "Chưa từng" phải tính theo NHÂN VẬT chứ không theo lượt vào game: chuyến
	// đi ra bãi luyện cắt qua biên GameServer nên phiên đang đứng trên bãi gần
	// như luôn là một phiên MỚI, với admissionValid rỗng. Xem
	// processTrainingAdmissionMarks.
	validAt := c.admissionValid
	if validAt.IsZero() && c.bot != nil {
		if remembered, known := recallTrainingAdmissionValid(c.bot.role); known {
			validAt = remembered
		}
	}
	if validAt.IsZero() || c.lastObservedAt.IsZero() {
		return false
	}
	return c.lastObservedAt.Sub(validAt) <= trainingLatchGrace
}

// OwnsDestination trả lời câu hỏi: "tuyến luyện cấp có đang quyết định nhân vật
// này ĐỨNG Ở ĐÂU không?"
//
// Đây KHÔNG phải cùng câu hỏi với BlocksLeaderTeleport, và trộn hai câu là lỗi
// đã đo được. BlocksLeaderTeleport hỏi "có được huỷ Càn Khôn Phù gọi về đội
// trưởng không", nên với một THÀNH VIÊN nó phải trả false — chặn ở đó sẽ bỏ rơi
// thành viên lại map cũ khi đội trưởng đã đi. Nhưng RETURN_TO_HOME_MAP thì
// ngược hẳn: nó kéo nhân vật RỜI đội, và với một thành viên đang bám đội trưởng
// trên bãi luyện thì câu trả lời đúng phải là "không được".
//
// Bản trước dùng chung BlocksLeaderTeleport cho cả hai, nên dòng
// `c.admission.valid && !c.admission.selfLeader -> return false` mở toang cửa
// cho chuyến về thôn. Đo trên log 26/08/2026: 57 dòng ORG_TRAVEL_MAP_TIMEOUT,
// TẤT CẢ mang task_id=RETURN_TO_HOME_MAP, đi từ map bãi luyện về thành
// (107->27 ba mươi ba lần, 107->25 mười lần, 108->28 năm lần, 112->1 năm lần,
// 110->24 bốn lần); và 31/32 dòng PK_IDLE_NO_TARGET có
// movement_lease_held_by:RETURN_TO_HOME_MAP nằm NGOÀI vùng an toàn kèm
// training_owns_admission=true. Vì bãi luyện và thành nằm trên hai GameServer
// khác nhau nên mỗi vòng như vậy là một phiên TCP mới — 165 dòng
// SOAK_SESSION_END reason=gs_exchange, 201 lượt vào game cho 36 nhân vật. Đó
// đúng là "một đợt disconnect của các thành viên trong team trong lúc đang
// train" ở mục 2.
//
// Vẫn có đáy: khi admission hỏng thì quyền chỉ còn kéo dài đúng
// trainingLatchGrace của DestinationLatched, nên một nhân vật thật sự hết việc
// trên bãi vẫn về được thôn.
func (c *TrainingController) OwnsDestination() bool {
	if c == nil || !c.Enabled() {
		return false
	}
	if c.admission.valid {
		switch c.phase {
		case trainingPhaseWaiting, trainingPhaseTraveling, trainingPhaseFollowing, trainingPhaseActive:
			return true
		}
	}
	return c.DestinationLatched()
}

// TravellingToSpot cho biết ĐỘI TRƯỞNG đang trên đường tới chỗ đứng luyện cấp
// chứ chưa tới nơi.
//
// Đây là ranh giới giữa hai luật khác hẳn nhau mà người vận hành nói rõ:
//
//	Đi luyện cấp: phải CHẠY LÊN TỚI TOẠ ĐỘ rồi mới bắt đầu đánh. Gặp quái dọc
//	đường thì đi tiếp, không dừng lại.
//
//	Hoạt động PK (Tống Kim, world boss, tự vệ): thấy địch là đánh ngay. Luật này
//	đúng và không được đụng tới — nơi gọi tự loại nó ra bằng
//	phase6PriorityCombatOwner.
//
// Vì sao KHÔNG dùng pha của máy trạng thái: pha `traveling` chỉ phủ chuyến đi
// sang MAP luyện cấp. Chặng chạy tới TOẠ ĐỘ nằm ở cuối stepMoveRoute và chạy
// trong lúc pha vẫn là `active` — advanceSpotIfClear đổi chỗ đứng mà không đụng
// tới pha. Đó chính là lỗ hổng: đội trưởng nhận chỗ đứng mới, bắt đầu đi, mà
// cổng chiến đấu vẫn mở.
//
// Đo trên log 30/08/2026, TâyĐộc đi từ chỗ đứng 0 sang chỗ đứng 1: 301 chặng
// MOVE_ARRIVED xen kẽ COMBAT_CAST_SENT trong 27 phút — đi một chặng, dừng đánh,
// lại đi một chặng. Cổng miễn trừ `stationary` không cứu được vì giữa hai chặng
// Mover rảnh, nên nhân vật luôn "đứng yên" đúng vào lúc bị hỏi.
//
// Dùng atRallyAnchor — CHÍNH thước đo mà stepMoveRoute dùng để kết luận "đã tới
// nơi" — nên hai bên không thể lệch nhau, và không có đồng hồ nào ở đây.
//
// Chỉ áp cho ĐỘI TRƯỞNG. Thành viên đứng ở ô đội hình cách đội trưởng tới
// formationCombatStandoff (248 MPS), xa hơn ArriveRadius, nên hỏi atRallyAnchor
// cho họ là cấm đánh vĩnh viễn. Việc "thành viên đã vào đội hình chưa" vốn đã do
// cổng tập hợp phía dưới trả lời.
//
// Đáy chống kẹt: stepMoveRoute vẫn đang cầm lái Mover đi tới nơi; đường hỏng thì
// nó trả training_rally_path_failed và watchdog reset; admission hỏng thì cổng
// tự mở.
func (c *TrainingController) TravellingToSpot(snapshot ServerSnapshot) bool {
	if c == nil || !c.Enabled() || !c.admission.valid || !c.admission.selfLeader {
		return false
	}
	// [FIX_SPOT_MIGRATION 2026-09-07] ĐANG DỜI CHỖ ĐỨNG THÌ KHÔNG ĐÁNH, và vế
	// này phải nằm TRƯỚC chốt pha ngay bên dưới.
	//
	// Chốt pha (active/following → false) sinh ra để đội trưởng đã tới bãi còn
	// ra được đòn, và nó đúng cho việc đó. Nhưng chặng dời chỗ đứng chạy TRONG
	// pha active, nên chốt pha nuốt luôn cả chặng ấy — đó chính là lỗ hổng đã
	// đo được: 21 dòng COMBAT_DISMOUNT_FOR_CAST giằng co với lệnh lên ngựa của
	// chuyến đi, 12 giây không ra một đòn nào. Xem trường spotMigrating.
	//
	// Vì sao hỏi bằng CHỐT chứ không bằng vị trí: atRallyAnchor bật/tắt theo
	// từng bước chân, còn "đã quyết định đi sang chỗ khác" là một quyết định có
	// điểm bắt đầu và điểm kết thúc rõ ràng. Chốt có đáy thời gian riêng nên nó
	// không thể giữ cổng đóng vĩnh viễn.
	if c.spotMigrating {
		return true
	}
	// CHUYẾN ĐI TỚI BÃI đã kết thúc thì chốt này hết việc.
	//
	// Vì sao phải chốt theo PHA chứ không chỉ theo vị trí: atRallyAnchor hỏi
	// "có đang đứng trong bán kính 160 MPS quanh mốc bãi không". Sau khi đội
	// trưởng đã tới nơi, chính chiến đấu kéo nó ra khỏi bán kính đó —
	// FUTURE_COMBAT_APPROACH tiến vào mục tiêu, rồi advanceSpotIfClear dời mốc
	// sang chỗ đứng kế tiếp. Mỗi lần như vậy vị ngữ này bật lại và cấm đánh,
	// nên đội trưởng vĩnh viễn không ra đòn.
	//
	// Số đo trên log 30/08/2026 (6 PT, 36 nhân vật, 35 phút): mỗi đội trưởng
	// bắn 14–100 gói COMBAT_CAST_SENT trong khi thành viên bắn 155–520; và
	// 230/288 dòng PK_IDLE_WITH_TARGET của các đội trưởng mang đúng
	// block_reason=training_travel_to_spot, tất cả ở stage=fresh_fence với
	// mover_busy=false và movement_owner rỗng — tức đứng yên, có mục tiêu, không
	// ai giữ làn di chuyển, và vẫn bị cấm đánh.
	//
	// Pha active/following là bằng chứng ĐÃ TỚI: setPhase chỉ đưa vào hai pha
	// này khi nhân vật đứng trên bãi của nó (xem softGatesLatched). Trong hai
	// pha đó, việc đứng lệch mốc do đánh nhau là hành vi ĐÚNG, và dây xích di
	// chuyển (phase6TrainingMoveLeashRadius) mới là thứ giới hạn nó — không phải
	// một lệnh cấm đánh.
	if c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing {
		return false
	}
	return !c.atRallyAnchor(snapshot)
}

// BlocksLeaderTeleport keeps QianKun recall from overriding the authoritative
// training destination. Same-map follow remains available in Following/Active.
func (c *TrainingController) BlocksLeaderTeleport() bool {
	if c == nil || !c.Enabled() {
		return false
	}
	// A follower's training destination is not authoritative movement. Blocking
	// QianKun here strands it on the old map while the leader has already moved.
	if c.admission.valid && !c.admission.selfLeader {
		return false
	}
	if c.admission.valid {
		switch c.phase {
		case trainingPhaseWaiting, trainingPhaseTraveling, trainingPhaseFollowing, trainingPhaseActive:
			return true
		}
	}
	// Đã ĐỨNG trên bãi luyện thì không ai được kéo đi, kể cả khi admission vừa
	// rơi xuống false. Một chuyến về thôn ở đây không sửa được gì — nó chỉ đổi
	// GameServer, xoá sạch ảnh chụp, rồi nhịp sau lại phải đi ngược ra.
	return c.DestinationLatched()
}

// CombatBlockDetail nói CHÍNH XÁC vì sao tuyến luyện cấp chưa cho đánh.
//
// Vì sao cần: phase6RawGatherBlockReason trước đây trả đúng một chuỗi
// "training_gathering" cho cả ba nguyên nhân khác hẳn nhau — chưa tới bãi, tới
// rồi nhưng pha chưa active, và active nhưng đội chưa tụ. Ba cái đó cần ba cách
// sửa khác nhau, mà log thì chỉ in ra một cái tên. Bốn phase liên tiếp đã sửa
// nhầm sang cổng tập hợp đội trong khi số liệu 25/08/2026 cho thấy nguyên nhân
// thật là pha không bao giờ vào nổi active (176 lượt tới bãi, 27 lượt active).
//
// Một dòng log nói sai tên thủ phạm thì đắt hơn hẳn không có dòng nào.
func (c *TrainingController) CombatBlockDetail() string {
	if c == nil {
		return "training_controller_unavailable"
	}
	if !c.Enabled() {
		return "training_disabled"
	}
	if !c.admission.valid {
		return "training_admission_invalid:" + c.admission.reason
	}
	// Cùng một vị ngữ với CombatReady, không được hẹp hơn.
	//
	// CombatReady cho phép một THÀNH VIÊN đánh ngay trong pha following — nó chỉ
	// đang giao làn di chuyển cho FOLLOW_LEADER, chứ không phải chưa tới bãi.
	// Bản cũ ở đây chỉ so `phase != active`, nên mọi dòng chẩn đoán của một
	// thành viên đang đánh bình thường vẫn mang
	// training_phase_not_active:following:*. Đo trên log 26/08/2026: 392 trong
	// 1.264 dòng PK_IDLE mang đúng chuỗi đó, và 6 trong 8 nhân vật không ra đòn
	// nào có nó đứng đầu bảng — trong khi lý do thật của cả tám là safe_zone.
	//
	// Đây đúng cái bẫy ghi ở đầu hàm này: một dòng log nói sai tên thủ phạm thì
	// đắt hơn hẳn không có dòng nào.
	if c.phase != trainingPhaseActive &&
		!(c.phase == trainingPhaseFollowing && !c.admission.selfLeader) {
		return "training_phase_not_active:" + string(c.phase) + ":" + c.phaseReason
	}
	if !c.ready {
		return "training_self_not_at_assigned_spot"
	}
	return ""
}

func (c *TrainingController) AdmissionBlockReason() string {
	if c == nil || !c.Enabled() || c.CombatReady() {
		return ""
	}
	if c.admission.reason != "" {
		return "training_" + c.admission.reason
	}
	if c.phase == trainingPhaseActive && !c.ready {
		return "training_self_not_at_assigned_spot"
	}
	return "training_route_not_active:" + string(c.phase)
}

func (c *TrainingController) OnMapChanged(now time.Time) {
	if c == nil {
		return
	}
	if c.bot != nil && c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		return
	}
	c.ready = false
	c.resetRosterGather()
	// [FIX_SPOT_MIGRATION 2026-09-07] Đổi map thì chuyến dời chỗ đứng trong bãi
	// cũ hết nghĩa. Không nhả ở đây thì chốt theo nhân vật sang map mới và cấm
	// nó đánh cho tới khi hết hạn.
	c.endSpotMigration(now, "map_changed")
	if c.admission.valid && c.bot != nil && c.bot.world != nil &&
		c.bot.world.MapTemplateID() != c.admission.target.MapID &&
		(c.phase == trainingPhaseActive || c.phase == trainingPhaseFollowing) {
		c.setPhase(trainingPhaseWaiting, now, "map_changed")
	}
}

func (c *TrainingController) Close(now time.Time) {
	if c == nil {
		return
	}
	c.ready = false
	c.clearPublishedRally()
	c.endSpotMigration(now, "session_close")
	// Đội trưởng rời cuộc thì cả PT không luyện được nữa: trả bãi ngay cho PT
	// còn online thay vì để trống tới hết trainingGroundLeaseTTL. Thành viên
	// thường thì không trả — PT vẫn đang đứng trên bãi đó.
	if c.admission.selfLeader && c.bot != nil {
		trainingBoardRelease(c.bot.config.TeamNumber)
	}
	c.setPhase(trainingPhaseDisabled, now, "session_close")
}

func (c *TrainingController) evaluateAdmission(snapshot ServerSnapshot, now time.Time) trainingAdmission {
	admission := trainingAdmission{}
	if !snapshot.Character.LevelKnown {
		admission.reason = "level_snapshot_unknown"
		return admission
	}
	// Bước xét chỉ XEM bảng chia, không giữ chỗ: giữ chỗ là việc của PT đã được
	// nhận vào vòng luyện, xem claimSpots.
	target, ok := c.resolveDestination(snapshot.Character.Level, now, false)
	if !ok {
		admission.reason = fmt.Sprintf("level_%d_has_no_authoritative_route", snapshot.Character.Level)
		return admission
	}
	admission.target = target
	if activity := snapshot.ActivityState(); !activity.Known {
		admission.reason = "activity_snapshot_unknown"
		return admission
	} else if !activity.Normal() {
		admission.reason = "activity_gate_" + string(activity.Gate)
		return admission
	}
	if c.bot.organizer == nil || !c.bot.organizer.Active() || c.bot.organizer.coordinator == nil {
		admission.reason = "organization_coordinator_unavailable"
		return admission
	}
	// CỔNG MỀM. Chỉ hỏi khi nhân vật CHƯA đứng trên bãi — xem softGatesLatched.
	//
	// Mọi thứ dưới đây là "việc cá nhân chưa xong": chế đồ, cường hoá, phi
	// phong, mở túi, Du Long, việc của tổ chức. Chúng là lý do chính đáng để
	// CHƯA cho một nhân vật đi luyện cấp, nhưng không bao giờ là lý do để lôi
	// một nhân vật ĐANG đứng cạnh quái ra khỏi bãi. Kéo ra rồi thì nó phải đi
	// lại từ đầu, và vòng đó lặp mãi vì cổng mềm nào cũng chớp tắt theo nhịp
	// lease/ảnh chụp.
	if !c.softGatesLatched {
		if reason := softReason(snapshot, c, now, target); reason != "" {
			admission.reason = reason
			return admission
		}
	}

	team, reason := c.authoritativeConfiguredTeam(snapshot)
	if reason != "" {
		admission.reason = reason
		return admission
	}
	admission.valid = true
	admission.teamID = team.TeamID
	admission.leaderID = team.LeaderID
	// Chỉ đếm người ĐANG ONLINE và ĐANG Ở CÙNG MAP vào vòng leash.
	//
	// Người offline không có thực thể trong thế giới. Người online nhưng đang ở
	// map khác cũng vậy: gsworld chỉ thấy thực thể trong tầm nhìn của map hiện
	// tại, nên EntityByPlayerID luôn trả false cho họ và cổng leash không bao
	// giờ đóng được. Đưa họ vào danh sách là biến "một người còn đang đi đường"
	// thành "cả PT đứng im".
	//
	// MapID == 0 nghĩa là ảnh chụp tổ đội chưa biết map của người đó; giữ lại vì
	// chưa biết thì chưa có bằng chứng loại trừ, và đáy ở
	// configuredRosterWithinLeaderLeash lo phần còn lại.
	admission.memberIDs = make([]uint32, 0, len(team.Members))
	for _, member := range team.Members {
		if !member.Online || member.PlayerID == 0 {
			continue
		}
		if member.MapID != 0 && int32(member.MapID) != target.MapID {
			continue
		}
		admission.memberIDs = append(admission.memberIDs, member.PlayerID)
	}
	admission.selfLeader = snapshot.Character.RoleIDKnown &&
		snapshot.Character.RoleID != 0 && snapshot.Character.RoleID == team.LeaderID
	return admission
}

// softReason gom mọi CỔNG MỀM của tuyến luyện cấp vào một chỗ.
//
// "Mềm" nghĩa là: đủ lý do để chưa cho ĐI, không đủ lý do để bắt VỀ. Danh sách
// này từng nằm thẳng trong evaluateAdmission và vì vậy được hỏi lại mỗi nhịp kể
// cả khi nhân vật đã đứng trên bãi — xem softGatesLatched để biết hậu quả đo
// được.
func softReason(snapshot ServerSnapshot, c *TrainingController, now time.Time,
	target trainingDestination) string {
	if reason := postForgeCombatProfileBlockReason(snapshot, c.bot); reason != "" {
		return reason
	}
	if reason := c.eventEquipmentGateBlock(snapshot); reason != "" {
		return reason
	}
	if reason := requiredSocialProfileBlockReason(snapshot, c.bot); reason != "" {
		return reason
	}
	if settled, taskID := c.profileWorkSettled(); !settled {
		return "profile_task_pending_" + string(taskID)
	}
	if c.bot.planner != nil && (c.bot.planner.Blocking() || c.bot.planner.MandatoryPending(now)) {
		return "mandatory_skill_planner_pending"
	}
	if reason := c.itemWorkflowBlock(); reason != "" {
		return reason
	}
	if reason := c.personalProgressionBlock(snapshot); reason != "" {
		return reason
	}
	if reason := c.maintenanceRetryBlock(snapshot, target); reason != "" {
		return reason
	}
	if !c.bot.organizer.MembershipKnown() {
		return "organization_membership_unknown"
	}
	if c.bot.organizer.RitualActive() {
		return "organization_ritual_active"
	}
	// Hảo hữu không nằm trên đường chặn. Xem organizationTaskBlocksProgress.
	if pending, reason := c.bot.organizer.TaskPending(now); pending &&
		organizationTaskBlocksProgress(reason) {
		return "organization_task_pending_" + reason
	}
	return ""
}

// profileWorkSettled keeps training behind the finite character-state work.
// These tasks reconcile from authoritative snapshots and therefore become
// terminal without needing a separate runtime profile or ENV switch.
func (c *TrainingController) profileWorkSettled() (bool, TaskID) {
	if c == nil {
		return false, TaskIDRepairEquipment
	}
	return requiredCharacterProfileWorkSettled(c.bot)
}

func (c *TrainingController) onboardingSettled() (bool, TaskID) {
	if c == nil {
		return false, TaskIDOnboardGrantItems
	}
	return requiredCharacterProfileWorkSettled(c.bot)
}

// personalProgressionBlock giữ luyện cấp SAU chuỗi việc cá nhân.
//
// Thứ tự yêu cầu: nhập môn -> chế đồ -> mặc đồ -> cường hoá -> phi phong -> Mật
// Thất Du Long -> mới ra bãi luyện. itemWorkflowBlock() chỉ hỏi "có giao dịch
// vật phẩm nào ĐANG BAY không", nên nó mở ngay trong khe nghỉ giữa hai bước và
// không hề đo tiến độ. Đó là lý do log phase18 thấy TiêuPhong ra bãi luyện lúc
// 18:03:38 trong khi BUY_MANTLE còn PARKED và chưa có một sự kiện FORGE_ENHANCE
// nào — đúng báo cáo "chưa hoàn thành info mà đã ra luyện công rồi".
//
// Training is idle work. It never bypasses an unfinished personal workflow,
// even when that workflow has been waiting for a long time.
func (c *TrainingController) personalProgressionBlock(snapshot ServerSnapshot) string {
	if c == nil || c.bot == nil {
		return "personal_progression_runtime_unavailable"
	}
	// Việc CÒN LÀM ĐƯỢC NGAY chặn ở MỌI bậc của làn sóng, kể cả complete.
	//
	// Đây là chốt duy nhất trong chuỗi này không đi qua một cái đồng hồ nào, và
	// phải như vậy. Làn sóng tiến trình đẩy bậc đi tiếp sau 120 giây bất kể việc
	// xong hay chưa, còn eventEquipmentGateBlock thì mở sau 15 phút — hai cái đáy
	// đó cộng lại làm cổng luyện cấp thực tế luôn mở. Đo trên log 25/08/2026:
	// không một dòng `personal_progression_wait:complete` nào trong 28 phút,
	// trong khi LiuKang ra bãi với 18 viên huyền tinh và giáp cấp 70 ở cấp 80.
	//
	// Xem personalItemWorkActionable để biết vì sao chốt này không khoá chết
	// được: nó tự tắt khi việc xong, và reconcileHomeReturn dùng chính nó làm
	// bằng chứng để đưa nhân vật về chỗ làm được việc.
	if reason := c.bot.botPersonalItemWorkActionable(snapshot); reason != "" {
		return "personal_item_work_actionable:" + reason
	}
	if c.bot.progressionWaveStage != 0 {
		// [FIX_INFO_COMPLETION_PROOF 2026-09-08] Phải xong cả cường hóa và
		// lượt phi phong sau Du Long mới được rời thành đi train.
		if c.bot.progressionWaveStage < progressionWaveComplete {
			return "personal_progression_pending:" + c.bot.progressionWaveStage.String()
		}
		// Sau lượt info đầu tiên vẫn đối soát Du Long khi chuyển ngày.
		//
		// Bản cũ trả rỗng ngay khi làn sóng tới bậc complete. Mà làn sóng đi tiếp
		// được cả khi bước chưa xong — nó có hạn chờ riêng — nên chỉ cần bước
		// Du Long quá hạn là cổng train mở toang dù task còn PARKED. Đúng cái
		// đã thấy trên log 24/08/2026.
		return c.youlongGateBlock()
	}
	taskID, detail, pending := personalItemWorkGap(c.bot, snapshot)
	if pending {
		return "personal_progression_pending_" + string(taskID) + ":" + detail
	}
	if reason := mandatorySkillProfileBlockReason(snapshot, c.bot); reason != "" {
		return "personal_progression_pending_mandatory_skills:" + reason
	}
	return c.youlongGateBlock()
}

// eventEquipmentGateBlock là cổng trang bị hoạt động, CÓ ĐÁY.
//
// requiredEventEquipmentBlockReason vẫn là thước đo duy nhất về việc phi phong,
// bí kíp và trận pháp đã đủ chưa — cổng vào hoạt động (Du Long, Tống Kim, thẻ
// bài) vẫn dùng nó nguyên vẹn và vẫn chặn cứng. Riêng LUYỆN CẤP thì không:
// luyện cấp là việc nền, thiếu một món trang bị chỉ làm nó chậm đi chứ không
// làm nó sai, còn đứng im thì hỏng hoàn toàn.
//
// Đồng hồ đo LIÊN TỤC theo một lý do: đổi lý do (mantle -> manual -> formation)
// là có tiến triển thật, nên đồng hồ đặt lại. Chỉ khi cùng một lý do đứng yên
// quá trainingEventEquipmentGiveUp thì mới coi là hỏng và mở cổng.
func (c *TrainingController) eventEquipmentGateBlock(snapshot ServerSnapshot) string {
	if c == nil || c.bot == nil {
		return ""
	}
	reason := requiredEventEquipmentBlockReason(snapshot)
	now := c.lastObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	// Cùng lý do với cổng Du Long: đáy 15 phút mà phiên chỉ sống vài phút thì
	// đáy không bao giờ tới. Đồng hồ phải sống theo VAI, không theo phiên.
	clock, durable := c.gateClock(now)
	if reason == "" {
		c.equipmentGateSince = time.Time{}
		c.equipmentGateReason = ""
		c.equipmentGateAbandoned = false
		if durable && (clock.equipmentReason != "" || clock.equipmentGaveUp) {
			clock.equipmentSince = time.Time{}
			clock.equipmentReason = ""
			clock.equipmentGaveUp = false
			storeTrainingGateClock(c.bot.role, clock)
		}
		return ""
	}
	since, lastReason, gaveUp := c.equipmentGateSince, c.equipmentGateReason, c.equipmentGateAbandoned
	if durable {
		since, lastReason, gaveUp = clock.equipmentSince, clock.equipmentReason, clock.equipmentGaveUp
	}
	if lastReason != reason {
		lastReason = reason
		since = now
		gaveUp = false
	}
	if since.IsZero() {
		since = now
	}
	blocked := reason
	if gaveUp || now.Sub(since) >= trainingEventEquipmentGiveUp {
		if !gaveUp {
			gaveUp = true
			if c.bot.log != nil {
				c.bot.log.Event("TRAINING_EQUIPMENT_GATE_ABANDONED",
					"team_number", c.bot.config.TeamNumber, "block_reason", reason,
					"durable_clock", durable,
					"waited", now.Sub(since).String(), "outbound", false)
			}
		}
		blocked = ""
	}
	c.equipmentGateSince, c.equipmentGateReason, c.equipmentGateAbandoned = since, lastReason, gaveUp
	if durable {
		clock.equipmentSince, clock.equipmentReason, clock.equipmentGaveUp = since, lastReason, gaveUp
		storeTrainingGateClock(c.bot.role, clock)
	}
	return blocked
}

// youlongGateBlock là cổng "xong Mật Thất Du Long mới được đi luyện cấp".
//
// Cổng đóng cho tới khi task Du Long có kết luận TERMINAL trong ngày: xong
// (DONE_FOR_PERIOD) hoặc không áp dụng cho vai này (NOT_APPLICABLE). PARKED
// không tính — xem youlongSettledForDay.
//
// Có đáy, và đáy phải có: đồng hồ chỉ bắt đầu chạy khi MỌI việc trước Du Long đã
// xong, tức đúng lúc nhân vật thật sự chỉ còn chờ Du Long. Nếu quá
// trainingYoulongGiveUp mà task vẫn không ra được kết luận nào thì thứ hỏng nằm
// ngoài Du Long, và giữ cả hạm đội đứng im thêm cũng không sửa được nó — ghi một
// dòng log rồi cho đi luyện cấp. Không có đáy này thì một lần server ngừng trả
// biên nhận chế đồ là khoá chết cả fleet tới hết phiên.
// trainingServerDay trả ngày theo đồng hồ SERVER, rỗng khi chưa biết.
func (c *TrainingController) trainingServerDay(now time.Time) string {
	if c == nil || c.bot == nil || c.bot.serverClock == nil {
		return ""
	}
	snapshot := c.bot.serverClock.Snapshot(now)
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return ""
	}
	return snapshot.ServerTime.Format("20060102")
}

// gateClock đọc đồng hồ bền của vai này. Khi chưa biết ngày server hoặc chưa
// biết tên vai thì lui về trạng thái trên controller như cũ.
func (c *TrainingController) gateClock(now time.Time) (trainingGateClock, bool) {
	if c == nil || c.bot == nil || c.bot.role == "" {
		return trainingGateClock{}, false
	}
	day := c.trainingServerDay(now)
	if day == "" {
		return trainingGateClock{}, false
	}
	return loadTrainingGateClock(c.bot.role, day), true
}

func (c *TrainingController) youlongGateBlock() string {
	if c == nil || c.bot == nil {
		return ""
	}
	now := c.lastObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	clock, durable := c.gateClock(now)

	// Đã XONG một lần trong ngày thì CHỐT LẠI, không hỏi lại nữa.
	//
	// youlongSettledForDay() đọc trạng thái HIỆN TẠI của task trong scheduler và
	// chỉ nhận DONE_FOR_PERIOD/NOT_APPLICABLE. Trạng thái đó rơi lại xuống PARKED
	// ngay nhịp sau khi một lease khác đi qua: log 25/08/2026 đếm 2.619 lượt
	// YOULONG_FAST_COMPLETE vào DONE_FOR_PERIOD xen kẽ 2.293 lượt PARKED vì
	// youlong_item_workflow_in_flight và 1.446 lượt vì OPEN_GOLDEN_FORTUNE_BAGS.
	// Mỗi lần rơi lại là một lần cổng luyện cấp đóng sập.
	//
	// Xong rồi thì xong: một ngày chỉ đi Du Long một lượt.
	if c.bot.youlongSettledForDay() {
		if durable && !clock.youlongSettled {
			clock.youlongSettled = true
			clock.youlongSince = time.Time{}
			clock.youlongAbandon = false
			storeTrainingGateClock(c.bot.role, clock)
		}
		c.youlongGateSince = time.Time{}
		c.youlongGateAbandoned = false
		return ""
	}
	if durable && clock.youlongSettled {
		return ""
	}

	since := c.youlongGateSince
	abandoned := c.youlongGateAbandoned
	if durable {
		since, abandoned = clock.youlongSince, clock.youlongAbandon
	}
	if since.IsZero() {
		since = now
	}
	if !abandoned && now.Sub(since) < trainingYoulongGiveUp {
		c.youlongGateSince = since
		if durable {
			clock.youlongSince = since
			storeTrainingGateClock(c.bot.role, clock)
		}
		return "personal_progression_pending_" + string(TaskIDYoulongVisit)
	}
	if !abandoned {
		abandoned = true
		if c.bot.log != nil {
			status := "unregistered"
			if c.bot.scheduler != nil {
				if state, exists := c.bot.scheduler.State(TaskIDYoulongVisit); exists {
					status = string(state.Status)
				}
			}
			c.bot.log.Event("TRAINING_YOULONG_GATE_ABANDONED",
				"team_number", c.bot.config.TeamNumber,
				"waited", now.Sub(since).String(),
				"durable_clock", durable,
				"youlong_status", status, "outbound", false)
		}
	}
	c.youlongGateSince = since
	c.youlongGateAbandoned = abandoned
	if durable {
		clock.youlongSince, clock.youlongAbandon = since, abandoned
		storeTrainingGateClock(c.bot.role, clock)
	}
	return ""
}

func (c *TrainingController) itemWorkflowBlock() string {
	if c.bot.itemWorkflowInFlight() || c.bot.forge != nil && c.bot.forge.Active() {
		return "item_workflow_in_flight"
	}
	if c.bot.scheduler == nil {
		return "scheduler_unavailable"
	}
	leases := c.bot.scheduler.Leases()
	for _, lease := range []TaskLease{leases.ItemLease, leases.DialogLease} {
		if lease.Held() && !trainingTaskID(lease.Owner) {
			return "scheduler_lease_owned_by_" + string(lease.Owner)
		}
	}
	return ""
}

func (c *TrainingController) maintenanceRetryBlock(snapshot ServerSnapshot, target trainingDestination) string {
	if c == nil || c.bot == nil || c.bot.scheduler == nil || c.bot.world == nil ||
		c.bot.world.MapTemplateID() == target.MapID {
		return ""
	}
	safe, known := snapshot.SafeZoneState()
	if !known || !safe {
		return ""
	}
	checks := []struct {
		id      TaskID
		pending bool
	}{
		{TaskIDEnhanceEquipment, snapshot.Crafting.NextEnhancement != nil},
		{TaskIDConvertCrystals, snapshot.Crafting.NextCrystalExchange != nil},
	}
	for _, check := range checks {
		if !check.pending {
			continue
		}
		state, exists := c.bot.scheduler.State(check.id)
		if exists && state.RetryCount > 0 &&
			(state.Status == TaskStatusFailedRetryable || state.Status == TaskStatusCooldown) {
			return "maintenance_retry_pending_" + string(check.id)
		}
	}
	return ""
}

func (c *TrainingController) taskBlockReason(now time.Time) string {
	if c == nil || c.bot == nil {
		return "training_controller_unavailable"
	}
	if c.bot.selfDefense != nil && c.bot.selfDefense.OwnsScheduler(now) {
		return "self_defense_active"
	}
	if c.bot.contextGate != nil {
		state := c.bot.contextGate.State()
		if state.Held() {
			return "runtime_context_owned_by:" + string(state.Owner)
		}
	}
	// [FIX_TRAIN_BHD_LEASE_TRAP 2026-09-07] Đứng trong bản đồ Bạch Hổ Đường thì
	// tuyến luyện cấp phải NHẢ LÀN, không được giữ.
	//
	// Traveler.TickTo chặn cứng mọi chuyến khi map hiện tại là bản đồ Bạch Hổ
	// Đường (traveler.go:148-153) và trả true KHÔNG kèm lỗi. stepMoveRoute đọc
	// "không lỗi, chưa tới map đích" thành WAITING_RECEIPT + RetainLeases và lặp
	// mãi: đo trên log 2026-09-07 bot p11880-s000002 ở map 225 "Đại điện" từ
	// 22:01 tới cuối log 22:11 với action/movement/item lease đều thuộc
	// FUTURE_TRAIN_MOVE_ROUTE, steps_top FUTURE_TRAIN_MOVE_ROUTE:233 mà
	// legs_sent=0, paths=0, teleports=0. RETURN_TO_HOME_MAP nằm cạnh ở trạng
	// thái READY suốt 300 giây (TASK_BUSINESS_STUCK) vì không giành nổi làn.
	//
	// Đường ra khỏi bản đồ sự kiện là xa phu của chính hoạt động
	// (FUTURE_BHD_EXIT), không phải tuyến luyện cấp. Nhả làn để nó chạy được.
	if c.bot.world != nil && baiHuTangMap(c.bot.world.MapTemplateID()) {
		return "inside_bai_hu_tang_map"
	}
	return ""
}

func (c *TrainingController) authoritativeConfiguredTeam(snapshot ServerSnapshot) (TeamSnapshot, string) {
	team := snapshot.Organization.Team
	if !team.Meta.Known || !team.PurposeKnown {
		return TeamSnapshot{}, "team_snapshot_unknown"
	}
	if !team.InTeam || team.TeamID == 0 || team.LeaderID == 0 {
		return TeamSnapshot{}, "configured_team_not_assembled"
	}
	if team.Purpose != TeamPurposeNormalGroup {
		return TeamSnapshot{}, "team_purpose_" + string(team.Purpose)
	}
	catalog := c.bot.organizer.coordinator.Catalog()
	if catalog == nil {
		return TeamSnapshot{}, "organization_catalog_unavailable"
	}
	spec, ok := catalog.Team(c.bot.config.TeamNumber)
	if !ok || spec == nil || len(spec.MemberNames) == 0 {
		return TeamSnapshot{}, "configured_team_missing"
	}
	// Đủ NGƯỜI ĐANG ONLINE là đi luyện được; không đòi đủ cả sáu.
	//
	// Bản cũ đòi len(team.Members) == len(spec.MemberNames) và từ chối ngay khi
	// có một người offline. Một nhân vật kẹt ở bước chế đồ hay rớt mạng là khoá
	// chết cả PT: năm người còn lại đứng chờ ở thôn cho tới hết phiên. Đó đúng là
	// kiểu "chờ cả loạt xong một bước rồi mới đi tiếp" mà vận hành yêu cầu bỏ.
	//
	// Ba điều kiện còn lại vẫn giữ nguyên vì chúng bảo đảm đây là PT ĐÚNG chứ
	// không phải một nhóm ngẫu nhiên: không có người ngoài danh sách, có mặt
	// chính mình, và đội trưởng đúng người được cấu hình.
	wanted := make(map[string]struct{}, len(spec.MemberNames))
	for _, name := range spec.MemberNames {
		wanted[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	selfPresent := false
	leaderName := ""
	online := 0
	for _, member := range team.Members {
		name := strings.ToLower(strings.TrimSpace(member.Name))
		if member.PlayerID == 0 || name == "" {
			return TeamSnapshot{}, "configured_team_identity_incomplete"
		}
		if _, exists := wanted[name]; !exists {
			return TeamSnapshot{}, "configured_team_has_outsider"
		}
		if member.Online {
			online++
		}
		if strings.EqualFold(member.Name, c.bot.role) {
			selfPresent = true
		}
		if member.PlayerID == team.LeaderID {
			leaderName = member.Name
		}
	}
	if !selfPresent {
		return TeamSnapshot{}, "configured_team_self_absent"
	}
	if online < trainingMinPartyMembers {
		return TeamSnapshot{}, "configured_team_quorum_not_met"
	}
	if !strings.EqualFold(strings.TrimSpace(leaderName), strings.TrimSpace(spec.LeaderName)) {
		return TeamSnapshot{}, "configured_team_leader_mismatch"
	}
	return team, ""
}

// trainingDestinationFor giữ lại đường lui KHÔNG CẦN CATALOG: chia bãi theo số
// PT theo vòng tròn, mỗi PT một chỗ đứng. Dùng khi coordinator chưa dựng xong
// catalog tổ chức, để nhân vật không phải đứng chờ cấu hình mới biết đi đâu.
func trainingDestinationFor(level uint8, teamNumber uint16) (trainingDestination, bool) {
	spots := trainingFallbackSpots(level, teamNumber)
	if len(spots) == 0 {
		return trainingDestination{}, false
	}
	return trainingDestinationAtSpot(spots, 0)
}

// trainingFallbackSpots trả về TOÀN BỘ chỗ đứng của bãi lui, không phải mỗi chỗ
// đầu tiên.
//
// Bản cũ dựng đúng một `{Ground: g, Spot: 0}`. Mà mỗi bãi trong bảng gốc có 2–3
// chỗ đứng, và advanceSpotIfClear thì thoát ngay ở `len(c.spots) <= 1`. Hệ quả:
// một PT rơi sang đường lui bị ghim vĩnh viễn ở chỗ đứng số 0 — dọn sạch cụm quái
// ở đó rồi đứng nhìn chỗ trống chờ hồi sinh, không bao giờ chạy sang toạ độ kế
// tiếp của chính cái bãi nó đang đứng.
//
// Đo trên log 26/08/2026: 56 dòng TRAINING_SPOT_BOARD_FALLBACK
// reason=board_has_no_allocation, và cả phiên chỉ có 2 dòng
// TRAINING_SPOT_ADVANCED trên 307 dòng TRAINING_SPOT_PLAN. Vòng bãi gần như
// không chạy lần nào.
func trainingFallbackSpots(level uint8, teamNumber uint16) []trainingSpotRef {
	bracket := trainingBracketFor(level)
	if bracket == trainingBracketNone || teamNumber == 0 {
		return nil
	}
	table := trainingGroundTables[bracket]
	if len(table) == 0 {
		return nil
	}
	index := uint16(int(teamNumber-1) % len(table))
	ground, ok := trainingGroundFor(trainingGroundRef{Bracket: bracket, Index: index})
	if !ok {
		return nil
	}
	spots := make([]trainingSpotRef, 0, len(ground.Spots))
	for spot := range ground.Spots {
		spots = append(spots, trainingSpotRef{Bracket: bracket, Ground: index, Spot: uint16(spot)})
	}
	return spots
}

// trainingDestinationAtSpot dựng điểm đến từ danh sách chỗ đứng của PT và con
// trỏ vòng hiện tại.
func trainingDestinationAtSpot(spots []trainingSpotRef, cursor int) (trainingDestination, bool) {
	if len(spots) == 0 {
		return trainingDestination{}, false
	}
	if cursor < 0 || cursor >= len(spots) {
		cursor = 0
	}
	mapID, point, ok := trainingSpotPoint(spots[cursor])
	if !ok {
		return trainingDestination{}, false
	}
	return trainingDestination{
		MapID: mapID, Anchor: point, Spot: spots[cursor],
		SpotIndex: cursor, SpotCount: len(spots),
	}, true
}

// resolveDestination lấy phần chỗ đứng của PT từ bảng điều phối rồi trả về chỗ
// đứng đang tới.
//
// Ba tầng, theo đúng thứ tự yêu cầu vận hành:
//
//  1. Chia bãi đều cho từng bang, trong bang thì bãi víp ba chỗ đứng thuộc về PT
//     bang chủ (buildTrainingAssignment).
//  2. Chia CHỖ ĐỨNG theo số PT đang thật sự luyện: bang chủ giữ nguyên ba chỗ,
//     phó bang chủ và trưởng lão được hai hoặc ba, bang viên có đáy là một; PT
//     nào rời cuộc thì phần của nó sang tay PT còn online, PT nào vừa lên bãi
//     thì bảng chia lại ngay (trainingBoardClaim).
//  3. Không có catalog thì lui về chia theo số PT như cũ.
//
// Hàm này gọi mỗi nhịp quan sát; trainingBoardClaim vừa đập nhịp vừa trả phần
// chia, nên nhịp gọi đều đặn chính là nhịp giữ chỗ.
func (c *TrainingController) resolveDestination(level uint8, now time.Time,
	claim bool) (trainingDestination, bool) {
	if c == nil || c.bot == nil {
		return trainingDestination{}, false
	}
	teamNumber := c.bot.config.TeamNumber
	bracket := trainingBracketFor(level)
	if bracket == trainingBracketNone || teamNumber == 0 {
		return trainingDestination{}, false
	}
	var catalog *organization.Catalog
	if c.bot.organizer != nil && c.bot.organizer.coordinator != nil {
		catalog = c.bot.organizer.coordinator.Catalog()
	}
	var (
		spots    []trainingSpotRef
		revision uint64
		ok       bool
	)
	if claim {
		spots, revision, ok = trainingBoardClaim(catalog, bracket, teamNumber, now)
	} else {
		spots, revision, ok = trainingBoardPeek(catalog, bracket, teamNumber)
	}
	if !ok || len(spots) == 0 {
		// TRƯỚC KHI lui về công thức: giữ nguyên bản chia ĐANG DÙNG, nếu có.
		//
		// Hai cách chia này cho ra hai MAP khác nhau. Bảng điều phối chia theo
		// bang và chức vụ; đường lui chia bằng `(teamNumber-1) % số bãi`. Với PT
		// 44 (đội trưởng ShaoKahn) bảng cho map 108 còn công thức cho map 107 —
		// đó chính là "hai người dùng hai cách chia" mà ghi chú dưới đây đã ngờ
		// tới nhưng chưa dựng lại được.
		//
		// Bảng trả về "chưa chia" không có nghĩa là bản chia cũ đã sai. Nó chủ
		// yếu xảy ra ngay sau khi vào lại game: catalog tổ chức do coordinator
		// dựng và nó tới sau ảnh chụp nhân vật vài trăm mili giây. Đo trên log
		// 27/08/2026, PT 44: 16:13:28 nhận bản chia thật (revision 10, 3 chỗ, map
		// 108) -> 16:13:33 rơi sang đường lui (revision 0, 1 chỗ, map 107) ->
		// 16:13:34 lại về bản chia thật (revision 12, map 108). Mỗi lần lật là
		// một lần đội trưởng đổi đích sang map khác, kéo cả PT đi theo, rồi quay
		// lại. Cả phiên có 42 dòng TRAINING_SPOT_BOARD_FALLBACK.
		//
		// Bản chia cũ cũng an toàn hơn hẳn công thức: nó là thứ đội trưởng đã
		// công bố qua rally, tức thứ mà follower đang bám.
		if len(c.spots) > 0 && c.spots[0].Bracket == bracket {
			cursor := c.spotCursor
			if cursor < 0 || cursor >= len(c.spots) {
				cursor = 0
				c.spotCursor = 0
			}
			if index, adopted := c.publishedSpotCursor(c.spotRevision, now); adopted {
				cursor = index
				c.spotCursor = index
			}
			if kept, resolved := trainingDestinationAtSpot(c.spots, cursor); resolved {
				return kept, true
			}
		}
		// Chưa từng có bản chia nào: lui về bãi tính theo số PT — nhưng vẫn phải
		// nhận ĐỦ chỗ đứng của bãi đó, nếu không vòng bãi đứng im.
		//
		// Bản cũ xoá trắng c.spots ở đây rồi trả về đúng một điểm. Danh sách
		// rỗng làm advanceSpotIfClear thoát ngay ở `len(c.spots) <= 1`, nên PT
		// dọn sạch cụm quái quanh chỗ đứng số 0 rồi đứng đó tới hết phiên. Xem
		// trainingFallbackSpots.
		fallbackSpots := trainingFallbackSpots(level, teamNumber)
		if len(fallbackSpots) == 0 {
			c.spots = nil
			c.spotRevision = 0
			c.spotCursor = 0
			return trainingDestination{}, false
		}
		if !sameTrainingSpots(c.spots, fallbackSpots) {
			// Revision 0 là mã của đường lui: publishedSpotCursor đòi
			// rally.spotRevision khớp, nên follower sẽ không nhận nhầm con trỏ
			// của một bảng chia thật.
			c.applySpotPlan(fallbackSpots, 0, now)
		}
		cursor := c.spotCursor
		if cursor < 0 || cursor >= len(fallbackSpots) {
			cursor = 0
			c.spotCursor = 0
		}
		// Thành viên bám con trỏ đội trưởng công bố, y như nhánh bảng chia —
		// nếu không thì đội trưởng xoay bãi còn cả PT vẫn nhắm chỗ đứng cũ.
		if index, adopted := c.publishedSpotCursor(0, now); adopted {
			cursor = index
			c.spotCursor = index
		}
		fallback, fallbackOK := trainingDestinationAtSpot(fallbackSpots, cursor)
		// Đường lui này chia bãi bằng `(teamNumber-1) % số bãi`, tức MỘT CÔNG
		// THỨC KHÁC HẲN bảng điều phối. Nếu đội trưởng còn giữ suất bảng mà
		// follower đã rơi sang đường lui (hoặc ngược lại), hai người ra hai bãi
		// khác nhau — đúng triệu chứng "chạy lên điểm luyện công không đúng".
		//
		// Chưa dựng lại được hiện tượng trên log 25/08/2026 nên chưa đổi cách
		// chia; ghi lại đã, vì không có dòng này thì lần sau vẫn không phân biệt
		// được "bảng chia sai" với "hai người dùng hai cách chia".
		if c.bot != nil && c.bot.log != nil && fallbackOK &&
			(c.fallbackSpotMap != fallback.MapID || !c.fallbackSpotLogged) {
			c.fallbackSpotMap = fallback.MapID
			c.fallbackSpotLogged = true
			c.bot.log.Event("TRAINING_SPOT_BOARD_FALLBACK",
				"team_number", teamNumber, "level", level, "bracket", int(bracket),
				"claim", claim, "map_id", fallback.MapID,
				"x", fallback.Anchor.X, "y", fallback.Anchor.Y,
				"reason", "board_has_no_allocation", "outbound", false)
		}
		return fallback, fallbackOK
	}
	c.fallbackSpotLogged = false
	// [FIX_BOARD_REVISION_EDGE 2026-09-03] Số hiệu bản chia là của CẢ BẢNG, còn
	// applySpotPlan là việc của RIÊNG PT NÀY.
	//
	// Một PT khác vừa lên bãi làm số hiệu đổi, và trước đây điều đó kéo cả 300
	// bot chạy lại applySpotPlan rồi ghi một dòng TRAINING_SPOT_PLAN — dù phần
	// chỗ đứng của chính chúng không suy suyển. Đó là fan-out chéo PT: chi phí
	// bằng TÍCH (số lần bảng đổi × số bot), nên tăng theo bình phương quy mô.
	//
	// Đo trên hạm đội đang chạy 03/09/2026 (pid 22836): 8.148/9.125 dòng (89%)
	// mang `kept_previous=true`, và nhịp tăng 17 → 3.141 dòng/phút trong 7 phút.
	//
	// Phần chỗ đứng không đổi thì chỉ cần ghi nhận số hiệu mới và im lặng: mọi
	// trạng thái khác (con trỏ chỗ đứng, đồng hồ đứng bãi) phải giữ nguyên,
	// đúng như nhánh `kept_previous` của applySpotPlan vẫn làm.
	switch {
	case !sameTrainingSpots(c.spots, spots):
		c.applySpotPlan(spots, revision, now)
	case revision != c.spotRevision:
		c.spotRevision = revision
	}
	cursor := c.spotCursor
	// Follower dùng chung con trỏ do đội trưởng công bố, nếu không thì cả PT tản
	// ra mấy chỗ đứng khác nhau và leash không bao giờ đóng.
	if index, adopted := c.publishedSpotCursor(revision, now); adopted {
		cursor = index
		c.spotCursor = index
	}
	return trainingDestinationAtSpot(spots, cursor)
}

func sameTrainingSpots(left, right []trainingSpotRef) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// applySpotPlan nhận một bản chia mới. Giữ lại chỗ đứng đang đứng nếu nó còn
// trong phần được chia, để một lần chia lại vì PT khác vừa lên bãi không kéo cả
// PT này đi lại từ đầu.
func (c *TrainingController) applySpotPlan(spots []trainingSpotRef, revision uint64, now time.Time) {
	previous := trainingSpotRef{}
	if c.spotCursor >= 0 && c.spotCursor < len(c.spots) {
		previous = c.spots[c.spotCursor]
	}
	c.spots = spots
	c.spotRevision = revision
	c.spotCursor = 0
	for index, ref := range spots {
		if ref == previous {
			c.spotCursor = index
			break
		}
	}
	// Đồng hồ ĐỨNG BÃI chỉ được đặt lại khi chỗ đứng THẬT SỰ đổi.
	//
	// Bản trước đặt lại vô điều kiện, mà bản chia chỗ được áp lại rất thường
	// xuyên — mỗi lần một PT khác lên bãi là một revision mới. Đo trên log
	// 26/08/2026: 492 dòng TRAINING_SPOT_PLAN trong 24 phút, tức trung bình một
	// lần mỗi ba giây cho mỗi người dẫn tuyến. Cả hai hạn chờ của vòng bãi —
	// trainingSpotMaxDwell 4 phút và trainingSpotClearDwell 6 giây — vì thế
	// không bao giờ chạy hết: chúng bị chính cái plan làm mới trước khi kịp hết
	// hạn. Kết quả là 0 dòng TRAINING_SPOT_ADVANCED trên 492 dòng
	// TRAINING_SPOT_PLAN, và TRAINING_SPOT_HOLD của đội trưởng ShaoKahn ghi
	// dwell_ms bò lên 10.230 -> 39.778 -> 69.988 -> 100.206 -> 130.668 rồi TỤT
	// về 8.209 — đúng dấu vết của một hạn chờ tự làm mới.
	//
	// Giữ nguyên chỗ đứng thì giữ nguyên đồng hồ: bản chia mới không nói gì về
	// việc cụm quái quanh chân đã hết hay chưa.
	if previous == (trainingSpotRef{}) || spots[c.spotCursor] != previous {
		c.spotEnteredAt = now
		c.spotClearSince = time.Time{}
	}
	if c.bot != nil && c.bot.log != nil {
		mapID, point, _ := trainingSpotPoint(spots[c.spotCursor])
		// [FIX_TRAIN_ONE_MAP 2026-09-07] Thêm cột map CŨ vào chính dòng này.
		//
		// Yêu cầu vận hành là "một PT chỉ luyện ở MỘT map". Bản chia cũ chỉ ghi
		// map MỚI, nên muốn biết một PT có nhảy map hay không phải ghép tay
		// nhiều dòng theo thời gian — và đó đúng là chỗ đã tốn công nhất khi
		// truy lỗi PT 44 đi 109 -> 108 -> 110 đêm 2026-09-07. Có cột này thì
		// một lệnh grep `from_map_id!=map_id` là ra ngay số lần nhảy map.
		fromMapID := int32(0)
		if previous != (trainingSpotRef{}) {
			fromMapID, _, _ = trainingSpotPoint(previous)
		}
		c.bot.log.Event("TRAINING_SPOT_PLAN", "team_number", c.bot.config.TeamNumber,
			"spot_revision", revision, "spot_count", len(spots), "spot_index", c.spotCursor,
			"from_map_id", fromMapID, "map_id", mapID, "x", point.X, "y", point.Y,
			"map_changed", fromMapID != 0 && fromMapID != mapID,
			"kept_previous", previous != trainingSpotRef{} && spots[c.spotCursor] == previous,
			"outbound", false)
	}
}

// publishedSpotCursor đọc chỗ đứng mà đội trưởng PT đang công bố.
func (c *TrainingController) publishedSpotCursor(revision uint64, now time.Time) (int, bool) {
	if c == nil || c.bot == nil || c.bot.config.TeamNumber == 0 {
		return 0, false
	}
	processTrainingRallies.RLock()
	rally, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	processTrainingRallies.RUnlock()
	if !exists || rally.spotRevision != revision || rally.publishedAt.IsZero() ||
		now.Sub(rally.publishedAt) > trainingRallyTTL ||
		rally.spotIndex < 0 || rally.spotIndex >= len(c.spots) {
		return 0, false
	}
	return rally.spotIndex, true
}

// spotDwellExpired trả lời: PT đã đứng ở chỗ này quá trainingSpotMaxDwell chưa.
//
// Đây là ĐÁY của vòng bãi, và nó phải được HỎI Ở CẢ HAI TẦNG — tầng quyết định
// "vòng bãi có được chạy không" (reconcileRepeat/stepRepeat) lẫn tầng quyết định
// "đổi chỗ ngay bây giờ" (advanceSpotIfClear).
//
// Vì sao: hai tầng đó vốn hỏi CÙNG một câu hỏi duy nhất — spotClusterEngaged,
// tức "quanh mốc bãi còn >= trainingSpotClearThreshold con quái không". Tầng
// trên trả WAITING_EXTERNAL / NOT_APPLICABLE khi cụm còn dày, nên
// advanceSpotIfClear KHÔNG BAO GIỜ được gọi trong đúng cái trạng thái mà nhánh
// trainingSpotMaxDwell của nó sinh ra để xử lý. Cái đáy bốn phút vì thế là code
// chết, và một bãi có quái hồi đều đặn giữ PT ở spot_index=0 vĩnh viễn — đúng
// điều mà chú thích của trainingSpotMaxDwell nói là không được phép xảy ra.
//
// Đo trên log 31/08/2026 (6 PT, 33 phút): dòng FUTURE_TRAIN_REPEAT CUỐI CÙNG
// của các PT JosephJoestar, DươngQuá, DioBrando và LiuKang đều là
// WAITING_RECEIPT -> WAITING_EXTERNAL block_reason=phase6_combat_controller_active,
// lúc 14:20:53 / 14:23:35 / 14:24:24 / 14:28:55, rồi im lặng tới hết phiên —
// trong khi COMBAT_CAST_SENT của chính bốn đội trưởng đó vẫn chạy đều tới
// 14:52. Bốn PT xoay bãi đúng một tới hai lần rồi đứng nguyên tại chỗ, và không
// có lấy một dòng TRAINING_SPOT_HOLD nào để giải thích vì sao.
//
// Hết hạn đứng bãi thì vòng bãi THẮNG bộ điều khiển chiến đấu. Đó không phải là
// bỏ đánh: đổi chỗ đứng chỉ dời mốc vài trăm MPS trong cùng bãi, và cụm quái ở
// chỗ mới lập tức nuôi lại chính bộ chọn mục tiêu đó.
func (c *TrainingController) spotDwellExpired(now time.Time) bool {
	if c == nil || len(c.spots) <= 1 || c.spotEnteredAt.IsZero() {
		return false
	}
	return now.Sub(c.spotEnteredAt) >= trainingSpotMaxDwell
}

// advanceSpotIfClear đổi chỗ đứng khi cụm quái quanh chỗ hiện tại đã hết, hoặc
// khi đã đứng quá lâu ở một chỗ.
//
// Chỉ ĐỘI TRƯỞNG được đổi: chỗ đứng đi kèm rally, mà rally là thứ follower bám
// theo. Trả về true khi vừa đổi chỗ.
func (c *TrainingController) advanceSpotIfClear(snapshot ServerSnapshot, now time.Time) bool {
	if c == nil || c.bot == nil || !c.admission.valid || !c.admission.selfLeader {
		return false
	}
	// [FIX_SPOT_MIGRATION 2026-09-07] ĐANG ĐI TỚI CHỖ ĐỨNG MỚI THÌ KHÔNG ĐƯỢC
	// CHỌN THÊM MỘT CHỖ ĐỨNG NỮA.
	//
	// Đây là nửa thứ hai của lỗi ở trường spotMigrating, và nó tự nuôi chính
	// nó: hostileNPCsNearSpot đếm quái quanh c.admission.target.Anchor, mà mốc
	// đó nhảy sang chỗ mới NGAY khi con trỏ đổi. Nhân vật còn đứng ở chỗ cũ nên
	// không nhìn thấy cụm quái của chỗ mới ⇒ remaining = 0 ⇒ nhánh "đã dọn
	// sạch" ⇒ 6 giây sau lại nhảy tiếp. Con trỏ quay hết một vòng bãi trong
	// khi chân chưa đi được mét nào.
	//
	// Bằng chứng, PT DioBrando (78ed763c77e8) ngày 07/09/2026:
	//	15:24:45.726 TRAINING_SPOT_HOLD cluster_clear_confirming remaining_npcs=2 spot_index=1 dwell_ms=71306
	//	15:24:51.988 TRAINING_SPOT_ADVANCED from_spot=1 to_spot=2 remaining_npcs=0
	//	15:24:58.879 TRAINING_SPOT_ADVANCED from_spot=2 to_spot=0 remaining_npcs=0
	// Hai lần nhảy cách nhau 6,9 giây, cả hai đều remaining_npcs=0 — con số của
	// một chỗ đứng mà nhân vật chưa hề tới. Cùng cửa sổ đó nhịp đánh của nó tụt
	// từ 44 xuống 17 gói/phút.
	//
	// Số đếm chỉ có nghĩa khi đứng ĐÚNG chỗ mà nó đang đếm.
	if c.spotMigrating {
		c.logSpotHold(now, "spot_migration_in_progress", -1, len(c.spots))
		return false
	}
	if len(c.spots) <= 1 {
		// PT chỉ được một chỗ đứng: đứng yên dọn cụm đó, quái hồi thì dọn tiếp.
		c.logSpotHold(now, "single_spot_allocation", 0, len(c.spots))
		return false
	}
	if c.spotEnteredAt.IsZero() {
		c.spotEnteredAt = now
	}
	remaining, counted := c.hostileNPCsNearSpot(snapshot, now)
	switch {
	case !counted:
		c.logSpotHold(now, "npc_count_unavailable", remaining, len(c.spots))
		return false
	case remaining >= trainingSpotClearThreshold:
		c.spotClearSince = time.Time{}
		if !c.spotDwellExpired(now) {
			c.logSpotHold(now, "cluster_not_cleared", remaining, len(c.spots))
			return false
		}
		// CÒN QUÁI mà vẫn đổi chỗ thì chỉ có một lý do: đã đứng quá
		// trainingSpotMaxDwell. Đúng ở ĐÂY — và chỉ ở đây — cổng tập hợp mới có
		// nghĩa.
		//
		// Chỗ đứng là điểm hẹn của cả tổ đội. Bỏ đi khi bãi CHƯA dọn xong và đội
		// hình chưa tới nơi thì PT bị xé làm hai: thành viên đuổi theo một mốc
		// đang chạy, và không ai đánh được gì trên đường. Đo trên log
		// 30/08/2026, PT của TâyĐộc: TRAINING_RALLY_READY lúc 12:46:31,4 rồi
		// TRAINING_SPOT_ADVANCED 0→1 lúc 12:46:31,8 với remaining_npcs=13, rồi
		// TRAINING_ROSTER_GATHER_ABANDONED lúc 12:55:02 ghi chờ 4 phút 5 giây mà
		// không đủ 6 người. Đó là "nó chạy đi tận toạ độ thứ 2 trong khi team vẫn
		// ở toạ độ 1".
		//
		// Nhưng cổng này TUYỆT ĐỐI không được gác nhánh "đã dọn sạch". Bãi hết
		// quái mà vẫn đứng chờ đội hình là cả PT đứng nhìn chỗ trống: không còn
		// việc gì để làm tại đây, và chính việc đội trưởng dịch sang chỗ mới
		// (kèm storeRally) mới là thứ kéo đội hình đi theo. Đo trên log
		// 31/08/2026, PT TâyĐộc: TRAINING_SPOT_HOLD reason=
		// roster_not_gathered_at_spot remaining_npcs=1..2 với dwell_ms bò tới
		// 1.061.054 — 17 phút 41 giây tại một chỗ đã sạch, gấp bốn lần
		// trainingSpotMaxDwell — và PT chỉ xoay bãi đúng ba lần cả phiên, mỗi
		// lần ngay sau một TRAINING_ROSTER_GATHER_ABANDONED. Tức nhịp xoay bãi
		// thật sự bị hạ xuống bằng nhịp bỏ cuộc ba phút của cổng tập hợp.
		//
		// Dùng đúng kết quả đã chốt ở observe: cùng một thước đo với đáy bỏ cuộc,
		// nên cổng tập hợp và đáy của nó không thể kết luận ngược nhau.
		if !c.rosterGatheredForAdvance {
			c.logSpotHold(now, "roster_not_gathered_at_spot", remaining, len(c.spots))
			return false
		}
	default:
		// Cụm đã sạch. Quãng chờ xác nhận dưới đây PHẢI ghi log.
		//
		// Bản cũ trả false lặng lẽ ở cả hai nhánh, nên sáu giây đứng nhìn bãi
		// trống không để lại một dòng nào — người vận hành thấy "clear xong hết
		// quái mà nó không di chuyển" và trong log không có gì giải thích. Một
		// quãng đứng im không có tên thì không truy được.
		//
		// Hạn đứng bãi phải gác CẢ nhánh này, không chỉ nhánh "còn quái".
		// spotClearSince có thể bị đặt lại bởi một con quái hồi lẻ tẻ, nên chỉ
		// dựa vào nó thì hai trạng thái thay nhau reset đồng hồ và không nhánh
		// nào đếm hết được — vòng bãi đứng im vô hạn mà vẫn đúng luật ở từng
		// bước. Đáy này đo từ spotEnteredAt nên không một tổ hợp reset nào ghim
		// được một PT quá trainingSpotMaxDwell tại một chỗ.
		if !c.spotDwellExpired(now) {
			if c.spotClearSince.IsZero() {
				c.spotClearSince = now
				c.logSpotHold(now, "cluster_clear_confirming", remaining, len(c.spots))
				return false
			}
			if now.Sub(c.spotClearSince) < trainingSpotClearDwell {
				c.logSpotHold(now, "cluster_clear_confirming", remaining, len(c.spots))
				return false
			}
		}
	}
	previous := c.spotCursor
	next := (previous + 1) % len(c.spots)
	destination, resolved := trainingDestinationAtSpot(c.spots, next)
	if !resolved {
		return false
	}
	c.spotCursor = next
	c.spotEnteredAt = now
	c.spotClearSince = time.Time{}
	c.admission.target = destination
	if c.latchedValid && c.latchedTarget.MapID == destination.MapID {
		c.latchedTarget = destination
	}
	// [FIX_SPOT_MIGRATION 2026-09-07] Con trỏ vừa nhảy = chuyến đi vừa bắt đầu.
	// Từ đây tới lúc đặt chân lên mốc mới, cổng đánh của tuyến luyện cấp đóng
	// và con trỏ không được nhảy tiếp.
	c.beginSpotMigration(now, previous, next, "spot_advanced")
	c.storeRally(now, "TRAINING_SPOT_ADVANCED")
	if c.bot.log != nil {
		c.bot.log.Event("TRAINING_SPOT_ADVANCED", "team_number", c.bot.config.TeamNumber,
			"map_id", destination.MapID, "spot_revision", c.spotRevision,
			"spot_count", len(c.spots), "from_spot", previous, "to_spot", next,
			"x", destination.Anchor.X, "y", destination.Anchor.Y,
			"remaining_npcs", remaining, "outbound", false)
	}
	return true
}

// [FIX_SPOT_MIGRATION 2026-09-07] beginSpotMigration mở chốt "đang dời chỗ
// đứng". Xem khối chú thích ở trường spotMigrating.
func (c *TrainingController) beginSpotMigration(now time.Time, from, to int, reason string) {
	if c == nil {
		return
	}
	c.spotMigrating = true
	c.spotMigrateFrom = from
	c.spotMigrateStartedAt = now
	c.spotMigrateReason = reason
	if c.bot != nil && c.bot.log != nil {
		c.bot.log.Event("TRAINING_SPOT_MIGRATE_BEGIN",
			"team_number", c.bot.config.TeamNumber,
			"reason", reason,
			"from_spot", from, "to_spot", to,
			"map_id", c.admission.target.MapID,
			"anchor_x", c.admission.target.Anchor.X,
			"anchor_y", c.admission.target.Anchor.Y,
			"timeout_ms", trainingSpotMigrateTimeout.Milliseconds(),
			"outbound", false)
	}
}

// endSpotMigration nhả chốt và ghi VÌ SAO. detail là lý do kết thúc: tới nơi,
// hết hạn, hay mất quyền.
//
// Ghi log ở đây chứ không ở nơi gọi: chốt này tắt cổng đánh, nên mỗi lần nó mở
// và đóng đều phải để lại dấu vết. Một quãng "không được đánh" mà không có tên
// thì không truy được — đúng bài học của logSpotHold ngay bên dưới.
func (c *TrainingController) endSpotMigration(now time.Time, detail string) {
	if c == nil || !c.spotMigrating {
		return
	}
	elapsed := int64(-1)
	if !c.spotMigrateStartedAt.IsZero() {
		elapsed = now.Sub(c.spotMigrateStartedAt).Milliseconds()
	}
	from, reason := c.spotMigrateFrom, c.spotMigrateReason
	c.spotMigrating = false
	c.spotMigrateFrom = 0
	c.spotMigrateStartedAt = time.Time{}
	c.spotMigrateReason = ""
	// Đồng hồ đứng bãi bắt đầu từ lúc TỚI NƠI, không phải từ lúc rời chỗ cũ:
	// nếu không thì chặng đường bị tính vào hạn trainingSpotMaxDwell và một
	// chuyến đi dài tự nó làm chỗ đứng mới hết hạn ngay khi vừa đặt chân tới.
	c.spotEnteredAt = now
	c.spotClearSince = time.Time{}
	if c.bot != nil && c.bot.log != nil {
		c.bot.log.Event("TRAINING_SPOT_MIGRATE_END",
			"team_number", c.bot.config.TeamNumber,
			"reason", reason, "detail", detail,
			"from_spot", from, "to_spot", c.spotCursor,
			"map_id", c.admission.target.MapID,
			"elapsed_ms", elapsed,
			"outbound", false)
	}
}

// settleSpotMigration đóng chốt khi chuyến đi đã xong hoặc đã quá hạn. Chạy mỗi
// nhịp trong Observe nên không phụ thuộc vào việc làn nào được lập lịch.
func (c *TrainingController) settleSpotMigration(snapshot ServerSnapshot, now time.Time) {
	if c == nil || !c.spotMigrating {
		return
	}
	// Mất quyền dẫn tuyến thì chốt hết nghĩa ngay: một thành viên không tự lái
	// chân mình tới mốc bãi, nó bám đội trưởng.
	if !c.admission.valid || !c.admission.selfLeader {
		c.endSpotMigration(now, "admission_lost")
		return
	}
	if c.bot != nil && c.bot.world != nil &&
		c.bot.world.MapTemplateID() != c.admission.target.MapID {
		c.endSpotMigration(now, "map_changed")
		return
	}
	if c.atRallyAnchor(snapshot) {
		c.endSpotMigration(now, "arrived")
		return
	}
	if !c.spotMigrateStartedAt.IsZero() &&
		now.Sub(c.spotMigrateStartedAt) >= trainingSpotMigrateTimeout {
		c.endSpotMigration(now, "timeout")
	}
}

// MigratingToSpot cho biết đội trưởng đang dời sang chỗ đứng khác trong CÙNG
// bãi và chưa tới nơi.
func (c *TrainingController) MigratingToSpot() bool {
	return c != nil && c.Enabled() && c.spotMigrating &&
		c.admission.valid && c.admission.selfLeader
}

// [FIX_SPOT_RETURN 2026-09-07] offAnchorNeedsReturn cho biết nhân vật đã bị kéo
// RA KHỎI chỗ đứng của nó và phải tự đi về.
//
// Vì sao cần một vị ngữ riêng, và vì sao thiếu nó thì bot đứng chết:
//
// Khi người chơi bật PK dụ cả PT rời bãi rồi chạy khuất tầm nhìn, không lane
// nào đưa nhân vật về. Ba đường đều đóng cùng lúc:
//
//   - selfDefenseController.beginRetirement cố ý KHÔNG lui về thôn khi
//     HasTrainingAssignment() đúng, và chú thích ở đó tin rằng
//     "FUTURE_TRAIN_MOVE_ROUTE tự đưa nhân vật về chỗ đứng của nó".
//   - Nhưng reconcileMoveRoute trả taskDone("training_map_reached") ngay khi
//     pha là active và nhân vật CÒN Ở ĐÚNG MAP luyện cấp — mà bị dụ đi vài
//     nghìn MPS thì vẫn cùng map. Task đó DONE-FOR-PERIOD, không chạy lại.
//   - FUTURE_TRAIN_REPEAT là lane duy nhất còn lại, nhưng reconcileRepeat trả
//     WAITING_EXTERNAL ngay khi spotClusterEngaged — mà hàm đó đếm quái quanh
//     MỐC BÃI, và mốc bãi thì vẫn đầy quái vì chính nhân vật đã bỏ nó mà đi.
//
// Cộng thêm dây xích: bộ chọn mục tiêu chỉ với tới trong
// phase6TrainingMoveLeashRadius quanh mốc. Đứng ngoài vành đó thì không mục
// tiêu nào hợp lệ. Nhân vật vì thế đứng im đúng chỗ mất dấu, không đánh, không
// đi — đúng triệu chứng ở mục 2.
//
// Vị ngữ này phá thế khoá bằng cách cho việc LUI VỀ MỐC thắng spotClusterEngaged.
// Nó không nới lỏng gì: đích đến là chính mốc bãi đã được giao, và chuyến đi
// chạy dưới chốt dời chỗ nên cổng đánh đóng trong lúc chạy — đi về xong mới
// đánh tiếp.
func (c *TrainingController) offAnchorNeedsReturn(snapshot ServerSnapshot) bool {
	if c == nil || !c.Enabled() || !c.admission.valid || c.bot == nil {
		return false
	}
	if !snapshot.Character.PositionKnown ||
		snapshot.Character.MapID != c.admission.target.MapID {
		return false
	}
	point := mapdata.Point{X: snapshot.Character.Position.X, Y: snapshot.Character.Position.Y}
	return mapdata.Distance(point, c.admission.target.Anchor) > trainingAnchorReturnRadius
}

// logSpotHold nói VÌ SAO vòng bãi chưa xoay sang toạ độ kế tiếp.
//
// Vì sao cần: advanceSpotIfClear trả false ở năm chỗ khác nhau và im lặng ở cả
// năm. Hệ quả là "đánh xong không chạy sang chỗ khác" không để lại dấu vết nào
// — cả phiên 26/08/2026 chỉ có 2 dòng TRAINING_SPOT_ADVANCED trên 307 dòng
// TRAINING_SPOT_PLAN, và không có cách nào biết đó là do bãi hết quái chậm, do
// đường lui chỉ cấp một chỗ đứng, hay do cổng đội hình chặn.
//
// Một dòng mỗi 30 giây mỗi nhân vật, và chỉ người dẫn tuyến mới sinh ra nó.
func (c *TrainingController) logSpotHold(now time.Time, reason string, remaining, spotCount int) {
	if c == nil || c.bot == nil || c.bot.log == nil {
		return
	}
	if !c.spotHoldLogAt.IsZero() && now.Sub(c.spotHoldLogAt) < 30*time.Second {
		return
	}
	c.spotHoldLogAt = now
	dwellMS := int64(-1)
	if !c.spotEnteredAt.IsZero() {
		dwellMS = now.Sub(c.spotEnteredAt).Milliseconds()
	}
	c.bot.log.Event("TRAINING_SPOT_HOLD",
		"team_number", c.bot.config.TeamNumber,
		"reason", reason,
		"remaining_npcs", remaining,
		"spot_count", spotCount,
		"spot_index", c.spotCursor,
		"spot_revision", c.spotRevision,
		"map_id", c.admission.target.MapID,
		"anchor_x", c.admission.target.Anchor.X,
		"anchor_y", c.admission.target.Anchor.Y,
		"dwell_ms", dwellMS,
		"max_dwell_ms", trainingSpotMaxDwell.Milliseconds(),
		"outbound", false)
}

// hostileNPCsNearSpot đếm quái còn sống trong phạm vi cố định quanh chỗ đứng.
//
// Đếm quanh CHỖ ĐỨNG chứ không quanh nhân vật: nhân vật đuổi theo một con lạc
// đàn ra rìa phạm vi thì cụm phía sau vẫn phải tính là chưa dọn xong.
func (c *TrainingController) hostileNPCsNearSpot(snapshot ServerSnapshot, now time.Time) (int, bool) {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.admission.valid {
		return 0, false
	}
	generation := snapshot.Character.CombatGeneration
	if generation == 0 || c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return 0, false
	}
	self, known := c.bot.world.Self()
	if !known || self.ID == 0 || self.Generation != generation || !self.HasCurrentCamp {
		return 0, false
	}
	anchor := c.admission.target.Anchor
	entities := c.bot.world.NearbyEntities(gsworld.NearbyEntityQuery{
		Anchor:     gsworld.Position{X: anchor.X, Y: anchor.Y},
		Radius:     trainingSpotClearRadius,
		Limit:      trainingSpotScanLimit,
		Generation: generation,
		MatchKind:  true,
		Kind:       0,
	})
	remaining := 0
	for _, entity := range entities {
		if entity.ID == 0 || entity.Kind != 0 || entity.PlayerID != 0 ||
			entity.Generation != generation || entity.Dead || entity.Reviving ||
			entity.Protected || !entity.HasVitals || entity.CurrentLife == 0 ||
			!entity.HasCurrentCamp {
			continue
		}
		if entity.ObservedAt.IsZero() || entity.ObservedAt.After(now) {
			continue
		}
		if hostile, resolved := phase6CurrentCampHostility(self.CurrentCamp, entity.CurrentCamp); !resolved || !hostile {
			continue
		}
		remaining++
	}
	return remaining, true
}

func (c *TrainingController) reconcileMoveRoute(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if c.admission.valid && !c.admission.selfLeader {
		if c.phase != trainingPhaseFollowing {
			c.setPhase(trainingPhaseFollowing, context.Now, "training_follower_delegated_to_follow_leader")
		}
		return taskNotApplicable("training_follower_delegated_to_follow_leader")
	}
	if !c.admission.valid {
		if strings.Contains(c.admission.reason, "unknown") {
			return taskWaitingData(c.admission.reason)
		}
		return TaskEvaluation{Status: TaskStatusWaitingExternal,
			TriggerReason: "training_admission_pending", BlockReason: c.admission.reason,
			RequiredLeases: []LeaseKind{}}
	}
	period := c.periodKey()
	if c.bot.world.MapTemplateID() == c.admission.target.MapID {
		if c.phase == trainingPhaseActive || !c.admission.selfLeader && c.phase == trainingPhaseFollowing {
			return taskDone(period, "training_map_reached")
		}
		if c.admission.selfLeader && c.atRallyAnchor(snapshot) {
			if !snapshot.Character.MountedKnown && !c.bot.mover.MountSnapshotSettled(context.Now) {
				return taskWaitingData("training_mount_snapshot_unknown")
			}
			return taskReadyWithLeases("training_rally_confirmation_due", []LeaseKind{LeaseMovement})
		}
	}
	// Chờ di chuyển PHẢI có nhịp đánh thức, nếu không chính nó khoá chết nhân vật.
	//
	// Hai nhánh dưới đây trả WAITING_RECEIPT và GIỮ làn di chuyển. Bản cũ trả
	// thẳng WAITING_RECEIPT mỗi nhịp, không bao giờ trả READY, nên stepMoveRoute —
	// nơi DUY NHẤT gọi Mover.Tick cho làn này — không bao giờ chạy. Chân đã gửi
	// xong chặng 1 rồi nằm đó chờ người đẩy sang chặng 2, mà không có ai đẩy.
	//
	// Đo trên log 26/08/2026, đội trưởng ShaoKahn: 01:17:21.773 gửi chặng 1/3,
	// 01:17:21.980 server ack, rồi IM LẶNG tới 01:21:22.205 — đúng 240 giây, tức
	// tới lúc watchdog bắn. Suốt quãng đó FUTURE_TRAIN_MOVE_ROUTE giữ lease
	// MOVEMENT nên phase6FreshCastBlockReason trả
	// "movement_lease_held_by:FUTURE_TRAIN_MOVE_ROUTE" và nhân vật không ra nổi
	// một đòn; cả PT thì không thấy đội trưởng nhúc nhích để mà bám theo. Đây là
	// mục 3, và là một phần lớn của mục 8 và mục 9.
	//
	// taskMovementPollingWithLeases là đúng khuôn đã dùng ở mọi làn di chuyển
	// khác (xem reconcileHomeReturn): tới hạn poll thì trả READY để step chạy và
	// tick chân, giữ nguyên lease trong suốt quãng chờ.
	if retained, pending := c.bot.organizationTravelWaitLeases(TaskIDFutureTrainMoveRoute); pending {
		return taskMovementPollingWithLeases(context, "training_travel_pending", retained)
	}
	if c.bot.mover != nil && c.bot.mover.Busy() &&
		c.bot.scheduler.Leases().MovementLease.Owner == TaskIDFutureTrainMoveRoute {
		return taskMovementPollingWithLeases(context, "training_rally_pending",
			[]LeaseKind{LeaseMovement})
	}
	return taskReadyWithLeases("training_route_due",
		[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem})
}

func (c *TrainingController) stepMoveRoute(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_route_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	if !c.admission.valid || c.bot.world == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_admission_closed",
			BlockReason: c.admission.reason}
	}
	if !c.admission.selfLeader {
		if c.phase != trainingPhaseFollowing {
			c.setPhase(trainingPhaseFollowing, context.Now, "training_follower_delegated_to_follow_leader")
		}
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_follower_delegated_to_follow_leader",
			Result:        "movement_released"}
	}
	if c.bot.traveler == nil || c.bot.mover == nil {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_admission_closed",
			BlockReason: "training_movement_unavailable"}
	}
	c.bot.claimMovementLease(TaskIDFutureTrainMoveRoute, context)

	if c.bot.world.MapTemplateID() != c.admission.target.MapID {
		c.setPhase(trainingPhaseTraveling, context.Now, "travel_to_training_map")
		c.bot.traveler.TickTo(context.Now, c.admission.target.MapID)
		if err := c.bot.traveler.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_travel_failed", BlockReason: err.Error()}
		}
		if c.bot.world.MapTemplateID() != c.admission.target.MapID {
			retained, pending := c.bot.organizationTravelWaitLeases(TaskIDFutureTrainMoveRoute)
			if !pending {
				retained = []LeaseKind{LeaseAction, LeaseMovement, LeaseItem}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_travel_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				BlockReason: "travel_state_in_progress", PendingOperation: "training_travel",
				RetainLeases: retained,
				Result:       fmt.Sprintf("map:%d", c.admission.target.MapID)}
		}
	}

	// Synchronize Traveler with the authoritative map change before handing its
	// movement lane to rally/follow behavior.
	c.bot.traveler.TickTo(context.Now, c.admission.target.MapID)
	if !c.admission.selfLeader {
		c.setPhase(trainingPhaseFollowing, context.Now, "training_map_reached_follow_leader")
		return TaskStepResult{Status: TaskStatusDoneForPeriod,
			TriggerReason: "training_map_reached", PeriodKey: c.periodKey(), Result: "follow_leader"}
	}

	if c.atRallyAnchor(snapshot) {
		if c.bot.mover.Busy() {
			c.bot.mover.Stop(context.Now, "training_rally_reached")
		}
		if !snapshot.Character.MountedKnown {
			if !c.bot.mover.AssumeUnmountedAfterSettle(context.Now) {
				return TaskStepResult{Status: TaskStatusWaitingData,
					TriggerReason: "training_mount_snapshot_unknown", BlockReason: "mounted_snapshot_pending"}
			}
			snapshot.Character.MountedKnown = true
			snapshot.Character.Mounted = false
		}
		if snapshot.Character.Mounted && !phase6CanFightMounted(
			snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) {
			c.bot.mover.DismountAndHold(context.Now, DismountOwnerTraining, "training_rally_reached")
			if err := c.bot.mover.TakeSendError(); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "training_dismount_failed", BlockReason: err.Error()}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_dismount_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				BlockReason: "mounted_snapshot_pending", PendingOperation: "training_dismount",
				RetainLeases: []LeaseKind{LeaseMovement}}
		}
		c.publishRally(context.Now)
		c.setPhase(trainingPhaseActive, context.Now, "training_rally_reached")
		// [FIX_LEADER_FIGHTS_ON_ARRIVAL 2026-09-08] TỚI CHỖ LÀ ĐÁNH, KHÔNG CHỜ
		// ĐỦ QUÂN.
		//
		// Observe() đã chuyển sang `c.ready = c.selfAtTrainingAnchor()` cho pha
		// active và ghi rõ lý do ở đó: cổng TẬP HỢP ĐỘI quyết định việc ĐI, không
		// quyết định việc ĐÁNH. Dòng này là chỗ CÒN SÓT của luật cũ, và nó nằm
		// đúng trên biên đội trưởng vừa tới nơi — tức đúng lúc vận hành quan sát
		// thấy "đội trưởng đến toạ độ train mà phải chờ team mới phát sinh PK".
		//
		// Hai tầng phải trả cùng một câu trả lời cho cùng một câu hỏi, nếu không
		// mỗi nhịp Tick lại lật cờ một lần (CLAUDE.md §5.2).
		c.rosterGatheredForAdvance = c.configuredRosterWithinLeaderLeash()
		c.ready = c.selfAtTrainingAnchor()
		result := "waiting_for_roster"
		if c.ready {
			result = "combat_active"
		}
		return TaskStepResult{Status: TaskStatusDoneForPeriod,
			TriggerReason: "training_rally_reached", PeriodKey: c.periodKey(), Result: result}
	}
	if c.bot.mover.Busy() {
		c.bot.mover.Tick(context.Now)
	} else if !c.bot.mover.GoTo(context.Now, c.admission.target.Anchor, false) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "training_rally_path_failed", BlockReason: "no_route_to_training_anchor"}
	}
	if err := c.bot.mover.TakeSendError(); err != nil {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "training_rally_send_failed", BlockReason: err.Error()}
	}
	return TaskStepResult{Status: TaskStatusWaitingReceipt,
		TriggerReason: "training_rally_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
		BlockReason: "movement_in_progress", PendingOperation: "training_rally",
		RetainLeases: []LeaseKind{LeaseMovement},
		Result: fmt.Sprintf("map:%d,x:%d,y:%d", c.admission.target.MapID,
			c.admission.target.Anchor.X, c.admission.target.Anchor.Y)}
}

func (c *TrainingController) reconcileClearMonsters(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if c.admission.valid && !c.admission.selfLeader {
		return taskNotApplicable("training_follower_delegated_to_follow_leader")
	}
	if !c.admission.valid || c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return taskParked("training_route_not_ready")
	}
	if c.phase == trainingPhaseFollowing {
		if !c.followerRallyAvailable(context.Now) {
			c.followerRallied = false
			return taskWaitingExternal("training_follower_waiting_for_rally")
		}
		if !c.followerRallyReady(context.Now) {
			// [FIX_SPOT_RETURN 2026-09-07] followerRallied là cờ DÍNH: một khi
			// đã đứng trên mốc, thành viên không bao giờ đi lại nữa. Bị dụ ra
			// khỏi bãi rồi thì cờ ấy nói dối, và thành viên đứng lì ở chỗ mất
			// dấu — cùng thế khoá với đội trưởng ở offAnchorNeedsReturn.
			//
			// Xoá cờ khi đã ra ngoài vành mốc để nhánh áp sát bên dưới nhận
			// lại việc. FOLLOW_LEADER vẫn là đường chính khi đội trưởng còn
			// nhìn thấy được; vế này là đáy cho lúc nó không thấy.
			if c.offAnchorNeedsReturn(snapshot) {
				c.followerRallied = false
			}
			if c.followerRallied || c.atRallyAnchor(snapshot) {
				c.followerRallied = true
				return taskWaitingExternal("training_follower_waiting_for_leader_at_rally")
			}
			if c.bot.mover == nil {
				return taskParked("training_mover_unavailable")
			}
			return taskReadyWithLeases("training_follower_rally_approach_due", []LeaseKind{LeaseMovement})
		}
		if !snapshot.Character.MountedKnown {
			if c.bot.mover == nil || !c.bot.mover.MountSnapshotSettled(context.Now) {
				return taskWaitingData("training_mount_snapshot_unknown")
			}
			return taskReadyWithLeases("training_follower_mount_settle_due", []LeaseKind{LeaseMovement})
		}
		if snapshot.Character.Mounted && !phase6CanFightMounted(
			snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) {
			return taskReadyWithLeases("training_follower_dismount_due", []LeaseKind{LeaseMovement})
		}
		return taskReady("training_follower_admission_due")
	}
	if c.phase != trainingPhaseActive {
		return taskWaitingExternal("training_rally_not_active")
	}
	if c.hasCombatTarget(context.Now) || c.bot.phase6CombatAttemptPending() {
		return taskWaitingExternal("phase6_combat_controller_active")
	}
	return taskDone(c.periodKey()+":clear", "training_area_clear")
}

func (c *TrainingController) stepClearMonsters(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_clear_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	if c.admission.valid && !c.admission.selfLeader {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_follower_delegated_to_follow_leader",
			Result:        "movement_released"}
	}
	if c.phase != trainingPhaseFollowing || !c.followerRallyAvailable(context.Now) {
		c.followerRallied = false
		return TaskStepResult{Status: TaskStatusWaitingExternal,
			TriggerReason: "training_follower_waiting", BlockReason: "leader_rally_pending"}
	}
	if !c.followerRallyReady(context.Now) {
		if c.followerRallied || c.atRallyAnchor(snapshot) {
			c.followerRallied = true
			return TaskStepResult{Status: TaskStatusWaitingExternal,
				TriggerReason: "training_follower_at_rally", BlockReason: "leader_visibility_or_leash_pending"}
		}
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "training_rally_movement_unavailable", BlockReason: "training_mover_unavailable"}
		}
		if c.bot.mover.Busy() {
			c.bot.mover.Tick(context.Now)
		} else if !c.bot.mover.GoTo(context.Now, c.admission.target.Anchor, false) {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_follower_rally_path_failed", BlockReason: "no_route_to_training_anchor"}
		}
		if err := c.bot.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_follower_rally_send_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_follower_rally_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
			BlockReason: "movement_in_progress", PendingOperation: "training_follower_rally",
			RetainLeases: []LeaseKind{LeaseMovement},
			Result: fmt.Sprintf("map:%d,x:%d,y:%d", c.admission.target.MapID,
				c.admission.target.Anchor.X, c.admission.target.Anchor.Y)}
	}
	if !snapshot.Character.MountedKnown {
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil || !c.bot.mover.AssumeUnmountedAfterSettle(context.Now) {
			return TaskStepResult{Status: TaskStatusWaitingData,
				TriggerReason: "training_mount_snapshot_unknown", BlockReason: "mounted_snapshot_pending"}
		}
		snapshot.Character.MountedKnown = true
		snapshot.Character.Mounted = false
	}
	// Xuống ngựa CHỈ khi route không thi triển được trên lưng ngựa. Bảng
	// HorseLimit của gsfightplan là nguồn duy nhất; xem phase6CanFightMounted.
	if snapshot.Character.Mounted && !phase6CanFightMounted(
		snapshot.Character.Faction, snapshot.Character.Route, snapshot.Character.Level) {
		c.bot.claimMovementLease(TaskIDFutureTrainClearMonsters, context)
		if c.bot.mover == nil {
			return TaskStepResult{Status: TaskStatusParked,
				TriggerReason: "training_dismount_unavailable", BlockReason: "training_mover_unavailable"}
		}
		if c.bot.mover.Busy() {
			c.bot.mover.Stop(context.Now, "training_follower_rally_reached")
		}
		c.bot.mover.DismountAndHold(context.Now, DismountOwnerTraining, "training_follower_rally_reached")
		if err := c.bot.mover.TakeSendError(); err != nil {
			return TaskStepResult{Status: TaskStatusFailedRetryable,
				TriggerReason: "training_dismount_failed", BlockReason: err.Error()}
		}
		return TaskStepResult{Status: TaskStatusWaitingReceipt,
			TriggerReason: "training_dismount_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
			BlockReason: "mounted_snapshot_pending", PendingOperation: "training_follower_dismount",
			RetainLeases: []LeaseKind{LeaseMovement}}
	}
	c.setPhase(trainingPhaseActive, context.Now, "follower_joined_training_rally")
	c.ready = c.configuredRosterWithinLeaderLeash()
	result := "waiting_for_roster"
	if c.ready {
		result = "combat_active"
	}
	return TaskStepResult{Status: TaskStatusDoneForPeriod,
		TriggerReason: "training_follower_active", PeriodKey: c.periodKey(), Result: result}
}

func (c *TrainingController) reconcileRepeat(context TaskContext) TaskEvaluation {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return taskWaitingData("server_snapshot_unavailable")
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return taskParked(reason)
	}
	c.Observe(snapshot, context.Now)
	if !c.Enabled() {
		return taskNotApplicable("training_disabled")
	}
	if !c.admission.selfLeader {
		return taskNotApplicable("training_follower_uses_follow_leader")
	}
	// Cùng một luật với stepRepeat: vòng bãi chỉ cần "mình là người dẫn và đang
	// đứng trên bãi của mình". Cổng đội hình gác việc ĐÁNH, không gác việc chọn
	// chỗ đứng trên chính cái bãi đã được giao.
	if c.phase != trainingPhaseActive {
		return taskParked("training_combat_not_active")
	}
	// [FIX_SPOT_MIGRATION 2026-09-07] / [FIX_SPOT_RETURN 2026-09-07]
	// HAI TRẠNG THÁI "PHẢI ĐI" THẮNG MỌI CỔNG CHỜ Ở DƯỚI.
	//
	// travelling = đã quyết định dời chỗ đứng và chưa tới nơi.
	// returning  = đang đứng ngoài vành mốc bãi (bị dụ đi, bị đẩy văng, vừa
	//              đuổi theo một con lạc đàn quá xa).
	//
	// Cả hai đều phải nằm TRƯỚC cổng spotClusterEngaged, vì cổng đó đếm quái
	// quanh MỐC BÃI: đứng xa mốc thì cụm quanh mốc luôn còn nguyên ⇒ cổng luôn
	// đóng ⇒ không lane nào đưa nhân vật về, và dây xích thì không cho nó đánh
	// gì ở chỗ mới. Đó đúng là thế khoá ở mục 2 (bị dụ ra rồi đứng im tại chỗ
	// mất dấu). Xem offAnchorNeedsReturn.
	//
	// Chúng cũng phải nằm trước cổng "một đòn đang bay": trong lúc dời chỗ thì
	// làn đánh của tuyến luyện cấp đã đóng (TravellingToSpot), nên chờ một đòn
	// bay xong là chờ một thứ sẽ không tới.
	travelling := c.spotMigrating
	returning := !travelling && c.offAnchorNeedsReturn(snapshot)
	if travelling || returning {
		if c.bot.mover == nil {
			return taskParked("training_mover_unavailable")
		}
		owner := c.bot.scheduler.Leases().MovementLease.Owner
		if c.bot.mover.Busy() && owner != "" && owner != TaskIDFutureTrainRepeat {
			// Làn di chuyển đang thuộc về người khác (tiếp cận mục tiêu, tự vệ,
			// chuyến hoạt động). Chờ, đừng giành — giành chân giữa chừng là
			// đúng cái thói quen sinh ra vòng lên/xuống ngựa.
			return taskParked("training_movement_owned_by_other_task")
		}
		if c.bot.mover.Busy() {
			// Chuyến đang chạy: giữ lease và POLL, đừng nhấp nháy READY mỗi
			// nhịp. Cùng khuôn với reconcileMoveRoute — trả READY liên tục ở
			// đây là sinh ra cặp READY<->WAITING_RECEIPT mỗi 0,66 giây, đúng
			// nguồn ngập log lớn nhất đã đo ở FOLLOW_LEADER.
			return taskMovementPollingWithLeases(context, "training_spot_travel",
				[]LeaseKind{LeaseMovement})
		}
		return taskReadyWithLeases("training_spot_travel_due", []LeaseKind{LeaseMovement})
	}
	// Cụm còn dày thì đánh tiếp; còn dưới ngưỡng thì vòng bãi được quyền chạy
	// dù trên màn hình vẫn còn một hai con. Xem spotClusterEngaged.
	//
	// Trừ khi đã đứng quá hạn: hết trainingSpotMaxDwell thì vòng bãi thắng, kể
	// cả khi quái vẫn hồi đều. Xem spotDwellExpired — thiếu vế này thì đáy bốn
	// phút không bao giờ chạm tới được.
	if c.spotClusterEngaged(snapshot, context.Now) && !c.spotDwellExpired(context.Now) {
		return taskWaitingExternal("phase6_combat_controller_active")
	}
	// Một đòn ĐANG BAY thì chờ nó xong, đừng cắt ngang để đổi chỗ đứng.
	if c.bot.phase6CombatAttemptPending() {
		return taskWaitingExternal("training_cast_in_flight")
	}
	if c.bot.mover == nil {
		return taskParked("training_mover_unavailable")
	}
	if c.bot.mover.Busy() {
		if c.bot.scheduler.Leases().MovementLease.Owner == TaskIDFutureTrainRepeat {
			return TaskEvaluation{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_wander_pending", BlockReason: "movement_in_progress",
				NextEligibleAt:   context.Now.Add(taskPollInterval),
				PendingOperation: "training_wander",
				RequiredLeases:   []LeaseKind{LeaseMovement}}
		}
		return taskParked("training_movement_owned_by_other_task")
	}
	if rest := c.bot.mover.WanderRestUntil(); !rest.IsZero() && context.Now.Before(rest) {
		return TaskEvaluation{Status: TaskStatusCooldown, TriggerReason: "training_wander_rest",
			BlockReason: "next_eligible_at", NextEligibleAt: rest}
	}
	return taskReadyWithLeases("training_repeat_route_due", []LeaseKind{LeaseMovement})
}

func (c *TrainingController) stepRepeat(context TaskStepContext) TaskStepResult {
	snapshot, ok := taskServerSnapshot(context.Snapshot)
	if !ok {
		return TaskStepResult{Status: TaskStatusWaitingData, TriggerReason: "snapshot_pending",
			BlockReason: "server_snapshot_unavailable"}
	}
	if reason := c.taskBlockReason(context.Now); reason != "" {
		return TaskStepResult{Status: TaskStatusParked, TriggerReason: "training_repeat_blocked",
			BlockReason: reason}
	}
	c.Observe(snapshot, context.Now)
	if !c.admission.selfLeader {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_repeat_not_leader", BlockReason: c.AdmissionBlockReason()}
	}
	// Vòng bãi CHỈ cần ba điều kiện: mình là người dẫn, mình đang đứng trên bãi
	// của mình, và cụm quái quanh chỗ đứng đã hết.
	//
	// Bản cũ đòi thêm configuredRosterWithinLeaderLeash() và CombatReady() —
	// mà CombatReady() chính là roster ấy, nên đó là cùng một cổng gác hai lần.
	// Đòi cả PT tụ đủ mới cho ĐỔI CHỖ ĐỨNG là lộn ngược nhân quả: chính việc đội
	// trưởng dịch sang chỗ mới (kèm storeRally) mới là thứ kéo cả PT đi theo.
	// Một thành viên rớt mạng, hoặc chỉ đơn giản là chưa tới lượt đồng bộ vị trí,
	// đủ để đóng băng vòng bãi của cả đội tới hết phiên.
	//
	// Đo trên log 26/08/2026: 307 dòng TRAINING_SPOT_PLAN đổi lấy đúng 2 dòng
	// TRAINING_SPOT_ADVANCED, và 3 dòng TRAINING_RALLY_READY. Vòng bãi gần như
	// chưa từng chạy — nên "đánh xong rồi chạy sang toạ độ khác" không bao giờ
	// xảy ra và nhân vật đứng nhìn chỗ trống chờ quái hồi sinh.
	//
	// Đội hình vẫn được giữ ở đúng chỗ của nó: cổng tập hợp vẫn gác việc ĐÁNH
	// (phase6RawGatherBlockReason) và dây xích vẫn gác việc ĐUỔI theo mục tiêu.
	// Ở đây chỉ còn quyết định nhân vật ĐỨNG Ở ĐÂU trên chính bãi của nó.
	if c.phase != trainingPhaseActive {
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_repeat_not_ready", BlockReason: c.AdmissionBlockReason()}
	}
	c.bot.claimMovementLease(TaskIDFutureTrainRepeat, context)
	// [FIX_SPOT_MIGRATION 2026-09-07] / [FIX_SPOT_RETURN 2026-09-07] Cùng hai vị
	// ngữ với reconcileRepeat, và phải xét TRƯỚC cụm quái.
	//
	// Đang trên đường thì việc duy nhất là ĐI CHO TỚI NƠI: không đếm cụm (số
	// đếm quanh một mốc chưa tới nơi là số rác — xem advanceSpotIfClear), không
	// buông làn giữa chừng (buông là mở cửa cho làn tiếp cận mục tiêu giành
	// chân, rồi goTo nhả chốt xuống-ngựa và cả hai bên thay nhau lên/xuống
	// ngựa mỗi 0,66 giây), và KHÔNG gọi advanceSpotIfClear.
	if c.spotMigrating || c.offAnchorNeedsReturn(snapshot) {
		if !c.spotMigrating {
			// Bị kéo ra khỏi mốc: mở chốt để cổng đánh đóng trong lúc lui về,
			// đúng luật "đi train thì tới nơi rồi mới đánh".
			c.beginSpotMigration(context.Now, c.spotCursor, c.spotCursor, "off_anchor_return")
		}
		return c.driveToSpotAnchor(snapshot, context)
	}
	// Cùng một thước đo với reconcileRepeat. Xem spotClusterEngaged.
	clusterEngaged := c.spotClusterEngaged(snapshot, context.Now)
	if clusterEngaged {
		// Cụm còn dày thì chưa dọn xong: xoá đồng hồ lặng để lát nữa phải đếm
		// lại từ đầu.
		c.spotClearSince = time.Time{}
	}
	// Cùng một vế nhượng bộ với reconcileRepeat: quá hạn đứng bãi thì cụm còn
	// dày cũng không giữ được PT ở lại. Xem spotDwellExpired.
	if clusterEngaged && c.spotDwellExpired(context.Now) {
		clusterEngaged = false
	}
	if clusterEngaged || c.bot.phase6CombatAttemptPending() {
		// ĐÒN ĐANG BAY KHÔNG PHẢI BẰNG CHỨNG CỤM CÒN QUÁI.
		//
		// Bản trước xoá spotClearSince cho CẢ hai điều kiện. Nhưng
		// phase6CombatAttemptPending chỉ nói "có một gói chiêu chưa nhận biên
		// nhận" — nó đúng gần như liên tục khi bot đang đánh, và nó vẫn đúng khi
		// mục tiêu là con quái CUỐI CÙNG hoặc một con nằm ngoài cụm. Xoá đồng hồ
		// lặng theo nó nghĩa là khoảng lặng 6 giây không bao giờ đếm hết, nên
		// nhánh "đã dọn xong" của advanceSpotIfClear không bao giờ tới được.
		//
		// Đo trên log 30/08/2026, đội trưởng TiêuPhong (0c8baf2dc7ae):
		//   TRAINING_SPOT_HOLD reason=cluster_clear_confirming remaining_npcs=0
		//   spot_index=1 dwell_ms=494417 max_dwell_ms=240000
		// tức đứng 8 phút 14 giây ở một chỗ ĐÃ HẾT QUÁI, gấp đôi hạn đứng bãi.
		// Đó chính là "PT TiêuPhong đã clear hết quái ở bãi mà nó không di
		// chuyển sang bãi train thứ 2".
		//
		// Buông lease di chuyển thì vẫn phải buông — không đi bộ giữa lúc một
		// đòn đang bay. Chỉ có ĐỒNG HỒ là không được đụng tới.
		return TaskStepResult{Status: TaskStatusNotApplicable,
			TriggerReason: "training_combat_started", Result: "movement_released"}
	}
	// Vòng bãi: dọn sạch cụm quái quanh chỗ đứng rồi chạy sang chỗ kế tiếp.
	//
	// Bản cũ gọi Mover.Wander ở đây, tức đi ngẫu nhiên trong bán kính lang
	// thang quanh chỗ phù đưa tới. Đi ngẫu nhiên không bao giờ chạm được cụm
	// quái nào nên FUTURE_COMBAT_TARGET_SELECT chỉ trả no_eligible_shadow_target
	// và nhân vật đứng im tại toạ độ phù đến.
	if c.advanceSpotIfClear(snapshot, context.Now) && c.bot.mover.Busy() {
		// Chỗ đứng vừa đổi: cắt chuyến cũ để chuyến mới xuất phát từ đầu.
		c.bot.mover.Stop(context.Now, "training_spot_changed")
	}
	return c.driveToSpotAnchor(snapshot, context)
}

// [FIX_SPOT_MIGRATION 2026-09-07] driveToSpotAnchor là ĐƯỜNG DUY NHẤT đưa đội
// trưởng tới mốc bãi trong vòng chỗ đứng: tới nơi thì xuống ngựa và đứng lại,
// chưa tới thì đi tiếp.
//
// Tách khỏi stepRepeat vì bây giờ có ba lối vào cùng cần đúng một hành vi:
// vừa đổi chỗ đứng, đang dở chuyến dời chỗ, và lui về mốc sau khi bị kéo đi.
// Ba lối mà ba bản chép tay thì chỉ cần một bản quên gọi Mover.Tick là chân
// đứng lại giữa đường — đúng lỗi đã đo ở reconcileMoveRoute.
func (c *TrainingController) driveToSpotAnchor(snapshot ServerSnapshot,
	context TaskStepContext) TaskStepResult {
	if c.bot.mover.Busy() && !c.atRallyAnchor(snapshot) {
		// Chuyến đang chạy: chỉ đẩy chân, KHÔNG mở chuyến mới. Mỗi lần gọi
		// Mover.GoTo cho một chuyến dài là một lần ReleaseAllDismountHolds +
		// một lệnh lên ngựa; gọi lại mỗi nhịp poll chính là nguồn của vòng
		// lên/xuống ngựa 0,66 giây.
		c.bot.mover.Tick(context.Now)
		return c.bot.movementStepResult("training_spot_move", context.Now)
	}
	if c.atRallyAnchor(snapshot) {
		if c.bot.mover.Busy() {
			c.bot.mover.Stop(context.Now, "training_spot_reached")
		}
		// XUỐNG NGỰA Ở MỌI BÃI — cùng một cổng với lần đến bãi đầu tiên ở
		// stepMoveRoute ("training_rally_reached").
		//
		// Bản cũ chỉ xuống ngựa đúng MỘT lần duy nhất trong stepMoveRoute, mà
		// task đó DONE-FOR-PERIOD ngay khi vào map (periodKey không mang số
		// bãi). Vòng bãi 2/3 của trưởng lão/bang chủ đi qua stepRepeat ở đây,
		// đến nơi thì trả "training_spot_holding" mà không đụng vào ngựa: chủ
		// PT vẫn cưỡi ngựa đứng giữa bãi, mọi chiêu bị
		// phase6CanFightMounted từ chối (Thiên Vương Thương HorseLimit=1 ở cả
		// hai chiêu chính), và đường thoát phase6CastNeedsDismount lại đòi
		// ĐÃ CÓ mục tiêu — vòng phụ thuộc hoàn toàn: không xuống ngựa thì
		// không có target, không có target thì không xuống ngựa. Đó chính là
		// "chủ PT không xuống ngựa, ngồi im trên ngựa và không tự đánh".
		if snapshot.Character.MountedKnown && snapshot.Character.Mounted &&
			!phase6CanFightMounted(snapshot.Character.Faction, snapshot.Character.Route,
				snapshot.Character.Level) {
			c.bot.mover.DismountAndHold(context.Now, DismountOwnerTraining, "training_spot_arrived")
			if err := c.bot.mover.TakeSendError(); err != nil {
				return TaskStepResult{Status: TaskStatusFailedRetryable,
					TriggerReason: "training_dismount_failed", BlockReason: err.Error()}
			}
			return TaskStepResult{Status: TaskStatusWaitingReceipt,
				TriggerReason: "training_dismount_pending", NextEligibleAt: context.Now.Add(taskPollInterval),
				BlockReason: "mounted_snapshot_pending", PendingOperation: "training_dismount",
				RetainLeases: []LeaseKind{LeaseMovement}}
		}
		if !snapshot.Character.MountedKnown &&
			c.bot.mover.AssumeUnmountedAfterSettle(context.Now) {
			snapshot.Character.MountedKnown = true
			snapshot.Character.Mounted = false
		}
		// [FIX_SPOT_MIGRATION 2026-09-07] Đã đứng trên mốc VÀ đã ở dưới đất:
		// chuyến kết thúc, mở lại cổng đánh ngay nhịp này.
		//
		// Đóng ở đây chứ không chỉ chờ Observe: nhả sớm một nhịp là ra đòn sớm
		// một nhịp. Observe vẫn giữ vai đáy chống kẹt cho các lối khác.
		c.endSpotMigration(context.Now, "arrived")
		// Đứng đúng chỗ và cụm chưa hồi: giữ nguyên vị trí, KHÔNG giữ làn di
		// chuyển — bộ điều khiển chiến đấu còn cần nó để áp sát mục tiêu mới.
		return TaskStepResult{Status: TaskStatusCooldown,
			TriggerReason: "training_spot_holding", BlockReason: "waiting_for_respawn",
			NextEligibleAt: context.Now.Add(taskPollInterval),
			Result: fmt.Sprintf("map:%d,spot:%d,x:%d,y:%d", c.admission.target.MapID,
				c.admission.target.SpotIndex, c.admission.target.Anchor.X,
				c.admission.target.Anchor.Y)}
	}
	if !c.bot.mover.GoTo(context.Now, c.admission.target.Anchor, false) {
		return TaskStepResult{Status: TaskStatusFailedRetryable,
			TriggerReason: "training_spot_path_failed", BlockReason: "no_route_to_training_spot"}
	}
	return c.bot.movementStepResult("training_spot_move", context.Now)
}

func (c *TrainingController) atRallyAnchor(snapshot ServerSnapshot) bool {
	if c == nil || !c.admission.valid || !snapshot.Character.PositionKnown ||
		snapshot.Character.MapID != c.admission.target.MapID {
		return false
	}
	radius := c.bot.config.ArriveRadius
	if radius <= 0 {
		radius = 160
	}
	point := mapdata.Point{X: snapshot.Character.Position.X, Y: snapshot.Character.Position.Y}
	return mapdata.Distance(point, c.admission.target.Anchor) <= radius
}

func (c *TrainingController) followerRallyAvailable(now time.Time) bool {
	if c == nil || !c.admission.valid || c.admission.selfLeader || c.bot.world == nil ||
		c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return false
	}
	processTrainingRallies.RLock()
	rally, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	processTrainingRallies.RUnlock()
	if !exists || rally.teamID != c.admission.teamID || rally.leaderID != c.admission.leaderID ||
		rally.mapID != c.admission.target.MapID || rally.publishedAt.IsZero() ||
		now.Sub(rally.publishedAt) > trainingRallyTTL {
		return false
	}
	return true
}

func (c *TrainingController) followerRallyReady(now time.Time) bool {
	return c.followerRallyAvailable(now) && c.configuredRosterWithinLeaderLeash()
}

// followerAtLeaderPost cho biết CHÍNH nhân vật này đã đứng đúng chỗ của nó:
// nhìn thấy đội trưởng (tức cùng map, cùng bản sao map) và nằm trong dây xích
// quanh đội trưởng.
//
// Chỉ đo bản thân với đội trưởng, không đo cả đội. Đây là chủ ý: một thành viên
// đã tới nơi không được phụ thuộc vào việc người thứ sáu có tới hay không —
// cổng đội hình đầy đủ là configuredRosterWithinLeaderLeash và nó có đáy riêng.
func (c *TrainingController) followerAtLeaderPost() bool {
	if c == nil || c.bot == nil || c.bot.world == nil ||
		!c.admission.valid || c.admission.selfLeader || c.admission.leaderID == 0 {
		return false
	}
	self, selfKnown := c.bot.world.Self()
	if !selfKnown || self.ID == 0 {
		return false
	}
	leader, leaderKnown := c.bot.world.EntityByPlayerID(c.admission.leaderID)
	if !leaderKnown || leader.ID == 0 {
		return false
	}
	return mapdata.Distance(
		mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		mapdata.Point{X: leader.Position.X, Y: leader.Position.Y},
	) <= float64(phase6HardLeashRadius)
}

// configuredRosterWithinLeaderLeash cho biết PT đã tụ đủ quanh đội trưởng chưa,
// VÀ có đáy: xem trainingRosterGatherGiveUp.
//
// Đồng hồ chạy từ lần đầu cổng đóng và được đặt lại mỗi lần cổng mở, nên một PT
// khoẻ mạnh không bao giờ chạm đáy. Chỉ PT có người không bao giờ tới mới chạm,
// và đó đúng là trường hợp phải cho những người còn lại đánh quái.
func (c *TrainingController) configuredRosterWithinLeaderLeash() bool {
	if c == nil {
		return false
	}
	// Once the bounded fail-open was earned, a transient roster sample must not
	// close combat again during the same training run.
	if c.rosterGatherAbandoned {
		return true
	}
	gathered := c.rosterGathered()
	now := c.lastObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	if gathered {
		if c.rosterGatheredSince.IsZero() {
			c.rosterGatheredSince = now
			return false
		}
		// Chỉ một quãng ĐỦ LIÊN TỤC mới được coi là đã tập hợp xong và mới
		// được phép bấm lại đồng hồ chờ. Một mẫu true lẻ giữa hai mẫu false
		// là nhiễu của vòng đồng bộ round-robin, không phải bằng chứng.
		if now.Sub(c.rosterGatheredSince) < trainingRosterGatherDwell {
			return false
		}
		c.rosterGatherSince = time.Time{}
		return true
	}
	c.rosterGatheredSince = time.Time{}
	if c.rosterGatherSince.IsZero() {
		c.rosterGatherSince = now
	}
	if now.Sub(c.rosterGatherSince) < trainingRosterGatherGiveUp ||
		!c.selfSettledAtTrainingAnchor() {
		return false
	}
	c.rosterGatherAbandoned = true
	if c.bot != nil && c.bot.log != nil {
		c.bot.log.Event("TRAINING_ROSTER_GATHER_ABANDONED",
			"team_number", c.bot.config.TeamNumber,
			"leader_player_id", c.admission.leaderID,
			"configured_members", len(c.admission.memberIDs),
			"waited", now.Sub(c.rosterGatherSince).String(), "outbound", false)
	}
	return true
}

// selfSettledAtTrainingAnchor prevents the roster timeout from authorizing a
// bot that is still travelling. It may release healthy members from a missing
// teammate only after this character has reached its assigned spot and stopped.
func (c *TrainingController) selfSettledAtTrainingAnchor() bool {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.admission.valid ||
		c.bot.world.MapTemplateID() != c.admission.target.MapID {
		return false
	}
	// KHÔNG đòi Mover rảnh và không đòi làn di chuyển trống.
	//
	// Điều cần chứng minh ở đây là "tôi đã tới chỗ của tôi", và đứng trong vành
	// ArriveRadius quanh đúng mốc được giao đã là bằng chứng đầy đủ. Đòi thêm
	// Mover rảnh biến một điều kiện VỊ TRÍ thành một điều kiện THỜI ĐIỂM: một
	// đội trưởng liên tục nhích trong bãi thì không bao giờ có nhịp nào rảnh,
	// nên đáy bỏ cuộc không bao giờ chạm và cổng tập hợp đóng vĩnh viễn.
	//
	// Đo trên log 30/08/2026: TRAINING_ROSTER_GATHER_ABANDONED chỉ bắn 53 lần
	// trên 300 nhân vật trong khi có 1.257 dòng mang
	// training_roster_not_within_leash; PT của DươngQuá được chia 3 chỗ đứng mà
	// cả lượt chỉ TRAINING_SPOT_ADVANCED 4 lần, không bao giờ tới spot_index=2,
	// và chỉ có 2 dòng TRAINING_RALLY_READY.
	self, known := c.bot.world.Self()
	if !known {
		return false
	}
	radius := c.bot.config.ArriveRadius
	if radius <= 0 {
		radius = 160
	}
	return mapdata.Distance(mapdata.Point{X: self.Position.X, Y: self.Position.Y},
		c.admission.target.Anchor) <= radius
}

// resetRosterGather mở lại cổng tập hợp khi một lượt luyện mới bắt đầu.
//
// Chỉ đổi pha hoặc đổi map mới là bằng chứng "lượt luyện khác": đội hình hụt
// vài nhịp thì không phải, nếu không thì cờ bỏ cuộc lại bị xoá liên tục.
func (c *TrainingController) resetRosterGather() {
	if c == nil {
		return
	}
	c.rosterGatherSince = time.Time{}
	c.rosterGatheredSince = time.Time{}
	c.rosterGatherAbandoned = false
}

func (c *TrainingController) rosterGathered() bool {
	if c == nil || c.bot == nil || c.bot.world == nil || !c.admission.valid ||
		c.admission.leaderID == 0 || len(c.admission.memberIDs) == 0 {
		return false
	}
	self, selfKnown := c.bot.world.Self()
	leader, leaderKnown := c.bot.world.EntityByPlayerID(c.admission.leaderID)
	if selfKnown && self.PlayerID == c.admission.leaderID {
		leader = self
		leaderKnown = true
	}
	if !leaderKnown || leader.ID == 0 {
		return false
	}
	leaderPoint := mapdata.Point{X: leader.Position.X, Y: leader.Position.Y}
	observed := 0
	for _, memberID := range c.admission.memberIDs {
		if memberID == 0 {
			return false
		}
		member := leader
		memberKnown := memberID == c.admission.leaderID
		if !memberKnown && selfKnown && self.PlayerID == memberID {
			member = self
			memberKnown = true
		}
		if !memberKnown {
			member, memberKnown = c.bot.world.EntityByPlayerID(memberID)
		}
		// CHƯA THẤY thì BỎ QUA, không coi là "đứng xa".
		//
		// Cùng một luật đã áp ở phase6TeamGathered, và cùng một lý do:
		// GameServer đồng bộ npc theo vòng round-robin mỗi khung hình một con,
		// nên một đồng đội thường xuyên rơi khỏi danh sách thực thể vài giây —
		// nhất là ở region đông, đúng nơi đang đánh nhau. Coi "chưa thấy" là
		// "chưa tụ" biến cổng này thành cổng đóng vì THIẾU GÓI TIN, mà thiếu gói
		// tin thì không có mốc thời gian nào mở nó ra: c.ready chớp tắt theo
		// từng nhịp đồng bộ và mỗi lần tắt là một lần cả PT ngừng đánh.
		//
		// Đây là "chủ PT đánh được 2 con quái rồi dừng lại đứng im" ở mục 6:
		// đội trưởng vào active, đánh vài đòn, rồi một đồng đội tới lượt đồng bộ
		// muộn và CombatBlockDetail đổi sang training_roster_not_within_leash.
		//
		// Vẫn fail-closed ở chỗ đáng fail-closed: nếu KHÔNG thấy được ai — kể cả
		// chính mình — thì không có bằng chứng đội hình nào và cổng vẫn đóng.
		if !memberKnown || member.ID == 0 {
			continue
		}
		observed++
		memberPoint := mapdata.Point{X: member.Position.X, Y: member.Position.Y}
		if mapdata.Distance(memberPoint, leaderPoint) > float64(phase6HardLeashRadius) {
			return false
		}
	}
	return observed > 0
}

// spotClusterEngaged trả lời đúng một câu: cụm quái QUANH CHỖ ĐỨNG còn đủ dày
// để ở lại đánh tiếp không.
//
// Đây là thước đo thay cho hasCombatTarget trong vòng bãi, và việc thay là bắt
// buộc chứ không phải tinh chỉnh. hasCombatTarget đọc sổ mục tiêu dùng chung của
// PT, mà sổ đó được đội trưởng công bố cho MỌI mục tiêu trong dây xích 1.200
// MPS quanh mốc đội hình — rộng gấp đôi vành dọn bãi. Trên một bãi luyện thì
// luôn có ít nhất một con trong dây xích đó, nên FUTURE_TRAIN_REPEAT không bao
// giờ ra khỏi WAITING_EXTERNAL và advanceSpotIfClear không bao giờ được gọi.
//
// Đo trên log 30/08/2026 (6 PT, 38 phút): FUTURE_TRAIN_REPEAT chỉ vào READY
// đúng 6 lần, trong khi nó nằm ở phase6_combat_controller_active và
// training_combat_not_active; toàn bộ 476 dòng TRAINING_SPOT_PLAN đều mang
// spot_index=0 và không có một dòng TRAINING_SPOT_ADVANCED nào. Đó là "các PT
// đi train chưa bao giờ chạy được sang toạ độ thứ 2".
//
// Hai bên của vòng bãi — nhánh xét (reconcileRepeat) và nhánh chạy (stepRepeat)
// — phải hỏi CHUNG hàm này. Lệch nhau là công thức của livelock: một bên bảo
// còn việc, bên kia bảo không làm được.
func (c *TrainingController) spotClusterEngaged(snapshot ServerSnapshot, now time.Time) bool {
	if c == nil {
		return false
	}
	remaining, counted := c.hostileNPCsNearSpot(snapshot, now)
	if !counted {
		// Chưa đếm được thì giữ nguyên hành vi cũ: còn mục tiêu chung thì đánh.
		return c.hasCombatTarget(now)
	}
	return remaining >= trainingSpotClearThreshold
}

func (c *TrainingController) hasCombatTarget(now time.Time) bool {
	if c == nil || !c.admission.valid {
		return false
	}
	registry, ok := gscombat.ProcessPartyCombatRegistry.Snapshot(c.bot.config.TeamNumber, now)
	return ok && registry.TeamID == c.admission.teamID && registry.HasTarget && registry.Target.ValidAt(now)
}

func (c *TrainingController) publishRally(now time.Time) {
	c.storeRally(now, "TRAINING_RALLY_READY")
}

func (c *TrainingController) refreshRally(now time.Time) {
	if c == nil || c.phase != trainingPhaseActive || !c.admission.valid ||
		!c.admission.selfLeader || c.bot == nil {
		return
	}
	processTrainingRallies.RLock()
	current, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	processTrainingRallies.RUnlock()
	if exists && c.rallyMatchesAdmission(current) && !current.publishedAt.IsZero() &&
		now.Sub(current.publishedAt) < trainingRallyRefresh {
		// Adopt a matching rally after reconnect/controller reconstruction.
		c.rallyKey = current
		return
	}
	c.storeRally(now, "TRAINING_RALLY_REFRESHED")
}

func (c *TrainingController) rallyMatchesAdmission(rally trainingRallyState) bool {
	return c != nil && c.admission.valid && rally.teamID == c.admission.teamID &&
		rally.leaderID == c.admission.leaderID && rally.mapID == c.admission.target.MapID
}

func (c *TrainingController) storeRally(now time.Time, event string) {
	if c == nil || !c.admission.valid || !c.admission.selfLeader {
		return
	}
	rally := trainingRallyState{
		teamID: c.admission.teamID, leaderID: c.admission.leaderID,
		mapID: c.admission.target.MapID, spotRevision: c.spotRevision,
		spotIndex: c.admission.target.SpotIndex, publishedAt: now,
	}
	processTrainingRallies.Lock()
	processTrainingRallies.byTeam[c.bot.config.TeamNumber] = rally
	processTrainingRallies.Unlock()
	c.rallyKey = rally
	if c.bot.log != nil {
		c.bot.log.Event(event, "team_number", c.bot.config.TeamNumber,
			"team_id", rally.teamID, "leader_id", rally.leaderID, "map_id", rally.mapID,
			"spot_revision", rally.spotRevision, "spot_index", rally.spotIndex,
			"spot_count", c.admission.target.SpotCount,
			"x", c.admission.target.Anchor.X, "y", c.admission.target.Anchor.Y, "outbound", false)
	}
}

func (c *TrainingController) clearPublishedRally() {
	if c == nil || c.rallyKey.teamID == 0 || c.bot == nil {
		return
	}
	processTrainingRallies.Lock()
	current, exists := processTrainingRallies.byTeam[c.bot.config.TeamNumber]
	if exists && current == c.rallyKey {
		delete(processTrainingRallies.byTeam, c.bot.config.TeamNumber)
	}
	processTrainingRallies.Unlock()
	c.rallyKey = trainingRallyState{}
}

func (c *TrainingController) periodKey() string {
	if c == nil || !c.admission.valid {
		return "training"
	}
	return fmt.Sprintf("training:%d:%d:%d", c.bot.config.TeamNumber,
		c.admission.teamID, c.admission.target.MapID)
}

func (c *TrainingController) setPhase(next trainingPhase, now time.Time, reason string) {
	if c == nil {
		return
	}
	if c.phase == next {
		if next == trainingPhaseWaiting && c.phaseReason != reason {
			c.phaseSince = now
			c.phaseReason = reason
		}
		return
	}
	previous := c.phase
	enteredAt := c.phaseSince
	c.followerRallied = false
	switch next {
	case trainingPhaseTraveling, trainingPhaseFollowing, trainingPhaseActive:
		// Tới được các pha này nghĩa là các cổng mềm ĐÃ MỞ một lần: pha
		// following/active là nhân vật đã đứng trên bãi, pha traveling là chuyến
		// đi đã được nhận và gói dịch chuyển đã bay.
		//
		// Vì sao traveling cũng phải chốt: cổng mềm chớp tắt theo nhịp lease và
		// theo giãn cách mời tổ đội, nên trong lúc đang đi, admission rơi xuống
		// false một nhịp là pha bị kéo về waiting, rồi nhịp sau lại vào
		// traveling — và mỗi vòng như vậy gửi lại một lá Càn Khôn Phù. Đo trên
		// log 30/08/2026, đội trưởng ShaoKahn (char_id=d3e6adc60094): 28 lượt
		// waiting->traveling và 26 lượt traveling->waiting trong một phiên, tất
		// cả mang reason=organization_task_pending_team_invite:OnagaDragon, kèm
		// ORG_TRAVEL_MAP_TIMEOUT tới attempts=6 cho cùng một đích map 110. Đó là
		// "team ShaoKahn đang ở Hoàng Lăng Tây Hạ rồi lại sang Tiến Cúc Động".
		//
		// Chuyến đi là một cam kết HỮU HẠN và có hạn chờ riêng; huỷ nó giữa
		// đường không sửa được cổng mềm nào, chỉ tốn gói tin.
		if !c.softGatesLatched {
			c.softGatesLatched = true
			c.softGateLatchedAt = now
			c.softGateLogged = false
		}
	case trainingPhaseWaiting, trainingPhaseDisabled:
		// Chỉ những lý do CỨNG mới đưa được pha về đây sau khi đã có chốt: đổi
		// cấp ra ngoài khoảng luyện, đổi tổ đội, đổi map, hoặc một hoạt động
		// khác giành quyền. Cả bốn đều là lý do chính đáng để nhả chốt.
		c.softGatesLatched = false
		c.softGateLatchedAt = time.Time{}
		c.softGateLogged = false
	}
	// Rời pha active nghĩa là lượt luyện này đã kết thúc: cổng tập hợp được mở
	// lại cho lượt sau. Giữ nguyên trong khi vẫn ở active, nếu không thì mỗi
	// lần đội hình hụt nhịp lại phải chờ trọn ba phút.
	if previous == trainingPhaseActive {
		c.resetRosterGather()
	}
	c.phase = next
	c.phaseSince = now
	c.phaseReason = reason
	if c.bot != nil {
		logFSMTransition(c.bot.log, "training", string(previous), string(next), reason,
			now, enteredAt, "team_number", c.bot.config.TeamNumber,
			"target_map_id", c.admission.target.MapID)
	}
}

func trainingTaskID(id TaskID) bool {
	switch id {
	case TaskIDFutureTrainMoveRoute, TaskIDFutureTrainClearMonsters, TaskIDFutureTrainRepeat:
		return true
	default:
		return false
	}
}

func (b *Bot) registerTrainingTaskAdapters() error {
	if b == nil || b.scheduler == nil || b.training == nil || !b.training.Enabled() {
		return nil
	}
	registrations := []struct {
		id        TaskID
		priority  int
		dependsOn []TaskID
		leases    []LeaseKind
		reconcile TaskReconcileFunc
		step      TaskStepFunc
	}{
		{TaskIDFutureTrainMoveRoute, trainingMovePriority, []TaskID{},
			[]LeaseKind{LeaseAction, LeaseMovement, LeaseItem},
			b.training.reconcileMoveRoute, b.training.stepMoveRoute},
		{TaskIDFutureTrainClearMonsters, trainingClearPriority,
			[]TaskID{TaskIDFutureTrainMoveRoute}, []LeaseKind{},
			b.training.reconcileClearMonsters, b.training.stepClearMonsters},
		{TaskIDFutureTrainRepeat, trainingRepeatPriority,
			[]TaskID{TaskIDFutureTrainClearMonsters}, []LeaseKind{LeaseMovement},
			b.training.reconcileRepeat, b.training.stepRepeat},
	}
	for _, registration := range registrations {
		id := registration.id
		definition, ok := FutureTaskDefinition(registration.id)
		if !ok {
			return fmt.Errorf("training task definition missing: %s", registration.id)
		}
		definition.Priority = registration.priority
		definition.Dependencies = registration.dependsOn
		definition.TeamPurpose = TeamPurposeNone
		definition.SafeZoneRequired = false
		definition.EventConflictPolicy = EventConflictParkWhenActive
		definition.RequiredLeases = registration.leases
		definition.ConflictsWithItemWorkflow = registration.id != TaskIDFutureTrainClearMonsters
		definition.WatchdogTimeout = trainingWaitTimeout
		definition.RequiredSnapshots = []SnapshotKind{
			SnapshotCharacter, SnapshotWorld, SnapshotTeam, SnapshotInventory,
			SnapshotEquipment, SnapshotCrafting, SnapshotEvent,
		}
		if err := b.scheduler.Register(TaskRegistration{
			Definition: definition,
			Reconcile:  registration.reconcile,
			Step:       registration.step,
			Recover: func(context TaskRecoveryContext) TaskRecoveryResult {
				return b.recoverTask(id, context)
			},
		}); err != nil {
			return fmt.Errorf("register %s: %w", registration.id, err)
		}
	}
	return nil
}

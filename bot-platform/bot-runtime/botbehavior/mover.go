package botbehavior

import (
	"math"
	"math/rand"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gsmove"
	"kiemthe/bot-platform/bot-runtime/gsprotocol"
	"kiemthe/bot-platform/bot-runtime/gsworld"
	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Sender là cách gửi một gói đã dựng sẵn ra GameServer.
type Sender interface {
	Send(packet []byte) error
}

// SendCounter is an optional extension for senders that expose a cumulative
// count of packets successfully handed to the socket.
type SendCounter interface {
	SentPackets() uint64
}

// Router cấp đường đi trên dữ liệu địa hình gốc của game.
//
// Tách thành interface để phần hành vi không dính vào chuyện dữ liệu nằm ở
// SQLite, trong bộ nhớ hay đâu khác. Mọi map id ở đây là ID BẢN MẪU (maplist),
// không phải SubWorldID.
type Router interface {
	// Route trả về các chặng MPS từ from tới to. Mỗi chặng là một lệnh
	// c2s_npcrun và đã được bảo đảm là đoạn thẳng đi được.
	Route(mapID int32, from, to mapdata.Point) (mapdata.Route, error)
	// NearestWalkable nắn một điểm về ô đi được gần nhất, né cả ô bẫy dịch
	// chuyển sang map khác.
	NearestWalkable(mapID int32, point mapdata.Point) (mapdata.Point, bool)
	// NearestWalkableWithin giống NearestWalkable nhưng chặn bán kính nắn theo
	// số ô. Dùng cho những điểm mà "nắn đi quá xa" tự nó đã là câu trả lời sai,
	// ví dụ chỗ đứng trong đội hình.
	NearestWalkableWithin(mapID int32, point mapdata.Point, radiusCells int) (mapdata.Point, bool)
	// RandomWalkable chọn một đích đi lang thang trong bán kính cho trước.
	RandomWalkable(mapID int32, from mapdata.Point, radius float64, random *rand.Rand) (mapdata.Point, bool)
	// MarkDeadCell ghi nhận một ô mà server đã chứng minh là không vào được, để
	// những lần tìm đường sau né hẳn nó. Trả về true ở lần đánh dấu đầu tiên.
	MarkDeadCell(mapID int32, point mapdata.Point) bool
	// Known cho biết map có dữ liệu địa hình được cấp phép hay không.
	Known(mapID int32) bool
	// Describe mô tả ngắn gọn một map để ghi log.
	Describe(mapID int32) string
}

// moveState là trạng thái của máy trạng thái di chuyển.
type moveState int

const (
	stateIdle     moveState = iota // đang nghỉ, chờ lệnh mới
	stateMounting                  // đã gửi lệnh lên ngựa, chờ xác nhận
	stateMoving                    // đang đi hết các chặng của đường đã tìm
)

func (state moveState) name() string {
	switch state {
	case stateMounting:
		return "mounting"
	case stateMoving:
		return "moving"
	default:
		return "idle"
	}
}

const (
	protocolSyncPlayer     uint8 = 74
	protocolSyncPlayerMin  uint8 = 75
	protocolSyncPlayerMin2 uint8 = 76
	protocolSyncPlayerMin3 uint8 = 77
	mountedPlayerFlag            = 0x20
	playerSyncFixedSize          = 39
	playerSyncMinSize            = 7
	playerSyncFightSize          = 11
	playerSyncFullSize           = 22
)

const (
	mountActionHardTimeout = 30 * time.Second

	// moverRequiredMountAttemptCap là số lần xin lên ngựa tối đa cho MỘT chuyến
	// đi, kể cả chuyến khai requireMounted. Quá mốc thì đi bộ.
	//
	// CƯỠI NGỰA LÀ TỐI ƯU TỐC ĐỘ, KHÔNG PHẢI ĐIỀU KIỆN ĐÚNG SAI.
	//
	// Bản trước để nhánh requireMounted thử lại VÔ HẠN — ghi chú ở
	// continueAfterMount nói thẳng "only an explicit GoToMounted journey keeps
	// retrying". Nhưng lease MOVEMENT bị giữ suốt quãng đó, và một task giữ
	// lease di chuyển thì chặn luôn cả làn đánh: bộ chọn mục tiêu trả
	// block_reason=movement_transaction:<task>:<op>, mà nhánh xuống ngựa
	// (phase6CastNeedsDismount) chỉ mở khi lý do đúng bằng "combat_mounted".
	// Nên hỏng một lệnh lên ngựa = nhân vật vừa không đi, vừa không đánh, vừa
	// không xuống được ngựa.
	//
	// Đo trên log 02/09/2026: 336 trong 389 dòng MOVE_LEASE_STALLED mang
	// mover_state=mounting và TẤT CẢ đều lease_owner=FUTURE_TRAIN_REPEAT, dài
	// tới stall_ms=211187 — đúng 6 vòng (hạn cứng 30 giây + giãn cách 5 giây)
	// trước khi watchdog 240 giây dọn. MộDungPhục kẹt như thế từ 20:26:02 tới
	// 20:31:02. Cùng lúc, đội trưởng TiêuPhong có 62/137 dòng PK_IDLE mang
	// block_reason=movement_transaction:FUTURE_TRAIN_REPEAT:training_wander và
	// ngồi trên ngựa 56/60 mẫu — đúng mục 3.
	//
	// Ba lần là đủ để phân biệt "gói rơi" với "không cưỡi được": ba lần hụt
	// nghĩa là server im lặng có hệ thống (thường là chưa mặc ngựa), và lúc đó
	// đi bộ về đích còn hơn đứng yên.
	moverRequiredMountAttemptCap = 3

	// [FIX_COMBAT_MOUNT_TUG 2026-09-07] moverCombatHoldGrace là khoảng ân hạn
	// của chốt đứng-dưới-đất do CHIẾN ĐẤU đặt: trong quãng này một hành trình
	// dài không được nhả nó, chuyến đi chuyển sang đi bộ.
	//
	// Ba giây là bốn nhịp poll của làn đánh (taskPollInterval ~0,66 s) cộng
	// biên. Ngắn hơn thì một khe im lặng giữa hai đòn đủ để chuyến đi giành
	// được con ngựa và vòng giằng co sống lại; dài hơn thì một trận vừa kết
	// thúc vẫn ghim nhân vật đi bộ lâu hơn cần thiết.
	moverCombatHoldGrace = 3 * time.Second
	// [FIX_MOUNT_RETRY_CAP 2026-09-04] Cú lên ngựa TÙY CHỌN (prepare_follow)
	// dùng cùng trần 3 lần, rồi nghỉ 45 giây. Trước đây nó xin mỗi 5 giây vô
	// hạn khi server im lặng (không có ngựa / server thấy đã cưỡi rồi) — vòng
	// MOUNT_UNAVAILABLE của CôngTônChỉ trong 14 phút trên log 03/09/2026.
	moverOptionalMountBackoff = 45 * time.Second

	// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] CỬA SỔ TRƯỢT cho lệnh lên ngựa, tính
	// theo THỜI GIAN chứ không theo chuyến đi.
	//
	// Vì sao trần cũ không bao giờ chạm: mountAttempts thuộc về CHUYẾN ĐI và bị
	// beginJourney xoá ở mỗi chuyến (mover.go, beginJourney). Một nhân vật bám
	// đội trưởng đi một chuỗi chặng ngắn — mỗi lần leader nhích là một chuyến
	// mới — nên bộ đếm về 0 trước khi kịp tới 3. Đo trên log 03/09/2026, nhân
	// vật CôngTônChỉ (d89fc8383840): 3 dòng MOUNT_UNAVAILABLE (20:45:16,
	// 20:45:47, 20:49:05) và CẢ BA đều `required=true` — tức thuộc nhánh mà
	// trần cũ (`!m.requireMounted && ...`) không hề áp.
	//
	// Cửa sổ trượt vá cả hai lỗ: nó sống xuyên chuyến, và nó áp cho CẢ nhánh
	// requireMounted (nhánh trước đây xin vô hạn trong chuyến, mover.go
	// mountStillRequired). Trần vẫn không phải là đồng hồ đếm ngược (CLAUDE.md
	// §5.6) — nó đếm VIỆC ĐÃ LÀM trong một quãng, nên một nhân vật thật sự lên
	// được ngựa sẽ tự xoá nó qua ObserveMountAck/ObservePlayerMountSync.
	moverMountWindow = 60 * time.Second
	// moverMountWindowCap là số lệnh lên ngựa tối đa trong một cửa sổ. Ba lần
	// trong một phút là đã đủ kết luận "nhân vật này không có ngựa để cưỡi".
	moverMountWindowCap = 3
	// [FIX_COMBAT_MOUNT_HOLD 2026-09-04] Quãng nhịn lên ngựa sau khi xuống vì
	// chiến đấu. Client gốc không có AI lên ngựa tự động; người chơi thật sau
	// một pha đánh cũng không nhảy lên ngựa ngay nhịp kế tiếp.
	moverCombatRemountQuiet = 8 * time.Second
	dismountAckHardTimeout  = 15 * time.Second
	deferredLegHardTimeout  = 10 * time.Second
	selfSnapshotHardTimeout = 15 * time.Second
)

// moverMountDistanceFloor là quãng đường ngắn nhất mà việc lên ngựa còn đáng giá.
//
// Dưới mốc này thì đi bộ: một lượt lên ngựa tốn một gói c2s_itemride cộng một
// vòng chờ s2c_itemride (đo được 200-240 ms trên log 26/08/2026), rồi tới nơi
// phải xuống lại — tổng cộng nhiều hơn phần thời gian ngựa tiết kiệm được trên
// một quãng ngắn.
//
// Chọn 1.200 MPS bằng cách đo đúng quãng mà nhánh tiến vào giao tranh phải đi:
// phase6CombatApproachDestination trả về một điểm cách mục tiêu ĐÚNG một tầm
// chiêu, nên quãng đường thật chỉ là phần vượt tầm, tức nhiều nhất bằng
// phase6CombatApproachBudget — 400 MPS cho chiêu bắn xa, 700 MPS cho chiêu cận
// chiến. 1.200 để lại biên cho một lần nắn đường, mà vẫn nằm dưới quãng đi
// thường gặp giữa hai quầy dịch vụ trong thành (đo trên log 26/08/2026: các
// chuyến MOVE_PLAN trong thành dài 1.760 và 6.100 MPS). Nhờ vậy nhánh tiến vào
// KHÔNG bao giờ lên ngựa nữa, còn chuyến đi thật trong thành thì vẫn cưỡi.
const moverMountDistanceFloor = 1200.0

// Đường đi nhiều chặng phải nằm trong HÀNG ĐỢI DI CHUYỂN của server, không phải
// trong vòng chờ của bot.
//
// Đây là chỗ sinh ra hiện tượng "đi một đoạn rồi dừng lại tính đường". Bản cũ
// gửi chặng kế tiếp chỉ khi ảnh chụp vị trí của CHÍNH BOT cho thấy đã tới chặng
// hiện tại — mà ảnh chụp đó đi theo vòng round-robin của region (xem
// gsworld/sync_cadence.go) nên trễ 2–10 giây. Nhân vật chạy hết chặng, server
// cho DoStand, rồi đứng im tới khi gói đồng bộ về. Đo trên log 26/08/2026:
// 6.720 mẫu khoảng cách MOVE_LEG_ACK -> MOVE_LEG_SENT kế tiếp, TRUNG BÌNH
// 2.594 ms; đúng bằng một vòng nhịp đồng bộ.
//
// Server đã có sẵn cơ chế đúng: KNpc::m_cMoveQueue. KProtocolMgr::NpcRunCommand
// (kprotocolmgr.cpp:4126) chuyển sang nhánh NỐI ĐƯỜNG khi nhân vật đang do_run
// và gói mang nOrg khác 0 — nó gọi RunTo(x, y, TRUE), tức NewPath -> PushMovePos
// thay vì đặt lại đích. KNpc::ServeMove pop chặng kế tiếp ngay trong khung hình
// nhân vật chạm chặng hiện tại (knpc.cpp:4356), nên nhân vật KHÔNG dừng lại
// giữa hai chặng. Client thật dùng đúng cơ chế này trong KPlayer::ProcessAutoPath.
const (
	// moverQueuedLegLimit là số chặng nhiều nhất được giữ trong hàng đợi server.
	//
	// KD_MAX_NPC_MOVE_POS = 16 (knpcdef.h:483) và KNpcMoveQueue::IsEmpty() so hai
	// con trỏ nên chỉ 15 ô dùng được; đẩy quá số đó thì PushMovePos ghi đè ô cuối
	// và một chặng biến mất giữa đường. 12 để lại biên cho các chặng server chưa
	// kịp tiêu thụ. Đo trên log 26/08/2026: đường dài nhất có 13 chặng, 74% chỉ
	// một chặng.
	moverQueuedLegLimit = 12

	// moverRunSpeedFloor là tốc độ chạy CHẬM NHẤT còn hợp lý, MPS mỗi giây.
	//
	// KNpc::ServeStepMove dịch nhân vật m_CurrentRunSpeed MPS mỗi khung hình và
	// GAME_FPS = 18 (gamedatadef.h:28). Người chơi chạy bộ có m_RunSpeed = 10
	// (kprotocolmgr.cpp:2587) nên tốc độ danh nghĩa là 180 MPS/giây, cưỡi ngựa
	// còn nhanh hơn. Lấy 120 làm SÀN: ước lượng chậm hơn thực tế thì hạn chờ
	// rộng ra và mốc tới nơi lùi lại — cả hai đều là phía an toàn.
	moverRunSpeedFloor = 120.0

	// moverArrivalEstimateMargin là biên cộng thêm vào mốc tới nơi ước lượng.
	moverArrivalEstimateMargin = 2 * time.Second
)

// Mover thực thi việc di chuyển: nhận một đích, tìm đường trên địa hình thật,
// lên ngựa, rồi gửi từng chặng và theo dõi tiến độ.
//
// Mover KHÔNG quyết định đi đâu. Chọn đích là việc của Follower (bám đội trưởng)
// hoặc của chế độ đi lang thang. Tách như vậy thì đổi chính sách chọn đích không
// đụng tới tìm đường hay thực thi.
type Mover struct {
	config Config
	log    *botlog.Logger
	send   Sender
	world  *gsworld.World
	router Router
	random *rand.Rand

	state      moveState
	stateSince time.Time
	nextAction time.Time
	// idleUntil là NHỊP ĐI LANG THANG, không phải van chặn di chuyển.
	//
	// Vì sao phải là một trường riêng: rest() trước đây hẹn giờ nghỉ bằng chính
	// nextAction, mà goTo() lại trả về false lặng lẽ khi now.Before(nextAction).
	// Hệ quả là MỌI chuyến đi có mục đích sau một lần tới nơi đều bị chặn tới
	// IdleMax. Sau khi Phase 8 nới IdleMin/IdleMax lên 45/180 giây để giảm gói
	// đồng bộ vị trí, cái van đó thành 3 phút đứng im.
	//
	// Đo trên log 17/08/2026 (phase9): sau MOVE_ARRIVED + "MOVE_REST reason=arrived
	// seconds=159", tộc trưởng EzioAuditore mất đúng 160 giây mới lập được đường
	// tới Đặc sứ, trong khi hạn TravelTimeout của nghi thức lập tộc chỉ 180 giây —
	// nên FSM tộc bị xé (travel_timeout_teardown) rồi lập lại từ đầu. Cùng cơ chế
	// đó làm khoảng cách giữa hai lần cường hoá của cùng một nhân vật có trung vị
	// 176,7 giây và 71% lần cường hoá bị nối tiếp bằng một chuyến đi lang thang.
	//
	// Giờ nghỉ chỉ còn dùng cho Wander. Việc có mục đích đi ngay.
	idleUntil time.Time
	path      []mapdata.Point
	// legIndex là chặng KẾ TIẾP sẽ được đẩy sang server, không phải chặng nhân
	// vật đang chạy. Chặng đã đẩy thuộc về hàng đợi của server; bot không quan
	// sát được nó đang ở chặng nào và cũng không cần biết. Xem moverQueuedLegLimit.
	legIndex int
	// legTarget là đích của chặng VỪA GỬI, dùng để khớp gói s2c_npcrun trả về.
	// Không dùng path[legIndex] được nữa vì con trỏ đó đã chạy trước.
	legTarget      mapdata.Point
	legTargetKnown bool
	legSentAt      time.Time
	legAcked       bool
	legAckedAt     time.Time
	legProtocol    uint8
	// journeyDeadline là hạn chờ của CẢ hành trình, thay cho hạn của một chặng.
	// Khi mọi chặng nằm trong hàng đợi server thì legSentAt không còn nói được
	// nhân vật đã chạy bao lâu.
	journeyDeadline time.Time
	// journeyArriveBy là mốc tới nơi ước lượng, tính từ quãng đường còn lại và
	// moverRunSpeedFloor. Đây là hiểu biết cục bộ mà ảnh chụp round-robin chưa
	// có — chính là thứ client thật dùng để chuyển sang tư thế đứng ngay khi
	// dừng chân. Chỉ có nghĩa khi đã đẩy hết chặng.
	journeyArriveBy time.Time
	deferredLeg      bool
	deferredLegSince time.Time
	sendRetryAt      time.Time
	lastSeen         gsworld.Position
	lastPosRev       uint64
	sameCount        int
	selfMissingSince time.Time

	// goal là đích cuối của hành trình hiện tại, để nơi gọi biết có cần tính
	// lại đường hay không khi đội trưởng nhích đi vài bước.
	goal    mapdata.Point
	hasGoal bool
	// lastArrival là đích của hành trình vừa ĐI HẾT, và nó là hiểu biết CỤC BỘ
	// mà ảnh chụp của server chưa có. Vị trí của chính bot đi theo vòng đồng bộ
	// round-robin của region (xem phase6_freshness.go) nên trễ 5–10 giây: ngay
	// sau khi dừng chân, self.Position vẫn còn là chỗ cũ. Client thật không gặp
	// chuyện này vì nó biết mình vừa đi tới đâu; Mover có đúng thông tin đó.
	//
	// Chỉ có giá trị khi hành trình KẾT THÚC bình thường. Một chuyến bị Stop cắt
	// ngang không chứng minh được gì nên xoá luôn.
	lastArrival      mapdata.Point
	lastArrivalKnown bool
	// exactGoal requires the final leg to enter the destination cell instead of
	// accepting the normal broad arrival radius used for following players.
	exactGoal        bool
	goalArriveRadius float64
	// keepMounted giữ bot trên lưng ngựa sau khi tới nơi. Bám theo đội trưởng
	// thì xuống ngựa mỗi lần đuổi kịp là vô nghĩa, vài giây sau lại phải lên.
	keepMounted bool

	// mounted là trạng thái ngựa theo xác nhận của server, không phải theo ý bot.
	mounted      bool
	mountedKnown bool
	// mountSnapshotUnknownSince bắt đầu cửa sổ chờ snapshot sau login/đổi map.
	// Server không gửi s2c_itemride khi trạng thái nạp từ DB vẫn là chưa cưỡi.
	mountSnapshotUnknownSince time.Time
	// mountRequestedAt là lần gần nhất đã gửi lệnh lên ngựa. Server chỉ trả lời
	// một lần, nên gửi lại khi chưa hết thời gian chờ chỉ tốn gói.
	mountRequestedAt time.Time
	// mountSendPending means the ride packet was throttled before it reached the
	// socket. It uses a short retry without triggering mount fallback/backoff.
	mountSendPending bool
	// mountRetryAt là lúc được phép thử lại sau một lần server không xác nhận.
	// Không khóa vĩnh viễn: Equipper có thể vừa mặc ngựa xong sau lần thử hụt.
	mountRetryAt time.Time
	// waitingMountAck phân biệt đang chờ s2c_itemride với đang nằm trong khoảng
	// giãn cách trước lần thử kế tiếp.
	waitingMountAck bool
	mountDeadline   time.Time
	// requireMounted is reserved for explicit GoToMounted journeys. Ordinary
	// travel may fall back to running when the server does not acknowledge riding.
	requireMounted bool
	//	mountAttempts int
	// mountAttempts đếm số lần đã xin lên ngựa cho CHUYẾN ĐI hiện tại. Reset ở
	// mỗi hành trình mới và mỗi lần server xác nhận đã cưỡi. Xem
	// moverRequiredMountAttemptCap.
	mountAttempts int
	// [FIX_MOUNT_RETRY_CAP 2026-09-04] Chốt khoá cú lên ngựa TÙY CHỌN theo
	// thời gian, XUYÊN HÀNH TRÌNH — beginJourney xoá mountAttempts ở mỗi chuyến
	// nên không giữ được "đã hụt 3 lần". Gỡ khi server xác nhận đã cưỡi hoặc
	// khi Reset (đổi map).
	optionalMountBlockedUntil time.Time
	// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Cửa sổ trượt đếm lệnh lên ngựa. Sống
	// XUYÊN CHUYẾN (beginJourney không đụng tới) và áp cho cả hai nhánh.
	mountWindowCount int
	mountWindowStart time.Time
	// shortJourney ghi rằng chuyến hiện tại ngắn hơn moverMountDistanceFloor,
	// nên nó đi bộ và KHÔNG nhả ý định đứng dưới đất. Xem goTo.
	shortJourney bool
	// dismountRequestedAt chống gửi lặp lệnh xuống ngựa mỗi nhịp follower trong
	// lúc server chưa kịp phản hồi.
	dismountRequestedAt time.Time
	dismountDeadline    time.Time
	// [FIX_COMBAT_MOUNT_HOLD 2026-09-04] Mốc LẦN CUỐI xuống ngựa vì ĐÁNH
	// (DismountOwnerCombat). Client gốc: người chơi vừa xuống ngựa để giao tranh
	// thì không lên lại ngay khi chân rảnh — ENSURE_MOUNTED (prepare_follow) phải
	// im lặng một quãng ngắn, nếu không mỗi khe giữa hai chặng follow lại sinh
	// một cặp xuống->lên ngựa. Đo trên log 03/09/2026: CôngTônChỉ
	// (d89fc8383840) COMBAT_DISMOUNT_FOR_CAST xen MOUNT_REQUEST/ENSURE_MOUNTED
	// liên tục 20:34→20:49, kèm MOUNT_UNAVAILABLE no_confirm_from_server
	// (kplayer.cpp:3001-3003: GetRideHorse()==bRide thì server IM LẶNG — bot
	// tưởng chưa cưỡi trong khi server thấy đang cưỡi, và không gói nào quay về).
	lastCombatDismountAt time.Time
	// dismountHolds ghi những controller ĐANG CHỦ Ý cho bot đứng dưới đất
	// (bám sát đội trưởng, đứng trước NPC tạp hoá, đang ra đòn...). Không có nó
	// thì ENSURE_MOUNTED nhìn thấy "chưa cưỡi + có ngựa" là lên lại ngay, còn
	// controller kia nhịp sau lại cho xuống — bot lên xuống ngựa liên tục.
	//
	// Phải là TẬP HỢP THEO CHỦ SỞ HỮU chứ không phải một cờ chung. Bản cũ dùng
	// một cờ bool: bên nào gọi ReleaseDismountHold cũng gỡ được chốt của bên
	// kia. Vòng lặp đo được trên log 30/08/2026 (12:46:44 → 12:47:36, nhân vật
	// DươngKhang) là:
	//
	//	FUTURE_COMBAT_CAST  MOUNT_HOLD reason=combat_cast_mounted -> xuống ngựa
	//	FOLLOW_LEADER       MOUNT_HOLD_RELEASED reason=leader_far  (gỡ chốt của
	//	                    chiến đấu, dù nó chẳng liên quan gì tới đội hình)
	//	ENSURE_MOUNTED      MOUNT_REQUEST ride=true reason=prepare_follow
	//	FUTURE_COMBAT_CAST  lại thấy đang cưỡi -> lại cho xuống
	//
	// Chu kỳ 1,1–2,7 giây, chạy suốt phiên: 286 lệnh ngựa của DươngKhang và 392
	// của CôngTônChỉ trong 35 phút, đối lại 1–23 lệnh của bốn người còn lại
	// trong cùng tổ đội. Đó đúng là "lên xuống ngựa liên tục" ở mục 2 và mục 5.
	//
	// Với tập hợp theo chủ sở hữu, mỗi bên chỉ gỡ được chốt CỦA MÌNH; chốt chỉ
	// hết khi mọi lý do đều hết. Lối thoát vẫn còn nguyên: một hành trình DÀI
	// (goTo) và cú đổi map (Reset) gỡ TẤT CẢ.
	dismountHolds map[DismountOwner]string

	// regionWindow đếm số region MỚI đã bước vào trong cửa sổ một phút. Đây là
	// đại lượng đắt nhất với GameServer nên phải khống chế trực tiếp.
	regionWindowStart time.Time
	regionsThisWindow int
	visitedRegions    map[mapdata.RegionIndex]bool

	// Bộ đếm để in ra định kỳ, phục vụ đo tải thật thay vì đoán.
	legsSent      int
	stuckCount    int
	// stuckAt / stuckStrikes đếm số lần kẹt LIÊN TIẾP tại cùng một toạ độ. Xem
	// noteStuckAt.
	stuckAt       mapdata.Point
	stuckStrikes  int
	strandedKnown bool
	strandedAt    time.Time
	pathsFound    int
	pathsFail     int
	directRuns    int
	lastSendError error

	// Một ô riêng cho hành vi đi lang thang/đỗ quanh NPC dịch vụ.
	ambientToken       uint64
	ambientReservation craftStationCellKey
	ambientReserved    bool
	ambientTemplateID  uint16
	ambientNPCPoint    mapdata.Point
	ambientStandPoint  mapdata.Point
}

// NewMover tạo bộ thực thi di chuyển.
func NewMover(config Config, log *botlog.Logger, send Sender, world *gsworld.World, router Router, random *rand.Rand) *Mover {
	return &Mover{
		config:         config,
		log:            log,
		send:           send,
		world:          world,
		router:         router,
		random:         random,
		visitedRegions: make(map[mapdata.RegionIndex]bool),
		ambientToken:   nextCraftStationOwner(),
	}
}

// Handle xử lý các gói liên quan tới cưỡi ngựa.
func (m *Mover) Handle(protocol uint8, payload []byte) bool {
	if protocol != gsmove.ProtocolRideSync {
		return false
	}
	mounted, ok := gsmove.ParseRideSync(payload)
	if !ok {
		return true
	}
	wasWaitingMount := m.waitingMountAck
	wasWaitingDismount := !m.dismountRequestedAt.IsZero()
	if mounted != m.mounted {
		m.log.Event("MOUNT_STATE", "mounted", mounted)
	}
	m.mounted = mounted
	m.mountedKnown = true
	m.mountSnapshotUnknownSince = time.Time{}
	if mounted {
		// Server đã xác nhận nên lần lỗi trước không còn ý nghĩa. Nếu ACK tới muộn
		// trong lúc đang chờ retry thì Tick kế tiếp vẫn xuất phát ngay.
		m.mountAttempts = 0
		// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Cưỡi được rồi thì cửa sổ trượt hết
		// ý nghĩa: nó đo "nhân vật này có ngựa không", và câu trả lời vừa là có.
		m.clearMountWindow()
		m.mountRetryAt = time.Time{}
		m.dismountRequestedAt = time.Time{}
		m.mountDeadline = time.Time{}
		m.dismountDeadline = time.Time{}
	} else {
		m.dismountRequestedAt = time.Time{}
		m.dismountDeadline = time.Time{}
		if wasWaitingMount {
			m.mountRetryAt = m.mountRequestedAt.Add(m.mountRetryDelay())
			if m.state == stateMounting {
				m.nextAction = m.mountRetryAt
			}
		} else if wasWaitingDismount && m.state == stateMounting {
			// Một hành trình bắt buộc đang chờ lệnh xuống ngựa cũ hoàn tất. Tick
			// kế tiếp có thể gửi lệnh lên lại ngay.
			m.nextAction = time.Time{}
		}
	}
	m.waitingMountAck = false
	// A negative state sync cannot acknowledge a ride packet that never left the
	// process. Keep a throttled request pending unless authoritative state says
	// the bot is mounted.
	if mounted || wasWaitingMount {
		m.mountSendPending = false
	}
	return true
}

// ObservePlayerMountSync reads the ride bit carried by the normal player
// snapshots. Unlike s2c_itemride, the server sends these snapshots even when
// the loaded state is unmounted, making them the preferred initial source.
func (m *Mover) ObservePlayerMountSync(protocol uint8, payload []byte, selfNPCID uint32) bool {
	id, mounted, ok := parsePlayerMountSync(protocol, payload)
	if !ok || selfNPCID == 0 || id != selfNPCID {
		return false
	}
	if mounted != m.mounted {
		m.log.Event("MOUNT_STATE", "mounted", mounted, "source", "player_sync")
	}
	m.mounted = mounted
	m.mountedKnown = true
	m.mountSnapshotUnknownSince = time.Time{}
	if mounted {
		m.mountAttempts = 0
		m.mountRetryAt = time.Time{}
		m.waitingMountAck = false
		m.mountSendPending = false
		m.mountDeadline = time.Time{}
		m.optionalMountBlockedUntil = time.Time{}
		// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Xem ghi chú ở ObserveMountAck.
		m.clearMountWindow()
		return true
	}
	if !m.dismountRequestedAt.IsZero() {
		m.dismountRequestedAt = time.Time{}
		m.dismountDeadline = time.Time{}
		if m.state == stateMounting {
			m.nextAction = time.Time{}
		}
	}
	return true
}

// ObserveMoveSync records the immediate server acknowledgement for the current
// leg. Its coordinates are the accepted destination, not the current position.
func (m *Mover) ObserveMoveSync(protocol uint8, payload []byte, selfNPCID uint32, now time.Time) bool {
	var move gsmove.MoveSync
	var ok bool
	switch protocol {
	case gsmove.ProtocolWalkSync:
		move, ok = gsmove.ParseWalkSync(payload)
	case gsmove.ProtocolRunSync:
		move, ok = gsmove.ParseRunSync(payload)
	default:
		return false
	}
	if !ok || selfNPCID == 0 || move.NpcID != selfNPCID {
		return false
	}
	if m.state != stateMoving || !m.legTargetKnown {
		return true
	}
	target := m.legTarget
	if move.MpsX != target.X || move.MpsY != target.Y {
		m.log.Debug("MOVE_ACK_OTHER_TARGET",
			"protocol", protocol,
			"x", move.MpsX, "y", move.MpsY,
			"expected_x", target.X, "expected_y", target.Y)
		return true
	}
	if !m.legAcked {
		m.log.Debug("MOVE_LEG_ACK",
			"leg", m.legIndex, "of", len(m.path),
			"protocol", protocol,
			"ack_ms", now.Sub(m.legSentAt).Milliseconds())
	}
	m.legAcked = true
	m.legAckedAt = now
	return true
}

func parsePlayerMountSync(protocol uint8, payload []byte) (uint32, bool, bool) {
	var id uint32
	var flags byte
	switch protocol {
	case protocolSyncPlayer:
		if len(payload) < playerSyncFixedSize || 1+int(gsprotocol.U16(payload, 1)) != len(payload) {
			return 0, false, false
		}
		id = gsprotocol.U32(payload, 3)
		flags = payload[14]
	case protocolSyncPlayerMin:
		if len(payload) != playerSyncMinSize {
			return 0, false, false
		}
		id = gsprotocol.U32(payload, 1)
		flags = payload[6]
	case protocolSyncPlayerMin2:
		if len(payload) != playerSyncFightSize {
			return 0, false, false
		}
		id = gsprotocol.U32(payload, 1)
		flags = payload[6]
	case protocolSyncPlayerMin3:
		if len(payload) != playerSyncFullSize {
			return 0, false, false
		}
		id = gsprotocol.U32(payload, 1)
		flags = payload[6]
	default:
		return 0, false, false
	}
	if id == 0 {
		return 0, false, false
	}
	return id, flags&mountedPlayerFlag != 0, true
}

// Tick chạy một bước của máy trạng thái. Gọi định kỳ từ vòng lặp chính.
func (m *Mover) Tick(now time.Time) {
	m.renewAmbientReservation(now)
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return
	}
	// Hạn chờ này chỉ áp cho chặng ĐẦU TIÊN của hành trình.
	//
	// Chặng đầu bị trần gói chặn nghĩa là nhân vật vẫn đứng nguyên chỗ cũ —
	// không có gì đang chạy, và huỷ hành trình để tính lại là đúng. Nhưng từ
	// chặng thứ hai trở đi thì các chặng trước ĐÃ nằm trong hàng đợi của server
	// và nhân vật đang chạy thật; huỷ ở đó là cắt ngang một chuyến đang đi, rồi
	// nhịp sau lại lập đường mới và gửi lại từ đầu — tức là bị chặn vì hết ngân
	// sách gói thì phản ứng bằng cách TIÊU THÊM gói. Đó là một vòng phản hồi
	// dương, và nó chỉ lộ ra khi làn di chuyển thật sự chật, tức ở quy mô vài
	// trăm nhân vật chứ không phải ba mươi sáu.
	//
	// Chặng sau bị hoãn thì cứ chờ: hàng đợi của server vẫn còn việc để làm, và
	// journeyDeadline vẫn là cái đáy cuối cùng nếu nhân vật thật sự kẹt.
	if m.deferredLeg && m.legIndex == 0 && !m.deferredLegSince.IsZero() &&
		now.Sub(m.deferredLegSince) >= deferredLegHardTimeout {
		m.logHardDeadline("movement_leg_throttled", deferredLegHardTimeout)
		m.rest(now, "movement_leg_throttle_deadline")
		return
	}
	self, ok := m.world.Self()
	if !ok && m.state != stateIdle {
		if m.selfMissingSince.IsZero() {
			m.selfMissingSince = now
		} else if now.Sub(m.selfMissingSince) >= selfSnapshotHardTimeout {
			m.logHardDeadline("world_self_missing", selfSnapshotHardTimeout)
			m.Reset(now, "world_self_missing_deadline")
		}
	} else if !ok {
		m.selfMissingSince = time.Time{}
	}
	if !ok {
		return // chưa biết mình đứng đâu thì chưa đi được
	}
	m.selfMissingSince = time.Time{}
	if m.deferredLeg {
		m.deferredLeg = false
		m.sendLeg(now)
		return
	}
	// [FIX_MOUNT_STALL_DEADLINE 2026-09-03] HẠN LÊN/XUỐNG NGỰA PHẢI ĐƯỢC THI
	// HÀNH Ở ĐÂY, TRONG NHỊP CỦA MOVER.
	//
	// Cả hai hạn đã tồn tại từ trước nhưng chỉ được ĐỌC bên trong Dismount() và
	// Wander(). Khi mover đã rơi vào nhánh "wait_dismount_ack" của
	// continueAfterMount thì không ai gọi lại hai hàm đó nữa: đường gọi
	// Dismount() duy nhất là nhánh chiến đấu, mà nhánh đó chỉ mở khi cổng ra
	// đòn trả đúng "combat_mounted" — trong khi chính cú kẹt này làm nó trả
	// "movement_transaction:<task>:<op>". Hạn 15 giây vì thế không bao giờ được
	// đánh giá, và mover nằm ở stateMounting cho tới khi watchdog task 240 giây
	// dọn hộ.
	//
	// Đo trên log 03/09/2026, đội TâyĐộc: MOVE_LEASE_STALLED lúc 20:24:24 báo
	// stall 30 giây với mover_state=mounting và leg_acked=false, tới 20:29:04
	// vẫn cùng nhân vật đó với stall 210 giây; chỉ TRAINING_WATCHDOG_TIMEOUT
	// lúc 20:29:33 mới gỡ được, và COMBAT_DISMOUNT_FOR_CAST đầu tiên tới
	// 20:29:45 — nhân vật đứng trên ngựa giữa bãi quái 5 phút 21 giây không ra
	// một đòn. Cùng con số 210 giây đã ghi trong chú thích
	// moverRequiredMountAttemptCap từ lượt 02/09: chốt 3 lần ở đó không chạm
	// tới nhánh này vì nhánh này không đếm lần nào cả.
	//
	// Đặt TRƯỚC switch chứ không trong case stateMounting: một hạn đã tới thì
	// phải cắt ngay, không phụ thuộc lúc đó mover đang ở trạng thái nào.
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return
	}
	switch m.state {
	case stateMounting:
		m.continueAfterMount(now)
	case stateMoving:
		m.advance(now, self)
	}
}

// Wander chọn một đích ngẫu nhiên và đi tới đó. Dùng khi bot không bám theo ai.
func (m *Mover) Wander(now time.Time) {
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return
	}
	if m.state != stateIdle || now.Before(m.nextAction) || now.Before(m.idleUntil) {
		return
	}
	self, ok := m.world.Self()
	if !ok {
		return
	}
	if !m.regionBudgetAvailable(now) {
		m.rest(now, "region_budget")
		return
	}
	mapID := m.world.MapTemplateID()
	if m.router == nil || !m.router.Known(mapID) {
		m.log.Debug("MOVE_NO_TERRAIN", "map_id", mapID, "map", m.world.MapName())
		m.rest(now, "no_terrain")
		return
	}
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	if target, ok := m.hangoutTarget(now, mapID); ok {
		if !m.goToReservedAmbientCell(now, target, true) {
			m.releaseAmbientReservation()
			m.rest(now, "no_path")
		}
		return
	}
	target, ok := m.router.RandomWalkable(mapID, current, m.config.WanderRadius, m.random)
	if !ok {
		m.rest(now, "no_target")
		return
	}
	if !m.GoTo(now, target, false) {
		m.rest(now, "no_path")
	}
}

// hangoutTarget chọn một chỗ đứng quanh NPC tiệm/dịch vụ khi map hiện tại là
// một trong bảy map "city" (xem hangout.go). Map khác không có trong bảng đó
// thì trả về false, và Wander lùi về RandomWalkable như cũ.
//
// Mỗi lần gọi chọn LẠI một điểm tụ tập ngẫu nhiên trong danh sách — đây chính
// là phần "thỉnh thoảng tự di chuyển" giữa các tiệm, tần suất vẫn theo đúng
// nhịp IdleMin/IdleMax như Wander thường. Mỗi bot phải giữ một ô đi được riêng;
// chỉ nắn nhiều offset qua NearestWalkable có thể làm chúng co về cùng một ô.
func (m *Mover) hangoutTarget(now time.Time, mapID int32) (mapdata.Point, bool) {
	spots := hangoutSpotsFor(mapID)
	if len(spots) == 0 {
		return mapdata.Point{}, false
	}
	m.releaseAmbientReservation()
	start := m.random.Intn(len(spots))
	for offset := range spots {
		spot := spots[(start+offset)%len(spots)]
		center := mapdata.Point{X: spot.X, Y: spot.Y}
		target, reserved := m.reserveAmbientServicePoint(now, center,
			hangoutSpotTemplateID(spot.Name))
		if !reserved {
			continue
		}
		m.log.Debug("WANDER_HANGOUT", "spot", spot.Name, "spot_x", center.X, "spot_y", center.Y,
			"target_x", target.X, "target_y", target.Y)
		return target, true
	}
	return mapdata.Point{}, false
}

func hangoutSpotTemplateID(name string) uint16 {
	switch name {
	case "Thủ Khố":
		return storageKeeperTemplateID
	case "Binh Khí":
		return weaponVendorTemplateID
	case "Phòng Cụ":
		return armorVendorTemplateID
	case "Trang Sức":
		return jewelryVendorTemplateID
	case "Tạp Hóa":
		return materialVendorTemplateID
	case "Dã Luyện Đại Sư":
		return forgeMasterTemplateID
	case "Tiền Trang":
		return moneyBankTemplateID
	default:
		return 0
	}
}

func (m *Mover) reserveAmbientServicePoint(now time.Time, npcPoint mapdata.Point,
	templateID uint16) (mapdata.Point, bool) {
	if m == nil || m.world == nil || m.ambientToken == 0 {
		return mapdata.Point{}, false
	}
	mapID, mapIndex := m.world.MapTemplateID(), m.world.MapIndex()
	selectionMatches := m.ambientReserved &&
		m.ambientReservation.mapID == mapID && m.ambientReservation.mapIndex == mapIndex &&
		m.ambientTemplateID == templateID &&
		mapdata.PointToCell(m.ambientNPCPoint) == mapdata.PointToCell(npcPoint) &&
		!stationCellOccupied(mapdata.Cell{X: m.ambientReservation.cellX,
			Y: m.ambientReservation.cellY}, m.world.Entities(), m.world.SelfID())
	if selectionMatches && reserveCraftStationCell(m.ambientReservation, m.ambientToken, now) {
		return m.ambientStandPoint, true
	}
	m.releaseAmbientReservation()
	standPoint, key, reserved := reserveServiceStandPoint(m.world, m, m.ambientToken,
		npcPoint, templateID, m.world.Entities(), m.ambientToken, now)
	if !reserved {
		return mapdata.Point{}, false
	}
	m.ambientReservation = key
	m.ambientReserved = true
	m.ambientTemplateID = templateID
	m.ambientNPCPoint = npcPoint
	m.ambientStandPoint = standPoint
	return standPoint, true
}

func (m *Mover) renewAmbientReservation(now time.Time) {
	if m == nil || !m.ambientReserved || m.world == nil {
		return
	}
	if m.ambientReservation.mapID != m.world.MapTemplateID() ||
		m.ambientReservation.mapIndex != m.world.MapIndex() ||
		!reserveCraftStationCell(m.ambientReservation, m.ambientToken, now) {
		m.releaseAmbientReservation()
	}
}

func (m *Mover) releaseAmbientReservation() {
	if m == nil {
		return
	}
	if m.ambientReserved {
		releaseCraftStationCell(m.ambientReservation, m.ambientToken)
	}
	m.ambientReservation = craftStationCellKey{}
	m.ambientReserved = false
	m.ambientTemplateID = 0
	m.ambientNPCPoint = mapdata.Point{}
	m.ambientStandPoint = mapdata.Point{}
}

// GoTo huỷ hành trình hiện tại và đi tới một điểm cụ thể.
//
// keepMounted = true nghĩa là không xuống ngựa khi tới nơi, dùng cho chế độ bám
// đội trưởng vì gần như chắc chắn vài giây nữa lại phải đi tiếp.
func (m *Mover) GoTo(now time.Time, destination mapdata.Point, keepMounted bool) bool {
	m.releaseAmbientReservation()
	return m.goTo(now, destination, keepMounted, false, false, 0)
}

// GoToWithin keeps the broad arrival radius for intermediate path legs but
// requires the final position to be within finalRadius of the requested goal.
// Combat approach uses this to prove that a run actually entered skill range.
func (m *Mover) GoToWithin(now time.Time, destination mapdata.Point, keepMounted bool,
	finalRadius float64) bool {

	m.releaseAmbientReservation()
	if finalRadius < 0 {
		finalRadius = 0
	}
	return m.goTo(now, destination, keepMounted, false, false, finalRadius)
}

// GoToExactCell is for service stations whose server-side proof requires the
// character to occupy one specific map cell.
func (m *Mover) GoToExactCell(now time.Time, destination mapdata.Point, keepMounted bool) bool {
	m.releaseAmbientReservation()
	return m.goTo(now, destination, keepMounted, false, true, 0)
}

// GoToMounted giống GoTo nhưng không cho phép xuất phát trước khi server xác
// nhận đã lên ngựa. Follower dùng đường này: ở xa đội trưởng thì hoặc cưỡi ngựa,
// hoặc tiếp tục chờ và thử lại; không có trạng thái chạy bộ đuổi theo.
func (m *Mover) GoToMounted(now time.Time, destination mapdata.Point, keepMounted bool) bool {
	m.releaseAmbientReservation()
	return m.goTo(now, destination, keepMounted, true, false, 0)
}

// normalizedDestination returns the same terrain-safe point that goTo will
// actually route toward. Decision makers use it when arrival must be measured
// against the reachable goal rather than an obstructed requested coordinate.
func (m *Mover) normalizedDestination(mapID int32, destination mapdata.Point) mapdata.Point {
	if m == nil || m.router == nil || !m.router.Known(mapID) {
		return destination
	}
	if fixed, ok := m.router.NearestWalkable(mapID, destination); ok {
		return fixed
	}
	return destination
}

// normalizedNearbyDestination nắn một điểm nhưng chỉ chấp nhận kết quả nằm
// trong bán kính radiusMPS quanh điểm gốc. Dùng khi điểm cần nắn có ý nghĩa
// hình học chặt — chỗ đứng trong đội hình — nên một điểm nắn cách đó vài trăm
// MPS không còn là "chỗ đứng đó" nữa mà là một chỗ khác hẳn.
func (m *Mover) normalizedNearbyDestination(mapID int32, destination mapdata.Point,
	radiusMPS float64) (mapdata.Point, bool) {

	if m == nil || m.router == nil || !m.router.Known(mapID) {
		return destination, true
	}
	radiusCells := max(int(math.Ceil(radiusMPS/float64(mapdata.CellSize))), 1)
	fixed, ok := m.router.NearestWalkableWithin(mapID, destination, radiusCells)
	if !ok {
		return destination, false
	}
	if mapdata.Distance(destination, fixed) > radiusMPS {
		return destination, false
	}
	return fixed, true
}

func (m *Mover) goToReservedAmbientCell(now time.Time, destination mapdata.Point,
	keepMounted bool) bool {
	if m == nil || !m.ambientReserved ||
		mapdata.PointToCell(destination) != mapdata.PointToCell(m.ambientStandPoint) {
		return false
	}
	if self, known := m.world.Self(); known &&
		mapdata.PointToCell(mapdata.Point{X: self.Position.X, Y: self.Position.Y}) ==
			mapdata.PointToCell(destination) {
		m.rest(now, "arrived")
		return true
	}
	return m.goTo(now, destination, keepMounted, false, true, 0)
}

func (m *Mover) goTo(now time.Time, destination mapdata.Point, keepMounted, requireMounted,
	exactCell bool, finalRadius float64) bool {
	if m == nil || now.Before(m.nextAction) {
		return false
	}
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return false
	}
	self, ok := m.world.Self()
	if !ok {
		return false
	}
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	mapID := m.world.MapTemplateID()
	// Chuyến NGẮN thì đi bộ, và giữ nguyên ý định đứng dưới đất.
	//
	// Vì sao: lên ngựa là hai gói và một vòng chờ ACK (đo được 200-240 ms trên
	// log 26/08/2026), rồi tới nơi lại phải xuống. Với một cú tiến vào tầm chiêu
	// — dài nhiều nhất bằng SafeCastMax + ApproachBudget, tức khoảng 1.500 MPS —
	// cái giá đó lớn hơn toàn bộ quãng đường tiết kiệm được.
	//
	// Bản cũ nhả chốt đứng-dưới-đất cho MỌI hành trình, nên vòng lặp là:
	// FUTURE_COMBAT_CAST cho xuống ngựa (combat_cast_mounted) -> 200 ms sau
	// FUTURE_COMBAT_APPROACH mở một chuyến tiến vào -> goTo nhả chốt và lên ngựa
	// lại (journey) -> tới tầm chiêu thì lại xuống (combat_cast_range). Đo trên
	// log 26/08/2026: 204 lần MOUNT_REQUEST ride=true reason=journey, 127 lần
	// ride=false reason=combat_cast_mounted, 62 lần combat_cast_range; nhân vật
	// nặng nhất (ShangTsung) 123 lệnh ngựa trong 23 phút, và 20 cặp
	// xuống->lên ngắn nhất đều nằm trong 203-241 ms. Đó đúng là "nhân vật lên
	// xuống ngựa liên tục" ở mục 3.
	//
	// Chốt này KHÔNG khoá được nhân vật dưới đất: chuyến dài hơn ngưỡng vẫn nhả
	// chốt và lên ngựa như cũ, và Reset khi đổi map vẫn nhả.
	if mapdata.Distance(current, destination) >= moverMountDistanceFloor {
		// Một hành trình DÀI luôn thắng ý định ĐỨNG YÊN trước đó: lý do giữ bot
		// dưới đất (đội trưởng ở gần, đang đỗ trước NPC, vừa tới đích cũ) không
		// còn đúng khi đã có đích mới.
		//
		// [FIX_COMBAT_MOUNT_TUG 2026-09-07] NHƯNG CHỐT CỦA CHIẾN ĐẤU THÌ KHÁC
		// HẲN, và gộp nó vào đây là nguồn của vòng lên/xuống ngựa.
		//
		// Ba chốt kia nói "tôi CHỌN đứng ở đây" — một đích mới bác bỏ được lựa
		// chọn đó. Chốt chiến đấu nói "route của tôi KHÔNG THI TRIỂN ĐƯỢC trên
		// lưng ngựa và tôi đang có mục tiêu sống" (HorseLimit=1, xem
		// phase6CanFightMounted). Đó là một sự thật vật lý của bảng kỹ năng, và
		// một cái đích mới không làm nó sai đi.
		//
		// Gộp chung thì hai bên thay nhau huỷ việc của nhau, mỗi bên poll ở
		// taskPollInterval nên chu kỳ đúng 0,66 giây:
		//
		//	goTo               -> ReleaseAllDismountHolds + xin lên ngựa
		//	FUTURE_COMBAT_CAST -> thấy đang cưỡi -> COMBAT_DISMOUNT_FOR_CAST
		//	goTo (nhịp sau)    -> lại nhả chốt, lại lên ngựa
		//
		// Đo trên log 07/09/2026, đội trưởng DươngQuá (666a33e1d3fa) map 112:
		// 21 dòng COMBAT_DISMOUNT_FOR_CAST liên tiếp 15:20:08,812 → 15:20:44,601
		// (trung bình 1,7 s/dòng, cặp ngắn nhất 0,66 s) và KHÔNG một dòng
		// COMBAT_CAST_SENT nào trong 12 giây giữa đoạn đó. Cùng phiên: 65 lệnh
		// ngựa của riêng nó trong cửa sổ 15:18–15:23.
		//
		// Luật đúng: đi bộ. Chốt chiến đấu chỉ được nhả khi nó đã NGUỘI — tức
		// một quãng moverCombatHoldGrace trôi qua mà làn đánh không đòi xuống
		// ngựa thêm lần nào. Nguội thì đó là chốt sót lại của trận trước, nhả
		// vô hại; còn nóng thì bot đang thật sự đánh, và một chuyến đi bộ chậm
		// hơn vài giây vẫn hơn hẳn mười hai giây không ra đòn nào.
		//
		// Đáy chống kẹt vẫn nguyên: Reset (đổi map) nhả TẤT CẢ, và Bot.Tick nhả
		// chốt chiến đấu ngay khi không còn mục tiêu sống — xem
		// [FIX_COMBAT_MOUNT_HOLD_RELEASE 2026-09-07] trong bot.go. Nên không có
		// đường nào để chốt này sống lâu hơn trận đánh sinh ra nó.
		m.releaseJourneyDismountHolds(now, "journey_started")
		m.shortJourney = false
	} else {
		m.shortJourney = true
	}
	m.lastArrivalKnown = false
	m.keepMounted = keepMounted
	m.exactGoal = exactCell
	m.goalArriveRadius = finalRadius
	// Only callers that explicitly need mounted travel may block on the ride ACK.
	// Ordinary city movement still tries to mount, then falls back to running so
	// a character without an equipped horse cannot hold the movement lease forever.
	m.requireMounted = requireMounted

	if m.router == nil || !m.router.Known(mapID) {
		return m.goDirect(now, current, destination, "no_terrain")
	}
	// Nắn đích về ô đi được trước: toạ độ đội trưởng do server báo có thể rơi
	// đúng vào ô mà lưới địa hình coi là vật cản, và gửi lệnh đi vào tường thì
	// server chỉ cho nhân vật đứng chết tại chỗ.
	target := m.normalizedDestination(mapID, destination)

	route, err := m.router.Route(mapID, current, target)
	if err != nil {
		m.pathsFail++
		return m.goDirect(now, current, target, err.Error())
	}
	if len(route.Legs) == 0 {
		// Đích rơi đúng ô bot đang đứng: đã tới nơi, không có gì để gửi.
		return false
	}

	m.pathsFound++
	m.clearJourneyLegs()
	m.path = route.Legs
	m.goal = route.Legs[len(route.Legs)-1]
	m.hasGoal = true
	m.log.Event("MOVE_PLAN",
		"map_id", mapID,
		"from_x", current.X, "from_y", current.Y,
		"to_x", m.goal.X, "to_y", m.goal.Y,
		"legs", len(route.Legs),
		"bus_hops", route.BusHops,
		"cells", route.GridCells,
		"expanded", route.Expanded,
		"repaired_goal", route.RepairedGoal)
	m.beginJourney(now)
	return true
}

// goDirect là đường lui khi không có dữ liệu địa hình: bắn thẳng tới đích, cắt
// thành nhiều chặng ngắn hơn ngưỡng server chấp nhận.
//
// Không né được vật cản, nên chỉ dùng khi đã hết cách. Log ghi rõ lý do để lúc
// chạy thật nhìn log là biết ngay map nào đang thiếu dữ liệu.
func (m *Mover) goDirect(now time.Time, from, destination mapdata.Point, reason string) bool {
	const directLegLimit = float64(gsmove.MaxMoveDistance - 1000)
	distance := mapdata.Distance(from, destination)
	if distance < 1 {
		return false
	}
	legCount := int(math.Ceil(distance / directLegLimit))
	path := make([]mapdata.Point, 0, legCount)
	for leg := 1; leg <= legCount; leg++ {
		ratio := float64(leg) / float64(legCount)
		path = append(path, mapdata.Point{
			X: from.X + int32(float64(destination.X-from.X)*ratio),
			Y: from.Y + int32(float64(destination.Y-from.Y)*ratio),
		})
	}
	m.directRuns++
	m.clearJourneyLegs()
	m.path = path
	m.goal = destination
	m.hasGoal = true
	m.log.Event("MOVE_DIRECT",
		"reason", reason,
		"map_id", m.world.MapTemplateID(),
		"to_x", destination.X, "to_y", destination.Y,
		"legs", len(path))
	m.beginJourney(now)
	return true
}

// mountStillRequired cho biết chuyến đi này CÒN được phép đứng chờ ngựa không.
//
// Tách khỏi requireMounted vì hai câu hỏi khác nhau: requireMounted nói "chuyến
// này muốn cưỡi", còn hàm này nói "đã thử đủ chưa". Hết ngân sách thì đi bộ —
// xem moverRequiredMountAttemptCap để biết vì sao chờ vô hạn lại chặn cả việc
// đánh.
func (m *Mover) mountStillRequired(now time.Time) bool {
	return m != nil && m.requireMounted &&
		m.mountAttempts < moverRequiredMountAttemptCap &&
		!m.mountWindowExhausted(now)
}

// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] mountWindowExhausted cho biết nhân vật đã
// xin lên ngựa đủ moverMountWindowCap lần trong moverMountWindow vừa qua chưa.
//
// Cửa sổ chỉ cuộn khi nó ĐÃ HẾT HẠN, nên hai lệnh cách nhau 59 giây vẫn nằm
// chung một cửa sổ — đúng ý "đếm việc trong một quãng", không phải "đếm từ lần
// gần nhất".
func (m *Mover) mountWindowExhausted(now time.Time) bool {
	if m == nil {
		return false
	}
	if m.mountWindowStart.IsZero() || now.Sub(m.mountWindowStart) >= moverMountWindow {
		return false
	}
	return m.mountWindowCount >= moverMountWindowCap
}

// noteMountWindowAttempt ghi một lệnh lên ngựa vừa được gửi đi.
func (m *Mover) noteMountWindowAttempt(now time.Time) {
	if m == nil {
		return
	}
	if m.mountWindowStart.IsZero() || now.Sub(m.mountWindowStart) >= moverMountWindow {
		m.mountWindowStart = now
		m.mountWindowCount = 0
	}
	m.mountWindowCount++
}

// clearMountWindow xoá cửa sổ. Chỉ gọi khi có BẰNG CHỨNG nhân vật cưỡi được
// (server xác nhận đã lên ngựa) hoặc khi ngữ cảnh đổi hẳn (Reset/đổi map).
func (m *Mover) clearMountWindow() {
	if m == nil {
		return
	}
	m.mountWindowCount = 0
	m.mountWindowStart = time.Time{}
}

// beginJourney lên ngựa trước khi xuất phát.
func (m *Mover) beginJourney(now time.Time) {
	// Ngân sách xin ngựa thuộc về CHUYẾN ĐI, không thuộc về phiên: mỗi hành
	// trình mới lại được ba lần thử.
	m.mountAttempts = 0
	// Chuyến ngắn mà đang đứng dưới đất thì chạy thẳng, không gửi lệnh ngựa.
	// Xem moverMountDistanceFloor. GoToMounted (requireMounted) vẫn được cưỡi:
	// cú lui khi sắp chết cần tốc độ chứ không cần tiết kiệm gói.
	if m.shortJourney && !m.requireMounted && !m.mounted {
		m.mountDeadline = time.Time{}
		m.setState(now, stateMoving, "short_journey_on_foot")
		m.sendLeg(now)
		return
	}
	if m.mounted && m.dismountRequestedAt.IsZero() {
		m.mountDeadline = time.Time{}
		m.setState(now, stateMoving, "already_mounted")
		m.sendLeg(now)
		return
	}
	// Nếu vừa yêu cầu xuống ngựa mà đội trưởng lại đi xa, không được tin cờ
	// mounted cũ và chạy luôn. Chờ ACK xuống, rồi stateMounting sẽ lên lại.
	if m.mounted && !m.dismountRequestedAt.IsZero() && m.requireMounted && !m.waitingMountAck {
		m.setState(now, stateMounting, "wait_dismount_ack")
		m.nextAction = m.dismountRequestedAt.Add(m.mountRetryDelay())
		return
	}
	if m.mounted && !m.dismountRequestedAt.IsZero() && !m.requireMounted {
		m.setState(now, stateMoving, "dismount_not_required")
		m.sendLeg(now)
		return
	}
	// EnsureMounted có thể đã gửi trước khi có đích. Nối hành trình vào đúng lần
	// chờ ACK đó thay vì phát thêm một lệnh ride.
	if m.waitingMountAck {
		m.startMountDeadline(m.mountRequestedAt, now)
		m.setState(now, stateMounting, "mount_receipt_pending")
		m.nextAction = m.mountRequestedAt.Add(m.config.MountWait)
		return
	}
	if now.Before(m.mountRetryAt) {
		if m.mountSendPending {
			m.setState(now, stateMounting, "mount_send_throttled")
			m.nextAction = m.mountRetryAt
			return
		}
		if m.mountStillRequired(now) {
			m.startMountDeadline(now, now)
			m.setState(now, stateMounting, "mount_retry_backoff")
			m.nextAction = m.mountRetryAt
			return
		}
		m.setState(now, stateMoving, "mount_optional_backoff")
		m.sendLeg(now)
		return
	}
	m.setState(now, stateMounting, "journey_mount_requested")
	if !m.requestMount(now, "journey") {
		if m.mountSendPending {
			return
		}
		if m.mountStillRequired(now) {
			m.nextAction = now.Add(m.mountRetryDelay())
			m.mountRetryAt = m.nextAction
			return
		}
		m.setState(now, stateMoving, "mount_optional_failed")
		m.deferredLeg = true
	}
}

// continueAfterMount xuất phát sau khi đã chờ xác nhận lên ngựa.
//
// A silent server usually means no horse is equipped: KPlayer::DoRideHorse
// returns without a receipt. Normal travel falls back to running; only an
// explicit GoToMounted journey keeps retrying.
func (m *Mover) continueAfterMount(now time.Time) {
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return
	}
	// Có ACK thì đi ngay, không bắt nhân vật chờ nốt MountWait.
	if m.mounted && m.dismountRequestedAt.IsZero() {
		m.waitingMountAck = false
		m.mountRetryAt = time.Time{}
		m.mountDeadline = time.Time{}
		m.setState(now, stateMoving, "mount_confirmed")
		m.sendLeg(now)
		return
	}
	if now.Before(m.nextAction) {
		return
	}
	if !m.dismountRequestedAt.IsZero() {
		previous := m.dismountRequestedAt
		m.Dismount(now, "required_journey_wait")
		if m.dismountRequestedAt.Equal(previous) {
			m.nextAction = now.Add(taskPollInterval)
		} else {
			m.nextAction = m.dismountRequestedAt.Add(m.mountRetryDelay())
		}
		return
	}
	if m.waitingMountAck {
		m.waitingMountAck = false
		m.mountRetryAt = now.Add(m.mountRetryDelay())
		m.log.Event("MOUNT_UNAVAILABLE",
			"reason", "no_confirm_from_server",
			"retry_ms", m.mountRetryDelay().Milliseconds(),
			"required", m.requireMounted,
			"attempts", m.mountAttempts,
			"attempt_cap", moverRequiredMountAttemptCap,
			"hint", "nhân vật có thể chưa mặc ngựa")
		if !m.mountStillRequired(now) {
			// Hết ngân sách xin ngựa (hoặc chuyến này vốn không đòi cưỡi): đi bộ.
			// Đứng chờ tiếp là giữ lease MOVEMENT, mà giữ lease MOVEMENT là chặn
			// luôn cả làn đánh — xem moverRequiredMountAttemptCap.
			m.mountDeadline = time.Time{}
			reason := "mount_optional_timeout"
			if m.requireMounted {
				reason = "mount_required_attempts_exhausted"
			}
			m.setState(now, stateMoving, reason)
			m.sendLeg(now)
			return
		}
		m.nextAction = m.mountRetryAt
		return
	}
	// Hết giãn cách của hành trình bắt buộc: thử lại và tiếp tục chờ ACK.
	if !m.requestMount(now, "required_retry") {
		if m.mountSendPending {
			return
		}
		if !m.requireMounted {
			m.setState(now, stateMoving, "mount_optional_retry_failed")
			m.deferredLeg = true
			return
		}
		m.mountRetryAt = now.Add(m.mountRetryDelay())
		m.nextAction = m.mountRetryAt
	}
}

// EnsureMounted gửi lệnh lên ngựa mà không cần có đích, dùng ngay khi vừa dịch
// chuyển sang map mới để bot xuất phát là đã ở trên lưng ngựa.
func (m *Mover) EnsureMounted(now time.Time) {
	if m.expireDismountDeadline(now) || m.expireMountDeadline(now) {
		return
	}
	if m.mounted || m.state != stateIdle {
		return
	}
	// Chốt đứng-dưới-đất phải được tôn trọng ngay TẠI ĐÂY, không chỉ ở nhánh
	// reconcile của ENSURE_MOUNTED: reconcile và step chạy ở hai nhịp khác
	// nhau, nên một controller đặt chốt xen vào giữa hai nhịp đó vẫn ăn trọn
	// một lệnh lên ngựa thừa. Đây là nơi DUY NHẤT gửi gói, nên đây mới là chỗ
	// chốt có hiệu lực thật.
	if held, _ := m.DismountHeld(); held {
		return
	}
	// [FIX_COMBAT_MOUNT_HOLD 2026-09-04] Vừa xuống ngựa vì ĐÁNH thì nhịn lên
	// lại một quãng ngắn. Client gốc: người chơi giao tranh xong mới lên ngựa,
	// không nhảy lên ngay giữa hai pha chiến đấu. Không có chốt này thì mọi khe
	// giữa hai chặng follow ngắn đều sinh một cặp xuống->lên ngựa.
	if !m.lastCombatDismountAt.IsZero() && now.Sub(m.lastCombatDismountAt) < moverCombatRemountQuiet {
		return
	}
	// [FIX_MOUNT_RETRY_CAP 2026-09-04] Trần thử lại cho cú lên ngựa TÙY CHỌN.
	// ensureMounted (prepare_follow) trước đây xin vô hạn mỗi 5 giây khi server
	// im lặng — KPlayer::DoRideHorse (kplayer.cpp:2987-3004) không gửi gì khi
	// không có ngựa hoặc khi GetRideHorse()==bRide, nên bot không bao giờ tự
	// hết vòng. Ba lần thất bại thì lùi 45 giây: hành vi của người chơi thật là
	// đành chạy bộ, không đứng quẹt lệnh ngựa. Mốc này XUYÊN HÀNH TRÌNH (không
	// bị beginJourney xoá như mountAttempts), chỉ gỡ khi server xác nhận đã
	// cưỡi hoặc khi đổi map.
	if !m.requireMounted && !m.optionalMountBlockedUntil.IsZero() {
		if now.Before(m.optionalMountBlockedUntil) {
			return
		}
		m.optionalMountBlockedUntil = time.Time{}
	}
	// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Trần đếm theo CỬA SỔ THỜI GIAN, và áp
	// cho CẢ hai nhánh.
	//
	// Bản trước hỏi `m.mountAttempts >= cap` — bộ đếm theo chuyến, bị
	// beginJourney xoá mỗi lần leader nhích một bước, nên chuỗi chuyến ngắn của
	// một thành viên bám đội trưởng không bao giờ chạm trần. Và nó chỉ áp cho
	// nhánh tuỳ chọn, trong khi 3/3 dòng MOUNT_UNAVAILABLE đo được trên log
	// 03/09/2026 đều mang `required=true`.
	if m.mountWindowExhausted(now) {
		if !m.requireMounted && m.optionalMountBlockedUntil.IsZero() {
			m.optionalMountBlockedUntil = now.Add(moverOptionalMountBackoff)
		}
		m.log.Event("MOUNT_UNAVAILABLE",
			"reason", "mount_window_exhausted",
			"retry_ms", moverOptionalMountBackoff.Milliseconds(),
			"required", m.requireMounted,
			"window_count", m.mountWindowCount,
			"window_cap", moverMountWindowCap,
			"window_ms", moverMountWindow.Milliseconds())
		return
	}
	if m.waitingMountAck {
		if now.Before(m.nextAction) {
			return
		}
		m.waitingMountAck = false
		m.mountRetryAt = now.Add(m.mountRetryDelay())
		m.log.Event("MOUNT_UNAVAILABLE",
			"reason", "no_confirm_from_server",
			"retry_ms", m.mountRetryDelay().Milliseconds(),
			"required", true)
		return
	}
	if now.Before(m.mountRetryAt) {
		return
	}
	if !m.requestMount(now, "prepare_follow") {
		if m.mountSendPending {
			return
		}
		m.mountRetryAt = now.Add(m.mountRetryDelay())
	}
}

func (m *Mover) requestMount(now time.Time, reason string) bool {
	if now.Before(m.sendRetryAt) {
		m.mountSendPending = true
		m.mountRetryAt = m.sendRetryAt
		m.nextAction = m.sendRetryAt
		return false
	}
	if err := m.send.Send(gsmove.BuildRide(true)); err != nil {
		if SendThrottled(err) {
			m.mountSendPending = true
			m.mountRetryAt = m.movementThrottleRetryAt(now)
			m.sendRetryAt = m.mountRetryAt
			m.nextAction = m.mountRetryAt
			return false
		}
		m.mountSendPending = false
		m.mountDeadline = time.Time{}
		m.log.Error("MOUNT_SEND_FAIL", "error", err)
		m.lastSendError = err
		return false
	}
	m.mountSendPending = false
	m.sendRetryAt = time.Time{}
	m.mountRetryAt = time.Time{}
	m.mountRequestedAt = now
	m.waitingMountAck = true
	m.mountAttempts++
	// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Đây là nơi DUY NHẤT gói lên ngựa rời
	// tiến trình, nên đây là nơi duy nhất được ghi vào cửa sổ trượt.
	m.noteMountWindowAttempt(now)
	// The ACK watchdog starts only after bytes were accepted by the sender.
	// Admission throttling is not an in-flight mount operation.
	m.startMountDeadline(now, now)
	m.nextAction = now.Add(m.config.MountWait)
	m.log.Event("MOUNT_REQUEST", "ride", true, "reason", reason)
	return true
}

// mountRetryDelay đủ dài để không spam GameServer, nhưng vẫn cho nhân vật thử
// lại sớm sau khi Equipper vừa mặc ngựa.
func (m *Mover) mountRetryDelay() time.Duration {
	delay := 5 * m.config.MountWait
	if delay < 5*time.Second {
		return 5 * time.Second
	}
	return delay
}

func (m *Mover) startMountDeadline(start, now time.Time) {
	if m == nil || !m.mountDeadline.IsZero() {
		return
	}
	if start.IsZero() || start.After(now) {
		start = now
	}
	m.mountDeadline = start.Add(mountActionHardTimeout)
}

func (m *Mover) expireMountDeadline(now time.Time) bool {
	if m == nil || m.mountDeadline.IsZero() || now.Before(m.mountDeadline) {
		return false
	}
	m.logHardDeadline("mount_ack", mountActionHardTimeout)
	m.waitingMountAck = false
	m.mountSendPending = false
	m.mountRequestedAt = time.Time{}
	m.mountDeadline = time.Time{}
	m.Stop(now, "mount_ack_deadline")
	m.mountRetryAt = now.Add(m.mountRetryDelay())
	m.nextAction = m.mountRetryAt
	return true
}

func (m *Mover) expireDismountDeadline(now time.Time) bool {
	if m == nil || m.dismountDeadline.IsZero() || now.Before(m.dismountDeadline) {
		return false
	}
	m.logHardDeadline("dismount_ack", dismountAckHardTimeout)
	// The mounted bit is ambiguous after a lost dismount ACK, so force a fresh
	// player/ride snapshot before another journey can rely on it.
	m.Reset(now, "dismount_ack_deadline")
	return true
}

func (m *Mover) logHardDeadline(stage string, timeout time.Duration) {
	if m == nil || m.log == nil {
		return
	}
	m.log.Error("MOVE_HARD_DEADLINE",
		"stage", stage,
		"timeout_ms", timeout.Milliseconds(),
		"state", int(m.state),
		"required_mount", m.requireMounted,
		"leg", m.legIndex+1)
}

// sendLeg gửi lệnh đi chặng hiện tại.
//
// Quy ước nOrg lấy từ client thật (KNpc::ClientGotoPos): đang đứng thì gửi 0,0;
// đang đi dở mà nối chặng thì gửi vị trí hiện tại để server nối tiếp đường đi.
// sendLeg đẩy MỘT chặng sang hàng đợi di chuyển của server.
//
// nOrg là điểm mấu chốt của giao thức và bản cũ gửi sai. KProtocolMgr::NpcRunCommand
// dùng nOrg để gọi m_cMoveQueue.ReViseLastPos(nOrg): khi hàng đợi còn chặng thì
// nó SỬA chặng cuối thành nOrg, khi hàng đợi rỗng thì nó đặt thẳng m_DesX/m_DesY
// = nOrg. Client thật gửi vị trí hiện tại của mình (KNpc::ClientGotoPos gọi
// GetMpsPos) — nó biết chính xác mình đang đứng đâu nên phép sửa đó vô hại.
//
// Bot thì KHÔNG biết: ảnh chụp vị trí của chính nó trễ 2–10 giây. Gửi toạ độ cũ
// đó làm nOrg nghĩa là bảo server "đích trước của tôi là chỗ tôi đứng cách đây
// năm giây" — server đặt m_DesX/m_DesY về đó và nhân vật CHẠY NGƯỢC lại trước
// khi pop chặng mới. Đó là một nguồn của "chạy lung tung quanh bãi train".
//
// Đúng phải là ĐÍCH CỦA CHẶNG TRƯỚC: đó chính là thứ server tự dùng khi nó nối
// đường cho npc của mình (KNpc::RunTo gọi m_cMoveQueue.GetLastPos), và khi đó
// ReViseLastPos ghi lại đúng giá trị đang có — một phép vô hiệu — nên chặng mới
// chỉ đơn giản được nối vào cuối hàng đợi.
func (m *Mover) sendLeg(now time.Time) {
	if m.legIndex >= len(m.path) {
		return
	}
	target := m.path[m.legIndex]
	if now.Before(m.sendRetryAt) {
		m.deferredLeg = true
		if m.deferredLegSince.IsZero() {
			m.deferredLegSince = now
		}
		return
	}
	var originX, originY int32
	if m.legIndex > 0 {
		previous := m.path[m.legIndex-1]
		originX, originY = previous.X, previous.Y
	}
	if err := m.send.Send(gsmove.BuildRun(originX, originY, target.X, target.Y)); err != nil {
		if SendThrottled(err) {
			m.deferredLeg = true
			if m.deferredLegSince.IsZero() {
				m.deferredLegSince = now
			}
			m.sendRetryAt = m.movementThrottleRetryAt(now)
			return
		}
		m.log.Error("MOVE_SEND_FAIL", "error", err)
		m.lastSendError = err
		m.rest(now, "send_fail")
		return
	}
	m.deferredLeg = false
	m.deferredLegSince = time.Time{}
	m.sendRetryAt = time.Time{}
	m.legsSent++
	m.legIndex++
	m.legTarget = target
	m.legTargetKnown = true
	m.legSentAt = now
	m.legAcked = false
	m.legAckedAt = time.Time{}
	m.legProtocol = gsmove.ProtocolRun
	if self, ok := m.world.Self(); ok {
		m.lastSeen = self.Position
		m.lastPosRev = self.PositionRevision
	}
	m.sameCount = 0
	m.noteRegion(now, target)
	m.log.Debug("MOVE_LEG_SENT",
		"leg", m.legIndex, "of", len(m.path),
		"x", target.X, "y", target.Y,
		"origin_x", originX, "origin_y", originY)
	if m.legIndex >= len(m.path) {
		m.armJourneyArrival(now)
	}
}

// armJourneyArrival đặt mốc tới nơi ước lượng sau khi chặng cuối đã vào hàng đợi.
//
// Quãng đường còn lại đo từ ảnh chụp có thẩm quyền GẦN NHẤT — nó cũ nên quãng
// tính ra dài hơn thực tế, và tốc độ dùng là moverRunSpeedFloor nên chậm hơn
// thực tế. Cả hai sai số đều đẩy mốc này LÙI LẠI, tức không bao giờ tuyên bố
// tới nơi sớm.
func (m *Mover) armJourneyArrival(now time.Time) {
	remaining := 0.0
	from, known := m.authoritativePoint()
	if known {
		remaining = mapdata.Distance(from, m.path[0])
	}
	for index := 1; index < len(m.path); index++ {
		remaining += mapdata.Distance(m.path[index-1], m.path[index])
	}
	travel := time.Duration(remaining / moverRunSpeedFloor * float64(time.Second))
	m.journeyArriveBy = now.Add(travel + moverArrivalEstimateMargin)
	// Hạn chờ của cả hành trình: quãng đường thật cộng biên của một chặng.
	m.journeyDeadline = now.Add(travel + m.config.LegTimeout)
}

func (m *Mover) authoritativePoint() (mapdata.Point, bool) {
	if m == nil || m.world == nil {
		return mapdata.Point{}, false
	}
	self, ok := m.world.Self()
	if !ok {
		return mapdata.Point{}, false
	}
	return mapdata.Point{X: self.Position.X, Y: self.Position.Y}, true
}

// queuedAhead ước lượng số chặng server CÒN GIỮ trong hàng đợi.
//
// Không đọc được trực tiếp, nên đếm từ phía an toàn: một chặng chỉ được coi là
// đã tiêu thụ khi ảnh chụp có thẩm quyền cho thấy nhân vật đã đi qua nó. Ảnh
// chụp trễ nên phép đếm này luôn cho ra số LỚN hơn thực tế, tức bot đẩy ít
// chặng hơn mức hàng đợi chịu được — không bao giờ tràn.
func (m *Mover) queuedAhead(self gsworld.Entity) int {
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	passed := 0
	for index := 0; index < m.legIndex && index < len(m.path); index++ {
		if mapdata.Distance(current, m.path[index]) <= m.config.ArriveRadius {
			passed = index + 1
		}
	}
	return m.legIndex - passed
}

// advance nối tiếp đường đi và quyết định khi nào hành trình kết thúc.
//
// Khác bản cũ ở chỗ nó KHÔNG còn chờ ảnh chụp vị trí để chuyển chặng: các chặng
// nằm trong hàng đợi của server và server tự nối chúng lại. Ảnh chụp giờ chỉ
// dùng cho hai việc mà nó thật sự là bằng chứng: xác nhận đã tới ĐÍCH CUỐI, và
// phát hiện chân bị chặn.
func (m *Mover) advance(now time.Time, self gsworld.Entity) {
	if len(m.path) == 0 {
		m.finishJourney(now, "empty_path")
		return
	}
	// Count only authoritative position observations. Scheduler ticks are not
	// position samples and can make a quiet region look stuck.
	if self.PositionRevision != 0 && self.PositionRevision != m.lastPosRev {
		m.lastPosRev = self.PositionRevision
		if self.Position == m.lastSeen {
			m.sameCount++
		} else {
			m.sameCount = 0
			m.lastSeen = self.Position
			m.legAcked = true
			// Nhân vật ĐÃ nhích được: mọi kết luận về ô chết dựng trên chuỗi
			// đứng yên trước đó không còn giá trị.
			m.stuckStrikes = 0
			m.strandedKnown = false
		}
	}
	// Nối chặng kế tiếp NGAY khi server xác nhận nhân vật đang do_run.
	//
	// Phải chờ xác nhận của chặng đầu: lúc nhân vật còn đứng, NpcRunCommand đi
	// nhánh SendCommand(do_run, ...) — một ô lệnh DUY NHẤT — nên hai gói tới
	// trong cùng một khung hình thì gói sau ghi đè gói trước và chặng đầu biến
	// mất. Gói s2c_npcrun trả về chứng minh RunTo đã chạy, tức m_eDoing đã là
	// do_run và mọi gói sau đó sẽ đi nhánh nối đường. Đo trên log 26/08/2026:
	// trung vị ack_ms = 223, bách phân vị 90 = 668 — trả đúng một lần cho cả
	// hành trình, thay cho 2.594 ms mỗi chặng của bản cũ.
	if m.legIndex < len(m.path) && m.legAcked && m.queuedAhead(self) < moverQueuedLegLimit {
		m.sendLeg(now)
	}
	current := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
	goal := m.path[len(m.path)-1]
	arrivalRadius := m.config.ArriveRadius
	if m.goalArriveRadius > 0 {
		arrivalRadius = m.goalArriveRadius
	}
	reached := mapdata.Distance(current, goal) <= arrivalRadius
	if m.exactGoal {
		reached = mapdata.PointToCell(current) == mapdata.PointToCell(goal)
	}
	if reached {
		m.finishJourney(now, "position_confirmed")
		return
	}
	// Tới nơi theo hiểu biết cục bộ. Chỉ mở khi ĐÃ đẩy hết chặng và server đã
	// xác nhận chặng cuối; ô đích chính xác thì vẫn phải chờ ảnh chụp vì không
	// suy ra được từ thời gian.
	if !m.exactGoal && m.legIndex >= len(m.path) && m.legAcked &&
		!m.journeyArriveBy.IsZero() && !now.Before(m.journeyArriveBy) {
		m.finishJourney(now, "travel_time_elapsed")
		return
	}
	deadline := m.journeyDeadline
	if deadline.IsZero() {
		// legSentAt còn rỗng nghĩa là chặng đầu chưa ra khỏi trần gói. Đếm từ lúc
		// vào trạng thái đang đi, nếu không `now.Sub(thời-điểm-rỗng)` luôn vượt
		// mọi hạn và nhân vật bị kết luận là kẹt ngay ở nhịp đầu tiên.
		from := m.legSentAt
		if from.IsZero() {
			from = m.stateSince
		}
		deadline = from.Add(m.config.LegTimeout)
	}
	if m.sameCount >= m.config.StuckSamples || now.After(deadline) {
		m.stuckCount++
		m.log.Event("MOVE_STUCK",
			"leg", m.legIndex, "of", len(m.path),
			"x", current.X, "y", current.Y,
			"target_x", goal.X, "target_y", goal.Y,
			"waited_s", int(now.Sub(m.legSentAt).Seconds()),
			"acked", m.legAcked,
			"protocol", m.legProtocol,
			"position_revision", self.PositionRevision)
		m.noteStuckAt(now, current, goal)
		m.rest(now, "stuck")
	}
}

// moverDeadCellStrikes là số lần kẹt LIÊN TIẾP tại CÙNG một toạ độ trước khi
// kết luận ô đó server không cho vào.
//
// Ba là đủ: mỗi lần kẹt đã là một hạn chờ chặng trọn vẹn, và ba lần liên tiếp
// không nhích nổi một MPS với legAcked = true thì không còn cách đọc nào khác.
const moverDeadCellStrikes = 3

// noteStuckAt biến việc kẹt lặp lại thành BẰNG CHỨNG, thay vì chỉ ghi log rồi
// thử lại y hệt.
//
// Vì sao cần: bản cũ chỉ tăng m.stuckCount — một biến CHỈ dùng để thống kê ở
// Stats() — rồi rest(). Nơi gọi nhận thấy Mover rảnh liền phát lại đúng lộ
// trình cũ, sinh ra đúng cái chặng hỏng cũ, và vòng đó không có đáy.
//
// Đo trên log 30/08/2026: nhân vật TrươngTinh sinh 1.036 dòng MOVE_STUCK TRÙNG
// KHÍT nhau — x=47600 y=101584, target_x=46832 target_y=99856, leg=4 of=4,
// acked=true — chiếm 96% toàn bộ 1.081 dòng MOVE_STUCK của cả 300 nhân vật, kéo
// dài trọn lượt 1 và không có một lần TELEPORT nào. Vận hành xác nhận đưa tài
// khoản quản trị vào đúng điểm đó cũng kẹt cứng, tức địa hình server chỗ đó
// thật sự chết trong khi lưới path.txt khai là đi được.
//
// Hai việc, theo đúng thứ tự:
//
//	Một: dạy cho bộ tìm đường biết ô đích của chặng hỏng là ô chết, để lần sau
//	nó vòng qua thay vì đâm vào lần nữa.
//
//	Hai: nếu CHÍNH CHỖ ĐANG ĐỨNG là ô chết thì không có đường bộ nào ra được —
//	né đường vô ích. Dựng cờ để nơi gọi dùng lối thoát dịch chuyển.
func (m *Mover) noteStuckAt(now time.Time, current, goal mapdata.Point) {
	if m == nil {
		return
	}
	if current != m.stuckAt {
		m.stuckAt = current
		m.stuckStrikes = 1
		return
	}
	m.stuckStrikes++
	if m.stuckStrikes < moverDeadCellStrikes || m.router == nil || m.world == nil {
		return
	}
	mapID := m.world.MapTemplateID()
	if m.router.MarkDeadCell(mapID, goal) {
		m.log.Event("MOVE_DEAD_CELL_LEARNED", "map_id", mapID,
			"x", goal.X, "y", goal.Y, "from_x", current.X, "from_y", current.Y,
			"strikes", m.stuckStrikes, "outbound", false)
	}
	// Đứng yên qua ngần này lần mà chặng nào cũng hỏng: chỗ đứng mới là chỗ
	// hỏng, không phải cái đích.
	if m.stuckStrikes >= moverDeadCellStrikes*2 && !m.strandedKnown {
		m.strandedKnown = true
		m.strandedAt = now
		m.log.Event("MOVE_STRANDED", "map_id", mapID, "x", current.X, "y", current.Y,
			"strikes", m.stuckStrikes, "outbound", false)
	}
}

// Stranded cho biết nhân vật đang đứng trong một ô mà không lệnh đi bộ nào ra
// được. Nơi gọi phải dùng lối thoát dịch chuyển (về thành / Càn Khôn Phù) chứ
// không phải tìm đường lại.
func (m *Mover) Stranded() bool { return m != nil && m.strandedKnown }

// ClearStranded xoá cờ sau khi nhân vật đã được đưa ra khỏi ô chết.
func (m *Mover) ClearStranded() {
	if m == nil {
		return
	}
	m.strandedKnown = false
	m.strandedAt = time.Time{}
	m.stuckStrikes = 0
	m.stuckAt = mapdata.Point{}
}

// finishJourney kết thúc hành trình khi đã đi hết mọi chặng.
func (m *Mover) finishJourney(now time.Time, by string) {
	m.log.Event("MOVE_ARRIVED", "legs", len(m.path), "legs_total_sent", m.legsSent, "by", by)
	if m.hasGoal {
		m.lastArrival, m.lastArrivalKnown = m.goal, true
	}
	if !m.keepMounted {
		m.DismountAndHold(now, DismountOwnerJourney, "arrived")
	}
	m.rest(now, "arrived")
}

// DismountOwner định danh controller đang giữ ý định đứng dưới đất.
//
// Mỗi chủ sở hữu ứng với MỘT lý do độc lập, và chỉ chính nó mới gỡ được chốt
// của mình. Xem Mover.dismountHolds để biết vì sao không dùng một cờ chung.
type DismountOwner string

const (
	// DismountOwnerFollow: follower đang đứng trong vành đội hình quanh đội
	// trưởng và đội đang giao tranh.
	DismountOwnerFollow DismountOwner = "follow"
	// DismountOwnerCombat: nhân vật đang ra đòn, và route của nó không thi
	// triển được trên lưng ngựa.
	DismountOwnerCombat DismountOwner = "combat"
	// DismountOwnerJourney: vừa tới đích của một chuyến đi không giữ ngựa.
	DismountOwnerJourney DismountOwner = "journey"
	// DismountOwnerTraining: đã tới điểm tập kết của tuyến luyện cấp.
	DismountOwnerTraining DismountOwner = "training"
)

// dismountOwnerOrder cố định thứ tự đọc để DismountHeld luôn trả về cùng một
// lý do với cùng một tập chốt — block_reason nhấp nháy giữa hai chủ sở hữu thì
// không đọc log ra được gì.
var dismountOwnerOrder = [...]DismountOwner{
	DismountOwnerCombat, DismountOwnerFollow, DismountOwnerTraining, DismountOwnerJourney,
}

// HoldDismounted đánh dấu rằng bot PHẢI đứng dưới đất cho tới khi CHÍNH owner
// gọi ReleaseDismountHold. ENSURE_MOUNTED đọc chốt này để không lên ngựa lại
// ngay sau khi một controller khác vừa cho xuống.
func (m *Mover) HoldDismounted(owner DismountOwner, reason string) {
	if m == nil || owner == "" {
		return
	}
	if m.dismountHolds == nil {
		m.dismountHolds = make(map[DismountOwner]string, len(dismountOwnerOrder))
	}
	if _, held := m.dismountHolds[owner]; !held {
		m.log.Debug("MOUNT_HOLD", "owner", string(owner), "reason", reason)
	}
	m.dismountHolds[owner] = reason
}

// ReleaseDismountHold gỡ ý định đứng dưới đất CỦA MỘT CHỦ SỞ HỮU. Gọi khi lý do
// của chính nó đã hết — đội trưởng đi xa, đòn đánh xong, tới bãi mới.
//
// Chốt của controller khác KHÔNG bị đụng tới: đó là toàn bộ điểm khác biệt so
// với bản cũ. Muốn gỡ sạch thì gọi ReleaseAllDismountHolds.
func (m *Mover) ReleaseDismountHold(owner DismountOwner, reason string) {
	if m == nil || m.dismountHolds == nil {
		return
	}
	if _, held := m.dismountHolds[owner]; !held {
		return
	}
	delete(m.dismountHolds, owner)
	m.log.Debug("MOUNT_HOLD_RELEASED", "owner", string(owner), "reason", reason)
}

// [FIX_COMBAT_MOUNT_TUG 2026-09-07] releaseJourneyDismountHolds gỡ chốt cho một
// HÀNH TRÌNH DÀI: mọi chốt VỊ TRÍ đi hết, chốt CHIẾN ĐẤU chỉ đi khi đã nguội.
//
// Xem khối lập luận dài ở goTo để biết vì sao hai loại chốt này không được đối
// xử như nhau.
func (m *Mover) releaseJourneyDismountHolds(now time.Time, reason string) {
	if m == nil || len(m.dismountHolds) == 0 {
		return
	}
	for _, owner := range dismountOwnerOrder {
		if owner == DismountOwnerCombat {
			continue
		}
		m.ReleaseDismountHold(owner, reason)
	}
	for owner := range m.dismountHolds {
		if owner == DismountOwnerCombat {
			continue
		}
		m.ReleaseDismountHold(owner, reason)
	}
	if _, held := m.dismountHolds[DismountOwnerCombat]; !held {
		return
	}
	// Chốt còn NÓNG nghĩa là làn đánh vừa đòi xuống ngựa trong khoảng ân hạn:
	// giữ nguyên và đi bộ. Server không bao giờ báo lỗi cho một chuyến đi bộ,
	// nên đây là nhánh an toàn tuyệt đối về mặt giao thức.
	if !m.lastCombatDismountAt.IsZero() &&
		now.Sub(m.lastCombatDismountAt) < moverCombatHoldGrace {
		m.log.Debug("MOUNT_HOLD_KEPT", "owner", string(DismountOwnerCombat),
			"reason", reason,
			"age_ms", now.Sub(m.lastCombatDismountAt).Milliseconds(),
			"grace_ms", moverCombatHoldGrace.Milliseconds())
		return
	}
	m.ReleaseDismountHold(DismountOwnerCombat, reason+":combat_hold_cold")
}

// ReleaseAllDismountHolds gỡ MỌI ý định đứng dưới đất. Chỉ dành cho sự kiện
// thật sự làm mọi lý do cũ hết hiệu lực: cú đổi map. Đây cũng chính là đáy
// chống kẹt của cơ chế chốt.
func (m *Mover) ReleaseAllDismountHolds(reason string) {
	if m == nil || len(m.dismountHolds) == 0 {
		return
	}
	for _, owner := range dismountOwnerOrder {
		m.ReleaseDismountHold(owner, reason)
	}
	// Chủ sở hữu lạ (không có trong bảng thứ tự) vẫn phải sạch.
	for owner := range m.dismountHolds {
		m.ReleaseDismountHold(owner, reason)
	}
}

// DismountHeld cho biết có controller nào đang chủ ý giữ bot dưới đất không,
// kèm "owner:reason" của chốt mạnh nhất để in vào block_reason.
func (m *Mover) DismountHeld() (bool, string) {
	if m == nil || len(m.dismountHolds) == 0 {
		return false, ""
	}
	for _, owner := range dismountOwnerOrder {
		if reason, held := m.dismountHolds[owner]; held {
			return true, string(owner) + ":" + reason
		}
	}
	for owner, reason := range m.dismountHolds {
		return true, string(owner) + ":" + reason
	}
	return false, ""
}

// DismountAndHold xuống ngựa VÀ ghi ý định đứng dưới đất cho tới hành trình kế
// tiếp.
//
// Mọi lần xuống ngựa CÓ CHỦ Ý đều phải đi qua đây: tới đích, vào tầm đánh, tới
// điểm tập kết. Nếu chỉ gửi lệnh xuống mà không giữ ý định thì ENSURE_MOUNTED
// nhìn thấy "có ngựa + chưa cưỡi" và lên lại ngay nhịp sau, rồi controller kia
// lại cho xuống — đúng cảnh "đứng im lên xuống ngựa" người vận hành thấy.
//
// Đo trên phase18: ENSURE_MOUNTED đi qua cặp READY -> WAITING_RECEIPT 17.189
// lần và DONE_FOR_PERIOD -> READY/horse_equipped_not_mounted 8.122 lần trong 24
// phút cho 174 nhân vật, tức trung bình một lệnh lên ngựa mỗi 5 giây mỗi con.
//
// Mover.goTo tự nhả chốt khi có đích mới XA hơn moverMountDistanceFloor, và
// Reset nhả khi đổi map, nên chốt này không thể giữ nhân vật dưới đất quá một
// hành trình thật. Chuyến ngắn thì cố ý KHÔNG nhả: một cú tiến vào tầm chiêu
// không đáng để lên ngựa rồi xuống ngay.
func (m *Mover) DismountAndHold(now time.Time, owner DismountOwner, reason string) {
	if m == nil {
		return
	}
	if owner == DismountOwnerCombat {
		// [FIX_COMBAT_MOUNT_HOLD 2026-09-04] Ghi mốc để ENSURE_MOUNTED nhịn lên
		// ngựa một quãng ngắn sau mỗi lần chiến đấu cho xuống — tránh vòng
		// xuống/lên ngựa giữa các chặng follow ngắn.
		m.lastCombatDismountAt = now
	}
	m.HoldDismounted(owner, reason)
	m.Dismount(now, reason)
}

// Dismount gửi lệnh xuống ngựa. Có giãn cách riêng vì follower gọi hàm này ở
// mọi lần kiểm tra trong vùng gần cho tới khi server trả ACK.
func (m *Mover) Dismount(now time.Time, reason string) {
	if m.expireDismountDeadline(now) {
		return
	}
	if !m.mounted {
		return
	}
	if !m.dismountRequestedAt.IsZero() && now.Sub(m.dismountRequestedAt) < m.mountRetryDelay() {
		return
	}
	if now.Before(m.sendRetryAt) {
		return
	}
	if err := m.send.Send(gsmove.BuildRide(false)); err != nil {
		if SendThrottled(err) {
			m.sendRetryAt = m.movementThrottleRetryAt(now)
			return
		}
		m.log.Error("MOUNT_SEND_FAIL", "ride", false, "error", err)
		m.lastSendError = err
		return
	}
	m.sendRetryAt = time.Time{}
	m.dismountRequestedAt = now
	if m.dismountDeadline.IsZero() {
		m.dismountDeadline = now.Add(dismountAckHardTimeout)
	}
	m.log.Event("MOUNT_REQUEST", "ride", false, "reason", reason)
}

// rest chuyển sang trạng thái nghỉ với thời gian ngẫu nhiên.
func (m *Mover) rest(now time.Time, reason string) {
	if reason != "arrived" {
		m.releaseAmbientReservation()
	}
	m.setState(now, stateIdle, reason)
	m.clearJourneyLegs()
	m.deferredLeg = false
	m.deferredLegSince = time.Time{}
	m.sendRetryAt = time.Time{}
	m.hasGoal = false
	m.exactGoal = false
	m.goalArriveRadius = 0
	m.requireMounted = false
	m.mountDeadline = time.Time{}
	m.selfMissingSince = time.Time{}
	delay := randomDuration(m.random, m.config.IdleMin, m.config.IdleMax)
	// Giờ nghỉ đi lang thang. KHÔNG chạm nextAction: nextAction là van gửi gói và
	// van chờ ACK ngựa, còn đây chỉ là nhịp thẩm mỹ. Xem chú thích ở idleUntil.
	m.idleUntil = now.Add(delay)
	m.nextAction = now
	if !m.dismountDeadline.IsZero() && m.dismountDeadline.Before(m.idleUntil) {
		m.idleUntil = m.dismountDeadline
	}
	m.log.Debug("MOVE_REST", "reason", reason, "seconds", int(delay.Seconds()))
}

// clearJourneyLegs xoá toàn bộ hiểu biết về đường đi hiện tại.
//
// Gom vào một chỗ vì hai nơi huỷ hành trình (rest và Stop) phải xoá ĐÚNG cùng
// một tập trường; bỏ sót một trường ở một nhánh là để lại một mốc tới nơi hoặc
// một hạn chờ của chuyến trước áp lên chuyến sau.
func (m *Mover) clearJourneyLegs() {
	m.path = nil
	m.legIndex = 0
	m.legTarget = mapdata.Point{}
	m.legTargetKnown = false
	m.legAcked = false
	m.legAckedAt = time.Time{}
	m.legProtocol = 0
	m.journeyDeadline = time.Time{}
	m.journeyArriveBy = time.Time{}
}

func (m *Mover) movementThrottleRetryAt(now time.Time) time.Time {
	return now.Add(randomDuration(m.random, 250*time.Millisecond, 750*time.Millisecond))
}

// Stop dừng hành trình ngay và cho phép nhận lệnh mới ở nhịp kế tiếp. Khác rest
// ở chỗ không hẹn giờ nghỉ, dùng khi có việc gấp hơn (đội trưởng vừa đổi map).
func (m *Mover) Stop(now time.Time, reason string) {
	if m == nil {
		return
	}
	m.releaseAmbientReservation()
	if m.state == stateIdle && len(m.path) == 0 {
		return
	}
	m.setState(now, stateIdle, reason)
	m.clearJourneyLegs()
	m.deferredLeg = false
	m.deferredLegSince = time.Time{}
	m.sameCount = 0
	m.hasGoal = false
	// Chuyến bị cắt ngang không chứng minh bot đang ở đâu. Xem lastArrival.
	m.lastArrivalKnown = false
	m.exactGoal = false
	m.goalArriveRadius = 0
	m.requireMounted = false
	m.mountDeadline = time.Time{}
	m.selfMissingSince = time.Time{}
	m.nextAction = now
	m.idleUntil = time.Time{}
	m.log.Debug("MOVE_STOP", "reason", reason)
}

// Reset xoá đường đi thuộc về map cũ và quên luôn trạng thái ngựa: server tự
// cho xuống ngựa khi dịch chuyển, nên tin vào cờ cũ là sai.
//
// Chỉ dùng cho các sự kiện thật sự làm rớt ngựa (đổi map, dịch chuyển, mất
// self trong world). Muốn huỷ hành trình mà không đụng tới ngựa thì gọi
// ResetMovement: quên cờ ngựa ở những chỗ chỉ tạm dừng di chuyển (chế đồ,
// cộng điểm kỹ năng, watchdog) khiến ENSURE_MOUNTED tự vô hiệu hoá kết quả
// vừa nhận và gửi lại lệnh lên ngựa vô hạn.
func (m *Mover) Reset(now time.Time, reason string) {
	m.releaseAmbientReservation()
	m.ResetMovement(now, reason)
	// Đổi map thì toạ độ của chuyến đi trước không còn nghĩa lý gì.
	//
	// Phải xoá ở ĐÂY chứ không dựa vào Stop: Stop thoát sớm khi Mover đã rảnh và
	// không còn chặng nào — tức đúng trạng thái ngay sau khi tới nơi — nên trí
	// nhớ sẽ sống sót qua cú đổi map và biến thành một niềm tin sai "tôi đang
	// đứng ở quầy". Xem lastArrival.
	m.lastArrivalKnown = false
	// Đổi map là đã ra khỏi ô chết: kết luận "không đi đâu được" của map cũ hết
	// hiệu lực cùng lúc với toạ độ của map cũ.
	m.ClearStranded()
	// Đổi map thì mọi lý do đứng dưới đất của map cũ đều hết hiệu lực.
	m.ReleaseAllDismountHolds(reason)
	m.mounted = false
	m.mountedKnown = false
	m.mountSnapshotUnknownSince = now
	m.mountRequestedAt = time.Time{}
	m.mountRetryAt = time.Time{}
	m.mountSendPending = false
	m.waitingMountAck = false
	m.mountDeadline = time.Time{}
	m.optionalMountBlockedUntil = time.Time{}
	// [FIX_MOUNT_RETRY_WINDOW 2026-09-04] Đổi map là đổi ngữ cảnh: bản đồ mới có
	// thể cho cưỡi trong khi bản đồ cũ thì không (Bạch Hổ Đường, sảnh sự kiện).
	// Xoá cửa sổ ở đây, KHÔNG xoá ở beginJourney — chuyến mới không phải bằng
	// chứng gì về việc nhân vật có ngựa hay không.
	m.clearMountWindow()
	m.dismountRequestedAt = time.Time{}
	m.dismountDeadline = time.Time{}
}

// ResetMovement huỷ hành trình hiện tại nhưng giữ nguyên hiểu biết về ngựa.
// Dùng cho các lần tạm dừng tại chỗ: server không gửi s2c_itemride nào trong
// những trường hợp này nên cờ ngựa đang giữ vẫn là cờ đúng.
func (m *Mover) ResetMovement(now time.Time, reason string) {
	m.Stop(now, reason)
	m.lastSendError = nil
	m.deferredLegSince = time.Time{}
	m.selfMissingSince = time.Time{}
	m.shortJourney = false
	m.nextAction = now
	m.idleUntil = time.Time{}
}

// StateName là tên trạng thái FSM hiện tại của Mover, dùng cho log chẩn đoán.
func (m *Mover) StateName() string {
	if m == nil {
		return ""
	}
	return m.state.name()
}

// WanderRestUntil là thời điểm chuyến đi lang thang KẾ TIẾP được phép xuất phát.
//
// Chỉ dùng để báo cooldown cho task MOVE. Không phải điều kiện của di chuyển có
// mục đích: goTo() cố ý bỏ qua nó, xem chú thích ở trường idleUntil.
func (m *Mover) WanderRestUntil() time.Time {
	if m == nil {
		return time.Time{}
	}
	if m.nextAction.After(m.idleUntil) {
		return m.nextAction
	}
	return m.idleUntil
}

func (m *Mover) setState(now time.Time, state moveState, reason string) {
	if m == nil || m.state == state {
		return
	}
	previous := m.state
	enteredAt := m.stateSince
	m.state = state
	m.stateSince = now
	mapID := int32(0)
	if m.world != nil {
		mapID = m.world.MapTemplateID()
	}
	logFSMTransition(m.log, "mover", previous.name(), state.name(), reason,
		now, enteredAt,
		"map_id", mapID,
		"goal_x", m.goal.X,
		"goal_y", m.goal.Y,
		"has_goal", m.hasGoal,
		"leg_index", m.legIndex,
		"leg_total", len(m.path),
		"mounted", m.mounted,
		"mount_known", m.mountedKnown,
		"mount_pending", m.waitingMountAck)
}

// Busy cho biết bot có đang trên đường đi hay không.
func (m *Mover) Busy() bool { return m != nil && m.state != stateIdle }

// FeetCommitted cho biết CHÂN nhân vật đang bị cam kết cho một chặng đường.
//
// Khác Busy() ở đúng một trạng thái: stateMounting. Lên hay xuống ngựa là thao
// tác lên CHÍNH MÌNH tại đúng toạ độ đang đứng — nó không dịch chuyển nhân vật
// một MPS nào, không chiếm hàng đợi di chuyển của server, và không phá đội hình.
// Đây cũng chính là lập luận mà phase6CastNeedsDismount đã dùng để đưa việc
// xuống ngựa vào nhánh ra đòn.
//
// VÌ SAO PHẢI TÁCH RA. Chờ xác nhận lên ngựa có hạn cứng mountActionHardTimeout
// = 30 giây, và trong suốt quãng đó Busy() trả true. Cổng ra đòn
// (phase6FreshCastBlockReason) đọc Busy() nên trả "movement_in_progress", còn
// nhánh xuống ngựa cũng đọc Busy() nên tự khoá luôn. Nhân vật vừa không đánh
// vừa không xuống được ngựa, tới khi hạn cứng bắn thì lùi 5 giây rồi xin lên
// ngựa lại — một vòng kín.
//
// Đo trên log 01/09/2026: 73 dòng MOVE_LEASE_STALLED mang
// mover_state=mounting, stall_ms từ 30.015 tới hơn 90.000, leg_acked=false; và
// 3.242 trong 9.144 dòng PK_IDLE_NO_TARGET (35%) mang block_reason=combat_mounted
// kèm mounted=true, route_fights_mounted=false. Đó là "toàn bộ đội trưởng đều ở
// trên ngựa và nó không đánh".
//
// Đứng yên chờ ngựa thì phải được ĐÁNH: cổng tầm và cổng đứng yên vẫn nguyên,
// nên không có đòn nào bay ra ngoài tầm hay giữa lúc đang chạy.
func (m *Mover) FeetCommitted() bool { return m != nil && m.state == stateMoving }

func (m *Mover) Moving() bool { return m != nil && m.state == stateMoving }

// Mounted cho biết server đã xác nhận bot đang cưỡi ngựa hay chưa.
func (m *Mover) Mounted() bool { return m.mounted }

func (m *Mover) MountedKnown() bool { return m.mountedKnown }

const mountSnapshotSettle = 5 * time.Second

// MountSnapshotSettled reports whether the login/map-transition ride sync has
// stayed silent long enough to match the server's authoritative unmounted path.
func (m *Mover) MountSnapshotSettled(now time.Time) bool {
	return m != nil && !m.mountedKnown && !m.mountSnapshotUnknownSince.IsZero() &&
		!now.Before(m.mountSnapshotUnknownSince.Add(mountSnapshotSettle))
}

// AssumeUnmountedAfterSettle materializes the server's silent unmounted state.
// A later s2c_itemride remains authoritative and overwrites this assumption.
func (m *Mover) AssumeUnmountedAfterSettle(now time.Time) bool {
	if !m.MountSnapshotSettled(now) {
		return false
	}
	m.mounted = false
	m.mountedKnown = true
	m.mountSnapshotUnknownSince = time.Time{}
	m.log.Event("MOUNT_STATE_ASSUMED", "mounted", false, "reason", "initial_sync_silence")
	return true
}

func (m *Mover) TakeSendError() error {
	if m == nil {
		return nil
	}
	err := m.lastSendError
	m.lastSendError = nil
	return err
}

// Goal trả về đích của hành trình đang chạy.
func (m *Mover) Goal() (mapdata.Point, bool) { return m.goal, m.hasGoal }

// StallAge cho biết Mover đang BẬN mà bao lâu rồi không có động tĩnh nào — không
// gửi chặng mới, không nhận ack, không đổi trạng thái.
//
// Dùng để bắt đúng một lỗi: tác vụ giữ lease MOVEMENT nhưng bước chạy của nó
// không bao giờ được gọi, nên Mover.Tick không chạy và chân nằm im giữa đường.
// Bản thân Mover không tự phát hiện được — mọi hạn chờ của nó đều nằm TRONG
// Tick. Đo trên log 26/08/2026, đội trưởng ShaoKahn: gửi chặng 1/3 lúc
// 01:17:21.773, ack lúc 01:17:21.980, rồi im lặng đúng 240 giây tới khi watchdog
// bắn; suốt quãng đó cả PT không đánh được vì lease bị ghim (mục 3 và mục 8).
func (m *Mover) StallAge(now time.Time) (time.Duration, bool) {
	if m == nil || !m.Busy() {
		return 0, false
	}
	last := m.legSentAt
	if m.legAckedAt.After(last) {
		last = m.legAckedAt
	}
	if m.stateSince.After(last) {
		last = m.stateSince
	}
	if last.IsZero() || now.Before(last) {
		return 0, false
	}
	return now.Sub(last), true
}

// LastArrival trả về đích của hành trình gần nhất ĐI HẾT được, và chỉ có nghĩa
// khi Mover đang rảnh. Dùng khi phải trả lời "đã tới nơi chưa" sớm hơn nhịp đồng
// bộ của server — xem serviceStationArrived.
func (m *Mover) LastArrival() (mapdata.Point, bool) {
	if m == nil || m.lastArrivalKnown == false || m.Busy() {
		return mapdata.Point{}, false
	}
	return m.lastArrival, true
}

// Stats trả về các bộ đếm để in ra định kỳ, phục vụ đo tải thật.
func (m *Mover) Stats() (legs, stuck, paths, failures, direct, regions int) {
	return m.legsSent, m.stuckCount, m.pathsFound, m.pathsFail, m.directRuns, len(m.visitedRegions)
}

// regionBudgetAvailable kiểm tra còn ngân sách bước vào region mới hay không.
//
// Mỗi lần bot vào một region mới, server phải kích hoạt region đó và 8 region
// kề, khiến toàn bộ NPC trong đó tick mỗi khung hình. Đây là chi phí lớn nhất
// mà việc di chuyển gây ra, lớn hơn nhiều so với bản thân gói tin.
//
// Ngân sách CHỈ áp cho chế độ đi lang thang. Bám theo đội trưởng là việc do
// người chơi thật kéo đi, chặn nó lại chỉ làm bot rớt đội chứ không giảm tải:
// region đó dù sao cũng đã bị người chơi thật đánh thức.
func (m *Mover) regionBudgetAvailable(now time.Time) bool {
	if m.config.MaxNewRegionsPerMinute <= 0 {
		return true
	}
	if now.Sub(m.regionWindowStart) >= time.Minute {
		m.regionWindowStart = now
		m.regionsThisWindow = 0
	}
	return m.regionsThisWindow < m.config.MaxNewRegionsPerMinute
}

// noteRegion ghi nhận region của đích chặng vào ngân sách nếu đó là region mới.
func (m *Mover) noteRegion(now time.Time, target mapdata.Point) {
	index := mapdata.PointToRegion(target)
	if m.visitedRegions[index] {
		return
	}
	m.visitedRegions[index] = true
	if now.Sub(m.regionWindowStart) >= time.Minute {
		m.regionWindowStart = now
		m.regionsThisWindow = 0
	}
	m.regionsThisWindow++
	m.log.Debug("MOVE_NEW_REGION", "region_x", index.X, "region_y", index.Y, "in_window", m.regionsThisWindow)
}

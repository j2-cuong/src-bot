package botbehavior

import (
	"fmt"
	"time"

	"kiemthe/bot-platform/bot-runtime/mapdata"
)

// Dữ liệu chiến trường Tống Kim.
//
// MỌI con số trong tệp này đọc từ dữ liệu server, không ước lượng:
//
//   - Toạ độ doanh trại: $GS\setting\battle\map\pingyuan\{houying,daying}%d.txt.
//     Battle:_LoadMapData (mission/battle/battle.lua) nạp bốn khe camp rồi
//     assert(tbMapData[1] and tbMapData[3]): đó là HAI PHÍA, không phải phe.
//     [FIX_TK_RANDOM_SIDE 2026-09-09] mission.lua bốc thăm Tống/Kim vào 1/3
//     mỗi trận; cả hậu/cổng/đại doanh/tuyến phải dùng cùng phía đã quan sát.
//   - Toạ độ Đại Tướng / Nguyên Soái: dajiang%d.txt và yuanshuaidian%d.txt.
//   - Mã bản mẫu NPC: $GS\setting\battle\songjin\battlenpc.txt, dòng
//     BATTLE_LEVEL=2 (bản đồ 1638) — cùng bản đồ với toạ độ vận hành cung cấp.
//   - Tuyến tiến quân: do người vận hành cung cấp, và điểm cuối của cả ba tuyến
//     trùng với điểm Nguyên Soái của phe địch trong yuanshuaidian%d.txt
//     (Tống kết ở 1662,3096 cạnh Nguyên Soái Kim 1664,3097; Kim kết ở
//     1950..1954,2803..2807 cạnh Nguyên Soái Tống 1952,2804), nên hai nguồn
//     xác nhận lẫn nhau.
//
// Toạ độ trong các tệp trên tính bằng Ô. mapdata.Cell.Center() đổi sang MPS —
// đơn vị mà Mover dùng — nên không có chỗ nào nhân 32 bằng tay.

// tongKimBattleMapID là bản đồ chiến trường cấp 2 (Phượng Tường).
// battlemap.txt: BATTLE_LEVEL=2 chọn WORLD_MAP_ID1=1638.
const tongKimBattleMapID int32 = 1638

// tongKimSignupMaps là TOÀN BỘ bản đồ điểm báo danh của mọi bậc và mọi thứ tự
// trận, bản sao của Battle.MAPID_LEVEL_CAMP (mission/battle/define.lua:201):
//
//	[1] = { {181, 184}, {257, 260}, {282, 283} }   -- sơ cấp (Dương Châu)
//	[2] = { {182, 185}, {258, 261} }               -- trung cấp (Phượng Tường)
//	[3] = { {183, 186}, {259, 262} }               -- cao cấp (Tương Dương)
//
// Mỗi cặp là {Tống, Kim}. Bảng này là CẤU HÌNH TĨNH nạp trên mọi GameServer —
// đó chính là lý do đường truyền tống phù báo danh được từ bất kỳ GS nào, trong
// khi mọi đường phải hỏi Battle.tbMissions thì không.
//
// Bot chỉ cần biết "map này có phải điểm báo danh không" nên giữ dạng tập hợp
// phẳng, không cần tra theo bậc/phe: phe do server chốt lại trong
// Battle:EnterRegistPlace bằng ResolveTongKimCamp, và bậc do Battle:GetJoinLevel
// tính từ cấp nhân vật.
//
// Đối chiếu với log 02/09/2026: các lượt chuyển thật quan sát được là 108→185
// (41 lượt) và 108→182 (17 lượt), rồi 185→1638 và 182→1638 — đúng cặp bậc 2.
var tongKimSignupMaps = map[int32]struct{}{
	181: {}, 184: {}, 257: {}, 260: {}, 282: {}, 283: {},
	182: {}, 185: {}, 258: {}, 261: {},
	183: {}, 186: {}, 259: {}, 262: {},
}

// tongKimOnSignupMap cho biết nhân vật đã đứng ở điểm báo danh chưa.
//
// Đây là thứ phân biệt hai nghĩa của cùng một câu trả lời WINDOW_CLOSED:
// đứng sai GS (phải đi) với đứng đúng chỗ mà chưa tới giờ (phải chờ).
func (controller *TongKimController) tongKimOnSignupMap() bool {
	if controller == nil || controller.bot == nil || controller.bot.world == nil {
		return false
	}
	_, found := tongKimSignupMaps[controller.bot.world.MapTemplateID()]
	return found
}

const (
	tongKimCampSong uint8 = 1
	tongKimCampJin  uint8 = 2
	// [FIX_TK_RANDOM_SIDE 2026-09-09] Hai khóa hình học tương ứng map index
	// 1/3 trong dữ liệu cổng, KHÔNG tương ứng cố định Tống/Kim.
	tongKimSideNorth uint8 = 1
	tongKimSideSouth uint8 = 2
)

// [FIX_TK_RANDOM_SIDE 2026-09-09] mission.lua bốc thăm hướng mỗi trận.
// Quan sát phía xuất hiện, không suy từ enum PK và không đổi theo vị trí khi
// đã sang doanh địch. DB khóa bằng native RunID/Epoch, không bằng revision lịch.
func (controller *TongKimController) battlefieldSide() uint8 {
	if controller == nil || controller.bot == nil || controller.bot.world == nil {
		return 0
	}
	window := controller.window
	if window.OccurrenceID == "" || window.ReserveAt.IsZero() {
		return 0
	}
	day := window.ReserveAt.Format("2006-01-02")
	if store := gameStateStore(); store != nil && controller.bot.loginSeq.hydratedDay != day {
		// Đường refresh activity chạy trước hydrate: không ghi đè Extra bằng
		// cache rỗng ở nhịp đầu. Login sequence sẽ nạp và mở ở nhịp kế.
		return 0
	}
	callback := controller.callback
	if controller.hasReply && callback.Occurrence == window.OccurrenceID &&
		callback.RunID != "" && callback.Epoch != 0 {
		if controller.movementSideRun != "" &&
			(controller.movementSideRun != callback.RunID || controller.movementSideEpoch != callback.Epoch) {
			controller.movementSide = 0
			controller.movementSideSource = ""
			controller.movementSidePersistedKey = ""
			controller.rearCampSince = time.Time{}
			controller.tongKimResetLaneProgress()
		}
		controller.movementSideRun = callback.RunID
		controller.movementSideEpoch = callback.Epoch
	}
	key := ""
	if controller.movementSideRun != "" {
		key = fmt.Sprintf("tongkim.movement_side.%s.%d", controller.movementSideRun, controller.movementSideEpoch)
	}
	if controller.movementSide == 0 && key != "" {
		if store := gameStateStore(); store != nil {
			value := store.DailyState(controller.bot.role, day).Extra[key]
			if value == int32(tongKimSideNorth) || value == int32(tongKimSideSouth) {
				controller.movementSide = uint8(value)
				controller.movementSideSource = "db_native_run"
				controller.movementSidePersistedKey = key
			}
		}
	}
	if controller.movementSide == 0 && controller.bot.world.MapTemplateID() == tongKimBattleMapID {
		self, known := controller.bot.world.Self()
		if !known || self.PositionRevision == 0 {
			return 0
		}
		position := mapdata.Point{X: self.Position.X, Y: self.Position.Y}
		reached, clockKnown := controller.nativeBattleClockState(time.Now())
		for _, side := range []uint8{tongKimSideNorth, tongKimSideSouth} {
			rear, found := tongKimNearestCell(tongKimRearCamp[side], position)
			if found && mapdata.Distance(position, rear) <= tongKimCampRadiusMPS &&
				tongKimInRearCamp(side, position) {
				controller.movementSide = side
				controller.movementSideSource = "rear_spawn"
				break
			}
			// Trước giờ mở trận, Đại Doanh đang đứng mới chắc là của mình.
			if clockKnown && !reached {
				main, found := tongKimNearestCell(tongKimMainCamp[side], position)
				if found && mapdata.Distance(position, main) <= tongKimCampRadiusMPS {
					controller.movementSide = side
					controller.movementSideSource = "main_before_start"
					break
				}
			}
		}
	}
	if controller.movementSide != 0 && key != "" && controller.movementSidePersistedKey != key {
		gameStateSetDailyExtra(controller.bot.role, day, key, int32(controller.movementSide))
		controller.movementSidePersistedKey = key
	}
	return controller.movementSide
}

// tongKimDeathWaitSeconds là số giây phải nghỉ ở Hậu Doanh trước khi cổng ra
// Đại Doanh chịu mở.
//
// Battle.TIME_DEATHWAIT = 5 (mission/battle/define.lua). tbCampBase:_BaseToOuter
// tính nRemainTime = TIME_DEATHWAIT - (GetTime() - nBackTime); còn dương thì nó
// trả về hộp thoại "Hãy nghỉ ngơi %d giây, trước khi ra trận giết giặc" — đúng
// cái dialog vận hành mô tả ở mục 17. Tới cổng sớm hơn mốc này không hỏng gì,
// chỉ tốn một lượt và một hộp thoại, nên bot chờ đủ rồi mới đi.
const tongKimDeathWaitSeconds = 5

// [FIX_TK_ENGAGE_ANY_ENEMY 2026-09-08] tongKimPriorityNpcTemplates và
// tongKimPriorityNpc ĐÃ XOÁ.
//
// Bảng đó lọc mục tiêu dừng-đánh xuống còn Đại Tướng (2513/2519) và Nguyên Soái
// (2514/2520), lấy lý do từ marshal.lua: RANKID_DAJIANG = 200,
// RANKID_YUANSHUAI = 500, còn sĩ tốt/hiệu uý/thống lĩnh/phó tướng không có dòng
// điểm nào. Vận hành đã bỏ luật đó ngày 08/09/2026: "vừa đi vừa dò địch, có là
// đánh luôn, không cần tới toạ độ cần đến, đánh hết địch xong mới tiến tiếp".
//
// Ghi lại ở đây để phiên sau không dựng lại bảng lọc rồi tưởng là tối ưu — nếu
// cần quay về lối cũ thì đó là một QUYẾT ĐỊNH VẬN HÀNH, không phải một bản vá.

// tongKimRearCamp là các điểm xuất hiện ở Hậu Doanh (houying%d.txt).
var tongKimRearCamp = map[uint8][]mapdata.Cell{
	tongKimSideNorth: {{X: 2020, Y: 2715}, {X: 2021, Y: 2732}, {X: 2032, Y: 2717}, {X: 2035, Y: 2732}},
	tongKimSideSouth: {{X: 1577, Y: 3176}, {X: 1579, Y: 3197}, {X: 1594, Y: 3175}, {X: 1593, Y: 3197}},
}

// tongKimMainCamp là các điểm xuất hiện ở Đại Doanh (daying%d.txt). Đây là nơi
// server đặt nhân vật xuống SAU khi cổng Hậu Doanh sang Đại Doanh mở, nên bot
// dùng chúng để biết mình đã ra tới nơi.
var tongKimMainCamp = map[uint8][]mapdata.Cell{
	tongKimSideNorth: {
		{X: 1922, Y: 2800}, {X: 1933, Y: 2828}, {X: 1941, Y: 2784}, {X: 1950, Y: 2837},
		{X: 1960, Y: 2778}, {X: 1980, Y: 2805}, {X: 1968, Y: 2829},
	},
	tongKimSideSouth: {
		{X: 1636, Y: 3093}, {X: 1642, Y: 3114}, {X: 1655, Y: 3077}, {X: 1660, Y: 3132},
		{X: 1679, Y: 3077}, {X: 1682, Y: 3119}, {X: 1696, Y: 3096},
	},
}

// tongKimGateTrap là Ô TRAP của cổng Hậu Doanh sang Đại Doanh — thứ nhân vật
// phải THẬT SỰ GIẪM LÊN thì server mới dịch chuyển nó ra.
//
// Nguồn: setting\map\map_info\zhanchang_pingyuan_fengxiang	rap\houying1_daying1.txt
// (phe Tống) và houying3_daying3.txt (phe Kim). File ghi bằng MPS, đây là toạ độ
// Ô (MPS/32). Tên trap khớp với wldh_battle_trap.lua: ["houying%d_daying%d"] =
// "BaseToOuter1" -> tbCampBase:OnTrap_BaseToOuter1.
//
// VÌ SAO PHẢI CÓ BẢNG NÀY: bản trước nhắm thẳng vào cụm điểm Đại Doanh và trông
// chờ đường đi "cắt qua" trap. Với phe Tống thì tình cờ đúng, với phe Kim thì
// KHÔNG. Kiểm bằng số: từ điểm hồi sinh Kim (1577,3176) tới điểm Đại Doanh gần
// nhất (1642,3114), đoạn thẳng đi qua y=3166 ở x=1587 — trong khi dải trap Kim
// nằm ở x=1605..1611, y=3163..3170. Lệch 18 ô, không bao giờ chạm. Nhân vật đi
// hết đường tới sát tường Đại Doanh, không qua được, mover báo tới nơi rồi lại
// bị đẩy về — đúng hiện tượng "bot không ra được khỏi hậu doanh, cứ chạy quanh
// khu vực ra".
//
// Nhắm vào trap thì không còn phụ thuộc vào hình dạng đường đi nữa: đích ĐÚNG LÀ
// ô phải giẫm.
var tongKimGateTrap = map[uint8][]mapdata.Cell{
	tongKimSideNorth: {
		{X: 2001, Y: 2741}, {X: 2002, Y: 2741}, {X: 2003, Y: 2741}, {X: 2002, Y: 2740},
		{X: 2003, Y: 2740}, {X: 2004, Y: 2741}, {X: 2004, Y: 2742}, {X: 2004, Y: 2743},
		{X: 2005, Y: 2742}, {X: 2005, Y: 2743}, {X: 2005, Y: 2744}, {X: 2005, Y: 2745},
		{X: 2006, Y: 2744}, {X: 2006, Y: 2745}, {X: 2005, Y: 2746}, {X: 2005, Y: 2747},
		{X: 2006, Y: 2746}, {X: 2006, Y: 2747}, {X: 2006, Y: 2748}, {X: 2007, Y: 2747},
		{X: 2007, Y: 2748}, {X: 2007, Y: 2749}, {X: 2007, Y: 2750}, {X: 2008, Y: 2749},
		{X: 2008, Y: 2750}, {X: 2008, Y: 2751}, {X: 2009, Y: 2751}, {X: 2010, Y: 2750},
		{X: 2010, Y: 2751}, {X: 2011, Y: 2750},
	},
	tongKimSideSouth: {
		{X: 1605, Y: 3163}, {X: 1605, Y: 3164}, {X: 1605, Y: 3165}, {X: 1606, Y: 3164},
		{X: 1606, Y: 3165}, {X: 1606, Y: 3166}, {X: 1607, Y: 3165}, {X: 1607, Y: 3166},
		{X: 1607, Y: 3167}, {X: 1608, Y: 3166}, {X: 1608, Y: 3167}, {X: 1608, Y: 3168},
		{X: 1609, Y: 3167}, {X: 1609, Y: 3168}, {X: 1609, Y: 3169}, {X: 1610, Y: 3168},
		{X: 1610, Y: 3169}, {X: 1610, Y: 3170}, {X: 1611, Y: 3169}, {X: 1611, Y: 3170},
	},
}

// tongKimLane là một cánh quân: tên để đọc log, tỉ lệ quân số, và chuỗi điểm
// phải đi qua.
type tongKimLane struct {
	Name string
	// Weight là phần quân số của cánh này, tính theo đơn vị 25%.
	Weight    int
	Waypoints []mapdata.Cell
}

// tongKimLanes là ba cánh quân của mỗi phe, theo đúng thứ tự vận hành cung cấp.
//
// [FIX_TK_LANE_EVEN 2026-09-04] BA CÁNH CHIA ĐỀU, KHÔNG CÒN DỒN CỬA GIỮA.
//
// Bản trước đặt Weight 1/2/1 (25% / 50% / 25%). Đo trên log 04/09/2026, cửa sổ
// trận 21:00-21:03, đếm theo char_id RIÊNG BIỆT:
//
//	camp=1 (Tống)  cua_chinh 77   ngach_1 36   ngach_2 36
//	camp=2 (Kim)   cua_chinh 76   ngach_1 36   ngach_2 36
//
// Tức cửa giữa gánh 52% quân còn mỗi cánh 24% — đúng con số mà tỉ lệ 1/2/1 sinh
// ra, và đúng hiện tượng vận hành báo: "đi có 1 cổng giữa, 2 cánh lọt không ai
// đi". (Bảng trên cũng cho thấy chỉ số cánh KHÔNG lệch giữa hai phe: bản sửa
// FIX_TK_LANE_ALIAS bên dưới đã gỡ xong lỗi mỗi phe mất một cánh.)
//
// Dồn nửa quân vào một cửa còn kéo theo hai cái giá đo được: cùng một cụm điểm
// đến nên nhân vật đứng chồng nhau (CLAUDE.md §6.11), và 77 người cùng đi một
// hành lang thì hàng đợi di chuyển 16 ô của server phải xếp lốp — trong khi hai
// cánh trống.
//
// Tổng Weight của mỗi phe nay là 3, tức 1/3 mỗi cánh.
var tongKimLanes = map[uint8][]tongKimLane{
	tongKimSideNorth: {
		{Name: "ngach_1", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1920, Y: 2774}, {X: 1858, Y: 2785}, {X: 1812, Y: 2834}, {X: 1813, Y: 2908},
			{X: 1793, Y: 2941}, {X: 1744, Y: 2939}, {X: 1697, Y: 2959}, {X: 1664, Y: 2991},
			{X: 1631, Y: 3056}, {X: 1662, Y: 3096},
		}},
		{Name: "cua_chinh", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1907, Y: 2852}, {X: 1873, Y: 2880}, {X: 1843, Y: 2923}, {X: 1808, Y: 2953},
			{X: 1777, Y: 2983}, {X: 1737, Y: 3023}, {X: 1714, Y: 3054}, {X: 1691, Y: 3078},
			{X: 1662, Y: 3096},
		}},
		{Name: "ngach_2", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1985, Y: 2853}, {X: 1950, Y: 2929}, {X: 1895, Y: 2974}, {X: 1853, Y: 2959},
			{X: 1824, Y: 2975}, {X: 1830, Y: 2972}, {X: 1812, Y: 3013}, {X: 1795, Y: 3062},
			{X: 1761, Y: 3114}, {X: 1700, Y: 3135}, {X: 1662, Y: 3096},
		}},
	},
	tongKimSideSouth: {
		{Name: "ngach_1", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1632, Y: 3051}, {X: 1655, Y: 2999}, {X: 1691, Y: 2964}, {X: 1744, Y: 2939},
			{X: 1782, Y: 2950}, {X: 1812, Y: 2915}, {X: 1800, Y: 2849}, {X: 1838, Y: 2803},
			{X: 1873, Y: 2765}, {X: 1913, Y: 2775}, {X: 1950, Y: 2803},
		}},
		{Name: "cua_chinh", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1700, Y: 3069}, {X: 1724, Y: 3041}, {X: 1751, Y: 3013}, {X: 1789, Y: 2971},
			{X: 1819, Y: 2940}, {X: 1850, Y: 2912}, {X: 1884, Y: 2877}, {X: 1915, Y: 2845},
			{X: 1946, Y: 2807},
		}},
		{Name: "ngach_2", Weight: 1, Waypoints: []mapdata.Cell{
			{X: 1700, Y: 3136}, {X: 1740, Y: 3129}, {X: 1775, Y: 3093}, {X: 1819, Y: 3031},
			{X: 1824, Y: 2975}, {X: 1857, Y: 2954}, {X: 1901, Y: 2967}, {X: 1939, Y: 2936},
			{X: 1972, Y: 2895}, {X: 1987, Y: 2853}, {X: 1954, Y: 2807},
		}},
	},
}

// tongKimLaneForTeam chia các PT vào ba cánh quân theo tỉ lệ 25/50/25.
//
// Chia theo SỐ HIỆU PT chứ không theo nhân vật, và đó là điều kiện bắt buộc chứ
// không phải lựa chọn cho gọn: tbCampBase:_BaseToOuter từ chối mở cổng Hậu Doanh
// khi người bấm không có tổ đội ("BẠN PHẢI CÓ TỔ ĐỘI ĐỂ RA KHỎI ĐẠI DOANH"), nên
// xé một PT ra hai cánh là tự chặn chính mình ở cổng.
//
// Vành 4 cho ra đúng 1/4, 2/4, 1/4 và ổn định qua mọi lần đăng nhập lại vì nó
// chỉ phụ thuộc số hiệu PT.
func tongKimLaneForTeam(side uint8, teamNumber uint16) (tongKimLane, bool) {
	lanes := tongKimLanes[side]
	if len(lanes) == 0 {
		return tongKimLane{}, false
	}
	total := 0
	for _, lane := range lanes {
		total += lane.Weight
	}
	if total <= 0 {
		return tongKimLane{}, false
	}
	// [FIX_TK_LANE_ALIAS 2026-09-03] CHIA CÁNH THEO THỨ TỰ PT TRONG PHE, KHÔNG
	// THEO SỐ HIỆU PT TOÀN CỤC.
	//
	// Phe được quyết định hoàn toàn bởi chẵn/lẻ số hiệu PT. Đếm trên chính
	// catalog data_account.txt (300 vai đang chạy):
	//
	//	Nhóm%4=0 -> Kim   72 vai      Nhóm%4=1 -> Tống  78 vai
	//	Nhóm%4=2 -> Kim   77 vai      Nhóm%4=3 -> Tống  72 vai
	//
	// (Trọng số hồi đó là 1+2+1 = 4; nay là 1+1+1 = 3, xem FIX_TK_LANE_EVEN.
	// Lỗi dưới đây không phụ thuộc con số tổng, nên ghi lại nguyên văn số đo.)
	// Tổng trọng số ba cánh là 4 (1+2+1). Lấy teamNumber%4 nghĩa là phe Tống —
	// toàn số lẻ — chỉ chạm được slot 1 và 3, còn phe Kim — toàn số chẵn — chỉ
	// chạm slot 0 và 2. MỖI PHE MẤT ĐÚNG MỘT CÁNH, vĩnh viễn, không phụ thuộc
	// quy mô lô. Đo trên log 03/09/2026, 16.088 dòng TONG_KIM_LANE_ADVANCE:
	// Tống có cua_chinh 4.606 + ngach_2 3.322 và ngach_1 ĐÚNG 0 lần; Kim có
	// cua_chinh 4.169 + ngach_1 3.991 và ngach_2 ĐÚNG 0 lần.
	//
	// Chia cho 2 trước là gỡ đúng chu kỳ gây trùng: các PT cùng một phe có số
	// hiệu 1,3,5,7... nên teamNumber/2 chạy 0,1,2,3... liên tục và quét đủ mọi
	// slot. Với vành 3 hiện tại nó cho đúng 1/3 mỗi cánh, và nó vẫn phải giữ
	// nguyên: bỏ phép chia đi thì phe toàn số chẵn và phe toàn số lẻ lại rơi
	// vào hai tập slot khác nhau ngay khi tổng trọng số quay về số chẵn.
	slot := int(teamNumber/2) % total
	for _, lane := range lanes {
		if slot < lane.Weight {
			return lane, true
		}
		slot -= lane.Weight
	}
	return lanes[len(lanes)-1], true
}

// tongKimNearestCell trả điểm gần nhất trong một danh sách ô, tính bằng MPS.
func tongKimNearestCell(cells []mapdata.Cell, from mapdata.Point) (mapdata.Point, bool) {
	best := mapdata.Point{}
	found := false
	bestDistance := 0.0
	for _, cell := range cells {
		candidate := mapdata.CellCenter(cell)
		distance := mapdata.Distance(from, candidate)
		if !found || distance < bestDistance {
			best, bestDistance, found = candidate, distance, true
		}
	}
	return best, found
}

// tongKimCampRadiusMPS là vành nhận biết doanh trại.
//
// Đo bằng khoảng cách tới cụm điểm doanh trại chứ không bằng một cờ trạng thái:
// server dịch chuyển nhân vật tới một trong các điểm đó, và bot KHÔNG nhận được
// sự kiện nào nói "bạn vừa qua cổng". Vành rộng một region để nhân vật đã đi vài
// bước khỏi điểm rơi vẫn được tính là còn trong doanh.
const tongKimCampRadiusMPS = 1024.0

// tongKimInRearCamp cho biết nhân vật CÒN Ở TRONG Hậu Doanh, tức chưa qua cổng.
//
// KHÔNG hỏi bằng vành quanh điểm rơi. Hậu Doanh là một khu có tường, rộng hơn
// vành 1024 MPS (32 ô) rất nhiều: riêng cụm ô trap của cổng đã nằm cách điểm
// rơi 25–35 ô. Một nhân vật đi vài bước khỏi điểm rơi là rơi ra ngoài vành, bị
// coi là "đã ra khỏi Hậu Doanh", và nhánh tuyến tiến quân nhận việc — nó dựng
// một đường 5 chặng xuyên qua tường tới waypoint giữa bản đồ.
//
// Đo trên log 31/08/2026: nhân vật ở (2026,2764) — cách điểm rơi Hậu Doanh gần
// nhất 33,2 ô, tức vừa quá vành — nhận đích (1632,3051) với 5 chặng, rồi 2.936
// dòng MOVE_STUCK và 295 dòng MOVE_DIRECT "pingyuanzhanchang: không có ô đi
// được quanh điểm xuất phát", với ĐÚNG 0 dòng MOVE_ARRIVED trên map 1638. Đó
// chính là "bot không ra được khỏi hậu doanh, cứ chạy quanh khu vực ra".
//
// Hỏi đúng: nhân vật ở GẦN CỤM HẬU DOANH HƠN hay gần CỤM ĐẠI DOANH HƠN. Hai cụm
// nằm hai bên cổng, nên đây chính là câu "đã qua cổng chưa" mà không cần một
// hằng số vành nào — và server thì không gửi sự kiện nào báo đã qua cổng.
//
// Kiểm lại bằng chính các toạ độ trong log: (2026,2764) cách Hậu Doanh 33,2 ô
// và cách Đại Doanh 61,6 ô -> còn trong Hậu Doanh, đúng. Một nhân vật vừa được
// cổng thả xuống điểm Đại Doanh có khoảng cách 0 tới cụm Đại Doanh -> đã ra,
// đúng. Một nhân vật đang ở giữa tuyến tiến quân luôn gần Đại Doanh hơn.
func tongKimInRearCamp(side uint8, position mapdata.Point) bool {
	rear, rearFound := tongKimNearestCell(tongKimRearCamp[side], position)
	if !rearFound {
		return false
	}
	main, mainFound := tongKimNearestCell(tongKimMainCamp[side], position)
	if !mainFound {
		return true
	}
	return mapdata.Distance(position, rear) < mapdata.Distance(position, main)
}

// tongKimLaneEntry chọn điểm tiếp theo trên tuyến tiến quân, ĐI TỚI CHỨ KHÔNG
// QUAY LẠI.
//
// progress là số điểm đã check-in. Mọi điểm mà nhân vật đang đứng trong vành
// được check-in ngay tại đây rồi tiến sang điểm kế; hàm không bao giờ trả về
// một chỉ số nhỏ hơn progress đầu vào.
//
// VÌ SAO PHẢI CÓ TRẠNG THÁI. Không thể suy ra "đã tới đâu" từ mỗi vị trí hiện
// tại: khoảng cách chỉ nói nhân vật ĐANG ở đâu, không nói nó ĐÃ QUA những đâu.
// Đứng ở điểm 1 thì điểm 0 cũng xa y như điểm 2, nên phép quét từ đầu tuyến
// luôn bắt lại điểm 0 và sinh vòng qua lại giữa hai điểm đầu. Xem
// TongKimController.laneProgress để biết số đo của lượt 03/09/2026.
//
// Trả về (điểm kế, chỉ số của nó, còn điểm để đi). Hết tuyến thì trả false, và
// chỉ số trả về bằng số điểm của tuyến để nơi gọi ghi lại tiến độ cuối.
// step là +1 khi đang tiến về doanh địch, -1 khi đang rà ngược về nhà.
func tongKimLaneEntry(lane tongKimLane, position mapdata.Point,
	reachedRadiusMPS float64, progress, step int) (mapdata.Point, int, bool) {

	if step == 0 {
		step = 1
	}
	for progress >= 0 && progress < len(lane.Waypoints) {
		candidate := mapdata.CellCenter(lane.Waypoints[progress])
		if mapdata.Distance(position, candidate) > reachedRadiusMPS {
			return candidate, progress, true
		}
		progress += step
	}
	return mapdata.Point{}, progress, false
}

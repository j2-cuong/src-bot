package botbehavior

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/gamestate"
)

// gameStateStore giữ Store của gamestate cho cả tiến trình. Nil nghĩa là
// chưa mở/không dùng: mọi hàm trong file này đều chịu nil để bot chạy như cũ
// khi không có DB (chất lượng thấp hơn: state mất khi restart, nhưng không vỡ).
var gameStatePointer atomic.Pointer[gamestate.Store]

// SetGameStateStore cắm store MySQL cho toàn bộ botbehavior. Gọi MỘT LẦN từ
// loginprobe sau khi Open thành công.
func SetGameStateStore(store *gamestate.Store) {
	gameStatePointer.Store(store)
}

// gameStateStore trả về store đang cắm (nil nếu không có).
func gameStateStore() *gamestate.Store {
	return gameStatePointer.Load()
}

// gameStateDayFunc là provider key NGÀY SERVER cấp tiến trình ("2006-01-02").
// Các controller không cầm *Bot (craft/forge/repair) vẫn cần key ngày để ghi
// state_daily; provider này được bot đầu tiên login cắm vào — cả fleet cùng
// một server nên cùng một ranh giới ngày.
var gameStateDayFunc atomic.Pointer[func(time.Time) string]

// gameStateSetDayProvider cắm provider từ một bot đã có server clock.
func gameStateSetDayProvider(b *Bot) {
	if b == nil || b.serverClock == nil {
		return
	}
	closure := func(now time.Time) string { return b.gameStateDay(now) }
	gameStateDayFunc.Store(&closure)
}

// gameStateServerDay trả về key ngày server ("2006-01-02"), rỗng nếu clock
// chưa đủ tin. Người gọi phải chịu chuỗi rỗng = bỏ qua ghi DB.
func gameStateServerDay(now time.Time) string {
	if provider := gameStateDayFunc.Load(); provider != nil {
		return (*provider)(now)
	}
	return ""
}

// Các kind của hàng rào started/pending trong pending_op. Trước khi gửi hành
// động vào game cho một state KHÔNG được lặp, BeginOp phải commit PENDING;
// khi game server ACK (bằng chứng packet) mới CompleteOp.
const (
	gameStateFenceFaction   = "perm.faction"
	gameStateFenceSignet    = "perm.signet"
	gameStateFenceGear      = "perm.gear"
	gameStateFenceHorse     = "perm.horse"
	gameStateFenceKinCreate = "perm.kin_create"
	gameStateFenceTongJoin  = "perm.tong_join"
)

// gameStateFence dedup key của một kind cho role (payload trống = một op duy
// nhất cho kind đó; state một lần không cần phân biệt giá trị).
func gameStateFence(role, kind string) string {
	return role + ":" + kind
}

// gameStateBeginFence ghi hàng rào PENDING (đồng bộ) trước khi bot gửi hành
// động tương ứng. Trả về false nếu chưa có store hoặc ghi lỗi — người gọi
// BỎ QUA lượt này, không gửi lệnh game khi chưa có hàng rào.
func (b *Bot) gameStateBeginFence(kind string) bool {
	return gameStateBeginFenceRole(b.role, kind)
}

// gameStateBeginFenceRole là bản role-based của fence begin, dùng được từ nơi
// không cầm *Bot (Onboarder, Organizer). Ghi lỗi trả false; best-effort caller
// chỉ log, caller bắt buộc hàng rào thì phải bỏ lượt gửi.
func gameStateBeginFenceRole(role, kind string) bool {
	ok, _ := gameStateBeginFenceRoleDetailed(role, kind)
	return ok
}

// gameStateBeginFenceRoleDetailed dựng hàng rào và nói rõ VÌ SAO thất bại.
//
// [FIX_FENCE_LIVENESS 2026-09-06] Trả thêm `recordBlocked`:
//   - true  → DB đã có bản ghi fence (COMPLETED, hoặc PENDING sót của lần chạy
//     trước). Đây KHÔNG phải lỗi hạ tầng. Caller nào chỉ tới được đây nhờ bằng
//     chứng server (snapshot nói bước đó chưa xong) thì được đi tiếp — nếu
//     không, một bản ghi cũ sẽ khóa cứng FSM vĩnh viễn.
//   - false → không có store, hoặc MySQL đang lỗi. Caller bắt buộc hàng rào
//     phải bỏ lượt gửi và thử lại nhịp sau.
func gameStateBeginFenceRoleDetailed(role, kind string) (ok bool, recordBlocked bool) {
	store := gameStateStore()
	if store == nil || role == "" {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := store.BeginOp(ctx, role, kind, "")
	if err == nil {
		return true, false
	}
	return false, gamestate.OpBlockedByRecord(err)
}

// gameStateCompleteFence đánh dấu hàng rào đã ACK thành công (nền).
func (b *Bot) gameStateCompleteFence(kind string) {
	gameStateCompleteFenceRole(b.role, kind)
}

// gameStateCompleteFenceRole là bản role-based của fence completion, dùng được
// từ nơi không cầm *Bot (Onboarder, controller...).
func gameStateCompleteFenceRole(role, kind string) {
	store := gameStateStore()
	if store == nil || role == "" {
		return
	}
	store.CompleteOp(gameStateFence(role, kind))
}

// gameStateFencePending báo hàng rào của kind có đang chờ đối soát không.
func (b *Bot) gameStateFencePending(kind string) bool {
	store := gameStateStore()
	if store == nil || b.role == "" {
		return false
	}
	want := gameStateFence(b.role, kind)
	for _, record := range store.PendingOps() {
		if record.DedupKey == want {
			return true
		}
	}
	return false
}

// gameStateMarkPermanent đặt một cột state vĩnh viễn (tên cột từ
// gamestate.PermanentColumnNames).
func gameStateMarkPermanent(role, column string) {
	if store := gameStateStore(); store != nil {
		store.MarkPermanent(role, column)
	}
}

// gameStateNormalizeDay đưa mọi key ngày về chuẩn "2006-01-02". Bộ nhớ daily
// cũ dùng "20060102" (serverDay của boon/youlong) còn b.gameStateDay dùng
// "2006-01-02" — MySQL hiểu cả hai là cùng một DATE, nhưng RAM cache dùng chuỗi
// làm key nên phải chuẩn hóa một lần duy nhất tại biên giới botbehavior.
func gameStateNormalizeDay(day string) string {
	day = strings.TrimSpace(day)
	if len(day) == 8 {
		if parsed, err := time.Parse("20060102", day); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return day
}

// gameStateMarkDailyDone đặt cột daily = 1 (chỉ gọi SAU KHI hành động xong).
func gameStateMarkDailyDone(role, day, column string) {
	if store := gameStateStore(); store != nil && day != "" {
		store.MarkDailyDone(role, gameStateNormalizeDay(day), column)
	}
}

// gameStateSetDailyCounter đặt giá trị tuyệt đối một cột daily (idempotent).
func gameStateSetDailyCounter(role, day, column string, value int32) {
	if store := gameStateStore(); store != nil && day != "" {
		store.SetDailyCounter(role, gameStateNormalizeDay(day), column, value)
	}
}

// gameStateSetDailyExtra lưu key daily tự do ngoài các cột đặt tên.
func gameStateSetDailyExtra(role, day, key string, value int32) {
	if store := gameStateStore(); store != nil && day != "" && key != "" {
		store.SetDailyExtra(role, gameStateNormalizeDay(day), key, value)
	}
}

// gameStateMarkMonthly ghi dấu vật phẩm theo tháng (trận pháp, phi phong,
// ngọc trúc mai hoa) với thời hạn 30 ngày.
func gameStateMarkMonthly(role, item string, at time.Time, validity time.Duration) {
	if store := gameStateStore(); store != nil {
		store.MarkMonthly(role, item, at, validity)
	}
}

// gameStateMarkHourly cập nhật dấu vết theo giờ.
func gameStateMarkHourly(role, column string, at time.Time) {
	if store := gameStateStore(); store != nil {
		store.MarkHourly(role, column, at)
	}
}

// gameStateMonthlyValid báo vật phẩm theo tháng còn hạn hay không.
func gameStateMonthlyValid(role, item string, now time.Time) bool {
	if store := gameStateStore(); store != nil {
		return store.MonthlyValid(role, item, now)
	}
	return false
}

// gameStateDailyColumnForKey map key của dailyRoleMemory (bộ nhớ trong cũ)
// sang cột đặt tên trong state_daily. Key không map → cột extra JSON.
var gameStateDailyKeyColumns = map[string]string{
	"youlong.credited": "youlong_done",
	"boon.blessing":    "blessing_done",
}

// gameStateDay sinh key ngày "2006-01-02" theo GIỜ SERVER (không phải giờ máy)
// để khớp ranh giới ngày mà các controller đang dùng ("20060102").
func (b *Bot) gameStateDay(now time.Time) string {
	if b.serverClock == nil {
		return ""
	}
	snapshot := b.serverClock.Snapshot(now)
	if !snapshot.Known || snapshot.ServerTime.IsZero() || snapshot.Stale || snapshot.Unstable {
		return ""
	}
	return snapshot.ServerTime.Format("2006-01-02")
}

// gameStatePersistDailyValue là hook được daily_memory gọi sau mỗi lần bộ nhớ
// daily thay đổi: mirror sang DB (cột đặt tên nếu map được, extra nếu không).
//
// [FIX_DAILY_DAY_FORMAT 2026-09-05] bộ nhớ daily của controller dùng day
// "20060102" trong khi cache DB của store dùng "2006-01-02" — không chuẩn hóa
// ở đây thì RAM cache bị HAI entry cho cùng một ngày (hydration/mark dùng
// chuẩn dài, persist dùng chuẩn ngắn) và mọi đọc DailyState(role, dbDay) sau
// hydrate sẽ không thấy counter vừa ghi.
func gameStatePersistDailyValue(role, key, day string, value int32) {
	if store := gameStateStore(); store != nil && day != "" && key != "" {
		day = gameStateNormalizeDay(day)
		if column, mapped := gameStateDailyKeyColumns[key]; mapped && column != "" {
			if column == "blessing_done" {
				// [FIX_DAILY_BLESSING_PERSIST 2026-09-05] Chúc phúc là cờ,
				// không phải bộ đếm; SetDailyCounter trước đây âm thầm bỏ qua
				// cột này vì whitelist số chỉ có youlong/counter.
				if value > 0 {
					store.MarkDailyDone(role, day, column)
				}
			} else {
				store.SetDailyCounter(role, day, column, value)
			}
			return
		}
		store.SetDailyExtra(role, day, key, value)
	}
}

// gameStateHydrateDaily nạp tiến độ NGÀY của role từ DB vào bộ nhớ daily trong
// tiến trình. Gọi đúng một lần ở lượt login đầu tiên trong ngày của role, để
// restart tiến trình không làm lặp lại việc đã làm hôm nay.
//
// CHÚ Ý HAI ĐỊNH DẠNG NGÀY: DB/RAM cache của store dùng "2006-01-02", còn bộ
// nhớ daily của các controller (boon/youlong) dùng "20060102". Hydrate phải
// ghi vào bộ nhớ controller với ĐÚNG định dạng mà chúng sẽ truy vấn, nếu không
// giá trị nạp về không bao giờ được nhìn thấy.
// gameStateHydrateDaily tra ve true chi khi doc DB thanh cong. Neu MySQL tam
// thoi loi, caller phai giu nguyen moc chua hydrate de thu lai o Tick sau.
// [FIX_GAMESTATE_HYDRATE_RETRY 2026-09-05]
func gameStateHydrateDaily(role, day string) bool {
	store := gameStateStore()
	if store == nil || role == "" || day == "" {
		return false
	}
	dbDay := gameStateNormalizeDay(day)
	memDay := compactDay(dbDay)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := store.HydrateRole(ctx, role, dbDay); err != nil {
		return false
	}
	state := store.DailyState(role, dbDay)
	if state.YoulongDone > 0 && recallDailyRoleValue(role, "youlong.credited", memDay) == 0 {
		addDailyRoleValueNoPersist(role, "youlong.credited", memDay, state.YoulongDone)
	}
	if state.BlessingDone && !dailyRoleDone(role, "boon.blessing", memDay) {
		addDailyRoleValueNoPersist(role, "boon.blessing", memDay, 1)
	}
	for key, value := range state.Extra {
		if recallDailyRoleValue(role, key, memDay) == 0 && value != 0 {
			addDailyRoleValueNoPersist(role, key, memDay, value)
		}
	}
	return true
}

// compactDay đổi "2006-01-02" → "20060102" (định dạng mà serverDay của các
// controller đang dùng làm key bộ nhớ daily).
func compactDay(day string) string {
	if len(day) == 10 {
		return day[:4] + day[5:7] + day[8:10]
	}
	return day
}

// gameStateHourlyMaintenanceDue báo việc theo giờ (3 tiếng/lần, không chạy
// trong cửa sổ sự kiện) đã đến hạn chưa. Cột: gamestate hourlyColumns.
func (b *Bot) gameStateHourlyMaintenanceDue(column string, now time.Time,
	minimumInterval time.Duration) bool {
	if b == nil {
		return false
	}
	// [FIX_HOURLY_EVENT_GATE 2026-09-06] Event gate phải được ưu tiên ngay cả
	// khi store chưa mở; nếu return true theo chế độ không DB trước,
	// maintenance vẫn chen vào lane sự kiện.
	// [FIX_INFO_EVENT_SELF_LOCK 2026-09-08] Vai chưa xong info được miễn sự
	// kiện và phải hoàn tất lượt kiểm túi đầu tiên, nếu không chính lịch chung
	// khóa chuỗi cường hóa của vai chưa được nhận vào sự kiện.
	//
	// [FIX_INVENTORY_MARK_NEVER_SET 2026-09-08] ĐIỀU KIỆN LÀ "MỐC CHƯA CÓ",
	// KHÔNG PHẢI "BẬC CHƯA XONG".
	//
	// Bản trước gắn ngoại lệ vào `progressionWaveStage < complete`. Kitana
	// (char 3ec62f8435cd) chốt `stage=complete` lúc 19:56:07 rồi mới đụng tới
	// lò rèn, nên ngoại lệ đó không bao giờ áp cho đúng nhân vật nó được viết
	// ra để cứu. Vết kẹt thật đọc thẳng trên log:
	//
	//	ts=2026-09-07T19:57:23.664 FLOW_EVENT_EXEMPT char_id=3ec62f8435cd
	//	  exempt_activity=WORLD_BOSS window=active
	//	  reason=hourly_chain_pending:inventory_check_stale
	//
	// Dây chuyền: cửa sổ sự kiện chặn lượt kiểm túi -> last_inventory_check_at
	// còn trống -> hourlyChainBlocked "inventory_check_stale" -> tryStartForge
	// defer -> Kitana có ĐÚNG 0 dòng FORGE_ENHANCE_OK trong cả phiên, trong khi
	// 298/300 nhân vật khác cường hoá được.
	//
	// Lượt kiểm túi đầu tiên không gửi gói game nào (nó chỉ ghi số liệu ảnh
	// chụp đã có), nên cho nó chen vào cửa sổ sự kiện là an toàn. Chỉ chen khi
	// mốc CHƯA TỪNG được ghi và vai chưa bị sự kiện sở hữu.
	initialInventoryCheck := column == "last_inventory_check_at" &&
		!b.inventoryCheckMarkExists() &&
		!b.phase7ActivityOwnsRole() && !b.phase7ActivityReservedLocally(now)
	if b.activityWindowNear(now) && !initialInventoryCheck {
		return false
	}
	store := gameStateStore()
	if store == nil || b.role == "" {
		// Không có DB: giữ hành vi cũ (do bộ nhớ trong/quyết định controller).
		return true
	}
	state := store.HourlyState(b.role)
	last := time.Time{}
	switch column {
	case "last_enhance_at":
		last = state.LastEnhance
	case "last_level_check_at":
		last = state.LastLevelCheck
	case "last_repair_at":
		last = state.LastRepair
	case "last_pkreset_at":
		last = state.LastPKReset
	case "last_inventory_check_at":
		last = state.LastInventoryCheck
	}
	if last.IsZero() || last.Before(time.Unix(0, 0).Add(48*time.Hour)) {
		return true
	}
	return now.Sub(last) >= minimumInterval
}

// gameStateSyncOrganizationFromSnapshot phản chiếu tộc/bang/hảo hữu từ snapshot
// hiện tại vào DB (state ngủ vĩnh viễn). Throttle ở tầng gọi vì snapshot tới
// mỗi nhịp Tick.
func gameStateSyncOrganizationFromSnapshot(role string, snapshot ServerSnapshot) bool {
	store := gameStateStore()
	if store == nil || role == "" {
		return false
	}
	changed := false
	if kin := snapshot.Organization.Kin; kin.HasKin && strings.TrimSpace(kin.Name) != "" {
		// [FIX_FENCE_COMPLETE_SNAPSHOT 2026-09-05] Bằng chứng KINSTATE là lối
		// đóng hàng rào thứ hai (ngoài callback CreateKin): thành viên được mời
		// vào tộc không nhận callback nào của tạo tộc, chỉ có snapshot — nhờ vậy
		// hàng rào PENDING của họ không treo vĩnh viễn. Idempotent với callback.
		gameStateCompleteFenceRole(role, gameStateFenceKinCreate)
		// Tộc trưởng xác định từ danh sách thành viên (office), không tin tên
		// field Leader vì KINSTATE không luôn mang thông tin đó.
		leader := ""
		for _, member := range kin.Members {
			if strings.EqualFold(strings.TrimSpace(member.Office), "leader") ||
				strings.EqualFold(strings.TrimSpace(member.Office), "kin_leader") {
				leader = member.Name
				break
			}
		}
		store.UpsertKin(kin.Name, leader)
		gameStateMarkPermanent(role, "kin_created_done")
		office := strings.TrimSpace(kin.Office)
		if office == "" {
			office = "member"
		}
		store.UpsertKinMember(kin.Name, role, office)
		for _, member := range kin.Members {
			memberOffice := strings.TrimSpace(member.Office)
			if memberOffice == "" {
				memberOffice = "member"
			}
			store.UpsertKinMember(kin.Name, member.Name, memberOffice)
		}
		for _, friend := range snapshot.Organization.Friends.Friends {
			if strings.TrimSpace(friend.Name) != "" {
				store.UpsertKinFriend(kin.Name, role, friend.Name)
			}
		}
		changed = true
	}
	if tong := snapshot.Organization.Tong; tong.HasTong && strings.TrimSpace(tong.Name) != "" {
		store.UpsertTong(tong.Name, "")
		gameStateMarkPermanent(role, "tong_joined_done")
		gameStateCompleteFenceRole(role, gameStateFenceTongJoin)
		if kin := snapshot.Organization.Kin; kin.HasKin && strings.TrimSpace(kin.Name) != "" {
			store.UpsertTongKin(tong.Name, kin.Name, "")
		}
		for _, tongKin := range tong.Kins {
			if strings.TrimSpace(tongKin.Name) != "" {
				store.UpsertTongKin(tong.Name, tongKin.Name, strings.TrimSpace(tongKin.Office))
			}
		}
		changed = true
	}
	return changed
}

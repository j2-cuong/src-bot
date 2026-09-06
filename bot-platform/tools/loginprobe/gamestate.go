package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kiemthe/bot-platform/bot-runtime/botbehavior"
	"kiemthe/bot-platform/bot-runtime/gamestate"
)

// gameStateStoreVar là store state lâu dài của toàn tiến trình. Nil khi mở lỗi
// hoặc đang chạy chế độ không DB.
var gameStateStoreVar *gamestate.Store

// activityTrafficPollInterval là nhịp "request nhỏ" hỏi DB sắp tới hoạt động
// gì (yêu cầu vận hành: 30 giây). Poll chỉ chạm RAM cache của store — bảng
// activity_schedule đã nạp lúc Open.
const activityTrafficPollInterval = 30 * time.Second

// gameStateFlushTimeout là hạn chờ flush persistence queue khi tắt app.
const gameStateFlushTimeout = 10 * time.Second

// gameStateOptional cho phép chạy KHÔNG có DB state. Mặc định tắt: luật core
// §4 bắt state lâu dài phải nằm trong MySQL, và chạy không DB thì các bước
// một-lần (nhập môn, ngũ hành ấn, lập tộc) có thể bị làm lại sau restart.
// Chỉ bật khi DB đang hỏng mà vận hành vẫn cần bot online.
func gameStateOptional() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("BOT_GS_STATE_OPTIONAL"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// runtimeServerConfigPath là file config của server do người gọi truyền vào
// bằng cờ --gs-ini (AutoStart biết thư mục server nên truyền thẳng). Ưu tiên
// CAO NHẤT: đã chỉ tận tay thì không được để env hay phép quét đè lên.
var runtimeServerConfigPath string

// resolveGameStateIniPath tìm file ini chứa [WebjxDatabase] — nguồn connection
// MySQL dùng cho CẢ DB state lẫn DB tài khoản (xem db_bootstrap.go):
// 1) cờ --gs-ini (AutoStart truyền đường dẫn file config của server vào);
// 2) env BOT_GS_INI (khai báo trực tiếp trong loginprobe.env);
// 3) quét các thư mục Gameserver đã biết (cùng logic với resolveLuaCommandDirectory).
func resolveGameStateIniPath() (string, error) {
	if runtimeServerConfigPath != "" {
		return runtimeServerConfigPath, nil
	}
	if configured := strings.TrimSpace(os.Getenv("BOT_GS_INI")); configured != "" {
		absolute, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("resolve BOT_GS_INI: %w", err)
		}
		if _, err := os.Stat(absolute); err != nil {
			return "", fmt.Errorf("BOT_GS_INI %q: %w", absolute, err)
		}
		return absolute, nil
	}
	var candidates []string
	for _, directory := range gameServerDirectories() {
		candidates = append(candidates, filepath.Join(directory, "GS1servercfg.ini"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("GS1servercfg.ini not found (set BOT_GS_INI; checked %d candidates)",
		len(candidates))
}

// openGameStateStore mở MySQL state store đọc connection từ ini của GameServer
// (key [WebjxDatabase] — cùng port/user/pass với DB server), tạo DB + bảng nếu
// thiếu, nạp RAM cache, và cắm vào botbehavior. Shard 0 dọn state nhân vật đã
// bị xóa khỏi wsjx_nameserver.
func openGameStateStore(shardIndex int) (*gamestate.Store, error) {
	iniPath, err := resolveGameStateIniPath()
	if err != nil {
		return nil, err
	}
	source, err := gamestate.ReadSourceConfig(iniPath)
	if err != nil {
		return nil, err
	}
	// [FIX_DB_CREDENTIAL_LOG 2026-09-05] Không ghi host/user/database vào log:
	// các trường này là thông tin kết nối, và đặc biệt không được làm lộ
	// credential khi bật log chẩn đoán. Chỉ ghi nguồn cấu hình và schema đích.
	fmt.Printf("GAMESTATE_DB_SOURCE ini=%q schema=wsjx_botstate\n", iniPath)

	config := gamestate.Config{Source: source}
	store, err := gamestate.Open(context.Background(), config)
	if err != nil {
		return nil, err
	}
	botbehavior.SetGameStateStore(store)
	gameStateStoreVar = store

	if pending := store.PendingOps(); len(pending) > 0 {
		// Op PENDING của lần chạy trước: KHÔNG chạy lại từ đầu. Các fence
		// perm.* sẽ được đối soát bằng bằng chứng hồ sơ khi bot login
		// (login_sequence.reconcilePermanent); các op khác tự hoàn tất khi
		// receipt tương ứng tới.
		fmt.Printf("GAMESTATE_PENDING_RECOVERED count=%d policy=reconcile_on_login_evidence\n",
			len(pending))
	}

	if shardIndex == 0 {
		purgeCtx, purgeCancel := context.WithTimeout(context.Background(), 30*time.Second)
		purged, checked, purgeErr := store.PurgeDeletedRoles(purgeCtx)
		purgeCancel()
		// [FIX_PURGE_VISIBILITY 2026-09-06] Vận hành dựa vào ĐÚNG bước này ở mỗi
		// lần khởi động để biết "chạy lại từ đầu hay chạy tiếp, và nhân vật nào
		// đã bị xóa thì state có được dọn theo không". Một dòng phải trả lời
		// được cả ba câu, nếu không thì lượt đối soát vô hình: bản trước chỉ in
		// purged_roles và không ai biết nó có so khớp được gì hay không.
		summary := store.LastPurge()
		mode := "continue"
		if summary.Tracked == 0 {
			mode = "fresh_start"
		}
		switch {
		case purgeErr != nil:
			fmt.Fprintf(os.Stderr,
				"GAMESTATE_NAMESERVER_SYNC_WARN mode=%s tracked_roles=%d error=%q (giữ nguyên state, thử lại lần chạy sau)\n",
				mode, summary.Tracked, purgeErr)
		case checked:
			fmt.Printf("GAMESTATE_NAMESERVER_SYNC_OK mode=%s tracked_roles=%d nameserver_roles=%d purged_roles=%d kept_roles=%d trusted_probe=%v\n",
				mode, summary.Tracked, summary.Known, purged,
				summary.Tracked-purged, summary.Trusted)
		}

		// [FIX_SCHEDULE_FROM_DB 2026-09-06] Không import lịch ở đây nữa. Trước
		// đây mỗi lần revision của activity-schedule.json đổi là XÓA SẠCH bảng
		// rồi ghi lại — sửa giờ giấc trong DB bao nhiêu cũng mất. Nay việc gieo
		// hạt (chỉ khi bảng TRỐNG) nằm ở loadActivitySchedule, xem schedule_db.go.
	}
	return store, nil
}

// durationToMinutes parse "55m"/"2h"/"1h30m" thành số phút.
func durationToMinutes(value string) (int, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, fmt.Errorf("empty duration")
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, err
	}
	if parsed <= 0 || parsed > 24*time.Hour {
		return 0, fmt.Errorf("duration out of range: %s", trimmed)
	}
	return int(parsed / time.Minute), nil
}

// runGameStateCalendarPoller là vòng "request nhỏ 30 giây": đọc các hoạt động
// đang chạy/sắp tới từ cache của store, publish sang botbehavior để các lane
// nhường chỗ, và log khi có thay đổi. Cứ 5 phút log một dòng trạng thái queue
// để theo dõi persistence.
//
// [FIX_POLLER_TZ 2026-09-05] activity_schedule.start_time là GIỜ SERVER (cùng
// timezone với activity-schedule.json). NextActivities cắt ranh giới NGÀY và so
// khớp thứ trong tuần theo location của tham số `now` — passing giờ máy là
// dịch cả lịch sự kiện nếu múi giờ máy khác múi giờ server. Giờ trong window
// là instant tuyệt đối nên botbehavior so sánh đúng ở bất kỳ timezone nào.
func runGameStateCalendarPoller(ctx context.Context, store *gamestate.Store) {
	location := time.Local
	if name := strings.TrimSpace(runtimeBehavior.Phase7ScheduleTimezone); name != "" {
		if loaded, err := time.LoadLocation(name); err == nil {
			location = loaded
		} else {
			fmt.Printf("GAMESTATE_POLLER_TZ_WARN timezone=%q error=%q (fallback giờ máy)\n",
				name, err)
		}
	}
	ticker := time.NewTicker(activityTrafficPollInterval)
	defer ticker.Stop()
	lastLoggedKey := ""
	nextStatsLog := time.Time{}
	firstPoll := true
	for {
		if !firstPoll {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		} else {
			firstPoll = false
		}
		now := time.Now().In(location)
		// Shard non-zero có thể khởi động trước lần import của shard 0. Đọc lại
		// cache khi rỗng để mọi tiến trình cuối cùng đều nhận cùng schedule mà
		// không cần import/delete cạnh tranh giữa các shard.
		if len(store.ActivityRules()) == 0 {
			reloadCtx, reloadCancel := context.WithTimeout(ctx, 5*time.Second)
			if err := store.ReloadActivityRules(reloadCtx); err != nil {
				fmt.Printf("GAMESTATE_SCHEDULE_RELOAD_WARN error=%q\n", clean(err))
			}
			reloadCancel()
		}
		upcoming := store.NextActivities(now, 6*time.Hour)
		entries := make([]botbehavior.ActivityTrafficEntry, 0, len(upcoming))
		for _, item := range upcoming {
			entries = append(entries, botbehavior.ActivityTrafficEntry{
				Activity:         item.Row.Activity,
				OccurrenceID:     item.Row.OccurrenceID,
				StartsAt:         item.StartsAt,
				EndsAt:           item.EndsAt,
				Priority:         item.Row.Priority,
				PartyRequired:    item.Row.PartyRequired,
				AllowQiankun:     item.Row.AllowQiankun,
				AllowTeleport:    item.Row.AllowTeleport,
				AllowCarriage:    item.Row.AllowCarriage,
				AllowMount:       item.Row.AllowMount,
				AllowMountCombat: item.Row.AllowMountCombat,
			})
		}
		botbehavior.PublishActivityTraffic(entries, "db_activity_schedule", now)

		// [FIX_ACTIVITY_JOIN_MARK 2026-09-06] Mốc nào đã tới giờ (đang trong cửa
		// sổ diễn ra) thì đánh dấu "đã báo danh HÔM NAY" vào bảng. Dấu này là
		// chỗ DUY NHẤT vận hành nhìn ra hôm nay bot đã đi hoạt động nào, và nó
		// tự hết hiệu lực khi sang ngày mới (lưu ngày, không lưu cờ).
		var running *gamestate.UpcomingActivity
		for index := range upcoming {
			item := upcoming[index]
			if item.StartsAt.After(now) || !item.EndsAt.After(now) {
				continue
			}
			if running == nil {
				running = &upcoming[index]
			}
			if !store.ActivityJoinedOn(item.Row.Activity, item.Row.OccurrenceID, now) {
				store.MarkActivityJoined(item.Row.Activity, item.Row.OccurrenceID, now)
				fmt.Printf("ACTIVITY_JOIN_MARK activity=%s occurrence=%s day=%s started_at=%s\n",
					item.Row.Activity, item.Row.OccurrenceID,
					now.Format("2006-01-02"), item.StartsAt.Format("15:04"))
			}
		}

		key := ""
		if len(entries) > 0 {
			first := entries[0]
			key = fmt.Sprintf("%s/%s@%s", first.Activity, first.OccurrenceID,
				first.StartsAt.Format("2006-01-02T15:04"))
			if key != lastLoggedKey {
				fmt.Printf("ACTIVITY_TRAFFIC_NEXT activity=%s occurrence=%s starts_at=%s party_required=%v qiankun=%v carriage=%v mount=%v\n",
					first.Activity, first.OccurrenceID, first.StartsAt.Format("15:04"),
					first.PartyRequired, first.AllowQiankun, first.AllowCarriage, first.AllowMount)
				lastLoggedKey = key
			}
		} else if lastLoggedKey != "" {
			fmt.Printf("ACTIVITY_TRAFFIC_NEXT activity=NONE horizon=6h\n")
			lastLoggedKey = ""
		}

		if now.After(nextStatsLog) {
			if retried, parked, lastErr := store.QueueStats(); retried > 0 || parked > 0 || lastErr != nil {
				fmt.Printf("GAMESTATE_QUEUE_STATS retries=%d parked=%d last_error=%q\n",
					retried, parked, clean(lastErr))
			}
			nextStatsLog = now.Add(5 * time.Minute)
		}

		// [FIX_POLLER_PAUSE_IN_EVENT 2026-09-06] ĐANG TRONG SỰ KIỆN thì NGỦ, hết
		// sự kiện mới hỏi tiếp. Trong lúc bot đang đánh Tống Kim/BHD thì lịch
		// không còn gì để quyết định — mỗi 30 giây vẫn đọc cache, publish lại
		// đúng một tập entry và ghi cùng một dòng log là công vô ích × 300 bot.
		// Thức dậy ngay sau khi mốc kết thúc (+2s cho lệch đồng hồ) để lượt hỏi
		// kế tiếp thấy đúng mốc tiếp theo.
		if running != nil {
			wait := running.EndsAt.Sub(now) + 2*time.Second
			if wait > activityTrafficPollInterval {
				fmt.Printf("ACTIVITY_TRAFFIC_PAUSED activity=%s occurrence=%s until=%s reason=in_event\n",
					running.Row.Activity, running.Row.OccurrenceID, running.EndsAt.Format("15:04"))
				// [FIX_TRAFFIC_PAUSE_STALENESS 2026-09-06] NGỦ nhưng vẫn phải
				// GIA HẠN dữ liệu đã publish.
				//
				// botbehavior coi bảng lưu thông là CŨ sau
				// activityTrafficStaleAfter (1 phút) — cái van đó tồn tại để
				// goroutine poller chết thì lane sự kiện không bị giữ vĩnh viễn.
				// Nhưng đợt tạm dừng này CHÍNH LÀ "poller im lặng", nên hai cơ
				// chế triệt tiêu nhau: publish lúc vào sự kiện, im 50 phút, và
				// đúng 60 giây sau thì ActivityTrafficActive trả false — CẢ hạm
				// đội rơi khỏi kế hoạch sự kiện khi sự kiện mới bắt đầu được
				// một phút.
				//
				// Bằng chứng phiên 06/09/2026: 36 dòng FLOW_PLAN_SWITCH
				// to=tong_kim/late source=db_traffic_active lúc 23:00:02, rồi
				// 36 dòng to=train_idle source=idle lúc 23:01:02 — cách nhau
				// 60,005 giây, đúng bằng activityTrafficStaleAfter, trong khi
				// cửa sổ Tống Kim còn tới 23:45.
				//
				// Cách sửa giữ nguyên ý định ban đầu (không hỏi DB, không ghi
				// log lặp trong lúc sự kiện chạy): ngủ thành từng chặng bằng
				// nhịp poll và mỗi chặng publish LẠI đúng tập entry đang có.
				// Van "poller chết" vẫn nguyên vẹn — goroutine chết là hết gia
				// hạn, dữ liệu vẫn cũ đi sau một phút.
				resumed := republishWhilePaused(ctx, entries, wait)
				if !resumed {
					return
				}
				fmt.Printf("ACTIVITY_TRAFFIC_RESUMED activity=%s occurrence=%s\n",
					running.Row.Activity, running.Row.OccurrenceID)
				// Bỏ qua một nhịp chờ ticker: hỏi lại NGAY sau khi sự kiện kết thúc.
				firstPoll = true
			}
		}
	}
}

// republishWhilePaused ngủ hết `wait` nhưng cứ mỗi nhịp poll lại publish LẠI
// đúng tập entry đang có, để bảng lưu thông trong botbehavior không bị coi là
// cũ trong lúc poller cố ý im lặng giữa sự kiện.
//
// [FIX_TRAFFIC_PAUSE_STALENESS 2026-09-06] Không hỏi DB, không ghi log ở đây:
// đó là hai thứ mà FIX_POLLER_PAUSE_IN_EVENT muốn cắt. Cái duy nhất được làm là
// đóng dấu thời gian mới lên dữ liệu KHÔNG ĐỔI — rẻ hơn một lần đọc cache và là
// điều kiện để ActivityTrafficActive còn trả true suốt cửa sổ sự kiện.
//
// Trả false khi context đã hủy (người gọi phải thoát vòng lặp).
func republishWhilePaused(ctx context.Context, entries []botbehavior.ActivityTrafficEntry,
	wait time.Duration) bool {

	deadline := time.Now().Add(wait)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		step := activityTrafficPollInterval
		if remaining < step {
			step = remaining
		}
		timer := time.NewTimer(step)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		if time.Now().Before(deadline) {
			botbehavior.PublishActivityTraffic(entries, "db_activity_schedule_paused", time.Now())
		}
	}
}

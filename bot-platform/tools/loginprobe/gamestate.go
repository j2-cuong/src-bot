package main

import (
	"context"
	"encoding/json"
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

// resolveGameStateIniPath tìm file ini chứa [WebjxDatabase]:
// 1) env BOT_GS_INI (đường dẫn khai báo trực tiếp, theo yêu cầu vận hành);
// 2) quét các thư mục Gameserver đã biết (cùng logic với resolveLuaCommandDirectory).
func resolveGameStateIniPath() (string, error) {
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
		switch {
		case purgeErr != nil:
			fmt.Fprintf(os.Stderr, "GAMESTATE_NAMESERVER_SYNC_WARN error=%q (giữ nguyên state, thử lại lần chạy sau)\n",
				purgeErr)
		case checked:
			if purged > 0 {
				fmt.Printf("GAMESTATE_NAMESERVER_SYNC_OK purged_roles=%d (client đã xóa nhân vật)\n", purged)
			} else {
				fmt.Printf("GAMESTATE_NAMESERVER_SYNC_OK purged_roles=0\n")
			}
		}

		if err := importActivityScheduleToStore(store); err != nil {
			_ = store.Close()
			gameStateStoreVar = nil
			return nil, err
		}
	}
	return store, nil
}

// importActivityScheduleToStore ném TOÀN BỘ config activity-schedule.json vào
// bảng activity_schedule kèm các cột LUẬT di chuyển mặc định theo code
// (botbehavior.DefaultActivityTravelRules). Chỉ shard 0 gọi, và chỉ khi
// revision của file khác revision đã lưu trong DB.
func importActivityScheduleToStore(store *gamestate.Store) error {
	schedule := runtimeBehavior.Phase7Schedule
	revision := fmt.Sprintf("%d", schedule.Revision)
	if store.ConfigValue("activity_schedule_revision") == revision {
		fmt.Printf("GAMESTATE_SCHEDULE_SKIP revision=%s reason=unchanged\n", revision)
		return nil
	}
	rows := make([]gamestate.ActivityRuleRow, 0, 16)
	for _, activity := range schedule.Activities {
		rule := botbehavior.DefaultActivityTravelRules(string(activity.Activity))
		for _, occurrence := range activity.Occurrences {
			durationMinutes, err := durationToMinutes(occurrence.Duration)
			if err != nil {
				return fmt.Errorf("activity %s/%s duration %q: %w",
					activity.Activity, occurrence.ID, occurrence.Duration, err)
			}
			transitionJSON := "{}"
			if occurrence.Transition != nil {
				if data, marshalErr := json.Marshal(occurrence.Transition); marshalErr == nil {
					transitionJSON = string(data)
				}
			}
			days := append([]string(nil), occurrence.Days...)
			rows = append(rows, gamestate.ActivityRuleRow{
				Activity:         string(activity.Activity),
				OccurrenceID:     occurrence.ID,
				Enabled:          activity.Enabled,
				Priority:         activity.Priority,
				Days:             days,
				StartTime:        occurrence.Start,
				DurationMinutes:  durationMinutes,
				TransitionJSON:   transitionJSON,
				PartyRequired:    rule.PartyRequired,
				AllowQiankun:     rule.AllowQiankun,
				AllowTeleport:    rule.AllowTeleport,
				AllowCarriage:    rule.AllowCarriage,
				AllowMount:       rule.AllowMount,
				AllowMountCombat: rule.AllowMountCombat,
				TravelMode:       rule.TravelMode,
			})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := store.ImportActivityRules(ctx, rows); err != nil {
		return err
	}
	store.SetConfig("activity_schedule_revision", revision)
	fmt.Printf("GAMESTATE_SCHEDULE_IMPORT_OK revision=%s rows=%d\n", revision, len(rows))
	return nil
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
	}
}

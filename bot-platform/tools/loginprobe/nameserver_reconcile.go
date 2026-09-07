package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"kiemthe/bot-platform/bot-runtime/botlog"
	"kiemthe/bot-platform/bot-runtime/gamestate"
)

// Đối soát nhân vật đã xóa với wsjx_nameserver — KHÔNG còn là việc một-lần.
//
// [FIX_PURGE_STARTUP_RACE 2026-09-07] Bản trước gọi PurgeDeletedRoles đúng một
// lần trong openGameStateStore, tức TRƯỚC khi con bot đầu tiên đăng nhập. Ba dữ
// kiện đo trực tiếp ngày 07/09/2026 cho thấy vì sao đó là chỗ sai:
//
//  1. `wsjx_nameserver.rolename` có CREATE_TIME = 00:23:23 — vận hành vừa xoá và
//     tạo lại DB, bảng còn RỖNG.
//  2. Tiến trình bot chạy lúc 00:26:15, và MỌI dòng ONBOARD_ARMED đều mang
//     `role_created=true` — chính bot mới là thứ tạo lại 36 nhân vật, SAU lượt
//     đối soát.
//  3. Vì thế lượt đối soát nhìn thấy tập dò RỖNG ⇒ knownRoleNames trả lỗi ⇒
//     fail-open (đúng: tập rỗng thì không được xoá gì) ⇒ 264 role của lứa cũ
//     nằm nguyên, và không có lượt thứ hai nào trong cả đời tiến trình.
//
// Nay lượt đối soát được thử lại từ poller 30 giây cho tới khi nó THẬT SỰ kết
// luận được một lần, rồi dừng hẳn (dọn là idempotent nhưng không cần lặp).
//
// Điều kiện chạy lượt hoãn — cả hai phải đủ, vì lúc này fleet đang online:
//   - tập dò ĐỌC ĐƯỢC từ bảng chuẩn `rolename`.`RoleName` của Goddess (rỗng
//     vẫn tính là đọc được — xem FIX_PURGE_EMPTY_NAMESERVER);
//   - kích thước tập dò ĐỨNG YÊN qua hai lần đo liên tiếp — fleet còn đang tạo
//     nhân vật thì con số còn nhảy, và dọn giữa chừng là xoá nhầm nhân vật
//     chưa kịp đăng ký.
//
// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] Lượt KHỞI ĐỘNG nay tự kết luận được
// trong ca vận hành hay gặp nhất ("xoá sạch wsjx_nameserver rồi chạy lại bot"):
// bảng rỗng mà đọc được = không còn nhân vật nào = dọn hết state. Bản trước coi
// "rỗng" là lỗi nên phải chờ tới lượt hoãn — đo trên log 07/09/2026 là 12:34:06
// khởi động, mãi 12:43:18 mới dọn (264 role), và vận hành nhìn DB trong khoảng
// giữa thì thấy y nguyên.
var (
	nameserverReconcileOwner bool
	nameserverReconcileMutex sync.Mutex
	nameserverReconcileDone  bool
	nameserverProbeLastSize  = -1
	nameserverProbeStable    int
	nameserverReconcileNext  time.Time
)

// nameserverProbeStableRounds là số lần đo liên tiếp phải cho cùng một con số
// trước khi được phép dọn. Hai lần cách nhau một nhịp poller (30 giây) là đủ
// phủ trọn đợt tạo nhân vật của fleet lớn nhất đã chạy (300 bot, ~90 giây), vì
// bất kỳ nhân vật nào sinh thêm cũng làm con số nhảy và đếm lại từ đầu.
const nameserverProbeStableRounds = 2

// reconcileNameserverOnce chạy một lượt đối soát + dọn, ghi kết quả vào FILE LOG
// (không chỉ console) và trả về "đã kết luận được chưa".
//
// [FIX_PURGE_LOG_SINK 2026-09-07] Trước đây hai dòng kết quả chỉ đi ra
// stdout/stderr. Bot chạy qua AutoStart thì không ai giữ được cửa sổ đó, nên
// khi vận hành hỏi "sao state cũ vẫn còn" thì trong bots.log KHÔNG có một dòng
// nào để trả lời — đã mất trọn hai phiên điều tra vì đúng chỗ này.
func reconcileNameserverOnce(store *gamestate.Store, stage string) bool {
	if store == nil {
		return false
	}
	purgeCtx, purgeCancel := context.WithTimeout(context.Background(), 30*time.Second)
	purged, checked, purgeErr := store.PurgeDeletedRoles(purgeCtx)
	purgeCancel()

	summary := store.LastPurge()
	mode := "continue"
	switch {
	case summary.Tracked == 0:
		mode = "fresh_start"
	case summary.Known == 0:
		// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] Vận hành vừa xoá sạch
		// nameserver: mọi role trong state là của lứa đã chết, dọn hết.
		mode = "nameserver_empty"
	}
	log := botlog.New()
	switch {
	case purgeErr != nil:
		log.Error("GAMESTATE_NAMESERVER_SYNC_WARN", "stage", stage, "mode", mode,
			"tracked_roles", summary.Tracked, "nameserver_roles", summary.Known,
			"error", clean(purgeErr), "policy", "state_kept_retry_next_poll")
		fmt.Printf("GAMESTATE_NAMESERVER_SYNC_WARN stage=%s mode=%s tracked_roles=%d error=%q (giữ nguyên state, thử lại nhịp sau)\n",
			stage, mode, summary.Tracked, clean(purgeErr))
	case checked:
		log.Event("GAMESTATE_NAMESERVER_SYNC_OK", "stage", stage, "mode", mode,
			"tracked_roles", summary.Tracked, "nameserver_roles", summary.Known,
			"purged_roles", purged, "kept_roles", summary.Tracked-purged,
			"trusted_probe", summary.Trusted,
			"purged_sample", strings.Join(summary.PurgedRoles, ","))
		fmt.Printf("GAMESTATE_NAMESERVER_SYNC_OK stage=%s mode=%s tracked_roles=%d nameserver_roles=%d purged_roles=%d kept_roles=%d trusted_probe=%v\n",
			stage, mode, summary.Tracked, summary.Known, purged,
			summary.Tracked-purged, summary.Trusted)
	}
	if checked {
		nameserverReconcileMutex.Lock()
		nameserverReconcileDone = true
		nameserverReconcileMutex.Unlock()
	}
	return checked
}

// pollNameserverReconcile là bước hoãn, gọi mỗi nhịp poller 30 giây. Không làm
// gì khi lượt đối soát đã kết luận được, khi tiến trình không phải shard 0, hay
// khi nameserver chưa đứng yên.
func pollNameserverReconcile(ctx context.Context, store *gamestate.Store, now time.Time) {
	if store == nil || !nameserverReconcileOwner {
		return
	}
	nameserverReconcileMutex.Lock()
	done := nameserverReconcileDone
	nameserverReconcileMutex.Unlock()
	if done {
		return
	}
	if !nameserverReconcileNext.IsZero() && now.Before(nameserverReconcileNext) {
		return
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, 10*time.Second)
	size, trusted, err := store.KnownRoleCount(probeCtx)
	probeCancel()
	if err != nil || (size == 0 && !trusted) {
		// [FIX_PURGE_EMPTY_NAMESERVER 2026-09-07] Chỉ CHƯA ĐỌC ĐƯỢC mới là lý
		// do chờ. "Đọc được bảng chuẩn, và nó rỗng" là một kết luận hợp lệ —
		// nó đi tiếp xuống dưới và dọn, chứ không nằm chờ 5 phút như bản trước.
		nameserverReconcileNext = now.Add(time.Minute)
		reason := "probe_empty_untrusted"
		if err != nil {
			reason = clean(err)
		}
		botlog.New().Event("GAMESTATE_NAMESERVER_SYNC_WAIT", "stage", "deferred",
			"reason", reason, "nameserver_roles", size)
		nameserverProbeLastSize = -1
		nameserverProbeStable = 0
		return
	}
	if !trusted {
		// Dò bằng heuristic thì để nguyên chính sách cũ: chỉ chạy lượt khởi
		// động, không tự dọn khi fleet đang online.
		nameserverReconcileMutex.Lock()
		nameserverReconcileDone = true
		nameserverReconcileMutex.Unlock()
		botlog.New().Event("GAMESTATE_NAMESERVER_SYNC_WAIT", "stage", "deferred",
			"reason", "untrusted_probe_deferred_purge_disabled", "nameserver_roles", size)
		return
	}
	if size != nameserverProbeLastSize {
		nameserverProbeLastSize = size
		nameserverProbeStable = 1
		return
	}
	nameserverProbeStable++
	if nameserverProbeStable < nameserverProbeStableRounds {
		return
	}
	reconcileNameserverOnce(store, "deferred_after_fleet_online")
}

package gamestate

// Test ĐỐI SOÁT VỚI MySQL THẬT của server.
//
// Vì sao phải có: MySQL của server là 5.5.15, và bốn ràng buộc của nó
// (một TIMESTAMP tự động mỗi bảng / không có kiểu JSON / không có JSON_SET() /
// không nhận phần lẻ giây) KHÔNG thể phát hiện bằng test thuần Go. Bộ trước đã
// qua `go build`, `go vet`, `go test` sạch mà vẫn:
//   - 6/13 bảng không tạo được (Error 1293, Error 1064) → cả tiến trình fleet
//     chết ngay lúc khởi động;
//   - mọi lượt ghi state_hourly / state_monthly lỗi Error 1292 → cường hóa,
//     sửa đồ, tẩy pk, check hành trang, trận pháp, phi phong không bao giờ
//     được lưu.
//
// Test này chỉ chạy khi có DB thật để đối soát; mặc định t.Skip nên
// `go test ./...` trên máy không có server vẫn xanh.
//
//	go test ./bot-runtime/gamestate/ -run TestLive -v \
//	  -args    # (không cần)
//	  BOT_GS_STATE_TEST_INI=D:\Soucre\dev_kiemthe\server\Gameserver\GS1servercfg.ini
//
// Test dùng SCHEMA TẠM riêng theo PID và DROP ở cuối — không bao giờ chạm
// wsjx_botstate của vận hành.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// liveTestIniEnv là env trỏ tới GS1servercfg.ini của server cần đối soát.
const liveTestIniEnv = "BOT_GS_STATE_TEST_INI"

// liveTestStore mở store trên một schema tạm và đăng ký dọn dẹp. Trả về nil
// kèm t.Skip khi không có DB để đối soát.
func liveTestStore(t *testing.T) (*Store, SourceConfig) {
	t.Helper()
	iniPath := strings.TrimSpace(os.Getenv(liveTestIniEnv))
	if iniPath == "" {
		t.Skipf("đặt %s=<đường dẫn GS1servercfg.ini> để chạy đối soát MySQL thật", liveTestIniEnv)
	}
	source, err := ReadSourceConfig(iniPath)
	if err != nil {
		t.Fatalf("đọc [WebjxDatabase] từ %q: %v", iniPath, err)
	}
	// Schema tạm theo PID: hai lượt test song song không giẫm lên nhau, và tên
	// không bao giờ trùng wsjx_botstate của vận hành.
	schema := fmt.Sprintf("wsjx_botstate_t%d", os.Getpid())
	dropLiveSchema(t, source, schema)
	t.Cleanup(func() { dropLiveSchema(t, source, schema) })

	store, err := Open(context.Background(), Config{Source: source, Schema: schema})
	if err != nil {
		// Đây chính là chỗ bắt được Error 1293 / Error 1064 của MySQL 5.5.
		t.Fatalf("Open trên MySQL thật thất bại (schema %s): %v", schema, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, source
}

func dropLiveSchema(t *testing.T, source SourceConfig, schema string) {
	t.Helper()
	db, err := openServerDB(source, 8*time.Second)
	if err != nil {
		t.Fatalf("mở connection server: %v", err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+schema+"`"); err != nil {
		t.Fatalf("dọn schema tạm %s: %v", schema, err)
	}
}

// TestLiveSchemaAppliesOnServerMySQL đối soát toàn bộ schemaDDL chạy được trên
// đúng phiên bản MySQL mà server đang dùng, và ghi lại phiên bản đó vào log
// test để lần sau đọc là biết đang test trên nền nào.
func TestLiveSchemaAppliesOnServerMySQL(t *testing.T) {
	store, _ := liveTestStore(t)

	var version string
	if err := store.db.QueryRow("SELECT VERSION()").Scan(&version); err != nil {
		t.Fatalf("đọc VERSION(): %v", err)
	}
	t.Logf("MySQL server version = %s", version)

	// Mọi bảng trong schemaDDL phải thực sự tồn tại sau migrate.
	for _, table := range []string{
		"bot_config", "kin", "kin_member", "kin_friend", "tong", "tong_kin",
		"state_permanent", "state_monthly", "state_daily", "state_hourly",
		"pending_op", "activity_schedule",
	} {
		var found string
		err := store.db.QueryRow(
			"SELECT `TABLE_NAME` FROM `information_schema`.`TABLES` "+
				"WHERE `TABLE_SCHEMA` = DATABASE() AND `TABLE_NAME` = ?", table).Scan(&found)
		if err != nil {
			t.Errorf("bảng %s không được tạo trên MySQL của server: %v", table, err)
		}
	}
}

// TestLiveTimeWritesSurviveRoundTrip là test canh phần lẻ giây: nếu ai đó bỏ
// sqlSecond() thì lượt ghi state_hourly/state_monthly sẽ lỗi Error 1292, queue
// park op, và giá trị đọc lại sau khi mở lại store sẽ rỗng.
func TestLiveTimeWritesSurviveRoundTrip(t *testing.T) {
	store, source := liveTestStore(t)
	schema := currentSchema(t, store)

	const role = "live_test_role"
	// Thời điểm CÓ phần lẻ giây — đúng thứ time.Now() trả về trong runtime.
	at := time.Now().Add(-90 * time.Second)
	if at.Nanosecond() == 0 {
		at = at.Add(123456789 * time.Nanosecond)
	}

	store.MarkHourly(role, "last_enhance_at", at)
	store.SetHourlyLevel(role, 77, at)
	store.MarkMonthly(role, "phipong", at, 30*24*time.Hour)
	store.MarkPermanent(role, "faction_done")
	store.MarkDailyDone(role, at.Format("2006-01-02"), "craft_done")
	store.SetDailyExtra(role, at.Format("2006-01-02"), "boon.blessing", 5)

	flushCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	completed := store.Flush(flushCtx)
	cancel()
	retried, parked, lastErr := store.QueueStats()
	if !completed || parked != 0 || lastErr != nil {
		t.Fatalf("persistence queue không sạch: completed=%v retries=%d parked=%d last_error=%v",
			completed, retried, parked, lastErr)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("đóng store: %v", err)
	}

	// Mở lại: đây là đường loadCacheAll — chỗ COALESCE(ts,'1970-01-01') từng
	// làm Scan nổ "[]uint8 into *time.Time".
	reopened, err := Open(context.Background(), Config{Source: source, Schema: schema})
	if err != nil {
		t.Fatalf("mở lại store: %v", err)
	}
	defer reopened.Close()

	hourly := reopened.HourlyState(role)
	if hourly.LastEnhance.IsZero() {
		t.Error("state_hourly.last_enhance_at KHÔNG được lưu (kiểm tra sqlSecond)")
	}
	if hourly.LastLevelSeen != 77 {
		t.Errorf("last_level_seen = %d, mong đợi 77", hourly.LastLevelSeen)
	}
	if hourly.LastRepair.IsZero() != true {
		t.Error("cột chưa ghi bao giờ phải đọc ra time.Time zero, không phải giá trị rác")
	}
	if !reopened.MonthlyValid(role, "phipong", time.Now()) {
		t.Error("state_monthly KHÔNG được lưu (kiểm tra sqlSecond)")
	}
	if !reopened.Permanent(role).Faction {
		t.Error("state_permanent.faction_done không được lưu")
	}
	if err := reopened.HydrateRole(context.Background(), role, at.Format("2006-01-02")); err != nil {
		t.Fatalf("hydrate daily: %v", err)
	}
	daily := reopened.DailyState(role, at.Format("2006-01-02"))
	if !daily.CraftDone || daily.Extra["boon.blessing"] != 5 {
		t.Errorf("state_daily không đúng sau khi mở lại: %+v", daily)
	}
}

// TestLiveFenceLifecycle đối soát vòng đời hàng rào PENDING → COMPLETED trên DB
// thật, và việc phân loại lỗi mà botbehavior dựa vào để không kẹt FSM.
func TestLiveFenceLifecycle(t *testing.T) {
	store, _ := liveTestStore(t)
	ctx := context.Background()
	const role = "live_fence_role"

	key, err := store.BeginOp(ctx, role, "perm.faction", "")
	if err != nil {
		t.Fatalf("BeginOp lần đầu: %v", err)
	}
	if _, err := store.BeginOp(ctx, role, "perm.faction", ""); err != nil {
		t.Fatalf("BeginOp lặp lại phải idempotent, nhận: %v", err)
	}
	store.CompleteOp(key)
	flushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	store.Flush(flushCtx)
	cancel()

	_, err = store.BeginOp(ctx, role, "perm.faction", "")
	if err == nil {
		t.Fatal("BeginOp trên fence đã COMPLETED phải báo lỗi")
	}
	if !OpBlockedByRecord(err) {
		t.Fatalf("lỗi phải phân loại được là 'bản ghi cũ chặn', nhận: %v", err)
	}
}

// TestLiveEmptyDatabasesStartFromZero là luật vận hành: DB state của bot trắng
// thì đối soát nameserver phải im lặng đi qua, KHÔNG lỗi, KHÔNG cảnh báo —
// server mới toanh phải bắt đầu được từ con số 0.
func TestLiveEmptyDatabasesStartFromZero(t *testing.T) {
	store, _ := liveTestStore(t)

	purged, checked, err := store.PurgeDeletedRoles(context.Background())
	if err != nil {
		t.Fatalf("DB state trắng phải đối soát sạch, nhận lỗi: %v", err)
	}
	if purged != 0 {
		t.Fatalf("DB state trắng thì không có gì để dọn, nhận purged=%d", purged)
	}
	if !checked {
		t.Fatal("DB state trắng phải tính là ĐÃ đối soát (checked=true), không phải bỏ qua")
	}
}

// TestLivePurgeRemovesRolesMissingFromNameserver: nhân vật có state trong DB
// bot nhưng KHÔNG còn trong wsjx_nameserver ⇒ phải bị dọn sạch.
func TestLivePurgeRemovesRolesMissingFromNameserver(t *testing.T) {
	store, _ := liveTestStore(t)
	ctx := context.Background()

	// Tên phải ≤ 32 ký tự: `role_name` là VARCHAR(32). Dài hơn thì MySQL trả
	// Error 1406, queue park op và retry mãi — test sẽ treo mà không nói rõ vì sao.
	const ghost = "ghost_khong_co_o_nameserver"
	store.MarkPermanent(ghost, "faction_done")
	flushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	if !store.Flush(flushCtx) {
		cancel()
		_, _, lastErr := store.QueueStats()
		t.Fatalf("không ghi được state mồi cho purge: %v", lastErr)
	}
	cancel()

	purged, checked, err := store.PurgeDeletedRoles(ctx)
	if err != nil {
		t.Fatalf("purge lỗi: %v", err)
	}
	if !checked {
		t.Fatal("nameserver phải đọc được (kiểm tra wsjx_nameserver.rolename)")
	}
	if purged != 1 {
		t.Fatalf("nhân vật không còn trong nameserver phải bị dọn, nhận purged=%d", purged)
	}
	if store.Permanent(ghost).Faction {
		t.Error("cache RAM phải trôi theo DB sau khi purge")
	}
}

// currentSchema đọc tên schema mà store đang mở, để test mở lại đúng chỗ.
func currentSchema(t *testing.T, store *Store) string {
	t.Helper()
	var schema sql.NullString
	if err := store.db.QueryRow("SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatalf("đọc DATABASE(): %v", err)
	}
	return schema.String
}

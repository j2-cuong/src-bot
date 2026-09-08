package gamestate

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"time"

	mysql "github.com/go-sql-driver/mysql"
)

// DefaultSchema là tên DB state của bot, đặt cùng họ wsjx_ để nhìn vào cụm DB
// của server là biết ngay nó thuộc hệ. Tạo bằng CREATE DATABASE IF NOT EXISTS.
const DefaultSchema = "wsjx_botstate"

// DefaultNameserverDatabase là DB đăng ký tên nhân vật của Goddess NameServer.
// Bot chỉ ĐỌC nó để đối soát: nhân vật nào đã bị client xóa (không còn trong
// nameserver) thì toàn bộ state vĩnh viễn của nhân vật đó phải được dọn theo,
// tránh "bot tên đó không còn mà state vẫn ngủ vĩnh viễn".
const DefaultNameserverDatabase = "wsjx_nameserver"

// Config gói lại connection source (từ ini) và các tùy chọn của store.
type Config struct {
	Source                SourceConfig
	Schema                string
	NameserverDatabase    string
	Timeout               time.Duration
	QueueCapacity         int
	QueueFlushTimeout     time.Duration
	DisableNameserverSync bool
}

// normalize điền giá trị mặc định cho mọi trường trống.
func (config Config) normalize() Config {
	if config.Schema == "" {
		config.Schema = DefaultSchema
	}
	if config.NameserverDatabase == "" {
		config.NameserverDatabase = DefaultNameserverDatabase
	}
	if config.Timeout <= 0 {
		config.Timeout = 8 * time.Second
	}
	if config.QueueCapacity <= 0 {
		config.QueueCapacity = 16384
	}
	if config.QueueFlushTimeout <= 0 {
		config.QueueFlushTimeout = 10 * time.Second
	}
	return config
}

// schemaDDL là toàn bộ CREATE TABLE của DB state. Mọi câu lệnh đều idempotent
// (IF NOT EXISTS) nên chạy lại bao nhiêu lần cũng không phá dữ liệu.
//
// Thiết kế theo yêu cầu vận hành:
//   - bot_config: config lưu MỘT LẦN.
//   - kin / kin_member / kin_friend: state tộc ngủ vĩnh viễn (thành viên,
//     hảo hữu, bổ nhiệm).
//   - tong / tong_kin: state bang ngủ vĩnh viễn (các tộc đã vào bang, bổ nhiệm).
//   - state_permanent: state một lần, làm rồi thì không bao giờ kích hoạt lại.
//   - state_monthly: dữ liệu theo THÁNG (trận pháp, phi phong, ngọc trúc mai
//     hoa — hiệu lực 30 ngày, đến ngày mới mua lại).
//   - state_daily: dữ liệu theo NGÀY, một dòng (role, day), reset bằng cách
//     ghi dòng ngày mới; chế đồ/hồn thạch/chúc phúc/mua lại/du long/mốc nạp.
//   - state_hourly: dữ liệu theo GIỜ (cường hóa, sửa đồ, tẩy pk, check hành
//     trang, đổi phi phong sau cường hóa, level seen).
//   - pending_op: nhật ký của persistence queue + hàng rào started/pending.
//   - activity_schedule: toàn bộ config của activity-schedule.json + cột luật
//     di chuyển (càn khôn phù / truyền tống phù / xa phu / chạy bộ / ngựa).
var schemaDDL = []string{
	// [GAMESTATE_PARTY_ACTIVITY 2026-09-09] Khóa hash tránh giới hạn index
	// 767 byte của MySQL5.5. Signal chung PT phải sống qua đổi shard/reconnect.
	"CREATE TABLE IF NOT EXISTS `state_party_activity` (" +
		"`team_number` SMALLINT UNSIGNED NOT NULL, `run_key` BINARY(32) NOT NULL, " +
		"`activity` VARCHAR(32) NOT NULL, `occurrence_id` VARCHAR(160) NOT NULL, " +
		"`native_run_id` VARCHAR(160) NOT NULL, `native_epoch` BIGINT UNSIGNED NOT NULL, " +
		"`retreat_requested` TINYINT UNSIGNED NOT NULL DEFAULT 0, " +
		"`leader_death_seq` BIGINT UNSIGNED NOT NULL DEFAULT 0, " +
		"`leader_revived_seq` BIGINT UNSIGNED NOT NULL DEFAULT 0, " +
		"`leader_arrived_seq` BIGINT UNSIGNED NOT NULL DEFAULT 0, " +
		"`trigger_role` VARCHAR(32) NOT NULL DEFAULT '', `expires_at` DATETIME NOT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`team_number`, `run_key`), KEY `party_activity_expiry` (`expires_at`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
	"CREATE TABLE IF NOT EXISTS `bot_config` (" +
		"`config_key` VARCHAR(64) NOT NULL, " +
		"`config_value` TEXT NOT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`config_key`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `kin` (" +
		"`kin_name` VARCHAR(32) NOT NULL, " +
		"`leader_role` VARCHAR(32) NOT NULL DEFAULT '', " +
		"`created_at` DATETIME NULL DEFAULT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`kin_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `kin_member` (" +
		"`kin_name` VARCHAR(32) NOT NULL, " +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`office` VARCHAR(16) NOT NULL DEFAULT 'member', " +
		"`joined_at` DATETIME NULL DEFAULT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`kin_name`, `role_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `kin_friend` (" +
		"`kin_name` VARCHAR(32) NOT NULL, " +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`friend_role` VARCHAR(32) NOT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`kin_name`, `role_name`, `friend_role`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `tong` (" +
		"`tong_name` VARCHAR(32) NOT NULL, " +
		"`leader_role` VARCHAR(32) NOT NULL DEFAULT '', " +
		"`created_at` DATETIME NULL DEFAULT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`tong_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `tong_kin` (" +
		"`tong_name` VARCHAR(32) NOT NULL, " +
		"`kin_name` VARCHAR(32) NOT NULL, " +
		"`office` VARCHAR(16) NOT NULL DEFAULT 'kin', " +
		"`joined_at` DATETIME NULL DEFAULT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`tong_name`, `kin_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `state_permanent` (" +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`signet_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`faction_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`newbie_gear_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`horse_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`ext_bags_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`skill_alloc_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`aura_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`kin_created_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`tong_joined_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`role_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `state_monthly` (" +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`item` VARCHAR(32) NOT NULL, " +
		"`last_action_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, " +
		"`expires_at` TIMESTAMP NOT NULL, " +
		"PRIMARY KEY (`role_name`, `item`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `state_daily` (" +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`day` DATE NOT NULL, " +
		"`craft_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`shell_swapped` TINYINT(1) NOT NULL DEFAULT 0," +
		"`blessing_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`buyback_done` TINYINT(1) NOT NULL DEFAULT 0," +
		"`milestone_claimed` TINYINT(1) NOT NULL DEFAULT 0," +
		"`milestone_value` INT NOT NULL DEFAULT 0," +
		"`youlong_done` INT NOT NULL DEFAULT 0," +
		"`youlong_carry` INT NOT NULL DEFAULT 0," +
		"`extra` TEXT NULL," +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`role_name`, `day`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `state_hourly` (" +
		"`role_name` VARCHAR(32) NOT NULL, " +
		"`last_enhance_at` TIMESTAMP NULL DEFAULT NULL," +
		"`last_level_check_at` TIMESTAMP NULL DEFAULT NULL," +
		"`last_level_seen` INT NOT NULL DEFAULT 0," +
		"`last_repair_at` TIMESTAMP NULL DEFAULT NULL," +
		"`last_pkreset_at` TIMESTAMP NULL DEFAULT NULL," +
		"`last_inventory_check_at` TIMESTAMP NULL DEFAULT NULL," +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`role_name`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `pending_op` (" +
		"`dedup_key` VARCHAR(191) NOT NULL, " +
		"`role_name` VARCHAR(32) NOT NULL DEFAULT '', " +
		"`op_kind` VARCHAR(64) NOT NULL, " +
		"`payload` TEXT NULL, " +
		"`status` VARCHAR(16) NOT NULL DEFAULT 'PENDING', " +
		"`created_at` DATETIME NULL DEFAULT NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`dedup_key`), " +
		"KEY `idx_pending_role_status` (`role_name`, `status`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",

	"CREATE TABLE IF NOT EXISTS `activity_schedule` (" +
		"`activity` VARCHAR(32) NOT NULL, " +
		"`occurrence_id` VARCHAR(32) NOT NULL, " +
		"`enabled` TINYINT(1) NOT NULL DEFAULT 1, " +
		"`priority` INT NOT NULL DEFAULT 0, " +
		"`days` VARCHAR(128) NOT NULL, " +
		// [FIX_SCHEDULE_FROM_DB 2026-09-06] Ba cột dưới đây để bảng chứa ĐỦ một
		// mốc lịch, không mất mát so với activity-schedule.json: ngày dương lịch
		// cố định (dates) và hai mốc dẫn trước (drain_lead/reserve_lead). Thiếu
		// chúng thì không thể dựng lại lịch từ DB, và DB không thể là nguồn chính.
		"`dates` VARCHAR(255) NOT NULL DEFAULT '', " +
		"`drain_lead` VARCHAR(16) NOT NULL DEFAULT '', " +
		"`reserve_lead` VARCHAR(16) NOT NULL DEFAULT '', " +
		"`start_time` VARCHAR(8) NOT NULL, " +
		"`duration_minutes` INT NOT NULL, " +
		"`transition_json` TEXT NOT NULL, " +
		"`party_required` TINYINT(1) NOT NULL DEFAULT 1, " +
		"`allow_qiankun` TINYINT(1) NOT NULL DEFAULT 0, " +
		"`allow_teleport` TINYINT(1) NOT NULL DEFAULT 0, " +
		"`allow_carriage` TINYINT(1) NOT NULL DEFAULT 0, " +
		"`allow_mount` TINYINT(1) NOT NULL DEFAULT 0, " +
		"`allow_mount_combat` TINYINT(1) NOT NULL DEFAULT 0, " +
		// [FIX_TRAVEL_MODE_WIDTH 2026-09-06] VARCHAR(16) là quá hẹp: nhãn dài
		// nhất mà partyTravelModeLabel sinh ra là "onfoot_or_mount_no_combat"
		// (25 ký tự, đúng luật đi bộ/cưỡi ngựa của TONG_KIM). Hẹp thì MySQL trả
		// Error 1406 ngay ở lượt import lịch hoạt động, và cả tiến trình chết
		// trước khi có con bot nào lên.
		"`travel_mode` VARCHAR(32) NOT NULL DEFAULT 'onfoot', " +
		// [FIX_ACTIVITY_JOIN_MARK 2026-09-06] Ngày gần nhất bot đã báo danh mốc
		// này. Sang ngày mới là tự "chưa tham gia" — không cần job reset.
		"`joined_date` DATE NULL, " +
		"`joined_at` DATETIME NULL, " +
		"`updated_at` TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, " +
		"PRIMARY KEY (`activity`, `occurrence_id`)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
}

// schemaAlterDDL là các thay đổi KIỂU CỘT cho DB đã tạo từ bản trước. Chạy sau
// schemaDDL (bảng chắc chắn đã tồn tại). Mỗi câu MODIFY về đúng kiểu đích nên
// idempotent — chạy lại không đổi dữ liệu, không cần bảng đánh dấu phiên bản.
var schemaAlterDDL = []string{
	// [FIX_TRAVEL_MODE_WIDTH 2026-09-06] DB tạo trước bản này có travel_mode
	// VARCHAR(16); nhãn "onfoot_or_mount_no_combat" (25 ký tự) của TONG_KIM
	// ném Error 1406 và giết luôn tiến trình lúc import lịch hoạt động.
	"ALTER TABLE `activity_schedule` MODIFY `travel_mode` VARCHAR(32) NOT NULL DEFAULT 'onfoot'",
}

// schemaColumns là các CỘT phải có trên bảng đã tạo từ bản trước. MySQL 5.5
// không có "ADD COLUMN IF NOT EXISTS" nên migrate() hỏi information_schema
// trước rồi mới thêm — vẫn idempotent, chạy lại không lỗi.
var schemaColumns = []struct {
	Table  string
	Column string
	DDL    string
}{
	{"state_party_activity", "leader_arrived_seq",
		"ALTER TABLE `state_party_activity` ADD COLUMN `leader_arrived_seq` BIGINT UNSIGNED NOT NULL DEFAULT 0"},
	// [FIX_SCHEDULE_FROM_DB 2026-09-06] Bổ sung cho DB tạo trước bản này.
	{"activity_schedule", "dates",
		"ALTER TABLE `activity_schedule` ADD COLUMN `dates` VARCHAR(255) NOT NULL DEFAULT '' AFTER `days`"},
	{"activity_schedule", "drain_lead",
		"ALTER TABLE `activity_schedule` ADD COLUMN `drain_lead` VARCHAR(16) NOT NULL DEFAULT '' AFTER `dates`"},
	{"activity_schedule", "reserve_lead",
		"ALTER TABLE `activity_schedule` ADD COLUMN `reserve_lead` VARCHAR(16) NOT NULL DEFAULT '' AFTER `drain_lead`"},
	// [FIX_ACTIVITY_JOIN_MARK 2026-09-06] Dấu "đã báo danh" của NGÀY nào. So
	// joined_date với hôm nay là biết mốc này hôm nay đã vào chưa — sang ngày
	// mới ngày lệch nên tự coi là chưa tham gia, không cần job reset nửa đêm.
	{"activity_schedule", "joined_date",
		"ALTER TABLE `activity_schedule` ADD COLUMN `joined_date` DATE NULL"},
	{"activity_schedule", "joined_at",
		"ALTER TABLE `activity_schedule` ADD COLUMN `joined_at` DATETIME NULL"},
}

// openServerDB mở connection tới MySQL server (chưa chọn schema) với thông số
// đọc từ ini của GameServer. Dùng cho bước CREATE DATABASE.
func openServerDB(source SourceConfig, timeout time.Duration) (*sql.DB, error) {
	driverConfig := mysql.Config{
		User:                 source.UserName,
		Passwd:               source.Password,
		Net:                  "tcp",
		Addr:                 net.JoinHostPort(source.Server, fmt.Sprintf("%d", source.Port)),
		AllowNativePasswords: true,
		Timeout:              timeout,
		ReadTimeout:          timeout,
		WriteTimeout:         timeout,
	}
	db, err := sql.Open("mysql", driverConfig.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("open mysql server %s:%d: %w", source.Server, source.Port, err)
	}
	return db, nil
}

// createSchema tạo DB state nếu chưa có, dùng chính connection của server.
func createSchema(db *sql.DB, schema string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// Tên schema được nội sinh (hằng số/go imposed), không phải đầu vào tự do
	// của người dùng qua API, nên dùng backquote an toàn.
	query := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` "+
		"CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", schema)
	if _, err := db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("create database %s: %w", schema, err)
	}
	return nil
}

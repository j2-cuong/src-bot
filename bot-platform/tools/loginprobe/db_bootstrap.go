package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"

	"kiemthe/bot-platform/bot-runtime/gamestate"
	"kiemthe/bot-platform/bot-runtime/registration"
)

// [FIX_DB_AUTOPROVISION 2026-09-06] Vì sao có file này: cài server mới xong,
// MySQL chỉ có sẵn user quản trị của GameServer (khai trong [WebjxDatabase] của
// GS1servercfg.ini). User riêng của bot nếu có khai trong env thì CHƯA TỒN TẠI,
// nên loginprobe chết ngay ở bước kết nối DB tài khoản:
//
//	STARTUP_ERROR error="connect account database: Error 1045 (28000):
//	Access denied for user 'bot_writer'@'localhost' (using password: YES)"
//
// Trước đây vận hành phải tự gõ CREATE USER + GRANT thì bot mới lên được — đúng
// loại việc máy tự làm được, vì credential quản trị ĐÃ NẰM SẴN trong ini của
// server (chính là nguồn mà tầng gamestate đang dùng). Nay bot TỰ KIỂM TRA khi
// khởi động, KHÔNG có công tắc nào phải khai thêm:
//
//	1) env BOT_DB_* khai đủ và đăng nhập được  → dùng luôn;
//	2) env khai user riêng nhưng MySQL từ chối → tự tạo user đó + cấp quyền
//	   bằng credential quản trị trong ini rồi thử lại;
//	3) không khai env, hoặc (2) không làm được → dùng thẳng tài khoản trong
//	   config của server ([WebjxDatabase]) — nguồn mặc định, không cần khai gì.
//
// Idempotent: chạy lại nhiều lần không sinh gì thêm (luật core §3).
//
// Ràng buộc an toàn cố ý:
//   - CHỈ tự tạo user khi lỗi là access-denied (1045). Lỗi khác (MySQL chết,
//     sai port) không được đụng tới quyền hạn.
//   - CHỈ khi DB tài khoản nằm trên CÙNG MỘT MySQL với ini của server và là máy
//     nội bộ. DB ở máy khác là việc của người quản trị, không tự động.
//   - KHÔNG BAO GIỜ đụng vào user quản trị hay root (xem guard bên dưới):
//     nhỡ tay đặt BOT_DB_USER=root thì không được phép đổi mật khẩu root.
//   - Không ghi user/host/database/mật khẩu vào log, cùng chính sách với
//     [FIX_DB_CREDENTIAL_LOG 2026-09-05] ở gamestate.go.

// dbAutoProvisionTimeout là hạn chờ cho cả lượt tạo user: chạy lúc khởi động,
// không được treo tiến trình nếu MySQL lờ đờ.
const dbAutoProvisionTimeout = 15 * time.Second

// accountDatabaseGrants là bộ quyền tối thiểu bot cần trên DB tài khoản:
// SELECT/INSERT/UPDATE cho bảng account (registration.Ensure), CREATE/INDEX/
// ALTER cho bảng bot_runtime_state mà chính bot tự tạo. KHÔNG cấp DELETE hay
// DROP: bot không có việc gì phải xóa tài khoản người chơi.
const accountDatabaseGrants = "SELECT, INSERT, UPDATE, CREATE, INDEX, ALTER"

// serverAccountConfig đọc tài khoản DB nằm sẵn trong config của server
// ([WebjxDatabase] của GS1servercfg.ini) thành cấu hình kết nối DB tài khoản.
// Đây là NGUỒN MẶC ĐỊNH: server đã khai đủ host/port/user/pass/database, bot
// không phải khai lại lần nữa trong env.
func serverAccountConfig() (registration.Config, string, error) {
	iniPath, err := resolveGameStateIniPath()
	if err != nil {
		return registration.Config{}, "", err
	}
	source, err := gamestate.ReadSourceConfig(iniPath)
	if err != nil {
		return registration.Config{}, iniPath, err
	}
	return registration.Config{
		Host:     source.Server,
		Port:     source.Port,
		User:     source.UserName,
		Password: source.Password,
		Database: source.Database,
	}, iniPath, nil
}

// openAccountRegistrar mở kết nối DB tài khoản, tự xoay xở cho tới khi vào được:
//
//  1. env BOT_DB_* (nếu khai đủ) — giữ nguyên cách gói cũ đang chạy;
//  2. env khai user riêng mà MySQL từ chối ⇒ tự tạo user + cấp quyền bằng
//     credential quản trị trong ini của server, rồi thử lại;
//  3. hết đường ⇒ dùng thẳng tài khoản trong config của server.
//
// Không có khóa env nào phải khai thêm cho luồng này.
func openAccountRegistrar() (*registration.Registrar, registration.Config, error) {
	envConfig, envErr := registrationConfigFromEnvironment()
	iniConfig, iniPath, iniErr := serverAccountConfig()

	if envErr == nil {
		registrar, err := registration.New(envConfig)
		if err == nil {
			fmt.Printf("ACCOUNT_DB_SOURCE source=%q\n", "env")
			return registrar, envConfig, nil
		}
		provisioned, provisionErr := provisionAccountDatabaseUser(envConfig, err)
		if provisioned {
			retryRegistrar, retryErr := registration.New(envConfig)
			if retryErr == nil {
				fmt.Printf("ACCOUNT_DB_SOURCE source=%q provisioned=true\n", "env")
				return retryRegistrar, envConfig, nil
			}
			err = retryErr
		} else if provisionErr != nil {
			reportAutoProvisionFailure(envConfig, provisionErr)
		}
		if iniErr != nil {
			return nil, registration.Config{}, err
		}
		// Vẫn còn một đường: tài khoản của chính server. Bot chạy được là ưu
		// tiên số một — sai credential trong env không đáng để cả fleet nằm im.
		fmt.Fprintf(os.Stderr, "ACCOUNT_DB_ENV_REJECTED error=%q fallback=%q\n",
			clean(err), "server_ini")
	} else if iniErr != nil {
		return nil, registration.Config{}, fmt.Errorf(
			"%w (và không đọc được tài khoản DB trong config server: %v)", envErr, iniErr)
	}

	registrar, err := registration.New(iniConfig)
	if err != nil {
		return nil, registration.Config{}, err
	}
	// Chỉ ghi nguồn cấu hình, không ghi host/user/database (chính sách
	// [FIX_DB_CREDENTIAL_LOG 2026-09-05]).
	fmt.Printf("ACCOUNT_DB_SOURCE source=%q ini=%q\n", "server_ini", iniPath)
	return registrar, iniConfig, nil
}

// isAccessDenied nhận diện Error 1045 (sai user/mật khẩu) của MySQL.
func isAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1045
	}
	message := err.Error()
	return strings.Contains(message, "1045") && strings.Contains(strings.ToLower(message), "access denied")
}

// isLocalHost cho biết địa chỉ có trỏ về chính máy này không.
func isLocalHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "", "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// provisionAccountDatabaseUser tạo user MySQL của bot bằng credential quản trị
// đọc từ ini của GameServer. Trả về true khi đã tạo/cập nhật xong và người gọi
// nên thử kết nối lại. (false, nil) nghĩa là "không thuộc diện tự xử lý".
func provisionAccountDatabaseUser(config registration.Config, cause error) (bool, error) {
	if !isAccessDenied(cause) {
		return false, nil
	}
	if !isLocalHost(config.Host) {
		// DB ở máy khác: không tự ý sửa quyền trên hệ thống người khác quản.
		return false, nil
	}

	iniPath, err := resolveGameStateIniPath()
	if err != nil {
		return false, fmt.Errorf("tìm ini của GameServer để lấy credential quản trị: %w", err)
	}
	admin, err := gamestate.ReadSourceConfig(iniPath)
	if err != nil {
		return false, err
	}
	if !isLocalHost(admin.Server) || admin.Port != config.Port {
		// Ini trỏ sang một MySQL khác với DB tài khoản của bot: tạo user bên
		// đó cũng không giúp bot vào được, và có thể sửa nhầm hệ thống khác.
		return false, fmt.Errorf("ini %q trỏ MySQL khác với BOT_DB_HOST/BOT_DB_PORT", iniPath)
	}

	botUser := strings.TrimSpace(config.User)
	if botUser == "" {
		return false, errors.New("BOT_DB_USER rỗng")
	}
	// Guard: không bao giờ đụng tới user quản trị. Nếu env đang khai chính user
	// quản trị (hoặc root) thì lỗi 1045 là do MẬT KHẨU SAI, và việc đặt lại mật
	// khẩu root là quyết định của con người, không phải của bot.
	if strings.EqualFold(botUser, admin.UserName) || strings.EqualFold(botUser, "root") {
		return false, fmt.Errorf("BOT_DB_USER đang là user quản trị — sửa BOT_DB_PASSWORD, không tự đổi mật khẩu")
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbAutoProvisionTimeout)
	defer cancel()

	db, err := openAdminConnection(ctx, admin)
	if err != nil {
		return false, err
	}
	defer db.Close()

	// Cùng một cái tên user, MySQL phân biệt theo host. Kết nối TCP tới
	// 127.0.0.1 có thể khớp dòng 'localhost' hoặc '127.0.0.1' tùy cách MySQL
	// phân giải tên máy khách, nên tạo cả hai cho chắc.
	hosts := []string{"localhost", "127.0.0.1"}
	for _, host := range hosts {
		if err := ensureUser(ctx, db, botUser, host, config.Password); err != nil {
			return false, err
		}
		if err := grantOnDatabase(ctx, db, botUser, host, config.Database); err != nil {
			return false, err
		}
	}
	if _, err := db.ExecContext(ctx, "FLUSH PRIVILEGES"); err != nil {
		return false, fmt.Errorf("flush privileges: %w", err)
	}

	// Không in user/host/database: cùng chính sách credential với gamestate.go.
	fmt.Printf("DB_AUTOPROVISION_OK source_ini=%q grants=%q hosts=%d\n",
		iniPath, accountDatabaseGrants, len(hosts))
	return true, nil
}

// openAdminConnection mở kết nối bằng credential quản trị của GameServer.
// Không chọn DB mặc định: chỉ cần chạy CREATE USER/GRANT.
func openAdminConnection(ctx context.Context, admin gamestate.SourceConfig) (*sql.DB, error) {
	driverConfig := mysql.Config{
		User:                 admin.UserName,
		Passwd:               admin.Password,
		Net:                  "tcp",
		Addr:                 net.JoinHostPort(admin.Server, fmt.Sprintf("%d", admin.Port)),
		AllowNativePasswords: true,
		Timeout:              dbAutoProvisionTimeout,
		ReadTimeout:          dbAutoProvisionTimeout,
		WriteTimeout:         dbAutoProvisionTimeout,
	}
	db, err := sql.Open("mysql", driverConfig.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("mở kết nối quản trị: %w", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		// Credential quản trị trong ini cũng sai: đây là việc của con người.
		return nil, fmt.Errorf("kết nối bằng credential [WebjxDatabase] của server: %w", err)
	}
	return db, nil
}

// ensureUser tạo user nếu chưa có, và đặt đúng mật khẩu env khai báo nếu đã có.
// Đặt lại mật khẩu là CÓ CHỦ Ý: user này là của riêng bot (guard ở trên đã loại
// user quản trị/root), và env chính là nguồn sự thật cho mật khẩu của nó.
func ensureUser(ctx context.Context, db *sql.DB, user, host, password string) error {
	var count int
	err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM `mysql`.`user` WHERE `User` = ? AND `Host` = ?", user, host).Scan(&count)
	if err != nil {
		return fmt.Errorf("kiểm tra user MySQL: %w", err)
	}
	if count == 0 {
		statement := "CREATE USER " + quoteAccount(user, host) + " IDENTIFIED BY " + quoteString(password)
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("tạo user MySQL cho bot: %w", err)
		}
		return nil
	}

	// User đã có nhưng đăng nhập vẫn 1045 ⇒ mật khẩu lệch. Cú pháp đổi mật khẩu
	// khác nhau theo phiên bản: ALTER USER có từ 5.6/5.7 trở đi, MySQL 5.5 (bản
	// server đang chạy) chỉ có SET PASSWORD ... = PASSWORD(...).
	alter := "ALTER USER " + quoteAccount(user, host) + " IDENTIFIED BY " + quoteString(password)
	if _, err := db.ExecContext(ctx, alter); err == nil {
		return nil
	}
	legacy := "SET PASSWORD FOR " + quoteAccount(user, host) + " = PASSWORD(" + quoteString(password) + ")"
	if _, err := db.ExecContext(ctx, legacy); err != nil {
		return fmt.Errorf("đặt lại mật khẩu user MySQL của bot: %w", err)
	}
	return nil
}

// grantOnDatabase cấp đúng bộ quyền tối thiểu trên DB tài khoản.
func grantOnDatabase(ctx context.Context, db *sql.DB, user, host, database string) error {
	statement := "GRANT " + accountDatabaseGrants + " ON " + quoteIdentifier(database) + ".* TO " +
		quoteAccount(user, host)
	if _, err := db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("cấp quyền trên DB tài khoản: %w", err)
	}
	return nil
}

// quoteAccount dựng 'user'@'host'. GRANT/CREATE USER không nhận placeholder nên
// phải tự escape — mọi giá trị đều từ env/ini của người vận hành.
func quoteAccount(user, host string) string {
	return quoteString(user) + "@" + quoteString(host)
}

func quoteString(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	return "'" + replacer.Replace(value) + "'"
}

func quoteIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

// reportAutoProvisionFailure ghi lý do không tự tạo được user, kèm câu lệnh SQL
// để vận hành gõ tay. KHÔNG in mật khẩu — chỗ đó để người gõ điền.
func reportAutoProvisionFailure(config registration.Config, err error) {
	fmt.Fprintf(os.Stderr, "DB_AUTOPROVISION_SKIPPED error=%q\n", clean(err))
	fmt.Fprintf(os.Stderr, "DB_AUTOPROVISION_HINT hint=%q\n",
		"Tạo tay trong MySQL: CREATE USER '<BOT_DB_USER>'@'localhost' IDENTIFIED BY '<BOT_DB_PASSWORD>'; "+
			"GRANT "+accountDatabaseGrants+" ON `"+config.Database+"`.* TO '<BOT_DB_USER>'@'localhost'; FLUSH PRIVILEGES;")
}

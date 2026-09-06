package main

import (
	"fmt"
	"os"
	"strings"
)

// [FIX_STARTUP_HINT 2026-09-06] Vì sao có file này: loginprobe là console app,
// mở bằng double-click thì lỗi in ra rồi cửa sổ đóng ngay — vận hành chỉ thấy
// "bật lên là tắt luôn" chứ không đọc được gì. Trước đây STARTUP_ERROR chỉ in
// nguyên văn lỗi driver MySQL ("Error 1045 ... Access denied for user
// 'bot_writer'"), không nói phải làm gì. Ở đây dịch các lỗi khởi động ĐÃ GẶP
// THẬT thành hướng dẫn hành động, và giữ cửa sổ lại khi chạy tương tác.

// startupHintFor trả về hướng dẫn xử lý cho một lỗi khởi động đã biết mặt.
// Chuỗi rỗng nghĩa là chưa có hướng dẫn riêng.
func startupHintFor(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "connect account database") && strings.Contains(message, "1045"):
		// [FIX_DB_AUTOPROVISION 2026-09-06] Tới được đây nghĩa là CẢ BA đường
		// đều hỏng: env sai, không tự tạo được user, và tài khoản trong config
		// của server cũng không vào được (xem db_bootstrap.go). Gần như chắc
		// chắn [WebjxDatabase] trong GS1servercfg.ini đang sai mật khẩu.
		return "DB tài khoản từ chối đăng nhập, và bot cũng KHÔNG tự tạo được user. " +
			"Kiểm tra [WebjxDatabase] trong GS1servercfg.ini (UserName/Password) — " +
			"đó là tài khoản bot mượn để tạo user cho mình; " +
			"hoặc sửa BOT_DB_USER/BOT_DB_PASSWORD trong loginprobe.env cho đúng."
	case strings.Contains(lower, "connect account database"),
		strings.Contains(lower, "open account database"):
		return "Không kết nối được DB tài khoản. Kiểm tra MySQL đang chạy, " +
			"BOT_DB_HOST/BOT_DB_PORT/BOT_DB_NAME trong loginprobe.env."
	case strings.Contains(lower, "gs1servercfg.ini not found"):
		return "Không tìm thấy GS1servercfg.ini (nguồn connection DB state). " +
			"Khai báo BOT_GS_INI=<đường dẫn tuyệt đối tới GS1servercfg.ini> " +
			"trong loginprobe.env, hoặc đặt gói chạy cạnh thư mục Gameserver."
	case strings.Contains(lower, "open game state store"):
		return "Không mở được DB state (wsjx_botstate). Kiểm tra MySQL và " +
			"[WebjxDatabase] trong GS1servercfg.ini. Muốn tạm chạy KHÔNG có DB " +
			"state thì đặt BOT_GS_STATE_OPTIONAL=true (tiến độ sẽ không lưu lại)."
	case strings.Contains(lower, "address already in use"),
		strings.Contains(lower, "only one usage of each socket address"):
		return "Cổng đang bị chiếm — còn một loginprobe khác đang chạy, " +
			"hoặc đổi BOT_ADMIN_BASE_PORT/BOT_PPROF_ADDR."
	}
	return ""
}

// reportStartupError in lỗi khởi động kèm hướng dẫn. Tách riêng để mọi nhánh
// os.Exit(2) trong main dùng chung một định dạng.
func reportStartupError(err error) {
	fmt.Fprintf(os.Stderr, "STARTUP_ERROR error=%q\n", clean(err))
	if hint := startupHintFor(err); hint != "" {
		fmt.Fprintf(os.Stderr, "STARTUP_ERROR_HINT hint=%q\n", hint)
	}
}

package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"kiemthe/bot-platform/bot-runtime/botlog"
)

// installConsoleFilter thay os.Stdout bằng đầu ghi của một pipe, rồi lọc lại
// từng dòng trước khi in ra màn hình thật.
//
// Lý do cần một bộ lọc TOÀN CỤC thay vì sửa từng chỗ gọi fmt.Printf: có hơn 30
// điểm in trực tiếp rải khắp main.go/controller.go/application.go/runtime.go,
// cộng với mọi dòng Event()/Debug() của botlog.Logger (chạy mỗi nhịp Tick cho
// từng bot — đây mới là nguồn spam "move, xin càn khôn, mặc đồ"). Chặn ở một
// chỗ duy nhất, ngay chỗ ghi ra file descriptor thật, là cách duy nhất không
// phải sửa từng nơi mà vẫn chắc chắn không sót.
//
// KHÔNG đụng tới os.Stderr: mọi Logger.Error(...) và mọi lỗi ghi thẳng bằng
// fmt.Fprintf(os.Stderr, ...) vẫn ra màn hình y như cũ — đúng yêu cầu "log lỗi
// của các phase khác được phép in".
func installConsoleFilter() {
	real := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		// Không lọc được thì thà in nguyên xi còn hơn im lặng mất hết log.
		return
	}
	os.Stdout = writer
	botlog.SetConsoleFilter(consoleLineAllowed)

	go func() {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if consoleLineAllowed(line) {
				fmt.Fprintln(real, line)
			}
		}
	}()
}

// consoleLineAllowed cho biết một dòng log có được phép lên màn hình không.
//
// Giữ log tổ chức, đăng nhập và toàn bộ luồng vật phẩm cần quan sát. Bộ lọc nằm
// ngay trước stdout thật, nên cả màn hình lẫn file redirect đều nhận cùng tập
// dòng đã lọc; các prefix tần suất cao như di chuyển vẫn bị bỏ.
//
// Mọi dòng trong codebase đều theo khuôn "TÊN_SỰ_KIỆN khoá=giá_trị ...", nên so
// khớp đúng TỪ ĐẦU TIÊN là đủ, không cần phân tích cả dòng.
func consoleLineAllowed(line string) bool {
	name := consoleEventName(line)
	if name == "ORG_CALLBACK_UNSTRUCTURED" {
		return false
	}
	if name == "ORG_CALLBACK" {
		return strings.Contains(line, " name=Kin:") ||
			strings.Contains(line, " name=Tong:") ||
			strings.Contains(line, " name=\"Kin:") ||
			strings.Contains(line, " name=\"Tong:")
	}
	switch {
	case strings.HasPrefix(name, "ORG_"),
		strings.HasPrefix(name, "ORGANIZATION"),
		strings.HasPrefix(name, "ACTIVATION_"),
		strings.HasPrefix(name, "LICENSE_"),
		strings.HasPrefix(name, "BOT_TEAM_DISMISS"),
		strings.HasPrefix(name, "BOT_OPERATIONS"),
		strings.HasPrefix(name, "CRAFT_"),
		strings.HasPrefix(name, "DAILY_RESOURCE_"),
		strings.HasPrefix(name, "SHELL_TRADE_"),
		strings.HasPrefix(name, "FORGE_"),
		strings.HasPrefix(name, "REPAIR_"),
		strings.HasPrefix(name, "ITEM_"),
		strings.HasPrefix(name, "EQUIP_"),
		strings.HasPrefix(name, "TEAM_INVITE_"),
		strings.HasPrefix(name, "TEAM_JOIN_REQUEST"):
		return true
	}
	switch name {
	case "Usage:", "loginprobe.exe":
		return true
	case "LOGIN_OK", "GAME_ENTER_OK", "ADMIN_API_OK", "BOT_COMMAND_QUEUE_OK", "BOT_COMMAND_OK",
		"CRAFT_CATALOG_OK", "CRAFT_VENDOR_SETTING_OK":
		return true
	// Vòng đời kết nối của một phiên: cần để thấy một tài khoản có đang
	// RỚT MẠNG RỒI NỐI LẠI LIÊN TỤC hay không — nếu không thấy dòng nào ở đây
	// mà phase 3 cũng đứng im thì đó là bằng chứng phiên vẫn sống, cứ đang chờ
	// server; ngược lại thấy lặp đi lặp lại thì đó mới đúng là đầu mối kẹt.
	// Không phải log tần suất cao (một dòng mỗi lần kết nối, không phải mỗi
	// nhịp Tick) nên không tính là "spam" mà bản lọc này được lập ra để chặn.
	case "ACCOUNT_CONNECT_START", "RECONNECT_SCHEDULED":
		return true
	// [FIX_DB_AUTOPROVISION 2026-09-06] Mỗi dòng chỉ in MỘT LẦN lúc khởi động và
	// trả lời đúng câu hỏi "bot đang vào DB bằng tài khoản nào" — thiếu nó thì
	// lúc DB trục trặc phải đoán. Không phải log theo nhịp Tick nên không spam.
	case "ACCOUNT_DB_SOURCE", "DB_AUTOPROVISION_OK":
		return true
	// [FIX_SCHEDULE_FROM_DB 2026-09-06] Lịch hoạt động nay lấy từ DB: hai dòng
	// một-lần này là bằng chứng DUY NHẤT cho biết bot đang chạy theo lịch nào
	// (nguồn, revision, chữ ký) — thiếu thì sửa giờ trong AutoStart xong không
	// có cách nào biết bot đã nhận hay chưa.
	case "PHASE7_SCHEDULE_OK", "GAMESTATE_SCHEDULE_SEED_OK":
		return true
	// [FIX_SERVER_TIMER_CHECK 2026-09-06] Một dòng lúc khởi động, và
	// [FIX_ACTIVITY_JOIN_MARK] một dòng mỗi lần vào/nghỉ hoạt động — thưa, và
	// đúng cái vận hành cần thấy để biết bot có đi hoạt động hay không.
	case "SERVER_TIMER_OK", "ACTIVITY_JOIN_MARK",
		"ACTIVITY_TRAFFIC_PAUSED", "ACTIVITY_TRAFFIC_RESUMED":
		return true
	}
	return false
}

func consoleEventName(line string) string {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return ""
	}
	if strings.HasPrefix(fields[0], "ts=") && len(fields) > 1 {
		return fields[1]
	}
	return fields[0]
}

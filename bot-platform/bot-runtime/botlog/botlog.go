// Package botlog ghi log dạng "SỰ_KIỆN khoá=giá_trị" cho toàn bộ hành vi bot.
//
// Chưa có file test nào cho phần hành vi, nên log CHÍNH LÀ công cụ kiểm chứng:
// mỗi quyết định và mỗi gói gửi đi đều phải để lại dấu vết đủ để dựng lại
// chuyện gì đã xảy ra khi chạy thật trên server.
package botlog

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Logger gắn sẵn tên tài khoản và nhân vật vào mọi dòng log, để chạy nhiều bot
// cùng lúc vẫn tách được ai làm gì.
type Logger struct {
	account string
	role    string
	mu      *sync.Mutex
	// verbose bật thêm các log tần suất cao (từng gói, từng bước di chuyển).
	verbose bool
}

// sharedMutex bảo đảm các dòng log từ nhiều bot không xen kẽ vào nhau.
var sharedMutex = &sync.Mutex{}

// New tạo logger cho một phiên bot.
func New(account, role string, verbose bool) *Logger {
	return &Logger{account: account, role: role, mu: sharedMutex, verbose: verbose}
}

// WithRole trả về logger mới đã biết tên nhân vật, dùng sau khi chọn nhân vật xong.
func (l *Logger) WithRole(role string) *Logger {
	return &Logger{account: l.account, role: role, mu: l.mu, verbose: l.verbose}
}

// Verbose cho biết log chi tiết có đang bật hay không, để nơi gọi khỏi phải
// dựng chuỗi tốn kém khi không cần.
func (l *Logger) Verbose() bool {
	return l.verbose
}

// Event ghi một sự kiện bình thường ra stdout.
func (l *Logger) Event(event string, keyValues ...any) {
	l.write(os.Stdout, event, keyValues...)
}

// Debug ghi một sự kiện chi tiết, chỉ khi bật chế độ verbose.
func (l *Logger) Debug(event string, keyValues ...any) {
	if !l.verbose {
		return
	}
	l.write(os.Stdout, event, keyValues...)
}

// Error ghi một sự kiện lỗi ra stderr.
func (l *Logger) Error(event string, keyValues ...any) {
	l.write(os.Stderr, event, keyValues...)
}

// write dựng dòng log và ghi ra đích đã cho.
func (l *Logger) write(target *os.File, event string, keyValues ...any) {
	var builder strings.Builder
	builder.WriteString(event)
	builder.WriteString(" account=")
	builder.WriteString(l.account)
	if l.role != "" {
		builder.WriteString(" role=")
		builder.WriteString(l.role)
	}
	for index := 0; index+1 < len(keyValues); index += 2 {
		fmt.Fprintf(&builder, " %v=%v", keyValues[index], keyValues[index+1])
	}
	builder.WriteByte('\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprint(target, builder.String())
}

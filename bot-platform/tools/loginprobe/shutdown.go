package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// shutdownSentinelName là tên tệp "cờ dừng" đặt cạnh loginprobe.exe.
//
// Vì sao cần một tệp thay vì tín hiệu: worker do supervisor start bằng
// Process.Start với luồng console được chuyển hướng, nên nó KHÔNG dùng chung
// console với cửa sổ .bat. Đóng cửa sổ .bat chỉ giết PowerShell; không có
// Ctrl+C nào tới được worker, và Windows không có SIGTERM gửi được từ tiến
// trình khác. Kết quả là loginprobe.exe sống sót và phải tắt tay bằng Task
// Manager. Một tệp cờ mà mọi shard cùng theo dõi là kênh dừng duy nhất chạy
// được ở đây mà không cần quyền đặc biệt.
const shutdownSentinelName = "loginprobe.stop"

// shutdownSentinelPollInterval là nhịp kiểm tra cờ dừng. Một giây là đủ nhanh
// để người dùng không phải chờ, và đủ thưa để không tốn IO đáng kể.
const shutdownSentinelPollInterval = time.Second

// shutdownSentinelPath trả về đường dẫn cờ dừng dùng chung cho MỌI shard.
// Không thêm hậu tố shard: một lần yêu cầu dừng phải tắt cả fleet.
func shutdownSentinelPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), shutdownSentinelName), nil
}

// watchShutdownSentinel gọi requestStop khi cờ dừng xuất hiện.
//
// Không tự xoá tệp: mọi shard phải nhìn thấy cùng một cờ. Supervisor chính là
// bên duy nhất được dọn nó, sau khi đã thoát vòng restart và mọi worker đã tắt.
func watchShutdownSentinel(ctx context.Context, requestStop func()) {
	path, err := shutdownSentinelPath()
	if err != nil {
		fmt.Fprintf(stderrTarget, "SHUTDOWN_SENTINEL_DISABLED error=%q\n", clean(err))
		return
	}
	ticker := time.NewTicker(shutdownSentinelPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := os.Stat(path); err != nil {
				continue
			}
			fmt.Printf("SHUTDOWN_SENTINEL_OBSERVED path=%q action=graceful_stop\n", path)
			requestStop()
			return
		}
	}
}

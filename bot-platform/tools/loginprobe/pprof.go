//go:build !release

package main

// [FIX_PPROF_RELEASE 2026-09-12] Chỉ biên dịch listener chẩn đoán cho profile
// !release; artifact release dùng stub no-op trong pprof_release.go.
import (
	"fmt"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"strconv"
	"strings"
	"time"
)

// startPprofListener mở cổng chẩn đoán Go pprof khi (và chỉ khi) biến môi
// trường BOT_PPROF_ADDR được đặt, ví dụ BOT_PPROF_ADDR=127.0.0.1:6170.
//
// VÌ SAO CẦN: câu hỏi "loginprobe ăn 80% CPU vì điều phối nhân vật hay vì
// luồng ghi log" KHÔNG trả lời được bằng đọc code một cách chắc chắn — đo được
// thì có ngay: go tool pprof http://<addr>/debug/pprof/profile?seconds=30 khi
// hạm đội đang chạy đủ tải. Đã loại trừ ghi log bằng số đo: BOT_LOG_PIPELINE_
// SUMMARY cho thấy ~2.200 dòng/phút (~37 dòng/s), rẻ hơn nhiều so với 80% CPU;
// phần việc còn lại nằm ở vòng Tick của 300 phiên, và profile là thứ nói rõ
// hàm nào đốt bao nhiêu.
//
// Mặc định TẮT (không ai khai báo biến thì không mở cổng nào), chỉ lắng nghe
// loopback, và không ảnh hưởng tới luồng chạy của hạm đội.
func startPprofListener() (func(), error) {
	configured := strings.TrimSpace(os.Getenv("BOT_PPROF_ADDR"))
	if configured == "" {
		return func() {}, nil
	}
	address, err := shardPprofAddress(configured)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("mở cổng pprof %s: %w", address, err)
	}
	server := &http.Server{
		Handler:           http.DefaultServeMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = server.Serve(listener)
	}()
	fmt.Fprintf(os.Stderr, "PPROF_LISTENING addr=%s\n", listener.Addr().String())
	return func() {
		_ = server.Close()
	}, nil
}

// shardPprofAddress coi cổng khai báo trong BOT_PPROF_ADDR là CỔNG GỐC và cộng
// thêm chỉ số shard, giống hệt cách adminBasePort+partition.config.Index dựng
// cổng admin (application.go:157).
//
// VÌ SAO CẦN: supervisor chạy MỖI SHARD LÀ MỘT TIẾN TRÌNH loginprobe.exe
// riêng và truyền nguyên cùng một khối biến môi trường cho tất cả
// (loginprobe-supervisor.ps1, danh sách biến chuyển tiếp). Một cổng cố định
// thì shard 0 chiếm được, shard 1 trở đi net.Listen báo "address already in
// use" — và main.go:123-126 coi lỗi này là STARTUP_ERROR rồi os.Exit(2). Tức
// là bật một cờ CHẨN ĐOÁN sẽ GIẾT toàn bộ shard trừ một. Env hiện tại
// đặt BOT_SHARD_COUNT=1 nên chưa cắn, nhưng bản prod chạy 2 shard.
//
// Nhờ vậy một dòng env duy nhất dùng được cho mọi số shard: shard i nằm ở
// cổng gốc+i, và dòng PPROF_LISTENING ra stderr nói rõ cổng thật.
func shardPprofAddress(configured string) (string, error) {
	if runtimeShardConfig.Count <= 1 {
		return configured, nil
	}
	host, portText, err := net.SplitHostPort(configured)
	if err != nil {
		return "", fmt.Errorf("BOT_PPROF_ADDR %q phải có dạng host:port khi chạy nhiều shard: %w", configured, err)
	}
	basePort, err := strconv.Atoi(strings.TrimSpace(portText))
	if err != nil {
		return "", fmt.Errorf("BOT_PPROF_ADDR %q có cổng không phải số: %w", configured, err)
	}
	port := basePort + runtimeShardConfig.Index
	if port < 1024 || port > 65535 {
		return "", fmt.Errorf("BOT_PPROF_ADDR %q cộng shard %d ra cổng %d ngoài khoảng 1024-65535", configured, runtimeShardConfig.Index, port)
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

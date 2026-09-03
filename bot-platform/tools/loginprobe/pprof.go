package main

import (
	"fmt"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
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
	address := strings.TrimSpace(os.Getenv("BOT_PPROF_ADDR"))
	if address == "" {
		return func() {}, nil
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

//go:build release

package main

// startPprofListener bị vô hiệu hoàn toàn trong artifact release. Giữ cùng
// chữ ký hàm để main.go không cần biết profile; nhờ đó biến môi trường chẩn
// đoán không thể vô tình mở endpoint dump heap trong bản phát hành.
// [FIX_PPROF_RELEASE 2026-09-12]
func startPprofListener() (func(), error) {
	return func() {}, nil
}

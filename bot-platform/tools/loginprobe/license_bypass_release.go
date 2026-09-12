//go:build release

package main

// [FIX_DIAGNOSTIC_BYPASS 2026-09-12] Release không có khóa bypass và luôn đi
// qua licenseguard. Hàm stub giữ cùng điểm gọi để nhánh dev không lan sang prod.
func diagnosticLicenseBypassEnabled() bool { return false }

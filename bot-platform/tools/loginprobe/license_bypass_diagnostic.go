//go:build !release

package main

// [FIX_DIAGNOSTIC_BYPASS 2026-09-13] Bản diagnostic là binary !release được
// chọn riêng từ menu build, nên bypass là đặc tính compile-time của bản Dev.
// Không đọc khóa từ ENV nữa: tránh lộ tên/giá trị bypass và tránh việc build
// xong nhưng chạy trực tiếp loginprobe.exe lại rơi vào license production.
func diagnosticLicenseBypassEnabled() bool { return true }

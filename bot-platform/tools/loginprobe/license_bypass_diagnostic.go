//go:build !release

package main

import "os"

// [FIX_DIAGNOSTIC_BYPASS 2026-09-12] Dev vẫn cần chạy không license để test
// luồng game. Giữ khóa ở file build !release để nó không xuất hiện trong
// artifact production; khi lên prod chỉ cần xóa file này và biến môi trường.
const diagnosticLicenseBypassKey = "KTDEV-BYPASS-2026-LOCAL"

func diagnosticLicenseBypassEnabled() bool {
	return os.Getenv("BOT_LICENSE_BYPASS_KEY") == diagnosticLicenseBypassKey
}

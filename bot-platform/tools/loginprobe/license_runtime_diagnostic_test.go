//go:build !release

package main

import (
	"errors"
	"testing"

	"kiemthe/bot-platform/bot-runtime/licenseguard"
)

func TestDiagnosticLicenseBypass(t *testing.T) {
	// [FIX_DIAGNOSTIC_BYPASS 2026-09-13] Bypass nằm ở build tag !release,
	// không phụ thuộc khóa ENV nên chạy trực tiếp binary Dev cũng phải qua.
	t.Setenv("BOT_LICENSE_BYPASS_KEY", "")
	if err := openRuntimeLicense(); err != nil {
		t.Fatal(err)
	}
	defer closeRuntimeLicense()

	scope, maxBots, err := runtimeLicenseBotQuota()
	if err != nil {
		t.Fatal(err)
	}
	if scope != "diagnostic-local" || maxBots != diagnosticMaxBots {
		t.Fatalf("unexpected diagnostic quota: scope=%q max_bots=%d", scope, maxBots)
	}
	if err := runtimeLicenseAllowsBotSlot(scope, diagnosticMaxBots-1); err != nil {
		t.Fatalf("last diagnostic bot slot was rejected: %v", err)
	}
	if err := runtimeLicenseAllowsBotSlot(scope, diagnosticMaxBots); !errors.Is(err, licenseguard.ErrBotLimitExceeded) {
		t.Fatalf("expected bot limit error, got %v", err)
	}
}

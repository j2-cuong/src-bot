package main

import (
	"errors"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/licenseguard"
)

func TestRuntimeLicenseRequiresBotRuntimeFeature(t *testing.T) {
	base := licenseguard.Snapshot{
		QuotaScope: "KTQ1-test",
		MaxBots:    90,
		ExpiresAt:  time.Now().Add(time.Hour),
	}

	for _, test := range []struct {
		name     string
		features []string
		wantErr  bool
	}{
		{name: "bot runtime", features: []string{"BOT_RUNTIME"}},
		{name: "full alias rejected", features: []string{"FULL"}, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := base
			snapshot.Features = test.features
			_, err := runtimeLicenseVerdictFromSnapshot(snapshot, time.Now())
			if test.wantErr {
				if !errors.Is(err, licenseguard.ErrFeatureMissing) {
					t.Fatalf("expected ErrFeatureMissing, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

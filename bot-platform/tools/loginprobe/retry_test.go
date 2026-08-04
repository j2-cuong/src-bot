package main

import (
	"context"
	"testing"
	"time"

	"kiemthe/bot-platform/bot-runtime/bishop"
)

func TestLoginAdmissionCapsConcurrentAttempts(t *testing.T) {
	admission := newLoginAdmission(1, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !admission.Acquire(ctx) {
		t.Fatal("first admission was rejected")
	}
	acquired := make(chan bool, 1)
	go func() { acquired <- admission.Acquire(ctx) }()
	select {
	case <-acquired:
		t.Fatal("second attempt bypassed the one-slot admission limit")
	case <-time.After(20 * time.Millisecond):
	}
	admission.Release()
	select {
	case ok := <-acquired:
		if !ok {
			t.Fatal("second admission was rejected after the slot was released")
		}
	case <-time.After(time.Second):
		t.Fatal("second admission did not wake after release")
	}
	admission.Release()
}

func TestRetryDelayUsesExponentialBackoffAndCap(t *testing.T) {
	policy := loginPolicy{BackoffMin: time.Second, BackoffMax: 8 * time.Second}
	previous := time.Duration(0)
	for failures := 1; failures <= 8; failures++ {
		delay := policy.retryDelay(failures, "botuser01")
		if delay < previous || delay > policy.BackoffMax {
			t.Fatalf("failure %d delay = %v, previous = %v, max = %v",
				failures, delay, previous, policy.BackoffMax)
		}
		previous = delay
	}
	if previous != policy.BackoffMax {
		t.Fatalf("capped delay = %v, want %v", previous, policy.BackoffMax)
	}
}

func TestRetryDelayJitterIsDeterministicPerAccount(t *testing.T) {
	policy := loginPolicy{BackoffMin: 10 * time.Second, BackoffMax: time.Minute}
	first := policy.retryDelay(2, "botuser01")
	second := policy.retryDelay(2, "botuser01")
	if first != second {
		t.Fatalf("same account/streak produced %v then %v", first, second)
	}
	if first < 20*time.Second || first > 25*time.Second {
		t.Fatalf("jittered delay = %v, want 20s..25s", first)
	}
}

func TestPermanentFailureClassification(t *testing.T) {
	if !bishopLoginFailurePermanent(3) {
		t.Fatal("bad account/password must stop reconnecting")
	}
	if bishopLoginFailurePermanent(20) {
		t.Fatal("maintenance must remain retryable")
	}
	if !createRoleFailurePermanent(bishop.CreateRoleFailureNameFiltered) {
		t.Fatal("filtered role name must stop reconnecting")
	}
	if createRoleFailurePermanent(bishop.CreateRoleFailureUnknown) {
		t.Fatal("unknown create-role failure may be transient overload")
	}
}

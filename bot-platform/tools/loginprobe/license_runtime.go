package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"kiemthe/bot-platform/bot-runtime/licenseguard"
)

const licenseAppVersion uint32 = 1
const diagnosticMaxBots uint32 = 960

const (
	runtimeLicenseCheckInterval = 30 * time.Second
	licenseVerdictPollInterval  = 500 * time.Millisecond
	licenseTransientRetry       = 2 * time.Second
	licenseTransientGrace       = 30 * time.Second
)

type runtimeLicenseVerdict struct {
	err        error
	quotaScope string
	maxBots    uint32
	expiresAt  time.Time
	// These deadlines retain time.Now's monotonic component so wall-clock rollback cannot extend grace.
	published  time.Time
	validUntil time.Time
}

var (
	runtimeLicenseState         atomic.Pointer[licenseguard.Guard]
	runtimeLicenseMonitorCancel context.CancelFunc
	runtimeLicenseMonitorDone   chan struct{}
	runtimeLicenseVerdictState  atomic.Pointer[runtimeLicenseVerdict]
)

func handleLicenseCommand(arguments []string) (bool, error) {
	if len(arguments) == 0 {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(arguments[0])) {
	case "--machine-request", "--activation-request":
		if len(arguments) != 1 {
			return true, errors.New("--machine-request does not accept additional arguments")
		}
		if !releaseBuild {
			fmt.Printf("LICENSE_BYPASS_OK profile=diagnostic max_bots=%d activation_required=false\n", diagnosticMaxBots)
			return true, nil
		}
		directory, err := licenseDirectory()
		if err != nil {
			return true, err
		}
		info, err := licenseguard.EnsureActivationRequest(directory)
		if err != nil {
			return true, fmt.Errorf("create activation request: %w", err)
		}
		licensePath := filepath.Join(directory, licenseguard.LicenseFileName)
		fmt.Printf("ACTIVATION_REQUEST_OK path=%q license_target=%q machine_code=%s installation_public_key=%s created_installation=%v\n",
			info.RequestPath, licensePath, info.MachineCode, info.InstallationPublicKey, info.CreatedInstallation)
		fmt.Printf("ACTIVATION_NEXT_STEP send_request=%q copy_signed_license_to=%q restart=true\n",
			info.RequestPath, licensePath)
		return true, nil
	case "--help", "-h", "/?":
		fmt.Println("Usage:")
		fmt.Println("  loginprobe.exe [--shard-count N --shard-index I --admin-base-port P --fleet-max-active-bots N]")
		fmt.Println("  loginprobe.exe --gs-ini <đường dẫn GS1servercfg.ini>   lấy connection MySQL từ [WebjxDatabase]")
		if releaseBuild {
			fmt.Println("  loginprobe.exe --machine-request   write activation-request.ktact for the issuer")
		} else {
			fmt.Println("  diagnostic build: local license activation is disabled")
		}
		return true, nil
	default:
		return false, nil
	}
}

func openRuntimeLicense() error {
	if !releaseBuild {
		fmt.Printf("LICENSE_BYPASS_OK profile=diagnostic max_bots=%d activation_required=false\n", diagnosticMaxBots)
		return nil
	}
	directory, err := licenseDirectory()
	if err != nil {
		return err
	}
	guard, err := licenseguard.Open(licenseguard.Config{
		Directory:     directory,
		AppVersion:    licenseAppVersion,
		CheckInterval: runtimeLicenseCheckInterval,
	})
	if err != nil {
		if errors.Is(err, licenseguard.ErrIssuerKeyNotConfigured) {
			return fmt.Errorf("license runtime is not provisioned: %w; use the offline issuer to pin its trusted public key into trusted_key_generated.go, then rebuild loginprobe.exe", err)
		}
		request, requestErr := licenseguard.EnsureActivationRequest(directory)
		if requestErr == nil {
			licensePath := filepath.Join(directory, licenseguard.LicenseFileName)
			return fmt.Errorf("license verification failed: %w; send activation request %q (machine_code=%s) to the issuer, then copy the signed license file license.lic to %q and restart",
				err, request.RequestPath, request.MachineCode, licensePath)
		}
		return fmt.Errorf("license verification failed: %w; activation request also failed: %v", err, requestErr)
	}
	runtimeLicenseState.Store(guard)
	snapshot, err := guard.Current()
	if err != nil {
		_ = guard.Close()
		runtimeLicenseState.Store(nil)
		return err
	}
	initialVerdict, err := runtimeLicenseVerdictFromSnapshot(snapshot, time.Now())
	if err != nil {
		_ = guard.Close()
		runtimeLicenseState.Store(nil)
		if errors.Is(err, licenseguard.ErrFeatureMissing) {
			return errors.New("license does not grant the BOT_RUNTIME feature")
		}
		return fmt.Errorf("license runtime capability validation failed: %w", err)
	}
	fmt.Printf("LICENSE_OK customer=%q license_id=%s generation=%d max_bots=%d quota_scope=%s expires_at=%s machine_code=%s issuer_key_id=%s\n",
		snapshot.Customer, snapshot.LicenseID, snapshot.Generation,
		snapshot.MaxBots, snapshot.QuotaScope, snapshot.ExpiresAt.Format(time.RFC3339), snapshot.MachineCode, snapshot.IssuerKeyID)
	startRuntimeLicenseMonitor(guard, initialVerdict)
	return nil
}

func closeRuntimeLicense() {
	if !releaseBuild {
		return
	}
	if runtimeLicenseMonitorCancel != nil {
		runtimeLicenseMonitorCancel()
		<-runtimeLicenseMonitorDone
		runtimeLicenseMonitorCancel = nil
		runtimeLicenseMonitorDone = nil
	}
	runtimeLicenseVerdictState.Store(&runtimeLicenseVerdict{err: licenseguard.ErrGuardClosed})
	if guard := runtimeLicenseState.Swap(nil); guard != nil {
		_ = guard.Close()
	}
}

func runtimeLicenseAllowed() error {
	if !releaseBuild {
		return nil
	}
	_, err := currentRuntimeLicenseVerdict(time.Now())
	return err
}

func runtimeLicenseBotQuota() (string, uint32, error) {
	if !releaseBuild {
		return "diagnostic-local", diagnosticMaxBots, nil
	}
	verdict, err := currentRuntimeLicenseVerdict(time.Now())
	if err != nil {
		return "", 0, err
	}
	return verdict.quotaScope, verdict.maxBots, nil
}

func runtimeLicenseAllowsBotSlot(quotaScope string, slot uint32) error {
	if !releaseBuild {
		if quotaScope != "diagnostic-local" {
			return licenseguard.ErrLicenseChanged
		}
		if slot >= diagnosticMaxBots {
			return licenseguard.ErrBotLimitExceeded
		}
		return nil
	}
	verdict, err := currentRuntimeLicenseVerdict(time.Now())
	if err != nil {
		return err
	}
	if verdict.quotaScope != quotaScope {
		return licenseguard.ErrLicenseChanged
	}
	if slot >= verdict.maxBots {
		return licenseguard.ErrBotLimitExceeded
	}
	return nil
}

func currentRuntimeLicenseVerdict(now time.Time) (*runtimeLicenseVerdict, error) {
	verdict := runtimeLicenseVerdictState.Load()
	if verdict == nil {
		return nil, licenseguard.ErrGuardClosed
	}
	if verdict.err != nil {
		return nil, verdict.err
	}
	if verdict.published.IsZero() || now.Before(verdict.published) ||
		verdict.validUntil.IsZero() || !now.Before(verdict.validUntil) {
		return nil, licenseguard.ErrLicenseCheckStale
	}
	if verdict.expiresAt.IsZero() || !now.UTC().Before(verdict.expiresAt) {
		return nil, licenseguard.ErrLicenseExpired
	}
	if verdict.quotaScope == "" || !validRuntimeBotLimit(verdict.maxBots) {
		return nil, licenseguard.ErrBotLimitExceeded
	}
	return verdict, nil
}

func runtimeLicenseVerdictFromSnapshot(snapshot licenseguard.Snapshot, now time.Time) (*runtimeLicenseVerdict, error) {
	allowed := false
	for _, feature := range snapshot.Features {
		if feature == "FULL" || feature == "BOT_RUNTIME" {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, licenseguard.ErrFeatureMissing
	}
	if snapshot.QuotaScope == "" || !validRuntimeBotLimit(snapshot.MaxBots) {
		return nil, licenseguard.ErrBotLimitExceeded
	}
	if snapshot.ExpiresAt.IsZero() || !now.UTC().Before(snapshot.ExpiresAt) {
		return nil, licenseguard.ErrLicenseExpired
	}
	return &runtimeLicenseVerdict{
		quotaScope: snapshot.QuotaScope,
		maxBots:    snapshot.MaxBots,
		expiresAt:  snapshot.ExpiresAt,
		published:  now,
		validUntil: now.Add(licenseTransientGrace),
	}, nil
}

// validRuntimeBotLimit dùng CHUNG danh sách bậc với licenseguard.
//
// Bản trước là một bản sao chép tay của cùng danh sách. Hai bản sao trong cùng
// một kho mã là đủ để sinh lệch, và lần này lệch thật: cả hai cùng giữ
// {60, 120, 240, 300, 480, 960} trong khi web chỉ phát hành {90, 180, 960}.
// Xem licenseguard.LicensedBotLimits để biết nguồn sự thật.
func validRuntimeBotLimit(maxBots uint32) bool {
	return licenseguard.ValidBotLimit(maxBots)
}

func runtimeLicenseVerdictFromGuard(guard *licenseguard.Guard, now time.Time) (*runtimeLicenseVerdict, error) {
	snapshot, err := guard.Current()
	if err != nil {
		return nil, err
	}
	return runtimeLicenseVerdictFromSnapshot(snapshot, now)
}

func extendRuntimeLicenseGrace(now time.Time) {
	current := runtimeLicenseVerdictState.Load()
	if current == nil || current.err != nil {
		return
	}
	if _, err := currentRuntimeLicenseVerdict(now); err != nil {
		return
	}
	grace := *current
	grace.published = now
	grace.validUntil = now.Add(licenseTransientGrace)
	runtimeLicenseVerdictState.Store(&grace)
}

func startRuntimeLicenseMonitor(guard *licenseguard.Guard, initial *runtimeLicenseVerdict) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	runtimeLicenseMonitorCancel = cancel
	runtimeLicenseMonitorDone = done
	runtimeLicenseVerdictState.Store(initial)
	go monitorRuntimeLicense(ctx, done, guard)
}

func monitorRuntimeLicense(ctx context.Context, done chan<- struct{}, guard *licenseguard.Guard) {
	defer close(done)
	ticker := time.NewTicker(licenseVerdictPollInterval)
	defer ticker.Stop()

	var transientSince time.Time
	var nextRetry time.Time
	denied := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		now := time.Now()
		candidate, err := runtimeLicenseVerdictFromGuard(guard, now)
		if err != nil && (nextRetry.IsZero() || !now.Before(nextRetry)) {
			// Confirm failures outside bot goroutines. This absorbs one-off DPAPI,
			// file-system, or hardware-query faults without stalling combat ticks.
			if checkErr := guard.Check(); checkErr != nil {
				err = checkErr
			} else {
				now = time.Now()
				candidate, err = runtimeLicenseVerdictFromGuard(guard, now)
			}
			now = time.Now()
			nextRetry = now.Add(licenseTransientRetry)
		}
		if err == nil {
			if denied || !transientSince.IsZero() {
				transientSeconds := 0.0
				if !transientSince.IsZero() {
					transientSeconds = now.Sub(transientSince).Seconds()
				}
				fmt.Printf("LICENSE_RUNTIME_RECOVERED transient_seconds=%.3f\n", transientSeconds)
			}
			transientSince = time.Time{}
			nextRetry = time.Time{}
			runtimeLicenseVerdictState.Store(candidate)
			denied = false
			continue
		}
		if definitiveLicenseFailure(err) {
			if !denied {
				fmt.Fprintf(os.Stderr, "LICENSE_RUNTIME_DENIED class=definitive error=%q\n", clean(err))
				runtimeLicenseVerdictState.Store(&runtimeLicenseVerdict{err: err})
				denied = true
			}
			transientSince = time.Time{}
			continue
		}
		if transientSince.IsZero() {
			transientSince = now
			extendRuntimeLicenseGrace(now)
			fmt.Fprintf(os.Stderr,
				"LICENSE_RUNTIME_RECHECK_PENDING grace_seconds=%.0f error=%q\n",
				licenseTransientGrace.Seconds(), clean(err))
		}
		if now.Sub(transientSince) >= licenseTransientGrace && !denied {
			wrapped := fmt.Errorf("license verification unavailable for %.0f seconds: %w",
				licenseTransientGrace.Seconds(), err)
			fmt.Fprintf(os.Stderr, "LICENSE_RUNTIME_DENIED class=transient_timeout error=%q\n", clean(wrapped))
			runtimeLicenseVerdictState.Store(&runtimeLicenseVerdict{err: wrapped})
			denied = true
		}
	}
}

func definitiveLicenseFailure(err error) bool {
	// Signed-policy failures fail closed immediately. Only unclassified
	// infrastructure faults receive the bounded last-good grace window.
	definitive := []error{
		licenseguard.ErrActivationRequired,
		licenseguard.ErrLicenseStateMissing,
		licenseguard.ErrQuotaAnchorMissing,
		licenseguard.ErrProtectedStateInvalid,
		licenseguard.ErrLicenseMissing,
		licenseguard.ErrIssuerKeyNotConfigured,
		licenseguard.ErrIssuerKeyIntegrity,
		licenseguard.ErrInvalidEnvelope,
		licenseguard.ErrInvalidSignature,
		licenseguard.ErrWrongProduct,
		licenseguard.ErrInstallationMismatch,
		licenseguard.ErrMachineMismatch,
		licenseguard.ErrLicenseExpired,
		licenseguard.ErrLicenseNotYetValid,
		licenseguard.ErrLicenseRollback,
		licenseguard.ErrLicenseConflict,
		licenseguard.ErrClockRollback,
		licenseguard.ErrAppVersion,
		licenseguard.ErrFeatureMissing,
		licenseguard.ErrBotLimitExceeded,
		licenseguard.ErrLicenseChanged,
		licenseguard.ErrLicenseCheckStale,
		licenseguard.ErrGuardClosed,
	}
	for _, target := range definitive {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func licenseDirectory() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("BOT_LICENSE_DIR")); configured != "" {
		absolute, err := filepath.Abs(configured)
		if err != nil {
			return "", fmt.Errorf("resolve BOT_LICENSE_DIR: %w", err)
		}
		return absolute, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable for license directory: %w", err)
	}
	return filepath.Dir(executable), nil
}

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

const (
	licenseVerdictPollInterval = 500 * time.Millisecond
	licenseTransientRetry      = 2 * time.Second
	licenseTransientGrace      = 30 * time.Second
)

type runtimeLicenseVerdict struct {
	err error
}

var (
	runtimeLicense              *licenseguard.Guard
	runtimeLicenseMonitorCancel context.CancelFunc
	runtimeLicenseMonitorDone   chan struct{}
	runtimeLicenseVerdictState  atomic.Pointer[runtimeLicenseVerdict]
	runtimeLicenseAllowedState  = &runtimeLicenseVerdict{}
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
		fmt.Println("  loginprobe.exe [--shard-count N --shard-index I --shard-affinity organization|team --admin-base-port P]")
		fmt.Println("  loginprobe.exe --machine-request   write activation-request.ktact for the issuer")
		return true, nil
	default:
		return false, nil
	}
}

func openRuntimeLicense() error {
	directory, err := licenseDirectory()
	if err != nil {
		return err
	}
	checkSeconds, err := configuredInt("BOT_LICENSE_CHECK_SECONDS", 300, 60, 3600)
	if err != nil {
		return err
	}
	guard, err := licenseguard.Open(licenseguard.Config{
		Directory:     directory,
		AppVersion:    licenseAppVersion,
		CheckInterval: time.Duration(checkSeconds) * time.Second,
	})
	if err != nil {
		request, requestErr := licenseguard.EnsureActivationRequest(directory)
		if requestErr == nil {
			licensePath := filepath.Join(directory, licenseguard.LicenseFileName)
			return fmt.Errorf("license verification failed: %w; send activation request %q (machine_code=%s) to the issuer, then copy the signed license file license.lic to %q and restart",
				err, request.RequestPath, request.MachineCode, licensePath)
		}
		return fmt.Errorf("license verification failed: %w; activation request also failed: %v", err, requestErr)
	}
	runtimeLicense = guard
	snapshot, err := guard.Current()
	if err != nil {
		_ = guard.Close()
		runtimeLicense = nil
		return err
	}
	if err := guard.AllowsAnyFeature("FULL", "BOT_RUNTIME"); err != nil {
		_ = guard.Close()
		runtimeLicense = nil
		return errors.New("license does not grant the BOT_RUNTIME feature")
	}
	fmt.Printf("LICENSE_OK customer=%q license_id=%s generation=%d expires_at=%s machine_code=%s issuer_key_id=%s\n",
		snapshot.Customer, snapshot.LicenseID, snapshot.Generation,
		snapshot.ExpiresAt.Format(time.RFC3339), snapshot.MachineCode, snapshot.IssuerKeyID)
	startRuntimeLicenseMonitor(guard)
	return nil
}

func closeRuntimeLicense() {
	if runtimeLicenseMonitorCancel != nil {
		runtimeLicenseMonitorCancel()
		<-runtimeLicenseMonitorDone
		runtimeLicenseMonitorCancel = nil
		runtimeLicenseMonitorDone = nil
	}
	runtimeLicenseVerdictState.Store(&runtimeLicenseVerdict{err: licenseguard.ErrGuardClosed})
	if runtimeLicense != nil {
		_ = runtimeLicense.Close()
		runtimeLicense = nil
	}
}

func runtimeLicenseAllowed() error {
	verdict := runtimeLicenseVerdictState.Load()
	if verdict == nil {
		return licenseguard.ErrGuardClosed
	}
	return verdict.err
}

func startRuntimeLicenseMonitor(guard *licenseguard.Guard) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	runtimeLicenseMonitorCancel = cancel
	runtimeLicenseMonitorDone = done
	runtimeLicenseVerdictState.Store(runtimeLicenseAllowedState)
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
		err := guard.AllowsAnyFeature("FULL", "BOT_RUNTIME")
		if err != nil && (nextRetry.IsZero() || !now.Before(nextRetry)) {
			// Confirm failures outside bot goroutines. This absorbs one-off DPAPI,
			// file-system, or hardware-query faults without stalling combat ticks.
			if checkErr := guard.Check(); checkErr != nil {
				err = checkErr
			} else {
				err = guard.AllowsAnyFeature("FULL", "BOT_RUNTIME")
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
			if denied {
				runtimeLicenseVerdictState.Store(runtimeLicenseAllowedState)
				denied = false
			}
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
	// A previously valid runtime may observe a missing, partial, or invalid
	// envelope while an operator replaces license.lic. Those errors
	// use the bounded retry grace; persistent corruption still fails closed.
	definitive := []error{
		licenseguard.ErrActivationRequired,
		licenseguard.ErrLicenseStateMissing,
		licenseguard.ErrIssuerKeyNotConfigured,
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

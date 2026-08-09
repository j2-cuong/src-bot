package licenseguard

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Guard owns periodic verification and the protected rollback state.
type Guard struct {
	paths             filePaths
	issuerPublicKey   ed25519.PublicKey
	appVersion        uint32
	checkInterval     time.Duration
	rollbackTolerance time.Duration
	now               func() time.Time

	checkMu  sync.Mutex
	mu       sync.RWMutex
	snapshot Snapshot
	lastErr  error
	checked  time.Time
	closed   bool

	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// Open verifies the current installation and license, persists rollback state,
// then starts a periodic verifier. It fails closed when the generated issuer
// public key is still the all-zero placeholder.
func Open(config Config) (*Guard, error) {
	paths, err := resolvePaths(config.Directory)
	if err != nil {
		return nil, err
	}
	issuerPublicKey, err := configuredIssuerKey(config.IssuerPublicKey)
	if err != nil {
		return nil, err
	}
	checkInterval := config.CheckInterval
	if checkInterval <= 0 {
		checkInterval = defaultCheckInterval
	}
	if checkInterval < time.Second {
		return nil, errors.New("license check interval must be at least one second")
	}
	rollbackTolerance := config.ClockRollbackTolerance
	if rollbackTolerance <= 0 {
		rollbackTolerance = defaultRollbackTolerance
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	guard := &Guard{
		paths:             paths,
		issuerPublicKey:   issuerPublicKey,
		appVersion:        config.AppVersion,
		checkInterval:     checkInterval,
		rollbackTolerance: rollbackTolerance,
		now:               now,
		stop:              make(chan struct{}),
		done:              make(chan struct{}),
	}
	if err := guard.Check(); err != nil {
		return nil, err
	}
	go guard.run()
	return guard, nil
}

func configuredIssuerKey(configured ed25519.PublicKey) (ed25519.PublicKey, error) {
	if configured == nil {
		return embeddedIssuerPublicKey()
	}
	if len(configured) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("trusted issuer public key has length %d, want %d",
			len(configured), ed25519.PublicKeySize)
	}
	allZero := true
	for _, value := range configured {
		allZero = allZero && value == 0
	}
	if allZero {
		return nil, ErrIssuerKeyNotConfigured
	}
	return append(ed25519.PublicKey(nil), configured...), nil
}

// Check immediately reloads the installation, machine identity, license, and
// protected state. It also updates the monotonic last-seen watermark.
func (guard *Guard) Check() error {
	if guard == nil {
		return ErrGuardClosed
	}
	guard.checkMu.Lock()
	defer guard.checkMu.Unlock()
	guard.mu.RLock()
	closed := guard.closed
	guard.mu.RUnlock()
	if closed {
		return ErrGuardClosed
	}
	checkedAt := guard.now().UTC()
	var snapshot Snapshot
	unlock, err := acquireInstallationLock(guard.paths.directory)
	if err == nil {
		snapshot, err = guard.verifyAt(checkedAt)
		if unlockErr := unlock(); err == nil && unlockErr != nil {
			err = unlockErr
		}
	}
	guard.mu.Lock()
	guard.checked = checkedAt
	guard.lastErr = err
	if err == nil {
		guard.snapshot = snapshot
	} else {
		guard.snapshot = Snapshot{}
	}
	guard.mu.Unlock()
	return err
}

func (guard *Guard) verifyAt(now time.Time) (Snapshot, error) {
	installation, privateKey, err := loadInstallation(guard.paths.install)
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{}, ErrActivationRequired
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("load installation identity: %w", err)
	}
	publicKey := installationPublicKey(privateKey)
	clear(privateKey)
	signals, err := collectMachineSignals()
	if err != nil {
		return Snapshot{}, err
	}
	state, stateExists, err := loadState(guard.paths.state)
	if err != nil {
		return Snapshot{}, fmt.Errorf("load license state: %w", err)
	}
	// Once an installation has accepted a license, deleting the protected
	// state must never turn the next check into a fresh activation. The
	// installation anchor deliberately has no wall-clock fallback, so fail
	// closed instead of allowing rollback and expiry bypass.
	if installation.Activated && !stateExists {
		return Snapshot{}, ErrLicenseStateMissing
	}
	licenseTime := now
	if installation.Activated && installation.LastSeenAt > licenseTime.Unix() {
		licenseTime = time.Unix(installation.LastSeenAt, 0).UTC()
	}
	if stateExists && state.LastSeenAt > licenseTime.Unix() {
		licenseTime = time.Unix(state.LastSeenAt, 0).UTC()
	}
	license, err := verifyLicenseFile(guard.paths.license, guard.issuerPublicKey, publicKey,
		signals, guard.appVersion, licenseTime, licenseFutureTolerance)
	if err != nil {
		return Snapshot{}, err
	}
	if _, err := acceptLicense(guard.paths, installation, publicKey, state, stateExists,
		license, now, guard.rollbackTolerance); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		LicenseID:     license.payload.LicenseID,
		Customer:      license.payload.Customer,
		Generation:    license.payload.Generation,
		IssuedAt:      time.Unix(license.payload.IssuedAt, 0).UTC(),
		ExpiresAt:     time.Unix(license.payload.ExpiresAt, 0).UTC(),
		Features:      normalizedFeatures(license.payload.Features),
		MachineCode:   license.machineCode,
		IssuerKeyID:   license.issuerKeyID,
		PayloadSHA256: license.payloadHash,
	}, nil
}

// Current returns the last successful periodic or explicit verification. It
// does not touch disk and is suitable for hot paths between Check calls.
func (guard *Guard) Current() (Snapshot, error) {
	if guard == nil {
		return Snapshot{}, ErrGuardClosed
	}
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	if guard.closed {
		return Snapshot{}, ErrGuardClosed
	}
	if guard.lastErr != nil {
		return Snapshot{}, guard.lastErr
	}
	if !guard.snapshot.ExpiresAt.IsZero() && !guard.now().UTC().Before(guard.snapshot.ExpiresAt) {
		return Snapshot{}, ErrLicenseExpired
	}
	result := guard.snapshot
	result.Features = append([]string(nil), guard.snapshot.Features...)
	return result, nil
}

// LastCheck reports when the most recent periodic or explicit check finished.
func (guard *Guard) LastCheck() time.Time {
	if guard == nil {
		return time.Time{}
	}
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	return guard.checked
}

// HasFeature checks the cached verified feature set.
func (guard *Guard) HasFeature(feature string) bool {
	snapshot, err := guard.Current()
	if err != nil {
		return false
	}
	for _, current := range snapshot.Features {
		if current == feature {
			return true
		}
	}
	return false
}

// AllowsAnyFeature checks cached verified capabilities without cloning the
// snapshot. Runtime hot paths use this instead of Current+HasFeature to avoid
// two locks and two feature-slice allocations on every bot brain tick.
func (guard *Guard) AllowsAnyFeature(features ...string) error {
	if guard == nil {
		return ErrGuardClosed
	}
	guard.mu.RLock()
	defer guard.mu.RUnlock()
	if guard.closed {
		return ErrGuardClosed
	}
	if guard.lastErr != nil {
		return guard.lastErr
	}
	if !guard.snapshot.ExpiresAt.IsZero() && !guard.now().UTC().Before(guard.snapshot.ExpiresAt) {
		return ErrLicenseExpired
	}
	for _, current := range guard.snapshot.Features {
		for _, wanted := range features {
			if current == wanted {
				return nil
			}
		}
	}
	return ErrFeatureMissing
}

// Close stops periodic verification. It is safe to call more than once.
func (guard *Guard) Close() error {
	if guard == nil {
		return nil
	}
	guard.closeOnce.Do(func() {
		close(guard.stop)
		<-guard.done
		guard.checkMu.Lock()
		guard.mu.Lock()
		guard.closed = true
		guard.snapshot = Snapshot{}
		guard.mu.Unlock()
		guard.checkMu.Unlock()
	})
	return nil
}

func (guard *Guard) run() {
	defer close(guard.done)
	ticker := time.NewTicker(guard.checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = guard.Check()
		case <-guard.stop:
			return
		}
	}
}

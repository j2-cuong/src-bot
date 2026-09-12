package licenseguard

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"
)

type stateRecord struct {
	FormatVersion          int    `json:"format_version"`
	InstallationID         string `json:"installation_id"`
	LicenseID              string `json:"license_id"`
	HighestGeneration      uint64 `json:"highest_generation"`
	HighestQuotaGeneration uint64 `json:"highest_quota_generation,omitempty"`
	QuotaScope             string `json:"quota_scope,omitempty"`
	LicensePayloadSHA256   string `json:"license_payload_sha256"`
	AcceptedExpiresAt      int64  `json:"accepted_expires_at"`
	LastSeenAt             int64  `json:"last_seen_at"`
}

func loadState(path string) (stateRecord, bool, error) {
	var state stateRecord
	if err := readProtectedJSON(path, statePurpose, &state); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return stateRecord{}, false, nil
		}
		return stateRecord{}, false, err
	}
	if err := validateState(state); err != nil {
		return stateRecord{}, false, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, err)
	}
	return state, true, nil
}

func validateState(state stateRecord) error {
	if state.FormatVersion != CurrentFormatVersion {
		return fmt.Errorf("unsupported license state version %d", state.FormatVersion)
	}
	if state.InstallationID == "" || state.LicenseID == "" || state.HighestGeneration == 0 ||
		state.LicensePayloadSHA256 == "" || state.AcceptedExpiresAt <= 0 || state.LastSeenAt <= 0 {
		return errors.New("license state is incomplete")
	}
	if _, err := decodeBase64Field("state installation id", state.InstallationID, 16); err != nil {
		return err
	}
	if _, err := decodeBase64Field("state license payload hash", state.LicensePayloadSHA256, sha256.Size); err != nil {
		return err
	}
	if err := validateLocalQuotaAnchor(state.QuotaScope, state.HighestQuotaGeneration); err != nil {
		return fmt.Errorf("state quota anchor: %w", err)
	}
	return nil
}

func validateLocalQuotaAnchor(scope string, generation uint64) error {
	if generation == 0 && scope == "" {
		return nil
	}
	if generation == 0 || scope == "" {
		return errors.New("quota scope and quota generation must both be present")
	}
	return validateQuotaScope(scope)
}

func saveState(path string, state stateRecord) error {
	return writeProtectedJSON(path, statePurpose, state)
}

func makeInstallationID(publicKey ed25519.PublicKey) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("kiemthe-installation-id-v1\x00"))
	_, _ = hash.Write(publicKey)
	return rawBase64.EncodeToString(hash.Sum(nil)[:16])
}

func anchorFromRecords(installation installationRecord, state stateRecord, stateExists bool) (uint64, string, string, error) {
	var generation uint64
	var licenseID, payloadHash string
	merge := func(candidateGeneration uint64, candidateLicenseID, candidateHash, source string) error {
		if candidateGeneration == 0 {
			return nil
		}
		if generation == 0 || candidateGeneration > generation {
			generation, licenseID, payloadHash = candidateGeneration, candidateLicenseID, candidateHash
			return nil
		}
		if candidateGeneration == generation && (candidateLicenseID != licenseID || candidateHash != payloadHash) {
			return fmt.Errorf("%w: rollback anchors disagree at generation %d (%s)", ErrLicenseConflict, generation, source)
		}
		return nil
	}
	if installation.Activated {
		if err := merge(installation.HighestGeneration, installation.LicenseID,
			installation.LicensePayloadSHA256, "installation"); err != nil {
			return 0, "", "", err
		}
	}
	if stateExists {
		if err := merge(state.HighestGeneration, state.LicenseID, state.LicensePayloadSHA256, "state"); err != nil {
			return 0, "", "", err
		}
	}
	return generation, licenseID, payloadHash, nil
}

func quotaAnchorFromLocalRecords(installation installationRecord, state stateRecord,
	stateExists bool) (uint64, string, string, error) {

	var generation uint64
	var scope, payloadHash string
	merge := func(candidateGeneration uint64, candidateScope, candidateHash, source string) error {
		if candidateGeneration == 0 {
			return nil
		}
		if generation == 0 || candidateGeneration > generation {
			generation, scope, payloadHash = candidateGeneration, candidateScope, candidateHash
			return nil
		}
		if candidateGeneration == generation && (candidateScope != scope || candidateHash != payloadHash) {
			return fmt.Errorf("%w: local quota anchors disagree at generation %d (%s)",
				ErrLicenseConflict, generation, source)
		}
		return nil
	}
	if installation.Activated {
		if err := merge(installation.HighestQuotaGeneration, installation.QuotaScope,
			installation.LicensePayloadSHA256, "installation"); err != nil {
			return 0, "", "", err
		}
	}
	if stateExists {
		if err := merge(state.HighestQuotaGeneration, state.QuotaScope,
			state.LicensePayloadSHA256, "state"); err != nil {
			return 0, "", "", err
		}
	}
	return generation, scope, payloadHash, nil
}

func acceptLicense(paths filePaths, anchorPath string, installation installationRecord,
	publicKey ed25519.PublicKey, state stateRecord, stateExists bool, anchor quotaAnchorRecord,
	anchorExists bool, license verifiedLicense, now time.Time,
	rollbackTolerance time.Duration, acceptedLastSeen int64, bootIdentifier string,
	uptimeMilliseconds uint64) (stateRecord, error) {

	installationID := makeInstallationID(publicKey)
	if stateExists && state.InstallationID != installationID {
		return stateRecord{}, ErrInstallationMismatch
	}
	anchorGeneration, anchorLicenseID, anchorHash, err := anchorFromRecords(installation, state, stateExists)
	if err != nil {
		return stateRecord{}, err
	}
	payloadHash := rawBase64.EncodeToString(license.payloadHash[:])
	if license.payload.Generation < anchorGeneration {
		return stateRecord{}, ErrLicenseRollback
	}
	if license.payload.Generation == anchorGeneration && anchorGeneration != 0 {
		if license.payload.LicenseID != anchorLicenseID || payloadHash != anchorHash {
			return stateRecord{}, ErrLicenseConflict
		}
	}
	if anchorGeneration != 0 && license.payload.LicenseID != anchorLicenseID {
		return stateRecord{}, fmt.Errorf("%w: license_id changed for an activated installation", ErrLicenseConflict)
	}
	localQuotaGeneration, localQuotaScope, localQuotaHash, err := quotaAnchorFromLocalRecords(
		installation, state, stateExists)
	if err != nil {
		return stateRecord{}, err
	}
	if !anchorExists && localQuotaGeneration != 0 {
		return stateRecord{}, ErrQuotaAnchorMissing
	}
	quotaGeneration := localQuotaGeneration
	quotaScope := localQuotaScope
	quotaHash := localQuotaHash
	if anchorExists {
		if localQuotaGeneration > anchor.HighestQuotaGeneration {
			return stateRecord{}, fmt.Errorf("%w: machine-wide quota anchor is older than local state", ErrLicenseRollback)
		}
		if localQuotaGeneration == anchor.HighestQuotaGeneration && localQuotaGeneration != 0 &&
			(localQuotaScope != anchor.QuotaScope || localQuotaHash != anchor.LicensePayloadSHA256) {
			return stateRecord{}, fmt.Errorf("%w: machine-wide and local quota anchors disagree", ErrLicenseConflict)
		}
		if anchor.HighestQuotaGeneration > quotaGeneration {
			quotaGeneration = anchor.HighestQuotaGeneration
			quotaScope = anchor.QuotaScope
			quotaHash = anchor.LicensePayloadSHA256
		}
	}
	if license.payload.QuotaGeneration < quotaGeneration {
		return stateRecord{}, fmt.Errorf("%w: machine quota generation %d is below %d",
			ErrLicenseRollback, license.payload.QuotaGeneration, quotaGeneration)
	}
	if license.payload.QuotaGeneration == quotaGeneration && quotaGeneration != 0 &&
		(license.payload.QuotaScope != quotaScope || payloadHash != quotaHash) {
		return stateRecord{}, fmt.Errorf("%w: machine quota generation %d was reused",
			ErrLicenseConflict, quotaGeneration)
	}
	nowUnix := now.UTC().Unix()
	anchorLastSeen := maximumLastSeen(installation, state, stateExists, anchor, anchorExists)
	if anchorLastSeen > 0 && nowUnix < anchorLastSeen-int64(rollbackTolerance/time.Second) {
		return stateRecord{}, ErrClockRollback
	}
	if acceptedLastSeen < nowUnix || acceptedLastSeen < anchorLastSeen || bootIdentifier == "" ||
		len(bootIdentifier) > 64 || uptimeMilliseconds == 0 {
		return stateRecord{}, errors.New("machine-wide clock projection is invalid")
	}
	lastSeen := acceptedLastSeen
	nextState := stateRecord{
		FormatVersion:          CurrentFormatVersion,
		InstallationID:         installationID,
		LicenseID:              license.payload.LicenseID,
		HighestGeneration:      license.payload.Generation,
		HighestQuotaGeneration: license.payload.QuotaGeneration,
		QuotaScope:             license.payload.QuotaScope,
		LicensePayloadSHA256:   payloadHash,
		AcceptedExpiresAt:      license.payload.ExpiresAt,
		LastSeenAt:             lastSeen,
	}
	nextAnchor := quotaAnchorRecord{
		FormatVersion:          quotaAnchorFormatVersion,
		QuotaScope:             license.payload.QuotaScope,
		HighestQuotaGeneration: license.payload.QuotaGeneration,
		LicensePayloadSHA256:   payloadHash,
		MaxBots:                license.payload.MaxBots,
		LastSeenAt:             lastSeen,
		BootIdentifier:         bootIdentifier,
		UptimeMilliseconds:     uptimeMilliseconds,
	}
	nextInstallation := installation
	if license.encrypted {
		nextInstallation.EncryptedLicenseRequired = true
	}
	nextInstallation.Activated = true
	nextInstallation.HighestGeneration = license.payload.Generation
	nextInstallation.HighestQuotaGeneration = license.payload.QuotaGeneration
	nextInstallation.QuotaScope = license.payload.QuotaScope
	nextInstallation.LicenseID = license.payload.LicenseID
	nextInstallation.LicensePayloadSHA256 = payloadHash
	nextInstallation.AcceptedExpiresAt = license.payload.ExpiresAt
	nextInstallation.LastSeenAt = lastSeen
	// Publish the machine-wide fence first. A crash may leave local state one
	// step behind, but it can never leave older higher-quota licenses usable in
	// other BOT_LICENSE_DIR directories after this license was accepted.
	if !anchorExists || nextAnchor != anchor {
		if err := saveQuotaAnchor(anchorPath, nextAnchor); err != nil {
			return stateRecord{}, fmt.Errorf("persist machine-wide quota anchor: %w", err)
		}
	}
	// State precedes the installation record so a first-activation crash cannot
	// leave an activated installation without its protected local state.
	if !stateExists || nextState != state {
		if err := saveState(paths.state, nextState); err != nil {
			return stateRecord{}, fmt.Errorf("persist license state: %w", err)
		}
	}
	if nextInstallation != installation {
		if err := saveInstallation(paths.install, nextInstallation); err != nil {
			return stateRecord{}, fmt.Errorf("persist installation rollback anchor: %w", err)
		}
	}
	return nextState, nil
}

func maximumLastSeen(installation installationRecord, state stateRecord, stateExists bool,
	anchor quotaAnchorRecord, anchorExists bool) int64 {

	lastSeen := installation.LastSeenAt
	if stateExists && state.LastSeenAt > lastSeen {
		lastSeen = state.LastSeenAt
	}
	if anchorExists && anchor.LastSeenAt > lastSeen {
		lastSeen = anchor.LastSeenAt
	}
	return lastSeen
}

func projectLastSeen(nowUnix, anchorLastSeen int64, anchor quotaAnchorRecord,
	anchorExists bool, current machineClockSample,
	rebootAdvance time.Duration) (int64, uint64, error) {

	currentMilliseconds := uint64(current.Uptime / time.Millisecond)
	if currentMilliseconds == 0 {
		currentMilliseconds = 1
	}
	lastSeen := nowUnix
	if anchorLastSeen > lastSeen {
		lastSeen = anchorLastSeen
	}
	if !anchorExists {
		return lastSeen, currentMilliseconds, nil
	}

	consumedMilliseconds := anchor.UptimeMilliseconds
	var advanceSeconds uint64
	if current.BootIdentifier == anchor.BootIdentifier {
		if currentMilliseconds < anchor.UptimeMilliseconds {
			return 0, 0, fmt.Errorf("%w: uptime decreased within one Windows boot", ErrClockRollback)
		}
		uptimeAdvance := (currentMilliseconds - anchor.UptimeMilliseconds) / 1000
		wallAdvance := uint64(0)
		if nowUnix > anchorLastSeen {
			wallAdvance = uint64(nowUnix - anchorLastSeen)
		}
		advanceSeconds = uptimeAdvance
		if wallAdvance > advanceSeconds {
			advanceSeconds = wallAdvance
		}
		if wallAdvance > 0 && wallAdvance >= uptimeAdvance {
			consumedMilliseconds = currentMilliseconds
		} else {
			consumedMilliseconds += uptimeAdvance * 1000
		}
	} else {
		advanceSeconds = uint64(rebootAdvance / time.Second)
		if advanceSeconds == 0 {
			advanceSeconds = 1
		}
		consumedMilliseconds = currentMilliseconds
	}
	syntheticLastSeen := addUnixSeconds(anchorLastSeen, advanceSeconds)
	if syntheticLastSeen > lastSeen {
		lastSeen = syntheticLastSeen
	}
	return lastSeen, consumedMilliseconds, nil
}

func addUnixSeconds(value int64, seconds uint64) int64 {
	const maximumInt64 = int64(^uint64(0) >> 1)
	if seconds > uint64(maximumInt64) || value > maximumInt64-int64(seconds) {
		return maximumInt64
	}
	return value + int64(seconds)
}

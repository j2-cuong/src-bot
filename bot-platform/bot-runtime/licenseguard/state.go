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
	FormatVersion        int    `json:"format_version"`
	InstallationID       string `json:"installation_id"`
	LicenseID            string `json:"license_id"`
	HighestGeneration    uint64 `json:"highest_generation"`
	LicensePayloadSHA256 string `json:"license_payload_sha256"`
	AcceptedExpiresAt    int64  `json:"accepted_expires_at"`
	LastSeenAt           int64  `json:"last_seen_at"`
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
		return stateRecord{}, false, err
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
	return nil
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

func acceptLicense(paths filePaths, installation installationRecord, publicKey ed25519.PublicKey,
	state stateRecord, stateExists bool, license verifiedLicense, now time.Time, rollbackTolerance time.Duration) (stateRecord, error) {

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
	nowUnix := now.UTC().Unix()
	anchorLastSeen := installation.LastSeenAt
	if stateExists && state.LastSeenAt > anchorLastSeen {
		anchorLastSeen = state.LastSeenAt
	}
	if anchorLastSeen > 0 && nowUnix < anchorLastSeen-int64(rollbackTolerance/time.Second) {
		return stateRecord{}, ErrClockRollback
	}
	lastSeen := nowUnix
	if anchorLastSeen > lastSeen {
		lastSeen = anchorLastSeen
	}
	nextState := stateRecord{
		FormatVersion:        CurrentFormatVersion,
		InstallationID:       installationID,
		LicenseID:            license.payload.LicenseID,
		HighestGeneration:    license.payload.Generation,
		LicensePayloadSHA256: payloadHash,
		AcceptedExpiresAt:    license.payload.ExpiresAt,
		LastSeenAt:           lastSeen,
	}
	nextInstallation := installation
	nextInstallation.Activated = true
	nextInstallation.HighestGeneration = license.payload.Generation
	nextInstallation.LicenseID = license.payload.LicenseID
	nextInstallation.LicensePayloadSHA256 = payloadHash
	nextInstallation.AcceptedExpiresAt = license.payload.ExpiresAt
	nextInstallation.LastSeenAt = lastSeen
	// State is written first so a first-activation crash cannot leave an
	// activated installation without its protected state. Either record fences
	// lower generations, so a later check can safely complete the second write.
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

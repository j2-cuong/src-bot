package licenseguard

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

type verifiedLicense struct {
	payload     LicensePayload
	payloadHash [32]byte
	machineCode string
	issuerKeyID string
}

func verifyLicenseFile(path string, issuerPublicKey, installationPublicKey ed25519.PublicKey,
	signals map[string]string, appVersion uint32) (verifiedLicense, error) {

	encoded, err := readLimited(path, maximumEnvelopeSize)
	if errors.Is(err, os.ErrNotExist) {
		return verifiedLicense{}, ErrLicenseMissing
	}
	if err != nil {
		return verifiedLicense{}, fmt.Errorf("read license: %w", err)
	}
	var envelope LicenseEnvelope
	if err := decodeStrict(encoded, &envelope); err != nil {
		return verifiedLicense{}, fmt.Errorf("%w: decode envelope: %v", ErrInvalidEnvelope, err)
	}
	if envelope.Format != LicenseEnvelopeFormat {
		return verifiedLicense{}, fmt.Errorf("%w: format %q", ErrInvalidEnvelope, envelope.Format)
	}
	wantedKeyID := IssuerKeyID(issuerPublicKey)
	if envelope.IssuerKeyID != wantedKeyID {
		return verifiedLicense{}, fmt.Errorf("%w: issuer key id %q", ErrInvalidSignature, envelope.IssuerKeyID)
	}
	rawPayload, err := decodeBase64Field("license payload", envelope.Payload, -1)
	if err != nil || len(rawPayload) == 0 || len(rawPayload) > maximumEnvelopeSize {
		return verifiedLicense{}, fmt.Errorf("%w: invalid payload", ErrInvalidEnvelope)
	}
	signature, err := decodeBase64Field("license signature", envelope.Signature, ed25519.SignatureSize)
	if err != nil {
		return verifiedLicense{}, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if !ed25519.Verify(issuerPublicKey, rawPayload, signature) {
		return verifiedLicense{}, ErrInvalidSignature
	}
	var payload LicensePayload
	if err := decodeStrict(rawPayload, &payload); err != nil {
		return verifiedLicense{}, fmt.Errorf("%w: decode payload: %v", ErrInvalidEnvelope, err)
	}
	if err := validateLicensePayload(payload, installationPublicKey, signals, appVersion); err != nil {
		return verifiedLicense{}, err
	}
	return verifiedLicense{
		payload:     payload,
		payloadHash: sha256.Sum256(rawPayload),
		machineCode: payload.MachineCode,
		issuerKeyID: wantedKeyID,
	}, nil
}

func validateLicensePayload(payload LicensePayload, installationPublicKey ed25519.PublicKey,
	signals map[string]string, appVersion uint32) error {

	if payload.FormatVersion != CurrentLicenseVersion {
		return fmt.Errorf("%w: unsupported payload version %d", ErrInvalidEnvelope, payload.FormatVersion)
	}
	if payload.ProductID != ProductID {
		return fmt.Errorf("%w: %q", ErrWrongProduct, payload.ProductID)
	}
	if strings.TrimSpace(payload.LicenseID) == "" || len(payload.LicenseID) > 128 {
		return fmt.Errorf("%w: invalid license_id", ErrInvalidEnvelope)
	}
	if strings.TrimSpace(payload.Customer) == "" || len(payload.Customer) > 256 {
		return fmt.Errorf("%w: invalid customer", ErrInvalidEnvelope)
	}
	if payload.Generation == 0 {
		return fmt.Errorf("%w: generation must be positive", ErrInvalidEnvelope)
	}
	if !validBotLimit(payload.MaxBots) {
		return fmt.Errorf("%w: max_bots must be one of 60, 120, 240, 300, 480, or 960", ErrInvalidEnvelope)
	}
	if payload.QuotaGeneration == 0 {
		return fmt.Errorf("%w: quota_generation must be positive", ErrInvalidEnvelope)
	}
	if payload.IssuedAt <= 0 || payload.ExpiresAt <= payload.IssuedAt {
		return fmt.Errorf("%w: invalid license time range", ErrInvalidEnvelope)
	}
	if payload.ExpiresAt-payload.IssuedAt > int64(maximumLicenseValidity/time.Second) {
		return fmt.Errorf("%w: license validity exceeds 30 days", ErrInvalidEnvelope)
	}
	if payload.MaxAppVersion != 0 && payload.MinAppVersion > payload.MaxAppVersion {
		return fmt.Errorf("%w: minimum version exceeds maximum", ErrInvalidEnvelope)
	}
	if appVersion != 0 {
		if payload.MinAppVersion != 0 && appVersion < payload.MinAppVersion {
			return ErrAppVersion
		}
		if payload.MaxAppVersion != 0 && appVersion > payload.MaxAppVersion {
			return ErrAppVersion
		}
	}
	decodedInstallationKey, err := decodeBase64Field("license installation public key",
		payload.InstallationPublicKey, ed25519.PublicKeySize)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if !ed25519.PublicKey(decodedInstallationKey).Equal(installationPublicKey) {
		return ErrInstallationMismatch
	}
	if err := validateSignals(payload.Signals); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if payload.QuotaScope != machineQuotaScope(payload.Signals) {
		return fmt.Errorf("%w: quota_scope does not match the licensed machine signals", ErrInvalidEnvelope)
	}
	if !machineSignalsMatch(payload.Signals, signals) {
		return ErrMachineMismatch
	}
	wantedMachineCode := machineCode(installationPublicKey, payload.Signals)
	if payload.MachineCode != wantedMachineCode {
		return ErrMachineMismatch
	}
	if err := validateFeatures(payload.Features); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	return nil
}

func validateLicenseTime(payload LicensePayload, now time.Time, futureTolerance time.Duration) error {
	nowUnix := now.UTC().Unix()
	toleranceSeconds := int64(futureTolerance / time.Second)
	if nowUnix < payload.IssuedAt-toleranceSeconds {
		return ErrLicenseNotYetValid
	}
	if nowUnix > payload.ExpiresAt {
		return ErrLicenseExpired
	}
	return nil
}

func validBotLimit(maxBots uint32) bool {
	switch maxBots {
	case 60, 120, 240, 300, 480, 960:
		return true
	default:
		return false
	}
}

func validateFeatures(features []string) error {
	if len(features) > 128 {
		return errors.New("too many license features")
	}
	seen := make(map[string]struct{}, len(features))
	for _, feature := range features {
		if feature == "" || len(feature) > 64 || strings.TrimSpace(feature) != feature {
			return fmt.Errorf("invalid feature %q", feature)
		}
		for _, char := range feature {
			if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-' {
				continue
			}
			return fmt.Errorf("invalid feature %q", feature)
		}
		if _, exists := seen[feature]; exists {
			return fmt.Errorf("duplicate feature %q", feature)
		}
		seen[feature] = struct{}{}
	}
	return nil
}

func normalizedFeatures(features []string) []string {
	result := append([]string(nil), features...)
	sort.Strings(result)
	return result
}

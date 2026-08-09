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
	signals map[string]string, appVersion uint32, now time.Time, futureTolerance time.Duration) (verifiedLicense, error) {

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
	if err := validateLicensePayload(payload, installationPublicKey, signals, appVersion, now, futureTolerance); err != nil {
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
	signals map[string]string, appVersion uint32, now time.Time, futureTolerance time.Duration) error {

	if payload.FormatVersion != CurrentFormatVersion {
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
	if payload.IssuedAt <= 0 || payload.ExpiresAt <= payload.IssuedAt {
		return fmt.Errorf("%w: invalid license time range", ErrInvalidEnvelope)
	}
	nowUnix := now.UTC().Unix()
	toleranceSeconds := int64(futureTolerance / time.Second)
	if nowUnix < payload.IssuedAt-toleranceSeconds {
		return ErrLicenseNotYetValid
	}
	if nowUnix > payload.ExpiresAt {
		return ErrLicenseExpired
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

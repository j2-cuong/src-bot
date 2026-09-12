package licenseguard

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

func TestValidateLicensePayloadLimitsValidityToThirtyDays(t *testing.T) {
	installationKey := ed25519.PublicKey(make([]byte, ed25519.PublicKeySize))
	for index := range installationKey {
		installationKey[index] = byte(index + 1)
	}
	signals := map[string]string{
		"machine_guid": rawBase64.EncodeToString(make([]byte, 32)),
		"smbios_uuid":  rawBase64.EncodeToString(bytesFilled(32, 1)),
	}
	issuedAt := int64(1_700_000_000)
	payload := LicensePayload{
		FormatVersion:         CurrentLicenseVersion,
		ProductID:             ProductID,
		LicenseID:             "test-license",
		Customer:              "test-customer",
		Generation:            1,
		IssuedAt:              issuedAt,
		ExpiresAt:             issuedAt + int64(maximumLicenseValidity.Seconds()),
		MaxBots:               180,
		QuotaScope:            machineQuotaScope(signals),
		QuotaGeneration:       1,
		Features:              []string{"BOT_RUNTIME"},
		InstallationPublicKey: rawBase64.EncodeToString(installationKey),
		Signals:               signals,
	}
	payload.MachineCode = machineCode(installationKey, signals)

	if err := validateLicensePayload(payload, installationKey, signals, 1); err != nil {
		t.Fatalf("30-day license rejected: %v", err)
	}
	payload.ExpiresAt++
	if err := validateLicensePayload(payload, installationKey, signals, 1); err == nil ||
		!strings.Contains(err.Error(), "exceeds 30 days") {
		t.Fatalf("31st-day license error = %v, want duration rejection", err)
	}
}

func TestValidateLicensePayloadRejectsBroadFeatures(t *testing.T) {
	installationKey := ed25519.PublicKey(make([]byte, ed25519.PublicKeySize))
	for index := range installationKey {
		installationKey[index] = byte(index + 1)
	}
	signals := map[string]string{
		"machine_guid": rawBase64.EncodeToString(make([]byte, 32)),
		"smbios_uuid":  rawBase64.EncodeToString(bytesFilled(32, 1)),
	}
	issuedAt := int64(1_700_000_000)
	base := LicensePayload{
		FormatVersion:         CurrentLicenseVersion,
		ProductID:             ProductID,
		LicenseID:             "test-license",
		Customer:              "test-customer",
		Generation:            1,
		IssuedAt:              issuedAt,
		ExpiresAt:             issuedAt + 86_400,
		MaxBots:               180,
		QuotaScope:            machineQuotaScope(signals),
		QuotaGeneration:       1,
		InstallationPublicKey: rawBase64.EncodeToString(installationKey),
		Signals:               signals,
	}
	base.MachineCode = machineCode(installationKey, signals)
	for _, features := range [][]string{{"FULL"}, {"BOT_RUNTIME", "FULL"}, {}} {
		payload := base
		payload.Features = features
		if err := validateLicensePayload(payload, installationKey, signals, 1); err == nil ||
			!strings.Contains(err.Error(), "features must contain exactly BOT_RUNTIME") {
			t.Fatalf("features=%v error=%v, want strict BOT_RUNTIME rejection", features, err)
		}
	}
}

func bytesFilled(length int, value byte) []byte {
	result := make([]byte, length)
	for index := range result {
		result[index] = value
	}
	return result
}

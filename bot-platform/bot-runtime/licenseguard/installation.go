package licenseguard

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strings"
)

type installationRecord struct {
	FormatVersion          int    `json:"format_version"`
	PrivateKey             string `json:"private_key"`
	Activated              bool   `json:"activated"`
	HighestGeneration      uint64 `json:"highest_generation"`
	HighestQuotaGeneration uint64 `json:"highest_quota_generation,omitempty"`
	QuotaScope             string `json:"quota_scope,omitempty"`
	LicenseID              string `json:"license_id,omitempty"`
	LicensePayloadSHA256   string `json:"license_payload_sha256,omitempty"`
	AcceptedExpiresAt      int64  `json:"accepted_expires_at,omitempty"`
	LastSeenAt             int64  `json:"last_seen_at,omitempty"`
}

func loadOrCreateInstallation(path string) (installationRecord, ed25519.PrivateKey, bool, error) {
	record, privateKey, err := loadInstallation(path)
	if err == nil {
		return record, privateKey, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return installationRecord{}, nil, false, err
	}
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return installationRecord{}, nil, false, fmt.Errorf("generate installation key: %w", err)
	}
	_ = publicKey
	record = installationRecord{
		FormatVersion: CurrentFormatVersion,
		PrivateKey:    rawBase64.EncodeToString(privateKey),
	}
	if err := saveInstallation(path, record); err != nil {
		clear(privateKey)
		return installationRecord{}, nil, false, fmt.Errorf("save installation key: %w", err)
	}
	return record, privateKey, true, nil
}

func loadInstallation(path string) (installationRecord, ed25519.PrivateKey, error) {
	var record installationRecord
	if err := readProtectedJSON(path, installationPurpose, &record); err != nil {
		return installationRecord{}, nil, err
	}
	if record.FormatVersion != CurrentFormatVersion {
		return installationRecord{}, nil, fmt.Errorf("unsupported installation format version %d", record.FormatVersion)
	}
	decoded, err := decodeBase64Field("installation private key", record.PrivateKey, ed25519.PrivateKeySize)
	if err != nil {
		return installationRecord{}, nil, err
	}
	privateKey := ed25519.PrivateKey(decoded)
	derived := ed25519.NewKeyFromSeed(privateKey[:ed25519.SeedSize])
	if subtle.ConstantTimeCompare(derived, privateKey) != 1 {
		clear(derived)
		clear(privateKey)
		return installationRecord{}, nil, errors.New("installation private key is inconsistent")
	}
	clear(derived)
	if record.Activated {
		if record.HighestGeneration == 0 || record.LicenseID == "" || record.LicensePayloadSHA256 == "" {
			clear(privateKey)
			return installationRecord{}, nil, errors.New("activated installation rollback anchor is incomplete")
		}
		if _, err := decodeBase64Field("installation license payload hash", record.LicensePayloadSHA256, sha256.Size); err != nil {
			clear(privateKey)
			return installationRecord{}, nil, err
		}
		if record.AcceptedExpiresAt <= 0 || record.LastSeenAt <= 0 {
			clear(privateKey)
			return installationRecord{}, nil, errors.New("activated installation time anchor is incomplete")
		}
		if err := validateLocalQuotaAnchor(record.QuotaScope, record.HighestQuotaGeneration); err != nil {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("activated installation quota anchor: %w", err)
		}
	} else if record.HighestGeneration != 0 || strings.TrimSpace(record.LicenseID) != "" || strings.TrimSpace(record.LicensePayloadSHA256) != "" {
		clear(privateKey)
		return installationRecord{}, nil, errors.New("inactive installation contains a rollback anchor")
	} else if record.AcceptedExpiresAt != 0 || record.LastSeenAt != 0 ||
		record.HighestQuotaGeneration != 0 || strings.TrimSpace(record.QuotaScope) != "" {
		clear(privateKey)
		return installationRecord{}, nil, errors.New("inactive installation contains a time anchor")
	}
	return record, privateKey, nil
}

func saveInstallation(path string, record installationRecord) error {
	return writeProtectedJSON(path, installationPurpose, record)
}

func installationPublicKey(privateKey ed25519.PrivateKey) ed25519.PublicKey {
	publicKey := privateKey.Public().(ed25519.PublicKey)
	return append(ed25519.PublicKey(nil), publicKey...)
}

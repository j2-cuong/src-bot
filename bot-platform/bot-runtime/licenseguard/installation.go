package licenseguard

import (
	"crypto/ecdh"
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
	FormatVersion            int    `json:"format_version"`
	PrivateKey               string `json:"private_key"`
	Activated                bool   `json:"activated"`
	HighestGeneration        uint64 `json:"highest_generation"`
	HighestQuotaGeneration   uint64 `json:"highest_quota_generation,omitempty"`
	QuotaScope               string `json:"quota_scope,omitempty"`
	LicenseID                string `json:"license_id,omitempty"`
	LicensePayloadSHA256     string `json:"license_payload_sha256,omitempty"`
	EncryptionPrivateKey     string `json:"encryption_private_key,omitempty"`
	EncryptedLicenseRequired bool   `json:"encrypted_license_required,omitempty"`
	AcceptedExpiresAt        int64  `json:"accepted_expires_at,omitempty"`
	LastSeenAt               int64  `json:"last_seen_at,omitempty"`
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
	encryptionKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		clear(privateKey)
		return installationRecord{}, nil, false, fmt.Errorf("generate installation encryption key: %w", err)
	}
	record = installationRecord{
		FormatVersion: CurrentFormatVersion,
		PrivateKey:    rawBase64.EncodeToString(privateKey),
		// Installation mới chỉ nhận license đã bọc; bản ghi cũ không có trường này
		// được phép chuyển tiếp một lần để không làm mất các máy đã kích hoạt.
		EncryptedLicenseRequired: true,
		EncryptionPrivateKey:     rawBase64.EncodeToString(encryptionKey.Bytes()),
	}
	if err := saveInstallation(path, record); err != nil {
		clear(privateKey)
		return installationRecord{}, nil, false, fmt.Errorf("save installation key: %w", err)
	}
	return record, privateKey, true, nil
}

// ensureInstallationEncryptionKey bổ sung khóa X25519 cho installation cũ mà
// không thay Ed25519 identity/rollback anchor. Gọi dưới installation lock.
func ensureInstallationEncryptionKey(path string, record installationRecord) (installationRecord, *ecdh.PrivateKey, error) {
	if strings.TrimSpace(record.EncryptionPrivateKey) != "" {
		raw, err := decodeBase64Field("installation encryption private key", record.EncryptionPrivateKey, 32)
		if err != nil {
			return installationRecord{}, nil, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, err)
		}
		key, err := ecdh.X25519().NewPrivateKey(raw)
		clear(raw)
		if err != nil {
			return installationRecord{}, nil, fmt.Errorf("%w: invalid X25519 private key", ErrProtectedStateInvalid)
		}
		return record, key, nil
	}
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return installationRecord{}, nil, fmt.Errorf("generate installation encryption key: %w", err)
	}
	record.EncryptionPrivateKey = rawBase64.EncodeToString(key.Bytes())
	if err := saveInstallation(path, record); err != nil {
		return installationRecord{}, nil, fmt.Errorf("save installation encryption key: %w", err)
	}
	return record, key, nil
}

func loadInstallation(path string) (installationRecord, ed25519.PrivateKey, error) {
	var record installationRecord
	if err := readProtectedJSON(path, installationPurpose, &record); err != nil {
		return installationRecord{}, nil, err
	}
	if record.FormatVersion != CurrentFormatVersion {
		return installationRecord{}, nil, fmt.Errorf("%w: unsupported installation format version %d",
			ErrProtectedStateInvalid, record.FormatVersion)
	}
	decoded, err := decodeBase64Field("installation private key", record.PrivateKey, ed25519.PrivateKeySize)
	if err != nil {
		return installationRecord{}, nil, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, err)
	}
	privateKey := ed25519.PrivateKey(decoded)
	derived := ed25519.NewKeyFromSeed(privateKey[:ed25519.SeedSize])
	if subtle.ConstantTimeCompare(derived, privateKey) != 1 {
		clear(derived)
		clear(privateKey)
		return installationRecord{}, nil, fmt.Errorf("%w: installation private key is inconsistent",
			ErrProtectedStateInvalid)
	}
	clear(derived)
	if strings.TrimSpace(record.EncryptionPrivateKey) != "" {
		raw, keyErr := decodeBase64Field("installation encryption private key", record.EncryptionPrivateKey, 32)
		if keyErr != nil {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, keyErr)
		}
		if _, keyErr = ecdh.X25519().NewPrivateKey(raw); keyErr != nil {
			clear(raw)
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: invalid installation encryption key", ErrProtectedStateInvalid)
		}
		clear(raw)
	} else if record.EncryptedLicenseRequired {
		clear(privateKey)
		return installationRecord{}, nil, fmt.Errorf("%w: encrypted license key missing", ErrProtectedStateInvalid)
	}
	if record.Activated {
		if record.HighestGeneration == 0 || record.LicenseID == "" || record.LicensePayloadSHA256 == "" {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: activated installation rollback anchor is incomplete",
				ErrProtectedStateInvalid)
		}
		if _, err := decodeBase64Field("installation license payload hash", record.LicensePayloadSHA256, sha256.Size); err != nil {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, err)
		}
		if record.AcceptedExpiresAt <= 0 || record.LastSeenAt <= 0 {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: activated installation time anchor is incomplete",
				ErrProtectedStateInvalid)
		}
		if err := validateLocalQuotaAnchor(record.QuotaScope, record.HighestQuotaGeneration); err != nil {
			clear(privateKey)
			return installationRecord{}, nil, fmt.Errorf("%w: activated installation quota anchor: %v",
				ErrProtectedStateInvalid, err)
		}
	} else if record.HighestGeneration != 0 || strings.TrimSpace(record.LicenseID) != "" || strings.TrimSpace(record.LicensePayloadSHA256) != "" {
		clear(privateKey)
		return installationRecord{}, nil, fmt.Errorf("%w: inactive installation contains a rollback anchor",
			ErrProtectedStateInvalid)
	} else if record.AcceptedExpiresAt != 0 || record.LastSeenAt != 0 ||
		record.HighestQuotaGeneration != 0 || strings.TrimSpace(record.QuotaScope) != "" {
		clear(privateKey)
		return installationRecord{}, nil, fmt.Errorf("%w: inactive installation contains a time anchor",
			ErrProtectedStateInvalid)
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

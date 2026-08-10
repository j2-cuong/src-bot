package licenseguard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"
)

const quotaAnchorFormatVersion = 1

const quotaAnchorPurposePrefix = "kiemthe/bot-platform/machine-quota-anchor/v1\x00"

type quotaAnchorRecord struct {
	FormatVersion          int    `json:"format_version"`
	QuotaScope             string `json:"quota_scope"`
	HighestQuotaGeneration uint64 `json:"highest_quota_generation"`
	LicensePayloadSHA256   string `json:"license_payload_sha256"`
	MaxBots                uint32 `json:"max_bots"`
	LastSeenAt             int64  `json:"last_seen_at"`
	BootIdentifier         string `json:"boot_identifier"`
	UptimeMilliseconds     uint64 `json:"uptime_milliseconds"`
}

type machineClockSample struct {
	BootIdentifier string
	Uptime         time.Duration
}

func loadQuotaAnchor(path, expectedScope string) (quotaAnchorRecord, bool, error) {
	var anchor quotaAnchorRecord
	if err := readProtectedJSON(path, quotaAnchorPurpose(expectedScope), &anchor); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return quotaAnchorRecord{}, false, nil
		}
		return quotaAnchorRecord{}, false, err
	}
	if err := validateQuotaAnchor(anchor, expectedScope); err != nil {
		return quotaAnchorRecord{}, false, fmt.Errorf("%w: %v", ErrProtectedStateInvalid, err)
	}
	return anchor, true, nil
}

func validateQuotaAnchor(anchor quotaAnchorRecord, expectedScope string) error {
	if anchor.FormatVersion != quotaAnchorFormatVersion {
		return fmt.Errorf("unsupported machine quota anchor version %d", anchor.FormatVersion)
	}
	if anchor.QuotaScope != expectedScope {
		return errors.New("machine quota anchor scope does not match")
	}
	if err := validateQuotaScope(anchor.QuotaScope); err != nil {
		return err
	}
	if anchor.HighestQuotaGeneration == 0 || anchor.LicensePayloadSHA256 == "" ||
		!validBotLimit(anchor.MaxBots) || anchor.LastSeenAt <= 0 || anchor.BootIdentifier == "" ||
		len(anchor.BootIdentifier) > 64 || anchor.UptimeMilliseconds == 0 {
		return errors.New("machine quota anchor is incomplete")
	}
	if _, err := decodeBase64Field("machine quota anchor payload hash",
		anchor.LicensePayloadSHA256, sha256.Size); err != nil {
		return err
	}
	return nil
}

func saveQuotaAnchor(path string, anchor quotaAnchorRecord) error {
	if err := validateQuotaAnchor(anchor, anchor.QuotaScope); err != nil {
		return err
	}
	return writeProtectedJSON(path, quotaAnchorPurpose(anchor.QuotaScope), anchor)
}

func quotaAnchorPurpose(scope string) []byte {
	return []byte(quotaAnchorPurposePrefix + scope)
}

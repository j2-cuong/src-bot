package licenseguard

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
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
		return fmt.Errorf("%w: max_bots must be one of %s", ErrInvalidEnvelope, LicensedBotLimitsText())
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

// LicensedBotLimits là các bậc trần bot mà hệ thống cấp key phát hành.
//
// NGUỒN SỰ THẬT là web cấp key, KHÔNG phải tệp này. Web khai bộ này ở hai chỗ
// và cả hai phải khớp với hằng số dưới đây:
//
//	key-activation/web/src/lib/env.ts      BOT_LIMITS = {free: 90, plus: 180, pro: 960}
//	key-activation/web/src/lib/license.ts  ISSUED_BOT_LIMITS = [90, 180, 960]
//
// Go chỉ được PHẢN ÁNH bộ đó. Lệch một giá trị nghĩa là license web ký ra hợp
// lệ về chữ ký nhưng bị validateLicensePayload trả ErrInvalidEnvelope, và bot
// không khởi động được — hỏng theo kiểu khó truy nhất, vì chữ ký thì đúng.
//
// Vì sao phải ghi rõ đến vậy: bản trước Go giữ một bộ RIÊNG
// {60, 120, 240, 300, 480, 960} trong khi web phát hành {90, 180, 960}. Giao của
// hai bộ chỉ có đúng một giá trị 960, nên mọi key hạng free (90) và plus (180)
// đều bị từ chối — kể cả key mặc định của cơ sở dữ liệu, vì schema.sql khai
// `max_bots INTEGER NOT NULL DEFAULT 90`. Chính script đối chiếu hợp đồng của
// web (scripts/audit-license-contract.ts) cũng dựng fixture max_bots = 180 rồi
// khẳng định Go phải xác minh được, nên script đó không thể xanh với bộ cũ.
//
// Đổi bậc giá thì sửa web TRƯỚC, rồi sửa hằng số này cho khớp, rồi chạy
// `npx tsx scripts/audit-license-contract.ts` để hai bên tự đối chiếu.
var LicensedBotLimits = [...]uint32{90, 180, 960}

// ValidBotLimit cho biết một trần bot có thuộc bậc phát hành hay không.
//
// Xuất ra ngoài gói để loginprobe dùng CHUNG đúng một bộ. Trước đây loginprobe
// giữ bản sao riêng của danh sách này (validRuntimeBotLimit), và hai bản sao
// trong cùng một kho mã là đủ để sinh ra chính cái lệch đã mô tả ở trên.
func ValidBotLimit(maxBots uint32) bool {
	for _, limit := range LicensedBotLimits {
		if maxBots == limit {
			return true
		}
	}
	return false
}

// LicensedBotLimitsText liệt kê các bậc để đưa vào thông báo lỗi, sinh từ chính
// LicensedBotLimits nên không bao giờ lệch với danh sách thật.
func LicensedBotLimitsText() string {
	parts := make([]string, 0, len(LicensedBotLimits))
	for _, limit := range LicensedBotLimits {
		parts = append(parts, strconv.FormatUint(uint64(limit), 10))
	}
	return strings.Join(parts, ", ")
}

func validBotLimit(maxBots uint32) bool {
	return ValidBotLimit(maxBots)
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

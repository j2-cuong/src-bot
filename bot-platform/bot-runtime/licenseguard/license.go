package licenseguard

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	sealedDomain      = "kiemthe-license-sealed-v1\x00"
	sealedInfo        = "kiemthe-license-wrap-v1\x00"
	sealedBoxOverhead = 32 + 12 + 16
)

type verifiedLicense struct {
	payload     LicensePayload
	payloadHash [32]byte
	machineCode string
	issuerKeyID string
	encrypted   bool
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
	return verifyLicenseBytes(encoded, issuerPublicKey, installationPublicKey, nil, signals, appVersion, false)
}

func verifyInstallationLicenseFile(path string, issuerPublicKey, installationPublicKey ed25519.PublicKey,
	installationEncryptionPrivate *ecdh.PrivateKey, signals map[string]string, appVersion uint32,
	requireEncrypted bool) (verifiedLicense, error) {
	encoded, err := readLimited(path, maximumEnvelopeSize)
	if errors.Is(err, os.ErrNotExist) {
		return verifiedLicense{}, ErrLicenseMissing
	}
	if err != nil {
		return verifiedLicense{}, fmt.Errorf("read license: %w", err)
	}
	return verifyLicenseBytes(encoded, issuerPublicKey, installationPublicKey, installationEncryptionPrivate, signals, appVersion, requireEncrypted)
}

// [FIX_LICENSE_X25519 2026-09-12] Xác thực KTLIC2 và giải mã chỉ sau khi đã
// kiểm chữ ký issuer, tránh oracle ECDH cho dữ liệu chưa được cấp phép.
func verifyLicenseBytes(encoded []byte, issuerPublicKey, installationPublicKey ed25519.PublicKey,
	installationEncryptionPrivate *ecdh.PrivateKey, signals map[string]string, appVersion uint32,
	requireEncrypted bool) (verifiedLicense, error) {
	var envelope LicenseEnvelope
	if err := decodeStrict(encoded, &envelope); err != nil {
		return verifiedLicense{}, fmt.Errorf("%w: decode envelope: %v", ErrInvalidEnvelope, err)
	}
	if envelope.Format != LicenseEnvelopeFormat && envelope.Format != LicenseEnvelopeFormatSealed {
		return verifiedLicense{}, fmt.Errorf("%w: format %q", ErrInvalidEnvelope, envelope.Format)
	}
	if requireEncrypted && envelope.Format != LicenseEnvelopeFormatSealed {
		return verifiedLicense{}, fmt.Errorf("%w: encrypted license required", ErrInvalidEnvelope)
	}
	wantedKeyID := IssuerKeyID(issuerPublicKey)
	if envelope.IssuerKeyID != wantedKeyID {
		return verifiedLicense{}, fmt.Errorf("%w: issuer key id %q", ErrInvalidSignature, envelope.IssuerKeyID)
	}
	box, err := decodeBase64Field("license payload", envelope.Payload, -1)
	if err != nil || len(box) == 0 || len(box) > maximumEnvelopeSize {
		return verifiedLicense{}, fmt.Errorf("%w: invalid payload", ErrInvalidEnvelope)
	}
	signature, err := decodeBase64Field("license signature", envelope.Signature, ed25519.SignatureSize)
	if err != nil {
		return verifiedLicense{}, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	var rawPayload []byte
	if envelope.Format == LicenseEnvelopeFormatSealed {
		if requireEncrypted == false && installationEncryptionPrivate == nil {
			return verifiedLicense{}, ErrInvalidEnvelope
		}
		if requireEncrypted && installationEncryptionPrivate == nil {
			return verifiedLicense{}, ErrInvalidEnvelope
		}
		if installationEncryptionPrivate == nil {
			return verifiedLicense{}, ErrInvalidEnvelope
		}
		// Hỗ trợ cả KTLIC2 dạng box gọn và dạng envelope tách trường để web dễ kiểm tra.
		if envelope.EphemeralPublicKey != "" {
			eph, e1 := decodeBase64Field("ephemeral public key", envelope.EphemeralPublicKey, 32)
			nonce, e2 := decodeBase64Field("license nonce", envelope.Nonce, 12)
			if e1 != nil || e2 != nil {
				return verifiedLicense{}, ErrInvalidEnvelope
			}
			if envelope.RecipientPublicKey != "" {
				rec, e3 := decodeBase64Field("recipient public key", envelope.RecipientPublicKey, 32)
				if e3 != nil || !bytes.Equal(rec, installationEncryptionPrivate.PublicKey().Bytes()) {
					return verifiedLicense{}, ErrInstallationMismatch
				}
			}
			if envelope.InstallationPublicKey != "" {
				inst, e4 := decodeBase64Field("installation public key", envelope.InstallationPublicKey, ed25519.PublicKeySize)
				if e4 != nil || !bytes.Equal(inst, installationPublicKey) {
					return verifiedLicense{}, ErrInstallationMismatch
				}
			}
			box = append(append(eph, nonce...), box...)
		}
		outer := append([]byte(sealedDomain), box...)
		validOuter := ed25519.Verify(issuerPublicKey, outer, signature)
		if !validOuter && envelope.EphemeralPublicKey != "" {
			eph, _ := decodeBase64Field("ephemeral public key", envelope.EphemeralPublicKey, 32)
			nonce, _ := decodeBase64Field("license nonce", envelope.Nonce, 12)
			recipient := installationEncryptionPrivate.PublicKey().Bytes()
			install := installationPublicKey
			alt := append([]byte(sealedDomain), eph...)
			alt = append(alt, recipient...)
			alt = append(alt, install...)
			alt = append(alt, nonce...)
			alt = append(alt, box[44:]...)
			validOuter = ed25519.Verify(issuerPublicKey, alt, signature)
			clear(alt)
		}
		if !validOuter {
			clear(outer)
			return verifiedLicense{}, ErrInvalidSignature
		}
		clear(outer)
		if len(box) < sealedBoxOverhead || len(box) > maximumEnvelopeSize {
			return verifiedLicense{}, ErrInvalidEnvelope
		}
		rawPayload, err = openSealedBox(box, installationEncryptionPrivate, installationPublicKey)
		if err != nil {
			return verifiedLicense{}, err
		}
		defer clear(rawPayload)
		var inner LicenseEnvelope
		if err := decodeStrict(rawPayload, &inner); err != nil || inner.Format != LicenseEnvelopeFormat {
			return verifiedLicense{}, fmt.Errorf("%w: sealed inner envelope", ErrInvalidEnvelope)
		}
		innerBytes, err := jsonMarshal(inner)
		if err != nil {
			return verifiedLicense{}, err
		}
		verified, err := verifyLicenseBytes(innerBytes, issuerPublicKey, installationPublicKey, nil, signals, appVersion, false)
		if err != nil {
			return verifiedLicense{}, err
		}
		if verified.payload.InstallationEncryptionPublicKey == "" {
			return verifiedLicense{}, ErrInstallationMismatch
		}
		decoded, err := decodeBase64Field("license installation encryption public key", verified.payload.InstallationEncryptionPublicKey, 32)
		if err != nil || !bytes.Equal(decoded, installationEncryptionPrivate.PublicKey().Bytes()) {
			return verifiedLicense{}, ErrInstallationMismatch
		}
		verified.encrypted = true
		return verified, nil
	}
	rawPayload = box
	if len(rawPayload) == 0 || len(rawPayload) > maximumEnvelopeSize {
		return verifiedLicense{}, fmt.Errorf("%w: invalid payload", ErrInvalidEnvelope)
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
		encrypted:   false,
	}, nil
}

func openSealedBox(box []byte, private *ecdh.PrivateKey, installationEd ed25519.PublicKey) ([]byte, error) {
	if len(box) < sealedBoxOverhead {
		return nil, ErrInvalidEnvelope
	}
	eph, err := ecdh.X25519().NewPublicKey(box[:32])
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	shared, err := private.ECDH(eph)
	if err != nil {
		return nil, ErrInvalidSignature
	}
	defer clear(shared)
	recipient := private.PublicKey().Bytes()
	salt := append(append([]byte(nil), box[:32]...), recipient...)
	key := hkdfSHA256(shared, salt, []byte(sealedInfo), 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, ciphertext := box[32:44], box[44:]
	aad := append([]byte(sealedDomain), box[:32]...)
	aad = append(aad, recipient...)
	aad = append(aad, installationEd...)
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	clear(aad)
	if err != nil {
		return nil, ErrInvalidSignature
	}
	return plaintext, nil
}

func hkdfSHA256(secret, salt, info []byte, length int) []byte {
	prkMac := hmac.New(sha256.New, salt)
	_, _ = prkMac.Write(secret)
	prk := prkMac.Sum(nil)
	defer clear(prk)
	out := make([]byte, 0, length)
	var prev []byte
	for counter := byte(1); len(out) < length; counter++ {
		m := hmac.New(sha256.New, prk)
		m.Write(prev)
		m.Write(info)
		m.Write([]byte{counter})
		prev = m.Sum(nil)
		out = append(out, prev...)
	}
	return out[:length]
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
	// [FIX_LICENSE_FEATURES 2026-09-12] Release runtime chỉ có một capability
	// duy nhất. Cho phép feature tùy ý biến payload ký thành một cổng cấp quyền
	// mới: kẻ phát hành (hoặc bản vá parser) có thể lách sang FULL/ADMIN mà các
	// hot path không hề hiểu. Giữ policy khớp web: đúng một BOT_RUNTIME.
	if len(features) != 1 || features[0] != "BOT_RUNTIME" {
		return errors.New("features must contain exactly BOT_RUNTIME")
	}
	return nil
}

func normalizedFeatures(features []string) []string {
	result := append([]string(nil), features...)
	sort.Strings(result)
	return result
}

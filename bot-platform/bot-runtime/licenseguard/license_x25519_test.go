package licenseguard

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

// [FIX_LICENSE_X25519 2026-09-12] Smoke test đảm bảo KTLIC2 không giải mã
// được bằng khóa cài đặt khác (chặn việc sao chép license giữa máy).
func TestVerifySealedLicenseRejectsWrongRecipient(t *testing.T) {
	issuerPub, issuerPriv, _ := ed25519.GenerateKey(rand.Reader)
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	recipient, _ := ecdh.X25519().GenerateKey(rand.Reader)
	wrongRecipient, _ := ecdh.X25519().GenerateKey(rand.Reader)
	signals := map[string]string{"machine_guid": rawBase64.EncodeToString(bytesFilled(32, 1)), "smbios_uuid": rawBase64.EncodeToString(bytesFilled(32, 2))}
	now := int64(1_700_000_000)
	payload := LicensePayload{FormatVersion: CurrentLicenseVersion, ProductID: ProductID, LicenseID: "sealed-test", Customer: "test", Generation: 1, IssuedAt: now, ExpiresAt: now + 3600, MaxBots: 180, QuotaScope: machineQuotaScope(signals), QuotaGeneration: 1, Features: []string{"BOT_RUNTIME"}, InstallationPublicKey: rawBase64.EncodeToString(edPub), InstallationEncryptionPublicKey: rawBase64.EncodeToString(recipient.PublicKey().Bytes()), Signals: signals}
	payload.MachineCode = machineCode(edPub, signals)
	rawPayload, _ := jsonMarshal(payload)
	inner := LicenseEnvelope{Format: LicenseEnvelopeFormat, Payload: rawBase64.EncodeToString(rawPayload), Signature: rawBase64.EncodeToString(ed25519.Sign(issuerPriv, rawPayload)), IssuerKeyID: IssuerKeyID(issuerPub)}
	innerRaw, _ := jsonMarshal(inner)
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	shared, _ := eph.ECDH(recipient.PublicKey())
	salt := append(append([]byte(nil), eph.PublicKey().Bytes()...), recipient.PublicKey().Bytes()...)
	key := hkdfSHA256(shared, salt, []byte(sealedInfo), 32)
	cipherBlock, _ := aes.NewCipher(key)
	block, _ := cipher.NewGCM(cipherBlock)
	nonce := make([]byte, block.NonceSize())
	_, _ = rand.Read(nonce)
	aad := append([]byte(sealedDomain), eph.PublicKey().Bytes()...)
	aad = append(aad, recipient.PublicKey().Bytes()...)
	aad = append(aad, edPub...)
	ciphertext := block.Seal(nil, nonce, innerRaw, aad)
	box := append(append(eph.PublicKey().Bytes(), nonce...), ciphertext...)
	outer := LicenseEnvelope{Format: LicenseEnvelopeFormatSealed, Payload: rawBase64.EncodeToString(box), Signature: rawBase64.EncodeToString(ed25519.Sign(issuerPriv, append([]byte(sealedDomain), box...))), IssuerKeyID: IssuerKeyID(issuerPub)}
	encoded, _ := jsonMarshal(outer)
	if _, err := verifyLicenseBytes(encoded, issuerPub, edPub, wrongRecipient, signals, 1, true); err == nil {
		t.Fatal("wrong recipient unexpectedly accepted")
	}
}

func TestVerifySealedLicenseExplicitWebEnvelope(t *testing.T) {
	issuerPub, issuerPriv, _ := ed25519.GenerateKey(rand.Reader)
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	recipient, _ := ecdh.X25519().GenerateKey(rand.Reader)
	signals := map[string]string{"machine_guid": rawBase64.EncodeToString(bytesFilled(32, 3)), "smbios_uuid": rawBase64.EncodeToString(bytesFilled(32, 4))}
	now := int64(1_700_000_000)
	payload := LicensePayload{FormatVersion: CurrentLicenseVersion, ProductID: ProductID, LicenseID: "sealed-explicit", Customer: "test", Generation: 1, IssuedAt: now, ExpiresAt: now + 3600, MaxBots: 90, QuotaScope: machineQuotaScope(signals), QuotaGeneration: 1, Features: []string{"BOT_RUNTIME"}, InstallationPublicKey: rawBase64.EncodeToString(edPub), InstallationEncryptionPublicKey: rawBase64.EncodeToString(recipient.PublicKey().Bytes()), Signals: signals}
	payload.MachineCode = machineCode(edPub, signals)
	rawPayload, _ := jsonMarshal(payload)
	inner := LicenseEnvelope{Format: LicenseEnvelopeFormat, Payload: rawBase64.EncodeToString(rawPayload), Signature: rawBase64.EncodeToString(ed25519.Sign(issuerPriv, rawPayload)), IssuerKeyID: IssuerKeyID(issuerPub)}
	innerRaw, _ := jsonMarshal(inner)
	eph, _ := ecdh.X25519().GenerateKey(rand.Reader)
	shared, _ := eph.ECDH(recipient.PublicKey())
	ephRaw, recipientRaw := eph.PublicKey().Bytes(), recipient.PublicKey().Bytes()
	key := hkdfSHA256(shared, append(append([]byte(nil), ephRaw...), recipientRaw...), []byte(sealedInfo), 32)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	aad := append([]byte(sealedDomain), ephRaw...)
	aad = append(aad, recipientRaw...)
	aad = append(aad, edPub...)
	ciphertext := gcm.Seal(nil, nonce, innerRaw, aad)
	signed := append([]byte(sealedDomain), ephRaw...)
	signed = append(signed, recipientRaw...)
	signed = append(signed, edPub...)
	signed = append(signed, nonce...)
	signed = append(signed, ciphertext...)
	outer := LicenseEnvelope{Format: LicenseEnvelopeFormatSealed, Payload: rawBase64.EncodeToString(ciphertext), Signature: rawBase64.EncodeToString(ed25519.Sign(issuerPriv, signed)), IssuerKeyID: IssuerKeyID(issuerPub), EphemeralPublicKey: rawBase64.EncodeToString(ephRaw), RecipientPublicKey: rawBase64.EncodeToString(recipientRaw), InstallationPublicKey: rawBase64.EncodeToString(edPub), Nonce: rawBase64.EncodeToString(nonce)}
	encoded, _ := jsonMarshal(outer)
	if _, err := verifyLicenseBytes(encoded, issuerPub, edPub, recipient, signals, 1, true); err != nil {
		t.Fatalf("explicit web envelope rejected: %v", err)
	}
}

package licenseguard

import (
	"crypto/ed25519"
	"time"
)

const (
	ProductID                   = "kiemthe-bot"
	ActivationEnvelopeFormat    = "KTACT1"
	ActivationEnvelopeFormatV2  = "KTACT2"
	LicenseEnvelopeFormat       = "KTLIC1"
	LicenseEnvelopeFormatSealed = "KTLIC2"
	CurrentFormatVersion        = 1
	CurrentLicenseVersion       = 4
	InstallationFileName        = "license.install"
	ActivationRequestFileName   = "activation-request.ktact"
	LicenseFileName             = "license.lic"
	StateFileName               = "license.state"

	defaultCheckInterval     = 5 * time.Minute
	defaultRollbackTolerance = 48 * time.Hour
	licenseFutureTolerance   = 5 * time.Minute
	maximumLicenseValidity   = 30 * 24 * time.Hour
	maximumEnvelopeSize      = 64 * 1024
	maximumProtectedFileSize = 64 * 1024
)

// ActivationEnvelope is the transport written to activation-request.ktact.
type ActivationEnvelope struct {
	Format    string `json:"format"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// ActivationPayload is signed by the installation private key. Signals hold
// only normalized, domain-separated hashes and are safe to send to the issuer.
type ActivationPayload struct {
	FormatVersion                   int               `json:"format_version"`
	ProductID                       string            `json:"product_id"`
	RequestID                       string            `json:"request_id"`
	CreatedAt                       int64             `json:"created_at"`
	InstallationPublicKey           string            `json:"installation_public_key"`
	InstallationEncryptionPublicKey string            `json:"installation_encryption_public_key,omitempty"`
	MachineCode                     string            `json:"machine_code"`
	Signals                         map[string]string `json:"signals"`
}

// ActivationInfo describes the request produced by EnsureActivationRequest.
type ActivationInfo struct {
	RequestPath           string
	MachineCode           string
	InstallationPublicKey string
	CreatedInstallation   bool
}

// LicenseEnvelope is the exact transport consumed from license.lic.
type LicenseEnvelope struct {
	Format                string `json:"format"`
	Payload               string `json:"payload"`
	Signature             string `json:"signature"`
	IssuerKeyID           string `json:"issuer_key_id"`
	EphemeralPublicKey    string `json:"ephemeral_public_key,omitempty"`
	RecipientPublicKey    string `json:"recipient_public_key,omitempty"`
	InstallationPublicKey string `json:"installation_public_key,omitempty"`
	Nonce                 string `json:"nonce,omitempty"`
}

// LicensePayload is signed by the offline issuer. Version zero means that the
// corresponding lower or upper application-version bound is not enforced.
type LicensePayload struct {
	FormatVersion                   int               `json:"format_version"`
	ProductID                       string            `json:"product_id"`
	LicenseID                       string            `json:"license_id"`
	Customer                        string            `json:"customer"`
	Generation                      uint64            `json:"generation"`
	IssuedAt                        int64             `json:"issued_at"`
	ExpiresAt                       int64             `json:"expires_at"`
	MinAppVersion                   uint32            `json:"min_app_version"`
	MaxAppVersion                   uint32            `json:"max_app_version"`
	MaxBots                         uint32            `json:"max_bots"`
	QuotaScope                      string            `json:"quota_scope"`
	QuotaGeneration                 uint64            `json:"quota_generation"`
	Features                        []string          `json:"features"`
	InstallationPublicKey           string            `json:"installation_public_key"`
	InstallationEncryptionPublicKey string            `json:"installation_encryption_public_key,omitempty"`
	MachineCode                     string            `json:"machine_code"`
	Signals                         map[string]string `json:"signals"`
}

// Config controls Guard construction. A nil IssuerPublicKey uses the embedded
// generated key. AppVersion zero defers version-policy enforcement until
// loginprobe has a release version contract.
type Config struct {
	Directory              string
	IssuerPublicKey        ed25519.PublicKey
	AppVersion             uint32
	CheckInterval          time.Duration
	ClockRollbackTolerance time.Duration
	Now                    func() time.Time
}

// Snapshot is the last successfully verified license context. Callers should
// use Check before starting a protected operation and Current for cached reads.
type Snapshot struct {
	LicenseID       string
	Customer        string
	Generation      uint64
	IssuedAt        time.Time
	ExpiresAt       time.Time
	MaxBots         uint32
	QuotaScope      string
	QuotaGeneration uint64
	Features        []string
	MachineCode     string
	IssuerKeyID     string
	PayloadSHA256   [32]byte
}

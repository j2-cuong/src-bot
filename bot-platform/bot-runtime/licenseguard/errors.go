package licenseguard

import "errors"

var (
	ErrUnsupported            = errors.New("offline machine licensing is unsupported on this platform")
	ErrActivationRequired     = errors.New("activation is required")
	ErrLicenseStateMissing    = errors.New("protected license state is missing")
	ErrQuotaAnchorMissing     = errors.New("machine-wide quota anchor is missing")
	ErrLicenseMissing         = errors.New("license file is missing")
	ErrIssuerKeyNotConfigured = errors.New("trusted issuer public key is not pinned (embedded key is all zero)")
	ErrIssuerKeyIntegrity     = errors.New("trusted issuer public key integrity check failed")
	ErrInvalidEnvelope        = errors.New("invalid license envelope")
	ErrInvalidSignature       = errors.New("invalid license signature")
	ErrWrongProduct           = errors.New("license is for a different product")
	ErrInstallationMismatch   = errors.New("license installation binding does not match")
	ErrMachineMismatch        = errors.New("license machine binding does not match")
	ErrLicenseExpired         = errors.New("license has expired")
	ErrLicenseNotYetValid     = errors.New("license issue time is in the future")
	ErrLicenseRollback        = errors.New("license generation rollback detected")
	ErrLicenseConflict        = errors.New("different license payload reused an accepted generation")
	ErrClockRollback          = errors.New("system clock rollback detected")
	ErrAppVersion             = errors.New("application version is outside the licensed range")
	ErrFeatureMissing         = errors.New("license feature is not granted")
	ErrBotLimitExceeded       = errors.New("licensed bot limit is exhausted")
	ErrLicenseChanged         = errors.New("active bot license identity changed")
	ErrLicenseCheckStale      = errors.New("license verification result is stale")
	ErrGuardClosed            = errors.New("license guard is closed")
)

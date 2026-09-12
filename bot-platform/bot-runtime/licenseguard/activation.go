package licenseguard

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"time"
)

// EnsureActivationRequest creates the machine-bound installation identity when
// necessary and writes a fresh signed activation-request.ktact for the issuer.
// Existing installation keys are never silently replaced when unreadable.
func EnsureActivationRequest(directory string) (ActivationInfo, error) {
	paths, err := resolvePaths(directory)
	if err != nil {
		return ActivationInfo{}, err
	}
	unlock, err := acquireInstallationLock(paths.directory)
	if err != nil {
		return ActivationInfo{}, err
	}
	info, requestErr := ensureActivationRequest(paths)
	if unlockErr := unlock(); requestErr == nil && unlockErr != nil {
		requestErr = unlockErr
	}
	return info, requestErr
}

func ensureActivationRequest(paths filePaths) (ActivationInfo, error) {
	// [FIX_LICENSE_X25519 2026-09-12] KTACT2 mang public key X25519 để issuer
	// có thể bọc license đúng máy đích.
	record, privateKey, created, err := loadOrCreateInstallation(paths.install)
	if err != nil {
		return ActivationInfo{}, err
	}
	defer clear(privateKey)
	installation, encryptionKey, err := ensureInstallationEncryptionKey(paths.install, record)
	if err != nil {
		return ActivationInfo{}, err
	}
	_ = installation
	publicKey := installationPublicKey(privateKey)
	signals, err := collectMachineSignals()
	if err != nil {
		return ActivationInfo{}, err
	}
	machine := machineCode(publicKey, signals)
	requestIDBytes := make([]byte, 16)
	if _, err := rand.Read(requestIDBytes); err != nil {
		return ActivationInfo{}, fmt.Errorf("generate activation request id: %w", err)
	}
	payload := ActivationPayload{
		FormatVersion:                   2,
		ProductID:                       ProductID,
		RequestID:                       rawBase64.EncodeToString(requestIDBytes),
		CreatedAt:                       time.Now().UTC().Unix(),
		InstallationPublicKey:           rawBase64.EncodeToString(publicKey),
		InstallationEncryptionPublicKey: rawBase64.EncodeToString(encryptionKey.PublicKey().Bytes()),
		MachineCode:                     machine,
		Signals:                         cloneSignals(signals),
	}
	rawPayload, err := jsonMarshal(payload)
	if err != nil {
		return ActivationInfo{}, fmt.Errorf("encode activation payload: %w", err)
	}
	signature := ed25519.Sign(privateKey, rawPayload)
	envelope := ActivationEnvelope{
		Format:    ActivationEnvelopeFormatV2,
		Payload:   rawBase64.EncodeToString(rawPayload),
		Signature: rawBase64.EncodeToString(signature),
	}
	encoded, err := jsonMarshal(envelope)
	if err != nil {
		return ActivationInfo{}, fmt.Errorf("encode activation envelope: %w", err)
	}
	if len(encoded) > maximumEnvelopeSize {
		return ActivationInfo{}, errors.New("activation envelope exceeds the size limit")
	}
	if err := writeAtomic(paths.activation, encoded, 0o600); err != nil {
		return ActivationInfo{}, fmt.Errorf("write activation request: %w", err)
	}
	return ActivationInfo{
		RequestPath:           paths.activation,
		MachineCode:           machine,
		InstallationPublicKey: rawBase64.EncodeToString(publicKey),
		CreatedInstallation:   created,
	}, nil
}

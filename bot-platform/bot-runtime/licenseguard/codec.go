package licenseguard

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

var rawBase64 = base64.RawURLEncoding

func decodeStrict(data []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

func decodeBase64Field(name, value string, expectedLength int) ([]byte, error) {
	if value == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	decoded, err := rawBase64.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", name, err)
	}
	if expectedLength >= 0 && len(decoded) != expectedLength {
		return nil, fmt.Errorf("%s has length %d, want %d", name, len(decoded), expectedLength)
	}
	return decoded, nil
}

// IssuerKeyID returns the identifier placed in KTLIC1 envelopes.
func IssuerKeyID(publicKey ed25519.PublicKey) string {
	digest := sha256.Sum256(publicKey)
	return hex.EncodeToString(digest[:8])
}

func embeddedIssuerPublicKey() (ed25519.PublicKey, error) {
	material := trustedIssuerPublicKeyMaterial()
	configured := false
	for _, value := range material {
		configured = configured || value != 0
	}
	if !configured {
		return nil, ErrIssuerKeyNotConfigured
	}
	approvedDigest, err := approvedIssuerKeyDigest()
	if err != nil {
		return nil, err
	}
	materialDigest := sha256.Sum256(material[:])
	if subtle.ConstantTimeCompare(materialDigest[:], approvedDigest[:]) != 1 {
		return nil, ErrIssuerKeyIntegrity
	}
	result := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(result, material[:])
	return result, nil
}

func approvedIssuerKeyDigest() ([sha256.Size]byte, error) {
	var result [sha256.Size]byte
	if approvedIssuerPublicKeySHA256 == "" {
		return result, ErrIssuerKeyNotConfigured
	}
	if len(approvedIssuerPublicKeySHA256) != hex.EncodedLen(sha256.Size) ||
		approvedIssuerPublicKeySHA256 != strings.ToLower(approvedIssuerPublicKeySHA256) {
		return result, ErrIssuerKeyIntegrity
	}
	decoded, err := hex.DecodeString(approvedIssuerPublicKeySHA256)
	if err != nil || len(decoded) != len(result) {
		return result, ErrIssuerKeyIntegrity
	}
	copy(result[:], decoded)
	return result, nil
}

func cloneSignals(signals map[string]string) map[string]string {
	result := make(map[string]string, len(signals))
	for name, value := range signals {
		result[name] = value
	}
	return result
}

func validateSignals(signals map[string]string) error {
	if len(signals) < 2 || len(signals) > 3 {
		return errors.New("two or three stable machine signals are required")
	}
	if signals["machine_guid"] == "" {
		return errors.New("machine_guid is required for the stable machine quota scope")
	}
	allowed := map[string]struct{}{
		"machine_guid":         {},
		"smbios_uuid":          {},
		"system_volume_serial": {},
	}
	for name, value := range signals {
		if _, ok := allowed[name]; !ok {
			return fmt.Errorf("unsupported machine signal %q", name)
		}
		if value == "" {
			return fmt.Errorf("machine signal %q is empty", name)
		}
		if strings.TrimSpace(value) != value {
			return fmt.Errorf("machine signal %q contains surrounding whitespace", name)
		}
		if _, err := decodeBase64Field("machine signal "+name, value, sha256.Size); err != nil {
			return err
		}
	}
	return nil
}

func machineSignalsMatch(licensed, current map[string]string) bool {
	matches := 0
	for name, licensedValue := range licensed {
		currentValue, available := current[name]
		if !available {
			continue
		}
		// A temporarily unavailable signal is tolerated, but a contradictory
		// value is strong evidence that the license moved to another machine.
		if currentValue != licensedValue {
			return false
		}
		matches++
	}
	return matches >= 2
}

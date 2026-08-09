package licenseguard

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"sort"
	"strings"
)

const signalHashDomain = "kiemthe-license-signal-v1\x00"

const machineQuotaScopeDomain = "kiemthe-machine-quota-scope-v1\x00"

func hashMachineSignal(name, normalizedValue string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(signalHashDomain))
	_, _ = hash.Write([]byte(name))
	_, _ = hash.Write([]byte{0})
	_, _ = hash.Write([]byte(normalizedValue))
	return rawBase64.EncodeToString(hash.Sum(nil))
}

func machineCode(publicKey ed25519.PublicKey, signals map[string]string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("kiemthe-machine-code-v1\x00"))
	_, _ = hash.Write(publicKey)
	names := make([]string, 0, len(signals))
	for name := range signals {
		names = append(names, name)
	}
	sort.Strings(names)
	var length [4]byte
	for _, name := range names {
		binary.BigEndian.PutUint32(length[:], uint32(len(name)))
		_, _ = hash.Write(length[:])
		_, _ = hash.Write([]byte(name))
		value := signals[name]
		binary.BigEndian.PutUint32(length[:], uint32(len(value)))
		_, _ = hash.Write(length[:])
		_, _ = hash.Write([]byte(value))
	}
	digest := hash.Sum(nil)
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:10])
	groups := make([]string, 0, 4)
	for start := 0; start < len(encoded); start += 4 {
		groups = append(groups, encoded[start:start+4])
	}
	return "KT-" + strings.Join(groups, "-")
}

// machineQuotaScope uses the required MachineGuid anchor and excludes the
// installation key, so optional signals and license directories cannot split
// one machine into independent bot quotas.
func machineQuotaScope(signals map[string]string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte(machineQuotaScopeDomain))
	_, _ = hash.Write([]byte(signals["machine_guid"]))
	return "KTQ1-" + rawBase64.EncodeToString(hash.Sum(nil))
}

func validateQuotaScope(scope string) error {
	if !strings.HasPrefix(scope, "KTQ1-") {
		return errors.New("machine quota scope has an invalid prefix")
	}
	_, err := decodeBase64Field("machine quota scope", strings.TrimPrefix(scope, "KTQ1-"), sha256.Size)
	return err
}

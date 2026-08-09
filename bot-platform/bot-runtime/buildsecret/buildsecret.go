// Package buildsecret exposes the random per-build secret shared by release
// tooling and the resulting loginprobe executable. The generated source stays
// out of version control and must be created before any protected assets are
// packed or release binaries are compiled.
package buildsecret

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

const MarkerPrefix = "KTBUILDSECRET2:"

var (
	ErrNotGenerated = errors.New("per-build protection secret has not been generated")

	generatedLoader = func() [32]byte { return [32]byte{} }
	generatedMarker = MarkerPrefix + "UNGENERATED"
)

// Material is a short-lived copy of the generated root secret. Call Clear as
// soon as all derived keys have been created.
type Material struct {
	root   [32]byte
	id     [16]byte
	marker string
}

// Load verifies that secret_generated.go is present and internally
// consistent. It fails closed for source builds that skipped mapkeygen.
func Load() (Material, error) {
	root := generatedLoader()
	if root == ([32]byte{}) {
		return Material{}, ErrNotGenerated
	}
	digest := sha256.Sum256(root[:])
	marker := MarkerPrefix + hex.EncodeToString(digest[:])
	if generatedMarker != marker {
		clear(root[:])
		return Material{}, ErrNotGenerated
	}
	var id [16]byte
	copy(id[:], digest[:len(id)])
	return Material{root: root, id: id, marker: marker}, nil
}

// Marker is embedded in every consumer executable. Packers use it to reject
// a binary compiled with a different generated secret.
func (material Material) Marker() string { return material.marker }

// ID returns a non-secret identifier for the generated key.
func (material Material) ID() [16]byte { return material.id }

// Derive creates a domain-separated key bound to optional public context.
// Accountvault can reuse this API with its own domain without sharing keys
// with mapdata.
func (material Material) Derive(domain string, context ...[]byte) [32]byte {
	mac := hmac.New(sha256.New, material.root[:])
	_, _ = mac.Write([]byte(domain))
	for _, item := range context {
		var length [8]byte
		value := uint64(len(item))
		for index := len(length) - 1; index >= 0; index-- {
			length[index] = byte(value)
			value >>= 8
		}
		_, _ = mac.Write(length[:])
		_, _ = mac.Write(item)
	}
	var result [32]byte
	copy(result[:], mac.Sum(nil))
	return result
}

// Clear removes this in-memory copy of the root secret.
func (material *Material) Clear() {
	if material == nil {
		return
	}
	clear(material.root[:])
	*material = Material{}
}

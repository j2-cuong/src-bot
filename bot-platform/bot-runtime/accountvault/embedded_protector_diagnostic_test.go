//go:build !release

package accountvault

import (
	"bytes"
	"testing"
)

func TestDiagnosticEmbeddedProtectorDoesNotEncrypt(t *testing.T) {
	protector, err := newEmbeddedProtector()
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("local-development-catalog")
	protected, err := protector.Protect(plaintext, []byte("ignored-purpose"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(protected, plaintext) {
		t.Fatal("diagnostic account catalog must remain unencrypted")
	}
	protected[0] ^= 0xff
	if bytes.Equal(protected, plaintext) {
		t.Fatal("diagnostic protector must return an independent buffer")
	}
}

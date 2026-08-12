//go:build !release

package accountvault

import (
	"bytes"
	"path/filepath"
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

func TestOpenLocalUsesRawCatalogWithoutBuildSecret(t *testing.T) {
	vault, err := OpenLocal(
		filepath.FromSlash("../../data_account/data.txt"),
		filepath.Join(t.TempDir(), "credentials.bin"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(vault.List()); got != 960 {
		t.Fatalf("unexpected local account count: got %d, want 960", got)
	}
}

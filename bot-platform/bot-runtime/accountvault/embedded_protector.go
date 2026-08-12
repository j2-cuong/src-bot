//go:build release

package accountvault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"kiemthe/bot-platform/bot-runtime/buildsecret"
)

const (
	embeddedFrameMagic = "KTACCT3"
	embeddedKeyDomain  = "kiemthe-account-catalog-key-v3\x00"
)

type embeddedProtector struct {
	key [32]byte
}

func newEmbeddedProtector() (*embeddedProtector, error) {
	material, err := buildsecret.Load()
	if err != nil {
		return nil, err
	}
	defer material.Clear()
	return &embeddedProtector{key: material.Derive(embeddedKeyDomain)}, nil
}

func (protector *embeddedProtector) Protect(plaintext, purpose []byte) ([]byte, error) {
	aead, err := protector.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	aad := embeddedAAD(purpose)
	result := make([]byte, 0, len(embeddedFrameMagic)+len(nonce)+len(plaintext)+aead.Overhead())
	result = append(result, embeddedFrameMagic...)
	result = append(result, nonce...)
	result = aead.Seal(result, nonce, plaintext, aad)
	clear(aad)
	return result, nil
}

func (protector *embeddedProtector) Unprotect(ciphertext, purpose []byte) ([]byte, error) {
	aead, err := protector.aead()
	if err != nil {
		return nil, err
	}
	headerBytes := len(embeddedFrameMagic) + aead.NonceSize()
	if len(ciphertext) < headerBytes+aead.Overhead() || string(ciphertext[:len(embeddedFrameMagic)]) != embeddedFrameMagic {
		return nil, errors.New("embedded account catalog has an invalid protection frame")
	}
	nonce := ciphertext[len(embeddedFrameMagic):headerBytes]
	aad := embeddedAAD(purpose)
	plaintext, err := aead.Open(nil, nonce, ciphertext[headerBytes:], aad)
	clear(aad)
	if err != nil {
		return nil, errors.New("embedded account catalog authentication failed")
	}
	return plaintext, nil
}

func (protector *embeddedProtector) aead() (cipher.AEAD, error) {
	if protector == nil || protector.key == ([32]byte{}) {
		return nil, buildsecret.ErrNotGenerated
	}
	block, err := aes.NewCipher(protector.key[:])
	if err != nil {
		return nil, fmt.Errorf("initialize account catalog encryption: %w", err)
	}
	return cipher.NewGCM(block)
}

func (protector *embeddedProtector) Clear() {
	if protector == nil {
		return
	}
	clear(protector.key[:])
}

func embeddedAAD(purpose []byte) []byte {
	aad := make([]byte, 0, len(embeddedFrameMagic)+len(purpose))
	aad = append(aad, embeddedFrameMagic...)
	return append(aad, purpose...)
}

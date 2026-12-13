package plugin

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
)

var secretEnvelopeMagic = []byte("LUNR1")

func sealSecretGCM(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate secret nonce: %w", err)
	}
	sealed := gcm.Seal(nil, nonce, plain, secretEnvelopeMagic)
	out := make([]byte, 0, len(secretEnvelopeMagic)+len(nonce)+len(sealed))
	out = append(out, secretEnvelopeMagic...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func openSecretGCM(key, cipherBytes []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	minLen := len(secretEnvelopeMagic) + gcm.NonceSize() + gcm.Overhead()
	if len(cipherBytes) < minLen || !bytes.Equal(cipherBytes[:len(secretEnvelopeMagic)], secretEnvelopeMagic) {
		return nil, errors.New("invalid or corrupted encrypted secret envelope")
	}
	nonceStart := len(secretEnvelopeMagic)
	nonceEnd := nonceStart + gcm.NonceSize()
	nonce := cipherBytes[nonceStart:nonceEnd]
	payload := cipherBytes[nonceEnd:]
	plain, err := gcm.Open(nil, nonce, payload, secretEnvelopeMagic)
	if err != nil {
		return nil, fmt.Errorf("decrypt secret failed: %w", err)
	}
	return plain, nil
}

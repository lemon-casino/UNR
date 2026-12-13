//go:build linux

package plugin

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

func linuxSecretKeyFilePath() (string, error) {
	if custom := os.Getenv("LEMON_UNR_SECRET_KEY_FILE"); custom != "" {
		return custom, nil
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "lemon-unr", ".secret.key"), nil
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "lemon-unr", ".secret.key"), nil
	}
	return "", errors.New("cannot resolve user config directory for secret key")
}

func loadOrCreateLinuxSecretKey() ([]byte, error) {
	keyPath, err := linuxSecretKeyFilePath()
	if err != nil {
		return nil, err
	}
	if raw, rerr := os.ReadFile(keyPath); rerr == nil && len(raw) >= 32 {
		return deriveLinuxUserAESKey(raw[:32]), nil
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, fmt.Errorf("create secret key dir: %w", err)
	}
	seed := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, seed); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	tmp := keyPath + ".tmp"
	if err := os.WriteFile(tmp, seed, 0o600); err != nil {
		return nil, fmt.Errorf("write secret key: %w", err)
	}
	if err := os.Rename(tmp, keyPath); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("commit secret key: %w", err)
	}
	_ = os.Chmod(keyPath, 0o600)
	return deriveLinuxUserAESKey(seed), nil
}

func deriveLinuxUserAESKey(seed []byte) []byte {
	h := sha256.New()
	h.Write([]byte("lemon-unr-linux-secret-v1|uid="))
	h.Write([]byte(strconv.Itoa(os.Getuid())))
	h.Write([]byte{'|'})
	h.Write(seed)
	return h.Sum(nil)
}

func protectSecretBytes(plain []byte) ([]byte, error) {
	key, err := loadOrCreateLinuxSecretKey()
	if err != nil {
		return nil, err
	}
	return sealSecretGCM(key, plain)
}

func unprotectSecretBytes(cipherBytes []byte) ([]byte, error) {
	key, err := loadOrCreateLinuxSecretKey()
	if err != nil {
		return nil, err
	}
	return openSecretGCM(key, cipherBytes)
}

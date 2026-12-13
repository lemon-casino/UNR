package plugin

import (
	"bytes"
	"testing"
)

func TestSealAndOpenSecretGCM(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	plain := []byte("s3cr3t-ssh-p@ssw0rd!")
	enc, err := sealSecretGCM(key, plain)
	if err != nil {
		t.Fatalf("sealSecretGCM: %v", err)
	}
	if bytes.Contains(enc, plain) {
		t.Fatal("ciphertext must not contain plaintext")
	}
	got, err := openSecretGCM(key, enc)
	if err != nil {
		t.Fatalf("openSecretGCM: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted = %q, want %q", got, plain)
	}
	wrongKey := bytes.Repeat([]byte{0x99}, 32)
	if _, err := openSecretGCM(wrongKey, enc); err == nil {
		t.Fatal("expected authentication failure with wrong key")
	}
}

package crypto

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestEncryptDecryptBackupRoundTrip(t *testing.T) {
	plain := []byte(`{"format":"orbishub-backup","schema_version":9,"data":{"settings":{"sub_path":"sub"}}}`)
	enc, err := EncryptBackup(plain, "super-secret-passphrase")
	if err != nil {
		t.Fatalf("EncryptBackup failed: %v", err)
	}
	if !bytes.Contains(enc, []byte(EncryptedBackupFormat)) {
		t.Fatalf("expected encrypted envelope format %q, got: %s", EncryptedBackupFormat, enc)
	}
	if bytes.Contains(enc, []byte("sub_path")) {
		t.Fatal("encrypted payload leaked plaintext content")
	}

	got, wasEnc, err := DecryptBackup(enc, "super-secret-passphrase")
	if err != nil || !wasEnc {
		t.Fatalf("DecryptBackup failed: wasEnc=%v err=%v", wasEnc, err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted mismatch: got %s, want %s", got, plain)
	}

	if _, _, err := DecryptBackup(enc, ""); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("expected ErrPassphraseRequired, got %v", err)
	}
	if _, _, err := DecryptBackup(enc, "wrong-passphrase"); err == nil {
		t.Fatal("expected error for wrong passphrase")
	}

	// Tamper ciphertext and ensure GCM authentication rejects it.
	var env map[string]any
	if err := json.Unmarshal(enc, &env); err != nil {
		t.Fatal(err)
	}
	ct := env["ciphertext"].(string)
	if ct[0] == 'A' {
		env["ciphertext"] = "B" + ct[1:]
	} else {
		env["ciphertext"] = "A" + ct[1:]
	}
	tampered, _ := json.Marshal(env)
	if _, _, err := DecryptBackup(tampered, "super-secret-passphrase"); err == nil {
		t.Fatal("expected error for tampered ciphertext")
	}

	// Plaintext passthrough.
	out, wasEnc, err := DecryptBackup(plain, "")
	if err != nil || wasEnc || !bytes.Equal(out, plain) {
		t.Fatalf("plaintext passthrough failed: wasEnc=%v err=%v", wasEnc, err)
	}
}

func TestAdminSessionVersioning(t *testing.T) {
	s1 := AdminSession("jwt-secret", "pw-hash", 1)
	s2 := AdminSession("jwt-secret", "pw-hash", 2)
	s3 := AdminSession("jwt-secret", "pw-hash", 3)
	if s1 == "" || s1 == s2 || s2 == s3 || s1 == s3 {
		t.Fatalf("expected distinct session tokens per version: %q %q %q", s1, s2, s3)
	}
	// Version <= 1 stays compatible with PasswordSession for seamless upgrade.
	if s1 != PasswordSession("jwt-secret", "pw-hash") {
		t.Fatalf("version 1 mismatch: %q vs %q", s1, PasswordSession("jwt-secret", "pw-hash"))
	}
}

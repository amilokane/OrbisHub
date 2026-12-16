package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"

	"golang.org/x/crypto/argon2"
)

const (
	EncryptedBackupFormat = "orbishub-backup-encrypted"
	encryptedBackupAAD    = "orbishub-backup-encrypted:v1"
)

var (
	ErrPassphraseRequired = errors.New("backup is encrypted; passphrase required")
	ErrInvalidPassphrase  = errors.New("failed to decrypt backup: invalid passphrase or corrupted file")
)

type EncryptedBackupEnvelope struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

func deriveBackupKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, 2, 64*1024, 4, 32)
}

func EncryptBackup(plaintext []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, ErrPassphraseRequired
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key := deriveBackupKey(passphrase, salt)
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
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, []byte(encryptedBackupAAD))
	env := EncryptedBackupEnvelope{
		Format:     EncryptedBackupFormat,
		Version:    1,
		KDF:        "argon2id",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	return json.Marshal(env)
}

// DecryptBackup detects whether raw is an encrypted OrbisHub backup envelope.
// If not encrypted, it returns (raw, false, nil) untouched.
func DecryptBackup(raw []byte, passphrase string) ([]byte, bool, error) {
	var peek struct {
		Format string `json:"format"`
	}
	if err := json.Unmarshal(raw, &peek); err != nil || peek.Format != EncryptedBackupFormat {
		return raw, false, nil
	}
	if passphrase == "" {
		return nil, true, ErrPassphraseRequired
	}
	var env EncryptedBackupEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Version != 1 || env.KDF != "argon2id" {
		return nil, true, ErrInvalidPassphrase
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != 16 {
		return nil, true, ErrInvalidPassphrase
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, true, ErrInvalidPassphrase
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ciphertext) == 0 {
		return nil, true, ErrInvalidPassphrase
	}
	key := deriveBackupKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, true, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, true, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, true, ErrInvalidPassphrase
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, []byte(encryptedBackupAAD))
	if err != nil {
		return nil, true, ErrInvalidPassphrase
	}
	return plaintext, true, nil
}

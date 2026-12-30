// Package secure holds all cryptography: the master key, field encryption
// (AES-256-GCM), password hashing (Argon2id) and random tokens.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"
)

const keyFileName = "secret.key"

// LoadMasterKey returns the 32-byte master key. Priority: ENCRYPTION_KEY env,
// then <dataDir>/secret.key, otherwise a new key is generated and persisted (0600).
func LoadMasterKey(envKey, dataDir string) (key []byte, source string, err error) {
	if envKey != "" {
		k, err := decodeKey(envKey)
		if err != nil {
			return nil, "", fmt.Errorf("ENCRYPTION_KEY: %w", err)
		}
		return k, "env:ENCRYPTION_KEY", nil
	}
	path := filepath.Join(dataDir, keyFileName)
	if b, err := os.ReadFile(path); err == nil {
		k, err := decodeKey(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", path, err)
		}
		return k, "file:" + path, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}
	k := RandomBytes(32)
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
		return nil, "", fmt.Errorf("persist master key: %w", err)
	}
	return k, "generated:" + path, nil
}

func decodeKey(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, errors.New("must be 32 bytes encoded as base64 or hex (generate with: openssl rand -base64 32)")
}

// KeyFingerprint is a non-reversible identifier used to detect a changed master key.
func KeyFingerprint(key []byte) string {
	h := sha256.Sum256(append([]byte("backuppilot-key-fp:"), key...))
	return hex.EncodeToString(h[:8])
}

// Box encrypts small secrets (passwords, access keys) with AES-256-GCM.
type Box struct{ aead cipher.AEAD }

func NewBox(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

const boxVersion = 1

// Seal returns version||nonce||ciphertext. aad binds the ciphertext to its purpose.
func (b *Box) Seal(plaintext []byte, aad string) []byte {
	nonce := RandomBytes(b.aead.NonceSize())
	out := make([]byte, 0, 1+len(nonce)+len(plaintext)+b.aead.Overhead())
	out = append(out, boxVersion)
	out = append(out, nonce...)
	return b.aead.Seal(out, nonce, plaintext, []byte(aad))
}

func (b *Box) Open(data []byte, aad string) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(data) < 1+ns+b.aead.Overhead() || data[0] != boxVersion {
		return nil, errors.New("invalid ciphertext")
	}
	pt, err := b.aead.Open(nil, data[1:1+ns], data[1+ns:], []byte(aad))
	if err != nil {
		return nil, errors.New("decryption failed (wrong ENCRYPTION_KEY / secret.key?)")
	}
	return pt, nil
}

func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// RandomToken returns a URL-safe random string with n bytes of entropy.
func RandomToken(n int) string { return base64.RawURLEncoding.EncodeToString(RandomBytes(n)) }

// RandomPassword returns a human-friendly random password (no ambiguous chars).
func RandomPassword(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"
	b := RandomBytes(n)
	out := make([]byte, n)
	for i := range b {
		out[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(out)
}

func SHA256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ---- Argon2id password hashing (PHC string format) ----

const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 2
	argonKeyLen  = 32
)

func HashPassword(pw string) string {
	salt := RandomBytes(16)
	h := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(h))
}

func VerifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// DummyVerify burns the same CPU as a real verification (used for unknown users).
func DummyVerify(pw string) {
	argon2.IDKey([]byte(pw), []byte("0123456789abcdef"), argonTime, argonMemory, argonThreads, argonKeyLen)
}

// DeriveKey derives a 32-byte key from a passphrase (for export files & backup encryption).
func DeriveKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemory, argonThreads, 32)
}

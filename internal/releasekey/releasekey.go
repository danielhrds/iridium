// Package releasekey holds the Ed25519 key that signs each release's checksums, so the app
// installs an update only when the release comes from whoever holds the key. The public half is
// built into the app; the private half lives on the maintainer's PC in two forms, neither of them
// the raw key: a working copy protected by Windows (DPAPI, only that user on that PC can read it)
// that signs releases, and a backup sealed with a passphrase that works on any PC.
package releasekey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// signingContext starts every signed message, so a release signature can never be taken for
	// a signature of anything else.
	signingContext = "iridium release v1\x00"
	backupHeader   = "iridium release key backup v1"
	saltLength     = 16
	nonceLength    = 12
	// pbkdf2Rounds follows OWASP's advice for PBKDF2-HMAC-SHA256.
	pbkdf2Rounds = 600_000
	// MinPassphraseLength is the shortest passphrase accepted for a backup.
	MinPassphraseLength = 12
)

// Key is the release signing key.
type Key struct{ private ed25519.PrivateKey }

// Generate makes a new random key.
func Generate() (*Key, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Key{private}, nil
}

func fromSeed(seed []byte) (*Key, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("wrong release key length")
	}
	return &Key{ed25519.NewKeyFromSeed(seed)}, nil
}

// PublicKey returns the public half as lowercase hex, the form built into the app.
func (k *Key) PublicKey() string {
	return hex.EncodeToString(k.private.Public().(ed25519.PublicKey))
}

// Sign returns the signature of a release file (its SHA256SUMS.txt) as one hex line.
func (k *Key) Sign(file []byte) []byte {
	return []byte(hex.EncodeToString(ed25519.Sign(k.private, signedMessage(file))) + "\n")
}

// Verify reports whether signature, as Sign writes it, signs file with the key publicKey names.
func Verify(publicKey string, file, signature []byte) bool {
	public, err := hex.DecodeString(strings.TrimSpace(publicKey))
	if err != nil || len(public) != ed25519.PublicKeySize {
		return false
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(raw) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(public, signedMessage(file), raw)
}

func signedMessage(file []byte) []byte {
	message := make([]byte, 0, len(signingContext)+len(file))
	return append(append(message, signingContext...), file...)
}

// Backup seals the key with passphrase. The text names the public key so a restore can check it.
func (k *Key) Backup(passphrase string) (string, error) {
	if utf8.RuneCountInString(passphrase) < MinPassphraseLength {
		return "", fmt.Errorf("the passphrase needs at least %d characters", MinPassphraseLength)
	}
	var salt [saltLength]byte
	var nonce [nonceLength]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	aead, err := passphraseCipher(passphrase, salt[:])
	if err != nil {
		return "", err
	}
	sealed := aead.Seal(nil, nonce[:], k.private.Seed(), []byte(backupHeader))
	return fmt.Sprintf("%s\npublic key: %s\n%s%s%s\n", backupHeader, k.PublicKey(),
		hex.EncodeToString(salt[:]), hex.EncodeToString(nonce[:]), hex.EncodeToString(sealed)), nil
}

// FromBackup opens a backup written by Backup.
func FromBackup(text, passphrase string) (*Key, error) {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) < 3 || lines[0] != backupHeader {
		return nil, errors.New("not an iridium release key backup")
	}
	expected, ok := strings.CutPrefix(lines[1], "public key:")
	if !ok {
		return nil, errors.New("the backup has no public key line")
	}
	data, err := hex.DecodeString(lines[2])
	if err != nil || len(data) <= saltLength+nonceLength {
		return nil, errors.New("the backup's key line is damaged")
	}
	salt, nonce, sealed := data[:saltLength], data[saltLength:saltLength+nonceLength], data[saltLength+nonceLength:]
	aead, err := passphraseCipher(passphrase, salt)
	if err != nil {
		return nil, err
	}
	seed, err := aead.Open(nil, nonce, sealed, []byte(backupHeader))
	if err != nil {
		return nil, errors.New("wrong passphrase, or a damaged backup")
	}
	key, err := fromSeed(seed)
	clear(seed)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(key.PublicKey()), []byte(strings.TrimSpace(expected))) != 1 {
		return nil, errors.New("the backup's key does not match its public key line")
	}
	return key, nil
}

func passphraseCipher(passphrase string, salt []byte) (cipher.AEAD, error) {
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, pbkdf2Rounds, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

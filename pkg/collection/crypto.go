package collection

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/ccfos/nightingale/v6/models"
	"gorm.io/gorm"
)

// Keys are deployment-owned. Retain old entries when rotating the active key.
type Keyring struct {
	Active string            `json:"active"`
	Keys   map[string]string `json:"keys"`
}

// LoadOrCreateKeyring runs after the Center schema migration. A missing volume
// must not silently replace the keys needed to decrypt an existing database.
func LoadOrCreateKeyring(db *gorm.DB, path string) (*Keyring, error) {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return LoadKeyring(path)
	}
	for _, table := range []any{&models.MonitorCredential{}, &models.MonitorPublication{}, &models.MonitorProbe{}} {
		var count int64
		if err := db.Model(table).Where("ciphertext <> ''").Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, errors.New("encrypted collection data exists; restore the original key file")
		}
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, ".collection-keys-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	keyring := Keyring{Active: "key-v1", Keys: map[string]string{"key-v1": base64.StdEncoding.EncodeToString(key)}}
	if err = json.NewEncoder(file).Encode(keyring); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	// Publish the complete private file once. Concurrent starters use the winner.
	if err = os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return LoadKeyring(path)
}

func LoadKeyring(path string) (*Keyring, error) {
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 {
		return nil, errors.New("collection key file must be a private regular file")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("collection key file unavailable")
	}
	var k Keyring
	if json.Unmarshal(b, &k) != nil {
		return nil, errors.New("invalid collection key file")
	}
	if _, err = k.aead(k.Active); err != nil {
		return nil, err
	}
	return &k, nil
}
func (k *Keyring) aead(id string) (cipher.AEAD, error) {
	if k == nil || id == "" {
		return nil, errors.New("collection encryption key unavailable")
	}
	key, err := base64.StdEncoding.DecodeString(k.Keys[id])
	if err != nil || len(key) != 32 {
		return nil, errors.New("collection encryption key unavailable")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (k *Keyring) Seal(plaintext []byte, context string) (string, string, error) {
	if k == nil {
		return "", "", errors.New("collection encryption key unavailable")
	}
	a, err := k.aead(k.Active)
	if err != nil {
		return "", "", err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(a.Seal(nonce, nonce, plaintext, []byte(context))), k.Active, nil
}
func (k *Keyring) Open(encoded, id, context string) ([]byte, error) {
	a, err := k.aead(id)
	if err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(b) < a.NonceSize() {
		return nil, errors.New("collection decryption failed")
	}
	b, err = a.Open(nil, b[:a.NonceSize()], b[a.NonceSize():], []byte(context))
	if err != nil {
		return nil, errors.New("collection decryption failed")
	}
	return b, nil
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

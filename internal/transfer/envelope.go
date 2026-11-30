// Package transfer encodes encrypted, portable Router BOX backups.
package transfer

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"golang.org/x/crypto/pbkdf2"
)

const (
	MaxPayloadBytes = 8 << 20
	MaxFileBytes    = 12 << 20
	format          = "router-box-backup"
	version         = 1
	keyIterations   = 200000
)

var (
	ErrFormat     = errors.New("неподдерживаемый или повреждённый файл Router BOX")
	ErrPassword   = errors.New("неверный пароль или повреждённый файл")
	ErrPassphrase = errors.New("пароль экспорта должен содержать от 8 символов до 1024 байт")
	ErrSize       = errors.New("размер резервной копии превышает допустимый")
)

type envelope struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Salt    []byte `json:"salt"`
	Nonce   []byte `json:"nonce"`
	Data    []byte `json:"data"`
}

func newCipher(passphrase string, salt []byte) (cipher.AEAD, error) {
	key := pbkdf2.Key([]byte(passphrase), salt, keyIterations, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal uses a fresh salt and nonce for every export. Routing data, provider
// credentials and UI preferences all remain inside the authenticated ciphertext.
func ValidPassphrase(passphrase string) bool {
	return utf8.RuneCountInString(passphrase) >= 8 && len(passphrase) <= 1024
}

func Seal(payload []byte, passphrase string) ([]byte, error) {
	if len(payload) > MaxPayloadBytes {
		return nil, ErrSize
	}
	if !json.Valid(payload) {
		return nil, ErrFormat
	}
	if !ValidPassphrase(passphrase) {
		return nil, ErrPassphrase
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	aead, err := newCipher(passphrase, salt)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	blob := envelope{Format: format, Version: version, Salt: salt, Nonce: nonce, Data: aead.Seal(nil, nonce, payload, []byte("RouterBOX/backup/v1"))}
	return json.Marshal(blob)
}

// Open never reads paths or fetches subscriptions. Limits and envelope fields
// are checked before deriving a key; the file cannot choose KDF work factors.
func Open(file []byte, passphrase string) ([]byte, error) {
	if len(file) > MaxFileBytes {
		return nil, ErrSize
	}
	if len(passphrase) == 0 || len(passphrase) > 1024 {
		return nil, ErrPassword
	}
	decoder := json.NewDecoder(bytes.NewReader(file))
	decoder.DisallowUnknownFields()
	var blob envelope
	if err := decoder.Decode(&blob); err != nil {
		return nil, ErrFormat
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, ErrFormat
	}
	if blob.Format != format || blob.Version != version || len(blob.Salt) != 16 || len(blob.Nonce) != 12 || len(blob.Data) < 16 {
		return nil, ErrFormat
	}
	if len(blob.Data) > MaxPayloadBytes+16 {
		return nil, ErrSize
	}
	aead, err := newCipher(passphrase, blob.Salt)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, blob.Nonce, blob.Data, []byte("RouterBOX/backup/v1"))
	if err != nil {
		return nil, ErrPassword
	}
	if !json.Valid(plain) {
		return nil, ErrFormat
	}
	return plain, nil
}

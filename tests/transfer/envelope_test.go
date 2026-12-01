package transfer_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Valden92/routebox/internal/transfer"
)

func TestEncryptedTransferRoundTripAndIndependentExports(t *testing.T) {
	payload := []byte(`{"version":1,"subscriptions":[{"url":"https://private.invalid/?token=secret"}],"rules":["example.invalid"]}`)
	first, err := transfer.Seal(payload, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	second, err := transfer.Seal(payload, "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("salt/nonce reused")
	}
	for _, secret := range [][]byte{[]byte("private.invalid"), []byte("token=secret"), []byte("example.invalid"), []byte("test-passphrase")} {
		if bytes.Contains(first, secret) {
			t.Fatal("plaintext leaked into backup")
		}
	}
	plain, err := transfer.Open(first, "test-passphrase")
	if err != nil || !bytes.Equal(plain, payload) {
		t.Fatal("round trip failed", err)
	}
	if _, err = transfer.Open(first, "wrong-password"); !errors.Is(err, transfer.ErrPassword) {
		t.Fatal("wrong password accepted", err)
	}
}

func TestTransferRejectsTamperingAndUnsupportedEnvelope(t *testing.T) {
	file, err := transfer.Seal([]byte(`{"version":1}`), "test-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	var source map[string]any
	if err = json.Unmarshal(file, &source); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		modify func(map[string]any)
	}{
		{"version", func(m map[string]any) { m["version"] = 2 }},
		{"format", func(m map[string]any) { m["format"] = "different-product" }},
		{"short salt", func(m map[string]any) { m["salt"] = "AA==" }},
		{"short nonce", func(m map[string]any) { m["nonce"] = "AA==" }},
		{"truncated ciphertext", func(m map[string]any) { m["data"] = "AA==" }},
		{"ciphertext", func(m map[string]any) { m["data"] = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" }},
		{"unexpected field", func(m map[string]any) { m["iterations"] = 999999999 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var copy map[string]any
			if decodeErr := json.Unmarshal(file, &copy); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			tc.modify(copy)
			changed, marshalErr := json.Marshal(copy)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if _, openErr := transfer.Open(changed, "test-passphrase"); openErr == nil {
				t.Fatal("invalid envelope accepted")
			}
		})
	}
	if _, err = transfer.Open(append(file, []byte(` {}`)...), "test-passphrase"); !errors.Is(err, transfer.ErrFormat) {
		t.Fatal("trailing input accepted")
	}
}

func TestTransferBoundsAndPasswordValidation(t *testing.T) {
	for _, pass := range []string{"", "short", string(bytes.Repeat([]byte("x"), 1025))} {
		if _, err := transfer.Seal([]byte(`{}`), pass); !errors.Is(err, transfer.ErrPassphrase) {
			t.Fatal("invalid passphrase accepted", err)
		}
	}
	if _, err := transfer.Seal([]byte("not-json"), "test-passphrase"); !errors.Is(err, transfer.ErrFormat) {
		t.Fatal("non-json payload accepted", err)
	}
	if _, err := transfer.Seal(make([]byte, transfer.MaxPayloadBytes+1), "test-passphrase"); !errors.Is(err, transfer.ErrSize) {
		t.Fatal("oversized payload accepted", err)
	}
	if _, err := transfer.Open(make([]byte, transfer.MaxFileBytes+1), "test-passphrase"); !errors.Is(err, transfer.ErrSize) {
		t.Fatal("oversized file accepted", err)
	}
	if _, err := transfer.Open([]byte(`{}`), ""); !errors.Is(err, transfer.ErrPassword) {
		t.Fatal("empty password accepted")
	}
}

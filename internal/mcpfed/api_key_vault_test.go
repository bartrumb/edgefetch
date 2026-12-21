//go:build !wasip1

package mcpfed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
)

// A key that a hub stored. Keys in use look like this, so it has to open for good.
const (
	storedAPIKeyEnvelope = `{"v":1,"alg":"HKDF-SHA256-AES-256-GCM","salt":"MDEyMzQ1Njc4OWFiY2RlZg","iv":"ZmVkY2JhOTg3NjU0","ct":"NVvsk6oKM9zAgy2nM6KzVgetZSGUcqQb1skH4yRD95M6gn5WNK1XFai1ucH7dlwlAgoP_Q3ucDBH-LBAUKY5BIsnXgszo_0JrK261ggNlC_wh2KI7nDj13MCU2vmn5DLqzfDa85_pkIw"}`
	storedAPIKeyBinding  = `{"v":1,"purpose":"user_api_keys","userId":"gh_1001","provider":"api-data-gov","secretVersion":1}`
	storedAPIKey         = "made-up <key> & more 1234"
)

func apiKeyAEAD(t *testing.T, binding APIKeyBinding, salt []byte) cipher.AEAD {
	t.Helper()
	key, err := hkdf.Key(sha256.New, []byte(binding.CleanKey), salt, binding.HKDFInfo, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	return aead
}

func TestAPIKeyEnvelopeStaysTheSame(t *testing.T) {
	seal, refusal := SealAPIKey(testMasterKey, "gh_1001", " API-Data-Gov ", " "+storedAPIKey+" ")
	if refusal != nil {
		t.Fatalf("seal: %+v", refusal)
	}
	if seal.AAD != storedAPIKeyBinding || seal.HKDFInfo != "edgefetch-user-api-keys-v1" || seal.SecretVersion != 1 || seal.KeyHint != "...1234" {
		t.Errorf("seal: %+v", seal)
	}
	salt, iv := []byte("0123456789abcdef"), []byte("fedcba987654")
	b64 := base64.RawURLEncoding.EncodeToString
	envelope := seal.Envelope
	envelope.Set("salt", b64(salt))
	envelope.Set("iv", b64(iv))
	envelope.Set("ct", b64(apiKeyAEAD(t, seal.APIKeyBinding, salt).Seal(nil, iv, []byte(seal.Plaintext), []byte(seal.AAD))))
	if got, _ := json.Marshal(envelope); string(got) != storedAPIKeyEnvelope {
		t.Errorf("envelope:\n%s\nwant\n%s", got, storedAPIKeyEnvelope)
	}

	row := SealedAPIKeyRow{UserID: "gh_1001", Provider: "api-data-gov", EncryptedKey: storedAPIKeyEnvelope, SecretVersion: 0}
	opening, refusal := OpenAPIKey(testMasterKey, "gh_1001", "api-data-gov", &row)
	if refusal != nil {
		t.Fatalf("open: %+v", refusal)
	}
	if opening.AAD != storedAPIKeyBinding {
		t.Fatalf("SecretVersion 0 AAD = %q, want %q", opening.AAD, storedAPIKeyBinding)
	}
	ct, _ := base64.RawURLEncoding.DecodeString(opening.CTB64)
	plain, err := apiKeyAEAD(t, opening.APIKeyBinding, salt).Open(nil, iv, ct, []byte(opening.AAD))
	if err != nil {
		t.Fatal(err)
	}
	text := string(plain)
	if key, refusal := ReadOpenedAPIKey("gh_1001", "api-data-gov", &text); key != storedAPIKey {
		t.Errorf("key %q, %+v", key, refusal)
	}
	if key, refusal := ReadOpenedAPIKey("gh_2002", "api-data-gov", &text); key != "" || refusal.Error != "vault_user_mismatch" {
		t.Errorf("another user: %q, %+v", key, refusal)
	}
}

func TestAPIKeyVaultRefuses(t *testing.T) {
	row := func(change func(*SealedAPIKeyRow)) *SealedAPIKeyRow {
		r := SealedAPIKeyRow{UserID: "gh_1001", Provider: "api-data-gov", EncryptedKey: storedAPIKeyEnvelope, SecretVersion: 1}
		change(&r)
		return &r
	}
	for _, tc := range []struct {
		name, masterKey string
		row             *SealedAPIKeyRow
		status          int
		code            string
	}{
		{"no row", testMasterKey, nil, 404, "not_found"},
		{"row of another user", testMasterKey, row(func(r *SealedAPIKeyRow) { r.UserID = "gh_2002" }), 403, "vault_user_mismatch"},
		{"row of another provider", testMasterKey, row(func(r *SealedAPIKeyRow) { r.Provider = "fred" }), 403, "vault_user_mismatch"},
		{"no master key", "", row(func(*SealedAPIKeyRow) {}), 503, "vault_master_key_unconfigured"},
		{"not an envelope", testMasterKey, row(func(r *SealedAPIKeyRow) { r.EncryptedKey = "x" }), 500, "vault_corrupt_ciphertext"},
		{"newer envelope", testMasterKey, row(func(r *SealedAPIKeyRow) { r.EncryptedKey = `{"v":2}` }), 500, "vault_corrupt_ciphertext"},
		{"incomplete envelope", testMasterKey, row(func(r *SealedAPIKeyRow) { r.EncryptedKey = `{"v":1}` }), 500, "vault_corrupt_ciphertext"},
	} {
		if _, refusal := OpenAPIKey(tc.masterKey, "gh_1001", "api-data-gov", tc.row); refusal == nil || refusal.Status != tc.status || refusal.Error != tc.code {
			t.Errorf("%s: %+v", tc.name, refusal)
		}
	}
	if _, refusal := ReadOpenedAPIKey("gh_1001", "api-data-gov", nil); refusal == nil || refusal.Error != "vault_unseal_failed" || refusal.Status != 403 {
		t.Errorf("not opened: %+v", refusal)
	}
	if _, refusal := SealAPIKey(testMasterKey, "gh_1001", "fred", "two\nlines"); refusal == nil || refusal.Error != "invalid_api_key" {
		t.Errorf("two lines: %+v", refusal)
	}
}

func TestSealAPIKeyHidesShortKeyHints(t *testing.T) {
	for key, wantHint := range map[string]string{
		"abcd1234":         "****",
		"123456789012345":  "****",
		"1234567890123456": "...3456",
	} {
		seal, refusal := SealAPIKey(testMasterKey, "gh_1001", "fred", key)
		if refusal != nil {
			t.Fatalf("SealAPIKey(%q) refused: %+v", key, refusal)
		}
		if seal.KeyHint != wantHint {
			t.Errorf("SealAPIKey(%q).KeyHint = %q, want %q", key, seal.KeyHint, wantHint)
		}
	}
}

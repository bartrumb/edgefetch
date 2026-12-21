package mcpfed

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// The keys for official APIs that users store in a hub. Each is sealed for one user and one provider. The hub does the
// cryptography and keeps the rows; everything the sealing depends on is here.

const apiKeyVaultPurpose = "edgefetch-user-api-keys-v1"

// VaultRefusal is why the vault cannot seal or open something.
type VaultRefusal struct {
	OK      bool   `json:"ok"` // always false
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// SealedAPIKeyRow is a stored key.
type SealedAPIKeyRow struct {
	UserID        string `json:"userId"`
	Provider      string `json:"provider"`
	EncryptedKey  string `json:"encryptedKey"`
	SecretVersion int    `json:"secretVersion"`
}

// APIKeyBinding is what a sealed key is bound to: it opens for this user and provider only.
type APIKeyBinding struct {
	UserID   string `json:"userId"`
	Provider string `json:"provider"`
	CleanKey string `json:"cleanKey"`
	HKDFInfo string `json:"hkdfInfo"`
	AAD      string `json:"aad"`
}

// APIKeySeal is what to seal.
type APIKeySeal struct {
	OK bool `json:"ok"`
	APIKeyBinding
	Plaintext string `json:"plaintext"`
	// Envelope is the stored text. The hub adds "salt", "iv" and "ct" to it, in base64url.
	Envelope      OrderedObject `json:"envelope"`
	SecretVersion int           `json:"secretVersion"`
	// KeyHint stands for the key on screen.
	KeyHint string `json:"keyHint"`
}

// APIKeyOpening is what to open.
type APIKeyOpening struct {
	OK bool `json:"ok"`
	APIKeyBinding
	SaltB64 string `json:"saltB64"`
	IVB64   string `json:"ivB64"`
	CTB64   string `json:"ctB64"`
}

func bindAPIKey(masterKey, userID, provider string, secretVersion int) (APIKeyBinding, *VaultRefusal) {
	cleanKey, ok, problem := ValidateVaultMasterKey(masterKey)
	if !ok {
		return APIKeyBinding{}, &VaultRefusal{Status: 503, Error: "vault_master_key_unconfigured", Message: problem}
	}
	aad, _ := MarshalUnescapedJSON(OrderedObject{
		{Key: "v", Value: 1}, {Key: "purpose", Value: "user_api_keys"}, {Key: "userId", Value: userID},
		{Key: "provider", Value: provider}, {Key: "secretVersion", Value: secretVersion},
	})
	return APIKeyBinding{UserID: userID, Provider: provider, CleanKey: cleanKey, HKDFInfo: apiKeyVaultPurpose, AAD: string(aad)}, nil
}

// SealAPIKey prepares a key for storage.
func SealAPIKey(masterKey, userID, provider, apiKey string) (APIKeySeal, *VaultRefusal) {
	binding, refusal := bindAPIKey(masterKey, extract.NormalizeAPIKeyUserID(userID), extract.NormalizeProviderID(provider), 1)
	if refusal != nil {
		return APIKeySeal{}, refusal
	}
	key := extract.CleanAPIKey(apiKey)
	if key == "" {
		return APIKeySeal{}, &VaultRefusal{Status: 400, Error: "invalid_api_key", Message: "API key must be a non-empty single-line string."}
	}
	plaintext, err := MarshalUnescapedJSON(OrderedObject{
		{Key: "v", Value: 1}, {Key: "userId", Value: binding.UserID}, {Key: "provider", Value: binding.Provider}, {Key: "apiKey", Value: key},
	})
	if err != nil {
		return APIKeySeal{}, &VaultRefusal{Status: 400, Error: "invalid_api_key", Message: err.Error()}
	}
	return APIKeySeal{
		OK: true, APIKeyBinding: binding, Plaintext: string(plaintext), SecretVersion: 1, KeyHint: extract.MakeAPIKeyHint(key),
		Envelope: OrderedObject{{Key: "v", Value: 1}, {Key: "alg", Value: "HKDF-SHA256-AES-256-GCM"}},
	}, nil
}

// OpenAPIKey prepares a stored key for opening. row is nil when the user has none for the provider.
func OpenAPIKey(masterKey, userID, provider string, row *SealedAPIKeyRow) (APIKeyOpening, *VaultRefusal) {
	userID, provider = extract.NormalizeAPIKeyUserID(userID), extract.NormalizeProviderID(provider)
	if row == nil {
		return APIKeyOpening{}, &VaultRefusal{Status: 404, Error: "not_found", Message: "No stored API key for this user and provider."}
	}
	if row.UserID != userID || row.Provider != provider {
		return APIKeyOpening{}, &VaultRefusal{Status: 403, Error: "vault_user_mismatch", Message: "API key vault row identity mismatch."}
	}
	secretVersion := row.SecretVersion
	if secretVersion <= 0 {
		secretVersion = 1
	}
	binding, refusal := bindAPIKey(masterKey, userID, provider, secretVersion)
	if refusal != nil {
		return APIKeyOpening{}, refusal
	}
	var envelope struct {
		V    int    `json:"v"`
		Salt string `json:"salt"`
		IV   string `json:"iv"`
		CT   string `json:"ct"`
	}
	if json.Unmarshal([]byte(row.EncryptedKey), &envelope) != nil || envelope.V != 1 || envelope.Salt == "" || envelope.IV == "" || envelope.CT == "" {
		return APIKeyOpening{}, &VaultRefusal{Status: 500, Error: "vault_corrupt_ciphertext", Message: "Encrypted API key envelope is invalid."}
	}
	return APIKeyOpening{OK: true, APIKeyBinding: binding, SaltB64: envelope.Salt, IVB64: envelope.IV, CTB64: envelope.CT}, nil
}

// ReadOpenedAPIKey checks that an opened key is the user's own for the provider. plaintext is nil when it did not open.
func ReadOpenedAPIKey(userID, provider string, plaintext *string) (apiKey string, refusal *VaultRefusal) {
	if plaintext == nil {
		return "", &VaultRefusal{Status: 403, Error: "vault_unseal_failed", Message: "Unable to unseal API key for this user and provider."}
	}
	var opened struct{ UserID, Provider, APIKey string }
	if json.Unmarshal([]byte(*plaintext), &opened) != nil || opened.APIKey == "" ||
		opened.UserID != extract.NormalizeAPIKeyUserID(userID) || opened.Provider != extract.NormalizeProviderID(provider) {
		return "", &VaultRefusal{Status: 403, Error: "vault_user_mismatch", Message: "API key vault identity mismatch."}
	}
	return opened.APIKey, nil
}

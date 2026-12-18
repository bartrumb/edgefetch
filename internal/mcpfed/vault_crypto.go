//go:build !wasip1

package mcpfed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"strings"
)

func aes256GCMSeal(key, iv, plaintext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, iv, plaintext, aad), nil
}

func aes256GCMOpen(key, iv, ct, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, iv, ct, aad)
}

// SealVaultCredentials encrypts a VaultSecretPayload with HKDF-SHA256 + AES-256-GCM (v2 envelope).
func SealVaultCredentials(params SealVaultParams) SealVaultResult {
	prep := PrepareSealVaultEnvelope(params)
	if !prep.OK {
		return SealVaultResult{
			OK:      false,
			Status:  prep.Status,
			Error:   prep.Error,
			Message: prep.Message,
		}
	}
	salt := make([]byte, 16)
	iv := make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return SealVaultResult{OK: false, Status: 503, Error: "vault_master_key_unconfigured", Message: err.Error()}
	}
	if _, err := rand.Read(iv); err != nil {
		return SealVaultResult{OK: false, Status: 503, Error: "vault_master_key_unconfigured", Message: err.Error()}
	}
	aesKey, err := hkdf.Key(sha256.New, []byte(prep.CleanKey), salt, prep.HKDFInfo, 32)
	if err != nil {
		return SealVaultResult{OK: false, Status: 503, Error: "vault_master_key_unconfigured", Message: err.Error()}
	}
	encryptedBuf, err := aes256GCMSeal(aesKey, iv, []byte(prep.Plaintext), []byte(prep.AAD))
	if err != nil {
		return SealVaultResult{OK: false, Status: 503, Error: "vault_master_key_unconfigured", Message: err.Error()}
	}
	return SealVaultResult{
		OK:            true,
		Ciphertext:    fmt.Sprintf("%s.%s.%s.%s", prep.EnvelopeVersion, encodeBase64URL(salt), encodeBase64URL(iv), encodeBase64URL(encryptedBuf)),
		SecretVersion: prep.SecretVersion,
	}
}

// UnsealVaultCredentials authenticates and decrypts an AES-256-GCM vault envelope with P6/M8 downgrade prevention
// and automatic reseal-on-read for legacy v1 / 2-field v2 rows.
func UnsealVaultCredentials(params UnsealVaultParams) UnsealVaultResult {
	prep := PrepareUnsealVaultEnvelope(params)
	if !prep.OK {
		return UnsealVaultResult{
			OK:      false,
			Error:   prep.Error,
			Message: prep.Message,
		}
	}

	var plainBuf []byte
	var matchedAttempt VaultUnsealAttempt
	decrypted := false
	lastFailMsg := "AES-256-GCM authentication failed"

	for _, att := range prep.Attempts {
		lastFailMsg = att.FailMessage
		aesKey, err := hkdf.Key(sha256.New, []byte(prep.CleanKey), prep.SaltBytes, att.HKDFInfo, 32)
		if err != nil {
			continue
		}
		pt, err := aes256GCMOpen(aesKey, prep.IVBytes, prep.CTBytes, []byte(att.AAD))
		if err == nil {
			plainBuf = pt
			matchedAttempt = att
			decrypted = true
			break
		}
	}
	if !decrypted {
		return vaultDecryptFail(lastFailMsg)
	}

	verified := VerifyUnsealedVaultPlaintext(params, plainBuf, matchedAttempt.ShouldReseal)
	if !verified.OK {
		return verified
	}
	if verified.NeedsReseal {
		canonicalOrigin := strings.ToLower(strings.TrimSpace(params.RemoteOrigin))
		rowID := resolveRowIDOption(params.ID, params.ServerID)
		rowSlug := ""
		if params.Slug != nil {
			rowSlug = strings.ToLower(strings.TrimSpace(*params.Slug))
		}
		rowAuthType := ""
		if params.AuthType != nil {
			rowAuthType = strings.ToLower(strings.TrimSpace(*params.AuthType))
		}
		sealArgs := SealVaultParams{
			VaultMasterKey: prep.CleanKey,
			UserID:         params.UserID,
			RemoteOrigin:   canonicalOrigin,
			Payload:        verified.Payload,
		}
		if rowID != "" && rowSlug != "" && rowAuthType != "" {
			sealArgs.ID = &rowID
			sealArgs.Slug = &rowSlug
			sealArgs.AuthType = &rowAuthType
		}
		resealed := SealVaultCredentials(sealArgs)
		if resealed.OK {
			verCopy := resealed.SecretVersion
			return UnsealVaultResult{
				OK:                    true,
				Payload:               verified.Payload,
				ResealedCiphertext:    resealed.Ciphertext,
				ResealedSecretVersion: &verCopy,
			}
		}
	}
	return UnsealVaultResult{
		OK:      true,
		Payload: verified.Payload,
	}
}

// ComputeMCPOAuthBindHMAC computes the HMAC-SHA256 bind cookie signature over userId|state|sessionCsrf.
func ComputeMCPOAuthBindHMAC(vaultMasterKey, userID, state, sessionCSRF string) string {
	macKey, macMsg := BuildOAuthBindMACInputs(vaultMasterKey, userID, state, sessionCSRF)
	mac := hmac.New(sha256.New, []byte(macKey))
	mac.Write([]byte(macMsg))
	return encodeBase64URL(mac.Sum(nil))
}

// VerifyMCPOAuthBindHMAC compares presented cookie HMAC in constant time.
func VerifyMCPOAuthBindHMAC(presented, vaultMasterKey, userID, state, sessionCSRF string) bool {
	if presented == "" {
		return false
	}
	expected := ComputeMCPOAuthBindHMAC(vaultMasterKey, userID, state, sessionCSRF)
	return subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) == 1
}

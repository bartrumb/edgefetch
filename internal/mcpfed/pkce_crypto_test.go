//go:build !wasip1

package mcpfed

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
)

// SealPKCEStateBlob encrypts a downstream OAuth 2.1 PKCE verifier blob using the pkce2 envelope.
func SealPKCEStateBlob(vaultMasterKey, userID, remoteOrigin string, blob OrderedObject) (string, error) {
	hkdfInfo, aad, plain, err := PreparePKCEStateSeal(userID, remoteOrigin, blob)
	if err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	iv := make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	key, err := hkdf.Key(sha256.New, []byte(vaultMasterKey), salt, hkdfInfo, 32)
	if err != nil {
		return "", err
	}
	ct, err := aes256GCMSeal(key, iv, []byte(plain), []byte(aad))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pkce2.%s.%s.%s", encodeBase64URL(salt), encodeBase64URL(iv), encodeBase64URL(ct)), nil
}

// UnsealPKCEStateBlob authenticates and decrypts a pkce2 OAuth state blob.
func UnsealPKCEStateBlob(vaultMasterKey, userID, remoteOrigin, ciphertext string) (OrderedObject, bool) {
	hkdfInfo, aad, _, _, _, salt, iv, ct, ok := PreparePKCEStateUnseal(userID, remoteOrigin, ciphertext)
	if !ok {
		return nil, false
	}
	key, err := hkdf.Key(sha256.New, []byte(vaultMasterKey), salt, hkdfInfo, 32)
	if err != nil {
		return nil, false
	}
	plain, err := aes256GCMOpen(key, iv, ct, []byte(aad))
	if err != nil {
		return nil, false
	}
	return VerifyPKCEStatePlaintext(plain)
}

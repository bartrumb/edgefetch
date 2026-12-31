//go:build !wasip1

package fallbackroots

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRegisterIdempotent(t *testing.T) {
	Register()
	Register()
}

func TestEmbeddedBundleMatchesPinnedSHA256(t *testing.T) {
	raw, err := os.ReadFile("roots.sha256")
	if err != nil {
		t.Fatalf("read roots.sha256: %v", err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		t.Fatal("roots.sha256 is empty")
	}
	sum := sha256.Sum256(embeddedRootsPEM)
	got := hex.EncodeToString(sum[:])
	want := strings.ToLower(fields[0])
	if got != want {
		t.Fatalf("roots.pem SHA-256 = %s, want pinned %s", got, want)
	}
}

func TestEmbeddedBundleHasTrustedRoots(t *testing.T) {
	pool, count, err := loadPool(embeddedRootsPEM)
	if err != nil {
		t.Fatalf("loadPool(embeddedRootsPEM) failed: %v", err)
	}
	if pool == nil {
		t.Fatal("expected non-nil CertPool")
	}
	if count < 100 {
		t.Fatalf("expected at least 100 embedded Mozilla roots, got %d", count)
	}
}

func TestLoadPoolRejectsUnknownCA(t *testing.T) {
	pool, _, err := loadPool(embeddedRootsPEM)
	if err != nil {
		t.Fatalf("loadPool failed: %v", err)
	}
	_, leafCert := mustMakeRootAndLeaf(t, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	_, verifyErr := leafCert.Verify(x509.VerifyOptions{
		DNSName:     "untrusted.example.test",
		Roots:       pool,
		CurrentTime: time.Now(),
	})
	if verifyErr == nil {
		t.Fatal("expected self-signed unknown CA leaf certificate to be rejected by fallback roots")
	}
	if !strings.Contains(verifyErr.Error(), "unknown authority") {
		t.Fatalf("expected unknown authority error, got: %v", verifyErr)
	}
}

func TestLoadPoolDistrustAfterConstraint(t *testing.T) {
	cutoff := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rootKey, rootCert, rootPEM := mustMakeTestRoot(t, cutoff.AddDate(-2, 0, 0), cutoff.AddDate(5, 0, 0))

	bundle := fmt.Sprintf("# Label: Test Constrained Root\n# Distrust-After: %s\n%s", cutoff.Format(time.RFC3339), rootPEM)
	pool, count, err := loadPool([]byte(bundle))
	if err != nil {
		t.Fatalf("loadPool failed: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 cert, got %d", count)
	}

	// Leaf issued BEFORE Distrust-After must verify.
	beforeLeaf := mustSignLeaf(t, rootCert, rootKey, cutoff.Add(-24*time.Hour), cutoff.Add(30*24*time.Hour))
	if _, err := beforeLeaf.Verify(x509.VerifyOptions{
		DNSName:     "constrained.example.test",
		Roots:       pool,
		CurrentTime: cutoff.Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("expected leaf issued before Distrust-After to verify, got: %v", err)
	}

	// Leaf issued AFTER Distrust-After must be rejected.
	afterLeaf := mustSignLeaf(t, rootCert, rootKey, cutoff.Add(time.Second), cutoff.Add(30*24*time.Hour))
	if _, err := afterLeaf.Verify(x509.VerifyOptions{
		DNSName:     "constrained.example.test",
		Roots:       pool,
		CurrentTime: cutoff.Add(24 * time.Hour),
	}); err == nil {
		t.Fatal("expected leaf issued after Distrust-After to be rejected")
	}
}

func TestLoadPoolRejectsMalformedDistrustAfter(t *testing.T) {
	_, _, rootPEM := mustMakeTestRoot(t, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	bad := "# Distrust-After: not-a-timestamp\n" + rootPEM
	if _, _, err := loadPool([]byte(bad)); err == nil {
		t.Fatal("expected malformed Distrust-After comment to return an error")
	}
}

func mustMakeTestRoot(t *testing.T, notBefore, notAfter time.Time) (*ecdsa.PrivateKey, *x509.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate root key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "EdgeFetch Test Root CA"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create root cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse root cert: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return key, cert, string(pemBytes)
}

func mustSignLeaf(t *testing.T, rootCert *x509.Certificate, rootKey *ecdsa.PrivateKey, notBefore, notAfter time.Time) *x509.Certificate {
	t.Helper()
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "constrained.example.test"},
		DNSNames:     []string{"constrained.example.test", "untrusted.example.test"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	return cert
}

func mustMakeRootAndLeaf(t *testing.T, notBefore, notAfter time.Time) (*x509.Certificate, *x509.Certificate) {
	t.Helper()
	rootKey, rootCert, _ := mustMakeTestRoot(t, notBefore, notAfter)
	leafCert := mustSignLeaf(t, rootCert, rootKey, notBefore, notAfter)
	return rootCert, leafCert
}

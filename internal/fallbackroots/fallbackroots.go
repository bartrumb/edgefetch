//go:build !wasip1

// Package fallbackroots embeds Mozilla's NSS TLS server-auth root certificates
// and registers them via crypto/x509.SetFallbackRoots so static Linux binaries
// work out of the box on minimal containers that lack /etc/ssl/certs (such as
// bare debian:stable-slim or ubuntu:latest).
//
// Go uses fallback roots only when no system certificate pool is available, so
// host-installed enterprise/corporate roots always take precedence.
//
// This package must never be imported by cmd/edgefetch-wasm so the Cloudflare
// Worker WASM build does not pull in crypto/x509.
package fallbackroots

import (
	"bytes"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"fmt"
	"strings"
	"sync"
	"time"
)

//go:embed roots.pem
var embeddedRootsPEM []byte

var registerOnce sync.Once

// Register installs the embedded Mozilla root certificates as Go's fallback
// root pool. Safe to call more than once; only the first call invokes
// x509.SetFallbackRoots (which panics if called twice).
func Register() {
	registerOnce.Do(func() {
		pool, count, err := loadPool(embeddedRootsPEM)
		if err != nil {
			panic(fmt.Sprintf("fallbackroots: invalid embedded roots bundle: %v", err))
		}
		if count == 0 {
			panic("fallbackroots: embedded roots bundle is empty")
		}
		x509.SetFallbackRoots(pool)
	})
}

const (
	pemBeginCert   = "-----BEGIN CERTIFICATE-----"
	distrustPrefix = "# Distrust-After:"
)

func loadPool(pemData []byte) (*x509.CertPool, int, error) {
	pool := x509.NewCertPool()
	rest := pemData
	count := 0

	for len(rest) > 0 {
		idx := bytes.Index(rest, []byte(pemBeginCert))
		if idx < 0 {
			break
		}
		headerChunk := rest[:idx]
		distrustAfter, hasDistrust, err := parseDistrustAfterComment(headerChunk)
		if err != nil {
			return nil, 0, err
		}

		block, after := pem.Decode(rest[idx:])
		if block == nil {
			return nil, 0, fmt.Errorf("failed to decode PEM block at certificate #%d", count+1)
		}
		rest = after
		if block.Type != "CERTIFICATE" {
			continue
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to parse certificate #%d: %w", count+1, err)
		}

		if hasDistrust {
			cutoff := distrustAfter
			pool.AddCertWithConstraint(cert, func(chain []*x509.Certificate) error {
				if len(chain) > 0 && chain[0].NotBefore.After(cutoff) {
					return fmt.Errorf("fallbackroots: leaf certificate NotBefore (%s) is after root Distrust-After (%s)",
						chain[0].NotBefore.UTC().Format(time.RFC3339), cutoff.UTC().Format(time.RFC3339))
				}
				return nil
			})
		} else {
			pool.AddCert(cert)
		}
		count++
	}
	return pool, count, nil
}

func parseDistrustAfterComment(chunk []byte) (time.Time, bool, error) {
	var parsed time.Time
	var found bool
	for _, rawLine := range strings.Split(string(chunk), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, distrustPrefix) {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, distrustPrefix))
		t, err := time.Parse(time.RFC3339, val)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("invalid %s timestamp %q: %w", distrustPrefix, val, err)
		}
		parsed = t
		found = true
	}
	return parsed, found, nil
}

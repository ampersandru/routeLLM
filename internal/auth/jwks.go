package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"
)

type jwksDoc struct {
	Keys []struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	} `json:"keys"`
}

// VerifyJWTSignatureWithJWKS verifies an RS256/RS384/RS512 JWT against a remote JWKS URI.
func (m *OIDCManager) VerifyJWTSignatureWithJWKS(ctx context.Context, jwksURI, jwt string) error {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return fmt.Errorf("malformed JWT: expected 3 parts")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("decode JWT header: %w", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return fmt.Errorf("parse JWT header: %w", err)
	}

	var hashFunc crypto.Hash
	switch hdr.Alg {
	case "RS256":
		hashFunc = crypto.SHA256
	case "RS384":
		hashFunc = crypto.SHA384
	case "RS512":
		hashFunc = crypto.SHA512
	default:
		return fmt.Errorf("unsupported JWT signing alg %q", hdr.Alg)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("decode JWT signature: %w", err)
	}
	signedInput := []byte(parts[0] + "." + parts[1])

	keys, err := m.fetchJWKS(ctx, jwksURI)
	if err != nil {
		return err
	}
	return VerifyRSAWithKeys(keys, hdr.Kid, hashFunc, signedInput, sig)
}

func (m *OIDCManager) fetchJWKS(ctx context.Context, jwksURI string) (*jwksDoc, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned HTTP %d", resp.StatusCode)
	}
	var doc jwksDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode JWKS: %w", err)
	}
	return &doc, nil
}

// VerifyRSAWithKeys checks an RSA PKCS#1 v1.5 signature against matching keys in doc.
func VerifyRSAWithKeys(doc *jwksDoc, kid string, hashFunc crypto.Hash, signedInput, sig []byte) error {
	var digest []byte
	switch hashFunc {
	case crypto.SHA256:
		s := sha256.Sum256(signedInput)
		digest = s[:]
	case crypto.SHA384:
		s := sha512.Sum384(signedInput)
		digest = s[:]
	case crypto.SHA512:
		s := sha512.Sum512(signedInput)
		digest = s[:]
	default:
		return fmt.Errorf("unsupported hash")
	}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (kid != "" && k.Kid != "" && k.Kid != kid) {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		pub := &rsa.PublicKey{
			N: new(big.Int).SetBytes(nb),
			E: int(new(big.Int).SetBytes(eb).Int64()),
		}
		if err := rsa.VerifyPKCS1v15(pub, hashFunc, digest, sig); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no matching JWKS key verified JWT signature")
}

// Keep time import used cleanly via helper for cache expiry if extended.
var _ = time.Minute

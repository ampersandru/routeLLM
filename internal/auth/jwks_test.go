package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"math/big"
	"testing"
)

func TestVerifyRSAWithKeys(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	doc := &jwksDoc{}
	doc.Keys = append(doc.Keys, struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	}{
		Kty: "RSA",
		Kid: "k1",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
	})

	input := []byte("hdr.payload")
	sum := sha256.Sum256(input)
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := VerifyRSAWithKeys(doc, "k1", crypto.SHA256, input, sig); err != nil {
		t.Fatalf("expected valid signature, got %v", err)
	}
	if err := VerifyRSAWithKeys(doc, "k1", crypto.SHA256, []byte("hdr.tampered"), sig); err == nil {
		t.Fatal("expected tampered JWT to fail verification")
	}
}

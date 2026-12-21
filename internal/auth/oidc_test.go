package auth

import (
	"testing"
)

func TestPKCEAndRoleMapping(t *testing.T) {
	// RFC 7636 Appendix B test vector
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	want := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if got := CodeChallengeS256(verifier); got != want {
		t.Fatalf("CodeChallengeS256 = %q, want %q", got, want)
	}

	role, ok := MapOIDCRole([]string{"users", "llm-admins"}, []string{"llm-admins"}, []string{"llm-viewers"})
	if !ok || role != "admin" {
		t.Fatalf("expected admin, got role=%q ok=%v", role, ok)
	}
	role, ok = MapOIDCRole([]string{"llm-viewers"}, []string{"llm-admins"}, []string{"llm-viewers"})
	if !ok || role != "viewer" {
		t.Fatalf("expected viewer, got role=%q ok=%v", role, ok)
	}
	_, ok = MapOIDCRole([]string{"other"}, []string{"llm-admins"}, []string{"llm-viewers"})
	if ok {
		t.Fatal("expected user outside allowlists to be denied")
	}
	role, ok = MapOIDCRole([]string{"anyone"}, nil, nil)
	if !ok || role != "viewer" {
		t.Fatalf("empty allowlists should default to viewer, got role=%q ok=%v", role, ok)
	}
}

func TestEncryptDecryptSecret(t *testing.T) {
	master := []byte("super-secret-installation-master-key-12345")
	plain := "rlm-test-api-key-abcdef"
	enc, err := EncryptSecret(master, plain)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	if enc == plain {
		t.Fatal("ciphertext must not equal plaintext")
	}
	got, err := DecryptSecret(master, enc)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if got != plain {
		t.Fatalf("decrypt got %q, want %q", got, plain)
	}
	if _, err := DecryptSecret([]byte("wrong-key"), enc); err == nil {
		t.Fatal("decrypt with wrong key must fail")
	}
}

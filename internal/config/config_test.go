package config

import "testing"

func TestDefaultSnapshotValidAndCount(t *testing.T) {
	s := DefaultSnapshot()
	if err := s.Validate(); err != nil {
		t.Fatalf("DefaultSnapshot invalid: %v", err)
	}
	if got := len(s.PublicModelNames()); got != 24 {
		t.Fatalf("expected 24 public names (16 aliases + 8 virtuals), got %d", got)
	}
}

func TestJoinEndpointURL(t *testing.T) {
	cases := []struct {
		base, rel, want string
	}{
		{"http://192.168.29.235:18020/v1", "/v1/chat/completions", "http://192.168.29.235:18020/v1/chat/completions"},
		{"http://192.168.29.235:18020/v1/", "/v1/models", "http://192.168.29.235:18020/v1/models"},
		{"http://192.168.29.235:18028", "/v1/unload", "http://192.168.29.235:18028/v1/unload"},
	}
	for _, tc := range cases {
		if got := JoinEndpointURL(tc.base, tc.rel); got != tc.want {
			t.Fatalf("JoinEndpointURL(%q,%q) = %q, want %q", tc.base, tc.rel, got, tc.want)
		}
	}
}

func TestValidationRejectsDuplicatesAndConflicts(t *testing.T) {
	s := DefaultSnapshot()
	s.Aliases[0].LockedFields = []string{"temperature"}
	s.Aliases[0].AllowedOverrides = []string{"temperature"}
	if err := s.Validate(); err == nil {
		t.Fatal("expected error for field both locked and allowed")
	}
	s = DefaultSnapshot()
	s.Aliases[0].AdditionalParamsMode = "bogus"
	if err := s.Validate(); err == nil {
		t.Fatal("expected error for invalid additional_params_mode")
	}
}

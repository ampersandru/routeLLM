package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/routellm/routellm/internal/config"
)

// Argon2id parameters following OWASP recommendations.
const (
	argonTime    = 1
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
	SessionCookie = "routellm_session"
)

// HashPassword hashes a plaintext password with Argon2id and a random salt.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("argon2id$%d$%d$%d$%s$%s",
		argonTime, argonMemory, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPassword verifies a plaintext password against an Argon2id encoded hash.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "argon2id" {
		return false
	}
	var t uint32
	var m uint32
	var th uint8
	if _, err := fmt.Sscanf(parts[1]+" "+parts[2]+" "+parts[3], "%d %d %d", &t, &m, &th); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, m, th, uint32(len(expected)))
	return subtle.ConstantTimeCompare(got, expected) == 1
}

// KeyDigest computes an HMAC-SHA256 keyed digest using the installation secret.
func KeyDigest(secret []byte, rawKey string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(rawKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// TokenDigest hashes a session token with SHA-256.
func TokenDigest(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// GenerateAPIKey returns a cryptographically strong app API key and its display prefix.
func GenerateAPIKey() (plaintext, prefix string, err error) {
	b := make([]byte, 24)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	plaintext = "rlm-" + hex.EncodeToString(b)
	prefix = plaintext[:10] + "..."
	return plaintext, prefix, nil
}

// GenerateToken returns a random URL-safe token for sessions or CSRF.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ExtractBearer extracts a Bearer token from Authorization header.
func ExtractBearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// IsTrustedProxy reports whether remoteAddr belongs to one of the configured CIDR allowlists.
func IsTrustedProxy(remoteAddr string, cidrs []string) bool {
	if len(cidrs) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, c := range cidrs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(c))
		if err != nil {
			continue
		}
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// TrustedHeaderIdentity reads SSO headers ONLY when enabled and request originates from a trusted proxy.
func TrustedHeaderIdentity(r *http.Request, sec config.SecurityConfig) (username, role string, ok bool) {
	if !sec.TrustedHeaderSSO || !IsTrustedProxy(r.RemoteAddr, sec.TrustedProxyCIDRs) {
		return "", "", false
	}
	uHeader := sec.TrustedHeaderUser
	if uHeader == "" {
		uHeader = "Remote-User"
	}
	user := strings.TrimSpace(r.Header.Get(uHeader))
	if user == "" {
		return "", "", false
	}
	rHeader := sec.TrustedHeaderRole
	if rHeader == "" {
		rHeader = "Remote-Groups"
	}
	groups := strings.ToLower(r.Header.Get(rHeader))
	role = "viewer"
	if strings.Contains(groups, "admin") {
		role = "admin"
	}
	return user, role, true
}

// RateLimiter provides simple per-IP sliding-window login rate limiting.
type RateLimiter struct {
	mu      sync.Mutex
	hits    map[string][]time.Time
	limit   int
	window  time.Duration
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{hits: map[string][]time.Time{}, limit: limit, window: window}
}

func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-rl.window)
	prev := rl.hits[key]
	kept := prev[:0]
	for _, t := range prev {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.limit {
		rl.hits[key] = kept
		return false
	}
	rl.hits[key] = append(kept, now)
	return true
}

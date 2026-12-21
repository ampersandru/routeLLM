package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/config"
)

// OIDCDiscovery holds the required OpenID Provider metadata.
type OIDCDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// OIDCState stores pending PKCE Authorization Code flow parameters.
type OIDCState struct {
	State        string
	Nonce        string
	CodeVerifier string
	IssuerURL    string
	RedirectURL  string
	CreatedAt    time.Time
}

// OIDCUser represents the validated identity returned by an OIDC provider.
type OIDCUser struct {
	Subject  string
	Username string
	Email    string
	Groups   []string
	Role     string // admin | viewer
}

// OIDCManager handles Authorization Code + PKCE flows compatible with Authelia.
type OIDCManager struct {
	mu     sync.Mutex
	states map[string]OIDCState
	cache  map[string]cachedDisc
	client *http.Client
}

type cachedDisc struct {
	doc       OIDCDiscovery
	fetchedAt time.Time
}

func NewOIDCManager() *OIDCManager {
	return &OIDCManager{
		states: map[string]OIDCState{},
		cache:  map[string]cachedDisc{},
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

// CodeChallengeS256 derives an RFC 7636 S256 PKCE code challenge.
func CodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLSafe(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Discover fetches and caches /.well-known/openid-configuration.
func (m *OIDCManager) Discover(ctx context.Context, issuerURL string) (OIDCDiscovery, error) {
	issuerURL = strings.TrimRight(strings.TrimSpace(issuerURL), "/")
	if issuerURL == "" {
		return OIDCDiscovery{}, fmt.Errorf("oidc issuer_url is empty")
	}

	m.mu.Lock()
	if c, ok := m.cache[issuerURL]; ok && time.Since(c.fetchedAt) < 15*time.Minute {
		m.mu.Unlock()
		return c.doc, nil
	}
	m.mu.Unlock()

	wellKnown := issuerURL + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return OIDCDiscovery{}, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return OIDCDiscovery{}, fmt.Errorf("oidc discovery failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OIDCDiscovery{}, fmt.Errorf("oidc discovery returned HTTP %d", resp.StatusCode)
	}
	var doc OIDCDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return OIDCDiscovery{}, fmt.Errorf("decode oidc discovery: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" {
		return OIDCDiscovery{}, fmt.Errorf("oidc discovery missing authorization_endpoint or token_endpoint")
	}

	m.mu.Lock()
	m.cache[issuerURL] = cachedDisc{doc: doc, fetchedAt: time.Now()}
	m.mu.Unlock()
	return doc, nil
}

// StartAuth builds the Authorization Code + PKCE redirect URL and stores pending state.
func (m *OIDCManager) StartAuth(ctx context.Context, cfg config.OIDCConfig) (string, error) {
	if !cfg.Enabled {
		return "", fmt.Errorf("oidc is disabled")
	}
	if cfg.ClientID == "" || cfg.RedirectURL == "" || cfg.IssuerURL == "" {
		return "", fmt.Errorf("oidc requires issuer_url, client_id, and redirect_url")
	}
	doc, err := m.Discover(ctx, cfg.IssuerURL)
	if err != nil {
		return "", err
	}

	state, err := randomURLSafe(24)
	if err != nil {
		return "", err
	}
	nonce, err := randomURLSafe(24)
	if err != nil {
		return "", err
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email", "groups"}
	}

	m.mu.Lock()
	// Prune expired pending states (>10 minutes)
	now := time.Now()
	for k, v := range m.states {
		if now.Sub(v.CreatedAt) > 10*time.Minute {
			delete(m.states, k)
		}
	}
	m.states[state] = OIDCState{
		State:        state,
		Nonce:        nonce,
		CodeVerifier: verifier,
		IssuerURL:    strings.TrimRight(cfg.IssuerURL, "/"),
		RedirectURL:  cfg.RedirectURL,
		CreatedAt:    now,
	}
	m.mu.Unlock()

	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURL)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", CodeChallengeS256(verifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// HandleCallback validates state/nonce, exchanges code+verifier, checks issuer/audience/groups,
// and returns the resolved OIDCUser with mapped role.
func (m *OIDCManager) HandleCallback(ctx context.Context, cfg config.OIDCConfig, state, code string) (OIDCUser, error) {
	if !cfg.Enabled {
		return OIDCUser{}, fmt.Errorf("oidc is disabled")
	}
	if state == "" || code == "" {
		return OIDCUser{}, fmt.Errorf("missing state or code parameter")
	}

	m.mu.Lock()
	pending, ok := m.states[state]
	if ok {
		delete(m.states, state) // One-time use
	}
	m.mu.Unlock()
	if !ok || time.Since(pending.CreatedAt) > 10*time.Minute {
		return OIDCUser{}, fmt.Errorf("invalid or expired OIDC state")
	}

	doc, err := m.Discover(ctx, pending.IssuerURL)
	if err != nil {
		return OIDCUser{}, err
	}

	secret, err := config.ResolveSecret(cfg.ClientSecret)
	if err != nil {
		return OIDCUser{}, fmt.Errorf("resolve oidc client_secret_ref: %w", err)
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", pending.RedirectURL)
	form.Set("client_id", cfg.ClientID)
	form.Set("code_verifier", pending.CodeVerifier)
	if secret != "" {
		form.Set("client_secret", secret)
	}

	tokReq, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return OIDCUser{}, err
	}
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("Accept", "application/json")
	tokResp, err := m.client.Do(tokReq)
	if err != nil {
		return OIDCUser{}, fmt.Errorf("oidc token exchange failed: %w", err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(tokResp.Body, 4096))
		return OIDCUser{}, fmt.Errorf("oidc token endpoint returned HTTP %d: %s", tokResp.StatusCode, strings.TrimSpace(string(body)))
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tok); err != nil {
		return OIDCUser{}, fmt.Errorf("decode token response: %w", err)
	}
	if tok.IDToken == "" {
		return OIDCUser{}, fmt.Errorf("oidc token response missing id_token")
	}
	// Verify JWT cryptographic signature via JWKS when advertised by discovery.
	if doc.JWKSURI != "" {
		if err := m.VerifyJWTSignatureWithJWKS(ctx, doc.JWKSURI, tok.IDToken); err != nil {
			return OIDCUser{}, fmt.Errorf("id_token signature verification failed: %w", err)
		}
	}

	// Parse ID token claims after signature verification.
	claims, err := parseJWTPayload(tok.IDToken)
	if err != nil {
		return OIDCUser{}, fmt.Errorf("invalid id_token: %w", err)
	}
	if iss, _ := claims["iss"].(string); strings.TrimRight(iss, "/") != strings.TrimRight(doc.Issuer, "/") {
		return OIDCUser{}, fmt.Errorf("id_token issuer mismatch: got %q, want %q", iss, doc.Issuer)
	}
	if !audienceContains(claims["aud"], cfg.ClientID) {
		return OIDCUser{}, fmt.Errorf("id_token audience does not contain client_id")
	}
	if nonce, _ := claims["nonce"].(string); nonce != pending.Nonce {
		return OIDCUser{}, fmt.Errorf("id_token nonce mismatch")
	}
	if exp, ok := claims["exp"].(float64); ok && time.Now().Unix() > int64(exp) {
		return OIDCUser{}, fmt.Errorf("id_token is expired")
	}

	// Merge userinfo claims if available (Authelia often puts groups here).
	if doc.UserinfoEndpoint != "" && tok.AccessToken != "" {
		if uiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.UserinfoEndpoint, nil); err == nil {
			uiReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
			if uiResp, err := m.client.Do(uiReq); err == nil && uiResp.StatusCode == http.StatusOK {
				var uiClaims map[string]any
				if json.NewDecoder(io.LimitReader(uiResp.Body, 1<<20)).Decode(&uiClaims) == nil {
					for k, v := range uiClaims {
						if _, exists := claims[k]; !exists {
							claims[k] = v
						}
					}
				}
				_ = uiResp.Body.Close()
			}
		}
	}

	sub, _ := claims["sub"].(string)
	if sub == "" {
		return OIDCUser{}, fmt.Errorf("id_token missing sub claim")
	}
	username, _ := claims["preferred_username"].(string)
	if username == "" {
		username, _ = claims["email"].(string)
	}
	if username == "" {
		username = sub
	}
	email, _ := claims["email"].(string)

	groupClaim := cfg.GroupClaim
	if groupClaim == "" {
		groupClaim = "groups"
	}
	groups := extractStringSlice(claims[groupClaim])
	role, allowed := MapOIDCRole(groups, cfg.AdminGroups, cfg.ViewerGroups)
	if !allowed {
		return OIDCUser{}, fmt.Errorf("user %q is not in any allowed OIDC group", username)
	}

	return OIDCUser{
		Subject:  sub,
		Username: username,
		Email:    email,
		Groups:   groups,
		Role:     role,
	}, nil
}

// MapOIDCRole maps provider groups against configured admin/viewer allowlists.
// If both allowlists are empty, authenticated users default to "viewer".
func MapOIDCRole(userGroups, adminGroups, viewerGroups []string) (role string, allowed bool) {
	if len(adminGroups) == 0 && len(viewerGroups) == 0 {
		return "viewer", true
	}
	for _, g := range userGroups {
		if slices.Contains(adminGroups, g) {
			return "admin", true
		}
	}
	for _, g := range userGroups {
		if slices.Contains(viewerGroups, g) {
			return "viewer", true
		}
	}
	return "", false
}

func parseJWTPayload(jwt string) (map[string]any, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("malformed JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, err
	}
	return claims, nil
}

func audienceContains(aud any, clientID string) bool {
	switch x := aud.(type) {
	case string:
		return x == clientID
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

func extractStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if x != "" {
			return []string{x}
		}
	}
	return nil
}

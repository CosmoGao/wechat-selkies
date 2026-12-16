package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	SessionCookieName = "wechat_selkies_session"
	OAuthCookieName   = "wechat_selkies_oauth"

	sessionPurpose = "session.v1"
	oauthPurpose   = "oauth.v1"

	oauthTransactionTTL = 5 * time.Minute
	maxPendingStates    = 4096
	maxTrackedIPs       = 4096

	defaultRateLimitAttempts = 5
	defaultRateLimitWindow   = time.Minute
)

// SessionPayload is stored inside the HMAC-signed wechat_selkies_session cookie.
type SessionPayload struct {
	Sub        string `json:"sub"`
	AuthMethod string `json:"auth_method"`
	Name       string `json:"name,omitempty"`
	IssuedAt   int64  `json:"iat"`
	ExpiresAt  int64  `json:"exp"`
}

// OAuthPayload is stored inside the HMAC-signed wechat_selkies_oauth cookie.
type OAuthPayload struct {
	State        string `json:"state"`
	CodeVerifier string `json:"code_verifier"`
	RedirectURI  string `json:"redirect_uri"`
	Next         string `json:"next"`
	ExpiresAt    int64  `json:"exp"`
}

// CookieSigner signs and verifies domain-separated HMAC-SHA256 cookies.
type CookieSigner struct {
	key []byte
	now func() time.Time
}

func NewCookieSigner(secret []byte, now func() time.Time) *CookieSigner {
	if now == nil {
		now = time.Now
	}
	// Derive a fixed-size 32-byte key from the configured secret.
	sum := sha256.Sum256(secret)
	return &CookieSigner{
		key: sum[:],
		now: now,
	}
}

func (s *CookieSigner) sign(purpose string, v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := s.computeMAC(purpose, payloadB64)
	return payloadB64 + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *CookieSigner) verify(purpose, token string, dst any) error {
	payloadB64, sigB64, ok := strings.Cut(token, ".")
	if !ok || payloadB64 == "" || sigB64 == "" || strings.Contains(sigB64, ".") {
		return errors.New("malformed signed cookie")
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return errors.New("invalid cookie signature encoding")
	}
	expected := s.computeMAC(purpose, payloadB64)
	if !hmac.Equal(sig, expected) {
		return errors.New("invalid cookie signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return errors.New("invalid cookie payload encoding")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid cookie payload")
	}
	return nil
}

func (s *CookieSigner) computeMAC(purpose, payloadB64 string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(purpose))
	mac.Write([]byte{'.'})
	mac.Write([]byte(payloadB64))
	return mac.Sum(nil)
}

func (s *CookieSigner) SignSession(p SessionPayload) (string, error) {
	return s.sign(sessionPurpose, p)
}

func (s *CookieSigner) VerifySession(token string) (*SessionPayload, error) {
	var p SessionPayload
	if err := s.verify(sessionPurpose, token, &p); err != nil {
		return nil, err
	}
	if p.Sub == "" || p.ExpiresAt <= s.now().Unix() {
		return nil, errors.New("session expired")
	}
	return &p, nil
}

func (s *CookieSigner) SignOAuth(p OAuthPayload) (string, error) {
	return s.sign(oauthPurpose, p)
}

func (s *CookieSigner) VerifyOAuth(token string) (*OAuthPayload, error) {
	var p OAuthPayload
	if err := s.verify(oauthPurpose, token, &p); err != nil {
		return nil, err
	}
	if p.State == "" || p.CodeVerifier == "" || p.RedirectURI == "" || p.ExpiresAt <= s.now().Unix() {
		return nil, errors.New("oauth state expired")
	}
	return &p, nil
}

// GenerateRandomToken generates n cryptographically random bytes encoded as base64url (no padding).
func GenerateRandomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto/rand failed: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// PKCEChallengeS256 returns BASE64URL_NO_PAD(SHA256(verifier)) per RFC 7636.
func PKCEChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// StateStore maintains one-time OAuth states with TTL to prevent replay attacks.
type StateStore struct {
	mu      sync.Mutex
	entries map[string]time.Time
	now     func() time.Time
	maxSize int
}

func NewStateStore(now func() time.Time) *StateStore {
	if now == nil {
		now = time.Now
	}
	return &StateStore{
		entries: make(map[string]time.Time),
		now:     now,
		maxSize: maxPendingStates,
	}
}

func (st *StateStore) Register(state string, ttl time.Duration) {
	st.mu.Lock()
	defer st.mu.Unlock()

	now := st.now()
	st.pruneLocked(now)
	if len(st.entries) >= st.maxSize {
		// Evict the entry closest to expiration to bound memory usage.
		var oldestKey string
		var oldestExp time.Time
		for k, exp := range st.entries {
			if oldestKey == "" || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
			}
		}
		if oldestKey != "" {
			delete(st.entries, oldestKey)
		}
	}
	st.entries[state] = now.Add(ttl)
}

// Consume atomically removes and validates state. Returns true only on first valid use.
func (st *StateStore) Consume(state string) bool {
	if state == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()

	now := st.now()
	st.pruneLocked(now)
	exp, ok := st.entries[state]
	if !ok {
		return false
	}
	delete(st.entries, state)
	return now.Before(exp)
}

func (st *StateStore) pruneLocked(now time.Time) {
	for k, exp := range st.entries {
		if !now.Before(exp) {
			delete(st.entries, k)
		}
	}
}

// PasswordRateLimiter tracks failed password attempts per client IP in a sliding window.
type PasswordRateLimiter struct {
	mu          sync.Mutex
	attempts    map[string][]time.Time
	maxFailures int
	window      time.Duration
	now         func() time.Time
}

func NewPasswordRateLimiter(maxFailures int, window time.Duration, now func() time.Time) *PasswordRateLimiter {
	if maxFailures <= 0 {
		maxFailures = defaultRateLimitAttempts
	}
	if window <= 0 {
		window = defaultRateLimitWindow
	}
	if now == nil {
		now = time.Now
	}
	return &PasswordRateLimiter{
		attempts:    make(map[string][]time.Time),
		maxFailures: maxFailures,
		window:      window,
		now:         now,
	}
}

// Allow reports whether ip is permitted to attempt password login right now.
// When blocked, it also returns the remaining duration until the next attempt is allowed.
func (rl *PasswordRateLimiter) Allow(ip string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	kept := rl.pruneIPLocked(ip, now)
	if len(kept) >= rl.maxFailures {
		retryAfter := kept[0].Add(rl.window).Sub(now)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, retryAfter
	}
	return true, 0
}

func (rl *PasswordRateLimiter) RecordFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.now()
	if len(rl.attempts) >= maxTrackedIPs {
		for k := range rl.attempts {
			rl.pruneIPLocked(k, now)
		}
		if len(rl.attempts) >= maxTrackedIPs {
			for k := range rl.attempts {
				delete(rl.attempts, k)
				break
			}
		}
	}
	kept := rl.pruneIPLocked(ip, now)
	rl.attempts[ip] = append(kept, now)
}

func (rl *PasswordRateLimiter) Reset(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.attempts, ip)
}

func (rl *PasswordRateLimiter) pruneIPLocked(ip string, now time.Time) []time.Time {
	cutoff := now.Add(-rl.window)
	list := rl.attempts[ip]
	if len(list) == 0 {
		return nil
	}
	idx := 0
	for idx < len(list) && !list[idx].After(cutoff) {
		idx++
	}
	if idx == len(list) {
		delete(rl.attempts, ip)
		return nil
	}
	kept := list[idx:]
	rl.attempts[ip] = kept
	return kept
}

// SanitizeNext ensures a post-login redirect target is strictly a safe relative path
// inside prefix and cannot be abused for open redirects or header injection.
func SanitizeNext(rawNext, prefix string) string {
	fallback := prefix + "/"
	if rawNext == "" {
		return fallback
	}
	for _, r := range rawNext {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return fallback
		}
	}
	if !strings.HasPrefix(rawNext, "/") || strings.HasPrefix(rawNext, "//") {
		return fallback
	}
	u, err := url.Parse(rawNext)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil {
		return fallback
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return fallback
	}
	if hasDotDotSegment(u.Path) {
		return fallback
	}

	var relPath string
	if prefix != "" {
		if u.Path == prefix {
			relPath = "/"
			u.Path = prefix + "/"
			rawNext = u.RequestURI()
		} else if strings.HasPrefix(u.Path, prefix+"/") {
			relPath = u.Path[len(prefix):]
		} else {
			return fallback
		}
	} else {
		relPath = u.Path
	}

	// Avoid redirecting back into /auth/* endpoints (e.g. logout/callback loops).
	if relPath == "/auth" || strings.HasPrefix(relPath, "/auth/") {
		return fallback
	}
	return rawNext
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func constantTimeEquals(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func isSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if proto := validForwardedProto(r.Header.Get("X-Forwarded-Proto")); proto == "https" {
		return true
	}
	// Also inspect RFC 7239 Forwarded header if present.
	if fwd := r.Header.Get("Forwarded"); fwd != "" {
		first := strings.Split(fwd, ",")[0]
		for _, part := range strings.Split(first, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "proto") {
				v = strings.Trim(strings.TrimSpace(v), "\"")
				if strings.EqualFold(v, "https") {
					return true
				}
			}
		}
	}
	return false
}

func validForwardedProto(raw string) string {
	if raw == "" {
		return ""
	}
	first := strings.ToLower(strings.TrimSpace(strings.Split(raw, ",")[0]))
	if first == "http" || first == "https" {
		return first
	}
	return ""
}

func validForwardedHost(raw string) string {
	if raw == "" {
		return ""
	}
	first := strings.TrimSpace(strings.Split(raw, ",")[0])
	if !isSafeHostHeader(first) {
		return ""
	}
	return first
}

func isSafeHostHeader(host string) bool {
	if host == "" || len(host) > 255 {
		return false
	}
	for _, r := range host {
		if r <= 0x20 || r >= 0x7f || r == '/' || r == '\\' || r == '@' || r == '?' || r == '#' {
			return false
		}
	}
	// Validate host[:port] structure using url.Parse on a synthetic URL.
	u, err := url.Parse("http://" + host)
	if err != nil || u.Host != host || u.Hostname() == "" {
		return false
	}
	return true
}

// extractClientIP returns the TCP peer IP from r.RemoteAddr for fail-closed rate limiting.
// Client-controlled forwarding headers (such as X-Forwarded-For) are intentionally ignored
// because no trusted proxy list is configured and trusting them would allow header spoofing
// to bypass brute-force throttling or evict tracked IP buckets.
func extractClientIP(r *http.Request) string {
	remoteAddr := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		if ip := net.ParseIP(host); ip != nil {
			return ip.String()
		}
		return host
	}
	if ip := net.ParseIP(remoteAddr); ip != nil {
		return ip.String()
	}
	return "unknown"
}

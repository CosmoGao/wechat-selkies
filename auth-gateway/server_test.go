package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockFeishuState struct {
	mu                 sync.Mutex
	expectedClientID   string
	expectedSecret     string
	authCode           string
	accessToken        string
	savedChallenge     string
	savedRedirectURI   string
	forcePKCEMismatch  bool
	userInfo           FeishuUserInfo
	tokenExchangeCalls int
}

func newMockFeishuServer(st *mockFeishuState) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/authen/v2/oauth/token":
			st.mu.Lock()
			st.tokenExchangeCalls++
			var req feishuTokenRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				st.mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 20001, "error": "invalid_request"})
				return
			}
			validPKCE := !st.forcePKCEMismatch &&
				req.CodeVerifier != "" &&
				PKCEChallengeS256(req.CodeVerifier) == st.savedChallenge
			if req.GrantType != "authorization_code" ||
				req.ClientID != st.expectedClientID ||
				req.ClientSecret != st.expectedSecret ||
				req.Code != st.authCode ||
				req.RedirectURI != st.savedRedirectURI ||
				!validPKCE {
				st.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				// Simulate Feishu PKCE / grant mismatch error 20049.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":              20049,
					"error":             "invalid_grant",
					"error_description": "code_verifier or redirect_uri mismatch",
				})
				return
			}
			token := st.accessToken
			st.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":         0,
				"access_token": token,
				"token_type":   "Bearer",
				"expires_in":   7200,
			})
		case "/open-apis/authen/v1/user_info":
			st.mu.Lock()
			wantAuth := "Bearer " + st.accessToken
			user := st.userInfo
			st.mu.Unlock()
			if r.Header.Get("Authorization") != wantAuth {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 99991663, "msg": "invalid access_token"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "success",
				"data": user,
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

type mockUpstreamCapture struct {
	mu       sync.Mutex
	requests []capturedUpstreamReq
}

type capturedUpstreamReq struct {
	Method  string
	Path    string
	Headers http.Header
	Host    string
}

func newMockSelkiesUpstream(cap *mockUpstreamCapture) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.mu.Lock()
		cap.requests = append(cap.requests, capturedUpstreamReq{
			Method:  r.Method,
			Path:    r.URL.Path,
			Headers: r.Header.Clone(),
			Host:    r.Host,
		})
		cap.mu.Unlock()

		if strings.HasSuffix(r.URL.Path, "/api/health") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/api/pelorus") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"windows":[{"app_id":"wechat","mapped":true}]}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>selkies-desktop</html>"))
	}))
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestFeishuOAuthPKCEFlowAllowlistAndReplayProtection(t *testing.T) {
	t.Parallel()

	allowCases := []struct {
		name     string
		cfgMut   func(*Config)
		user     FeishuUserInfo
		wantCode int
	}{
		{
			name: "allowed by open_id",
			cfgMut: func(c *Config) {
				c.AllowedOpenIDs = map[string]struct{}{"ou_alice": {}}
				c.AllowedUnionIDs = nil
				c.AllowedEmails = nil
			},
			user:     FeishuUserInfo{OpenID: "ou_alice", Name: "Alice"},
			wantCode: http.StatusFound,
		},
		{
			name: "allowed by union_id",
			cfgMut: func(c *Config) {
				c.AllowedOpenIDs = nil
				c.AllowedUnionIDs = map[string]struct{}{"on_union_1": {}}
				c.AllowedEmails = nil
			},
			user:     FeishuUserInfo{OpenID: "ou_other", UnionID: "on_union_1", Name: "Bob"},
			wantCode: http.StatusFound,
		},
		{
			name: "allowed by email case-insensitive",
			cfgMut: func(c *Config) {
				c.AllowedOpenIDs = nil
				c.AllowedUnionIDs = nil
				c.AllowedEmails = map[string]struct{}{"alice@example.com": {}}
			},
			user:     FeishuUserInfo{OpenID: "ou_other", Email: "ALICE@Example.COM"},
			wantCode: http.StatusFound,
		},
		{
			name: "allowed by enterprise_email case-insensitive",
			cfgMut: func(c *Config) {
				c.AllowedOpenIDs = nil
				c.AllowedUnionIDs = nil
				c.AllowedEmails = map[string]struct{}{"corp.user@company.io": {}}
			},
			user:     FeishuUserInfo{OpenID: "ou_other", EnterpriseEmail: "Corp.User@Company.IO"},
			wantCode: http.StatusFound,
		},
		{
			name: "denied user gets 403 and no session cookie",
			cfgMut: func(c *Config) {
				c.AllowedOpenIDs = map[string]struct{}{"ou_only_owner": {}}
				c.AllowedUnionIDs = nil
				c.AllowedEmails = nil
			},
			user:     FeishuUserInfo{OpenID: "ou_stranger", UnionID: "on_stranger", Email: "stranger@company.io"},
			wantCode: http.StatusForbidden,
		},
	}

	for _, tc := range allowCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			feishuState := &mockFeishuState{
				expectedClientID: "cli_oauth_test",
				expectedSecret:   "TOP_SECRET_FEISHU_APP_SECRET_999",
				authCode:         "SENSITIVE_OAUTH_CODE_12345",
				accessToken:      "SENSITIVE_ACCESS_TOKEN_67890",
				userInfo:         tc.user,
			}
			feishuSrv := newMockFeishuServer(feishuState)
			defer feishuSrv.Close()

			upstreamCap := &mockUpstreamCapture{}
			upstreamSrv := newMockSelkiesUpstream(upstreamCap)
			defer upstreamSrv.Close()

			nowTime := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
			var muClock sync.Mutex
			nowFn := func() time.Time {
				muClock.Lock()
				defer muClock.Unlock()
				return nowTime
			}

			cfg := &Config{
				FeishuAppID:        feishuState.expectedClientID,
				FeishuAppSecret:    feishuState.expectedSecret,
				FeishuOAuthBaseURL: feishuSrv.URL,
				FeishuAPIBaseURL:   feishuSrv.URL,
				FeishuTokenURL:     feishuSrv.URL + "/open-apis/authen/v2/oauth/token",
				FeishuOAuthScope:   "contact:user.email:readonly",
				SessionSecret:      []byte("TOP_SECRET_SESSION_KEY_1234567890"),
				SessionTTL:         time.Hour,
				Username:           "abc",
				InternalUser:       "abc",
				InternalPassword:   "TOP_SECRET_INTERNAL_PW_12345",
				UpstreamURL:        upstreamSrv.URL,
				UITitle:            "WeChat-Selkies",
			}
			tc.cfgMut(cfg)

			var logBuf bytes.Buffer
			gw, err := NewServer(cfg, &ServerOptions{
				Logger: log.New(&logBuf, "", 0),
				Now:    nowFn,
			})
			if err != nil {
				t.Fatalf("NewServer: %v", err)
			}

			// Step 1: Start Feishu OAuth login via HTTPS reverse proxy headers.
			loginReq := httptest.NewRequest(http.MethodGet, "http://wechat.example.com/auth/feishu/login?next=%2Fpelorus%2F", nil)
			loginReq.Header.Set("X-Forwarded-Proto", "https")
			loginReq.Header.Set("X-Forwarded-Host", "wechat.example.com")
			loginRec := httptest.NewRecorder()
			gw.ServeHTTP(loginRec, loginReq)

			if loginRec.Code != http.StatusFound {
				t.Fatalf("expected 302 from /auth/feishu/login, got %d", loginRec.Code)
			}
			if got := loginRec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("expected Cache-Control: no-store, got %q", got)
			}

			oauthCookie := findCookie(loginRec.Result().Cookies(), OAuthCookieName)
			if oauthCookie == nil {
				t.Fatalf("missing %s cookie", OAuthCookieName)
			}
			if !oauthCookie.HttpOnly || !oauthCookie.Secure || oauthCookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("unexpected oauth cookie attributes: HttpOnly=%v Secure=%v SameSite=%v", oauthCookie.HttpOnly, oauthCookie.Secure, oauthCookie.SameSite)
			}

			loc, err := url.Parse(loginRec.Header().Get("Location"))
			if err != nil {
				t.Fatalf("invalid authorize redirect URL: %v", err)
			}
			q := loc.Query()
			if q.Get("client_id") != cfg.FeishuAppID ||
				q.Get("response_type") != "code" ||
				q.Get("code_challenge_method") != "S256" ||
				q.Get("code_challenge") == "" ||
				q.Get("state") == "" ||
				q.Get("scope") != cfg.FeishuOAuthScope ||
				q.Get("redirect_uri") != "https://wechat.example.com/auth/feishu/callback" {
				t.Fatalf("unexpected authorize query params: %v", q)
			}

			feishuState.mu.Lock()
			feishuState.savedChallenge = q.Get("code_challenge")
			feishuState.savedRedirectURI = q.Get("redirect_uri")
			feishuState.mu.Unlock()

			// Step 2: Callback with valid state & cookie.
			cbURL := "http://wechat.example.com/auth/feishu/callback?code=" + url.QueryEscape(feishuState.authCode) + "&state=" + url.QueryEscape(q.Get("state"))
			cbReq := httptest.NewRequest(http.MethodGet, cbURL, nil)
			cbReq.Header.Set("X-Forwarded-Proto", "https")
			cbReq.AddCookie(oauthCookie)
			cbRec := httptest.NewRecorder()
			gw.ServeHTTP(cbRec, cbReq)

			if cbRec.Code != tc.wantCode {
				t.Fatalf("callback status: got %d, want %d (body=%s)", cbRec.Code, tc.wantCode, cbRec.Body.String())
			}

			// OAuth transaction cookie must always be cleared on callback.
			clearedOAuth := findCookie(cbRec.Result().Cookies(), OAuthCookieName)
			if clearedOAuth == nil || clearedOAuth.MaxAge >= 0 {
				t.Fatalf("expected %s cookie to be cleared (MaxAge < 0), got %+v", OAuthCookieName, clearedOAuth)
			}

			sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName)
			if tc.wantCode == http.StatusForbidden {
				if sessCookie != nil {
					t.Fatalf("denied user must NOT receive session cookie")
				}
				return
			}

			if sessCookie == nil || sessCookie.Value == "" {
				t.Fatalf("expected session cookie on successful login")
			}
			if !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("unexpected session cookie attributes: HttpOnly=%v Secure=%v SameSite=%v", sessCookie.HttpOnly, sessCookie.Secure, sessCookie.SameSite)
			}
			if cbRec.Header().Get("Location") != "/pelorus/" {
				t.Fatalf("expected post-login redirect to /pelorus/, got %q", cbRec.Header().Get("Location"))
			}

			// Step 3: Replay attack with identical callback URL and oauthCookie must be rejected with 400.
			replayReq := httptest.NewRequest(http.MethodGet, cbURL, nil)
			replayReq.AddCookie(oauthCookie)
			replayRec := httptest.NewRecorder()
			gw.ServeHTTP(replayRec, replayReq)
			if replayRec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 on replayed callback, got %d", replayRec.Code)
			}
			if findCookie(replayRec.Result().Cookies(), SessionCookieName) != nil {
				t.Fatalf("replayed callback must not issue session cookie")
			}

			// Step 4: Authenticated request reaches upstream; tampered/expired cookie rejected.
			okReq := httptest.NewRequest(http.MethodGet, "http://wechat.example.com/", nil)
			okReq.Header.Set("Accept", "text/html")
			okReq.AddCookie(sessCookie)
			okRec := httptest.NewRecorder()
			gw.ServeHTTP(okRec, okReq)
			if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "selkies-desktop") {
				t.Fatalf("expected proxied desktop with valid session cookie, got %d %q", okRec.Code, okRec.Body.String())
			}

			// Tampered cookie signature rejected.
			tamperedReq := httptest.NewRequest(http.MethodGet, "http://wechat.example.com/api/files/list", nil)
			tamperedReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sessCookie.Value + "x"})
			tamperedRec := httptest.NewRecorder()
			gw.ServeHTTP(tamperedRec, tamperedReq)
			if tamperedRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for tampered cookie, got %d", tamperedRec.Code)
			}

			// Wrong-purpose cookie (OAuth cookie used as Session cookie) rejected.
			wrongPurposeReq := httptest.NewRequest(http.MethodGet, "http://wechat.example.com/api/files/list", nil)
			wrongPurposeReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: oauthCookie.Value})
			wrongPurposeRec := httptest.NewRecorder()
			gw.ServeHTTP(wrongPurposeRec, wrongPurposeReq)
			if wrongPurposeRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 when oauth cookie is presented as session cookie, got %d", wrongPurposeRec.Code)
			}

			// Expired session cookie rejected after advancing clock past SessionTTL.
			muClock.Lock()
			nowTime = nowTime.Add(2 * time.Hour)
			muClock.Unlock()

			expReq := httptest.NewRequest(http.MethodGet, "http://wechat.example.com/api/files/list", nil)
			expReq.AddCookie(sessCookie)
			expRec := httptest.NewRecorder()
			gw.ServeHTTP(expRec, expReq)
			if expRec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for expired session cookie, got %d", expRec.Code)
			}
		})
	}
}

func TestFeishuCallbackErrorPathsAndPKCE20049(t *testing.T) {
	t.Parallel()

	feishuState := &mockFeishuState{
		expectedClientID:  "cli_err_test",
		expectedSecret:    "ERR_APP_SECRET_NEVER_LOG",
		authCode:          "ERR_OAUTH_CODE_NEVER_LOG",
		accessToken:       "ERR_ACCESS_TOKEN_NEVER_LOG",
		forcePKCEMismatch: true,
		userInfo:          FeishuUserInfo{OpenID: "ou_allowed"},
	}
	feishuSrv := newMockFeishuServer(feishuState)
	defer feishuSrv.Close()

	upstreamSrv := newMockSelkiesUpstream(&mockUpstreamCapture{})
	defer upstreamSrv.Close()

	cfg := &Config{
		FeishuAppID:        feishuState.expectedClientID,
		FeishuAppSecret:    feishuState.expectedSecret,
		AllowedOpenIDs:     map[string]struct{}{"ou_allowed": {}},
		FeishuOAuthBaseURL: feishuSrv.URL,
		FeishuAPIBaseURL:   feishuSrv.URL,
		FeishuTokenURL:     feishuSrv.URL + "/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("ERR_SESSION_SECRET_NEVER_LOG_32B"),
		SessionTTL:         time.Hour,
		Username:           "abc",
		InternalUser:       "abc",
		InternalPassword:   "ERR_INTERNAL_PW_NEVER_LOG",
		UpstreamURL:        upstreamSrv.URL,
	}

	var logBuf bytes.Buffer
	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(&logBuf, "", 0)})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Missing cookie -> 400.
	reqNoCookie := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/callback?code=abc&state=xyz", nil)
	recNoCookie := httptest.NewRecorder()
	gw.ServeHTTP(recNoCookie, reqNoCookie)
	if recNoCookie.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing oauth cookie, got %d", recNoCookie.Code)
	}

	// Start a legitimate login transaction to get a signed oauth cookie.
	loginReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/login", nil)
	loginRec := httptest.NewRecorder()
	gw.ServeHTTP(loginRec, loginReq)
	oauthCookie := findCookie(loginRec.Result().Cookies(), OAuthCookieName)
	loc, _ := url.Parse(loginRec.Header().Get("Location"))
	validState := loc.Query().Get("state")

	// Tampered state -> 400.
	reqBadState := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/callback?code=abc&state=tampered_state", nil)
	reqBadState.AddCookie(oauthCookie)
	recBadState := httptest.NewRecorder()
	gw.ServeHTTP(recBadState, reqBadState)
	if recBadState.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for tampered state, got %d", recBadState.Code)
	}

	// ?error=access_denied callback -> 403 and no session cookie.
	reqDenied := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/callback?error=access_denied", nil)
	reqDenied.AddCookie(oauthCookie)
	recDenied := httptest.NewRecorder()
	gw.ServeHTTP(recDenied, reqDenied)
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Feishu ?error=access_denied, got %d", recDenied.Code)
	}
	if findCookie(recDenied.Result().Cookies(), SessionCookieName) != nil {
		t.Fatalf("must not issue session cookie on error callback")
	}

	// PKCE mismatch (Feishu 20049) -> 502 and no session cookie.
	req20049 := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/callback?code="+feishuState.authCode+"&state="+validState, nil)
	req20049.AddCookie(oauthCookie)
	rec20049 := httptest.NewRecorder()
	gw.ServeHTTP(rec20049, req20049)
	if rec20049.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when Feishu returns 20049, got %d", rec20049.Code)
	}
	if findCookie(rec20049.Result().Cookies(), SessionCookieName) != nil {
		t.Fatalf("must not issue session cookie on 20049 error")
	}

	// Assert logs contain 20049 diagnostic but ZERO sensitive values.
	logs := logBuf.String()
	if !strings.Contains(logs, "20049") {
		t.Fatalf("expected log to mention sanitized Feishu code 20049, got: %s", logs)
	}
	for _, secret := range []string{
		feishuState.expectedSecret,
		feishuState.authCode,
		feishuState.accessToken,
		string(cfg.SessionSecret),
		cfg.InternalPassword,
		oauthCookie.Value,
	} {
		if strings.Contains(logs, secret) {
			t.Fatalf("sensitive value %q leaked into logs: %s", secret, logs)
		}
	}
}

func TestEmergencyPasswordFallbackDefaultDisabledAndRateLimited(t *testing.T) {
	t.Parallel()

	upstreamSrv := newMockSelkiesUpstream(&mockUpstreamCapture{})
	defer upstreamSrv.Close()

	// Part 1: Default disabled (FEISHU_ALLOW_PASSWORD_FALLBACK=false).
	t.Run("disabled by default", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			FeishuAppID:           "cli_pw",
			FeishuAppSecret:       "pw_app_secret",
			AllowedOpenIDs:        map[string]struct{}{"ou_1": {}},
			FeishuOAuthBaseURL:    "https://accounts.feishu.cn",
			FeishuAPIBaseURL:      "https://open.feishu.cn",
			FeishuTokenURL:        "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
			AllowPasswordFallback: false,
			Username:              "abc",
			UserPassword:          "even_if_password_is_set",
			SessionSecret:         []byte("session_secret_0123456789abcdef0"),
			SessionTTL:            time.Hour,
			UpstreamURL:           upstreamSrv.URL,
			UITitle:               "WeChat-Selkies",
		}
		gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(io.Discard, "", 0)})
		if err != nil {
			t.Fatal(err)
		}

		// GET /auth/login must NOT render password form.
		req := httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/login", nil)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on /auth/login, got %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "使用飞书登录") {
			t.Fatalf("login page missing Feishu login CTA")
		}
		if strings.Contains(body, "<form") || strings.Contains(body, "/auth/password") {
			t.Fatalf("login page must NOT render password form when fallback is disabled")
		}

		// POST /auth/password must return 403.
		form := url.Values{"username": {"abc"}, "password": {"even_if_password_is_set"}}
		postReq := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader(form.Encode()))
		postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		postRec := httptest.NewRecorder()
		gw.ServeHTTP(postRec, postReq)
		if postRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on POST /auth/password when disabled, got %d", postRec.Code)
		}
		if findCookie(postRec.Result().Cookies(), SessionCookieName) != nil {
			t.Fatalf("must not set session cookie when password fallback is disabled")
		}
	})

	// Part 2: Enabled with same-origin check, rate limiting, and successful login.
	t.Run("enabled with same-origin and rate limiting", func(t *testing.T) {
		t.Parallel()
		nowTime := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		var muClock sync.Mutex
		nowFn := func() time.Time {
			muClock.Lock()
			defer muClock.Unlock()
			return nowTime
		}

		cfg := &Config{
			FeishuAppID:           "cli_pw",
			FeishuAppSecret:       "pw_app_secret",
			AllowedOpenIDs:        map[string]struct{}{"ou_1": {}},
			FeishuOAuthBaseURL:    "https://accounts.feishu.cn",
			FeishuAPIBaseURL:      "https://open.feishu.cn",
			FeishuTokenURL:        "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
			AllowPasswordFallback: true,
			Username:              "admin",
			UserPassword:          "SUPER_SECRET_EMERGENCY_PW",
			SessionSecret:         []byte("session_secret_0123456789abcdef0"),
			SessionTTL:            time.Hour,
			UpstreamURL:           upstreamSrv.URL,
			UITitle:               "WeChat-Selkies",
		}
		var logBuf bytes.Buffer
		gw, err := NewServer(cfg, &ServerOptions{
			Logger:      log.New(&logBuf, "", 0),
			Now:         nowFn,
			RateLimiter: NewPasswordRateLimiter(3, time.Minute, nowFn),
		})
		if err != nil {
			t.Fatal(err)
		}

		// GET /auth/login renders password form.
		loginRec := httptest.NewRecorder()
		gw.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/login", nil))
		if !strings.Contains(loginRec.Body.String(), "/auth/password") {
			t.Fatalf("expected password form when fallback is enabled")
		}

		// Cross-origin POST must be rejected with 403.
		crossReq := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader("username=admin&password=SUPER_SECRET_EMERGENCY_PW"))
		crossReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		crossReq.Header.Set("Origin", "https://evil.example")
		crossReq.RemoteAddr = "198.51.100.10:5555"
		crossRec := httptest.NewRecorder()
		gw.ServeHTTP(crossRec, crossReq)
		if crossRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-origin POST /auth/password, got %d", crossRec.Code)
		}

		// 3 failed attempts from same IP -> 401 each; 4th attempt -> 429 Too Many Requests.
		for i := 0; i < 3; i++ {
			badReq := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader("username=admin&password=WRONG_PASSWORD_ATTEMPT"))
			badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			badReq.Header.Set("Origin", "http://localhost:3000")
			badReq.RemoteAddr = "198.51.100.20:1234"
			badRec := httptest.NewRecorder()
			gw.ServeHTTP(badRec, badReq)
			if badRec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: expected 401, got %d", i+1, badRec.Code)
			}
		}

		blockedReq := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader("username=admin&password=SUPER_SECRET_EMERGENCY_PW"))
		blockedReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		blockedReq.Header.Set("Origin", "http://localhost:3000")
		blockedReq.RemoteAddr = "198.51.100.20:1234"
		blockedRec := httptest.NewRecorder()
		gw.ServeHTTP(blockedRec, blockedReq)
		if blockedRec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 after exceeding brute-force limit, got %d", blockedRec.Code)
		}
		if blockedRec.Header().Get("Retry-After") == "" {
			t.Fatalf("expected Retry-After header on 429 response")
		}

		// After rate-limit window passes, valid login succeeds and issues session cookie.
		muClock.Lock()
		nowTime = nowTime.Add(61 * time.Second)
		muClock.Unlock()

		goodForm := url.Values{
			"username": {"admin"},
			"password": {"SUPER_SECRET_EMERGENCY_PW"},
			"next":     {"/pelorus/"},
		}
		goodReq := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader(goodForm.Encode()))
		goodReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		goodReq.Header.Set("Origin", "http://localhost:3000")
		goodReq.RemoteAddr = "198.51.100.20:1234"
		goodRec := httptest.NewRecorder()
		gw.ServeHTTP(goodRec, goodReq)
		if goodRec.Code != http.StatusFound || goodRec.Header().Get("Location") != "/pelorus/" {
			t.Fatalf("expected 302 to /pelorus/, got %d loc=%q", goodRec.Code, goodRec.Header().Get("Location"))
		}
		if findCookie(goodRec.Result().Cookies(), SessionCookieName) == nil {
			t.Fatalf("expected session cookie after password login")
		}

		// Verify passwords never appeared in logs.
		logs := logBuf.String()
		if strings.Contains(logs, "SUPER_SECRET_EMERGENCY_PW") || strings.Contains(logs, "WRONG_PASSWORD_ATTEMPT") {
			t.Fatalf("password leaked into logs: %s", logs)
		}
	})

	// Part 3: Rotating spoofed X-Forwarded-For headers must NOT bypass rate limiting.
	t.Run("spoofed X-Forwarded-For cannot bypass rate limiting", func(t *testing.T) {
		t.Parallel()
		nowTime := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		nowFn := func() time.Time { return nowTime }

		cfg := &Config{
			FeishuAppID:           "cli_pw",
			FeishuAppSecret:       "pw_app_secret",
			AllowedOpenIDs:        map[string]struct{}{"ou_1": {}},
			FeishuOAuthBaseURL:    "https://accounts.feishu.cn",
			FeishuAPIBaseURL:      "https://open.feishu.cn",
			FeishuTokenURL:        "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
			AllowPasswordFallback: true,
			Username:              "admin",
			UserPassword:          "SUPER_SECRET_EMERGENCY_PW",
			SessionSecret:         []byte("session_secret_0123456789abcdef0"),
			SessionTTL:            time.Hour,
			UpstreamURL:           upstreamSrv.URL,
			UITitle:               "WeChat-Selkies",
		}
		gw, err := NewServer(cfg, &ServerOptions{
			Logger:      log.New(io.Discard, "", 0),
			Now:         nowFn,
			RateLimiter: NewPasswordRateLimiter(3, time.Minute, nowFn),
		})
		if err != nil {
			t.Fatal(err)
		}

		cases := []struct {
			name       string
			remoteHost string
			xffHeaders []string
		}{
			{
				name:       "rotating single spoofed IP",
				remoteHost: "198.51.100.30",
				xffHeaders: []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"},
			},
			{
				name:       "rotating spoofed leftmost IP in proxy chain",
				remoteHost: "198.51.100.31",
				xffHeaders: []string{
					"10.1.0.1, 203.0.113.9",
					"10.1.0.2, 203.0.113.9",
					"10.1.0.3, 203.0.113.9",
					"10.1.0.4, 203.0.113.9",
				},
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				for i, xff := range tc.xffHeaders {
					req := httptest.NewRequest(http.MethodPost, "http://localhost:3000/auth/password", strings.NewReader("username=admin&password=WRONG_PASSWORD"))
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					req.Header.Set("Origin", "http://localhost:3000")
					req.Header.Set("X-Forwarded-For", xff)
					req.RemoteAddr = tc.remoteHost + ":" + strconv.Itoa(4000+i)
					rec := httptest.NewRecorder()
					gw.ServeHTTP(rec, req)

					if i < 3 {
						if rec.Code != http.StatusUnauthorized {
							t.Fatalf("attempt %d (XFF=%q): expected 401, got %d", i+1, xff, rec.Code)
						}
					} else {
						if rec.Code != http.StatusTooManyRequests {
							t.Fatalf("attempt %d (XFF=%q): expected 429 despite spoofed X-Forwarded-For, got %d", i+1, xff, rec.Code)
						}
						if rec.Header().Get("Retry-After") == "" {
							t.Fatalf("attempt %d (XFF=%q): expected Retry-After header on 429", i+1, xff)
						}
					}
				}
			})
		}
	})
}

func TestPelorusAuthAndScopeIsolation(t *testing.T) {
	t.Parallel()

	upstreamCap := &mockUpstreamCapture{}
	upstreamSrv := newMockSelkiesUpstream(upstreamCap)
	defer upstreamSrv.Close()

	cfg := &Config{
		FeishuAppID:        "cli_pelorus",
		FeishuAppSecret:    "pelorus_app_secret",
		AllowedOpenIDs:     map[string]struct{}{"ou_owner": {}},
		FeishuOAuthBaseURL: "https://accounts.feishu.cn",
		FeishuAPIBaseURL:   "https://open.feishu.cn",
		FeishuTokenURL:     "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("pelorus_session_secret_32bytes!!"),
		SessionTTL:         time.Hour,
		Username:           "agentuser",
		UserPassword:       "agent_basic_pw",
		PelorusAPIToken:    "PELORUS_SECRET_TOKEN_XYZ",
		InternalUser:       "agentuser",
		InternalPassword:   "internal_random_pw_999",
		UpstreamURL:        upstreamSrv.URL,
	}

	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}

	validSession, err := gw.signer.SignSession(SessionPayload{
		Sub:        "ou_owner",
		AuthMethod: "feishu",
		IssuedAt:   time.Now().Unix(),
		ExpiresAt:  time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated /api/pelorus/desktop returns 401 JSON even when Accept: text/html.
	unauthReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/pelorus/desktop", nil)
	unauthReq.Header.Set("Accept", "text/html")
	unauthRec := httptest.NewRecorder()
	gw.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/pelorus/desktop, got %d", unauthRec.Code)
	}
	if !strings.Contains(unauthRec.Body.String(), `"unauthorized"`) {
		t.Fatalf("expected JSON unauthorized body, got %q", unauthRec.Body.String())
	}

	// 2. Bearer PELORUS_API_TOKEN succeeds on /api/pelorus and /api/pelorus/desktop,
	// strips Bearer token, and injects internal Basic Auth.
	for _, p := range []string{"/api/pelorus", "/api/pelorus/desktop"} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:3000"+p, nil)
		req.Header.Set("Authorization", "Bearer "+cfg.PelorusAPIToken)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for Bearer on %s, got %d", p, rec.Code)
		}
	}
	upstreamCap.mu.Lock()
	lastReq := upstreamCap.requests[len(upstreamCap.requests)-1]
	upstreamCap.mu.Unlock()
	wantInternalAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("agentuser:internal_random_pw_999"))
	if lastReq.Headers.Get("Authorization") != wantInternalAuth {
		t.Fatalf("expected upstream internal Basic Auth, got %q", lastReq.Headers.Get("Authorization"))
	}

	// 3. Compatible HTTP Basic Auth succeeds on /api/pelorus/desktop.
	basicReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/pelorus/desktop", nil)
	basicReq.SetBasicAuth("agentuser", "agent_basic_pw")
	basicRec := httptest.NewRecorder()
	gw.ServeHTTP(basicRec, basicReq)
	if basicRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for compatible Basic Auth on /api/pelorus/desktop, got %d", basicRec.Code)
	}

	// Wrong Basic Auth rejected with 401.
	badBasicReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/pelorus/desktop", nil)
	badBasicReq.SetBasicAuth("agentuser", "wrong_pw")
	badBasicRec := httptest.NewRecorder()
	gw.ServeHTTP(badBasicRec, badBasicReq)
	if badBasicRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong Basic Auth on /api/pelorus/desktop, got %d", badBasicRec.Code)
	}

	// 4. Session Cookie succeeds on /api/pelorus/desktop.
	sessReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/pelorus/desktop", nil)
	sessReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: validSession})
	sessRec := httptest.NewRecorder()
	gw.ServeHTTP(sessRec, sessReq)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for Session Cookie on /api/pelorus/desktop, got %d", sessRec.Code)
	}

	// 5. Scope isolation: PELORUS_API_TOKEN and Basic Auth MUST NOT access non-/api/pelorus/* routes.
	forbiddenPaths := []string{
		"/",
		"/pelorus/",
		"/api/ws",
		"/api/websockets",
		"/api/files/download",
		"/api/pelorus-evil",
	}
	for _, p := range forbiddenPaths {
		reqBearer := httptest.NewRequest(http.MethodGet, "http://localhost:3000"+p, nil)
		reqBearer.Header.Set("Authorization", "Bearer "+cfg.PelorusAPIToken)
		recBearer := httptest.NewRecorder()
		gw.ServeHTTP(recBearer, reqBearer)
		if recBearer.Code != http.StatusUnauthorized {
			t.Fatalf("PELORUS_API_TOKEN must be rejected (401) on %s, got %d", p, recBearer.Code)
		}

		reqBasic := httptest.NewRequest(http.MethodGet, "http://localhost:3000"+p, nil)
		reqBasic.SetBasicAuth("agentuser", "agent_basic_pw")
		recBasic := httptest.NewRecorder()
		gw.ServeHTTP(recBasic, reqBasic)
		if recBasic.Code != http.StatusUnauthorized {
			t.Fatalf("Basic Auth must be rejected (401) on %s, got %d", p, recBasic.Code)
		}
	}

	// 6. Path traversal out of /api/pelorus/* must be rejected with 400.
	for _, p := range []string{"/api/pelorus/../files/secret", "/api/pelorus/%2e%2e/ws"} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:3000"+p, nil)
		req.Header.Set("Authorization", "Bearer "+cfg.PelorusAPIToken)
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for path traversal %s, got %d", p, rec.Code)
		}
	}

	// 7. /api/health is accessible without any credentials.
	healthReq := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/health", nil)
	healthRec := httptest.NewRecorder()
	gw.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Body.String(), `"ok"`) {
		t.Fatalf("expected unauthenticated /api/health -> 200 ok, got %d %q", healthRec.Code, healthRec.Body.String())
	}
}

func TestSubfolderEndToEndLogoutAndNextSanitization(t *testing.T) {
	t.Parallel()

	feishuState := &mockFeishuState{
		expectedClientID: "cli_sub",
		expectedSecret:   "sub_secret",
		authCode:         "sub_code",
		accessToken:      "sub_access_token",
		userInfo:         FeishuUserInfo{OpenID: "ou_sub_user", Name: "Sub User"},
	}
	feishuSrv := newMockFeishuServer(feishuState)
	defer feishuSrv.Close()

	upstreamCap := &mockUpstreamCapture{}
	upstreamSrv := newMockSelkiesUpstream(upstreamCap)
	defer upstreamSrv.Close()

	cfg := &Config{
		FeishuAppID:        feishuState.expectedClientID,
		FeishuAppSecret:    feishuState.expectedSecret,
		AllowedOpenIDs:     map[string]struct{}{"ou_sub_user": {}},
		FeishuOAuthBaseURL: feishuSrv.URL,
		FeishuAPIBaseURL:   feishuSrv.URL,
		FeishuTokenURL:     feishuSrv.URL + "/open-apis/authen/v2/oauth/token",
		PublicBaseURL:      "https://portal.example.com",
		SessionSecret:      []byte("subfolder_session_secret_32bytes"),
		SessionTTL:         time.Hour,
		PelorusAPIToken:    "sub_pelorus_token",
		Username:           "abc",
		InternalUser:       "abc",
		InternalPassword:   "sub_internal_pw",
		UpstreamURL:        upstreamSrv.URL,
		Prefix:             "/desk",
		UITitle:            "WeChat-Selkies",
	}

	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}

	// Out-of-prefix request returns 404.
	outsideRec := httptest.NewRecorder()
	gw.ServeHTTP(outsideRec, httptest.NewRequest(http.MethodGet, "http://portal.example.com/", nil))
	if outsideRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 outside prefix /desk, got %d", outsideRec.Code)
	}

	// /desk/api/health unauthenticated succeeds.
	healthRec := httptest.NewRecorder()
	gw.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "http://portal.example.com/desk/api/health", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /desk/api/health, got %d", healthRec.Code)
	}

	// /desk/api/pelorus/desktop with Bearer token succeeds.
	pelorusReq := httptest.NewRequest(http.MethodGet, "http://portal.example.com/desk/api/pelorus/desktop", nil)
	pelorusReq.Header.Set("Authorization", "Bearer sub_pelorus_token")
	pelorusRec := httptest.NewRecorder()
	gw.ServeHTTP(pelorusRec, pelorusReq)
	if pelorusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /desk/api/pelorus/desktop, got %d", pelorusRec.Code)
	}

	// Browser navigation to /desk/ redirects to /desk/auth/login?next=%2Fdesk%2F.
	navReq := httptest.NewRequest(http.MethodGet, "http://portal.example.com/desk/", nil)
	navReq.Header.Set("Accept", "text/html")
	navRec := httptest.NewRecorder()
	gw.ServeHTTP(navRec, navReq)
	if navRec.Code != http.StatusFound || navRec.Header().Get("Location") != "/desk/auth/login?next=%2Fdesk%2F" {
		t.Fatalf("unexpected redirect for /desk/: code=%d loc=%q", navRec.Code, navRec.Header().Get("Location"))
	}

	// Start Feishu login under /desk with an open-redirect attempt in `next`.
	loginReq := httptest.NewRequest(http.MethodGet, "http://portal.example.com/desk/auth/feishu/login?next=https://evil.example/steal", nil)
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginRec := httptest.NewRecorder()
	gw.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /desk/auth/feishu/login, got %d", loginRec.Code)
	}
	oauthCookie := findCookie(loginRec.Result().Cookies(), OAuthCookieName)
	if oauthCookie == nil || oauthCookie.Path != "/desk/" {
		t.Fatalf("expected oauth cookie with Path=/desk/, got %+v", oauthCookie)
	}
	loc, _ := url.Parse(loginRec.Header().Get("Location"))
	if loc.Query().Get("redirect_uri") != "https://portal.example.com/desk/auth/feishu/callback" {
		t.Fatalf("unexpected subfolder redirect_uri: %q", loc.Query().Get("redirect_uri"))
	}
	feishuState.mu.Lock()
	feishuState.savedChallenge = loc.Query().Get("code_challenge")
	feishuState.savedRedirectURI = loc.Query().Get("redirect_uri")
	feishuState.mu.Unlock()

	// Complete callback under /desk -> open redirect neutralized to /desk/.
	cbReq := httptest.NewRequest(http.MethodGet, "http://portal.example.com/desk/auth/feishu/callback?code=sub_code&state="+url.QueryEscape(loc.Query().Get("state")), nil)
	cbReq.Header.Set("X-Forwarded-Proto", "https")
	cbReq.AddCookie(oauthCookie)
	cbRec := httptest.NewRecorder()
	gw.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/desk/" {
		t.Fatalf("expected sanitized redirect to /desk/, got %d loc=%q", cbRec.Code, cbRec.Header().Get("Location"))
	}
	sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName)
	if sessCookie == nil || sessCookie.Path != "/desk/" {
		t.Fatalf("expected session cookie with Path=/desk/, got %+v", sessCookie)
	}

	// Logout (both POST and GET) clears cookie with Path=/desk/ and redirects to /desk/auth/login.
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		logoutReq := httptest.NewRequest(method, "http://portal.example.com/desk/auth/logout", nil)
		logoutReq.Header.Set("X-Forwarded-Proto", "https")
		logoutReq.AddCookie(sessCookie)
		logoutRec := httptest.NewRecorder()
		gw.ServeHTTP(logoutRec, logoutReq)
		if logoutRec.Code != http.StatusFound || logoutRec.Header().Get("Location") != "/desk/auth/login" {
			t.Fatalf("%s /desk/auth/logout: unexpected status=%d loc=%q", method, logoutRec.Code, logoutRec.Header().Get("Location"))
		}
		cleared := findCookie(logoutRec.Result().Cookies(), SessionCookieName)
		if cleared == nil || cleared.MaxAge >= 0 || cleared.Path != "/desk/" || !cleared.Secure {
			t.Fatalf("%s /desk/auth/logout: expected cleared Secure session cookie on /desk/, got %+v", method, cleared)
		}
	}
}

func TestSanitizeNextOpenRedirectMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw    string
		prefix string
		want   string
	}{
		{"", "", "/"},
		{"/pelorus/?tab=1", "", "/pelorus/?tab=1"},
		{"https://evil.com", "", "/"},
		{"http://evil.com/path", "", "/"},
		{"//evil.com/path", "", "/"},
		{`/\evil.com`, "", "/"},
		{"/good\r\nSet-Cookie: a=b", "", "/"},
		{"/auth/logout", "", "/"},
		{"/auth/feishu/callback", "", "/"},
		{"/../etc/passwd", "", "/"},
		{"/desk", "/desk", "/desk/"},
		{"/desk/pelorus/", "/desk", "/desk/pelorus/"},
		{"/other/path", "/desk", "/desk/"},
		{"/desk/auth/logout", "/desk", "/desk/"},
		{"//evil.com/desk/", "/desk", "/desk/"},
	}
	for _, tc := range cases {
		if got := SanitizeNext(tc.raw, tc.prefix); got != tc.want {
			t.Errorf("SanitizeNext(%q, %q) = %q, want %q", tc.raw, tc.prefix, got, tc.want)
		}
	}
}

func TestDualListenerHTTPSAndZeroSensitiveLogs(t *testing.T) {
	t.Parallel()

	upstreamSrv := newMockSelkiesUpstream(&mockUpstreamCapture{})
	defer upstreamSrv.Close()

	// Find two free ephemeral ports.
	freePort := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port
	}
	httpPort := freePort()
	httpsPort := freePort()

	tmp := t.TempDir()
	cfg := &Config{
		FeishuAppID:        "cli_dual",
		FeishuAppSecret:    "DUAL_APP_SECRET_SENSITIVE",
		AllowedOpenIDs:     map[string]struct{}{"ou_dual": {}},
		FeishuOAuthBaseURL: "https://accounts.feishu.cn",
		FeishuAPIBaseURL:   "https://open.feishu.cn",
		FeishuTokenURL:     "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("DUAL_SESSION_SECRET_SENSITIVE_32"),
		SessionTTL:         time.Hour,
		PelorusAPIToken:    "DUAL_PELORUS_TOKEN_SENSITIVE",
		Username:           "abc",
		UserPassword:       "DUAL_USER_PASSWORD_SENSITIVE",
		InternalUser:       "abc",
		InternalPassword:   "DUAL_INTERNAL_PASSWORD_SENSITIVE",
		UpstreamURL:        upstreamSrv.URL,
		HTTPPort:           httpPort,
		HTTPSPort:          httpsPort,
		StateHome:          tmp,
		RuntimeDir:         tmp,
	}

	var logBuf bytes.Buffer
	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(&logBuf, "", 0)})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- gw.ListenAndServe(ctx)
	}()

	httpsClient := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Wait for both HTTP and HTTPS listeners to answer /api/health.
	deadline := time.Now().Add(5 * time.Second)
	for {
		r1, err1 := httpsClient.Get("http://127.0.0.1:" + strconv.Itoa(httpPort) + "/api/health")
		r2, err2 := httpsClient.Get("https://127.0.0.1:" + strconv.Itoa(httpsPort) + "/api/health")
		if err1 == nil {
			_ = r1.Body.Close()
		}
		if err2 == nil {
			_ = r2.Body.Close()
		}
		if err1 == nil && err2 == nil && r1.StatusCode == http.StatusOK && r2.StatusCode == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("listeners did not become ready: err1=%v err2=%v", err1, err2)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Verify direct HTTPS sets Secure cookie on /auth/feishu/login.
	resp, err := httpsClient.Get("https://127.0.0.1:" + strconv.Itoa(httpsPort) + "/auth/feishu/login")
	if err != nil {
		cancel()
		t.Fatalf("HTTPS /auth/feishu/login failed: %v", err)
	}
	_ = resp.Body.Close()
	c := findCookie(resp.Cookies(), OAuthCookieName)
	if c == nil || !c.Secure {
		cancel()
		t.Fatalf("expected Secure oauth cookie over direct HTTPS, got %+v", c)
	}

	cancel()
	if err := <-doneCh; err != nil {
		t.Fatalf("ListenAndServe returned error on graceful shutdown: %v", err)
	}

	// Verify zero sensitive values leaked into logs.
	logs := logBuf.String()
	for _, secret := range []string{
		cfg.FeishuAppSecret,
		string(cfg.SessionSecret),
		cfg.PelorusAPIToken,
		cfg.UserPassword,
		cfg.InternalPassword,
		c.Value,
	} {
		if strings.Contains(logs, secret) {
			t.Fatalf("sensitive value %q leaked into gateway logs: %s", secret, logs)
		}
	}
}

func TestConcurrentCallbackStateAtomicityAndRedirectURIPrecedence(t *testing.T) {
	t.Parallel()

	feishuState := &mockFeishuState{
		expectedClientID: "cli_race",
		expectedSecret:   "race_secret",
		authCode:         "race_code",
		accessToken:      "race_token",
		userInfo:         FeishuUserInfo{OpenID: "ou_race"},
	}
	feishuSrv := newMockFeishuServer(feishuState)
	defer feishuSrv.Close()

	upstreamSrv := newMockSelkiesUpstream(&mockUpstreamCapture{})
	defer upstreamSrv.Close()

	cfg := &Config{
		FeishuAppID:        feishuState.expectedClientID,
		FeishuAppSecret:    feishuState.expectedSecret,
		AllowedOpenIDs:     map[string]struct{}{"ou_race": {}},
		RedirectURI:        "https://custom-callback.example.com/auth/feishu/callback",
		PublicBaseURL:      "https://ignored-when-redirect-uri-set.example.com",
		FeishuOAuthBaseURL: feishuSrv.URL,
		FeishuAPIBaseURL:   feishuSrv.URL,
		FeishuTokenURL:     feishuSrv.URL + "/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("race_session_secret_32bytes_1234"),
		SessionTTL:         time.Hour,
		Username:           "abc",
		UpstreamURL:        upstreamSrv.URL,
	}

	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}

	loginRec := httptest.NewRecorder()
	gw.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "http://localhost:3000/auth/feishu/login", nil))
	oauthCookie := findCookie(loginRec.Result().Cookies(), OAuthCookieName)
	loc, _ := url.Parse(loginRec.Header().Get("Location"))
	if got := loc.Query().Get("redirect_uri"); got != cfg.RedirectURI {
		t.Fatalf("expected explicit FEISHU_REDIRECT_URI %q to win, got %q", cfg.RedirectURI, got)
	}

	feishuState.mu.Lock()
	feishuState.savedChallenge = loc.Query().Get("code_challenge")
	feishuState.savedRedirectURI = cfg.RedirectURI
	feishuState.mu.Unlock()

	// Fire 8 concurrent callback requests with the same valid state & cookie:
	// strictly 1 must succeed (302) and 7 must be rejected (400).
	const workers = 8
	codes := make([]int, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	cbURL := "http://localhost:3000/auth/feishu/callback?code=race_code&state=" + url.QueryEscape(loc.Query().Get("state"))
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodGet, cbURL, nil)
			req.AddCookie(oauthCookie)
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)
			codes[i] = rec.Code
		}()
	}
	close(start)
	wg.Wait()

	var okCount, badCount int
	for _, c := range codes {
		switch c {
		case http.StatusFound:
			okCount++
		case http.StatusBadRequest:
			badCount++
		default:
			t.Fatalf("unexpected concurrent callback status: %d", c)
		}
	}
	if okCount != 1 || badCount != workers-1 {
		t.Fatalf("expected strictly 1 success and %d rejections, got ok=%d bad=%d", workers-1, okCount, badCount)
	}
}

func TestUpstreamErrorLogNeverLeaksSecretsOrQuery(t *testing.T) {
	t.Parallel()

	// Point upstream at a closed port to force a proxy error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	cfg := &Config{
		FeishuAppID:        "cli_err",
		FeishuAppSecret:    "PROXY_ERR_APP_SECRET",
		AllowedOpenIDs:     map[string]struct{}{"ou_1": {}},
		FeishuOAuthBaseURL: "https://accounts.feishu.cn",
		FeishuAPIBaseURL:   "https://open.feishu.cn",
		FeishuTokenURL:     "https://open.feishu.cn/open-apis/authen/v2/oauth/token",
		SessionSecret:      []byte("PROXY_ERR_SESSION_SECRET_32BYTES"),
		SessionTTL:         time.Hour,
		PelorusAPIToken:    "PROXY_ERR_PELORUS_TOKEN",
		Username:           "abc",
		InternalUser:       "abc",
		InternalPassword:   "PROXY_ERR_INTERNAL_PASSWORD",
		UpstreamURL:        "http://" + closedAddr,
	}

	var logBuf bytes.Buffer
	gw, err := NewServer(cfg, &ServerOptions{Logger: log.New(&logBuf, "", 0)})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://localhost:3000/api/pelorus/desktop?secret_param=QUERY_SECRET_SHOULD_NOT_LOG", nil)
	req.Header.Set("Authorization", "Bearer PROXY_ERR_PELORUS_TOKEN")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on dead upstream, got %d", rec.Code)
	}
	logs := logBuf.String()
	for _, s := range []string{
		"PROXY_ERR_PELORUS_TOKEN",
		"PROXY_ERR_INTERNAL_PASSWORD",
		"QUERY_SECRET_SHOULD_NOT_LOG",
	} {
		if strings.Contains(logs, s) {
			t.Fatalf("sensitive string %q leaked into proxy error log: %s", s, logs)
		}
	}
}

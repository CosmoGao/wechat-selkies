package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Server implements the Feishu OAuth 2.0 + Pelorus authentication gateway and reverse proxy.
type Server struct {
	cfg         *Config
	signer      *CookieSigner
	states      *StateStore
	rateLimiter *PasswordRateLimiter
	feishu      *FeishuClient
	proxy       *httputil.ReverseProxy
	tlsReloader *CertReloader
	logger      *log.Logger
	now         func() time.Time
}

// ServerOptions allows tests to inject deterministic clocks, HTTP clients, and loggers.
type ServerOptions struct {
	Logger      *log.Logger
	Now         func() time.Time
	HTTPClient  *http.Client
	RateLimiter *PasswordRateLimiter
	TLSReloader *CertReloader
}

func NewServer(cfg *Config, opts *ServerOptions) (*Server, error) {
	if cfg == nil {
		return nil, errors.New("nil config")
	}
	var (
		logger      *log.Logger
		now         func() time.Time
		httpClient  *http.Client
		rateLimiter *PasswordRateLimiter
		tlsReloader *CertReloader
	)
	if opts != nil {
		logger = opts.Logger
		now = opts.Now
		httpClient = opts.HTTPClient
		rateLimiter = opts.RateLimiter
		tlsReloader = opts.TLSReloader
	}
	if logger == nil {
		logger = log.Default()
	}
	if now == nil {
		now = time.Now
	}
	if rateLimiter == nil {
		rateLimiter = NewPasswordRateLimiter(defaultRateLimitAttempts, defaultRateLimitWindow, now)
	}

	proxy, err := NewReverseProxy(cfg, logger)
	if err != nil {
		return nil, err
	}

	return &Server{
		cfg:         cfg,
		signer:      NewCookieSigner(cfg.SessionSecret, now),
		states:      NewStateStore(now),
		rateLimiter: rateLimiter,
		feishu:      NewFeishuClient(cfg, httpClient),
		proxy:       proxy,
		tlsReloader: tlsReloader,
		logger:      logger,
		now:         now,
	}, nil
}

// ListenAndServe starts the configured external HTTP and/or HTTPS listeners and blocks until
// ctx is canceled or a listener fails.
func (s *Server) ListenAndServe(ctx context.Context) error {
	var tlsCfg *tls.Config
	if s.cfg.NeedsTLS() {
		reloader := s.tlsReloader
		if reloader == nil {
			var err error
			reloader, err = ResolveOrCreateTLS(s.cfg, s.logger)
			if err != nil {
				return err
			}
			s.tlsReloader = reloader
		}
		tlsCfg = reloader.TLSConfig()
		certPath, _ := reloader.CertPaths()
		s.logger.Printf("auth-gateway: TLS enabled using certificate %s", certPath)
	}

	type listenerSpec struct {
		name   string
		addr   string
		useTLS bool
	}
	var specs []listenerSpec
	if s.cfg.HTTPPort > 0 {
		name := "http"
		if s.cfg.EnableHTTPS {
			name = "https-primary"
		}
		specs = append(specs, listenerSpec{
			name:   name,
			addr:   fmt.Sprintf(":%d", s.cfg.HTTPPort),
			useTLS: s.cfg.EnableHTTPS,
		})
	}
	if s.cfg.HTTPSPort > 0 {
		specs = append(specs, listenerSpec{
			name:   "https",
			addr:   fmt.Sprintf(":%d", s.cfg.HTTPSPort),
			useTLS: true,
		})
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	servers := make([]*http.Server, 0, len(specs))
	listeners := make([]net.Listener, 0, len(specs))

	// Bind all listeners upfront so port conflicts fail fast before serving.
	for _, spec := range specs {
		ln, err := net.Listen("tcp", spec.addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return fmt.Errorf("failed to listen on %s (%s): %w", spec.addr, spec.name, err)
		}
		srv := &http.Server{
			Handler:           s,
			ReadHeaderTimeout: 15 * time.Second,
			IdleTimeout:       120 * time.Second,
			ErrorLog:          s.logger,
		}
		if spec.useTLS {
			srv.TLSConfig = tlsCfg.Clone()
		}
		listeners = append(listeners, ln)
		servers = append(servers, srv)
		s.logger.Printf("auth-gateway: listening (%s) on %s", spec.name, spec.addr)
	}

	errCh := make(chan error, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		spec := specs[i]
		ln := listeners[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if spec.useTLS {
				err = srv.ServeTLS(ln, "", "")
			} else {
				err = srv.Serve(ln)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("%s listener error: %w", spec.name, err)
				cancel()
			}
		}()
	}

	<-runCtx.Done()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	for _, srv := range servers {
		_ = srv.Shutdown(shutdownCtx)
	}
	wg.Wait()

	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

// ServeHTTP enforces route-level authentication and proxies authorized traffic to Selkies.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if hasPathTraversal(r.URL) {
		setNoStoreHeaders(w)
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	cleanPath := path.Clean(r.URL.Path)
	if !strings.HasPrefix(cleanPath, "/") {
		cleanPath = "/" + cleanPath
	}

	relPath, ok := s.stripPrefix(cleanPath)
	if !ok {
		setNoStoreHeaders(w)
		http.NotFound(w, r)
		return
	}

	// 1. Unauthenticated health check proxied directly to internal Selkies.
	if relPath == "/api/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		s.proxy.ServeHTTP(w, r)
		return
	}

	// 2. Authentication endpoints.
	switch relPath {
	case "/auth/login":
		s.handleLoginPage(w, r)
		return
	case "/auth/feishu/login":
		s.handleFeishuLogin(w, r)
		return
	case "/auth/feishu/callback":
		s.handleFeishuCallback(w, r)
		return
	case "/auth/password":
		s.handlePasswordLogin(w, r)
		return
	case "/auth/logout":
		s.handleLogout(w, r)
		return
	}

	// 3. Pelorus API routes: accept session cookie, Bearer PELORUS_API_TOKEN, or user Basic Auth.
	if isPelorusAPIPath(relPath) {
		if s.hasValidSession(r) || s.hasValidPelorusToken(r) || s.hasValidUserBasicAuth(r) {
			s.proxy.ServeHTTP(w, r)
			return
		}
		writeJSONUnauthorized(w)
		return
	}

	// 4. All other HTTP and WebSocket routes: strictly require a valid session cookie.
	if s.hasValidSession(r) {
		s.proxy.ServeHTTP(w, r)
		return
	}

	if isBrowserNavigation(r, relPath) {
		setNoStoreHeaders(w)
		next := SanitizeNext(r.URL.RequestURI(), s.cfg.Prefix)
		loginURL := s.cfg.Prefix + "/auth/login?next=" + url.QueryEscape(next)
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}

	writeJSONUnauthorized(w)
}

func (s *Server) stripPrefix(cleanPath string) (string, bool) {
	if s.cfg.Prefix == "" {
		return cleanPath, true
	}
	if cleanPath == s.cfg.Prefix {
		return "/", true
	}
	if strings.HasPrefix(cleanPath, s.cfg.Prefix+"/") {
		return cleanPath[len(s.cfg.Prefix):], true
	}
	return "", false
}

func isPelorusAPIPath(relPath string) bool {
	return relPath == "/api/pelorus" || strings.HasPrefix(relPath, "/api/pelorus/")
}

func hasPathTraversal(u *url.URL) bool {
	if u == nil {
		return true
	}
	if strings.ContainsRune(u.Path, '\\') || hasDotDotSegment(u.Path) {
		return true
	}
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2e%2e") || strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") {
		return true
	}
	return false
}

func (s *Server) hasValidSession(r *http.Request) bool {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	_, err = s.signer.VerifySession(cookie.Value)
	return err == nil
}

func (s *Server) hasValidPelorusToken(r *http.Request) bool {
	if s.cfg.PelorusAPIToken == "" {
		return false
	}
	token, ok := parseBearerAuth(r.Header.Get("Authorization"))
	if !ok {
		return false
	}
	return constantTimeEquals(token, s.cfg.PelorusAPIToken)
}

func (s *Server) hasValidUserBasicAuth(r *http.Request) bool {
	if s.cfg.UserPassword == "" {
		return false
	}
	username, password, ok := parseBasicAuth(r.Header.Get("Authorization"))
	if !ok {
		return false
	}
	userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(s.cfg.Username))
	passMatch := subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.UserPassword))
	return (userMatch & passMatch) == 1
}

func parseBearerAuth(header string) (string, bool) {
	if len(header) < len("Bearer ") {
		return "", false
	}
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

func parseBasicAuth(header string) (string, string, bool) {
	scheme, encoded, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", "", false
	}
	user, pass, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return "", "", false
	}
	return user, pass, true
}

func isBrowserNavigation(r *http.Request, relPath string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if isWebSocketUpgrade(r) {
		return false
	}
	if relPath == "/api" || strings.HasPrefix(relPath, "/api/") {
		return false
	}
	if strings.EqualFold(r.Header.Get("X-Requested-With"), "XMLHttpRequest") {
		return false
	}
	if mode := strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")); mode != "" && !strings.EqualFold(mode, "navigate") {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html")
}

func isWebSocketUpgrade(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return true
	}
	for _, connVal := range r.Header.Values("Connection") {
		for _, part := range strings.Split(connVal, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	setAuthPageHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	next := SanitizeNext(r.URL.Query().Get("next"), s.cfg.Prefix)
	errCode := r.URL.Query().Get("error")
	if errCode == "" && s.hasValidSession(r) {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}

	s.renderLoginPage(w, r, http.StatusOK, next, loginErrorMessage(errCode))
}

func (s *Server) handleFeishuLogin(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	next := SanitizeNext(r.URL.Query().Get("next"), s.cfg.Prefix)
	redirectURI, err := s.resolveRedirectURI(r)
	if err != nil {
		s.logger.Printf("auth-gateway: cannot derive feishu redirect_uri: %v", err)
		http.Error(w, "无法确定回调地址，请检查 FEISHU_REDIRECT_URI 或 PUBLIC_BASE_URL 配置", http.StatusBadRequest)
		return
	}

	state, err := GenerateRandomToken(32)
	if err != nil {
		s.logger.Printf("auth-gateway: failed to generate oauth state: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	codeVerifier, err := GenerateRandomToken(32)
	if err != nil {
		s.logger.Printf("auth-gateway: failed to generate PKCE verifier: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	codeChallenge := PKCEChallengeS256(codeVerifier)

	exp := s.now().Add(oauthTransactionTTL)
	cookieVal, err := s.signer.SignOAuth(OAuthPayload{
		State:        state,
		CodeVerifier: codeVerifier,
		RedirectURI:  redirectURI,
		Next:         next,
		ExpiresAt:    exp.Unix(),
	})
	if err != nil {
		s.logger.Printf("auth-gateway: failed to sign oauth cookie: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	s.states.Register(state, oauthTransactionTTL)
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthCookieName,
		Value:    cookieVal,
		Path:     s.cfg.CookiePath(),
		MaxAge:   int(oauthTransactionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	})

	authURL := s.feishu.BuildAuthorizeURL(redirectURI, state, codeChallenge)
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleFeishuCallback(w http.ResponseWriter, r *http.Request) {
	setAuthPageHeaders(w)
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// Always clear the temporary OAuth cookie regardless of callback outcome.
	http.SetCookie(w, s.clearCookie(OAuthCookieName, r))

	q := r.URL.Query()
	if feishuErr := strings.TrimSpace(q.Get("error")); feishuErr != "" {
		s.logger.Printf("auth-gateway: feishu authorization callback returned error=%q", sanitizeErrorCode(feishuErr))
		s.renderStatusPage(w, http.StatusForbidden, "飞书授权已取消或被拒绝", "飞书登录未完成，请重新尝试登录。")
		return
	}

	oauthCookie, err := r.Cookie(OAuthCookieName)
	if err != nil || oauthCookie.Value == "" {
		s.renderStatusPage(w, http.StatusBadRequest, "登录状态无效", "缺少 OAuth 状态 Cookie，请重新发起飞书登录。")
		return
	}

	oauthPayload, err := s.signer.VerifyOAuth(oauthCookie.Value)
	if err != nil {
		s.renderStatusPage(w, http.StatusBadRequest, "登录状态无效或已过期", "OAuth 状态校验失败，请重新发起飞书登录。")
		return
	}

	queryState := q.Get("state")
	if queryState == "" || !constantTimeEquals(queryState, oauthPayload.State) {
		s.renderStatusPage(w, http.StatusBadRequest, "登录状态校验失败", "OAuth state 不匹配，请求已被拒绝。")
		return
	}

	if !s.states.Consume(queryState) {
		s.renderStatusPage(w, http.StatusBadRequest, "登录状态已失效", "OAuth state 已被使用或已过期，请重新登录。")
		return
	}

	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		s.renderStatusPage(w, http.StatusBadRequest, "缺少授权码", "飞书回调缺少 code 参数，请重新登录。")
		return
	}

	accessToken, err := s.feishu.ExchangeCode(r.Context(), code, oauthPayload.RedirectURI, oauthPayload.CodeVerifier)
	if err != nil {
		s.logger.Printf("auth-gateway: %v", err)
		s.renderStatusPage(w, http.StatusBadGateway, "飞书登录失败", "无法完成飞书凭据交换，请稍后重试或检查网关配置。")
		return
	}

	userInfo, err := s.feishu.FetchUserInfo(r.Context(), accessToken)
	if err != nil {
		s.logger.Printf("auth-gateway: %v", err)
		s.renderStatusPage(w, http.StatusBadGateway, "获取飞书用户信息失败", "无法获取飞书账号信息，请稍后重试。")
		return
	}

	if !IsUserAllowed(s.cfg, userInfo) {
		s.logger.Printf("auth-gateway: feishu login denied by allowlist")
		s.renderStatusPage(w, http.StatusForbidden, "无访问权限", "当前飞书账号不在允许访问的白名单中，无法进入桌面。")
		return
	}

	sub := firstNonEmpty(userInfo.OpenID, userInfo.UnionID, userInfo.Email, userInfo.EnterpriseEmail, "feishu-user")
	if err := s.issueSessionCookie(w, r, SessionPayload{
		Sub:        sub,
		AuthMethod: "feishu",
		Name:       userInfo.Name,
		IssuedAt:   s.now().Unix(),
		ExpiresAt:  s.now().Add(s.cfg.SessionTTL).Unix(),
	}); err != nil {
		s.logger.Printf("auth-gateway: failed to issue session cookie: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	next := SanitizeNext(oauthPayload.Next, s.cfg.Prefix)
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	setAuthPageHeaders(w)
	if !s.cfg.AllowPasswordFallback {
		writeJSONError(w, http.StatusForbidden, "password_fallback_disabled")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.isSameOriginPost(r) {
		writeJSONError(w, http.StatusForbidden, "cross_origin_forbidden")
		return
	}

	clientIP := extractClientIP(r)
	if allowed, retryAfter := s.rateLimiter.Allow(clientIP); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		if wantsHTML(r) {
			s.renderLoginPage(w, r, http.StatusTooManyRequests, s.cfg.Prefix+"/", "尝试次数过多，请稍后再试。")
			return
		}
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var username, password, rawNext string
	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "application/json") {
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Next     string `json:"next"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		username, password, rawNext = body.Username, body.Password, body.Next
	} else {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		username = r.PostFormValue("username")
		password = r.PostFormValue("password")
		rawNext = r.PostFormValue("next")
	}

	next := SanitizeNext(rawNext, s.cfg.Prefix)
	userMatch := subtle.ConstantTimeCompare([]byte(username), []byte(s.cfg.Username))
	passMatch := subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.UserPassword))
	if s.cfg.UserPassword == "" || (userMatch&passMatch) != 1 {
		s.rateLimiter.RecordFailure(clientIP)
		s.logger.Printf("auth-gateway: password login failed ip=%s", clientIP)
		if wantsHTML(r) {
			s.renderLoginPage(w, r, http.StatusUnauthorized, next, "用户名或密码错误。")
			return
		}
		writeJSONError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}

	s.rateLimiter.Reset(clientIP)
	if err := s.issueSessionCookie(w, r, SessionPayload{
		Sub:        s.cfg.Username,
		AuthMethod: "password",
		Name:       s.cfg.Username,
		IssuedAt:   s.now().Unix(),
		ExpiresAt:  s.now().Add(s.cfg.SessionTTL).Unix(),
	}); err != nil {
		s.logger.Printf("auth-gateway: failed to issue password session cookie: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	http.SetCookie(w, s.clearCookie(SessionCookieName, r))
	http.SetCookie(w, s.clearCookie(OAuthCookieName, r))
	http.Redirect(w, r, s.cfg.Prefix+"/auth/login", http.StatusFound)
}

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request, payload SessionPayload) error {
	val, err := s.signer.SignSession(payload)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    val,
		Path:     s.cfg.CookiePath(),
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	})
	return nil
}

func (s *Server) clearCookie(name string, r *http.Request) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     s.cfg.CookiePath(),
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
	}
}

func (s *Server) resolveRedirectURI(r *http.Request) (string, error) {
	if s.cfg.RedirectURI != "" {
		return s.cfg.RedirectURI, nil
	}
	if s.cfg.PublicBaseURL != "" {
		return s.cfg.PublicBaseURL + s.cfg.Prefix + "/auth/feishu/callback", nil
	}

	scheme := validForwardedProto(r.Header.Get("X-Forwarded-Proto"))
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}

	host := validForwardedHost(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		if !isSafeHostHeader(r.Host) {
			return "", errors.New("missing or invalid Host header")
		}
		host = r.Host
	}
	return scheme + "://" + host + s.cfg.Prefix + "/auth/feishu/callback", nil
}

func (s *Server) isSameOriginPost(r *http.Request) bool {
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site != "" {
		if site != "same-origin" && site != "none" {
			return false
		}
	}

	allowedHosts := make(map[string]struct{})
	if isSafeHostHeader(r.Host) {
		allowedHosts[strings.ToLower(r.Host)] = struct{}{}
	}
	if fhost := validForwardedHost(r.Header.Get("X-Forwarded-Host")); fhost != "" {
		allowedHosts[strings.ToLower(fhost)] = struct{}{}
	}
	if s.cfg.PublicBaseURL != "" {
		if pu, err := url.Parse(s.cfg.PublicBaseURL); err == nil && pu.Host != "" {
			allowedHosts[strings.ToLower(pu.Host)] = struct{}{}
		}
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return false
		}
		if _, ok := allowedHosts[strings.ToLower(u.Host)]; !ok {
			return false
		}
		expectedScheme := "http"
		if isSecureRequest(r) {
			expectedScheme = "https"
		}
		if !strings.EqualFold(u.Scheme, expectedScheme) {
			// Also allow exact scheme+host match against configured PUBLIC_BASE_URL.
			if s.cfg.PublicBaseURL == "" || !strings.EqualFold(u.Scheme+"://"+u.Host, s.cfg.PublicBaseURL) {
				return false
			}
		}
		return true
	}

	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		u, err := url.Parse(referer)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return false
		}
		_, ok := allowedHosts[strings.ToLower(u.Host)]
		return ok
	}

	return true
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func setAuthPageHeaders(w http.ResponseWriter) {
	setNoStoreHeaders(w)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func writeJSONUnauthorized(w http.ResponseWriter) {
	writeJSONError(w, http.StatusUnauthorized, "unauthorized")
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	setNoStoreHeaders(w)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func wantsHTML(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func loginErrorMessage(code string) string {
	switch code {
	case "invalid_credentials":
		return "用户名或密码错误。"
	case "rate_limited":
		return "尝试次数过多，请稍后再试。"
	case "feishu_denied":
		return "飞书授权未完成，请重新登录。"
	case "oauth_failed":
		return "飞书登录校验失败，请重新登录。"
	default:
		return ""
	}
}

func sanitizeErrorCode(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
			if b.Len() >= 64 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

type loginPageData struct {
	Title                 string
	FeishuLoginURL        string
	PasswordPostURL       string
	Next                  string
	AllowPasswordFallback bool
	DefaultUsername       string
	ErrorMessage          string
}

type statusPageData struct {
	Title      string
	Heading    string
	Message    string
	LoginURL   string
	StatusCode int
}

var loginPageTmpl = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} - 登录</title>
<style>
  * { box-sizing: border-box; }
  body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Noto Sans CJK SC", sans-serif; background: #0f172a; color: #e2e8f0; min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px; }
  .card { width: 100%; max-width: 400px; background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 28px; box-shadow: 0 20px 40px rgba(0,0,0,0.35); }
  h1 { margin: 0 0 8px; font-size: 22px; font-weight: 600; color: #f8fafc; }
  .subtitle { margin: 0 0 22px; font-size: 14px; color: #94a3b8; }
  .alert { margin-bottom: 16px; padding: 10px 12px; border-radius: 8px; background: rgba(239, 68, 68, 0.14); border: 1px solid rgba(239, 68, 68, 0.35); color: #fecaca; font-size: 14px; }
  .btn-feishu { display: block; width: 100%; text-align: center; text-decoration: none; background: #3370ff; color: #ffffff; font-weight: 600; font-size: 15px; padding: 12px 16px; border-radius: 8px; transition: background 0.15s ease; }
  .btn-feishu:hover { background: #245bdb; }
  .divider { margin: 22px 0 16px; border-top: 1px solid #334155; padding-top: 16px; font-size: 13px; color: #94a3b8; }
  label { display: block; font-size: 13px; color: #cbd5e1; margin-bottom: 6px; }
  input[type="text"], input[type="password"] { width: 100%; padding: 10px 12px; margin-bottom: 14px; border-radius: 8px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; font-size: 14px; }
  .btn-secondary { width: 100%; padding: 10px 14px; border-radius: 8px; border: 1px solid #475569; background: #334155; color: #f8fafc; font-size: 14px; font-weight: 500; cursor: pointer; }
  .btn-secondary:hover { background: #475569; }
</style>
</head>
<body>
  <main class="card">
    <h1>{{.Title}}</h1>
    <p class="subtitle">请使用已授权的飞书账号登录桌面。</p>
    {{if .ErrorMessage}}<div class="alert">{{.ErrorMessage}}</div>{{end}}
    <a class="btn-feishu" href="{{.FeishuLoginURL}}">使用飞书登录</a>
    {{if .AllowPasswordFallback}}
    <div class="divider">应急密码登录</div>
    <form method="post" action="{{.PasswordPostURL}}">
      <input type="hidden" name="next" value="{{.Next}}">
      <label for="username">用户名</label>
      <input id="username" name="username" type="text" value="{{.DefaultUsername}}" autocomplete="username" required>
      <label for="password">密码</label>
      <input id="password" name="password" type="password" autocomplete="current-password" required>
      <button class="btn-secondary" type="submit">使用密码登录</button>
    </form>
    {{end}}
  </main>
</body>
</html>
`))

var statusPageTmpl = template.Must(template.New("status").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} - {{.Heading}}</title>
<style>
  * { box-sizing: border-box; }
  body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Noto Sans CJK SC", sans-serif; background: #0f172a; color: #e2e8f0; min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px; }
  .card { width: 100%; max-width: 420px; background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 28px; box-shadow: 0 20px 40px rgba(0,0,0,0.35); }
  h1 { margin: 0 0 10px; font-size: 20px; color: #f8fafc; }
  p { margin: 0 0 20px; font-size: 14px; line-height: 1.6; color: #cbd5e1; }
  a { display: inline-block; text-decoration: none; background: #3370ff; color: #ffffff; padding: 10px 16px; border-radius: 8px; font-size: 14px; font-weight: 500; }
  a:hover { background: #245bdb; }
</style>
</head>
<body>
  <main class="card">
    <h1>{{.Heading}}</h1>
    <p>{{.Message}}</p>
    <a href="{{.LoginURL}}">返回登录页</a>
  </main>
</body>
</html>
`))

func (s *Server) renderLoginPage(w http.ResponseWriter, r *http.Request, status int, next, errMsg string) {
	data := loginPageData{
		Title:                 s.cfg.UITitle,
		FeishuLoginURL:        s.cfg.Prefix + "/auth/feishu/login?next=" + url.QueryEscape(next),
		PasswordPostURL:       s.cfg.Prefix + "/auth/password",
		Next:                  next,
		AllowPasswordFallback: s.cfg.AllowPasswordFallback,
		DefaultUsername:       s.cfg.Username,
		ErrorMessage:          errMsg,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_ = loginPageTmpl.Execute(w, data)
}

func (s *Server) renderStatusPage(w http.ResponseWriter, status int, heading, message string) {
	data := statusPageData{
		Title:      s.cfg.UITitle,
		Heading:    heading,
		Message:    message,
		LoginURL:   s.cfg.Prefix + "/auth/login",
		StatusCode: status,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = statusPageTmpl.Execute(w, data)
}

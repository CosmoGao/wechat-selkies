package main

import (
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPPort       = 3000
	defaultHTTPSPort      = 3001
	defaultInternalPort   = 18080
	defaultSessionTTL     = 12 * time.Hour
	minSessionTTL         = 60 * time.Second
	defaultFeishuOAuthURL = "https://accounts.feishu.cn"
	defaultFeishuAPIURL   = "https://open.feishu.cn"
	defaultUsername       = "abc"
	defaultUITitle        = "WeChat-Selkies"
)

// Config holds all validated runtime configuration for wechat-auth-gateway.
// Secret fields must never be written to logs or error messages.
type Config struct {
	FeishuAppID     string
	FeishuAppSecret string

	AllowedOpenIDs  map[string]struct{}
	AllowedUnionIDs map[string]struct{}
	AllowedEmails   map[string]struct{}

	RedirectURI        string
	PublicBaseURL      string
	FeishuOAuthBaseURL string
	FeishuAPIBaseURL   string
	FeishuTokenURL     string
	FeishuOAuthScope   string

	AllowPasswordFallback bool
	Username              string
	UserPassword          string

	SessionSecret []byte
	SessionTTL    time.Duration

	PelorusAPIToken string

	HTTPPort    int
	EnableHTTPS bool
	HTTPSPort   int

	InternalPort     int
	InternalUser     string
	InternalPassword string
	UpstreamURL      string

	Prefix  string
	UITitle string

	HTTPSCert  string
	HTTPSKey   string
	HomeDir    string
	StateHome  string
	RuntimeDir string
}

// LoadConfig reads and strictly validates configuration from getenv.
// It fails closed on any missing required field, empty/wildcard allowlist,
// unreadable secret file, or port conflict.
func LoadConfig(getenv func(string) string) (*Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	var errs []error
	addErr := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	cfg := &Config{
		FeishuAppID:           strings.TrimSpace(getenv("FEISHU_APP_ID")),
		FeishuOAuthScope:      strings.TrimSpace(getenv("FEISHU_OAUTH_SCOPE")),
		AllowPasswordFallback: parseBool(getenv("FEISHU_ALLOW_PASSWORD_FALLBACK")),
		EnableHTTPS:           parseBool(getenv("SELKIES_ENABLE_HTTPS")),
		Username:              firstNonEmpty(getenv("CUSTOM_USER"), defaultUsername),
		UITitle:               firstNonEmpty(getenv("SELKIES_UI_TITLE"), getenv("TITLE"), defaultUITitle),
		HTTPSCert:             strings.TrimSpace(getenv("SELKIES_HTTPS_CERT")),
		HTTPSKey:              strings.TrimSpace(getenv("SELKIES_HTTPS_KEY")),
		HomeDir:               firstNonEmpty(getenv("HOME"), "/config"),
		RuntimeDir:            firstNonEmpty(getenv("XDG_RUNTIME_DIR"), "/tmp/runtime-ubuntu"),
	}
	cfg.StateHome = strings.TrimSpace(getenv("XDG_STATE_HOME"))
	if cfg.StateHome == "" {
		cfg.StateHome = filepath.Join(cfg.HomeDir, ".local", "state")
	}

	if cfg.FeishuAppID == "" {
		addErr(errors.New("FEISHU_APP_ID is required when FEISHU_AUTH_ENABLED=true"))
	}

	appSecret, err := readSecret(getenv, "FEISHU_APP_SECRET", "FEISHU_APP_SECRET_FILE")
	if err != nil {
		addErr(err)
	} else if appSecret == "" {
		addErr(errors.New("FEISHU_APP_SECRET or FEISHU_APP_SECRET_FILE is required when FEISHU_AUTH_ENABLED=true"))
	} else {
		cfg.FeishuAppSecret = appSecret
	}

	var allowListErr bool
	cfg.AllowedOpenIDs, err = parseAllowList("FEISHU_ALLOWED_OPEN_IDS", getenv("FEISHU_ALLOWED_OPEN_IDS"), false)
	if err != nil {
		allowListErr = true
		addErr(err)
	}
	cfg.AllowedUnionIDs, err = parseAllowList("FEISHU_ALLOWED_UNION_IDS", getenv("FEISHU_ALLOWED_UNION_IDS"), false)
	if err != nil {
		allowListErr = true
		addErr(err)
	}
	cfg.AllowedEmails, err = parseAllowList("FEISHU_ALLOWED_EMAILS", getenv("FEISHU_ALLOWED_EMAILS"), true)
	if err != nil {
		allowListErr = true
		addErr(err)
	}

	if !allowListErr && len(cfg.AllowedOpenIDs)+len(cfg.AllowedUnionIDs)+len(cfg.AllowedEmails) == 0 {
		addErr(errors.New("at least one non-empty allowlist entry must be set in FEISHU_ALLOWED_OPEN_IDS, FEISHU_ALLOWED_UNION_IDS, or FEISHU_ALLOWED_EMAILS"))
	}

	prefix, err := normalizePrefix(firstNonEmpty(getenv("SELKIES_SUBFOLDER"), getenv("SUBFOLDER")))
	if err != nil {
		addErr(err)
	} else {
		cfg.Prefix = prefix
	}

	if rawRedirect := strings.TrimSpace(getenv("FEISHU_REDIRECT_URI")); rawRedirect != "" {
		if err := validateHTTPURL(rawRedirect, "FEISHU_REDIRECT_URI", true); err != nil {
			addErr(err)
		} else {
			cfg.RedirectURI = rawRedirect
		}
	}

	if rawPublicBase := strings.TrimSpace(getenv("PUBLIC_BASE_URL")); rawPublicBase != "" {
		trimmed := strings.TrimRight(rawPublicBase, "/")
		if err := validateHTTPURL(trimmed, "PUBLIC_BASE_URL", false); err != nil {
			addErr(err)
		} else {
			cfg.PublicBaseURL = trimmed
		}
	}

	oauthBase := strings.TrimRight(firstNonEmpty(getenv("FEISHU_OAUTH_BASE_URL"), defaultFeishuOAuthURL), "/")
	if err := validateHTTPURL(oauthBase, "FEISHU_OAUTH_BASE_URL", false); err != nil {
		addErr(err)
	} else {
		cfg.FeishuOAuthBaseURL = oauthBase
	}

	apiBase := strings.TrimRight(firstNonEmpty(getenv("FEISHU_API_BASE_URL"), defaultFeishuAPIURL), "/")
	if err := validateHTTPURL(apiBase, "FEISHU_API_BASE_URL", false); err != nil {
		addErr(err)
	} else {
		cfg.FeishuAPIBaseURL = apiBase
	}

	tokenURL := strings.TrimSpace(getenv("FEISHU_TOKEN_URL"))
	if tokenURL == "" {
		tokenURL = cfg.FeishuAPIBaseURL + "/open-apis/authen/v2/oauth/token"
	}
	if err := validateHTTPURL(tokenURL, "FEISHU_TOKEN_URL", true); err != nil {
		addErr(err)
	} else {
		cfg.FeishuTokenURL = tokenURL
	}

	userPassword, err := readUserPassword(getenv)
	if err != nil {
		addErr(err)
	} else {
		cfg.UserPassword = userPassword
	}
	if cfg.AllowPasswordFallback && cfg.UserPassword == "" {
		addErr(errors.New("FEISHU_ALLOW_PASSWORD_FALLBACK=true requires a non-empty PASSWORD, SELKIES_BASIC_AUTH_PASSWORD, SELKIES_BASIC_AUTH_PASSWORD_FILE, or FILE__PASSWORD"))
	}

	sessionSecretStr, err := readSecret(getenv, "FEISHU_SESSION_SECRET", "FEISHU_SESSION_SECRET_FILE")
	if err != nil {
		addErr(err)
	} else if sessionSecretStr != "" {
		cfg.SessionSecret = []byte(sessionSecretStr)
	} else {
		buf := make([]byte, 32)
		if _, rerr := rand.Read(buf); rerr != nil {
			addErr(fmt.Errorf("failed to generate random session secret: %w", rerr))
		} else {
			cfg.SessionSecret = buf
		}
	}

	sessionTTL, err := parseDurationOrSeconds(getenv("FEISHU_SESSION_TTL"), defaultSessionTTL)
	if err != nil {
		addErr(fmt.Errorf("invalid FEISHU_SESSION_TTL: %w", err))
	} else if sessionTTL < minSessionTTL {
		addErr(fmt.Errorf("FEISHU_SESSION_TTL must be at least %s", minSessionTTL))
	} else {
		cfg.SessionTTL = sessionTTL
	}

	pelorusToken, err := readSecret(getenv, "PELORUS_API_TOKEN", "PELORUS_API_TOKEN_FILE")
	if err != nil {
		addErr(err)
	} else {
		cfg.PelorusAPIToken = pelorusToken
	}

	httpPort, err := parsePort(firstNonEmpty(getenv("SELKIES_PORT"), getenv("CUSTOM_PORT")), defaultHTTPPort, true, "SELKIES_PORT/CUSTOM_PORT")
	addErr(err)
	httpsPort, err := parsePort(firstNonEmpty(getenv("SELKIES_HTTPS_PORT"), getenv("CUSTOM_HTTPS_PORT")), defaultHTTPSPort, true, "SELKIES_HTTPS_PORT/CUSTOM_HTTPS_PORT")
	addErr(err)
	internalPort, err := parsePort(getenv("AUTH_GATEWAY_INTERNAL_PORT"), defaultInternalPort, false, "AUTH_GATEWAY_INTERNAL_PORT")
	addErr(err)

	cfg.HTTPPort = httpPort
	cfg.HTTPSPort = httpsPort
	cfg.InternalPort = internalPort

	if httpPort == 0 && httpsPort == 0 {
		addErr(errors.New("at least one external listener port (SELKIES_PORT or SELKIES_HTTPS_PORT) must be non-zero"))
	}
	if httpPort > 0 && httpsPort > 0 && httpPort == httpsPort {
		addErr(fmt.Errorf("external HTTP port (%d) and HTTPS port (%d) must not collide", httpPort, httpsPort))
	}
	if internalPort > 0 {
		if httpPort > 0 && internalPort == httpPort {
			addErr(fmt.Errorf("AUTH_GATEWAY_INTERNAL_PORT (%d) collides with external HTTP port", internalPort))
		}
		if httpsPort > 0 && internalPort == httpsPort {
			addErr(fmt.Errorf("AUTH_GATEWAY_INTERNAL_PORT (%d) collides with external HTTPS port", internalPort))
		}
	}

	cfg.InternalUser = firstNonEmpty(getenv("AUTH_GATEWAY_INTERNAL_USER"), cfg.Username)
	internalPassword, err := readSecret(getenv, "AUTH_GATEWAY_INTERNAL_PASSWORD", "AUTH_GATEWAY_INTERNAL_PASSWORD_FILE")
	if err != nil {
		addErr(err)
	} else {
		cfg.InternalPassword = internalPassword
	}
	cfg.UpstreamURL = fmt.Sprintf("http://127.0.0.1:%d", cfg.InternalPort)

	if (cfg.HTTPSCert == "") != (cfg.HTTPSKey == "") {
		addErr(errors.New("SELKIES_HTTPS_CERT and SELKIES_HTTPS_KEY must both be set or both be empty"))
	} else if cfg.HTTPSCert != "" && cfg.NeedsTLS() {
		if _, err := tls.LoadX509KeyPair(cfg.HTTPSCert, cfg.HTTPSKey); err != nil {
			addErr(fmt.Errorf("failed to load configured TLS certificate/key (%s, %s): %w", cfg.HTTPSCert, cfg.HTTPSKey, err))
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return cfg, nil
}

// NeedsTLS reports whether any configured external listener serves TLS.
func (c *Config) NeedsTLS() bool {
	return (c.HTTPPort > 0 && c.EnableHTTPS) || c.HTTPSPort > 0
}

// CookiePath returns the normalized cookie path scoped to the configured subfolder.
func (c *Config) CookiePath() string {
	return c.Prefix + "/"
}

// AllowlistCount returns the total number of allowlist entries across all dimensions.
func (c *Config) AllowlistCount() int {
	return len(c.AllowedOpenIDs) + len(c.AllowedUnionIDs) + len(c.AllowedEmails)
}

// SafeSummary returns a sanitized single-line startup summary with no secrets.
func (c *Config) SafeSummary() string {
	return fmt.Sprintf(
		"http_port=%d enable_https=%t https_port=%d internal_port=%d prefix=%q allowlist_entries=%d password_fallback=%t pelorus_token=%t user_password=%t session_ttl=%s",
		c.HTTPPort,
		c.EnableHTTPS,
		c.HTTPSPort,
		c.InternalPort,
		c.Prefix,
		c.AllowlistCount(),
		c.AllowPasswordFallback,
		c.PelorusAPIToken != "",
		c.UserPassword != "",
		c.SessionTTL,
	)
}

func parseBool(raw string) bool {
	if idx := strings.IndexByte(raw, '|'); idx >= 0 {
		raw = raw[:idx]
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return true
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func readSecret(getenv func(string) string, envName, fileEnvName string) (string, error) {
	if direct := getenv(envName); direct != "" {
		return direct, nil
	}
	if fileEnvName == "" {
		return "", nil
	}
	path := strings.TrimSpace(getenv(fileEnvName))
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", fileEnvName, err)
	}
	val := strings.TrimRight(string(data), "\r\n")
	if val == "" {
		return "", fmt.Errorf("%s is empty", fileEnvName)
	}
	return val, nil
}

func readUserPassword(getenv func(string) string) (string, error) {
	if v := getenv("SELKIES_BASIC_AUTH_PASSWORD"); v != "" {
		return v, nil
	}
	if v := getenv("PASSWORD"); v != "" {
		return v, nil
	}
	if p := strings.TrimSpace(getenv("SELKIES_BASIC_AUTH_PASSWORD_FILE")); p != "" {
		return readSecret(getenv, "", "SELKIES_BASIC_AUTH_PASSWORD_FILE")
	}
	if p := strings.TrimSpace(getenv("FILE__PASSWORD")); p != "" {
		return readSecret(getenv, "", "FILE__PASSWORD")
	}
	return "", nil
}

func parseAllowList(envName, raw string, lower bool) (map[string]struct{}, error) {
	result := make(map[string]struct{})
	if strings.TrimSpace(raw) == "" {
		return result, nil
	}
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if strings.Contains(item, "*") {
			return nil, fmt.Errorf("%s contains forbidden wildcard '*'", envName)
		}
		if lower {
			item = strings.ToLower(item)
		}
		result[item] = struct{}{}
	}
	return result, nil
}

func parseDurationOrSeconds(raw string, def time.Duration) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	if secs, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return time.Duration(secs) * time.Second, nil
	}
	return time.ParseDuration(trimmed)
}

func parsePort(raw string, def int, allowZero bool, name string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	p, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: must be an integer", name)
	}
	minPort := 1
	if allowZero {
		minPort = 0
	}
	if p < minPort || p > 65535 {
		return 0, fmt.Errorf("invalid %s: port %d out of range (%d-65535)", name, p, minPort)
	}
	return p, nil
}

func normalizePrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "/" {
		return "", nil
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || r == '\\' || r == '?' || r == '#' {
			return "", errors.New("SELKIES_SUBFOLDER/SUBFOLDER contains invalid characters")
		}
	}
	cleaned := strings.Trim(trimmed, "/")
	if cleaned == "" {
		return "", nil
	}
	parts := strings.Split(cleaned, "/")
	normalized := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", errors.New("SELKIES_SUBFOLDER/SUBFOLDER must not contain '..'")
		}
		normalized = append(normalized, seg)
	}
	if len(normalized) == 0 {
		return "", nil
	}
	return "/" + strings.Join(normalized, "/"), nil
}

func validateHTTPURL(raw, name string, allowQuery bool) error {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return fmt.Errorf("%s contains invalid whitespace or control characters", name)
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s must use http or https scheme", name)
	}
	if u.Host == "" {
		return fmt.Errorf("%s must include a non-empty host", name)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%s must not contain a URL fragment", name)
	}
	if !allowQuery && u.RawQuery != "" {
		return fmt.Errorf("%s must not contain query parameters", name)
	}
	return nil
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func baseValidEnv() map[string]string {
	return map[string]string{
		"FEISHU_AUTH_ENABLED":     "true",
		"FEISHU_APP_ID":           "cli_test_app_id",
		"FEISHU_APP_SECRET":       "secret_test_app_secret",
		"FEISHU_ALLOWED_OPEN_IDS": "ou_allowed_1",
	}
}

func envGetter(m map[string]string) func(string) string {
	return func(k string) string {
		return m[k]
	}
}

func TestLoadConfigValidMinimalWithoutPassword(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(envGetter(baseValidEnv()))
	if err != nil {
		t.Fatalf("expected valid config without PASSWORD, got error: %v", err)
	}
	if cfg.FeishuAppID != "cli_test_app_id" {
		t.Fatalf("unexpected app id: %q", cfg.FeishuAppID)
	}
	if cfg.FeishuAppSecret != "secret_test_app_secret" {
		t.Fatalf("unexpected app secret")
	}
	if cfg.UserPassword != "" {
		t.Fatalf("expected empty user password, got non-empty")
	}
	if cfg.AllowPasswordFallback {
		t.Fatalf("expected AllowPasswordFallback=false by default")
	}
	if cfg.HTTPPort != 3000 || cfg.HTTPSPort != 3001 || cfg.InternalPort != 18080 {
		t.Fatalf("unexpected default ports: http=%d https=%d internal=%d", cfg.HTTPPort, cfg.HTTPSPort, cfg.InternalPort)
	}
	if cfg.SessionTTL != 12*time.Hour {
		t.Fatalf("unexpected default session TTL: %v", cfg.SessionTTL)
	}
	if len(cfg.SessionSecret) != 32 {
		t.Fatalf("expected 32-byte random session secret, got %d", len(cfg.SessionSecret))
	}
	if cfg.FeishuOAuthBaseURL != "https://accounts.feishu.cn" ||
		cfg.FeishuAPIBaseURL != "https://open.feishu.cn" ||
		cfg.FeishuTokenURL != "https://open.feishu.cn/open-apis/authen/v2/oauth/token" {
		t.Fatalf("unexpected default Feishu URLs: %+v", cfg)
	}
	summary := cfg.SafeSummary()
	if strings.Contains(summary, cfg.FeishuAppSecret) {
		t.Fatalf("SafeSummary leaked app secret")
	}
}

func TestLoadConfigFailClosedRules(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func(m map[string]string)
		wantErr string
	}{
		{
			name: "missing app id",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_APP_ID")
			},
			wantErr: "FEISHU_APP_ID",
		},
		{
			name: "missing app secret",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_APP_SECRET")
			},
			wantErr: "FEISHU_APP_SECRET",
		},
		{
			name: "empty allowlist",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_ALLOWED_OPEN_IDS")
			},
			wantErr: "allowlist",
		},
		{
			name: "commas only allowlist",
			mutate: func(m map[string]string) {
				m["FEISHU_ALLOWED_OPEN_IDS"] = " , , "
			},
			wantErr: "allowlist",
		},
		{
			name: "wildcard star in open ids",
			mutate: func(m map[string]string) {
				m["FEISHU_ALLOWED_OPEN_IDS"] = "*"
			},
			wantErr: "wildcard",
		},
		{
			name: "wildcard star in union ids",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_ALLOWED_OPEN_IDS")
				m["FEISHU_ALLOWED_UNION_IDS"] = "on_123, *"
			},
			wantErr: "wildcard",
		},
		{
			name: "wildcard pattern in emails",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_ALLOWED_OPEN_IDS")
				m["FEISHU_ALLOWED_EMAILS"] = "*@example.com"
			},
			wantErr: "wildcard",
		},
		{
			name: "password fallback enabled without password",
			mutate: func(m map[string]string) {
				m["FEISHU_ALLOW_PASSWORD_FALLBACK"] = "true"
			},
			wantErr: "FEISHU_ALLOW_PASSWORD_FALLBACK",
		},
		{
			name: "session ttl below minimum",
			mutate: func(m map[string]string) {
				m["FEISHU_SESSION_TTL"] = "30s"
			},
			wantErr: "FEISHU_SESSION_TTL",
		},
		{
			name: "session ttl integer below minimum",
			mutate: func(m map[string]string) {
				m["FEISHU_SESSION_TTL"] = "59"
			},
			wantErr: "FEISHU_SESSION_TTL",
		},
		{
			name: "internal port collides with http port",
			mutate: func(m map[string]string) {
				m["SELKIES_PORT"] = "3000"
				m["AUTH_GATEWAY_INTERNAL_PORT"] = "3000"
			},
			wantErr: "collides",
		},
		{
			name: "internal port collides with https port",
			mutate: func(m map[string]string) {
				m["SELKIES_HTTPS_PORT"] = "3001"
				m["AUTH_GATEWAY_INTERNAL_PORT"] = "3001"
			},
			wantErr: "collides",
		},
		{
			name: "http and https ports collide",
			mutate: func(m map[string]string) {
				m["SELKIES_PORT"] = "4000"
				m["SELKIES_HTTPS_PORT"] = "4000"
			},
			wantErr: "collide",
		},
		{
			name: "both external ports disabled",
			mutate: func(m map[string]string) {
				m["SELKIES_PORT"] = "0"
				m["SELKIES_HTTPS_PORT"] = "0"
			},
			wantErr: "non-zero",
		},
		{
			name: "internal port zero",
			mutate: func(m map[string]string) {
				m["AUTH_GATEWAY_INTERNAL_PORT"] = "0"
			},
			wantErr: "AUTH_GATEWAY_INTERNAL_PORT",
		},
		{
			name: "only tls cert without key",
			mutate: func(m map[string]string) {
				m["SELKIES_HTTPS_CERT"] = "/tmp/cert.pem"
			},
			wantErr: "SELKIES_HTTPS_CERT",
		},
		{
			name: "invalid subfolder traversal",
			mutate: func(m map[string]string) {
				m["SELKIES_SUBFOLDER"] = "/desk/../etc"
			},
			wantErr: "SUBFOLDER",
		},
		{
			name: "unreadable app secret file",
			mutate: func(m map[string]string) {
				delete(m, "FEISHU_APP_SECRET")
				m["FEISHU_APP_SECRET_FILE"] = "/nonexistent/path/feishu_secret"
			},
			wantErr: "FEISHU_APP_SECRET_FILE",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := baseValidEnv()
			tc.mutate(m)
			_, err := LoadConfig(envGetter(m))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestLoadConfigSecretFilesAndNormalization(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFile := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	appSecretFile := writeFile("app_secret", "file_app_secret_value\r\n")
	pwFile := writeFile("password", "file_emergency_pw\n")
	sessFile := writeFile("session_secret", "file_session_secret_32bytes_min!\n")
	pelorusFile := writeFile("pelorus_token", "file_pelorus_token_xyz\r\n")
	internalFile := writeFile("internal_pw", "file_internal_pw_abc\n")

	m := map[string]string{
		"FEISHU_AUTH_ENABLED":                 "1",
		"FEISHU_APP_ID":                       " cli_file_app ",
		"FEISHU_APP_SECRET_FILE":              appSecretFile,
		"FEISHU_ALLOWED_EMAILS":               " Alice@Example.COM , bob@corp.test ",
		"FEISHU_ALLOW_PASSWORD_FALLBACK":      "1",
		"SELKIES_BASIC_AUTH_PASSWORD_FILE":    pwFile,
		"FEISHU_SESSION_SECRET_FILE":          sessFile,
		"FEISHU_SESSION_TTL":                  "7200",
		"PELORUS_API_TOKEN_FILE":              pelorusFile,
		"AUTH_GATEWAY_INTERNAL_PASSWORD_FILE": internalFile,
		"SELKIES_SUBFOLDER":                   " /wechat/desk/ ",
		"SELKIES_PORT":                        "",
		"CUSTOM_PORT":                         "3100",
		"SELKIES_HTTPS_PORT":                  "0",
		"PUBLIC_BASE_URL":                     "https://wechat.example.com/",
		"FEISHU_OAUTH_SCOPE":                  "contact:user.email:readonly",
	}

	cfg, err := LoadConfig(envGetter(m))
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.FeishuAppSecret != "file_app_secret_value" {
		t.Fatalf("trailing newline not trimmed for FEISHU_APP_SECRET_FILE: %q", cfg.FeishuAppSecret)
	}
	if cfg.UserPassword != "file_emergency_pw" {
		t.Fatalf("unexpected user password: %q", cfg.UserPassword)
	}
	if string(cfg.SessionSecret) != "file_session_secret_32bytes_min!" {
		t.Fatalf("unexpected session secret: %q", string(cfg.SessionSecret))
	}
	if cfg.PelorusAPIToken != "file_pelorus_token_xyz" {
		t.Fatalf("unexpected pelorus token: %q", cfg.PelorusAPIToken)
	}
	if cfg.InternalPassword != "file_internal_pw_abc" {
		t.Fatalf("unexpected internal password: %q", cfg.InternalPassword)
	}
	if cfg.SessionTTL != 7200*time.Second {
		t.Fatalf("unexpected session TTL: %v", cfg.SessionTTL)
	}
	if cfg.Prefix != "/wechat/desk" || cfg.CookiePath() != "/wechat/desk/" {
		t.Fatalf("unexpected prefix=%q cookiePath=%q", cfg.Prefix, cfg.CookiePath())
	}
	if cfg.HTTPPort != 3100 || cfg.HTTPSPort != 0 {
		t.Fatalf("unexpected ports: http=%d https=%d", cfg.HTTPPort, cfg.HTTPSPort)
	}
	if cfg.PublicBaseURL != "https://wechat.example.com" {
		t.Fatalf("expected trailing slash trimmed from PUBLIC_BASE_URL, got %q", cfg.PublicBaseURL)
	}
	if _, ok := cfg.AllowedEmails["alice@example.com"]; !ok {
		t.Fatalf("expected lowercased email in allowlist: %+v", cfg.AllowedEmails)
	}
	if _, ok := cfg.AllowedEmails["bob@corp.test"]; !ok {
		t.Fatalf("expected second email in allowlist: %+v", cfg.AllowedEmails)
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxFeishuResponseBytes = 1 << 20 // 1 MiB

// FeishuUserInfo contains the identity fields returned by /open-apis/authen/v1/user_info.
type FeishuUserInfo struct {
	OpenID          string `json:"open_id"`
	UnionID         string `json:"union_id"`
	Email           string `json:"email"`
	EnterpriseEmail string `json:"enterprise_email"`
	Name            string `json:"name"`
	EnName          string `json:"en_name"`
}

// FeishuClient handles Feishu OAuth 2.0 + PKCE S256 token exchange and user_info queries.
type FeishuClient struct {
	appID        string
	appSecret    string
	oauthBaseURL string
	apiBaseURL   string
	tokenURL     string
	scope        string
	httpClient   *http.Client
}

func NewFeishuClient(cfg *Config, httpClient *http.Client) *FeishuClient {
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 15 * time.Second,
		}
	}
	return &FeishuClient{
		appID:        cfg.FeishuAppID,
		appSecret:    cfg.FeishuAppSecret,
		oauthBaseURL: cfg.FeishuOAuthBaseURL,
		apiBaseURL:   cfg.FeishuAPIBaseURL,
		tokenURL:     cfg.FeishuTokenURL,
		scope:        cfg.FeishuOAuthScope,
		httpClient:   httpClient,
	}
}

// BuildAuthorizeURL constructs the Feishu OAuth 2.0 authorization URL with PKCE S256.
func (c *FeishuClient) BuildAuthorizeURL(redirectURI, state, codeChallenge string) string {
	q := url.Values{}
	q.Set("client_id", c.appID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	if c.scope != "" {
		q.Set("scope", c.scope)
	}
	return c.oauthBaseURL + "/open-apis/authen/v1/authorize?" + q.Encode()
}

type feishuTokenRequest struct {
	GrantType    string `json:"grant_type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Code         string `json:"code"`
	RedirectURI  string `json:"redirect_uri"`
	CodeVerifier string `json:"code_verifier"`
}

type feishuTokenResponse struct {
	Code             int    `json:"code"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	Msg              string `json:"msg"`
	AccessToken      string `json:"access_token"`
	Data             *struct {
		AccessToken string `json:"access_token"`
	} `json:"data"`
}

// ExchangeCode exchanges an authorization code + PKCE code_verifier for a user access_token.
// Returned errors never contain client_secret, code, code_verifier, or access_token.
func (c *FeishuClient) ExchangeCode(ctx context.Context, code, redirectURI, codeVerifier string) (string, error) {
	payload := feishuTokenRequest{
		GrantType:    "authorization_code",
		ClientID:     c.appID,
		ClientSecret: c.appSecret,
		Code:         code,
		RedirectURI:  redirectURI,
		CodeVerifier: codeVerifier,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", errors.New("feishu token request marshal failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", errors.New("feishu token request creation failed")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("feishu token exchange network error: %s", sanitizeNetworkError(err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuResponseBytes))
	if err != nil {
		return "", errors.New("feishu token exchange read failed")
	}

	var parsed feishuTokenResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", fmt.Errorf("feishu token exchange invalid json (status=%d)", resp.StatusCode)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Code != 0 || parsed.Error != "" {
		return "", fmt.Errorf("feishu token exchange rejected (status=%d code=%d error=%q)", resp.StatusCode, parsed.Code, parsed.Error)
	}

	accessToken := strings.TrimSpace(parsed.AccessToken)
	if accessToken == "" && parsed.Data != nil {
		accessToken = strings.TrimSpace(parsed.Data.AccessToken)
	}
	if accessToken == "" {
		return "", fmt.Errorf("feishu token exchange returned empty access_token (status=%d)", resp.StatusCode)
	}
	return accessToken, nil
}

type feishuUserInfoResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data *FeishuUserInfo `json:"data"`
}

// FetchUserInfo retrieves the authenticated Feishu user's identity using user access_token.
func (c *FeishuClient) FetchUserInfo(ctx context.Context, accessToken string) (*FeishuUserInfo, error) {
	endpoint := c.apiBaseURL + "/open-apis/authen/v1/user_info"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("feishu user_info request creation failed")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feishu user_info network error: %s", sanitizeNetworkError(err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxFeishuResponseBytes))
	if err != nil {
		return nil, errors.New("feishu user_info read failed")
	}

	var parsed feishuUserInfoResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, fmt.Errorf("feishu user_info invalid json (status=%d)", resp.StatusCode)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.Code != 0 || parsed.Data == nil {
		return nil, fmt.Errorf("feishu user_info rejected (status=%d code=%d)", resp.StatusCode, parsed.Code)
	}
	return parsed.Data, nil
}

// IsUserAllowed enforces strict fail-closed allowlist matching against open_id, union_id,
// email, and enterprise_email.
func IsUserAllowed(cfg *Config, user *FeishuUserInfo) bool {
	if cfg == nil || user == nil || cfg.AllowlistCount() == 0 {
		return false
	}
	if openID := strings.TrimSpace(user.OpenID); openID != "" {
		if _, ok := cfg.AllowedOpenIDs[openID]; ok {
			return true
		}
	}
	if unionID := strings.TrimSpace(user.UnionID); unionID != "" {
		if _, ok := cfg.AllowedUnionIDs[unionID]; ok {
			return true
		}
	}
	if email := strings.ToLower(strings.TrimSpace(user.Email)); email != "" {
		if _, ok := cfg.AllowedEmails[email]; ok {
			return true
		}
	}
	if entEmail := strings.ToLower(strings.TrimSpace(user.EnterpriseEmail)); entEmail != "" {
		if _, ok := cfg.AllowedEmails[entEmail]; ok {
			return true
		}
	}
	return false
}

// sanitizeNetworkError strips any query string from url.Error so URLs with secrets/codes never leak.
func sanitizeNetworkError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		safeURL := urlErr.URL
		if parsed, perr := url.Parse(safeURL); perr == nil {
			parsed.RawQuery = ""
			parsed.User = nil
			safeURL = parsed.String()
		}
		return fmt.Sprintf("%s %s: %v", urlErr.Op, safeURL, urlErr.Err)
	}
	return err.Error()
}

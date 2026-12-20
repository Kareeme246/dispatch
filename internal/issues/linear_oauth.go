package issues

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
)

const (
	LinearDefaultOAuthClientID = ""
	LinearOAuthAuthorizeURL    = "https://linear.app/oauth/authorize"
	LinearOAuthTokenURL        = "https://api.linear.app/oauth/token"
	LinearOAuthRevokeURL       = "https://api.linear.app/oauth/revoke"
	LinearOAuthDefaultScope    = "read"
	linearOAuthRefreshWindow   = 5 * time.Minute
)

var ErrLinearOAuthNotConfigured = errors.New("linear oauth client ID is not configured: set " + config.LinearOAuthClientIDEnv + " or linear.oauth_client_id in config.yaml")

type LinearOAuthToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	ObtainedAt   time.Time `json:"obtained_at,omitempty"`
}

func (t *LinearOAuthToken) HasAccessToken() bool {
	return t != nil && strings.TrimSpace(t.AccessToken) != ""
}

func (t *LinearOAuthToken) Valid(now time.Time) bool {
	if !t.HasAccessToken() {
		return false
	}
	if t.ExpiresAt.IsZero() {
		return true
	}
	return now.Before(t.ExpiresAt)
}

func (t *LinearOAuthToken) NeedsRefresh(now time.Time) bool {
	if !t.HasAccessToken() {
		return t != nil && strings.TrimSpace(t.RefreshToken) != ""
	}
	if t.ExpiresAt.IsZero() {
		return false
	}
	return !now.Add(linearOAuthRefreshWindow).Before(t.ExpiresAt)
}

func (t *LinearOAuthToken) CanRefresh() bool {
	return t != nil && strings.TrimSpace(t.RefreshToken) != ""
}

func LoadLinearOAuthToken(path string) (*LinearOAuthToken, error) {
	if strings.TrimSpace(path) == "" {
		return nil, os.ErrNotExist
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tok LinearOAuthToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return nil, fmt.Errorf("parse linear oauth token: %w", err)
	}
	if !tok.HasAccessToken() && !tok.CanRefresh() {
		return nil, errors.New("linear oauth token file is empty")
	}
	return &tok, nil
}

func SaveLinearOAuthToken(path string, tok *LinearOAuthToken) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("linear oauth token path is empty")
	}
	if tok == nil || !tok.HasAccessToken() {
		return errors.New("linear oauth access token is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".linear-oauth-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(path, 0o600)
}

func DeleteLinearOAuthToken(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type PKCEPair struct {
	Verifier  string
	Challenge string
}

func NewPKCEPair() (PKCEPair, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return PKCEPair{}, fmt.Errorf("generate pkce verifier: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return PKCEPair{Verifier: verifier, Challenge: challenge}, nil
}

func NewOAuthState() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

type LinearOAuthClient struct {
	ClientID       string
	ClientIDOrigin string
	RedirectURI    string
	AuthorizeBase  string
	TokenURL       string
	RevokeURL      string
	TokenPath      string
	Scope          string
	HTTPClient     *http.Client
	Now            func() time.Time
}

func NewLinearOAuthClient(cfg *config.Config) *LinearOAuthClient {
	client := &LinearOAuthClient{
		ClientID:      LinearDefaultOAuthClientID,
		RedirectURI:   config.DefaultLinearOAuthRedirect,
		AuthorizeBase: LinearOAuthAuthorizeURL,
		TokenURL:      LinearOAuthTokenURL,
		RevokeURL:     LinearOAuthRevokeURL,
		Scope:         LinearOAuthDefaultScope,
		HTTPClient: &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Now: time.Now,
	}
	if client.ClientID != "" {
		client.ClientIDOrigin = "builtin"
	}
	if cfg != nil {
		if id, origin := cfg.LinearOAuthClientID(); id != "" {
			client.ClientID = id
			client.ClientIDOrigin = origin
		}
		client.RedirectURI = cfg.LinearOAuthRedirectURI()
		client.TokenPath = cfg.LinearOAuthTokenPath()
	}
	return client
}

func (c *LinearOAuthClient) Configured() bool {
	return c != nil && strings.TrimSpace(c.ClientID) != ""
}

func (c *LinearOAuthClient) AuthorizeURL(state, codeChallenge string) (string, error) {
	if !c.Configured() {
		return "", ErrLinearOAuthNotConfigured
	}
	if err := checkLinearEndpoint(c.AuthorizeBase); err != nil {
		return "", err
	}
	if strings.TrimSpace(state) == "" || strings.TrimSpace(codeChallenge) == "" {
		return "", errors.New("oauth state and pkce challenge are required")
	}
	u, err := url.Parse(c.AuthorizeBase)
	if err != nil {
		return "", fmt.Errorf("parse linear authorize url: %w", err)
	}
	scope := strings.TrimSpace(c.Scope)
	if scope == "" {
		scope = LinearOAuthDefaultScope
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", strings.TrimSpace(c.ClientID))
	q.Set("redirect_uri", strings.TrimSpace(c.RedirectURI))
	q.Set("scope", scope)
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *LinearOAuthClient) ExchangeCode(ctx context.Context, code, codeVerifier string) (*LinearOAuthToken, error) {
	if !c.Configured() {
		return nil, ErrLinearOAuthNotConfigured
	}
	code = strings.TrimSpace(code)
	codeVerifier = strings.TrimSpace(codeVerifier)
	if code == "" || codeVerifier == "" {
		return nil, errors.New("authorization code and pkce verifier are required")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {strings.TrimSpace(c.ClientID)},
		"code":          {code},
		"redirect_uri":  {strings.TrimSpace(c.RedirectURI)},
		"code_verifier": {codeVerifier},
	}
	tok, err := c.postToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if c.TokenPath != "" {
		if err := SaveLinearOAuthToken(c.TokenPath, tok); err != nil {
			return nil, fmt.Errorf("save linear oauth token: %w", err)
		}
	}
	return tok, nil
}

func (c *LinearOAuthClient) Refresh(ctx context.Context, refreshToken string) (*LinearOAuthToken, error) {
	if !c.Configured() {
		return nil, ErrLinearOAuthNotConfigured
	}
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, errors.New("refresh token is required")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {strings.TrimSpace(c.ClientID)},
		"refresh_token": {refreshToken},
	}
	tok, err := c.postToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(tok.RefreshToken) == "" {
		tok.RefreshToken = refreshToken
	}
	if c.TokenPath != "" {
		if err := SaveLinearOAuthToken(c.TokenPath, tok); err != nil {
			return nil, fmt.Errorf("save refreshed linear oauth token: %w", err)
		}
	}
	return tok, nil
}

func (c *LinearOAuthClient) Revoke(ctx context.Context, token string) error {
	if strings.TrimSpace(token) != "" && c.RevokeURL != "" {
		if err := checkLinearEndpoint(c.RevokeURL); err != nil {
			return err
		}
		form := url.Values{"token": {strings.TrimSpace(token)}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.RevokeURL, strings.NewReader(form.Encode()))
		if err != nil {
			return fmt.Errorf("build linear revoke request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.httpClient().Do(req)
		if err != nil {
			return fmt.Errorf("linear oauth revoke: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusUnauthorized {
			return fmt.Errorf("linear oauth revoke: HTTP %d", resp.StatusCode)
		}
	}
	return DeleteLinearOAuthToken(c.TokenPath)
}

func (c *LinearOAuthClient) postToken(ctx context.Context, form url.Values) (*LinearOAuthToken, error) {
	if err := checkLinearEndpoint(c.TokenURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build linear token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("linear oauth token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, linearMaxBody))
	if err != nil {
		return nil, fmt.Errorf("read linear oauth response: %w", err)
	}
	var payload struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		TokenType        string `json:"token_type"`
		Scope            string `json:"scope"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("linear oauth token: HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("decode linear oauth response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || payload.Error != "" {
		msg := strings.TrimSpace(payload.ErrorDescription)
		if msg == "" {
			msg = strings.TrimSpace(payload.Error)
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("linear oauth token: %s", msg)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return nil, errors.New("linear oauth token: missing access_token")
	}
	now := c.now()
	tok := &LinearOAuthToken{
		AccessToken:  strings.TrimSpace(payload.AccessToken),
		RefreshToken: strings.TrimSpace(payload.RefreshToken),
		TokenType:    strings.TrimSpace(payload.TokenType),
		Scope:        strings.TrimSpace(payload.Scope),
		ObtainedAt:   now,
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	if payload.ExpiresIn > 0 {
		tok.ExpiresAt = now.Add(time.Duration(payload.ExpiresIn) * time.Second)
	}
	return tok, nil
}

func (c *LinearOAuthClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (c *LinearOAuthClient) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

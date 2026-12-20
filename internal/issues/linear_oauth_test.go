package issues

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kareeme246/dispatch/internal/config"
	"github.com/Kareeme246/dispatch/internal/model"
)

func TestPKCEPairAndAuthorizeURL(t *testing.T) {
	pair, err := NewPKCEPair()
	if err != nil {
		t.Fatalf("NewPKCEPair: %v", err)
	}
	if len(pair.Verifier) < 43 {
		t.Fatalf("expected >=43 char verifier, got %d", len(pair.Verifier))
	}
	sum := sha256.Sum256([]byte(pair.Verifier))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if pair.Challenge != wantChallenge {
		t.Fatalf("pkce challenge mismatch: got %q want %q", pair.Challenge, wantChallenge)
	}

	state, err := NewOAuthState()
	if err != nil || len(state) < 16 {
		t.Fatalf("NewOAuthState: state=%q err=%v", state, err)
	}

	unconfigured := NewLinearOAuthClient(config.DefaultConfig(t.TempDir()))
	if _, err := unconfigured.AuthorizeURL(state, pair.Challenge); !errors.Is(err, ErrLinearOAuthNotConfigured) {
		t.Fatalf("expected ErrLinearOAuthNotConfigured, got %v", err)
	}

	cfg := config.DefaultConfig(t.TempDir())
	cfg.Linear.OAuthClientID = "cid-123"
	client := NewLinearOAuthClient(cfg)
	rawURL, err := client.AuthorizeURL(state, pair.Challenge)
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse authorize url: %v", err)
	}
	q := parsed.Query()
	for k, want := range map[string]string{
		"response_type":         "code",
		"client_id":             "cid-123",
		"redirect_uri":          config.DefaultLinearOAuthRedirect,
		"scope":                 LinearOAuthDefaultScope,
		"state":                 state,
		"code_challenge":        pair.Challenge,
		"code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			t.Fatalf("query %s: got %q want %q", k, got, want)
		}
	}
}

func TestLinearOAuthExchangeRefreshRevokeAndTokenFileMode(t *testing.T) {
	var seenGrants []string
	var revokedToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		switch r.URL.Path {
		case "/oauth/token":
			grant := r.FormValue("grant_type")
			seenGrants = append(seenGrants, grant)
			w.Header().Set("Content-Type", "application/json")
			if grant == "authorization_code" {
				if r.FormValue("code") != "code-1" || r.FormValue("code_verifier") != "ver-1" || r.FormValue("client_id") != "cid-123" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "lin_oauth_initial",
					"refresh_token": "lin_ref_1",
					"token_type":    "Bearer",
					"expires_in":    3600,
				})
				return
			}
			if grant == "refresh_token" && r.FormValue("refresh_token") == "lin_ref_1" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "lin_oauth_rotated",
					"refresh_token": "lin_ref_2",
					"token_type":    "Bearer",
					"expires_in":    7200,
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		case "/oauth/revoke":
			revokedToken = r.FormValue("token")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	cfg.Linear.OAuthClientID = "cid-123"
	client := NewLinearOAuthClient(cfg)
	client.TokenURL = srv.URL + "/oauth/token"
	client.RevokeURL = srv.URL + "/oauth/revoke"
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	client.Now = func() time.Time { return fixedNow }

	tok, err := client.ExchangeCode(context.Background(), "code-1", "ver-1")
	if err != nil {
		t.Fatalf("ExchangeCode: %v", err)
	}
	if tok.AccessToken != "lin_oauth_initial" || tok.RefreshToken != "lin_ref_1" {
		t.Fatalf("unexpected token: %+v", tok)
	}
	info, err := os.Stat(cfg.LinearOAuthTokenPath())
	if err != nil {
		t.Fatalf("stat token file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 token file permissions, got %o", info.Mode().Perm())
	}

	refreshed, err := client.Refresh(context.Background(), tok.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.AccessToken != "lin_oauth_rotated" || refreshed.RefreshToken != "lin_ref_2" {
		t.Fatalf("expected rotated token pair, got %+v", refreshed)
	}
	reloaded, err := LoadLinearOAuthToken(cfg.LinearOAuthTokenPath())
	if err != nil || reloaded.RefreshToken != "lin_ref_2" {
		t.Fatalf("expected rotated token persisted on disk, got %+v err=%v", reloaded, err)
	}

	if err := client.Revoke(context.Background(), refreshed.AccessToken); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if revokedToken != "lin_oauth_rotated" {
		t.Fatalf("expected revoked token lin_oauth_rotated, got %q", revokedToken)
	}
	if _, err := os.Stat(cfg.LinearOAuthTokenPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected token file deleted after revoke, err=%v", err)
	}
	if strings.Join(seenGrants, ",") != "authorization_code,refresh_token" {
		t.Fatalf("unexpected grants: %v", seenGrants)
	}
}

func TestLinearProviderUsesAndRefreshesOAuthToken(t *testing.T) {
	t.Setenv(config.LinearAPIKeyEnv, "")
	var authHeader string
	var refreshed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth/token" {
			refreshed = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "lin_oauth_fresh",
				"refresh_token": "lin_ref_new",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
			return
		}
		authHeader = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"issues": map[string]any{
					"nodes": []map[string]any{{
						"identifier": "ENG-9",
						"title":      "OAuth issue",
						"url":        "https://linear.app/acme/issue/ENG-9",
						"state":      map[string]any{"name": "Todo", "type": "unstarted"},
					}},
				},
			},
		})
	}))
	defer srv.Close()

	baseDir := t.TempDir()
	cfg := config.DefaultConfig(baseDir)
	cfg.Linear.APIURL = srv.URL + "/graphql"
	cfg.Linear.OAuthClientID = "cid-123"
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	if err := SaveLinearOAuthToken(cfg.LinearOAuthTokenPath(), &LinearOAuthToken{
		AccessToken:  "lin_oauth_stale",
		RefreshToken: "lin_ref_old",
		ExpiresAt:    now.Add(1 * time.Minute),
	}); err != nil {
		t.Fatalf("SaveLinearOAuthToken: %v", err)
	}

	prov := NewLinearProvider(cfg)
	prov.now = func() time.Time { return now }
	prov.oauth.TokenURL = srv.URL + "/oauth/token"
	prov.oauth.Now = prov.now

	if !prov.Available() {
		t.Fatal("expected LinearProvider to be available with stored OAuth token")
	}
	if !strings.Contains(prov.StatusNote(), "OAuth") {
		t.Fatalf("expected OAuth in StatusNote, got %q", prov.StatusNote())
	}
	proj := model.Project{Name: "app", Sources: map[string]string{model.SourceLinear: "ENG"}}
	list, err := prov.List(context.Background(), proj, "open", 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !refreshed {
		t.Fatal("expected expiring OAuth token to refresh automatically")
	}
	if authHeader != "Bearer lin_oauth_fresh" {
		t.Fatalf("expected Bearer header with refreshed token, got %q", authHeader)
	}
	if len(list) != 1 || list[0].ID != "ENG-9" {
		t.Fatalf("unexpected issues: %+v", list)
	}

	if _, err := os.Stat(filepath.Join(baseDir, "linear-oauth.json")); err != nil {
		t.Fatalf("expected token file on disk: %v", err)
	}
}
